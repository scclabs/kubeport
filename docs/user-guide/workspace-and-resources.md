# 用户使用指南（二）：租户工作空间、算力资源池与队列管理

本指南面向**平台与租户管理员**，介绍如何通过 `kp-hub` API 与 `kpctl` CLI 管理全局租户隔离空间、理解“物理资源池 + 离散实例规格”二元算力模型、配置工作守恒弹性队列以及维护团队 SSH 公钥。

> **接口边界提示**：KubePort **仅通过中心 `kp-hub` 对外提供 API / CLI 对接**，底层子集群 K8s Operator 与 CRD 不对外开放。下文声明式配置示例均通过 `kp-hub` `/v1` API 或 `kpctl` 提交，由控制面自动同步至目标子集群（完整接口契约见 [第三方 API 对接参考规范](../deployment/api-integration-reference.md)）。

## 1. 二元物理算力模型：资源池（`ResourcePool`）vs. 实例规格（`InstanceType`）

KubePort 将物理基础设施的**“节点分区与隔离属性”**同工作负载申请的**“单实例硬件资源向量”**解耦为两个正交维度：

1. **资源池（`ResourcePool` — 物理供给来自哪组节点、具备何种拓扑与隔离度）**：
   - **独占保障池（Dedicated Pool）**：通过节点污点与 `reservedForWorkspaces` 绑定高保障物理机（如配备 RoCE/IB RDMA 网络的 8 卡训练节点），任务独占整卡或整机，无跨租户干扰；
   - **共享切分池（Shared / Sliced Pool）**：面向 GPU 平均算力占空比低的轻量交互式 `DevBox`，支持多实例共享节点加速卡（可配合 [HAMi](https://project-hami.io/docs/faq) 实施单实例显存硬隔离），提升交互式开发密度；
   - **可抢占潮汐池（Preemptible Pool）**：面向具备 Checkpoint 自愈能力的训练作业或无状态推理扩容副本，利用集群波谷空闲节点运行，当高优先级队列需要资源时优雅驱逐归还；
   - **纯 CPU 辅助池（CPU-Only Pool）**：挂载通用 CPU 节点，专门承载 `AICoder`、数据集异步拉取（`Catalog`）与镜像构建（`BuildKit`），防止非加速任务挤占 GPU 服务器资源。
2. **实例规格（`InstanceType` — 单个 Pod 申请的离散硬件向量）**：
   - 精确声明加速卡型号（`gpuType`）、卡数（`0`、`1`、`2`、`4`、`8`）、CPU 核数、内存、本地 NVMe 临时盘（`ephemeralStorage`）、`cpuSetPinning` 独占绑核与 `rdma` 开关。

### 离散节点边界与「实时可启动数」原理

单实例 GPU 与 CPU/内存必须落在同一台物理主板内。若某资源池中 2 台 8 卡服务器各剩余 4 张空闲卡，虽然池级汇总空闲卡数为 `8`，但 `8×GPU` 整机规格的**实时可启动数量为 `0`**，而 `4×GPU` 规格的**实时可启动数量为 `2`**。提交大规模任务前建议先查询真实可启动槽位：

```console
$ kpctl cluster capacity
$ kpctl --workspace team-nlp workspace pools
```

## 2. 管理租户工作空间、角色权限与物理配额（`Workspace`）

每个全局 `Workspace` 在中心 `kp-hub` 统一管控成员角色与配额，并由控制面自动在所绑定的算力子集群内投影独立的运行时命名空间 `{name}`、构建命名空间 `{name}-build` 与零信任东西向网络策略：

| 角色枚举 | `kp-hub` IAM 权限边界 | 适用职责 |
| :--- | :--- | :--- |
| `owner` | 管理工作空间成员角色及空间内全部计算、存储、镜像与目录资源 | 租户负责人 / 空间所有者 |
| `admin` | 创建、更新、删除及批量清理空间内各类工作负载与数据资产 | 团队技术负责人 / 运维接口人 |
| `member` | 日常创建与操作开发机、训练作业、推理服务及镜像构建 | 算法与系统研发工程师 |
| `viewer` | 仅具备空间内资源状态、事件与计量流水的只读查看权限 | 只读观察员 / 审计角色 |

`Workspace` 与下挂 `Queue` 支持配置显式授予该租户的**物理资源硬上限**（包含队列级保底/借用 GPU 卡数、最大存储容量与最大并发作业数；平台仅做精确计量，不内置隐式计价逻辑）。

查询租户当前配额水位与秒级客观物理消耗流水（对应 `GET /v1/tenants/{tenant}/meteringRecords`）：

```console
$ kpctl --workspace team-nlp workspace quota
$ kpctl --workspace team-nlp metering list --start 2026-01-01T00:00:00Z
```

若需临时冻结某租户下全部工作负载调度而不删除存量数据，可调用 `POST /v1/tenants/{tenant}:suspend` 一键触发冻结止损。

## 3. 配置工作守恒借用与优先级抢占队列（`Queue`）

在 KubePort 中，`Workspace` 是跨集群全局逻辑空间（统一成员 IAM 与 `GLOBAL_S3` 数据集），而下挂的每个 `Queue` 锚定一个具体物理集群 `cluster` 与 `resourcePool` 并声明 `guaranteedGpus` / `burstGpus` 两级配额。提交任务时只需指定 `queue` 即可确定性路由至目标集群，无需在业务路径中硬编码集群名。

多团队共享同一套大型算力池时，`kp-hub` 将该 `Queue` 声明同步至目标子集群并由内部 Operator 动态映射为 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `Cohort`、`ClusterQueue` 与 `LocalQueue`，同时实现**保底配额承诺**与**空闲算力跨团队弹性借用**（以下为通过 `kpctl` 声明或控制面同步生成的配置结构示例）：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Queue
metadata:
  name: team-nlp-high
  namespace: team-nlp
spec:
  workspace: team-nlp
  resourcePool: h800-rdma
  displayName: "NLP 核心训练高优队列"
  nominalQuota: 32                  # 保障本队列随时可用 32 张加速卡
  borrowLimit: 64                   # 当同池其他队列空闲时，最多额外借用 64 张加速卡
  priorityClass: high-priority
  preemptionPolicy: LowerPriority   # 资源紧张时自动驱逐超额借用或低优任务归还保底配额
```

查看队列准入与排队状态：

```console
$ kpctl --workspace team-nlp workspace queues
```

## 4. 统一登记与吊销 SSH 公钥（`SSHKey`）

成员只需在工作空间登记一次个人公钥（支持 `ssh-ed25519`、`ecdsa-sha2-nistp256` 及 `2048` 位以上的 `ssh-rsa`），控制器校验指纹后自动将其汇总写入租户 `kubeport-ssh-authorized-keys` Secret，对空间内开发机与工作台统一生效：

```console
# 登记公钥并校验指纹
$ kpctl --workspace team-nlp sshkey add ./id_ed25519.pub --name workstation-key
$ kpctl --workspace team-nlp sshkey list

# 轮换删除单个公钥（若直接从 Workspace.spec.members 移除成员，其名下所有公钥将自动即时失效）
$ kpctl --workspace team-nlp sshkey delete workstation-key
```

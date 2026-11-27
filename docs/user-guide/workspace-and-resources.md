# 用户使用指南（二）：租户工作空间、算力资源池与队列管理

本指南面向**平台与租户管理员**，介绍如何通过 `kp-apiserver` API 与 `kpctl` CLI 管理租户隔离空间、理解“物理资源池 + 离散实例规格”二元算力模型、配置工作守恒弹性队列以及维护团队 SSH 公钥。

> **接口边界提示**：KubePort 统一通过集群内置的无状态 `kp-apiserver` 对外提供 API / CLI 对接，底层 Kubernetes Operator 与 CRD 不对外裸露。下文声明式配置示例均通过 `kp-apiserver` `/v1` API 或 `kpctl` 提交并由控制面自动编排（完整接口契约见 [第三方 API 对接参考规范](../deployment/api-integration-reference.md)）。

## 1. 二元物理算力模型：资源池（`ResourcePool`）vs. 实例规格（`InstanceType`）

KubePort 将物理基础设施的**“节点分区与隔离属性”**同工作负载申请的**“单实例硬件资源向量”**解耦为两个正交维度：

1. **资源池（`ResourcePool` — 物理供给来自哪组节点、具备何种拓扑与隔离度）**：
   - **按需物理资源池（`provisioning: ondemand`）**：默认供给分层，由平台管理员创建或由底层 `NodeHardwareProbeReconciler` 按同构 `(GPU型号, RDMA能力)` 自动归类生成（如 `elastic-h800-rdma`、`elastic-5090`、`elastic-cpu`），通过 Kueue 统一 `Cohort` 与工作空间 `computeQuotas` 提供跨租户保底与弹性借用；
   - **共享开发机池（`provisioning: shared-devbox`）**：面向 GPU 平均算力占空比低的轻量交互式 `DevBox` 高密度混部；
   - **潮汐混部池（`provisioning: tidal` / `availability.kind: Tidal`）**：昼出夜归节点池，定时排空或恢复并网；
   - **抢占式算力（Co-located Spot）与云 Spot 节点池（`provisioning: iaas-spot`）**：常规抢占式训练/RL 任务**无需独立资源组**，提交时勾选 `preemptible: true` 即可自动路由至工作空间内建 `spot` 队列，复用按需/潮汐池闲时算力（自动绑定 `kp-spot-opportunistic` 优先级与 `spot` 计费标签，被高优任务抢占后输出 `QUOTA_PREEMPTED` 并基于 Checkpoint 自动重排）；仅当底层物理节点本身为公有云 Spot 虚拟机时才建立 `provisioning: iaas-spot` 节点池。
2. **实例规格（`InstanceType` — 单个 Pod 申请的离散硬件向量）**：
   - 精确声明加速卡型号（`gpuType`）、卡数（`0`、`1`、`2`、`4`、`8`）、CPU 核数、内存、本地 NVMe 临时盘（`ephemeralStorage`）、`cpuSetPinning` 独占绑核与 `rdma` 开关。

### 离散节点边界与「实时可启动数」原理

单实例 GPU 与 CPU/内存必须落在同一台物理主板内。若某资源池中 2 台 8 卡服务器各剩余 4 张空闲卡，虽然池级汇总空闲卡数为 `8`，但 `8×GPU` 整机规格的**实时可启动数量为 `0`**，而 `4×GPU` 规格的**实时可启动数量为 `2`**。提交大规模任务前建议先查询真实可启动槽位：

```console
$ kpctl cluster capacity
$ kpctl --workspace team-nlp workspace pools
```

## 2. 管理租户工作空间、角色权限与物理配额（`Workspace`）

每个 `Workspace` 是 KubePort 唯一的租户与项目隔离边界，自动在集群内物化独立的运行时命名空间 `{name}`、构建命名空间 `{name}-build`、RBAC 成员权限、硬配额（`spec.quota` 含 `maxPods`、`maxStorageGiB` 与专属网关上限 `maxDedicatedGateways`）、逻辑算力保障与队列配额（`spec.computeQuotas`、`spec.spotQuota` 与可选自定义 `spec.subQueues`，实时队列状态反映于 `status.queues`）、网络出入站与网关访问策略（`spec.network`：`egressMode`、`isolateCrossWorkspace`、`gatewayAccessMode`、`ingressAllowCIDRs`/`egressAllowCIDRs`/`egressAllowDomains`/`egressDenyCIDRs`）；细粒度工作空间出入口规则亦可通过 `NetworkAccessPolicy` CR 下发：

| 角色枚举 | `kp-apiserver` 权限边界 | 适用职责 |
| :--- | :--- | :--- |
| `owner` | 管理工作空间成员角色及空间内全部计算、存储、镜像与目录资源 | 租户负责人 / 空间所有者 |
| `admin` | 创建、更新、删除及批量清理空间内各类工作负载与数据资产 | 团队技术负责人 / 运维接口人 |
| `member` | 日常创建与操作开发机、训练作业、推理服务及镜像构建 | 算法与系统研发工程师 |
| `viewer` | 仅具备空间内资源状态、事件与计量流水的只读查看权限 | 只读观察员 / 审计角色 |

`Workspace` 支持配置显式授予该租户的**逻辑 GPU 保底/借用配额（`computeQuotas`/`spotQuota`/`subQueues`）与物理资源硬上限**（最大存储容量与最大并发 Pod/网关数；平台仅做精确计量，不内置隐式计价逻辑）。

查询租户当前配额水位与秒级客观物理消耗流水（对应 `GET /v1/workspaces/{workspace}/metering` 与 `GET /v1/metering`）：

```console
$ kpctl --workspace team-nlp workspace quota
$ kpctl --workspace team-nlp get usagerecords
```

若需临时冻结某工作空间下新增工作负载调度而不删除存量数据，可通过 `POST /v1/workspaces/{ws}:suspend` 或将 `Workspace.spec.suspend: true` 触发冻结。

## 3. 内建托管队列与自定义子队列（`Workspace.spec.computeQuotas` / `subQueues`）

每个 `Workspace` 自动由 `WorkspaceReconciler` 在本集群内投影两条核心 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 队列（`ondemand` 与 `spot`）以及可选的团队内部自定义子队列 `spec.subQueues[]`，全部接入集群统一 Cohort（`root-gpu-pool`），同时实现**保底配额承诺**与**空闲算力跨团队弹性借用**（平台内置 `PriorityClass` 为 `kp-infer-high` / `kp-devbox` / `kp-train` / `kp-spot-opportunistic`；以下为通过 `kpctl apply -f` 提交的 `Workspace` 配置片段示例）：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: team-nlp
spec:
  displayName: "NLP 研究团队"
  computeQuotas:
    - gpuModel: h800
      rdma: true
      guaranteedGPUs: 32   # 保障随时可用 32 张加速卡
      borrowLimitGPUs: 64  # 同集群其他团队空闲时最多额外借用 64 张卡
  subQueues:
    - name: team-nlp-high
      displayName: "NLP 核心训练高优子队列"
      queueClass: OnDemand
      borrowLimitByFlavor:
        h800-rdma: 64
```

查看队列准入与排队状态：

```console
$ kpctl --workspace team-nlp workspace queues
```

## 4. 统一登记与吊销 SSH 公钥（`SSHKey`）

成员只需在工作空间登记一次个人公钥（支持 `ssh-ed25519`、`ecdsa-sha2-nistp256` 及 `2048` 位以上的 `ssh-rsa`），控制器校验指纹后自动将其汇总写入租户 `kubeport-ssh-authorized-keys` Secret，对空间内开发机与工作台统一生效：

```console
# 登记公钥并校验指纹（也可直接传入公钥字符串或通过 stdin 管道输入）
$ kpctl --workspace team-nlp sshkey add -f ./id_ed25519.pub --name workstation-key
$ kpctl --workspace team-nlp sshkey list

# 轮换删除单个公钥（删除 `SSHKey` 对象后下一轮调谐自动从 `authorized_keys` Secret 中移除）
$ kpctl --workspace team-nlp sshkey rm workstation-key
```

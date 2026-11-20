# 用户使用指南（二）：租户工作空间、算力资源池与队列管理

本指南面向**平台管理员与租户管理员**，介绍如何配置工作空间成员权限、理解两层算力资源模型（对齐[算力牛算力资源模型](https://docs.neogpu.com/fundamentals/resource-pool/compute-resource-model.html)）、管理调度队列配额以及登记全局 SSH 公钥。

## 1. 理解两层算力资源模型：资源池 vs. 实例规格

在 KubePort 中，**“团队拥有多少资源池额度”**与**“单个任务申请什么硬件形状”**相互独立：

1. **资源池（`ResourcePool` — 算力从哪里来、如何计费）**：
   - **专属/保障资源池（`billingMode: subscription`）**：绑定特定团队（`reservedForWorkspaces`）与节点污点，支持运行开发机、训练任务与推理服务全部负载，算力独享不争抢。
   - **共享开发机池**：专为高频轻量代码调试设计（参考[使用共享资源创建开发机](https://docs.neogpu.com/ai-studio/dev-instance/create-from-shared-pool.html)），多台开发机共享节点 GPU（可选配合 [HAMi](https://project-hami.io/docs/faq) 限制单实例显存上限），不可用于提交大规模训练或生产推理。
   - **弹性资源池（`billingMode: elastic`）**：按实际开机/运行分钟数计费，开发机关机（`Paused`）或推理缩容至 `0` 后立即停止计算资源计费。
   - **Spot 闲置资源池（`billingMode: spot`）**：以高折扣单价利用集群潮汐空闲算力运行可容忍抢占中断的开发机、Checkpoint 训练任务或无状态推理副本。
2. **实例规格（`InstanceType` — 单实例拿多少硬件）**：
   - 预定义加速卡型号（`gpuType`）、卡数（`0`、`1`、`2`、`4`、`8`）、匹配的 CPU 核数、内存与本地临时存储（`ephemeralStorage`）；
   - 当规格声明 `rdma: true`（通常为 8 卡整机规格）且所在资源池支持高速计算网时，系统自动为负载注入 RDMA 网卡设备。

### 为什么“总空闲卡数足够”不一定能启动 8 卡实例？

假设某资源池内有 2 台 8 卡 H800 物理机，每台机器各运行了 1 台 4 卡开发机，此时池内总空闲 GPU 虽为 `8` 张，但分散在两台节点上（`4 + 4`）。因此单实例要求落在同一物理节点的 `8×H800` 规格**实时可启动数量为 `0`**，而 `4×H800` 规格**实时可启动数量为 `2`**。提交任务前可通过以下命令查询真实可启动槽位数：

```console
$ kpctl cluster capacity
$ kpctl --workspace team-nlp workspace pools
```

## 2. 管理租户工作空间与成员角色（`Workspace`）

每个 `Workspace` 对应一个隔离的租户项目空间（主命名空间 `{name}` 与构建命名空间 `{name}-build`）。支持四种成员角色（对齐[算力牛权限配置模板](https://docs.neogpu.com/ai-studio/resource/permission-template.html)）：

| 角色名称 | 权限范围说明 | 典型适用人群 |
| :--- | :--- | :--- |
| `owner` | 完全管理工作空间成员、角色绑定及空间内所有计算与存储资源 | 项目负责人 / 租户管理员 |
| `admin` | 创建、修改、删除及批量清理空间内全部开发机、训练、推理、镜像与存储对象 | 算法组长 / 平台运维接口人 |
| `member` | 日常提交和管理开发机、训练任务、推理服务与镜像构建 | 算法工程师 / 科研人员 |
| `viewer` | 仅可查看工作空间资源状态、监控与列表，不可执行创建或修改 | 审计人员 / 跨部门观察员 |

通过 `kpctl` 查看租户概览、配额使用率与月度计量账单：

```console
$ kpctl --workspace team-nlp workspace quota
$ kpctl --workspace team-nlp get usagerecords
```

若需临时冻结某租户下所有新工作负载（如项目结项归档前），可将 `Workspace.spec.suspend` 置为 `true`。

## 3. 配置队列配额、弹性借用与优先级抢占（`Queue`）

针对多团队共享大型训练池或同一团队内部区分“紧急线上迭代”与“后台预训练探索”的场景，可通过 `Queue` CR（底层对接 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)）配置保障配额与借用上限：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Queue
metadata:
  name: team-nlp-high
  namespace: team-nlp
spec:
  workspace: team-nlp
  resourcePool: h800-prod
  displayName: "NLP 高优训推队列"
  nominalQuota: 32                  # 团队保底独占 32 张卡
  borrowLimit: 64                   # 当资源池有其他团队空闲卡时，最多额外借用 64 张卡
  priorityClass: high-priority
  preemptionPolicy: LowerPriority   # 额度紧张时自动回收借用卡或抢占低优任务
```

查看当前队列中的运行中任务数与排队等待情况：

```console
$ kpctl --workspace team-nlp workspace queues
```

## 4. 登记与轮换 SSH 公钥（`SSHKey`）

成员只需登记一次个人 SSH 公钥（推荐使用 `ssh-ed25519` 或至少 `2048` 位的 `ssh-rsa`），`WorkspaceReconciler` 会自动校验指纹格式并将其合并注入该成员有权限的工作空间 `kubeport-ssh-authorized-keys` Secret，对所有开发机与 `AICoder` 生效：

```console
# 添加本地公钥（自动绑定当前登录身份 whoami）
$ kpctl --workspace team-nlp sshkey add ~/.ssh/id_ed25519.pub --name laptop-key

# 查看已登记公钥及 SHA256 指纹
$ kpctl --workspace team-nlp sshkey list

# 员工离职或更换设备时移除公钥（或直接从 Workspace.spec.members 移除该成员即刻全局吊销）
$ kpctl --workspace team-nlp sshkey delete laptop-key
```

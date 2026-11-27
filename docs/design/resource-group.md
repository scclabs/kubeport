# 资源组分级治理、弹性自动建池与抢占式混部设计

- **所属模块**：`modules/workspace`（物理供给与排队层）、`pkg/kubeutil`（调度注入与准入契约）、`modules/train` / `modules/rl` / `modules/devbox` / `modules/infer`（工作负载执行层）、`apiserver/`（API 鉴权与容量视图）
- **总体架构演进（重要）**：KubePort 已进一步将租户保底全面收敛至**零物理节点硬绑定的 Kueue 逻辑保底与内建 `CohortProjectionReconciler` 架构**（详见 [统一 Kueue 逻辑保底资源池、Spot 瀑布流与潮汐调度设计](./kueue-logical-pool.md)）；`ResourcePool` 已收敛为纯粹表达物理节点归属、供给分层（`spec.provisioning`: `ondemand` / `tidal` / `iaas-spot` / `shared-devbox`）与热备扣减（`status.hotSpareGPU`）的基础设施对象，原 `reservedForWorkspaces`、`mode`、`billingMode`、`autoAllocate`、`allocatedNodes` 等租户绑定与计费字段均已移除。
- **核心设计原则**：**用资源组（`ResourcePool`）表达物理节点的归属、硬件同构边界与供给分层/生命周期（`AlwaysOn` vs `Tidal`，详见[潮汐资源池设计](./tidal-resource-pool.md)），用 `Workspace`（`computeQuotas` + `spotQuota` + `subQueues` + 内部 Kueue `Cohort`）表达配额保障与闲时借用，用工作负载 QoS 选项（`preemptible` + `PriorityClass` + `BillingMode`）表达调度优先级与计费模式。**

---

## 1. 三层正交模型总览

| 场景定位 | 载体对象 | 谁可创建 / 修改 | 节点筛选与物理隔离 | Kueue 配额与回收模型 | 计费标签 (`BillingMode`) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **共享/分组物理资源组** | `ResourcePool`（按硬件同构与 `provisioning` 分池） | **仅平台管理员或硬件探测控制器自动创建** | 通过 `spec.nodeSelector` / `spec.taints` 圈定节点；同构节点聚合为 `elastic-<gpu>-<rdma>` | 统一投影为 Kueue `ResourceFlavor`，租户保底通过 `Workspace.spec.computeQuotas` 声明 | 由队列与节点实际供给（`ondemand` / `tidal` / `iaas-spot`）映射 |
| **开发机高密共享池** | `ResourcePool`（`provisioning: shared-devbox`） | 仅平台管理员创建 | 面向交互式 `DevBox` 优化装箱密度 | 直接归口至工作空间按需调度队列 | 按开发机用量计量 |
| **抢占式任务**（Spot / 闲时算力） | 无需单独建池（云 Spot VM 使用 `provisioning: iaas-spot`） | 提交时传入 `preemptible: true` 即可自动进入 `spot` 队列 | 复用 `ondemand`/`tidal`/`iaas-spot` 瀑布流 `ResourceFlavor` | 绑定低优 `kp-spot-opportunistic`（`-1000`, `Never`）+ Kueue `reclaimWithinCohort: Any` | `spot` |

```mermaid
flowchart LR
    subgraph Physical["物理节点层 (Nodes)"]
        N1["高性能按需 GPU 节点<br/>auto label: kubeport.scclabs.dev/auto-pool=elastic-h800-rdma"]
        N2["开发机高密节点<br/>label: kubeport.scclabs.dev/pool=shared-devbox"]
        N3["未圈定 CPU 节点<br/>auto label: kubeport.scclabs.dev/auto-pool=elastic-cpu"]
    end

    subgraph Pools["资源组层 (ResourcePool · 平台管理员 / 控制器管理)"]
        P1["自动弹性资源组 elastic-h800-rdma<br/>provisioning: ondemand · auto-managed: true"]
        P2["开发机高密资源组 shared-devbox<br/>provisioning: shared-devbox"]
        P3["自动弹性资源组 elastic-cpu<br/>provisioning: ondemand · auto-managed: true"]
    end

    subgraph Workloads["工作负载 QoS 与计量层"]
        W1["正价训练·开发·推理<br/>preemptible: false<br/>Priority: 默认/常规 > kp-devbox > kp-train"]
        W2["抢占式批处理任务<br/>TrainJob / RLJob / BenchmarkSuite<br/>preemptible: true<br/>Priority: kp-spot-opportunistic (-1000)<br/>billing-mode=spot"]
    end

    N1 --> P1
    N2 --> P2
    N3 --> P3
    P1 --> W1
    P1 --> W2
    P2 --> W1
    P3 --> W1
```

---

## 2. 物理资源组管理与隔离语义

### 2.1 权限与管理边界
1. **集群级基础设施与租户自治边界**：
   - `ResourcePool` 直接通过 `nodeSelector`、`taints` 与 `provisioning` 管理物理节点分区与硬件能力，仅 `Platform Admin`（或硬件探测控制器）允许执行 `POST / PATCH / PUT / DELETE / apply`。普通租户与工作空间 `owner/admin` 在 `kp-apiserver` 层直接拦截并返回 `403 Forbidden`。
   - **共享视图与逻辑配额隔离**：`ResourcePool` 描述集群共享物理供给，租户独享与保底容量通过 `Workspace.spec.computeQuotas` 在 Kueue 逻辑队列与统一根 Cohort 层面保障，而不在物理节点或 `ResourcePool` 上做静态租户绑定。
   - **工作空间内部队列划分**：工作空间可在 `Workspace.spec.subQueues` 中声明自定义业务子队列（除内建 `ondemand`、`spot` 外），由 `WorkspaceReconciler` 统一投影至 Kueue。

### 2.2 节点污点清理与状态同步
- `ResourcePoolReconciler` 负责将配置的 `spec.taints`（以及潮汐、warming 等系统污点）同步到匹配的 `Node.Spec.Taints`，并将本资源组托管的污点记录在节点注解 `workspace.scclabs.dev/managed-pool-taints` 中：
  - 保留节点既有系统污点与 GPU 设备插件污点（如 `nvidia.com/gpu`）；
  - 当节点标签被摘除不再匹配该资源组，或资源组被删除（通过 Finalizer `workspace.scclabs.dev/resourcepool-cleanup`）时，仅精准摘除由该池托管的污点，不误伤其他池或系统污点；
  - 当非自动管理的自定义 `ResourcePool` 圈定某台节点时，自动剥离该节点上的 `kubeport.scclabs.dev/auto-pool` 标签，使其立即退出自动探测弹性池；
  - 控制器同时维护 `status.schedulableNodes`、`status.schedulableGPU`、`status.hotSpareGPU` 与 `status.nodeSlots`。

---

## 3. 全局共享弹性资源组（管理员或硬件探测自动创建）

### 3.1 为什么弹性池必须“同构分池”而非单一默认池
将不同 GPU 型号（例如 `H800` 与 `RTX 5090`）或是否具备 RDMA 的机器混入同一个共享池会导致：
1. **可启动槽位（`Startable`）与库存误判**：`apiserver/inventory` 按池剩余卡数与规格卡数计算可启动实例数，异构混池会产生跨型号凑卡幻觉；
2. **Kueue 配额通过但 Pod 卡在 `Pending`**：Kueue 按统一资源名 `nvidia.com/gpu` 计账，无法提前分辨某张卡是否有 RDMA 或属于哪代架构。

### 3.2 `NodeHardwareProbeReconciler` 自动弹性建池规则
`NodeHardwareProbeReconciler` 监听集群 `Node`，在自动生成切片 `InstanceType` 与确保平台 `PriorityClass` 就绪的同时，执行同构弹性建池：
1. **准入过滤（仅纳管未归属的普通计算节点）**：
   - 跳过控制面节点（带有 `node-role.kubernetes.io/control-plane` 或 `node-role.kubernetes.io/master` 标签）；
   - 跳过显式指定自定义池或潮汐标签的节点（带有 `kubeport.scclabs.dev/pool` 或 `kubeport.scclabs.dev/node-lifecycle=tidal` 等标签）；
   - 跳过带有阻塞性定制污点（`NoSchedule` / `NoExecute` 且键名不属于 `nvidia.com/gpu` 或 `node.kubernetes.io/*`）的节点；
   - 跳过已被任何人工管理 `ResourcePool`（未标记 `kubeport.scclabs.dev/auto-managed: "true"` 且 `nodeSelector` 非空）匹配的节点。
2. **按 `(GPU 型号 Slug, RDMA 能力)` 自动归类**：
   - 节点存在 GPU 且检测到 RDMA（`Allocatable/Capacity` 含 `rdma/hca > 0` 或标签 `kubeport.scclabs.dev/rdma=true` / `feature.node.kubernetes.io/network-rdma.available=true`）：池名 `elastic-<gpuSlug>-rdma`（如 `elastic-h800-rdma`）；
   - 节点存在 GPU 且无 RDMA：池名 `elastic-<gpuSlug>`（如 `elastic-5090`）；
   - 纯 CPU 节点：池名 `elastic-cpu`。
3. **非破坏性调谐与并发安全**：
   - 控制器为合规节点打上标签 `kubeport.scclabs.dev/auto-pool=<poolName>`；
   - 若对应 `ResourcePool` 不存在，则自动创建（标记 `annotations["kubeport.scclabs.dev/auto-managed"] = "true"`、`provisioning: ondemand`、`nodeSelector: {kubeport.scclabs.dev/auto-pool: <poolName>}`、并关联同节点推导出的切片 `instanceTypes`）；
   - 若已存在且带有 `auto-managed: "true"`，仅增量补充新探测到的同构 `InstanceType`，保留管理员随后对 `displayName` 与热备设置的调整；若管理员移除了 `auto-managed` 注解，则完全交还管理员控制。

---

## 4. 抢占式任务（Spot）设计与跨队列回收

### 4.1 为什么原则上不单设“抢占式物理资源组”
- **核心目标**：抢占式计算本质上是**在物理容量未打满时复用弹性池的闲置算力**，高优任务到来时即时腾退，从而拉高集群整体 GPU 利用率。如果强行划出独立的抢占式物理节点，高峰期正价业务不能借用这批机器，反而人为制造算力碎片与空闲浪费。
- **唯一例外（云厂商 Spot VM 节点池）**：当集群底层节点本身是公有云随买随停的 Spot ECS/EC2 虚拟机（节点基础设施 SLA 极低，随时可能被云厂商回收）时，才应将其独立编入 `provisioning: iaas-spot` 的 `ResourcePool`；`kubeutil.ValidatePoolAccess` 与工作空间 `ondemand` 队列默认拦截在线推理服务 `InferService` 与 `DevBox` 投递到此类节点池，仅允许接入 `spot` 瀑布流的批处理任务使用。

### 4.2 标准平台 `PriorityClass` 体系
Helm Chart（`charts/kp-cluster/templates/priorityclasses.yaml`）与 `NodeHardwareProbeReconciler` 共同维护四级标准优先级（`scheduling.k8s.io/v1`）：

| `PriorityClass` 名称 | 数值 (`value`) | `preemptionPolicy` | 用途说明 |
| :--- | :--- | :--- | :--- |
| `kp-infer-high` | `10000` | `PreemptLowerPriority` | 在线推理服务高优保障 |
| `kp-devbox` | `5000` | `PreemptLowerPriority` | 交互式开发机常规保障 |
| `kp-train` | `1000` | `PreemptLowerPriority` | 常规训练任务（可选显式指定） |
| *(未显式指定 / 默认)* | `0` | `PreemptLowerPriority` | 未配置 `spec.priority` 的普通任务默认优先级 |
| `kp-spot-opportunistic` | `-1000` | `Never` | **抢占式任务专属优先级**：低于默认优先级 `0`，可被集群内任何正价/默认任务抢占，且自身永不主动驱逐其他工作负载 |

### 4.3 工作负载 `preemptible` 与零污点故障恢复
1. **API 契约**：`TrainJobSpec`、`BenchmarkSuiteSpec` 与 `RLJobSpec` 提供可选布尔字段 `preemptible`。`TrainJobGroup` 通过成员 `TrainJobSpec` 自动支持，`BenchmarkSuiteReconciler` 将其透传给下层阶梯 `TrainJob`。交互式 `DevBox` 与在线 `InferService` 不暴露抢占开关。
2. **统一 QoS 与计量打标（`kubeutil.ApplyWorkloadQoS`）**：
   - 当 `preemptible: true` 时：若未显式覆写 `spec.priority`，自动为 Pod 注入 `priorityClassName: kp-spot-opportunistic`；同时将 Pod 标签 `metering.scclabs.dev/billing-mode` 设为 `spot` 并路由至 `spot` 队列，写入物理 `UsageRecord` 以便上层 `kubeport-cloud` 按 Spot 折扣费率结算。
   - 当 `preemptible: false` 时：保留 `spec.priority`（若为空则保持 `""`，维持原生 `0` 优先级兼容既有工作负载），并依据池的供给分层（如 `iaas-spot` 映射为 `spot`，其余映射为 `elastic`）记录 `metering.scclabs.dev/billing-mode` 标签。
3. **抢占不污染坏机名单（`TrainJobReconciler`）**：
   - `trainpack.IsPodPreempted(pod)` 识别 `Reason == "Preempting" || Reason == "Evicted"` 或 `PodCondition(Type=DisruptionTarget, Status=True)` 的被抢占驱逐 Worker；
   - 被抢占驱逐的节点是**健康节点**，**绝不写入 `status.suspectedBadNodes`**（防止越抢越无节点可调度），同时在状态注解中写入标准化诊断码 `kubeport.scclabs.dev/diagnosis-code: QUOTA_PREEMPTED`（Condition Reason 为 `QUOTA_PREEMPTED`），配合 `Checkpoint` + `maxRetries` 自动重新排队续训。
4. **Kueue Cohort 跨队列借用与即时抢回（`modules/workspace/pkg/tenancy/kueue.go`）**：
   - 生成 `ClusterQueue` 时统一写入：
     ```yaml
     preemption:
       withinClusterQueue: <Never | LowerPriority | LowerOrEqualPriority>
       reclaimWithinCohort: Any
       borrowWithinCohort:
         policy: LowerPriority
         maxPriorityThreshold: -100
     ```
   - 当工作空间共享集群统一 Cohort 时，低优或抢占式任务可顺畅借用闲置卡；一旦保有配额的工作空间提交按需任务，Kueue 通过 `reclaimWithinCohort: Any` 立即触发跨队列抢占收回额定配额。

---

## 5. 上层商业控制面（`kubeport-cloud`）配额采购衔接

单集群底座（`modules/workspace`）刻意**不内置商业钱包、支付账本或 `ResourcePoolOrder` CRD**，而是通过 **`Workspace.spec.computeQuotas[]`** 与 `ResourcePool.status.hotSpareGPU` 提供纯净、可幂等声明的逻辑保底保证能力；商业包天配额下单、报价（`sellableNodes`）、钱包扣款、续费与退订释放统一由上层 [`kubeport-cloud/`](../../kubeport-cloud/docs/api-and-reconciliation.md) 通过 `PATCH /v1/workspaces/{ws}` 幂等完成。

> 完整的预付费钱包、实时 `sellableNodes` 询价（`:quote`）、Transactional Outbox 配额授予/释放与失败自动退款设计见：[`kubeport-cloud/docs/api-and-reconciliation.md`](../../kubeport-cloud/docs/api-and-reconciliation.md)。

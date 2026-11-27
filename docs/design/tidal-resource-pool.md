# 潮汐资源池（Tidal ResourcePool）与昼夜跨集群调度设计

- **所属模块**：`apis/workspace` / `apis/train` / `apis/rl` / `apis/wellknown`（跨模块契约）、`pkg/kubeutil` / `pkg/nodealloc`（无状态调度与时间窗求值）、`modules/workspace`（池生命周期与 Kueue 投影）、`modules/train` / `modules/rl` / `modules/infer`（工作负载平滑让渡与恢复）、`apiserver/inventory`（实时库存过滤）、`kubeport-cloud`（包节点可售容量防护）
- **统一逻辑保底联动说明**：结合 [统一 Kueue 逻辑保底资源池、Spot 瀑布流与潮汐调度设计](./kueue-logical-pool.md)，潮汐池实时可用容量已由 `ComputeCohort` 单点收口至根 `Cohort`，潮汐节点进入 `Draining` 时同步自动执行 `cordon`（`workspace.scclabs.dev/tidal-cordoned`）并支持多 Flavor `spot` 作业刷盘后回流跨池无缝续训。
- **核心设计原则**：**将“物理节点基础设施生命周期（`Availability`: `AlwaysOn` vs `Tidal`）”与“资源计费属性（`BillingMode`）”及“池内任务可抢占性（`preemptible` / `PriorityClass`）”彻底解耦；单集群只提供确定性的排空/验收状态机与工作负载无损存盘挂起/自动续训原语，跨集群物理机切分由上层基础设施编排器基于 `PoolDrained` 握手信号驱动。**

---

## 1. 背景与第一性原理

在混合训推基础设施中，常见一类典型需求：**集群内大部分节点每天早上被下线并分配给其他集群用于白天在线推理，晚上推理缩容后再归还给本集群用于夜间训练 / 强化学习 / 压测。**

如果将这类“早出晚归”的节点直接并入现有弹性池，会产生四类直接事故：
1. **常驻弹性池污染**：`NodeHardwareProbeReconciler` 会自动将无独占隔离标签/污点的节点打标收编进 `elastic-<gpu>-rdma`，导致 `DevBox`（挂载 RWO 系统盘）或常驻 `InferService` 夜间落到潮汐节点上，清晨节点离群时发生掉盘、断流；
2. **包节点误售风险**：`pkg/nodealloc` 的 `SelectIdleNodes` 与 `kubeport-cloud` 的 `CountSellableNodes` 会把公共弹性池整机计入可售库存并允许 `spec.autoAllocate` 认购；
3. **Kueue 静态配额“假准入”**：Kueue `ClusterQueue.spec.resourceGroups[].flavors[].resources[].nominalQuota` 默认静态配置，不感知物理节点归零，白天节点离群后 Kueue 仍会放行任务，导致大量 Pod 卡死在 `kube-scheduler` `Pending`；
4. **训练/RL 误判坏机与失败耗尽**：清晨批量排空若触发 `MaxRetries` 耗尽或因 `SIGTERM`（退出码 143）被误写入 `status.suspectedBadNodes`，会造成多日训练失败或把所有健康潮汐节点拉黑。

### 与公有云随机 Spot VM 节点池的本质差异

[资源组分级治理设计 §4.1](./resource-group.md#41-为什么原则上不单设抢占式物理资源组) 指出公有云 Spot VM 池是随机单机、随时 2 分钟抢占的低 SLA 节点；而**昼夜潮汐节点在夜间开放窗口（如 21:00–07:30）内具有整批稳定性、可提前 20–30 分钟预警优雅存盘（Checkpoint）、以及白天确定性整批归零**三大特征，因此必须引入独立于 `BillingMode` 的 `ResourcePool.spec.availability` 生命周期模型。

---

## 2. 与常规池 Spot（`preemptible`）的正交关系

**潮汐池（`Tidal`）与常规池中的 Spot（`spec.preemptible: true`）属于完全正交的两个维度**：

| 维度 | 常规池 Spot（`spec.preemptible: true`） | 潮汐池（`ResourcePool.spec.availability.kind: Tidal`） |
| :--- | :--- | :--- |
| **抽象层级** | **工作负载 QoS / 优先级层**（任务级属性） | **物理供给 / 节点生命周期层**（池与节点属性） |
| **物理节点 SLA** | 所在节点 24×7 常驻不消失 | 节点每天按时间窗或外部指令整批离群/归还 |
| **驱逐来源** | 集群内部高优任务（`kp-infer-high` / `kp-devbox` / `kp-train` / Cohort 配额回收） | 集群外部跨集群节点调拨（早上交接给推理集群） |
| **驱逐特征** | 突发、随机、短优雅退出，随时发生 | 确定性、整批、可提前进入 `PreDrain` + 长 `TerminationGracePeriodSeconds` 刷盘 |
| **驱逐后行为** | 标记 `QUOTA_PREEMPTED`，立即重入队列；常驻池一有空卡即恢复 | 标记 `TIDAL_RECLAIMED`，白天平滑挂起为 `Paused` 不空转；晚上节点归还后自动续训 |

### 2.1 二维正交 2×2 矩阵

解耦 `Availability`（`AlwaysOn` | `Tidal`）与 `preemptible`（`false` | `true`）后，形成四象限算力供给：

| 物理池 \ 任务 `preemptible` | `preemptible: false`（常规优先级 `kp-train` = 1000） | `preemptible: true`（低优 `kp-spot-opportunistic` = -1000） |
| :--- | :--- | :--- |
| **常驻基座池 (`AlwaysOn`)**<br/>`elastic-*` / 专属包节点池 | **① 24×7 稳定保障算力**<br/>不接受内部抢占，不受早晚抽离影响 | **② 常规池 Spot（闲时捡漏）**<br/>复用常驻池空闲卡；内部高优到来时即时抢占退让 |
| **潮汐计算池 (`Tidal`)**<br/>`tidal-*` | **③ 夜间保障训练算力**<br/>在夜间开放窗口内享有正常优先级，**可抢占 ④**；仅在早 `PreDrain`/`Draining` 统一优雅存盘暂停 | **④ 潮汐池内 Spot（双重可中断）**<br/>夜间仅消费潮汐池富余容量；既可被 ③ 池内抢占，又随早班时间窗统一排空 |

### 2.2 避开 `ApplyWorkloadQoS` 的 `billingMode: spot` 优先级坍缩陷阱

`pkg/kubeutil.ApplyWorkloadQoS` 对 `pool.BillingMode == "spot"` 会强制将未显式指定 `spec.priority` 的 Pod 降级为 `kp-spot-opportunistic`。若直接把潮汐池的 `billingMode` 设为 `spot`，会导致夜间核心训练（③）与低优扫盲（④）在池内丧失优先级区分。

因此本方案确立**三维正交建模**：
1. **节点生命周期与负载准入隔离**：由 `ResourcePool.spec.availability.kind: Tidal` 负责（拦截 `DevBox` 与未开 `allowPreemptible` 的 `InferService`）；
2. **计费费率归属**：潮汐池可设为 `billingMode: elastic`（上层 `kubeport-cloud` 按 `resourcePool: "tidal-*"` 配置夜间折扣费率），仅在任务自身设置 `preemptible: true` 时在 Pod 标签覆写 `metering.scclabs.dev/billing-mode: spot`；
3. **池内调度抢占**：`preemptible` 专注控制是否进入 `kp-spot-opportunistic`（`-1000`, `Never`）。

---

## 3. 物理节点隔离与入群防竞态契约

集群物理节点划分为两大阵营：
- **常驻基座池（`AlwaysOn`）**：包含系统/控制面/Gateway/BuildKit/Sandbox 节点、`elastic-*` 公共弹性池与包节点 `subscription` 池，永不参与早晚抽离；
- **潮汐池（`Tidal`）**：按 `(GPU 型号, RDMA)` 独立建池（如 `tidal-h800-rdma`），显式配置非空 `spec.nodeSelector`。

### 入群原子打标与双污点保护

早上节点从本集群下线后，晚上归还加入本集群时**必须在 kubelet 启动参数中原子携带标签与双污点**，禁止裸机先入群再异步打标：

```bash
--node-labels=kubeport.scclabs.dev/pool=tidal-h800-rdma,kubeport.scclabs.dev/node-lifecycle=tidal
--register-with-taints=workspace.scclabs.dev/tidal=tidal-h800-rdma:NoSchedule,kubeport.scclabs.dev/node-warming:NoSchedule
```

- **防护 1（弹性自动池跳过）**：`NodeHardwareProbeReconciler` 识别 `kubeport.scclabs.dev/node-lifecycle=tidal`、`kubeport.scclabs.dev/pool` 与 `workspace.scclabs.dev/tidal` 标签，绝不将其拉入 `elastic-*`；
- **防护 2（包节点与卖场屏蔽）**：`pkg/nodealloc.NodeIdleForAllocation` 与 `kubeport-cloud` `CountSellableNodes` 排除所有潮汐节点、潮汐池（`AllowAutoAllocate` 默认 `false`）及 `spot` 池；
- **防护 3（预热验收放行）**：节点带着 `kubeport.scclabs.dev/node-warming:NoSchedule` 入群，`ResourcePoolReconciler` 验证节点 `Ready`、未 cordon、GPU 资源（以及当池声明 `rdmaEnabled: true` 时的 `rdma/hca`）均就绪后，自动摘除 `node-warming` 污点放开调度。

---

## 4. CRD 契约与每日状态机

### 4.1 `ResourcePool.spec.availability` 与状态字段

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: ResourcePool
metadata:
  name: tidal-h800-rdma
spec:
  displayName: "H800 夜间潮汐训练池"
  mode: Dedicated
  billingMode: elastic
  rdmaEnabled: true
  nodeSelector:
    kubeport.scclabs.dev/pool: tidal-h800-rdma
  availability:
    kind: Tidal                      # AlwaysOn (默认) | Tidal
    desiredState: Auto               # Auto | Online | Drain | Offline（支持外部紧急覆写）
    timezone: Asia/Shanghai
    onlineCron: "0 21 * * *"         # 21:00 开放夜间窗口
    drainStartCron: "30 7 * * *"     # 07:30 进入排空周期
    offlineCron: "0 8 * * *"         # 08:00 截止离群时间
    preDrainSeconds: 600             # 前 10 分钟 PreDrain：停新任务、保旧任务冲刺
    gracePeriodSeconds: 900          # 15 分钟 SIGTERM 优雅存盘宽限期
    allowAutoAllocate: false
    allowedWorkloads: ["train", "rl"]
```

核心状态投影（`ResourcePool.status`）：
- `phase`: `Running` / `Degraded` / **`Draining`** / **`Offline`** / `Invalid`（白天 `totalNodes == 0` 时报告 `Offline` 而非 `Pending` 告警）；
- `availabilityState`: `Online` | `PreDrain` | `Draining` | `Drained` | `Offline`；
- `schedulableNodes` / `schedulableGPU`: 真正 `Ready && !Unschedulable` 且无 `node-warming` / `tidal-draining` 污点的可调度容量（非 `Online` 状态时强制归 `0`）；
- `drainingWorkloads`: 池内节点上仍存活的业务 Pod 及已挂载 `VolumeAttachment` 计数；
- `nextTransitionAt`: 下一个 Cron 切换点时间戳；
- Conditions：`TidalWindowOpen`（`True` 表示允许接收新负载）与 `PoolDrained`（`True` 且 `!TidalWindowOpen` 表示工作负载及存储卷均已清空，外部编排器可安全从本集群摘除节点）。

### 4.2 状态流转图

```mermaid
stateDiagram-v2
    [*] --> Offline: 无节点 / 处于 Offline 窗口
    Offline --> Online: 21:00 窗口开启 && 至少 1 节点通过 Warming 验收
    Online --> PreDrain: 07:30 到达 drainStartCron（持续 preDrainSeconds）
    PreDrain --> Draining: PreDrain 窗口结束 或 desiredState=Drain
    Online --> Draining: desiredState=Drain（无 PreDrain 时直接排空）
    Draining --> Drained: allocatedGPU == 0 && drainingWorkloads == 0（PoolDrained=True）
    Drained --> Offline: 外部编排器摘除所有潮汐节点（totalNodes == 0）
    Drained --> Online: 取消排空（desiredState=Online 或进入下一晚窗口）
```

> **时间窗双重驱动**：`Auto` 模式根据 `(onlineCron, drainStartCron, offlineCron)` + `preDrainSeconds` 自动推导；外部多集群编排器也可随时 `PATCH spec.availability.desiredState` 为 `Drain` / `Offline` / `Online` 提前抽机或延长归还，两者走同一状态机收敛。若三个 Cron 均为空，则在节点存在且 `desiredState` 非 `Drain`/`Offline` 时保持 `Online`。

---

## 5. Kueue 动态配额与多模式调度

### 5.1 `ResourceFlavor` 与动态 `ClusterQueue` 投影

`QueueReconciler` 与 `modules/workspace/pkg/tenancy/kueue.go` 将平台 `Queue` 投影为 Kueue 对象时提供三项潮汐关键能力：
1. **`ResourceFlavor.spec.nodeTaints` 同步**：不仅投影 `spec.nodeLabels`，同时把 `EffectivePoolSpec(pool).Taints` 写入 `ResourceFlavor.spec.nodeTaints`，使 Kueue 准入与池隔离污点严格对齐；
2. **`QueueSpec.quotaMode: DynamicPool`**：当 `quotaMode == DynamicPool` 时，`QueueReconciler` 监听 `ResourcePool` 变更，将 `ClusterQueue` 的 `nominalQuota` 动态钳位到池的 `status.schedulableGPU`（当 `spec.nominalQuota > 0` 时作为租户上限 `min(spec.nominalQuota, pool.status.schedulableGPU)`），避免节点只归还 60% 时造成假准入；
3. **`ClusterQueue.spec.stopPolicy` 联动**：
   - `Online`：`stopPolicy: None`；
   - `PreDrain` / `Drained` / `Offline`（无可用池时）：`stopPolicy: Hold`，`nominalQuota: 0`（用户白天仍可照常提交作业并安全排队，晚上自动放行）；
   - `Draining`：`stopPolicy: HoldAndDrain`，`nominalQuota: 0`。

### 5.2 两种生产调度拓扑

- **模式 A（独立潮汐池 + Cohort 夜间公平共享，主推）**：多团队在 `tidal-h800-rdma` 下建立各自 `DynamicPool` `Queue` 并设置相同 `Workspace.spec.cohort`。白天全部挂起排队；晚上 21:00 节点归还后按队列优先级与 `reclaimWithinCohort: Any` 公平共享并允许闲时借用。
- **模式 B（常规 Spot 队列与潮汐溢出协同，`QueueSpec.fallbackPools`）**：可中断训练队列配置主池与 `fallbackPools`，按顺序生成 Kueue Multi-Flavor `resourceGroups[0].flavors`：
  - **潮汐优先 + 常驻兜底**（`resourcePool: tidal-h800-rdma`, `fallbackPools: [elastic-h800-rdma]`）：夜间 Spot 任务优先填满潮汐池，不挤占常驻池资源；早上潮汐进入 `PreDrain`/`Draining` 时，潮汐 Flavor `nominalQuota` 归 `0` 但因常驻池仍可用，`stopPolicy` 保持 `None`，被排空回队的 Spot 任务若有常驻空闲卡可立即无缝回流续跑；
  - **常驻优先 + 潮汐溢出**（`resourcePool: elastic-h800-rdma`, `fallbackPools: [tidal-h800-rdma]`）：优先占用常驻卡避免早班中断，常驻满载时在夜间自动向潮汐池弹性溢出。

> **单 Flavor 不混拼不变量**：Kueue 对单个 `PodGroup` 仅从 `flavors[]` 中择一分配，绝不会把同一个多机训练作业劈成一半落常驻池、一半落潮汐池。

---

## 6. 工作负载模块潮汐适配与无损恢复

1. **`TrainJob`（`modules/train`）**：
   - **修复多机 `suspend()` 释放延迟**：`suspend()` 与 `pauseForTidal()` 在删除 Worker Pod 前先调用 `deleteGroupWorkloads` 清理 Kueue `Workload`，防止 Pod 因 `kueue.x-k8s.io/managed` finalizer 卡死在 `Terminating`；
   - **`PreDrain` 门控**：池处于 `PreDrain` 时，已创建运行中的作业允许继续冲刺完结，未启动的新作业保持 `Pending (TidalPreDrain)` 不再新起 Pod；
   - **优雅存盘暂停与自动续训**：池进入 `Draining`/`Offline` 时，控制器给作业写入 `kubeport.scclabs.dev/diagnosis-code: TIDAL_RECLAIMED`、暂停为 `PhasePaused`（**不修改用户 `spec.suspend`**），透传 `TerminationGracePeriodSeconds`（潮汐池默认 `900s`）及环境变量 `KP_PREEMPTION_GRACE_SECONDS` 供训练代码捕获 `SIGTERM` 写入 `SharedVolume` Checkpoint；晚上池恢复 `Online` 时仅自动唤醒带 `TIDAL_RECLAIMED` 标记的作业；
   - **独立计数与零坏机污染**：潮汐暂停计入 `status.tidalPauseCount`，内部抢占计入 `status.preemptionCount`，**均不消耗 `spec.maxRetries` 故障重试额度**；潮汐排空或抢占驱逐绝不写入 `status.suspectedBadNodes`；
   - **活跃运行时长统计**：`status.activeRunningSeconds` + `status.activeWindowStart` 仅累计真实运行秒数，避免白天暂停 13 小时误触 `spec.maxRuntimeSeconds` 超时强杀。
2. **`RLJob`（`modules/rl`）**：
   - 监听 `rollout` 与 `trainer` 所属资源池，任一角色池进入 `Draining`/`Offline` 时同步暂停、删除角色 Pod 并调用 `releaseEnvClaim` 归还常驻 CPU `SandboxClaim`，避免白天白占沙箱并发；池恢复 `Online` 后自动重建角色并从 `SharedVolume` 恢复权重；
   - 新增 `spec.queue`（接入 Kueue 排队）与 `spec.maxRetries`、`spec.terminationGracePeriodSeconds` 及抢占自动重启（不直接终态 `Failed`）。
3. **`InferService`（`modules/infer`）**：
   - `ValidatePoolAccessWithOptions` 默认拒绝常规 `InferService` 投递到潮汐池；仅允许配置了 `allowPreemptible: true`（或显式纳入 `allowedWorkloads` 且开启 `allowPreemptible`）的离线/可抢占推理服务；
   - 潮汐池退出开放窗时自动触发 `ScaledDown=true`（结合 `DrainSeconds` 摘除服务流量并缩容至 `0`），开放窗恢复后自动拉起。
4. **`DevBox` 与 `SandboxPool`**：默认被 `ValidatePoolAccessWithOptions` 禁止使用潮汐池（除非管理员在 `allowedWorkloads` 显式放行）。
5. **`Image`（`modules/image`）**：`ClusterImage` 预热 `DaemonSet` 默认携带全容忍（`TolerationOpExists`），节点夜间带 `node-warming` 入群后可提前拉取高频训练镜像。
6. **`Metering` & `Inventory` & `kubeport-cloud`**：
   - `modules/metering` 在 Pod 排空删净后自动停表；
   - `apiserver/inventory` 在潮汐池非 `Online` 时自动上报 `freeGPU: 0, startable: 0` 并透传 `availabilityKind` / `availabilityState` / `nextTransitionAt`；
   - `kubeport-cloud` `CountSellableNodes` 自动排除 `Tidal`（除非显式 `allowAutoAllocate: true`）与 `spot` 池。

---

## 7. 单集群执行面与跨集群编排边界

遵照 KubePort **单集群自治底座 vs 多集群编排面解耦**原则：
- **单集群侧（本文档已实现范围）**：负责物理隔离、Cron/指令状态机收敛、Kueue 动态配额与限流、工作负载优雅存盘挂起/自动续训，并在全池零负载与零卷挂载时置位 `Condition PoolDrained=True`；
- **跨集群基础设施侧（外部编排器 / 后续 `kubeport-cloud` 联动）**：监听 Cluster A 的 `PoolDrained=True` 后执行物理节点排空离群（`delete node`）、基础设施切换并加入推理集群 B；晚上推理集群缩容清机后，携潮汐标签与 `node-warming` 污点把节点加回 Cluster A（如需动态提前借机/延期归还，只需 `PATCH ResourcePool.spec.availability.desiredState`）。

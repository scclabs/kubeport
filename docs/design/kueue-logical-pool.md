# 统一 Kueue 逻辑保底资源池、Spot 瀑布流与潮汐调度架构设计

- **所属模块**：`apis/workspace` / `apis/metering` / `apis/wellknown`（跨模块契约）、`pkg/kubeutil`（无状态调度与准入守卫）、`modules/workspace`（`Workspace` / `ResourcePool` / `InstanceType` 与 `CohortProjectionReconciler` 内部投影 Kueue `v1beta2` `Cohort`/`ResourceFlavor`/`ClusterQueue`/`LocalQueue`）、`modules/devbox` / `modules/train` / `modules/infer` / `modules/rl`（工作负载解耦与默认入队）、`modules/metering`（真实落地供给归因）、`apiserver/inventory`（逻辑容量视图）、`kubeport-cloud`（按卡逻辑保底合约与超额核销）
- **核心设计原则**：**全面采用统一公有云模式与 100% Kueue 逻辑保底（零物理节点租户硬绑定）——以 `ResourceFlavor` 表达“硬件卡型 × RDMA × 供给形态（`ondemand` / `tidal` / `iaas-spot`）”，由控制器内部投影全局根 Kueue `Cohort`（`root-gpu-pool`）单点承载公共弹性配额（扣减 `ResourcePool.status.hotSpareGPU` N+1 热备）与动态潮汐总容量，每个 `Workspace` 直接维护 `ondemand`（保底+弹性合一）与 `spot`（瀑布流）及可选 `subQueues` 托管队列（不再独立暴露 `Queue` 与 `ComputeCohort` CRD）。私有化场景直接复用同一底座，通过 `lendingLimit`、低价/免费 `spot` 填谷与内部预算钱包实现 90%+ 利用率与预算分配。**

---

## 1. 第一性原理与设计收敛

### 1.1 为什么全面转向“零节点硬绑定 + Kueue 逻辑保底”？

传统“把固定物理机按标签划给专属 `ResourcePool`”的硬绑定模式存在三大结构性痛点：
1. **坏卡减容不可自愈**：一旦某台 8 卡机器因 Xid 掉卡或光模块故障进入 `NotReady`，绑定该池的租户立刻损失 8 张可用卡，必须人工重划节点；
2. **整机起购颗粒度过粗**：无法按 1 卡 / 2 卡 / 4 卡向中小客户售卖保底配额，且退订时需等待节点清零才可释放；
3. **跨池碎片与溢出冲突**：若把业务队列拆分成“按卡型公共 CQ + 按租户弹性 CQ”，或 Pod 硬编码了底层池的 `nodeSelector`，则保底与弹性割裂、Spot 跨池瀑布流也因标签冲突而无法落地。

### 1.2 为什么公有云与私有化统一采用同一调度模型？

| 业务诉求 | 统一逻辑保底模型下的解法 | 说明 |
| :--- | :--- | :--- |
| **公有云商业售卖** | 逻辑保底 `guaranteedGPUs` + `lendingLimit: 0`（独享零等待）或 `nil`（标准可出借） + `maxPriorityThreshold: -100` | 全价弹性互不抢占，仅允许全价借用驱逐 Spot/Tidal |
| **私有化团队高利用率** | 团队间 `lendingLimit: nil`（闲置 100% 出借）+ 低价/免费 `spot` 填谷 + 夜间潮汐并网 | 空闲保底随时借出、需要时 `reclaimWithinCohort: Any` 秒级收回，利用率拉升至 90%+ |
| **私有化预算与公平控制** | 配合 `kubeport-cloud` 内部钱包配额 + 阶梯费率（`ondemand=1x, tidal=0.3x, spot=0.1x/0`）+ `borrowLimitGPUs` | 价格杠杆与硬借用上限比调度层 FairSharing 更能治本，避免“先占坑空占”且无需维护双抢占引擎 |

---

## 2. 四层解耦架构全景

```mermaid
flowchart TB
    subgraph L1["1. 租户工作空间层 (Workspace · 内建队列与可选 subQueues)"]
        WS["Workspace (如 ws-alpha)<br/>spec.computeQuotas: [h800-rdma: guaranteed=16, borrow=32]<br/>spec.spotQuota: [h800-rdma: borrow=32, tidal=true]"]
        LQ1["LocalQueue: ondemand<br/>(DevBox / InferService / 正价 TrainJob·RLJob)"]
        LQ2["LocalQueue: spot<br/>(preemptible TrainJob·RLJob·Benchmark / 离线推理)<br/>硬禁止 DevBox 与非抢占 InferService"]
        WS -- WorkspaceReconciler 自动投影 --> LQ1 & LQ2
    end

    subgraph L2["2. Kueue v1beta2 逻辑配额与内部 Cohort 投影层"]
        CQ1["ClusterQueue: ws-alpha-ondemand<br/>单 resourceGroup 挂载全部授权卡型 *-ondemand Flavor<br/>nominalQuota=16 (纯弹性=0), borrowingLimit=32, lendingLimit=nil/0<br/>reclaim: Any | borrow: LowerPriority (maxPriorityThreshold: -100)"]
        CQ2["ClusterQueue: ws-alpha-spot<br/>单 resourceGroup 瀑布流: ondemand → tidal → iaas-spot<br/>nominalQuota=0, borrowingLimit=32 | preemption: Never<br/>flavorFungibility: MayStopSearch / TryNextFlavor"]
        COH["CohortProjectionReconciler ──► Kueue Cohort (v1beta2)<br/>root-gpu-pool (直接汇总 Node + ResourcePool + Workspace)<br/>• h800-rdma-ondemand: 公共弹性 = max(0, 健康卡 - hotSpareGPU - Σ保底)<br/>• h800-rdma-tidal: 实时潮汐在线卡 (PreDrain/Offline 自动归 0)<br/>• h800-rdma-iaas-spot: 公有云竞价机扩容上限"]
        LQ1 --> CQ1 --> COH
        LQ2 --> CQ2 --> COH
    end

    subgraph L3["3. 互斥 ResourceFlavor (1:1 映射 硬件族 × 供给形态)"]
        RF1["h800-rdma-ondemand<br/>gpu=h800, rdma=true, provisioning=ondemand"]
        RF2["h800-rdma-tidal<br/>gpu=h800, rdma=true, provisioning=tidal<br/>nodeTaints + tolerations: tidal:NoSchedule"]
        RF3["h800-rdma-iaas-spot<br/>gpu=h800, rdma=true, provisioning=iaas-spot<br/>nodeTaints + tolerations: iaas-spot:NoSchedule"]
        COH --> RF1 & RF2 & RF3
    end

    subgraph L4["4. 物理供给与自愈层 (ResourcePool · 零租户属性)"]
        P1["常驻健康池 (含 N+1 热备)<br/>单机 Xid/NotReady 自动旁路，业务零感知"]
        P2["潮汐物理池 (昼推夜训)<br/>PreDrain(T-60m)→Draining(T-15m cordon)→Drained→Offline"]
        P3["云 IaaS Spot 节点组<br/>ProvisioningRequest + Autoscaler 按需拉起"]
        RF1 --> P1
        RF2 --> P2
        RF3 --> P3
    end
```

---

## 3. 三元互斥节点标签与 Kueue `v1beta2` 投影契约

### 3.1 唯一互斥三元标签（`apis/wellknown/labels.go`）

`Kueue` 在匹配候选 `ResourceFlavor` 时会忽略该 Flavor 未声明的节点标签键。因此严禁再使用互相独立的开关标签（如 `ondemand=true` / `spot=true`），所有计算节点必须由 `NodeHardwareProbeReconciler` 统一归一化维护以下三元键：

| 标签键（全部计算节点必有） | 取值域 | 说明 |
| :--- | :--- | :--- |
| `gpu.scclabs.dev/model` | `h800` \| `h100` \| `a100` \| `5090` \| `cpu` … | 由 `nodealloc.GPUSlug` 归一化，纯 CPU 节点统一写 `cpu` |
| `network.scclabs.dev/rdma` | `"true"` \| `"false"` | 由 `nodealloc.NodeHasRDMA` 归一化，杜绝 RDMA 作业调度至无 HCA 节点 |
| `capacity.scclabs.dev/provisioning` | **`ondemand`** \| **`tidal`** \| **`iaas-spot`** \| **`shared-devbox`** | **唯一互斥供给形态键**：任何物理机在任意时刻只归属一种供给形态 |

- **标准 Flavor 命名**：`wellknown.FlavorName(gpuSlug, rdma, provisioning)` 生成 `{gpuSlug}[-rdma]-{provisioning}`（例如 `h800-rdma-ondemand`、`h800-rdma-tidal`、`h800-rdma-iaas-spot`、`cpu-ondemand`）。
- **单 `resourceGroups[0]` 约束**：Kueue 禁止同一资源名出现在多个 `resourceGroups` 中。因此每个 `ClusterQueue` 与 `Cohort` 将所有授权硬件 Flavor 全部放入 `spec.resourceGroups[0].flavors[]`（`coveredResources: ["nvidia.com/gpu", "rdma/hca", "cpu", "memory", "ephemeral-storage"]`），由工作负载 Pod 的硬件标签（`gpu.scclabs.dev/model` + `network.scclabs.dev/rdma`）自动路由到唯一卡型族。

### 3.2 Kueue `v1beta2` 关键投影修正（`modules/workspace/pkg/tenancy/kueue.go`）

1. **`ClusterQueue.spec.cohortName` 版本感知**：Kueue `v1beta2` 将关联 Cohort 字段由 `spec.cohort` 更名为 `spec.cohortName`；投影器按协商版本精确写入（`v1beta2 -> cohortName`，`v1beta1 -> cohort`）。
2. **`ResourceFlavor` 对称污点与容忍**：`ResourceFlavor` 对 `tidal` / `iaas-spot` 同时生成 `spec.nodeTaints` 与对称 `spec.tolerations`，使多 Flavor 瀑布流可在准入时自动获得目标供给池污点容忍，同时阻断未挂载该 Flavor 的 `ondemand` 队列误入。
3. **`nominalQuota: 0` 一等公民**：纯弹性租户（`guaranteedGPUs: 0`）与 `spot` 队列必须在 `ClusterQueue` 保留 `nominalQuota: 0`（严禁改写为 `1`），并准确投影 `borrowingLimit` 与可选 `lendingLimit`（允许 `0`）。

---

## 4. 五级 `PriorityClass` 与精准单向抢占边界

平滑兼容 KubePort 既有优先级体系，仅在 `kp-train (1000)` 与 `kp-spot-opportunistic (-1000)` 之间增量引入 **`kp-tidal-batch (-500)`**，并以 **`maxPriorityThreshold = -100`** 作为全价保护线：

| PriorityClass 名称 | 数值 | `preemptionPolicy` | 默认队列 | 抢占行为（保护线 `-100`） |
| :--- | :---: | :--- | :--- | :--- |
| **`kp-infer-high`** | `10000` | `PreemptLowerPriority` | `ondemand` | **$> -100$**：保底内秒级收回外借；借用时只驱逐 $\le -100$，绝不误杀同级全价 |
| **`kp-devbox`** | `5000` | `PreemptLowerPriority` | `ondemand` | **$> -100$**：同上；交互式开发机严禁进入 `spot` 队列 |
| **`kp-train`** | `1000` | `PreemptLowerPriority` | `ondemand` | **$> -100$**：常规全价训练，相互隔离互不抢占 |
| *(未显式指定/默认)* | `0` | `PreemptLowerPriority` | `ondemand` | **$> -100$**：兼容无显式优先级的存量全价负载 |
| **`kp-tidal-batch`** *(新增)* | **`-500`** | `PreemptLowerPriority` | `spot`（潮汐偏好） | **$\le -100$**：夜间优先于 `-1000` Spot；借用常驻闲置卡时全价到来即刻退让 |
| **`kp-spot-opportunistic`** | **`-1000`** | `Never` | `spot` | **$\le -100$**：强制锁定且自身永不抢占，被驱逐后自动重入队列 |

在 `cq-<ws>-ondemand` 上配置：
```yaml
preemption:
  withinClusterQueue: LowerPriority
  reclaimWithinCohort: Any
  borrowWithinCohort:
    policy: LowerPriority
    maxPriorityThreshold: -100
```
**效果证明**：即便是 `nominalQuota: 0` 的纯弹性全价租户发起借用，也能立刻驱逐正在占用空闲卡的 `kp-tidal-batch (-500)` 与 `kp-spot-opportunistic (-1000)`（均 $\le -100$），同时绝对不会误杀任何其他租户正在运行的 `default (0)` / `kp-train (1000)` / `kp-devbox (5000)` / `kp-infer-high (10000)` 全价负载。

---

## 5. CRD 模型设计与容量安全不变量

### 5.1 `CohortProjectionReconciler`（内部根 Cohort 合成与热备守卫）

集群不再暴露独立的 `ComputeCohort` CRD，改为由 `CohortProjectionReconciler` 直接聚合全集群健康 `Node`、`ResourcePool` 与 `Workspace` 配额声明，在内部自动投影为 Kueue 根 `Cohort`（`root-gpu-pool`）与全量关联 `ResourceFlavor`：

- **容量安全不变量**（按硬件族 `(gpuModel, rdma)` 独立校验）：
  $$\sum_{\text{ws} \in \text{Cohort}} G_{\text{ws}} + E_{\text{cohort}} \le C_{\text{healthy}} - R_{\text{hotSpare}}$$
  其中 $C_{\text{healthy}}$ 为满足 `Ready && !Unschedulable && !HasTaint(node-warming)` 的常规池物理卡数，$R_{\text{hotSpare}}$ 汇总各 `ResourcePool.status.hotSpareGPU`：
  1. **单机故障（故障卡 $\le R_{\text{hotSpare}}$）**：热备池自动吸收，租户保底与公共弹性额度零折损（`CapacityInvariantHeld=True`）；
  2. **连片故障突破热备（$C_{\text{healthy}} - R_{\text{hotSpare}} < \sum G_{\text{ws}} \le C_{\text{healthy}}$）**：自动将根 `Cohort` 公共弹性配额 $E_{\text{cohort}}$ 刹车压降至 $C_{\text{healthy}} - \sum G_{\text{ws}}$，阻止新弹性/Spot 假准入；
  3. **极端缺卡（$C_{\text{healthy}} < \sum G_{\text{ws}}$）**：$E_{\text{cohort}} = 0$、`CapacityInvariantHeld=False`，记录告警事件并触发扩容提示。
- **潮汐容量单点真相**：所有潮汐池 `status.schedulableGPU` 由 `CohortProjectionReconciler` 唯一汇总投影到 Kueue 根 `Cohort` 下 `*-tidal` Flavor 的弹性配额中，彻底消除旧版多租户 `DynamicPool` 造成的 N 倍配额虚增。
- **未来演进（Kueue v0.20+ DQO）**：纯函数计算包 `modules/workspace/pkg/capacity` 与 Kueue 写入层解耦，未来可直接切换至 `CapacityProvider` 对接原生 DQO。

### 5.2 `Workspace` 逻辑保底与内建双队列/子队列

不再暴露独立 `Queue` CRD。每个 `Workspace` 由 `WorkspaceReconciler` 直接在 `{ws}` Namespace 维护以下 Kueue 队列pair（队列实时状态投影至 `Workspace.status.queues[]`）：
- **内建 `ondemand` 队列（`queueClass: OnDemand`）**：包含该 Workspace 可用的全部 `*-ondemand` Flavor，按 `spec.computeQuotas` 写入 `nominalQuota`（未声明为 `0`）、`borrowLimit` 与 `lendingLimit`；
- **内建 `spot` 队列（`queueClass: Spot`）**：受 `spec.spotQuota` 控制，对每个硬件族按 `*-ondemand → *-tidal → *-iaas-spot` 瀑布流排序，`nominalQuota: 0`、`flavorFungibility: {whenCanBorrow: MayStopSearch, whenCanPreempt: TryNextFlavor}`、抢占全 `Never`；
- **可选 `spec.subQueues[]`**：当工作空间内部需要划分不同业务组子队列时，声明 `WorkspaceSubQueue`（`name` / `queueClass` / `borrowLimitByFlavor`），由同一 reconciler 直接投影独立 `ClusterQueue` + `LocalQueue`。

---

## 6. 潮汐四阶段闭环与工作负载无感解耦

1. **Stage 01 物理硬隔离**：潮汐节点原子带 `capacity.scclabs.dev/provisioning=tidal` 与 `workspace.scclabs.dev/tidal=true:NoSchedule`；`cq-<ws>-ondemand` 不包含 `*-tidal` Flavor。
2. **Stage 02 根 Cohort 实时同步**：`CohortProjectionReconciler` 监听 `ResourcePool` 与 `Node`，将实时可用卡数同步至根 `Cohort` 的 `*-tidal` 配额。
3. **Stage 03 门禁冻结（T−60m `PreDrain`）**：`ResourcePool` 进入 `PreDrain` 时 `schedulableGPU` 置 `0` → 根 `Cohort` `*-tidal` 配额即刻归 `0`（不驱逐在跑任务，彻底拦截新任务准入）；作业如配置 `maxRuntimeSeconds`，控制器自动写入 `kueue.x-k8s.io/max-exec-time-seconds` 标签约束窗口上限。
4. **Stage 04 优雅排空与跨池自动续训（T−15m `Draining`）**：
   - `ResourcePoolReconciler` 对潮汐节点执行 `cordon` 并打标 `workspace.scclabs.dev/tidal-cordoned=<pool>`（次晚通过 `NodeWarmingReady` 后仅对带该注解节点 `uncordon`，绝不误解封坏机）；
   - `TrainJob` / `RLJob` 捕获 `SIGTERM` 写入共享 Checkpoint 后，对走 `spot` 多 Flavor 队列的作业直接释放旧 `PodGroup` Workload 并递增 `Attempt` 重新排队至 `lq-spot`：**若白昼常规池有空卡或开启了 `iaas-spot`，Kueue 立即跨池无缝续训；若白昼满载则静默等待至晚间自动拉起**。

### 工作负载 Placement 解耦（消除跨 Flavor 溢出冲突）

Pod 在使用逻辑队列（未指定物理独占池，或投递至 `spot` 多 Flavor 队列）时，**只注入硬件选择器**：
- `gpu.scclabs.dev/model: <slug>`（纯 CPU 为 `cpu`）
- `network.scclabs.dev/rdma: "true" | "false"`

**严禁把 `capacity.scclabs.dev/provisioning` 写死在 Pod `nodeSelector` 上**，供给形态选择与污点容忍完全交由 Kueue 准入时根据选中的 `ResourceFlavor` 自动注入。同时，`kp-apiserver` 与各控制器执行默认入队（`preemptible -> spot`，否则 `ondemand`）与硬性护栏（禁止 `DevBox` 与非抢占 `InferService` 进入 `spot`、禁止 `spot` 作业提权至 $> -100$）。

---

## 7. 计量归因、防碎片剩余可启动容量与 `kubeport-cloud` 衔接

1. **物理计量双维度（`apis/metering` + `modules/metering`）**：`UsageRecordSpec` 扩展 `queueClass`（`ondemand | spot`）与 `actualProvisioning`（从落点 Node 实时采集 `ondemand | tidal | iaas-spot`），既保证对客户按队列契约结算，又支持平台精细核算沉没闲置毛利与云 IaaS 成本。
2. **RDMA 感知的规格自动推导（`pkg/nodealloc` + `modules/workspace`）**：节点探测在普通规格（`gpu-{slug}-{n}x`）基础上，当节点启用 RDMA（`network.scclabs.dev/rdma=true`）时同步合成带高速互联标识的规格（`gpu-{slug}-rdma-{n}x`，`spec.rdma: true`），确保租户保底/借用配额的 `(gpuModel, rdma)` 维度与实例规格 `InstanceType` 一一对齐。
3. **防碎片按节点离散槽位与 Spot 可抢占核算（`modules/workspace` + `apiserver/inventory`）**：
   - `ResourcePoolReconciler` 维护 `ResourcePool.status.nodeSlots`（各节点空闲 CPU/内存/GPU，与按稳态按需语义剥离出 `reclaimableSpotGPU`——仅统计普通按需节点上可被按需/保底工作负载抢占的 `kp-spot-opportunistic` / Spot-Tidal Pod）与 `status.hotSpareGPU`；
   - `WorkspaceReconciler` 持续汇总工作空间内活跃的非 Spot GPU Pod 用量写入 `Workspace.status.allocatedGPUs[familyKey]`，与 `ComputeQuota`（`guaranteedGPUs + borrowLimitGPUs`）计算逻辑配额余量 `remainingGPUs`；
   - 对于任意 `InstanceType`（单实例需 `g` 卡），结合工作空间允许访问的资源池节点槽位执行离散装箱与逻辑配额交集：
     $$\text{Startable}(w, t) = \min\Big(\lfloor \frac{\text{WorkspaceQuotaRemaining}(w, t)}{g} \rfloor,\ \sum_{n \in \text{allowed}(w)} \text{DiscreteFit}(n, t) + \text{ReclaimableSpotSlots}(w, t)\Big)$$
   - `GET /v1/inventory?workspace={ws}` 与 `GET /v1/workspaces/{workspace}/capacity` 对每个规格输出三态可用性（`instanceTypes[]`）：
     - `available`：`startable > 0`，可立即调度启动；
     - `queue_required`：`startable == 0` 且单实例规格未超过工作空间最大配额上限（集群忙碌、多卡跨节点碎片化或工作空间当前配额暂满），提交后进入 Kueue `LocalQueue` 排队等待；
     - `exceeds_quota`：`g > ceilingGPUs`（工作空间逻辑配额上限为 0 或小于单实例所需卡数），前端直接禁选。
4. **`kubeport-cloud` 按卡购买逻辑保底**：支持按卡起购/续费/退订（通过 `ResourcePool.status` 扣减 `hotSpareGPU` 与已分配 `Workspace.spec.computeQuotas` 校验可售保证余量，幂等 `PATCH Workspace.spec.computeQuotas`），并在账单核销中区分保底内核销与超额弹性计费。

---

## 8. 典型配置参考清单（Kueue `v1beta2`）

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: ResourcePool
metadata:
  name: elastic-h800-rdma
spec:
  displayName: "H800 RDMA 按需物理池"
  provisioning: ondemand
  gpuModel: h800
  rdmaEnabled: true
---
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: ws-alpha
spec:
  displayName: "Alpha 研发团队"
  computeQuotas:
    - gpuModel: h800
      rdma: true
      guaranteedGPUs: 16          # 保底 16 卡（纯弹性租户填 0）
      borrowLimitGPUs: 32         # 最高再借 32 卡弹性
  spotQuota:
    enabled: true
    allowTidal: true
    allowIaaSSpot: true
    borrowLimitByFlavor:
      h800-rdma: 32
  subQueues:
    - name: train-high
      queueClass: OnDemand
      borrowLimitByFlavor:
        h800-rdma: 16
```

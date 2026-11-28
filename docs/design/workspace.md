# 工作空间与统一算力调度模块架构设计（`modules/workspace`）

- **API Group / Version**：`workspace.scclabs.dev/v1alpha1`（4 个 CRD：`Workspace`、`ResourcePool`、`InstanceType`、`SSHKey`）
- **核心设计第一性原理**：**集群层专注确定性物理与 Kueue 逻辑资源投影（零用户账号/定价/包节点物理绑定）；以单一 `Workspace` 为唯一租户隔离边界，以 `ResourcePool` 表达物理节点归属、供给分层与昼夜潮汐生命周期，以 `InstanceType` 表达离散硬件规格向量与单节点可启动槽位（`Startable`），并通过内建 `CohortProjectionReconciler` 自动投影集群唯一根 Kueue `Cohort`（`root-gpu-pool`）实现保底配额承诺、N+1 热备扣减与跨空间弹性借用。**
- **底层生态协同**：Kubernetes Namespace / `ResourceQuota` / `NetworkPolicy`、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)（`ClusterQueue` / `LocalQueue` / `ResourceFlavor` / `Cohort`，支持 `v1beta1` 与 `v1beta2` 运行时协商）、Node Taints & Labels、OpenSSH AuthorizedKeys Secret

---

## 1. 源码目录布局与控制器职责

```text
apis/workspace/v1alpha1/
  types.go                        # Workspace, ResourcePool, InstanceType, SSHKey 及 Embedded Quotas / Network / Availability Spec
modules/workspace/
  AGENTS.md                       # 模块契约与依赖边界
  pkg/
    capacity/capacity.go          # N+1 热备安全不变量校验、离散可启动数 Startable 计算、Cohort / Workspace 队列规格推导
    tenancy/
      tenancy.go                  # Namespace / ResourceQuota / kp-ws-baseline-ingress NetworkPolicy / AuthorizedKeys 渲染
      kueue.go                    # Kueue API 版本探测与 ResourceFlavor / Cohort / ClusterQueue / LocalQueue 投影
      sshkey.go                   # OpenSSH 公钥解析、指纹计算与格式校验
  controller/
    register.go                   # 注册五个 Reconciler，维持五级标准 PriorityClass
    workspace_controller.go       # WorkspaceReconciler: 隔离命名空间、配额、基线策略、SSHKey、ondemand/spot/subQueues 投影
    cohort_controller.go          # CohortProjectionReconciler: 聚合并投影唯一根 Kueue Cohort (root-gpu-pool) 与 ResourceFlavor
    resourcepool_controller.go    # ResourcePoolReconciler: 物理节点纳管、独占 Taint 同步、N+1 热备与 Tidal 潮汐状态机
    instancetype_controller.go    # InstanceTypeReconciler: 硬件规格校验与状态发布
    hardware_probe.go             # NodeHardwareProbeReconciler: 自动探测同构节点合成 elastic-* ResourcePool 与 InstanceType
    sshkey_controller.go          # SSHKeyReconciler: 校验公钥指纹并通知 WorkspaceReconciler 热更新 Secret
```

---

## 2. 单一 `Workspace` 物理隔离边界

`Workspace`（Cluster-Scoped）是 KubePort 唯一的租户与项目隔离边界（多租户用户、角色与成员授权由上层 [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud) 统一管理，单集群底座仅专注物理隔离与配额边界）：

1. **运行时与构建命名空间投影**：`WorkspaceReconciler` 1:1 物化工作空间命名空间 `{name}`（携带 `workspace.scclabs.dev/name` 标签，通过 `wellknown.WorkspaceNamespace` 解析）并附加 finalizer，确保命名空间下托管对象全部清理后才放行删除。
2. **物理配额上限与保盘冻结（`:suspend` / `:unsuspend`）**：
   - 创建并持续调谐命名空间级 `ResourceQuota`，约束 `pods`（`spec.quota.maxPods`）与 `requests.storage`（`spec.quota.maxStorageGiB`）；专属网关数量上限 `spec.quota.maxDedicatedGateways` 由 `modules/gateway` 读取强制执行；
   - 当上层平台因欠费/风控设置 `spec.suspend: true`（或调用 `POST /v1/workspaces/{ws}:suspend`）时，将 `ResourceQuota.spec.hard["pods"]` 收紧为 `"0"` 阻断算力 Pod 调度并级联休眠运行中 `DevBox`，同时**完整保留全部 PVC 与持久化数据盘**。
3. **基准入站隔离与出站网络策略（`spec.network`）**：
   - 默认生成 `kp-ws-baseline-ingress` Kubernetes `NetworkPolicy` 阻断跨工作空间 Pod 东西向互访（除非显式设置 `spec.network.isolateCrossWorkspace: false`），同时放行同空间通信、`kubeport-system` 控制面与授权网关；
   - `spec.network` 声明出站模式（`AllowAll` / `Allowlist` / `Blocklist` / `DenyAll`）、CIDR/域名黑白名单及网关访问模式（`Shared` / `Dedicated`），由 `modules/gateway` 联合编译为 Cilium / NetworkPolicy 规则与网关 ACL。
4. **工作空间 SSH 公钥聚合（`SSHKey`）**：
   - 团队成员在 `{workspace}` 下提交 `SSHKey` 对象后，`SSHKeyReconciler` 计算并写入 SHA-256 指纹，`WorkspaceReconciler` 将其汇总写入工作空间 Secret `kubeport-ssh-authorized-keys`（`wellknown.DevBoxAuthorizedKeysSecret`），供所有 `DevBox` 热重载免密登录。

---

## 3. 100% Kueue 逻辑保底配额、统一 Cohort 与 Spot 瀑布流

KubePort 采用全 Kueue 逻辑保底配额模型：通过 **`Workspace` 声明逻辑配额与队列 + `CohortProjectionReconciler` 单点投影统一根 Cohort** 同时实现保底确定性与跨空间高利用率（物理服务器仅由 `ResourcePool` 描述硬件拓扑与供给分层，不与单个租户硬绑定）：

```mermaid
graph TB
    Nodes["物理节点 (Label: gpu.scclabs.dev/model × network.scclabs.dev/rdma × capacity.scclabs.dev/provisioning)"]
    Pools["ResourcePool (ondemand / tidal / iaas-spot / shared-devbox)<br/>统计 HealthyNodes / HotSpareGPU / NodeSlots"]
    RootCohort["Kueue 根 Cohort: root-gpu-pool (CohortProjectionReconciler)<br/>按各 ResourceFlavor 聚合扣除 N+1 热备后的有效共享弹性与潮汐总配额"]

    subgraph "Workspace A (如 team-nlp)"
        OD_A["ondemand ClusterQueue / LocalQueue<br/>nominalQuota = spec.computeQuotas[] (guaranteedGPUs)<br/>borrowLimitGPUs · maxPriorityThreshold = -100"]
        Spot_A["spot ClusterQueue / LocalQueue<br/>零保底 · allowTidal / allowIaaSSpot 瀑布流借用"]
        Sub_A["可选 spec.subQueues[] (如 eval)"]
    end

    Nodes --> Pools --> RootCohort
    RootCohort <-->|"闲时借用 / 仅向下抢占 (<= -100)"| OD_A
    RootCohort -->|"机会式瀑布流填谷"| Spot_A
    RootCohort <--> Sub_A
```

### 3.1 统一根 Cohort、四维互斥供给标签与 N+1 热备保护

1. **供给分层标签与 `ResourceFlavor`**：节点依据 `gpu.scclabs.dev/model`、`network.scclabs.dev/rdma` 与四态互斥标签 `capacity.scclabs.dev/provisioning`（`ondemand` | `tidal` | `iaas-spot` | `shared-devbox`）映射到对应的 Kueue `ResourceFlavor`。
2. **N+1 硬件热备安全不变量（`pkg/capacity`）**：
   - 每个 `ResourcePool` 可通过 `spec.hotSpareNodes` 声明整机热备余量，控制器统计健康节点并计算 `status.hotSpareGPU`；
   - `CohortProjectionReconciler` 计算 `EffectiveCohortGPUs = max(0, (schedulableGPUs - hotSpareGPU) - totalReservedByWorkspaces)` 与可售卖保底上限 `SellableGuaranteeGPUs`——既保证 `Workspace.spec.computeQuotas` 保底承诺不被单机硬件故障击穿，也为上层 `kubeport-cloud` 的 GPU 保底订单 `:quote` 与入账校验提供真实集群库存基线。
3. **Kueue 多版本运行时自适应（`tenancy.ResolveVersions`）**：
   - 自动探测集群实际注册的 `kueue.x-k8s.io/v1beta2` 或 `v1beta1` API（并按需区分 `v1beta2` 的 `ClusterQueue.spec.cohortName` 与 `v1beta1` 的 `spec.cohort`）；若集群未安装 Kueue CRD，`WorkspaceReconciler` 与 `CohortProjectionReconciler` 均优雅降级并在 Condition 如实上报，工作负载直接走默认 `kube-scheduler` 调度。

### 3.2 内建托管队列（`ondemand` / `spot` / `subQueues`）与单向抢占铁律

- **默认队列化与 `ondemand` 安全借用**：
  - `WorkspaceReconciler` 为每个工作空间投影一对核心队列 **`ondemand`**（按 `spec.computeQuotas[]` 配置各卡型 `nominalQuota` 保底、借用上限与出借上限）和 **`spot`**（当 `spotQuota.enabled != false` 时生成，零保底，按顺序从同代弹性空余、`tidal` 潮汐池、`iaas-spot` 云抢占池接入瀑布流闲时算力），以及可选自定义 `spec.subQueues[]`（全部实时状态写回 `Workspace.status.queues[]`）；
  - `ondemand` 队列配置 `withinClusterQueue: LowerPriority`、`reclaimWithinCohort: Any` 与 `borrowWithinCohort: {policy: LowerPriority, maxPriorityThreshold: -100}`：**只有优先级 `<= -100` 的 `tidal` / `spot` 任务可被其他团队归还算力或低优先级让路时抢占**，任何团队的全价 `ondemand` 在运行作业（`>= 1000`）之间绝不互相强杀。
- **平台五级标准 `PriorityClass`（`charts/kp-cluster/templates/priorityclasses.yaml`）**：

| `PriorityClass` 名称 | 优先级数值 | Preemption Policy | 典型工作负载定位 |
| :--- | :---: | :--- | :--- |
| **`kp-infer-high`** | `10000` | `PreemptLowerPriority` | 在线 `InferService` 推理服务（最高 SLA，禁止低优抢占） |
| **`kp-devbox`** | `5000` | `PreemptLowerPriority` | 交互式 `DevBox` 开发机（禁止提交到 `spot` 队列） |
| **`kp-train`** | `1000` | `PreemptLowerPriority` | 常规 `TrainJob` / `TrainJobGroup` / `RLJob` |
| **`kp-tidal-batch`** | `-500` | `PreemptLowerPriority` | 夜间潮汐池批处理任务（可优先使用潮汐池并让位给全价按需任务） |
| **`kp-spot-opportunistic`** | `-1000` | `Never` | 开启 `preemptible: true` 的低优抢占式训练/压测任务（零抢占他者能力） |

---

## 4. `ResourcePool` 物理池治理、昼夜潮汐状态机与硬件自动探测

### 4.1 物理节点归属、离散槽位（`Startable`）与同构硬件探测

1. **物理池划分与独占隔离**：`ResourcePool` 描述一组具备确定物理特征的节点集合（`spec.nodeSelector`、`spec.gpuModel`、`spec.rdmaEnabled`、`spec.provisioning`、`spec.taints`）：
   - 独占池（携带 `taints` 或独立池标签 `kubeport.scclabs.dev/pool`）由 `ResourcePoolReconciler` 自动将池污点同步到匹配 `Node` 并通过 finalizer 在删除时安全摘除；
   - `ResourcePoolReconciler` 实时扫描匹配节点上已调度 Pod，按每个物理节点分别计算精确剩余资源与可用 Spot 抢占余量（`nodeSlots[]`：`freeGPU` / `reclaimableSpotGPU` / `freeCPU` / `freeMemoryGiB`），确保 `apiserver` 与 `kpctl` 计算 `InstanceType` 的**离散整机可启动数（`Startable`）**绝不被跨机零碎空卡总数误导。
2. **零配置硬件自动探测（`NodeHardwareProbeReconciler`）**：
   - 自动发现未归属显式独占/潮汐池的工作节点（标注 `kubeport.scclabs.dev/auto-pool`），按同构 `(GPU 型号, RDMA 能力)` 合成共享 `elastic-*` `ResourcePool` 与切分标准 `InstanceType` 规格（如 0/1/2/4/8 卡）。

### 4.2 昼夜潮汐资源池状态机（`spec.availability.kind: Tidal`）

面向白天对外提供独立算力/推理、夜间窗口（如 21:00–07:30）释放用于大模型异步训练的昼夜复用物理集群，`ResourcePool.spec.availability` 提供完整声明式排空闭环：

```mermaid
stateDiagram-v2
    [*] --> Online: 进入 OnlineCron / desiredState=Online<br/>移除潮汐隔离污点并纳入 Cohort 潮汐配额
    Online --> PreDrain: 到达 DrainStartCron 预警窗口<br/>通知新任务停止进入 · 注入 tidal-draining 污点
    PreDrain --> Draining: 执行潮汐 Cordon (setTidalCordonOnNode)<br/>触发运行中 TrainJob/RLJob 优雅 Checkpoint (TIDAL_RECLAIMED)
    Draining --> Offline: drainingWorkloads == 0 或到达 GracePeriod / OfflineCron<br/>全部训练 Pod 清零归还物理整机
    Offline --> Online: 次日夜间窗口开启，节点健康探活通过后自动并网续训
```

- 与普通 `iaas-spot` 的核心正交特性：潮汐池节点处于夜间窗口期时整批稳定运行，但在 `DrainStartCron` 前 `PreDrainSeconds` 发出确定性预警窗口；受影响 `TrainJob` 因 `TIDAL_RECLAIMED` 优雅释放时**不消耗 `spec.maxRetries` 故障重试预算**且不污染 `suspectedBadNodes`，并在下一可用窗口由控制器重新拉起从 `KP_CHECKPOINT_PATH` 自动续训。

---

## 5. 分层验证矩阵

- **L0 纯函数单测（`pkg/capacity`、`pkg/tenancy`）**：验证 N+1 热备安全不变量、`SellableGuaranteeGPUs`、单节点离散空卡及 Spot 可抢占槽位聚合、`tenancy.ResolveVersions`（`v1beta2` `cohortName` vs `v1beta1` `cohort` 渲染）、`ondemand` `maxPriorityThreshold: -100` 单向抢占配置、`kp-ws-baseline-ingress` 策略及 OpenSSH 公钥指纹校验。
- **L1 EnvTest 集成测试（`controller/`，`//go:build integration`）**：验证 `Workspace` 命名空间/配额/`suspend` 级联冻结、Kueue `ClusterQueue`/`LocalQueue`/根 `Cohort` 动态投影与清理、`ResourcePool` 独占污点管理与 Tidal 排空状态机、`NodeHardwareProbeReconciler` 合成 `elastic-*` 池与 5 级 `PriorityClass`。
- **L2 Kind 端到端闭环测试（`test/e2e`）**：在真实 kubelet + RBAC 下验证 `Workspace` 创建、`DevBox` 调度就绪与 `:suspend`/清理全链路。

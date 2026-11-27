# 租户工作空间与算力池化模块详细架构设计（`modules/workspace`）

- **API Group / Version**：`workspace.scclabs.dev/v1alpha1`
- **统一逻辑保底总体演进**：面向零物理节点硬绑定、`ComputeCohort`、三元互斥节点标签及托管 `ondemand`/`spot` 双队列的总体架构，请参见 [统一 Kueue 逻辑保底资源池、Spot 瀑布流与潮汐调度设计](./kueue-logical-pool.md)。
- **前身子项目与原始设计来源**：合并 `wutz/workspace` 节点规格推导与实时可启动数思想、二维权限配置与两层算力资源模型，并在资源组分级治理方面协同 [资源组分级治理设计](./resource-group.md)
- **底层生态协同**：Kubernetes Namespace / RBAC / `ResourceQuota` / `NetworkPolicy`、[Cilium](https://docs.cilium.io/en/stable/)（`modules/gateway`）、[Kueue (`kueue.x-k8s.io/v1beta2`)](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)（统一覆盖 `DevBox`/`InferService`/`TrainJob` 与多机 `PodGroup` 成组准入）、原生 `kube-scheduler`
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一定义租户隔离边界、网络策略基线、两层算力供给池化（专属池 / 共享开发机池 / 弹性与 Spot 池）、离散硬件规格探测与实时可启动槽位计算以及公平共享队列。

## 1. 原始架构继承与两层算力资源模型

完全承接原 `wutz/workspace` 的五大核心子域（**租户间网络隔离、实例规格、资源池化、资源配额、资源队列**），解耦“租户拥有哪些池的多少配额”与“单个容器启动什么硬件规格”：

```mermaid
graph TD
    subgraph "第一层：多形态物理供给池化 (ResourcePool)"
        DedPool["专属/保障资源池 (Dedicated)<br/>独占物理卡 · 支持全负载类型 · 支持跨池空闲借用"]
        SharedPool["共享开发机池 (SharedDevBox)<br/>仅允许 devbox · 单 8 卡节点最多复用 16 台<br/>可选开启 HAMi 显存硬限额保护"]
        SpotPool["弹性 / Spot 潮汐池 (Spot)<br/>空闲算力低优承载 · 被抢占支持自动重排队"]
    end

    subgraph "第二层：离散硬件规格与节点槽位引擎 (pkg/instancetype)"
        AutoClass["GPU Class 自动发现<br/>按 GPU 型号聚合节点: (Allocatable - Reserved) / GPUs"]
        IT["InstanceType (0卡 / 1卡 / 2卡 / 4卡 / 8卡整机RDMA)<br/>多代 NVIDIA 及国产/AMD 异构加速卡统一抽象"]
        FitCalc["Compute() 节点分布感知实时可启动数<br/>逐节点扣除 PodRequests 后向下取整求和"]
        AutoClass --> IT --> FitCalc
    end

    subgraph "租户空间与访问控制 (Workspace & Queue)"
        WS["Workspace (Cluster-Scoped)<br/>Namespace + RBAC + spec.network + spec.quota (含 maxDedicatedGateways) + SSH 公钥"]
        Queue["Queue -> Kueue v1beta2<br/>ClusterQueue (cohort / reclaimWithinCohort: Any) + LocalQueue"]
    end

    DedPool & SharedPool & SpotPool --> FitCalc
    DedPool & SharedPool & SpotPool --> Queue
    WS --> Queue
```

### 1.1 单一 `Workspace` 隔离与可选 Kueue `Cohort` 模型

KubePort 将传统平台中重叠的 `Tenant` 与 `Workspace` 合并为**单一集群级原语 `Workspace`（`workspace.scclabs.dev/v1alpha1`）**，以最小心智模型覆盖隔离、权限、配额与错峰借用：

```text
Platform Admin (集群管理员：管理 Node / ResourcePool / InstanceType / Workspace 及总配额)
  └── Workspace (Cluster-Scoped: 命名空间、RBAC 成员、资源池/存储池白名单、物理配额、Cohort、托管队列、冻结)
        ├── Namespace {ws} + {ws}-build (携带 workspace.scclabs.dev/name 与解析后的 workspace.scclabs.dev/cohort 标签)
        └── Queue ──► Kueue ClusterQueue (通过 status.effectiveCohort 加入 kp-cohort-{cohort}，实现跨空间空闲借用)
```

核心治理能力：
- **物理隔离与商业控制面解耦**：`kubeport` 集群侧的 `Workspace` 聚焦**纯物理与调度边界**（独立命名空间、资源池/存储池准入白名单、`ResourceQuota`、Kueue `Cohort`、托管 `Queue`、基线入站网络隔离及聚合 `SSHKey` 密钥注入）；统一用户角色（`platform_admin`/`user`）、工作空间权限控制与商业钱包已全部收敛至独立控制面 [`kubeport-cloud/`](../../kubeport-cloud/README.md)；
- **Kueue `Cohort` 错峰借用与托管队列（`spec.cohort` / `spec.managedQueues`）**：创建工作空间时 `kp-apiserver` 在集群存在 `root-gpu-pool` 时默认填充 `spec.cohort: root-gpu-pool` 并启用 `spec.managedQueues: true`，控制器解析 `status.effectiveCohort` 并同步 `status.managedQueues` 与 `ManagedQueuesReady` 条件；多个 `Workspace` 只需归属同一 cohort 即可跨工作空间共享空闲 GPU 容量；
- **保盘冻结（`spec.suspend`）与配额准入守卫**：调用 `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）置 `spec.suspend: true` 时，`ResourceQuota` 自动强制 `pods=0`、`Phase=Suspended` 同时保留全部存储 PVC 数据，解冻后无损恢复；通过 `PATCH /v1/workspaces/{ws}` 调整 `computeQuotas` 时，`kp-apiserver` 在写入前执行 N+1 `ComputeCohort` 可用容量校验。

## 2. 源码包结构与纯函数分层

```text
apis/workspace/v1alpha1/
  types.go                        # Workspace, WorkspaceNetworkSpec, WorkspaceQuota, ResourcePool, InstanceType, Queue, SSHKey
modules/workspace/
  AGENTS.md
  pkg/
    tenancy/
      tenancy.go                  # 纯函数渲染: Namespace、ResourceQuota、kp-ws-baseline-ingress NetworkPolicy
      kueue.go                    # 纯函数渲染: kueue.x-k8s.io/v1beta2 ClusterQueue (含 cohort 与 reclaimWithinCohort: Any) + LocalQueue
      sshkeys.go                  # 纯函数: OpenSSH 公钥解析 (ParseSSHKey) 与 authorized_keys 聚合 (KeyLines)
  controller/
    register.go                   # 注册所有控制面 Reconciler
    workspace_controller.go       # 调谐主空间 {ws}、cohort 标签、配额、基准入站网络隔离与 DevBoxAuthorizedKeysSecret
    resourcepool_controller.go    # 节点独占污点同步 (managed-pool-taints)、池可用性聚合与状态回写
    instancetype_controller.go    # 规格校验与协调
    hardware_probe.go             # NodeHardwareProbeReconciler: 探测节点硬件合成 elastic-* 资源池、InstanceType 与四级 PriorityClass
    queue_controller.go           # ValidatePoolAccess 跨池校验、Kueue v1beta2 ClusterQueue / LocalQueue 映射
    sshkey_controller.go          # OpenSSH 公钥 SHA256 指纹计算与 Parsed 条件写回
```

### 离散硬件自动探测与可用槽位引擎

- **`NodeHardwareProbeReconciler`（`controller/hardware_probe.go`）**：监听集群节点硬件标签，自动合成同构共享 `elastic-*` `ResourcePool` 与切分 `InstanceType`（支持整机资源规格 `spec.isResourceSpec`），并确保四级平台 `PriorityClass` 就绪；详情见 [资源组分级治理与抢占式混部设计](./resource-group.md)。
- **实时离散库存引擎（`apiserver/inventory`）**：基于 `InstanceType` 与 `ResourcePool` 计算单节点剩余槽位并汇总各规格实时 `startable` 实例数，直观解决碎片化盲区（如 2 台 8 卡机各剩 4 卡时，精确输出 **`4卡可启动: 2`，`8卡可启动: 0`**）。

## 3. 完整 CRD Schema 与多策略治理契约

### 3.1 `ResourcePool` 池模式与物理治理（`apis/workspace/v1alpha1/types.go`）

| 字段路径 | 类型 | 约束 / 默认值 | 设计语义与准入行为 |
| :--- | :--- | :--- | :--- |
| `spec.displayName` | `string` | 可选 | 资源池展示名，如 `"H800 专属训练池"`、`"A10 共享开发机池"` |
| `spec.mode` | `string` | `Enum=Dedicated;SharedDevBox`（默认 `Dedicated`） | **核心池模式**：`Dedicated` 支持全负载调度；`SharedDevBox` 仅面向 `devbox` 负载。详见 [资源组分级治理与抢占式混部设计](./resource-group.md) |
| `spec.billingMode` | `string` | `Enum=subscription;elastic;spot;free`（默认 `subscription`） | 池默认计费模式：包节点专属池用 `subscription`、自动/共享弹性池用 `elastic`；开启 `preemptible: true` 的批处理任务在 Pod 层以 `kp-spot-opportunistic` 运行；云 Spot 物理节点池使用 `spot` 并拒绝在线 `InferService` |
| `spec.nodeSelector` / `spec.taints[]` | `map` / `[]Taint` | 可选 | 物理节点选择器与排他污点；专属池自动将独占 Taint 同步至匹配节点并通过 `kubeutil.PlacementFor` 强制注入负载 Pod |
| `spec.instanceTypes[]` | `[]string` | 必填白名单 | 该池允许调度的 `InstanceType` 列表 |
| `spec.reservedForWorkspaces[]` | `[]string` | 空表示共享池 | 限定可访问该专属池的工作空间白名单 |
| `spec.rdmaEnabled` / `spec.maxIdleShutdownMinutes` | `bool` / `int32` | `false` / 可选 | 是否开启 RDMA 设备与 `IPC_LOCK` 支持；开发机默认/最大闲时自动关机约束 |
| `status.phase` / `healthyNodes` / `totalGPUs` / `usedGPUs` | 状态字段 | 控制器实时回填 | 池健康状态、节点数与资源使用汇总 |

### 3.2 `Workspace` 物理配额、网络策略与公钥聚合（`spec.network` / `spec.quota`）

- **空间物理配额与硬边界**：**严禁外部主体直接创建原生 `Pod`、`PV`、`ResourceQuota`、`NetworkPolicy` 或 `CiliumNetworkPolicy`**；多租户授权与空间归属校验由 `kubeport-cloud` 在代理层执行。
- **硬配额控制（`spec.quota`）**：包含 `maxPods`、`maxStorageGiB` 以及 **`maxDedicatedGateways`**（控制该空间可创建的 billable `Dedicated` `SSHGateway`/`HTTPGateway` 数量上限，负数如 `-1` 表示禁止创建，由 `modules/gateway` 在集群侧强制校验）。Kubernetes `ResourceQuota` 物化 `pods` 与 `requests.storage`（挂起空间时 `pods` 强制置 `"0"`，存储容量不变）；逻辑 GPU 保障与借出/借入上限由 `spec.computeQuotas[]` 声明并经 `kp-apiserver` N+1 准入守卫校验。
- **工作空间网络配置（`spec.network: WorkspaceNetworkSpec`）**：
  - `egressMode`（`AllowAll` 默认 \| `Allowlist` \| `Blocklist` \| `DenyAll`）：定义本空间出站访问基线；
  - `isolateCrossWorkspace`（默认 `true`）：是否阻断跨工作空间 Pod 东西向互访（入站与出站双向封堵）；
  - `gatewayAccessMode`（`Shared` 默认 \| `Dedicated`）：限定工作空间路由仅绑定共享网关或强制绑定专属网关；
  - `ingressAllowCIDRs` / `ingressDenyCIDRs`、`egressAllowCIDRs` / `egressAllowDomains` / `egressDenyCIDRs`：声明式下发工作空间出入口黑白名单，由 `modules/gateway` 统一编译至 `CiliumNetworkPolicy` / `NetworkPolicy` 及 HTTP/SSH 网关 ACL。
- **全局 SSH 公钥一次登记处处生效**：工作空间内所有有效 `SSHKey` CR 由 `tenancy.KeyLines` 合并去重写入 `{workspace}/kubeport-ssh-authorized-keys` Secret；删除 `SSHKey` 时下一轮调谐自动从聚合公钥 Secret 中剔除。

### 3.3 基线入站网络隔离（`kp-ws-baseline-ingress`）与多平面协同

1. **主空间基准入站策略（`tenancy.BaselineIngressNetworkPolicy`）**：除非 `spec.network.isolateCrossWorkspace == false`，`WorkspaceReconciler` 在每个工作空间维护 `kp-ws-baseline-ingress` `NetworkPolicy`，仅放行同空间内部 Pod、带 `app.kubernetes.io/part-of=kubeport` 标签的控制面组件、绑定该空间的独占网关及（非 `Dedicated` 模式下）共享网关数据面。
2. **出站与跨空间双向兜底隔离（`modules/gateway`）**：工作空间出站策略（`egressMode`、跨工作空间 `egressDeny`、`169.254.169.254/32` 元数据 SSRF 防护与域名 `toFQDNs` 规则）由 `modules/gateway` 的 `NetworkAccessPolicyReconciler` 统一渲染 `CiliumNetworkPolicy` / `NetworkPolicy` 执行。
3. **构建空间隔离**：`ImageBuild` 构建任务在独立 `{workspace}-build` 命名空间运行并受构建网络隔离策略约束，杜绝访问工作空间持久化存储。

### 3.4 工作守恒队列与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `v1beta2` 投影（`pkg/tenancy/kueue.go`）

通过 `unstructured.Unstructured` 零第三方 API 强依赖直接映射 `kueue.x-k8s.io/v1beta2` 的 **`ClusterQueue`** 与 **`LocalQueue`**（当前不主动生成独立 `ResourceFlavor` CR）：
- 每个租户 `Queue` 投影为一对全局 `ClusterQueue`（配置 `nominalQuota` 保底卡数、`borrowingLimit` 同 `cohort` 空闲借用上限、当 `Workspace.spec.cohort` 非空时绑定 `kp-cohort-{cohort}`，配置 `reclaimWithinCohort: Any` / `withinClusterQueue: LowerPriority` 优雅抢占）及工作空间命名空间内的 `LocalQueue`；
- **优雅降级**：若集群未安装 Kueue CRD，`QueueReconciler` 上报状态条件而非崩溃，常规队列下工作负载直接交由原生 `kube-scheduler` 调度。

## 4. 状态机与异常恢复矩阵

| 场景 | 触发条件 | 控制面动作与状态收敛 |
| :--- | :--- | :--- |
| 租户冻结（`spec.suspend: true`） | 管理员冻结空间 | 保留全部 PVC 与元数据，将 `ResourceQuota` `hard["pods"]` 收紧为 `"0"`，`Phase=Suspended` |
| 并发提交工作负载早于 `Workspace` 就绪 | 命名空间尚未创建完成 | 下游控制器等待命名空间就绪（`RequeueAfter`）而非锁死 `Failed` |
| 节点发生硬件故障被打上 `NotReady` / 隔离污点 | 节点失联或报障 | `apiserver/inventory` 扣减可启动容量，`NodeHardwareProbeReconciler` 动态更新 `elastic-*` 池状态 |
| 集群未安装 Kueue CRD（极简演示环境） | `RESTMapper` 返回 `NoMatchError` | `QueueReconciler` 优雅降级写入条件说明，主调谐不崩溃 |

- **验证闭环**：(1) **L0 纯函数单测**（验证 `tenancy` Namespace/RBAC/Quota/`kp-ws-baseline-ingress`/`kueue.go` `v1beta2` 对象渲染、SSH 公钥校验）；(2) **L1 EnvTest 集成测试**（验证跨池越权拦截、`Workspace.spec.network`、`NodeHardwareProbeReconciler` 自动合成 `elastic-*` 池与 4 级 `PriorityClass`）。

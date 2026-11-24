# 租户工作空间与算力池化模块详细架构设计（`modules/workspace`）

- **API Group / Version**：`workspace.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入 `wutz/workspace`（`v0.5.2`，含 [pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 节点规格自动推导与实时可启动数引擎、[pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf) Kueue/Kubeflow 对接层；原 [pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) 已剥离至 `pkg/harbor` 与 `modules/image`），并融合平台 PRD v3.0 两层算力资源模型、共享开发机池与二维权限配置模板
- **底层生态协同**：Kubernetes Namespace / RBAC / `ResourceQuota` / CEL ValidatingAdmissionPolicy、[Cilium](https://docs.cilium.io/en/stable/)、[Kueue (`v1beta2`)](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)（统一覆盖 `DevBox`/`InferService`/`TrainJob` 与多机 `PodGroup` 成组准入）、原生 `kube-scheduler`（`MostAllocated` 装箱防碎片）、[HAMi](https://project-hami.io/zh/docs)（可选共享开发机显存硬限额隔离）
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一定义租户隔离边界、两层算力供给池化（专属池 / 共享开发机池 / 弹性与 Spot 池）、离散硬件规格推导与实时可启动槽位计算、二维细粒度授权以及公平共享队列。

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

    subgraph "租户空间与二维访问控制 (Workspace & Queue)"
        WS["Workspace (Cluster-Scoped)<br/>二维权限 (角色策略 × 授权资源池范围)<br/>Namespace + Cilium/K8s 网络隔离 + 硬配额 + SSH 公钥"]
        Queue["Queue -> Kueue v1beta2<br/>ResourceFlavor + ClusterQueue + LocalQueue"]
    end

    DedPool & SharedPool & SpotPool --> FitCalc
    DedPool & SharedPool & SpotPool --> Queue
    WS --> Queue
```

### 1.1 单一 `Workspace` 隔离与可选 Kueue `Cohort` 模型

KubePort 将传统平台中重叠的 `Tenant` 与 `Workspace` 合并为**单一集群级原语 `Workspace`（`workspace.scclabs.dev/v1alpha1`）**，以最小心智模型覆盖隔离、权限、配额与错峰借用：

```text
Platform Admin (集群管理员：管理 Node / ResourcePool / InstanceType / Workspace 及总配额)
  └── Workspace (Cluster-Scoped: 命名空间、RBAC 成员、资源池/存储池白名单、物理配额、冻结、externalLabels)
        ├── Namespace {ws} + {ws}-build (携带 workspace.scclabs.dev/name 与可选 workspace.scclabs.dev/cohort 标签)
        └── Queue ──► Kueue ClusterQueue (当 spec.cohort 非空时加入 kp-cohort-{cohort}，实现跨空间空闲借用)
```

核心治理能力：
- **两级平台权限 + 四级空间角色**：`Platform Admin`（`platform_admin`）管控物理资源池、实例规格、受管用户（`/v1/users`）、规格参考定价（`/v1/pricing`）与 `Workspace` 生命周期；普通用户（`user`）在授权空间内通过 `Workspace.spec.members[]` 授予 `owner / admin / member / viewer` 四级最小权限 RBAC；
- **可选 Kueue `Cohort` 错峰借用（`spec.cohort`）**：多个同组织或同部门的 `Workspace` 只需配置相同的 `spec.cohort`（如 `"acme-org"`），`QueueReconciler` 便自动将各自投影出的 Kueue `ClusterQueue` 加入 `kp-cohort-{cohort}`，实现跨工作空间空闲 GPU 借用而无需引入额外的父级 CRD；
- **上层元数据透传（`spec.externalLabels`）与保盘冻结（`spec.suspend`）**：支持通过 `spec.externalLabels` 挂载上层业务系统的客户/部门/订单标识（由计量和列表接口原样透传）；调用 `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）置 `spec.suspend: true` 时，`ResourceQuota` 自动强制 `pods=0`、`Phase=Suspended` 同时保留全部存储 PVC 数据，解冻后无损恢复。

## 2. 源码包结构与原 `wutz/workspace` 纯函数契约

```text
apis/workspace/v1alpha1/
  types.go                        # Workspace, ResourcePool, InstanceType, Queue, SSHKey
modules/workspace/
  AGENTS.md
  pkg/
    instancetype/                 # 继承自 wutz/workspace/pkg/instancetype: Class 自动推导、PodRequests 与 Startable 计算
    tenancy/                      # 纯函数渲染: Namespace、二维 RBAC、ResourceQuota、Kueue Cohort、SSHKey Secret
    kf/                           # 继承自 wutz/workspace/pkg/kf: Kueue v1beta2 非结构化投影与 Kubeflow Trainer v2 只读 RBAC
  controller/
    workspace_controller.go       # 调谐主空间 {ws}、构建空间 {ws}-build、cohort 标签、RBAC、配额与网络隔离
    resourcepool_controller.go    # 节点独占污点同步（Finalizer 清理）、池健康水位聚合与不可变选择器校验
    instancetype_controller.go    # 静态规格合法性校验；hardware_probe.go 探测节点自动派生 InstanceType、同构 elastic-* 资源组与四级 PriorityClass
    queue_controller.go           # ValidatePoolAccess 跨池校验、Kueue ResourceFlavor / ClusterQueue (含 cohort 与 reclaimWithinCohort) / LocalQueue 映射
    sshkey_controller.go          # OpenSSH 公钥指纹计算 (SHA256) 与空间级 kubeport-ssh-authorized-keys 实时热聚合
```

### 原 `wutz/workspace/pkg/instancetype` 核心算法完整保留

源自 [pkg.go.dev/github.com/wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 的纯函数算法（零集群 I/O，输入 `nodes`、`pods` 与平台预留配置 `cfg`，输出 `[]Class` 与带实时库存的规格视图）：

1. **Kubernetes 调度器等价 Pod 有效请求量公式（`PodRequests(p *corev1.Pod) corev1.ResourceList`）**：
   准确复刻 `kube-scheduler` 资源账本逻辑（含 Kubernetes 原生 Sidecar Restartable InitContainer 语义与 RuntimeClass `PodOverhead`）：
   $$\text{PodRequests}(p) = \max\Big(\sum_{c \in \text{Containers}} \text{Req}(c) + \sum_{s \in \text{SidecarInit}} \text{Req}(s),\ \max_{i \in \text{StandardInit}} \text{Req}(i)\Big) + \text{PodOverhead}(p)$$
   所有 `Phase != Succeeded && Phase != Failed` 且已绑定 `spec.nodeName` 的 Pod 均计入该节点已分配量。
2. **GPU 节点硬件族自动推导（`type Class`）**：
   按节点加速卡型号标签（如 `nvidia.com/gpu.product` 或异构加速卡资源名 `resourceName`）将节点聚类为 `Class`，自动计算单卡可配比的保守整数 CPU 与内存切片（取同型号所有节点下界，杜绝因个别节点系统预留差异导致整机规格无法调度）：
   $$\text{CPUPerGPU}(C) = \min_{n \in C} \left\lfloor \frac{\text{Allocatable}_{\text{cpu}}(n) - \text{Reserved}_{\text{cpu}}(n)}{\text{GPUs}(n)} \right\rfloor_{\text{whole cores}}$$
   $$\text{MemoryPerGPU}(C) = \min_{n \in C} \left\lfloor \frac{\text{Allocatable}_{\text{mem}}(n) - \text{Reserved}_{\text{mem}}(n)}{\text{GPUs}(n)} \right\rfloor_{\text{whole GiB}}$$
   由此可零手工误差派生出 `1x`、`2x`、`4x`、`8x` 阶梯规格（且当请求卡数等于节点物理满卡数 `MaxGPUs` 如 8 卡整机且所在池 `rdmaEnabled: true` 时，自动激活高速 RoCE/IB RDMA 网卡直通）。
3. **离散节点边界感知的实时「可启动数量」（`Compute`）**：
   $$\text{Startable}(pool, f) = \sum_{n \in N_{\text{ready}}(pool) \cap N_{\text{match}}(f)} \min_{r \in \{\text{acc}, \text{cpu}, \text{mem}, \text{ephemeral}\}} \left\lfloor \frac{\text{Allocatable}_r(n) - \sum_{p \in \text{Pods}(n)} \text{PodRequests}_r(p)}{\text{FlavorReq}_r(f)} \right\rfloor$$
   直观解决碎片化盲区：当 2 台 8 卡服务器各空闲 4 卡时，虽然 `freeGPU == 8`，系统精确输出 **`4卡规格可启动: 2`，`8卡规格可启动: 0`**。

## 3. 完整 CRD Schema 与三类资源池契约

### 3.1 `ResourcePool` 三种池模式与异构加速卡扩展

| 字段路径 | 类型 | 约束 / 默认值 | 设计语义与准入行为 |
| :--- | :--- | :--- | :--- |
| `spec.displayName` | `string` | 必填 | 资源池展示名，如 `"H800 专属训练池"`、`"A10 共享开发机池"` |
| `spec.poolMode` | `string` | `Enum=Dedicated;SharedDevBox`（默认 `Dedicated`） | **核心池模式**：`Dedicated` 支持全负载物理独占；`SharedDevBox` **仅允许 `devbox` 负载**，面向交互式开发机高密度复用。详见 [资源组分级治理与抢占式混部设计](./resource-group.md) |
| `spec.billingMode` | `string` | `Enum=subscription;elastic;spot;free`（默认 `subscription`） | 池默认计费模式：包节点专属池用 `subscription`、自动/共享弹性池用 `elastic`；批处理任务开启 `preemptible: true` 时在 Pod 层覆写为 `spot` 并使用 `kp-spot-opportunistic` 优先级复用同池算力；云厂商 Spot VM 节点池使用 `spot` 并拒绝在线推理 |
| `spec.acceleratorResource` | `string` | 默认 `"nvidia.com/gpu"` | 支持异构加速卡统一纳管（如华为昇腾 `huawei.com/Ascend910`、AMD `amd.com/gpu`、海光 DCU 等） |
| `spec.nodeSelector` / `taints[]` | `map` / `[]Taint` | 可选 | 物理节点归属标签与专用排他污点，由 `kubeutil.PlacementFor(pool, it)` 强制合并注入工作负载 Pod |
| `spec.instanceTypes[]` | `[]string` | 必填白名单 | 该池允许调度的 `InstanceType` 列表 |
| `spec.allowedWorkloadKinds[]` | `[]string` | 默认全放行（`SharedDevBox` 固定 `["devbox"]`） | 池级负载类型准入控制（阻止训练/推理任务误入共享开发机池） |
| `spec.reservedForWorkspaces[]` | `[]string` | 空表示公共池 | 限定可访问该专属池的租户白名单 |
| `spec.rdmaEnabled` / `rdmaResourceName` | `bool` / `string` | `false` / `"rdma/hca"` | 是否具备训练高速网并在整机规格下自动注入 RDMA 设备与 `IPC_LOCK` |
| `spec.idleShutdownPolicy` | `*IdlePolicy` | 可选 | 池级开发机闲时自动关机默认时长与最大允许豁免次数 |
| `spec.spotPolicy` | `*SpotPolicy` | 可选 | Spot 池默认 `maxQueueSeconds`（单次最大排队时长）与 `maxRequeueCount`（被回收后自动重排队上限） |
| `status.startableByInstanceType` | `map[string]int32` | 控制器实时回填 | 当前节点空闲分布下每个 `InstanceType` 的精确可启动实例个数 |

### 3.2 `Workspace` 二维权限配置模板与配额模型

对齐原 `wutz/workspace` 与 PRD v3.0 的**「权限策略（能执行哪些动作） × 授权范围（作用到哪些专属/共享资源池）」**两维模型：
- **成员与用户组绑定（`spec.members[]`）**：除基础空间级角色（`owner` | `admin` | `member` | `viewer`）外，支持可选字段 `allowedResourcePools[]` 将特定成员或子团队限制在指定子资源池集合内（由 `kp-apiserver` 按调用方身份做 K8s RBAC Impersonation 校验，全程不向外部用户裸露底层 `kube-apiserver`）。
- **集群内部零信任 RBAC 红线（`pkg/tenancy`）**：控制器在集群内部纵深生成受限 `ClusterRole` `kp-ws-{ws}-{role}` 与 `{ws}` 命名空间内 `RoleBinding`（作为集群内部最小权限纵深隔离边界，不对外部终端用户开放直连）；**严禁向任何非控制面角色开放直接 `create/update/patch` 原生 `Pod`、`PersistentVolume`、`ResourceQuota`、`NetworkPolicy` 或 `pods/exec` 全空间通配权限**，确保所有容器只能由受信任 Operator 按安全基线渲染。
- **全局 SSH 公钥一次登记处处生效**：成员级 `SSHPublicKeys` 与独立 `SSHKey` CR 由 `SSHKeyReconciler` 校验指纹后合并写入 `{workspace}/kubeport-ssh-authorized-keys` Secret；成员移出空间时，下一轮调谐原子撤回其 `RoleBinding` 并从聚合公钥 Secret 中剔除其全部公钥。

### 3.3 租户间东西向网络隔离（[Cilium](https://docs.cilium.io/en/stable/) / K8s `NetworkPolicy`）

`WorkspaceReconciler` 在每个租户主命名空间 `{workspace}` 与构建命名空间 `{workspace}-build` 自动维护不可变隔离策略 `kp-tenant-isolation`：
1. **主空间 `{workspace}` Ingress/Egress**：仅允许来自同一 `{workspace}` 内部 Pod（支撑分布式训练多机集合通信与内网推理联调）、`kubeport-system`（`SSHGateway`、七层 Gateway、`kp-o11y-gateway`、`kp-apiserver` 代理）的入站流量；**物理阻断跨租户命名空间（`{ws-a}` ↔ `{ws-b}`）与来自 `{workspace}-build` 的一切横向探测**；
2. **构建空间 `{workspace}-build` Egress**：显式拒绝访问集群内所有业务 Pod CIDR，仅放行集群 CoreDNS（`:53`）、内网 Harbor 仓库与受控软件源/Git 仓库；
3. **RDMA `HostNetwork` 边界守卫**：准入策略强制规定 `hostNetwork: true` 仅可在整机独占规格（`gpu == Class.MaxGPUs`）或单租户专属物理池启用，严禁在拼卡共享节点开启 `HostNetwork` 绕过 CNI 隔离。

### 3.4 工作守恒队列与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `v1beta2` 投影（`pkg/kf`）

完整保留原 [wutz/workspace/pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf) 通过 `unstructured.Unstructured` 零 Go 依赖编排 `kueue.x-k8s.io/v1beta2`（`ResourceFlavor`、`ClusterQueue`、`LocalQueue`）的轻量设计：
- 每个 `ResourcePool` 映射一个 `ResourceFlavor`（携带池级 `nodeLabels` 与 `nodeTaints`）并归属同名 `cohort`；
- 每个租户 `Queue` 映射一对 `ClusterQueue`（配置 `nominalQuota` 保底卡数、`borrowingLimit` 跨池/同池空闲借用上限与 `reclaimWithinCohort: Any` / `withinClusterQueue: LowerPriority` 优雅抢占策略）及租户命名空间内的 `LocalQueue`；
- **防误冻结边界**：Kueue 配置显式关闭 `manageJobsWithoutQueueName`，确保不带 `kueue.x-k8s.io/queue-name` 的辅助任务（如镜像构建、模型拉取、`kp-fileagent`）绝不被 Kueue 误挂起。

## 4. 状态机与异常恢复矩阵

| 场景 | 触发条件 | 控制面动作与状态收敛 |
| :--- | :--- | :--- |
| 租户冻结（`spec.suspend: true`） | 管理员冻结空间 | 保留全部 PVC 与元数据，级联暂停空间内 `Queue` 准入并挂起活跃计算负载，`Phase=Suspended` |
| 并发提交工作负载早于 `Workspace` 就绪 | 命名空间尚未创建完成 | 下游控制器（如 `DevBoxReconciler`）等待命名空间就绪（`WorkspacePending` 2s 轮询）而非锁死 `Failed` |
| 节点发生硬件故障被打上 `NotReady` / 隔离污点 | 节点失联或报障 | `ResourcePoolReconciler` 秒级将该节点从 `healthyNodes` 与 `startableByInstanceType` 扣减，防止新负载继续盲投 |
| 集群未安装 Kueue CRD（极简演示环境） | `RESTMapper.KindsFor` 返回 `NoMatchError` | `QueueReconciler` 优雅降级写入 `Condition KueueProjected=False (Reason=KueueNotInstalled)`，主调谐不崩溃 |

- **验证闭环**：(1) **L0 纯函数单测**（验证 `instancetype.PodRequests` Sidecar/Init 最大值公式、碎片节点下 `4卡=2, 8卡=0` 精确输出、`PlacementFor` 池选择器强制覆盖防逃逸）；(2) **L1 EnvTest 集成测试**（验证跨池越权拦截、成员移除后公钥即时吊销、Kueue `v1beta2` 非结构化对象同步）；(3) **L2 Kind + Cilium 网络隔离实测**（断言跨租户 Pod 互 ping/端口扫描 100% 阻断）。

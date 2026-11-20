# 租户工作空间与算力池化模块设计文档（`modules/workspace`）

- **API Group / Version**：`workspace.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `wutz/workspace`（含 [pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 与 [pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf)；原 [pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) 已剥离至 `pkg/harbor` 与 `modules/image`）
- **底层生态协同**：Kubernetes Namespace / RBAC / `ResourceQuota` / `NetworkPolicy` / CEL Admission、[Cilium](https://docs.cilium.io/en/stable/)、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一定义多租户隔离边界、物理算力池分区、离散硬件规格与工作守恒公平共享队列。

## 1. 第一性原理推导：多租户 AI 集群的四个正交问题

1. **控制面与数据面隔离边界（Isolation Boundary）**：确保租户 A 既无法通过 Kubernetes API 越权读写或冒用租户 B 的身份与配额标签，也无法通过容器网络横向探测租户 B 的工作负载端口。
2. **异构物理供给池化（Supply Partitioning）**：集群内同时存在配备 RoCE/IB 高速网的 8 卡整机节点、单卡推理节点与纯 CPU 辅助节点，且不同任务对算力独占性（物理独占 vs. 切分共享 vs. 可抢占潮汐复用）诉求不同，需通过 `ResourcePool` 正交抽象物理节点分区。
3. **离散节点边界下的装箱可行性（Discrete Bin-Packing）**：单实例加速卡不能跨主板拆分 PCIe/NVLink，两台各剩 4 卡的服务器无法拉起 1 台 8 卡实例，必须按每台物理节点剩余槽位精确计算实时可启动数 `Startable`。
4. **保底配额承诺与弹性借用（Work-Conserving Fair Sharing）**：静态硬配额会造成空闲算力浪费，纯先到先得会导致大任务饿死其他团队，需结合 `WorkspaceQuota` 硬顶与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `NominalQuota` / `BorrowLimit` 队列借用抢占。

```mermaid
graph TD
    WS["Workspace (Cluster-Scoped 租户根对象)"] --> NS["主运行时命名空间: {workspace}"]
    WS --> BNS["受限构建命名空间: {workspace}-build"]
    WS --> RBAC["ClusterRole + RoleBinding<br/>(owner/admin/member/viewer + Impersonation Group)"]
    WS --> RQ["ResourceQuota (kp-tenant-quota 物理硬上限)"]
    WS --> NP["NetworkPolicy / CiliumNetworkPolicy<br/>(默认拒绝跨租户东西向流量)"]
    WS --> SSHSec["Secret: kubeport-ssh-authorized-keys"]

    RP["ResourcePool (物理节点分区)<br/>NodeSelector + Taints + 允许规格集"] --> Nodes["物理节点集合"]
    IT["InstanceType (离散硬件规格向量)<br/>GPU/CPU/内存/NVMe/Shm/CPUSet/RDMA"] --> Compose["调度属性合成器<br/>Merge(Pool, InstanceType)"]
    RP --> Compose --> Workloads["DevBox / TrainJob / InferService / RLJob / Sandbox"]
    Q["Queue (租户调度队列)"] --> Kueue["Kueue ClusterQueue & LocalQueue"]
    RP -.提供物理容量.-> Q
```

## 2. 核心 CRD 模型定义

模块包含 `workspace.scclabs.dev/v1alpha1` 组下的 5 个资源（源码见 `apis/workspace/v1alpha1/types.go`）：

| Kind | 作用域 | 短名称 | 核心 Spec 物理契约字段 | 核心 Status 可观测输出 |
| :--- | :--- | :--- | :--- | :--- |
| `Workspace` | Cluster | `ws` | `displayName`、`members[]`、`resourcePools[]`（准入白名单）、`quota`（物理资源硬上限：月度卡时/存储容量/并发作业数/并发沙箱数）、`storagePools[]`、`suspend` | `phase`、`namespace`、`usedGPUHoursThisMonth`、`conditions`（`NamespaceReady`/`RBACReady`/`AuthorizedKeysReady`/`QuotaReady`/`NetworkPolicyReady`） |
| `ResourcePool` | Cluster | `rp` | `displayName`、`nodeSelector`、`taints[]`、`instanceTypes[]`（该池支持的规格白名单）、`reservedForWorkspaces[]`、`rdmaEnabled`；可选透传分类元数据 `billingMode` | `phase`、`totalGPU`、`allocatedGPU`、`freeGPU`、`healthyNodes`、`totalNodes`、`startableByInstanceType`（集群本地实时可启动槽位映射） |
| `InstanceType` | Cluster | `it` | `cpu`、`memory`、`gpu`（`0` 表示纯 CPU 规格）、`gpuType`、`gpuMemoryGiB`、`shmSize`（默认请求内存 50%）、`ephemeralStorage`、`systemDiskGiB`、`cpuSetPinning`、`rdma`、`nodeSelector`、`toleration` | `phase`（`Ready`/`Invalid`）、`conditions` |
| `Queue` | Namespaced | `queue` | `workspace`、`resourcePool`、`nominalQuota`（保底卡数）、`borrowLimit`（空闲借用上限）、`priorityClass`、`preemptionPolicy` | `state`（`Open`/`Closed`/`Suspended`）、`runningJobs`、`pendingJobs`、`admittedGPU` |
| `SSHKey` | Namespaced | `sk` | `owner`、`type`（`ssh-ed25519`/`ssh-rsa`/`ecdsa-sha2-nistp256`）、`publicKey`、`comment` | `fingerprint`（`SHA256:...`）、`conditions` |

## 3. 核心机制与不合理设计改进（Design Refinements）

### 3.1 【重大改进】修正 `ResourcePool` 节点约束缺失与越权调度漏洞

- **原原型缺陷诊断**：早期各工作负载纯函数（`devboxpack` / `trainpack` / `inferpack`）仅提取了 `InstanceType.Spec.NodeSelector` 与 `Toleration`，忽略了 `ResourcePool` 自身的节点选择器、污点及 `Workspace.Spec.ResourcePools` 白名单。这会导致：(1) 同一硬件规格（如 `gpu-h800-8x`）无法区分调度至“团队 A 独占池”还是“公共潮汐池”；(2) 用户手工修改 YAML 中的 `spec.resourcePool` 即可跨池越权占卡。
- **改进后的两级防御与合成规范**：
  1. **准入控制硬校验（Validating Webhook / CEL）**：拦截所有工作负载创建与更新请求，强制断言：
     - `object.metadata.namespace == wellknown.WorkspaceNamespace(object.spec.workspace)`（阻断在命名空间 A 伪造 `spec.workspace: B` 污染他人账单或越权访问）；
     - `object.spec.resourcePool` 必须存在于 `Workspace.spec.resourcePools` 授权列表（且若池设置了非空 `reservedForWorkspaces`，当前租户必须在列）；
     - `object.spec.instanceType` 必须存在于目标 `ResourcePool.spec.instanceTypes` 支持列表。
  2. **调度向量确定性合成（`kubeutil.PlacementFor(pool, it)`）**：控制器同时读取 `ResourcePool` 与 `InstanceType`，按确定性优先级合并生成底层 Pod 调度约束：
     - `Pod.Spec.NodeSelector = Merge(it.Spec.NodeSelector, pool.Spec.NodeSelector)`（池级分区选择器强制覆盖同名键，防止规格配置逃逸出池）；
     - `Pod.Spec.Tolerations = Union(it.Spec.Toleration, pool.Spec.Taints)`（自动将资源池声明的隔离 Taint 转换为对应 `Toleration`）。

### 3.2 租户 RBAC 下沉与成员移除即时吊销（`pkg/tenancy`）

- **四级最小权限角色**：动态维护集群级 `ClusterRole`（`kp-ws-{workspace}-{role}`，避免命名空间管理员编辑本地 `Role` 自我提权）并在 `{workspace}` 内创建 `RoleBinding`；**特别约束**：普通租户角色（含 `admin`/`owner`）仅拥有工作负载 CRD 权限，**不授予直接创建或修改裸 `Pod` / `PersistentVolume` 或篡改 `workspace.scclabs.dev/*` 系统标签的权限**，防止绕过控制器安全约束（如容器特权限制、队列标签与计量标签）。
- **SSH 与权限原子吊销**：成员从 `Workspace.spec.members` 移除后，下一轮调谐同步清理其 `RoleBinding` 并从 `kubeport-ssh-authorized-keys` Secret 中剔除该成员关联的所有 `SSHKey`。

### 3.3 租户间零信任东西向网络隔离

- **自动下发 `kp-tenant-isolation` `NetworkPolicy`**：在 `{workspace}` 与 `{workspace}-build` 命名空间默认拒绝来自其他租户命名空间及构建空间的入站连接，仅放行同租户主命名空间内互通（支撑分布式训练集合通信与内网推理调用）、`kubeport-system` 控制/观测网关及集群 DNS。
- **RDMA `HostNetwork` 边界约束**：开启 `hostNetwork: true` 的任务由于共享宿主机网络栈而绕过 CNI `NetworkPolicy`，因此准入层强制约束 **`hostNetwork: true` 仅允许在整机独占规格（如 8 卡整节点）或物理隔离专属池中启用**，严禁在多租户拼卡共享节点开启 `HostNetwork`。

### 3.4 离散节点槽位「可启动数」纯函数与本地状态回填

继承 [wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 纯函数，逐节点扣除所有非终态 Pod 的有效请求量 $\text{EffectiveRequest}(p)$ 后，按离散整数槽位求和：

$$\text{Startable}(pool, f) = \sum_{n \in N_{\text{ready}}(pool) \cap N_{\text{match}}(f)} \min\left(\left\lfloor \frac{\text{Free}_{\text{gpu}}(n)}{r_{\text{gpu}}} \right\rfloor,\ \left\lfloor \frac{\text{Free}_{\text{cpu}}(n)}{r_{\text{cpu}}} \right\rfloor,\ \left\lfloor \frac{\text{Free}_{\text{mem}}(n)}{r_{\text{mem}}} \right\rfloor\right)$$

`ResourcePoolReconciler` 周期计算并将各规格可启动数回写至 `ResourcePool.status.startableByInstanceType`，使 `kp-hub` 内存聚合缓存与纯 Operator 集成方读取完全同源的精确库存。

### 3.5 工作守恒队列与 Kueue 投影（`pkg/tenancy/kueue.go`）

`QueueReconciler` 以非结构化客户端将 `Queue` 投影为 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `ClusterQueue` 与 `LocalQueue`（未安装 Kueue 时经 `RESTMapper` 自动降级并报告 Condition）：保障 `nominalQuota` 内算力随时可得，空闲时允许同池队列在 `borrowLimit` 内跨团队弹性借用，并在高优任务到达时按 `preemptionPolicy` 自动驱逐归还。

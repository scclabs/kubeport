# 租户工作空间与算力池化模块设计文档（`modules/workspace`）

- **API Group / Version**：`workspace.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `github.com/wutz/workspace`（含 [pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 与 [pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf)；原 [pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) 已按职责内聚原则剥离至 `pkg/harbor` 与 `modules/image`）
- **底层生态协同**：Kubernetes Namespace / RBAC / `ResourceQuota` / `NetworkPolicy`、[Cilium](https://docs.cilium.io/en/stable/)、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)、[HAMi](https://project-hami.io/docs/faq)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），从多租户安全边界与物理硬件拓扑约束出发，统一定义租户隔离域、算力池分区、离散硬件规格与批处理公平共享队列。

## 1. 第一性原理推导：多租户 AI 集群的四个基础问题

剥离上层商业套餐、免费额度与售卖概念后，多团队共享物理 GPU 集群在计算机系统层面本质上只需解决四个正交的基础设施问题：

1. **控制面与数据面隔离边界（Isolation Boundary）**：如何确保租户 A 的用户与容器既不能通过 Kubernetes API 越权操作租户 B 的对象，也不能通过集群容器网络横向扫描租户 B 的开发机端口或训练通信组？
2. **异构物理供给池化（Supply Partitioning）**：同一集群内既有挂载 IB/RoCE 高速网的 8 卡训练服务器，也有单机推理卡节点与通用纯 CPU 节点；同时负载对算力独占性（硬隔离 vs. 时分/显存切分共享 vs. 可抢占潮汐复用）有截然不同的物理诉求，如何正交抽象节点集合？
3. **离散节点边界下的装箱可行性（Discrete Bin-Packing）**：GPU 实例不能跨物理主板拆分 PCIe/NVLink，集群剩余算力并非连续标量流体——两台各剩 4 卡的服务器无法启动 1 台 8 卡实例。如何向调度前链路暴露精确的物理可启动槽位数？
4. **硬上限防线与弹性借用（Hard Quota vs. Work-Conserving Sharing）**：静态硬配额会导致团队空闲卡无法被其他排队任务利用，而纯先到先得又会导致单团队饿死其他团队。如何兼顾保底配额承诺与集群整体算力利用率最大化？

`modules/workspace` 用五个声明式原语一一回答上述问题：`Workspace` + `SSHKey`（身份、RBAC 与网络隔离域）、`ResourcePool`（物理供给与隔离分区）、`InstanceType`（离散资源请求向量）、`Queue`（保障配额与跨队列借用抢占）。

```mermaid
graph TD
    WS["Workspace (Cluster-Scoped 租户根对象)"] --> NS["主运行时命名空间: {workspace}"]
    WS --> BNS["受限构建命名空间: {workspace}-build"]
    WS --> RBAC["ClusterRole + RoleBinding<br/>(owner/admin/member/viewer + Impersonation Group)"]
    WS --> RQ["ResourceQuota (kp-tenant-quota 物理硬上限)"]
    WS --> NP["NetworkPolicy / CiliumNetworkPolicy<br/>(默认拒绝跨租户东西向流量)"]
    WS --> SSHSec["Secret: kubeport-ssh-authorized-keys"]

    RP["ResourcePool (物理节点分区)<br/>独占池 / 共享切分池 / 可抢占池 / CPU 辅助池"] --> Nodes["物理节点集合 (NodeSelector + Taints + RDMA)"]
    IT["InstanceType (离散硬件规格向量)<br/>GPU 数量与型号 + CPU + 内存 + 本地 NVMe + CPUSet"] --> Workloads["DevBox / AICoder / TrainJob / InferService / RLJob / Sandbox"]
    Q["Queue (租户调度队列)"] --> Kueue["Kueue ClusterQueue & LocalQueue<br/>(NominalQuota 保底 + BorrowLimit 借用 + 优先级抢占)"]
    RP -.提供物理容量.-> Q
```

## 2. 核心 CRD 模型定义

模块包含 `workspace.scclabs.dev/v1alpha1` 组下的 5 个资源（源码见 `apis/workspace/v1alpha1/types.go`）：

| Kind | 作用域 | 短名称 | 核心 Spec 物理契约字段 | 核心 Status 可观测输出 |
| :--- | :--- | :--- | :--- | :--- |
| `Workspace` | Cluster | `ws` | `displayName`、`members[]`（`name`/`role`/`sshPublicKeys`）、`resourcePools[]`（准入白名单）、`quota`（物理资源硬上限：卡时/存储容量/并发作业数/并发沙箱数）、`storagePools[]`、`suspend` | `phase`（`Pending`/`Running`/`Suspended`）、`namespace`、`usedGPUHoursThisMonth`、`conditions`（`NamespaceReady`/`RBACReady`/`AuthorizedKeysReady`/`QuotaReady`） |
| `ResourcePool` | Cluster | `rp` | `displayName`、`nodeSelector`、`taints[]`、`instanceTypes[]`、`reservedForWorkspaces[]`（非空表示租户独占池）、`rdmaEnabled`；可选附带 `billingMode` / `pricePerGPUHour` 元数据供外部成本归集读取 | `phase`、`totalGPU`、`allocatedGPU`、`freeGPU`、`healthyNodes`、`totalNodes` |
| `InstanceType` | Cluster | `it` | `cpu`、`memory`、`gpu`（`0` 表示纯 CPU 规格）、`gpuType`、`gpuMemoryGiB`、`ephemeralStorage`、`systemDiskGiB`、`cpuSetPinning`、`rdma`、`nodeSelector`、`toleration` | `phase`（`Ready`/`Invalid`）、`conditions`（静态校验规格参数合法性，防止错误规格流入下游负载控制器） |
| `Queue` | Namespaced | `queue` | `workspace`、`resourcePool`、`nominalQuota`（保障加速卡数）、`borrowLimit`（空闲借用上限）、`priorityClass`、`preemptionPolicy`（`Never`/`LowerPriority`/`LowerOrEqualPriority`） | `state`（`Open`/`Closed`/`Suspended`）、`runningJobs`、`pendingJobs`、`admittedGPU` |
| `SSHKey` | Namespaced | `sk` | `owner`（对应 `WorkspaceMember.Name`）、`type`（`ssh-ed25519`/`ssh-rsa`/`ecdsa-sha2-nistp256`）、`publicKey`、`comment` | `fingerprint`（`SHA256:...` 标准指纹）、`conditions`（`Parsed` 静态格式与算法匹配校验） |

> **机制与商业策略边界说明**：`Workspace.spec.quota` 仅表示管理员显式授予的物理上限（`0` 表示不设硬上限），平台不内置任何“默认赠送额度”。`ResourcePool.spec.billingMode` 在控制器内部仅作为透传至 `UsageRecord` 的分类标签，绝不参与节点调度或权限判定。

## 3. 核心工程机制设计

### 3.1 租户 RBAC 下沉与即时吊销（`pkg/tenancy`）

- **四级最小权限角色**：`WorkspaceReconciler` 为每个租户动态生成集群级 `ClusterRole`（`kp-ws-{workspace}-{role}`，防止命名空间内管理员编辑 `Role` 自我提权），并在租户命名空间内通过 `RoleBinding` 绑定对应成员：
  - `viewer`：只读（`get`、`list`、`watch`）；
  - `member`：命名空间内工作负载与版本资产的常规增删改查；
  - `admin` / `owner`：包含批量清理（`deletecollection`）与空间配置协同权限。
- **Impersonation 用户组只读可见性**：绑定 `Group: kp:workspace:{workspace}` 至只读权限集，使外部业务网关或 `kp-hub` 通过标准 Kubernetes Impersonation 转发请求时，所有读写裁决 100% 由集群本地 APIServer RBAC 执行。
- **成员移除原子吊销 SSH 与 RBAC**：`tenancy.KeyLines(ws, keys)` 聚合公钥时严格交集校验 `SSHKey.spec.owner` 必须仍在 `Workspace.spec.members` 中；移除成员后下一轮调谐自动重算 `kubeport-ssh-authorized-keys` Secret 并收回 `RoleBinding`。

### 3.2 租户间零信任东西向网络隔离（补齐设计）

针对合仓前规划清单中的“租户间网络隔离”，在 [Cilium](https://docs.cilium.io/en/stable/) 或标准 `NetworkPolicy` CNI 之上实施**同租户互通、跨租户默认拒绝**：

1. **命名空间基准策略（`kp-tenant-isolation`）**：在 `{workspace}` 与 `{workspace}-build` 自动下发：
   - **Ingress**：仅放行同租户主命名空间（`kubernetes.io/metadata.name: {workspace}`）内部 Pod 互通（满足分布式训练集合通信与同租户服务调用），以及来自 `kubeport-system` 与南北向网关控制器命名空间的入站流量；拒绝任何其他租户命名空间及 `{tenant}-build` 构建命名空间的横向连接。
   - **Egress**：主命名空间放行集群 DNS、同租户 Pod、镜像仓库与共享存储网络，阻断流向其他租户 Pod 网段的连接；`{workspace}-build` 构建命名空间额外阻断访问一切租户运行时命名空间，防止构建脚本探测内网工作负载。
2. **RDMA `HostNetwork` 物理隔离**：开启 `hostNetwork: true` 直通 RoCE/IB 网卡的多机训练任务运行于宿主机网络命名空间，此时通过 **8 卡整节点独占分配 + 资源池专属 Taint + 底层 RoCE VLAN / IB PKey 分区**保障跨租户训练流量物理隔离。

### 3.3 四类物理资源池形态

基于硬件拓扑与复用隔离度，`ResourcePool` 可按需组合配置为四类基础池形态：

| 物理池形态 | 核心拓扑与隔离特征 | 底层实现原语 | 适用工作负载 |
| :--- | :--- | :--- | :--- |
| **独占保障池（Dedicated）** | 整卡或 8 卡 NVLink + RDMA 整节点独占，零算力抖动 | `nodeSelector` + 节点专属 `taints` + 可选 `reservedForWorkspaces` | 大规模分布式训练、低延迟生产推理、独占开发机 |
| **共享复用池（Shared / Sliced）** | 针对交互式编码平均 GPU 利用率低（`<15%`）的物理特征，允许单卡时分复用或配合 [HAMi](https://project-hami.io/docs/faq) 实施显存硬限额隔离 | GPU Time-Slicing / HAMi `gpumem` 限额 | 高密度轻量交互式 `DevBox` |
| **可抢占潮汐池（Preemptible）** | 回收集群波谷空闲算力运行容错型任务，高优负载到达时按 `PriorityClass` 优雅驱逐 | 低优 `PriorityClass` + Kueue Cohort 借用回收 | 带 Checkpoint 自动续训的训练任务、无状态推理扩容副本 |
| **纯 CPU 辅助池（CPU-Only）** | 通用 CPU 服务器，排斥 GPU 节点调度 | 纯 CPU `nodeSelector` + `gpu: 0` `InstanceType` | `AICoder`、数据拉取物化任务、镜像 `BuildKit` 构建、CPU 安全沙箱 |

### 3.4 离散节点槽位「实时可启动数」纯函数（导入自 `pkg/instancetype`）

继承原 [wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 纯函数设计，严格按 Kubernetes Scheduler 资源模型逐节点求解离散装箱上限：

1. **单 Pod 有效资源占用**：
   $$\text{EffectiveRequest}(p) = \max\Big(\sum_{c \in \text{containers}} \text{req}(c),\ \max_{ic \in \text{initContainers}} \text{req}(ic)\Big) + \text{PodOverhead}(p)$$
2. **单节点剩余可用向量**：对每台 Ready 且可调度的节点 $n \in N$，扣除所有非终态（`phase` $\notin \{\text{Succeeded, Failed}\}$）Pod 的有效请求量得到 $\text{Free}(n) = \text{Allocatable}(n) - \sum \text{EffectiveRequest}(p)$。
3. **跨节点离散槽位求和**：目标规格 $f = (r_{\text{gpu}}, r_{\text{cpu}}, r_{\text{mem}})$ 的实时可启动实例数为各满足标签/污点约束节点上可独立放置的整数槽位之和：
   $$\text{Startable}(f) = \sum_{n \in N_{\text{match}}(f)} \min\left(\left\lfloor \frac{\text{Free}_{\text{gpu}}(n)}{r_{\text{gpu}}} \right\rfloor,\ \left\lfloor \frac{\text{Free}_{\text{cpu}}(n)}{r_{\text{cpu}}} \right\rfloor,\ \left\lfloor \frac{\text{Free}_{\text{mem}}(n)}{r_{\text{mem}}} \right\rfloor\right)$$
   当两台 8 卡节点各剩余 4 卡时，$\text{Startable}(4\times\text{GPU}) = 2$，而 $\text{Startable}(8\times\text{GPU}) = 0$，从数学上精确反映物理节点边界约束。

### 3.5 工作守恒（Work-Conserving）队列与 Kueue 投影（导入自 `pkg/kf`）

`QueueReconciler` 采用 `unstructured` 动态客户端（延续原 [wutz/workspace/pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf) 零强编译耦合策略）将 `Queue` 投影为 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `ClusterQueue` 与 `LocalQueue`：
- 当某租户负载低于其保障配额 `nominalQuota` 时，空闲算力自动进入同 `ResourcePool` Cohort 供其他设置了 `borrowLimit > 0` 的队列借用，消除静态分区闲置浪费；
- 当拥有保障配额的租户提交新任务时，Kueue 按 `preemptionPolicy` 自动驱逐超额借用的低优作业归还算力；
- 若集群未安装 Kueue CRD，控制器通过 `RESTMapper` 自动降级并在 `Conditions` 中显式报告，不阻塞基础无队列集群运行。

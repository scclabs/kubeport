# 租户工作空间模块设计文档（`modules/workspace`）

- **API Group / Version**：`workspace.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `https://github.com/wutz/workspace`（含 [pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 与 [pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf)，原 [pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) 已剥离下沉至 `pkg/harbor` 与 `modules/image`）
- **产品参考模型**：[算力牛 AIStudio 算力资源模型](https://docs.neogpu.com/fundamentals/resource-pool/compute-resource-model.html)、[专属与共享资源池管理](https://docs.neogpu.com/fundamentals/resource-pool/manage-pools.html)、[AIStudio 权限配置模板](https://docs.neogpu.com/ai-studio/resource/permission-template.html)
- **模块定位**：核心底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），负责多租户空间隔离、网络隔离、两层算力资源模型（资源池 + 实例规格）、资源配额与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 批处理队列映射。

## 1. 设计目标与职责边界

在企业级多租户 AI 集群中，不同业务团队（Workspace）共享同一套物理 GPU 集群与高速存储网络。`modules/workspace` 作为所有工作负载模块的前置底座，承担五项核心职责：

1. **命名空间与 RBAC 强隔离**：每个 `Workspace` 集群级 CR 唯一映射一个同名主业务命名空间 `{workspace}` 与一个受控镜像构建命名空间 `{workspace}-build`，自动维护 `owner` / `admin` / `member` / `viewer` 四级角色与 `kp:workspace:{tenant}` 代理用户组绑定。
2. **租户间网络隔离（补齐设计）**：默认阻断不同租户命名空间之间的东西向容器直连（防止跨租户扫描开发机端口、未授权调用内网推理服务或干扰分布式训练 Rendezvous 端口），仅放行同租户互通、集群 DNS、共享网关与基础管控组件。
3. **两层算力资源模型（资源池 + 实例规格）**：对齐[算力牛算力资源模型](https://docs.neogpu.com/fundamentals/resource-pool/compute-resource-model.html)，通过 `ResourcePool` 抽象算力供给来源与计费属性（包年包月专属池、共享开发机池、弹性池、Spot 闲置池），通过 `InstanceType` 抽象单实例固定硬件规格（0/1/2/4/8 卡、CPU、内存、本地 NVMe、CPUSET 绑核与 RDMA 开关）。
4. **节点分布感知的可启动数量计算**：继承原 [wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 纯函数设计，按每台物理节点的真实剩余资源计算各规格当前实际可启动实例数（解决“集群总空闲 8 卡分散在两台机器各剩 4 卡时，8 卡规格实际可启动数为 0”的碎片感知问题）。
5. **多级资源配额与弹性队列调度**：结合 Kubernetes 原生 `ResourceQuota`（硬上限兜底）与 `Queue` CR（投影至 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `ClusterQueue` / `LocalQueue`），支持保障额度（`nominalQuota`）、跨池空闲借用上限（`borrowLimit`）及高低优先级抢占策略。

```mermaid
graph TD
    WS["Workspace (Cluster-Scoped)"] --> NS["主命名空间: {workspace}"]
    WS --> BNS["构建命名空间: {workspace}-build"]
    WS --> RBAC["ClusterRole + RoleBinding<br/>(owner/admin/member/viewer + Impersonation Group)"]
    WS --> RQ["ResourceQuota (kp-tenant-quota)"]
    WS --> NP["NetworkPolicy / CiliumNetworkPolicy<br/>(租户间东西向隔离)"]
    WS --> SSHSec["Secret: kubeport-ssh-authorized-keys<br/>(聚合内联公钥与 SSHKey CR)"]

    RP["ResourcePool (专属/共享/弹性/Spot)"] --> Nodes["GPU / CPU 物理节点集合<br/>(NodeSelector + Taints)"]
    IT["InstanceType (0/1/2/4/8 GPU 规格)"] --> Workloads["DevBox / TrainJob / InferService / RLJob / Sandbox"]
    Q["Queue (租户调度队列)"] --> Kueue["Kueue ClusterQueue & LocalQueue<br/>(NominalQuota + BorrowLimit + Preemption)"]
    RP -.供给算力.-> Q
```

## 2. 核心 CRD 模型定义

模块拥有 `workspace.scclabs.dev/v1alpha1` 组下的 5 个核心资源（源码见 `apis/workspace/v1alpha1/types.go`）：

| Kind | 作用域 | 短名称 | 核心 Spec 字段 | 核心 Status 输出契约 |
| :--- | :--- | :--- | :--- | :--- |
| `Workspace` | Cluster | `ws` | `displayName`、`members[]`（`name`/`role`/`sshPublicKeys`）、`resourcePools[]`、`quota`（月度卡时/存储上限/并发任务/并发沙箱）、`storagePools[]`、`suspend` | `phase`（`Pending`/`Running`/`Suspended`）、`namespace`、`usedGPUHoursThisMonth`、`conditions`（`NamespaceReady`/`RBACReady`/`AuthorizedKeysReady`/`QuotaReady`） |
| `ResourcePool` | Cluster | `rp` | `displayName`、`nodeSelector`、`taints[]`、`billingMode`（`subscription`/`elastic`/`spot`/`free`）、`instanceTypes[]`、`reservedForWorkspaces[]`、`rdmaEnabled`、`pricePerGPUHour` | `phase`、`totalGPU`、`allocatedGPU`、`freeGPU`、`healthyNodes`、`totalNodes` |
| `InstanceType` | Cluster | `it` | `cpu`、`memory`、`gpu`（`0` 表示无卡规格）、`gpuType`（如 `H800`/`L40S`）、`gpuMemoryGiB`、`ephemeralStorage`、`systemDiskGiB`、`cpuSetPinning`、`rdma`、`nodeSelector`、`toleration`、`billingFloorSeconds` | `phase`（`Ready`/`Invalid`）、`conditions`（提前暴露无效规格配置，防止下游控制器静默卡死） |
| `Queue` | Namespaced | `queue` | `workspace`、`resourcePool`、`nominalQuota`（保障卡数）、`borrowLimit`（空闲借用上限）、`priorityClass`、`preemptionPolicy`（`Never`/`LowerPriority`/`LowerOrEqualPriority`） | `state`（`Open`/`Closed`/`Suspended`）、`runningJobs`、`pendingJobs`、`admittedGPU` |
| `SSHKey` | Namespaced | `sk` | `owner`（对应 `WorkspaceMember.Name`）、`type`（`ssh-ed25519`/`ssh-rsa`/`ecdsa-sha2-nistp256`）、`publicKey`、`comment` | `fingerprint`（`SHA256:...` 标准指纹）、`conditions`（`Parsed` 静态合法性校验） |

## 3. 核心机制与纯函数设计（导入与增强）

### 3.1 租户 RBAC 与 Kubernetes Impersonation 授权闭环（`pkg/tenancy`）

无论外部研发团队通过自研网关集成，还是使用 `kp-hub` 聚合访问，平台均遵循**最小权限下沉至集群本地 RBAC** 原则：

- **四级成员角色**：`WorkspaceReconciler` 为每个租户动态生成集群级 `ClusterRole`（命名为 `kp-ws-{workspace}-{role}`，避免命名空间内管理员自行篡改 `Role` 提权），并在租户命名空间内通过 `RoleBinding`（`kp-{role}`）绑定对应成员：
  - `viewer`：仅授予 `get`、`list`、`watch` 只读权限；
  - `member`：授予命名空间内工作负载的读写与创建删除权限；
  - `admin` / `owner`：额外包含批量清理（`deletecollection`）与成员协同管理权限。
- **Impersonation Group 基础可见性绑定**：自动生成 `kp-ws-{workspace}-group` `ClusterRole` 并绑定至 `Group: kp:workspace:{workspace}`（只读权限集），使上游网关携带 `Impersonate-Group: kp:workspace:{workspace}` 转发的请求无需枚举用户名即可安全列出授权命名空间资源，而写操作仍严格受每用户独立 `RoleBinding` 约束。
- **成员移除即时吊销 SSH 与 RBAC**：`tenancy.KeyLines(ws, keys)` 合并 `Workspace.spec.members[].sshPublicKeys` 与命名空间下的 `SSHKey` CR 时，强制校验 `SSHKey.spec.owner` 仍存在于当前 `Workspace.spec.members` 列表中。一旦成员被移出 `Workspace`，下一轮 Reconcile 立即同步更新 `kubeport-ssh-authorized-keys` Secret 并清理过期 `RoleBinding`。

### 3.2 租户间网络隔离设计（补齐设计）

针对合仓前规划清单中的“租户间网络隔离”要求，平台在基于 [Cilium](https://docs.cilium.io/en/stable/)（推荐生产 CNI）或任意兼容标准 `networking.k8s.io/v1.NetworkPolicy` 的 CNI 之上实施**默认零信任东西向隔离**：

1. **基准隔离策略（`kp-tenant-isolation` `NetworkPolicy`）**：由 `WorkspaceReconciler` 在每个租户主命名空间 `{workspace}` 与构建命名空间 `{workspace}-build` 中自动创建：
   - **Ingress 入站规则**：
     - 允许来自同一租户主命名空间（`kubernetes.io/metadata.name: {workspace}`）内部所有 Pod 互通（保障多机 DDP/MPI/Ray 训练 Worker 间高速通信及开发机直连同租户推理服务）；
     - 允许来自平台系统命名空间（`kubernetes.io/metadata.name: kubeport-system`）及 Ingress/Gateway 控制器命名空间的入站流量（保障 `SSHGateway`、`kp-hub` Service Proxy、Prometheus 指标抓取与 HTTP 网关正常转发）；
     - **默认拒绝**来自其他租户命名空间（`ws-other`）及任何 `{tenant}-build` 构建命名空间的入站连接。
   - **Egress 出站规则**：
     - 主命名空间默认放行集群 DNS（UDP/TCP 53）、同租户 Pod、集群内 Harbor 镜像仓库与共享存储服务端点，拒绝访问其他租户命名空间 Pod CIDR；
     - 构建命名空间 `{workspace}-build` 禁止访问任何业务租户命名空间 Pod，防止恶意 `Dockerfile` 在 `RUN` 阶段横向探测内网算力负载。
2. **RDMA `HostNetwork` 场景补充防护**：当 8 卡分布式训练开启 `hostNetwork: true` 以直通 RoCE/IB 网卡时，Pod 共享宿主机网络命名空间，常规 CNI Pod NetworkPolicy 不再生效。此时依赖**专属资源池物理节点独占（8 卡整机分配 + 节点 Taint）**与 RoCE/InfiniBand PKey / VLAN 子网隔离共同保障跨租户训练流量零混跑。

### 3.3 资源池化与共享开发机池设计

对标[算力牛专属/共享资源池规范](https://docs.neogpu.com/fundamentals/resource-pool/manage-pools.html)，`ResourcePool` 支持四类池化形态：

| 资源池形态 | `billingMode` 配置 | 节点隔离与 GPU 分配策略 | 适用工作负载 |
| :--- | :--- | :--- | :--- |
| **专属/保障资源池** | `subscription` | 绑定 `reservedForWorkspaces` 与专属节点 Taint；负载独占整卡或整机（8 卡规格自动启用 RDMA） | 开发机、分布式训练、推理服务、强化学习 |
| **共享开发机池** | `subscription` / `elastic` | 专供开发机高频轻量交互；单台 8 卡节点允许最多 16 台开发机复用 GPU，可选配合 [HAMi](https://project-hami.io/docs/faq) 注入显存硬限额（如 `nvidia.com/gpumem`）防止单用户 OOM 影响邻租户 | 仅限 `DevBox`（准入层拦截训练与推理任务提交至共享池） |
| **按量弹性资源池** | `elastic` | 公共按需计费节点池，关机（`Paused`）即刻销毁 Pod 释放 GPU 停止计费 | 开发机、在线推理弹性扩容 |
| **Spot 闲置资源池** | `spot` | 低单价承载可中断负载，绑定低优先级 `PriorityClass`；当专属池或高优队列需要算力时优雅驱逐回收 | Spot 开发机、Checkpoint 容错训练、无状态推理副本 |
| **免费辅助池** | `free` | 纯 CPU 通用节点池，排斥 GPU 节点 | 2C4G `AICoder` 实例 |

### 3.4 节点分布感知的「可启动数量」纯函数算法（导入自 `pkg/instancetype`）

继承原 [wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 的纯函数模型，针对每个 `ResourcePool` 下的节点集合 $N$ 与活跃 Pod 集合 $P$：

1. **单 Pod 有效请求量提取（`PodRequests`）**：遵循 Kubernetes Scheduler 原生计算公式：
   $$\text{EffectiveRequest}(p) = \max\Big(\sum_{c \in \text{containers}} \text{req}(c),\ \max_{ic \in \text{initContainers}} \text{req}(ic)\Big) + \text{PodOverhead}(p)$$
2. **单节点剩余可用容量**：对每台 Ready 且未被 Cordoned 的节点 $n \in N$，计算：
   $$\text{Free}(n) = \text{Allocatable}(n) - \sum_{p \in P_n, \text{phase} \notin \{\text{Succeeded, Failed}\}} \text{EffectiveRequest}(p)$$
3. **按节点槽位求和可启动数（`Startable`）**：对于任意目标规格 $f \in \text{InstanceTypes}$（需求为 $r_{\text{gpu}}, r_{\text{cpu}}, r_{\text{mem}}$），其在池中的实时可启动实例数为各匹配节点独立可容纳槽位数之和：
   $$\text{Startable}(f) = \sum_{n \in N_{\text{match}}(f)} \min\left(\left\lfloor \frac{\text{Free}_{\text{gpu}}(n)}{r_{\text{gpu}}} \right\rfloor,\ \left\lfloor \frac{\text{Free}_{\text{cpu}}(n)}{r_{\text{cpu}}} \right\rfloor,\ \left\lfloor \frac{\text{Free}_{\text{mem}}(n)}{r_{\text{mem}}} \right\rfloor\right)$$
   当两台 8 卡节点各剩余 4 卡时，$\text{Startable}(4\times\text{GPU}) = 1 + 1 = 2$，而 $\text{Startable}(8\times\text{GPU}) = 0 + 0 = 0$，彻底杜绝用户提交 8 卡整机任务后因跨节点碎片导致无限 Pending。

### 3.5 资源队列与 Kueue 协同契约（导入自 `pkg/kf`）

`Queue` CR 为上层租户提供简洁的队列配额视图，底层由 `QueueReconciler` 以非结构化（`unstructured`，延续原 [wutz/workspace/pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf) 零强编译耦合策略）投影为 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 对象：

- 每个 `ResourcePool` 对应一个 Kueue `ResourceFlavor` 及关联 Cohort；
- 每个租户 `Queue` 在集群侧生成对应的 `ClusterQueue`（写入 `nominalQuota` 与 `borrowingLimit`，并根据 `preemptionPolicy` 配置 `reclaimWithinCohort: Any` 与同队列优先级抢占），同时在租户命名空间 `{workspace}` 下生成同名 `LocalQueue`；
- 当集群未安装 Kueue CRD 时，`QueueReconciler` 通过 `RESTMapper` 自动探测降级并在 `Conditions` 中标记，不影响无排队场景下基础工作负载直接运行。

## 4. 跨模块协同契约

- **向下游工作负载模块输出**：
  - 命名空间：`wellknown.WorkspaceNamespace(ws)`（`{workspace}`）与 `wellknown.BuildNamespace(ws)`（`{workspace}-build`）；
  - 统一公钥 Secret：`kubeport-ssh-authorized-keys`（由 `devbox` 模块直接只读挂载）；
  - 实例规格查询：`InstanceType` CR（由 `devbox`、`train`、`infer`、`rl`、`sandbox` 在调谐时读取以生成确定性 `corev1.ResourceRequirements`、节点亲和性与污点容忍）。
- **向计量模块输出**：标准标签 `workspace.scclabs.dev/name` 与 `workspace.scclabs.dev/resource-pool`，同时接收 `metering` 采集器回写的 `MeteringCollecting` 健康状态 Condition。

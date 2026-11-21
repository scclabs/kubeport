# KubePort 总体架构设计文档

本文档从分布式系统与大规模 AI 算力基础设施的**第一性原理**出发，阐述 **KubePort** 的四大设计公理、**“中心控制面 + 自治执行面 + 直连数据面”三层解耦架构**、单一事实来源（SSOT）切分铁律、多租户与全局工作空间路由模型、零信任安全防线及模块化单仓隔离边界。

## 1. 四大第一性原理设计公理

1. **基础设施机制（Mechanism）与商业计价策略（Policy）严格正交**
   - 全栈只解决确定性的物理系统问题：多租户控制/存储/网络隔离、拓扑感知调度、算存状态解耦、OCI 增量层组装、高并发边缘遥测读取与客观秒级物理资源—时间积分计量；
   - **只做计量（Metering），不做计价（Pricing）**：绝不内置套餐捆绑、阶梯定价、算力券或钱包扣款等产品计价策略，仅输出原样携带 `external_labels` 的秒级计量切片（`metering_records`），并对外提供可供第三方计费风控系统调用的一键冻结/恢复执行原语（`:suspend` / `:resume`）。
2. **单 PostgreSQL 声明式调谐与三层解耦（极简依赖 · 强一致 · 保护 `etcd`）**
   - **中心控制面（`kp-hub`）**以**单套 PostgreSQL** 作为唯一持久化底座，采用纯 Go 自研水平触发调谐循环（Level-Triggered Sync Engine：`desired_gen != synced_gen`、`LISTEN/NOTIFY` + `FOR UPDATE SKIP LOCKED` + Server-Side Apply）替代传统双写与外部消息队列/工作流引擎（**不引入 Redis、Kafka、Temporal**）；
   - **终态归档与激进卸载 `etcd`**：批处理负载进入终态后在 PG 事务内冻结归档并结算尾部账单，预留 5 分钟排空尾部日志后由 Dispatcher 主动清理子集群 CRD，根除高频列表查询打挂 `kube-apiserver` 或历史任务撑爆 `etcd` 的隐患；
   - **大带宽数据面直连边缘（不经 Hub）**：SSH 终端流、在线推理流量、权重读写及日志/指标流一律由客户端持 **15 分钟 Ed25519 STS JWT** 直连子集群边缘网关（本地缓存 `/.well-known/jwks.json` 离线验签，零中心库依赖；日志与监控流绝不进入 PostgreSQL）。
3. **全局 Workspace 抽象、队列集群锚定与算存状态解耦**
   - **全局逻辑空间 + 集群级队列锚定**：`Tenant`（直客 `DIRECT` / 批发渠道商 `WHOLESALE` / 子租户 `SUB_TENANT`）→ 全局 `Workspace`（跨集群统一成员 RBAC、`GLOBAL_S3` 数据集与镜像资产）→ 集群锚定 `Queue`（绑定具体物理 `cluster_id` 与 `resource_pool`，定义 `guaranteed_gpus` / `burst_gpus`）。提交任务只需指定 `queue` 即确定性路由至目标集群，无需在 URL 硬编码集群路径；
   - **算存状态正交解耦**：计算 Pod 是瞬态载体，开发环境系统盘（`{devbox}-system` PVC）、静态根隔离并行卷（`SharedVolume`）、两阶段原子校验落盘的模型/数据集资产（`Catalog`）是持久化锚点，贯通开发机挂起/`0-GPU` 改配、CSI 一致性快照转镜像、多机训练与零拷贝推理全闭环。
4. **物理硬件拓扑保真与单仓零横向耦合**
   - 精确建模节点离散可启动槽位（`Startable`）、大容量 `/dev/shm`、cgroup v2 `CPUSet` 绑核、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度与 IB/RoCE 亲和、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `Cohort` 借用与抢占、[LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片；源码层通过 `depguard` 与 `test/boundary` 严禁 `modules/*` 间横向 `import`。

## 2. 三层解耦架构拓扑与 SSOT 切分铁律

```mermaid
graph TB
    subgraph "调用方：内部研发、第三方 SaaS 平台与渠道分销商"
        direction LR
        ThirdParty["第三方 SaaS / 算力分销平台<br/>(统一对接 kp-hub Google AIP /v1 API)"]
        WebCLI["Web 控制台 + kpctl CLI / MCP<br/>(全栈交互端与 AI Agent 接入)"]
    end

    subgraph "中心聚合控制面：kp-hub (唯一对外控制面入口 · 多副本无状态)"
        direction LR
        HubAPI["API & IAM 网关层<br/>• AK/SK & OIDC 认证<br/>• 15min Ed25519 STS 签发 & JWKS<br/>• 咨询锁实时配额 & 存储亲和校验"]
        SyncEngine["多集群声明式调谐引擎 (Sync Engine)<br/>• Dispatcher (SKIP LOCKED + SSA 下发)<br/>• Informer Watcher (CAS 回写 + 故障归一)<br/>• 终态 5m 延迟 GC & 整点计量结算"]
    end

    PG[("PostgreSQL (唯一持久化事实源)<br/>tenants · principals · iam_bindings<br/>clusters · workspaces · queues<br/>workloads · volumes · templates · metering_records")]

    subgraph "内部自治执行面 & 直连边缘数据面：charts/kp-cluster (不对外暴露 K8s API)"
        direction TB
        K8sAPI["Kubernetes APIServer + Validating Webhook / CEL<br/>(内部执行面: *.scclabs.dev CRDs · Kueue Cohort/LocalQueue)"]
        subgraph "自治 Operator 矩阵"
            CoreOps["kp-operator-core<br/>workspace · storage · image · catalog · gateway · metering · observability"]
            WorkOps["kp-operator-workload<br/>主力: devbox · train · infer | 实验可选: rl · sandbox"]
        end
        EdgeGW["直连边缘数据面网关 (本地缓存 JWKS 离线验签，零中心库依赖)<br/>• Edge SSH Gateway (sshpiperd) · Gateway API / Envoy (推理与白标域名)<br/>• kp-o11y-gateway (VictoriaMetrics + VictoriaLogs · AST 租户隔离)"]
        K8sAPI --> CoreOps & WorkOps
    end

    ThirdParty & WebCLI -->|"1. 控制面 REST (/v1/*)"| HubAPI
    ThirdParty & WebCLI -. "3. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeGW
    HubAPI -->|"ACID 事务 + NOTIFY"| PG
    PG -->|"desired_gen != synced_gen"| SyncEngine
    SyncEngine -->|"2. Direct / mTLS Tunnel: SSA Apply & Watch"| K8sAPI
    SyncEngine -. "CAS 状态投影 / 终态归档 & 计量切片" .-> PG
```

### 2.1 单一事实来源（SSOT）切分铁律（详见 [`hub-and-clients.md`](../design/hub-and-clients.md)）

| 数据维度 | 唯一事实来源（SSOT） | 同步方向与闭环规则 |
| :--- | :--- | :--- |
| **集群、租户、Workspace、队列、IAM 凭证** | **PostgreSQL** | 仅存中心 PG；必要的 `Namespace`、镜像拉取 Secret 与 Kueue 队列由 Hub 单向推送至关联子集群。 |
| **工作负载期望配置与控制意图** | **PostgreSQL (`spec` + `desired_gen`)** | **PG → Spoke K8s**。API 层仅在 PG 事务内校验配额并落盘期望态，严禁在 HTTP Handler 内直接同步调用 K8s API。 |
| **工作负载运行期实时状态** | **Spoke K8s (`CRD Status`)** | **Spoke K8s → PG**。非终态任务以子集群自治 Operator 调谐结果为准，由 Watcher 以单调状态机 CAS 单向回写 PG。 |
| **终态历史归档与秒级计量流水** | **PostgreSQL** | 任务进入 `SUCCEEDED`/`FAILED`/`CANCELED` 后在 PG 同事务内冻结归档、生成尾部账单，并延迟 5 分钟触发 `GC_CLEANUP` 清理子集群 CRD 释放 `etcd`。 |

### 2.2 接口边界铁律：仅通过 `kp-hub` 对外提供对接，底层 K8s Operator 不对外暴露

> **对外契约唯一性声明**：`kp-hub` 暴露的 **Google AIP `/v1` RESTful JSON 聚合接口**（不提供 gRPC / ConnectRPC）与边缘 STS 数据面是平台**唯一对外对接面**（详见 [第三方 API 对接参考](../deployment/api-integration-reference.md)）。底层子集群 Kubernetes Operator（`charts/kp-cluster`）与 `*.scclabs.dev/v1alpha1` CRD 属于**平台内部执行实现细节**，不向业务方或第三方平台开放直连对接。

| 架构边界维度 | `kp-hub` 对外聚合接口（唯一对外对接面） | 底层 K8s Operator / CRD（内部执行面，严禁外部直连） |
| :--- | :--- | :--- |
| **状态一致性与 SSOT** | 统一在中心 PostgreSQL 事务内写入意图与 `desired_gen`，保障全局唯一事实源 | 外部直接写入子集群 CRD 会绕过中心 PG，导致期望态脑裂、漏计费与孤儿 GPU 算力 |
| **多租户配额与欠费风控** | 强一致事务咨询锁实时校验队列 `burst_gpus` / 父租户批发配额与 `SUSPENDED` 冻结拦截 | 子集群无全局两级 `Tenant` 与跨集群批发总配额视图，无法阻止超配与欠费继续提交 |
| **底层 `etcd` 与异构演进保护** | 屏蔽 K8s/K3s/BYOC 异构集群与 CRD 版本演进，中心 PG 永久归档终态并延迟 5m 自动回收子集群 CRD | 外部高频 `LIST` 与长期留存历史批处理对象极易打挂子集群 `kube-apiserver` 与 `etcd` |
| **数据面性能与安全收敛** | 通过 `POST /v1/iam:mintScopedToken` 签发 15m Ed25519 STS JWT 直连边缘网关，零中心带宽瓶颈 | 业务方无需也不应持有任何子集群 KubeConfig 凭据，彻底消除凭证泄露与越权风险 |

## 3. 多租户零信任纵深安全防线（详见 [安全与准入控制设计](./security-and-admission.md)）

系统在中心控制面与子集群侧协同构建四道刚性防线：
1. **中心 IAM、前置校验与短效 STS 离线验签**：中心 `kp-hub` 维护与租户解耦的 `Principal`（OIDC / AK/SK）与 `iam_bindings`，在写入事务内强制拦截冻结租户（`SUSPENDED`）、跨集群 `CLUSTER_LOCAL` 卷错配与超额配额；数据面边缘网关仅通过本地缓存的 `/.well-known/jwks.json` 离线校验 15 分钟单资源作用域 Ed25519 STS JWT；
2. **子集群纵深准入控制（Validating Webhook & CEL）与禁裸 Pod 铁律**：子集群 `kube-apiserver` 不对外暴露，仅接受 `kp-hub` Sync Engine 受控同步凭证写入白名单 CRD；同时在集群内保留 Validating Webhook / CEL 强制校验命名空间一致性、资源池白名单、受保护标签防篡改与 `HostNetwork` 整机独占限制，并严禁业务容器或非受控主体创建裸 `Pod`/`PV`；
3. **存储与运行时内核隔离**：并行存储 `SharedVolume` 在集群静态 `PV` 层物理锚定租户根路径（杜绝 `SubPath` 绕过），构建容器运行于无特权 Rootless 环境，不可信 Agent 代码关入 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 虚拟化沙箱；
4. **东西向网络隔离与观测语法树沙箱**：默认下发拒绝跨租户互访的 `NetworkPolicy`（推荐 [Cilium](https://docs.cilium.io/en/stable/)），并在边缘 `kp-o11y-gateway` 执行 AST 级 `namespace="ws-{id}"` 强制锁死。

## 4. 模块化单仓工程边界与全平台 API 组全景

| 模块分层 | 模块路径 | API Group (`v1alpha1`) | 核心 CRD / 控制面契约 | 定位与成熟度 |
| :--- | :--- | :--- | :--- | :--- |
| **中心聚合控制面** | `hub/` | Google AIP `/v1` + `cluster.scclabs.dev` | 单 PG 6 组核心表 + 水平触发 Sync Engine + Ed25519 STS + `ManagedCluster`（K8s/K3s/BYOC） | **Primary Control Plane / Standalone & Demo** |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`、`AICoder` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（当前主力交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Workspace`、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` + Gateway API 推理网关 + 按需伸缩 `kp-fileagent` | **Core（配套底座）** |
| **配套底座服务** | `modules/observability` | `o11y.scclabs.dev` | `ObservabilityConfig`、`AlertRule` + 边缘 `kp-o11y-gateway` | **Core（规划设计就绪）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | Hub PG `metering_records` 秒级切片 + 子集群 72h `UsageRecord` Outbox 物理核验 | **Core（集群侧已实现，Hub PG 切片规划就绪）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前架构设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前架构设计）** |

## 5. 延伸阅读索引

- **控制面与接口规范**：[中心聚合控制面与 Sync Engine 详细设计](../design/hub-and-clients.md) · [第三方平台对接 `kp-hub` Google AIP `/v1` 参考规范](../deployment/api-integration-reference.md)
- **安全与生产运维**：[多租户零信任安全与准入控制设计](./security-and-admission.md) · [生产高可用运维、GPU 故障自愈与升级灾备指南](../deployment/production-operations-and-ha.md)
- **模块设计与改进总账本**：[前身子项目导入、缺口补齐与 12 项工程改进总表](../design/legacy-migration-and-gap-analysis.md)

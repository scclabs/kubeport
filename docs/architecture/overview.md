# KubePort 总体架构设计文档

本文档从分布式系统与大规模 AI 算力基础设施的**第一性原理**出发，阐述 **KubePort** 的四大设计公理、**单集群优先的极简三层架构（无状态 API 网关 + 自治 Operator 执行面 + 直连边缘数据面）**、唯一对外接口边界、**多集群联邦可选扩展（`fleet` 模式）**、零信任安全防线及模块化单仓隔离边界。

## 1. 四大第一性原理设计公理

1. **基础设施机制（Mechanism）与公有云商业计费策略（Policy）清晰解耦**
   - 底层算力底座解决确定性的物理系统问题：多租户控制/存储/网络隔离、拓扑感知调度、算存状态解耦、OCI 增量层组装、高并发边缘遥测读取与客观秒级物理资源—时间积分计量；
   - **私有化参考定价统计与公有云纯物理流水双轨并行**：`kp-hub` 内置**按规格参考定价管理（`/v1/pricing`）**，专门用于私有化部署下的**使用情况统计与成本估算（`/v1/metering` 中的 `byInstanceType`）**；而面向 Layer 3 公有云对接的原始物理计量 Outbox 接口（`/v1/metering/records`、`/v1/workspaces/{ws}/meteringRecords`、`/v1/tenants/{tenant}/meteringRecords`）严格保持零定价、不含 `amount`/`currency`，绝不内置钱包、充值、阶梯折扣、算力券或发票逻辑，并对外提供可供上层风控调用的冻结/恢复执行原语。
2. **单集群优先与极简无状态三层解耦（零外部数据库 · 零中心数据瓶颈）**
   - **单集群开箱即用**：在单个 Kubernetes / K3s 集群中部署 `charts/kp-cluster`（开启 `api.enabled=true`），即可同时运行 **11 个自治 Operator** 与**无状态 REST API 网关（`kp-hub --mode=standalone`）**——**零外部 PostgreSQL、零 Redis/Kafka、零 `ManagedCluster` CRD、零反向隧道**；
   - **状态归属清晰**：单集群默认以 Kubernetes APIServer + `*.scclabs.dev/v1alpha1` CRD 作为集群内唯一事实源（SSOT），API 网关仅做鉴权与 per-caller RBAC 模拟（Impersonation），不维护旁路状态，支持多副本无状态水平扩展；
   - **大带宽数据面直连边缘（旁路 API 网关）**：SSH 终端流、在线推理流量、权重读写及日志/指标流一律由客户端持 **15 分钟 Ed25519 STS JWT** 直连集群边缘网关（本地缓存 `/.well-known/jwks.json` 离线验签，零外部库依赖）。
3. **算存状态正交解耦与物理硬件拓扑保真**
   - **算存状态解耦**：计算 Pod 是瞬态载体，开发环境系统盘（`{devbox}-system` PVC）、静态根隔离并行卷（`SharedVolume`）、两阶段原子校验落盘的模型/数据集资产（`Catalog`）是持久化锚点，贯通开发机挂起/`0-GPU` 改配、CSI 一致性快照转镜像、多机训练与零拷贝推理全闭环；
   - **硬件拓扑保真**：精确建模节点离散可启动槽位（`Startable`）、大容量 `/dev/shm`、cgroup v2 `CPUSet` 绑核、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度与 IB/RoCE 亲和、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `Cohort` 借用与抢占、[LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片。
4. **单仓零横向耦合与平滑多集群扩展**
   - 源码层通过 `depguard` 与 `test/boundary` 严禁 `modules/*` 间横向 `import`，每个领域仅通过 `apis/` CRD 契约解耦；
   - **多集群作为无侵入扩展**：单集群无状态网关（`--mode=standalone`）与多集群联邦控制面（`--mode=fleet`）复用**完全相同的 `kp-hub` 二进制、`/v1` & `/api/v1` REST 契约、OpenAPI 3.1、Ed25519 STS/JWKS 与 `kpctl`/MCP 客户端**。业务可从单集群（或多套独立单集群配合 `kpctl config use-context`）起步，按需平滑扩展至多集群联邦而无需重构上层调用或迁移集群内负载。

### 1.1 单集群 / 多集群 / 商业产品三层职责定位

为确保单集群技术底座保持**产品无关、轻量高可用**，同时支持多集群聚合与上层差异化产品/商业化演进，系统严格划分为三层边界：

| 架构层次 | 承载形态 | 核心职责（应该做） | 明确边界（严禁下沉） | 典型使用方 |
| :--- | :--- | :--- | :--- | :--- |
| **层 1 · 单集群底座与私有化交付** | `charts/kp-cluster` + `kp-hub --mode=standalone` | 零外部数据库开箱即用；11 个自治 Operator 与物理调度/存储/网络/观测闭环；**扁平 `Tenant` + 三级分级权限**（超级管理员管理租户/工作空间/用户/规格定价，租户管理员管理所属租户的用户与工作空间，普通用户使用授权工作空间负载）；**按规格参考定价（`/v1/pricing`）与用量成本统计（`/v1/metering`）**；不透明 `externalLabels` 透传、归一化 `diagnosisCode` 与纯物理 Outbox 导出（`/v1/metering/records`） | 严禁内置公有云支付钱包、充值、优惠券、复杂阶梯计费、发票或商业营销逻辑；多集群联邦专用路由（`:join`、`routingQueues`）返回 `501 STANDALONE_MODE` | 企业/高校私有化部署、多部门共享智算集群、单集群对接 Layer 3 API |
| **层 2 · 多集群联邦控制面** | `charts/kp-hub --mode=fleet` + 可选单 PostgreSQL | 跨地域/BYOC/K3s 集群纳管与 mTLS `:9443` 反向隧道；全网离散 `Startable` 库存聚合；**私有化内置控制台或无头 API（`--enable-console=false`）**；统一扁平租户（`/v1/tenants*`）、用户管理（`/v1/users*`）、规格定价统计（`/v1/pricing*` & `/v1/metering`）、集群锚定路由队列（`/v1/workspaces/{ws}/routingQueues*`）与纯物理秒级计量切片聚合（`/v1/tenants/{tenant}/meteringRecords`） | `metering_records` 原始物理流水严格不含 `amount`/`currency`；不承载支付网关、余额扣款、发票、客服工单等强公有云商业状态 | 大型企业多机房私有化平台、Layer 3 公有云统一多集群算力 API 底座 |
| **层 3 · 公有云商业产品层** | 独立产品后端与门户（如公司自有 `https://ai.paratera.com` AI 训推平台） | 公有云自身主/子账号与用户组管理、资源池/存储目录级授权、复式账本与商业定价/钱包余额/子账号消费配额、硬件故障自动免单与欠费保盘冻结、公有云训推控制台体验；仅通过 `kp-hub` 标准 `/v1` REST API 对接层 1 或层 2 | 不直连底层 `kube-apiserver`、不绕过 REST 契约直接操作 CRD | 公有云产品与业务研发团队（详见 [并行智算云 PRD](../product/paratera-ai-cloud-prd.md) 与 [交互演示](../product/paratera-ai-cloud-demo.html)） |

## 2. 默认推荐架构：单集群极简三层拓扑（`charts/kp-cluster` + `api.enabled=true`）

绝大多数智算团队、内部平台与自建多集群上层管控的业务方，推荐直接采用**单集群无状态一体化形态**：整套算力底座运行在单个 K8s / K3s 集群内，无需任何外置数据库或反向隧道。

```mermaid
graph TB
    subgraph "调用方：研发团队、AI Agent 与第三方业务平台"
        direction LR
        ThirdParty["第三方 SaaS / 业务平台<br/>(对接 /v1 RESTful JSON + OpenAPI 3.1)"]
        WebCLI["内嵌 Web 控制台 + kpctl CLI / MCP<br/>(多独立集群支持 kpctl config use-context 切换)"]
    end

    subgraph "单集群一体化交付：charts/kp-cluster (零外部 DB · 零反向隧道)"
        direction TB
        APIGW["无状态 REST API 网关：kp-hub --mode=standalone<br/>• API Key / Password / OIDC 鉴权 (Fail-Closed)<br/>• Per-Caller K8s RBAC 模拟 (Impersonate-User/Group)<br/>• 内存离散容量缓存 (aggregator) & 内嵌 Web 控制台<br/>• 15min Ed25519 STS 签发 & /.well-known/jwks.json"]

        K8sAPI["集群内部 Kubernetes APIServer + Validating Webhook / CEL<br/>(单集群唯一事实源 SSOT · 不对外暴露给租户)"]

        subgraph "自治 Operator 执行矩阵 (11 个零耦合模块)"
            CoreOps["kp-operator-core<br/>workspace · storage · image · catalog · gateway · metering"]
            WorkOps["kp-operator-workload<br/>主力: devbox · train · infer | 实验可选: rl · sandbox"]
        end

        EdgeDP["直连边缘数据面网关 (本地缓存 JWKS 离线验签，旁路 API 网关)<br/>• Edge SSH Gateway (sshpiperd) · Gateway API / Envoy (推理)<br/>• kp-fileagent (按需流式文件) · VictoriaMetrics/Logs (观测)"]

        APIGW -->|"In-Cluster Impersonation"| K8sAPI
        K8sAPI --> CoreOps & WorkOps
    end

    ThirdParty & WebCLI -->|"1. 控制面 REST (/v1/* & /api/v1/*)"| APIGW
    ThirdParty & WebCLI -. "2. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeDP
    EdgeDP -. "定时拉取公钥" .-> APIGW
```

### 2.1 接口边界铁律：统一通过 REST API 网关对接，底层 `kube-apiserver` 不对外暴露

> **对外契约唯一性声明**：无论是单集群模式还是多集群扩展模式，`kp-hub` 暴露的 **Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON API**（配套 OpenAPI 3.1 `GET /v1/openapi.json`，不提供 gRPC / ConnectRPC）与边缘 STS 数据面始终是平台**唯一对外对接面**（详见 [全功能 REST API 参考规范](../deployment/api-integration-reference.md)）。底层 Kubernetes Operator 与 `*.scclabs.dev/v1alpha1` CRD 属于**集群内部执行引擎**，不向业务方或租户直接开放 `kube-apiserver` 连接。

| 架构边界维度 | `kp-hub` 对外 REST API 网关（唯一对外对接面） | 底层 K8s Operator / CRD（内部执行面，不对外直连） |
| :--- | :--- | :--- |
| **认证与权限收敛** | 统一承担 API Key / Password / OIDC 鉴权，并透传 `Impersonate-User`/`Impersonate-Group` 交由集群 RBAC 裁决 | 租户与业务方不持有任何 kubeconfig 凭据，从根源消除凭证泄露与越权创建裸 Pod/PV 风险 |
| **语义抽象与版本屏蔽** | 暴露稳定 OpenAPI 3.1 契约、幂等重试（`Idempotency-Key`）、离散可启动容量缓存与统一错误码 | 屏蔽底层 K8s/K3s 版本、Volcano/Kueue/LWS 调度细节及 CRD 内部演进 |
| **数据面性能与隔离** | 通过 `POST /v1/sts/token` 签发 15m Ed25519 STS JWT 直连边缘网关，零 API 网关带宽瓶颈 | 避免大带宽日志、终端与推理流量冲击 `kube-apiserver` |
| **多集群平滑演进** | 上层只需按同一契约对接单集群 API；若未来切换为多集群联邦模式，客户端与集成代码零改造 | 集群内 Operator 与 CRD 运行方式保持 100% 不变 |

### 2.2 多独立单集群的轻量用法（无需中心 Hub）

如果业务团队已有自己的上层业务平台（如自建多租户门户或分销系统），或运维团队希望彻底避免中心管控单点，**无需部署联邦 Hub**：
- 每个算力集群独立部署 `charts/kp-cluster`（开启 `api.enabled=true`、`agent.enabled=false`）；
- 上层业务平台直接按集群维度对接各自的无状态 REST API；
- 工程师与 AI Agent 使用 `kpctl config set-context / use-context` 在多个独立单集群间无缝切换。

## 3. 可选架构扩展：多集群联邦聚合模式（`charts/kp-hub --mode=fleet`）

当平台自身需要统一纳管多个跨地域/跨机房/边缘 K3s/BYOC 集群，并提供统一聚合入口、零入站端口 mTLS 反向隧道或集中式商业多租户管控时，可按需启用 **多集群联邦扩展模式（`--mode=fleet`，当前处于实验阶段）**。

```mermaid
graph TB
    subgraph "调用方：统一接入同一套 /v1 REST 契约"
        Clients["第三方平台 · Web 控制台 · kpctl CLI / MCP"]
    end

    subgraph "多集群联邦扩展：charts/kp-hub --mode=fleet"
        direction LR
        HubAPI["多集群 API & 联邦网关<br/>• 统一认证 & 15m Ed25519 STS / JWKS<br/>• 跨集群聚合库存 (aggregator)<br/>• ManagedCluster 路由 & mTLS :9443 隧道终止"]
        SyncEngine["可选持久化与声明式调谐引擎 (Sync Engine)<br/>• 单套 PostgreSQL (不引入 Redis/Kafka/Temporal)<br/>• Dispatcher (SKIP LOCKED + SSA) & Watcher (CAS)<br/>• 终态归档、5m 延迟 CRD 清理与集中计量切片"]
    end

    PG[("可选单套 PostgreSQL<br/>(未配置时默认内存存储)<br/>工作负载意图 · 终态归档 · 计量流水")]

    subgraph "纳管的算力子集群 (Spoke: charts/kp-cluster + agent.enabled=true)"
        Spoke1["集群 A (标准 K8s GPU)<br/>DIRECT 专线 / mTLS TUNNEL"]
        Spoke2["集群 B (边缘 K3s / BYOC)<br/>kp-cluster-agent 零入站反向隧道"]
    end

    Clients -->|"1. REST (/v1/*)"| HubAPI
    HubAPI <--> SyncEngine
    SyncEngine <--> PG
    HubAPI & SyncEngine -->|"2. Direct / mTLS :9443 Tunnel"| Spoke1 & Spoke2
    Clients -. "3. 持 15m STS JWT 直连各集群边缘数据面" .-> Spoke1 & Spoke2
```

### 3.1 多集群持久化扩展下的 SSOT 切分规则（启用单套 PostgreSQL 时）

在默认无状态单集群模式下，集群 K8s APIServer 即是唯一事实源；仅当启用多集群联邦与单套 PostgreSQL 持久化（详见 [`hub-and-clients.md` §4](../design/hub-and-clients.md)）时，系统按以下 SSOT 规则切分中心数据库与子集群职责：

| 数据维度 | 唯一事实来源（SSOT） | 同步方向与闭环规则 |
| :--- | :--- | :--- |
| **集群注册、全局租户/空间、队列与 IAM 凭证** | **中心 PostgreSQL** | 仅存中心 PG；必要的 `Namespace`、镜像拉取 Secret 与 Kueue 队列由 Hub 单向推送至关联子集群。 |
| **工作负载期望配置与控制意图** | **中心 PostgreSQL (`spec` + `desired_gen`)** | **PG → Spoke K8s**。经 `FOR UPDATE SKIP LOCKED` + Server-Side Apply 水平触发幂等下发。 |
| **工作负载运行期实时状态** | **Spoke K8s (`CRD Status`)** | **Spoke K8s → PG**。以子集群自治 Operator 调谐结果为准，由 Watcher 以单调状态机 CAS 回写 PG。 |
| **终态历史归档与集中计量流水** | **中心 PostgreSQL** | 批处理任务进入终态后在 PG 事务内冻结归档并结算尾部计量，延迟 5 分钟清理子集群 CRD 保护 `etcd`。 |

> 在多集群扩展模式下，系统使用统一的扁平 `Tenant` → 全局 `Workspace` → 集群锚定 `Queue`（`routingQueues`）模型，配合 `users`（超级管理员 / 租户管理员 / 普通用户）与 `spec_prices`（按规格统计参考单价）共同服务私有化部署与 Layer 3 公有云对接（详见 [`hub-and-clients.md`](../design/hub-and-clients.md)）。

## 4. 多租户零信任纵深安全防线（详见 [安全与准入控制设计](./security-and-admission.md)）

系统在单集群内即可独立完整生效四道刚性防线（多集群联邦扩展在此基础上叠加中心事务前置校验）：
1. **无状态认证、RBAC 模拟与短效 STS 离线验签**：`kp-hub` 默认 Fail-Closed 校验 API Key / Password / OIDC 凭据，通过 per-caller `Impersonate-User`/`Impersonate-Group` 将鉴权完全委托给集群 RBAC；数据面边缘网关仅通过本地缓存的 `/.well-known/jwks.json` 离线校验 15 分钟 Ed25519 STS JWT；
2. **集群准入控制（Validating Webhook & CEL）与禁裸 Pod 铁律**：集群 `kube-apiserver` 不对租户暴露；内置 Validating Webhook / CEL 强制校验命名空间一致性、资源池白名单、受保护标签防篡改与 `HostNetwork` 整机独占限制，严禁租户主体创建裸 `Pod`/`PV`；
3. **存储与运行时内核隔离**：并行存储 `SharedVolume` 在集群静态 `PV` 层物理锚定租户根路径（杜绝 `SubPath` 绕过），构建容器运行于无特权 Rootless 环境，不可信 Agent 代码关入 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 虚拟化沙箱；
4. **东西向网络隔离与观测语法树沙箱**：默认下发拒绝跨租户互访的 `NetworkPolicy`（推荐 [Cilium](https://docs.cilium.io/en/stable/)），并在边缘 `kp-o11y-gateway` 执行 AST 级 `namespace="{ws}"` 强制锁死。

## 5. 模块化单仓工程边界与全平台 API 组全景

| 模块分层 | 模块路径 | API Group (`v1alpha1`) | 核心 CRD / 控制面契约 | 定位与成熟度 |
| :--- | :--- | :--- | :--- | :--- |
| **API 网关与多集群扩展** | `hub/` | Google AIP `/v1` & `/api/v1` + `cluster.scclabs.dev` | **单集群默认**：无状态 `standalone` REST 网关 + RBAC 模拟 + Ed25519 STS + 内嵌控制台<br>**多集群扩展**：`ManagedCluster` + mTLS 隧道 + 可选单 PG & Sync Engine | **Standalone 推荐交付 / Fleet 可选扩展（实验性）** |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`（统一覆盖 GPU 与纯 CPU 规格） | **Core（当前主力交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（当前主力交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Tenant`、`Workspace`、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` + Gateway API 推理网关 + 按需伸缩 `kp-fileagent` | **Core（配套底座）** |
| **配套底座服务** | `modules/observability` | `o11y.scclabs.dev` | `ObservabilityConfig`、`AlertRule` + 边缘 `kp-o11y-gateway` | **Core（规划设计就绪）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | 单集群 72h `UsageRecord` 精确物理计量账本（多集群扩展支持 Hub PG `metering_records` 持久化切片） | **Core（单集群已实现，联邦 PG 切片规划就绪）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前架构设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前架构设计）** |

## 6. 延伸阅读索引

- **网关与多集群扩展设计**：[API 网关、客户端与多集群联邦扩展详细设计](../design/hub-and-clients.md) · [KubePort 全功能 REST API 参考规范](../deployment/api-integration-reference.md)
- **单集群部署与运维**：[单集群一体化部署与第三方对接指南](../deployment/standalone-and-demo.md) · [单集群基础设施环境准备与 `charts/kp-cluster` 部署指南](../deployment/operator-integration.md) · [生产高可用运维、GPU 节点故障自愈与升级灾备指南](../deployment/production-operations-and-ha.md)
- **安全与网关设计**：[多租户零信任安全与准入控制设计](./security-and-admission.md) · [资源计量与按规格定价统计设计](../design/metering.md)

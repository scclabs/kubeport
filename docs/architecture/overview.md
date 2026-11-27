# KubePort 总体架构设计文档

本文档从分布式系统与大规模 AI 算力基础设施的**第一性原理**出发，阐述 **KubePort** 的四大设计公理、**极简无状态单集群三层架构（无状态 API 网关 + 自治 Operator 执行面 + 直连边缘数据面）**、唯一对外接口边界、单一 `Workspace` 隔离模型、零信任安全防线及模块化单仓隔离边界。

## 1. 四大第一性原理设计公理

1. **基础设施机制（Mechanism）与商业化控制面策略（Policy）彻底分离**
   - **单集群底座（`kubeport`）**仅解决确定性的物理系统问题：多工作空间控制/存储/网络隔离、`ResourcePool.spec.autoAllocate` 空闲整机自动纳管、拓扑感知调度、算存状态解耦、OCI 增量层组装、高并发边缘遥测读取与客观秒级物理资源—时间积分计量；
   - **纯物理计量与零商业污染**：`UsageRecord`（`/v1/metering`、`/v1/metering/records`）严格保持零定价、不含 `unitPrice`/`amount`/`currency`，绝不内置钱包、充值、定价规则、用户口令库或包节点订单状态机，仅对外提供可供上层风控调用的冻结/恢复执行原语（`:suspend`/`:unsuspend`）。
2. **极简无状态单集群三层解耦（零外部数据库 · 零反向隧道 · 零中心瓶颈）**
   - **单集群开箱即用**：在单个 Kubernetes / K3s 集群中部署 `charts/kp-cluster`（开启 `api.enabled=true`），即可同时运行 **11 个自治 Operator（32 个 CRD）** 与**无状态 REST API Server（`kp-apiserver`）**——**零外部 PostgreSQL、零 Redis/Kafka、零用户/定价 Secret/CRD、零反向隧道**；
   - **状态归属清晰**：Kubernetes APIServer + `*.scclabs.dev/v1alpha1` CRD 是单集群内唯一事实源（SSOT）；`kp-apiserver` 通过 API Key / OIDC / `--accounts-file` 及可选 **Trusted JWKS Bearer JWT**（`--trusted-jwks-url` / `--trusted-jwt-issuer`）无状态验签并发起 K8s RBAC 模拟，仅保留内存离散容量缓存与 24h 幂等缓存；默认内嵌零构建单页 **Cluster & OpenAPI Inspector**（`/` & `/docs`）方便单集群开发与排障。
   - **大带宽数据面直连边缘（旁路 API 网关）**：SSH 终端流、在线推理流量与边缘数据通道由客户端直连集群边缘网关（L7 推理 / `ExtraPorts` 预览可通过 `HTTPGateway` + `GatewayRoute` `/v1/auth/verify` 或 15 分钟 Ed25519 STS JWT + `/.well-known/jwks.json` 鉴权）。
3. **单一 `Workspace` 隔离原语与物理硬件拓扑保真**
   - **合并原 Tenant/Workspace 为单一 `Workspace`**：`Workspace` 是唯一的租户/项目隔离边界，1:1 映射一个 Kubernetes Namespace、RBAC 成员权限、`spec.network` 网络策略、资源池/存储池白名单与物理配额上限（`maxPods`、`maxStorageGiB`、`spec.quota.maxDedicatedGateways`）；同组织跨空间闲置 GPU 借用通过可选字段 `spec.cohort`（默认 `root-gpu-pool`，映射至 Kueue `ClusterQueue.spec.cohort`）与 `spec.managedQueues` 表达，工作负载/计量层可通过注解透传 `externalLabels`；
   - **算存状态正交解耦与硬件拓扑保真**：计算 Pod 是瞬态载体，持久化锚点为系统盘 PVC、并行共享卷（`SharedVolume`）与目录版本资产（`Catalog`）；精确建模节点离散可启动槽位（`Startable`）、同构节点自动合成 `elastic-*` 弹性池、`ResourcePool.spec.autoAllocate` 整机独占纳管、四级 `PriorityClass`（含 `kp-spot-opportunistic` 抢占式混部）、大容量 `/dev/shm`、cgroup v2 `CPUSet` 绑核、统一 `kube-scheduler` 单调度器与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `Cohort` 借用 / `PodGroup` 成组准入、[LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片。
4. **单仓零横向耦合与清晰的上下层边界**
   - 源码层通过 `depguard` 与 `test/boundary` 严禁 `modules/*` 间横向 `import`，每个领域仅通过 `apis/` CRD 契约解耦；
   - **多集群聚合、商业系统与完整 Web 控制台**：已完全独立至同仓嵌套子项目 [**`kubeport-cloud/`**](../../kubeport-cloud/README.md)，通过标准 REST API 与 60s Ed25519 JWT 委派接入多个单集群 `kp-apiserver`。

### 1.1 底座与多集群商业控制面（`kubeport-cloud`）两层职责定位

| 架构层次 | 承载形态 | 核心职责（应该做） | 明确边界（严禁下沉） | 典型使用方 |
| :--- | :--- | :--- | :--- | :--- |
| **层 1 · 极简单集群算力底座（主仓库）** | `charts/kp-cluster`（11 个 Operator · 32 CRD + 无状态 `kp-apiserver`） | 零外部数据库开箱即用；11 个自治 Operator 与物理调度/存储/网络闭环；单一 `Workspace` 隔离、`spec.cohort` 共享借用与 `:suspend`/`:unsuspend` 保盘冻结；`ResourcePool.spec.autoAllocate` 空闲整机纳管；Trusted JWKS JWT + `/v1` & `/docs` Inspector；纯物理 `UsageRecord` 导出 | 严禁内置外部数据库/隧道、商业用户/账号管理库、价格表、预付费钱包、付费订单或复杂 React 门户 | 研发自用单集群、AI 算力执行集群、第三方接入底盘 |
| **层 2 · 多集群商业控制面与控制台（[`kubeport-cloud/`](../../kubeport-cloud/README.md)）** | 独立服务 `kp-cloud`（Huma v2 + PostgreSQL + React Console） | 多集群注册与 `/v1/overview`/`/v1/inventory` 聚合代理、中央 IAM 与 Ed25519 JWKS 60s JWT 签发、工作空间主钱包与子钱包划拨、公开云参考定价同步、按天包节点 `ResourcePoolOrder`（`sellableNodes` 核验与 Transactional Outbox）、增量去重扣费与完整 Web 控制台 | 不私连底层 `kube-apiserver`、不在 PG 中镜像工作负载态，仅经 REST `/v1` 与各单集群交互 | 多集群云平台运营、公有云/商业化团队（见 [PRD](../../kubeport-cloud/docs/product/paratera-ai-cloud-prd.md)） |

## 2. 单集群极简三层架构拓扑（`charts/kp-cluster` + `api.enabled=true`）

整套算力底座运行在单个 K8s / K3s 集群内，无需任何外置数据库、中心联邦组件或反向隧道：

```mermaid
graph TB
    subgraph "调用方：研发团队、AI Agent 与上层业务平台"
        direction LR
        ThirdParty["上层业务平台 / 垂直 SaaS<br/>(对接 /v1 RESTful JSON + OpenAPI 3.1)"]
        WebCLI["内嵌 Web 控制台 + kpctl CLI / MCP<br/>(通过 kpctl config 管理端点与账号上下文)"]
    end

    subgraph "单集群一体化交付：charts/kp-cluster (零外部 DB · 零反向隧道)"
        direction TB
        APIGW["无状态 REST API Server：kp-apiserver<br/>• API Key / Trusted JWKS JWT 集群级 AuthN (Fail-Closed)<br/>• 最小权限 ServiceAccount 直连 (多租户 RBAC 归属 kubeport-cloud)<br/>• 内存离散容量缓存 (inventory) & 24h 幂等缓存<br/>• 15min Ed25519 STS 签发 & /.well-known/jwks.json<br/>• 内置零构建 Cluster & OpenAPI Inspector (/ & /docs)"]

        K8sAPI["集群内部 Kubernetes APIServer + ResourceQuota / NetworkPolicy<br/>(集群物理执行唯一事实源 SSOT · 不对外暴露)"]

        subgraph "自治 Operator 执行矩阵 (11 个零耦合模块 · 32 个 CRD)"
            CoreOps["kp-operator-core<br/>workspace · storage · image · catalog · gateway · metering"]
            WorkOps["kp-operator-workload<br/>主力: devbox · train · infer | 实验可选: rl · sandbox"]
        end

        EdgeDP["直连边缘数据面网关 (本地缓存 JWKS / /v1/auth/verify 转发鉴权)<br/>• 共享/专属 SSHGateway (pkg/sshacl) · HTTPGateway + GatewayRoute<br/>• 静态 kp-fileagent (文件流中转) · 规划中边缘观测栈"]

        APIGW -->|"Least-Privilege ServiceAccount"| K8sAPI
        K8sAPI --> CoreOps & WorkOps
    end

    ThirdParty & WebCLI -->|"1. 控制面 REST (/v1/*)"| APIGW
    ThirdParty & WebCLI -. "2. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeDP
    EdgeDP -. "定时拉取公钥" .-> APIGW
```

### 2.1 接口边界铁律：统一通过 REST API 网关对接，底层 `kube-apiserver` 不对外暴露

> **对外契约唯一性声明**：`kp-apiserver` 暴露的 **Google AIP `/v1` RESTful JSON API**（配套 OpenAPI 3.1 `GET /v1/openapi.json`，不提供 gRPC / ConnectRPC）与边缘 STS 数据面是平台**唯一对外对接面**（详见 [全功能 REST API 参考规范](../deployment/api-integration-reference.md)）。底层 Kubernetes Operator 与 `*.scclabs.dev/v1alpha1` CRD 属于**集群内部执行引擎**，不向业务方或用户直接开放 `kube-apiserver` 连接。

| 架构边界维度 | `kp-apiserver` 对外 REST API Server（唯一对外对接面） | 底层 K8s Operator / CRD（内部执行面，不对外直连） |
| :--- | :--- | :--- |
| **认证与权限分层** | `kubeport-cloud` 负责用户/角色与空间级 RBAC 授权；`kp-apiserver` 负责集群级 API Key / Trusted JWKS AuthN 与物理边界校验，以自身 ServiceAccount 执行集群调用 | 调用方不持有任何 kubeconfig 凭据，从根源消除凭证泄露与越权创建裸 Pod/PV 风险 |
| **语义抽象与版本屏蔽** | 暴露稳定 OpenAPI 3.1 契约、幂等重试（`Idempotency-Key`）、离散可启动容量缓存与统一错误码 | 屏蔽底层 K8s/K3s 版本、Kueue/LWS 调度细节及 CRD 内部演进 |
| **数据面性能与隔离** | 通过 `POST /v1/sts/token` 签发 15m Ed25519 STS JWT 直连边缘网关，零 API 网关带宽瓶颈 | 避免大带宽日志、终端与推理流量冲击 `kube-apiserver` |

### 2.2 多套独立集群的轻量协同

当企业拥有多个地域或机房的算力集群时，每个集群独立部署一套 `charts/kp-cluster`（开启 `api.enabled=true`），彻底消除中心联邦数据库单点与反向隧道运维负担：
- 上层业务平台按集群维度直接调用各自的无状态 `/v1` REST API；
- 工程师与 AI Agent 使用 `kpctl config set-context / use-context` 在多个独立集群间无缝切换。

## 3. 零信任纵深安全防线（详见 [安全与准入控制设计](./security-and-admission.md)）

系统在单集群内独立完整生效四道刚性防线：
1. **无状态集群认证与短效 STS 离线验签**：`kp-apiserver` 默认 Fail-Closed 校验 API Key / Trusted JWKS JWT 凭据（多租户角色与 workspace 归属由上层 `kubeport-cloud` 在代理层统一强制执行）；数据面边缘网关通过本地缓存的 `/.well-known/jwks.json` 离线校验 15 分钟 Ed25519 STS JWT；
2. **集群准入控制（Validating Webhook & CEL）与禁裸 Pod 铁律**：集群 `kube-apiserver` 不对用户暴露；内置 Validating Webhook / CEL 强制校验命名空间一致性、资源池白名单、受保护标签防篡改与 `HostNetwork` 整机独占限制，严禁业务主体创建裸 `Pod`/`PV`；
3. **存储与运行时内核隔离**：并行存储 `SharedVolume` 在集群静态 `PV` 层物理锚定工作空间根路径（杜绝 `SubPath` 绕过），构建容器运行于无特权 Rootless 环境，不可信 Agent 代码关入 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 虚拟化沙箱；
4. **东西向网络隔离与观测语法树沙箱**：默认下发拒绝跨空间互访的 `NetworkPolicy`（推荐 [Cilium](https://docs.cilium.io/en/stable/)），并在边缘 `kp-o11y-gateway` 执行 AST 级 `namespace="{ws}"` 强制锁死。

## 4. 模块化单仓工程边界与全平台 API 组全景

| 模块分层 | 模块路径 | API Group (`v1alpha1`) | 核心 CRD / 控制面契约 | 定位与成熟度 |
| :--- | :--- | :--- | :--- | :--- |
| **无状态 API Server** | `apiserver/` | Google AIP `/v1` | 无状态单集群 REST API Server + Trusted JWKS + 物理隔离守卫 + Ed25519 STS + 内置 `/` & `/docs` Inspector | **Core（主力交付）** |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`（统一覆盖 GPU 与纯 CPU 规格） | **Core（当前主力交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（当前主力交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Workspace`（含 `spec.cohort` / `spec.managedQueues` / `status.effectiveCohort`）、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` + Gateway API 推理网关 + 按需伸缩 `kp-fileagent` | **Core（配套底座）** |
| **配套底座服务** | `modules/observability` | `o11y.scclabs.dev` | `ObservabilityConfig`、`AlertRule` + 边缘 `kp-o11y-gateway` | **Core（规划设计就绪）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | 单集群纯物理 `UsageRecord` + `UsageRecordStatus` 计量账本（零定价；商业定价与计费归属 `kubeport-cloud/`） | **Core（配套底座）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前架构设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前架构设计）** |

## 5. 延伸阅读索引

- **API Server 与规范**：[API Server 与客户端设计 (`apiserver` & `kpctl`)](../design/apiserver-and-clients.md) · [KubePort 全功能 REST API 参考规范](../deployment/api-integration-reference.md)
- **单集群部署与运维**：[单集群一体化部署与第三方对接指南](../deployment/standalone-and-demo.md) · [单集群基础设施环境准备与 `charts/kp-cluster` 部署指南](../deployment/operator-integration.md) · [生产高可用运维、GPU 节点故障自愈与升级灾备指南](../deployment/production-operations-and-ha.md)
- **安全与网关设计**：[多租户零信任安全与准入控制设计](./security-and-admission.md) · [资源计量与按规格定价统计设计](../design/metering.md)

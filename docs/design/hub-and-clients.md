# API 网关控制面、客户端与多集群联邦扩展设计（`hub/` & `cli/` & `web/`）

> **双场景定位（私有化开箱部署 + 对外 API 对接 Layer 3 公有云）**：
> - **私有化部署**：内置 Web 控制台、扁平多租户管理、三层权限分级（**超级管理员**管理租户/工作空间/用户/规格定价，**租户管理员**管理所属租户的用户/工作空间，**普通用户**管理授权工作空间负载）以及**按实例规格参考定价管理（`/v1/pricing`）与使用情况成本统计（`/v1/metering`）**；
> - **对外 API（Layer 3 公有云对接）**：可通过 `--enable-console=false` 无头运行，统一暴露 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1、15 分钟 Ed25519 STS 令牌、`externalLabels` 透传以及**零定价纯物理计量 Outbox（`/v1/metering/records`）**。
>
> **默认架构基线（单集群优先 / `--mode=standalone`）**：随算力集群同部署的 `kp-hub` API 网关 + 集群内全套自治 Operators（`charts/kp-cluster`）+ 按调用方身份 Kubernetes RBAC Impersonation + 数据面 15 分钟 Ed25519 STS 直连——**零外部数据库起步、零 `ManagedCluster` CRD、零反向隧道**（按需可挂载单套 PostgreSQL 持久化用户与规格定价）。
>
> **可选多集群扩展（联邦模式 / `--mode=fleet`）**：当业务演进至跨机房 / 跨可用区异构算力调度或 BYOC / 边缘单机 K3s 纳管时，无缝切换为独立中心 `kp-hub` + `kp-cluster-agent` mTLS `:9443` 反向隧道 + 可选单 PostgreSQL 持久化底座，对外 REST API、STS 令牌与 `kpctl` / MCP 体验 **100% 保持不变**。

- **核心组件**：
  - `cmd/kp-hub`：多副本无状态 REST API 网关与内嵌控制台宿主（支持 `--mode=standalone` 单集群模式与 `--mode=fleet` 多集群联邦模式；注：出于历史兼容，`cmd/kp-hub` 与 `charts/kp-hub` 代码默认参数仍为 `fleet`，单集群随 `charts/kp-cluster` 部署时通过 `--set api.enabled=true --set agent.enabled=false` 显式启用 `standalone`）；
  - `cli/`（`cmd/kpctl` 命令行与内置 MCP Server）与 `web/`（编译期内嵌至 `kp-hub` 的 React 控制台）；
  - `cmd/kp-cluster-agent`（**多集群扩展组件**）：用于将防火墙后方的私有 K8s / BYOC / 单机 K3s 集群经 mTLS `:9443` 反向隧道接入中心 `kp-hub`。
- **核心架构定位（平台唯一对外集成入口）**：
  - 无论单集群还是多集群扩展，**私有化终端用户与 Layer 3 公有云产品后端统一且仅通过 `kp-hub` 暴露的 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1 接口对外对接**（不提供 gRPC / ConnectRPC，底层 K8s Operator 与 CRD 不对外开放直连），同时持短效 Ed25519 STS 令牌直连边缘数据面；
  - `kp-hub` 严守**“单集群零外部依赖起步、按需单 PostgreSQL 扩展、参考规格定价仅用于统计而原始物理流水零定价、大带宽数据流不经 Hub”**的工程边界。

---

## 1. 设计背景、单集群优先原则与多集群扩展选型

### 1.1 四大核心目标

1. **单集群开箱即用与极简运维（首要目标）**：一套单集群智算平台只需安装 `charts/kp-cluster`（开启 `api.enabled=true, agent.enabled=false`），即可立即获得完整的租户工作空间、开发机、分布式训练、在线推理、容器镜像、存储、计量与可观测性 REST API 与内嵌控制台，**零外部数据库、零反向隧道、零额外中控集群**。
2. **统一对外契约与屏蔽异构底层**：对外提供单一标准 RESTful JSON 领域模型，彻底隔离底层 Kubernetes CRD 演进、Kueue/Volcano 调度器与异构 GPU/RDMA 驱动细节；若团队仅有 2～3 个独立集群（如 dev / staging / prod）且无需跨集群聚合，只需使用 `kpctl config use-context` 切换独立单集群网关即可。
3. **按需平滑升级多集群联邦（扩展目标）**：当需要统一纳管跨区域大型 GPU 集群（InfiniBand / RoCE）、防火墙后方单机 K3s 边缘节点或客户自带算力集群（BYOC）时，可平滑升级至 `kp-hub --mode=fleet` 并按需挂载单套 PostgreSQL 承载跨集群聚合、终态历史归档、扁平租户/用户与规格定价持久化，无需修改上层 API 集成代码。
4. **控制面保护与强一致性**：默认单集群模式下通过网关缓存与边缘 STS 离线验签避免大带宽数据流与高频观测冲击 `kube-apiserver`；在多集群扩展持久化模式下，进一步通过单库事务咨询锁与水平触发版本号对账，彻底卸载子集群终态批处理 CRD 并根除“孤儿 GPU 算力（漏计费）”与“配额死账”。

### 1.2 核心架构选型依据

| 架构形态 | 定位与适用场景 | 外部基础设施依赖 | 核心工程取舍与优势 |
| :--- | :--- | :--- | :--- |
| **直接暴露原始 K8s API** | ❌ 不采纳 | 无 | 业务方需直接适配复杂 CRD 与多套 kubeconfig；高并发 `LIST` 易打挂 `etcd`；无法统一做边缘 STS 令牌签发、租户隔离封装与平台级 API 演进。 |
| **单集群无状态网关（`--mode=standalone`）** | ✅ **默认推荐基线**<br/>单套生产/研发智算集群，或靠 `kpctl` 多上下文切换的少量独立集群 | **零外部依赖**<br/>（仅依赖当前集群 K8s APIServer；多副本 HA 仅需共享 `api.sts.signingKeySecret`） | 极简部署与故障面收敛；直接调用集群内 `charts/kp-cluster` Operators，通过 per-caller K8s RBAC Impersonation 实施零信任鉴权；完整保留 `/v1` REST API、内嵌控制台与边缘 STS 直连。 |
| **多集群联邦网关 + 可选单 PG 调谐引擎（`--mode=fleet`）** | 🔌 **可选扩展形态**<br/>跨地域多集群统一调度、BYOC / K3s 反向隧道纳管、海量批处理终态长期归档、私有化大型多机房或 Layer 3 公有云统一多集群底座 | 独立 `kp-hub` + 可选**单套 PostgreSQL**<br/>（无 Redis / 无 Kafka / 无 Temporal） | 支持先以无库内存态接入多集群，再按需启用单套 PG 承载扁平租户、用户、规格定价、路由队列、工作负载与计量流水及水平触发（Level-Triggered）版本号对账引擎。 |

---

## 2. 默认架构：单集群无状态控制面（`--mode=standalone`）与边缘数据面直连

在默认的单集群部署中，控制流与大带宽数据流即已实现彻底解耦：

### 2.1 单集群三层解耦拓扑

```mermaid
graph TB
    subgraph "调用方 (Web 控制台 / kpctl CLI & MCP / 第三方平台)"
        Clients["Web 控制台 · kpctl / AI Agent · 第三方业务平台"]
    end

    subgraph "单集群内全栈部署：charts/kp-cluster (api.enabled=true, agent.enabled=false)"
        subgraph "控制面 API 网关：kp-hub --mode=standalone (多副本无状态)"
            APIGW["API & Auth 网关层<br/>• API Key / OIDC 认证 (Fail-Closed)<br/>• 按调用方身份 K8s RBAC Impersonation<br/>• 15min Ed25519 STS 签发 & JWKS<br/>• 合成 Local 集群视角 (零 DB / 零隧道)"]
        end

        subgraph "集群内自治执行面 (K8s APIServer + Operators)"
            Operators["Kueue (Cohort / LocalQueue) + Volcano<br/>DevBox / Train / Infer / Image / Storage / Catalog / Metering Operators<br/>Webhook & CEL 准入守卫"]
        end

        subgraph "直连数据面网关 (本地缓存 JWKS 离线验签，零网关带宽瓶颈)"
            EdgeDP["• Edge SSH Gateway (sshpiperd 开发机终端直连)<br/>• Gateway API / Envoy (在线推理高并发流量)<br/>• kp-o11y-gateway (VictoriaLogs / VictoriaMetrics)"]
        end
    end

    Clients -->|"1. 控制面 REST (/v1/*)"| APIGW
    APIGW -->|"2. In-Cluster Client + RBAC Impersonation"| Operators
    Clients -. "3. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeDP
    EdgeDP -. "定时缓存 JWKS 公钥" .-> APIGW
```

### 2.2 单集群无状态运行机制

1. **合成单集群视角（`hub/standalone.go`）**：当 `kp-hub` 以 `--mode=standalone` 运行时，直接读取集群内 `InClusterConfig`（或本地 kubeconfig），自动将当前集群注册为合成的本地只读目标集群（名称默认为 `local`，可通过 `--cluster-name` / `api.clusterName` 定制为如 `prod-h100`），**不依赖 `ManagedCluster` CRD，不监听 `:9443` 反向隧道端口，无需任何外部数据库**。多集群联邦专用接口（`POST /v1/clusters:join`、`/v1/workspaces/{ws}/routingQueues*`）确定性返回 `501 STANDALONE_MODE`。
2. **单集群原生多租户与权责委派（`Tenant` CRD + `Tenant Admin`）**：
   - 在单集群模式下，`/v1/tenants`、`/v1/tenants/{tenant}`、`POST /v1/tenants/{tenant}:suspend|:resume`、`GET /v1/tenants/{tenant}/meteringRecords` 及 `/api/v1/tenants` 直接读写集群内 `Tenant` CRD（`workspace.scclabs.dev/v1alpha1`）与本地 `UsageRecord`（零外部数据库）；
   - **三层权限隔离**：集群超管（Platform Admin）负责物理资源池、`InstanceType` 与 `Tenant` 生命周期及总配额；租户管理员（`Tenant Admin`，携带 `kp:tenant-admin:{tenant}` 组或在 `Tenant.spec.admins` 中声明）仅可只读查看自身 `Tenant` 与计量流水，并只能在 `Tenant.spec.allowedResourcePools` 与 `quota.maxWorkspaces` 约束内管理本租户下的 `Workspace`、成员与队列，**无法越权触达其他租户、集群节点或修改自身租户配额**；
   - `Workspace.spec.tenant` 为可选字段，省略时 100% 兼容原有单租户单集群用法。
3. **产品无关技术原语（Layer 1 底座能力）**：
   - **可配置品牌与 CLI 提示**：支持通过 `--brand-name` / `KP_HUB_BRAND_NAME` 与 `--cli-binary` / `KP_HUB_CLI_BINARY` 定制平台标识（通过 `GET /v1/version` 的 `brand` 字段对外暴露，并自动替换鉴权与错误提示中的 CLI 命令名），避免单集群底座硬编码特定产品品牌；
   - **不透明业务标签透传（`externalLabels`）**：工作负载创建/更新时可传入任意 `externalLabels`（由网关映射至 `external.kubeport.scclabs.dev/` 与 `kubeport.scclabs.dev/external-labels` 注解并在列表/详情与计量记录中原样回传），解耦上层业务订单与子客户标识；
   - **欠费保盘冻结与标准化故障码**：`POST /v1/tenants/{tenant}:suspend`（级联冻结租户下全部空间）与 `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`，可附带 `{"reason":"..."}` 写入 `kubeport.scclabs.dev/suspend-reason`）/ `:unsuspend`（别名 `:unfreeze`）在 `pkg/tenancy` 强制收紧 `hard["pods"]=0` 同时保留存储配额；列表与详情响应自动投影归一化 `diagnosisCode`（`kubeport.scclabs.dev/diagnosis-code`）；
   - **纯物理计量 Outbox 导出**：`GET /v1/metering/records`、`GET /v1/tenants/{tenant}/meteringRecords` 与 `GET /v1/workspaces/{ws}/meteringRecords` 在单集群模式下直接从集群本地 `UsageRecord` CR 聚合返回标准游标分页 `MeteringPage`（不含 `amount`/`currency`）。
4. **零信任身份透传（Per-Caller K8s RBAC Impersonation）**：所有 `/v1/*` 与 `/api/v1/*` 写/读请求先由网关完成 API Key 或 OIDC 验签（未配置认证且未显式开启开发模式时拒绝启动），随后携带调用方身份通过 Kubernetes Impersonation 请求本集群 `kube-apiserver`，与集群内 `pkg/tenancy` 渲染的租户级与命名空间级最小权限 RBAC 形成双重纵深约束。
5. **边缘数据面 Ed25519 STS 直连（零 Hub 带宽瓶颈）**：客户端访问开发机 SSH、推理高并发接口、文件传输或日志/指标流前，向 `kp-hub` 调用 `POST /v1/sts/token`（别名 `POST /v1/iam:mintScopedToken`）获取 **15 分钟短效 Ed25519 STS JWT**；集群内 Edge SSH Gateway、Gateway API / Envoy 与 `kp-o11y-gateway` 定期缓存 `GET /.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`）在边缘离线验签。当 `kp-hub` 水平扩容至多副本（`api.replicas >= 2`）时，仅需通过 `api.sts.signingKeySecret` 共享同一 Ed25519 私钥 Secret 即可实现无状态高可用。
6. **轻量多环境切换**：若研发团队仅维护少量相互独立的单集群（如 `dev`、`staging`、`prod`），无需急于部署中心联邦，直接在本地执行 `kpctl config set-context` / `kpctl config use-context` 即可在多个单集群网关之间无缝切换。

### 2.3 架构极简边界（三不原则）

1. **默认零外部存储；扩展亦绝不引入 Redis / Kafka / Temporal**：单集群模式无任何外部数据库依赖；即便扩展至多集群持久化联邦模式，也仅依赖**单套 PostgreSQL**，直接利用 PG `LISTEN/NOTIFY`、部分索引与 `FOR UPDATE SKIP LOCKED` 完成任务分发，旁路异步通知（如 Webhook）可内嵌基于同一套 PG 的纯 Go 事务队列库（如 `riverqueue/river`）。
2. **日志与监控流绝不进入控制面数据库或 `etcd`**：容器标准输出日志归集至集群日志组件（[VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) / Loki），算力监控指标归集至时序库（[VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) / Prometheus），控制面仅保留结构化状态摘要与标准故障诊断码（`diagnosis_code`）。
3. **大带宽数据面流量绝不经过 Hub**：SSH 交互流、推理请求流、权重文件上传下载及实时日志流一律通过短效 Ed25519 STS 令牌直连边缘网关（仅在多集群扩展纳管防火墙后方无公网边缘入口的私有 `TUNNEL` 集群时，保留 mTLS 反向隧道兜底通路）。

---

## 3. 多集群扩展：联邦拓扑、扁平多租户与全局 `Workspace` / 集群锚定 `Queue` 模型

> **扩展激活条件**：以下 §3～§6 在需要**跨机房/跨区域多集群统一控制面**、**BYOC / 单机 K3s 反向隧道纳管**或**海量终态批处理历史永久归档**时按需启用（部署 `charts/kp-hub` `--mode=fleet` + 各算力集群启用 `agent.enabled=true`）。其中，中心 PostgreSQL 亦可按需渐进接入（初期轻量化部署可不配 `--database-url` 以内存态启动，生产环境接入单套 PostgreSQL 持久化租户、用户、规格定价与工作负载归档）。

### 3.1 多集群联邦三层拓扑与 SSOT 切分铁律

启用 `fleet` + 单 PostgreSQL 持久化后，系统扩展为**中心聚合控制面（Hub Control Plane）**、**自治执行面（Spoke Execution Plane）**与**直连数据面（Direct Data Plane）**三层：

```mermaid
graph TB
    subgraph "调用方 (私有化 Web 控制台 / kpctl CLI & MCP / Layer 3 公有云产品后端)"
        Clients["Web 控制台 · kpctl / AI Agent · Layer 3 公有云产品后端"]
    end

    subgraph "中心聚合控制面：kp-hub --mode=fleet (多副本无状态)"
        direction LR
        APIGW["API & IAM 网关层<br/>• API Key / Password / OIDC 认证<br/>• 15min Ed25519 STS 签发 & JWKS<br/>• 三级权限校验 & 规格定价统计"]
        SyncEngine["多集群声明式调谐引擎 (Sync Engine)<br/>• Dispatcher (SKIP LOCKED + SSA 下发)<br/>• Informer Watcher (CAS 回写 + 故障归一)<br/>• 终态 5m 延迟 GC & 整点计量结算"]
    end

    PG[("PostgreSQL (扩展持久化唯一事实源)<br/>• tenants / users / spec_prices<br/>• workspaces / queues / workloads<br/>• metering_records / idempotency_keys")]

    subgraph "自治算力集群 (Spoke: 标准 K8s / 单机 K3s / BYOC)"
        direction TB
        SpokeCtrl["[控制层] charts/kp-cluster (agent.enabled=true)<br/>Kueue (Cohort 借用 / 成组准入) + Volcano<br/>DevBox / Train / Infer / Image / Storage / Catalog Operators"]
        EdgeDP["[直连数据面网关 (本地缓存 JWKS 离线验签，零中心库依赖)]<br/>• Edge SSH Gateway (sshpiperd 开发机终端直连)<br/>• Gateway API / Envoy (在线推理高并发流量)<br/>• kp-o11y-gateway (VictoriaLogs / VictoriaMetrics)"]
    end

    Clients -->|"1. 控制面 REST (/v1/*)"| APIGW
    Clients -. "3. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeDP
    APIGW -->|"ACID 事务 + NOTIFY"| PG
    PG -->|"待同步扫描 (desired_gen != synced_gen)"| SyncEngine
    SyncEngine -->|"2. Direct / mTLS Tunnel: SSA Apply & Watch CRD"| SpokeCtrl
    SyncEngine -. "CAS 状态回写 / 终态归档 & 计量切片" .-> PG
```

为防止中心数据库与子集群 K8s 状态脑裂，严格规定每类数据的唯一权威源与单向同步方向：

| 数据维度 | 唯一事实来源（SSOT） | 同步方向与闭环规则 |
| :--- | :--- | :--- |
| **集群、租户、用户、规格定价、Workspace、队列** | **PostgreSQL（或单集群本地 CRD + 内存/PG）** | 租户/用户/规格定价由 Hub 统一治理；必要的 `Namespace`、镜像拉取 Secret 与 Kueue 队列由 Hub 单向推送至关联子集群。 |
| **工作负载期望配置与控制意图** | **PostgreSQL (`spec` + `desired_gen`)** | **PG → Spoke K8s**。API 层在 PG 事务内修改期望态，由 Dispatcher 幂等下发。 |
| **工作负载运行期实时状态** | **Spoke K8s (`CRD Status`)** | **Spoke K8s → PG**。任务处于非终态时，以子集群自治 Operator 的调谐结果为准，单向回写至 PG。 |
| **终态历史归档与秒级计量流水** | **PostgreSQL** | 任务进入终态（`SUCCEEDED`/`FAILED`/`CANCELED`）后在 PG 事务内冻结归档并生成物理流水，随后**主动清理子集群 CRD** 释放 `etcd`。 |

### 3.2 扁平多租户、三层用户治理与全局 `Workspace` / 集群级 `Queue` 锚定模型

- **扁平化租户（`Tenant`）模型**：单集群与多集群采用**完全一致的扁平组织模型**（无多层嵌套与渠道分销包袱），每个 `Tenant` 定义 `admins`（租户管理员列表）、`allowedResourcePools` / `allowedStoragePools`、`quota`、`status`（`ACTIVE` / `SUSPENDED`）与 `externalLabels`：
  - **私有化部署**：每个部门、事业部或客户组织对应 1 个 `Tenant`，下挂多个项目 `Workspace` 与多个用户账号（`tenant_admin` / `user`）；
  - **Layer 3 公有云对接**：公有云后端按需将客户账号映射为 `Tenant` 或 `Workspace`，并通过 `externalLabels` 透传业务订单/账号元数据。
- **三层分级用户管理（`/v1/users`）**：
  - **超级管理员（`platform_admin`）**：管理全部租户、工作空间、所有角色用户（含创建/启停/重置密码）、规格定价（`/v1/pricing`）与集群基础设施；
  - **租户管理员（`tenant_admin`）**：管理所属租户内的用户（`tenant_admin` / `user`）与工作空间，不可创建/修改 `platform_admin` 或访问其他租户资源；
  - **普通用户（`user`）**：仅访问授权工作空间内的开发机、训练、推理、沙箱、存储与用量统计。

```text
Tenant (扁平组织边界：admins、资源池白名单、配额与级联冻结)
  ├── Users (/v1/users: tenant_admin / user，支持 bcrypt 密码即时登录)
  └── Workspace (跨集群全局逻辑项目空间：成员 RBAC、存储、镜像资产)
        ├── Queue 1 [绑定 bj01 集群 - RTX5090 池] ──► DevBox / 轻量调试任务
        └── Queue 2 [绑定 ulcb02 集群 - H100 IB 池] ──► 大规模分布式 TrainingJob
```

1. **体验与确定性路由兼得**：算法团队或上层业务只需维护逻辑 `Workspace`（在关联子集群自动物化确定性命名空间）。管理员将不同物理集群的算力配额以 **`Queue`（队列）** 形式授权到该空间下；提交工作负载时只需指定 `queue`，系统即确定性推导出目标物理集群 `cluster_id`。
2. **存储亲和前置校验（Fail-Fast）**：
   - `GLOBAL_S3` 类型对象存储卷（对应子集群 `ObjectMount`）允许被同一 `Workspace` 下任意集群队列的任务挂载；
   - `CLUSTER_LOCAL` 类型高性能并行文件卷或块盘（对应子集群 `SharedVolume`、`CloudDisk`、`PublicData`）强绑定具体 `cluster_id`。若所选 `Queue` 所在集群与挂载卷集群不一致，Hub API 直接同步返回 `400 INVALID_ARGUMENT`。
3. **规格定价统计与公有云纯物理流水双轨分离**：
   - Hub 内置 `/v1/pricing` 管理各 `InstanceType`（支持可选 `ResourcePool` 覆盖与 `*` 默认兜底）的参考单价，专供 `/v1/metering` 生成按规格统计与估算费用（`byInstanceType`）；
   - 面向 Layer 3 公有云的原始物理计量接口（`/v1/metering/records`、`/v1/workspaces/{ws}/meteringRecords`、`/v1/tenants/{tenant}/meteringRecords`）严格不输出价格与金额字段，仅输出客观物理消耗事实与 `externalLabels`；当上层判定欠费或违规时，可调用 `POST /v1/tenants/{tenant}:suspend` 触发底层基础设施保盘冻结。

---

## 4. Hub 持久化存储模型（`hub/store/schema.sql`）

当配置 `--database-url` 时，Hub 使用单套 PostgreSQL（未配置时自动退回同语义内存存储 `store.NewMemory()`）。核心表结构与代码 `hub/store/schema.sql` 一一对应：

```sql
-- 1. 扁平租户表
CREATE TABLE IF NOT EXISTS tenants (
    id                     TEXT PRIMARY KEY,
    slug                   TEXT UNIQUE NOT NULL,
    display_name           TEXT NOT NULL DEFAULT '',
    admins                 JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_resource_pools JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_storage_pools  JSONB NOT NULL DEFAULT '[]'::jsonb,
    quota                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    status                 TEXT NOT NULL DEFAULT 'ACTIVE',     -- ACTIVE | SUSPENDED
    suspend_reason         TEXT NOT NULL DEFAULT '',
    external_labels        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 2. 平台与租户用户表 (bcrypt 密码摘要，不向 JSON 响应泄露)
CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    username      TEXT UNIQUE NOT NULL,
    display_name  TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL DEFAULT 'user',                -- platform_admin | tenant_admin | user
    tenant_id     TEXT NOT NULL DEFAULT '',
    workspaces    JSONB NOT NULL DEFAULT '[]'::jsonb,
    clusters      JSONB NOT NULL DEFAULT '[]'::jsonb,
    groups        JSONB NOT NULL DEFAULT '[]'::jsonb,
    password_hash TEXT NOT NULL DEFAULT '',
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 3. 规格参考定价表 (仅用于 Hub 使用情况统计与成本估算)
CREATE TABLE IF NOT EXISTS spec_prices (
    id            TEXT PRIMARY KEY,                            -- [{resource_pool}:]{instance_type}:{metric}
    instance_type TEXT NOT NULL,                               -- 实例规格名或 '*' 默认通配
    resource_pool TEXT NOT NULL DEFAULT '',
    metric        TEXT NOT NULL,                               -- gpu-hour / cpu-hour / memory-gb-hour / storage-gb-hour / token-1k
    unit_price    NUMERIC(20, 6) NOT NULL,
    currency      TEXT NOT NULL DEFAULT 'CNY',
    description   TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 4. 工作空间与跨集群锚定路由队列表 (workspaces / queues)
-- 5. 统一工作负载期望与终态归档表 (workloads，含 idx_workloads_pending_sync 部分索引)
-- 6. 原始物理计量流水表 (metering_records，严格不含 unit_price/amount/currency) 与 24h 幂等键表 (idempotency_keys)
```

---

## 5. 多集群扩展：自研声明式调谐引擎（Level-Triggered Sync Engine）与一致性设计

在启用多集群持久化扩展（`--mode=fleet` + PostgreSQL）时，中心控制面与各子集群的闭环不依赖任何分布式事务（2PC），依靠以下四个正交机制实现 **100% 最终一致性、零配额死账与零僵尸算力**：

### 5.1 写入链路：单库事务配额锁 + 意图落盘即返回

当客户端调用 `POST /v1/workspaces/{ws}/trainingJobs` 等写接口提交任务时：
1. 开启 PostgreSQL 本地事务，校验租户状态 `tenants.status == 'ACTIVE'`，并校验挂载的所有 `CLUSTER_LOCAL` 存储卷与目标 `Queue` 属于同一 `cluster_id`（不一致直接同步返回 `400 INVALID_ARGUMENT`）。
2. **零死账配额校验**：执行 `SELECT pg_advisory_xact_lock(hashtext(queue_id))` 获取队列级事务咨询锁，随后实时聚合当前活跃算力：
   ```sql
   SELECT COALESCE(SUM(accelerator_count), 0)
   FROM workloads
   WHERE queue_id = $1 AND is_active = TRUE;
   ```
   校验 `当前活跃卡数 + 本次申请卡数 <= burst_gpus`。由于不维护单独的加减法计数器列，任何任务崩溃、关机或取消只需将 `is_active` 置为 `FALSE`，配额即刻自动释放，绝无死账泄漏。
3. 插入 `workloads` 记录（`desired_gen = 1, synced_gen = 0, phase = 'QUEUED'`），并在同一事务内执行 `NOTIFY workload_sync` 唤醒调谐协程，提交事务后立即返回 `201 Created`。

### 5.2 下行同步（Dispatcher）：无锁并发抢占 + Server-Side Apply

`kp-hub` 多副本内部运行下行 Worker 池，监听 `NOTIFY workload_sync` 信号并辅以 2 秒定时兜底扫描：
1. **多副本并发安全抢占**：
   ```sql
   SELECT * FROM workloads
   WHERE desired_gen != synced_gen AND next_sync_at <= NOW()
   ORDER BY next_sync_at ASC LIMIT 50
   FOR UPDATE SKIP LOCKED;
   ```
2. **幂等创建与更新（`desired_state = 'PRESENT' | 'STOPPED'`）**：
   - 将数据库行转译为目标子集群对应的 KubePort CRD 对象（`devbox.scclabs.dev/DevBox`、`train.scclabs.dev/TrainJob`、`infer.scclabs.dev/InferService`、`image.scclabs.dev/ImageBuild` 等），强制将 `metadata.name` 设为 `workloads.uid`、`metadata.namespace` 设为 `workspaces.k8s_namespace`，并注入 `kubeport.scclabs.dev/desired-gen: "{desired_gen}"` 与 `kueue.x-k8s.io/queue-name` 标签；
   - 通过子集群 `client-go` 执行 **Server-Side Apply (`Patch` with `ApplyPatchType`)**。即便 Hub 在收到 K8s 成功响应后、更新数据库前断电崩溃，重启后再次对同一 `uid` 执行 SSA 仍是天然幂等覆盖，**绝不会在集群中产生重复的孤儿 Pod**；
   - 成功后更新 `synced_gen = desired_gen, sync_attempts = 0`。
3. **两阶段确认销毁（`desired_state = 'DELETED' | 'GC_CLEANUP'`）**：
   - 调用子集群 K8s `Delete` 接口。仅当返回成功或 `404 NotFound` 时，才推进 `synced_gen = desired_gen`（若是用户主动取消，同时结算尾部账单并将 `is_active` 置为 `FALSE`）；
   - 若子集群网络抖动失败，累加 `sync_attempts` 并按指数退避更新 `next_sync_at = NOW() + LEAST(POWER(2, sync_attempts), 300) * INTERVAL '1 second'`，确保任何待销毁负载最终必被彻底清除。

### 5.3 上行同步（Watcher）：单调状态机 CAS + 终态激进卸载 `etcd`

`kp-hub` 对每个在线子集群维护轻量级 `SharedInformer`（通过 `TransformFunc` 剥离 `managedFields` 降低内存开销；库存类 `InstanceType` / `ResourcePool` 同样由内存 Informer 聚合提供全网离散可启动槽位数）：
1. **事件节流与根因折叠**：对非关键状态抖动做 2 秒内存合并（Debounce），对 `Phase` 跃迁立即处理；内置诊断转换器将底层 Pod/Node 异常归一为业务标准诊断码（如 `OOM_KILLED`、`IMAGE_AUTH_FAILED`、`IMAGE_PULL_BACKOFF`、`NCCL_TIMEOUT`、`RDMA_DEVICE_ERROR`、`QUOTA_PREEMPTED`、`NODE_GPU_HARDWARE_FAULT`）。
2. **防乱序单调状态机回写**：更新数据库时附带严格状态机前置条件，拒绝任何已归档终态记录被延迟到达的旧事件回退：
   ```sql
   UPDATE workloads
   SET phase = $2, diagnosis_code = $3, status = $4, started_at = COALESCE(started_at, $5)
   WHERE uid = $1 AND phase NOT IN ('SUCCEEDED', 'FAILED', 'CANCELED');
   ```
3. **终态结算与 `etcd` 卸载闭环**：当监听到子集群 CRD 进入 `Succeeded` 或 `Failed` 时，在**同一个 PG 事务**内原子完成：
   - 将 `phase` 更新为终态，`is_active = FALSE`，记录 `finished_at`；
   - 依据 `GREATEST(started_at, last_metered_at)` 至 `finished_at` 的精确秒数插入最后一条 `metering_records`；
   - 将 `desired_state` 置为 `'GC_CLEANUP'`，`desired_gen = desired_gen + 1`，`next_sync_at = NOW() + INTERVAL '5 minutes'`（预留 **5 分钟**供子集群 `vlagent` / VictoriaLogs 采集器排空容器尾部日志，随后由 Dispatcher 自动删除子集群 CRD 释放 `etcd`）。

### 5.4 整点增量计量与反熵巡检（Anti-Entropy）

- **运行中整点切片**：后台定时协程每小时扫描 `phase = 'RUNNING'` 的活跃负载，生成上一小时窗口的 `metering_records`（主键 `{workload_uid}_{window_start_unix}` 保证多副本幂等防重）并推进 `last_metered_at`，支撑第三方平台准实时扣费与欠费停机风控。
- **5 分钟反熵巡检**：每 5 分钟对比数据库中 `is_active = TRUE` 的记录与内存 Informer 缓存（并可与子集群 `UsageRecord` 物理 Outbox 交叉核验），自动修复极端网络闪断可能遗漏的状态变更。

---

## 6. 多集群扩展：双模连接拓扑（`DIRECT` 与 `TUNNEL`）与边缘数据面协同

在单集群模式下，`kp-hub --mode=standalone` 直接复用本地 `InClusterConfig` 零隧道通信。当扩展至多集群联邦模式（`--mode=fleet`）时，支持两种底层集群接入方式并与边缘 STS 数据面协同：

1. **`DIRECT` 专线直连模式**：适用于中心控制面与算力集群（标准 K8s 或高性能 GPU 集群）内网路由可达场景，使用 AES-GCM 加密存储于 `clusters.kubeconfig_cipher` 的最小权限凭证建立同步与 Watch 连接（严禁回退使用 `kp-hub` 自身 Pod ServiceAccount）。
2. **`TUNNEL` mTLS 反向隧道模式（零入站端口，支持单机 K3s 与 BYOC）**：
   - 调用 `POST /v1/clusters` 或 `kpctl cluster join` 可注册标准 K8s 集群或一键生成单机 K3s 边缘节点 / BYOC 反向隧道接入脚本；
   - 算力集群内 `kp-cluster-agent` 凭一次性 Bootstrap Token 在本地生成私钥，仅发送 CSR 换取绑定集群名 SAN 的客户端证书，在 `:9443` 端口经 ALPN 建立 HTTP/2（`h2`）或 `yamux` 多路复用长连接；
   - 控制面 SSA 下发与 Informer Watch 均透明复用于该安全隧道，算力机房防火墙无需开放任何入站端口。
3. **边缘数据面 Ed25519 STS 直连（单集群与多集群一致，零中心库依赖）**：
   - 客户端在访问开发机终端、推理网关或日志/指标流前，先向 `kp-hub` 调用 `POST /v1/iam:mintScopedToken` 换取 **15 分钟短效 Ed25519 STS JWT**（绑定单个 `workspace`、资源 `uid` 与动作权限）；
   - 集群内 Edge SSH Gateway（`sshpiperd`）、Gateway API / Envoy 推理网关与 `kp-o11y-gateway` 通过定期缓存 `GET /v1/.well-known/jwks.json` 在边缘完成**零数据库依赖离线验签**，实现大带宽数据流直通边缘。

> **编译隔离与内部执行面定位**：`hub/` 通过编译期 `depguard` 严禁 `import modules/*`，仅引用共享类型 `apis/` 与无状态工具 `pkg/`；底层 `charts/kp-cluster` 与 `*.scclabs.dev` Operator / CRD 作为 `kp-hub`（无论 `standalone` 还是 `fleet` 模式）托管的**内部算力执行引擎**，不对外提供直连对接（单集群算力底座环境准备与安装详见 [单集群基础设施环境准备与算力底座部署指南](../deployment/operator-integration.md)）。

---

## 7. `kpctl` 客户端、内嵌控制台与演进里程碑

### 7.1 客户端与控制台（单集群开箱即用，多集群无缝兼容）

1. **机器友好的确定性 CLI（`kpctl`）**：在管道或 `KP_AGENT=1` 下自动关闭交互与 ANSI 色彩，统一返回 `{"code","message","hint","retryable"}` 自愈错误（可重试错误退出码 `75`），支持 `kpctl schema {kind}`、`--help-json`、`--wait` 与 `--request-id` 幂等重试；支持 `kpctl config set-context` / `use-context` 在多个独立单集群之间轻量切换，也支持在启用多集群扩展时通过 `--cluster` 或队列指定目标集群。
2. **内置标准 MCP Server（`kpctl mcp serve`）**：一键向 Claude Code、Cursor、Codex 暴露容量探测、开发机/训练/推理编排、日志检索与高信噪比指标/故障诊断快照工具。
3. **内嵌式 Web 控制台（`web/`）**：编译期内嵌至 `kp-hub` 单一二进制（`--enable-console=true`），单集群模式下零额外组件即可展示集群资源拓扑、工作负载实时日志与 GPU/LLM 监控面板；扩展至 `fleet` 模式后自动聚合展示跨可用区视图。

### 7.2 Layer 1 & Layer 2 控制台架构（与火山引擎机器学习平台 MLP 对齐）

内嵌 Web 控制台（`web/`）面向**单集群（Layer 1，`--mode=standalone`）**与**多集群联邦（Layer 2，`--mode=fleet`）**提供统一信息架构，整体工作流与火山引擎机器学习平台（MLP）控制台对齐，同时严格遵循 KubePort 控制面与边缘数据面职责边界（不伪造未实现能力）。

#### 1. 火山引擎 MLP ↔ KubePort Layer 1 / Layer 2 导航与概念对齐

| 火山引擎 MLP 控制台域 | KubePort 控制台导航域 | 侧边栏入口与页内子标签（Arco Underline Sub-Tabs） | Layer 1（单集群 CRD 实现） | Layer 2（多集群联邦扩展） |
| :--- | :--- | :--- | :--- | :--- |
| **概览** | **概览** | 顶部浅蓝横幅、欢迎栏 + 实时集群控制、非对称三列渐变「快速开始」卡片（含耗时标签与实时计数）、KPI 卡片与资源池可启动槽位 | 单集群资源组 GPU 容量（`status.totalGPU` / `allocatedGPU` / `freeGPU`）、`/v1/inventory` 离散可启动槽位、活跃负载快照 | 跨集群聚合概览、全网可启动库存、Tunnel/Direct 节点健康与联邦租户入口 |
| **训练 & 推理**（开发机、自定义任务、推理服务） | **训练 & 推理** | `开发机`、`自定义任务`、`任务组`、`推理服务` | `DevBox`、`TrainJob`、`TrainJobGroup`、`InferService` 全生命周期、Pod `:logs`、`:commitImage`/`:resize`、`:scale`/`:rollout` | 同语义接口，跨集群提交并由 Sync Engine 调谐（终态保留历史记录） |
| **实验 `Beta`** | **实验 `Beta`** | `强化学习`、`AI 沙箱`（子标签：`沙箱申请` / `沙箱池` / `沙箱实例`）、`评测任务` | `RLJob`、`SandboxClaim`（`:exec`/`:release`）、`SandboxPool`（热池水位）、`Sandbox`、`BenchmarkSuite` | 同语义接口按集群管理 |
| **资产**（镜像、模型、数据集、存储） | **资产** | `镜像中心`（`集群镜像` / `镜像仓库` / `镜像构建` / `仓库凭证`）、`模型与数据集`（`模型` / `模型版本` / `数据集` / `数据集版本`）、`公开数据`、`存储挂载`（`共享存储` / `云盘` / `对象挂载`） | `ClusterImage`/`ImageRepository`/`ImageBuild`/`ImageRegistry`、`Model`/`Dataset`/`PublicData`、`SharedVolume`（类 vePFS）/`CloudDisk`/`ObjectMount`（类 TOS） | 支持 `ImageBuild` 跨集群仓库 `replicateTo` 复制与多集群镜像同步 |
| **资源**（资源组、队列、工作空间、租户、用户） | **资源** | `队列管理`、`资源组`（`资源组` / `实例规格`）、`工作空间`、`租户管理`、`用户管理`（仅超级管理员/租户管理员可见） | Kueue `Queue`、`ResourcePool`、`InstanceType`、`Workspace`、扁平 `Tenant` CRD、`/api/v1/users` 用户管理 | 统一扁平 `/v1/tenants` 联邦租户、`/api/v1/users` 用户管理、`/v1/workspaces/{ws}/routingQueues` 跨集群路由队列 |
| **管理**（用量与规格定价、网关、全局配置） | **管理** | `用量与定价`（`使用情况统计` / `规格定价管理`）、`接入网关`（`SSH 密钥` / `SSH 路由` / `SSH 网关` / `用量流水`）、`全局配置` | 按规格用量统计与估算费用（`byInstanceType`）、`/api/v1/pricing` 规格定价管理、`SSHKey`/`SSHRoute`/`SSHGateway`/`UsageRecord`、账号/SSO/API Key | 跨集群 `Metering` 聚合成本统计与 `/v1/tenants/{tenant}/meteringRecords` 原始物理流水导出 |

#### 2. 三层权限角色与作用域切换（RBAC）

- **超级管理员（`platform_admin`）**：可切换全局/指定租户与工作空间；管理全部租户、工作空间、全平台用户（`/v1/users`）、规格定价（`/v1/pricing`）、集群级基础设施（`ResourcePool`、`InstanceType`、`ImageRegistry`、`SSHGateway`）及跨集群联邦管理。
- **租户管理员（`tenant_admin`）**：只读查看所属租户配置，可管理所管租户内的用户（`/v1/users`，不可操作超级管理员或跨租户用户）与 `Workspace`（配额/成员/资源池/路由队列），支持在授权租户与工作空间之间切换。
- **普通用户（`user`）**：聚焦常规资源与负载管理（开发机、训练、推理服务、强化学习、AI 沙箱、资产与存储、SSH 密钥与资源用量），可在授权工作空间间切换，隐藏全局基础设施写入口与不可见的页内子标签以避免无谓 403/400。

#### 3. 当前实现限制与分层能力边界（控制台显式透明呈现）

为避免过度承诺或伪造假数据，控制台在对应视图与「设置 → 平台架构与能力边界」中明确遵循以下限制：

1. **参考规格定价仅用于使用统计，不内置商业钱包/发票**：Hub 通过 `/v1/pricing` 提供按实例规格的参考单价配置，专供 `/v1/metering`（`byInstanceType`）展示内部用量与估算成本；面向 Layer 3 公有云对接的原始物理计量接口（`/v1/metering/records` 等）严格零定价，钱包余额、充值、优惠券、账单发票与扣款归属 Layer 3 公有云产品。
2. **不经 Hub 代理 Prometheus/Grafana 曲线与单卡温度**：Hub 控制面仅聚合 `ResourcePool` 容量、Pod 计数与 `/v1/inventory` 离散可启动槽位；高吞吐指标图表与日志大流由边缘 `kp-o11y-gateway` 凭 15 分钟 Ed25519 STS JWT 直连，控制台仅代理容器实时 `:logs` 文本查看。
3. **无内置 WebIDE / RDP 反向代理与深度诊断套件**：`DevBox` 提供 SSH 端点（`status.sshEndpoint`）与镜像固化（`:commitImage`），`SandboxClaim` 提供命令执行（`:exec`）；MLP 中的 WebIDE 代理、Hang 检测、Py-spy 采样、故障节点提报与在线压测引擎暂不在 `kp-hub` 实现范围，控制台以标准化 `diagnosisCode`、容器日志与生命周期动作覆盖核心运维闭环。
4. **Layer 1 与 Layer 2 接口分界**：单集群 `standalone` 模式下，多集群专用接口 `/v1/clusters:join` 与 `/v1/workspaces/{ws}/routingQueues` 返回 `501 STANDALONE_MODE`；租户（`/v1/tenants`）、用户（`/v1/users`）与规格定价（`/v1/pricing`）在单集群与多集群模式下统一可用。

#### 4. 视觉设计系统与控制台框架（与登录后火山引擎 MLP / Arco Design 1:1 对齐）

- **全局顶部栏（`48px`、`#ffffff` 底色 + `#eaedf1` 边线）**：承载应用菜单图标、品牌标识、浅蓝胶囊态 `总览` 入口（`rgba(22, 100, 255, 0.08)` + `#1664ff`）、带 `◇` 菱形/定位图标的租户 / 工作空间 / 集群作用域切换、全圆角胶囊（`999px`）`⌘K` 全局搜索入口，以及 Layer 1/2 实时卡数胶囊、Web Terminal、`全局配置`、明暗主题切换、蓝字中英文切换与紫蓝渐变圆形用户头像。
- **可折叠左侧产品导航（`200px` 展开 ↔ `52px` 图标轨，`#f6f8fa` 底色）**：顶部 `58px` 呈现圆形蓝底 AI 芯片标识与 `机器学习平台` 标题，下方按火山引擎 MLP 分组为 5 个无折叠箭头的纯文本灰字组标题（`训练 & 推理`、`实验管理 Beta`、`资产`、`资源`、`管理`），菜单项高 `36px`（`4px` 圆角、浅蓝选中态 `rgba(22, 100, 255, 0.08)` + `#1664ff`），底部固定 `40px` 侧栏收起栏（无底部 IDE 状态栏）；全量 31 个 CRD 通过页内 Arco 卡片式子标签（`.ve-card-tabs`，激活态顶部 `2px solid #1664ff` 蓝条 + 白底）与 `⌘K` 直达。
- **概览页、标准列表页与全局配置对齐**：Layer 1 与 Layer 2 `概览页` 统一呈现顶部通栏浅蓝配置引导条、`24px` 欢迎头、`快速入门 | 深度使用` 双标签切换与三列悬停手风琴渐变引导卡（`2.04fr 1fr 1fr`、`256.09deg` 蓝/紫/青渐变），下方承接 KPI 卡片与 `#f6f8fa` 双栏资源组/活跃负载/动态时间线面板；所有内页列表统一遵循「`18px` 页标题 → Arco 卡片式子标签 → 左主按钮 `+ 创建...` + 竖线分隔内联筛选 + 右侧 `[名称 ▾ | 搜索]` 复合搜索框 + `32×32` 灰底刷新钮 → 常驻 `#f6f8fa` 表头（双行 `#1664ff` 名称/ID、圆形语义状态图标、右侧吸顶 `#1664ff` 操作文字链、`EMPTY` 折角文档插画 + `💡 您可尝试以下操作` 引导框）→ 右对齐分页器」；`全局配置` 采用独立服务配置卡片栈 + 右侧吸顶目录锚点轨（`.ve-anchor-rail`）。

### 7.3 渐进式工程演进里程碑（单集群闭环优先，多集群按需扩展）

依托现有模块化 Go Monorepo（`hub/` + OpenAPI 3.1 REST 契约 + `modules/*` 集群内 Operator），按“单集群闭环 → 镜像与推理全栈 → 多集群与商业化扩展”三阶段演进：

| 阶段里程碑 | 核心交付范围 |
| :--- | :--- |
| **阶段一（M1：单集群控制面与核心开发/训练闭环）** | • 单集群随 `charts/kp-cluster`（`api.enabled=true, agent.enabled=false`）开箱落地无状态 `kp-hub --mode=standalone`、Fail-Closed 认证、RBAC Impersonation、15 分钟 Ed25519 STS（`/.well-known/jwks.json`）及内嵌 Web 控制台 / `kpctl` / MCP。<br>• 打通 `Workspace` / Kueue 队列、存储卷、`DevBox`（边缘 SSH Gateway）与 `TrainingJob` 全生命周期及集群本地 `modules/metering` 计量与可观测性闭环。 |
| **阶段二（M2：容器镜像闭环与在线推理服务）** | • 对接 `modules/image` 镜像构建算子，支持 `DevBox` 在线环境一键固化提交镜像（`:commitImage`）与跨节点预热（`:prewarm`）。<br>• 接入 `InferenceService` 与集群边缘推理网关，支持多副本弹性扩缩容、Scale-to-Zero、金丝雀灰度与自定义域名映射。 |
| **阶段三（M3：可选多集群联邦扩展与 Layer 3 公有云对接）** | • 启用独立 `kp-hub --mode=fleet`、单套 PostgreSQL 持久化（`tenants`/`users`/`spec_prices`/`workspaces`/`queues`/`workloads`/`metering_records`/`idempotency_keys`）与水平触发 Sync Engine（含终态 5 分钟延迟 CRD 自动卸载），提供跨集群聚合、扁平租户与用户管理及规格定价成本统计。<br>• 提供中心 `metering_records` 零定价物理流水导出接口（`GET /v1/tenants/{tenant}/meteringRecords`）及租户一键冻结/恢复风控（`:suspend`/`:resume`）供 Layer 3 公有云产品对接，并支持单机 K3s 算力节点与 BYOC 集群通过 `kp-cluster-agent` 反向隧道即插即用接入。 |

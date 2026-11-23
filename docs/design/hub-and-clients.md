# API 网关控制面、客户端与多集群联邦扩展设计（`hub/` & `cli/` & `web/`）

> **默认架构基线（单集群优先 / `--mode=standalone`）**：随算力集群同部署的无状态 `kp-hub` API 网关 + 集群内全套自治 Operators（`charts/kp-cluster`）+ 按调用方身份 Kubernetes RBAC Impersonation + 数据面 15 分钟 Ed25519 STS 直连——**零外部数据库、零 `ManagedCluster` CRD、零反向隧道**。
>
> **可选多集群扩展（联邦模式 / `--mode=fleet`）**：当业务演进至跨机房 / 跨可用区异构算力调度、BYOC / 边缘单机 K3s 纳管或 B2B2B 渠道分销时，无缝切换为独立中心 `kp-hub` + `kp-cluster-agent` mTLS `:9443` 反向隧道 + 可选单 PostgreSQL 持久化底座（6 组核心表 + 自研水平触发声明式调谐引擎），对外 REST API、STS 令牌与 `kpctl` / MCP 体验 **100% 保持不变**。

- **核心组件**：
  - `cmd/kp-hub`：多副本无状态 REST API 网关与内嵌控制台宿主（支持 `--mode=standalone` 单集群模式与 `--mode=fleet` 多集群联邦模式；注：出于历史兼容，`cmd/kp-hub` 与 `charts/kp-hub` 代码默认参数仍为 `fleet`，单集群随 `charts/kp-cluster` 部署时通过 `--set api.enabled=true --set agent.enabled=false` 显式启用 `standalone`）；
  - `cli/`（`cmd/kpctl` 命令行与内置 MCP Server）与 `web/`（编译期内嵌至 `kp-hub` 的 React 控制台）；
  - `cmd/kp-cluster-agent`（**多集群扩展组件**）：用于将防火墙后方的私有 K8s / BYOC / 单机 K3s 集群经 mTLS `:9443` 反向隧道接入中心 `kp-hub`。
- **核心架构定位（平台唯一对外集成入口）**：
  - 无论单集群还是多集群扩展，**所有内部研发团队、垂直 AI SaaS 平台及算力渠道分销商统一且仅通过 `kp-hub` 暴露的 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1 接口对外对接**（不提供 gRPC / ConnectRPC，底层 K8s Operator 与 CRD 不对外开放直连），同时持短效 Ed25519 STS 令牌直连边缘数据面；
  - `kp-hub` 严守**“单集群零外部依赖起步、按需单 PostgreSQL 扩展、只做计量不做计价、大带宽数据流不经 Hub”**的工程边界。

---

## 1. 设计背景、单集群优先原则与多集群扩展选型

### 1.1 四大核心目标

1. **单集群开箱即用与极简运维（首要目标）**：一套单集群智算平台只需安装 `charts/kp-cluster`（开启 `api.enabled=true, agent.enabled=false`），即可立即获得完整的租户工作空间、开发机、分布式训练、在线推理、容器镜像、存储、计量与可观测性 REST API 与内嵌控制台，**零外部数据库、零反向隧道、零额外中控集群**。
2. **统一对外契约与屏蔽异构底层**：对外提供单一标准 RESTful JSON 领域模型，彻底隔离底层 Kubernetes CRD 演进、Kueue/Volcano 调度器与异构 GPU/RDMA 驱动细节；若团队仅有 2～3 个独立集群（如 dev / staging / prod）且无需跨集群聚合，只需使用 `kpctl config use-context` 切换独立单集群网关即可。
3. **按需平滑升级多集群联邦（扩展目标）**：当需要统一纳管跨区域大型 GPU 集群（InfiniBand / RoCE）、防火墙后方单机 K3s 边缘节点或客户自带算力集群（BYOC）时，可平滑升级至 `kp-hub --mode=fleet` 并按需挂载单套 PostgreSQL 承载跨集群聚合、终态历史归档与两级商业租户（直客 / B2B2B 渠道分销），无需修改业务侧 API 集成代码。
4. **控制面保护与强一致性**：默认单集群模式下通过网关缓存与边缘 STS 离线验签避免大带宽数据流与高频观测冲击 `kube-apiserver`；在多集群扩展持久化模式下，进一步通过单库事务咨询锁与水平触发版本号对账，彻底卸载子集群终态批处理 CRD 并根除“孤儿 GPU 算力（漏计费）”与“配额死账”。

### 1.2 核心架构选型依据

| 架构形态 | 定位与适用场景 | 外部基础设施依赖 | 核心工程取舍与优势 |
| :--- | :--- | :--- | :--- |
| **直接暴露原始 K8s API** | ❌ 不采纳 | 无 | 业务方需直接适配复杂 CRD 与多套 kubeconfig；高并发 `LIST` 易打挂 `etcd`；无法统一做边缘 STS 令牌签发、租户隔离封装与平台级 API 演进。 |
| **单集群无状态网关（`--mode=standalone`）** | ✅ **默认推荐基线**<br/>单套生产/研发智算集群，或靠 `kpctl` 多上下文切换的少量独立集群 | **零外部依赖**<br/>（仅依赖当前集群 K8s APIServer；多副本 HA 仅需共享 `api.sts.signingKeySecret`） | 极简部署与故障面收敛；直接调用集群内 `charts/kp-cluster` Operators，通过 per-caller K8s RBAC Impersonation 实施零信任鉴权；完整保留 `/v1` REST API、内嵌控制台与边缘 STS 直连。 |
| **多集群联邦网关 + 可选单 PG 调谐引擎（`--mode=fleet`）** | 🔌 **可选扩展形态**<br/>跨地域多集群统一调度、BYOC / K3s 反向隧道纳管、海量批处理终态长期归档、B2B2B 多租户商业分销 | 独立 `kp-hub` + 可选**单套 PostgreSQL**<br/>（无 Redis / 无 Kafka / 无 Temporal） | 支持先以无库内存态接入多集群，再按需启用单套 PG 承载 6 组核心表与 300～500 行纯 Go 水平触发（Level-Triggered）版本号对账引擎，避开 Temporal 边沿触发与三重状态源负担。 |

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

## 3. 多集群扩展：联邦拓扑、两级商业租户与全局 `Workspace` / 集群锚定 `Queue` 模型

> **扩展激活条件**：以下 §3～§6 仅在需要**跨机房/跨区域多集群统一控制面**、**BYOC / 单机 K3s 反向隧道纳管**、**海量终态批处理历史永久归档**或**两级商业多租户（B2B2B 分销）**时按需启用（部署 `charts/kp-hub` `--mode=fleet` + 各算力集群启用 `agent.enabled=true`）。其中，中心 PostgreSQL 亦可按需渐进接入（初期轻量化联邦可不配 `--database-url` 以内存态启动，商业化与大规模归档阶段接入单套 PostgreSQL）。

### 3.1 多集群联邦三层拓扑与 SSOT 切分铁律

启用 `fleet` + 单 PostgreSQL 持久化后，系统扩展为**中心聚合控制面（Hub Control Plane）**、**自治执行面（Spoke Execution Plane）**与**直连数据面（Direct Data Plane）**三层：

```mermaid
graph TB
    subgraph "调用方 (Web 控制台 / kpctl CLI & MCP / 第三方 SaaS 与算力分销平台)"
        Clients["Web 控制台 · kpctl / AI Agent · 第三方 SaaS / 算力分销平台"]
    end

    subgraph "中心聚合控制面：kp-hub --mode=fleet (多副本无状态)"
        direction LR
        APIGW["API & IAM 网关层<br/>• AK/SK & OIDC 认证<br/>• 15min Ed25519 STS 签发 & JWKS<br/>• 咨询锁实时配额校验 & 亲和校验"]
        SyncEngine["多集群声明式调谐引擎 (Sync Engine)<br/>• Dispatcher (SKIP LOCKED + SSA 下发)<br/>• Informer Watcher (CAS 回写 + 故障归一)<br/>• 终态 5m 延迟 GC & 整点计量结算"]
    end

    PG[("PostgreSQL (扩展持久化唯一事实源)<br/>• tenants / principals / iam_bindings<br/>• clusters / workspaces / queues<br/>• workloads / volumes / templates<br/>• metering_records")]

    subgraph "自治算力集群 (Spoke: 标准 K8s / 单机 K3s / BYOC)"
        direction TB
        SpokeCtrl["[控制层] charts/kp-cluster (agent.enabled=true)<br/>Kueue (Cohort 借用 / 成组准入) + Volcano<br/>DevBox / Train / Infer / Image / Storage / Catalog Operators"]
        EdgeDP["[直连数据面网关 (本地缓存 JWKS 离线验签，零中心库依赖)]<br/>• Edge SSH Gateway (sshpiperd 开发机终端直连)<br/>• Gateway API / Envoy (在线推理高并发流量与白标域名)<br/>• kp-o11y-gateway (VictoriaLogs / VictoriaMetrics)"]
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
| **集群、租户、Workspace、队列、IAM 凭证** | **PostgreSQL** | 仅存中心 PG；必要的 `Namespace`、镜像拉取 Secret 与 Kueue 队列由 Hub 单向推送至关联子集群。 |
| **工作负载期望配置与控制意图** | **PostgreSQL (`spec` + `desired_gen`)** | **PG → Spoke K8s**。API 层仅在 PG 事务内修改期望态，严禁在 HTTP Handler 内直接同步调用 K8s API。 |
| **工作负载运行期实时状态** | **Spoke K8s (`CRD Status`)** | **Spoke K8s → PG**。任务处于非终态时，以子集群自治 Operator 的调谐结果为准，单向回写至 PG。 |
| **终态历史归档与秒级计量流水** | **PostgreSQL** | 任务进入终态（`SUCCEEDED`/`FAILED`/`CANCELED`）后在 PG 事务内冻结归档并生成账单，随后**主动清理子集群 CRD** 释放 `etcd`。 |

### 3.2 多租户身份域、全局 `Workspace` 与集群级 `Queue` 锚定模型

- **身份主体（`Principal`）全局解耦**：自然人（`USER`，对接 OIDC / 本地账号）与机器凭证（`SERVICE_ACCOUNT`，对接 AK/SK）独立于单个租户存储，通过 `iam_bindings` 以 $M:N$ 关系绑定至 `PLATFORM`、`TENANT` 或 `WORKSPACE` 作用域。
- **两级商业租户（`Tenant`）兼容直客与渠道分销**：
  - **模式 A（SaaS 托管模式）**：1 个第三方垂直平台映射为 1 个 `DIRECT` 租户，其下游每个终端客户映射为 1 个独立的全局 `Workspace`，并通过 `external_labels` 透传业务侧订单与子客户标识。
  - **模式 B（B2B2B 渠道分销模式）**：渠道商映射为批发型租户（`WHOLESALE`），可通过 API 自助开通归属于自己的下游企业子租户（`SUB_TENANT`，通过 `parent_tenant_id` 关联，数据库约束强制最大层级深度为 `1`），并支持配置白标自定义边缘域名模板（`custom_domain`）。

```text
Tenant (计费边界、合规冻结与批发总配额池)
  └── Workspace (跨集群全局逻辑项目空间：统一成员 RBAC、全局 S3 数据集、镜像资产)
        ├── Queue 1 [绑定 bj01 集群 - RTX5090 池] ──► DevBox / 轻量调试任务
        └── Queue 2 [绑定 ulcb02 集群 - H100 IB 池] ──► 大规模分布式 TrainingJob
```

1. **体验与确定性路由兼得**：算法团队或第三方下游客户只需维护 **1 个全局 `Workspace`**（在关联子集群自动物化确定性命名空间 `ws-{id}`）。管理员将不同物理集群的算力配额以 **`Queue`（队列）** 形式授权到该空间下；提交工作负载时只需指定 `queue`，系统即确定性推导出目标物理集群 `cluster_id`，无需在业务 URL 中硬编码集群路径。
2. **存储亲和前置校验（Fail-Fast）**：
   - `GLOBAL_S3` 类型对象存储卷（对应子集群 `ObjectMount`）允许被同一 `Workspace` 下任意集群队列的任务挂载；
   - `CLUSTER_LOCAL` 类型高性能并行文件卷或块盘（对应子集群 `SharedVolume` GPFS/Lustre/CephFS、`CloudDisk`、`PublicData`）强绑定具体 `cluster_id`。若提交任务所选 `Queue` 所在集群与挂载卷集群不一致，Hub API 直接同步返回 `400 INVALID_ARGUMENT`。
3. **两级弹性配额与超卖复用**：每个 `Queue` 定义 `guaranteed_gpus`（保障算力）与 `burst_gpus`（弹性借用上限）。Hub 层通过 PG 事务咨询锁实时拦截总配额上限，子集群侧同步映射为 Kueue 的 `Cohort`（对应父级 Tenant 总池）与 `ClusterQueue`/`LocalQueue`（对应子级队列），安全实现第三方平台多客户错峰超卖。
4. **只做计量（Metering），不做计价（Pricing）**：平台按精确秒级时长记录 `GPU 型号 × 卡数 × 秒数` 流水并原样附带 `external_labels`，由各第三方平台拉取流水后按自身商业策略（包月、阶梯价、算力券）计价扣费；当第三方平台判定欠费或违规时，可调用 `POST /v1/tenants/{tenant}:suspend` 触发底层基础设施一键阻断新建与存量停机执行机制。

---

## 4. 多集群扩展：可选单 PostgreSQL 核心存储模型设计（DDL）

仅在启用多集群持久化扩展（`--mode=fleet` + `--database-url`）时需要部署单套 PostgreSQL。采用**“核心检索列关系化 + 异构业务载荷 `JSONB` 化”**的单表多态设计，仅需 **6 组核心表**即可覆盖全平台多集群控制面状态：

```sql
-- 1. 算力集群注册表 (兼容标准 K8s、单机 K3s 与反向隧道 BYOC)
CREATE TABLE clusters (
    id                   VARCHAR(36) PRIMARY KEY,               -- 如 cls-bj01
    code                 VARCHAR(24) UNIQUE NOT NULL,           -- 集群短码，如 bj01
    display_name         VARCHAR(128) NOT NULL,
    connect_mode         VARCHAR(16) NOT NULL DEFAULT 'DIRECT', -- DIRECT | TUNNEL
    kubeconfig_cipher    BYTEA,                                 -- AES-GCM 加密存储的连接凭证
    ownership_tenant_id  VARCHAR(36),                           -- 为空表示平台自营池，非空表示租户 BYOC 独占集群
    edge_endpoints       JSONB NOT NULL DEFAULT '{}',           -- {"ssh": "ssh.bj01...", "logs": "https://logs.bj01...", "metrics": "https://metrics.bj01...", "inferDomain": "*.infer.bj01..."}
    capabilities         JSONB NOT NULL DEFAULT '{}',           -- GPU 型号列表、RDMA 类型 (IB/RoCE)、存储 StorageClass 映射
    status               VARCHAR(20) NOT NULL DEFAULT 'ONLINE', -- ONLINE | DRAINING | OFFLINE
    last_heartbeat_at    TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 2. 租户表 (统一支持直客、批发渠道商与下游子租户)
CREATE TABLE tenants (
    id                   VARCHAR(36) PRIMARY KEY,               -- 如 tnt-8a9b2c
    slug                 VARCHAR(63) UNIQUE NOT NULL,           -- API 路径标识: tenants/{slug}
    display_name         VARCHAR(128) NOT NULL,
    tenant_type          VARCHAR(20) NOT NULL DEFAULT 'DIRECT', -- DIRECT | WHOLESALE | SUB_TENANT
    parent_tenant_id     VARCHAR(36) REFERENCES tenants(id),
    custom_domain        VARCHAR(255),                          -- 白标自定义边缘域名模板
    wholesale_quotas     JSONB NOT NULL DEFAULT '{}',           -- 渠道商在各集群/资源池的批发总卡数上限
    status               VARCHAR(20) NOT NULL DEFAULT 'ACTIVE', -- ACTIVE | SUSPENDED
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_single_hierarchy CHECK (parent_tenant_id IS NULL OR tenant_type = 'SUB_TENANT')
);

-- 3. 身份主体与 RBAC 绑定表
CREATE TABLE principals (
    id                   VARCHAR(36) PRIMARY KEY,               -- usr-xxx 或 sa-xxx
    kind                 VARCHAR(20) NOT NULL,                  -- USER | SERVICE_ACCOUNT
    subject              VARCHAR(255) UNIQUE NOT NULL,          -- OIDC sub 或 AccessKey ID
    secret_hash          VARCHAR(255),                          -- SecretKey 哈希 (Argon2id/Bcrypt)
    owner_tenant_id      VARCHAR(36) REFERENCES tenants(id),
    status               VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE iam_bindings (
    principal_id         VARCHAR(36) NOT NULL REFERENCES principals(id) ON DELETE CASCADE,
    scope_type           VARCHAR(20) NOT NULL,                  -- PLATFORM | TENANT | WORKSPACE
    scope_id             VARCHAR(36) NOT NULL,
    role                 VARCHAR(40) NOT NULL,                  -- 如 tenant.admin, tenant.reseller, workspace.developer
    PRIMARY KEY (principal_id, scope_type, scope_id, role)
);

-- 4. 全局工作空间与集群锚定队列表
CREATE TABLE workspaces (
    id                   VARCHAR(36) PRIMARY KEY,               -- 如 ws-4f5e6d
    name                 VARCHAR(63) UNIQUE NOT NULL,           -- API 路径标识: workspaces/{name}
    display_name         VARCHAR(128) NOT NULL,
    tenant_id            VARCHAR(36) NOT NULL REFERENCES tenants(id),
    k8s_namespace        VARCHAR(63) UNIQUE NOT NULL,           -- 确定性命名: ws-{id}
    external_labels      JSONB NOT NULL DEFAULT '{}',           -- 第三方业务透传标签
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE queues (
    id                   VARCHAR(36) PRIMARY KEY,               -- 如 que-7c8d9e
    workspace_id         VARCHAR(36) NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name                 VARCHAR(63) NOT NULL,                  -- 空间内唯一队列名，如 bj01-h100-ib
    cluster_id           VARCHAR(36) NOT NULL REFERENCES clusters(id),
    resource_pool        VARCHAR(63) NOT NULL,                  -- 节点池选择器标识 (对应子集群 ResourcePool)
    guaranteed_gpus      INT NOT NULL DEFAULT 0,
    burst_gpus           INT NOT NULL DEFAULT 0,
    priority_class       VARCHAR(32) NOT NULL DEFAULT 'NORMAL',
    desired_gen          BIGINT NOT NULL DEFAULT 1,             -- 驱动 Namespace 与 Kueue LocalQueue 异步同步
    synced_gen           BIGINT NOT NULL DEFAULT 0,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, name)
);

-- 5. 存储卷声明与应用模板表
CREATE TABLE volumes (
    id                   VARCHAR(36) PRIMARY KEY,
    workspace_id         VARCHAR(36) NOT NULL REFERENCES workspaces(id),
    name                 VARCHAR(63) NOT NULL,
    scope                VARCHAR(20) NOT NULL,                  -- GLOBAL_S3 | CLUSTER_LOCAL
    cluster_id           VARCHAR(36) REFERENCES clusters(id),   -- CLUSTER_LOCAL 时必填
    capacity_gib         INT NOT NULL DEFAULT 0,
    backend_spec         JSONB NOT NULL,                        -- S3 Bucket/Prefix 或底层 StorageClass/PVC 映射参数
    desired_gen          BIGINT NOT NULL DEFAULT 1,
    synced_gen           BIGINT NOT NULL DEFAULT 0,
    phase                VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, name)
);

CREATE TABLE templates (
    id                   VARCHAR(36) PRIMARY KEY,
    slug                 VARCHAR(63) UNIQUE NOT NULL,
    owner_tenant_id      VARCHAR(36) REFERENCES tenants(id),    -- 为空则为平台公共模板
    display_name         VARCHAR(128) NOT NULL,
    manifest_spec        JSONB NOT NULL,                        -- 参数 Schema 及展开后的 Volume + Workload 蓝图
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 6. 核心统一工作负载表与秒级计量流水表
CREATE TABLE workloads (
    uid                  VARCHAR(48) PRIMARY KEY,               -- 如 trj-bj01-9f8e7d6c (直接作为 K8s CRD metadata.name)
    kind                 VARCHAR(24) NOT NULL,                  -- DEV_BOX | TRAINING_JOB | INFERENCE_SERVICE | IMAGE_BUILD_JOB (可扩展 TRAIN_JOB_GROUP | BENCHMARK_SUITE | RL_JOB | SANDBOX_CLAIM)
    tenant_id            VARCHAR(36) NOT NULL REFERENCES tenants(id),
    workspace_id         VARCHAR(36) NOT NULL REFERENCES workspaces(id),
    queue_id             VARCHAR(36) NOT NULL REFERENCES queues(id),
    cluster_id           VARCHAR(36) NOT NULL REFERENCES clusters(id),
    name                 VARCHAR(63) NOT NULL,                  -- 业务侧资源名

    -- 算力占用核心统计列 (用于免维护账本的实时 SUM 聚合)
    accelerator_model    VARCHAR(32) NOT NULL DEFAULT '',
    accelerator_count    INT NOT NULL DEFAULT 0,                -- 总加速卡数 (副本数 * 单副本卡数)
    cpu_milli            BIGINT NOT NULL DEFAULT 0,
    memory_mib           BIGINT NOT NULL DEFAULT 0,
    is_active            BOOLEAN NOT NULL DEFAULT TRUE,         -- 占用配额的活跃标记，进入终态或关机时置为 FALSE

    -- 声明式调谐状态机核心字段
    desired_state        VARCHAR(20) NOT NULL DEFAULT 'PRESENT', -- PRESENT | STOPPED | DELETED | GC_CLEANUP
    desired_gen          BIGINT NOT NULL DEFAULT 1,             -- 每次意图变更自增 1
    synced_gen           BIGINT NOT NULL DEFAULT 0,             -- 目标 K8s 集群确认对齐的版本号
    sync_attempts        INT NOT NULL DEFAULT 0,
    next_sync_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- 领域模型载荷与运行态投影
    spec                 JSONB NOT NULL,                        -- 对外标准请求 Spec
    phase                VARCHAR(24) NOT NULL DEFAULT 'QUEUED', -- QUEUED | PROVISIONING | RUNNING | STOPPED | SUCCEEDED | FAILED | CANCELED
    diagnosis_code       VARCHAR(48) NOT NULL DEFAULT 'OK',     -- 标准化故障码: OOM_KILLED / IMAGE_AUTH_FAILED / NCCL_TIMEOUT / RDMA_DEVICE_ERROR 等
    status               JSONB NOT NULL DEFAULT '{}',           -- 副本状态、K8s ObservedGeneration、暴露端点等
    external_labels      JSONB NOT NULL DEFAULT '{}',

    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at           TIMESTAMPTZ,
    last_metered_at      TIMESTAMPTZ,                           -- 上次切分计量账单的时间水位
    finished_at          TIMESTAMPTZ,
    UNIQUE (workspace_id, kind, name)
);

-- 性能关键索引：仅索引待同步的少量行，使后台轮询成本趋近于 O(1)
CREATE INDEX idx_workloads_pending_sync ON workloads (next_sync_at)
    WHERE desired_gen != synced_gen;

-- 配额实时聚合与多租户列表检索索引
CREATE INDEX idx_workloads_active_quota ON workloads (queue_id, tenant_id)
    WHERE is_active = TRUE;
CREATE INDEX idx_workloads_tenant_list ON workloads (tenant_id, workspace_id, kind, created_at DESC);
CREATE INDEX idx_workloads_ext_labels ON workloads USING GIN (external_labels);

-- 计量账单切片表 (Append-Only 幂等写入)
CREATE TABLE metering_records (
    record_id            VARCHAR(64) PRIMARY KEY,               -- 幂等键: {workload_uid}_{window_start_unix}
    tenant_id            VARCHAR(36) NOT NULL,
    parent_tenant_id     VARCHAR(36),
    workspace_id         VARCHAR(36) NOT NULL,
    cluster_id           VARCHAR(36) NOT NULL,
    workload_uid         VARCHAR(48) NOT NULL,
    workload_kind        VARCHAR(24) NOT NULL,
    resource_type        VARCHAR(32) NOT NULL,                  -- 如 NVIDIA_H100_80GB / STORAGE_LUSTRE_GIB
    quantity             NUMERIC(12, 2) NOT NULL,               -- 卡数或容量 (高精度定点数，严禁 float64)
    usage_seconds        BIGINT NOT NULL,                       -- 窗口内精确运行秒数
    window_start         TIMESTAMPTZ NOT NULL,
    window_end           TIMESTAMPTZ NOT NULL,
    external_labels      JSONB NOT NULL DEFAULT '{}',
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_metering_tenant_cursor ON metering_records (tenant_id, created_at ASC, record_id ASC);
```

---

## 5. 多集群扩展：自研声明式调谐引擎（Level-Triggered Sync Engine）与一致性设计

在启用多集群持久化扩展（`--mode=fleet` + PostgreSQL）时，中心控制面与各子集群的闭环不依赖任何分布式事务（2PC），依靠以下四个正交机制实现 **100% 最终一致性、零配额死账与零僵尸算力**：

### 5.1 写入链路：单库事务配额锁 + 意图落盘即返回

当客户端调用 `POST /v1/workspaces/{ws}/trainingJobs` 等写接口提交任务时：
1. 开启 PostgreSQL 本地事务，校验租户状态 `tenants.status == 'ACTIVE'`，并校验挂载的所有 `CLUSTER_LOCAL` 存储卷与目标 `Queue` 属于同一 `cluster_id`（不一致直接同步返回 `400 INVALID_ARGUMENT`）。
2. **零死账配额校验**：执行 `SELECT pg_advisory_xact_lock(hashtext(queue_id))` 获取队列级事务咨询锁（若属渠道商子租户 `SUB_TENANT`，按固定字典序同时锁住父租户批发池 ID 防止死锁），随后实时聚合当前活跃算力：
   ```sql
   SELECT COALESCE(SUM(accelerator_count), 0)
   FROM workloads
   WHERE queue_id = $1 AND is_active = TRUE;
   ```
   校验 `当前活跃卡数 + 本次申请卡数 <= burst_gpus`（以及父租户 `wholesale_quotas` 上限）。由于不维护单独的加减法计数器列，任何任务崩溃、关机或取消只需将 `is_active` 置为 `FALSE`，配额即刻自动释放，绝无死账泄漏。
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
| **资源**（资源组、队列、工作空间、租户） | **资源** | `队列管理`、`资源组`（`资源组` / `实例规格`）、`工作空间`、`租户管理`（仅超级管理员/租户管理员可见） | Kueue `Queue`、`ResourcePool`（含 `startableCounts`）、`InstanceType`、`Workspace`、单集群 `Tenant` CRD（`DIRECT`） | `/v1/tenants` 两级联邦租户（`DIRECT`/`WHOLESALE`/`SUB_TENANT` + 自定义域名 + 挂起影响面审计）、`/v1/workspaces/{ws}/routingQueues` 跨集群路由队列 |
| **管理**（计量、网关、全局配置） | **管理** | `资源用量`、`SSH 密钥`、`接入网关`（`SSH 路由` / `SSH 网关` / `用量记录`）、`全局配置` | `Metering` 物理用量汇总、`SSHKey`/`SSHRoute`/`SSHGateway`/`UsageRecord`、账号/SSO/API Key、中英文/黑白主题、能力边界矩阵 | 跨集群 `Metering` 聚合与 `/v1/tenants/{tenant}/meteringRecords` 导出 |

#### 2. 三层权限角色与作用域切换（RBAC）

- **超级管理员（`platform_admin`）**：可切换全局/指定租户与工作空间；独享租户全生命周期管理（L1 `Tenant` CRD / L2 联邦 `DIRECT`·`WHOLESALE`·`SUB_TENANT`）、集群级基础设施变更（`ResourcePool`、`InstanceType`、`ImageRegistry`、`SSHGateway`）及跨集群联邦管理。
- **租户管理员（`tenant_admin`）**：只读查看所属租户配置，可管理所管租户下的 `Workspace`（配额/成员/资源池/路由队列），支持在授权租户与工作空间之间切换。
- **普通用户（`user`）**：聚焦常规资源与负载管理（开发机、训练、推理服务、强化学习、AI 沙箱、资产与存储、SSH 密钥与资源用量），可在授权工作空间间切换，隐藏全局基础设施写入口与不可见的页内子标签以避免无谓 403/400。

#### 3. 当前实现限制与分层能力边界（控制台显式透明呈现）

为避免过度承诺或伪造假数据，控制台在对应视图与「设置 → 平台架构与能力边界」中明确遵循以下限制：

1. **纯物理计量，不含计费/钱包/价格**：Layer 1 与 Layer 2 仅采集并展示高精度物理资源消耗（`UsageRecord` / `metering_records`），单价、余额、账单发票与欠费扣款归属 Layer 3 商业平台。
2. **不经 Hub 代理 Prometheus/Grafana 曲线与单卡温度**：Hub 控制面仅聚合 `ResourcePool` 容量、Pod 计数与 `/v1/inventory` 离散可启动槽位；高吞吐指标图表与日志大流由边缘 `kp-o11y-gateway` 凭 15 分钟 Ed25519 STS JWT 直连，控制台仅代理容器实时 `:logs` 文本查看。
3. **无内置 WebIDE / RDP 反向代理与深度诊断套件**：`DevBox` 提供 SSH 端点（`status.sshEndpoint`）与镜像固化（`:commitImage`），`SandboxClaim` 提供命令执行（`:exec`）；MLP 中的 WebIDE 代理、Hang 检测、Py-spy 采样、故障节点提报与在线压测引擎暂不在 `kp-hub` 实现范围，控制台以标准化 `diagnosisCode`、容器日志与生命周期动作覆盖核心运维闭环。
4. **Layer 1 与 Layer 2 接口分界**：单集群 `standalone` 模式下，`/v1/clusters:join`、`/v1/workspaces/{ws}/routingQueues` 及两级 `WHOLESALE`/`SUB_TENANT` 租户后端返回 `501 STANDALONE_MODE`；控制台基于 `/api/v1/version` 的 `mode` 字段自动切换双模视图并在单集群下以温和提示说明边界。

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
| **阶段三（M3：可选多集群联邦与商业化分销扩展）** | • 启用独立 `kp-hub --mode=fleet`、单套 PostgreSQL 6 组核心表与水平触发 Sync Engine（含终态 5 分钟延迟 CRD 自动卸载），提供跨集群聚合、`/v1/templates` 一键模板编排、两级商业租户（`WHOLESALE`/`SUB_TENANT`）与白标域名。<br>• 上线中心 `metering_records` 秒级计量结算接口（`GET /v1/tenants/{tenant}/meteringRecords`）及租户一键冻结/恢复风控（`:suspend`/`:resume`），并支持单机 K3s 算力节点与 BYOC 集群通过 `kp-cluster-agent` 反向隧道即插即用接入。 |

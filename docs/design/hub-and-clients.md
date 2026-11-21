# 中心控制面聚合网关、声明式调谐引擎与客户端架构设计（`hub/` & `cli/` & `web/`）

> **架构基线**：单 PostgreSQL 持久化底座 + 自研声明式调谐循环（Level-Triggered Sync Engine）+ 全局 Workspace 与集群级 Queue 锚定 + 自治子集群（K8s/K3s Operators）+ 数据面 Ed25519 STS 直连。

- **核心组件**：`cmd/kp-hub`（多副本无状态中心聚合服务与内嵌控制台宿主）、`cmd/kp-cluster-agent`（BYOC / 防火墙后方 K8s/K3s 集群 mTLS 反向隧道代理）、`web/`（React 控制台）、`cli/`（`cmd/kpctl` 命令行与内置 MCP Server）
- **核心架构定位（平台唯一对外集成入口）**：
  - **所有内部研发团队、垂直 AI SaaS 平台及算力渠道分销商统一且仅通过 `kp-hub` 暴露的 Google AIP `/v1` RESTful JSON 接口对外对接**（不提供 gRPC / ConnectRPC，底层子集群 K8s Operator 与 CRD 不对外开放对接），以单一认证体系、一套标准 OpenAPI 3.1 REST 契约获得多集群算力编排、多租户配额管控、终态历史归档与秒级计量流水对账，同时持短效 Ed25519 STS 令牌直连子集群边缘数据面；
  - `kp-hub` 严守**“单 PostgreSQL 极简依赖、只做计量不做计价、大带宽数据流不经 Hub”**的工程边界。

---

## 1. 设计背景与核心架构选型

### 1.1 四大核心目标

1. **统一多集群纳管**：同时兼容大规模高性能 GPU 集群（InfiniBand / RoCE）、边缘零散单机 K3s 节点以及客户自带算力集群（BYOC，支持独占归属标记）。
2. **多租户与第三方商业分销**：对外提供单一标准网关入口，支持内部团队、外部垂直 SaaS 平台及 B2B2B 算力渠道分销商自助接入，实现两级租户隔离、错峰超卖复用、白标边缘域名与秒级计量对账。
3. **底层 K8s 控制面保护**：彻底隔离外部高频查询对子集群 `kube-apiserver` 与 `etcd` 的冲击，在中心 PostgreSQL 永久归档终态历史并及时卸载子集群终态批处理 CRD。
4. **极简依赖与强一致性**：最小化基础设施运维负担，通过单库事务咨询锁与水平触发版本号对账，根除传统双写架构下的“孤儿 GPU 算力（漏计费）”与“配额死账”问题。

### 1.2 核心架构选型依据

| 备选架构方向 | 核心痛点与局限性 | 最终方案优势（单 PG + 自研声明式调谐引擎） |
| :--- | :--- | :--- |
| **直接暴露多个 K8s API** | 业务方需维护多套凭证与 CRD 版本兼容；高频 `LIST` 易打挂 `etcd`；无法统一做租户欠费冻结拦截与跨集群聚合检索。 | 统一 RESTful JSON 领域模型屏蔽底层异构细节，基础设施升级扩缩容对业务方透明。 |
| **无数据库（Zero-DB）路由网关** | 训练/构建属短生命周期批处理，清理 CRD 则丢失历史记录与账单依据，保留则撑爆 `etcd`；跨集群分页过滤、多租户超卖与欠费冻结难以闭环。 | 单套 PostgreSQL 承接意图存储、终态永久归档、毫秒级全局分页检索与精确计量切片。 |
| **引入 Temporal 工作流引擎** | 边沿触发（Edge-Triggered）与 K8s 声明式模型冲突；无法替代业务 PG，形成“PG + Temporal + K8s”三重状态源及确定性发版包袱。 | 约 300～500 行纯标准 Go 代码实现水平触发（Level-Triggered）版本号对账，自动折叠高频变更，仅需维护单套 PG。 |

---

## 2. 总体三层解耦拓扑、SSOT 切分铁律与“三不原则”

系统严格划分为**中心控制面（Hub Control Plane）**、**自治执行面（Spoke Execution Plane）**与**直连数据面（Direct Data Plane）**三层，控制流与大带宽数据流彻底解耦。

### 2.1 三层架构拓扑

```mermaid
graph TB
    subgraph "调用方 (Web 控制台 / kpctl CLI & MCP / 第三方 SaaS 与算力分销平台)"
        Clients["Web 控制台 · kpctl / AI Agent · 第三方 SaaS / 算力分销平台"]
    end

    subgraph "中心聚合控制面：kp-hub (多副本无状态)"
        direction LR
        APIGW["API & IAM 网关层<br/>• AK/SK & OIDC 认证<br/>• 15min Ed25519 STS 签发 & JWKS<br/>• 咨询锁实时配额校验 & 亲和校验"]
        SyncEngine["多集群声明式调谐引擎 (Sync Engine)<br/>• Dispatcher (SKIP LOCKED + SSA 下发)<br/>• Informer Watcher (CAS 回写 + 故障归一)<br/>• 终态 5m 延迟 GC & 整点计量结算"]
    end

    PG[("PostgreSQL (唯一持久化事实源)<br/>• tenants / principals / iam_bindings<br/>• clusters / workspaces / queues<br/>• workloads / volumes / templates<br/>• metering_records")]

    subgraph "自治算力集群 (Spoke: 标准 K8s / 单机 K3s / BYOC)"
        direction TB
        SpokeCtrl["[控制层] charts/kp-cluster<br/>Kueue (Cohort 借用 / 成组准入) + Volcano<br/>DevBox / Train / Infer / Image / Storage / Catalog Operators"]
        EdgeDP["[直连数据面网关 (本地缓存 JWKS 离线验签，零中心库依赖)]<br/>• Edge SSH Gateway (sshpiperd 开发机终端直连)<br/>• Gateway API / Envoy (在线推理高并发流量与白标域名)<br/>• kp-o11y-gateway (VictoriaLogs / VictoriaMetrics)"]
    end

    Clients -->|"1. 控制面 REST (/v1/*)"| APIGW
    Clients -. "3. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeDP
    APIGW -->|"ACID 事务 + NOTIFY"| PG
    PG -->|"待同步扫描 (desired_gen != synced_gen)"| SyncEngine
    SyncEngine -->|"2. Direct / mTLS Tunnel: SSA Apply & Watch CRD"| SpokeCtrl
    SyncEngine -. "CAS 状态回写 / 终态归档 & 计量切片" .-> PG
```

### 2.2 单一事实来源（SSOT）切分铁律

为防止中心数据库与子集群 K8s 状态脑裂，严格规定每类数据的唯一权威源与单向同步方向：

| 数据维度 | 唯一事实来源（SSOT） | 同步方向与闭环规则 |
| :--- | :--- | :--- |
| **集群、租户、Workspace、队列、IAM 凭证** | **PostgreSQL** | 仅存中心 PG；必要的 `Namespace`、镜像拉取 Secret 与 Kueue 队列由 Hub 单向推送至关联子集群。 |
| **工作负载期望配置与控制意图** | **PostgreSQL (`spec` + `desired_gen`)** | **PG → Spoke K8s**。API 层仅在 PG 事务内修改期望态，严禁在 HTTP Handler 内直接同步调用 K8s API。 |
| **工作负载运行期实时状态** | **Spoke K8s (`CRD Status`)** | **Spoke K8s → PG**。任务处于非终态时，以子集群自治 Operator 的调谐结果为准，单向回写至 PG。 |
| **终态历史归档与秒级计量流水** | **PostgreSQL** | 任务进入终态（`SUCCEEDED`/`FAILED`/`CANCELED`）后在 PG 事务内冻结归档并生成账单，随后**主动清理子集群 CRD** 释放 `etcd`。 |

### 2.3 架构极简边界（三不原则）

1. **不引入外部缓存与消息队列**：不部署 Redis 或 Kafka，直接利用 PostgreSQL `LISTEN/NOTIFY`、部分索引与 `FOR UPDATE SKIP LOCKED` 完成毫秒级任务分发；旁路异步通知（如 Webhook）可内嵌基于同一套 PG 的纯 Go 事务队列库（如 `riverqueue/river`）闭环。
2. **日志与监控流不进 PostgreSQL**：容器标准输出日志归集至子集群日志组件（[VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) / Loki），算力监控指标归集至时序库（[VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) / Prometheus），PG 仅存结构化状态摘要与标准故障诊断码（`diagnosis_code`）。
3. **数据面大流量不经过 Hub**：SSH 交互流、推理请求流、权重文件上传下载及实时日志流一律通过短效 Ed25519 STS 令牌直连子集群边缘网关（针对防火墙后方无公网边缘入口的私有 `TUNNEL` 集群，仍保留 mTLS 反向隧道兜底通路）。

---

## 3. 多租户、全局 Workspace 与集群级 Queue 锚定模型

### 3.1 身份域与资源域正交设计

- **身份主体（`Principal`）全局解耦**：自然人（`USER`，对接 OIDC / 本地账号）与机器凭证（`SERVICE_ACCOUNT`，对接 AK/SK）独立于单个租户存储，通过 `iam_bindings` 以 $M:N$ 关系绑定至 `PLATFORM`、`TENANT` 或 `WORKSPACE` 作用域。
- **两级商业租户（`Tenant`）兼容直客与渠道分销**：
  - **模式 A（SaaS 托管模式）**：1 个第三方垂直平台映射为 1 个 `DIRECT` 租户，其下游每个终端客户映射为 1 个独立的全局 `Workspace`，并通过 `external_labels` 透传业务侧订单与子客户标识。
  - **模式 B（B2B2B 渠道分销模式）**：渠道商映射为批发型租户（`WHOLESALE`），可通过 API 自助开通归属于自己的下游企业子租户（`SUB_TENANT`，通过 `parent_tenant_id` 关联，数据库约束强制最大层级深度为 `1`），并支持配置白标自定义边缘域名模板（`custom_domain`）。

### 3.2 全局 Workspace 与集群级 Queue 锚定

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

## 4. PostgreSQL 核心存储模型设计（DDL）

采用**“核心检索列关系化 + 异构业务载荷 `JSONB` 化”**的单表多态设计，仅需 **6 组核心表**即可覆盖全平台控制面状态：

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
    kind                 VARCHAR(24) NOT NULL,                  -- DEV_BOX | TRAINING_JOB | INFERENCE_SERVICE | IMAGE_BUILD_JOB (可扩展 AI_CODER | TRAIN_JOB_GROUP | BENCHMARK_SUITE | RL_JOB | SANDBOX_CLAIM)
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

## 5. 自研声明式调谐引擎（Level-Triggered Sync Engine）与一致性设计

核心控制闭环不依赖任何分布式事务（2PC），依靠以下四个正交机制实现 **100% 最终一致性、零配额死账与零僵尸算力**：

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

## 6. 多集群双模连接拓扑（`DIRECT` 与 `TUNNEL`）与边缘数据面直连

1. **`DIRECT` 专线直连模式**：适用于中心控制面与算力集群（标准 K8s 或高性能 GPU 集群）内网路由可达场景，使用 AES-GCM 加密存储于 `clusters.kubeconfig_cipher` 的最小权限凭证建立同步与 Watch 连接（严禁回退使用 `kp-hub` 自身 Pod ServiceAccount）。
2. **`TUNNEL` mTLS 反向隧道模式（零入站端口，支持单机 K3s 与 BYOC）**：
   - 调用 `POST /v1/clusters` 可注册标准 K8s 集群或一键生成单机 K3s 边缘节点 / BYOC 反向隧道接入脚本；
   - 算力集群内 `kp-cluster-agent` 凭一次性 Bootstrap Token 在本地生成私钥，仅发送 CSR 换取绑定集群名 SAN 的客户端证书，在 `:9443` 端口经 ALPN 建立 HTTP/2（`h2`）或 `yamux` 多路复用长连接；
   - 控制面 SSA 下发与 Informer Watch 均透明复用于该安全隧道，算力机房防火墙无需开放任何入站端口。
3. **边缘数据面 Ed25519 STS 直连（零中心库依赖）**：
   - 客户端在访问开发机终端、推理网关或日志/指标流前，先向 `kp-hub` 调用 `POST /v1/iam:mintScopedToken` 换取 **15 分钟短效 Ed25519 STS JWT**（绑定单个 `workspace`、资源 `uid` 与动作权限）；
   - 各子集群 Edge SSH Gateway（`sshpiperd`）、Gateway API / Envoy 推理网关与 `kp-o11y-gateway` 通过定期缓存 `GET /v1/.well-known/jwks.json` 在边缘完成**零数据库依赖离线验签**，实现大带宽数据流直通边缘。

> **编译隔离与内部执行面定位**：`hub/` 通过编译期 `depguard` 严禁 `import modules/*`，仅引用共享类型 `apis/` 与无状态工具 `pkg/`；底层 `charts/kp-cluster` 与 `*.scclabs.dev` Operator / CRD 仅作为中心控制面托管的**内部算力执行引擎**，不对外提供直连对接（算力子集群环境准备与部署接入详见 [算力子集群 Operator 环境准备与部署指南](../deployment/operator-integration.md)）。

---

## 7. `kpctl` 客户端、内嵌控制台与工程交付里程碑

### 7.1 客户端与控制台

1. **机器友好的确定性 CLI（`kpctl`）**：在管道或 `KP_AGENT=1` 下自动关闭交互与 ANSI 色彩，统一返回 `{"code","message","hint","retryable"}` 自愈错误（可重试错误退出码 `75`），支持 `kpctl schema {kind}`、`--help-json`、`--wait` 与 `--request-id` 幂等重试。
2. **内置标准 MCP Server（`kpctl mcp serve`）**：一键向 Claude Code、Cursor、Codex 暴露容量探测、开发机/训练/推理编排、日志检索与高信噪比指标/故障诊断快照工具。
3. **内嵌式 Web 控制台（`web/`）**：编译期内嵌至 `kp-hub` 单一二进制，开箱展示跨可用区资源拓扑、工作负载实时日志与 GPU/LLM 监控面板。

### 7.2 推荐三阶段工程落地里程碑

依托现有模块化 Go Monorepo（`hub/` + OpenAPI 3.1 REST 契约 + `modules/*` 子集群 Operator），分三阶段迭代演进：

| 阶段里程碑 | 核心交付范围 |
| :--- | :--- |
| **阶段一（M1：控制面骨架与核心训练/开发闭环）** | • 完成 PostgreSQL 6 组核心表迁移、IAM AK/SK & OIDC 认证、15 分钟 Ed25519 STS 签发（`/.well-known/jwks.json`）及多集群双向 Sync Engine（Dispatcher + Informer Watcher）。<br>• 打通子集群 Namespace / Kueue 队列自动同步，落地 `Volume`、`DevBox`（对接边缘 SSH Gateway）与 `TrainingJob` 全生命周期及终态 5 分钟延迟 CRD 自动回收。 |
| **阶段二（M2：容器镜像闭环与在线推理服务）** | • 对接子集群 `modules/image` 镜像构建算子，支持 `DevBox` 在线环境一键固化提交镜像（`:commitImage`）与跨节点预热（`:prewarm`）。<br>• 接入 `InferenceService` 与子集群边缘推理网关，支持多副本弹性扩缩容、Scale-to-Zero、金丝雀灰度与白标自定义域名映射（`custom_domain`）。 |
| **阶段三（M3：商业化多租户分销与边缘算力纳管）** | • 上线整点与终态 `metering_records` 秒级计量结算接口（`GET /v1/tenants/{tenant}/meteringRecords`）及租户一键冻结/恢复风控（`:suspend`/`:resume`）。<br>• 提供 `/v1/templates` 一键场景模板原子编排（`:instantiateTemplate`），并支持单机 K3s 算力节点与 BYOC 集群通过反向隧道脚本即插即用接入。 |

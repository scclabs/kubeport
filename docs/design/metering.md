# 资源计量与按规格定价统计架构设计（`modules/metering` & `kp-hub`）

- **单集群核心底座**：`metering.scclabs.dev/v1alpha1`（`modules/metering` 物理 Pod/PVC 级 `UsageRecord` 72h 本地账本，由单集群 `kp-hub --mode=standalone` 经 `GET /v1/metering` 与 `GET /v1/metering/records` 对外暴露，**零外部数据库依赖**）
- **多集群扩展持久化（可选）**：中心 PostgreSQL `metering_records`（Append-Only 幂等原始物理切片表）与 `spec_prices`（按实例规格参考定价表，用于使用情况统计）
- **职责边界（统计定价与公有云纯物理流水双轨隔离）**：
  - **私有化使用情况统计**：`kp-hub` 提供**按规格参考定价管理（`/v1/pricing`）**，按优先级（`规格+资源池` > `规格` > `默认通配 *`）在 `GET /v1/metering` 与 `GET /v1/workspaces/{ws}/metering` 中以 `math/big.Rat` 精确计算按实例规格分组的消耗与估算费用（`byInstanceType`），供私有化管理员做内部用量统计与成本核算；
  - **Layer 3 公有云纯物理流水**：原始物理计量 Outbox 接口（`/v1/metering/records`、`/v1/workspaces/{ws}/meteringRecords`、`/v1/tenants/{tenant}/meteringRecords`）及 `metering_records` 表**严格不含 `unitPrice`/`amount`/`currency`**，仅输出不可篡改的客观物理消耗事实并原样透传业务 `externalLabels`，绝不内置钱包、充值、优惠券、阶梯折扣或发票等商业计费系统；上层公有云判定欠费或违规时，可调用 `:suspend`/`:resume` 原语触发保盘冻结与恢复。

---

## 1. 单集群优先的分层计量与统计架构总览

系统默认在单集群内即可完成高精度、零外部依赖的计量与按规格统计闭环；当扩展至多集群联邦时，无缝叠加中心 PostgreSQL `metering_records` 长期归档与 `spec_prices` 持久化定价表：

```mermaid
graph LR
    subgraph "默认基线：单集群本地计量闭环 (modules/metering · 零外部数据库)"
        Truth["Pods (带计量 Finalizer) / Bound PVCs / SandboxClaims<br/>精确物理锁定区间: PodScheduled -> FinishedAt"]
        Collector["Leader-Elected Collector + 删除前刷盘钩子<br/>(零内存状态 · big.Rat 有理数精确积分)"]
        Outbox["UsageRecord CR (72h 本地账本 / Outbox)<br/>Open 单调递增 -> 跨整点封存 (Sealed) -> 72h 自动 GC"]
        StandaloneAPI["kp-hub --mode=standalone<br/>GET /v1/metering (单集群直接聚合/导出)"]
        Truth --> Collector --> Outbox --> StandaloneAPI
    end

    subgraph "可选多集群/商业化扩展：中心 kp-hub --mode=fleet (Single PostgreSQL)"
        SyncEngine["Sync Engine 结算器<br/>1. 运行态整点增量切片 (Hourly Ticker)<br/>2. 终态/取消/关机同事务原子尾结 + 5m 延迟 GC_CLEANUP<br/>3. 5m 反熵巡检 (交叉核验集群物理 Outbox)"]
        PG[("PostgreSQL metering_records<br/>PK: {workload_uid}_{window_start_unix}<br/>NUMERIC 定点数 · external_labels 透传")]
        QueryAPI["Google AIP 游标拉取接口<br/>GET /v1/tenants/{tenant}/meteringRecords"]
        SyncEngine --> PG --> QueryAPI
    end

    Truth -. "[多集群扩展] Informer Status 跃迁 (started_at / finished_at)" .-> SyncEngine
    Outbox -. "[多集群扩展] 物理核验 / 断网恢复对账" .-> SyncEngine
    StandaloneAPI --> Consumer["内部财务系统 / 第三方 SaaS / 渠道商计费中心"]
    QueryAPI --> Consumer
    Consumer -. "欠费/风控触发冻结 (:suspend / :resume)" .-> SyncEngine
```

---

## 2. 单集群核心采集引擎与四项工程不变量（`modules/metering`）

在单集群默认部署中，`modules/metering`（随 `charts/kp-cluster` 运行）直接观测本集群 Pod、Bound PVC 与 SandboxClaim 物理生命周期，通过 Leader-Elected Collector 生成按小时封存的 `UsageRecord`（`Open` → 跨整点 `Sealed` → 72 小时保留期满自动 GC 防止撑爆 `etcd`），并由同集群的 `kp-hub --mode=standalone` 经 `/v1/metering` 对外提供查询导出。

经深入审查计量代码（`modules/metering/controller/collector.go`、`meteringpack/metering.go`），集群内采集与多集群同步链路统一强制执行以下**四项零漏计、零错计不变量**：

### 2.1 【核心加固一】删除前强制结清钩子（Pre-Delete Flush Finalizer）

- **问题根因**：纯周期轮询（如 `5m` Tick）会导致运行时间 `< 5m` 的短任务或快启快停开发机在删除后 100% 蒸发漏计。
- **工程解**：
  1. `kubeutil.Pod` 为计费工作负载 Pod 附带轻量计量保护 Finalizer `metering.scclabs.dev/finalizer`（并监听 Pod `Update`/`Delete` 事件即时触发）；
  2. 当 Pod 进入 `Terminating` 或容器进入 `Terminated` 终态时，立即触发单对象增量结算，确认写入 `UsageRecord`（以及在多集群扩展下回传终态时间戳供 Hub 尾结）后再移除 Finalizer 放行 Pod 删除，实现任意秒级短任务 **100% 零漏计**。

### 2.2 【核心加固二】精确物理槽位锁定边界 $[t_{\text{lock}}, t_{\text{release}}]$（拒绝为排队买单）

- **起点 $t_{\text{lock}}$**：取 Pod `PodScheduled` Condition 变为 `True` 的精确时间戳（多集群扩展中映射回写至 `workloads.started_at`）——此时 Kubernetes Scheduler 已将物理节点的 GPU/CPU/内存槽位硬锁定给该租户；尚未调度上节点（`QUEUED` / `Pending`）期间物理占用严格为 `0`！
- **终点 $t_{\text{release}}$**：运行中取采样整点边界；一旦 Pod 进入终态（`PodSucceeded` / `PodFailed`）或全部主容器退出，终点严格封顶于 `max(containerStatuses[].state.terminated.finishedAt)`（物理进程归还资源的真实时刻）。

### 2.3 【核心加固三】同小时多次启停与容错多轮次独立累加

- 同一 `DevBox` 在单小时内多次 `:stop` / `:start` 或 `TrainJob` 容错重启产生多个 `attempt` Pod 时，集群内 `UsageRecord` 按 Pod UID 维度独立累计已结清切片（`settledSlices`）；在多集群扩展中，中心 `kp-hub` 每次 `:stop` 亦立即触发尾结并推进 `last_metered_at`，既保证重试采样严格幂等，又保证多次启停一秒不少算。

### 2.4 【核心加固四】全链路零 `float64` 精度损失与无截断分页

- 全仓统一使用 `math/big.Rat` 精确十进制运算（扩展至 PG 时对应 `NUMERIC(12, 2)` / `BIGINT usage_seconds` 存储，严禁 `strconv.ParseFloat` 浮点求和）；
- 彻底废弃内存 `List(Limit: 5000)` 截断模式，支持按时间窗与工作空间分页导出（启用 PG 扩展后由复合索引 `(tenant_id, created_at ASC, record_id ASC)` 支撑无上限游标拉取）。

---

## 3. 多集群扩展：中心 PostgreSQL 秒级计量与规格定价表（`--mode=fleet` / 可选 PG）

> **扩展激活条件**：当需要**跨多集群统一汇总计量流水**、**超越 72 小时长期留存**或持久化**规格定价配置（`spec_prices`）**时，可配置 `--database-url` 使用单套 PostgreSQL 承载主账本，同时将各集群本地 `UsageRecord` 作为物理核验与断网防丢 Outbox。

### 3.1 Append-Only 幂等原始计量表与规格参考定价表

与控制面共享**同一套 PostgreSQL**（不引入独立数仓或 Kafka，详见 [`hub-and-clients.md` §4](./hub-and-clients.md)）：

```sql
-- 原始物理计量流水表（供 Layer 3 公有云对接，严格不含 unit_price/amount/currency）
CREATE TABLE IF NOT EXISTS metering_records (
    record_id       VARCHAR(64) PRIMARY KEY,            -- 幂等键: {workload_uid}_{window_start_unix}
    tenant_id       VARCHAR(64),                        -- 归属租户
    workspace       VARCHAR(64) NOT NULL,
    cluster         VARCHAR(64) NOT NULL,
    workload_uid    VARCHAR(64) NOT NULL,
    workload_kind   VARCHAR(32) NOT NULL,
    instance_type   VARCHAR(64),                        -- 实例规格（如 gpu.h800.8x）
    resource_type   VARCHAR(64) NOT NULL,               -- 物理资源类型
    metric          VARCHAR(32) NOT NULL,               -- gpu-hour / cpu-hour / storage-gb-hour 等
    quantity        NUMERIC(20, 6) NOT NULL,            -- 精确十进制消耗量（严禁 float64）
    usage_seconds   BIGINT NOT NULL DEFAULT 0,          -- 窗口内精确运行秒数
    window_start    TIMESTAMPTZ NOT NULL,
    window_end      TIMESTAMPTZ NOT NULL,
    external_labels JSONB NOT NULL DEFAULT '{}',        -- 原样透传 Layer 3 order_id 等业务标签
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Hub 规格参考定价表（仅用于私有化使用情况统计与成本估算，不写入 metering_records）
CREATE TABLE IF NOT EXISTS spec_prices (
    id              VARCHAR(160) PRIMARY KEY,           -- [{resource_pool}:]{instance_type}:{metric}
    instance_type   VARCHAR(64) NOT NULL,               -- 具体规格名或 '*' 默认通配
    resource_pool   VARCHAR(64) NOT NULL DEFAULT '',    -- 可选资源池覆盖
    metric          VARCHAR(32) NOT NULL,               -- gpu-hour / cpu-hour / memory-gb-hour / storage-gb-hour / token-1k
    unit_price      NUMERIC(20, 6) NOT NULL,            -- 精确非负单价
    currency        VARCHAR(16) NOT NULL DEFAULT 'CNY',
    description     TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

### 3.2 双触发幂等切片与终态 `etcd` 卸载原子事务

1. **运行中整点增量切片（Hourly Slicer）**：
   - `kp-hub` 后台定时协程每小时扫描 `phase = 'RUNNING'` 的活跃工作负载，基于 `GREATEST(started_at, last_metered_at)` 生成上一整点窗口的 `metering_records`（主键 `{workload_uid}_{window_start_unix}` 配合 `ON CONFLICT DO NOTHING` 保证多副本天然幂等防重），并推进 `workloads.last_metered_at`，支撑第三方平台准实时扣费与欠费停机风控。
2. **终态 / 取消 / 关机同事务原子尾结**：
   - 当 Informer Watcher 监听到子集群 CRD 进入 `Succeeded` 或 `Failed` 时（或 Dispatcher 两阶段确认删除/停止用户取消或关机的负载时），在**同一个 PostgreSQL ACID 事务**内完成：
     1. 冻结 `phase` 终态，置 `is_active = FALSE`（实时释放队列配额，零死账），写入 `finished_at`；
     2. 依据 `GREATEST(started_at, last_metered_at)` 至 `finished_at` 的精确秒数写入最后一条尾部 `metering_records`；
     3. 对批处理终态任务置 `desired_state = 'GC_CLEANUP'`、`desired_gen = desired_gen + 1`、`next_sync_at = NOW() + INTERVAL '5 minutes'`，在保留 5 分钟日志排空窗口后自动清理子集群 CRD 释放 `etcd`，而账单与任务历史永久留存于 PostgreSQL。

---

## 4. 对外标准计量与规格定价接口契约（已实现）

> **实现要点**：
> - `UsageRecordSpec.ExternalLabels`（`apis/metering/v1alpha1`）由 `modules/metering` 在采集阶段从工作负载/Pod 注解自动透传写入集群本地 `UsageRecord` CR；
> - `hub/store` 中的 `metering_records` 表与 `MeteringRecord` 模型严格不含 `unitPrice`/`amount`/`currency`，确保面向 Layer 3 公有云对接的原始流水完全客观纯粹；
> - `hub/pricing.go` 提供的 `/v1/pricing` 与 `spec_prices` 仅用于计算 `GET /v1/metering` 中的使用情况统计与按规格估算费用（`byInstanceType`），匹配优先级固定为：`规格+资源池` > `规格` > `*+资源池` > `*`。

| 接口端点 | 适用模式 | 核心参数 | 工程特性 |
| :--- | :--- | :--- | :--- |
| `GET/POST /v1/pricing`、`GET/DELETE /v1/pricing/{id}`（兼容 `/api/v1/pricing*`） | **单集群 / 联邦通用** | `instanceType`、`resourcePool`（可选）、`metric`、`unitPrice`、`currency`、`description` | **规格参考定价管理**：任何已认证用户可读取；仅**超级管理员（`platform_admin`）**可创建、修改或删除。 |
| `GET /v1/metering`、`GET /v1/workspaces/{ws}/metering`（兼容 `/api/v1/...`） | **单集群 / 联邦通用** | `workspace`、`from`、`to` | **使用情况统计与成本估算**：以 `big.Rat` 精确求和并套用 Hub 规格定价，返回 `totals[]`、`byInstanceType[]`（规格/资源池/指标/用量/单价/估算费用）与 `clusters[]`。 |
| `GET /v1/metering/records`、`GET /v1/workspaces/{ws}/meteringRecords` | **单集群 / 联邦通用** | `startTime`、`endTime`、`cluster`、`workloadKind`、`pageSize`、`pageToken` | **纯物理流水游标导出（`MeteringPage`）**：严格不含价格/金额字段，附带 `instanceType` 与 `externalLabels`，专供 Layer 3 公有云商业计费系统消费。 |
| `GET /v1/tenants/{tenant}/meteringRecords` | **单集群 / 联邦通用** | `startTime`、`endTime`、`workspace`、`cluster`、`workloadKind`、`pageSize`、`pageToken` | 按租户维度游标增量拉取纯物理计量流水（超级管理员或对应租户管理员可访问），严格不含价格/金额字段。 |
| `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`） | **单集群 / 联邦通用** | `reason`（可选） | 工作空间级保盘冻结原语：写入 `kubeport.scclabs.dev/suspend-reason` 并将 `hard["pods"]` 收紧为 `0`，**完整保留持久化存储配额与用户数据**。 |
| `POST /v1/tenants/{tenant}:suspend` / `:resume` | **单集群 / 联邦通用** | `reason` | 租户级一键冻结止损：阻断该租户及下属空间新建任务，恢复后无损解冻。 |

> **内部接口边界说明**：无论单集群还是多集群模式，外部计费系统与第三方平台统一且仅通过 `kp-hub` 暴露的 REST 计量接口消费流水。集群本地的 `UsageRecord` CR 属于 KubePort 内部物理账本与反熵 Outbox，不对外提供原始 `kube-apiserver` 直连消费；集群侧 Outbox GC Reconciler 自动清理超过 72h 保留期的 `Sealed` 记录，确保集群 `etcd` 恒定维持低水位。

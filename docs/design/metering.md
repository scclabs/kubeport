# 资源计量与秒级账单切片架构设计（`modules/metering` & `kp-hub` PostgreSQL 计量底座）

- **子集群 API Group / Version**：`metering.scclabs.dev/v1alpha1`
- **中心控制面持久化表**：PostgreSQL `metering_records`（Append-Only 幂等切片表）
- **职责边界（只做计量，不做计价）**：全链路仅按精确秒级时长输出**不可篡改的客观物理消耗事实（`GPU 型号 × 卡数 × 秒数` / 存储容量）**并原样透传第三方 `external_labels`；**绝不内置套餐捆绑、阶梯定价、算力券或余额扣款等商业计价逻辑**。各第三方 SaaS / 渠道分销平台拉取流水后按自身商业策略计价扣费，判定欠费或违规时可调用 `POST /v1/tenants/{tenant}:suspend` 触发底层基础设施一键冻结停机。

---

## 1. 双层协同计量架构总览

系统以**中心 PostgreSQL `metering_records` 事务结算**作为唯一对外计量主账本（支撑多租户直客与 B2B2B 渠道分销的毫秒级游标拉取），同时在算力子集群内部保留 **`modules/metering` 物理 Pod 级 `UsageRecord` 72h Outbox** 作为内部物理核验事实源与断网防丢缓冲（不对外提供直接消费对接）：

```mermaid
graph LR
    subgraph "算力集群本地 (Spoke 内部物理观测与断网防丢层)"
        Truth["Pods (带计量 Finalizer) / Bound PVCs / SandboxClaims<br/>精确物理锁定区间: PodScheduled -> FinishedAt"]
        Collector["Leader-Elected Collector + 删除前刷盘钩子<br/>(零内存状态 · 有理数精确积分)"]
        Outbox["UsageRecord CR (72h 本地 Outbox)<br/>Open 单调递增 -> 跨整点封存 (Sealed) -> 定时 GC"]
        Truth --> Collector --> Outbox
    end

    subgraph "中心 kp-hub 唯一事实底座 (Single PostgreSQL)"
        SyncEngine["Sync Engine 结算器<br/>1. 运行态整点增量切片 (Hourly Ticker)<br/>2. 终态/取消/关机同事务原子尾结 + 5m 延迟 GC_CLEANUP<br/>3. 5m 反熵巡检 (交叉核验 Spoke 状态与物理 Outbox)"]
        PG[("PostgreSQL metering_records<br/>PK: {workload_uid}_{window_start_unix}<br/>NUMERIC 定点数 · external_labels 透传")]
        QueryAPI["Google AIP 游标拉取接口<br/>GET /v1/tenants/{tenant}/meteringRecords"]
        SyncEngine --> PG --> QueryAPI
    end

    Truth -. "Informer Status 跃迁 (started_at / finished_at)" .-> SyncEngine
    Outbox -. "物理核验 / 断网恢复对账" .-> SyncEngine
    QueryAPI --> ThirdParty["第三方 SaaS / 算力渠道商计费中心"]
    ThirdParty -. "欠费/风控触发 :suspend / :resume" .-> SyncEngine
```

---

## 2. 中心 PostgreSQL 秒级计量模型与双触发结算闭环

### 2.1 Append-Only 幂等计量表结构

与控制面共享**同一套 PostgreSQL**（不引入独立数仓或 Kafka，详见 [`hub-and-clients.md` §4](./hub-and-clients.md)）：

```sql
CREATE TABLE metering_records (
    record_id            VARCHAR(64) PRIMARY KEY,       -- 幂等键: {workload_uid}_{window_start_unix}
    tenant_id            VARCHAR(36) NOT NULL,          -- 归属租户 (直客或渠道子租户)
    parent_tenant_id     VARCHAR(36),                   -- 渠道商父租户 ID (B2B2B 分销汇总用)
    workspace_id         VARCHAR(36) NOT NULL,
    cluster_id           VARCHAR(36) NOT NULL,
    workload_uid         VARCHAR(48) NOT NULL,
    workload_kind        VARCHAR(24) NOT NULL,
    resource_type        VARCHAR(32) NOT NULL,          -- 如 NVIDIA_H100_80GB / STORAGE_LUSTRE_GIB
    quantity             NUMERIC(12, 2) NOT NULL,       -- 卡数或容量 (定点数，严禁 float64)
    usage_seconds        BIGINT NOT NULL,               -- 窗口内精确运行秒数
    window_start         TIMESTAMPTZ NOT NULL,
    window_end           TIMESTAMPTZ NOT NULL,
    external_labels      JSONB NOT NULL DEFAULT '{}',   -- 原样透传 subTenantId / orderId 等业务标签
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_metering_tenant_cursor ON metering_records (tenant_id, created_at ASC, record_id ASC);
```

### 2.2 双触发幂等切片与终态 `etcd` 卸载原子事务

1. **运行中整点增量切片（Hourly Slicer）**：
   - `kp-hub` 后台定时协程每小时扫描 `phase = 'RUNNING'` 的活跃工作负载，基于 `GREATEST(started_at, last_metered_at)` 生成上一整点窗口的 `metering_records`（主键 `{workload_uid}_{window_start_unix}` 配合 `ON CONFLICT DO NOTHING` 保证多副本天然幂等防重），并推进 `workloads.last_metered_at`，支撑第三方平台准实时扣费与欠费停机风控。
2. **终态 / 取消 / 关机同事务原子尾结**：
   - 当 Informer Watcher 监听到子集群 CRD 进入 `Succeeded` 或 `Failed` 时（或 Dispatcher 两阶段确认删除/停止用户取消或关机的负载时），在**同一个 PostgreSQL ACID 事务**内完成：
     1. 冻结 `phase` 终态，置 `is_active = FALSE`（实时释放队列配额，零死账），写入 `finished_at`；
     2. 依据 `GREATEST(started_at, last_metered_at)` 至 `finished_at` 的精确秒数写入最后一条尾部 `metering_records`；
     3. 对批处理终态任务置 `desired_state = 'GC_CLEANUP'`、`desired_gen = desired_gen + 1`、`next_sync_at = NOW() + INTERVAL '5 minutes'`，在保留 5 分钟日志排空窗口后自动清理子集群 CRD 释放 `etcd`，而账单与任务历史永久留存于 PostgreSQL。

---

## 3. 子集群物理采集与四项核心工程加固（`modules/metering`）

经深入审查子集群计量代码（`modules/metering/controller/collector.go`、`meteringpack/metering.go`），在子集群侧与中心同步链路中强制执行以下**四项零漏计、零错计不变量**：

### 3.1 【核心加固一】删除前强制结清钩子（Pre-Delete Flush Finalizer）

- **问题根因**：纯周期轮询（如 `5m` Tick）会导致运行时间 `< 5m` 的短任务或快启快停开发机在删除后 100% 蒸发漏计。
- **工程解**：
  1. `kubeutil.Pod` 为计费工作负载 Pod 附带轻量计量保护 Finalizer `metering.scclabs.dev/finalizer`（并监听 Pod `Update`/`Delete` 事件即时触发）；
  2. 当 Pod 进入 `Terminating` 或容器进入 `Terminated` 终态时，立即触发单对象增量结算，确认写入 `UsageRecord`（或回传终态时间戳供 Hub 尾结）后再移除 Finalizer 放行 Pod 删除，实现任意秒级短任务 **100% 零漏计**。

### 3.2 【核心加固二】精确物理槽位锁定边界 $[t_{\text{lock}}, t_{\text{release}}]$（拒绝为排队买单）

- **起点 $t_{\text{lock}}$**：取 Pod `PodScheduled` Condition 变为 `True` 的精确时间戳（映射回写至 `workloads.started_at`）——此时 Kubernetes Scheduler 已将物理节点的 GPU/CPU/内存槽位硬锁定给该租户；尚未调度上节点（`QUEUED` / `Pending`）期间物理占用严格为 `0`！
- **终点 $t_{\text{release}}$**：运行中取采样整点边界；一旦 Pod 进入终态（`PodSucceeded` / `PodFailed`）或全部主容器退出，终点严格封顶于 `max(containerStatuses[].state.terminated.finishedAt)`（物理进程归还资源的真实时刻）。

### 3.3 【核心加固三】同小时多次启停与容错多轮次独立累加

- 同一 `DevBox` 在单小时内多次 `:stop` / `:start` 或 `TrainJob` 容错重启产生多个 `attempt` Pod 时，子集群 `UsageRecord` 按 Pod UID 维度独立累计已结清切片（`settledSlices`），中心 `kp-hub` 每次 `:stop` 立即触发尾结并推进 `last_metered_at`，既保证重试采样严格幂等，又保证多次启停一秒不少算。

### 3.4 【核心加固四】全链路零 `float64` 精度损失与无截断游标分页

- 全仓统一使用 `math/big.Rat` 精确十进制运算与 PostgreSQL `NUMERIC(12, 2)` / `BIGINT usage_seconds` 存储（严禁 `strconv.ParseFloat` 浮点求和）；
- 彻底废弃内存 `List(Limit: 5000)` 截断模式，统一由 PostgreSQL 复合索引 `(tenant_id, created_at ASC, record_id ASC)` 支撑无上限游标分页导出。

---

## 4. 面向第三方平台的标准计量接口契约

| 接口端点 | 核心参数 | 工程特性 |
| :--- | :--- | :--- |
| `GET /v1/tenants/{tenant}/meteringRecords` | `startTime`、`endTime`、`workspace`、`cluster`、`workloadKind`、`pageSize`、`pageToken` | 基于 `(tenant_id, created_at ASC, record_id ASC)` 复合索引游标增量拉取幂等秒级切片，原样透传 `externalLabels`，供第三方计费系统逐笔核对入账；渠道商（`WHOLESALE`）可按 `parent_tenant_id` 汇总全部下游 `SUB_TENANT` 消耗。 |
| `POST /v1/tenants/{tenant}:suspend` | `reason` | 第三方计费系统判定欠费或风控违约后调用：实时阻断新任务提交，并由 Sync Engine 异步下发存量开发机与推理服务停机指令，止损算力消耗。 |
| `POST /v1/tenants/{tenant}:resume` | — | 充值解冻后一键恢复租户提交与服务能力。 |

> **内部接口边界说明**：外部计费系统与第三方平台统一且仅通过上表 `kp-hub` `/v1/tenants/{tenant}/meteringRecords` 游标接口消费计量流水。算力子集群本地的 `UsageRecord` 72h Outbox CR 属于 KubePort 内部物理核验与反熵缓冲层，不对外提供直连消费接口；集群侧 Outbox GC Reconciler 自动清理超过 72h 保留期的 `Sealed` 记录，确保子集群 `etcd` 恒定维持低水位。

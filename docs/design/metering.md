# 资源计量模块与归档查询库架构设计（`modules/metering` & `kp-hub` 计量存储层）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`
- **前身子项目来源与重构定位**：针对合仓前规划清单中明确标注**“计量系统（需要重新设计）：`wutz/kubemeter`”**，结合物理资源—时间积分原语与大规模多集群账务查询性能约束，设计**“算力集群本地无状态 `UsageRecord` Outbox 防丢采集 + 中心关系型/分析型数据库异步归档与毫秒级聚合”**的双层架构
- **组件分工**：算力集群侧 `modules/metering`（随 `kp-operator-core` 运行）负责断网自治采集；中心 `kp-hub` 计量归档与查询模块对接 PostgreSQL / ClickHouse，向第三方业务平台提供高性能计量查询 API。

## 1. 第一性原理审视：为什么必须同时重构“采集准确性”与“存储查询引擎”？

### 1.1 采集侧：淘汰原监控抓取式方案（`kubemeter` 旧模式）

1. **用 Kubernetes 权威生命周期元数据取代易失监控序列**：按分配量计量的物理真相（Pod 就绪/终止时刻、PVC 绑定容量、沙箱租约起止时间）原本就持久化在集群资源元数据中，完全无需依赖外部 Prometheus / `metrics-server`（消除监控抖动丢点导致的漏计）。
2. **用确定性整点切窗取代有状态内存累加器**：内存中维护游标在进程重启或切主时极易重计或漏计；按 UTC 自然整点切分固定窗口并做确定性对象命名，可天然实现无状态崩溃自愈。
3. **用任意精度有理数（`math/big.Rat`）取代 `float64`**：彻底杜绝二进制浮点累加精度漂移。

### 1.2 存储与查询侧：为什么不能长期把 `UsageRecord` 留在 etcd 中直接供第三方查询？

如果将所有历史 `UsageRecord` CR 永久保存在算力集群 etcd 中，并由调用方通过 Kubernetes `List` 接口（如早期原型 `hub/metering.go` 中的 `List(Limit: 5000)`）现场拉取汇总，在生产规模下会触碰刚性物理上限：
- **容量与分页截断瓶颈**：以单集群 500 个并发工作负载 × 3 个计量维度 × 24 小时 × 30 天计算，**单月即产生 108 万条 `UsageRecord` 对象**，数月内就会逼近 Kubernetes etcd 默认 8 GiB 存储上限并拖慢整个集群控制面。
- **缺乏多维索引与聚合算子**：第三方账务与运营系统高频需要“按时间区间 + 租户 + 创建人 + 资源池 + 实例规格 + 工作负载类型”执行 `SUM / GROUP BY` 与游标分页，这正是关系型/列式数据库（PostgreSQL / ClickHouse）的原生强项，而 etcd 只能做无索引全表扫描。

### 1.3 机制与商业策略的严格边界

无论在集群 Operator 层还是在 `kp-hub` 计量数据库层，平台始终坚守**“只产出客观物理用量事实与可选基准成本，绝不耦合商业产品策略”**：数据库仅存储不可变的资源消耗流水，不建立账户余额表、赠送免费额度表、套餐折扣表或欠费停机逻辑，第三方业务平台通过 `kp-hub` API 拉取干净的聚合数据后在自有账务系统中完成商业结算。

## 2. 双层协同架构：集群本地 Outbox 缓冲 + 中心数据库归档与 GC

```mermaid
graph LR
    subgraph "算力集群本地 (100% 断网防丢自治层)"
        Truth["Pods / Bound PVCs / SandboxClaims<br/>(workspace + workload-kind 契约标签)"]
        Collector["Leader-Elected Collector<br/>(零内存状态 · UTC 1h 窗口积分)"]
        Outbox["UsageRecord CR (etcd 本地 Outbox 缓冲)<br/>Open 窗口单调递增 -> 跨整点永久封存 (Sealed)"]
        GC["TTL Reconciler<br/>(仅清理已确认落库且超过 72h 的 Sealed CR)"]
        Truth --> Collector --> Outbox
        GC -.保持 etcd 恒定低水位.-> Outbox
    end

    subgraph "中心 kp-hub 计量同步与高速读平面"
        Ingestor["Metering Ingestor<br/>(拉取各集群 Sealed 记录 · 唯一键幂等 Upsert)"]
        DB[("PostgreSQL / ClickHouse<br/>usage_records 分区索引表")]
        QueryAPI["kp-hub 计量查询 API<br/>(/api/v1/metering/* 多维聚合与分页)"]
        Ingestor -->|批量幂等写入并回写归档游标| DB
        DB --> QueryAPI
    end

    Outbox == "Direct 或 mTLS Tunnel 增量拉取" ==> Ingestor
    QueryAPI --> ThirdParty["第三方业务计费系统 / 运营控制台 / kpctl"]
```

### 2.1 算力集群侧：UTC 整点时间窗积分与封存（`modules/metering`）

对分配量为 $C$、有效占用区间为 $[t_{\text{begin}}, t_{\text{end}}]$ 的物理资源，其在 UTC 整点窗口 $W_k = [T_k, T_k + 1\text{h})$ 内的消耗量为：

$$Q(W_k) = C \times \frac{\max\big(0,\ \min(t_{\text{end}}, T_k + 1\text{h}) - \max(t_{\text{begin}}, T_k)\big)}{1\text{h}}$$

1. **五元组确定性命名**：对象名由 `(cluster, workloadKind, workloadName, metric, windowStart)` 唯一生成（`meteringpack.RecordNameForCluster`），任意重复执行均收敛至同一对象。
2. **Open 单调递增与跨界封存（Sealed）**：窗口未结束时通过 `meteringpack.AtLeast` 保证只增不减；一旦当前时刻越过 `T_k + 1h`，立即将 `spec.windowEnd` 钉死在整点边界完成永久封存。
3. **全平台六个客观物理计量维度**：
   - `gpu-hour`（加速卡时）、`cpu-hour`（CPU 核时）、`storage-gib-hour`（绑定块盘与并行卷容量时）、`sandbox-second`（安全沙箱持有秒数）、`registry-gib`（镜像仓库物理占用水位）、`object-gib`（托管对象存储水位）。
4. **存活自检信标（`MeteringCollecting`）**：每轮扫描结束主动刷新 `Workspace.status.conditions` 心跳时间戳，防止静默停采。

### 2.2 中心同步与数据库归档层（Transactional Outbox + GC 闭环）

1. **断网零丢失保证**：当中心 `kp-hub` 升级维护或跨机房网络中断时，各算力集群的 `Collector` 照常在本地 etcd 中生成并封存每个小时的 `UsageRecord` CR。网络恢复后，`kp-hub` 的 `Metering Ingestor` 按增量游标拉取全部未归档的 `Sealed` 记录（**尚未封存的当前小时 Open 窗口仅作实时预览，封存后正式归档入库**）。
2. **数据库唯一键幂等去重**：关系型/分析型表 `usage_records` 以 `(cluster, record_name)`（或等价的 `(cluster, workspace, workload_kind, workload_name, metric, window_start)`）作为主键/唯一约束执行批量 `ON CONFLICT DO NOTHING / DO UPDATE`，即便同步协程重试千次也绝不产生重复流水；数值列采用 `NUMERIC(24, 6)` 高精度定点数存储，与 `math/big.Rat` 保持零精度损失。
3. **确认落库后的集群 etcd 定期回收（GC）**：仅当某条 `UsageRecord` 已处于 `Sealed` 态、已被中心数据库确认持久化（或通过集群同步位点水位确认）且距离 `windowEnd` 超过保留期（默认 `72 小时`）时，算力集群本地 GC 控制器才将其从 etcd 删除，使单集群 etcd 中的 `UsageRecord` 数量永久恒定在数千条以内。
   > *注：对于不部署 `kp-hub` 的极少数纯底层 Operator 集成团队，可自行编写轻量消费者拉取该 72 小时 Outbox 缓冲写入自有数仓，逻辑完全同构。*

## 3. 面向第三方平台的 `kp-hub` 计量查询接口设计

第三方业务系统无需触碰任何集群 KubeConfig，直接调用 `kp-hub` 提供的标准计量接口（同时支持 REST 与 ConnectRPC）：

| 接口路径 | 核心查询与过滤参数 | 用途说明 |
| :--- | :--- | :--- |
| `GET /api/v1/metering/summary` | `workspace`、`cluster`、`from`、`to`、`groupBy`（支持 `workspace,cluster,resourcePool,instanceType,workloadKind,metric,day/hour` 组合） | **多维账单聚合接口**：由底层数据库索引毫秒级返回按租户、集群、资源池、规格或天/小时分组的精确消耗总量 |
| `GET /api/v1/metering/records` | `workspace`、`cluster`、`workloadKind`、`workloadName`、`metric`、`from`、`to`、`pageSize`、`pageToken` | **原子流水明细与对账导出接口**：支持游标分页拉取原始小时级封存记录，支撑第三方计费系统逐笔对账与审计溯源 |
| `GET /api/v1/metering/realtime` | `workspace`、`cluster` | **当前未封存整点窗口预览**：合并数据库已封存总额与当前正在进行的 Open 小时窗口实时增量 |

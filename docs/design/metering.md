# 资源计量模块与归档查询库架构设计（`modules/metering` & `kp-hub` 计量存储层）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`
- **前身子项目来源与重构定位**：针对合仓前规划清单中**“计量系统（需要重新设计）：`wutz/kubemeter`”**，基于物理资源—时间积分原语与大规模数据库查询要求，构建**“算力集群无状态防丢 Outbox 采集 + 中心 PostgreSQL/ClickHouse 异步归档与毫秒级多维聚合”**架构
- **职责边界**：全链路仅输出**不可篡改的客观物理消耗事实与可选线性基准成本**，绝不耦合免费额度、赠送券、套餐折扣或余额停机等商业产品侧逻辑。

## 1. 双层协同架构总览

```mermaid
graph LR
    subgraph "算力集群本地 (100% 断网防丢自治层)"
        Truth["Pods (带计量 Finalizer) / Bound PVCs / SandboxClaims"]
        Collector["Leader-Elected Collector + 删除前刷盘钩子<br/>(零内存状态 · UTC 1h 窗口精确有理数积分)"]
        Outbox["UsageRecord CR (租户命名空间本地 Outbox)<br/>Open 单调递增 -> 跨整点永久封存 (Sealed)"]
        GC["Outbox GC Reconciler<br/>(仅清理已确认归档入库且超过 72h 的 Sealed CR)"]
        Truth --> Collector --> Outbox
        GC -.维持 etcd 恒定低水位.-> Outbox
    end

    subgraph "中心 kp-hub 计量同步与高速读平面"
        Ingestor["Metering Ingestor<br/>(增量拉取 Sealed 记录 · 唯一键幂等 Upsert)"]
        DB[("PostgreSQL / ClickHouse<br/>NUMERIC(24,6) 精确分区表")]
        QueryAPI["kp-hub 计量查询 API<br/>(/api/v1/metering/* 亚秒级聚合与游标对账)"]
        Ingestor --> DB --> QueryAPI
    end

    Outbox == "Direct / mTLS Tunnel 增量同步" ==> Ingestor
    QueryAPI --> ThirdParty["第三方计费中心 / 运营控制台 / kpctl"]
```

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经深入审查现有计量代码（`modules/metering/controller/collector.go`、`meteringpack/metering.go` 与 `hub/metering.go`），识别并修复以下**四项会导致漏计、错计、命名碰撞或精度丢失的核心缺陷**：

### 2.1 【重大改进一】消除“短生命周期 Pod 删除后 `< 5m` 采样盲区 100% 漏计”缺陷

- **原代码缺陷诊断**：现有 `Collector` 默认每 `5m` 轮询一次集群活跃 Pod 列表。一旦用户启动一台 8 卡开发机或短压测任务运行了 4 分钟便执行 `stop` 或删除，工作负载控制器立即调用 `Delete(pod)` 将 Pod 从 APIServer 彻底移除——等到下一轮 `5m` Tick 到来时，该 Pod 早已不存在于集群中，造成这 4 分钟的 8 卡消耗**完全蒸发漏计**！
- **改进后的「删除前强制结清钩子（Pre-Delete Flush Finalizer）」**：
  1. `kubeutil.Pod` 为所有计费工作负载 Pod 自动附带轻量计量保护 Finalizer `metering.scclabs.dev/finalizer`（或由 `Collector` 同时注册针对计费 Pod `Delete` / `Update` 事件的即时 Event-Driven Reconcile）；
  2. 当 Pod 进入 `Terminating`（`deletionTimestamp != nil`）或容器进入 `Terminated` 终态时，立即触发单对象增量结算：精确读取其真实物理释放时刻更新当前 UTC 整点窗口的 `UsageRecord`（通过 `AtLeast` 合并累加同窗口历史值），**确认 `UsageRecord` 写入 etcd 成功后立即移除 Finalizer 放行 Pod 删除**，实现任意秒级短任务 100% 零漏计！

### 2.2 【重大改进二】修正物理算力计量的精确起止时间边界（拒绝为“排队与拉镜像前”买单）

- **原设计模糊点**：若简单取 `pod.CreationTimestamp` 作为计量起点，会把任务在队列中 `Pending` 等卡的数小时也算进 GPU 卡时；若简单在容器运行中取 `pod.Status.StartTime`，对于已被终止但尚未销毁的失败容器又会把退出后的僵尸停留时间多算进去。
- **改进后的物理槽位锁定区间定义 $[t_{\text{lock}}, t_{\text{release}}]$**：
  - **起点 $t_{\text{lock}}$**：取 Pod `PodScheduled` Condition 变为 `True` 的精确时间戳（此时 Kubernetes Scheduler 已将该物理节点的 GPU/CPU/内存槽位硬锁定给该租户，其他任何人无法再使用这几张卡）；若尚未调度上节点（`Pending`），物理占用严格为 `0`！
  - **终点 $t_{\text{release}}$**：若容器仍在运行，取当前采样时刻 `now`；一旦 Pod 进入终态（`PodSucceeded` / `PodFailed`）或全部主容器退出，终点严格封顶于 `max(containerStatuses[].state.terminated.finishedAt)`（物理进程退出归还资源的真实时刻）。

### 2.3 【重大改进三】修复跨租户同名负载在同一整点窗口的 `UsageRecord` 命名与叠加语义

- **原代码隐患**：当同一租户在同一个小时内先后运行、停止再重新启动同一台 `DevBox`（同名 Pod 重建，`startTime` 重置为新 Pod 启动时刻）时，若仅用最新单个 Pod 的 `[newStartTime, now]` 覆盖计算当前小时窗口，会因 `AtLeast` 守卫吞掉重启后前几分钟的新增时长（例如前半小时跑了 20 分钟，停机后第 40 分钟重开跑了 10 分钟，单看新 Pod 只有 10 分钟 `< 20`，后 10 分钟被静默丢弃）！
- **改进后的 UID 级原子记录或累积已结清偏移量（`closedSeconds`）机制**：
  - 在 `UsageRecord` 的对象标识中纳入底层载体短哈希（或维护 `status.settledSlices: map[podUID]duration`），同一整点小时内同名 `DevBox` 多次启停或 `TrainJob` 容错重启多个 `attempt` 的多个 Pod 实例独立精确累加，既保证单 Pod 重试采样严格幂等，又保证多次启停一秒不少算！

### 2.4 【重大改进四】彻底清除汇总层的 `float64` 浮点加法与全表扫描截断

- **原代码缺陷诊断**：`hub/metering.go` 中的 `addDecimal` 使用了 `strconv.ParseFloat(a, 64)` 做浮点数求和，且 `List(Limit: 5000)` 在超过 5000 条记录时静默截断漏账。
- **改进规范**：
  1. 抽取统一的十进制高精度加法函数 `meteringpack.AddDecimal(a, b string)`（底层基于 `math/big.Rat`）供全仓共用，数据库侧统一使用 `NUMERIC(24, 6)` 定点数列执行 `SUM()`，全链路零 `float64` 转换；
  2. 中心 `kp-hub` `Metering Ingestor` 基于 `Continue` 分页令牌与 `ResourceVersion` Watch 增量同步所有已封存（`Sealed`）记录至 PostgreSQL / ClickHouse（按 `(cluster, namespace, record_name)` 唯一键幂等 Upsert），同步确认后集群侧自动回收超过 `72 小时` 的历史 CR。

## 3. 面向第三方平台的 `kp-hub` 计量查询契约

| 接口端点 | 核心参数 | 工程特性 |
| :--- | :--- | :--- |
| `GET /api/v1/metering/summary` | `workspace`、`cluster`、`from`、`to`、`groupBy`（`workspace,cluster,resourcePool,instanceType,workloadKind,metric,day,hour`） | 命中数据库复合索引，毫秒级返回任意时间跨度的精确十进制聚合结果 |
| `GET /api/v1/metering/records` | `workspace`、`cluster`、`workloadKind`、`metric`、`from`、`to`、`pageSize`、`pageToken` | 游标分页导出已封存原子流水，供外部商业计费系统逐笔核对入账 |
| `GET /api/v1/metering/realtime` | `workspace`、`cluster` | 合并数据库已封存历史总额 + 算力集群当前未封存小时窗口的实时增量 |

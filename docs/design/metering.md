# 资源计量与按规格定价统计架构设计（`modules/metering` & `kp-apiserver`）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`（`modules/metering` 物理 Pod/PVC 级 `UsageRecord` 72h 本地账本与 `BillingRule`，由无状态单集群 `kp-apiserver` 经 `GET /v1/metering` 与 `GET /v1/metering/records` 对外暴露，**零外部数据库依赖**）
- **职责边界（统计定价与公有云纯物理流水双轨隔离）**：
  - **私有化使用情况统计**：`kp-apiserver` 内置轻量化内存**按规格参考定价管理（`/v1/pricing`）**，按优先级（`规格+资源池` > `规格` > `*+资源池` > `*`）在 `GET /v1/metering` 与 `GET /v1/workspaces/{ws}/metering` 中以 `math/big.Rat` 精确计算按实例规格分组的消耗与估算费用（`byInstanceType`），供私有化管理员做内部用量统计与成本核算；
  - **Layer 3 公有云纯物理流水**：原始物理计量 Outbox 接口（`/v1/metering/records`、`/v1/workspaces/{ws}/meteringRecords`）**严格不含 `unitPrice`/`amount`/`currency`**，仅输出不可篡改的客观物理消耗事实并原样透传 `instanceType` 与业务 `externalLabels`，绝不内置钱包、充值、优惠券、阶梯折扣或发票等商业计费系统；上层公有云判定欠费或违规时，可调用 `POST /v1/workspaces/{ws}:suspend` 触发保盘冻结与恢复。

---

## 1. 单集群物理计量与按规格统计架构总览

```mermaid
graph LR
    Truth["Pods (带计量 Finalizer) / Bound PVCs / SandboxClaims<br/>精确物理锁定区间: PodScheduled -> FinishedAt"]
    Collector["Leader-Elected Collector + 删除前刷盘钩子<br/>(零内存状态 · big.Rat 有理数精确积分)"]
    Outbox["UsageRecord CR (72h 本地账本 / Outbox)<br/>Open 单调递增 -> 跨整点封存 (Sealed) -> 72h 自动 GC"]
    APIGW["无状态 kp-apiserver<br/>GET /v1/metering & /v1/metering/records"]
    Consumer["内部财务系统 / 上层商业平台计费中心"]

    Truth --> Collector --> Outbox --> APIGW --> Consumer
    Consumer -. "欠费/风控触发工作空间冻结 (:suspend / :unsuspend)" .-> APIGW
```

---

## 2. 核心采集引擎与四项工程不变量（`modules/metering`）

`modules/metering`（随 `charts/kp-cluster` 运行）直接观测本集群 Pod、Bound PVC 与 SandboxClaim 物理生命周期，通过 Leader-Elected Collector 生成按小时封存的 `UsageRecord`（`Open` → 跨整点 `Sealed` → 72 小时保留期满自动 GC 防止撑爆 `etcd`），并由同集群的无状态 `kp-apiserver` 对外提供查询与游标分页导出。

集群内采集与导出链路强制执行以下**四项零漏计、零错计不变量**：

### 2.1 【核心加固一】删除前强制结清钩子（Pre-Delete Flush Finalizer）

- **问题根因**：纯周期轮询（如 `5m` Tick）会导致运行时间 `< 5m` 的短任务或快启快停开发机在删除后 100% 蒸发漏计。
- **工程解**：
  1. `kubeutil.Pod` 为计费工作负载 Pod 附带轻量计量保护 Finalizer `metering.scclabs.dev/finalizer`（并监听 Pod `Update`/`Delete` 事件即时触发）；
  2. 当 Pod 进入 `Terminating` 或容器进入 `Terminated` 终态时，立即触发单对象增量结算，确认写入 `UsageRecord` 后再移除 Finalizer 放行 Pod 删除，实现任意秒级短任务 **100% 零漏计**。

### 2.2 【核心加固二】精确物理槽位锁定边界 $[t_{\text{lock}}, t_{\text{release}}]$（拒绝为排队买单）

- **起点 $t_{\text{lock}}$**：取 Pod `PodScheduled` Condition 变为 `True` 的精确时间戳——此时 Kubernetes Scheduler 已将物理节点的 GPU/CPU/内存槽位硬锁定给该工作空间；尚未调度上节点（`QUEUED` / `Pending`）期间物理占用严格为 `0`！
- **终点 $t_{\text{release}}$**：运行中取采样整点边界；一旦 Pod 进入终态（`PodSucceeded` / `PodFailed`）或全部主容器退出，终点严格封顶于 `max(containerStatuses[].state.terminated.finishedAt)`（物理进程归还资源的真实时刻）。

### 2.3 【核心加固三】同小时多次启停与容错多轮次独立累加

- 同一 `DevBox` 在单小时内多次 `:stop` / `:start` 或 `TrainJob` 容错重启产生多个 `attempt` Pod 时，`UsageRecord` 按 Pod UID 维度独立累计已结清切片（`settledSlices`），既保证重试采样严格幂等，又保证多次启停一秒不少算。

### 2.4 【核心加固四】全链路零 `float64` 精度损失与无截断分页

- 全仓统一使用 `math/big.Rat` 精确十进制运算，严禁 `strconv.ParseFloat` 浮点求和；
- 废弃内存硬截断模式，支持按时间窗与工作空间游标分页导出。

---

## 3. 对外标准计量与规格定价接口契约（已实现）

> **实现要点**：
> - `UsageRecordSpec.ExternalLabels`（`apis/metering/v1alpha1`）由 `modules/metering` 在采集阶段从工作负载/Pod 注解自动透传写入集群本地 `UsageRecord` CR；
> - `kp-apiserver` 返回的 `MeteringRecord` 模型严格不含 `unitPrice`/`amount`/`currency`，确保面向 Layer 3 公有云对接的原始流水完全客观纯粹，并附带 `instanceType` 与 `externalLabels`；
> - `apiserver/pricing.go` 提供的 `/v1/pricing`（零外置 DB 内存存储）仅用于计算 `GET /v1/metering` 中的使用情况统计与按规格估算费用（`byInstanceType`），匹配优先级固定为：`规格+资源池` > `规格` > `*+资源池` > `*`。

| 接口端点 | 核心参数 | 工程特性 |
| :--- | :--- | :--- |
| `GET/POST /v1/pricing`、`GET/DELETE /v1/pricing/{id}`（兼容 `/api/v1/pricing*`） | `instanceType`、`resourcePool`（可选）、`metric`、`unitPrice`、`currency`、`description` | **规格参考定价管理**：任何已认证用户可读取；仅**平台管理员（`platform_admin`）**可创建、修改或删除。 |
| `GET /v1/metering`、`GET /v1/workspaces/{ws}/metering`（兼容 `/api/v1/...`） | `workspace`、`from`、`to` | **使用情况统计与成本估算**：直接聚合集群本地 `UsageRecord`（`big.Rat` 精确求和）并套用 `kp-apiserver` 规格定价，返回 `totals[]`、`byInstanceType[]`（规格/资源池/指标/用量/单价/估算费用）与 `clusters[]`。 |
| `GET /v1/metering/records`、`GET /v1/workspaces/{ws}/meteringRecords` | `from`、`to`、`metric`、`page_size`、`page_token` | **纯物理流水游标导出（`MeteringPage`）**：严格不含价格/金额字段，附带 `instanceType` 与 `externalLabels`，专供 Layer 3 公有云商业计费系统消费。 |
| `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`） | `reason`（可选） | 工作空间级保盘冻结原语：写入 `kubeport.scclabs.dev/suspend-reason` 并在 `pkg/tenancy` 强制将 `hard["pods"]` 收紧为 `0`，**完整保留持久化存储配额与用户数据**。 |

> **内部接口边界说明**：外部计费系统与第三方平台统一且仅通过 `kp-apiserver` 暴露的 REST 计量接口消费流水。集群本地的 `UsageRecord` CR 属于 KubePort 内部物理账本与 Outbox，不对外提供原始 `kube-apiserver` 直连消费；集群侧 Outbox GC Reconciler 自动清理超过 72h 保留期的 `Sealed` 记录，确保集群 `etcd` 恒定维持低水位。

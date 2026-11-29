# 资源计量架构设计（`modules/metering` & `kp-apiserver`）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`（仅包含单一不可变 **`UsageRecord`** + `UsageRecordStatus`；`modules/metering` 采集 Pods / Bound PVCs / `SandboxClaim` / 专属 `HTTPGateway` 与 `SSHGateway` 生成纯物理消耗流水，由无状态单集群 `kp-apiserver` 经 `GET /v1/metering` 与 `GET /v1/metering/records` 对外暴露，**零外部数据库、零商业定价依赖**）
- **职责边界（单集群纯物理事实 vs 上层商业评级扣费）**：
  - **单集群底座极简契约**：`UsageRecord`、`GET /v1/metering` 与 `GET /v1/metering/records` **严格不含 `unitPrice`/`amount`/`currency` 价格或货币字段**，也**不内置定价表（原 `BillingRule` 已移出）或钱包（`WorkspaceWallet`）**——仅记录客观物理消耗事实并原样透传 `instanceType`、`resourcePool`、`billingMode` 与 `externalLabels`；
  - **上层商业评级与欠费冻结**：费率匹配、增量去重扣费、余额扣减与参考行情同步由独立仓库 **[`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud/blob/main/docs/api-and-reconciliation.md)** 承担；当上层认定欠费或违规时，可调用单集群 `POST /v1/workspaces/{ws}:suspend`（保留存储仅清零计算 Pod）执行强隔离冻结与 `:unsuspend` 恢复。

---

## 1. 单集群纯物理计量流水架构总览

```mermaid
graph LR
    Truth["Pods / Bound PVCs / SandboxClaims / Dedicated HTTPGateway & SSHGateway<br/>小时整点切分 · 无内存中间状态"]
    Collector["Leader-Elected Collector + UsageRecordReconciler<br/>(零内存状态 · big.Rat 有理数精确积分 · 校验写回 Status)"]
    Outbox["UsageRecord CR (集群内不可变物理账本)<br/>按整点窗口名幂等归集 · 单调只增"]
    APIGW["无状态 kp-apiserver<br/>GET /v1/metering & /v1/metering/records"]
    Cloud["上层 kubeport-cloud / 财务计费平台<br/>(拉取物理流水 · 费率定价 · 增量扣费)"]

    Truth --> Collector --> Outbox --> APIGW --> Cloud
    Cloud -. "欠费/风控触发工作空间冻结 (:suspend / :unsuspend)" .-> APIGW
```

---

## 2. 核心采集引擎与工程不变量（`modules/metering`）

`modules/metering`（随 `charts/kp-cluster` 运行）直接观测本集群 Pod（`gpu-hour`、`cpu-hour`）、Bound PVC（`storage-gib-hour`）、`SandboxClaim`（`sandbox-second`）以及绑定特定工作空间的专属 `HTTPGateway`/`SSHGateway`（`gateway-hour`），通过 Leader-Elected Collector（`collector.go` + `observe.go`）按 UTC 整点窗口幂等生成 `UsageRecord`（`PodMeterReconciler` 同步监听 Pod 事件），并由同集群的无状态 `kp-apiserver` 对外提供聚合统计与游标分页导出。

集群内采集与导出链路强制执行以下核心工程不变量：

### 2.1 【核心设计一】集群对象驱动、跨重启幂等与独立 Pod Watch

- **零内存状态与防漏计**：所有采样均由对象的创建/调度/结束时间戳在 UTC 整点切片内直接确定性重算，同一小时窗内仅单调上调计量值，不依赖网关进程内存，控制器重启或双副本主备切换不会重复计费；`PodMeterReconciler`（`pod_meter_controller.go`）在 Pod 状态变更时即时触发计量，覆盖短生命周期 Pod（当前未在 Pod 上挂接阻塞删除的 `metering.scclabs.dev/finalizer`）。

### 2.2 【核心设计二】精确物理槽位锁定边界（拒绝为排队买单）

- **起点 $t_{\text{lock}}$**：取 Pod `PodScheduled` Condition / 启动就绪的精确时间戳——尚未调度上节点（`QUEUED` / `Pending`）期间物理占用严格为 `0`！
- **终点 $t_{\text{release}}$**：运行中取当前/整点边界；一旦 Pod 进入终态，终点封顶于容器退出时间；专属网关（`tenancyMode: Dedicated` & `phase == Running`）按每小时 `gateway-hour` 归集到对应 `spec.workspace`。

### 2.3 【核心设计三】同小时多次启停与容错多轮次独立累加

- 同一 `DevBox` 在单小时内多次 `:stop` / `:start` 或 `TrainJob` 容错重启产生多个 `attempt` Pod 时，`UsageRecord` 按主体/Pod 维度以确定性窗口名归集，保证重启与反复启停幂等不漏算（PR `#101` 亦修复了半开时间窗边界重叠问题）。

### 2.4 【核心设计四】全链路零 `float64` 精度损失与无截断分页

- 全仓统一使用 `math/big.Rat` 精确十进制运算，严禁 `strconv.ParseFloat` 浮点求和；
- 废弃内存硬截断模式，支持按时间窗与工作空间游标分页导出（注意：当前 `modules/metering` **未内置 72h 自动 TTL GC 控制器**，历史 `UsageRecord` 建议由上层在消费归档后清理）。

---

## 3. 对外标准纯物理计量接口契约（已实现）

> **实现要点**：
> - `UsageRecordSpec.ExternalLabels`（`apis/metering/v1alpha1`）由 `modules/metering` 在采集阶段从工作负载/Pod 标签注解透传写入集群本地 `UsageRecord` CR；
> - `UsageRecordReconciler` 校验非负合法性与窗口顺序，通过 `+kubebuilder:subresource:status` 回写 `UsageRecord.status.phase`（`Accepted`/`Invalid`）与 `conditions`；
> - `kp-apiserver` 返回的 `UsageTotals` 与 `MeteringRecord` 模型严格不含 `unitPrice`/`amount`/`currency`，原样透传 `instanceType`、`resourcePool`、`billingMode` 与 `externalLabels`。

| 接口端点 | 核心参数 | 工程特性 |
| :--- | :--- | :--- |
| `GET /v1/metering`、`GET /v1/workspaces/{ws}/metering` | `workspace`、`from`、`to` | **纯物理用量聚合统计**：直接聚合集群本地 `UsageRecord`（`big.Rat` 精确求和），返回各维度物理量 `totals[]`、`byInstanceType[]` 与 `clusters[]`（不含金额）。 |
| `GET /v1/metering/records`、`GET /v1/workspaces/{ws}/meteringRecords` | `from`、`to`、`metric`、`page_size`、`page_token` | **纯物理流水游标导出（`MeteringPage`）**：严格不含价格/金额字段，附带 `instanceType`、`resourcePool`、`billingMode` 与 `externalLabels`，专供 `kubeport-cloud` 及上层计费系统消费。 |
| `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`） | `reason`（可选） | 工作空间级保盘冻结原语：写入 `kubeport.scclabs.dev/suspend-reason` 并在 `pkg/tenancy` 强制将 `hard["pods"]` 收紧为 `0`，**完整保留持久化存储配额与用户数据**。 |

> **商业定价、钱包与发票结算**：已完整拆分并沉淀于独立仓库 [**`scclabs/kubeport-cloud`**](https://github.com/scclabs/kubeport-cloud/blob/main/docs/api-and-reconciliation.md)，由其后台 `ReconcileMetering` 增量去重拉取 `/v1/metering/records` 并对接 PostgreSQL 钱包与定价规则表完成商业结算。

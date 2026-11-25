# 资源计量与按规格定价统计架构设计（`modules/metering` & `kp-apiserver`）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`（`modules/metering` 采集 Pods / Bound PVCs / `SandboxClaim` / 专属 `HTTPGateway` 与 `SSHGateway` 生成不可变 `UsageRecord` CR，并通过 `BillingRule` 存储计费规则，由无状态单集群 `kp-apiserver` 经 `GET /v1/metering` 与 `GET /v1/metering/records` 对外暴露，**零外部数据库依赖**）
- **职责边界（统计定价与公有云纯物理流水双轨隔离）**：
  - **私有化使用情况统计**：`kp-apiserver` 管理持久化于 `BillingRule` CR 的**按规格参考定价（`/v1/pricing` + `POST /v1/pricing?action=sync`）**，按优先级（`规格+资源池` > `规格` > `*+资源池` > `*`）在 `GET /v1/metering` 与 `GET /v1/workspaces/{ws}/metering` 中以 `math/big.Rat` 精确计算按实例规格分组的消耗与估算费用（`byInstanceType`），供私有化管理员做内部用量统计与成本核算；
  - **Layer 3 公有云纯物理流水**：原始物理计量 Outbox 接口（`/v1/metering/records`、`/v1/workspaces/{ws}/meteringRecords`）**严格不含 `unitPrice`/`amount`/`currency`**，仅输出不可篡改的客观物理消耗事实并原样透传 `instanceType` 与业务 `externalLabels`，绝不内置钱包、充值、优惠券、阶梯折扣或发票等商业计费系统；上层公有云判定欠费或违规时，可调用 `POST /v1/workspaces/{ws}:suspend` 触发保盘冻结与恢复。

---

## 1. 单集群物理计量与按规格统计架构总览

```mermaid
graph LR
    Truth["Pods / Bound PVCs / SandboxClaims / Dedicated HTTPGateway & SSHGateway<br/>小时整点切分 · 无内存中间状态"]
    Collector["Leader-Elected Collector<br/>(零内存状态 · big.Rat 有理数精确积分)"]
    Outbox["UsageRecord CR (集群内不可变账本)<br/>按整点窗口名幂等归集 · 单调只增"]
    APIGW["无状态 kp-apiserver<br/>GET /v1/metering & /v1/metering/records & /v1/pricing"]
    Consumer["内部财务系统 / 上层商业平台计费中心"]

    Truth --> Collector --> Outbox --> APIGW --> Consumer
    Consumer -. "欠费/风控触发工作空间冻结 (:suspend / :unsuspend)" .-> APIGW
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

## 3. 对外标准计量与规格定价接口契约（已实现）

> **实现要点**：
> - `UsageRecordSpec.ExternalLabels`（`apis/metering/v1alpha1`）由 `modules/metering` 在采集阶段从工作负载/Pod 标签注解透传写入集群本地 `UsageRecord` CR；
> - `kp-apiserver` 返回的 `MeteringRecord` 模型严格不含 `unitPrice`/`amount`/`currency`，确保面向 Layer 3 公有云对接的原始流水完全客观纯粹，并附带 `instanceType` 与 `externalLabels`；
> - `apiserver/pricing.go` 提供的 `/v1/pricing` 以集群 `BillingRule` CR 持久化存储并支持公开云参考价同步（`POST /v1/pricing?action=sync`），专用于计算 `GET /v1/metering` 中的使用情况统计与按规格估算费用（`byInstanceType`），匹配优先级固定为：`规格+资源池` > `规格` > `*+资源池` > `*`。

| 接口端点 | 核心参数 | 工程特性 |
| :--- | :--- | :--- |
| `GET\|POST /v1/pricing`（含 `?action=sync`）、`GET\|DELETE /v1/pricing/{id}` | `instanceType`、`resourcePool`（可选）、`metric`、`unitPrice`、`currency`、`description` | **规格参考定价管理（持久化于 `BillingRule`）**：任何已认证用户可读取；仅**平台管理员（`platform_admin`）**可创建、修改、删除或同步公开云参考价。 |
| `GET /v1/metering`、`GET /v1/workspaces/{ws}/metering` | `workspace`、`from`、`to` | **使用情况统计与成本估算**：直接聚合集群本地 `UsageRecord`（`big.Rat` 精确求和）并套用定价规则，返回 `totals[]`、`byInstanceType[]` 与 `clusters[]`。 |
| `GET /v1/metering/records`、`GET /v1/workspaces/{ws}/meteringRecords` | `from`、`to`、`metric`、`page_size`、`page_token` | **纯物理流水游标导出（`MeteringPage`）**：严格不含价格/金额字段，附带 `instanceType` 与 `externalLabels`，专供 Layer 3 公有云商业计费系统消费。 |
| `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`） | `reason`（可选） | 工作空间级保盘冻结原语：写入 `kubeport.scclabs.dev/suspend-reason` 并在 `pkg/tenancy` 强制将 `hard["pods"]` 收紧为 `0`，**完整保留持久化存储配额与用户数据**。 |

> **内部接口边界说明**：外部计费系统与第三方平台统一且仅通过 `kp-apiserver` 暴露的 REST 计量接口消费流水；`UsageRecord` CR 作为集群本地不可变账本供网关聚合与游标导出，建议上层在归档后按窗口清理过期对象以维持 `etcd` 低水位（自动 72h TTL 回收属后续规划增强）。

---

## 4. 预付费钱包与订单结算（`WorkspaceWallet`）

计量回答“用了多少”，钱包回答“还能买多少”。两者刻意分开：

- `UsageRecord` 是**后付费**事实流水，由 `modules/metering` 采集，不含余额；
- `WorkspaceWallet` 是**预付费**额度，由平台管理员充值，供 `ResourcePoolOrder` 扣款，扣款瞬间生成 `WalletTransaction` 并冻结订单报价；
- 因此 `GET /v1/metering` 的 `byInstanceType[].amount` 是估算成本（统计用途），而钱包余额是可用购买力（结算用途）。二者不互相推导，避免“统计口径”与“账户口径”混用。

钱包状态由 `WalletReconciler` 投影：`spec.balance` 为权威，`status.balance/available/totalCredited/totalDebited/phase/lastTransaction` 为观测值；`phase` 优先级为 `Suspended` > `Empty` > `LowBalance` > `Active`，并维护 `Funded`、`LowBalance`、`Suspended`、`LedgerValid` 条件。`LedgerValid` 用于暴露 `spec.balance` 与流水累加不一致（例如人工直接改 CR），便于审计发现绕过 API 的改动。

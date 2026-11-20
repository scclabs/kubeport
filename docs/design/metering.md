# 资源计量模块重新设计文档（`modules/metering`）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`
- **前身子项目来源与重构定位**：针对合仓前规划清单中明确标注**“计量系统（需要重新设计）：`wutz/kubemeter`”**，基于分布式账本幂等性与物理资源时间积分第一性原理完成彻底推倒重设计
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），在每个自治算力集群本地无状态、零外部监控依赖地产出不可篡改的物理资源消耗流水（`UsageRecord`）及可选的内部成本折算。

## 1. 第一性原理审视：为什么淘汰原 `kubemeter` 并严格剥离商业计费策略？

### 1.1 原监控抓取式计量（`kubemeter` 旧模式）的三大根源缺陷

1. **将易失遥测数据当作事实真相源**：依赖 Prometheus 或 `metrics-server` 轮询指标，一旦监控组件重启、抓取超时或高基数时间序列被清理，该时间段的资源消耗便永久丢失。事实上，**算力集群按分配量计量的权威真相（Pod 就绪/终止时间戳、PVC 绑定容量、沙箱租约起止时刻）本身就完整持久化在 Kubernetes 资源对象元数据中**。
2. **有状态内存累加器不具备崩溃恢复幂等性**：在进程内存中维护采样游标与累加和，一旦发生控制器 OOM 重启或 Leader Election 切主，必然引发重复出账或窗口漏记。
3. **IEEE-754 二进制浮点舍入误差**：使用 `float64` 进行时长与单价乘法，在大规模聚合时必然产生十进制精度漂移。

### 1.2 基础设施计量（Metering）与产品侧商业计费（Commercial Billing）的严格边界

按照第一性原理，底层 Kubernetes Operator 的职责边界止步于**客观物理消耗事实的精确度量与可选的线性单位成本归集（Internal FinOps / Showback）**：
- **属于 `modules/metering` 的底层机制**：精确积分每个工作负载在每个 UTC 整点窗口内实际占用的 `gpu-hour`、`cpu-hour`、`storage-gib-hour`、`registry-gib`、`object-gib`、`sandbox-second`，以及可选地用任意精度有理数（`math/big.Rat`）计算 `Quantity × UnitPrice` 基准成本；
- **不属于底层 Operator、完全交由外部产品系统处理的商业策略**：免费体验功能、赠送额度/代金券抵扣、包年包月预付费摊销、阶梯累进折扣、账户余额扣减与欠费停机宽限期。即使外部平台不配置任何 `BillingRule`，`Collector` 依然完整产出全部纯物理 `UsageRecord` 事实供上游账务系统消费。

## 2. 全新架构设计：无状态整点时间窗 + 幂等事实对象 + 有理数精确运算

重构后的 `modules/metering` 将**“物理用量采集（`Collector`）”**与**“可选成本折算（`UsageRecordReconciler`）”**完全解耦（核心实现见 `modules/metering/controller/collector.go` 与 `modules/metering/pkg/meteringpack/metering.go`）：

```mermaid
graph LR
    subgraph "Kubernetes 原生权威真相源 (零监控栈依赖)"
        Pods["活跃/近期终止 Pods<br/>(workspace + workload-kind 标签)"]
        PVCs["Bound 状态 PVCs<br/>(workspace 标签)"]
        Claims["SandboxClaim CRs<br/>(claimedAt .. released/expiresAt)"]
    end

    Pods & PVCs & Claims -->|周期扫描生命周期区间交集| Collector["Leader-Elected Collector<br/>(零跨轮次内存状态, 自动回溯补齐)"]
    Collector -->|UTC 1h 确定性命名<br/>Open 窗口单调递增 / 跨界永久封存| UR["UsageRecord CR<br/>(不可变物理用量事实)"]
    BR["BillingRule CR (可选配置)<br/>特异性评分匹配基准单位成本"] -.可选启用.-> Pricer["UsageRecordReconciler<br/>(math/big.Rat 精确十进制乘法)"]
    UR --> Pricer
    Collector -.刷新 MeteringCollecting 健康信标.-> WS["Workspace.status.conditions"]
```

### 2.1 法则一：物理资源—时间积分与确定性整点切窗（Windowing Rule）

对任意分配量为 $C$、有效占用区间为 $[t_{\text{begin}}, t_{\text{end}}]$ 的物理资源，其在任一 UTC 自然整点窗口 $W_k = [T_k, T_k + 1\text{h})$ 内的物理消耗量为精确时间交集积分：

$$Q(W_k) = C \times \frac{\max\big(0,\ \min(t_{\text{end}}, T_k + 1\text{h}) - \max(t_{\text{begin}}, T_k)\big)}{1\text{h}}$$

1. **五元组确定性幂等命名**：每条 `UsageRecord` 的 Kubernetes 对象名由 `(cluster, workloadKind, workloadName, metric, windowStart)` 唯一确定性拼接（`meteringpack.RecordNameForCluster`）。无论采集器重试多少次，同一主体在同一整点小时永远映射至同一个对象名，从数据结构层面杜绝重复生成记录。
2. **零内存状态与宕机自动回溯（Crash-Safe Backfill）**：采集器不在内存中保存上次采样时刻。每次 Tick（默认 `5m`）直接扫描当前可见对象的真实 `[startTime, endTime/now]` 跨越的所有整点窗口。即便控制器中断数小时，恢复后的首轮扫描也会自动补齐中断期间的每一个历史整点窗口。
3. **Open 窗口单调守卫与跨界封存（Sealed）**：
   - 当 `now < T_k + 1h` 时窗口处于 **Open** 态：仅当新计算的用量严格大于已记录值时更新（`meteringpack.AtLeast` 单调非减守卫，无变化则跳过 API 写入避免无效触发下游 Watch）；
   - 一旦 `now >= T_k + 1h`，将 `spec.windowEnd` 钉死在整点边界完成**永久封存（Sealed）**，后续采样直接跳过，确保历史流水不可篡改；
   - 零值抑制：当某维度物理分配为 `0`（如 `0-GPU` 纯 CPU 实例的 `gpu-hour`）时，自动跳过创建零值记录。

### 2.2 法则二：基于契约标签的全模块无耦合采集

`modules/metering` 不导入任何工作负载模块代码，仅通过 `apis/wellknown` 标准标签统一提取全平台六个物理计量维度：

| 物理计量维度（`UsageMetric`） | 权威数据源与筛选契约 | 物理量纲与计算方式 |
| :--- | :--- | :--- |
| `gpu-hour` | 带 `workspace.scclabs.dev/name` 标签的 `Pod` | 加速卡分配数 $\times$ 窗口有效占用小时有理数分数 |
| `cpu-hour` | 带 `workspace.scclabs.dev/name` 标签的 `Pod` | CPU 核分配数 $\times$ 窗口有效占用小时有理数分数 |
| `storage-gib-hour` | 带 `workspace.scclabs.dev/name` 标签且 `Phase == Bound` 的 `PVC` | 绑定容量（GiB） $\times$ 窗口有效绑定小时有理数分数 |
| `sandbox-second` | `SandboxClaim` CR（`claimedAt` 至释放时刻或 `expiresAt`） | 沙箱实例实际持有秒数 |
| `registry-gib` | `ImageRepository` 实际观测到的镜像存储占用 | 物理占用容量（GiB 水位） |
| `object-gib` | 托管对象存储实际观测容量 | 物理占用容量（GiB 水位） |

### 2.3 法则三：可选基准成本折算与静默停采自检

1. **特异性优先规则匹配（`meteringpack.SelectRule`）**：若部署方希望在集群内直接生成内部成本核算金额，可按 `(metric, resourcePool, instanceType, billingMode)` 配置 `BillingRule`。纯函数按非空限定字段数计算特异性分值（`0..3`，同分按字典序稳定裁决），确保细粒度硬件规格单价稳定覆盖池级默认单价（注：CRD Schema 中虽保留可选字段 `freeTier` 以兼容通用抵扣表达式，但在纯基础设施部署中保持为空，所有商业抵扣策略统一交由外部账务系统执行）。
2. **`math/big.Rat` 任意精度有理数运算（`meteringpack.Amount`）**：数量与单价全程以十进制字符串输入 Go 标准库 `math/big.Rat` 进行精确有理数乘法，仅在最终序列化写入时做一次最多 4 位小数的确定性格式化。
3. **采集器存活自检信标（`MeteringCollecting` Condition）**：为防止采集协程异常卡死造成“业务正常但静默漏采”，`Collector` 在每轮扫描结束时主动更新对应 `Workspace.status.conditions` 中的 `MeteringCollecting` 心跳时间戳，使外部监控可对计量中断实现确定性告警。

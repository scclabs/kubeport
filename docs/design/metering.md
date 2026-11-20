# 计量与计费规则模块重新设计文档（`modules/metering`）

- **API Group / Version**：`metering.scclabs.dev/v1alpha1`
- **前身子项目来源与重构定位**：针对合仓前规划清单中明确标注**“计量系统（需要重新设计）：`https://github.com/wutz/kubemeter`”**完成彻底推倒重设计与工程实现
- **产品参考模型**：[算力牛费用管理与资源统计](https://docs.neogpu.com/ai-studio/resource/statistics.html)、[算力资源模型计费维度](https://docs.neogpu.com/fundamentals/resource-pool/compute-resource-model.html)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），在每个自治算力集群本地无状态、幂等、精确地产出多维度资源消耗流水与费用结算记录。

## 1. 为什么要彻底重新设计原 `kubemeter`？

回顾早期基于监控指标抓取的传统 K8s 计量方案（原 `kubemeter` 模式），在生产计费场景中暴露出三大致命缺陷：

1. **强耦合外部监控栈导致“监控抖动即丢账”**：依赖 Prometheus 或 `metrics-server` 时序查询一旦发生 TSDB 重启、抓取丢点或高基数标签淘汰，就会在租户账单上留下永久性的计费空洞。但事实上，AI 平台按“分配规格 × 占用时长”计费所需的一切真相（Pod 创建/就绪/终止时间戳、PVC 绑定容量、沙箱租约起止时间）**原本就完整记录在 Kubernetes 资源对象自身元数据中**。
2. **进程内存状态导致重启重计或漏计**：若采集器在内存中维护“上次采样时间”和累加计数器，控制器 Pod 重启或主备切换（Leader Election）极易造成同一时段重复出账或漏记。
3. **IEEE-754 浮点数金额计算误差**：使用 `float64` 计算单价乘积在月度成千上万条流水汇总时必然出现 `0.1 + 0.2 = 0.30000000000000004` 的分厘舍入争议。

## 2. 全新架构设计：无状态整点时间窗 + 幂等事实对象 + 有理数精确计价

重新设计后的 `modules/metering` 严格分离**“用量事实采集（`Collector`）”**与**“规则匹配计价（`UsageRecordReconciler`）”**两条流水线，核心源码位于 `modules/metering/controller/collector.go` 与 `modules/metering/pkg/meteringpack/metering.go`：

```mermaid
graph LR
    subgraph "集群原生真相源 (零监控栈依赖)"
        Pods["运行中/近期终止 Pods<br/>(workspace + workload-kind 标签)"]
        PVCs["Bound 状态 PVCs<br/>(workspace 标签)"]
        Claims["SandboxClaim CRs<br/>(spec.workspace)"]
    end

    Pods & PVCs & Claims -->|每 5m Tick 扫描时间戳交集| Collector["Leader-Elected Collector<br/>(唯一生产者, 零内存跨轮次状态)"]
    Collector -->|UTC 整点时间窗幂等命名<br/>单调递增更新 Open 窗口 / 封存历史窗口| UR["UsageRecord CR<br/>(不可篡改计量事实)"]
    BR["BillingRule CR<br/>(特异性评分匹配单价与免费额度)"] --> Pricer["UsageRecordReconciler<br/>(math/big.Rat 有理数精确计价)"]
    UR --> Pricer
    Collector -.回写 MeteringCollecting 健康状态.-> WS["Workspace.status.conditions"]
```

### 2.1 核心法则一：UTC 整点对齐时间窗与单调封存（Windowing Rule）

1. **确定性唯一记录命名**：时间轴按 UTC 自然整点切分为 `1 小时` 固定窗口 $[T_{\text{start}}, T_{\text{start}} + 1\text{h})$。每条 `UsageRecord` 的对象名称完全由五元组 `(cluster, workloadKind, subjectName, metric, windowStart)` 确定性哈希/拼接生成（`meteringpack.RecordNameForCluster`）。无论采集器重复运行多少次、甚至发生瞬时双实例竞态，同一计费主体在同一小时窗口永远只会映射到**同一个** Kubernetes 对象名称，从根源上消灭重复计费。
2. **零进程内存状态（Crash-Safe & Backfill）**：采集器不在内存中保存任何跨轮次状态。每次采样（默认间隔 `5m`，可通过环境变量 `KP_METERING_INTERVAL` 调整）直接读取集群内活跃或仍可见对象的真实生命周期区间 $[t_{\text{begin}}, t_{\text{end}}]$，与从最早可见起点到当前时刻 `now` 的每一个整点窗口求时间交集：
   - 即便控制器宕机中断了 2 小时，恢复启动后的首轮采样仍能根据仍在运行的 Pod `startTime` 自动回溯补齐过去 2 个整点窗口的全部用量，零数据丢失。
3. **Open 窗口单调递增、跨界永久封存（Sealed）**：
   - 当 `now < PeriodEnd` 时，窗口处于 **Open** 状态：每次采样重算累计用量，且**只增不减**（`meteringpack.AtLeast` 守卫；若用量与 `windowEnd` 未增长则跳过 API Patch 避免惊群唤醒计价器）；
   - 一旦 `now >= PeriodEnd`，采集器将 `spec.windowEnd` 精确钉死在整点边界 `PeriodEnd` 完成**封存（Sealed）**；已封存记录后续轮次直接跳过，永不二次修改；
   - 零用量过滤（`isZeroQuantity`）：对于未分配 GPU 的纯 CPU Pod，其 `gpu-hour` 计算值为 `0`，采集器自动跳过创建空记录，保持账单纯净。

### 2.2 核心法则二：完全基于标签解耦采集（零跨模块代码耦合）

遵循单仓模块隔离铁律，`modules/metering` 不 import 任何工作负载模块，仅通过全局契约标签通用识别全平台计费资源：

| 计量维度（`UsageMetric`） | 采集源对象与筛选契约 | 计量单位与换算公式 |
| :--- | :--- | :--- |
| `gpu-hour` | 带 `workspace.scclabs.dev/name` 标签的 `Pod`（加速卡请求数 × 小时分数） | 卡·时（GPU Card-Hours） |
| `cpu-hour` | 带 `workspace.scclabs.dev/name` 标签的 `Pod`（CPU 核数 × 小时分数） | 核·时（CPU Core-Hours） |
| `storage-gib-hour` | 带 `workspace.scclabs.dev/name` 标签且处于 `Bound` 状态的 `PVC` | GiB·时（覆盖系统盘、个人云盘、共享存储声明） |
| `sandbox-second` | `SandboxClaim` CR（`claimedAt` 至释放或 `expiresAt`） | 沙箱租用秒数（精确至秒级颗粒度） |
| `registry-gib` / `object-gib` | 租户镜像仓库超额存储容量（超出 100G/200G 免费配额部分）与托管对象桶容量 | GiB 容量水位 |

### 2.3 核心法则三：`BillingRule` 特异性匹配与 `math/big.Rat` 精确十进制计价

1. **最具体规则优先匹配（`meteringpack.SelectRule`）**：
   - 平台管理员创建集群级 `BillingRule` CR，可按 `metric`、`resourcePool`、`instanceType`、`billingMode`（`subscription` / `elastic` / `spot` / `free`）及生效时间窗（`effectiveFrom` / `effectiveTo`）灵活定价；
   - 纯函数对所有命中规则按非空限定字段数量计算特异性得分（Specificity Score `0..3`，同分按规则名称字典序兜底），确保“特定 H800 Spot 规格特惠价”自动优先于“资源池默认单价”，且两次调谐绝不抖动。
2. **有理数精确算术（`meteringpack.Amount`）**：
   - 所有数量（`quantity`）、单价（`unitPrice`）、月度免费额度（`freeTier`）与总价（`amount`）在 CRD 中均采用十进制字符串存储；
   - 计价过程全程使用 Go 标准库任意精度有理数 `math/big.Rat` 执行精确运算 $\max(0, \text{Quantity} - \text{FreeTier}) \times \text{UnitPrice}$，仅在最终落盘时执行一次最多 4 位小数的确定性格式化输出。
3. **静默停采自检告警（`MeteringCollecting` Condition）**：
   - 采集器停止工作不会像负载崩溃那样立即被用户感知，但却会造成静默漏计费。因此 `Collector` 每轮采样完成后主动在涉及的 `Workspace.status.conditions` 上刷新 `MeteringCollecting` 状态与时间戳，方便运维监控第一时间捕获采集异常。

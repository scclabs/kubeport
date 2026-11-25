# 资源组分级治理、弹性自动建池与抢占式混部设计

- **所属模块**：`modules/workspace`（物理供给与排队层）、`pkg/kubeutil`（调度注入与准入契约）、`modules/train` / `modules/rl` / `modules/devbox` / `modules/infer`（工作负载执行层）、`apiserver/`（API 鉴权与租户视图隔离）
- **核心设计原则**：**用资源组（`ResourcePool`）表达物理节点的归属与硬件同构边界，用队列（`Queue` + Kueue `Cohort`）表达配额保障与闲时借用，用工作负载 QoS 选项（`preemptible` + `PriorityClass` + `BillingMode`）表达调度优先级与计费模式。** 绝不把“物理节点归属”和“任务可抢占性”两个正交维度揉进同一个资源组概念。

---

## 1. 三层正交模型总览

| 场景定位 | 是否独立 `ResourcePool` | 谁可创建 / 修改 | 节点筛选与物理隔离 | Kueue 配额与回收模型 | 计费标签 (`BillingMode`) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **特定工作空间专属资源组**（专业用户包节点） | **是**（按客户 / 订单独立建池） | 仅平台管理员或上游订单系统通过 `Platform Admin` 创建；工作空间 `owner/admin` 可在其下拆分业务 `Queue` | 强制要求非空 `nodeSelector`；控制器自动同步专属 `NoSchedule` 污点防共享任务落入 | `nominalQuota` 保障包节点配额；可选通过 `Workspace.spec.cohort` 开启闲时外借并在提交正价任务时抢占回收 | `subscription` |
| **全局共享资源组**（弹性计算） | **是**（按同构卡型与 RDMA 自动分池） | **仅平台管理员或硬件探测控制器自动创建** | 匹配未被专属池圈定的节点，按 `(GPU型号, RDMA)` 聚合为同构池（如 `elastic-h800-rdma`、`elastic-cpu`） | 租户按需挂接队列或受 `Workspace.spec.quota` 并发与月度 GPU 时长上限约束 | `elastic` |
| **抢占式任务**（Spot / 闲时算力） | **否**（唯一例外：公有云底层 Spot 虚拟机节点池） | 无需单独建池，直接作为 `TrainJob` / `RLJob` / `BenchmarkSuite` 的提交选项 | 复用弹性池或允许借用的专属池空闲节点 | 绑定低优 `kp-spot-opportunistic`（`-1000`, `Never`）+ Kueue `reclaimWithinCohort: Any` | `spot` |

```mermaid
flowchart LR
    subgraph Physical["物理节点层 (Nodes)"]
        N1["包节点机器<br/>label: kubeport.scclabs.dev/pool=ws-pro-h800<br/>taint: workspace.scclabs.dev/dedicated=ws-pro-h800:NoSchedule"]
        N2["未圈定弹性 GPU 节点<br/>auto label: kubeport.scclabs.dev/auto-pool=elastic-h800-rdma"]
        N3["未圈定 CPU 节点<br/>auto label: kubeport.scclabs.dev/auto-pool=elastic-cpu"]
    end

    subgraph Pools["资源组层 (ResourcePool · 平台管理员 / 控制器管理)"]
        P1["专属资源组 ws-pro-h800<br/>reservedForWorkspaces: [ws-pro]<br/>billingMode: subscription"]
        P2["自动弹性资源组 elastic-h800-rdma<br/>reservedForWorkspaces: []<br/>auto-managed: true · billingMode: elastic"]
        P3["自动弹性资源组 elastic-cpu<br/>reservedForWorkspaces: []<br/>auto-managed: true · billingMode: elastic"]
    end

    subgraph Workloads["工作负载 QoS 与计费层"]
        W1["包节点 / 正价训练·开发·推理<br/>preemptible: false<br/>Priority: 默认/常规 > kp-devbox > kp-train"]
        W2["抢占式批处理任务<br/>TrainJob / RLJob / BenchmarkSuite<br/>preemptible: true<br/>Priority: kp-spot-opportunistic (-1000)<br/>billing-mode=spot"]
    end

    N1 --> P1
    N2 --> P2
    N3 --> P3
    P1 --> W1
    P2 --> W1
    P2 --> W2
    P3 --> W1
    P1 -. "同 Cohort 闲时外借 / reclaimWithinCohort=Any" .-> W2
```

---

## 2. 特定工作空间专属资源组（专业用户包节点）

### 2.1 权限与管理边界
1. **集群级基础设施与租户自治边界**：
   - `ResourcePool` 直接通过 `nodeSelector` 与 `taints` 控制物理节点，仅 `Platform Admin`（或上游订单交付网关）允许执行 `POST / PATCH / PUT / DELETE / apply`。普通租户与工作空间 `owner/admin` 在 `kp-apiserver` 层直接拦截并返回 `403 Forbidden`。
   - **读取视图隔离**：非平台管理员调用 `GET /v1/resourcepools` 或 `GET /v1/resourcepools/{name}` 时，仅可见共享资源组（`reservedForWorkspaces` 为空）以及明确预留给其授权工作空间的专属资源组；其他租户的专属包节点池完全不可见。
   - **工作空间内部自治**：专业用户可在工作空间内查看自己专属池的实时容量与 `Startable` 槽位，并在其上创建多个 `Queue`（例如拆分 `infer-high` 推理队列与 `train-batch` 训练队列）。同时 `QueueReconciler` 在投影 Kueue 对象前调用 `kubeutil.ValidatePoolAccess` 校验该工作空间是否有权使用目标资源池，防止跨租户绑定队列越权。

### 2.2 单一权威授权源（`ValidatePoolAccess`）
- 过去同时校验 `Workspace.spec.resourcePools` 与 `ResourcePool.spec.reservedForWorkspaces` 时，一旦管理员新增包节点池只填写 `reservedForWorkspaces: ["ws-pro"]` 而未同步追加到 `Workspace.spec.resourcePools`，任务就会被拒绝。
- **新契约**：
  - 当 `ResourcePool.spec.reservedForWorkspaces` 非空时，它作为**唯一权威归属源**：只要工作空间在 `reservedForWorkspaces` 列表中即直接放行，无需再在 `Workspace.spec.resourcePools` 重复登记；
  - 当 `ResourcePool.spec.reservedForWorkspaces` 为空（公共弹性池）时，`Workspace.spec.resourcePools`（若非空）才作为该受限工作空间允许访问的公共池白名单过滤；若 `Workspace.spec.resourcePools` 也为空，则允许访问所有公共池。

### 2.3 强制节点筛选与自动化物理污点隔离
- **非空 `nodeSelector` 强约束**：对于专属资源组（`len(spec.reservedForWorkspaces) > 0`），若 `spec.nodeSelector` 为空，极易导致一个专属池错误纳管全集群机器。控制器 `ResourcePoolReconciler` 会将其状态置为 `Phase: "Invalid"`（Condition `CapacityObserved=False, Reason=SelectorRequired`），前端 `ResourcePoolCreatePage` 也在提交前强制校验非空 `nodeSelector`。
- **自动专属污点（Dedicated Taint）全生命周期同步**：
  - `kubeutil.EffectivePoolSpec(pool)` 会自动为专属池追加标准独占污点 `workspace.scclabs.dev/dedicated=<poolName>:NoSchedule`（与用户显式配置的 `spec.taints` 合并去重），各工作负载控制器（`DevBox`、`TrainJob`、`InferService`、`RLJob`、`Sandbox`）统一通过 `EffectivePoolSpec` 注入匹配 `Toleration`，因此专业用户无需感知污点即可正常调度到自己的包节点。
  - `ResourcePoolReconciler` 负责把 `EffectivePoolSpec` 中的污点实际同步到匹配的 `Node.Spec.Taints`，并将本资源组托管的污点记录在节点注解 `workspace.scclabs.dev/managed-pool-taints` 中：
    - 保留节点既有系统污点与 GPU 设备插件污点（如 `nvidia.com/gpu`）；
    - 当节点标签被摘除不再匹配该资源组，或资源组被删除（通过 Finalizer `workspace.scclabs.dev/resourcepool-cleanup`）时，仅精准摘除由该池托管的污点，不误伤其他池或系统污点；
    - 当非自动管理的自定义/专属池圈定某台节点时，自动剥离该节点上的 `kubeport.scclabs.dev/auto-pool` 标签，使其立即退出公共弹性池。

---

## 3. 全局共享弹性资源组（管理员或硬件探测自动创建）

### 3.1 为什么弹性池必须“同构分池”而非单一默认池
将不同 GPU 型号（例如 `H800` 与 `RTX 5090`）或是否具备 RDMA 的机器混入同一个共享池会导致：
1. **可启动槽位（`Startable`）与库存误判**：`apiserver/inventory` 按池剩余卡数与规格卡数计算可启动实例数，异构混池会产生跨型号凑卡幻觉；
2. **Kueue 配额通过但 Pod 卡在 `Pending`**：Kueue 按统一资源名 `nvidia.com/gpu` 计账，无法提前分辨某张卡是否有 RDMA 或属于哪代架构。

### 3.2 `NodeHardwareProbeReconciler` 自动弹性建池规则
`NodeHardwareProbeReconciler` 监听集群 `Node`，在自动生成切片 `InstanceType` 与确保平台 `PriorityClass` 就绪的同时，执行同构弹性建池：
1. **准入过滤（仅纳管未归属的普通计算节点）**：
   - 跳过控制面节点（带有 `node-role.kubernetes.io/control-plane` 或 `node-role.kubernetes.io/master` 标签）；
   - 跳过显式指定专属池的节点（带有 `kubeport.scclabs.dev/pool` 或 `workspace.scclabs.dev/dedicated` 标签）；
   - 跳过带有阻塞性定制污点（`NoSchedule` / `NoExecute` 且键名不属于 `nvidia.com/gpu` 或 `node.kubernetes.io/*`）的节点；
   - 跳过已被任何人工/专属 `ResourcePool`（未标记 `kubeport.scclabs.dev/auto-managed: "true"` 且 `nodeSelector` 非空）匹配的节点。
2. **按 `(GPU 型号 Slug, RDMA 能力)` 自动归类**：
   - 节点存在 GPU 且检测到 RDMA（`Allocatable/Capacity` 含 `rdma/hca > 0` 或标签 `kubeport.scclabs.dev/rdma=true` / `feature.node.kubernetes.io/network-rdma.available=true`）：池名 `elastic-<gpuSlug>-rdma`（如 `elastic-h800-rdma`）；
   - 节点存在 GPU 且无 RDMA：池名 `elastic-<gpuSlug>`（如 `elastic-5090`）；
   - 纯 CPU 节点：池名 `elastic-cpu`。
3. **非破坏性调谐与并发安全**：
   - 控制器为合规节点打上标签 `kubeport.scclabs.dev/auto-pool=<poolName>`；
   - 若对应 `ResourcePool` 不存在，则自动创建（标记 `annotations["kubeport.scclabs.dev/auto-managed"] = "true"`、`mode: Dedicated`、`billingMode: elastic`、`reservedForWorkspaces: []`、`nodeSelector: {kubeport.scclabs.dev/auto-pool: <poolName>}`、并关联同节点推导出的切片 `instanceTypes`）；
   - 若已存在且带有 `auto-managed: "true"`，仅增量补充新探测到的同构 `InstanceType`，**保留管理员随后对 `displayName`、`billingMode`、`pricePerGPUHour` 等字段的调整**；若管理员移除了 `auto-managed` 注解，则完全交还管理员控制。

---

## 4. 抢占式任务（Spot）设计与跨队列回收

### 4.1 为什么原则上不单设“抢占式物理资源组”
- **核心目标**：抢占式计算本质上是**在物理容量未打满时复用弹性池（或同 Cohort 专属池）的闲置算力**，高优任务到来时即时腾退，从而拉高集群整体 GPU 利用率。如果强行划出独立的抢占式物理节点，高峰期正价业务不能借用这批机器，反而人为制造算力碎片与空闲浪费。
- **唯一例外（云厂商 Spot VM 节点池）**：当集群底层节点本身是公有云随买随停的 Spot ECS/EC2 虚拟机（节点基础设施 SLA 极低，随时可能被云厂商回收）时，才应将其独立编入 `billingMode: spot` 的 `ResourcePool`；`kubeutil.ValidatePoolAccess` 会拒绝在线推理服务 `InferService` 投递到此类节点池，仅允许训练 / 强化学习等批处理任务使用。

### 4.2 标准平台 `PriorityClass` 体系
Helm Chart（`charts/kp-cluster/templates/priorityclasses.yaml`）与 `NodeHardwareProbeReconciler` 共同维护四级标准优先级（`scheduling.k8s.io/v1`）：

| `PriorityClass` 名称 | 数值 (`value`) | `preemptionPolicy` | 用途说明 |
| :--- | :--- | :--- | :--- |
| `kp-infer-high` | `10000` | `PreemptLowerPriority` | 在线推理服务高优保障 |
| `kp-devbox` | `5000` | `PreemptLowerPriority` | 交互式开发机常规保障 |
| `kp-train` | `1000` | `PreemptLowerPriority` | 常规训练任务（可选显式指定） |
| *(未显式指定 / 默认)* | `0` | `PreemptLowerPriority` | 未配置 `spec.priority` 的普通任务默认优先级 |
| `kp-spot-opportunistic` | `-1000` | `Never` | **抢占式任务专属优先级**：低于默认优先级 `0`，可被集群内任何正价/默认任务抢占，且自身永不主动驱逐其他工作负载 |

### 4.3 工作负载 `preemptible` 与零污点故障恢复
1. **API 契约**：`TrainJobSpec`、`BenchmarkSuiteSpec` 与 `RLJobSpec` 新增可选布尔字段 `preemptible`。`TrainJobGroup` 通过成员 `TrainJobSpec` 自动支持，`BenchmarkSuiteReconciler` 将其透传给下层阶梯 `TrainJob`。交互式 `DevBox` 与在线 `InferService` 不暴露抢占开关。
2. **统一 QoS 与计量打标（`kubeutil.ApplyWorkloadQoS`）**：
   - 当 `preemptible: true` 时：若未显式覆写 `spec.priority`，自动为 Pod 注入 `priorityClassName: kp-spot-opportunistic`；同时将 Pod 标签 `metering.scclabs.dev/billing-mode` 设为 `spot`（而非资源池默认的 `elastic` / `subscription`），确保 `modules/metering` 生成的 `UsageRecord` 准确命中 Spot 折扣 `BillingRule`。
   - 当 `preemptible: false` 时：保留 `spec.priority`（若为空则保持 `""`，维持原生 `0` 优先级兼容既有工作负载），并继承资源池的 `spec.billingMode` 到 `metering.scclabs.dev/billing-mode` 标签。
3. **抢占不污染坏机名单（`TrainJobReconciler`）**：
   - `trainpack.IsPodPreempted(pod)` 识别 `Reason == "Preempting" || Reason == "Evicted"` 或 `PodCondition(Type=DisruptionTarget, Status=True)` 的被抢占驱逐 Worker；
   - 被抢占驱逐的节点是**健康节点**，**绝不写入 `status.suspectedBadNodes`**（防止越抢越无节点可调度），同时在状态注解中写入标准化诊断码 `kubeport.scclabs.dev/diagnosis-code: QUOTA_PREEMPTED`（Condition Reason 为 `QUOTA_PREEMPTED`），配合 `Checkpoint` + `maxRetries` 自动重新排队续训。
4. **Kueue Cohort 跨队列借用与即时抢回（`modules/workspace/pkg/tenancy/kueue.go`）**：
   - 生成 `ClusterQueue` 时统一写入：
     ```yaml
     preemption:
       withinClusterQueue: <Never | LowerPriority | LowerOrEqualPriority>
       reclaimWithinCohort: Any
       borrowWithinCohort:
         policy: LowerPriority
     ```
   - 当专业用户的包节点池与同组织工作空间共享 `spec.cohort` 时，低优或抢占式任务可顺畅借用闲置卡；一旦包节点工作空间提交任务，Kueue 通过 `reclaimWithinCohort: Any` 立即触发跨队列抢占收回额定配额。

---

## 5. 付费自助建资源组：`ResourcePoolOrder` 与预付费钱包

### 5.1 为什么不给空间管理员 `ResourcePool` 写权限
`ResourcePool` 暴露 `spec.nodeSelector`、`spec.taints` 与 `spec.billingMode`。把写权限交给租户等于允许其圈占任意物理机、摘除独占污点或把计费模式改成不计费——这不是权限粒度问题，而是商业边界问题。因此租户侧只拥有**商务选择**：规格、节点数、时长、付款方；节点筛选、打标、建池与计费模式全部由控制器按平台策略执行。

新增三个集群级 CRD（`workspace.scclabs.dev/v1alpha1`）：

| 对象 | 作用 | 谁可写 |
| :--- | :--- | :--- |
| `WorkspaceWallet` | 空间钱包（`spec.owner` 为空）或成员钱包（`spec.owner=<member>`），`spec.balance` 是余额权威 | 仅平台管理员（经 `kp-apiserver`） |
| `WalletTransaction` | 只追加的审计流水（`credit` / `debit` / `refund`），记录前后余额、操作人、关联订单 | 仅 `kp-apiserver` 与退款控制器 |
| `ResourcePoolOrder` | 一次付费包节点请求 + 冻结报价 | 空间 owner/admin（空间钱包）或成员本人（个人钱包） |

### 5.2 余额变更的幂等不变量
- `spec.balance` 与注解 `workspace.scclabs.dev/applied-wallet-entries`（已应用的 entry ID → 结果余额）**在同一次 `resourceVersion` 校验的 update 中写入**。重试的扣款命中注解即返回原结果，不会二次扣费。
- 金额一律为十进制定点字符串，服务端用 `math/big.Rat` 计算，禁止 `float64`。
- 每次变更随后写一条 `WalletTransaction`，对象名由 entry ID 决定性派生（`wtx-…`），因此“写流水”本身也可以安全重试。
- 退款采用**先冻结再入账**：控制器先把退款金额写入订单注解 `workspace.scclabs.dev/refund-amount`，再调用钱包 entry `refund-<order>`；任一环节失败重启后都从冻结值继续，不会重复退款。

### 5.3 下单、交付与释放
1. `POST /v1/workspaces/{ws}/resourcePoolOrders` 校验：规格必须是 `spec.isResourceSpec=true` 的整机规格且有 `spec.referencePrice`；`nodeCount ∈ [1,64]`、`durationDays ∈ [1,365]`；钱包未 `suspended`，且报价不超过 `spec.purchaseLimit`、不超过可用余额（不足返回 `402 INSUFFICIENT_FUNDS`）。
2. 通过后按报价扣款，创建订单（`spec.quote` 冻结单价与总价，后续改价不影响已付订单）。订单创建失败则用独立 entry ID `refund-…` 原路退回。
3. `ResourcePoolOrderReconciler` 选节点：排除 control-plane、`NotReady`、cordon、被手工 `kubeport.scclabs.dev/pool` 钉住的节点、其他订单已占用节点以及带阻断污点的节点；优先复用已带本订单池标签的节点，其余从弹性池补足；随后给节点打 `kubeport.scclabs.dev/pool=<po-…-pool>` 并摘除 `kubeport.scclabs.dev/auto-pool`。
4. 控制器创建 `ResourcePool`：`mode=Dedicated`、专属污点、`billingMode=subscription`、`reservedForWorkspaces=[ws]`，并附 `workspace.scclabs.dev/pool-order` 注解；同时把池加入 `Workspace.spec.resourcePools`。
5. 取消：`POST …/resourcePoolOrders/{name}:cancel` 置 `spec.cancelRequested=true`。未开始计时全额退款；已开始按剩余整小时比例退款（向下取整到分）。到期释放不退款。释放只删除自己创建的池（注解匹配），并摘除节点池标签，节点回到弹性池。

### 5.4 接口与授权矩阵

| 接口 | 授权 |
| :--- | :--- |
| `GET /v1/workspaces/{ws}/wallet`、`/wallets`、`/wallets/{member}` | 空间成员可读空间钱包；成员钱包仅本人、平台管理员可读 |
| `GET /v1/workspaces/{ws}/walletTransactions[/{name}]` | 同上，按钱包归属过滤 |
| `POST /v1/workspaces/{ws}/wallet:credit\|:debit\|:set` | **仅平台管理员**；`set` 以差额写入一条 credit 或 debit，保持流水可解释 |
| `POST /v1/workspaces/{ws}/resourcePoolOrders:quote` | 任意空间成员 |
| `GET /v1/workspaces/{ws}/resourcePoolOrders[/{name}]` | 空间管理员可见全部；普通成员仅见自己发起或自己钱包付款的订单 |
| `POST /v1/workspaces/{ws}/resourcePoolOrders` | 空间 owner/admin（`payer=workspace`）；任意成员（`payer=member`，仅限本人钱包） |
| `POST /v1/workspaces/{ws}/resourcePoolOrders/{name}:cancel` | 下单人、空间 owner/admin、平台管理员 |

通用对象 API（`/api/v1/workspacewallets` 等）对这三个 kind 一律拒绝写操作并提示改用上述端点，避免绕过授权直接改 `spec.balance`。

### 5.5 测试
`modules/workspace/controller/billing_controller_test.go`（建池、容量不足全额退款、未开始/已开始取消、到期释放、钱包状态）与 `apiserver/billing_test.go`（充值幂等、透支拒绝、`set` 差额入账、成员钱包可见性、下单与限额、取消、通用 API 拦截）覆盖了上述不变量。

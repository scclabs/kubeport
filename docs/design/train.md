# 分布式训练与千卡压测模块详细架构设计（`modules/train`）

- **API Group / Version**：`train.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入 `wutz/trainpilot` 原始架构规范与平台 PRD v3.0 训练任务矩阵（含 PyTorch DDP/Torchrun/MPI/Ray 多协议编排、机架交换机拓扑感知、疑似故障节点自动上报隔离、原地登录 Worker 调试与分布式进程栈采集、分轮次容错历史日志，以及三大类千卡集群验收压测套件）
- **底层生态协同**：[Kueue (`LocalQueue` + PodGroup + `waitForPodsReady` + TAS)](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)、原生 `kube-scheduler`（可选 `scheduler-plugins/Coscheduling` + `MostAllocated` 装箱，面向 Kubernetes 原生 Gang Scheduling KEP-4671 演进）、RoCE v2 / InfiniBand RDMA、[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/dcgm/latest/reference/dcgm-exporter-metrics.html)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），遵循**“数据与环境在开发机/共享存储就绪，Worker 纯粹确定性执行计算与容错续训”**第一性原理，以单一轻量无第三方训练框架锁定的控制器支撑单卡微调至千卡预训练与集群极限压测。

## 1. 第一性原理推导与系统全景架构

1. **全有或全无成组原子性（Gang Scheduling）**：同步集合通信中缺 1 个 Rank 即导致其余 $N-1$ 个节点死等，必须以 $N \times \text{InstanceType}$ 精确总资源作为原子准入门槛。
2. **多框架通信原语同构收敛**：平台只提供**会合契约**——确定性有序主机名 DNS（`{job}-{rank}.{job}-master.{ns}.svc`）+ 标准环境变量（见 §4.1）+ 统一生命周期管理；`torchrun`、Megatron-LM 直接可用，Ray、MPI 的引导由用户的启动器自己完成（平台不替用户生成 Ray head 或 MPI hostfile，也不提供 MPI 所需的 sshd/密钥）。这是有意的边界：它省去了同时维护多套外部重型训练 Operator 的高昂复杂度。
3. **机内—机架—集群三级通信局部性与统一单调度器混部**：机内自动配齐 `50%` RAM 内存共享卷与 NVLink；8 卡整机规格自动直通 RoCE/IB RDMA 网卡并锁定内存页（`IPC_LOCK`）；所有计算负载（开发机、推理、训练）统一运行于 `kube-scheduler`（避免引入 Volcano 导致的双调度器脑裂与节点碎片打散），由 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 统一完成多机 `PodGroup` 原子准入、TAS 交换机拓扑亲和与跨负载优先级抢占。
4. **千卡级硬件故障必然性与秒级闭环自愈**：百机规模下光模块闪断、GPU ECC 双比特错误（DBE）与 Xid 掉卡是常态。目标闭环是**“单点异常秒级全组止损 → 疑似坏机打标隔离 → 递增 `attempt` 异地重拉整组 → 训练代码从 Checkpoint 续训 → 保留每一轮次容错历史日志”**。**当前实现与目标的差距见 §4.2 / §4.5**：「疑似」的判据只有一次非抢占的 Worker 失败（不读 DCGM / Xid / ECC）；平台负责整组重拉并把同一个 `KP_CHECKPOINT_PATH` 带到每一轮，**从哪个 step 恢复由训练代码自己读取 checkpoint 决定**（平台不理解训练代码，也不解析 checkpoint）；历史轮次的日志尚未保留（§4.5 第 3 项）。

```mermaid
graph TD
    subgraph "批量与压测编排上层"
        TJG["TrainJobGroup (超参网格 / 批量任务组)<br/>mode: Sequential | Parallel + sweep 笛卡尔展开"]
        BS["BenchmarkSuite (千卡集群阶梯压测)<br/>all-reduce | nccl-test | llama-pretrain | resnet | custom"]
    end

    subgraph "核心训练作业编排层 (TrainJobReconciler)"
        TJ["TrainJob (attempt = 1..maxRetries+1)"]
        Kueue["Kueue LocalQueue + PodGroup<br/>kueue.x-k8s.io/pod-group-total-count = Workers<br/>waitForPodsReady + TAS 拓扑准入"]
        Sched["原生 kube-scheduler<br/>(MostAllocated 装箱 / 可选 Coscheduling<br/>面向 K8s 原生 Gang KEP-4671 演进)"]
        HSvc["Headless Service: {job}-master<br/>(publishNotReadyAddresses: true)"]
        Workers["Worker Pods: {job}-0 .. {job}-{N-1}<br/>FQDN: {job}-{r}.{job}-master.{ns}.svc<br/>50% RAM dshm + RDMA + 交换机拓扑 Env"]
        Health["失败归因与坏机排除<br/>(当前判据: 一次非抢占的 Worker 失败；Xid / ECC 等硬件信号见 §4.5)"]
    end

    TJG & BS --> TJ
    TJ --> Kueue --> Sched
    TJ --> HSvc & Workers
    Workers --> Health
    Health -.隔离异常节点并递增 attempt 重建整组.-> TJ
```

## 2. 源码目录布局与纯函数分层契约

```text
apis/train/v1alpha1/
  types.go                        # TrainJob, TrainJobGroup, BenchmarkSuite
modules/train/
  AGENTS.md
  pkg/trainpack/
    train.go                      # 纯函数: MasterService、Worker FQDN、Kueue PodGroup 注解、多协议通信 Env、Preemptible/坏节点排除与超参压测渲染
  controller/
    register.go                   # 注册三个控制器
    trainjob_controller.go        # 整组成组创建、止损清理、坏机排除、抢占分类与 attempt 自愈状态机
    trainjobgroup_controller.go   # 批量任务组 Sequential/Parallel 调度与汇总统计
    benchmarksuite_controller.go  # 阶梯压测顺序编排与结果汇总
```

## 3. 完整 CRD Schema 字典契约（`train.scclabs.dev/v1alpha1`）

### 3.1 `TrainJobSpec`、`TrainJobStatus`、`TrainJobGroup` 与 `BenchmarkSuite`

> **契约同步说明**：下表精确对齐当前 `apis/train/v1alpha1/types.go`；二分法 `culpritNodes[]` 列入 §4.5 演进规划（`maxParallelism` 已实现，见 §4.3；rank 级 `:exec` 与全 rank `:dumpStacks` 已实现，见 §4.4）。

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.workspace` / `resourcePool` / `queue` | `string` | `workspace`/`resourcePool` 必填；`queue` 可选 | 租户空间、专属/弹性/Spot 训练资源池与关联 `Queue`（映射 Kueue `LocalQueue`） |
| `spec.instanceType` | `string` | 必填 | 单 Worker 实例规格（`gpusPerNode` 自动对齐 `InstanceType`） |
| `spec.framework` | `string` | `Enum=DDP;MPI;Ray;Torchrun` | **标签**：控制器只把它写进环境变量 `KP_TRAIN_FRAMEWORK`，不改变 Pod 形状，也不据此生成启动逻辑；实际的启动方式完全由 `command` / `args` 决定（`trainpack` 包注释：only the launcher command differs）。字段为必填，保留是为了契约稳定 |
| `spec.workers` | `int32` | `1`（`Min=1`） | 协同节点总数 |
| `spec.image` / `command[]` / `args[]` / `env` | `string` / 数组 / `map` | 必填 `image`/`command` | 训练镜像、入口命令与环境变量 |
| `spec.rdma` | `bool` | 可选 | 是否请求 RoCE/IB 扩展资源 `rdma/hca`（网卡设备直通）。内存页锁定（`IPC_LOCK`）**不在本模块的 Pod 模板里**，由集群侧 RDMA 运行时 / 设备插件配置决定；本字段只承诺它自己能做的那件事 |
| `spec.volumes[]` | `[]TrainVolume` | `kind`: `sharedVolume\|datasetVersion\|modelVersion\|publicData\|cloudDisk\|pvc` | 统一挂载共享盘、数据集/模型版本、公共数据、云盘或已有 PVC |
| `spec.checkpoint` | `*TrainCheckpoint` | 可选（`volume`, `path`, `intervalSeconds`, `keep`） | 把共享卷挂进每个 Worker，并注入 `KP_CHECKPOINT_VOLUME` / `KP_CHECKPOINT_PATH` / `KP_CHECKPOINT_INTERVAL`；**写与恢复都由训练代码完成**。`intervalSeconds` 只是传给训练代码的提示，平台不校验、不强制；`keep` **当前无任何代码读取**（死字段，计划删除，见 §4.5）。`path` 默认值 `/mnt/shared/checkpoints` **不含作业名**：同一共享卷上两个作业使用默认路径会写进同一目录，请显式给出含作业名的路径 |
| `spec.maxRetries` | `int32` | `0`（`Min=0`） | Worker 失败后的整组容错重启最大次数 |
| `spec.maxRuntimeSeconds` / `suspend` | `int64` / `bool` | 可选 / `false` | 最大运行时长硬限制与队列挂起开关 |
| `spec.priority` / `spec.preemptible` | `string` / `bool` | 可选 | 指定调度 `PriorityClass`；`preemptible: true` 启用 `kp-spot-opportunistic` 与 `spot` 计费归因（被抢占记 `QUOTA_PREEMPTED`，不拉黑健康物理节点） |
| `status.phase` | `string` | `Pending\|Starting\|Running\|Paused\|Succeeded\|Failed` | 六态训练作业生命周期（`Starting` = Worker Pod 已创建但尚无 Running，见 §4.2） |
| `status.attempt` / `workers` / `activeWorkers` | `int32` | 控制器实时汇总 | 当前重启轮次（从 `0` 起递增）、期望 Worker 数（**当前恒等于 `spec.workers`**，不是已就绪数）与正在运行的 Worker 数；判断就绪进度请看 `activeWorkers` |
| `status.suspectedBadNodes[]` | `[]string` | 控制器自动记录 | 非抢占失败触发重拉时自动注入硬性 `NodeAffinity (NotIn)` 避开的疑似异常节点 |
| `status.masterAddr` / `latestCheckpoint` | `string` | 控制器实时回填 | `{job}-0.{job}-master.{ns}.svc:29500` 主节点端点；`latestCheckpoint` **回显 `spec.checkpoint.path`**（作业运行或成功后），并不是平台发现的「最新」checkpoint |
| `TrainJobGroup.spec.mode` | `Enum=Sequential;Parallel` | 默认 `Sequential` | 结合 `jobs[]` 与 `sweep{envKeys,values}` 笛卡尔积批量运行成员作业。`mode` 回答的是「一个成员失败对**后续**成员意味着什么」，不是并发数：`Sequential` 在首个失败成员处停下（其后的成员不再创建），`Parallel` 记录失败但其余成员继续跑（见 §4.3） |
| `TrainJobGroup.spec.maxParallelism` | `int32` | `0`（`Min=0`），缺省即该 mode 自己的窗口 | **在飞成员数**上限，滑窗推进：成员一次终结（成功，或 `Parallel` 下的失败）即释放槽位，下一位成员随即创建 —— 不是阶段屏障，不等整组跑完。`0`/缺省时 `Sequential` 取 `1`、`Parallel` 取不限，所以不设该字段的既有对象形状不变。调低窗口只停止新启动，不打断已在运行的成员（见 §4.3） |
| `BenchmarkSuite.spec` | `pattern` + `ladder[]` + `preemptible` | `pattern`: `all-reduce\|nccl-test\|llama-pretrain\|resnet\|custom` | 按 `ladder[]`（默认 `[8,64,256]`）顺序压测，支持 `rdma`、`durationSeconds`、Spot `preemptible`，以及可选 `queue`（下发给每个阶梯步的子 `TrainJob`，使其按 Kueue 队列整体准入并计入配额） |
| `BenchmarkSuite.spec.command` / `args` | `[]string`（argv） | 仅 `pattern: custom` 使用；内建 pattern 出现即拒绝 | `pattern` 指的是**启动器归谁所有**：具名 pattern 自带启动器，`custom` 表示启动器由调用方给出（`trainpack.BenchmarkLauncher`）。argv 形式与 `TrainJob.spec.command` 一致、不经 shell，所以 `WORLD_SIZE`/`MASTER_ADDR` 这类环境变量需要显式写成 `command: ["bash","-lc"]` + 行内容放 `args`。校验发生在**创建任何子作业之前**，三种故障分别给 `Failed/MissingCommand`（`custom` 无命令）、`Failed/CommandNotAllowed`（具名 pattern 旁带了命令，静默丢弃会跑起另一个程序却看起来像是成功了）、`Failed/InvalidPattern`（未知 pattern） |
| `status.metrics[]` | `[]TrainMetric`（`name` / `value`（`number`）/ `unit`） | 控制器在作业转 `Succeeded` 的那一次调谐中回填 | 测量通道：负载自身输出是第三方二进制唯一的报告途径，控制器在计算 `Succeeded` 的同一次调谐内读取容器 `terminationMessage` 与最多 3 个 rank 的日志尾部并解析出数值（`Avg bus bandwidth` 页脚或 `{"metric":{...}}`），随后该终态作业不再被调谐 |
| `BenchmarkSuite.status.results[].metric` / `bestMetric` | `*TrainMetric` / `*BenchmarkResult` | 校验步骤通过与否 | 阶梯以「是否产出数值」判定步骤通过（无测量即 `passed: false`），`bestMetric` 记录数值最高的一步及其 `workers`（`312 GB/s` 出现在 8 卡还是 256 卡是不同结论） |
| `BenchmarkSuite.status.results[].scalingEfficiency` | `*float64`（`number`） | 与阶梯第一步的比值 | 只对**平台拥有伸缩律定义**的 metric 填充：`bus-bandwidth` 的定义自带 rank 归一（`2(n-1)/n`），即「每卡可用链路带宽」，理想情况与卡数无关，故 `1` 为基准、低于 `1` 即规模扩大后真实退化。负载用 marker 自报的 metric（如 `tokens-per-second`）一律留空 —— 它该平还是该随卡数增长由负载声明，平台按名字猜会发布一个含义随负载变化的数。第一步与自己相比恒为 `1`；基准步未产出数值时后续各步均留空 |

## 4. 核心控制面与数据面机制详解

### 4.1 会合契约与环境变量注入（`pkg/trainpack`）

平台对所有框架只做同一件事：让全组 Worker 能互相找到、知道自己是谁。**不**按 `spec.framework` 分支，也不替用户生成 Ray / MPI 的引导逻辑（理由见 §1 第 2 条）。

1. **标准无头服务 DNS 闭环（修复 `{job}-0.{ns}.svc` 无法解析缺陷）**：
   - 创建 `ClusterIP: None`、`publishNotReadyAddresses: true` 的无头服务 `{job}-master`；
   - 每个 Worker Pod `{job}-{r}`（$r \in [0, W-1]$）显式设置 `spec.hostname = "{job}-{r}"` 与 `spec.subdomain = "{job}-master"`，使全组节点在容器刚拉起阶段即可双向解析 `{job}-{r}.{job}-master.{ns}.svc`；
   - 向每个 Worker 注入（**以 `RendezvousEnv` 与 `Worker` 为准**）：

     | 变量 | 取值 |
     | :--- | :--- |
     | `MASTER_ADDR` / `MASTER_PORT` | rank 0 的 FQDN / 固定 `29500`（**不**随作业变化，见下） |
     | `WORLD_SIZE` / `NNODES` | `spec.workers`，即**节点数** |
     | `RANK` / `NODE_RANK` | 本 Pod 的节点序号 `r` |
     | `LOCAL_RANK` | 恒为 `"0"` |
     | `NPROC_PER_NODE` | 仅当 `instanceType` 声明了 GPU 时注入，值为 GPU 数 |
     | `KP_TRAIN_FRAMEWORK` / `KP_TRAIN_JOB` | `spec.framework` 标签 / 作业名 |
     | `NCCL_SOCKET_IFNAME` | 默认 `eth0`，`spec.env` 里已设置则不覆盖 |
     | `NCCL_IB_HCA` | `spec.rdma` 时默认 `mlx5`，`spec.env` 已设置则不覆盖 |
     | `KP_CHECKPOINT_VOLUME` / `PATH` / `INTERVAL` | 来自 `spec.checkpoint`，见 §3 |

   - **`WORLD_SIZE` 是节点数，不是进程数。** 这与 `torchrun --nnodes=$(WORLD_SIZE) --nproc_per_node=$(NPROC_PER_NODE)` 的用法一致：每节点起几个进程由启动器决定。直接 `python train.py` 且每节点多卡的作业必须自己用 `torchrun` 之类启动器展开进程，不能把 `WORLD_SIZE` 当总进程数。
   - `command` / `args` 里的 `$(VAR)` 由 kubelet 用容器环境变量展开（不经 shell）；`$VAR` / `${VAR}` 则需要自己起 shell。
2. **已知限制（均为当前事实，不是设计意图）**：
   - `MASTER_PORT` 固定 `29500`。`spec.rdma && workers > 1` 时会开 `HostNetwork`，此时同一台节点上的两个多机 RDMA 作业的 rank 0 会争用同一端口。
   - `NCCL_SOCKET_IFNAME` 默认 `eth0`。`HostNetwork` 下容器看到的是宿主机网卡，裸金属上可能叫 `bond0` / `eno*` / `ens*`，此时请在 `spec.env` 里显式设置。
   - 平台**不**生成 MPI `hostfile`、不提供 MPI 的 sshd / 密钥，也**不**启动 Ray head；这些由用户的镜像与启动器负责（用户指南 §2.2 给出做法）。
   - 平台**不**注入机架 / 交换机拓扑信息，见 §4.5。
3. **Kueue 成组准入与统一单调度器无缝协同**：
   - 多节点 `TrainJob`（`workers > 1` 且配置了 `spec.queue`）自动在全部 Worker Pod 上写入 `kueue.x-k8s.io/queue-name` 与 label `kueue.x-k8s.io/pod-group-name: {job}`，并写入 annotation `kueue.x-k8s.io/pod-group-total-count: {W}`（Kueue 从 label 读取 pod-group-name），并保持默认 `kube-scheduler`（不切换 `schedulerName`）；
   - 当 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 确认租户队列配额（或同 `cohort` 跨空间借用额度）充足后，一次性放行整个 PodGroup 交由 `kube-scheduler` 绑定节点。`waitForPodsReady` 超时回滚与 TAS 拓扑准入属于**集群侧 Kueue 配置**（本 chart 不安装 Kueue），平台不替集群开启；与同池混部的 `DevBox` 和 `InferService` 共享统一的配额与优先级视图（推荐 `infer > devbox > train`）。

### 4.2 整组秒级止损、疑似坏机排除与容错重试

`status.phase` 只有上表那些取值，没有额外的中间状态：「正在等 Kueue 放行」「正在等 Worker 起来」这类信息由 `phase` 加一条 condition 表达，因为 `kpctl`、控制台和 AI agent 都必须能只凭 `phase` 判断作业是否已经终态。

```mermaid
stateDiagram-v2
    [*] --> Pending: 提交作业（等待 Kueue 配额准入）
    Pending --> Starting: Worker Pod 已创建，尚无 Running
    Starting --> Running: 至少一个 Worker 进入 Running
    Running --> Succeeded: W 个 Worker 全部 ExitCode 0
    Running --> Failed: 任一 Worker 异常退出或节点失联驱逐
    Failed --> Pending: 失败可归因且 attempt < spec.maxRetries（整组重拉）
    Pending --> Paused: spec.suspend = true
    Paused --> Pending: spec.suspend = false
    Succeeded --> [*]
    Failed --> [*]: attempt = spec.maxRetries，或用户代码 / 配置错误
```

`Failed` 可以从任意非终态进入（只要有一个 Worker 失败），上图只画了最常见的那条路径。

```mermaid
flowchart TD
    A[Worker 异常退出或节点失联] --> B{被高优作业抢占?}
    B -- 是 --> C[标注 QUOTA_PREEMPTED<br/>不计入 suspectedBadNodes]
    B -- 否 --> D[失败 Worker 所在节点<br/>计入 status.suspectedBadNodes]
    C --> E{attempt < spec.maxRetries?}
    D --> E
    E -- 是 --> F[并发删除本轮全部 Worker 与 Kueue group Workload<br/>attempt++，下一轮注入 ExcludeNodesAffinity<br/>phase 回 Pending，重新拉起整组]
    E -- 否 --> G[phase = Failed 终态<br/>保留失败的那批 Worker Pod 以便查看遗言]
```

- **整组秒级止损**：判定失败的那一次调谐里并发删除本轮全部 Worker Pod，并删除本轮的 Kueue group Workload（Kueue 只在整组 Workload 被删除后才释放配额）。不做部分重拉：半个 gang 占着卡等一个永远不会起来的 rank，比整组重来更贵。
- **疑似坏机排除（Suspected Bad-Node Isolation）**：非抢占失败会把失败 Worker 所在节点追加进 `status.suspectedBadNodes`，下一轮 Worker Pod 模板经 `kubeutil.ExcludeNodesAffinity` 注入硬性 `NodeAffinity (NotIn)`，整组换机重来，不会反复掉进同一台坏机。抢占（`trainpack.IsPodPreempted`）是健康节点被高优作业收回，只标 `QUOTA_PREEMPTED` diagnosis，**绝不**污染 `suspectedBadNodes`。
- **轮次与日志**：`status.attempt` 从 `0` 起、每重试一次递增，Pod 名与 Kueue pod-group-name 都随之更换（`{job}` → `{job}-{attempt}`）。重试时旧轮 Worker Pod 会被删除，只有最终失败的那一轮保留失败的 Pod（只删除未失败的兄弟 Pod）。Worker Pod 带 `kubeport.scclabs.dev/rank` 标签，但**没有** attempt 标签；`kpctl train logs` 只读当前存活的那个 Pod。

- **预算：故障重试（`maxRetries`）与抢占/潮汐暂停解耦。** 内部配额抢占（`QUOTA_PREEMPTED`，计入 `status.preemptionCount`）与潮汐池回收暂停（`TIDAL_RECLAIMED`，计入 `status.tidalPauseCount`）均不消耗 `spec.maxRetries` 故障重试预算，也不会污染 `suspectedBadNodes`；仅非抢占/非潮汐的真实运行时失败消耗 `maxRetries`。`QUOTA_PREEMPTED` 诊断注解在作业后续成功进入 `Running` / `Succeeded` 时自动清除；潮汐池下的 `TIDAL_RECLAIMED` 会在夜间窗口重新开放时驱动作业自动从 `KP_CHECKPOINT_PATH` 续训（且 `maxRuntimeSeconds` 按 `status.activeRunningSeconds` 仅统计真实活跃运行时长，完整潮汐协议见 [潮汐资源池设计](./tidal-resource-pool.md)）。
- **排队阶段的可见性**：配了 `spec.queue` 的作业在 Kueue 放行之前，所有 Worker Pod 都处于 `SchedulingGated`，此时 `phase` 为 `Pending`。判据读的是 Pod 自身的 `PodScheduled=False/SchedulingGated`，不依赖 Kueue 的内部状态。多机作业（`workers > 1`）另有 `GangAdmitted` condition：未放行时为 `False/WaitingForAdmission`，message 取自 Kueue Workload 的 `QuotaReserved` 条件（例如 `ExceedsMaxQuota: … (24) > maximum capacity (16)`）；放行后为 `True/Admitted`。单 worker 作业没有 pod group，因此不带 `GangAdmitted`。`suspend` 时 `WorkersReady=False/Suspended`，并移除残留的 `GangAdmitted`。
- **状态转移 Event**：只在转移时发 Event，同一状态下重复调谐不再发：`WaitingForAdmission`（准入状态的 reason 变化时）、`Admitted`、`Retrying`（每轮一次）、`QuotaPreempted`（抢占标注新设时）、`BadNodeExcluded`（节点新加入 `suspectedBadNodes` 时）。

本节没有写的部分就是没有实现的部分，逐条列在 §4.5 —— 特别是：平台目前**不读任何硬件健康信号**（DCGM / Node Problem Detector 的 Xid、不可纠正 ECC、NVLink 掉线），也不给节点打污点。「可疑」的判据只有一次非抢占的 Worker 失败。

### 4.3 成员作业组滑窗调度（`TrainJobGroup`）

`TrainJobGroup` 的成员是普通 `TrainJob`，组本身不发卡、不建 Pod：它只决定**哪些成员现在该存在**，其余全部交给成员自己的控制器（§4.2）。这条边界使得「并发」在组这一层只有两种可观察的含义，而它们过去被挤在一个字段里：

- **失败策略**（`spec.mode`）：一个成员失败之后，后面的成员还该不该启动。`Sequential` = 不该（fail-fast），`Parallel` = 该（best-effort）。
- **并发上限**（`spec.maxParallelism`）：此刻最多几个成员在飞。

两者正交，所以是两个字段：`Sequential` + `maxParallelism: 3` 是「三路并发、首个失败即止损」，`Parallel` + `maxParallelism: 3` 是「三路并发、失败也照跑」。旧对象不必改写 —— `maxParallelism` 缺省为 `0`，此时窗口回落到该 mode 自己的那个值（`Sequential` 为 `1`、`Parallel` 为不限），即这个字段出现之前的行为。

判定本身是纯函数 `trainpack.GroupSchedule(mode, maxParallelism, []GroupMemberState)`：输入是**按声明顺序**观察到的成员状态，输出是「前 N 个成员应当存在」。它一定是前缀，因为成员按声明顺序启动 —— 在索引 `i` 处停下的理由（一个失败成员、或窗口已满）同样适用于它之后的每一个成员。滑窗的含义就在这句话里：**槽位随成员终结而释放**，不是整组跑完才一起放行，所以「4 个成员、窗口 2」是两条流水线而不是两批。

三个容易读错的地方：

- **窗口只停止新启动，从不驱逐**。把 `maxParallelism` 从 3 调到 1 时，已经在跑的 3 个成员继续跑完，只是不再新开；组的失败语义也不因此变化。
- **`Sequential` 不等同于「一次一个」**。`mode` 只决定失败是否止损；`Sequential` + `maxParallelism: 3` 是合法组合，此时组进入终态 `Failed` 之前仍可能有 3 个成员在跑。
- **组的终态可以不满员**。fail-fast 停下之后 `status.succeededJobs + failedJobs < totalJobs`：没被创建的成员既不算成功也不算失败，这是「还没轮到」而不是「丢失」。`trainpack.GroupPhase` 的判据仍是有失败即 `Failed`、全部成功即 `Succeeded`，不需要为窗口改动。

### 4.4 Rank 级诊断：单 rank 命令与全 rank 调用栈（`:exec` / `:dumpStacks`）

`:logs` 能说明作业卡住了，但说不出**哪个 rank 卡在哪** —— 一个 128 rank 的 NCCL Hang 在每个 Pod 上都一样安静，逐 Pod 看日志只是把同一个「没有输出」看 128 遍。补上这个缺口的是 `:exec`：把一条命令送进指定 rank 的容器，把 stdout / stderr / 退出码作为 JSON 取回。实现在 `apiserver/exec.go`，与 `SandboxClaim` 的 `:exec` 共用同一套执行通道（`streamExec` + 有界缓冲），差别只在寻址。

- **寻址只认「作业 + rank」，不认 Pod 名**。`trainJobPod` 先读 `TrainJob`，据此把 `rank ∈ [0, spec.workers)` 校验掉、并把三种「没有可用 Pod」分开回答：rank 超出 `spec.workers` 是 400（这个 rank 永远不会出现）、Pod 存在但不在 `Running` 是 409 `RANK_NOT_RUNNING`（rank 在，只是暂时没有可执行容器）、无 Pod 才是 404 `POD_NOT_FOUND`（并用作业 phase 决定提示是「还没起来」还是「已经结束」）。选 Pod 用的标签就是模块自己的 `kubeport.scclabs.dev/job` + `kubeport.scclabs.dev/rank` + `kubeport.scclabs.dev/workload-kind=train`（`trainpack` 写入），所以这两个 Worker 标签从模块内部约定升级为对外契约。**调用方不能传 Pod 名**：Pod 名是一条绕过作业的路 —— 工作区 RBAC 把 `pods/exec` 挂在工作负载的租户关系上，Pod 在服务端解析，动作就留在那张表内。
- **不是 shell**。没有 TTY、没有 stdin，一条命令、一个 JSON 结果；交互式会话仍是 SSH 网关的职责。每路输出按 `maxExecOutput`（4 MiB）截断并置 `truncated`，避免一次 `cat` 打爆 `kp-apiserver`。命令自身的非零退出码写在 `exitCode` 里、HTTP 仍为 200 —— 那是命令的结果，不是 API 的失败。
- **默认 rank 0**（rendezvous rank），`kpctl train exec <job> --rank N -- CMD...` 指定其它 rank。这个动作有两个入口，且是同一个：CLI 与 MCP 工具 `kp_train_exec`（`job` / `command` / `rank`）—— 「哪个 rank 卡住」正是智能体要自己回答的问题，只给 CLI 等于把这半个故事留给人工。`SandboxClaim` 的 `:exec` 请求体因此多一个字段：`rank` 对 sandbox 无意义，收到非 0 值直接拒绝而不是忽略 —— 一个 claim 只有一个 Pod，静默忽略会让人以为 rank 生效了。
- 授权不变：`:exec` 是 POST 动作，走调用者的模拟身份，能不能 exec 由集群 RBAC 判定（`pods/exec` 已授予工作区 MEMBER+）；本动作不额外放宽任何权限。

一次一个 rank 能回答「rank 7 卡在哪」，回答不了「谁在等谁」—— 128 个 rank 就是 128 次调用加人眼比对。于是同一个 §4.4 还有第二半：

#### 全 rank 调用栈采集与聚类（`POST /v1/workspaces/{ws}/trainjobs/{job}:dumpStacks`）

`:dumpStacks` 把采集与聚类都放进服务端：一次调用取回全部 rank 的栈，并把栈相同的 rank 折叠成一组。实现在 `apiserver/stackdump.go`，`:exec` 的执行通道原样复用（`runExecTo`），差别只在扇出与解释。

- **默认采样器是 py-spy，而且它不假装**。内置命令先 `command -v py-spy`，没有就以 127 退出并在 stderr 说明，**不会**悄悄换一个工具 —— 一次静默替换会让人以为「栈本来就长这样」。镜像里没有 py-spy 时用 `-- CMD...` 自带采样器，命令在每个 rank 的容器里执行，stdout 就是栈。
- **聚类是归一化后的精确匹配，不是相似度**。分组键由 `normalizeStack` 生成：丢掉 `Process N:` 头，把 `0x…` 地址、线程号（`Thread N` / `Thread-N`）、`pid N` 归一化掉，其余（文件名、行号、函数名）原样保留 —— 同一段代码在不同 rank 上的栈必须归成一组，而不同的栈不能被模糊匹配合并。组的代表栈是组内**最小 rank 的原文**，调用方看到的是真实输出而不是改写过的版本。组按规模**从小到大**排列：集合通信 Hang 里少数派就是被等待的那个（这是启发式，调用方可以重排）。
- **有界并发 + 逐 rank 超时，部分失败仍然 200**。`stackLanes = 16` 条车道，`timeoutSeconds` 默认 15s、上限 300s；每个 rank 一条 `rankStack` 行，`error` 说明它为什么没有栈（超时 / 非零退出 / stdout 为空），`collected` 与 `failed` 是这次调用的账。取不到栈**不是** API 失败：Hang 的现场本来就有一部分 rank 联系不上，让一次调用因为其中一个 rank 超时而整体失败，等于把已经拿到的答案丢掉。全局预算 `stackBudget` 按「rank 数 ÷ 车道」估算并在 10 分钟封顶，所以 1024 rank 的调用不会握着连接不放。
- **内存是有账的**：32 MiB 按 rank 数**均分**（每 rank 下限 32 KiB、上限沿用 `maxExecOutput`），而不是让每个 rank 都能用到 4 MiB —— 固定份额意味着每个 rank 在同一处截断，两份 dump 才可比。`spec.workers > 1024` 的作业直接 400 并给出 `--ranks` 提示，而不是先把 API server 撑爆。
- **只列一次 Pod**：`trainJobRankPods` 只做一次标签列表（`job` + `workload-kind=train`，**不带** `rank`），再按 rank 标签建索引；128 rank 的调用是两次 API 读，不是 128+ 次。
- **不进幂等缓存**：`:dumpStacks` 与 `:exec`、`:upload` 同属 `isStreamingAction` —— 它回答的是「此刻」，24 小时回放昨天那次 Hang 的栈比没有答案更糟。
- 入口与 `:exec` 一样是两个：`kpctl train dumpstacks JOB [--ranks 0,7] [--timeout 20s] [--container C] [-- CMD...]`（终端默认把分组渲染成人读的样子，`--output json` 给机器）与 MCP 工具 `kp_train_dump_stacks`（`job` / `command` / `ranks` / `timeoutSeconds` / `container`，全部可选）。

### 4.5 后续演进规划（尚未内置于当前控制面）

下面七项在当前 `apiserver/`、`cli/` 与 `modules/train` 中都没有实现（第 4 至第 7 项是对已有行为的收敛，见各项），但它们的来历并不相同，不要按同一句话读：第 2 项对应 A-22（🔴 L1 暂未提供），但 A-22 只覆盖「面向用户的集群级上报与隔离」，Event 与污点仍是本设计自己的意图。第 1、3 项**没有** PRD 行 —— PRD §4.3 反而写明「诚实标注不支持自动二分查找 `:bisect`」。PRD 路线图里与本文相关的那一项（A-11，P1，`Layer 1`）已在 §4.4 落地。第 4 至第 7 项来自代码与文档的对照审核，没有 PRD 行。
1. **`BenchmarkSuite` 自动化二分法慢卡定位（`culpritNodes[]`）**：二分的判据目前不成立，所以这一项不是「补一个字段」—— 集合通信里每个 rank 报出的耗时是同一个值（慢的那个是原因，但不体现在它自己的数字里），因此「哪一半慢」只能靠**等 N 的互斥子集对比**（同一尺寸下比较两组节点，把 N 依赖抵消掉）来判定，而这要求一个今天不存在的能力：让基准跑在**指定节点集**上。`BenchmarkSuite` 只有 `ladder[]` 尺寸、没有节点选择面，`suspectedBadNodes` 只能排除，且「租户能否指定节点集」本身是个策略问题。先要有「按节点本地化的证据 + 节点选择面」，二分才谈得上；PRD §4.3 也据此明确标注不支持自动二分查找 `:bisect`。
2. **硬件故障信号接入、`SuspectedUnhealthyNode` Event 与节点软隔离污点**：即 §4.2 曾以现在时描述、实际未实现的那两条 —— 读取 DCGM / Node Problem Detector 的节点事件（`Xid 31/48/79/94/95`、不可纠正 ECC DBE、NVLink 掉线、RDMA 链路 Down）作为「坏机」判据，向集群发出告警 Event，并可选给节点打 `kubeport.scclabs.dev/suspected-hardware-fault: PreferNoSchedule` 污点。当前 `modules/train` 连 Event Recorder 都没有，判据只有一次非抢占的 Worker 失败（见 §4.2）；节点级的上报、巡检与隔离在 PRD 中标注为 L1 暂未提供（A-22），且节点污点需要一个回收协议与唯一写入方 —— 目前只有 `modules/workspace` 的 ResourcePool 控制器写节点污点，并用 `AnnotationManagedPoolTaints` 记账以便池子删除时摘除。
3. **按轮次 / rank 回看历史日志**（`kpctl train logs --attempt N --rank R`）：接口形状还到不了这一步 —— `kp-apiserver` 的 `:logs` 只接受 `container` / `follow` / `tailLines`，并自行挑选一个 Pod（第一个 Running 的，否则列表第一个）；`kpctl` 也只暴露 `--follow` / `--tail`。注意这与 §4.4 的 `:exec` / `:dumpStacks` 不是同一件事：那两个动作都能对**活着的** rank 采集（所以 `--rank` / `--ranks` 在那里已经可用），回看**已结束**轮次的日志仍缺 attempt 维度的标记与日志后端按 Pod 生命周期的索引。

4. **护栏**（准入可见性已在 WP1 完成，见 §4.2）：`spec.workers` 的 `Maximum`（现在只有 `Minimum=1`，`workers: 100000` 会被 API 接受）、`BenchmarkSuite.ladder` 的 `minimum`、`sweep` 在展开**之前**的上限（现在先物化整张笛卡尔积再检查 `maxSweepJobs`）、`TrainJobGroup` / `BenchmarkSuite` 对 Workspace 是否存在的校验（现在 Workspace 不存在会无限重试且没有任何状态）。
5. **checkpoint 契约收敛**：删除无人读取的 `spec.checkpoint.keep`（先例：#119 删除 `owner` / `reportVolume`）；去掉 `path` 的 CRD 默认值，改由控制器在用户未填时默认到含作业名的目录，避免同一共享卷上的作业串用 checkpoint；`status.latestCheckpoint` 的字段注释改成「配置的路径」。恢复逻辑**不**进平台：它只能由理解自己 checkpoint 格式的训练代码完成。
6. **`BenchmarkSuite` 内建 `all-reduce` / `nccl-test` 的多机行为需真机验证**：它在每个 Pod 里直接运行 `all_reduce_perf -g 1`，没有 `mpirun`，也没有注入 nccl-tests 非 MPI 多进程启动所需的 `NCCL_COMM_ID` / `NCCL_TESTS_COMM_NRANKS` / `NCCL_TESTS_COMM_RANK`（按 nccl-tests README，没有这些时它只是单进程运行）。因此多机阶梯步测到的是不是跨节点集合通信**尚未证实**；现有 `bus-bandwidth` 的端到端证据用的是模拟二进制，只证明了读数通道，没有证明通信本身。在真实 GPU 上验证之前，需要确定性多机结果的压测请用 `pattern: custom` 自带启动器。
7. **机架 / 交换机拓扑注入**：把节点上的拓扑标签投影成 `KP_TOPOLOGY_RACK` / `KP_TOPOLOGY_SWITCH`、并让 `NCCL_SOCKET_IFNAME` 由 `ResourcePool` 声明或默认 `^lo,docker,cilium,veth,cali`。这两条曾写在 §4.1 里，但从未实现；对应 PRD A-10（🔴）。Ray head / MPI hostfile 的自动编排**不在**演进范围内（§1 第 2 条）。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `{job}-{r}.{job}-master.{ns}.svc` FQDN、`PodGroup` 注解与环境渲染、`trainpack.IsPodPreempted` 抢占识别、`TrainJobGroup` `sweep` 笛卡尔积展开与 `BenchmarkSuite` 阶梯模板、`trainpack.GroupSchedule` 的滑窗前缀判定（窗口满即停、成员终结即补位、fail-fast 与窗口正交）、`trainpack.BenchmarkLauncher` 的启动器归属判定（`custom` 原样转发调用方 argv、无命令即 `MissingCommand`、具名 pattern 旁带命令即 `CommandNotAllowed`、未知 pattern 即 `InvalidPattern`）、无启动器套件在**创建任何子作业之前**即置 `Failed/MissingCommand` 的控制面路径（`TestBenchmarkSuiteWithoutLauncherFailsBeforeCreatingAJob`、`TestBenchmarkNamedPatternWithACommandIsRefused`），以及失败路径的控制面决策 —— 单 Worker 失败后的 `attempt` 重试与轮次不重复计数、`suspectedBadNodes` 排除亲和性注入、抢占不污染 `suspectedBadNodes`（`TestTrainJobPreemptedWorkerDoesNotBlacklistHealthyNode`）、重试时释放上一轮的 Kueue group Workload。§4.4 的 `:exec` 属于同一层但不在本模块内：`apiserver` 的单测钉住它的寻址契约（`TestTrainJobPodResolvesByJobAndRankLabels`：只按 job + rank 标签选 Pod，rank 越界 / 未 Running / 作业未起的三种回答互不混淆）与请求侧拒绝路径（`TestExecRejectionsHappenBeforeTheCluster`：坏请求在到达集群之前就被回答，且 sandbox 上的 `rank` 被拒绝而非忽略），`cli/mcp` 的单测钉住两个入口里智能体那一个（`TestTrainExecAddressesAJobAndRankOverStdio`：路径只带作业名、`rank` 只在调用方给出时才出现在请求体里）。§4.4 的 `:dumpStacks` 属于同一层（`apiserver/stackdump_test.go`）：归一化后的分组是精确的（`TestNormalizeStackKeepsWhatIsSignal`、`TestStackGroupsFoldRanksThatAgree`）、一次调用覆盖全部 rank 且只列一次 Pod（`TestDumpStacksCollectsEveryRankAtOnce`）、并发有上界且逐 rank 超时（`TestDumpStacksBoundsConcurrencyAndReportsTimeouts`）、拒绝路径发生在到达集群之前（`TestDumpStacksRejectionsHappenBeforeTheCluster`），`cli/mcp` 侧钉住裸调用不替服务端复述默认值（`TestTrainDumpStacksFansOutOverStdio`）。
- **L1 EnvTest 集成测试**：验证真 kube-apiserver 与 chart CRD 下才成立的行为 —— `BenchmarkSuite` 的 `queue` 与 CRD 默认值真正落到子 `TrainJob` 的 Worker Pod 上、`custom` 套件的 argv 原样落到子 `TrainJob` 与 Worker 容器的 `command`/`args` 上、API server 按设计**不**校验启动器（无 CEL，拒绝发生在首次调谐）且无启动器的套件不产生任何子作业（`TestBenchmarkCustomLauncherIsTheCallersArgv`）、CRD schema 对非法字段的拒绝（含 `maxParallelism: -1` 触发的 `Minimum=0`）、`TrainMetric.Value` 以 `number` 往返、finalizer 一直持有到 Worker 全部消失、`TrainJobGroup` `Sequential` 逐个运行成员作业。
- **L2 Kind 多节点 E2E**：跑通基础 `TrainJob` 收敛闭环（一个 `TrainJob` 到 `Succeeded`，并断言 `status.masterAddr` 非空）。
- **没有任何一层验证的部分**：多机 rank 之间真实完成 rendezvous、`TrainJobGroup` / `BenchmarkSuite` / `:exec` / `:dumpStacks` 的 e2e、`rdma` + `HostNetwork` 路径。真实 Kueue 准入（`GangAdmitted` 与 `Pending`）只在集群场景中验证，envtest 只能伪造门控，未进入仓库 e2e。chart 里 train 组 RBAC 的缺失只有 e2e 能发现（envtest 的身份是 cluster-admin）。

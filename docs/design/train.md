# 分布式训练与千卡压测模块详细架构设计（`modules/train`）

- **API Group / Version**：`train.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入 `wutz/trainpilot` 原始架构规范与平台 PRD v3.0 训练任务矩阵（含 PyTorch DDP/Torchrun/MPI/Ray 多协议编排、机架交换机拓扑感知、疑似故障节点自动上报隔离、原地登录 Worker 调试与分布式进程栈采集、分轮次容错历史日志，以及三大类千卡集群验收压测套件）
- **底层生态协同**：[Kueue (`LocalQueue` + PodGroup + `waitForPodsReady` + TAS)](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)、原生 `kube-scheduler`（可选 `scheduler-plugins/Coscheduling` + `MostAllocated` 装箱，面向 Kubernetes 原生 Gang Scheduling KEP-4671 演进）、RoCE v2 / InfiniBand RDMA、[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/dcgm/latest/reference/dcgm-exporter-metrics.html)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），遵循**“数据与环境在开发机/共享存储就绪，Worker 纯粹确定性执行计算与容错续训”**第一性原理，以单一轻量无第三方训练框架锁定的控制器支撑单卡微调至千卡预训练与集群极限压测。

## 1. 第一性原理推导与系统全景架构

1. **全有或全无成组原子性（Gang Scheduling）**：同步集合通信中缺 1 个 Rank 即导致其余 $N-1$ 个节点死等，必须以 $N \times \text{InstanceType}$ 精确总资源作为原子准入门槛。
2. **多框架通信原语同构收敛**：无论用户运行 `torchrun`、Megatron-LM、`mpirun` 还是 Ray 批任务，底层分布式原语完全收敛为**确定性有序主机名 DNS（`{job}-{rank}.{job}-master.{ns}.svc`）+ 拓扑环境变量注入 + 统一生命周期管理**，省去同时维护多套外部重型训练 Operator 的高昂复杂度。
3. **机内—机架—集群三级通信局部性与统一单调度器混部**：机内自动配齐 `50%` RAM 内存共享卷与 NVLink；8 卡整机规格自动直通 RoCE/IB RDMA 网卡并锁定内存页（`IPC_LOCK`）；所有计算负载（开发机、推理、训练）统一运行于 `kube-scheduler`（避免引入 Volcano 导致的双调度器脑裂与节点碎片打散），由 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 统一完成多机 `PodGroup` 原子准入、TAS 交换机拓扑亲和与跨负载优先级抢占。
4. **千卡级硬件故障必然性与秒级闭环自愈**：百机规模下光模块闪断、GPU ECC 双比特错误（DBE）与 Xid 掉卡是常态。系统必须具备**“单点异常秒级全组止损 → 疑似坏机打标隔离 → 递增 `attempt` 异地重拉整组从最新 Checkpoint 续训 → 保留每一轮次容错历史日志”**的全自动闭环。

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
        Health["硬件故障归因与坏机隔离器<br/>(检测 Xid / ECC / NCCL 超时上报疑似坏机)"]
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

> **契约同步说明**：下表精确对齐当前 `apis/train/v1alpha1/types.go`；原规划中的 `maxParallelism`、`dumpStacks` 与二分法 `culpritNodes[]` 列入第 6 节演进规划。

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.workspace` / `resourcePool` / `queue` | `string` | `workspace`/`resourcePool` 必填；`queue` 可选 | 租户空间、专属/弹性/Spot 训练资源池与关联 `Queue`（映射 Kueue `LocalQueue`） |
| `spec.instanceType` | `string` | 必填 | 单 Worker 实例规格（`gpusPerNode` 自动对齐 `InstanceType`） |
| `spec.framework` | `string` | `Enum=DDP;MPI;Ray;Torchrun` | 分布式启动协议 |
| `spec.workers` | `int32` | `1`（`Min=1`） | 协同节点总数 |
| `spec.image` / `command[]` / `args[]` / `env` | `string` / 数组 / `map` | 必填 `image`/`command` | 训练镜像、入口命令与环境变量 |
| `spec.rdma` | `bool` | 可选 | 是否开启 RoCE/IB `rdma/hca` 设备直通与 `IPC_LOCK` |
| `spec.volumes[]` | `[]TrainVolume` | `kind`: `sharedVolume\|datasetVersion\|modelVersion\|publicData\|cloudDisk\|pvc` | 统一挂载共享盘、数据集/模型版本、公共数据、云盘或已有 PVC |
| `spec.checkpoint` | `*TrainCheckpoint` | 可选（`volume`, `path`, `intervalSeconds`, `keep`） | 周期性 Checkpoint 持久化路径配置 |
| `spec.maxRetries` | `int32` | `0`（`Min=0`） | Worker 失败后的整组容错重启最大次数 |
| `spec.maxRuntimeSeconds` / `suspend` | `int64` / `bool` | 可选 / `false` | 最大运行时长硬限制与队列挂起开关 |
| `spec.priority` / `spec.preemptible` | `string` / `bool` | 可选 | 指定调度 `PriorityClass`；`preemptible: true` 启用 `kp-spot-opportunistic` 与 `spot` 计费归因（被抢占记 `QUOTA_PREEMPTED`，不拉黑健康物理节点） |
| `status.phase` | `string` | `Pending\|Running\|Succeeded\|Failed\|Paused` | 五态训练作业生命周期 |
| `status.attempt` / `workers` / `activeWorkers` | `int32` | 控制器实时汇总 | 当前重启轮次（从 `0` 起递增）、已就绪 Worker 数与活跃 Worker 数 |
| `status.suspectedBadNodes[]` | `[]string` | 控制器自动记录 | 非抢占失败触发重拉时自动注入硬性 `NodeAffinity (NotIn)` 避开的疑似异常节点 |
| `status.masterAddr` / `latestCheckpoint` | `string` | 控制器实时回填 | `{job}-0.{job}-master.{ns}.svc:29500` 主节点端点与最新 Checkpoint 路径 |
| `TrainJobGroup.spec.mode` | `Enum=Sequential;Parallel` | 默认 `Sequential` | 结合 `jobs[]` 与 `sweep{envKeys,values}` 笛卡尔积批量运行成员作业 |
| `BenchmarkSuite.spec` | `pattern` + `ladder[]` + `preemptible` | `pattern`: `all-reduce\|nccl-test\|llama-pretrain\|resnet\|custom` | 按 `ladder[]`（默认 `[8,64,256]`）顺序压测，支持 `rdma`、`durationSeconds`、Spot `preemptible`，以及可选 `queue`（下发给每个阶梯步的子 `TrainJob`，使其按 Kueue 队列整体准入并计入配额） |
| `status.metrics[]` | `[]TrainMetric`（`name` / `value`（`number`）/ `unit`） | 控制器在作业转 `Succeeded` 的那一次调谐中回填 | 测量通道：负载自身输出是第三方二进制唯一的报告途径，控制器在计算 `Succeeded` 的同一次调谐内读取容器 `terminationMessage` 与最多 3 个 rank 的日志尾部并解析出数值（`Avg bus bandwidth` 页脚或 `{"metric":{...}}`），随后该终态作业不再被调谐 |
| `BenchmarkSuite.status.results[].metric` / `bestMetric` | `*TrainMetric` / `*BenchmarkResult` | 校验步骤通过与否 | 阶梯以「是否产出数值」判定步骤通过（无测量即 `passed: false`），`bestMetric` 记录数值最高的一步及其 `workers`（`312 GB/s` 出现在 8 卡还是 256 卡是不同结论） |
| `BenchmarkSuite.status.results[].scalingEfficiency` | `*float64`（`number`） | 与阶梯第一步的比值 | 只对**平台拥有伸缩律定义**的 metric 填充：`bus-bandwidth` 的定义自带 rank 归一（`2(n-1)/n`），即「每卡可用链路带宽」，理想情况与卡数无关，故 `1` 为基准、低于 `1` 即规模扩大后真实退化。负载用 marker 自报的 metric（如 `tokens-per-second`）一律留空 —— 它该平还是该随卡数增长由负载声明，平台按名字猜会发布一个含义随负载变化的数。第一步与自己相比恒为 `1`；基准步未产出数值时后续各步均留空 |

## 4. 核心控制面与数据面机制详解

### 4.1 四协议通信拓扑注入与机架交换机拓扑透传（`pkg/trainpack`）

1. **标准无头服务 DNS 闭环（修复 `{job}-0.{ns}.svc` 无法解析缺陷）**：
   - 创建 `ClusterIP: None`、`publishNotReadyAddresses: true` 的无头服务 `{job}-master`；
   - 每个 Worker Pod `{job}-{r}`（$r \in [0, W-1]$）显式设置 `spec.hostname = "{job}-{r}"` 与 `spec.subdomain = "{job}-master"`，使全组节点在容器刚拉起阶段即可双向解析 `{job}-{r}.{job}-master.{ns}.svc`；
   - 统一向每个 Worker 注入：`MASTER_ADDR`、`MASTER_PORT`（`HostNetwork` 下按作业 UID 哈希避让端口冲突）、`WORLD_SIZE = W * gpusPerNode`、`NODE_RANK = r`、`NPROC_PER_NODE = gpusPerNode`；`MPI` 模式自动在初始化脚本生成精确 `/etc/mpi/hostfile`（`{job}-{r}.{job}-master.{ns}.svc slots={gpusPerNode}`）；`Ray` 模式 `r == 0` 启动 `ray start --head --port=6379`，`r > 0` 自动连接 Head 并在 `r == 0` 提交 Driver 命令后随 Driver 退出全组收敛。
2. **机架与交换机拓扑环境变量自动注入（对齐超算大规模训练规范）**：
   - 将宿主机节点上的物理拓扑标签（如 `topology.kubernetes.io/zone`、`kubeport.scclabs.dev/rack`、`kubeport.scclabs.dev/tor-switch`、`kubeport.scclabs.dev/spine-switch`）通过 Downward API / 控制器投影注入容器环境变量 `KP_TOPOLOGY_RACK`、`KP_TOPOLOGY_SWITCH`、`KP_NODE_NAME`；
   - 移除脆弱的硬编码 `NCCL_SOCKET_IFNAME=eth0`，改由 `ResourcePool` 声明带外引导网卡规则或默认注入 `NCCL_SOCKET_IFNAME=^lo,docker,cilium,veth,cali`，兼容裸金属服务器 `bond0` / `eno*` / `ens*` 命名。
3. **Kueue 成组准入与统一单调度器无缝协同**：
   - 多节点 `TrainJob`（`workers > 1` 且配置了 `spec.queue`）自动在全部 Worker Pod 上写入 `kueue.x-k8s.io/queue-name` 与 label `kueue.x-k8s.io/pod-group-name: {job}`，并写入 annotation `kueue.x-k8s.io/pod-group-total-count: {W}`（Kueue 从 label 读取 pod-group-name），并保持默认 `kube-scheduler`（不切换 `schedulerName`）；
   - 当 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 确认租户队列配额（或同 `cohort` 跨空间借用额度）及 TAS 拓扑域容量充足后，一次性放行整个 PodGroup 交由 `kube-scheduler` 绑定节点；配合 `waitForPodsReady` 超时整组回滚机制，避免部分起卡死锁，并确保与同池混部的 `DevBox` 和 `InferService` 共享统一的配额与优先级视图（推荐 `infer > devbox > train`）。

### 4.2 整组秒级止损、疑似坏机自动上报隔离与容错续训状态机

```mermaid
stateDiagram-v2
    [*] --> Suspended: 提交作业 (等待 Kueue 配额准入)
    Suspended --> Queued: Kueue 放行，创建精确 minResources PodGroup 与 W 个 Worker
    Queued --> Running: 全部 W 个 Worker 成组绑定节点并进入 Running
    Running --> Succeeded: Worker 0 (或全部 DDP Worker) 以 ExitCode 0 正常退出，清理残余辅助进程
    Running --> EvaluateFailure: 任一 Worker 异常退出 (ExitCode != 0) 或节点失联驱逐
    state EvaluateFailure <<choice>>
    EvaluateFailure --> Failed: 用户代码语法/配置错误 或 attempt > maxRetries (立即并发删除其余全部活跃 Worker 零秒止损!)
    EvaluateFailure --> Restarting: 硬件 Xid/ECC 异常、节点失联或 Spot 抢占 且 attempt <= maxRetries
    Restarting --> Queued: 1. 并发删除旧轮次全部残余 Worker Pod<br/>2. 若属节点硬件异常，标记 suspectedBadNodes 注入 NodeAntiAffinity 并上报节点污点事件<br/>3. 归档 attemptHistory，attempt++，拉起全新整组从 Checkpoint 续训
```

- **疑似故障节点上报与自动换机（Suspected Bad-Node Isolation）**：
  当某 Worker 崩溃且关联节点在同一时间窗出现 GPU 致命事件（如 DCGM / Node Problem Detector 上报 `Xid 31/48/79/94/95`、不可纠正 ECC DBE、NVLink 掉线或 RDMA 链路 Down），`TrainJobReconciler` 执行两步自愈：
  1. 将该节点名追加至 `TrainJob.status.suspectedBadNodes`，在新一轮 `attempt + 1` 的 Worker Pod 模板中自动注入针对 `suspectedBadNodes` 的硬性 `NodeAffinity (NotIn)`，确保重拉起的训练组**100% 换上健康机器**，绝不反复掉入同一台坏机死循环；
  2. 向集群发出标准告警 Event `SuspectedUnhealthyNode` 并可选为节点打上 `kubeport.scclabs.dev/suspected-hardware-fault: PreferNoSchedule` 软隔离污点触发运维巡检诊断。
- **容错历史日志独立留存**：由于每轮 Worker Pod 均携带精确的 `kubeport.scclabs.dev/attempt: "{attempt}"` 标签，VictoriaLogs 自动持久化归档已销毁旧轮次 Pod 的标准输出日志，用户在 `kp-apiserver` 或 `kpctl train logs <job> --attempt 1 --rank 3` 中可随时调阅任意历史崩溃轮次的遗言栈，互不覆盖。

### 4.3 后续演进规划（尚未内置于当前控制面）

以下高阶特性已在设计规划中（详见 [PRD 路线图](../../kubeport-cloud/docs/product/paratera-ai-cloud-prd.md)），当前 `apiserver/`、`cli/` 与 `modules/train` 尚未提供实现：
1. **交互式 Rank Shell 与 Hang 调用栈抓取（`:exec` / `:dumpStacks`）**：针对 NCCL Hang 的多 Rank 进程栈并发采集聚类尚未上线，目前可通过 `kpctl train logs <job>` 与集群监控排查。
2. **`BenchmarkSuite` 自动化二分法慢卡定位（`culpritNodes[]`）与 `TrainJobGroup` 滑动并发窗（`maxParallelism`）**：目前 `BenchmarkSuite` 按 `ladder[]` 顺序逐档跑完所有阶梯、`TrainJobGroup` 支持 `Sequential` / `Parallel` 两种调度模式。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `{job}-{r}.{job}-master.{ns}.svc` FQDN、`PodGroup` 注解与环境渲染、`trainpack.IsPodPreempted` 抢占识别、以及 `TrainJobGroup` `sweep` 笛卡尔积展开与 `BenchmarkSuite` 阶梯模板。
- **L1 EnvTest 集成测试**：验证单 Worker 失败后 `attempt` 重试、`suspectedBadNodes` 排除亲和性以及 `QUOTA_PREEMPTED` 诊断写入。
- **L2 Kind 多节点 E2E**：跑通基础 `TrainJob` 收敛闭环。

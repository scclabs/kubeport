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
        TJG["TrainJobGroup (超参网格 / 批量任务组)<br/>maxParallelism 滑动窗口 + Continue/FailFast"]
        BS["BenchmarkSuite (千卡集群验收向导)<br/>1. nccl-tests 通信矩阵 + 二分法慢卡定位<br/>2. 并行存储并发 Checkpoint 写吞吐<br/>3. 千卡 MFU 线性加速比与功耗稳定性"]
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
    train.go                      # 纯函数: MasterService、Worker FQDN、Kueue PodGroup 注解、四协议通信 Env、超参展开与压测模板
    fault.go                      # 纯函数: ClassifyWorkerFailure(pod, nodeEvents) 区分代码退出码错误与可自愈硬件/抢占异常
    sweep.go                      # 纯函数: 笛卡尔积超参展开与滑动并发窗口计算
    benchmark.go                  # 纯函数: 三类千卡压测阶梯模板渲染、结果日志结构化解析与二分法慢节点定位算法
  controller/
    trainjob_controller.go        # 整组成组创建、秒级止损清理、坏机上报隔离与 attempt 自愈状态机
    trainjobgroup_controller.go   # 批量任务组滑动窗口调度与汇总统计
    benchmarksuite_controller.go  # 阶梯压测顺序编排、二分法隔离子任务派发与验收报告回填
```

## 3. 完整 CRD Schema 字典契约（`train.scclabs.dev/v1alpha1`）

### 3.1 `TrainJobSpec` 与 `TrainJobStatus`

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.workspace` / `resourcePool` / `queue` | `string` | 必填 | 租户空间、专属/Spot 训练资源池与关联 `Queue`（映射 Kueue `LocalQueue`） |
| `spec.instanceType` | `string` | 必填 | 单 Worker 实例规格（`gpusPerNode` 自动对齐 `InstanceType.GPU`） |
| `spec.taskKind` | `string` | `Training\|DataPrep`（默认 `Training`） | 区分 GPU 分布式训练任务与纯 CPU 大规模数据清洗预处理任务 |
| `spec.framework` | `string` | `Enum=Torchrun;DDP;MPI;Ray` | 分布式启动协议（内置 Megatron / LLaMA-Factory / DeepSeek 快捷预设参数） |
| `spec.workers` | `int32` | `1`（`Min=1, Max=1024`） | 协同节点总数 |
| `spec.image` / `command[]` / `args[]` | `string` / `[]string` | 必填 | 训练镜像（准入强制校验 `Scopes` 含 `train` 且 `Inspection.Compatible == true`）与入口命令 |
| `spec.rdma` | `*bool` | 自动推导（8 卡整机且池开启 RDMA 时默认 `true`） | 自动挂载 `rdma/hca` 设备、`IPC_LOCK` 能力、`ulimit -l unlimited` 与非虚拟网卡自适应配置 |
| `spec.topologyAffinity` | `string` | `None\|PreferredToR\|RequiredToR`（默认 `PreferredToR`） | 联动 Kueue TAS（Topology-Aware Scheduling）优先将多 Worker 紧凑放置在同一接入交换机（Leaf Switch）下 |
| `spec.shmSize` | `*Quantity` | 实例请求内存的 `50%` | 大容量 POSIX 共享内存卷，支撑机内 NCCL SHM 通道与多进程 DataLoader |
| `spec.volumes[]` | `[]WorkloadVolume` | 7 类卷全对称支持 | 统一挂载 `sharedVolume`（代码与 Checkpoint 主盘）、`datasetVersion`、`modelVersion`、`publicData`、`objectMount` 等 |
| `spec.checkpoint` | `*CheckpointSpec` | 可选 | 声明 `mountPath`、`saveIntervalSteps` 与自动恢复环境变量 `KP_RESUME_FROM_CHECKPOINT` |
| `spec.maxRetries` | `int32` | `0`（生产推荐 `3`） | 硬件异常、节点掉线或 Spot 抢占时的整组自动容错重启最大次数 |
| `spec.isolateSuspectedNodes` | `bool` | `true` | 检测到致命硬件故障导致 Worker 崩溃时，是否自动上报并排斥该疑似坏节点参与后续 `attempt` 重试 |
| `spec.spotRequeuePolicy` | `*SpotRequeueSpec` | 可选 | Spot 模式下支持配置 `maxQueueSeconds`（单次最大排队时长）与 `maxRequeueCount` |
| `spec.maxRuntimeSeconds` / `suspend` | `int64` / `bool` | 可选 / `false` | 最大运行时长熔断保护与队列准入挂起开关 |
| `status.phase` | `string` | `Suspended\|Queued\|Pending\|Running\|Restarting\|Succeeded\|Failed` | 七态确定性训练状态机 |
| `status.attempt` | `int32` | 从 `1` 递增 | 当前运行轮次（注入 Pod 标签 `kubeport.scclabs.dev/attempt` 供容错历史日志按轮次归档检索） |
| `status.masterAddr` | `string` | `{job}-0.{job}-master.{ns}.svc:29500` | 对齐无头服务的标准可解析主节点通信端点 |
| `status.activeWorkers` / `readyWorkers` | `int32` | 控制器实时汇总 | 当前存活与已就绪 Worker 计数 |
| `status.suspectedBadNodes[]` | `[]string` | 控制器自动记录 | 历次容错中识别并自动避开的疑似硬件异常物理节点列表 |
| `status.attemptHistory[]` | `[]AttemptRecord` | 最多保留最近 10 轮 | 每轮容错历史摘要（起止时间、`exitCode`、故障节点、触发原因与关联日志查询选择器） |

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
   - 多节点 `TrainJob`（`workers > 1` 且配置了 `spec.queue`）自动在全部 Worker Pod 上写入 `kueue.x-k8s.io/queue-name`、`kueue.x-k8s.io/pod-group-name: {job}` 与 `kueue.x-k8s.io/pod-group-total-count: {W}`，并保持默认 `kube-scheduler`（不切换 `schedulerName`）；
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

### 4.3 原地登录 Worker 调试与一键分布式进程栈采集

针对大模型多机训练最棘手的“进程未退出但卡死在集合通信（NCCL Hang）零日志输出”排障场景，协同 `kp-apiserver` 与 `kpctl` 提供两项免侵入原地诊断原语：
1. **指定 Rank 原地交互调试（`kpctl train exec <job> --worker <rank> -- /bin/bash`）**：经 `kp-apiserver` 鉴权校验操作者具备该 `Workspace` `member+` 权限并签发 15 分钟短效 Ed25519 STS 令牌（且校验目标 Pod 确属该 `TrainingJob`，阻断进入非授权系统容器），经受控边缘通道打开目标 Worker 容器交互式排障 Shell，全程不对外暴露底层 `kube-apiserver`。
2. **一键全组进程调用栈快照采集（`POST /v1/workspaces/{ws}/trainingJobs/{job}:dumpStacks` / `kpctl train stackdump <job>`）**：并发向所有活跃 Worker 的主训练进程树非破坏性执行 Python/C++ 调用栈采样（优先 `py-spy dump --pid <trainer_pid> --native`，回退读取内核 `/proc/<pid>/stack` 与线程状态），自动按完全相同的调用栈指纹聚类分组（例如直观呈现：`Rank 0..62 卡在 dist.all_reduce，唯独 Rank 63 卡在 dataloader S3 读取`），5 秒内锁定慢节点或死锁代码行！

### 4.4 千卡集群专项验收压测套件（`BenchmarkSuite`）

补齐超算与智算集群交付阶段的自动化硬件验收刚需，内置三大类标准压测模型：

| 压测类别 (`spec.suiteType`) | 底层执行负载与阶梯编排 | 自动化诊断与产出报告 (`status.results[]`) |
| :--- | :--- | :--- |
| **1. `NCCLMatrix`（集合通信矩阵与二分法慢卡定位）** | 按 `[1, 2, 4, 8, 16, 32, 64, 128]` 节点阶梯自动编排 `all_reduce_perf` / `alltoall_perf`（`1G–8G` 消息块） | 提取每级峰值总线带宽 `busbw (GB/s)` 与达标率；**当全量（如 128 机）带宽低于基线阈值 `minPassBusBwGBps` 时，自动触发二分法隔离压测（左半 64 机 vs 右半 64 机递归折半），自动定位拖慢全场的异常慢节点或劣化光模块写入 `status.culpritNodes[]`**！ |
| **2. `ParallelStorageIO`（共享高性能存储极限 Checkpoint 压测）** | 多节点并发对 `SharedVolume` 执行模拟百 GB 分布式 Checkpoint 顺序写/随机读压测（`elbencho` / `fio` Direct I/O，绕过页缓存） | 输出聚合写吞吐（GB/s）、单节点最低吞吐、元数据创建 IOPS 与 P99 写延迟，验证千卡分钟级存盘能力 |
| **3. `LLMConvergenceBurnIn`（千卡线性加速比 MFU 与满载烤机）** | 基于固定种子标准大模型配置按单机基准与目标满配规模运行固定 Step 烤机训练 | 计算端到端吞吐 `Tokens/s/GPU`、**多机线性扩展效率（Scaling Efficiency %）**、算力有效利用率 **MFU %**，并联动可观测网关校验全程零 GPU 降频与零 ECC/Xid 报错 |

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `{job}-{r}.{job}-master.{ns}.svc` FQDN 与 MPI hostfile 生成、`PodGroup.minResources` 256 卡精确乘积计算、`ClassifyWorkerFailure` 对代码 `SyntaxError (Exit 1)` 与硬件 `Xid` 的准确分流、以及二分法慢节点定位状态机（128 节点中 1 台慢机仅需 $\lceil \log_2 128 \rceil = 7$ 轮折半精准锁定）。
- **L1 EnvTest 集成测试**：验证单 Worker `Failed` 时其余 $W-1$ 个活跃 Worker 在同一调谐周期被立即删除、验证 `suspectedBadNodes` 自动注入下一轮 `attempt=2` 的 `NodeAntiAffinity`、以及 `TrainJobGroup` `maxParallelism` 滑动窗口限流。
- **L2 Kind 多节点 E2E**：跑通 2 节点 CPU/模拟 GPU `Torchrun` 握手收敛闭环与阶梯 `BenchmarkSuite` 汇总写回。

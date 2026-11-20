# 分布式训练与千卡压测模块设计文档（`modules/train`）

- **API Group / Version**：`train.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `wutz/trainpilot`
- **底层生态协同**：[Volcano Scheduler (`PodGroup`)](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），从分布式同步训练的物理通信与调度约束出发，统一编排单机/多机训练（DDP / Torchrun / MPI / Ray）、超参网格实验组与大规模集群阶梯压测。

## 1. 第一性原理推导：大规模同步训练的四个本质物理约束

剥离高层训练框架的差异后，多节点 GPU 分布式训练在集群系统层受制于四个刚性物理定律：

1. **全有或全无的协同原子性（All-or-Nothing Co-Scheduling）**：同步数据并行/张量并行要求全部 $N$ 个 Rank 同时参与集合通信（`all_reduce` / `all_gather`）屏障握手。若已就绪的 $N-1$ 个节点因第 $N$ 个节点无卡而阻塞等待，不仅已分配的 GPU 空转浪费，两个互相等卡的并发大任务还会产生经典的**资源死锁（Deadlock）**。因此多机作业必须具备原子成组调度（Gang Scheduling）。
2. **确定性对等拓扑发现（Deterministic Rendezvous）**：无论底层运行 `torchrun`、`mpirun` 还是 `ray`，每个节点所需的启动原语完全同构——唯一的节点序号 `RANK` $\in [0, N-1]$、总规模 `WORLD_SIZE` $= N$，以及稳定的主节点协商端点 `MASTER_ADDR:MASTER_PORT`。无需为每种框架重复安装一套独立的第三方 Operator。
3. **通信带宽层级局部性（Hierarchical Interconnect Locality）**：机内 NVLink 带宽远高于跨机 RoCE/IB RDMA，而同一接入交换机（ToR）内延迟又低于跨汇聚层（Spine）转发。调度与网络配置必须直通 RDMA 硬件并遵循交换机拓扑亲和。
4. **大规模下的概率性硬件失效（Mean Time Between Failures）**：当节点规模扩展至百机千卡时，光模块闪断、HBM ECC 双比特错误或 Xid 掉卡从偶发异常变为高频事件。系统必须原生协同周期性持久化 Checkpoint、坏机隔离污点与确定性原地容器诊断。

`modules/train` 基于上述原语直接管理确定性 Worker Pod 阵列 `{job}-0 .. {job}-{N-1}` 与无头服务 `{job}-master`，以零重型外部依赖的控制环覆盖全部主流框架。

```mermaid
graph LR
    TJ["TrainJob<br/>(DDP / Torchrun / MPI / Ray)"] --> PG["Volcano PodGroup (可选渐进启用)<br/>minMember = Workers + 网络拓扑约束"]
    TJ --> Svc["Headless Service: {job}-master:29500"]
    TJ --> W0["Worker Rank 0: {job}-0<br/>(MASTER_ADDR={job}-0.{ns}.svc)"]
    TJ --> W1["Worker Rank 1: {job}-1"]
    TJ --> WN["Worker Rank N-1: {job}-{N-1}"]
    W1 -.NCCL / RoCE-IB RDMA.-> W0
    WN -.NCCL / RoCE-IB RDMA.-> W0

    TJG["TrainJobGroup<br/>(Sequential / Parallel + Sweep)"] -->|确定性笛卡尔积展开| TJ
    BS["BenchmarkSuite<br/>(8 -> 64 -> 256 -> 1024 规模阶梯)"] -->|逐级执行并度量线性扩展效率| TJ
```

## 2. CRD API 详细规范

源码位于 `apis/train/v1alpha1/types.go`，包含三个命名空间级资源：

### 2.1 `TrainJob`（分布式训练作业）

- **核心 Spec 字段**：
  - `workspace` / `resourcePool` / `queue` / `instanceType` / `priority`：绑定物理资源池、Kueue 队列与调度优先级。
  - `framework`：`DDP` | `MPI` | `Ray` | `Torchrun`。
  - `workers`：训练节点（Pod）数量，默认 `1`。
  - `image` / `command` / `args` / `env`：训练容器镜像与进程入口。
  - `rdma`：当 `rdma: true` 且 `workers > 1` 时，自动开启 `hostNetwork: true`、请求 `rdma/hca` 设备并注入 `NCCL_IB_HCA=mlx5` 与 `NCCL_SOCKET_IFNAME=eth0`。
  - `volumes[]`：支持挂载 `sharedVolume`、`datasetVersion`、`modelVersion`、`cloudDisk` 与原生 `pvc`（自动推导 `kp-{kind}-{name}` 持久化声明）。
  - `checkpoint`：声明式配置 Checkpoint 落盘共享卷（`volume`）、目录路径（`path`）、间隔（`intervalSeconds`）与保留份数（`keep`），通过 `KP_CHECKPOINT_*` 环境变量传递给训练进程。
  - `suspend` / `maxRuntimeSeconds`：队列挂起开关（回收运行态 Pod 但保留作业对象）与最大运行时长硬熔断阈值。
- **核心 Status 字段**：
  - `phase`：`Pending` | `Starting` | `Running` | `Succeeded` | `Failed` | `Paused`（严格遵循全员成功语义：仅当全部 `workers` 均以退出码 `0` 结束时标记 `Succeeded`；任一 Worker 失败即刻判定 `Failed` 避免残余节点空耗算力）。
  - `workers` / `activeWorkers` / `masterAddr` / `latestCheckpoint` / `startTime` / `completionTime`。

### 2.2 `TrainJobGroup`（批量任务组与超参网格展开）

- 支持 `mode: Sequential | Parallel` 编排一组实验任务；
- 纯函数 `trainpack.ExpandSweep` 对 `spec.sweep.envKeys` 及其取值列表求字典序稳定的笛卡尔积，生成确定性子作业名 `{group}-{member}-{k1}-{v1}...`（控制器重启幂等收敛，不重复派生），单组超参发散失败不影响同组其他试验继续执行。

### 2.3 `BenchmarkSuite`（集群网络与算力阶梯验收压测）

- 内置 `all-reduce`、`nccl-test`、`llama-pretrain`、`resnet`、`custom` 五类标准压测负载；
- 按 `spec.ladder`（如 `[8, 64, 256, 1024]`）逐级拉起 `TrainJob`，在 `status.results[]` 中记录每一规模阶梯的实测吞吐（`throughput`）、相对基准阶梯的线性加速比（`scalingEfficiency`）与门禁判定结果（`passed`），将集群网络与存储交付验收标准化为声明式资源。

## 3. 拓扑感知、容错自愈与原地诊断机制（深化补齐）

1. **机架与交换机拓扑亲和调度**：
   - 节点通过 LLDP 采集或运维配置标注 `topology.scclabs.dev/tor-switch`（接入交换机）与 `topology.scclabs.dev/pod-fabric`（汇聚域）；
   - 当集群安装 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 时，`PodGroup` 结合网络拓扑约束按“单机 NVLink $\rightarrow$ 同 ToR 交换机 $\rightarrow$ 同 Spine 汇聚单元”优先级紧凑放置 Worker，降低跨层交换机拥塞（未安装 Volcano 的轻量集群则通过 `RESTMapper` 自动降级直接创建 Pod）。
2. **硬件故障隔离与 Checkpoint 自愈续训**：
   - 节点侧硬件健康监控（GPU Double-Bit ECC Error、NVLink Link Down、Xid 致命错误）为异常节点打上隔离污点；
   - 控制器归档故障轮次退出摘要后驱逐残余 Worker，在健康节点重新拉起完整通信组，训练进程从 `KP_CHECKPOINT_PATH` 读取最近一次原子落盘的快照自动恢复迭代。
3. **零黑盒原地容器诊断**：
   - 每个 Rank 直接对应命名空间下确定性命名的标准 Pod `{job}-{rank}`，研发人员无需穿透多层嵌套 CRD 即可直接通过 `kpctl train exec {job}` 进入指定 Rank 采集进程调用栈或排查集合通信慢节点（Straggler）。

## 4. 深度测试验证矩阵（针对“待深度测试验证”补齐）

| 测试层级 | 验证场景 | 核心断言指标 |
| :--- | :--- | :--- |
| **纯函数单测 (`make test MOD=train`)** | `RendezvousEnv` Rank 环境变量生成、RDMA 触发条件（仅多机且显式开启时启用 `HostNetwork`）、`ExpandSweep` 确定性笛卡尔积、`Phase` 多节点聚合状态机、`BenchmarkPatterns` 参数渲染 | 100% 纯内存确定性断言通过 |
| **控制面集成测试 (`make test-integration`)** | 无 Volcano 环境优雅降级创建、`spec.suspend=true` 释放全部 Worker Pod、`maxRuntimeSeconds` 超时强制熔断、`TrainJobGroup` 子作业生命周期联动 | 基于 `envtest` 验证 OwnerReference 级联与状态收敛 |
| **真实集群 E2E (`make e2e`)** | 提交 `TrainJob` 完成训练进程并退出 `0` $\rightarrow$ 验证 `status.phase == Succeeded` 且 `MasterService` DNS 可达 | `hack/e2e/run.sh` 端到端自动化验证通过 |

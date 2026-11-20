# 分布式训练与千卡压测模块设计文档（`modules/train`）

- **API Group / Version**：`train.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `wutz/trainpilot`
- **底层生态协同**：[Volcano Scheduler (`PodGroup`)](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)、RoCE v2 / InfiniBand RDMA
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），统一编排单机/多机同步分布式训练（DDP / Torchrun / MPI / Ray）、超参网格任务组与千卡级集群阶梯验收压测。

## 1. 第一性原理推导：多节点同步训练的四大物理定律

1. **全有或全无的协同原子性（Gang Scheduling）**：同步训练要求全部 $N$ 个 Rank 同时通过集合通信屏障，必须确保 $N \times \text{InstanceType}$ 全量资源就绪后原子分配，防止部分节点占卡互锁。
2. **确定性对等拓扑发现（Deterministic Rendezvous）**：DDP、Torchrun、MPI、Ray 所需的底层拓扑信息完全同构（稳定主节点 FQDN、端口、`WORLD_SIZE`、`RANK`、`LOCAL_RANK`），通过原生确定性 Worker Pod 阵列即可统一承载，无需叠加多套重型第三方训练 Operator。
3. **存储与通信局部性（SHM / NVLink / RDMA / ToR Affinity）**：机内依赖大容量共享内存与 NVLink，跨机依赖 RoCE/IB RDMA 与接入交换机（ToR）紧凑亲和。
4. **大规模下的整组原子容错（Gang Failover & Epoch Tracking）**：百机千卡规模下硬件闪断不可避免，单个 Worker 异常退出必须立即终止整组残余节点、隔离故障机器并递增重试轮次（`attempt`）从最新 Checkpoint 原子拉起新通信组。

```mermaid
graph LR
    TJ["TrainJob<br/>(DDP / Torchrun / MPI / Ray)"] --> PG["Volcano PodGroup<br/>minMember = Workers<br/>minResources = Workers × Flavor"]
    TJ --> Svc["Headless Service: {job}-master"]
    TJ --> W0["Worker 0 (hostname={job}-0, subdomain={job}-master)<br/>FQDN: {job}-0.{job}-master.{ns}.svc"]
    TJ --> WN["Worker 1..N-1<br/>挂载 50% RAM 共享内存 + RDMA"]
    WN -.NCCL / RDMA Rendezvous.-> W0

    TJG["TrainJobGroup (Sweep)"] -->|并发度上限受控展开| TJ
    BS["BenchmarkSuite (Ladder)"] -->|逐级执行并解析吞吐| TJ
```

## 2. CRD API 详细规范

源码位于 `apis/train/v1alpha1/types.go`，包含 `TrainJob`、`TrainJobGroup` 与 `BenchmarkSuite` 三个命名空间级资源：

- **`TrainJobSpec` 核心字段**：`workspace`、`resourcePool`、`queue`、`instanceType`、`priority`、`framework`（`DDP` | `MPI` | `Ray` | `Torchrun`）、`workers`、`gpusPerNode`（自动从 `InstanceType.GPU` 推导注入 `NPROC_PER_NODE`）、`image`、`command`、`args`、`env`、`rdma`、`shmSize`、`volumes[]`（完整支持 `sharedVolume`、`cloudDisk`、`objectMount`、`publicData`、`datasetVersion`、`modelVersion`、`pvc` 七类统一挂载）、`checkpoint`、`maxRetries`（整组容错重启上限，默认 `0`）、`suspend`、`maxRuntimeSeconds`。
- **`TrainJobStatus` 核心字段**：`phase`、`attempt`（当前运行轮次，从 `1` 递增）、`workers`、`activeWorkers`、`masterAddr`、`latestCheckpoint`、`startTime`、`completionTime`、`failureReason`。

## 3. 不合理功能点审查与关键架构改进（Design Refinements）

经对现有源码（`trainpack/train.go` 与 `trainjob_controller.go`）逐行审查，发现并修正以下六项会影响多机真实运行的严重设计缺陷：

### 3.1 【重大改进一】修复 Headless Service DNS 无法解析的致命缺陷

- **原代码缺陷诊断**：`trainpack.MasterService` 创建了名为 `{job}-master` 的无头服务（`ClusterIP: None`），但未在 Worker Pod 上设置 `spec.hostname` 与 `spec.subdomain`，同时 `MasterAddr` 错误拼接为 `{job}-0.{ns}.svc:29500`。在标准 Kubernetes CoreDNS 规范中，Pod 不会生成 `{pod-name}.{ns}.svc` A 记录，多机 `torchrun` 连接 `MASTER_ADDR` 会 100% 失败报错 `Name or service not known`！
- **改进后的标准 DNS 契约**：
  1. 每个 Worker Pod 显式设置 `spec.hostname = "{job}-{rank}"` 且 `spec.subdomain = "{job}-master"`（与 Headless Service 同名），并添加 `publishNotReadyAddresses: true` 使所有 Rank 在初始化握手期即可相互正向/反向解析；
  2. `MASTER_ADDR` 精确修正为 **`{job}-0.{job}-master.{ns}.svc`**，MPI Hostfile 列表同步使用 `{job}-{i}.{job}-master.{ns}.svc`。

### 3.2 【重大改进二】修复 Volcano `PodGroup` `minResources` 假值导致的伪成组调度死锁

- **原代码缺陷诊断**：`trainpack.PodGroup` 将 `spec.minResources` 硬编码写死为 `cpu: "1", memory: "1Gi"`，完全没有计入 GPU 卡数与总节点资源！这导致 Volcano 调度器误以为 32 机 256 卡作业仅需 1 核 CPU 即可满足成组条件并提前放行部分 Pod 绑定节点，在集群剩余卡不足 256 张时依然产生严重的半组占卡死锁。
- **改进后的精确资源乘积公式**：
  $$\text{PodGroup.spec.minResources} = \text{Workers} \times \text{ResourceList}(\text{InstanceType})$$
  精确汇总总请求加速卡数（如 `nvidia.com/gpu: 256`）、总 CPU 核数、总内存与 `rdma/hca` 数量，并同步设置 `PodGroup` 注解关联至每个 Worker Pod（`scheduling.k8s.io/group-name: {job}`），同时避免在同一作业上混用相互冲突的 Kueue 与 Volcano 双重挂起门禁（启用 Kueue 时由 Kueue 管控 `TrainJob.spec.suspend` 准入，放行后由 Volcano 负责底层节点级原子成组与交换机拓扑亲和）。

### 3.3 【重大改进三】修复 `HostNetwork` 端口冲突、网卡名硬编码与共享内存缺失

1. **大容量 `/dev/shm` 与 `IPC_LOCK` 自动注入**：多机 NCCL 机内共享内存通道、PyTorch 多进程 `DataLoader` 以及 RDMA GPUDirect 内存注册分别要求大容量内存卷与锁定内存上限（`ulimit -l unlimited` / `IPC_LOCK`）。控制器为所有训练 Worker 默认挂载 `50%` 请求内存大小的 `medium: Memory` 共享内存卷，并在开启 `rdma: true` 时按需配置 RDMA 设备插件所需的内存锁定能力。
2. **消除 `HostNetwork` 端口碰撞与 `eth0` 假定**：
   - `HostNetwork: true` 仅在整机独占规格（如 8 卡整机）下启用；若特殊场景在同一宿主机调度多个 `HostNetwork` Worker，`MASTER_PORT` 根据作业名确定性哈希映射至高端口段 `29500–31500`；
   - 移除硬编码的 `NCCL_SOCKET_IFNAME=eth0`（物理裸金属服务器管理网常为 `bond0`、`eno1` 或 `ens*`，硬写 `eth0` 会导致 NCCL 初始化直接失败），改为由 `ResourcePool` 节点网络配置统一声明或采用排除虚拟网卡规则 `NCCL_SOCKET_IFNAME=^lo,docker,cilium,veth`。

### 3.4 【重大改进四】补齐整组原子容错重启状态机（Gang Restart & Straggler Cleanup）

- **原代码缺陷诊断**：早期实现一旦单个 Worker 失败就将 `TrainJob` 永久钉死在 `Failed`，但此时其余 $N-1$ 个仍在运行的健康 Worker Pod **并未被立即清理**，会继续阻塞在集合通信直至 `NCCL_TIMEOUT`（默认长达 10～30 分钟），白白空烧数百张 GPU！
- **改进后的快速止损与整组自愈机制**：
  1. **任一节点失败立即全组止损（Fail-Fast Gang Teardown）**：只要检测到任一 Worker 进入 `PodFailed`，控制器在同一轮调谐中立即并发删除其余全部活跃 Worker Pod，零秒释放算力；
  2. **可控自动续训（`maxRetries`）**：当失败原因为节点抢占驱逐、硬件 Xid 异常或瞬态网络错误且 `status.attempt <= spec.maxRetries` 时，控制器将旧轮次退出摘要归档、递增 `status.attempt`（标签 `kubeport.scclabs.dev/attempt` 同步更新供可观测模块按轮次隔离日志），在健康节点重新拉起完整 $N$ 节点通信组，从 `KP_CHECKPOINT_PATH` 自动续训。

### 3.5 `TrainJobGroup` 并发度限流保护（`maxParallelism`）

当用户配置多维 `sweep` 网格（例如 $5 \times 4 \times 3 = 60$ 组试验）且选择 `Parallel` 模式时，一次性向 APIServer 创建 60 个多机 `TrainJob` 会瞬间淹没队列。改进设计在 `TrainJobGroupSpec` 中引入 `maxParallelism`（默认 `4`）滑动窗口控制，始终维持不超过上限的活跃子作业数，并允许通过 `failurePolicy: Continue | FailFast` 控制子试验发散时的行为。

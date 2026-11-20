# 分布式训练与千卡压测模块设计文档（`modules/train`）

- **API Group / Version**：`train.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `https://github.com/wutz/trainpilot`
- **产品参考模型**：[算力牛 AIStudio 训练任务总览](https://docs.neogpu.com/ai-studio/)、[准备代码、数据与输出目录](https://docs.neogpu.com/ai-studio/job/prepare-code-data-output.html)、[准备并验证容器镜像](https://docs.neogpu.com/ai-studio/job/prepare-image.html)
- **底层生态协同**：[Volcano Scheduler (`PodGroup`)](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)、[Kubeflow Trainer](https://trainer.kubeflow.org/en/latest/operator-guides/job-scheduling/volcano.html)、[KubeRay](https://docs.ray.io/en/latest/cluster/kubernetes/k8s-ecosystem/volcano.html)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），统一编排单机/多机分布式训练（DDP / Torchrun / MPI / Ray）、批量任务组超参搜索与千卡级集群验收压测套件。

## 1. 设计理念：统一原生 Pod 拓扑而非碎片化 Operator 堆叠

在大模型训练场景中，若分别强依赖 PyTorchOperator、MPIOperator、RayOperator 等多套外部控制器，不仅会导致外部集成团队在部署时面临严重的 CRD 版本冲突，还会使日志流、原地排障与成组调度逻辑分裂为四套代码。

`modules/train` 继承并深化了原 `wutz/trainpilot` 的极简内聚设计：

1. **统一 Rank Pod + Headless Master Service 拓扑**：无论框架选择 `DDP`、`Torchrun`、`MPI` 还是 `Ray`，控制器均直接创建确定性命名的 Worker Pod（`{job}-0` 至 `{job}-{N-1}`）与一个指向 Rank 0 的无头服务 `{job}-master`，并通过 `trainpack.RendezvousEnv` 注入统一分布式通信环境变量（`MASTER_ADDR`、`MASTER_PORT=29500`、`WORLD_SIZE`、`RANK`、`LOCAL_RANK`）。
2. **渐进式成组调度（Gang Scheduling）与队列协同**：当 `workers > 1` 且集群安装了 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 时，自动创建 `scheduling.volcano.sh/v1beta1` `PodGroup`（`minMember: workers`），保证 64 机 512 卡任务全量就绪后再同时启动，彻底杜绝部分节点死锁占卡；若轻量化测试集群未安装 Volcano，通过 `RESTMapper` 自动优雅降级直接拉起 Worker Pod。同时自动写入 `kueue.x-k8s.io/queue-name` 标签无缝对接 `Queue` 配额排队。
3. **RDMA 高速集合通信自动直通**：当开启 `spec.rdma: true`（或选用 8 卡 RDMA `InstanceType`）且 `workers > 1` 时，自动启用 `hostNetwork: true`、请求 `rdma/hca` 扩展设备并注入 `NCCL_IB_HCA=mlx5` 与 `NCCL_SOCKET_IFNAME=eth0`。

```mermaid
graph LR
    TJ["TrainJob<br/>(DDP / Torchrun / MPI / Ray)"] --> PG["Volcano PodGroup<br/>(minMember = Workers)"]
    TJ --> Svc["Headless Service: {job}-master:29500"]
    TJ --> W0["Worker Rank 0: {job}-0<br/>(MASTER_ADDR={job}-0.{ns}.svc)"]
    TJ --> W1["Worker Rank 1: {job}-1"]
    TJ --> WN["Worker Rank N-1: {job}-{N-1}"]
    W1 -.NCCL / RDMA / Rendezvous.-> W0
    WN -.NCCL / RDMA / Rendezvous.-> W0

    TJG["TrainJobGroup<br/>(Sequential / Parallel + Sweep)"] -->|笛卡尔积展开| TJ
    BS["BenchmarkSuite<br/>(8 -> 64 -> 256 -> 1024 阶梯)"] -->|逐级创建并采集吞吐| TJ
```

## 2. CRD API 详细规范

源码位于 `apis/train/v1alpha1/types.go`，包含三个命名空间级 CRD：

### 2.1 `TrainJob`（分布式训练任务）

- **核心 Spec 字段**：
  - `workspace` / `resourcePool` / `queue` / `instanceType` / `priority`：多租户资源池、队列与调度优先级绑定。
  - `framework`：`DDP` | `MPI` | `Ray` | `Torchrun`。
  - `workers`：训练节点（Pod）数量，默认 `1`。
  - `image` / `command` / `args` / `env`：训练镜像与入口启动命令。
  - `rdma`：开启跨节点 RoCE / InfiniBand RDMA 集合通信加速。
  - `volumes[]`：支持直接挂载 `sharedVolume`、`datasetVersion`、`modelVersion`、`cloudDisk` 与原生 `pvc`（自动推导 `kp-{kind}-{name}` 持久化声明）。
  - `checkpoint`：声明式配置 Checkpoint 保存目标共享卷（`volume`）、目录路径（`path`，默认 `/mnt/shared/checkpoints`）、保存间隔（`intervalSeconds`）与保留份数（`keep`），并以 `KP_CHECKPOINT_*` 环境变量透传给训练脚本。
  - `suspend` / `maxRuntimeSeconds`：队列挂起开关（删除运行态 Pod 但保留队列位置）与最大运行时长硬熔断保护。
- **核心 Status 字段**：
  - `phase`：`Pending` | `Starting` | `Running` | `Succeeded` | `Failed` | `Paused`（仅当**全部** Worker Pod 均退出为 `Succeeded` 时整个作业才标记为 `Succeeded`；任一 Worker `Failed` 则快速判定作业失败）。
  - `workers` / `activeWorkers` / `masterAddr` / `latestCheckpoint` / `startTime` / `completionTime`。

### 2.2 `TrainJobGroup`（批量任务组与超参网格搜索）

- 支持 `mode: Sequential | Parallel` 编排一组异构或同构训练子任务；
- 内置 `spec.sweep` 超参网格展开器（`trainpack.ExpandSweep`）：对 `envKeys` 与候选值映射表求稳定字典序的笛卡尔积，生成确定性子任务名 `{group}-{member}-{k1}-{v1}...`（控制器重启后幂等复用，绝不重复派生子任务），且子任务仅通过 `Status` 汇总回写，单点超参试验失败不会阻塞整个实验组。

### 2.3 `BenchmarkSuite`（千卡集群阶梯验收压测套件）

- 面向新建算力集群交付或大规模训练前网络/存储健康体检，内置 `all-reduce`、`nccl-test`、`llama-pretrain`、`resnet`、`custom` 五种压测模式；
- 通过 `spec.ladder`（如 `[8, 64, 256, 1024]`）按阶梯自动拉起对应规模的压测作业，在 `status.results[]` 中结构化记录每一级的实测吞吐（`throughput`）、相对首级的线性加速比（`scalingEfficiency`）与门禁结论（`passed`）。

## 3. 拓扑感知、容错自愈与原地排障设计（深化补齐）

针对超大规模训练中的长周期稳定性痛点，在基础编排之上规划并完善三项增强机制：

1. **机架与交换机拓扑亲和调度**：物理节点通过 LLDPD / 运维脚本打上 `topology.scclabs.dev/tor-switch`（接入交换机）与 `topology.scclabs.dev/pod-fabric`（汇聚单元）标签；`TrainJob` 的 `PodGroup` 配置 Volcano Network Topology 约束，优先将同一任务的 Worker 紧凑调度至同一台 8 卡 NVLink 节点 $\rightarrow$ 同一 ToR 叶子交换机 $\rightarrow$ 同一 Spine 汇聚域，并将拓扑层级注入容器环境变量供通信库优化 Ring/Tree 构建。
2. **故障隔离与自动重跑（Fault Tolerance & Node Cordon）**：
   - 当宿主机 NVIDIA GPU Operator / Node Problem Detector 上报致命硬件故障（如不可恢复 ECC Double-Bit Error、NVLink 断链、Xid 79/48 掉卡）时，节点被打上疑似坏机污点；
   - 控制器保留故障批次的 Terminated Pod 容错日志摘要，清理残余 Worker Pod 后重新申请健康节点，训练脚本读取 `KP_CHECKPOINT_PATH` 下最新落盘 Checkpoint 自动续训。
3. **原地 Worker 调试与进程栈采集**：
   - 由于每个 Rank 就是命名空间下确定性命名的标准 Pod `{job}-{rank}`，算法工程师可直接使用 `kpctl train exec {job}`（或原生 `kubectl exec -it {job}-0 -n {workspace}`）进入卡死节点执行 `py-spy dump`、`gdb` 或 `nccl-tests` 单步诊断。

## 4. 深度测试验证矩阵（针对“待深度测试验证”补齐）

| 测试层级 | 验证场景 | 核心断言指标 |
| :--- | :--- | :--- |
| **纯函数单测 (`make test MOD=train`)** | `RendezvousEnv` Rank 0 与非 0 环境变量一致性、RDMA `HostNetwork` 触发条件（仅当 `rdma && workers > 1`）、`ExpandSweep` 多维参数笛卡尔积确定性排序、`Phase` 多 Worker 状态聚合状态机、`BenchmarkPatterns` 命令生成 | 全分支 100% 确定性断言通过 |
| **控制面集成测试 (`make test-integration`)** | 无 Volcano 环境下多 Worker 降级正常创建、设置 `spec.suspend=true` 回收全部 Worker Pod 并置 `Paused`、`maxRuntimeSeconds` 超时自动终止置 `Failed`、`TrainJobGroup` 展开创建子 `TrainJob` | `envtest` 真实 APIServer 状态机与 OwnerReference 级联验证 |
| **真实集群 E2E (`make e2e`)** | 提交 `TrainJob` 执行完整命令退出码 `0` $\rightarrow$ 校验 `status.phase == Succeeded` 及 `MasterService` 解析可达 | `hack/e2e/run.sh` 自动化端到端断言通过 |

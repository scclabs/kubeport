# 实验性功能提前架构设计：后训练强化学习编排（`modules/rl`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。强化学习（`rl`）模块作为面向大模型后训练（Post-Training）演进的实验性功能完成提前架构设计与原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.rl=false` 独立关闭。

- **API Group / Version**：`rl.scclabs.dev/v1alpha1`
- **协同底座契约**：`apis/rl`、`apis/sandbox`（仅通过 `SandboxClaim` 标准契约申请评测沙箱）、`apis/storage`（共享并行存储）

## 1. 第一性原理推导：三阶段异构角色解耦架构

在大模型强化学习（**GRPO**、**PPO**、多轮工具调用 **Agentic RL** 与具身 **VLA RL**）中，单步迭代包含计算特征完全正交的三个阶段：
1. **Rollout（采样生成池 — 显存带宽受限）**：运行高吞吐连续批处理推理引擎（vLLM / SGLang），支持独立扩缩容与单副本无状态恢复（`RestartPolicy: Always`）；
2. **Environment（交互评测池 — 不可信 CPU 沙箱）**：并发运行模型合成的待验证代码或工具动作，通过 `SandboxClaim` 隔离在纯 CPU 安全沙箱池中；
3. **Trainer（策略更新池 — 浮点算力与 RDMA 通信受限）**：独占 8 卡 NVLink + RoCE/IB RDMA 节点执行同步反向传播，并以零重启方式向 Rollout 池热同步最新策略权重。

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经审查实验版原型代码（`modules/rl/pkg/rlpack/rl.go`），识别并修正以下四项跨模块契约不一致与分布式死锁隐患：

### 2.1 【重大改进一】修复 `SharedVolumes` 卷命名契约不一致与 `Catalog` 挂载缺失

- **原原型缺陷诊断**：`rlpack.SharedVolumes` 直接将 `job.Spec.SharedVolumeName` 原样填入了 PVC `ClaimName`，而平台 `modules/storage` 约定的标准派生 PVC 名称为 `kp-sharedvolume-{sanitizedName}`，导致 `RLJob` 创建后因找不到 PVC 无法启动；同时 `RLJobSpec` 虽声明了 `datasetVersion` 与 `modelVersion`，却只注入了环境变量而未挂载对应的只读 PVC！
- **改进设计**：统一调用公共卷推导规则挂载 `kp-sharedvolume-{name}`、`kp-modelversion-{name}`（只读）与 `kp-datasetversion-{name}`（只读），并为 Rollout 与 Trainer 容器默认注入 `50%` 请求内存大小的 `medium: Memory` 共享内存卷，支撑张量并行 IPC 与 NCCL 机内通信。

### 2.2 【重大改进二】修复跨角色池分批准入引发的资源互锁（Cross-Pool Gang Deadlock）

- **原设计隐患**：一个 `RLJob` 同时申请 Rollout 池（如 4 台 4 卡）与 Trainer 池（如 4 台 8 卡）。若未做联合准入控制，在集群紧张时可能发生“作业 A 拿到了全部 Rollout 卡等 Trainer 卡，作业 B 拿到了全部 Trainer 卡等 Rollout 卡”的跨角色死锁！
- **改进后的联合原子准入契约**：
  1. 当集群启用 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 时，控制器为整个 `RLJob` 生成包含 `rollout` 与 `trainer` 双 `PodSet` 的单一联合 `Workload` 准入请求，确保两个角色池的配额同时满足才一并放行创建 Pod；
  2. 当集群启用 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 时，创建 `minMember = rollout.replicas + trainer.nodes` 且 `minResources` 精确汇总两类规格总和的联合 `PodGroup`。

### 2.3 【重大改进三】补齐多节点 Trainer Headless DNS 与资源池调度约束合成

- **标准主节点域名解析**：与 `TrainJob` 对齐，为多节点 Trainer 创建无头服务 `{job}-trainer`，并为每个 Trainer Pod 配置 `hostname: {job}-trainer-{rank}` 与 `subdomain: {job}-trainer`，使 `KP_RL_TRAINER_MASTER`（`{job}-trainer-0.{job}-trainer.{ns}.svc`）在 CoreDNS 中 100% 可解析；
- **独立资源池选择器合并**：`RolloutPod` 与 `TrainerPod` 分别合并各自指定的 `rollout.resourcePool` 与 `trainer.resourcePool` 节点选择器及污点容忍，确保采样池与训练池准确落入对应异构硬件分区。

### 2.4 【重大改进四】权重热同步原子性与陈旧度保护（Staleness Guard）

- **原子文件发布**：在 `shared-volume` 同步模式下，Trainer 必须先将新 Step 权重完整刷盘至临时目录 `step-{k}.tmp` 并执行 `fsync`，重命名为 `step-{k}` 后再以原子移动操作更新 `checkpoints/latest` 标记文件，防止 Rollout 读到写了一半的不完整权重崩溃；
- **最大策略滞后步数约束（`maxPolicyStaleness`）**：支持配置异步 RL 允许的最大策略步数差（默认 `0` 表示严格同步 On-Policy，设为 `1..K` 支持流水线异步采样），防止某个慢 Rollout 副本持续生产过期轨迹污染梯度。

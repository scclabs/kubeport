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

- **Runtime 与抢占 QoS（已实现）**：除三角色编排、`SharedVolumeName`（通过 `kubeutil` 安全共享卷解析）与 `KP_RL_*` 权重契约外，`RLJobSpec`（`apis/rl/v1alpha1/types.go`）已实现 **`spec.preemptible`**（经 `kubeutil.ApplyWorkloadQoS` 自动绑定 `kp-spot-opportunistic` 优先级与 `spot` 计费标签，支持弹性/借用池机会式运行）。

## 2. 后续架构演进规划（Design Refinements，尚未全量合入代码）

经审查实验版代码（`modules/rl/pkg/rlpack/rl.go`），记录以下三项待演进加固点与后续架构设计目标（其中 `SharedVolumeName` 统一使用共享卷投影规则，`DatasetVersion` / `ModelVersion` 仅作为 `KP_RL_DATASET` / `KP_RL_MODEL` 环境变量注入；跨角色联合准入与异步滞后步数尚未实现）：

### 2.1 【演进规划一】`ModelVersion` / `DatasetVersion` 独立只读 PVC 自动挂载与 `dshm` 注入

- **当前实现**：`rlpack` 挂载 `SharedVolumeName` 并通过 `KP_RL_MODEL` / `KP_RL_DATASET` 注入版本引用；
- **规划目标**：后续同步挂载只读模型/数据集版本 PVC，并为 Rollout 与 Trainer 默认注入 `50%` 内存 `emptyDir`（`dshm`）。

### 2.2 【演进规划二】跨角色池联合原子准入（Cross-Pool Gang Deadlock 防护）

- **当前实现**：`RLJobReconciler` 独立调谐 `rollout` Pod、`trainer` Pod 与环境 `SandboxClaim`；
- **规划目标**：当集群启用 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 时，为整个 `RLJob` 生成包含 `rollout` 与 `trainer` 双 `PodSet` 的单一联合 `Workload`（或 `PodGroup`）准入请求，确保两个角色池配额与拓扑容量同时满足后再一并放行。

### 2.3 【演进规划三】权重热同步原子性与陈旧度保护（Staleness Guard，规划字段）

- **原子文件发布**：在 `shared-volume` 同步模式下，建议 Trainer 将新 Step 权重刷盘至临时目录 `step-{k}.tmp` 执行 `fsync` 并原子重命名 `checkpoints/latest`；
- **最大策略滞后步数约束（规划字段 `maxPolicyStaleness`）**：后续在 `apis/rl/v1alpha1` 增加异步 RL 最大策略步数差字段，防止慢 Rollout 副本生产过期轨迹污染梯度。

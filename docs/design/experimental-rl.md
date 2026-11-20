# 实验性功能提前架构设计：后训练强化学习编排（`modules/rl`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。强化学习（`rl`）模块作为面向大模型后训练（Post-Training）演进的实验性功能完成提前架构设计与首版原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.rl=false` 独立关闭。

- **API Group / Version**：`rl.scclabs.dev/v1alpha1`
- **协同底座契约**：`apis/rl`、`apis/sandbox`（仅通过 `SandboxClaim` 标准 CRD 契约调用评测环境池）、`apis/storage`（共享并行存储）

## 1. 第一性原理推导：为什么同构 `TrainJob` 无法高效承载现代大模型 RL？

在大模型推理强化学习（如 **GRPO**、**PPO**、多轮工具交互 **Agentic RL** 与具身 **VLA RL**）中，单步优化迭代由计算特征完全正交的三个阶段闭环组成。若强行将其塞入同构 `TrainJob` 的对等 Worker 中，会产生严重的物理资源错配与安全风险：

1. **三阶段硬件瓶颈截然不同（Compute vs. Memory-Bandwidth vs. Untrusted CPU）**：
   - **Rollout（自回归轨迹采样池）**：受限于显存带宽（Memory-Bandwidth Bound），具有明显长尾效应（少数超长思维链拖慢整批完成时间），适合运行高吞吐连续批处理推理引擎（vLLM / SGLang），且支持独立水平扩缩容与单副本无状态重启（`RestartPolicy: Always`）；
   - **Environment（交互执行与奖励验证池）**：在代码生成单元测试、数学形式化证明或终端工具执行场景下，模型输出的动作与代码属于**完全不可信输入**，需要大量高并发纯 CPU 强隔离沙箱并行执行打分，绝不能在挂载了核心权重的 GPU 训练节点内直接裸跑；
   - **Trainer / Learner（策略梯度更新池）**：受限于浮点算力与跨节点集合通信带宽（Compute & RDMA Interconnect Bound），必须独占 8 卡 NVLink + RoCE/IB RDMA 整机运行 FSDP / Megatron 同步反向传播。
2. **高频在线策略权重热同步（Zero-Restart Weight Synchronization）**：On-Policy / Near-On-Policy 算法要求 Trainer 每更新一次参数，必须立即将最新策略权重广播至所有 Rollout 实例，且**权重刷新必须在进程内热更新，绝不能引发 Rollout Pod 重建与 CUDA 上下文重新初始化**。

## 2. 三角色池异构解耦架构设计（`RLJob`）

`modules/rl` 将强化学习作业抽象为单一声明式 `RLJob` CR（短名称 `rlj`），由 `RLJobReconciler` 独立编排三个异构角色池，并通过纯函数层 `modules/rl/pkg/rlpack` 注入统一的拓扑发现与权重同步契约：

```mermaid
graph TB
    RLJ["RLJob CR (verl / openrlhf / custom-ray)<br/>algorithm: grpo | ppo | dpo | agentic"]

    subgraph "Role 1: Rollout 采样生成池 (显存带宽优化池)"
        RService["Service: {job}-rollout.{ns}.svc:8000"]
        RPods["Rollout Pods: {job}-rollout-0..N-1<br/>(vLLM / SGLang, RestartPolicy=Always)"]
        RService --> RPods
    end

    subgraph "Role 2: Environment 交互评测池 (可选, 零跨模块代码耦合)"
        Claim["SandboxClaim: {job}-env<br/>(委托 sandbox.scclabs.dev 热池毫秒级分配)"]
        Reward["可选外部判分服务 Reward URL"]
    end

    subgraph "Role 3: Trainer 策略更新池 (8卡 RDMA 训练池)"
        TPods["Trainer Pods: {job}-trainer-0..M-1<br/>(HostNetwork RDMA, RestartPolicy=Never)"]
    end

    SV["SharedVolume (/kp-shared)<br/>checkpoints/ + checkpoints/latest 原子同步信标"]

    RLJ --> RService
    RLJ -->|仅创建标准 SandboxClaim 对象| Claim
    RLJ --> TPods

    TPods <-->|1. 请求批量轨迹采样| RService
    TPods <-->|2. 提交生成代码/动作至隔离沙箱评测| Claim
    TPods -.->|可选奖励模型打分| Reward
    TPods -->|3a. shared-volume 模式: 落盘并原子更新 latest| SV
    SV -->|监听 latest 热重载参数| RPods
    TPods <==>|3b. nccl / http 模式: 跨池高速流式广播参数| RPods
```

## 3. CRD API 模型与核心契约定义

源码见 `apis/rl/v1alpha1/types.go` 与 `modules/rl/pkg/rlpack/rl.go`：

### 3.1 `RLJobSpec` 三角色规格定义

- **全局作业属性**：
  - `workspace`、`framework`（`verl` | `openrlhf` | `custom-ray`）、`algorithm`（`grpo` | `ppo` | `dpo` | `agentic`，默认 `grpo`）；
  - `sharedVolumeName`、`datasetVersion`、`modelVersion`、`maxRuntimeSeconds`（到达时间上限时因有效策略快照已落盘而优雅收敛至 `Succeeded`）、`suspend`。
- **`rollout`（`RLRolloutRoleSpec`）**：独立声明推理容器镜像、`resourcePool`、`instanceType`、`replicas` 与单实例张量并行卡数 `gpusPerReplica`。
- **`environment`（`*RLEnvRoleSpec`，可选）**：声明目标 `sandboxPool`、并发评测槽位数 `concurrency`（默认 `32`）、单回合最大交互步数 `maxStepsPerEpisode`（默认 `16`）及可选 `rewardServiceURL`。
- **`trainer`（`RLTrainerRoleSpec`）**：声明训练镜像、RDMA `resourcePool`、`instanceType`、`nodes` 节点数及权重同步协议 `weightSync`（`shared-volume` | `nccl` | `http`）。

### 3.2 统一权重同步环境变量契约（`rlpack.WeightSyncEnv`）

为防止配置非法同步协议导致 Rollout 静默使用过期策略采样（Off-Policy 退化），`rlpack.WeightSyncEnv` 在创建任何 Pod 前静态校验枚举合法性，并向各角色注入确定性契约变量：

| 环境变量名 | 契约语义说明 | 跨角色协同作用 |
| :--- | :--- | :--- |
| `KP_RL_JOB` / `KP_RL_FRAMEWORK` / `KP_RL_ALGORITHM` | 作业标识、框架与算法类型 | 驱动入口自适应初始化 |
| `KP_RL_WEIGHT_SYNC` | `shared-volume` \| `nccl` \| `http` | 选择文件信标同步或网络直传权重广播通道 |
| `KP_RL_SHARED_DIR` / `KP_RL_CHECKPOINT` | 共享并行存储根目录与权重目录 | 统一策略快照与经验回放落盘位置 |
| `KP_RL_SYNC_MARKER` | 最新已完成 Step 的原子标记文件路径 | Trainer 原子改名写入最新 Step，Rollout 监听文件变更执行显存内权重热替换 |
| `KP_RL_ROLLOUT_HOST` / `KP_RL_ROLLOUT_PORT` | `{job}-rollout.{ns}.svc` 与 `8000` | Trainer 发现并调用采样生成池端点 |
| `KP_RL_TRAINER_MASTER` / `KP_RL_TRAINER_RANK` | `{job}-trainer-0.{ns}.svc` 与节点 Rank | 多机 Trainer 组建 RDMA 集合通信环 |
| `KP_RL_ENV_SANDBOX_POOL` / `KP_RL_ENV_CONCURRENCY` | 目标安全沙箱池与并发度上限 | Agentic RL 训练循环并发驱动评测环境 |

## 4. 状态收敛与后续演进方向

1. **三角色联合就绪门禁**：`RLJobStatus` 独立维护 `RolloutReady`、`TrainerReady`、`EnvReady` 状态位与 `Conditions`，仅当全部启用角色就绪后顶层 `phase` 才进入 `Running`；任一 Trainer 节点异常退出即刻置为 `Failed` 释放全组资源。
2. **后续演进规划**：
   - **采样阶段潮汐弹性伸缩**：在长思维链生成瓶颈期利用可抢占空闲池动态扩容 `rollout.replicas`，梯度归约期自动缩回；
   - **跨池 RDMA 显存直传广播**：打通 Trainer HBM 经 RoCE 网络向 Rollout HBM 的零磁盘落地亚秒级参数广播。

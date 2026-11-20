# 实验性功能提前架构设计：后训练强化学习编排（`modules/rl`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。强化学习（`rl`）模块作为面向大模型后训练（Post-Training）演进的实验性功能完成提前架构设计与首版原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.rl=false` 独立关闭。

- **API Group / Version**：`rl.scclabs.dev/v1alpha1`
- **参考框架与案例**：[算力牛 AIStudio 中 verl 与 RLinf GRPO/PPO 分布式强化学习实践](https://docs.neogpu.com/ai-studio/)、[RLinf 异构训练与在线评测架构](https://rlinf.readthedocs.io/zh-cn/latest/rst_source/resources/release_v0.4.html)
- **协同底座契约**：`apis/rl`、`apis/sandbox`（仅通过 `SandboxClaim` API 契约调用环境评测池）、`apis/storage`（共享并行存储）

## 1. 为什么传统 `TrainJob` 无法高效承载现代大模型强化学习？

在大模型推理强化学习（如 DeepSeek-R1 范式的 **GRPO**、经典 **PPO**、以及多轮代码编译/工具调用 **Agentic RL** 和具身 **VLA RL**）中，单次迭代包含截然不同的三个计算阶段，若强行塞进同构 `TrainJob` 的对等 Worker 中会产生严重的算力错配与安全隐患：

1. **计算特征高度异构**：
   - **Rollout（轨迹采样生成池）**：属于高并发自回归解码负载（Memory-Bandwidth Bound），适合运行 [vLLM](https://docs.vllm.ai/) 或 SGLang 推理引擎，甚至可调度至按量弹性池或推理优化卡（如 L40S / H20），且副本需要支持独立水平扩缩容与节点故障无感自愈（`RestartPolicy: Always`）；
   - **Environment（交互环境与奖励验证池）**：在数学证明、代码执行评测（SWE-bench）或浏览器 Agent 交互中，模型生成的代码属于**不可信输入**，需要成百上千个高并发纯 CPU 强隔离安全沙箱执行编译与单测打分，绝不能在挂载了共享模型权重的昂贵 GPU 训练容器内直接裸跑；
   - **Trainer / Learner（策略梯度更新池）**：属于计算与通信密集型负载（Compute & Interconnect Bound），需要独占 8 卡 NVLink + RoCE/IB RDMA 训练节点运行 FSDP / Megatron 反向传播。
2. **高频策略权重热同步诉求**：每完成一个优化 Step，Trainer 更新后的新策略权重必须迅速同步至所有 Rollout 推理实例以保证 On-Policy 采样有效性，且**权重刷新绝不能导致 Rollout Pod 重启重建**。

## 2. 三角色池异构协同架构设计（`RLJob`）

`modules/rl` 将强化学习作业一等公民化为单个声明式 `RLJob` CR（短名称 `rlj`），由 `RLJobReconciler` 统一协调三个独立生命周期的角色池，并通过纯函数层 `modules/rl/pkg/rlpack` 注入标准化权重同步与发现契约：

```mermaid
graph TB
    RLJ["RLJob CR (verl / openrlhf / custom-ray)<br/>algorithm: grpo | ppo | dpo | agentic"]

    subgraph "Role 1: Rollout 采样生成池 (推理资源池)"
        RService["Service: {job}-rollout.{ns}.svc:8000"]
        RPods["Rollout Pods: {job}-rollout-0..N-1<br/>(vLLM / SGLang, RestartPolicy=Always)"]
        RService --> RPods
    end

    subgraph "Role 2: Environment 交互评测池 (可选, 零模块耦合)"
        Claim["SandboxClaim: {job}-env<br/>(委托 sandbox.scclabs.dev 热池毫秒级分配)"]
        Reward["外部可选 Reward Model URL"]
    end

    subgraph "Role 3: Trainer 策略更新池 (8卡 RDMA 训练池)"
        TPods["Trainer Pods: {job}-trainer-0..M-1<br/>(HostNetwork RDMA, RestartPolicy=Never)"]
    end

    SV["SharedVolume (/kp-shared)<br/>checkpoints/ + checkpoints/latest 同步信标"]

    RLJ --> RService
    RLJ -->|仅通过 API 创建 Claim, 不触碰底层沙箱实现| Claim
    RLJ --> TPods

    TPods <-->|1. 请求采样轨迹| RService
    TPods <-->|2. 提交代码/工具动作验证奖励| Claim
    TPods -.->|可选打分| Reward
    TPods -->|3a. shared-volume 模式: 落盘权重并原子更新 latest| SV
    SV -->|轮询读取新 Step 热重载权重| RPods
    TPods <==>|3b. nccl / http 模式: 内存流式广播参数| RPods
```

## 3. CRD API 模型与核心契约定义

源码见 `apis/rl/v1alpha1/types.go` 与 `modules/rl/pkg/rlpack/rl.go`：

### 3.1 `RLJobSpec` 三角色规格定义

- **顶层控制字段**：
  - `workspace`、`framework`（`verl` | `openrlhf` | `custom-ray`）、`algorithm`（`grpo` | `ppo` | `dpo` | `agentic`，默认 `grpo`）；
  - `sharedVolumeName`（统一挂载至各角色容器 `/kp-shared`）、`datasetVersion`（提示词/轨迹语料版本）、`modelVersion`（初始策略基座 Checkpoint）、`maxRuntimeSeconds`（到达预算后因已落盘有效 Checkpoint 而优雅置为 `Succeeded`）、`suspend`。
- **`rollout`（`RLRolloutRoleSpec`）**：指定推理镜像、独立 `resourcePool`、`instanceType`、`replicas` 与单副本跨卡张量并行度 `gpusPerReplica`。
- **`environment`（`*RLEnvRoleSpec`，可选）**：指定目标 `sandboxPool`、并发评测度 `concurrency`（默认 `32`）、单回合最大交互步数 `maxStepsPerEpisode`（默认 `16`）及可选外部奖励服务 `rewardServiceURL`。
- **`trainer`（`RLTrainerRoleSpec`）**：指定训练镜像、RDMA 训练池 `resourcePool`、`instanceType`、`nodes` 节点数及权重同步协议 `weightSync`（`shared-volume` | `nccl` | `http`）。

### 3.2 统一权重热同步环境变量契约（`rlpack.WeightSyncEnv`）

为屏蔽底层同步通道差异并防止因配置不支持的同步模式导致模型静默使用陈旧权重训练（Off-Policy 退化），`rlpack.WeightSyncEnv` 在创建任何 Pod 前严格校验 `weightSync` 枚举，并向所有角色统一注入契约环境变量：

| 环境变量名 | 注入值说明 | 角色协同用途 |
| :--- | :--- | :--- |
| `KP_RL_JOB` / `KP_RL_FRAMEWORK` / `KP_RL_ALGORITHM` | 作业名、框架与算法标识 | 框架初始化驱动入口自动适配 |
| `KP_RL_WEIGHT_SYNC` | `shared-volume`（默认基准实现）\| `nccl` \| `http` | 指示 Trainer 与 Rollout 采用对应的权重广播通道 |
| `KP_RL_SHARED_DIR` / `KP_RL_CHECKPOINT` | `/kp-shared` 与 `/kp-shared/checkpoints` | 统一策略权重与 Replay Buffer 落盘根目录 |
| `KP_RL_SYNC_MARKER` | `/kp-shared/checkpoints/latest` | Trainer 每完成一步原子写入最新 Step 编号，Rollout 轮询该文件无重启热加载新权重 |
| `KP_RL_ROLLOUT_HOST` / `KP_RL_ROLLOUT_PORT` | `{job}-rollout.{ns}.svc` 与 `8000` | Trainer 向生成池发起批量异步采样请求的服务发现地址 |
| `KP_RL_TRAINER_MASTER` / `KP_RL_TRAINER_RANK` | `{job}-trainer-0.{ns}.svc` 与节点序号 | 多机 Trainer 间建立 NCCL/RDMA 集合通信组 |
| `KP_RL_ENV_SANDBOX_POOL` / `KP_RL_ENV_CONCURRENCY` | 目标沙箱池与并发度 | Agentic RL 框架并发调度安全评测沙箱 |

## 4. 状态观测与后续演进路线

1. **三角色独立就绪门禁**：`RLJobStatus` 分别维护 `RolloutReady`、`TrainerReady`、`EnvReady` 三个布尔状态与独立 `Conditions`，仅当所有启用的角色池全部就绪时作业顶层 `phase` 才进入 `Running`（任一 Trainer 节点失败立即置为 `Failed` 防空转浪费算力），并以 `20s` 周期采样汇总当前 `step/totalSteps`、`lastWeightSyncTime` 与 `metrics`（Reward 均值、KL 散度、吞吐率）。
2. **演进规划（Beta 阶段目标）**：
   - **跨池弹性 Rollout 扩缩容**：利用夜间或推理池潮汐空闲算力动态倍增 `rollout.replicas` 加速长思维链（CoT）采样阶段，进入梯度更新阶段再自动释放；
   - **RDMA 零拷贝权重广播（NCCL Broadcast / Mooncake 集成）**：针对千亿参数 MoE 模型，打通 Trainer GPU 显存经 RoCE 网络向 Rollout GPU 显存的亚秒级直传热更新。

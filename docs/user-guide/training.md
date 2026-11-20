# 用户使用指南（四）：分布式训练任务、超参任务组与千卡压测

本指南介绍如何在 KubePort 中准备并提交单机与多机分布式训练作业（`TrainJob`）、批量超参网格搜索任务组（`TrainJobGroup`）以及集群规模验收压测套件（`BenchmarkSuite`）。

## 1. 提交训练任务前的四项准备准则

借鉴 [算力牛准备训练任务最佳实践](https://docs.neogpu.com/ai-studio/job/prepare-code-data-output.html) 与 [准备并验证容器镜像规范](https://docs.neogpu.com/ai-studio/job/prepare-image.html)，在提交大规模分布式作业前建议遵循以下原则：

1. **代码、数据与环境在开发机阶段落盘就绪**：训练 Worker 启动后应纯粹执行高吞吐矩阵计算，**严禁在训练启动脚本中现场在线拉取依赖包或公网代码库**（百台节点并发拉取极易因单点网络抖动导致全组失败空烧卡时）。请先在开发机调试通过并通过 `ImageBuild` 固化为私有镜像。
2. **核验镜像架构与非阻塞 `Entrypoint`**：确认镜像为目标节点匹配的硬件架构，且镜像自身的 `ENTRYPOINT` 未写死阻塞式常驻进程而覆盖 `TrainJob.spec.command`。
3. **集成周期性 Checkpoint 保存与自动续训逻辑**：长周期训练务必配置 `spec.checkpoint` 将模型与优化器状态保存至 `SharedVolume`（训练脚本可直接读取平台注入的 `KP_CHECKPOINT_PATH` 环境变量），并在启动时自动检测最新 Checkpoint 恢复训练。
4. **先单机试跑、再多机放量**：先以 `workers: 1` 验证数据读取、显存水位与日志输出正常，再扩展至多节点规模。

## 2. 四种主流分布式框架启动范式（`TrainJob`）

KubePort 控制器为所有 Worker Pod（Rank `0` 至 `N-1`）统一注入以下标准分布式通信环境变量，无需手工计算节点 IP：
- `MASTER_ADDR`：指向 Rank 0 节点的无头服务稳定域名 `{job}-0.{workspace}.svc`；
- `MASTER_PORT`：固定为 `29500`；
- `WORLD_SIZE`：总 Worker 节点数（`spec.workers`）；
- `RANK`：当前节点全局序号（`0 .. WORLD_SIZE-1`）；
- `NCCL_IB_HCA=mlx5`（当开启 `rdma: true` 时自动注入并启用 `HostNetwork`）。

### 2.1 PyTorch DDP / FSDP / Megatron（`framework: Torchrun` 或 `DDP`）

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: TrainJob
metadata:
  name: llama3-70b-pretrain
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "LLaMA3-70B 4机32卡预训练"
  framework: Torchrun
  image: harbor.kubeport.internal/team-nlp/megatron-lm:cuda12.4
  resourcePool: h800-prod
  queue: team-nlp-high
  instanceType: gpu-h800-8x
  workers: 4
  rdma: true
  maxRuntimeSeconds: 604800
  command: ["torchrun"]
  args:
    - "--nnodes=$(WORLD_SIZE)"
    - "--node_rank=$(RANK)"
    - "--nproc_per_node=8"
    - "--rdzv_backend=c10d"
    - "--rdzv_endpoint=$(MASTER_ADDR):$(MASTER_PORT)"
    - "pretrain_gpt.py"
  volumes:
    - kind: sharedVolume
      name: shared-lustre
    - kind: datasetVersion
      name: fineweb-edu-v1
      readOnly: true
  checkpoint:
    volume: shared-lustre
    intervalSeconds: 3600
    keep: 5
```

### 2.2 Ray 分布式训练与数据处理（`framework: Ray`）

在 `Ray` 模式下，Rank `0` 作为 Ray Head 节点启动（`ray start --head --port=6379`）并运行入口 Driver 脚本，其余 `RANK > 0` 节点连接到 `${MASTER_ADDR}:6379` 组成作业专属 Ray 集群，适用于大规模多模态数据预处理、LLaMA-Factory Ray 模式或分布式后训练。

### 2.3 MPI 高性能算子与 DeepSpeed 任务（`framework: MPI`）

在 `MPI` 模式下，各 Worker 基于确定性 Pod DNS `{job}-{0..N-1}.{workspace}.svc` 构建节点列表并由 Rank `0` 发起多机并行计算。

## 3. 运行观测、日志追踪与原地 Worker 排障

```console
# 提交训练任务
$ kpctl --workspace team-nlp train submit -f trainjob.yaml

# 查看训练任务列表、当前活跃 Worker 数与阶段状态
$ kpctl --workspace team-nlp train list
$ kpctl --workspace team-nlp train get llama3-70b-pretrain

# 流式查看训练实时标准输出日志
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain

# 遇到多机集合通信卡死或吞吐骤降时，原地进入运行态 Worker 诊断
$ kpctl --workspace team-nlp train exec llama3-70b-pretrain

# 提前终止任务
$ kpctl --workspace team-nlp train stop llama3-70b-pretrain
```

## 4. 批量任务组与超参网格搜索（`TrainJobGroup`）

当需要对比多组学习率（`LR`）与批大小（`BATCH_SIZE`）组合时，无需手工编写多份清单，直接提交带 `sweep` 网格定义的 `TrainJobGroup`（支持 `Parallel` 并发或 `Sequential` 顺序执行）：

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: TrainJobGroup
metadata:
  name: qwen-lr-sweep
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "Qwen 微调超参网格搜索 (3×2=6组)"
  mode: Parallel
  sweep:
    envKeys: ["LR", "BATCH_SIZE"]
    values:
      LR: ["1e-5", "2e-5", "5e-5"]
      BATCH_SIZE: ["64", "128"]
  jobs:
    - name: sft
      trainJob:
        workspace: team-nlp
        framework: Torchrun
        image: harbor.kubeport.internal/team-nlp/qwen-train:v1
        resourcePool: h800-prod
        instanceType: gpu-h800-4x
        workers: 1
        command: ["python", "train_sft.py"]
```

控制器将按确定性字典序自动展开创建 6 个独立 `TrainJob`，并在 `status.succeededJobs` / `status.failedJobs` 中实时汇总实验进度。

## 5. 一键执行千卡集群阶梯压测（`BenchmarkSuite`）

在新算力池投产验收或大任务启动前，可通过 `kpctl train benchmark -f benchmark.yaml` 按阶梯自动运行集合通信与标准预训练线性度门禁测试：

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: BenchmarkSuite
metadata:
  name: h800-fabric-acceptance
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "H800 RoCE 网络阶梯集合通信验收"
  pattern: nccl-test
  image: harbor.kubeport.internal/public/nccl-tests:2.23-cuda12.4
  resourcePool: h800-prod
  instanceType: gpu-h800-8x
  ladder: [2, 8, 32, 128]
  rdma: true
  durationSeconds: 600
  reportVolume: shared-lustre
```

压测完成后，`BenchmarkSuite.status.results[]` 直接输出每一阶梯的实测带宽/算力吞吐（`throughput`）、线性扩展效率（`scalingEfficiency`）与门禁通过状态（`passed`）。

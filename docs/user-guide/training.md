# 用户使用指南（四）：分布式训练任务、超参任务组与千卡压测

本指南介绍如何在 KubePort 中提交单机与多机同步分布式训练作业（`TrainJob`）、声明式超参网格实验组（`TrainJobGroup`）以及集群规模交付验收压测套件（`BenchmarkSuite`）。

## 1. 大规模分布式训练的四项工程准则

从多机同步计算的第一性原理出发，在提交多节点训练前建议严格核验以下四项条件：

1. **运行环境静态封包，禁止训练期动态联网装包**：百台 Worker 节点同时执行在线 `pip install` 或克隆外部仓库极易因单节点网络超时拖垮整个通信组。所有依赖应先在 `DevBox` 验证并通过 `ImageBuild` 固化为不可变镜像。
2. **核验镜像架构与非阻塞 `Entrypoint`**：确保镜像架构与目标资源池一致，且基础镜像未将 `ENTRYPOINT` 硬编码为常驻阻塞脚本从而吞没 `TrainJob.spec.command`。
3. **实现幂等 Checkpoint 刷盘与自动续训**：长周期任务务必配置 `spec.checkpoint` 指向共享并行卷（训练代码直接读取 `KP_CHECKPOINT_PATH`），在入口自动加载最近一次完整快照以抵御大规模集群偶发硬件中断。
4. **单节点冒烟后再放量扩展**：先以 `workers: 1` 核验数据吞吐、单卡显存峰值与梯度通信无误，再横向放大 `workers` 规模。

## 2. 主流分布式训练框架提交范式（`TrainJob`）

控制器为所有 Worker Pod（`{job}-0` 至 `{job}-{N-1}`）自动注入标准分布式协商环境变量：
- `MASTER_ADDR`：指向 Rank 0 的无头服务确定性域名 `{job}-0.{workspace}.svc`；
- `MASTER_PORT`：默认 `29500`；
- `WORLD_SIZE`：总节点数 `spec.workers`；
- `RANK`：当前节点序号 `0 .. WORLD_SIZE-1`；
- 当 `rdma: true` 且 `workers > 1` 时，自动开启 `HostNetwork`、申请 `rdma/hca` 设备并注入 `NCCL_IB_HCA=mlx5`。

### 2.1 PyTorch DDP / FSDP / Megatron-LM（`framework: Torchrun` 或 `DDP`）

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
  resourcePool: h800-rdma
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

### 2.2 Ray 分布式训练与异构流水线（`framework: Ray`）

在 `Ray` 模式下，Rank `0` 自动作为 Ray Head 启动并执行入口脚本，其余 `RANK > 0` Worker 自动注册至 `${MASTER_ADDR}:6379` 组建作业级专属 Ray 集群，适用于在线多模态数据流水线或基于 Ray 编排的后训练框架。

### 2.3 MPI 集合通信与 DeepSpeed 作业（`framework: MPI`）

在 `MPI` 模式下，各节点依托确定性 Pod DNS `{job}-{0..N-1}.{workspace}.svc` 构建 Hostfile，由 Rank `0` 统一拉起多机算子进程。

## 3. 作业状态追踪与原地容器诊断

```console
# 提交训练作业并查看状态
$ kpctl --workspace team-nlp train submit -f trainjob.yaml
$ kpctl --workspace team-nlp train list
$ kpctl --workspace team-nlp train get llama3-70b-pretrain

# 流式追踪实时训练标准输出
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain

# 出现集合通信挂起或吞吐掉速时，直接进入运行态 Worker 现场采集调用栈
$ kpctl --workspace team-nlp train exec llama3-70b-pretrain

# 停止并回收作业全部计算节点
$ kpctl --workspace team-nlp train stop llama3-70b-pretrain
```

## 4. 声明式超参网格搜索（`TrainJobGroup`）

需要系统对比多维超参数（如学习率与批大小笛卡尔积组合）时，提交带 `sweep` 规则的 `TrainJobGroup`（支持 `Parallel` 并发或 `Sequential` 串行模式）：

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: TrainJobGroup
metadata:
  name: qwen-lr-sweep
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "Qwen 微调超参网格实验 (3×2=6组)"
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
        resourcePool: h800-rdma
        instanceType: gpu-h800-4x
        workers: 1
        command: ["python", "train_sft.py"]
```

控制器自动按稳定字典序派生 6 个确定性命名的子 `TrainJob`，并在 `status.succeededJobs` / `status.failedJobs` 中聚合整体完成度。

## 5. 集群规模阶梯验收压测（`BenchmarkSuite`）

在新建 RoCE/IB 计算池验收或启动大规模预训练前，可通过 `kpctl train benchmark -f benchmark.yaml` 按节点规模阶梯自动验证通信带宽与线性扩展效率：

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: BenchmarkSuite
metadata:
  name: h800-fabric-acceptance
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "H800 RDMA 集合通信阶梯验收"
  pattern: nccl-test
  image: harbor.kubeport.internal/public/nccl-tests:2.23-cuda12.4
  resourcePool: h800-rdma
  instanceType: gpu-h800-8x
  ladder: [2, 8, 32, 128]
  rdma: true
  durationSeconds: 600
  reportVolume: shared-lustre
```

测试结束后，`BenchmarkSuite.status.results[]` 结构化记录每一阶梯的实测吞吐（`throughput`）、线性扩展比（`scalingEfficiency`）及门禁判定结果（`passed`）。

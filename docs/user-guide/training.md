# 用户使用指南（四）：分布式训练任务、超参任务组与千卡压测

本指南介绍如何在 KubePort 中提交单机与多机同步分布式训练作业（`TrainJob`，对应 REST 集合 `trainjobs`）、声明式超参网格实验组（`TrainJobGroup`）以及集群规模交付验收压测套件（`BenchmarkSuite`）。

> **接口边界提示**：KubePort 统一通过集群内置的无状态 `kp-apiserver`（REST API、`kpctl` CLI 与 Web 控制台）对外提供对接，底层 Kubernetes Operator 与 CRD 不对外裸露。下文声明式配置示例均通过 `kpctl train submit -f` 或 `kp-apiserver` `/v1/workspaces/{ws}/trainjobs` 接口提交并由控制面自动编排。

## 1. 大规模分布式训练的四项工程准则

1. **运行环境静态封包，禁止训练期动态联网装包**：百台 Worker 节点同时在线拉取依赖极易因单点网络超时拖垮整组作业。所有依赖应先在 `DevBox` 验证并通过 `ImageBuild` 固化为不可变镜像。
2. **核验镜像架构与非阻塞 `Entrypoint`**：确认镜像架构与目标资源池一致，且未写死常驻阻塞 `ENTRYPOINT`。
3. **实现幂等 Checkpoint 刷盘与自动续训**：长周期任务务必配置 `spec.checkpoint` 指向共享并行卷（训练代码直接读取 `KP_CHECKPOINT_PATH`），并设置合理的整组容错重启次数 `spec.maxRetries`，在底层自动隔离坏卡节点重建通信组时自动续训。
4. **单节点冒烟后再放量扩展**：先以 `workers: 1` 核验数据吞吐、单卡显存峰值与梯度计算正常，再横向放大节点规模（平台已默认自动为每个训练容器挂载 `50%` 请求内存大小的内存型共享内存卷，满足多进程 `DataLoader` 与 NCCL 机内通信需求）。

## 2. 主流分布式训练框架提交范式（`TrainJob`）

控制器自动为所有 Worker Pod（`{job}-0` 至 `{job}-{N-1}`）配置无头服务域名与标准分布式协商环境变量：
- `MASTER_ADDR`：指向 Rank 0 节点的标准无头服务域名 `{job}-0.{job}-master.{workspace}.svc`；
- `MASTER_PORT`：默认 `29500`；
- `WORLD_SIZE`：总节点数 `spec.workers`；
- `RANK`：当前节点全局序号 `0 .. WORLD_SIZE-1`；
- 当在整机独占资源池开启 `rdma: true` 且 `workers > 1` 时，自动启用 `HostNetwork`、申请 `rdma/hca` 设备并配置 RDMA 通信参数。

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
  maxRetries: 3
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

### 2.2 Ray 分布式训练（`framework: Ray`）、MPI 作业与 Spot 抢占式任务（`preemptible: true`）

- **`Ray` 模式**：Rank `0` 作为 Ray Head 启动并运行入口脚本，其余节点连接 `${MASTER_ADDR}:6379` 组建专属集群；
- **`MPI` 模式**：各节点依托无头服务 FQDN `{job}-{0..N-1}.{job}-master.{workspace}.svc` 生成节点列表，由 Rank `0` 发起并行计算；
- **Spot 抢占式执行（`spec.preemptible: true`）**：`TrainJob`、`BenchmarkSuite` 与 `RLJob` 均支持声明 `preemptible: true`，自动使用 `kp-spot-opportunistic` 优先级与 `spot` 计费标签；被高优推理/开发机抢占时归因为 `QUOTA_PREEMPTED`，不会错误拉黑健康物理节点（不计入 `status.suspectedBadNodes`）。

## 3. 作业运行观测与日志查看

```console
# 提交训练作业并查看状态与详情
$ kpctl --workspace team-nlp train submit -f trainjob.yaml
$ kpctl --workspace team-nlp train list
$ kpctl --workspace team-nlp train get llama3-70b-pretrain

# 流式查看主节点实时日志或拉取最近 N 行日志
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain -f
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain --tail 500

# 主动中止训练作业
$ kpctl --workspace team-nlp train stop llama3-70b-pretrain
```

## 4. 超参网格搜索实验组（`TrainJobGroup`）

对比多维超参数组合时，提交带 `sweep` 网格配置的 `TrainJobGroup`（支持 `Sequential` 顺序执行与 `Parallel` 并行执行两种 `mode`）：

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

## 5. 集群规模阶梯验收压测（`BenchmarkSuite`）

在新计算池投产、硬件维修返场或大作业启动前，通过 `BenchmarkSuite` 按阶梯自动运行集合通信与预训练线性度验收：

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
  queue: team-nlp-high
  instanceType: gpu-h800-8x
  ladder: [2, 8, 32, 128]
  rdma: true
  durationSeconds: 600
```

`queue` 是每个阶梯步派生的子 `TrainJob` 所使用的 Kueue 队列，可选但**强烈建议填写**：不填时阶梯步的 worker 不带 Kueue PodGroup，多机阶梯步会被逐个 rank 调度而不是整体准入 —— 集群容量不足时会出现一半 rank 起来、另一半一直等的情况，而阶梯最后几步（`128` 这类）恰好是占用最大的几步，它们的资源消耗也不会进入队列的公平配额账。填写后每个阶梯步与普通 `TrainJob` 一样按队列整体准入。

### 5.1 数字从哪来：负载自己的输出

阶梯要回答的是「加到多少卡就不线性了」，所以每一步都要有一个可比较的**数值**，而不是一句「跑通了」。这个数值只能由负载自己报出来：镜像里跑的是第三方二进制（`nccl-tests`、`torchrun` 或用户自己的脚本），它没有 CRD 字段可写、也没有 API 可调，输出是它唯一的通道。因此 `TrainJob` 在把作业判为 `Succeeded` 的那一次调谐里读取容器输出并把数字写进 `status.metrics[]`（之后作业进入终态、不再被调谐，这一步没有第二次机会）：

1. 先读容器的 `terminationMessage`（日志被轮转或截断时它仍在），再读日志尾部；
2. 按 rank 顺序最多读 3 个 worker 的日志，命中即止 —— 1024 卡的作业不会变成 1024 次日志读取；
3. 从后往前逐行匹配，命中以下任一种即为一次数值上报：
   - `nccl-tests` 的页脚：`# Avg bus bandwidth    : 190.66` → `{name: bus-bandwidth, value: 190.66, unit: GB/s}`（`all-reduce` / `nccl-test` 两个 pattern 走的就是它，无需额外配置）；
   - 任意负载都可打印的标记行：`{"metric":{"name":"tokens-per-second","value":1234.5,"unit":"tok/s"}}`（独占一行、必须是带 `metric` 键的 JSON 对象，普通日志行不会被误认）。

没报出数字的步骤记为 `passed: false` 并在 `MeasurementAvailable` 条件上给出原因 —— 它确实跑完了，但没有回答阶梯要问的问题。因此 `pattern: custom` 或自研脚本若想参与阶梯比较，请按上面的标记行打印一行 JSON。

### 5.2 线性度：`scalingEfficiency` 怎么读

每个阶梯步的 `status.results[].scalingEfficiency` 是**该步的数值除以第一步的数值**：`1` 就是基准，越低说明规模扩大后退得越多。例如第一步 `190.66 GB/s`、第二步 `180.25 GB/s`，第二步记 `0.945`。**第一步与自己相比恒为 `1`**；第一步没报出数值时，后面各步都不填 —— 基准都没数，比值无从谈起（先修第一步）。

它只对**平台拥有伸缩律定义**的 metric 填写，目前就是 `bus-bandwidth`：nccl-tests 的 busbw 定义自带 rank 归一（`2(n-1)/n`），含义是「每卡可用的链路带宽」，理想情况下**与卡数无关**，所以一条平线才是健康的网，掉下去就是真实的规模退化。这也是唯一能把它读成「效率」的前提。

负载用 marker 自报的 metric（`tokens-per-second` 之类）**不会**填这个字段，这不是缺口：这类数值理想情况下应当**随卡数增长**，除以基准得到的是加速比而不是效率，同一个字段不能同时表示两种含义。要判断这类负载的线性度，请自行用 `results[].metric` 配合 `workers` 计算（`(v/N) / (v₀/N₀)`）；平台不会替你猜一个负载的伸缩性质。按名字猜正是这个字段拒绝做的事。

# 用户使用指南（四）：分布式训练任务、超参任务组与千卡压测

本指南介绍如何在 KubePort 中提交单机与多机同步分布式训练作业（`TrainJob`，对应 REST 集合 `trainjobs`）、声明式超参网格实验组（`TrainJobGroup`）以及集群规模交付验收压测套件（`BenchmarkSuite`）。

> **接口边界提示**：KubePort 统一通过集群内置的无状态 `kp-apiserver`（REST API、`kpctl` CLI 与 Web 控制台）对外提供对接，底层 Kubernetes Operator 与 CRD 不对外裸露。下文声明式配置示例均通过 `kpctl train submit -f` 或 `kp-apiserver` `/v1/workspaces/{ws}/trainjobs` 接口提交并由控制面自动编排。

## 1. 大规模分布式训练的四项工程准则

1. **运行环境静态封包，禁止训练期动态联网装包**：百台 Worker 节点同时在线拉取依赖极易因单点网络超时拖垮整组作业。所有依赖应先在 `DevBox` 验证并通过 `ImageBuild` 固化为不可变镜像。
2. **核验镜像架构与非阻塞 `Entrypoint`**：确认镜像架构与目标资源池一致，且未写死常驻阻塞 `ENTRYPOINT`。
3. **实现幂等 Checkpoint 刷盘，并让训练代码自己续训**：长周期任务务必配置 `spec.checkpoint` 指向共享并行卷，并设置合理的整组容错重启次数 `spec.maxRetries`。分工是明确的：**平台**负责整组重拉、避开疑似坏节点，并把同一个 `KP_CHECKPOINT_PATH` 带到每一轮；**你的训练代码**负责定期写 checkpoint、启动时从该目录恢复（平台不理解 checkpoint 的格式，也不知道训练到了第几步）。两点注意：① `checkpoint.path` 的默认值 `/mnt/shared/checkpoints` 不含作业名，同一共享卷上的多个作业务必各自指定含作业名的路径，否则恢复时可能读到别的作业的 checkpoint；② `intervalSeconds` 只是传给训练代码的提示，平台不强制，`keep` 目前没有任何效果。
4. **单节点冒烟后再放量扩展**：先以 `workers: 1` 核验数据吞吐、单卡显存峰值与梯度计算正常，再横向放大节点规模（平台已默认自动为每个训练容器挂载 `50%` 请求内存大小的内存型共享内存卷，满足多进程 `DataLoader` 与 NCCL 机内通信需求）。

## 2. 主流分布式训练框架提交范式（`TrainJob`）

控制器自动为所有 Worker Pod（`{job}-0` 至 `{job}-{N-1}`）配置无头服务域名与标准分布式协商环境变量：
- `MASTER_ADDR`：指向 Rank 0 节点的标准无头服务域名 `{job}-0.{job}-master.{workspace}.svc`；
- `MASTER_PORT`：固定 `29500`（`HostNetwork` 下同一节点上的两个多机 RDMA 作业会争用此端口）；
- `WORLD_SIZE`：总节点数 `spec.workers`；
- `RANK` / `NODE_RANK`：当前**节点**序号 `0 .. WORLD_SIZE-1`；`NNODES` 与 `WORLD_SIZE` 同值；`LOCAL_RANK` 恒为 `0`；
- `NPROC_PER_NODE`：仅当 `instanceType` 声明了 GPU 时注入，值为 GPU 数；
- `NCCL_SOCKET_IFNAME`：默认 `eth0`（你在 `spec.env` 里设置了则以你的为准）。开启 `rdma` 且多机时作业使用 `HostNetwork`，看到的是宿主机网卡，裸金属上网卡可能叫 `bond0` / `eno*` / `ens*`，请在 `spec.env` 里显式设置；
- 注意 `WORLD_SIZE` 是**节点数**而不是总进程数：每节点起几个进程由启动器决定，所以多卡节点请用 `torchrun --nnodes=$(WORLD_SIZE) --nproc_per_node=$(NPROC_PER_NODE)` 这类启动器，而不是把 `WORLD_SIZE` 当总 rank 数直接喂给 `python train.py`；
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
    path: /mnt/shared/checkpoints/llama3-70b-pretrain   # 含作业名，避免与同卷其它作业串用
    intervalSeconds: 3600
```

### 2.2 Ray 分布式训练（`framework: Ray`）、MPI 作业与 Spot 抢占式任务（`preemptible: true`）

- **`Ray`**：平台**不会**替你启动 Ray head，`framework: Ray` 只是一个标签（写入 `KP_TRAIN_FRAMEWORK`）。你需要在自己的启动命令里按 `$RANK` 分支：rank `0` 执行 `ray start --head --port=6379` 并运行 driver，其余 rank 执行 `ray start --address="$MASTER_ADDR:6379" --block`。要自己处理的一点：driver 结束后 worker 需要退出，否则 worker Pod 不会结束、作业无法进入 `Succeeded`。这是一个做法示意，未经平台 e2e 验证。
- **`MPI`**：平台提供每个 rank 的稳定 FQDN（`{job}-{0..N-1}.{job}-master.{workspace}.svc`），但**不会**生成 `hostfile`，也不提供容器内 sshd 与密钥。需要 `mpirun` 的作业，请在镜像里自带 sshd 与免密配置，并自己写 hostfile；能用 `torchrun` / NCCL 直接完成的场景不必走 MPI。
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

### 3.1 排查卡住的作业（`kpctl train exec` / `kpctl train dumpstacks`）

作业卡住时日志往往帮不上忙：128 个 rank 的集合通信一 Hang，每个 Pod 上都是同样的安静。`train exec` 把一条命令送进**指定 rank** 的容器，返回 stdout / stderr / 退出码的 JSON，于是「哪个 rank 卡在哪」有了回答：

```console
# 默认进 rank 0（rendezvous rank）；命令写在 -- 之后
$ kpctl --workspace team-nlp train exec llama3-70b-pretrain -- nvidia-smi -q -d TEMPERATURE

# 指定 rank：看它此刻的调用栈、对端连接、显存占用
$ kpctl --workspace team-nlp train exec llama3-70b-pretrain --rank 7 -- \
    sh -c 'py-spy dump --pid 1 || cat /proc/1/stack'

# 一条命令一个结果，stdout / stderr / exitCode / truncated 分开给
$ kpctl --workspace team-nlp train exec llama3-70b-pretrain --rank 3 -- ib_write_bw -d mlx5_0
```

四点要知道：

- **不是 shell，也没有 TTY / stdin**：一次一条命令，输出以 JSON 返回，适合脚本与智能体调用 —— 智能体侧就是 MCP 工具 `kp_train_exec`（参数 `job` / `command` / `rank`）；要交互式会话请走 SSH 网关。
- **只认作业名 + rank**，`--rank` 是 0 基的、默认 `0`；Pod 由服务端按 `kubeport.scclabs.dev/job` 与 `kubeport.scclabs.dev/rank` 标签解析，所以不存在「指定 Pod」这种用法。
- **rank 越界 / 未就绪 / 作业已结束的回答是不同的**：超出 `spec.workers` 是 400（这个 rank 不存在），Pod 在但没 Running 是 409，作业还没起来或已经结束是 404 并在提示里说明原因。
- **命令自身的失败不是调用失败**：远端 `exitCode` 非 0 时 HTTP 仍是 200，退出码在结果里；每路输出超过 4 MiB 会被截断并把 `truncated` 置真。
- 权限上没有任何放宽：`:exec` 以你的工作区身份执行，需要 `pods/exec`（工作区 `MEMBER` 及以上按策略已获授权）。

一次进一个 rank 能回答「rank 7 卡在哪」，但回答不了「谁在等谁」。整组一起看要用 `train dumpstacks`：它一次调用取回**每个** rank 的栈，并把栈相同的 rank 折叠成一组 —— 128 rank 的 Hang 于是退化成一两个组加几个落单的 rank：

```console
# 默认用 py-spy 采样每个 rank，按调用栈把 rank 分组
$ kpctl --workspace team-nlp train dumpstacks llama3-70b-pretrain

# 只看几个 rank，每 rank 最多等 20s
$ kpctl --workspace team-nlp train dumpstacks llama3-70b-pretrain --ranks 0,7,63 --timeout 20s

# 镜像里没有 py-spy 时自带采样器：命令在每个 rank 里执行，stdout 就是栈
$ kpctl --workspace team-nlp train dumpstacks llama3-70b-pretrain -- \
    sh -c 'gdb -p 1 -batch -ex "thread apply all bt"'
```

四点要知道：

- **默认采样器是 py-spy，镜像里没有它就会直说**：每个 rank 会以「命令以 127 退出」的形式报告缺少 py-spy，服务端不会替你换一个工具 —— 静默替换会让人以为「栈本来就长这样」。自带采样器用 `-- CMD...`。
- **分组是服务端做的**：组内是栈相同的 rank，组按规模从小到大排列，因为集合通信 Hang 里少数派通常就是大家等的那个；每个组的栈取组内最小 rank 的原文，不做改写。`--output json` 给出完整文档（`groups` 与逐 rank 的 `ranks`），终端默认渲染成人读的分组视图。
- **部分 rank 取不到栈不影响其余结果**：某个 rank 超时或命令失败时，它的那一行 `error` 会说明原因，HTTP 仍是 200 —— Hang 的现场本来就可能有一部分 rank 联系不上。默认每 rank 15s，`--timeout` 可调（上限 5m）；并发有上界，`--ranks` 只采指定 rank。
- **`spec.workers` 超过 1024 的作业要显式 `--ranks`**：一次调用不为千级 rank 各自留缓冲，服务端会直接拒绝并让你点名要哪些 rank。

### 3.2 已知限制

- **排队中的作业显示 `Starting`**：配了 `queue` 的多机作业在 Kueue 放行之前，Worker Pod 已创建但处于 `SchedulingGated`，`phase` 显示 `Starting`、condition 为 `0/N workers running`；「为什么没被放行」（例如请求超过队列容量的 `ExceedsMaxQuota`）只在 Kueue `Workload` 上，用 `kubectl -n <workspace> get workload` 和 `describe workload` 查看。
- **`kpctl train logs` 只读当前存活的那个 Pod**：重试过的作业看不到前几轮的日志，也不能选 rank。
- **被抢占也算一次重试**：`maxRetries: 0`（默认）的 Spot 作业被抢占一次就会 `Failed`；要容忍抢占请调高 `maxRetries`。
- **`workers` 暂无上限校验**：请自行确认节点数在队列与资源池容量之内。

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
  maxParallelism: 2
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

`mode` 与 `maxParallelism` 是两件事：

- `mode` 决定**一个成员失败之后，后面的成员还跑不跑**。`Sequential` = 不跑（首个失败即停止创建后续成员），`Parallel` = 照跑（失败记进 `status.failedJobs`，其余成员继续）。
- `maxParallelism` 决定**同时最多几个成员在飞**。窗口是滑动的：某个成员成功（或 `Parallel` 下失败）就空出槽位，下一个成员随即被创建，不必等整组跑完。上面这份 6 组的网格、窗口 2，就是两路并行推进的流水线。

不填 `maxParallelism` 时行为与以前一致：`Sequential` 一次一个成员，`Parallel` 六个成员一起上。想在 `Sequential` 下三路并发、任一失败就止损，写 `mode: Sequential` + `maxParallelism: 3` 即可 —— 调低窗口不会打断已经在跑的成员，只是不再新开。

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

> **内建 `all-reduce` / `nccl-test` 的多机行为尚未在真实 GPU 上验证。** 这两个 pattern 在每个 Pod 里直接运行 `all_reduce_perf`，不带 `mpirun`，也没有 nccl-tests 非 MPI 多进程启动所需的 `NCCL_COMM_ID` 等变量，所以多机阶梯步测到的是不是跨节点集合通信，目前没有证据。需要确定性多机结果时，请用 §5.3 的 `pattern: custom` 自带启动器。

`queue` 是每个阶梯步派生的子 `TrainJob` 所使用的 Kueue 队列，可选但**强烈建议填写**：不填时阶梯步的 worker 不带 Kueue PodGroup，多机阶梯步会被逐个 rank 调度而不是整体准入 —— 集群容量不足时会出现一半 rank 起来、另一半一直等的情况，而阶梯最后几步（`128` 这类）恰好是占用最大的几步，它们的资源消耗也不会进入队列的公平配额账。填写后每个阶梯步与普通 `TrainJob` 一样按队列整体准入。

### 5.1 数字从哪来：负载自己的输出

阶梯要回答的是「加到多少卡就不线性了」，所以每一步都要有一个可比较的**数值**，而不是一句「跑通了」。这个数值只能由负载自己报出来：镜像里跑的是第三方二进制（`nccl-tests`、`torchrun` 或用户自己的脚本），它没有 CRD 字段可写、也没有 API 可调，输出是它唯一的通道。因此 `TrainJob` 在把作业判为 `Succeeded` 的那一次调谐里读取容器输出并把数字写进 `status.metrics[]`（之后作业进入终态、不再被调谐，这一步没有第二次机会）：

1. 先读容器的 `terminationMessage`（日志被轮转或截断时它仍在），再读日志尾部；
2. 按 rank 顺序最多读 3 个 worker 的日志，命中即止 —— 1024 卡的作业不会变成 1024 次日志读取；
3. 从后往前逐行匹配，命中以下任一种即为一次数值上报：
   - `nccl-tests` 的页脚：`# Avg bus bandwidth    : 190.66` → `{name: bus-bandwidth, value: 190.66, unit: GB/s}`（`all-reduce` / `nccl-test` 两个 pattern 走的就是它，无需额外配置）；
   - 任意负载都可打印的标记行：`{"metric":{"name":"tokens-per-second","value":1234.5,"unit":"tok/s"}}`（独占一行、必须是带 `metric` 键的 JSON 对象，普通日志行不会被误认）。

没报出数字的步骤记为 `passed: false` 并在 `MeasurementAvailable` 条件上给出原因 —— 它确实跑完了，但没有回答阶梯要问的问题。因此 `pattern: custom` 或自研脚本若想参与阶梯比较，请按上面的标记行打印一行 JSON（启动器怎么写见 §5.3）。

### 5.2 线性度：`scalingEfficiency` 怎么读

每个阶梯步的 `status.results[].scalingEfficiency` 是**该步的数值除以第一步的数值**：`1` 就是基准，越低说明规模扩大后退得越多。例如第一步 `190.66 GB/s`、第二步 `180.25 GB/s`，第二步记 `0.945`。**第一步与自己相比恒为 `1`**；第一步没报出数值时，后面各步都不填 —— 基准都没数，比值无从谈起（先修第一步）。

它只对**平台拥有伸缩律定义**的 metric 填写，目前就是 `bus-bandwidth`：nccl-tests 的 busbw 定义自带 rank 归一（`2(n-1)/n`），含义是「每卡可用的链路带宽」，理想情况下**与卡数无关**，所以一条平线才是健康的网，掉下去就是真实的规模退化。这也是唯一能把它读成「效率」的前提。

负载用 marker 自报的 metric（`tokens-per-second` 之类）**不会**填这个字段，这不是缺口：这类数值理想情况下应当**随卡数增长**，除以基准得到的是加速比而不是效率，同一个字段不能同时表示两种含义。要判断这类负载的线性度，请自行用 `results[].metric` 配合 `workers` 计算（`(v/N) / (v₀/N₀)`）；平台不会替你猜一个负载的伸缩性质。按名字猜正是这个字段拒绝做的事。

### 5.3 用自己的命令压测：`pattern: custom`

`pattern` 说明的是**启动器归谁所有**：`all-reduce`、`nccl-test`、`llama-pretrain`、`resnet` 自带启动器，模块替你决定跑什么；`custom` 表示启动器由你给出，写在同一份 spec 里：

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: BenchmarkSuite
metadata:
  name: llama70b-ladder
  namespace: team-nlp
spec:
  workspace: team-nlp
  pattern: custom
  image: harbor.kubeport.internal/team-nlp/megatron-lm:cuda12.4
  resourcePool: h800-rdma
  instanceType: gpu-h800-8x
  ladder: [2, 8, 32]
  # 启动器归你：argv 形式，容器直接 exec 它，中间没有 shell。
  # 先起一个 shell，下面的行内容才取得到 $WORLD_SIZE 这类注入变量。
  command: ["bash", "-lc"]
  args:
    - >-
      torchrun
      --nnodes="$WORLD_SIZE"
      --node_rank="$RANK"
      --nproc_per_node="$NPROC_PER_NODE"
      --rdzv_backend=c10d
      --rdzv_endpoint="$MASTER_ADDR:$MASTER_PORT"
      pretrain_gpt.py --steps 100
```

三点需要留意：

1. **`command`/`args` 是 argv，不经 shell** —— 与 `TrainJob.spec.command` 完全一致。变量怎么展开取决于写法：`$(MASTER_ADDR)`（带圆括号）由 **kubelet** 用容器环境变量在启动前展开，不需要 shell；`$WORLD_SIZE` / `${WORLD_SIZE}`（不带圆括号）**不会**被展开，除非你自己起一个 shell —— 上面用 `["bash","-lc"]` 起 shell、把命令行整行放进 `args`，就是这个用法。引用了未定义的变量时 `$(X)` 原样保留；要传字面量 `$(X)` 写 `$$(X)`。如果启动器本来就自己读环境变量（`torchrun` 是），也可以直接 `command: ["torchrun", "--nnodes=$(WORLD_SIZE)", ...]` 而不用 shell。`WORLD_SIZE`、`RANK`、`LOCAL_RANK`、`MASTER_ADDR`、`MASTER_PORT`、`NNODES`、`NODE_RANK`、`KP_TRAIN_FRAMEWORK` 由控制器注入（`RANK` / `NODE_RANK` 按 Pod 自己的序号取值），`NPROC_PER_NODE` 在 `instanceType` 带 GPU 时一并注入；每个阶梯步按该步的 worker 数重新计算，所以同一份启动器在第 2 步和第 32 步拿到的 `WORLD_SIZE` 不同。像 `nccl-tests` 这类不读环境变量、纯靠 MPI 启动器传参的二进制，就属于必须自己写 shell 或自己包一层启动脚本的情形。
2. **`custom` 必须有 `command`**：没有启动器的套件没有任何东西可跑，控制面会在创建**第一个子作业之前**就置 `phase: Failed`，条件写 `MissingCommand`。早失败是有意的 —— 否则整条阶梯跑完、套件变绿，却一个数字都没测到。
3. **具名 pattern 不接受 `command`/`args`**：它们自带启动器，悄悄丢掉你写的命令会跑起另一个程序却看起来像是成功了，所以控制面对这种组合同样在创建子作业前置 `Failed`，条件写 `CommandNotAllowed`。三种启动器故障用三个不同的 reason 区分（`MissingCommand` / `CommandNotAllowed` / `InvalidPattern`），因为它们各自的修法不同。

# 用户使用指南（一）：端到端 AI 工作流快速上手

本指南基于 KubePort **“算存正交解耦、全链路共享存储零迁移”**的核心设计，带您走通从**开通隔离工作空间、启动持久化开发机、增量快照固化镜像、提交多机分布式训练，到零重打包上线推理服务**的完整闭环。

鉴于项目内核为 Kubernetes Operator 套件，而 `kp-hub` 与 `kpctl` 服务于独立全栈部署或演示，下文同步提供**原生 Kubernetes YAML（面向集成 Operator 的研发团队）**与 **`kpctl` CLI（面向独立部署终端用户）**双视角对照。

## 1. 零数据迁移闭环流概览

```mermaid
graph LR
    Step1["1. 创建租户隔离域 & 登记公钥<br/>(Workspace + SSHKey)"] --> Step2["2. 交互调试与持久化环境<br/>(DevBox + SharedVolume)"]
    Step2 --> Step3["3. 系统盘 upper/ 增量转镜像<br/>(ImageBuild mode=Snapshot)"]
    Step3 --> Step4["4. 多机 RDMA 训练刷盘权重<br/>(TrainJob -> SharedVolume)"]
    Step4 --> Step5["5. 原地只读挂载权重提供服务<br/>(InferService)"]
```

## 2. 第一步：确认离散可启动槽位并初始化工作空间

### 视角 A：使用 `kpctl` 客户端（独立部署 / 演示环境）

登录网关并查询目标可用区各硬件规格的**真实离散可启动实例数**（按每台物理节点剩余槽位精确计算，避免碎片化导致 Pending）：

```console
$ kpctl auth login --user alice@acme
$ kpctl cluster use cn-north-az1
$ kpctl cluster capacity --gpu-type H800 --min-startable 1
$ kpctl --workspace team-nlp sshkey add ./id_ed25519.pub --name workstation-key
```

### 视角 B：使用原生 Kubernetes CRD（纯 Operator 集成环境）

提交集群级 `Workspace` 对象，控制器自动创建 `team-nlp` 运行时命名空间、`team-nlp-build` 构建命名空间、四级 RBAC、物理配额上限与 `kubeport-ssh-authorized-keys` Secret：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: team-nlp
spec:
  displayName: "大模型研发空间"
  resourcePools: ["h800-rdma", "cpu-aux"]
  members:
    - name: alice@acme
      role: admin
  quota:
    maxGPUHoursPerMonth: 5000
    maxStorageGiB: 10240
    maxConcurrentJobs: 20
```

## 3. 第二步：上传代码并拉起持久化开发机（`DevBox`）

无需提前占用 GPU 实例，直接通过流式文件通道（或纯 CPU 轻量工作台 `AICoder`）将本地代码写入租户共享并行存储：

```console
$ kpctl --workspace team-nlp storage cp ./finetune.py shared-lustre:/code/finetune.py
$ kpctl --workspace team-nlp storage ls shared-lustre:/code
```

接着创建一台挂载 `shared-lustre` 的开发机：

- **`kpctl` 命令创建并直连 SSH**：
  ```console
  $ kpctl --workspace team-nlp devbox create qwen-dev \
      --pool h800-rdma \
      --instance-type gpu-h800-1x \
      --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
      --system-disk-gib 100 \
      --idle-shutdown 60 \
      --wait
  $ kpctl --workspace team-nlp devbox ssh qwen-dev
  ```
- **等价 Kubernetes `DevBox` 清单**：
  ```yaml
  apiVersion: devbox.scclabs.dev/v1alpha1
  kind: DevBox
  metadata:
    name: qwen-dev
    namespace: team-nlp
  spec:
    workspace: team-nlp
    resourcePool: h800-rdma
    instanceType: gpu-h800-1x
    image: harbor.kubeport.internal/public/pytorch:2.5-cuda12.4
    systemDiskGiB: 100
    idleShutdownMinutes: 60
    volumes:
      - kind: sharedVolume
        name: shared-lustre
  ```

在容器内安装的 Python 包与编译产物均持久保存在 `{devbox}-system` PVC 的 `upper/` 层。当仅需整理代码而无需加速卡时，可执行 `kpctl --workspace team-nlp devbox resize qwen-dev --instance-type cpu-0gpu-8c32g` 无损切换至 **0-GPU 纯 CPU 规格**释放显卡槽位。

## 4. 第三步：免 Dockerfile 将开发机增量层固化为镜像

提交 `mode: Snapshot` 的 `ImageBuild`，`image-helper` 直接读取开发机系统盘 `upper/` 构造 OCI 增量层并远程追加至基础镜像之上（数十 GB 基础层零重传）：

```yaml
apiVersion: image.scclabs.dev/v1alpha1
kind: ImageBuild
metadata:
  name: qwen-env-v1
  namespace: team-nlp
spec:
  workspace: team-nlp
  mode: Snapshot
  sourceRef: qwen-dev
  baseImage: harbor.kubeport.internal/public/pytorch:2.5-cuda12.4
  targetImage: harbor.kubeport.internal/team-nlp/qwen-train:v1
  timeoutSeconds: 600
```

等待 `status.phase == "Succeeded"` 后，从 `status.image` 与 `status.digest` 获取不可变训练镜像引用。

## 5. 第四步：提交多机 RDMA 分布式训练作业（`TrainJob`）

直接复用上一步固化的镜像与同一份 `shared-lustre` 并行卷，提交双机 16 卡 `Torchrun` 作业（自动配置 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度与 RDMA 直通）：

```yaml
apiVersion: train.scclabs.dev/v1alpha1
kind: TrainJob
metadata:
  name: qwen-sft-run1
  namespace: team-nlp
spec:
  workspace: team-nlp
  framework: Torchrun
  image: harbor.kubeport.internal/team-nlp/qwen-train:v1
  resourcePool: h800-rdma
  queue: team-nlp-default
  instanceType: gpu-h800-8x
  workers: 2
  rdma: true
  command: ["torchrun"]
  args:
    - "--nnodes=$(WORLD_SIZE)"
    - "--node_rank=$(RANK)"
    - "--nproc_per_node=8"
    - "--master_addr=$(MASTER_ADDR)"
    - "--master_port=$(MASTER_PORT)"
    - "finetune.py"
  volumes:
    - kind: sharedVolume
      name: shared-lustre
    - kind: datasetVersion
      name: alpaca-zh-v2
      readOnly: true
  checkpoint:
    volume: shared-lustre
    intervalSeconds: 1800
```

执行 `kpctl --workspace team-nlp train submit -f trainjob.yaml --wait` 提交并通过 `kpctl --workspace team-nlp train logs qwen-sft-run1` 实时跟踪输出。

## 6. 第五步：原地只读挂载产出权重上线推理服务（`InferService`）

训练产出的模型权重已落在 `shared-lustre` 中，无需导出重打包，直接指定推理引擎镜像挂载共享卷即可上线服务：

```yaml
apiVersion: infer.scclabs.dev/v1alpha1
kind: InferService
metadata:
  name: qwen-chat-api
  namespace: team-nlp
spec:
  workspace: team-nlp
  image: harbor.kubeport.internal/public/vllm-openai:v0.7.2
  resourcePool: h800-rdma
  instanceType: gpu-h800-2x
  replicas: 2
  port: 8000
  servePath: /health
  args:
    - "--served-model-name=qwen-custom"
    - "--tensor-parallel-size=2"
  volumes:
    - kind: sharedVolume
      name: shared-lustre
      readOnly: true
```

当 `status.phase == "Running"` 时，读取 `status.url` 即可在同租户命名空间内高速直连或经南北向网关调用 OpenAI 兼容推理接口。

# 用户使用指南（一）：端到端 AI 工作流快速上手

本指南对标 [算力牛 AIStudio 端到端 AI 工作流](https://docs.neogpu.com/ai-studio/)，带您走通从**准备环境、启动开发机、保存自定义镜像、提交分布式训练任务，到上线推理服务**的完整闭环。

由于 KubePort 的核心是 Kubernetes Operator 套件，而 `kp-hub` 与 `kpctl` 用于独立部署或演示，下文同时给出**原生 Kubernetes YAML 方式（面向集成 Operator 的平台研发团队）**与 **`kpctl` 命令行/控制台方式（面向独立部署终端用户）**双视角对照。

## 1. 端到端闭环流程概览

```mermaid
graph LR
    Step1["1. 开通租户空间 & 登记公钥<br/>(Workspace + SSHKey)"] --> Step2["2. 启动开发机调试代码<br/>(DevBox + SharedVolume)"]
    Step2 --> Step3["3. 保存开发机为镜像<br/>(ImageBuild mode=Snapshot)"]
    Step3 --> Step4["4. 提交分布式训练落盘权重<br/>(TrainJob -> SharedVolume)"]
    Step4 --> Step5["5. 一键挂载权重上线服务<br/>(InferService)"]
```

## 2. 第一步：确认可用区算力库存与工作空间

### 方式 A：使用 `kpctl` 客户端（独立部署 / 演示环境）

登录平台并查询当前各资源池中固定算力规格的**实时可启动数量**（按节点空闲分布精确计算，避免碎片化排队）：

```console
$ kpctl auth login --user alice@acme
$ kpctl cluster use cn-north-az1
$ kpctl cluster capacity --gpu-type H800 --min-startable 1
$ kpctl --workspace team-nlp sshkey add ~/.ssh/id_ed25519.pub --name my-key
```

### 方式 B：使用原生 Kubernetes CRD（纯 Operator 集成环境）

平台管理员或外部业务系统提交集群级 `Workspace` CR，控制器自动创建 `team-nlp` 命名空间、RBAC 与 `kubeport-ssh-authorized-keys` Secret：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: team-nlp
spec:
  displayName: "大模型预研团队"
  resourcePools: ["h800-prod", "dev-shared"]
  members:
    - name: alice@acme
      role: admin
  quota:
    maxGPUHoursPerMonth: 5000
    maxStorageGiB: 10240
    maxConcurrentJobs: 20
```

## 3. 第二步：准备训练脚本并创建交互式开发机

在进行代码调试前，可先使用免费的 2C4G CPU 辅助实例 [AICoder](https://docs.neogpu.com/ai-coder/storage.html) 或 `kpctl storage` 将本地训练脚本传入租户共享高性能存储（零 GPU 卡时消耗）：

```console
$ kpctl --workspace team-nlp storage cp ./finetune.py shared-lustre:/code/finetune.py
$ kpctl --workspace team-nlp storage ls shared-lustre:/code
```

接着创建一台挂载共享存储的开发机：

- **`kpctl` 命令一键创建并等待就绪**：
  ```console
  $ kpctl --workspace team-nlp devbox create qwen-dev \
      --pool h800-prod \
      --instance-type gpu-h800-1x \
      --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
      --system-disk-gib 100 \
      --idle-shutdown 60 \
      --wait
  $ kpctl --workspace team-nlp devbox ssh qwen-dev
  ```
- **等价 Kubernetes `DevBox` CR 清单（提交至 `team-nlp` 命名空间）**：
  ```yaml
  apiVersion: devbox.scclabs.dev/v1alpha1
  kind: DevBox
  metadata:
    name: qwen-dev
    namespace: team-nlp
  spec:
    workspace: team-nlp
    resourcePool: h800-prod
    instanceType: gpu-h800-1x
    image: harbor.kubeport.internal/public/pytorch:2.5-cuda12.4
    systemDiskGiB: 100
    idleShutdownMinutes: 60
    volumes:
      - kind: sharedVolume
        name: shared-lustre
  ```

在开发机内安装所需 Python 依赖（自动保存在系统盘 PVC 的 `upper/` 增量层），验证小批次训练脚本通过。若暂时只需阅读代码或整理数据，可执行 `kpctl --workspace team-nlp devbox resize qwen-dev --instance-type cpu-0gpu-4c16g` 切换为 **0 卡无卡规格**释放显卡。

## 4. 第三步：将开发机环境一键保存为自定义镜像

无需编写 `Dockerfile`，提交 `mode: Snapshot` 的 `ImageBuild` 即可将开发机系统盘增量层打包并追加推送到租户私有 Harbor 仓库：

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

等待 `status.phase` 变为 `Succeeded`，从 `status.image` 与 `status.digest` 获取固化后的训练镜像地址。

## 5. 第四步：提交多机分布式训练任务

直接复用上一步导出的镜像与同一份共享存储卷 `shared-lustre`，提交双节点 16 卡 PyTorch `Torchrun` 分布式训练任务（自动开启 Volcano 成组调度与 RDMA 加速）：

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
  resourcePool: h800-prod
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

使用 `kpctl --workspace team-nlp train submit -f trainjob.yaml --wait` 提交并实时查看日志 `kpctl --workspace team-nlp train logs qwen-sft-run1`。

## 6. 第五步：零迁移挂载产出权重部署推理服务

训练完成后，模型权重已保存在共享存储中，直接选择 [vLLM](https://docs.vllm.ai/) 推理镜像启动线上 OpenAI 兼容服务：

```yaml
apiVersion: infer.scclabs.dev/v1alpha1
kind: InferService
metadata:
  name: qwen-chat-api
  namespace: team-nlp
spec:
  workspace: team-nlp
  image: harbor.kubeport.internal/public/vllm-openai:v0.7.2
  resourcePool: h800-prod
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

执行 `kpctl --workspace team-nlp infer deploy -f inferservice.yaml --wait`，当 `status.phase == "Running"` 时，读取 `status.url` 即可在集群内或通过网关 API Key 直接调用推理接口。

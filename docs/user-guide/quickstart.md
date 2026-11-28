# 用户使用指南（一）：端到端 AI 工作流快速上手

本指南基于 KubePort **“算存正交解耦、全链路共享存储零迁移”**的核心设计，带您走通从**开通隔离工作空间、启动持久化开发机、增量快照固化镜像、提交多机分布式训练，到零重打包上线推理服务**的完整闭环。

> **统一接入入口说明**：KubePort 随集群部署无状态 `kp-apiserver` REST API Server，统一提供 Google AIP `/v1` REST API、`kpctl` CLI / MCP 与内嵌 Web 控制台，底层 Kubernetes Operator 与 CRD 由控制面内部编排，不对外裸露直连。下文同步提供 **`kpctl` CLI** 与 **`kp-apiserver` REST API** 两种标准外部调用方式（完整 API 契约详见 [第三方接口对接总览](../deployment/api-integration-reference.md)）。

## 1. 零数据迁移闭环流概览

```mermaid
graph LR
    Step1["1. 初始化隔离工作空间<br/>(Workspace)"] --> Step2["2. 交互调试与持久化环境<br/>(DevBox + SharedVolume)"]
    Step2 --> Step3["3. 系统盘 upper/ 增量转镜像<br/>(DevBox :commitImage)"]
    Step3 --> Step4["4. 多机 RDMA 训练刷盘权重<br/>(TrainJob -> SharedVolume)"]
    Step4 --> Step5["5. 原地只读挂载权重提供服务<br/>(InferService + GatewayRoute)"]
```

## 2. 第一步：确认离散可启动槽位并初始化工作空间

登录 `kp-apiserver` 并查询集群各硬件规格的**真实离散可启动实例数**（按每台物理节点剩余槽位精确计算，避免碎片化导致 Pending）：

- **使用 `kpctl` CLI**：
  ```console
  $ kpctl auth login --server https://api.kubeport.internal --api-key kp_sk_example
  # 如管理多个独立集群，可通过 kpctl config use-context 切换目标集群
  $ kpctl cluster capacity
  $ kpctl apply -f workspace.yaml
  ```
- **等价 `kp-apiserver` REST API（`POST /v1/workspaces`）**：
  ```bash
  curl -X POST https://api.kubeport.internal/v1/workspaces \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Content-Type: application/json" \
    -d '{
      "name": "team-nlp",
      "displayName": "大模型研发空间"
    }'
  ```
  控制面创建 `Workspace` 后，自动在集群内完成命名空间、物理配额、`ondemand` 队列与网络隔离策略投影。

## 3. 第二步：上传代码并拉起持久化开发机（`DevBox`）

无需提前占用 GPU 实例，直接通过流式文件通道或纯 CPU 轻量工作台将本地代码写入租户共享并行存储：

```console
$ kpctl --workspace team-nlp storage cp ./finetune.py shared-lustre:/code/finetune.py
$ kpctl --workspace team-nlp storage ls shared-lustre:/code
```

接着即可直接零配置拉起开发机（自动匹配工作空间默认镜像、CPU 规格与资源池，并默认读取本机 `~/.ssh/id_ed25519.pub`），或显式指定 GPU 资源池、规格及存储卷：

- **使用 `kpctl` CLI 创建并直连 SSH**（`ssh` 支持自动唤醒休眠状态的开发机，除非显式传入 `--no-wake`）：
  ```console
  # 最简零配置一键拉起：
  $ kpctl --workspace team-nlp devbox create qwen-dev --wait

  # 或显式指定资源池 (-p)、规格 (-t)、镜像、公钥及共享存储卷 PVC (-v)：
  $ kpctl --workspace team-nlp devbox create qwen-dev \
      -p h800-rdma \
      -t gpu-h800-1x \
      --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
      --system-disk-gib 100 \
      --idle-shutdown 60 \
      --ssh-key-file ~/.ssh/id_ed25519.pub \
      -v kp-sharedvolume-shared-lustre:/workspace/shared \
      --wait
  $ kpctl --workspace team-nlp devbox ssh qwen-dev
  ```
- **等价 `kp-apiserver` REST API（`POST /v1/workspaces/team-nlp/devboxes`）**：
  ```bash
  curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes" \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Idempotency-Key: devbox-qwen-dev-001" \
    -H "Content-Type: application/json" \
    -d '{
      "name": "qwen-dev",
      "workspace": "team-nlp",
      "resourcePool": "h800-rdma",
      "instanceType": "gpu-h800-1x",
      "image": "harbor.kubeport.internal/public/pytorch:2.5-cuda12.4",
      "systemDisk": { "sizeGiB": 100 },
      "access": {
        "ssh": {
          "publicKeys": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... dev@laptop"]
        }
      },
      "lifecycle": { "idleShutdownMinutes": 60 },
      "volumes": [
        { "claimName": "kp-sharedvolume-shared-lustre", "mountPath": "/workspace/shared" }
      ]
    }'
  ```

在容器内安装的 Python 包与编译产物均持久保存在开发机系统盘的增量层中。当仅需整理代码而无需加速卡时，可执行 `kpctl --workspace team-nlp devbox resize qwen-dev -t cpu-0gpu-8c32g`（可选 `-p elastic-cpu`）无损切换至 **0-GPU 纯 CPU 规格**释放显卡槽位。

## 4. 第三步：免 Dockerfile 将开发机增量层固化为镜像

一键以 `Snapshot` 模式创建 `ImageBuild`，将开发机系统盘 `upper/` 增量层构造为 OCI 镜像并远程追加至基础镜像之上（数十 GB 基础层零重传）：

- **使用 `kpctl` CLI**：
  ```console
  $ kpctl --workspace team-nlp image commit qwen-dev \
      --target harbor.kubeport.internal/team-nlp/qwen-train:v1 \
      --wait
  ```
- **等价 `kp-apiserver` REST API（`POST /v1/workspaces/team-nlp/imagebuilds`）**：
  ```bash
  curl -X POST https://api.kubeport.internal/v1/workspaces/team-nlp/imagebuilds \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Content-Type: application/json" \
    -d '{
      "name": "commit-qwen-train-v1",
      "workspace": "team-nlp",
      "mode": "Snapshot",
      "sourceRef": "qwen-dev",
      "targetImage": "harbor.kubeport.internal/team-nlp/qwen-train:v1"
    }'
  ```

等待返回状态 `phase == "Succeeded"` 后，即可获取不可变训练镜像引用与摘要（`digest`）。

## 5. 第四步：提交多机 RDMA 分布式训练作业（`TrainJob`）

直接复用上一步固化的镜像与同一份 `shared-lustre` 并行卷，通过 `kp-apiserver` 提交双机 16 卡 `Torchrun` 作业（集群内部自动通过 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `PodGroup` 成组准入、默认 `kube-scheduler` 统一调度与 RDMA 直通）：

- **使用 `kp-apiserver` REST API（`POST /v1/workspaces/team-nlp/trainjobs`）**：
  ```bash
  curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/trainjobs" \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Idempotency-Key: train-qwen-sft-run1" \
    -H "Content-Type: application/json" \
    -d '{
      "name": "qwen-sft-run1",
      "workspace": "team-nlp",
      "framework": "Torchrun",
      "resourcePool": "h800-rdma",
      "instanceType": "gpu-h800-8x",
      "workers": 2,
      "rdma": true,
      "image": "harbor.kubeport.internal/team-nlp/qwen-train:v1",
      "command": ["torchrun", "--nproc_per_node=8", "/workspace/shared/code/finetune.py"],
      "volumes": [
        { "kind": "sharedVolume", "name": "shared-lustre", "mountPath": "/workspace/shared" },
        { "kind": "datasetVersion", "name": "alpaca-zh-v2", "mountPath": "/data/alpaca", "readOnly": true }
      ]
    }'
  ```
- **使用 `kpctl` CLI 提交并跟踪日志**：
  ```console
  $ kpctl --workspace team-nlp train submit -f trainjob.yaml --wait
  $ kpctl --workspace team-nlp train logs qwen-sft-run1 -f
  ```

训练结束后，任务元数据与秒级计量流水由控制面归档与查询，完整历史日志可留存于集群监控日志栈。

## 6. 第五步：原地只读挂载产出权重上线推理服务（`InferService`）

训练产出的模型权重已落在 `shared-lustre` 中，无需导出重打包，直接指定推理引擎镜像并只读挂载共享卷上线服务：

- **使用 `kp-apiserver` REST API（`POST /v1/workspaces/team-nlp/inferservices`）**：
  ```bash
  curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/inferservices" \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Idempotency-Key: infer-qwen-chat-api" \
    -H "Content-Type: application/json" \
    -d '{
      "name": "qwen-chat-api",
      "workspace": "team-nlp",
      "resourcePool": "h800-rdma",
      "image": "harbor.kubeport.internal/public/vllm-openai:v0.7.2",
      "instanceType": "gpu-h800-2x",
      "replicas": 2,
      "port": 8000,
      "args": [
        "--served-model-name=qwen-custom",
        "--tensor-parallel-size=2"
      ],
      "volumes": [
        { "kind": "sharedVolume", "name": "shared-lustre", "mountPath": "/models", "readOnly": true }
      ]
    }'
  ```

当 `phase == "Running"` 时，读取 `status.url` 即可访问集群内 Service 端点；如需对外网/公网调用者暴露 HTTPS 入口，可配套创建 `GatewayRoute`（引用共享或专属 `HTTPGateway`）将流量代理至集群边缘 L7 网关（流量直达边缘不经 `kp-apiserver` 中转）。

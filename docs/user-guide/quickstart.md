# 用户使用指南（一）：端到端 AI 工作流快速上手

本指南基于 KubePort **“算存正交解耦、全链路共享存储零迁移”**的核心设计，带您走通从**开通隔离工作空间、启动持久化开发机、增量快照固化镜像、提交多机分布式训练，到零重打包上线推理服务**的完整闭环。

> **统一接入入口说明**：KubePort **仅通过中心 `kp-hub` 对外提供接口**（Google AIP `/v1` REST API、`kpctl` CLI / MCP 与内嵌 Web 控制台）；底层算力子集群的 Kubernetes Operator 与 CRD 均由 `kp-hub` 声明式调谐引擎在内部自动编排，不对外提供直连对接。下文同步提供 **`kpctl` CLI** 与 **`kp-hub` REST API** 两种标准外部调用方式（完整 API 契约详见 [第三方接口对接总览](../deployment/api-integration-reference.md)）。

## 1. 零数据迁移闭环流概览

```mermaid
graph LR
    Step1["1. 初始化全局工作空间 & 登记公钥<br/>(Workspace + Queue + SSHKey)"] --> Step2["2. 交互调试与持久化环境<br/>(DevBox + SharedVolume)"]
    Step2 --> Step3["3. 系统盘 upper/ 增量转镜像<br/>(DevBox :commitImage)"]
    Step3 --> Step4["4. 多机 RDMA 训练刷盘权重<br/>(TrainingJob -> SharedVolume)"]
    Step4 --> Step5["5. 原地只读挂载权重提供服务<br/>(InferenceService)"]
```

## 2. 第一步：确认离散可启动槽位并初始化工作空间

登录 `kp-hub` 网关并查询目标队列 / 可用区各硬件规格的**真实离散可启动实例数**（按每台物理节点剩余槽位精确计算，避免碎片化导致 Pending）：

- **使用 `kpctl` CLI**：
  ```console
  $ kpctl auth login --hub https://hub.kubeport.internal --user alice@acme
  $ kpctl cluster capacity --cluster cn-north-az1 --gpu-type H800 --min-startable 1
  $ kpctl workspace create team-nlp --display-name "大模型研发空间"
  $ kpctl --workspace team-nlp sshkey add ./id_ed25519.pub --name workstation-key
  ```
- **等价 `kp-hub` REST API（`POST /v1/workspaces`）**：
  ```bash
  curl -X POST https://hub.kubeport.internal/v1/workspaces \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Content-Type: application/json" \
    -d '{
      "name": "team-nlp",
      "displayName": "大模型研发空间"
    }'
  ```
  控制面在中心 PostgreSQL 事务落盘全局 `Workspace` 并绑定算力集群配额队列 `Queue`（如 `q-az1-h800`）后，自动由 Sync Engine 在目标子集群内完成命名空间、RBAC、网络隔离与 `kubeport-ssh-authorized-keys` 同步。

## 3. 第二步：上传代码并拉起持久化开发机（`DevBox`）

无需提前占用 GPU 实例，直接通过流式文件通道（凭 15 分钟 Ed25519 STS JWT 直连边缘文件网关）或纯 CPU 轻量工作台将本地代码写入租户共享并行存储：

```console
$ kpctl --workspace team-nlp storage cp ./finetune.py shared-lustre:/code/finetune.py
$ kpctl --workspace team-nlp storage ls shared-lustre:/code
```

接着在目标队列创建一台挂载 `shared-lustre` 的开发机（`kp-hub` 会在入库前强校验存储与目标集群的亲和性，防止跨机房挂载卡死）：

- **使用 `kpctl` CLI 创建并直连 SSH**：
  ```console
  $ kpctl --workspace team-nlp devbox create qwen-dev \
      --queue q-az1-h800 \
      --instance-type gpu-h800-1x \
      --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
      --system-disk-gib 100 \
      --volume shared-lustre \
      --idle-shutdown 60 \
      --wait
  $ kpctl --workspace team-nlp devbox ssh qwen-dev
  ```
- **等价 `kp-hub` REST API（`POST /v1/workspaces/team-nlp/devBoxes`）**：
  ```bash
  curl -X POST "https://hub.kubeport.internal/v1/workspaces/team-nlp/devBoxes?devBoxId=qwen-dev" \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Idempotency-Key: devbox-qwen-dev-001" \
    -H "Content-Type: application/json" \
    -d '{
      "queue": "workspaces/team-nlp/queues/q-az1-h800",
      "instanceType": "gpu-h800-1x",
      "image": "harbor.kubeport.internal/public/pytorch:2.5-cuda12.4",
      "systemDiskGiB": 100,
      "idleShutdownMinutes": 60,
      "mounts": [
        { "volume": "workspaces/team-nlp/volumes/shared-lustre", "mountPath": "/workspace/shared" }
      ]
    }'
  ```

在容器内安装的 Python 包与编译产物均持久保存在开发机系统盘的增量层中。当仅需整理代码而无需加速卡时，可执行 `kpctl --workspace team-nlp devbox resize qwen-dev --instance-type cpu-0gpu-8c32g` 无损切换至 **0-GPU 纯 CPU 规格**释放显卡槽位。

## 4. 第三步：免 Dockerfile 将开发机增量层固化为镜像

一键调用 `:commitImage` 将开发机系统盘 `upper/` 增量层构造为 OCI 镜像并远程追加至基础镜像之上（数十 GB 基础层零重传）：

- **使用 `kpctl` CLI**：
  ```console
  $ kpctl --workspace team-nlp devbox commit-image qwen-dev \
      --target-image harbor.kubeport.internal/team-nlp/qwen-train:v1 \
      --wait
  ```
- **等价 `kp-hub` REST API（`POST /v1/workspaces/team-nlp/devBoxes/qwen-dev:commitImage`）**：
  ```bash
  curl -X POST https://hub.kubeport.internal/v1/workspaces/team-nlp/devBoxes/qwen-dev:commitImage \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Content-Type: application/json" \
    -d '{
      "repository": "qwen-train",
      "tags": ["v1"],
      "scopes": ["devbox", "train"],
      "useVolumeSnapshot": true
    }'
  ```

等待返回状态 `phase == "SUCCEEDED"` 后，即可获取不可变训练镜像引用与摘要（`digest`）。

## 5. 第四步：提交多机 RDMA 分布式训练作业（`TrainingJob`）

直接复用上一步固化的镜像与同一份 `shared-lustre` 并行卷，通过 `kp-hub` 提交双机 16 卡 `Torchrun` 作业（子集群内部自动配置 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度与 RDMA 直通）：

- **使用 `kp-hub` REST API（`POST /v1/workspaces/team-nlp/trainingJobs`）**：
  ```bash
  curl -X POST "https://hub.kubeport.internal/v1/workspaces/team-nlp/trainingJobs?trainingJobId=qwen-sft-run1" \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Idempotency-Key: train-qwen-sft-run1" \
    -H "Content-Type: application/json" \
    -d '{
      "queue": "workspaces/team-nlp/queues/q-az1-h800",
      "framework": { "type": "TORCHRUN", "workerReplicas": 2 },
      "runtime": {
        "image": "harbor.kubeport.internal/team-nlp/qwen-train:v1",
        "command": ["torchrun", "--nproc_per_node=8", "/workspace/shared/code/finetune.py"],
        "resourcesPerReplica": { "instanceType": "gpu-h800-8x", "rdma": true },
        "mounts": [
          { "volume": "workspaces/team-nlp/volumes/shared-lustre", "mountPath": "/workspace/shared" },
          { "datasetVersion": "workspaces/team-nlp/datasets/alpaca-zh/versions/v2", "mountPath": "/data/alpaca", "readOnly": true }
        ]
      }
    }'
  ```
- **使用 `kpctl` CLI 提交并跟踪日志**：
  ```console
  $ kpctl --workspace team-nlp train submit -f trainjob.json --wait
  $ kpctl --workspace team-nlp train logs qwen-sft-run1
  ```

训练结束后，任务元数据与秒级计量流水永久归档于 `kp-hub` PostgreSQL，完整历史日志留存于算力集群 VictoriaLogs，随时可通过 `kp-hub` / `kpctl` 回溯。

## 6. 第五步：原地只读挂载产出权重上线推理服务（`InferenceService`）

训练产出的模型权重已落在 `shared-lustre` 中，无需导出重打包，直接指定推理引擎镜像并只读挂载共享卷上线服务：

- **使用 `kp-hub` REST API（`POST /v1/workspaces/team-nlp/inferenceServices`）**：
  ```bash
  curl -X POST "https://hub.kubeport.internal/v1/workspaces/team-nlp/inferenceServices?inferenceServiceId=qwen-chat-api" \
    -H "Authorization: Bearer ${KP_TOKEN}" \
    -H "Idempotency-Key: infer-qwen-chat-api" \
    -H "Content-Type: application/json" \
    -d '{
      "queue": "workspaces/team-nlp/queues/q-az1-h800",
      "engine": "VLLM",
      "image": "harbor.kubeport.internal/public/vllm-openai:v0.7.2",
      "instanceType": "gpu-h800-2x",
      "replicas": 2,
      "port": 8000,
      "args": [
        "--served-model-name=qwen-custom",
        "--tensor-parallel-size=2"
      ],
      "mounts": [
        { "volume": "workspaces/team-nlp/volumes/shared-lustre", "mountPath": "/models", "readOnly": true }
      ]
    }'
  ```

当 `phase == "RUNNING"` 时，读取返回的 `endpoint` 即可凭短效 STS 令牌或租户推理密钥直连子集群边缘推理网关调用 OpenAI 兼容推理接口（流量直达边缘不经 `kp-hub` 中转）。

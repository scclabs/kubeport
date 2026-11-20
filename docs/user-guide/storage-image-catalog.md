# 用户使用指南（六）：存储、镜像中心、资产目录与 AI Agent（MCP）接入

本指南介绍支撑核心计算负载的存储卷管理、四合一容器镜像生产、模型/数据集不可变版本目录，以及如何将 `kpctl` 作为标准 MCP Server 接入自动化编程智能体。

## 1. 存储原语使用与无实例流式文件传输（`storage`）

### 1.1 声明独占块存储云盘（`CloudDisk`）与对象存储缓存挂载（`ObjectMount`）

```yaml
# 1. 创建独立于计算实例生命周期的 500GiB 高 IOPS 个人块盘
apiVersion: storage.scclabs.dev/v1alpha1
kind: CloudDisk
metadata:
  name: alice-exp-disk
  namespace: team-nlp
spec:
  workspace: team-nlp
  owner: alice@acme
  size: 500Gi
  deleteWithOwner: false
---
# 2. 将外部对象存储桶通过节点本地 NVMe 读缓存投影为 POSIX 目录
apiVersion: storage.scclabs.dev/v1alpha1
kind: ObjectMount
metadata:
  name: corpus-bucket
  namespace: team-nlp
spec:
  workspace: team-nlp
  type: S3
  endpoint: s3.kubeport.internal
  region: cn-north
  bucket: corp-llm-dataset
  prefix: raw-2026/
  credentialSecretRef: my-bucket-aksk-secret   # 密钥始终保留在本租户命名空间自有 Secret 内
  readOnly: true
  cacheSizeGiB: 200                            # 启用 200GiB 节点本地 NVMe 缓存加速多轮训练读取
```

### 1.2 免启动计算实例流式传输共享卷文件

无需拉起任何 GPU 或 CPU 开发机，直接通过 `kpctl storage` 经由 APIServer 安全代理向租户 `SharedVolume` 浏览、上传代码树或取回训练产物：

```console
# 查看租户获准访问的共享并行卷及子目录
$ kpctl --workspace team-nlp storage volume list
$ kpctl --workspace team-nlp storage ls shared-lustre:/checkpoints

# 流式打包上传本地源码目录树至远端共享卷
$ kpctl --workspace team-nlp storage cp ./src shared-lustre:/code/src

# 将远端训练产出的适配器权重拉回本地
$ kpctl --workspace team-nlp storage cp shared-lustre:/checkpoints/lora-v1 ./local-lora-v1
```

## 2. 四合一声明式镜像生产（`image`）

除直接选用集群预热的 `ClusterImage` 公共底座外，用户可通过统一的 `ImageBuild` 资源按四种模式生产私有镜像并推送到本租户 [Harbor](https://goharbor.io/) 项目（控制器自动签发并维护 `kubeport-registry-pull` 拉取凭据）：

| 构建模式（`ImageBuild.spec.mode`） | 提交目标命名空间 | 核心底层机制与适用场景 |
| :--- | :--- | :--- |
| **`BuildKit`** | `{workspace}-build` 隔离空间 | 运行 Rootless BuildKit，支持 `Git`、`PVC` 或 `Inline` 上下文，适合受版本控制的标准 `Dockerfile` 构建 |
| **`Snapshot`** | `{workspace}` 主运行空间 | 免运行时特权套接字，直接读取目标 `DevBox` 系统盘 PVC 的 `upper/` 增量层追加至基础镜像之上 |
| **`Import`** | `{workspace}-build` 隔离空间 | 将外部镜像或跨可用区镜像拉取同步至当前集群内网 Registry |
| **`Commit`** | `{workspace}` 主运行空间 | 将挂载了持久化根卷的工作负载文件系统导出固化为 OCI 镜像 |

查询可用基础镜像与触发在线构建命令示例：

```console
$ kpctl --workspace team-nlp image list
$ kpctl --workspace team-nlp image build vllm-custom \
    --source git://git.kubeport.internal/team-nlp/custom-vllm.git \
    --dockerfile docker/Dockerfile \
    --wait
```

## 3. 模型与数据集不可变版本登记（`catalog`）

通过 `Model` / `ModelVersion` 与 `Dataset` / `DatasetVersion` 将外部源（`HF` / `S3` / `OCI`）离卡异步物化落盘，或对 `SharedVolume` 中已有清洗成果进行原地零拷贝版本锁定：

```yaml
apiVersion: catalog.scclabs.dev/v1alpha1
kind: Dataset
metadata:
  name: math-reasoning-sft
  namespace: team-nlp
spec:
  displayName: "数学推理监督微调集"
  workspace: team-nlp
  visibility: workspace
  kind: sft
  task: math
---
apiVersion: catalog.scclabs.dev/v1alpha1
kind: DatasetVersion
metadata:
  name: math-reasoning-sft-v2
  namespace: team-nlp
spec:
  dataset: math-reasoning-sft
  version: v2
  sourceType: SharedVolume
  source: datasets/math-sft-v2
  format: parquet
  sharedVolume: shared-lustre
```

版本进入 `Ready` 后，`TrainJob`、`InferService` 与 `RLJob` 直接按名称引用 `math-reasoning-sft-v2` 即可获得内核级只读挂载保护。

## 4. 接入自动化脚本与 AI 编程智能体（`kpctl` & MCP）

### 4.1 确定性机器模式与离线 Schema 自省

设置 `KP_AGENT=1` 后，所有 CLI 命令自动关闭交互提问与 ANSI 颜色控制符，错误在标准错误流以结构化 JSON `{"code","message","hint","retryable"}` 输出：

```console
$ export KP_AGENT=1
$ export KP_WORKSPACE="team-nlp"

# 导出任意 CRD 的精确 JSON Schema 与命令参数规范，消除 Agent 参数幻觉
$ kpctl schema TrainJob
$ kpctl devbox create --help-json
```

### 4.2 注册内置零依赖 MCP Server（`kpctl mcp serve`）

在 Claude Code、Cursor、Codex 等客户端的 MCP 配置中直接挂载 `kpctl mcp serve`：

```json
{
  "mcpServers": {
    "kubeport": {
      "command": "kpctl",
      "args": ["mcp", "serve"],
      "env": {
        "KP_HUB_URL": "https://hub.kubeport.internal:7443",
        "KP_WORKSPACE": "team-nlp"
      }
    }
  }
}
```

接入后，AI Agent 可直接调用 `kp_cluster_list`、`kp_instancetype_list`（先检查物理节点真实可启动槽位再选规格）、`kp_devbox_create`、`kp_image_build`、`kp_train_submit`、`kp_logs`、`kp_schema`（以及启用实验模块时的 `kp_sandbox_claim`、`kp_sandbox_exec`、`kp_rl_submit`）自主完成端到端算力编排与故障诊断。

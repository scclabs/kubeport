# 用户使用指南（六）：存储、镜像中心、资产目录与 AI Agent（MCP）接入

本指南涵盖支撑三大核心计算负载的配套基础服务操作说明，以及如何将 `kpctl` 作为标准 MCP Server 接入主流 AI 编程智能体。

## 1. 存储卷管理与在线文件传输（`storage`）

KubePort 提供四类互补存储资源（对齐[算力牛存储管理体系](https://docs.neogpu.com/fundamentals/storage/)）：

### 1.1 创建个人持久化云盘（`CloudDisk`）与对象存储挂载（`ObjectMount`）

```yaml
# 1. 创建一块独立生命周期的 500GiB 个人全闪云盘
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
# 2. 将存量 S3 / TOS / OSS / MinIO 桶带本地 NVMe 缓存挂载进工作空间
apiVersion: storage.scclabs.dev/v1alpha1
kind: ObjectMount
metadata:
  name: corpus-bucket
  namespace: team-nlp
spec:
  workspace: team-nlp
  type: TOS
  endpoint: s3.kubeport.internal
  region: cn-north
  bucket: corp-llm-dataset
  prefix: raw-2026/
  credentialSecretRef: my-bucket-aksk-secret   # 租户自行创建并持有的 Secret
  readOnly: true
  cacheSizeGiB: 200                            # 启用 200GiB 节点本地缓存加速重复读取
```

### 1.2 免开开发机流式浏览与传输共享存储文件

无需启动 GPU 实例，直接通过 `kpctl storage` 在本地电脑与远端集群 `SharedVolume` 之间列目录、上传代码目录树或下载训练产物：

```console
# 列出租户可见的所有共享卷及目录内容
$ kpctl --workspace team-nlp storage volume list
$ kpctl --workspace team-nlp storage ls shared-lustre:/checkpoints

# 上传本地代码目录至远端共享卷（底层自动 Tar 流式打包解压）
$ kpctl --workspace team-nlp storage cp ./src shared-lustre:/code/src

# 将远端训练产出的 LoRA 适配器下载回本地
$ kpctl --workspace team-nlp storage cp shared-lustre:/checkpoints/lora-v1 ./local-lora-v1
```

## 2. 镜像中心与四合一自定义镜像制作（`image`）

对标[算力牛镜像中心](https://docs.neogpu.com/fundamentals/image-hub/)，平台除提供官方预热 `ClusterImage` 外，支持四种方式构建租户自定义镜像并推送至租户专属 Harbor 项目（自动管理 `kubeport-registry-pull` 拉取凭证）：

| 模式（`ImageBuild.spec.mode`） | 提交流程与命名空间 | 典型使用场景 |
| :--- | :--- | :--- |
| **`BuildKit`** | 提交于 `{workspace}-build` 隔离命名空间，支持 `Git` 仓库、`PVC` 目录或 `Inline` 内联 Dockerfile | 维护可版本化复现的标准训练/推理环境 `Dockerfile` |
| **`Snapshot`** | 提交于 `{workspace}` 主命名空间，`sourceRef` 指向目标 `DevBox` | 将已在开发机中手工调试好的 Conda/Pip 环境一键固化为镜像 |
| **`Import`** | 提交于 `{workspace}-build` 命名空间，指定外部或另一可用区 `baseImage` | 将外部镜像同步缓存至本集群内网 Harbor，或跨可用区迁移镜像 |
| **`Commit`** | 提交于 `{workspace}` 主命名空间 | 将挂载了持久化根卷的运行态工作负载导出为新镜像 |

查看预置镜像与触发在线构建命令示例：

```console
$ kpctl --workspace team-nlp image list
$ kpctl --workspace team-nlp image build vllm-custom \
    --source git://git.kubeport.internal/team-nlp/custom-vllm.git \
    --dockerfile docker/Dockerfile \
    --wait
```

## 3. 模型与数据集版本登记（`catalog`）

通过 `Model`/`ModelVersion` 与 `Dataset`/`DatasetVersion` 将上游 HuggingFace / S3 / OCI 资源或共享存储上的已有目录登记为不可变版本快照，避免不同成员重复下载：

```yaml
apiVersion: catalog.scclabs.dev/v1alpha1
kind: Dataset
metadata:
  name: math-reasoning-sft
  namespace: team-nlp
spec:
  displayName: "数学长思维链微调集"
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

当 `status.phase` 就绪后，工作负载直接按名称引用 `math-reasoning-sft-v2` 即可在容器内只读读取数据。

## 4. 接入 AI 编程智能体（`kpctl` Agent 模式与 MCP Server）

`kpctl` 原生针对 Claude Code、Cursor、Codex 及自研自动化 Agent 进行了深度适配：

### 4.1 在自动化脚本或 Bash Agent 中开启确定性机器模式

设置 `KP_AGENT=1` 后，所有命令强制关闭颜色字符与交互式提问，失败时在 `stderr` 返回包含修正建议 `hint` 的结构化 JSON，并支持离线自省任意资源 Schema：

```console
$ export KP_AGENT=1
$ export KP_WORKSPACE="team-nlp"

# 自省 TrainJob 完整 JSON Schema 与任一子命令精确参数定义
$ kpctl schema TrainJob
$ kpctl devbox create --help-json
```

### 4.2 一键挂载内置 MCP Server（`kpctl mcp serve`）

无需安装任何额外胶水层依赖，直接在智能体客户端的 MCP 配置文件中注册 `kpctl mcp serve`：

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

连接成功后，AI 助手即可直接调用 `kp_cluster_list`、`kp_instancetype_list`（提交前自动检查真实可启动库存）、`kp_devbox_create`、`kp_image_build`、`kp_train_submit`、`kp_logs`、`kp_schema`（以及启用实验模块时的 `kp_sandbox_claim`、`kp_sandbox_exec`、`kp_rl_submit`）自主完成环境构建、任务提交与故障日志诊断。

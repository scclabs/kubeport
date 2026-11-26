# 用户使用指南（六）：存储、镜像中心、资产目录与 AI Agent（MCP）接入

本指南介绍支撑核心计算负载的存储卷管理、五合一容器镜像生产、模型/数据集不可变版本目录，以及如何将 `kpctl` 作为标准 MCP Server 接入自动化编程智能体。

> **接口边界提示**：KubePort 统一通过集群内置的无状态 `kp-apiserver`（REST API、`kpctl` CLI / MCP 与 Web 控制台）对外提供对接，底层 Kubernetes Operator 与 CRD 不对外裸露。下文声明式配置示例均通过 `kpctl` 或 `kp-apiserver` `/v1` API 提交并由控制面自动编排（详见 [第三方 API 对接参考规范](../deployment/api-integration-reference.md)）。

## 1. 存储原语使用与按需流式文件传输（`storage`）

### 1.1 声明独占块存储云盘（`CloudDisk`）与对象存储缓存挂载（`ObjectMount`）

```yaml
# 1. 创建独立于计算实例生命周期的 500GiB 高 IOPS 网络全闪块盘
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
# 2. 声明外部对象存储桶供 DevBox GeeseFS Native Sidecar 直接挂载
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
  credentialSecretRef: my-bucket-aksk-secret   # 密钥始终保留在本租户命名空间内
  readOnly: true
  cacheSizeGiB: 200
```

### 1.2 免启动计算实例流式传输共享卷文件

无需拉起任何开发机，直接通过 `kpctl storage`（通过集群常驻静态 `kp-fileagent` Deployment 与 `/v1/workspaces/{ws}/volumes/{vol}/fs/*` 流式读写）浏览、上传代码目录树或取回训练产物：

```console
$ kpctl --workspace team-nlp storage volume list
$ kpctl --workspace team-nlp storage ls shared-lustre:/checkpoints
$ kpctl --workspace team-nlp storage cp ./src shared-lustre:/code/src
$ kpctl --workspace team-nlp storage cp shared-lustre:/checkpoints/lora-v1 ./local-lora-v1.tar
```

## 2. 五合一声明式镜像生产（`image`）

除直接选用节点预热的 `ClusterImage` 公共底座外，所有模式的 `ImageBuild` 均**统一提交在租户主命名空间 `{workspace}` 下**，由控制器根据构建模式自动路由至隔离构建环境 `{workspace}-build` 或目标卷，并将产物推送到本租户 [Harbor](https://goharbor.io/) 项目：

| 构建模式（`ImageBuild.spec.mode`） | API 提交空间 | 底层安全执行机制与适用场景 |
| :--- | :--- | :--- |
| **`BuildKit`** | `{workspace}`（自动委托 `{workspace}-build` 隔离空间执行） | 运行无特权 Rootless BuildKit，支持 `Git`、`PVC` 或 `Inline` 上下文，适合版本化维护的标准 `Dockerfile` |
| **`BaseImageScript`** | `{workspace}`（自动委托 `{workspace}-build` 隔离空间执行） | 免编写 `Dockerfile`，基于 `spec.baseImage` + 内联脚本 `spec.buildScript` 由无特权 BuildKit 生成镜像层并推送 |
| **`Snapshot`** | `{workspace}`（在主空间运行隔离 Pod 挂载盘） | 挂载目标 `DevBox` 持久化系统盘 PVC 增量层（`upper/`）并通过无特权 `image-helper` 追加生成新 OCI 镜像 |
| **`Import`** | `{workspace}`（自动委托 `{workspace}-build` 隔离空间执行） | 将外部或跨可用区镜像同步导入至本集群内网 Harbor 仓库 |
| **`Commit`** | `{workspace}` | 将挂载了持久化根卷的工作负载文件系统导出固化为 OCI 镜像 |

触发在线构建命令示例：

```console
$ kpctl --workspace team-nlp image list
$ kpctl --workspace team-nlp image build harbor.kubeport.internal/team-nlp/vllm-custom:v1 \
    --context https://git.kubeport.internal/team-nlp/custom-vllm.git \
    -f docker/Dockerfile \
    --wait
```

## 3. 模型与数据集不可变版本登记（`catalog`）

通过 `Model` / `ModelVersion` 与 `Dataset` / `DatasetVersion` 将外部源（`HF` / `S3` / `OCI`）在纯 CPU 辅助节点上两阶段原子下载校验落盘，或对 `SharedVolume` 中已有清洗结果进行原地零拷贝版本锁定：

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

## 4. 接入自动化脚本与 AI 编程智能体（`kpctl` & MCP）

设置 `KP_AGENT=1` 开启确定性 JSON 非交互输出，或在 Claude Code、Cursor、Codex 中直接注册内置零依赖 MCP Server：

```json
{
  "mcpServers": {
    "kubeport": {
      "command": "kpctl",
      "args": ["mcp", "serve"],
      "env": {
        "KP_SERVER": "https://api.kubeport.internal:8080",
        "KP_WORKSPACE": "team-nlp"
      }
    }
  }
}
```

智能体可组合调用内置 MCP 工具：`kp_cluster_list`、`kp_instancetype_list`、`kp_devbox_create`、`kp_image_build`、`kp_train_submit`、`kp_train_exec`、`kp_train_dump_stacks`、`kp_rl_submit`、`kp_sandbox_claim`、`kp_sandbox_exec`、`kp_logs` 与 `kp_schema`，自主完成从容量探测、镜像构建、作业提交到日志排查的全闭环操作。

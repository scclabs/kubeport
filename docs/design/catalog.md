# 模型与数据集目录模块详细架构设计（`modules/catalog`）

- **API Group / Version**：`catalog.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入 `wutz/modeldock`（模型家族与多源不可变权重版本管理），并专项补齐合仓前架构清单中**“数据集管理”**与强化学习轨迹语料（`rl-trajectory`）的统一溯源、离卡纯 CPU 原子物化与跨租户只读共享设计
- **底层生态协同**：HuggingFace Hub / ModelScope、S3 / TOS 对象存储、OCI Artifact Registry（[Harbor](https://goharbor.io/)）、`modules/storage` 并行文件系统
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），将散落在外部模型社区、对象存储桶与共享卷目录中的大体积权重和训练数据集收敛为**具备精确版本指纹（Commit / Digest / SHA-256）且可被计算负载一键只读挂载的一等公民资源**。

## 1. 第一性原理建模：家族（Family）与不可变版本（Version）双层分离

大模型工程中最常见的两类线上事故是“同名目录权重被覆盖导致线上推理回滚无门”与“昂贵的 8 卡 GPU 训练容器卡在公网限速拉取权重空烧卡时”。`modules/catalog` 通过两层正交原语彻底解决：

```mermaid
graph LR
    subgraph "元数据目录层 (Family)"
        M["Model (如 qwen2.5-72b)<br/>visibility: public | workspace<br/>status: latestVersion, versionCount"]
        D["Dataset (如 openr1-math)<br/>kind: pretrain | sft | rl-trajectory | eval | raw"]
    end

    subgraph "不可变快照与离卡物化层 (Version)"
        MV["ModelVersion (v1 / fp8)<br/>sourceType: HF | S3 | OCI | SharedVolume"]
        DV["DatasetVersion (2026q4)<br/>revision + sha256 manifest"]
        Puller["纯 CPU 节点池 artifact-puller Job<br/>.staging-{uid} 分片并发拉取 -> SHA256 校验<br/>-> 原子 rename + .kp-materialized.json"]
    end

    subgraph "只读零拷贝消费层"
        Proj["公共资产只读静态 PV/PVC 投影<br/>或租户 SharedVolume 子路径"]
        WL["DevBox / TrainJob / InferService / RLJob<br/>强制 readOnly: true 一键挂载"]
    end

    M --> MV --> Puller
    D --> DV --> Puller
    Puller --> Proj --> WL
```

## 2. 源码目录布局与纯函数契约

```text
apis/catalog/v1alpha1/
  types.go                        # Model, ModelVersion, Dataset, DatasetVersion
modules/catalog/
  AGENTS.md
  pkg/catalogpack/
    validate.go                   # 纯函数: ParseQuantity 容量安全解析、源 URI 规范校验、子路径防穿越校验
    materialize.go                # 纯函数: 渲染纯 CPU 反亲和 artifact-puller Job、两阶段原子提交脚本与完成信标解析
    family.go                     # 纯函数: 按语义化版本/创建时间聚合计算 latestVersion 与 versionCount
  controller/
    model_controller.go           # 汇总子版本状态回写 ModelStatus
    modelversion_controller.go    # 驱动权重版本校验、异步物化、信标确认与公共只读卷投影请求
    dataset_controller.go         # 汇总数据集版本状态回写 DatasetStatus
    datasetversion_controller.go  # 驱动数据集版本物化、样本数/字节数统计与只读挂载路径发布
```

## 3. 完整 CRD Schema 契约（`catalog.scclabs.dev/v1alpha1`）

### 3.1 家族资源：`Model`（短名 `model`）与 `Dataset`（短名 `ds`）

| 字段路径 | 适用资源 | 类型 / 枚举约束 | 设计语义 |
| :--- | :--- | :--- | :--- |
| `spec.displayName` | 两者共有 | `string`（必填） | 控制台与 CLI 展示名称 |
| `spec.visibility` | 两者共有 | `Enum=public;workspace`（默认 `workspace`） | `public` 为全局只读公共资产（仅平台管理员可写，自动向全租户投影）；`workspace` 为租户私有资产 |
| `spec.workspace` | 两者共有 | `string` | `visibility == workspace` 时必填且必须等于所在 Namespace |
| `spec.family` / `parameterCount` / `modalities[]` / `license` | `Model` | `string` / `[]string` | 模型架构族（如 `Qwen2.5`、`DeepSeek-V3`）、参数规模（`72B`）、模态（`text\|image\|audio\|video`）与开源协议 |
| `spec.kind` / `task` | `Dataset` | `Enum=pretrain;sft;rl-trajectory;eval;raw` | 区分预训练语料、指令微调、强化学习采样轨迹、评测基准与原始文件集 |
| `status.latestVersion` / `versionCount` | 两者共有 | `string` / `int32` | 最新就绪（`Phase == Ready`）的版本标识与总版本计数（裸引用家族名时默认解析至 `latestVersion`） |

### 3.2 版本资源：`ModelVersion`（短名 `modelv`）与 `DatasetVersion`（短名 `dsv`）

| 字段路径 | 类型 | 约束 / 默认值 | 设计语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.model` / `spec.dataset` | `string` | 必填，不可变 | 归属的父级 `Model` 或 `Dataset` 对象名 |
| `spec.version` | `string` | 必填，不可变 | 版本号标识（如 `v1.0`、`bf16`、`q4-k-m`），创建并 `Ready` 后锁死防覆盖 |
| `spec.sourceType` | `ArtifactSourceType` | `Enum=HF;S3;SharedVolume;OCI` | 资产来源协议（兼容 HuggingFace/ModelScope 镜像源、S3/TOS URI、OCI 模型制品与共享卷已有目录） |
| `spec.source` | `string` | 必填，不可变 | 上游引用地址（如 `Qwen/Qwen2.5-72B-Instruct`、`s3://weights/qwen72b/`、`subpath/in/sharedvol`） |
| `spec.revision` | `string` | 可选 | 锁定的上游 Git Commit SHA、Tag 或 OCI Digest |
| `spec.checksumManifest` | `string` | 可选 | 期望的 SHA-256 校验和或校验清单，防止坏块混入 |
| `spec.authSecretName` | `string` | 可选 | 访问私有 HuggingFace Token（`HF_TOKEN`）、私有 S3 或私有 OCI 仓库的本空间 Secret 引用 |
| `spec.sharedVolume` | `string` | 可选 | 指定物化落盘的目标共享并行卷（推荐生产配置，实现多节点训练/推理零拷贝并发读） |
| `spec.mountPath` | `string` | 默认 `/mnt/models` 或 `/mnt/datasets` | 下游工作负载未显式指定 `mountPath` 时的默认容器内挂载路径 |
| `spec.sizeGiB` | `string` / `int32` | 可选（默认 `100Gi`） | 独立卷模式下的预分配容量（内部严格使用 `resource.ParseQuantity` 安全解析，杜绝空值 `MustParse` Panic） |
| `spec.format` | `string` | `safetensors\|gguf\|onnx\|parquet\|jsonl\|webdataset` | 权重或数据集存储格式元数据（供推理引擎模板与样本统计器识别） |
| `spec.pullPolicy` | `string` | `Enum=Always;IfNotPresent`（默认 `IfNotPresent`） | 已存在有效 `.kp-materialized.json` 信标时是否跳过重复拉取 |
| `status.phase` | `string` | `Pending\|Materializing\|Verifying\|Ready\|Failed` | 五态确定性物化状态机 |
| `status.materializedPath` | `string` | 控制器回填 | 在目标共享卷或只读池中的精确不可变相对子路径（如 `.catalog/models/{model}/{version}-{rev8}`） |
| `status.resolvedRevision` / `sizeBytes` / `samples` | `string` / `int64` | 控制器回填 | 实际拉取锁定的精确上游 Commit/Digest、落盘总字节数及数据集样本条数 |

## 4. 关键数据面机制与工程加固

### 4.1 两阶段原子物化协议（彻底消除“PVC Bound 即误判 Ready”半成品上线事故）

1. **阶段一：离卡纯 CPU 隔离下载（`.staging-{uid}`）**：
   - `artifact-puller` `batch/v1.Job` 强制注入 **GPU 节点硬性反亲和**（`nvidia.com/gpu.present DoesNotExist`），确保永远调度至通用纯 CPU 辅助节点池，绝不占用 8 卡训练节点的配套主机 CPU 造成算力碎片；
   - 拉取器支持多线程分片断点续传（`hf_transfer` / S3 Multipart / OCI Blob 并发流），所有数据先写入同文件系统的隐藏临时目录 `.catalog/.staging-{uid}/`；若 Pod 中途被驱逐或网络中断，目标正式路径完全不存在，下游任务绝不会读到半截损坏的 `.safetensors` 文件。
2. **阶段二：完整性校验与原子重命名发布（Atomic Rename + `.kp-materialized.json`）**：
   - 下载完成后，拉取器逐文件核对字节数与 SHA-256 摘要（对 `.parquet`/`.jsonl` 数据集同步快速统计总行数 `samples`），随后执行 POSIX 同文件系统原子 `rename(".staging-{uid}", "{versionDir}")`；
   - 最后写入不可变信标文件 `.kp-materialized.json` 并通过容器 `termination-log` 向控制器上报 `{"resolvedRevision","sizeBytes","samples","materializedPath"}`；控制器仅在确认退出码为 `0` 且回读到有效信标结构后，才将 `Phase` 推进至 `Ready` 并更新父级 `latestVersion`。

### 4.2 原地零拷贝登记（`sourceType: SharedVolume`）与训练产出无缝上架

当用户在 `DevBox` 或 `TrainJob` 中完成模型微调/GRPO 强化学习，权重已直接保存在租户共享并行卷 `/workspace/outputs/ckpt-step-1000` 时：
- 创建 `sourceType: SharedVolume` 的 `ModelVersion`，轻量校验任务仅对目标子目录计算文件清单摘要并创建硬链接快照（硬链接在 Lustre/GPFS 内耗时毫秒级且零额外空间占用，同时防止后续实验覆写原输出目录破坏已发布版本！），秒级变为 `Ready` 直接供 `InferService` 滚动上线。

### 4.3 `visibility: public` 公共模型/数据集跨空间只读投影

平台管理员在 `kubeport-system` 登记 `visibility: public` 的主流开源大模型（如 DeepSeek、Qwen、Llama）或公开评测集后，底层数据落盘在共享并行存储只读公共区，协同 `modules/storage` 自动在所有活跃租户命名空间生成 `ReadOnlyMany` 静态 PV 与 `kp-modelversion-{name}` / `kp-datasetversion-{name}` PVC，租户零重复下载、零配额消耗即可直接以只读方式挂载。

## 5. 分层验证矩阵

- **L0 纯函数单测**：覆盖空容量/非法容量字符串 `ParseQuantity` 错误捕获（零 Panic）、`source` 路径穿越拦截、`latestVersion` 多版本排序归并。
- **L1 EnvTest 集成测试**：模拟拉取 Job 中途 `Failed`（断言尽管 PVC 已 `Bound`，`ModelVersion` 严禁进入 `Ready`）、模拟成功写入 `termination-log` 后状态收敛及父级 `ModelStatus.versionCount` 自增。
- **L2 Kind 闭环测试**：在本地对象存储/HTTP Mock 源拉取测试权重生成 `ModelVersion` → 挂载至 `InferService` 只读消费 → 验证容器内不可篡改权重文件。

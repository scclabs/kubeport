# 模型与数据集目录模块设计文档（`modules/catalog`）

- **API Group / Version**：`catalog.scclabs.dev/v1alpha1`
- **前身子项目来源与补齐定位**：导入自 `https://github.com/wutz/modeldock`（模型权重管理），并专项补齐合仓前规划清单中**“数据集管理（待调研）”**的完整版本化溯源、多源物化拉取与跨工作负载挂载架构
- **产品参考模型**：[算力牛 AIStudio 公共数据](https://docs.neogpu.com/ai-studio/public-data/)、[训练任务准备代码、数据与输出目录](https://docs.neogpu.com/ai-studio/job/prepare-code-data-output.html)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一治理平台公共与租户私有的模型权重家族（`Model`/`ModelVersion`）和训练/评测数据集快照（`Dataset`/`DatasetVersion`）。

## 1. 设计背景与数据集管理调研结论

在大模型全生命周期研发中，模型权重（数十 GB 至上 TB 的 `safetensors` / `gguf`）与训练数据集（`parquet` / `jsonl` / `webdataset` / `arrow` 及强化学习轨迹语料）面临三大共性工程难题：

1. **浮动分支不可复现**：直接让训练 Worker 在启动时执行 `huggingface-cli download Qwen/Qwen2.5-72B` 不仅会在多机并发拉取时触发上游限流并空烧昂贵 GPU 卡时，而且上游分支更新会导致两次实验读取不同权重或数据。
2. **存储路径硬编码耦合**：若开发机、训练脚本和推理服务各自手写 `/mnt/shared/users/alice/v2_clean/data`，一旦目录迁移或团队协作交接极易出错。
3. **数据集与模型同构性**：经调研对比专用重型数据湖组件与 Kubernetes 声明式资产目录，在云原生 AI 平台中，模型与数据集本质上均属于**“家族元数据（Family） + 不可变版本快照（Version） + 异步物化落盘路径（Materialized Path）”**二元结构。将原 `modeldock` 扩展为统一的 `modules/catalog`，能够以一套极简控制器与拉取器（`artifact-puller`）同时闭环模型管理与数据集管理。

```mermaid
graph LR
    subgraph "元数据与版本钉死层 (catalog.scclabs.dev)"
        M["Model (家族元数据)<br/>visibility: public | workspace"] --> MV["ModelVersion (不可变权重快照)<br/>HF / S3 / OCI / SharedVolume"]
        D["Dataset (数据集家族)<br/>pretrain | sft | rl-trajectory | eval"] --> DV["DatasetVersion (不可变语料快照)<br/>parquet / jsonl / webdataset + sha256"]
    end

    subgraph "异步零 GPU 消耗物化层"
        MV & DV -->|NeedMaterialization=true| Puller["纯 CPU 拉取 Pod: kp-pull-{kind}-{name}-{ver}<br/>(artifact-puller 分片断点续传)"]
        Puller --> PVC["目标 SharedVolume 子目录 或<br/>RWX PVC: kp-{kind}-{version}"]
    end

    PVC -->|status.materializedPath 只读挂载| Workloads["DevBox / TrainJob / InferService / RLJob"]
```

## 2. CRD API 详细规范

源码位于 `apis/catalog/v1alpha1/types.go`，包含两对对称的命名空间级资源：

### 2.1 模型资产对：`Model` 与 `ModelVersion`

- **`Model`（短名称 `model` / `mdl`）**：
  - `spec`：`displayName`、`workspace`、`visibility`（`public` 全平台可见 | `workspace` 仅本租户可见）、`family`（如 `Qwen2.5`、`DeepSeek-V3`）、`modalities[]`（`text`/`image`/`audio`/`video`）、`parameterCount`（如 `72B`）、`license`、`tags[]`；
  - `status`：自动聚合同家族下所有版本，维护语义化数值递增排序后的 `latestVersion`（`catalogpack.LatestVersion` 正确处理 `v10 > v9`）与 `versionCount`。
- **`ModelVersion`（短名称 `modelv` / `mv`）**：
  - `spec`：`model`、`version`、`sourceType`（`HF` | `S3` | `SharedVolume` | `OCI`）、`source`、`revision`（锁定上游 Git Commit SHA 或 Tag）、`mountPath`（默认 `/mnt/models`）、`sharedVolume`、`sizeGiB`、`format`（`safetensors`/`gguf`/`onnx`/`huggingface`）、`pullPolicy`（`IfNotPresent` | `Always`）；
  - `status`：`phase`、`resolvedRevision`（实际拉取解析出的精确 Commit）、`sizeBytes`、`materializedPath`（工作负载可直接读取的落盘绝对路径）。

### 2.2 数据集资产对：`Dataset` 与 `DatasetVersion`（补齐设计）

- **`Dataset`（短名称 `ds`）**：
  - `spec`：`displayName`、`workspace`、`visibility`（`public` | `workspace`）、`kind`（原生覆盖五大训练阶段语料分类：`pretrain` 预训练语料 | `sft` 指令微调 | `rl-trajectory` 强化学习偏好与轨迹语料 | `eval` 评测基准集 | `raw` 原始未清洗数据）、`task`（如 `code`、`math`、`vla`）、`tags[]`；
  - `status`：`latestVersion`、`versionCount`。
- **`DatasetVersion`（短名称 `dsv` / `dv`）**：
  - `spec`：`dataset`、`version`、`sourceType`（`HF` | `S3` | `SharedVolume` | `OCI`）、`source`、`revision`、`mountPath`（默认 `/mnt/datasets`）、`sharedVolume`、`format`（`parquet` | `jsonl` | `webdataset` | `arrow`）、`sizeGiB`、`checksum`（Manifest `sha256` 校验和，支撑跨可用区去重校验）；
  - `status`：`phase`、`samples`（样本条数统计）、`sizeBytes`、`materializedPath`。

## 3. 核心物化机制与跨模块消费契约（`pkg/catalogpack`）

1. **双路径零拷贝物化策略（`NeedMaterialization`）**：
   - **原地登记模式（`sourceType: SharedVolume`）**：用户在开发机清洗完数据集或由 `TrainJob` 训练产出新模型权重至共享存储后，直接登记指向该 `SharedVolume` 路径的 `DatasetVersion` / `ModelVersion`，控制器无需启动拉取 Pod，秒级校验就绪并生成版本记录，实现**“训练产出即注册、零数据搬运”**；
   - **外部拉取落盘模式（`HF` / `S3` / `OCI`）**：控制器自动创建 `ReadWriteMany` PVC（`kp-modelversion-{name}` 或 `kp-datasetversion-{name}`，或写入指定 `SharedVolume`）并在纯 CPU 节点拉起一次性 `kp-pull-*` Pod（`2C4G` 资源请求，完全不消耗 GPU），拉取校验完成后退出并固化 `status.materializedPath`。
2. **下游工作负载零耦合挂载**：
   - `TrainJob` 在 `spec.volumes[]` 中声明 `{kind: datasetVersion, name: math-sft-v2, readOnly: true}`；
   - `InferService` 直接声明 `spec.modelVersion: qwen25-72b-v1`；
   - `RLJob` 直接声明 `spec.datasetVersion` 与 `spec.modelVersion`；
   - 各负载模块的纯函数层按统一契约推导 `kp-modelversion-{name}` / `kp-datasetversion-{name}` PVC 挂载至容器内 `/mnt/models` 或 `/mnt/datasets`，全链路默认只读保护，杜绝训练任务意外覆写基座权重或污染标准评测集。

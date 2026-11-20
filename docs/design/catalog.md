# 模型与数据集目录模块设计文档（`modules/catalog`）

- **API Group / Version**：`catalog.scclabs.dev/v1alpha1`
- **前身子项目来源与补齐定位**：导入自 `wutz/modeldock`（模型权重目录），并基于不可变快照与离卡异步物化第一性原理，专项补齐合仓前规划清单中**“数据集管理（待调研）”**的完整架构设计
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一治理平台级与租户私有的模型权重版本（`Model` / `ModelVersion`）和训练评测数据集版本（`Dataset` / `DatasetVersion`）。

## 1. 第一性原理推导：为什么模型权重与数据集共享同一套系统原语？

在大规模 AI 研发中，无论是数十至数百 GB 的模型权重（`safetensors` / `gguf`），还是多阶段训练语料（`parquet` / `jsonl` / `webdataset` / `arrow`），在计算机存储与分布式调度层面对的本质问题是完全同构的：

1. **实验可复现性要求不可变内容快照（Immutability & Pinning）**：上游外部仓库（如 HuggingFace 分支或对象桶浮动前缀）随时可能被覆写更新。若训练任务直接引用浮动分支或手写可变文件目录路径，两次实验将读取不同字节流，破坏科学实验的可复现性。因此资产必须拆分为**“逻辑家族元数据（Family）”**与**“锁定精确 Revision / SHA-256 校验和的不可变版本快照（Version）”**。
2. **昂贵计算卡与慢速广域网 I/O 解耦（Off-GPU Materialization）**：若在 64 台 GPU Worker 启动入口执行外部下载，不仅百机并发拉取极易触发源站限流，更会让昂贵的 HBM 与 Tensor Core 空转等待公网带宽。数据拉取、分片校验与解压必须下沉至**纯 CPU 节点一次性异步物化任务**，就绪后再将落盘的本地并行存储路径只读挂载给计算负载。
3. **训练产出零拷贝闭环（In-Place Registration）**：当 `TrainJob` 或数据清洗任务已经将新权重或处理好的数据集写入集群共享并行存储（`SharedVolume`）时，版本登记应仅做元数据指针锁定与校验，绝不触发多余的数据搬运拷贝。

基于上述同构性，将原 `wutz/modeldock` 统一演进为 `modules/catalog`，用两对完全对称的声明式资源闭环模型管理与数据集管理。

```mermaid
graph LR
    subgraph "元数据与不可变版本层 (catalog.scclabs.dev)"
        M["Model (模型家族元数据)<br/>visibility: public | workspace"] --> MV["ModelVersion (不可变权重快照)<br/>HF / S3 / OCI / SharedVolume"]
        D["Dataset (数据集家族元数据)<br/>pretrain | sft | rl-trajectory | eval | raw"] --> DV["DatasetVersion (不可变语料快照)<br/>parquet / jsonl / webdataset + sha256"]
    end

    subgraph "离卡异步物化层 (零 GPU 占用)"
        MV & DV -->|NeedMaterialization=true| Puller["纯 CPU 拉取 Pod: kp-pull-{kind}-{name}-{ver}<br/>(artifact-puller 并发分片校验下载)"]
        Puller --> PVC["目标 SharedVolume 子路径 或<br/>RWX PVC: kp-{kind}-{version}"]
    end

    PVC -->|status.materializedPath 强制只读挂载| Workloads["DevBox / TrainJob / InferService / RLJob"]
```

## 2. CRD API 详细规范

源码位于 `apis/catalog/v1alpha1/types.go`，包含两对命名空间级资源：

### 2.1 模型资产原语：`Model` 与 `ModelVersion`

- **`Model`（短名称 `model` / `mdl`）**：
  - `spec`：`displayName`、`workspace`、`visibility`（`public` 集群共享可见 | `workspace` 租户隔离可见）、`family`、`modalities[]`（`text`/`image`/`audio`/`video`）、`parameterCount`、`license`、`tags[]`；
  - `status`：自动聚合该家族下已就绪版本，按语义化数值序（`catalogpack.LatestVersion` 保证 `v10 > v9`）输出 `latestVersion` 与 `versionCount`。
- **`ModelVersion`（短名称 `modelv` / `mv`）**：
  - `spec`：`model`、`version`、`sourceType`（`HF` | `S3` | `SharedVolume` | `OCI`）、`source`、`revision`（锁定精确 Commit SHA 或 Tag）、`mountPath`（默认容器模型挂载根路径）、`sharedVolume`、`sizeGiB`、`format`（`safetensors`/`gguf`/`onnx`/`huggingface`）、`pullPolicy`（`IfNotPresent` | `Always`）；
  - `status`：`phase`、`resolvedRevision`、`sizeBytes`、`materializedPath`（物化完成后的确定性挂载路径）。

### 2.2 数据集资产原语：`Dataset` 与 `DatasetVersion`（补齐设计）

- **`Dataset`（短名称 `ds`）**：
  - `spec`：`displayName`、`workspace`、`visibility`（`public` | `workspace`）、`kind`（覆盖现代大模型全链路五类语料：`pretrain` 预训练语料 | `sft` 监督微调 | `rl-trajectory` 强化学习轨迹与奖励偏好集 | `eval` 标准评测基准 | `raw` 原始多模态数据）、`task`、`tags[]`；
  - `status`：`latestVersion`、`versionCount`。
- **`DatasetVersion`（短名称 `dsv` / `dv`）**：
  - `spec`：`dataset`、`version`、`sourceType`（`HF` | `S3` | `SharedVolume` | `OCI`）、`source`、`revision`、`mountPath`（默认容器数据集挂载根路径）、`sharedVolume`、`format`（`parquet` | `jsonl` | `webdataset` | `arrow`）、`sizeGiB`、`checksum`（Manifest `sha256` 摘要，用于完整性核验与跨可用区内容寻址去重）；
  - `status`：`phase`、`samples`（样本记录数）、`sizeBytes`、`materializedPath`。

## 3. 核心物化状态机与跨模块消费契约（`pkg/catalogpack`）

1. **按源类型分流的双路径物化（`NeedMaterialization`）**：
   - **原地零拷贝登记（`sourceType: SharedVolume`）**：针对开发机预处理产出或 `TrainJob` 训练落盘在共享并行卷上的目录，控制器无需拉起下载容器，直接校验路径可达并锁定 `status.materializedPath`，实现“训练产出即版本化资产”；
   - **外部源异步拉取（`HF` / `S3` / `OCI`）**：自动创建 `ReadWriteMany` PVC `kp-{kind}-{name}`（或定位目标 `SharedVolume` 子路径），在纯 CPU 节点池调度一次性 `kp-pull-*` Pod（默认请求 `2C4G` CPU/内存）完成分片下载与 `sha256` 校验，成功后收敛至 `Ready`。
2. **下游工作负载只读保护契约**：
   - `TrainJob`、`InferService`、`RLJob` 与 `DevBox` 均通过统一派生名 `kp-modelversion-{name}` / `kp-datasetversion-{name}` 引用对应存储卷，无跨模块代码依赖；
   - 默认注入 `ReadOnly: true` 挂载约束，从内核文件系统层阻断训练或调试脚本意外篡改基座模型权重或污染评测基准集。

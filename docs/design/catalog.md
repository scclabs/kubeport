# 模型与数据集目录模块设计文档（`modules/catalog`）

- **API Group / Version**：`catalog.scclabs.dev/v1alpha1`
- **前身子项目来源与补齐定位**：导入自 `wutz/modeldock`（模型权重目录），并专项补齐合仓前规划清单中**“数据集管理（待调研）”**的不可变版本溯源、离卡纯 CPU 物化与跨空间共享架构
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一治理平台公共与租户私有的模型权重（`Model` / `ModelVersion`）及多阶段训练数据集（`Dataset` / `DatasetVersion`）。

## 1. 核心架构：不可变快照与双路径物化

模型权重与训练语料共享同一套系统原语：**逻辑家族元数据（Family） + 锁定精确 Revision / SHA-256 的不可变版本（Version） + 离卡纯 CPU 异步物化路径（Materialized Path）**。
- **原地零拷贝登记（`sourceType: SharedVolume`）**：针对已在共享并行卷中清洗完成的语料或训练产出的 Checkpoint，仅做路径与校验和登记，零数据搬运；
- **外部源异步拉取（`HF` / `S3` / `OCI`）**：由纯 CPU 拉取任务分片下载校验落盘，就绪后以内核只读方式挂载至下游 `DevBox`、`TrainJob`、`InferService` 与 `RLJob`。

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经逐行审查现有源码（`modules/catalog/pkg/catalogpack/catalog.go` 与控制器），识别并修正以下**四项会导致控制器崩溃、半拉取脏数据误判就绪、跨空间挂载失败及 GPU 节点碎片化的严重缺陷**：

### 2.1 【重大改进一】消除 `resource.MustParse` 空值导致的 `kp-operator-core` 进程 Panic 崩溃缺陷

- **原代码缺陷诊断**：`catalogpack.ClaimFor` 直接对用户输入的容量字符串调用了 `resource.MustParse(size)`！当用户未填可选容量字段（空字符串 `""`）或填写了非法格式时，`MustParse` 直接抛出未捕获 `panic`，导致整个 `kp-operator-core` 进程（含 `workspace`、`storage`、`image`、`metering` 共 6 个核心模块）瞬间连带崩溃重启！
- **改进设计**：全仓严禁在调谐路径对外部输入调用 `MustParse`；统一改为返回显式 `error` 的 `resource.ParseQuantity`（空值安全回退至默认配额如 `100Gi`），非法格式直接将版本对象置为 `InvalidSpec` Condition 优雅报告。

### 2.2 【重大改进二】修复仅凭 `PVC Bound` 误判物化完成导致的“半截损坏权重上线”缺陷

- **原代码缺陷诊断**：`catalogpack.NeedMaterialization` 在 `pullPolicy: IfNotPresent` 下仅判断 `!pvcBound`。然而空白 PVC 在创建后数秒内即变为 `Bound`，若拉取容器在中途因上游网络闪断退出或控制器重启，由于 PVC 已处于 `Bound` 态，状态机误判无需继续下载，导致下游 `InferService` 挂载到空目录或只下了一半的损坏 `.safetensors` 文件崩溃！
- **改进后的两阶段原子物化协议（Staging → Checksum Verify → Atomic Ready Marker）**：
  1. `artifact-puller` 先将所有分片文件下载至同卷临时隐藏目录 `.staging-{uid}/`；
  2. 全量下载完毕后校验文件列表与 `spec.checksum`（SHA-256 Manifest）一致，执行同文件系统原子目录重命名至目标版本目录，并写入不可变完成信标文件 `.kp-materialized.json`（含 `resolvedRevision`、`sizeBytes`、`completedAt`）；
  3. 控制器仅在拉取 Pod 以退出码 `0` 正常结束且回读验证完成状态（写入 `status.materializedPath`）后才将 `ModelVersion` / `DatasetVersion` 置为 `Ready`；若中途失败则自动清理 `.staging-*` 残留目录支持幂等断点续传。

### 2.3 【重大改进三】打通 `visibility: public` 公共模型/数据集的跨租户只读投影

- **原设计断链**：当平台管理员登记 `visibility: public` 的公共基座模型版本时，其底层 PVC 仅存在于公共管理命名空间，其他租户命名空间（如 `team-nlp`）的工作负载直接引用 `kp-modelversion-{name}` 会因跨命名空间无法挂载 PVC 而卡死。
- **改进设计**：与 `modules/storage` 的 `PublicData` 投影机制对齐——所有 `visibility: public` 的资产统一落盘在并行存储只读公共区，由存储投影控制器自动向所有活跃租户命名空间物化一对一预绑定的 `ReadOnlyMany` 静态 PV 与同名 `kp-modelversion-{name}` / `kp-datasetversion-{name}` PVC。

### 2.4 【重大改进四】强制将 `artifact-puller` 隔离调度至纯 CPU 节点池（防止 GPU 整机产生 CPU 碎片）

- **原代码隐患**：`MaterializePod` 请求 `2 CPU / 4Gi` 内存但未设置任何节点亲和或反亲和规则。若 Kubernetes Scheduler 将该下载 Pod 调度到一台空闲的 8 卡 H800 服务器上，这台物理机因被扣掉 2 核 CPU 而无法再容纳要求整机全部 CPU 核的 `8×H800` 训练规格（导致 `Startable(8xH800)` 从 `1` 跌为 `0`，一张 GPU 没用却废掉整台 8 卡节点）！
- **改进设计**：所有平台级纯 CPU 辅助任务（`artifact-puller`、`PublicData` `kp-sync-*`、`kp-fileagent`、`BuildKit`）默认自动注入针对 `nvidia.com/gpu` 节点的硬性反亲和（或定向绑定纯 CPU 辅助池 `nodeSelector`），严禁挤占 GPU 计算节点的配套主机 CPU 与内存槽位。

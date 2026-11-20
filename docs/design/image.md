# 镜像船坞与构建模块设计文档（`modules/image` & `cmd/image-helper`）

- **API Group / Version**：`image.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `imagedock` 设计方案，整合 [wutz/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) 与 [wutz/workspace/pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor)
- **底层生态协同**：[Harbor](https://goharbor.io/)、Rootless BuildKit、OCI Image Spec、CSI `VolumeSnapshot`、[Spegel](https://spegel.dev/docs/overview/) / [Dragonfly](https://d7y.io/docs/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），提供公共基础镜像预热目录、租户镜像仓库配额治理，以及免宿主机特权套接字的四合一镜像生产管线。

## 1. 核心架构：零宿主机特权 Agent 与四模统一生产接口

1. **零宿主机 `containerd.sock` 特权暴露**：开发机保存为镜像（`Snapshot`）直接在普通一次性辅助 Pod 中读取持久化系统盘增量目录构造标准 OCI Layer 并远程追加至基础镜像 Manifest 之上（数十 GB 基础层零网络重复上传）；节点镜像预热直接编排原生 Pre-pull `DaemonSet` 交由 Kubelet 拉取。
2. **四合一声明式构建模型（`ImageBuild`）**：统一覆盖 `BuildKit`（Dockerfile 在线构建）、`Snapshot`（开发机增量快照固化）、`Import`（外部/跨区镜像同步）与 `Commit`（持久化卷导出）。

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

对照现有源码（`imagebuild_controller.go` 与 `pkg/imagehelper`），针对用户体验分裂、数据一致性与安全性识别并改进以下四项关键设计：

### 2.1 【重大改进一】消除 `ImageBuild` 提交命名空间分裂的反直觉 API 设计

- **原设计不合理处**：早期实现为了复用 Kubernetes 同命名空间 `OwnerReference` 垃圾回收，强行规定用户必须把 `BuildKit` 和 `Import` 模式的 `ImageBuild` 提交到 `{workspace}-build` 命名空间，而把 `Snapshot` 和 `Commit` 模式提交到 `{workspace}` 主命名空间！这把控制器底层的内部实现限制暴露给了终端用户和第三方集成 API，极易导致调用方提交错命名空间报错，且查询一个租户的构建历史还要跨两个命名空间拼接。
- **改进后的单一入口与跨命名空间生命周期管理**：

```mermaid
graph LR
    User["用户 / kp-hub API"] -->|所有模式统一提交至主空间| IB["{workspace} 命名空间:<br/>ImageBuild CR (带 Finalizer)"]
    IB --> Ctrl["ImageBuildReconciler<br/>(标签映射 EnqueueRequestsFromMapFunc)"]
    Ctrl -->|BuildKit / Import 模式:<br/>打标委托隔离空间运行| BKPod["{workspace}-build 隔离命名空间:<br/>Rootless BuildKit / Import Pod"]
    Ctrl -->|Snapshot / Commit 模式:<br/>就近读取系统盘或快照卷| SnapPod["{workspace} 主命名空间:<br/>image-helper Pod"]
```

  1. **API 入口 100% 收敛**：无论何种构建模式，所有 `ImageBuild` CR **一律创建在租户主命名空间 `{workspace}` 下**，与 `DevBox`、`TrainJob`、`ImageRepository` 完全统一；
  2. **跨空间无感垃圾回收**：当模式为 `BuildKit` 或 `Import` 时，控制器在受限隔离空间 `{workspace}-build` 中创建构建 Pod（不使用跨命名空间非法的 `OwnerReference`），通过标签 `image.scclabs.dev/build-name: {name}` + `handler.EnqueueRequestsFromMapFunc` 实时监听构建 Pod 状态变化，并利用已有的 `image.scclabs.dev/finalizer` 在构建结束或 CR 删除时确定性清理 `{workspace}-build` 下的 Pod 与临时 ConfigMap。

### 2.2 【重大改进二】消除运行态开发机在线 `Snapshot` 的脏页损坏与 RWO 抢锁冲突

- **原代码缺陷诊断**：早期 `resolveSource` 在开发机仍处于 `Running` 活跃写盘状态时，直接拉起辅助 Pod 挂载同一块 RWO `{devbox}-system` PVC 读取文件系统：
  1. 若开发机内正在执行 `pip install` 或编译链接，直接遍历活跃目录会打入半写状态的损坏 `.so` 文件或未刷盘脏页；
  2. 许多企业级块存储 CSI 禁止同一块 RWO 卷被两个不同 Pod（即便同节点）并发挂载，会导致快照 Pod 卡死在 `ContainerCreating`。
- **改进后的分级一致性快照机制与体积熔断门禁**：
  1. **首选路径（CSI `VolumeSnapshot` 写时复制克隆）**：若底层块存储 `StorageClass` 关联了 `VolumeSnapshotClass`，控制器先对 `{devbox}-system` 创建秒级原子快照并派生临时只读 PVC 供 `image-helper` 挂载提取（**零停机、跨任意节点可调度、文件系统时间点强一致**），推送完成后自动级联销毁临时快照与克隆卷；
  2. **回退路径（安全挂起快照）**：若底层存储不支持 CSI 快照且目标 `DevBox` 处于 `Running` 态，需显式开启 `allowLiveSnapshot` 或在挂起（`Paused`）状态下执行导出，杜绝静默产出损坏镜像；
  3. **增量层体积预检门禁（`maxLayerSizeGiB`）**：`image-helper snapshot` 在打包前先扫描增量目录总大小，若超过合理阈值（默认 `25 GiB`，通常源于用户误将大型数据集或 Checkpoint 放在了系统盘而非 `SharedVolume`），立即快速失败并打印占空间 Top-5 大文件路径提示用户迁移，避免生成百 GB 臃肿镜像拖垮后续千卡分发。

### 2.3 【重大改进三】修正 `ParseResult` 8KiB 日志截断脆弱性

- **原代码隐患**：`podLogTail` 从容器标准输出流式读取**前 8KiB**（`for len(out) < maxLog` 从流开头读 8KB 即 `break`！当 `TailLines: 200` 中包含单行超长编译输出超过 8KiB 时，位于最末一行的 JSON 结果行被直接截断丢弃！），导致明明已经成功推送到 Harbor 的 30 分钟构建任务被误判为 `NoResult` 失败！
- **改进设计**：利用 Kubernetes 原生 **`terminationMessagePath: /dev/termination-log`**（`terminationMessagePolicy: FallbackToLogsOnError`）机制——`image-helper` 与 `BuildKit` 包装器将精确的 `{"image","digest","sizeBytes"}` JSON 直接写入 `/dev/termination-log`，控制器直接从 `pod.Status.ContainerStatuses[0].State.Terminated.Message` 原子读取结构化产物元数据，将标准输出日志纯粹留给排障展示，彻底解耦日志长度与控制面状态回传！

### 2.4 声明式物理配额、引用感知 GC 与两级分发加速

1. **显式物理配额与末位标签原子清理**：`ImageRepository.spec.quotaGiB` 同步映射为 Harbor Project 硬配额；删除标签时若检测到为该 Digest 唯一标签，自动升级调用 `DeleteArtifact` 级联清除底层 Manifest，防止覆盖推送 `:latest` 产生悬空制品占满配额。
2. **Pre-pull 预热与 P2P 分工**：高频公共底座 `ClusterImage` 通过 `kp-warm-{name}` `DaemonSet` 提前落盘；租户动态产出的新镜像与节点 containerd 层的无状态 P2P 分发组件（[Spegel](https://spegel.dev/docs/overview/) / [Dragonfly](https://d7y.io/docs/)）正交配合，消除百机并发拉取时的中心 Harbor 出口带宽瓶颈。

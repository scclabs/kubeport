# 镜像船坞与构建模块详细架构设计（`modules/image` & `cmd/image-helper`）

- **API Group / Version**：`image.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：合并镜像目录、Harbor 项目/配额治理、OCI Config 静态兼容性检查与无特权构建管线设计
- **底层生态协同**：[Harbor](https://goharbor.io/)、Rootless BuildKit、OCI Image Spec、`cmd/image-helper`、[Spegel](https://spegel.dev/docs/overview/) / [Dragonfly](https://d7y.io/docs/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），采用**纯控制面 + 按需一次性辅助任务（无常驻节点特权 Agent、零宿主机容器运行时 Socket 挂载）**架构，提供公共镜像预热编排、集群级 `ImageRegistry` 与工作空间级 `ImageRepository` 配额治理、免拉层 OCI 静态兼容性预检，以及**五合一**（`BuildKit` / `Snapshot` / `Import` / `Commit` / `BaseImageScript`）无特权镜像生产管线。

## 1. 原始架构继承与第一性原理边界矩阵

延续前身 `imagedock`“**镜像进港导入、船台构建组装、静态质检准入、凭据签发出港**”闭环定位，同时按第一性原理剥离商业免费额度与宽限期策略（存储上限由显式物理配额 `quotaBytes` 控制，物理用量暴露给 `modules/metering` 客观采集）：

| 功能子域 | 原始来源 | 承载子包 / 组件 | 核心机制与协同边界 |
| :--- | :--- | :--- | :--- |
| **公共预置镜像目录与可用范围过滤** | `imagedock` (`ClusterImage`) | `controller/clusterimage_controller.go` | 管理官方基础镜像（CUDA、PyTorch、vLLM、SGLang、Megatron、verl 等）及 `devbox` / `train` / `inference` 可用范围（`Scopes`） |
| **租户私有 Harbor 项目、双凭据与显式物理配额** | [wutz/workspace/pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) + `imagedock` | `pkg/harbor` + `imageregistry_controller.go` | 幂等创建租户 Harbor Project、下发 `SetStorageQuota` 硬配额，签发 Kubelet 拉取与开发机免密推送双格式 Robot Secret |
| **悬空无标签制品（Untagged Artifact）原子清理** | `imagedock` (`RemoveTagOrArtifact`) | `pkg/harbor` + `imagerepository_controller.go` | 解决 `DeleteTag` 删除末位标签后残留 Untagged 制品吞噬配额的痛点，末位标签自动升级为 `DeleteArtifact` 并支持 Harbor Retention 保留策略 |
| **Dockerfile 构建与零 Dockerfile 脚本构建** | [wutz/imagebuild/pkg/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) + `imagedock` | `pkg/builder` + `{workspace}-build` 隔离空间 | 纯函数渲染 `DockerfileConfigMap` 与 Rootless BuildKit 任务，绑定 `operator/imagebuild.json` Localhost Seccomp、仓库加速镜像源与 GPU 节点反亲和 |
| **开发机保存为镜像（免运行时 Socket 增量导出）** | `imagedock` (`pkg/committer`) | `cmd/image-helper` + `pkg/committer` | 读取开发机持久化系统盘增量目录（优先走 CSI `VolumeSnapshot` 一致性克隆），转换 OverlayFS 删除标记为标准 OCI `.wh.` 层并流式追加至基础镜像 Manifest |
| **外部镜像导入与跨可用区（Cross-AZ）流式迁移** | `imagedock` (`pkg/importer`) | `pkg/importer` | 控制器内置有界协程池或轻量辅助任务执行免落盘 Blob 分块流式拷贝，公共基础层自动跳过重复传输 |
| **免拉层 OCI Config 静态兼容性预检** | `imagedock` (`pkg/inspector`) | `pkg/inspector` | 仅拉取数 KB 的 OCI Image Configuration JSON，秒级校验 CPU 架构/OS、CUDA/框架环境变量及阻塞式 `Entrypoint` 风险 |
| **Harbor 事件实时回流纳管** | `imagedock` (`webhook/harbor_receiver.go`) | `:9443/webhooks/harbor` 接收器 | 监听 Harbor `PUSH_ARTIFACT` / `DELETE_ARTIFACT` 事件，开发机内手工 `buildx` / `crane` 推送后秒级自动创建或刷新 `ImageRepository` 与静态质检报告 |
| **公共核心底座免 Agent 节点预热** | `imagedock` (`pkg/warmer`) | `pkg/warmer` (`--warmup-driver=daemonset\|kruise`) | 针对显式开启 `warmup: true` 的 Top 5–10 大体积底座镜像渲染原生 K8s Pre-pull `DaemonSet`（`maxUnavailable: 10%` + 低优 `PriorityClass`）或可选 `ImagePullJob` |
| **千卡并发拉取 P2P 分发加速** | 集群底座正交协同 | [Spegel](https://spegel.dev/docs/overview/) 或 [Dragonfly](https://d7y.io/docs/) | 由宿主机 containerd Registry Mirror 层透明接管租户新构建私有镜像的机架内节点间 P2P 分发，`modules/image` 零耦合 |

## 2. 源码目录布局与纯函数分层契约

严格延续 [wutz/imagebuild/pkg/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) 与 [Kubebuilder 模块化规范](https://book.kubebuilder.io/reference/submodule-layouts.html)中“**纯函数包零集群/网络 I/O，100% 可离线单测**”的工程传统：

```text
apis/image/v1alpha1/
  types.go                        # ClusterImage, ImageRegistry, ImageRepository, ImageBuild (5 种 BuildMode)
pkg/harbor/
  client.go                       # EnsureProject, EnsureRobot, SetStorageQuota, RemoveTagOrArtifact
modules/image/
  AGENTS.md
  pkg/
    imagebuild/imagebuild.go      # 纯函数: 构建模式校验、Dockerfile/Script 渲染、BuildKit Pod/Helper 渲染与隔离命名空间生成
    imagehelper/{oci,layer,inode_*}.go  # 纯 Go OCI 层打包、OverlayFS whiteout 转换与 Manifest 追加导出
    inspector/inspector.go        # 免拉层 OCI Config 静态解析与兼容检查
  controller/
    register.go                   # 注册控制器
    clusterimage_controller.go    # 同步公共镜像状态并编排 DaemonSet 节点预热
    harbor.go                     # Harbor 凭据与仓库治理辅助
    imagerepository_controller.go # 同步工作空间 Harbor Project、配额与 kubeport-registry-pull / kubeport-docker-config Secret
    imagebuild_controller.go      # 统一调谐五模式构建生命周期与 {workspace}-build / 工作空间双路径清理
cmd/image-helper/
  main.go                         # 无特权一次性辅助容器入口（snapshot / import / commit）
```

## 3. 完整 CRD Schema 契约（`image.scclabs.dev/v1alpha1`）

### 3.1 `ClusterImage`（Cluster-Scoped，短名 `ci`）

| 字段路径 | 类型 | 必填 / 默认值 | 语义与调谐行为 |
| :--- | :--- | :--- | :--- |
| `spec.displayName` / `image` | `string` | 必填 | 展示名称与集群内完整镜像引用 |
| `spec.scopes[]` | `[]string` | 可选（空表示全范围） | 允许使用范围：`devbox` \| `train` \| `infer` \| `rl` \| `sandbox` |
| `spec.category` / `description` | `string` | 可选 | 目录分类与描述说明 |
| `spec.warmup` | `ImageWarmupSpec` | 可选 | 节点预热结构：`enabled`（`bool`）、`nodeSelector`（`map[string]string`）、`cron`（可选 5 段定期刷新） |
| `spec.registries[]` / `recommendedInstanceTypes[]` | `[]string` | 可选 | 关联 `ImageRegistry` 与控制台推荐规格 |
| `status.phase` / `digest` / `sizeBytes` | 状态字段 | 控制器回填 | 就绪状态、镜像 Digest 与大小 |
| `status.warmNodes` / `totalNodes` | `int32` | 控制器回填 | 已预热节点数与目标节点总数 |

### 3.2 `ImageRegistry`（Cluster-Scoped，短名 `reg`）

由平台管理员配置一个或多个共享 Harbor/OCI 仓库源（默认取 `spec.default: true` 或名为 `default` 的实例）：
- **Spec**：`host`（必填仓库域名）、`insecure`（`bool`）、`adminSecretRef`（管理账号 Secret）、`default`（`bool`）、`replicas[]`（异地/跨区对等同步节点 `{name, host, secretRef}`）；
- **Status**：`phase`、`conditions`、`observedGeneration`。

### 3.3 `ImageRepository`（Namespace-Scoped，短名 `irepo`）

按工作空间声明专属 Harbor 项目、配额与推送/拉取凭据投影（如 `cr.kubeport.internal/{workspace}/...`）：
- **Spec**：`workspace`、`registry`（引用集群级 `ImageRegistry`）、`project`（Harbor 项目名）、`quotaGiB`、`retentionDays`（Schema 预留）、`public`（Schema 预留）；
- **Status**：生成 `kubeport-registry-pull`（`ImagePullSecretName`）与 `kubeport-docker-config`（`DevBoxDockerConfigSecret`），记录 `phase`、`usedBytes`、`conditions`。

### 3.4 `ImageBuild`（Namespace-Scoped，短名 `ib`）

所有构建请求**一律提交在工作空间命名空间 `{workspace}` 下**，通过 **`spec.mode`** 枚举互斥选择 5 种构建管线：

| `spec.mode` 枚举值 | 核心关联 Spec 字段 | 执行位置与底层机制 |
| :--- | :--- | :--- |
| **`BuildKit`** | `dockerfile`（内联）或 `buildContext{type, gitURL, gitBranch, gitSecretRef, dockerfile, pvcName, subPath}`、`targetImage` | 隔离构建空间 `{workspace}-build`（`BuildNamespace`）运行无特权 Rootless BuildKit |
| **`BaseImageScript`** | `baseImage` + `buildScript`（纯命令脚本）、`targetImage` | 隔离构建空间 `{workspace}-build` 转译生成并由 BuildKit 执行推送 |
| **`Snapshot`** | `sourceRef`（DevBox 名，将 `upper/` 增量层追加至基础层）、`targetImage` | 在工作空间 `{workspace}` 运行无特权 `image-helper` 并锚定系统盘所在节点只读读取 |
| **`Import`** | `sourceRef`（外部公网镜像地址）、`targetImage`、`registry` | 隔离空间将外部/跨区镜像同步导入内网 Harbor |
| **`Commit`** | `sourceRef`（负载 PVC/快照源）、`targetImage` | 在工作空间导出持久化容器文件系统为新 OCI 镜像 |

- **通用控制字段**：`workspace`、`targetImage`（必填）、`registry`、`baseImage`、`buildScript`、`buildContext`、`dockerfile`、`sourceRef`、`env`、`timeoutSeconds`、`noCache`；
- **Status**：`phase`（`Pending` \| `Running` \| `Succeeded` \| `Failed`）、`builderPod`、`builderNamespace`、`digest`、`sizeBytes`、`message`、`conditions`。

## 4. 核心安全与隔离机制

1. **隔离构建命名空间 `{workspace}-build`（`BuildNamespace`）**：
   - `BuildKit` 与 `BaseImageScript` 构建执行用户提供的任意脚本，因此强制放入独立的 `{workspace}-build` 命名空间，配齐构建配额与隔离网络策略，彻底无法读取业务命名空间的 `SharedVolume` / `ObjectMount`；
   - `Snapshot` 与 `Commit` 需只读挂载开发机或工作负载系统盘 RWO PVC（`BuildPodNamespace`），因此调度于工作空间命名空间且亲和绑定到原系统盘所在节点。
2. **免容器运行时 Socket 的 DevBox 增量导出**：`cmd/image-helper` 直接分析系统盘 `upper/` 增量目录与 OverlayFS whiteout（转换为 OCI `.wh.` 删除标记），流式打包追加增量 tar 层至远端 Registry，无需挂载宿主机 Docker / containerd Socket（也不依赖 CSI `VolumeSnapshot`）。
3. **免 Agent 节点预热（`ClusterImage.spec.warmup`）**：开启 `warmup.enabled: true` 时在系统命名空间维护低优预拉取 `DaemonSet`，使基础镜像预热在目标节点就绪。

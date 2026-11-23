# 镜像船坞与构建模块详细架构设计（`modules/image` & `cmd/image-helper`）

- **API Group / Version**：`image.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入 `wutz/imagedock` 详细设计规范，整合 [wutz/imagebuild/pkg/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild)（`v0.2.0`）与 [wutz/workspace/pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor)（`v0.5.2`）
- **底层生态协同**：[Harbor](https://goharbor.io/)、Rootless BuildKit、OCI Image Spec、CSI `VolumeSnapshot`、[Spegel](https://spegel.dev/docs/overview/) / [Dragonfly](https://d7y.io/docs/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），采用**纯控制面 + 按需一次性辅助任务（无常驻节点特权 Agent、零宿主机容器运行时 Socket 挂载）**架构，提供公共镜像预热编排、租户镜像仓库物理配额与悬空制品治理、免拉层 OCI 静态兼容性预检，以及四合一自定义镜像生产管线。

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
  types.go                        # ClusterImage, ImageRegistry, ImageRepository, ImageBuild, ImageInspection
pkg/harbor/
  client.go                       # EnsureProject, EnsureRobot, SetStorageQuota, RemoveTagOrArtifact, Retention
  harbortest/                     # 内存态 Mock Harbor v2 HTTP Server（供单测与 envtest 使用）
modules/image/
  AGENTS.md
  pkg/
    naming/                       # 纯函数：内网/公网仓库 URI 拼接、Tag 清洗、确定性子资源命名
    builder/                      # 纯函数：CleanPath、BaseImageScript 转译、DockerfileConfigMap、BuildKit Pod/Job、ParseResult
    committer/                    # 纯函数与流式归档：增量容量统计、OverlayFS whiteout -> OCI .wh. 转换、Manifest 追加层封装
    importer/                     # 免落盘流式 Registry 同步器（支持公网导入与跨 AZ Harbor 对拷）
    inspector/                    # 纯规则引擎 EvaluateConfig(cfg, scopes) -> ImageInspection
    warmer/                       # 纯函数：按 warmupNodeSelector 聚合渲染原生 Pre-pull DaemonSet 或 Kruise ImagePullJob
  controller/
    clusterimage_controller.go    # 同步公共镜像 Digest/Size、执行 OCI 预检、调谐预热工作负载
    imageregistry_controller.go   # 调谐租户 Harbor Project、物理配额、双 Robot Secret 与令牌轮换
    imagerepository_controller.go # 同步制品列表、执行 PruneTags 原子清理与悬空制品 GC
    imagebuild_controller.go      # 统一调谐四模式构建生命周期、跨命名空间标签 Watch 与 Finalizer 回收
    harbor_webhook.go             # 处理 Harbor PUSH_ARTIFACT / DELETE_ARTIFACT 实时推送回调
cmd/image-helper/
  main.go                         # 无特权一次性辅助容器入口（snapshot / import / buildkit 包装器，向 termination-log 写回结构化结果）
```

### 核心纯函数签名契约

- `builder.CleanPath(p string) (string, error)`（继承自 [wutz/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild)）：将路径规整为相对仓库根目录的安全相对路径，若为绝对路径或通过 `..` 越出根目录则直接返回错误阻断构建。
- `builder.RenderScriptDockerfile(src BaseImageScriptSource) string`：将零 Dockerfile 模式下的 `baseImage`、`env`、`workDir` 与 `commands[]` 确定性转译为带 `SHELL ["/bin/sh", "-c"]` 与 `RUN set -euxo pipefail && ...` 合并层的标准 Dockerfile 文本。
- `inspector.EvaluateConfig(cfg *OCIConfig, targetArch string, scopes []ImageScope) ImageInspection`：纯内存判定架构/OS 匹配性、提取 `CUDA_VERSION` / `PYTORCH_VERSION` / `VLLM_VERSION` / `NVIDIA_VISIBLE_DEVICES`，并在 `scopes` 含 `train` 且 `Entrypoint` 为非透传阻塞式二进制时生成显式 `Warnings`。
- `harbor.RemoveTagOrArtifact(ctx, project, repo, tag)`：先调用 `ListArtifacts` 查询目标 Tag 所属 Manifest 的全部 `Tags`；当 `len(artifact.Tags) == 1 && artifact.Tags[0] == tag` 时直接调用 `DeleteArtifact(project, repo, digest)` 彻底释放配额，多标签共存时仅调用 `DeleteTag`。

## 3. 完整 CRD Schema 契约（`image.scclabs.dev/v1alpha1`）

### 3.1 公共结构：`ImageScope` 与 `ImageInspection`

| 字段路径 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `ImageScope` | `string` | `Enum=devbox;train;inference;rl;sandbox` | 声明该镜像允许被哪些计算工作负载挂载消费 |
| `inspection.architecture` | `string` | 只读回填 | OCI Config 声明的 CPU 架构（如 `amd64`、`arm64`） |
| `inspection.os` | `string` | 只读回填 | 操作系统标识（标准为 `linux`） |
| `inspection.cudaVersion` | `string` | 只读回填 | 从镜像环境变量提取的 CUDA 版本（如 `12.4`） |
| `inspection.frameworkVersion` | `string` | 只读回填 | 提取的主框架版本（如 `PyTorch 2.5.1`、`vLLM 0.7.2`） |
| `inspection.entrypoint` / `cmd` | `[]string` | 只读回填 | 原始 `Entrypoint` 与 `Cmd` 数组 |
| `inspection.workingDir` | `string` | 只读回填 | 默认工作目录 |
| `inspection.hasNvidiaEnv` | `bool` | 只读回填 | 是否包含 `NVIDIA_VISIBLE_DEVICES` / `CUDA_HOME` 等加速环境声明 |
| `inspection.compatible` | `bool` | 只读回填 | 对照集群架构与声明 `scopes` 的综合准入判定（`false` 时准入层拦截提交） |
| `inspection.warnings` | `[]string` | 只读回填 | 非阻断性风险提示（如 `Entrypoint` 可能吞掉分布式训练启动命令） |
| `inspection.inspectedAt` | `metav1.Time` | 只读回填 | 最近一次免拉层静态扫描完成时间 |

### 3.2 `ClusterImage`（Cluster-Scoped，短名 `cimg`）

| 字段路径 | 类型 | 必填 / 默认值 | 语义与调谐行为 |
| :--- | :--- | :--- | :--- |
| `spec.displayName` | `string` | 必填 | 展示名称，如 `"PyTorch 2.5.1 + CUDA 12.4 (Ubuntu 22.04)"` |
| `spec.category` | `string` | `base\|training\|inference\|rl\|sandbox` | 预置镜像分类目录标签 |
| `spec.image` | `string` | 必填 | 集群内网高速拉取完整引用 |
| `spec.scopes` | `[]ImageScope` | `MinItems=1` | 允许使用该镜像的计算模块集合 |
| `spec.recommended` | `bool` | `false` | 是否标记为该类别默认推荐底座 |
| `spec.warmup` | `bool` | `false` | 是否开启免 Agent 节点后台预拉取（仅建议对 Top 5–10 核心大镜像开启） |
| `spec.warmupNodeSelector` | `map[string]string` | 可选 | 限定仅在匹配标签的目标资源池节点执行预热 |
| `status.digest` / `sizeBytes` | `string` / `int64` | 控制器回填 | 远端 Manifest 精确摘要与压缩层总字节数 |
| `status.inspection` | `*ImageInspection` | 控制器回填 | 静态兼容性预检报告 |
| `status.warmupWorkloadName` | `string` | 控制器回填 | 关联的预热 `DaemonSet` 或 `ImagePullJob` 名称 |
| `status.targetWarmupNodes` / `readyWarmupNodes` | `int32` | 控制器回填 | 目标预热节点总数与已完成本地缓存拉取的就绪节点数 |

### 3.3 `ImageRegistry`（Namespace-Scoped，固定单实例名 `default`）

由 `WorkspaceReconciler` 在初始化租户命名空间 `{workspace}` 时自动创建并维护：

| 字段路径 | 类型 | 必填 / 默认值 | 语义与调谐行为 |
| :--- | :--- | :--- | :--- |
| `spec.harborProject` | `string` | 默认同 `{workspace}` | 映射的 Harbor 项目名称 |
| `spec.quotaBytes` | `*int64` | 可选（`-1` 为不限） | 显式物理存储配额字节数，直接同步至 `harbor.SetStorageQuota`（零免费档位耦合） |
| `spec.autoPruneUntagged` | `bool` | `true` | 是否定期自动清理 `len(tags) == 0` 的悬空无标签制品 |
| `spec.retainLatestTagCount` | `int32` | 可选（`0` 不裁剪） | 单仓库最多保留最近推送的 Tag 数量（下发 Harbor Retention 策略） |
| `spec.rotateTokenRevision` | `string` | 可选 | 变更该字符串即触发 Harbor Robot 密钥重置并原子刷新双 Secret |
| `status.phase` | `string` | `Provisioning\|Active\|Error` | 仓库就绪生命周期状态 |
| `status.harborProjectId` | `int64` | 控制器回填 | Harbor 内部数字项目 ID |
| `status.internalEndpoint` / `externalEndpoint` | `string` | 控制器回填 | 集群内网免流量拉取域名与集群外公网推送域名 |
| `status.quotaBytes` / `usedBytes` / `artifactCount` | `int64` | 控制器回填 | 实时生效配额、已用物理字节数（供 `metering` 采集）与制品总数 |
| `status.pullSecretName` | `string` | `kubeport-registry-pull` | `kubernetes.io/dockerconfigjson` 类型，供工作负载 Pod `imagePullSecrets` 挂载 |
| `status.devBoxConfigSecretName` | `string` | `kubeport-docker-config` | 含内外网双域名凭据的 `config.json`，供开启容器构建的开发机免登录直推 |

### 3.4 `ImageRepository`（Namespace-Scoped，短名 `irepo`）

映射租户项目下的单个镜像仓库（如 `cr.kubeport.internal/{workspace}/llama-env`）：
- **Spec**：`repositoryName`、`scopes[]`（默认 `["devbox","train","inference"]`）、`resourceLabels`、`pruneTags[]`（声明需原子移除的标签列表）、`description`。
- **Status**：`internalRepoURI`、`externalRepoURI`、`artifacts[]`（每项含 `digest`、`tags[]`、`sizeBytes`、`pushedAt`、`sourceType`、`inspection`）、`lastSyncedTime`、`conditions`。

### 3.5 `ImageBuild`（Namespace-Scoped，短名 `ib`）

所有构建请求**一律提交在租户主命名空间 `{workspace}` 下**，通过 CRD CEL 规则强制四选一互斥：

```text
+kubebuilder:validation:XValidation:rule="(has(self.dockerfile) ? 1 : 0) + (has(self.baseImageScript) ? 1 : 0) + (has(self.externalImport) ? 1 : 0) + (has(self.devBoxCommit) ? 1 : 0) == 1"
```

| 构建模式字段 | 核心子字段契约 | 执行位置与底层引擎 |
| :--- | :--- | :--- |
| `source.dockerfile` | `inlineDockerfile` 或 `gitContext{url, revision, contextSubPath, authSecretName}`、`dockerfilePath`、`buildArgs`、`targetStage` | 受控隔离空间 `{workspace}-build` 运行 Rootless BuildKit Pod |
| `source.baseImageScript` | `baseImage`（必填）、`commands[]`（必填）、`env`、`workDir` | 内存转译为规范化 Dockerfile 后复用 `{workspace}-build` Rootless BuildKit 管线 |
| `source.externalImport` | `sourceImage`、`sourcePullSecretName`、`platform`（默认 `linux/amd64`） | 控制器内置限流协程池（或 `{workspace}-build` 轻量 `image-helper import`）流式对拷 |
| `source.devBoxCommit` | `devBoxName`、`systemDiskPVCName`、`baseImage`、`upperDirSubPath`（默认 `"upper"`）、`useVolumeSnapshot`（默认 `true`）、`allowLiveFallback`（默认 `false`）、`maxDiffSizeGiB`（默认 `25`）、`author`、`commitMessage` | 租户主命名空间 `{workspace}` 运行无特权 `image-helper commit` Pod |

- **Destination 与通用控制字段**：`destination{repository, tags[], scopes[], resourceLabels}`、`timeoutSeconds`（默认 `3600`）、`noCache`、`ttlSecondsAfterFinished`（默认 `86400`）。
- **Status**：`phase`（`Pending` | `Running` | `Succeeded` | `Failed`）、`builderPodNamespace`、`builderPodName`、`pushedInternalRefs[]`、`digest`、`sizeBytes`、`inspection`、`startTime`、`completionTime`、`message`、`conditions`。

## 4. 核心控制面与数据面机制详解

### 4.1 统一主命名空间入口与跨空间 `{workspace}-build` 安全隔离

1. **为什么 Rootless BuildKit 必须隔离在 `{workspace}-build` 命名空间**：
   - Rootless BuildKit 容器内执行 `newuidmap`（带 `setuid` 位，要求 `allowPrivilegeEscalation: true`）、挂载 `Localhost` Seccomp Profile `operator/imagebuild.json` 并开启 `Unconfined` AppArmor，无法通过租户主空间的 `Baseline` PodSecurity 校验；
   - 用户 `Dockerfile` 的 `RUN` 脚本可执行任意网络扫描，隔离在 `{workspace}-build` 后通过默认拒绝东西向流量的 `NetworkPolicy` 物理阻断其探测同租户无鉴权训练/推理端口，且租户业务 Pod 永远接触不到 Harbor Push 写凭据。
2. **消除 API 双空间分裂**：
   - 用户与 `kp-apiserver` 始终在主空间 `{workspace}` 创建和查询 `ImageBuild`；
   - 对于 `dockerfile` 与 `baseImageScript` 模式，`ImageBuildReconciler` 自动确保 `{workspace}-build` 命名空间就绪（固化 `ResourceQuota` 并发上限、GPU 节点硬性反亲和 `nvidia.com/gpu.present DoesNotExist`、`buildkitd.toml` 内网 `RegistryMirrors` 缓存源、以及租户对 `{workspace}-build` 的只读 `pods/log` `RoleBinding`）；
   - 构建 Pod 打上确定性标签 `image.scclabs.dev/workspace: {workspace}` 与 `image.scclabs.dev/build-name: {name}`，控制器通过 `EnqueueRequestsFromMapFunc` 跨空间映射调谐，并依靠 `image.scclabs.dev/finalizer` 在 `ImageBuild` 删除时确定性清理 `{workspace}-build` 中的 Pod、临时 Dockerfile `ConfigMap` 与单次凭据 Secret。

### 4.2 免容器运行时 Socket 的开发机快照导出状态机（`pkg/committer`）

```mermaid
sequenceDiagram
    participant U as 用户 / kpctl
    participant C as ImageBuildReconciler
    participant CSI as 块存储 CSI (VolumeSnapshot)
    participant H as image-helper commit Pod
    participant R as Harbor 镜像仓库

    U->>C: 提交 ImageBuild (source.devBoxCommit)
    C->>C: 检查目标 DevBox 当前 Phase 与存储能力
    alt DevBox 处于 Paused (推荐零冲突静默路径)
        C->>H: 在 {workspace} 拉起只读挂载原系统盘 PVC 的辅助 Pod (纯 CPU 节点)
    else DevBox 处于 Running 且支持 CSI VolumeSnapshot (在线强一致路径)
        C->>CSI: 创建临时 VolumeSnapshot 与只读克隆 PVC
        CSI-->>C: 快照就绪 (ReadyToUse=true)
        C->>H: 在纯 CPU 节点拉起挂载克隆快照卷的辅助 Pod
    else DevBox 处于 Running 且无快照能力
        alt allowLiveFallback == false
            C-->>U: 置 Failed(LiveCommitRequiresSnapshotOrPause) 拒绝脏页风险
        else allowLiveFallback == true
            C->>H: 注入同节点 PodAffinity 只读挂载原 PVC
        end
    end
    H->>H: 扫描 upper/ 大小 <= maxDiffSizeGiB (超限报 Top-5 大文件)
    H->>H: 转换 OverlayFS whiteout (0:0 char / opaque xattr) 为 OCI .wh. 标记
    H->>R: 流式打包增量 tar 层并追加至 baseImage Manifest (零基础层重传)
    H->>H: 将 {"image","digest","sizeBytes"} 写入 termination-log 后退出
    C->>C: 读取 Terminated.Message，执行 OCI 静态预检，清理临时快照，置 Succeeded
```

- **白名单与 Whiteout 精确转换**：支持两种开发机持久化形态——当采用默认“用户空间目录树映射（`upper/root`、`upper/home`、`upper/opt-conda`、`upper/usr-local`）”时，`image-helper` 按真实目标绝对路径还原归档头；当采用“整根 OverlayFS Snapshotter”时，自动识别 Linux OverlayFS `0:0` 字符设备与 `trusted.overlay.opaque` 扩展属性并转写为 OCI 标准 `.wh.<filename>` 与 `.wh..wh..opq` 删除标记。
- **结构化产物原子回传（修复 8KiB 日志头截断缺陷）**：`image-helper` 与 BuildKit 包装脚本统一将最终构建产物 JSON 写入容器 `terminationMessagePath`（默认 `/dev/termination-log`），控制器直接读取 `ContainerStateTerminated.Message`，彻底避免超长编译日志截断末尾输出导致 `NoResult` 误判。

### 4.3 免 Agent 预热双驱动编排（`pkg/warmer`）

`ClusterImageReconciler` 汇总所有 `spec.warmup: true` 的核心公共底座镜像，按 `warmupNodeSelector` 哈希分组渲染预热负载：
1. **默认驱动（`--warmup-driver=daemonset`）**：在 `kubeport-system` 生成原生 `DaemonSet`——每个待预热镜像对应一个执行 `["/bin/true"]` 即退出的极简 `initContainer`（`imagePullPolicy: IfNotPresent`，请求 `10m CPU / 32Mi Memory`），主容器运行 `1MB` `pause` 并绑定最低优可抢占 `PriorityClass`（业务算力满载时随时让位，已落盘的节点 CRI 缓存永久保留），配置 `rollingUpdate.maxUnavailable: 10%` 保护 Harbor 出口带宽，新节点入池自动触发拉取。
2. **可选驱动（`--warmup-driver=kruise`）**：当集群已安装 OpenKruise 时，直接渲染 `apps.kruise.io/v1alpha1` `ImagePullJob`（限定 `parallelism` 并发度），拉取完毕零常驻容器残留。

### 4.4 跨模块零 Go 耦合协同契约

1. **与 `modules/devbox` 协同**：开发机开启容器构建能力时自动将 `kubeport-docker-config` 注入容器环境免登录直推；SSH 登录欢迎横幅自动展示 `ImageRegistry.status.internalEndpoint` 内网免流量推拉地址；`DevBox.status` 暴露 `systemDiskPVCName` 与当前 `baseImage` 供一键快照导出直接引用。
2. **与 `modules/train` / `modules/infer` 准入预检协同**：提交任务前校验目标镜像 `Scopes` 包含对应负载类型且 `Inspection.Compatible == true`，自动将公网仓库域名重写为同可用区 `InternalRepoURI` 并默认挂载 `kubeport-registry-pull`。

## 5. 异常故障模式与分层验证矩阵

| 异常场景 | 控制器 / 辅助进程检测与自愈行为 | 状态与诊断暴露 |
| :--- | :--- | :--- |
| 系统盘误存大模型权重导致增量层 `> 25 GiB` | `image-helper` 打包前预扫描目录字节数，超限在 3 秒内中止并列出 Top-5 大文件路径 | `Phase=Failed`, `Reason=DiffSizeExceeded` |
| 用户误推 Mac `arm64` 镜像至 `amd64` GPU 集群 | Harbor Webhook 或构建收尾触发 `inspector.EvaluateConfig` 秒级捕获架构不匹配 | `Inspection.Compatible=false`，计算负载准入直接拦截 |
| 删除仓库最后一个 Tag 后残留 Untagged Blob 占满配额 | `RemoveTagOrArtifact` 识别唯一引用自动调用 `DeleteArtifact` 物理释放空间 | `ImageRegistry.status.usedBytes` 实时回落 |
| Harbor 短暂不可达或 Robot Token 被手工误删 | `ImageRegistryReconciler` 周期调用 `HasRobot` 巡检，缺失时重新生成密钥并原子更新双 Secret | `Condition Ready=False (Reason=HarborSyncFailed)` 指数退避重试 |

- **验证闭环**：(1) **L0 纯函数单测**（`go test ./modules/image/...` 覆盖 `CleanPath` 穿越拦截、`BaseImageScript` 渲染、OverlayFS whiteout 转换、`EvaluateConfig` 判定矩阵）；(2) **L1 EnvTest 集成测试**（结合 `pkg/harbor/harbortest` 内存桩验证 CEL 四选一互斥、末位标签原子删制品、跨空间 `ImageBuild` Finalizer 清理与 Harbor Webhook 自动纳管）；(3) **L2 Kind E2E**（实跑 `{workspace}-build` Rootless BuildKit 构建、`DevBox` 系统盘快照导出拉起新实例及 `ClusterImage` `DaemonSet` 滚动预热）。

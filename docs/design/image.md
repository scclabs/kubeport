# 镜像船坞与构建模块设计文档（`modules/image` & `cmd/image-helper`）

- **API Group / Version**：`image.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自原 `imagedock` 设计方案，合并原 [wutz/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) 构建渲染纯函数与原 [wutz/workspace/pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) 镜像仓库客户端
- **底层生态协同**：[Harbor](https://goharbor.io/)、Rootless BuildKit、OCI Image Spec / `crane`、[Spegel](https://spegel.dev/docs/overview/) / [Dragonfly](https://d7y.io/docs/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），补齐合仓前规划清单中**“镜像管理与构建（基于 Harbor）：待设计统一接口”**的声明式 API、免节点特权快照组装与 OCI 内容寻址生命周期治理。

## 1. 第一性原理推导：AI 容器镜像生产与分发的三个核心矛盾

AI 训练与推理镜像体积普遍高达 `15 GiB ~ 50 GiB`（包含 CUDA 工具链、cuDNN、NCCL 与深度学习框架），在多租户 Kubernetes 集群中面临三个基础系统矛盾：

1. **宿主机运行时安全隔离 vs. 开发机现场环境保存**：传统 `docker commit` / `nerdctl commit` 必须在每台 GPU 宿主机部署挂载容器运行时特权套接字的常驻 Agent，任何容器逃逸或接口滥用都可直接接管整节点容器。但从 OCI 镜像分层本质看，**新镜像 = 基础镜像只读 Manifest + 文件系统增量变更 Tar 层**——既然 `DevBox` 的增量变更已经收敛在独立 PVC 的 `upper/` 目录中，完全可以在普通一次性 Pod 中直接读取该目录构造 OCI Layer 并通过 Registry HTTP API 远程追加（零基础层重复上传、零宿主机运行时特权）。
2. **不可信构建脚本隔离 vs. 本地卷亲和读取**：执行用户任意 `Dockerfile` `RUN` 指令的构建过程属于高风险负载，必须关进零业务权限的隔离命名空间 `{workspace}-build` 并以 Rootless 模式运行；而读取租户 `ReadWriteOnce` 系统盘 PVC 的快照任务则必须遵循块存储物理挂载拓扑，精准调度至源卷当前绑定的同一物理节点。
3. **万兆/百兆 Registry 中心带宽瓶颈 vs. 百机并发冷启动**：当 64 台节点同时拉取 30 GiB 镜像时，高达 1.9 TiB 的瞬时突发读流量会瞬间打满中心 Harbor 出口带宽。必须区分“高频已知公共底座镜像（节点提前预热落盘）”与“租户刚产出的动态镜像（节点间块级 P2P 分发）”采取正交加速机制。

```mermaid
graph TD
    subgraph "镜像目录与租户仓库治理"
        CI["ClusterImage (公共基础镜像目录)<br/>CUDA / PyTorch / vLLM / SGLang"] -->|warmup.enabled=true| WarmDS["Pre-pull DaemonSet: kp-warm-{name}<br/>(Kubelet 原生节点缓存预热)"]
        IReg["ImageRegistry (Harbor / OCI Registry 连接)"] --> IRepo["ImageRepository (租户专属 Harbor Project)<br/>声明式物理配额 quotaGiB + 保留策略 retentionDays"]
        IRepo -->|签发最小权限 Robot 凭据| Sec1["Secret: kubeport-registry-pull"]
        IRepo -->|签发容器仓库配置| Sec2["Secret: kubeport-docker-config"]
    end

    subgraph "四合一统一生产接口 (ImageBuild)"
        IB["ImageBuild CR"] -->|mode = BuildKit| BK["{workspace}-build 隔离命名空间<br/>Rootless BuildKit 无特权构建"]
        IB -->|mode = Snapshot| Snap["{workspace} 命名空间 (源 PVC 同节点亲和)<br/>image-helper snapshot 追加 upper/ OCI 增量层"]
        IB -->|mode = Import| Imp["{workspace}-build 命名空间<br/>image-helper import 外部/跨区镜像同步"]
        IB -->|mode = Commit| Cmt["{workspace} 命名空间<br/>image-helper commit 持久化根卷导出"]
    end

    BK & Snap & Imp & Cmt -->|输出单行结构化 JSON 产物摘要| Harbor["Harbor / OCI Registry"]
```

## 2. CRD API 详细规范

源码位于 `apis/image/v1alpha1/types.go`，由四个正交资源组成：

| Kind | 作用域 | 短名称 | 核心物理契约字段 |
| :--- | :--- | :--- | :--- |
| `ClusterImage` | Cluster | `ci` / `cimg` | 集群 curated 基础镜像目录：声明 `image`、`scopes[]`（可用负载范围：`devbox`/`aicoder`/`train`/`infer`/`rl`/`sandbox`）、`category`、`recommendedInstanceTypes[]` 及 `warmup`（`enabled`、`nodeSelector`、`cron`），在 `status` 中报告解析后的不可变 `digest`、`sizeBytes` 与 `warmNodes/totalNodes` 节点覆盖进度 |
| `ImageRegistry` | Cluster | `reg` | 注册集群关联的 [Harbor](https://goharbor.io/) 或标准 OCI Registry 端点（`host`、`insecure`、`adminSecretRef`、`default`、`replicas[]` 跨区复制对端） |
| `ImageRepository` | Namespaced | `repo` / `irepo` | 映射租户在目标 `ImageRegistry` 上的独立 Harbor Project（默认与 `workspace` 同名）：声明显式物理存储上限 `quotaGiB`（`0` 表示遵循 Registry 默认配置）与历史标签保留周期 `retentionDays`，自动轮换最小权限 Robot Account 并在租户命名空间物化 `kubeport-registry-pull` 与 `kubeport-docker-config` 两个 Secret |
| `ImageBuild` | Namespaced | `ib` / `ibd` | 四模统一镜像生产请求：`mode`（`BuildKit` \| `Snapshot` \| `Import` \| `Commit`）、`targetImage`、`baseImage`、`buildContext`（`Git` \| `PVC` \| `Inline`）、`sourceRef`、`platform`、`replicateTo[]`、`timeoutSeconds`（默认 `3600` 秒）；`status` 输出精确 `image`、`digest`、`sizeBytes` 与失败诊断日志尾部 `logTail` |

> **跨命名空间引用边界**：遵循 Kubernetes `OwnerReference` 同命名空间铁律，`BuildKit` 与 `Import` 模式的 `ImageBuild` 提交于 `{workspace}-build` 命名空间，而挂载租户运行卷的 `Snapshot` 与 `Commit` 模式提交于租户主命名空间 `{workspace}`（放错命名空间时调谐器立即返回 `WrongNamespace` 确定性诊断信息）。

## 3. 核心工程实现机制

### 3.1 免特权套接字增量层组装（`cmd/image-helper` + `pkg/imagehelper`）

在 `mode: Snapshot` 下导出开发机环境时，数据面完全基于 OCI 内容寻址图运算，不触碰任何宿主机守护进程：
1. **源卷拓扑锁定（`resolveSource`）**：控制器定位系统盘 PVC `{devbox}-system`，读取其 `volume.kubernetes.io/selected-node` 注解将辅助 Pod 精确固定至同一物理节点，并仅申请轻量 I/O 资源（`500m` CPU / `1Gi` 内存），确保即便节点 GPU 已满载仍可秒级调度运行；
2. **Overlay Whiteout 标准转换（`LayerFromDir`）**：`image-helper snapshot` 扫描只读挂载的 `upper/` 子目录，将新增/修改文件以及 OverlayFS 内核字符设备删除标记转换为符合 OCI 规范的 `.wh.` 归档流，流式压缩为单个新增 Layer Blob；
3. **零拷贝远程追加（`inheritBase`）**：直接从 Registry 读取 `baseImage` 的 Manifest 与 Config `DiffIDs`，在远端通过 Blob Mount / Layer Append 追加该增量层生成新 Manifest，数十 GB 基础层零网络重传，最终在标准输出末行打印 `{"image","digest","sizeBytes"}` 供控制器原子回填 `ImageBuildStatus`。

### 3.2 声明式物理配额与引用感知垃圾回收（剥离商业规则耦合）

`ImageRepository` 只执行纯粹的声明式容量控制与 OCI 图引用清理，不内置任何与商业套餐挂钩的“默认免费额度”或“账期宽限天数”：
1. **显式物理字节上限映射**：控制器将 `ImageRepository.spec.quotaGiB` 幂等同步为 Harbor Project Storage Quota，并周期回采真实物理占用写入 `status.usedGiB`（同时供 `modules/metering` 客观采集 `registry-gib` 容量指标）；具体授予某租户多少配额完全由上层平台或集群管理员在创建 `ImageRepository` 时决定。
2. **标签保留策略下发**：当设置 `spec.retentionDays > 0` 时，自动映射为 Harbor Tag Retention 清理规则，定期淘汰过期临时构建标签。
3. **末位标签原子级联删除（防 Untagged Manifest 泄漏）**：在 OCI Registry 中，若同名标签（如 `:latest` 或 `:dev`）被反复覆盖推送，或仅调用 Delete Tag 接口删除唯一标签，底层无标签（Untagged）Manifest 仍会持有层引用导致配额无法释放。`pkg/harbor` 在删除标签前检查该 Artifact 关联的标签计数，若为最后一个标签则原子升级为 `DeleteArtifact` 删除底层 Manifest，确保 Harbor 在线 GC 能彻底回收悬空物理块。

### 3.3 免拉层 OCI 静态校验与两级分发加速

1. **毫秒级元数据预检**：提交任务前仅通过 Registry HTTP `HEAD/GET` 拉取数 KB 的 OCI Image Config JSON，静态核验目标镜像 CPU 架构（如拦截误将 `arm64` 开发镜像提交至 `amd64` 计算池）、CUDA 版本环境变量及 `Entrypoint` 兼容性。
2. **预热与 P2P 正交协同**：
   - **高频公共镜像**：对开启 `warmup.enabled: true` 的 `ClusterImage`，控制器生成极简 `kp-warm-{name}` `DaemonSet` 触发节点 Kubelet 提前拉取落盘，并实时统计 `warmNodes / totalNodes`；
   - **租户动态构建镜像**：多机训练并发拉取刚构建完成的私有镜像时，与宿主机 containerd Mirror 层的无状态 P2P 分发组件（[Spegel](https://spegel.dev/docs/overview/) 或 [Dragonfly](https://d7y.io/docs/)）无缝叠加，由机架内高速网络分担中心 Harbor 带宽压力。

# 镜像船坞与构建模块设计文档（`modules/image` & `cmd/image-helper`）

- **API Group / Version**：`image.scclabs.dev/v1alpha1`
- **前身子项目来源**：完整导入自原《`imagedock` 镜像船坞与构建子项目详细设计文档》，合并原 [wutz/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) 构建渲染引擎与原 [wutz/workspace/pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) 租户仓库客户端
- **产品参考模型**：[算力牛镜像中心](https://docs.neogpu.com/fundamentals/image-hub/)、[训练任务准备并验证容器镜像](https://docs.neogpu.com/ai-studio/job/prepare-image.html)
- **底层生态协同**：[Harbor v2](https://goharbor.io/)、[Rootless BuildKit](https://github.com/moby/buildkit/blob/master/docs/rootless.md)、[go-containerregistry/crane](https://pkg.go.dev/github.com/google/go-containerregistry/pkg/crane)、[OpenKruise ImagePullJob](https://openkruise.io/docs/user-manuals/imagepulljob)、[Spegel](https://spegel.dev/docs/overview/) / [Dragonfly](https://d7y.io/docs/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），补齐合仓前规划清单中**“镜像管理与构建（基于 Harbor）：待设计统一接口”**的完整声明式接口与纯控制面无常驻节点 Agent 架构。

## 1. 架构合并决策与纯控制面安全准则

在早期分仓演进中，Dockerfile 构建位于 `wutz/imagebuild`，而 Harbor 项目配额与 Robot 账号管理位于 `wutz/workspace/pkg/harbor`。合并为 `modules/image` 后，模块确立三大核心设计准则：

1. **零宿主机常驻 Agent、零 `containerd.sock` 暴露**：不在 GPU 计算节点部署挂载 `/run/containerd/containerd.sock` 的特权 DaemonSet。开发机环境保存（`Snapshot`）直接通过一次性辅助 Pod（`cmd/image-helper`）读取开发机系统盘 PVC 的 `upper/` 增量目录并叠加推送至镜像仓库；节点镜像预热直接编排原生 Pre-pull `DaemonSet` 交由 Kubelet 原生拉取。
2. **构建命名空间安全隔离**：执行用户自定义 `Dockerfile` 的 [Rootless BuildKit](https://github.com/moby/buildkit/blob/master/docs/rootless.md) 构建 Pod（`moby/buildkit:v0.35.1-rootless`）强制运行在每租户独立的 `{workspace}-build` 命名空间，使用零 API 权限的专用 `kp-image-builder` ServiceAccount，与租户运行时命名空间的数据卷物理隔离；而需要直接挂载租户 PVC 的 `Snapshot` / `Commit` 模式则精确调度至源卷所在节点（读取 PVC `volume.kubernetes.io/selected-node` 注解固定 `spec.nodeName`），彻底消除 `ReadWriteOnce` 跨节点挂载超时问题。
3. **四合一统一声明式构建接口（`ImageBuild`）**：将 Dockerfile 在线构建、开发机系统盘快照保存、外部/跨可用区镜像导入以及运行态容器文件系统提交统一收敛为单个 `ImageBuild` CRD，构建 Pod 通过标准输出末行单行 JSON（`{"image","digest","sizeBytes"}`）向控制器回传确定性产物结果。

```mermaid
graph TD
    subgraph "租户镜像空间与公共目录"
        CI["ClusterImage (公共底座目录)<br/>CUDA / PyTorch / vLLM / SGLang"] -->|warmup.enabled=true| WarmDS["Pre-pull DaemonSet: kp-warm-{name}<br/>(免 Agent 节点缓存预热)"]
        IReg["ImageRegistry (Harbor 实例连接)"] --> IRepo["ImageRepository (每租户 Harbor 项目)"]
        IRepo -->|签发最小权限 Robot 凭据| Sec1["Secret: kubeport-registry-pull<br/>(全负载免密拉取)"]
        IRepo -->|签发开发机推送配置| Sec2["Secret: kubeport-docker-config<br/>(开发机免 login 推送)"]
    end

    subgraph "四合一统一生产管线 (ImageBuild)"
        IB["ImageBuild CR"] -->|mode = BuildKit| BK["{workspace}-build 命名空间<br/>Rootless BuildKit Pod (4C8G)"]
        IB -->|mode = Snapshot| Snap["{workspace} 命名空间 (同节点亲和)<br/>image-helper snapshot 读取系统盘 upper/"]
        IB -->|mode = Import| Imp["{workspace}-build 命名空间<br/>image-helper import 跨区/公网镜像同步"]
        IB -->|mode = Commit| Cmt["{workspace} 命名空间<br/>image-helper commit 导出卷根文件系统"]
    end

    BK & Snap & Imp & Cmt -->|推送 OCI 层并输出 JSON 摘要| Harbor["Harbor / OCI Registry"]
```

## 2. CRD API 详细规范

源码位于 `apis/image/v1alpha1/types.go`，由四个资源构成完整闭环：

| Kind | 作用域 | 短名称 | 核心职责与字段契约 |
| :--- | :--- | :--- | :--- |
| `ClusterImage` | Cluster | `ci` / `cimg` | 平台官方维护的基础镜像目录：声明 `image`、`scopes[]`（限定可用范围：`devbox`/`aicoder`/`train`/`infer`/`rl`/`sandbox`）、`category`、`recommendedInstanceTypes[]` 及 `warmup`（`enabled`、`nodeSelector`、`cron`），在 `status` 中回填 `digest`、`sizeBytes` 与 `warmNodes/totalNodes` 预热覆盖率 |
| `ImageRegistry` | Cluster | `reg` | 注册集群关联的 [Harbor](https://goharbor.io/) 或标准 OCI Registry 实例（`host`、`insecure`、`adminSecretRef`、`default`、`replicas[]` 对等复制目标） |
| `ImageRepository` | Namespaced | `repo` / `irepo` | 映射租户在指定 `ImageRegistry` 上的专属 Harbor Project（默认与 `workspace` 同名）：管理 `quotaGiB` 存储配额、`retentionDays` 标签保留天数，自动维护 [Harbor Robot Account](https://goharbor.io/docs/2.15.0/working-with-projects/project-configuration/create-robot-accounts/) 并在租户命名空间生成 `kubeport-registry-pull` 与 `kubeport-docker-config` 双 Secret |
| `ImageBuild` | Namespaced | `ib` / `ibd` | 统一四模镜像生产请求：`mode`（`BuildKit` \| `Snapshot` \| `Import` \| `Commit`）、`targetImage`、`baseImage`、`buildContext`（支持 `Git`、`PVC`、`Inline` 内联文件）、`sourceRef`（目标开发机名）、`platform`、`replicateTo[]`、`timeoutSeconds`（默认 `3600` 秒）；`status` 输出 `phase`、`image`、`digest`、`sizeBytes` 与失败时的 `logTail`（最后 200 行 / 8KiB 构建日志） |

> **命名空间所有权约束**：由于 Kubernetes `OwnerReference` 不允许跨命名空间引用，`BuildKit` 与 `Import` 模式的 `ImageBuild` 提交于 `{workspace}-build` 命名空间，而需要就近读取租户 PVC 的 `Snapshot` 与 `Commit` 模式提交于租户主命名空间 `{workspace}`（`ImageBuildReconciler` 对命名空间错位直接快速返回 `WrongNamespace` 明确修正指引）。

## 3. 核心工程机制（导入自 `imagedock` 设计规范）

### 3.1 免 `containerd.sock` 开发机快照增量层组装（`cmd/image-helper` + `pkg/imagehelper`）

当用户执行“将开发机保存为镜像”（`mode: Snapshot`）时：
1. `ImageBuildReconciler.resolveSource` 通过 `wellknown.DevBoxSystemDiskClaim(sourceRef)` 定位开发机系统盘 PVC `{devbox}-system`，检查其是否存在并读取 `volume.kubernetes.io/selected-node` 锁定目标物理机；
2. 拉起轻量 I/O 型辅助 Pod（仅请求 `500m` CPU / `1Gi` 内存，避免在已运行开发机的节点上因 CPU 预留不足而 Pending），将 `{devbox}-system` 的 `upper/` 子目录挂载至 `/source`；
3. `image-helper snapshot` 遍历 `/source`，将 OverlayFS 的文件新增/修改及内核字符设备 whiteout 删除标记转换为标准 OCI `.wh.` 归档层（`LayerFromDir`），拉取底层 `baseImage` 的 Manifest 与 Config DiffIDs（`inheritBase`），将新增单层 Gzip Blob 直接追加在基础镜像只读层列表之上（基础镜像数十 GB 底层 Blob 在仓库侧零重复上传），输出新镜像精确 `sha256` Digest。
4. 支持通过 Helm `image.plaintextRegistries` 显式放行集群内无证书测试 Registry（如本地 E2E 中的 `kp-registry.kubeport-system.svc:5000`），生产环境默认强制 HTTPS。

### 3.2 租户配额非降级状态机与悬空制品回收治理

对标[算力牛镜像中心存储空间与回收策略](https://docs.neogpu.com/fundamentals/image-hub/)，在租户配额治理上遵循三条确定性规则：
1. **自动升级、不叠加、不降级**：弹性开发机用户默认享有 `100 GiB` 配额，包年包月订阅用户享有 `200 GiB` 配额（两者共存上限仍为 `200 GiB`）；订阅到期后只要仍持有活跃弹性开发机，保持 `200 GiB` 配额不降级；超出免费额度的用量由 `modules/metering` 按 `registry-gib` 指标计费。
2. **宽限期取最晚窗口回收**：当租户既无有效订阅也无运行态弹性开发机时，回收计划时间取 `max(订阅到期次月 1 日 00:00, 最后一台弹性开发机停机 + 30 天)`，宽限期内续费或开机立即恢复。
3. **末位标签原子删除防配额泄漏**：基于 `pkg/harbor` 删除镜像标签时，若该标签是对应 Artifact 的唯一标签，则直接调用 `DeleteArtifact` 连带清除底层 Manifest 引用，防止覆盖推送 `:latest` 后大量 Untagged 悬空制品暗中占满租户配额。

### 3.3 OCI 静态兼容性预检与节点分层预热加速

1. **免拉层 OCI Config 静态预检**：仅拉取几 KB 的 OCI Image Configuration JSON，秒级校验目标镜像 `Architecture`（拦截误将 Apple Silicon `arm64` 镜像提交至 `amd64` GPU 集群）、CUDA 环境变量以及阻塞式 `Entrypoint` 覆盖风险（对齐[算力牛训练镜像兼容性规范](https://docs.neogpu.com/ai-studio/job/prepare-image.html)）。
2. **两级镜像分发加速分工**：
   - **已知高频公共底座（Top 5–10 个 `ClusterImage`）**：开启 `spec.warmup.enabled: true` 后，自动在匹配 `nodeSelector` 的节点池渲染 `kp-warm-{name}` `DaemonSet` 提前完成拉取落盘，实现开发机开机与推理扩容“零秒命中”；
   - **租户新构建私有镜像（千卡并发拉取）**：保持与集群宿主机 containerd Registry Mirror 层的无状态 P2P 组件（[Spegel](https://spegel.dev/docs/overview/) 或 [Dragonfly](https://d7y.io/docs/)）正交解耦，在机架内高速网络完成块级 P2P 分发。

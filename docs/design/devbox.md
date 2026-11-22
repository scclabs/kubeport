# 交互式开发机模块详细架构设计（`modules/devbox`）

- **API Group / Version**：`devbox.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：导入并深度扩充自 `wutz/devpilot` 原始架构规范、平台 PRD v3.0 开发机设计矩阵，以及面向 Agent 的五层数据面验证体系
- **底层生态协同**：网络全闪块存储 CSI（RWO + `VolumeSnapshot`）、Linux 用户空间目录持久化 / Containerd Overlay Snapshotter、POSIX 内存共享卷（`dshm`）、Kubelet `static` CPU Manager、[HAMi](https://project-hami.io/zh/docs)（共享开发机池显存隔离）、`modules/gateway`（`SSHRoute` / `HTTPRoute`）
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），围绕**计算槽位瞬态化与开发环境持久化正交分离**，通过单一 `DevBox` CRD 统一提供 GPU 交互式开发机与纯 CPU 轻量工作台（不再单独拆分 `AICoder` CRD，直接通过纯 CPU `ResourcePool` + CPU `InstanceType` 实现，并支持 CPU 池 ↔ GPU 池无损跨池 `resize`）。

## 1. 第一性原理推导与系统全景拓扑

交互式算法研发的本质矛盾是**“软件环境状态需连续保留数周，而昂贵 GPU 算力的有效活跃占比往往不足 20%”**。`modules/devbox` 从物理原语上拆解为四个独立子平面：

1. **算力生命周期平面**：开机拉起瞬态 Pod 占用节点槽位，关机（`suspend: true`）立即彻底删除 Pod 100% 释放 GPU/CPU/内存槽位，支持在**纯 CPU 资源池 + CPU 规格**（装环境/改代码/数据同步）与 **GPU 资源池 + 1/2/4/8 卡规格**（上卡调试）之间跨池、跨节点无损热切换。
2. **多层次持久化存储平面**：系统盘 `{devbox}-system` RWO 网络块盘持久化保存用户主目录、Conda/uv/pip 包与 IDE 插件；**对象存储直挂（基于 [GeeseFS](https://github.com/yandex-cloud/geesefs) Native Sidecar）**支持通过 `kind: objectMount` 引用租户 `ObjectMount` 或通过 `kind: objectStorage` 内联声明 S3/TOS/OSS/MinIO Bucket 直挂，业务主容器保持无特权且不暴露 AK/SK；共享并行存储 `SharedVolume` 与只读 `PublicData`/`Catalog` 实现与下游分布式训练、推理服务的零拷贝数据贯通（`DevBox` 不再支持挂载个人云盘 `CloudDisk`）。
3. **多协议接入与容器构建平面**：内置 `sshd (:2222)` 联动 `SSHGateway` 单端口用户名路由（兼容 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 三层直连与 Overlay 反向隧道），内置 Web Terminal / VS Code Remote-SSH / TensorBoard / Web 端口安全预览（`extraPorts`），并支持按需开启安全容器内构建能力（Rootless BuildKit / `nerdctl` + 免密仓库凭据自动注入）。
4. **纯 CPU 辅助池分流与零 GPU 隔离平面**：统一复用 `DevBox`（不再维护独立 `AICoder` CRD/控制器），在纯 CPU 辅助资源池（如 `cpu-aux` / `billingMode: free`）配合 CPU `InstanceType`（`gpu` 为 `0` 或省略）与轻量工具箱镜像承接代码同步、公网模型拉取、跨可用区 `rsync` 传输与 `crane` 镜像检查；同时对所有 `gpu == 0` 的 Pod 自动注入 `NVIDIA_VISIBLE_DEVICES=void` 防御性隔离，防止在共享 GPU 节点上误暴露宿主机显卡。

```mermaid
graph TD
    User["开发者 / VS Code / kpctl"] -->|SSH 单端口路由| SSHGW["SSHGateway (:22/:2222)<br/>双跳认证 + HostKey 钉死"]
    User -->|Web Terminal / Jupyter / TensorBoard| HTTPGW["七层 Gateway + kp-hub 鉴权"]

    subgraph "租户主命名空间 ({workspace})"
        CR["DevBox CR<br/>(GPU 规格 或 纯 CPU 规格)"] --> Ctrl["DevBoxReconciler<br/>(纯函数包 devboxpack)"]
        Ctrl --> Pod["开发机瞬态 Pod<br/>Native Sidecar: GeeseFS FUSE (Bidirectional)<br/>Main: sshd (:2222, 无特权, HostToContainer)"]
        Ctrl --> Svc["ClusterIP Service + {box}-hostkey Secret"]
        Ctrl --> SSHR["SSHRoute + 预览 HTTPRoute"]
        Ctrl --> SysPVC["系统盘 RWO PVC: {box}-system<br/>(upper/{root,home,opt-conda,usr-local})"]
        Pod --> SysPVC
        Pod --> Shm["内存共享卷 dshm (50% RAM)"]
        Pod --> DataVols["SharedVolume / ObjectMount & ObjectStorage (GeeseFS) / PublicData / PVC"]
    end

    SSHGW --> Svc --> Pod
    HTTPGW --> Svc
    SysPVC -.CSI VolumeSnapshot / upper 增量层.-> ImgCommit["ImageBuild (devBoxCommit)"]
```

## 2. 源码目录布局与纯函数分层契约

```text
apis/devbox/v1alpha1/
  types.go                        # DevBox, DevBoxVolume, DevBoxObjectStorage
modules/devbox/
  AGENTS.md
  pkg/devboxpack/
    devbox.go                     # 纯函数: PodWithObjectMounts/PodWithPool、PodSpecHash(含 pool/flavor/mounts)、SystemDiskClaim、Service、IdleDeadline 与 CPU-only NVIDIA_VISIBLE_DEVICES=void 保护
    objectmount.go                # 纯函数: GeeseFS 参数生成、Native Sidecar 渲染、MountPropagation 传播目录符号链接与卷校验（拦截 cloudDisk）
  controller/
    devbox_controller.go          # 生命周期调谐、命名空间等待、ObjectMount/Secret 解析与 Watch、RWO 安全解绑跨池/跨规格改配、Finalizer 级联清理与闲置自动关机
```

## 3. 完整 CRD Schema 字典契约（`devbox.scclabs.dev/v1alpha1`）

### 3.1 `DevBoxSpec`（统一启停契约与全功能参数）

> **契约统一修正**：早期代码中 `cli`/`hub` 的 `:stop`/`:start` 动作写入 `spec.suspend`，而 `DevBoxSpec` 仅定义了 `startSuspended`。现正式以 **`spec.suspend`** 作为运行期与创建期统一的挂起开关（与 `WorkspaceSpec.Suspend`、`TrainJobSpec.Suspend` 100% 对齐），保留 `startSuspended` 作为创建期向后兼容别名（准入或默认化阶段自动归一至 `spec.suspend`）。

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.workspace` | `string` | 必填，不可变 | 所属租户标识，准入强制校验等于 `metadata.namespace` |
| `spec.resourcePool` | `string` | 必填 | 目标专属池、共享开发机池（`SharedDevBox`）、纯 CPU 辅助池（`cpu-aux`/`free`）或弹性/Spot 池；支持随 `resize` 跨池切换 |
| `spec.instanceType` | `string` | 必填 | 算力规格名；支持与 `resourcePool` 协同在线热改配（含 CPU 规格 ↔ GPU 规格无损迁移） |
| `spec.image` | `string` | 必填 | 容器镜像（需通过 `Scopes` 含 `devbox` 校验）；支持在线更换基础镜像 |
| `spec.suspend` | `bool` | `false` | **`true` 立即优雅终止计算 Pod 释放全部算力槽位，仅保留系统盘 PVC；`false` 唤醒拉起** |
| `spec.systemDiskGiB` | `int32` | `100`（`Min=20, Max=4096`） | 持久化系统盘容量，仅支持单向在线调大（调小在准入层显式拦截） |
| `spec.shmSize` | `*Quantity` | 实例请求内存的 `50%` | 容器共享内存大小（挂载 `medium: Memory` 卷，消除多进程 DataLoader / NCCL `Bus error`） |
| `spec.volumes[]` | `[]DevBoxVolume` | `kind` 枚举为 `sharedVolume \| objectMount \| objectStorage \| publicData \| pvc`（不支持 `cloudDisk`） | 统一挂载并行存储 `sharedVolume`、只读 `publicData`、普通 `pvc`，以及基于 [GeeseFS](https://github.com/yandex-cloud/geesefs) Native Sidecar 的直接对象存储挂载（`objectMount` 引用租户 `ObjectMount` CR，`objectStorage` 内联声明 S3/TOS/OSS/MinIO 连接参数与可选本地磁盘缓存） |
| `spec.sshEnabled` | `bool` | `true` | 是否启动内置 `sshd (:2222)` 并自动创建外部 `SSHRoute` 与 `<name>-hostkey` |
| `spec.extraPorts[]` | `[]ExtraPort` | 可选（最多 8 个） | 声明需生成受鉴权 Web 预览链接的容器端口（如 `8888` Jupyter、`6006` TensorBoard、`7860` Gradio、`8080` Web IDE） |
| `spec.cpuSet` | `bool` | `true` | 是否注入容器实际分配物理核与 NUMA 拓扑环境变量（`KP_CPUSET*`） |
| `spec.enableContainerBuild` | `bool` | `false` | 是否启用开发机内安全容器构建能力（注入 Rootless BuildKit / `nerdctl` 配置与 `kubeport-docker-config` 免密推送凭据） |
| `spec.idleShutdownMinutes` | `int32` | `30`（受池策略上限约束） | 无活跃连接且无有效加速卡负载时的自动关机阈值（`0` 仅在池策略允许时关闭） |
| `spec.skipIdleShutdownUntil` | `*metav1.Time` | 可选（一键取消当次关机写入） | 处于闲置倒计时提醒窗口时，用户点击“取消当次自动关机”写入豁免截止时刻 |
| `spec.env[]` / `command[]` | 数组 | 可选 | 自定义附加环境变量与用户初始化后置钩子 |

### 3.2 `DevBoxStatus`（细粒度子进度追踪与观测输出）

对齐原 `devpilot` 与 PRD v3.0 生命周期规范，在顶层 `phase` 之外提供精确到部署子步骤的可观测字段：

| 字段路径 | 类型 | 取值范围 / 说明 |
| :--- | :--- | :--- |
| `status.phase` | `string` | `Pending`（创建/排队中）\| `Deploying`（部署子阶段推进中）\| `Running`（运行中）\| `Stopping`（关机/改配解绑中）\| `Paused`（已关机零算力占用）\| `Failed`（镜像/启动致命错误） |
| `status.deployStage` | `string` | 部署期细粒度子进度枚举：`WaitingWorkspace` → `Queuing` → `SchedulingNode` → `MountingVolumes` → `PullingImage` → `InitializingEnv` → `Ready` |
| `status.queuedSince` / `runningSince` | `*metav1.Time` | 精确计算界面展示的“已排队时长”与“本次连续运行时长” |
| `status.appliedSpecHash` | `string` | 当前运行 Pod 对应的 `PodSpecHash` 摘要（纳入 `resourcePool` / `instanceType` 与 `PodSpec`，驱动无死锁在线跨池/跨规格 `resize`） |
| `status.podName` / `nodeName` | `string` | 当前绑定计算 Pod 名与宿主机节点名（`Paused` 态清空） |
| `status.systemDiskPVCName` / `baseImage` | `string` | 供 `ImageBuild.spec.source.devBoxCommit` 一键固化镜像直接读取的状态契约 |
| `status.systemDiskCapacityGiB` / `systemDiskUsedGiB` | `int32` / `string` | 区分系统盘分配配额与 Kubelet Volume Stats 真实已用空间 |
| `status.sshHost` / `sshPort` / `sshUsername` | `string` / `int32` / `string` | 从同名 `SSHRoute.status` 实时同步的集群外网关真实接入三元组（如 `ssh.az1.kubeport.internal:22`、`{ws}.{box}`） |
| `status.accessURLs` | `map[string]string` | 包含 `webTerminal`、`vscodeRemote`（`vscode://vscode-remote/ssh-remote+...`）、`tensorboard` 及各 `extraPorts` 的完整受保护 URL |
| `status.lastActiveAt` / `idleShutdownAt` | `*metav1.Time` | 最近活跃时刻与预计触发闲时自动关机的精确倒计时截止时刻（提前 10 分钟激活前端倒计时横幅与飞书/Webhook 提醒） |

### 3.3 为什么不单独设计 `AICoder` CRD：CPU 规格 vs. `gpu: 0` 与跨池 `resize` 规范

1. **规格模型完全等价**：在 `InstanceTypeSpec` 与 `kubeutil.ResourceList` 中，`gpu` 省略与 `gpu: 0` 语义完全一致（均不申请 `nvidia.com/gpu`），因此统一归口为 **CPU `InstanceType`**（如 `cpu-2c4g`、`cpu-8c32g`），不再将 `AICoder` 拆分为独立 CRD，消除控制面双轨维护与功能漂移。
2. **调度落点由 `ResourcePool` 决定（推荐纯 CPU 池 + 跨池 `resize`）**：
   - 将非 GPU 阶段留在 GPU 池内开 `0` 卡容器会占用 GPU 宿主机 CPU/内存，易造成多卡训练作业的资源碎片；
   - 因此推荐为纯 CPU 规格配置独立纯 CPU 辅助资源池（如 `cpu-aux` / `free`），并在 `POST /api/v1/devboxes/{name}:resize`（`kpctl devbox resize --pool <pool> --instance-type <flavor>`）中支持**同步变更 `spec.resourcePool` 与 `spec.instanceType`**。只要系统盘网络块存储在同可用区跨 CPU/GPU 节点互通，即可实现 CPU 轻量工作台 ↔ GPU 开发机的一键无损迁移。
3. **零 GPU 显式隔离兜底**：当 `kubeutil.GPUs(it) == 0` 时，`devboxpack.PodWithPool` 自动注入 `NVIDIA_VISIBLE_DEVICES=void`（除非用户在 `spec.env` 中显式覆盖），确保即便在共享 GPU 节点池允许运行 0 卡实例时也绝不误暴露宿主机 GPU。
4. **轻量工具箱与快捷入口上移至预设层**：原 `AICoder` 所需的工具箱镜像（预装 `rsync`/`huggingface-cli`/`modelscope`/`crane`/`kpctl`）作为标准 `ClusterImage`（`scopes: [devbox]`）提供；Web IDE/终端端口经 `extraPorts` 暴露；控制台顶栏快捷终端与免费池单人数量限制作为 Hub/Console 预设与池级配额策略实现，无需独立 CRD。

## 4. 全状态生命周期迁移表与在线改配（`resize`）时序

| 当前状态 (`Phase`) | 触发事件 / 守卫条件 | 控制面执行动作 (`Actions`) | 下一状态 |
| :--- | :--- | :--- | :--- |
| `(新建)` | 租户 Namespace 尚未就绪 | 写入 `deployStage=WaitingWorkspace`，`RequeueAfter: 2s`（绝不误锁死 `Failed`） | `Pending` |
| `Pending` | `spec.suspend == true` | 仅确保 `{box}-system` PVC 创建完成，不创建 Pod | `Paused` |
| `Pending` | `spec.suspend == false`，Pod 处于 `PodScheduled=False` | 同步 `{box}-system` PVC、`Service`、`<box>-hostkey` 与 `SSHRoute`；记录 `queuedSince`，透传调度器不可调度原因 | `Pending` (`Queuing`) |
| `Pending` / `Deploying` | Pod 已绑定节点，Init/容器拉取中 | 解析 `PodStatus` 精确映射 `MountingVolumes` / `PullingImage` / `InitializingEnv`；若命中 `ErrImagePull`/`ImagePullBackOff` 超阈值或启动脚本退出非 0 则转 `Failed` | `Deploying` 或 `Failed` |
| `Deploying` | Pod `Ready == True` 且 `SSHRoute` `Accepted == True` | 回填 `runningSince`、`sshHost/Port/Username`、`accessURLs` 与初始 `lastActiveAt` | `Running` |
| `Running` | 用户设置 `spec.suspend = true` **或** 闲置满 `idleShutdownMinutes`（且未处于 `skipIdleShutdownUntil` 豁免期） | 优雅删除计算 Pod（保留 `{box}-system` PVC 与远端对象存储数据），等待 Pod 消失与 RWO `VolumeAttachment` 解绑 | `Stopping` → `Paused` |
| `Running` | 用户在线修改 `resourcePool`/`instanceType`（如 `cpu-aux/cpu-2c4g ↔ h800-rdma/gpu-h800-4x`）、`image`、`volumes` 或引用的 `ObjectMount` 导致 `pod-spec-hash` 变化 | **严禁忽略或并发双建 Pod**：先进入 `Stopping` 删除旧 Pod → 轮询确认旧 Pod 彻底移除且旧节点 RWO `VolumeAttachment` 已清理（彻底规避跨节点 `Multi-Attach error`）→ 创建新规格 Pod | `Stopping` → `Deploying` → `Running` |
| `Paused` | 用户设置 `spec.suspend = false` | 按最新 `Spec` 渲染拉起新 Pod，挂载原 `{box}-system` PVC 完整恢复软件环境 | `Deploying` → `Running` |
| `任意状态` | `deletionTimestamp != nil`（触发 `devbox.scclabs.dev/finalizer`） | 删除关联 Pod、`SSHRoute`、预览 `HTTPRoute`、`Service`、`<box>-hostkey` 与 `{box}-system` 系统盘 PVC（**绝不删除独立的 `SharedVolume`、`ObjectMount` 及对象存储桶内数据**），确认无残留后移除 Finalizer | `(已销毁)` |

## 5. 数据面深水区工程机制（完整还原 `devpilot` 设计细节）

### 5.1 双档无特权系统盘持久化与防锁死应急保护

1. **默认零特权目录树Overlay映射（User-Space Persistence）**：
   - 无需赋予容器高危 `CAP_SYS_ADMIN`：InitContainer `kp-init-env` 挂载 `{box}-system` PVC，首次启动时若不存在 `.kp-seeded-base` 标记（或更换了新 `spec.image` Digest），使用 `rsync -a --ignore-existing` 将基础镜像原始用户主目录与 `/opt/conda`、`/usr/local` 种子同步至 `upper/{root,home,opt-conda,usr-local}`（保留用户已有虚拟环境与配置不被新镜像覆盖！）；
   - 主容器通过 `SubPath` 将上述目录挂载回对应标准路径，并自动注入 `CONDA_ENVS_PATH`、`CONDA_PKGS_DIRS`、`PIP_CACHE_DIR`、`UV_CACHE_DIR`、`HF_HOME`（默认引导大缓存至共享盘或持久化层），使 VS Code Server 插件、SSH KnownHosts、Git 配置与 Python 包跨关机/改配 100% 留存。
2. **整根持久化可选增强（Containerd Snapshotter 模式）**：在专属池节点可启用基于块盘 PVC 的外部 Snapshotter RuntimeClass，在宿主机侧完备支持 `apt-get install` 系统包持久化。
3. **系统盘 100% 写满或 Inode 耗尽时的 SSH 应急登录保护**：
   - 真实生产中用户常因日志或缓存写满系统盘导致 `sshd` 无法创建会话锁/临时文件而被锁死在门外无法登录删文件；
   - `devboxpack.Pod` 强制将 `sshd` 运行态目录（`/run/sshd` 与 `/tmp` 应急区）挂载为独立小容量内存 `emptyDir`（`64Mi`），且初始化 ext4/xfs 系统盘时保留 `2%` root 预留块，确保**即便磁盘使用率达到 100%，用户依然能正常 SSH 登录清理磁盘**！
4. **子进程 `OOMKilled` 防连坐守护（`sshd` `oom_score_adj` 分级保护）**：
   - 容器入口由轻量守护进程作为 PID 1 收割僵尸进程并启动 `sshd -D -e -p 2222`；启动脚本保护主 `sshd` 优先存活，并在用户 Shell Profile 中通过 `choom` / 子进程优先级策略让编译或 Python 训练子进程在触发容器内存上限时优先被内核 OOM Killer 终止回收，保持 SSH 会话不断连并在平台事件栏精准提示 `ContainerSubprocessOOMKilled`。

### 5.2 SSH 公钥毫秒级热同步与欢迎横幅（MOTD）

- **免重启热生效**：租户级 `kubeport-ssh-authorized-keys` Secret 以普通目录方式（**不使用 `subPath`**，从而保留 Kubelet 周期原子符号链接更新能力）只读挂载于容器内受控路径；`sshd_config` 配置 `AuthorizedKeysCommand` 直接按 `0600` 规范输出最新公钥集合，团队新成员添加 SSH 公钥后无需重启运行中的开发机即可秒级登录。
- **结构化登录横幅（MOTD）**：容器启动时动态生成登录提示，清晰列出：(1) 当前实例规格、分配物理 CPU 核集与加速卡信息；(2) 各挂载点用途提醒（明确提示哪些路径关机保留、哪些路径与训练互通、切勿将百 GB 数据集放入系统盘）；(3) 本租户内网免流量镜像仓库推拉示例命令 `cr.kubeport.internal/{workspace}/{repo}:{tag}`。

### 5.3 `CPUSet` 物理核与 NUMA 拓扑环境变量自动透传

在 Kubernetes 容器内直接执行 `nproc` 或 `lscpu` 会读到宿主机全部物理核（如 128 核），导致用户盲目设置 `OMP_NUM_THREADS=128` 引发严重上下文切换退化。当 `spec.cpuSet: true` 时，容器入口脚本自动解析当前容器 cgroup v2 `cpuset.cpus.effective` 及对应 PCIe/NUMA 亲和节点，向全局环境文件写入：
- `KP_CPUSET`（兼容别名 `MLP_CPUSET`，如 `"0-15,64-79"`）与 `KP_CPU_COUNT`（精确整数核数，同步设置默认 `OMP_NUM_THREADS`）；
- `KP_CPUSET_NUMA_0`、`KP_CPUSET_NUMA_1` 及每张可见加速卡对应的近端 NUMA CPU 列表 `KP_CPUSET_GPUS`，辅助高性能数据预处理精准 `taskset` 绑核。

### 5.4 多维活跃度联合探测与闲时自动关机倒计时豁免

1. **三信号取或判定活跃态（防误杀后台任务）**：只有当以下三个指标在连续采样周期内**同时空闲**时，实例才计入闲置累积时长：
   - 四层 `SSHGateway` 与七层 Web Terminal / IDE 代理当前活跃连接数 `== 0`；
   - 容器内非守护进程 CPU 平均利用率 `< 5%`（防止误杀断开终端后仍在后台执行的源码编译或数据解压）；
   - 分配加速卡的 GPU SM 计算活跃度（DCGM `GR_ENGINE_ACTIVE` / `GPU_UTIL`）`< 5%`。
2. **倒计时预警与一键单次豁免**：距 `idleShutdownAt` 剩余 `10m` 时，更新 Condition `IdleShutdownImminent=True` 触发控制台倒计时横幅与 Webhook/IM 机器人告警；用户执行 `kpctl devbox snooze <name>` 或点击界面“取消当次自动关机”，即将 `spec.skipIdleShutdownUntil` 顺延至下一个完整周期。

## 6. 面向 Agent 与 CI 的五层全场景验证金字塔

完整承接开发机专项分层验证体系，确保从控制面状态机到真实外部 SSH 数据面零盲区覆盖：

| 验证层级 | 工具栈 | 目标耗时 | 核心断言与覆盖边界 |
| :--- | :--- | :--- | :--- |
| **L0 静态与契约层** | `make lint` + OpenAPI/CRD Schema 校验 | `< 5s` | `depguard` 零跨模块引用、`spec.suspend` Schema 对齐、`devboxpack` 纯函数 100% 单测覆盖 |
| **L1 控制面状态机层** | [Kubebuilder EnvTest](https://book.kubebuilder.io/reference/envtest.html) + 轻量伪 Kubelet 状态驱动器 | `5–15s` | 免容器遍历：命名空间未就绪等待、`0卡 ↔ 4卡` 改配 RWO 解绑重挂顺序、闲置倒计时与单次豁免、`ErrImagePull` 透传、Finalizer 级联清理 |
| **L2 声明式集群编排层** | [kind](https://kind.sigs.k8s.io/) + [Kyverno Chainsaw](https://kyverno.github.io/chainsaw/main/) | `30–90s` | 纯声明式 YAML 断言 Pod 调度、7 类卷与 `50%` 内存卷挂载、Cilium/K8s 跨租户东西向网络阻断、`catch` 钩子自动转储 Events 与日志 |
| **L3 外部客户端黑盒探针层** | 集群外独立容器 + [Bats-core](https://bats-core.readthedocs.io/) + [Playwright](https://playwright.dev/) | `1–3m` | 穿透 `SSHGateway` 真实执行 `ssh` 登录、`scp`、端口转发、写入文件后关机重开校验 SHA-256 完整性、VS Code/Web 预览鉴权握手 |
| **L4 异常与混沌注入层** | [Chaos Mesh](https://chaos-mesh.org/docs/) | 准入 / 夜间回归 | 注入系统盘 100% 写满验证 SSH 应急登录、子进程内存超限触发 OOM 验证 `sshd` 存活、宿主机 `Node Drain` 驱逐验证跨节点卷重挂恢复 |

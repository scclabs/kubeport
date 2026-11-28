# 交互式开发机模块设计（`modules/devbox`）

- **API Group / Version**：`devbox.scclabs.dev/v1alpha1`（Kind：`DevBox`）
- **核心定位**：面向 AI 研发的交互式持久化容器工作台——**零配置开箱即用、算力按需跨池热切换、系统盘增量固化为标准 OCI 镜像、单命名空间多租户物理隔离**。
- **架构原则**：与 `TrainJob`、`InferService` 共用一套扁平、平台原生的工作负载模型（`workspace`、`image`、`resourcePool`、`instanceType`、`queue`、`volumes[]`），由 `modules/devbox` 控制器通过 `pkg/kubeutil` 直接完成智能默认推导、校验与 `Pod`/`PVC`/`Service` 编排；`kp-apiserver` 不再维护独立的 `DevBox` 翻译层。

---

## 1. 简化后的平台原生架构与源码布局

### 1.1 为什么采用扁平平台原生模型

1. **零配置默认 + 显式可观测**：用户既可以用一行 `kpctl devbox create mybox`（仅传名称和工作空间）零门槛拉起开发机，也可以显式指定镜像、资源池、计算规格或挂载卷；控制器解析出的最终生效值统一写入 `status.activeImage`、`status.resourcePool`、`status.instanceType`、`status.queue`，API/CLI/Web 无需做反向关联推导。
2. **三类核心负载契约对齐**：`DevBox`、`TrainJob`、`InferService` 在创建、列表展示、Kueue 队列准入和卷挂载上使用一致的字段语义，降低研发与 Agent 的认知成本。
3. **无翻译层漂移**：删除原有的 `apiserver/devbox_translate.go`，`kpctl apply`、`kp-apiserver /v1/devboxes` 和 K8s 原生 CR 遵循完全一致的校验与默认值规则。

```mermaid
flowchart LR
    Client["kpctl / Web / REST API<br/>(name + optional image/pool/flavor/volumes)"] --> API["kp-apiserver<br/>(workspace bind + queue guard + SSA/Patch)"]
    API --> CR["DevBox CR<br/>(devbox.scclabs.dev/v1alpha1)"]
    CR --> Ctrl["DevBoxReconciler<br/>(modules/devbox/controller)"]
    Ctrl --> |"1. 智能默认值 & 队列校验"| Resolve["ClusterImage / Workspace / ResourcePool / InstanceType / pkg/kubeutil"]
    Ctrl --> |"2. 持久系统盘 (upper, work, etc-ssh, workspace)"| PVC["PVC: {name}-system (RWO)"]
    Ctrl --> |"3. 统一挂载解析 (自动识别 SharedVolume/CloudDisk/PublicData/PVC)"| Pod["Pod (kp-devbox-init + sshhost :22)"]
    Ctrl --> |"4. 同步SSH与端口坐标"| Svc["Service (ssh + access.ports) + status.endpoints / status.sshHost"]
    PVC --> |"upper/ 增量快照"| Img["ImageBuild (mode: Snapshot via :commitImage)"]
```

### 1.2 源码目录布局

```text
apis/devbox/v1alpha1/
  types.go                        # DevBox, DevBoxSpec, DevBoxVolume, DevBoxStatus
  groupversion_info.go            # SchemaBuilder 注册与 CRD 清单注解
charts/kp-cluster/crds/
  devbox.scclabs.dev_devboxes.yaml
pkg/schema/
  schema.go                       # "devbox" CLI/MCP/OpenAPI 字段自省契约
pkg/kubeutil/
  placement.go / resources.go / sharedvolume.go / workload.go   # 跨模块无状态校验与调度助手
modules/devbox/
  AGENTS.md                       # 模块防火墙与契约说明
  controller/
    register.go                   # 注册 Controller 与 Secret/Workspace/ResourcePool/InstanceType Watches
    devbox_controller.go          # DevBoxReconciler 主调谐循环
  pkg/
    devboxpack/
      devbox.go                   # 纯函数：SelectDefaultImage/Pool/InstanceType、ResolveVolumeMount、Pod/Service/PVC 构建
    initroot/
      initroot.go                 # kp-devbox-init：OverlayFS rootfs 构建与降级 bind-mount、/workspace 持久化挂载
    sshhost/
      server.go                   # 内置 Go SSH/SFTP 服务端（:22）、公钥热重载、/run/kubeport/ssh-activity 活跃上报
apiserver/
  kindapi.go                      # 统一 /v1/devboxes CRUD + :stop/:start/:resize 动作
  devbox_commit.go                # POST .../devboxes/{name}:commitImage -> 创建 ImageBuild Snapshot 任务
```

---

## 2. CRD Spec 与 Status 字段契约（`apis/devbox/v1alpha1`）

### 2.1 `DevBoxSpec` 扁平字段定义

| 字段 | 类型 | 默认值 / 说明 |
| :--- | :--- | :--- |
| `workspace` | `string` | 所属租户工作空间；为空时回退为 `metadata.namespace` 对应工作空间。 |
| `displayName` | `string` | 展示名称（可选，最长 `128` 字符）。 |
| `image` | `string` | 基础容器镜像；留空时由控制器选择推荐/默认 `ClusterImage`。 |
| `resourcePool` | `string` | 目标 `ResourcePool`；留空时由控制器按工作空间白名单与规格自动匹配兼容资源池。 |
| `instanceType` | `string` | 计算规格 `InstanceType`；留空时自动选择当前兼容的最小 CPU 规格。 |
| `queue` | `string` | Kueue `LocalQueue`；留空时自动注入托管默认队列 `ondemand`（**明确拒绝 `spot` 队列**）。 |
| `priority` | `string` | 可选调度优先级 `PriorityClassName`（默认为平台 `kp-devbox`）。 |
| `systemDisk` | `*SystemDiskSpec` | 持久系统盘配置：`{sizeGiB?, storageClassName?, persistWorkspace?, retentionDaysAfterStop?}`。`sizeGiB` 默认继承 `InstanceType.spec.systemDiskGiB` 或 `100GiB`，通过 CRD CEL 规则限制仅可单向扩容；`storageClassName` 留空时回退为集群默认值 `KP_DEVBOX_SYSTEM_DISK_STORAGE_CLASS`，创建后不可修改（CEL 校验）；`persistWorkspace` 默认 `true`；`retentionDaysAfterStop` 默认 `0`（不自动释放），设为正数时在停机到期后自动删除开发机与系统盘。 |
| `shmRatio` | `string` | `/dev/shm` 占节点申请内存比例（默认 `0.5`，下限 `64Mi`）。 |
| `volumes` | `[]DevBoxVolume` | 挂载同命名空间 PVC：`{claimName, mountPath?, subPath?, readOnly?}`（最多 `32` 项）。 |
| `command` / `args` | `[]string` | 容器启动命令与参数覆盖（默认运行持久化休眠与内置 SSH 守护）。 |
| `env` | `map[string]string` | 自定义环境变量（最多 `128` 项）；通过 CRD CEL 与控制器禁止覆盖 `KP_*` / `KUBEPORT_*` 系统保留前缀。 |
| `access` | `*DevBoxAccess` | 交互访问配置：`ssh`（`{enabled?, publicKeys?}`，内置 `:22` 开关默认 `true`、实例级 OpenSSH 公钥支持在线热更新）与具名暴露端口 `ports[]`（`{name, port, protocol?: HTTP|GRPC}`，最多 `16` 项；CEL 强制端口名遵循 DNS-1123、禁止保留名 `ssh`、端口号与名称均唯一；Service `appProtocol` 分别映射为 `http` / `kubernetes.io/h2c`）。 |
| `lifecycle` | `*DevBoxLifecycle` | 生命周期策略：`idleShutdownMinutes`（无活跃自动休眠分钟数，省略默认 `30`，设为 `0` 关闭）与 `maxRuntimeHours`（单次连续运行小时上限，`0` 为不限）。 |
| `suspend` | `*bool` | 休眠开关；设为 `true` 时销毁计算 Pod 并保留 `<devbox>-system` PVC。 |

### 2.2 `DevBoxStatus` 可观测状态字段

| 字段 | 说明 |
| :--- | :--- |
| `phase` | 生命周期阶段：`Pending` / `Starting` / `Running` / `Stopping` / `Paused` / `Failed`。 |
| `startingStep` / `message` | `Starting` 阶段细分步骤（`AllocatingResources` / `MountingStorage` / `PullingImage` / `StartingContainers`）与当前状态/失败原因摘要。 |
| `activeImage` / `activeImageDigest` | 当前实际运行容器镜像引用与不可变 OCI Digest。 |
| `rebaseCount` | 通过 Rebase 注解触发并完成的基础镜像层重置次数。 |
| `resourcePool` / `instanceType` / `queue` | 控制器实际解析并落盘的资源池、规格与队列（便于零配置创建或跨池改配后直观查询）。 |
| `podName` / `nodeName` / `podSpecHash` | 当前受管 `Pod`、调度节点名与 `PodSpec` 哈希摘要。 |
| `rootDiskPVC` / `systemDiskUsedGiB` | 系统盘 PVC 名称及已分配容量。 |
| `sshHost` / `sshPort` | `kpctl devbox ssh` 与 Web 控制台兼容展示的 SSH 服务坐标。 |
| `endpoints` | 结构化集群内访问入口：`{ssh: "ssh://...", ports: {<name>: "http://...|grpc://..."}}`。 |
| `startedAt` / `stoppedAt` / `scheduledReleaseTime` | 当前运行时段开始 `Running` 时间、最近进入 `Paused` 时间以及停机系统盘计划自动释放时间。 |
| `lastActiveAt` | 最近一次检测到的 SSH 活跃时间（用于闲置自动关机判断）。 |
| `conditions` / `observedGeneration` | 标准 K8s Conditions（如 `PodReady`、`DiskReady`、`VolumesReady`、`SSHKeysReady`、`Paused`）与最新已调谐代数。 |

---

## 3. 核心调度、存储与生命周期机制

### 3.1 逻辑池优先（Logical-Pool-First）与队列/规格隔离

1. **逻辑池优先（默认不绑定物理资源池）**：
   - 在基于 Kueue 统一逻辑资源的架构下，日常用户创建/改配 `DevBox` 时只需关注 **镜像 + 计算规格（`instanceType`）+ 持久系统盘**；Web 控制台默认不自动选中任何物理 `ResourcePool`（保持 `spec.resourcePool` 留空），直接通过工作空间内建按需队列 `ondemand`（由 `InstanceType` 注入芯片/RDMA 选择器，由 Kueue 在同 Cohort 空闲节点上自动路由）。
   - `spec.resourcePool` 与 `spec.queue` 作为**高级可选逃生舱**保留在 API 与控制台「高级选项」中：前者用于绑定用户包节点的独占池或指定物理节点组，后者用于选择租户自定义按需子队列；Kueue 准入与控制台选择列表均强制屏蔽 `spot` 队列。
2. **工作空间感知的剩余可启动数量展示**：
   - 控制台创建页与 `:resize` 弹窗统一请求 `GET /v1/inventory?workspace={ws}`，为每个 `InstanceType` 展示与当前工作空间 `ComputeQuota` 取交集后的三态余量：`可启动 N`（含可抢占 Spot 槽位）、`需排队`（提示集群忙碌、多卡碎片化或配额暂满）及 `超出配额上限`（禁选）。
3. **默认镜像与规格推导**：
   - 未指定 `spec.image` 时，控制器从缓存的 `ClusterImage` 列表中优先选取推荐/默认 DevBox 基础镜像（`devboxpack.SelectDefaultImage`）。
   - 未指定 `spec.instanceType` 时，基于工作空间允许的资源池挑选最小可用 CPU 规格（`devboxpack.SelectDefaultInstanceType`）；未指定 `spec.resourcePool` 时，由 `devboxpack.SelectCompatiblePool`（或托管队列与芯片选择器）自动匹配兼容资源。
4. **Kueue 队列守卫（禁用 Spot）**：
   - 默认入队 `wellknown.QueueOnDemand`（`"ondemand"`）；交互式开发机不允许落入抢占式队列，无论在 `kp-apiserver` 准入还是控制器调谐阶段，均通过 `kubeutil.ValidateQueueAdmission` 显式拒绝 `wellknown.QueueSpot`（`"spot"`）。
5. **跨池无损改配（`:resize`）**：
   - 调用 `POST .../devboxes/{name}:resize` 时可指定 `{ "instanceType": "...", "resourcePool": "..." }`：
     - 默认保持 `resourcePool` 为空（推荐），`kp-apiserver` 以 MergePatch 将 `spec.resourcePool` 置为 `null`（清空原池限制），由控制器与逻辑队列按新规格自动路由目标节点（例如从 CPU 规格无缝切换至 `gpu-h800-1x`，且 `<devbox>-system` 持久盘与 `/workspace` 完整保留）；
     - 若在高级选项显式传入 `resourcePool`，则直接更新 `spec.instanceType` 与 `spec.resourcePool`。

### 3.2 原生 PVC 卷挂载模型与平台隔离守卫（`volumes[]`）

`DevBoxVolume` 直接面向 Kubernetes 原生 `PersistentVolumeClaim`：`{claimName, mountPath?, subPath?, readOnly?}`（`modules/devbox` 不依赖 `apis/storage` CRD）：
- **平台卷与用户卷统一挂载**：云盘 `kp-clouddisk-<name>`、工作空间投影共享卷 `kp-sharedvolume-<name>`、公共只读数据 `kp-publicdata-<name>` 以及用户自定义 PVC 均按 `claimName` 挂载；默认挂载点为 `/mnt/<sanitized-claimName>`（或平台 PVC 注解中的默认路径，显式 `mountPath` 优先）。
- **物理与租户隔离守卫**：
  - 禁止直接挂载当前开发机自身的系统盘 PVC（`<devbox>-system`）；
  - `kp-publicdata-*` 前缀强制 `readOnly: true`；
  - 当挂载 `kp-sharedvolume-*` 或 `kp-publicdata-*` 但对应 PVC 尚未由存储控制器投影就绪时，`DevBox` 保持 `Pending`（`VolumeNotFound`）等待投影，不会跳过策略直接拉起；
  - 若 PVC 携带存储控制器同步的平台注解 `storage.scclabs.dev/{subpath-prefix,read-only,default-mount-path}`，控制器强制叠加租户 `subPath` 前缀、只读保护与默认挂载点。

### 3.3 `<devbox>-system` 持久化系统盘与 OverlayFS（`kp-devbox-init`）

控制器为每个 `DevBox` 维护 `<devbox>-system` RWO PVC（仅允许单向扩容），并挂载于 `/mnt/.kp-rootdisk`，目录划分如下：
- `upper/`：容器根文件系统可写增量层（`apt`/`pip`/`conda` 等环境安装均落在此处）；
- `work/`：Linux OverlayFS 内核工作目录；
- `etc-ssh/`：持久化 SSH Host Keys，跨重建保持主机指纹不变；
- `workspace/`：当 `spec.systemDisk.persistWorkspace != false` 且用户未显式覆盖 `/workspace` 时，作为 `/workspace` 挂载进主容器，将个人代码仓库与操作系统包安装目录分离——升级/更换 `spec.image` 时保留代码目录，同时便于增量层保持干净。

容器启动时由镜像预置或注入的 `kp-devbox-init` 挂载 `overlay`（优先完整 `chroot`，若运行时无 `CAP_SYS_ADMIN` 权限则安全降级为关键目录 bind-mount 策略），确保单容器重启、跨节点重建、停机再起和跨池改配后运行环境一致。

### 3.4 内置 SSH 网关（`sshhost`）、公钥热更新与 RWO 迁移防护

1. **内置 Golang SSH 服务端（`:22`）**：不依赖基础镜像内置 `sshd` 即可工作；支持标准 Shell、PTY、Port Forwarding、SFTP（供 VS Code / Cursor Remote-SSH 直连）。
2. **实例级公钥热更新（Zero-Restart Sync）**：控制器直接校验、去重并渲染实例 `spec.access.ssh.publicKeys` 写入 `<devbox>-hostkey` Secret；`sshhost` 实时读取更新，修改 `DevBox.spec.access.ssh.publicKeys` 后无需重启开发机即可生效。
3. **跨节点重建 RWO `VolumeAttachment` 等待**：停机/改配或节点驱逐后重新调度 Pod 时，控制器检查集群中是否仍残留旧节点的 `VolumeAttachment`（防止 CSI 多节点同时挂载同一块盘卡死 `Multi-Attach error`），待底层块存储解绑完成后再放行创建新 Pod。
4. **空闲休眠、最长运行限制与停机释放**：`sshhost` 将活跃连接心跳写入 `/run/kubeport/ssh-activity`；控制器结合 `status.lastActiveAt` 与 `status.startedAt` 分别检查 `spec.lifecycle.idleShutdownMinutes`（默认 `30` 分钟）与 `spec.lifecycle.maxRuntimeHours`（`0` 为不限），超限后自动置 `spec.suspend: true` 并经由 `Stopping` 过渡至 `Paused` 释放算力与配额；若配置了正数 `spec.systemDisk.retentionDaysAfterStop`，则在 `status.scheduledReleaseTime` 到期后自动清理开发机及其系统盘 PVC。

### 3.5 免 Dockerfile 增量层镜像固化（`:commitImage`）

通过 `POST /v1/workspaces/{ws}/devboxes/{name}:commitImage`（或 `kpctl image commit <devbox> --target <image>`），`kp-apiserver` 会读取当前 `DevBox` 的 `spec.image`（若留空则自动回退读取 `status.activeImage`）与系统盘信息，在同工作空间提交一个 `mode: Snapshot` 的 `ImageBuild` 任务，由 `modules/image` 的无特权快照助手直接读取 `<devbox>-system/upper/` 追加为新 OCI 镜像层，避免基础镜像重复上传，产物可直接用于 `TrainJob` 与 `InferService`。

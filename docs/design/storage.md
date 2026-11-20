# 存储管理模块设计文档（`modules/storage`）

- **API Group / Version**：`storage.scclabs.dev/v1alpha1`
- **规划来源与补齐定位**：针对合仓前规划清单中**“全闪存储管理（复用 PVC，待研究是否缺失功能）”**与**“对象存储挂载管理（待调研）”**完成深度补齐与多租户安全加固
- **底层生态协同**：并行文件系统 CSI（Lustre / GPFS / CephFS）、网络全闪块存储 CSI（NVMe-oF / Ceph RBD）、[JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），按 I/O 拓扑抽象四类存储原语：`SharedVolume`、`CloudDisk`、`ObjectMount` 与 `PublicData`。

## 1. 裸用原生 PVC 的六大缺口与四类正交存储原语

| CRD 资源 | 作用域 | 物理介质与访问模式 | 补齐原生 K8s PVC 的核心增强价值 |
| :--- | :--- | :--- | :--- |
| `SharedVolume` | Cluster | 全闪并行存储（`ReadWriteMany`） | 多租户强制物理子目录根隔离、准入白名单校验、跨开发/训练/推理零拷贝共享 |
| `CloudDisk` | Namespaced | 网络全闪块存储（`ReadWriteOnce`） | 单实例独占挂载追踪（`status.boundTo`）、与计算实例解耦的独立保留生命周期、单向在线扩容守卫 |
| `ObjectMount` | Namespaced | 对象存储 + 节点本地 NVMe 读缓存 | 基于 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) / FUSE Mount Pod 的无特权 POSIX 投影，租户密钥不出本命名空间 |
| `PublicData` | Cluster | 并行存储只读公共区（`ReadOnlyMany`） | 集群级单份物理副本定时镜像同步，向各租户命名空间投影内核级只读卷，消除重复下载与存储放大 |

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经深入审查现有存储模块代码（`storagepack/storage.go`、`disk_controller.go`、`publicdata_controller.go`），识别并修复以下**四项会导致挂载失败或跨租户越权泄密的严重架构缺陷**：

### 2.1 【重大改进一】修复集群级 `SharedVolume` / `PublicData` 在租户命名空间无对应 PVC 导致 Pod 永远 `Pending` 的断链缺陷

- **原代码缺陷诊断**：
  1. `SharedVolume` 是集群级资源，现有 `SharedVolumeReconciler` 仅校验了 `StorageClass` 存在，**从未在任何租户命名空间创建 `kp-sharedvolume-{name}` PVC**；
  2. `PublicData` 同样是集群级资源，现有 `PublicDataReconciler` 仅在 `kubeport-system` 命名空间创建了 `kp-publicdata-{name}` PVC；
  3. 然而 Kubernetes 铁律规定 **Pod 只能挂载同一命名空间内的 PVC**！导致租户命名空间下的 `DevBox`、`TrainJob`、`InferService` 在挂载 `kp-sharedvolume-{name}` 或 `kp-publicdata-{name}` 时全部因 `persistentvolumeclaim not found` 永久卡死在 `Pending`！
- **改进后的「跨命名空间静态 PV/PVC 投影调谐器（Namespace Volume Projector）」设计**：

```mermaid
graph TD
    WS["活跃 Workspace: team-nlp"] --> Proj["Namespace Volume Projector<br/>(Watch Workspace + SharedVolume + PublicData)"]
    SV["Cluster SharedVolume: shared-lustre<br/>allowedWorkspaces 校验通过"] --> Proj
    PD["Cluster PublicData: deepseek-weights"] --> Proj

    Proj -->|1. 初始化目录并创建专属静态 PV<br/>rootPath = /exports/tenants/team-nlp<br/>ReclaimPolicy = Retain| PV1["Cluster PV: kp-sv-shared-lustre-team-nlp"]
    PV1 -->|claimRef 一对一预绑定| PVC1["team-nlp 命名空间 PVC:<br/>kp-sharedvolume-shared-lustre (RWX)"]

    Proj -->|2. 创建只读静态 PV<br/>rootPath = /exports/public/deepseek-weights| PV2["Cluster PV: kp-pd-deepseek-weights-team-nlp"]
    PV2 -->|claimRef 一对一预绑定| PVC2["team-nlp 命名空间 PVC:<br/>kp-publicdata-deepseek-weights (ROX)"]
```

  - 对于每个处于 `Running` 态的 `Workspace`，投影控制器自动遍历其获准访问的 `SharedVolume` 与全局就绪的 `PublicData`，在租户命名空间 `{workspace}` 内幂等创建一对一预绑定（`claimRef` 锁定，防止被其他 PVC 抢占）的静态 `PersistentVolume`（`persistentVolumeReclaimPolicy: Retain`，删除租户 PVC 绝不误删底层共享文件系统！）与同名 `kp-sharedvolume-{name}` / `kp-publicdata-{name}` PVC。

### 2.2 【重大安全加固二】堵死 Pod `SubPath` 绕过导致的跨租户并行存储越权读取漏洞

- **原设计安全隐患**：原先设计依靠在工作负载 Pod 的 `VolumeMount` 上填写 `SubPath: tenants/{workspace}` 实现多租户目录隔离，而底层 PVC 直接挂载整个 Lustre / GPFS 根目录。一旦租户内有任何组件或用户绕过控制器直接挂载该 PVC 且省略 `SubPath`，就能直接读写全集群所有租户的模型权重与核心代码！
- **改进后的 CSI 卷根路径物理下沉隔离**：
  - 将租户子目录隔离从脆弱的“Pod 侧 `SubPath` 约定”下沉至**集群级静态 `PersistentVolume` 的 CSI `volumeAttributes` / 导出子路径（例如 GPFS Independent Fileset、CephFS `subPath`、Lustre `subdir` 挂载参数）**！
  - 这样租户命名空间内的 `kp-sharedvolume-{name}` PVC 在内核挂载点层面看到的根目录 `/` **本身就已经是 `/tenants/{workspace}`**，即使不写任何 `SubPath` 也绝对无法向上翻越 `..` 访问兄弟租户目录，且控制器提前通过系统初始化任务为每个租户根目录设置严格的 UID/GID 与目录配额（Project Quota）。

### 2.3 【重大改进三】修正 `ObjectMount` 架构前后不一致，统一收敛为 CSI 派生 PVC

- **原代码矛盾诊断**：`ObjectMountReconciler` 源码注释曾写“作为 Sidecar 注入工作负载 Pod”，而工作负载纯函数（`devboxpack`）却期望挂载名为 `kp-objectmount-{name}` 的 PVC，且 `trainpack` 遗漏了 `objectMount` 与 `publicData` 枚举分支！
- **改进后的全模块统一挂载契约**：
  1. 彻底废弃业务 Pod 特权 FUSE Sidecar 路线，`ObjectMountReconciler` 统一基于 [JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/)（Mount Pod 模式）或 S3 CSI 在租户命名空间内动态派生静态 PV + `kp-objectmount-{name}` PVC（将 `credentialSecretRef` 注入 CSI `nodePublishSecretRef`）；
  2. 将卷挂载转换逻辑提取至全仓公共纯函数 `kubeutil.WorkloadVolumeMount`，使 `DevBox`、`TrainJob`、`InferService`、`RLJob` 对全部高级存储类型（`sharedVolume`、`cloudDisk`、`objectMount`、`publicData`、`datasetVersion`、`modelVersion`、`pvc`）的支持 100% 对称一致，消除各模块各自 `switch` 遗漏枚举的缺陷。

### 2.4 【重大改进四】修正 `CloudDisk` 状态统计失真与 Finalizer 清理缺陷

- **修正容量回显误导**：早期 `CloudDiskReconciler` 将 PVC 的总分配容量 `cur.Status.Capacity` 错误赋值给了 `disk.Status.UsedBytes`（导致新创建的空盘显示 100% 写满），且在 `DevBox` 中直接将 `SystemDiskUsedGiB = Spec.SystemDiskGiB`。改进设计明确区分 `status.capacityBytes`（已分配配额容量）与 `status.usedBytes`（由可观测模块采集 Kubelet `/stats/summary` Volume 真实已用字节数回填）。
- **补齐 `CloudDisk` Finalizer 保护**：当 PVC 仍被活跃运行中的 `DevBox` Pod 挂载时，借助 Kubernetes 原生 `kubernetes.io/pvc-protection` 与 `CloudDisk` `status.boundTo` 反查校验，阻止误卸载或误销毁正在读写的块设备。

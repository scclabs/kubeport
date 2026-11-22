# 存储管理模块详细架构设计（`modules/storage`）

- **API Group / Version**：`storage.scclabs.dev/v1alpha1`
- **前身规划与原始设计来源**：全量承接合仓前架构规划中**“全闪存储管理（复用 PVC，补齐多租户隔离与配额能力）”**、**“对象存储挂载管理（POSIX FUSE + 节点 NVMe 缓存）”**以及平台 PRD v3.0 五类存储协同矩阵（持久化系统盘、个人云盘、共享高性能并行存储、公共数据只读池、S3/TOS 对象存储直挂）
- **底层生态协同**：Lustre / IBM Storage Scale (GPFS) / CephFS 并行存储 CSI、全闪块存储 CSI（Ceph RBD All-Flash / NVMe-oF）、[JuiceFS CSI Driver](https://juicefs.com/docs/csi/guide/configurations/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），提供**统一存储零数据搬运贯通工作流**——代码、数据集与训练产出的模型权重在同一份共享高性能存储上无缝流转于 `AICoder`、`DevBox`、`TrainJob`、`InferService` 与 `RLJob`。

## 1. 为什么不能直接向租户裸露原生 PVC：六大缺口与五维存储矩阵

| 存储维度 | KubePort 承载资源 | 作用域 | 访问模式与介质 | 相比原生 K8s PVC 补齐的核心机制 |
| :--- | :--- | :--- | :--- | :--- |
| **1. 开发机系统盘** | `{devbox}-system` PVC（由 `devbox` 管理） | Namespaced | `ReadWriteOnce` 全闪网络块盘 | 独立于计算 Pod 保留软件环境，仅允许单向扩容，支持 CSI `VolumeSnapshot` 在线导出为镜像层 |
| **2. 个人专属云盘** | `CloudDisk` (`cdisk`) | Namespaced | `ReadWriteOnce` 全闪网络块盘 | 独立于单个开发机生命周期，支持卸载重挂其他开发机、追踪当前独占绑定实例 `status.boundTo`，准入限制单台开发机最多挂载 **5 块**云盘 |
| **3. 租户共享高性能存储** | `SharedVolume` (`svol`) | Cluster（向获准租户空间自动投影） | `ReadWriteMany` Lustre / GPFS 全闪并行存储 | 跨命名空间静态 PV/PVC 自动投影、**CSI PV 属性层物理锚定租户子目录根路径**（杜绝 Pod `SubPath` 绕过越权）、目录级 Project Quota 硬限额 |
| **4. 平台公共数据只读池** | `PublicData` (`pdata`) | Cluster（向全租户空间投影） | `ReadOnlyMany` 并行存储公共区 | 集群全局仅存单份物理副本（开源基座权重与公开数据集），以内核级 `readOnly: true` 投影至各租户命名空间，零配额占用且防训练脚本误删 |
| **5. 对象存储缓存直挂** | `ObjectMount` (`omount`) | Namespaced | `ReadWriteMany` / `ReadOnlyMany`（[JuiceFS CSI](https://juicefs.com/docs/csi/guide/configurations/) / S3 FUSE Mount Pod） | 租户 AK/SK 留在本空间 Secret 不外泄、业务容器零 `SYS_ADMIN` FUSE 特权、节点本地 NVMe 块级读缓存加速 PB 级冷热训练样本读取 |

### 1.1 可选多集群扩展：存储亲和分类与前置校验（Fail-Fast）

在默认的单集群模式下，上述 5 类存储卷均直接在本集群内就地编排挂载，**无需跨集群亲和映射**。当按需启用多集群联邦与中心 PostgreSQL 持久化（`kp-hub --mode=fleet` `volumes` 表，详见 [`hub-and-clients.md` §3.2 & §4](./hub-and-clients.md)）时，全局 `Workspace` 下声明的存储卷按跨集群可达性明确划分为两类 `scope`：
- **`GLOBAL_S3`（跨集群全局卷 → 映射集群内 `ObjectMount`）**：不绑定特定 `cluster_id`，允许被同一 `Workspace` 下任意物理集群队列（`Queue`）提交的工作负载挂载；Sync Engine 按需在目标集群自动物化同空间 `ObjectMount`；
- **`CLUSTER_LOCAL`（集群本地高速卷 → 映射 `SharedVolume` GPFS/Lustre/CephFS、`CloudDisk`、`PublicData` 或本地 PVC）**：强绑定创建时指定的 `cluster_id`。当客户端向 `kp-hub` 提交工作负载时，若所选 `Queue` 锚定的 `cluster_id` 与任一挂载的 `CLUSTER_LOCAL` 卷所在集群不一致，API 层在 PG 事务阶段直接同步返回 **`400 INVALID_ARGUMENT`**（Fail-Fast），绝不产生无法调度的僵尸任务。

## 2. 源码目录布局与跨命名空间投影架构

```text
apis/storage/v1alpha1/
  types.go                        # SharedVolume, CloudDisk, ObjectMount, PublicData
pkg/kubeutil/
  volumes.go                      # 全仓统一纯函数 WorkloadVolumeMount: 7 类存储卷确定性转译为 Pod Volume/VolumeMount
modules/storage/
  AGENTS.md
  pkg/storagepack/
    projector.go                  # 纯函数: 生成带 claimRef 一对一锁定的静态 PV 与租户空间 kp-{kind}-{name} PVC
    clouddisk.go                  # 纯函数: RWO PVC 渲染与单向扩容校验
    objectmount.go                # 纯函数: JuiceFS / S3 CSI Secret 与静态 PV/PVC 渲染
    publicdata.go                 # 纯函数: 纯 CPU 节点池同步 Job (kp-sync-*) 渲染
  controller/
    sharedvolume_controller.go    # Watch SharedVolume + Workspace，执行租户子目录初始化与跨空间静态 PV/PVC 投影
    disk_controller.go            # 调谐 CloudDisk PVC、反查 Pod 挂载状态更新 boundTo、采集真实已用容量
    objectmount_controller.go     # 将租户对象存储连接器物化为同空间标准 PVC kp-objectmount-{name}
    publicdata_controller.go      # 定时/按版本同步上游公共数据并投影只读 PVC kp-publicdata-{name}
```

## 3. 核心机制与安全架构详解

### 3.1 跨命名空间静态 PV/PVC 一对一预绑定投影器（`Namespace Volume Projector`）

解决 Kubernetes“Pod 只能挂载同命名空间 PVC，而 `SharedVolume` / `PublicData` 为集群级共享资源”的根本矛盾，同时**彻底封堵 Pod `SubPath` 绕过导致的跨租户并行存储越权读取漏洞**：

```mermaid
sequenceDiagram
    participant WS as Workspace (team-nlp, Running)
    participant SV as SharedVolume (shared-lustre)
    participant Ctrl as SharedVolumeReconciler
    participant Init as 目录配额初始化 Job (kubeport-system)
    participant K8s as K8s APIServer (PV & PVC)

    WS->>Ctrl: Watch 触发 (team-nlp 位于 allowedWorkspaces 白名单)
    Ctrl->>Init: 1. 幂等执行 mkdir -p /tenants/team-nlp && chmod 0750 && 设置 Lustre/GPFS Project Quota
    Init-->>Ctrl: 目录与物理配额就绪
    Ctrl->>K8s: 2. 创建静态 PV "kp-sv-shared-lustre-team-nlp"<br/>reclaimPolicy: Retain<br/>csi.volumeAttributes.subPath/fileset: "/tenants/team-nlp"<br/>claimRef: {namespace: "team-nlp", name: "kp-sharedvolume-shared-lustre"}
    Ctrl->>K8s: 3. 在 team-nlp 空间创建 RWX PVC "kp-sharedvolume-shared-lustre"<br/>volumeName: "kp-sv-shared-lustre-team-nlp"
    K8s-->>Ctrl: PV <-> PVC 一对一锁定 Bound
```

- **核心安全不变量 1（CSI 根路径物理下沉）**：租户目录隔离绝不依赖业务 Pod `VolumeMount.SubPath`，而是直接下沉固定在集群级静态 `PersistentVolume` 的 CSI 挂载源路径（如 Lustre `subdir`、GPFS Independent Fileset、CephFS `rootPath`）！租户容器挂载该 PVC 看到的 `/` 物理上就是 `/tenants/{workspace}`，内核层面不存在向上翻越 `..` 读取其他租户目录的可能。
- **核心安全不变量 2（`claimRef` 双向锁定 + `Retain` 保护）**：静态 PV 创建时即填入精确指向目标租户 PVC 的 `claimRef`（且 PVC 指定 `volumeName`），杜绝被其他命名空间同名 PVC 抢绑；`persistentVolumeReclaimPolicy` 强制固定为 `Retain`，确保销毁单个租户或误删 PVC 时绝不触发底层并行文件系统全盘格式化或目录级联误删。

### 3.2 `ObjectMount` 无特权缓存挂载（基于 [JuiceFS CSI](https://juicefs.com/docs/csi/guide/configurations/) Mount Pod 模式）

- **拒绝业务 Pod 特权 Sidecar**：不在用户的开发机或训练 Pod 内注入需要 `SYS_ADMIN` 与 `/dev/fuse` 设备的 Sidecar，改由 `ObjectMountReconciler` 在租户命名空间内生成 [JuiceFS CSI](https://juicefs.com/docs/csi/guide/configurations/) 静态 PV/PVC `kp-objectmount-{name}`；
- **节点级本地 NVMe 读缓存与隔离**：CSI 驱动在宿主机独立受控命名空间按需拉起 Mount Pod（配置 `cache-dir` 指向节点本地 NVMe 缓存盘、`cache-size` 上限及只读元数据预热），多个同租户训练 Worker 在同一节点共享本地缓存块，将跨机房 S3/TOS 随机读转换为本地 NVMe 微秒级吞吐，且纯 CPU 同步/管理辅助容器默认设置 GPU 节点反亲和。

### 3.3 `CloudDisk` 生命周期、五盘上限与容量真实可观测性

1. **单实例独占与最多 5 块挂载准入**：
   - `DevBox` 准入校验统计 `spec.volumes` 中 `cloudDisk` 条目数，超出 `5` 块直接拒绝提交（对齐 PRD v3.0 个人云盘上限规范）；
   - `CloudDiskReconciler` 实时通过字段索引监听本空间挂载 `kp-clouddisk-{name}` 的活跃 Pod，精确回填 `status.boundTo`（如 `devbox/my-box`）；当 `boundTo` 非空时拒绝被第二台运行态开发机并发引用，并在存在 `Finalizer` 保护下防止误删在用块盘。
2. **区分分配配额与真实物理使用量**：
   - `status.capacityBytes` 映射自 `PVC.Status.Capacity[storage]`（仅允许单向调大 `spec.sizeGiB` 在线扩容 CSI 卷，缩容请求返回明确校验错误）；
   - `status.usedBytes` 与 `inodesUsed` 由可观测链路从 Kubelet Volume Stats 真实采集回写，彻底修正早期把分配总容量误填为已用字节数的失真缺陷。

### 3.4 全仓对称的七类卷挂载契约（`kubeutil.WorkloadVolumeMount`）

统一收口 `DevBox`、`AICoder`、`TrainJob`、`InferService`、`RLJob` 的卷解析纯函数，确保五类计算负载对以下 7 种卷源行为 100% 一致：
- `sharedVolume: {name}` → 挂载同空间 `kp-sharedvolume-{name}` PVC（默认挂载点 `/workspace/{name}` 或显式 `mountPath`）；
- `cloudDisk: {name}` → 挂载同空间 `kp-clouddisk-{name}` PVC（仅限单副本交互负载如 `DevBox`）；
- `objectMount: {name}` → 挂载同空间 `kp-objectmount-{name}` PVC；
- `publicData: {name}` → 强制以 `readOnly: true` 挂载同空间 `kp-publicdata-{name}` PVC；
- `modelVersion` / `datasetVersion` → 解析对应版本 CR 的底层承载卷与 `status.materializedPath` 子路径，强制 `readOnly: true` 挂载；
- `pvc` → 兼容挂载同空间用户已有标准 PVC（准入层禁止直接指向平台内部保留前缀 Secret/系统卷）。

## 4. 异常故障模式与验证矩阵

| 异常场景 | 控制器防护与恢复机制 | 状态反馈 |
| :--- | :--- | :--- |
| 租户从 `SharedVolume.spec.allowedWorkspaces` 移除 | 投影控制器先检查该空间是否有活跃 Pod 正在挂载 `kp-sharedvolume-{name}`；无挂载后优雅解除租户侧 PVC/PV 绑定（保留底层归档目录不物理删除） | `Condition Projected=False (Reason=AccessRevoked)` |
| 用户尝试将 `CloudDisk.spec.sizeGiB` 从 `200` 改小为 `100` | 准入层与控制器双重拦截，保持原 `200Gi` PVC 不变并报告不可缩容提示，防止死循环调谐 | `Condition Resized=False (Reason=ShrinkNotSupported)` |
| `ObjectMount` AK/SK 错误或 Bucket 不存在 | Mount Pod 启动探针捕获鉴权错误并穿透映射至 `ObjectMount.status.conditions` | `Phase=Failed (Reason=AuthenticationFailed)` |

- **验证闭环**：(1) **L0 纯函数单测**（验证静态 PV `claimRef` 双向锁定、CSI 根路径注入、7 类卷对称转换）；(2) **L1 EnvTest 集成测试**（验证新建 `Workspace` 自动投影获准 `SharedVolume` 与全局 `PublicData` PVC、单开发机超 5 块 `CloudDisk` 拦截）；(3) **L2 Kind 挂载隔离测试**（断言租户 Pod 内无法访问其他租户共享存储目录，且 `PublicData` 挂载点写入返回 `Read-only file system`）。

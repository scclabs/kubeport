# 存储管理模块详细架构设计（`modules/storage`）

- **API Group / Version**：`storage.scclabs.dev/v1alpha1`
- **前身规划与原始设计来源**：全量承接合仓前架构规划中**“全闪存储管理（复用 PVC，补齐多租户隔离与配额能力）”**、**“对象存储挂载管理（POSIX FUSE + 节点 NVMe 缓存）”**以及平台 PRD v3.0 五类存储协同矩阵（持久化系统盘、个人云盘、共享高性能并行存储、公共数据只读池、S3/TOS 对象存储直挂）
- **底层生态协同**：Lustre / IBM Storage Scale (GPFS) / CephFS 并行存储 CSI、全闪块存储 CSI（Ceph RBD All-Flash / NVMe-oF）、[JuiceFS CSI Driver](https://juicefs.com/docs/csi/guide/configurations/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），提供**统一存储零数据搬运贯通工作流**——代码、数据集与训练产出的模型权重在同一份共享高性能存储上无缝流转于 `DevBox`、`TrainJob`、`InferService` 与 `RLJob`。

## 1. 为什么不能直接向租户裸露原生 PVC：六大缺口与五维存储矩阵

| 存储维度 | KubePort 承载资源 | 作用域 | 访问模式与介质 | 相比原生 K8s PVC 补齐的核心机制 |
| :--- | :--- | :--- | :--- | :--- |
| **1. 开发机系统盘** | `{devbox}-system` PVC（由 `devbox` 管理） | Namespaced | `ReadWriteOnce` 全闪网络块盘 | 独立于计算 Pod 保留软件环境，支持单向扩容及系统盘增量层导出为镜像 |
| **2. 个人专属云盘** | `CloudDisk` (`disk`) | Namespaced | `ReadWriteOnce` 全闪网络块盘 | 独立于单个工作负载生命周期，追踪当前独占绑定实例 `status.boundTo`（支持 `DevBox` / `TrainJob` / `InferService` 挂载） |
| **3. 租户共享高性能存储** | `SharedVolume` (`sv`) | Cluster（按工作空间白名单投影） | `ReadWriteMany` Lustre / GPFS / NFS / Local | 基于目标 `storageClassName` 创建动态 PVC，并通过 `VolumeMount.SubPath = TenantSubPath(sv, ws)` 实现租户子目录切分（静态 CSI PV 根锚定列入后续安全硬化规划） |
| **4. 平台公共数据只读池** | `PublicData` (`pdata`) | Cluster（向工作空间按需挂载） | `ReadOnlyMany` 并行存储公共区 | 全局基座权重与公开数据集以内核级 `readOnly: true` 挂载至作业，防误删 |
| **5. 对象存储直挂** | `ObjectMount` (`omount`) | Namespaced | `ReadWriteMany` / `ReadOnlyMany`（[GeeseFS](https://github.com/yandex-cloud/geesefs) Native Sidecar） | 租户 AK/SK 留在本空间 Secret 不外泄（公有只读桶可省略 Secret 匿名挂载）、业务主容器零 `SYS_ADMIN` FUSE 特权、支持可选本地磁盘缓存（`cacheSizeGiB`）、内存上限（`memoryLimitMB`）与透传参数（`extraArgs`） |

## 2. 源码目录布局与跨命名空间投影架构

```text
apis/storage/v1alpha1/
  types.go                        # SharedVolume, CloudDisk, ObjectMount, PublicData
pkg/kubeutil/
  sharedvolume.go                 # 跨模块纯函数: SharedVolume 访问校验与 TenantSubPath 推导
modules/storage/
  AGENTS.md
  pkg/storagepack/
    storage.go                    # 纯函数: SharedVolumeClaim / CloudDiskClaim / SharedMount / SubPath 校验与单向扩容校验
  controller/
    register.go                   # 注册 CloudDisk 与 PublicData Reconciler
    disk_controller.go            # 调谐 CloudDisk PVC 生命周期、绑定检查与真实容量更新
    publicdata_controller.go      # 同步公共数据集准备与状态发布
```

## 3. 核心机制与安全架构详解

### 3.1 `SharedVolume` 动态 PVC 投影与子路径租户隔离

解决集群级 `SharedVolume` 向工作空间按需挂载需求（同时规划向 CSI 根路径静态 PV 锁定演进）：
1. **命名空间动态 PVC + `SubPath` 隔离（当前实现）**：`storagepack.SharedVolumeClaim` 在目标工作空间以 `sv.Spec.StorageClassName` 创建动态 `PersistentVolumeClaim`（并同步 `storage.scclabs.dev/{subpath-prefix,read-only,default-mount-path}` 注解）；`TrainJob`/`InferService` 通过 `storagepack.SharedMount` / `kubeutil.TenantSubPath` 注入租户专属子路径，`DevBox` 原生 PVC 挂载则直接校验并强加该组 PVC 注解约束；
2. **授权校验与防穿越**：`kubeutil.ValidateWorkspaceNamespace` 与工作空间白名单 `allowedWorkspaces` 拦截未授权空间的挂载，并拒绝包含 `..` 的越权 `subPath` 构造；
3. **长期纵深演进规划**：后续可配合目录配额初始化 Job 与 `Retain` 回收策略将租户隔离从 Pod `SubPath` 进一步下沉为集群静态 `PV` CSI 挂载根属性。

### 3.2 `ObjectMount` 挂载模式（GeeseFS Native Sidecar）

- **`ObjectMount`（S3 / TOS / OSS / MinIO）声明校验与直挂**：`ObjectMount` 在 `storage.scclabs.dev/v1alpha1` 中维护连接器元数据与凭据引用 `credentialSecretRef`；工作负载（如 `InferService`）通过 `kind: objectMount` 引用同空间 `ObjectMount` CR 时，由 Native Sidecar（`initContainers` + `restartPolicy: Always`）运行 `geesefs`，经由共享 `EmptyDir` 的 `Bidirectional` → `HostToContainer` 挂载传播直接暴露至无特权业务主容器，主容器不持有 `CAP_SYS_ADMIN` 且不暴露 AK/SK 环境变量。

### 3.3 `CloudDisk` 生命周期与字段契约

1. **单实例独占与防误删保护**：
   - `CloudDisk` 支持作为独占 RWO 块盘挂载到 `DevBox`、`TrainJob` 与 `InferService`；
   - `CloudDiskReconciler` 实时追踪 `kp-clouddisk-{name}` 关联 PVC 与当前绑定工作负载 `status.boundTo`，并在存在挂载绑定时阻断误删。
2. **容量声明与单向扩容契约**：
   - `CloudDiskSpec.size` 采用 Kubernetes 资源数量字符串（如 `"500Gi"`、`"1Ti"`）；`CloudDiskStatus` 暴露 `phase`、`boundTo`、`pvcName` 与 `usedBytes`（仅允许单向调大 `spec.size` 在线扩容，缩容请求在调谐层拒绝并写入拒绝条件）。

### 3.4 卷挂载契约

- `DevBox` 采用原生 PVC 引用 `{claimName, mountPath?, subPath?, readOnly?}`，直接挂载同空间内的 `kp-sharedvolume-<name>`、`kp-clouddisk-<name>`、`kp-publicdata-<name>` 或自建 PVC（对 `kp-sharedvolume-*` 自动叠加 PVC 上的 `storage.scclabs.dev/*` 注解隔离策略，对 `kp-publicdata-*` 强制只读）；
- `TrainJob` / `InferService` 采用统一语义引用：
  - `sharedVolume: {name}` → 挂载同空间投影 PVC（默认挂载点 `/mnt/{name}` 或显式 `mountPath`）；
  - `cloudDisk: {name}` → 挂载同空间 `CloudDisk` 底层 PVC；
  - `objectMount: {name}` → `InferService` 通过 GeeseFS Native Sidecar 直接挂载同空间 `ObjectMount` CR 声明的对象存储桶（支持只读/读写、可选本地磁盘缓存、内存上限与匿名公开桶）；
  - `publicData: {name}` → 强制以 `readOnly: true` 挂载公共只读数据；
  - `modelVersion` / `datasetVersion` → 解析对应版本 CR 挂载路径，强制 `readOnly: true` 挂载；
  - `pvc` → 兼容挂载同空间用户已有标准 PVC（统一由 `pkg/kubeutil` 拦截受管平台 PVC 前缀绕过）。

## 4. 异常故障模式与验证矩阵

| 异常场景 | 控制器防护与恢复机制 | 状态反馈 |
| :--- | :--- | :--- |
| 租户不在 `SharedVolume.spec.allowedWorkspaces` 白名单 | 投影与准入校验拦截，拒绝在该工作空间创建挂载 | `Condition Ready=False` |
| 用户尝试缩容 `CloudDisk.spec.size` | 控制器校验原容量与目标容量，拒绝缩容并保留原 PVC | `Condition Ready=False` / 缩容拒绝消息 |
| `ObjectMount` 凭据缺失或字段不合法 | 控制器在校验阶段暴露异常信息阻止静默成功 | `Phase=Failed` |

- **验证闭环**：(1) **L0 纯函数单测**（验证 `SharedVolumeClaim`/`CloudDiskClaim` 构造、`SubPath` 穿越拦截与单向扩容校验）；(2) **L1 EnvTest 集成测试**（验证 `CloudDisk` / `PublicData` 控制器状态收口与绑定保护）。

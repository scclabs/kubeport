# 存储管理模块设计文档（`modules/storage`）

- **API Group / Version**：`storage.scclabs.dev/v1alpha1`
- **规划来源与补齐定位**：针对合仓前规划清单中**“全闪存储管理（复用 PVC，待研究是否缺失功能）”**与**“对象存储挂载管理（待调研）”**进行专项调研分析与完整架构设计补齐
- **产品参考模型**：[算力牛存储管理概述](https://docs.neogpu.com/fundamentals/storage/)、[AIStudio 扩充存储](https://docs.neogpu.com/shared/storage/ai-studio-mounted-storage.html)、[公共数据](https://docs.neogpu.com/ai-studio/public-data/)
- **底层生态协同**：[Lustre CSI](https://docs.cloud.google.com/kubernetes-engine/docs/reference/lustre-csi-driver/lustre-csi-driver-reference)、[IBM Storage Scale (GPFS) CSI](https://www.ibm.com/docs/en/spectrum-scale-csi)、[JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一编排共享高性能并行全闪存储、个人持久化云盘、对象存储 POSIX 缓存挂载与集群只读公共数据池。

## 1. 专项研究一：全闪存储管理直接复用原生 PVC 缺失哪些功能？

在 AI 训推场景中，底层全闪存储涵盖两类形态：**全闪块存储（NVMe-oF / Ceph RBD All-Flash）**用于开发机系统盘与个人云盘，以及**全闪并行文件系统（Lustre / IBM Storage Scale GPFS 全闪池）**用于跨开发机、训练、推理零迁移互通的高性能共享存储。

经深入评估，若平台直接让用户或工作负载裸操作 Kubernetes 原生 `PersistentVolumeClaim`（PVC），存在**六大关键能力缺失**，这正是 `modules/storage` 封装 `SharedVolume`、`CloudDisk` 与 `PublicData` 三类高层 CRD 的工程原因：

| 评估维度 | 直接裸用原生 K8s PVC 的能力缺口 | `modules/storage` 的补齐设计方案 |
| :--- | :--- | :--- |
| **1. 多租户共享并行文件系统的目录隔离与越权防护** | Lustre / GPFS 通常以单一或少量全局大文件系统部署；若直接把 `StorageClass` 暴露给租户自建静态/动态 PVC，极易发生子路径拼写冲突甚至挂载根目录导致跨租户数据泄露 | 引入集群级 `SharedVolume` CR，由管理员统一绑定底层 CSI `StorageClass`、`allowedWorkspaces` 白名单与 `subPathTemplate: "/tenants/{workspace}"`；`storagepack.SharedMount` 纯函数强制将租户负载锚定在其专属隔离目录 |
| **2. 个人云盘的“单实例独占挂载追踪”与防误删生命周期** | 原生 PVC 无“当前被哪台开发机业务层绑定”的直观状态，删除开发机时要么连带误删宝贵个人实验盘，要么残留大量无主孤儿 PVC 持续计费 | 引入 `CloudDisk` CR：显式暴露 `status.boundTo`（当前挂载实例）与 `spec.deleteWithOwner` 开关（默认独立生命周期保留，可卸载后重挂至其他开发机；对齐[算力牛云盘管理规范](https://docs.neogpu.com/shared/storage/ai-studio-mounted-storage.html)） |
| **3. 在线无感扩容与防缩容校验** | 原生 PVC 缩容会被 APIServer 拒绝导致控制器死循环报错，且部分块存储扩容需校验 `allowVolumeExpansion: true` 及文件系统在线 resize 状态 | 控制器层统一拦截缩容请求并给出结构化提示，仅在目标容量大于现值时下发 `Requests.Storage` 扩容并跟踪 `FileSystemResizePending` Condition |
| **4. 全闪 IOPS / 带宽 QoS 分级与元数据调优透传** | 大模型 Checkpoint 瞬时百 GB 并发落盘与海量小文件（ImageNet/WebDataset）读取对全闪存储的条带大小（Lustre Stripe Count/Size）和块 IOPS 上限需求截然不同，原生 PVC 缺乏标准语义字段 | 在 `StorageClass` 映射与 `SharedVolume` / `CloudDisk` 注解层支持透明下发 CSI QoS 参数（如最大 IOPS/吞吐上限注解）及并行存储目录级条带预配置 Job |
| **5. 开发机运行态在线快照与克隆联动** | 在线将运行中开发机保存为镜像时，直接读取活跃可写块设备可能产生文件系统脏页不一致 | 联动 Kubernetes CSI `VolumeSnapshot`：支持从全闪块存储系统盘 PVC 秒级创建只读 COW 快照克隆卷供 `image-helper` 提取增量层，导出完毕自动级联销毁 |
| **6. 跨组件统一挂载命名契约与底层存储引擎无感切换** | 若开发机、训练、推理各自拼接 `StorageClass` 或 PV 细节，更换底层存储厂商（如从 NFS 升级至 GPFS）需修改所有工作负载定义 | 确立全局唯一 PVC 派生契约 `storagepack.ClaimName(kind, name)` $\rightarrow$ `kp-{kind}-{name}`：下游 `devbox`、`train`、`infer` 仅消费该固定名称 PVC，底层 CSI 驱动切换对上层完全透明 |

## 2. 专项调研二：对象存储挂载管理（`ObjectMount`）选型与架构设计

针对 PB 级海量冷热多模态语料、归档 Checkpoint 与跨地域低成本数据访问诉求，算法代码普遍基于标准 POSIX 文件接口（如 `open()` / `os.listdir()` / `safetensors` `mmap`）编写，改写为 S3 SDK 成本极高。

### 2.1 Kubernetes 对象存储 POSIX 挂载主流方案对比调研

| 候选技术方案 | 架构模式 | 元数据与随机读性能 | 本地 NVMe 缓存能力 | 多租户安全与运维复杂度 | 选型结论 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **方案 A：[JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/)（Mount Pod 模式）** | CSI Node 插件按引用计数在独立命名空间拉起专用 Mount Pod，通过宿主绑定挂载暴露为标准 PVC | 独立元数据引擎（Redis/TiKV/PostgreSQL）或对象直连，亿级小文件 `ls`/`stat` 性能优异，完整支持 POSIX 与 `mmap` | 原生支持将计算节点本地 NVMe SSD 划分为多级分块读缓存池，大幅加速多 Epoch 重复训练吞吐 | 应用容器无需 `SYS_ADMIN` 特权；同节点多 Worker Pod 共享同一 Mount Pod 缓存，CSI 升级不中断业务 Pod | **生产首选推荐后端**（高性能训练读写场景） |
| **方案 B：S3 FUSE CSI（如 Mountpoint for S3 / Goofys / Geesefs CSI）** | 直接将 S3/TOS/OSS 前缀映射为目录树，零外部元数据数据库依赖 | 顺序大文件流式吞吐极高（10 GB/s+），适合 WebDataset / Parquet 顺序流式读取；随机覆盖写与目录重命名受限 | 支持节点本地目录页面缓存（`--cache`） | 零元数据组件运维成本，即插即用对接已有存量 S3 / 火山 TOS / 阿里云 OSS 桶 | **轻量直挂标准后端**（存量桶只读/追加写场景） |
| **方案 C：业务 Pod Sidecar 内置 `s3fs` 容器** | 在每个训练 Worker Pod 内注入 FUSE Sidecar | 无跨 Pod 缓存共享，性能一般 | 缓存随单 Pod 销毁而丢失 | **要求业务 Pod 开启 `privileged` 或 `/dev/fuse` 设备特权**，严重违背多租户安全红线 | **淘汰不采用** |

### 2.2 `ObjectMount` 声明式架构与安全契约

基于上述调研，`modules/storage` 定义命名空间级 `ObjectMount` CRD（短名称 `om` / `objm`），将底层 FUSE CSI 差异完全屏蔽在控制器内部：

```mermaid
graph LR
    TenantSec["租户自有 Secret<br/>(access-key / secret-key)"] -.只读引用, 控制器绝不复制明文.-> OM["ObjectMount CR<br/>(S3 / TOS / OSS / MinIO)"]
    OM --> Reconciler["ObjectMountReconciler"]
    Reconciler --> PV["静态 PV + PVC: kp-objectmount-{name}<br/>(注入 endpoint / bucket / prefix / cacheSizeGiB)"]
    PV --> CSI["JuiceFS CSI / S3 FUSE Mount Pod<br/>(挂载节点本地 NVMe 读缓存)"]
    CSI --> Pod["DevBox / TrainJob / InferService<br/>(普通无特权容器挂载 /mnt/object)"]
```

- **核心 Spec 字段**（见 `apis/storage/v1alpha1/types.go`）：
  - `type`：`S3` | `TOS` | `OSS` | `MinIO`；
  - `endpoint` / `region` / `bucket` / `prefix`（支持仅挂载桶内特定子目录前缀）；
  - `credentialSecretRef`：**安全铁律**——凭证 Secret 始终保留在租户自身命名空间内由租户管理，控制器仅向 CSI `nodePublishSecretRef` 传递引用，绝不在平台控制面读取、打印或二次拷贝密钥内容；
  - `readOnly` / `mountPath`（默认 `/mnt/object`）/ `cacheSizeGiB`（声明节点本地 NVMe 读缓存配额，`0` 表示直通不落盘缓存）。

## 3. 四类存储资源全景与公共数据同步机制

| CRD 资源 | 作用域 | 短名称 | 默认容器挂载点 | 派生 PVC 契约 | 适用负载范围 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `SharedVolume` | Cluster | `sv` | `/mnt/shared` | `kp-sharedvolume-{name}`（叠加租户 `SubPath`） | `AICoder`、`DevBox`、`TrainJob`、`InferService`、`RLJob` 全互通 |
| `CloudDisk` | Namespaced | `disk` / `cd` | `/mnt/disk` | `kp-clouddisk-{name}`（`ReadWriteOnce`） | `DevBox` 个人持久化块存储（及单机任务） |
| `ObjectMount` | Namespaced | `om` / `objm` | `/mnt/object` | `kp-objectmount-{name}`（`ReadWriteMany` / `ReadOnlyMany`） | `AICoder`、`DevBox`、`TrainJob`、`InferService` |
| `PublicData` | Cluster | `pd` | `/mnt/public` | `kp-publicdata-{name}`（`ReadOnlyMany`）或复用 `SharedVolume` | 全平台租户免配额强制只读挂载开源权重与公开数据集 |

### 3.1 `PublicData` 自动同步镜像机制（`storagepack.SyncPod`）

对标[算力牛公共数据服务](https://docs.neogpu.com/ai-studio/public-data/)，平台管理员创建集群级 `PublicData` CR（支持 `hf-model`、`hf-dataset`、`webdataset`、`raw` 四种类型及 `syncCron` 定时刷新），`PublicDataReconciler` 在 `kubeport-system` 命名空间拉起无状态同步任务 `kp-sync-{name}`（镜像 `ghcr.io/scclabs/kubeport/data-sync`），优先将数据直接同步至集群高速并行存储 `SharedVolume` 的公共只读目录，使所有训练节点从同一条高速 RDMA/Lustre 通道零拷贝读取公开数据集，不占用租户自身存储配额，且强制 `ReadOnly: true` 防止用户脚本误删公共语料。

### 3.2 在线文件传输代理（`kp-fileagent`）协同

为支持用户在未开启 GPU 开发机时直接通过 `kpctl storage ls / cp` 或 Web 控制台浏览、上传、下载共享存储卷中的代码与小文件，每个租户命名空间按需部署轻量 `kp-fileagent` 服务（监听 `:8080`，支持每 30s 动态发现新挂载的 `SharedVolume` 并以流式 `application/x-tar` 无超时传输大目录）。访问流量经 Kubernetes APIServer Service Proxy 并携带用户 Impersonation 身份到达，无需为文件服务额外暴露公网端口或维护第二套鉴权体系。

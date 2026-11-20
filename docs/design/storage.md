# 存储管理模块设计文档（`modules/storage`）

- **API Group / Version**：`storage.scclabs.dev/v1alpha1`
- **规划来源与补齐定位**：基于存储 I/O 访问局部性与多租户隔离第一性原理，针对合仓前规划清单中**“全闪存储管理（复用 PVC，待研究是否缺失功能）”**与**“对象存储挂载管理（待调研）”**完成专项研究与完整架构设计补齐
- **底层生态协同**：并行文件系统 CSI（Lustre / GPFS）、NVMe-oF 全闪块存储 CSI、[JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/)
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），按数据读写拓扑抽象四类正交原语：`SharedVolume`（多机并发读写并行卷）、`CloudDisk`（单实例高 IOPS 独占块盘）、`ObjectMount`（对象存储本地 NVMe 缓存 POSIX 挂载）与 `PublicData`（集群级单副本只读共享底座）。

## 1. 第一性原理分析：AI 负载的四类正交 I/O 模型与原生 PVC 的六大缺口

AI 训推工作流对底层存储的物理诉求无法由单一存储介质满足：Conda 环境编译包含数十万个 4KB 随机读写小文件（要求极低元数据延迟的块设备），多机训练读取 TB 级语料并并发刷盘百 GB Checkpoint（要求多节点一致锁与数十 GB/s 聚合带宽的并行文件系统），而归档语料库则驻留在高容量低成本对象存储中。

针对规划清单中的核心问题——**“全闪存储管理直接复用 Kubernetes 原生 PVC 缺失哪些功能？”**——逐层推演得出以下六项基础设施缺口及 `modules/storage` 的补齐机制：

| 评估维度 | 直接向租户暴露原生 K8s PVC 的本质缺口 | `modules/storage` 的第一性原理补齐方案 |
| :--- | :--- | :--- |
| **1. 全局并行文件系统的多租户目录边界强制隔离** | Lustre / GPFS 全闪池通常以单一全局命名空间挂载；若允许租户直接创建引用底层 CSI 的 PVC，极易因配置不当越权挂载根路径或兄弟租户子目录 | 引入集群级 `SharedVolume` CR，由管理员统一收敛 `storageClassName`、`allowedWorkspaces` 准入列表与强制路径模板 `subPathTemplate: "tenants/{workspace}"`；纯函数 `storagepack.SharedMount` 在控制器侧强制重写容器 `SubPath`，租户无法突破自身目录树 |
| **2. 独占块存储的挂载归属可观测性与独立生命周期** | 原生 PVC 不记录业务层工作负载语义归属，删除 `DevBox` 时要么通过 `OwnerReference` 连带销毁实验数据盘，要么遗留状态不明的孤儿卷 | 引入 `CloudDisk` CR：在 `status.boundTo` 显式追踪当前挂载实例，并通过 `spec.deleteWithOwner` 显式解耦计算实例销毁与持久化块盘保留策略 |
| **3. 单向在线扩容安全守卫与 Resize 状态收敛** | 块文件系统（ext4/xfs）不支持在线缩容，用户误改小 PVC 容量会导致 APIServer 校验报错或控制器无限重试 | 控制器对比现存容量，仅当请求值严格大于当前值时下发扩容 Patch，对缩容请求立即阻断并在 `Conditions` 中给出确定性原因 |
| **4. 全闪带宽 / IOPS QoS 透传与并行条带策略对齐** | Checkpoint 大块顺序写与小文件随机读对全闪块 IOPS 上限及 Lustre Stripe Size/Count 参数要求截然不同，原生 PVC 缺乏高层声明入口 | 在 `SharedVolume` 与 `CloudDisk` 调谐层集中管理底层 CSI QoS 注解与目录条带初始化，避免工作负载感知存储厂商私有参数 |
| **5. 运行态一致性快照导出联动** | 对正在运行写操作的开发机直接打包文件系统可能读到半写状态文件 | 联动 Kubernetes CSI `VolumeSnapshot`，支持为全闪块盘秒级打只读写时复制（COW）快照卷供 `image-helper` 离线提取干净的 OCI 增量层 |
| **6. 跨模块解耦的确定性卷寻址契约** | 若 `devbox`、`train`、`infer` 各自耦合存储参数，更换底层 CSI 驱动将波及全部工作负载模块 | 建立全仓唯一映射函数 `storagepack.ClaimName(kind, name)` $\rightarrow$ `kp-{kind}-{name}`：工作负载模块仅按固定名称引用 PVC，实现算存模块编译期与运行期完全解耦 |

## 2. 专项调研与架构设计：对象存储挂载管理（`ObjectMount`）

海量冷热多模态语料与历史 Checkpoint 天然存放在对象存储（S3 / TOS / OSS / MinIO）中，而训练框架（PyTorch `Dataset`、`safetensors` 内存映射读取）依赖标准 POSIX 文件语义。

### 2.1 Kubernetes 对象存储 POSIX 投影方案对比评估

| 候选架构方案 | 数据面机制 | 元数据与随机访问特征 | 节点本地 NVMe 缓存共享 | 多租户安全边界 | 架构选型结论 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **方案 A：[JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/)（独立 Mount Pod 模式）** | CSI Node 组件在受控系统空间按引用计数管理 FUSE Mount Pod，通过绑定挂载向业务容器暴露标准 PVC | 独立元数据层支撑海量小文件毫秒级 `stat`/`readdir`，完整兼容 POSIX 原子重命名与 `mmap` | 同物理节点上的多个训练 Rank Pod 共享同一个 Mount Pod 的本地 NVMe 分块读缓存池，消除多 Epoch 重复拉取对象桶带宽 | **业务容器完全无特权**（无需 `SYS_ADMIN` 或设备直通） | **高性能训练读写推荐后端** |
| **方案 B：轻量无状态 S3 FUSE CSI（Mountpoint for S3 / Geesefs CSI）** | 直接将对象桶前缀映射为目录视图，无外部元数据存储依赖 | 大文件顺序流式吞吐高（适合 Parquet / WebDataset 顺序流式消费），随机覆写受限 | 支持节点本地目录页缓存 | 零外部数据库运维负担，适合直接对接存量外部对象桶 | **存量对象桶只读直挂标准后端** |
| **方案 C：业务 Pod 内置特权 FUSE Sidecar** | 每个工作负载 Pod 注入独立 FUSE 容器 | 缓存随单 Pod 销毁而失效，多卡多 Pod 重复缓存 | 无法跨 Pod 共享节点缓存 | **强制要求业务 Pod 开启特权或暴露宿主 FUSE 设备**，破坏多租户隔离防线 | **架构否决** |

### 2.2 `ObjectMount` 零密钥泄漏调谐链路

```mermaid
graph LR
    TenantSec["租户命名空间自有 Secret<br/>(AK / SK 凭据)"] -.仅传递引用, 控制面不拷贝明文.-> OM["ObjectMount CR<br/>(S3 / TOS / OSS / MinIO)"]
    OM --> Reconciler["ObjectMountReconciler"]
    Reconciler --> PV["派生 PV + PVC: kp-objectmount-{name}<br/>(endpoint / bucket / prefix / cacheSizeGiB)"]
    PV --> CSI["JuiceFS CSI / S3 FUSE Mount Pod<br/>(利用节点本地 NVMe 构建只读/写缓存)"]
    CSI --> Pod["DevBox / TrainJob / InferService<br/>(普通无特权容器挂载 /mnt/object)"]
```

- **核心安全不变式**：`ObjectMount.spec.credentialSecretRef` 引用的访问密钥始终驻留在租户自身命名空间内；控制器仅向 CSI `nodePublishSecretRef` 传递引用指针，绝不在平台级日志或系统命名空间复制明文密钥。

## 3. 四类存储原语契约汇总与物理去重机制

| CRD 资源 | 作用域 | 短名称 | 默认挂载点 | 派生 PVC 命名契约 | 物理访问模式与定位 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `SharedVolume` | Cluster | `sv` | `/mnt/shared` | `kp-sharedvolume-{name}` + 租户隔离 `SubPath` | `ReadWriteMany` 全闪并行存储：跨开发、训练、推理、RL 零拷贝数据总线 |
| `CloudDisk` | Namespaced | `disk` / `cd` | `/mnt/disk` | `kp-clouddisk-{name}` | `ReadWriteOnce` 全闪块存储：单实例高 IOPS 独占持久化工作盘 |
| `ObjectMount` | Namespaced | `om` / `objm` | `/mnt/object` | `kp-objectmount-{name}` | 对象存储 + 节点 NVMe 本地读缓存：PB 级语料 POSIX 透明访问 |
| `PublicData` | Cluster | `pd` | `/mnt/public` | `kp-publicdata-{name}` 或共享卷公共子路径 | `ReadOnlyMany` 集群级单副本物理去重底座：消除各租户重复下载存储相同开源基座模型与标准数据集 |

### 3.1 `PublicData` 物理去重同步机制（`storagepack.SyncPod`）

针对集群内数十个团队反复拉取同一份开源基座权重（如百 GB 级基础模型）造成的存储容量 $N$ 倍放大与外网出口拥塞，管理员可声明集群级 `PublicData` CR（支持 `hf-model`、`hf-dataset`、`webdataset`、`raw` 及 `syncCron` 定时增量同步）。`PublicDataReconciler` 在系统空间调度纯 CPU 同步 Pod `kp-sync-{name}` 将数据落盘至高性能并行存储的只读公共区，所有租户容器以内核级 `ReadOnly: true` 共享同一份物理副本。

### 3.2 流式文件传输代理（`kp-fileagent`）

为支持在不启动计算实例的情况下直接向 `SharedVolume` 读写代码与配置，租户命名空间可按需运行轻量无状态 `kp-fileagent`（监听 `:8080`，每 `30s` 动态探测新增共享卷，基于 `pkg/volumeio` 防路径穿越，并以 `application/x-tar` 流式传输任意大小目录树）。外部请求一律经由 Kubernetes APIServer Service Proxy 携带调用者 Impersonation 身份访问，零额外公网端口暴露。

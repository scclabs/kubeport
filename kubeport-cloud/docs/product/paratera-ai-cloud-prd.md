# 并行智算云（`ai.paratera.com`）AI 训推平台产品需求文档（PRD）

| 文档属性 | 内容 |
| :--- | :--- |
| **产品名称** | 并行智算云 · AI 训推平台（`https://ai.paratera.com` 顶栏一级产品模块） |
| **文档版本** | `v3.0.0`（信息架构与交互体验全面对齐**火山引擎机器学习平台 MLP**，并基于 KubePort Layer 1 源码逐项核验底层可交付边界） |
| **产品定位** | **并行科技云原生 AI 训推平台**：前台对标火山引擎机器学习平台（开发机 → 自定义任务 → 在线服务 → 资产与存储 → 资源组/队列）成熟控制台体验，底层 100% 诚实锚定 KubePort Layer 1 算力底座能力 |
| **视觉与交互风格** | 保留 `ai.paratera.com` 现网 `.para` 品牌资产（品牌蓝 `#004ea2`、浅蓝选中底色 `#eff3fb`、顶栏导航 + 固定浅色左侧分组菜单），引入火山 MLP 标准**列表 + 右侧滑出详情抽屉（概览/配置/实时日志/CRD YAML）+ 分步创建向导** |
| **底层技术架构** | Layer 3 并行智算云产品控制台（本文范围） $\rightarrow$ 无状态 REST API Server：`kp-apiserver` $\rightarrow$ 单集群自治算力底座（`charts/kp-cluster`） |
| **配套可交互演示** | [`docs/product/paratera-ai-cloud-demo.html`](./paratera-ai-cloud-demo.html)（含 15 个对齐视图、右侧详情抽屉、24 项「火山 MLP × Layer 1 能力对齐矩阵」与 100% 真实 L1 REST 请求追踪面板） |

---

## 1. 设计目标与工程诚实性原则

### 1.1 双重对齐策略：交互对标火山 MLP × 能力锚定 KubePort Layer 1

本次 `v3.0.0` 升级同时解决两个核心问题：
1. **体验与心智对齐火山引擎机器学习平台（Volcengine MLP）**：
   - 将原平铺菜单升级为火山 MLP 标准的六大能力分组：**工作台（概览）**、**开发与训练（开发机、自定义任务）**、**模型部署（在线服务与批量推理）**、**资产与数据（模型管理、数据集、镜像仓库、存储挂载）**、**资源组管理（资源组、资源队列）**、**系统治理（全局配置、火山对齐与 L1 矩阵）**；
   - 列表页支持点击实例名呼出**右侧滑出详情抽屉**（`概览信息` / `配置与挂载` / `实时日志 :logs` / `CRD YAML`），无需反复跳转页面；
   - 创建页采用**左表单 + 右侧实时资源汇总/费用预估 + Dry-Run CRD YAML 预览**的火山 MLP 标准向导。
2. **100% 工程诚实性（逐项对照 Layer 1 Go 源码核验）**：
   - 本次 PRD 与 Demo 均基于仓库真实代码（`apis/*/v1alpha1/types.go`、`pkg/kinds/kinds.go`、`apiserver/server/server.go`、`apiserver/kindapi.go`、`apiserver/files.go` 与 `modules/*/controller`）逐项核验；
   - 明确将所有产品特性划分为 **4 档底层支撑状态**，严禁虚构不存在的 Layer 1 API、HTTP 方法或控制器行为：

| 标记 | 含义 | 说明 |
| :--- | :--- | :--- |
| ✅ **L1 原生直供** | KubePort Layer 1 CRD 与控制器已完整实现 | 控制台可直接通过 `kp-apiserver` 标准 REST/Action 闭环交付 |
| 🔷 **L3 组合编排** | Layer 1 提供底层原子接口，由 Layer 3 业务层编排落地 | 例如计费/配额、回收站 7 天保护、队列默认关机注入、存储子目录 RO/RW 策略 |
| 🟡 **L1 Schema 预留** | CRD `types.go` 已定义字段，但控制器尚未 reconcile 生效 | 控制台在 UI 与 YAML 预览中诚实标注「L1 待落地」，不误导用户已生效 |
| 🔴 **L1 暂未提供** | 火山 MLP 具备但 Layer 1 尚无对应 CRD / 控制器能力 | 控制台提供只读能力占位与明确缺口说明，并纳入文末 L1 演进路线图 |

### 1.2 三层架构与工作空间 / 账号映射

```mermaid
graph TB
    subgraph L3["Layer 3：并行智算云 AI 训推平台（ai.paratera.com · 对齐火山 MLP 控制台）"]
        Console["火山 MLP 对齐控制台（#004ea2 顶栏 + 分组浅色侧栏 + 右侧详情抽屉）<br/>概览 · 开发机 · 自定义任务 · 在线服务 · 模型/数据集/镜像/存储 · 资源组/队列 · 全局配置"]
        L3Orch["Layer 3 产品编排层<br/>账单与子账号配额 · 7天回收站编排 · 队列级自动关机策略注入 · SharedVolume 子目录 RO/RW 策略"]
    end

    subgraph GW["API Server：kp-apiserver（无状态单集群）"]
        APISrv["标准 REST /v1/*（CRD 仅支持 GET / POST / DELETE + POST /v1/apply SSA）<br/>精确 :action 动词 · GET /v1/inventory · /api/v1/volumes/{vol}/fs/{ls|cat|put}"]
    end

    subgraph L1["Layer 1：单集群自治算力底座（charts/kp-cluster · 33 种已注册 CRD）"]
        Ops["Workspace · ResourcePool · InstanceType(isResourceSpec/referencePrice) · Queue(Kueue) · SSHKey<br/>DevBox · TrainJob(PodGroup) · TrainJobGroup · BenchmarkSuite · InferService(LWS/Cron)<br/>Model/Dataset · ClusterImage/ImageRegistry/ImageRepository/ImageBuild · SharedVolume/ObjectMount/CloudDisk/PublicData<br/>SSHGateway/SSHRoute/HTTPGateway/GatewayRoute/NetworkAccessPolicy · BillingRule/UsageRecord · RLJob/Sandbox*"]
    end

    Console --> L3Orch
    L3Orch -->|"REST /v1/* & /api/v1/volumes/*"| APISrv
    APISrv -->|"K8s API (Impersonation)"| Ops
```

---

## 2. 信息架构与视觉规范

### 2.1 视觉规范复用

沿用 `ai.paratera.com` 现网 `.para` 设计语言（Ant Design 风格），不做割裂式换皮：
- **顶部主导航栏**：品牌蓝 `#004ea2`（高 `56px`），左侧为并行智算云 Logo 与产品线切换，中部展示当前**集群上下文**（Standalone 集群 `cls-nx-01`）与 **Workspace 工作空间切换器**（映射 L1 `Workspace` CRD 与 RBAC 边界），右侧提供**账号角色切换（租户管理员 / 成员）**、费用/回收站快捷入口与 API 实时跟踪开关；
- **左侧分组菜单**：白底 `#ffffff`（宽 `224px`，固定视口高度不随主内容滚动），选中态文字 `#004ea2` + 浅蓝底 `#eff3fb`，底部常驻「火山 MLP × L1 对齐矩阵」入口；
- **右侧详情抽屉**：宽 `680px`，滑出展示任意开发机、训练任务、推理服务、资源组或队列的 `概览信息`、`配置与挂载`、`实时日志 (:logs)`、`CRD YAML`；
- **悬浮 L1 API 实时跟踪器**：每次前端交互自动记录真实的 HTTP Method、Exact API Path、L1/L3 层级标签与 Request Payload。

### 2.2 对齐火山 MLP 的控制台信息架构（IA）

```text
https://ai.paratera.com（并行智算云 · AI 训推平台 · 对齐火山引擎 MLP）
├── 顶部导航栏（#004ea2）
│   ├── 左侧：并行智算云 Logo | 集群 (cls-nx-01 · Standalone) | 工作空间切换器 (Workspace CRD)
│   └── 右侧：角色视角 (租户管理员 / 普通成员) | 费用中心 | 回收站 | L1 API 跟踪面板开关
└── 左侧分组菜单（固定视口高度）
    ├── 【工作台】
    │   └── 1. 概览（核心资源统计 · 火山 MLP 四步快捷流 · 离散可启动库存概览 · 工作空间配额）
    ├── 【开发与训练】
    │   ├── 2. 开发机（DevBox 列表 · 详情抽屉 · SSH/Jupyter 接入 · 跨池改配 · 快照转镜像 · 独立创建向导）
    │   └── 3. 自定义任务（单任务 TrainJob + 坏节点自动排除与整组重拉 | 超参实验组 TrainJobGroup | 基准压测 BenchmarkSuite）
    ├── 【模型部署】
    │   └── 4. 在线服务与推理（在线服务 InferService · LWS 多机推理 · 扩缩容/暂停/滚动升级 | 批量推理 [🔴 L1 缺口占位]）
    ├── 【资产与数据】
    │   ├── 5. 模型管理（公共/私有 Model & ModelVersion · 一键部署至在线服务）
    │   ├── 6. 数据集（Dataset & DatasetVersion · HF/S3/SharedVolume/OCI · 一键挂载至训练）
    │   ├── 7. 镜像仓库（预置镜像 ClusterImage 含 DaemonSet 预热 | 私有仓库 ImageRepository | 五模构建 ImageBuild）
    │   └── 8. 存储挂载（SharedVolume + L3 子目录 RO/RW + 免开机文件浏览 | ObjectMount GeeseFS | CloudDisk | PublicData）
    ├── 【资源组管理】
    │   ├── 9. 资源组（ResourcePool 列表 · 离散 Startable 库存 · 物理节点负载与 GPU 拓扑）
    │   └── 10. 资源队列（Kueue Queue 列表 · Nominal/BorrowLimit/抢占策略 · 队列级默认关机策略 [🔷 L3]）
    └── 【系统治理】
        ├── 11. 全局配置（工作空间与租户冻结 | SSH 公钥管理 | 计费账本与计量拉取 | L3 回收站）
        └── 12. 火山对齐与 L1 矩阵（24 项能力交互式筛选看板：L1 原生 / L3 编排 / Schema 预留 / L1 缺口）
```

---

## 3. 火山引擎 MLP × KubePort Layer 1 能力对齐与可行性矩阵（核心）

以下 **24 项** 均与 `docs/product/paratera-ai-cloud-demo.html` 中的 `ALIGN_MATRIX` 一一对应，并已与 KubePort Layer 1 源码核对完毕：

| 编号 | 模块 | 火山引擎 MLP 对标能力 | 支撑状态 | KubePort Layer 1 底层事实 / 实现约束与落地路径 |
| :--- | :--- | :--- | :--- | :--- |
| **A-01** | 开发机 | 交互式开发机生命周期（创建/关机停费保盘/开机） | ✅ **L1 原生直供** | `DevBox` CRD + `POST .../devboxes/{id}:stop\|:start`（底层 MergePatch `spec.suspend`），Overlay PVC 系统盘保留且支持单向扩容 |
| **A-02** | 开发机 | 跨规格/跨资源池无损改配（`CPU ↔ GPU` / 升降卡） | ✅ **L1 原生直供** | `POST .../devboxes/{id}:resize`；控制器自动等待旧节点 RWO `VolumeAttachment` 彻底卸载后再拉起新 Pod，系统盘零丢失 |
| **A-03** | 开发机 | 开发机镜像归档 / 容器内无特权构建 | ✅ **L1 原生直供** | `POST .../devboxes/{id}:commitImage` 生成 `Snapshot` 模式 `ImageBuild`；`spec.enableContainerBuild` 注入 Rootless BuildKit/nerdctl |
| **A-04** | 开发机 | 闲置自动关机 & 队列级默认关机规则 | 🔷 **L3 组合编排** | L1 `DevBox` 已支持 `spec.idleShutdownMinutes` 与可选 `spec.queue`（Kueue `LocalQueue` 配额记账），但按队列统一注入默认闲置关机策略仍由 L3 在创建时自动写入 `spec.idleShutdownMinutes` |
| **A-05** | 开发机 | SSH / WebIDE / 自定义端口公网接入 | 🟡 **L1 Schema 预留** | L1 `DevBox` 的 `extraPorts` 仅暴露 Pod/ClusterIP 端口，`spec.sshPublicKeys` 与 `status.accessURLs` 未自动生成公网 Ingress/SSHRoute；需依赖外部网关或 L1 补齐接入层 |
| **A-06** | 开发机 | 开发机直挂云盘（CloudDisk） | 🔴 **L1 暂未提供** | `modules/devbox` (`devboxpack`) **源码显式禁止 `cloudDisk` 挂载**（仅允许 `SharedVolume` / `ObjectMount` / `PublicData` / `PVC`），Demo 与向导中已诚实置灰并提示 |
| **A-07** | 自定义任务 | 单机/多机分布式训练（DDP / Torchrun / MPI / Ray） | ✅ **L1 原生直供** | `TrainJob` 提供多机**会合契约**（headless Service + 稳定主机名 + `MASTER_ADDR` / `WORLD_SIZE` / `RANK` 等环境变量），`torchrun` / DDP 直接可用；`framework`（DDP / Torchrun / MPI / Ray）目前是**标签**，不改变 Pod 形状，Ray head 与 MPI hostfile / sshd 由用户启动器自备，平台不编排。另有 Kueue `PodGroup` 成组准入（统一 `kube-scheduler` 单调度器混部）、IB/RoCE `rdma` 与 `checkpoint` 卷挂载 |
| **A-08** | 自定义任务 | 训练硬件故障自动剔除疑似坏节点并续训 | ✅ **L1 原生直供（范围见右）** | `TrainJob` 控制器实现 `maxRetries` 整组重拉 + `status.suspectedBadNodes` + `ExcludeNodesAffinity` 换机重调度；「疑似」的判据只有一次非抢占的 Worker 失败（不读 DCGM / Xid / ECC，见 A-22）。**平台负责重拉并带上同一个 `KP_CHECKPOINT_PATH`，从哪个 step 续训由训练代码读取 checkpoint 决定**；被抢占同样消耗一次 `maxRetries` |
| **A-09** | 自定义任务 | 批量超参网格搜索 & 集群基准阶梯压测 | ✅ **L1 原生直供** | `TrainJobGroup`（`Sequential`/`Parallel` 失败策略 + `spec.maxParallelism` 成员滑窗 + `spec.sweep` 笛卡尔积）与 `BenchmarkSuite`（`all-reduce`/`nccl-test`/`llama-pretrain`/`resnet`/`custom` 顺序阶梯）均已实现；`custom` 由调用方以 `spec.command`/`spec.args` 提供 argv 启动器（缺命令即 `Failed/MissingCommand`，与内建 pattern 混用即 `Failed/CommandNotAllowed`）。**注意**：内建 `all-reduce` / `nccl-test` 的多机步没有 `mpirun` 或 nccl-tests 非 MPI 多进程引导，其跨节点集合通信行为尚未在真实 GPU 上验证，需要确定性多机结果时请用 `custom` 自带启动器 |
| **A-10** | 自定义任务 | 交换机/机架拓扑感知调度（`MLP_RACK_TOPO_FILE`） | 🔴 **L1 暂未提供** | Layer 1 尚未集成网络拓扑感知插件（如 Volcano NetworkTopology / TAS），无法自动注入机架拓扑文件 |
| **A-11** | 自定义任务 | 托管 TensorBoard / 分布式 Hang 进程栈一键抓取 | 🔴 **L1 暂未提供** | **这一行的剩余缺口只剩托管 TensorBoard**（Layer 1 尚无 Sidecar/CRD）。Hang 进程栈抓取已提供：`POST .../trainjobs/{name}:dumpStacks` 一次调用并发采集全部 rank 的 `py-spy` 栈（有界并发 + 逐 rank 超时，部分 rank 取不到栈时仍返回 200）并按调用栈聚类分组，rank 级 `POST .../trainjobs/{name}:exec` 对单个 rank 执行任意命令；采样需要镜像自带 `py-spy`，缺失时逐 rank 报错说明而非静默换用其它工具 |
| **A-12** | 在线服务 | 单机与多机分布式大参数推理部署（LWS） | ✅ **L1 原生直供** | `InferService` CRD 原生支持单机 Deployment 与多机 `LeaderWorkerSet`（`distributed.workers/parallelism/TP/PP/rdma`） |
| **A-13** | 在线服务 | 手动扩缩容（含缩至 0）、优雅退出与滚动升级 | ✅ **L1 原生直供** | 支持 `POST .../inferservices/{id}:scale`（支持 `replicas=0`）、`:pause`/`:unpause`、`:rollout` 与 `RollingUpdate`（`maxUnavailable` / `drainSeconds`） |
| **A-14** | 在线服务 | 金丝雀按比例切流 / 弹性伸缩（HPA/KEDA）/ 定时启停 | 🟡 **L1 定时已实现 · 其余预留** | L1 `InferService` 控制器已内置 `Schedule` 5 段 Cron 定时缩零（`inferpack.ShouldScaleDown`）；`Canary` 双后端切流、`Autoscaling` 指标采集（除 `replicas==0` 恢复读 `minReplicas` 外）与 `ManualBatch` 仍为 `types.go` 预留字段 |
| **A-15** | 批量推理 | 离线批量推理任务（Batch Inference）与推理性能 Profiling | 🔴 **L1 暂未提供** | Layer 1 尚无 `BatchInferJob` CRD，也不具备在线服务 Profiling Timeline 采集能力 |
| **A-16** | 资产管理 | 模型版本管理与数据集管理（多源物化） | ✅ **L1 原生直供** | `Model`/`ModelVersion` 与 `Dataset`/`DatasetVersion`（`HF`/`S3`/`SharedVolume`/`OCI`）均已在 L1 控制器实现 |
| **A-17** | 镜像仓库 | 公共预置镜像（含预热）、私有库与五模无特权构建 | ✅ **L1 原生直供** | `ClusterImage`（`spec.warmup.enabled` 驱动 DaemonSet 预拉取）、`ImageRepository`（Harbor 项目/配额/Robot/PullSecret）、`ImageBuild`（5 种模式全实现）；注：`ImageRepository` 的 `retentionDays`/`public` 为 🟡 Schema 预留 |
| **A-18** | 存储挂载 | 高性能共享存储、对象存储挂载与免开机文件浏览 | ✅ **L1 原生直供** | `SharedVolume`、`ObjectMount`（GeeseFS Sidecar：S3/TOS/OSS/MinIO）、`CloudDisk`、`PublicData` 全实现；`kp-fileagent` 暴露 `/api/v1/volumes/{vol}/fs/{ls\|cat\|put}`（无 mkdir/delete/rename） |
| **A-19** | 存储挂载 | vePFS Fileset 风格子目录级只读/读写（RO/RW）授权 | 🔷 **L3 组合编排** | Layer 1 `SharedVolume` 为命名空间级整卷挂载；L3 维护子目录权限策略，在下发负载 Spec 时自动注入 `volumes[].subPath` + `readOnly` |
| **A-20** | 资源组管理 | 资源组隔离、实时离散可启动库存（`Startable`） | ✅ **L1 原生直供** | `ResourcePool`（`Dedicated`/`SharedDevBox`、`rdmaEnabled`、`reservedForWorkspaces`）+ `InstanceType` + `GET /v1/inventory` 聚合缓存实时返回离散库存 |
| **A-21** | 资源队列 | 资源队列配额、同 Cohort 弹性借用与抢占归还 | ✅ **L1 原生直供** | `Queue` CRD 原生映射 Kueue `ClusterQueue`/`LocalQueue`（`nominalQuota`、`borrowLimit`、`preemptionPolicy`）；注：`spec.priorityClass` 当前未写入 Kueue 投影（🟡 Schema 预留） |
| **A-22** | 资源组管理 | 疑似故障节点手动上报与整机隔离（NodeDoctor） | 🔴 **L1 暂未提供** | 除 `TrainJob` 任务级 `suspectedBadNodes` 规避外，Layer 1 尚未提供面向用户的集群级坏节点上报、健康检查巡检与一键 Cordon API |
| **A-23** | 系统治理 | 工作空间管理、4 级 RBAC、SSHKey 托管、Kueue Cohort 与保盘冻结 | ✅ **L1 原生直供** | 单一 `Workspace`（4 级 RBAC、可选 `spec.cohort`、`spec.externalLabels`、`pods=0` 保盘冻结）、命名空间级 `SSHKey`（`/v1/workspaces/{ws}/sshkeys` 自动合并至 Secret）全实现 |
| **A-24** | 系统治理 | 精确按秒计费账本、子账号消费配额与 7 天回收站 | 🔷 **L3 组合编排** | L1 提供不可篡改物理计量 Outbox（`GET /v1/workspaces/{ws}/meteringRecords` / `/v1/metering/records`）与 `:suspend`/`:unsuspend`；计价/配额/欠费风控由 L3 计费引擎完成；L1 `DELETE` 为立即销毁，7 天回收站由 L3 缓存 Manifest + 调 L1 `:stop`/`:scale(0)` 编排 |

---

## 4. 核心模块功能规格与 Layer 1 契约约束

### 4.1 概览（工作台）
- 展示当前 Workspace 下活跃开发机、运行/排队中自定义任务、在线推理服务与可用离散 GPU 库存（数据源：`GET /v1/inventory`）；
- 提供火山 MLP 标准的四步快捷工作流入口：**① 创建开发机调试 → ② 提交自定义训练 → ③ 注册模型资产 → ④ 部署在线服务**；
- 顶部提供 `Workspace` 工作空间与 `平台管理员 / 普通成员` 视角切换，严格校验 RBAC（普通成员仅查看及操作当前授权范围，无权修改集群级资源组、队列配额或触发工作空间级保盘冻结）。

### 4.2 开发机（DevBox）
- **列表与右侧详情抽屉**：按稳定实例 ID 索引操作（杜绝筛选态数组下标错位），点击实例名展开详情抽屉，查看连接命令、挂载卷清单、实时日志（`GET /v1/workspaces/{ws}/devboxes/{id}:logs`）与真实 CRD YAML；
- **全生命周期动作**：
  - 关机停费保盘 / 开机：`POST /v1/workspaces/{ws}/devboxes/{id}:stop` / `:start`；
  - 无损跨池改配：`POST /v1/workspaces/{ws}/devboxes/{id}:resize`；
  - 快照固化镜像：`POST /v1/workspaces/{ws}/devboxes/{id}:commitImage`（自动生成 `Snapshot` 模式 `ImageBuild`）；
- **显式标注的 Layer 1 约束**：
  - 创建向导中 `DevBox` 绑定 `resourcePool`（并可选绑定 `queue`），若勾选「继承队列默认闲置关机策略」，由 L3 自动换算写入 `spec.idleShutdownMinutes`；
  - 挂载面板明确禁止选择 `CloudDisk`（与 `devboxpack` 控制器约束保持一致）；
  - 自定义端口（`extraPorts`）明确标注当前仅开放集群内端口，公网 HTTPS/SSH 路由需接入网关支持（🟡 Schema 预留）。

### 4.3 自定义任务（TrainJob / TrainJobGroup / BenchmarkSuite）
- **单任务（`TrainJob`）**：`framework` 可选 `PyTorch DDP`、`Torchrun`、`MPI`、`Ray`，但它是标签，真正的启动方式由 `command` / `args` 决定（`torchrun` 直接可用；Ray head、MPI hostfile / sshd 需用户自备）；支持绑定 `resourcePool` + `queue`、开启 IB/RoCE `rdma`、配置 `checkpoint` 与 `maxRetries`；内置「模拟硬件故障自愈」演示按钮，还原 L1 控制器写入 `status.suspectedBadNodes` 并通过 `ExcludeNodesAffinity` 自动整组重启的真实行为（续训由训练代码读取 checkpoint 完成）；
- **超参实验组（`TrainJobGroup`）**：支持 `Sequential` / `Parallel` 失败策略、`spec.maxParallelism` 成员滑窗并发与 `spec.sweep` 笛卡尔积展开；
- **集群压测（`BenchmarkSuite`）**：支持 `all-reduce`、`nccl-test`、`llama-pretrain`、`resnet`、`custom` 顺序递增阶梯压测（诚实标注不支持自动二分查找 `:bisect`）；`custom` 的启动器由调用方提供（`spec.command`/`spec.args`，argv 形式、不经 shell），套件在创建任何子作业之前就校验并在缺失/错配时置 `Failed`，因此「跑完全程却什么都没测」不会被报成成功；
- **已补齐的能力**：Hang 进程栈一键采集已提供（`POST .../trainjobs/{name}:dumpStacks` 并发采集 + 聚类，rank 级 `:exec` 单 rank 执行命令）；
- **缺口透明提示**：交换机拓扑感知（`MLP_RACK_TOPO_FILE`）与托管 TensorBoard 仍标注 🔴 L1 暂未提供，避免虚假承诺。

### 4.4 在线服务与批量推理（InferService）
- **在线服务（`InferService`）**：支持单机多卡与跨机 `LeaderWorkerSet`（配置 `workers` / `TP` / `PP` / `rdma`）；支持手动扩缩容至 `0`（`:scale`）、发布门控暂停/恢复（`:pause`/`:unpause`）、滚动升级（`:rollout`，支持 `maxUnavailable` 与优雅退出 `drainSeconds`）；
- **Schema 预留提示**：创建向导与升级弹窗中，金丝雀按比例切流（`canaryTrafficPercent`）、HPA/KEDA 自动弹性伸缩与定时缩容明确标注为 🟡 **L1 Schema 预留（控制器待落地）**，实际下发仅启用已生效的 `RollingUpdate`；
- **批量推理页签**：展示火山 MLP 对标的离线批量推理入口，明确标注 🔴 **L1 暂未提供（规划 `BatchInferJob` CRD）**。

### 4.5 资产与数据（模型 / 数据集 / 镜像仓库 / 存储挂载）
- **模型管理 & 数据集**：对接 `Model`/`ModelVersion` 与 `Dataset`/`DatasetVersion`（`HF`/`S3`/`SharedVolume`/`OCI`），提供「一键部署至在线服务」「一键挂载至训练任务」快捷串联；
- **镜像仓库**：分 3 个页签管理 `ClusterImage`（通过 `POST /v1/apply` 更新 `spec.warmup.enabled` 触发节点 DaemonSet 预热）、`ImageRepository`（Harbor 私有项目与配额；标注 `retentionDays`/`public` 为 🟡 Schema 预留）与 `ImageBuild`（完整支持 `BuildKit`/`Snapshot`/`Import`/`Commit`/`BaseImageScript` 5 种模式及 `:logs` 日志查看）；
- **存储挂载**：
  - `SharedVolume`：支持通过 `kp-fileagent` 真实接口执行免开机文件浏览与传输（`GET /api/v1/volumes/{vol}/fs/ls`、`GET .../fs/cat`、`PUT .../fs/put`，诚实说明暂不支持在线新建目录/删除/重命名），并通过 L3 编排提供类似火山 vePFS Fileset 的子目录 RO/RW 权限分配；
  - `ObjectMount`（GeeseFS Sidecar：S3/TOS/OSS/MinIO）、`CloudDisk`（独立云盘，仅供非 DevBox 负载）、`PublicData`（集群只读公共数据）全量纳管。

### 4.6 资源组与资源队列（ResourcePool / Queue）
- **资源组（`ResourcePool`）**：区分 `Dedicated` / `SharedDevBox`，展示 `GET /v1/inventory` 实时离散可启动库存（`Startable`），支持通过 `POST /v1/apply` 更新 `spec.reservedForWorkspaces`；提供物理节点负载与 GPU 拓扑子页签，并诚实标注集群级疑似故障节点人工上报/一键 Cordon（`NodeDoctor`）为 🔴 L1 暂未提供；
- **资源队列（`Queue`）**：映射 Kueue `ClusterQueue`/`LocalQueue`，支持新建、通过 `POST /v1/apply` 修改 `nominalQuota`、`borrowLimit`、`preemptionPolicy` 与删除空载队列；同时提供 L3 编排的「队列默认开发机闲置关机策略」配置。

### 4.7 全局配置（Workspace / SSHKey / 计费账本 / L3 回收站）
- **工作空间与保盘冻结**：支持工作空间级 `:suspend`/`:unsuspend`（`pods=0` 保留全部存储）；
- **SSH 公钥管理**：严格调用命名空间级路由 `POST/DELETE /v1/workspaces/{ws}/sshkeys`（非集群级 `/v1/sshKeys`），由 L1 自动汇总至 `kubeport-ssh-authorized-keys` Secret；
- **计费与风控（🔷 L3 编排）**：演示通过 `GET /v1/workspaces/{ws}/meteringRecords`（或 `GET /v1/metering/records`）游标拉取 L1 纯物理用量切片并在 L3 完成按秒计价、子账号配额核销、欠费触发 `POST /v1/workspaces/{ws}:suspend` 止损及充值触发 `:unsuspend` 解冻闭环；
- **回收站（🔷 L3 编排）**：因为 L1 `DELETE` 为不可逆立即销毁，L3 回收站对 DevBox/InferService 软删除时底层分别调用 `:stop` / `:scale(0)` 立即停费，同时在 L3 缓存 Manifest 7 天，支持原位恢复（`:start` / `:scale(1)`）或彻底销毁（`DELETE`）。

---

## 5. 经核验的 Layer 1 `kp-apiserver` 接口契约规范

> 基于仓库 `apiserver/server/server.go`、`apiserver/kindapi.go`、`apiserver/files.go` 与 `apiserver/routes.go` 逐行核验，Layer 3 后端与前端必须严格遵守以下约束：

1. **HTTP 动词硬约束**：
   - 资源集合路由 `/v1/{kind}` 与 `/v1/workspaces/{ws}/{kind}` **仅支持 `GET`、`POST`（创建或 `:action`）、`DELETE`**；
   - **禁止使用 `PATCH` 或 `PUT`** 更新 CRD；所有增量修改（如修改 Queue 配额、更新 `ClusterImage.spec.warmup.enabled`、绑定 `ResourcePool.spec.reservedForWorkspaces`）统一通过 **`POST /v1/apply`**（Server-Side Apply）提交；
2. **精确 `:action` 动词清单（`apiserver/kindapi.go`）**：
   - 生命周期与控制：`:stop`、`:suspend`、`:freeze`、`:start`、`:resume`、`:unsuspend`、`:unfreeze`、`:pause`、`:unpause`；
   - 弹性与变更：`:scale`、`:rollout`、`:resize`、`:release`、`:enable`、`:disable`、`:commitImage`（仅 `DevBox`）；
   - 只读与交互：`:logs`（所有负载及 `ImageBuild`）、`TrainJob` 的 `:exec`（进指定 rank 执行一条命令，请求体 `{"command":[...],"rank":N}`，无 TTY/stdin），以及 `SandboxClaim` 专属的 `:exec` / `:upload` / `:download`；
3. **关键非集合专用路由**：
   - 实时离散库存：`GET /v1/inventory`（集群概览：`GET /v1/overview`）；
   - 免开机卷文件代理（注意前缀为 `/api/v1` 而非 `/v1`）：`GET /api/v1/volumes/{volume}/fs/ls`、`GET /api/v1/volumes/{volume}/fs/cat`、`PUT|POST /api/v1/volumes/{volume}/fs/put`；
   - 命名空间级 SSH 公钥：`GET/POST/DELETE /v1/workspaces/{ws}/sshkeys`；
   - 物理计量切片拉取：`GET /v1/metering/records`、`GET /v1/workspaces/{ws}/meteringRecords`。

```mermaid
sequenceDiagram
    participant U as 控制台用户 (ai.paratera.com)
    participant L3 as Layer 3 业务与计费层
    participant API as kp-apiserver
    participant L1 as Layer 1 算力集群 (kp-cluster)

    U->>L3: 1. 通过向导创建 DevBox / TrainJob / InferService
    L3->>L3: 注入队列默认闲置关机策略 + SharedVolume 子目录 subPath/readOnly + externalLabels
    L3->>API: POST /v1/workspaces/{ws}/{kind} (或 POST /v1/apply?dryRun=true 预览)
    API->>L1: 创建/Apply 对应 CRD
    L1-->>API: Reconcile 就绪 (Kueue/LWS/kube-scheduler)
    API-->>L3: 201 Created + Status

    U->>L3: 2. 修改 Queue 配额 / 开启 ClusterImage 预热
    L3->>API: POST /v1/apply (Server-Side Apply · 严禁 PATCH)
    API->>L1: SSA Patch CRD Spec

    U->>L3: 3. 免开机浏览或上传 SharedVolume 文件
    L3->>API: GET /api/v1/volumes/{vol}/fs/ls | PUT /api/v1/volumes/{vol}/fs/put
    API->>L1: Service Proxy 转发至工作空间内 kp-fileagent:8080

    loop 每 5 分钟增量计费与欠费风控
        L3->>API: GET /v1/workspaces/{ws}/meteringRecords?page_size=50
        API-->>L3: 不可篡改物理计量切片 (UsageRecord)
        L3->>L3: 计价扣款与子账号配额核销
    end
    opt 欠费超宽限期
        L3->>API: POST /v1/workspaces/{ws}:suspend
        API->>L1: 冻结 Workspace (ResourceQuota pods=0，保留存储)
    end
```

---

## 6. Layer 1 缺口补齐与双层演进路线图

为使并行智算云 AI 训推平台在体验上全面追平火山引擎 MLP，将已识别的 🟡 Schema 预留与 🔴 L1 缺口按业务价值排期如下：

| 优先级 | 目标模块 | 待补齐底层能力 | 所属层级 | 预期交付价值 |
| :--- | :--- | :--- | :--- | :--- |
| **P0** | 在线服务 | 落地 `InferService` 的 `Canary` 双 Service 权重切流、`Autoscaling`（HPA/KEDA）与 `Schedule` 定时启停控制器 | **Layer 1** (`modules/infer`) | 激活已有 CRD Schema，打通推理灰度发布与潮汐降本闭环 |
| **P0** | 开发机 | 实现 `DevBox` 公网/网关自动路由回填（`status.accessURLs` 覆盖 WebIDE/SSH/extraPorts）与按需开放 `CloudDisk` 挂载 | **Layer 1** (`modules/devbox`) | 消除开发机远程接入与个人块盘挂载的最后一公里断点 |
| **P1** | 自定义任务 | 引入交换机/机架网络拓扑感知调度（注入 `MLP_RACK_TOPO_FILE`）与分布式 Hang 进程栈一键抓取（`:dumpStacks`） | **Layer 1** (`modules/train` + `apiserver`) | 显著提升千卡级大模型训练通信带宽与排障效率；其中 `:dumpStacks` 已随当前 `kp-apiserver` 落地（见 A-11），拓扑感知调度仍待提供 |
| **P1** | 资源组管理 | 新增集群级 `NodeDoctor` 疑似故障节点上报、健康巡检与一键 Cordon/Uncordon API | **Layer 1** (`modules/workspace` + `apiserver`) | 从单任务级坏节点规避升级为集群级主动容错治理 |
| **P1** | 镜像与队列 | 将 `ImageRepository.spec.retentionDays`/`public` 同步至 Harbor API；将 `Queue.spec.priorityClass` 投影至 Kueue `ClusterQueue` | **Layer 1** (`modules/image`, `modules/workspace`) | 闭合已有 Schema 与底层控制器的最后差异 |
| **P2** | 批量推理与可观测 | 新增 `BatchInferJob` 离线批量推理 CRD、托管 TensorBoard 组件与在线服务 Profiling Timeline；扩展 `kp-fileagent` 支持 `mkdir`/`rm`/`mv` | **Layer 1** + **Layer 3** | 完整对齐火山引擎 MLP 全链路高级特性 |

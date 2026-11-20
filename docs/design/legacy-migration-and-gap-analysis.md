# 前身子项目导入映射与模块设计缺口补齐总表

本文档对照合仓前的子项目矩阵规划清单，系统盘点各历史独立代码库向 `kubeport` 模块化单仓的导入映射关系、当前实现成熟度评估，以及基于基础设施第一性原理针对原先“待研究 / 待调研 / 待设计统一接口 / 需要重新设计”模块的架构补齐结论。

## 1. 架构合仓背景与第一性原理边界

在进入 `kubeport` 单仓前，租户、开发机、训练、推理、存储、镜像、网关与计量分散在多个独立子项目中（使用 `*.wutz.dev` / `*.wutz.io` API 组）。多仓演进在共享“租户隔离边界—物理拓扑池—算力规格向量—存储卷声明—镜像凭据—用量时间窗”底层模型时，容易产生跨版本依赖滞后与标签契约分裂。

合仓后的 `kubeport` 从分布式系统与云原生基础设施的**第一性原理**出发，确立四条核心架构边界：

1. **核心交付物是自治的 Kubernetes Operator 套件**：`apis/`（独立零控制器依赖 Go 子模块）与 `modules/*`（打包为 `kp-operator-core`、`kp-operator-workload` 或 `kp-all-in-one`）构成 100% 断网自治的算力集群控制面，通过标准 Kubernetes CRD（`{module}.scclabs.dev/v1alpha1`）提供给其他研发与平台团队直接集成复用，**不依赖中心 `kp-hub` 即可完整运行**。
2. **基础设施机制（Mechanism）与商业产品策略（Policy）严格剥离**：底层 Operator 只负责确定性的物理资源编排、拓扑亲和调度、算存状态解耦与客观物理资源消耗计量；**绝不内置任何产品侧商业逻辑**（如免费功能、赠送额度、套餐阶梯折扣、账期宽限期或欠费停机策略），将定价、配额发放与商业运营完全留给上层业务系统定义。
3. **Hub 与客户端定位为独立部署与演示层**：`hub/`（`kp-hub` + `kp-cluster-agent`）、`web/` 控制台与 `cli/`（`kpctl` + MCP Server）完全构建在核心 CRD 契约之上，仅通过标准 Kubernetes API 与 User Impersonation 机制访问各集群，服务于开箱即用的独立全栈部署或端到端功能演示。
4. **主干交付与实验前瞻演进分层**：当前核心生产交付聚焦**开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务**；**强化学习（`rl`）与安全沙箱（`sandbox`）**作为实验性（Experimental）功能完成提前架构设计与原型建模，支持在 Helm 部署时按需独立裁剪。

## 2. 前身子项目导入映射与设计补齐全景矩阵

下表逐项对应合仓前规划清单中的五大领域（租户、计算、存储、网络、计量）及两项实验性前瞻模块：

| 领域分类 | 原规划子项与前身子项目 | 合仓前状态评估 | KubePort 对应模块与 API Group | 当前代码状态 | 第一性原理重构与缺失补齐说明 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **租户** | 工作空间（`wutz/workspace`：网络隔离、实例规格、资源池化、资源配额、资源队列） | 已实现核心包（[instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype)、[kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf)、[harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor)），剥离 Harbor 包后迁入 | `modules/workspace`<br>`workspace.scclabs.dev/v1alpha1` | 核心控制器与 envtest 已就绪；**租户间网络隔离策略渲染待补齐控制器落地** | 详见 [租户工作空间设计](./workspace.md)：导入物理节点离散槽位可启动数算法与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 队列映射，剥离商业套餐绑定，**补齐基于 [Cilium](https://docs.cilium.io/en/stable/) / NetworkPolicy 的零信任东西向隔离设计** |
| **计算（核心）** | 开发机（`wutz/devpilot`） | 初步完备，待深度测试验证 | `modules/devbox`<br>`devbox.scclabs.dev/v1alpha1` | `DevBox` 与 `AICoder` 控制器已实现并通过 E2E 闭环 | 详见 [开发机与轻量工作台设计](./devbox.md)：基于“算存解耦”原语构建持久化 `upper/` 系统盘、挂起释放算力、0-GPU 纯 CPU 改配与纯 CPU 辅助工作台 `AICoder`，**补齐 cgroup v2 `CPUSet` 拓扑透传与三层测试验证矩阵** |
| **计算（核心）** | 训练任务（`wutz/trainpilot`） | 初步实现，待深度测试验证 | `modules/train`<br>`train.scclabs.dev/v1alpha1` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` 已实现 | 详见 [分布式训练与压测设计](./train.md)：基于确定性 Rank Pod + DNS Rendezvous 与 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 原子成组调度，**补齐交换机拓扑亲和、硬件故障隔离续训、原地排障与千卡阶梯压测矩阵** |
| **计算（核心）** | 推理服务（`wutz/inferpilot`） | 初步设计，待完善设计简化依赖 | `modules/infer`<br>`infer.scclabs.dev/v1alpha1` | `InferService` 已实现（零强依赖外部网格，可选对接 LWS） | 详见 [推理服务设计](./infer.md)：针对高冷启动代价与跨机显存分片约束**大幅简化外部依赖**（原生有序 Pod + 可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) + 可选 [llm-d](https://llm-d.ai/docs/architecture)），支持零副本释放算力与灰度发布 |
| **存储（配套）** | 全闪存储管理（复用 PVC） | **待研究是否缺失功能** | `modules/storage`<br>`storage.scclabs.dev/v1alpha1` | `SharedVolume`、`CloudDisk`、`PublicData` 已实现 | 详见 [存储管理设计](./storage.md)：**从存储 I/O 拓扑与多租户安全边界出发，补齐裸用原生 PVC 的六大能力缺口分析与增强设计** |
| **存储（配套）** | 对象存储挂载管理 | **待调研** | `modules/storage`<br>`storage.scclabs.dev/v1alpha1` | `ObjectMount` CRD 与挂载契约已定义，CSI 动态编排待落地 | 详见 [存储管理设计](./storage.md)：**专项补齐 S3 / TOS / OSS 对象存储 POSIX 投影调研与 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 节点本地 NVMe 读缓存架构设计** |
| **存储（配套）** | 文件管理器（`wutz/fileserver`） | 初步实现 | `cmd/kp-fileagent` + `modules/gateway` | `kp-fileagent` Tar 流式代理与自动卷发现已实现 | 详见 [网络与对外服务网关设计](./gateway-and-network.md)：重构为租户内无公网暴露的 `kp-fileagent` 服务，复用 Kubernetes APIServer Service Proxy 与本地 RBAC |
| **存储（配套）** | 镜像管理与构建（基于 [Harbor](https://goharbor.io/)，原 `imagedock` / `wutz/imagebuild`） | **待设计统一接口** | `modules/image` + `cmd/image-helper`<br>`image.scclabs.dev/v1alpha1` | 四类 CRD 与 `BuildKit`/`Snapshot`/`Import`/`Commit` 四模式已实现 | 详见 [镜像船坞与构建设计](./image.md)：导入 [imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) 与 Harbor 客户端，统一四模 `ImageBuild` 接口、免运行时特权套接字快照导出、声明式物理配额与 OCI 引用计数回收 |
| **存储（配套）** | 模型管理（`wutz/modeldock`）+ 数据集管理 | 模型初步实现；**数据集管理待调研** | `modules/catalog`<br>`catalog.scclabs.dev/v1alpha1` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` 已实现 | 详见 [模型与数据集目录设计](./catalog.md)：基于“不可变版本快照 + 离卡异步物化”同构原语，整合模型管理并**补齐多阶段训练数据集版本化、校验和去重与只读挂载设计** |
| **网络（配套）** | HTTP 对外服务（Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/)） | **缺失独立设计文档** | `modules/gateway` + `modules/infer` + `modules/devbox` | `SSHRoute` 已预留七层协议枚举，待对接标准 `HTTPRoute`/`Ingress` 渲染 | 详见 [网络与对外服务网关设计](./gateway-and-network.md)：**专项补齐七层南北向路由双栈架构设计**（统一收敛推理 API、权重分流与开发机调试端口暴露） |
| **网络（配套）** | SSH 对外服务（`wutz/sshgateway`） | 初步实现 | `modules/gateway`<br>`gateway.scclabs.dev/v1alpha1` | `SSHGateway` 与 `SSHRoute` 控制器及确定性端口分配已实现 | 详见 [网络与对外服务网关设计](./gateway-and-network.md)：导入原 [sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway) 基于 `sshpiperd` 用户名路由与端口池双模式设计，支持 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) |
| **计量（配套）** | 计量系统（`wutz/kubemeter`） | **需要重新设计** | `modules/metering`<br>`metering.scclabs.dev/v1alpha1` | 全新无状态整点时间窗 `Collector` 与可选单价核算已实现 | 详见 [资源计量模块重新设计](./metering.md)：**回归物理资源时间积分第一性原理**，零监控栈依赖、UTC 整点窗口幂等封存，剥离免费额度/商业套餐等产品侧计费逻辑 |
| **实验前瞻** | 后训练强化学习（新增） | **提前架构设计（实验性）** | `modules/rl`<br>`rl.scclabs.dev/v1alpha1` | 实验版 `RLJob` 三角色池编排已落地首版原型 | 详见 [实验性功能：强化学习架构设计](./experimental-rl.md)：基于计算访存特征解耦 Rollout（解码访存密集）、Environment（不可信 CPU 沙箱）与 Trainer（RDMA 算力密集）三角色池与权重热同步 |
| **实验前瞻** | 高密度安全沙箱（新增） | **提前架构设计（实验性）** | `modules/sandbox`<br>`sandbox.scclabs.dev/v1alpha1` | 实验版 `SandboxPool` / `Sandbox` / `SandboxClaim` 已落地首版原型 | 详见 [实验性功能：安全沙箱架构设计](./experimental-sandbox.md)：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 常驻热池、CAS 无锁并发绑定与销毁式零残留隔离 |
| **独立演示层** | 多集群聚合网关与客户端（新增） | 支撑独立部署与演示 | `hub/` + `cli/` + `web/`<br>`cluster.scclabs.dev/v1alpha1` | `kp-hub`、`kp-cluster-agent`、`kpctl`（含 MCP）与 React 控制台已实现 | 详见 [多集群 Hub 与客户端设计](./hub-and-clients.md)：保持与核心 Operator 零业务耦合，提供 Direct / mTLS Tunnel 双模接入与 Human + Agent 双原生交互 |

## 3. 历史遗留标签平滑迁移机制

原独立子项目在工作负载对象上使用 `workspace.wutz.io/*` 前缀标签，`kubeport` 统一收敛至 `*.scclabs.dev` 域名前缀（定义于 `apis/wellknown/labels.go`）：

| 原仓库遗留标签（只读兼容） | KubePort 标准标签（读写契约） | 用途说明 |
| :--- | :--- | :--- |
| `workspace.wutz.io/name` | `workspace.scclabs.dev/name` | 标识资源归属的租户主命名空间 |
| `workspace.wutz.io/resource-pool` | `workspace.scclabs.dev/resource-pool` | 标识调度的目标物理资源池 |
| `workspace.wutz.io/instance-type` | `workspace.scclabs.dev/instance-type` | 标识所选离散硬件规格向量 |
| 无统一标签 | `kubeport.scclabs.dev/workload-kind` | 统一区分 `devbox` / `aicoder` / `train` / `infer` / `rl` / `sandbox` / `imagebuild` 供计量采集与聚合索引 |

存量集群升级时，控制器读取路径向后兼容 `LabelLegacy*` 常量，运维人员可执行仓库内置幂等脚本 `hack/migrate-from-legacy.sh`（默认 Dry-Run 扫描，传入 `--apply` 执行单次 Merge Patch 补齐新标签且保留旧标签）。

## 4. 关键工程缺口收敛路线（当前代码 vs 目标完备态）

1. **租户间默认零信任网络策略自动物化（`modules/workspace`）**：在 `WorkspaceReconciler` 中补齐默认拒绝跨租户东西向流量的 `NetworkPolicy` / `CiliumNetworkPolicy` 渲染逻辑（规范见 [租户工作空间设计](./workspace.md)）。
2. **单集群本地可启动槽位状态回填（`modules/workspace`）**：将原 [instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 的离散槽位计算结果同步回写至集群本地 `ResourcePool.status` 或 `InstanceType.status`，使不部署 `kp-hub` 的纯 Operator 集成方也能直接从 Kubernetes API 读取各规格真实可启动库存。
3. **对象存储 CSI 静态 PV/PVC 自动派生（`modules/storage`）**：在 `ObjectMountReconciler` 中落地对接 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 或 S3 FUSE CSI 的 `kp-objectmount-{name}` 卷创建闭环。
4. **七层 Gateway API / Ingress 自动派生（`modules/gateway` & `modules/infer`）**：补齐可选的 [`HTTPRoute`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/) 与 `Ingress` 调谐器，打通南北向路由与金丝雀流量权重联动。
5. **推理定时伸缩 Cron 表达式求值（`modules/infer`）**：替换当前 `inferpack.ShouldScaleDown` 占位实现，引入标准 5 字段 Cron 时间窗判定逻辑。

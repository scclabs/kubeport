# 前身子项目导入映射与模块设计缺口补齐总表

本文档对照合仓前的子项目矩阵规划清单，系统盘点各历史独立仓库向 `kubeport`（`github.com/scclabs/kubeport`）模块化单仓的导入映射关系、当前实现成熟度评估，以及针对原先“待研究 / 待调研 / 待设计统一接口 / 需要重新设计”模块的架构补齐结论。

## 1. 架构合仓背景与核心定位约束

在进入 `kubeport` 单仓前，平台的租户、开发机、训练、推理、存储、镜像、网关与计量分散在多个独立代码库（使用 `*.wutz.dev` / `*.wutz.io` API 组）。多仓模式在共享“租户—资源池—实例规格—存储卷—镜像凭据—计量标签”领域模型时产生了跨版本依赖滞后与契约漂移问题。

合仓后的 `kubeport` 遵循[算力牛 AIStudio](https://docs.neogpu.com/ai-studio/) 的核心产品工作流，并确立了两条架构基线：

1. **核心交付物是 Kubernetes Operator 套件**：`apis/`（独立零依赖 Go Module `github.com/scclabs/kubeport/apis`）与 `modules/*`（打包为 `kp-operator-core`、`kp-operator-workload` 或 `kp-all-in-one`）构成完全自治的集群控制面，通过标准 Kubernetes CRD（`{module}.scclabs.dev/v1alpha1`）直接提供给其他业务平台或基础设施团队集成使用，**不依赖 `kp-hub` 即可完整运行**。
2. **Hub 与客户端作为独立部署与演示参考层**：`hub/`（`kp-hub` + `kp-cluster-agent`）、`web/` 控制台与 `cli/`（`kpctl` + MCP Server）构建在核心 CRD 契约之上，仅通过标准 Kubernetes API 与 [Kubernetes User Impersonation](https://kubernetes.io/docs/reference/access-authn-authz/authentication/) 访问各集群，专门服务于开箱即用的独立全栈部署、多集群聚合管理或产品功能演示。
3. **主干交付与实验前瞻分层**：当前生产交付聚焦**开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务**；**强化学习（`rl`）与安全沙箱（`sandbox`）**定位为实验性（Experimental / Alpha）功能，已完成提前架构设计与首版 CRD/控制器建模，支持在集群部署时按需开关。

## 2. 前身子项目导入映射与设计补齐全景矩阵

下表逐项对应合仓前规划清单中的五大领域（租户、计算、存储、网络、计量）及两项实验性前瞻模块：

| 领域分类 | 原规划子项与原仓库来源 | 合仓前状态评估 | KubePort 对应模块与 API Group | 当前代码状态 | 设计文档导入与缺失补齐说明 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **租户** | 工作空间（[wutz/workspace](https://github.com/wutz/workspace)：网络隔离、实例规格、资源池化、资源配额、资源队列） | 已实现核心包（[instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype)、[kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf)、[harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor)），剥离 Harbor 包后迁入 | `modules/workspace`<br>`workspace.scclabs.dev/v1alpha1` | 核心控制器与 envtest 已就绪；**租户间网络隔离策略渲染待补齐控制器落地** | 详见 [租户工作空间设计](./workspace.md)：导入实例规格可启动数纯函数与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 队列映射，**补齐基于 Cilium / NetworkPolicy 的租户网络隔离详细设计** |
| **计算（核心）** | 开发机（[wutz/devpilot](https://github.com/wutz/devpilot)） | 初步完备，待深度测试验证 | `modules/devbox`<br>`devbox.scclabs.dev/v1alpha1` | `DevBox` 与 `AICoder` 控制器已实现并通过 E2E 闭环 | 详见 [开发机与 AICoder 设计](./devbox.md)：导入持久化 `upper/` 系统盘、0 卡改配、闲时关机设计，**补齐 CPUSET 透传、共享池显存保护及深度测试验证矩阵** |
| **计算（核心）** | 训练任务（[wutz/trainpilot](https://github.com/wutz/trainpilot)） | 初步实现，待深度测试验证 | `modules/train`<br>`train.scclabs.dev/v1alpha1` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` 已实现 | 详见 [分布式训练与压测设计](./train.md)：导入 DDP/MPI/Ray Rendezvous 与 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度，**补齐交换机拓扑感知、容错自愈、原地 Worker 调试与千卡压测验证矩阵** |
| **计算（核心）** | 推理服务（[wutz/inferpilot](https://github.com/wutz/inferpilot)） | 初步设计，待完善设计简化依赖 | `modules/infer`<br>`infer.scclabs.dev/v1alpha1` | `InferService` 已实现（零强依赖外部网格，可选对接 LWS） | 详见 [推理服务设计](./infer.md)：**完成依赖大幅简化方案**（去重型服务网格强耦合，采用原生有序 Pod + 可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) + 可选 [llm-d](https://llm-d.ai/docs/architecture)），补齐手动分批升级与定时缩至 0 设计 |
| **存储（配套）** | 全闪存储管理（复用 PVC） | **待研究是否缺失功能** | `modules/storage`<br>`storage.scclabs.dev/v1alpha1` | `SharedVolume`、`CloudDisk`、`PublicData` 已实现 | 详见 [存储管理设计](./storage.md)：**专项补齐“直接复用原生 PVC 的六大能力缺口分析与增强设计”**（在线扩容、IOPS QoS、快照克隆、`SubPathTemplate` 租户目录隔离、跨组件挂载命名契约） |
| **存储（配套）** | 对象存储挂载管理 | **待调研** | `modules/storage`<br>`storage.scclabs.dev/v1alpha1` | `ObjectMount` CRD 与环境变量契约已定义，FUSE 编排待深化 | 详见 [存储管理设计](./storage.md)：**专项补齐 S3 / TOS / OSS 对象存储挂载选型调研与 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) / FUSE 本地 NVMe 缓存架构设计** |
| **存储（配套）** | 文件管理器（[wutz/fileserver](https://github.com/wutz/fileserver)） | 初步实现 | `cmd/kp-fileagent` + `modules/gateway` | `kp-fileagent` Tar 流式代理与自动卷发现已实现 | 详见 [网关与对外服务设计](./gateway-and-network.md)：导入并整合原 `fileserver` 为租户内 `kp-fileagent` 服务，复用 APIServer Service Proxy 零独立鉴权漏洞 |
| **存储（配套）** | 镜像管理与构建（基于 [Harbor](https://goharbor.io/)，原 `imagedock` / [wutz/imagebuild](https://github.com/wutz/imagebuild)） | **待设计统一接口** | `modules/image` + `cmd/image-helper`<br>`image.scclabs.dev/v1alpha1` | 四类 CRD 与 `BuildKit`/`Snapshot`/`Import`/`Commit` 四模式已实现 | 详见 [镜像船坞与构建设计](./image.md)：完整导入 `imagedock` 设计文档，统一四合一 `ImageBuild` 接口、100G/200G 非降级配额回收状态机、OCI 静态预检与免 Agent 节点预热 |
| **存储（配套）** | 模型管理（[wutz/modeldock](https://github.com/wutz/modeldock)）+ 数据集管理 | 模型初步实现；**数据集管理待调研** | `modules/catalog`<br>`catalog.scclabs.dev/v1alpha1` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` 已实现 | 详见 [模型与数据集目录设计](./catalog.md)：导入 `modeldock` 模型版本固定契约，**专项补齐数据集版本管理（含预训练/SFT/RL 轨迹语料、四源物化拉取与跨区 SHA-256 去重）设计** |
| **网络（配套）** | HTTP 对外服务（Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/)） | **缺失独立设计文档** | `modules/gateway` + `modules/infer` + `modules/devbox` | `SSHRoute` 已预留 `http`/`https` 协议字段，待对接标准 HTTPRoute/Ingress 控制器 | 详见 [网关与对外服务设计](./gateway-and-network.md)：**专项补齐 HTTP 对外服务双栈架构设计**（统一承载推理 API Key 鉴权暴露、平台登录态 Web UI、开发机 Web 应用预览与 TensorBoard 代理） |
| **网络（配套）** | SSH 对外服务（[wutz/sshgateway](https://github.com/wutz/sshgateway)） | 初步实现 | `modules/gateway`<br>`gateway.scclabs.dev/v1alpha1` | `SSHGateway` 与 `SSHRoute` 控制器及端口分配已实现 | 详见 [网关与对外服务设计](./gateway-and-network.md)：导入原 [wutz/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway) 基于 `sshpiperd` 用户名路由与端口池双模式设计，兼容 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 直连 |
| **计量（配套）** | 计量系统（[wutz/kubemeter](https://github.com/wutz/kubemeter)） | **需要重新设计** | `modules/metering`<br>`metering.scclabs.dev/v1alpha1` | 全新无状态整点时间窗 `Collector` 与 `BillingRule` 精确计价已实现 | 详见 [计量与计费系统重设计](./metering.md)：**完成彻底重新设计**，摒弃外部监控库强依赖与内存累加态，采用 UTC 整点窗口幂等结算与 `math/big.Rat` 精确十进制计价 |
| **实验前瞻** | 后训练强化学习（新增） | **提前架构设计（实验性）** | `modules/rl`<br>`rl.scclabs.dev/v1alpha1` | 实验版 `RLJob` 三角色池编排已落地首版原型 | 详见 [实验性功能：强化学习架构设计](./experimental-rl.md)：面向 GRPO / PPO / Agentic RL 的 Rollout + Sandbox Env + Trainer 异构协同与权重热同步提前设计 |
| **实验前瞻** | 智能体安全沙箱（新增） | **提前架构设计（实验性）** | `modules/sandbox`<br>`sandbox.scclabs.dev/v1alpha1` | 实验版 `SandboxPool` / `Sandbox` / `SandboxClaim` 已落地首版原型 | 详见 [实验性功能：安全沙箱架构设计](./experimental-sandbox.md)：面向 AI Agent 代码执行与 RL 评测的 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 热池 CAS 毫秒级领用与 Egress 隔离提前设计 |
| **独立演示层** | 多集群聚合网关与客户端（新增） | 支撑独立部署与演示 | `hub/` + `cli/` + `web/`<br>`cluster.scclabs.dev/v1alpha1` | `kp-hub`、`kp-cluster-agent`、`kpctl`（含 MCP）与 React 控制台已实现 | 详见 [多集群 Hub 与客户端设计](./hub-and-clients.md)：明确与核心 Operator 零业务耦合边界，提供 Direct / mTLS Tunnel 双模接入与 Human + Agent 双原生交互 |

## 3. 历史遗留标签平滑迁移机制

原分散子项目在负载对象上使用 `workspace.wutz.io/*` 前缀标签，而 `kubeport` 统一收敛至 `*.scclabs.dev` 域名前缀（定义于 `apis/wellknown/labels.go`）：

| 原仓库遗留标签（只读兼容） | KubePort 标准标签（读写契约） | 用途说明 |
| :--- | :--- | :--- |
| `workspace.wutz.io/name` | `workspace.scclabs.dev/name` | 标识资源归属的租户主命名空间 |
| `workspace.wutz.io/resource-pool` | `workspace.scclabs.dev/resource-pool` | 标识调度的目标算力资源池 |
| `workspace.wutz.io/instance-type` | `workspace.scclabs.dev/instance-type` | 标识所选固定算力规格 |
| 无统一标签 | `kubeport.scclabs.dev/workload-kind` | 统一区分 `devbox` / `aicoder` / `train` / `infer` / `rl` / `sandbox` / `imagebuild` 供计量与控制台聚合 |

存量集群升级时，各模块控制器在读取路径上兼容识别 `LabelLegacy*` 常量，运维人员可执行仓库内置的幂等迁移脚本 `hack/migrate-from-legacy.sh`（默认 Dry-Run 扫描报告，传入 `--apply` 执行单次 Merge Patch 补齐新标签且保留旧标签防止旧控制器脱管）。

## 4. 关键缺口审计结论（当前代码 vs 目标完备态）

通过对当前代码库与目标设计的逐项交叉核查，识别出后续迭代中需重点推进的工程收敛点：

1. **租户间网络隔离自动下发（`modules/workspace`）**：当前 `WorkspaceReconciler` 已自动创建租户主命名空间、`{workspace}-build` 构建命名空间、`ClusterRole`/`RoleBinding`、`ResourceQuota` 与 `kubeport-ssh-authorized-keys` Secret，但尚未在调谐循环中自动生成默认拒绝跨租户东西向流量的 `NetworkPolicy` / `CiliumNetworkPolicy`，已在 [租户工作空间设计](./workspace.md) 中补齐完整规范。
2. **实例规格可启动数算法下沉（`modules/workspace`）**：原 [wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) 中的按物理节点剩余槽位计算各规格实时可启动数逻辑，当前部分位于 `hub/aggregator` 聚合层；为保障纯 Operator 集成方无需部署 Hub 即可直接从 Kubernetes API 读取各池可启动库存，后续建议同步回填至 `ResourcePool.status` 或 `InstanceType.status`。
3. **对象存储 CSI / FUSE 落盘挂载（`modules/storage`）**：`ObjectMount` CRD 与环境变量契约已就绪，需补齐 `ObjectMountReconciler` 自动创建对接 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 或 S3 CSI Driver 的静态 PV / `kp-objectmount-{name}` PVC，使工作负载挂载链路与 `SharedVolume`、`CloudDisk` 完全一致。
4. **HTTP Gateway API / Ingress 控制器联动（`modules/gateway` & `modules/infer`）**：当前推理服务与开发机已生成集群内 `Service`，需按 [网关与对外服务设计](./gateway-and-network.md) 补齐可选的 `HTTPRoute` / `Ingress` 自动派生控制器，打通公网 API Key 鉴权与 Web 应用预览子域名路由。
5. **推理服务定时缩容 Cron 求值器（`modules/infer`）**：当前 `inferpack.ShouldScaleDown` 为纯函数占位返回 `false`，需引入轻量标准 5 字段 Cron 窗口判断以原生闭环夜间自动缩容至 0 卡。

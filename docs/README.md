# KubePort 文档中心导航索引

欢迎查阅 **KubePort** 云原生 AI 算力底座与训推平台技术文档库。本项目产品流主要借鉴 [算力牛 AIStudio](https://docs.neogpu.com/ai-studio/)，在架构上坚持**“以 Kubernetes Operator 核心底座赋能外部团队集成，以 `kp-hub` 及配套客户端支撑独立全栈部署与功能演示”**。

## 1. 按读者角色推荐阅读路线

- **外部平台集成研发工程师（仅集成 K8s Operator / Go SDK）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [核心 K8s Operator 独立部署与外部集成指南](./deployment/operator-integration.md) $\rightarrow$ 3. [各核心子模块详细 CRD 与架构设计](#4-子模块详细架构设计含前身子项目导入与缺失补齐)
- **算力集群运维与独立部署管理员**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [Hub 全栈独立部署与演示环境搭建](./deployment/standalone-and-demo.md) $\rightarrow$ 3. [租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md)
- **算法工程师与 AI Agent 开发者**：
  1. [端到端 AI 工作流快速上手](./user-guide/quickstart.md) $\rightarrow$ 2. [开发机与 AICoder](./user-guide/devbox-and-aicoder.md) $\rightarrow$ 3. [分布式训练与压测](./user-guide/training.md) $\rightarrow$ 4. [推理服务部署](./user-guide/inference.md) $\rightarrow$ 5. [存储、镜像、目录与 MCP 智能体接入](./user-guide/storage-image-catalog.md)

## 2. 总体架构与部署指南

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [总体架构设计 (`architecture/overview.md`)](./architecture/overview.md) | 核心 K8s Operator 底座 vs. Hub 独立部署/演示双层边界、单仓 `depguard` 隔离防火墙、全平台 12 个 `*.scclabs.dev` API 组与跨模块 `wellknown` 契约 |
| [核心 Operator 独立部署与集成指南 (`deployment/operator-integration.md`)](./deployment/operator-integration.md) | 面向外部研发团队：算力集群前置依赖、`split` / `allInOne` 部署模式、模块裁剪开关、零依赖 `apis` Go SDK 对接范式 |
| [全栈独立部署与演示环境搭建 (`deployment/standalone-and-demo.md`)](./deployment/standalone-and-demo.md) | 面向独立交付与 PoC 演示：本地 Kind 单集群/多集群一键演示脚本、生产 `kp-hub` 部署、`Tunnel` mTLS 反向隧道与 `Direct` 集群接入 |

## 3. 用户使用指南（User Guide）

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [（一）端到端 AI 工作流快速上手](./user-guide/quickstart.md) | 原生 K8s YAML 与 `kpctl` CLI 双视角对照：走通 `Workspace` $\rightarrow$ `DevBox` $\rightarrow$ `Snapshot` 镜像 $\rightarrow$ `TrainJob` $\rightarrow$ `InferService` 完整闭环 |
| [（二）租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md) | 两层算力资源模型（专属/共享/弹性/Spot 池 + 固定规格可启动数计算）、四级成员权限、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 借用抢占队列与 SSH 公钥管理 |
| [（三）开发机 (`DevBox`) 与免费 `AICoder`](./user-guide/devbox-and-aicoder.md) | 2C4G 免费 `AICoder` 省卡中转、`upper/` 持久化系统盘、关机释放显卡、0 卡无卡改配、Web 应用预览与 `CPUSET` 绑核 |
| [（四）分布式训练、任务组与千卡压测](./user-guide/training.md) | PyTorch DDP/Torchrun、Ray、MPI 多机训练、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度与 RDMA、`TrainJobGroup` 超参网格搜索、`BenchmarkSuite` 阶梯压测 |
| [（五）推理服务部署、灰度升级与弹性扩缩容](./user-guide/inference.md) | 单机/无卡与跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 分布式大模型部署、Cron 夜间定时缩至 0 卡、指标自动扩缩容与 Canary 金丝雀升级 |
| [（六）存储、镜像中心、资产目录与 MCP 接入](./user-guide/storage-image-catalog.md) | 并行存储/云盘/对象存储挂载、`kpctl storage` 流式传文件、四合一镜像构建、模型/数据集版本锁定与 `kpctl mcp serve` 智能体接入 |

## 4. 子模块详细架构设计（含前身子项目导入与缺失补齐）

| 演进状态与模块定位 | 设计文档路径 | 对应前身子项目与补齐要点 |
| :--- | :--- | :--- |
| **总览与缺口核查** | [前身子项目导入映射与模块缺口补齐总表](./design/legacy-migration-and-gap-analysis.md) | 对照合仓前规划清单逐项映射新模块、历史标签迁移脚本 `hack/migrate-from-legacy.sh` 与缺口收敛清单 |
| **核心计算（主力交付）** | [开发机与 AICoder 设计 (`modules/devbox`)](./design/devbox.md) | 导入 `wutz/devpilot`：持久化系统盘状态机、免密凭证热注入、闲时关机与三层测试验证矩阵 |
| **核心计算（主力交付）** | [分布式训练与压测设计 (`modules/train`)](./design/train.md) | 导入 `wutz/trainpilot`：统一 Rendezvous 服务、Volcano 成组调度、RDMA 拓扑亲和、容错自愈与压测验证矩阵 |
| **核心计算（主力交付）** | [推理服务设计 (`modules/infer`)](./design/infer.md) | 重构简化 `wutz/inferpilot`：去除重型网格依赖，采用有序独立 Pod + 可选 LWS / [llm-d](https://llm-d.ai/docs/architecture) 渐进增强 |
| **配套底座（导入+补齐）** | [租户工作空间设计 (`modules/workspace`)](./design/workspace.md) | 导入 `wutz/workspace`：节点分布可启动数纯函数、Kueue 队列映射，**补齐租户间东西向网络隔离设计** |
| **配套底座（缺失补齐）** | [存储管理设计 (`modules/storage`)](./design/storage.md) | **专项补齐**：裸用原生 PVC 的六大能力差距分析与全闪增强设计、S3/TOS 对象存储 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 缓存挂载调研设计 |
| **配套底座（统一接口）** | [镜像船坞与构建设计 (`modules/image`)](./design/image.md) | 导入 `imagedock` / `wutz/imagebuild` / `pkg/harbor`：四合一 `ImageBuild` 接口、免 `containerd.sock` 快照导出、配额回收与节点预热 |
| **配套底座（导入+补齐）** | [模型与数据集目录设计 (`modules/catalog`)](./design/catalog.md) | 导入 `wutz/modeldock`，**专项补齐数据集版本管理（含预训练/SFT/RL 轨迹语料、异步物化与 SHA-256 去重）** |
| **配套底座（导入+补齐）** | [网络与对外服务网关设计 (`modules/gateway`)](./design/gateway-and-network.md) | 导入 `wutz/sshgateway` 与 `wutz/fileserver`（`kp-fileagent`），**专项补齐 HTTP Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 双栈设计** |
| **配套底座（重新设计）** | [计量与计费规则重设计 (`modules/metering`)](./design/metering.md) | **彻底重设计**原 `wutz/kubemeter`：零监控栈依赖、UTC 整点时间窗幂等采集、单调封存与 `math/big.Rat` 有理数精确计价 |
| **实验性前瞻（提前设计）** | [实验性：后训练强化学习架构设计 (`modules/rl`)](./design/experimental-rl.md) | **Experimental**：面向 GRPO / PPO / Agentic RL 的 Rollout + Sandbox Env + Trainer 三角色异构调度与权重热同步 |
| **实验性前瞻（提前设计）** | [实验性：高密度安全沙箱架构设计 (`modules/sandbox`)](./design/experimental-sandbox.md) | **Experimental**：面向 AI Agent 与 RL 评测的 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 常驻热池、CAS 亚秒级领用与强制销毁隔离 |
| **独立部署与演示层** | [多集群聚合网关与客户端设计 (`hub/` & `cli/`)](./design/hub-and-clients.md) | 零业务逻辑 `kp-hub`、Direct/mTLS Tunnel 双模接入、内嵌 React 控制台（视觉规范见根目录 [`DESIGN.md`](../DESIGN.md)）与 `kpctl`/MCP |

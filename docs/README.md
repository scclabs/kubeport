# KubePort 文档中心导航索引

欢迎查阅 **KubePort** 云原生 AI 算力编排底座技术文档库。本项目从计算机系统与云原生基础设施的**第一性原理**出发构建，坚持**“机制与商业策略分离：以自治 Kubernetes Operator 套件赋能外部团队集成，以无状态 `kp-hub` 及配套客户端支撑独立全栈部署与功能演示”**。

## 1. 按读者角色推荐阅读路线

- **外部平台集成研发工程师（仅集成 K8s Operator / Go `apis` SDK）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [核心 K8s Operator 独立部署与外部集成指南](./deployment/operator-integration.md) $\rightarrow$ 3. [各子模块第一性原理架构设计](#4-子模块详细架构设计含前身子项目导入与缺失补齐)
- **算力集群架构师与独立部署运维管理员**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [Hub 全栈独立部署与演示环境搭建](./deployment/standalone-and-demo.md) $\rightarrow$ 3. [租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md)
- **算法工程师与 AI Agent 开发者**：
  1. [端到端 AI 工作流快速上手](./user-guide/quickstart.md) $\rightarrow$ 2. [交互式开发机与轻量工作台](./user-guide/devbox-and-aicoder.md) $\rightarrow$ 3. [分布式训练与阶梯压测](./user-guide/training.md) $\rightarrow$ 4. [推理服务部署与弹性伸缩](./user-guide/inference.md) $\rightarrow$ 5. [存储、镜像、目录与 MCP 智能体接入](./user-guide/storage-image-catalog.md)

## 2. 总体架构与部署指南

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [总体架构设计 (`architecture/overview.md`)](./architecture/overview.md) | 四大第一性原理公理（机制与商业策略正交、算存解耦、硬件拓扑保真、单集群闭环自治）、Operator vs. Hub 双层边界、12 个 `*.scclabs.dev` API 组全景 |
| [核心 Operator 独立部署与集成指南 (`deployment/operator-integration.md`)](./deployment/operator-integration.md) | 面向外部研发团队：集群驱动与可选组件、`split` / `allInOne` 拓扑、模块裁剪开关、零控制器依赖 `apis` Go SDK 对接与物理计量消费约定 |
| [全栈独立部署与演示环境搭建 (`deployment/standalone-and-demo.md`)](./deployment/standalone-and-demo.md) | 面向独立交付与演示：本地 Kind 单集群/多集群一键闭环脚本、生产 `kp-hub` 部署、`Tunnel` mTLS 反向隧道与 `Direct` 专线集群接入 |

## 3. 用户使用指南（User Guide）

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [（一）端到端 AI 工作流快速上手](./user-guide/quickstart.md) | 原生 K8s YAML 与 `kpctl` CLI 双视角对照：走通 `Workspace` $\rightarrow$ `DevBox` $\rightarrow$ `Snapshot` 增量镜像 $\rightarrow$ `TrainJob` $\rightarrow$ `InferService` 零数据迁移闭环 |
| [（二）租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md) | 二元物理算力模型（四类物理隔离池 + 离散节点槽位可启动数计算）、四级成员 RBAC、显式物理配额、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 弹性借用队列与 SSH 公钥管理 |
| [（三）交互式开发机 (`DevBox`) 与轻量工作台 (`AICoder`)](./user-guide/devbox-and-aicoder.md) | 纯 CPU 池轻量工作台离卡准备数据、`upper/` 持久化系统盘、挂起释放 100% 算力、`0-GPU` 纯 CPU 无损改配、调试端口路由与 `KP_CPUSET` 绑核 |
| [（四）分布式训练、任务组与千卡压测](./user-guide/training.md) | PyTorch DDP/Torchrun、Ray、MPI 多机同步训练、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度与 RDMA、`TrainJobGroup` 超参网格展开、`BenchmarkSuite` 阶梯验收 |
| [（五）推理服务部署、灰度升级与弹性扩缩容](./user-guide/inference.md) | 单机/纯 CPU 与跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 显存分片推理、定时或按队列深度缩容至 `0` 释放显存、Canary 金丝雀流量验证 |
| [（六）存储、镜像中心、资产目录与 MCP 接入](./user-guide/storage-image-catalog.md) | 四类正交存储卷挂载、`kpctl storage` 流式传文件、四合一镜像生产、模型/数据集不可变版本锁定与 `kpctl mcp serve` 智能体接入 |

## 4. 子模块详细架构设计（含前身子项目导入与缺失补齐）

| 演进分层与模块定位 | 设计文档路径 | 前身子项目导入与第一性原理补齐要点 |
| :--- | :--- | :--- |
| **总览与缺口核查** | [前身子项目导入映射与模块缺口补齐总表](./design/legacy-migration-and-gap-analysis.md) | 对照合仓前规划清单逐项映射新模块、历史标签迁移脚本 `hack/migrate-from-legacy.sh`、机制与商业策略剥离原则及工程收敛清单 |
| **核心计算（主力交付）** | [交互式开发机与轻量工作台设计 (`modules/devbox`)](./design/devbox.md) | 导入 `wutz/devpilot`：算存正交解耦状态机、`upper/` 增量盘、cgroup v2 `CPUSet` 拓扑透传与三层测试验证矩阵 |
| **核心计算（主力交付）** | [分布式训练与压测设计 (`modules/train`)](./design/train.md) | 导入 `wutz/trainpilot`：原子成组调度防死锁、统一 DNS Rendezvous、交换机拓扑亲和、硬件故障续训与阶梯压测验证矩阵 |
| **核心计算（主力交付）** | [推理服务设计 (`modules/infer`)](./design/infer.md) | 重构简化 `wutz/inferpilot`：消除重型服务网格强耦合，基于显存冷启动与分片特征构建有序 Pod + 可选 LWS / [llm-d](https://llm-d.ai/docs/architecture) 渐进架构 |
| **配套底座（导入+补齐）** | [租户工作空间与算力池化设计 (`modules/workspace`)](./design/workspace.md) | 导入 `wutz/workspace`：离散节点槽位可启动数纯函数、Kueue 工作守恒队列，**补齐租户间零信任东西向网络隔离设计** |
| **配套底座（缺失补齐）** | [存储管理设计 (`modules/storage`)](./design/storage.md) | **专项补齐**：裸用原生 PVC 的六大基础设施缺口与全闪增强原语、S3/TOS 对象存储 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 本地 NVMe 缓存挂载设计 |
| **配套底座（统一接口）** | [镜像船坞与构建设计 (`modules/image`)](./design/image.md) | 导入 `imagedock` / `wutz/imagebuild` / Harbor 客户端：四合一 `ImageBuild`、免运行时特权增量快照、声明式物理配额与末位标签级联 GC |
| **配套底座（导入+补齐）** | [模型与数据集目录设计 (`modules/catalog`)](./design/catalog.md) | 导入 `wutz/modeldock`，**基于不可变快照与离卡物化同构原语补齐多阶段训练数据集版本化、SHA-256 校验去重与只读挂载契约** |
| **配套底座（导入+补齐）** | [网络与对外服务网关设计 (`modules/gateway`)](./design/gateway-and-network.md) | 导入 `wutz/sshgateway` 与 `wutz/fileserver`（`kp-fileagent`），**专项补齐七层 Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 双栈南北向路由设计** |
| **配套底座（重新设计）** | [资源计量模块重新设计 (`modules/metering`)](./design/metering.md) | **彻底重设计**原 `wutz/kubemeter`：回归物理资源—时间积分原语，零监控栈依赖、UTC 整点窗口幂等封存，剥离免费额度等产品侧计费策略 |
| **实验性前瞻（提前设计）** | [实验性：后训练强化学习架构设计 (`modules/rl`)](./design/experimental-rl.md) | **Experimental**：按访存/算力/安全边界解耦 Rollout + Sandbox Env + Trainer 三角色池与进程内权重热同步 |
| **实验性前瞻（提前设计）** | [实验性：高密度安全沙箱架构设计 (`modules/sandbox`)](./design/experimental-sandbox.md) | **Experimental**：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 常驻热池、CAS 无锁百毫秒领用与用完即毁零残留隔离 |
| **独立部署与演示层** | [多集群聚合控制面与客户端设计 (`hub/` & `cli/`)](./design/hub-and-clients.md) | 无业务状态 `kp-hub`、Direct/mTLS Tunnel 双模接入、内嵌 React 控制台（视觉规范见根目录 `DESIGN.md`）与 `kpctl`/MCP |

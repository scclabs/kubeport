# KubePort 文档中心导航索引

欢迎查阅 **KubePort** 云原生 AI 算力底座技术文档库。本项目从计算机系统与大规模分布式负载的**第一性原理**构建，采用 **CQRS（命令查询职责分离）双平面架构**：
- **标准推荐集成路径（覆盖 90% 第三方业务与平台团队）**：直接对接 **`kp-hub` 统一 REST / ConnectRPC 接口**，一站式获得多集群算力编排、旁路 `kube-apiserver` 的高并发可观测性查询，以及基于 PostgreSQL / ClickHouse 的毫秒级计量聚合（同时提供内嵌 Web 控制台与 `kpctl` 客户端支撑独立全栈部署与演示）；
- **底层内核路径（面向 10% 自有监控与数仓底座的基础设施团队）**：算力集群侧的 Kubernetes Operator 套件（`charts/kp-cluster`）与零依赖 `apis/` 子模块保持 100% 断网闭环自治，支持单独集成；
- **机制与商业策略彻底解耦**：全栈不内置任何默认免费功能、赠送额度或套餐折扣等商业产品策略。

## 1. 按读者角色推荐阅读路线

- **第三方业务平台集成研发工程师（推荐主路径：对接 `kp-hub` API）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [`kp-hub` 统一平台部署、可观测性配置与第三方标准对接指南](./deployment/standalone-and-demo.md) $\rightarrow$ 3. [统一网关设计 (`hub`)](./design/hub-and-clients.md) · [可观测性接口设计 (`observability`)](./design/observability.md) · [计量归档与查询设计 (`metering`)](./design/metering.md)
- **底层 K8s 基础设施集成工程师（仅集成单集群 Operator 内核）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [底层 Kubernetes Operator 独立部署指南](./deployment/operator-integration.md) $\rightarrow$ 3. [各子模块详细 CRD 与架构设计](#4-子模块详细架构设计含前身子项目导入可观测与缺失补齐)
- **算法工程师与 AI Agent 开发者**：
  1. [端到端 AI 工作流快速上手](./user-guide/quickstart.md) $\rightarrow$ 2. [开发机与轻量工作台](./user-guide/devbox-and-aicoder.md) $\rightarrow$ 3. [分布式训练与压测](./user-guide/training.md) $\rightarrow$ 4. [推理服务部署](./user-guide/inference.md) $\rightarrow$ 5. [日志检索、GPU/LLM 监控与故障诊断](./user-guide/observability-and-diagnostics.md)

## 2. 总体架构与部署指南

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [总体架构设计 (`architecture/overview.md`)](./architecture/overview.md) | 四大第一性原理公理、CQRS 读写分离双平面、对接 `kp-hub` vs. 对接纯 Operator 双轨选型对比、全平台 13 个 API 组全景 |
| [部署指南（一）：`kp-hub` 统一平台部署、可观测性底座与第三方标准对接](./deployment/standalone-and-demo.md) | **主力推荐**：可观测底座（[DCGM](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）与计量数据库配置、`kp-hub` 部署、第三方 REST/ConnectRPC/Grafana 对接及本地演示脚本 |
| [部署指南（二）：底层 Kubernetes Operator 独立部署指南](./deployment/operator-integration.md) | 面向自有监控与数仓的底层团队：仅安装 `charts/kp-cluster`、零依赖 `apis` Go SDK 编码对接及 72h 计量 Outbox 消费规范 |

## 3. 用户使用指南（User Guide）

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [（一）端到端 AI 工作流快速上手](./user-guide/quickstart.md) | `kpctl` CLI 与原生 K8s YAML 双视角：走通 `Workspace` $\rightarrow$ `DevBox` $\rightarrow$ `Snapshot` 增量镜像 $\rightarrow$ `TrainJob` $\rightarrow$ `InferService` 零数据迁移闭环 |
| [（二）租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md) | 四类物理资源池、按节点离散槽位计算的实时可启动数、四级 RBAC、显式物理配额与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 弹性借用抢占队列 |
| [（三）交互式开发机 (`DevBox`) 与轻量工作台 (`AICoder`)](./user-guide/devbox-and-aicoder.md) | 纯 CPU 池工作台离卡准备数据、`upper/` 持久化系统盘、挂起释放 100% 算力、`0-GPU` 纯 CPU 无损改配与 `KP_CPUSET` 物理核绑定 |
| [（四）分布式训练、任务组与千卡压测](./user-guide/training.md) | PyTorch DDP/Torchrun、Ray、MPI 多机训练、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度与 RDMA、`TrainJobGroup` 超参网格与 `BenchmarkSuite` 阶梯验收 |
| [（五）推理服务部署、灰度升级与弹性扩缩容](./user-guide/inference.md) | 单机/纯 CPU 与跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 显存分片推理、定时或按队列指标缩容至 `0` 释放显存、Canary 金丝雀升级 |
| [（六）存储、镜像中心、资产目录与 MCP 接入](./user-guide/storage-image-catalog.md) | 四类正交存储卷挂载、`kpctl storage` 流式文件传输、四合一镜像构建、模型/数据集不可变版本锁定与 `kpctl mcp serve` 智能体接入 |
| [（七）计算负载日志检索、GPU/LLM 监控与故障归因诊断](./user-guide/observability-and-diagnostics.md) | **新增**：按 `rank`/`role`/`attempt` 检索实时与崩溃历史日志、GPU/RDMA 与 LLM `TTFT`/`ITL`/`KV-Cache` 指标、租户 Grafana 接入、`AlertRule` 告警与硬件故障脱敏归因 |

## 4. 子模块详细架构设计（含前身子项目导入、可观测与缺失补齐）

| 演进分层与模块定位 | 设计文档路径 | 核心架构设计与补齐要点 |
| :--- | :--- | :--- |
| **总览与演进路线** | [前身子项目导入映射与模块缺口补齐总表](./design/legacy-migration-and-gap-analysis.md) | 子项目合仓映射表、CQRS 双轨集成定位、历史标签迁移脚本 `hack/migrate-from-legacy.sh` 与后续工程收敛清单 |
| **核心计算（主力交付）** | [交互式开发机与轻量工作台设计 (`modules/devbox`)](./design/devbox.md) | 导入 `wutz/devpilot`：算存正交解耦状态机、`upper/` 增量盘、cgroup v2 `CPUSet` 拓扑透传与三层验证矩阵 |
| **核心计算（主力交付）** | [分布式训练与压测设计 (`modules/train`)](./design/train.md) | 导入 `wutz/trainpilot`：原子成组调度防死锁、统一 DNS Rendezvous、交换机拓扑亲和、容错续训与千卡压测矩阵 |
| **核心计算（主力交付）** | [推理服务设计 (`modules/infer`)](./design/infer.md) | 重构简化 `wutz/inferpilot`：消除重型服务网格强耦合，基于显存冷启动与分片特征构建有序 Pod + 可选 LWS / [llm-d](https://llm-d.ai/docs/architecture) |
| **配套底座（导入+补齐）** | [租户工作空间与算力池化设计 (`modules/workspace`)](./design/workspace.md) | 导入 `wutz/workspace`：离散节点槽位可启动数纯函数、Kueue 工作守恒队列，**补齐租户间零信任东西向网络隔离** |
| **配套底座（缺失补齐）** | [存储管理设计 (`modules/storage`)](./design/storage.md) | **专项补齐**：裸用原生 PVC 的六大缺口与全闪增强原语、对象存储 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 节点本地 NVMe 读缓存挂载 |
| **配套底座（统一接口）** | [镜像船坞与构建设计 (`modules/image`)](./design/image.md) | 导入 `imagedock` / `wutz/imagebuild`：四合一 `ImageBuild`、免运行时特权增量快照、声明式物理配额与末位标签级联 GC |
| **配套底座（导入+补齐）** | [模型与数据集目录设计 (`modules/catalog`)](./design/catalog.md) | 导入 `wutz/modeldock`，**补齐多阶段训练数据集不可变版本快照、离卡纯 CPU 物化与 SHA-256 校验去重** |
| **配套底座（导入+补齐）** | [网络与对外服务网关设计 (`modules/gateway`)](./design/gateway-and-network.md) | 导入 `wutz/sshgateway` 与 `wutz/fileserver`（`kp-fileagent`），**补齐七层 Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 双栈南北向路由** |
| **配套底座（新增规划）** | [可观测性子模块与查询网关设计 (`modules/observability`)](./design/observability.md) | **专项新增**：四维伴随式观测信号、旁路 APIServer 的 `kp-o11y-gateway`（AST 强制注入租户标签）与三层混合查询接口 |
| **配套底座（重设计+DB）** | [资源计量与归档查询库设计 (`modules/metering`)](./design/metering.md) | **彻底重设计**原 `wutz/kubemeter`：集群 UTC 整点窗口 72h Outbox 防丢采集 + PostgreSQL/ClickHouse 异步归档与毫秒级多维聚合 + etcd GC |
| **统一 API 与高速读平面** | [统一 API 网关与客户端设计 (`hub/` & `cli/`)](./design/hub-and-clients.md) | **推荐第三方标准集成入口**：整合无状态 CRD 编排、高频可观测流式转发与计量数据库查询，内嵌 Web 控制台与 `kpctl`/MCP |
| **实验性前瞻（提前设计）** | [实验性：后训练强化学习架构设计 (`modules/rl`)](./design/experimental-rl.md) | **Experimental**：解耦 Rollout + Sandbox Env + Trainer 异构三角色池与进程内权重热同步 |
| **实验性前瞻（提前设计）** | [实验性：高密度安全沙箱架构设计 (`modules/sandbox`)](./design/experimental-sandbox.md) | **Experimental**：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 常驻热池、CAS 无锁百毫秒领用与用完即毁隔离 |

# KubePort 文档中心导航索引

欢迎查阅 **KubePort** 云原生 AI 算力底座技术文档库（全套架构、部署、接口、运维、使用与子模块设计文档）。本项目基于计算机系统与大规模分布式调度的**第一性原理**构建，贯彻**“单集群优先、多集群作为可选扩展”**的架构原则：
- **层 1 · 单集群产品无关技术底座（默认首选：`charts/kp-cluster` + `api.enabled=true`）**：在单个 Kubernetes / K3s 算力集群内直接部署 11 个自治 Operator 与无状态 API 网关（`kp-hub --mode=standalone`），**零外部数据库、零 `ManagedCluster` CRD、零反向隧道**即可对外提供 `/v1` & `/api/v1` REST API（OpenAPI 3.1）、15 分钟 Ed25519 STS（`POST /v1/sts/token` + `/.well-known/jwks.json`）、不透明业务标签透传（`externalLabels`）、Workspace 欠费冻结（`:suspend`/`:freeze` 仅清零计算 Pod 保留存储）、标准化故障码（`diagnosisCode`）、可配置品牌/CLI 标识（`--brand-name`/`--cli-binary`）与纯物理计量 Outbox 导出（`/v1/metering/records`）；
- **层 2 · 多集群联邦内核（可选扩展：`charts/kp-hub --mode=fleet`）**：复用完全一致的 REST / STS / CLI 契约，按需接入多套集群（`DIRECT` / mTLS `:9443` 反向隧道）与单套 PostgreSQL 持久化调谐引擎，提供全局两级租户（`/v1/tenants*`、`DIRECT`/`WHOLESALE`/`SUB_TENANT` 最大深度 1、`:suspend`/`:resume`）、集群锚定路由队列（`/v1/workspaces/{ws}/routingQueues*`）与游标增量纯物理计量聚合（`/v1/tenants/{tenant}/meteringRecords`）；
- **层 3 · 商业产品层（独立于核心底座之外，只通过 `/v1` REST 对接）**：负责平台自身主/子账号、用户组与资源池/存储目录授权、计费账单/子账号消费配额与欠费止损，以及面向终端用户的 AI 训推控制台体验；本仓库另附公司基于 `https://ai.paratera.com` 建设自有 **AI 训推平台**（复用既有 `#004ea2` 视觉规范与「主账号 + 子账号」协同模型，聚焦训推功能点与精确计费）的完整 **PRD 与可交互原型演示** 供产品经理评审参考；
- **内部算力执行面**：算力集群内的 Kubernetes Operator 套件与 `*.scclabs.dev/v1alpha1` CRD 作为自治执行引擎，由 API 网关经集群内 per-caller RBAC 模拟统一驱动，**不向租户或第三方平台直接暴露底层 `kube-apiserver`**；
- **只做计量，不做计价**：层 1 与层 2 全栈不内置套餐捆绑、阶梯定价、货币金额或钱包扣款策略，仅输出不可篡改的客观物理计量流水（集群本地 `UsageRecord` / 联邦 `metering_records`）与生命周期风控原语。

## 1. 按读者角色推荐阅读路线

- **产品经理与产品方案评审（层 3 · `ai.paratera.com` AI 训推平台）**：
  1. [并行智算云（`ai.paratera.com`）AI 训推平台 PRD](./product/paratera-ai-cloud-prd.md) $\rightarrow$ 2. [并行智算云 AI 训推平台可交互演示 (`paratera-ai-cloud-demo.html`)](./product/paratera-ai-cloud-demo.html) $\rightarrow$ 3. [总体架构设计（三层边界定位）](./architecture/overview.md)
- **单集群平台部署与基础设施运维工程师（首选起步）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [单集群基础设施环境准备与 `charts/kp-cluster` 部署指南](./deployment/operator-integration.md) $\rightarrow$ 3. [单集群一体化部署与第三方 API 对接指南](./deployment/standalone-and-demo.md) $\rightarrow$ 4. [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./deployment/production-operations-and-ha.md)
- **第三方业务平台与 API 集成工程师（单集群 & 多集群统一契约）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [KubePort 全功能 REST API 参考规范（Google AIP `/v1`）](./deployment/api-integration-reference.md) $\rightarrow$ 3. [API 网关、客户端与多集群联邦扩展设计](./design/hub-and-clients.md)
- **智算集群 SRE 与平台安全架构师**：
  1. [多租户零信任安全模型与准入控制设计](./architecture/security-and-admission.md) $\rightarrow$ 2. [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./deployment/production-operations-and-ha.md) $\rightarrow$ 3. [子项目导入与 12 项深度工程改进总账本](./design/legacy-migration-and-gap-analysis.md)
- **算法工程师与 AI Agent 开发者**：
  1. [端到端 AI 工作流快速上手](./user-guide/quickstart.md) $\rightarrow$ 2. [交互式开发机 (`DevBox`)](./user-guide/devbox.md) $\rightarrow$ 3. [分布式训练与压测](./user-guide/training.md) $\rightarrow$ 4. [推理服务部署](./user-guide/inference.md) $\rightarrow$ 5. [日志检索、GPU/LLM 监控与故障诊断](./user-guide/observability-and-diagnostics.md)

## 1.5 产品设计参考（Layer 3 示例：`https://ai.paratera.com`）

| 文档类型 | 文件路径 | 核心内容概要 |
| :--- | :--- | :--- |
| **产品需求文档（PRD）** | [并行智算云 AI 训推平台 PRD (`product/paratera-ai-cloud-prd.md`)](./product/paratera-ai-cloud-prd.md) | 严格对齐 `https://ai.paratera.com` 既有 `.para` 视觉风格与「主账号 + 子账号」体系，聚焦**训推平台核心产品功能点**（算力池与离散可启动库存、DevBox、TrainJob/超参组、InferService、四模镜像与同区团队共享、ParaFS 目录级 RO/RW 存储与模型目录）、**5 项团队协同增强**（用户组批量授权、成员用卡统计、离职移交与 30s 密钥回收等）与**主/子账号精确计费、子账号消费配额、故障自动免单与欠费保盘冻结闭环**（不含第三方账号分销与营销活动） |
| **交互原型演示（Demo）** | [并行智算云 AI 训推平台交互演示 (`product/paratera-ai-cloud-demo.html`)](./product/paratera-ai-cloud-demo.html) | 复刻 `ai.paratera.com` 顶栏 `#004ea2` + 浅色左侧菜单与 Ant Design 表格卡片风格的离线单文件可交互原型：支持**主账号 / 子账号视角切换**，覆盖算力资源池与成员用卡统计、开发机、训练与超参组、推理服务灰度切流、四模镜像与团队共享、目录级存储权限与免开机文件浏览、主/子账号精确计费/消费配额/欠费冻结、用户组批量授权/离职移交及实时 L3→L2→L1 API 跟踪 |

## 2. 总体架构、安全与部署运维指南

| 文档分类 | 文档名称 | 核心内容概要 |
| :--- | :--- | :--- |
| **总体架构** | [总体架构设计 (`architecture/overview.md`)](./architecture/overview.md) | 四大第一性原理公理、**单集群/多集群/商业产品三层职责切分**、**单集群优先极简三层架构**（无状态 API 网关 / 自治 Operator 执行面 / STS 直连数据面）、接口边界铁律，以及**多集群联邦扩展（`fleet` + 可选单 PG Sync Engine）** |
| **安全与准入** | [多租户零信任安全模型与准入控制 (`architecture/security-and-admission.md`)](./architecture/security-and-admission.md) | 单集群零信任基线（无状态认证 + K8s RBAC 模拟 + 15m Ed25519 STS 离线验签 + Webhook/CEL 六条铁律 + 静态 PV 根隔离 + 观测 AST 沙箱）与多集群扩展加固 |
| **平台部署** | [部署指南（一）：单集群一体化部署、API 对接与多集群扩展 (`deployment/standalone-and-demo.md`)](./deployment/standalone-and-demo.md) | **单集群无状态 Standalone 推荐部署**（`charts/kp-cluster` `api.enabled=true`，零 PG / 零隧道）、边缘可观测栈配置、第三方对接、本地演示及多集群 `fleet` 扩展部署 |
| **API 参考** | [KubePort 全功能 REST API 参考规范 (`deployment/api-integration-reference.md`)](./deployment/api-integration-reference.md) | **唯一对外接口规范（纯 RESTful JSON + OpenAPI 3.1）**：单集群无状态网关与多集群联邦共用同一契约，覆盖认证与 STS、容量与空间队列、五类存储、镜像构建、资产目录、开发机·训练·推理、计量与实验模块（并标注多集群/商业分销扩展路由） |
| **集群底座** | [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 部署指南 (`deployment/operator-integration.md`)](./deployment/operator-integration.md) | GPU/RDMA/CSI/Cilium/Kueue/Volcano 基础设施准备、`charts/kp-cluster` 单集群独立安装（`api.enabled=true`）及可选开启 `agent.enabled=true` 接入多集群联邦 |
| **Day-2 运维** | [生产高可用运维、GPU 节点故障自愈与升级灾备指南 (`deployment/production-operations-and-ha.md`)](./deployment/production-operations-and-ha.md) | 单集群无状态 API 网关与 Operator 高可用滚动升级、GPU 硬件故障自愈闭环、单集群 `etcd`/存储灾备，以及多集群联邦扩展（单 PG 主从 PITR + 5m 反熵 + 延迟 GC）运维 |

## 3. 用户使用指南（User Guide）

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [（一）端到端 AI 工作流快速上手](./user-guide/quickstart.md) | `kpctl` CLI 与 REST API 双视角：在单集群（或联邦集群）走通开发调试 → 快照转镜像 → 多机训练 → 在线推理零数据迁移闭环 |
| [（二）租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md) | 四类物理资源池、离散节点槽位实时可启动数、四级 RBAC、显式物理配额与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 工作守恒队列 |
| [（三）交互式开发机 (`DevBox`)](./user-guide/devbox.md) | 统一承载 CPU 与 GPU 规格，纯 CPU 池离卡准备数据、无特权持久化用户环境目录、挂起释放算力、网络块盘安全跨节点/跨池改配与 `KP_CPUSET` |
| [（四）分布式训练、任务组与千卡压测](./user-guide/training.md) | 标准无头服务 FQDN 协商、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度、`maxRetries` 整组续训、`maxParallelism` 网格实验与阶梯压测 |
| [（五）推理服务部署、灰度升级与弹性扩缩容](./user-guide/inference.md) | 单机与跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 显存分片推理、30m `StartupProbe` 冷启动保护、双 Service 金丝雀切流与零副本伸缩 |
| [（六）存储、镜像中心、资产目录与 MCP 接入](./user-guide/storage-image-catalog.md) | 四类存储卷挂载、按需唤醒流式传文件、主空间统一提交的四模 `ImageBuild`、两阶段原子校验 `Catalog` 与 `kpctl mcp serve` |
| [（七）计算负载日志检索、GPU/LLM 监控与故障归因诊断](./user-guide/observability-and-diagnostics.md) | 多 Rank 与崩溃前历史轮次（`attempt`）日志流、GPU/RDMA 与 LLM `TTFT`/`ITL`/`KV-Cache` 指标、Grafana 接入与硬件异常脱敏归因 |

## 4. 子模块详细架构设计（含前身子项目导入、缺失补齐与边界改进）

| 演进分层 | 设计文档路径 | 前身子项目导入与关键边界改进要点 |
| :--- | :--- | :--- |
| **总览与改进账本** | [前身子项目导入、缺口补齐与 12 项工程改进总表](./design/legacy-migration-and-gap-analysis.md) | 子项目映射表、历史标签迁移脚本 `hack/migrate-from-legacy.sh` 及 **P0–P2 全模块设计缺陷改进总账本** |
| **核心计算** | [交互式开发机设计 (`modules/devbox`)](./design/devbox.md) | 导入 `wutz/devpilot`：统一承载 CPU/GPU 规格与跨池改配、修正伪 Overlay 挂载、修复运行态 `resize` 静默失效与 RWO `Multi-Attach` 死锁、注入 `50%` 共享内存与真实活跃度探测 |
| **核心计算** | [分布式训练与压测设计 (`modules/train`)](./design/train.md) | 导入 `wutz/trainpilot`：修复无头服务 DNS 解析、修复 Volcano `minResources` 假值死锁、实现单点失败全组秒级止损与 `maxRetries` 整组续训 |
| **核心计算** | [推理服务设计 (`modules/infer`)](./design/infer.md) | 重构简化 `wutz/inferpilot`：修复升级全量删 Pod 断流与 LWS 双重建卡缺陷，补齐 `StartupProbe`、`preStop` 排空与双子服务 Canary 切流 |
| **配套底座** | [租户工作空间与算力池化设计 (`modules/workspace`)](./design/workspace.md) | 导入 `wutz/workspace`：补齐池选择器防绕过、零信任东西向网络隔离、本地 `Startable` 投影与 Kueue `v1beta2` 队列；可选扩展多集群两级 `Tenant`/全局 `Workspace` 协同 |
| **配套底座** | [存储管理设计 (`modules/storage`)](./design/storage.md) | 五类存储原语统一建模：修复跨空间静态 PV/PVC 投影、物理根路径下沉堵死 `SubPath` 越权并统一 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 挂载；多集群扩展增加 `GLOBAL_S3`/`CLUSTER_LOCAL` 亲和校验 |
| **配套底座** | [镜像船坞与构建设计 (`modules/image`)](./design/image.md) | 导入 `imagedock` / `wutz/imagebuild`：消除 `{workspace}-build` 提交空间分裂，引入 CSI `VolumeSnapshot` 一致性克隆与 `/dev/termination-log` 结果回传 |
| **配套底座** | [模型与数据集目录设计 (`modules/catalog`)](./design/catalog.md) | 导入 `wutz/modeldock`：消除 `MustParse` Panic，实现 `.staging` + SHA-256 两阶段原子物化、公共资产跨空间只读投影与 GPU 节点反亲和防碎片 |
| **配套底座** | [网络与对外服务网关设计 (`modules/gateway`)](./design/gateway-and-network.md) | 导入 `wutz/sshgateway` 与 `wutz/fileserver`：消除端口竞态，补齐七层 [Gateway API](https://gateway-api.sigs.k8s.io/) 路由、边缘 JWKS 离线验签、渠道白标域名与 `kp-fileagent` 空闲缩至 0 |
| **配套底座** | [可观测性子模块与边缘查询网关设计 (`modules/observability`)](./design/observability.md) | 四维伴随式观测信号、持 15m Ed25519 STS 直连边缘 `kp-o11y-gateway`（离线验签 + AST 强注入命名空间）；多集群扩展协同终态 5m 排空日志窗口 |
| **配套底座** | [资源计量与秒级账单切片设计 (`modules/metering`)](./design/metering.md) | 单集群本地 `UsageRecord` 72h 账本（删除前结清钩子、`PodScheduled → FinishedAt` 物理核验与零 `float64`）；多集群扩展支持单 PostgreSQL `metering_records` 持久化切片与渠道分销 |
| **API 网关与多集群扩展** | [API 网关、客户端与多集群联邦扩展设计 (`hub/` & `cli/`)](./design/hub-and-clients.md) | **单集群优先**：无状态 `standalone` API 网关、RBAC 模拟、Ed25519 STS、内嵌控制台与 `kpctl`/MCP（多上下文切换）；**多集群扩展**：`fleet` 反向隧道、单 PostgreSQL 6 组核心表 DDL 与水平触发 Sync Engine |
| **实验前瞻** | [实验性：后训练强化学习架构设计 (`modules/rl`)](./design/experimental-rl.md) | 修复共享卷派生名断链，补齐 Kueue 多角色联合原子准入防死锁与策略权重原子重命名发布 |
| **实验前瞻** | [实验性：高密度安全沙箱架构设计 (`modules/sandbox`)](./design/experimental-sandbox.md) | 修复 `sandbox-agent` PID 1 入口守护启动与僵尸进程收割，保留镜像原生 `PATH` 并按 `template-hash` 滚动刷新空闲热池 |

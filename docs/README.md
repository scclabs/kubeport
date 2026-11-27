# KubePort 文档中心导航索引

欢迎查阅 **KubePort** 云原生 AI 算力底座技术文档库。本项目坚持**“极简单集群底座 (`./`) vs. 多集群商业控制面与控制台 (`../kubeport-cloud/`)”**的双层模块化演进原则：

- **层 1 · 单集群底座 (`charts/kp-cluster` + 无状态 `kp-apiserver`，31 个 CRD)**：在单个 Kubernetes / K3s 算力集群内直接部署 11 个自治 Operator 与无状态 REST API Server（`kp-apiserver`），**零外部数据库、零中心联邦库、零反向隧道**即可提供 `/v1` REST API（OpenAPI 3.1）、内置零构建 **Cluster & OpenAPI Inspector**（`/` 与 `/docs`，便于单集群接口验证）、Trusted JWKS JWT 委派验签（`--trusted-jwks-url` / `--trusted-jwt-issuer`）、15 分钟 Ed25519 STS（`POST /v1/sts/token` + `/.well-known/jwks.json`）、`/v1/auth/verify` 边缘转发鉴权、单一 `Workspace` 隔离、`spec.computeQuotas` 逻辑配额与内建 `ondemand`/`spot`（及 `subQueues`）队列、`ResourcePool` N+1 热备预留、`externalLabels` 透传、`:suspend` 保盘冻结，以及**零定价、纯物理的 `UsageRecord` 计量 Outbox**（`/v1/metering` & `/v1/metering/records`）；
- **层 2 · 多集群商业控制面与 Web 控制台（独立子项目 [`kubeport-cloud/`](../kubeport-cloud/README.md)）**：多集群聚合与反向代理、统一账号/API Key/JWKS 身份签发、工作空间内嵌钱包与子钱包划拨、公开云参考定价、按天保底配额 `ResourcePoolOrder`（幂等 `PATCH Workspace.spec.computeQuotas`）、增量去重扣费与完整 **React Web 控制台**均已独立拆分至 `kubeport-cloud/` 维护，仅通过标准 REST API + 60 秒 JWT 与下层单集群对接（公司自有 **AI 训推平台 PRD 与交互演示**亦归档于 [`kubeport-cloud/docs/product/`](../kubeport-cloud/docs/product/paratera-ai-cloud-prd.md)）；
- **内部算力执行面**：算力集群内的 Kubernetes Operator 套件与 `*.scclabs.dev/v1alpha1` CRD 作为自治执行引擎，由 `kp-apiserver` 经集群内 per-caller RBAC 模拟统一驱动，**不向用户或上层平台直接暴露底层 `kube-apiserver`**。

## 1. 按读者角色推荐阅读路线

- **单集群平台部署与基础设施运维工程师（首选起步）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [单集群基础设施环境准备与 `charts/kp-cluster` 部署指南](./deployment/operator-integration.md) $\rightarrow$ 3. [单集群一体化部署与第三方 API 对接指南](./deployment/standalone-and-demo.md) $\rightarrow$ 4. [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./deployment/production-operations-and-ha.md)
- **第三方业务平台与 API 集成工程师**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [KubePort 全功能 REST API 参考规范（Google AIP `/v1`）](./deployment/api-integration-reference.md) $\rightarrow$ 3. [API Server 与客户端设计 (`apiserver` & `kpctl`)](./design/apiserver-and-clients.md)
- **智算集群 SRE 与平台安全架构师**：
  1. [多租户零信任安全模型与准入控制设计](./architecture/security-and-admission.md) $\rightarrow$ 2. [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./deployment/production-operations-and-ha.md) $\rightarrow$ 3. [API Server 与客户端设计 (`apiserver` & `kpctl`)](./design/apiserver-and-clients.md)
- **算法工程师与 AI Agent 开发者**：
  1. [端到端 AI 工作流快速上手](./user-guide/quickstart.md) $\rightarrow$ 2. [工作空间、算力池与队列](./user-guide/workspace-and-resources.md) $\rightarrow$ 3. [交互式开发机 (`DevBox`)](./user-guide/devbox.md) $\rightarrow$ 4. [分布式训练与压测](./user-guide/training.md) $\rightarrow$ 5. [推理服务部署与弹性伸缩](./user-guide/inference.md) $\rightarrow$ 6. [日志检索、GPU/LLM 监控与故障诊断](./user-guide/observability-and-diagnostics.md)
- **多集群商业控制面与控制台团队（[`kubeport-cloud/`](../kubeport-cloud/README.md)）**：
  1. [`kubeport-cloud` 架构设计](../kubeport-cloud/docs/architecture.md) $\rightarrow$ 2. [Huma OpenAPI 接口与故障一致性模型](../kubeport-cloud/docs/api-and-reconciliation.md) $\rightarrow$ 3. [并行智算云 AI 训推平台 PRD](../kubeport-cloud/docs/product/paratera-ai-cloud-prd.md) $\rightarrow$ 4. [可交互产品原型](../kubeport-cloud/docs/product/paratera-ai-cloud-demo.html)

## 2. 总体架构、安全与部署运维指南

| 文档分类 | 文档名称 | 核心内容概要 |
| :--- | :--- | :--- |
| **总体架构** | [总体架构设计 (`architecture/overview.md`)](./architecture/overview.md) | 四大第一性原理公理、**单集群底座与上层商业产品职责切分**、**极简单集群三层架构**（无状态 API 网关 / 自治 Operator 执行面 / STS 直连数据面）、接口边界铁律与模块化边界 |
| **安全与准入** | [多租户零信任安全模型与准入控制 (`architecture/security-and-admission.md`)](./architecture/security-and-admission.md) | 单集群零信任基线（无状态认证 + K8s RBAC 模拟 + 15m Ed25519 STS 离线验签 + Webhook/CEL 六条铁律 + 静态 PV 根隔离 + 观测 AST 沙箱） |
| **平台部署** | [部署指南（一）：单集群一体化部署与第三方 API 对接 (`deployment/standalone-and-demo.md`)](./deployment/standalone-and-demo.md) | **单集群无状态一体化部署**（`charts/kp-cluster` `api.enabled=true`，零 PG / 零隧道，支持私有化控制台与无头 API）、多独立集群 `kpctl config` 上下文切换、边缘可观测栈配置与本地 E2E 演示 |
| **API 参考** | [KubePort 全功能 REST API 参考规范 (`deployment/api-integration-reference.md`)](./deployment/api-integration-reference.md) | **唯一对外接口规范（纯 RESTful JSON + OpenAPI 3.1）**：覆盖私有化控制台与上层公有云对接统一契约，包含认证与 STS、工作空间/用户管理、规格定价与用量统计、容量与队列、四类存储 CRD（加系统盘共五维存储）、镜像构建、资产目录、共享/专属网关与网络访问策略、开发机·训练·推理与实验模块 |
| **集群底座** | [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 部署指南 (`deployment/operator-integration.md`)](./deployment/operator-integration.md) | GPU/RDMA/CSI/Cilium/Kueue 单调度器混部基础设施准备与 `charts/kp-cluster` 算力底座安装 |
| **Day-2 运维** | [生产高可用运维、GPU 节点故障自愈与升级灾备指南 (`deployment/production-operations-and-ha.md`)](./deployment/production-operations-and-ha.md) | 单集群无状态 API 网关与 Operator 高可用滚动升级、GPU 硬件故障自愈闭环与 `etcd`/存储灾备 |

## 3. 用户使用指南（User Guide）

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [（一）端到端 AI 工作流快速上手](./user-guide/quickstart.md) | `kpctl` CLI 与 REST API 双视角：走通开发调试 → 快照转镜像 → 多机训练 → 在线推理零数据迁移闭环 |
| [（二）工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md) | 单一 `Workspace` 隔离与 `computeQuotas`/`subQueues`、四类供给 `ResourcePool`、离散节点槽位实时可启动数、四级 RBAC、显式物理配额与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 工作守恒队列 |
| [（三）交互式开发机 (`DevBox`)](./user-guide/devbox.md) | 统一承载 CPU 与 GPU 规格，纯 CPU 池离卡准备数据、无特权持久化用户环境目录、挂起释放算力、网络块盘安全跨节点/跨池改配与 `KP_CPUSET` |
| [（四）分布式训练、任务组与千卡压测](./user-guide/training.md) | 标准无头服务 FQDN 协商、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `PodGroup` 成组准入与统一单调度器混部、`maxRetries` 与坏节点排除续训、`preemptible` Spot 抢占混部、串行/并行 `TrainJobGroup` 与阶梯压测 |
| [（五）推理服务部署、灰度升级与弹性扩缩容](./user-guide/inference.md) | 单机与跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 显存分片推理、30m `StartupProbe` 冷启动保护、优雅排空滚动升级（`Rollout`）、Cron 定时缩零（`spec.schedule`）及 `GatewayRoute` 对外暴露 |
| [（六）存储、镜像中心、资产目录与 MCP 接入](./user-guide/storage-image-catalog.md) | 四类存储卷挂载、静态 `kp-fileagent` 流式传文件、主空间统一提交的五模 `ImageBuild`、`Catalog` 版本物化与 `kpctl mcp serve` |
| [（七）计算负载日志检索、GPU/LLM 监控与故障归因诊断](./user-guide/observability-and-diagnostics.md) | 多 Rank 与崩溃前历史轮次（`attempt`）日志流、GPU/RDMA 与 LLM `TTFT`/`ITL`/`KV-Cache` 指标、Grafana 接入与硬件异常脱敏归因 |

## 4. 子模块详细架构设计

| 演进分层 | 设计文档路径 | 核心架构设计与边界要点 |
| :--- | :--- | :--- |
| **核心计算** | [交互式开发机设计 (`modules/devbox`)](./design/devbox.md) | 统一承载 CPU/GPU 规格与跨池改配、持久化用户环境目录、运行态安全 `resize` 与 RWO 卷解绑重建、注入 `50%` 共享内存与真实活跃度探测 |
| **核心计算** | [分布式训练与压测设计 (`modules/train`)](./design/train.md) | 标准无头服务 FQDN 协商、Kueue `PodGroup` 成组准入与统一 `kube-scheduler` 混部、单点失败全组秒级止损与 `maxRetries` 整组续训、`TrainJobGroup` 与 `BenchmarkSuite` |
| **核心计算** | [推理服务设计 (`modules/infer`)](./design/infer.md) | 兼容单机与 LeaderWorkerSet 多机显存分片推理、`StartupProbe` 冷启动保护、`preStop` 排空滚动升级与 Cron 定时缩零（双子服务 Canary / HPA 为保留演进契约） |
| **配套底座** | [统一 Kueue 逻辑保底资源池、Spot 瀑布流与潮汐调度设计 (`kueue-logical-pool`)](./design/kueue-logical-pool.md) | **推荐总体底座**：零物理节点硬绑定、三元互斥节点标签、内部投影统一 `Cohort`（N+1 热备与潮汐单点容量收口）、`Workspace` 逻辑保底与内建双队列（`ondemand`/`spot`）+ 可选 `subQueues`、`maxPriorityThreshold: -100` 单向抢占、工作负载默认队列化与真实供给计量归因 |
| **配套底座** | [工作空间与算力池化设计 (`modules/workspace`)](./design/workspace.md) | 单一 `Workspace` 合并原 Tenant/Workspace 概念：池选择器防绕过、`spec.network` 与 `maxDedicatedGateways`、本地 `Startable` 投影与基于 `computeQuotas`/`subQueues` 的 Kueue `v1beta2` 队列借用 |
| **配套底座** | [资源组分级治理与抢占混部设计 (`resource-group`)](./design/resource-group.md) | `Provisioning` 分层供给、`NodeSelector`/`Taint` 节点分组、同构弹性池自动生成（`elastic-*`）、抢占式任务（`kp-spot-opportunistic` + `reclaimWithinCohort`） |
| **配套底座** | [潮汐资源池与昼夜跨集群调度设计 (`tidal-resource-pool`)](./design/tidal-resource-pool.md) | 早出晚归节点物理隔离（`Availability: Tidal`）、`PreDrain`/`Draining`/`PoolDrained` 状态机、Kueue 动态配额与 Multi-Flavor 溢出、`TrainJob`/`RLJob` 优雅存盘暂停与自动续训，以及与常规 Spot 的三维正交模型 |
| **配套底座** | [存储管理设计 (`modules/storage`)](./design/storage.md) | 四类存储 CRD（`SharedVolume`/`CloudDisk`/`ObjectMount`/`PublicData`）建模：动态 PVC + `SubPath` 租户隔离、系统盘解耦及 DevBox GeeseFS Native Sidecar 直挂 |
| **配套底座** | [镜像船坞与构建设计 (`modules/image`)](./design/image.md) | 主空间统一提交的五模 `ImageBuild`（`BuildKit`/`Snapshot`/`Import`/`Commit`/`BaseImageScript`）、集群级 `ImageRegistry` + 空间级 `ImageRepository`、Harbor 配额与级联 GC、节点预热 `ClusterImage` |
| **配套底座** | [模型与数据集目录设计 (`modules/catalog`)](./design/catalog.md) | 不可变版本目录与校验字段、公共资产跨空间只读共享、物化条件追踪与防碎片调度 |
| **配套底座** | [网络与对外服务网关设计 (`modules/gateway`)](./design/gateway-and-network.md) | 共享/专属 `SSHGateway` & `HTTPGateway`、端口映射 `SSHRoute` + `pkg/sshacl` ACL、七层 [Gateway API](https://gateway-api.sigs.k8s.io/) `GatewayRoute`（`/v1/auth/verify`）、`NetworkAccessPolicy` 与静态 `kp-fileagent` |
| **配套底座** | [可观测性子模块与边缘查询网关设计 (`modules/observability`)](./design/observability.md) | 四维伴随式观测信号、持 15m Ed25519 STS 直连边缘 `kp-o11y-gateway`（离线验签 + AST 强注入命名空间，**规划设计**） |
| **配套底座** | [资源计量设计 (`modules/metering`)](./design/metering.md) | 单集群不可变物理 `UsageRecord` + `UsageRecordStatus`（覆盖 `gpu-hour`/`cpu-hour`/`storage-gib-hour`/`sandbox-second`/`gateway-hour` 与零 `float64`，严格零定价；商业定价与扣费由 [`kubeport-cloud`](../kubeport-cloud/README.md) 承担） |
| **API Server 与客户端** | [API Server 与客户端设计 (`apiserver/` & `cli/`)](./design/apiserver-and-clients.md) | **零库无状态单集群网关 + 内置 Inspector**：Trusted JWKS + API Key/OIDC 认证、RBAC 模拟、Ed25519 STS、24h 内存幂等缓存、内置 `/` & `/docs` Inspector 及 `kpctl`/MCP（完整 React 控制台归属 [`kubeport-cloud`](../kubeport-cloud/README.md)） |
| **实验前瞻** | [实验性：后训练强化学习架构设计 (`modules/rl`)](./design/experimental-rl.md) | Rollout + Sandbox Env + Trainer 三角色协同、权重同步契约、`preemptible` 抢占式混部与规划中的多角色联合准入防死锁 |
| **实验前瞻** | [实验性：高密度安全沙箱架构设计 (`modules/sandbox`)](./design/experimental-sandbox.md) | gVisor/Kata 常驻温池、CAS 原子申领与用完即毁、`template-hash` 注解滚动刷新与规划中 `sandbox-agent` 守护演进 |

# KubePort 文档中心导航索引

欢迎查阅 **KubePort** 云原生 AI 算力底座技术文档库（全套共 29 份架构、部署、接口、运维、使用与子模块设计文档）。本项目基于计算机系统与大规模分布式调度的**第一性原理**构建，采用 **CQRS（命令查询职责分离）双平面架构**：
- **标准推荐集成路径（覆盖 90% 第三方业务与平台团队）**：直接对接 **`kp-hub` 统一 REST / ConnectRPC 接口**，一站式获得多集群算力编排、旁路 `kube-apiserver` 的高并发可观测性查询，以及基于 PostgreSQL / ClickHouse 的亚秒级计量聚合（同时内置 Web 控制台与 `kpctl` 客户端支撑独立全栈部署与演示）；
- **底层内核集成路径（面向 10% 自有监控与数仓底座的基础设施团队）**：算力集群侧的 Kubernetes Operator 套件（`charts/kp-cluster`）与零依赖 `apis/` 子模块保持 100% 断网闭环自治；
- **机制与商业策略彻底解耦**：全栈不内置任何默认免费功能、赠送额度或套餐折扣等产品侧策略。

## 1. 按读者角色推荐阅读路线

- **第三方业务平台集成工程师（主推对接 `kp-hub`）**：
  1. [总体架构设计](./architecture/overview.md) $\rightarrow$ 2. [第三方平台对接 `kp-hub` 统一 API 参考规范](./deployment/api-integration-reference.md) $\rightarrow$ 3. [`kp-hub` 统一平台部署与可观测性底座配置](./deployment/standalone-and-demo.md)
- **智算集群 SRE 与平台安全架构师**：
  1. [多租户零信任安全模型与准入控制设计](./architecture/security-and-admission.md) $\rightarrow$ 2. [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./deployment/production-operations-and-ha.md) $\rightarrow$ 3. [子项目导入与 12 项深度工程改进总账本](./design/legacy-migration-and-gap-analysis.md)
- **底层 K8s 基础设施团队（仅集成单集群 Operator 内核）**：
  1. [底层 Kubernetes Operator 独立部署指南](./deployment/operator-integration.md) $\rightarrow$ 2. [各子模块详细设计与边界加固规范](#4-子模块详细架构设计含前身子项目导入缺失补齐与边界改进)
- **算法工程师与 AI Agent 开发者**：
  1. [端到端 AI 工作流快速上手](./user-guide/quickstart.md) $\rightarrow$ 2. [开发机与轻量工作台](./user-guide/devbox-and-aicoder.md) $\rightarrow$ 3. [分布式训练与压测](./user-guide/training.md) $\rightarrow$ 4. [推理服务部署](./user-guide/inference.md) $\rightarrow$ 5. [日志检索、GPU/LLM 监控与故障诊断](./user-guide/observability-and-diagnostics.md)

## 2. 总体架构、安全与部署运维指南

| 文档分类 | 文档名称 | 核心内容概要 |
| :--- | :--- | :--- |
| **总体架构** | [总体架构设计 (`architecture/overview.md`)](./architecture/overview.md) | 四大第一性原理公理、CQRS 读写分离双平面、双轨集成选型矩阵、13 个 API 组全景 |
| **安全与准入** | [多租户零信任安全模型与准入控制 (`architecture/security-and-admission.md`)](./architecture/security-and-admission.md) | 禁裸 Pod 铁律、Validating Webhook / CEL 六条准入校验规则、静态 PV 根路径隔离、可观测 AST 语法树沙箱 |
| **标准部署** | [部署指南（一）：`kp-hub` 统一平台部署与可观测底座配置 (`deployment/standalone-and-demo.md`)](./deployment/standalone-and-demo.md) | **主力推荐**：[DCGM](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 配置、计量数据库挂载、`Direct`/`Tunnel` 集群接入与本地演示 |
| **API 参考** | [第三方平台对接 `kp-hub` 统一 API 参考规范 (`deployment/api-integration-reference.md`)](./deployment/api-integration-reference.md) | 认证与上下文 Header、幂等键与自愈错误包络、编排 CRUD、高频日志/指标/PromQL 与计量分页对账完整契约 |
| **内核部署** | [部署指南（二）：底层 Kubernetes Operator 独立部署指南 (`deployment/operator-integration.md`)](./deployment/operator-integration.md) | 面向自有监控与数仓的底层团队：仅部署 `charts/kp-cluster`、`apis` Go 子模块对接与 72h Outbox 消费 |
| **Day-2 运维** | [生产高可用运维、GPU 故障自愈与升级灾备指南 (`deployment/production-operations-and-ha.md`)](./deployment/production-operations-and-ha.md) | 控制面零中断滚动升级、GPU Xid/ECC/RDMA 故障“先打污点再续训”闭环、etcd 防护与计量账本 PITR 重放灾备 |

## 3. 用户使用指南（User Guide）

| 文档名称 | 核心内容概要 |
| :--- | :--- |
| [（一）端到端 AI 工作流快速上手](./user-guide/quickstart.md) | `kpctl` CLI 与原生 K8s YAML 双视角：走通开发调试 → 快照转镜像 → 多机训练 → 在线推理零数据迁移闭环 |
| [（二）租户工作空间、算力资源池与队列管理](./user-guide/workspace-and-resources.md) | 四类物理资源池、离散节点槽位实时可启动数、四级 RBAC、显式物理配额与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 工作守恒队列 |
| [（三）交互式开发机 (`DevBox`) 与轻量工作台 (`AICoder`)](./user-guide/devbox-and-aicoder.md) | 纯 CPU 池工作台离卡准备数据、无特权持久化用户环境目录、挂起释放算力、网络块盘安全跨节点 `0-GPU` 改配与 `KP_CPUSET` |
| [（四）分布式训练、任务组与千卡压测](./user-guide/training.md) | 标准无头服务 FQDN 协商、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度、`maxRetries` 整组续训、`maxParallelism` 网格实验与阶梯压测 |
| [（五）推理服务部署、灰度升级与弹性扩缩容](./user-guide/inference.md) | 单机与跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 显存分片推理、30m `StartupProbe` 冷启动保护、双 Service 金丝雀切流与零副本伸缩 |
| [（六）存储、镜像中心、资产目录与 MCP 接入](./user-guide/storage-image-catalog.md) | 四类存储卷挂载、按需唤醒流式传文件、主空间统一提交的四模 `ImageBuild`、两阶段原子校验 `Catalog` 与 `kpctl mcp serve` |
| [（七）计算负载日志检索、GPU/LLM 监控与故障归因诊断](./user-guide/observability-and-diagnostics.md) | 多 Rank 与崩溃前历史轮次（`attempt`）日志流、GPU/RDMA 与 LLM `TTFT`/`ITL`/`KV-Cache` 指标、Grafana 接入与硬件异常脱敏归因 |

## 4. 子模块详细架构设计（含前身子项目导入、缺失补齐与边界改进）

| 演进分层 | 设计文档路径 | 前身子项目导入与关键边界改进要点 |
| :--- | :--- | :--- |
| **总览与改进账本** | [前身子项目导入、缺口补齐与 12 项工程改进总表](./design/legacy-migration-and-gap-analysis.md) | 子项目映射表、历史标签迁移脚本 `hack/migrate-from-legacy.sh` 及 **P0–P2 全模块设计缺陷改进总账本** |
| **核心计算** | [交互式开发机与轻量工作台设计 (`modules/devbox`)](./design/devbox.md) | 导入 `wutz/devpilot`：修正伪 Overlay 挂载、修复运行态 `resize` 静默失效与 RWO `Multi-Attach` 死锁、注入 `50%` 共享内存与真实活跃度探测 |
| **核心计算** | [分布式训练与压测设计 (`modules/train`)](./design/train.md) | 导入 `wutz/trainpilot`：修复无头服务 DNS 解析、修复 Volcano `minResources` 假值死锁、实现单点失败全组秒级止损与 `maxRetries` 整组续训 |
| **核心计算** | [推理服务设计 (`modules/infer`)](./design/infer.md) | 重构简化 `wutz/inferpilot`：修复升级全量删 Pod 断流与 LWS 双重建卡缺陷，补齐 `StartupProbe`、`preStop` 排空与双子服务 Canary 切流 |
| **配套底座** | [租户工作空间与算力池化设计 (`modules/workspace`)](./design/workspace.md) | 导入 `wutz/workspace`：修复 `ResourcePool` 选择器/污点绕过漏洞，补齐零信任东西向网络策略与本地 `Startable` 状态投影 |
| **配套底座** | [存储管理设计 (`modules/storage`)](./design/storage.md) | 修复集群级 `SharedVolume`/`PublicData` 跨空间无 PVC 断链，将租户目录隔离物理下沉至静态 PV 根路径堵死 `SubPath` 越权，统一 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 挂载 |
| **配套底座** | [镜像船坞与构建设计 (`modules/image`)](./design/image.md) | 导入 `imagedock` / `wutz/imagebuild`：消除 `{workspace}-build` 提交空间分裂，引入 CSI `VolumeSnapshot` 一致性克隆与 `/dev/termination-log` 结果回传 |
| **配套底座** | [模型与数据集目录设计 (`modules/catalog`)](./design/catalog.md) | 导入 `wutz/modeldock`：消除 `MustParse` Panic，实现 `.staging` + SHA-256 两阶段原子物化、公共资产跨空间只读投影与 GPU 节点反亲和防碎片 |
| **配套底座** | [网络与对外服务网关设计 (`modules/gateway`)](./design/gateway-and-network.md) | 导入 `wutz/sshgateway` 与 `wutz/fileserver`：消除 `SSHRoute` 并发抢端口竞态，补齐七层 [Gateway API](https://gateway-api.sigs.k8s.io/) 路由与 `kp-fileagent` 空闲缩至 0 |
| **配套底座** | [可观测性子模块与查询网关设计 (`modules/observability`)](./design/observability.md) | 四维伴随式观测信号、旁路 APIServer 的 `kp-o11y-gateway`（AST 强制注入租户标签）与三层混合查询接口 |
| **配套底座** | [资源计量与归档查询库设计 (`modules/metering`)](./design/metering.md) | 重设计 `wutz/kubemeter`：增加删除前强制结清钩子消灭 `<5m` 短任务漏计，精确界定 `PodScheduled → FinishedAt`，72h Outbox 归档 PostgreSQL/ClickHouse |
| **统一网关** | [统一 API 网关与客户端设计 (`hub/` & `cli/`)](./design/hub-and-clients.md) | 推荐第三方标准集成入口：整合无状态 CRD 编排、高频可观测流式转发与计量数据库查询，内嵌 Web 控制台与 `kpctl`/MCP |
| **实验前瞻** | [实验性：后训练强化学习架构设计 (`modules/rl`)](./design/experimental-rl.md) | 修复共享卷派生名断链，补齐 Kueue 多角色联合原子准入防死锁与策略权重原子重命名发布 |
| **实验前瞻** | [实验性：高密度安全沙箱架构设计 (`modules/sandbox`)](./design/experimental-sandbox.md) | 修复 `sandbox-agent` PID 1 入口守护启动与僵尸进程收割，保留镜像原生 `PATH` 并按 `template-hash` 滚动刷新空闲热池 |

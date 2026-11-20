# 前身子项目导入映射与模块设计缺口补齐总表

本文档对照合仓前的子项目矩阵规划清单，系统盘点各历史独立代码库向 `kubeport` 模块化单仓的导入映射关系、当前实现成熟度评估，以及基于第一性原理与 CQRS 读写分离原则完成的架构补齐结论（含新增可观测性子模块与计量数据库归档设计）。

## 1. 架构合仓背景与双轨集成定位

合仓前的租户、开发机、训练、推理、存储、镜像、网关与计量分散在多个独立子项目中（使用 `*.wutz.dev` / `*.wutz.io` API 组）。合仓后的 `kubeport` 从分布式系统与大规模生产负载的**第一性原理**出发，确立四条核心架构边界：

1. **CQRS 读写分离与双轨第三方集成定位**：
   - **推荐标准路径（对接 `kp-hub` 统一 REST / ConnectRPC 接口，覆盖 90% 第三方团队）**：考虑到可观测性（日志流、GPU/RDMA/LLM 监控曲线）的高频并发查询会压迫 `kube-apiserver`，且海量小时级计量流水（单集群每月百万级记录）必须从关系型/分析型数据库（PostgreSQL / ClickHouse）索引查询，**强烈推荐第三方业务平台直接对接 `kp-hub` 统一网关接口**，一站式获得多集群编排、旁路加速可观测性与数据库级毫秒计量聚合。
   - **底层内核路径（仅部署 `charts/kp-cluster` 对接 K8s CRD，面向 10% 基础设施团队）**：算力集群侧的 Kubernetes Operator 套件与零依赖 `apis/` 子模块依然保持 100% 断网闭环自治；已有成熟多集群 K8s 管控面、全局监控中心与自研计费数仓的底层团队可仅集成 Operator。
2. **基础设施机制（Mechanism）与商业产品策略（Policy）严格剥离**：无论是算力集群 Operator 还是中心 `kp-hub`（含计量归档库），均只负责确定性物理资源编排、客观遥测信号与物理消耗事实统计；**绝不内置任何产品侧商业规则**（无默认免费功能、无赠送额度、无套餐折扣或欠费停机逻辑）。
3. **高频遥测与长周期账单不滞留 etcd**：可观测性时序指标与历史归档日志存储在算力集群 [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) 与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)（或 Prometheus / Loki）并经 `kp-o11y-gateway` 旁路读取；计量 `UsageRecord` CR 在 etcd 中仅作为短周期（如 72 小时）断网防丢 Outbox 缓冲，异步落库至 PostgreSQL / ClickHouse 后自动 GC。
4. **主干交付与实验前瞻分层**：当前核心交付聚焦**开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座（含可观测性与计量）**；**强化学习（`rl`）与安全沙箱（`sandbox`）**作为实验性（Experimental）功能提前完成架构设计并支持按需裁剪。

## 2. 前身子项目导入映射与设计补齐全景矩阵

| 领域分类 | 原规划子项与前身子项目 | 合仓前状态评估 | KubePort 对应模块与 API Group | 当前状态 | 第一性原理重构与缺失补齐说明 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **租户** | 工作空间（`wutz/workspace`：网络隔离、实例规格、资源池化、资源配额、资源队列） | 已实现核心包（[instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype)、[kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf)、[harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor)） | `modules/workspace`<br>`workspace.scclabs.dev/v1alpha1` | 核心控制器已实现；网络策略自动渲染待落地 | 详见 [租户工作空间设计](./workspace.md)：导入离散槽位可启动数算法与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 队列映射，**补齐基于 [Cilium](https://docs.cilium.io/en/stable/) / NetworkPolicy 的零信任东西向隔离设计** |
| **计算（核心）** | 开发机（`wutz/devpilot`） | 初步完备，待深度测试验证 | `modules/devbox`<br>`devbox.scclabs.dev/v1alpha1` | `DevBox` 与 `AICoder` 已实现并通过 E2E | 详见 [开发机与轻量工作台设计](./devbox.md)：基于算存解耦原语构建持久化 `upper/` 系统盘、挂起释放算力、`0-GPU` 纯 CPU 改配、cgroup v2 `CPUSet` 透传与三层验证矩阵 |
| **计算（核心）** | 训练任务（`wutz/trainpilot`） | 初步实现，待深度测试验证 | `modules/train`<br>`train.scclabs.dev/v1alpha1` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` 已实现 | 详见 [分布式训练与压测设计](./train.md)：统一 DNS Rendezvous 与 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度，**补齐交换机拓扑亲和、硬件故障隔离续训与千卡阶梯压测矩阵** |
| **计算（核心）** | 推理服务（`wutz/inferpilot`） | 初步设计，待完善设计简化依赖 | `modules/infer`<br>`infer.scclabs.dev/v1alpha1` | `InferService` 已实现（零强制外部网格） | 详见 [推理服务设计](./infer.md)：**大幅简化依赖**（有序独立 Pod + 可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) + 可选 [llm-d](https://llm-d.ai/docs/architecture)），支持零副本释放显存与灰度升级 |
| **存储（配套）** | 全闪存储管理（复用 PVC）+ 对象存储挂载 | **待研究缺口 / 待调研** | `modules/storage`<br>`storage.scclabs.dev/v1alpha1` | 四类存储 CRD 已定义，`SharedVolume`/`CloudDisk`/`PublicData` 已实现 | 详见 [存储管理设计](./storage.md)：**专项补齐裸用原生 PVC 六大能力缺口增强设计，以及 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 节点本地 NVMe 读缓存挂载架构** |
| **存储（配套）** | 镜像管理与构建（基于 [Harbor](https://goharbor.io/)，原 `imagedock` / `wutz/imagebuild`） | **待设计统一接口** | `modules/image` + `cmd/image-helper`<br>`image.scclabs.dev/v1alpha1` | 四类 CRD 与四模构建已实现并通过 E2E | 详见 [镜像船坞与构建设计](./image.md)：导入 [imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild)，统一四模 `ImageBuild`、免运行时特权快照导出、声明式物理配额与末位标签级联 GC |
| **存储（配套）** | 模型管理（`wutz/modeldock`）+ 数据集管理 | 模型初步实现；**数据集待调研** | `modules/catalog`<br>`catalog.scclabs.dev/v1alpha1` | `Model`/`ModelVersion` 与 `Dataset`/`DatasetVersion` 已实现 | 详见 [模型与数据集目录设计](./catalog.md)：统一不可变版本快照与离卡纯 CPU 异步物化原语，**补齐多阶段训练数据集版本化与 SHA-256 校验去重** |
| **网络（配套）** | SSH 网关（`wutz/sshgateway`）+ 文件服务（`wutz/fileserver`）+ HTTP 网关 | SSH/文件初步实现；**HTTP 缺失设计** | `modules/gateway` + `cmd/kp-fileagent`<br>`gateway.scclabs.dev/v1alpha1` | `SSHGateway`/`SSHRoute` 与 `kp-fileagent` 已实现 | 详见 [网络与对外服务网关设计](./gateway-and-network.md)：导入 [sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway)，**专项补齐 Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 七层南北向双栈路由规范** |
| **可观测（新增配套）** | 计算负载伴随式日志、GPU/RDMA/LLM 监控指标与硬件故障归因 | **原规划缺失，本次专项新增设计** | `modules/observability` + `kp-o11y-gateway`<br>`o11y.scclabs.dev/v1alpha1` | `hub/stream.go` 仅含基础单 Pod 实时流；**完整模块与查询网关已完成设计规划** | 详见 [可观测性子模块设计](./observability.md)：**新增规划**双态多 Rank 日志、[DCGM](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [vLLM](https://docs.vllm.ai/en/latest/design/metrics/) 标准化指标、节点硬件故障归因及旁路 APIServer 的 `kp-o11y-gateway` 双模接口 |
| **计量（配套）** | 计量系统（`wutz/kubemeter`） | **需要重新设计** | `modules/metering` + `kp-hub` 归档库<br>`metering.scclabs.dev/v1alpha1` | 集群侧整点窗口 `Collector` 已实现；**中心 DB 归档与 GC 已完成设计升级** | 详见 [资源计量与归档库设计](./metering.md)：集群 `UsageRecord` CR 作 72h 防丢 Outbox 缓冲，增量同步至 PostgreSQL / ClickHouse 支撑 `kp-hub` 毫秒级多维聚合查询并定期 GC etcd |
| **实验前瞻** | 后训练强化学习（`rl`）+ 高密度安全沙箱（`sandbox`） | **提前架构设计（实验性）** | `modules/rl` + `modules/sandbox`<br>`{rl,sandbox}.scclabs.dev/v1alpha1` | 实验版原型已落地，支持 Helm 独立开关 | 详见 [强化学习架构设计](./experimental-rl.md) 与 [安全沙箱架构设计](./experimental-sandbox.md)：三角色异构协同与 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/)/[Kata](https://katacontainers.io/) 常驻热池 CAS 领用 |
| **统一 API 平面** | 多集群统一网关与客户端（`hub` / `cli` / `web`） | **升级为推荐第三方标准集成面** | `hub/` + `cli/` + `web/`<br>`cluster.scclabs.dev/v1alpha1` | 控制透传、控制台与 `kpctl`/MCP 已实现；可观测旁路与计量 DB 待接入 | 详见 [统一 API 网关与客户端设计](./hub-and-clients.md)：整合无状态 CRD 编排、高频可观测旁路与计量数据库查询，同时服务第三方平台接入与独立部署演示 |

## 3. 历史遗留标签平滑迁移机制

原独立子项目使用 `workspace.wutz.io/*` 标签，`kubeport` 统一收敛至 `*.scclabs.dev`（见 `apis/wellknown/labels.go`），同时直接作为可观测采集器（[vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/) / Prometheus Relabeling）与计量采集器的唯一关联维度：
- `workspace.scclabs.dev/name`（兼容旧 `workspace.wutz.io/name`）
- `workspace.scclabs.dev/resource-pool`（兼容旧 `workspace.wutz.io/resource-pool`）
- `workspace.scclabs.dev/instance-type`（兼容旧 `workspace.wutz.io/instance-type`）
- `kubeport.scclabs.dev/workload-kind`（统一取值为 `devbox` / `aicoder` / `train` / `infer` / `rl` / `sandbox` / `imagebuild`）

存量集群升级可执行幂等脚本 `hack/migrate-from-legacy.sh --apply` 原地补齐新标签。

## 4. 后续核心工程演进清单

1. **落地 `modules/observability` 与 `kp-o11y-gateway`**：实现 `ObservabilityConfig` / `AlertRule` 调谐器，部署基于 PromQL/LogsQL 语法树强制注入 `namespace="{ws}"` 的集群侧无状态查询网关，并在 `kp-hub` 打通旁路流式转发与 `kpctl top / diagnose` 子命令。
2. **落地 `kp-hub` 计量数据库 Ingestor 与集群 Outbox GC**：在 `kp-hub` 接入 PostgreSQL / ClickHouse 存储适配器替代全内存 `List(Limit: 5000)`，并在 `modules/metering` 增加已归档过期 `UsageRecord` CR 的定期回收器。
3. **补齐租户网络策略、对象存储 CSI 卷派生与七层 `HTTPRoute` / Cron 缩容控制器**：按对应模块设计文档逐项闭环。

# KubePort — 云原生 AI 算力编排底座（极简无状态单集群架构）

**KubePort** 是一套从计算机系统与大规模分布式调度**第一性原理**构建的云原生 AI 算力基础设施单仓（Modular Monorepo）。`kp-apiserver` 同时面向**私有化部署**（内置 Web 控制台、单一 `Workspace` 多租户治理、用户管理及按规格参考定价使用统计）与**对外 API 交付**（供上层公有云/商业产品无头对接，原始物理计量流水不含商业计费），坚持**极简无状态单集群交付与单一 `Workspace` 隔离模型**：

- **单一部署形态：单集群一体化部署（零外部数据库 · 零反向隧道）**——在一个 Kubernetes / K3s 集群中部署 `charts/kp-cluster`（开启 `api.enabled=true`），即可开箱获得 **11 个零横向耦合的自治 Operator 执行引擎 + 无状态 REST API 服务与内嵌 Web 控制台（`kp-apiserver`）+ 基于 Ed25519 STS 离线验签的直连边缘数据面**；
- **统一租户/项目原语：单一 `Workspace`**——每个 `Workspace` 对应一个 Kubernetes Namespace、RBAC 成员权限、资源池/存储池白名单、配额上限（含 `spec.quota.maxDedicatedGateways`）、工作空间网络出站与网关访问策略（`spec.network`）、Kueue 借用共享组（`spec.cohort`）以及上层商业元数据透传（`spec.externalLabels`）。

## 核心架构定位与唯一对外集成入口

1. **双场景无状态单集群 API Server + 内嵌控制台（`kp-apiserver`，通过 `charts/kp-cluster` `api.enabled=true` 部署）**
   - **私有化部署（内置 Web 控制台）**：支持两级平台权限——**平台管理员（`platform_admin`）**统一管理 `Workspace`、用户账号（`/v1/users`）、集群基础设施，并在「管理 → 用量与定价 → 实例规格与定价」统一维护 `InstanceType`（Operator 自动探测节点硬件切分、`isResourceSpec` 整机资源规格标记及主流公开云渠道参考单价一键同步 `/v1/pricing?action=sync`，含 Azure Retail Prices / RunPod / SkyPilot + 实时汇率，并将定价规则持久化至 `BillingRule` CRD）；**普通用户（`user`）**在授权 `Workspace` 内依 `owner`/`admin`/`member`/`viewer` RBAC 使用开发机、训练、推理、沙箱与存储服务，并通过 `/v1/metering` 查看按实例规格汇总的消耗与估算费用（`byInstanceType`）；
   - **对外提供无头 REST API（供上层公有云产品对接）**：可通过 `--enable-console=false` 关闭控制台，对外暴露 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1（`GET /v1/openapi.json`）、15 分钟 Ed25519 STS 签发（`POST /v1/sts/token` + `/.well-known/jwks.json`）、不透明业务标签透传（`externalLabels`）以及**不含定价字段的纯物理计量 Outbox（`/v1/metering/records`）**；
   - **极简零外置依赖**：无需 PostgreSQL、Redis、Kafka、`ManagedCluster` CRD 或反向隧道；专注单集群开箱即用与标准 REST `/v1` 契约。
2. **自治执行面与直连数据面（`charts/kp-cluster` 11 个模块 Operator）**
   - 11 个 `*.scclabs.dev/v1alpha1` 模块化 Operator（共 33 个 CRD）负责算存编排与集群内零信任隔离（底层 `kube-apiserver` 不对外暴露）；
   - SSH、在线推理、流式文件与日志/指标大带宽流量直连集群边缘网关，旁路 API Server 零中转瓶颈。

## 模块全景与演进成熟度

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 核心基础设施原语概述 | 演进阶段 |
| :--- | :--- | :--- | :--- |
| **无状态 API Server 与客户端** | • **API Server 与控制台 (`apiserver/` · `/v1` & `/api/v1`)**<br>• **`kp-apiserver` / `web` / `kpctl`** | • 无状态单集群 REST API Server（零外置 DB / 零隧道）、per-caller RBAC 模拟、`/v1/auth/verify` 边缘转发鉴权、Ed25519 STS + `/.well-known/jwks.json`、24h 内存幂等缓存、内嵌 Web 控制台与 `kpctl` / MCP（支持多上下文 `kpctl config` 切换集群） | **当前主力交付 (Core)** |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • **算存状态正交解耦**：`DevBox` 统一承载 CPU 与 GPU 实例规格，网络块盘持久化环境目录、挂起释放 100% 算力、安全跨节点与跨池改配<br>• **原子协同与快速止损**：`TrainJob` 标准无头服务 FQDN、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/run/plain_pods/) `PodGroup` 精确资源乘积成组准入、8 卡 RDMA 直通、`preemptible` Spot 抢占混部、坏节点排除续训、`TrainJobGroup` 串行/并行实验编排与 `BenchmarkSuite` 阶梯压测<br>• **冷启动保护与分片滚动升级**：`InferService` 30m `StartupProbe` 保护、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片、优雅排空滚动升级（Rollout）与 Cron 定时缩零（`spec.schedule`） | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 单一 `Workspace` 隔离与 RBAC、`spec.network` 出入站与网关策略、同构硬件自动探测合成 `elastic-*` 池与 4 级 `PriorityClass`、离散节点可启动数 `Startable` 与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `spec.cohort` / LocalQueue 工作守恒队列<br>• 租户子目录隔离并行卷 `SharedVolume`、网络全闪 `CloudDisk`、DevBox 内置 GeeseFS Native Sidecar 直挂 `ObjectMount`、跨空间只读 `PublicData` 与 `kp-fileagent`<br>• 节点预热 `ClusterImage`、[Harbor](https://goharbor.io/) 声明式配额与末位标签级联 GC、五模 `ImageBuild` 与 `Catalog` 资产目录<br>• 共享/专属 `SSHGateway` & `HTTPGateway`、端口映射 `SSHRoute` + `pkg/sshacl` ACL、Gateway API 统一 `GatewayRoute`、`NetworkAccessPolicy`（`CiliumNetworkPolicy` + 元数据 SSRF 防护）；`metering.scclabs.dev` 的 `UsageRecord`/`BillingRule` 精确计量（含 `sandbox-second` 与 `gateway-hour`；外部可观测栈规划见 `docs/design/observability.md`） | **当前主力交付与规划配套 (Core)** |
| **实验前瞻功能** | • **强化学习 (`rl.scclabs.dev`)**<br>• **安全沙箱 (`sandbox.scclabs.dev`)** | • `RLJob`：解耦 Rollout + Sandbox Env + Trainer 三角色池、权重同步契约与抢占式执行（`preemptible`）<br>• `SandboxPool` / `SandboxClaim`：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 的常驻热池、CAS 百毫秒领用与用完即毁隔离 | **实验性提前设计 (Experimental)** |

## 快速开始

```console
# 编译全部控制面二进制、内嵌前端控制台与 kpctl 客户端
$ make build

# 本地单集群完整闭环验证：Workspace -> DevBox -> Snapshot 镜像固化 -> TrainJob -> InferService -> MCP Agent Loop
$ KEEP=1 ./hack/e2e/run.sh
```

## 完整文档导航（[`docs/`](./docs/README.md)）

- **架构、安全、部署与运维**
  - [总体架构设计（极简无状态单集群三层架构）](./docs/architecture/overview.md)
  - [多租户零信任安全模型与准入控制（RBAC 模拟 / STS / Webhook & CEL）设计](./docs/architecture/security-and-admission.md)
  - [部署指南（一）：单集群一体化部署与第三方 API 对接](./docs/deployment/standalone-and-demo.md)
  - [第三方平台对接 KubePort REST API 参考规范（Google AIP `/v1`）](./docs/deployment/api-integration-reference.md)
  - [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南](./docs/deployment/operator-integration.md)
  - [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./docs/deployment/production-operations-and-ha.md)
- **用户使用指南**
  - [（一）端到端 AI 工作流快速上手](./docs/user-guide/quickstart.md) · [（二）工作空间、算力池与队列](./docs/user-guide/workspace-and-resources.md) · [（三）交互式开发机 (`DevBox`)](./docs/user-guide/devbox.md) · [（四）分布式训练与千卡压测](./docs/user-guide/training.md) · [（五）推理服务部署与弹性伸缩](./docs/user-guide/inference.md) · [（六）存储、镜像、目录与 MCP 接入](./docs/user-guide/storage-image-catalog.md) · [（七）日志检索、GPU/LLM 监控与故障归因](./docs/user-guide/observability-and-diagnostics.md)
- **模块详细架构设计（`docs/design/`）**
  - 核心计算：[开发机 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座：[工作空间 (`workspace`)](./docs/design/workspace.md) · [资源组分级治理与抢占式混部 (`resource-group`)](./docs/design/resource-group.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外网关 (`gateway`)](./docs/design/gateway-and-network.md) · [可观测性 (`observability`)](./docs/design/observability.md) · [资源计量与按规格定价统计 (`metering`)](./docs/design/metering.md)
  - API Server 与实验前瞻：[API Server 与客户端设计 (`apiserver` & `kpctl`)](./docs/design/apiserver-and-clients.md) · [实验性：强化学习 (`rl`)](./docs/design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](./docs/design/experimental-sandbox.md)
- **研发规范**：[工程守则 (`AGENTS.md`)](./AGENTS.md) · [API Server 模块开发契约 (`apiserver/AGENTS.md`)](./apiserver/AGENTS.md)

## 研发构建与三级验证命令

```console
$ make generate manifests   # 生成 DeepCopy 代码并同步渲染 charts/kp-cluster/crds 与 RBAC
$ make lint                 # 运行 golangci-lint (含 depguard 跨模块零耦合静态防火墙检查)
$ make test                 # 第一层：纯函数与控制器单元测试 (支持 MOD=devbox 按模块加速)
$ make test-integration     # 第二层：基于 envtest 真实 APIServer + Chart CRDs 控制面集成测试
$ make e2e                  # 第三层：基于 Kind + Helm + 真实 Kubelet 端到端全闭环测试
```

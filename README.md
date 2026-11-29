# KubePort — 云原生 AI 算力编排底座（极简无状态单集群架构）

**KubePort** 是一套从计算机系统与大规模分布式调度**第一性原理**构建的云原生 AI 算力基础设施底座。主仓库严格聚焦**极简、零外部数据库、开箱即用的单集群算力执行面与无状态 REST API Server（`kp-apiserver`）**：

- **单一部署形态：单集群一体化部署（零外部数据库 · 零反向隧道）**——在一个 Kubernetes / K3s 集群中部署 `charts/kp-cluster`（开启 `api.enabled=true`），即可开箱获得 **11 个零横向耦合的自治 Operator（共 31 个 CRD）+ 无状态 REST API Server（`kp-apiserver`）+ 内嵌零构建 Cluster & OpenAPI 3.1 Inspector（`/` & `/docs`）+ 基于 Ed25519 STS 离线验签的直连边缘数据面**；
- **纯物理与 Kueue 逻辑队列原语**：单集群底座绝不内置商业钱包、定价表或用户库，专注提供确定性物理与逻辑调度能力——包含 **`ResourcePool`**（同构硬件分层供给、N+1 热备预留 `status.hotSpareGPU` 与昼夜潮汐状态机）、精确物理计量流水（`UsageRecord`，零单价/金额字段）、单一 **`Workspace`** 隔离单元（`spec.computeQuotas`、`spec.spotQuota`、`spec.subQueues`、内部统一根 `Cohort` `root-gpu-pool`、`spec.network`、`externalLabels`、`:suspend` 保盘冻结），以及可选 **`--trusted-jwks-url` / `--trusted-jwt-issuer`** 外部 JWT 身份委派验签。

## 核心架构定位与唯一对外集成入口

1. **无状态单集群 REST API Server + 内置开发调试控制台（`kp-apiserver`，通过 `charts/kp-cluster` `api.enabled=true` 部署）**
   - 统一对外暴露 Google AIP `/v1` RESTful JSON + **OpenAPI 3.1**（`GET /v1/openapi.json`），采用集群级无状态 AuthN + 最小权限 ServiceAccount 直连集群，多租户用户角色与 RBAC 鉴权统一上收至 `kubeport-cloud`；
   - 默认内嵌零构建单页 **Cluster & OpenAPI 3.1 Inspector**（`GET /` 与 `GET /docs`），供集群工程师在开发调试或私有单集群部署时免安装节点工具直接浏览实时集群库存、切换凭证与调试 `/v1/*` 接口（无头模式可通过 `--enable-console=false` 关闭）；
   - 支持集群 API Key（`--keys-file`）、Trusted JWKS JWT（`--trusted-jwks-url` / `--trusted-jwt-issuer`）或 `--allow-anonymous` 调试，提供 15 分钟 Ed25519 STS 签发（`POST /v1/sts/token` + `/.well-known/jwks.json`）和**零定价纯物理计量 Outbox（`/v1/metering` & `/v1/metering/records`）**。
2. **自治执行面与直连数据面（`charts/kp-cluster` 11 个模块 Operator · 31 个 CRD）**
   - 11 个 `*.scclabs.dev/v1alpha1` 模块化 Operator 负责算存编排与集群内零信任隔离（底层 `kube-apiserver` 不对外暴露）；
   - SSH、在线推理、流式文件与日志/指标大带宽流量直连集群边缘网关，旁路 API Server 零中转瓶颈。

## 多集群商业控制面与 Web 控制台（[`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud)）

多集群聚合、完整商业计费系统与完整版 React 管理控制台已彻底解耦并独立至仓库 **[`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud)**（独立 Go Module：`github.com/scclabs/kubeport-cloud`，基于 `chi/v5` + `Huma v2` + PostgreSQL，仅向下引入本仓库 `apis/` 契约并经 REST 对接单集群 `kp-apiserver`）：

- **统一 IAM 与 Ed25519 JWKS 委派**：集中账号/API Key 管理，签发 60 秒委派 JWT 直通多个单集群 `kp-apiserver`（零反向隧道）；
- **多集群聚合与透传代理**：集群注册与 `/v1/overview`、`/v1/inventory` 扇出聚合，`X-Kubeport-Cluster` 多集群透传代理；
- **工作空间内嵌钱包 + GPU 保底配额订购 + AI Gateway**：`Workspace` 嵌入式主钱包与成员子钱包划拨（`:transfer`）、公开云行情定价与增量去重扣费、`ResourcePoolOrder` 按天 GPU 保底配额下单（幂等 `PATCH Workspace.spec.computeQuotas`）、OpenAI 兼容 AI Gateway（`/ai/v1` + 按 Token 结算）以及完整 **React Web 控制台（[`kubeport-cloud/web`](https://github.com/scclabs/kubeport-cloud/tree/main/web)）**。

> 详见独立仓库文档：[`README.md`](https://github.com/scclabs/kubeport-cloud/blob/main/README.md) · [`docs/architecture.md`](https://github.com/scclabs/kubeport-cloud/blob/main/docs/architecture.md) · [`docs/api-and-reconciliation.md`](https://github.com/scclabs/kubeport-cloud/blob/main/docs/api-and-reconciliation.md) · [`docs/ai-gateway.md`](https://github.com/scclabs/kubeport-cloud/blob/main/docs/ai-gateway.md)

## 模块全景与演进成熟度

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 核心基础设施原语概述 | 演进阶段 |
| :--- | :--- | :--- | :--- |
| **无状态 API Server 与客户端** | • **API Server (`apiserver/` · `/v1`)**<br>• **`kp-apiserver` / `kpctl`** | • 无状态单集群 REST API Server（零外置 DB / 零隧道）、API Key / Trusted JWKS JWT + 最小权限 ServiceAccount、`/v1/auth/verify` 边缘转发鉴权、Ed25519 STS + `/.well-known/jwks.json`、24h 内存幂等缓存、内置零构建 `/` & `/docs` Inspector 与 `kpctl` / MCP | **当前主力交付 (Core)** |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • **算存状态正交解耦**：`DevBox` 统一承载 CPU 与 GPU 实例规格，网络块盘持久化环境目录、挂起释放 100% 算力、安全跨节点与跨池改配<br>• **原子协同与快速止损**：`TrainJob` 标准无头服务 FQDN、[Kueue](https://kueue.sigs.k8s.io/docs/tasks/run/plain_pods/) `PodGroup` 精确资源乘积成组准入、8 卡 RDMA 直通、`preemptible` Spot 抢占混部、坏节点排除续训、`TrainJobGroup` 串行/并行实验编排与 `BenchmarkSuite` 阶梯压测<br>• **冷启动保护与分片滚动升级**：`InferService` 30m `StartupProbe` 保护、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片、`ObjectMount` GeeseFS Native Sidecar 直挂、优雅排空滚动升级（Rollout）与 Cron 定时缩零（`spec.schedule`） | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 单一 `Workspace` 物理隔离、`spec.network` 出入站与网关策略、同构硬件探测合成 `elastic-*` 池与 5 级 `PriorityClass`、离散可启动数 `Startable`、昼夜潮汐 `ResourcePool` 与内建 `root-gpu-pool` [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) `Cohort` / `ondemand` & `spot` LocalQueue<br>• 租户子目录隔离并行卷 `SharedVolume`、网络全闪 `CloudDisk`、对象存储 `ObjectMount`、跨空间只读 `PublicData` 与 `kp-fileagent`<br>• 节点预热 `ClusterImage`、[Harbor](https://goharbor.io/) 声明式配额与末位标签级联 GC、五模 `ImageBuild` 与 `Catalog` 资产目录<br>• 共享/专属 `SSHGateway` & `HTTPGateway`、端口映射 `SSHRoute` + `pkg/sshacl` ACL、Gateway API 统一 `GatewayRoute`、`NetworkAccessPolicy`（`CiliumNetworkPolicy` + 元数据 SSRF 防护）；`metering.scclabs.dev` 纯物理 `UsageRecord` 精确计量（含 `sandbox-second` 与 `gateway-hour`） | **当前主力交付 (Core)** |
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
  - [多租户零信任安全模型与物理隔离守卫设计](./docs/architecture/security-and-admission.md)
  - [部署指南（一）：单集群一体化部署与第三方 API 对接](./docs/deployment/standalone-and-demo.md)
  - [第三方平台对接 KubePort REST API 参考规范（Google AIP `/v1`）](./docs/deployment/api-integration-reference.md)
  - [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南](./docs/deployment/operator-integration.md)
  - [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./docs/deployment/production-operations-and-ha.md)
- **用户使用指南**
  - [（一）端到端 AI 工作流快速上手](./docs/user-guide/quickstart.md) · [（二）工作空间、算力池与队列](./docs/user-guide/workspace-and-resources.md) · [（三）交互式开发机 (`DevBox`)](./docs/user-guide/devbox.md) · [（四）分布式训练与千卡压测](./docs/user-guide/training.md) · [（五）推理服务部署与弹性伸缩](./docs/user-guide/inference.md) · [（六）存储、镜像、目录与 MCP 接入](./docs/user-guide/storage-image-catalog.md) · [（七）日志检索、监控与故障诊断](./docs/user-guide/observability-and-diagnostics.md)
- **模块详细架构设计（`docs/design/`）**
  - 核心计算：[开发机 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座：[工作空间、资源池与统一 Kueue 调度 (`workspace`)](./docs/design/workspace.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外网关 (`gateway`)](./docs/design/gateway-and-network.md) · [资源计量 (`metering`)](./docs/design/metering.md)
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

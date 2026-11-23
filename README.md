# KubePort — 云原生 AI 算力编排底座（单集群优先 · 可扩展多集群联邦）

**KubePort** 是一套从计算机系统与大规模分布式调度**第一性原理**构建的云原生 AI 算力基础设施单仓（Modular Monorepo）。`kp-hub` 同时面向**私有化部署**（内置 Web 控制台、扁平多租户/工作空间/用户分级管理及按规格定价使用统计）与**对外 API 交付**（供 Layer 3 公有云产品无头对接，原始物理计量流水不含商业计费），坚持**单集群优先、极简无状态起步、按需扩展多集群联邦**的设计理念：

- **默认首选：单集群一体化部署（零外部数据库 · 零反向隧道）**——仅需在一个 Kubernetes / K3s 集群中部署 `charts/kp-cluster`（开启 `api.enabled=true`），即可开箱获得 **11 个零横向耦合的自治 Operator 执行引擎 + 无状态 REST API 网关与内嵌 Web 控制台（`kp-hub --mode=standalone`）+ 基于 Ed25519 STS 离线验签的直连边缘数据面**；
- **可选扩展：多集群联邦聚合（`--mode=fleet`）**——当业务需要跨地域、跨机房或 BYOC 统一纳管多套计算集群时，可在同一套 REST API、OpenAPI 3.1、`kpctl` / MCP 与 Web 控制台契约之上，按需扩展部署中心 `kp-hub`（`DIRECT` / mTLS `:9443` 反向隧道、可选单套 PostgreSQL 持久化与水平触发调谐引擎）。

## 核心架构定位与唯一对外集成入口

1. **双场景统一控制面（`kp-hub`：私有化开箱部署 + 对外 API 对接 Layer 3 公有云）**
   - **私有化部署（内置 Web 控制台）**：支持三级分级权限——**超级管理员（`platform_admin`）**统一管理租户、工作空间、用户、规格定价与集群基础设施；**租户管理员（`tenant_admin`）**自助管理所属租户内的用户与工作空间；**普通用户（`user`）**在授权工作空间内使用开发机、训练、推理、沙箱与存储服务；并内置**规格定价管理（`/v1/pricing`）**驱动使用情况统计与成本估算（`/v1/metering`）；
   - **对外提供 REST API（供 Layer 3 公有云产品对接）**：可通过 `--enable-console=false` 无头运行，对外暴露 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1（`GET /v1/openapi.json`）、15 分钟 Ed25519 STS 签发（`POST /v1/sts/token` + `/.well-known/jwks.json`）、不透明业务标签透传（`externalLabels`）以及**不含定价字段的纯物理计量 Outbox（`/v1/metering/records`）**，供上层公有云产品完成自身计费、钱包扣款与门户封装；
   - **自治执行面与直连数据面**：11 个 `*.scclabs.dev/v1alpha1` 模块化 Operator 负责算存编排与集群内零信任隔离（底层 `kube-apiserver` 不对外暴露）；SSH、在线推理、流式文件与日志/指标大带宽流量直连集群边缘网关，旁路 API 网关零中转瓶颈。
2. **默认单集群起步与可选多集群扩展（`--mode=standalone` / `--mode=fleet`）**
   - 单集群模式零外部数据库、零反向隧道即可运行；当需跨地域统一纳管多集群时，按需切换为 `kp-hub --mode=fleet` + `ManagedCluster` CRD + 算力集群侧 `kp-cluster-agent`（`DIRECT` 或零入站端口 mTLS `:9443` `TUNNEL` 反向隧道）+ 可选单套 PostgreSQL 持久化与水平触发调谐引擎（Sync Engine），对外 REST / STS / CLI 契约 100% 保持一致。

## 模块全景与演进成熟度

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 核心基础设施原语概述 | 演进阶段 |
| :--- | :--- | :--- | :--- |
| **API 网关与多集群扩展** | • **API 网关与控制台 (`hub/` · `/v1` & `/api/v1`)**<br>• **多集群扩展 (`cluster.scclabs.dev`)**<br>• **`kp-hub` / `web` / `kpctl`** | • **单集群首选（`--mode=standalone`）**：无状态单集群 REST API 网关（零外置 DB / 零隧道）、per-caller RBAC 模拟、Ed25519 STS + `/.well-known/jwks.json`、内嵌 Web 控制台与 `kpctl`/MCP<br>• **多集群扩展（`--mode=fleet`）**：`ManagedCluster`、`DIRECT` / mTLS 反向隧道、可选单 PostgreSQL 与 Sync Engine | **Standalone 推荐交付 / Fleet 可选扩展（实验性）** |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • **算存状态正交解耦**：`DevBox` 统一承载 CPU 与 GPU 实例规格，网络块盘持久化环境目录、挂起释放 100% 算力、安全跨节点与跨池改配<br>• **原子协同与快速止损**：`TrainJob` 标准无头服务 FQDN、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度、8 卡 RDMA 直通、单点故障全组止损续训、`TrainJobGroup` 受控并发网格与 `BenchmarkSuite` 阶梯压测<br>• **冷启动保护与分片灰度**：`InferService` 30m `StartupProbe` 保护、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片、双 Service 金丝雀切流与零副本显存回收 | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 零信任 RBAC/CEL 准入控制、东西向网络隔离、池级与规格选择器合成、离散节点可启动数 `Startable` 与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) Cohort/LocalQueue 工作守恒队列<br>• 静态 PV 根路径隔离并行卷 `SharedVolume`、网络全闪 `CloudDisk`、[JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 对象缓存挂载、跨空间只读 `PublicData` 与 `kp-fileagent`<br>• 节点预热 `ClusterImage`、[Harbor](https://goharbor.io/) 声明式配额与末位标签级联 GC、四模 `ImageBuild` 与 `Catalog` 资产目录<br>• 单端口 `sshpiperd` 路由与七层暴露；`metering.scclabs.dev` 的 `UsageRecord`/`BillingRule` 精确计量（外部可观测栈集成见 `docs/design/observability.md` 规划设计） | **当前主力交付与规划配套 (Core)** |
| **实验前瞻功能** | • **强化学习 (`rl.scclabs.dev`)**<br>• **安全沙箱 (`sandbox.scclabs.dev`)** | • `RLJob`：多角色联合准入防死锁，解耦 Rollout + Sandbox Env + Trainer 三角色池与原子权重热同步<br>• `SandboxPool` / `SandboxClaim`：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 的常驻热池、CAS 百毫秒领用与用完即毁隔离 | **实验性提前设计 (Experimental)** |

## 快速开始

```console
# 编译全部控制面二进制、内嵌前端控制台与 kpctl 客户端
$ make build

# 【首选】本地单集群完整闭环验证：Workspace -> DevBox -> Snapshot 镜像固化 -> TrainJob -> InferService
$ KEEP=1 ./hack/e2e/run.sh

# 【可选扩展】本地 1 Hub + 2 可用区多集群联邦与控制台演示环境
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh
```

## 完整文档导航（[`docs/`](./docs/README.md)）

- **架构、安全、部署与运维**
  - [总体架构设计（单集群优先极简三层架构与多集群联邦扩展）](./docs/architecture/overview.md)
  - [多租户零信任安全模型与准入控制（RBAC 模拟 / STS / Webhook & CEL）设计](./docs/architecture/security-and-admission.md)
  - [部署指南（一）：单集群一体化部署、第三方 API 对接与多集群联邦扩展](./docs/deployment/standalone-and-demo.md)
  - [第三方平台对接 KubePort REST API 参考规范（Google AIP `/v1`）](./docs/deployment/api-integration-reference.md)
  - [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南](./docs/deployment/operator-integration.md)
  - [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./docs/deployment/production-operations-and-ha.md)
- **用户使用指南**
  - [（一）端到端 AI 工作流快速上手](./docs/user-guide/quickstart.md) · [（二）租户工作空间、算力池与队列](./docs/user-guide/workspace-and-resources.md) · [（三）交互式开发机 (`DevBox`)](./docs/user-guide/devbox.md) · [（四）分布式训练与千卡压测](./docs/user-guide/training.md) · [（五）推理服务部署与弹性伸缩](./docs/user-guide/inference.md) · [（六）存储、镜像、目录与 MCP 接入](./docs/user-guide/storage-image-catalog.md) · [（七）日志检索、GPU/LLM 监控与故障归因](./docs/user-guide/observability-and-diagnostics.md)
- **模块详细架构设计（`docs/design/`）**
  - 核心计算：[开发机 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座：[工作空间与多租户 (`workspace`)](./docs/design/workspace.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外网关 (`gateway`)](./docs/design/gateway-and-network.md) · [可观测性 (`observability`)](./docs/design/observability.md) · [资源计量与按规格定价统计 (`metering`)](./docs/design/metering.md)
  - API 网关、多集群扩展与实验前瞻：[API 网关、客户端与多集群联邦扩展设计 (`hub` & `kpctl`)](./docs/design/hub-and-clients.md) · [实验性：强化学习 (`rl`)](./docs/design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](./docs/design/experimental-sandbox.md)
- **研发规范**：[工程守则 (`AGENTS.md`)](./AGENTS.md) · [Hub 模块开发契约 (`hub/AGENTS.md`)](./hub/AGENTS.md)

## 研发构建与三级验证命令

```console
$ make generate manifests   # 生成 DeepCopy 代码并同步渲染 charts/kp-cluster/crds 与 RBAC
$ make lint                 # 运行 golangci-lint (含 depguard 跨模块零耦合静态防火墙检查)
$ make test                 # 第一层：纯函数与控制器单元测试 (支持 MOD=devbox 按模块加速)
$ make test-integration     # 第二层：基于 envtest 真实 APIServer + Chart CRDs 控制面集成测试
$ make e2e                  # 第三层：基于 Kind + Helm + 真实 Kubelet 端到端全闭环测试
```

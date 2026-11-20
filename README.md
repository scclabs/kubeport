# KubePort — 云原生 AI 算力编排 Operator 底座与多集群训推平台

**KubePort** 是一套面向大模型与智能体时代的云原生 AI 算力基础设施项目。在产品体验与工作流上主要借鉴 [算力牛 AIStudio](https://docs.neogpu.com/ai-studio/)，采用模块化单仓（Modular Monorepo）构建。

## 核心架构定位

KubePort 严格遵循**“内核 Operator 赋能外部集成 + 外围 Hub 支撑独立部署与演示”**的双层解耦设计：

1. **项目核心交付物：Kubernetes Operator 套件（面向其他研发与平台团队复用）**
   - 算力集群控制面（`charts/kp-cluster`）与独立零依赖 Go API 契约子模块（`apis/`）100% 基于标准 Kubernetes CRD（`{module}.scclabs.dev/v1alpha1`）构建，**不依赖中心 `kp-hub` 即可完全断网自治运行**。
   - 其他团队可直接安装 Operator 并通过原生 Kubernetes API / `client-go` 将成熟的多租户 AI 算力管理能力无缝嵌入自有业务系统。
2. **独立全栈部署与功能演示层：`kp-hub`、Web 控制台与 `kpctl` 客户端**
   - 提供零业务逻辑耦合的多集群聚合网关 `kp-hub`（内嵌 React 控制台 `web/`，支持专线 `Direct` 与穿透防火墙的 mTLS `Tunnel` 反向隧道接入）以及同时面向人类工程师与 AI Agent（内置 `kpctl mcp serve`）的统一客户端 `kpctl`，用于开箱即用的独立平台交付或方案演示。

## 功能版图与成熟度划分

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 定位与核心能力概述 | 状态 |
| :--- | :--- | :--- | :--- |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • `DevBox`（Overlay `upper/` 持久化系统盘、关机释放算力、0 卡无卡改配）与免费 2C4G `AICoder`<br>• `TrainJob`（DDP/Torchrun/MPI/Ray、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度、8 卡 RDMA）、`TrainJobGroup` 超参网格与 `BenchmarkSuite` 千卡压测<br>• `InferService`（极简低依赖单机推理、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 跨节点分布式推理、灰度升级与定时缩至 0） | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 多租户命名空间/RBAC/网络隔离、两层算力资源模型（`ResourcePool` + `InstanceType` 实时可启动数）与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 队列<br>• Lustre/GPFS 并行共享存储、个人全闪云盘、S3/TOS 对象缓存挂载、只读公共数据与 `kp-fileagent` 流式文件代理<br>• 公共预热镜像目录、[Harbor](https://goharbor.io/) 租户配额治理、四合一 `ImageBuild`（含免 `containerd.sock` 开发机快照导出）<br>• 模型（`ModelVersion`）与数据集（`DatasetVersion`）多源异步物化与版本钉死<br>• SSH 统一路由网关与 HTTP Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 暴露、无状态 UTC 整点窗口有理数精确计量 | **当前主力交付 (Core)** |
| **实验前瞻功能** | • **强化学习 (`rl.scclabs.dev`)**<br>• **安全沙箱 (`sandbox.scclabs.dev`)** | • `RLJob`：面向 GRPO / PPO / Agentic RL 的 Rollout + Sandbox Env + Trainer 三角色池异构协同与权重热同步<br>• `SandboxPool` / `SandboxClaim`：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 的高密度常驻热池、CAS 亚秒级领用与 TTL 强制销毁 | **实验性提前设计 (Experimental)** |
| **聚合与演示层** | • **多集群管控 (`cluster.scclabs.dev`)**<br>• **`kp-hub` / `web` / `kpctl`** | • `ManagedCluster` 双模注册、Kubernetes Impersonation 纵深鉴权、跨集群实时库存缓存、REST/ConnectRPC/MCP 全栈接入 | **独立部署 / 演示套件** |

## 快速开始

### 场景一：仅部署核心 K8s Operator 套件（供其他团队集成）

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    --set deploymentMode=split \
    --set agent.enabled=false \
    --set modules.rl=false \
    --set modules.sandbox=false \
    --wait
```

外部 Go 控制面可直接引入仓库内零控制器依赖的纯类型子模块 `apis/` 进行强类型对接。详细集成规范请参阅 [核心 Operator 独立部署与外部团队集成指南](./docs/deployment/operator-integration.md)。

### 场景二：本地一键拉起完整训推闭环或演示环境

```console
# 编译全部控制面二进制、内嵌前端控制台与 kpctl 客户端
$ make build

# 在本地 Kind 集群自动跑通 Workspace -> DevBox -> Snapshot 镜像导出 -> TrainJob -> InferService 全链路
$ KEEP=1 ./hack/e2e/run.sh

# 或一键拉起 1 Hub + 2 可用区算力集群的多集群联邦演示环境
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh
```

## 文档导航目录（[`docs/`](./docs/README.md)）

- **架构与部署**
  - [总体架构设计](./docs/architecture/overview.md)
  - [部署指南（一）：核心 Kubernetes Operator 独立部署与外部团队集成](./docs/deployment/operator-integration.md)
  - [部署指南（二）：Hub 全栈独立部署与演示环境搭建](./docs/deployment/standalone-and-demo.md)
- **用户使用指南**
  - [端到端 AI 工作流快速上手（K8s YAML & `kpctl` 双视角）](./docs/user-guide/quickstart.md)
  - [租户工作空间、算力资源池与队列管理](./docs/user-guide/workspace-and-resources.md)
  - [开发机（`DevBox`）与免费 `AICoder` 使用指南](./docs/user-guide/devbox-and-aicoder.md)
  - [分布式训练任务、超参任务组与千卡压测](./docs/user-guide/training.md)
  - [推理服务部署、灰度升级与弹性扩缩容](./docs/user-guide/inference.md)
  - [存储、镜像中心、资产目录与 AI Agent（MCP）接入](./docs/user-guide/storage-image-catalog.md)
- **子项目设计导入与模块架构设计（`docs/design/`）**
  - [前身子项目导入映射与模块缺口补齐总表](./docs/design/legacy-migration-and-gap-analysis.md)
  - 核心计算模块：[开发机 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座模块：[工作空间 (`workspace`)](./docs/design/workspace.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外服务网关 (`gateway`)](./docs/design/gateway-and-network.md) · [计量系统重设计 (`metering`)](./docs/design/metering.md)
  - 实验前瞻与聚合演示：[实验性：强化学习 (`rl`)](./docs/design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](./docs/design/experimental-sandbox.md) · [多集群 Hub 与客户端 (`hub` & `kpctl`)](./docs/design/hub-and-clients.md)
- **研发与贡献者规范**
  - [AI Agent 与研发工程守则 (`AGENTS.md`)](./AGENTS.md) · [Web 控制台视觉设计系统 (`DESIGN.md`)](./DESIGN.md)

## 研发构建与三级测试命令

```console
$ make generate manifests   # 生成 DeepCopy 代码并同步渲染 charts/kp-cluster/crds 与 RBAC
$ make lint                 # 运行 golangci-lint (含 depguard 跨模块零耦合静态防火墙检查)
$ make test                 # 第一层：纯函数与控制器单元测试 (支持 MOD=devbox 按模块加速)
$ make test-integration     # 第二层：基于 envtest 真实 APIServer + Chart CRDs 控制面集成测试
$ make e2e                  # 第三层：基于 Kind + Helm + 真实 Kubelet 端到端全闭环测试
```

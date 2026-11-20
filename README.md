# KubePort — 云原生 AI 算力编排 Operator 底座与多集群参考平台

**KubePort** 是一套从计算机系统与分布式调度**第一性原理**构建的云原生 AI 算力基础设施单仓（Modular Monorepo）。项目严格剥离底层资源编排机制（Mechanism）与上层商业产品策略（Policy），不内置免费额度、套餐捆绑或商业账务耦合，专注提供确定性、拓扑感知、算存解耦的 Kubernetes 原生算力原语。

## 核心架构定位

1. **项目核心交付物：自治 Kubernetes Operator 套件（面向其他研发与平台团队集成复用）**
   - 算力集群控制面（`charts/kp-cluster`）与零控制器依赖的纯类型 Go 子模块（`apis/`）100% 基于标准 Kubernetes CRD（`{module}.scclabs.dev/v1alpha1`）闭环运行，**不依赖中心 `kp-hub` 或任何外部数据库即可断网自治**。
   - 外部团队可直接安装 Operator 并通过原生 Kubernetes API / `client-go` 将多租户开发机、分布式训练、在线推理及物理资源计量能力嵌入自有业务平台，在上层自由定义自有审批与商业计费逻辑。
2. **独立全栈部署与功能演示套件：`kp-hub`、Web 控制台与 `kpctl` 客户端**
   - 提供零编排逻辑耦合的无状态多集群网关 `kp-hub`（内嵌 React 控制台 `web/`，支持专线 `Direct` 与穿透机房防火墙的 mTLS `Tunnel` 反向隧道接入）以及同时面向工程师与 AI Agent（内置 `kpctl mcp serve`）的客户端 `kpctl`，用于开箱即用的独立平台交付或端到端演示。

## 模块全景与成熟度分层

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 第一性原理核心原语概述 | 演进阶段 |
| :--- | :--- | :--- | :--- |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • **算存状态正交解耦**：`DevBox` 持久化 `upper/` 增量盘、挂起释放 100% 算力、`0-GPU` 纯 CPU 无损改配与纯 CPU 辅助工作台 `AICoder`<br>• **原子协同与通信局部性**：`TrainJob` 统一 DNS Rendezvous、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度防死锁、8 卡 RDMA 直通、`TrainJobGroup` 网格展开与 `BenchmarkSuite` 阶梯压测<br>• **显存冷启动保护与跨机分片**：`InferService` 零网格强依赖有序副本、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机 TP/PP 分片、零副本显存回收与灰度升级 | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 租户命名空间/RBAC/零信任网络隔离、四类物理资源池、按节点离散槽位计算的 `InstanceType` 可启动数与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 工作守恒队列<br>• 全闪并行共享卷、高 IOPS 独占云盘、[JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 对象缓存挂载、单副本物理去重公共数据与 `kp-fileagent` 流式文件代理<br>• 节点预热公共镜像目录、[Harbor](https://goharbor.io/) 声明式物理配额与引用感知 GC、免运行时特权的四模 `ImageBuild`<br>• 模型与数据集不可变版本快照及离卡纯 CPU 异步物化<br>• 四层 SSH 路由网关与七层 Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 暴露、无状态 UTC 整点窗口物理资源—时间积分计量 | **当前主力交付 (Core)** |
| **实验前瞻功能** | • **强化学习 (`rl.scclabs.dev`)**<br>• **安全沙箱 (`sandbox.scclabs.dev`)** | • `RLJob`：按访存密集、不可信 CPU 评测与 RDMA 算力密集物理特征解耦 Rollout + Sandbox Env + Trainer 三角色池与进程内权重热同步<br>• `SandboxPool` / `SandboxClaim`：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 的常驻预热池、CAS 无锁百毫秒领用与用完即毁零残留隔离 | **实验性提前设计 (Experimental)** |
| **聚合与演示层** | • **多集群注册 (`cluster.scclabs.dev`)**<br>• **`kp-hub` / `web` / `kpctl`** | • `ManagedCluster` 双模接入、Kubernetes Impersonation 纵深鉴权、跨可用区可启动库存内存缓存、REST/ConnectRPC/MCP 全栈客户端 | **独立部署 / 演示套件** |

## 快速开始

### 场景一：仅部署核心 K8s Operator 套件（供外部团队集成）

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    --set deploymentMode=split \
    --set agent.enabled=false \
    --set modules.rl=false \
    --set modules.sandbox=false \
    --wait
```

外部 Go 控制面可直接导入仓库内零控制器依赖的纯类型子模块 `apis/` 对接全部 CRD。详见 [核心 Operator 独立部署与外部团队集成指南](./docs/deployment/operator-integration.md)。

### 场景二：本地一键拉起完整训推闭环或演示环境

```console
# 编译全部控制面二进制、内嵌前端控制台与 kpctl 客户端
$ make build

# 在本地 Kind 集群自动跑通 Workspace -> DevBox -> Snapshot 镜像固化 -> TrainJob -> InferService 全链路
$ KEEP=1 ./hack/e2e/run.sh

# 或一键拉起 1 Hub + 2 可用区算力集群的多集群联邦演示环境
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh
```

## 文档导航目录（[`docs/`](./docs/README.md)）

- **架构与部署**
  - [总体架构设计（四大第一性原理与双层边界）](./docs/architecture/overview.md)
  - [部署指南（一）：核心 Kubernetes Operator 独立部署与外部团队集成](./docs/deployment/operator-integration.md)
  - [部署指南（二）：Hub 全栈独立部署与演示环境搭建](./docs/deployment/standalone-and-demo.md)
- **用户使用指南**
  - [端到端 AI 工作流快速上手（K8s YAML & `kpctl` 双视角）](./docs/user-guide/quickstart.md)
  - [租户工作空间、算力资源池与队列管理](./docs/user-guide/workspace-and-resources.md)
  - [交互式开发机（`DevBox`）与轻量工作台（`AICoder`）](./docs/user-guide/devbox-and-aicoder.md)
  - [分布式训练任务、超参任务组与千卡压测](./docs/user-guide/training.md)
  - [推理服务部署、灰度升级与弹性扩缩容](./docs/user-guide/inference.md)
  - [存储、镜像中心、资产目录与 AI Agent（MCP）接入](./docs/user-guide/storage-image-catalog.md)
- **子项目设计导入与模块架构设计（`docs/design/`）**
  - [前身子项目导入映射与模块缺口补齐总表](./docs/design/legacy-migration-and-gap-analysis.md)
  - 核心计算模块：[开发机与轻量工作台 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座模块：[工作空间 (`workspace`)](./docs/design/workspace.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外服务网关 (`gateway`)](./docs/design/gateway-and-network.md) · [资源计量重设计 (`metering`)](./docs/design/metering.md)
  - 实验前瞻与聚合演示：[实验性：强化学习 (`rl`)](./docs/design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](./docs/design/experimental-sandbox.md) · [多集群 Hub 与客户端 (`hub` & `kpctl`)](./docs/design/hub-and-clients.md)
- **工程与视觉规范**
  - [AI Agent 与研发工程守则 (`AGENTS.md`)](./AGENTS.md) · [Web 控制台视觉设计系统 (`DESIGN.md`)](./DESIGN.md)

## 研发构建与三级验证体系

```console
$ make generate manifests   # 生成 DeepCopy 代码并同步渲染 charts/kp-cluster/crds 与 RBAC
$ make lint                 # 运行 golangci-lint (含 depguard 跨模块零耦合静态防火墙检查)
$ make test                 # 第一层：纯函数与控制器单元测试 (支持 MOD=devbox 按模块加速)
$ make test-integration     # 第二层：基于 envtest 真实 APIServer + Chart CRDs 控制面集成测试
$ make e2e                  # 第三层：基于 Kind + Helm + 真实 Kubelet 端到端全闭环测试
```

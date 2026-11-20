# KubePort 总体架构设计文档

本文档阐述 **KubePort**（`github.com/scclabs/kubeport`）的核心架构定位、双层解耦体系、模块化单仓工程边界、两层算力资源模型以及与 [算力牛 AIStudio](https://docs.neogpu.com/ai-studio/) 产品工作流的完整技术映射。

## 1. 核心架构定位：Kubernetes Operator 底座核心 vs. 独立部署与演示套件

KubePort 采用**“内核下沉、外围可选”**的双层解耦设计，明确区分面向其他平台研发团队复用的**核心交付层**与面向独立部署或演示的**聚合交互层**：

```mermaid
graph TB
    subgraph "外围可选层：独立全栈部署与功能演示套件 (Standalone & Demo Layer)"
        direction LR
        Web["Web 控制台 (web/)<br/>内嵌于 kp-hub 单二进制"]
        CLI["kpctl 客户端 (cli/)<br/>人类终端 + JSON 自愈 + MCP Server"]
        Hub["kp-hub + kp-cluster-agent (hub/)<br/>多集群 Direct/mTLS Tunnel 聚合网关<br/>零业务逻辑 · 纯 Impersonation 透传"]
        Web & CLI --> Hub
    end

    subgraph "外部研发团队集成入口 (Third-Party Platform Integration)"
        ExtPlatform["其他团队自研业务平台 / MLOps 编排系统 / GitOps 流水线"]
        GoSDK["独立零依赖契约 SDK<br/>go get github.com/scclabs/kubeport/apis"]
        ExtPlatform --> GoSDK
    end

    K8sAPI["标准 Kubernetes API (*.scclabs.dev/v1alpha1 CRDs)<br/>集群本地 RBAC 强隔离 · 100% 断网自治"]

    Hub -->|"Kubernetes User Impersonation"| K8sAPI
    ExtPlatform -->|"原生 client-go / kubectl / REST"| K8sAPI

    subgraph "项目核心交付层：KubePort Kubernetes Operators (Core Operator Suite)"
        direction TB
        subgraph "基础控制面 (kp-operator-core)"
            M_WS["workspace<br/>租户/资源池/规格/队列"]
            M_ST["storage<br/>并行/云盘/对象/公共数据"]
            M_IM["image<br/>镜像目录/Harbor/四模构建"]
            M_CA["catalog<br/>模型与数据集版本物化"]
            M_GW["gateway<br/>SSH/HTTP 路由与文件代理"]
            M_ME["metering<br/>无状态整点窗口精确计量"]
        end
        subgraph "核心工作负载面 (kp-operator-workload — 当前主力目标)"
            M_DB["devbox<br/>GPU/无卡开发机 & AICoder"]
            M_TR["train<br/>DDP/MPI/Ray 训练 & 千卡压测"]
            M_IN["infer<br/>单机与 LWS/llm-d 分布式推理"]
        end
        subgraph "实验性前瞻负载面 (Experimental — 提前架构设计, 可按需关闭)"
            M_RL["rl (Experimental)<br/>GRPO/PPO 三角色协同强化学习"]
            M_SB["sandbox (Experimental)<br/>gVisor/Kata 毫秒级热池安全沙箱"]
        end
    end

    K8sAPI --> M_WS & M_ST & M_IM & M_CA & M_GW & M_ME
    K8sAPI --> M_DB & M_TR & M_IN
    K8sAPI -.按需启用.-> M_RL & M_SB
```

### 1.1 第一层（项目核心）：面向其他团队复用的 Kubernetes Operator 套件

- **纯声明式 Kubernetes 原生接口**：所有能力均通过 `{module}.scclabs.dev/v1alpha1` 标准 CRD 暴露，通过 `status.phase` 与标准 `metav1.Condition` 报告确定性状态，不依赖任何中心外部数据库。
- **轻量无污染的 `apis` 独立 Go 模块**：`apis/go.mod`（`github.com/scclabs/kubeport/apis`）仅依赖 `k8s.io/apimachinery`，完全不引入 `controller-runtime` 或 `client-go`（由 CI 强校验）。外部研发团队只需 `go get github.com/scclabs/kubeport/apis` 即可获得全部 CRD Go Struct、DeepCopy 方法以及 `apis/wellknown` 标准标签与命名函数。
- **灵活的进程拓扑裁剪**：
  - **生产双进程解耦（`deploymentMode=split`，默认）**：拆分为 `kp-operator-core`（6 个基础底座模块）与 `kp-operator-workload`（工作负载模块），职责清晰、故障隔离；
  - **单进程全合一（`deploymentMode=allInOne`）**：由 `kp-all-in-one` 单一二进制承载全部启用模块，适合边缘轻量化集群、CI 自动化验证与本地快速集成；
  - **按模块细粒度开关**：通过 Helm `modules.{name}=true|false` 可任意裁剪（例如仅保留 `workspace + storage + train + infer` 嵌入已有平台，或关闭实验性的 `rl` 与 `sandbox`）。

### 1.2 第二层（独立部署与演示）：`kp-hub` 多集群网关与全场景客户端

当用户希望直接获得一套完整的企业级多集群 AI 算力云平台，或用于方案演示与智能体联调时，可额外部署 `charts/kp-hub` 与客户端工具链：
- **`kp-hub` + `kp-cluster-agent`**：支持内网 `Direct` 直连与穿透机房 NAT 防火墙的 `Tunnel`（mTLS HTTP/2 / `yamux` 反向隧道）两种集群接入模式；汇总多可用区实时可启动规格库存，同时暴露语义化 `/api/v1/*`（REST + ConnectRPC）与原生 `/k8s/clusters/{cluster}/*` 代理端点。
- **内嵌 Web 控制台（`web/`）**：React 运营与开发者工作台直接打包进 `kp-hub` 镜像，开箱即用。
- **Human + Agent 双原生 CLI（`kpctl`）**：同时服务于算法工程师终端操作（SSH 直连、日志追踪、文件传输）与 AI Agent 自动化调用（`KP_AGENT=1` 结构化 JSON 自愈错误、`kpctl schema` 自省、`kpctl mcp serve` 原生 MCP 服务）。

## 2. 产品工作流设计：借鉴 NeoGPU AIStudio 的零迁移闭环

在业务模型上，KubePort 深度借鉴 [算力牛 AIStudio](https://docs.neogpu.com/ai-studio/) 的**“统一共享高性能存储贯通全流程 + 两层算力资源模型”**核心理念：

1. **零显卡成本准备阶段（`AICoder` + `PublicData` + `Catalog`）**：用户通过免费 2C4G CPU 实例 [AICoder](https://docs.neogpu.com/ai-coder/storage.html) 或 `kpctl storage cp` 将代码与数据写入租户共享并行存储（`SharedVolume`），或直接引用平台只读[公共数据](https://docs.neogpu.com/ai-studio/public-data/)与版本化模型/数据集（`ModelVersion` / `DatasetVersion`）。
2. **交互式开发与环境固化（`DevBox` $\rightarrow$ `ImageBuild`）**：拉起 [开发机](https://docs.neogpu.com/ai-studio/dev-instance/)（支持按需在多卡 GPU 与 **0 卡无卡规格**间自由改配，关机自动释放 GPU 并保留系统盘 `upper/` 环境），验证通过后通过 `ImageBuild(mode=Snapshot)` 免宿主机特权一键将系统盘增量导出为租户私有镜像。
3. **规模化分布式训练（`TrainJob` / `TrainJobGroup` / `BenchmarkSuite`）**：直接复用开发机验证过的镜像与同一份 `SharedVolume` 代码数据路径，提交多机 PyTorch DDP / Torchrun / MPI / Ray 任务（自动配置 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度与 8 卡 RDMA 网络），训练产出的 Checkpoint 实时落盘共享存储。
4. **生产级推理服务化（`InferService`）**：无需繁琐的模型重打包，直接指定推理引擎镜像（[vLLM](https://docs.vllm.ai/) / SGLang / [Triton](https://docs.nvidia.com/deeplearning/triton-inference-server/user-guide/docs/index.html)）挂载共享存储中的产出权重即可上线单机或基于 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 的跨节点分布式[推理服务](https://docs.neogpu.com/ai-studio/inference/)，支持金丝雀灰度升级与夜间定时缩容至 0 卡。

## 3. 模块化单仓工程架构与静态解耦防火墙

为兼顾单仓协作效率与微服务级模块清晰边界，源码树实施严格的**三级物理与编译器隔离**（由 `.golangci.yml` 中的 `depguard` 和 `test/boundary` 单元测试双重锁死）：

```text
kubeport/
├── apis/                  # [独立子模块] 唯一跨模块共享契约：纯 CRD Go Types + wellknown 标签/命名纯函数
├── pkg/                   # 无业务状态通用基础库：kubeutil, harbor, tunnel, schema, kinds, volumeio, testenv
├── modules/{11 个模块}/    # 彼此严禁横向 import！每个模块严格拆分为：
│   ├── pkg/{name}pack/    #   1) 纯函数层：零集群 I/O、零网络请求，输入 Spec 确定性输出 K8s 对象，100% 可单测
│   └── controller/        #   2) 调谐器层：薄层读写 K8s APIServer，通过 status.phase 与 Conditions 驱动状态收敛
├── hub/                   # 多集群聚合平面（严禁 import modules/*，仅操作通用 API 与跨集群 Informer 缓存）
├── cli/                   # kpctl 客户端与 MCP Server
├── web/                   # React + TypeScript + Vite 控制台
├── cmd/                   # 薄组装入口：kp-operator-core, kp-operator-workload, kp-all-in-one, kp-hub, kp-cluster-agent, kp-fileagent, image-helper, kpctl
└── charts/                # Helm 部署包：kp-cluster (核心 Operator 套件) 与 kp-hub (聚合控制面)
```

### 3.1 全平台统一 API 组与 CRD 全景速查表

| 模块分类 | 模块目录 | API Group (`v1alpha1`) | 包含的 Kubernetes CRD Kinds | 成熟度阶段 |
| :--- | :--- | :--- | :--- | :--- |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`、`AICoder` | **Core（核心交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（核心交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（核心交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Workspace`、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` | **Core（配套底座）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | `UsageRecord`、`BillingRule` | **Core（配套底座）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前设计）** |
| **多集群聚合层** | `hub/` | `cluster.scclabs.dev` | `ManagedCluster` | **Standalone / Demo（可选聚合层）** |

### 3.2 跨模块零导入协同三大基石（`apis/wellknown`）

由于 `modules/{A}` 绝对不能导入 `modules/{B}`，跨模块协作完全依靠在 `apis/wellknown` 中钉死的确定性数据契约：
1. **统一命名空间映射**：`WorkspaceNamespace(ws)` 恒为 `{ws}`，镜像隔离构建空间 `BuildNamespace(ws)` 恒为 `{ws}-build`。
2. **固定凭证与系统盘命名**：
   - 租户镜像拉取凭证：`kubeport-registry-pull`；
   - 开发机容器推送配置：`kubeport-docker-config`；
   - 租户聚合 SSH 公钥：`kubeport-ssh-authorized-keys`；
   - 开发机持久化系统盘 PVC：`{devbox}-system`（可写增量层固定位于 `upper/` 子路径）；
   - 高级存储对象派生 PVC：`kp-{kind}-{name}`（如 `kp-clouddisk-work`、`kp-modelversion-qwen-v1`）。
3. **统一可观测生命周期词汇表**：所有工作负载 `status.phase` 统一取值自 `Pending`、`Starting`、`Running`、`Paused`、`Stopping`、`Stopped`、`Succeeded`、`Failed`、`Deleting`，使外部调用方、`kpctl --wait` 与计量采集器无需针对每个模块编写私有解析逻辑。

## 4. 深入阅读：各子模块详细架构设计

- [前身子项目导入映射与模块缺口审计总表](../design/legacy-migration-and-gap-analysis.md)
- **配套底座设计**：[租户工作空间 (`workspace`)](../design/workspace.md) · [存储管理 (`storage`)](../design/storage.md) · [镜像船坞 (`image`)](../design/image.md) · [模型与数据集目录 (`catalog`)](../design/catalog.md) · [网络与对外服务网关 (`gateway`)](../design/gateway-and-network.md) · [计量系统重设计 (`metering`)](../design/metering.md)
- **核心计算设计**：[开发机与 AICoder (`devbox`)](../design/devbox.md) · [分布式训练与压测 (`train`)](../design/train.md) · [推理服务 (`infer`)](../design/infer.md)
- **实验前瞻与聚合层设计**：[实验性：强化学习 (`rl`)](../design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](../design/experimental-sandbox.md) · [多集群 Hub 与客户端 (`hub` & `kpctl`)](../design/hub-and-clients.md)

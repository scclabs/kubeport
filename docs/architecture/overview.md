# KubePort 总体架构设计文档

本文档从分布式系统与 AI 算力基础设施的**第一性原理**出发，阐述 **KubePort** 的核心架构定位、机制与策略边界、双层解耦体系、模块化单仓静态防火墙及跨模块协同契约。

## 1. 四大第一性原理设计公理

KubePort 不绑定任何单一商业云产品的售卖逻辑，所有模块边界与 CRD 原语均由底层物理硬件特征和 Kubernetes 控制论推导得出：

1. **基础设施机制（Mechanism）与商业产品策略（Policy）严格正交**
   - 底层 Operator 只解决确定性的物理系统问题：命名空间与网络隔离、异构算力拓扑调度、算存状态解耦、OCI 增量层组装、南北向流量收敛与客观资源—时间积分计量；
   - **绝不在控制面硬编码产品侧商业规则**（不设默认免费功能、不内置赠送额度或套餐折扣、不耦合预付费/后付费账期或欠费停机逻辑），使同一套 Operator 内核既可嵌入企业内部科研平台，也可被商业算力云在上层自由包装定价策略。
2. **计算槽位与持久化状态彻底解耦（Compute-State Orthogonality）**
   - GPU/CPU 计算 Pod 是瞬态、可随时释放与重绑定的无状态载体；而开发环境增量层（`{devbox}-system` PVC `upper/`）、训练/评测语料与权重（`Catalog` 不可变快照 + `SharedVolume` 全闪并行存储）是持久化的状态锚点；
   - 由此自然推导出：开发机挂起或切换至 `0-GPU` 纯 CPU 规格零环境丢失、开发机免运行时特权导出为训练镜像、训练落盘权重零拷贝直接挂载上线为推理服务。
3. **物理硬件拓扑保真（Hardware Topology Fidelity）**
   - 拒绝将 GPU 简化为扁平标量计数器：单实例放置受物理主板边界约束（按节点离散剩余槽位求解 `Startable` 可启动数），容器内线程受 cgroup `CPUSet` 与 PCIe/NUMA 亲和约束，多机同步训练受 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 原子成组调度与 RoCE/IB 交换机层级约束，跨机大模型推理受 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 组级原子生命周期约束。
4. **单集群闭环自治与零横向代码耦合（Local Autonomy & Zero Horizontal Import）**
   - 每个算力集群依靠本地 Kubernetes APIServer 即构成完整真理源，100% 断网自治；单仓内 11 个业务模块严禁相互 `import`，仅通过纯类型子模块 `apis/` 与 `apis/wellknown` 确定性命名/标签契约协同。

## 2. 双层系统定位：核心 Kubernetes Operator 底座 vs. 独立部署与演示套件

```mermaid
graph TB
    subgraph "外围可选层：独立全栈部署与功能演示套件 (Standalone & Demo Layer)"
        direction LR
        Web["Web 控制台 (web/)<br/>编译期内嵌于 kp-hub 单二进制"]
        CLI["kpctl 客户端 (cli/)<br/>人类终端 + JSON 自愈错误 + MCP Server"]
        Hub["kp-hub + kp-cluster-agent (hub/)<br/>多集群 Direct/mTLS Tunnel 无状态网关<br/>零编排逻辑 · 纯 Impersonation 透传"]
        Web & CLI --> Hub
    end

    subgraph "外部研发团队集成入口 (Core Reuse Entrypoint)"
        ExtPlatform["其他团队自研 AI 平台 / MLOps 流水线 / 内部调度系统"]
        GoSDK["零控制器依赖契约子模块<br/>apis/ (仅依赖 k8s.io/apimachinery)"]
        ExtPlatform --> GoSDK
    end

    K8sAPI["标准 Kubernetes API (*.scclabs.dev/v1alpha1 CRDs)<br/>集群本地 RBAC 强隔离 · 100% 断网闭环自治"]

    Hub -->|"Kubernetes User Impersonation"| K8sAPI
    ExtPlatform -->|"原生 client-go / kubectl / REST"| K8sAPI

    subgraph "项目核心交付层：KubePort Kubernetes Operators (charts/kp-cluster)"
        direction TB
        subgraph "基础控制面 (kp-operator-core)"
            M_WS["workspace<br/>租户/物理池/规格/队列"]
            M_ST["storage<br/>并行卷/块盘/对象缓存/公共底座"]
            M_IM["image<br/>镜像目录/Harbor/四模构建"]
            M_CA["catalog<br/>模型与数据集不可变物化"]
            M_GW["gateway<br/>SSH/HTTP 路由与流式文件代理"]
            M_ME["metering<br/>无状态整点窗口物理用量计量"]
        end
        subgraph "核心计算负载面 (kp-operator-workload — 当前主力交付)"
            M_DB["devbox<br/>持久化开发机 & CPU 工作台"]
            M_TR["train<br/>DDP/MPI/Ray 训练 & 阶梯压测"]
            M_IN["infer<br/>单机与 LWS/llm-d 分布式推理"]
        end
        subgraph "实验性前瞻负载面 (Experimental — 提前架构设计, 可按需关闭)"
            M_RL["rl (Experimental)<br/>GRPO/PPO 三角色异构强化学习"]
            M_SB["sandbox (Experimental)<br/>gVisor/Kata 热池 CAS 安全沙箱"]
        end
    end

    K8sAPI --> M_WS & M_ST & M_IM & M_CA & M_GW & M_ME
    K8sAPI --> M_DB & M_TR & M_IN
    K8sAPI -.按需启用.-> M_RL & M_SB
```

### 2.1 第一层（项目核心）：面向其他团队复用的 Kubernetes Operator 套件

- **纯声明式 Kubernetes 原生契约**：所有资源管理均通过 `{module}.scclabs.dev/v1alpha1` 标准 CRD 驱动，经由 `status.phase` 与标准 `metav1.Condition` 暴露确定性终态，不依赖任何外部关系型数据库。
- **纯净独立的 `apis` Go 子模块**：`apis/go.mod` 仅依赖 `k8s.io/apimachinery`，绝不传递引入 `controller-runtime` 或 `client-go`（由 CI 门禁强制保障），便于外部 Go 控制面零版本冲突接入。
- **灵活的进程与模块裁剪**：
  - **双进程职责分离（`deploymentMode=split`，生产默认）**：拆分为 `kp-operator-core`（6 个底座模块）与 `kp-operator-workload`（工作负载模块），各自独立选主与扩缩容；
  - **单进程全合一（`deploymentMode=allInOne`）**：由 `kp-all-in-one` 承载全部启用模块，适合轻量集群、边缘节点池或自动化集成测试；
  - **逐模块独立开关**：通过 Helm `modules.{name}=true|false` 自由组合所需能力（如默认关闭实验性的 `rl` 与 `sandbox`）。

### 2.2 第二层（独立部署与演示）：`kp-hub` 多集群聚合网关与客户端

当用户需要一套开箱即用的完整多集群平台或进行方案演示时，额外部署 `charts/kp-hub` 与客户端套件：
- **`kp-hub` + `kp-cluster-agent`**：支持内网 `Direct` 直连与穿透机房 NAT 防火墙的 `Tunnel`（mTLS HTTP/2 / `yamux` 反向隧道）双模接入；基于内存 Informer 聚合跨可用区实时可启动规格库存，同时暴露 `/api/v1/*`（REST + ConnectRPC）与 `/k8s/clusters/{cluster}/*` 原生代理。
- **单二进制内嵌 Web 控制台（`web/`）**与 **Human + Agent 双原生 CLI（`kpctl`）**：同时满足终端研发交互与 AI Agent 自动化编排（`KP_AGENT=1` 结构化 JSON 错误、`kpctl schema` 自省、`kpctl mcp serve` 标准 MCP 服务）。

## 3. 零数据迁移的全链路 AI 研发物理数据流

围绕同一份全闪并行存储（`SharedVolume`）与统一 OCI 镜像层，全链路消除冗余拷贝与环境漂移：

1. **离卡数据就绪（`Catalog` / `kp-fileagent` / `AICoder`）**：通过纯 CPU 异步拉取任务（`ModelVersion` / `DatasetVersion`）、流式文件代理（`kpctl storage cp`）或纯 CPU 辅助工作台 `AICoder` 将代码与语料落盘至共享并行卷，全程零 GPU 槽位占用。
2. **交互式探索与增量环境固化（`DevBox` $\rightarrow$ `ImageBuild`）**：启动 `DevBox` 挂载共享卷调试代码（非 GPU 编码时段可挂起或热切换至 `0-GPU` 纯 CPU 规格）；验证完毕后通过 `ImageBuild(mode=Snapshot)` 直接读取系统盘 PVC `upper/` 子目录追加生成标准 OCI 镜像。
3. **多机同步训练（`TrainJob` / `TrainJobGroup` / `BenchmarkSuite`）**：直接引用上一步产出的镜像 Digest 与同一份 `SharedVolume` 数据目录启动多节点训练，Checkpoint 持续原子刷盘至共享卷。
4. **零重打包在线服务化（`InferService`）**：推理引擎容器直接只读挂载共享卷中的 Checkpoint 或 `ModelVersion` 快照对外提供服务，支持按时间窗/负载弹性缩容至 `0` 副本及权重灰度升级。

## 4. 模块化单仓工程边界与全平台 CRD 速查

源码目录通过 `.golangci.yml` `depguard` 规则与 `test/boundary` 架构测试实施静态隔离：

```text
kubeport/
├── apis/                  # [独立 Go 子模块] 唯一跨模块共享契约：纯 CRD Types + wellknown 确定性命名/标签函数
├── pkg/                   # 无业务状态通用基础库：kubeutil, harbor, tunnel, schema, kinds, volumeio, testenv
├── modules/{11 个模块}/    # 严禁跨模块横向 import！每个模块严格拆分为两层：
│   ├── pkg/{name}pack/    #   1) 纯函数层：零集群 I/O，输入 Spec 确定性计算期望 K8s 对象与状态，毫秒级单测
│   └── controller/        #   2) 调谐器层：薄层读写 APIServer，驱动实际状态向纯函数期望态收敛
├── hub/                   # 多集群无状态聚合网关（严禁 import modules/*）
├── cli/                   # kpctl 命令行与内置 MCP Server
├── web/                   # React + TypeScript + Vite 控制台
├── cmd/                   # 薄组装二进制入口
└── charts/                # Helm Charts：kp-cluster (核心 Operator 套件) 与 kp-hub (聚合控制面)
```

### 4.1 12 个 API 组与 CRD 演进成熟度全景

| 模块分层 | 模块路径 | API Group (`v1alpha1`) | 包含的 Kubernetes CRD Kinds | 定位与成熟度 |
| :--- | :--- | :--- | :--- | :--- |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`、`AICoder` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（当前主力交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Workspace`、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` | **Core（配套底座）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | `UsageRecord`、`BillingRule` | **Core（配套底座）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前架构设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前架构设计）** |
| **多集群聚合层** | `hub/` | `cluster.scclabs.dev` | `ManagedCluster` | **Standalone / Demo（独立部署与演示）** |

### 4.2 跨模块零导入协同契约（`apis/wellknown`）

1. **确定性命名空间**：租户主空间固定为 `{workspace}`，受限构建空间固定为 `{workspace}-build`。
2. **确定性凭据与存储卷寻址**：镜像拉取凭据 `kubeport-registry-pull`、仓库推送凭据 `kubeport-docker-config`、聚合公钥 `kubeport-ssh-authorized-keys`、开发机系统盘 `{devbox}-system`（增量层固定为 `upper/`）、存储与目录派生 PVC `kp-{kind}-{name}`。
3. **统一生命周期状态机词表**：全平台工作负载 `status.phase` 收敛于 `Pending`、`Starting`、`Running`、`Paused`、`Stopping`、`Stopped`、`Succeeded`、`Failed`、`Deleting`。

## 5. 各子模块详细架构设计索引

- [前身子项目导入映射与模块缺口补齐总表](../design/legacy-migration-and-gap-analysis.md)
- **核心计算设计**：[开发机与轻量工作台 (`devbox`)](../design/devbox.md) · [分布式训练与压测 (`train`)](../design/train.md) · [推理服务 (`infer`)](../design/infer.md)
- **配套底座设计**：[租户工作空间 (`workspace`)](../design/workspace.md) · [存储管理 (`storage`)](../design/storage.md) · [镜像船坞 (`image`)](../design/image.md) · [模型与数据集目录 (`catalog`)](../design/catalog.md) · [网络与对外服务网关 (`gateway`)](../design/gateway-and-network.md) · [资源计量重设计 (`metering`)](../design/metering.md)
- **实验前瞻与聚合演示**：[实验性：强化学习 (`rl`)](../design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](../design/experimental-sandbox.md) · [多集群 Hub 与客户端 (`hub` & `kpctl`)](../design/hub-and-clients.md)

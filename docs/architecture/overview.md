# KubePort 总体架构设计文档

本文档从分布式系统与大规模 AI 算力基础设施的**第一性原理**出发，阐述 **KubePort** 的核心设计公理、**CQRS 读写分离双平面架构**、面向第三方团队的双轨集成策略、模块化单仓隔离边界及跨模块数据契约。

## 1. 四大第一性原理设计公理

1. **基础设施机制（Mechanism）与商业产品策略（Policy）严格正交**
   - 算力编排控制面与统一网关只解决确定性的物理系统问题：租户与网络隔离、拓扑感知调度、算存状态解耦、OCI 增量层组装、高并发遥测查询与客观物理资源—时间积分计量；
   - **全栈绝不内置商业产品策略**（无默认免费功能、无赠送额度或套餐折扣、无余额扣减或欠费停机逻辑），第三方业务平台可直接消费干净的 API 与客观计量流水，在上层自由定义商业运营规则。
2. **CQRS 命令与高频查询职责分离（保护 etcd 与 `kube-apiserver`）**
   - **低频控制命令（Command）**走 Kubernetes CRD 与自治 Operator 调谐；
   - **高频可观测性查询（Logs & Metrics）**旁路 `kube-apiserver`，由 `kp-hub` 经数据通道直连算力集群的 `kp-o11y-gateway`（底层对接 [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) 与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）；
   - **海量长周期计量流水（Metering）**以集群 `UsageRecord` CR 作为短周期（72h）断网防丢 Outbox 缓冲，异步幂等归档至中心 PostgreSQL / ClickHouse 数据库并定期 GC etcd，支撑毫秒级跨月跨区多维聚合。
3. **计算槽位与持久化状态彻底解耦（Compute-State Orthogonality）**
   - 计算 Pod 是随时可释放与重绑定的瞬态载体；开发环境增量层（`{devbox}-system` PVC `upper/`）、版本化模型/语料（`Catalog`）与并行共享卷（`SharedVolume`）是持久化锚点，贯通开发机挂起/`0-GPU` 改配、快照转镜像、分布式训练与零拷贝上线推理服务全闭环。
4. **物理硬件拓扑保真与单仓零横向耦合**
   - 精确建模单节点离散可启动槽位（`Startable`）、cgroup `CPUSet` 核亲和、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 原子成组调度与 RoCE/IB 交换机亲和、[LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片；源码层通过 `depguard` 严禁模块间横向 `import`。

## 2. CQRS 双平面架构与第三方双轨集成策略

```mermaid
graph TB
    subgraph "调用方：第三方业务平台与自有交互端"
        direction LR
        ThirdParty["第三方业务平台 / 商业云后端<br/>(Tier 1 推荐主路径: 90% 团队)"]
        WebCLI["内嵌 Web 控制台 + kpctl CLI / MCP<br/>(独立全栈部署与功能演示)"]
        InfraTeam["自有监控与数仓的底层 K8s 团队<br/>(Tier 2 内核路径: 10% 团队)"]
    end

    subgraph "统一 API 与高速数据读平面：kp-hub (零编排状态机 · 零商业计费策略)"
        direction LR
        HubCtrl["编排控制网关<br/>REST / ConnectRPC -> K8s Impersonation"]
        HubO11y["可观测流式读平面<br/>旁路 APIServer 高并发日志与 GPU/LLM 指标"]
        HubMeter["计量归档与聚合平面<br/>Outbox 增量同步 + PostgreSQL / ClickHouse"]
    end

    ThirdParty & WebCLI --> HubCtrl & HubO11y & HubMeter

    subgraph "单集群自治执行内核：charts/kp-cluster (100% 断网闭环自治)"
        direction TB
        K8sAPI["Kubernetes APIServer (*.scclabs.dev/v1alpha1 CRDs)<br/>集群本地 RBAC 裁决 · 72h 计量 Outbox 缓冲"]
        O11yGW["kp-o11y-gateway + VictoriaMetrics + VictoriaLogs<br/>DCGM / vLLM 采集 · AST 级强制注入 namespace={ws}"]
        subgraph "核心与实验 Operator 矩阵"
            CoreOps["kp-operator-core<br/>workspace · storage · image · catalog · gateway · metering · observability"]
            WorkOps["kp-operator-workload<br/>主力: devbox · train · infer | 实验可选: rl · sandbox"]
        end
        K8sAPI --> CoreOps & WorkOps
    end

    HubCtrl -->|"低频声明式读写"| K8sAPI
    HubO11y == "Direct / mTLS Tunnel 高速直查" ==> O11yGW
    K8sAPI -. "增量归档 Sealed UsageRecord + GC" .-> HubMeter
    InfraTeam -. "client-go + apis/ 直连 CRD" .-> K8sAPI
```

### 2.1 为什么推荐第三方团队优先对接 `kp-hub` 接口而非裸调 K8s Operator？

| 评估维度 | 推荐标准路径（Tier 1）：对接 `kp-hub` 统一 REST / ConnectRPC 接口 | 底层内核路径（Tier 2）：仅部署并对接 K8s Operator（CRD + `client-go`） |
| :--- | :--- | :--- |
| **适用第三方团队（占比）** | **90% 研发团队**：企业 AI 平台团队、商业算力云后端、业务应用团队、AI Agent 编排系统 | **10% 基础设施团队**：已自建多集群 K8s 管控面、全局监控联邦与独立计费数仓的底层团队 |
| **高频可观测性查询** | **旁路加速、开箱即用**：经 `kp-hub` 直达集群 `kp-o11y-gateway` 获取多 Rank 实时/历史归档日志、标准化 GPU/LLM 指标与受限 PromQL，不冲击 `kube-apiserver` | 需自行建设并对接底层 Prometheus / 日志采集栈与多租户查询隔离网关 |
| **海量计量账单查询** | **数据库索引亚秒级聚合**：直接调用 `/api/v1/metering/*` 查询 PostgreSQL / ClickHouse 归档库，支持跨月跨区多维 `GROUP BY` 与游标对账导出 | 需自行编写同步服务在 72h 窗口内消费集群 etcd 中的 `UsageRecord` CR 抽入自有数仓 |
| **多集群穿透与库存感知** | 原生内置 mTLS 反向隧道（算力机房零入站端口）与跨可用区离散可启动槽位数（`Startable`）内存缓存 | 需自行管理多集群 KubeConfig 证书轮换、专线打通与节点资源缓存计算 |
| **商业策略解耦度** | 100% 纯净基础设施语义（不带任何免费额度、余额或套餐耦合） | 100% 纯净 Kubernetes 原生 CRD 语义（零控制器依赖 Go 子模块 `apis/`） |

## 3. 伴随式全链路 AI 研发与观测数据流

1. **离卡数据就绪（`Catalog` / `kp-fileagent` / `AICoder`）**：通过纯 CPU 异步物化任务、流式文件通道或纯 CPU 工作台准备代码与数据集落盘至 `SharedVolume`，零 GPU 槽位占用。
2. **交互式开发与增量固化（`DevBox` → `ImageBuild`）**：启动 `DevBox` 调试（支持挂起释放算力或切换 `0-GPU` 纯 CPU 规格），通过 `ImageBuild(mode=Snapshot)` 免运行时特权将系统盘 `upper/` 导出为训练镜像，全程实时观测容器 CPU/GPU/IOPS 水位。
3. **多机同步训练与慢节点诊断（`TrainJob` + `Observability`）**：提交多机 RDMA 训练任务，通过统一观测接口按 `rank` 与容错重跑轮次（`attempt`）检索实时/历史日志、观测跨节点 Tensor Core 偏斜度（Straggler）及物理节点硬件故障脱敏归因。
4. **在线推理与引擎级弹性伸缩（`InferService` + `Observability`）**：原地只读挂载产出权重上线单机或跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 服务，基于 [vLLM](https://docs.vllm.ai/en/latest/design/metrics/) / [llm-d](https://llm-d.ai/docs/operations/observability/model-server-metrics) 暴露的 `TTFT`、`ITL`、`KV-Cache` 与排队深度指标驱动自动扩缩容及金丝雀灰度验证。

## 4. 模块化单仓工程边界与 API 组全景

源码树通过 `.golangci.yml` `depguard` 与 `test/boundary` 强制隔离各业务模块（严禁 `modules/*` 横向互引及与 `hub/` 互引）：

| 模块分层 | 模块路径 | API Group (`v1alpha1`) | 核心 CRD / 服务契约 | 定位与成熟度 |
| :--- | :--- | :--- | :--- | :--- |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`、`AICoder` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（当前主力交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Workspace`、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` + `kp-fileagent` | **Core（配套底座）** |
| **配套底座服务** | `modules/observability` | `o11y.scclabs.dev` | `ObservabilityConfig`、`AlertRule` + `kp-o11y-gateway` | **Core（规划设计就绪）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | `UsageRecord`（72h Outbox）、`BillingRule` | **Core（集群侧已实现，DB 归档规划就绪）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前架构设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前架构设计）** |
| **统一 API 与读平面** | `hub/` | `cluster.scclabs.dev` | `ManagedCluster` + REST / ConnectRPC / O11y & Metering DB API | **Primary Integration / Standalone & Demo** |

## 5. 各子模块详细设计索引

- [前身子项目导入映射与模块缺口补齐总表](../design/legacy-migration-and-gap-analysis.md)
- **核心计算设计**：[开发机与轻量工作台 (`devbox`)](../design/devbox.md) · [分布式训练与压测 (`train`)](../design/train.md) · [推理服务 (`infer`)](../design/infer.md)
- **配套底座设计**：[租户工作空间 (`workspace`)](../design/workspace.md) · [存储管理 (`storage`)](../design/storage.md) · [镜像船坞 (`image`)](../design/image.md) · [模型与数据集目录 (`catalog`)](../design/catalog.md) · [网络与对外服务网关 (`gateway`)](../design/gateway-and-network.md) · [可观测性子模块 (`observability`)](../design/observability.md) · [资源计量与归档库 (`metering`)](../design/metering.md)
- **实验前瞻与统一网关**：[实验性：强化学习 (`rl`)](../design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](../design/experimental-sandbox.md) · [统一 API 网关与客户端 (`hub` & `kpctl`)](../design/hub-and-clients.md)

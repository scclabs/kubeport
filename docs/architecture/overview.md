# KubePort 总体架构设计文档

本文档从分布式系统与大规模 AI 算力基础设施的**第一性原理**出发，阐述 **KubePort** 的四大设计公理、**CQRS 读写分离双平面架构**、面向第三方团队的双轨集成策略、零信任纵深安全防线及模块化单仓隔离边界。

## 1. 四大第一性原理设计公理

1. **基础设施机制（Mechanism）与商业产品策略（Policy）严格正交**
   - 全栈只解决确定性的物理系统问题：多租户控制/存储/网络隔离、拓扑感知调度、算存状态解耦、OCI 增量层组装、高并发遥测读取与客观物理资源—时间积分计量；
   - **绝不内置商业产品策略**（无默认免费功能、无赠送额度或套餐折扣、无余额扣减或欠费停机逻辑），使第三方业务平台可直接消费干净的标准 API 与客观计量流水。
2. **CQRS 命令与高频查询职责分离（保护 etcd 与 `kube-apiserver`）**
   - **低频控制命令（Command）**走 Kubernetes CRD 与自治 Operator 状态机调谐；
   - **高频可观测性查询（Logs & Metrics）**旁路 `kube-apiserver`，由 `kp-hub` 经数据通道直连集群 `kp-o11y-gateway`（底层对接 [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) 与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）；
   - **海量长周期计量流水（Metering）**以集群 `UsageRecord` CR（含删除前强制结清钩子）作为 72h 断网防丢 Outbox 缓冲，异步幂等归档至中心 PostgreSQL / ClickHouse 数据库并定期 GC etcd。
3. **计算槽位与持久化状态彻底解耦（Compute-State Orthogonality）**
   - 计算 Pod 是随时可释放与跨规格重绑定的瞬态载体；开发环境持久化目录树（`{devbox}-system` 网络块存储 PVC）、两阶段原子校验落盘的模型/语料快照（`Catalog`）与静态根隔离并行卷（`SharedVolume`）是持久化锚点，贯通开发机挂起/`0-GPU` 改配、CSI 一致性快照转镜像、多机同步训练与零拷贝上线推理全闭环。
4. **物理硬件拓扑保真与单仓零横向耦合**
   - 精确建模节点离散可启动槽位（`Startable`）、大容量内存共享卷（`/dev/shm`）、cgroup v2 `CPUSet` 核亲和、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度与 RoCE/IB 亲和、[LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片；源码层通过 `depguard` 严禁模块间横向 `import`。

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
        K8sAPI["Kubernetes APIServer + Validating Webhook / CEL<br/>(*.scclabs.dev CRDs · 本地 RBAC · 72h 计量 Outbox)"]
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

### 2.1 双轨集成选型对比（详见 [第三方 API 对接参考](../deployment/api-integration-reference.md)）

| 评估维度 | 推荐标准路径（Tier 1）：对接 `kp-hub` 统一 REST / ConnectRPC 接口 | 底层内核路径（Tier 2）：仅部署并对接 K8s Operator（CRD + `client-go`） |
| :--- | :--- | :--- |
| **适用第三方团队（占比）** | **90% 研发团队**：企业 AI 平台团队、商业算力云后端、业务应用团队、AI Agent 编排系统 | **10% 基础设施团队**：已自建多集群 K8s 管控面、全局监控联邦与独立计费数仓的底层团队 |
| **高频可观测性查询** | **旁路加速、开箱即用**：直达集群 `kp-o11y-gateway` 获取多 Rank 实时/历史日志、标准化 GPU/LLM 指标与受限 PromQL，零 APIServer 队列抢占 | 需自行建设并对接底层时序/日志采集栈与多租户查询隔离网关 |
| **海量计量账单查询** | **数据库索引亚秒级聚合**：调用 `/api/v1/metering/*` 查询 PostgreSQL / ClickHouse 归档库，支持跨月跨区多维聚合与游标对账导出 | 需自行编写同步服务在 72h 窗口内消费集群 etcd 中的 `UsageRecord` CR 抽入自有数仓 |
| **多集群穿透与库存感知** | 内置 mTLS 反向隧道（算力机房零入站端口）与跨可用区离散可启动槽位数（`Startable`）内存缓存 | 需自行管理多集群 KubeConfig 证书轮换、专线打通与节点资源缓存 |

## 3. 多租户零信任纵深安全防线（详见 [安全与准入控制设计](./security-and-admission.md)）

平台不依赖前端拦截保障安全，而是在集群侧构建四道刚性防线：
1. **身份透传与禁裸 Pod 铁律**：经 Kubernetes Impersonation 落入集群本地四级 RBAC，租户仅可操作高层 CRD，严禁直接创建裸 `Pod`/`PV` 绕过控制器安全策略；
2. **准入控制（Validating Webhook & CEL）**：强制校验 `metadata.namespace == spec.workspace`、校验 `ResourcePool` 授权白名单并合成池级节点选择器/污点、保护 `*.scclabs.dev/*` 契约标签不可篡改、限制 `HostNetwork` 仅用于整机独占池；
3. **存储与运行时内核隔离**：并行存储 `SharedVolume` 在集群静态 `PV` 层物理锚定租户根路径（杜绝 `SubPath` 绕过），构建容器隔离于 `{workspace}-build` Rootless 环境，不可信 Agent 代码关入 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 虚拟化沙箱；
4. **东西向网络隔离与观测语法树沙箱**：默认下发拒绝跨租户互访的 `NetworkPolicy`（推荐 [Cilium](https://docs.cilium.io/en/stable/)），并在 `kp-o11y-gateway` 执行 AST 级命名空间锁死。

## 4. 模块化单仓工程边界与全平台 API 组全景

| 模块分层 | 模块路径 | API Group (`v1alpha1`) | 核心 CRD / 服务契约 | 定位与成熟度 |
| :--- | :--- | :--- | :--- | :--- |
| **核心计算目标** | `modules/devbox` | `devbox.scclabs.dev` | `DevBox`、`AICoder` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/train` | `train.scclabs.dev` | `TrainJob`、`TrainJobGroup`、`BenchmarkSuite` | **Core（当前主力交付）** |
| **核心计算目标** | `modules/infer` | `infer.scclabs.dev` | `InferService` | **Core（当前主力交付）** |
| **配套底座服务** | `modules/workspace` | `workspace.scclabs.dev` | `Workspace`、`ResourcePool`、`InstanceType`、`Queue`、`SSHKey` | **Core（配套底座）** |
| **配套底座服务** | `modules/storage` | `storage.scclabs.dev` | `SharedVolume`、`CloudDisk`、`ObjectMount`、`PublicData` | **Core（配套底座）** |
| **配套底座服务** | `modules/image` | `image.scclabs.dev` | `ClusterImage`、`ImageRegistry`、`ImageRepository`、`ImageBuild` | **Core（配套底座）** |
| **配套底座服务** | `modules/catalog` | `catalog.scclabs.dev` | `Model`、`ModelVersion`、`Dataset`、`DatasetVersion` | **Core（配套底座）** |
| **配套底座服务** | `modules/gateway` | `gateway.scclabs.dev` | `SSHGateway`、`SSHRoute` + 按需伸缩 `kp-fileagent` | **Core（配套底座）** |
| **配套底座服务** | `modules/observability` | `o11y.scclabs.dev` | `ObservabilityConfig`、`AlertRule` + `kp-o11y-gateway` | **Core（规划设计就绪）** |
| **配套底座服务** | `modules/metering` | `metering.scclabs.dev` | `UsageRecord`（72h Outbox + 删除前结清）、`BillingRule` | **Core（集群侧已实现，DB 归档规划就绪）** |
| **实验前瞻功能** | `modules/rl` | `rl.scclabs.dev` | `RLJob` | **Experimental（提前架构设计）** |
| **实验前瞻功能** | `modules/sandbox` | `sandbox.scclabs.dev` | `SandboxPool`、`Sandbox`、`SandboxClaim` | **Experimental（提前架构设计）** |
| **统一 API 平面** | `hub/` | `cluster.scclabs.dev` | `ManagedCluster` + 编排 / 可观测 / 计量数据库统一 API | **Primary Integration / Standalone & Demo** |

## 5. 延伸阅读索引

- **架构与安全运维**：[多租户零信任安全与准入控制设计](./security-and-admission.md) · [第三方平台对接 `kp-hub` API 参考规范](../deployment/api-integration-reference.md) · [生产高可用运维、GPU 故障自愈与升级灾备指南](../deployment/production-operations-and-ha.md)
- **模块设计与改进总账本**：[前身子项目导入、缺口补齐与 12 项工程改进总表](../design/legacy-migration-and-gap-analysis.md)

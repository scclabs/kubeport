# KubePort — 云原生 AI 算力编排底座与多集群统一 API 平台

**KubePort** 是一套从计算机系统与大规模分布式负载**第一性原理**构建的云原生 AI 算力基础设施单仓（Modular Monorepo）。项目严格剥离底层基础设施机制（Mechanism）与上层商业产品策略（Policy），不内置免费额度、套餐捆绑或商业账务耦合，通过 **CQRS（命令查询职责分离）双平面架构**同时保障集群控制面断网自治与高频可观测性/海量计量查询的极致吞吐。

## 核心架构定位与第三方集成策略

1. **推荐第三方标准集成入口：`kp-hub` 统一 API 与高速数据读平面（覆盖 90% 业务与平台团队）**
   - 考虑到监控曲线/多节点日志的高频并发查询不宜穿透 `kube-apiserver`，且百万级小时粒度计量流水需从关系型/列式数据库（PostgreSQL / ClickHouse）索引聚合，**推荐第三方业务系统直接对接 `kp-hub` 的 REST / ConnectRPC / OpenAPI 接口**。
   - `kp-hub` 保持零算力编排状态机与零商业策略耦合：写请求经 Kubernetes Impersonation 无状态转发至算力集群 CRD；可观测性读请求旁路直连集群 `kp-o11y-gateway`；计量查询直连归档数据库；同时内置 Web 控制台（`web/`）与 Human + Agent 双原生客户端（`kpctl` / MCP）用于独立全栈交付与演示。
2. **单集群自治执行内核：Kubernetes Operator 套件（面向 10% 自有监控与数仓底座团队）**
   - 算力集群控制面（`charts/kp-cluster`）与零控制器依赖的纯类型 Go 子模块（`apis/`）100% 基于标准 Kubernetes CRD（`{module}.scclabs.dev/v1alpha1`）闭环运行，断网或脱离 `kp-hub` 仍可独立自治，供已有成熟多集群 K8s 管控面与自有监控/计费数仓的底层基础设施团队按需嵌入。

## 功能版图与演进成熟度

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 核心基础设施原语概述 | 演进阶段 |
| :--- | :--- | :--- | :--- |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • **算存状态正交解耦**：`DevBox` 持久化 `upper/` 增量盘、挂起释放 100% 算力、`0-GPU` 纯 CPU 无损改配与纯 CPU 辅助工作台 `AICoder`<br>• **原子协同与拓扑亲和**：`TrainJob` 统一 DNS Rendezvous、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 成组调度、8 卡 RDMA 直通、`TrainJobGroup` 网格展开与 `BenchmarkSuite` 阶梯压测<br>• **冷启动保护与跨机分片**：`InferService` 零网格强依赖有序副本、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机 TP/PP 分片、零副本显存回收与金丝雀升级 | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **可观测性 (`o11y.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 租户命名空间/RBAC/零信任网络隔离、四类物理资源池、按节点离散槽位计算的 `InstanceType` 可启动数与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 工作守恒队列<br>• 全闪并行共享卷、高 IOPS 独占云盘、[JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 对象缓存挂载、单副本物理去重公共数据与 `kp-fileagent` 流式文件代理<br>• 节点预热公共镜像目录、[Harbor](https://goharbor.io/) 声明式物理配额与引用感知 GC、免运行时特权的四模 `ImageBuild` 及模型/数据集离卡异步物化<br>• 四层 SSH 网关与七层 Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 暴露<br>• **伴随式可观测与 Outbox 计量**：基于 [DCGM](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) / [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) / [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 的多 Rank 实时/历史日志、GPU/LLM 专项监控与硬件故障归因；集群 72h `UsageRecord` Outbox 防丢采集 + PostgreSQL/ClickHouse 归档与自动 GC | **当前主力交付与规划配套 (Core)** |
| **实验前瞻功能** | • **强化学习 (`rl.scclabs.dev`)**<br>• **安全沙箱 (`sandbox.scclabs.dev`)** | • `RLJob`：解耦 Rollout + Sandbox Env + Trainer 三角色异构池与进程内权重热同步<br>• `SandboxPool` / `SandboxClaim`：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 的常驻热池、CAS 无锁百毫秒领用与用完即毁零残留隔离 | **实验性提前设计 (Experimental)** |
| **统一 API 平面** | • **集群管理 (`cluster.scclabs.dev`)**<br>• **`kp-hub` / `web` / `kpctl`** | • **推荐第三方主集成面**：`ManagedCluster` Direct/mTLS Tunnel 接入、控制面无状态转发、高频可观测旁路网关、数据库级毫秒计量聚合、内嵌控制台与 `kpctl`/MCP | **标准 API 平面 / 独立部署与演示** |

## 快速开始

### 场景一：本地一键拉起完整训推与多集群联邦环境

```console
# 编译全部控制面二进制、内嵌前端控制台与 kpctl 客户端
$ make build

# 单集群训推闭环验证：Workspace -> DevBox -> Snapshot 镜像固化 -> TrainJob -> InferService
$ KEEP=1 ./hack/e2e/run.sh

# 多集群联邦与 kp-hub 统一网关环境：1 Hub + 2 可用区算力集群
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh
```

完整的生产可观测性栈、计量数据库与第三方平台 API 对接步骤请参阅 [部署指南（一）：`kp-hub` 统一平台部署、可观测性配置与第三方标准对接](./docs/deployment/standalone-and-demo.md)。

### 场景二：仅部署单集群 K8s Operator 内核（供自有监控与数仓底座团队集成）

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    --set deploymentMode=split \
    --set agent.enabled=false \
    --set modules.rl=false \
    --set modules.sandbox=false \
    --wait
```

详见 [部署指南（二）：底层 Kubernetes Operator 独立部署指南](./docs/deployment/operator-integration.md)。

## 文档导航目录（[`docs/`](./docs/README.md)）

- **架构与部署**
  - [总体架构设计（第一性原理、CQRS 双平面与双轨集成选型）](./docs/architecture/overview.md)
  - [部署指南（一）：`kp-hub` 统一平台部署、可观测性底座配置与第三方标准对接](./docs/deployment/standalone-and-demo.md)
  - [部署指南（二）：底层 Kubernetes Operator 独立部署指南](./docs/deployment/operator-integration.md)
- **用户使用指南**
  - [端到端 AI 工作流快速上手（`kpctl` & K8s YAML 双视角）](./docs/user-guide/quickstart.md)
  - [租户工作空间、算力资源池与队列管理](./docs/user-guide/workspace-and-resources.md)
  - [交互式开发机（`DevBox`）与轻量工作台（`AICoder`）](./docs/user-guide/devbox-and-aicoder.md)
  - [分布式训练任务、超参任务组与千卡压测](./docs/user-guide/training.md)
  - [推理服务部署、灰度升级与弹性扩缩容](./docs/user-guide/inference.md)
  - [存储、镜像中心、资产目录与 AI Agent（MCP）接入](./docs/user-guide/storage-image-catalog.md)
  - [计算负载日志检索、GPU/LLM 监控与故障归因诊断](./docs/user-guide/observability-and-diagnostics.md)
- **子项目设计导入与模块架构设计（`docs/design/`）**
  - [前身子项目导入映射与模块缺口补齐总表](./docs/design/legacy-migration-and-gap-analysis.md)
  - 核心计算模块：[开发机与轻量工作台 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座模块：[工作空间 (`workspace`)](./docs/design/workspace.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外服务网关 (`gateway`)](./docs/design/gateway-and-network.md) · [可观测性子模块 (`observability`)](./docs/design/observability.md) · [资源计量与归档库 (`metering`)](./docs/design/metering.md)
  - 统一网关与实验前瞻：[统一 API 网关与客户端 (`hub` & `kpctl`)](./docs/design/hub-and-clients.md) · [实验性：强化学习 (`rl`)](./docs/design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](./docs/design/experimental-sandbox.md)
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

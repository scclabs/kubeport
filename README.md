# KubePort — 云原生 AI 算力编排底座与多集群统一 API 平台

**KubePort** 是一套从计算机系统与大规模分布式调度**第一性原理**构建的云原生 AI 算力基础设施单仓（Modular Monorepo）。项目严格剥离底层基础设施机制（Mechanism）与上层商业产品策略（Policy），不内置免费额度、套餐捆绑或商业账务耦合，通过 **CQRS（命令查询职责分离）双平面架构**兼顾单集群控制面断网自治与高频可观测性/海量计量查询的高吞吐扩展。

## 核心架构定位与双轨集成策略

1. **推荐第三方标准集成路径：`kp-hub` 统一 API 与高速数据读平面（覆盖 90% 业务与平台团队）**
   - 算力编排写请求经 Kubernetes Impersonation 无状态映射为算力集群 CRD；高频日志与 GPU/LLM 监控读请求旁路 `kube-apiserver` 直达集群 `kp-o11y-gateway`；百万级小时粒度计量流水由集群 72h Outbox 异步幂等归档至中心 PostgreSQL / ClickHouse 数据库并定期 GC etcd。
   - 第三方业务平台只需对接一套标准 REST / ConnectRPC 接口（详见 [第三方 API 对接参考规范](./docs/deployment/api-integration-reference.md)）；同时内置 Web 控制台（`web/`）与 Human + Agent 双原生客户端（`kpctl` / MCP）用于独立全栈交付与演示。
2. **底层内核集成路径：Kubernetes Operator 套件（面向 10% 自有监控与数仓底座团队）**
   - 算力集群控制面（`charts/kp-cluster`）与零控制器依赖 Go 子模块（`apis/`）100% 基于标准 CRD（`{module}.scclabs.dev/v1alpha1`）闭环运行，脱离 `kp-hub` 仍可完全断网自治。

## 模块全景与演进成熟度

| 模块分层 | 包含模块与 API Group (`v1alpha1`) | 核心基础设施原语概述 | 演进阶段 |
| :--- | :--- | :--- | :--- |
| **核心计算负载** | • **开发机 (`devbox.scclabs.dev`)**<br>• **训练任务 (`train.scclabs.dev`)**<br>• **推理服务 (`infer.scclabs.dev`)** | • **算存状态正交解耦**：`DevBox` 网络块盘持久化环境目录、挂起释放 100% 算力、安全跨节点 `0-GPU` 改配与纯 CPU 工作台 `AICoder`<br>• **原子协同与快速止损**：`TrainJob` 标准无头服务 FQDN、[Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 精确资源乘积成组调度、8 卡 RDMA 直通、单点故障全组止损续训、`TrainJobGroup` 受控并发网格与 `BenchmarkSuite` 阶梯压测<br>• **冷启动保护与分片灰度**：`InferService` 30m `StartupProbe` 保护、可选 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 多机显存分片、双 Service 金丝雀切流与零副本显存回收 | **当前主力交付 (Core)** |
| **配套底座服务** | • **工作空间 (`workspace.scclabs.dev`)**<br>• **存储管理 (`storage.scclabs.dev`)**<br>• **镜像船坞 (`image.scclabs.dev`)**<br>• **资产目录 (`catalog.scclabs.dev`)**<br>• **对外网关 (`gateway.scclabs.dev`)**<br>• **可观测性 (`o11y.scclabs.dev`)**<br>• **资源计量 (`metering.scclabs.dev`)** | • 零信任 RBAC/CEL 准入控制、东西向网络隔离、池级与规格选择器合成、离散节点可启动数 `Startable` 与 [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/) 工作守恒队列<br>• 静态 PV 根路径隔离并行卷 `SharedVolume`、网络全闪 `CloudDisk`、[JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 对象缓存挂载、跨空间只读 `PublicData` 与按需休眠 `kp-fileagent`<br>• 节点预热 `ClusterImage`、[Harbor](https://goharbor.io/) 声明式物理配额与末位标签级联 GC、主空间统一提交的四模 `ImageBuild`（CSI 快照一致性导出）及两阶段原子校验 `Catalog`<br>• 单端口 `sshpiperd` 路由与七层 [Gateway API](https://gateway-api.sigs.k8s.io/) 暴露<br>• 基于 [DCGM](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) / [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) / [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 的伴随式日志监控与硬件异常归因；删除前强制结清的 72h `UsageRecord` Outbox + PostgreSQL/ClickHouse 归档 | **当前主力交付与规划配套 (Core)** |
| **实验前瞻功能** | • **强化学习 (`rl.scclabs.dev`)**<br>• **安全沙箱 (`sandbox.scclabs.dev`)** | • `RLJob`：多角色联合准入防死锁，解耦 Rollout + Sandbox Env + Trainer 三角色池与原子权重热同步<br>• `SandboxPool` / `SandboxClaim`：基于 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/) 的常驻热池、`sandbox-agent` PID 1 守护、CAS 百毫秒领用与用完即毁隔离 | **实验性提前设计 (Experimental)** |
| **统一 API 平面** | • **集群管理 (`cluster.scclabs.dev`)**<br>• **`kp-hub` / `web` / `kpctl`** | • **推荐第三方主集成面**：`ManagedCluster` Direct/mTLS Tunnel 接入、控制无状态转发、高频可观测旁路网关、数据库级毫秒计量聚合、内嵌控制台与 `kpctl`/MCP | **标准 API 平面 / 独立部署与演示** |

## 快速开始

```console
# 编译全部控制面二进制、内嵌前端控制台与 kpctl 客户端
$ make build

# 本地单集群训推闭环验证：Workspace -> DevBox -> Snapshot 镜像固化 -> TrainJob -> InferService
$ KEEP=1 ./hack/e2e/run.sh

# 本地 1 Hub + 2 可用区算力集群联邦与控制台演示环境
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh
```

## 完整文档导航（[`docs/`](./docs/README.md)）

- **架构、安全、部署与运维**
  - [总体架构设计（四大第一性原理与 CQRS 双平面）](./docs/architecture/overview.md)
  - [多租户零信任安全模型与准入控制（Webhook / CEL）设计](./docs/architecture/security-and-admission.md)
  - [部署指南（一）：`kp-hub` 统一平台部署、可观测底座配置与第三方标准对接](./docs/deployment/standalone-and-demo.md)
  - [第三方平台对接 `kp-hub` 统一 API 参考规范](./docs/deployment/api-integration-reference.md)
  - [部署指南（二）：底层 Kubernetes Operator 独立部署指南](./docs/deployment/operator-integration.md)
  - [生产高可用运维、GPU 节点故障自愈与升级灾备指南](./docs/deployment/production-operations-and-ha.md)
- **用户使用指南**
  - [（一）端到端 AI 工作流快速上手](./docs/user-guide/quickstart.md) · [（二）租户工作空间、算力池与队列](./docs/user-guide/workspace-and-resources.md) · [（三）开发机与轻量工作台](./docs/user-guide/devbox-and-aicoder.md) · [（四）分布式训练与千卡压测](./docs/user-guide/training.md) · [（五）推理服务部署与弹性伸缩](./docs/user-guide/inference.md) · [（六）存储、镜像、目录与 MCP 接入](./docs/user-guide/storage-image-catalog.md) · [（七）日志检索、GPU/LLM 监控与故障归因](./docs/user-guide/observability-and-diagnostics.md)
- **子项目设计导入、模块设计与审查改进账本（`docs/design/`）**
  - [前身子项目导入、缺口补齐与 12 项深度工程改进总表](./docs/design/legacy-migration-and-gap-analysis.md)
  - 核心计算：[开发机 (`devbox`)](./docs/design/devbox.md) · [分布式训练 (`train`)](./docs/design/train.md) · [推理服务 (`infer`)](./docs/design/infer.md)
  - 配套底座：[工作空间 (`workspace`)](./docs/design/workspace.md) · [存储管理 (`storage`)](./docs/design/storage.md) · [镜像船坞 (`image`)](./docs/design/image.md) · [模型与数据集目录 (`catalog`)](./docs/design/catalog.md) · [网络与对外网关 (`gateway`)](./docs/design/gateway-and-network.md) · [可观测性 (`observability`)](./docs/design/observability.md) · [资源计量与归档库 (`metering`)](./docs/design/metering.md)
  - 统一网关与实验前瞻：[统一 API 网关与客户端 (`hub` & `kpctl`)](./docs/design/hub-and-clients.md) · [实验性：强化学习 (`rl`)](./docs/design/experimental-rl.md) · [实验性：安全沙箱 (`sandbox`)](./docs/design/experimental-sandbox.md)
- **研发规范**：[工程守则 (`AGENTS.md`)](./AGENTS.md) · [控制台视觉系统 (`DESIGN.md`)](./DESIGN.md)

## 研发构建与三级验证命令

```console
$ make generate manifests   # 生成 DeepCopy 代码并同步渲染 charts/kp-cluster/crds 与 RBAC
$ make lint                 # 运行 golangci-lint (含 depguard 跨模块零耦合静态防火墙检查)
$ make test                 # 第一层：纯函数与控制器单元测试 (支持 MOD=devbox 按模块加速)
$ make test-integration     # 第二层：基于 envtest 真实 APIServer + Chart CRDs 控制面集成测试
$ make e2e                  # 第三层：基于 Kind + Helm + 真实 Kubelet 端到端全闭环测试
```

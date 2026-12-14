# KubePort

KubePort 是面向 Kubernetes 与云原生 AI 算力场景的**模块化 Operator 生态套件与伞状 Helm 发行包**。生态由 **12 个独立自治的 `*.scclabs.dev` Kubernetes Operator**（通过伞状 Chart `charts/kubeport` 聚合，共锁定 46 个声明式 CRD）与 **5 个节点运行时/存储/硬件健康底座组件**（独立 OCI Chart 部署）组成，完整覆盖多租户空间治理、交互式 GPU 开发机、分布式训练、大模型分布式推理、SSH/文件接入、存储防误删、可观测与计量治理以及模型/数据集资产投影。

- **纯声明式 Kubernetes 原生**：所有资源编排、准入护栏与生命周期控制均由各子项目 Operator 原生实现，直接通过 `kubectl`、Helm 或 GitOps 工具链管理，零外部数据库依赖。
- **自治解耦、按需组装**：各子项目代码与发版完全独立，既可通过伞状 Chart 一键组合交付，也可在任意存量集群按需单独安装或裁减。
- **控制台与网关按需可选**：伞状 Chart 默认仅部署 Operator 子项目（`api.enabled=false`）；需要可视化界面、统一 HTTP/OpenAPI 透传或 CLI/MCP 排障时，可按需开启无状态网关与内嵌控制台（详见[可选组件说明](#可选组件web-控制台api-网关与-kpctl)与子文档）。

## 架构总览

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/architecture-overview-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="./docs/architecture-overview-light.svg">
  <img alt="KubePort 生态组织架构总览" src="./docs/architecture-overview-light.svg">
</picture>

> 上图与下文的分级/成熟度一一对应：接入层 → 可选管理面 `kp-apiserver` → 控制面，契约锁定 46 个 CRD，伞状 Chart 聚合 L1–L4 共 12 个 Operator，L0 节点底座独立部署。

## 子项目分级与成熟度全景

生态全部 **17 个子项目**按**架构基础性与平台重要性**划分为 `L0`–`L4` 五个层级，并按工程完备度与生产验证深度标识三档**成熟度**：

- **基础性与重要性分级（`L0`–`L4`）**
  - **L0 · 节点运行时与硬件底座**：宿主机 containerd NRI 插件、块存储 CSI 驱动与物理 GPU/RDMA 节点健康隔离算子，以独立 Chart 按节点形态部署。
  - **L1 · 多租户与算力治理底座**：多租户空间隔离、物理资源池、算力规格目录、Kueue 队列配额与两级 SA 身份准入基石，是全栈上层算子共享的运行底座。
  - **L2 · 核心 AI 算力与基础配套**：交互式开发、分布式训练、大模型推理三大主力工作负载（`L2 核心算力`），以及支撑远程直连与持久化卷防误删的基础设施算子（`L2 基础配套`）。
  - **L3 · 可观测性与计量治理**：多租户指标凭据签发、VictoriaMetrics 隔离查询网关、托管 Grafana 编排与确定性资源计量，提供平台级监控隔离与成本核算底座。
  - **L4 · 研发工程与数据资产扩展**：集群内无根镜像构建、按需 WebDAV 文件传输、共享模型中心与公共数据集只读投影，面向研发流水线与资产分发按需选装。
- **三档成熟度标准**
  - **`GA`（规模生产验证）**：经多集群规模生产环境长期运行验证，核心控制循环、安全准入护栏与契约高度收敛稳定。
  - **`Beta`（生产就绪公测）**：核心编排、故障恢复与安全边界完备，已在生产/准生产环境持续验证，适合作为主力组件部署。
  - **`Alpha`（早期功能演进）**：端到端主干功能可用或处于早期孵化演进阶段，高级特性、CRD 契约与实现仍可能随架构收敛调整，建议按需在测试或受控环境评估启用。

### 1. Kubernetes Operator 子项目（`charts/kubeport` 伞状 Chart 聚合，共 12 个）

| 子项目 | 分级 | 成熟度 | Chart 版本 | 默认开启 | 核心 CRD 与职责 |
| --- | --- | --- | --- | --- | --- |
| [`workspace`](https://github.com/scclabs/workspace) | **L1 治理底座** | `Beta` | `0.25.0` | 是 | `Workspace`、`WorkspaceTemplate`、`ResourcePool`、`InstanceType`、`NamespaceQueue`、`NamespaceStorage`、`NamespaceAccess` 等 11 个 CRD：多租户命名空间与存量 Namespace 模块化治理（网络隔离、配额、Kueue 队列、存储、两级 SA 授权、镜像仓库、监控发现）、GPU 池化规格目录与准入护栏 |
| [`devbox`](https://github.com/scclabs/devbox) | **L2 核心算力** | `Beta` | `0.12.0` | 是 | `DevBox`、`DevBoxCommit`、`DevBoxOperation`、`DevBoxTemplate`、`ImagePrewarm`：交互式 AI/GPU 开发环境，无特权根盘持久化、流式在线 OCI 镜像固化、闲置回收与 0-GPU 镜像预热 |
| [`trainjob`](https://github.com/scclabs/trainjob) | **L2 核心算力** | `Alpha` | `0.5.0` | 是 | `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`：基于 Kubeflow Trainer v2 与 Kueue 的分布式训练、成组排队、超参扫描、故障节点自动排除（联动 `nodehealth`）与 NCCL 压测 |
| [`infersvc`](https://github.com/scclabs/infersvc) | **L2 核心算力** | `Alpha` | `0.4.1` | 是 | `InferenceService`、`ModelRoute`、`LoRABinding`、`RolloutChannel`、`TokenRateLimitPolicy`：分布式推理与 MaaS 网关，支持单机/LWS 多机 Ray/PD 分离、`llm-d` EPP 路由、Multi-LoRA、RL 在线权重同步与 Token 限流 |
| [`sshgw`](https://github.com/scclabs/sshgw) | **L2 基础配套** | `Beta` | `0.7.0` | 是 | `SSHGatewayClass`、`SSHGateway`、`SSHRoute`、`SSHAccessPolicy`、`SSHReferenceGrant`：基于 `sshpiper` 的多租户 SSH 反向代理网关，公钥鉴权、CIDR ACL 与源 IP 保留 |
| [`voltrash`](https://github.com/scclabs/voltrash) | **L2 基础配套** | `Beta` | `0.6.1` | 是 | `TrashedVolume`：基于 PV `Retain` 托管的原生 PVC 回收站、租户自助恢复与到期自动清理 |
| [`metering`](https://github.com/scclabs/metering) | **L3 可观测与计量** | `Alpha` | `0.6.0` | 否 | `ResourceMeter`、`ResourceUsage`、`ResourceUsageSummary`：基于 KEP-753 申请量与 UTC 整点窗口切片的 CPU、内存、GPU、RDMA 及 PVC 确定性计费计量与汇总 |
| [`observability`](https://github.com/scclabs/observability) | **L3 可观测与计量** | `Alpha` | `0.2.0` | 否 | `MetricsTenant`、`MetricsView`、`TenantAlertRule`：命名空间级指标凭据签发、无状态 VictoriaMetrics 隔离查询网关、多空间只读视图、租户告警规则与多租户 Grafana Org/数据源编排 |
| [`fileserver`](https://github.com/scclabs/fileserver) | **L4 研发与资产扩展** | `Alpha` | `0.6.3` | 否 | `FileServer`：基于 `dufs` 的按需 HTTPS/WebDAV 文件服务、STS 前向鉴权与闲置自动缩容 |
| [`imgbuild`](https://github.com/scclabs/imgbuild) | **L4 研发与资产扩展** | `Alpha` | `0.5.0` | 否 | `ImageBuild`、`ImageBuildTemplate`：基于零特权用户态执行器（`restricted` PSS、三阶段特权拆分）的集群内安全容器镜像构建与推送 |
| [`modelhub`](https://github.com/scclabs/modelhub) | **L4 研发与资产扩展** | `Alpha` | `0.3.0` | 否 | `ClusterModelPool`、`ClusterModel`、`Model`、`ModelSyncJob`、`ModelWarmup`：共享全闪存储与 Harbor（OCI v1.1 / ModelPack）模型资产注册、声明式同步、CAS 预热缓存与只读投影 |
| [`datadock`](https://github.com/scclabs/datadock) | **L4 研发与资产扩展** | `Alpha` | `0.2.0` | 否 | `ClusterDatasetPool`、`ClusterDataset`、`Dataset`：集群公共与租户私有数据集只读 Shadow PV/PVC 投影与 Pod 挂载注入 |

### 2. 节点运行时、存储与硬件健康底座（独立 OCI Chart 部署，共 5 个）

| 子项目 | 分级 | 成熟度 | Chart 版本 | 部署形态 | 职责 |
| --- | --- | --- | --- | --- | --- |
| [`overlay-nri`](https://github.com/scclabs/overlay-nri) | **L0 节点运行时底座** | `Beta` | `0.3.1` | `kube-system` NRI DaemonSet | 宿主机 containerd NRI（`10-overlay-nri`）+ OCI Hook，为 `DevBox` 及任意无特权容器提供全系统根盘 `userxattr` OverlayFS 持久化（零特权容器、零端口、兼容 `RuntimeDefault` Seccomp） |
| [`docker-nri`](https://github.com/scclabs/docker-nri) | **L0 节点运行时底座** | `Beta` | `0.6.0` | `kube-system` NRI DaemonSet | 宿主机 containerd NRI（`20-docker-nri`），在 PSA `baseline` 无特权护栏下为 Pod 提供沙箱化专属 Docker Engine（支持 `docker run`/`compose`/`build`、受控 `--gpus` 透传、容器存储池零拷贝与块盘持久化双模式） |
| [`resview-nri`](https://github.com/scclabs/resview-nri) | **L0 节点运行时底座** | `Beta` | `0.3.0` | `kube-system` NRI DaemonSet | 宿主机 containerd NRI 插件（`05-resview-nri`），为无特权容器挂载隔离的 `/proc` / cgroup 资源视图，使 `nproc`/`free`/`lscpu`/GPU 拓扑准确反映容器配额 |
| [`loop-csi`](https://github.com/scclabs/loop-csi) | **L0 存储运行时底座** | `Alpha` | `0.2.1` | CSI Driver（`loop.csi.scclabs.dev`） | 在 GPFS / VAST NFS / CephFS 等共享文件系统之上通过稀疏 `disk.img` 提供本地 `ext4` 语义 RWO 卷，支持三重单写者锁、在线扩容与快照克隆 |
| [`nodehealth`](https://github.com/scclabs/nodehealth) | **L0 硬件健康底座** | `Alpha` | `0.3.0` | 独立集群级 Operator Chart | `nodehealth.scclabs.dev/v1alpha1`（`NodeReport`）：GPU/RDMA 计算节点故障疑似聚合、主动诊断体检与异常节点自动隔离（与租户网关 RBAC 物理隔离） |

各子项目的架构关系、CRD 清单与上游依赖生态详见 [生态子项目说明](./docs/ecosystem.md)。

## 快速开始

### 1. 部署默认 Operator 套件（L1 + L2）

> `L0` 节点底座组件（如 `devbox` 无特权根盘持久化所需的 `kube-system/overlay-nri`）因需宿主机与系统命名空间权限，作为独立 Helm Release 按需前置安装，命令见 [部署指南 · 前置节点底座](./docs/deployment.md#1-前置节点底座l0按需独立安装)。

伞状 Chart 默认部署 L1 治理底座与 L2 核心算力/配套共 6 个 Operator，安装后可直接通过 `kubectl` 操作原生 CRD：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --create-namespace \
  --wait --timeout 10m
```

### 2. 按需开关扩展子项目（L3 / L4）

任意 Operator 均可通过 `<subchart>.enabled=true/false` 独立启停：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --set metering.enabled=true \
  --set fileserver.enabled=true \
  --set imgbuild.enabled=true \
  --wait --timeout 10m
```

## 可选组件：Web 控制台、API 网关与 `kpctl`

本仓库同时提供**默认关闭（`api.enabled=false`）**的纯无状态、零业务逻辑管理组件，供需要 Web 界面、外部平台 HTTP 接入或命令行/AI Agent 排障的场景按需开启（`--set api.enabled=true`）：

- **Web 控制台与无状态网关（`kp-apiserver`）**：内嵌运维控制台（`/`）与 OpenAPI 3.1 Inspector（`/docs`），复用 `workspace` 原生 ServiceAccount `TokenReview` / API Key / OIDC 鉴权，提供白名单 CRD 零翻译透传与 8 跳工作负载排障。开启方式与详细说明见 [Web 控制台与可选网关](./docs/console.md)、[部署指南](./docs/deployment.md) 与 [REST API 参考](./docs/api.md)。
- **运维 CLI 与 MCP 服务（`kpctl`）**：面向终端与 Agent（`KP_AGENT=1`）的排障客户端及能力自适应 STDIO MCP 服务。详见 [`kpctl` CLI 与 MCP](./docs/cli-mcp.md)。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [生态子项目](./docs/ecosystem.md) | 12 个伞状 Operator 与 5 个 L0 底座组件的分级、成熟度标准、CRD 契约与上游依赖 |
| [部署指南](./docs/deployment.md) | Operator 伞状 Chart 部署、子项目按需开关、可选网关/控制台开启方式与完整 Helm 参数 |
| [多租户可观测性与指标网关](./docs/observability.md) | `observability` 子项目配置、自建/托管 Grafana 命名空间隔离接入与双栈凭据 |
| [Web 控制台与可选网关](./docs/console.md) | 可选开启的内嵌 Web 控制台（`/`）、OpenAPI Inspector（`/docs`）、`kp-apiserver` 组件职责与前端开发 |
| [认证、安全隔离与平台接入](./docs/security.md) | 可选网关的 Fail-Closed 认证、`workspace` 两级身份与四档角色、Impersonation RBAC 与外部平台接入 |
| [REST API 参考](./docs/api.md) | 可选网关的探针/认证/STS、脱敏目录、8 跳排障与 46 个锁定 CRD + PVC 透传策略 |
| [`kpctl` CLI 与 MCP](./docs/cli-mcp.md) | 可选运维 CLI、`KP_AGENT=1` 机器模式与 7 个 STDIO MCP 排障工具 |
| [架构与边界](./docs/architecture.md) | Operator 与可选网关职责边界、CRD 契约锁机制、请求链路与 Go 包红线 |
| [开发指南](./docs/development.md) | 本地构建校验、`sync-crds` 契约同步、调试方式与研发红线 |

## 本地构建与校验

```bash
make fmt && make verify && make web-verify && make build && make test && make lint
```

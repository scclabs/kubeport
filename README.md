# KubePort

KubePort 是面向 Kubernetes 与云原生 AI 算力场景的**模块化 Operator 生态套件与伞状 Helm 发行包**。生态由 **14 个独立自治的 `*.scclabs.dev` Kubernetes Operator**（通过伞状 Chart `charts/kubeport` 聚合且**均默认开启**，共锁定 35 个声明式 CRD）与 **5 个节点运行时/存储/硬件健康底座组件**（独立 OCI Chart 部署）组成，完整覆盖多租户治理与可观测计量、交互式 GPU 开发机、分布式训练、大模型分布式推理、SSH/网关鉴权/出口代理/文件接入、存储防误删以及镜像/模型/数据集资产供给。

- **纯声明式 Kubernetes 原生**：所有资源编排、准入护栏与生命周期控制均由各子项目 Operator 原生实现，内部平台与外部客户直接对接 `kube-apiserver`（或通过 `kubectl`、Helm、GitOps）操作原生 CRD，零外部数据库依赖。
- **开箱全量、按需裁减**：伞状 Chart 默认启用全部 14 个 Operator 子项目，一键交付完整平台能力；各子项目代码与发版完全独立，支持通过 `<subchart>.enabled=false` 按需裁减或在存量集群单独安装。
- **参考管理面按需可选**：伞状 Chart 默认仅部署 Operator 子项目与 APF 租户限流护栏（`api.enabled=false`）；命令行与 AI Agent 操作收敛至原生 `kubectl` + 各子项目 `kubectl-*` 插件 + 官方 [Agent Skill](./skills/kubeport/SKILL.md)；内嵌 Web 控制台与无状态网关 `kp-apiserver` 仅作为可选的**产品设计参考**与可视化排障入口按需开启（详见[可选参考管理面](#可选参考管理面web-控制台与无状态-api-网关)与子文档）。

## 架构总览

```mermaid
flowchart TB
  subgraph Clients["接入层 · Clients（直连主路径）"]
    direction TB
    C1["内部平台 / 外部客户<br/>直连原生 K8s API / CRD"]
    C2["kubectl / Helm / GitOps<br/>声明式运维"]
    C3["用户 Grafana<br/>经 vmgw 原生凭据查指标"]
    C4["SSH / 文件客户端<br/>sshgw · fileserver"]
  end

  subgraph Mgmt["可选参考管理面（api.enabled=false）"]
    direction TB
    REF["kp-apiserver · Web 控制台<br/>产品设计参考 · 透传与排障"]
  end

  subgraph K8s["控制面 · kube-apiserver"]
    APISRV["原生 CRD CRUD & Watch · 非敏感核心资源只读缓存<br/>contracts/ 编译期 CRD 契约锁 + policy.go 白名单"]
  end

  subgraph Umbrella["伞状 Chart（charts/kubeport · 14 个自治 Operator，均默认开启）"]
    direction TB
    L1["L1 治理与运营<br/>workspace<br/>observability<br/>metering"]
    L2["L2 核心算力<br/>devbox<br/>training<br/>inference"]
    L3["L3 接入、网络与存储<br/>sshgw · gateway-authz · egress-proxy<br/>fileserver · voltrash"]
    L4["L4 工程与资产<br/>imgbuild<br/>modeldock<br/>datadock"]
  end

  subgraph NodeBase["L0 节点运行时、存储与硬件健康底座（独立 OCI Chart）"]
    L0["overlay-nri · docker-nri · resview-nri · loop-csi · nodehealth"]
  end

  subgraph Upstream["上游依赖生态"]
    UP["Kueue · Kubeflow Trainer v2 / JobSet · LeaderWorkerSet · Gateway API / llm-d · Cilium · Harbor · containerd NRI"]
  end

  Clients -->|"原生 K8s API / CRD（直连主路径）"| K8s
  Clients -->|"SSH · FileServer · vmgw"| Umbrella
  Mgmt -.->|"白名单零翻译透传 / 只读缓存（可选参考）"| K8s
  K8s -->|"原生 CRD Watch & Reconcile"| Umbrella
  Umbrella --> NodeBase
  Umbrella --> Upstream

  style Mgmt stroke-dasharray: 5 5
```

> 架构图仅展示稳定的分层拓扑与请求链路（不含动态版本号或 CRD 计数）；各子项目 Chart 版本、CRD API 版本与职责清单以下表为唯一真相源。

## 子项目分级与 CRD API 版本全景

生态全部 **19 个子项目**按**架构分层与职责边界**划分为 `L0`–`L4` 五个层级（`5 + 3 + 3 + 5 + 3`），并直接以 Kubernetes **CRD API 版本**标识各算子的 API 稳定阶段：

- **架构职责分级（`L0`–`L4`）**
  - **L0 · 节点运行时与硬件底座**（5 个，独立 OCI Chart）：宿主机 containerd NRI 插件、块存储 CSI 驱动与物理 GPU/RDMA 节点健康隔离算子，按节点形态独立部署。
  - **L1 · 多租户治理与运营底座**（3 个，伞状默认开启）：多租户空间隔离、物理资源池与规格目录、Kueue 三层队列配额、原生两级身份、指标隔离查询网关与确定性资源计量，构成跨命名空间统一治理与运营基石。
  - **L2 · 核心 AI 算力工作负载**（3 个，伞状默认开启）：交互式 GPU 开发环境、分布式训练执行内核、分布式大模型推理与 MaaS 网关三大核心算力引擎。
  - **L3 · 租户接入、网络与存储配套**（5 个，伞状默认开启）：多租户 SSH 反向代理接入、Gateway API 路由鉴权与 IP 访问控制、异构集群双层出口代理与正交 Pod 注入、按需 HTTPS/WebDAV 文件传输与持久化卷防误删回收站，保障日常连接、网络边界与数据安全。
  - **L4 · 研发工程与数据资产**（3 个，伞状默认开启）：集群内零特权镜像构建、共享/私有模型资产中心与公共/私有数据集只读投影，支撑 AI 研发与资产供给流水线。
- **CRD API 版本规范（遵循 Kubernetes API 稳定性约定）**
  - **`v1`（稳定版）**：CRD 契约与语义高度收敛，提供长期向后兼容保障。
  - **`v1beta1`（公测版）**：核心字段结构与控制语义基本稳定，具备升级转换与兼容保障。
  - **`v1alpha1`（演进版）**：端到端主干能力可用，CRD 字段结构仍可能随架构收敛调整，升级前请核对子项目 Release Notes。
  - **`—`（无 CRD）**：宿主机容器运行时 NRI 插件或 CSI 存储驱动，不引入自定义 CRD。

### 1. Kubernetes Operator 子项目（`charts/kubeport` 伞状 Chart 聚合，共 14 个，均默认开启）

| 子项目 | 分级 | CRD API 版本 | Chart 版本 | 核心 CRD 与职责 |
| --- | --- | --- | --- | --- |
| [`workspace`](https://github.com/scclabs/workspace) | **L1 治理与运营** | `v1alpha1` | `0.29.0` | `Workspace`、`WorkspaceTemplate`、`ResourcePool`、`InstanceType`：多租户命名空间与存量 Namespace 纳管治理（网络隔离、配额、Kueue 三层队列、存储池白名单、可选 Harbor 仓库、Agent 访问模式）、GPU 池化规格目录、零 CRD 原生 SA/RBAC 访问控制与准入护栏 |
| [`observability`](https://github.com/scclabs/observability) | **L1 治理与运营** | `v1alpha1` | `0.2.1` | `MetricsTenant`、`MetricsView`、`TenantAlertRule`：命名空间级指标凭据签发、无状态 VictoriaMetrics 隔离查询网关、多空间只读视图、租户告警规则与多租户 Grafana Org/数据源编排 |
| [`metering`](https://github.com/scclabs/metering) | **L1 治理与运营** | `v1alpha1` | `0.8.1` | `ResourceMeter`、`ResourceUsage`、`ResourceUsageSummary`：基于 KEP-753 申请量与 UTC 整点窗口切片的 CPU、内存、GPU、RDMA 及 PVC 确定性计费计量、汇总与多 Sink 零信任导出 |
| [`devbox`](https://github.com/scclabs/devbox) | **L2 核心算力** | `v1alpha1` | `0.17.0` | `DevBox`、`DevBoxCommit`、`DevBoxOperation`、`DevBoxTemplate`、`ImagePrewarm`：交互式 AI/GPU 开发环境，无特权根盘持久化、流式在线 OCI 镜像固化（支持 `optimizeBaseLayers`）、可选受控 `kubernetesAccess`、闲置回收与 0-GPU 镜像预热 |
| [`training`](https://github.com/scclabs/training) | **L2 核心算力** | `v1alpha1` | `0.13.0` | `TrainTask`：框架无关的统一 `spec.roles[]` 分布式 GPU 训练内核（JobSet + Kueue + 内置纯 Go `ssh`/`sshd` 与 `hostfile` + 就地预检），支持容错预算、故障节点自动排除与失败现场保留排障 |
| [`inference`](https://github.com/scclabs/inference) | **L2 核心算力** | `v1alpha1` | `0.10.0` | `InferenceDeployment`：基于统一 `spec.roles[]` 的分布式大模型推理编排算子，支持单机/LWS 多机/异构 PD 分离、`llm-d` EPP 智能路由、声明式 1:1 `HTTPRoute` 暴露、Gang 调度、KEDA 弹性与硬件故障自愈 |
| [`sshgw`](https://github.com/scclabs/sshgw) | **L3 接入、网络与存储** | `v1alpha1` | `0.7.1` | `SSHGatewayClass`、`SSHGateway`、`SSHRoute`、`SSHAccessPolicy`、`SSHReferenceGrant`：基于 `sshpiper` 的多租户 SSH 反向代理网关，公钥鉴权、CIDR ACL 与源 IP 保留 |
| [`gateway-authz`](https://github.com/scclabs/gateway-authz) | **L3 接入、网络与存储** | `v1alpha1` | `0.3.0` | `HTTPAccessPolicy`：网关无关 Envoy gRPC v3 / HTTP `ext_authz` 服务，支持 Gateway API（`HTTPRoute`/`GRPCRoute`）路由级 Basic/Bearer/API Key 鉴权与命名空间/路由/服务级 IP CIDR 访问控制 |
| [`egress-proxy`](https://github.com/scclabs/egress-proxy) | **L3 接入、网络与存储** | `v1alpha1` | `0.2.0` | `EgressProxy`：面向无公网与直连异构 GPU 集群的双层出口代理（可选平台公共 Squid 代理 + 租户 BYOP 托管/外部代理）与正交双标签 Pod 代理注入，内建防 SSRF 与强制 `NO_PROXY` |
| [`fileserver`](https://github.com/scclabs/fileserver) | **L3 接入、网络与存储** | `v1alpha1` | `0.6.3` | `FileServer`：按需 HTTP 文件服务、STS 前向鉴权与闲置自动缩容 |
| [`voltrash`](https://github.com/scclabs/voltrash) | **L3 接入、网络与存储** | `v1alpha1` | `0.7.0` | `TrashedVolume`：基于 PV `Retain` 托管的原生 PVC 回收站、租户自助恢复与到期自动清理 |
| [`imgbuild`](https://github.com/scclabs/imgbuild) | **L4 工程与资产** | `v1alpha1` | `0.6.4` | `ImageBuild`：基于零特权用户态执行器（`restricted` PSS、三阶段特权拆分）的集群内安全容器镜像构建与推送 |
| [`modeldock`](https://github.com/scclabs/modeldock) | **L4 工程与资产** | `v1alpha1` | `0.4.1` | `ClusterModelPool`、`ClusterModel`、`Model`、`ModelSyncJob`、`ModelWarmup`：全闪共享文件系统公共与租户私有模型只读 Shadow PV/PVC 投影、Pod 注解挂载注入、多源声明式同步与节点缓存预热 |
| [`datadock`](https://github.com/scclabs/datadock) | **L4 工程与资产** | `v1alpha1` | `0.2.1` | `ClusterDatasetPool`、`ClusterDataset`、`Dataset`：集群公共与租户私有数据集只读 Shadow PV/PVC 投影与 Pod 挂载注入 |

### 2. 节点运行时、存储与硬件健康底座（独立 OCI Chart 部署，共 5 个）

| 子项目 | 分级 | CRD API 版本 | Chart 版本 | 部署形态 | 职责 |
| --- | --- | --- | --- | --- | --- |
| [`overlay-nri`](https://github.com/scclabs/overlay-nri) | **L0 节点运行时底座** | `—` | `0.3.3` | `kube-system` NRI DaemonSet | 宿主机 containerd NRI（`10-overlay-nri`）+ OCI Hook，为 `DevBox` 及任意无特权容器提供全系统根盘 `userxattr` OverlayFS 持久化（零特权容器、零端口、兼容 `RuntimeDefault` Seccomp） |
| [`docker-nri`](https://github.com/scclabs/docker-nri) | **L0 节点运行时底座** | `—` | `0.7.2` | `kube-system` NRI DaemonSet | 宿主机 containerd NRI（`20-docker-nri`），在 PSA `baseline` 无特权护栏下为 Pod 提供沙箱化专属 Docker Engine（支持 `docker run`/`compose`/`build`、受控 `--gpus` 透传、容器存储池零拷贝与块盘持久化双模式） |
| [`resview-nri`](https://github.com/scclabs/resview-nri) | **L0 节点运行时底座** | `—` | `0.3.2` | `kube-system` NRI DaemonSet | 宿主机 containerd NRI 插件（`05-resview-nri`），为无特权容器挂载隔离的 `/proc` / cgroup 资源视图，使 `nproc`/`free`/`lscpu`/GPU 拓扑准确反映容器配额 |
| [`loop-csi`](https://github.com/scclabs/loop-csi) | **L0 存储运行时底座** | `—` | `0.2.2` | CSI Driver（`loop.csi.scclabs.dev`） | 在 GPFS / VAST NFS / CephFS 等共享文件系统之上通过稀疏 `disk.img` 提供本地 `ext4` 语义 RWO 卷，支持三重单写者锁、在线扩容与快照克隆 |
| [`nodehealth`](https://github.com/scclabs/nodehealth) | **L0 硬件健康底座** | `v1alpha1` | `0.4.0` | 独立集群级 Operator Chart | `nodehealth.scclabs.dev/v1alpha1`（`NodeHealthPolicy`、`NodeReport`）：GPU/RDMA 计算节点故障疑似聚合、多指标主动诊断体检与异常节点自动隔离（与租户网关 RBAC 物理隔离） |

各子项目的架构关系、CRD 清单与上游依赖生态详见 [生态子项目说明](./docs/ecosystem.md)。

## 快速开始

### 1. 一键部署全套 Operator 套件（L1–L4 共 14 个）

> `L0` 节点底座组件（如 `devbox` 无特权根盘持久化所需的 `kube-system/overlay-nri`）因需宿主机与系统命名空间权限，作为独立 Helm Release 按需前置安装，命令见 [部署指南 · 前置节点底座](./docs/deployment.md#1-前置节点底座l0按需独立安装)。

伞状 Chart 默认启用全部 14 个 Operator（L1–L4），安装后可直接通过 `kubectl` 操作原生 CRD：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.10.0 \
  --namespace kubeport-system \
  --create-namespace \
  --wait --timeout 10m
```

### 2. 按需裁减单个子项目

任意 Operator 均可通过 `<subchart>.enabled=false` 独立关闭：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.10.0 \
  --namespace kubeport-system \
  --set modeldock.enabled=false \
  --set datadock.enabled=false \
  --wait --timeout 10m
```

## 可选参考管理面：Web 控制台与无状态 API 网关

内部平台与外部客户直接对接 `kube-apiserver` 操作原生 CRD（结合 `kubectl`、各子项目 `kubectl-*` 插件与官方 [Agent Skill](./skills/kubeport/SKILL.md)）即可使用全部平台能力。本仓库同时提供**默认关闭（`api.enabled=false`）**的纯无状态、零业务逻辑参考管理面组件，主要用于**产品设计参考**、可视化浏览与单集群无感跳链排障（`--set api.enabled=true`）：

- **Web 控制台与无状态参考网关（`kp-apiserver`）**：内嵌运维控制台（`/`）与 OpenAPI 3.1 Inspector（`/docs`），复用 `workspace` 原生 ServiceAccount `TokenReview` / API Key / OIDC / 委派短效 JWT 鉴权，提供白名单 CRD 零翻译透传与 8 跳工作负载排障。开启方式与详细说明见 [Web 控制台与可选参考管理面](./docs/console.md)、[部署指南](./docs/deployment.md) 与 [REST API 参考](./docs/api.md)。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [Agent 原生平台演进方案](./docs/agent-native-platform-plan.md) | 薄中心（`kubeport-cloud`）+ 强集群（`kubeport`）+ `kubectl-*` / Agent Skill 落地架构与实施计划 |
| [官方 Agent Skill](./skills/kubeport/SKILL.md) | 随 CRD 契约自动校验的 `kubectl` / `kubectl-*` 操作规范、标准 YAML 模板与 8 跳排障 Runbook |
| [生态子项目](./docs/ecosystem.md) | 14 个伞状 Operator 与 5 个 L0 底座组件的分级、CRD API 版本、CRD 契约与上游依赖 |
| [部署指南](./docs/deployment.md) | Operator 伞状 Chart 部署、APF 护栏、子项目按需开关、可选参考管理面开启方式与完整 Helm 参数 |
| [多租户可观测性与指标网关](./docs/observability.md) | `observability` 子项目配置、自建/托管 Grafana 命名空间隔离接入与原生凭据 |
| [Web 控制台与可选参考管理面](./docs/console.md) | 作为产品设计参考的内嵌 Web 控制台（`/`）、OpenAPI Inspector（`/docs`）、`kp-apiserver` 职责与前端开发 |
| [认证、安全隔离与平台接入](./docs/security.md) | 可选参考网关的 Fail-Closed 认证、`workspace` 两级身份与四档角色、Impersonation RBAC 与接入参考 |
| [REST API 参考](./docs/api.md) | 可选参考网关的探针/认证/STS、脱敏目录、8 跳排障与 35 个锁定 CRD + PVC 透传策略 |
| [架构与边界](./docs/architecture.md) | Operator 与可选参考管理面职责边界、CRD 契约锁机制、请求链路与 Go 包红线 |
| [开发指南](./docs/development.md) | 本地构建校验、`sync-crds` / `sync-skills` 契约同步、调试方式与研发红线 |

## 本地构建与校验

```bash
make fmt && make verify && make verify-skills && make web-verify && make build && make test && make lint
```

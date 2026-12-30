# 生态子项目

KubePort 生态共包含 **19 个云原生与 AI 算力子项目**：其中 **14 个多租户与工作负载 Kubernetes Operator** 作为 OCI Subchart 聚合于 `charts/kubeport`（**均默认开启**，锁定 35 个声明式 CRD），另外 **5 个节点运行时、块存储与物理节点健康底座组件**因涉及宿主机 NRI/CSI 或集群级 `Node` 隔离权限，以独立 OCI Chart 形态按需部署（均发布于 `oci://ghcr.io/scclabs/charts`）。

各子项目均遵循 Kubernetes 原生声明式控制循环设计，编译期与运行期彼此解耦，支持伞状 Chart 一键全量交付，也可通过 `<subchart>.enabled=false` 按需裁减或独立安装。若启用可选的 `kp-apiserver` 管理网关，网关会在运行时通过 Kubernetes Discovery 自动探测集群已安装的算子模块。

## 1. 分级与 CRD API 版本体系

### 架构职责分级（`L0`–`L4`）

| 层级 | 定位 | 依赖与部署特征 |
| --- | --- | --- |
| **L0 · 节点运行时与硬件底座**（5 个） | 宿主机运行时、存储与节点自愈 | 面向宿主机 containerd NRI、内核 loop 块设备 CSI 与物理 GPU/RDMA 节点隔离；权限边界独立于租户控制面，以独立 OCI Chart 部署 |
| **L1 · 多租户治理与运营底座**（3 个） | 租户隔离、指标隔离与计费基石 | 定义 `Workspace` / `WorkspaceTemplate` / `ResourcePool` / `InstanceType`、原生两级 SA 准入模型、多租户 VictoriaMetrics/Grafana 隔离网关与小时级确定性资源计量（伞状 Chart 默认开启） |
| **L2 · 核心 AI 算力工作负载**（3 个） | 主力 AI 计算引擎 | 覆盖交互式 GPU 开发、分布式 GPU 训练与分布式大模型推理/MaaS 三大核心算力负载（伞状 Chart 默认开启） |
| **L3 · 租户接入、网络与存储配套**（5 个） | 远程直连、网关鉴权、出口代理、文件访问与卷保护 | 提供多租户 SSH 反向代理网关、Gateway API 路由鉴权与 IP 访问控制、异构集群双层出口代理与正交 Pod 注入、按需 HTTPS/WebDAV 文件传输与 PVC 防误删回收站（伞状 Chart 默认开启） |
| **L4 · 研发工程与数据资产**（3 个） | 镜像、模型与数据集供给流水线 | 提供零特权集群内镜像构建、共享/私有模型资产注册与预热、公共/私有数据集只读投影（伞状 Chart 默认开启） |

### CRD API 版本说明

| CRD API 版本 | 语义与兼容性约定 |
| --- | --- |
| **`v1`** | **稳定版（GA）**：CRD 字段结构、行为语义与升级路径高度收敛稳定，承诺向后兼容 |
| **`v1beta1`** | **公测版（Beta）**：核心编排语义与字段结构已基本稳定，提供跨版本转换与兼容保障 |
| **`v1alpha1`** | **演进版（Alpha）**：端到端主干能力已打通，部分字段结构与控制器契约仍可能随架构收敛调整，升级前请关注各子项目 Release Notes |
| **`—`** | **无 CRD**：宿主机容器运行时 NRI 插件或 CSI 存储驱动，不定义 Kubernetes CRD |

---

## 2. L1 多租户治理与运营底座（默认开启，3 个）

| 子项目 | CRD API 版本 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`workspace`](https://github.com/scclabs/workspace) | `v1alpha1` | `0.29.0` | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`WorkspaceTemplate`、`ResourcePool`、`InstanceType`） | 多租户隔离命名空间与存量 Namespace 纳管治理（网络隔离、配额、Kueue 三层队列 `reserved`/`ondemand`/`spot`、存储池白名单、可选 Harbor 仓库、Agent 访问模式）、GPU 池化与规格目录、零 CRD 原生 SA/RBAC 访问控制（`kubectl ws access`/`pkg/access`）、baseline PSA 与零查询准入护栏 |
| [`observability`](https://github.com/scclabs/observability) | `v1alpha1` | `0.2.1` | `obs.scclabs.dev/v1alpha1`（`MetricsTenant`、`MetricsView`、`TenantAlertRule`） | 命名空间级指标凭据签发、无状态 VictoriaMetrics 隔离查询网关（强制注入 `extra_label=namespace`）、多空间只读视图、租户告警规则与多租户 Grafana Org/数据源编排 |
| [`metering`](https://github.com/scclabs/metering) | `v1alpha1` | `0.8.1` | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`、`ResourceUsageSummary`） | 基于 KEP-753 Pod 申请量（`requests`）与确定性 UTC 整点窗口切片，计量 CPU、内存、GPU、RDMA 与 PVC 用量，支持多级父资源归属汇总与 Webhook/S3/OTLP/Kafka 零信任导出 |

## 3. L2 核心 AI 算力工作负载（默认开启，3 个）

| 子项目 | CRD API 版本 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`devbox`](https://github.com/scclabs/devbox) | `v1alpha1` | `0.17.0` | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`DevBoxOperation`、`DevBoxTemplate`、`ImagePrewarm`） | 交互式 AI/GPU 开发环境，联动 `overlay-nri` 无特权根盘持久化与可选 `docker-nri` 容器沙箱，支持流式在线 OCI 镜像固化（含 `optimizeBaseLayers`）、可选 `kubernetesAccess`、闲置回收与 0-GPU 镜像预热 |
| [`training`](https://github.com/scclabs/training) | `v1alpha1` | `0.13.0` | `training.scclabs.dev/v1alpha1`（`TrainTask`） | 框架无关的统一 `spec.roles[]` 分布式 GPU 训练执行内核（JobSet + Kueue + 内置纯 Go `ssh`/`sshd` 与 `hostfile` + 就地预检），支持容错预算、故障节点自动排除（联动 `nodehealth`）与失败现场保留排障 |
| [`inference`](https://github.com/scclabs/inference) | `v1alpha1` | `0.10.0` | `inference.scclabs.dev/v1alpha1`（`InferenceDeployment`） | 基于统一 `spec.roles[]` 的分布式大模型推理编排算子，支持单机/LWS 多机/异构 PD 分离、`llm-d` EPP 智能路由、声明式 1:1 `HTTPRoute` 暴露、Volcano/scheduler-plugins Gang 调度、KEDA 弹性与硬件故障自愈 |

## 4. L3 租户接入、网络与存储配套（默认开启，5 个）

| 子项目 | CRD API 版本 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`sshgw`](https://github.com/scclabs/sshgw) | `v1alpha1` | `0.7.1` | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`、`SSHAccessPolicy`、`SSHReferenceGrant`） | 基于 `sshpiper` 的多租户 SSH 反向代理网关，公钥鉴权、CIDR ACL 与源 IP 保留 |
| [`gateway-authz`](https://github.com/scclabs/gateway-authz) | `v1alpha1` | `0.3.0` | `auth.scclabs.dev/v1alpha1`（`HTTPAccessPolicy`） | 网关无关 Envoy gRPC v3（`:9001`）与 HTTP（`:8080`）`ext_authz` 服务（适配 agentgateway / Istio / Envoy Gateway），提供 Gateway API `HTTPRoute`/`GRPCRoute` 路由级 Basic/Bearer/API Key 鉴权与命名空间/路由/服务级 IP CIDR 访问控制 |
| [`egress-proxy`](https://github.com/scclabs/egress-proxy) | `v1alpha1` | `0.2.0` | `egress-proxy.scclabs.dev/v1alpha1`（`EgressProxy`） | 面向无公网（H/B 系列）与直连公网（RTX 系列）异构 GPU 集群的双层出口代理与协议中立注入算子：支持可选高可用 Squid 公共代理、`EgressProxy` 租户托管非特权 CPU 代理或外部代理端点、双重防 SSRF 与双标签正交 Pod 代理注入 |
| [`fileserver`](https://github.com/scclabs/fileserver) | `v1alpha1` | `0.6.3` | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 按需 HTTP 文件服务，STS 前向鉴权与闲置自动缩容 |
| [`voltrash`](https://github.com/scclabs/voltrash) | `v1alpha1` | `0.7.0` | `voltrash.scclabs.dev/v1alpha1`（`TrashedVolume`） | 基于 PV `Retain` 托管与 `TrashedVolume` 的原生 PVC 回收站、租户自助恢复与到期自动清理 |

## 5. L4 研发工程与数据资产（默认开启，3 个）

| 子项目 | CRD API 版本 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`imgbuild`](https://github.com/scclabs/imgbuild) | `v1alpha1` | `0.6.4` | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`） | 基于零特权用户态执行器（`restricted` PSS、三阶段特权拆分）的集群内安全容器镜像构建与推送 |
| [`modeldock`](https://github.com/scclabs/modeldock) | `v1alpha1` | `0.4.1` | `modeldock.scclabs.dev/v1alpha1`（`ClusterModelPool`、`ClusterModel`、`Model`、`ModelSyncJob`、`ModelWarmup`） | 全闪共享文件系统公共与租户私有模型只读 Shadow PV/PVC 投影、Pod 注解挂载注入、多源声明式同步与节点缓存预热 |
| [`datadock`](https://github.com/scclabs/datadock) | `v1alpha1` | `0.2.1` | `datadock.scclabs.dev/v1alpha1`（`ClusterDatasetPool`、`ClusterDataset`、`Dataset`） | 集群公共与租户私有数据集只读 Shadow PV/PVC 投影与 Pod 挂载注入 |

## 6. L0 节点运行时、存储与硬件健康底座（独立 OCI Chart 部署，5 个）

| 子项目 | CRD API 版本 | Chart 地址与版本 | 部署形态 | 用途 |
| --- | --- | --- | --- | --- |
| [`overlay-nri`](https://github.com/scclabs/overlay-nri) | `—` | `oci://ghcr.io/scclabs/charts/overlay-nri`（`0.3.3`） | `kube-system` 无状态 NRI DaemonSet | 宿主机 containerd NRI（`10-overlay-nri`）+ OCI Hook，在 `pivot_root` 前为 `DevBox` 及任意无特权容器组装 `userxattr` OverlayFS 持久化根盘（零端口、零 RBAC、兼容 `RuntimeDefault` Seccomp） |
| [`docker-nri`](https://github.com/scclabs/docker-nri) | `—` | `oci://ghcr.io/scclabs/charts/docker-nri`（`0.7.2`） | `kube-system` 无状态 NRI DaemonSet | 宿主机 containerd NRI（`20-docker-nri`），通过每 Pod 反向代理与 `docker-nri-runc` 双层隔离，在 PSA `baseline` 无特权护栏下提供 Pod 专属 Docker Engine（`docker run`/`compose`/`build` 与受控 `--gpus`），支持宿主机 containerd 零拷贝临时模式与 PVC 块盘持久化模式 |
| [`resview-nri`](https://github.com/scclabs/resview-nri) | `—` | `oci://ghcr.io/scclabs/charts/resview-nri`（`0.3.2`） | `kube-system` 无状态 NRI DaemonSet | 宿主机 containerd NRI 插件（`05-resview-nri`），为无特权容器挂载隔离的 `/proc` / cgroup 资源视图，使 `nproc`/`free`/`lscpu`/GPU 拓扑准确反映容器配额 |
| [`loop-csi`](https://github.com/scclabs/loop-csi) | `—` | `oci://ghcr.io/scclabs/charts/loop-csi`（`0.2.2`） | CSI Driver（`loop.csi.scclabs.dev`） | 基于共享并行文件系统（GPFS、VAST NFS、CephFS）稀疏镜像 `disk.img` 的 RWO `ext4` 块设备 CSI 驱动，支持 OFD/租约/`ext4` MMP 三重单写者保护、GPFS Direct I/O 护栏、在线扩容与快照克隆 |
| [`nodehealth`](https://github.com/scclabs/nodehealth) | `v1alpha1` | `oci://ghcr.io/scclabs/charts/nodehealth`（`0.4.0`） | 独立集群级 Operator Chart | `nodehealth.scclabs.dev/v1alpha1`（`NodeHealthPolicy`、`NodeReport`）：汇总训练任务与节点监控上报的硬件异常，执行多指标主动诊断体检并自动隔离故障 GPU/RDMA 节点（因需操作集群 `Node`，与多租户网关严格解耦部署） |

## 7. 上游依赖生态

Kueue、LeaderWorkerSet、Gateway API / Inference Extension / `llm-d`、Envoy AI Gateway / `ext_authz`、Kubeflow Trainer v2、JobSet、Cilium、KEDA、vLLM/SGLang/Triton、containerd NRI / Docker Engine / BuildKit、Harbor / ModelPack、Squid、`sshpiper`、`dufs`。

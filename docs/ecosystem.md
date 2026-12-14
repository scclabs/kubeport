# 生态子项目

KubePort 生态共包含 **17 个云原生与 AI 算力子项目**：其中 **12 个多租户与工作负载 Kubernetes Operator** 作为 OCI Subchart 聚合于 `charts/kubeport`（锁定 46 个声明式 CRD），另外 **5 个节点运行时、块存储与物理节点健康底座组件**因涉及宿主机 NRI/CSI 或集群级 `Node` 隔离权限，以独立 OCI Chart 形态按需部署（均发布于 `oci://ghcr.io/scclabs/charts`）。

各子项目均遵循 Kubernetes 原生声明式控制循环设计，编译期与运行期彼此解耦，支持按需组合或独立安装。若启用可选的 `kp-apiserver` 管理网关，网关会在运行时通过 Kubernetes Discovery 自动探测集群已安装的算子模块。

## 1. 分级与成熟度体系

### 架构基础性与重要性分级（`L0`–`L4`）

| 层级 | 定位 | 依赖与部署特征 |
| --- | --- | --- |
| **L0 · 节点运行时与硬件底座** | 宿主机运行时、存储与节点自愈 | 面向宿主机 containerd NRI、内核 loop 块设备 CSI 与物理 GPU/RDMA 节点隔离；权限边界独立于租户控制面，以独立 OCI Chart 部署 |
| **L1 · 多租户与算力治理底座** | 平台必选核心基石 | 定义 `Workspace` / 模块化 `Namespace`、物理供给池 `ResourcePool`、硬件规格目录 `InstanceType`、Kueue 队列配额与两级 SA 准入模型；上层算子均对齐其规格与租户契约（伞状 Chart 默认开启） |
| **L2 · 核心 AI 算力与基础配套** | 主力生产负载与基础连接/卷保护 | 包含交互式开发、分布式训练、分布式推理三大核心 AI 工作负载，以及保障远程直连和持久化卷安全的 SSH 网关与 PVC 回收站（伞状 Chart 默认开启） |
| **L3 · 可观测性与计量治理** | 多租户监控隔离与确定性计费底座 | 提供命名空间级指标凭据签发、VictoriaMetrics 隔离查询网关、托管 Grafana 编排与小时级资源申请量计量，支撑多租户集群运营治理（按需开启） |
| **L4 · 研发工程与数据资产扩展** | 研发流水线与共享资产分发扩展 | 提供无根集群内镜像构建、按需 WebDAV 文件传输、共享模型中心与公共数据集只读投影，按业务场景灵活选装（按需开启） |

### 三档成熟度判定标准

| 成熟度 | 判定标准与使用建议 |
| --- | --- |
| **`GA`** | **规模生产验证**：经多集群、规模化生产环境长期运行验证，核心控制循环、安全准入护栏与 API 语义高度收敛稳定，具备完善的升级兼容性保障 |
| **`Beta`** | **生产就绪公测**：核心业务编排、故障自愈、安全隔离与监控指标完备，已在生产或准生产集群持续验证，适合作为默认主力组件部署 |
| **`Alpha`** | **早期功能演进**：端到端主干能力已打通或处于早期孵化/独立拆分演进阶段，部分高级编排特性、CRD 字段结构与控制器实现仍可能随架构收敛做不兼容调整，建议按需在测试或受控环境评估启用 |

---

## 2. L1 多租户与算力治理底座（默认开启）

| 子项目 | 成熟度 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`workspace`](https://github.com/scclabs/workspace) | `Beta` | `0.25.0` | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`WorkspaceTemplate`、`ResourcePool`、`InstanceType`、`NamespaceNetwork`、`NamespaceQuota`、`NamespaceQueue`、`NamespaceStorage`、`NamespaceAccess`、`NamespaceRegistry`、`NamespaceObservability`） | 多租户隔离命名空间与存量 Namespace 按需模块化治理（网络隔离、配额、Kueue 队列、存储、两级 SA 授权、Harbor 仓库、监控发现）、GPU 池化与规格目录、baseline PSA 与零 CRD 查询准入护栏 |

## 3. L2 核心 AI 算力与基础配套（默认开启）

| 子项目 | 子类 | 成熟度 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- | --- |
| [`devbox`](https://github.com/scclabs/devbox) | 核心算力 | `Beta` | `0.12.0` | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`DevBoxOperation`、`DevBoxTemplate`、`ImagePrewarm`） | 交互式 AI/GPU 开发环境，联动 `overlay-nri` 无特权根盘持久化与可选 `docker-nri` 容器沙箱，支持流式在线 OCI 镜像固化、闲置回收与 0-GPU 镜像预热 |
| [`trainjob`](https://github.com/scclabs/trainjob) | 核心算力 | `Alpha` | `0.5.0` | `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`） | 基于 Kubeflow Trainer v2 与 Kueue 的分布式训练、成组排队、三级容错预算、超参扫描、故障节点自动排除（联动 `nodehealth`）、分段 GPU·秒计量与 NCCL 压测 |
| [`infersvc`](https://github.com/scclabs/infersvc) | 核心算力 | `Alpha` | `0.4.1` | `infer.scclabs.dev/v1alpha1`（`InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`） | 分布式推理与 MaaS 网关，支持单机/LWS 多机 Ray/PD 分离、`llm-d` EPP 路由、Multi-LoRA 热挂载、RL 在线采样权重同步与 RPM/TPM 限速 |
| [`sshgw`](https://github.com/scclabs/sshgw) | 基础配套 | `Beta` | `0.7.0` | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`、`SSHAccessPolicy`、`SSHReferenceGrant`） | 基于 `sshpiper` 的多租户 SSH 反向代理网关，公钥鉴权、CIDR ACL 与源 IP 保留 |
| [`voltrash`](https://github.com/scclabs/voltrash) | 基础配套 | `Beta` | `0.6.1` | `voltrash.scclabs.dev/v1alpha1`（`TrashedVolume`） | 基于 PV `Retain` 托管与 `TrashedVolume` 的原生 PVC 回收站、租户自助恢复与到期自动清理 |

## 4. L3 可观测性与计量治理（默认关闭，`<subchart>.enabled=false`）

| 子项目 | 成熟度 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`metering`](https://github.com/scclabs/metering) | `Alpha` | `0.6.0` | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`、`ResourceUsageSummary`） | 基于 KEP-753 Pod 申请量（`requests`）与确定性 UTC 整点窗口切片，计量 CPU、内存、GPU、RDMA 与 PVC 用量及多级父资源归属与汇总 |
| [`observability`](https://github.com/scclabs/observability) | `Alpha` | `0.2.0` | `obs.scclabs.dev/v1alpha1`（`MetricsTenant`、`MetricsView`、`TenantAlertRule`） | 命名空间级指标凭据签发、无状态 VictoriaMetrics 隔离查询网关（强制注入 `extra_label=namespace`）、多空间只读视图、租户告警规则与多租户 Grafana Org/数据源编排 |

## 5. L4 研发工程与数据资产扩展（默认关闭，`<subchart>.enabled=false`）

| 子项目 | 成熟度 | Chart 版本 | API Group / CRD | 用途 |
| --- | --- | --- | --- | --- |
| [`fileserver`](https://github.com/scclabs/fileserver) | `Alpha` | `0.6.3` | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 基于 `dufs` 的按需 HTTPS/WebDAV 文件服务，STS 前向鉴权与闲置自动缩容 |
| [`imgbuild`](https://github.com/scclabs/imgbuild) | `Alpha` | `0.5.0` | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`、`ImageBuildTemplate`） | 基于零特权用户态执行器（`restricted` PSS、三阶段特权拆分）的集群内安全容器镜像构建与推送 |
| [`modelhub`](https://github.com/scclabs/modelhub) | `Alpha` | `0.3.0` | `modelhub.scclabs.dev/v1alpha1`（`ClusterModelPool`、`ClusterModel`、`Model`、`ModelSyncJob`、`ModelWarmup`） | 共享全闪存储与 Harbor（OCI v1.1 / ModelPack）模型资产注册、声明式同步、CAS 预热缓存与只读投影 |
| [`datadock`](https://github.com/scclabs/datadock) | `Alpha` | `0.2.0` | `datadock.scclabs.dev/v1alpha1`（`ClusterDatasetPool`、`ClusterDataset`、`Dataset`） | 集群公共与租户私有数据集只读 Shadow PV/PVC 投影与 Pod 挂载注入 |

## 6. L0 节点运行时、存储与硬件健康底座（独立 OCI Chart 部署）

| 子项目 | 成熟度 | Chart 地址与版本 | 部署形态 | 用途 |
| --- | --- | --- | --- | --- |
| [`overlay-nri`](https://github.com/scclabs/overlay-nri) | `Beta` | `oci://ghcr.io/scclabs/charts/overlay-nri`（`0.3.1`） | `kube-system` 无状态 NRI DaemonSet | 宿主机 containerd NRI（`10-overlay-nri`）+ OCI Hook，在 `pivot_root` 前为 `DevBox` 及任意无特权容器组装 `userxattr` OverlayFS 持久化根盘（零端口、零 RBAC、兼容 `RuntimeDefault` Seccomp） |
| [`docker-nri`](https://github.com/scclabs/docker-nri) | `Beta` | `oci://ghcr.io/scclabs/charts/docker-nri`（`0.6.0`） | `kube-system` 无状态 NRI DaemonSet | 宿主机 containerd NRI（`20-docker-nri`），通过每 Pod 反向代理与 `docker-nri-runc` 双层隔离，在 PSA `baseline` 无特权护栏下提供 Pod 专属 Docker Engine（`docker run`/`compose`/`build` 与受控 `--gpus`），支持宿主机 containerd 零拷贝临时模式与 PVC 块盘持久化模式 |
| [`resview-nri`](https://github.com/scclabs/resview-nri) | `Beta` | `oci://ghcr.io/scclabs/charts/resview-nri`（`0.3.0`） | `kube-system` 无状态 NRI DaemonSet | 宿主机 containerd NRI 插件（`05-resview-nri`），为无特权容器挂载隔离的 `/proc` / cgroup 资源视图，使 `nproc`/`free`/`lscpu`/GPU 拓扑准确反映容器配额 |
| [`loop-csi`](https://github.com/scclabs/loop-csi) | `Alpha` | `oci://ghcr.io/scclabs/charts/loop-csi`（`0.2.1`） | CSI Driver（`loop.csi.scclabs.dev`） | 基于共享并行文件系统（GPFS、VAST NFS、CephFS）稀疏镜像 `disk.img` 的 RWO `ext4` 块设备 CSI 驱动，支持 OFD/租约/`ext4` MMP 三重单写者保护、GPFS Direct I/O 护栏、在线扩容与快照克隆 |
| [`nodehealth`](https://github.com/scclabs/nodehealth) | `Alpha` | `oci://ghcr.io/scclabs/charts/nodehealth`（`0.3.0`） | 独立集群级 Operator Chart | `nodehealth.scclabs.dev/v1alpha1`（`NodeReport`）：汇总训练任务与节点监控上报的硬件异常，执行主动诊断体检并自动隔离故障 GPU/RDMA 节点（因需操作集群 `Node`，与多租户网关严格解耦部署） |

## 7. 上游依赖生态

Kueue、LeaderWorkerSet、Gateway API / Inference Extension / `llm-d`、Envoy AI Gateway、Kubeflow Trainer v2、JobSet、Cilium、KEDA、vLLM/SGLang/Triton、containerd NRI / Docker Engine / BuildKit、Harbor / ModelPack、`sshpiper`、`dufs`。

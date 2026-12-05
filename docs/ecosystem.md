# 生态子项目

KubePort 生态由 12 个独立自治的 `*.scclabs.dev` Operator（作为 OCI Subchart 聚合于 `charts/kubeport`）与 2 个节点/存储基础设施项目组成。`kp-apiserver` 在编译期与全部算子 Go API 解耦，运行时通过 Kubernetes Discovery 探测已安装能力。

## 1. 发布子项目（Umbrella Chart 默认开启）

| 子项目 | API Group / CRD | 用途 |
| --- | --- | --- |
| [`workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`ResourcePool`、`InstanceType`、`NamespaceNetwork`、`NamespaceQuota`、`NamespaceAccess`、`NamespaceRegistry`、`NamespaceObservability`） | 多租户隔离命名空间与存量 Namespace 按需模块化能力（网络隔离、配额、账号授权、Harbor 仓库、监控发现）、GPU 池化与规格目录、baseline PSA 与准入护栏 |
| [`sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`） | 基于 `sshpiper` 的多租户 SSH 反向代理，公钥鉴权、CIDR ACL 与源 IP 保留 |
| [`voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev/v1alpha1`（`TrashedVolume`） | 基于 PV `Retain` 托管与 `TrashedVolume` 的原生 PVC 回收站、自助恢复与到期自动清理 |
| [`devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`DevBoxOperation`、`ImagePrewarm`） | 交互式 AI 开发环境，无特权 `overlay-nri` 持久化根盘、流式在线镜像提交与无 GPU 预拉取 |
| [`trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`） | 基于 Kubeflow Trainer v2 与 Kueue 的分布式训练、超参扫描、节点体检（`NodeReport`）与 NCCL 压测 |
| [`infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1`（`InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`） | 分布式推理与 MaaS 网关，`Deployment`/LWS 多机 Ray、PD 分离、`llm-d` EPP 路由、Multi-LoRA 与 RPM/TPM 限速 |

## 2. 实验性子项目（Umbrella Chart 默认关闭，`<subchart>.enabled=false`）

| 子项目 | API Group / CRD | 用途 |
| --- | --- | --- |
| [`fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 基于 `dufs` 的 HTTPS/WebDAV 文件服务，STS 前向鉴权与闲置缩容 |
| [`imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`） | 无根 BuildKit 集群内镜像构建与推送 |
| [`modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1`（`ClusterModelPool`、`ClusterModel`） | 共享全闪存储与 Harbor（OCI v1.1 / ModelPack）模型资产注册与只读投影 |
| [`metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`） | UTC 小时窗口计量 CPU、内存、GPU、RDMA 与 PVC 用量 |
| [`datadock`](https://github.com/scclabs/datadock) | `datadock.scclabs.dev/v1alpha1`（`ClusterDatasetPool`、`ClusterDataset`） | 公共数据集只读 Shadow PV/PVC 与 Pod 挂载注入 |
| [`observability`](https://github.com/scclabs/observability) | `obs.scclabs.dev/v1alpha1`（`MetricsTenant`） | 命名空间级指标凭据签发、无状态 VictoriaMetrics 隔离查询网关与多租户 Grafana Org/数据源编排 |

## 3. 独立基础设施子项目

| 子项目 | 部署形态 | 用途 |
| --- | --- | --- |
| [`overlay-nri`](https://github.com/scclabs/overlay-nri) | `kube-system` 无状态 NRI DaemonSet（独立 Chart） | 宿主机 containerd NRI + OCI Hook，为 `DevBox` 及任意无特权容器提供全系统根盘 OverlayFS 持久化（零宿主机特权容器、兼容 `RuntimeDefault` Seccomp） |
| [`loop-csi`](https://github.com/scclabs/loop-csi) | `kube-system` CSI Driver（独立 Chart） | 基于共享存储稀疏 `disk.img` 的块设备 CSI 驱动，支持宿主机 `FIFREEZE`/`FITHAW` 一致性快照 |

## 4. 上游依赖生态

Kueue、LeaderWorkerSet、Gateway API / Inference Extension / `llm-d`、Envoy AI Gateway、Kubeflow Trainer v2、JobSet、Cilium、KEDA、vLLM/SGLang/Triton、containerd NRI / BuildKit、Harbor / ModelPack、`sshpiper`、`dufs`。

# 子项目与开源生态目录

`kp-apiserver` 在编译期与执行面算子完全解耦，运行时通过 Kubernetes Discovery 探测已安装的 `*.scclabs.dev` 及上游生态 CRD 以报告 `/v1/capabilities`。

## 1. 独立集群 Operator 子项目（`*.scclabs.dev`）

以下 11 个 Operator 在各自仓库自治维护，同时作为 OCI Subchart 聚合于 [`charts/kubeport`](../charts/kubeport/README.md)（写权限与默认启用开关见 [charts/kubeport/values.yaml](../charts/kubeport/values.yaml)），按成熟度分为**发布子项目**（Helm 默认开启）与**实验性子项目**（Helm 缺省不开启）：

### 1.1 发布子项目（Helm 默认开启）

| 子项目仓库 | API Group / CRD | 用途说明 |
| --- | --- | --- |
| [`scclabs/workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`ResourcePool`、`InstanceType`） | 编排多租户隔离命名空间、`ResourceQuota`/`LimitRange`、`CiliumNetworkPolicy`/`NetworkPolicy` 网络隔离、Kueue 队列体系、共享 RWX 存储与 `workspace-platform` 平台配置。 |
| [`scclabs/sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`） | 基于 `sshpiper` 的多租户 SSH 反向代理入口，支持公钥鉴权、源 IP CIDR ACL 与 `externalTrafficPolicy: Local` 源 IP 保留。 |
| [`scclabs/voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev` | 管理已移入回收站 PVC（`fileserver.scclabs.dev/ignore=true`）的保留期与延迟安全清理；若仍有 Pod 挂载则延后删除。 |
| [`scclabs/devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`ImagePrewarm`） | 交互式 AI 容器开发环境，支持 OverlayFS 启动、基于 containerd/BuildKit 的在线镜像提交与无 GPU 预拉取。 |
| [`scclabs/trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`） | 基于 Kubeflow Trainer v2 与 Kueue 编排分布式训练、超参扫描与多机 NCCL 压测，支持故障重启与异常节点隔离。 |
| [`scclabs/infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1`（`InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`） | 分布式大模型推理与 MaaS 网关算子，编排 `Deployment`/`LWS`、`llm-d` EPP 路由、Multi-LoRA 热加载与 RPM/TPM 限速。 |

### 1.2 实验性子项目（Experimental，Helm 缺省不开启）

| 子项目仓库 | API Group / CRD | 用途说明 |
| --- | --- | --- |
| [`scclabs/fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 基于 `dufs` 将命名空间内 PVC 暴露为 HTTPS/WebDAV 文件服务，支持 STS 前向鉴权与闲置缩容至 0。 |
| [`scclabs/imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`） | 基于无根 BuildKit 在集群内构建容器镜像（Git / 内联 `Dockerfile` / `baseImage + script`）并推送 OCI 仓库。 |
| [`scclabs/modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1`（`ModelArtifact`、`ModelCache`、`ModelExport`、`ModelRepository`） | 对接 Harbor（OCI v1.1 / ModelPack）的模型资产注册与 CAS 预热中心，提供零拷贝只读 `subPath` 挂载。 |
| [`scclabs/metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`） | 按 UTC 小时窗口计量 CPU、内存、GPU、RDMA 与 PVC 物理用量（含 KEP-753 原地扩缩容与 Spot/Workspace 归属）。 |
| [`scclabs/datadock`](https://github.com/scclabs/datadock) | `datadock.scclabs.dev/v1alpha1`（`ClusterDatasetPool`、`ClusterDataset`） | 把共享只读存储上的公共数据集按命名空间投影为只读 Shadow PV/PVC，并按 Pod 注解 `datadock.scclabs.dev/mounts` 以数据集版本或整池方式注入只读挂载与环境变量。 |

## 2. 集群上游云原生生态

| 开源项目 | 上游仓库 | API Group / 层级 | 在生态中的用途 |
| --- | --- | --- | --- |
| Kubebuilder & `controller-runtime` | [`kubernetes-sigs/kubebuilder`](https://github.com/kubernetes-sigs/kubebuilder) / [`controller-runtime`](https://github.com/kubernetes-sigs/controller-runtime) | 算子 SDK 框架 | 仅各独立 `*.scclabs.dev` Operator 用于控制器、Webhook 与 CRD 脚手架（`kp-apiserver` 本身零耦合）。 |
| Kueue | [`kubernetes-sigs/kueue`](https://github.com/kubernetes-sigs/kueue) | `kueue.x-k8s.io` | 多租户配额、公平共享与成组调度队列引擎。 |
| LeaderWorkerSet (LWS) | [`kubernetes-sigs/lws`](https://github.com/kubernetes-sigs/lws) | `leaderworkerset.x-k8s.io` | `infersvc` 多机张量/流水线并行推理组原语。 |
| Kubernetes Gateway API | [`kubernetes-sigs/gateway-api`](https://github.com/kubernetes-sigs/gateway-api) | `gateway.networking.k8s.io` | 驱动网关自身暴露、DevBox HTTP 路由与 `ModelRoute` 的南北向标准。 |
| Gateway API Inference Extension & `llm-d` | [`kubernetes-sigs/gateway-api-inference-extension`](https://github.com/kubernetes-sigs/gateway-api-inference-extension) / [`llm-d/llm-d`](https://github.com/llm-d/llm-d) | `inference.networking.k8s.io` | `InferencePool` 与 EPP KV-Cache/LoRA 感知推理路由。 |
| Envoy AI Gateway & Envoy Proxy | [`envoyproxy/ai-gateway`](https://github.com/envoyproxy/ai-gateway) / [`envoyproxy/envoy`](https://github.com/envoyproxy/envoy) | 南北向 AI 网关 | OpenAI 兼容统一入口、消费 `/v1/auth/verify` 前向鉴权与流式 Token 限速。 |
| Kubeflow Trainer & JobSet | [`kubeflow/trainer`](https://github.com/kubeflow/trainer) / [`kubernetes-sigs/jobset`](https://github.com/kubernetes-sigs/jobset) | `trainer.kubeflow.org`、`jobset.x-k8s.io` | `trainjob` 底层分布式训练与多角色作业执行引擎。 |
| Cilium | [`cilium/cilium`](https://github.com/cilium/cilium) | `cilium.io` | 为 `workspace` 提供租户 L3/L4 网络隔离（`CiliumNetworkPolicy`）的 eBPF CNI。 |
| KEDA | [`kedacore/keda`](https://github.com/kedacore/keda) | `keda.sh` | 供 `infersvc` 渲染基于 Prometheus / EPP 指标的 `ScaledObject`（含缩容至 0）。 |
| vLLM / SGLang / Triton | [`vllm-project/vllm`](https://github.com/vllm-project/vllm) / [`sgl-project/sglang`](https://github.com/sgl-project/sglang) / [`triton-inference-server/server`](https://github.com/triton-inference-server/server) | 模型推理引擎 | `infersvc` 编排启动的高吞吐大模型与通用模型推理引擎。 |
| containerd & BuildKit | [`containerd/containerd`](https://github.com/containerd/containerd) / [`moby/buildkit`](https://github.com/moby/buildkit) | 运行时 / 构建引擎 | 分别支撑 `devbox` 在线 rootfs 快照提交与 `imgbuild` 无根镜像构建。 |
| Harbor & CNCF ModelPack | [`goharbor/harbor`](https://github.com/goharbor/harbor) / [`modelpack/model-spec`](https://github.com/modelpack/model-spec) | OCI 仓库与规范 | 存储 `imgbuild` 不可变镜像与 `modelhub` 同步缓存的 OCI v1.1 ModelPack 制品。 |
| `sshpiper` & `dufs` | [`tg123/sshpiper`](https://github.com/tg123/sshpiper) / [`sigoden/dufs`](https://github.com/sigoden/dufs) | 数据面代理/服务 | 分别作为 `sshgw` SSH 反向代理与 `fileserver` HTTPS/WebDAV 文件服务的底层引擎。 |

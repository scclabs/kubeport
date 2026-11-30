# 子项目与开源生态目录

KubePort（`kp-apiserver` & `kpctl`）作为零数据库、无状态的单集群 Kubernetes REST API 网关与 CLI/MCP 控制入口，在编译期与集群 Operator 及数据面运行时保持彻底解耦，通过 Kubernetes Discovery 与 OpenAPI v3 在运行时动态发现已安装的 `*.scclabs.dev` 及上游生态 CRD。

---

## 1. 核心网关与客户端仓库

| 仓库 | 定位范围 | 用途说明 |
| --- | --- | --- |
| [`scclabs/kubeport`](https://github.com/scclabs/kubeport) | 单集群领域编排网关、CLI 与 MCP | 无状态领域组合编排 REST 服务（`kp-apiserver`）、能力自适应 `/v1/capabilities`、分权 SSA 与 `Lease` 自愈、管理员 `/v1/raw/...` 逃生舱、内嵌 OpenAPI 3.1 Inspector、Ed25519 STS、领域/管理 CLI 与 12 个能力自适应 MCP 工具（`kpctl`），以及聚合 10 个算子 Subchart 的 `charts/kubeport`。 |

---

## 2. 独立集群 Operator 子项目（`*.scclabs.dev`）

以下每个 Operator 均在独立仓库中维护并在 Kubernetes 执行面自治运行，同时作为 OCI Subchart 聚合于 [`charts/kubeport`](../../charts/kubeport/README.md)（对应 [charts/kubeport/values.yaml](../../charts/kubeport/values.yaml) 中的 `allowedAPIGroups` 与 `<subchart>.enabled`），并由 `kp-apiserver` 在运行时动态发现：

| 子项目仓库 | API Group / CRD | 用途说明 |
| --- | --- | --- |
| [`scclabs/workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`ResourcePool`、`InstanceType`） | 编排多租户隔离命名空间、`ResourceQuota`/`LimitRange`、`CiliumNetworkPolicy`/`NetworkPolicy` 网络隔离、Kueue 队列体系（`ClusterQueue`、`LocalQueue`、`ResourceFlavor`、`Cohort`）、共享 RWX 存储与 `workspace-platform` 平台配置。 |
| [`scclabs/devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`ImagePrewarm`） | 管理交互式 AI 容器开发环境，支持 OverlayFS 初始化启动、基于 containerd/BuildKit 的在线镜像快照提交（`DevBoxCommit`）、基础镜像无 GPU 预拉取（`ImagePrewarm`）及工作区持久化。 |
| [`scclabs/sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`） | 基于 `sshpiper` 为 DevBox 与训练工作负载提供多租户 SSH 反向代理入口，支持网关类型声明、公钥鉴权、源 IP CIDR 访问控制列表与真实客户端 IP 保留（`externalTrafficPolicy: Local`）。 |
| [`scclabs/fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 基于 `dufs` 按需将命名空间内 PVC 暴露为 HTTPS/WebDAV 文件服务，支持显式 `volumeMounts`/`subPath` 声明、外部前向鉴权与闲置自动缩容至 0。 |
| [`scclabs/metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`） | 计量 CPU、内存、GPU、RDMA 与 PVC 物理用量，支持确定性 UTC 小时窗口切片、KEP-753 原地扩缩容有效资源计算以及 Spot/Workspace 多维账单归属。 |
| [`scclabs/trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`） | 基于 Kubeflow Trainer v2 与 Kueue 成组调度编排分布式训练、Grid/Random 超参扫描与多机 NCCL 基准压测，提供故障自动重启、异常节点隔离与按运行段计量能力。 |
| [`scclabs/imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`） | 基于无根 BuildKit 在集群内构建容器镜像，支持 Git 上下文、内联 `Dockerfile` 以及无需 Git/Dockerfile 的 `baseImage` + `script` 构建配方并推送至 OCI 镜像仓库。 |
| [`scclabs/modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1`（`ModelArtifact`、`ModelCache`、`ModelExport`、`ModelRepository`） | 对接 Harbor（OCI v1.1 / ModelPack 制品）的中立模型资产注册与 CAS 存储卷预热中心，为 `devbox`、`trainjob` 与 `infersvc` 提供零拷贝只读 `subPath` 挂载。 |
| [`scclabs/infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1`（`InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`） | 分布式大模型推理与 MaaS 网关算子，将模型部署编译为单机 `Deployment`、多机 `LeaderWorkerSet` 或 PD 分离池，集成 `llm-d` EPP 路由、动态 Multi-LoRA 热加载、RL RDMA 权重同步栅栏与按用户 RPM/TPM 限速。 |
| [`scclabs/voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev` | 管理已移入回收站 PVC（`fileserver.scclabs.dev/ignore=true`）的保留期与延迟安全清理；若仍有未结束 Pod 挂载该卷，则自动延后删除。 |

---

## 3. 直接开源库与构建工具（`scclabs/kubeport`）

以下为编译进 `kp-apiserver` / `kpctl` 或直接用于构建部署 `scclabs/kubeport` 的核心开源项目：

| 项目 / 模块 | 仓库链接 | 在 `kubeport` 中的用途 |
| --- | --- | --- |
| Kubernetes / `client-go` / `api` / `apimachinery` | [`kubernetes/kubernetes`](https://github.com/kubernetes/kubernetes)（[`client-go`](https://github.com/kubernetes/client-go)） | 为 `kp-apiserver` 提供核心资源 CRUD、Discovery + Dynamic 客户端、Server-Side Apply、Pod 日志流及 SPDY/WebSocket `:exec` 传输通道。 |
| `kube-openapi` & `gnostic-models` | [`kubernetes/kube-openapi`](https://github.com/kubernetes/kube-openapi) / [`google/gnostic-models`](https://github.com/google/gnostic-models) | 解析集群 OpenAPI v3 Schema，在运行时动态合成 `/v1/openapi.json`（OpenAPI 3.1）并驱动 `kpctl schema` 与内嵌 Inspector。 |
| `chi` | [`go-chi/chi`](https://github.com/go-chi/chi) | `apiserver/server` 使用的轻量级可组合 HTTP 路由器与中间件链。 |
| `cobra` & `pflag` | [`spf13/cobra`](https://github.com/spf13/cobra) / [`spf13/pflag`](https://github.com/spf13/pflag) | 为 `kpctl` 与 `kp-apiserver` 提供 CLI 子命令树与 POSIX 命令行参数解析。 |
| `sigs.k8s.io/yaml` | [`kubernetes-sigs/yaml`](https://github.com/kubernetes-sigs/yaml) | 为多文档 `kpctl apply` 与 `-o yaml` 输出提供 YAML/JSON 序列化与反序列化。 |
| `spdystream` & `gorilla/websocket` | [`moby/spdystream`](https://github.com/moby/spdystream) / [`gorilla/websocket`](https://github.com/gorilla/websocket) | 支撑 `client-go` `remotecommand` `:exec` 流式复用传输的底层协议依赖。 |
| Model Context Protocol (MCP) | [`modelcontextprotocol/modelcontextprotocol`](https://github.com/modelcontextprotocol/modelcontextprotocol) | `kpctl mcp serve` 为 AI 编程 Agent 实现的 STDIO JSON-RPC 工具调用协议规范。 |
| Helm | [`helm/helm`](https://github.com/helm/helm) | `charts/kubeport` 与各独立算子 Chart 的打包、校验与渲染部署引擎。 |

---

## 4. 集群调度、网络、网关与运行时开源生态

由各 `*.scclabs.dev` 算子编排协作或经 `kp-apiserver` 动态暴露的上游 Kubernetes SIG、CNCF 及专用开源组件：

| 开源项目 | 上游仓库 | API Group / 层级 | 在生态中的用途 |
| --- | --- | --- | --- |
| Kubebuilder & `controller-runtime` | [`kubernetes-sigs/kubebuilder`](https://github.com/kubernetes-sigs/kubebuilder) / [`controller-runtime`](https://github.com/kubernetes-sigs/controller-runtime) | 算子 SDK 框架 | 所有独立 `*.scclabs.dev` Operator 用于脚手架生成、控制器、Webhook、CRD/RBAC 清单及 envtest 测试的底座（`kp-apiserver` 本身零耦合不引入）。 |
| Kueue | [`kubernetes-sigs/kueue`](https://github.com/kubernetes-sigs/kueue) | `kueue.x-k8s.io` | 多租户配额管理、公平共享与成组调度队列引擎，由 `workspace`、`devbox`、`trainjob` 与 `infersvc` 集成使用。 |
| LeaderWorkerSet (LWS) | [`kubernetes-sigs/lws`](https://github.com/kubernetes-sigs/lws) | `leaderworkerset.x-k8s.io` | `infersvc` 用于编排多机张量/流水线并行大模型推理组的 Leader/Worker Pod 组原语。 |
| Kubernetes Gateway API | [`kubernetes-sigs/gateway-api`](https://github.com/kubernetes-sigs/gateway-api) | `gateway.networking.k8s.io` | 驱动 `charts/kubeport`（`api.gateway.enabled`）与 `infersvc` `ModelRoute` 的南北向 `Gateway`/`HTTPRoute` 标准。 |
| Gateway API Inference Extension & `llm-d` | [`kubernetes-sigs/gateway-api-inference-extension`](https://github.com/kubernetes-sigs/gateway-api-inference-extension) / [`llm-d/llm-d`](https://github.com/llm-d/llm-d) | `inference.networking.k8s.io` | 提供 `InferencePool` 与 Endpoint Picker（EPP）KV Cache/LoRA 感知推理路由，由 `infersvc` 自动编排。 |
| Envoy AI Gateway & Envoy Proxy | [`envoyproxy/ai-gateway`](https://github.com/envoyproxy/ai-gateway) / [`envoyproxy/envoy`](https://github.com/envoyproxy/envoy) | 南北向 AI 网关 | OpenAI 兼容统一入口、消费 `/v1/auth/verify` 前向鉴权并执行流式 Token 限速与计量。 |
| Kubeflow Trainer & JobSet | [`kubeflow/trainer`](https://github.com/kubeflow/trainer) / [`kubernetes-sigs/jobset`](https://github.com/kubernetes-sigs/jobset) | `trainer.kubeflow.org`、`jobset.x-k8s.io` | 为 `trainjob` 提供分布式训练（`TrainJob`、`TrainingRuntime`）与多角色作业组执行引擎。 |
| Cilium | [`cilium/cilium`](https://github.com/cilium/cilium) | `cilium.io` | 为 `workspace` 编译 `CiliumNetworkPolicy` 实现租户间 L3/L4 网络隔离提供支持的 eBPF CNI。 |
| KEDA | [`kedacore/keda`](https://github.com/kedacore/keda) | `keda.sh` | 供 `infersvc` 渲染基于 Prometheus / EPP 指标的 `ScaledObject` 弹性伸缩策略（含缩容至 0）。 |
| vLLM / SGLang / Triton Inference Server | [`vllm-project/vllm`](https://github.com/vllm-project/vllm) / [`sgl-project/sglang`](https://github.com/sgl-project/sglang) / [`triton-inference-server/server`](https://github.com/triton-inference-server/server) | 模型推理引擎 | 由 `infersvc` 按拓扑规格自动配置启动的高吞吐大模型与通用模型推理容器引擎。 |
| containerd | [`containerd/containerd`](https://github.com/containerd/containerd) | 节点 CRI 运行时 | `devbox` 在停止 DevBox 时调用提交保存容器 rootfs 文件系统快照的底层节点运行时。 |
| BuildKit | [`moby/buildkit`](https://github.com/moby/buildkit) | 镜像构建引擎 | `imgbuild` 运行无守护进程、无特权 rootless 容器镜像构建的底层引擎。 |
| Harbor & CNCF ModelPack | [`goharbor/harbor`](https://github.com/goharbor/harbor) / [`modelpack/model-spec`](https://github.com/modelpack/model-spec) | OCI 仓库与规范 | 存储 `imgbuild` 推送的不可变容器镜像以及 `modelhub` 同步缓存的 OCI v1.1 ModelPack 模型制品。 |
| `sshpiper` | [`tg123/sshpiper`](https://github.com/tg123/sshpiper) | SSH 代理守护进程 | `sshgw` 底层驱动的基于用户名与公钥分发的 SSH 反向代理守护进程。 |
| `dufs` | [`sigoden/dufs`](https://github.com/sigoden/dufs) | HTTP/WebDAV 文件服务 | `fileserver` 底层驱动的轻量级 HTTPS 文件浏览与传输服务。 |

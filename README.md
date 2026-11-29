# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** 是一套轻量级、零外部数据库、无状态的单集群 Kubernetes REST API 网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` 与 `/docs`），以及面向开发者与 AI Agent 的 CLI / MCP 客户端（`kpctl`）。

`kp-apiserver` 不在源码中硬编码或耦合任何集群 Operator，而是通过 Kubernetes Discovery 与 OpenAPI v3 在运行时**动态发现**集群中已安装的 CRD 及其 Schema，结合核心资源（`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim` 及只读 `Event`），实施 fail-closed 的命名空间/工作空间鉴权与裸 `Pod` 变更保护，对外提供统一、简洁的 `/v1/namespaces/{namespace}/{collection}` REST 契约。

## 架构概览

- **`kp-apiserver`（`cmd/kp-apiserver`、`apiserver/`）**：
  - 基于 `k8s.io/client-go`（`discovery`、`dynamic`、`openapi`、`typed`）实现——零 `controller-runtime` 与算子仓库 Go 依赖。
  - 动态发现 CRD 与 OpenAPI v3 Schema（30 秒 TTL 缓存 + 未知 Kind/Collection 按需刷新），自动跳过 `Secret`、`Node` 等敏感核心资源及安全敏感 API Group（`rbac.authorization.k8s.io`、`admissionregistration.k8s.io`、`certificates.k8s.io` 等）。
  - 默认开启 `--allow-raw-pods=false` 保护，禁止直接创建或修改裸 `Pod`（同时保留删除、`:logs` 与 `:exec` 调试能力）。
  - 支持静态 API Key 文件（`--keys-file`）、上游可信 JWKS Bearer JWT（`--trusted-jwks-url`、`--trusted-jwt-issuer`）、Ed25519 STS 令牌签发（`POST /v1/sts/token` + `/.well-known/jwks.json`）以及 `/v1/auth/verify` 边缘网关前向鉴权。
- **`kpctl`（`cmd/kpctl`、`cli/`）**：
  - 通用资源命令（`get`、`describe`、`delete`、`apply`、`logs`、`exec`、`kinds`、`schema`），全部由 `/v1/kinds` 与 `/v1/openapi.json` 动态驱动。
  - 以 `-n`/`--namespace`（`KP_NAMESPACE`）为一等目标隔离粒度，同时兼容 `--workspace` / `KP_WORKSPACE` 别名。
  - 内置 STDIO MCP Server（`kpctl mcp serve`），暴露 `kp_kinds`、`kp_schema`、`kp_list`、`kp_get`、`kp_apply`、`kp_delete`、`kp_action`、`kp_logs`、`kp_exec` 共 9 个标准化工具。
- **解耦的自治 Operator 生态**：
  - 所有核心集群能力由独立仓库中的自治 Operator（`workspace`、`devpilot`、`sshgateway`、`fileserver`、`kubemeter`、`trainpilot`、`imagebuild`、`modeldock`、`inferpilot`、`volumetrash`）在集群内独立调谐各自 `*.wutz.dev/v1alpha1` CRD，并由 `kp-apiserver` 自动发现暴露。
  - 多集群联邦聚合、统一商业 IAM、工作空间钱包与计费结算以及 React 管理控制台位于独立仓库 [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud)。

## 子项目与开源生态

完整依赖矩阵与详细说明请参阅 [子项目与开源生态目录（ecosystem.md）](./docs/architecture/ecosystem.md)。

### 1. 控制面与独立算子子项目

| 子项目 / 组件 | 仓库链接 | API Group / 角色 | 用途说明 |
| --- | --- | --- | --- |
| `kubeport-cloud` | [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud) | 多集群控制面 | 多集群联邦聚合、统一 IAM 与 Ed25519 JWKS 委派、工作空间钱包/扣费、GPU 配额订购、AI Gateway 与 Web 控制台 |
| `workspace` | [`wutz/workspace`](https://github.com/wutz/workspace) | `workspace.wutz.dev/v1alpha1` | 多租户命名空间编排、`ResourceQuota`/`LimitRange`、Cilium/`NetworkPolicy` 隔离、Kueue 队列、共享 RWX 存储与公共数据集 |
| `devpilot` | [`wutz/devpilot`](https://github.com/wutz/devpilot) | `devpilot.wutz.dev/v1alpha1` | 交互式容器开发环境（`DevBox`/`Environment`/`DevImage`），支持停止时 containerd 快照固化、PVC `subPath` 持久化与基础镜像重基 |
| `sshgateway` | [`wutz/sshgateway`](https://github.com/wutz/sshgateway) | `sshgateway.wutz.dev/v1alpha1` | 基于 [`sshpiper`](https://github.com/tg123/sshpiper) 的多租户 SSH 反向代理网关，支持公钥路由、源 IP CIDR ACL 与真实客户端 IP 透传 |
| `fileserver` | [`wutz/fileserver`](https://github.com/wutz/fileserver) | `fileserver.wutz.dev/v1alpha1` | 基于 [`dufs`](https://github.com/sigoden/dufs) 的按需 HTTPS/WebDAV 存储卷文件服务，支持显式 `volumeMounts`/`subPath`、外部前向鉴权与闲置缩容至 0 |
| `kubemeter` | [`wutz/kubemeter`](https://github.com/wutz/kubemeter) | `metering.wutz.dev/v1alpha1` | 物理算力/存储计量系统，支持确定性 UTC 小时窗口切片、KEP-753 原地扩缩容有效资源计量及 GPU/RDMA/Spot/Workspace 多维归属 |
| `trainpilot` | [`wutz/trainpilot`](https://github.com/wutz/trainpilot) | `trainpilot.wutz.dev/v1alpha1` | 基于 [Kubeflow Trainer](https://github.com/kubeflow/trainer) 与 [Kueue](https://github.com/kubernetes-sigs/kueue) 的分布式训练、Grid/Random 超参扫描与多机 NCCL 压测编排，含故障重启与节点隔离 |
| `imagebuild` | [`wutz/imagebuild`](https://github.com/wutz/imagebuild) | `imagebuild.wutz.dev/v1alpha1` | 基于无根 [BuildKit](https://github.com/moby/buildkit) 的集群内镜像构建，支持 Git 上下文、内联 `Dockerfile` 与无 Dockerfile 的 `baseImage` + `script` 构建 |
| `modeldock` | [`wutz/modeldock`](https://github.com/wutz/modeldock) | `modeldock.wutz.dev/v1alpha1` | 基于 [Harbor](https://github.com/goharbor/harbor) / [CNCF ModelPack](https://github.com/modelpack/model-spec) 的中立模型注册表与 CAS 缓存预热中心，为训练/开发/推理提供只读零拷贝 `subPath` 挂载 |
| `inferpilot` | [`wutz/inferpilot`](https://github.com/wutz/inferpilot) | `inferpilot.wutz.dev/v1alpha1` | 分布式大模型推理与 MaaS 限速网关编排，支持单机/多机 [LWS](https://github.com/kubernetes-sigs/lws)/PD 分离、[`llm-d`](https://github.com/llm-d/llm-d) EPP 路由、动态 Multi-LoRA、RL RDMA 权重热同步与按用户 RPM/TPM 限流 |
| `volumetrash` | [`wutz/volumetrash`](https://github.com/wutz/volumetrash) | `volumetrash.wutz.dev` | PVC 回收站保留期管理与延迟安全清理（若仍被运行中 Pod 挂载则自动延后删除） |

### 2. 核心开源依赖与生态组件

| 开源项目 / 组件 | 项目仓库 | 类型 / 层级 | 在 KubePort 生态中的用途 |
| --- | --- | --- | --- |
| Kubernetes (`client-go`, `api`, `apimachinery`) | [`kubernetes/kubernetes`](https://github.com/kubernetes/kubernetes) / [`client-go`](https://github.com/kubernetes/client-go) | Go 直接依赖 | 提供核心资源 CRUD、动态 Discovery/Client、Server-Side Apply、Pod 日志流及 SPDY/WebSocket `:exec` 传输 |
| `kube-openapi` & `gnostic-models` | [`kubernetes/kube-openapi`](https://github.com/kubernetes/kube-openapi) / [`google/gnostic-models`](https://github.com/google/gnostic-models) | Go 直接依赖 | 解析集群 OpenAPI v3 Schema 并动态合成 `/v1/openapi.json`（OpenAPI 3.1），驱动 `kpctl schema` 与 Inspector |
| `chi` | [`go-chi/chi`](https://github.com/go-chi/chi) | Go 直接依赖 | `kp-apiserver` 轻量级 HTTP 路由器与中间件链路 |
| `cobra` & `pflag` | [`spf13/cobra`](https://github.com/spf13/cobra) / [`spf13/pflag`](https://github.com/spf13/pflag) | Go 直接依赖 | `kpctl` CLI 子命令树与 POSIX Flag 解析 |
| `sigs.k8s.io/yaml` | [`kubernetes-sigs/yaml`](https://github.com/kubernetes-sigs/yaml) | Go 直接依赖 | 多文档 YAML/JSON 解析（`kpctl apply`）与 `-o yaml` 结构化输出 |
| `spdystream` & `gorilla/websocket` | [`moby/spdystream`](https://github.com/moby/spdystream) / [`gorilla/websocket`](https://github.com/gorilla/websocket) | Go 传输依赖 | 支撑 `client-go` `remotecommand` 容器交互式 `:exec` 流式复用传输 |
| Model Context Protocol (MCP) | [`modelcontextprotocol/modelcontextprotocol`](https://github.com/modelcontextprotocol/modelcontextprotocol) | AI Agent 协议 | `kpctl mcp serve` 实现的 STDIO JSON-RPC 工具协议规范 |
| Helm | [`helm/helm`](https://github.com/helm/helm) | 打包与部署工具 | `charts/kp-cluster` 与各独立算子 Chart 的打包、校验与集群部署引擎 |
| Kubebuilder & `controller-runtime` | [`kubernetes-sigs/kubebuilder`](https://github.com/kubernetes-sigs/kubebuilder) / [`controller-runtime`](https://github.com/kubernetes-sigs/controller-runtime) | 算子框架 | 独立 `*.wutz.dev` Operator 的脚手架、控制器、Webhook 与 envtest 测试底座（`kp-apiserver` 本身零耦合不引入） |
| Kueue | [`kubernetes-sigs/kueue`](https://github.com/kubernetes-sigs/kueue) | 集群队列调度 | 租户配额管理、公平共享与成组调度（`ClusterQueue` / `LocalQueue` / `Cohort`），由 `workspace`/`devpilot`/`trainpilot`/`inferpilot` 集成并由 `kp-apiserver` 发现 |
| LeaderWorkerSet (LWS) | [`kubernetes-sigs/lws`](https://github.com/kubernetes-sigs/lws) | 多机推理工作负载 | 供 `inferpilot` 编排多机 TP/PP 大模型推理组的 Leader/Worker Pod 原语，并由 `kp-apiserver` 暴露与追踪 |
| Kubernetes Gateway API | [`kubernetes-sigs/gateway-api`](https://github.com/kubernetes-sigs/gateway-api) | 南北向网关标准 | `charts/kp-cluster`（`api.gateway.enabled`）与 `inferpilot` `ModelRoute` 使用的标准 `Gateway` / `HTTPRoute` 入口规范 |
| Gateway API Inference Extension & `llm-d` | [`kubernetes-sigs/gateway-api-inference-extension`](https://github.com/kubernetes-sigs/gateway-api-inference-extension) / [`llm-d/llm-d`](https://github.com/llm-d/llm-d) | LLM 智能路由 | 提供 `InferencePool` 与 Endpoint Picker（EPP）KV Cache/LoRA 亲和路由，由 `inferpilot` 自动编排 |
| Envoy AI Gateway & Envoy Proxy | [`envoyproxy/ai-gateway`](https://github.com/envoyproxy/ai-gateway) / [`envoyproxy/envoy`](https://github.com/envoyproxy/envoy) | AI 网关数据面 | 统一北向 OpenAI 兼容入口、消费 `/v1/auth/verify` 前向鉴权并执行流式 Token 计量与限速 |
| Kubeflow Trainer & JobSet | [`kubeflow/trainer`](https://github.com/kubeflow/trainer) / [`kubernetes-sigs/jobset`](https://github.com/kubernetes-sigs/jobset) | 分布式训练底座 | 为 `trainpilot` 提供底层 `TrainJob` / `TrainingRuntime` 与多角色弹性作业组执行引擎 |
| Cilium | [`cilium/cilium`](https://github.com/cilium/cilium) | 网络与安全隔离 | `workspace` 编排 `CiliumNetworkPolicy` 实现租户间 L3/L4 网络隔离所依赖的 eBPF CNI |
| KEDA | [`kedacore/keda`](https://github.com/kedacore/keda) | 事件弹性伸缩 | 供 `inferpilot` 渲染基于 Prometheus / EPP 队列深度与 KV Cache 使用率的 `ScaledObject` 自动伸缩规则（含缩容至 0） |
| vLLM / SGLang / Triton Inference Server | [`vllm-project/vllm`](https://github.com/vllm-project/vllm) / [`sgl-project/sglang`](https://github.com/sgl-project/sglang) / [`triton-inference-server/server`](https://github.com/triton-inference-server/server) | 模型推理引擎 | 由 `inferpilot` 按拓扑规格自动配置启动的高性能大模型与通用模型推理引擎 |
| containerd | [`containerd/containerd`](https://github.com/containerd/containerd) | 容器运行时 | `devpilot` 停止 DevBox 时提交保存容器可写层 rootfs 快照的底层节点运行时 |
| BuildKit | [`moby/buildkit`](https://github.com/moby/buildkit) | 无守护镜像构建 | `imagebuild` 执行无特权 rootless 容器镜像构建的底层引擎 |
| Harbor & CNCF ModelPack | [`goharbor/harbor`](https://github.com/goharbor/harbor) / [`modelpack/model-spec`](https://github.com/modelpack/model-spec) | OCI 制品与规范 | 承载 `imagebuild` 推送的容器镜像与 `modeldock` 分发的 OCI v1.1 ModelPack 模型资产 |
| `sshpiper` & `dufs` | [`tg123/sshpiper`](https://github.com/tg123/sshpiper) / [`sigoden/dufs`](https://github.com/sigoden/dufs) | 代理与文件服务 | 分别为 `sshgateway` 与 `fileserver` 提供轻量化 SSH 多租户反向代理与 HTTPS/WebDAV 存储卷浏览服务 |

## 快速开始

```bash
# 代码校验、构建 kpctl 与 kp-apiserver、运行单元测试与架构边界测试、执行 lint
make verify build test lint

# 校验并渲染 Helm Chart
helm lint charts/kp-cluster
helm template kp charts/kp-cluster >/dev/null
```

使用 Helm 部署 `kp-apiserver`：

```bash
helm install kp charts/kp-cluster -n kubeport-system --create-namespace \
  --set api.clusterName=local \
  --set api.keysSecret=kp-api-keys
```

使用 `kpctl` 操作集群资源：

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_...
kpctl kinds
kpctl schema DevBox
kpctl apply -f devbox.yaml -n team-a --wait
kpctl get pods -n team-a
kpctl logs devbox/my-box -n team-a --tail 100
kpctl exec pod/worker-0 -n team-a -- nvidia-smi
```

## 文档导航

- [文档总索引](./docs/README.md)
- [系统架构总览](./docs/architecture/overview.md)
- [子项目与开源生态目录](./docs/architecture/ecosystem.md)
- [安全与鉴权模型](./docs/architecture/security-and-admission.md)
- [REST API 集成参考（`/v1`）](./docs/deployment/api-integration-reference.md)
- [开发与 Agent 规范指南](./AGENTS.md)

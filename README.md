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
- **全栈聚合交付与解耦演进（`charts/kp-cluster`）**：
  - 全部 10 个独立仓库中的自治 Operator（`workspace`、`devbox`、`sshgw`、`fileserver`、`metering`、`trainjob`、`imgbuild`、`modelhub`、`infersvc`、`voltrash`）在集群内独立调谐各自 `*.scclabs.dev/v1alpha1` CRD，并由 `kp-apiserver` 自动发现暴露。
  - `charts/kp-cluster` 伞状 Chart 通过 OCI 依赖默认聚合 `kp-apiserver` 与全部 10 个算子 Subchart（支持按需 `<subchart>.enabled=false` 独立关闭），实现单命令全栈安装或纯网关部署。

## 子项目与开源生态

完整依赖矩阵、伞状 Chart 用法与详细说明请参阅 [子项目与开源生态目录（ecosystem.md）](./docs/architecture/ecosystem.md) 与 [Helm Chart 说明（charts/kp-cluster/README.md）](./charts/kp-cluster/README.md)。

### 1. 独立算子子项目

| 子项目 | 仓库链接 | API Group | 核心 CRD 与用途说明 |
| --- | --- | --- | --- |
| `workspace` | [`scclabs/workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1` | `Workspace`、`ResourcePool`、`InstanceType`：多租户命名空间编排、`ResourceQuota`/`LimitRange`、Cilium/`NetworkPolicy` 隔离、Kueue 队列、共享 RWX 存储与平台配置 |
| `devbox` | [`scclabs/devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1` | `DevBox`、`DevBoxCommit`、`ImagePrewarm`：交互式 GPU 容器开发环境，支持 OverlayFS 初始化、containerd 增量快照固化与无 GPU 预拉取 |
| `sshgw` | [`scclabs/sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1` | `SSHGatewayClass`、`SSHGateway`、`SSHRoute`：基于 sshpiper 的多租户 SSH 反向代理网关，支持公钥路由、源 IP CIDR ACL 与真实客户端 IP 透传 |
| `fileserver` | [`scclabs/fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1` | `FileServer`：基于 dufs 的按需 HTTPS/WebDAV 存储卷文件服务，支持显式 `volumeMounts`/`subPath`、外部前向鉴权与闲置缩容至 0 |
| `metering` | [`scclabs/metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1` | `ResourceMeter`、`ResourceUsage`：物理算力/存储计量系统，支持确定性 UTC 小时窗口切片、KEP-753 原地扩缩容有效资源计量及 GPU/RDMA/Spot/Workspace 多维归属 |
| `trainjob` | [`scclabs/trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1` | `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`：基于 [Kubeflow Trainer](https://github.com/kubeflow/trainer) 与 [Kueue](https://github.com/kubernetes-sigs/kueue) 的分布式训练、Grid/Random 超参扫描与多机 NCCL 压测编排 |
| `imgbuild` | [`scclabs/imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1` | `ImageBuild`：基于无根 BuildKit 的集群内镜像构建，支持 Git 上下文、内联 `Dockerfile` 与无 Dockerfile 的 `baseImage` + `script` 构建 |
| `modelhub` | [`scclabs/modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1` | `ModelRepository`、`ModelArtifact`、`ModelCache`、`ModelExport`：中立模型注册表与 CAS 缓存预热中心（对接 Harbor OCI v1.1 / ModelPack 制品），提供只读零拷贝 `subPath` 挂载 |
| `infersvc` | [`scclabs/infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1` | `InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`：分布式大模型推理与 MaaS 限速网关编排（[LWS](https://github.com/kubernetes-sigs/lws)、[`llm-d`](https://github.com/llm-d/llm-d) EPP、vLLM/SGLang） |
| `voltrash` | [`scclabs/voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev` | PVC 回收站保留期管理与延迟安全清理（若仍被运行中 Pod 挂载则自动延后删除） |

### 2. 协同集成的开源 Kubernetes Operator

| 开源 Operator / CRD 项目 | 项目仓库 | API Group | 在 KubePort 生态中的用途 |
| --- | --- | --- | --- |
| Kueue | [`kubernetes-sigs/kueue`](https://github.com/kubernetes-sigs/kueue) | `kueue.x-k8s.io` | 租户配额管理、公平共享与成组调度（`ClusterQueue` / `LocalQueue` / `Cohort`），由 `workspace`/`devbox`/`trainjob`/`infersvc` 集成并由 `kp-apiserver` 发现 |
| Kubeflow Trainer & JobSet | [`kubeflow/trainer`](https://github.com/kubeflow/trainer) / [`kubernetes-sigs/jobset`](https://github.com/kubernetes-sigs/jobset) | `trainer.kubeflow.org` / `jobset.x-k8s.io` | 为 `trainjob` 提供底层 `TrainJob` / `TrainingRuntime` 与多角色弹性作业组执行控制器 |
| LeaderWorkerSet (LWS) | [`kubernetes-sigs/lws`](https://github.com/kubernetes-sigs/lws) | `leaderworkerset.x-k8s.io` | 供 `infersvc` 编排多机 TP/PP 大模型推理组的 Leader/Worker Pod 控制器，并由 `kp-apiserver` 暴露与追踪 |
| Kubernetes Gateway API & Envoy AI Gateway | [`kubernetes-sigs/gateway-api`](https://github.com/kubernetes-sigs/gateway-api) / [`envoyproxy/ai-gateway`](https://github.com/envoyproxy/ai-gateway) | `gateway.networking.k8s.io` / `aigateway.envoyproxy.io` | 分别支撑 `charts/kp-cluster`（`api.gateway.enabled`）与 `infersvc` `ModelRoute` 的北向 `Gateway`/`HTTPRoute` 入口、`/v1/auth/verify` 前向鉴权及流式 Token 限速 |
| Gateway API Inference Extension & `llm-d` | [`kubernetes-sigs/gateway-api-inference-extension`](https://github.com/kubernetes-sigs/gateway-api-inference-extension) / [`llm-d/llm-d`](https://github.com/llm-d/llm-d) | `inference.networking.k8s.io` | 提供 `InferencePool` 与 Endpoint Picker（EPP）KV Cache/LoRA 亲和路由控制器，由 `infersvc` 自动编排 |
| Cilium | [`cilium/cilium`](https://github.com/cilium/cilium) | `cilium.io` | `workspace` 编排 `CiliumNetworkPolicy` 实现租户间 L3/L4 网络隔离所依赖的 eBPF 网络控制平面 |
| KEDA | [`kedacore/keda`](https://github.com/kedacore/keda) | `keda.sh` | 供 `infersvc` 渲染基于 EPP 队列深度与 KV Cache 使用率的 `ScaledObject` 自动伸缩控制器规则（含缩容至 0） |

## 快速开始

```bash
# 代码校验、构建 kpctl 与 kp-apiserver、运行单元测试与架构边界测试、执行 lint
make verify build test lint

# 校验并渲染伞状 Helm Chart（需先拉取 OCI Subchart 依赖）
helm dependency build charts/kp-cluster
helm lint charts/kp-cluster
helm template kp charts/kp-cluster -n kubeport-system >/dev/null
```

使用官方 OCI 伞状 Chart 一键部署 `kp-apiserver` 与全部 10 个生态算子（亦可通过 `--set <subchart>.enabled=false` 按需裁剪）：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kp-cluster \
  --version 0.2.1 \
  --namespace kubeport-system --create-namespace \
  --set api.clusterName=local \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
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

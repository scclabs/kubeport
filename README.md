# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** 是一套面向 Kubernetes 与 AI 算力集群的**纯无状态、零外部数据库、零业务逻辑**单集群管理、鉴权、排障与白名单 CRD 聚合网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` 与 `/docs`），以及面向开发者与 AI Agent 的运维/排障 CLI & MCP 客户端（`kpctl`）。

所有业务逻辑与控制器收敛均由 11 个独立自治的 `*.scclabs.dev` Operator 子项目负责；`kp-apiserver` 专注管理面聚合、统一鉴权与命名空间隔离、白名单原生 CRD 透传、数据面 STS、脱敏目录、计量聚合与 8 跳排障。

## 核心特性

- **零业务逻辑 REST 聚合与自动 CRD OpenAPI 3.1（默认开启）**：编译期嵌入 `contracts/crds/` 全部 26 个锁定 CRD（含核心 PVC），自动生成强类型 OpenAPI 3.1 Schema、示例与 Inspector 视图（`GET /v1/openapi.json`，支持 `?installed=true`）；同时提供简洁 REST 路径 `/v1/[namespaces/{ns}/]{plural}[/{name}[/status]]`（支持管理员跨命名空间列表/Watch、JSON Patch/SSA/Merge Patch）与原生 `/v1/k8s/...` 别名；零字段翻译、无后台 Reconciler/Lease，`POST` 自动注入 `kubeport.scclabs.dev/created-by` 审计注解，`PUT`/`PATCH` 保留原创建者，`secrets`/`pods`/`nodes`/`namespaces`/RBAC 永不暴露。
- **Fail-Closed 认证、命名空间隔离与 Ed25519 STS**：支持静态 API Key、可信 JWKS JWT、可选 K8s User Impersonation（`--enable-impersonation`）、`/v1/auth/verify` 前向鉴权与 `/v1/sts/token` + `/.well-known/jwks.json` 数据面短期令牌。
- **高价值管理旁路与 8 跳排障**：实时 CRD 能力探测（`/v1/capabilities`，覆盖全部 11 个子项目）、集群/命名空间概览（`/v1/overview`）、脱敏 `StorageClass` 目录（永不暴露 CSI `parameters`）、多卡碎片感知实时 `InstanceType` 槽位、时间窗 `ResourceUsage` 用量聚合、8 跳 `ownerReferences` 图 `:logs`/`:exec`/`:diagnose`，以及 `volumes:file-session` WebDAV STS 会话。
- **`kpctl` 运维 CLI 与自适应 MCP 服务**：提供 `auth`、`config`、`cluster`、`capabilities`、`types`、`storageclass`、`usage`、`diagnose`、`logs`、`exec`、`volume session|ls|cp|diagnose` 与 `KP_AGENT=1` 结构化输出；`kpctl mcp serve` 按 `/v1/capabilities` 动态暴露最多 **7** 个 STDIO 运维/排障工具。
- **全栈伞状交付与自治生态**：[`charts/kubeport`](./charts/kubeport/README.md) 聚合 `kp-apiserver`、可选 `tenant-rbac` 与 11 个独立自治的 `*.scclabs.dev` Operator，按成熟度分级交付——6 个发布子项目默认开启，5 个实验性子项目默认关闭，均支持通过 `<subchart>.enabled` 按需开关；完整上游生态目录见 [`docs/ecosystem.md`](./docs/ecosystem.md)。

## 生态子项目（`*.scclabs.dev`）

所有算子在各自仓库独立自治维护，并作为 OCI Subchart 聚合于 [`charts/kubeport`](./charts/kubeport/README.md)（默认开关见 [`charts/kubeport/values.yaml`](./charts/kubeport/values.yaml)）。

### 发布子项目（Helm 默认开启）

| 子项目 | 仓库链接 | API Group / CRD | 用途说明 |
| --- | --- | --- | --- |
| `workspace` | [`scclabs/workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`ResourcePool`、`InstanceType`） | 编排多租户隔离命名空间、`ResourceQuota`/`LimitRange`、网络隔离、Kueue 队列体系、共享 RWX 存储与 `workspace-platform` 平台配置。 |
| `sshgw` | [`scclabs/sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`） | 基于 `sshpiper` 的多租户 SSH 反向代理入口，支持公钥鉴权、源 IP CIDR ACL 与源 IP 保留。 |
| `voltrash` | [`scclabs/voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev` | 管理已移入回收站 PVC（`fileserver.scclabs.dev/ignore=true`）的保留期与延迟安全清理；若仍有 Pod 挂载则延后删除。 |
| `devbox` | [`scclabs/devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`ImagePrewarm`） | 交互式 AI 容器开发环境，支持 OverlayFS 启动、基于 containerd/BuildKit 的在线镜像提交与无 GPU 预拉取。 |
| `trainjob` | [`scclabs/trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`） | 基于 Kubeflow Trainer v2 与 Kueue 编排分布式训练、超参扫描与多机 NCCL 压测，支持故障重启与异常节点隔离。 |
| `infersvc` | [`scclabs/infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1`（`InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`） | 分布式大模型推理与 MaaS 网关算子，编排 `Deployment`/`LWS`、`llm-d` EPP 路由、Multi-LoRA 热加载与 RPM/TPM 限速。 |

### 实验性子项目（Experimental，Helm 缺省不开启）

以下子项目处于实验阶段，`charts/kubeport` 中默认关闭（`<subchart>.enabled=false`），如需启用请在部署时显式传入 `--set <subchart>.enabled=true`：

| 子项目 | 仓库链接 | API Group / CRD | 用途说明 |
| --- | --- | --- | --- |
| `fileserver` | [`scclabs/fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 基于 `dufs` 将命名空间内 PVC 暴露为 HTTPS/WebDAV 文件服务，支持 STS 前向鉴权与闲置缩容至 0。 |
| `imgbuild` | [`scclabs/imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`） | 基于无根 BuildKit 在集群内构建容器镜像（Git / 内联 `Dockerfile` / `baseImage + script`）并推送 OCI 仓库。 |
| `modelhub` | [`scclabs/modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1`（`ModelArtifact`、`ModelCache`、`ModelExport`、`ModelRepository`） | 对接 Harbor（OCI v1.1 / ModelPack）的模型资产注册与 CAS 预热中心，提供零拷贝只读 `subPath` 挂载。 |
| `metering` | [`scclabs/metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`） | 按 UTC 小时窗口计量 CPU、内存、GPU、RDMA 与 PVC 物理用量（含 KEP-753 原地扩缩容与 Spot/Workspace 归属）。 |
| `datadock` | [`scclabs/datadock`](https://github.com/scclabs/datadock) | `datadock.scclabs.dev/v1alpha1`（`ClusterDatasetPool`、`ClusterDataset`） | 将共享只读存储上的公共数据集按命名空间投影为只读 Shadow PV/PVC，并按 Pod 注解 `datadock.scclabs.dev/mounts` 注入只读挂载与环境变量。 |

## 快速开始

```bash
# 代码校验、构建、全量测试与 Lint
make fmt && make verify && make build && make test && make lint

# 校验并渲染伞状 Helm Chart
helm dependency build charts/kubeport && helm lint charts/kubeport && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

使用 `kpctl` 进行认证、目录查询、数据面传输与排障：

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl capabilities
kpctl types
kpctl storageclass
kpctl usage --group-by workload
kpctl volume session
kpctl volume cp ./train.py datasets:/train.py
kpctl diagnose devbox/pt-dev
kpctl logs traintask run-1 --rank 0 --follow
kpctl exec devbox pt-dev -- nvidia-smi
KP_AGENT=1 kpctl mcp serve
```

## 文档导航

- [文档总索引](./docs/README.md)
- [架构与边界设计](./docs/architecture.md)
- [安全与鉴权模型](./docs/security.md)
- [REST API 集成参考（`/v1`）](./docs/api-reference.md)
- [`kpctl` CLI 与 MCP 使用指南](./docs/cli-and-mcp.md)
- [子项目与开源生态目录](./docs/ecosystem.md)
- [Helm Chart 部署与本地调试](./charts/kubeport/README.md)
- [开发与 Agent 规范指南](./AGENTS.md)

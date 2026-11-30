# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** 是一套面向云原生 Kubernetes 与 AI 算力集群的**无状态、零外部数据库**单集群编排网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` 与 `/docs`），以及面向开发者与 AI Agent 的 CLI / MCP 客户端（`kpctl`）。

`kp-apiserver` 在**零编译期算子代码耦合**的前提下，通过 SharedInformer 缓存与纯函数领域编译器（`pkg/domain/compiler`），向上提供**能力自适应、开箱即用**的强类型 Domain API。对外契约是唯一且确定性的：不提供动态 CRD 透传、通用集合 CRUD 或多文档 Apply。

## 架构概览

- **产品领域编排层（`pkg/domain/`、`apiserver/{cache,ssa,reconciler,handlers}`）**：
  - **运行时能力自检（`GET /v1/capabilities`）**：按集群实际安装的算子 CRD 自动宣告模块可用性与默认存储/域名/回收站配置，缺失可选算子时优雅降级或返回 `501 CAPABILITY_DISABLED`。
  - **单命令多资源组合**：自动将 `InstanceType` 物理规格与 `ResourcePool` 调度约束展开至 `DevBox` / `TrainTask` / `InferenceService`；`Volume` 生命周期自动联动维护 `FileServer/default` 与回收站软删保留期；`DevBox` 创建时（`--ssh-key`）合并 `sshgw-identity` 公钥并投影同名 `SSHRoute`，按端口投射 `HTTPRoute`/`GRPCRoute`（无 Gateway API 时回退 `Ingress`）并在读取时实时合成外部访问地址；`InferenceService` 一次性编排主推理工作负载、`ModelRoute`、`TokenRateLimitPolicy` 与 `LoRABinding`。
  - **分权 Server-Side Apply（`apiserver/ssa`）与自愈（`apiserver/reconciler`）**：按独立 `fieldManager`（`kp-apiserver-core` / `kp-apiserver-instancetype` / `kp-apiserver-projection`）管理字段所有权，GPU→CPU 降配自动剥离残留 `gpuModel`、`nodeSelector`、`tolerations`；并由 Lease 选主的后台自愈协调器保障跨资源投影最终一致。
  - **集群级幂等与 N 跳诊断**：基于目标对象 annotation 实现多副本安全的 `Idempotency-Key` SHA-256 校验与重放；基于最多 8 跳 `ownerReferences` + 标签图实现 `:logs`、`:exec` 与 `:diagnose` 4 维排障诊断。
- **认证、能力探测与纯 Domain 边界（`apiserver/{auth,discovery,sts}`）**：
  - 支持静态 Bearer API Key（`--keys-file`）、可信 JWKS JWT（`--trusted-jwks-url`、`--trusted-jwt-issuer`）、可选 Kubernetes User Impersonation（`--enable-impersonation`）、Ed25519 STS 令牌签发（`POST /v1/sts/token` + `/.well-known/jwks.json`）与 `/v1/auth/verify` 前向鉴权。
  - 能力探测始终排除 `Secret`、`Node`、RBAC、准入 Webhook 与证书 API；网关本身不暴露 `/v1/raw/...`、`/v1/apply`、`/v1/kinds` 或通用集合路由，任何租户（包括集群管理员）访问均返回 `404`。
- **`kpctl` CLI 与 MCP Server（`cmd/kpctl`、`cli/`）**：
  - 提供开箱即用领域子命令（`capabilities`、`types`、`volume`、`devbox`、`image`、`model`、`train`、`infer`、`usage`、`diagnose`、`logs`、`exec`），完整支持 `-n`/`KP_NAMESPACE` 与 `KP_AGENT=1` 结构化 JSON 模式；不存在通用 `get`/`describe`/`delete`/`apply`/`raw` 命令。
  - 内置能力自适应 STDIO MCP 服务（`kpctl mcp serve`），按 `/v1/capabilities` 与 `/v1/whoami` 动态暴露最多 **11** 个标准工具（`kp_capabilities`、`kp_instancetypes_list`、`kp_volume_manage`、`kp_volume_transfer`、`kp_devbox_manage`、`kp_imagebuild_manage`、`kp_model_manage`、`kp_traintask_manage`、`kp_infer_manage`、`kp_workload_diagnose`、`kp_workload_logs_exec`）。
- **伞状全栈交付（`charts/kubeport`）**：
  - 默认聚合部署无状态 `kp-apiserver`、可选 `tenant-rbac` Impersonation RBAC 及全部 10 个独立自治的 `*.scclabs.dev` Operator Subchart（支持 `<subchart>.enabled=false` 按需裁剪）。

## 子项目与开源生态

完整依赖矩阵与详细说明请参阅 [子项目与开源生态目录](./docs/architecture/ecosystem.md) 与 [Helm Chart 说明](./charts/kubeport/README.md)。

| 子项目 | 仓库链接 | API Group | 核心 CRD 与用途说明 |
| --- | --- | --- | --- |
| `workspace` | [`scclabs/workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1` | `Workspace`、`ResourcePool`、`InstanceType`：多租户命名空间配额、网络隔离、Kueue 队列、共享 RWX 存储与 `workspace-platform` |
| `devbox` | [`scclabs/devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1` | `DevBox`、`DevBoxCommit`、`ImagePrewarm`：交互式容器开发环境，支持 OverlayFS、`containerd` 快照与无 GPU 预拉取 |
| `sshgw` | [`scclabs/sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1` | `SSHGatewayClass`、`SSHGateway`、`SSHRoute`：多租户 `sshpiper` SSH 反向代理入口、公钥路由与 CIDR ACL |
| `fileserver` | [`scclabs/fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1` | `FileServer`：基于 `dufs` 的 HTTPS/WebDAV 存储卷文件服务，支持 STS 前向鉴权与闲置缩容至 0 |
| `metering` | [`scclabs/metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1` | `ResourceMeter`、`ResourceUsage`：UTC 小时窗口物理算力/存储计量（含 KEP-753 原地扩缩容计量） |
| `trainjob` | [`scclabs/trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1` | `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`：基于 Kubeflow Trainer v2 与 Kueue 的分布式训练、超参扫描与 NCCL 压测 |
| `imgbuild` | [`scclabs/imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1` | `ImageBuild`：无根 BuildKit 镜像构建（Git / 内联 Dockerfile / `baseImage + script`） |
| `modelhub` | [`scclabs/modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1` | `ModelRepository`、`ModelArtifact`、`ModelCache`、`ModelExport`：Harbor ModelPack 模型注册、CAS 预热与导出 |
| `infersvc` | [`scclabs/infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1` | `InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`：LWS/`llm-d` 大模型推理与 MaaS 网关 |
| `voltrash` | [`scclabs/voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev` | PVC 回收站保留期管理与延迟安全清理 |

## 快速开始

```bash
# 代码校验、构建、全量测试（含 6 场景 E2E 组合测试）与 Lint
make fmt && make verify && make build && make test && make lint

# 校验并渲染伞状 Helm Chart
helm dependency build charts/kubeport && helm lint charts/kubeport && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

使用 `kpctl` 开箱即用编排集群算力：

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl capabilities
kpctl types
kpctl volume create datasets --size 50Gi
kpctl devbox create pt-dev --image pytorch:25.08 --instance-type gpu-5090-rdma-1x --volume datasets:/data
kpctl infer deploy qwen --image vllm/vllm-openai:v0.6.0 --instance-type gpu-5090-rdma-1x --route --model-name qwen-2.5 --rate-limit-rpm 60
kpctl diagnose devbox/pt-dev
KP_AGENT=1 kpctl mcp serve
```

## 文档导航

- [文档总索引](./docs/README.md)
- [系统架构总览](./docs/architecture/overview.md)
- [子项目与开源生态目录](./docs/architecture/ecosystem.md)
- [安全与鉴权模型](./docs/architecture/security-and-admission.md)
- [领域编排引擎设计](./docs/design/orchestration-engine.md)
- [REST API 集成参考（`/v1`）](./docs/deployment/api-integration-reference.md)
- [开发与 Agent 规范指南](./AGENTS.md)

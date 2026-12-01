# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** 是一套面向 Kubernetes 与 AI 算力集群的**无状态、零外部数据库**单集群编排 REST API 网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` 与 `/docs`），以及面向开发者与 AI Agent 的 CLI / MCP 客户端（`kpctl`）。

`kp-apiserver` 在**零编译期算子代码耦合**的前提下，通过 SharedInformer 缓存与纯函数领域编译器（`pkg/domain/compiler`），向上提供**能力自适应、开箱即用**的强类型 Domain API。

## 核心特性

- **纯函数编排、分域 SSA 与自愈**：按集群已安装算子自动生成 `/v1/capabilities` 并按契约优雅降级；通过 `kp-apiserver-core` / `-instancetype` / `-projection` 分域 Server-Side Apply 隔离字段所有权（如 GPU→CPU 降配自动清除残留字段），并由 `Lease` 选主的协调器收敛 `FileServer`、DevBox 路由与推理伴生资源。
- **Fail-Closed 认证与命名空间隔离**：支持静态 API Key、JWKS JWT、可选 K8s User Impersonation（`--enable-impersonation`）与 Ed25519 STS（`/v1/sts/token` + `/.well-known/jwks.json`）；基于注解实现多副本 `Idempotency-Key` 幂等，并沿最多 8 跳 `ownerReferences` 图提供 `:logs`、`:exec` 与 4 维 `:diagnose`。
- **`kpctl` CLI 与自适应 MCP 服务**：提供覆盖 `capabilities`、`types`、`volume`、`devbox`、`image`、`model`、`train`、`infer`、`usage`、`diagnose`、`logs`、`exec` 的领域子命令与 `KP_AGENT=1` 结构化输出；`kpctl mcp serve` 按集群能力与权限动态暴露最多 **11** 个 STDIO 工具。
- **全栈伞状交付与自治生态**：[`charts/kubeport`](./charts/kubeport/README.md) 默认聚合 `kp-apiserver`、可选 `tenant-rbac` 与全部 11 个独立自治的 `*.scclabs.dev` Operator（`workspace`、`devbox`、`sshgw`、`fileserver`、`metering`、`trainjob`、`imgbuild`、`modelhub`、`infersvc`、`voltrash`、`datadock`），支持 `<subchart>.enabled=false` 按需裁剪；完整仓库与生态说明见 [生态目录](./docs/ecosystem.md)。

## 快速开始

```bash
# 代码校验、构建、全量测试与 Lint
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
- [架构与领域编排引擎](./docs/architecture.md)
- [安全与鉴权模型](./docs/security.md)
- [REST API 集成参考（`/v1`）](./docs/api-reference.md)
- [`kpctl` CLI 与 MCP 使用指南](./docs/cli-and-mcp.md)
- [子项目与开源生态目录](./docs/ecosystem.md)
- [Helm Chart 部署与本地调试](./charts/kubeport/README.md)
- [开发与 Agent 规范指南](./AGENTS.md)

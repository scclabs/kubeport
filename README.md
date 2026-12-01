# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** 是一套面向 Kubernetes 与 AI 算力集群的**纯无状态、零外部数据库、零业务逻辑**单集群管理、鉴权、排障与白名单 CRD 聚合网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` 与 `/docs`），以及面向开发者与 AI Agent 的运维/排障 CLI & MCP 客户端（`kpctl`）。

所有业务逻辑与控制器收敛均由 11 个独立自治的 `*.scclabs.dev` Operator 子项目负责；`kp-apiserver` 专注管理面聚合、统一鉴权与命名空间隔离、白名单原生 CRD 透传、数据面 STS、脱敏目录、计量聚合与 8 跳排障。

## 核心特性

- **零业务逻辑 REST 聚合与自动 CRD OpenAPI 3.1（默认开启）**：编译期嵌入 `contracts/crds/` 全部 26 个锁定 CRD（含核心 PVC），自动生成强类型 OpenAPI 3.1 Schema、示例与 Inspector 视图（`GET /v1/openapi.json`，支持 `?installed=true`）；同时提供简洁 REST 路径 `/v1/[namespaces/{ns}/]{plural}[/{name}[/status]]`（支持管理员跨命名空间列表/Watch、JSON Patch/SSA/Merge Patch）与原生 `/v1/k8s/...` 别名；零字段翻译、无后台 Reconciler/Lease，`POST` 自动注入 `kubeport.scclabs.dev/created-by` 审计注解，`PUT`/`PATCH` 保留原创建者，`secrets`/`pods`/`nodes`/`namespaces`/RBAC 永不暴露。
- **Fail-Closed 认证、命名空间隔离与 Ed25519 STS**：支持静态 API Key、可信 JWKS JWT、可选 K8s User Impersonation（`--enable-impersonation`）、`/v1/auth/verify` 前向鉴权与 `/v1/sts/token` + `/.well-known/jwks.json` 数据面短期令牌。
- **高价值管理旁路与 8 跳排障**：实时 CRD 能力探测（`/v1/capabilities`，覆盖全部 11 个子项目）、集群/命名空间概览（`/v1/overview`）、脱敏 `StorageClass` 目录（永不暴露 CSI `parameters`）、多卡碎片感知实时 `InstanceType` 槽位、时间窗 `ResourceUsage` 用量聚合、8 跳 `ownerReferences` 图 `:logs`/`:exec`/`:diagnose`，以及 `volumes:file-session` WebDAV STS 会话。
- **`kpctl` 运维 CLI 与自适应 MCP 服务**：提供 `auth`、`config`、`cluster`、`capabilities`、`types`、`storageclass`、`usage`、`diagnose`、`logs`、`exec`、`volume session|ls|cp|diagnose` 与 `KP_AGENT=1` 结构化输出；`kpctl mcp serve` 按 `/v1/capabilities` 动态暴露最多 **7** 个 STDIO 运维/排障工具。
- **全栈伞状交付与自治生态**：[`charts/kubeport`](./charts/kubeport/README.md) 聚合 `kp-apiserver`、可选 `tenant-rbac` 与全部 11 个独立自治的 `*.scclabs.dev` Operator（`workspace`、`devbox`、`sshgw`、`fileserver`、`metering`、`trainjob`、`imgbuild`、`modelhub`、`infersvc`、`voltrash`、`datadock`），支持 `<subchart>.enabled=false` 按需裁剪；完整生态目录见 [`docs/ecosystem.md`](./docs/ecosystem.md)。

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

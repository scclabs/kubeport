# kubeport — 开发与 Agent 指南

`kubeport` 是面向云原生 Kubernetes 与 AI 算力集群的无状态单集群 REST API 网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector，以及 CLI/MCP 客户端（`kpctl`）。它在运行时通过 Kubernetes Discovery 与 OpenAPI v3 动态发现核心资源（`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim` 及只读 `Event`）与非 Secret / 非 RBAC 类 CRD，不在源码中耦合或引入任何集群 Operator。

各独立 Operator 子项目（[`workspace`](https://github.com/scclabs/workspace)、[`devbox`](https://github.com/scclabs/devbox)、[`sshgw`](https://github.com/scclabs/sshgw)、[`fileserver`](https://github.com/scclabs/fileserver)、[`metering`](https://github.com/scclabs/metering)、[`trainjob`](https://github.com/scclabs/trainjob)、[`imgbuild`](https://github.com/scclabs/imgbuild)、[`modelhub`](https://github.com/scclabs/modelhub)、[`infersvc`](https://github.com/scclabs/infersvc)、[`voltrash`](https://github.com/scclabs/voltrash)）在独立仓库中基于 `*.scclabs.dev/v1alpha1` API 自治维护。完整依赖列表请参阅 [`docs/architecture/ecosystem.md`](./docs/architecture/ecosystem.md)。

Go Module 路径为 `github.com/scclabs/kubeport`（Go 1.26）。

## 架构分层边界

由 `test/boundary` 与 `depguard`（`make lint`）严格强制执行分层隔离：

- `pkg/` — 无状态公共基础库（`wellknown`、`identity`、`kinds`、`schema`、`version`）。**严禁**导入 `apiserver/` 或 `cli/`。
- `apiserver/` — 无状态单集群 REST API 服务、动态 CRD/OpenAPI v3 发现、fail-closed 命名空间/工作空间鉴权、Ed25519 STS、Server-Side Apply、Pod 日志/Exec 与内嵌 Inspector（`/` & `/docs`）。**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`。
- `cli/` — `kpctl` CLI 与 `kpctl mcp serve` STDIO MCP 服务（`ui`、`apiclient`、`cmd`、`mcp`）。
- `cmd/` — 薄二进制入口（`kp-apiserver`、`kpctl`），通过链接器注入 `pkg/version.{Version,Commit,BuildDate}`。
- `charts/kp-cluster/` — 伞状 Helm Chart：部署无状态 `kp-apiserver` 并通过 OCI 依赖默认聚合 10 个独立算子 Subchart（支持 `<subchart>.enabled` 独立开关），通过 `api.rbac.allowedAPIGroups` 配置允许暴露的非敏感 API Group（严禁包含 `secrets` 或 `rbac.authorization.k8s.io`）。

## 目录结构

```
pkg/               无状态公共库（wellknown、identity、kinds、schema、version）
apiserver/         kp-apiserver REST 服务、动态发现、STS、鉴权与 Inspector
  api/             HTTP 响应封装与动态 OpenAPI 3.1 构建器
  auth/            Fail-closed 静态 Bearer API Key 与可信 JWKS JWT 校验器
  sts/             Ed25519 STS JWT 签发器与 JWKS 公钥端点
  server/          chi HTTP 路由器、中间件与内嵌 inspector.html
cli/               kpctl CLI 与 MCP 服务
  ui/              命令行 Flag、~/.kubeport/config.yaml 上下文管理、table/json/yaml 渲染器
  apiclient/       HTTP/流式 REST 客户端（X-Kubeport-Namespace + X-Kubeport-Workspace）
  cmd/             Cobra 子命令（auth、config、cluster、get、describe、delete、apply、logs、exec、version）
  mcp/             STDIO JSON-RPC MCP 服务（kp_kinds、kp_schema、kp_list、kp_get、kp_apply、kp_delete、kp_action、kp_logs、kp_exec）
cmd/               kp-apiserver 与 kpctl 程序入口
charts/kp-cluster/ 伞状全栈 Chart（含 kp-apiserver 与 10 个可开关 OCI Subchart）
test/boundary/     包边界约束与构建版本注入校验测试
```

## 日常校验循环

```bash
make fmt        # 全仓库执行 gofmt
make vet        # 执行 go vet ./...
make verify     # 强校验 gofmt 干净与 go vet 通过
make build      # 构建 bin/kpctl 与 bin/kp-apiserver
make test       # 运行单元测试与架构边界测试
make lint       # 运行 golangci-lint（含 depguard 边界检查）
helm dependency build charts/kp-cluster && helm lint charts/kp-cluster && helm template kp charts/kp-cluster >/dev/null
```

## 核心开发约定

- **命名空间规范 REST 路由**：规范路由采用 `/v1/namespaces/{namespace}/{collection}`，保留 3 段及以上 `/v1/workspaces/{workspace}/*` 兼容别名映射至命名空间处理逻辑，并实施 fail-closed 的 `identity.Principal.AllowsNamespace(ns)` 鉴权。
- **严禁暴露 Secret 与 RBAC**：动态发现显式跳过核心资源 `secrets`、`nodes` 及 RBAC（`rbac.authorization.k8s.io`）、准入 Webhook 和证书 API；`charts/kp-cluster` 中的 `ClusterRole` 规则严禁包含 `secrets` 或 `rbac.authorization.k8s.io`。
- **裸 `Pod` 写入保护**：默认拒绝直接创建、Patch 或 Apply 裸 `Pod`（返回 `403`），除非显式开启 `--allow-raw-pods=true`（Chart 中 `api.allowRawPods: true`）。Pod 删除、`:logs` 与 `:exec` 始终开放用于排障。
- **Agent 机器模式（`KP_AGENT=1`）**：设置后 `kpctl` 自动禁用交互提示与 ANSI 色彩，默认输出 `-o json`，并以 `{"code","message","hint","retryable"}` 结构化 JSON 返回错误。

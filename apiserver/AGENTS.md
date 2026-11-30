# apiserver — 无状态单集群编排 REST 服务与 Inspector 宿主

`kp-apiserver` 是部署于 Kubernetes 集群内的无状态单集群 REST API 网关（`charts/kubeport`），零外部数据库依赖、零编译期算子 SDK 依赖：

1. **产品领域编排 + 动态能力自检**：基于 `pkg/domain/compiler`、SharedInformer 缓存（`apiserver/cache`）、分权 Server-Side Apply（`apiserver/ssa`）与 Lease 自愈协调器（`apiserver/reconciler`），提供 `/v1/capabilities` 与端到端组合领域 API（`workspaces`、`instancetypes`、`ssh-keys`、`volumes`、`devboxes`、`imagebuilds`、`models`、`traintasks`、`traintaskgroups`、`benchmarks`、`inferenceservices`、`usage` 与 `:diagnose`）。
2. **Fail-Closed AuthN / 命名空间 AuthZ / 可选 Impersonation**：支持静态 API Key（`--keys-file`）、可信 JWKS Bearer JWT（`--trusted-jwks-url` / `--trusted-jwt-issuer`）、可选 K8s User Impersonation（`--enable-impersonation`）或 `--allow-anonymous`，严格校验目标命名空间权限与存在性；`/v1/raw/...` 仅对集群管理员开放。
3. **动态 CRD 发现与内嵌 OpenAPI 3.1 Inspector**：以 30 秒 TTL + 按需刷新发现非 Secret/非 RBAC CRD 与 OpenAPI v3 Schema，在 `/v1/openapi.json` 同时呈现 Domain API 与 Raw (Admin) 规范，并在 `/` 与 `/docs` 托管零构建 Web Inspector（可通过 `--enable-console=false` 关闭）。

## 包导入边界

`apiserver/` 仅允许导入 `pkg/`（**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`），由 `depguard` 与 `test/boundary` 强制保障。

## 核心包与文件职责

```
api/                 统一 HTTP 响应、错误码枚举与动态 OpenAPI 3.1 构建器（含 Domain Component Schemas）
auth/                静态 Bearer API Key、可信 JWKS JWT 校验与 K8s User Impersonation 客户端构造
cache/               SharedInformer 实时缓存、/v1/capabilities 模块探针与 N 跳 ownerReferences Pod 图谱
ssa/                 分权 fieldManager SSA 执行器、注解态跨副本 Idempotency-Key、级联安全删除
reconciler/          Lease 选主定时后台自愈（如 FileServer 挂载同步修正）
handlers/            产品领域 REST 处理器（Workspaces、InstanceTypes、Volumes、DevBoxes、Images、Models、Train、Infer、Usage、Diagnose）
raw/                 /v1/raw/... 管理员透传、多文档 YAML/JSON Server-Side Apply（含 --allow-raw-pods 防护）
sts/                 Ed25519 STS JWT 签发/验签与 JWKS 公钥服务
server/              chi HTTP 路由器、安全头/访问日志中间件与内嵌 inspector.html
apiserver.go         服务装配、缓存与 Reconciler 生命周期管理、优雅停机
discovery.go         30 秒 TTL + 按需刷新机制的 CRD 与 OpenAPI v3 目录构建器
namespace_scope.go   Fail-Closed Principal 命名空间权限校验、存在性检查与 Impersonation 解析
kindapi.go           Kubernetes API 错误到统一 *api.Error 映射（FromAPI）
stream.go            Pod 日志流（通用 N 跳 ownerReferences + 标签 Pod 解析）
exec.go              非交互式容器命令执行（:exec）
authverify.go        GET|POST /v1/auth/verify 边缘网关前向鉴权端点
v1.go                /v1/capabilities、/v1/sts/token 与 /.well-known/jwks.json
http_table.go        构建并传递给 server/ 的 REST 路由映射表
routes.go / queries.go / remote.go  /v1/whoami、概览查询与多集群头校验工具
```

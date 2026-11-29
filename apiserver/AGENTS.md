# apiserver — 无状态单集群 REST API 服务与 Inspector 宿主

`kp-apiserver` 是部署于 Kubernetes 集群内的无状态单集群 REST API 网关（`charts/kp-cluster`），不依赖外部数据库、不内嵌算子逻辑，也无任何编译期 CRD 包依赖：

1. **动态 CRD 与 OpenAPI v3 发现**：以 30 秒 TTL 缓存结合未知资源按需刷新策略，发现集群核心资源（`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim` 及只读 `Event`）和已安装的非 Secret/非 RBAC CRD，实时合成 `/v1/kinds` 与 `/v1/openapi.json`。
2. **Fail-Closed AuthN 与命名空间 AuthZ**：使用静态 API Key（`--keys-file`）、可信 JWKS Bearer JWT（`--trusted-jwks-url` / `--trusted-jwt-issuer`）或显式 `--allow-anonymous` 进行认证，依据 `identity.Principal.AllowedNamespaces()` 严格限制访问范围并校验目标命名空间存在。
3. **内嵌零构建 Inspector**：在 `/` 与 `/docs` 直接托管单文件 Cluster & OpenAPI 3.1 Inspector（可通过 `--enable-console=false` 关闭）。

## 包导入边界

`apiserver/` 仅允许导入 `pkg/`（**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`），由 `depguard` 与 `test/boundary` 强制保障。

## 核心文件职责

```
apiserver.go         服务初始化装配、Discovery/Dynamic 客户端构造与优雅停机
discovery.go         30 秒 TTL + 按需刷新机制的 CRD 与 OpenAPI v3 目录构建器
namespace_scope.go   Fail-Closed Principal 命名空间权限校验与存在性检查
kindapi.go           动态 CRUD、标签选择器及 :suspend / :unsuspend / :scale 动作端点
apply.go             多文档 YAML/JSON Server-Side Apply（含 --allow-raw-pods 防护）
stream.go            Pod 日志流（通用 2 跳 ownerReferences + 标签 Pod 解析）
exec.go              非交互式容器命令执行（:exec）
authverify.go        GET|POST /v1/auth/verify 边缘网关前向鉴权端点
v1.go                /v1/sts/token、/.well-known/jwks.json 与 Idempotency-Key 缓存
http_table.go        构建并传递给 server/ 的 REST 路由映射表
queries.go           集群级与命名空间级概览投影查询
api/                 统一 HTTP 响应结构、错误映射与动态 OpenAPI 3.1 生成器
auth/                静态 Bearer API Key 与可信 JWKS JWT 校验实现
sts/                 Ed25519 STS JWT 签发/验签与 JWKS 公钥服务
server/              chi HTTP 路由器、中间件链与内嵌 inspector.html
```

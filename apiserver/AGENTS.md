# apiserver — 纯无状态管理、鉴权、排障与白名单 CRD 聚合网关

`kp-apiserver` 为零外部数据库、零业务逻辑、零编译期算子依赖的单集群 Kubernetes 管理与聚合 REST 网关（详述见 [`docs/architecture.md`](../docs/architecture.md) 与 [`docs/security.md`](../docs/security.md)）。

## 包导入与职责边界

`apiserver/` 仅允许导入 `pkg/`（**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`），由 `depguard` 与 `test/boundary` 强制保障：

- 不包含后台 Reconciler、Lease 选主、分权 SSA 或领域写翻译层；所有业务 CRUD 通过默认开启的白名单透传 `/v1/k8s/...`（`k8sproxy/`）直接操作原生 CRD 与 PVC，永不暴露 `secrets`/`pods`/`nodes`/`namespaces`/RBAC。
- CRD Discovery 仅用于 `/v1/capabilities` 与缓存订阅（不做 OpenAPI v3 抓取）；OpenAPI 3.1 文档完全由 `apiserver/api` 与 `pkg/domain/v1` 静态生成。

## 核心包与文件职责

```
api/                 统一 HTTP 响应、错误码枚举、请求辅助函数与静态 OpenAPI 3.1 构建器
auth/                静态 Bearer API Key、可信 JWKS JWT 校验与 K8s User Impersonation 客户端构造
cache/               SharedInformer 只读缓存、/v1/capabilities 模块探针（11 个子项目）与 8 跳 ownerReferences Pod 图谱
handlers/            只读管理处理器（InstanceTypes、StorageClasses、Usage）、8 跳排障（Workloads :logs/:exec/:diagnose）与 Volumes（:file-session/:diagnose）
sts/                 Ed25519 STS JWT 签发/验签与 JWKS 公钥服务
k8sproxy/            默认开启的原生 Kubernetes 白名单零翻译透传（规则表、路径解析、POST 创建审计注解）
server/              chi HTTP 路由器、安全头/访问日志中间件与内嵌 inspector.html
apiserver.go         服务装配、只读缓存生命周期管理与优雅停机
discovery.go         30 秒 TTL + 按需刷新的算子 CRD 能力探测
namespace_scope.go   Fail-Closed Principal 命名空间权限校验、存在性检查与 Impersonation 解析
kindapi.go           Kubernetes API 错误到统一 *api.Error 映射（FromAPI）
stream.go            Pod 日志流（8 跳 ownerReferences + 标签 Pod 解析）
exec.go              非交互式容器命令执行（:exec）
authverify.go        GET|POST /v1/auth/verify 边缘网关前向鉴权端点
v1.go                /v1/capabilities、/v1/sts/token 与 /.well-known/jwks.json
http_table.go        构建并传递给 server/ 的 REST 路由映射表
routes.go / queries.go / remote.go  /v1/whoami、概览查询与多集群头校验工具
```

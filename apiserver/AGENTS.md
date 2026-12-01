# apiserver — 无状态单集群编排 REST 服务与 Inspector 宿主

`kp-apiserver` 为零外部数据库、零编译期算子依赖的 Kubernetes 领域编排 REST 网关（详述见 [`docs/architecture.md`](../docs/architecture.md) 与 [`docs/security.md`](../docs/security.md)）。

## 包导入边界

`apiserver/` 仅允许导入 `pkg/`（**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`），由 `depguard` 与 `test/boundary` 强制保障；网关默认不提供 `/v1/raw/...`、`/v1/apply`、`/v1/kinds`、`/v1/schema` 或通用集合路由，CRD Discovery 仅用于 `/v1/capabilities`（不做 OpenAPI v3 抓取）。唯一例外是默认关闭的 `k8sproxy/`：`--enable-k8s-proxy` 时按显式 GVR/动词表透传 `/v1/k8s/...`，永不暴露 secrets/pods/nodes/RBAC/namespaces，且不做字段翻译。

## 核心包与文件职责

```
api/                 统一 HTTP 响应、错误码枚举、请求辅助函数与静态 Domain OpenAPI 3.1 构建器
auth/                静态 Bearer API Key、可信 JWKS JWT 校验与 K8s User Impersonation 客户端构造
cache/               SharedInformer 实时缓存、/v1/capabilities 模块探针与 8 跳 ownerReferences Pod 图谱
ssa/                 分权 fieldManager SSA 执行器、注解态跨副本 Idempotency-Key、级联安全删除
reconciler/          Lease 选主定时后台自愈（FileServer 单例、DevBox 路由、ImagePrewarm）
deprecation/         领域写端点的 Deprecation/Sunset/Warning 标记、写入审计日志与 /metrics、/v1/deprecations 导出
handlers/            产品领域 REST 处理器（Workspaces、InstanceTypes、Volumes、DevBoxes、Images、Models、Train、Infer、Usage、Diagnose）
sts/                 Ed25519 STS JWT 签发/验签与 JWKS 公钥服务
k8sproxy/            可选的原生 Kubernetes 白名单透传（规则表、路径解析、审计注解）
server/              chi HTTP 路由器、安全头/访问日志中间件与内嵌 inspector.html
apiserver.go         服务装配、缓存与 Reconciler 生命周期管理、优雅停机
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

## 弃用与写入审计

`deprecation/` 是领域写端点迁移到原生 CRD 的观测层（thin gateway 方案 D4=A）：

- **标记**：命中的领域写请求返回 `Deprecation: true` 与 `Warning: 299`，`--deprecation-sunset` 配置后才加 `Sunset`（默认不加，日期即对客户的承诺）。只读族、永久写族 `workspaces`/`volumes`（决策 D5：护栏暂无原生归宿，透传对二者只读）与 `:exec`/`:logs`/`:diagnose`/`volumes:file-session` 等永久动作**不得**纳入。
- **计数与审计**：`/metrics` 与 `/v1/deprecations` 的计数是进程内的，重启归零；两周零流量门槛只能依据 `event=deprecated_write` 结构化日志审计，新增写端点时必须先在此包登记族与替代物。

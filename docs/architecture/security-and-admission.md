# 安全与鉴权模型

`kp-apiserver` 默认采用纵深防御与 fail-closed 安全策略：

1. **身份认证（`apiserver/auth`）**：
   - 未显式提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时，服务端拒绝启动。
   - 自动将令牌中的 `namespaces`（或兼容字段 `workspaces`）作用域声明解析挂载至 `identity.Principal`。
2. **Fail-Closed 命名空间授权（`apiserver/namespace_scope.go`）**：
   - 当 `Principal` 携带显式命名空间受限集合（包括空集合 `[]`）时，任何跨命名空间访问一律返回 `403`。
   - 集群级写操作与集群范围全量列表查询仅对未受限（`*` / nil）的 `Principal` 放行。
   - 所有命名空间级写入前，强制校验目标 Kubernetes `Namespace` 真实存在。
3. **敏感资源隔离排除（`apiserver/discovery.go` & `charts/kp-cluster`）**：
   - 核心 v1 允许列表严格限定为 `{Namespace, Pod, Service, PersistentVolumeClaim, Event}`（其中 `Event` 仅允许只读）。
   - 动态发现自动跳过 `rbac.authorization.k8s.io`、`admissionregistration.k8s.io`、`authentication.k8s.io`、`authorization.k8s.io`、`certificates.k8s.io`、`coordination.k8s.io` 与 `apiregistration.k8s.io`。
   - Helm `ClusterRole` 模板严禁授予 `secrets` 或 `rbac.authorization.k8s.io` 权限。
4. **裸 `Pod` 变更保护（`--allow-raw-pods`）**：
   - 默认（`--allow-raw-pods=false`）拒绝直接通过 API 创建、Patch 或 Apply 裸 `Pod`，要求工作负载经由更高层级的 CRD 提交；同时保留 `Pod` 删除、`:logs` 与 `:exec` 用于排障。

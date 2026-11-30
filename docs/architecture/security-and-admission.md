# 安全与鉴权模型

`kp-apiserver` 默认采用纵深防御与 fail-closed 安全策略：

1. **身份认证（`apiserver/auth`）**：
   - 未显式提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时，服务端拒绝启动。
   - 自动将令牌中的 `namespaces`（兼容 `workspaces`）作用域声明挂载至 `identity.Principal`。
2. **Fail-Closed 命名空间 AuthZ 与集群标识校验**：
   - 当 `Principal` 携带显式命名空间受限集合（包括空集合 `[]`）时，任何跨命名空间访问一律返回 `403`。
   - 集群级写操作与未限定命名空间的全量列表查询仅对 `Principal.IsClusterAdmin()`（`*`）放行。
   - 若请求通过 `?cluster=` 或 `X-Kubeport-Cluster` 声明目标集群且与本网关 `--cluster-name` 不一致，请求立即被拒绝，防止误操作跨集群。
   - 命名空间写入与领域查询前强制校验目标 `Namespace` 真实存在且未处于禁用状态。
3. **可选 Kubernetes User Impersonation（`--enable-impersonation`）**：
   - 开启后，`kp-apiserver` 为受限命名空间调用注入 `Impersonate-User` / `Impersonate-Group`（如 `kubeport:tenant`），并配合 [`charts/kubeport/templates/tenant-rbac.yaml`](../../charts/kubeport/templates/tenant-rbac.yaml) 创建的 `kubeport:namespace-member` `ClusterRole` 由 Kubernetes API Server 实施 RBAC 二次兜底隔离。
4. **领域路由与管理员 `/v1/raw/...` 安全边界**：
   - 常规业务操作均经由 `/v1/namespaces/{namespace}/...` 强校验领域编译器；`/v1/raw/...` 原始 CRD 透传及多文档 Apply 接口**仅对集群管理员放行**，受限租户调用一律返回 `403 FORBIDDEN_RAW_ACCESS`。
   - 受控跨命名空间引用（如 `ModelCache` 引用的共享 `ModelArtifact`）由服务端校验并解析，同时在执行写入前拦截 `Secret`、`Node` 及平台特权字段。
5. **敏感资源隔离排除（`apiserver/discovery.go` & `charts/kubeport`）**：
   - 核心 v1 允许列表严格限定为 `{Namespace, Pod, Service, PersistentVolumeClaim, Event}`（`Event` 仅允许只读）。
   - 动态发现自动跳过 `rbac.authorization.k8s.io`、`admissionregistration.k8s.io`、`authentication.k8s.io`、`authorization.k8s.io`、`certificates.k8s.io`、`coordination.k8s.io` 与 `apiregistration.k8s.io`。
   - Helm `ClusterRole` 模板严禁授予 `secrets` 或 `rbac.authorization.k8s.io` 权限。
6. **裸 `Pod` 变更保护（`--allow-raw-pods`）与幂等冲突校验**：
   - 默认（`--allow-raw-pods=false`）拒绝直接通过 API 创建、Patch 或 Apply 裸 `Pod`，要求工作负载经由更高层级的领域资源或 CRD 提交；同时保留 `Pod` 删除、`:logs`、`:exec` 与 `:diagnose` 用于排障。
   - 写入携带 `Idempotency-Key` 时比对持久化在目标对象 annotation 中的 SHA-256 请求体指纹，若 Key 相同但参数篡改则返回 `409 IDEMPOTENCY_CONFLICT`。

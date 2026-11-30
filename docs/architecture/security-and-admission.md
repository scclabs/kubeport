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
   - 开启后，`kp-apiserver` 为受限命名空间调用注入 `Impersonate-User: kubeport:{user}` 与 `Impersonate-Group: kubeport:ns:{namespace}`，并配合 [`charts/kubeport/templates/tenant-rbac.yaml`](../../charts/kubeport/templates/tenant-rbac.yaml) 创建的 `kubeport:namespace-member` `ClusterRole` 由 Kubernetes API Server 实施 RBAC 二次兜底隔离。集群管理员身份不注入 Impersonation。
4. **纯 Domain 路由边界**：
   - 所有业务操作均经由 `/v1/namespaces/{namespace}/...` 强类型领域编译器与处理器；网关不注册 `/v1/raw/...`、`/v1/apply`、`/v1/kinds`、`/v1/schema` 或通用集合路由，未知路径一律返回结构化 `404 NOT_FOUND`，集群管理员也不能绕过领域校验。
   - 受控跨命名空间引用（如 `ModelCache` 引用的共享 `ModelArtifact`）由服务端校验并解析，同时在执行写入前拦截 `Secret`、`Node` 及平台特权字段。
5. **敏感资源隔离排除（`apiserver/discovery.go`、`apiserver/cache` & `charts/kubeport`）**：
   - CRD 能力探测不纳入核心 v1 Group；缓存只订阅固定的核心资源集合（`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim`、`Event`、`Node`、`ConfigMap` 与工作负载中间层），`Secret` 不在任何发现或缓存允许列表中。
   - 动态发现自动跳过 `rbac.authorization.k8s.io`、`admissionregistration.k8s.io`、`authentication.k8s.io`、`authorization.k8s.io`、`certificates.k8s.io`、`coordination.k8s.io`、`apiextensions.k8s.io`、`apiregistration.k8s.io`、`storage.k8s.io`、`scheduling.k8s.io`、`policy`、`node.k8s.io`、`events.k8s.io`、`discovery.k8s.io` 与 `flowcontrol.apiserver.k8s.io`。
   - Helm `ClusterRole` 按领域写资源白名单与只读下游 API Group 授权，严禁授予 `secrets` 或 `rbac.authorization.k8s.io` 权限。
6. **无裸 `Pod` 路由与幂等冲突校验**：
   - 网关不提供任何创建、Patch 或删除裸 `Pod` 的路径；排障统一通过领域工作负载的 `:logs`、`:exec` 与 `:diagnose`，并支持 `?pod=`/`?rank=`/`?replica=` 定位具体 Pod。
   - 写入携带 `Idempotency-Key` 时比对持久化在目标对象 annotation 中的 SHA-256 请求体指纹，若 Key 相同但参数篡改则返回 `409 IDEMPOTENCY_CONFLICT`。

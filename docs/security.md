# 安全与鉴权模型

`kp-apiserver` 默认采用纵深防御与 fail-closed 安全策略：

1. **Fail-Closed 身份认证（`apiserver/auth`）**：
   - 未显式提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时拒绝启动；JWT 校验配合 `--trusted-jwt-issuer` 校验 `iss` 声明。
   - 自动将令牌中的 `namespaces`（兼容 `workspaces`）作用域声明绑定至 `identity.Principal`。
2. **命名空间 AuthZ 与集群防呆**：
   - 当 `Principal` 携带受限命名空间集合（含空集合 `[]`）时，任何跨命名空间访问一律返回 `403`。
   - 集群级写操作与未限定命名空间的全量列表查询仅对 `Principal.IsClusterAdmin()`（`*`）放行。
   - 若 `?cluster=` 或 `X-Kubeport-Cluster` 与网关 `--cluster-name` 不符，请求立即被拒绝，防止误操作跨集群。
   - 命名空间写入与领域查询前强制校验目标 `Namespace` 真实存在且未处于禁用状态。
3. **可选 Kubernetes User Impersonation（`--enable-impersonation`）**：
   - 开启后为受限命名空间调用注入 `Impersonate-User: kubeport:{user}` 与 `Impersonate-Group: kubeport:ns:{namespace}`，配合 [`charts/kubeport/templates/tenant-rbac.yaml`](../charts/kubeport/templates/tenant-rbac.yaml) 创建的 `kubeport:namespace-member` `ClusterRole` 实施 Kubernetes RBAC 二次隔离（集群管理员不注入）。
4. **受控领域边界与无裸 `Pod` 写入**：
   - 受控跨命名空间引用（如 `ModelCache` 引用共享 `ModelArtifact`）由服务端显式校验，写入前拦截 `Secret`、`Node` 及平台特权字段。
   - 网关只通过领域工作负载的 `:logs`、`:exec` 与 `:diagnose` 暴露容器排障入口（支持 `?pod=`/`?rank=`/`?replica=`），不提供裸 `Pod` 写操作路由。
5. **敏感资源与 RBAC 隔离**：
   - 能力探测跳过核心 v1 Group 及 `rbac.authorization.k8s.io`、`admissionregistration.k8s.io`、`authentication.k8s.io`、`authorization.k8s.io`、`certificates.k8s.io`、`coordination.k8s.io`、`apiextensions.k8s.io`、`apiregistration.k8s.io`、`storage.k8s.io`、`scheduling.k8s.io`、`policy`、`node.k8s.io`、`events.k8s.io`、`discovery.k8s.io`、`flowcontrol.apiserver.k8s.io`。
   - 存储目录是唯一的例外读取：缓存以只读 `get/list/watch` 订阅 `storage.k8s.io/v1` `StorageClass`，但对外只投影名称、供给器、访问模式、扩容能力、绑定/回收策略与白名单注解，**永不返回 `StorageClass.parameters`**（其中可能含凭据与后端拓扑）。
   - 缓存只订阅固定非敏感核心资源与工作负载中间层；Helm `ClusterRole` 严禁授予 `secrets` 或 `rbac.authorization.k8s.io` 权限，写权限严格限定于领域资源白名单。
6. **可选原生 Kubernetes 白名单透传（`--enable-k8s-proxy`，默认关闭）**：
   - 只在内部平台无法直连 `kube-apiserver` 时启用；路径为 `/v1/k8s/...`，不做字段翻译。
   - 仅转发 `apiserver/k8sproxy` 中显式登记的 GVR/动词；`secrets`、`pods`、`nodes`、`namespaces` 与 RBAC/准入/证书 API 永不登记，`status` 只读，`exec`/`logs`/`scale` 等子资源不暴露。
   - 复用 Domain API 的 `Principal` 命名空间隔离：命名空间级资源必须显式携带 namespace，集群级资源仅 `IsClusterAdmin()` 可访问；开启 Impersonation 时同步注入 `Impersonate-User`/`Impersonate-Group`。
   - 写请求注入 `kubeport.scclabs.dev/created-by` 审计注解，并校验 body 中 `metadata.name`/`metadata.namespace` 与路径一致。
   - `test/boundary` 强制每个 `contracts/crds` 中的 CRD 在透传表中显式归类，防止新增算子 CRD 被静默暴露。

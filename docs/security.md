# 安全与鉴权模型

`kp-apiserver` 采用纵深防御、最小权限与 fail-closed 安全策略：

1. **Fail-Closed 身份认证（`apiserver/auth`）**：
   - 未显式提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时拒绝启动；JWT 校验配合 `--trusted-jwt-issuer` 校验 `iss` 声明。
   - 每个凭据都必须显式声明非空 `namespaces`：`["*"]`（且只能单独出现）即集群管理员，其余为限定命名空间。不存在“缺省即超管”：`keys.yaml` 缺少或写空 `namespaces` 直接拒绝加载，JWT 缺少该声明直接 `401`。
   - `keys.yaml` 严格解析：拼错字段（如 `namespace:`、`expireAt:`）、旧字段 `workspaces`、缺少 `user`、重复 `hash` 均导致加载失败，避免 Key 被静默放大权限或永不过期。
   - 委派 JWT 默认**不能**携带 `namespaces: ["*"]` 获得超管，需显式开启 `--trusted-jwt-allow-admin`（`api.trustedJwtAllowAdmin`）；超管优先只用静态 API Key。
   - 静态 Key 支持 `expiresAt` 到期失效，`--keys-file` 每 `--keys-reload-interval`（默认 5s）热加载，解析失败保留旧 Key 集合。
2. **命名空间 AuthZ 与集群防呆**：
   - 当 `Principal` 携带受限命名空间集合（含空集合 `[]`）时，任何跨命名空间访问一律返回 `403`。
   - 集群级资源操作与未限定命名空间的全量查询仅对 `Principal.IsClusterAdmin()`（`*`）放行。
   - `excludeNamespaces`（精确名或 `前缀*`）优先于 `namespaces`：命中的命名空间与同名集群级对象（如 `Workspace ext-acme`）一律 `403`，跨命名空间/集群级列表与 Watch 逐条剔除，详见 [外部公司接入](./external-access.md)。
   - 非集群管理员访问 `GET /v1/overview` 必须携带 `?namespace=`，且响应不含全集群命名空间总数；带命名空间的概览返回该命名空间所属 `Workspace` 的只读 `spec`/`status`（配额、资源池、队列），租户无需读取集群级 `workspaces`。
   - 命名空间级 `InstanceType` 目录按所属 `Workspace.spec.resourcePools` 裁剪：只展示白名单资源池的名称，`schedulableCount` 只统计这些池的节点。
   - 若 `?cluster=` 或 `X-Kubeport-Cluster` 与网关 `--cluster-name` 不符，请求立即返回 `404`，防止误操作跨集群。
   - 命名空间管理与排障请求前强制校验目标 `Namespace` 真实存在且未处于禁用状态。
3. **可选 Kubernetes User Impersonation（`--enable-impersonation`）**：
   - 开启后为受限命名空间调用注入 `Impersonate-User: kubeport:{user}` 与 `Impersonate-Group: kubeport:ns:{namespace}`，配合 [`charts/kubeport/templates/tenant-rbac.yaml`](../charts/kubeport/templates/tenant-rbac.yaml) 创建的 `kubeport:namespace-member` `ClusterRole` 实施 Kubernetes RBAC 二次隔离（集群管理员不注入）。
   - `kubeport:namespace-member` 与 `contracts/policy.go` 逐资源一一对应（无通配符）：租户可写的命名空间级资源授予读写，`AdminWriteOnly` 与只读资源仅授予读，集群级资源不授予；`test/boundary` 强制两者一致。对外开放时建议开启，网关鉴权代码出错时仍由 kube-apiserver RBAC 兜底。
4. **白名单零翻译 REST 聚合与透传（`/v1/[namespaces/{ns}/]{plural}` 与 `/v1/k8s/...`，默认开启）**：
   - 仅转发 `apiserver/k8sproxy` 中显式登记的 GVR 与动词，不做字段翻译。
   - `secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 与 RBAC/准入/证书 API 永不登记；`status` 子资源严格只读，`exec`/`logs`/`scale` 等原生子资源不暴露。
   - 计量资源（`resourcemeters`、`resourceusages`）严格只读；集群级平台资源（`workspaces`、`instancetypes`、`resourcepools`、`clusterdatasets`、`clusterdatasetpools`、`imageprewarms`、`sshgatewayclasses`）仅 `IsClusterAdmin()` 可读写，`sshgateways`、`fileservers`、`tokenratelimitpolicies` 仅 `IsClusterAdmin()` 可写（租户命名空间内只读）；命名空间级读写必须显式携带 namespace 并通过 `Principal.AllowsNamespace` 与 Namespace 存在性校验，跨命名空间列表/Watch（`GET /v1/{plural}`）仅 `IsClusterAdmin()` 放行。
   - 写请求校验 body 中 `metadata.name`/`metadata.namespace` 与 URL 路径一致；仅 `POST` 创建时写入 `kubeport.scclabs.dev/created-by` 审计注解，`PUT`/`PATCH` 严禁覆写原创建者。
   - `test/boundary` 强制 `contracts/crds/` 中的每个 CRD 在透传表与自动生成的 OpenAPI 3.1 中显式归类且读写分类一致，防止新增算子 CRD 被静默暴露。
5. **无裸 `Pod` 写入与受控排障**：
   - 网关不存在创建、Patch 或删除裸 `Pod` 的路径；排障统一走工作负载 `:logs`、`:exec`、`:diagnose`（支持 `?pod=`/`?rank=`/`?replica=`）。
6. **最小权限 RBAC 与敏感资源隔离**：
   - 能力探测跳过核心 v1 Group 及 `rbac.authorization.k8s.io`、`admissionregistration.k8s.io`、`authentication.k8s.io`、`authorization.k8s.io`、`certificates.k8s.io`、`coordination.k8s.io`、`apiextensions.k8s.io`、`apiregistration.k8s.io`、`storage.k8s.io`、`scheduling.k8s.io`、`policy`、`node.k8s.io`、`events.k8s.io`、`discovery.k8s.io`、`flowcontrol.apiserver.k8s.io`。
   - 存储目录以只读订阅 `storage.k8s.io/v1` `StorageClass`，对外**永不返回 `StorageClass.parameters`**。
   - Helm `ClusterRole` 严禁授予 `secrets`、`rbac.authorization.k8s.io` 或 `leases` 权限（由 `test/boundary` 强制校验）；关闭 `api.k8sProxy.enabled=false` 时自动回收所有 CRD/PVC 写权限，仅保留 `fileservers` 心跳 `patch` 与 `pods/exec`。
7. **按调用方限流与审计**：
   - 每个 `Principal` 独立内存令牌桶（`--caller-qps`/`--caller-burst`）与并发 watch/logs/exec 流上限（`--caller-max-streams`），Key 级 `rateLimit` 优先；超限返回 `429`。
   - 写操作、`:exec`、STS 签发与 `401`/`403`/`429` 拒绝以 `Info` 级 `apiserver: audit` 日志留痕。

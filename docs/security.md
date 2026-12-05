# 认证、安全隔离与平台接入

## 1. 安全机制

1. **Fail-Closed 认证**（`apiserver/auth`）：未提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时拒绝启动。每个凭据必须显式声明非空 `namespaces`：`["*"]`（只能单独出现）即集群管理员，其余为限定命名空间；缺失或为空直接拒绝加载。委派 JWT 在无 `namespaces` 声明时可按 IdP 组映射（`--oidc-namespace-prefix`）或由 `--oidc-admin-group` 显式授予超管，映射结果为空同样拒绝。`keys.yaml` 严格解析，拼错字段（`namespace:`、`workspace:`）、缺 `user`、重复 `hash` 均导致加载失败；解析失败时热加载保留旧 Key 集合。静态 Key 支持 `expiresAt`。
2. **命名空间 AuthZ**：受限 Principal 的任何跨命名空间访问返回 `403`；集群级资源与跨命名空间列表/Watch 仅 `IsClusterAdmin()` 放行；非管理员访问 `GET /v1/overview` 必须带 `?namespace=`，且不返回全集群命名空间总数；`?cluster=` 不匹配立即 `404`。
3. **可选 Kubernetes Impersonation**：开启后注入 `Impersonate-User: kubeport:{user}` 与 `Impersonate-Group: kubeport:ns:{namespace}`，配合 `tenant-rbac.yaml` 中的 `kubeport:namespace-member` `ClusterRole` 做二次 RBAC 隔离（集群管理员不注入）；空间管理员额外加入 `kubeport:ns-admin:{namespace}`，由 `tenant-rbac-admin.yaml` 的 `kubeport:namespace-admin` 授予本空间治理对象（`fileservers`、`sshgateways`、`tokenratelimitpolicies`、`namespaceregistries`、`namespaceobservabilities`）写权限。两个 `ClusterRole` 均与 `contracts/policy.go` 逐资源一一对应，由 `test/boundary` 强制校验。
4. **白名单透传**：仅转发显式登记的 GVR 与动词；`secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 及全部 RBAC/准入/证书 API 永不登记；`status` 子资源只读，`exec`/`logs`/`scale` 等原生子资源不暴露。
5. **无裸 Pod 写入**：网关不存在创建、Patch 或删除裸 `Pod` 的路径；排障统一走工作负载的 `:logs`/`:exec`/`:diagnose`（支持 `?pod=`/`?rank=`/`?replica=`）。
6. **敏感资源隔离**：能力探测跳过核心 v1 Group 与 RBAC/准入/认证/证书/协调/扩展等管理 API；`StorageClass.parameters` 永不返回；Helm `ClusterRole` 严禁 `secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`。
7. **限流与审计**：每个 Principal 独立令牌桶（`--caller-qps`/`--caller-burst`）与并发流上限（`--caller-max-streams`），超限 `429`（`CLUSTER_BUSY`、`retryable: true`）；写操作、`:exec`、STS 签发、密码登录与 `401`/`403`/`429` 拒绝以 `Info` 级 `apiserver: audit` 日志留痕（`caller`、`method`、`path`、`namespace`、`status`、`requestId`）。需要缓冲的 JSON 响应上限 64 MiB，超出 `502` 并提示用 `?limit=&continue=` 分页。

---

## 2. 三档角色与用户管理

唯一隔离与配额单元是 `Workspace`（或原生 `Namespace` 配合模块化 CRD）；不引入租户 CRD、不强制命名前缀、不加外部数据库。

| 角色 | `keys.yaml` | 边界 |
| --- | --- | --- |
| 集群管理员 `cluster-admin` | `namespaces: ["*"]` | 管理 `Workspace`、`ResourcePool`、`InstanceType`、`NamespaceNetwork`/`NamespaceQuota`/`NamespaceAccess`、跨命名空间列表/Watch，以及 `/v1/admin/users` 用户注册表 |
| 空间管理员 `workspace-admin` | `namespaces: ["acme"]`（可多空间或 `acme-*` 前缀） | 所属空间内全部读写，含本空间治理与自助对象（`fileservers`、`tokenratelimitpolicies`、`sshgateways`、`namespaceregistries`、`namespaceobservabilities`）；无集群级资源与用户管理 |
| 空间成员 `workspace-member` | `namespaces: ["acme"]` + 可选 `rateLimit`/`expiresAt` | 所属空间内普通工作负载、存储、回收站（`trashedvolumes`）与排障；本空间治理对象只读 |

省略 `role` 时按 `namespaces` 推导（`["*"]` → `cluster-admin`，其余 → `workspace-member`），既有 `keys.yaml` 无需改动。

### 控制台用户管理与密码登录

- 集群管理员在控制台「管理 → 用户管理」创建用户、设置初始密码、下发一次性 API Key、轮换密钥或删除；对应 API 为 `GET/POST /v1/admin/users`、`PATCH/DELETE /v1/admin/users/{user}`、`POST /v1/admin/users/{user}/rotate`（仅 `cluster-admin` 可调用）。
- 数据保存在 `<release>-kp-users` ConfigMap 的 `keys.yaml` 键中（API Key 只存 SHA-256，密码只存 PBKDF2-HMAC-SHA256 加盐哈希，绝无明文）。
- 密码登录（`POST /v1/auth/login`）成功后由网关签发 Ed25519 会话令牌（`aud=kubeport-console`，默认 12h，`api.sessionTtl` 可调，上限 24h），令牌内置当前密码哈希指纹，改密、删除或到期即刻失效；登录失败按 `远端IP|用户` 限流（每分钟 10 次触发 `429`）。
- `kp-apiserver` 通过 Kubernetes Watch 实时同步该 ConfigMap（并保留 10s 周期兜底轮询），多副本之间与 `kubectl edit` 均可即时生效；登录前亦主动刷新，避免跨副本延迟；引导用的 `--keys-file` 始终叠加生效，注册表损坏或不可写也不会锁死管理员；禁止删除自己当前使用的凭据。

---

## 3. 内外部平台接入

### 外部客户（`acme`）权限边界

**可访问**：
- 本空间工作负载、数据卷与回收站读写：`/v1/namespaces/acme/{devboxes,devboxcommits,devboxoperations,imagebuilds,traintasks,traintaskgroups,benchmarksuites,inferenceservices,lorabindings,modelroutes,rolloutchannels,sshroutes,persistentvolumeclaims,trashedvolumes}`（及 `/v1/k8s/...` 别名）。
- 本空间排障、WebDAV 会话与 STS：`:diagnose`、`:logs`、`:exec`、`POST /v1/namespaces/acme/volumes:file-session`、`POST /v1/sts/token?namespace=acme`。
- 本空间只读：`GET /v1/namespaces/acme/overview`、`instancetypes`、`storageclasses`、`usage`，以及 `fileservers`、`tokenratelimitpolicies`、`sshgateways`、`namespaceregistries`、`namespaceobservabilities`、`resourceusages`。
- 公共元数据：`GET /v1/whoami`、`/v1/capabilities`、`/v1/openapi.json`、`/v1/version`。

**禁止（`403`）**：集群级资源读写（`/v1/workspaces`、`/v1/resourcepools`、`/v1/instancetypes` 写、`/v1/namespacenetworks`、`/v1/namespacequotas`、`/v1/namespaceaccesses`、`/v1/storageclasses` 全量、`/v1/clustermodels`、`/v1/clusterdatasets`、`/v1/imageprewarms`、`/v1/sshgatewayclasses`）、跨命名空间列表/Watch、本空间治理对象的写操作（成员）。

### `keys.yaml` 示例

```yaml
anonymous: false
keys:
  - user: internal-platform
    namespaces: ["*"]
    hash: <sha256>
  - user: acme-admin
    role: workspace-admin
    namespaces: ["acme"]
    hash: <sha256>
  - user: acme-platform
    keyID: acme
    namespaces: ["acme"]
    expiresAt: "2027-12-31T00:00:00Z"
    rateLimit: { qps: 10, burst: 20, maxStreams: 10 }
    hash: <sha256>
  - user: acme-metrics
    keyID: acme-metrics
    namespaces: ["acme"]
    scopes: ["metrics:read"]
    hash: <sha256>
```

Secret 以目录方式挂载，网关每 `keysReloadInterval` 原子替换；吊销只需删除条目，到期返回 `401`。带 `scopes` 的 Key 调用控制面 API 一律 `403`，只能用于 `/v1/auth/verify`、`/v1/whoami`、`/v1/version`。

### 开户模板与 RBAC 绑定

管理员执行 `POST /v1/workspaces` 或 `kubectl apply`：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: acme
  labels:
    owner: acme                    # 调用方自定义，仅用于 ?labelSelector= 对账
spec:
  displayName: "Acme External"
  resourcePools: ["acme-gpu"]
  storagePools: ["ceph-rwx", "nvme-rwo"]
  compute:
    guarantees:
      - gpuModel: h800
        guaranteedGPUs: 8
        borrowLimitGPUs: 0
        lendingLimitGPUs: 0
    spot:
      enabled: false
  quota:
    maxStorage: 2000Gi
    storageClasses:
      - storageClassName: nvme-rwo
        storage: 1000Gi
        volumes: 20
  network:
    isolateCrossWorkspace: true
    egressMode: AllowAll
    egressDenyCIDRs:
      - 10.0.0.0/8
      - 172.16.0.0/12
      - 192.168.0.0/16
      - 169.254.169.254/32
```

调整配额或冻结直接 `PATCH /v1/workspaces/acme`。建议同时开启 `api.impersonation.enabled=true` 并绑定：

```bash
kubectl -n acme create rolebinding kubeport-tenant \
  --clusterrole=kubeport:namespace-member --group=kubeport:ns:acme
# 空间管理员（workspace-admin）额外绑定；成员不绑。
kubectl -n acme create rolebinding kubeport-tenant-admin \
  --clusterrole=kubeport:namespace-admin --group=kubeport:ns-admin:acme
```

公网入口只转发 `/v1/...` 与 `/.well-known/jwks.json`，不要暴露 `/`、`/docs`（或设置 `api.enableConsole=false`）。

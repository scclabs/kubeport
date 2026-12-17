# 认证、安全隔离与平台接入

## 1. 安全机制

1. **Fail-Closed 认证**（`apiserver/auth`）：未连接集群内 `TokenReview`、未提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时拒绝启动。网关原生支持 `workspace` 子项目的两级 Kubernetes ServiceAccount 令牌（`workspace-managers` 与 `workspace-accounts`），经 `authentication.k8s.io/v1` `TokenReview` 与实时 `ServiceAccount` UID / `suspended` / `access-frozen` / `expires-at` 及 `Workspace` 状态校验；同时兼容静态 `keys.yaml` 与 OIDC JWKS。静态 Key 与委派 JWT 必须显式声明非空 `namespaces`（或由 OIDC 组映射推导），缺失或为空一律拒绝。
2. **命名空间与只读 AuthZ**：受限 Principal 的任何跨命名空间访问返回 `403`；集群级资源与跨命名空间列表/Watch 仅 `IsClusterAdmin()` 放行；只读角色 `workspace-viewer` 禁止所有写请求、`:exec` 与写作用域 STS/文件会话，仅允许只读查询、`:logs`、`:diagnose` 与 `files:ro` 会话；非管理员访问 `GET /v1/overview` 必须带 `?namespace=`。
3. **可选 Kubernetes Impersonation**：开启后按角色注入对应组——普通成员 `kubeport:ns:{namespace}`（绑定 `tenant-rbac.yaml` 的 `kubeport:namespace-member`）、空间管理员额外注入 `kubeport:ns-admin:{namespace}`（绑定 `tenant-rbac-admin.yaml` 的 `kubeport:namespace-admin`）、只读成员仅注入 `kubeport:ns-view:{namespace}`（绑定 `tenant-rbac-view.yaml` 的 `kubeport:namespace-viewer`）。三个 `ClusterRole` 均与 `contracts/policy.go` 逐资源一一对应，由 `test/boundary` 强制校验。
4. **白名单透传**：仅转发显式登记的 GVR 与动词；`secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 及全部 RBAC/准入/证书 API 永不登记；`status` 子资源只读，`exec`/`logs`/`scale` 等原生子资源不暴露。
5. **无裸 Pod 写入**：网关不存在创建、Patch 或删除裸 `Pod` 的路径；排障统一走工作负载的 `:logs`/`:exec`/`:diagnose`（支持 `?pod=`/`?rank=`/`?replica=`）。
6. **敏感资源隔离**：能力探测跳过核心 v1 Group 与 RBAC/准入/认证/证书/协调/扩展等管理 API；`StorageClass.parameters` 永不返回；Helm `ClusterRole` 严禁 `secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`。
7. **限流与审计**：每个 Principal 独立令牌桶（`--caller-qps`/`--caller-burst`）与并发流上限（`--caller-max-streams`），超限 `429`（`CLUSTER_BUSY`、`retryable: true`）；写操作、`:exec`、STS 签发、密码登录与 `401`/`403`/`429` 拒绝以 `Info` 级 `apiserver: audit` 日志留痕（`caller`、`method`、`path`、`namespace`、`status`、`requestId`）。需要缓冲的 JSON 响应上限 64 MiB，超出 `502` 并提示用 `?limit=&continue=` 分页。

---

## 2. 四档角色与原生 `workspace` 身份对齐

唯一隔离与配额单元是 `Workspace`（支持新建与纳管存量 `Namespace`）；`kp-apiserver` 不自建用户库、密码哈希或控制台会话签发，直接复用 `workspace` 子项目的零 CRD 原生两级 Kubernetes ServiceAccount + `RoleBinding` 身份体系：

| 网关角色 | `workspace` 身份来源 | `keys.yaml` 映射 | 边界 |
| --- | --- | --- | --- |
| 集群管理员 `cluster-admin` | Tier-1 `workspace-managers`（`kubectl ws platform`） | `namespaces: ["*"]` | 管理 `Workspace`、`WorkspaceTemplate`、`ResourcePool`、`InstanceType` 等集群级治理资源及跨命名空间列表/Watch |
| 空间管理员 `workspace-admin` | Tier-2 `kubectl ws access` `role: admin` | `role: workspace-admin` + `namespaces: ["acme"]` | 所属空间内全部读写，含本空间治理与自助对象（`fileservers`、`tokenratelimitpolicies`、`modelsyncjobs`、`metricstenants`、`metricsviews`、`sshaccesspolicies`、`sshgateways`、`sshreferencegrants`） |
| 空间成员 `workspace-member` | Tier-2 `kubectl ws access` `role: runner` \| `edit` | `namespaces: ["acme"]` | 所属空间内普通工作负载、存储、回收站（`trashedvolumes`）与 `:logs`/`:exec`/`:diagnose`；空间治理对象只读 |
| 空间只读 `workspace-viewer` | Tier-2 `kubectl ws access` `role: view` | `role: workspace-viewer` + `namespaces: ["acme"]` | 所属空间内严格只读查询、`:logs`、`:diagnose` 与 `files:ro` 文件浏览；禁止一切写请求与 `:exec` |

### 原生两级成员管理与令牌吊销（`kubectl ws access`）

- 集群管理员通过 `kubectl ws access`（或控制台「管理 → 成员与访问授权（`#/users`）」命令工作台）以纯 `client-go` 零 CRD 方式编排 `workspace-accounts` 命名空间中的受管 `ServiceAccount`（`wsa-<ws>-<subject>`）及目标命名空间的 `RoleBinding`。
- 成员通过 `kubectl ws access kubeconfig <subject> -w <ws>` 或 `TokenRequest` 获取绑定有效期的原生 Kubernetes JWT，直接粘贴或上传至 KubePort 控制台或 `kpctl` 登录。
- **即时冻结、过期与吊销**：执行 `kubectl ws access suspend`（置位 `workspace.scclabs.dev/suspended: "true"`）、Workspace 到期冻结（`workspace.scclabs.dev/access-frozen: "true"`）或超过 `workspace.scclabs.dev/expires-at` 时，网关实时拒绝访问；执行 `kubectl ws access revoke` 轮换 `ServiceAccount` UID 后，网关实时比对 `TokenReview` 返回的 UID 与当前 `ServiceAccount` UID，使所有已签发旧 JWT 即刻失效。

---

## 3. 平台接入与参考网关配置

> 内部平台与外部客户优先直接对接 `kube-apiserver`（基于 `workspace` 原生 Tier-1/Tier-2 ServiceAccount 与 K8s RBAC 隔离操作 CRD）。以下为可选开启参考管理面 `kp-apiserver` 时的权限边界与 `keys.yaml` 参考配置。

### 租户（`acme`）权限边界

**可访问**：
- 本空间工作负载、数据卷与回收站读写：`/v1/namespaces/acme/{devboxes,devboxcommits,devboxoperations,imagebuilds,traintasks,inferenceservices,lorabindings,modelroutes,rolloutchannels,models,datasets,tenantalertrules,sshroutes,persistentvolumeclaims,trashedvolumes}`（及 `/v1/k8s/...` 别名）。
- 本空间排障、WebDAV 会话与 STS：`:diagnose`、`:logs`、`:exec`、`POST /v1/namespaces/acme/volumes:file-session`、`POST /v1/sts/token?namespace=acme`。
- 本空间只读：`GET /v1/namespaces/acme/overview`、`instancetypes`、`storageclasses`、`usage`，以及 `fileservers`、`tokenratelimitpolicies`、`modelsyncjobs`、`sshgateways`、`sshaccesspolicies`、`sshreferencegrants`、`metricstenants`、`metricsviews`、`resourceusages`、`resourceusagesummaries`。
- 公共元数据：`GET /v1/whoami`、`/v1/capabilities`、`/v1/openapi.json`、`/v1/version`。

**禁止（`403`）**：集群级资源读写（`/v1/workspaces`、`/v1/workspacetemplates`、`/v1/resourcepools`、`/v1/instancetypes` 写、`/v1/devboxtemplates`、`/v1/resourcemeters`、`/v1/storageclasses` 全量、`/v1/clustermodels`、`/v1/clustermodelpools`、`/v1/modelwarmups`、`/v1/clusterdatasets`、`/v1/clusterdatasetpools`、`/v1/imageprewarms`、`/v1/sshgatewayclasses`）、跨命名空间列表/Watch、本空间治理对象的写操作（成员）。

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

Secret 以目录方式挂载，网关每 `keysReloadInterval` 原子替换；吊销只需删除条目，到期返回 `401`。带 `scopes` 的 Key 调用控制面 API 一律 `403`，只能访问 `/v1/whoami`、`/v1/version` 与 `/v1/.well-known/jwks.json`。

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

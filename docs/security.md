# 认证、安全隔离与平台接入

## 1. 安全机制

1. **Fail-Closed 认证与反暴力探测**（`apiserver/auth`、`apiserver/guard.go`）：未连接集群内 `TokenReview`、未提供 `--keys-file`、`--trusted-jwks-url` 或显式 `--allow-anonymous` 时拒绝启动（集群外 `New` 绝不静默回退匿名）。网关在认证前按客户端源 IP 执行 64 分片令牌桶限流（`--caller-ip-qps`）并维护无效 Token 短期负缓存，防止随机 Bearer 压垮 `kube-apiserver` `TokenReview`。
2. **零 RPC 实时身份吊销与系统命名空间隔离**：网关通过限定在 `workspace-accounts` 与 `workspace-managers` 两个命名空间的 `ServiceAccount` Informer 在本地内存完成 UID、冻结（`suspended`/`access-frozen`）、到期（`expires-at`）及 `Workspace` 治理态（`Hold`/`HoldAndDrain`）校验；`pkg/identity` 在配置加载期与请求运行期双重拦截系统保留命名空间（`kube-system`、`kube-public`、`kube-node-lease`、`kubeport-system`、`workspace-accounts`、`workspace-managers`），即便静态 Key 或委派 JWT 误填 `kube-system` 也对非 `cluster-admin` 强制拒绝（`403`）。
3. **命名空间与只读 AuthZ**：受限 Principal 的任何跨命名空间访问返回 `403`；集群级资源与跨命名空间列表/Watch 仅 `IsClusterAdmin()` 放行；只读角色 `workspace-viewer` 禁止所有写请求、`:exec` 与写作用域 STS/文件会话，且访问 `volumes:file-session`（`files:ro`）时网关仅执行纯只读 `GET`（零集群写操作）。
4. **可选 Kubernetes Impersonation 与 APF 联动**：开启后对受限租户伪装为 `kubeport:{role}:{user}` 并注入 `kubeport:tenants` 公共组（命中 `charts/kubeport/templates/apf.yaml` 租户公平排队护栏）及对应命名空间组——普通成员 `kubeport:ns:{namespace}`、空间管理员额外注入 `kubeport:ns-admin:{namespace}`、只读成员仅注入 `kubeport:ns-view:{namespace}`。
5. **最小权限 Helm RBAC（`test/boundary` 离线渲染强校验）**：`kp-apiserver` 的 `ClusterRole` 按各 `*.scclabs.dev` API Group 精确罗列资源与动词（只读 CRD 如 `metering.scclabs.dev` 仅 `get`/`list`/`watch`），`ConfigMap` 与 `ServiceAccount` 降级为目标命名空间内的 `Role`/`RoleBinding`；`ClusterRole` 永不包含 `nodes`、`secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io` 或无 `/status` 子资源的虚构权限。
6. **白名单透传、写一次审计注解与响应内存上界**：仅转发 `contracts/policy.go` 显式登记的 GVR 与方法级查询参数白名单（`propagationPolicy=Orphan` 仅限 `cluster-admin`）；`kubeport.scclabs.dev/created-by` 仅在创建（`POST` 或不存在对象的 SSA `PATCH`）时写入一次，任何 `PUT` / Merge Patch / JSON Patch（含 RFC 6901 `~1` 转义与 `annotations: null`）均无法篡改或抹除；非 Watch 响应强制 64 MiB 上限，Watch NDJSON 流强制每行 4 MiB 上界；非管理员 `:diagnose` 自动脱敏宿主机 `nodeName`。
7. **严格前端 CSP 与会话存储隔离**：控制台 HTML 启用 `Content-Security-Policy: default-src 'self'; script-src 'self'; object-src 'none'; frame-ancestors 'none'`（零 `'unsafe-inline'` 脚本），以及 `Cross-Origin-Opener-Policy: same-origin` 与 `Permissions-Policy`；`#/auth/callback` 临时跳链 Token 严格驻留 `sessionStorage` 绝不写入 `localStorage`；外部端点链接强制校验 `http:`/`https:` 协议。

---

## 2. 四档角色与原生 `workspace` 身份对齐

唯一隔离与配额单元是 `Workspace`（支持新建与纳管存量 `Namespace`）；`kp-apiserver` 不自建用户库、密码哈希或服务端会话，直接复用 `workspace` 子项目的零 CRD 原生两级 Kubernetes ServiceAccount + `RoleBinding` 身份体系：

| 网关角色 | `workspace` 身份来源 | `keys.yaml` 映射 | 边界 |
| --- | --- | --- | --- |
| 集群管理员 `cluster-admin` | Tier-1 `workspace-managers`（`kubectl ws platform`） | `namespaces: ["*"]` | 管理 `Workspace`、`WorkspaceTemplate`、`ResourcePool`、`InstanceType` 等集群级治理资源及跨命名空间列表/Watch |
| 空间管理员 `workspace-admin` | Tier-2 `kubectl ws access` `role: admin` | `role: workspace-admin` + `namespaces: ["acme"]` | 所属空间内全部读写，含本空间治理与自助对象（`egressproxies`、`fileservers`、`httpaccesspolicies`、`modelsyncjobs`、`metricstenants`、`metricsviews`、`sshaccesspolicies`、`sshgateways`、`sshreferencegrants`） |
| 空间成员 `workspace-member` | Tier-2 `kubectl ws access` `role: runner` \| `edit` | `namespaces: ["acme"]` | 所属空间内普通工作负载、存储、回收站（`trashedvolumes`）与 `:logs`/`:exec`/`:diagnose`；空间治理对象只读 |
| 空间只读 `workspace-viewer` | Tier-2 `kubectl ws access` `role: view` | `role: workspace-viewer` + `namespaces: ["acme"]` | 所属空间内严格只读查询、`:logs`、`:diagnose` 与 `files:ro` 文件浏览；禁止一切写请求与 `:exec` |

### 原生两级成员管理与令牌吊销（`kubectl ws access`）

- 集群管理员通过 `kubectl ws access`（或控制台「管理 → 成员与访问授权（`#/users`）」命令工作台）以纯 `client-go` 零 CRD 方式编排 `workspace-accounts` 命名空间中的受管 `ServiceAccount`（`wsn-<ws>-<subject>` / `wsa-<ws>-<subject>`）及目标命名空间的 `RoleBinding`。
- 成员通过 `kubectl ws access kubeconfig -n <ws> <subject>` 或 `TokenRequest` 获取绑定有效期的原生 Kubernetes JWT，直接用于 `kubectl` 或粘贴至 KubePort 控制台登录。
- **即时冻结、过期与吊销**：执行 `kubectl ws access suspend`、Workspace 欠费挂起（`Hold` 降级只读排障、`HoldAndDrain` 拒绝访问）或轮换 `ServiceAccount` UID 后，网关通过本地 Informer 即刻感知并使旧令牌失效。

---

## 3. 平台接入与参考网关配置

### 租户（`acme`）权限边界

**可访问**：
- 本空间工作负载、数据卷与回收站读写：`/v1/namespaces/acme/{devboxes,devboxcommits,devboxoperations,imagebuilds,traintasks,inferencedeployments,inferenceroutes,models,datasets,tenantalertrules,sshroutes,persistentvolumeclaims,trashedvolumes}`（及 `/v1/k8s/...` 别名）。
- 本空间排障、WebDAV 会话与 STS：`:diagnose`（含 `/v1/namespaces/acme/persistentvolumeclaims/{name}:diagnose`）、`:logs`、`:exec`、`POST /v1/namespaces/acme/volumes:file-session`、`POST /v1/sts/token`。
- 本空间只读：`GET /v1/namespaces/acme/overview`、`instancetypes`、`storageclasses`、`resourceusages`、`resourceusagesummaries`，以及 `egressproxies`、`fileservers`、`httpaccesspolicies`、`modelsyncjobs`、`sshgateways`、`sshaccesspolicies`、`sshreferencegrants`、`metricstenants`、`metricsviews`。
- 公共元数据：`GET /v1/whoami`、`/v1/capabilities`、`/v1/openapi.json`、`/v1/version`。

**禁止（`403`）**：一切系统命名空间、集群级资源读写、跨命名空间列表/Watch、本空间治理对象的写操作（普通成员）。

### `keys.yaml` 示例（可通过 `kp-apiserver keygen` 生成）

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

Secret 以目录方式挂载，网关每 `keysReloadInterval` 通过 panic-safe `singleflight` 原子替换；吊销只需删除条目，到期返回 `401`。带 `scopes` 的数据面 Key 调用控制面 API 一律 `403`，只能访问 `/v1/whoami`、`/v1/version` 与 JWKS 端点。

### 开户模板与 RBAC 绑定（`workspace.scclabs.dev/v1alpha1` `0.27.0`）

管理员执行 `POST /v1/workspaces` 或 `kubectl apply`：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: acme
  labels:
    owner: acme
spec:
  displayName: "Acme External"
  deletionPolicy: Retain
  resourcePools: ["acme-gpu"]
  storagePools: ["ceph-rwx", "nvme-rwo"]
  quotas:
    compute:
      cpu: "128"
      memory: 1024Gi
      nvidia.com/gpu: "8"
    storage:
      total: 2Ti
      perClass:
        nvme-rwo:
          storage: 1Ti
          claims: 20
  hibernation:
    suspend: false
  network:
    isolateCrossWorkspace: true
    egressMode: AllowAll
    egressDenyCIDRs:
      - 10.0.0.0/8
      - 172.16.0.0/12
      - 192.168.0.0/16
      - 169.254.169.254/32
```

建议同时开启 `api.impersonation.enabled=true` 并绑定命名空间 `RoleBinding`：

```bash
kubectl -n acme create rolebinding kubeport-tenant \
  --clusterrole=kubeport:namespace-member --group=kubeport:ns:acme
# 空间管理员（workspace-admin）额外绑定；普通成员不绑。
kubectl -n acme create rolebinding kubeport-tenant-admin \
  --clusterrole=kubeport:namespace-admin --group=kubeport:ns-admin:acme
```

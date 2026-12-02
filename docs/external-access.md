# 外部公司接入（`ext-*` Workspace 隔离）

同一个 `kp-apiserver` 同时服务内部平台与外部公司：不引入租户 CRD、不加数据库、不部署第二套网关。隔离单元就是 `Workspace`，外部公司分到的 Workspace 统一以 **`ext-`** 开头。

## 1. 三类 Key

| 角色 | `keys.yaml` 配置 | 能做什么 |
| --- | --- | --- |
| 集群底座管理员（低频运维） | `namespaces: ["*"]` | 唯一不受限的超管：创建/修改/回收 `ext-*` Workspace，分配外部 Key |
| 内部业务平台（高频业务） | `namespaces: ["*"]`<br>`excludeNamespaces: ["ext-*"]` | 照常管理所有非 `ext-*` 的 Workspace 与负载，代码不用改；对 `ext-*` 一律 `403`，列表和 Watch 里也看不到 |
| 外部公司 A | `namespaces: ["ext-acme"]` + `rateLimit` + `expiresAt` | 只能操作 `ext-acme` 里的业务负载；不能读写 Workspace、配额、FileServer 或推理限速策略 |

`excludeNamespaces` 的规则：

- 写法是精确名或 `前缀*`。它的优先级**高于** `namespaces`，对 JWT 中的同名 claim 同样生效。
- 命名空间级请求（路径、`?namespace=`、`X-Kubeport-Namespace`，包括 `:logs`/`:exec`/`:diagnose`、`usage`、`storageclasses`、`volumes:file-session`、STS、`/v1/auth/verify`）只要命中排除规则，就直接 `403`。
- 集群级对象按**名称**套用同一规则：`/v1/workspaces/ext-acme`、`/v1/resourcepools/ext-acme-gpu` 的读写都返回 `403`。写请求还会检查 body 中的 `metadata.name`、`metadata.namespace`、`spec.namespace`，JSON Patch 中针对这三个路径的操作也会检查，防止把一个内部 Workspace 改指到 `ext-*` 命名空间。
- 跨命名空间与集群级的列表和 Watch（`GET /v1/traintasks`、`GET /v1/workspaces?watch=true`、`/v1/k8s/...`）会逐条剔除命中的条目，Workspace 还会额外比对 `spec.namespace` 与 `status.namespace`。剔除时网关强制向上游请求 JSON，`?includeManagedFields=true` 和 Table `Accept` 都绕不过去。
- `/v1/overview` 的计数同样剔除被排除的部分。带排除规则的 Key 申请 STS 时必须指定命名空间。

> 如果 workspace 算子配置了 `namespacePrefix`（例如 `ws-`），Workspace `ext-acme` 实际落到的命名空间是 `ws-ext-acme`，此时要写成 `excludeNamespaces: ["ext-*", "ws-ext-*"]`。外部专属的 `ResourcePool`、`InstanceType` 也请以 `ext-` 开头命名，这样内部平台 Key 同样看不到、改不了它们。

## 2. 发 Key、轮换、吊销（无需重启）

```bash
# 外部公司：单一命名空间、合同到期自动失效、限流
kpctl auth keygen --user acme-platform --key-id acme --namespaces ext-acme \
  --expires-at 2027-12-31T00:00:00Z --qps 10 --burst 20 --max-streams 10

# 内部平台：除 ext-* 外全部
kpctl auth keygen --user internal-platform --namespaces '*' --exclude-namespaces 'ext-*'
```

`keygen` 在本地离线运行，输出明文 `apiKey`（只交付给对方一次）以及 `keys.yaml` 条目（只含 SHA-256）。把条目追加到 `api.keysSecret` 指向的 Secret 的 `keys:` 下：

```yaml
anonymous: false
keys:
  - user: platform-admin
    namespaces: ["*"]
    hash: <sha256>
  - user: internal-platform
    namespaces: ["*"]
    excludeNamespaces: ["ext-*"]
    hash: <sha256>
  - user: acme-platform
    keyID: acme
    namespaces: ["ext-acme"]
    expiresAt: "2027-12-31T00:00:00Z"
    rateLimit: { qps: 10, burst: 20, maxStreams: 10 }
    hash: <sha256>
```

Secret 以目录方式挂载，`kp-apiserver` 每 `api.keysReloadInterval`（默认 `5s`）读取一次文件，内容有变化就原子替换。kubelet 同步 Secret 本身还需要几十秒。如果新文件解析失败，网关会继续使用旧的 Key 集合并打 `Warn` 日志，不会把所有调用方锁在门外。吊销 Key 只需删除对应条目；Key 到期后返回 `401`。

## 3. 防止外部调用拖垮共享网关

- 每个调用方（`Principal.QualifiedUser()`）有一个独立的内存令牌桶。超出 `qps`/`burst` 返回 `429`（`CLUSTER_BUSY`，`retryable: true`）。
- 长连接流（`?watch=true`、`:logs`、`:exec`）的并发数受 `maxStreams` 限制，超出同样返回 `429`。
- 网关级默认值是 `api.rateLimit.{qps,burst,maxStreams}`（默认 `0` 表示不限）；Key 自带的 `rateLimit` 优先于默认值。建议只给外部 Key 单独配置。
- 需要网关缓冲后再处理的 JSON 响应上限为 64 MiB，超出返回 `502`，并提示用 `?limit=&continue=` 分页。

## 4. 审计

所有写操作、`:exec`、STS 签发与 `volumes:file-session`，以及全部 `401`/`403`/`429` 拒绝，都会在 `Info` 级别输出一行 `apiserver: audit` 日志，字段包括 `caller`、`method`、`path`、`namespace`、`status`、`requestId`。

## 5. 外部 Workspace 开户模板（零开发）

由集群底座管理员用超管 Key 执行 `POST /v1/workspaces`（或 `kubectl apply`）：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: ext-acme
spec:
  resourcePools: ["ext-acme-gpu"]          # 外部专属节点池（ext- 前缀，内部平台不可见）
  storagePools: ["ceph-rwx", "nvme-rwo"]
  computeQuotas:
    - gpuModel: h800
      guaranteedGPUs: 8
      borrowLimitGPUs: 0                    # 禁止借用内部空闲算力
      lendingLimitGPUs: 0                   # 独占不外借
  spotQuota:
    enabled: false                          # 不与抢占式队列混跑
  quota:
    maxStorageGiB: 2000
    storageClasses:
      - storageClassName: nvme-rwo
        storage: 1000Gi
        volumes: 20
  network:
    isolateCrossWorkspace: true             # 阻断跨 Workspace 东西向流量
    ingressAllowCIDRs: ["203.0.113.0/24"]   # 只放行该公司的公网出口
    egressMode: Blocklist
    egressDenyCIDRs:                        # 封禁公司内网与云元数据
      - 10.0.0.0/8
      - 172.16.0.0/12
      - 192.168.0.0/16
      - 169.254.169.254/32
```

开户后再以超管身份创建 `FileServer/default` 与 `TokenRateLimitPolicy` 等治理对象。这两类资源对非集群管理员只读，外部公司无法自行关闭鉴权或解除推理限速。

## 6. 部署建议

- 公网入口只转发 `/v1/...` 与 `/.well-known/jwks.json`，不要暴露 `/`、`/docs`（或设置 `api.enableConsole=false`）。
- 内部平台统一经由 `kp-apiserver` 调用，不要持有直连 kube-apiserver 的超管 kubeconfig，否则网关这一层的隔离会被绕过。
- 建议开启 `api.impersonation.enabled=true`：为受限 Key 叠加 Kubernetes RBAC 二次隔离，需要在每个 `ext-*` 命名空间内把 `kubeport:ns:<ns>` 组绑定到 `kubeport:namespace-member`：

  ```bash
  kubectl -n ext-acme create rolebinding kubeport-tenant \
    --clusterrole=kubeport:namespace-member --group=kubeport:ns:ext-acme
  ```

- 每个 Key 都必须写 `namespaces`，超管写 `["*"]`。`keys.yaml` 严格解析，拼错字段会让整个文件加载失败（热加载时保留旧 Key）。
- 委派 JWT 必须带非空 `namespaces` claim，否则 `401`。JWT 默认不能签出 `namespaces: ["*"]`，需显式开启 `api.trustedJwtAllowAdmin`。

# 外部公司接入（`ext-*` Workspace 隔离）

同一个 `kp-apiserver` 同时服务内部平台与外部公司：不引入租户 CRD、不加数据库、不部署第二套网关。隔离单元就是 `Workspace`，外部公司分到的 Workspace 统一以 **`ext-`** 开头。

## 1. 两类 Key

| 角色 | `keys.yaml` 配置 | 能做什么 |
| --- | --- | --- |
| 集群管理员 | `namespaces: ["*"]` | 唯一不受限的超管：创建/修改/回收 `ext-*` Workspace，分配外部 Key |
| 外部公司 A | `namespaces: ["ext-acme"]` + `rateLimit` + `expiresAt` | 只能操作 `ext-acme` 里的业务负载；不能读写 Workspace、配额、FileServer 或推理限速策略，也不能跨命名空间列表或 Watch |

命名空间级请求（路径、`?namespace=`、`X-Kubeport-Namespace`，包括 `:logs`/`:exec`/`:diagnose`、`usage`、`storageclasses`、`volumes:file-session`、STS、`/v1/auth/verify`）只要不在 Key 的 `namespaces` 内，就直接 `403`。集群级资源与跨命名空间列表/Watch 仅集群管理员放行。

> 内部平台与外部公司共用一个集群时，内部平台不能再持有 `namespaces: ["*"]` 的超管 Key（它会看到全部 `ext-*` Workspace）。内部平台应改用列出内部命名空间的 Key，或为内部命名空间单独签发 Key。

## 2. 发 Key、轮换、吊销（无需重启）

```bash
# 外部公司：单一命名空间、合同到期自动失效、限流
kpctl auth keygen --user acme-platform --key-id acme --namespaces ext-acme \
  --expires-at 2027-12-31T00:00:00Z --qps 10 --burst 20 --max-streams 10

# 外部公司只读监控 Key（供自建 Grafana 接入 vmgw，严禁访问控制面 API）
kpctl auth keygen --user acme-metrics --key-id acme --namespaces ext-acme \
  --scopes metrics:read --expires-at 2027-12-31T00:00:00Z

# 集群管理员
kpctl auth keygen --user platform-admin --namespaces '*'
```

`keygen` 在本地离线运行，输出明文 `apiKey`（只交付给对方一次）以及 `keys.yaml` 条目（只含 SHA-256）。把条目追加到 `api.keysSecret` 指向的 Secret 的 `keys:` 下：

```yaml
anonymous: false
keys:
  - user: platform-admin
    namespaces: ["*"]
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

## 7. 监控指标接入（`vmgw`）

`vmgw` 是独立的无状态数据面网关，按命名空间隔离只读查询 VictoriaMetrics。监控流量不经过 `kp-apiserver`，网关只回调它做鉴权。开启方式：Chart 设置 `vmgw.enabled=true` 与 `vmgw.upstreamURL`。

| 调用方 | 凭据 | 校验方式 |
| --- | --- | --- |
| 用户自建 Grafana | 专用只读 Key：`kpctl auth keygen --namespaces ext-acme --scopes metrics:read` | `vmgw` 调 `/v1/auth/verify?namespace=&scope=metrics:read&require_namespace=true`，通过缓存 30s，拒绝缓存 5s |
| 控制台 / 脚本 | `POST /v1/sts/token`，`audience: metrics`、`scope: metrics:read` | `vmgw` 用 `/.well-known/jwks.json` 本地验签，校验 `aud`、`scope`、`namespace` |

Grafana 新建 Prometheus 数据源：URL 填 `https://<metrics-host>/ns/ext-acme/prometheus`，HTTP Header 填 `Authorization: Bearer <metrics key>`。

- 带 `scopes` 的 Key 调用控制面 API 一律 `403`，只能用于 `/v1/auth/verify`、`/v1/whoami`、`/v1/version`。泄露后不能创建负载或 `:exec`。
- `vmgw` 删除客户端带的所有 `extra_*` 参数，再强制追加 `extra_label=namespace=<已验证命名空间>`。
- 只开放 `query`、`query_range`、`series`、`labels`、`label/<name>/values`、`query_exemplars`、`status/buildinfo`。`/api/v1/metadata` 不受 `extra_label` 约束，因此不开放；`admin`、`export`、`import`、`write`、`federate`、`graphite` 也不开放。
- 查询护栏：`query_range` 最大跨度 `vmgw.maxRange`（默认 14 天，缺省 `end` 按当前时间计算）、最大点数 `vmgw.maxPoints`，以及单命名空间并发上限 `vmgw.maxConcurrentPerNamespace`。
- 隔离依赖指标上的 `namespace` 标签，采集侧必须满足：
  - 抓取用户 Pod 时设置 `honor_labels: false`，并用 relabel 把 `namespace` 强制设为 `__meta_kubernetes_namespace`；
  - `dcgm-exporter` 先删除自身的 `namespace` 标签，再把 `exported_namespace` 改名为 `namespace`。
- 托管 Grafana 需要按 Workspace 拆分 Org，每个 Org 配一个只读数据源。Grafana 的 JWT 登录不会把用户 token 转发给数据源。
- `kp-apiserver` 是否开放到公网，与 `vmgw` 无关。`vmgw` 通过集群内 Service 回调 `kp-apiserver`。

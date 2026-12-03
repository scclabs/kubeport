# 内外部平台接入模型（单 `Workspace` 极简隔离）

同一个 `kp-apiserver` 同时服务唯一的内部平台与若干外部单空间客户：**不引入租户（Tenant）CRD、不引入租户级自建 NS Key、不强制任何命名前缀、不加外部数据库**。唯一隔离与配额单元就是 `Workspace`：

- **内部平台 / 集群管理员**：使用高权限凭据（`namespaces: ["*"]`）全权管理集群资源池与所有 `Workspace`。调用方可在自己的 `Workspace` 上打任意标签（例如 `owner: internal-platform`），并用原生 `?labelSelector=` 列表筛选；这类标签纯属调用方约定，网关不读取也不据此授权。
- **外部单空间客户**：每个外部客户只由管理员分配**一个**独立的 `Workspace`（如 `acme`，无须特定前缀，总配额直接定义在该 `Workspace` 上），并签发仅绑定该命名空间的受限 API Key，只能调用该 `Workspace` 作用域内的对应 API。

## 1. 两类接入凭据与 API 边界

| 角色 | `keys.yaml` 配置 | 权限与可见边界 |
| --- | --- | --- |
| 内部平台 / 集群管理员 | `namespaces: ["*"]` | 高权限访问：创建/修改/冻结/回收内部及外部 `Workspace`，调整各 `Workspace` 配额，管理 `ResourcePool`、`InstanceType`、`FileServer`、`TokenRateLimitPolicy` 及跨命名空间列表/Watch |
| 外部客户（单空间） | `namespaces: ["acme"]` + `rateLimit` + `expiresAt` | 严格锁定在单个 `acme` 命名空间内；不能建/改 `Workspace`，任何跨命名空间、其他命名空间或集群级治理读写一律返回 `403` |

外部单 `Workspace` Key（以 `acme` 为例）的 API 访问矩阵：

- **允许访问的对应 API**：
  - **本空间工作负载与数据卷读写**：`/v1/namespaces/acme/{devboxes,devboxcommits,devboxoperations,imagebuilds,traintasks,traintaskgroups,benchmarksuites,inferenceservices,lorabindings,modelroutes,rolloutchannels,sshroutes,persistentvolumeclaims}`（及同范围 `/v1/k8s/...` 路径）。
  - **本空间排障、WebDAV 会话与短期 STS**：`:diagnose`、`:logs`、`:exec`、`POST /v1/namespaces/acme/volumes:file-session`、`POST /v1/sts/token`（强制限定 `namespace=acme`）。
  - **本空间概览、裁剪目录与用量（只读）**：
    - `GET /v1/namespaces/acme/overview`（或 `GET /v1/overview?namespace=acme`）：返回本空间负载计数及所属 `Workspace` 的只读配额/队列摘要，隐藏全集群命名空间总数；
    - `GET /v1/namespaces/acme/instancetypes`：仅展示 `Workspace.spec.resourcePools` 允许的资源池与可调度槽位数，不暴露其他资源池余量；
    - `GET /v1/namespaces/acme/storageclasses`：仅展示 `Workspace.spec.storagePools` 允许的脱敏存储类；
    - `GET /v1/namespaces/acme/usage`、`image-quota`，以及只读查看本空间 `fileservers`、`tokenratelimitpolicies`、`sshgateways`、`resourceusages`。
  - **本空间 Harbor 镜像仓库（读写）**：`GET`/`DELETE /v1/namespaces/acme/image-repositories[/...]` — 可列出并删除本空间命名下的仓库与制品，删除不可恢复。
  - **公共元数据**：`GET /v1/whoami`、`GET /v1/capabilities`、`GET /v1/openapi.json`、`GET /v1/images/public`、`GET /v1/version`。
- **禁止访问的 API（返回 `403`）**：
  - 集群级资源读写：`/v1/workspaces`、`/v1/resourcepools`、`/v1/instancetypes`（全量目录与写操作）、`/v1/storageclasses`（全量目录）、`/v1/clustermodels`、`/v1/clusterdatasets`、`/v1/imageprewarms`、`/v1/sshgatewayclasses`。
  - 跨命名空间列表/Watch（如 `GET /v1/traintasks`、无 `?namespace=` 的 `GET /v1/overview`）及其他任何命名空间路径。
  - 本空间受控治理对象的写操作：`POST/PUT/PATCH/DELETE` `fileservers`、`tokenratelimitpolicies`、`sshgateways`。

## 2. 发 Key、轮换、吊销（无需重启）

```bash
# 外部客户：绑定单个 Workspace 命名空间、合同到期自动失效、独立限流
kpctl auth keygen --user acme-platform --key-id acme --namespaces acme \
  --expires-at 2027-12-31T00:00:00Z --qps 10 --burst 20 --max-streams 10

# 外部客户只读监控 Key（供自建 Grafana 接入 vmgw，严禁访问控制面 API）
kpctl auth keygen --user acme-metrics --key-id acme --namespaces acme \
  --scopes metrics:read --expires-at 2027-12-31T00:00:00Z

# 内部平台 / 集群管理员：高权限访问
kpctl auth keygen --user internal-platform --namespaces '*'
```

`keygen` 在本地离线运行，输出明文 `apiKey`（只交付给对方一次）以及 `keys.yaml` 条目（只含 SHA-256）。把条目追加到 `api.keysSecret` 指向的 Secret 的 `keys:` 下：

```yaml
anonymous: false
keys:
  - user: internal-platform
    namespaces: ["*"]
    hash: <sha256>
  - user: acme-platform
    keyID: acme
    namespaces: ["acme"]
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

## 5. 外部单 Workspace 开户模板（零开发）

由集群管理员或内部平台使用高权限 Key 执行 `POST /v1/workspaces`（或 `kubectl apply`）：

```yaml
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: acme
  labels:
    owner: acme                              # 可选：调用方自定义标签，网关不识别，仅用于 ?labelSelector= 对账筛选
spec:
  displayName: "Acme External"
  resourcePools: ["acme-gpu"]              # 限定仅可调度至指定节点池
  storagePools: ["ceph-rwx", "nvme-rwo"]
  compute:
    guarantees:
      - gpuModel: h800
        guaranteedGPUs: 8
        borrowLimitGPUs: 0                 # 禁止借用集群其他空闲算力
        lendingLimitGPUs: 0                # 独占保底算力不外借
    spot:
      enabled: false                       # 不与抢占式队列混跑
  quota:
    maxStorage: 2000Gi
    storageClasses:
      - storageClassName: nvme-rwo
        storage: 1000Gi
        volumes: 20
  network:
    isolateCrossWorkspace: true            # 阻断跨 Workspace 东西向流量
    egressMode: AllowAll
    egressDenyCIDRs:                       # 封禁集群宿主机内网与云元数据（deny 优先于 allow）
      - 10.0.0.0/8
      - 172.16.0.0/12
      - 192.168.0.0/16
      - 169.254.169.254/32
```

需要调整该外部客户的配额或到期冻结时，直接 `PATCH /v1/workspaces/acme` 修改 `spec.compute`、`spec.quota` 或设置 `spec.suspend: true` 即可实时生效。开户后再以高权限身份按需创建 `FileServer/default` 与 `TokenRateLimitPolicy` 等治理对象；这两类资源对受限 Key 只读，外部客户无法自行关闭鉴权或解除推理限速。

## 6. 部署建议

- 公网入口只转发 `/v1/...` 与 `/.well-known/jwks.json`，不要暴露 `/`、`/docs`（或设置 `api.enableConsole=false`）。
- 内部平台通过高权限 Key（`namespaces: ["*"]`）统一经由 `kp-apiserver` 对接，并给自建的 `Workspace` 打统一标签、用 `?labelSelector=` 缩小列表范围。注意这是**调用侧自觉**而非隔离手段：`["*"]` 凭据本身拥有全部命名空间权限，标签只影响列表结果，无法阻止平台侧 Bug 误写客户空间。需要硬隔离时，把内部平台拆到独立 Key 并只授予其命名空间列表。
- **有意接受的风险**：由于只有一个内部平台，本模型不再要求内部平台与外部客户使用互相不可见的凭据。外部客户的隔离边界完全依赖其 `namespaces` 列表与 `AdminWriteOnly` 规则，因此 `keys.yaml` 的变更审计比多租户方案更重要。
- 建议开启 `api.impersonation.enabled=true`：为受限 Key 叠加 Kubernetes RBAC 二次隔离，在外部客户命名空间内把 `kubeport:ns:<ns>` 组绑定到 `kubeport:namespace-member`：

  ```bash
  kubectl -n acme create rolebinding kubeport-tenant \
    --clusterrole=kubeport:namespace-member --group=kubeport:ns:acme
  ```

- 每个 Key 都必须写 `namespaces`，超管写 `["*"]`。`keys.yaml` 严格解析，拼错字段会让整个文件加载失败（热加载时保留旧 Key）。
- 委派 JWT 必须带非空 `namespaces` claim，否则 `401`。JWT 默认不能签出 `namespaces: ["*"]`，需显式开启 `api.trustedJwtAllowAdmin`。

## 7. 监控指标接入（`vmgw`）

`vmgw` 是独立的无状态数据面网关，按命名空间隔离只读查询 VictoriaMetrics。监控流量不经过 `kp-apiserver`，网关只回调它做鉴权。开启方式：Chart 设置 `vmgw.enabled=true` 与 `vmgw.upstreamURL`。

| 调用方 | 凭据 | 校验方式 |
| --- | --- | --- |
| 用户自建 Grafana | 专用只读 Key：`kpctl auth keygen --namespaces acme --scopes metrics:read` | `vmgw` 调 `/v1/auth/verify?namespace=&scope=metrics:read&require_namespace=true`，通过缓存 30s，拒绝缓存 5s |
| 控制台 / 脚本 | `POST /v1/sts/token`，`audience: metrics`、`scope: metrics:read` | `vmgw` 用 `/.well-known/jwks.json` 本地验签，校验 `aud`、`scope`、`namespace` |

Grafana 新建 Prometheus 数据源：URL 填 `https://<metrics-host>/ns/acme/prometheus`，HTTP Header 填 `Authorization: Bearer <metrics key>`。

- 带 `scopes` 的 Key 调用控制面 API 一律 `403`，只能用于 `/v1/auth/verify`、`/v1/whoami`、`/v1/version`。泄露后不能创建负载或 `:exec`。
- `vmgw` 删除客户端带的所有 `extra_*` 参数，再强制追加 `extra_label=namespace=<已验证命名空间>`。
- 只开放 `query`、`query_range`、`series`、`labels`、`label/<name>/values`、`query_exemplars`、`status/buildinfo`。`/api/v1/metadata` 不受 `extra_label` 约束，因此不开放；`admin`、`export`、`import`、`write`、`federate`、`graphite` 也不开放。
- 查询护栏：`query_range` 最大跨度 `vmgw.maxRange`（默认 14 天，缺省 `end` 按当前时间计算）、最大点数 `vmgw.maxPoints`，以及单命名空间并发上限 `vmgw.maxConcurrentPerNamespace`。
- 隔离依赖指标上的 `namespace` 标签，采集侧必须满足：
  - 抓取用户 Pod 时设置 `honor_labels: false`，并用 relabel 把 `namespace` 强制设为 `__meta_kubernetes_namespace`；
  - `dcgm-exporter` 先删除自身的 `namespace` 标签，再把 `exported_namespace` 改名为 `namespace`。
- `Workspace` 的 `status.observability` 直接给出该命名空间的地址：`metricsURL`（等同上面的 `<metrics-host>/ns/<ns>/prometheus`）与 `grafanaURL`。由 workspace 算子的平台配置 `observability.metricsGatewayURL` / `observability.grafanaURL` 下发，每次调谐重算；只放 URL，不放凭据。

### 托管 Grafana 的多租户方案

托管 Grafana 需要按 Workspace 拆分 Org，每个 Org 配一个只读数据源，数据源 Header 里的 Key 只签该 Workspace 的命名空间。

- **登录**：Grafana 侧用 OIDC/JWT 登录，`org_mapping` 把用户映射到其 Workspace 对应 Org。Grafana 不会把用户 token 转发给数据源，所以数据源必须持有独立的 `metrics:read` Key。
- **Org 与数据源**：每个 Workspace 一个 Org、一个 Prometheus 数据源，URL 取 `status.observability.metricsURL`。新增 Workspace 时由 provisioning 自动创建，不要手工复制。
- **Grafana 自身的租户边界**：Grafana Org 只是 UI 隔离，真正的数据隔离在 `vmgw`。即使 Org 配置出错，越权查询也会被 `extra_label` 限制在该 Workspace 命名空间内。
- **Dashboard 分发**：公共 Dashboard 放在共享 folder，按 Org 只读发布；用户自建 Dashboard 留在本 Org。
- `kp-apiserver` 是否开放到公网，与 `vmgw` 无关。`vmgw` 通过集群内 Service 回调 `kp-apiserver`。

# KubePort（`kp-apiserver`、`kpctl`、`vmgw`）

KubePort 是面向单集群 Kubernetes 与 AI 算力 Operator 生态的**纯无状态、零外部数据库、零业务逻辑**管理网关：

| 组件 | 职责 |
| --- | --- |
| `kp-apiserver` | 身份认证、命名空间隔离、Ed25519 STS 签发、白名单零翻译 CRD 聚合与透传、自动 OpenAPI 3.1（内嵌运维控制台 `/`、Inspector `/docs`）、脱敏目录/计量聚合与 8 跳排障 |
| `kpctl` | 运维与排障 CLI，并提供能力自适应的 STDIO MCP 服务 |
| `vmgw` | 独立的 VictoriaMetrics 命名空间隔离只读查询网关 |

所有业务编排、默认值与控制器逻辑都下沉到 11 个独立自治的 [`*.scclabs.dev`](#生态子项目) Operator 中。`kp-apiserver` 不翻译、不校验、不协调任何业务字段，也不包含 Reconciler、Lease 选主或业务 CRUD 层。本文是唯一的项目文档，涵盖架构、使用、部署与开发指南。

---

## 目录

1. [架构与边界](#1-架构与边界)
2. [快速开始](#2-快速开始)
3. [部署指南（Helm）](#3-部署指南helm)
4. [认证、隔离与安全](#4-认证隔离与安全)
5. [内外部平台接入](#5-内外部平台接入)
6. [REST API 参考](#6-rest-api-参考)
7. [`kpctl` CLI 与 MCP](#7-kpctl-cli-与-mcp)
8. [监控指标网关 `vmgw`](#8-监控指标网关-vmgw)
9. [生态子项目](#9-生态子项目)
10. [开发指南](#10-开发指南)

---

## 1. 架构与边界

```
                         ┌──────────────────────────────┐
内部平台 / 外部客户 ───▶ │ kp-apiserver                 │
边缘网关 (ExtAuthz) ───▶ │  auth → ns scope → router    │
                        │   ├── /v1 management & ops   │──▶ kube-apiserver (透传)
                        │   ├── /v1 CRD 聚合 (k8sproxy)│──▶ kube-apiserver (透传)
                        │   └── informer 只读缓存      │──▶ 本地计算 (pkg/domain)
                        └──────────────┬───────────────┘
                                       │  :logs / :exec / volumes:file-session
用户 Grafana ───▶ vmgw ── /v1/auth/verify ──▶ kp-apiserver
                  └─▶ VictoriaMetrics（强制 extra_label=namespace）
```

### 1.1 职责划分

| 维度 | `kubeport`（本仓库） | 下游 Operator / 上游平台 |
| --- | --- | --- |
| 认证与授权 | 静态 API Key、JWKS JWT、命名空间作用域、K8s Impersonation、Ed25519 STS、`/v1/auth/verify` | 消费 JWKS / `X-Kubeport-*` 头 |
| CRD 聚合与 OpenAPI 3.1 | 编译期嵌入 `contracts/crds/` 自动生成强类型契约；简洁路径 `/v1/[namespaces/{ns}/]{plural}` 与 `/v1/k8s/...` 零翻译透传 | 以 `contracts/crds/` 为唯一契约执行声明式 CRUD |
| 业务编排与默认值 | **不参与**（无编译器、无 SSA 编排、无 Reconciler、无 Lease） | 各算子原生实现实例规格、路由投影、预热、挂载、卷护栏与生命周期 |
| 只读聚合与脱敏目录 | `/v1/capabilities`、`/v1/overview`、脱敏 `StorageClass`、碎片感知 `InstanceType` 槽位、`ResourceUsage` 聚合 | 提供底层 CR / Node / Pod / StorageClass 状态 |
| 跨多级拓扑排障 | 8 跳 `ownerReferences` 图 `:logs`/`:exec`/`:diagnose` | 维护标准 `ownerReferences`、标签与状态条件 |
| 数据面 STS | `volumes:file-session`（唤醒 `FileServer/default` 并签发 WebDAV JWT） | `fileserver` 维护 `FileServer` 生命周期与 RWX PVC 发现 |

### 1.2 请求处理链路

1. **认证与作用域**（`apiserver/auth`、`apiserver/namespace_scope.go`）：解析 Bearer API Key 或可信 JWKS JWT 得到 `identity.Principal`；校验 `?cluster=`/`X-Kubeport-Cluster` 与 `--cluster-name` 一致；命名空间路由强制 `Principal.AllowsNamespace(ns)` 且目标 `Namespace` 存在；集群级路由仅 `IsClusterAdmin()` 可访问；开启 Impersonation 时为受限租户注入 `Impersonate-User`/`Impersonate-Group`。
2. **白名单零翻译聚合与透传**（`apiserver/k8sproxy` + `contracts/`）：按显式 GVR/动词表转发，校验作用域、`AdminWriteOnly`、`status` 只读与 body 中 `metadata.name`/`metadata.namespace` 一致性；支持 JSON、SSA（`apply-patch+yaml`）、Merge/JSON/Strategic Merge Patch；仅 `POST` 注入 `kubeport.scclabs.dev/created-by`，`PUT`/`PATCH` 保留原创建者。
3. **只读 Informer 缓存 + 纯函数计算核**（`apiserver/cache`、`pkg/domain/compiler`）：只读订阅非敏感核心资源（`Namespace`、`Pod`、`Service`、`PVC`、`Event`、`Node`、`ConfigMap`、`StorageClass`）与已发现的算子资源；`pkg/domain/compiler` 为零 IO 纯函数，仅负责 `InstanceType` 槽位计算、`StorageClass` 脱敏、用量聚合、诊断汇总与 PVC 消费方识别。
4. **8 跳 Owner 拓扑**（`apiserver/cache/ownergraph.go`）：沿 `ownerReferences` 最多展开 8 跳（覆盖 `TrainTask→TrainJob→JobSet→Job→Pod`、`InferenceService→LWS/Deployment→…→Pod`、`DevBox→Pod`、`ImageBuild→Job→Pod`），结合 `kubeport.scclabs.dev/{job,service,role,rank,replica}` 标签定位 Pod 执行排障。

### 1.3 包边界（`test/boundary` + `depguard` 强制）

- `pkg/` — 无状态公共库；**严禁**导入 `apiserver/` 或 `cli/`；`pkg/domain/...` 为纯计算包，**严禁**导入 `k8s.io/client-go`、`net/http`、`os/exec`。
- `apiserver/` — 网关；**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`；`reconciler/`、`ssa/`、`deprecation/` 永久不得重建。
- `vmgw/` — 独立网关，**严禁**导入 `apiserver/` 或 `cli/`（生产代码），仅通过 HTTP 访问 `kp-apiserver`。
- `cli/` — `kpctl` 与 MCP。
- `cmd/` — 三个二进制入口；版本号经 `-ldflags` 注入 `pkg/version`。
- `go.mod` 不依赖任何算子仓库的 Go API 模块。

---

## 2. 快速开始

```bash
# 校验、构建与测试
make fmt        # gofmt 全仓库
make verify     # 校验 gofmt + go vet
make build      # 产出 bin/kpctl、bin/kp-apiserver、bin/vmgw
make test       # 单元 + 边界 + 集成测试
make lint       # golangci-lint（depguard 等）
```

本地直连集群调试运行：

```bash
go run ./cmd/kp-apiserver \
  --cluster-name bz1-dev1 --keys-file ./keys.yaml --listen-addr :8080 \
  --system-namespace kubeport-system --debug
```

无鉴权本地调试改用 `--allow-anonymous --debug`。热加载开发：`make watch-api`（air 监听 `.go` 文件；Inspector 磁盘直读并经 `/__dev/inspector-meta` 自动刷新），前端另开 `make web-dev`（Vite 代理 `/v1`、`/docs` 到 `KP_CONSOLE_API`，默认 `http://127.0.0.1:8080`）。用 `curl -s 127.0.0.1:8080/v1/version` 确认 commit 与 `git rev-parse --short HEAD` 一致，避免仍在跑旧进程。

常用启动参数：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--cluster-name` | `local` | 集群名；请求的 `?cluster=`/`X-Kubeport-Cluster` 必须匹配 |
| `--cluster-display-name` / `--cluster-region` | 空 | 控制台展示名与区域标签 |
| `--listen-addr` | `:8080` | 监听地址 |
| `--enable-console` | `true` | 内嵌运维控制台（`/`）与 OpenAPI Inspector（`/docs`）；`false` 为纯 API 模式 |
| `--console-dir` | 空 | 从磁盘目录提供控制台 bundle（前端开发用，优先于内嵌产物） |
| `--inspector-file` | 空 | 磁盘 `inspector.html`，用于热加载调试 |
| `--keys-file` | 空 | 静态 API Key 存储（YAML） |
| `--keys-reload-interval` | `5s` | Key 热加载间隔（负数关闭） |
| `--trusted-jwks-url` / `--trusted-jwt-issuer` / `--trusted-jwt-audience` | 空 | 委派 JWT 验签；JWT 必须携带非空 `namespaces` 或可映射的组声明 |
| `--trusted-jwt-allow-admin` | `false` | 允许 JWT 以 `namespaces: ["*"]` 获得超管 |
| `--oidc-groups-claim` / `--oidc-namespace-prefix` / `--oidc-admin-group` | `groups` / 空 / 空 | 无 `namespaces` 声明时按 IdP 组映射命名空间（如 `kp-ns-team-a` → `team-a`），指定组获得超管 |
| `--oidc-issuer` / `--oidc-client-id` / `--oidc-scopes` / `--oidc-redirect-uri` | 空 / 空 / `openid,profile,email` / 空 | 控制台无状态 OIDC 登录（Authorization Code + PKCE，无 client secret）；公开于 `GET /v1/auth/config` |
| `--enable-impersonation` | `false` | 为受限调用方转发 K8s User Impersonation |
| `--enable-k8s-proxy` | `true` | 白名单原生 CRD 聚合与 `/v1/k8s/...` 透传 |
| `--system-namespace` | `kubeport-system` | 平台 ConfigMap 所在命名空间 |
| `--sts-signing-key` | 空 | Ed25519 PKCS#8 私钥（文件路径或内联 PEM） |
| `--external-url` | 空 | 对外 URL，作为 STS `iss` 与 OpenAPI `servers` |
| `--caller-qps` / `--caller-burst` / `--caller-max-streams` | `0`（不限） | 按调用方限流与并发流上限 |
| `--default-storage-class` / `--shared-storage-class` / `--default-registry` | 空 | 覆盖目录中报告的默认存储/镜像仓库 |
| `--brand-name` / `--cli-binary` | `kubeport` / `kpctl` | 品牌名与错误提示中引用的 CLI 名 |
| `--allow-anonymous` / `--debug` | `false` | 仅限本地调试 |

### 2.1 Web 控制台

`kp-apiserver` 在 `/` 提供内嵌的高密度运维控制台（`web/`，React 19 + Vite），`/docs` 保留 OpenAPI Inspector。控制台不引入数据库、会话或业务逻辑，只消费本文档描述的 REST API：

- **能力自适应**：`/v1/capabilities` 与 `/v1/openapi.json?installed=true` 决定可见模块、资源与操作；未在 `contracts/policy.go` 白名单中的 CRD 不会出现。
- **四种登录**：静态 API Key、用户名 + 密码（用户注册表中的账号，`POST /v1/auth/login` 换取 Ed25519 会话令牌）、匿名（仅 `--allow-anonymous`）、无状态 OIDC Authorization Code + PKCE（浏览器直连 IdP，网关仅按 JWKS 验签）。密码以 PBKDF2-HMAC-SHA256 加盐存储，令牌默认 12h（`api.sessionTtl`），改密或删除用户会立即使旧令牌失效。
- **无状态凭证**：凭证存于浏览器 `localStorage`，以 `Authorization: Bearer` 发送，不使用 Cookie；OIDC 访问令牌过期时用 refresh token 静默续期。
- **构建**：`make web-install`、`make web-dev`、`make web-verify`、`make web-test`、`make web-build`；`make build` 会先构建 bundle 再经 `go:embed` 打入二进制，`make test` 会先跑 `bun test`。`--console-dir` 可指向 `web/dist` 覆盖内嵌产物，`--enable-console=false` 关闭控制台。
- **OIDC 配置**：`--oidc-issuer` / `--oidc-client-id` 同时非空时登录页展示 OIDC 按钮并通过 `GET /v1/auth/config` 公开（无 secret）；后端验签仍需 `--trusted-jwks-url`，`iss` 默认继承 `--oidc-issuer`。

---

## 3. 部署指南（Helm）

伞状 Chart 位于 [`charts/kubeport`](./charts/kubeport)，聚合无状态 `kp-apiserver`、可选 `tenant-rbac`、可选 `vmgw` 与 11 个 OCI Subchart。全部 Subchart 均来自 `oci://ghcr.io/scclabs/charts`。

### 3.1 准备 Key

```bash
# 生成密钥与 keys.yaml 条目（只含 SHA-256，明文只交付一次）
kpctl auth keygen --user internal-platform --namespaces '*'
kpctl auth keygen --user acme-platform --key-id acme --namespaces acme \
  --expires-at 2027-12-31T00:00:00Z --qps 10 --burst 20 --max-streams 10

kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys --from-file=keys.yaml=./keys.yaml
```

### 3.2 默认部署（网关 + 6 个发布子项目）

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.6.0 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

### 3.3 仅网关模式

集群已单独维护 Operator 时，关闭默认开启的 6 个发布子项目：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.6.0 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --set workspace.enabled=false --set sshgw.enabled=false \
  --set voltrash.enabled=false --set devbox.enabled=false \
  --set trainjob.enabled=false --set infersvc.enabled=false
```

### 3.4 本地渲染校验

```bash
helm dependency build charts/kubeport && helm lint charts/kubeport \
  && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

### 3.5 配置项

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `image.repository` / `image.tag` | `ghcr.io/scclabs/kubeport` / `""` | 镜像仓库与标签（空则跟随 `.Chart.AppVersion`） |
| `image.pullPolicy` | `IfNotPresent` | 拉取策略 |
| `api.enabled` | `true` | 是否部署 `kp-apiserver` |
| `api.imageTag` | `""` | 覆盖镜像标签 |
| `api.replicas` | `1` | 副本数；无状态可水平扩展，`> 1` 时必须提供 `api.sts.signingKeySecret`（否则渲染失败，避免各副本各自生成临时签名键） |
| `api.listenAddr` | `:8080` | 监听地址 |
| `api.clusterName` | `""` | 集群名（默认 `.Release.Name`） |
| `api.displayName` / `api.region` | `""` | 展示名与区域标签 |
| `api.externalURL` | `""` | 对外 URL，写入 OpenAPI `servers` 与 STS `iss` |
| `api.enableConsole` | `true` | 是否启用 `/` 控制台与 `/docs` Inspector |
| `api.oidc.issuer` / `clientId` / `scopes` / `redirectUri` | `""` / `""` / `[openid, profile, email]` / `""` | 控制台 OIDC 登录；`issuer` 与 `clientId` 同时非空才启用 |
| `api.oidc.groupsClaim` / `namespacePrefix` / `adminGroup` | `groups` / `""` / `""` | JWT 组声明与命名空间/超管映射 |
| `api.trustedJwtAudience` | `""` | 委派 JWT `aud` 校验 |
| `api.impersonation.enabled` | `false` | 开启 User Impersonation 并渲染 `tenant-rbac.yaml` |
| `api.k8sProxy.enabled` | `true` | 白名单 CRD 聚合与 `/v1/k8s/...` 透传 |
| `api.defaultStorageClass` / `api.sharedStorageClass` / `api.defaultRegistry` | `""` | 默认存储类、共享 RWX 存储类与镜像仓库前缀 |
| `api.storageClasses` | `[]` | 存储目录白名单（`name`/`displayName`/`accessModes`）；空则暴露全部并脱敏 |
| `api.rbac.writeAPIGroups` / `writeResources` / `readOnlyAPIGroups` | 见 `values.yaml` | `ClusterRole` 权限白名单（严禁 `secrets`/RBAC/`leases`） |
| `api.keysSecret` / `api.keysSecretKey` | `""` / `keys.yaml` | 静态 Key Secret 名称与键名 |
| `api.keysReloadInterval` | `5s` | Key 热加载轮询间隔 |
| `api.users.enabled` / `api.users.configMap` | `true` / `""` | 控制台「用户管理」注册表 ConfigMap（仅存 API Key 的 SHA-256 与密码哈希）；空名自动为 `<release>-kp-users` |
| `api.sessionTtl` | `12h` | 用户名 + 密码登录签发的会话令牌有效期（最大 24h，需共享 `api.sts.signingKeySecret`） |
| `api.rateLimit.qps` / `burst` / `maxStreams` | `0` / `0` / `0` | 按调用方默认限流（`0` 不限），Key 级 `rateLimit` 优先 |
| `api.trustedJwksUrl` / `api.trustedJwtIssuer` | `""` / `""` | 委派 JWT 的 JWKS URL 与 `iss` |
| `api.trustedJwtAllowAdmin` | `false` | 是否允许 JWT 获得超管 |
| `api.allowAnonymous` | `false` | 仅限本地调试 |
| `api.sts.signingKeySecret` / `signingKeySecretKey` | `""` / `sts.key` | Ed25519 私钥 Secret |
| `api.service.type` / `api.service.port` | `ClusterIP` / `80` | Service |
| `api.gateway.enabled` 等 | `false` | 生成 `gateway.networking.k8s.io/v1` `HTTPRoute`（`parentName`/`parentNamespace`/`sectionName`/`host`/`annotations`） |
| `api.resources` | `100m/128Mi` → `1/512Mi` | 资源请求与上限 |
| `vmgw.*` | 见下文 | 指标网关（默认 `vmgw.enabled=false`） |
| `<subchart>.enabled` | 发布 `true` / 实验性 `false` | 子项目总开关 |

不开启 `api.k8sProxy.enabled` 时，`ClusterRole` 自动回收所有 CRD/PVC 写权限，仅保留 `fileservers` 心跳 `patch` 与 `pods/exec`。

---

## 4. 认证、隔离与安全

1. **Fail-Closed 认证**（`apiserver/auth`）：未提供 `--keys-file`、`--trusted-jwks-url` 或 `--allow-anonymous` 时拒绝启动。每个凭据必须显式声明非空 `namespaces`：`["*"]`（只能单独出现）即集群管理员，其余为限定命名空间；缺失或为空直接拒绝加载。委派 JWT 在无 `namespaces` 声明时可按 IdP 组映射（`--oidc-namespace-prefix`）或由 `--oidc-admin-group` 显式授予超管，映射结果为空同样拒绝。`keys.yaml` 严格解析，拼错字段（`namespace:`、`workspace:`）、缺 `user`、重复 `hash` 均导致加载失败；解析失败时热加载保留旧 Key 集合。静态 Key 支持 `expiresAt`。
2. **命名空间 AuthZ**：受限 Principal 的任何跨命名空间访问返回 `403`；集群级资源与跨命名空间列表/Watch 仅 `IsClusterAdmin()` 放行；非管理员访问 `GET /v1/overview` 必须带 `?namespace=`，且不返回全集群命名空间总数；`?cluster=` 不匹配立即 `404`。
3. **可选 Kubernetes Impersonation**：开启后注入 `Impersonate-User: kubeport:{user}` 与 `Impersonate-Group: kubeport:ns:{namespace}`，配合 `tenant-rbac.yaml` 中的 `kubeport:namespace-member` `ClusterRole` 做二次 RBAC 隔离（集群管理员不注入）；空间管理员额外加入 `kubeport:ns-admin:{namespace}`，由 `tenant-rbac-admin.yaml` 的 `kubeport:namespace-admin` 授予本空间 `fileservers`/`sshgateways`/`tokenratelimitpolicies` 写权限。两个 `ClusterRole` 均与 `contracts/policy.go` 逐资源一一对应，由 `test/boundary` 强制。
4. **白名单透传**：仅转发显式登记的 GVR 与动词；`secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 及全部 RBAC/准入/证书 API 永不登记；`status` 子资源只读，`exec`/`logs`/`scale` 等原生子资源不暴露。
5. **无裸 Pod 写入**：网关不存在创建、Patch 或删除裸 `Pod` 的路径；排障统一走工作负载的 `:logs`/`:exec`/`:diagnose`（支持 `?pod=`/`?rank=`/`?replica=`）。
6. **敏感资源隔离**：能力探测跳过核心 v1 Group 与 RBAC/准入/认证/证书/协调/扩展等管理 API；`StorageClass.parameters` 永不返回；Helm `ClusterRole` 严禁 `secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`。
7. **限流与审计**：每个 Principal 独立令牌桶（`--caller-qps`/`--caller-burst`）与并发流上限（`--caller-max-streams`），超限 `429`（`CLUSTER_BUSY`、`retryable: true`）；写操作、`:exec`、STS 签发与 `401`/`403`/`429` 拒绝以 `Info` 级 `apiserver: audit` 日志留痕（`caller`、`method`、`path`、`namespace`、`status`、`requestId`）。需要缓冲的 JSON 响应上限 64 MiB，超出 `502` 并提示用 `?limit=&continue=` 分页。

---

## 5. 内外部平台接入

唯一隔离与配额单元是 `Workspace`；不引入租户 CRD、不强制命名前缀、不加外部数据库。

| 角色 | `keys.yaml` | 边界 |
| --- | --- | --- |
| 集群管理员 `cluster-admin` | `namespaces: ["*"]` | 管理 `Workspace`、`ResourcePool`、`InstanceType`、`FileServer`、`TokenRateLimitPolicy`、跨命名空间列表/Watch，以及 `/v1/admin/users` 用户注册表 |
| 空间管理员 `workspace-admin` | `namespaces: ["acme"]`（可多空间或 `acme-*` 前缀） | 所属空间内全部读写，含本空间治理对象（`fileservers`、`tokenratelimitpolicies`、`sshgateways`）；无集群级资源与用户管理 |
| 空间成员 `workspace-member` | `namespaces: ["acme"]` + 可选 `rateLimit`/`expiresAt` | 所属空间内普通工作负载、存储与排障；本空间治理对象只读 |

省略 `role` 时按 `namespaces` 推导（`["*"]` → `cluster-admin`，其余 → `workspace-member`），旧 `keys.yaml` 无需改动。

**控制台用户管理**：集群管理员在控制台「管理 → 用户管理」创建用户、设置初始密码、下发一次性 API Key、轮换密钥或删除；数据保存在 `<release>-kp-users` ConfigMap 的 `keys.yaml` 键中（API Key 只存 SHA-256，密码只存 PBKDF2 加盐哈希，绝无明文）。密码登录成功后由网关签发 Ed25519 会话令牌（`aud=kubeport-console`），每次请求仍以注册表为准，改密、删除、到期即时失效。`kp-apiserver` 每 10s 轮询该 ConfigMap，`kubectl edit` 同样生效；引导用的 `--keys-file` 始终叠加生效，注册表损坏或不可写也不会锁死管理员。对应 API 为 `GET/POST /v1/admin/users`、`PATCH/DELETE /v1/admin/users/{user}`、`POST /v1/admin/users/{user}/rotate`，仅 `cluster-admin` 可调用。

**外部客户（`acme`）可访问**：

- 本空间工作负载与数据卷读写：`/v1/namespaces/acme/{devboxes,devboxcommits,devboxoperations,imagebuilds,traintasks,traintaskgroups,benchmarksuites,inferenceservices,lorabindings,modelroutes,rolloutchannels,sshroutes,persistentvolumeclaims}`（及 `/v1/k8s/...` 别名）。
- 本空间排障、WebDAV 会话与 STS：`:diagnose`、`:logs`、`:exec`、`POST /v1/namespaces/acme/volumes:file-session`、`POST /v1/sts/token?namespace=acme`。
- 本空间只读：`GET /v1/namespaces/acme/overview`、`instancetypes`、`storageclasses`、`usage`，以及 `fileservers`、`tokenratelimitpolicies`、`sshgateways`、`resourceusages`。
- 公共元数据：`GET /v1/whoami`、`/v1/capabilities`、`/v1/openapi.json`、`/v1/version`。

**禁止（`403`）**：集群级资源读写（`/v1/workspaces`、`/v1/resourcepools`、`/v1/instancetypes` 写、`/v1/storageclasses` 全量、`/v1/clustermodels`、`/v1/clusterdatasets`、`/v1/imageprewarms`、`/v1/sshgatewayclasses`）、跨命名空间列表/Watch、本空间治理对象（`fileservers`、`tokenratelimitpolicies`、`sshgateways`）的写操作。

`keys.yaml` 示例：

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
  - user: acme-metrics
    keyID: acme-metrics
    namespaces: ["acme"]
    scopes: ["metrics:read"]
    hash: <sha256>
```

Secret 以目录方式挂载，网关每 `keysReloadInterval` 原子替换；吊销只需删除条目，到期返回 `401`。带 `scopes` 的 Key 调用控制面 API 一律 `403`，只能用于 `/v1/auth/verify`、`/v1/whoami`、`/v1/version`。

**开户模板**（管理员执行 `POST /v1/workspaces` 或 `kubectl apply`）：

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

---

## 6. REST API 参考

所有响应使用统一错误信封 `{"code","message","hint","retryable"}`，并回写 `X-Request-Id`。`kp-apiserver` 基于 `contracts/crds/` 中全部 **26 个锁定 CRD** 与核心 `PersistentVolumeClaim` 自动生成强类型 OpenAPI 3.1 契约（`GET /v1/openapi.json`，支持 `?installed=true` 按已装算子裁剪）。

### 6.1 探针、认证与数据面

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /healthz` / `GET /readyz` | 公开 | 存活/就绪探针 |
| `GET /v1/version` | 公开 | 版本、Commit、构建时间、品牌、集群名与区域 |
| `GET /v1/openapi.json` | 公开 | 完整 OpenAPI 3.1（优先实时拉取集群白名单 CRD Schema，30s 刷新并带 `ETag`/`304`；回退编译期快照；`?installed=true` 仅输出已安装算子） |
| `GET /.well-known/jwks.json` | 公开 | Ed25519 STS 公钥（RFC 8037 OKP JWKS） |
| `GET /v1/whoami` | Bearer | 当前主体（`user`、`namespaces`、`scopes`、`isClusterAdmin`） |
| `GET\|POST /v1/auth/verify` | Bearer / `X-Api-Key` / STS JWT | 边缘前向鉴权；校验 `?namespace=`、`?audience=`、`?scope=`、`?require_namespace=true`（对应 `X-Kubeport-*` 头；头与查询参数冲突时 `400`） |
| `POST /v1/sts/token` | Bearer | 签发绑定集群与命名空间作用域的短期 Ed25519 STS JWT |

### 6.2 能力、概览与只读目录

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/capabilities` | 认证调用方 | 已安装的 11 个算子模块、特性开关与平台默认值 |
| `GET /v1/overview` | 带 `?namespace=`（管理员可不带） | 集群/命名空间资源与工作负载计数（Informer 缓存） |
| `GET /v1/namespaces/{ns}/overview` | 命名空间 | 工作负载、数据卷、Pod 计数与所属 `Workspace` 只读摘要 |
| `GET /v1/instancetypes[/{name}]` | 管理员 / 命名空间 | 碎片感知 `schedulableCount` 目录；`?raw=true` 或写请求透传原生 `InstanceType` |
| `GET /v1/namespaces/{ns}/instancetypes[/{name}]` | 命名空间 | 按 `Workspace.spec.resourcePools` 裁剪的目录 |
| `GET /v1/storageclasses[/{name}]` | 管理员 / 命名空间 | 脱敏存储目录（永不返回 CSI `parameters`），按 `Workspace.spec.storagePools` 过滤 |
| `GET /v1/namespaces/{ns}/usage` | 命名空间 | 计量聚合；`?from=`、`?to=`（RFC3339）与 `?groupBy=workload\|kind\|instanceType` |

镜像仓库不由网关代理：每个 Workspace 由 `workspace` 算子管理同名 Harbor project，连接信息（`status.registry` 的 `phase`、`project`、`ociPrefix`、`consoleURL`、`apiURL`、`storageQuotaBytes`）经 overview 透传。

### 6.3 排障与数据面会话

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/namespaces/{ns}/{workload}/{name}:diagnose` | 4 维诊断（资源状态/Conditions + Kueue 队列接纳 + Pod 与崩溃前 50 行日志 + Warning Events）。`{workload}`：`devboxes`、`imagebuilds`、`traintasks`、`traintaskgroups`、`benchmarksuites`（别名 `benchmarks`）、`inferenceservices` |
| `GET /v1/namespaces/{ns}/{workload}/{name}:logs` | 8 跳 Owner 图日志流；`?pod=`、`?container=`、`?tailLines=`、`?follow=true`、`?previous=true`、`?role=`、`?rank=`、`?replica=` |
| `POST /v1/namespaces/{ns}/{workload}/{name}:exec` | 非交互命令执行，body `{"command":[...],"container","pod","role","rank","replica"}` |
| `GET /v1/namespaces/{ns}/volumes/{name}:diagnose` | PVC 诊断（Pending/StorageClass/扩容、RWO 多消费方、Warning Events） |
| `POST /v1/namespaces/{ns}/volumes:file-session` | 唤醒 `FileServer/default`（写 `fileserver.scclabs.dev/last-active`）并签发 WebDAV STS JWT；不存在时 `404` |

### 6.4 CRD 聚合与原生透传

简洁路径：`/v1/[namespaces/{ns}/]{plural}[/{name}[/status]]`；集群管理员跨命名空间列表/Watch：`GET /v1/{plural}`；原生别名：`/v1/k8s/api/v1/...`、`/v1/k8s/apis/{group}/{version}/...`。

| 分类 | 资源 |
| --- | --- |
| 命名空间可读写 | `persistentvolumeclaims`、`devboxes`、`devboxcommits`、`devboxoperations`、`imagebuilds`、`inferenceservices`、`lorabindings`、`modelroutes`、`rolloutchannels`、`sshroutes`、`benchmarksuites`、`traintaskgroups`、`traintasks` |
| 管理员可写（命名空间级租户只读） | `fileservers`、`tokenratelimitpolicies`、`sshgateways` |
| 管理员可写（集群级） | `workspaces`、`instancetypes`、`resourcepools`、`clustermodels`、`clustermodelpools`、`clusterdatasets`、`clusterdatasetpools`、`imageprewarms`、`sshgatewayclasses` |
| 严格只读 | `resourcemeters`、`resourceusages` |
| 永久禁止 | `secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 与全部 RBAC/准入/证书 API |

支持 `GET`（含 `?watch=true`）、`HEAD`、`POST`、`PUT`、`PATCH`（Merge/JSON Patch/SSA/Strategic Merge）、`DELETE`。简洁路径 `POST`/`PUT` 省略 `apiVersion`/`kind` 时按路由补全（冲突值 `400`）；响应默认过滤 `managedFields`、`selfLink`、`clusterName`、`finalizers`、`ownerReferences`、`deletionGracePeriodSeconds` 与 `last-applied-configuration`（`?includeManagedFields=true` 保留）；上游 Kubernetes `Status` 错误归一化为统一信封。

`kp-apiserver` 本身不提供业务 CRUD：业务对象一律经此路径收发原生 CR，或直接 `kubectl apply`。

---

## 7. `kpctl` CLI 与 MCP

### 7.1 配置与机器模式

- 配置文件 `~/.kubeport/config.yaml`（`KP_CONFIG` 覆写）；环境变量 `KP_CONTEXT`、`KP_SERVER`（兼容 `KP_API_URL`）、`KP_API_KEY`、`KP_NAMESPACE`（兼容 `KP_WORKSPACE`）。
- `KP_AGENT=1`：禁用交互提示与 ANSI 色彩，默认 `-o json`，错误结构化返回；所有子命令支持 `--help-json`。

### 7.2 常用命令

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl auth whoami
kpctl auth sts --audience fileserver --scope files:rw
kpctl auth keygen --user acme --namespaces acme --expires-at 8760h --qps 10
kpctl cluster status
kpctl capabilities
kpctl types                        # 碎片感知可调度槽位
kpctl storageclass                 # 脱敏存储目录
kpctl usage --group-by workload
kpctl volume session              # 唤醒 FileServer/default 并签发 STS
kpctl volume ls /
kpctl volume cp ./train.py datasets:/train.py
kpctl volume diagnose datasets
kpctl diagnose devbox/pt-dev -n team-a
kpctl logs traintask run-1 -n team-a --rank 0 --follow
kpctl exec devbox pt-dev -n team-a -- nvidia-smi
KP_AGENT=1 kpctl mcp serve
```

`kpctl diagnose <kind>/<name>` 支持 `devbox`、`imagebuild`、`traintask`、`traintaskgroup`、`benchmark`、`inferenceservice`、`volume`。

### 7.3 MCP 工具（`kpctl mcp serve`）

启动时探测 `/v1/capabilities`，动态暴露最多 7 个 STDIO 只读/排障工具：

| 工具 | 依赖能力 | 用途 |
| --- | --- | --- |
| `kp_capabilities` | 始终 | 已安装模块、特性开关与平台默认值 |
| `kp_instancetypes_list` | `instanceTypes` | 算力规格与实时可调度槽位 |
| `kp_storageclasses_list` | `storageClasses` | 脱敏存储类目录 |
| `kp_usage_query` | `usage` | 时间窗与维度计量聚合 |
| `kp_workload_diagnose` | `diagnose` | 6 类工作负载与 Volume 的 4 维诊断 |
| `kp_workload_logs_exec` | `diagnose` | 8 跳 Owner 图日志与非交互执行 |
| `kp_volume_transfer` | `fileSession` | FileServer STS 会话与 WebDAV 列目录 |

---

## 8. 监控指标网关 `vmgw`

`vmgw` 是无状态数据面网关，按命名空间隔离只读查询 VictoriaMetrics；监控流量不经 `kp-apiserver`，只回调它做鉴权。开启：`vmgw.enabled=true` 与 `vmgw.upstreamURL`（指标上游）、`vmgw.kubeportURL`（`kp-apiserver` 地址）。

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `vmgw.upstreamURL` | `""` | VictoriaMetrics 查询地址 |
| `vmgw.kubeportURL` | `""` | `kp-apiserver` 基址 |
| `vmgw.expectedAudience` / `requiredScope` | `metrics` / `metrics:read` | STS `aud` 与 scope |
| `vmgw.authCacheTTL` | `30s` | `/v1/auth/verify` 缓存 |
| `vmgw.maxRange` / `maxPoints` | `336h` / `11000` | 查询跨度与点数护栏 |
| `vmgw.maxConcurrentPerNamespace` | `8` | 单命名空间并发上限 |
| `vmgw.upstreamTimeout` | `30s` | 上游超时 |
| `vmgw.ingress.*` / `vmgw.service.*` / `resources` | — | 暴露方式与资源 |

- 调用方：用户 Grafana 用只读 Key（`kpctl auth keygen --namespaces acme --scopes metrics:read`）；控制台/脚本用 `POST /v1/sts/token`（`audience: metrics`、`scope: metrics:read`）。
- 端点：`/api/v1/query`、`query_range`、`series`、`labels`、`label/<name>/values`、`query_exemplars`、`status/buildinfo`，以及 `/healthz`、`/readyz`、`/version`；其余（`metadata`、`admin`、`export`、`import`、`write`、`federate`、`graphite`）不开放。
- 网关删除客户端所有 `extra_*` 参数后强制追加 `extra_label=namespace=<已验证命名空间>`；隔离依赖采集侧把 `namespace` 标签设置为 Pod 命名空间（`honor_labels: false` + relabel）。
- Grafana 数据源：URL `https://<metrics-host>/ns/acme/prometheus`，Header `Authorization: Bearer <metrics key>`。`Workspace.status.observability` 提供 `metricsURL` 与 `grafanaURL`。
- 多租户托管 Grafana：每个 Workspace 一个 Org 与一个只读数据源，OIDC 登录 + `org_mapping`；Org 只是 UI 隔离，真正隔离在 `vmgw` 的 `extra_label`。

---

## 9. 生态子项目

11 个 Operator 在各自仓库自治维护，作为 OCI Subchart 聚合于 `charts/kubeport`。

### 发布子项目（Helm 默认开启）

| 子项目 | API Group / CRD | 用途 |
| --- | --- | --- |
| [`workspace`](https://github.com/scclabs/workspace) | `workspace.scclabs.dev/v1alpha1`（`Workspace`、`ResourcePool`、`InstanceType`） | 多租户隔离命名空间、`ResourceQuota`/`LimitRange`、网络隔离、Kueue 队列、共享 RWX 存储与平台配置 |
| [`sshgw`](https://github.com/scclabs/sshgw) | `sshgw.scclabs.dev/v1alpha1`（`SSHGatewayClass`、`SSHGateway`、`SSHRoute`） | 基于 `sshpiper` 的多租户 SSH 反向代理，公钥鉴权、CIDR ACL 与源 IP 保留 |
| [`voltrash`](https://github.com/scclabs/voltrash) | `voltrash.scclabs.dev` | 回收站 PVC 保留期与延迟安全清理 |
| [`devbox`](https://github.com/scclabs/devbox) | `devbox.scclabs.dev/v1alpha1`（`DevBox`、`DevBoxCommit`、`DevBoxOperation`、`ImagePrewarm`） | 交互式 AI 开发环境，OverlayFS 启动、在线镜像提交与无 GPU 预拉取 |
| [`trainjob`](https://github.com/scclabs/trainjob) | `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`） | 基于 Kubeflow Trainer v2 与 Kueue 的分布式训练、超参扫描与 NCCL 压测 |
| [`infersvc`](https://github.com/scclabs/infersvc) | `infer.scclabs.dev/v1alpha1`（`InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy`） | 分布式推理与 MaaS 网关，`Deployment`/LWS、`llm-d` EPP 路由、Multi-LoRA 与 RPM/TPM 限速 |

### 实验性子项目（`<subchart>.enabled=false`）

| 子项目 | API Group / CRD | 用途 |
| --- | --- | --- |
| [`fileserver`](https://github.com/scclabs/fileserver) | `fileserver.scclabs.dev/v1alpha1`（`FileServer`） | 基于 `dufs` 的 HTTPS/WebDAV 文件服务，STS 前向鉴权与闲置缩容 |
| [`imgbuild`](https://github.com/scclabs/imgbuild) | `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`） | 无根 BuildKit 集群内镜像构建与推送 |
| [`modelhub`](https://github.com/scclabs/modelhub) | `modelhub.scclabs.dev/v1alpha1`（`ClusterModelPool`、`ClusterModel`） | Harbor（OCI v1.1 / ModelPack）模型资产注册与只读投影 |
| [`metering`](https://github.com/scclabs/metering) | `metering.scclabs.dev/v1alpha1`（`ResourceMeter`、`ResourceUsage`） | UTC 小时窗口计量 CPU、内存、GPU、RDMA 与 PVC 用量 |
| [`datadock`](https://github.com/scclabs/datadock) | `datadock.scclabs.dev/v1alpha1`（`ClusterDatasetPool`、`ClusterDataset`） | 公共数据集只读 Shadow PV/PVC 与 Pod 挂载注入 |

上游生态：Kueue、LeaderWorkerSet、Gateway API / Inference Extension / `llm-d`、Envoy AI Gateway、Kubeflow Trainer、JobSet、Cilium、KEDA、vLLM/SGLang/Triton、containerd/BuildKit、Harbor/ModelPack、`sshpiper`/`dufs`。`kp-apiserver` 在编译期与全部算子解耦，运行时通过 Kubernetes Discovery 探测已安装能力。

---

## 10. 开发指南

### 10.1 日常校验

```bash
make fmt && make verify && make build && make test && make lint
make sync-crds    # 从 Chart.yaml 锁定的子 Chart 重新提取 contracts/crds/（需 helm 与 OCI 凭据）
make verify-crds  # 校验 contracts/crds/ 与 Chart.yaml 无漂移（CI 门禁）
helm dependency build charts/kubeport && helm lint charts/kubeport \
  && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

### 10.2 目录结构

```
pkg/
  wellknown/           公共标签/注解/ConfigMap 常量
  identity/            Principal 模型与命名空间作用域校验
  kinds/               内置资源与能力 Kind 目录
  version/             编译注入版本
  domain/v1/           管理/目录/计量/诊断/STS DTO 与 OpenAPI Schema 导出
  domain/compiler/     零 IO 纯函数（槽位、脱敏、用量、诊断、PVC 分类）
apiserver/
  api/                 响应/错误码/请求辅助与静态 OpenAPI 3.1 构建
  auth/                API Key、JWKS JWT 与 Impersonation
  cache/               只读缓存、能力探针与 8 跳拓扑
  handlers/            目录、用量、排障与 FileServer 会话
  sts/                 Ed25519 签发与 JWKS
  k8sproxy/            白名单零翻译透传
  server/              chi 路由、安全头、SPA 控制台与内嵌 inspector.html
  apiserver.go         装配与优雅停机
  discovery.go         CRD 能力探测
  namespace_scope.go   作用域校验与存在性检查
  kindapi.go           K8s 错误映射
  stream.go / exec.go  日志流与非交互执行
  authverify.go        /v1/auth/verify
  v1.go                capabilities/STS/JWKS
  http_table.go        路由表装配
  routes.go / queries.go / remote.go  whoami、概览与集群头校验
cli/
  ui/                  配置、输出与 KP_AGENT
  apiclient/           REST/流式/WebDAV 客户端
  cmd/                 Cobra 子命令
  mcp/                 STDIO MCP 服务
vmgw/                  VictoriaMetrics 隔离查询网关
web/                   React 19 + Vite 运维控制台（构建产物经 go:embed 打入 kp-apiserver）
cmd/                   三个二进制入口
charts/kubeport/       伞状 Helm Chart
contracts/             embed.go、policy.go、crds/：make sync-crds 提取的 CRD 快照与读写策略
test/
  boundary/            包边界、去业务逻辑与 RBAC 最小权限门禁
  integration/         Fake K8s 端到端测试
```

### 10.3 红线

- **严禁业务逻辑与字段翻译**：不得新增业务资源 CRUD 处理器、DTO→CRD 编译器、后台 Reconciler、Lease 选主或跨算子投影。业务能力在对应子项目实现，经 `make sync-crds` 固化契约并在 `apiserver/k8sproxy/rules.go`（实际策略表在 `contracts/policy.go`）登记白名单。
- **新增 CRD** 必须在策略表中显式归类（可写/只读/管理员可写），否则 `test/boundary` 失败。
- **严禁暴露 Secret 与 RBAC**：探测与透传跳过 `secrets`、`nodes`、RBAC/准入/证书 API；`ClusterRole` 不得含 `secrets`、`rbac.authorization.k8s.io`、`leases`。
- **无裸 `Pod` 路由**：排障只经工作负载 `:logs`/`:exec`/`:diagnose`。
- `contracts/crds/` 全部由脚本生成，禁止手工编辑；字段修复在子项目完成并发布新 Chart 后重新同步。
- Agent 机器模式（`KP_AGENT=1`）行为必须保持稳定，错误一律结构化返回。

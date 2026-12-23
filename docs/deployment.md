# 部署指南（Helm 与启动参数）

伞状 Chart 位于 [`charts/kubeport`](../charts/kubeport)，核心聚合 12 个来自 `oci://ghcr.io/scclabs/charts` 的独立 Kubernetes Operator Subchart（内部平台与外部客户直接对接 `kube-apiserver` 操作原生 CRD），并提供默认关闭（`api.enabled=false`）、作为产品设计参考与按需排障使用的无状态管理面 `kp-apiserver`、内嵌 Web 控制台与可选 `tenant-rbac`（`kubeport:namespace-member` / `kubeport:namespace-admin` / `kubeport:namespace-viewer`）。

## 1. 前置节点底座（L0）按需独立安装

`L0` 组件涉及宿主机 NRI/CSI 挂载、`kube-system` 命名空间专属 `system-node-critical` 优先级、PSA `privileged` 权限或集群级 `Node` 故障隔离，且在节点上呈全局单例共享关系，因此**不嵌入伞状 Chart 或使用方算子的 Subchart 依赖中**，而是与 CNI、GPU Operator 同级作为**独立 Helm Release** 按需前置部署：

```bash
# 1. [推荐必装：使用 devbox 无特权根盘持久化时] 部署宿主机 OverlayFS NRI 插件（10-overlay-nri）
helm upgrade --install overlay-nri oci://ghcr.io/scclabs/charts/overlay-nri \
  --version 0.3.3 \
  --namespace kube-system

# 2. [可选：需在 devbox 或 baseline Pod 内运行 docker / compose / build 时] 部署沙箱 Docker NRI 插件（20-docker-nri）
helm upgrade --install docker-nri oci://ghcr.io/scclabs/charts/docker-nri \
  --version 0.7.2 \
  --namespace kube-system

# 3. [可选：为无特权容器挂载隔离 /proc / cgroup 资源视图时] 部署资源视图 NRI 插件（05-resview-nri）
helm upgrade --install resview-nri oci://ghcr.io/scclabs/charts/resview-nri \
  --version 0.3.2 \
  --namespace kube-system

# 4. [可选：基于 GPFS / VAST NFS / CephFS 共享文件系统提供 RWO ext4 块卷时] 部署 loop-csi 驱动
helm upgrade --install loop-csi oci://ghcr.io/scclabs/charts/loop-csi \
  --version 0.2.2 \
  --namespace loop-csi-system --create-namespace

# 5. [可选：联动 training 开启 GPU/RDMA 节点故障主动诊断与自动隔离时] 部署 nodehealth 算子
helm upgrade --install nodehealth oci://ghcr.io/scclabs/charts/nodehealth \
  --version 0.4.0 \
  --namespace nodehealth-system --create-namespace
```

## 2. 默认部署（L1–L4 全套 12 个 Operator 套件）

伞状 Chart 默认启用全部 12 个 Operator（L1 治理与运营：`workspace`、`observability`、`metering`；L2 核心算力：`devbox`、`training`、`inference`；L3 接入与存储：`sshgw`、`fileserver`、`voltrash`；L4 工程与资产：`imgbuild`、`modeldock`、`datadock`），不启动管理网关与控制台：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --create-namespace \
  --wait --timeout 10m
```

如需按需裁减部分子项目，直接通过 `<subchart>.enabled=false` 关闭：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --set modeldock.enabled=false \
  --set datadock.enabled=false \
  --wait --timeout 10m
```

## 3. 开启可选参考管理面与 Web 控制台（`api.enabled=true`）

需要开启内嵌 Web 控制台（`/`）、OpenAPI Inspector（`/docs`）用于产品设计参考，或需要 REST 透传与 `kpctl` / MCP 排障时，显式设置 `api.enabled=true`（说明见 [`docs/console.md`](./console.md)）。集群内默认启用 `workspace` ServiceAccount `TokenReview` 认证；若需静态 API Key，可先生成 `keys.yaml` Secret：

```bash
# （可选）为外部平台或脚本准备静态 API Key（仅存 SHA-256，明文只交付一次）
kpctl auth keygen --user internal-platform --namespaces '*'
kpctl auth keygen --user acme-platform --key-id acme --namespaces acme \
  --expires-at 2027-12-31T00:00:00Z --qps 10 --burst 20 --max-streams 10
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys --from-file=keys.yaml=./keys.yaml

# 部署 Operator 套件并开启网关与 Web 控制台（若仅需纯 API 不开放前端，可加 --set api.enableConsole=false）
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --set api.enabled=true \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

## 4. 仅网关/控制台模式

集群已独立维护各 Operator 时，可仅开启网关/控制台并关闭 12 个子项目：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --set api.enabled=true \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --set workspace.enabled=false --set observability.enabled=false --set metering.enabled=false \
  --set devbox.enabled=false --set training.enabled=false --set inference.enabled=false \
  --set sshgw.enabled=false --set fileserver.enabled=false --set voltrash.enabled=false \
  --set imgbuild.enabled=false --set modeldock.enabled=false --set datadock.enabled=false
```

## 5. 本地渲染校验

```bash
helm dependency build charts/kubeport && helm lint charts/kubeport \
  && helm template kp charts/kubeport -n kubeport-system >/dev/null \
  && helm template kp charts/kubeport -n kubeport-system --set api.enabled=true >/dev/null
```

## 6. Helm 配置项

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `<subchart>.enabled` | 全部 12 个均为 `true` | 12 个 Operator 子项目独立总开关，可按需设为 `false` 裁减（分级与版本见 [`ecosystem.md`](./ecosystem.md)） |
| `observability.*` | 见 [`observability.md`](./observability.md) | 多租户可观测性算子与指标网关 Subchart（默认 `observability.enabled=true`，配置 `gateway.upstreamURL` 后渲染查询网关） |
| `api.enabled` | `false` | 是否启用可选的 `kp-apiserver` 管理网关与内嵌 Web 控制台 |
| `api.enableConsole` | `true` | `api.enabled=true` 时是否启用 `/` Web 控制台与 `/docs` Inspector（`false` 为纯 API 模式） |
| `image.repository` / `image.tag` | `ghcr.io/scclabs/kubeport` / `""` | 网关镜像仓库与标签（空则跟随 `.Chart.AppVersion`） |
| `image.pullPolicy` | `IfNotPresent` | 拉取策略 |
| `api.imageTag` | `""` | 单独覆盖 `kp-apiserver` 镜像标签 |
| `api.replicas` | `1` | 副本数；无状态可水平扩展，`> 1` 时必须提供 `api.sts.signingKeySecret`（否则渲染失败，避免各副本各自生成临时签名键） |
| `api.listenAddr` | `:8080` | 监听地址 |
| `api.clusterName` | `""` | 集群名（默认 `.Release.Name`） |
| `api.displayName` / `api.region` | `""` | 展示名与区域标签 |
| `api.externalURL` | `""` | 对外 URL，写入 OpenAPI `servers` 与 STS `iss` |
| `api.oidc.issuer` / `clientId` / `scopes` / `redirectUri` | `""` / `""` / `[openid, profile, email]` / `""` | 控制台 OIDC 登录；`issuer` 与 `clientId` 同时非空才启用 |
| `api.oidc.groupsClaim` / `namespacePrefix` / `adminGroup` | `groups` / `""` / `""` | JWT 组声明与命名空间/超管映射 |
| `api.trustedJwtAudience` | `""` | 委派 JWT `aud` 校验 |
| `api.impersonation.enabled` | `false` | 开启 User Impersonation 并渲染 `tenant-rbac.yaml`、`tenant-rbac-admin.yaml` 与 `tenant-rbac-view.yaml` |
| `api.k8sProxy.enabled` | `true` | 白名单 CRD 聚合与 `/v1/k8s/...` 透传 |
| `api.defaultStorageClass` / `api.sharedStorageClass` / `api.defaultRegistry` | `""` | 默认存储类、共享 RWX 存储类与镜像仓库前缀 |
| `api.harbor.url` / `publicProject` / `projectPrefix` | `""` / `public` / `""` | 可选 Harbor v2 镜像代理与外部推送令牌（Project Robot）管理地址、公共项目名与租户项目前缀（空即 1:1 对应命名空间） |
| `api.harbor.existingSecret` / `usernameKey` / `passwordKey` | `""` / `username` / `password` | 平台专用非 Admin Harbor System Robot 凭据 Secret（经 Pod `secretKeyRef` 环境变量注入，零 K8s `secrets` ClusterRole 权限） |
| `api.harbor.caConfigMap` / `caConfigMapKey` / `insecureSkipVerify` | `""` / `ca.crt` / `false` | 可选 Harbor 自定义 Root CA ConfigMap 挂载与 TLS 校验开关 |
| `api.harbor.robotDefaultDurationDays` / `robotMaxDurationDays` | `30` / `365` | 外部 `docker push`/`pull` Project Robot 令牌的默认与最大有效天数 |
| `api.storageClasses` | `[]` | 存储目录白名单（`name`/`displayName`/`accessModes`）；空则暴露全部并脱敏 |
| `api.rbac.writeAPIGroups` / `writeResources` / `readOnlyAPIGroups` | 见 `values.yaml` | `ClusterRole` 权限白名单（严禁 `secrets`/RBAC/`leases`） |
| `api.keysSecret` / `api.keysSecretKey` | `""` / `keys.yaml` | 静态 Key Secret 名称与键名（可选；集群内默认启用 `workspace` ServiceAccount `TokenReview` 认证） |
| `api.keysReloadInterval` | `5s` | Key 热加载轮询间隔 |
| `api.workspaceIdentity.accountsNamespace` / `managersNamespace` | `workspace-accounts` / `workspace-managers` | `workspace` 子项目 Tier-2 空间账号与 Tier-1 平台管理员 `ServiceAccount` 所在命名空间 |
| `api.rateLimit.qps` / `burst` / `maxStreams` | `0` / `0` / `0` | 按调用方默认限流（`0` 不限），Key 级 `rateLimit` 优先 |
| `api.trustedJwksUrl` / `api.trustedJwtIssuer` | `""` / `""` | 委派 JWT 的 JWKS URL 与 `iss` |
| `api.trustedJwtAllowAdmin` | `false` | 是否允许 JWT 获得超管 |
| `api.allowAnonymous` | `false` | 仅限本地调试 |
| `api.sts.signingKeySecret` / `signingKeySecretKey` | `""` / `sts.key` | Ed25519 私钥 Secret |
| `api.service.type` / `api.service.port` | `ClusterIP` / `80` | Service |
| `api.gateway.enabled` 等 | `false` | 生成 `gateway.networking.k8s.io/v1` `HTTPRoute`（`parentName`/`parentNamespace`/`sectionName`/`host`/`annotations`） |
| `api.resources` | `100m/128Mi` → `1/512Mi` | 资源请求与上限 |

不开启 `api.k8sProxy.enabled` 时，`ClusterRole` 自动回收所有 CRD/PVC 写权限，仅保留 `fileservers` 心跳 `patch` 与 `pods/exec`。

## 7. `kp-apiserver` 启动参数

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
| `--workspace-accounts-namespace` / `--workspace-managers-namespace` | `workspace-accounts` / `workspace-managers` | `workspace` 子项目 Tier-2 租户与 Tier-1 平台管理员 `ServiceAccount` 命名空间（经 `TokenReview` 实时验签） |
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
| `--brand-name` / `--cli-binary` | `kubeport` / `kpctl` | 品牌名与错误提示中引用的 CLI 名 |
| `--default-storage-class` / `--shared-storage-class` / `--default-registry` | 空 | 覆盖目录中报告的默认存储/镜像仓库 |
| `--harbor-url` / `--harbor-username` / `--harbor-password` | 空 | 可选 Harbor v2 地址与平台专用非 Admin System Robot 凭据（支持 `KP_HARBOR_*` 环境变量） |
| `--harbor-ca-file` / `--harbor-insecure` | 空 / `false` | 可选 Harbor Root CA 证书文件路径与跳过 TLS 校验开关 |
| `--harbor-public-project` / `--harbor-project-prefix` | `public` / 空 | 公共镜像项目名与租户命名空间映射前缀 |
| `--harbor-robot-default-duration-days` / `--harbor-robot-max-duration-days` | `30` / `365` | 外部推送令牌默认与最大有效天数 |
| `--allow-anonymous` / `--debug` | `false` | 仅限本地调试 |

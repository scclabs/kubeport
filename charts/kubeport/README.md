# `kubeport` 伞状 Helm Chart

`kubeport` 是 KubePort 官方单集群全栈 Helm Chart：部署无状态 `kp-apiserver`、可选 `tenant-rbac` Impersonation RBAC（`templates/tenant-rbac.yaml`）与内嵌 OpenAPI 3.1 Inspector（`/` 与 `/docs`），并聚合 11 个独立 Operator Subchart（6 个发布子项目默认开启，5 个实验性子项目默认关闭，均支持 `<subchart>.enabled` 按需开关）。

## 聚合 Subchart 清单

所有 Subchart 均位于 `oci://ghcr.io/scclabs/charts/<组件名>`：

| 组件名称 | 分级 | 默认启用 | 默认版本 | API Group | 核心 CRD / 职责 | 开关参数 |
| --- | --- | --- | --- | --- | --- | --- |
| `workspace` | 发布 | `true` | `0.13.0` | `workspace.scclabs.dev/v1alpha1` | `Workspace`、`ResourcePool`、`InstanceType` | `workspace.enabled` |
| `sshgw` | 发布 | `true` | `0.6.0` | `sshgw.scclabs.dev/v1alpha1` | `SSHGatewayClass`、`SSHGateway`、`SSHRoute` | `sshgw.enabled` |
| `voltrash` | 发布 | `true` | `0.4.0` | `voltrash.scclabs.dev` | PVC 回收站保留期安全延迟清理 | `voltrash.enabled` |
| `devbox` | 发布 | `true` | `0.7.0` | `devbox.scclabs.dev/v1alpha1` | `DevBox`、`DevBoxCommit`、`DevBoxOperation`、`ImagePrewarm` | `devbox.enabled` |
| `trainjob` | 发布 | `true` | `0.3.2` | `trainjob.scclabs.dev/v1alpha1` | `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite` | `trainjob.enabled` |
| `infersvc` | 发布 | `true` | `0.3.0` | `infer.scclabs.dev/v1alpha1` | `InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy` | `infersvc.enabled` |
| `fileserver` | 实验性 | `false` | `0.6.0` | `fileserver.scclabs.dev/v1alpha1` | `FileServer` | `fileserver.enabled` |
| `imgbuild` | 实验性 | `false` | `0.4.0` | `imgbuild.scclabs.dev/v1alpha1` | `ImageBuild`（无根 BuildKit 构建） | `imgbuild.enabled` |
| `modelhub` | 实验性 | `false` | `0.2.0` | `modelhub.scclabs.dev/v1alpha1` | `ClusterModelPool`、`ClusterModel`（全闪共享存储模型目录与只读投影） | `modelhub.enabled` |
| `metering` | 实验性 | `false` | `0.2.0` | `metering.scclabs.dev/v1alpha1` | `ResourceMeter`、`ResourceUsage` | `metering.enabled` |
| `datadock` | 实验性 | `false` | `0.1.0` | `datadock.scclabs.dev/v1alpha1` | `ClusterDatasetPool`、`ClusterDataset`（公共数据集只读投影与 Pod 挂载注入） | `datadock.enabled` |

`workspace` 默认开启 Pod 准入 Webhook（证书依赖 cert-manager，与 `trainjob` 相同），以及要求租户命名空间中的 `DevBox` 声明 `workspace.scclabs.dev/instance-type` 与 `kueue.x-k8s.io/queue-name` 的 `ValidatingAdmissionPolicy`（Kubernetes 1.30+）；不需要时分别设 `workspace.webhook.enabled=false`、`workspace.admissionPolicy.requireDevBoxInstanceTypeAndQueue=false`。

## 部署与调试指南

### 1. 默认部署（API 网关 + 6 个发布子项目算子）

```bash
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.4.3 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

如需一并开启实验性子项目（如 `fileserver`、`metering` 等），显式传入 `--set <subchart>.enabled=true` 即可。

### 2. 按需开关或仅部署网关模式

若集群已单独维护 Operator，可关闭默认开启的 6 个发布子项目，仅部署无状态 `kp-apiserver`：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.4.3 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --set workspace.enabled=false --set sshgw.enabled=false \
  --set voltrash.enabled=false --set devbox.enabled=false \
  --set trainjob.enabled=false --set infersvc.enabled=false
```

### 3. 本地构建依赖并渲染

```bash
helm dependency build charts/kubeport && helm lint charts/kubeport && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

### 4. 本地直连集群调试运行

```bash
go run ./cmd/kp-apiserver \
  --cluster-name bz1-dev1 --keys-file ./keys.yaml --listen-addr :8080 \
  --system-namespace kubeport-system --leader-elect=false --enable-impersonation=false --debug
```

无鉴权本地调试可改用 `--allow-anonymous --debug`。常用启动参数：`--system-namespace`（`workspace-platform` 与 `Lease` 命名空间，默认 `kubeport-system`）、`--leader-elect`、`--enable-impersonation`、`--enable-console`（`false` 关闭 Inspector）、`--default-storage-class` / `--default-registry`。

## 核心配置说明（`image.*` 与 `api.*`）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `image.repository` / `tag` | `ghcr.io/scclabs/kubeport` / `""` | 镜像仓库与标签（`tag` 为空默认跟随 `.Chart.AppVersion`） |
| `api.enabled` | `true` | 是否部署无状态 `kp-apiserver` |
| `api.replicas` | `1` | 副本数；`> 1` 时须提供 `api.sts.signingKeySecret` 并保持 `api.leaderElect=true` |
| `api.clusterName` | `""` | `/v1/overview` 与 `/v1/capabilities` 集群名（默认 `.Release.Name`） |
| `api.externalURL` | `""` | 对外完整 URL，写入 OpenAPI 3.1 `servers` 与 STS JWT `iss` |
| `api.enableConsole` | `true` | 是否启用 `/` 与 `/docs` 内嵌 OpenAPI 3.1 Inspector |
| `api.leaderElect` | `true` | 多副本下启用基于 `Lease` 的后台自愈选主 |
| `api.impersonation.enabled` | `false` | 开启 User Impersonation 并渲染 `tenant-rbac.yaml`（`kubeport:namespace-member`） |
| `api.k8sProxy.enabled` | `false` | 开放 `/v1/k8s/...` 白名单原生 Kubernetes 透传（方案 C D1=B）；仅内部平台无法直连 `kube-apiserver` 时启用 |
| `api.defaultStorageClass` | `""` | 覆盖默认块存储类（DevBox rootDisk 与 Volume 默认使用） |
| `api.sharedStorageClass` | `""` | 默认共享存储（RWX）类；为空时自动选择第一个支持 `ReadWriteMany` 的类 |
| `api.storageClasses` | `[]` | 存储类目录：为空时自动发现全部 `StorageClass`；非空时仅暴露声明的类，并可用 `displayName`/`accessModes` 覆写展示名与访问模式 |
| `api.defaultRegistry` | `""` | 覆盖默认 OCI 镜像仓库前缀（ImageBuild 与 DevBoxCommit 默认使用） |
| `api.devbox.sshGateway` | `""` | DevBox SSH 网关 `<namespace>/<name>`；为空时自动发现首个 `SSHGateway` |
| `api.devbox.rootDiskStorageClass` | `""` | rootDisk 默认 StorageClass；为空使用集群默认 StorageClass |
| `api.devbox.defaultRootDiskSize` | `""` | rootDisk 默认容量；为空使用 InstanceType 系统盘，最后按 `50Gi` |
| `api.devbox.http.enabled` | `true` | 为 `access.ports` 投射 Gateway API `HTTPRoute`/`GRPCRoute` |
| `api.devbox.http.parentRef` | `""` | Gateway API 父网关 `<namespace>/<name>`；为空复用 `api.gateway` 父网关 |
| `api.devbox.http.sectionName` | `""` | 父 Gateway 监听器 `sectionName`；为空复用 `api.gateway.sectionName` |
| `api.devbox.http.domain` | `""` | DevBox 访问域名后缀；为空使用平台 `gateway.domain` 或 `ingress.domain` |
| `api.devbox.http.scheme` | `https` | 合成 URL 的协议：`https`（TLS 监听器）或 `http`（明文监听器） |
| `api.devbox.http.publicHttpsPort` | `0` | 外部端口；`0` 使用 `gateway.port`、`ingress.port`，最后按 `443`（`http` 为 `80`） |
| `api.keysSecret` / `keysSecretKey` | `""` / `keys.yaml` | 静态 API Key Secret 名称与键名 |
| `api.keysReloadInterval` | `5s` | `keys.yaml` 热加载轮询间隔（Key 新增/轮换/吊销/`expiresAt` 无需重启） |
| `api.rateLimit.qps` / `burst` / `maxStreams` | `0` / `0` / `0` | 按调用方默认令牌桶与并发 watch/logs/exec 流上限（`0` 不限）；Key 级 `rateLimit` 优先，见 [外部公司接入](../../docs/external-access.md) |
| `api.trustedJwksUrl` / `trustedJwtIssuer` | `""` / `""` | 上游 Bearer JWT 的 JWKS 公钥 URL 与 `iss` 校验值；JWT 必须携带非空 `namespaces` 声明 |
| `api.trustedJwtAllowAdmin` | `false` | 是否允许 JWT 以 `namespaces: ["*"]` 获得集群管理员权限；默认拒绝，管理员只用静态 API Key |
| `api.allowAnonymous` | `false` | 仅限本地调试：未配置鉴权源时是否允许匿名访问 |
| `api.deprecationSunset` | `""` | 弃用写端点的 `Sunset` 头（`YYYY-MM-DD` / RFC3339）；留空不发送，待 `event=deprecated_write` 两周为零后再填 |
| `api.sts.signingKeySecret` | `""` | `/v1/sts/token` 使用的 Ed25519 PKCS#8 PEM 私钥 Secret |
| `api.rbac.writeAPIGroups` / `writeResources` | 见 `values.yaml` | 领域写权限算子 API Group 与精确资源白名单（严禁含 `secrets` / `rbac.authorization.k8s.io`） |
| `api.rbac.readOnlyAPIGroups` | 见 `values.yaml` | 供网关解析下游状态的只读 API Group |
| `api.gateway.enabled` | `false` | 是否生成 `gateway.networking.k8s.io/v1` `HTTPRoute` |
| `<subchart>.enabled` | 发布 `true` / 实验性 `false` | 对应 Subchart 总开关，Subchart 参数嵌套在各自组件键下 |

### DevBox Gateway 前置条件

`api.devbox.http.parentRef` 指向的 `Gateway` 需由平台预置，`kp-apiserver` 只投射
`HTTPRoute`/`GRPCRoute`，不创建 `Gateway` 或 `GatewayClass`。数据面所在命名空间必须能被
Workspace 的 `NetworkPolicy` 放行——Workspace Operator 默认只允许同命名空间、`ingress-nginx`、
`kubeport-system` 与 `agent-sandbox-system` 入站，因此推荐把 DevBox 专用 `Gateway` 放在
`kubeport-system`：

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: devbox
  namespace: kubeport-system
spec:
  gatewayClassName: agentgateway
  listeners:
    - name: http
      port: 18443
      protocol: HTTP
      allowedRoutes:
        namespaces:
          from: All
```

若使用 agentgateway，还需允许其控制器在被引用的命名空间创建数据面（`ServiceAccount`、
`Deployment`、`Service` 等）。例如数据面放在 `kubeport-system` 时，把控制器
`ServiceAccount` 绑定到 `agentgateway-<release>-deployer` `ClusterRole` 即可。
外部端口、协议与域名分别由 `api.devbox.http.publicHttpsPort`、`scheme`、`domain` 合成
只读的 `endpoints.ports` URL。

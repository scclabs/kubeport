# `kubeport` 伞状 Helm Chart

`kubeport` 是 KubePort 官方的单集群全栈交付 Helm Chart：内置无状态领域编排 REST API 网关（`kp-apiserver`）、可选多租户 Impersonation RBAC（`templates/tenant-rbac.yaml`）与零构建 OpenAPI 3.1 Web Inspector（`/` 与 `/docs`），并通过 OCI Helm 依赖默认聚合全套 10 个独立云原生 AI 算力生态 Operator Subchart，支持按组件独立开关（`<subchart>.enabled`）。

## 聚合 Subchart 清单

| 组件名称 | OCI 仓库 | 默认版本 | API Group | 核心 CRD / 职责 | 开关参数 |
| --- | --- | --- | --- | --- | --- |
| `workspace` | `oci://ghcr.io/scclabs/charts/workspace` | `0.6.1` | `workspace.scclabs.dev/v1alpha1` | `Workspace`、`ResourcePool`、`InstanceType` | `workspace.enabled` |
| `devbox` | `oci://ghcr.io/scclabs/charts/devbox` | `0.4.2` | `devbox.scclabs.dev/v1alpha1` | `DevBox`、`DevBoxCommit`、`ImagePrewarm` | `devbox.enabled` |
| `sshgw` | `oci://ghcr.io/scclabs/charts/sshgw` | `0.5.0` | `sshgw.scclabs.dev/v1alpha1` | `SSHGatewayClass`、`SSHGateway`、`SSHRoute` | `sshgw.enabled` |
| `fileserver` | `oci://ghcr.io/scclabs/charts/fileserver` | `0.4.0` | `fileserver.scclabs.dev/v1alpha1` | `FileServer` | `fileserver.enabled` |
| `voltrash` | `oci://ghcr.io/scclabs/charts/voltrash` | `0.3.0` | `voltrash.scclabs.dev` | PVC 回收站保留期安全延迟清理 | `voltrash.enabled` |
| `imgbuild` | `oci://ghcr.io/scclabs/charts/imgbuild` | `0.3.0` | `imgbuild.scclabs.dev/v1alpha1` | `ImageBuild`（无根 BuildKit 构建） | `imgbuild.enabled` |
| `modelhub` | `oci://ghcr.io/scclabs/charts/modelhub` | `0.1.0` | `modelhub.scclabs.dev/v1alpha1` | `ModelArtifact`、`ModelCache`、`ModelExport`、`ModelRepository` | `modelhub.enabled` |
| `metering` | `oci://ghcr.io/scclabs/charts/metering` | `0.2.0` | `metering.scclabs.dev/v1alpha1` | `ResourceMeter`、`ResourceUsage` | `metering.enabled` |
| `trainjob` | `oci://ghcr.io/scclabs/charts/trainjob` | `0.2.1` | `trainjob.scclabs.dev/v1alpha1` | `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite` | `trainjob.enabled` |
| `infersvc` | `oci://ghcr.io/scclabs/charts/infersvc` | `0.1.1` | `infer.scclabs.dev/v1alpha1` | `InferenceService`、`LoRABinding`、`RolloutChannel`、`ModelRoute`、`TokenRateLimitPolicy` | `infersvc.enabled` |

## 安装指南

### 1. 全栈部署（API 网关 + 全部 10 个算子）

```bash
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys \
  --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.2.4 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

### 2. 按需开关或仅部署网关模式

任意子组件均可直接通过 `--set <subchart>.enabled=false` 独立关闭；若集群已单独维护相关 Operator，可关闭所有 Subchart 仅部署无状态 `kp-apiserver`：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.2.4 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --set workspace.enabled=false --set devbox.enabled=false \
  --set sshgw.enabled=false --set fileserver.enabled=false \
  --set voltrash.enabled=false --set imgbuild.enabled=false \
  --set modelhub.enabled=false --set metering.enabled=false \
  --set trainjob.enabled=false --set infersvc.enabled=false
```

### 3. 从源码本地构建依赖并渲染

```bash
helm dependency build charts/kubeport
helm lint charts/kubeport
helm template kp charts/kubeport -n kubeport-system >/dev/null
```

## 核心配置说明（`image.*` 与 `api.*`）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `image.repository` | `ghcr.io/scclabs/kubeport` | `kp-apiserver` 容器镜像仓库 |
| `image.tag` | `""` | 镜像标签（为空时默认跟随 `.Chart.AppVersion`） |
| `api.enabled` | `true` | 是否部署无状态 `kp-apiserver` 网关 |
| `api.replicas` | `1` | 网关副本数；大于 `1` 时须提供 `api.sts.signingKeySecret` |
| `api.clusterName` | `""` | `/v1/overview` 与 `/v1/capabilities` 上报的逻辑集群名（默认取 Release 名） |
| `api.externalURL` | `""` | 网关对外完整 URL，写入 OpenAPI 3.1 `servers` 与 STS JWT `iss` |
| `api.enableConsole` | `true` | 是否在 `/` 与 `/docs` 启用内嵌 OpenAPI 3.1 Web Inspector |
| `api.leaderElect` | `true` | 多副本运行时是否启用基于 `Lease` 的后台自愈协调选主 |
| `api.impersonation.enabled` | `false` | 开启 Kubernetes User Impersonation 并配合 `templates/tenant-rbac.yaml`（`kubeport:namespace-member`）实施集群级二次 RBAC 隔离 |
| `api.defaultStorageClass` | `""` | 覆盖默认的块存储 `StorageClass`（供 DevBox rootDisk 与 Volume 默认使用） |
| `api.defaultRegistry` | `""` | 覆盖默认的 OCI 镜像仓库前缀（供 ImageBuild 与 DevBoxCommit 默认使用） |
| `api.devbox.sshGateway` | `""` | DevBox SSH 网关 `<namespace>/<name>`；为空时自动发现集群中的第一个 `SSHGateway` |
| `api.devbox.httpMode` | `auto` | DevBox HTTP 投射模式：`auto`（优先 Gateway API，回退 Ingress）、`gateway-api`、`ingress` 或 `disabled` |
| `api.devbox.httpParentRef` | `""` | Gateway API 父网关 `<namespace>/<name>`；为空时复用 `api.gateway` 的父网关 |
| `api.devbox.ingressClass` | `""` | Ingress 模式的类名；为空时使用平台 `ingress.className` |
| `api.devbox.domain` | `""` | DevBox 公共访问域名后缀；为空时使用平台 `ingress.domain` |
| `api.devbox.publicHttpsPort` | `0` | 外部 HTTPS 端口；`0` 表示使用平台 `ingress.port`，仍为空时按 `443`（集群如使用 `7443` 请显式设置） |
| `api.keysSecret` | `""` | 包含静态 API Key 配置（键名 `api.keysSecretKey`）的 Secret 名称 |
| `api.trustedJwksUrl` | `""` | 上游可信 Bearer JWT 的 JWKS 公钥端点 URL |
| `api.trustedJwtIssuer` | `""` | 上游可信 Bearer JWT 的 `iss` 声明校验值 |
| `api.allowAnonymous` | `false` | 仅限本地调试：未配置鉴权源时是否允许匿名访问 |
| `api.sts.signingKeySecret` | `""` | `/v1/sts/token` 使用的 Ed25519 PKCS#8 PEM 私钥 Secret 名称 |
| `api.rbac.writeAPIGroups` | 见 `values.yaml` | 授予领域写权限的算子 API Group 白名单（严禁包含 `secrets` 或 `rbac.authorization.k8s.io`） |
| `api.rbac.writeResources` | 见 `values.yaml` | 与 `writeAPIGroups` 配套的精确领域资源白名单（不使用通配符） |
| `api.rbac.readOnlyAPIGroups` | 见 `values.yaml` | 供网关解析下游状态的只读 API Group（调度、网络、批处理等） |
| `api.gateway.enabled` | `false` | 是否生成 `gateway.networking.k8s.io/v1` `HTTPRoute` |
| `<subchart>.enabled` | `true` | 对应 Subchart（`workspace`、`devbox`、`sshgw` 等）总开关，Subchart 参数均嵌套在各自组件键下 |

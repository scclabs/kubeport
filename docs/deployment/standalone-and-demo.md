# 单集群部署指南

`charts/kubeport` 为聚合式伞状 Helm Chart，默认一站式部署无状态 `kp-apiserver` 领域编排网关、可选多租户 Impersonation RBAC 及全部 10 个自治生态算子 Subchart（亦可通过 `--set <subchart>.enabled=false` 按需裁剪为纯网关或部分算子组合）。

## 1. 全栈一体化安装（推荐）

```bash
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys \
  --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.2.5 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

## 2. 仅部署无状态 API 网关

若集群已分别部署相关 Operator，可通过关闭 10 个 Subchart 仅运行 `kp-apiserver`：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.2.5 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --set workspace.enabled=false --set devbox.enabled=false \
  --set sshgw.enabled=false --set fileserver.enabled=false \
  --set voltrash.enabled=false --set imgbuild.enabled=false \
  --set modelhub.enabled=false --set metering.enabled=false \
  --set trainjob.enabled=false --set infersvc.enabled=false
```

更多 Subchart 与参数说明请参阅 [kubeport Chart 文档](../../charts/kubeport/README.md)；多副本运行时请开启 `api.leaderElect=true` 并配置共享 `api.sts.signingKeySecret`，如需 Kubernetes 原生 RBAC 二次租户隔离可开启 `api.impersonation.enabled=true`（自动渲染 `kubeport:namespace-member`）。

## 3. 本地连接集群调试运行

本地连接当前 `kubeconfig` 上下文启动 `kp-apiserver` 关键运行参数：

```bash
go run ./cmd/kp-apiserver \
  --cluster-name bz1-dev1 \
  --keys-file ./keys.yaml \
  --listen-addr :8080 \
  --system-namespace kubeport-system \
  --leader-elect=false \
  --enable-impersonation=false \
  --default-storage-class "" \
  --default-registry "" \
  --debug
```

本地无鉴权调试可改用 `--allow-anonymous --debug`。常用运维参数：
- `--system-namespace`：平台配置 `workspace-platform` 与选主 `Lease` 所在命名空间（默认 `kubeport-system`）。
- `--leader-elect`：多副本运行 FileServer 同步等自愈协调器时开启 `Lease` 选主。
- `--enable-impersonation`：为受限命名空间调用向 `kube-apiserver` 附加 `Impersonate-User`/`Impersonate-Group` 头。
- `--enable-console`：是否在 `/` 与 `/docs` 提供内嵌 Inspector（默认开启；无头部署可设为 `false`）。
- `--default-storage-class` / `--default-registry`：覆盖集群默认块存储类与默认 OCI 镜像仓库前缀。

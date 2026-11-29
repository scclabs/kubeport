# 单集群部署指南

`charts/kp-cluster` 为聚合式伞状 Helm Chart，默认一站式部署无状态 `kp-apiserver` 网关及全部 10 个自治生态算子 Subchart（亦可通过 `--set <subchart>.enabled=false` 按需裁剪为纯网关或部分算子组合）。

## 1. 全栈一体化安装（推荐）

```bash
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys \
  --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp oci://ghcr.io/scclabs/charts/kp-cluster \
  --version 0.2.2 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

## 2. 仅部署无状态 API 网关

若集群已分别部署相关 Operator，可通过关闭 10 个 Subchart 仅运行 `kp-apiserver`：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kp-cluster \
  --version 0.2.2 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --set workspace.enabled=false \
  --set devbox.enabled=false \
  --set sshgw.enabled=false \
  --set fileserver.enabled=false \
  --set voltrash.enabled=false \
  --set imgbuild.enabled=false \
  --set modelhub.enabled=false \
  --set metering.enabled=false \
  --set trainjob.enabled=false \
  --set infersvc.enabled=false
```

更多 Subchart 与参数说明请参阅 [kp-cluster Chart 文档](../../charts/kp-cluster/README.md)；请按集群中实际安装的 CRD API Group，调整 `charts/kp-cluster/values.yaml` 中的 `api.rbac.allowedAPIGroups`（默认值包含 `workspace.scclabs.dev`、`devbox.scclabs.dev`、`sshgw.scclabs.dev`、`fileserver.scclabs.dev`、`metering.scclabs.dev`、`trainjob.scclabs.dev`、`imgbuild.scclabs.dev`、`modelhub.scclabs.dev`、`infer.scclabs.dev`、`voltrash.scclabs.dev`、`kueue.x-k8s.io`、`trainer.kubeflow.org`、`jobset.x-k8s.io`、`leaderworkerset.x-k8s.io`、`inference.networking.k8s.io`、`gateway.networking.k8s.io`、`apps`、`batch`）。各算子仓库链接与职责请参阅 [子项目与开源生态目录](../architecture/ecosystem.md)。

## 3. 本地匿名调试运行

本地连接 kubeconfig 上下文以匿名调试模式启动 `kp-apiserver`：

```bash
go run ./cmd/kp-apiserver --allow-anonymous --debug --listen-addr :8080
```

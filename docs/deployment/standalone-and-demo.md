# 单集群部署指南

使用 Helm 在单个 Kubernetes 集群内直接部署 `kp-apiserver`：

```bash
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys \
  --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp charts/kp-cluster \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys
```

请按集群中实际安装的 CRD API Group，调整 `charts/kp-cluster/values.yaml` 中的 `api.rbac.allowedAPIGroups`（默认值包含 `workspace.scclabs.dev`、`devbox.scclabs.dev`、`sshgw.scclabs.dev`、`fileserver.scclabs.dev`、`metering.scclabs.dev`、`trainjob.scclabs.dev`、`imgbuild.scclabs.dev`、`modelhub.scclabs.dev`、`infer.scclabs.dev`、`voltrash.scclabs.dev`、`kueue.x-k8s.io`、`leaderworkerset.x-k8s.io`、`gateway.networking.k8s.io`、`apps`、`batch`）。各算子仓库链接与职责请参阅 [子项目与开源生态目录](../architecture/ecosystem.md)。

本地连接 kubeconfig 上下文以匿名调试模式启动：

```bash
go run ./cmd/kp-apiserver --allow-anonymous --debug --listen-addr :8080
```

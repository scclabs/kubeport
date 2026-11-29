# Single-Cluster Deployment Guide

Deploy `kp-apiserver` directly in a cluster with Helm:

```bash
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys \
  --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp charts/kp-cluster \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys
```

Customize `api.rbac.allowedAPIGroups` in `values.yaml` to match the CRD API groups installed in your cluster (defaults include `workspace.wutz.dev`, `devpilot.wutz.dev`, `sshgateway.wutz.dev`, `fileserver.wutz.dev`, `metering.wutz.dev`, `trainpilot.wutz.dev`, `imagebuild.wutz.dev`, `modeldock.wutz.dev`, `inferpilot.wutz.dev`, `volumetrash.wutz.dev`, `kueue.x-k8s.io`, `leaderworkerset.x-k8s.io`, `gateway.networking.k8s.io`, `apps`, `batch`). See [Subprojects & Open-Source Ecosystem](../architecture/ecosystem.md) for repository links and component roles.

Local development mode against a kubeconfig context:

```bash
go run ./cmd/kp-apiserver --allow-anonymous --debug --listen-addr :8080
```

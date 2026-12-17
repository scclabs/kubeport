# 多租户可观测性与指标网关（`observability`）

多租户指标凭据签发、VictoriaMetrics 命名空间隔离查询网关与平台托管 Grafana 编排由独立子项目 [`scclabs/observability`](https://github.com/scclabs/observability)（API Group `obs.scclabs.dev/v1alpha1`）提供，伞状 Chart 默认启用该算子（`observability.enabled=true`），配置 `observability.gateway.upstreamURL` 后自动渲染无状态查询网关。

## 1. 伞状 Chart 启用配置

```yaml
observability:
  enabled: true
  gateway:
    upstreamURL: "http://vmsingle-vmc-vmstack.mon.svc:8428"
    externalURL: "https://metrics.example.com"
    ingress:
      enabled: true
      host: metrics.example.com
  grafana:
    enabled: true
    adminURL: "http://grafana.mon.svc:3000"
    externalURL: "https://grafana.example.com"
    adminSecretName: "grafana-admin"
```

伞状 Chart 默认设置 `observability.gateway.auth.kubeport.autoDiscoverSameRelease=false`，`observability-gateway` 完全独立于可选管理面运行，无需依赖 `kp-apiserver`。

## 2. 原生凭据与 Grafana 接入

- **原生 Kubernetes CRD 凭据（默认，零依赖 `kp-apiserver`）**：`observability-manager` 为每个启用的 Namespace 自动维护 `MetricsTenant/default` 与 `Secret/observability-credentials`（支持 Basic Auth 与 Bearer Token），`MetricsTenant.status` 自动投影端点与 Secret 名称；内部平台与外部客户直接读取对应凭据对接 `observability-gateway` 即可。
- **平台托管多租户 Grafana**：每个 Namespace 对应独立 Grafana Org、锁定版只读 Prometheus 数据源（回源 `observability-gateway`，强制注入 `extra_label=namespace=<ns>`）与预置监控大盘；默认采用 `Retain` 删除策略（删除时立即吊销数据源，保留自定义面板并通过 `Namespace.UID` 防止同名重建串租户）。

# 监控指标网关 `vmgw`

`vmgw` 是独立部署的无状态数据面网关，按命名空间隔离只读查询 VictoriaMetrics。监控查询流量不经过 `kp-apiserver`，仅通过本地 JWKS 验签 STS JWT 或带 TTL 缓存地回调 `kp-apiserver` 的 `/v1/auth/verify` 完成鉴权。

## 1. 启用与 Helm 配置

开启方式：`vmgw.enabled=true`，并配置 `vmgw.upstreamURL`（指标上游）与可选 `vmgw.kubeportURL`（默认自动指向同 Release 的 `kp-apiserver`）。

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `vmgw.upstreamURL` | `""` | VictoriaMetrics 查询基址（如 `http://vmsingle-vmc-vmstack.mon.svc:8428`） |
| `vmgw.kubeportURL` | `""` | `kp-apiserver` 基址（留空自动使用同 Release 服务地址） |
| `vmgw.expectedAudience` / `vmgw.requiredScope` | `metrics` / `metrics:read` | STS `aud` 与所需 scope |
| `vmgw.authCacheTTL` | `30s` | `/v1/auth/verify` 鉴权缓存时长 |
| `vmgw.maxRange` / `vmgw.maxPoints` | `336h` / `11000` | 单次查询时间跨度与数据点数护栏 |
| `vmgw.maxConcurrentPerNamespace` | `8` | 单命名空间并发查询上限 |
| `vmgw.upstreamTimeout` | `30s` | 上游查询超时 |
| `vmgw.ingress.*` / `vmgw.service.*` / `vmgw.resources` | — | 入口、Service 与资源配额 |

## 2. 鉴权、端点与隔离机制

- **调用方凭据**：
  - 用户 Grafana：使用带 scope 的只读 Key（`kpctl auth keygen --namespaces acme --scopes metrics:read`）。
  - 控制台/脚本：调用 `POST /v1/sts/token`（`audience: metrics`、`scope: metrics:read`）获取短期 STS JWT。
- **白名单只读端点**：`/api/v1/query`、`query_range`、`series`、`labels`、`label/<name>/values`、`query_exemplars`、`status/buildinfo`，以及 `/healthz`、`/readyz`、`/version`；其余管理与写入端点（`metadata`、`admin`、`export`、`import`、`write`、`federate`、`graphite`）全部拒绝。
- **强制命名空间隔离**：网关移除客户端传入的所有 `extra_*` 查询参数后强制追加 `extra_label=namespace=<已验证命名空间>`；完整隔离依赖指标采集侧将 `namespace` 标签设置为 Pod 命名空间（`honor_labels: false` + relabel）。

## 3. Grafana 接入

- **数据源配置**：URL 填写 `https://<metrics-host>/ns/<namespace>/prometheus`，Header 添加 `Authorization: Bearer <metrics key>`。
- **连接发现**：`Workspace.status.observability` 与 `NamespaceObservability.status` 均提供 `metricsURL` 与 `grafanaURL`。
- **多租户托管 Grafana**：每个 Workspace/Namespace 对应独立 Org 与只读数据源，配合 OIDC 登录 + `org_mapping`；Org 仅做 UI 视图隔离，真实数据边界由 `vmgw` 强制注入的 `extra_label` 保证。

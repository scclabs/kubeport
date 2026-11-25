# 部署指南（一）：单集群一体化部署、边缘底座配置与第三方标准对接指南

本指南面向**部署 KubePort 云原生 AI 算力底座并将其统一 REST API 对接至内部研发团队、垂直 SaaS 或上层业务平台**的架构师与运维团队。

KubePort 采用**极简无状态单集群一体化部署**，同时面向**私有化部署**与**上层公有云 API 对接**两种场景：在一个 Kubernetes / K3s 集群中部署 `charts/kp-cluster` 并开启 `api.enabled=true`，**零外部数据库、零 `ManagedCluster` CRD、零反向隧道**即可开箱获得完整的 11 个自治 Operator（33 个 CRD）、Google AIP `/v1` & `/api/v1` REST API（OpenAPI 3.1）、15 分钟 Ed25519 STS（`/.well-known/jwks.json`）、`/v1/auth/verify` 边缘转发鉴权及 `kpctl` / MCP 接入：
- **私有化部署（内置 Web 控制台，`api.enableConsole=true`）**：开箱提供平台管理员（管理 `Workspace`、受管用户 `/v1/users`、规格参考定价 `/v1/pricing` 与集群基础设施）与普通用户两级控制台，以及按规格定价驱动的使用情况统计（`/v1/metering`）；
- **无头对外 API（Layer 3 公有云对接，`api.enableConsole=false`）**：关闭内置控制台，纯对外暴露 Google AIP `/v1` REST API（OpenAPI 3.1）、15 分钟 Ed25519 STS 与零定价纯物理计量 Outbox（`/v1/metering/records`）。

> 若您正在准备单集群的底层 GPU/RDMA 驱动、存储 CSI、Cilium、Kueue 调度组件及 `charts/kp-cluster` 算力底座安装细节，请参阅 [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南](./operator-integration.md)。

---

## 1. 单集群完整生产部署（`charts/kp-cluster` + `api.enabled=true`）

### 1.1 单集群三层部署拓扑

| 部署层级 | 核心组件 / Helm Chart | 承载职责 |
| :--- | :--- | :--- |
| **无状态 API Server 与控制台** | `charts/kp-cluster` 内置 `api`（运行 `kp-apiserver`） | • 提供 API Key / Password / OIDC 鉴权与 per-caller K8s RBAC 模拟<br>• 暴露 `/v1` & `/api/v1` REST API（OpenAPI 3.1）、15 分钟 Ed25519 STS 签发（`/.well-known/jwks.json`）、内存离散容量缓存与内嵌 Web 控制台<br>• 无外置数据库依赖，配置共享 `api.sts.signingKeySecret` 后即可多副本水平扩展 |
| **集群自治执行面** | `charts/kp-cluster`（`kp-operator-core` + `kp-operator-workload`，或边缘 K3s `deploymentMode: allInOne`） | • 自治调谐全部 33 个 `*.scclabs.dev` CRD、单一 `Workspace`（含 `spec.network`、`spec.quota.maxDedicatedGateways` 与可选 `spec.cohort`）、Kueue `ClusterQueue`/`LocalQueue`（统一覆盖开发机、推理、训练与多机 `PodGroup` 成组准入）与集群本地 `UsageRecord` 精确物理计量<br>• 底层 `kube-apiserver` 不对外部用户暴露 |
| **直连边缘数据面** | 共享/专属 `SSHGateway`（端口映射 + `pkg/sshacl`）+ Gateway API `HTTPGateway` / Envoy + 静态 `kp-fileagent` + 独立可观测栈（[DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)） | • 通过 `GET\|POST /v1/auth/verify`（工作空间成员态转发鉴权）与 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）离线验签 15 分钟 STS JWT，**零 API 网关带宽瓶颈**<br>• 承载开发机 SSH 终端、在线推理与预览、流式文件读写及日志/GPU/LLM 指标直连 |

### 1.2 准备单集群前置 Secret

在目标算力集群的 `kubeport-system` 命名空间创建：
1. **API 鉴权密钥（`kp-api-keys`，key：`keys.yaml`）**：配置服务账号或管理员的 API Key SHA-256 哈希（另可按需配置 `api.accountsSecret` 或 `api.oidc`；网关默认 Fail-Closed，未配置任何鉴权且未显式开启 `allowAnonymous` 时拒绝启动）。
2. **Ed25519 STS 签名密钥（`kp-sts-ed25519`，key：`sts.key`，多副本高可用必填）**：存放 Ed25519 PKCS#8 PEM 私钥，用于签发 15 分钟短效 STS JWT 并通过 `GET /.well-known/jwks.json` 暴露公钥集（单副本测试可留空由网关自动生成临时密钥）。
3. **Gateway API TLS 证书（`kp-api-tls`，可选）**：配置在父级 Kubernetes `Gateway` Listener 上，用于为 API Server 与控制台提供 HTTPS 终止。

### 1.3 一键安装或生产配置 `charts/kp-cluster`

快速安装命令：

```bash
helm upgrade --install kp ./charts/kp-cluster -n kubeport-system --create-namespace \
  --set api.enabled=true \
  --set api.clusterName=gpu-bj-1 \
  --set api.displayName="Beijing GPU" \
  --set api.keysSecret=kp-api-keys \
  --set api.enableConsole=true   # 设为 false 可关闭 Web 控制台，仅提供无头 REST API
```

生产环境推荐使用完整配置文件（字段与 `charts/kp-cluster/values.yaml` 保持一致）：

```yaml
# values-prod.yaml
deploymentMode: split   # 单机 K3s 或轻量开发集群可设为 allInOne

modules:
  workspace: true
  storage: true
  catalog: true
  image: true
  gateway: true
  metering: true
  devbox: true
  train: true
  infer: true
  rl: false
  sandbox: false

operator:
  replicas: 2
  leaderElect: true

# 开启内置无状态单集群 REST API 网关与 Web 控制台
api:
  enabled: true
  replicas: 2                    # 多副本务必配置下方 sts.signingKeySecret
  clusterName: "gpu-bj-1"
  displayName: "Beijing GPU"
  region: "cn-north"
  enableConsole: true            # 纯 API 对接可设为 false
  keysSecret: "kp-api-keys"
  keysSecretKey: "keys.yaml"
  allowAnonymous: false
  externalURL: "https://kp.bj.example.com"
  sts:
    signingKeySecret: "kp-sts-ed25519"
    signingKeySecretKey: "sts.key"
  gateway:
    enabled: true
    parentName: default
    parentNamespace: kubeport-system
    sectionName: https
    host: kp.bj.example.com
```

```console
$ helm upgrade --install kp ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    -f values-prod.yaml --wait
```

### 1.4 客户端接入与上下文管理

使用 `kpctl` 操作集群时，可通过本地命名上下文保存不同环境（如 dev / prod）或不同账号的端点与工作空间默认配置：

```bash
kpctl config set-context dev --server https://kp.dev.example.com --api-key kp_sk_dev --workspace team-a --use
kpctl config set-context prod --server https://kp.prod.example.com --api-key kp_sk_prod --workspace team-a

kpctl cluster capacity               # 查询当前上下文集群的离散可启动容量
kpctl devbox list                    # 列出默认上下文工作空间下的开发机
kpctl --context prod devbox list     # 单次命令切换至 prod 上下文
```

### 1.5 集群边缘可观测采集栈配置（独立部署）

建议在算力集群内部署轻量高吞吐的时序与日志采集栈（独立于 `charts/kp-cluster` 运维），并注入 KubePort 契约标签：
1. **GPU 与硬件指标采集（[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/)）**：
   - 开启 DCGM Exporter 的 Kubernetes Pod 映射（通过 Kubelet `pod-resources` 绑定 `pod` 与 `namespace`），在采集 Relabeling 规则中保留 `workspace.scclabs.dev/name`、`kubeport.scclabs.dev/workload-uid`、`kubeport.scclabs.dev/workload-kind` 与副本/节点序号标签。
2. **全生命周期日志归档（[vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）**：
   - 在计算节点以 DaemonSet 运行 `vlagent` 实时流式采集容器日志写入集群内 VictoriaLogs（推荐配置 7～30 天保留期）。
3. **边缘数据面离线验签**：独立部署的监控、推理或 SSH 边缘网关定期从集群 API 网关拉取 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）缓存 Ed25519 公钥，即可离线验签 15 分钟 STS JWT。

---

## 2. 第三方业务平台如何对接 KubePort 标准 REST 接口？

第三方 SaaS 或自建算力平台只需对接 HTTPS REST 地址与 API Key / OIDC 凭证（实时契约请以运行实例暴露的 `GET /v1/openapi.json` 为准，完整规范见 [全功能 REST API 参考规范](./api-integration-reference.md)）：

- **身份、认证与元数据**：`GET /v1/version`、`GET /v1/kinds`、`GET /v1/openapi.json`、`GET /v1/whoami`、`GET /v1/auth/methods`、`POST /v1/auth/login`、`GET\|POST /v1/auth/verify`、`GET /.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`）、`POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`）；
- **集群概览与离散容量**：`GET /v1/overview`、`GET /v1/inventory`；
- **用户与参考定价**：`GET\|POST /v1/users`、`GET\|PATCH\|DELETE /v1/users/{user}`、`POST /v1/users/{user}:enable\|:disable\|:resetPassword`、`GET\|POST /v1/pricing`（支持 `?action=sync`）、`GET\|DELETE /v1/pricing/{id}`；
- **工作空间、网关与全量资源编排**：`GET\|POST /v1/workspaces`、`POST /v1/workspaces/{workspace}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`）、`GET\|POST /v1/workspaces/{workspace}/{collection}`、`GET\|DELETE /v1/workspaces/{workspace}/{collection}/{name}`（声明式变更请调用 **`POST /v1/apply`** Server-Side Apply；支持 `sshgateways`/`httpgateways`/`sshroutes`/`gatewayroutes`/`networkaccesspolicies` 及 33 个 CRD 全集合）及状态动作（如 `:stop`、`:resume`、`:resize`、`:scale`、`:rollout`、`:commitImage`、`:exec`、`:enable`、`:disable`）；
- **精确计量流水查询**：`GET /v1/metering`、`GET /v1/metering/records`、`GET /v1/workspaces/{workspace}/metering`、`GET /v1/workspaces/{workspace}/meteringRecords`（支持按 `from`/`to`/`metric` 过滤与 `page_token` 游标分页，原样透传 `externalLabels`）。

---

## 3. 本地快速拉起演示环境

在本地开发主机上执行以下命令，即可在 Kind 集群中完成从 `Workspace` → `DevBox` → 镜像快照固化 → `TrainJob` → `InferService` → `kpctl mcp serve` 的全闭环验证：

```console
$ make build
$ KEEP=1 ./hack/e2e/run.sh
```

# 部署指南（一）：单集群一体化部署、边缘底座配置与第三方标准对接指南

本指南面向**部署 KubePort 云原生 AI 算力平台并将其统一 REST API 对接至内部研发团队、垂直 SaaS 或上层业务平台**的架构师与运维团队。

KubePort 遵循**“单集群优先、多集群作为可选扩展；同时面向私有化部署与 Layer 3 公有云 API 对接”**的部署哲学：
- **私有化部署（内置 Web 控制台，`api.enableConsole=true`）**：开箱提供超级管理员（管理租户、工作空间、用户、规格定价与集群基础设施）、租户管理员（管理所属租户用户与工作空间）与普通用户三级控制台，以及按规格定价驱动的使用情况统计（`/v1/metering` & `/v1/pricing`）；
- **无头对外 API（Layer 3 公有云对接，`api.enableConsole=false`）**：关闭内置控制台，纯对外暴露 Google AIP `/v1` REST API（OpenAPI 3.1）、15 分钟 Ed25519 STS 与零定价纯物理计量 Outbox（`/v1/metering/records`）；
- **默认推荐（单集群一体化）**：在一个 Kubernetes / K3s 集群中部署 `charts/kp-cluster` 并开启 `api.enabled=true`（复用 `kp-hub --mode=standalone`），**零外部数据库起步、零 `ManagedCluster` CRD、零反向隧道**；
- **可选扩展（多集群联邦 `fleet`）**：当确实需要由 KubePort 统一纳管跨地域/跨机房/BYOC 多集群时，可按需部署 `charts/kp-hub`（`mode: fleet`）+ 可选单套 PostgreSQL + 算力集群侧 `agent.enabled=true` 反向隧道，复用完全一致的外部 REST 与 STS 契约。

> 若您正在准备单集群的底层 GPU/RDMA 驱动、存储 CSI、Cilium、Kueue/Volcano 调度组件及 `charts/kp-cluster` 算力底座安装细节，请参阅 [部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南](./operator-integration.md)。

---

## 1. 模式选型：单集群无状态（默认推荐） vs 多集群联邦（可选扩展）

`kp-hub`、嵌入式 Web 控制台与 `kpctl` 共用同一套二进制与 REST 契约，支持按业务阶段无痛切换或演进：

| 部署形态 | 适用场景 | 部署方式 | 基础设施依赖 | CLI / Web 与多集群体验 |
| :--- | :--- | :--- | :--- | :--- |
| **`standalone`（单集群无状态 · 首选推荐）** | 绝大多数单集群部署，或由上层业务平台自行聚合多集群/多租户，仅需每个算力集群暴露轻量无状态 REST API + STS/JWKS + 计量查询 | `charts/kp-cluster` 开启 `api.enabled=true`、`agent.enabled=false`（复用 `kp-hub --mode=standalone`） | **零外部数据库、零 `ManagedCluster` CRD、零反向隧道** | `kpctl` 默认操作当前集群（无需 `--cluster`），多套独立集群通过 `kpctl config set-context / use-context` 切换；Web 控制台直达单集群视图（或 `api.enableConsole=false` 纯 API 模式） |
| **`fleet`（多集群联邦 · 可选扩展 / 实验性）** | 需要由 KubePort 自身统一托管多集群联邦、mTLS 反向隧道接入与跨集群聚合视图 | `charts/kp-hub`（`mode: fleet`）+ 算力集群 `agent.enabled=true` | 可选单套 PostgreSQL（未配置默认内存存储）+ `ManagedCluster` CRD + mTLS `:9443` 隧道 | 单一控制面入口聚合全部纳管集群 |

---

## 2. 单集群完整生产部署（推荐：`charts/kp-cluster` + `api.enabled=true`）

### 2.1 单集群三层部署拓扑

| 部署层级 | 核心组件 / Helm Chart | 承载职责 |
| :--- | :--- | :--- |
| **无状态 API 网关与控制台** | `charts/kp-cluster` 内置 `api`（运行 `kp-hub --mode=standalone`） | • 提供 API Key / Password / OIDC 鉴权与 per-caller K8s RBAC 模拟<br>• 暴露 `/v1` & `/api/v1` REST API（OpenAPI 3.1）、15 分钟 Ed25519 STS 签发（`/.well-known/jwks.json`）、内存离散容量缓存与内嵌 Web 控制台<br>• 无外置数据库依赖，配置共享 `api.sts.signingKeySecret` 后即可多副本水平扩展 |
| **集群自治执行面** | `charts/kp-cluster`（`kp-operator-core` + `kp-operator-workload`，或边缘 K3s `deploymentMode: allInOne`） | • 自治调谐全部 `*.scclabs.dev` CRD、Kueue `Cohort`/`LocalQueue`、Volcano `PodGroup` 与集群本地 `UsageRecord` 精确物理计量<br>• 底层 `kube-apiserver` 不对外部租户暴露 |
| **直连边缘数据面** | Edge SSH Gateway（`sshpiperd`）+ Gateway API / Envoy + `kp-fileagent` + 独立可观测栈（[DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)） | • 本地缓存 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）离线验签 15 分钟 STS JWT，**零 API 网关带宽瓶颈**<br>• 承载开发机 SSH 终端、推理高并发流量、流式文件读写及日志/GPU/LLM 指标直连 |

### 2.2 准备单集群前置 Secret

在目标算力集群的 `kubeport-system` 命名空间创建：
1. **API 鉴权密钥（`kp-api-keys`，key：`keys.yaml`）**：配置服务账号或管理员的 API Key SHA-256 哈希（另可按需配置 `api.accountsSecret` 或 `api.oidc`；网关默认 Fail-Closed，未配置任何鉴权且未显式开启 `allowAnonymous` 时拒绝启动）。
2. **Ed25519 STS 签名密钥（`kp-sts-ed25519`，key：`sts.key`，多副本高可用必填）**：存放 Ed25519 PKCS#8 PEM 私钥，用于签发 15 分钟短效 STS JWT 并通过 `GET /.well-known/jwks.json` 暴露公钥集（单副本测试可留空由网关自动生成临时密钥）。
3. **Ingress TLS 证书（`kp-api-tls`，可选）**：用于为 API 网关与控制台提供 HTTPS 终止。

### 2.3 一键安装或生产配置 `charts/kp-cluster`

快速单集群安装命令：

```bash
helm upgrade --install kp ./charts/kp-cluster -n kubeport-system --create-namespace \
  --set api.enabled=true \
  --set agent.enabled=false \
  --set api.clusterName=gpu-bj-1 \
  --set api.displayName="Beijing GPU" \
  --set api.keysSecret=kp-api-keys \
  --set api.enableConsole=true   # 设为 false 可关闭 Web 控制台，仅提供无头 REST API
```

生产环境推荐使用完整配置文件（字段与 `charts/kp-cluster/values.yaml` 保持一致）：

```yaml
# values-standalone-prod.yaml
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

# 单集群模式无需连接中心联邦 Hub，关闭 agent
agent:
  enabled: false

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
  ingress:
    enabled: true
    className: nginx
    host: kp.bj.example.com
    tls:
      enabled: true
      secretName: kp-api-tls
```

```console
$ helm upgrade --install kp ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    -f values-standalone-prod.yaml --wait
```

### 2.4 客户端接入与多独立单集群上下文切换（无需中心 Hub）

单集群模式下使用 `kpctl` 无需传 `--cluster`；若同时运维多套独立单集群，只需配置多个本地上下文即可无缝切换：

```bash
kpctl config set-context bj --hub https://kp.bj.example.com --api-key kp_sk_bj --workspace team-a --use
kpctl config set-context sh --hub https://kp.sh.example.com --api-key kp_sk_sh --workspace team-a

kpctl cluster capacity              # 默认查询 bj 集群离散可启动容量
kpctl devbox list                   # 默认操作 bj 集群（无需传 --cluster）
kpctl --context sh devbox list      # 单次命令切换至 sh 集群
```

### 2.5 集群边缘可观测采集栈配置（独立部署）

建议在算力集群内部署轻量高吞吐的时序与日志采集栈（独立于 `charts/kp-cluster` 运维），并注入 KubePort 契约标签：
1. **GPU 与硬件指标采集（[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/)）**：
   - 开启 DCGM Exporter 的 Kubernetes Pod 映射（通过 Kubelet `pod-resources` 绑定 `pod` 与 `namespace`），在采集 Relabeling 规则中保留 `workspace.scclabs.dev/name`、`kubeport.scclabs.dev/workload-uid`、`kubeport.scclabs.dev/workload-kind` 与副本/节点序号标签。
2. **全生命周期日志归档（[vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）**：
   - 在计算节点以 DaemonSet 运行 `vlagent` 实时流式采集容器日志写入集群内 VictoriaLogs（推荐配置 7～30 天保留期）。
3. **边缘数据面离线验签**：独立部署的监控、推理或 SSH 边缘网关定期从集群 API 网关拉取 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）缓存 Ed25519 公钥，即可离线验签 15 分钟 STS JWT。

---

## 3. 第三方业务平台如何对接 KubePort 标准 REST 接口？

第三方 SaaS 或自建算力平台只需对接单个 HTTPS REST 地址与 API Key / OIDC 凭证——**无论后端是单集群无状态网关（`standalone`）还是多集群联邦扩展（`fleet`），对外契约完全一致**（实时契约请以运行实例暴露的 `GET /v1/openapi.json` 为准，完整规范见 [全功能 REST API 参考规范](./api-integration-reference.md)）：

1. **单集群开箱即用的核心 `/v1` 接口**：
   - 身份与元数据：`GET /v1/version`、`GET /v1/kinds`、`GET /v1/openapi.json`、`GET /v1/whoami`、`GET /.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`）、`POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`）；
   - 集群与离散容量：`GET /v1/clusters`、`GET /v1/clusters/{cluster}`、`GET /v1/clusters/{cluster}/inventory`、`GET /v1/inventory`；
   - 工作空间与全量资源编排：`GET|POST /v1/workspaces/{workspace}/{collection}`、`GET|PATCH|DELETE /v1/workspaces/{workspace}/{collection}/{name}`、`POST /v1/apply` 及状态动作（如 `:stop`、`:resume`、`:resize`、`:scale`、`:rollout`、`:exec`）；
   - 精确计量流水查询：`GET /v1/metering`、`GET /v1/workspaces/{workspace}/metering`（支持按时间窗过滤与分页）。
2. **多集群联邦与商业多租户扩展接口**：
   - `POST /v1/clusters:join` 等集群纳管路由仅在多集群 `fleet` 模式可用（单集群模式返回 `501 STANDALONE_MODE`）；
   - 如需了解二级分销租户生命周期（`/v1/tenants`、`:suspend`/`:resume`）、跨空间通配检索与模板一键编排（`:instantiateTemplate`）等目标扩展规范，请参阅 [全功能 REST API 参考规范](./api-integration-reference.md)。

---

## 4. 可选扩展：多集群联邦控制面部署（`charts/kp-hub --mode=fleet`）

> 仅当您需要由 KubePort 自身统一纳管多个跨机房/跨地域 K8s、单机 K3s 或防火墙后方 BYOC 算力集群时，才需要部署本节内容；单集群场景直接忽略本节。

### 4.1 准备联邦控制面 Secret

在管控集群 `kubeport-system` 命名空间创建：
1. **单套 PostgreSQL 凭据（可选：`kp-hub-postgres`，key：`database-url`）**：用于持久化工作负载意图、幂等记录与集中计量流水；未配置时默认使用内存存储（**无需部署 Redis 或 Kafka**）。
2. **API 鉴权密钥（`kp-hub-api-keys`，key：`keys.yaml`）**：与单集群格式一致（另可配置 `accountsSecret` 或 `api.oidc`）。
3. **Ed25519 STS 签名密钥（`kp-hub-sts-ed25519`，key：`sts.key`）**：多副本部署必填。
4. **mTLS 隧道证书（`kp-hub-tunnel-tls` 与可选 `kp-hub-ca-key`）**：用于签发并终止跨机房/BYOC 算力集群的 `:9443` 反向隧道连接。

### 4.2 安装 `charts/kp-hub`（`fleet` 模式）

```yaml
# values-hub-fleet.yaml
mode: fleet
replicaCount: 1   # 多副本请确保配置 database.urlSecret、sts.signingKeySecret 及隧道粘性路由

database:
  urlSecret: "kp-hub-postgres"
  urlSecretKey: "database-url"

sts:
  signingKeySecret: "kp-hub-sts-ed25519"
  signingKeySecretKey: "sts.key"

api:
  listenAddr: ":8080"
  keysSecret: "kp-hub-api-keys"
  keysSecretKey: "keys.yaml"
  allowAnonymous: false
  externalURL: "https://hub.kubeport.internal"

tunnel:
  enabled: true
  listenAddr: ":9443"
  secretName: "kp-hub-tunnel-tls"
  caKeySecret: "kp-hub-ca-key"

console:
  enabled: true

ingress:
  enabled: true
  className: nginx
  host: hub.kubeport.internal
  tls:
    enabled: true
    secretName: kp-hub-ingress-tls
```

```console
$ helm upgrade --install kp-hub ./charts/kp-hub \
    --namespace kubeport-system --create-namespace \
    -f values-hub-fleet.yaml --wait
```

### 4.3 将算力集群接入联邦控制面（`TUNNEL` / `DIRECT`）

- **跨机房 / 单机 K3s / 防火墙后方 BYOC 集群（推荐 `TUNNEL` 模式，零入站端口）**：
  调用 `POST /v1/clusters:join`（或执行 `kpctl cluster join`）生成一次性 Bootstrap Token 与接入参数，并在目标集群安装/更新 `charts/kp-cluster`（开启 `agent.enabled=true`，可关闭本地 `api.enabled=false`）：
  ```console
  $ kpctl cluster join --name cn-ulcb-02 --code ulcb02 --values join-ulcb02.yaml
  $ helm upgrade --install kp-cluster ./charts/kp-cluster \
      --namespace kubeport-system --create-namespace \
      --set api.enabled=false --set agent.enabled=true \
      -f join-ulcb02.yaml --wait
  ```
  > 生产长周期运行建议通过离线 CA 或 cert-manager 签发固定 mTLS 凭证 Secret 并配置 `agent.certSecret`（见 [部署指南（二）](./operator-integration.md)）。
- **内网互通集群（`DIRECT` 模式）**：算力集群保持 `agent.enabled=false`，在 Hub 侧通过 `ManagedCluster` 配置 `connectionMode: Direct` 与最小权限 KubeConfig Secret。

---

## 5. 本地快速拉起演示环境

在本地开发主机上执行以下命令，推荐先体验**单集群端到端闭环**，有需要再体验多集群联邦扩展：

```console
$ make build
$ KEEP=1 ./hack/e2e/run.sh                 # 【首选】本地单集群训推闭环验证与演示
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh # 【可选扩展】1 Hub + 2 可用区多集群联邦与控制台演示
```

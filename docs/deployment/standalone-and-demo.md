# 部署指南（一）：`kp-hub` 统一平台部署、边缘可观测底座配置与第三方标准对接指南

本指南面向**部署 KubePort 全栈算力平台并将其统一控制面 API 对接至内部团队、垂直 SaaS 或商业分销平台**的架构师与运维团队。

KubePort 严格执行**仅通过中心 `kp-hub` 对外提供对接、底层 K8s Operator 不对外暴露**的接口边界：通过部署中心 `kp-hub`（仅依赖**单套 PostgreSQL**，不引入 Redis / Kafka / Temporal）+ 算力子集群 `charts/kp-cluster`（内部自治 Operators + 边缘数据面网关），所有外部调用方只需对接一套 **Google AIP `/v1` RESTful JSON 聚合接口**即可获得多集群编排、两级商业多租户与秒级计量流水，并持 **15 分钟 Ed25519 STS JWT** 直连子集群边缘数据面。

> 若您正在准备新增算力子集群（标准 K8s / 单机 K3s / BYOC）的底层驱动、存储 CSI、Kueue/Volcano 调度组件或部署内部执行面 `charts/kp-cluster`，请参阅 [部署指南（二）：算力子集群（Spoke）Operator 环境准备与部署指南](./operator-integration.md)。

## 0. 快速模式选择：单集群无状态 API（`standalone`） vs 多集群联邦聚合（`fleet`，实验性）

`kp-hub`、嵌入式 Web 控制台与 `kpctl` 共用同一套二进制与 REST 契约，支持按业务阶段无痛切换两种部署模式：

| 模式 | 适用场景 | 部署方式 | 状态依赖 | CLI / Web 体验 |
| :--- | :--- | :--- | :--- | :--- |
| **`standalone`（推荐起步）** | 业务方自行聚合多集群/多租户，仅需每个算力集群暴露轻量无状态 REST API + STS/JWKS + 计量查询 | `charts/kp-cluster` 开启 `api.enabled=true`（复用 `kp-hub --mode=standalone`） | **零外部数据库、零 `ManagedCluster` CRD、零反向隧道** | `kpctl` 通过 `kpctl config set-context / use-context` 管理多集群；Web 控制台自动直达单集群视图（或 `--enable-console=false` 纯 API 模式） |
| **`fleet`（多集群聚合，实验性）** | 需要由 KubePort 统一托管多集群联邦、反向隧道接入与跨集群全局视图 | `charts/kp-hub`（默认 `mode: fleet`）+ 子集群 `agent.enabled=true` | PostgreSQL + `ManagedCluster` CRD + mTLS `:9443` 隧道 | 统一入口聚合所有子集群 |

### 单集群无状态 API 一键部署示例

```bash
helm upgrade --install kp charts/kp-cluster -n kubeport-system --create-namespace \
  --set api.enabled=true \
  --set agent.enabled=false \
  --set api.clusterName=gpu-bj-1 \
  --set api.displayName="Beijing GPU" \
  --set api.keysSecret=kp-api-keys \
  --set api.enableConsole=true   # 设为 false 可关闭 Web 控制台，仅提供无头 REST API
```

配置多个独立单集群上下文并切换：

```bash
kpctl config set-context bj --hub https://bj.api.example.com --api-key kp_sk_bj --workspace team-a --use
kpctl config set-context sh --hub https://sh.api.example.com --api-key kp_sk_sh --workspace team-a
kpctl devbox list                   # 默认操作 bj 集群（无需传 --cluster）
kpctl --context sh devbox list      # 单次命令切换至 sh 集群
```

---

## 1. 生产全栈部署拓扑（`fleet` 模式：Hub 控制面 + Spoke 执行面 + 直连边缘数据面）

| 部署层级 | 核心组件 / Helm Chart | 承载职责与存储后端 |
| :--- | :--- | :--- |
| **中心聚合控制面** | `charts/kp-hub`（多副本无状态）+ **单套 PostgreSQL** | • 唯一持久化事实源（6 组核心表：集群/租户/IAM/全局空间/队列/存储/模板/工作负载/秒级计量）<br>• 提供统一 AK/SK & OIDC 认证、15 分钟 Ed25519 STS 签发（`/.well-known/jwks.json`）、Google AIP `/v1` 接口与内嵌 Web 控制台<br>• 内置水平触发 Sync Engine（`LISTEN/NOTIFY` + `FOR UPDATE SKIP LOCKED` + Server-Side Apply），终态自动归档计量并延迟 5 分钟卸载子集群 CRD |
| **算力集群边缘数据面** | Edge SSH Gateway（`sshpiperd`）+ Gateway API / Envoy + `kp-o11y-gateway`（[DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)） | • 本地缓存 `GET /v1/.well-known/jwks.json` 离线验签 15 分钟 STS JWT，**零中心库依赖**<br>• 承载开发机 SSH 终端、推理高并发流量（含白标域名 `custom_domain`）及全生命周期容器日志/GPU/RDMA/LLM 指标直连 |
| **算力集群自治执行面** | `charts/kp-cluster`（标准 K8s / 单机 K3s / BYOC：`kp-operator-core` + `kp-operator-workload` + Kueue + `kp-cluster-agent`） | • 自治调谐全部 `*.scclabs.dev` CRD 与 Kueue `Cohort`/`LocalQueue`<br>• 通过 `DIRECT` 专线或 `:9443` mTLS `TUNNEL` 反向隧道对接 `kp-hub`（机房零入站端口） |

## 2. 算力集群边缘可观测性与数据面部署配置

在接入算力集群前，确保算力集群已部署轻量高吞吐的时序与日志采集存储栈，并注入统一的 KubePort 契约标签：

1. **GPU 与硬件指标采集（[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/)）**：
   - 开启 DCGM Exporter 的 Kubernetes Pod 映射（自动通过 Kubelet `pod-resources` 绑定 `pod` 与 `namespace`），并在采集 Relabeling 规则中保留 Pod 元数据标签 `workspace.scclabs.dev/name`、`kubeport.scclabs.dev/workload-uid`、`kubeport.scclabs.dev/workload-kind` 与副本/节点序号。
2. **全生命周期日志归档（[vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）**：
   - 在计算节点以 DaemonSet 运行 `vlagent` 实时流式采集容器日志写入集群内 VictoriaLogs（推荐配置 7～30 天保留期）。当终态任务在 5 分钟延迟窗口后被 Hub Sync Engine 自动卸载 CRD 时，全部尾部堆栈日志均已完整留存于 VictoriaLogs 随时可查。
3. **在 `charts/kp-cluster` 中配置边缘数据面与 JWKS 离线验签地址**：

```yaml
# values-cluster-prod.yaml
deploymentMode: split   # 单机 K3s 边缘节点可设为 allInOne

modules:
  workspace: true
  storage: true
  catalog: true
  image: true
  gateway: true
  metering: true
  observability: true
  devbox: true
  train: true
  infer: true
  rl: false
  sandbox: false

edgeAuth:
  # 边缘 SSH / 推理 / 可观测网关定期拉取并本地缓存 Ed25519 公钥，离线验签零中心库依赖
  jwksUrl: "https://hub.kubeport.internal:7443/v1/.well-known/jwks.json"
  jwksRefreshInterval: "5m"

observability:
  gateway:
    enabled: true
    replicas: 2
  metricsBackend:
    type: victoriametrics
    url: http://vmsingle.monitoring.svc:8428
  logsBackend:
    type: victorialogs
    url: http://vlogs.monitoring.svc:9428

metering:
  # 子集群物理核验 Outbox CR 保留时长
  archivedRetentionHours: 72
```

## 3. 部署中心控制面 `charts/kp-hub` 与单套 PostgreSQL

### 步骤一：准备四类前置 Secret

在中心管控集群 `kubeport-system` 命名空间创建：
1. **单套 PostgreSQL 数据库凭据（`kp-hub-postgres`）**：存放高可用 PostgreSQL 15+ 连接 DSN（承载全部 6 组控制面核心表、同步状态机与 `metering_records`；**无需部署 Redis 或 Kafka**）。
2. **数据面 Ed25519 STS 签名密钥（`kp-hub-sts-ed25519`）**：用于签发 15 分钟短效 STS JWT 并通过 `GET /v1/.well-known/jwks.json` 暴露公钥集（支持多 `kid` 平滑轮换）。
3. **凭证加密主密钥（`kp-hub-cipher-key`）**：AES-256-GCM 密钥，用于加密存储 `clusters.kubeconfig_cipher`。
4. **mTLS 隧道证书（`kp-hub-tunnel-tls` 与 `kp-hub-ca-key`）**：用于签发并终止 BYOC 与跨机房算力集群（含单机 K3s）的反向隧道连接。

### 步骤二：安装 `charts/kp-hub`

```yaml
# values-hub-prod.yaml
replicaCount: 2

database:
  driver: postgres
  dsnSecretName: "kp-hub-postgres"
  autoMigrate: true

syncEngine:
  dispatcherWorkers: 8
  batchLimit: 50
  fallbackScanInterval: "2s"
  terminalGcDelay: "5m"
  antiEntropyInterval: "5m"

api:
  listenAddr: ":8080"
  stsSigningKeySecret: "kp-hub-sts-ed25519"
  stsDefaultTtl: "15m"
  cipherKeySecret: "kp-hub-cipher-key"
  allowAnonymous: false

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
  port: 7443
  tls:
    enabled: true
    secretName: kp-hub-ingress-tls
```

```console
$ helm upgrade --install kp-hub ./charts/kp-hub \
    --namespace kubeport-system --create-namespace \
    -f values-hub-prod.yaml --wait
```

### 步骤三：注册算力集群（标准 K8s / 单机 K3s / BYOC）

- **跨机房 / 单机 K3s / 防火墙后方 BYOC 集群（推荐 `TUNNEL` 模式）**：
  调用 `POST /v1/clusters`（或执行 `kpctl cluster join`）生成一次性 Bootstrap Token 与反向隧道一键接入脚本（BYOC 集群可指定 `ownershipTenantId` 锁定为租户独占）：
  ```console
  $ kpctl cluster join --name cn-ulcb-02 --code ulcb02 --values join-ulcb02.yaml
  $ helm upgrade --install kp-cluster ./charts/kp-cluster \
      --namespace kubeport-system --create-namespace \
      -f values-cluster-prod.yaml -f join-ulcb02.yaml --wait
  ```
- **内网互通集群（`DIRECT` 模式）**：在算力集群设置 `agent.enabled=false`，通过 `POST /v1/clusters` 提交 `connectMode: DIRECT` 与最小权限 KubeConfig（经 AES-GCM 加密写入 `clusters.kubeconfig_cipher`）及边缘端点 `edgeEndpoints`。

## 4. 第三方业务团队如何对接 `kp-hub` 标准接口？

第三方 SaaS 或算力渠道分销平台只需对接 `kp-hub` 单一 HTTPS REST 地址与服务账号 AK/SK 凭证（可通过 `GET /v1/openapi.json` 自动生成多语言 SDK，完整契约见 [全功能 REST API 参考规范](./api-integration-reference.md)）：

1. **多租户开通与全局工作空间队列路由（免集群路径硬编码）**：
   - 开通直客或渠道子租户：`POST /v1/tenants`；
   - 创建全局工作空间并透传业务标签：`POST /v1/workspaces`（写入 `externalLabels`）；
   - 按算力池挂载锚定物理集群的弹性队列：`POST /v1/workspaces/{ws}/queues`（定义 `guaranteedGpus` / `burstGpus`）。
2. **算力编排与全局毫秒级分页检索**：
   - 提交任务只需指定 `queue`（自动校验 `CLUSTER_LOCAL` 存储亲和与咨询锁配额）：`POST /v1/workspaces/{ws}/devBoxes`、`trainingJobs`、`inferenceServices`、`imageBuildJobs`，或通过场景模板一键原子编排 `POST /v1/workspaces/{ws}:instantiateTemplate`；
   - AIP-159 跨空间全局检索（直查中心 PG，零子集群压力）：`GET /v1/workspaces/-/trainingJobs?filter=phase="RUNNING"`。
3. **直连边缘数据面（15 分钟 Ed25519 STS 离线验签）**：
   - 换取单资源降权令牌：`POST /v1/iam:mintScopedToken`；
   - 持令牌直连工作负载返回的 `endpoints.logStreamUrl` / `endpoints.metricsUrl`、Edge SSH Gateway 或推理白标域名（私有 Grafana 数据源可配置边缘 `/v1/workspaces/{ws}/prometheus` 端点）。
4. **秒级计量流水对账与欠费风控闭环**：
   - 游标增量拉取带 `externalLabels` 的秒级切片：`GET /v1/tenants/{tenant}/meteringRecords?pageSize=1000&pageToken=...`；
   - 第三方计费中心判定欠费或违约时触发一键冻结与存量停机：`POST /v1/tenants/{tenant}:suspend`（充值后调用 `:resume`）。

## 5. 本地快速拉起全栈演示环境

在本地开发主机上执行以下命令即可一键体验单集群或多可用区联邦闭环：

```console
$ make build
$ KEEP=1 ./hack/e2e/run.sh                # 单集群训推闭环验证与演示
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh # 1 Hub + 2 可用区多集群联邦与控制台演示
```

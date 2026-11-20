# 部署指南（一）：`kp-hub` 统一平台部署、可观测性底座配置与第三方标准对接指南

本指南面向**将 KubePort 作为标准 AI 算力底座供第三方业务系统对接（推荐主路径，覆盖 90% 团队）**，以及**独立全栈部署交付或搭建端到端演示环境**的架构师与运维团队。

通过部署中心 `kp-hub`（挂载计量数据库）+ 算力集群 `charts/kp-cluster`（含可观测网关 `kp-o11y-gateway`），调用方只需对接一套 REST / ConnectRPC 接口即可同时获得多集群算力编排、高并发日志/监控查询与数据库级毫秒计量聚合。

> 若您的团队属于已拥有自研多集群 K8s 管控面、全局监控中心与独立计费数仓的底层基础设施团队，仅需集成单集群 Operator 内核，请参阅 [部署指南（二）：底层 Kubernetes Operator 独立部署指南](./operator-integration.md)。

## 1. 生产全栈部署拓扑（CQRS 控制与数据面分离）

| 部署层级 | 核心组件 / Helm Chart | 承载职责与存储后端 |
| :--- | :--- | :--- |
| **中心控制与读聚合面** | `charts/kp-hub` + **PostgreSQL / ClickHouse** | • 提供统一认证（API Key / OIDC / 账密）、REST & ConnectRPC 接口与内嵌 Web 控制台<br>• 增量拉取各集群已封存 `UsageRecord` 归档入库，支撑跨区跨月亚秒级计量查询<br>• 经专线或 `:9443` mTLS 反向隧道转发低频 CRD 操作与高频可观测查询 |
| **算力集群观测数据面** | [DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)（[vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/)） | • 采集容器基础资源、GPU SM/Tensor/HBM/RDMA 计数器、[vLLM `/metrics`](https://docs.vllm.ai/en/latest/design/metrics/) 及全生命周期容器日志（含崩溃与销毁后归档） |
| **算力集群 Operator 与安全网关** | `charts/kp-cluster`（`kp-operator-core` + `kp-operator-workload` + `kp-o11y-gateway` + `kp-cluster-agent`） | • 自治调谐全部 `*.scclabs.dev` CRD，维护本地 72h 计量 Outbox 缓冲与自动 GC<br>• `kp-o11y-gateway` 执行语法树级 `namespace="{ws}"` 强制注入，旁路 `kube-apiserver` 提供高吞吐遥测读取 |

## 2. 算力集群可观测性底座部署配置

在接入算力集群前，确保算力集群已部署轻量高吞吐的时序与日志采集存储栈，并注入统一的 KubePort 契约标签：

1. **GPU 与硬件指标采集（[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/)）**：
   - 开启 DCGM Exporter 的 Kubernetes Pod 映射（自动通过 Kubelet `pod-resources` 绑定 `pod` 与 `namespace`），并在采集 Relabeling 规则中保留 Pod 元数据标签 `workspace.scclabs.dev/name`、`kubeport.scclabs.dev/workload-kind` 与副本/节点序号。
2. **全生命周期日志归档（[vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）**：
   - 在计算节点以 DaemonSet 运行 `vlagent` 实时流式采集容器日志写入集群内 VictoriaLogs（推荐配置 7～30 天保留期），确保 `DevBox` 挂起、`InferService` 缩容或 `TrainJob` 容错重启销毁旧 Pod 后历史报错日志依然随时可查。
3. **在 `charts/kp-cluster` 中启用可观测性模块与 `kp-o11y-gateway`（规划配置范式）**：

```yaml
# values-cluster-prod.yaml
deploymentMode: split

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
  # 已归档至中心数据库后的本地 UsageRecord CR 保留时长，防止撑满 etcd
  archivedRetentionHours: 72
```

随后提交集群级 `ObservabilityConfig` 对象即可激活推理引擎指标自动发现与租户 `AlertRule` 规则编译。

## 3. 部署中心网关 `charts/kp-hub` 与计量归档库

### 步骤一：准备认证密钥与计量数据库连接

在中心管控集群 `kubeport-system` 命名空间创建三类前置 Secret：
1. **服务与平台对接密钥（`kp-hub-keys`）**：生成 `kp_sk_` 前缀 API Key（仅将 SHA-256 摘要存入 `keys.yaml`），用于第三方业务后端或自动化流水线高并发调用；人类用户可配置 `kp-hub-accounts`（`kpctl account hash --password-stdin`）或对接企业 OIDC SSO。
2. **mTLS 隧道证书（`kp-hub-tunnel-tls` 与 `kp-hub-ca-key`）**：用于签发并终止跨机房算力集群的反向隧道连接。
3. **计量数据库凭据（`kp-hub-metering-db`）**：存放 PostgreSQL 或 ClickHouse 连接 DSN（用于持久化归档各集群已封存 `UsageRecord` 并建立 `(workspace, window_start, resource_pool, workload_kind)` 复合索引）。

### 步骤二：安装 `charts/kp-hub`

```yaml
# values-hub-prod.yaml
replicaCount: 2

api:
  listenAddr: ":8080"
  accountsSecret: "kp-hub-accounts"
  keysSecret: "kp-hub-keys"
  allowAnonymous: false

# 计量归档数据库配置（规划扩展项：替代纯内存 List 汇总）
meteringStore:
  enabled: true
  driver: postgres
  dsnSecretName: "kp-hub-metering-db"
  syncInterval: "1m"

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
$ kubectl apply -f ./charts/kp-cluster/crds/cluster.scclabs.dev_managedclusters.yaml
$ helm upgrade --install kp-hub ./charts/kp-hub \
    --namespace kubeport-system --create-namespace \
    -f values-hub-prod.yaml --wait
```

### 步骤三：注册算力集群（`Tunnel` 或 `Direct` 模式）

- **跨机房/防火墙后方集群（推荐 `Tunnel` 模式）**：
  ```console
  $ kpctl cluster join --name cn-north-az1 --values join-az1.yaml
  $ helm upgrade --install kp-cluster ./charts/kp-cluster \
      --namespace kubeport-system --create-namespace \
      -f values-cluster-prod.yaml -f join-az1.yaml --wait
  ```
- **内网互通集群（`Direct` 模式）**：在算力集群设置 `agent.enabled=false`，在中心集群提交 `connectMode: Direct` 的 `ManagedCluster` 对象关联最小权限 Impersonation `kubeconfig` 与 `kp-o11y-gateway` 内网端点。

## 4. 第三方业务团队如何对接 `kp-hub` 标准接口？

第三方平台只需维护 `kp-hub` 单一 HTTPS 地址与服务级/租户级 `Authorization: Bearer kp_sk_...` 凭证（可通过 `X-Kubeport-Cluster` 与 `X-Kubeport-Workspace` 请求头精确指定目标集群与租户空间，并可通过 `/api/v1/openapi.json` 或 `hub/api/proto` 自动生成客户端 SDK）：

1. **算力编排与实时库存查询（REST / ConnectRPC）**：
   - 查询全网真实离散可启动槽位数：`GET /api/v1/fleet/inventory` 或 `/api/v1/clusters/{c}/inventory`；
   - 声明式管理租户与计算负载：标准 CRUD `/api/v1/workspaces`、`/api/v1/devboxes`、`/api/v1/trainjobs`、`/api/v1/inferservices`、`/api/v1/imagebuilds`。
2. **高频可观测性集成（旁路 APIServer 高吞吐读取）**：
   - 嵌入实时与历史多 Rank 日志面板：`GET /api/v1/o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/logs?rank=0&attempt=latest&follow=true`；
   - 拉取标准化 GPU/RDMA/LLM 曲线：`GET /api/v1/o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/metrics?profile=llm&step=15s`；
   - 直接挂载第三方自有 Grafana：将 Grafana 的 Prometheus 数据源 URL 指向 `https://hub.kubeport.internal:7443/api/v1/o11y/v1/workspaces/{ws}/prometheus`，即可在语法树级租户强隔离保护下自由渲染自定义 PromQL 大盘。
3. **计量流水对账与商业计费集成（PostgreSQL / ClickHouse 驱动）**：
   - 周期拉取租户账单聚合：`GET /api/v1/metering/summary?from=2026-11-01T00:00:00Z&to=2026-12-01T00:00:00Z&groupBy=workspace,resourcePool,metric`；
   - 游标分页同步原子流水至第三方计费中心：`GET /api/v1/metering/records?pageSize=1000&pageToken=...`。

## 5. 本地快速拉起全栈演示环境

在本地开发主机上执行以下命令即可一键体验单集群或多可用区联邦闭环：

```console
$ make build
$ KEEP=1 ./hack/e2e/run.sh                # 单集群训推闭环验证与演示
$ KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh # 1 Hub + 2 可用区多集群联邦与控制台演示
```

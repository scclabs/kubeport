# 第三方平台对接 `kp-hub` 统一 API 参考规范

本手册面向**将 KubePort 集成至自有 AI 平台、商业算力云后端、MLOps 流水线或智能体编排系统的第三方研发团队**，详细定义 `kp-hub` 暴露的认证鉴权、上下文路由头、幂等与错误语义，以及**编排控制、可观测性高频查询、计量数据库聚合**三大标准 API 契约。

## 1. 通信协议、认证与上下文请求头规范

`kp-hub` 在同一 HTTPS 端口上同时服务 **RESTful JSON / 流式接口**（完整机器可读规范由运行实例实时暴露于 `GET /api/v1/openapi.json`）与 **ConnectRPC 强类型接口**（Protobuf 契约位于仓库 `hub/api/proto/kubeport/v1/`，兼容标准 gRPC 与 HTTP POST JSON）。

### 1.1 标准请求头契约

| HTTP Header | 是否必填 | 取值格式与用途说明 |
| :--- | :--- | :--- |
| `Authorization` | **必填** | `Bearer kp_sk_...`（推荐服务端平台使用的 API Key）或 OIDC / 登录签发的会话 Bearer Token |
| `X-Kubeport-Cluster` | 多集群必填 | 指定目标算力集群名称（对应 `ManagedCluster.metadata.name`，如 `cn-north-az1`）；单集群环境可省略自动命中唯一就绪集群 |
| `X-Kubeport-Workspace` | 租户级操作必填 | 指定操作归属的租户工作空间名称（如 `team-nlp`）；若使用的 API Key 已单绑定某唯一租户则可省略 |
| `Idempotency-Key` | 写操作推荐 | 客户端生成的 UUID（映射至对象 `kubeport.scclabs.dev/idempotency-key` 注解），网络超时重试时保证绝不重复创建双份训练任务或开发机 |

### 1.2 统一结构化错误包络（Error Envelope）

所有 `4xx / 5xx` 响应统一返回标准 JSON 错误结构，方便上游网关自动判定重试或向终端透传修复指引：

```json
{
  "code": "INSUFFICIENT_CAPACITY",
  "message": "instance type gpu-h800-8x has 0 startable slots in pool h800-rdma",
  "hint": "query GET /api/v1/fleet/inventory or submit to a Queue with borrowLimit enabled",
  "retryable": true
}
```

- 当 `retryable == true`（如 `503 CLUSTER_UNAVAILABLE`、隧道瞬断或 APIServer 限流 `429`）时，调用方应采用指数退避重试；当 `retryable == false`（如 `400 INVALID_SPEC`、`403 FORBIDDEN`）时应立即终止重试。

## 2. 平面一：多集群库存感知与算力编排控制接口

### 2.1 集群拓扑与离散可启动库存查询

| 方法与路径 | 核心参数 | 返回语义说明 |
| :--- | :--- | :--- |
| `GET /api/v1/clusters` | — | 列出所有已注册算力集群的连接模式（`Direct`/`Tunnel`）、健康状态、心跳代数与支持的能力列表 |
| `GET /api/v1/fleet/inventory` | `gpuType`、`minStartable`、`workspace` | **跨可用区选址核心接口**：毫秒级返回各可用区、各 `ResourcePool` 下每种 `InstanceType` 的实时离散可启动实例数（`startable`）与缓存同步标志（`synced`） |
| `GET /api/v1/clusters/{cluster}/inventory` | `pool` | 查询指定可用区算力集群的详细规格库存与物理池水位 |
| `GET /api/v1/workspaces/{ws}/overview` | — | 聚合返回指定租户的配额上限、当月已用卡时、活跃开发机/训练/推理计数 |

### 2.2 声明式资源通用 CRUD 与生命周期动作接口

所有在 `pkg/kinds` 注册的平台资源（`workspaces`、`queues`、`sshkeys`、`devboxes`、`aicoders`、`trainjobs`、`trainjobgroups`、`benchmarksuites`、`inferservices`、`imagebuilds`、`models`、`modelversions`、`datasets`、`datasetversions`、`clouddisks`、`objectmounts`、`alertrules` 及实验性 `rljobs`、`sandboxclaims`）遵循完全一致的 REST 语义：

```http
# 1. 列表查询（租户级资源携带 X-Kubeport-Workspace 头）
GET    /api/v1/{plural}?limit=100&continue={token}&labelSelector=...

# 2. 获取单个资源完整 Spec 与确定性 Status（含 phase 与 conditions）
GET    /api/v1/{plural}/{name}

# 3. 声明式创建或幂等 Apply
POST   /api/v1/{plural}
POST   /api/v1/apply

# 4. 局部补丁更新（如调整 InferService.spec.replicas、DevBox.spec.instanceType、TrainJob.spec.suspend）
PATCH  /api/v1/{plural}/{name}
Content-Type: application/merge-patch+json

# 5. 删除资源（自动触发底层 Finalizer 级联回收）
DELETE /api/v1/{plural}/{name}
```

### 2.3 共享存储流式文件传输接口

无需启动任何开发机，直接对租户获准访问的 `SharedVolume` 执行零缓冲目录浏览与 Tar 流传输：
- 列目录：`GET /api/v1/volumes/{volume}/fs/ls?path=/code`
- 流式下载文件或目录树（`application/x-tar`）：`GET /api/v1/volumes/{volume}/fs/cat?path=/checkpoints/step-1000`
- 流式上传解压目录树（`application/x-tar`）：`PUT /api/v1/volumes/{volume}/fs/put?path=/code`

## 3. 平面二：可观测性高频查询接口（旁路 `kube-apiserver`）

所有可观测接口由 `kp-hub` 认证后直连目标集群 `kp-o11y-gateway`，自动强制锁定调用者授权的 `{ws}` 命名空间范围：

### 3.1 实时流与历史归档多维日志接口

```http
GET /api/v1/o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/logs
    ?follow=false
    &rank=0|all
    &role=trainer|rollout|env
    &attempt=latest|1
    &grep=RuntimeError|NCCL
    &since=2026-11-20T00:00:00Z
    &limit=500
```

- 请求头 `Accept: text/plain` 返回纯文本流；`Accept: application/x-ndjson` 或 `Accept: text/event-stream` 返回带时间戳、节点序号、重试轮次的结构化日志事件流。

### 3.2 标准化监控指标与故障归因诊断接口

| 方法与路径 | 查询参数 | 用途说明 |
| :--- | :--- | :--- |
| `GET /api/v1/o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/metrics` | `profile=overview\|gpu\|rdma\|llm\|storage`、`start`、`end`、`step=15s`、`groupBy=pod\|gpu\|rank` | 返回归一化指标时间序列（屏蔽底层 DCGM / vLLM 版本指标名差异），直接渲染控制台监控图表 |
| `GET /api/v1/o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/diagnostics` | `window=30m` | 一次性返回生命周期事件、容器退出码/`OOMKilled`、多机慢节点偏斜度与**脱敏物理节点硬件异常归因** |
| `GET\|POST /api/v1/o11y/v1/workspaces/{ws}/prometheus/api/v1/{query,query_range}` | 标准 Prometheus HTTP API 参数 | 语法树强制注入 `namespace="{ws}"` 的原生 PromQL 接口，可直接挂载第三方 Grafana 数据源 |
| `POST /api/v1/o11y/v1/workspaces/{ws}/logs/query` | `query`、`start`、`end`、`limit` | 强制限制在当前租户命名空间内的原生 LogsQL / LogQL 管道分析接口 |

## 4. 平面三：计量数据库聚合与对账导出接口（PostgreSQL / ClickHouse 驱动）

`kp-hub` 输出纯客观物理消耗量（`quantity`，十进制精确字符串）与可选基准折算成本，第三方平台拉取后在自身商业账务库中执行价格折扣、额度抵扣与账单出账：

```http
# 1. 多维分组聚合统计（按租户、集群、资源池、规格、负载类型、天/小时汇总）
GET /api/v1/metering/summary?workspace=team-nlp&from=2026-11-01T00:00:00Z&to=2026-12-01T00:00:00Z&groupBy=cluster,resourcePool,workloadKind,metric

# 2. 已封存整点原子流水游标分页拉取（用于第三方数仓定时同步对账）
GET /api/v1/metering/records?from=2026-11-20T00:00:00Z&to=2026-11-20T06:00:00Z&pageSize=1000&pageToken={cursor}

# 3. 含当前未封存整点窗口的准实时消耗查询
GET /api/v1/metering/realtime?workspace=team-nlp
```

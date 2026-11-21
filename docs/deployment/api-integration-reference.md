# 第三方平台对接 `kp-hub` 统一聚合 API 参考规范（Google AIP 风格）

本手册面向**将 KubePort 集成至自有 AI 平台、垂直 SaaS 应用、商业算力渠道分销后端、MLOps 流水线或 AI Agent 编排系统的第三方研发团队**，系统定义 `kp-hub` 控制面聚合 API（`/v1/...`）的协议约定、IAM 与 Ed25519 STS 鉴权体系、四大业务领域路由清单、核心请求/响应报文示例及直连边缘数据面规范。

---

## 1. 通用协议约定、鉴权与并发控制

### 1.1 协议栈与 Google AIP 资源导向规范

- **单一契约多协议输出**：采用 Protobuf（`hub/api/proto/kubeport/v1/`）定义单一接口契约，通过 `grpc-gateway` / ConnectRPC 在同一 HTTPS 端口同时暴露 **gRPC / ConnectRPC** 与标准 **RESTful JSON** 接口，自动生成 **OpenAPI 3.1** 规范（`GET /v1/openapi.json`）与多语言 SDK。
- **命名与自定义动作（Custom Methods）**：资源集合统一采用复数 `lowerCamelCase`（如 `/v1/workspaces/{ws}/trainingJobs`）；非标准 CRUD 状态跃迁统一采用冒号动作 `:verb`（如 `:cancel`、`:stop`、`:start`、`:commitImage`、`:prewarm`、`:suspend`、`:resume`、`:mintScopedToken`、`:instantiateTemplate`）。
- **免集群路径硬编码**：业务方只需操作全局 `Workspace` 并指定锚定特定物理集群的 `Queue`，系统确定性推导出目标 `cluster_id`（并在写入事务内同步执行 `CLUSTER_LOCAL` 存储卷亲和校验与队列/父租户咨询锁配额校验）。
- **跨空间通配检索（AIP-159）**：支持以 `-` 替代 `{ws}` 实现租户级跨空间聚合检索，例如：
  ```http
  GET /v1/workspaces/-/trainingJobs?filter=phase="RUNNING"&pageSize=50&pageToken=...
  ```
- **幂等与乐观并发控制**：
  - 所有 `POST` 创建接口支持查询参数 `?requestId={uuid}`（兼容 `Idempotency-Key` 请求头）实现网络超时安全重放，保证绝不重复创建双份任务；
  - 所有 `PATCH` 更新接口支持基于 `etag`（映射内部 `desired_gen`，如 `"gen-3"`）的乐观并发校验，防止并发修改覆盖。

### 1.2 认证凭证与数据面 Ed25519 STS 降权令牌

| 凭证形态 | 适用场景 | 签发与验签机制 |
| :--- | :--- | :--- |
| **服务账号 AK/SK（`SERVICE_ACCOUNT`）** | 第三方 SaaS / 渠道分销后端、CI/CD、AI Agent 自动化调用 | 经 `Authorization: Bearer ...` 或 AK/SK 认证头接入 `kp-hub`，服务端比对 Argon2id/Bcrypt 哈希并基于 `iam_bindings`（`PLATFORM` / `TENANT` / `WORKSPACE`）鉴权。 |
| **用户 OIDC 会话令牌（`USER`）** | Web 控制台、人类工程师 `kpctl auth login` | 对接企业 OIDC SSO，自然人主体与租户解耦，通过 `iam_bindings` 多对多授权。 |
| **15 分钟 Ed25519 STS JWT** | **直连边缘数据面**（SSH 终端、推理服务、日志与监控流） | 调用 `POST /v1/iam:mintScopedToken` 签发限定单个 `workspace`、单资源 `uid` 与动作权限的短效 JWT；各子集群边缘网关本地缓存 `GET /v1/.well-known/jwks.json` 实现**零中心库依赖离线验签**。 |

### 1.3 统一结构化错误包络与标准故障诊断码

所有 `4xx / 5xx` 错误响应统一返回结构化 JSON（便于上游平台自动化重试与透传修复建议）：

```json
{
  "code": "INVALID_ARGUMENT",
  "message": "volume workspaces/partnerA-cust88/volumes/bj01-lustre-ckpt (cluster cls-bj01) cannot mount on queue ulcb02-h100-train (cluster cls-ulcb02)",
  "hint": "choose a queue in cluster cls-bj01 or mount a GLOBAL_S3 volume instead",
  "retryable": false
}
```

- **Fail-Fast 不可重试错误（`retryable: false`）**：如 `400 INVALID_ARGUMENT`（跨集群 `CLUSTER_LOCAL` 存储亲和冲突）、`403 PERMISSION_DENIED`（租户已 `SUSPENDED` 或 RBAC 拒绝）、`409 FAILED_PRECONDITION`（`etag` 冲突或队列/批发总配额超限）。
- **可指数退避重试错误（`retryable: true`）**：如 `429 RESOURCE_EXHAUSTED`、`503 UNAVAILABLE`。
- **工作负载运行态标准化诊断码（`diagnosis.code`）**：`kp-hub` 上行 Watcher 将底层 Pod/Node 异常归一为稳定枚举：`OK`、`OOM_KILLED`、`IMAGE_AUTH_FAILED`、`IMAGE_PULL_BACKOFF`、`NCCL_TIMEOUT`、`RDMA_DEVICE_ERROR`、`QUOTA_PREEMPTED`、`NODE_GPU_HARDWARE_FAULT`。

---

## 2. 控制面完整路由清单（四大业务领域）

### 2.1 IAM 鉴权与基础设施域

| 方法与路由 | 说明 |
| :--- | :--- |
| `POST /v1/iam:mintScopedToken` | 签发限定特定 `workspace`、单资源 `uid` 及动作权限的 **15 分钟 Ed25519 短效 STS JWT**，供前端/CLI 直连边缘数据面。 |
| `GET /v1/.well-known/jwks.json` | 暴露 Ed25519 公钥集，供各子集群 Edge SSH Gateway、推理网关与 `kp-o11y-gateway` 离线缓存验签。 |
| `GET /v1/clusters` | 查询当前租户可见的算力集群列表（含自营池与租户 BYOC 集群）、加速卡规格、RDMA 能力、连接模式与健康状态。 |
| `POST /v1/clusters` | 注册标准 K8s 集群（`DIRECT`）或生成单机 K3s 边缘节点 / BYOC 反向隧道（`TUNNEL`）一键接入脚本。 |
| `GET /v1/clusters/{cluster}/inventory` | 查询指定算力集群各物理池与硬件规格的实时离散可启动槽位数（`startable`）；全网跨集群聚合查询支持 `GET /v1/clusters/-/inventory`。 |

### 2.2 多租户商业化、工作空间与队列域

| 方法与路由 | 说明 |
| :--- | :--- |
| `POST /v1/tenants` | 创建直客租户（`DIRECT`）、渠道商租户（`WHOLESALE`）或由渠道商自助开通下游子租户（`SUB_TENANT`，支持配置 `customDomain` 白标域名）。 |
| `POST /v1/tenants/{tenant}:suspend` | 欠费或违规一键冻结租户（外部计费系统触发：阻断新建请求并下发存量开发机/推理服务停机意图）。 |
| `POST /v1/tenants/{tenant}:resume` | 解除冻结，恢复租户正常提交与服务能力。 |
| `GET /v1/tenants/{tenant}/meteringRecords` | 基于时间区间与 `pageToken` 游标增量拉取秒级计量账单切片（原样透传 `externalLabels`，只做客观计量不做计价）。 |
| `POST /v1/workspaces` | 创建全局逻辑工作空间（支持写入第三方业务透传 `externalLabels`）。 |
| `GET /v1/workspaces` | 分页列出当前租户下的全局工作空间列表。 |
| `POST /v1/workspaces/{ws}/queues` | 在工作空间下挂载绑定特定物理 `cluster` 与 `resourcePool` 的算力队列，配置 `guaranteedGpus` 与 `burstGpus` 两级配额。 |
| `GET /v1/workspaces/{ws}/queues` | 查询空间内各集群队列的配额上限、当前活跃卡数（实时 `is_active = TRUE` 聚合）与排队水位。 |

### 2.3 存储、镜像构建、资产目录与场景模板域

| 方法与路由 | 说明 |
| :--- | :--- |
| `POST /v1/workspaces/{ws}/volumes` | 声明跨集群全局对象存储卷（`GLOBAL_S3`，映射子集群 `ObjectMount`）或集群本地高速存储卷（`CLUSTER_LOCAL`，映射 `SharedVolume` / `CloudDisk` / `PublicData`）。 |
| `POST /v1/workspaces/{ws}/imageBuildJobs` | 提交无特权容器镜像构建任务（支持 Dockerfile / BaseImageScript / Snapshot），支持构建后自动触发目标集群节点预热（`POST .../imageBuildJobs/{job}:prewarm`）。 |
| `GET /v1/templates` | 查询平台公共或租户私有应用模板列表（如 ComfyUI、Llama-Factory、vLLM 套件）。 |
| `POST /v1/workspaces/{ws}:instantiateTemplate` | 指定模板与目标 `queue`，在单个 PostgreSQL 事务内原子创建关联存储卷与工作负载。 |
| `GET\|POST /v1/workspaces/{ws}/{models,datasets}` | （KubePort 目录扩展）管理模型与数据集版本资产（支持 `.staging` + SHA-256 原子校验落盘与跨空间只读共享）。 |

### 2.4 核心算力工作负载域

| 方法与路由 | 说明 |
| :--- | :--- |
| `POST /v1/workspaces/{ws}/devBoxes` | 创建交互式开发容器实例（指定 `queue` 自动路由至目标集群，持久化系统盘与挂载卷）。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:start` | 开机申请 GPU 算力（事务校验配额后置 `desired_state = 'PRESENT', is_active = TRUE`）。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:stop` | 关机释放 GPU 算力，仅保留根盘与挂载卷（置 `desired_state = 'STOPPED', is_active = FALSE`，实时释放配额并结算尾部卡时）。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:commitImage` | 将当前开发容器环境通过 CSI 快照增量层无损固化提交为新容器镜像记录。 |
| `POST /v1/workspaces/{ws}/trainingJobs` | 提交分布式训练任务（支持 `PYTORCH_DDP`、`RAY`、`MPI`、`CUSTOM`，底层对接 Volcano 成组调度与 RDMA 直通）。 |
| `POST /v1/workspaces/{ws}/trainingJobs/{job}:cancel` | 终止排队或运行中的训练任务，两阶段确认销毁子集群 CRD 并立即结算已产生卡时。 |
| `GET /v1/workspaces/{ws}/trainingJobs` | 毫秒级分页筛选训练任务（直接查询中心 PG，零子集群压力；支持 `/v1/workspaces/-/trainingJobs` 跨空间全局查询及 `externalLabels` 过滤）。 |
| `POST /v1/workspaces/{ws}/inferenceServices` | 部署在线推理服务（支持多副本自动扩缩容、Scale-to-Zero、多机 LWS 显存分片与多版本金丝雀灰度）。 |
| `GET\|POST /v1/workspaces/{ws}/{aiCoders,trainJobGroups,benchmarkSuites}` | （KubePort 算力扩展）纯 CPU 工作台 `AICoder`、受控并发网格 `TrainJobGroup` 与千卡压测 `BenchmarkSuite`（实验模块支持 `rlJobs`、`sandboxClaims`）。 |

---

## 3. 核心接口 JSON 报文示例

### 3.1 示例一：创建全局工作空间并绑定异构集群队列

```http
POST /v1/workspaces?workspaceId=partnerA-cust88
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "displayName": "Autonomous Driving Model Team",
  "tenant": "tenants/partner-a",
  "externalLabels": {
    "subTenantId": "cust_88",
    "projectCode": "ad-v4"
  }
}
```

```http
POST /v1/workspaces/partnerA-cust88/queues?queueId=ulcb02-h100-train
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "cluster": "clusters/cn-ulcb-02",
  "resourcePool": "h100-80g-ib",
  "guaranteedGpus": 8,
  "burstGpus": 32,
  "priorityClass": "HIGH"
}
```

### 3.2 示例二：提交分布式训练任务（含全局 S3 + 集群本地并行卷亲和校验）

```http
POST /v1/workspaces/partnerA-cust88/trainingJobs?trainingJobId=qwen3-pretrain-01&requestId=550e8400-e29b-41d4-a716-446655440000
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "displayName": "Qwen3-72B Stage1 Pretrain",
  "queue": "workspaces/partnerA-cust88/queues/ulcb02-h100-train",
  "externalLabels": {
    "subTenantId": "cust_88",
    "orderId": "ord_99201"
  },
  "framework": {
    "type": "PYTORCH_DDP",
    "workerReplicas": 4
  },
  "runtime": {
    "image": "registry.internal/llm/pytorch:2.5-cuda12.4",
    "command": ["torchrun", "--nproc_per_node=8", "pretrain.py"],
    "env": {
      "NCCL_DEBUG": "WARN"
    },
    "resourcesPerReplica": {
      "cpuCores": 96,
      "memoryGiB": 1024,
      "accelerators": {
        "model": "NVIDIA_H100_80GB",
        "count": 8
      },
      "rdma": true
    },
    "mounts": [
      {
        "volume": "workspaces/partnerA-cust88/volumes/global-s3-datasets",
        "mountPath": "/mnt/datasets",
        "readOnly": true
      },
      {
        "volume": "workspaces/partnerA-cust88/volumes/ulcb02-lustre-ckpt",
        "mountPath": "/mnt/checkpoints",
        "readOnly": false
      }
    ]
  },
  "schedulingPolicy": {
    "maxRuntimeSeconds": 259200,
    "preemptible": false
  }
}
```

```json
// Response: 201 Created
{
  "name": "workspaces/partnerA-cust88/trainingJobs/qwen3-pretrain-01",
  "uid": "trj-ulcb02-9f8e7d6c5b",
  "etag": "\"gen-1\"",
  "cluster": "clusters/cn-ulcb-02",
  "queue": "workspaces/partnerA-cust88/queues/ulcb02-h100-train",
  "phase": "QUEUED",
  "desiredState": "PRESENT",
  "diagnosis": {
    "code": "OK",
    "message": "Queued for 32x NVIDIA_H100_80GB gang admission"
  },
  "endpoints": {
    "logStreamUrl": "https://logs.ulcb02.ai-platform.com/v1/streams/trj-ulcb02-9f8e7d6c5b",
    "metricsUrl": "https://metrics.ulcb02.ai-platform.com/v1/workloads/trj-ulcb02-9f8e7d6c5b"
  },
  "createTime": "2026-11-21T09:15:00Z"
}
```

### 3.3 示例三：第三方平台游标增量拉取秒级计量账单切片

```http
GET /v1/tenants/partner-a/meteringRecords?pageSize=2&pageToken=eyJ...
Authorization: Bearer <access_token>
```

```json
{
  "meteringRecords": [
    {
      "recordId": "trj-ulcb02-9f8e7d6c5b_1795251600",
      "workspace": "workspaces/partnerA-cust88",
      "cluster": "clusters/cn-ulcb-02",
      "workloadUid": "trj-ulcb02-9f8e7d6c5b",
      "workloadKind": "TRAINING_JOB",
      "resourceType": "NVIDIA_H100_80GB",
      "quantity": 32,
      "usageSeconds": 3600,
      "windowStart": "2026-11-21T09:00:00Z",
      "windowEnd": "2026-11-21T10:00:00Z",
      "externalLabels": {
        "subTenantId": "cust_88",
        "orderId": "ord_99201"
      }
    }
  ],
  "nextPageToken": "eyJsYXN0SWQiOi..."
}
```

### 3.4 示例四：签发 15 分钟边缘数据面降权 STS 令牌

```http
POST /v1/iam:mintScopedToken
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "workspace": "workspaces/partnerA-cust88",
  "resource": "workspaces/partnerA-cust88/trainingJobs/qwen3-pretrain-01",
  "actions": ["logs.read", "metrics.read"],
  "ttlSeconds": 900
}
```

```json
{
  "accessToken": "eyJhbGciOiJFZERTQSIsImtpZCI6Imt1YmVwb3J0LWVkMjU1MTktMDEifQ...",
  "tokenType": "Bearer",
  "expireTime": "2026-11-21T09:30:00Z"
}
```

---

## 4. 直连边缘数据面规范（零 Hub 带宽瓶颈 · 零中心库依赖）

遵循**“大带宽数据面不经过 Hub”**铁律，工作负载返回的 `endpoints` 直接指向目标子集群边缘网关（`clusters.edge_endpoints` 或租户白标 `custom_domain`）。各边缘网关本地缓存 `GET /v1/.well-known/jwks.json` 公钥集离线验证 15 分钟 Ed25519 STS JWT，即使中心控制面维护重启，边缘数据面依然零抖动运行：

### 4.1 边缘可观测性网关（`kp-o11y-gateway`：VictoriaLogs + VictoriaMetrics）

客户端携带 STS JWT 直连 `endpoints.logStreamUrl` / `endpoints.metricsUrl`（私有无公网出口的 BYOC 集群自动透明回退经 `kp-hub` 反向隧道转发）：

| 数据面接口 | 查询参数 | 用途与租户隔离机制 |
| :--- | :--- | :--- |
| **实时与归档多维日志**<br>`GET /v1/streams/{workload_uid}` | `follow=true\|false`、`rank=0\|all`、`role`、`attempt=latest\|1`、`grep`、`since`、`limit` | 支持 `Accept: text/plain` 与 `application/x-ndjson`/`text/event-stream`；终态任务 CRD 在延迟 5 分钟清理前已完成尾部日志排空，历史日志永久可查于 VictoriaLogs。 |
| **标准化硬件与 LLM 指标**<br>`GET /v1/workloads/{workload_uid}/metrics` | `profile=overview\|gpu\|rdma\|llm\|storage`、`start`、`end`、`step=15s`、`groupBy=pod\|gpu\|rank` | 返回归一化指标时间序列（GPU SM/Tensor/HBM、RDMA、LLM `TTFT`/`ITL`/`KV-Cache`/排队深度），屏蔽底层 DCGM/vLLM 指标名差异。 |
| **故障归因诊断**<br>`GET /v1/workloads/{workload_uid}/diagnostics` | `window=30m` | 聚合生命周期事件、退出码/`OOMKilled`、多机慢节点偏斜度与**脱敏物理节点硬件异常归因**。 |
| **沙箱化原生 PromQL / LogsQL**<br>`/v1/workspaces/{ws}/prometheus/api/v1/{query,query_range}`<br>`POST /v1/workspaces/{ws}/logs/query` | 标准 Prometheus / LogsQL 查询参数 | 网关验证 STS JWT 作用域并在语法树（AST）层强制重写注入 `namespace="ws-{id}"`，可直接作为租户级 Grafana 数据源接入。 |

### 4.2 边缘 SSH 网关、在线推理网关与存储流式传输

- **开发机终端直连（Edge SSH Gateway）**：通过 `clusters.edge_endpoints.ssh`（单端口 `sshpiperd` 用户名路由 + 双跳 Ed25519 主机密钥钉死）直连开发机，Web Terminal 持 15 分钟 STS JWT 鉴权。
- **在线推理高并发网关（Envoy / Gateway API）**：外部推理流量直达 `https://{svc}-{ws}.{inferDomain}/v1/*`（批发渠道商支持自动绑定白标 `tenants.custom_domain`），边缘校验 API Key 或 STS JWT，支持金丝雀流量切分与 SSE 长流零缓冲。
- **共享存储流式传输（`kp-fileagent`）**：通过 `GET /v1/workspaces/{ws}/volumes/{vol}:ls`、`:download` 与 `PUT ...:upload` 对共享并行卷执行按需唤醒（空闲 30m 缩至 0）与 Tar-Slip 安全防护流式读写。

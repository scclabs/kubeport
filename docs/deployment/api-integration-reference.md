# KubePort REST API 集成参考（`/v1`）

除日志流、`/.well-known/jwks.json` 与 `/docs` 外，所有接口均返回 JSON，并通过 `Authorization: Bearer <token>` 鉴权。错误信息统一返回 `{"code","message","hint","retryable"}`。

## 通用请求约定

- **幂等写入（`Idempotency-Key`）**：对创建类 `POST` 请求传入 `Idempotency-Key` 请求头时，网关将 `{key, sha256(body), timestamp}` 持久化在主资源 annotation（多副本无状态一致）。相同 Key 且请求体一致返回 `200 OK` 与 `X-Idempotency-Replayed: true`；请求体不一致返回 `409 IDEMPOTENCY_CONFLICT`。
- **集群路由一致性**：若指定 `?cluster=<name>` 或 `X-Kubeport-Cluster: <name>` 且与网关 `--cluster-name` 不符，请求被拒绝，避免跨集群误写入。
- **命名空间路由与兼容别名**：所有 3 段及以上 `/v1/workspaces/{workspace}/*` 路径均透明映射至 `/v1/namespaces/{workspace}/*`（兼支持 `X-Kubeport-Namespace`）。

## 1. 平台元信息、能力与身份鉴权

| 方法 | 路径 | 说明 |
| :--- | :--- | :--- |
| `GET` | `/healthz`、`/readyz`、`/v1/version` | 存活/就绪检查与网关版本元数据 |
| `GET` | `/.well-known/jwks.json` | 校验 STS JWT 的 Ed25519 公钥集合 |
| `GET` | `/v1/capabilities` | 探测已安装算子模块、启用特性与平台默认配置 |
| `GET` | `/v1/whoami` | 查询当前调用方身份、授权命名空间与管理员标记 |
| `GET` | `/v1/openapi.json` | 静态、强类型 Domain OpenAPI 3.1 规范（由 `pkg/domain/v1` DTO 生成） |
| `GET` | `/v1/overview`、`/v1/namespaces/{namespace}/overview` | 集群与命名空间概览摘要 |
| `POST` | `/v1/sts/token` | 签发短效 Ed25519 STS JWT（`FileServer` 数据面传输等） |
| `GET`/`POST` | `/v1/auth/verify` | 供 Gateway API / Ingress 调用的前向鉴权端点 |

## 2. 产品领域编排 API

| 领域资源 | 集合/详情路径 | 支持操作与动作端点 |
| :--- | :--- | :--- |
| **Workspace** | `/v1/workspaces[/{name}]` | `GET` 列表/详情（按权限过滤）；`POST` 创建 / `DELETE` 删除（需管理员） |
| **InstanceType** | `/v1/instancetypes[/{name}]`<br>`/v1/namespaces/{ns}/instancetypes[/{name}]` | `GET` 算力规格、GPU/RDMA 型号与实时节点可调度槽位 |
| **Volume** | `/v1/namespaces/{ns}/volumes` (`?state=active\|trashed\|all`)<br>`/v1/namespaces/{ns}/volumes/{name}` | `POST` 建卷（同步挂载 `FileServer/default`）；`DELETE` 软删至回收站（或 `?purge=true` 物理删除，被挂载返回 `409 VOLUME_IN_USE`）；`POST :restore`；`POST :expand`（`Pending` 返回 `409 VOLUME_NOT_BOUND`）；`POST /volumes:file-session` 签发 WebDAV STS 会话 |
| **DevBox** | `/v1/namespaces/{ns}/devboxes[/{name}]` | `GET` / `POST`（展开 `InstanceType` + 挂载卷/模型 + 伴生 `SSHRoute`）/ `DELETE`（级联清理 `SSHRoute`）；`POST :resize`（split-SSA 剥离 0-GPU 残留字段）；`POST :stop`/`:start`/`:restart`/`:reset-rootdisk`/`:commit`；`GET :logs`、`POST :exec`、`GET :diagnose` |
| **ImageBuild** | `/v1/namespaces/{ns}/imagebuilds[/{name}]` | `GET` / `POST` / `DELETE`（无根 BuildKit 构建，支持 `prewarm`）；`GET :logs`、`POST :exec`、`GET :diagnose` |
| **DevBox Commits** | `/v1/namespaces/{ns}/devboxes/{name}/commits[/{commit}]` | `GET` 查询指定 DevBox 的提交记录与详情 |
| **Model** | `/v1/namespaces/{ns}/models[/{name}]` | `GET` 聚合视图（Artifact + Cache + Export）；`POST /models` 登记外部模型 Artifact；`DELETE` 删除 Cache 或 Export；`POST /models/{name}:cache`（触发预热）；`POST /models:export`（禁止引用已回收站卷：`409 VOLUME_TRASHED`） |
| **TrainTask** | `/v1/namespaces/{ns}/traintasks[/{name}]` | `GET` / `POST`（原子 `core+it` SSA 展开 `InstanceType` + 模型共享存储）/ `DELETE`；`POST :stop`；`GET :logs`、`POST :exec`、`GET :diagnose`（N 跳解析至底层 Worker Pod） |
| **TrainTaskGroup / Benchmark** | `/v1/namespaces/{ns}/traintaskgroups[/{name}]`<br>`/v1/namespaces/{ns}/benchmarks[/{name}]` | `GET` / `POST` / `DELETE`；`GET :logs`、`POST :exec`、`GET :diagnose`；TrainTaskGroup 详情附带 `trials` 列表 |
| **InferenceService** | `/v1/namespaces/{ns}/inferenceservices[/{name}]` | `GET` / `POST` / `PATCH` / `PUT` / `DELETE`（5 合 1 编排主负载、`ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding`；`PATCH` 清空伴生字段自动清理对应 CR）；`POST :scale`/`:suspend`/`:unsuspend`/`:rollout`；`GET :logs`、`POST :exec`、`GET :diagnose` |
| **Usage** | `/v1/namespaces/{ns}/usage` | `GET` 物理用量汇总（支持 `?from=`、`?to=` RFC3339 与 `?groupBy=workload\|kind\|instanceType`） |

DevBox 的 SSH 公钥只随创建请求的 `ssh.authorizedKeys` 传入，网关不维护独立的公钥目录；`kpctl devbox create` 未指定 `--ssh-key` 时读取本机 `~/.ssh/id_{ed25519,ecdsa,rsa}.pub`，并会合并 `sshgw-identity` 平台公钥以支持 SSH 网关登录。

## 3. 纯 Domain 边界

网关**不提供** `/v1/raw/...`、`/v1/apply`、`/v1/kinds`、`/v1/schema` 或任意通用集合路由，也不提供多文档 YAML/JSON Apply。任何未在本文档中列出的 `/v1/...` 路径（包括集群管理员调用）统一返回：

```json
{"code":"NOT_FOUND","message":"no such endpoint: /v1/...","hint":"this gateway exposes only the domain API; see GET /v1/openapi.json","retryable":false}
```

排障所需的 Pod 级日志与命令执行统一通过领域工作负载的 `:logs` / `:exec`，并支持 `?pod=`、`?rank=`、`?replica=` 选择具体 Pod。

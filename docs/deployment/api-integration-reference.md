# KubePort REST API 集成参考（`/v1`）

除日志流与 `/.well-known/jwks.json`、`/docs` 外，所有接口均返回 JSON 格式响应，并通过 `Authorization: Bearer <token>` 请求头鉴权。

## 核心与动态发现端点

| 方法 | 路径 | 说明 |
| :--- | :--- | :--- |
| `GET` | `/healthz`、`/readyz`、`/v1/version` | 存活检查、就绪检查与构建版本元数据 |
| `GET` | `/.well-known/jwks.json` | 用于离线校验 STS JWT 的 Ed25519 公钥集合 |
| `GET` | `/v1/kinds` | 核心资源与动态发现的 CRD 类型列表 |
| `GET` | `/v1/openapi.json` | 运行时动态生成的 OpenAPI 3.1 规范文档 |
| `GET` | `/v1/overview` | 集群级概览摘要 |
| `GET` | `/v1/namespaces/{namespace}/overview` | 命名空间级概览摘要（兼容 `X-Kubeport-Namespace` 请求头） |
| `POST` | `/v1/sts/token` | 为数据面网关签发短效 Ed25519 STS JWT |
| `GET`/`POST` | `/v1/auth/verify` | 供 Ingress / Gateway API 调用的边缘前向鉴权端点 |

## 动态资源与动作端点

- **命名空间规范 CRUD**：
  - `GET`、`POST` `/v1/namespaces/{namespace}/{collection}`
  - `GET`、`PATCH`、`DELETE` `/v1/namespaces/{namespace}/{collection}/{name}`
  - `POST` `/v1/namespaces/{namespace}/{collection}/{name}:{suspend|unsuspend|scale}`
  - `GET` `/v1/namespaces/{namespace}/{collection}/{name}:logs`
  - `POST` `/v1/namespaces/{namespace}/{collection}/{name}:exec`
- **Server-Side Apply**：
  - `POST` `/v1/apply`、`POST` `/v1/namespaces/{namespace}/apply`（支持 `application/yaml` 或 JSON，支持多文档流）
- **集群级 / 管理员全局视图**：
  - `GET`、`POST` `/v1/{collection}`、`GET`、`PATCH`、`DELETE` `/v1/{collection}/{name}`
- **历史路径兼容别名**：所有 3 段及以上的 `/v1/workspaces/{workspace}/*` 请求路径会透明路由至 `/v1/namespaces/{workspace}/*` 对应处理器。

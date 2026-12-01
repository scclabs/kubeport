# REST API 集成参考（`/v1`）

`kp-apiserver` 提供确定性的静态 OpenAPI 3.1 契约（`GET /v1/openapi.json`）与内嵌交互式浏览器（`/` 与 `/docs`）。所有管理、目录、计量、排障与白名单原生 CRD 透传请求均通过统一认证、命名空间隔离与结构化错误信封 `{"code","message","hint","retryable"}` 暴露。

> **命名空间与集群路由约定**：
> - 命名空间级路径统一使用 `/v1/namespaces/{namespace}/...`；
> - 可选通过 `X-Kubeport-Cluster` 请求头或 `?cluster=` 校验目标集群名称（不匹配网关 `--cluster-name` 时返回 `404`）；
> - 业务工作负载、Workspace 与 PVC 的声明式 CRUD 统一通过 `/v1/k8s/...` 操作原生 Kubernetes CRD/PVC，网关不再暴露业务字段翻译或域级 CRUD 端点（旧路径统一返回结构化 `404 NOT_FOUND`）。

## 1. 系统探针、身份认证与数据面 STS

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /healthz` | 公开 | 存活探针，返回 `{"status":"ok","cluster":"..."}` |
| `GET /readyz` | 公开 | 就绪探针，返回 `{"status":"ready"}` |
| `GET /v1/version` | 公开 | 服务端版本、Git Commit、构建时间、品牌与集群名 |
| `GET /v1/openapi.json` | 公开 | 静态生成的 OpenAPI 3.1 契约文档 |
| `GET /.well-known/jwks.json` | 公开 | Ed25519 STS JWT 验证公钥（RFC 8037 OKP JWKS） |
| `GET /v1/whoami` | Bearer | 返回当前主体（`user`、`principal`、`namespaces`、`isClusterAdmin`） |
| `GET\|POST /v1/auth/verify` | Bearer / `X-Api-Key` / STS JWT | 边缘网关前向鉴权，校验凭据与 `?namespace=` 权限并回写 `X-Kubeport-*` 头 |
| `POST /v1/sts/token` | Bearer | 签发绑定集群与命名空间作用域的短期 Ed25519 STS JWT（兼容别名 `POST /v1/iam:mintScopedToken`） |

## 2. 能力探测与概览聚合

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/capabilities` | 认证调用方 | 返回集群已安装的 11 个算子模块（含 `datadock`）、特性开关与平台默认值 |
| `GET /v1/overview` | 认证调用方（支持 `?namespace=`） | 集群级资源与工作负载计数摘要（纯 Informer 缓存读） |
| `GET /v1/namespaces/{namespace}/overview` | 命名空间 | 单命名空间工作负载、活跃数据卷与 Pod 计数摘要 |

## 3. 脱敏目录与计量聚合（只读）

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/instancetypes` | 集群管理员 | 全部算力规格及实时多卡碎片感知 `schedulableCount` |
| `GET /v1/instancetypes/{name}` | 集群管理员 | 单个算力规格详情与实时槽位 |
| `GET /v1/namespaces/{namespace}/instancetypes` | 命名空间 | 按 `Workspace.spec.resourcePools` 过滤的算力规格列表 |
| `GET /v1/namespaces/{namespace}/instancetypes/{name}` | 命名空间 | 命名空间可见的单个算力规格详情 |
| `GET /v1/storageclasses` | 集群管理员 | 脱敏存储类目录（裁剪 CSI `parameters`） |
| `GET /v1/storageclasses/{name}` | 集群管理员 | 单个脱敏存储类详情 |
| `GET /v1/namespaces/{namespace}/storageclasses` | 命名空间 | 按 `Workspace.spec.storagePools` 过滤的脱敏存储目录 |
| `GET /v1/namespaces/{namespace}/storageclasses/{name}` | 命名空间 | 命名空间可见的单个脱敏存储类详情 |
| `GET /v1/namespaces/{namespace}/usage` | 命名空间 | 计量汇总；支持 `?from=`、`?to=`（RFC3339）与 `?groupBy=workload\|kind\|instanceType` |

## 4. 8 跳排障与数据面会话

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/namespaces/{namespace}/{workload}/{name}:diagnose` | 4 维诊断（资源状态/Conditions + Kueue 队列接纳 + Pod 与崩溃前 50 行日志 + Warning Events）。`{workload}` 支持 `devboxes`、`imagebuilds`、`traintasks`、`traintaskgroups`、`benchmarks`、`inferenceservices` |
| `GET /v1/namespaces/{namespace}/{workload}/{name}:logs` | 8 跳 Owner 图日志流；支持 `?pod=`、`?container=`、`?tailLines=`、`?follow=true`、`?previous=true`、`?role=`、`?rank=`、`?replica=` |
| `POST /v1/namespaces/{namespace}/{workload}/{name}:exec` | 8 跳 Owner 图非交互容器命令执行，请求体 `{"command":[...],"container","pod","role","rank","replica"}` |
| `GET /v1/namespaces/{namespace}/volumes/{name}:diagnose` | PVC 诊断（Pending/StorageClass/扩容状态、RWO 多消费方告警、Warning Events） |
| `POST /v1/namespaces/{namespace}/volumes:file-session` | 唤醒既有 `FileServer/default`（写入 `fileserver.scclabs.dev/last-active` 心跳）并签发 WebDAV Ed25519 STS JWT；若 `FileServer/default` 不存在则返回 `404` |

## 5. 白名单零翻译原生 Kubernetes 透传（`/v1/k8s/...`，默认开启）

通过 `--enable-k8s-proxy` 控制（默认 `true`），转发路径为：

- `/v1/k8s/api/v1/namespaces/{namespace}/persistentvolumeclaims[/{name}[/status]]`
- `/v1/k8s/apis/{group}/{version}/namespaces/{namespace}/{resource}[/{name}[/status]]`（命名空间级 CRD）
- `/v1/k8s/apis/{group}/{version}/{resource}[/{name}[/status]]`（集群级 CRD，仅 `IsClusterAdmin()`）

支持 `GET`（含 `?watch=true`）、`HEAD`、`POST`、`PUT`、`PATCH`（`application/apply-patch+yaml` 与 `application/merge-patch+json`）、`DELETE`：

- **可读写白名单**：`persistentvolumeclaims`、`workspaces`（集群管理员）、`devboxes`、`devboxcommits`、`imageprewarms`（集群管理员）、`fileservers`、`imagebuilds`、`inferenceservices`、`lorabindings`、`modelroutes`、`rolloutchannels`、`tokenratelimitpolicies`、`modelartifacts`、`modelcaches`、`modelexports`、`modelrepositories`、`sshroutes`、`benchmarksuites`、`traintaskgroups`、`traintasks`。
- **严格只读白名单**：`resourcemeters`、`resourceusages`、`instancetypes`、`resourcepools`、`clusterdatasets`、`clusterdatasetpools`、`sshgatewayclasses`、`sshgateways`。
- **永久禁止**：`secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 及所有 RBAC、准入控制与证书 API。
- **审计行为**：仅 `POST` 创建请求注入 `kubeport.scclabs.dev/created-by` 注解；`PUT`/`PATCH` 绝不覆写原创建者。

# REST API 参考

所有错误响应使用统一信封 `{"code","message","hint","retryable"}`，并回写 `X-Request-Id`。`kp-apiserver` 基于 `contracts/crds/` 中全部 **32 个锁定 CRD** 与核心 `PersistentVolumeClaim` 自动生成强类型 OpenAPI 3.1 契约（`GET /v1/openapi.json`，支持 `?installed=true` 按已装算子裁剪）。

## 1. 探针、认证、用户管理与数据面

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /healthz` / `GET /readyz` | 公开 | 存活/就绪探针 |
| `GET /v1/version` | 公开 | 版本、Commit、构建时间、品牌、集群名与区域 |
| `GET /v1/openapi.json` | 公开 | 完整 OpenAPI 3.1（优先实时拉取集群白名单 CRD Schema，30s 刷新并带 `ETag`/`304`；回退编译期快照；`?installed=true` 仅输出已安装算子） |
| `GET /.well-known/jwks.json` | 公开 | Ed25519 STS 公钥（RFC 8037 OKP JWKS） |
| `GET /v1/auth/config` | 公开 | 控制台可用登录方式（`keys` / `anonymous` / `oidc` / `password`）与非敏感 OIDC 参数 |
| `POST /v1/auth/login` | 公开 | 托管用户用户名 + 密码登录，签发短期 Ed25519 会话令牌 |
| `GET /v1/whoami` | Bearer | 当前主体（`user`、`role`、`namespaces`、`scopes`、`isClusterAdmin`、`canManageUsers`、`usersManagedHere`） |
| `GET\|POST /v1/auth/verify` | Bearer / `X-Api-Key` / STS JWT | 边缘前向鉴权；校验 `?namespace=`、`?audience=`、`?scope=`、`?require_namespace=true`（对应 `X-Kubeport-*` 头；头与查询参数冲突时 `400`） |
| `POST /v1/sts/token` | Bearer | 签发绑定集群与命名空间作用域的短期 Ed25519 STS JWT |
| `GET\|POST /v1/admin/users` | `cluster-admin` | 列出/创建托管用户（仅存 SHA-256 与密码哈希，明文 API Key 仅创建时返回一次） |
| `PATCH\|DELETE /v1/admin/users/{user}` | `cluster-admin` | 更新用户角色/命名空间/密码/到期/限流，或删除用户（禁止删除自己） |
| `POST /v1/admin/users/{user}/rotate` | `cluster-admin` | 轮换托管用户 API Key（明文仅返回一次，旧 Key 即刻失效） |

## 2. 能力、概览与只读目录

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/capabilities` | 认证调用方 | 已安装的 11 个算子模块、特性开关与平台默认值 |
| `GET /v1/overview` | 带 `?namespace=`（管理员可不带） | 集群/命名空间资源与工作负载计数（Informer 缓存） |
| `GET /v1/namespaces/{ns}/overview` | 命名空间 | 工作负载、数据卷、Pod 计数与所属 `Workspace` 只读摘要 |
| `GET /v1/instancetypes[/{name}]` | 管理员 / 命名空间 | 碎片感知 `schedulableCount` 目录；`?raw=true` 或写请求透传原生 `InstanceType` |
| `GET /v1/namespaces/{ns}/instancetypes[/{name}]` | 命名空间 | 按 `Workspace.spec.resourcePools` 裁剪的目录 |
| `GET /v1/storageclasses[/{name}]` | 管理员 / 命名空间 | 脱敏存储目录（永不返回 CSI `parameters`），按 `Workspace.spec.storagePools` 过滤 |
| `GET /v1/namespaces/{ns}/usage` | 命名空间 | 计量聚合；`?from=`、`?to=`（RFC3339）与 `?groupBy=workload\|kind\|instanceType` |

镜像仓库不由网关代理：每个 Workspace / Namespace 由 `workspace` 算子管理同名 Harbor project，连接信息（`status.registry` 的 `phase`、`project`、`ociPrefix`、`consoleURL`、`apiURL`、`storageQuotaBytes`）经 overview 或 `NamespaceRegistry` 透传。

## 3. 排障与数据面会话

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/namespaces/{ns}/{workload}/{name}:diagnose` | 4 维诊断（资源状态/Conditions + Kueue 队列接纳 + Pod 与崩溃前 50 行日志 + Warning Events）。`{workload}`：`devboxes`、`imagebuilds`、`traintasks`、`traintaskgroups`、`benchmarksuites`（别名 `benchmarks`）、`inferenceservices` |
| `GET /v1/namespaces/{ns}/{workload}/{name}:logs` | 8 跳 Owner 图日志流；`?pod=`、`?container=`、`?tailLines=`、`?follow=true`、`?previous=true`、`?role=`、`?rank=`、`?replica=` |
| `POST /v1/namespaces/{ns}/{workload}/{name}:exec` | 非交互命令执行，body `{"command":[...],"container","pod","role","rank","replica"}` |
| `GET /v1/namespaces/{ns}/volumes/{name}:diagnose` | PVC 诊断（Pending/StorageClass/扩容、RWO 多消费方、Warning Events） |
| `POST /v1/namespaces/{ns}/volumes:file-session` | 唤醒 `FileServer/default`（写 `fileserver.scclabs.dev/last-active`）并签发 WebDAV STS JWT；不存在时 `404` |

## 4. CRD 聚合与原生透传

简洁路径：`/v1/[namespaces/{ns}/]{plural}[/{name}[/status]]`；集群管理员跨命名空间列表/Watch：`GET /v1/{plural}`；原生别名：`/v1/k8s/api/v1/...`、`/v1/k8s/apis/{group}/{version}/...`。

| 分类 | 资源 |
| --- | --- |
| 命名空间可读写（成员与管理员） | `persistentvolumeclaims`、`trashedvolumes`、`devboxes`、`devboxcommits`、`devboxoperations`、`imagebuilds`、`inferenceservices`、`lorabindings`、`modelroutes`、`rolloutchannels`、`sshroutes`、`benchmarksuites`、`traintaskgroups`、`traintasks` |
| 管理员可写（命名空间级：`workspace-admin` / `cluster-admin` 可写，`workspace-member` 只读） | `fileservers`、`tokenratelimitpolicies`、`sshgateways`、`namespaceregistries`、`namespaceobservabilities` |
| 管理员可写（集群级：仅 `cluster-admin`） | `workspaces`、`instancetypes`、`resourcepools`、`namespacenetworks`、`namespacequotas`、`namespaceaccesses`、`clustermodels`、`clustermodelpools`、`clusterdatasets`、`clusterdatasetpools`、`imageprewarms`、`sshgatewayclasses` |
| 严格只读 | `resourcemeters`、`resourceusages` |
| 永久禁止 | `secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 与全部 RBAC/准入/证书 API |

支持 `GET`（含 `?watch=true`）、`HEAD`、`POST`、`PUT`、`PATCH`（Merge/JSON Patch/SSA/Strategic Merge）、`DELETE`。简洁路径 `POST`/`PUT` 省略 `apiVersion`/`kind` 时按路由补全（冲突值 `400`）；响应默认过滤 `managedFields`、`selfLink`、`clusterName`、`finalizers`、`ownerReferences`、`deletionGracePeriodSeconds` 与 `last-applied-configuration`（`?includeManagedFields=true` 保留）；上游 Kubernetes `Status` 错误归一化为统一信封。

`kp-apiserver` 本身不提供业务 CRUD：业务对象一律经此路径收发原生 CR，或直接 `kubectl apply`。

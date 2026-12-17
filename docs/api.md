# REST API 参考

所有错误响应使用统一信封 `{"code","message","hint","retryable"}`，并回写 `X-Request-Id`。`kp-apiserver` 基于 `contracts/crds/` 中全部 **37 个锁定 CRD** 与核心 `PersistentVolumeClaim` 自动生成强类型 OpenAPI 3.1 契约（`GET /v1/openapi.json`，支持 `?installed=true` 按已装算子裁剪）。

## 1. 探针、认证与数据面 STS

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /healthz` / `GET /readyz` | 公开 | 存活/就绪探针 |
| `GET /v1/version` | 公开 | 版本、Commit、构建时间、品牌与集群名 |
| `GET /v1/openapi.json` | 公开 | 完整 OpenAPI 3.1（优先实时拉取集群白名单 CRD Schema，30s 刷新并带 `ETag`/`304`；回退编译期快照；`?installed=true` 仅输出已安装算子） |
| `GET /.well-known/jwks.json` | 公开 | Ed25519 STS 公钥（RFC 8037 OKP JWKS） |
| `GET /v1/auth/config` | 公开 | 控制台可用认证通道（`workspace` ServiceAccount TokenReview、`keys`、`oidc`、`anonymous`）与非敏感 OIDC / Workspace 命名空间参数 |
| `GET /v1/whoami` | Bearer | 当前主体（`user`、`role`：`cluster-admin`\|`workspace-admin`\|`workspace-member`\|`workspace-viewer`、`namespaces`、`scopes`、`isClusterAdmin`、`canManageUsers`） |
| `GET\|POST /v1/auth/verify` | Bearer / `X-Api-Key` / STS JWT | 边缘前向鉴权；校验 `?namespace=`、`?audience=`、`?scope=`、`?require_namespace=true`（对应 `X-Kubeport-*` 头；头与查询参数冲突时 `400`） |
| `POST /v1/sts/token` | Bearer | 签发绑定集群与命名空间作用域的短期 Ed25519 数据面 STS JWT（只读调用方仅允许 `:read`/`:ro` 作用域） |

## 2. 能力、概览与只读目录

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/capabilities` | 认证调用方 | 已安装的 12 个算子模块与 5 个生态调度/网关模块、特性开关与平台默认值 |
| `GET /v1/overview` | 带 `?namespace=`（管理员可不带） | 集群/命名空间资源与工作负载计数（Informer 缓存） |
| `GET /v1/namespaces/{ns}/overview` | 命名空间 | 工作负载、数据卷、Pod 计数与所属 `Workspace` 只读摘要 |
| `GET /v1/instancetypes[/{name}]` | 管理员 / 命名空间 | 碎片感知 `schedulableCount` 目录；`?raw=true` 或写请求透传原生 `InstanceType` |
| `GET /v1/namespaces/{ns}/instancetypes[/{name}]` | 命名空间 | 按 `Workspace.spec.resourcePools` 裁剪的目录 |
| `GET /v1/storageclasses[/{name}]` | 管理员 / 命名空间 | 脱敏存储目录（永不返回 CSI `parameters`），按 `Workspace.spec.storagePools` 过滤 |
| `GET /v1/namespaces/{ns}/storageclasses[/{name}]` | 命名空间 | 按指定工作空间 `Workspace.spec.storagePools` 裁剪的脱敏存储目录 |
| `GET /v1/namespaces/{ns}/usage` | 命名空间 | 计量聚合；`?from=`、`?to=`（RFC3339）与 `?groupBy=workload\|kind\|instanceType` |

## 2.5 Harbor 镜像管理与集群外推送令牌

配置 `--harbor-url`（Helm `api.harbor.*`）并提供独立的非 Admin 平台 System Robot（仅 `project:read`、`quota:read`、`repository:list/read/pull/push`、`artifact:read/list/delete`、`tag:list/delete`、`scan:read`、`robot:CRUD`，零 `project:create/delete/update` 权限；凭据经 Pod `secretKeyRef` 环境变量注入，`kp-apiserver` 的 `ClusterRole` 保持零 K8s `secrets` 权限）后开启；`/v1/capabilities` 自动上报 `modules.harbor=true`、`features.images=true`、`features.imageRobots=true` 并推导 `defaults.registry`。未配置时返回 `503 CAPABILITY_DISABLED`。Harbor Project 生命周期与集群内默认拉取凭据仍由 `workspace` 算子托管，网关仅做无状态镜像运维与外部令牌签发。

| 方法与路径 | 作用域 / 权限 | 说明 |
| --- | --- | --- |
| `GET /v1/images/public` | 认证调用方 | 聚合 Harbor 公共项目镜像目录（进程内缓存 30s），解析 `image.scclabs.dev/*` 注解与 Trivy 扫描摘要；支持 `?category=`、`?framework=`、`?cuda=`、`?q=` |
| `GET /v1/namespaces/{ns}/image-quota` | 命名空间只读+ | 查询对应租户 Harbor 项目的存储与制品配额及当前用量（优先取 `Workspace.status.registry.project`，回退为 `projectPrefix + ns`） |
| `GET /v1/namespaces/{ns}/image-repositories` | 命名空间只读+ | 分页列出租户 Harbor 项目下的私有镜像仓库（`?page=`、`?pageSize=` 最大 100、`?q=`） |
| `GET /v1/namespaces/{ns}/image-repositories/{repo}/artifacts` | 命名空间只读+ | 列出指定私有仓库（支持多级路径如 `alice%2Fdevbox`）的 OCI 制品、Tag、注解与扫描摘要 |
| `GET \| DELETE /v1/namespaces/{ns}/image-repositories/{repo}/artifacts/{ref}` | `GET` 只读+ / `DELETE` 需写权限 | 按合法 OCI Tag 或 `sha256:<64-hex>` Digest 查询或删除制品（拒绝 `workspace-viewer`，删除记入网关审计日志） |
| `GET /v1/namespaces/{ns}/image-robots` | 命名空间只读+ | 列出由 `kubeport` 签发（`kp-<project>-` 托管前缀且单项目作用域）的该项目外部访问令牌元数据（绝不返回 secret，隐藏 `workspace` 集群内 pull 机器人与平台系统机器人） |
| `POST /v1/namespaces/{ns}/image-robots` | 命名空间写权限 | 为当前租户 Harbor 项目签发单项目作用域 Robot（`kp-<project>-<name>`，`access: read\|write`，仅 `repository: pull` 或 `pull+push`，强制有限有效期并写入创建人标识）；一次性返回 `secret`、`ociPrefix` 与 `dockerLoginCommand` |
| `DELETE /v1/namespaces/{ns}/image-robots/{robotId}` | 命名空间写权限 | 吊销外部访问令牌；删除前三重校验（单项目作用域且归属当前租户、具 `kp-<project>-` 托管前缀、权限严格限于 `repository: pull/push`），防跨项目 IDOR 与误删集群内部机器人 |

## 3. 排障与数据面会话

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/namespaces/{ns}/{workload}/{name}:diagnose` | 4 维诊断（资源状态/Conditions + Kueue 队列接纳 + Pod 与崩溃前 50 行日志 + Warning Events）。`{workload}`：`devboxes`、`imagebuilds`、`traintasks`、`inferenceservices` |
| `GET /v1/namespaces/{ns}/{workload}/{name}:logs` | 8 跳 Owner 图日志流；`?pod=`、`?container=`、`?tailLines=`、`?follow=true`、`?previous=true`、`?role=`、`?rank=`、`?replica=` |
| `POST /v1/namespaces/{ns}/{workload}/{name}:exec` | 非交互命令执行，body `{"command":[...],"container","pod","role","rank","replica"}` |
| `GET /v1/namespaces/{ns}/volumes/{name}:diagnose` | PVC 诊断（Pending/StorageClass/扩容、RWO 多消费方、Warning Events） |
| `POST /v1/namespaces/{ns}/volumes:file-session` | 唤醒 `FileServer/default`（写 `fileserver.scclabs.dev/last-active`）并签发 WebDAV STS JWT；不存在时 `404` |

## 4. CRD 聚合与原生透传

简洁路径：`/v1/[namespaces/{ns}/]{plural}[/{name}[/status]]`；集群管理员跨命名空间列表/Watch：`GET /v1/{plural}`；原生别名：`/v1/k8s/api/v1/...`、`/v1/k8s/apis/{group}/{version}/...`。

| 分类 | 资源 |
| --- | --- |
| 命名空间可读写（成员与管理员） | `persistentvolumeclaims`、`trashedvolumes`、`datasets`、`devboxes`、`devboxcommits`、`devboxoperations`、`imagebuilds`、`inferenceservices`、`lorabindings`、`modelroutes`、`rolloutchannels`、`models`、`tenantalertrules`、`sshroutes`、`traintasks` |
| 管理员可写（命名空间级：`workspace-admin` / `cluster-admin` 可写，`workspace-member` 只读） | `fileservers`、`tokenratelimitpolicies`、`modelsyncjobs`、`metricstenants`、`metricsviews`、`sshaccesspolicies`、`sshgateways`、`sshreferencegrants` |
| 管理员可写（集群级：仅 `cluster-admin`） | `workspaces`、`workspacetemplates`、`instancetypes`、`resourcepools`、`devboxtemplates`、`imageprewarms`、`clustermodels`、`clustermodelpools`、`modelwarmups`、`clusterdatasets`、`clusterdatasetpools`、`sshgatewayclasses` |
| 严格只读 | `resourcemeters`（集群级：仅 `cluster-admin` 可读）、`resourceusages`、`resourceusagesummaries`（命名空间级） |
| 永久禁止 | `secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 与全部 RBAC/准入/证书 API |

支持 `GET`（含 `?watch=true`）、`HEAD`、`POST`、`PUT`、`PATCH`（Merge/JSON Patch/SSA/Strategic Merge）、`DELETE`。简洁路径 `POST`/`PUT` 省略 `apiVersion`/`kind` 时按路由补全（冲突值 `400`）；响应默认过滤 `managedFields`、`selfLink`、`clusterName`、`finalizers`、`ownerReferences`、`deletionGracePeriodSeconds` 与 `last-applied-configuration`（`?includeManagedFields=true` 保留）；上游 Kubernetes `Status` 错误归一化为统一信封。

`kp-apiserver` 本身不提供业务 CRUD：业务对象一律经此路径收发原生 CR，或直接 `kubectl apply`。

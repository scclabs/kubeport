# REST API 集成参考（`/v1`）

`kp-apiserver` 自动基于编译期嵌入的 `contracts/crds/` 全部 28 个 CRD 与核心 `PersistentVolumeClaim` 生成强类型 OpenAPI 3.1 契约（`GET /v1/openapi.json`，支持 `?installed=true` 按集群已装算子裁剪）与内嵌交互式浏览器（`/` 与 `/docs`）。所有管理、目录、计量、排障与零翻译 CRD 聚合请求均通过统一认证、命名空间隔离与结构化错误信封 `{"code","message","hint","retryable"}` 暴露。

> **命名空间与集群路由约定**：
> - 命名空间级路径统一使用 `/v1/namespaces/{namespace}/...`；
> - 可选通过 `X-Kubeport-Cluster` 请求头或 `?cluster=` 校验目标集群名称（不匹配网关 `--cluster-name` 时返回 `404`）；
> - 业务工作负载、Workspace、Dataset 与 PVC 通过简洁 REST 路径 `/v1/[namespaces/{namespace}/]{plural}[/{name}[/status]]`（或原生路径别名 `/v1/k8s/...`）直接收发原生 Kubernetes CR JSON/YAML，零字段翻译，可直接供内部平台基于 `/v1/openapi.json` 自动生成 Go/TS/Python SDK。

## 1. 系统探针、身份认证与数据面 STS

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /healthz` | 公开 | 存活探针，返回 `{"status":"ok","cluster":"..."}` |
| `GET /readyz` | 公开 | 就绪探针，返回 `{"status":"ready"}` |
| `GET /v1/version` | 公开 | 服务端版本、Git Commit、构建时间、品牌与集群名 |
| `GET /v1/openapi.json` | 公开 | 完整 OpenAPI 3.1 契约文档（优先从集群实时拉取白名单 `*.scclabs.dev` 组的最新 CRD Schema，30s 刷新并带 `ETag`/`304`，离线或未安装时自动回退至编译期 `contracts/crds/` 快照；`?installed=true` 仅输出当前集群已安装算子） |
| `GET /.well-known/jwks.json` | 公开 | Ed25519 STS JWT 验证公钥（RFC 8037 OKP JWKS） |
| `GET /v1/whoami` | Bearer | 返回当前主体（`user`、`principal`、`namespaces`、`isClusterAdmin`） |
| `GET\|POST /v1/auth/verify` | Bearer / `X-Api-Key` / STS JWT | 边缘网关前向鉴权，校验凭据与 `?namespace=` 权限并回写 `X-Kubeport-*` 头 |
| `POST /v1/sts/token` | Bearer | 签发绑定集群与命名空间作用域的短期 Ed25519 STS JWT（兼容别名 `POST /v1/iam:mintScopedToken`） |

## 2. 能力探测与概览聚合

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/capabilities` | 认证调用方 | 返回集群已安装的 11 个算子模块（含 `datadock`）、特性开关与平台默认值 |
| `GET /v1/overview` | 认证调用方（支持 `?namespace=`） | 集群级资源与工作负载计数摘要（纯 Informer 缓存读）；`namespaces` 总数仅集群管理员可见，带 `?namespace=` 时附带所属 `workspace` 只读摘要 |
| `GET /v1/namespaces/{namespace}/overview` | 命名空间 | 单命名空间工作负载、活跃数据卷、Pod 计数与所属 `workspace`（`spec`/`status`，含配额、资源池、队列）只读摘要 |

## 3. 脱敏目录与计量聚合（只读）

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/instancetypes` | 集群管理员 | 全部算力规格及实时多卡碎片感知 `schedulableCount` |
| `GET /v1/instancetypes/{name}` | 集群管理员 | 单个算力规格详情与实时槽位 |
| `GET /v1/namespaces/{namespace}/instancetypes` | 命名空间 | 按 `Workspace.spec.resourcePools` 过滤的算力规格列表；`resourcePools` 与 `schedulableCount` 只包含白名单资源池 |
| `GET /v1/namespaces/{namespace}/instancetypes/{name}` | 命名空间 | 命名空间可见的单个算力规格详情 |
| `GET /v1/storageclasses` | 集群管理员 | 脱敏存储类目录（裁剪 CSI `parameters`） |
| `GET /v1/storageclasses/{name}` | 集群管理员 | 单个脱敏存储类详情 |
| `GET /v1/namespaces/{namespace}/storageclasses` | 命名空间 | 按 `Workspace.spec.storagePools` 过滤的脱敏存储目录 |
| `GET /v1/namespaces/{namespace}/storageclasses/{name}` | 命名空间 | 命名空间可见的单个脱敏存储类详情 |
| `GET /v1/namespaces/{namespace}/usage` | 命名空间 | 计量汇总；支持 `?from=`、`?to=`（RFC3339）与 `?groupBy=workload\|kind\|instanceType` |

## 3.5 Harbor 镜像目录与工作空间私有仓库

配置 `--harbor-url`（Helm `api.harbor.*`）后开启，`/v1/capabilities` 上报 `modules.harbor=true`、`features.images=true` 并在未显式设置 `--default-registry` 时自动推导 `defaults.registry`；未配置时返回 `503 CAPABILITY_DISABLED`。

| 方法与路径 | 作用域 | 说明 |
| --- | --- | --- |
| `GET /v1/images/public` | 认证调用方 | 聚合 Harbor 公共项目镜像目录（进程内缓存 30s），解析 `image.scclabs.dev/*` 注解与 Trivy 扫描摘要；支持 `?category=`、`?framework=`、`?cuda=`、`?q=` 过滤 |
| `GET /v1/namespaces/{namespace}/image-quota` | 命名空间 | 查询 `ws-{namespace}` 项目的 Harbor 存储与制品数配额/用量 |
| `GET /v1/namespaces/{namespace}/image-repositories` | 命名空间 | 分页列出 `ws-{namespace}` 下的私有镜像仓库（`?page=`、`?pageSize=` 最大 100、`?q=` 子串搜索） |
| `GET /v1/namespaces/{namespace}/image-repositories/{repository}/artifacts` | 命名空间 | 列出指定私有仓库（支持多级路径如 `alice/devbox`）的 OCI 制品、Tag、注解与 Trivy 扫描摘要 |
| `GET \| DELETE /v1/namespaces/{namespace}/image-repositories/{repository}/artifacts/{reference}` | 命名空间 | 按合法 OCI Tag 或 `sha256:<64-hex>` Digest 查询或删除制品（删除记入网关审计日志；`repository` 与 `reference` 均严格校验 OCI 语法，拒绝路径穿越） |

## 4. 8 跳排障与数据面会话

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/namespaces/{namespace}/{workload}/{name}:diagnose` | 4 维诊断（资源状态/Conditions + Kueue 队列接纳 + Pod 与崩溃前 50 行日志 + Warning Events）。`{workload}` 支持 `devboxes`、`imagebuilds`、`traintasks`、`traintaskgroups`、`benchmarks`、`inferenceservices` |
| `GET /v1/namespaces/{namespace}/{workload}/{name}:logs` | 8 跳 Owner 图日志流；支持 `?pod=`、`?container=`、`?tailLines=`、`?follow=true`、`?previous=true`、`?role=`、`?rank=`、`?replica=` |
| `POST /v1/namespaces/{namespace}/{workload}/{name}:exec` | 8 跳 Owner 图非交互容器命令执行，请求体 `{"command":[...],"container","pod","role","rank","replica"}` |
| `GET /v1/namespaces/{namespace}/volumes/{name}:diagnose` | PVC 诊断（Pending/StorageClass/扩容状态、RWO 多消费方告警、Warning Events） |
| `POST /v1/namespaces/{namespace}/volumes:file-session` | 唤醒既有 `FileServer/default`（写入 `fileserver.scclabs.dev/last-active` 心跳）并签发 WebDAV Ed25519 STS JWT；若 `FileServer/default` 不存在则返回 `404` |

## 5. 零翻译简洁 REST 聚合与原生透传（默认开启）

通过 `--enable-k8s-proxy` 控制（默认 `true`），所有 26 个白名单 CRD 与核心 `PersistentVolumeClaim` 同时提供：

- **简洁 REST 聚合路径（推荐，已自动注册完整 OpenAPI 3.1 Schema 与示例）**：
  - 命名空间级资源：`/v1/namespaces/{namespace}/{plural}[/{name}[/status]]`
  - 集群管理员跨命名空间列表/Watch：`GET /v1/{plural}`（支持 `?watch=true&labelSelector=...&limit=...&continue=...`）
  - 集群级资源（仅 `IsClusterAdmin()`）：`/v1/{plural}[/{name}[/status]]`
  - 特例：`GET /v1/[namespaces/{namespace}/]instancetypes[/{name}]` 默认返回实时 GPU 碎片感知 `InstanceTypeView` 目录，`GET /v1/instancetypes[/{name}]?raw=true`（集群管理员）与 `POST/PUT/PATCH/DELETE /v1/instancetypes[/{name}]`、`/status` 直接透传原生 `InstanceType` CRD。
- **原生 Kubernetes 路径别名**：
  - `/v1/k8s/api/v1/namespaces/{namespace}/persistentvolumeclaims[/{name}[/status]]`
  - `/v1/k8s/apis/{group}/{version}/namespaces/{namespace}/{resource}[/{name}[/status]]`
  - `/v1/k8s/apis/{group}/{version}/{resource}[/{name}[/status]]`（集群级 CRD 或管理员跨命名空间列表/Watch）

支持 `GET`（含 `?watch=true`）、`HEAD`、`POST`、`PUT`、`PATCH`（`application/merge-patch+json`、`application/apply-patch+yaml`、`application/json-patch+json` 与 `application/strategic-merge-patch+json`）、`DELETE`：

- **命名空间可读写（租户与管理员）**：`persistentvolumeclaims`、`devboxes`、`devboxcommits`、`devboxoperations`、`fileservers`、`imagebuilds`、`inferenceservices`、`lorabindings`、`modelroutes`、`rolloutchannels`、`tokenratelimitpolicies`、`modelartifacts`、`modelcaches`、`modelexports`、`modelrepositories`、`sshroutes`、`benchmarksuites`、`traintaskgroups`、`traintasks`。
- **平台管理员可写（`AdminWriteOnly`）**：集群级 `workspaces`、`instancetypes`、`resourcepools`、`clusterdatasets`、`clusterdatasetpools`、`imageprewarms`、`sshgatewayclasses`，以及命名空间级 `sshgateways`（租户命名空间内只读、管理员可写）。
- **严格只读**：`resourcemeters`、`resourceusages`（计费计量记录仅由算子产出）。
- **永久禁止**：`secrets`、`pods`、`nodes`、`namespaces`、`serviceaccounts` 及所有 RBAC、准入控制与证书 API。
- **易用性与统一契约**：简洁路径 `POST`/`PUT` 省略 `apiVersion`/`kind` 时自动按路由补全（传入冲突值返回 `400`）；命名空间存在性优先命中本地 Informer 缓存；响应默认过滤客户端无需关心的 Kubernetes 内部管理元数据（`metadata.managedFields`、`selfLink`、`clusterName`、`finalizers`、`ownerReferences`、`deletionGracePeriodSeconds` 及 `kubectl.kubernetes.io/last-applied-configuration`，按需传 `?includeManagedFields=true` 可原样保留）；上游 Kubernetes `Status` 错误自动归一化为统一 `{"code","message","hint","retryable"}` 信封；所有响应回写 `X-Request-Id`；仅 `POST` 创建请求注入 `kubeport.scclabs.dev/created-by` 注解，`PUT`/`PATCH` 绝不覆写原创建者。

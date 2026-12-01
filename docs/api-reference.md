# KubePort REST API 集成参考（`/v1`）

除 `:logs` 流、`/.well-known/jwks.json`、`/metrics`（Prometheus 文本）与 `/`、`/docs` Inspector 外，所有接口均返回 JSON，并通过 `Authorization: Bearer <token>` 鉴权。错误统一返回 `{"code","message","hint","retryable"}`。

## 通用请求约定

- **幂等写入（`Idempotency-Key`）**：创建类 `POST` 携带 `Idempotency-Key` 时将 `{key, sha256(body), timestamp}` 持久化于目标主资源 annotation（多副本天然一致）。Key 与请求体一致返回 `200 OK` + `X-Idempotency-Replayed: true`；Key 相同但摘要不同返回 `409 IDEMPOTENCY_CONFLICT`；无该 Key 冲突返回 `409 ALREADY_EXISTS`。
- **集群一致性与命名空间别名**：`?cluster=` 或 `X-Kubeport-Cluster` 与网关 `--cluster-name` 不符时拒绝请求；3 段及以上 `/v1/workspaces/{workspace}/*` 透明映射至 `/v1/namespaces/{workspace}/*`（兼支持 `X-Kubeport-Namespace`）。
- **纯 Domain 边界**：网关默认只提供强类型领域端点（完整规范见 `GET /v1/openapi.json`）；未注册路径（无论调用方权限如何）统一返回 `404 NOT_FOUND`。唯一例外是默认关闭的 `/v1/k8s/...` 白名单透传，见第 4 节。

## 1. 平台元信息、能力与身份鉴权

| 方法 | 路径 | 说明 |
| :--- | :--- | :--- |
| `GET` | `/healthz`、`/readyz`、`/v1/version` | 存活/就绪检查与网关版本元数据 |
| `GET` | `/.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`） | 校验 STS JWT 的 Ed25519 公钥集合 |
| `GET` | `/v1/capabilities` | 探测已安装算子模块、启用特性与平台默认配置 |
| `GET` | `/v1/whoami` | 查询当前调用方身份、授权命名空间与管理员标记 |
| `GET` | `/v1/openapi.json` | 由 `pkg/domain/v1` DTO 静态生成的 Domain OpenAPI 3.1 规范 |
| `GET` | `/v1/overview`、`/v1/namespaces/{namespace}/overview` | 集群与命名空间概览摘要 |
| `GET` | `/metrics` | Prometheus 文本导出：弃用写入计数、最近命中时间与审计窗口起点（见第 3 节） |
| `GET` | `/v1/deprecations` | 弃用写入审计报告（JSON，需鉴权，见第 3 节） |
| `POST` | `/v1/sts/token`（兼容别名 `/v1/iam:mintScopedToken`） | 签发短效 Ed25519 STS JWT（`FileServer` 数据面传输等） |
| `GET`/`POST` | `/v1/auth/verify` | 供 Gateway API / Ingress 调用的前向鉴权端点 |

## 2. 产品领域编排 API

| 领域资源 | 集合/详情路径 | 支持操作与动作端点 |
| :--- | :--- | :--- |
| **Workspace** | `/v1/workspaces[/{name}]` | `GET` 列表/详情（按权限过滤）；`POST` 创建 / `DELETE` 删除（需管理员；永久写端点，见第 3 节 D5） |
| **InstanceType** | `/v1/instancetypes[/{name}]`<br>`/v1/namespaces/{ns}/instancetypes[/{name}]` | `GET` 算力规格、GPU/RDMA 型号与实时节点可调度槽位 |
| **StorageClass** | `/v1/storageclasses[/{name}]`<br>`/v1/namespaces/{ns}/storageclasses[/{name}]` | `GET` 存储目录：`supportedAccessModes`、`defaultAccessMode`、`allowVolumeExpansion`、`volumeBindingMode`/`reclaimPolicy` 与默认类标记；命名空间视图按 Workspace `spec.storagePools` 过滤；**不透传 CSI `parameters`** |
| **Volume**（永久写端点，D5） | `/v1/namespaces/{ns}/volumes` (`?state=active\|trashed\|all`)<br>`/v1/namespaces/{ns}/volumes/{name}` | `POST` 建卷（声明暴露的 RWX 卷确保 `FileServer/default` 单例存在；挂载集合由 fileserver 算子自动发现，网关不再派生）；`DELETE` 软删至回收站（`?purge=true` 物理删除；运行中挂载返回 `409 VOLUME_IN_USE`）；`POST :restore` / `:expand`（需 `allowVolumeExpansion=true`，`Pending` 返回 `409 VOLUME_NOT_BOUND`）；`GET :diagnose`；`POST /volumes:file-session` 签发 WebDAV STS 会话 |
| **DevBox** | `/v1/namespaces/{ns}/devboxes[/{name}]` | `GET` / `POST`（以 `spec.instanceTypeRef` 引用算力规格，由 devbox 算子原生解析；挂载卷 + 伴生 `SSHRoute`）/ `DELETE`（级联清理 `SSHRoute`）；`POST :resize`（由 `kp-apiserver-instancetype` 管理器在 `spec.instanceTypeRef` 与显式 `spec.resources` 之间切换，二者互相清除，不留降配残留）；`POST :stop`/`:start`/`:restart`/`:reset-rootdisk`/`:commit`；`GET :logs`、`POST :exec`、`GET\|POST :diagnose` |
| **DevBox Commits** | `/v1/namespaces/{ns}/devboxes/{name}/commits[/{commit}]` | `GET` 查询指定 DevBox 的提交记录与详情 |
| **ImageBuild** | `/v1/namespaces/{ns}/imagebuilds[/{name}]` | `GET` / `POST` / `DELETE`（无根 BuildKit 构建，支持 `prewarm`）；`GET :logs`、`POST :exec`、`GET\|POST :diagnose` |
| **Model** | `/v1/namespaces/{ns}/models[/{name}]` | `GET` 聚合视图（Artifact + Cache + Export）；`POST /models` 登记 Artifact；`DELETE` 删除 Cache 或 Export；`POST /models/{name}:cache`（触发预热）；`POST /models:export`（禁止引用已回收站卷：`409 VOLUME_TRASHED`） |
| **TrainTask** | `/v1/namespaces/{ns}/traintasks[/{name}]` | `GET` / `POST`（原生写入 `spec.instanceTypeRef` 与 `spec.modelMounts`，由 trainjob 算子解析规格与零拷贝挂载）/ `DELETE`；`POST :stop`；`GET :logs`、`POST :exec`、`GET\|POST :diagnose` |
| **TrainTaskGroup / Benchmark** | `/v1/namespaces/{ns}/traintaskgroups[/{name}]`<br>`/v1/namespaces/{ns}/benchmarks[/{name}]` | `GET` / `POST` / `DELETE`；`GET :logs`、`POST :exec`、`GET\|POST :diagnose`；TrainTaskGroup 详情附带 `trials` 列表 |
| **InferenceService** | `/v1/namespaces/{ns}/inferenceservices[/{name}]` | `GET` / `POST` / `PATCH` / `PUT` / `DELETE`（原生读写主负载 `spec.routing`/`spec.rateLimit`/`spec.loras`/`spec.instanceTypeRef`，不再拆分 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding`；`:rollout` 仍 Patch `spec.rollout`，并在 RL 权重同步时创建或更新伴生 `RolloutChannel`；`modelMounts` 以 `spec.modelRef` 的 ModelArtifact 身份写入，缓存绑定交给 `infersvc` 算子；`PATCH` 将上述字段置 `null` 即清除对应 spec 块）；`POST :scale`/`:suspend`/`:unsuspend`/`:rollout`；`GET :logs`、`POST :exec`、`GET\|POST :diagnose` |
| **Usage** | `/v1/namespaces/{ns}/usage` | `GET` 物理用量汇总（支持 `?from=`、`?to=` RFC3339 与 `?groupBy=workload\|kind\|instanceType`） |

- 工作负载的 `:logs`、`:exec` 与 `:diagnose` 支持 `?pod=`、`?rank=`、`?replica=` 定位底层具体 Pod。
- DevBox 的 SSH 公钥仅随创建请求的 `ssh.authorizedKeys` 传入，网关不维护独立的公钥目录；`kpctl devbox create` 未指定 `--ssh-key` 时自动读取本机 `~/.ssh/id_{ed25519,ecdsa,rsa}.pub`，网关同步合并 `sshgw-identity` 平台公钥以支持 SSH 网关登录。
- DevBox 的 rootDisk 采用嵌套 `rootDisk {size, storageClassName, retentionDaysAfterStop}`，与 devbox CRD 对齐；`size`/`storageClassName` 缺省依次取 `api.devbox.defaultRootDiskSize`/`api.devbox.rootDiskStorageClass`、InstanceType 系统盘与集群默认 StorageClass，`retentionDaysAfterStop` 缺省由 CRD 默认值（15 天）决定。`persistWorkspace` 不再暴露，`/workspace` 持久化由 devbox 控制器默认开启。
- DevBox HTTP 北向仅使用 Gateway API：`access.ports[]` 按 `protocol` 投射 `HTTPRoute`/`GRPCRoute`，由 `api.devbox.http.enabled` 与父 Gateway（`api.devbox.http.parentRef` → `api.gateway.*` → 平台 `gateway.*`）共同决定，URL 协议与端口由 `api.devbox.http.scheme`/`publicHttpsPort` 控制，不再创建 Ingress。读取视图优先消费 DevBox `status.endpoints`（D3 契约）；CR 中缺失的键继续由 `spec.access.ports` 与 SSHRoute/Gateway 实时合成，以兼容尚未发布该字段的旧版 devbox 算子。
- DevBox 不提供 `modelMounts` 与 `preemptible`：模型权重、数据集与共享存储统一通过 `volumes` 挂载已有 PVC（`modelMounts` 仅保留给 `TrainTask` 与 `InferenceService`）；抢占语义尚未在调度侧闭环，暂不在 DevBox 请求中暴露；请求体携带这些已移除字段（`rootDiskSize`、`rootDiskStorageClass`、`persistWorkspace`、`modelMounts`、`preemptible`）会返回 `400` 而不是静默丢弃。

## 3. 弃用标记与写入审计

上表部分领域写端点正在迁移到原生 CRD。迁移的收尾判定是「连续两周零写流量」，因此网关同时让**非零**与**为零**可见：

- **响应头**：命中的写请求返回 `Deprecation: true`（RFC 9745）与 `Warning: 299 - "kubeport: this write path is deprecated; use <替代 CRD>"`（RFC 7234）；配置 `--deprecation-sunset`（或环境变量 `KP_APISERVER_DEPRECATION_SUNSET`，接受 `YYYY-MM-DD` 或 RFC3339，纯日期按 UTC 当日 23:59:59 计）后追加 `Sunset: <HTTP-date>`（RFC 8594）。默认不发送 `Sunset`——它是对调用方的承诺，须在零流量窗口观测结束后再开启。
- **覆盖范围**：`devboxes`、`imagebuilds`、`models`、`traintasks`、`traintaskgroups`、`benchmarks`、`inferenceservices` 的 `POST`/`PATCH`/`PUT`/`DELETE`。`GET`/`HEAD`/`OPTIONS`、只读族（`instancetypes`、`storageclasses`、`usage`）与永久动作（`:exec`、`:logs`、`:diagnose`、`volumes:file-session`）既不标记也不计数——这些能力在 CRUD 写路径下线后继续保留。
- **永久写端点（决策 D5）**：`workspaces` 与 `volumes` 的写入**不弃用**。它们承载暂无原生归宿的护栏（Workspace 的 Namespace/ResourceQuota 编排；PVC 的挂载中保护、RWO 互斥、系统卷保护、FileServer 暴露与回收站），D2=B 冻结了 Admission Webhook，`/v1/k8s/...` 也对二者保持只读，因此它们是瘦网关长期保留的写路径。
- **观测口径**：`GET /metrics` 导出 `kubeport_deprecated_write_requests_total{family,method}`、`kubeport_deprecated_write_last_seen_timestamp_seconds{family}` 与 `kubeport_deprecation_window_start_timestamp_seconds`；每个族从启动起即以 0 导出（未命中时 `method="none"`），让看板呈现「无流量」而不是「无序列」。`GET /v1/deprecations` 返回同一份数据的 JSON 报告（每族替换物、计数、首次/最近命中与 `zeroThisRun`）。
- **持久证据**：两处计数都只覆盖当前进程，重启即归零。两周零流量的持久证据是每条命中写请求输出的结构化日志 `event=deprecated_write`（含 `family`、`method`、`path`、`replacement`、`family_total`），由日志管线留存并审计。

## 4. 可选原生 Kubernetes 白名单透传（`/v1/k8s/...`）

仅当 `--enable-k8s-proxy`（Helm `api.k8sProxy.enabled=true`）时挂载；默认返回结构化 `404`。它面向**无法直连 `kube-apiserver` 的内部平台**，用于直接 SSA 写原生 CRD（方案 C 决策 D1=B），不做任何字段翻译。

- 路径与 kube-apiserver 一致：`/v1/k8s/api/v1/namespaces/{ns}/{resource}[/{name}[/status]]` 与 `/v1/k8s/apis/{group}/{version}/namespaces/{ns}/{resource}...`。
- **白名单**：仅 `apiserver/k8sproxy/rules.go` 中显式登记的资源；`secrets`、`pods`、`nodes`、`namespaces`、RBAC/准入/证书 API 永不暴露。新增 CRD 必须显式归类（可写 / 只读 / 不暴露），由 `test/boundary` 强制审查。
- **命名空间隔离**：命名空间级资源必须显式出现在路径中并通过 `Principal.AllowsNamespace`，不支持跨 Namespace 列表；集群级资源（`Workspace`、`InstanceType`、`ResourcePool`、`ImagePrewarm` 等）仅 `IsClusterAdmin()` 可访问。
- **动词**：只读资源仅 `GET`/`HEAD`（含 `?watch=true`）；可写资源支持 `POST`/`PUT`/`PATCH`/`DELETE`。`status` 子资源只读；`exec`/`logs`/`scale` 等子资源不暴露。
- **审计**：写请求注入 `kubeport.scclabs.dev/created-by=<caller>`（创建时覆盖，更新时仅补缺），随后按字节透传；请求响应原样返回 kube-apiserver 状态码与错误体。
- **Content-Type**：`application/json`、`application/apply-patch+yaml`、`application/merge-patch+json`。JSON Patch 与 strategic merge 不开放。

# 架构与边界

KubePort 生态的核心业务编排、准入策略、默认值与生命周期控制均由 12 个独立自治的 `*.scclabs.dev` Kubernetes Operator 承载（分级与 CRD API 版本见 [`ecosystem.md`](./ecosystem.md)）。**内部平台与外部客户直接对接 `kube-apiserver` 与原生 CRD**；本仓库除通过伞状 Chart 统一锁定 35 个 CRD 契约外，还提供**默认关闭（`api.enabled=false`）、用于产品设计参考与按需排障**的可选无状态管理面 `kp-apiserver`（含内嵌 Web 控制台）与 `kpctl`。

```
内部平台 / 外部客户 ──────────────────────────────┐
kubectl / Helm / GitOps ──────────────────────────┼──▶ kube-apiserver (原生 CRD CRUD & Watch)
                                                  │
                       ┌──────────────────────────┤
产品参考 / Web / kpctl │  kp-apiserver（可选参考） │
  （api.enabled=false） │   ├── /v1 management & ops   │──▶ kube-apiserver (白名单透传)
                       │   ├── /v1 CRD 聚合 (k8sproxy)│──▶ kube-apiserver (零翻译透传)
                       │   └── informer 只读缓存      │──▶ 本地计算 (pkg/domain)
                       └──────────────┬───────────────┘
                                      │  :logs / :exec / volumes:file-session

用户 Grafana ───▶ vmgw（MetricsTenant 原生凭据）───▶ VictoriaMetrics（强制 extra_label=namespace）
```

## 1. 职责划分

| 维度 | `kubeport`（本仓库） | 下游 Operator / 上游平台 |
| --- | --- | --- |
| 认证与授权 | 原生 `workspace` ServiceAccount `TokenReview`、静态 API Key、OIDC JWKS JWT、四档角色、命名空间作用域、K8s Impersonation、Ed25519 STS / JWKS | 消费 JWKS 或直接对接 K8s 原生 RBAC / SA Token |
| CRD 聚合与 OpenAPI 3.1 | 编译期嵌入 `contracts/crds/` 自动生成强类型契约（并支持集群实时 Schema 覆写）；简洁路径 `/v1/[namespaces/{ns}/]{plural}` 与 `/v1/k8s/...` 零翻译透传 | 以 `contracts/crds/` 为唯一契约执行声明式 CRUD |
| 业务编排与默认值 | **不参与**（无编译器、无 SSA 编排、无 Reconciler、无 Lease） | 各算子原生实现实例规格、路由投影、预热、挂载、卷护栏与生命周期 |
| 只读聚合与脱敏目录 | `/v1/capabilities`、`/v1/overview`、脱敏 `StorageClass`、碎片感知 `InstanceType` 槽位、`ResourceUsage` 聚合 | 提供底层 CR / Node / Pod / StorageClass 状态 |
| 无状态 Harbor 镜像与推送令牌代理（可选） | 使用独立非 Admin 平台 System Robot 代理公共目录、租户仓库/制品浏览与删除、配额查询及 `kp-*` 单项目外部 `docker push/pull` Robot 签发/吊销（零 DB、零 K8s `secrets` RBAC） | `workspace` 托管 Harbor Project 生命周期与集群内默认拉取凭据；`imgbuild`/`devbox` 各自持独立推送身份 |
| 跨多级拓扑排障 | 8 跳 `ownerReferences` 图 `:logs`/`:exec`/`:diagnose` | 维护标准 `ownerReferences`、标签与状态条件 |
| 数据面 STS | `volumes:file-session`（唤醒 `FileServer/default` 并签发 WebDAV JWT） | `fileserver` 维护 `FileServer` 生命周期与 RWX PVC 发现 |

## 2. 请求处理链路

1. **认证与作用域**（`apiserver/auth`、`apiserver/namespace_scope.go`）：解析 Bearer API Key、会话令牌或可信 JWKS JWT 得到 `identity.Principal`；校验 `?cluster=`/`X-Kubeport-Cluster` 与 `--cluster-name` 一致；命名空间路由强制 `Principal.AllowsNamespace(ns)` 且目标 `Namespace` 存在；集群级路由仅 `IsClusterAdmin()` 可访问；开启 Impersonation 时为受限租户注入 `Impersonate-User`/`Impersonate-Group`。
2. **白名单零翻译聚合与透传**（`apiserver/k8sproxy` + `contracts/`）：按显式 GVR/动词表转发，校验作用域、`AdminWriteOnly`（`workspace-admin` 可写本空间治理对象，`workspace-member` 仅只读）、`status` 只读与 body 中 `metadata.name`/`metadata.namespace` 一致性；支持 JSON、SSA（`apply-patch+yaml`）、Merge/JSON/Strategic Merge Patch；仅 `POST` 注入 `kubeport.scclabs.dev/created-by`，`PUT`/`PATCH` 保留原创建者。
3. **只读 Informer 缓存 + 纯函数计算核**（`apiserver/cache`、`pkg/domain/compiler`）：只读订阅非敏感核心资源（`Namespace`、`Pod`、`Service`、`PVC`、`Event`、`Node`、`ConfigMap`、`StorageClass`）与已发现的白名单算子资源；`pkg/domain/compiler` 为零 IO 纯函数，仅负责 `InstanceType` 槽位计算、`StorageClass` 脱敏、用量聚合、诊断汇总与 PVC 消费方识别。
4. **8 跳 Owner 拓扑**（`apiserver/cache/ownergraph.go`）：沿 `ownerReferences` 最多展开 8 跳（覆盖 `TrainTask→TrainJob→JobSet→Job→Pod`、`InferenceDeployment→LWS/Deployment→…→Pod`、`DevBox→Pod`、`ImageBuild→Job→Pod`），结合 `kubeport.scclabs.dev/{job,service,role,rank,replica}` 标签定位 Pod 执行排障。

## 3. 包边界（`test/boundary` + `depguard` 强制）

- `pkg/` — 无状态公共库；**严禁**导入 `apiserver/` 或 `cli/`；`pkg/domain/...` 为纯计算包，**严禁**导入 `k8s.io/client-go`、`net/http`、`os/exec`。
- `contracts/` — CRD 快照嵌入与策略表；**严禁**导入 `apiserver/` 或 `cli/`。
- `apiserver/` — 网关；**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`；`reconciler/`、`ssa/`、`deprecation/` 永久不得重建。
- `cli/` — `kpctl` 与 MCP。
- `cmd/` — 两个二进制入口（`kp-apiserver`、`kpctl`）；版本号经 `-ldflags` 注入 `pkg/version`。
- `go.mod` 不依赖任何算子仓库的 Go API 模块。

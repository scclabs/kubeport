# 架构与边界

KubePort 生态的核心业务编排、准入策略、默认值与生命周期控制均由 12 个独立自治的 `*.scclabs.dev` Kubernetes Operator 承载（分级与 CRD API 版本见 [`ecosystem.md`](./ecosystem.md)）。**内部平台与外部客户直接对接 `kube-apiserver` 与原生 CRD**；本仓库除通过伞状 Chart 统一锁定 35 个 CRD 契约与官方 Agent Skill（`skills/kubeport/`）外，还提供**默认关闭（`api.enabled=false`）、用于产品设计参考与按需排障**的可选无状态管理面 `kp-apiserver`（含内嵌 Web 控制台与 `#/docs` OpenAPI 浏览器）。

```
内部平台 / 外部客户 ──────────────────────────────┐
kubectl / kubectl-* / Helm / GitOps ──────────────┼──▶ kube-apiserver (原生 CRD CRUD & Watch)
                                                  │
                       ┌──────────────────────────┤
产品参考 / Web 控制台   │  kp-apiserver（可选参考） │
  （api.enabled=false） │   ├── /v1 management & ops   │──▶ kube-apiserver (作用域与白名单护栏)
                       │   ├── /v1 CRD 聚合 (k8sproxy)│──▶ kube-apiserver (双通道零翻译透传)
                       │   └── informer 二级索引缓存  │──▶ 本地零 IO 纯函数 (pkg/domain)
                       └──────────────┬───────────────┘
                                      │  :logs / :exec / volumes:file-session

用户 Grafana ───▶ vmgw（MetricsTenant 原生凭据）───▶ VictoriaMetrics（强制 extra_label=namespace）
```

## 1. 职责划分

| 维度 | `kubeport`（本仓库） | 下游 Operator / 上游平台 |
| --- | --- | --- |
| 认证与授权 | 原生 `workspace` ServiceAccount `TokenReview`（配合命名空间限定 SA Informer 零 RPC 校验 UID/冻结/到期）、静态 API Key（`kp-apiserver keygen`）、OIDC JWKS JWT、四档角色、系统命名空间黑名单、K8s Impersonation、Ed25519 多密钥轮换 STS / JWKS | 消费 JWKS 或直接对接 K8s 原生 RBAC / SA Token |
| CRD 聚合与 OpenAPI 3.1 | 编译期嵌入 `contracts/crds/` 自动生成强类型契约（后台异步拉取集群 Schema 原子快照覆写）；简洁路径 `/v1/[namespaces/{ns}/]{plural}` 与 `/v1/k8s/...` 零翻译透传 | 以 `contracts/crds/` 为唯一契约执行声明式 CRUD |
| 业务编排与默认值 | **不参与**（无编译器、无 SSA 编排、无 Reconciler、无 Lease） | 各算子原生实现实例规格、路由投影、预热、挂载、卷护栏与生命周期 |
| 只读聚合与脱敏目录 | `/v1/capabilities`、`/v1/overview`（O(1) 二级索引计数）、脱敏 `StorageClass`、基于 `ResourcePool.status.nodeSlots` 的 `InstanceType` 可调度数投影 | `workspace` 算子聚合物理节点资源并投影 `ResourcePool.status` |
| 无状态 Harbor 镜像与推送令牌代理（可选） | 使用独立非 Admin 平台 System Robot 代理公共目录（`singleflight` 防击穿）、租户仓库/制品浏览与删除、配额查询及 `kp-<len>-<project>-*` 无碰撞单项目外部 Robot 签发/吊销 | `workspace` 托管 Harbor Project 生命周期与集群内默认拉取凭据；`imgbuild`/`devbox` 各自持独立推送身份 |
| 跨多级拓扑排障 | 8 跳正向 `ownerUID → children` 二级索引 `:logs`/`:exec`/`:diagnose`（严格校验 Owner UID 与异构 `*.scclabs.dev` 归属隔离） | 维护标准 `ownerReferences`、标签与状态条件 |
| 数据面 STS | `volumes:file-session`（写模式唤醒 `FileServer/default`，只读模式纯 `GET` 零写入，签发 WebDAV JWT） | `fileserver` 维护 `FileServer` 生命周期与 RWX PVC 发现 |

## 2. 请求处理链路

1. **前置限流、认证与作用域**（`apiserver/guard.go`、`apiserver/auth`、`apiserver/namespace_scope.go`）：64 分片锁保护认证前源 IP 速率限制与认证后每调用方令牌桶/并发流配额；解析 Bearer Token 得到 `identity.Principal`；命名空间路由强制 RFC-1123 校验、拒绝系统保留命名空间（`kube-system`、`kubeport-system`、`workspace-accounts`、`workspace-managers` 等）并校验 `Principal.AllowsNamespace(ns)`；集群级路由仅 `IsClusterAdmin()` 放行；开启 Impersonation 时以 `kubeport:{role}:{user}` 身份注入 `kubeport:tenants` 及 `kubeport:ns*:{ns}` 组。
2. **白名单零翻译聚合与透传**（`apiserver/k8sproxy` + `contracts/`）：分离短请求（`unaryClient`）与长连接 Watch（`watchClient`，4 MiB 有界行扫描）传输池；按 HTTP 方法过滤查询参数白名单；仅创建时写入 `kubeport.scclabs.dev/created-by` 并在 `PUT`/`PATCH`/SSA 更新中阻止覆盖或清除；使用零反射单遍 JSON 扫描器剥离 `managedFields` 等冗余元数据。
3. **裁剪版 Informer + O(1) 二级索引 + 纯函数计算核**（`apiserver/cache`、`pkg/domain`）：只读订阅非敏感资源（`Namespace`、裁剪版 `Pod`/`Event`、`PVC`、`StorageClass`、限定命名空间的 `ConfigMap`/`ServiceAccount` 与已安装白名单 CRD，永不订阅 `Node`、`Secret`、`Service`、`CronJob`）；`pkg/domain` 为零 IO 纯函数包，负责 `InstanceType` 槽位投影、`StorageClass` 脱敏、诊断构建与 PVC 消费方识别。
4. **8 跳正向归属图**（`apiserver/cache/ownergraph.go`）：Informer 事件同步维护 `ownerUID → childRef` 正向索引，排障请求以 `O(K_owned)` 正向 BFS 最多展开 8 跳并直接零反射提取精简 `corev1.Pod`。

## 3. 包边界（`test/boundary` + `depguard` 强制，共 10 个核心 Go 包）

- `pkg/wellknown`、`pkg/version`、`pkg/identity`、`pkg/domain` — 无状态基础库与纯函数领域模型；**严禁**导入 `apiserver/`；`pkg/domain` **严禁**导入 `k8s.io/client-go`、`net/http`、`os/exec`。
- `contracts/` — CRD 快照嵌入、读写/动作/模块策略表（`policy.go`）与标准示例；**严禁**导入 `apiserver/`。
- `apiserver/`（含 `api`、`auth`、`cache`、`harbor`、`k8sproxy`、`sts`） — 无状态网关与 chi 路由；**严禁**导入 `sigs.k8s.io/controller-runtime`；已退役的 `cli/`、`cmd/kpctl/`、`reconciler/`、`ssa/`、`deprecation/` 永久禁止重建。
- `cmd/kp-apiserver` — 唯一二进制入口（含 `kp-apiserver keygen` 静态密钥生成子命令）；版本号经 `-ldflags` 注入 `pkg/version`。
- `go.mod` 不依赖任何算子子项目的 Go API 模块。

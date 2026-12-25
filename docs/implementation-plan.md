# KubePort 项目演进与简化实施方案

> **定位与红线约束**：本方案基于对 `scclabs/kubeport` 全量代码库（Go 核心层 ~18,000 LoC / 17 子包、前端控制台 `web/` ~25,700 LoC + `inspector.html` 4,973 LoC、伞状 Helm Chart `charts/kubeport` 12 个 OCI Subchart + 35 个锁定 CRD、官方 Agent Skill `skills/kubeport/`、CI 工作流与 10 份设计/运维文档）的逐行审计制定，严格遵循 [`AGENTS.md`](../AGENTS.md) 的七条不可协商红线（纯无状态、零外部数据库、零业务逻辑、白名单零翻译透传、敏感资源物理隔离、无裸 Pod 路由、Fail-Closed 鉴权与一次写入审计归因）。

---

## 0. 全景诊断摘要

### 0.1 现状资产盘点

| 维度 | 现状规模与依赖 | 核心诊断结论 |
| :--- | :--- | :--- |
| **Go 后端与契约层** | Go 1.26，仅 6 个直接依赖（`chi/v5`、`x/time`、`k8s.io/{api,apimachinery,client-go}`、`sigs.k8s.io/yaml` + `gnostic-models`）；17 个 Go 包；35 个嵌入 CRD + 核心 `PVC` | 外部模块依赖极度克制，但内部存在**用户态 GPU 调度器（全集群 Watch `Node`+`Pod`）、双代计量 OLAP 聚合器、三套 OpenAPI 构建缓存管线、4 层 HTTP 胶水包（27 字段 `Routes` + 15 闭包 `Deps`）**，与“零业务逻辑透传网关”定位存在明显张力 |
| **前端与交互层** | `kp-apiserver` 单二进制同时内嵌**两套独立 SPA**：React 19 控制台 `web/`（25,672 LoC TS + 1,921 LoC CSS）与单文件 `inspector.html`（4,973 LoC，200 KB） | 存在严重双栈重叠、单集群下 100% 不可达的多集群（Fleet）抽象层、8,110 LoC 手写 CRD 表单（已与 `InferenceDeployment` 真实 CRD Schema 发生漂移导致 `422`）、56%+ 死 i18n/fieldLabel 字典以及静默 30s 重复轮询风暴 |
| **伞状 Chart 与 CI** | `charts/kubeport`（聚合 12 个 L1–L4 Operator Subchart + APF 护栏 + 可选 `kp-apiserver` / Impersonation RBAC）；`.github/workflows/{ci,release}.yml` | `.github/workflows/ci.yml` **缺少 `push`/`pull_request` 触发器且未执行 `make verify-crds`**；`ClusterRole` 存在全集群读 `nodes`/`configmaps`/`serviceaccounts` 及无限制 `impersonate` `groups`（可提权 `system:masters`）风险 |
| **性能与安全水位** | 默认 `client-go` `QPS: 50, Burst: 100`；`cache.Store.List` 全量 `DeepCopy` + 排序；`k8sproxy` 64 MiB `io.ReadAll` 反序列化裁剪 | `workspace` SA 认证未缓存 Principal（约 **25 RPS** 即打满上游 50 QPS 限流器）；10 万 Pod 规模下单次 `/instancetypes` 分配 **~400 MB 堆内存**；排查出 **5 项 P0 Critical 与 10 项 P1 High** 权限绕过/安全健壮性缺陷 |

### 0.2 演进核心目标

1. **守红线做减法**：彻底剥离越界的调度/计量计算核、双前端重叠层、多集群死抽象与已退役 `kpctl` 残留，**净削减 35%~45% 维护代码量**，将 Go 包层级从 **17 个压缩至 9 个**。
2. **契约单一真相源**：以 `contracts/policy.go` + `contracts/crds/` 统一驱动路由注册、排障动作、能力发现、OpenAPI 3.1、前端 Schema 表单与 Helm 最小权限 RBAC，消灭 32 处代码/接口/Chart/文档不一致。
3. **万级集群极限规模**：通过 Informer 入库裁剪 + 增量二级索引 + 无锁分片限流 + 流式 JSON Token 裁剪 + 上游连接三池隔离，将单实例能力从 ~25 RPS / 百级 Pod 提升至 **5,000+ RPS、10,000 Namespace / 100,000 Pod / 50,000 CR 下常驻内存 ≤ 350 MiB**。
4. **零信任纵深防御**：闭环修复全部 32 项权限泄露、审计篡改、XSS/CSP 绕过、并发竞态与 DoS 盲区。

---

## 一、增删评估（Feature Addition & Pruning Evaluation）

### 1.1 建议补齐的核心功能（按 ROI 优先级排序）

| 优先级 | 建议补齐能力 | 缺失现状与痛点 | 极简落地方案 | 预估成本与量化 ROI |
| :---: | :--- | :--- | :--- | :--- |
| **1** | **CI PR/Push 自动门禁与 CRD 漂移校验闭环** | `.github/workflows/ci.yml:5-7` 仅配置 `workflow_call` 与 `workflow_dispatch`，**PR 与合入 `main` 均不触发 CI**；且 `helm` Job 已登录 GHCR 却未执行 `docs/development.md:20` 承诺的 `make verify-crds` | 补齐 `push: { branches: [main] }` 与 `pull_request:` 触发器，开启 Go/Bun 缓存，在 `helm` Job 追加 `make verify-crds` 及渲染态 RBAC 安全门禁 | **成本**：0.5 人日<br>**ROI：极高** — 零运行时负担，100% 阻断契约漂移、未格式化代码与越权 RBAC 合入 |
| **2** | **真实就绪探针（`/readyz`）与优雅停机流排空（Graceful Drain）** | `apiserver/routes.go:35-37` 无条件返回 `200 OK`，而首次 Discovery 与 Informer 启动在后台协程异步执行（`apiserver/apiserver.go:433-437`）；滚动发布流量打入未同步实例时触发 `ListFresh` 全集群分页同步拉取雪崩；停机无 `preStop` 排空窗口 | 1. `/readyz` 绑定原子状态位 `ready.Load()`（要求首次 Discovery 完成、核心 Informer `HasSynced` 且 K8s 连通）；<br>2. 收到 `SIGTERM` 时先置 `/readyz` 为 `503`，等待可配摘流延迟（默认 `3s`）再通知活跃 Watch/Logs 流优雅闭合；<br>3. `apiserver.yaml` 补齐 `startupProbe` 与 `terminationGracePeriodSeconds: 30` | **成本**：1 人日<br>**ROI：极高** — 彻底消除发布瞬间的 `kube-apiserver` `LIST` 雪崩与客户端 `502`/断流报错 |
| **3** | **网关自监控 Prometheus `/metrics` 与可选 `ServiceMonitor`** | 网关自身无任何指标暴露：请求吞吐/P99 延迟、`guard.go` 按租户 `429`/活跃流数、`TokenReview` 命中率与耗时、Informer 同步延迟、`keys.yaml` 热加载失败、Harbor 代理错误率完全不可观测 | 基于无第三方重依赖（或轻量 `prometheus/client_golang` / 纯文本 OpenMetrics 直出）在独立管理端口（如 `--metrics-addr=:9090`，避免暴露公网入口）输出核心黄金指标，并在 `charts/kubeport` 提供可选 `api.metrics.serviceMonitor.enabled` | **成本**：1.5 人日<br>**ROI：高** — 与 `agent-native-platform-plan.md` 第 5.2 节失控 Agent 监控告警闭环，线上排障从“盲猜日志”升级为秒级定位 |
| **4** | **预鉴权（Pre-Auth）抗洪泛限流与 `TokenReview` 短效负缓存** | `guard.Middleware`（`apiserver/guard.go:118-138`）仅在认证成功后才限流；攻击者并发发送随机签名的伪造 `workspace-accounts` JWT 或随机 `kid` JWT 可零成本穿透 `guard`，以 >50 RPS 打爆全局 `client-go` 限流器 | 1. 在 `Authenticate` 之前增加源 IP / Token 指纹轻量令牌桶；<br>2. 对 `TokenReview` 明确返回 `Authenticated: false` 的 Token 哈希写入 `3s~5s` 固定容量（环形数组）负缓存；<br>3. 将 JWKS 未知 `kid` 刷新从全局单时间戳节流升级为单飞合并 + 未知 `kid` 负缓存 | **成本**：1 人日<br>**ROI：高** — 阻断未授权流量放大攻击，保护 `kube-apiserver` 控制面稳定性 |
| **5** | **Helm `values.schema.json` 与生产级安全编排原语** | `charts/kubeport` 无 `values.schema.json`（键名拼写错误静默失效）；缺少 `PodDisruptionBudget`、`NetworkPolicy`、`topologySpreadConstraints`，且默认容忍调度至 `control-plane` Master 节点（`values.yaml:224-227`） | 1. 新增 `charts/kubeport/values.schema.json` 在 `helm install/upgrade/lint` 阶段强校验参数类型与互斥约束；<br>2. 移除默认 `control-plane` 容忍，收敛至 `api.{tolerations,nodeSelector,topologySpreadConstraints,pdb,networkPolicy}` | **成本**：1 人日<br>**ROI：高** — 防止配置手误导致安全开关失效，保障多副本网关高可用与控制面物理节点隔离 |
| **6** | **静态密钥生成子命令与 STS 双公钥平滑轮换** | `kpctl` 退役后，`docs/deployment.md:65` 仍指引使用不存在的 `kpctl auth keygen`，运维无官方工具生成 `kp_sk_*` 及其 SHA-256 `keys.yaml`；`sts.Issuer` 仅支持单私钥，轮换 `signingKeySecret` 瞬间全量在途数据面 Token 失效 | 1. 在 `cmd/kp-apiserver` 增加离线子命令 `kp-apiserver keygen`（直接复用已有死函数 `identity.NewKeySecret()` + `HashToken()`，零新增二进制）；<br>2. `--sts-signing-key` 支持主备双 PEM 私钥（主钥签发、`/.well-known/jwks.json` 同时暴露主备公钥），且未配私钥时输出 `WARN` | **成本**：1 人日<br>**ROI：中高** — 补齐运维刚需闭环，实现数据面（`fileserver` WebDAV 等）零停机密钥轮换 |
| **7** | **面向租户的公共资产只读摘要 & 控制台 Watch 增量流 + Schema/YAML 编辑器** | 非 `cluster-admin` 租户在控制台创建工作负载时因无法列举集群级 `ClusterModel`、`ClusterDataset`、`ClusterInferenceFlavor`、`DevBoxTemplate` 导致下拉框全空（`WorkloadCreatePage.tsx:318-329`）；编辑页仅支持裸 JSON 无 YAML 切换；全站靠轮询无 Watch | 1. 新增只读脱敏公共模板/模型/数据集摘要目录（或放行已标记公开的集群目录只读摘要）；<br>2. 将 `inspector.html` 独有的递归 OpenAPI 3.1 Schema 表单提取融入 `web/` 并支持 YAML/JSON 双模编辑（复用后端或轻量 YAML 解析）；<br>3. 列表与详情接入 `/v1/...?watch=true` NDJSON 增量更新替代 30s 全量轮询 | **成本**：3 人日<br>**ROI：中高** — 修复普通租户核心创建断路，同时为砍掉 8,000+ 行手写表单与 `inspector.html` 重叠代码铺平道路 |
| **8** | **深度 OpenAPI Schema 校验的 `verify-skills` 与全量可写 CRD 契约门禁** | `test/boundary/contracts_test.go:577,714` 仅校验 5 个核心 CRD 的 Agent 友好度，且 `verify-skills` 仅检查顶层 `spec.required`，不校验嵌套必填字段、`enum` 与类型 | 在 `contracts_test.go` 对 `skills/kubeport/examples/*.yaml` 执行完整递归 OpenAPI v3 类型/枚举/必填校验，并将 `additionalPrinterColumns` 与必填 `description` 门禁扩展至全部 13 个租户可写资源 | **成本**：1 人日<br>**ROI：中** — 持续倒逼 12 个上游算子提升 CRD 自解释质量，提升 AI Agent 一次提交成功率 |

---

### 1.2 建议移除的冗余功能、历史遗留设计与死代码

#### A. 越界业务投影与架构重叠模块（建议下沉或裁撤）

1. **移除网关内用户态 GPU 装箱调度器与全集群 `GVRNodes` Informer**
   - **涉及路径**：`apiserver/cache/store.go:53,196`（`GVRNodes`）、`charts/kubeport/templates/apiserver.yaml:73`（`ClusterRole` `nodes` 权限）、`apiserver/handlers/instancetypes.go:65-66`、`pkg/domain/compiler/instancetype.go:248-475`（`BuildNodeCapacities`、`sumAllocatedPerNode`、`fitOnNode`、`isNodeReadyAndSchedulable`）。
   - **移除理由**：直接违反 [`AGENTS.md`](../AGENTS.md) 红线 #3（*“敏感资源永不出现在探测或透传中：`secrets`、`nodes`”*）与红线 #1（零跨算子业务投影），且导致每次查询规格目录都要全量深拷贝集群所有 `Pod` 与 `Node`；而上游 `workspace` 算子**已经原生计算并输出 `ResourcePool.status.nodeSlots`**（当前代码在 `instancetype.go:138-154,341-354` 已有完整读取逻辑，仅因 `GVRNodes` 被缓存而沦为死分支）。
2. **下线内存计量双代 OLAP 聚合器（收敛至原生 `ResourceUsageSummary` 透传）**
   - **涉及路径**：`pkg/domain/compiler/usage.go:1-252`、`apiserver/handlers/usage.go:1-70`、`apiserver/api/openapi_domain.go:154-169`。
   - **移除理由**：网关在内存中扫描全量 `ResourceUsage` CR、同时兼容两代 `metering` 历史字段并做浮点小时/金额折算，属于典型的跨代业务逻辑胶水；`metering` `0.8.0` 已原生提供确定性聚合的 `ResourceUsageSummary` CRD（已在 `contracts/policy.go:83` 开放只读透传），前端 `Metering.tsx` 直接读取原生 `ResourceUsageSummary` 即可。
3. **合并双内嵌前端，裁撤 `inspector.html` 中 80% 重复 SPA 模块与 `web/` 多集群（Fleet）死抽象**
   - **涉及路径**：
     - `apiserver/server/inspector.html:1423-1635,1877-2332,4273-4733`（重复实现的 Overview、Domain Resource Browser、Developer Handbook、独立 Auth/Workspace/CommandPalette 状态机，使用 `kp_token`/`kp_theme` 下划线键名与 `web/` 的 `kp.accounts.v1`/`kp.theme` 点号键名完全割裂）；
     - `web/src/api.ts:436-452,492-507,1324-1345,1495-1511,1762-1769`、`web/src/resources/ResourceCreatePage.tsx:78,84-86,196-240,421-493`、`web/src/views/Resources.tsx:136,360-367,709-725,859-867,987-1014`、`web/src/resources/WorkloadCreatePage.tsx:203-211`、`WorkloadFormParts.tsx:464-483`（单集群架构下 `clusters.length === 1` 恒成立，多集群扇出创建与集群筛选列 100% 不可达）。
4. **移除重复的卷诊断别名路由与斜杠动作兼容分支**
   - **涉及路径**：统一收敛卷诊断至契约路由 `GET /v1/namespaces/{ns}/persistentvolumeclaims/{name}:diagnose`（弃用重复挂载的 `/v1/namespaces/{ns}/volumes/{name}:diagnose`，`apiserver/server/server.go:258`、`openapi_domain.go:171`）；收敛排障动作语法至标准 `:logs`/`:exec`/`:diagnose`（清理未文档化的 `/{name}/logs` 斜杠兼容分支 `server.go:518-526`）。

#### B. 已退役 `kpctl` / MCP / 密码登录 / `{workspace}` 路由遗留清理清单

| 类别 | 精确文件与行号 | 残留内容与清理动作 |
| :--- | :--- | :--- |
| **Go 默认值与 401 提示** | `apiserver/apiserver.go:219,475`、`apiserver/handlers/deps.go:75,77`、`apiserver/routes.go:51` | `CLIBinary` 默认回退仍为 `"kpctl"`（与 `main.go:53` 的 `"kubectl"` 分裂），且 `401` 错误提示拼出不存在的 ``run `kubectl auth login` `` / ``run `kpctl auth login` ``；移除 `CLIBinary` 配置项，直接提示提供合法 Bearer SA Token / API Key / OIDC JWT |
| **OpenAPI `x-cli` 扩展** | `apiserver/api/openapi.go:360-362`、`apiserver/api/openapi_domain.go:174-179` | 8 个 Tag 仍输出 `"x-cli": "kpctl ..."`；替换为 `kubectl` 标准命令或直接移除 `x-cli` |
| **死 `{workspace}` 路由兼容** | `apiserver/routes.go:190`、`apiserver/namespace_scope.go:38,41-42`、`apiserver/api/http.go:38,41-42`、`apiserver/api/api.go:51`、`apiserver/handlers/instancetypes.go:41`、`apiserver/handlers/storageclasses.go:43` | `server.go` 从未注册 `{workspace}` 路由参数或 `/workspaces/` 子目录处理器；清理死分支与 `X-Kubeport-Workspace` / `?workspace=` 历史别名，以及 `/api/*` 墓碑路由（`server.go:315-319`） |
| **Web 与 Inspector 界面文案** | `web/src/views/Settings.tsx:1334-1361`、`web/src/views/Resources.tsx:417`、`web/src/resources/ResourceDetailPage.tsx:327,699`、`web/src/i18n.tsx:843,866-869`、`apiserver/server/inspector.html:1619,2889,3108-3330,4630,4714` | 仍在复制 `kpctl get ... -w`、`kpctl auth login`、`KP_AGENT=1 kpctl mcp serve` 及不存在的 `SSHKey` CRD；全部切换为原生 `kubectl -n <ns> get/describe/apply` 与 `kubectl-*` 插件指引 |
| **构建与仓库元数据** | `.gitignore:6-8,16,45`、`charts/kubeport/Chart.yaml:28`、`pkg/{wellknown,version,identity}/*.go` 注释 | 清理 `/kp-hub`、`/kp-all-in-one`、`/kpctl`、`.kubeport/`、`keywords: - mcp` 及残留 `kpctl` 包注释 |

#### C. Go 核心层死代码与重复实现清单

| 文件与行号 | 符号 / 结构 | 审计发现与处置 |
| :--- | :--- | :--- |
| `apiserver/cache/store.go:50,193` | `GVRServices` Informer | **全集群 Watch 并缓存所有 `core/v1 Service`，全仓零读取**；立即移除，释放 Watch 连接与常驻内存 |
| `apiserver/cache/store.go:62` | `GVRCronJobs` | 已定义并在注释中声明，但从未加入 `SyncInformers` 或 `collectOwnerIndex`；删除死常量 |
| `apiserver/cache/store.go:82,635` | `PlatformConfig.DefaultSharedSize` | 从 ConfigMap YAML 解析后从未被任何接口读取；删除字段 |
| `apiserver/handlers/deps.go:50`、`apiserver.go:361-367` | `Deps.DynamicFor` | 注入了闭包但 `handlers/` 内零调用（反而 `volumes.go:123` 错误绕过它直接用了 `Cache.Dynamic()`） |
| `apiserver/apiserver.go:49`、`Makefile:46`、`Dockerfile:32` | `apiserver.Version` | 与 `pkg/version.Version` 重复注入；统一收敛至 `pkg/version.Version` |
| `apiserver/routes.go:227` | `writeJSON(w, _ int, v)` | **静默丢弃第二个 HTTP 状态码参数 `_ int`**，永远写 `200 OK`；直接调用 `api.WriteJSON` |
| `apiserver/apiserver.go:459,462` | `(*Server).Close()`, `(*Server).STS()` | `Close()` 恒返回 `nil`，`STS()` 零调用；移除冗余导出方法 |
| `pkg/domain/compiler/instancetype.go:42,51,107,128-135,284,604` | `Toleration`, `Taints`, `ComputeSchedulableCount`, `ProjectInstanceTypeView` | 每次请求从 `unstructured` 解析 `Toleration` 与 `Taints` 切片却在计算中**零使用**；后两个导出函数仅测试调用 |
| `pkg/wellknown/wellknown.go:34,38,48,49,64,70,90` | `VolumeStateActive`, `VolumeRoleData`, `LabelWorkspaceLegacy`, `FileServerConfigCM`, `SanitizeName`, `CloneStringMap` | 全仓零生产调用（而 `LabelWorkspaceName` 在 `auth/workspace.go:53` 被私有重复定义） |
| `apiserver/api/api.go:62,63,101` & `openapi.go:98,112` | `CodeVolumeInUse`, `CodeIdempotencyConflict`, `TooManyRequests`, `api.Handler`, `api.BuildFiltered` | 全仓零生产调用；直接移除 |
| `apiserver/guard.go:303` | `strings.HasPrefix(path, "/v1/iam:")` | 已删除的旧 IAM 路由前缀判断；删除死分支 |
| `apiserver/namespace_scope.go:35` vs `apiserver/api/http.go:35` | `resolveRequestedNamespace` vs `api.ResolveRequestedNamespace` | 完全重复的函数实现；`guard.go:351` `auditWriter` 与 `server.go:388` `statusWriter` 亦逐字节重复并双层嵌套包装；`stream.go:158` 与 `k8sproxy/proxy.go:528` 重复定义 32 KiB `sync.Pool`；`firstNonEmpty` 跨包重复 4 次 |

#### D. 前端 `web/` 死代码与静态体积膨胀清单

| 文件与行号 | 死代码详情 | 削减收益 |
| :--- | :--- | :--- |
| `web/src/features.ts:1-129`、`web/test/features.test.ts` | 门控 `rljobs`、`sandboxclaims`、`sandboxpools`、`sandboxes` 4 个早已移除的实验资源，且 `Settings.tsx` 已无开关入口 | 删除整个模块及单测（216 LoC） |
| `web/src/resources/ResourcePanels.tsx:100-172` | `LadderPanel`（面向已删除的 `BenchmarkSuite` CRD），全仓 0 引用 | 删除死组件（73 LoC） |
| `web/src/components/ui/{separator,switch,table}.tsx` | 3 个 UI 基础组件全仓 0 导入 | 删除 3 个死文件 |
| `web/src/resources/definitions.ts:172-181,213,218-220,1656-1668` | 未使用的 `ActionModalKind`/`ActionDef`/`hasSandboxDebug`/`extraSpecDefaults`，以及针对废弃旧版 `TrainTask.spec.checkpoint.{volume,path,intervalSeconds}` 的 `buildCheckpointSpec` | 清理废弃类型与失真单测 |
| `web/src/App.tsx:222,568-572`、`viewprops.ts:41,43` | `const [, setStatusText] = useState("")`（子视图每次切换/筛选都写入该丢弃状态并触发根 `App` 重渲染）与空函数 `openTerminal` | 消除无意义全局重渲染 |
| `web/src/oidc.ts:212-231`、`web/src/api.ts`（11 个未使用导出） | 重复的 `verifyToken`、从未监听的 `UNAUTHORIZED_EVENT`、从未派发的 `API_KEY_EVENT`、`actKind`、`execSandbox`、`newIdempotencyKey` 等 | 清理 ~280 LoC 死接口 |
| `web/src/i18n.tsx`、`fieldLabels.ts`、`icons.tsx` | `i18n.tsx` 535 个键中 **301 个死键（56.3%）**（含 `pricing.*`、`users.*` 密码库、`rljobs`/`sandboxes`）；`fieldLabels.ts` **326 个死键（~60%）**；`icons.tsx` **36 个废弃资源分支与 8 个孤立 SVG 组件** | 直接缩减首包字典与图标体积 **~65 KB** |
| `web/package.json:13-22`、`web/vite.config.ts:31` | `@tailwindcss/vite` 与 `tailwindcss` 误置入运行时 `dependencies`；`vite.config.ts:31` 分包路径写错为 `/src/resources/fieldLabels`（实际在 `/src/fieldLabels.ts`）导致 `schema` chunk 拆分失效 | 修正依赖分类与 Rollup 分包规则 |

---

## 二、解耦与简化实施方案（Decoupling, Compression & Consistency Alignment）

### 2.1 剥离外部子项目耦合的具体改造路径

当前 `go.mod` 虽然做到了对 12 个算子仓库的**零 Go Module 依赖**，但在 `apiserver/`、`pkg/domain/compiler/` 与 `charts/kubeport/` 中通过 `unstructured` 字段路径、ConfigMap 内部 YAML 结构与命名约定形成了**深层隐式耦合**。按以下 5 条路径彻底解耦：

1. **剥离 `workspace` 私有配置文件与节点调度实现耦合**
   - **现状耦合**：`apiserver/cache/store.go:559-641,830-845` 直接解析 `workspace` 算子私有的 `ConfigMap/workspace-platform` `data["config.yaml"]` 内部字段（甚至用 `strings.Contains(raw, "trashRetention")` 嗅探 `voltrash` 能力！）；`pkg/domain/compiler/instancetype.go` 复刻了 `workspace` v0.10+ 的 `ResourcePool` 硬件族匹配与节点装箱逻辑。
   - **解耦路径**：
     - 停止解析 `workspace-platform` 私有 `config.yaml`：`voltrash` 能力仅以 `trashedvolumes.voltrash.scclabs.dev` CRD 是否安装（或显式 `--enable-voltrash`）为准；默认存储类/仓库优先取 `kp-apiserver` 自身启动参数与标准 K8s `storageclass.kubernetes.io/is-default-class` 注解。
     - 删除 `BuildNodeCapacities` 与 `GVRNodes` Watch：规格可用槽位只读取 `ResourcePool.status.nodeSlots`（或未来 `Workspace.status` 空间级目录摘要）。
2. **剥离 `FindVolumeConsumers` 对三大算子私有 Spec 路径的硬编码（`pkg/domain/compiler/volume.go:59-176`）**
   - **现状耦合**：逐一硬编码解析 `DevBox.status.rootDiskPVC` / `spec.volumes`、`TrainTask.spec.publicData.claimName` / `spec.sharedStorage`、`InferenceDeployment.spec.modelSource.pvc.claimName`（一旦算子升级字段或新增如 `ModelSyncJob`/`ImageBuild` 挂载 PVC 即漏检）。
   - **解耦路径**：改为**纯 Kubernetes 原生拓扑反查**——仅扫描当前命名空间内活跃 `Pod` 的 `spec.volumes[].persistentVolumeClaim.claimName`，再沿 `ownergraph` 的 `ownerReferences` 向上归因至顶层工作负载 `(Kind, Name)`。零算子私有字段耦合，且自动兼容现在与未来的全部 12+ 算子！
3. **将排障动作、模块探测、概览计数与 RBAC 100% 收敛至 `contracts/policy.go` 单一真相源**
   - **现状分裂（含线上架构 Bug）**：`contracts/policy.go:46` 为资源声明了 `Actions: []string{"diagnose", "logs", "exec"}`，`openapi_crds.go:237` 也据此自动生成了 OpenAPI 路径，**但 `apiserver/server/server.go:63-66,229-235`、`apiserver/http_table.go:58-61` 与 `apiserver/handlers/workloads.go:30-35` 却硬编码了 4 个资源的静态字典**（给任何第 5 个 CRD 配置 `Actions` 都会在 OpenAPI 暴露出运行时 `404/400` 的坏死接口！）；此外 `store.go:863-945`（`featureRules`/`moduleRules`）、`openapi_crds.go:25-80`（`crdFeatureBySubchart`）与 `queries.go:31-40`（`domainCountGVRs`）各自维护了一份算子映射表。
   - **解耦路径**：在 `contracts.ResourcePolicy` 中扩展声明式元数据字段（`Subchart`、`Category`、`CountInOverview`），路由层通过统一的泛型 `handleResourceAction(policy)` 自动挂载所有带 `Actions` 的资源；同时由 `go generate` / `hack/sync-skills` 从 `contracts/policy.go` 自动生成 Helm `apiserver-rbac.yaml`（精确到每个 `apiGroup` 的资源列表，彻底消除 `values.yaml:91-159` 手工维护的笛卡尔积 `writeAPIGroups × writeResources`）。
4. **收拢全部元数据常量至 `pkg/wellknown` 并将 `contracts/examples.go` 声明式化**
   - **现状耦合**：`apiserver/auth/workspace.go:49-57`、`apiserver/cache/ownergraph.go:370-427`、`apiserver/harbor/client.go:38-55` 散落了 20+ 个硬编码 `*.scclabs.dev/*`、`kueue.x-k8s.io/*`、`jobset.sigs.k8s.io/*` 字符串字面量，绕过了 `test/boundary/metadata_contract_test.go`；`contracts/examples.go` 用 635 行 Go 代码硬编码了 35 个 CRD 的示例 YAML/Map。
   - **解耦路径**：将所有外部契约标签/注解统一集中至 `pkg/wellknown/wellknown.go`（升级 `TestMetadataKeysLiveInWellknown` 正则扫描全仓 `.scclabs.dev/` 字面量）；将 `contracts/examples.go` 替换为 `contracts/examples/*.yaml` 嵌入式静态文件，与 `skills/kubeport/examples/` 同源校验。
5. **解除 Helm 伞状 Chart 跨组件硬编码**
   - 在 `charts/kubeport/templates/_helpers.tpl` 统一定义 `kubeport.workspaceAccountsNamespace`，同时渲染 `apiserver.yaml` 与 `apf.yaml`（消除修改 `api.workspaceIdentity.accountsNamespace` 后 APF 限流脱靶的隐患）；
   - `apiserver.yaml:46-49` 的 `fileservers` `patch` 权限增加 `{{- if .Values.fileserver.enabled }}` 条件守卫（或随 `fileserver` 迁移至纯 External Auth 后彻底移除网关写心跳动作）；
   - 将 L0 组件推荐版本号收敛至单一元数据清单（供 `NOTES.txt` 与文档校验脚本共用，消除 4 处手工同步遗漏 `loop-csi` 的问题）。

---

### 2.2 压缩架构层级与极简模块边界重构

#### 现状包拓扑痛点（17 个 Go 包）
为规避循环依赖，当前 HTTP 网关层被横向切碎为 4 个包：`apiserver`、`apiserver/server`、`apiserver/handlers`、`apiserver/api`，被迫引入 27 字段的 `server.Routes`（`server/server.go:43`）、`http_table.go` 装配表、15 回调闭包的 `handlers.Deps`（`handlers/deps.go:37` + `apiserver.go:343-391`）、三处重复的 `caller()` 鉴权函数以及双层嵌套的 `statusWriter` + `auditWriter`。

#### 目标极简包拓扑（17 包 → 9 包）

```mermaid
flowchart TB
  CMD["cmd/kp-apiserver<br/>CLI 参数解析 · keygen 子命令 · 信号生命周期"]
  WEB["web (go:embed)<br/>单一 React 19 SPA（含 Schema Explorer /docs 视图）"]

  subgraph Gateway["apiserver 层（无循环依赖 · 单层直连）"]
    API["apiserver<br/>（合并原 apiserver + server + handlers + api）<br/>chi 路由器 · 安全头/CSP · 分片 Guard 限流审计<br/>探针/Overview/Capabilities/目录/排障/OpenAPI 3.1"]
    AUTH["apiserver/auth<br/>API Key + 缓存化 Workspace SA + Fail-Closed JWKS + Impersonate"]
    STS["apiserver/sts<br/>主备双钥 Ed25519 STS 签发与 JWKS"]
    CACHE["apiserver/cache<br/>裁剪型只读 Informer · O(1) 命名空间/Owner 增量索引"]
    PROXY["apiserver/k8sproxy<br/>白名单规则 · 流式 JSON Token 裁剪 · 审计不可变守卫"]
    HARBOR["apiserver/harbor（可选启用）<br/>单飞缓存公共目录 · 防碰撞项目级 Robot 代理"]
  end

  subgraph Core["基础契约与纯函数层（零 apiserver 依赖）"]
    CONTRACTS["contracts<br/>crds/*.yaml + examples/*.yaml + policy.go 单一真相源"]
    CATALOG["pkg/catalog<br/>（合并精简原 pkg/domain/{v1,compiler} + pkg/kinds）<br/>零 IO 纯函数：ResourcePool 槽位读取 · StorageClass 脱敏 · 诊断聚合"]
    IDENTITY["pkg/identity<br/>四档角色 · 系统命名空间黑名单 · SHA-256 Key 存储"]
    WELLKNOWN["pkg/wellknown<br/>（合并原 pkg/version + 全仓契约标签/注解常量）"]
  end

  CMD --> API
  API --> WEB
  API --> AUTH & STS & CACHE & PROXY & HARBOR
  API & CACHE & PROXY --> CONTRACTS & CATALOG & IDENTITY & WELLKNOWN
  AUTH --> IDENTITY & WELLKNOWN & CACHE
  CATALOG --> CONTRACTS & WELLKNOWN
```

**分层红线升级（同步加固 `.golangci.yml` `depguard` 与 `test/boundary`）**：
1. `contracts/`、`pkg/*` 严禁导入 `apiserver/**`；
2. `pkg/catalog` 严禁导入 `k8s.io/client-go`、`net/http`、`os/exec`（保持 100% 零 IO 纯函数可测性）；
3. `test/boundary/boundary_test.go` 升级为对 **`helm template --set api.enabled=true --set api.impersonation.enabled=true` 渲染后完整 YAML** 进行 AST 解析校验，显式禁止 `secrets`、`nodes`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`、集群级 `configmaps`/`serviceaccounts` 以及无约束的 `groups` `impersonate`。

---

### 2.3 代码实现、接口设计、Helm Chart 与文档不一致全量修正表（共 28 项）

| # | 维度 | 代码 / 配置现状 A | 接口 / 文档 / 前端描述 B | 权威修正方案 |
| :-: | :--- | :--- | :--- | :--- |
| 1 | **鉴权 / JWT** | `apiserver/auth/jwt.go:240` + `pkg/identity/identity.go:73,501`：JWT 省略 `role` 时 `ParseRole("")` 返回空，`EffectiveRole()` **静默赋予可写 `workspace-member`**；`aud` 默认为空不校验 | `docs/console.md:7` 与 `docs/agent-native-platform-plan.md:271` 声称已实现 `role` + `aud` fail-closed 校验，防止留空退化为 `workspace-member` 提权 | 委派 JWT（携带 `namespaces` claim）强制要求显式合法 `role` 与非空 `--trusted-jwt-audience`；OIDC 组映射模式未显式映射角色时可配置默认只读 `workspace-viewer` |
| 2 | **前端 / 会话** | `web/src/App.tsx:373` 在 `/v1/whoami` 成功后调用 `upsertAccount` 将 `#/auth/callback` 临时 Token **写入持久化 `localStorage["kp.savedAccounts"]`**；`lockedNamespace` 与 `returnUrl` 从未消费 | `web/src/auth.ts:125` 注释、`docs/agent-native-platform-plan.md:273` 声明跳链 Token 严格隔离在 `sessionStorage` 绝不落盘 `localStorage`；而 `docs/console.md:62` 又写成“仅存于 `localStorage`” | 当 `currentAccount()?.ephemeral === true` 时禁止 `App.tsx` 调用 `upsertAccount` 落盘 `localStorage`；启用 `lockedNamespace` 锁定空间选择器；更新 `docs/console.md` 准确描述双存储语义 |
| 3 | **前端 / CRD** | `web/src/resources/WorkloadCreatePage.tsx:186,816,1692` 为 `InferenceDeployment.spec.scheduling.capacityPolicy` 提交 `"Spot"` | `contracts/crds/inference/inferencedeployments.inference.scclabs.dev.yaml` 定义 `enum: ["Guaranteed", "Preemptible"]`（提交 `"Spot"` 直接触发 K8s `422` 拒绝！） | 修正 `InferenceDeployment` 枚举值为 `"Preemptible"`（同步修复 `mlPrefs.ts:353,519` 克隆提取） |
| 4 | **前端 / CRD** | `WorkloadCreatePage.tsx:318,389,814` 从 `InstanceType` 填充推理规格却提交无 `apiGroup`/`kind` 的 `flavorRef: { name }` | `inferencedeployments` CRD 规定省略 `apiGroup`/`kind` 时默认指向 `ClusterInferenceFlavor` 而非 `InstanceType` | 选择 `InstanceType` 时显式填充 `flavorRef: { apiGroup: "workspace.scclabs.dev", kind: "InstanceType", name }`，并支持选择 `ClusterInferenceFlavor` |
| 5 | **前端 / CRD** | `web/src/mlPrefs.ts:261-263,403` 读取 `TrainTask.spec.queueName` 与 `InferenceDeployment.status.{endpoint,url}`；`definitions.ts:1656` 构造 `checkpoint.{volume,path,intervalSeconds}` | 真实 `TrainTask` 队列在 `metadata.labels["kueue.x-k8s.io/queue-name"]`，`checkpoint` 仅有 `{dir, preStopCommand}`；`InferenceDeployment.status` 仅为 `eppServiceEndpoint` | 对齐真实锁定 CRD 字段并更新 `web/test/definitions.test.ts` |
| 6 | **前端 / 单例** | `web/src/resources/definitions.ts:1199` 允许管理员以任意名称创建 `FileServer`；`definitions.ts:1728` 允许 `WorkspaceTemplate` 名称含连续点号 `a..b` | `apiserver/handlers/volumes.go:108` 硬编码只唤醒 `FileServer/default`；`WorkspaceTemplate` CRD CEL 禁止 `..` | 为 `fileservers` 增加 `singletonName: "default"`，在 `validateName` 中拦截 `..` |
| 7 | **API / 概览** | `apiserver/queries.go:36` 在 `GET /v1/namespaces/{ns}/overview` 中将 `workloads.models` 映射为集群级 `GVRClusterModels`（`clusterWide: true`） | `docs/api.md:25` 与 OpenAPI `NamespaceOverviewResponse` 定义为**目标命名空间内**的工作负载计数 | 命名空间概览统计本空间 `models.modeldock.scclabs.dev` 与 `datasets.datadock.scclabs.dev`，消除跨租户集群资产数泄露 |
| 8 | **API / 目录** | `apiserver/handlers/instancetypes.go:39-48` 与 `storageclasses.go:40-52` 在 `/v1/instancetypes` 与 `/v1/storageclasses` 上对所有非 `cluster-admin` 返回 `403`（忽略 `?namespace=`） | `docs/api.md:26,28` 标注作用域为 `管理员 / 命名空间` 且声称按 `Workspace.spec.storagePools` 过滤 | 支持非管理员传入 `?namespace=`/`X-Kubeport-Namespace` 时自动重定向/复用命名空间裁剪逻辑，或更新 `docs/api.md` 明确集群路径仅限 `cluster-admin` |
| 9 | **API / Harbor 状态码** | `apiserver/handlers/images.go:343-349` 在 Harbor 未配置时返回 **`503 Service Unavailable`**（与 `docs/api.md:33` 一致） | `apiserver/api/openapi.go:403-431` 与 `inspector.html:2316,2847,4695` 声明所有未启用模块统一返回 **`501 Not Implemented`** | 修正 `openapi.go` 对 `"Images"` Tag 声明 `503`（或全网关统一 `CAPABILITY_DISABLED` 状态码）并同步 `inspector.html` |
| 10 | **API / OpenAPI `servers`** | `apiserver/api/openapi.go:379` 将 OpenAPI `servers` 硬编码为 `[{"url": "/"}]`，从未使用 `--external-url` | `docs/deployment.md:112,169` 声称 `api.externalURL` / `--external-url` 会写入 OpenAPI `servers` 与 STS `iss` | 当 `--external-url` 非空时将其写入 OpenAPI 根文档 `servers` 数组首项 |
| 11 | **API / `:exec` 参数** | `apiserver/exec.go:40,70-74` 与前端 `InspectDrawer.tsx:793` 支持并发送 `timeoutSeconds` | `apiserver/api/openapi.go:315-326`（`ExecRequest` Schema）与 `docs/api.md:50` 均遗漏 `timeoutSeconds` | 在 `ExecRequest` OpenAPI Schema 与 `docs/api.md` 中补齐 `timeoutSeconds`（含默认 60s 与最大上限说明） |
| 12 | **API / 探测计数** | `apiserver/cache/store.go:880-909`（`moduleRules`）实际探测并返回 **12 个算子 + 6 个生态模块**（含 `harbor`）共 18 项 | `docs/api.md:23` 写成 `12 个算子模块与 5 个生态调度/网关模块` | 更新 `docs/api.md:23` 为 6 个生态/集成模块（`harbor`、`kueue`、`trainer`、`jobset`、`lws`、`gateway`） |
| 13 | **API / 公开鉴权** | `apiserver/routes.go:40`（`/v1/version`）与 `discovery.go:175`（`/v1/openapi.json?installed=true`）未做任何鉴权，而 `guard.go:336` 却把 `/v1/version` 列在受限 Key 白名单中 | `docs/api.md:13-14` 标注为“公开”，但 `?installed=true` 暴露了与受鉴权保护的 `/v1/capabilities` 等价的集群已装算子指纹 | `/v1/openapi.json` 匿名访问仅返回编译期静态 Schema，带 `?installed=true` 或实时集群 Schema 覆写需通过 `s.caller` 鉴权 |
| 14 | **API / JWKS 与 PVC 路由** | `server.go:182` 挂载了 `/v1/.well-known/jwks.json`；`server.go:278` 挂载了 `/v1/namespaces/{ns}/persistentvolumeclaims/{name}:diagnose` | `docs/api.md:15,51` 与 `openapi.go:130` 遗漏了 `/v1/.well-known/jwks.json`，`docs/api.md:51` 遗漏了 `/persistentvolumeclaims/{name}:diagnose` | 在 `docs/api.md` 与 OpenAPI 中补齐规范路径说明，废弃 `/volumes/{name}:diagnose` 重复路由 |
| 15 | **Discovery 注释** | `apiserver/discovery.go:169` 调用 `s.syncLiveCRDSchemas(disc)` 拉取 `/openapi/v3/apis/...` | 同一文件 `apiserver/discovery.go:95-97` 函数注释写着 *"It never fetches OpenAPI v3 schemas"* | 修正失真注释并将 OpenAPI 刷新移出请求同步热路径 |
| 16 | **Helm RBAC / PVC Status** | `k8sproxy` 与 OpenAPI 暴露 `GET /v1/namespaces/{ns}/persistentvolumeclaims/{name}/status`，`tenant-rbac.yaml:77` 亦授权，但 **`charts/kubeport/templates/apiserver.yaml:64-88` 遗漏 `persistentvolumeclaims/status`** | `docs/api.md:55` 承诺所有白名单资源支持 `/status` 只读查询 | 在 `apiserver.yaml` 核心只读规则中补齐 `persistentvolumeclaims/status`（否则默认不开启 Impersonation 时必报 `403`） |
| 17 | **Helm RBAC / SSHReferenceGrant** | `contracts/crds/sshgw/sshreferencegrants.sshgw.scclabs.dev.yaml` 为 `subresources: {}`（无 `status` 子资源），OpenAPI 亦未生成 `/status` | `tenant-rbac.yaml:105`、`tenant-rbac-view.yaml:85` 与 `test/boundary/contracts_test.go:404,558` 却授予并强制要求 `sshreferencegrants/status` | 让 `contracts_test.go` 按 CRD `HasStatus` 精确校验子资源 RBAC，移除幽灵 `sshreferencegrants/status` |
| 18 | **文档 / Workspace 示例** | `contracts/crds/workspace/workspaces.workspace.scclabs.dev.yaml`（`0.27.0`）使用 `spec.compute.{reserved.quotas, ondemand, spot}` | `docs/security.md:88-96` 开户模板仍使用早已废弃删除的 `spec.compute.guarantees` / `guaranteedGPUs`（`kubectl apply` 直接报错） | 更新 `docs/security.md` 示例对齐 `workspace 0.27.0` 真实 Schema |
| 19 | **文档 / Impersonation RBAC** | `apiserver/auth/impersonate.go:42-46` 将 `workspace-viewer` 与 `Hold` 冻结态用户映射到组 `kubeport:ns-view:<ns>` | `docs/security.md:117-122` 仅给出了 `namespace-member` 与 `namespace-admin` 两条 `RoleBinding`，遗漏 `kubeport:namespace-viewer` | 在 `docs/security.md` 补齐 `kubeport:namespace-viewer` 绑定命令，防止只读与 `Hold` 用户全部 `403` |
| 20 | **文档 / `kpctl` 退役残留** | `cmd/kpctl/` 与 `cli/` 已彻底移除，`test/boundary` 严禁重建 | `docs/architecture.md:3,10,44-45`、`docs/deployment.md:61,65-66,171`、`docs/api.md:3`、`docs/security.md:29` 仍多处描述 `kpctl`、`cli/`、`kpctl auth keygen` | 全量清理上述文档中的 `kpctl`/`cli`/MCP 残留，替换为 `kubectl` / `kp-apiserver keygen` |
| 21 | **文档 / 目录树与密码登录** | `apiserver/login.go` 与 `apiserver/users.go` 已删除，`pkg/identity` 为四档角色且无密码哈希；新增了 `apiserver/harbor/` | `docs/development.md:39,45,60` 仍列出 `login.go / users.go`、“三档角色与密码哈希”；`docs/security.md:10` 仍写“密码登录审计” | 更新 `docs/development.md` 目录树与 `docs/security.md` 审计事件列表 |
| 22 | **文档 / Helm 参数表** | `charts/kubeport/values.yaml:18-32,222-227` 定义了 `apf.*`（8 个参数）及 `podAnnotations`/`nodeSelector`/`tolerations`；`main.go:40` 定义了 `--kubeconfig` 与 `KP_*` 环境变量 | `docs/deployment.md:99-177` 第 6、7 节完全遗漏 `apf.*`、调度参数、`--kubeconfig` 与环境变量映射规则 | 补齐 `docs/deployment.md` 参数表 |
| 23 | **文档 / L0 版本清单** | `README.md:104-108`、`docs/ecosystem.md:66-70`、`docs/deployment.md:12-32` 列出 5 个 L0 组件（含 `loop-csi 0.2.2`） | `charts/kubeport/templates/NOTES.txt:3-18` 仅列出 4 个 L0 组件，遗漏 `loop-csi` | 在 `NOTES.txt` 补齐可选 `loop-csi` 指引并与文档保持单一版本源 |
| 24 | **Agent Skill / 恢复示例** | `skills/kubeport/examples/trashedvolumes.yaml`（由 `contracts/examples.go:322` 生成）为 `restore: false` 的完整创建清单 | `skills/kubeport/SKILL.md:89` 称之为 `"TrashedVolume restore spec"`（租户从不创建 `TrashedVolume`，而是 `patch` `spec.restore: true` 或 `kubectl voltrash restore`） | `SKILL.md` 与示例改为 `kubectl patch trashedvolume <name> --type=merge -p '{"spec":{"restore":true}}'` 或 `kubectl voltrash restore` |
| 25 | **Agent Skill / 容量与 Kueue** | `InstanceType` CRD 无 `status` 子资源（不含可用槽位）；部分 Kueue `Workload` 通过 `ownerReferences` 关联无 `job-uid` 标签 | `SKILL.md:22,26,39` 指引 Agent 用 `kubectl get instancetypes` 查可用容量、用 `-l kueue.x-k8s.io/job-uid` 过滤队列负载 | 修正 `SKILL.md`：容量检查结合 `localqueues`/`clusterqueues`/`resourcequota`，Kueue 排障改用不漏检的 `kubectl get workloads.kueue.x-k8s.io` |
| 26 | **前端 Wire DTO 漂移** | 后端 `/v1/version`、`/v1/whoami`、`:diagnose`、`/instancetypes`、`/usage` 返回精简字段（见 `routes.go:40,126`、`pkg/domain/v1/types.go`） | `web/src/api.ts:258,294,347,537,609` 声明了后端永不返回的 `issuer`/`groups`/`reclaimableStartable`/`quotaRemainingGPUs`/`currency`，导致 `WorkloadCreatePage.tsx:583` 超配额与碎片提示分支永远无法触发 | 清理前端虚构 DTO 字段与永远不可达的 UI 分支，严格对齐 OpenAPI 3.1 Schema |
| 27 | **Inspector 多空间总览** | `apiserver/routes.go:151-155` 拒绝非超管不带 `?namespace=` 访问 `GET /v1/overview`（`403`） | `inspector.html:2212,2243` 当非超管拥有 ≥2 个授权命名空间时不传 `namespace` 直接请求 `/v1/overview`，触发 `403` 报错页 | 默认选中首个授权命名空间请求 `/v1/namespaces/{ns}/overview`（或随 `inspector.html` 合并直接消除） |
| 28 | **CI 发布时间戳** | `.github/workflows/release.yml:56` 使用 `${{ github.event.head_commit.timestamp }}` | 手动 `workflow_dispatch` 或轻量 Tag 触发时 `head_commit` 为空，导致 `/v1/version` 的 `buildDate` 为空字符串 | 统一使用 `date -u +%Y-%m-%dT%H:%M:%SZ` 或 `git show -s --format=%cI HEAD` |

---

## 三、极限性能与规模设计（Extreme Performance & Scale Engineering）

### 3.1 万级规模基准下的 7 大根本瓶颈定位

以大规模共享算力集群 **10,000 Namespaces、100,000 Pods、50,000 算子 CRs、1,000 并发长连接流（Watch/Logs）、容器内存上限 `512Mi`** 为基准，当前架构存在以下致命瓶颈：

1. **【吞吐硬上限 ~25 RPS】`workspace` SA 认证热路径每次穿透发起 2 次同步 K8s `GET`（`apiserver/auth/workspace.go:223-246,377`、`apiserver/apiserver.go:234`）**
   - `reviewTokenHash` 虽缓存了 5 秒 `TokenReview`，但 `verifyUncoalesced` **未缓存解析后的 `Principal`**（`verifyFlight` 仅合并同一毫秒在途并发请求）。每次携带 `workspace` SA Token 的顺序请求均同步执行 `ServiceAccounts(saNS).Get` + `Workspaces.Get`（完全绕过本地 `GVRWorkspaces` Informer！）。由于全局共享 `localCfg.QPS = 50, Burst = 100`，**仅 25 RPS 的正常业务请求就会 100% 耗尽 `client-go` 令牌桶**，导致全网关所有请求陷入秒级排队限流。
2. **【单请求 ~400 MB 堆分配 / OOM】`Store.List` 全量递归 `DeepCopy` + 反射排序（`apiserver/cache/store.go:308-336`、`handlers/instancetypes.go:62-66`）**
   - 每次 `GET /v1/[namespaces/{ns}/]instancetypes[/{name}]`（哪怕只查单个规格！）都会调用 `Cache.List` 拉取全集群 **100,000 个 `Pod` + 10,000 个 `Workspace` + 全量 `Node`**：
     - `Store.List` 先分配 `[]runtime.Object` 与冗余 `[]any` 切片，再对 **100,000 个 `unstructured.Unstructured` 嵌套 `map[string]any` 树逐一执行递归 `DeepCopy()`**（单 Pod ~3.5 KB / ~40 个堆对象 = **单次请求 ~350–400 MB 堆内存、~4,000,000 次内存分配**），最后执行 $O(N \log N)$（~166 万次）嵌套 Map 字符串比较排序！
     - **仅 2~3 个并发 `/instancetypes` 请求即可瞬间击穿 `512Mi` 容器内存限制触发 OOMKill**。同理，`/storageclasses` 每次深拷贝 10,000 个 `Workspace`；`/v1/overview` 线性遍历 100,000 Pod 与 50,000 PVC（每个 PVC 调用 2 次 `GetLabels()` + 1 次 `GetAnnotations()` 克隆 150,000 个 `map[string]string`）；`ResolveHarborProject`（`queries.go:85`）每次线性扫描 10,000 个 `Workspace`。
3. **【常驻内存 >1.2 GB & 无效 5m Resync】47 个无裁剪 `unstructured` Informer（`apiserver/cache/store.go:167-255`）**
   - 缓存了全量 `Pod`（含庞大 `env`/`volumes`/`affinity`/`status`）、高流失 `Events`、零消费者 `Services` 等约 47 个 GVR 的完整 `map[string]any` 树（10 万 Pod + 10 万 Event + 5 万 CR 常驻堆 >1.2 GB，启动即在 `512Mi` 下 OOM）；
   - `NewDynamicSharedInformerFactory(..., 5*time.Minute)` 在**零 `ResourceEventHandler` 注册**的情况下开启了 5 分钟全量 Resync，每 5 分钟将 30 万对象白白推入 `DeltaFIFO` 空转消耗 CPU。
4. **【单响应 200~300 MB 峰值内存】`k8sproxy` 64 MiB 全量缓冲 + JSON 反序列化重编码（`apiserver/k8sproxy/proxy.go:265-283,363-420`、`sanitize.go:46-68`）**
   - `hasAnyStrippedKey` 检查 `managedFields`、`finalizers`、`ownerReferences`，在真实 K8s 对象上 **100% 命中**（现有 `BenchmarkProcessJSONBody_Clean` 因构造了不含这些字段的假数据而掩盖了开销）。每次大集合 `LIST` 均通过 `io.ReadAll` 缓冲最高 64 MiB，再反序列化为 `map[string]any`（内存膨胀 3~5 倍达 **200~300 MB**）后重新 `json.Marshal`。写路径 `stampAudit` 对 `Content-Type: application/json` 仍无条件执行 `yaml.YAMLToJSON`，造成双重解析。
5. **【HTTP/2 流耗尽饥饿与连接碎片化】单连接多路复用阻塞 + 重复 TLS 握手（`k8sproxy/proxy.go:108`、`exec.go:146`、`apiserver.go:521`）**
   - `k8sproxy` 的短平快 CRUD 与长连接 `?watch=true` 共用同一个 `http.Client`（单条上游 HTTP/2 TCP 连接）。当 250+ 租户并发开启 `watch=true` 时，瞬间占满上游 HTTP/2 `MAX_CONCURRENT_STREAMS`，导致所有普通 CRUD 请求在同一连接上排队饥饿；同时 `:exec` 每次调用新建独立 SPDY/TLS Transport，`refreshLocalVersion` 每次探测泄漏新 Transport。
6. **【30s 周期性惊群雪崩 Stampede】请求热路径同步 Discovery/OpenAPI 拉取与 Harbor N+1 串行风暴（`discovery.go:98-172`、`harbor/client.go:728-785`）**
   - `syncDiscovery` 在请求协程上同步运行，提前释放 `discMu` 且无 `singleflight`、丢弃 `ctx` 无超时：每 30s TTL 到期瞬间，数百并发请求同时向 `kube-apiserver` 发起 `ServerPreferredResources()` + 12 组 `/openapi/v3` Schema 拉取、递归 `$ref` 内联与数 MB 的 OpenAPI JSON 全量序列化；Harbor `loadPublicImages` 同样无 `singleflight`，TTL 到期瞬间触发 $101 \times N$ 次串行上游 HTTP 请求。
7. **【锁竞争、回退悬崖与前端轮询放大】**
   - `guard.go:154` 所有 `/v1/*` 请求争抢同一把全局 `sync.Mutex` 更新双向链表 LRU；
   - `ownergraph.go:246` 当命名空间内无中间 `RS/Job`（如直接拥有 Pod 的工作负载）导致 `len(idx) == 0` 时，误判为缓存未命中，**每次 `:logs`/`:exec`/`:diagnose` 同步向 `kube-apiserver` 发起 4 次 live `List` RPC**！
   - 前端 `web/src/App.tsx:533-545` 因定时器同时调用 `load()` 与 `loadTelemetry()` 且 `setCluster` 产生新引用二次触发 `useEffect`，**每个空闲标签页每 30s 发出 9~10 次请求（含 3 次重复 `/v1/overview`）**；`ImageCenter.tsx` 搜索框每敲击一个字母直接穿透请求 Harbor。

---

### 3.2 算法复杂度降维、并发无锁化与零冗余内存改造方案

#### 方案 1：Informer 入库强裁剪 + 增量二级内存索引（复杂度从 $O(N \log N)$ 降至 $O(1)$，内存降 75%+）
1. **移除冗余 Informer 与无效 Resync**：删除 `GVRNodes`、`GVRServices`；所有只读 Informer Factory 统一设 **`defaultResync = 0`**；对 `Events` 仅按需通过带 `fieldSelector=involvedObject.name=<name>,involvedObject.uid=<uid>` 的单对象分页查询获取，不再全集群常驻缓存 10 万条历史 `Event`。
2. **`TransformFunc` 入库瘦身**：在 `DynamicSharedInformerFactory` 注册 `cache.TransformFunc`：
   - 对 `Pod` 仅保留 `metadata.{name,namespace,uid,creationTimestamp,labels,ownerReferences}`、`spec.containers[].name`、`spec.initContainers[].name`、`spec.volumes[].persistentVolumeClaim` 及 `status.{phase,reason,containerStatuses,initContainerStatuses}`，剥离环境变量、大体积注解、probe/affinity 等 85% 冗余字段，单 Pod 内存从 ~4.5 KB 压降至 **~600 B**（10 万 Pod 仅占 ~60 MB）。
3. **事件驱动增量二级索引（零拷贝 $O(1)$ 读取）**：通过轻量 `ResourceEventHandler` 维护三张增量只读索引：
   - **`wsByNamespace`（`sync.Map` 或 Copy-on-Write Map）**：`namespace -> *WorkspaceSummary`，$O(1)$ 解析命名空间归属、Harbor 项目名、`resourcePools`/`storagePools` 与 `Hold` 冻结态，彻底消灭 10,000 Workspace 全表扫描与深拷贝；
   - **`ownerChildrenIndex`**：`(namespace, ownerUID) -> []ObjectRef` 与 `(namespace, kind, name) -> []*PodSlim`，$O(1)$ 完成 8 跳拓扑解析与 PVC 消费方反查，并修复 `len(idx) == 0` 误触发 4 次 live `List` 的悬崖；
   - **`nsCounters`**：按命名空间与集群维度通过 `atomic.Int64` 实时维护各 CRD、PVC（区分 active/trashed）与 Pod Phase 计数，使 `GET /v1/[namespaces/{ns}/]overview` 从遍历 15 万对象降为 **$O(1)$ 原子读取（< 50 µs，0 堆对象克隆）**。
4. **认证热路径零 RPC 化（`apiserver/auth/workspace.go`）**：
   - 为 `workspace-accounts` 与 `workspace-managers` 两个固定命名空间建立轻量 `ServiceAccount` Informer（仅缓存 `UID`、`Labels`、`Annotations`、`DeletionTimestamp`），结合 `wsByNamespace` 索引：
   - `TokenReview` 结果缓存（TTL `30s`，配合 SA Watch 事件监听：一旦 SA 删除、UID 变更或 `suspended`/`access-frozen` 置位，**毫秒级主动驱逐对应缓存**）+ 解析后不可变 `*identity.Principal` 缓存（TTL `5s`）+ 失败 Token `3s` 环形负缓存。
   - **效果**：稳态认证吞吐从 **25 RPS** 跃升至 **50,000+ RPS（纯内存哈希查找，0 上游 K8s RPC）**，同时保持秒级吊销一致性！

#### 方案 2：并发无锁化、后台单飞刷新与上游 Transport 三池物理隔离
1. **`guard.go` 64 桶无锁分片化（Sharded Rate & Stream Guard）**：
   - 按 `fnv64a(principalKey) & 63` 拆分为 64 个独立分片，消除全局 `g.mu` 锁争用；每个 `callerEntry` 内置 `rate.Limiter`（内部自带原子/细粒度锁）、`streams atomic.Int32`、`lastSeenUnix atomic.Int64`；
   - 淘汰策略改为按分片随机采样 8 个 `streams == 0` 条目淘汰最旧者（$O(1)$ 复杂度，替代 `container/list` 每次请求挪动链表指针）；**`cluster-admin` 拥有独立保底通道，绝不被普通租户流占满锁死**。
2. **Discovery / OpenAPI / Harbor 彻底移出请求阻塞路径**：
   - 启动时完成首次 Discovery，随后由后台独立 `30s` Ticker + `singleflight` 异步刷新（携带 `10s` `context.WithTimeout`）；生成好的静态/实时/已安装 OpenAPI JSON 字节切片与 `ETag` 封装进不可变快照，通过 **`atomic.Pointer[openAPISnapshot]`** 发布——`GET /v1/openapi.json` 读路径 **0 锁、0 序列化、直接写预编码 `[]byte` 或 `304 Not Modified`**。
   - Harbor `loadPublicImages` 引入 `singleflight` + `errgroup.SetLimit(8)` 有界并发拉取 + `stale-while-revalidate`（TTL 到期先毫秒级返回旧快照，后台单协程刷新）。
3. **上游 Kubernetes HTTP Transport 三池隔离**：
   - **Pool A（Unary CRUD / Auth 池）**：显式配置 `QPS: 500, Burst: 1000`（可由 `--kube-api-qps`/`--kube-api-burst` 调节），调优 `MaxIdleConnsPerHost: 128`；
   - **Pool B（Watch / Logs 长流池）**：为 `?watch=true` 与 `:logs?follow=true` 配备独立 Transport（禁用单连接 HTTP/2 流复用瓶颈或开启多连接池，`Timeout: 0`），彻底杜绝成百上千条 Watch 流阻塞普通 CRUD 请求；
   - **Pool C（Exec / Impersonation 复用层）**：`impersonate` 与 `SPDY/WebSocket Executor` 共享预初始化的底层 TLS `http.RoundTripper`（仅包装 `ImpersonatingRoundTripper` 请求头，不再按用户克隆 `Clientset` 池或每次 `:exec` 重建 TLS 连接）。

#### 方案 3：内存零冗余分配与流式 JSON 裁剪（Zero-Copy & Streaming Sanitizer）
1. **废除 `cache.Store.List` 读路径 `DeepCopy`**：`Store` 只暴露只读游标 `ForEachReadOnly` 与预构建不可变视图快照，编译器/Handler 只读访问绝不修改缓存对象，单请求堆分配从百 MB 级直接归零。
2. **`k8sproxy` 流式 JSON 裁剪器（消除 64 MiB `io.ReadAll` 与 `map[string]any` 反序列化）**：
   - 基于流式 JSON Token 扫描器 + `sync.Pool` 32 KiB 缓冲器，边从 `resp.Body` 读取边向 `http.ResponseWriter` 流式写出，仅在 `depth == 2`（单对象 `metadata.*`）或 `depth == 4`（`List.items[].metadata.*`）遇到 `managedFields`、`selfLink`、`last-applied-configuration` 等目标键时跳过该键值子树；
   - 同时对所有响应（无论是否开启 `includeManagedFields` 或 `Accept: application/yaml`）统一施加流式字节上限与单行 Watch 事件最大长度（如 `4 MiB`）保护；
   - 写路径 `stampAudit`：当 `mediaType` 为 `application/json` 或 `application/*+json` 时直接走 JSON 解析，跳过无谓的 `yaml.YAMLToJSON` 双重转换。
3. **前端零冗余请求改造**：
   - 修复 `App.tsx` 三连轮询（合并 `load` 与 `loadTelemetry`，静态 `/v1/version` 与 `/v1/auth/config` 仅启动拉取一次）；列表页支持 `?limit=100&continue=` 服务端分页与 `?watch=true` 增量合并；`ImageCenter` 搜索框增加 `250ms` 防抖；对 `Resources`、`WorkloadCreatePage`、`ResourceDetailPage`、`ImageCenter`、`Settings` 全面启用 `React.lazy` 按需拆包。

---

### 3.3 可量化压测目标与验收矩阵（SLI / SLO Targets）

> **标准压测环境基线**：集群规模 `10,000 Namespaces / 100,000 Pods / 50,000 CRs / 50,000 PVCs`，`kp-apiserver` 单副本容器规格 `2 vCPU / 512 MiB Memory Limit`。

| 压测场景 / 核心指标 | 改造前现状（实测/推算基线） | 改造后量化目标（SLO） | 验证工具与验收方法 |
| :--- | :--- | :--- | :--- |
| **`workspace` SA Token 稳态鉴权吞吐** | **~25 RPS**（受限于 2 RPC/req × 50 QPS 限流） | **≥ 5,000 RPS**（上游 K8s RPC 放大比 **< 0.01**） | `vegeta` / `k6` 1,000 并发 SA Token 压测 `GET /v1/whoami` |
| **`GET /v1/namespaces/{ns}/instancetypes` 延迟与分配** | 单请求 **~380 MB 堆分配**，10 并发即 OOM，P99 > 1.5s | 单请求分配 **< 16 KB**，1,000 RPS 下 **P99 < 5 ms** | `go test -bench=BenchmarkInstanceTypes -benchmem` + 100k Pod 夹具 |
| **`GET /v1/[namespaces/{ns}/]overview` 延迟与分配** | 遍历 15 万对象 + 15 万次 Map 克隆，P99 > 400 ms | $O(1)$ 原子计数器读取，单请求分配 **< 4 KB，P99 < 2 ms** | `go test -bench=BenchmarkOverview -benchmem` |
| **`k8sproxy` 10 MiB 大集合 `LIST` 透传裁剪内存峰值** | 单请求峰值堆膨胀 **~45–60 MB**（`io.ReadAll` + `map[string]any`） | 流式 Token 裁剪，单请求缓冲分配 **≤ 64 KB（`sync.Pool` 复用）**，TTFB **< 10 ms** | `go test -bench=BenchmarkSanitizeStream -benchmem` |
| **常驻内存占用（100k Pod / 50k CR 全量缓存）** | **> 1,200 MiB**（`512Mi` 下直接 OOMKill） | 稳态 RSS **≤ 320 MiB**（在 `512Mi` Limit 内留有 >35% 安全余量） | 100k 合成对象注入集成压测 + `pprof` `inuse_space` 快照 |
| **并发长连接流（`?watch=true` + `:logs?follow=true`）** | >250 流阻塞同连接 CRUD；4,096 流全局锁死 `cluster-admin` | 单实例稳定承载 **≥ 2,000 并发长流**，期间普通 CRUD **P99 抖动 < 15 ms**，`cluster-admin` 100% 可用 | 2,000 并发 Watch 保持下混合 500 RPS CRUD 压测 |
| **未授权随机伪造 SA Token / 随机 `kid` 抗洪泛** | 60 RPS 即打满 `TokenReview` 50 QPS 致正常用户雪崩超时 | **5,000 RPS 攻击流量**下边缘/Pre-Auth 毫秒级 `429/401` 拦截，合法租户请求成功率 **≥ 99.9%** | 混合攻击流量 + 正常业务探针混沌压测 |
| **前端控制台空闲请求率与首屏 JS 体积** | 每 30s 发出 **9~10 请求**；重视图全量同步打入首包 | 空闲轮询降至 **0~1 心跳/Watch 流**；首屏 JS Gzip 体积 **削减 ≥ 50%（≤ 90 KB）** | `make web-build` 产物审计 + 浏览器 Network 抓包门禁 |

---

## 四、安全与健壮性审计清单（Security & Robustness Audit Checklist）

全仓共排查出 **32 项**潜在安全漏洞、权限泄露、并发竞态与异常处理盲区，按 **P0（Critical，立即止血）→ P1（High）→ P2（Medium）→ P3（Low）** 分级如下：

### 4.1 P0 Critical（共 5 项 — 严重越权、任意容器命令执行与 CI 失明）

| ID | 模块与精确位置 | 漏洞机理与攻击路径 | 闭环修复方案 |
| :-: | :--- | :--- | :--- |
| **S-01** | **JWT 前缀通配符绕过超管禁令 & 系统命名空间零保护**<br>`apiserver/auth/jwt.go:224-226`<br>`pkg/identity/identity.go:303-322,513-526,560-570` | `jwt.go:224` 仅拦截 `slices.Contains(namespaces, "*")`，而 `NormalizeNamespaces` 允许前缀通配符（`a*`）。被攻破或配置不当的上游签发者即使在 `--trusted-jwt-allow-admin=false` 下，只需签发 36 个合法 DNS 首字符前缀 `["a*",...,"z*","0*",...,"9*"]` + `role: "workspace-admin"`，即可绕过校验获得**全集群 100% 命名空间**（含 `kube-system`、`kubeport-system`、`workspace-accounts`、`workspace-managers`）的管理员写与 `:exec` 权限！且 `Principal.AllowsNamespace` 未置系统命名空间黑名单，亦未检查 `!p.HasRestrictedScopes()` | 1. `jwt.go` 彻底禁止 JWT `namespaces` claim 及 OIDC 组映射派生的命名空间包含 `*`（仅 `--trusted-jwt-allow-admin=true` 允许唯一字面量 `["*"]`，组映射结果强制校验严格 RFC-1123 字面量）；<br>2. 在 `Principal.AllowsNamespace` 内置不可绕过的系统命名空间黑名单（`kube-system`、`kube-public`、`kube-node-lease`、`kubeport-system`、`workspace-accounts`、`workspace-managers` 对一切非 `cluster-admin` 恒返回 `false`）并强制检查 `!p.HasRestrictedScopes()` |
| **S-02** | **`:exec` / `:logs` 缺失父 CR 校验与泛型标签回退越权**<br>`apiserver/cache/ownergraph.go:180-208,373-396`<br>`apiserver/exec.go:53-80`<br>`apiserver/stream.go:34-116` | 1. `execWorkload` 与 `streamLogs` **从未校验目标工作负载 CR（如 `DevBox`/`TrainTask`）是否真实存在**；<br>2. `podMatchesLabelsMap`（`ownergraph.go:377-378`）无条件信任通用 Helm 标签 `app.kubernetes.io/name == name` 或 `app.kubernetes.io/instance == name`，且不检查 Pod 的 `ownerReferences` 是否指向其他受保护资源。普通 `workspace-member` 只需调用 `POST /v1/namespaces/{ns}/devboxes/{admin-pod-app-label}:exec`，即可在同命名空间的 **`AdminWriteOnly` 基础设施容器（`FileServer`、`SSHGateway`、`ModelSyncJob`）内执行任意 Shell 命令**！ | 1. `:exec` 与 `:logs` 必须先 `Get` 目标工作负载 CR 获取其真实 `UID`（不存在立即返回 `404`）；<br>2. `ownergraph` 必须验证从该 CR `(APIVersion, Kind, Name, UID)` 出发的有向 `ownerReferences` 归属链；<br>3. 彻底删除 `app.kubernetes.io/name` 与 `app.kubernetes.io/instance` 泛型标签回退（算子专有标签仅在 Pod 无冲突 `ownerReferences` 时作为只读辅助，`:exec` 严格强制 `ownerReferences` UID 链匹配），并校验 `container` 属于目标容器列表 |
| **S-03** | **Helm 无限制 `impersonate` `groups` 等价于授予 `system:masters`**<br>`charts/kubeport/templates/apiserver.yaml:59-63` | 开启 `api.impersonation.enabled=true` 时，`ClusterRole` 授予 `resources: ["users", "groups"], verbs: ["impersonate"]` 且**无 `resourceNames` 限制**。在 K8s RBAC 中，可伪装任意 `groups` 即允许伪装 `system:masters`（超级管理员，无视一切 RBAC 读取全集群 `secrets` 并篡改 `ClusterRole`），使 `AGENTS.md` 红线 #3 形同虚设 | 1. 对 `groups` 的 `impersonate` 规则显式限定或切换为仅伪装 `workspace-accounts` 中的受管 `serviceaccounts`（或使用 ValidatingAdmissionPolicy / 限定非特权组）；<br>2. 在 `apiserver/auth/impersonate.go` 硬编码断言拒绝输出任何 `system:*` 用户或组前缀，并在 `docs/security.md` 明确安全边界 |
| **S-04** | **前端临时跳链 Token 静默落盘 `localStorage` & `GET /index.html` 完全丢失 CSP 头 & `javascript:` 链接 XSS**<br>`web/src/App.tsx:373`<br>`apiserver/server/server.go:349,381-393`<br>`web/src/resources/ResourceDetailPage.tsx:1104,1238,1325,1422` | 三重前端安全链路叠加：<br>1. `App.tsx:373` 将 `#/auth/callback` 一次性跳链 Token 写入持久化 `localStorage["kp.savedAccounts"]`；<br>2. `isConsoleDocumentPath("/index.html")` 因 `filepath.Ext == ".html"` 返回 `false`，导致访问 `https://<host>/index.html#/...` 时服务端**完全不发送 `Content-Security-Policy` 响应头**；<br>3. `ResourceDetailPage.tsx` 将 `DevBox`/`TrainTask` `status.endpoints` URL 未经协议校验直接赋给 `<a href={url}>`，恶意工作负载写入 `javascript:...` 即可一键触发 XSS 窃取 `localStorage` 中全部账号与 OIDC `refreshToken`！ | 1. `App.tsx` 严禁将 `ephemeral` 会话写入 `localStorage`；<br>2. `server.go` 改为按实际响应 `Content-Type: text/html` 强制注入 CSP，并将 `web/index.html` 12 行主题内联脚本移至外部模块以移除 `script-src 'unsafe-inline'`；<br>3. 封装统一 `safeHttpUrl(raw)` 仅允许 `https:`/`http:` 协议渲染 `<a href>` |
| **S-05** | **CI 工作流在 PR 与 Push 上完全未运行**<br>`.github/workflows/ci.yml:5-7,55-76` | `ci.yml` 仅监听 `workflow_call` 与 `workflow_dispatch`，导致日常 PR 与 `main` 分支合入没有任何自动化单测、边界测试、Lint 或 CRD 契约校验护栏 | 立即补齐 `push` 与 `pull_request` 触发器并纳入 `make verify-crds` |

---

### 4.2 P1 High（共 10 项 — 权限升级、审计篡改、Fail-Open 与全局锁死 DoS）

| ID | 模块与精确位置 | 隐患机理 | 闭环修复方案 |
| :-: | :--- | :--- | :--- |
| **S-06** | **委派 JWT `role` 留空默认提权可写 & `claims.Namespaces` 覆盖 IdP 组映射 & `aud` 可选**<br>`apiserver/auth/jwt.go:205-248` | 1. `claims.Role == ""` 时退化为可写 `workspace-member`（允许写 CRD 与 `:exec`）；<br>2. 即使配置了 `--oidc-groups-claim`，只要 Token 携带 `"namespaces"` 声明就会跳过组校验；<br>3. `--trusted-jwt-audience` 为空时不校验 `aud`，同 IdP 下其他业务系统的 Token 可跨系统重放 | 拆分「企业 OIDC 模式」与「上游委派 JWT 模式」配置语义：委派模式强制要求 `aud` 与显式 `role`；OIDC 组映射模式忽略非授信 `namespaces` claim，组未匹配管理员时默认最小权限或按显式角色组映射 |
| **S-07** | **红线 #6 `created-by` 审计注解被 SSA 创建、`PUT` 与 `PATCH` 绕过或伪造**<br>`apiserver/k8sproxy/proxy.go:322-415,467-482` | 1. `kubectl apply --server-side`（`PATCH` + `application/apply-patch+yaml`）新建对象时因 `method != POST` 完全不注入 `created-by`，且保留调用方伪造的 `created-by`；<br>2. `PUT`、`merge-patch`、`strategic-merge-patch` 与 `json-patch`（`validateJSONPatch` 仅检查 `op`/`path` 为字符串）允许任意写用户篡改或删除 `kubeport.scclabs.dev/created-by` | 1. 在 `PUT` / `PATCH`（含 `json-patch` 路径解码 `~1` 后匹配与 `apply-patch+yaml`）中**严禁客户端报文携带/修改/删除 `kubeport.scclabs.dev/created-by`**（`PUT` 从缓存/上游保留原值，`PATCH` 携带该键直接 `400` 拒绝）；<br>2. 集群侧同步结合 `workspace` 准入 Webhook / `MutatingAdmissionPolicy` 固化 `created-by` 不可变约束（覆盖直连 `kubectl` 与 SSA 新建） |
| **S-08** | **`:diagnose` 与 `volumes:file-session` 绕过 Impersonation Fail-Open 回退网关高权限 SA**<br>`apiserver/handlers/diagnose.go:70-75`<br>`apiserver/handlers/volumes.go:95,123-134` | 1. `diagnose.go:71` `cs, _ = h.deps.ClientsetFor(...)` 吞掉错误并回退至 `h.deps.Cache.Clientset()`（高权限网关 SA）；<br>2. `volumes.go:123` 直接使用 `h.deps.Cache.Dynamic()` 对 `FileServer/default` 执行 `PATCH`，不仅绕过 Impersonation，甚至允许只读角色 `workspace-viewer` 触发集群写操作 | 1. `diagnose.go` 严格检查 `ClientsetFor` 错误并 Fail-Closed 返回；<br>2. `volumes:file-session` 对只读 `workspace-viewer` 禁止执行写 `PATCH`（若 `FileServer` 未就绪仅返回提示），写调用方必须通过 `DynamicFor` 走 Impersonation 身份 |
| **S-09** | **`POST /v1/sts/token` 未约束 `audience` / `scope` / `resource` 且 `ttl_seconds` 存在 `int64` 溢出**<br>`apiserver/v1.go:49-125`<br>`apiserver/handlers/volumes.go:159` | 1. 任意 `workspace-member` 可签发任意 `audience`、任意高权限 `scope`（如 `"*"`、`"admin"`）与含 `../` 的 `resource`；若运维误将 `--trusted-jwks-url` 指向自身 JWKS 即构成自签提权闭环；<br>2. `time.Duration(body.TTLSeconds) * time.Second` 在极大整数下发生 `int64` 溢出回绕 | 1. 对 `audience`（如 `fileserver` 等显式白名单）与 `scope`（`files:ro`、`files:rw` 等枚举集）实行严格白名单校验，校验 `resource` 无路径穿越；<br>2. 在乘以 `time.Second` 之前先对 `TTLSeconds` 执行 `[MinTTLSeconds, MaxTTLSeconds]` 整数截断 |
| **S-10** | **`keys.yaml` 内 `anonymous: true` 静默覆盖 `--allow-anonymous=false`**<br>`pkg/identity/identity.go:324-327,358,406`<br>`apiserver/auth/auth.go:110-120` | 配置 `--keys-file` 时，`auth.New` 与热加载 `Reload` 完全忽略启动参数 `--allow-anonymous=false`，只要 `keys.yaml` 误写 `anonymous: true`，所有匿名请求静默获得 `Namespaces: ["*"]`（**集群超管**）权限 | 启动或热加载时强制要求 `opts.AllowAnonymous && doc.Anonymous` 同时为真才允许匿名访问（`--allow-anonymous=false` 具有绝对否决权），且匿名模式在非 `127.0.0.1` 监听时打印高危告警 |
| **S-11** | **`callGroup.Do`（`singleflight`）Leader Panic 导致等待协程收到 `(nil, nil)` 绕过错误检查**<br>`apiserver/auth/singleflight.go:31-55` | 若 `fn()` 内部发生 Panic，`defer` 先执行 `c.wg.Done()` 唤醒所有合并等待的认证协程，此时 `c.val` 与 `c.err` 均为零值 `(nil, nil)`，下游 `if err != nil` 放行空 `*Principal` 引发连环崩溃或鉴权异常 | 在调用 `fn()` 前将 `c.err` 预初始化为哨兵错误 `errSingleflightPanic`，仅在 `fn()` 正常返回后赋真实 `(val, err)`（或捕获包装 panic） |
| **S-12** | **`guard.go` 4,096 并发流全局锁死所有用户（含 `cluster-admin`）& 未鉴权 `TokenReview` 放大 DoS**<br>`apiserver/guard.go:69,118-138,223-281`<br>`apiserver/auth/workspace.go:167-205,314-368` | 1. 4,096 个不同主体各持 1 条流即填满 `maxTrackedCallers` 且不可驱逐，随后包括 `cluster-admin` 在内的任何其他用户访问任何 `/v1/*` 接口全部返回 `429`；<br>2. 未鉴权伪造 `workspace-accounts` JWT 绕过 `guard` 且无负缓存，直接打爆 50 QPS `TokenReview` | 1. `cluster-admin` 豁免容量淘汰锁死，扩大分片容量至 `65536` 并对单租户命名空间汇总流数设上限；<br>2. 增加 Pre-Auth IP 限流与 `TokenReview` 3s 负缓存 |
| **S-13** | **`k8sproxy` 未白名单化查询参数（`?watch=True` 64 MiB 挂起、写超时绕过、`?propagationPolicy=Orphan`）**<br>`apiserver/k8sproxy/proxy.go:188-204,254-286` | 1. 网关仅判断 `watch == "true" \|\| "1"`，而 K8s `strconv.ParseBool` 接受 `?watch=True`/`t`/`TRUE`，导致上游开启无限流而网关走 `io.ReadAll(64 MiB)` 挂死 60s；<br>2. `POST/DELETE?watch=true` 绕过 `DefaultTimeout`；<br>3. `DELETE?propagationPolicy=Orphan` 允许租户孤立底层运行 Pod | 1. 严格按动词白名单转发 Query 参数（`GET`: `limit,continue,labelSelector,fieldSelector,resourceVersion,resourceVersionMatch,timeoutSeconds,watch,allowWatchBookmarks`；写请求：`dryRun,fieldManager,fieldValidation,force`；`DELETE` 强制或限制 `propagationPolicy` 为 `Background`/`Foreground`）；<br>2. 用 `strconv.ParseBool` 解析 `watch` 且仅允许在 `GET` 上启用 |
| **S-14** | **`:exec` 无默认/最大超时上限与全局并发内存预算导致 512Mi 容器易被 OOMKill**<br>`apiserver/exec.go:42,70-75,98-104` | `req.TimeoutSeconds <= 0` 时不设任何超时，传超大值无上限且溢出（同时非 Impersonation 路径又被 `localCfg.Timeout=60s` 意外截断）；单次缓冲 `8 MiB`（JSON 序列化后 ~20 MB），默认 `MaxStreams=0` 下 25 并发 `:exec` 即触发 512Mi OOM | 强制默认超时 `60s`、最大超时上限 `300s`，全局增加有界 `:exec` 并发信号量（如默认最多 `32` 并发 `:exec`）并将单次捕获缓冲收敛至 `1 MiB` |
| **S-15** | **Helm `ClusterRole` 越权授予全集群 `configmaps`、`serviceaccounts`、`nodes` 与 `resources: ["*"]`**<br>`charts/kubeport/templates/apiserver.yaml:29-76`<br>`test/boundary/boundary_test.go:155-179` | 全集群读 `configmaps` 可读取 `kube-system` 与所有业务空间敏感配置；`writeAPIGroups × writeResources` 笛卡尔积与 `readOnlyAPIGroups` `resources: ["*"]` 过度授权；`boundary_test.go` 仅扫未渲染模板文本，漏检 `values.yaml` 注入 | 1. `configmaps` 收敛为 `{{ .Release.Namespace }}` 命名空间级 `Role`（限定 `resourceNames`）；<br>2. `serviceaccounts` 收敛为 `workspace-accounts` 与 `workspace-managers` 两个命名空间级 `Role`（仅 `verbs: ["get", "list", "watch"]`）；<br>3. 移除 `nodes`，从 `contracts/policy.go` 生成精确到 Group 的最小权限 `ClusterRole`，并对 `helm template` 渲染产物做门禁测试 |

---

### 4.3 P2 Medium（共 11 项 — 失败放行、连接耗尽、碰撞与信息泄露）

| ID | 模块与精确位置 | 隐患机理 | 闭环修复方案 |
| :-: | :--- | :--- | :--- |
| **S-16** | `apiserver/namespace_scope.go:64-85` | `requireNamespaceExists` 遇到 `s.scope` 报错、`403`、`429`、`5xx` 或超时时全部吞错返回 `nil`（**Fail-Open**） | 仅 `200 OK` 放行，`404` 返回 `NotFound`，其余上游错误一律 Fail-Closed 返回 `502/503` |
| **S-17** | `apiserver/auth/workspace.go:385-419` | 当租户 SA 携带 `access-namespace` 而缺少 `workspace.scclabs.dev/name` 标签（或 `v.dyn == nil`）时，完全跳过 `Workspace` CR 状态检查，**绕过 `Hold` / `HoldAndDrain` 欠费冻结** | 强制通过 `wsByNamespace`（或 `Workspace` CR）反查目标 Namespace 的冻结状态；若启用了 Workspace 模式且 `v.dyn == nil` 拒绝启动 |
| **S-18** | `apiserver/server/server.go:129-138`、`k8sproxy/proxy.go:175,289`、`api/http.go:79` | `http.Server` 无 `ReadTimeout` 且读请求体前未调 `ResponseController.SetReadDeadline`，慢速连接每分钟滴注 1 字节可长期占用大量协程（Slow-Body DoS）；长流无周期写超时探活致半开 NAT 僵尸连接永久占流槽位 | 所有读 Body 入口统一设置 `rc.SetReadDeadline(time.Now().Add(30 * time.Second))`；Watch/Logs 流每帧设置 `SetWriteDeadline` + 空闲心跳/最大流寿命（如 `1h` 客户端自动重连） |
| **S-19** | `apiserver/harbor/client.go:795-840,964-990` | Harbor Robot 采用全局系统级命名 `kp-<project>-<short>`，由于两段均允许 `-`，**租户 `team` 创建 `prod-ci` 与租户 `team-prod` 创建 `ci` 产生同名碰撞（`kp-team-prod-ci`）**，可跨租户抢注阻塞或撑爆 1,000 条分页上限导致列表饥饿 | 优先改用 Harbor **Project-level Robot API**（`/api/v2.0/projects/{project}/robots`，天然按项目隔离零碰撞），或在名称中加入不可冲突长度前缀/哈希后缀（`kp-<hash6>-<project>--<short>`，同时禁止 `shortName` 含 `--`） |
| **S-20** | `apiserver/k8sproxy/proxy.go:209,254-286`、`sanitize.go:123-134` | 请求带 `?includeManagedFields=true` 或 `Accept: application/yaml` 时 `sanitize=false`，直接 `io.Copy` 绕过 `64 MiB` `MaxResponseBytes` 上限；Watch 流 `reader.ReadBytes('\n')` 无单行字节上限 | 所有非 Watch 响应统一套 `io.LimitReader(resp.Body, MaxResponseBytes+1)`；Watch 单行读取限制最大 `4 MiB` |
| **S-21** | `pkg/identity/identity.go:195-221,379-409,453,464-472` | 1. `QualifiedUser()` 对含 `@` 的用户名（如 `alice@corp.com`）丢弃 `@KeyID` 后缀，导致 OIDC、Workspace SA 与 API Key 主体跨通道碰撞，共享限流桶与审计身份；且未过滤 `\r\n\x00` 控制字符；<br>2. `keys.yaml` 热重载语法错误时仅打 `WARN`，被吊销密钥永久存活且无指标告警；`principalForLocked` 浅拷贝共享切片指针 | 1. 内部限流/连接池/审计键统一采用带认证源前缀的规范格式（`sa:<ns>/<name>`、`oidc:<sub>`、`key:<id>:<user>`）并拒绝控制字符；<br>2. 热重载失败暴露 Prometheus 告警指标且深拷贝 `Principal` |
| **S-22** | `apiserver/auth/jwt.go:41,107,118,307-373,460` | 1. 未知 `kid` 全局 `10s` 节流可被每秒 0.1 个伪造包永久卡死正常密钥轮换；<br>2. JWKS 上游故障时无限期信任旧缓存公钥；<br>3. 标准企业 IdP 签发自定义 `"role": "developer"` 会直接触发 `ParseRole` `401`；<br>4. 允许弱 1024-bit RSA、JWKS HTTP 客户端默认跟随 10 次重定向、无 `kid` Token 误匹配带 `kid` 的单 JWK | 1. 未知 `kid` 负缓存 + 最大 JWKS 过期上限（如 `24h`）；<br>2. `--oidc-role-claim` 可配且未开启时不误解析业务 `"role"`；<br>3. 强制 RSA `>= 2048` bit、JWKS 客户端禁止跨域/降级重定向、精确匹配 `kid` |
| **S-23** | `contracts/embed.go:97-100`、`apiserver/api/openapi_crds.go:164` | `contracts.LoadCRDs()` 浅拷贝 `[]CRDContract`，内部嵌套 `Schema map[string]any` 指针全局共享并直接塞入 `api.Build()`，并发覆写/读取存在 Map 数据竞态隐患 | `LoadCRDs` 仅在启动初始化阶段只读构建不可变 OpenAPI 快照，运行时 `BuildWithOverrides` 深拷贝被替换节点 |
| **S-24** | `apiserver/apiserver.go:258,265-270,494-537` | 1. `TransportFor` / `NewForConfig` 错误被 `_` 丢弃，TLS 配置损坏时带 `nil` client 假启动；<br>2. `refreshLocalVersion` 并发调用泄漏 Transport，且首次探测失败后仍置 `localVerProbed = true` 永久冻结空版本号 | 显式检查返回所有初始化错误；`refreshLocalVersion` 复用共享 Discovery 客户端且仅在成功后缓存版本号 |
| **S-25** | `web/src/oidc.ts:55-100,142-209`、`web/src/api.ts:96-143`、`web/src/auth.ts:139-149`、`apiserver/server/server.go:356-365` | 1. OIDC 登录未发送 `nonce`、未校验 `id_token`，不透明 `access_token` 导致所有用户本地账号 ID 碰撞为 `oidc-<client>-oidc-user`；<br>2. `assertSafeOIDCEndpoint` 允许 `https` Issuer 降级至 `http:` 端点且 `refreshOIDC` 未调安全检查；<br>3. `returnUrl` 未做域名白名单校验；<br>4. 分离域名的企业 IdP `token_endpoint` 被 `consoleCSP()` 拦截 | 1. 补齐 `nonce`、基于 `/v1/whoami` 的 `principal` 生成唯一账号 ID；<br>2. 强制非 localhost OIDC 端点全链路 `https:`；<br>3. `returnUrl` 严格校验受信源白名单；支持配置 `--oidc-csp-connect-src` |
| **S-26** | `charts/kubeport/templates/apf.yaml:43` | APF `FlowSchema` 硬编码仅匹配 `system:serviceaccounts:workspace-accounts`，漏掉了 `kp-apiserver` Impersonation 流量（`kubeport:ns:*`）及修改了 `accountsNamespace` 后的租户流量 | 用 `_helpers.tpl` 联动 `accountsNamespace`，并为 Impersonation 统一附加聚合组 `kubeport:tenants` 纳入 `apf.yaml` `subjects` |

---

### 4.4 P3 Low（共 6 项 — 细节信息收敛与边界严谨性）

| ID | 模块与精确位置 | 问题描述 | 修复建议 |
| :-: | :--- | :--- | :--- |
| **S-27** | `pkg/domain/compiler/diagnose.go:78`、`apiserver/queries.go:104-110`、`routes.go:32,40,176` | `:diagnose` 向租户暴露底层物理 `pod.Spec.NodeName`（与红线 #3 隔离 `nodes` 拓扑精神冲突）；命名空间 `/overview` 向普通 `workspace-viewer` 原样倾倒集群级 `Workspace` 完整 `spec`/`status`；`/healthz`、`/v1/version` 未鉴权暴露集群名与 Commit | 对非 `cluster-admin` 隐藏 `nodeName`、裁剪 `Workspace` 摘要仅保留配额/状态公开字段；`/healthz` 仅返回 `{"status":"ok"}` |
| **S-28** | `apiserver/k8sproxy/proxy.go:234-239`、`handlers/images.go:400-405`、`harbor/client.go:240,344,1022` | 上游传输错误直接回传 `err.Error()` 暴露内部 `kube-apiserver`/Harbor 地址；Harbor 允许明文 `http://` BasicAuth 无告警、`q=` 参数未过滤逗号 DSL、`formatRobotDescription` 未转义 `]` | 传输层错误统一记录服务端 `slog` 并对客户端返回脱敏错误码；Harbor `http://`/`insecure` 打印 `WARN`，过滤 `q=` 中的 `,` 与 `]` |
| **S-29** | `apiserver/guard.go:248-264,288,343-353` | 1. `strings.HasSuffix(p, "logs"\|"exec")` 无 `:` 分隔符，把名为 `train-logs` / `my-exec` 的普通 CRD CRUD 误判为流并误记 `:exec` 审计日志，且非 `follow=true` 的单次 `:logs` 也扣减 `MaxStreams`；<br>2. 默认 `--caller-qps=0` / `--caller-max-streams=0` 完全不设防 | 精确匹配 `:logs`（且 `follow=true`）、`:exec`、`watch=true`；为网关提供安全的非零默认保护上限（如默认 `MaxStreams: 32, QPS: 50, Burst: 100`） |
| **S-30** | `apiserver/auth/impersonate.go:29`、`apiserver/remote.go:118-120` | `cluster-admin` 不注入 Impersonation 头导致 K8s 审计日志无法区分具体管理员；`impPool` 达 512 上限时 `clear()` 全量清空引发瞬时重建抖动 | 支持可选对管理员附加 `Impersonate-Extra-kubeport-caller`（或网关侧结构化审计闭环）；共享底层 `RoundTripper` 彻底移除有状态 `impPool` |
| **S-31** | `apiserver/discovery.go:160`、`apiserver/server/server.go:158,195`、`apiserver/v1.go:59`、`apiserver/exec.go:88` | 最后一个算子 CRD 卸载时 `len(discoveredKinds) > 0` 守卫导致旧缓存永不清理；`HEAD /v1/instancetypes` 路由至只接受 `GET` 的 Handler 返回 `405`；`middleware.Recoverer` 打印非 JSON 堆栈到 `stderr`；`stsToken` 与 `exec` 未使用 `UnmarshalBodyStrict` | 允许空切片清空已卸载 CRD；`instancetypes` 兼容 `HEAD`；替换为 `slog` JSON Recover 中间件并返回标准 `*api.Error`；统一使用 `api.ReadBody` + `UnmarshalBodyStrict` |
| **S-32** | `apiserver/server/server.go:367-379` | 缺少纵深浏览器安全头 `Permissions-Policy` 与 `Cross-Origin-Opener-Policy: same-origin` | 在 `securityHeaders` 中间件统一补齐 |

---

## 五、分阶段实施路线图与验收标准（Phased Roadmap & DoD）

为保障演进过程零回归、每一步均可独立评审与快速回滚，建议分 **4 个阶段（共 4~5 周）** 推进：

```mermaid
flowchart LR
  P0["Phase 0（第 1 周）<br/>P0/P1 安全止血与 CI 修复<br/>零破坏 API 契约"] --> P1["Phase 1（第 2 周）<br/>死代码清理 · 外部解耦<br/>28 项契约/文档对齐"]
  P1 --> P2["Phase 2（第 3 周）<br/>17→9 包架构层级压缩<br/>前端双栈合一与 Schema 化"]
  P2 --> P3["Phase 3（第 4~5 周）<br/>极限性能无锁/流式改造<br/>万级规模压测验收"]
```

### Phase 0：P0/P1 安全止血与 CI 护栏恢复（第 1 周 · 零契约破坏）
- **核心交付**：
  1. 修复 `.github/workflows/ci.yml`（`push`/`pull_request` 触发 + `make verify-crds`）与 `release.yml` `BUILD_DATE`（**S-05**）；
  2. 修复 JWT 通配符提权、系统命名空间黑名单、`role`/`aud` Fail-Closed、`keys.yaml` 匿名覆盖与 `singleflight` Panic 漏洞（**S-01、S-06、S-10、S-11**）；
  3. 修复 `:exec`/`:logs` 父 CR UID 校验与泛型标签越权、`:exec` 超时/并发上限、`:diagnose`/`volumes:file-session`/`requireNamespaceExists` Fail-Open 绕过（**S-02、S-08、S-14、S-16、S-17**）；
  4. 修复 `k8sproxy` `created-by` 不可变校验（覆盖 `PUT`/`PATCH`/SSA）、Query 参数白名单与 `?watch=True` 漏洞、STS 参数白名单与 `TTLSeconds` 溢出（**S-07、S-09、S-13、S-20**）；
  5. 修复前端临时 Token 写 `localStorage`、`/index.html` 漏 CSP、`javascript:` 链接 XSS 与 `InferenceDeployment` `"Spot"`/`flavorRef` 致命表单 Bug（**S-04** + 不一致项 **#2、#3、#4**）；
  6. 收紧 Helm `ClusterRole`（移除 `nodes`、收敛 `configmaps`/`serviceaccounts` 为命名空间 `Role`、补齐 `persistentvolumeclaims/status`、限制 `impersonate`、联动 `apf.yaml`）并升级 `test/boundary` 渲染态 RBAC 门禁（**S-03、S-15、S-26**）。
- **准出 DoD**：新增 32 项安全回归单测全绿；`make fmt && make verify && make verify-skills && make web-verify && make build && make test && make lint` 全绿；`helm template` 渲染态 RBAC 边界门禁 100% 通过。

### Phase 1：死代码清理、外部耦合剥离与全量文档对齐（第 2 周）
- **核心交付**：
  1. 移除 `GVRNodes` 调度器复刻（收敛至 `ResourcePool.status.nodeSlots`）、`GVRServices` 死 Informer、`compiler/usage.go`（前端 `Metering.tsx` 切换至原生 `ResourceUsageSummary`）、`workspace-platform` 私有 YAML 嗅探；
  2. 重构 `FindVolumeConsumers` 为纯 `Pod` + `ownerReferences` 拓扑反查；将全部元数据键收拢至 `pkg/wellknown`；将 `contracts/examples.go` 转为 `contracts/examples/*.yaml`；
  3. 补齐 `/readyz` 真实 Informer 同步探针、优雅停机摘流排空、`kp-apiserver keygen` 子命令、STS 主备双私钥与 `values.schema.json`；
  4. 一次性清理全仓 `kpctl` / MCP / `{workspace}` / 死导出 / 600+ 死 i18n 字典，逐条闭环第 2.3 节全部 **28 项代码-接口-文档不一致**。
- **准出 DoD**：Go 与 TS 代码净削减 ≥ 5,000 行；`make verify-crds` 与递归 Schema 版 `make verify-skills` 全绿；全部 Markdown 文档示例通过 CRD OpenAPI v3 校验。

### Phase 2：架构层级压缩与前端双栈合一（第 3 周）
- **核心交付**：
  1. 将 `apiserver` + `apiserver/server` + `apiserver/handlers` + `apiserver/api` 合并收敛，删除 `handlers.Deps`、`server.Routes`、`http_table.go` 与双层 `ResponseWriter`；合并精简 `pkg/catalog` 与 `pkg/wellknown`，完成 **17 包 → 9 包** 极简重构；
  2. 排障动作路由、能力探测、概览计数与 Helm RBAC 100% 由 `contracts/policy.go` 自动驱动；
  3. 将 `inspector.html` 的递归 OpenAPI 3.1 Schema 表单与 YAML/JSON 双模编辑融入 `web/`（`/docs` 指向统一 Schema Explorer 视图），下线 4,973 行独立 `inspector.html` 与 `web/` 中多集群 Fleet 死代码及冗余手写表单，开启路由级 `React.lazy` 拆包。
- **准出 DoD**：二进制内嵌前端静态体积下降 ≥ 45%，首屏 JS Gzip ≤ 90 KB；新增任一锁定 CRD 仅需 `make sync-crds` + `contracts/policy.go` 一行登记即可自动打通透传、动作、OpenAPI、RBAC 与前端表单。

### Phase 3：极限性能无锁/流式改造与万级规模压测（第 4~5 周）
- **核心交付**：
  1. 落地 Informer `TransformFunc` 入库瘦身、`ResyncPeriod=0` 与 `wsByNamespace` / `ownerChildrenIndex` / `nsCounters` 三张事件驱动增量索引，废除 `Store.List` 读路径 `DeepCopy`；
  2. 落地 `auth/workspace.go` 本地 SA Informer + Principal 短缓存 + 3s 环形负缓存（认证路径 0 K8s RPC）；
  3. 落地 `guard.go` 64 分片无锁化 + Pre-Auth 抗洪泛限流、后台异步 `atomic.Pointer` OpenAPI 快照、Harbor `singleflight` 有界并发刷新；
  4. 落地 `k8sproxy` 流式 JSON Token 裁剪器、上游 K8s HTTP Transport 三池隔离、HTTP 请求体 `SetReadDeadline` 与 Prometheus `/metrics` 指标暴露；前端接入 `?watch=true` 增量订阅消除 30s 三连轮询。
- **准出 DoD**：在 100k Pod / 50k CR / 10k Namespace 基准压测套件与 `bz1-dev1` 开发集群实测中，全面达成第 3.3 节全部 **8 项可量化 SLO 指标**。

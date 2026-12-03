# kubeport — 开发与 Agent 指南

`kubeport` 是面向云原生 Kubernetes 与 AI 算力集群的**纯无状态、零外部数据库、零业务逻辑**单集群管理、鉴权、排障与白名单 CRD 聚合网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` & `/docs`），以及运维/排障 CLI/MCP 客户端（`kpctl`）。

`kubeport` **不参与业务逻辑**：不翻译、不校验、不编排、不后台协调业务工作负载字段（如实例规格展开、资源池调度合并、卷护栏、DevBox 路由投影、FileServer 单例创建、ImagePrewarm 联动等全部下沉至下游算子与调用方）。网关只负责管理性工作：

- **身份认证、命名空间隔离与数据面 STS**：静态 API Key、可信 JWKS JWT、可选 K8s User Impersonation、Ed25519 STS JWT 签发与 JWKS 公钥、边缘前向鉴权 `/v1/auth/verify`。
- **零翻译简洁 REST 聚合与自动 CRD OpenAPI 3.1（默认开启）**：编译期嵌入 `contracts/crds/` 全部 26 个锁定 CRD（外加核心 `PersistentVolumeClaim`），在 `GET /v1/openapi.json`（支持 `?installed=true`）自动生成完整强类型 OpenAPI 3.1 Schema 与示例；同时暴露简洁 REST 路径（`/v1/namespaces/{namespace}/{plural}[/{name}[/status]]`、`/v1/{plural}[/{name}[/status]]` 含集群管理员跨命名空间列表/Watch）及原生路径别名 `/v1/k8s/{api,apis}/...`，均由 `apiserver/k8sproxy` 按显式 GVR/动词白名单零翻译转发，仅校验身份、命名空间范围、存在性与路径一致性，并在 `POST` 创建时注入 `kubeport.scclabs.dev/created-by` 审计注解。
- **高价值管理聚合与排障旁路**：`/v1/capabilities`（11 个算子实时能力探测）、`/v1/overview`、脱敏 `StorageClass` 目录、多卡碎片感知实时 `InstanceType` 槽位（`GET` 聚合视图 + 集群管理员 CRD 写）、时间窗 `ResourceUsage` 用量聚合、8 跳 `ownerReferences` 图 `:logs`/`:exec`/`:diagnose`，以及 `volumes:file-session`（唤醒既有 `FileServer/default` 并签发 WebDAV STS JWT）。

11 个独立 Operator 子项目（`*.scclabs.dev`）在各自仓库自治维护，完整仓库与生态依赖参阅 [`docs/ecosystem.md`](./docs/ecosystem.md)。

Go Module 路径为 `github.com/scclabs/kubeport`（Go 1.26）。

## 架构分层边界

由 `test/boundary` 与 `depguard`（`make lint`）严格强制执行分层隔离：

- `pkg/` — 无状态公共基础库（`wellknown`、`identity`、`kinds`、`version`、`domain/v1`、`domain/compiler`）。**严禁**导入 `apiserver/` 或 `cli/`；其中 `pkg/domain/...` 为零 IO 纯计算包（仅含槽位计算、存储目录脱敏、用量聚合、诊断汇总与 PVC 只读分类），额外**严禁**导入 `k8s.io/client-go`、`net/http`、`os/exec`。
- `apiserver/` — 无状态单集群管理/鉴权/聚合 REST 网关、仅用于能力探测的 CRD Discovery、SharedInformer 只读缓存、白名单 Kubernetes 透传（`k8sproxy/`）、Ed25519 STS、工作负载 `:logs`/`:exec`/`:diagnose` 与内嵌 Inspector。**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`；不得重新引入 `reconciler/`、`ssa/`、`deprecation/` 或业务领域 CRUD 翻译层。
- `vmgw/` — 独立无状态 VictoriaMetrics 租户只读查询网关（本地 JWKS 验签 STS、`/v1/auth/verify` 回调校验 Key、强制 `extra_label=namespace=`、查询护栏）。生产代码**严禁**导入 `apiserver/` 或 `cli/`，仅经 HTTP 访问 `kp-apiserver`（测试可导入 `apiserver/sts` 验证互通）。
- `cli/` — `kpctl` 运维/排障 CLI 与能力自适应 STDIO MCP 服务（`ui`、`apiclient`、`cmd`、`mcp`）。
- `cmd/` — 薄二进制入口（`kp-apiserver`、`kpctl`、`vmgw`），通过链接器注入 `pkg/version.{Version,Commit,BuildDate}`。
- `charts/kubeport/` — 伞状 Helm Chart：部署无状态 `kp-apiserver`、可选 `vmgw`（`vmgw.enabled`）、可选 `tenant-rbac` Impersonation RBAC 及 11 个独立可开关（`<subchart>.enabled`）的算子 Subchart；`ClusterRole` 严禁包含 `secrets`、`rbac.authorization.k8s.io` 或 `leases`。

## 目录结构

```
pkg/
  wellknown/           公共标签/注解/ConfigMap 常量与名称辅助函数
  identity/            API Key / JWT Principal 模型与命名空间作用域校验
  kinds/               内置核心资源与算子能力 Kind 目录（仅供内部能力探测与排障）
  version/             编译注入版本元数据
  domain/v1/           管理/目录/计量/诊断/STS 会话强类型 DTO 与 OpenAPI 3.1 Schema 导出
  domain/compiler/     零 IO 纯函数只读计算核（InstanceType 槽位、StorageClass 脱敏、Usage 聚合、Diagnose 汇总、PVC 消费方识别）
apiserver/
  api/                 统一 HTTP 响应/错误码封装、请求辅助函数与静态 OpenAPI 3.1 构建器
  auth/                Fail-closed 静态 API Key、JWKS JWT 校验与 K8s User Impersonation
  cache/               SharedInformer 只读缓存、/v1/capabilities 能力探针（含全部 11 个子项目）与 8 跳 Pod 拓扑解析
  handlers/            只读目录、用量聚合、8 跳排障（:logs/:exec/:diagnose）与 FileServer STS 会话处理器
  sts/                 Ed25519 STS JWT 签发器与 /.well-known/jwks.json 公钥端点
  k8sproxy/            默认开启的原生 Kubernetes 白名单零翻译透传（GVR/动词表、命名空间隔离、POST 审计注解）
  server/              chi HTTP 路由器、安全响应头与内嵌 inspector.html
cli/
  ui/                  命令行 Flag、~/.kubeport/config.yaml、table/json/yaml 与 KP_AGENT=1 输出
  apiclient/           REST / 流式 / FileServer STS WebDAV 客户端
  cmd/                 Cobra 运维子命令（auth、config、cluster、capabilities、types、storageclass、usage、diagnose、logs、exec、volume session/ls/cp/diagnose、version）
  mcp/                 STDIO MCP 服务（7 个按 /v1/capabilities 自适应过滤的管理/排障工具）
vmgw/                  VictoriaMetrics 命名空间隔离只读查询网关（鉴权缓存、端点白名单、extra_label 注入、范围/点数/并发护栏）
cmd/                   kp-apiserver、kpctl 与 vmgw 入口
charts/kubeport/       伞状 Helm Chart（kp-apiserver + tenant-rbac + 11 个 OCI Subchart）
contracts/             embed.go + crds/：make sync-crds 从锁定子 Chart 提取的原生 CRD 快照，供 OpenAPI 3.1 自动生成与白名单契约校验
test/
  boundary/            包边界约束、去业务逻辑门禁、CRD 契约与 RBAC 最小权限校验测试
  integration/         Fake K8s 端到端管理/聚合/透传/排障集成测试
```

## 日常校验循环

```bash
make fmt        # 全仓库执行 gofmt
make verify     # 强校验 gofmt 干净与 go vet 通过
make build      # 构建 bin/kpctl 与 bin/kp-apiserver
make test       # 运行单元测试、边界测试与集成测试
make lint       # 运行 golangci-lint（含 depguard、gocritic 等规则）
make sync-crds  # 从 charts/kubeport/Chart.yaml 锁定的子 Chart 重新提取 contracts/crds/（需要 helm 与 OCI 凭据）
make verify-crds # 校验 contracts/crds/ 与 Chart.yaml 未漂移
helm dependency build charts/kubeport && helm lint charts/kubeport && helm template kp charts/kubeport >/dev/null
```

本地热加载开发：

```bash
make watch-api  # air 监听 .go/.mod/.sum；inspector.html 磁盘直读并经 /__dev/inspector-meta 自动刷新
curl -s 127.0.0.1:8080/v1/version   # commit 与 git rev-parse --short HEAD 不一致说明仍在跑旧进程
```

## 核心开发约定

- **严禁引入业务逻辑与字段翻译**：不得在 `kp-apiserver` 中新增业务资源 CRUD 处理器、DTO→CRD 编译器、后台 Reconciler、Lease 选主或跨算子投影逻辑。业务能力必须在对应的 `*.scclabs.dev` 子项目中实现，通过 `make sync-crds` 固化契约并在 `apiserver/k8sproxy/rules.go` 登记白名单即可生效。
- **白名单零翻译 REST 聚合与透传（默认开启）**：`--enable-k8s-proxy` 默认 `true`（`api.k8sProxy.enabled=true`），按 `apiserver/k8sproxy` 显式 GVR/动词表转发简洁路径 `/v1/[namespaces/{ns}/]{plural}[/{name}[/status]]` 与原生路径 `/v1/k8s/...`，支持 `application/json`、`application/apply-patch+yaml`、`application/merge-patch+json`、`application/json-patch+json` 与 `application/strategic-merge-patch+json`，不做任何字段翻译。`secrets`、`pods`、`nodes`、`namespaces`、RBAC/准入/证书 API 永不登记；命名空间级读写须显式携带 namespace 并通过 `Principal.AllowsNamespace`（集群管理员可执行跨命名空间 `GET /v1/{plural}` 列表/Watch）；集群级资源与 `AdminWriteOnly` 资源写入仅 `IsClusterAdmin` 放行；仅 `POST` 创建时注入 `kubeport.scclabs.dev/created-by` 审计注解，`PUT`/`PATCH` 严禁覆写原创建者。新增 CRD 必须在该表中显式归类并与自动生成的 OpenAPI 3.1 保持一致（`test/boundary` 强制）。
- **内外部双角色极简接入（仅 `Workspace` 隔离）**：不引入租户 CRD 或命名前缀要求；唯一内部平台与集群管理员使用高权限凭据（`namespaces: ["*"]`）全权管理 `Workspace` 与集群资源，外部客户只分配单个 `Workspace` 并签发绑定该命名空间的受限 Key（如 `namespaces: ["acme"]`）。新增按命名空间授权的代码路径必须走 `Principal.AllowsNamespace`（集群级资源与跨命名空间列表/Watch 仅 `IsClusterAdmin` 放行）。详见 [`docs/external-access.md`](./docs/external-access.md)。
- **严禁暴露 Secret 与 RBAC**：能力探测显式跳过核心 `secrets`、`nodes` 与 RBAC/准入/证书 API；Helm `ClusterRole` 严禁包含 `secrets`、`rbac.authorization.k8s.io` 或 `leases`，关闭 `api.k8sProxy.enabled=false` 时自动回收所有 CRD/PVC 写权限（仅保留 `fileservers` 唤醒心跳 `patch` 与 `pods/exec`）。
- **无裸 `Pod` 路由**：网关不存在可创建、Patch 或删除裸 `Pod` 的路径。排障统一走工作负载的 `:logs`、`:exec`、`:diagnose`，并可用 `?pod=`/`?rank=`/`?replica=` 定位到具体 Pod。
- **Agent 机器模式（`KP_AGENT=1`）**：设置后 `kpctl` 禁用交互提示与 ANSI 色彩，默认输出 `-o json`，并以 `{"code","message","hint","retryable"}` 结构化返回错误。

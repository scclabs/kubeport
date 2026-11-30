# kubeport — 开发与 Agent 指南

`kubeport` 是面向云原生 Kubernetes 与 AI 算力集群的**无状态、零外部数据库**单集群编排 REST API 网关（`kp-apiserver`）、内嵌零构建 OpenAPI 3.1 Inspector（`/` & `/docs`），以及 CLI/MCP 客户端（`kpctl`）。它在保持**零算子 Go 代码依赖**的同时，通过纯函数领域编译器（`pkg/domain/compiler`）、SharedInformer 缓存、分权 Server-Side Apply、Lease 自愈协调器与 N 跳 Owner 图实现开箱即用编排。对外契约是**唯一、强类型、确定性的 Domain API**：不提供动态 CRD 透传、通用集合 CRUD 或多文档 Apply；OpenAPI 3.1 文档完全由 `pkg/domain/v1` DTO 生成，与集群中安装了哪些算子无关。

各独立 Operator 子项目（[`workspace`](https://github.com/scclabs/workspace)、[`devbox`](https://github.com/scclabs/devbox)、[`sshgw`](https://github.com/scclabs/sshgw)、[`fileserver`](https://github.com/scclabs/fileserver)、[`metering`](https://github.com/scclabs/metering)、[`trainjob`](https://github.com/scclabs/trainjob)、[`imgbuild`](https://github.com/scclabs/imgbuild)、[`modelhub`](https://github.com/scclabs/modelhub)、[`infersvc`](https://github.com/scclabs/infersvc)、[`voltrash`](https://github.com/scclabs/voltrash)）在独立仓库中自治维护。完整生态依赖请参阅 [`docs/architecture/ecosystem.md`](./docs/architecture/ecosystem.md)。

Go Module 路径为 `github.com/scclabs/kubeport`（Go 1.26）。

## 架构分层边界

由 `test/boundary` 与 `depguard`（`make lint`）严格强制执行分层隔离：

- `pkg/` — 无状态公共基础库（`wellknown`、`identity`、`kinds`、`version`、`domain/v1`、`domain/compiler`）。**严禁**导入 `apiserver/` 或 `cli/`；其中 `pkg/domain/...` 为零 IO 纯逻辑包，额外**严禁**导入 `k8s.io/client-go`、`net/http`、`os/exec`。
- `apiserver/` — 无状态单集群 Domain REST 网关、仅用于能力探测的 CRD Discovery、SharedInformer 缓存、分权 SSA、Lease 自愈协调器、领域编排处理器、Ed25519 STS、领域工作负载 `:logs`/`:exec`/`:diagnose` 与内嵌 Inspector。**严禁**导入 `cli/` 或 `sigs.k8s.io/controller-runtime`。
- `cli/` — `kpctl` 领域/管理 CLI 与能力自适应 STDIO MCP 服务（`ui`、`apiclient`、`cmd`、`mcp`）。
- `cmd/` — 薄二进制入口（`kp-apiserver`、`kpctl`），通过链接器注入 `pkg/version.{Version,Commit,BuildDate}`。
- `charts/kubeport/` — 伞状 Helm Chart：部署无状态 `kp-apiserver`、可选 `tenant-rbac` Impersonation RBAC 及 10 个独立可开关（`<subchart>.enabled`）的算子 Subchart；`api.rbac.writeAPIGroups` 与 `api.rbac.writeResources` 严禁包含 `secrets` 或 `rbac.authorization.k8s.io`。

## 目录结构

```
pkg/
  wellknown/           公共标签/注解/字段常量与路径规范
  identity/            API Key / JWT Principal 模型与命名空间作用域校验
  kinds/               内置核心资源与算子能力 Kind 目录（仅供内部能力探测）
  version/             编译注入版本元数据
  domain/v1/           产品领域强类型 DTO 与 OpenAPI 3.1 Schema 导出
  domain/compiler/     纯函数多资源编译器与视图投影器（零 IO）
apiserver/
  api/                 统一 HTTP 响应/错误码封装、请求辅助函数与静态 Domain OpenAPI 3.1 构建器
  auth/                Fail-closed 静态 API Key、JWKS JWT 校验与 K8s User Impersonation
  cache/               SharedInformer 实时缓存、/v1/capabilities 能力探针与 N 跳 Pod 拓扑解析
  ssa/                 分权 fieldManager Server-Side Apply 与集群级 Idempotency-Key 执行器
  reconciler/          Lease 选主定时自愈协调器（FileServer 同步等跨资源最终一致性）
  handlers/            产品领域组合 REST 处理器与 :diagnose 4 维诊断聚合器
  sts/                 Ed25519 STS JWT 签发器与 /.well-known/jwks.json 公钥端点
  server/              chi HTTP 路由器、安全响应头与内嵌 inspector.html
cli/
  ui/                  命令行 Flag、~/.kubeport/config.yaml、table/json/yaml 与 KP_AGENT=1 输出
  apiclient/           REST / 流式 / FileServer STS WebDAV 客户端
  cmd/                 Cobra 子命令（capabilities、types、volume、devbox、image、model、train、infer、usage、diagnose、logs、exec 等）
  mcp/                 STDIO MCP 服务（11 个按 /v1/capabilities 与权限自适应过滤的领域工具）
cmd/                   kp-apiserver 与 kpctl 入口
charts/kubeport/       伞状 Helm Chart（kp-apiserver + tenant-rbac + 10 个 OCI Subchart）
test/
  boundary/            包边界约束与构建版本注入校验测试
  integration/         Stateful Fake K8s 端到端组合与退化集成测试
```

## 日常校验循环

```bash
make fmt        # 全仓库执行 gofmt
make verify     # 强校验 gofmt 干净与 go vet 通过
make build      # 构建 bin/kpctl 与 bin/kp-apiserver
make test       # 运行单元测试、边界测试与集成测试
make lint       # 运行 golangci-lint（含 depguard、gocritic 等规则）
helm dependency build charts/kubeport && helm lint charts/kubeport && helm template kp charts/kubeport >/dev/null
```

本地热加载开发：

```bash
make watch-api  # air 监听 .go/.mod/.sum：Go 变更自动重建；inspector.html 由磁盘直读，浏览器经 /__dev/inspector-meta 轮询自动刷新
curl -s 127.0.0.1:8080/v1/version   # commit 字段即二进制对应的 git 版本，与 git rev-parse --short HEAD 不一致说明仍在跑旧进程
```

`.air.apiserver.toml` 通过 `hack/dev-build-apiserver.sh` 构建：注入 `pkg/version` 版本信息，并在 `git pull`/切分支与编译发生竞态时自动重试，避免 air 静默地持续运行半切换源码树产出的旧二进制。

`make watch-api` 优先使用系统中已安装的 `air`（`$AIR` 覆盖 → `PATH` → 常见 Go/Homebrew 安装路径），只有都找不到时才安装固定版本 `$(AIR_VERSION)` 到 `bin/tools/air`；`ensure-air` 还会先创建 `bin/`，因为旧版 air 只对 `tmp_dir` 做非递归 `mkdir`。不能用 `bin/air` 放二进制：那是 air 自己的构建 `tmp_dir`（见 `.air.apiserver.toml`），占用后 air 无法启动。

## 核心开发约定

- **纯 Domain API 边界**：所有业务仅通过 `/v1/namespaces/{namespace}/...` 强类型领域路由编排（`/v1/workspaces/{workspace}/...` 兼容映射）。网关**不暴露** `/v1/raw/...`、`/v1/apply`、`/v1/kinds`、`/v1/schema` 或任意通用集合路由；未知路径统一返回结构化 `404 NOT_FOUND`。新增能力必须进入 `pkg/domain/v1` DTO、`pkg/domain/compiler` 与领域处理器，而不是打开透传后门。
- **集群级幂等与目标一致性**：写入携带 `Idempotency-Key` 时将 `{key, sha256(body), timestamp}` 持久化于目标主资源 annotation（多副本无状态一致）；请求体不一致返回 `409 IDEMPOTENCY_CONFLICT`。指定 `?cluster=` 或 `X-Kubeport-Cluster` 不匹配本网关集群名时拒绝请求。
- **严禁暴露 Secret 与 RBAC**：能力探测显式跳过核心 `secrets`、`nodes` 与 RBAC/准入/证书 API；Helm `ClusterRole` 严禁包含 `secrets` 或 `rbac.authorization.k8s.io`，且写权限必须是精确的领域资源白名单。
- **无裸 `Pod` 路由**：网关不存在可创建、Patch 或删除裸 `Pod` 的路径。排障统一走领域工作负载的 `:logs`、`:exec`、`:diagnose`，并可用 `?pod=`/`?rank=`/`?replica=` 定位到具体 Pod。
- **Agent 机器模式（`KP_AGENT=1`）**：设置后 `kpctl` 禁用交互提示与 ANSI 色彩，默认输出 `-o json`，并以 `{"code","message","hint","retryable"}` 结构化返回错误。

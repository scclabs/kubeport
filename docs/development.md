# 开发指南

## 1. 日常构建与校验

```bash
make fmt           # gofmt 全仓库
make verify        # 校验 gofmt + go vet
make verify-skills # 校验 skills/kubeport/examples 与 contracts/examples.go 及 CRD OpenAPI Schema 无漂移
make web-verify    # 前端 TypeScript 类型检查（tsc --noEmit）
make build         # 构建 web bundle 并产出 bin/kp-apiserver
make test          # 前端单测（bun test）+ Go 单元/边界/Helm RBAC/集成/黑盒 E2E 测试
make test-e2e      # 独立运行黑盒 OS 子进程 + 故障注入 + 崩溃重启 + 前后端全栈联调 E2E 套件
make test-e2e-cluster # 对接真实开发集群（默认 bz1-dev1）运行隔离命名空间零残留 E2E 套件
make lint          # golangci-lint（含 depguard 架构分层边界规则）
```

### CRD 契约与 Helm Chart 校验

```bash
make sync-crds    # 从 Chart.yaml 锁定的子 Chart 重新提取 contracts/crds/（需 helm 与 OCI 凭据）
make verify-crds  # 校验 contracts/crds/ 与 Chart.yaml 无漂移（CI 门禁）
helm dependency build charts/kubeport && helm lint charts/kubeport \
  && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

## 2. 本地直连调试与热加载

```bash
# 生成本地测试 API Key
go run ./cmd/kp-apiserver keygen --user dev-admin --namespaces '*' > keys.yaml

# 启动网关（使用 k8s 开发集群 bz1-dev1）
go run ./cmd/kp-apiserver \
  --cluster-name bz1-dev1 --keys-file ./keys.yaml --listen-addr :8080 \
  --system-namespace kubeport-system --debug
```

- 无鉴权本地调试可显式传入 `--allow-anonymous --debug`。
- 后端热加载：`make watch-api`（`air` 监听 `.go` 文件自动重编译重启）。
- 前端热加载：另开终端运行 `make web-dev`（Vite 代理 `/v1`、`/.well-known`、`/healthz`、`/readyz` 到 `KP_CONSOLE_API`，默认 `http://127.0.0.1:8080`，并在 `/docs` / `#/docs` 提供内嵌 OpenAPI 浏览器）。
- 可通过 `curl -s 127.0.0.1:8080/v1/version` 核对 commit 与 `git rev-parse --short HEAD` 一致。

## 3. 目录结构（10 个精简 Go 包）

```text
pkg/
  wellknown/           公共 *.scclabs.dev 标签、注解与托管对象名常量
  identity/            Principal 四档角色模型、系统保留命名空间护栏、API Key 哈希与作用域校验
  version/             编译期 -ldflags 注入版本信息
  domain/              零 IO 纯函数领域模型、Kind 目录、InstanceType 槽位投影、StorageClass 脱敏、诊断与 OpenAPI Schema
contracts/             embed.go、policy.go、examples.go、crds/：35 个锁定 CRD 快照与统一读写/动作/特性策略表
apiserver/
  api/                 统一 JSON 信封、错误码、请求读取守卫与 OpenAPI 3.1 构建器
  auth/                Workspace SA TokenReview（Informer 零 RPC 校验 + 负缓存）、静态 Key（singleflight 热加载）、JWKS JWT 与 Impersonation
  cache/               裁剪版只读 Informer、O(1) 二级计数/工作空间索引与 8 跳正向归属图（ownergraph.go）
  harbor/              无状态 Harbor v2 客户端（singleflight 目录缓存与无碰撞 kp-<len>-<project>-* Robot 令牌）
  k8sproxy/            双传输池（短请求/Watch）白名单零翻译透传、方法级参数白名单、write-once created-by 护栏与零反射流式 JSON 清洗器
  sts/                 Ed25519 多密钥轮换数据面 STS 签发与 RFC 8037 OKP JWKS
  apiserver.go         网关装配、后台 30s Discovery 异步刷新与优雅停机排空
  router.go            扁平 chi 路由表、安全响应头（严格 CSP script-src 'self'）与内嵌 SPA 静态服务
  guard.go             64 分片认证前源 IP 限流与认证后 Principal 令牌桶 / 并发流守卫
  metrics.go           无锁原子 Prometheus /metrics 导出器
  catalog_handlers.go / troubleshoot_handlers.go / harbor_handlers.go / discovery_openapi.go
web/                   React 19 + Vite 单一 SPA 运维控制台（含 #/docs OpenAPI 3.1 浏览器，经 go:embed 内嵌）
cmd/kp-apiserver/      kp-apiserver 主程序与 keygen 密钥生成子命令
charts/kubeport/       伞状 Helm Chart（含 values.schema.json、最小权限 RBAC 与 APF 租户限流护栏）
skills/kubeport/       随 contracts 同步生成并经 OpenAPI Schema 校验的官方 Agent Skill 与标准 YAML 示例
test/
  boundary/            分层依赖边界、零业务逻辑、Helm 渲染 ClusterRole 最小权限与 Agent 契约门禁
  integration/         Fake K8s 端到端集成与安全回归测试
```

## 4. 研发红线

完整硬性门禁见 [`AGENTS.md`](../AGENTS.md)，核心原则如下：

- **严禁业务逻辑与字段翻译**：不得新增业务资源 CRUD 处理器、DTO→CRD 编译器、后台 Reconciler、Lease 选主或跨算子投影。业务能力在对应子项目实现，经 `make sync-crds` 固化契约并在 `contracts/policy.go` 登记白名单。
- **新增 CRD 显式归类**：所有锁定 CRD 必须在 `contracts/policy.go` 显式归类（可写/只读/管理员可写），并同步维护 `charts/kubeport/templates/apiserver.yaml` 与 `tenant-rbac*.yaml`，否则 `test/boundary` 渲染对比测试立即失败。
- **严禁暴露 Secret、Node 与 RBAC**：探测与透传跳过 `secrets`、`nodes`、RBAC/准入/证书 API；`ClusterRole` 不得含 `nodes`、`secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`。
- **无裸 `Pod` 路由**：排障统一经工作负载 `:logs`/`:exec`/`:diagnose`。
- **`contracts/crds/` 禁止手工编辑**：全部由 `hack/sync-crds.sh` 提取生成。
- **`skills/kubeport/examples/` 禁止手工编辑**：全部由 `make sync-skills` 生成并经 CRD Schema 校验。

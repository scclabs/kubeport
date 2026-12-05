# 开发指南

## 1. 日常构建与校验

```bash
make fmt          # gofmt 全仓库
make verify       # 校验 gofmt + go vet
make web-verify   # 前端 TypeScript 类型检查
make build        # 构建 web bundle 并产出 bin/kpctl、bin/kp-apiserver、bin/vmgw
make test         # 前端单测 + Go 单元/边界/集成测试
make lint         # golangci-lint（含 depguard 边界规则）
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
go run ./cmd/kp-apiserver \
  --cluster-name bz1-dev1 --keys-file ./keys.yaml --listen-addr :8080 \
  --system-namespace kubeport-system --debug
```

- 无鉴权本地调试改用 `--allow-anonymous --debug`。
- 后端热加载：`make watch-api`（air 监听 `.go` 文件；Inspector 磁盘直读并经 `/__dev/inspector-meta` 自动刷新）。
- 前端热加载：另开终端运行 `make web-dev`（Vite 代理 `/v1`、`/docs` 到 `KP_CONSOLE_API`，默认 `http://127.0.0.1:8080`）。
- 可通过 `curl -s 127.0.0.1:8080/v1/version` 核对 commit 与 `git rev-parse --short HEAD` 一致，避免仍在连接旧进程。

## 3. 目录结构

```text
pkg/
  wellknown/           公共标签/注解/ConfigMap 常量
  identity/            Principal 三档角色模型、密码哈希与命名空间作用域校验
  kinds/               内置资源与能力 Kind 目录
  version/             编译注入版本
  domain/v1/           管理/目录/计量/诊断/STS DTO 与 OpenAPI Schema 导出
  domain/compiler/     零 IO 纯函数（槽位、脱敏、用量、诊断、PVC 分类）
apiserver/
  api/                 响应/错误码/请求辅助与静态 OpenAPI 3.1 构建
  auth/                API Key、JWKS JWT、会话令牌与 Impersonation
  cache/               只读缓存、能力探针与 8 跳拓扑
  handlers/            目录、用量、排障与 FileServer 会话
  sts/                 Ed25519 签发与 JWKS
  k8sproxy/            白名单零翻译透传
  server/              chi 路由、安全头、SPA 控制台与内嵌 inspector.html
  apiserver.go         装配与优雅停机
  discovery.go         CRD 能力探测与实时 Schema 刷新
  namespace_scope.go   作用域校验与存在性检查
  kindapi.go           K8s 错误映射
  stream.go / exec.go  日志流与非交互执行
  authverify.go        /v1/auth/verify
  login.go / users.go  密码登录与托管用户注册表
  v1.go                capabilities/STS/JWKS
  http_table.go        路由表装配
  routes.go / queries.go / remote.go  whoami、概览与集群头校验
cli/
  ui/                  配置、输出与 KP_AGENT
  apiclient/           REST/流式/WebDAV 客户端
  cmd/                 Cobra 子命令
  mcp/                 STDIO MCP 服务
vmgw/                  VictoriaMetrics 隔离查询网关
web/                   React 19 + Vite 运维控制台（构建产物经 go:embed 打入 kp-apiserver）
cmd/                   三个二进制入口
charts/kubeport/       伞状 Helm Chart
contracts/             embed.go、policy.go、examples.go、crds/：CRD 快照与读写策略
test/
  boundary/            包边界、去业务逻辑与 RBAC 最小权限门禁
  integration/         Fake K8s 端到端测试
```

## 4. 研发红线

完整硬性门禁见 [`AGENTS.md`](../AGENTS.md)，核心原则如下：

- **严禁业务逻辑与字段翻译**：不得新增业务资源 CRUD 处理器、DTO→CRD 编译器、后台 Reconciler、Lease 选主或跨算子投影。业务能力在对应子项目实现，经 `make sync-crds` 固化契约并在 `contracts/policy.go` 登记白名单。
- **新增 CRD 显式归类**：所有锁定 CRD 必须在 `contracts/policy.go` 显式归类（可写/只读/管理员可写），并同步维护 `charts/kubeport/values.yaml` 与 `tenant-rbac*.yaml`，否则 `test/boundary` 失败。
- **严禁暴露 Secret 与 RBAC**：探测与透传跳过 `secrets`、`nodes`、RBAC/准入/证书 API；`ClusterRole` 不得含 `secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`。
- **无裸 `Pod` 路由**：排障统一经工作负载 `:logs`/`:exec`/`:diagnose`。
- **`contracts/crds/` 禁止手工编辑**：全部由 `hack/sync-crds.sh` 提取生成。
- **Agent 机器模式稳定**：`KP_AGENT=1` 下输出与错误结构保持稳定。

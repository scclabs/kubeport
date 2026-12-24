# AGENTS.md — kubeport 研发红线

完整架构、API、部署与开发指南见 [README.md](./README.md) 与 [docs/](./docs/)。本文件只列出必须无条件遵守的红线与常用命令，`test/boundary` 与 `depguard` 会强制校验。

## 定位

`kubeport`（Go module `github.com/scclabs/kubeport`，Go 1.26）是单集群**纯无状态、零外部数据库、零业务逻辑**的 Operator 伞状发行包、CRD 契约锁、官方 Agent Skill（`skills/kubeport/`）与可选管理/鉴权/聚合网关（`kp-apiserver`）。业务逻辑属于 12 个 `*.scclabs.dev` Operator 子项目，命令行操作收敛至原生 `kubectl` + 各子项目 `kubectl-*` 插件。

## 分层边界

- `pkg/` — 严禁导入 `apiserver/`；`pkg/domain/...` 严禁导入 `k8s.io/client-go`、`net/http`、`os/exec`。
- `apiserver/` — 严禁导入 `sigs.k8s.io/controller-runtime`；不得重建 `reconciler/`、`ssa/`、`deprecation/`；不得重建已退役的 `cli/` 或 `cmd/kpctl/`。
- `cmd/`、`charts/`、`contracts/`、`skills/`、`test/` — 见 [docs/development.md](./docs/development.md)。

## 不可协商的规则

1. **零业务逻辑**：不得新增业务 CRUD 处理器、DTO→CRD 翻译、Reconciler、Lease 选主、跨算子投影。业务能力在子项目实现，经 `make sync-crds` 固化契约。
2. **白名单透传**：新 CRD 必须在 `contracts/policy.go` 显式归类（可写 / 管理员可写 / 只读），否则 `test/boundary` 失败；`apiserver/k8sproxy` 只做零翻译转发。
3. **敏感资源永不出现在探测或透传中**：`secrets`、`nodes`、RBAC/准入/证书 API；Helm `ClusterRole` 严禁 `secrets`、`rbac.authorization.k8s.io`、`leases`、`coordination.k8s.io`。
4. **无裸 `Pod` 路由**：排障只经工作负载 `:logs`/`:exec`/`:diagnose`。
5. **鉴权 fail-closed**：任何新授权路径必须走 `Principal.AllowsNamespace`；集群级与跨命名空间列表/Watch 仅 `IsClusterAdmin()`。
6. **审计注解只写一次**：仅 `POST` 注入 `kubeport.scclabs.dev/created-by`，`PUT`/`PATCH` 绝不覆写。
7. `contracts/crds/` 为生成物，禁止手工编辑。

## 提交前

```bash
make fmt && make verify && make verify-skills && make build && make test && make lint
helm dependency build charts/kubeport && helm lint charts/kubeport \
  && helm template kp charts/kubeport -n kubeport-system >/dev/null
```

改动涉及子 Chart 版本时另跑 `make sync-crds && make verify-crds`。

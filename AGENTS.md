# AGENTS.md — kubeport 研发红线

`kubeport` 是 Kubernetes 原生 AI 算力算子栈的**纯 Helm 伞状发行仓库**，包含：
- `charts/kubeport/`：14 个 `*.scclabs.dev` Operator 子 Chart 的版本锁定与组合配置、租户 APF 护栏（`apf.yaml`）及可选租户 Impersonation ClusterRole（`tenant-rbac*.yaml`）。
- `skills/kubeport/`：官方 AI Agent Skill 文档与示例清单。
- `docs/`：底座运维与架构文档。

## 仓库边界

- **严禁在本仓库重建管理 API Server 或 Web 控制台代码**（`apiserver/`、`web/`、`cmd/`、`pkg/`、`contracts/` 已全部收敛至 `kubeport-platform` / `kp-platform` + `kp-agent`）。
- 业务逻辑归属各自独立的 14 个 Operator 子仓库，本仓库仅负责伞状版本编排与安全底座基线。

## 提交前验证

```bash
helm lint charts/kubeport
helm template kp charts/kubeport -n kubeport-system >/dev/null
helm template kp charts/kubeport -n kubeport-system --set tenantRbac.enabled=true >/dev/null
```

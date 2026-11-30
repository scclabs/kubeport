# KubePort 系统架构总览

`kubeport` 在任意 Kubernetes 集群之上提供轻量级、零外部数据库的无状态领域编排网关（`kp-apiserver`）与 CLI/MCP 客户端（`kpctl`），在源码和编译期与具体基础设施 Operator 完全解耦。

## 三层拓扑架构

1. **客户端与 Agent 层（`kpctl`、MCP、内嵌 Inspector）**：
   - `kpctl` 提供面向开发、存储、构建、模型、训练、推理、计量与排障的开箱即用领域子命令；不存在通用 `get/describe/delete/apply/raw` 透传命令。
   - `kpctl mcp serve` 按 `/v1/capabilities` 与 `/v1/whoami` 运行时能力自适应暴露最多 11 个标准 STDIO MCP 领域工具。
   - 单文件零构建 OpenAPI 3.1 Inspector 直接内嵌运行于 `kp-apiserver` 的 `/` 与 `/docs`，只展示由 `pkg/domain/v1` DTO 生成的强类型 Domain API 规范。
2. **无状态领域编排网关层（`kp-apiserver`）**：
   - **能力自适应与纯函数编译（`apiserver/cache` & `pkg/domain/compiler`）**：启动即通过 SharedInformer 与 Discovery 探测已安装算子与 `workspace-platform` / `StorageClass` 默认配置（`GET /v1/capabilities`）；用户请求在无状态内存中经纯函数编译器展开为一份或多份底层 Kubernetes 资源，并在可选模块缺失时自动降级（如 `voltrash` 禁用时直接物理删卷）或返回 `501 CAPABILITY_DISABLED`。
   - **分权 SSA 与自愈（`apiserver/ssa` & `apiserver/reconciler`）**：不同关注面使用独立 `fieldManager` 执行 Server-Side Apply（例如 GPU→CPU 降配自动干净剥离残留 GPU 字段与 `nodeSelector`/`tolerations`）；由 `Lease` 选主的后台自愈协调器确保跨算子投影（如 `FileServer/default` 挂载清单）最终一致。
   - **集群级幂等与 N 跳诊断**：`Idempotency-Key` 哈希状态随对象 annotation 存储于 Kubernetes，实现多副本无状态重放与冲突拦截（`409 IDEMPOTENCY_CONFLICT`）；通用 N 跳 `ownerReferences` + 标签图驱动 `:logs`、`:exec` 与 `:diagnose` 4 维诊断。
   - **认证、鉴权与纯 Domain 边界**：支持静态 API Key、可信 JWKS Bearer JWT、可选 K8s User Impersonation（`--enable-impersonation`）与命名空间存在的 fail-closed AuthZ；网关只暴露 `/v1/namespaces/{namespace}/...` 强类型领域路由，能力探测过滤 `Secret`、`Node`、RBAC、准入与证书 API。
3. **独立集群执行面（分仓自治 Operator）**：
   - 10 个独立算子（[`workspace`](https://github.com/scclabs/workspace)、[`devbox`](https://github.com/scclabs/devbox)、[`sshgw`](https://github.com/scclabs/sshgw)、[`fileserver`](https://github.com/scclabs/fileserver)、[`metering`](https://github.com/scclabs/metering)、[`trainjob`](https://github.com/scclabs/trainjob)、[`imgbuild`](https://github.com/scclabs/imgbuild)、[`modelhub`](https://github.com/scclabs/modelhub)、[`infersvc`](https://github.com/scclabs/infersvc)、[`voltrash`](https://github.com/scclabs/voltrash)）在各自仓库独立演进，围绕 `*.scclabs.dev/v1alpha1` 及上游组件（Kueue、Kubeflow Trainer、JobSet、LWS、Gateway API、`llm-d`）独立调谐。完整仓库清单请参阅 [子项目与开源生态目录](./ecosystem.md)。

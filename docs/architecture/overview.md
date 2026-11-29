# KubePort 系统架构总览

`kubeport` 在任意 Kubernetes 集群之上提供轻量级、无状态的 HTTP 控制网关（`kp-apiserver`）与 CLI/MCP 客户端（`kpctl`），在源码和编译期与具体工作负载或基础设施 Operator 完全解耦。

## 三层拓扑架构

1. **客户端与 Agent 层（`kpctl`、MCP、内嵌 Inspector）**：
   - `kpctl` CLI 与 `kpctl mcp serve` 通过查询 `/v1/kinds` 和 `/v1/openapi.json`，无需硬编码算子 SDK 即可统一操作集群中已安装的任意 CRD 与核心资源（`Pod`、`Service`、`PersistentVolumeClaim`、`Namespace`、`Event`）。
   - 单文件零构建 OpenAPI 3.1 Inspector 直接内嵌运行于 `kp-apiserver` 的 `/` 与 `/docs` 路径。
2. **无状态网关层（`kp-apiserver`）**：
   - **身份认证（AuthN）**：默认 fail-closed，必须显式配置静态 API Key（`--keys-file`）、可信 JWKS Bearer JWT（`--trusted-jwks-url` / `--trusted-jwt-issuer`）或 `--allow-anonymous`。
   - **命名空间授权（AuthZ）**：基于调用方身份声明（`identity.Principal.AllowedNamespaces()`）严格校验目标命名空间及存在性，越权或目标命名空间不存在即拒绝。
   - **动态发现（Discovery）**：基于 30 秒 TTL 缓存与未知资源按需刷新机制，动态拉取 Kubernetes Discovery 与 OpenAPI v3 目录，自动过滤 `Secret`、`Node`、RBAC、准入 Webhook 与证书 API。
   - **通用动作与诊断观测**：支持 Server-Side Apply（`/v1/namespaces/{ns}/apply`）、`:suspend` / `:unsuspend` / `:scale` 生命周期操作，以及基于 2 跳 `ownerReferences` 与标准标签检索 Pod 的 `:logs` / `:exec`。
3. **独立集群执行面（分仓自治 Operator）**：
   - 各集群算子（[`workspace`](https://github.com/wutz/workspace)、[`devpilot`](https://github.com/wutz/devpilot)、[`sshgateway`](https://github.com/wutz/sshgateway)、[`fileserver`](https://github.com/wutz/fileserver)、[`kubemeter`](https://github.com/wutz/kubemeter)、[`trainpilot`](https://github.com/wutz/trainpilot)、[`imagebuild`](https://github.com/wutz/imagebuild)、[`modeldock`](https://github.com/wutz/modeldock)、[`inferpilot`](https://github.com/wutz/inferpilot)、[`volumetrash`](https://github.com/wutz/volumetrash)）在各自独立仓库中演进，围绕集群 CRD（`*.wutz.dev/v1alpha1`）及上游组件（[Kueue](https://github.com/kubernetes-sigs/kueue)、[LeaderWorkerSet](https://github.com/kubernetes-sigs/lws)、[Gateway API](https://github.com/kubernetes-sigs/gateway-api)、[`llm-d`](https://github.com/llm-d/llm-d)）独立调谐。完整依赖关系与仓库链接请参阅 [子项目与开源生态目录](./ecosystem.md)。

# KubePort 文档索引

本目录包含无状态 `kp-apiserver` API 网关、`kpctl` CLI / MCP 客户端以及 `charts/kubeport` Helm Chart 的全部架构、设计与操作指南：

- 架构设计
  - [系统架构总览](./architecture/overview.md)
  - [子项目与开源生态目录](./architecture/ecosystem.md)
  - [安全与鉴权模型](./architecture/security-and-admission.md)
- 详细设计
  - [API Server、动态发现与客户端设计（`apiserver` & `cli`）](./design/apiserver-and-clients.md)
  - [开箱即用编排网关架构规划与落地方案](./design/out-of-the-box-orchestration-plan.md)
- 部署与集成
  - [单集群部署指南](./deployment/standalone-and-demo.md)
  - [REST API 集成参考（`/v1`）](./deployment/api-integration-reference.md)
- 用户指南
  - [快速上手（`kpctl` & MCP）](./user-guide/quickstart.md)
  - [日志、容器执行与诊断](./user-guide/observability-and-diagnostics.md)

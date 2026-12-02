# KubePort 文档索引

- [架构与领域编排引擎](./architecture.md) — 三层拓扑、纯函数编译器、分域 SSA、8 跳缓存拓扑、Lease 自愈、能力矩阵与元数据契约
- [安全与鉴权模型](./security.md) — Fail-Closed 认证、命名空间隔离、User Impersonation 与敏感资源排除
- [外部公司接入（`ext-*` Workspace 隔离）](./external-access.md) — `excludeNamespaces` 三档 Key、Key 热加载/过期、按调用方限流、审计与 Workspace 开户模板
- [REST API 集成参考（`/v1`）](./api-reference.md) — 幂等性、平台端点与全套产品领域接口
- [`kpctl` CLI 与 MCP 使用指南](./cli-and-mcp.md) — 配置与 `KP_AGENT=1`、领域工作流、4 维诊断/`:logs`/`:exec` 与 STDIO MCP 工具
- [子项目与开源生态目录](./ecosystem.md) — 11 个 `*.scclabs.dev` Operator 与上游云原生生态
- [Helm Chart 部署与本地调试](../charts/kubeport/README.md) — 全栈/纯网关安装、参数说明与 `go run` 本地运行
- [开发与 Agent 规范指南](../AGENTS.md) — 分层边界、日常校验循环与研发红线
- [子项目 CRD 写契约](../contracts/README.md) — `make sync-crds` 从伞状 Chart 锁定的子 Chart 提取原生 CRD Schema，作为内部平台直写的唯一契约
- [方案 C（算子面内聚 + 瘦网关）落地规划](./plan-option-c-thin-gateway.md) — 面向内部平台的原生 CRD 直写、集群内胶水层与瘦网关演进方案

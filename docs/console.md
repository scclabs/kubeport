# Web 控制台与 OpenAPI Inspector

`kp-apiserver` 在 `/` 提供内嵌的高密度运维控制台（`web/`，React 19 + Vite），在 `/docs` 保留 OpenAPI 3.1 Inspector。控制台不引入任何数据库、密码表、服务端会话或业务逻辑，仅消费 [`docs/api.md`](./api.md) 描述的 REST API，并与 `contracts/policy.go` 中的全部 **34 个白名单资源**（33 个 `*.scclabs.dev` CRD + `PersistentVolumeClaim`）1:1 对齐。视觉与组件设计规范见 [`web/DESIGN.md`](../web/DESIGN.md)。

## 核心特性

- **能力与契约 1:1 对齐**：前端资源注册表与 `contracts/policy.go` 逐一锁定（由 `web/test/definitions.test.ts` 单测强制校验），覆盖 `workspace`、`devbox`、`trainjob`、`infersvc`、`imgbuild`、`modelhub`、`datadock`、`voltrash`、`fileserver`、`sshgw`、`metering`、`observability` 全部 12 个子项目与核心 PVC。
- **四档角色感知视图**：根据 `/v1/whoami` 的四档角色（`cluster-admin`、`workspace-admin`、`workspace-member`、`workspace-viewer`）裁剪侧边栏、工作空间切换器、只读权限守卫与「成员与访问授权（`NamespaceAccess`）」入口。
- **完全复用 `workspace` 原生登录与凭证体系**（不自建用户表或密码会话）：
  1. **Workspace Kubeconfig / ServiceAccount Token**：直接粘贴或上传 `kubectl ws platform kubeconfig <admin>`（Tier-1 平台管理员）或 `kubectl ws access kubeconfig -n <ns> <subject>`（Tier-2 空间成员）导出的 kubeconfig YAML/JSON，或粘贴 `kubectl create token` 生成的受管 ServiceAccount JWT；浏览器本地解析上下文与到期时间，网关经 Kubernetes `TokenReview` + 实时 `ServiceAccount` UID / `NamespaceAccess` 状态校验。
  2. **静态 API Key**：`Authorization: Bearer <kp_sk_...>`（用于外部控制面对接或无头脚本）。
  3. **无状态 OIDC Authorization Code + PKCE**：浏览器直连企业 IdP，网关仅按 JWKS 验签；`--oidc-issuer` 与 `--oidc-client-id` 同时非空时登录页展示 OIDC 按钮并通过 `GET /v1/auth/config` 公开（无 client secret）。
  4. **匿名模式**：仅限本地 `--allow-anonymous` 调试。
- **声明式成员与访问管理（`#/users`）**：直接读写 `NamespaceAccess` CRD，管理空间级 `admin` / `runner` / `view` 成员、一键挂起（`suspended`）、一键递增 `revokeNonce` 轮换 ServiceAccount UID 立即吊销历史令牌，以及复制 `kubectl ws` 签发命令。
- **无状态凭证**：凭证仅存于浏览器 `localStorage`，以 `Authorization: Bearer` 发送，不使用 Cookie 或服务端会话。

## 构建与本地开发

```bash
make web-install   # 安装前端依赖（bun.lock）
make web-dev       # 启动 Vite 开发服务器（代理 /v1、/docs 到 KP_CONSOLE_API，默认 http://127.0.0.1:8080）
make web-verify    # TypeScript 类型检查（tsc --noEmit）
make web-test      # 前端单元测试（bun test）
make web-build     # 构建产物至 web/dist/
```

- `make build` 会先构建前端 bundle 再经 `go:embed` 打入 `kp-apiserver` 二进制，`make test` 会先执行 `bun test`。
- 运行时可用 `--console-dir ./web/dist` 从磁盘覆盖内嵌产物，或用 `--enable-console=false` 关闭控制台（纯 API 模式）。

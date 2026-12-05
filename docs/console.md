# Web 控制台与 OpenAPI Inspector

`kp-apiserver` 在 `/` 提供内嵌的高密度运维控制台（`web/`，React 19 + Vite），在 `/docs` 保留 OpenAPI 3.1 Inspector。控制台不引入数据库、会话或业务逻辑，仅消费 [`docs/api.md`](./api.md) 描述的 REST API。视觉与组件设计规范见 [`web/DESIGN.md`](../web/DESIGN.md)。

## 核心特性

- **能力自适应**：`/v1/capabilities` 与 `/v1/openapi.json?installed=true` 决定可见模块、资源与操作；未在 `contracts/policy.go` 白名单中的 CRD 不会出现。
- **角色感知视图**：根据 `/v1/whoami` 的三档角色（`cluster-admin`、`workspace-admin`、`workspace-member`）裁剪侧边栏、工作空间切换器与「管理 → 用户管理」入口。
- **四种登录方式**：
  1. **用户名 + 密码**：托管用户注册表中的账号，经 `POST /v1/auth/login` 换取 Ed25519 会话令牌（默认 12h，改密/删除即时失效）。
  2. **静态 API Key**：`Authorization: Bearer <kp_sk_...>`。
  3. **无状态 OIDC Authorization Code + PKCE**：浏览器直连 IdP，网关仅按 JWKS 验签；`--oidc-issuer` 与 `--oidc-client-id` 同时非空时登录页展示 OIDC 按钮并通过 `GET /v1/auth/config` 公开（无 client secret）；后端验签仍需 `--trusted-jwks-url`，`iss` 默认继承 `--oidc-issuer`。
  4. **匿名模式**：仅限本地 `--allow-anonymous` 调试。
- **无状态凭证**：凭证存于浏览器 `localStorage`，以 `Authorization: Bearer` 发送，不使用 Cookie；OIDC 访问令牌过期时用 refresh token 静默续期。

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

# Web 控制台与可选参考管理面（`kp-apiserver`）

除 12 个自治的 Kubernetes Operator 子项目外，本仓库提供一套**默认关闭（Helm `api.enabled=false`）、作为产品设计参考与单集群可视化排障使用**的纯无状态、零外部数据库、零业务逻辑管理组件（命令行与 AI Agent 操作收敛至原生 `kubectl` + 各子项目 `kubectl-*` 插件 + [`skills/kubeport/SKILL.md`](../skills/kubeport/SKILL.md)）：

| 可选组件 | 职责 |
| --- | --- |
| `kp-apiserver` | 原生 `workspace` ServiceAccount 令牌（`TokenReview` + Informer 零 RPC 实时校验，`Hold` 态降级只读排障）与静态 Key / OIDC / 委派短效 JWT 身份认证、四档角色授权、命名空间隔离、Ed25519 多密钥数据面 STS 签发、白名单零翻译 CRD 聚合与透传、自动 OpenAPI 3.1、脱敏规格/存储目录与 8 跳排障 |
| 内嵌 Web 控制台（`web/`） | 随 `kp-apiserver` 单一 React 19 + Vite SPA 提供运维界面（`/`）与内嵌 OpenAPI 3.1 文档及在线调试器（`/docs`、`#/docs`）；严格遵循 `script-src 'self'` CSP（零内联脚本），支持 `#/auth/callback` 临时会话隔离与 OIDC PKCE + `nonce`，不引入任何数据库、服务端会话或业务逻辑 |

> `kp-apiserver` 不翻译、不校验、不协调任何业务字段，也不包含 Reconciler、Lease 选主或业务 CRUD 层；不启用网关与控制台时，全部 Operator 子项目仍可完全独立运行并通过原生 `kubectl` 管理。

## 1. 按需开启方式

### 开启网关与内嵌 Web 控制台

集群内默认直接复用 `workspace` 子项目的 ServiceAccount `TokenReview` 认证，无需预先创建静态密钥即可开启：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.10.0 \
  --namespace kubeport-system \
  --create-namespace \
  --set api.enabled=true \
  --set api.clusterName=prod-cluster
```

如需供外部控制面或脚本通过静态 API Key 接入，可通过 `kp-apiserver keygen` 生成 `keys.yaml` Secret 并挂载（详见 [`docs/deployment.md`](./deployment.md) 与 [`docs/security.md`](./security.md)）：

```bash
kp-apiserver keygen --user platform-ci --namespaces team-a > keys.yaml
kubectl -n kubeport-system create secret generic kp-api-keys --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.10.0 \
  --namespace kubeport-system \
  --set api.enabled=true \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys
```

### 纯 API 网关模式（关闭前端控制台）

若仅需开放 `/v1/...` HTTP API 供外部平台或脚本调用、不暴露 `/` 控制台与 `/docs` OpenAPI 浏览器，可额外设置 `api.enableConsole=false`（或启动参数 `--enable-console=false`）。

## 2. Web 控制台核心特性

视觉与组件设计规范见 [`web/DESIGN.md`](../web/DESIGN.md)。

- **能力与契约 1:1 对齐**：前端资源注册表与 `contracts/policy.go` 中的全部 **36 个白名单资源**（35 个 `*.scclabs.dev` CRD + `PersistentVolumeClaim`）逐一锁定（由 `web/test/definitions.test.ts` 单测强制校验），覆盖全部 12 个 Operator 子项目与核心 PVC，并按 `/v1/capabilities` 动态感知集群已启用模块。
- **内嵌 OpenAPI 3.1 浏览器（`/docs`、`#/docs`）**：零第三方重型运行时依赖，直接解析 `/v1/openapi.json`（支持 `?installed=true` 过滤已装 CRD），提供标签分组、端点检索、`$ref` Schema 展开、`curl` 代码生成与携带当前登录凭证的在线请求调试器，淘汰独立的双栈 `inspector.html`。
- **原生 CRD 计量视图（`#/metering`）**：前端直接读取并聚合命名空间下的 `ResourceUsageSummary`（自动回退 `ResourceUsage`）无损单位秒记录，零后端自定义 OLAP 接口。
- **四档角色感知与严格会话隔离**：
  1. **Workspace Kubeconfig / ServiceAccount Token**：直接粘贴或上传 `kubectl ws platform kubeconfig` 或 `kubectl ws access kubeconfig` 导出的配置或 ServiceAccount JWT。
  2. **无感跳链临时会话（`#/auth/callback`）**：委派短效 JWT 严格隔离在 `sessionStorage`（永不落盘至 `localStorage`），自动锁定 `lockedNamespace` 作用域并校验 HTTPS 同源 `returnUrl`。
  3. **无状态 OIDC Authorization Code + PKCE + Nonce**：强制校验远程 IdP 端点为 `https:`（仅本地回环开发允许 `http://localhost` / `http://127.0.0.1`）。
  4. **静态 API Key**：`Authorization: Bearer <kp_sk_...>`。
- **按路由懒加载与后台标签页节流**：全部重型视图按需 `React.lazy()` 分包加载；后台隐藏标签页自动暂停 30s 轮询，切回前台即时刷新。

## 3. 前端构建与本地开发

```bash
make web-install   # 安装前端依赖（bun.lock）
make web-dev       # 启动 Vite 开发服务器（代理 /v1、/.well-known、/healthz、/readyz 到 KP_CONSOLE_API）
make web-verify    # TypeScript 类型检查（tsc --noEmit）
make web-test      # 前端单元测试（bun test）
make web-build     # 构建产物至 web/dist/
```

- `make build` 会先构建前端 bundle 再经 `go:embed` 打入 `kp-apiserver` 二进制，`make test` 会先执行 `bun test`。
- 运行时可用 `--console-dir ./web/dist` 从磁盘覆盖内嵌产物，或用 `--enable-console=false` 关闭控制台（纯 API 模式）。

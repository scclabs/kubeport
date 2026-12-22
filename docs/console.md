# Web 控制台与可选参考管理面（`kp-apiserver`、`kpctl`）

除 12 个自治的 Kubernetes Operator 子项目外，本仓库提供一套**默认关闭（Helm `api.enabled=false`）、作为产品设计参考与按需排障使用**的纯无状态、零外部数据库、零业务逻辑管理组件（内部平台与外部客户通常直接对接 `kube-apiserver` 操作原生 CRD）：

| 可选组件 | 职责 |
| --- | --- |
| `kp-apiserver` | 原生 `workspace` ServiceAccount 令牌（`TokenReview`）与静态 Key / OIDC 身份认证、四档角色授权、命名空间隔离、Ed25519 数据面 STS 签发、白名单零翻译 CRD 聚合与透传、自动 OpenAPI 3.1（内嵌运维控制台 `/`、Inspector `/docs`）、脱敏目录/计量聚合与 8 跳排障 |
| 内嵌 Web 控制台（`web/`） | 随 `kp-apiserver` 在 `/` 提供高密度 React 19 + Vite 运维界面，在 `/docs` 提供 OpenAPI 3.1 Inspector；仅消费 [`docs/api.md`](./api.md) 描述的 REST API，不引入任何数据库、服务端会话或业务逻辑 |
| `kpctl` | 对接 `kp-apiserver` 的运维与排障 CLI，并内置能力自适应的 STDIO MCP 服务（详见 [`docs/cli-mcp.md`](./cli-mcp.md)） |

> `kp-apiserver` 不翻译、不校验、不协调任何业务字段，也不包含 Reconciler、Lease 选主或业务 CRUD 层；不启用网关与控制台时，全部 Operator 子项目仍可完全独立运行并通过原生 `kubectl` 管理。

## 1. 按需开启方式

### 开启网关与内嵌 Web 控制台

集群内默认直接复用 `workspace` 子项目的 ServiceAccount `TokenReview` 认证，无需预先创建静态密钥即可开启：

```bash
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --create-namespace \
  --set api.enabled=true \
  --set api.clusterName=prod-cluster
```

如需供外部控制面或脚本通过静态 API Key 接入，可生成 `keys.yaml` Secret 并挂载（详见 [`docs/deployment.md`](./deployment.md) 与 [`docs/security.md`](./security.md)）：

```bash
kpctl auth keygen --user internal-platform --namespaces '*'
kubectl -n kubeport-system create secret generic kp-api-keys --from-file=keys.yaml=./keys.yaml

helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.9.0 \
  --namespace kubeport-system \
  --set api.enabled=true \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys
```

### 纯 API 网关模式（关闭前端控制台）

若仅需开放 `/v1/...` HTTP API 供外部平台或 `kpctl` 调用、不暴露 `/` 控制台与 `/docs` Inspector，可额外设置 `api.enableConsole=false`（或启动参数 `--enable-console=false`）。

## 2. Web 控制台核心特性

视觉与组件设计规范见 [`web/DESIGN.md`](../web/DESIGN.md)。

- **能力与契约 1:1 对齐**：前端资源注册表与 `contracts/policy.go` 中的全部 **36 个白名单资源**（35 个 `*.scclabs.dev` CRD + `PersistentVolumeClaim`）逐一锁定（由 `web/test/definitions.test.ts` 单测强制校验），覆盖全部 12 个 Operator 子项目与核心 PVC，并按 `/v1/capabilities` 动态感知集群已启用模块。
- **四档角色感知视图**：根据 `/v1/whoami` 的四档角色（`cluster-admin`、`workspace-admin`、`workspace-member`、`workspace-viewer`）裁剪侧边栏、工作空间切换器、只读权限守卫与「成员与访问授权（`#/users`）」入口。
- **完全复用 `workspace` 原生登录与凭证体系**（不自建用户表或密码会话）：
  1. **Workspace Kubeconfig / ServiceAccount Token**：直接粘贴或上传 `kubectl ws platform kubeconfig <admin>`（Tier-1 平台管理员）或 `kubectl ws access kubeconfig <subject> -w <ws>`（Tier-2 空间成员）导出的 kubeconfig YAML/JSON，或粘贴 `kubectl create token` 生成的受管 ServiceAccount JWT；浏览器本地解析上下文与到期时间，网关经 Kubernetes `TokenReview` + 实时 `ServiceAccount` UID / 冻结 / 到期与 `Workspace` 状态校验。
  2. **静态 API Key**：`Authorization: Bearer <kp_sk_...>`（用于外部控制面对接或无头脚本）。
  3. **无状态 OIDC Authorization Code + PKCE**：浏览器直连企业 IdP，网关仅按 JWKS 验签；`--oidc-issuer` 与 `--oidc-client-id` 同时非空时登录页展示 OIDC 按钮并通过 `GET /v1/auth/config` 公开（无 client secret）。
  4. **匿名模式**：仅限本地 `--allow-anonymous` 调试。
- **原生访问命令工作台（`#/users`）**：面向集群管理员按目标工作空间、角色（`admin` / `runner` / `edit` / `view`）与主体类型（`ServiceAccount` / OIDC `User`/`Group`）一键生成可复制的 `kubectl ws access` / `kubectl ws platform` 授权、冻结与吊销命令（网关自身始终保持零 K8s `secrets`/RBAC 写权限）。
- **无状态凭证**：凭证仅存于浏览器 `localStorage`，以 `Authorization: Bearer` 发送，不使用 Cookie 或服务端会话。

## 3. 前端构建与本地开发

```bash
make web-install   # 安装前端依赖（bun.lock）
make web-dev       # 启动 Vite 开发服务器（代理 /v1、/docs 到 KP_CONSOLE_API，默认 http://127.0.0.1:8080）
make web-verify    # TypeScript 类型检查（tsc --noEmit）
make web-test      # 前端单元测试（bun test）
make web-build     # 构建产物至 web/dist/
```

- `make build` 会先构建前端 bundle 再经 `go:embed` 打入 `kp-apiserver` 二进制，`make test` 会先执行 `bun test`。
- 运行时可用 `--console-dir ./web/dist` 从磁盘覆盖内嵌产物，或用 `--enable-console=false` 关闭控制台（纯 API 模式）。

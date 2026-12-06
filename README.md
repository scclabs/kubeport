# KubePort（`kp-apiserver`、`kpctl`）

KubePort 是面向单集群 Kubernetes 与 AI 算力 Operator 生态的**纯无状态、零外部数据库、零业务逻辑**管理网关与伞状 Helm 发行包：

| 组件 | 职责 |
| --- | --- |
| `kp-apiserver` | 原生 `workspace` ServiceAccount 令牌（`TokenReview`）与静态 Key / OIDC 身份认证、四档角色授权、命名空间隔离、Ed25519 数据面 STS 签发、白名单零翻译 CRD 聚合与透传、自动 OpenAPI 3.1（内嵌运维控制台 `/`、Inspector `/docs`）、脱敏目录/计量聚合与 8 跳排障 |
| `kpctl` | 运维与排障 CLI，并提供能力自适应的 STDIO MCP 服务 |

所有业务编排、默认值与控制器逻辑均下沉到 12 个独立自治的 `*.scclabs.dev` Operator（以及 `overlay-nri`、`loop-csi` 基础设施组件）中。`kp-apiserver` 不翻译、不校验、不协调任何业务字段，也不包含 Reconciler、Lease 选主或业务 CRUD 层。

## 快速开始

### Helm 部署（伞状 Chart）

```bash
# 1. 生成管理员密钥并写入 Secret（明文仅交付一次）
kpctl auth keygen --user internal-platform --namespaces '*'
kubectl create namespace kubeport-system
kubectl -n kubeport-system create secret generic kp-api-keys --from-file=keys.yaml=./keys.yaml

# 2. 部署网关与默认 6 个发布子项目
helm upgrade --install kp oci://ghcr.io/scclabs/charts/kubeport \
  --version 0.8.0 \
  --namespace kubeport-system \
  --set api.clusterName=prod-cluster \
  --set api.keysSecret=kp-api-keys \
  --wait --timeout 10m
```

### 本地构建与验证

```bash
make fmt && make verify && make web-verify && make build && make test && make lint
```

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [架构与边界](./docs/architecture.md) | 总体架构、职责划分、请求处理链路、8 跳 Owner 拓扑与包边界 |
| [部署指南](./docs/deployment.md) | Helm 伞状 Chart 部署、仅网关模式、完整配置项与 `kp-apiserver` 启动参数 |
| [认证、安全隔离与平台接入](./docs/security.md) | Fail-Closed 认证、`workspace` 两级身份与四档角色、`NamespaceAccess` 声明式成员管理、Impersonation RBAC、内外部平台开户模板 |
| [REST API 参考](./docs/api.md) | 探针/认证/STS、目录与概览、排障与文件会话、33 个锁定 CRD + PVC 聚合与透传策略 |
| [Web 控制台与 Inspector](./docs/console.md) | 内嵌控制台（`/`）、OpenAPI Inspector（`/docs`）、Workspace Kubeconfig/Token 登录与前端开发（设计规范见 [`web/DESIGN.md`](./web/DESIGN.md)） |
| [`kpctl` CLI 与 MCP](./docs/cli-mcp.md) | 配置文件、`KP_AGENT=1` 机器模式、常用排障命令与 7 个 STDIO MCP 工具 |
| [多租户可观测性与指标网关](./docs/observability.md) | `observability` 子项目配置、自建/托管 Grafana 命名空间隔离接入与双栈鉴权 |
| [生态子项目](./docs/ecosystem.md) | 12 个 `*.scclabs.dev` Operator（6 发布 + 6 实验性）与 `overlay-nri` / `loop-csi` 基础设施总览 |
| [开发指南](./docs/development.md) | 日常校验、`sync-crds`、热加载调试、目录结构与架构红线 |

## 生态子项目速览

- **默认开启（6 个）**：[`workspace`](https://github.com/scclabs/workspace)、[`sshgw`](https://github.com/scclabs/sshgw)、[`voltrash`](https://github.com/scclabs/voltrash)、[`devbox`](https://github.com/scclabs/devbox)、[`trainjob`](https://github.com/scclabs/trainjob)、[`infersvc`](https://github.com/scclabs/infersvc)
- **实验性按需开启（6 个）**：[`fileserver`](https://github.com/scclabs/fileserver)、[`imgbuild`](https://github.com/scclabs/imgbuild)、[`modelhub`](https://github.com/scclabs/modelhub)、[`metering`](https://github.com/scclabs/metering)、[`datadock`](https://github.com/scclabs/datadock)、[`observability`](https://github.com/scclabs/observability)
- **独立节点/存储基础设施（2 个）**：[`overlay-nri`](https://github.com/scclabs/overlay-nri)、[`loop-csi`](https://github.com/scclabs/loop-csi)

详见 [生态子项目](./docs/ecosystem.md)。

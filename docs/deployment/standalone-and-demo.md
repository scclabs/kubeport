# 部署指南（二）：Hub 全栈独立部署与演示环境搭建

当您需要将 KubePort 作为**一套完整的企业级多集群 AI 算力平台独立部署交付**，或者在本地快速拉起包含 **Web 控制台、`kp-hub` 多集群网关、`kpctl` CLI 与核心 Operator** 的端到端演示（Demo）环境时，请参考本指南。

> 若您的团队已有自研上层平台、仅需集成底层 Kubernetes Operator 编排引擎，请参阅 [部署指南（一）：核心 Kubernetes Operator 独立部署与外部团队集成](./operator-integration.md)。

## 1. 全栈部署组件拓扑

完整独立部署由两个正交 Helm Chart 组成：

| Helm Chart | 部署目标集群 | 核心运行组件 | 职责边界 |
| :--- | :--- | :--- | :--- |
| `charts/kp-hub` | 中心管控集群 | `kp-hub`（编译期内嵌 React 控制台 `web/`） | 维护 `ManagedCluster` 注册表，提供账号/OIDC/API Key 身份认证、跨可用区可启动库存内存聚合、REST/ConnectRPC 双协议网关及 `:9443` mTLS 反向隧道服务端 |
| `charts/kp-cluster` | 1 至 N 个算力集群 | `kp-operator-core` + `kp-operator-workload`（或 `kp-all-in-one`）、`kp-fileagent`、`kp-cluster-agent` | 执行全部算力 CRD 调谐与物理用量采集；`kp-cluster-agent` 主动外拨至 `kp-hub` 建立 mTLS 反向隧道，算力集群零公网入站端口暴露 |

## 2. 本地一键搭建演示与端到端验证环境

在具备 Docker、Go 1.25+、`kubectl`、`helm` 与 `kind` 的开发主机上，可直接通过仓库内置脚本一键拉起真实环境：

### 2.1 编译全套控制面与客户端二进制

在仓库根目录运行 `make build`，构建流程自动打包 `web/` 前端静态产物内嵌至 `bin/kp-hub`，同时编译生成 `bin/kpctl` 与全部 Operator 镜像入口二进制。

### 2.2 单集群全链路训推闭环演示（`hack/e2e/run.sh`）

执行 `KEEP=1 ./hack/e2e/run.sh` 自动创建多节点 Kind 集群、安装 `charts/kp-cluster`（`allInOne` 模式），并完整跑通核心业务闭环：
1. 初始化 `Workspace/e2e`、`InstanceType/e2e-small` 与 `ResourcePool/e2e`；
2. 在租户命名空间拉起持久化开发机 `DevBox/e2e-box`；
3. 提交 `ImageBuild/e2e-snapshot`（`mode: Snapshot`）将开发机系统盘 `upper/` 增量目录打包追加推送到集群内测试 Registry；
4. 提交 `TrainJob/e2e-train` 运行训练作业直至 `Succeeded`，并部署 `InferService/e2e-serve` 直至健康探针通过；
5. 指定 `KEEP=1` 后集群将保留在本地，便于直接用于交互演示。

### 2.3 多可用区联邦聚合与控制台演示（`hack/e2e/cross-cluster.sh`）

执行 `KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh` 将同时拉起 1 个中心集群（`kp-cc-hub`）与 2 个可用区算力集群（`kp-cc-az1`、`kp-cc-az2`），自动完成跨集群注册与本地端口映射，可直接通过浏览器访问 Web 控制台或通过 `kpctl --cluster` 验证跨区库存查询与租户权限隔离。

## 3. 生产级独立全栈部署流程

### 步骤一：准备中心 `kp-hub` 认证与隧道证书 Secret

`kp-hub` 默认执行 **Fail-Closed（未配置有效认证源时拒绝启动）** 安全策略。在中心集群 `kubeport-system` 命名空间创建三类 Secret：

1. **人类账号 Secret（`kp-hub-accounts`）**：通过 `kpctl account hash --password-stdin` 生成密码的 bcrypt 哈希，在 `accounts.yaml` 中声明用户身份及其关联的 `workspaces` 列表；若对接企业统一身份认证，可在 Chart 中配置 `api.oidc.issuer`、`api.oidc.clientId`、`api.oidc.clientSecretSecret` 与回调根地址 `api.externalURL`。
2. **机器与智能体 API Key Secret（`kp-hub-keys`）**：生成 `kp_sk_` 前缀令牌，仅将其 SHA-256 摘要写入 `keys.yaml`。
3. **mTLS 隧道证书与根私钥 Secret（`kp-hub-tunnel-tls` 与 `kp-hub-ca-key`）**：分别存放隧道服务端 TLS 证书链及用于自动签发集群客户端 CSR 的 CA 私钥。

### 步骤二：部署中心网关 `charts/kp-hub`

1. 在中心集群安装 `charts/kp-cluster/crds/cluster.scclabs.dev_managedclusters.yaml`；
2. 编写 `values-hub.yaml`（开发集群默认约定在 `:7443` 暴露 HTTPS Ingress）：

```yaml
replicaCount: 2

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

api:
  listenAddr: ":8080"
  accountsSecret: "kp-hub-accounts"
  keysSecret: "kp-hub-keys"
  allowAnonymous: false

tunnel:
  enabled: true
  listenAddr: ":9443"
  secretName: "kp-hub-tunnel-tls"
  caKeySecret: "kp-hub-ca-key"

console:
  enabled: true

ingress:
  enabled: true
  className: nginx
  host: hub.kubeport.internal
  port: 7443
  tls:
    enabled: true
    secretName: kp-hub-ingress-tls
```

3. 安装 `kp-hub`：

```console
$ helm upgrade --install kp-hub ./charts/kp-hub \
    --namespace kubeport-system --create-namespace \
    -f values-hub.yaml --wait
```

### 步骤三：接入算力集群（`Tunnel` 或 `Direct` 模式）

- **模式 A：`Tunnel` 反向隧道接入（适用于机房防火墙后方算力集群）**
  1. 执行 `kpctl cluster join --name cn-north-az1 --values join-az1.yaml` 生成含单次有效 Bootstrap Token 的 Helm 配置；
  2. 在目标算力集群运行 `helm upgrade --install kp-cluster ./charts/kp-cluster -n kubeport-system --create-namespace -f join-az1.yaml --wait`，`kp-cluster-agent` 自动在集群本地生成私钥并通过 CSR 换取绑定 `cn-north-az1` SAN 的客户端证书建立长连接隧道。
- **模式 B：`Direct` 专线直连接入（适用于同内网互通集群）**
  在算力集群设置 `agent.enabled=false`，将最小权限 Impersonation `kubeconfig` 存入中心集群 Secret，并创建 `connectMode: Direct` 的 `ManagedCluster` 对象：

```yaml
apiVersion: cluster.scclabs.dev/v1alpha1
kind: ManagedCluster
metadata:
  name: cn-east-az2
spec:
  displayName: "华东二区算力集群"
  region: cn-east
  connectMode: Direct
  kubeConfigSecretRef: cn-east-az2-kubeconfig
  sshGatewayHostPort: ssh.east.kubeport.internal:22
  enabledCapabilities: ["devbox", "train", "infer"]
```

### 步骤四：客户端验证跨区就绪态与可启动库存

```console
$ kpctl auth login --user alice@acme
$ kpctl whoami
$ kpctl cluster list
$ kpctl cluster capacity
```

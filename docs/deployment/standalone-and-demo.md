# 部署指南（二）：Hub 全栈独立部署与演示环境搭建

当您需要将 KubePort 作为**一套完整的企业级多集群 AI 算力平台独立部署交付**，或者在本地快速拉起包含 **Web 控制台、`kp-hub` 聚合网关、`kpctl` CLI 与核心 Operator** 的演示（Demo）环境时，请参考本指南。

> 若您的团队已有自研业务控制台、仅需集成底层 K8s Operator 编排引擎，请参阅 [部署指南（一）：核心 Kubernetes Operator 独立部署与外部团队集成](./operator-integration.md)。

## 1. 全栈部署组件拓扑

完整独立部署由两个标准 Helm Chart 协同组成：

| Helm Chart | 部署位置 | 包含的核心组件 | 核心职责 |
| :--- | :--- | :--- | :--- |
| `charts/kp-hub` | 中心管控集群 | `kp-hub`（含内嵌 React 控制台 `web/`） | 监听 `ManagedCluster` CRD，提供账号/OIDC/API Key 认证、跨集群实时可启动库存缓存、REST/ConnectRPC 双协议网关及 `:9443` mTLS 反向隧道监听端 |
| `charts/kp-cluster` | 1 至 N 个算力集群 | `kp-operator-core` + `kp-operator-workload`（或 `kp-all-in-one`）、`kp-fileagent`、`kp-cluster-agent` | 执行全部算力 CRD 编排与本地计量；`kp-cluster-agent` 主动向 `kp-hub` 建立 mTLS 反向长连接隧道，算力集群无需暴露任何公网入站端口 |

## 2. 本地一键搭建演示与端到端环境

在安装了 Docker、Go 1.25+、`kubectl`、`helm` 与 `kind` 的开发机上，可直接通过仓库内置工具链快速构建并拉起演示环境：

### 2.1 编译全套二进制（含内嵌前端控制台）

在仓库根目录执行 `make build`，构建脚本会自动使用 `bun` 或 `npm` 打包 `web/` 前端静态资源并内嵌至 `bin/kp-hub`，同时产出客户端 `bin/kpctl` 及全套控制器二进制。

### 2.2 单集群全链路训推闭环演示（`hack/e2e/run.sh`）

运行 `KEEP=1 ./hack/e2e/run.sh` 将自动创建双节点 Kind 集群、安装 `charts/kp-cluster`（`allInOne` 模式），并依次验证完整业务流：
1. 创建 `Workspace/e2e`、`InstanceType/e2e-small` 与 `ResourcePool/e2e`；
2. 在租户命名空间启动 `DevBox/e2e-box`；
3. 提交 `ImageBuild/e2e-snapshot`（`mode: Snapshot`）将开发机系统盘 `upper/` 增量层导出推送到集群内镜像仓库（`kp-registry.kubeport-system.svc:5000`）；
4. 提交 `TrainJob/e2e-train` 运行训练命令直至 `Succeeded`，并上线 `InferService/e2e-serve` 直至健康探针就绪；
5. 设置 `KEEP=1` 时，验证通过后保留该集群供交互式演示使用。

### 2.3 多集群联邦聚合与控制台演示（`hack/e2e/cross-cluster.sh`）

运行 `KP_CC_KEEP=1 ./hack/e2e/cross-cluster.sh` 将同时创建 1 个中心集群（`kp-cc-hub`）与 2 个可用区算力集群（`kp-cc-az1`、`kp-cc-az2`），自动完成 `ManagedCluster` 注册与本地端口映射。随后您可直接通过浏览器打开本地映射端口体验 Web 控制台，或通过 `kpctl --cluster kp-cc-az1` 体验跨可用区资源查询与隔离效果。

## 3. 生产级独立全栈部署流程

### 步骤一：配置中心 `kp-hub` 认证源与隧道 TLS 密钥

`kp-hub` 默认采取 **Fail-Closed（拒绝未配置认证源启动）** 策略。在中心管控集群的 `kubeport-system` 命名空间提前准备以下 Kubernetes Secret：

1. **人类用户账号 Secret（`kp-hub-accounts`）**：
   - 使用 `kpctl account hash --password-stdin` 生成密码的 bcrypt 哈希值（避免明文密码进入终端历史记录）；
   - 在 Secret 的 `accounts.yaml` 键中配置账号列表，将用户身份（如 `alice@acme`）关联至授权的 `workspaces` 列表。
   - 如需接入企业单点登录（SSO），可在 Chart `values.yaml` 中配置 `api.oidc.issuer`、`api.oidc.clientId`、`api.oidc.clientSecretSecret` 与 `api.externalURL`（在 OIDC 提供方注册回调路径 `<externalURL>/api/v1/auth/oidc/callback`）。
2. **自动化与 Agent API Key Secret（`kp-hub-keys`）**：
   - 生成前缀为 `kp_sk_` 的随机令牌，计算其 SHA-256 摘要，并写入 Secret 的 `keys.yaml` 键。
3. **mTLS 反向隧道证书 Secret（`kp-hub-tunnel-tls` 与 `kp-hub-ca-key`）**：
   - `kp-hub-tunnel-tls` 包含服务端证书、私钥与根证书 `ca.crt`；
   - `kp-hub-ca-key` 包含根证书私钥，用于支持 `kpctl cluster join` 自动为新接入算力集群签发客户端证书。

### 步骤二：安装中心聚合网关 `charts/kp-hub`

1. 在中心集群应用 `charts/kp-cluster/crds/cluster.scclabs.dev_managedclusters.yaml` CRD；
2. 编写 `values-hub.yaml` 配置 Secret 引用、外部访问地址与 Ingress（开发集群默认约定使用 `:7443` HTTPS 端口）：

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

3. 执行 Helm 安装：

```console
$ helm upgrade --install kp-hub ./charts/kp-hub \
    --namespace kubeport-system --create-namespace \
    -f values-hub.yaml --wait
```

### 步骤三：注册接入算力集群（支持 `Tunnel` 与 `Direct` 双模式）

#### 模式一：`Tunnel` 反向隧道接入（推荐跨机房/防火墙后方算力集群）

1. 使用管理员凭据执行 `kpctl cluster join --name cn-north-az1 --values join-az1.yaml`，生成包含单次有效（1 小时过期）Bootstrap Token 的 Helm 配置文件；
2. 在目标算力集群执行 Helm 安装 `charts/kp-cluster` 并传入 `-f join-az1.yaml`：
   ```console
   $ helm upgrade --install kp-cluster ./charts/kp-cluster \
       --namespace kubeport-system --create-namespace \
       -f join-az1.yaml --wait
   ```
3. 算力集群内的 `kp-cluster-agent` 启动后将在本地生成私钥，仅发送 CSR 至 `kp-hub` 换取绑定 `cn-north-az1` SAN 的客户端证书，建立双向认证的 HTTP/2 反向隧道（后续 Pod 重启直接复用已签发证书，无需重新申请 Token）。

#### 模式二：`Direct` 专线直连接入（适用于同内网互通集群）

当中心集群可直接访问算力集群 APIServer 时，在算力集群安装 `charts/kp-cluster` 时设置 `agent.enabled=false`，将具备 Impersonation 权限的最小权限 `kubeconfig` 保存为中心集群 `kubeport-system` 下的 Secret，并提交如下 `ManagedCluster` 对象：

```yaml
apiVersion: cluster.scclabs.dev/v1alpha1
kind: ManagedCluster
metadata:
  name: cn-east-az2
spec:
  displayName: "华东二区 (L40S 训推池)"
  region: cn-east
  connectMode: Direct
  kubeConfigSecretRef: cn-east-az2-kubeconfig
  sshGatewayHostPort: ssh.east.kubeport.internal:22
  enabledCapabilities: ["devbox", "train", "infer"]
```

### 步骤四：客户端登录与全局健康检查

在研发终端完成登录后，运行以下命令即可核验所有可用区的连接状态、心跳计数及各实例规格实时可启动数量：

```console
$ kpctl auth login --user alice@acme
$ kpctl whoami
$ kpctl cluster list
$ kpctl cluster capacity
```

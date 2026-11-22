# 用户使用指南（三）：交互式开发机（`DevBox`）与轻量工作台（`AICoder`）

本指南介绍如何基于 KubePort 的**算存状态解耦机制**使用交互式开发机（`DevBox`）与纯 CPU 轻量工作台（`AICoder`），在完整保留软件环境的前提下最大化集群加速卡周转效率。

> **接口边界提示**：无论默认单集群（`kp-hub --mode=standalone`）还是多集群联邦扩展（`--mode=fleet`），KubePort **统一通过 `kp-hub`（REST API、`kpctl` CLI 与 Web 控制台）对外提供对接**，底层 Kubernetes Operator 与 CRD 不对外裸露。下文声明式配置示例均通过 `kpctl` 或 `kp-hub` `/v1` API 提交并由控制面自动编排。

## 1. 使用纯 CPU 轻量工作台（`AICoder`）处理非 GPU 前置工作

在进行 Git 仓库整理、小规模数据清洗脚本验证、外部权重同步或命令行编排时，无需申请宝贵的 GPU 节点槽位，可直接在集群纯 CPU 辅助资源池上启动轻量工作台 `AICoder`（其 CPU 与内存占用纳入租户常规物理配额与计量）：

```yaml
apiVersion: devbox.scclabs.dev/v1alpha1
kind: AICoder
metadata:
  name: alice-workbench
  namespace: team-nlp
spec:
  workspace: team-nlp
  resourcePool: cpu-aux
  instanceType: cpu-2c4g
  idleShutdownMinutes: 15
```

若部署了 Web 控制台，可直接从顶栏呼出内嵌在线终端挂载同可用区 `SharedVolume` 准备数据；待数据与代码就绪后再拉起 GPU `DevBox` 执行加速调试，消除 GPU 空等外部网络 I/O 的浪费。

## 2. 开发机全生命周期管理（创建、挂起唤醒、0-GPU 跨规格迁移）

### 2.1 创建与远程接入开发机

```console
# 创建开发机并同步等待 Pod 与 SSH 路由就绪
$ kpctl --workspace team-nlp devbox create llm-lab \
    --pool h800-rdma \
    --instance-type gpu-h800-1x \
    --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
    --system-disk-gib 100 \
    --idle-shutdown 30 \
    --wait

# 查看开发机运行阶段、调度节点与 SSH 网关入口坐标
$ kpctl --workspace team-nlp devbox list

# 通过集群 SSH 网关一键进入终端或远程执行单条诊断命令
$ kpctl --workspace team-nlp devbox ssh llm-lab
$ kpctl --workspace team-nlp devbox ssh llm-lab -- nvidia-smi
```

使用 **VS Code / Cursor Remote-SSH** 时，只需将 `kpctl devbox list` 返回的 `SSHHost` 与 `SSHPort` 配置进本地 SSH Host 条目即可直接远程挂载项目目录断点调试。

### 2.2 三层存储职责分工规范

根据底层存储介质的随机 IOPS 与多机并发读写特征，请按数据属性分层存放：

| 存储层级 | 底层物理介质与生命周期 | 推荐存放内容 | 工程边界约束 |
| :--- | :--- | :--- | :--- |
| **持久化系统盘** | 独立块存储 PVC `{devbox}-system`（`upper/` 增量层，默认 `100GiB`），**挂起、唤醒、跨规格迁移均完整保留**，随 `DevBox` 删除而回收 | Conda / uv 虚拟环境、编译算子库、Shell/IDE 配置、轻量调试源码 | **切勿向系统盘写入数十 GB 权重或大型语料**，保持增量层精简以便秒级快照导出为训练镜像 |
| **共享并行存储 (`SharedVolume`)** | Lustre / GPFS 全闪并行文件系统，同租户跨开发机、训练、推理多节点并发互通 | 基础与微调权重、训练语料、Checkpoint 归档、多机共享工程目录 | 手动挂起开发机前请确认无未刷盘的后台写操作 |
| **个人独占块盘 (`CloudDisk`)** | 高 IOPS RWO 块存储 PVC，删除开发机时默认独立保留（`deleteWithOwner: false`） | 个人长期实验中间产物、海量零碎特征缓存文件 | 同一时刻仅绑定单台实例，重挂至其他实例前需先解绑 |

### 2.3 挂起释放算力与 `0-GPU` 纯 CPU 模式热切换

- **挂起（`stop`）与唤醒（`start`）**：暂停工作时运行 `kpctl --workspace team-nlp devbox stop llm-lab`，控制器立即销毁计算 Pod 将 100% 的 GPU/CPU/内存归还资源池，仅保留 `{devbox}-system` 系统盘；执行 `kpctl --workspace team-nlp devbox start llm-lab` 即可基于同一系统盘原样拉起。
- **跨硬件规格无损热迁移（`resize`）**：在阅读代码、编译 C++/CUDA 扩展或分析实验日志阶段，可将实例直接切换至 `gpu: 0` 的纯 CPU 规格释放加速卡槽位，待需要上卡验证时再一键切回单卡或多卡规格：
  ```console
  # 切换至 0-GPU 纯 CPU 规格释放显卡槽位，保留全部已安装环境
  $ kpctl --workspace team-nlp devbox resize llm-lab --instance-type cpu-0gpu-8c32g

  # 进入模型显存验证阶段，无损切回双卡 GPU 规格
  $ kpctl --workspace team-nlp devbox resize llm-lab --instance-type gpu-h800-2x
  ```
- **空闲自动挂起保护**：`idleShutdownMinutes`（默认 `30` 分钟）在检测到连续无活跃连接超时后自动将实例置为 `Paused`；如需执行无人值守长任务可显式设为 `0`。

## 3. Web 调试端口暴露、`CPUSet` 物理核亲和与仓库免密推送

1. **Jupyter / TensorBoard / Gradio 调试端口路由**：在 `DevBox.spec.extraPorts` 中声明目标端口（如 `[6006, 7860, 8888]`），容器内服务需绑定监听 `0.0.0.0` 以便七层网关代理转发。
2. **容器内有效物理核绑定（`KP_CPUSET`）**：开启 `spec.cpuSet: true` 后，请依据容器内注入的 `KP_CPUSET` 环境变量（解析自 cgroup v2 有效分配核集与 NUMA 亲和拓扑）设置 `OMP_NUM_THREADS` 与 DataLoader `num_workers`，避免误按宿主机总核数创建过多线程引发调度争用。
3. **本租户镜像仓库免交互推送**：开发机默认注入当前租户的 `kubeport-docker-config` 凭据，在容器内可直接向本租户 Harbor 项目推送自定义镜像，无需手工执行登录命令。

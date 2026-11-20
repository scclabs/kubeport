# 用户使用指南（三）：开发机（`DevBox`）与免费 `AICoder` 使用指南

本指南介绍如何高效使用交互式 GPU 开发机与免费 CPU 辅助实例 `AICoder`（产品体验对齐 [算力牛开发机管理](https://docs.neogpu.com/ai-studio/dev-instance/) 与 [AICoder 指南](https://docs.neogpu.com/ai-coder/storage.html)），实现低成本、环境不丢失的交互式模型研发。

## 1. 使用免费 `AICoder` 完成零显卡成本数据准备

在启动按卡计费的 GPU 开发机前，推荐优先使用平台提供的免费 `2C4G` 纯 CPU 实例 **`AICoder`**：
- **Web 控制台快捷打开**：点击控制台顶部导航栏的 **AICoder** 按钮即可呼出内嵌终端抽屉；
- **省卡最佳实践**：
  1. 在 `AICoder` 中挂载同可用区 `SharedVolume`（共享高性能存储）或 `ObjectMount`，下载数十 GB 开源权重与原始数据集；
  2. 数据落盘至共享存储后再开机 GPU 开发机，开发机即可直接零等待读取数据，避免多卡 H800 空转等待公网下载。

声明式创建 `AICoder` 示例：

```yaml
apiVersion: devbox.scclabs.dev/v1alpha1
kind: AICoder
metadata:
  name: alice-coder
  namespace: team-nlp
spec:
  workspace: team-nlp
  resourcePool: free
  instanceType: 2c4g
  idleShutdownMinutes: 15
```

## 2. 开发机全生命周期操作（创建、启停、无卡改配）

### 2.1 创建与登录开发机

```console
# 创建开发机并等待就绪
$ kpctl --workspace team-nlp devbox create llm-lab \
    --pool h800-prod \
    --instance-type gpu-h800-1x \
    --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
    --system-disk-gib 100 \
    --idle-shutdown 30 \
    --wait

# 查看开发机状态、所在节点与 SSH 网关连接端口
$ kpctl --workspace team-nlp devbox list

# 一键通过集群 SSH 网关登录交互式终端（或直接附加单次远程命令）
$ kpctl --workspace team-nlp devbox ssh llm-lab
$ kpctl --workspace team-nlp devbox ssh llm-lab -- nvidia-smi
```

若使用 **VS Code Remote-SSH** 连接，只需将 `kpctl devbox list` 输出的 `SSHHost` 与 `SSHPort` 填入本地 SSH 配置，即可获得完整的远程断点调试体验。

### 2.2 持久化系统盘与存储分层规范

每台开发机配备多层存储空间，请按数据体量合理存放：

| 存储类别 | 底层机制与生命周期 | 推荐存放内容 | 注意事项 |
| :--- | :--- | :--- | :--- |
| **持久化系统盘** | 独立块存储 PVC `{devbox}-system`（`upper/` 可写增量层，默认 `100GiB`），**关机、重启、改配均完整保留**，仅删除开发机时释放 | Conda / uv 虚拟环境、Pip 编译包、SSH/Git 配置、轻量源码 | **请勿在系统盘存放数十 GB 模型权重或大型数据集**，避免保存开发机为镜像时体积超限 |
| **共享高性能存储 (`SharedVolume`)** | 租户级 Lustre / GPFS 并行文件系统，跨开发机、训练、推理全互通 | 大模型权重、训练数据集、Checkpoint 输出、团队共享脚本 | 关机前请确认没有正在向共享存储刷盘的后台写进程 |
| **个人云盘 (`CloudDisk`)** | 个人专用块存储 PVC，同一时刻仅挂载单台开发机，删除开发机时默认保留 | 个人私有实验中间数据、Notebook 草稿 | 卸载或重挂至另一台开发机前请先停止读写进程 |

### 2.3 关机释放算力与「0 卡无卡开机」改配省费技巧

- **手动关机与唤醒**：下班或暂停实验时执行 `kpctl --workspace team-nlp devbox stop llm-lab`，状态变为 `Paused` 后 GPU/CPU 立即释放回资源池停止算力计费；次日执行 `kpctl --workspace team-nlp devbox start llm-lab` 即可原样恢复环境。
- **一键改配（含无卡开机）**：当您只需要编译扩展、编写数据处理脚本或整理实验结果时，可将开发机切换为 `0` 卡纯 CPU 规格（对齐[算力牛无卡开机说明](https://docs.neogpu.com/ai-studio/dev-instance/)），待准备执行 GPU 调试时再切回多卡规格：
  ```console
  # 改配为 0 卡无卡规格省去 GPU 消耗
  $ kpctl --workspace team-nlp devbox resize llm-lab --instance-type cpu-0gpu-8c32g

  # 需要跑 GPU 验证时一键切回 2 卡规格
  $ kpctl --workspace team-nlp devbox resize llm-lab --instance-type gpu-h800-2x
  ```
- **闲时自动关机**：`idleShutdownMinutes`（默认 `30` 分钟）会在实例连续无活跃交互超时后自动挂起为 `Paused`；若需运行长时间后台任务可设为 `0`。

## 3. Web 应用预览、TensorBoard 与容器内性能优化

1. **预览 Web 应用与 TensorBoard**：
   - 在 `DevBox.spec.extraPorts` 中声明待暴露端口（例如 `[6006, 7860]`）；
   - **关键要求**：开发机内启动的 TensorBoard 或 Gradio/Streamlit 服务必须绑定监听 `0.0.0.0`，不能仅监听 `127.0.0.1`（对齐[算力牛 Web 应用预览规范](https://docs.neogpu.com/ai-studio/dev-instance/create-from-elastic-pool.html)）。
2. **容器内可用物理 CPU 核心绑定（`CPUSET`）**：
   - 开启 `spec.cpuSet: true` 进行延迟敏感调试时，请根据实例环境变量中透传的 `CPUSET` 可用核编号搭配 `taskset` 配置 `OMP_NUM_THREADS` 与 DataLoader 并发数，避免按整机核数创建过多工作线程引发上下文切换争抢。
3. **免登录推送自定义镜像**：
   - 开发机已默认注入本租户 Harbor 仓库推送凭证 Secret（`kubeport-docker-config`），容器内可直接使用 `crane` 或构建工具推送镜像至本租户仓库，无需手动执行登录。

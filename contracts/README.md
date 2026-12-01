# contracts — 编译期 CRD 写契约

本目录存放由 [`charts/kubeport/Chart.yaml`](../charts/kubeport/Chart.yaml) 中锁定的子 Chart 版本
自动提取的 `*.scclabs.dev` CustomResourceDefinition 快照，是方案 C（算子面内聚 + 瘦网关）
下内部平台直接 SSA 写原生 CRD 的**唯一契约基线**。

```
charts/kubeport/Chart.yaml        # 锁定 11 个子项目 Chart 版本
        │
        ▼  make sync-crds
contracts/crds/<subchart>/*.yaml  # 每个 CRD 的 openAPIV3Schema 快照
contracts/crds/manifest.yaml      # 子 Chart 版本 → CRD 列表（生成物）
        │
        ├──▶ test/boundary：manifest 版本必须与 Chart.yaml 一致、快照文件必须全部登记
        ├──▶ 内部平台：据此生成 Go/TS 强类型客户端与 JSON Schema
        └──▶ 升级子 Chart 时：先 make sync-crds，再审查 diff 中的破坏性字段变更
```

## 使用

```bash
make sync-crds     # 重新生成（需要 helm；子 Chart 为私有 OCI 包时需先 helm registry login）
make verify-crds   # 校验 contracts/crds/ 是否与 Chart.yaml 漂移（CI 门禁）
```

`contracts/crds/` 下的文件全部由脚本生成，**请勿手工编辑**；任何字段修复都应在对应
`*.scclabs.dev` 子项目仓库完成并发布新 Chart 版本，再更新本仓库的 Chart 依赖并重新同步。

## 与阶段路线的关系

- **Phase 0**：建立本契约与 `make sync-crds` / `make verify-crds` 门禁。
- **Phase 2**：内部平台基于本目录生成 SDK，并把写路径从聚合接口切换到原生 CRD SSA。
- **Phase 3**：网关切瘦后，本目录仍是集群兼容版本基线与升级审查入口。

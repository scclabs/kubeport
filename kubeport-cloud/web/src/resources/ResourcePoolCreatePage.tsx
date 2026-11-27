/**
 * Volcengine Machine Learning Platform (MLP) Full-Page Resource Group
 * (`ResourcePool`) Creation Flow:
 *   - Section 1: Basic Info (`name`, `displayName`, `provisioning` tier, `hotSpareNodes`).
 *   - Section 2: Resource Specs & Network — loads cluster `InstanceType` CRDs as
 *     multi-select visual cards, plus RDMA fabric toggle.
 *   - Section 3: Node Selection & Taints (`nodeSelector` KV + optional `taints`).
 *   - Sticky bottom footer with live configuration summary + Cancel / Create.
 */

import { useEffect, useRef, useState } from "react";
import { createKind, listFull, listSpecPrices, v1CollectionPath, type ProjectedObject } from "../api";
import { useI18n } from "../i18n";
import { notify } from "../toast";
import { Notice, Pill } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet } from "../viewprops";
import { getPath, metaOf, validateName } from "./definitions";

interface SpecCardItem {
  name: string;
  displayName: string;
  gpu: number;
  gpuType: string;
  cpu: number;
  memory: string;
  unitPrice: string;
  currency: string;
  metric: string;
}

interface KVRow {
  key: string;
  value: string;
}

interface TaintRow {
  key: string;
  value: string;
  effect: "NoSchedule" | "PreferNoSchedule" | "NoExecute";
}

const PROVISIONING_TIERS = [
  { id: "ondemand", zh: "按需物理池 (OnDemand)", en: "OnDemand" },
  { id: "shared-devbox", zh: "高密开发机池 (SharedDevBox)", en: "SharedDevBox" },
  { id: "tidal", zh: "潮汐混部池 (Tidal)", en: "Tidal" },
  { id: "iaas-spot", zh: "云竞价实例池 (IaaS Spot)", en: "IaaS Spot" },
] as const;

export function ResourcePoolCreatePage({
  fleet,
  initialCluster,
  onCancel,
  onCreated,
}: {
  fleet: Fleet;
  initialCluster?: string;
  onCancel: () => void;
  onCreated: (created?: ProjectedObject & Record<string, unknown>, targetCluster?: string) => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";

  const clusterOptions = fleet.clusters ?? [];
  const [targetCluster, setTargetCluster] = useState(
    () => initialCluster || clusterOptions[0]?.name || fleet.cluster?.name || "",
  );
  const prevClusterRef = useRef(targetCluster);

  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [displayName, setDisplayName] = useState("");
  const [provisioning, setProvisioning] = useState<string>("ondemand");
  const [rdmaEnabled, setRdmaEnabled] = useState(false);

  const [specs, setSpecs] = useState<SpecCardItem[]>([]);
  const [loadingSpecs, setLoadingSpecs] = useState(true);
  const [selectedSpecs, setSelectedSpecs] = useState<string[]>([]);
  const [customSpecInput, setCustomSpecInput] = useState("");

  const [selectors, setSelectors] = useState<KVRow[]>([]);
  const [taints, setTaints] = useState<TaintRow[]>([]);

  const [formError, setFormError] = useState("");

  useEffect(() => {
    let live = true;
    if (prevClusterRef.current !== targetCluster) {
      prevClusterRef.current = targetCluster;
      setSelectedSpecs([]);
    }
    setLoadingSpecs(true);
    const cl = targetCluster.trim() || undefined;
    Promise.all([
      listFull("instancetypes", undefined, undefined, cl),
      listSpecPrices().catch(() => ({ items: [], total: 0 })),
    ])
      .then(([list, prices]) => {
        if (!live) return;
        const priceByFlavor = new Map<
          string,
          { unitPrice: string; currency: string; metric: string; specific: boolean }
        >();
        for (const r of prices.items ?? []) {
          if (!r.instanceType) continue;
          if (r.cluster && cl && r.cluster !== cl) continue;
          const isSpecific = Boolean(r.cluster && cl && r.cluster === cl);
          const cur = priceByFlavor.get(r.instanceType);
          if (!cur || (isSpecific && !cur.specific)) {
            priceByFlavor.set(r.instanceType, {
              unitPrice: r.unitPrice,
              currency: r.currency || "CNY",
              metric: r.metric,
              specific: isSpecific,
            });
          }
        }
        const parsed: SpecCardItem[] = list
          .map((item) => {
            const m = metaOf(item);
            const cpuRaw = getPath(item, "spec.cpu");
            const gpuRaw = getPath(item, "spec.gpu");
            const pr = priceByFlavor.get(m.name);
            return {
              name: m.name,
              displayName: String(getPath(item, "spec.displayName") ?? ""),
              cpu: typeof cpuRaw === "number" ? cpuRaw : Number(cpuRaw ?? 0) || 0,
              memory: String(getPath(item, "spec.memory") ?? ""),
              gpu: typeof gpuRaw === "number" ? gpuRaw : Number(gpuRaw ?? 0) || 0,
              gpuType: String(getPath(item, "spec.gpuType") ?? ""),
              unitPrice: pr?.unitPrice ?? "",
              currency: pr?.currency ?? "CNY",
              metric: pr?.metric ?? "",
            };
          })
          .filter((s) => Boolean(s.name))
          .sort((a, b) => {
            if (a.gpu !== b.gpu) return b.gpu - a.gpu;
            return a.name.localeCompare(b.name);
          });
        setSpecs(parsed);
      })
      .catch(() => {
        if (live) {
          setSpecs([]);
        }
      })
      .finally(() => {
        if (live) setLoadingSpecs(false);
      });
    return () => {
      live = false;
    };
  }, [targetCluster]);

  const toggleSpec = (specName: string) => {
    setSelectedSpecs((prev) =>
      prev.includes(specName) ? prev.filter((x) => x !== specName) : [...prev, specName],
    );
  };

  const addCustomSpec = () => {
    const trimmed = customSpecInput.trim();
    if (!trimmed) return;
    if (!selectedSpecs.includes(trimmed)) {
      setSelectedSpecs((prev) => [...prev, trimmed]);
    }
    setCustomSpecInput("");
  };

  const buildPayload = (): Record<string, unknown> => {
    const trimmedName = name.trim();
    const payload: Record<string, unknown> = {
      name: trimmedName,
      displayName: displayName.trim() || trimmedName,
      provisioning,
      rdmaEnabled,
    };
    if (selectedSpecs.length > 0) {
      payload.instanceTypes = selectedSpecs;
    }
    const selMap: Record<string, string> = {};
    for (const row of selectors) {
      const k = row.key.trim();
      const v = row.value.trim();
      if (k) selMap[k] = v;
    }
    if (Object.keys(selMap).length > 0) {
      payload.nodeSelector = selMap;
    }
    const cleanTaints = taints
      .filter((t) => t.key.trim() !== "")
      .map((t) => ({
        key: t.key.trim(),
        ...(t.value.trim() ? { value: t.value.trim() } : {}),
        effect: t.effect,
      }));
    if (cleanTaints.length > 0) {
      payload.taints = cleanTaints;
    }
    return payload;
  };

  const submitMutation = useMutation(
    async (req: { payload: Record<string, unknown>; cluster?: string }) =>
      createKind("resourcepools", req.payload, undefined, req.cluster),
    (created, req) => {
      notify(
        zh
          ? `已在 ${req.cluster || "当前集群"} 创建资源组 ${name.trim() || created.name}`
          : `Created ResourcePool ${name.trim() || created.name}${req.cluster ? ` on ${req.cluster}` : ""}`,
        "success",
      );
      onCreated(created, req.cluster);
      onCancel();
    },
  );

  const handleSubmit = () => {
    setFormError("");
    setNameTouched(true);
    if (clusterOptions.length > 0 && !targetCluster.trim()) {
      setFormError(zh ? "请选择目标集群。" : "Target cluster is required.");
      return;
    }
    const err = validateName(name);
    if (err) {
      setFormError(err);
      return;
    }
    if (!displayName.trim()) {
      setFormError(zh ? "请输入资源组显示名称。" : "Display name is required.");
      return;
    }
    const cl = targetCluster.trim() || undefined;
    submitMutation.run(`create resourcepool ${name.trim()}`, {
      payload: buildPayload(),
      cluster: cl,
    });
  };

  const endpointPath = v1CollectionPath("resourcepools");
  const nameErr = nameTouched ? validateName(name) : undefined;
  const provLabel =
    PROVISIONING_TIERS.find((b) => b.id === provisioning)?.[zh ? "zh" : "en"] ?? provisioning;

  return (
    <div className="ve-create-page">
      <div className="ve-create-topbar">
        <div className="row" style={{ gap: 12 }}>
          <button type="button" className="ve-create-back" onClick={onCancel}>
            <span aria-hidden="true">‹</span>
            <span>{zh ? "创建资源组" : "Create Resource Group"}</span>
          </button>
          <span className="ve-endpoint-pill mono">
            POST {endpointPath}
            {targetCluster ? ` · cluster=${targetCluster}` : ""}
          </span>
          {loadingSpecs ? (
            <span className="faint" style={{ fontSize: 12 }}>
              {zh ? "正在加载集群资源规格…" : "Loading cluster resource specs…"}
            </span>
          ) : null}
        </div>
      </div>

      <div className="ve-create-scroll">
        <div className="ve-create-shell">
          {formError ? <Notice kind="error" message={formError} /> : null}
          {submitMutation.error ? (
            <Notice kind="error" message={errorLine(submitMutation.error)} />
          ) : null}

          {/* Section 1: Basic Information */}
          <section className="ve-create-section">
                <h3 className="ve-create-section-title">{zh ? "基础信息" : "Basic Information"}</h3>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "目标集群" : "Target Cluster"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    {clusterOptions.length > 0 ? (
                      <select
                        className="ve-input-wide"
                        value={targetCluster}
                        disabled={submitMutation.pending}
                        onChange={(e) => setTargetCluster(e.target.value)}
                      >
                        {clusterOptions.map((c) => (
                          <option key={c.name} value={c.name}>
                            {c.region ? `[${c.region}] ` : ""}
                            {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                          </option>
                        ))}
                      </select>
                    ) : (
                      <input
                        type="text"
                        className="ve-input-md mono"
                        value={targetCluster}
                        disabled
                        placeholder="local"
                      />
                    )}
                    <div className="field-hint">
                      {zh
                        ? "切换目标集群会同步刷新该集群的整机规格、参考定价与工作空间清单，不影响左侧全局默认集群。"
                        : "Switching target cluster loads that cluster's flavors, pricing, and workspaces without changing the sidebar default."}
                    </div>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "资源组名称" : "Name"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-wide mono"
                      placeholder="gpu-h20-train"
                      value={name}
                      disabled={submitMutation.pending}
                      onChange={(e) => {
                        setName(e.target.value);
                        if (!nameTouched) setNameTouched(true);
                      }}
                    />
                    {nameErr ? (
                      <div className="field-error">{nameErr}</div>
                    ) : (
                      <div className="field-hint">
                        {zh
                          ? "集群级唯一标识，仅支持小写字母、数字和短横线（1–63 位）。"
                          : "Cluster-unique DNS-1123 name (1–63 lowercase alphanumeric or '-')."}
                      </div>
                    )}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "显示名称" : "Display Name"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-wide"
                      placeholder={zh ? "例如：H20 旗舰训练资源组" : "e.g. H20 Training Pool"}
                      value={displayName}
                      disabled={submitMutation.pending}
                      onChange={(e) => setDisplayName(e.target.value)}
                    />
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {zh ? "供给分层" : "Provisioning Tier"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <div className="ve-pill-group">
                      {PROVISIONING_TIERS.map((tier) => (
                        <button
                          key={tier.id}
                          type="button"
                          className={`ve-pill-btn ${provisioning === tier.id ? "active" : ""}`.trim()}
                          onClick={() => setProvisioning(tier.id)}
                        >
                          <span>{zh ? tier.zh : tier.en}</span>
                        </button>
                      ))}
                    </div>
                    <div className="field-hint">
                      {provisioning === "iaas-spot"
                        ? zh
                          ? "仅用于云厂商 Spot 抢占式虚拟机底层节点池（会自动拒绝在线推理服务）；常规可抢占训练/RL 任务可直接复用按需弹性池并在提交任务时勾选 preemptible。"
                          : "Only for cloud-provider Spot VM node pools (rejects online InferServices). Regular preemptible jobs share on-demand capacity via workload preemptible."
                        : provisioning === "shared-devbox"
                          ? zh
                            ? "面向交互式开发机高密度超分混部；节点供给由 Kueue 统一队列与潮汐状态驱动。"
                            : "Optimized for dense interactive DevBox sharing across workspaces."
                          : zh
                            ? "物理节点池按硬件家族与供给形态投影到 Kueue 统一 Cohort（通过 Workspace 配额控制隔离与保底）。"
                            : "Physical pool projected into the cluster Kueue cohort; tenant guarantees are governed by Workspace computeQuotas."}
                    </div>
                  </div>
                </div>
              </section>

              {/* Section 2: Resource Specs & Network */}
              <section className="ve-create-section">
                <div className="ve-create-section-head">
                  <div>
                    <h3 className="ve-create-section-title">
                      {zh ? "实例规格与高速网络" : "Instance Types & Network"}
                    </h3>
                    <p className="ve-create-section-sub">
                      {zh
                        ? "选择当前物理节点池开放调度的实例规格（管理入口：资源 → 实例规格与定价）。"
                        : "Select InstanceTypes offered by this physical pool (managed under Resources → Instance Specs & Pricing)."}
                    </p>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "绑定实例规格" : "Instance Types"}</div>
                  <div className="ve-form-control">
                    {specs.length > 0 ? (
                      <div className="ve-flavor-grid">
                        {specs.map((s) => {
                          const active = selectedSpecs.includes(s.name);
                          return (
                            <button
                              key={s.name}
                              type="button"
                              className={`ve-flavor-card ${active ? "active" : ""}`.trim()}
                              onClick={() => toggleSpec(s.name)}
                            >
                              <div className="ve-flavor-head">
                                <span className="ve-flavor-name mono">{s.name}</span>
                              </div>
                              <div className="ve-flavor-spec">
                                {s.gpu > 0
                                  ? `${s.gpu} × ${s.gpuType || "GPU"}`
                                  : zh
                                    ? "纯 CPU"
                                    : "CPU Only"}
                                {s.cpu ? ` · ${s.cpu}C` : ""}
                                {s.memory ? ` · ${s.memory}` : ""}
                              </div>
                              {s.unitPrice ? (
                                <div className="ve-flavor-spec mono" style={{ marginTop: 2 }}>
                                  {s.unitPrice} {s.currency}/{s.metric || "h"}
                                </div>
                              ) : null}
                            </button>
                          );
                        })}
                      </div>
                    ) : (
                      <div className="ve-empty-inline">
                        {zh
                          ? "当前集群暂无已探测的资源规格，可前往「资源 → 实例规格与定价」查看或手动添加规格名。"
                          : "No probed InstanceTypes yet. Manage specs under Resources → Instance Specs & Pricing or add a spec name below."}
                      </div>
                    )}

                    <div className="row" style={{ gap: 8, marginTop: 10 }}>
                      <input
                        type="text"
                        className="ve-input-md mono"
                        placeholder={zh ? "手动添加规格名，如 gpu-h20-8x" : "Add custom spec name"}
                        value={customSpecInput}
                        onChange={(e) => setCustomSpecInput(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") {
                            e.preventDefault();
                            addCustomSpec();
                          }
                        }}
                      />
                      <button type="button" className="btn btn-sm" onClick={addCustomSpec}>
                        + {zh ? "添加" : "Add"}
                      </button>
                    </div>

                    {selectedSpecs.length > 0 ? (
                      <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 8 }}>
                        {selectedSpecs.map((s) => (
                          <button
                            key={s}
                            type="button"
                            className="ve-chip-btn active mono"
                            onClick={() => toggleSpec(s)}
                            title={zh ? "点击移除" : "Click to remove"}
                          >
                            {s} ×
                          </button>
                        ))}
                      </div>
                    ) : null}
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "高速网络 (RDMA)" : "RDMA Fabric"}</div>
                  <div className="ve-form-control">
                    <label style={{ display: "inline-flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
                      <input
                        type="checkbox"
                        checked={rdmaEnabled}
                        onChange={(e) => setRdmaEnabled(e.target.checked)}
                      />
                      <span>
                        {zh
                          ? "开启 RDMA 高速互联（适用于多机分布式训练与 RL 权重同步）"
                          : "Enable RDMA high-speed fabric for multi-node distributed training & RL"}
                      </span>
                    </label>
                  </div>
                </div>
              </section>

              {/* Section 3: Node Selection & Taints */}
              <section className="ve-create-section">
                <div className="ve-create-section-head">
                  <div>
                    <h3 className="ve-create-section-title">
                      {zh ? "节点选择标签与污点调度" : "Node Selector & Taints"}
                    </h3>
                    <p className="ve-create-section-sub">
                      {zh
                        ? "通过 nodeSelector 将物理节点归入本资源组；留空则匹配兼容该池规格的集群节点。"
                        : "Select physical Kubernetes nodes via nodeSelector; leave empty to match cluster nodes."}
                    </p>
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setSelectors((prev) => [...prev, { key: "", value: "" }])}
                  >
                    + {zh ? "添加节点标签" : "Add Selector"}
                  </button>
                </div>

                {selectors.length > 0 ? (
                  <div className="ve-subtable" style={{ marginBottom: 14 }}>
                    <table className="mac-table">
                      <thead>
                        <tr>
                          <th>{zh ? "标签键 (Key)" : "Label Key"}</th>
                          <th>{zh ? "标签值 (Value)" : "Label Value"}</th>
                          <th style={{ width: 70 }}>{zh ? "操作" : "Action"}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {selectors.map((row, idx) => (
                          <tr key={idx}>
                            <td>
                              <input
                                type="text"
                                className="mono"
                                placeholder="nvidia.com/gpu.product"
                                value={row.key}
                                onChange={(e) =>
                                  setSelectors((prev) =>
                                    prev.map((r, i) => (i === idx ? { ...r, key: e.target.value } : r)),
                                  )
                                }
                              />
                            </td>
                            <td>
                              <input
                                type="text"
                                className="mono"
                                placeholder="NVIDIA-H20-96GB"
                                value={row.value}
                                onChange={(e) =>
                                  setSelectors((prev) =>
                                    prev.map((r, i) => (i === idx ? { ...r, value: e.target.value } : r)),
                                  )
                                }
                              />
                            </td>
                            <td>
                              <button
                                type="button"
                                className="ve-link-action danger"
                                onClick={() => setSelectors((prev) => prev.filter((_, i) => i !== idx))}
                              >
                                {zh ? "移除" : "Remove"}
                              </button>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <div className="row" style={{ gap: 8, flexWrap: "wrap", marginBottom: 14 }}>
                    <span className="muted" style={{ fontSize: 12 }}>
                      {zh ? "快捷预设：" : "Quick presets:"}
                    </span>
                    {[
                      { key: "nvidia.com/gpu.product", value: "NVIDIA-H20-96GB" },
                      { key: "kubeport.scclabs.dev/pool", value: name.trim() || "gpu-pool" },
                    ].map((preset) => (
                      <button
                        key={preset.key}
                        type="button"
                        className="ve-chip-btn mono"
                        onClick={() => setSelectors((prev) => [...prev, preset])}
                      >
                        + {preset.key}
                      </button>
                    ))}
                  </div>
                )}

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "节点污点 (Taints)" : "Node Taints"}</div>
                  <div className="ve-form-control">
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() =>
                        setTaints((prev) => [...prev, { key: "", value: "", effect: "NoSchedule" }])
                      }
                    >
                      + {zh ? "添加污点规则" : "Add Taint"}
                    </button>
                    {taints.length > 0 ? (
                      <div className="ve-subtable" style={{ marginTop: 10 }}>
                        <table className="mac-table">
                          <thead>
                            <tr>
                              <th>Key</th>
                              <th>Value</th>
                              <th>Effect</th>
                              <th style={{ width: 70 }}>{zh ? "操作" : "Action"}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {taints.map((t, idx) => (
                              <tr key={idx}>
                                <td>
                                  <input
                                    type="text"
                                    className="mono"
                                    placeholder="kubeport.scclabs.dev/pool"
                                    value={t.key}
                                    onChange={(e) =>
                                      setTaints((prev) =>
                                        prev.map((r, i) => (i === idx ? { ...r, key: e.target.value } : r)),
                                      )
                                    }
                                  />
                                </td>
                                <td>
                                  <input
                                    type="text"
                                    className="mono"
                                    placeholder="gpu-h20"
                                    value={t.value}
                                    onChange={(e) =>
                                      setTaints((prev) =>
                                        prev.map((r, i) => (i === idx ? { ...r, value: e.target.value } : r)),
                                      )
                                    }
                                  />
                                </td>
                                <td>
                                  <select
                                    value={t.effect}
                                    onChange={(e) =>
                                      setTaints((prev) =>
                                        prev.map((r, i) =>
                                          i === idx
                                            ? {
                                                ...r,
                                                effect: e.target.value as TaintRow["effect"],
                                              }
                                            : r,
                                        ),
                                      )
                                    }
                                  >
                                    <option value="NoSchedule">NoSchedule</option>
                                    <option value="PreferNoSchedule">PreferNoSchedule</option>
                                    <option value="NoExecute">NoExecute</option>
                                  </select>
                                </td>
                                <td>
                                  <button
                                    type="button"
                                    className="ve-link-action danger"
                                    onClick={() => setTaints((prev) => prev.filter((_, i) => i !== idx))}
                                  >
                                    {zh ? "移除" : "Remove"}
                                  </button>
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    ) : null}
                  </div>
                </div>
              </section>
        </div>
      </div>

      <footer className="ve-create-footer">
        <div className="ve-create-summary">
          {targetCluster ? (
            <span className="ve-summary-chip">
              <strong>{zh ? "集群：" : "Cluster: "}</strong>
              <span className="mono">{targetCluster}</span>
            </span>
          ) : null}
          <span className="ve-summary-chip">
            <strong>{zh ? "分层：" : "Tier: "}</strong>
            {provLabel}
          </span>
          <span className="ve-summary-chip">
            <strong>{zh ? "实例规格：" : "Specs: "}</strong>
            {selectedSpecs.length > 0
              ? `${selectedSpecs.length} ${zh ? "项" : "selected"}`
              : zh
                ? "未限定"
                : "Any"}
          </span>
          {rdmaEnabled ? <Pill label="RDMA" tone="live" /> : null}
        </div>
        <div className="row" style={{ gap: 10 }}>
          <button type="button" className="btn" disabled={submitMutation.pending} onClick={onCancel}>
            {zh ? "取消" : "Cancel"}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={submitMutation.pending}
            onClick={handleSubmit}
          >
            {submitMutation.pending
              ? zh
                ? "正在创建…"
                : "Creating…"
              : zh
                ? "立即创建"
                : "Create Resource Group"}
          </button>
        </div>
      </footer>
    </div>
  );
}

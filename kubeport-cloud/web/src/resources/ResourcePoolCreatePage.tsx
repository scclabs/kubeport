/**
 * Volcengine Machine Learning Platform (MLP) Full-Page Resource Group
 * (`ResourcePool`) Creation Flow:
 *   - Section 1: Basic Info (`name`, `displayName`, pool mode cards
 *     `Dedicated` / `SharedDevBox`, billing mode pills).
 *   - Section 2: Resource Specs & Network — loads cluster `InstanceType` CRDs,
 *     prioritizes whole-node ResourceSpecs (`spec.isResourceSpec === true`) as
 *     multi-select visual cards, plus RDMA fabric toggle.
 *   - Section 3: Node Selection & Taints (`nodeSelector` KV + optional `taints`).
 *   - Section 4: Workspace Isolation (shared across all workspaces vs reserved
 *     for selected workspaces).
 *   - Sticky bottom footer with live configuration summary + Cancel / Create.
 */

import { useEffect, useMemo, useRef, useState } from "react";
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
  isResourceSpec: boolean;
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

const BILLING_MODES = [
  { id: "subscription", zh: "包年包月", en: "Subscription" },
  { id: "elastic", zh: "按量弹性", en: "Elastic (Pay-as-you-go)" },
  { id: "spot", zh: "抢占式实例", en: "Spot" },
  { id: "free", zh: "内部免费共享", en: "Free / Shared" },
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
    () => initialCluster || fleet.activeCluster || clusterOptions[0]?.name || fleet.cluster?.name || "",
  );
  const [clusterWorkspaces, setClusterWorkspaces] = useState<string[]>(() => fleet.workspaces);
  const prevClusterRef = useRef(targetCluster);

  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [displayName, setDisplayName] = useState("");
  const [poolMode, setPoolMode] = useState<"Dedicated" | "SharedDevBox">("Dedicated");
  const [billingMode, setBillingMode] = useState<string>("elastic");
  const [billingTouched, setBillingTouched] = useState(false);
  const [rdmaEnabled, setRdmaEnabled] = useState(false);

  const [specs, setSpecs] = useState<SpecCardItem[]>([]);
  const [loadingSpecs, setLoadingSpecs] = useState(true);
  const [selectedSpecs, setSelectedSpecs] = useState<string[]>([]);
  const [showAllSlices, setShowAllSlices] = useState(false);
  const [customSpecInput, setCustomSpecInput] = useState("");

  const [selectors, setSelectors] = useState<KVRow[]>([]);
  const [taints, setTaints] = useState<TaintRow[]>([]);
  const [allocMode, setAllocMode] = useState<"manual" | "auto">("manual");
  const [autoFlavor, setAutoFlavor] = useState("");
  const [autoNodeCount, setAutoNodeCount] = useState(1);

  const [wsScope, setWsScope] = useState<"all" | "selected">("all");
  const [reservedWorkspaces, setReservedWorkspaces] = useState<string[]>([]);

  const [formError, setFormError] = useState("");

  useEffect(() => {
    let live = true;
    if (prevClusterRef.current !== targetCluster) {
      prevClusterRef.current = targetCluster;
      setSelectedSpecs([]);
      setAutoFlavor("");
      setReservedWorkspaces([]);
    }
    setLoadingSpecs(true);
    const cl = targetCluster.trim() || undefined;
    Promise.all([
      listFull("instancetypes", undefined, undefined, cl),
      listSpecPrices().catch(() => ({ items: [], total: 0 })),
      listFull("workspaces", undefined, undefined, cl).catch(() => []),
    ])
      .then(([list, prices, wsObjs]) => {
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
              isResourceSpec: getPath(item, "spec.isResourceSpec") === true,
              unitPrice: pr?.unitPrice ?? "",
              currency: pr?.currency ?? "CNY",
              metric: pr?.metric ?? "",
            };
          })
          .filter((s) => Boolean(s.name))
          .sort((a, b) => {
            if (a.isResourceSpec !== b.isResourceSpec) return a.isResourceSpec ? -1 : 1;
            if (a.gpu !== b.gpu) return b.gpu - a.gpu;
            return a.name.localeCompare(b.name);
          });
        setSpecs(parsed);
        const firstWhole = parsed.find((s) => s.isResourceSpec)?.name ?? parsed[0]?.name ?? "";
        setAutoFlavor((cur) => (cur && parsed.some((s) => s.name === cur) ? cur : firstWhole));

        const parsedWS = wsObjs
          .map((w) => metaOf(w).name)
          .filter(Boolean)
          .sort((a, b) => a.localeCompare(b));
        setClusterWorkspaces(parsedWS.length > 0 ? parsedWS : fleet.workspaces);
      })
      .catch(() => {
        if (live) {
          setSpecs([]);
          setClusterWorkspaces(fleet.workspaces);
        }
      })
      .finally(() => {
        if (live) setLoadingSpecs(false);
      });
    return () => {
      live = false;
    };
  }, [targetCluster, fleet.workspaces]);

  const resourceSpecs = useMemo(() => specs.filter((s) => s.isResourceSpec), [specs]);
  const visibleSpecs = useMemo(() => {
    if (showAllSlices || resourceSpecs.length === 0) return specs;
    return resourceSpecs;
  }, [showAllSlices, resourceSpecs, specs]);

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

  const toggleWorkspace = (ws: string) => {
    setReservedWorkspaces((prev) =>
      prev.includes(ws) ? prev.filter((x) => x !== ws) : [...prev, ws],
    );
  };

  const buildPayload = (): Record<string, unknown> => {
    const trimmedName = name.trim();
    const payload: Record<string, unknown> = {
      name: trimmedName,
      displayName: displayName.trim() || trimmedName,
      mode: poolMode,
      billingMode,
      rdmaEnabled,
    };
    if (selectedSpecs.length > 0) {
      payload.instanceTypes = selectedSpecs;
    }
    if (allocMode === "auto") {
      payload.autoAllocate = {
        instanceType: autoFlavor.trim(),
        nodeCount: Math.max(1, autoNodeCount),
      };
    } else {
      const selMap: Record<string, string> = {};
      for (const row of selectors) {
        const k = row.key.trim();
        const v = row.value.trim();
        if (k) selMap[k] = v;
      }
      if (Object.keys(selMap).length > 0) {
        payload.nodeSelector = selMap;
      }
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
    if (wsScope === "selected" && reservedWorkspaces.length > 0) {
      payload.reservedForWorkspaces = reservedWorkspaces;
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
    if (wsScope === "selected") {
      if (reservedWorkspaces.length === 0) {
        setFormError(
          zh
            ? "指定工作空间独占资源组必须至少选择一个目标工作空间。"
            : "Select at least one workspace for a dedicated resource group.",
        );
        return;
      }
      if (allocMode === "auto") {
        if (!autoFlavor.trim() || autoNodeCount < 1) {
          setFormError(
            zh ? "自动纳管模式必须选择整机规格与目标节点数 (>=1)。" : "Auto-allocate mode requires a flavor and nodeCount >= 1.",
          );
          return;
        }
      } else if (!selectors.some((row) => row.key.trim() !== "")) {
        setFormError(
          zh
            ? "专属工作空间资源组需配置 nodeSelector 规则或切换为「自动纳管空闲节点 (AutoAllocate)」。"
            : "Dedicated workspace pools need at least one nodeSelector or AutoAllocate mode.",
        );
        return;
      }
    }
    const cl = targetCluster.trim() || undefined;
    submitMutation.run(`create resourcepool ${name.trim()}`, {
      payload: buildPayload(),
      cluster: cl,
    });
  };

  const endpointPath = v1CollectionPath("resourcepools");
  const nameErr = nameTouched ? validateName(name) : undefined;
  const billingLabel =
    BILLING_MODES.find((b) => b.id === billingMode)?.[zh ? "zh" : "en"] ?? billingMode;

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
                    {zh ? "资源组类型" : "Pool Mode"}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <div className="ve-flavor-grid">
                      <button
                        type="button"
                        className={`ve-flavor-card ${poolMode === "Dedicated" ? "active" : ""}`.trim()}
                        onClick={() => setPoolMode("Dedicated")}
                      >
                        <div className="ve-flavor-head">
                          <span className="ve-flavor-name">
                            {zh ? "通用独占算力组 (Dedicated)" : "Dedicated Compute Pool"}
                          </span>
                        </div>
                        <div className="ve-flavor-spec">
                          {zh
                            ? "支持开发机、分布式训练、在线推理与强化学习等全部负载类型"
                            : "Supports DevBoxes, TrainJobs, InferServices, and RLJobs"}
                        </div>
                      </button>
                      <button
                        type="button"
                        className={`ve-flavor-card ${poolMode === "SharedDevBox" ? "active" : ""}`.trim()}
                        onClick={() => setPoolMode("SharedDevBox")}
                      >
                        <div className="ve-flavor-head">
                          <span className="ve-flavor-name">
                            {zh ? "共享开发机组 (SharedDevBox)" : "Shared DevBox Pool"}
                          </span>
                        </div>
                        <div className="ve-flavor-spec">
                          {zh
                            ? "面向交互式开发机高密度混部优化，禁止提交重型训练与推理任务"
                            : "Optimized for interactive DevBox packing; disallows training/serving"}
                        </div>
                      </button>
                    </div>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "计费模式" : "Billing Mode"}</div>
                  <div className="ve-form-control">
                    <div className="ve-pill-group">
                      {BILLING_MODES.map((b) => (
                        <button
                          key={b.id}
                          type="button"
                          className={`ve-pill-btn ${billingMode === b.id ? "active" : ""}`.trim()}
                          onClick={() => {
                            setBillingMode(b.id);
                            setBillingTouched(true);
                          }}
                        >
                          <span>{zh ? b.zh : b.en}</span>
                        </button>
                      ))}
                    </div>
                    <div className="field-hint">
                      {billingMode === "spot"
                        ? zh
                          ? "仅用于云厂商 Spot 抢占式虚拟机底层节点池（会自动拒绝在线推理服务）；常规可抢占训练/RL 任务可直接复用按量弹性池并在提交任务时勾选 preemptible。"
                          : "Only for cloud-provider Spot VM node pools (rejects online InferServices). Regular preemptible jobs share elastic/dedicated pools via workload preemptible."
                        : zh
                          ? "专属包节点池推荐「包年包月」；全部工作空间共享的弹性计算池推荐「按量弹性」。"
                          : "Use Subscription for workspace-dedicated nodes and Elastic for cluster-shared pools."}
                    </div>
                  </div>
                </div>
              </section>

              {/* Section 2: Resource Specs & Network */}
              <section className="ve-create-section">
                <div className="ve-create-section-head">
                  <div>
                    <h3 className="ve-create-section-title">
                      {zh ? "资源规格与高速网络" : "Resource Specs & Network"}
                    </h3>
                    <p className="ve-create-section-sub">
                      {zh
                        ? "资源组用于纳管整机节点，默认展示「资源 → 实例规格与定价」中标记为「资源规格」的整机最大规格。"
                        : "Resource groups govern whole-node capacity. Whole-node ResourceSpecs from Resources → Instance Specs & Pricing are highlighted below."}
                    </p>
                  </div>
                  {resourceSpecs.length > 0 && specs.length > resourceSpecs.length ? (
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => setShowAllSlices((v) => !v)}
                    >
                      {showAllSlices
                        ? zh
                          ? "仅看资源规格"
                          : "ResourceSpecs Only"
                        : zh
                          ? `显示全部规格 (${specs.length})`
                          : `Show All (${specs.length})`}
                    </button>
                  ) : null}
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "绑定资源规格" : "Resource Specs"}</div>
                  <div className="ve-form-control">
                    {visibleSpecs.length > 0 ? (
                      <div className="ve-flavor-grid">
                        {visibleSpecs.map((s) => {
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
                                {s.isResourceSpec ? (
                                  <Pill label={zh ? "资源规格" : "ResourceSpec"} tone="live" />
                                ) : null}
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
                          : "No probed ResourceSpecs yet. Manage specs under Resources → Instance Specs & Pricing or add a spec name below."}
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
                      {zh ? "节点分配方式与污点调度" : "Node Allocation & Taints"}
                    </h3>
                    <p className="ve-create-section-sub">
                      {allocMode === "auto"
                        ? zh
                          ? "控制器将自动挑选具备 0 运行中工作负载且匹配整机规格的空闲节点，贴上独占污点与池标签。"
                          : "Controller claims idle nodes with 0 active workloads matching the chosen whole-node flavor."
                        : wsScope === "selected"
                          ? zh
                            ? "手动指定 nodeSelector 标签规则，控制器会自动为匹配节点添加专属独占污点。"
                            : "Select physical Kubernetes nodes via nodeSelector labels; controller syncs exclusive taints."
                          : zh
                            ? "通过 nodeSelector 将物理节点归入本资源组；留空则匹配全部公共共享节点。"
                            : "Select physical Kubernetes nodes via nodeSelector; leave empty to match shared nodes."}
                    </p>
                  </div>
                  {allocMode === "manual" ? (
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => setSelectors((prev) => [...prev, { key: "", value: "" }])}
                    >
                      + {zh ? "添加节点标签" : "Add Selector"}
                    </button>
                  ) : null}
                </div>

                <div className="ve-form-row" style={{ marginBottom: 12 }}>
                  <div className="ve-form-label">{zh ? "节点来源" : "Allocation Mode"}</div>
                  <div className="ve-form-control">
                    <div className="ve-pill-group">
                      <button
                        type="button"
                        className={`ve-pill-btn ${allocMode === "manual" ? "active" : ""}`.trim()}
                        onClick={() => setAllocMode("manual")}
                      >
                        <span>{zh ? "手动标签选择 (nodeSelector)" : "Manual nodeSelector"}</span>
                      </button>
                      <button
                        type="button"
                        className={`ve-pill-btn ${allocMode === "auto" ? "active" : ""}`.trim()}
                        onClick={() => setAllocMode("auto")}
                      >
                        <span>{zh ? "自动纳管空闲节点 (AutoAllocate)" : "AutoAllocate Idle Nodes"}</span>
                      </button>
                    </div>
                  </div>
                </div>

                {allocMode === "auto" ? (
                  <div className="form-grid" style={{ marginBottom: 14 }}>
                    <div className="field">
                      <label>{zh ? "整机资源规格" : "Whole-Node Flavor"}</label>
                      <select value={autoFlavor} onChange={(e) => setAutoFlavor(e.target.value)}>
                        {(resourceSpecs.length > 0 ? resourceSpecs : specs).map((s) => (
                          <option key={s.name} value={s.name}>
                            {s.displayName ? `${s.displayName} (${s.name})` : s.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div className="field">
                      <label>{zh ? "独占节点数" : "Node Count"}</label>
                      <input
                        type="number"
                        min={1}
                        max={64}
                        value={autoNodeCount}
                        onChange={(e) => setAutoNodeCount(Math.max(1, Number(e.target.value) || 1))}
                      />
                    </div>
                  </div>
                ) : null}

                {allocMode === "manual" && selectors.length > 0 ? (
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
                ) : allocMode === "manual" ? (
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
                ) : null}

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

              {/* Section 4: Workspace Isolation */}
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">
                  {zh ? "可见范围与工作空间隔离" : "Workspace Isolation"}
                </h3>

                <div className="ve-form-row">
                  <div className="ve-form-label">{zh ? "授权模式" : "Access Scope"}</div>
                  <div className="ve-form-control">
                    <div className="ve-pill-group">
                      <button
                        type="button"
                        className={`ve-pill-btn ${wsScope === "all" ? "active" : ""}`.trim()}
                        onClick={() => {
                          setWsScope("all");
                          if (!billingTouched) setBillingMode("elastic");
                        }}
                      >
                        <span>{zh ? "全部工作空间共享" : "Shared across all workspaces"}</span>
                      </button>
                      <button
                        type="button"
                        className={`ve-pill-btn ${wsScope === "selected" ? "active" : ""}`.trim()}
                        onClick={() => {
                          setWsScope("selected");
                          if (!billingTouched) setBillingMode("subscription");
                        }}
                      >
                        <span>{zh ? "指定工作空间独占" : "Reserved for specific workspaces"}</span>
                      </button>
                    </div>

                    {wsScope === "selected" ? (
                      <div style={{ marginTop: 10 }}>
                        {clusterWorkspaces.length > 0 ? (
                          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                            {clusterWorkspaces.map((ws) => {
                              const picked = reservedWorkspaces.includes(ws);
                              return (
                                <button
                                  key={ws}
                                  type="button"
                                  className={`ve-chip-btn mono ${picked ? "active" : ""}`.trim()}
                                  onClick={() => toggleWorkspace(ws)}
                                >
                                  {picked ? "✓ " : "+ "}
                                  {ws}
                                </button>
                              );
                            })}
                          </div>
                        ) : (
                          <div className="muted" style={{ fontSize: 12 }}>
                            {zh ? "目标集群暂无可选工作空间。" : "No workspaces available on target cluster."}
                          </div>
                        )}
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
            <strong>{zh ? "模式：" : "Mode: "}</strong>
            {poolMode}
          </span>
          <span className="ve-summary-chip">
            <strong>{zh ? "计费：" : "Billing: "}</strong>
            {billingLabel}
          </span>
          <span className="ve-summary-chip">
            <strong>{zh ? "资源规格：" : "Specs: "}</strong>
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

/**
 * Volcengine Machine Learning Platform (MLP) Unified Full-Page Creation View
 * for all KubePort resources (queues, storage, models, datasets, images,
 * gateways, sandboxes, RL jobs, benchmarks, etc.):
 *   - Top back-nav header (`‹ 创建{资源}` + `POST /v1/...` pill)
 *   - Clean white `.ve-create-section` cards with blue left-accent titles
 *   - 2-column `.ve-form-row` layout (`152px` label + Volcengine control: pill groups
 *     for short selects, live cluster lookup dropdowns, toggle checkboxes)
 *   - Sticky `.ve-create-footer` with target scope summary + Cancel / Create.
 */

import { useEffect, useMemo, useState } from "react";
import {
  createKind,
  getKind,
  listFull,
  v1CollectionPath,
  type ApplyResult,
  type ManagedCluster,
  type ProjectedObject,
} from "../api";
import { useI18n } from "../i18n";
import { translateDescription, translateFieldLabel } from "../fieldLabels";
import { notify } from "../toast";
import { Notice } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import {
  buildApiPayload,
  getPath,
  initialFormValues,
  metaOf,
  validateName,
  type FieldDef,
  type LookupSource,
  type ResourceDef,
} from "./definitions";

interface LookupOption {
  value: string;
  label: string;
}

const CLUSTER_LOCAL_ASSET_KINDS = new Set([
  "clouddisks",
  "sharedvolumes",
  "objectmounts",
  "queues",
  "httpgateways",
  "sshgateways",
  "clusterimages",
  "imageregistries",
  "imagerepositories",
  "imagebuilds",
  "models",
  "modelversions",
  "datasets",
  "datasetversions",
]);

export function ResourceCreatePage({
  def,
  workspace,
  workspaces,
  clusters,
  initialCluster,
  defaultValues,
  lockedFields,
  onCancel,
  onCreated,
}: {
  def: ResourceDef;
  workspace: string;
  workspaces: string[];
  clusters?: ManagedCluster[];
  initialCluster?: string;
  defaultValues?: Record<string, string | boolean>;
  lockedFields?: string[];
  onCancel: () => void;
  onCreated: (created?: ProjectedObject | ApplyResult, targetCluster?: string) => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.kind);
  const clusterOptions = useMemo(() => clusters ?? [], [clusters]);
  const isMultiClusterWs = def.id === "workspaces" && clusterOptions.length > 1;
  const [name, setName] = useState("");
  const [targetWs, setTargetWs] = useState(() => workspace || workspaces[0] || "");
  const [targetCluster, setTargetCluster] = useState(
    () => initialCluster || clusterOptions[0]?.name || "",
  );
  const [selectedClusters, setSelectedClusters] = useState<string[]>(() =>
    initialCluster ? [initialCluster] : clusterOptions.map((c) => c.name),
  );
  const [values, setValues] = useState<Record<string, string | boolean>>(() => ({
    ...initialFormValues(def),
    ...(defaultValues ?? {}),
  }));
  const [formError, setFormError] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [lookups, setLookups] = useState<Partial<Record<LookupSource, LookupOption[]>>>({});
  const [loadingLookups, setLoadingLookups] = useState(false);
  const defaultsKey = JSON.stringify(defaultValues ?? {});

  useEffect(() => {
    setName("");
    setTargetWs(workspace || workspaces[0] || "");
    setTargetCluster(initialCluster || clusterOptions[0]?.name || "");
    setSelectedClusters(initialCluster ? [initialCluster] : clusterOptions.map((c) => c.name));
    setValues({
      ...initialFormValues(def),
      ...(defaultValues ?? {}),
    });
    setFormError("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [def.id, workspace, workspaces, initialCluster, defaultsKey]);

  useEffect(() => {
    if (!targetCluster && clusterOptions.length > 0) {
      setTargetCluster(initialCluster || clusterOptions[0].name);
    }
    if (def.id === "workspaces" && clusterOptions.length > 1 && selectedClusters.length === 0) {
      setSelectedClusters(initialCluster ? [initialCluster] : clusterOptions.map((c) => c.name));
    }
  }, [clusterOptions, initialCluster, targetCluster, def.id, selectedClusters.length]);

  const effectiveCluster = (isMultiClusterWs ? selectedClusters[0] : targetCluster)?.trim() || undefined;

  const neededLookups = useMemo(() => {
    const set = new Set<LookupSource>();
    for (const f of def.fields) {
      if (f.lookup) set.add(f.lookup);
    }
    return [...set];
  }, [def]);

  useEffect(() => {
    if (neededLookups.length === 0) {
      setLookups({});
      setLoadingLookups(false);
      return;
    }
    let live = true;
    setLoadingLookups(true);
    const scope = targetWs || workspace || undefined;
    const wsPromise =
      scope && (neededLookups.includes("httpgateways") || neededLookups.includes("sshgateways"))
        ? getKind("workspaces", scope, effectiveCluster).catch(() => null)
        : Promise.resolve(null);
    const lookupsPromise = Promise.all(
      neededLookups.map(async (src): Promise<[LookupSource, Array<Record<string, unknown>>]> => {
        try {
          const namespacedLookup =
            src === "sandboxpools" || src === "models" || src === "datasets" || src === "queues";
          const items = await listFull(
            src,
            namespacedLookup ? scope : undefined,
            undefined,
            effectiveCluster,
          );
          return [src, items];
        } catch {
          return [src, []];
        }
      }),
    );
    Promise.all([wsPromise, lookupsPromise])
      .then(([wsObj, entries]) => {
        if (!live) return;
        const gwAccessMode =
          wsObj && typeof wsObj === "object"
            ? String(getPath(wsObj, "spec.network.gatewayAccessMode") ?? "Shared")
            : "Shared";
        const next: Partial<Record<LookupSource, LookupOption[]>> = {};
        for (const [src, rawItems] of entries) {
          const filtered =
            src === "httpgateways" || src === "sshgateways"
              ? rawItems.filter((item) => {
                  const tenancy = String(getPath(item, "spec.tenancyMode") ?? "Shared");
                  const gwWs = String(getPath(item, "spec.workspace") ?? "");
                  if (gwAccessMode === "Dedicated") {
                    return tenancy === "Dedicated" && (!scope || gwWs === scope);
                  }
                  if (tenancy === "Dedicated") {
                    return !scope || gwWs === scope;
                  }
                  const allowedRaw = getPath(item, "spec.allowedWorkspaces");
                  const allowed = Array.isArray(allowedRaw) ? allowedRaw.map(String).filter(Boolean) : [];
                  return allowed.length === 0 || !scope || allowed.includes(scope);
                })
              : rawItems;
          next[src] = filtered.map((item) => {
            const m = metaOf(item);
            if (src === "clusterimages") {
              const img = String(getPath(item, "spec.image") ?? "");
              const disp = String(getPath(item, "spec.displayName") ?? m.name);
              return { value: img || m.name, label: img ? `${disp} (${img})` : disp };
            }
            const disp = getPath(item, "spec.displayName");
            return {
              value: m.name,
              label: disp ? `${m.name} · ${String(disp)}` : m.name,
            };
          });
        }
        setLookups(next);
      })
      .finally(() => {
        if (live) setLoadingLookups(false);
      });
    return () => {
      live = false;
    };
  }, [neededLookups, targetWs, workspace, effectiveCluster]);

  const submitForm = useMutation(
    async (payload: { body: Record<string, unknown>; ws?: string; clusters: string[] }) => {
      if (isMultiClusterWs && payload.clusters.length > 0) {
        const results = await Promise.allSettled(
          payload.clusters.map((cl) => createKind(def.id, payload.body, undefined, cl)),
        );
        let firstCreated: (ProjectedObject & Record<string, unknown>) | undefined;
        let firstCluster: string | undefined;
        const failures: string[] = [];
        results.forEach((res, idx) => {
          const cl = payload.clusters[idx];
          if (res.status === "fulfilled") {
            if (!firstCreated) {
              firstCreated = res.value;
              firstCluster = cl;
            }
          } else {
            failures.push(`${cl}: ${errorLine(res.reason)}`);
          }
        });
        if (!firstCreated) {
          throw new Error(failures.join(" · ") || "Workspace creation failed");
        }
        return { created: firstCreated, targetCluster: firstCluster, failures };
      }
      const cl = payload.clusters[0] || undefined;
      const created = await createKind(def.id, payload.body, payload.ws, cl);
      return { created, targetCluster: cl, failures: [] as string[] };
    },
    (res) => {
      if (res.failures.length > 0) {
        setFormError(
          zh
            ? `部分集群创建失败：${res.failures.join(" · ")}`
            : `Failed on some clusters: ${res.failures.join(" · ")}`,
        );
        notify(
          zh ? `已创建于部分集群 (${name.trim()})` : `Partially created ${def.kind} ${name.trim()}`,
          "info",
        );
        onCreated(res.created, res.targetCluster);
        return;
      }
      notify(t("drawer.createdToast", { kind: def.kind, name: name.trim() }), "success");
      onCreated(res.created, res.targetCluster);
      onCancel();
    },
  );

  const nameError = nameTouched ? validateName(name, locale) : undefined;
  const endpointPath = v1CollectionPath(
    def.id,
    def.namespaced ? targetWs.trim() || "{workspace}" : undefined,
  );

  const handleSubmit = () => {
    setFormError("");
    setNameTouched(true);
    if (isMultiClusterWs && selectedClusters.length === 0) {
      setFormError(zh ? "请至少选择一个目标集群。" : "Select at least one target cluster.");
      return;
    }
    if (!isMultiClusterWs && clusterOptions.length > 0 && !targetCluster.trim()) {
      setFormError(zh ? "请选择目标集群。" : "Target cluster is required.");
      return;
    }
    if (def.id === "imagebuilds") {
      const mode = String(values.mode ?? "BuildKit");
      if (mode === "BuildKit" && !String(values["buildContext.gitURL"] ?? "").trim()) {
        setFormError(
          zh ? "BuildKit 构建需要填写构建上下文 Git URL。" : "Context Git URL is required in BuildKit mode.",
        );
        return;
      }
      if (mode === "BaseImageScript") {
        if (!String(values.baseImage ?? "").trim() || !String(values.buildScript ?? "").trim()) {
          setFormError(
            zh
              ? "BaseImageScript 模式需要同时填写基础镜像与构建脚本。"
              : "Base image and Build script are required in BaseImageScript mode.",
          );
          return;
        }
      }
      if (mode === "Import" && !String(values.baseImage ?? "").trim()) {
        setFormError(zh ? "Import 模式需要填写外部源镜像。" : "Base image is required in Import mode.");
        return;
      }
      if ((mode === "Commit" || mode === "Snapshot") && !String(values.sourceRef ?? "").trim()) {
        setFormError(zh ? `${mode} 模式需要填写源开发机名称。` : `Source ref is required in ${mode} mode.`);
        return;
      }
    }
    const ws = def.namespaced ? targetWs.trim() : undefined;
    const { payload, error } = buildApiPayload(def, name, ws ?? "", values, locale);
    if (error || !payload) {
      setFormError(error ?? (zh ? "表单配置无效" : "Invalid form"));
      return;
    }
    const targetClusters = isMultiClusterWs
      ? selectedClusters
      : targetCluster.trim()
        ? [targetCluster.trim()]
        : [];
    submitForm.run(`created ${name.trim()}`, { body: payload, ws, clusters: targetClusters });
  };

  const busy = submitForm.pending;
  const apiErr = submitForm.error;

  const visibleFields = def.fields.filter((f) => !f.showWhen || f.showWhen(values));
  const displayNameField = visibleFields.find((f) => f.path === "displayName");
  const configFields = visibleFields.filter((f) => f.path !== "displayName");

  const renderFieldRow = (field: FieldDef) => {
    const val = values[field.path];
    const locked = Boolean(lockedFields?.includes(field.path));
    const opts = field.lookup ? lookups[field.lookup] ?? [] : [];
    const labelText = translateFieldLabel(locale, field.label);
    const isRequired =
      field.required ||
      ((def.id === "sshgateways" || def.id === "httpgateways") &&
        field.path === "workspace" &&
        values.tenancyMode === "Dedicated");
    const setVal = (next: string | boolean) =>
      setValues((prev) => ({ ...prev, [field.path]: next }));

    return (
      <div key={field.path} className="ve-form-row">
        <div className="ve-form-label">
          {labelText}
          {isRequired ? <span className="req-star">*</span> : null}
        </div>
        <div className="ve-form-control">
          {field.type === "boolean" ? (
            <label style={{ display: "inline-flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
              <input
                type="checkbox"
                checked={Boolean(val)}
                disabled={busy || locked}
                onChange={(ev) => setVal(ev.target.checked)}
              />
              <span>{field.help ?? labelText}</span>
            </label>
          ) : field.type === "select" ? (
            (field.options?.length ?? 0) > 0 && (field.options?.length ?? 0) <= 4 ? (
              <div className="ve-pill-group">
                {(field.options ?? []).map((opt) => (
                  <button
                    key={opt || "__empty"}
                    type="button"
                    disabled={busy || locked}
                    className={`ve-pill-btn ${String(val ?? "") === opt ? "active" : ""}`.trim()}
                    onClick={() => setVal(opt)}
                  >
                    <span>{opt || t("drawer.optionNone")}</span>
                  </button>
                ))}
              </div>
            ) : (
              <select
                className="ve-input-md"
                value={String(val ?? "")}
                disabled={busy || locked}
                onChange={(ev) => setVal(ev.target.value)}
              >
                {!field.required && !(field.options ?? []).includes("") ? (
                  <option value="">{t("drawer.optionNone")}</option>
                ) : null}
                {(field.options ?? []).map((opt) => (
                  <option key={opt} value={opt}>
                    {opt || t("drawer.optionNone")}
                  </option>
                ))}
              </select>
            )
          ) : field.type === "lookup" ? (
            opts.length > 0 ? (
              <select
                className="ve-input-wide"
                value={String(val ?? "")}
                disabled={busy || locked}
                onChange={(ev) => setVal(ev.target.value)}
              >
                <option value="">
                  {field.required ? t("drawer.optionSelect") : t("drawer.optionNone")}
                </option>
                {opts.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
                {String(val ?? "") && !opts.some((o) => o.value === String(val)) ? (
                  <option value={String(val)}>{String(val)}</option>
                ) : null}
              </select>
            ) : (
              <>
                <input
                  type="text"
                  className="ve-input-wide mono"
                  value={String(val ?? "")}
                  placeholder={field.placeholder ?? ""}
                  disabled={busy || locked}
                  onChange={(ev) => setVal(ev.target.value)}
                />
                <div className="field-hint">{t("drawer.lookupEmpty")}</div>
              </>
            )
          ) : field.type === "textarea" ? (
            <textarea
              className="ve-input-wide mono"
              rows={4}
              value={String(val ?? "")}
              placeholder={field.placeholder ?? ""}
              disabled={busy || locked}
              onChange={(ev) => setVal(ev.target.value)}
            />
          ) : (
            <input
              type={field.type === "number" ? "number" : "text"}
              className={field.type === "number" ? "ve-input-md" : "ve-input-wide"}
              min={field.type === "number" ? field.min : undefined}
              max={field.type === "number" ? field.max : undefined}
              step={field.type === "number" && field.integer ? 1 : undefined}
              value={String(val ?? "")}
              placeholder={field.placeholder ?? ""}
              disabled={busy || locked}
              onChange={(ev) => setVal(ev.target.value)}
            />
          )}
          {field.help && field.type !== "boolean" ? (
            <div className="field-hint">{field.help}</div>
          ) : null}
        </div>
      </div>
    );
  };

  return (
    <div className="ve-create-page">
      <div className="ve-create-topbar">
        <div className="row" style={{ gap: 12 }}>
          <button type="button" className="ve-create-back" onClick={onCancel}>
            <span aria-hidden="true">‹</span>
            <span>{t("cluster.newResource", { label: resTitle, kind: def.kind })}</span>
          </button>
          <span className="ve-endpoint-pill mono">
            POST {endpointPath}
            {effectiveCluster ? ` · cluster=${effectiveCluster}` : ""}
          </span>
          {loadingLookups ? (
            <span className="faint" style={{ fontSize: 12 }}>
              {zh ? "正在同步集群选项…" : "Loading cluster options…"}
            </span>
          ) : null}
        </div>
      </div>

      <div className="ve-create-scroll">
        <div className="ve-create-shell">
          <Notice
            kind="info"
            message={translateDescription(locale, def.id, def.description)}
          />
          {formError ? <Notice kind="error" message={formError} /> : null}
          {apiErr ? (
            <Notice
              kind="error"
              message={t("drawer.createFailed", { kind: def.kind })}
              hint={errorLine(apiErr)}
            />
          ) : null}

          <section className="ve-create-section">
                <h3 className="ve-create-section-title">{t("drawer.basicInfo")}</h3>

                {clusterOptions.length > 0 ? (
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {isMultiClusterWs
                        ? zh
                          ? "开通集群"
                          : "Target Clusters"
                        : zh
                          ? "目标集群"
                          : "Target Cluster"}
                      <span className="req-star">*</span>
                    </div>
                    <div className="ve-form-control">
                      {isMultiClusterWs ? (
                        <>
                          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                            {clusterOptions.map((c) => {
                              const checked = selectedClusters.includes(c.name);
                              return (
                                <button
                                  key={c.name}
                                  type="button"
                                  disabled={busy}
                                  className={`ve-pill-btn ${checked ? "active" : ""}`.trim()}
                                  onClick={() =>
                                    setSelectedClusters((prev) =>
                                      prev.includes(c.name)
                                        ? prev.filter((x) => x !== c.name)
                                        : [...prev, c.name],
                                    )
                                  }
                                >
                                  <span>
                                    {c.region ? `[${c.region}] ` : ""}
                                    {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                                  </span>
                                </button>
                              );
                            })}
                          </div>
                          <div className="field-hint">
                            {zh
                              ? "工作空间为全局租户概念，将同时开通至所选集群的 Kubernetes 命名空间。"
                              : "Workspaces will be provisioned onto every selected cluster."}
                          </div>
                        </>
                      ) : clusterOptions.length > 1 ? (
                        <select
                          className="ve-input-wide"
                          value={targetCluster}
                          disabled={busy}
                          onChange={(ev) => setTargetCluster(ev.target.value)}
                        >
                          {!targetCluster ? <option value="">{t("drawer.optionSelect")}</option> : null}
                          {clusterOptions.map((c) => (
                            <option key={c.name} value={c.name}>
                              {c.region ? `[${c.region}] ` : ""}
                              {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <span className="ve-summary-chip mono">
                          {clusterOptions[0].region ? `[${clusterOptions[0].region}] ` : ""}
                          {clusterOptions[0].displayName
                            ? `${clusterOptions[0].displayName} (${clusterOptions[0].name})`
                            : clusterOptions[0].name}
                        </span>
                      )}
                      {CLUSTER_LOCAL_ASSET_KINDS.has(def.id) ? (
                        <div className="field-hint">
                          {zh
                            ? "该资源创建于所选集群，仅可被同一集群的工作负载引用或挂载。"
                            : "Created on the selected cluster; only workloads in the same cluster can reference or mount it."}
                        </div>
                      ) : null}
                    </div>
                  </div>
                ) : null}

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    {t("common.name")}
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-wide mono"
                      placeholder={`my-${def.singular}`}
                      value={name}
                      disabled={busy}
                      onChange={(ev) => {
                        setName(ev.target.value);
                        if (!nameTouched) setNameTouched(true);
                      }}
                    />
                    {nameError ? (
                      <div className="field-error">{nameError}</div>
                    ) : (
                      <div className="field-hint">{t("drawer.nameInvalid")}</div>
                    )}
                  </div>
                </div>

                {def.namespaced ? (
                  <div className="ve-form-row">
                    <div className="ve-form-label">
                      {t("common.namespace")}
                      <span className="req-star">*</span>
                    </div>
                    <div className="ve-form-control">
                      {workspaces.length > 0 ? (
                        <select
                          className="ve-input-md"
                          value={targetWs}
                          disabled={busy}
                          onChange={(ev) => setTargetWs(ev.target.value)}
                        >
                          {!targetWs ? <option value="">{t("drawer.optionSelect")}</option> : null}
                          {workspaces.map((ws) => (
                            <option key={ws} value={ws}>
                              {ws}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <input
                          type="text"
                          className="ve-input-md mono"
                          placeholder="demo"
                          value={targetWs}
                          disabled={busy}
                          onChange={(ev) => setTargetWs(ev.target.value)}
                        />
                      )}
                    </div>
                  </div>
                ) : null}

                {displayNameField ? renderFieldRow(displayNameField) : null}
              </section>

              {configFields.length > 0 ? (
                <section className="ve-create-section">
                  <h3 className="ve-create-section-title">{t("drawer.configInfo")}</h3>
                  {configFields.map(renderFieldRow)}
                </section>
              ) : null}
        </div>
      </div>

      <footer className="ve-create-footer">
        <div className="ve-create-summary">
          <span className="ve-summary-chip">
            <strong>{zh ? "资源类型：" : "Resource: "}</strong>
            {resTitle} ({def.kind})
          </span>
          <span className="ve-summary-chip mono">
            <strong>{zh ? "作用域：" : "Scope: "}</strong>
            {def.namespaced ? targetWs || "—" : t("cluster.scopeCluster")}
          </span>
          {(isMultiClusterWs ? selectedClusters.length > 0 : Boolean(effectiveCluster)) ? (
            <span className="ve-summary-chip mono">
              <strong>{zh ? "集群：" : "Cluster: "}</strong>
              {isMultiClusterWs ? selectedClusters.join(", ") : effectiveCluster}
            </span>
          ) : null}
        </div>
        <div className="row" style={{ gap: 10 }}>
          <button type="button" className="btn" disabled={busy} onClick={onCancel}>
            {t("common.cancel")}
          </button>
          <button type="button" className="btn primary" disabled={busy} onClick={handleSubmit}>
            {busy ? t("drawer.submitting") : t("drawer.submitCreate")}
          </button>
        </div>
      </footer>
    </div>
  );
}

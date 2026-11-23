/**
 * Volcengine Machine Learning Platform (MLP) Unified Full-Page Creation View
 * for all KubePort resources (queues, storage, models, datasets, images,
 * gateways, sandboxes, RL jobs, benchmarks, etc.):
 *   - Top back-nav header (`‹ 创建{资源}` + `POST /v1/...` pill + Form / API JSON switch)
 *   - Clean white `.ve-create-section` cards with blue left-accent titles
 *   - 2-column `.ve-form-row` layout (`152px` label + Volcengine control: pill groups
 *     for short selects, live cluster lookup dropdowns, toggle checkboxes)
 *   - Sticky `.ve-create-footer` with target scope summary + Cancel / Create.
 */

import { useEffect, useMemo, useState } from "react";
import {
  createKind,
  listFull,
  v1CollectionPath,
  type ApplyResult,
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

export function ResourceCreatePage({
  cluster,
  def,
  workspace,
  workspaces,
  defaultValues,
  lockedFields,
  onCancel,
  onCreated,
}: {
  cluster: string;
  def: ResourceDef;
  workspace: string;
  workspaces: string[];
  defaultValues?: Record<string, string | boolean>;
  lockedFields?: string[];
  onCancel: () => void;
  onCreated: (created?: ProjectedObject | ApplyResult) => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.kind);
  const [mode, setMode] = useState<"form" | "json">("form");
  const [name, setName] = useState("");
  const [targetWs, setTargetWs] = useState(() => workspace || workspaces[0] || "");
  const [values, setValues] = useState<Record<string, string | boolean>>(() => ({
    ...initialFormValues(def, cluster),
    ...(defaultValues ?? {}),
  }));
  const [jsonText, setJsonText] = useState("");
  const [formError, setFormError] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [lookups, setLookups] = useState<Partial<Record<LookupSource, LookupOption[]>>>({});
  const [loadingLookups, setLoadingLookups] = useState(false);
  const defaultsKey = JSON.stringify(defaultValues ?? {});

  useEffect(() => {
    setName("");
    setTargetWs(workspace || workspaces[0] || "");
    setValues({
      ...initialFormValues(def, cluster),
      ...(defaultValues ?? {}),
    });
    setFormError("");
    setMode("form");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [def.id, cluster, workspace, workspaces, defaultsKey]);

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
    Promise.all(
      neededLookups.map(async (src): Promise<[LookupSource, LookupOption[]]> => {
        try {
          const namespacedLookup =
            src === "sandboxpools" || src === "models" || src === "datasets" || src === "queues";
          const items = await listFull(cluster, src, namespacedLookup ? scope : undefined);
          const opts: LookupOption[] = items.map((item) => {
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
          return [src, opts];
        } catch {
          return [src, []];
        }
      }),
    )
      .then((entries) => {
        if (!live) return;
        const next: Partial<Record<LookupSource, LookupOption[]>> = {};
        for (const [k, v] of entries) next[k] = v;
        setLookups(next);
      })
      .finally(() => {
        if (live) setLoadingLookups(false);
      });
    return () => {
      live = false;
    };
  }, [cluster, neededLookups, targetWs, workspace]);

  const submitForm = useMutation(
    async (payload: { body: Record<string, unknown>; ws?: string }) =>
      createKind(cluster, def.id, payload.body, payload.ws),
    (created) => {
      notify(t("drawer.createdToast", { kind: def.kind, name: name.trim() }), "success");
      onCreated(created);
      onCancel();
    },
  );

  const submitJSON = useMutation(
    async (payload: { body: Record<string, unknown>; ws?: string }) =>
      createKind(cluster, def.id, payload.body, payload.ws),
    (created) => {
      notify(t("drawer.appliedToast", { kind: def.kind }), "success");
      onCreated(created);
      onCancel();
    },
  );

  const nameError = nameTouched ? validateName(name) : undefined;
  const endpointPath = v1CollectionPath(
    def.id,
    def.namespaced ? targetWs.trim() || "{workspace}" : undefined,
  );

  const switchToJSON = () => {
    const ws = targetWs || workspace || "";
    const built = buildApiPayload(def, name || `my-${def.singular}`, ws, values);
    const sample =
      built.payload ?? {
        name: name.trim() || `my-${def.singular}`,
        ...(def.specWorkspace && ws ? { workspace: ws } : {}),
        ...(def.extraSpecDefaults && ws ? def.extraSpecDefaults(ws) : {}),
      };
    setJsonText(JSON.stringify(sample, null, 2));
    setFormError("");
    setMode("json");
  };

  const handleSubmit = () => {
    setFormError("");
    if (mode === "form") {
      setNameTouched(true);
      const ws = def.namespaced ? targetWs.trim() : undefined;
      const { payload, error } = buildApiPayload(def, name, ws ?? "", values);
      if (error || !payload) {
        setFormError(error ?? "invalid form");
        return;
      }
      submitForm.run(`created ${name.trim()}`, { body: payload, ws });
      return;
    }

    let parsed: unknown;
    try {
      parsed = JSON.parse(jsonText);
    } catch (err) {
      setFormError(`Invalid JSON: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      setFormError("Request payload must be a JSON object.");
      return;
    }
    const doc = parsed as Record<string, unknown>;
    const meta = (doc.metadata ?? {}) as { name?: string; namespace?: string };
    const wsFromDoc =
      typeof doc.workspace === "string" && doc.workspace.trim()
        ? doc.workspace.trim()
        : meta.namespace;
    const ws = def.namespaced ? wsFromDoc || targetWs.trim() || undefined : undefined;
    if (def.namespaced && !ws) {
      setFormError(`Namespaced ${def.kind} requires a workspace.`);
      return;
    }
    const docName = (typeof doc.name === "string" && doc.name.trim()) || meta.name || "";
    if (!docName) {
      setFormError("Payload requires a `name` field.");
      return;
    }
    submitJSON.run(`created ${docName}`, { body: doc, ws });
  };

  const busy = submitForm.pending || submitJSON.pending;
  const apiErr = submitForm.error ?? submitJSON.error;

  const displayNameField = def.fields.find((f) => f.path === "displayName");
  const configFields = def.fields.filter((f) => f.path !== "displayName");

  const renderFieldRow = (field: FieldDef) => {
    const val = values[field.path];
    const locked = Boolean(lockedFields?.includes(field.path));
    const opts = field.lookup ? lookups[field.lookup] ?? [] : [];
    const labelText = translateFieldLabel(locale, field.label);
    const setVal = (next: string | boolean) =>
      setValues((prev) => ({ ...prev, [field.path]: next }));

    return (
      <div key={field.path} className="ve-form-row">
        <div className="ve-form-label">
          {labelText}
          {field.required ? <span className="req-star">*</span> : null}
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
          <span className="ve-endpoint-pill mono">POST {endpointPath}</span>
          {loadingLookups ? (
            <span className="faint" style={{ fontSize: 12 }}>
              {zh ? "正在同步集群选项…" : "Loading cluster options…"}
            </span>
          ) : null}
        </div>
        <div className="ve-mode-switch" role="tablist" aria-label="Creation mode">
          <button
            type="button"
            role="tab"
            aria-selected={mode === "form"}
            className={`ve-mode-btn ${mode === "form" ? "active" : ""}`.trim()}
            onClick={() => setMode("form")}
          >
            {t("drawer.modeForm")}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === "json"}
            className={`ve-mode-btn ${mode === "json" ? "active" : ""}`.trim()}
            onClick={switchToJSON}
          >
            {t("drawer.modeJson")}
          </button>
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

          {mode === "json" ? (
            <section className="ve-create-section">
              <div className="ve-create-section-head">
                <div>
                  <h3 className="ve-create-section-title">{t("drawer.jsonLabel")}</h3>
                  <p className="ve-create-section-sub">
                    {zh
                      ? `直接提交至 POST ${endpointPath}（语义化扁平 JSON）。`
                      : `Submitted directly to POST ${endpointPath} as flat semantic JSON.`}
                  </p>
                </div>
              </div>
              <textarea
                className="code-area mono"
                rows={22}
                spellCheck={false}
                value={jsonText}
                disabled={busy}
                onChange={(ev) => setJsonText(ev.target.value)}
              />
            </section>
          ) : (
            <>
              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{t("drawer.basicInfo")}</h3>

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
            </>
          )}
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

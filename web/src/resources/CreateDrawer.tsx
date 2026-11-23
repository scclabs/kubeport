/**
 * Volcengine Arco Slide-over Resource Creation Drawer supporting KubePort
 * resources via kp-apiserver's canonical `/v1` REST API:
 *   - Guided Form mode with live cluster lookup dropdowns
 *   - Semantic kp-apiserver REST JSON payload mode (`POST /v1/workspaces/{ws}/{collection}`)
 *   - Sticky bottom footer bar (`取消` + `#1664ff` `立即创建`).
 */

import { useEffect, useMemo, useState } from "react";
import { createKind, listFull, v1CollectionPath, type ApplyResult, type ProjectedObject } from "../api";
import { errorLine, useMutation } from "../useMutation";
import { Notice } from "../ui";
import { notify } from "../toast";
import { CloseIcon } from "../icons";
import { useI18n } from "../i18n";
import { translateDescription, translateFieldLabel } from "../fieldLabels";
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

export function CreateDrawer({
  cluster,
  def,
  workspace,
  workspaces,
  defaultValues,
  lockedFields,
  onClose,
  onCreated,
}: {
  cluster: string;
  def: ResourceDef;
  workspace: string;
  workspaces: string[];
  defaultValues?: Record<string, string | boolean>;
  lockedFields?: string[];
  onClose: () => void;
  /**
   * onCreated receives the object the server returned, so the list can select
   * the new resource and open its detail drawer instead of leaving the
   * operator to hunt for it in a refreshed table.
   */
  onCreated: (created?: ProjectedObject | ApplyResult) => void;
}) {
  const { t, tRes, locale } = useI18n();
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
  const defaultsKey = JSON.stringify(defaultValues ?? {});

  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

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
      if (f.lookup) {
        set.add(f.lookup);
      }
    }
    return [...set];
  }, [def]);

  useEffect(() => {
    let live = true;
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
    ).then((entries) => {
      if (!live) {
        return;
      }
      const next: Partial<Record<LookupSource, LookupOption[]>> = {};
      for (const [k, v] of entries) {
        next[k] = v;
      }
      setLookups(next);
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
      onClose();
    },
  );

  const submitJSON = useMutation(
    async (payload: { body: Record<string, unknown>; ws?: string }) =>
      createKind(cluster, def.id, payload.body, payload.ws),
    (created) => {
      notify(t("drawer.appliedToast", { kind: def.kind }), "success");
      onCreated(created);
      onClose();
    },
  );

  const nameError = nameTouched ? validateName(name) : undefined;
  const endpointPath = v1CollectionPath(def.id, def.namespaced ? targetWs.trim() || "{workspace}" : undefined);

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

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <aside
        className="drawer drawer-wide"
        role="dialog"
        aria-modal="true"
        aria-label={`${t("common.create")} ${def.kind}`}
        onClick={(ev) => ev.stopPropagation()}
      >
        <header className="drawer-head">
          <div>
            <div className="eyebrow mono">POST {endpointPath}</div>
            <h2>{t("cluster.newResource", { label: resTitle, kind: def.kind })}</h2>
            <div className="card-meta">{translateDescription(locale, def.id, def.description)}</div>
          </div>
          <button
            type="button"
            className="icon-btn ghost"
            onClick={onClose}
            aria-label={t("common.close")}
          >
            <CloseIcon />
          </button>
        </header>

        <div className="drawer-tabs" role="tablist" aria-label="Creation mode">
          <button
            type="button"
            role="tab"
            aria-selected={mode === "form"}
            className={`drawer-tab ${mode === "form" ? "active" : ""}`.trim()}
            onClick={() => setMode("form")}
          >
            {t("drawer.modeForm")}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === "json"}
            className={`drawer-tab ${mode === "json" ? "active" : ""}`.trim()}
            onClick={switchToJSON}
          >
            {t("drawer.modeJson")}
          </button>
        </div>

        <div className="drawer-body">
          {mode === "form" ? (
            <div className="stack">
              <section className="form-section">
                <h3 className="form-section-title">{t("drawer.basicInfo")}</h3>
                <div className="form-grid">
                  <div className="field">
                    <label htmlFor="create-name">{t("common.name")} *</label>
                    <input
                      id="create-name"
                      type="text"
                      value={name}
                      disabled={busy}
                      spellCheck={false}
                      autoComplete="off"
                      aria-invalid={nameError ? true : undefined}
                      placeholder={`my-${def.singular}`}
                      onChange={(ev) => {
                        setName(ev.target.value);
                        setNameTouched(true);
                      }}
                    />
                    {nameError ? (
                      <p className="field-hint error" role="alert">
                        {t("drawer.nameInvalid")}
                      </p>
                    ) : null}
                  </div>
                  {def.namespaced ? (
                    <div className="field">
                      <label htmlFor="create-ws">{t("shell.workspaceFull")} *</label>
                      {workspaces.length > 0 ? (
                        <select
                          id="create-ws"
                          value={targetWs}
                          disabled={busy}
                          onChange={(ev) => setTargetWs(ev.target.value)}
                        >
                          <option value="">—</option>
                          {workspaces.map((w) => (
                            <option key={w} value={w}>
                              {w}
                            </option>
                          ))}
                          {targetWs && !workspaces.includes(targetWs) ? (
                            <option value={targetWs}>{targetWs}</option>
                          ) : null}
                        </select>
                      ) : (
                        <input
                          id="create-ws"
                          type="text"
                          value={targetWs}
                          disabled={busy}
                          spellCheck={false}
                          placeholder="workspace-name"
                          onChange={(ev) => setTargetWs(ev.target.value)}
                        />
                      )}
                    </div>
                  ) : null}
                </div>
              </section>

              <section className="form-section">
                <h3 className="form-section-title">{t("drawer.configInfo")}</h3>
                <div className="form-grid">
                  {def.fields.map((f) => {
                    const locked = Boolean(lockedFields?.includes(f.path));
                    return (
                      <FieldControl
                        key={f.path}
                        field={f}
                        value={values[f.path]}
                        disabled={busy || locked}
                        lookupOptions={f.lookup ? lookups[f.lookup] : undefined}
                        emptyLookupHint={t("drawer.lookupEmpty")}
                        locale={locale}
                        selectLabel={t("drawer.optionSelect")}
                        noneLabel={t("drawer.optionNone")}
                        onChange={(v) => setValues((prev) => ({ ...prev, [f.path]: v }))}
                      />
                    );
                  })}
                </div>
                {def.extraSpecDefaults ? (
                  <p className="field-hint">{t("drawer.jsonTip", { mode: t("drawer.modeJson") })}</p>
                ) : null}
              </section>
            </div>
          ) : (
            <div className="field">
              <label htmlFor="create-json">
                {t("drawer.jsonLabel")} · <code className="mono">POST {endpointPath}</code>
              </label>
              <textarea
                id="create-json"
                className="code-area mono"
                rows={20}
                spellCheck={false}
                value={jsonText}
                disabled={busy}
                onChange={(ev) => setJsonText(ev.target.value)}
              />
            </div>
          )}

          {formError ? (
            <div className="field-hint error" role="alert">
              {formError}
            </div>
          ) : null}
          {apiErr ? (
            <Notice kind="error" message={t("drawer.createFailed", { kind: def.kind })} hint={errorLine(apiErr)} />
          ) : null}
        </div>

        <footer className="drawer-foot spread">
          <span className="mono faint">
            {t("shell.cluster")}: {cluster}
            {def.namespaced && targetWs ? ` · ${targetWs}` : ""}
          </span>
          <div className="row">
            <button className="btn" disabled={busy} onClick={onClose}>
              {t("common.cancel")}
            </button>
            <button className="btn primary" disabled={busy} onClick={handleSubmit}>
              {busy
                ? t("drawer.submitting")
                : mode === "form"
                  ? t("drawer.submitCreate")
                  : t("drawer.submitApply")}
            </button>
          </div>
        </footer>
      </aside>
    </div>
  );
}

function FieldControl({
  field,
  value,
  disabled,
  lookupOptions,
  emptyLookupHint,
  locale,
  selectLabel,
  noneLabel,
  onChange,
}: {
  field: FieldDef;
  value: string | boolean | undefined;
  disabled: boolean;
  lookupOptions?: LookupOption[];
  emptyLookupHint?: string;
  locale: "zh" | "en";
  selectLabel: string;
  noneLabel: string;
  onChange: (next: string | boolean) => void;
}) {
  const id = `f-${field.path.replace(/[^a-z0-9]/gi, "-")}`;
  const baseLabel = translateFieldLabel(locale, field.label);
  const labelText = field.required ? `${baseLabel} *` : baseLabel;

  if (field.type === "boolean") {
    return (
      <label className="field check">
        <input
          type="checkbox"
          checked={Boolean(value)}
          disabled={disabled}
          onChange={(ev) => onChange(ev.target.checked)}
        />
        <span>{baseLabel}</span>
      </label>
    );
  }

  const strVal = typeof value === "string" ? value : "";

  if (field.type === "select") {
    return (
      <div className="field">
        <label htmlFor={id}>{labelText}</label>
        <select id={id} value={strVal} disabled={disabled} onChange={(ev) => onChange(ev.target.value)}>
          {(field.options ?? []).map((opt) => (
            <option key={opt} value={opt}>
              {opt || noneLabel}
            </option>
          ))}
        </select>
      </div>
    );
  }

  if (field.type === "textarea") {
    return (
      <div className="field" style={{ gridColumn: "1 / -1" }}>
        <label htmlFor={id}>{labelText}</label>
        <textarea
          id={id}
          className="code-area mono"
          rows={3}
          value={strVal}
          disabled={disabled}
          spellCheck={false}
          placeholder={field.placeholder}
          onChange={(ev) => onChange(ev.target.value)}
        />
      </div>
    );
  }

  if (field.type === "lookup") {
    const listId = `${id}-list`;
    const opts = lookupOptions ?? [];
    return (
      <div className="field">
        <label htmlFor={id}>{labelText}</label>
        {opts.length > 0 && field.lookupValueField !== "image" ? (
          <select id={id} value={strVal} disabled={disabled} onChange={(ev) => onChange(ev.target.value)}>
            <option value="">{field.required ? selectLabel : noneLabel}</option>
            {opts.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
            {strVal && !opts.some((o) => o.value === strVal) ? <option value={strVal}>{strVal}</option> : null}
          </select>
        ) : (
          <>
            <input
              id={id}
              type="text"
              list={opts.length > 0 ? listId : undefined}
              value={strVal}
              disabled={disabled}
              spellCheck={false}
              autoComplete="off"
              placeholder={field.placeholder ?? (opts[0]?.value || "")}
              onChange={(ev) => onChange(ev.target.value)}
            />
            {opts.length > 0 ? (
              <datalist id={listId}>
                {opts.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </datalist>
            ) : null}
          </>
        )}
        {opts.length === 0 && emptyLookupHint ? (
          <p className="field-hint">{emptyLookupHint}</p>
        ) : null}
      </div>
    );
  }

  return (
    <div className="field">
      <label htmlFor={id}>{labelText}</label>
      <input
        id={id}
        type={field.type === "number" ? "number" : "text"}
        value={strVal}
        disabled={disabled}
        spellCheck={false}
        autoComplete="off"
        placeholder={field.placeholder}
        onChange={(ev) => onChange(ev.target.value)}
      />
    </div>
  );
}

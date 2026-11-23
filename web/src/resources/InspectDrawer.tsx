/**
 * Volcengine Arco Slide-over Inspect & Manage Drawer for any Layer 1/2 resource:
 *   - Overview & Actions: status badge, KV summary, lifecycle verbs, conditions, spec/status
 *   - Edit JSON: full Server-Side Apply manifest editor with sticky save footer
 *   - Logs: live pod log viewer (`:logs`) with grep filter & 5s auto-follow.
 */

import { useCallback, useEffect, useState } from "react";
import {
  actKind,
  applyManifest,
  deleteKind,
  fetchLogs,
  getKind,
  listFull,
  type LogsResult,
} from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { Notice, Pill, StatusBadge, timeAgo } from "../ui";
import { copyText, notify } from "../toast";
import { CloseIcon, CopyIcon, RefreshIcon } from "../icons";
import { useI18n } from "../i18n";
import {
  getPath,
  metaOf,
  phaseOf,
  type ActionModalKind,
  type ResourceDef,
} from "./definitions";

type TabId = "overview" | "edit" | "logs";

function stripServerFields(obj: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = { ...obj };
  delete out.status;
  if (out.metadata && typeof out.metadata === "object" && !Array.isArray(out.metadata)) {
    const m = { ...(out.metadata as Record<string, unknown>) };
    delete m.managedFields;
    delete m.resourceVersion;
    delete m.uid;
    delete m.generation;
    delete m.creationTimestamp;
    delete m.selfLink;
    out.metadata = m;
  }
  return out;
}

export function InspectDrawer({
  cluster,
  def,
  object: initialObject,
  initialTab = "overview",
  workspace,
  readOnly = false,
  onClose,
  onChanged,
  onOpenSandboxDebug,
}: {
  cluster: string;
  def: ResourceDef;
  object: Record<string, unknown>;
  initialTab?: TabId;
  workspace: string;
  readOnly?: boolean;
  onClose: () => void;
  onChanged: () => void;
  onOpenSandboxDebug?: (name: string, ns: string) => void;
}) {
  const { t } = useI18n();
  const initMeta = metaOf(initialObject);
  const name = initMeta.name;
  const ns = def.namespaced ? initMeta.namespace || workspace || "" : "";

  const [tab, setTab] = useState<TabId>(readOnly && initialTab === "edit" ? "overview" : initialTab);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [activeModal, setActiveModal] = useState<ActionModalKind | null>(null);
  const [jsonText, setJsonText] = useState("");
  const [jsonDirty, setJsonDirty] = useState(false);
  const [jsonError, setJsonError] = useState("");

  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const live = useAsync(
    () => getKind(cluster, def.id, name, ns || undefined),
    [cluster, def.id, name, ns],
  );
  const obj = live.data ?? initialObject;
  const phase = phaseOf(obj);
  const meta = metaOf(obj);

  useEffect(() => {
    if (!jsonDirty) {
      setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
    }
  }, [obj, jsonDirty]);

  const runAction = useMutation(
    async (req: { verb: string; body?: Record<string, unknown> }) =>
      actKind(cluster, def.id, name, req.verb, req.body ?? {}, ns || undefined),
    () => {
      notify(`Action applied to ${def.kind} ${name}`, "success");
      setActiveModal(null);
      live.reload();
      onChanged();
    },
  );

  const saveEdit = useMutation(
    async (doc: Record<string, unknown>) => applyManifest(cluster, doc, ns || undefined),
    () => {
      notify(`Saved ${def.kind} ${name}`, "success");
      setJsonDirty(false);
      live.reload();
      onChanged();
    },
  );

  const remove = useMutation(
    () => deleteKind(cluster, def.id, name, ns || undefined),
    () => {
      notify(`Deleted ${def.kind} ${name}`, "info");
      onChanged();
      onClose();
    },
  );

  const handleApply = () => {
    setJsonError("");
    let parsed: unknown;
    try {
      parsed = JSON.parse(jsonText);
    } catch (err) {
      setJsonError(`Invalid JSON: ${err instanceof Error ? err.message : String(err)}`);
      return;
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      setJsonError("Manifest must be a JSON object.");
      return;
    }
    const doc = parsed as Record<string, unknown>;
    if (!doc.apiVersion) {
      doc.apiVersion = def.apiVersion;
    }
    if (!doc.kind) {
      doc.kind = def.kind;
    }
    saveEdit.run(`updated ${name}`, doc);
  };

  const visibleActions = (def.actions ?? []).filter((a) => !a.show || a.show(obj));
  const conditions = Array.isArray(getPath(obj, "status.conditions"))
    ? (getPath(obj, "status.conditions") as Array<{
        type?: string;
        status?: string;
        reason?: string;
        message?: string;
        lastTransitionTime?: string;
      }>)
    : [];

  const cliCommand = `kpctl get ${def.singular} ${name}${ns ? ` -w ${ns}` : ""} -c ${cluster}`;

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <aside
        className="drawer drawer-wide"
        role="dialog"
        aria-modal="true"
        aria-label={`${def.kind} ${name}`}
        onClick={(ev) => ev.stopPropagation()}
      >
        <header className="drawer-head">
          <div style={{ minWidth: 0 }}>
            <div className="eyebrow">
              {def.kind}
              {ns ? ` · ${ns}` : ` · ${t("cluster.scopeCluster")}`}
            </div>
            <h2 className="mono" style={{ overflow: "hidden", textOverflow: "ellipsis" }}>
              {name}
            </h2>
            <div className="card-meta">
              {def.apiVersion} · {timeAgo(meta.creationTimestamp)}
            </div>
          </div>
          <div className="row" style={{ flexWrap: "nowrap" }}>
            {phase ? <StatusBadge phase={phase} /> : null}
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void copyText(cliCommand, "Copied kpctl command")}
              title={cliCommand}
            >
              <CopyIcon />
              <span>CLI</span>
            </button>
            <button
              type="button"
              className="ve-refresh-btn"
              onClick={() => live.reload()}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={live.pending} />
            </button>
            <button
              type="button"
              className="icon-btn ghost"
              onClick={onClose}
              aria-label={t("common.close")}
            >
              <CloseIcon />
            </button>
          </div>
        </header>

        <div className="drawer-tabs spread" style={{ paddingRight: 20 }}>
          <div className="row" style={{ gap: 0 }} role="tablist" aria-label="Resource inspector sections">
            <button
              type="button"
              role="tab"
              aria-selected={tab === "overview"}
              className={`drawer-tab ${tab === "overview" ? "active" : ""}`.trim()}
              onClick={() => setTab("overview")}
            >
              {readOnly ? t("drawer.tabOverviewReadonly") : t("drawer.tabOverview")}
            </button>
            {!readOnly ? (
              <button
                type="button"
                role="tab"
                aria-selected={tab === "edit"}
                className={`drawer-tab ${tab === "edit" ? "active" : ""}`.trim()}
                onClick={() => setTab("edit")}
              >
                {t("drawer.tabEdit")}
              </button>
            ) : null}
            {def.hasLogs ? (
              <button
                type="button"
                role="tab"
                aria-selected={tab === "logs"}
                className={`drawer-tab ${tab === "logs" ? "active" : ""}`.trim()}
                onClick={() => setTab("logs")}
              >
                {t("drawer.tabLogs")}
              </button>
            ) : null}
          </div>
          <button
            type="button"
            className="ve-link-action"
            onClick={() => void copyText(JSON.stringify(obj, null, 2), "Copied full JSON")}
          >
            <CopyIcon />
            <span>{t("drawer.copyJson")}</span>
          </button>
        </div>

        <div className="drawer-body">
          {tab === "overview" ? (
            <div className="stack">
              <div className="kv-grid">
                <div className="kv-item">
                  <span className="kv-label">{t("common.status")}</span>
                  <span className="kv-value">{phase ? <StatusBadge phase={phase} /> : "—"}</span>
                </div>
                <div className="kv-item">
                  <span className="kv-label">{t("common.namespace")}</span>
                  <span className="kv-value mono">{ns || t("cluster.scopeCluster")}</span>
                </div>
                <div className="kv-item">
                  <span className="kv-label">{t("common.age")}</span>
                  <span className="kv-value mono">{timeAgo(meta.creationTimestamp)}</span>
                </div>
                {def.columns.map((col) => (
                  <div key={col.label} className="kv-item">
                    <span className="kv-label">{col.label}</span>
                    <span className={`kv-value ${col.mono ? "mono" : ""}`.trim()} title={col.value(obj)}>
                      {col.value(obj)}
                    </span>
                  </div>
                ))}
              </div>

              {!readOnly ? (
                <div className="card">
                  <div className="card-section-title">{t("drawer.actionsTitle")}</div>
                  <div className="row">
                    {visibleActions.map((a) => (
                      <button
                        key={a.id}
                        className={`btn ${a.tone === "danger" ? "danger" : a.tone === "primary" ? "primary" : ""}`.trim()}
                        disabled={runAction.pending}
                        onClick={() => {
                          if (a.modal) {
                            setActiveModal(activeModal === a.modal ? null : a.modal);
                          } else {
                            runAction.run(`${a.label.toLowerCase()} ${name}`, { verb: a.verb });
                          }
                        }}
                      >
                        {a.label}
                      </button>
                    ))}
                    {def.hasSandboxDebug && onOpenSandboxDebug ? (
                      <button
                        className="btn"
                        onClick={() => {
                          onClose();
                          onOpenSandboxDebug(name, ns);
                        }}
                      >
                        {t("common.debug")}
                      </button>
                    ) : null}
                    <button className="btn" onClick={() => setTab("edit")}>
                      {t("drawer.tabEdit")}
                    </button>
                    {!confirmDelete ? (
                      <button className="btn danger" onClick={() => setConfirmDelete(true)}>
                        {t("common.delete")}
                      </button>
                    ) : (
                      <>
                        <button
                          className="btn danger"
                          disabled={remove.pending}
                          onClick={() => remove.run(`deleted ${name}`, undefined)}
                        >
                          {remove.pending ? t("drawer.submitting") : `${t("common.confirm")} (${name})`}
                        </button>
                        <button className="btn" disabled={remove.pending} onClick={() => setConfirmDelete(false)}>
                          {t("common.cancel")}
                        </button>
                      </>
                    )}
                  </div>

                  {activeModal ? (
                    <ActionForm
                      cluster={cluster}
                      modal={activeModal}
                      obj={obj}
                      busy={runAction.pending}
                      onCancel={() => setActiveModal(null)}
                      onSubmit={(verb, body, label) => runAction.run(label, { verb, body })}
                    />
                  ) : null}

                  {runAction.error ? (
                    <div style={{ marginTop: 10 }}>
                      <Notice kind="error" message="Action failed." hint={errorLine(runAction.error)} />
                    </div>
                  ) : null}
                  {runAction.success ? (
                    <div className="mutation-ok mono">
                      confirmed by {cluster}: {runAction.success}
                    </div>
                  ) : null}
                  {remove.error ? (
                    <div style={{ marginTop: 10 }}>
                      <Notice kind="error" message="Delete failed." hint={errorLine(remove.error)} />
                    </div>
                  ) : null}
                </div>
              ) : null}

              {conditions.length > 0 ? (
                <div className="card">
                  <div className="card-section-title">{t("drawer.conditionsTitle")}</div>
                  <div className="ve-table-box">
                    <table className="mac-table">
                      <thead>
                        <tr>
                          <th>Type</th>
                          <th>Status</th>
                          <th>Reason / Message</th>
                        </tr>
                      </thead>
                      <tbody>
                        {conditions.map((c, idx) => (
                          <tr key={`${c.type ?? idx}`}>
                            <td className="mono">{c.type ?? "—"}</td>
                            <td>
                              <Pill
                                label={c.status ?? "Unknown"}
                                tone={c.status === "True" ? "ready" : c.status === "False" ? "degraded" : ""}
                              />
                            </td>
                            <td className="mono muted" style={{ whiteSpace: "normal" }}>
                              {c.reason ? <strong>{c.reason}</strong> : null}
                              {c.message ? ` ${c.message}` : ""}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              ) : null}

              <div className="card">
                <div className="eyebrow" style={{ marginBottom: 8 }}>
                  spec
                </div>
                <pre className="json-preview mono">{JSON.stringify(obj.spec ?? {}, null, 2)}</pre>
              </div>

              {obj.status ? (
                <div className="card">
                  <div className="eyebrow" style={{ marginBottom: 8 }}>
                    status
                  </div>
                  <pre className="json-preview mono">{JSON.stringify(obj.status, null, 2)}</pre>
                </div>
              ) : null}
            </div>
          ) : tab === "edit" ? (
            <div className="stack">
              <div className="field">
                <label htmlFor="inspect-json">Manifest JSON (Server-Side Apply)</label>
                <textarea
                  id="inspect-json"
                  className="code-area mono"
                  rows={22}
                  spellCheck={false}
                  value={jsonText}
                  disabled={saveEdit.pending}
                  onChange={(ev) => {
                    setJsonText(ev.target.value);
                    setJsonDirty(true);
                  }}
                />
              </div>
              {jsonError ? (
                <div className="mono" style={{ color: "var(--warning-deep)" }}>
                  {jsonError}
                </div>
              ) : null}
              {saveEdit.error ? (
                <Notice kind="error" message="Apply failed." hint={errorLine(saveEdit.error)} />
              ) : null}
              {saveEdit.success ? (
                <div className="mutation-ok mono">
                  confirmed by {cluster}: {saveEdit.success}
                </div>
              ) : null}
            </div>
          ) : (
            <LogsPanel cluster={cluster} kind={def.id} name={name} workspace={ns} />
          )}
        </div>

        {tab === "edit" && !readOnly ? (
          <footer className="drawer-foot spread">
            <button
              className="btn"
              disabled={saveEdit.pending}
              onClick={() => {
                setJsonDirty(false);
                setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
                setJsonError("");
              }}
            >
              {t("drawer.reset")}
            </button>
            <div className="row">
              <button className="btn" disabled={saveEdit.pending} onClick={onClose}>
                {t("common.cancel")}
              </button>
              <button className="btn primary" disabled={saveEdit.pending} onClick={handleApply}>
                {saveEdit.pending ? t("drawer.submitting") : t("drawer.saveChanges")}
              </button>
            </div>
          </footer>
        ) : null}
      </aside>
    </div>
  );
}

/** Parameterized action form for scale / rollout / resize / commitImage. */
export function ActionForm({
  cluster,
  modal,
  obj,
  busy,
  onCancel,
  onSubmit,
}: {
  cluster: string;
  modal: ActionModalKind;
  obj: Record<string, unknown>;
  busy: boolean;
  onCancel: () => void;
  onSubmit: (verb: string, body: Record<string, unknown>, label: string) => void;
}) {
  const { t } = useI18n();
  const [replicas, setReplicas] = useState(() => String(getPath(obj, "spec.replicas") ?? 1));
  const [image, setImage] = useState(() => String(getPath(obj, "spec.image") ?? ""));
  const [strategy, setStrategy] = useState("RollingUpdate");
  const [canaryPct, setCanaryPct] = useState("20");
  const [instanceType, setInstanceType] = useState(() => String(getPath(obj, "spec.instanceType") ?? ""));
  const [resourcePool, setResourcePool] = useState(() => String(getPath(obj, "spec.resourcePool") ?? ""));
  const [targetImage, setTargetImage] = useState("");
  const [registry, setRegistry] = useState("");
  const [baseImage, setBaseImage] = useState(() => String(getPath(obj, "spec.image") ?? ""));
  const [err, setErr] = useState("");

  const flavors = useAsync(
    () => (modal === "resize" ? listFull(cluster, "instancetypes") : Promise.resolve([])),
    [cluster, modal],
  );
  const pools = useAsync(
    () => (modal === "resize" ? listFull(cluster, "resourcepools") : Promise.resolve([])),
    [cluster, modal],
  );

  const submit = () => {
    setErr("");
    if (modal === "scale") {
      const n = Number(replicas);
      if (Number.isNaN(n) || n < 0) {
        setErr("Replicas must be a non-negative integer.");
        return;
      }
      onSubmit("scale", { replicas: n }, `scaled to ${n} replicas`);
      return;
    }
    if (modal === "rollout") {
      if (!image.trim()) {
        setErr("Target image is required.");
        return;
      }
      const body: Record<string, unknown> = { image: image.trim(), strategy };
      if (strategy === "Canary" && canaryPct.trim()) {
        body.canaryTrafficPercent = Number(canaryPct);
      }
      onSubmit("rollout", body, `started ${strategy} rollout to ${image.trim()}`);
      return;
    }
    if (modal === "resize") {
      if (!instanceType.trim()) {
        setErr("Instance type is required.");
        return;
      }
      const body: Record<string, unknown> = { instanceType: instanceType.trim() };
      if (resourcePool.trim()) {
        body.resourcePool = resourcePool.trim();
      }
      onSubmit("resize", body, `resized to ${instanceType.trim()}`);
      return;
    }
    if (modal === "commitImage") {
      if (!targetImage.trim()) {
        setErr("Target image reference is required (e.g. registry/project/name:tag).");
        return;
      }
      const body: Record<string, unknown> = { targetImage: targetImage.trim() };
      if (registry.trim()) {
        body.registry = registry.trim();
      }
      if (baseImage.trim()) {
        body.baseImage = baseImage.trim();
      }
      onSubmit("commitImage", body, `committed snapshot to ${targetImage.trim()}`);
    }
  };

  return (
    <div className="action-panel">
      {modal === "scale" ? (
        <div className="form-grid">
          <div className="field">
            <label htmlFor="act-replicas">Replicas</label>
            <input
              id="act-replicas"
              type="number"
              min={0}
              value={replicas}
              disabled={busy}
              onChange={(ev) => setReplicas(ev.target.value)}
            />
          </div>
        </div>
      ) : modal === "rollout" ? (
        <div className="form-grid">
          <div className="field">
            <label htmlFor="act-img">New image *</label>
            <input
              id="act-img"
              type="text"
              value={image}
              disabled={busy}
              spellCheck={false}
              onChange={(ev) => setImage(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="act-strat">Strategy</label>
            <select id="act-strat" value={strategy} disabled={busy} onChange={(ev) => setStrategy(ev.target.value)}>
              <option value="RollingUpdate">RollingUpdate</option>
              <option value="Canary">Canary</option>
              <option value="ManualBatch">ManualBatch</option>
            </select>
          </div>
          {strategy === "Canary" ? (
            <div className="field">
              <label htmlFor="act-canary">Canary traffic %</label>
              <input
                id="act-canary"
                type="number"
                min={0}
                max={100}
                value={canaryPct}
                disabled={busy}
                onChange={(ev) => setCanaryPct(ev.target.value)}
              />
            </div>
          ) : null}
        </div>
      ) : modal === "resize" ? (
        <div className="form-grid">
          <div className="field">
            <label htmlFor="act-it">Instance type *</label>
            {flavors.data && flavors.data.length > 0 ? (
              <select
                id="act-it"
                value={instanceType}
                disabled={busy}
                onChange={(ev) => setInstanceType(ev.target.value)}
              >
                <option value="">— select flavor —</option>
                {flavors.data.map((f) => {
                  const n = metaOf(f).name;
                  return (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  );
                })}
              </select>
            ) : (
              <input
                id="act-it"
                type="text"
                value={instanceType}
                disabled={busy}
                spellCheck={false}
                onChange={(ev) => setInstanceType(ev.target.value)}
              />
            )}
          </div>
          <div className="field">
            <label htmlFor="act-pool">Resource pool (optional)</label>
            {pools.data && pools.data.length > 0 ? (
              <select
                id="act-pool"
                value={resourcePool}
                disabled={busy}
                onChange={(ev) => setResourcePool(ev.target.value)}
              >
                <option value="">— keep current —</option>
                {pools.data.map((p) => {
                  const n = metaOf(p).name;
                  return (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  );
                })}
              </select>
            ) : (
              <input
                id="act-pool"
                type="text"
                value={resourcePool}
                disabled={busy}
                spellCheck={false}
                onChange={(ev) => setResourcePool(ev.target.value)}
              />
            )}
          </div>
        </div>
      ) : (
        <div className="form-grid">
          <div className="field">
            <label htmlFor="act-target-img">Target image *</label>
            <input
              id="act-target-img"
              type="text"
              value={targetImage}
              disabled={busy}
              spellCheck={false}
              placeholder="cr.example.com/library/my-dev:v1"
              onChange={(ev) => setTargetImage(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="act-reg">Registry (optional)</label>
            <input
              id="act-reg"
              type="text"
              value={registry}
              disabled={busy}
              spellCheck={false}
              onChange={(ev) => setRegistry(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="act-base">Base image (optional)</label>
            <input
              id="act-base"
              type="text"
              value={baseImage}
              disabled={busy}
              spellCheck={false}
              onChange={(ev) => setBaseImage(ev.target.value)}
            />
          </div>
        </div>
      )}
      {err ? (
        <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 8 }}>
          {err}
        </div>
      ) : null}
      <div className="row" style={{ marginTop: 10 }}>
        <button className="btn primary" disabled={busy} onClick={submit}>
          {busy ? t("drawer.submitting") : t("common.confirm")}
        </button>
        <button className="btn" disabled={busy} onClick={onCancel}>
          {t("common.cancel")}
        </button>
      </div>
    </div>
  );
}

/** Pod logs viewer with filter, auto-refresh, wrap toggle, and copy. */
export function LogsPanel({
  cluster,
  kind,
  name,
  workspace,
}: {
  cluster: string;
  kind: string;
  name: string;
  workspace: string;
}) {
  const { t } = useI18n();
  const [tailLines, setTailLines] = useState(200);
  const [container, setContainer] = useState("");
  const [previous, setPrevious] = useState(false);
  const [search, setSearch] = useState("");
  const [wrap, setWrap] = useState(true);
  const [autoFollow, setAutoFollow] = useState(false);

  const load = useCallback(
    (): Promise<LogsResult> =>
      fetchLogs(cluster, kind, name, workspace, {
        tailLines,
        container: container.trim() || undefined,
        previous,
      }),
    [cluster, kind, name, workspace, tailLines, container, previous],
  );

  const state = useAsync(load, [load]);

  useEffect(() => {
    if (!autoFollow) return;
    const timer = window.setInterval(() => state.reload(), 5000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoFollow, load]);

  const rawText = state.data?.text ?? "";
  const displayedText = search.trim()
    ? rawText
        .split("\n")
        .filter((line) => line.toLowerCase().includes(search.trim().toLowerCase()))
        .join("\n")
    : rawText;

  return (
    <div className="stack">
      <div className="form-grid">
        <div className="field">
          <label htmlFor="log-tail">Tail lines</label>
          <select id="log-tail" value={tailLines} onChange={(ev) => setTailLines(Number(ev.target.value))}>
            <option value={100}>100</option>
            <option value={200}>200</option>
            <option value={500}>500</option>
            <option value={1000}>1000</option>
          </select>
        </div>
        <div className="field">
          <label htmlFor="log-container">Container (optional)</label>
          <input
            id="log-container"
            type="text"
            value={container}
            placeholder="default first container"
            spellCheck={false}
            onChange={(ev) => setContainer(ev.target.value)}
          />
        </div>
        <div className="field">
          <label htmlFor="log-filter">Filter lines</label>
          <input
            id="log-filter"
            type="text"
            value={search}
            placeholder="grep substring…"
            spellCheck={false}
            onChange={(ev) => setSearch(ev.target.value)}
          />
        </div>
      </div>

      <div className="spread" style={{ flexWrap: "wrap" }}>
        <div className="row" style={{ gap: 10 }}>
          <label className="row" style={{ gap: 5, cursor: "pointer", fontSize: 12 }}>
            <input type="checkbox" checked={previous} onChange={(ev) => setPrevious(ev.target.checked)} />
            <span>Previous</span>
          </label>
          <label className="row" style={{ gap: 5, cursor: "pointer", fontSize: 12 }}>
            <input type="checkbox" checked={wrap} onChange={(ev) => setWrap(ev.target.checked)} />
            <span>Wrap</span>
          </label>
          <label className="row" style={{ gap: 5, cursor: "pointer", fontSize: 12 }}>
            <input type="checkbox" checked={autoFollow} onChange={(ev) => setAutoFollow(ev.target.checked)} />
            <span>Live (5s)</span>
          </label>
          {state.data?.pod ? (
            <span className="mono faint">
              {state.data.pod}
              {state.data.container ? `/${state.data.container}` : ""}
            </span>
          ) : null}
        </div>
        <div className="row" style={{ gap: 6 }}>
          <button
            type="button"
            className="btn btn-sm"
            disabled={!displayedText}
            onClick={() => void copyText(displayedText, "Copied logs to clipboard")}
          >
            <CopyIcon />
            <span>{t("common.copy")}</span>
          </button>
          <button type="button" className="btn btn-sm" disabled={state.pending} onClick={() => state.reload()}>
            <RefreshIcon spin={state.pending} />
            <span>{t("common.refresh")}</span>
          </button>
        </div>
      </div>

      {state.error ? (
        <Notice kind="error" message="Could not load logs." hint={errorLine(state.error)} />
      ) : (
        <pre
          className="log-screen mono"
          style={{
            whiteSpace: wrap ? "pre-wrap" : "pre",
            wordBreak: wrap ? "break-word" : "normal",
          }}
        >
          {state.pending && !state.data ? (
            "Loading logs…"
          ) : (
            displayedText || (
              <span className="muted">
                {search ? "(no matching log lines)" : "(no log output yet)"}
              </span>
            )
          )}
        </pre>
      )}
    </div>
  );
}

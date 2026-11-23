/**
 * Shared action modal form (`scale`, `rollout`, `resize`, `commitImage`) and
 * live container log viewer (`LogsPanel`) rendered inside `ResourceDetailPage`.
 */

import { useCallback, useEffect, useState } from "react";
import { fetchLogs, listFull, type LogsResult } from "../api";
import { useAsync } from "../useAsync";
import { errorLine } from "../useMutation";
import { Notice } from "../ui";
import { copyText } from "../toast";
import { CopyIcon, RefreshIcon } from "../icons";
import { useI18n } from "../i18n";
import { getPath, metaOf, type ActionModalKind } from "./definitions";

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

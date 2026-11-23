/**
 * Fleet Routing Queues panel (Layer 2 `/v1/workspaces/{workspace}/routingQueues`).
 *
 * Anchors logical workspace queue names to physical (cluster, resourcePool)
 * targets in Layer 2 Fleet mode. In Layer 1 Standalone mode, surfaces an honest
 * architecture boundary note explaining that local Kueue `Queue` CRDs handle
 * scheduling directly without cross-cluster routing bindings.
 */

import { useState } from "react";
import {
  deleteRoutingQueue,
  listRoutingQueues,
  upsertRoutingQueue,
  type RoutingQueue,
} from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet } from "../viewprops";
import { useI18n } from "../i18n";
import { Notice, Pill } from "../ui";
import { PlusIcon, RefreshIcon } from "../icons";
import { notify } from "../toast";

export function RoutingQueuesPanel({
  fleet,
  workspace,
  defaultCluster,
}: {
  fleet: Fleet;
  workspace: string;
  defaultCluster?: string;
}) {
  const { t } = useI18n();
  const isFleet = fleet.version?.mode !== "standalone";
  const canEdit = fleet.capabilities.canManageWorkspaces;

  const queues = useAsync(
    () => (isFleet && workspace ? listRoutingQueues(workspace) : Promise.resolve({ items: [], total: 0 })),
    [isFleet, workspace],
  );

  const [adding, setAdding] = useState(false);
  const [name, setName] = useState("");
  const [cluster, setCluster] = useState(defaultCluster || fleet.clusters[0]?.name || "");
  const [resourcePool, setResourcePool] = useState("");
  const [guaranteedGpus, setGuaranteedGpus] = useState("");
  const [burstGpus, setBurstGpus] = useState("");
  const [priorityClass, setPriorityClass] = useState("");

  const saveMut = useMutation(
    async () => {
      const qName = name.trim();
      const targetCluster = cluster.trim();
      if (!qName || !targetCluster) {
        throw new Error(`${t("rq.name")} & ${t("rq.cluster")} required`);
      }
      await upsertRoutingQueue(workspace, {
        name: qName,
        cluster: targetCluster,
        resourcePool: resourcePool.trim() || undefined,
        guaranteedGpus: guaranteedGpus ? Number(guaranteedGpus) : undefined,
        burstGpus: burstGpus ? Number(burstGpus) : undefined,
        priorityClass: priorityClass.trim() || undefined,
      });
      return { qName, targetCluster };
    },
    (res) => {
      notify(t("rq.savedToast", { name: res.qName, cluster: res.targetCluster }), "success");
      setName("");
      setResourcePool("");
      setGuaranteedGpus("");
      setBurstGpus("");
      setPriorityClass("");
      setAdding(false);
      queues.reload();
    },
  );

  const delMut = useMutation(
    async (qName: string) => {
      await deleteRoutingQueue(workspace, qName);
      return qName;
    },
    (qName) => {
      notify(t("rq.deletedToast", { name: qName }), "info");
      queues.reload();
    },
  );

  if (!isFleet) {
    return (
      <div className="boundary-banner">
        <Pill label={t("layer.l1Short")} />
        <span>{t("rq.l1Notice")}</span>
      </div>
    );
  }

  if (!workspace) {
    return (
      <div className="boundary-banner">
        <Pill label={t("layer.l2Short")} tone="live" />
        <span>{t("rq.selectWs")}</span>
      </div>
    );
  }

  const items: RoutingQueue[] = queues.data?.items ?? [];

  return (
    <div className="card" style={{ padding: "12px 14px" }}>
      <div className="spread" style={{ marginBottom: 8 }}>
        <div>
          <div className="row" style={{ gap: 6 }}>
            <span className="eyebrow" style={{ margin: 0 }}>
              {t("rq.title")}
            </span>
            <Pill label={t("layer.l2Short")} tone="live" />
            <Pill label={workspace} />
          </div>
          <p className="muted" style={{ margin: "3px 0 0", fontSize: 12 }}>
            {t("rq.subtitle")}
          </p>
        </div>
        <div className="row" style={{ gap: 6, flexWrap: "nowrap" }}>
          <button
            type="button"
            className="icon-btn"
            disabled={queues.pending}
            onClick={() => queues.reload()}
            title={t("common.refresh")}
            aria-label={t("common.refresh")}
          >
            <RefreshIcon spin={queues.pending} />
          </button>
          {canEdit ? (
            <button
              type="button"
              className="btn btn-sm primary"
              onClick={() => {
                if (!cluster && fleet.clusters[0]?.name) {
                  setCluster(defaultCluster || fleet.clusters[0].name);
                }
                setAdding((v) => !v);
              }}
            >
              <PlusIcon />
              <span>{t("rq.addBtn")}</span>
            </button>
          ) : null}
        </div>
      </div>

      {queues.error ? (
        <Notice kind="warning" message={queues.error.message} hint={queues.error.hint ?? queues.error.code} />
      ) : null}
      {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}
      {delMut.error ? <Notice kind="error" message={errorLine(delMut.error)} /> : null}

      {adding && canEdit ? (
        <div className="rq-form">
          <div className="field">
            <label>{t("rq.name")}</label>
            <input
              type="text"
              placeholder="bj-h800"
              value={name}
              onChange={(ev) => setName(ev.target.value)}
            />
          </div>
          <div className="field">
            <label>{t("rq.cluster")}</label>
            <select value={cluster} onChange={(ev) => setCluster(ev.target.value)}>
              <option value="">—</option>
              {fleet.clusters.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label>{t("rq.pool")}</label>
            <input
              type="text"
              placeholder="h800-pool"
              value={resourcePool}
              onChange={(ev) => setResourcePool(ev.target.value)}
            />
          </div>
          <div className="field">
            <label>{t("rq.guaranteed")}</label>
            <input
              type="number"
              min={0}
              placeholder="8"
              value={guaranteedGpus}
              onChange={(ev) => setGuaranteedGpus(ev.target.value)}
            />
          </div>
          <div className="field">
            <label>{t("rq.burst")}</label>
            <input
              type="number"
              min={0}
              placeholder="32"
              value={burstGpus}
              onChange={(ev) => setBurstGpus(ev.target.value)}
            />
          </div>
          <div className="field">
            <label>{t("rq.priority")}</label>
            <input
              type="text"
              placeholder="high"
              value={priorityClass}
              onChange={(ev) => setPriorityClass(ev.target.value)}
            />
          </div>
          <div className="row" style={{ alignItems: "flex-end", gap: 6 }}>
            <button
              type="button"
              className="btn primary btn-sm"
              disabled={saveMut.pending}
              onClick={() => saveMut.run("save", undefined)}
            >
              {t("common.save")}
            </button>
            <button type="button" className="btn btn-sm" onClick={() => setAdding(false)}>
              {t("common.cancel")}
            </button>
          </div>
        </div>
      ) : null}

      {items.length === 0 ? (
        <div className="mono muted" style={{ fontSize: 12, paddingTop: 4 }}>
          {t("rq.empty", { ws: workspace })}
        </div>
      ) : (
        <div style={{ overflowX: "auto", marginTop: 8 }}>
          <table className="mac-table">
            <thead>
              <tr>
                <th>{t("rq.name")}</th>
                <th>{t("rq.cluster")}</th>
                <th>{t("rq.pool")}</th>
                <th>{t("rq.guaranteed")}</th>
                <th>{t("rq.burst")}</th>
                <th>{t("rq.priority")}</th>
                {canEdit ? <th className="ve-sticky-op">{t("common.actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {items.map((q) => (
                <tr key={q.id || q.name}>
                  <td className="mono" style={{ fontWeight: 600 }}>
                    {q.name}
                  </td>
                  <td className="mono">{q.cluster}</td>
                  <td className={`mono ${!q.resourcePool ? "cell-zero" : ""}`.trim()}>
                    {q.resourcePool || "—"}
                  </td>
                  <td className="mono">{q.guaranteedGpus ?? 0}</td>
                  <td className="mono">{q.burstGpus ?? 0}</td>
                  <td className={`mono ${!q.priorityClass ? "cell-zero" : ""}`.trim()}>
                    {q.priorityClass || "—"}
                  </td>
                  {canEdit ? (
                    <td className="ve-sticky-op">
                      <div className="ve-op-links">
                        <button
                          type="button"
                          className="ve-link-action danger"
                          disabled={delMut.pending}
                          onClick={() => delMut.run(q.name, q.name)}
                        >
                          {t("common.delete")}
                        </button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

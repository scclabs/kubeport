/**
 * Cluster detail: live state and full resource management for every Layer 1
 * KubePort CRD (all 30 kinds across tenancy, compute, sandbox, images,
 * storage/catalog, and gateway/metering).
 *
 * Every kind supports listing with rich spec/status columns, guided + JSON
 * creation, inspection, Server-Side Apply editing, lifecycle actions, log
 * streaming (where applicable), sandbox exec/release, and two-step deletion.
 */

import { useState } from "react";
import {
  clusterOverview,
  execSandbox,
  listFull,
  releaseSandboxClaim,
  type Cluster,
  type ExecResult,
  type ProjectedObject,
} from "../api";
import { href } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { ClusterPill, Empty, Meter, Notice, PageHead, Pill, phaseToneForObject, timeAgo } from "../ui";
import {
  CATEGORIES,
  findResource,
  getPath,
  metaOf,
  phaseOf,
  type ResourceDef,
} from "../resources/definitions";
import { CreateDrawer } from "../resources/CreateDrawer";
import { InspectDrawer } from "../resources/InspectDrawer";
import { Builds, SyncAction, buildTarget, peersOf, type RegistryPeer } from "./ImageCenter";

export function ClusterView({ route, fleet, workspace }: ViewProps) {
  const cluster =
    fleet.clusters.find((c) => c.name === route.cluster) ??
    (fleet.version?.mode === "standalone" ? fleet.clusters[0] : undefined);

  if (!cluster) {
    return (
      <main className="main">
        <PageHead title="Unknown cluster" lede="This cluster is not registered with the hub." />
        <Notice
          kind="error"
          message={`No ManagedCluster named ${route.cluster ?? "—"}.`}
          hint="Run `kpctl cluster list` to see what is registered."
        />
        <div style={{ marginTop: 16 }}>
          <a className="btn" href={href({ view: "overview" })}>
            Back to fleet
          </a>
        </div>
      </main>
    );
  }

  const def = findResource(route.tab ?? "resourcepools");
  const category = CATEGORIES.find((c) => c.id === def.category);

  return (
    <main className="main">
      <PageHead
        title={def.label}
        lede={`${category ? category.label + " · " : ""}${def.description}`}
        actions={<ClusterPill cluster={cluster} />}
      />
      <div className="detail-grid">
        <div className="stack">
          <ResourceManager
            key={def.id}
            cluster={cluster.name}
            def={def}
            workspace={workspace}
            workspaces={fleet.workspaces}
            onFleetReload={fleet.reload}
          />
        </div>
        <div className="stack">
          <Facts cluster={cluster} />
          <Pods cluster={cluster.name} />
        </div>
      </div>
    </main>
  );
}

function ResourceManager({
  cluster,
  def,
  workspace,
  workspaces,
  onFleetReload,
}: {
  cluster: string;
  def: ResourceDef;
  workspace: string;
  workspaces: string[];
  onFleetReload: () => void;
}) {
  const scope = def.namespaced ? workspace || undefined : undefined;
  const full = useAsync(() => listFull(cluster, def.id, scope), [cluster, def.id, scope]);
  const registries = useAsync(
    () => (def.id === "imagebuilds" ? listFull(cluster, "imageregistries") : Promise.resolve([])),
    [cluster, def.id],
  );

  const [creating, setCreating] = useState(false);
  const [inspecting, setInspecting] = useState<{
    object: Record<string, unknown>;
    tab: "overview" | "edit" | "logs";
  } | null>(null);
  const [debugging, setDebugging] = useState<{ name: string; ns: string } | null>(null);
  const [filter, setFilter] = useState("");

  const changed = () => {
    full.reload();
    if (def.id === "imagebuilds") {
      registries.reload();
    }
    if (def.id === "workspaces") {
      onFleetReload();
    }
  };

  const peers = def.id === "imagebuilds" ? peersOf(registries.data) : [];

  const allItems = full.data ?? [];
  const trimmedFilter = filter.trim().toLowerCase();
  const items = trimmedFilter
    ? allItems.filter((item) => {
        const m = metaOf(item);
        const p = phaseOf(item);
        return (
          m.name.toLowerCase().includes(trimmedFilter) ||
          (m.namespace ?? "").toLowerCase().includes(trimmedFilter) ||
          p.toLowerCase().includes(trimmedFilter)
        );
      })
    : allItems;

  return (
    <section className="stack">
      {/* Resource toolbar */}
      <div className="spread" style={{ flexWrap: "wrap" }}>
        <div className="row" style={{ gap: 8 }}>
          <span className="pill">
            <span className="dot" />
            {def.namespaced ? (workspace ? `ns: ${workspace}` : "all namespaces") : "cluster-scoped"}
          </span>
          <span className="mono faint">
            {allItems.length} {allItems.length === 1 ? "object" : "objects"}
          </span>
        </div>

        <div className="row">
          {allItems.length > 0 ? (
            <input
              type="text"
              aria-label={`Filter ${def.label}`}
              placeholder="filter by name…"
              value={filter}
              spellCheck={false}
              style={{ height: 32, width: 170 }}
              onChange={(ev) => setFilter(ev.target.value)}
            />
          ) : null}
          <button className="btn" disabled={full.pending} onClick={() => full.reload()}>
            {full.pending ? "Refreshing…" : "Refresh"}
          </button>
          <button className="btn primary" onClick={() => setCreating(true)}>
            + New {def.kind}
          </button>
        </div>
      </div>

      {/* Specialized status / write panels */}
      {def.id === "resourcepools" ? <ResourcePoolPanel full={full.data} /> : null}
      {def.id === "sandboxpools" ? <PoolPanel full={full.data} /> : null}
      {def.id === "rljobs" ? <RoleTopology full={full.data} /> : null}
      {def.id === "benchmarksuites" ? <LadderPanel full={full.data} /> : null}
      {def.id === "imagebuilds" ? (
        <Builds
          cluster={cluster}
          workspace={workspace}
          registries={registries.data}
          list={
            full.data
              ? {
                  total: full.data.length,
                  items: full.data.map((o) => ({
                    kind: "ImageBuild",
                    name: metaOf(o).name,
                    namespace: metaOf(o).namespace,
                    phase: phaseOf(o),
                    createdAt: metaOf(o).creationTimestamp,
                  })),
                }
              : undefined
          }
          onChanged={changed}
        />
      ) : null}

      {/* Main resource table */}
      <div className="table-wrap">
        <ResourceTable
          cluster={cluster}
          def={def}
          workspace={workspace}
          pending={full.pending && !full.data}
          error={full.error}
          items={items}
          peers={peers}
          onInspect={(object, tab) => setInspecting({ object, tab })}
          onDebug={(name, ns) => setDebugging({ name, ns })}
          onChanged={changed}
          onCreate={() => setCreating(true)}
        />
      </div>

      {/* Create Drawer */}
      {creating ? (
        <CreateDrawer
          cluster={cluster}
          def={def}
          workspace={workspace}
          workspaces={workspaces}
          onClose={() => setCreating(false)}
          onCreated={changed}
        />
      ) : null}

      {/* Inspect / Edit / Actions / Logs / Delete Drawer */}
      {inspecting ? (
        <InspectDrawer
          cluster={cluster}
          def={def}
          object={inspecting.object}
          initialTab={inspecting.tab}
          workspace={workspace}
          onClose={() => setInspecting(null)}
          onChanged={changed}
          onOpenSandboxDebug={(name, ns) => setDebugging({ name, ns })}
        />
      ) : null}

      {/* SandboxClaim Exec & Release Drawer */}
      {debugging ? (
        <SandboxDrawer
          cluster={cluster}
          workspace={debugging.ns || workspace}
          claim={debugging.name}
          onClose={() => setDebugging(null)}
          onChanged={changed}
        />
      ) : null}
    </section>
  );
}

/** GPU & node capacity overview above the ResourcePools table. */
function ResourcePoolPanel({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const pools = full ?? [];
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        pool capacity · live GPU and node allocation
      </div>
      <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(220px, 1fr))", gap: 14 }}>
        {pools.map((p) => {
          const m = metaOf(p);
          const total = Number(getPath(p, "status.totalGPUs") ?? 0);
          const free = Number(getPath(p, "status.availableGPUs") ?? 0);
          const used = Math.max(0, total - free);
          const nodes = Number(getPath(p, "status.nodeCount") ?? 0);
          const disp = String(getPath(p, "spec.displayName") ?? m.name);
          return (
            <div key={m.name} className="stack" style={{ gap: 6 }}>
              <div className="spread">
                <span className="name">{m.name}</span>
                <span className="mono faint">{nodes > 0 ? `${nodes} nodes` : disp}</span>
              </div>
              {total > 0 ? (
                <Meter label={`GPUs used (${free} free)`} used={used} total={total} />
              ) : (
                <div className="mono faint">CPU-only pool · {disp}</div>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

function ResourceTable({
  cluster,
  def,
  workspace,
  pending,
  error,
  items,
  peers,
  onInspect,
  onDebug,
  onChanged,
  onCreate,
}: {
  cluster: string;
  def: ResourceDef;
  workspace: string;
  pending: boolean;
  error: { code: string; message: string; hint?: string } | undefined;
  items: Array<Record<string, unknown>>;
  peers: RegistryPeer[];
  onInspect: (obj: Record<string, unknown>, tab: "overview" | "edit" | "logs") => void;
  onDebug: (name: string, ns: string) => void;
  onChanged: () => void;
  onCreate: () => void;
}) {
  if (pending) {
    return <div className="skeleton" style={{ margin: 20 }} />;
  }
  if (error) {
    return (
      <div style={{ padding: 12 }}>
        <Notice
          kind="error"
          message={
            error.code === "FORBIDDEN"
              ? `Your identity may not list ${def.label.toLowerCase()} here.`
              : `Could not list ${def.label.toLowerCase()}.`
          }
          hint={error.hint ?? error.message}
        />
      </div>
    );
  }
  if (items.length === 0) {
    return (
      <div style={{ padding: 16 }}>
        <Empty
          title={`No ${def.label.toLowerCase()} found`}
          body={
            def.namespaced && workspace
              ? `Nothing exists in workspace "${workspace}" yet. Create one or switch workspace scope.`
              : `Click "+ New ${def.kind}" to create the first ${def.kind} in this cluster.`
          }
        />
        <div style={{ textAlign: "center", marginTop: 12 }}>
          <button className="btn primary" onClick={onCreate}>
            + New {def.kind}
          </button>
        </div>
      </div>
    );
  }

  return (
    <table>
      <thead>
        <tr>
          <th>Name</th>
          {def.namespaced ? <th>Namespace</th> : null}
          {def.columns.map((col) => (
            <th key={col.label}>{col.label}</th>
          ))}
          <th>Phase</th>
          <th>Age</th>
          <th style={{ textAlign: "right" }}>Actions</th>
        </tr>
      </thead>
      <tbody>
        {items.map((o) => {
          const m = metaOf(o);
          const phase = phaseOf(o);
          const objNs = def.namespaced ? m.namespace || workspace || "" : "";
          const targetImg =
            def.id === "imagebuilds"
              ? buildTarget({ ...o, kind: "ImageBuild", name: m.name } as ProjectedObject)
              : "";
          return (
            <tr key={`${m.namespace ?? ""}/${m.name}`}>
              <td>
                <button
                  type="button"
                  className="link-btn name"
                  onClick={() => onInspect(o, "overview")}
                  title={`Manage ${m.name}`}
                >
                  {m.name}
                </button>
              </td>
              {def.namespaced ? <td className="mono faint">{m.namespace || "—"}</td> : null}
              {def.columns.map((col) => (
                <td key={col.label} className={col.mono ? "mono" : ""}>
                  <span className="cell-clip" title={col.value(o)}>
                    {col.value(o)}
                  </span>
                </td>
              ))}
              <td>
                {phase ? (
                  <Pill label={phase} tone={phaseToneForObject(phase)} />
                ) : (
                  <span className="faint">—</span>
                )}
              </td>
              <td className="mono faint">{timeAgo(m.creationTimestamp)}</td>
              <td style={{ textAlign: "right", whiteSpace: "nowrap" }}>
                <div className="row" style={{ justifyContent: "flex-end", gap: 6, flexWrap: "nowrap" }}>
                  {def.hasSandboxDebug ? (
                    <button
                      className="btn btn-sm"
                      title={`Run commands in ${m.name}`}
                      onClick={() => onDebug(m.name, objNs)}
                    >
                      Debug
                    </button>
                  ) : null}
                  {def.hasLogs ? (
                    <button
                      className="btn btn-sm"
                      title={`View pod logs for ${m.name}`}
                      onClick={() => onInspect(o, "logs")}
                    >
                      Logs
                    </button>
                  ) : null}
                  {def.id === "imagebuilds" && targetImg && peers.length > 0 ? (
                    <SyncAction
                      cluster={cluster}
                      workspace={objNs}
                      targetImage={targetImg}
                      peers={peers}
                      onChanged={onChanged}
                    />
                  ) : null}
                  <button
                    className="btn btn-sm"
                    title={`Inspect, edit, run actions, or delete ${m.name}`}
                    onClick={() => onInspect(o, "overview")}
                  >
                    Manage
                  </button>
                </div>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

/** PoolPanel is the sandbox hot-pool readout. */
function PoolPanel({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const pools = (full ?? []) as Array<{
    metadata?: { name?: string; namespace?: string };
    status?: { phase?: string; warm?: number; claimed?: number; total?: number; claimsPerSecond?: string };
  }>;
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        hot pools · warm capacity is what makes a claim instant
      </div>
      <div className="stack">
        {pools.map((p) => {
          const name = p.metadata?.name ?? "—";
          const st = p.status ?? {};
          const warm = st.warm ?? 0;
          const total = st.total ?? 0;
          return (
            <div key={`${p.metadata?.namespace ?? ""}/${name}`} className="stack" style={{ gap: 6 }}>
              <div className="spread">
                <span className="name">{name}</span>
                <span className="mono faint">
                  {st.phase ?? "—"}
                  {st.claimsPerSecond ? ` · ${st.claimsPerSecond} claims/s` : ""}
                  {p.metadata?.namespace ? ` · ${p.metadata.namespace}` : ""}
                </span>
              </div>
              <Meter label="warm / total" used={warm} total={total} />
              <div className="mono faint">
                warm {warm} · claimed {st.claimed ?? 0} · total {total}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** RoleTopology draws an RLJob as the three roles it is: rollout, environment and trainer. */
function RoleTopology({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const jobs = (full ?? []) as Array<{
    metadata?: { name?: string; namespace?: string };
    spec?: {
      rollout?: { replicas?: number };
      environment?: { concurrency?: number } | null;
      trainer?: { nodes?: number };
    };
    status?: {
      phase?: string;
      step?: number;
      totalSteps?: number;
      rolloutReady?: boolean;
      envReady?: boolean;
      trainerReady?: boolean;
      lastWeightSyncTime?: string;
      latestCheckpoint?: string;
    };
  }>;
  if (jobs.length === 0) {
    return null;
  }
  const role = (label: string, ready: boolean | undefined, present: boolean, count?: number) =>
    present ? (
      <Pill
        label={`${label} ${count ? `${count}× ` : ""}${ready ? "ready" : "starting"}`}
        tone={ready ? "ready" : "degraded"}
      />
    ) : null;
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        role topology · rollout regenerates, environment evaluates, trainer updates
      </div>
      <div className="stack">
        {jobs.map((j) => {
          const name = j.metadata?.name ?? "—";
          const st = j.status ?? {};
          const step = st.step ?? 0;
          const total = st.totalSteps ?? 0;
          return (
            <div key={`${j.metadata?.namespace ?? ""}/${name}`} className="stack" style={{ gap: 6 }}>
              <div className="spread">
                <span className="name">{name}</span>
                <span className="mono faint">
                  {st.phase ?? "—"}
                  {j.metadata?.namespace ? ` · ${j.metadata.namespace}` : ""}
                </span>
              </div>
              <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                {role("rollout", st.rolloutReady, Boolean(j.spec?.rollout), j.spec?.rollout?.replicas)}
                {role("env", st.envReady, Boolean(j.spec?.environment), j.spec?.environment?.concurrency)}
                {role("trainer", st.trainerReady, Boolean(j.spec?.trainer), j.spec?.trainer?.nodes)}
              </div>
              {total > 0 ? <Meter label="optimization step" used={step} total={total} /> : null}
              <div className="mono faint">
                weights synced {timeAgo(st.lastWeightSyncTime)}
                {st.latestCheckpoint ? ` · checkpoint ${st.latestCheckpoint}` : ""}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** LadderPanel draws a BenchmarkSuite as the sweep it is. */
function LadderPanel({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const suites = (full ?? []) as Array<{
    metadata?: { name?: string; namespace?: string };
    spec?: { pattern?: string; ladder?: number[]; rdma?: boolean };
    status?: { phase?: string; currentStep?: number; bestThroughput?: string; results?: unknown[] };
  }>;
  if (suites.length === 0) {
    return null;
  }
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        scale ladder · one throughput per worker count
      </div>
      <div className="stack">
        {suites.map((s) => {
          const name = s.metadata?.name ?? "—";
          const st = s.status ?? {};
          const ladder = s.spec?.ladder ?? [];
          const at = st.currentStep ?? 0;
          return (
            <div key={`${s.metadata?.namespace ?? ""}/${name}`} className="stack" style={{ gap: 6 }}>
              <div className="spread">
                <span className="name">{name}</span>
                <span className="mono faint">
                  {s.spec?.pattern ?? "—"} · {st.phase ?? "—"}
                  {s.spec?.rdma ? " · rdma" : ""}
                  {s.metadata?.namespace ? ` · ${s.metadata.namespace}` : ""}
                </span>
              </div>
              {ladder.length > 0 ? <Meter label="ladder step" used={at} total={ladder.length} /> : null}
              <div className="mono faint">
                {ladder.length > 0 ? `at ${ladder[Math.min(at, ladder.length - 1)] ?? "—"} workers` : "no ladder"}
                {st.bestThroughput ? ` · best ${st.bestThroughput}` : ""}
                {st.results ? ` · ${st.results.length} results` : ""}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

interface ClaimDetail {
  pool?: string;
  phase?: string;
  sandboxName?: string;
  expiresAt?: string;
  podName?: string;
}

function detailOf(full: Array<Record<string, unknown>> | undefined, name: string): ClaimDetail {
  const found = (full ?? []).find((obj) => (obj.metadata as { name?: string } | undefined)?.name === name);
  if (!found) {
    return {};
  }
  const spec = (found.spec ?? {}) as { pool?: string };
  const status = (found.status ?? {}) as ClaimDetail;
  return { pool: spec.pool, ...status };
}

/** SandboxDrawer is the sandbox debug control (`POST …/{claim}:exec` + `:release`). */
function SandboxDrawer({
  cluster,
  workspace,
  claim,
  onClose,
  onChanged,
}: {
  cluster: string;
  workspace: string;
  claim: string;
  onClose: () => void;
  onChanged: () => void;
}) {
  const name = claim;
  const [command, setCommand] = useState("echo hello from $(hostname)");
  const [container, setContainer] = useState("");
  const [commands, setCommands] = useState<string[]>([]);
  const [formError, setFormError] = useState("");
  const detail = useAsync(
    () => (workspace ? listFull(cluster, "sandboxclaims", workspace) : Promise.resolve([])),
    [cluster, workspace],
  );
  const info = detailOf(detail.data, name);

  const run = useMutation(
    async (): Promise<ExecResult> => {
      const trimmed = command.trim();
      const shellMatch = /^(?:\/bin\/)?sh\s+-c\s+(.+)$/.exec(trimmed);
      let argv: string[];
      if (shellMatch) {
        const inner = (shellMatch[1] ?? "").trim();
        const unwrapped =
          (inner.startsWith("'") && inner.endsWith("'")) || (inner.startsWith('"') && inner.endsWith('"'))
            ? inner.slice(1, -1)
            : inner;
        argv = ["sh", "-c", unwrapped];
      } else if (/[|&;<>()$`'"\\]/.test(trimmed)) {
        argv = ["sh", "-c", trimmed];
      } else {
        argv = trimmed.split(/\s+/);
      }
      return execSandbox(cluster, name, argv, workspace || undefined, container.trim() || undefined);
    },
    (result) => {
      setCommands((prev) => [...prev, formatExchange(command.trim(), result)]);
      detail.reload();
    },
  );

  const release = useMutation(
    () => releaseSandboxClaim(cluster, name, workspace || undefined),
    () => {
      onChanged();
      onClose();
    },
  );

  const submit = () => {
    if (!workspace) {
      setFormError("select a workspace in the top bar: the hub resolves the sandbox in that tenant's namespace");
      return;
    }
    if (!command.trim()) {
      setFormError("enter a command to run");
      return;
    }
    setFormError("");
    run.run(`ran on ${name}`, undefined);
  };

  const released = (info.phase ?? "").toLowerCase() === "released";
  const output = commands.join("\n\n");

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <aside
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-label={`Sandbox ${name}`}
        onClick={(ev) => ev.stopPropagation()}
      >
        <header className="drawer-head">
          <div>
            <div className="eyebrow">sandbox · debug · {workspace || "—"}</div>
            <h2 className="mono">{name}</h2>
            <div className="card-meta">
              pool {info.pool || "—"} · sandbox {info.sandboxName || "—"}
              {info.expiresAt ? ` · expires ${info.expiresAt}` : ""}
            </div>
          </div>
          <div className="row">
            {info.phase ? <Pill label={info.phase} tone={phaseToneForObject(info.phase)} /> : null}
            <button className="btn" onClick={onClose} aria-label="Close sandbox debug">
              Close
            </button>
          </div>
        </header>

        <div className="drawer-body">
          <div className="field">
            <label htmlFor="sandbox-command">Run a command</label>
            <div className="row">
              <input
                id="sandbox-command"
                type="text"
                value={command}
                spellCheck={false}
                autoComplete="off"
                disabled={run.pending || released}
                style={{ flex: "1 1 240px" }}
                onChange={(ev) => setCommand(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    submit();
                  }
                }}
              />
              <button className="btn primary" disabled={run.pending || released} onClick={submit}>
                {run.pending ? "Running…" : "Exec"}
              </button>
            </div>
            <div className="row">
              <input
                type="text"
                aria-label="Container (optional)"
                placeholder="container (optional)"
                value={container}
                spellCheck={false}
                disabled={run.pending || released}
                style={{ flex: "1 1 200px" }}
                onChange={(ev) => setContainer(ev.target.value)}
              />
              <button
                className="btn"
                disabled={run.pending || released}
                onClick={() => {
                  if (!workspace) {
                    setFormError("select a workspace first: release needs the claim's namespace");
                    return;
                  }
                  setFormError("");
                  release.run(`released ${name}`, undefined);
                }}
                title="Return this claim's sandbox to its pool now"
              >
                {release.pending ? "Releasing…" : "Release"}
              </button>
            </div>
            <p className="mono muted" style={{ margin: "4px 0 0" }}>
              One command per call; stdout, stderr and the exit code come back separately.
            </p>
          </div>

          {formError ? (
            <div className="mono" style={{ color: "var(--warning-deep)" }}>
              {formError}
            </div>
          ) : null}
          {run.error ? (
            <Notice
              kind="error"
              message={run.error.code === "NOT_BOUND" ? "The claim has no sandbox yet." : "The command did not run."}
              hint={errorLine(run.error)}
            />
          ) : null}
          {release.error ? <Notice kind="error" message="Release failed." hint={errorLine(release.error)} /> : null}
          {released ? <Pill label="released · commands disabled" tone="degraded" /> : null}

          <div>
            <div className="eyebrow" style={{ marginBottom: 6 }}>
              output
            </div>
            <pre
              className="terminal-screen mono"
              style={{ margin: 0, whiteSpace: "pre-wrap", wordBreak: "break-word", overflow: "auto", maxHeight: 360 }}
            >
              {output || (
                <span className="muted">
                  Nothing run yet. `echo hello` is the safe first command: it proves exec reaches the pod without
                  assuming anything about the image.
                </span>
              )}
            </pre>
            {commands.length > 0 ? (
              <button className="btn" style={{ marginTop: 8 }} onClick={() => setCommands([])}>
                Clear
              </button>
            ) : null}
          </div>
        </div>
      </aside>
    </div>
  );
}

function formatExchange(command: string, result: ExecResult): string {
  const parts = [`$ ${command}`];
  if (result.stdout) {
    parts.push(result.stdout.replace(/\s+$/, ""));
  }
  if (result.stderr) {
    parts.push(`[stderr] ${result.stderr.replace(/\s+$/, "")}`);
  }
  if (result.exitCode !== 0) {
    parts.push(`[exit ${result.exitCode}]`);
  }
  return parts.join("\n");
}

function Facts({ cluster }: { cluster: Cluster }) {
  const caps = cluster.enabledCapabilities ?? [];
  const agentStatus =
    cluster.connectMode === "Tunnel"
      ? cluster.agentConnected
        ? cluster.agentSilent
          ? "connected (heartbeat silent)"
          : "connected"
        : "disconnected"
      : cluster.connectMode === "Local"
        ? "n/a (local)"
        : "n/a (direct)";
  const rows: Array<[string, string]> = [
    ["connect mode", cluster.connectMode],
    ["phase", cluster.phase || "Unknown"],
    ["kubernetes", cluster.kubernetesVersion || "—"],
    ["region", cluster.region || "—"],
    ["agent", agentStatus],
  ];
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        connection
      </div>
      {rows.map(([k, v]) => (
        <div key={k} className="spread" style={{ padding: "6px 0", borderBottom: "1px solid var(--hairline-soft)" }}>
          <span className="muted">{k}</span>
          <span className="mono">{v}</span>
        </div>
      ))}
      {caps.length > 0 ? (
        <div className="row" style={{ marginTop: 12 }}>
          {caps.map((cap) => (
            <Pill key={cap} label={cap} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

function Pods({ cluster }: { cluster: string }) {
  const overview = useAsync(() => clusterOverview(cluster), [cluster]);
  return (
    <div className="card">
      <div className="eyebrow">pods</div>
      <div style={{ marginTop: 10 }}>
        {overview.pending && !overview.data ? (
          <div className="skeleton" style={{ width: "60%" }} />
        ) : overview.error ? (
          <div className="mono muted">{overview.error.message}</div>
        ) : overview.data?.pods ? (
          <Meter label="running / total" used={overview.data.pods.running} total={overview.data.pods.total} />
        ) : (
          <div className="mono muted">unavailable</div>
        )}
      </div>
    </div>
  );
}

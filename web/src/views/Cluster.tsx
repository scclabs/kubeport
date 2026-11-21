/**
 * Cluster detail: live state, workloads per kind, and the connection facts an
 * operator needs when a cluster misbehaves.
 *
 * The workload tabs are driven by the hub's own kind table shape — `devboxes`,
 * `trainjobs`, and so on — so this page lists a kind the hub knows about
 * without knowing the CRD itself. Namespaced kinds are scoped by the workspace
 * selector in the top bar, which reaches the hub both as a query parameter and
 * as the `X-Kubeport-Workspace` header.
 *
 * Two tabs carry writes, and only where the kind's own model says a write is a
 * spec change: storage (create/delete a mount) and images (submit a build,
 * mirror it to a peer). Sandboxes get a control surface of their own —
 * exec into a claim and release it — because a claimed sandbox is the one
 * object whose usefulness is measured in what you can run inside it.
 */

import { useState } from "react";
import {
  clusterOverview,
  execSandbox,
  listFull,
  listKind,
  releaseSandboxClaim,
  type Cluster,
  type ExecResult,
  type ListResponse,
  type ProjectedObject,
} from "../api";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { ClusterPill, Empty, Meter, Notice, PageHead, Pill, phaseToneForObject, timeAgo } from "../ui";
import { Builds, SyncAction, buildTarget, peersOf, type RegistryPeer } from "./ImageCenter";
import { ObjectMounts, SharedVolumes } from "./Storage";

/**
 * The tabs follow the console's two-layer information architecture:
 *
 *   platform  the shared底座 — pools and queues, storage, the image dock,
 *             metering. Everything a tenant consumes without knowing which
 *             workload kind it is for.
 *   workspace the 智算 surface — dev boxes, training, inference, RL, sandboxes.
 *
 * Grouping is not cosmetic: it mirrors the chart's two operator deployments
 * (core and workload), so an operator looking at a cluster sees the same split
 * they configured. Each tab names a kind from the hub's table; a kind absent
 * from a cluster's modules simply lists empty rather than disappearing, which
 * keeps the layout stable across clusters with different module sets.
 */
const TABS: Array<{ id: string; kind: string; label: string; namespaced: boolean; group: "platform" | "workspace" }> = [
  { id: "resourcepools", kind: "resourcepools", label: "Pools & queues", namespaced: false, group: "platform" },
  { id: "instancetypes", kind: "instancetypes", label: "Instance types", namespaced: false, group: "platform" },
  { id: "sharedvolumes", kind: "sharedvolumes", label: "Shared storage", namespaced: false, group: "platform" },
  { id: "objectmounts", kind: "objectmounts", label: "Object mounts", namespaced: true, group: "platform" },
  { id: "clusterimages", kind: "clusterimages", label: "Images", namespaced: false, group: "platform" },
  { id: "imagebuilds", kind: "imagebuilds", label: "Image builds", namespaced: true, group: "platform" },
  { id: "devboxes", kind: "devboxes", label: "DevBoxes", namespaced: true, group: "workspace" },
  { id: "trainjobs", kind: "trainjobs", label: "Train jobs", namespaced: true, group: "workspace" },
  { id: "inferservices", kind: "inferservices", label: "Inference", namespaced: true, group: "workspace" },
  { id: "rljobs", kind: "rljobs", label: "RL jobs", namespaced: true, group: "workspace" },
  { id: "benchmarksuites", kind: "benchmarksuites", label: "Benchmarks", namespaced: true, group: "workspace" },
  { id: "sandboxpools", kind: "sandboxpools", label: "Sandbox pools", namespaced: true, group: "platform" },
  // The hot pool is the number that matters for claims: a pool at warm 0 is
  // technically healthy and hands out nothing, so it gets a panel above its
  // rows rather than a list row whose phase reads Running.
  { id: "sandboxclaims", kind: "sandboxclaims", label: "Sandboxes", namespaced: true, group: "workspace" },
];

export function ClusterView({ route, fleet, workspace }: ViewProps) {
  const cluster = fleet.clusters.find((c) => c.name === route.cluster);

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

  const tab = TABS.find((t) => t.id === route.tab) ?? TABS[0];

  return (
    <main className="main">
      <PageHead
        title={`${cluster.displayName || cluster.name} · ${cluster.name}`}
        lede={`${cluster.connectMode} mode${cluster.region ? " · " + cluster.region : ""}. Reads and writes are relayed as your API key's identity.`}
        actions={<ClusterPill cluster={cluster} />}
      />
      <div className="detail-grid">
        <div className="stack">
          <Workloads cluster={cluster.name} tab={tab} workspace={workspace} />
        </div>
        <div className="stack">
          <Facts cluster={cluster} />
          <Pods cluster={cluster.name} />
        </div>
      </div>
    </main>
  );
}

function Workloads({
  cluster,
  tab,
  workspace,
}: {
  cluster: string;
  tab: (typeof TABS)[number];
  workspace: string;
}) {
  const scope = tab.namespaced ? workspace || undefined : undefined;
  const list = useAsync(() => listKind(cluster, tab.kind, scope), [cluster, tab.kind, scope]);

  // Full objects are only needed by the tabs that render more than the
  // projected columns: the write panels, and the three status panels below.
  // Asking for them everywhere would double every page load for a column
  // nobody is reading.
  const needsFull =
    tab.id === "imagebuilds" ||
    tab.id === "rljobs" ||
    tab.id === "sandboxpools" ||
    tab.id === "benchmarksuites";
  const full = useAsync(
    () => (needsFull ? listFull(cluster, tab.kind, scope) : Promise.resolve([])),
    [cluster, tab.kind, scope, needsFull],
  );
  const registries = useAsync(
    () => (tab.id === "imagebuilds" ? listFull(cluster, "imageregistries") : Promise.resolve([])),
    [cluster, tab.id],
  );

  // Sandbox claims carry the pool and phase the debug drawer opens on.
  const claims = useAsync(
    () => (tab.id === "sandboxclaims" ? listFull(cluster, "sandboxclaims", scope) : Promise.resolve([])),
    [cluster, tab.id, scope],
  );
  const [debugging, setDebugging] = useState<string | undefined>(undefined);

  const changed = () => {
    list.reload();
    if (needsFull) {
      full.reload();
    }
    if (tab.id === "imagebuilds") {
      registries.reload();
    }
    if (tab.id === "sandboxclaims") {
      claims.reload();
    }
  };

  const peers = tab.id === "imagebuilds" ? peersOf(registries.data) : [];

  return (
    <section>
      <div className="spread" style={{ alignItems: "flex-start", gap: 16 }}>
        <div className="stack">
          {(["platform", "workspace"] as const).map((group) => (
            <div key={group}>
              <div className="eyebrow" style={{ marginBottom: 6 }}>
                {group === "platform" ? "base · pools, storage, images" : "compute · dev, train, serve, sandbox"}
              </div>
              <div className="tabs" role="tablist" aria-label={group}>
                {TABS.filter((t) => t.group === group).map((t) => (
                  <button
                    key={t.id}
                    role="tab"
                    aria-selected={t.id === tab.id}
                    onClick={() => navigate({ view: "cluster", cluster, tab: t.id, workspace: workspace || undefined })}
                  >
                    {t.label}
                  </button>
                ))}
              </div>
            </div>
          ))}
        </div>
      </div>

      {tab.id === "sharedvolumes" ? (
        <div style={{ marginTop: 12 }}>
          <SharedVolumes cluster={cluster} list={list.data} onChanged={changed} />
        </div>
      ) : tab.id === "objectmounts" ? (
        <div style={{ marginTop: 12 }}>
          <ObjectMounts cluster={cluster} workspace={workspace} list={list.data} onChanged={changed} />
        </div>
      ) : tab.id === "imagebuilds" ? (
        <div className="stack" style={{ marginTop: 12 }}>
          <Builds cluster={cluster} workspace={workspace} registries={registries.data} list={list.data} onChanged={changed} />
          <div className="table-wrap">
            <KindTable
              cluster={cluster}
              tab={tab}
              workspace={workspace}
              state={list}
              full={full.data}
              peers={peers}
              onChanged={changed}
            />
          </div>
        </div>
      ) : tab.id === "sandboxclaims" ? (
        <div className="stack" style={{ marginTop: 12 }}>
          <div className="table-wrap">
            <KindTable
              cluster={cluster}
              tab={tab}
              workspace={workspace}
              state={list}
              full={claims.data}
              onDebug={(name) => setDebugging(name)}
              onChanged={changed}
            />
          </div>
          {debugging ? (
            <SandboxDrawer
              cluster={cluster}
              workspace={workspace}
              claim={debugging}
              onClose={() => setDebugging(undefined)}
              onChanged={changed}
            />
          ) : null}
        </div>
      ) : tab.id === "sandboxpools" ? (
        <div className="stack" style={{ marginTop: 12 }}>
          <PoolPanel full={full.data} />
          <div className="table-wrap">
            <KindTable cluster={cluster} tab={tab} workspace={workspace} state={list} />
          </div>
        </div>
      ) : tab.id === "rljobs" ? (
        <div className="stack" style={{ marginTop: 12 }}>
          <RoleTopology full={full.data} />
          <div className="table-wrap">
            <KindTable cluster={cluster} tab={tab} workspace={workspace} state={list} />
          </div>
        </div>
      ) : tab.id === "benchmarksuites" ? (
        <div className="stack" style={{ marginTop: 12 }}>
          <LadderPanel full={full.data} />
          <div className="table-wrap">
            <KindTable cluster={cluster} tab={tab} workspace={workspace} state={list} />
          </div>
        </div>
      ) : (
        <div className="table-wrap" style={{ marginTop: 12 }}>
          <KindTable cluster={cluster} tab={tab} workspace={workspace} state={list} />
        </div>
      )}
    </section>
  );
}

/**
 * PoolPanel is the sandbox hot-pool readout.
 *
 * A pool's phase says it reconciled; its warm count says whether a claim will
 * be instant. Those are different facts, and only the second is why anyone runs
 * a pool, so it is drawn as a meter rather than left in a YAML field.
 */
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

/**
 * RoleTopology draws an RLJob as the three roles it is: rollout, environment
 * and trainer.
 *
 * The design calls this "角色拓扑监控", and it is a panel rather than a phase
 * pill because the failure mode it exists for is one role ready while another
 * is not — a job that reads Running while its trainer is still fetching
 * weights. Per-role readiness is what makes that visible.
 */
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

/**
 * LadderPanel draws a BenchmarkSuite as the sweep it is.
 *
 * The ladder is the point of the thousand-card run — 8, 64, 256, 1024 workers,
 * one throughput per step — so progress is the ladder position, not a bar over
 * an unknown total.
 */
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

/**
 * KindTable renders one kind's list, with the errors the list endpoint can
 * return and an optional actions column.
 *
 * It stays generic: a tab that has a write control passes the callbacks, and
 * one that does not renders exactly what it did before.
 */
function KindTable({
  cluster,
  tab,
  workspace,
  state,
  full,
  peers,
  onDebug,
  onChanged,
}: {
  cluster: string;
  tab: (typeof TABS)[number];
  workspace: string;
  state: ReturnType<typeof useAsync<ListResponse<ProjectedObject>>>;
  full?: Array<Record<string, unknown>>;
  peers?: RegistryPeer[];
  onDebug?: (name: string) => void;
  onChanged?: () => void;
}) {
  const list = state;
  if (list.pending && !list.data) {
    return <div className="skeleton" style={{ margin: 20 }} />;
  }
  if (list.error) {
    return (
      <div style={{ padding: 12 }}>
        <Notice
          kind="error"
          message={
            list.error.code === "FORBIDDEN"
              ? "Your key may not read this kind here."
              : `Could not list ${tab.label.toLowerCase()}.`
          }
          hint={list.error.hint ?? list.error.message}
        />
      </div>
    );
  }
  const items = list.data?.items ?? [];

  // The projected list has the columns; the full objects have the spec. Join
  // them by name so an action column can name the image a build produces.
  const targetOf = (name: string): string => {
    const found = (full ?? []).find((obj) => (obj.metadata as { name?: string } | undefined)?.name === name);
    return found ? buildTarget({ ...found, kind: "ImageBuild", name } as ProjectedObject) : "";
  };

  const hasActions = Boolean(onDebug) || (tab.id === "imagebuilds" && peers && onChanged);

  if (items.length === 0) {
    return (
      <div style={{ padding: 12 }}>
        <Empty title="Nothing here yet" body="Objects appear as soon as the modules in this cluster create them." />
      </div>
    );
  }

  return (
    <table>
      <thead>
        <tr>
          <th>Name</th>
          {tab.namespaced ? <th>Namespace</th> : null}
          <th>Phase</th>
          <th>Age</th>
          {hasActions ? (
            <th>
              <span className="a11y-only">Actions</span>
            </th>
          ) : null}
        </tr>
      </thead>
      <tbody>
        {items.map((o) => (
          <tr key={`${o.namespace ?? ""}/${o.name}`}>
            <td>
              <span className="name">{o.name}</span>
              {tab.id === "imagebuilds" && targetOf(o.name) ? (
                <div className="mono faint">{targetOf(o.name)}</div>
              ) : null}
            </td>
            {tab.namespaced ? <td className="mono faint">{o.namespace || "—"}</td> : null}
            <td>{o.phase ? <Pill label={String(o.phase)} tone={phaseToneForObject(String(o.phase))} /> : <span className="faint">—</span>}</td>
            <td className="mono faint">{timeAgo(o.createdAt)}</td>
            {hasActions ? (
              <td style={{ textAlign: "right" }}>
                {onDebug ? (
                  <button className="btn" title={`Open a shell control for ${o.name}`} onClick={() => onDebug(o.name)}>
                    Debug
                  </button>
                ) : null}
                {tab.id === "imagebuilds" && peers && onChanged ? (
                  targetOf(o.name) ? (
                    <SyncAction
                      cluster={cluster}
                      workspace={workspace}
                      targetImage={targetOf(o.name)}
                      peers={peers}
                      onChanged={onChanged}
                    />
                  ) : null
                ) : null}
              </td>
            ) : null}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** The subset of SandboxClaim the drawer shows. */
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

/**
 * SandboxDrawer is the sandbox debug control.
 *
 * It runs one command per submit through `POST …/{claim}:exec` and renders the
 * two streams and the exit code separately. Nothing here is a terminal: the hub
 * returns a finished result rather than a byte stream, so a command that needs
 * a TTY belongs in the SSH gateway. The drawer says that in place of pretending
 * otherwise.
 *
 * Release is the `release` action — a spec change the controller acts on — and
 * it is offered only while the claim can still be released, because the hub
 * reports a successful patch either way and the second one would confuse the
 * audit trail.
 */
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
      // The hub takes an argv list. Plain commands run directly; shell
      // metacharacters or quotes run through `sh -c` without double-wrapping.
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
      setCommands((prev) => [
        ...prev,
        formatExchange(command.trim(), result),
      ]);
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
            <div className="eyebrow">sandbox · debug</div>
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
              One command per call; stdout, stderr and the exit code come back separately. From the CLI run
              `kpctl sandbox exec {name} -- /bin/bash`.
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

/** formatExchange renders one result as the transcript block a person reads. */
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

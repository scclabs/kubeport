/**
 * Image center writes: submit a build, and mirror a result to another registry.
 *
 * There is one write primitive here — create an ImageBuild — because that is
 * how the image module models every image-producing operation. The mode is
 * what differs: `BuildKit` builds from a context, `Commit` snapshots a devbox,
 * `Import` mirrors an external reference, `Snapshot` exports a system disk.
 *
 * Cross-cluster sync is `spec.replicateTo`: the build pushes to its target
 * registry, then mirrors the result to the named peer registries after it
 * succeeds. Sync is therefore a second ImageBuild in `Import` mode pointed at a
 * peer, not a separate endpoint — the hub has no image-specific route, and
 * inventing a console-only one would be a second contract the CLI does not
 * share.
 *
 * Names are generated here rather than server-side: the kind API requires a
 * name on create and the image controller does not generate one, so a person
 * is not asked to invent a Kubernetes name for "build this image".
 */

import { useEffect, useState } from "react";
import { createKind, type FleetItem, type ListResponse, type ManagedCluster, type ProjectedObject } from "../api";
import { errorLine, useMutation } from "../useMutation";
import { Notice, Pill } from "../ui";
import { useI18n } from "../i18n";
import { notify } from "../toast";

const MODES = ["BuildKit", "Commit", "Import", "Snapshot", "BaseImageScript"] as const;
type Mode = (typeof MODES)[number];

/** Peer registries a build can mirror to, read from the ImageRegistry list. */
export interface RegistryPeer {
  /** Docker reference prefix, e.g. `harbor-shanghai.example.com`. */
  target: string;
  /** The name shown in the picker. */
  label: string;
}

/** peerReplicas is the shape ImageRegistry.spec.replicas has on the wire. */
interface RegistryReplica {
  name?: string;
  host?: string;
}

/**
 * peersOf walks the ImageRegistry objects on the cluster and returns every peer
 * the federation knows about, so the sync picker offers what the platform
 * actually configured instead of asking for a free-text cluster name.
 *
 * It reads the full objects, not the list projection: `replicas` lives in the
 * spec, and the list view drops spec.
 */
export function peersOf(registries: Array<Record<string, unknown>> | undefined): RegistryPeer[] {
  if (!registries) {
    return [];
  }
  const seen = new Set<string>();
  const peers: RegistryPeer[] = [];
  for (const item of registries) {
    const spec = item.spec as { replicas?: RegistryReplica[] } | undefined;
    for (const peer of spec?.replicas ?? []) {
      const host = (peer.host ?? "").trim();
      if (!host || seen.has(host)) {
        continue;
      }
      seen.add(host);
      peers.push({ target: host, label: peer.name ? `${peer.name} · ${host}` : host });
    }
  }
  return peers;
}

/** buildName derives a DNS-1123 name from a target reference plus a stamp. */
function buildName(targetImage: string): string {
  const base = targetImage
    .replace(/^[^/]*\//, "") // drop the registry host
    .replace(/[^a-z0-9-]+/gi, "-")
    .replace(/^-+|-+$/g, "")
    .toLowerCase()
    .slice(0, 40);
  const stamp = Date.now().toString(36);
  return `${base || "image"}-${stamp}`;
}

/** Docker references: an optional host, then a path and an optional tag. */
function validImage(value: string): boolean {
  return /^[a-zA-Z0-9]([a-zA-Z0-9._\/:-]*[a-zA-Z0-9])?$/.test(value) && !value.endsWith("/");
}

/** Builds is the submit form above the image-builds table. */
export function Builds({
  workspace,
  clusters,
  initialCluster,
  fleetRegistries,
  registries,
  list,
  onChanged,
}: {
  workspace: string;
  clusters?: ManagedCluster[];
  initialCluster?: string;
  fleetRegistries?: FleetItem[];
  /** Full ImageRegistry objects, for the mirror-to picker. */
  registries?: Array<Record<string, unknown>>;
  list: ListResponse<ProjectedObject> | undefined;
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const clusterOptions = clusters ?? [];
  const [targetCluster, setTargetCluster] = useState(
    () => initialCluster || clusterOptions[0]?.name || "",
  );
  useEffect(() => {
    if (initialCluster) {
      setTargetCluster(initialCluster);
    } else if (!targetCluster && clusterOptions.length > 0) {
      setTargetCluster(clusterOptions[0].name);
    }
  }, [initialCluster, clusterOptions, targetCluster]);
  const [mode, setMode] = useState<Mode>("BuildKit");
  const [target, setTarget] = useState("");
  const [contextURL, setContextURL] = useState("");
  const [dockerfile, setDockerfile] = useState("Dockerfile");
  const [base, setBase] = useState("");
  const [sourceRef, setSourceRef] = useState("");
  const [buildScript, setBuildScript] = useState("");
  const [platform, setPlatform] = useState("");
  const [replicate, setReplicate] = useState<string[]>([]);
  const [formError, setFormError] = useState("");

  const scopedRegistries = fleetRegistries
    ? fleetRegistries
        .filter((it) => !targetCluster || it.cluster === targetCluster)
        .map((it) => it.object)
    : registries;
  const peers = peersOf(scopedRegistries);

  const create = useMutation(
    (body: Record<string, unknown>) =>
      createKind("imagebuilds", body, workspace, targetCluster || undefined),
    () => {
      notify(
        zh ? `已提交镜像构建任务 ${target.trim()}` : `Submitted ${mode} build for ${target.trim()}`,
        "success",
      );
      setTarget("");
      setContextURL("");
      setBase("");
      setSourceRef("");
      setBuildScript("");
      setPlatform("");
      setReplicate([]);
      onChanged();
    },
  );

  const submit = () => {
    if (!workspace) {
      setFormError(
        zh
          ? "请先在左侧边栏选择一个工作空间：镜像构建需在工作空间命名空间内执行"
          : "Select a workspace in the sidebar: image builds run inside the workspace namespace",
      );
      return;
    }
    if (!target.trim() || !validImage(target.trim())) {
      setFormError(
        zh
          ? "目标镜像需为合法仓库引用，例如 harbor.example.com/acme/train:v3"
          : "Target image must be a registry reference, e.g. harbor.example.com/acme/train:v3",
      );
      return;
    }
    if (mode === "BuildKit" && !contextURL.trim()) {
      setFormError(
        zh
          ? "BuildKit 构建需要填写源码 Git 仓库地址"
          : "A BuildKit build needs a context: the git URL of the source tree",
      );
      return;
    }
    if ((mode === "Commit" || mode === "Snapshot") && !sourceRef.trim()) {
      setFormError(
        zh
          ? `${mode} 构建需指定要快照的开发机名称`
          : `A ${mode} build needs the devbox it snapshots`,
      );
      return;
    }
    if (mode === "Import" && !base.trim()) {
      setFormError(
        zh
          ? "Import 导入模式需填写外部源镜像地址"
          : "An import needs the external image to mirror",
      );
      return;
    }
    if (mode === "BaseImageScript" && (!base.trim() || !buildScript.trim())) {
      setFormError(
        zh
          ? "BaseImageScript 模式需同时填写基础镜像与构建脚本"
          : "BaseImageScript mode requires both a base image and a build script",
      );
      return;
    }
    setFormError("");
    const spec: Record<string, unknown> = {
      workspace,
      mode,
      targetImage: target.trim(),
    };
    if (base.trim()) {
      spec.baseImage = base.trim();
    }
    if (mode === "BuildKit") {
      spec.buildContext = {
        type: "Git",
        gitURL: contextURL.trim(),
        dockerfile: dockerfile.trim() || "Dockerfile",
      };
    }
    if (mode === "BaseImageScript" && buildScript.trim()) {
      spec.buildScript = buildScript.trim();
    }
    if (sourceRef.trim()) {
      spec.sourceRef = sourceRef.trim();
    }
    if (platform.trim()) {
      spec.platform = platform.trim();
    }
    if (replicate.length > 0) {
      spec.replicateTo = replicate;
    }
    create.run(`submitted ${mode} build for ${target.trim()}`, {
      metadata: { name: buildName(target.trim()) },
      spec,
    });
  };

  const busy = create.pending;

  return (
    <div className="card">
      <div className="spread" style={{ marginBottom: 10 }}>
        <div className="eyebrow">{zh ? "提交镜像构建任务 (ImageBuild)" : "Submit an image build"}</div>
        <div className="tabs" role="tablist" aria-label="Build mode">
          {MODES.map((m) => (
            <button key={m} role="tab" aria-selected={m === mode} disabled={busy} onClick={() => setMode(m)}>
              {m}
            </button>
          ))}
        </div>
      </div>
      <div className="form-grid">
        {clusterOptions.length > 1 ? (
          <div className="field">
            <label htmlFor="ib-cluster">{zh ? "目标集群" : "Target cluster"}</label>
            <select
              id="ib-cluster"
              value={targetCluster}
              disabled={busy}
              onChange={(ev) => {
                setTargetCluster(ev.target.value);
                setReplicate([]);
              }}
            >
              {clusterOptions.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.region ? `[${c.region}] ` : ""}
                  {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                </option>
              ))}
            </select>
          </div>
        ) : null}
        <div className="field">
          <label htmlFor="ib-target">{zh ? "目标镜像地址" : "Target image"}</label>
          <input
            id="ib-target"
            type="text"
            value={target}
            disabled={busy}
            spellCheck={false}
            autoComplete="off"
            placeholder="harbor.example.com/acme/train:v3"
            onChange={(ev) => setTarget(ev.target.value)}
          />
        </div>
        {mode === "BuildKit" ? (
          <>
            <div className="field">
              <label htmlFor="ib-context">{zh ? "构建上下文 (Git URL)" : "Context (git URL)"}</label>
              <input
                id="ib-context"
                type="text"
                value={contextURL}
                disabled={busy}
                spellCheck={false}
                placeholder="https://github.com/acme/train.git#main"
                onChange={(ev) => setContextURL(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ib-dockerfile">Dockerfile</label>
              <input
                id="ib-dockerfile"
                type="text"
                value={dockerfile}
                disabled={busy}
                spellCheck={false}
                onChange={(ev) => setDockerfile(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ib-base">{zh ? "基础镜像 (可选)" : "Base image"}</label>
              <input
                id="ib-base"
                type="text"
                value={base}
                disabled={busy}
                spellCheck={false}
                placeholder="pytorch/pytorch:2.4-cuda12.1"
                onChange={(ev) => setBase(ev.target.value)}
              />
            </div>
          </>
        ) : null}
        {mode === "Import" ? (
          <div className="field">
            <label htmlFor="ib-source-image">{zh ? "外部源镜像" : "Source image"}</label>
            <input
              id="ib-source-image"
              type="text"
              value={base}
              disabled={busy}
              spellCheck={false}
              placeholder="docker.io/library/ubuntu:24.04"
              onChange={(ev) => setBase(ev.target.value)}
            />
          </div>
        ) : null}
        {mode === "Commit" || mode === "Snapshot" ? (
          <div className="field">
            <label htmlFor="ib-source-ref">{zh ? "源开发机名称" : "Source devbox"}</label>
            <input
              id="ib-source-ref"
              type="text"
              value={sourceRef}
              disabled={busy}
              spellCheck={false}
              placeholder={zh ? "输入运行中的开发机名称" : "devbox name"}
              onChange={(ev) => setSourceRef(ev.target.value)}
            />
          </div>
        ) : null}
        {mode === "BaseImageScript" ? (
          <>
            <div className="field">
              <label htmlFor="ib-script-base">{zh ? "基础镜像" : "Base image"}</label>
              <input
                id="ib-script-base"
                type="text"
                value={base}
                disabled={busy}
                spellCheck={false}
                placeholder="pytorch/pytorch:2.4-cuda12.1"
                onChange={(ev) => setBase(ev.target.value)}
              />
            </div>
            <div className="field" style={{ gridColumn: "1 / -1" }}>
              <label htmlFor="ib-script">{zh ? "构建脚本 (Shell)" : "Build script (Shell)"}</label>
              <textarea
                id="ib-script"
                className="mono"
                rows={4}
                value={buildScript}
                disabled={busy}
                spellCheck={false}
                placeholder={"pip install --no-cache-dir vllm==0.6.3\napt-get update && apt-get install -y tmux"}
                onChange={(ev) => setBuildScript(ev.target.value)}
              />
            </div>
          </>
        ) : null}
        <div className="field">
          <label htmlFor="ib-platform">{zh ? "目标架构" : "Platform"}</label>
          <input
            id="ib-platform"
            type="text"
            value={platform}
            disabled={busy}
            spellCheck={false}
            placeholder="linux/amd64"
            onChange={(ev) => setPlatform(ev.target.value)}
          />
        </div>
        <div className="field">
          <label htmlFor="ib-replicate">{zh ? "同步复制到对端仓库" : "Also mirror to"}</label>
          {peers.length === 0 ? (
            <p className="mono muted" style={{ margin: 0, fontSize: 12 }}>
              {zh
                ? "当前集群暂无对端仓库配置；配置后也可在下方列表中发起同步"
                : "No peer registries configured; a sync can still be run from the table below"}
            </p>
          ) : (
            <select
              id="ib-replicate"
              multiple
              value={replicate}
              disabled={busy}
              size={Math.min(4, peers.length)}
              onChange={(ev) => {
                const chosen = Array.from(ev.target.selectedOptions, (o) => o.value);
                setReplicate(chosen);
              }}
            >
              {peers.map((p) => (
                <option key={p.target} value={p.target}>
                  {p.label}
                </option>
              ))}
            </select>
          )}
        </div>
        <div className="form-action">
          <button className="btn primary" disabled={busy} onClick={submit}>
            {busy ? (zh ? "提交中…" : "Submitting…") : zh ? "提交构建" : "Submit build"}
          </button>
        </div>
      </div>
      {formError ? (
        <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 10 }}>
          {formError}
        </div>
      ) : null}
      {create.error ? (
        <div style={{ marginTop: 12 }}>
          <Notice
            kind="error"
            message={zh ? "镜像构建提交失败" : "The build was not submitted."}
            hint={errorLine(create.error)}
          />
        </div>
      ) : null}
      {create.success ? <div className="mutation-ok mono">confirmed: {create.success}</div> : null}
      {list ? (
        <p className="muted" style={{ margin: "10px 0 0", fontSize: 12 }}>
          {zh
            ? `当前工作空间共 ${list.total} 条构建记录。提交后由集群内 image 控制器实时调度更新状态。`
            : `${list.total} build${list.total === 1 ? "" : "s"} in this workspace. Phase comes live from the cluster controller.`}
        </p>
      ) : null}
    </div>
  );
}

/**
 * SyncAction mirrors one finished image into a peer registry.
 *
 * It is `Import` with the source already in this registry and `replicateTo`
 * naming the peer, which is the description `kpctl image import` sends. The
 * target reference keeps the path and tag and swaps the host.
 */
export function SyncAction({
  workspace,
  cluster,
  targetImage,
  peers,
  onChanged,
}: {
  workspace: string;
  cluster?: string;
  /** The built image reference to copy. */
  targetImage: string;
  peers: RegistryPeer[];
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const [peer, setPeer] = useState(peers[0]?.target ?? "");
  const effectivePeer = peer && peers.some((p) => p.target === peer) ? peer : (peers[0]?.target ?? "");
  const sync = useMutation(
    (dest: string) => {
      const path = targetImage.replace(/^[^/]*\//, "");
      const name = buildName(`sync-${path}`);
      return createKind(
        "imagebuilds",
        {
          metadata: { name },
          spec: {
            workspace,
            mode: "Import",
            baseImage: targetImage,
            targetImage: `${dest}/${path}`,
            replicateTo: [dest],
          },
        },
        workspace,
        cluster,
      );
    },
    () => onChanged(),
  );

  if (peers.length === 0) {
    return null;
  }
  return (
    <span className="row" style={{ gap: 6, flexWrap: "nowrap" }}>
      <select
        aria-label={`Sync ${targetImage} to`}
        value={effectivePeer}
        disabled={sync.pending}
        style={{ height: 24, fontSize: 12, padding: "0 20px 0 6px" }}
        onChange={(ev) => setPeer(ev.target.value)}
      >
        {peers.map((p) => (
          <option key={p.target} value={p.target}>
            {p.label}
          </option>
        ))}
      </select>
      <button
        type="button"
        className="ve-link-action"
        disabled={sync.pending || !effectivePeer}
        onClick={() => sync.run(`synced ${targetImage} to ${effectivePeer}`, effectivePeer)}
        title={`Mirror ${targetImage} to ${effectivePeer}`}
      >
        {sync.pending ? (zh ? "同步中…" : "Syncing…") : zh ? "同步" : "Sync"}
      </button>
      {sync.error ? <Pill label={sync.error.code} tone="failed" /> : null}
      {sync.success ? <Pill label={zh ? "已提交" : "submitted"} tone="ready" /> : null}
    </span>
  );
}

/**
 * ImageMeta is what the table needs from a build: the image it produces, which
 * is what a person recognizes, rather than only the build object's name.
 */
export function buildTarget(item: ProjectedObject): string {
  const spec = (item as unknown as { spec?: { targetImage?: string } }).spec;
  return spec?.targetImage ?? "";
}

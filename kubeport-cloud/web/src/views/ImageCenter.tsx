/**
 * Image center writes: submit an ImageBuild.
 *
 * There is one write primitive here — create an ImageBuild — because that is
 * how the image module models every image-producing operation. The mode is
 * what differs: `BuildKit` builds from a context, `Commit` snapshots a devbox,
 * `Import` mirrors an external reference, `Snapshot` exports a system disk,
 * `BaseImageScript` customizes a base image with a shell script.
 *
 * Names are generated here rather than server-side: the kind API requires a
 * name on create and the image controller does not generate one, so a person
 * is not asked to invent a Kubernetes name for "build this image".
 */

import { useEffect, useState } from "react";
import { createKind, type ListResponse, type ManagedCluster, type ProjectedObject } from "../api";
import { errorLine, useMutation } from "../useMutation";
import { Notice } from "../ui";
import { useI18n } from "../i18n";
import { notify } from "../toast";

const MODES = ["BuildKit", "Commit", "Import", "Snapshot", "BaseImageScript"] as const;
type Mode = (typeof MODES)[number];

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
  list,
  onChanged,
}: {
  workspace: string;
  clusters?: ManagedCluster[];
  initialCluster?: string;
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
  const [formError, setFormError] = useState("");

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
 * ImageMeta is what the table needs from a build: the image it produces, which
 * is what a person recognizes, rather than only the build object's name.
 */
export function buildTarget(item: ProjectedObject): string {
  const spec = (item as unknown as { spec?: { targetImage?: string } }).spec;
  return spec?.targetImage ?? "";
}

import { useEffect, useState } from "react";
import { createKind, type ListResponse, type ManagedCluster, type ProjectedObject } from "../api";
import { errorLine, useMutation } from "../useMutation";
import { Notice } from "../ui";
import { PageSection } from "@/components/console/page";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { useI18n } from "../i18n";
import { notify } from "../toast";

const MODES = ["BuildKit", "Commit", "Import", "Snapshot", "BaseImageScript"] as const;
type Mode = (typeof MODES)[number];

function buildName(targetImage: string): string {
  const base = targetImage
    .replace(/^[^/]*\//, "")
    .replace(/[^a-z0-9-]+/gi, "-")
    .replace(/^-+|-+$/g, "")
    .toLowerCase()
    .slice(0, 40);
  const stamp = Date.now().toString(36);
  return `${base || "image"}-${stamp}`;
}

function validImage(value: string): boolean {
  return /^[a-zA-Z0-9]([a-zA-Z0-9._\/:-]*[a-zA-Z0-9])?$/.test(value) && !value.endsWith("/");
}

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
    <PageSection
      title={zh ? "提交镜像构建任务 (ImageBuild)" : "Submit an image build"}
      actions={
        <Tabs
          value={mode}
          onValueChange={(next) => {
            if (next && (MODES as readonly string[]).includes(next)) {
              setMode(next as Mode);
            }
          }}
        >
          <TabsList aria-label="Build mode" className="overflow-x-auto max-w-full">
            {MODES.map((m) => (
              <TabsTrigger key={m} value={m} disabled={busy}>
                {m}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      }
    >
      <div className="grid grid-cols-1 items-end gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
        {clusterOptions.length > 1 ? (
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="ib-cluster">{zh ? "目标集群" : "Target cluster"}</Label>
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
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="ib-target">{zh ? "目标镜像地址" : "Target image"}</Label>
          <Input
            id="ib-target"
            type="text"
            className="font-mono"
            value={target}
            disabled={busy}
            spellCheck={false}
            autoComplete="off"
            placeholder="harbor.example.com/acme/train:v3"
            onValueChange={setTarget}
          />
        </div>
        {mode === "BuildKit" ? (
          <>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-context">{zh ? "构建上下文 (Git URL)" : "Context (git URL)"}</Label>
              <Input
                id="ib-context"
                type="text"
                className="font-mono"
                value={contextURL}
                disabled={busy}
                spellCheck={false}
                placeholder="https://github.com/acme/train.git#main"
                onValueChange={setContextURL}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-dockerfile">Dockerfile</Label>
              <Input
                id="ib-dockerfile"
                type="text"
                className="font-mono"
                value={dockerfile}
                disabled={busy}
                spellCheck={false}
                onValueChange={setDockerfile}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-base">{zh ? "基础镜像 (可选)" : "Base image"}</Label>
              <Input
                id="ib-base"
                type="text"
                className="font-mono"
                value={base}
                disabled={busy}
                spellCheck={false}
                placeholder="pytorch/pytorch:2.4-cuda12.1"
                onValueChange={setBase}
              />
            </div>
          </>
        ) : null}
        {mode === "Import" ? (
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="ib-source-image">{zh ? "外部源镜像" : "Source image"}</Label>
            <Input
              id="ib-source-image"
              type="text"
              className="font-mono"
              value={base}
              disabled={busy}
              spellCheck={false}
              placeholder="docker.io/library/ubuntu:24.04"
              onValueChange={setBase}
            />
          </div>
        ) : null}
        {mode === "Commit" || mode === "Snapshot" ? (
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="ib-source-ref">{zh ? "源开发机名称" : "Source devbox"}</Label>
            <Input
              id="ib-source-ref"
              type="text"
              className="font-mono"
              value={sourceRef}
              disabled={busy}
              spellCheck={false}
              placeholder={zh ? "输入运行中的开发机名称" : "devbox name"}
              onValueChange={setSourceRef}
            />
          </div>
        ) : null}
        {mode === "BaseImageScript" ? (
          <>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-script-base">{zh ? "基础镜像" : "Base image"}</Label>
              <Input
                id="ib-script-base"
                type="text"
                className="font-mono"
                value={base}
                disabled={busy}
                spellCheck={false}
                placeholder="pytorch/pytorch:2.4-cuda12.1"
                onValueChange={setBase}
              />
            </div>
            <div className="flex flex-col gap-1.5 sm:col-span-2 lg:col-span-3">
              <Label htmlFor="ib-script">{zh ? "构建脚本 (Shell)" : "Build script (Shell)"}</Label>
              <Textarea
                id="ib-script"
                className="font-mono text-xs"
                rows={4}
                value={buildScript}
                disabled={busy}
                spellCheck={false}
                placeholder={"pip install --no-cache-dir vllm==0.6.3\napt-get update && apt-get install -y tmux"}
                onValueChange={setBuildScript}
              />
            </div>
          </>
        ) : null}
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="ib-platform">{zh ? "目标架构" : "Platform"}</Label>
          <Input
            id="ib-platform"
            type="text"
            className="font-mono"
            value={platform}
            disabled={busy}
            spellCheck={false}
            placeholder="linux/amd64"
            onValueChange={setPlatform}
          />
        </div>
        <div className="flex items-end">
          <Button disabled={busy} onClick={submit}>
            {busy ? (zh ? "提交中…" : "Submitting…") : zh ? "提交构建" : "Submit build"}
          </Button>
        </div>
      </div>
      {formError ? (
        <div className="mt-2.5 font-mono text-xs text-destructive">{formError}</div>
      ) : null}
      {create.error ? (
        <div className="mt-3">
          <Notice
            kind="error"
            message={zh ? "镜像构建提交失败" : "The build was not submitted."}
            hint={errorLine(create.error)}
          />
        </div>
      ) : null}
      {create.success ? <div className="mutation-ok mono">confirmed: {create.success}</div> : null}
      {list ? (
        <p className="m-0 mt-2.5 text-xs text-muted-foreground">
          {zh
            ? `当前工作空间共 ${list.total} 条构建记录。提交后由集群内 image 控制器实时调度更新状态。`
            : `${list.total} build${list.total === 1 ? "" : "s"} in this workspace. Phase comes live from the cluster controller.`}
        </p>
      ) : null}
    </PageSection>
  );
}

export function buildTarget(item: ProjectedObject): string {
  const spec = (item as unknown as { spec?: { targetImage?: string } }).spec;
  return spec?.targetImage ?? "";
}

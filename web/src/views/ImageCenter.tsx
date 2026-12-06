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

const SOURCE_MODES = ["Git", "Dockerfile", "Script"] as const;
type SourceMode = (typeof SOURCE_MODES)[number];

const REPOSITORY_RE = /^[a-z0-9]+([._-][a-z0-9]+)*(\/[a-z0-9]+([._-][a-z0-9]+)*)*$/;
const TAG_RE = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;

function buildName(repository: string): string {
  const base = repository
    .replace(/[^a-z0-9-]+/gi, "-")
    .replace(/^-+|-+$/g, "")
    .toLowerCase()
    .slice(0, 40);
  const stamp = Date.now().toString(36);
  return `${base || "image"}-${stamp}`;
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

  const [mode, setMode] = useState<SourceMode>("Git");
  const [repository, setRepository] = useState("");
  const [tagsText, setTagsText] = useState("latest");
  const [registry, setRegistry] = useState("");
  const [gitURL, setGitURL] = useState("");
  const [gitRevision, setGitRevision] = useState("main");
  const [dockerfilePath, setDockerfilePath] = useState("Dockerfile");
  const [inlineDockerfile, setInlineDockerfile] = useState("FROM ubuntu:24.04\nRUN apt-get update && apt-get install -y curl");
  const [baseImage, setBaseImage] = useState("");
  const [script, setScript] = useState("");
  const [formError, setFormError] = useState("");

  const create = useMutation(
    (body: Record<string, unknown>) =>
      createKind("imagebuilds", body, workspace, targetCluster || undefined),
    () => {
      notify(
        zh
          ? `已提交镜像构建任务 ${repository.trim()}`
          : `Submitted ${mode} build for ${repository.trim()}`,
        "success",
      );
      setRepository("");
      setGitURL("");
      setBaseImage("");
      setScript("");
      onChanged();
    },
  );

  const submit = () => {
    if (!workspace) {
      setFormError(
        zh
          ? "请先在左侧边栏选择一个工作空间：ImageBuild 需在工作空间命名空间内执行"
          : "Select a workspace in the sidebar: ImageBuild runs inside the workspace namespace",
      );
      return;
    }
    const repo = repository.trim();
    if (!repo || !REPOSITORY_RE.test(repo)) {
      setFormError(
        zh
          ? "目标仓库路径需为不含域名与项目前缀的小写名称，例如 pytorch-env 或 train/sft"
          : "Destination repository must be lowercase without registry/project prefix, e.g. pytorch-env or train/sft",
      );
      return;
    }
    const tags = tagsText
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (tags.length === 0 || tags.length > 8 || !tags.every((tag) => TAG_RE.test(tag))) {
      setFormError(
        zh
          ? "请填写 1–8 个合法镜像 Tag（如 v1, latest）"
          : "Provide 1–8 valid image tags (e.g. v1, latest)",
      );
      return;
    }

    const source: Record<string, unknown> = {};
    if (mode === "Git") {
      const url = gitURL.trim();
      if (!url.startsWith("https://")) {
        setFormError(
          zh
            ? "Git 构建需填写以 https:// 开头的仓库地址"
            : "Git source requires an https:// repository URL",
        );
        return;
      }
      source.git = {
        url,
        ...(gitRevision.trim() ? { revision: gitRevision.trim() } : {}),
        ...(dockerfilePath.trim() ? { dockerfilePath: dockerfilePath.trim() } : {}),
      };
    } else if (mode === "Dockerfile") {
      if (!inlineDockerfile.trim()) {
        setFormError(
          zh ? "请填写内联 Dockerfile 内容" : "Inline Dockerfile content is required",
        );
        return;
      }
      source.dockerfile = inlineDockerfile;
    } else {
      if (!baseImage.trim() || !script.trim()) {
        setFormError(
          zh
            ? "Script 构建模式需同时填写基础镜像与 Shell 构建脚本"
            : "Script mode requires both baseImage and script",
        );
        return;
      }
      source.baseImage = baseImage.trim();
      source.script = script;
    }

    setFormError("");
    const destination: Record<string, unknown> = {
      repository: repo,
      tags,
      ...(registry.trim() ? { registry: registry.trim() } : {}),
    };

    create.run(`submitted ${mode} build for ${repo}`, {
      name: buildName(repo),
      destination,
      source,
    });
  };

  const busy = create.pending;

  return (
    <PageSection
      title={zh ? "提交镜像构建任务 (ImageBuild · Rootless BuildKit)" : "Submit an ImageBuild (Rootless BuildKit)"}
      actions={
        <Tabs
          value={mode}
          onValueChange={(next) => {
            if (next && (SOURCE_MODES as readonly string[]).includes(next)) {
              setMode(next as SourceMode);
              setFormError("");
            }
          }}
        >
          <TabsList aria-label="Build source mode" className="max-w-full overflow-x-auto">
            <TabsTrigger value="Git" disabled={busy}>
              {zh ? "Git 仓库" : "Git Repo"}
            </TabsTrigger>
            <TabsTrigger value="Dockerfile" disabled={busy}>
              {zh ? "内联 Dockerfile" : "Inline Dockerfile"}
            </TabsTrigger>
            <TabsTrigger value="Script" disabled={busy}>
              {zh ? "基础镜像 + 脚本" : "Base Image + Script"}
            </TabsTrigger>
          </TabsList>
        </Tabs>
      }
    >
      <div className="grid grid-cols-1 items-end gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="ib-repo">{zh ? "目标镜像名 (repository)" : "Repository"}</Label>
          <Input
            id="ib-repo"
            type="text"
            className="font-mono"
            value={repository}
            disabled={busy}
            spellCheck={false}
            autoComplete="off"
            placeholder="pytorch-env"
            onChange={(ev) => setRepository(ev.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="ib-tags">{zh ? "标签列表 (Tags)" : "Tags"}</Label>
          <Input
            id="ib-tags"
            type="text"
            className="font-mono"
            value={tagsText}
            disabled={busy}
            spellCheck={false}
            placeholder="v1, latest"
            onChange={(ev) => setTagsText(ev.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="ib-registry">{zh ? "覆盖 Registry 域名（可选）" : "Registry override (optional)"}</Label>
          <Input
            id="ib-registry"
            type="text"
            className="font-mono"
            value={registry}
            disabled={busy}
            spellCheck={false}
            placeholder="harbor.example.com"
            onChange={(ev) => setRegistry(ev.target.value)}
          />
        </div>

        {mode === "Git" ? (
          <>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-git-url">{zh ? "源码仓库 (HTTPS Git URL)" : "Git HTTPS URL"}</Label>
              <Input
                id="ib-git-url"
                type="text"
                className="font-mono"
                value={gitURL}
                disabled={busy}
                spellCheck={false}
                placeholder="https://github.com/org/repo.git"
                onChange={(ev) => setGitURL(ev.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-git-rev">{zh ? "分支 / Tag / Commit" : "Revision"}</Label>
              <Input
                id="ib-git-rev"
                type="text"
                className="font-mono"
                value={gitRevision}
                disabled={busy}
                spellCheck={false}
                placeholder="main"
                onChange={(ev) => setGitRevision(ev.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ib-dockerfile-path">Dockerfile Path</Label>
              <Input
                id="ib-dockerfile-path"
                type="text"
                className="font-mono"
                value={dockerfilePath}
                disabled={busy}
                spellCheck={false}
                onChange={(ev) => setDockerfilePath(ev.target.value)}
              />
            </div>
          </>
        ) : null}

        {mode === "Dockerfile" ? (
          <div className="flex flex-col gap-1.5 sm:col-span-2 lg:col-span-3">
            <Label htmlFor="ib-inline-df">{zh ? "内联 Dockerfile" : "Inline Dockerfile"}</Label>
            <Textarea
              id="ib-inline-df"
              className="font-mono text-xs"
              rows={4}
              value={inlineDockerfile}
              disabled={busy}
              spellCheck={false}
              onChange={(ev) => setInlineDockerfile(ev.target.value)}
            />
          </div>
        ) : null}

        {mode === "Script" ? (
          <>
            <div className="flex flex-col gap-1.5 sm:col-span-2 lg:col-span-3">
              <Label htmlFor="ib-script-base">{zh ? "基础镜像 (baseImage)" : "Base image"}</Label>
              <Input
                id="ib-script-base"
                type="text"
                className="font-mono"
                value={baseImage}
                disabled={busy}
                spellCheck={false}
                placeholder="nvcr.io/nvidia/pytorch:24.10-py3"
                onChange={(ev) => setBaseImage(ev.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5 sm:col-span-2 lg:col-span-3">
              <Label htmlFor="ib-script">{zh ? "构建脚本 (POSIX Shell)" : "Build script (POSIX Shell)"}</Label>
              <Textarea
                id="ib-script"
                className="font-mono text-xs"
                rows={4}
                value={script}
                disabled={busy}
                spellCheck={false}
                placeholder={"pip install --no-cache-dir vllm==0.6.3\napt-get update && apt-get install -y tmux"}
                onChange={(ev) => setScript(ev.target.value)}
              />
            </div>
          </>
        ) : null}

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
      {list ? (
        <p className="m-0 mt-2.5 text-xs text-muted-foreground">
          {zh
            ? `当前工作空间共 ${list.total} 条构建记录。如需将开发机环境导出为镜像，请在「开发机 → 镜像提交 (DevBoxCommit)」中操作。`
            : `${list.total} build${list.total === 1 ? "" : "s"} in this workspace. To snapshot a running DevBox, use DevBoxCommit under DevBoxes.`}
        </p>
      ) : null}
    </PageSection>
  );
}

export function buildTarget(item: ProjectedObject): string {
  const spec = (
    item as unknown as {
      spec?: { destination?: { repository?: string; tags?: string[]; registry?: string } };
    }
  ).spec;
  const repo = spec?.destination?.repository ?? "";
  const tag = spec?.destination?.tags?.[0] ?? "";
  const reg = spec?.destination?.registry ?? "";
  const path = reg ? `${reg}/${repo}` : repo;
  return tag ? `${path}:${tag}` : path;
}

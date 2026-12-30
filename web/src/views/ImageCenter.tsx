import { useCallback, useEffect, useState } from "react";
import {
  createImageRobot,
  createKind,
  deleteImageArtifact,
  deleteImageRobot,
  describe,
  getClusterCapabilities,
  getImageQuota,
  listImageArtifacts,
  listImageRepositories,
  listImageRobots,
  listPublicImages,
  type ClusterCapabilities,
  type CreatedImageRobot,
  type ImageArtifact,
  type ImageQuota,
  type ImageRepository,
  type ImageRobot,
  type ImageRobotAccess,
  type ImageScanSummary,
  type ListResponse,
  type ManagedCluster,
  type ProjectedObject,
  type PublicImage,
} from "../api";
import { errorLine, useMutation } from "../useMutation";
import { Notice } from "../ui";
import { PageSection } from "@/components/console/page";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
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
  defaultRegistry,
  list,
  onChanged,
}: {
  workspace: string;
  clusters?: ManagedCluster[];
  initialCluster?: string;
  defaultRegistry?: string;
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
      title={zh ? "提交镜像构建任务 (ImageBuild · 零特权用户态执行器)" : "Submit an ImageBuild (Zero-Privilege Userspace Executor)"}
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
            placeholder={defaultRegistry || "harbor.example.com"}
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

function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n < 0) {
    return "∞";
  }
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let val = n;
  let i = 0;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val >= 10 || i === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[i]}`;
}

function ScanBadge({ scan, zh }: { scan?: ImageScanSummary; zh: boolean }) {
  if (!scan || (!scan.status && !scan.total && !scan.critical && !scan.high)) {
    return null;
  }
  const critical = scan.critical ?? 0;
  const high = scan.high ?? 0;
  const total = scan.total ?? 0;
  if (critical > 0 || high > 0) {
    return (
      <Badge variant="destructive" className="font-mono text-[10.5px]">
        {zh ? `漏洞 C:${critical} H:${high}` : `CVE C:${critical} H:${high}`}
      </Badge>
    );
  }
  if (total > 0) {
    return (
      <Badge variant="outline" className="font-mono text-[10.5px]">
        {zh ? `中低危 ${total}` : `${total} med/low`}
      </Badge>
    );
  }
  if (scan.status) {
    return (
      <Badge variant="secondary" className="font-mono text-[10.5px]">
        {scan.status === "Success" ? (zh ? "扫描通过" : "Scan clean") : scan.status}
      </Badge>
    );
  }
  return null;
}

function useDebouncedValue<T>(value: T, delayMs = 250): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const id = window.setTimeout(() => setDebounced(value), delayMs);
    return () => window.clearTimeout(id);
  }, [value, delayMs]);
  return debounced;
}

export function HarborRegistryPanel({
  workspace,
  canMutate,
  clusterCapabilities,
}: {
  workspace: string;
  canMutate: boolean;
  clusterCapabilities?: ClusterCapabilities;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const [fetchedCaps, setFetchedCaps] = useState<ClusterCapabilities | undefined>(undefined);
  const effectiveCaps = clusterCapabilities ?? fetchedCaps;
  const enabled = Boolean(effectiveCaps?.features?.images);
  const robotsEnabled = effectiveCaps?.features?.imageRobots !== false;

  const [tab, setTab] = useState<"public" | "repos" | "tokens">(() => (workspace ? "repos" : "public"));
  const [publicImages, setPublicImages] = useState<PublicImage[]>([]);
  const [publicQuery, setPublicQuery] = useState("");
  const [publicCategory, setPublicCategory] = useState("");
  const [publicFramework, setPublicFramework] = useState("");
  const debouncedPublicQuery = useDebouncedValue(publicQuery);
  const debouncedPublicCategory = useDebouncedValue(publicCategory);
  const debouncedPublicFramework = useDebouncedValue(publicFramework);
  const [publicError, setPublicError] = useState("");

  const [quota, setQuota] = useState<ImageQuota | null>(null);
  const [repos, setRepos] = useState<ImageRepository[]>([]);
  const [repoTotal, setRepoTotal] = useState(0);
  const [repoPage, setRepoPage] = useState(1);
  const [repoQuery, setRepoQuery] = useState("");
  const debouncedRepoQuery = useDebouncedValue(repoQuery);
  const [repoError, setRepoError] = useState("");

  const [selectedRepo, setSelectedRepo] = useState("");
  const [artifacts, setArtifacts] = useState<ImageArtifact[]>([]);
  const [confirmDeleteArt, setConfirmDeleteArt] = useState<string | null>(null);

  const [robots, setRobots] = useState<ImageRobot[]>([]);
  const [robotError, setRobotError] = useState("");
  const [ociPrefix, setOCIPrefix] = useState("");
  const [confirmRevokeId, setConfirmRevokeId] = useState<number | null>(null);
  const [loading, setLoading] = useState(false);

  const [tokenName, setTokenName] = useState("");
  const [tokenDesc, setTokenDesc] = useState("");
  const [tokenAccess, setTokenAccess] = useState<ImageRobotAccess>("write");
  const [tokenDays, setTokenDays] = useState("7");
  const [minted, setMinted] = useState<CreatedImageRobot | null>(null);

  useEffect(() => {
    if (clusterCapabilities) {
      return;
    }
    let active = true;
    getClusterCapabilities()
      .then((caps) => {
        if (active) setFetchedCaps(caps);
      })
      .catch(() => {
        if (active) setFetchedCaps(undefined);
      });
    return () => {
      active = false;
    };
  }, [clusterCapabilities]);

  useEffect(() => {
    if (!workspace && tab !== "public") {
      setTab("public");
    }
  }, [workspace, tab]);

  const refreshPublic = useCallback(async () => {
    if (!enabled) return;
    setPublicError("");
    try {
      const res = await listPublicImages({
        category: debouncedPublicCategory || undefined,
        framework: debouncedPublicFramework || undefined,
        q: debouncedPublicQuery || undefined,
      });
      setPublicImages(res.items ?? []);
    } catch (err) {
      setPublicError(describe(err).message);
    }
  }, [enabled, debouncedPublicCategory, debouncedPublicFramework, debouncedPublicQuery]);

  const refreshWorkspace = useCallback(async () => {
    if (!enabled || !workspace) {
      setRepos([]);
      setRepoTotal(0);
      setRobots([]);
      setQuota(null);
      setOCIPrefix("");
      return;
    }
    setLoading(true);
    setRepoError("");
    setRobotError("");
    try {
      const [repoRes, robotRes, quotaRes] = await Promise.allSettled([
        listImageRepositories(workspace, { page: repoPage, pageSize: 20, q: debouncedRepoQuery || undefined }),
        robotsEnabled ? listImageRobots(workspace) : Promise.resolve(null),
        getImageQuota(workspace),
      ]);
      if (repoRes.status === "fulfilled") {
        setRepos(repoRes.value.items ?? []);
        setRepoTotal(repoRes.value.total ?? (repoRes.value.items?.length ?? 0));
      } else {
        setRepoError(describe(repoRes.reason).message);
      }
      if (robotRes.status === "fulfilled" && robotRes.value) {
        setRobots(robotRes.value.items ?? []);
        setOCIPrefix(robotRes.value.ociPrefix || "");
      } else if (robotRes.status === "rejected") {
        setRobotError(describe(robotRes.reason).message);
      }
      if (quotaRes.status === "fulfilled") {
        setQuota(quotaRes.value);
      } else {
        setQuota(null);
      }
    } finally {
      setLoading(false);
    }
  }, [enabled, workspace, repoPage, debouncedRepoQuery, robotsEnabled]);

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      await Promise.all([refreshPublic(), refreshWorkspace()]);
    } finally {
      setLoading(false);
    }
  }, [refreshPublic, refreshWorkspace]);

  useEffect(() => {
    void refreshPublic();
  }, [refreshPublic]);

  useEffect(() => {
    setSelectedRepo("");
    setArtifacts([]);
    setConfirmDeleteArt(null);
    setConfirmRevokeId(null);
    setMinted(null);
    void refreshWorkspace();
  }, [refreshWorkspace]);

  const loadArtifactsFor = useCallback(
    async (repo: string) => {
      if (!workspace) return;
      setSelectedRepo(repo);
      setConfirmDeleteArt(null);
      try {
        const res = await listImageArtifacts(workspace, repo, { page: 1, pageSize: 50 });
        setArtifacts(res.items ?? []);
      } catch (err) {
        notify(describe(err).message, "error");
      }
    },
    [workspace],
  );

  const mint = useMutation(
    (payload: { name: string; description?: string; access: ImageRobotAccess; durationDays: number }) =>
      createImageRobot(workspace, payload),
    (created) => {
      setMinted(created);
      setTokenName("");
      setTokenDesc("");
      notify(zh ? `已签发推送令牌 ${created.shortName}` : `Minted push token ${created.shortName}`, "success");
      void refreshWorkspace();
    },
  );

  const revoke = useMutation(
    (robotId: number) => deleteImageRobot(workspace, robotId),
    () => {
      setConfirmRevokeId(null);
      notify(zh ? "已吊销外部访问令牌" : "Revoked external robot token", "success");
      void refreshWorkspace();
    },
  );

  const removeArtifact = useMutation(
    ({ repo, ref }: { repo: string; ref: string }) => deleteImageArtifact(workspace, repo, ref),
    (_, vars) => {
      setConfirmDeleteArt(null);
      notify(zh ? `已删除镜像制品 ${vars.repo}:${vars.ref}` : `Deleted artifact ${vars.repo}:${vars.ref}`, "success");
      void loadArtifactsFor(vars.repo);
      void refreshWorkspace();
    },
  );

  if (!enabled) {
    return null;
  }

  const copyText = (text: string, label: string) => {
    void navigator.clipboard?.writeText(text).then(
      () => notify(zh ? `已复制${label}` : `Copied ${label}`, "success"),
      () => notify(zh ? "复制失败，请手动选中复制" : "Copy failed; select manually", "error"),
    );
  };

  const submitToken = () => {
    const trimmed = tokenName.trim();
    const days = Number.parseInt(tokenDays, 10) || 7;
    if (!trimmed) {
      notify(zh ? "请输入令牌名称（小写字母、数字、连字符）" : "Enter a token name (lowercase, digits, hyphens)", "error");
      return;
    }
    mint.run(`mint image robot ${trimmed}`, {
      name: trimmed,
      description: tokenDesc.trim() || undefined,
      access: tokenAccess,
      durationDays: days,
    });
  };

  const repoTotalPages = Math.max(1, Math.ceil(repoTotal / 20));
  const projectLabel = quota?.project || (workspace ? `ws-${workspace}` : "");

  return (
    <PageSection
      title={zh ? "Harbor 镜像目录、私有仓库与外部推送令牌" : "Harbor Image Catalog, Private Registry & Push Tokens"}
      actions={
        <div className="flex flex-wrap items-center gap-2">
          <Tabs
            value={tab}
            onValueChange={(v) => {
              if (v === "public" || v === "repos" || v === "tokens") setTab(v);
            }}
          >
            <TabsList>
              <TabsTrigger value="public">
                {zh ? `公共镜像目录 (${publicImages.length})` : `Public Catalog (${publicImages.length})`}
              </TabsTrigger>
              {workspace ? (
                <TabsTrigger value="repos">
                  {zh ? `私有仓库 (${repoTotal})` : `Repositories (${repoTotal})`}
                </TabsTrigger>
              ) : null}
              {workspace && robotsEnabled ? (
                <TabsTrigger value="tokens">
                  {zh ? `外部推送令牌 (${robots.length})` : `Push Tokens (${robots.length})`}
                </TabsTrigger>
              ) : null}
            </TabsList>
          </Tabs>
          <Button variant="outline" size="sm" disabled={loading} onClick={() => void refresh()}>
            {zh ? "刷新" : "Refresh"}
          </Button>
        </div>
      }
    >
      <div className="mb-3 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        {ociPrefix ? (
          <Badge variant="outline" className="font-mono">
            {ociPrefix}
          </Badge>
        ) : effectiveCaps?.defaults?.registry ? (
          <Badge variant="outline" className="font-mono">
            {effectiveCaps.defaults.registry}
          </Badge>
        ) : null}
        {quota ? (
          <>
            <span>
              {zh ? "存储用量：" : "Storage: "}
              <strong className="font-mono text-foreground">{formatBytes(quota.storageUsed)}</strong>
              {" / "}
              <span className="font-mono">{quota.storageHard < 0 ? (zh ? "不限" : "unlimited") : formatBytes(quota.storageHard)}</span>
            </span>
            {quota.artifactUsed !== undefined || quota.artifactHard !== undefined ? (
              <span>
                {"· "}
                {zh ? "制品数：" : "Artifacts: "}
                <strong className="font-mono text-foreground">{quota.artifactUsed ?? 0}</strong>
                {quota.artifactHard !== undefined ? (
                  <>
                    {" / "}
                    <span className="font-mono">
                      {quota.artifactHard < 0 ? (zh ? "不限" : "unlimited") : quota.artifactHard}
                    </span>
                  </>
                ) : null}
              </span>
            ) : null}
          </>
        ) : null}
      </div>

      {tab === "public" ? (
        <div className="flex flex-col gap-3">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <Input
              className="h-8 text-xs"
              placeholder={zh ? "搜索公共镜像名 / CUDA / Python…" : "Search public images, CUDA, Python…"}
              value={publicQuery}
              onChange={(e) => setPublicQuery(e.target.value)}
            />
            <Input
              className="h-8 text-xs"
              placeholder={zh ? "按分类筛选（如 devbox / train / infer）" : "Category (e.g. devbox, train, infer)"}
              value={publicCategory}
              onChange={(e) => setPublicCategory(e.target.value)}
            />
            <Input
              className="h-8 text-xs"
              placeholder={zh ? "按框架筛选（如 pytorch / vllm）" : "Framework (e.g. pytorch, vllm)"}
              value={publicFramework}
              onChange={(e) => setPublicFramework(e.target.value)}
            />
          </div>
          {publicError ? (
            <Notice
              kind="error"
              message={zh ? "加载公共镜像目录失败" : "Failed to load public image catalog"}
              hint={publicError}
            />
          ) : null}
          {publicImages.length === 0 ? (
            <p className="m-0 text-xs text-muted-foreground">
              {zh
                ? "当前筛选条件下未找到公共预置镜像。"
                : "No public images match the current filter."}
            </p>
          ) : (
            <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
              {publicImages.map((img) => {
                const ref = img.taggedRef || img.imageRef;
                return (
                  <div
                    key={`${img.repository}@${img.digest}:${img.tag ?? ""}`}
                    className="flex flex-col justify-between gap-2 rounded-md border border-border/70 bg-muted/20 p-2.5 text-xs"
                  >
                    <div className="flex flex-col gap-1">
                      <div className="flex flex-wrap items-center justify-between gap-1.5">
                        <strong className="font-medium text-foreground">
                          {img.displayName || `${img.repository}${img.tag ? `:${img.tag}` : ""}`}
                        </strong>
                        <div className="flex flex-wrap items-center gap-1">
                          {img.category ? <Badge variant="secondary">{img.category}</Badge> : null}
                          {img.framework ? (
                            <Badge variant="outline" className="font-mono">
                              {img.framework}
                              {img.frameworkVersion ? ` ${img.frameworkVersion}` : ""}
                            </Badge>
                          ) : null}
                          <ScanBadge scan={img.scan} zh={zh} />
                        </div>
                      </div>
                      {img.description ? (
                        <p className="m-0 text-[11.5px] text-muted-foreground">{img.description}</p>
                      ) : null}
                      <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
                        {img.cuda ? <span>CUDA {img.cuda}</span> : null}
                        {img.python ? <span>Python {img.python}</span> : null}
                        {img.minDriverVersion ? <span>Driver ≥ {img.minDriverVersion}</span> : null}
                        <span>{formatBytes(img.size)}</span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted-foreground" title={ref}>
                        {ref}
                      </div>
                    </div>
                    <div className="flex justify-end">
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => copyText(ref, zh ? "镜像地址" : "image ref")}
                      >
                        {zh ? "复制地址" : "Copy ref"}
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      ) : tab === "repos" ? (
        <div className="flex flex-col gap-3">
          {repoError ? (
            <Notice
              kind="error"
              message={zh ? "加载私有镜像仓库失败" : "Failed to load private repositories"}
              hint={repoError}
            />
          ) : null}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Input
              className="h-8 max-w-xs text-xs"
              placeholder={zh ? "按仓库名搜索…" : "Filter repositories…"}
              value={repoQuery}
              onChange={(e) => {
                setRepoQuery(e.target.value);
                setRepoPage(1);
              }}
            />
            {repoTotalPages > 1 ? (
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={repoPage <= 1 || loading}
                  onClick={() => setRepoPage((p) => Math.max(1, p - 1))}
                >
                  {zh ? "上一页" : "Prev"}
                </Button>
                <span className="font-mono">
                  {repoPage}/{repoTotalPages}
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={repoPage >= repoTotalPages || loading}
                  onClick={() => setRepoPage((p) => Math.min(repoTotalPages, p + 1))}
                >
                  {zh ? "下一页" : "Next"}
                </Button>
              </div>
            ) : null}
          </div>

          {repos.length === 0 ? (
            <p className="m-0 text-xs text-muted-foreground">
              {zh
                ? "当前工作空间 Harbor 项目暂无私有镜像仓库。可通过 ImageBuild、DevBoxCommit 或签发外部推送令牌后 docker push 上传。"
                : "No private repositories yet. Push images via ImageBuild, DevBoxCommit, or an external push token."}
            </p>
          ) : (
            <div className="flex flex-wrap gap-2">
              {repos.map((r) => (
                <Button
                  key={r.name}
                  variant={selectedRepo === r.name ? "default" : "outline"}
                  size="sm"
                  className="font-mono"
                  onClick={() => void loadArtifactsFor(r.name)}
                  title={
                    [
                      `${r.artifactCount} artifacts`,
                      r.pullCount ? `${r.pullCount} pulls` : "",
                      r.updateTime ? `updated ${r.updateTime}` : "",
                    ]
                      .filter(Boolean)
                      .join(" · ")
                  }
                >
                  {r.name} ({r.artifactCount}
                  {r.pullCount ? ` · ↓${r.pullCount}` : ""})
                </Button>
              ))}
            </div>
          )}

          {selectedRepo ? (
            <div className="rounded-md border border-border p-3">
              <div className="mb-2 text-xs font-medium">
                {zh ? `仓库 ${selectedRepo} 的制品列表` : `Artifacts in ${selectedRepo}`}
              </div>
              {artifacts.length === 0 ? (
                <p className="m-0 text-xs text-muted-foreground">{zh ? "暂无制品" : "No artifacts"}</p>
              ) : (
                <div className="flex flex-col gap-2">
                  {artifacts.map((art) => {
                    const primaryRef = art.tags?.[0] || art.digest;
                    const confirming = confirmDeleteArt === art.digest;
                    return (
                      <div
                        key={art.digest}
                        className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/60 px-2.5 py-2 text-xs"
                      >
                        <div className="flex flex-col gap-0.5">
                          <div className="flex flex-wrap items-center gap-1.5">
                            {(art.tags ?? []).length > 0 ? (
                              art.tags!.map((tag) => (
                                <Badge key={tag} variant="secondary" className="font-mono">
                                  {tag}
                                </Badge>
                              ))
                            ) : (
                              <Badge variant="outline" className="font-mono">
                                untagged
                              </Badge>
                            )}
                            <span className="font-mono text-muted-foreground">{art.digest.slice(0, 19)}</span>
                            <span className="text-muted-foreground">{formatBytes(art.size)}</span>
                            {art.pushTime ? (
                              <span className="font-mono text-[11px] text-muted-foreground">
                                {art.pushTime.slice(0, 16).replace("T", " ")}
                              </span>
                            ) : null}
                            <ScanBadge scan={art.scan} zh={zh} />
                          </div>
                          <span className="font-mono text-[11px] text-muted-foreground">
                            {art.taggedRefs?.[0] || art.imageRef}
                          </span>
                        </div>
                        <div className="flex items-center gap-1.5">
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() => copyText(art.taggedRefs?.[0] || art.imageRef, zh ? "镜像地址" : "image ref")}
                          >
                            {zh ? "复制地址" : "Copy ref"}
                          </Button>
                          {canMutate ? (
                            confirming ? (
                              <>
                                <Button
                                  variant="destructive"
                                  size="sm"
                                  disabled={removeArtifact.pending}
                                  onClick={() =>
                                    removeArtifact.run(`delete artifact ${selectedRepo}:${primaryRef}`, {
                                      repo: selectedRepo,
                                      ref: primaryRef,
                                    })
                                  }
                                >
                                  {zh ? "确认删除" : "Confirm"}
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  onClick={() => setConfirmDeleteArt(null)}
                                >
                                  {zh ? "取消" : "Cancel"}
                                </Button>
                              </>
                            ) : (
                              <Button
                                variant="destructive"
                                size="sm"
                                disabled={removeArtifact.pending}
                                onClick={() => setConfirmDeleteArt(art.digest)}
                              >
                                {zh ? "删除" : "Delete"}
                              </Button>
                            )
                          ) : null}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          ) : null}
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          {robotError ? (
            <Notice
              kind="error"
              message={zh ? "加载外部推送令牌失败" : "Failed to load push robot tokens"}
              hint={robotError}
            />
          ) : null}
          {canMutate ? (
            <div className="grid grid-cols-1 items-end gap-2.5 sm:grid-cols-2 lg:grid-cols-5">
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-robot-name">
                  {zh
                    ? `令牌名称（前缀 kp-${projectLabel ? `${projectLabel}-` : "<project>-"}）`
                    : `Token name (kp-${projectLabel ? `${projectLabel}-` : "<project>-"} prefix)`}
                </Label>
                <Input
                  id="kp-robot-name"
                  className="font-mono"
                  placeholder="ci-deploy"
                  value={tokenName}
                  disabled={mint.pending}
                  onChange={(e) => setTokenName(e.target.value)}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-robot-desc">{zh ? "用途备注（可选）" : "Description (optional)"}</Label>
                <Input
                  id="kp-robot-desc"
                  placeholder={zh ? "本地推送 / GitHub Actions" : "Local push / GitHub Actions"}
                  value={tokenDesc}
                  disabled={mint.pending}
                  onChange={(e) => setTokenDesc(e.target.value)}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-robot-access">{zh ? "权限范围" : "Access"}</Label>
                <NativeSelect
                  id="kp-robot-access"
                  className="w-full"
                  value={tokenAccess}
                  disabled={mint.pending}
                  onChange={(e) => setTokenAccess(e.target.value as ImageRobotAccess)}
                >
                  <option value="write">{zh ? "读写 (pull + push)" : "Read & Write (pull + push)"}</option>
                  <option value="read">{zh ? "只读 (pull)" : "Read-only (pull)"}</option>
                </NativeSelect>
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-robot-days">{zh ? "有效天数" : "Duration (days)"}</Label>
                <Input
                  id="kp-robot-days"
                  type="number"
                  min={1}
                  max={365}
                  value={tokenDays}
                  disabled={mint.pending}
                  onChange={(e) => setTokenDays(e.target.value)}
                />
              </div>
              <div>
                <Button disabled={mint.pending} onClick={submitToken}>
                  {mint.pending ? (zh ? "签发中…" : "Minting…") : zh ? "签发推送令牌" : "Mint token"}
                </Button>
              </div>
            </div>
          ) : null}

          {mint.error ? (
            <Notice kind="error" message={zh ? "签发推送令牌失败" : "Failed to mint push token"} hint={errorLine(mint.error)} />
          ) : null}

          {minted ? (
            <div className="rounded-md border border-emerald-500/40 bg-emerald-500/5 p-3 text-xs">
              <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                <strong>
                  {zh
                    ? "令牌已签发（密钥仅展示一次，请立即保存）："
                    : "Token minted (secret shown once — copy it now):"}
                </strong>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => copyText(minted.name, zh ? "机器人用户名" : "robot username")}
                  >
                    {zh ? "复制用户名" : "Copy user"}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => copyText(minted.secret, zh ? "机器人密钥" : "robot secret")}
                  >
                    {zh ? "复制密钥" : "Copy secret"}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => copyText(minted.dockerLoginCommand, zh ? "docker login 命令" : "docker login command")}
                  >
                    {zh ? "复制 docker login" : "Copy docker login"}
                  </Button>
                </div>
              </div>
              <pre className="m-0 overflow-x-auto rounded bg-background/80 p-2 font-mono text-[11px]">
                {`${minted.dockerLoginCommand}\ndocker tag <local-image> ${minted.ociPrefix}/<repo>:<tag>\ndocker push ${minted.ociPrefix}/<repo>:<tag>`}
              </pre>
            </div>
          ) : null}

          {robots.length === 0 ? (
            <p className="m-0 text-xs text-muted-foreground">
              {zh
                ? "当前工作空间尚无集群外推送令牌（仅展示由 kubeport 签发的 kp-<project>-* Project Robot，不会暴露集群内部 pull 机器人）。"
                : "No external push tokens yet (only kubeport-managed kp-<project>-* Project Robots are listed)."}
            </p>
          ) : (
            <div className="flex flex-col gap-2">
              {robots.map((rob) => {
                const confirming = confirmRevokeId === rob.id;
                return (
                  <div
                    key={rob.id}
                    className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/60 px-2.5 py-2 text-xs"
                  >
                    <div className="flex flex-col gap-0.5">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-mono font-medium">{rob.name}</span>
                        <Badge variant={rob.access === "write" ? "default" : "secondary"}>{rob.access}</Badge>
                        {rob.disabled ? (
                          <Badge variant="outline">{zh ? "已禁用" : "Disabled"}</Badge>
                        ) : null}
                        {rob.creator ? <span className="text-muted-foreground">by {rob.creator}</span> : null}
                      </div>
                      <span className="text-muted-foreground">
                        {[
                          rob.description,
                          rob.createdAt ? `${zh ? "创建" : "Created"}: ${rob.createdAt.slice(0, 16).replace("T", " ")}` : "",
                          rob.expiresAt ? `${zh ? "过期" : "Expires"}: ${rob.expiresAt.slice(0, 16).replace("T", " ")}` : "",
                          rob.durationDays ? `${rob.durationDays}d` : "",
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    </div>
                    {canMutate ? (
                      <div className="flex items-center gap-1.5">
                        {confirming ? (
                          <>
                            <Button
                              variant="destructive"
                              size="sm"
                              disabled={revoke.pending}
                              onClick={() => revoke.run(`revoke robot ${rob.id}`, rob.id)}
                            >
                              {zh ? "确认吊销" : "Confirm"}
                            </Button>
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => setConfirmRevokeId(null)}
                            >
                              {zh ? "取消" : "Cancel"}
                            </Button>
                          </>
                        ) : (
                          <Button
                            variant="destructive"
                            size="sm"
                            disabled={revoke.pending}
                            onClick={() => setConfirmRevokeId(rob.id)}
                          >
                            {zh ? "吊销" : "Revoke"}
                          </Button>
                        )}
                      </div>
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </PageSection>
  );
}

import { memo, useEffect } from "react";
import { BrowserOpenURL } from "../../../wailsjs/runtime";
import { CloudWorkspaceEntitlement } from "../../../wailsjs/go/main/App";
import { cloudAgentKindLabel } from "../layout/taskPlace";
import type { AITab } from "./AITabTypes";
import { cloudWorkspaceIdFromPath, isCloudWorkspacePath, rememberCloudWorkspaceDisplayNames, remoteWorkspaceLocationLabel } from "./codingTaskMode";
import { useCloudWorkspaceDisplayName, workingDirDisplayLabel } from "./SessionWorkingDirChip";
import { localizeText } from "./aiAssistantI18n";
import { TaskConfigIcon, type TaskConfigIconName } from "./task-config/taskConfigIcons";
import { TaskGitStatusCapsule } from "./TaskGitStatusCapsule";

/**
 * Title row plus meta line of the task-execution header.
 *
 * Extracted from AIAssistantPanel so the panel stays inside the 6800-line
 * main-UI guard cap (see scripts/check-main-ui-guards.mjs). Keeps the same
 * class names and data-testid values the panel tests rely on.
 */
type Props = {
    activeTab?: AITab | null;
    lang?: string;
    status: { tone: string; label: string };
    taskCreatedLabel?: string;
    workingDirPath?: string;
    remoteWorkspace?: { host?: string; workDir?: string; port?: number } | null;
    remoteWorkspaceLabel?: string;
    /** Bound repository (owner/repo). Empty = nothing shown. */
    gitRepo?: string;
    /** Provider of the bound repository ("github" | "gitlab"). With gitOrigin
     *  it turns the repo chip into a link to the provider's web page. */
    gitService?: string;
    /** Site root of the provider (e.g. https://gitlab.com). Self-hosted bases. */
    gitOrigin?: string;
    /** Branch or tag used in the subdirectory tree link. Empty uses HEAD. */
    gitRef?: string;
    /** Repository-relative subdirectory. Empty means the repository root. */
    gitDir?: string;
    onManageRepository?: () => void;
    /** Already resolved against the sidebar task list by the panel. */
    title?: string;
    /** Cloud agent instance kind ("coding" | "session"). Empty for local and remote desktops. */
    cloudTaskKind?: string;
};

type ExecutionWorkspaceKind = "local" | "cloud" | "remote";

const KIND_ICON: Record<ExecutionWorkspaceKind, TaskConfigIconName> = {
    local: "folder",
    cloud: "cloud",
    remote: "server",
};

/** Same priority as the location line: a remote host wins, then a cloud workspace path. */
function executionWorkspaceKind(workingDir: string, remoteLabel: string): ExecutionWorkspaceKind {
    if (remoteLabel) return "remote";
    if (isCloudWorkspacePath(workingDir)) return "cloud";
    return "local";
}

function executionWorkspaceKindLabel(kind: ExecutionWorkspaceKind, lang?: string): string {
    if (kind === "cloud") return localizeText(lang, "Cloud", "云端", "雲端");
    if (kind === "remote") return localizeText(lang, "Remote", "远程", "遠端");
    return localizeText(lang, "Local", "本地", "本地");
}

/** Only the two cloud-agent kinds. Anything else stays unmarked so a remote desktop does not read as 会话. */
export function normalizeCloudTaskKind(kind: string | undefined): "coding" | "session" | "" {
    const value = String(kind || "").trim().toLowerCase();
    if (value === "coding" || value === "session") return value;
    return "";
}

/**
 * Web page of the bound repository. GitHub always lives on github.com; a
 * service with an HTTPS origin root rides it (gitlab.com or a self-hosted
 * base — the backend rejects non-HTTPS origins at connect); hosted gitlab
 * without a captured origin falls back to gitlab.com. A subdirectory opens
 * that folder's tree page. Empty = the provider cannot be derived, so the
 * chip stays a plain label. A GitLab origin on github.com is not a link.
 */
export function cloudGitWebURL(service: string | undefined, origin: string | undefined, repo: string, ref?: string, dir?: string): string {
    const path = String(repo || "").trim().replace(/^\/+/, "");
    if (!path) return "";
    const encodedPath = encodeURIPath(path);
    if (!encodedPath) return "";
    const provider = String(service || "").trim().toLowerCase();
    if (provider !== "github" && provider !== "gitlab") return "";
    const base = provider === "github" ? "https://github.com" : String(origin || "").trim().replace(/\/+$/, "");
    if (!base && provider === "gitlab") return gitlabTreeURL("https://gitlab.com", encodedPath, ref, dir);
    let parsed: URL;
    try {
        parsed = new URL(base);
    } catch {
        return "";
    }
    if (parsed.protocol !== "https:" || parsed.username || parsed.password || parsed.search || parsed.hash || (parsed.pathname && parsed.pathname !== "/")) return "";
    const host = parsed.hostname.toLowerCase();
    if (provider === "gitlab" && (host === "github.com" || host === "www.github.com")) return "";
    if (provider === "github") return githubTreeURL(parsed.origin, encodedPath, ref, dir);
    return gitlabTreeURL(parsed.origin, encodedPath, ref, dir);
}

function treeRef(ref: string | undefined): string {
    const encoded = encodeURIPath(String(ref || "").trim());
    return encoded || "HEAD";
}

function githubTreeURL(origin: string, repo: string, ref: string | undefined, dir: string | undefined): string {
    const sub = displayedGitDir(dir);
    if (!sub) return `${origin}/${repo}`;
    const encodedDir = encodeURIPath(sub);
    if (!encodedDir) return `${origin}/${repo}`;
    return `${origin}/${repo}/tree/${treeRef(ref)}/${encodedDir}`;
}

function gitlabTreeURL(origin: string, repo: string, ref: string | undefined, dir: string | undefined): string {
    const sub = displayedGitDir(dir);
    if (!sub) return `${origin}/${repo}`;
    const encodedDir = encodeURIPath(sub);
    if (!encodedDir) return `${origin}/${repo}`;
    return `${origin}/${repo}/-/tree/${treeRef(ref)}/${encodedDir}`;
}

/** Repository-relative directory for the header label and tree link. */
export function displayedGitDir(raw: string | undefined): string {
    let dir = String(raw || "").trim().replace(/\\/g, "/");
    while (dir.startsWith("./")) dir = dir.slice(2);
    dir = dir.replace(/^\/+|\/+$/g, "");
    if (!dir || dir === "." || dir.includes(":") || Array.from(dir).length > 200) return "";
    const parts = dir.split("/");
    if (parts.some((part) => !part || part === "." || part === "..")) return "";
    return parts.join("/");
}

function encodeURIPath(path: string): string {
    const parts = path.split("/");
    if (parts.some((part) => !part || part === "." || part === ".." || part.includes("\\"))) return "";
    return parts.map(encodeURIComponent).join("/");
}

function openExternalURL(url: string): void {
    try {
        BrowserOpenURL(url);
    } catch {
        window.open(url, "_blank", "noopener,noreferrer");
    }
}

/** The cloud pill names the task kind first (会话 / 编程) and appends what
 * the panel localized: the run state (会话 · 进行中 / 会话 · 已完成) or the
 * restriction (会话 · 只读) — one shape for every non-empty label. An empty
 * label is a task that has not run yet: the bare kind word. */
function cloudTaskStatusLabel(statusLabel: string, taskKind: "coding" | "session" | "", lang: string | undefined): string {
    if (!taskKind) return statusLabel;
    const kindLabel = cloudAgentKindLabel(taskKind, lang || "");
    const rest = statusLabel.trim();
    if (!rest) return kindLabel;
    return `${kindLabel} · ${rest}`;
}

export const TaskExecutionHeading = memo(function TaskExecutionHeading({ activeTab, lang, status, taskCreatedLabel, workingDirPath, remoteWorkspace, remoteWorkspaceLabel, gitRepo, gitService, gitOrigin, gitRef, gitDir, onManageRepository, title, cloudTaskKind }: Props) {
    const workingDir = workingDirPath || "";
    const cloudId = isCloudWorkspacePath(workingDir) ? cloudWorkspaceIdFromPath(workingDir) : "";
    const cloudName = useCloudWorkspaceDisplayName(cloudId);
    useEffect(() => {
        if (!cloudId) return;
        let cancelled = false;
        // The binding throws synchronously when the desktop bridge is absent.
        // A rename writes the same cache and the subscription re-renders this header.
        void Promise.resolve()
            .then(() => CloudWorkspaceEntitlement())
            .then((ent) => {
                if (cancelled) return;
                rememberCloudWorkspaceDisplayNames(ent);
            })
            .catch(() => {});
        return () => { cancelled = true; };
    }, [cloudId]);
    const executionTitle = String(title || "").trim() || localizeText(lang, "Current task", "当前任务", "目前任務");
    const createdBy = activeTab?.type === "local" ? "" : localizeText(lang, "Created by you", "由你创建", "由你建立");
    // The panel already resolved host/port/directory. Format the workspace only
    // when that string is missing, so a cloud cache path cannot replace it.
    const suppliedRemote = String(remoteWorkspaceLabel || "").trim();
    const remoteLabel = suppliedRemote
        || ((remoteWorkspace?.host || remoteWorkspace?.workDir)
            ? remoteWorkspaceLocationLabel(remoteWorkspace?.host, remoteWorkspace?.workDir, remoteWorkspace?.port)
            : "");
    const showLocation = !!(remoteLabel || workingDir);
    const locationLabel = !showLocation
        ? ""
        : remoteLabel || workingDirDisplayLabel(workingDir, lang, null, cloudName);
    const fullLocation = !showLocation
        ? ""
        : remoteLabel || (isCloudWorkspacePath(workingDir) ? locationLabel : workingDir);
    const metaText = [createdBy, taskCreatedLabel, locationLabel].filter(Boolean).join(" · ");
    const metaTitle = [createdBy, taskCreatedLabel, fullLocation].filter(Boolean).join(" · ");
    const taskKind = normalizeCloudTaskKind(cloudTaskKind);
    const repoDir = displayedGitDir(gitDir);
    const repoLabel = gitRepo ? (repoDir ? `${gitRepo}/${repoDir}` : gitRepo) : "";
    const repoURL = cloudGitWebURL(gitService, gitOrigin, gitRepo || "", gitRef, repoDir);
    // A cloud agent passes its service name as the location label. That string
    // must not flip the place icon to 远程; the place is still 云端.
    const workspaceKind = taskKind ? "cloud" : executionWorkspaceKind(workingDir, remoteLabel);
    const workspaceKindLabel = executionWorkspaceKindLabel(workspaceKind, lang);
    const shownStatus = cloudTaskStatusLabel(status.label, taskKind, lang);
    return (
        <div className="mc-task-execution-heading">
            <div className="mc-task-execution-title-row">
                <span className="mc-task-execution-kind" data-testid="task-execution-kind" data-kind={workspaceKind} title={workspaceKindLabel} aria-hidden="true"><TaskConfigIcon name={KIND_ICON[workspaceKind]} size={15} /></span>
                <strong className="mc-task-execution-title" data-task-title={executionTitle} role="heading" aria-level={2} aria-label={executionTitle} title={executionTitle}>{executionTitle}</strong>
            </div>
            <div className="mc-task-execution-subline">
                {shownStatus ? <span className={`mc-task-execution-status mc-task-execution-status--${status.tone}`} data-status={status.tone} data-task-kind={taskKind || undefined} data-testid={taskKind ? "task-execution-task-kind" : undefined} role="status"><i aria-hidden="true" />{shownStatus}</span> : null}
                {metaText ? <div className="mc-task-execution-meta" data-testid="task-execution-meta" title={metaTitle}>{metaText}</div> : null}
                {gitRepo ? (repoURL ? (
                    <button
                        type="button"
                        className="mc-task-execution-cloud-git"
                        data-testid="task-execution-cloud-git"
                        title={repoURL}
                        onMouseDown={(event) => event.stopPropagation()}
                        onDoubleClick={(event) => event.stopPropagation()}
                        onClick={() => openExternalURL(repoURL)}
                    >
                        <TaskConfigIcon name="git" size={13} />
                        <span>{repoLabel}</span>
                    </button>
                ) : (
                    <div className="mc-task-execution-cloud-git" data-testid="task-execution-cloud-git" title={repoLabel}>
                        <TaskConfigIcon name="git" size={13} />
                        <span>{repoLabel}</span>
                    </div>
                )) : null}
                {gitRepo && workingDir && !remoteLabel && !isCloudWorkspacePath(workingDir) ? (
                    <TaskGitStatusCapsule projectPath={workingDir} lang={lang} />
                ) : null}
                {onManageRepository ? (
                    <button
                        type="button"
                        className="mc-task-execution-cloud-git"
                        data-testid={gitRepo ? "task-execution-git-manage" : "task-execution-git-connect"}
                        title={localizeText(lang, "Connect or change repository", "关联或更改代码库", "關聯或更改代碼庫")}
                        onMouseDown={(event) => event.stopPropagation()}
                        onDoubleClick={(event) => event.stopPropagation()}
                        onClick={onManageRepository}
                    >
                        <TaskConfigIcon name="git" size={13} />
                        <span>{gitRepo
                            ? localizeText(lang, "Manage", "管理", "管理")
                            : localizeText(lang, "Connect repository", "关联代码库", "關聯代碼庫")}</span>
                    </button>
                ) : null}
            </div>
        </div>
    );
});

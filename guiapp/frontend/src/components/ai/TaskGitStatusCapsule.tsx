import { useCallback, useEffect, useRef, useState } from "react";
import { BrowserOpenURL, EventsOn } from "../../../wailsjs/runtime";
import { localizeText } from "./aiAssistantI18n";
import { TaskConfigIcon } from "./task-config/taskConfigIcons";
import type { GitCommitPolicy } from "../layout/CloudGitConnectDialog";
import "./TaskGitStatusCapsule.css";

type Binding = (...args: unknown[]) => Promise<unknown>;

function appBinding(name: string): Binding | null {
    const bindings = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const fn = bindings?.[name];
    return typeof fn === "function" ? (fn as Binding) : null;
}

export type TaskGitPRView = {
    number: number;
    title: string;
    url: string;
    state: "open" | "closed" | "merged" | string;
    draft: boolean;
    head_branch?: string;
    base_branch?: string;
    mergeable?: string;
};

export type TaskGitStatusView = {
    connected: boolean;
    service?: string;
    origin?: string;
    repo?: string;
    ref?: string;
    dir?: string;
    commit_policy?: GitCommitPolicy;
    is_git_repo: boolean;
    branch?: string;
    base_branch?: string;
    dirty_count: number;
    dirty_in_dir_count: number;
    dirty_outside_dir_count: number;
    changed_files?: string[];
    ahead_count: number;
    behind_count: number;
    has_upstream: boolean;
    on_base_branch: boolean;
    pr?: TaskGitPRView | null;
    pr_error?: string;
};

type TaskGitActionResult = {
    ok?: boolean;
    message?: string;
    status?: TaskGitStatusView;
};

function openExternalURL(url: string): void {
    try {
        BrowserOpenURL(url);
    } catch {
        window.open(url, "_blank", "noopener,noreferrer");
    }
}

function errorText(err: unknown): string {
    if (err instanceof Error && err.message) return err.message;
    if (typeof err === "string") return err;
    return String(err || "");
}

function policyLabel(policy: GitCommitPolicy | undefined, lang?: string): string {
    if (policy === "manual") return localizeText(lang, "Manual", "仅手动", "僅手動");
    if (policy === "auto_pr") return localizeText(lang, "Auto PR", "自动 · 正式 PR", "自動 · 正式 PR");
    return localizeText(lang, "Auto Draft PR", "自动 · Draft PR", "自動 · Draft PR");
}

function capsuleState(status: TaskGitStatusView, lang?: string): { tone: string; label: string } {
    if (status.pr?.state === "merged") {
        return { tone: "merged", label: `PR #${status.pr.number} · ${localizeText(lang, "Merged", "已合并", "已合併")}` };
    }
    if (status.dirty_count > 0) {
        return {
            tone: "dirty",
            label: localizeText(lang, `${status.dirty_count} changed`, `${status.dirty_count} 文件改动`, `${status.dirty_count} 檔案改動`),
        };
    }
    if (status.ahead_count > 0) {
        return {
            tone: "ahead",
            label: localizeText(lang, `↑${status.ahead_count} unpushed`, `↑${status.ahead_count} 待推送`, `↑${status.ahead_count} 待推送`),
        };
    }
    if (status.pr?.state === "open") {
        return status.pr.draft
            ? { tone: "draft", label: `PR #${status.pr.number} · Draft` }
            : { tone: "open", label: `PR #${status.pr.number} · Open` };
    }
    if (status.branch && !status.on_base_branch && status.has_upstream) {
        return { tone: "synced", label: localizeText(lang, "Pushed", "已推送", "已推送") };
    }
    return { tone: "idle", label: status.branch || localizeText(lang, "Clean", "已同步", "已同步") };
}

export function TaskGitStatusCapsule({
    projectPath,
    lang,
}: {
    projectPath: string;
    lang?: string;
}) {
    const [status, setStatus] = useState<TaskGitStatusView | null>(null);
    const [open, setOpen] = useState(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [notice, setNotice] = useState("");
    const [commitMessage, setCommitMessage] = useState("");
    const [includeOutsideDir, setIncludeOutsideDir] = useState(false);
    const [mergeMethod, setMergeMethod] = useState<"squash" | "merge" | "rebase">("squash");
    const [deleteBranch, setDeleteBranch] = useState(true);
    const rootRef = useRef<HTMLDivElement | null>(null);
    const requestGenRef = useRef(0);
    const activeProjectRef = useRef(projectPath);
    activeProjectRef.current = projectPath;

    useEffect(() => {
        requestGenRef.current += 1;
        setStatus(null);
        setOpen(false);
        setError("");
        setNotice("");
        setCommitMessage("");
        setIncludeOutsideDir(false);
    }, [projectPath]);

    const refresh = useCallback(async () => {
        const fn = appBinding("GetTaskGitStatus");
        if (!fn || !projectPath) return;
        const target = projectPath;
        const gen = ++requestGenRef.current;
        try {
            const next = (await fn(target)) as TaskGitStatusView | null;
            if (activeProjectRef.current !== target || requestGenRef.current !== gen) return;
            if (next && next.connected) {
                setStatus(next);
            } else {
                setStatus(null);
            }
        } catch {
            // Keep prior state on transient refresh failure.
        }
    }, [projectPath]);

    const lastFocusRefreshRef = useRef(0);
    useEffect(() => {
        void refresh();
        const onFocus = () => {
            const now = Date.now();
            if (now - lastFocusRefreshRef.current < 5000) return;
            lastFocusRefreshRef.current = now;
            void refresh();
        };
        window.addEventListener("focus", onFocus);
        let unsub: (() => void) | undefined;
        try {
            if (typeof EventsOn === "function") {
                unsub = EventsOn("task_git_status_changed", (payload: unknown) => {
                    const p = payload && typeof payload === "object" ? (payload as Record<string, unknown>) : null;
                    if (!p || !p.project_path || String(p.project_path) === projectPath) {
                        void refresh();
                    }
                });
            }
        } catch {
            // Runtime event bus unavailable in unit tests / non-desktop mode.
        }
        return () => {
            window.removeEventListener("focus", onFocus);
            if (typeof unsub === "function") unsub();
        };
    }, [projectPath, refresh]);

    useEffect(() => {
        if (!open) return;
        const onDocClick = (event: MouseEvent) => {
            if (rootRef.current && !rootRef.current.contains(event.target as Node)) {
                setOpen(false);
            }
        };
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") setOpen(false);
        };
        document.addEventListener("mousedown", onDocClick);
        window.addEventListener("keydown", onKey);
        return () => {
            document.removeEventListener("mousedown", onDocClick);
            window.removeEventListener("keydown", onKey);
        };
    }, [open]);

    const runAction = useCallback(async (action: () => Promise<TaskGitActionResult>) => {
        const target = projectPath;
        const gen = ++requestGenRef.current;
        setBusy(true);
        setError("");
        setNotice("");
        try {
            const res = await action();
            if (activeProjectRef.current !== target || requestGenRef.current !== gen) return;
            if (res?.status) {
                setStatus(res.status);
            } else {
                await refresh();
            }
            if (res?.message) setNotice(res.message);
            setCommitMessage("");
        } catch (err) {
            if (activeProjectRef.current !== target || requestGenRef.current !== gen) return;
            setError(errorText(err));
        } finally {
            if (activeProjectRef.current === target) setBusy(false);
        }
    }, [projectPath, refresh]);

    if (!status || !status.connected || !status.is_git_repo) {
        return null;
    }

    const pill = capsuleState(status, lang);
    const hasPR = !!status.pr && status.pr.number > 0;
    const prOpen = hasPR && status.pr?.state === "open";
    const prDraft = prOpen && !!status.pr?.draft;
    const prMerged = hasPR && status.pr?.state === "merged";
    const canCommitSelected = status.dirty_in_dir_count > 0 || (includeOutsideDir && status.dirty_outside_dir_count > 0);

    const handleCommit = (push: boolean, createPR: boolean, draft: boolean) => {
        const fn = appBinding("CommitTaskGit");
        if (!fn) return;
        void runAction(() => fn({
            project_path: projectPath,
            message: commitMessage.trim(),
            include_outside_dir: includeOutsideDir,
            push,
            create_pr: createPR,
            draft,
            pr_title: commitMessage.trim(),
        }) as Promise<TaskGitActionResult>);
    };

    const handlePush = (createPR: boolean, draft: boolean) => {
        const fn = appBinding("PushTaskGit");
        if (!fn) return;
        void runAction(() => fn(projectPath, createPR, draft, commitMessage.trim(), "") as Promise<TaskGitActionResult>);
    };

    const handleCreatePR = (draft: boolean) => {
        const fn = appBinding("CreateTaskGitPR");
        if (!fn) return;
        void runAction(() => fn({
            project_path: projectPath,
            title: commitMessage.trim(),
            draft,
        }) as Promise<TaskGitActionResult>);
    };

    const handleMarkReady = () => {
        const fn = appBinding("MarkTaskGitPRReady");
        if (!fn || !status.pr) return;
        void runAction(() => fn(projectPath, status.pr!.number) as Promise<TaskGitActionResult>);
    };

    const handleMerge = () => {
        const fn = appBinding("MergeTaskGitPR");
        if (!fn || !status.pr) return;
        void runAction(() => fn({
            project_path: projectPath,
            pr_number: status.pr!.number,
            method: mergeMethod,
            delete_branch: deleteBranch,
            mark_ready_first: prDraft,
        }) as Promise<TaskGitActionResult>);
    };

    const handlePolicyChange = (policy: GitCommitPolicy) => {
        const fn = appBinding("SetTaskGitCommitPolicy");
        if (!fn) return;
        void runAction(async () => {
            await fn(projectPath, policy);
            return { ok: true, message: `${localizeText(lang, "Policy:", "策略已切换：", "策略已切換：")}${policyLabel(policy, lang)}` };
        });
    };

    return (
        <div
            ref={rootRef}
            className="mc-task-git-capsule-wrap"
            onMouseDown={(event) => event.stopPropagation()}
            onDoubleClick={(event) => event.stopPropagation()}
        >
            <button
                type="button"
                className={`mc-task-git-capsule mc-task-git-capsule--${pill.tone}`}
                data-testid="task-git-status-capsule"
                aria-expanded={open}
                onClick={() => {
                    const next = !open;
                    setOpen(next);
                    if (next) void refresh();
                }}
            >
                <TaskConfigIcon name="git" size={12} />
                <span>{pill.label}</span>
            </button>

            {open ? (
                <div className="mc-task-git-popover" data-testid="task-git-popover" role="dialog">
                    <div className="mc-task-git-popover-head">
                        <div className="mc-task-git-branch">
                            <strong>{status.branch || "HEAD"}</strong>
                            {status.base_branch && status.branch !== status.base_branch ? (
                                <span className="mc-task-git-base">→ {status.base_branch}</span>
                            ) : null}
                        </div>
                        <button
                            type="button"
                            className="mc-task-git-link"
                            disabled={busy}
                            onClick={() => void refresh()}
                        >
                            {localizeText(lang, "Refresh", "刷新", "重新整理")}
                        </button>
                    </div>

                    {status.pr ? (
                        <div className="mc-task-git-pr-row">
                            <span>
                                PR #{status.pr.number} · {prMerged ? localizeText(lang, "Merged", "已合并", "已合併") : prDraft ? "Draft" : "Open"}
                                {status.pr.mergeable === "conflicting" ? ` · ${localizeText(lang, "Conflict", "有冲突", "有衝突")}` : ""}
                            </span>
                            {status.pr.url ? (
                                <button type="button" className="mc-task-git-link" onClick={() => openExternalURL(status.pr!.url)}>
                                    {localizeText(lang, "Open", "打开网页", "開啟網頁")}
                                </button>
                            ) : null}
                        </div>
                    ) : null}

                    {status.dirty_count > 0 ? (
                        <div className="mc-task-git-section">
                            <input
                                type="text"
                                className="mc-task-git-input"
                                data-testid="task-git-commit-message"
                                value={commitMessage}
                                disabled={busy}
                                placeholder={localizeText(lang, "Commit message (optional)", "提交说明（可选）", "提交說明（可選）")}
                                onChange={(e) => setCommitMessage(e.target.value)}
                            />
                            {status.dirty_outside_dir_count > 0 ? (
                                <label className="mc-task-git-check">
                                    <input
                                        type="checkbox"
                                        checked={includeOutsideDir}
                                        disabled={busy}
                                        onChange={(e) => setIncludeOutsideDir(e.target.checked)}
                                    />
                                    <span>
                                        {localizeText(
                                            lang,
                                            `Include ${status.dirty_outside_dir_count} file(s) outside ${status.dir}`,
                                            `包含子目录 ${status.dir} 外的 ${status.dirty_outside_dir_count} 个文件改动`,
                                            `包含子目錄 ${status.dir} 外的 ${status.dirty_outside_dir_count} 個檔案改動`,
                                        )}
                                    </span>
                                </label>
                            ) : null}
                            <div className="mc-task-git-actions">
                                <button
                                    type="button"
                                    className="mc-task-git-btn mc-task-git-btn--primary"
                                    data-testid="task-git-commit-push-btn"
                                    disabled={busy || !canCommitSelected}
                                    onClick={() => handleCommit(true, false, false)}
                                >
                                    {busy ? localizeText(lang, "Working…", "处理中…", "處理中…") : localizeText(lang, "Commit & push", "提交并推送", "提交並推送")}
                                </button>
                                <button
                                    type="button"
                                    className="mc-task-git-btn"
                                    data-testid="task-git-commit-only-btn"
                                    disabled={busy || !canCommitSelected}
                                    onClick={() => handleCommit(false, false, false)}
                                >
                                    {localizeText(lang, "Commit only", "仅本地提交", "僅本地提交")}
                                </button>
                            </div>
                        </div>
                    ) : status.ahead_count > 0 ? (
                        <div className="mc-task-git-section">
                            <div className="mc-task-git-actions">
                                <button
                                    type="button"
                                    className="mc-task-git-btn mc-task-git-btn--primary"
                                    data-testid="task-git-push-btn"
                                    disabled={busy}
                                    onClick={() => handlePush(false, false)}
                                >
                                    {busy ? localizeText(lang, "Pushing…", "推送中…", "推送中…") : localizeText(lang, "Push", "推送", "推送")}
                                </button>
                                {!prOpen ? (
                                    <button
                                        type="button"
                                        className="mc-task-git-btn"
                                        data-testid="task-git-push-pr-btn"
                                        disabled={busy}
                                        onClick={() => handlePush(true, true)}
                                    >
                                        {localizeText(lang, "Push & Draft PR", "推送并建 Draft PR", "推送並建 Draft PR")}
                                    </button>
                                ) : null}
                            </div>
                        </div>
                    ) : !prOpen && !prMerged && status.branch && !status.on_base_branch ? (
                        <div className="mc-task-git-section">
                            <div className="mc-task-git-actions">
                                <button
                                    type="button"
                                    className="mc-task-git-btn mc-task-git-btn--primary"
                                    data-testid="task-git-create-pr-btn"
                                    disabled={busy}
                                    onClick={() => handleCreatePR(false)}
                                >
                                    {localizeText(lang, "Create PR", "创建 PR", "建立 PR")}
                                </button>
                                <button
                                    type="button"
                                    className="mc-task-git-btn"
                                    data-testid="task-git-create-draft-pr-btn"
                                    disabled={busy}
                                    onClick={() => handleCreatePR(true)}
                                >
                                    {localizeText(lang, "Create Draft PR", "创建 Draft PR", "建立 Draft PR")}
                                </button>
                            </div>
                        </div>
                    ) : null}

                    {prOpen ? (
                        <div className="mc-task-git-section">
                            <div className="mc-task-git-merge-opts">
                                <select
                                    aria-label={localizeText(lang, "Merge method", "合并方式", "合併方式")}
                                    value={status.service === "gitlab" && mergeMethod === "rebase" ? "squash" : mergeMethod}
                                    disabled={busy}
                                    onChange={(e) => setMergeMethod(e.target.value as "squash" | "merge" | "rebase")}
                                >
                                    <option value="squash">Squash</option>
                                    <option value="merge">Merge commit</option>
                                    {status.service !== "gitlab" ? <option value="rebase">Rebase</option> : null}
                                </select>
                                <label className="mc-task-git-check">
                                    <input
                                        type="checkbox"
                                        checked={deleteBranch}
                                        disabled={busy}
                                        onChange={(e) => setDeleteBranch(e.target.checked)}
                                    />
                                    <span>{localizeText(lang, "Delete branch", "删除分支", "刪除分支")}</span>
                                </label>
                            </div>
                            {status.pr?.mergeable === "conflicting" ? (
                                <div className="mc-task-git-error">
                                    {localizeText(lang, "Conflicts detected. Resolve conflicts before merging.", "检测到代码冲突，请先解决冲突后再合并。", "偵測到程式碼衝突，請先解決衝突後再合併。")}
                                </div>
                            ) : null}
                            <div className="mc-task-git-actions">
                                {prDraft ? (
                                    <button
                                        type="button"
                                        className="mc-task-git-btn mc-task-git-btn--primary"
                                        data-testid="task-git-ready-pr-btn"
                                        disabled={busy}
                                        onClick={handleMarkReady}
                                    >
                                        {localizeText(lang, "Mark ready", "转为 Ready", "轉為 Ready")}
                                    </button>
                                ) : null}
                                <button
                                    type="button"
                                    className={`mc-task-git-btn ${prDraft ? "" : "mc-task-git-btn--primary"}`}
                                    data-testid="task-git-merge-pr-btn"
                                    disabled={busy || status.pr?.mergeable === "conflicting"}
                                    onClick={handleMerge}
                                >
                                    {localizeText(lang, "Merge PR", "合并 PR", "合併 PR")}
                                </button>
                            </div>
                        </div>
                    ) : null}

                    <div className="mc-task-git-policy-row">
                        <span className="mc-task-git-policy-label">{localizeText(lang, "Policy", "策略", "策略")}</span>
                        <div className="mc-task-git-policy-tabs">
                            {(["manual", "auto_draft_pr", "auto_pr"] as GitCommitPolicy[]).map((p) => (
                                <button
                                    key={p}
                                    type="button"
                                    className={status.commit_policy === p ? "is-active" : undefined}
                                    disabled={busy}
                                    onClick={() => handlePolicyChange(p)}
                                >
                                    {p === "manual"
                                        ? localizeText(lang, "Manual", "手动", "手動")
                                        : p === "auto_draft_pr"
                                            ? "Draft PR"
                                            : "PR"}
                                </button>
                            ))}
                        </div>
                    </div>

                    {notice ? <div className="mc-task-git-notice">{notice}</div> : null}
                    {error || status.pr_error ? <div className="mc-task-git-error">{error || status.pr_error}</div> : null}
                </div>
            ) : null}
        </div>
    );
}

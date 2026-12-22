import { useCallback, useEffect, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { GetRepoWiki, GetRepoWikiPage, RefreshRepoWiki, ScheduleRepoWikiMaintenance, SetRepoWikiEnabled, type RepoWikiStatus } from "../../../wailsjs/go/main/App";
import { startVisibleInterval } from "../../utils/visibleInterval";
import type { CodeFile } from "./useCodePreviewState";
import type { Theme } from "./aiAssistantPanelTheme";
import { localizeText } from "./aiAssistantI18n";
import { REPO_WIKI_INDEX_PATH } from "./repoWikiPaths";
import { normalizeProjectSessionPath } from "./assistantSessionPath";
import { Z } from "../ui/zIndex";

const REPO_WIKI_POLL_MS = 10 * 60 * 1000;
const EMPTY_STATUS: RepoWikiStatus = { enabled: false, generating: false, ready: false, pages: [] };

type RepoWikiController = {
    available: boolean;
    status: RepoWikiStatus;
    loading: boolean;
    settingsOpen: boolean;
    open: () => void;
    closeSettings: () => void;
    setEnabled: (enabled: boolean) => void;
    openPage: (pagePath: string, anchor?: string) => void;
};

export function useRepoWiki({
    projectPath,
    available,
    activeFilePath,
    adoptFile,
    onOpened,
    executionSettled = false,
}: {
    projectPath: string;
    available: boolean;
    activeFilePath: string;
    adoptFile: (file: CodeFile) => void;
    onOpened: () => void;
    executionSettled?: boolean;
}): RepoWikiController {
    const [status, setStatus] = useState<RepoWikiStatus>(EMPTY_STATUS);
    const [loading, setLoading] = useState(false);
    const [settingsOpen, setSettingsOpen] = useState(false);
    const generationRef = useRef(0);
    const pageRequestRef = useRef(0);
    const projectEpochRef = useRef(0);
    const waitOwnerRef = useRef(0);
    const revisionRef = useRef(0);
    const hasCommittedStatusRef = useRef(false);
    const watchedWikiPageRef = useRef("");
    const watchedDuringFileRef = useRef("");
    const maintenanceProjectRef = useRef("");
    const projectPathRef = useRef(projectPath);
    projectPathRef.current = projectPath;
    const activeFilePathRef = useRef(activeFilePath);
    activeFilePathRef.current = activeFilePath;
    const statusRef = useRef(status);
    statusRef.current = status;
    // A later commit has a higher revision and wins even when this call's
    // generation is already stale. The same revision still follows the
    // generation fence, so a missing revision (older payloads and tests)
    // keeps the previous behavior. The ref is updated here, not from
    // statusRef, because two accepts in one turn must see each other.
    const commitStatusRef = useRef<(next: RepoWikiStatus, generation: number, epoch: number) => boolean>(() => false);
    const reloadOpenWikiPageRef = useRef<(previousUpdatedAt: string, next: RepoWikiStatus, firstStatus: boolean) => void>(() => {});
    commitStatusRef.current = (next, generation, epoch) => {
        if (epoch !== projectEpochRef.current) return false;
        const revision = next.revision ?? 0;
        if (revision < revisionRef.current) return false;
        if (revision === revisionRef.current && generation !== generationRef.current) return false;
        if (!next.enabled) {
            pageRequestRef.current += 1;
            watchedWikiPageRef.current = "";
            watchedDuringFileRef.current = "";
        }
        const previousUpdatedAt = statusRef.current.updated_at || "";
        const firstStatus = !hasCommittedStatusRef.current;
        hasCommittedStatusRef.current = true;
        revisionRef.current = revision;
        statusRef.current = next;
        setStatus(next);
        reloadOpenWikiPageRef.current(previousUpdatedAt, next, firstStatus);
        return true;
    };

    const refreshStatus = useCallback(async (quiet = false): Promise<RepoWikiStatus | null> => {
        if (!available || !projectPath) return null;
        const requested = projectPath;
        const epoch = projectEpochRef.current;
        const generation = ++generationRef.current;
        const waitOwner = quiet ? 0 : ++waitOwnerRef.current;
        if (!quiet) setLoading(true);
        try {
            const next = await GetRepoWiki(requested);
            if (requested !== projectPathRef.current) return null;
            if (!commitStatusRef.current(next, generation, epoch)) return null;
            return next;
        } catch (error) {
            if (epoch === projectEpochRef.current && generation === generationRef.current && requested === projectPathRef.current) {
                const message = error instanceof Error ? error.message : String(error);
                setStatus((current) => {
                    const patched = { ...current, error: message };
                    statusRef.current = patched;
                    return patched;
                });
            }
            return null;
        } finally {
            if (!quiet && waitOwner === waitOwnerRef.current) setLoading(false);
        }
    }, [available, projectPath]);

    useEffect(() => {
        projectEpochRef.current += 1;
        generationRef.current += 1;
        pageRequestRef.current += 1;
        revisionRef.current = 0;
        hasCommittedStatusRef.current = false;
        watchedWikiPageRef.current = "";
        watchedDuringFileRef.current = "";
        maintenanceProjectRef.current = "";
        waitOwnerRef.current += 1;
        statusRef.current = EMPTY_STATUS;
        setStatus(EMPTY_STATUS);
        setLoading(false);
        setSettingsOpen(false);
        if (available && projectPath) void refreshStatus();
        return () => {
            projectEpochRef.current += 1;
            generationRef.current += 1;
            pageRequestRef.current += 1;
            waitOwnerRef.current += 1;
        };
    }, [available, projectPath, refreshStatus]);

    useEffect(() => {
        if (!executionSettled) {
            maintenanceProjectRef.current = "";
            return;
        }
        if (!available || !projectPath || !status.enabled) return;
        const project = normalizeProjectSessionPath(projectPath);
        if (!project || maintenanceProjectRef.current === project) return;
        maintenanceProjectRef.current = project;
        void ScheduleRepoWikiMaintenance(projectPath).catch(() => undefined);
    }, [available, executionSettled, projectPath, status.enabled]);

    const openPage = useCallback((pagePath: string, _anchor = "", focus = true) => {
        if (!projectPath) return;
        if (pagePath.startsWith(".repowiki/")) {
            watchedWikiPageRef.current = pagePath;
            watchedDuringFileRef.current = activeFilePathRef.current;
        }
        const requestedProject = projectPath;
        const projectEpoch = projectEpochRef.current;
        const activeAtRequest = activeFilePathRef.current;
        const request = ++pageRequestRef.current;
        void (async () => {
            try {
                const page = await GetRepoWikiPage(requestedProject, pagePath);
                if (projectEpoch !== projectEpochRef.current || request !== pageRequestRef.current) return;
                if (activeFilePathRef.current !== activeAtRequest) return;
                const file: CodeFile = {
                    filePath: page.path,
                    fileName: page.title || page.path.split("/").pop() || "Repo Wiki",
                    content: page.content || "",
                    opType: "read",
                    language: "markdown",
                    updatedAt: Date.now(),
                    projectPath,
                    repoWiki: true,
                    previewTruncated: page.truncated === true,
                };
                adoptFile(file);
                if (focus) onOpened();
            } catch {
                // A removed directory or page retires the view on the next status poll.
            }
        })();
    }, [adoptFile, onOpened, projectPath]);
    // The first status of a project only records the baseline. Later commits
    // reload when the snapshot stamp appears or changes. Enable's own status
    // has no stamp yet, so the completion after it must refresh the page the
    // user just opened, even if the preview path is still the previous file.
    reloadOpenWikiPageRef.current = (previousUpdatedAt, next, firstStatus) => {
        if (firstStatus) return;
        const stamp = next.updated_at || "";
        if (!stamp || stamp === previousUpdatedAt || !next.enabled) return;
        const active = activeFilePathRef.current;
        const watched = watchedWikiPageRef.current;
        const during = watchedDuringFileRef.current;
        if (watched) {
            // The preview prop can still be the file from before openPage, or
            // the previous wiki page, while the request we just made is newer.
            if (!active || active === during || active === watched) {
                openPage(watched, "", false);
                return;
            }
            if (active.startsWith(".repowiki/")) {
                watchedWikiPageRef.current = active;
                watchedDuringFileRef.current = active;
                openPage(active, "", false);
                return;
            }
            watchedWikiPageRef.current = "";
            watchedDuringFileRef.current = "";
            return;
        }
        if (active.startsWith(".repowiki/")) openPage(active, "", false);
    };

    useEffect(() => {
        const watched = watchedWikiPageRef.current;
        if (!watched) return;
        if (!activeFilePath || activeFilePath === watchedDuringFileRef.current) return;
        if (activeFilePath.startsWith(".repowiki/")) {
            watchedWikiPageRef.current = activeFilePath;
            watchedDuringFileRef.current = activeFilePath;
            return;
        }
        watchedWikiPageRef.current = "";
        watchedDuringFileRef.current = "";
    }, [activeFilePath]);

    useEffect(() => {
        if (!available || !projectPath) return;
        const handleStatus = (payload: unknown) => {
            const eventPath = payload && typeof payload === "object" ? String((payload as { project_path?: string }).project_path || "") : "";
            if (eventPath && normalizeProjectSessionPath(eventPath) !== normalizeProjectSessionPath(projectPath)) return;
            const epoch = projectEpochRef.current;
            void (async () => {
                if (epoch !== projectEpochRef.current) return;
                await refreshStatus(true);
            })();
        };
        const off = EventsOn("repo-wiki:status", handleStatus);
        const stopPolling = startVisibleInterval(() => {
            const projectEpoch = projectEpochRef.current;
            const generation = generationRef.current;
            void (async () => {
                if (statusRef.current.enabled) {
                    const next = await RefreshRepoWiki(projectPath);
                    commitStatusRef.current(next, generation, projectEpoch);
                    return;
                }
                const current = await refreshStatus(true);
                if (!current?.enabled || projectEpochRef.current !== projectEpoch) return;
                const after = generationRef.current;
                const next = await RefreshRepoWiki(projectPath);
                commitStatusRef.current(next, after, projectEpoch);
            })().catch(async () => {
                await refreshStatus(true);
            });
        }, REPO_WIKI_POLL_MS);
        return () => {
            if (typeof off === "function") off();
            stopPolling();
        };
    }, [available, projectPath, refreshStatus]);

    const open = useCallback(() => {
        const projectEpoch = projectEpochRef.current;
        void (async () => {
            if (projectEpoch !== projectEpochRef.current) return;
            const accepted = await refreshStatus();
            if (projectEpoch !== projectEpochRef.current) return;
            // A status refresh that finished first already holds the newer
            // snapshot. This call returning nothing is not "wiki is off".
            const current = accepted ?? statusRef.current;
            if (!current.enabled) {
                setSettingsOpen(true);
                return;
            }
            openPage(REPO_WIKI_INDEX_PATH);
            const generation = generationRef.current;
            void RefreshRepoWiki(projectPath).then((next) => {
                commitStatusRef.current(next, generation, projectEpoch);
            }).catch(() => undefined);
        })();
    }, [openPage, projectPath, refreshStatus]);

    const setEnabled = useCallback((enabled: boolean) => {
        if (!projectPath) return;
        const projectEpoch = projectEpochRef.current;
        const generation = ++generationRef.current;
        const waitOwner = ++waitOwnerRef.current;
        setLoading(true);
        void (async () => {
            try {
                const next = await SetRepoWikiEnabled(projectPath, enabled);
                if (projectEpoch !== projectEpochRef.current) return;
                // Enable's snapshot is taken when the run starts, so a later
                // completion has a higher revision and must win. Disable's
                // snapshot is taken after the directory is gone, so it must
                // win over a read that still saw the wiki.
                if (!commitStatusRef.current(next, generation, projectEpoch)) return;
                // A published error means the directory and the switch now
                // agree, and the dialog has to stay up so the alert is visible.
                if (next.error) return;
                setSettingsOpen(false);
                if (enabled) openPage(REPO_WIKI_INDEX_PATH);
            } catch (error) {
                if (projectEpoch !== projectEpochRef.current || generation !== generationRef.current) return;
                const message = error instanceof Error ? error.message : String(error);
                // The call can fail after it has already created or removed
                // .repowiki. The directory is the switch, so read it again
                // instead of painting the error onto the previous snapshot.
                let fresh: RepoWikiStatus | null = null;
                try {
                    fresh = await GetRepoWiki(projectPath);
                } catch {
                    fresh = null;
                }
                if (projectEpoch !== projectEpochRef.current || generation !== generationRef.current) return;
                if (!fresh) {
                    setStatus((current) => {
                        const patched = { ...current, error: message };
                        statusRef.current = patched;
                        return patched;
                    });
                    return;
                }
                const applied = enabled ? fresh.enabled : !fresh.enabled;
                const merged = { ...fresh };
                if (!applied && !merged.error) merged.error = message;
                if (!commitStatusRef.current(merged, generation, projectEpoch)) return;
                if (merged.error) return;
                if (merged.enabled && enabled) {
                    setSettingsOpen(false);
                    openPage(REPO_WIKI_INDEX_PATH);
                }
            } finally {
                if (waitOwner === waitOwnerRef.current) setLoading(false);
            }
        })();
    }, [openPage, projectPath]);

    return {
        available,
        status,
        loading,
        settingsOpen,
        open,
        closeSettings: () => setSettingsOpen(false),
        setEnabled,
        openPage: (pagePath, anchor) => openPage(pagePath, anchor, true),
    };
}

export function RepoWikiButton({ lang, generating, onClick }: { lang: string; generating: boolean; onClick: () => void }) {
    const label = localizeText(lang, "Repo Wiki", "仓库 Wiki", "倉庫 Wiki");
    return (
        <button
            type="button"
            className="task-icon-btn"
            data-testid="repo-wiki-btn"
            aria-label={label}
            title={label}
            aria-busy={generating}
            onMouseDown={(event) => event.stopPropagation()}
            onDoubleClick={(event) => event.stopPropagation()}
            onClick={onClick}
        >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v15H6.5A2.5 2.5 0 0 0 4 20.5z" />
                <path d="M4 18.5A2.5 2.5 0 0 1 6.5 16H20" />
                <path d="M8 7h8M8 10h6" />
            </svg>
        </button>
    );
}

export function RepoWikiSettingsDialog({ lang, theme, enabled, loading, error, onToggle, onClose }: {
    lang: string;
    theme: Theme;
    enabled: boolean;
    loading: boolean;
    error?: string;
    onToggle: (enabled: boolean) => void;
    onClose: () => void;
}) {
    return (
        <div role="presentation" onMouseDown={onClose} style={{ position: "fixed", inset: 0, zIndex: Z.overlay, display: "flex", alignItems: "center", justifyContent: "center", background: "rgba(0,0,0,.38)", padding: 20 }}>
            <div role="dialog" aria-modal="true" aria-label={localizeText(lang, "Repo Wiki settings", "Repo Wiki 设置", "Repo Wiki 設定")} onMouseDown={(event) => event.stopPropagation()} style={{ width: "min(440px, 100%)", background: theme.bg, color: theme.text, border: `1px solid ${theme.divider}`, borderRadius: 14, boxShadow: "0 24px 70px rgba(0,0,0,.28)", padding: 22 }}>
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
                    <div style={{ fontSize: 17, fontWeight: 700 }}>{localizeText(lang, "Repo Wiki", "仓库 Wiki", "倉庫 Wiki")}</div>
                    <button type="button" className="task-icon-btn" aria-label={localizeText(lang, "Close", "关闭", "關閉")} onClick={onClose}>×</button>
                </div>
                <p style={{ margin: "12px 0 18px", color: theme.textMuted, fontSize: 13, lineHeight: 1.65 }}>
                    {localizeText(lang, "Generate navigable project documentation in .repowiki. Updates run in the background while the coding agent is open.", "在 .repowiki 中生成可跳转的项目文档。编程 Agent 打开期间会在后台更新，不影响正常执行。", "在 .repowiki 中產生可跳轉的專案文件。程式 Agent 開啟期間會在背景更新，不影響正常執行。")}
                </p>
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 16, padding: "14px 0", borderTop: `1px solid ${theme.divider}`, borderBottom: `1px solid ${theme.divider}` }}>
                    <div>
                        <div style={{ fontSize: 14, fontWeight: 600 }}>{localizeText(lang, "Enable Repo Wiki", "开启 Repo Wiki", "開啟 Repo Wiki")}</div>
                        <div style={{ marginTop: 4, fontSize: 12, color: theme.textMuted }}>{localizeText(lang, "Deleting .repowiki turns this off.", "删除 .repowiki 即视为关闭。", "刪除 .repowiki 即視為關閉。")}</div>
                    </div>
                    <button type="button" role="switch" aria-checked={enabled} aria-label={localizeText(lang, "Enable Repo Wiki", "开启 Repo Wiki", "開啟 Repo Wiki")} disabled={loading} onClick={() => onToggle(!enabled)} style={{ width: 44, height: 25, borderRadius: 999, border: "none", padding: 3, cursor: loading ? "wait" : "pointer", background: enabled ? theme.btnColor : theme.divider, transition: "background 120ms ease" }}>
                        <span style={{ display: "block", width: 19, height: 19, borderRadius: "50%", background: "#fff", transform: enabled ? "translateX(19px)" : "translateX(0)", transition: "transform 120ms ease", boxShadow: "0 1px 3px rgba(0,0,0,.25)" }} />
                    </button>
                </div>
                {error ? <div role="alert" style={{ marginTop: 12, color: theme.errorText, fontSize: 12 }}>{error}</div> : null}
            </div>
        </div>
    );
}

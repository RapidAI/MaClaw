import { useCallback, useEffect, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { GetRepoWiki, GetRepoWikiPage, RefreshRepoWiki, SetRepoWikiEnabled, type RepoWikiStatus } from "../../../wailsjs/go/main/App";
import type { CodeFile } from "./useCodePreviewState";
import type { Theme } from "./aiAssistantPanelTheme";
import { localizeText } from "./aiAssistantI18n";
import { REPO_WIKI_INDEX_PATH } from "./repoWikiPaths";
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
}: {
    projectPath: string;
    available: boolean;
    activeFilePath: string;
    adoptFile: (file: CodeFile) => void;
    onOpened: () => void;
}): RepoWikiController {
    const [status, setStatus] = useState<RepoWikiStatus>(EMPTY_STATUS);
    const [loading, setLoading] = useState(false);
    const [settingsOpen, setSettingsOpen] = useState(false);
    const generationRef = useRef(0);
    const pageRequestRef = useRef(0);
    const projectEpochRef = useRef(0);
    const statusRef = useRef(status);
    statusRef.current = status;

    const refreshStatus = useCallback(async (): Promise<RepoWikiStatus | null> => {
        if (!available || !projectPath) return null;
        const generation = ++generationRef.current;
        setLoading(true);
        try {
            const next = await GetRepoWiki(projectPath);
            if (generation !== generationRef.current) return null;
            setStatus(next);
            return next;
        } catch (error) {
            if (generation === generationRef.current) {
                setStatus((current) => ({ ...current, error: error instanceof Error ? error.message : String(error) }));
            }
            return null;
        } finally {
            if (generation === generationRef.current) setLoading(false);
        }
    }, [available, projectPath]);

    useEffect(() => {
        projectEpochRef.current += 1;
        generationRef.current += 1;
        pageRequestRef.current += 1;
        setStatus(EMPTY_STATUS);
        setSettingsOpen(false);
        if (available && projectPath) void refreshStatus();
    }, [available, projectPath, refreshStatus]);

    const openPage = useCallback((pagePath: string, anchor = "", focus = true) => {
        if (!projectPath) return;
        const requestedProject = projectPath;
        const projectEpoch = projectEpochRef.current;
        const request = ++pageRequestRef.current;
        void (async () => {
            try {
                const page = await GetRepoWikiPage(requestedProject, pagePath);
                if (projectEpoch !== projectEpochRef.current || request !== pageRequestRef.current) return;
                const file: CodeFile = {
                    filePath: page.path,
                    fileName: page.title || page.path.split("/").pop() || "Repo Wiki",
                    content: page.content || "",
                    opType: "read",
                    language: "markdown",
                    updatedAt: Date.now(),
                    projectPath,
                    repoWiki: true,
                };
                adoptFile(file);
                if (focus) onOpened();
                if (anchor) {
                    requestAnimationFrame(() => requestAnimationFrame(() => {
                        if (projectEpoch !== projectEpochRef.current || request !== pageRequestRef.current) return;
                        if (typeof CSS !== "undefined" && CSS.escape) {
                            document.querySelector(`[id="${CSS.escape(anchor)}"]`)?.scrollIntoView({ block: "start" });
                        }
                    }));
                }
            } catch {
                // A removed directory or page retires the view on the next status poll.
            }
        })();
    }, [adoptFile, onOpened, projectPath]);

    useEffect(() => {
        if (!available || !projectPath) return;
        const handleStatus = (payload: unknown) => {
            const eventPath = payload && typeof payload === "object" ? String((payload as { project_path?: string }).project_path || "") : "";
            if (eventPath && eventPath !== projectPath) return;
            void refreshStatus();
            if (activeFilePath.startsWith(".repowiki/")) openPage(activeFilePath, "", false);
        };
        const off = EventsOn("repo-wiki:status", handleStatus);
        const timer = window.setInterval(() => {
            const projectEpoch = projectEpochRef.current;
            void (async () => {
                const current = await refreshStatus();
                if (current?.enabled) {
                    const next = await RefreshRepoWiki(projectPath);
                    if (statusRef.current.enabled && projectEpochRef.current === projectEpoch) setStatus(next);
                }
            })();
        }, REPO_WIKI_POLL_MS);
        return () => {
            if (typeof off === "function") off();
            window.clearInterval(timer);
        };
    }, [activeFilePath, available, openPage, projectPath, refreshStatus]);

    const open = useCallback(() => {
        const projectEpoch = projectEpochRef.current;
        void (async () => {
            const current = await refreshStatus();
            if (!current || projectEpoch !== projectEpochRef.current) return;
            if (!current.enabled) {
                setSettingsOpen(true);
                return;
            }
            openPage(REPO_WIKI_INDEX_PATH);
            void RefreshRepoWiki(projectPath).then((next) => {
                if (projectEpoch === projectEpochRef.current) setStatus(next);
            }).catch(() => undefined);
        })();
    }, [openPage, projectPath, refreshStatus]);

    const setEnabled = useCallback((enabled: boolean) => {
        if (!projectPath) return;
        const projectEpoch = projectEpochRef.current;
        generationRef.current += 1;
        setLoading(true);
        void (async () => {
            try {
                const next = await SetRepoWikiEnabled(projectPath, enabled);
                if (projectEpoch !== projectEpochRef.current) return;
                setStatus(next);
                setSettingsOpen(false);
                if (enabled) {
                    openPage(REPO_WIKI_INDEX_PATH);
                    void RefreshRepoWiki(projectPath).then((next) => {
                        if (projectEpoch === projectEpochRef.current) setStatus(next);
                    }).catch(() => undefined);
                }
            } catch (error) {
                if (projectEpoch === projectEpochRef.current) {
                    setStatus((current) => ({ ...current, error: error instanceof Error ? error.message : String(error) }));
                }
            } finally {
                if (projectEpoch === projectEpochRef.current) setLoading(false);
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
            {generating ? <span className="repo-wiki-busy-dot" aria-hidden="true" /> : null}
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

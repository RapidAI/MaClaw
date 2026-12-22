import { memo, useCallback, useEffect, useRef, useState, useSyncExternalStore, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { Z } from "../ui/zIndex";
import { createPortal } from "react-dom";
import type { Theme } from "./aiAssistantPanelTheme";
import { GetTabWorkingDir, SetTabWorkingDir, OpenProjectDirectory, SelectWorkingDir } from "../../../wailsjs/go/main/App";
import { chromeText } from "../../i18n/chromeText";
import { cloudWorkspaceIdFromPath, isCloudWorkspacePath, isExplicitTaskCopy, lookupCloudWorkspaceDisplayName, remoteWorkspaceLocationLabel, subscribeCloudWorkspaceDisplayNames } from "./codingTaskMode";
import { expertIDFromTaskTags, normalizeProjectSessionPath } from "./aiAssistantPanelSessionUtils";
import { IconFolder, IconFolderOpen } from "./WorkbenchIcons";
import { builtinExpertIcon, DEFAULT_EXPERT_ICON } from "./expertTypes";


export interface SessionWorkingDirChipProps {
    /** Current active tab ID. Empty string = local tab. */
    tabId: string;
    /** Changes after the backend has initialized this tab's session. */
    sessionReadyRevision?: number;
    theme: Theme;
    lang?: string;
    /** Fired after the user successfully switches this tab's working directory. */
    onWorkingDirChange?: (path: string) => void;
    /** Fired whenever the resolved working directory is known, including first load. */
    onWorkingDirResolved?: (path: string, tabId: string) => void;
    /** Fired when a directory switch fails, so the panel can surface it visibly. */
    onSwitchError?: (message: string) => void;
    /** Cloud workspace: reopen the in-app file browser instead of Explorer. */
    onOpenCloudFiles?: () => void;
    /** Remote coding: tooltip and copy use SSH host + remote directory. The chip text stays 远程. */
    remoteHost?: string;
    remoteWorkDir?: string;
    remotePort?: number;
    /** Shown to the right of the folder when this session is a specific expert. */
    expert?: { name?: string; icon?: string } | null;
}

interface DirState {
    path: string;
    isDefault: boolean;
}

const MENU_WIDTH = 176;
const MENU_MAX_HEIGHT = 240;

async function readTabWorkingDir(tabId: string): Promise<DirState | null> {
    const result = await GetTabWorkingDir(tabId) as { path?: string; is_default?: boolean };
    if (typeof result?.path !== "string" || !result.path.trim()) return null;
    return { path: result.path, isDefault: !!result.is_default };
}

/** One localized line for a failed switch; the backend detail is appended for diagnosis. */
export function switchDirFailureMessage(lang: string | undefined, err: unknown): string {
    const detail = err instanceof Error && err.message.trim() ? err.message.trim() : "";
    const base = chromeText(
        lang,
        "Failed to switch the working directory. The tab keeps its current directory.",
        "工作目录切换失败，本次仍使用原目录。",
        "工作目錄切換失敗，本次仍使用原目錄。",
    );
    return detail ? `${base} (${detail})` : base;
}

/** Truncates a path in the middle: D:\very\long\...\final\dir */
export function truncatePathMiddle(path: string, maxLen: number): string {
    if (path.length <= maxLen) return path;
    const sep = path.includes("\\") ? "\\" : "/";
    const parts = path.split(sep);
    if (parts.length <= 3) return keepPathTail(path, maxLen);
    // Keep first part (drive) and last 2 parts, ellipsis in middle.
    const head = parts.slice(0, 1).join(sep);
    const tail = parts.slice(-2).join(sep);
    const result = `${head}${sep}...${sep}${tail}`;
    if (result.length > maxLen) return keepPathTail(path, maxLen);
    return result;
}

/** The header is the only visible path, so a too-long label keeps the folder, not the drive prefix. */
function keepPathTail(path: string, maxLen: number): string {
    const ellipsis = "...";
    if (path.length <= maxLen) return path;
    const keep = Math.max(1, maxLen - ellipsis.length);
    return ellipsis + path.slice(-keep);
}

/** Header location: local path, `host[:port]/dir`, or cloud workspace name. */
export function workingDirDisplayLabel(
    path: string,
    lang?: string,
    remote?: { host?: string; workDir?: string; port?: number } | null,
    cloudName?: string,
): string {
    if (isCloudWorkspacePath(path)) {
        const name = String(cloudName || "").trim()
            || lookupCloudWorkspaceDisplayName(cloudWorkspaceIdFromPath(path));
        if (name) return name;
        return chromeText(lang, "Cloud workspace", "云端工作区", "雲端工作區");
    }
    const host = String(remote?.host || "").trim();
    const remoteDir = String(remote?.workDir || "").trim();
    if (host || remoteDir) return remoteWorkspaceLocationLabel(host, remoteDir, remote?.port);
    return truncatePathMiddle(path, 42);
}

/** Composer chip: local / remote, or the cloud-workspace label. No path. */
export function composerWorkspaceKindLabel(
    path: string,
    lang?: string,
    remote?: { host?: string; workDir?: string; port?: number } | null,
): string {
    if (isCloudWorkspacePath(path)) {
        return chromeText(lang, "Cloud workspace", "云端工作区", "雲端工作區");
    }
    if (String(remote?.host || "").trim() || String(remote?.workDir || "").trim()) {
        return chromeText(lang, "Remote", "远程", "遠端");
    }
    return chromeText(lang, "Local", "本地", "本地");
}

/** Live workspace name. An empty id stays empty and still follows later cache writes. */
export function useCloudWorkspaceDisplayName(workspaceId: string): string {
    const id = String(workspaceId || "").trim();
    return useSyncExternalStore(
        subscribeCloudWorkspaceDisplayNames,
        () => lookupCloudWorkspaceDisplayName(id),
        () => lookupCloudWorkspaceDisplayName(id),
    );
}

/**
 * Session-level working directory chip, rendered inside the input composer
 * toolbar after the permission-mode button.
 * The chip itself only names the kind (本地 / 远程 / 云端工作区). Tooltip and
 * copy share the full path, the server location, or the cloud workspace name.
 * Click the chip to open a menu: open the directory, switch it, or copy that location.
 * Cloud and remote workspaces hide directory switching.
 * A non-general expert sits to the right of that folder: its icon and name.
 * A task started from an expert is a project tab. Its title is the
 * instruction, so the badge reads the persona (expertName or the catalog),
 * never that instruction.
 */
export function composerExpertFromTab(
    tab: { type?: string; expertId?: string; title?: string; expertName?: string; expertIcon?: string } | null | undefined,
    catalog?: ReadonlyArray<{ id?: string; name?: string; icon?: string }> | null,
): { name: string; icon?: string } | null {
    if (!tab || (tab.type !== "expert" && tab.type !== "project")) return null;
    const id = String(tab.expertId || "").trim();
    if (!id) return null;
    const known = (catalog || []).find(item => String(item?.id || "").trim() === id);
    // A stamp equal to the id is a catalog miss, not a label. The catalog
    // name fills that hole. A real stamp still wins over a stale catalog row.
    const stampedName = String(tab.expertName || "").trim();
    const catalogName = String(known?.name || "").trim();
    const persona = (stampedName && stampedName !== id ? stampedName : "")
        || (catalogName && catalogName !== id ? catalogName : "");
    const title = String(tab.title || "").trim();
    // Expert tabs still fall back to the title, then the id. A project tab's
    // title is the instruction, so an unresolved persona stays hidden.
    const name = persona || (tab.type === "expert" ? (title && title !== id ? title : id) : "");
    if (!name) return null;
    const icon = String(tab.expertIcon || "").trim() || String(known?.icon || "").trim() || builtinExpertIcon(id);
    return icon ? { name, icon } : { name };
}

/** Expert id worn by this tab, including a task row that has not been stamped yet. */
export function composerExpertIdForTab(
    tab: { type?: string; expertId?: string; projectPath?: string } | null | undefined,
    tasks?: ReadonlyArray<{ project_path?: string; tags?: readonly string[] | null; active_workflow?: { project_path?: string } }> | null,
): string {
    const stamped = String(tab?.expertId || "").trim();
    if (stamped) return tab?.type === "expert" || tab?.type === "project" ? stamped : "";
    if (tab?.type !== "project") return "";
    const target = normalizeProjectSessionPath(tab.projectPath || "").toLowerCase();
    if (!target) return "";
    const samePath = (path?: string) => {
        const normalized = normalizeProjectSessionPath(path || "").toLowerCase();
        return !!normalized && normalized === target;
    };
    const rows = tasks || [];
    const owns = (item: { tags?: readonly string[] | null }) => !isExplicitTaskCopy(item.tags);
    // The task's own path wins. A workflow path can be shared with another row.
    const row = rows.find(item => owns(item) && samePath(item?.project_path))
        || rows.find(item => owns(item) && samePath(item?.active_workflow?.project_path));
    if (!row) return "";
    return expertIDFromTaskTags(row.tags);
}

/** Composer badge for the open tab. Task tags fill an expert the tab has not stored. */
export function composerExpertForOpenTab(
    tab: { type?: string; expertId?: string; title?: string; expertName?: string; expertIcon?: string; projectPath?: string } | null | undefined,
    tasks?: ReadonlyArray<{ project_path?: string; tags?: readonly string[] | null }> | null,
    catalog?: ReadonlyArray<{ id?: string; name?: string; icon?: string }> | null,
): { name: string; icon?: string } | null {
    const expertId = composerExpertIdForTab(tab, tasks);
    if (!tab || !expertId) return null;
    return composerExpertFromTab(expertId === tab.expertId ? tab : { ...tab, expertId }, catalog);
}

/** Later turns on a task started from an expert keep that persona. */
export function projectSendExpertId(
    existing: unknown,
    resolvedTab: { type?: string; expertId?: string; title?: string; projectPath?: string } | null | undefined,
    liveTab: { type?: string; expertId?: string; title?: string; projectPath?: string } | null | undefined,
    tasks?: ReadonlyArray<{ project_path?: string; tags?: readonly string[] | null }> | null,
): string {
    const stamped = typeof existing === "string" ? existing.trim() : "";
    if (stamped) return stamped;
    // A send already aimed at a project tab must not borrow the visible tab's
    // expert when that tab is a different task.
    if (resolvedTab?.type === "project") return composerExpertIdForTab(resolvedTab, tasks);
    if (liveTab?.type === "project") return composerExpertIdForTab(liveTab, tasks);
    return "";
}

function composerExpertBadge(
    expert: { name?: string; icon?: string } | null | undefined,
    lang: string | undefined,
) {
    const name = String(expert?.name || "").trim();
    if (!name) return null;
    const icon = String(expert?.icon || "").trim() || DEFAULT_EXPERT_ICON;
    const key = chromeText(lang, "Expert", "专家", "專家");
    const label = chromeText(lang, `Expert: ${name}`, `专家：${name}`, `專家：${name}`);
    // Same chip language as the new-task bar: a muted key, then the value.
    // There the workflow value is 自动判断; here the value is the persona icon and name.
    return (
        <span
            data-testid="composer-expert-badge"
            className="swdc-expert"
            role="group"
            title={name}
            aria-label={label}
        >
            <span className="swdc-expert-key" aria-hidden="true">{key}</span>
            <span className="swdc-expert-icon" aria-hidden="true">{icon}</span>
            <span className="swdc-expert-name" aria-hidden="true">{name}</span>
        </span>
    );
}

export const SessionWorkingDirChip = memo(function SessionWorkingDirChip({ tabId, sessionReadyRevision = 0, theme: t, lang, onWorkingDirChange, onWorkingDirResolved, onSwitchError, onOpenCloudFiles, remoteHost, remoteWorkDir, remotePort, expert }: SessionWorkingDirChipProps) {
    const [dirState, setDirState] = useState<DirState | null>(null);
    const cloudWorkspaceId = isCloudWorkspacePath(dirState?.path) ? cloudWorkspaceIdFromPath(dirState?.path) : "";
    const cloudName = useCloudWorkspaceDisplayName(cloudWorkspaceId);
    const [menuOpen, setMenuOpenState] = useState(false);
    const [menuPosition, setMenuPosition] = useState<{ left: number; top: number; openUp: boolean; maxHeight: number } | null>(null);
    const [selectingDirectory, setSelectingDirectory] = useState(false);
    const mountedRef = useRef(true);
    const rootRef = useRef<HTMLDivElement>(null);
    const chipRef = useRef<HTMLButtonElement>(null);
    const menuRef = useRef<HTMLDivElement>(null);
    const refreshGenerationRef = useRef(0);
    const onWorkingDirResolvedRef = useRef(onWorkingDirResolved);
    onWorkingDirResolvedRef.current = onWorkingDirResolved;
    // State updates are asynchronous, so use a ref as the immediate guard
    // against a rapid double-click opening two native directory pickers.
    const directorySelectionInFlightRef = useRef(false);

    // The menu is portaled to document.body so composer toolbars with
    // overflow:hidden cannot clip it; position it from the chip's rect and
    // open toward whichever viewport side has more room.
    const updateMenuPosition = useCallback(() => {
        const chip = chipRef.current;
        if (!chip || typeof window === "undefined") return;
        const rect = chip.getBoundingClientRect();
        const viewportPadding = 8;
        const menuGap = 6;
        const spaceAbove = Math.max(0, rect.top - menuGap - viewportPadding);
        const spaceBelow = Math.max(0, window.innerHeight - rect.bottom - menuGap - viewportPadding);
        // Pick the roomier side, then cap the menu height so it can never
        // disappear beyond either viewport edge.
        const openUp = spaceAbove >= spaceBelow;
        const left = Math.min(
            Math.max(viewportPadding, rect.left),
            Math.max(viewportPadding, window.innerWidth - MENU_WIDTH - viewportPadding),
        );
        const top = openUp ? rect.top - menuGap : rect.bottom + menuGap;
        const maxHeight = Math.min(MENU_MAX_HEIGHT, openUp ? spaceAbove : spaceBelow);
        setMenuPosition((prev) => {
            if (
                prev
                && Math.abs(prev.left - left) < 0.5
                && Math.abs(prev.top - top) < 0.5
                && prev.openUp === openUp
                && Math.abs(prev.maxHeight - maxHeight) < 0.5
            ) {
                return prev;
            }
            return { left, top, openUp, maxHeight };
        });
    }, []);

    const setMenuOpen = useCallback((next: boolean) => {
        if (next) updateMenuPosition();
        setMenuOpenState(next);
    }, [updateMenuPosition]);

    useEffect(() => {
        mountedRef.current = true;
        return () => { mountedRef.current = false; };
    }, []);

    // Fetch working directory whenever tab changes.
    useEffect(() => {
        let cancelled = false;
        const refresh = () => {
            const generation = ++refreshGenerationRef.current;
            return readTabWorkingDir(tabId).then((result) => {
                if (cancelled || !mountedRef.current || generation !== refreshGenerationRef.current || !result) return;
                setDirState(result);
                onWorkingDirResolvedRef.current?.(result.path, tabId);
            }).catch(() => {});
        };
        setDirState(null); // Clear stale value during tab switch.
        setMenuOpen(false);
        refresh();
        return () => {
            cancelled = true;
        };
    }, [tabId, sessionReadyRevision, setMenuOpen]);

    // Close the menu on outside click or Escape (Escape returns focus to the chip).
    useEffect(() => {
        if (!menuOpen) return;
        const onPointerDown = (event: MouseEvent) => {
            const target = event.target as Node;
            if (rootRef.current?.contains(target) || menuRef.current?.contains(target)) return;
            setMenuOpen(false);
        };
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                setMenuOpen(false);
                chipRef.current?.focus();
            }
        };
        const handleReposition = () => updateMenuPosition();
        document.addEventListener("mousedown", onPointerDown);
        document.addEventListener("keydown", onKeyDown);
        window.addEventListener("resize", handleReposition);
        window.addEventListener("scroll", handleReposition, true);
        return () => {
            document.removeEventListener("mousedown", onPointerDown);
            document.removeEventListener("keydown", onKeyDown);
            window.removeEventListener("resize", handleReposition);
            window.removeEventListener("scroll", handleReposition, true);
        };
    }, [menuOpen, setMenuOpen, updateMenuPosition]);

    // Move focus into the menu on open so arrow-key navigation works immediately.
    useEffect(() => {
        if (!menuOpen) return;
        menuRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]:not(:disabled)')?.focus();
    }, [menuOpen]);

    const handleMenuKeyDown = useCallback((event: ReactKeyboardEvent) => {
        const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') || []).filter((item) => !item.disabled);
        if (!items.length) return;
        const index = items.indexOf(event.target as HTMLButtonElement);
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            const step = event.key === "ArrowDown" ? 1 : items.length - 1;
            items[(Math.max(index, 0) + step) % items.length]?.focus();
        } else if (event.key === "Home") {
            event.preventDefault();
            items[0]?.focus();
        } else if (event.key === "End") {
            event.preventDefault();
            items.at(-1)?.focus();
        }
    }, []);

    const handleOpenDir = useCallback(() => {
        setMenuOpen(false);
        if (isCloudWorkspacePath(dirState?.path)) {
            onOpenCloudFiles?.();
            return;
        }
        if (dirState?.path) {
            OpenProjectDirectory(dirState.path).catch(() => {});
        }
    }, [dirState?.path, onOpenCloudFiles]);

    const handleSwitchDir = useCallback(async () => {
        if (directorySelectionInFlightRef.current) return;
        directorySelectionInFlightRef.current = true;
        setSelectingDirectory(true);
        try {
            // Use the existing backend directory picker dialog.
            const selected = await SelectWorkingDir();
            if (!selected || !mountedRef.current) return;
            await SetTabWorkingDir(tabId, selected);
            // Backend may rewrite a coding identity/sandbox pick to the live
            // work root. Read back the path the tab actually bound.
            const resolved = await readTabWorkingDir(tabId).catch(() => null);
            if (!mountedRef.current) return;
            const path = resolved?.path || selected;
            setDirState({ path, isDefault: resolved?.isDefault ?? false });
            onWorkingDirChange?.(path);
            // Keep listeners (e.g. the execution header meta row) in sync with
            // the new directory right away instead of waiting for a remount.
            onWorkingDirResolved?.(path, tabId);
        } catch (e) {
            console.error("[SessionWorkingDirChip] switch dir failed:", e);
            // A failed SetTabWorkingDir leaves the backend on the old directory.
            // Surface that (console-only errors made a rejected switch look like
            // "the switch did not take"), then read the directory back so chip
            // and header reflect where the session actually is.
            onSwitchError?.(switchDirFailureMessage(lang, e));
            const current = await readTabWorkingDir(tabId).catch(() => null);
            if (!mountedRef.current || !current) return;
            setDirState(current);
            onWorkingDirResolved?.(current.path, tabId);
        } finally {
            directorySelectionInFlightRef.current = false;
            if (mountedRef.current) setSelectingDirectory(false);
            setMenuOpen(false);
        }
    }, [tabId, lang, onSwitchError, onWorkingDirChange, onWorkingDirResolved]);

    // Tooltip, aria, and copy share one location. Cloud must stay the workspace
    // name: the cache directory is not a location the user is shown.
    const isCloud = isCloudWorkspacePath(dirState?.path);
    const remote = { host: remoteHost, workDir: remoteWorkDir };
    const isRemote = !isCloud && !!(String(remoteHost || "").trim() || String(remoteWorkDir || "").trim());
    const kindLabel = dirState
        ? composerWorkspaceKindLabel(dirState.path, lang, isRemote ? remote : null)
        : "";
    const detailLabel = !dirState
        ? ""
        : isCloud
            ? (cloudName || kindLabel)
            : isRemote
                ? (remoteWorkspaceLocationLabel(remoteHost, remoteWorkDir, remotePort) || kindLabel)
                : dirState.path;

    const handleCopyPath = useCallback(() => {
        setMenuOpen(false);
        const text = detailLabel.trim();
        if (text && typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
            navigator.clipboard.writeText(text).catch(() => {});
        }
    }, [detailLabel]);

    const expertBadge = composerExpertBadge(expert, lang);
    if (!dirState) {
        // Show a fixed-height placeholder to prevent layout shift during tab switch.
        return (
            <div data-testid="session-context-bar" className="swdc-bar">
                <div className="swdc-placeholder">
                    <span className="swdc-placeholder-icon"><IconFolder size={13} color="currentColor" /></span>
                </div>
                {expertBadge}
            </div>
        );
    }

    const isDefault = dirState.isDefault;

    const menuItemStyle: CSSProperties = {
        display: "flex", alignItems: "center", gap: 6, width: "100%",
        padding: "5px 8px", border: "none", borderRadius: 4, background: "transparent",
        color: t.text, fontSize: 12, textAlign: "left", cursor: "pointer",
        whiteSpace: "nowrap",
    };
    const openDirLabel = isCloud
        ? ((chromeText(lang, "Open cloud workspace files", "打开云端工作区文件")))
        : ((chromeText(lang, "Open containing folder", "打开所在目录")));
    const copyLabel = isCloud
        ? chromeText(lang, "Copy workspace name", "复制工作区名称", "複製工作區名稱")
        : ((chromeText(lang, "Copy path", "复制路径")));
    const copyAriaLabel = isCloud
        ? copyLabel
        : ((chromeText(lang, "Copy working directory path", "复制工作目录路径")));

    return (
        <div
            data-testid="session-context-bar"
            className="swdc-bar"
        >
            <div ref={rootRef} className="swdc-root">
                <button
                    type="button"
                    ref={chipRef}
                    data-testid="working-dir-chip"
                    className="mc-working-dir-chip"
                    aria-haspopup="menu"
                    aria-expanded={menuOpen}
                    aria-label={((chromeText(lang, "Session working directory: ", "会话工作目录："))) + (detailLabel && detailLabel !== kindLabel ? `${kindLabel} · ${detailLabel}` : kindLabel)}
                    title={detailLabel}
                    onClick={() => setMenuOpen(!menuOpen)}
                    onKeyDown={(event) => { if (event.key === "ArrowDown" || event.key === "ArrowUp") { event.preventDefault(); setMenuOpen(true); } }}
                    style={{
                        display: "inline-flex", alignItems: "center", gap: 5,
                        maxWidth: "100%", height: 28, padding: "0 8px",
                        border: `1px solid ${t.fieldBorder}`, borderRadius: 4,
                        background: menuOpen ? `color-mix(in srgb, ${t.btnColor} 10%, ${t.fieldBg})` : t.fieldBg,
                        color: menuOpen ? t.btnColor : t.textMuted,
                        cursor: "pointer", fontSize: 11, lineHeight: 1.4,
                        transition: "background 150ms ease, border-color 150ms ease",
                        boxSizing: "border-box",
                    }}
                >
                    <span className="swdc-chip-icon">
                        {isDefault ? <IconFolder size={12} /> : <IconFolderOpen size={12} />}
                    </span>
                    <span className="swdc-chip-path">
                        {kindLabel}
                    </span>
                </button>
                {menuOpen && menuPosition && typeof document !== "undefined" && createPortal(
                    <div
                        ref={menuRef}
                        role="menu"
                        data-testid="working-dir-menu"
                        onKeyDown={handleMenuKeyDown}
                        style={{
                            position: "fixed", left: menuPosition.left, top: menuPosition.top,
                            transform: menuPosition.openUp ? "translateY(-100%)" : undefined,
                            zIndex: Z.panelTop,
                            background: t.bg, border: `1px solid ${t.fieldBorder}`,
                            borderRadius: 6, boxShadow: "0 4px 8px rgba(15, 23, 42, 0.14)",
                            padding: 4, minWidth: MENU_WIDTH,
                            maxHeight: menuPosition.maxHeight, overflowY: "auto",
                        }}
                    >
                        <button
                            type="button"
                            role="menuitem"
                            className="mc-dir-chip-menu-item"
                            onClick={handleOpenDir}
                            aria-label={openDirLabel}
                            style={menuItemStyle}
                        >
                            {openDirLabel}
                        </button>
                        {!isCloud && !isRemote && (
                            <button
                                type="button"
                                role="menuitem"
                                className="mc-dir-chip-menu-item"
                                onClick={handleSwitchDir}
                                disabled={selectingDirectory}
                                aria-label={(chromeText(lang, "Choose a different working directory", "选择其他工作目录"))}
                                style={{ ...menuItemStyle, cursor: selectingDirectory ? "progress" : "pointer", opacity: selectingDirectory ? 0.6 : 1 }}
                            >
                                {selectingDirectory ? ((chromeText(lang, "Choosing…", "选择中…"))) : ((chromeText(lang, "Switch directory…", "切换目录…")))}
                            </button>
                        )}
                        <button
                            type="button"
                            role="menuitem"
                            className="mc-dir-chip-menu-item"
                            onClick={handleCopyPath}
                            aria-label={copyAriaLabel}
                            style={menuItemStyle}
                        >
                            {copyLabel}
                        </button>
                    </div>,
                    document.body,
                )}
            </div>
            {expertBadge}
        </div>
    );
});

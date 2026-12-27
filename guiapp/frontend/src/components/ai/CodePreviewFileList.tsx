import { useEffect, useMemo, useState } from "react";
import { Z } from "../ui/zIndex";
import { codeFileLineDeltaHasChange, computeCodeFileLineDelta, getDisplayFilePaths, type CodeFile } from "./useCodePreviewState";
import { formatCodeLanguageLabel } from "./codePreviewFindHelpers";
import { extractFileName, getOpTypeIndicator, type CodePreviewTheme } from "./FileTabBar";
import { tailText } from "../../i18n/mnTail"

/** Rows listed before the "show more" expansion. */
const FILE_LIST_PAGE_SIZE = 5;

/**
 * `NEW +12` / `MOD +4 -1` marker: the list doubles as a change overview so the
 * user can spot which artifacts the agent actually touched.
 */
function FileChangeBadge({ file, theme }: { file: CodeFile | undefined; theme: CodePreviewTheme }) {
    if (!file || file.opType === 'read') return null;
    const delta = computeCodeFileLineDelta(file);
    if (!codeFileLineDeltaHasChange(delta)) return null;
    const isNew = file.opType === 'create' || file.original === undefined;
    return (
        <span
            data-testid="code-preview-file-list-change"
            data-change-kind={isNew ? 'add' : 'modify'}
            style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 4,
                marginLeft: 'auto',
                flexShrink: 0,
                fontSize: 10,
                fontWeight: 700,
                fontVariantNumeric: 'tabular-nums',
            }}
        >
            <span
                style={{
                    padding: '0 4px',
                    borderRadius: 3,
                    border: `1px solid ${isNew ? theme.diffAddText : theme.textMuted}`,
                    color: isNew ? theme.diffAddText : theme.textMuted,
                    lineHeight: '15px',
                }}
            >
                {isNew ? 'NEW' : getOpTypeIndicator(file.opType)}
            </span>
            <span style={{ color: theme.diffAddText }}>+{delta.added}</span>
            {delta.removed > 0 && <span style={{ color: theme.diffDeleteText }}>-{delta.removed}</span>}
        </span>
    );
}

export interface CodePreviewFileListButtonProps {
    files: Map<string, CodeFile>;
    pinnedPaths: string[];
    activeFilePath: string;
    theme: CodePreviewTheme;
    lang: string;
    /** Selects a file and switches the preview off the workspace tab. */
    onSelectFile: (filePath: string) => void;
}

function FileListToggleIcon() {
    return (
        <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M2.5 4h11M2.5 8h11M2.5 12h7.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
        </svg>
    );
}

function PinPanelIcon({ pinned }: { pinned: boolean }) {
    return (
        <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path
                d="M9.8 2.2 13.8 6.2l-1.4 1.4-1.1-.4-2.5 2.5.4 1.8-1.1 1.1-2.4-2.4-2.8 2.8-.7-.7 2.8-2.8-2.4-2.4 1.1-1.1 1.8.4 2.5-2.5-.4-1.1 1.4-1.4Z"
                fill={pinned ? "currentColor" : "none"}
                stroke="currentColor"
                strokeWidth="1.25"
                strokeLinejoin="round"
            />
        </svg>
    );
}

/**
 * Leftmost header button opening the preview file list: every file in the
 * preview, active one highlighted, paginated behind "show more". The pin keeps
 * the panel open across file selections and outside clicks.
 */
export function CodePreviewFileListButton({ files, pinnedPaths, activeFilePath, theme, lang, onSelectFile }: CodePreviewFileListButtonProps) {
    const [open, setOpen] = useState(false);
    const [pinned, setPinned] = useState(false);
    const [showAll, setShowAll] = useState(false);
    const paths = useMemo(() => getDisplayFilePaths(files, pinnedPaths), [files, pinnedPaths]);
    // Overview totals: how many lines the session added / removed in total.
    const totals = useMemo(() => {
        let added = 0;
        let removed = 0;
        for (const filePath of paths) {
            const file = files.get(filePath);
            if (!file || file.opType === 'read') continue;
            const delta = computeCodeFileLineDelta(file);
            added += delta.added;
            removed += delta.removed;
        }
        return { added, removed };
    }, [files, paths]);

    useEffect(() => {
        if (!open) return;
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.stopPropagation();
                setOpen(false);
            }
        };
        document.addEventListener("keydown", onKey, true);
        return () => document.removeEventListener("keydown", onKey, true);
    }, [open]);

    if (paths.length === 0) return null;

    const visiblePaths = showAll ? paths : paths.slice(0, FILE_LIST_PAGE_SIZE);
    const hiddenCount = paths.length - visiblePaths.length;
    const close = () => {
        setOpen(false);
        setShowAll(false);
    };
    const select = (filePath: string) => {
        onSelectFile(filePath);
        if (!pinned) close();
    };

    const listLabel = tailText(lang, "File list", "文件列表");
    const pinLabel = pinned ? tailText(lang, "Unpin panel", "取消固定面板") : tailText(lang, "Pin panel", "固定面板");

    return (
        <span className="cpfl-anchor" data-preview-no-maximize="true">
            <button
                type="button"
                className="cpp-icon-btn"
                data-testid="code-preview-file-list-toggle"
                data-active={open ? "true" : "false"}
                aria-expanded={open}
                aria-label={listLabel}
                title={listLabel}
                onClick={() => (open ? close() : setOpen(true))}
                style={{
                    width: 28,
                    height: 28,
                    alignSelf: "center",
                    display: "inline-flex",
                    alignItems: "center",
                    justifyContent: "center",
                    border: "none",
                    borderRadius: 7,
                    background: open ? theme.tabActiveBg : undefined,
                    color: open ? theme.tabActiveText : theme.textMuted,
                    boxShadow: open ? "0 1px 2px rgba(15, 23, 42, 0.08)" : undefined,
                    cursor: "pointer",
                    lineHeight: 1,
                    padding: 0,
                    flexShrink: 0,
                    transition: "background 120ms ease, color 120ms ease",
                }}
            >
                <FileListToggleIcon />
            </button>
            {open && (
                <>
                    {!pinned && (
                        <div
                            data-testid="code-preview-file-list-backdrop"
                            className="cpfl-backdrop"
                            onClick={close}
                        />
                    )}
                    <div
                        data-testid="code-preview-file-list-panel"
                        role="menu"
                        aria-label={listLabel}
                        style={{
                            position: "absolute",
                            top: "100%",
                            left: 0,
                            marginTop: 6,
                            zIndex: Z.overlay,
                            width: 292,
                            maxHeight: "60vh",
                            display: "flex",
                            flexDirection: "column",
                            background: theme.bg,
                            border: `1px solid ${theme.border}`,
                            borderRadius: 10,
                            boxShadow: "0 12px 32px -6px rgba(15, 23, 42, 0.16), 0 2px 6px rgba(15, 23, 42, 0.06)",
                            overflow: "hidden",
                            fontFamily: "inherit",
                            ["--cpfl-hover-bg" as string]: theme.tabHoverBg,
                        }}
                    >
                        <div className="cpfl-head">
                            <span style={{ fontSize: 12.5, fontWeight: 600, color: theme.text, letterSpacing: "0.01em" }}>{tailText(lang, "Overview", "概览")}</span>
                            <button
                                type="button"
                                className="cpp-icon-btn"
                                data-testid="code-preview-file-list-pin"
                                data-active={pinned ? "true" : "false"}
                                onClick={() => setPinned(v => !v)}
                                title={pinLabel}
                                aria-label={pinLabel}
                                aria-pressed={pinned}
                                style={{
                                    width: 24,
                                    height: 24,
                                    display: "inline-flex",
                                    alignItems: "center",
                                    justifyContent: "center",
                                    border: "none",
                                    borderRadius: 6,
                                    background: pinned ? theme.tabHoverBg : undefined,
                                    color: pinned ? theme.tabActiveText : theme.textMuted,
                                    cursor: "pointer",
                                    padding: 0,
                                    transition: "background 120ms ease, color 120ms ease",
                                }}
                            >
                                <PinPanelIcon pinned={pinned} />
                            </button>
                        </div>
                        <div
                            data-testid="code-preview-file-list-totals"
                            style={{
                                display: "flex",
                                alignItems: "center",
                                gap: 8,
                                padding: "2px 14px 8px",
                                fontSize: 11,
                                fontWeight: 500,
                                color: theme.textMuted,
                                borderBottom: `1px solid ${theme.border}`,
                                marginBottom: 4,
                            }}
                        >
                            <span>{tailText(lang, `Artifacts (${paths.length})`, `产物 (${paths.length})`)}</span>
                            {(totals.added > 0 || totals.removed > 0) && (
                                <span style={{ marginLeft: "auto", fontWeight: 600, fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace", fontVariantNumeric: "tabular-nums" }}>
                                    {totals.added > 0 && <span style={{ color: theme.diffAddText }}>+{totals.added}</span>}
                                    {totals.added > 0 && totals.removed > 0 ? ' ' : null}
                                    {totals.removed > 0 && <span style={{ color: theme.diffDeleteText }}>-{totals.removed}</span>}
                                </span>
                            )}
                        </div>
                        <div className="cpfl-list">
                            {visiblePaths.map(filePath => {
                                const file = files.get(filePath);
                                const active = filePath === activeFilePath;
                                return (
                                    <button
                                        key={filePath}
                                        type="button"
                                        role="menuitem"
                                        className="cpfl-item"
                                        data-testid="code-preview-file-list-item"
                                        data-file-path={filePath}
                                        data-active={active ? "true" : "false"}
                                        onClick={() => select(filePath)}
                                        title={file?.absPath || filePath}
                                        style={{
                                            display: "flex",
                                            alignItems: "center",
                                            gap: 8,
                                            width: "100%",
                                            border: "none",
                                            borderRadius: 7,
                                            padding: "6px 8px",
                                            background: active ? theme.tabHoverBg : undefined,
                                            color: active ? theme.tabActiveText : theme.text,
                                            fontWeight: active ? 600 : 400,
                                            cursor: "pointer",
                                            fontSize: 12,
                                            fontFamily: "inherit",
                                            textAlign: "left",
                                            transition: "background 120ms ease",
                                        }}
                                    >
                                        <span style={{
                                            flexShrink: 0,
                                            padding: "0 5px",
                                            borderRadius: 4,
                                            background: theme.tabBg,
                                            border: `1px solid ${theme.border}`,
                                            color: theme.textMuted,
                                            fontSize: 9,
                                            fontWeight: 600,
                                            lineHeight: "16px",
                                            letterSpacing: "0.02em",
                                            fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
                                        }}>
                                            {formatCodeLanguageLabel(file?.language) || "FILE"}
                                        </span>
                                        <span className="cpfl-name">
                                            {extractFileName(filePath)}
                                        </span>
                                        <FileChangeBadge file={file} theme={theme} />
                                    </button>
                                );
                            })}
                            {hiddenCount > 0 && (
                                <button
                                    type="button"
                                    className="cpfl-item"
                                    data-testid="code-preview-file-list-more"
                                    onClick={() => setShowAll(true)}
                                    style={{
                                        display: "block",
                                        width: "100%",
                                        border: "none",
                                        borderRadius: 7,
                                        padding: "6px 8px",
                                        color: theme.textMuted,
                                        cursor: "pointer",
                                        fontSize: 12,
                                        fontFamily: "inherit",
                                        textAlign: "left",
                                        transition: "background 120ms ease",
                                    }}
                                >
                                    {tailText(lang, `Show more (${hiddenCount})`, `展开更多（${hiddenCount}）`)}
                                </button>
                            )}
                        </div>
                    </div>
                </>
            )}
        </span>
    );
}

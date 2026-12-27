/**
 * FileTabBar — file name tab bar displayed at the top of the Code Preview Panel.
 *
 * Renders one tab per file in the files map. Each tab shows:
 *   - File name only as label (extracted from full path)
 *   - Full file path as tooltip (title attribute)
 *   - Compact change badge: `+12 -3`, or MOD / NEW / READ when no line delta
 *   - Active tab highlighted with distinct theme colors
 *   - Close (×) button when onCloseFile is provided
 *
 * When tabs overflow the available width, shows only as many as fit (active
 * file always kept visible) and puts the rest behind a sticky +N / ⋯ control
 * (VS Code-style open editors). Capacity = width estimate + one-pass child
 * measurement so long labels collapse without multi-frame shrink cascades.
 */
import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Z } from "../ui/zIndex";
import {
    codeFileLineDeltaHasChange,
    computeCodeFileLineDelta,
    formatCodeFileLineDelta,
    getDisplayFilePaths,
    getMruCycleOrder,
    isCodeFileDirty,
    type CodeFile,
} from './useCodePreviewState';
import { ShowItemInFolder, OpenSystemUrl } from '../../../wailsjs/go/main/App';
import { chromeText } from '../../i18n/chromeText';


// ── Theme Interface ──

/**
 * CodePreviewTheme — theme colors for the code preview panel.
 * Will be consolidated in Task 9; defined here as the canonical source.
 */
export interface CodePreviewTheme {
    bg: string;
    text: string;
    textMuted: string;
    border: string;
    lineNumBg: string;
    lineNumText: string;
    tabBg: string;
    tabActiveBg: string;
    tabActiveText: string;
    tabHoverBg: string;
    diffAddBg: string;
    diffAddText: string;
    diffDeleteBg: string;
    diffDeleteText: string;
    // Syntax highlighting colors
    syntaxKeyword: string;
    syntaxString: string;
    syntaxComment: string;
    syntaxNumber: string;
    syntaxFunction: string;
    syntaxType: string;
    syntaxOperator: string;
}

// ── Pure Helper Functions (exported for testing) ──

/**
 * Extract the file name from a file path.
 *
 * Handles both Unix (/) and Windows (\) separators.
 * For paths with no separator, returns the entire string.
 *
 * @param filePath - Full file path string
 * @returns The last path segment (file name)
 */
export function extractFileName(filePath: string): string {
    const lastSlash = Math.max(filePath.lastIndexOf('/'), filePath.lastIndexOf('\\'));
    if (lastSlash === -1) {
        return filePath;
    }
    return filePath.substring(lastSlash + 1);
}

/**
 * Get the visual indicator for a file's operation type.
 *
 * @param opType - 'modify', 'create', or 'read'
 * @returns Compact label for modify, create, or read.
 */
export function getOpTypeIndicator(opType: 'create' | 'modify' | 'read'): string {
    if (opType === 'modify') return 'MOD';
    if (opType === 'read') return 'READ';
    return 'NEW';
}

/** Compact `+12 -3` marks for a preview file (omits zero side to avoid `-0` noise). */
export function CodeFileDiffStat({
    file,
    theme,
    testId,
}: {
    file: Pick<CodeFile, 'opType' | 'content' | 'original'>;
    theme: Pick<CodePreviewTheme, 'diffAddText' | 'diffDeleteText'>;
    testId?: string;
}) {
    const delta = computeCodeFileLineDelta(file);
    if (!codeFileLineDeltaHasChange(delta)) return null;
    return (
        <span
            data-testid={testId || 'code-file-diff-stat'}
            className="ftb-diff-stat"
        >
            {delta.added > 0 && <span style={{ color: theme.diffAddText }}>+{delta.added}</span>}
            {delta.removed > 0 && <span style={{ color: theme.diffDeleteText }}>-{delta.removed}</span>}
        </span>
    );
}

function getTabDisplayName(filePath: string, file: CodeFile): string {
    if ((file.subagentCatalog || file.subagentOutput) && file.fileName) {
        return file.fileName;
    }
    return extractFileName(filePath);
}

function FileOpOrDiffBadge({
    file,
    theme,
    testId,
}: {
    file: CodeFile;
    theme: CodePreviewTheme;
    testId?: string;
}) {
    if (file.subagentCatalog || file.subagentOutput) {
        return null;
    }
    if (codeFileLineDeltaHasChange(computeCodeFileLineDelta(file))) {
        return <CodeFileDiffStat file={file} theme={theme} testId={testId} />;
    }
    return (
        <span
            style={{
                minWidth: 24,
                padding: '0 4px',
                borderRadius: 3,
                border: `1px solid ${theme.border}`,
                color: theme.textMuted,
                fontSize: 10,
                fontWeight: 700,
                lineHeight: '16px',
                textAlign: 'center',
                flexShrink: 0,
            }}
        >
            {getOpTypeIndicator(file.opType)}
        </span>
    );
}

/**
 * Compute which file paths should be visible in the tab bar.
 * Rules:
 * - Active file is always visible when present.
 * - Pinned files are preferred next (when they fit).
 * - Remaining slots filled in original list order.
 * - Result preserves relative order of the input list.
 */
export function computeVisibleFilePaths(
    filePaths: string[],
    activeFilePath: string,
    maxVisible: number,
    pinnedPaths: string[] = [],
): string[] {
    if (maxVisible <= 0) return [];
    if (maxVisible >= filePaths.length) return filePaths.slice();

    const openSet = new Set(filePaths);
    const used = new Set<string>();
    const preferred: string[] = [];

    if (activeFilePath && openSet.has(activeFilePath)) {
        preferred.push(activeFilePath);
        used.add(activeFilePath);
    }

    for (const path of pinnedPaths) {
        if (preferred.length >= maxVisible) break;
        if (openSet.has(path) && !used.has(path)) {
            preferred.push(path);
            used.add(path);
        }
    }

    for (const path of filePaths) {
        if (preferred.length >= maxVisible) break;
        if (!used.has(path)) {
            preferred.push(path);
            used.add(path);
        }
    }

    // Preserve original order among the selected paths.
    return filePaths.filter((path) => used.has(path));
}

/**
 * Cycle the active file path by delta (e.g. Ctrl+Tab / Ctrl+Shift+Tab, Arrow keys).
 * Wraps around. Returns null when there are no files.
 */
export function cycleFilePath(
    filePaths: string[],
    activeFilePath: string,
    delta: number,
): string | null {
    if (filePaths.length === 0) return null;
    if (filePaths.length === 1) return filePaths[0];
    const current = filePaths.indexOf(activeFilePath);
    const start = current >= 0 ? current : 0;
    const step = delta >= 0 ? 1 : -1;
    // Support multi-step deltas while wrapping.
    const steps = Math.abs(Math.trunc(delta)) || 1;
    let next = start;
    for (let i = 0; i < steps; i++) {
        next = (next + step + filePaths.length) % filePaths.length;
    }
    return filePaths[next];
}

/**
 * Filter open editor paths by a Quick-Open style query.
 * Matches case-insensitively against file name and full path.
 * Empty query returns all paths (order preserved).
 */
export function filterOpenFilePaths(filePaths: string[], query: string, files?: Map<string, CodeFile>): string[] {
    const q = query.trim().toLowerCase();
    if (!q) return filePaths.slice();
    return filePaths.filter((path) => {
        const file = files?.get(path);
        const displayName = file ? getTabDisplayName(path, file).toLowerCase() : extractFileName(path).toLowerCase();
        const full = path.toLowerCase().replace(/\\/g, '/');
        return displayName.includes(q) || full.includes(q);
    });
}

/**
 * Compute the destination index when dragging `fromPath` onto `overPath`.
 * Placement is before/after based on the drag side; result is the final index
 * in the list AFTER removing fromPath.
 */
export function computeDropIndex(
    filePaths: string[],
    fromPath: string,
    overPath: string,
    placeAfter: boolean,
): number {
    const fromIndex = filePaths.indexOf(fromPath);
    const overIndex = filePaths.indexOf(overPath);
    if (fromIndex < 0 || overIndex < 0 || fromPath === overPath) {
        return fromIndex;
    }
    // Index in the list with fromPath removed.
    let target = overIndex;
    if (fromIndex < overIndex) {
        target = overIndex - 1;
    }
    if (placeAfter) {
        target += 1;
    }
    return Math.max(0, Math.min(filePaths.length - 1, target));
}

/**
 * Pointer-drag start threshold for tab reordering: a plain click must not drag.
 */
const TAB_DRAG_THRESHOLD_PX = 6;

/**
 * Estimated width per file tab when deciding how many fit.
 * Tabs use maxWidth 180 + badge/close chrome; 150 is a conservative
 * middle ground so we collapse into the overflow control before clipping.
 */
export const MIN_TAB_WIDTH = 150;

/**
 * Fixed width for the sticky open-editors control. Keeping this constant
 * prevents "+N" vs "⋯" label changes from reflowing the tab strip.
 */
export const OVERFLOW_CONTROL_WIDTH = 48;

/**
 * How many file tabs fit in `availableWidth` (pixels of the clipped tab strip).
 * Returns at least 1 when there is any file; never exceeds `fileCount`.
 * Invalid / zero widths return null so callers can keep prior capacity.
 */
export function computeMaxVisibleTabs(
    availableWidth: number,
    fileCount: number,
    minTabWidth: number = MIN_TAB_WIDTH,
): number | null {
    if (fileCount <= 0) return 0;
    if (!(availableWidth > 0) || !(minTabWidth > 0)) return null;
    const maxTabs = Math.max(1, Math.floor(availableWidth / minTabWidth));
    return maxTabs >= fileCount ? fileCount : maxTabs;
}

/**
 * How many leading tabs fit in `clientWidth` given each tab's measured width.
 * The first tab is always kept (even if wider than the strip — it will clip),
 * matching VS Code's "active tab stays visible" behavior.
 */
export function countFittingTabs(
    childWidths: number[],
    clientWidth: number,
    epsilon: number = 1,
): number {
    if (childWidths.length === 0) return 0;
    if (clientWidth <= 0) return 1;
    let used = 0;
    let fit = 0;
    for (const w of childWidths) {
        const width = Math.max(0, w);
        if (fit > 0 && used + width > clientWidth + epsilon) break;
        used += width;
        fit += 1;
    }
    return Math.max(1, fit);
}

/**
 * Merge a width-based capacity estimate with the currently fitted count.
 * - Width shrank / estimate lower → take estimate immediately.
 * - Estimate higher → only grow when the strip is not overflowing (room to try more)
 *   and not above `maxFitted` (last measured fit — prevents grow/shrink loops).
 * - `maxFitted == null` means "no measurement ceiling yet".
 */
export function reconcileVisibleCount(
    prev: number,
    estimate: number | null,
    fileCount: number,
    stripOverflowing: boolean,
    maxFitted: number | null = null,
): number {
    if (fileCount <= 0) return 0;
    if (estimate == null) {
        return Math.min(Math.max(1, prev), fileCount);
    }
    let next = Math.min(Math.max(0, estimate), fileCount);
    if (next <= 0) return fileCount > 0 ? 1 : 0;
    if (maxFitted != null) {
        next = Math.min(next, Math.max(1, maxFitted));
    }
    const clampedPrev = Math.min(Math.max(1, prev), fileCount);
    if (next <= clampedPrev) return next;
    // Grow only when current tabs already fit — otherwise keep fitted count.
    if (!stripOverflowing) return next;
    return clampedPrev;
}

/**
 * Target visible count for the layout second pass.
 * When overflowing, snap to measured fit; when fitting, grow toward estimate
 * without exceeding maxFitted (avoids +1/-1 oscillation with wide tabs).
 */
export function nextVisibleCountFromLayout(
    prev: number,
    fileCount: number,
    estimate: number,
    overflowing: boolean,
    measuredFit: number | null,
    maxFitted: number | null,
): { count: number; maxFitted: number | null } {
    if (fileCount <= 0) return { count: 0, maxFitted: null };
    const clampedPrev = Math.min(Math.max(1, prev), fileCount);
    const est = Math.min(Math.max(1, estimate), fileCount);

    if (overflowing && measuredFit != null) {
        const fit = Math.min(Math.max(1, measuredFit), fileCount);
        return { count: fit, maxFitted: fit };
    }

    // Fits: grow toward estimate, but never above last measured ceiling.
    let target = est;
    if (maxFitted != null) {
        target = Math.min(target, Math.max(1, maxFitted));
    }
    if (target < clampedPrev) {
        return { count: target, maxFitted };
    }
    if (target > clampedPrev && !overflowing) {
        return { count: target, maxFitted };
    }
    return { count: clampedPrev, maxFitted };
}

/** Read observed width from a ResizeObserver entry (border-box preferred). */
export function resizeObserverEntryWidth(entry: ResizeObserverEntry): number {
    const box = entry.borderBoxSize;
    // Spec: borderBoxSize is a sequence; some engines expose a single object.
    if (box) {
        const first = Array.isArray(box) ? box[0] : (box as unknown as ResizeObserverSize);
        if (first && typeof first.inlineSize === 'number' && first.inlineSize > 0) {
            return first.inlineSize;
        }
    }
    return entry.contentRect?.width ?? 0;
}

/**
 * Compact label for the sticky overflow control (fixed width).
 * Keeps "+N" short so double-digit / triple-digit counts still fit.
 */
export function formatOverflowControlLabel(overflowCount: number, hasOverflow: boolean): string {
    if (!hasOverflow) return '\u22EF'; // ⋯
    if (overflowCount > 99) return '99+';
    return `+${Math.max(0, overflowCount)}`;
}

/** Collect offsetWidths of element children (tab buttons). */
export function measureChildWidths(parent: Element): number[] {
    const widths: number[] = [];
    const children = parent.children;
    for (let i = 0; i < children.length; i++) {
        widths.push((children[i] as HTMLElement).offsetWidth);
    }
    return widths;
}

// ── Component Props ──

export interface FileTabBarProps {
    files: Map<string, CodeFile>;
    activeFilePath: string;
    /** Pinned paths — sorted left / preferred visible. */
    pinnedPaths?: string[];
    /** MRU order (most recent first) used by Ctrl+Tab. Falls back to spatial order. */
    mruOrder?: string[];
    onSelectFile: (filePath: string) => void;
    /** Close a single file tab (VS Code-style). Optional for backward compatibility. */
    onCloseFile?: (filePath: string) => void;
    /** Close all tabs except the given path. */
    onCloseOtherFiles?: (keepPath: string) => void;
    /** Close all tabs to the right of the given path. */
    onCloseFilesToTheRight?: (fromPath: string) => void;
    /** Close every open file tab. */
    onCloseAllFiles?: () => void;
    /** Drag-reorder: move fromPath to toIndex in open-file order. */
    onMoveFile?: (fromPath: string, toIndex: number) => void;
    /** Pin / unpin a file tab. */
    onTogglePinFile?: (filePath: string) => void;
    theme: CodePreviewTheme;
    lang?: string;
    /** Cloud workspace: never leak the local cache path in tooltips/menus. */
    cloudMode?: boolean;
    /**
     * When false, keep `activeFilePath` for overflow/keyboard/MRU but draw no
     * file tab as selected (the working-directory tab is the current surface).
     */
    highlightActiveFile?: boolean;
    /** Parent already owns `role="tablist"` (workspace tab + these file tabs). */
    embedded?: boolean;
    /** ArrowLeft from the first file tab — used to return to the workspace tab. */
    onArrowBeforeFirst?: () => void;
    /** ArrowRight from the last file tab — used to wrap to the workspace tab. */
    onArrowAfterLast?: () => void;
}

// ── Context Menu ──

interface ContextMenuState {
    filePath: string;
    absPath: string;
    x: number;
    y: number;
    /** True when Close Others would actually close at least one unpinned tab. */
    canCloseOthers: boolean;
    /** True when Close to the Right would close at least one unpinned tab. */
    canCloseToRight: boolean;
    /** True when Close All would close at least one unpinned tab. */
    canCloseAll: boolean;
    isPinned: boolean;
}

function FileTabContextMenu({
    menu,
    theme,
    onClose,
    onCloseFile,
    onCloseOtherFiles,
    onCloseFilesToTheRight,
    onCloseAllFiles,
    onTogglePinFile,
    lang,
    cloudMode = false,
}: {
    menu: ContextMenuState;
    theme: CodePreviewTheme;
    onClose: () => void;
    onCloseFile?: (filePath: string) => void;
    onCloseOtherFiles?: (keepPath: string) => void;
    onCloseFilesToTheRight?: (fromPath: string) => void;
    onCloseAllFiles?: () => void;
    onTogglePinFile?: (filePath: string) => void;
    lang?: string;
    cloudMode?: boolean;
}) {
    // Match CodePreviewPanel default (`lang = 'en'`) — undefined is English, not Chinese.
    const text = (en: string, zhHans: string, zhHant: string = zhHans) => chromeText(lang, en, zhHans, zhHant);
    const hasAbsPath = !cloudMode && Boolean(menu.absPath);
    const hasCloseActions = Boolean(onCloseFile || onCloseOtherFiles || onCloseFilesToTheRight || onCloseAllFiles);

    const copyToClipboard = async (text: string) => {
        if (!text) return;
        try {
            if (navigator.clipboard?.writeText) {
                await navigator.clipboard.writeText(text);
                return;
            }
        } catch {
            // fall through to legacy path
        }
        try {
            const ta = document.createElement('textarea');
            ta.value = text;
            ta.style.position = 'fixed';
            ta.style.left = '-9999px';
            document.body.appendChild(ta);
            ta.select();
            document.execCommand('copy');
            document.body.removeChild(ta);
        } catch {
            // ignore clipboard failures
        }
    };

    const handleRevealInExplorer = () => {
        if (!hasAbsPath) return;
        onClose();
        void ShowItemInFolder(menu.absPath);
    };
    const handleOpenExternal = () => {
        if (!hasAbsPath) return;
        onClose();
        void OpenSystemUrl(menu.absPath);
    };
    const handleCopyPath = () => {
        onClose();
        void copyToClipboard(cloudMode ? menu.filePath : (menu.absPath || menu.filePath));
    };
    const handleCopyRelativePath = () => {
        onClose();
        void copyToClipboard(menu.filePath);
    };
    const handleCopyFileName = () => {
        onClose();
        void copyToClipboard(extractFileName(menu.filePath));
    };
    const handleCloseTab = () => {
        onClose();
        onCloseFile?.(menu.filePath);
    };
    const handleCloseOthers = () => {
        onClose();
        onCloseOtherFiles?.(menu.filePath);
    };
    const handleCloseToRight = () => {
        onClose();
        onCloseFilesToTheRight?.(menu.filePath);
    };
    const handleCloseAll = () => {
        onClose();
        onCloseAllFiles?.();
    };
    const handleTogglePin = () => {
        onClose();
        onTogglePinFile?.(menu.filePath);
    };

    React.useEffect(() => {
        const dismiss = (e: MouseEvent) => {
            if (!(e.target as HTMLElement)?.closest?.('[data-file-tab-context-menu]')) onClose();
        };
        const dismissKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape') onClose();
        };
        document.addEventListener('mousedown', dismiss);
        document.addEventListener('keydown', dismissKey);
        return () => {
            document.removeEventListener('mousedown', dismiss);
            document.removeEventListener('keydown', dismissKey);
        };
    }, [onClose]);

    const itemStyle: React.CSSProperties = {
        display: 'block',
        width: '100%',
        padding: '6px 10px',
        border: 'none',
        borderRadius: 6,
        background: 'none',
        color: theme.text,
        fontSize: 12.5,
        textAlign: 'left',
        cursor: 'pointer',
        whiteSpace: 'nowrap',
        transition: 'background 120ms ease',
    };
    const disabledItemStyle: React.CSSProperties = {
        ...itemStyle,
        color: theme.textMuted,
        cursor: 'default',
        opacity: 0.5,
    };

    const hoverHandlers = (enabled: boolean) => ({
        onMouseEnter: (e: React.MouseEvent<HTMLButtonElement>) => {
            if (enabled) e.currentTarget.style.background = theme.tabHoverBg;
        },
        onMouseLeave: (e: React.MouseEvent<HTMLButtonElement>) => {
            e.currentTarget.style.background = 'none';
        },
    });

    return (
        <div
            data-file-tab-context-menu
            data-testid="file-tab-context-menu"
            style={{
                position: 'fixed',
                left: Math.max(8, Math.min(menu.x, window.innerWidth - 204)),
                top: Math.max(8, Math.min(menu.y, window.innerHeight - 260)),
                background: theme.bg,
                border: `1px solid ${theme.border}`,
                borderRadius: 9,
                boxShadow: '0 10px 28px -6px rgba(15, 23, 42, 0.18), 0 2px 6px rgba(15, 23, 42, 0.06)',
                zIndex: Z.topmost,
                padding: 4,
                minWidth: 188,
            }}
        >
            {hasAbsPath && (
                <>
                    <button type="button" style={itemStyle} onClick={handleRevealInExplorer} {...hoverHandlers(true)}>
                        {text('Reveal in Explorer', '在资源管理器中显示', '在檔案總管中顯示')}
                    </button>
                    <button type="button" style={itemStyle} onClick={handleOpenExternal} {...hoverHandlers(true)}>
                        {text('Open with default app', '使用默认应用打开', '使用預設應用程式開啟')}
                    </button>
                </>
            )}
            <button
                type="button"
                data-testid="file-tab-ctx-copy-path"
                style={{
                    ...itemStyle,
                    borderTop: hasAbsPath ? `1px solid ${theme.border}` : undefined,
                    marginTop: hasAbsPath ? 2 : 0,
                }}
                onClick={handleCopyPath}
                {...hoverHandlers(true)}
            >
                {text('Copy Path', '复制路径', '複製路徑')}
            </button>
            <button
                type="button"
                data-testid="file-tab-ctx-copy-relative"
                style={itemStyle}
                onClick={handleCopyRelativePath}
                {...hoverHandlers(true)}
            >
                {text('Copy Relative Path', '复制相对路径', '複製相對路徑')}
            </button>
            <button
                type="button"
                data-testid="file-tab-ctx-copy-name"
                style={itemStyle}
                onClick={handleCopyFileName}
                {...hoverHandlers(true)}
            >
                {text('Copy File Name', '复制文件名', '複製檔名')}
            </button>
            {onTogglePinFile && (
                <button
                    type="button"
                    data-testid="file-tab-ctx-pin"
                    style={{
                        ...itemStyle,
                        borderTop: `1px solid ${theme.border}`,
                        marginTop: 2,
                    }}
                    onClick={handleTogglePin}
                    {...hoverHandlers(true)}
                >
                    {menu.isPinned
                        ? text('Unpin', '取消固定')
                        : text('Pin', '固定')}
                </button>
            )}
            {hasCloseActions && (
                <>
                    {onCloseFile && (
                        <button
                            type="button"
                            data-testid="file-tab-ctx-close"
                            style={{
                                ...itemStyle,
                                borderTop: `1px solid ${theme.border}`,
                                marginTop: 2,
                            }}
                            onClick={handleCloseTab}
                            {...hoverHandlers(true)}
                        >
                            {text('Close', '关闭', '關閉')}
                        </button>
                    )}
                    {onCloseOtherFiles && (
                        <button
                            type="button"
                            data-testid="file-tab-ctx-close-others"
                            style={menu.canCloseOthers ? itemStyle : disabledItemStyle}
                            disabled={!menu.canCloseOthers}
                            onClick={menu.canCloseOthers ? handleCloseOthers : undefined}
                            {...hoverHandlers(menu.canCloseOthers)}
                        >
                            {text('Close Others', '关闭其他', '關閉其他')}
                        </button>
                    )}
                    {onCloseFilesToTheRight && (
                        <button
                            type="button"
                            data-testid="file-tab-ctx-close-right"
                            style={menu.canCloseToRight ? itemStyle : disabledItemStyle}
                            disabled={!menu.canCloseToRight}
                            onClick={menu.canCloseToRight ? handleCloseToRight : undefined}
                            {...hoverHandlers(menu.canCloseToRight)}
                        >
                            {text('Close to the Right', '关闭右侧', '關閉右側')}
                        </button>
                    )}
                    {onCloseAllFiles && (
                        <button
                            type="button"
                            data-testid="file-tab-ctx-close-all"
                            style={menu.canCloseAll ? itemStyle : disabledItemStyle}
                            disabled={!menu.canCloseAll}
                            onClick={menu.canCloseAll ? handleCloseAll : undefined}
                            {...hoverHandlers(menu.canCloseAll)}
                        >
                            {text('Close All', '全部关闭', '全部關閉')}
                        </button>
                    )}
                </>
            )}
        </div>
    );
}

// ── Single Tab ──

const FileTabButton = React.memo(function FileTabButton({
    filePath,
    file,
    isActive,
    isPinned,
    theme,
    onSelectFile,
    onCloseFile,
    onContextMenu,
    canDrag,
    dragOverSide,
    onDragStateChange,
    onDropOnTab,
    onTabPointerDown,
    cloudMode = false,
}: {
    filePath: string;
    file: CodeFile;
    isActive: boolean;
    isPinned: boolean;
    theme: CodePreviewTheme;
    onSelectFile: (filePath: string) => void;
    onCloseFile?: (filePath: string) => void;
    onContextMenu: (e: React.MouseEvent, filePath: string, absPath: string | undefined) => void;
    canDrag: boolean;
    dragOverSide: 'before' | 'after' | null;
    onDragStateChange: (overPath: string | null, placeAfter: boolean) => void;
    onDropOnTab?: (fromPath: string, overPath: string, placeAfter: boolean) => void;
    onTabPointerDown?: (filePath: string, event: React.PointerEvent<HTMLButtonElement>) => void;
    cloudMode?: boolean;
}) {
    const [hovered, setHovered] = useState(false);
    const fileName = getTabDisplayName(filePath, file);
    const dirty = isCodeFileDirty(file);
    const deltaLabel = formatCodeFileLineDelta(computeCodeFileLineDelta(file));
    const displayPath = (file.subagentCatalog || file.subagentOutput)
        ? (file.fileName || filePath)
        : (cloudMode ? filePath : (file.absPath || filePath));
    const tabTitle = deltaLabel
        ? `${displayPath}  ${deltaLabel}`
        : displayPath;

    let backgroundColor = 'transparent';
    if (isActive) {
        backgroundColor = theme.tabActiveBg;
    } else if (hovered) {
        backgroundColor = theme.tabHoverBg;
    }
    const dragShadow =
        dragOverSide === 'before'
            ? `inset 2px 0 0 ${theme.tabActiveText}`
            : dragOverSide === 'after'
                ? `inset -2px 0 0 ${theme.tabActiveText}`
                : isActive
                    ? '0 1px 2px rgba(15, 23, 42, 0.06)'
                    : undefined;

    return (
        <button
            type="button"
            role="tab"
            data-testid="file-tab"
            data-file-path={filePath}
            data-active={isActive ? 'true' : 'false'}
            data-pinned={isPinned ? 'true' : 'false'}
            data-dirty={dirty ? 'true' : 'false'}
            data-drag-over={dragOverSide || undefined}
            title={tabTitle}
            aria-selected={isActive}
            onClick={() => onSelectFile(filePath)}
            onPointerDown={(e) => {
                if (onTabPointerDown) onTabPointerDown(filePath, e);
            }}
            onMouseDown={(e) => {
                // Middle-click closes the tab (VS Code).
                // Handle on mousedown so it works across browsers/jsdom reliably.
                if (e.button === 1 && onCloseFile) {
                    e.preventDefault();
                    e.stopPropagation();
                    onCloseFile(filePath);
                }
            }}
            onDragOver={(e) => {
                if (!canDrag) return;
                e.preventDefault();
                e.dataTransfer.dropEffect = 'move';
                const rect = e.currentTarget.getBoundingClientRect();
                const placeAfter = e.clientX > rect.left + rect.width / 2;
                onDragStateChange(filePath, placeAfter);
            }}
            onDragLeave={(e) => {
                if (!canDrag) return;
                // Only clear when truly leaving this tab (not entering a child).
                if (!e.currentTarget.contains(e.relatedTarget as Node)) {
                    onDragStateChange(null, false);
                }
            }}
            onDrop={(e) => {
                if (!canDrag || !onDropOnTab) return;
                e.preventDefault();
                e.stopPropagation();
                const fromPath =
                    e.dataTransfer.getData('application/x-file-tab-path') ||
                    e.dataTransfer.getData('text/plain');
                const rect = e.currentTarget.getBoundingClientRect();
                const placeAfter = e.clientX > rect.left + rect.width / 2;
                onDragStateChange(null, false);
                if (!fromPath || fromPath === filePath) return;
                onDropOnTab(fromPath, filePath, placeAfter);
            }}
            onContextMenu={(e) => onContextMenu(e, filePath, cloudMode ? undefined : file.absPath)}
            onMouseEnter={() => setHovered(true)}
            onMouseLeave={() => setHovered(false)}
            style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 5,
                padding: onCloseFile ? '0 5px 0 9px' : '0 10px',
                border: isActive ? `1px solid ${theme.border}` : '1px solid transparent',
                borderRadius: 7,
                boxShadow: dragShadow,
                backgroundColor,
                color: isActive ? theme.tabActiveText : theme.textMuted,
                cursor: canDrag ? 'grab' : 'pointer',
                whiteSpace: 'nowrap',
                fontSize: 12,
                fontWeight: isActive ? 600 : 500,
                fontFamily: 'inherit',
                lineHeight: '26px',
                flexShrink: 0,
                maxWidth: 196,
                minWidth: 0,
                boxSizing: 'border-box',
                height: 28,
                transition: 'background-color 120ms ease, color 120ms ease, border-color 120ms ease',
            }}
        >
            {isPinned && (
                <span
                    data-testid="file-tab-pin-marker"
                    aria-hidden
                    style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        color: theme.textMuted,
                        lineHeight: 1,
                        flexShrink: 0,
                        opacity: 0.85,
                    }}
                    title="Pinned"
                >
                    <svg width="10" height="10" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                        <path d="M9.8 2.2 13.8 6.2l-1.4 1.4-1.1-.4-2.5 2.5.4 1.8-1.1 1.1-2.4-2.4-2.8 2.8-.7-.7 2.8-2.8-2.4-2.4 1.1-1.1 1.8.4 2.5-2.5-.4-1.1 1.4-1.4Z" fill="currentColor" />
                    </svg>
                </span>
            )}
            <span className="ftb-tab-name" style={{ color: isActive ? theme.tabActiveText : theme.text }}>{fileName}</span>
            <FileOpOrDiffBadge file={file} theme={theme} testId="file-tab-diff-stat" />
            {(dirty || onCloseFile) && (
                <span
                    style={{
                        position: 'relative',
                        display: 'inline-flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        width: 18,
                        height: 18,
                        flexShrink: 0,
                    }}
                >
                    {dirty && (
                        <span
                            data-testid="file-tab-dirty"
                            aria-label="Changed"
                            title="Changed"
                            style={{
                                position: onCloseFile ? 'absolute' : 'static',
                                width: 6,
                                height: 6,
                                borderRadius: '50%',
                                background: theme.diffAddText,
                                opacity: onCloseFile && (isActive || hovered) ? 0 : 0.9,
                                pointerEvents: 'none',
                                transition: 'opacity 100ms ease',
                            }}
                        />
                    )}
                    {onCloseFile && (
                        <span
                            role="button"
                            data-testid="file-tab-close"
                            aria-label="Close file tab"
                            onClick={(e) => {
                                e.stopPropagation();
                                onCloseFile(filePath);
                            }}
                            style={{
                                display: 'inline-flex',
                                alignItems: 'center',
                                justifyContent: 'center',
                                width: 18,
                                height: 18,
                                borderRadius: 5,
                                color: theme.textMuted,
                                flexShrink: 0,
                                opacity: isActive || hovered ? 0.85 : 0,
                                transition: 'opacity 100ms ease, background 120ms ease',
                            }}
                            title="Close"
                            onMouseEnter={(e) => { e.currentTarget.style.background = theme.border; e.currentTarget.style.opacity = '1'; }}
                            onMouseLeave={(e) => { e.currentTarget.style.background = 'transparent'; e.currentTarget.style.opacity = ''; }}
                        >
                            <svg width="11" height="11" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                <path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
                            </svg>
                        </span>
                    )}
                </span>
            )}
        </button>
    );
});

// ── Component ──

export function FileTabBar({
    files,
    activeFilePath,
    pinnedPaths = [],
    mruOrder = [],
    onSelectFile,
    onCloseFile,
    onCloseOtherFiles,
    onCloseFilesToTheRight,
    onCloseAllFiles,
    onMoveFile,
    onTogglePinFile,
    theme,
    lang,
    cloudMode = false,
    highlightActiveFile = true,
    embedded = false,
    onArrowBeforeFirst,
    onArrowAfterLast,
}: FileTabBarProps) {
    const containerRef = useRef<HTMLDivElement>(null);
    /** Clipped strip only — capacity is measured here so the sticky +N slot is free. */
    const stripRef = useRef<HTMLDivElement>(null);
    /** Last measured fit ceiling; null = allow exploration up to width estimate. */
    const maxFittedRef = useRef<number | null>(null);
    const lastStripWidthRef = useRef(0);
    // Display order: pinned first, then remaining map open order (shared with state helpers).
    const filePaths = useMemo(
        () => getDisplayFilePaths(files, pinnedPaths),
        [files, pinnedPaths],
    );
    const pinnedSet = useMemo(() => new Set(pinnedPaths), [pinnedPaths]);
    // Stable keys so parent re-creating arrays does not thrash layout measurement.
    const pinnedKey = useMemo(() => pinnedPaths.join('\0'), [pinnedPaths]);
    // Identity of the open set (order + paths). Length-only is not enough: replacing
    // file A with B at the same count must clear maxFitted so short names can re-expand.
    const openFilesKey = useMemo(() => filePaths.join('\0'), [filePaths]);
    // Open Editors / Ctrl+Tab: shared MRU order (most recent first).
    const mruCycleOrder = useMemo(
        () => getMruCycleOrder(files, mruOrder),
        [files, mruOrder],
    );

    // Start with full count; layout effect + RO collapse immediately when narrow.
    // Using filePaths.length avoids a one-frame empty strip when only one tab.
    const [visibleCount, setVisibleCount] = useState(filePaths.length);
    const [dropdownOpen, setDropdownOpen] = useState(false);
    const [filterQuery, setFilterQuery] = useState('');
    const [highlightIndex, setHighlightIndex] = useState(0);
    const filterInputRef = useRef<HTMLInputElement>(null);
    const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
    const closeContextMenu = useCallback(() => setContextMenu(null), []);
    const [dragOver, setDragOver] = useState<{ path: string; placeAfter: boolean } | null>(null);

    // Reset measurement ceiling when the open set changes (composition or size).
    useLayoutEffect(() => {
        maxFittedRef.current = null;
        lastStripWidthRef.current = 0;
    }, [openFilesKey]);

    // Recalculate visible tab count from the clipped strip width (not the full bar).
    // The sticky open-editors control sits outside the strip, so its width is
    // already excluded by flex layout — no manual width reserve needed.
    useLayoutEffect(() => {
        const strip = stripRef.current;
        if (!strip) return;

        const applyWidth = (width: number) => {
            const estimate = computeMaxVisibleTabs(width, filePaths.length);
            if (estimate == null) return; // ignore 0 / NaN (jsdom, pre-layout)
            // Wider strip → clear ceiling so we can rediscover how many tabs fit.
            if (width > lastStripWidthRef.current + 1) {
                maxFittedRef.current = null;
            }
            lastStripWidthRef.current = width;
            const overflowing = strip.scrollWidth > strip.clientWidth + 1;
            setVisibleCount((prev) => {
                const next = reconcileVisibleCount(
                    prev,
                    estimate,
                    filePaths.length,
                    overflowing,
                    maxFittedRef.current,
                );
                return next === prev ? prev : next;
            });
        };

        if (typeof ResizeObserver === 'undefined') {
            const recalculate = () => applyWidth(strip.clientWidth || strip.getBoundingClientRect().width);
            recalculate();
            window.addEventListener('resize', recalculate);
            return () => window.removeEventListener('resize', recalculate);
        }

        const observer = new ResizeObserver((entries) => {
            for (const entry of entries) {
                applyWidth(resizeObserverEntryWidth(entry));
            }
        });
        observer.observe(strip);
        // Initial measure — some WebViews delay the first RO callback.
        applyWidth(strip.clientWidth || strip.getBoundingClientRect().width);
        return () => observer.disconnect();
    }, [openFilesKey, filePaths.length]);

    // Second pass: measure real tab widths. Shrink one-shot when overflowing;
    // when fitting, grow toward estimate without exceeding maxFitted (no loops).
    useLayoutEffect(() => {
        const strip = stripRef.current;
        if (!strip || filePaths.length === 0) return;
        const clientWidth = strip.clientWidth;
        if (clientWidth <= 0) return;

        const estimate = computeMaxVisibleTabs(clientWidth, filePaths.length);
        if (estimate == null) return;

        const overflowing = strip.scrollWidth > clientWidth + 1;
        const measuredFit = overflowing && strip.children.length > 0
            ? countFittingTabs(measureChildWidths(strip), clientWidth)
            : null;

        const result = nextVisibleCountFromLayout(
            visibleCount,
            filePaths.length,
            estimate,
            overflowing,
            measuredFit,
            maxFittedRef.current,
        );
        maxFittedRef.current = result.maxFitted;
        if (result.count !== visibleCount) {
            setVisibleCount(result.count);
        }
    }, [openFilesKey, filePaths.length, visibleCount, activeFilePath, pinnedKey]);

    const filteredEditors = useMemo(
        () => filterOpenFilePaths(mruCycleOrder, filterQuery, files),
        [mruCycleOrder, filterQuery, files],
    );

    // Keep highlight in range when filter results change.
    useEffect(() => {
        if (highlightIndex >= filteredEditors.length) {
            setHighlightIndex(Math.max(0, filteredEditors.length - 1));
        }
    }, [filteredEditors.length, highlightIndex]);

    const openEditorsPicker = useCallback(() => {
        setDropdownOpen(true);
        setFilterQuery('');
        setHighlightIndex(0);
        // Focus is handled by the dropdownOpen effect below.
    }, []);

    const closeEditorsPicker = useCallback(() => {
        setDropdownOpen(false);
        setFilterQuery('');
        setHighlightIndex(0);
    }, []);

    // Close dropdown on outside click.
    useEffect(() => {
        if (!dropdownOpen) return;
        const handler = (e: MouseEvent) => {
            if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
                closeEditorsPicker();
            }
        };
        document.addEventListener('mousedown', handler);
        return () => document.removeEventListener('mousedown', handler);
    }, [dropdownOpen, closeEditorsPicker]);

    // Auto-focus filter when picker opens.
    useEffect(() => {
        if (!dropdownOpen) return;
        const id = window.setTimeout(() => filterInputRef.current?.focus(), 0);
        return () => window.clearTimeout(id);
    }, [dropdownOpen]);

    const handleContextMenu = useCallback((e: React.MouseEvent, filePath: string, absPath: string | undefined) => {
        // Always allow context menu — at least copy-path actions are available.
        e.preventDefault();
        const index = filePaths.indexOf(filePath);
        // Mirror applyClose* pin protection: only enable actions that would close something.
        const canCloseOthers = filePaths.some((p) => p !== filePath && !pinnedSet.has(p));
        const canCloseToRight = index >= 0
            && filePaths.slice(index + 1).some((p) => !pinnedSet.has(p));
        const canCloseAll = filePaths.some((p) => !pinnedSet.has(p));
        setContextMenu({
            filePath,
            absPath: absPath || '',
            x: e.clientX,
            y: e.clientY,
            canCloseOthers,
            canCloseToRight,
            canCloseAll,
            isPinned: pinnedSet.has(filePath),
        });
    }, [filePaths, pinnedSet]);

    const handleEditorsActivate = useCallback((filePath: string) => {
        closeEditorsPicker();
        onSelectFile(filePath);
    }, [closeEditorsPicker, onSelectFile]);

    const handleEditorsClose = useCallback((filePath: string) => {
        onCloseFile?.(filePath);
    }, [onCloseFile]);

    const handleDragStateChange = useCallback((overPath: string | null, placeAfter: boolean) => {
        if (!overPath) {
            setDragOver((prev) => (prev == null ? prev : null));
            return;
        }
        // Avoid re-renders on every dragover pixel when side/path are unchanged.
        setDragOver((prev) => {
            if (prev && prev.path === overPath && prev.placeAfter === placeAfter) return prev;
            return { path: overPath, placeAfter };
        });
    }, []);

    const handleDropOnTab = useCallback((fromPath: string, overPath: string, placeAfter: boolean) => {
        if (!onMoveFile) return;
        const toIndex = computeDropIndex(filePaths, fromPath, overPath, placeAfter);
        if (toIndex < 0) return;
        onMoveFile(fromPath, toIndex);
        setDragOver(null);
    }, [filePaths, onMoveFile]);

    // Internal tab reordering uses pointer events, not HTML5 drag-and-drop: the
    // HTML5 pipeline runs the OS drag loop, which does not deliver dragover/drop
    // back to the page inside the app window (see AGENTS.md). The HTML5 dragover/
    // drop handlers on each tab stay only for drags from OUTSIDE the page —
    // those traverse the OS loop and do arrive.
    const tabDragRef = useRef<{ fromPath: string; pointerId: number; startX: number; startY: number; started: boolean } | null>(null);
    const tabDragCancelRef = useRef<(() => void) | null>(null);
    // A pointer drag that releases over its own tab still produces a DOM click
    // (the HTML5 drag never did); swallow exactly that one selection.
    const suppressTabClickRef = useRef(false);
    const handleTabSelect = useCallback((selectPath: string) => {
        if (suppressTabClickRef.current) return;
        onSelectFile(selectPath);
    }, [onSelectFile]);

    const beginTabDrag = useCallback((fromPath: string, event: React.PointerEvent<HTMLButtonElement>) => {
        if (!onMoveFile || event.button !== 0 || tabDragRef.current) return;
        if (event.target instanceof Element && event.target.closest('[data-testid="file-tab-close"]')) return;
        const pointerId = event.pointerId;
        const startX = event.clientX;
        const startY = event.clientY;
        const state = { fromPath, pointerId, startX, startY, started: false };
        const resolveHover = (ev: PointerEvent): { path: string; placeAfter: boolean } | null => {
            const sideOf = (tab: Element): { path: string; placeAfter: boolean } | null => {
                const path = tab.getAttribute('data-file-path');
                if (!path) return null;
                const rect = tab.getBoundingClientRect();
                return { path, placeAfter: ev.clientX > rect.left + rect.width / 2 };
            };
            const direct = ev.target instanceof Element ? ev.target.closest('[data-file-path]') : null;
            if (direct) return sideOf(direct);
            const probe = document.elementFromPoint?.(ev.clientX, ev.clientY) ?? null;
            const viaPoint = probe instanceof Element ? probe.closest('[data-file-path]') : null;
            return viaPoint ? sideOf(viaPoint) : null;
        };
        const teardown = () => {
            if (tabDragRef.current === state) tabDragRef.current = null;
            tabDragCancelRef.current = null;
            document.body.classList.remove('ftb--dragging');
            window.removeEventListener('pointermove', onMove);
            window.removeEventListener('pointerup', onUp);
            window.removeEventListener('pointercancel', onCancel);
            window.removeEventListener('blur', onCancel);
            window.removeEventListener('keydown', onKeyDown, true);
        };
        const onMove = (ev: PointerEvent) => {
            if (ev.pointerId !== pointerId) return;
            if (!state.started) {
                if (Math.abs(ev.clientX - startX) + Math.abs(ev.clientY - startY) < TAB_DRAG_THRESHOLD_PX) return;
                state.started = true;
                document.body.classList.add('ftb--dragging');
            }
            const hover = resolveHover(ev);
            handleDragStateChange(hover ? hover.path : null, hover ? hover.placeAfter : false);
        };
        const onUp = (ev: PointerEvent) => {
            if (ev.pointerId !== pointerId) return;
            teardown();
            if (state.started) {
                suppressTabClickRef.current = true;
                window.setTimeout(() => { suppressTabClickRef.current = false; }, 0);
                const hover = resolveHover(ev);
                if (hover && hover.path !== fromPath) handleDropOnTab(fromPath, hover.path, hover.placeAfter);
            }
            handleDragStateChange(null, false);
        };
        const onCancel = () => {
            teardown();
            handleDragStateChange(null, false);
        };
        const onKeyDown = (ev: KeyboardEvent) => {
            if (ev.key !== 'Escape') return;
            onCancel();
        };
        tabDragRef.current = state;
        tabDragCancelRef.current = onCancel;
        window.addEventListener('pointermove', onMove);
        window.addEventListener('pointerup', onUp);
        window.addEventListener('pointercancel', onCancel);
        window.addEventListener('blur', onCancel);
        window.addEventListener('keydown', onKeyDown, true);
    }, [handleDragStateChange, handleDropOnTab, onMoveFile]);

    useEffect(() => () => { tabDragCancelRef.current?.(); }, []);

    const handleKeyDown = useCallback((e: React.KeyboardEvent) => {
        if (filePaths.length === 0) return;

        // Ctrl/Cmd+P or Ctrl/Cmd+Shift+E — open editors quick pick.
        if ((e.ctrlKey || e.metaKey) && !e.altKey) {
            if (e.key === 'p' || e.key === 'P' || ((e.key === 'e' || e.key === 'E') && e.shiftKey)) {
                if (filePaths.length >= 1) {
                    e.preventDefault();
                    e.stopPropagation();
                    if (dropdownOpen) closeEditorsPicker();
                    else openEditorsPicker();
                    return;
                }
            }
        }

        // Ctrl/Cmd+Tab / Ctrl/Cmd+Shift+Tab — MRU cycle (VS Code-style).
        if ((e.ctrlKey || e.metaKey) && e.key === 'Tab') {
            e.preventDefault();
            e.stopPropagation();
            // Directory is showing: first hop returns to the last-focused file.
            if (!highlightActiveFile && activeFilePath) {
                onSelectFile(activeFilePath);
                return;
            }
            const next = cycleFilePath(mruCycleOrder, activeFilePath, e.shiftKey ? -1 : 1);
            if (next) onSelectFile(next);
            return;
        }

        // Ctrl/Cmd+W — close active tab.
        if ((e.ctrlKey || e.metaKey) && (e.key === 'w' || e.key === 'W')) {
            if (!onCloseFile || !activeFilePath) return;
            e.preventDefault();
            e.stopPropagation();
            onCloseFile(activeFilePath);
            return;
        }

        // Spatial navigation along the tab bar (pinned-left display order).
        if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
            if (dropdownOpen) return; // list handles its own arrows
            e.preventDefault();
            const goingRight = e.key === 'ArrowRight';
            if (!highlightActiveFile) {
                const edge = goingRight ? filePaths[0] : filePaths[filePaths.length - 1];
                if (edge) onSelectFile(edge);
                return;
            }
            const current = filePaths.indexOf(activeFilePath);
            if (!goingRight && current === 0 && onArrowBeforeFirst) {
                onArrowBeforeFirst();
                return;
            }
            if (goingRight && current === filePaths.length - 1 && onArrowAfterLast) {
                onArrowAfterLast();
                return;
            }
            const next = cycleFilePath(filePaths, activeFilePath, goingRight ? 1 : -1);
            if (next) onSelectFile(next);
            return;
        }

        if (e.key === 'Home' || e.key === 'End') {
            if (dropdownOpen) return;
            e.preventDefault();
            if (e.key === 'Home') {
                if (onArrowBeforeFirst) onArrowBeforeFirst();
                else if (filePaths[0]) onSelectFile(filePaths[0]);
                return;
            }
            const last = filePaths[filePaths.length - 1];
            if (last) onSelectFile(last);
        }
    }, [activeFilePath, closeEditorsPicker, dropdownOpen, filePaths, highlightActiveFile, mruCycleOrder, onArrowAfterLast, onArrowBeforeFirst, onCloseFile, onSelectFile, openEditorsPicker]);

    const handlePickerKeyDown = useCallback((e: React.KeyboardEvent) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            e.stopPropagation();
            closeEditorsPicker();
            containerRef.current?.focus();
            return;
        }
        const lastIdx = Math.max(0, filteredEditors.length - 1);
        if (e.key === 'ArrowDown') {
            e.preventDefault();
            if (filteredEditors.length === 0) return;
            setHighlightIndex((i) => Math.min(lastIdx, Math.max(0, i) + 1));
            return;
        }
        if (e.key === 'ArrowUp') {
            e.preventDefault();
            if (filteredEditors.length === 0) return;
            setHighlightIndex((i) => Math.max(0, i - 1));
            return;
        }
        if (e.key === 'Enter') {
            e.preventDefault();
            if (filteredEditors.length === 0) return;
            const idx = Math.min(lastIdx, Math.max(0, highlightIndex));
            const path = filteredEditors[idx];
            if (path) handleEditorsActivate(path);
        }
    }, [closeEditorsPicker, filteredEditors, handleEditorsActivate, highlightIndex]);

    // Clamp so shrinking the file list cannot leave visibleCount > filePaths.length.
    const effectiveVisibleCount = filePaths.length === 0
        ? 0
        : Math.min(Math.max(1, visibleCount), filePaths.length);
    const hasOverflow = effectiveVisibleCount < filePaths.length;
    const visiblePaths = computeVisibleFilePaths(
        filePaths,
        activeFilePath,
        effectiveVisibleCount,
        pinnedPaths,
    );
    const overflowCount = Math.max(0, filePaths.length - visiblePaths.length);
    // Show open-editors control whenever there is more than one file, or overflow.
    const showEditorsButton = filePaths.length > 1 || hasOverflow;

    return (
        <>
            {contextMenu && (
                <FileTabContextMenu
                    menu={contextMenu}
                    theme={theme}
                    onClose={closeContextMenu}
                    onCloseFile={onCloseFile}
                    onCloseOtherFiles={onCloseOtherFiles}
                    onCloseFilesToTheRight={onCloseFilesToTheRight}
                    onCloseAllFiles={onCloseAllFiles}
                    onTogglePinFile={onTogglePinFile}
                    lang={lang}
                    cloudMode={cloudMode}
                />
            )}
            <div
                ref={containerRef}
                className="mc-file-tab-bar"
                onDragEnd={() => setDragOver((prev) => (prev == null ? prev : null))}
                data-testid="file-tab-bar"
                role={embedded ? undefined : 'tablist'}
                tabIndex={embedded ? undefined : 0}
                aria-label={embedded ? undefined : 'Code preview file tabs'}
                onKeyDown={handleKeyDown}
                style={{
                    display: 'flex',
                    // Outer bar stays overflow-visible so the open-editors dropdown can paint.
                    // Tabs live in a clipped strip; sticky +N control stays on the right.
                    overflowX: 'visible',
                    overflowY: 'visible',
                    backgroundColor: embedded ? 'transparent' : theme.tabBg,
                    minHeight: 36,
                    alignItems: 'center',
                    gap: 4,
                    position: 'relative',
                    minWidth: 0,
                    width: '100%',
                    outline: 'none',
                }}
            >
                {/* Clipped tab strip — flex child that absorbs remaining width; capacity is measured here. */}
                <div
                    ref={stripRef}
                    data-testid="file-tab-strip"
                    className="ftb-strip"
                >
                    {visiblePaths.map((filePath) => {
                        const file = files.get(filePath);
                        if (!file) return null;
                        const overSide =
                            dragOver?.path === filePath
                                ? (dragOver.placeAfter ? 'after' as const : 'before' as const)
                                : null;
                        return (
                            <FileTabButton
                                key={filePath}
                                filePath={filePath}
                                file={file}
                                isActive={highlightActiveFile && filePath === activeFilePath}
                                isPinned={pinnedSet.has(filePath)}
                                theme={theme}
                                onSelectFile={handleTabSelect}
                                onCloseFile={onCloseFile}
                                onContextMenu={handleContextMenu}
                                canDrag={Boolean(onMoveFile)}
                                dragOverSide={overSide}
                                onDragStateChange={handleDragStateChange}
                                onDropOnTab={onMoveFile ? handleDropOnTab : undefined}
                                onTabPointerDown={onMoveFile ? beginTabDrag : undefined}
                                cloudMode={cloudMode}
                            />
                        );
                    })}
                </div>
                {/* Sticky right control: always visible when multi-file / overflow. */}
                {showEditorsButton && (
                    <button
                        type="button"
                        className="cpp-icon-btn"
                        data-testid="file-tab-overflow-btn"
                        aria-haspopup="listbox"
                        aria-expanded={dropdownOpen}
                        onClick={() => {
                            if (dropdownOpen) closeEditorsPicker();
                            else openEditorsPicker();
                        }}
                        style={{
                            display: 'inline-flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            border: dropdownOpen || hasOverflow ? `1px solid ${theme.border}` : '1px solid transparent',
                            borderRadius: 7,
                            background: dropdownOpen ? theme.tabActiveBg : undefined,
                            boxShadow: dropdownOpen ? '0 1px 2px rgba(15, 23, 42, 0.06)' : undefined,
                            color: dropdownOpen ? theme.tabActiveText : theme.textMuted,
                            fontSize: 11.5,
                            padding: 0,
                            cursor: 'pointer',
                            flexShrink: 0,
                            whiteSpace: 'nowrap',
                            fontFamily: 'inherit',
                            fontWeight: 600,
                            fontVariantNumeric: 'tabular-nums',
                            height: 26,
                            lineHeight: '24px',
                            // Fixed width so "+N" vs "⋯" never reflows the tab strip.
                            width: OVERFLOW_CONTROL_WIDTH,
                            minWidth: OVERFLOW_CONTROL_WIDTH,
                            textAlign: 'center',
                            transition: 'background 120ms ease, color 120ms ease',
                        }}
                        title={hasOverflow
                            ? chromeText(lang, 'Open Editors — {count} more (Ctrl+P)', '已打开的编辑器 — 还有 {count} 个 (Ctrl+P)', '已開啟編輯器 — 還有 {count} 個 (Ctrl+P)').replace('{count}', String(overflowCount))
                            : chromeText(lang, 'Open Editors (Ctrl+P)', '已打开的编辑器 (Ctrl+P)', '已開啟編輯器 (Ctrl+P)')}
                        aria-label={hasOverflow
                            ? chromeText(lang, 'Open editors, {count} more', '已打开的编辑器，还有 {count} 个', '已開啟編輯器，還有 {count} 個').replace('{count}', String(overflowCount))
                            : chromeText(lang, 'Open editors', '已打开的编辑器', '已開啟編輯器')}
                    >
                        {formatOverflowControlLabel(overflowCount, hasOverflow)}
                    </button>
                )}
                {dropdownOpen && (
                    <div
                        data-testid="file-tab-overflow-dropdown"
                        data-open-editors-picker="true"
                        style={{
                            position: 'absolute',
                            top: '100%',
                            right: 0,
                            marginTop: 6,
                            zIndex: Z.overlay,
                            background: theme.bg,
                            border: `1px solid ${theme.border}`,
                            borderRadius: 10,
                            boxShadow: '0 12px 32px -6px rgba(15, 23, 42, 0.16), 0 2px 6px rgba(15, 23, 42, 0.06)',
                            padding: '8px 0 4px',
                            minWidth: 272,
                            maxWidth: 420,
                            maxHeight: 360,
                            display: 'flex',
                            flexDirection: 'column',
                        }}
                        onKeyDown={handlePickerKeyDown}
                    >
                        <div style={{ padding: '0 8px 6px', borderBottom: `1px solid ${theme.border}` }}>
                            <input
                                ref={filterInputRef}
                                data-testid="file-tab-open-editors-filter"
                                type="text"
                                value={filterQuery}
                                onChange={(e) => {
                                    setFilterQuery(e.target.value);
                                    setHighlightIndex(0);
                                }}
                                placeholder={chromeText(lang, 'Filter open editors…', '筛选已打开文件…', '篩選已開啟檔案…')}
                                style={{
                                    width: '100%',
                                    boxSizing: 'border-box',
                                    border: `1px solid ${theme.border}`,
                                    borderRadius: 6,
                                    padding: '5px 8px',
                                    fontSize: 12,
                                    background: theme.tabBg,
                                    color: theme.text,
                                    outline: 'none',
                                    fontFamily: 'inherit',
                                }}
                            />
                            <div style={{
                                marginTop: 4,
                                fontSize: 10.5,
                                color: theme.textMuted,
                                padding: '0 2px',
                            }}>
                                {chromeText(lang, '{shown} of {total} open', '{shown} / {total} 个已打开', '{shown} / {total} 個已開啟').replace('{shown}', String(filteredEditors.length)).replace('{total}', String(mruCycleOrder.length))}
                            </div>
                        </div>
                        <div className="ftb-overflow-list">
                            {filteredEditors.length === 0 ? (
                                <div
                                    data-testid="file-tab-open-editors-empty"
                                    style={{
                                        padding: '12px 14px',
                                        fontSize: 12,
                                        color: theme.textMuted,
                                        textAlign: 'center',
                                    }}
                                >
                                    {chromeText(lang, 'No matching files', '无匹配文件', '無相符檔案')}
                                </div>
                            ) : (
                                filteredEditors.map((filePath, index) => {
                                    const file = files.get(filePath);
                                    if (!file) return null;
                                    const isActive = filePath === activeFilePath;
                                    const isHighlighted = index === highlightIndex;
                                    const fileName = getTabDisplayName(filePath, file);
                                    const isPinned = pinnedSet.has(filePath);
                                    const dirty = isCodeFileDirty(file);
                                    return (
                                        <div
                                            key={filePath}
                                            data-testid="file-tab-overflow-item"
                                            data-file-path={filePath}
                                            data-highlighted={isHighlighted ? 'true' : 'false'}
                                            data-dirty={dirty ? 'true' : 'false'}
                                            style={{
                                                display: 'flex',
                                                alignItems: 'center',
                                                gap: 6,
                                                margin: '1px 6px',
                                                padding: '6px 8px',
                                                borderRadius: 6,
                                                cursor: 'pointer',
                                                fontSize: 12,
                                                color: isActive ? theme.tabActiveText : theme.text,
                                                fontWeight: isActive ? 600 : 400,
                                                background: isHighlighted ? theme.tabHoverBg : 'transparent',
                                                transition: 'background 100ms ease',
                                            }}
                                            title={cloudMode ? filePath : (file.absPath || filePath)}
                                            onClick={() => handleEditorsActivate(filePath)}
                                            onMouseEnter={() => setHighlightIndex(index)}
                                        >
                                            {isPinned && (
                                                <span className="ftb-pin-marker" aria-hidden style={{ display: 'inline-flex', alignItems: 'center', color: theme.textMuted }}>
                                                    <svg width="10" height="10" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                                        <path d="M9.8 2.2 13.8 6.2l-1.4 1.4-1.1-.4-2.5 2.5.4 1.8-1.1 1.1-2.4-2.4-2.8 2.8-.7-.7 2.8-2.8-2.4-2.4 1.1-1.1 1.8.4 2.5-2.5-.4-1.1 1.4-1.4Z" fill="currentColor" />
                                                    </svg>
                                                </span>
                                            )}
                                            <FileOpOrDiffBadge file={file} theme={theme} testId="file-tab-overflow-diff-stat" />
                                            <span className="ftb-ovr-textcol">
                                                <span className="ftb-ovr-name">{fileName}{dirty ? ' •' : ''}</span>
                                                <span style={{
                                                    overflow: 'hidden',
                                                    textOverflow: 'ellipsis',
                                                    whiteSpace: 'nowrap',
                                                    fontSize: 10,
                                                    color: theme.textMuted,
                                                    opacity: 0.85,
                                                }}>{cloudMode ? filePath : (file.absPath || filePath)}</span>
                                            </span>
                                            {onCloseFile && (
                                                <span
                                                    role="button"
                                                    data-testid="file-tab-overflow-close"
                                                    onClick={(e) => {
                                                        e.stopPropagation();
                                                        handleEditorsClose(filePath);
                                                    }}
                                                    style={{
                                                        display: 'inline-flex',
                                                        alignItems: 'center',
                                                        justifyContent: 'center',
                                                        width: 20,
                                                        height: 20,
                                                        borderRadius: 5,
                                                        color: theme.textMuted,
                                                        cursor: 'pointer',
                                                        flexShrink: 0,
                                                        transition: 'background 120ms ease',
                                                    }}
                                                    onMouseEnter={(e) => { e.currentTarget.style.background = theme.border; }}
                                                    onMouseLeave={(e) => { e.currentTarget.style.background = 'transparent'; }}
                                                    title={chromeText(lang, 'Close', '关闭')}
                                                >
                                                    <svg width="11" height="11" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                                        <path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
                                                    </svg>
                                                </span>
                                            )}
                                        </div>
                                    );
                                })
                            )}
                        </div>
                    </div>
                )}
            </div>
        </>
    );
}

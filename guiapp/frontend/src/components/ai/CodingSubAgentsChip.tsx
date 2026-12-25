/**
 * "N subagents active" chip with the floating child list on hover/focus.
 * Lives at the right end of the coding plan checklist bar (after the files
 * chip), or standalone above the composer when the bar is not mounted.
 * Data is the durable ledger enumeration behind GetCodingSessionChildren;
 * polling every 2s keeps the elapsed timers honest without a dedicated event,
 * and coding-workbench-steps nudges an immediate refresh. The expanded row
 * detail (steps + files) comes from the same payload: the backend folds the
 * child's live audit into steps/files_* while it runs and keeps a snapshot
 * after it finished (absent after an app restart, like the ledger summary).
 */
import { memo, useEffect, useMemo, useRef, useState, type ButtonHTMLAttributes } from "react";
import { GetCodingSessionChildren, StopCodingSessionChild } from "../../../wailsjs/go/main/App";
import { startVisibleInterval } from "../../utils/visibleInterval";
import { onCodingWorkbenchStepsNudge } from "./codingWorkbenchStepsBus";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import type { CodingBannerChrome } from "./CodingWorkbenchControlPanel";
import { useCapcFloatingRoom, type CodingAgentFileChangesChrome } from "./CodingAgentFileChanges";

export type CodingSubAgentsChrome = Pick<CodingBannerChrome, "border" | "surface" | "accentStrong"> & CodingAgentFileChangesChrome;

type SubAgentStatus = "admitted" | "running" | "waiting_review" | "completed" | "failed" | "cancelled" | "interrupted" | "";

interface SubAgentStep {
    kind: string;
    label: string;
    ok: boolean;
    seq?: number;
}

export interface SubAgentRow {
    child_task_id: string;
    work?: string;
    status: SubAgentStatus | string;
    created_at?: string;
    started_at?: string;
    finished_at?: string;
    summary?: string;
    steps?: SubAgentStep[];
    files_read?: string[];
    files_modified?: string[];
    files_created?: string[];
    search_count?: number;
    command_count?: number;
    read_count?: number;
}

const EMPTY_SUBAGENT_ROWS: SubAgentRow[] = [];

function stringArraysEqual(a?: readonly string[], b?: readonly string[]): boolean {
    if (a === b) return true;
    if (!a || !b || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
        if (a[i] !== b[i]) return false;
    }
    return true;
}

function subAgentStepsEqual(a?: readonly SubAgentStep[], b?: readonly SubAgentStep[]): boolean {
    if (a === b) return true;
    if (!a || !b || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
        const left = a[i];
        const right = b[i];
        if (
            left.kind !== right.kind
            || left.label !== right.label
            || left.ok !== right.ok
            || left.seq !== right.seq
        ) {
            return false;
        }
    }
    return true;
}

export function subAgentRowsEqual(a: readonly SubAgentRow[], b: readonly SubAgentRow[]): boolean {
    if (a === b) return true;
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
        const left = a[i];
        const right = b[i];
        if (left === right) continue;
        if (
            left.child_task_id !== right.child_task_id
            || left.work !== right.work
            || left.status !== right.status
            || left.created_at !== right.created_at
            || left.started_at !== right.started_at
            || left.finished_at !== right.finished_at
            || left.summary !== right.summary
            || left.search_count !== right.search_count
            || left.command_count !== right.command_count
            || left.read_count !== right.read_count
            || !subAgentStepsEqual(left.steps, right.steps)
            || !stringArraysEqual(left.files_read, right.files_read)
            || !stringArraysEqual(left.files_modified, right.files_modified)
            || !stringArraysEqual(left.files_created, right.files_created)
        ) {
            return false;
        }
    }
    return true;
}

const SUBAGENTS_POLL_MS = 2000;
export const TERMINAL_SUBAGENT_STATUSES = new Set(["completed", "failed", "cancelled"]);
const ACTIVE_STATUSES = new Set(["admitted", "running", "waiting_review", "interrupted"]);
/** Collapsed popover shows the active rows plus this many recent finished ones. */
const COLLAPSED_FINISHED_ROWS = 2;
/** Expanded detail shows the latest steps and this many file chips per group. */
const DETAIL_STEPS_MAX = 8;
const DETAIL_FILES_MAX = 12;

function subAgentStatusActive(status: string): boolean {
    return ACTIVE_STATUSES.has(status);
}

function subAgentTimestamp(value: string | undefined): number {
    const parsed = Date.parse(String(value || ""));
    return Number.isNaN(parsed) ? 0 : parsed;
}

function formatSubElapsed(ms: number): string {
    const total = Math.max(0, Math.floor(ms / 1000));
    const hours = Math.floor(total / 3600);
    const minutes = Math.floor((total % 3600) / 60);
    const seconds = total % 60;
    if (hours > 0) return `${hours}:${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")}`;
    return `${minutes}:${String(seconds).padStart(2, "0")}`;
}

function sortSubAgentRows(rows: SubAgentRow[]): SubAgentRow[] {
    return rows.slice().sort((left, right) => {
        const leftActive = subAgentStatusActive(String(left.status || ""));
        const rightActive = subAgentStatusActive(String(right.status || ""));
        if (leftActive !== rightActive) return leftActive ? -1 : 1;
        if (leftActive) {
            return subAgentTimestamp(right.started_at) - subAgentTimestamp(left.started_at);
        }
        return subAgentTimestamp(right.finished_at) - subAgentTimestamp(left.finished_at);
    });
}

export function subAgentStatusLabel(lang: string | undefined, status: string): string {
    switch (status) {
        case "admitted":
            return localizeText(lang, "queued", "已接纳", "已接納");
        case "running":
            return localizeText(lang, "running", "运行中", "運行中");
        case "waiting_review":
            return localizeText(lang, "awaiting review", "待审阅", "待審閱");
        case "completed":
            return localizeText(lang, "done", "完成", "完成");
        case "failed":
            return localizeText(lang, "failed", "失败", "失敗");
        case "cancelled":
            return localizeText(lang, "cancelled", "已取消", "已取消");
        case "interrupted":
            return localizeText(lang, "interrupted", "已中断", "已中斷");
        default:
            return status;
    }
}

/**
 * Terminal rows carry the outcome next to the elapsed time. "完成 4:32" on a
 * failed row claimed a success that did not happen — the status word leads
 * unless the child actually completed.
 */
export function subAgentTerminalTimeLabel(lang: string | undefined, status: string, elapsed: string): string {
    if (!status || status === "completed") {
        return `${localizeText(lang, "done in", "完成", "完成")} ${elapsed}`;
    }
    return `${subAgentStatusLabel(lang, status)} · ${elapsed}`;
}

/**
 * The durable ledger summary is a fact-line list; a failed child's cause is
 * the `error=` line (codingChildErrorFactLine). Anything else in the summary
 * is counts and paths — never shown as the reason.
 */
export function subAgentErrorReason(row: Pick<SubAgentRow, "status" | "summary">): string {
    if (subAgentStatusActive(String(row.status || "")) || String(row.status || "") === "completed") return "";
    for (const line of String(row.summary || "").split("\n")) {
        const trimmed = line.trim();
        if (trimmed.startsWith("error=")) {
            return trimmed.slice("error=".length).trim();
        }
    }
    return "";
}

/** Line prefixes of the ledger's host fact schema (codingHandoffFactLine).
 * They are machine facts, not prose — never usable as a display description. */
const SUBAGENT_FACT_LINE_PREFIXES = [
    "read-only child status=",
    "iterations=",
    "files_read_count=",
    "files_read=",
    "root_cause_file=",
    "root_cause_symbol=",
    "confidence=",
    "research_decision=",
    "reason=",
    "error=",
];

/**
 * One-line description for a catalog row: the failure reason for a dead
 * child, else the first line that is not ledger schema. Without this the
 * row description was the summary's first line — the English status fact
 * "read-only child status=failed" — which read as debug output.
 */
export function subAgentRowDescription(row: Pick<SubAgentRow, "status" | "summary">): string {
    const reason = subAgentErrorReason(row);
    if (reason) return reason;
    for (const line of String(row.summary || "").split("\n")) {
        const trimmed = line.trim();
        if (!trimmed) continue;
        if (SUBAGENT_FACT_LINE_PREFIXES.some((prefix) => trimmed.startsWith(prefix))) continue;
        return trimmed;
    }
    return "";
}

/** A row can expand only when the backend trail carried any detail for it. */
function subAgentRowHasDetail(row: SubAgentRow): boolean {
    return !!(row.steps?.length || row.files_read?.length || row.files_modified?.length || row.files_created?.length ||
        (row.search_count || 0) > 0 || (row.command_count || 0) > 0 || (row.read_count || 0) > 0);
}

/** Counts summary under the row title: the same phrasing family as the
 * coding-agent process summary bar ("已搜索了 N 个模式" etc.). */
function subAgentCountsLine(lang: string | undefined, row: SubAgentRow): string {
    const parts: string[] = [];
    if ((row.search_count || 0) > 0) {
        parts.push(`${localizeText(lang, "searched", "已搜索", "已搜尋")} ${row.search_count}`);
    }
    if ((row.read_count || 0) > 0) {
        parts.push(`${localizeText(lang, "read", "已读取", "已讀取")} ${row.read_count} ${localizeText(lang, "files", "个文件", "個檔案")}`);
    }
    if ((row.command_count || 0) > 0) {
        parts.push(`${localizeText(lang, "ran", "已运行", "已運行")} ${row.command_count} ${localizeText(lang, "commands", "条命令", "條命令")}`);
    }
    return parts.join(" · ");
}

export type CodingSubAgentsChipProps = {
    lang?: string;
    theme: Theme;
    chrome: CodingSubAgentsChrome;
    /** Open coding session path; empty hides the chip. */
    projectPath?: string | null;
    /** Focus the code preview on a path (file chips); absent leaves chips inert. */
    onOpenFile?: (path: string) => void;
    /**
     * Opens one child's output as a preview-pane tab (AIAssistantPanel owns
     * the code-preview state). Absent keeps rows non-clickable.
     */
    onOpenChild?: (childTaskID: string, title?: string) => void;
    /**
     * Opens the 子智能体目录 catalog tab; the footer row labeled with the
     * catalog name is the affordance for it — a click that only flipped an
     * invisible expand state read as "broken" (the collapsed popover already
     * shows every active row plus 2 finished ones, so short sessions saw no
     * difference). Absent keeps the footer as the expand toggle fallback.
     */
    onOpenCatalog?: () => void;
};

export const CodingSubAgentsChip = memo(function CodingSubAgentsChip({ lang, theme, chrome, projectPath, onOpenFile, onOpenChild, onOpenCatalog }: CodingSubAgentsChipProps) {
    const path = String(projectPath || "").trim();
    const [children, setChildren] = useState<SubAgentRow[]>([]);
    const [tick, setTick] = useState(0);
    const [expanded, setExpanded] = useState(false);
    const [expandedRows, setExpandedRows] = useState<Set<string>>(() => new Set());
    const [stopping, setStopping] = useState<string | null>(null);
    const [hovered, setHovered] = useState(false);
    const [focused, setFocused] = useState(false);
    const timer = useRef<number | null>(null);
    const hoverRef = useRef<HTMLDivElement>(null);
    const listScrollRef = useRef<HTMLDivElement | null>(null);

    useEffect(() => {
        if (!path) {
            setChildren((prev) => (prev.length === 0 ? prev : EMPTY_SUBAGENT_ROWS));
            return;
        }
        let alive = true;
        let lastRows: SubAgentRow[] = EMPTY_SUBAGENT_ROWS;
        let refreshInFlight = false;
        let refreshQueued = false;
        const refresh = async () => {
            if (!alive) return;
            if (refreshInFlight) {
                refreshQueued = true;
                return;
            }
            refreshInFlight = true;
            try {
                const rows = await GetCodingSessionChildren(path);
                if (!alive) return;
                const list = Array.isArray(rows) && rows.length > 0 ? (rows as SubAgentRow[]) : EMPTY_SUBAGENT_ROWS;
                if (!subAgentRowsEqual(lastRows, list)) {
                    lastRows = list;
                    setChildren(list);
                }
                // Elapsed timers only need a ticking render while a row is
                // active; an all-terminal snapshot must not re-render every
                // 2s just to move a number nobody displays.
                if (list.some((row) => subAgentStatusActive(String(row.status || "")))) {
                    setTick(Date.now());
                }
            } catch {
                // Keep the last snapshot; the next poll retries.
            } finally {
                refreshInFlight = false;
                if (alive && refreshQueued) {
                    refreshQueued = false;
                    void refresh();
                }
            }
        };
        void refresh();
        const stopPolling = startVisibleInterval(() => { void refresh(); }, SUBAGENTS_POLL_MS);
        let off: (() => void) | undefined;
        try {
            off = onCodingWorkbenchStepsNudge(() => { void refresh(); });
        } catch {
            off = undefined;
        }
        return () => {
            alive = false;
            stopPolling();
            if (typeof off === "function") off();
        };
    }, [path]);

    useEffect(() => () => {
        if (timer.current != null) window.clearTimeout(timer.current);
    }, []);

    const rows = useMemo(() => sortSubAgentRows(children), [children]);
    const { activeCount, failedCount } = useMemo(() => {
        let active = 0;
        let failed = 0;
        for (const row of rows) {
            const status = String(row.status || "");
            if (subAgentStatusActive(status)) active++;
            else if (status === "failed") failed++;
        }
        return { activeCount: active, failedCount: failed };
    }, [rows]);
    const open = rows.length > 0 && (hovered || focused);

    const closePopover = () => {
        if (timer.current != null) {
            window.clearTimeout(timer.current);
            timer.current = null;
        }
        setHovered(false);
        setFocused(false);
    };
    const showList = () => {
        if (rows.length === 0) return;
        if (timer.current != null) {
            window.clearTimeout(timer.current);
            timer.current = null;
        }
        setHovered(true);
    };
    const hideList = () => {
        if (timer.current != null) window.clearTimeout(timer.current);
        const tickFn = () => {
            timer.current = null;
            if (hoverRef.current?.matches(":hover")) {
                timer.current = window.setTimeout(tickFn, 120);
                return;
            }
            setHovered(false);
        };
        timer.current = window.setTimeout(tickFn, 120);
    };

    useCapcFloatingRoom(open, () => {
        const el = hoverRef.current;
        if (!el) return null;
        return el.offsetParent instanceof HTMLElement ? el.offsetParent : el;
    });

    if (!path || rows.length === 0) return null;

    const toggleRow = (childTaskID: string) => {
        setExpandedRows((prev) => {
            const next = new Set(prev);
            if (next.has(childTaskID)) next.delete(childTaskID);
            else next.add(childTaskID);
            return next;
        });
    };

    const chipLabel = activeCount > 0
        ? localizeText(lang, "Active", "活跃中", "活躍中")
        : localizeText(lang, "Subagents", "子代理", "子代理");
    // The hover title carries the shape of the list; a failure is the one
    // fact worth naming before the popover opens.
    const toggleTitle = failedCount > 0
        ? localizeText(
            lang,
            `${rows.length} coding subagent(s), ${failedCount} failed — click to open list, hover to preview`,
            `${rows.length} 个编程子代理，${failedCount} 个失败 — 点击查看列表，悬停快速预览`,
            `${rows.length} 個編程子代理，${failedCount} 個失敗 — 點擊查看列表，懸停快速預覽`,
        )
        : localizeText(lang, "Click to open subagent list, hover to preview", "点击查看子代理列表，悬停快速预览", "點擊查看子代理列表，懸停快速預覽");
    const catalogLabel = localizeText(lang, "Subagents", "子代理列表", "子代理列表");
    const stopLabel = localizeText(lang, "Stop", "停止", "停止");
    const stopTitle = localizeText(lang, "Stop this subagent", "停止这个子代理", "停止這個子代理");
    const detailStepsLabel = localizeText(lang, "Recent steps", "最近步骤", "最近步驟");
    const detailChangedLabel = localizeText(lang, "Changed files", "变更文件", "變更檔案");
    const detailExploredLabel = localizeText(lang, "Files explored", "探索文件", "探索檔案");
    const stepSearchLabel = localizeText(lang, "search", "搜索", "搜尋");
    const stepCommandLabel = localizeText(lang, "cmd", "命令", "命令");
    const visibleRows = expanded ? rows : (() => {
        let finished = 0;
        return rows.filter((row) => {
            if (!TERMINAL_SUBAGENT_STATUSES.has(String(row.status || ""))) return true;
            finished += 1;
            return finished <= COLLAPSED_FINISHED_ROWS;
        });
    })();
    const hiddenCount = rows.length - visibleRows.length;

    // The footer row carries the catalog name, so it must DO what it says:
    // with a preview target it opens the catalog tab; without one it falls
    // back to expanding the in-popover history (no preview pane to open).
    const catalogFooterProps: ButtonHTMLAttributes<HTMLButtonElement> = onOpenCatalog
        ? {
            title: localizeText(lang, "Open subagent list in the preview pane", "在预览区打开子代理列表", "在預覽區打開子代理列表"),
            onMouseDown: (event) => { event.preventDefault(); },
            onClick: () => {
                closePopover();
                onOpenCatalog();
            },
        }
        : {
            "aria-expanded": expanded,
            onClick: () => setExpanded((value) => !value),
        };

    const stop = async (childTaskID: string) => {
        if (!path || stopping) return;
        setStopping(childTaskID);
        try {
            await StopCodingSessionChild(path, childTaskID);
        } catch {
            // The poll reflects the durable outcome; a failed stop stays visible.
        } finally {
            setStopping(null);
        }
    };

    const renderFileChips = (files: string[] | undefined, kind: "change" | "explored", totalCount?: number) => {
        if (!files || files.length === 0) return null;
        const visible = files.slice(0, DETAIL_FILES_MAX);
        // Explored lists are display-capped server-side; the label count is
        // the child's full read count so a heavy explorer does not understate.
        const labelCount = kind === "explored" && totalCount && totalCount > files.length ? totalCount : files.length;
        return (
            <div className="capc-sub-file-group">
                <div className="capc-sub-detail-label">{kind === "change" ? detailChangedLabel : detailExploredLabel}{labelCount > visible.length ? ` · ${labelCount}` : ""}</div>
                <div className="capc-sub-file-chips">
                    {visible.map((file) => (
                        <button
                            key={file}
                            type="button"
                            className="capc-sub-file-chip"
                            data-testid="coding-subagents-file"
                            data-file-kind={kind}
                            title={file}
                            disabled={!onOpenFile}
                            onClick={onOpenFile ? () => onOpenFile(file) : undefined}
                        >
                            {file}
                        </button>
                    ))}
                    {labelCount > visible.length && <span className="capc-sub-detail-more">+{labelCount - visible.length}</span>}
                </div>
            </div>
        );
    };

    const renderRowDetail = (row: SubAgentRow) => {
        const counts = subAgentCountsLine(lang, row);
        const steps = row.steps || [];
        const visibleSteps = steps.slice(-DETAIL_STEPS_MAX);
        const earlierSteps = steps.length - visibleSteps.length;
        const hasFiles = (row.files_modified?.length || 0) + (row.files_created?.length || 0) + (row.files_read?.length || 0) > 0;
        if (!counts && steps.length === 0 && !hasFiles) return null;
        return (
            <div className="capc-sub-detail" data-testid={`coding-subagents-detail-${row.child_task_id}`}>
                {counts ? <div className="capc-sub-detail-label">{counts}</div> : null}
                {visibleSteps.length > 0 && (
                    <div className="capc-sub-step-group">
                        <div className="capc-sub-detail-label">{detailStepsLabel}</div>
                        <div className="capc-sub-steps">
                            {earlierSteps > 0 && <div className="capc-sub-detail-more">… +{earlierSteps}</div>}
                            {visibleSteps.map((step, index) => (
                                <div
                                    key={`${step.seq || index}-${step.label}`}
                                    className="capc-sub-step"
                                    data-testid="coding-subagents-step"
                                    data-step-kind={step.kind}
                                    data-step-ok={step.ok ? "true" : "false"}
                                    title={step.label}
                                >
                                    <span className="capc-sub-step-kind">{step.kind === "command" ? stepCommandLabel : stepSearchLabel}</span>
                                    <span className="capc-sub-step-label">{step.label}</span>
                                    <span aria-hidden="true" className={"capc-sub-step-mark" + (step.ok ? "" : " is-bad")}>{step.ok ? "✓" : "×"}</span>
                                </div>
                            ))}
                        </div>
                    </div>
                )}
                {(row.files_modified?.length || row.files_created?.length) ? (
                    <div className="capc-sub-file-group-wrap">
                        {renderFileChips(Array.from(new Set([...(row.files_modified || []), ...(row.files_created || [])])), "change")}
                    </div>
                ) : null}
                {row.files_read?.length ? renderFileChips(row.files_read, "explored", row.read_count) : null}
            </div>
        );
    };

    const icon = (
        <span aria-hidden="true" className="capc-subs-icon" style={{ color: chrome.accentStrong }}>
            <svg viewBox="0 0 16 16" width="15" height="15">
                <rect x="1.5" y="3" width="13" height="10" rx="4.5" fill="currentColor" opacity="0.16" />
                <rect x="1.5" y="3" width="13" height="10" rx="4.5" fill="none" stroke="currentColor" strokeWidth="1.35" />
                <circle cx="5.9" cy="8" r="1.4" fill="currentColor" />
                <circle cx="10.1" cy="8" r="1.4" fill="currentColor" />
            </svg>
        </span>
    );

    return (
        <div
            ref={hoverRef}
            className={"capc-subs" + (open ? " capc-open" : "")}
            data-testid="coding-subagents-chip"
            onMouseEnter={showList}
            onMouseLeave={hideList}
            onFocus={() => setFocused(true)}
            onBlur={(event) => {
                if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
                    setFocused(false);
                }
            }}
        >
            <button
                type="button"
                className="capc-subs-toggle"
                data-testid="coding-subagents-toggle"
                aria-expanded={open}
                aria-controls="coding-subagents-body"
                title={toggleTitle}
                onMouseDown={(event) => { event.preventDefault(); }}
                onClick={() => {
                    if (onOpenCatalog) {
                        closePopover();
                        onOpenCatalog();
                    } else {
                        setFocused((value) => !value);
                    }
                }}
                onKeyDown={(event) => {
                    if (event.key !== "Escape") return;
                    event.preventDefault();
                    setFocused(false);
                    event.currentTarget.blur();
                }}
            >
                {icon}
                <span data-testid="coding-subagents-label" className="capc-subs-label">{chipLabel}</span>
                {activeCount > 0 && <span aria-hidden="true" className="capc-subs-live" />}
                <span
                    className={"capc-sub-count" + (failedCount > 0 ? " capc-sub-count-bad" : "")}
                    aria-hidden="true"
                >{activeCount > 0 ? activeCount : rows.length}</span>
                <span aria-hidden="true" className="capc-chevron">
                    <svg viewBox="0 0 16 16" width="14" height="14">
                        <path d="M4.6 6.4l3.4 3.4 3.4-3.4" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
                    </svg>
                </span>
            </button>
            <div className="capc-subs-popover">
                <div
                    id="coding-subagents-body"
                    data-testid="coding-subagents-body"
                    className="capc-popover-card"
                    aria-hidden={!open}
                    style={{ border: `1px solid ${chrome.border}`, background: chrome.surface, color: theme.text }}
                >
                    <div className="capc-files-title" style={{ color: chrome.accentStrong }}>{catalogLabel}</div>
                    <div ref={listScrollRef} className="capc-sub-rows" data-subagents-count={rows.length} data-subagents-tick={tick}>
                        {visibleRows.map((row) => {
                            const status = String(row.status || "");
                            const active = subAgentStatusActive(status);
                            const title = String(row.work || "").trim() || row.child_task_id;
                            const started = subAgentTimestamp(row.started_at);
                            const finished = subAgentTimestamp(row.finished_at);
                            const stoppable = active && (status === "running" || status === "admitted");
                            const hasDetail = subAgentRowHasDetail(row);
                            const rowOpen = hasDetail && expandedRows.has(row.child_task_id);
                            // The reason a child died sits directly under its
                            // row: a red dot + "失败 4:32" says THAT it died,
                            // the ledger's error= fact line says WHY.
                            const reason = subAgentErrorReason(row);
                            return (
                                <div className="capc-sub-item" key={row.child_task_id}>
                                    <div
                                        className="capc-sub-row"
                                        data-testid={`coding-subagents-row-${row.child_task_id}`}
                                        data-status={status}
                                        title={String(row.summary || "").trim() || title}
                                    >
                                        <span
                                            aria-hidden="true"
                                            className={"capc-sub-dot" + (active ? " is-active" : "") + (status === "failed" || status === "cancelled" ? " is-bad" : "")}
                                        />
                                        {onOpenChild ? (
                                            <button
                                                type="button"
                                                className="capc-sub-title capc-sub-open"
                                                data-testid={`coding-subagents-open-${row.child_task_id}`}
                                                title={localizeText(lang, "Show work process in the preview pane", "在预览区查看工作过程", "在預覽區查看工作過程")}
                                                onMouseDown={(event) => { event.preventDefault(); }}
                                                onClick={() => {
                                                    closePopover();
                                                    onOpenChild(row.child_task_id, title);
                                                }}
                                            >
                                                {title}
                                            </button>
                                        ) : (
                                            <span className="capc-sub-title">{title}</span>
                                        )}
                                        {active && started > 0 && (
                                            <span className="capc-sub-time" data-testid={`coding-subagents-elapsed-${row.child_task_id}`}>
                                                {localizeText(lang, "for", "已运行", "已運行")} {formatSubElapsed(Math.max(0, (tick || Date.now()) - started))}
                                            </span>
                                        )}
                                        {!active && finished > 0 && started > 0 && (
                                            <span className="capc-sub-time">
                                                {subAgentTerminalTimeLabel(lang, status, formatSubElapsed(finished - started))}
                                            </span>
                                        )}
                                        {!active && finished <= 0 && (
                                            <span className="capc-sub-time">{subAgentStatusLabel(lang, status)}</span>
                                        )}
                                        {stoppable && (
                                            <button
                                                type="button"
                                                className="capc-sub-stop"
                                                data-testid={`coding-subagents-stop-${row.child_task_id}`}
                                                disabled={stopping === row.child_task_id}
                                                title={stopTitle}
                                                onMouseDown={(event) => { event.preventDefault(); }}
                                                onClick={() => { void stop(row.child_task_id); }}
                                            >
                                                {stopLabel}
                                            </button>
                                        )}
                                        {hasDetail && (
                                            <button
                                                type="button"
                                                className="capc-sub-expand"
                                                data-testid={`coding-subagents-expand-${row.child_task_id}`}
                                                aria-expanded={rowOpen}
                                                aria-controls={`coding-subagents-detail-${row.child_task_id}`}
                                                title={localizeText(lang, "Show steps and files", "查看步骤与文件", "查看步驟與檔案")}
                                                onMouseDown={(event) => { event.preventDefault(); }}
                                                onClick={() => toggleRow(row.child_task_id)}
                                            >
                                                <span aria-hidden="true" className={"capc-chevron" + (rowOpen ? " capc-chevron-open" : "")}>›</span>
                                            </button>
                                        )}
                                    </div>
                                    {!active && reason && (
                                        <div
                                            className="capc-sub-error"
                                            data-testid={`coding-subagents-error-${row.child_task_id}`}
                                            title={reason}
                                        >
                                            {reason}
                                        </div>
                                    )}
                                    {rowOpen && renderRowDetail(row)}
                                </div>
                            );
                        })}
                        {hiddenCount > 0 && (
                            onOpenCatalog ? (
                                // The overflow marker answers to a click: with
                                // the expand toggle retired on this path, the
                                // catalog is where the hidden rows live.
                                <button
                                    type="button"
                                    className="capc-sub-row capc-sub-row--more"
                                    data-testid="coding-subagents-more"
                                    title={localizeText(lang, "Open the full subagent list", "在子代理列表中查看全部", "在子代理列表中查看全部")}
                                    onMouseDown={(event) => { event.preventDefault(); }}
                                    onClick={() => {
                                        closePopover();
                                        onOpenCatalog();
                                    }}
                                >
                                    <span className="capc-sub-time">… +{hiddenCount}</span>
                                </button>
                            ) : (
                                <div className="capc-sub-row capc-sub-row--more">
                                    <span className="capc-sub-time">… +{hiddenCount}</span>
                                </div>
                            )
                        )}
                    </div>
                    <button
                        type="button"
                        className="capc-subs-catalog"
                        data-testid="coding-subagents-catalog"
                        {...catalogFooterProps}
                    >
                        <span className="capc-sub-title">{catalogLabel}</span>
                        <span className="capc-sub-count">{rows.length}</span>
                        <span aria-hidden="true" className="capc-chevron">›</span>
                    </button>
                </div>
            </div>
        </div>
    );
});

/**
 * Preview-pane views for the coding-subagent tabs: the 子智能体目录 catalog
 * (every ledger child of the session, ended first-line results + running
 * ones) and one child's output (durable summary + the in-memory trail the
 * chip's detail already shows). Both are VIRTUAL documents — CodePreviewPanel
 * mounts them for `subagentCatalog` / `subagentOutput` CodeFile flags and the
 * pane never reads a disk path. Like the chip, they poll
 * GetCodingSessionChildren every 2s; opening a child from here goes through
 * subagentPreviewNav so the panel owns the tab.
 */
import { memo, useEffect, useMemo, useState } from "react";
import { GetCodingSessionChildren, StopCodingSessionChild } from "../../../wailsjs/go/main/App";
import { startVisibleInterval } from "../../utils/visibleInterval";
import { localizeText } from "./aiAssistantI18n";
import type { CodePreviewTheme } from "./FileTabBar";
import { MarkdownPreview } from "./CodePreviewMarkdown";
import { subAgentErrorReason, subAgentRowDescription, subAgentRowsEqual, subAgentStatusLabel, subAgentTerminalTimeLabel, TERMINAL_SUBAGENT_STATUSES, type SubAgentRow } from "./CodingSubAgentsChip";
import { openSubagentPreviewTab } from "./subagentPreviewNav";
import { onCodingWorkbenchStepsNudge } from "./codingWorkbenchStepsBus";

const SUBAGENTS_POLL_MS = 2000;
const EMPTY_SUBAGENT_ROWS: SubAgentRow[] = [];
const ACTIVE_SUBAGENT_STATUSES = new Set(["admitted", "running", "waiting_review", "interrupted"]);


function subAgentTimestamp(value: string | undefined): number {
    const parsed = Date.parse(String(value || ""));
    return Number.isNaN(parsed) ? 0 : parsed;
}

function sortSubAgentRows(rows: SubAgentRow[]): SubAgentRow[] {
    return rows.slice().sort((left, right) => {
        const leftActive = ACTIVE_SUBAGENT_STATUSES.has(String(left.status || ""));
        const rightActive = ACTIVE_SUBAGENT_STATUSES.has(String(right.status || ""));
        if (leftActive !== rightActive) return leftActive ? -1 : 1;
        if (leftActive) {
            return subAgentTimestamp(right.started_at) - subAgentTimestamp(left.started_at);
        }
        return subAgentTimestamp(right.finished_at) - subAgentTimestamp(left.finished_at);
    });
}

function formatSubElapsed(ms: number): string {
    const total = Math.max(0, Math.floor(ms / 1000));
    const hours = Math.floor(total / 3600);
    const minutes = Math.floor((total % 3600) / 60);
    const seconds = total % 60;
    if (hours > 0) return `${hours}:${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")}`;
    return `${minutes}:${String(seconds).padStart(2, "0")}`;
}

function subAgentWhenLabel(lang: string | undefined, row: SubAgentRow, now: number): string {
    const finished = subAgentTimestamp(row.finished_at);
    if (finished > 0) {
        const minutes = Math.max(1, Math.round((now - finished) / 60000));
        if (minutes < 60) return localizeText(lang, `${minutes}m ago`, `${minutes} 分钟前`, `${minutes} 分鐘前`);
        const hours = Math.round(minutes / 60);
        return localizeText(lang, `${hours}h ago`, `${hours} 小时前`, `${hours} 小時前`);
    }
    const started = subAgentTimestamp(row.started_at);
    if (started > 0) {
        return localizeText(lang, "for", "已运行", "已運行") + " " + formatSubElapsed(Math.max(0, now - started));
    }
    return subAgentStatusLabel(lang, String(row.status || ""));
}

/** One poll per view instance: the chip owns its own; the pane's virtual
 *  documents are independent documents and may outlive a popover hover.
 *  `loaded` separates "first refresh landed" from the ticking clock so a
 *  terminal view (no elapsed timer, no relative labels) can skip the 2s
 *  re-render — the summary markdown is parsed once and stays put. */
function useCodingSessionChildrenPoll(projectPath: string, tickWhenTerminal: boolean): { rows: SubAgentRow[]; tick: number; loaded: boolean } {
    const [rows, setRows] = useState<SubAgentRow[]>([]);
    const [tick, setTick] = useState(0);
    const [loaded, setLoaded] = useState(false);
    useEffect(() => {
        if (!projectPath) {
            setRows((prev) => (prev.length === 0 ? prev : EMPTY_SUBAGENT_ROWS));
            setLoaded(false);
            return;
        }
        let alive = true;
        let lastRows: SubAgentRow[] = EMPTY_SUBAGENT_ROWS;
        let hasLoaded = false;
        let refreshInFlight = false;
        let refreshQueued = false;
        let lastTickBucket = -1;
        const refresh = async () => {
            if (!alive) return;
            if (refreshInFlight) {
                refreshQueued = true;
                return;
            }
            refreshInFlight = true;
            try {
                const next = await GetCodingSessionChildren(projectPath);
                if (!alive) return;
                const list = Array.isArray(next) && next.length > 0 ? (next as SubAgentRow[]) : EMPTY_SUBAGENT_ROWS;
                if (!hasLoaded || !subAgentRowsEqual(lastRows, list)) {
                    lastRows = list;
                    setRows(list);
                }
                if (!hasLoaded) {
                    hasLoaded = true;
                    setLoaded(true);
                }
                // Only a view that displays a moving clock needs the 2s
                // re-render: running elapsed or minute-granularity labels.
                // Terminal catalog labels only change at minute boundaries, so
                // re-render them once a minute instead of every poll.
                if (tickWhenTerminal) {
                    const bucket = Math.floor(Date.now() / 60_000);
                    if (bucket !== lastTickBucket) {
                        lastTickBucket = bucket;
                        setTick(Date.now());
                    }
                } else if (list.some((row) => ACTIVE_SUBAGENT_STATUSES.has(String(row.status || "")))) {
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
        const off = onCodingWorkbenchStepsNudge(() => { void refresh(); });
        return () => {
            alive = false;
            stopPolling();
            if (typeof off === "function") off();
        };
    }, [projectPath, tickWhenTerminal]);
    return { rows, tick, loaded };
}

function statusDotClass(status: string): string {
    const active = ACTIVE_SUBAGENT_STATUSES.has(status);
    const bad = status === "failed" || status === "cancelled";
    return "csp-dot" + (active ? " is-active" : "") + (bad ? " is-bad" : "");
}

export const SubagentCatalogView = memo(function SubagentCatalogView({ lang, theme: t, projectPath }: { lang?: string; theme: CodePreviewTheme; projectPath?: string }) {
    const { rows, tick } = useCodingSessionChildrenPoll(String(projectPath || ""), true);
    const sorted = useMemo(() => sortSubAgentRows(rows), [rows]);
    const { endedCount, running, failedCount } = useMemo(() => {
        let ended = 0;
        let failed = 0;
        for (const row of sorted) {
            const status = String(row.status || "");
            if (TERMINAL_SUBAGENT_STATUSES.has(status)) ended++;
            if (status === "failed") failed++;
        }
        return { endedCount: ended, running: sorted.length - ended, failedCount: failed };
    }, [sorted]);
    const now = tick || Date.now();
    if (!projectPath) return null;
    return (
        <div className="csp-view" data-testid="subagent-catalog-view">
            <div className="csp-head" style={{ color: t.textMuted }}>
                <span>{localizeText(lang, "Subagents", "子代理列表", "子代理列表")}</span>
                <span className="csp-head-counts">
                    {localizeText(lang, "ended", "已结束", "已結束")} {endedCount}
                    {running > 0 && (
                        <span> · {localizeText(lang, "running", "运行中", "運行中")} {running}</span>
                    )}
                    {failedCount > 0 && (
                        <span className="csp-head-bad"> · {localizeText(lang, "failed", "失败", "失敗")} {failedCount}</span>
                    )}
                </span>
            </div>
            <div className="csp-rows">
                {sorted.map((row) => {
                    const status = String(row.status || "");
                    const bad = status === "failed" || status === "cancelled";
                    const title = String(row.work || "").trim() || row.child_task_id;
                    const summary = String(row.summary || "").trim();
                    const desc = subAgentRowDescription(row);
                    const when = subAgentWhenLabel(lang, row, now);
                    return (
                        <button
                            key={row.child_task_id}
                            type="button"
                            className="csp-row"
                            data-testid={`subagent-catalog-row-${row.child_task_id}`}
                            data-status={status}
                            title={summary || title}
                            onClick={() => openSubagentPreviewTab({ projectPath, childTaskID: row.child_task_id, title })}
                        >
                            <span aria-hidden="true" className={statusDotClass(status)} />
                            <span className="csp-row-text">
                                <span className="csp-row-title">{title}</span>
                                {desc && <span className={"csp-row-desc" + (bad ? " is-bad" : "")}>{desc}</span>}
                            </span>
                            <span className={"csp-row-time" + (bad ? " is-bad" : "")}>
                                {bad ? `${subAgentStatusLabel(lang, status)} · ${when}` : when}
                            </span>
                        </button>
                    );
                })}
                {sorted.length === 0 && (
                    <div className="csp-empty">{localizeText(lang, "No subagents yet", "暂无子代理", "暫無子代理")}</div>
                )}
            </div>
        </div>
    );
});

export const SubagentOutputView = memo(function SubagentOutputView({ lang, theme: t, projectPath, childTaskID }: { lang?: string; theme: CodePreviewTheme; projectPath?: string; childTaskID: string }) {
    // tickWhenTerminal=false: a finished child's view is static (done-in from
    // timestamps); only a running one needs the 2s clock, which the hook
    // grants through its active-rows gate.
    const { rows, tick, loaded } = useCodingSessionChildrenPoll(String(projectPath || ""), false);
    const [stopping, setStopping] = useState(false);
    useEffect(() => { setStopping(false); }, [childTaskID]);
    const row = useMemo(() => rows.find((item) => item.child_task_id === childTaskID), [rows, childTaskID]);
    const steps = useMemo(() => row?.steps || [], [row?.steps]);
    const files = useMemo(() => [
        ...(row?.files_modified || []).map((path) => ({ kind: "modified", path })),
        ...(row?.files_created || []).map((path) => ({ kind: "created", path })),
        ...(row?.files_read || []).map((path) => ({ kind: "read", path })),
    ], [row?.files_modified, row?.files_created, row?.files_read]);
    if (!projectPath) return null;
    if (!row) {
        return (
            <div className="csp-view" data-testid="subagent-output-view">
                <div className="csp-head" style={{ color: t.textMuted }}>
                    <button
                        type="button"
                        className="csp-back"
                        data-testid="subagent-output-back"
                        onClick={() => openSubagentPreviewTab({ projectPath })}
                    >
                        ← {localizeText(lang, "Subagents", "子代理列表", "子代理列表")}
                    </button>
                </div>
                <div className="csp-empty">
                    {loaded
                        ? localizeText(lang, "This subagent is no longer listed. Open the subagent list for its durable result.", "该子代理已不在列表中。可在子代理列表中查看其持久结果。", "該子代理已不在列表中。可在子代理列表中查看其持久結果。")
                        : localizeText(lang, "Loading subagent…", "正在加载子代理…", "正在載入子代理…")}
                </div>
            </div>
        );
    }
    const status = String(row.status || "");
    const active = ACTIVE_SUBAGENT_STATUSES.has(status);
    const stoppable = active && (status === "running" || status === "admitted");
    const started = subAgentTimestamp(row.started_at);
    const finished = subAgentTimestamp(row.finished_at);
    const title = String(row.work || "").trim() || row.child_task_id;
    const summary = String(row.summary || "").trim();
    const reason = !active ? subAgentErrorReason(row) : "";
    const counts: string[] = [];
    if ((row.search_count || 0) > 0) counts.push(localizeText(lang, `searched ${row.search_count}×`, `已搜索 ${row.search_count} 次`, `已搜索 ${row.search_count} 次`));
    if ((row.command_count || 0) > 0) counts.push(localizeText(lang, `ran ${row.command_count}×`, `已运行 ${row.command_count} 次`, `已運行 ${row.command_count} 次`));
    if ((row.read_count || 0) > 0) counts.push(localizeText(lang, `read ${row.read_count}×`, `已读取 ${row.read_count} 次`, `已讀取 ${row.read_count} 次`));
    const stepSearchLabel = localizeText(lang, "search", "搜索", "搜尋");
    const stepCommandLabel = localizeText(lang, "cmd", "命令", "命令");
    const stopChild = async () => {
        if (stopping) return;
        setStopping(true);
        try {
            await StopCodingSessionChild(projectPath, row.child_task_id);
        } catch {
            // Next poll reflects durable outcome.
        } finally {
            setStopping(false);
        }
    };
    return (
        <div className="csp-view" data-testid="subagent-output-view">
            <div className="csp-head" style={{ color: t.textMuted }}>
                <button
                    type="button"
                    className="csp-back"
                    data-testid="subagent-output-back"
                    onClick={() => openSubagentPreviewTab({ projectPath })}
                >
                    ← {localizeText(lang, "Subagents", "子代理列表", "子代理列表")}
                </button>
                <span className="csp-head-status">
                    <span aria-hidden="true" className={statusDotClass(status)} />
                    <span data-testid="subagent-output-status">{subAgentStatusLabel(lang, status)}</span>
                    {active && started > 0 && (
                        <span>{localizeText(lang, "for", "已运行", "已運行")} {formatSubElapsed(Math.max(0, (tick || Date.now()) - started))}</span>
                    )}
                    {!active && finished > 0 && started > 0 && (
                        <span>{subAgentTerminalTimeLabel(lang, status, formatSubElapsed(finished - started))}</span>
                    )}
                    {stoppable && (
                        <button
                            type="button"
                            className="csp-stop"
                            data-testid="subagent-output-stop"
                            disabled={stopping}
                            onClick={() => { void stopChild(); }}
                        >
                            {localizeText(lang, "Stop", "停止", "停止")}
                        </button>
                    )}
                </span>
            </div>
            <div className="csp-title" data-testid="subagent-output-title">{title}</div>
            {reason && (
                <div className="csp-error" data-testid="subagent-output-error" title={reason}>{reason}</div>
            )}
            {counts.length > 0 && (
                <div className="csp-counts" style={{ color: t.textMuted }}>{counts.join(" · ")}</div>
            )}
            {steps.length > 0 && (
                <div className="csp-section">
                    <div className="csp-section-label" style={{ color: t.textMuted }}>
                        {localizeText(lang, "Work process", "工作过程", "工作過程")}
                    </div>
                    <div className="csp-steps" data-testid="subagent-output-steps">
                        {steps.map((step, index) => (
                            <div key={`${step.seq || index}-${step.label}`} className="csp-step" data-step-kind={step.kind} data-step-ok={step.ok ? "true" : "false"} title={step.label}>
                                <span aria-hidden="true" className={"csp-step-kind " + (step.kind === "search" ? "is-search" : "is-command")}>
                                    {step.kind === "search" ? stepSearchLabel : stepCommandLabel}
                                </span>
                                <span className="csp-step-label">{step.label}</span>
                                <span aria-hidden="true" className={"csp-step-mark" + (step.ok ? "" : " is-bad")}>{step.ok ? "✓" : "×"}</span>
                            </div>
                        ))}
                    </div>
                </div>
            )}
            {files.length > 0 && (
                <div className="csp-section">
                    <div className="csp-section-label" style={{ color: t.textMuted }}>
                        {localizeText(lang, "Files", "涉及文件", "涉及檔案")}
                    </div>
                    <div className="csp-files" data-testid="subagent-output-files">
                        {files.map(({ kind, path }) => (
                            <span key={`${kind}-${path}`} className="csp-file" data-file-kind={kind} title={path}>
                                <span className={"csp-file-kind is-" + kind}>
                                    {kind === "modified"
                                        ? localizeText(lang, "MOD", "修改", "修改")
                                        : kind === "created"
                                            ? localizeText(lang, "NEW", "新建", "新建")
                                            : localizeText(lang, "READ", "读取", "讀取")}
                                </span>
                                <span className="csp-file-path">{path}</span>
                            </span>
                        ))}
                    </div>
                </div>
            )}
            <div className="csp-section">
                <div className="csp-section-label" style={{ color: t.textMuted }}>
                    {localizeText(lang, "Summary", "输出摘要", "輸出摘要")}
                </div>
                {summary ? (
                    <div className="csp-summary">
                        <MarkdownishSummary text={summary} theme={t} />
                    </div>
                ) : (
                    <div className="csp-empty">
                        {active
                            ? localizeText(lang, "Running — the durable result lands here when the child finishes.", "运行中——子代理结束后持久结果会出现在这里。", "運行中——子代理結束後持久結果會出現在這裡。")
                            : localizeText(lang, "No durable result was recorded.", "没有记录到持久结果。", "沒有記錄到持久結果。")}
                    </div>
                )}
            </div>
        </div>
    );
});

/** The durable summary is model prose; render it as markdown like the chat
 *  does, without any link handling (child results never carry repo links). */
function MarkdownishSummary({ text, theme: t }: { text: string; theme: CodePreviewTheme }) {
    return <MarkdownPreview content={text} theme={t} />;
}

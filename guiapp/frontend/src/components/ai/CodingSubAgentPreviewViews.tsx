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
import { useEffect, useMemo, useState } from "react";
import { GetCodingSessionChildren } from "../../../wailsjs/go/main/App";
import { localizeText } from "./aiAssistantI18n";
import type { CodePreviewTheme } from "./FileTabBar";
import { MarkdownPreview } from "./CodePreviewMarkdown";
import { subAgentRowDescription, subAgentStatusLabel, subAgentTerminalTimeLabel, TERMINAL_SUBAGENT_STATUSES } from "./CodingSubAgentsChip";
import { openSubagentPreviewTab } from "./subagentPreviewNav";
import { onCodingWorkbenchStepsNudge } from "./codingWorkbenchStepsBus";

const SUBAGENTS_POLL_MS = 2000;
const ACTIVE_SUBAGENT_STATUSES = new Set(["admitted", "running", "waiting_review", "interrupted"]);

interface SubAgentRow {
    child_task_id: string;
    work?: string;
    status: string;
    created_at?: string;
    started_at?: string;
    finished_at?: string;
    summary?: string;
    steps?: Array<{ kind: string; label: string; ok: boolean; seq?: number }>;
    files_read?: string[];
    files_modified?: string[];
    files_created?: string[];
    search_count?: number;
    command_count?: number;
    read_count?: number;
}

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
            setRows([]);
            setLoaded(false);
            return;
        }
        let alive = true;
        let lastSnapshotKey = "";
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
                const list = Array.isArray(next) ? (next as SubAgentRow[]) : [];
                const snapshotKey = list.length === 0 ? "" : JSON.stringify(list);
                if (!hasLoaded || snapshotKey !== lastSnapshotKey) {
                    lastSnapshotKey = snapshotKey;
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
        const pollTimer = window.setInterval(() => {
            if (!document.hidden) void refresh();
        }, SUBAGENTS_POLL_MS);
        const off = onCodingWorkbenchStepsNudge(() => { void refresh(); });
        return () => {
            alive = false;
            window.clearInterval(pollTimer);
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

export function SubagentCatalogView({ lang, theme: t, projectPath }: { lang?: string; theme: CodePreviewTheme; projectPath?: string }) {
    const { rows, tick } = useCodingSessionChildrenPoll(String(projectPath || ""), true);
    const sorted = useMemo(() => sortSubAgentRows(rows), [rows]);
    const ended = sorted.filter((row) => TERMINAL_SUBAGENT_STATUSES.has(String(row.status || "")));
    const running = sorted.length - ended.length;
    const now = tick || Date.now();
    if (!projectPath) return null;
    return (
        <div className="csp-view" data-testid="subagent-catalog-view">
            <div className="csp-head" style={{ color: t.textMuted }}>
                <span>{localizeText(lang, "Subagent catalog", "子智能体目录", "子智能體目錄")}</span>
                <span className="csp-head-counts">
                    {localizeText(lang, "ended", "已结束", "已結束")} {ended.length}
                    {running > 0 && (
                        <span> · {localizeText(lang, "running", "运行中", "運行中")} {running}</span>
                    )}
                </span>
            </div>
            <div className="csp-rows">
                {sorted.map((row) => {
                    const status = String(row.status || "");
                    const title = String(row.work || "").trim() || row.child_task_id;
                    const summary = String(row.summary || "").trim();
                    const desc = subAgentRowDescription(row);
                    return (
                        <button
                            key={row.child_task_id}
                            type="button"
                            className="csp-row"
                            data-testid={`subagent-catalog-row-${row.child_task_id}`}
                            data-status={status}
                            title={summary || title}
                            onClick={() => openSubagentPreviewTab({ projectPath, childTaskID: row.child_task_id })}
                        >
                            <span aria-hidden="true" className={statusDotClass(status)} />
                            <span className="csp-row-text">
                                <span className="csp-row-title">{title}</span>
                                {desc && <span className="csp-row-desc">{desc}</span>}
                            </span>
                            <span className="csp-row-time">{subAgentWhenLabel(lang, row, now)}</span>
                        </button>
                    );
                })}
                {sorted.length === 0 && (
                    <div className="csp-empty">{localizeText(lang, "No subagents yet", "暂无子代理", "暫無子代理")}</div>
                )}
            </div>
        </div>
    );
}

export function SubagentOutputView({ lang, theme: t, projectPath, childTaskID }: { lang?: string; theme: CodePreviewTheme; projectPath?: string; childTaskID: string }) {
    // tickWhenTerminal=false: a finished child's view is static (done-in from
    // timestamps); only a running one needs the 2s clock, which the hook
    // grants through its active-rows gate.
    const { rows, tick, loaded } = useCodingSessionChildrenPoll(String(projectPath || ""), false);
    const row = rows.find((item) => item.child_task_id === childTaskID);
    if (!projectPath) return null;
    if (!row) {
        return (
            <div className="csp-view" data-testid="subagent-output-view">
                <div className="csp-empty">
                    {loaded
                        ? localizeText(lang, "This subagent is no longer listed. Open the catalog for its durable result.", "该子代理已不在列表中。可在子智能体目录中查看其持久结果。", "該子代理已不在列表中。可在子智能體目錄中查看其持久結果。")
                        : localizeText(lang, "Loading subagent…", "正在加载子代理…", "正在載入子代理…")}
                </div>
            </div>
        );
    }
    const status = String(row.status || "");
    const active = ACTIVE_SUBAGENT_STATUSES.has(status);
    const started = subAgentTimestamp(row.started_at);
    const finished = subAgentTimestamp(row.finished_at);
    const summary = String(row.summary || "").trim();
    // The backend already trims to the latest trail window; showing the LAST
    // 8 keeps this view consistent with the chip's expanded row detail.
    const steps = (row.steps || []).slice(-8);
    const files = [
        ...(row.files_modified || []).map((path) => ({ kind: "modified", path })),
        ...(row.files_created || []).map((path) => ({ kind: "created", path })),
        ...(row.files_read || []).map((path) => ({ kind: "read", path })),
    ].slice(0, 12);
    const counts: string[] = [];
    if ((row.search_count || 0) > 0) counts.push(localizeText(lang, `searched ${row.search_count}×`, `已搜索 ${row.search_count} 次`, `已搜索 ${row.search_count} 次`));
    if ((row.command_count || 0) > 0) counts.push(localizeText(lang, `ran ${row.command_count}×`, `已运行 ${row.command_count} 次`, `已運行 ${row.command_count} 次`));
    if ((row.read_count || 0) > 0) counts.push(localizeText(lang, `read ${row.read_count}×`, `已读取 ${row.read_count} 次`, `已讀取 ${row.read_count} 次`));
    return (
        <div className="csp-view" data-testid="subagent-output-view">
            <div className="csp-head" style={{ color: t.textMuted }}>
                <span aria-hidden="true" className={statusDotClass(status)} />
                <span data-testid="subagent-output-status">{subAgentStatusLabel(lang, status)}</span>
                {active && started > 0 && (
                    <span>{localizeText(lang, "for", "已运行", "已運行")} {formatSubElapsed(Math.max(0, (tick || Date.now()) - started))}</span>
                )}
                {!active && finished > 0 && started > 0 && (
                    <span>{subAgentTerminalTimeLabel(lang, status, formatSubElapsed(finished - started))}</span>
                )}
            </div>
            {counts.length > 0 && (
                <div className="csp-counts" style={{ color: t.textMuted }}>{counts.join(" · ")}</div>
            )}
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
            {steps.length > 0 && (
                <div className="csp-steps" data-testid="subagent-output-steps">
                    {steps.map((step, index) => (
                        <div key={`${step.seq || index}-${step.label}`} className="csp-step" data-step-kind={step.kind} data-step-ok={step.ok ? "true" : "false"}>
                            <span aria-hidden="true" className={"csp-step-kind " + (step.kind === "search" ? "is-search" : "is-command")}>
                                {step.kind === "search" ? "🔍" : "$"}
                            </span>
                            <span className="csp-step-label">{step.label}</span>
                        </div>
                    ))}
                </div>
            )}
            {files.length > 0 && (
                <div className="csp-files" data-testid="subagent-output-files">
                    {files.map(({ kind, path }) => (
                        <span key={`${kind}-${path}`} className="csp-file" data-file-kind={kind}>{path}</span>
                    ))}
                </div>
            )}
        </div>
    );
}

/** The durable summary is model prose; render it as markdown like the chat
 *  does, without any link handling (child results never carry repo links). */
function MarkdownishSummary({ text, theme: t }: { text: string; theme: CodePreviewTheme }) {
    return <MarkdownPreview content={text} theme={t} />;
}

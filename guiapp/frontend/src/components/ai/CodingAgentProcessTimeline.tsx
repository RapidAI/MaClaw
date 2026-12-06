import React, { Fragment } from "react";
import { localizeText } from "../../i18n";
import { cutAtRune } from "../../utils/textClip";
import { startVisibleInterval } from "../../utils/visibleInterval";
import type { Theme } from "./aiAssistantPanelTheme";
import { codingThoughtTextIsBlank } from "./assistantLiveActivity";
import { CodingAgentThinkingTimelineItem } from "./CodingAgentThinkingTimelineItem";
import { CodingAgentProcessChevron, CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import { isTranscriptToolCallText, parseAssistantToolStatus, sessionToolIconKind } from "./assistantToolCall";
import {
    CodingAgentTimelineProgressItem,
    codingAgentProcessSummaryText,
    codingProcessDiffCheckDisplay,
    codingProcessTimelineVisibility,
    parseCodingAgentProgress,
    type CodingAgentProcessSummaryItem,
    type CodingProcessTimelineVisibility,
} from "./CodingAgentProgressStatus";
import type { CodingAgentTimelineItem } from "./useAIAssistant";

function rowStartMs(item: CodingAgentTimelineItem | undefined): number {
    const started = item?.startedAt || 0;
    if (started > 0) return started;
    return item?.timestamp || 0;
}

function thoughtDurationMs(
    items: CodingAgentTimelineItem[],
    index: number,
    hidden: ReadonlySet<number>,
): number | undefined {
    const start = rowStartMs(items[index]);
    if (start <= 0) return undefined;
    for (let next = index + 1; next < items.length; next++) {
        if (hidden.has(next)) continue;
        const item = items[next];
        if (item?.kind === "thinking" && codingThoughtTextIsBlank(item.content)) continue;
        const stamp = rowStartMs(item);
        if (stamp > start) return stamp - start;
    }
    return undefined;
}

const EMPTY_TIMELINE_VISIBILITY: CodingProcessTimelineVisibility = {
    hidden: new Set<number>(),
    notes: new Map<number, string>(),
};

/** Longest tool operand a row shows before it ellipsises. */
const TOOL_ROW_OBJECT_MAX = 88;

/**
 * The goal of the round. A coding turn states it in its task status, so the
 * trail can name what it works on before the process starts.
 *
 * Only a coding event names the round — a styled tool row does not — so the
 * scan skips those rows instead of spending its budget on them. The row
 * budget keeps a long trail from paying a JSON parse per row on every
 * render.
 */
const GOAL_SCAN_ROWS = 12;

function codingProcessTimelineGoal(items: CodingAgentTimelineItem[]): string {
    let fallback = "";
    let scanned = 0;
    for (const item of items) {
        if (item.kind !== "progress" || !item.content) continue;
        // A styled tool row does not name the round, so it does not spend
        // the budget: the goal event behind a head of tool rows is still
        // found. Only a coding event costs a JSON parse.
        if (!item.content.startsWith("Coding Agent")) continue;
        if (scanned >= GOAL_SCAN_ROWS) break;
        scanned += 1;
        const progress = parseCodingAgentProgress(item.content);
        if (!progress) continue;
        const title = (progress.title || "").trim();
        if (!title) continue;
        const event = (progress.event || "").trim().toLowerCase();
        if (event === "task_status" || !event) return title;
        if (!fallback) fallback = title;
    }
    return fallback;
}

/** The hover tooltip of the goal row. A long request is cut so the tooltip stays readable. */
const GOAL_TOOLTIP_MAX = 300;
/**
 * The goal row shows one line, but the request behind it can be huge — a
 * path dump runs to megabytes — and the row re-renders on every token flush.
 * The text that reaches the DOM is cut, so one long request cannot cost a
 * megabyte-sized text node per frame.
 */
const GOAL_TEXT_MAX = 600;

/** The hover tooltip of the goal row, cut so it stays readable. */
function codingProcessGoalTooltip(text: string): string {
    if (text.length <= GOAL_TOOLTIP_MAX) return text;
    return cutAtRune(text, GOAL_TOOLTIP_MAX) + "\u2026";
}

/**
 * The operand of a styled tool row: the command or the file the tool
 * touched. The tool name keeps its own column, so an empty detail leaves
 * the name alone.
 */
function codingProcessToolObjectText(detail: string): string {
    const line = (detail || "")
        .split(/\r?\n/)
        .map((part) => part.trim())
        .find(Boolean);
    if (!line) return "";
    // Cut without turning the whole line into an array of runes: the tool
    // rows re-render on every token flush.
    if (line.length <= TOOL_ROW_OBJECT_MAX) return line;
    return cutAtRune(line, TOOL_ROW_OBJECT_MAX - 1) + "\u2026";
}

/**
 * A styled tool row starts with the marker; a coding event never does. The
 * cheap head check keeps a long trail from parsing every row on every
 * render — the exact predicate still decides what the row paints.
 */
function isStyledToolRowText(content: string): boolean {
    const head = content.slice(0, 8).trimStart();
    return head.startsWith("工具") || head.toLowerCase().startsWith("tool");
}

/**
 * The newest styled tool row of a session turn. A session turn publishes the
 * line when the tool starts, so while the round is still in flight that row
 * is the call that runs now. The trail owns the tool rows, so the running
 * mark belongs here — the bubble's live ticker stays suppressed for a call
 * the trail already lists.
 */
function codingProcessRunningToolIndex(items: CodingAgentTimelineItem[], hidden: ReadonlySet<number>): number {
    for (let index = items.length - 1; index >= 0; index--) {
        if (hidden.has(index)) continue;
        const item = items[index];
        if (item.kind !== "progress" || !item.content) continue;
        if (!isStyledToolRowText(item.content)) continue;
        if (!isTranscriptToolCallText(item.content)) continue;
        return index;
    }
    return -1;
}

/**
 * One styled tool row of a session turn ("工具 · action (name)"). A coding
 * turn reports its tools as coding events, but a session turn sends only
 * these rows — without them the trail would lose every tool it ran.
 */
function CodingAgentTimelineToolRow({ content, running = false }: { content: string; running?: boolean }): React.ReactElement | null {
    const call = parseAssistantToolStatus(content);
    if (!call) return null;
    const iconKind = sessionToolIconKind(call) || "other";
    const verb = (call.action || call.name || "").trim();
    const object = codingProcessToolObjectText(call.detail);
    return (
        <div
            className="caps-process-row"
            data-testid="coding-agent-tool-row"
            data-tool-name={call.name}
            data-process-kind={iconKind}
            data-running={running ? "true" : undefined}
        >
            <span className="caps-process-icon" aria-hidden="true">
                <CodingAgentProcessIcon kind={iconKind} />
            </span>
            <span className="caps-process-body">
                <span className="caps-process-verb">{verb}</span>
                <span className="caps-process-tool-name">{call.name}</span>
                {object ? <span className="caps-process-object" title={object}>{object}</span> : null}
            </span>
            {running ? (
                <span className="caps-process-trail">
                    <span className="caps-process-live-dot" data-testid="coding-agent-process-live-dot" />
                </span>
            ) : null}
        </div>
    );
}

/**
 * A thought token must not reparse tool payloads. Visibility only changes
 * when a progress row's identity or content changes.
 */
function useCodingProcessTimelineVisibility(items: CodingAgentTimelineItem[]): CodingProcessTimelineVisibility {
    const cache = React.useRef<{ items: CodingAgentTimelineItem[]; visibility: CodingProcessTimelineVisibility } | null>(null);
    const cached = cache.current;
    if (items.length === 0) return EMPTY_TIMELINE_VISIBILITY;
    if (cached && sameSummaryInputs(cached.items, items)) return cached.visibility;
    const visibility = codingProcessTimelineVisibility(items);
    cache.current = { items, visibility };
    return visibility;
}

const SUMMARY_DURATION = /^(?:\d+(?:\.\d+)?ms|\d+(?:\.\d+)?s|\d+m(?: \d+s)?)$/;

/** Keep the elapsed time outside the ellipsis. The joined string stays the same. */
function splitProcessSummaryDuration(summary: string): { label: string; duration?: string } {
    if (SUMMARY_DURATION.test(summary)) return { label: "", duration: summary };
    const mark = " · ";
    const at = summary.lastIndexOf(mark);
    if (at < 0) return { label: summary };
    const tail = summary.slice(at + mark.length);
    if (!SUMMARY_DURATION.test(tail)) return { label: summary };
    return { label: summary.slice(0, at), duration: tail };
}

/**
 * True when a thought token does not change the summary. Progress rows are
 * compared by identity, so their payloads are not copied or parsed again.
 */
function sameSummaryInputs(prev: CodingAgentTimelineItem[], next: CodingAgentTimelineItem[]): boolean {
    if (prev.length !== next.length) return false;
    for (let index = 0; index < next.length; index++) {
        const before = prev[index];
        const after = next[index];
        if (before === after) continue;
        if (!before || before.kind !== after.kind || before.id !== after.id) return false;
        if (after.kind === "thinking") {
            if (codingThoughtTextIsBlank(before.content) !== codingThoughtTextIsBlank(after.content)) return false;
            continue;
        }
        if (before.content !== after.content || before.timestamp !== after.timestamp || before.startedAt !== after.startedAt) return false;
    }
    return true;
}

/**
 * The clock lives here so a one-second tick does not re-render the rows.
 * The list above owns whether the rows are open.
 */
function CodingAgentProcessSummaryBar({
    items,
    hiddenDiffUpdates,
    lang,
    live,
    thoughtLive,
    open,
    onToggle,
}: {
    items: CodingAgentTimelineItem[];
    hiddenDiffUpdates: ReadonlySet<number>;
    lang: string;
    live: boolean;
    /** False once the latest thought is no longer the live activity. */
    thoughtLive: boolean;
    open: boolean;
    onToggle: () => void;
}): React.ReactElement | null {
    const [nowMs, setNowMs] = React.useState(() => (live ? Date.now() : 0));
    React.useEffect(() => {
        if (!live) return undefined;
        // Relative-time tick: no point repainting while the window is hidden.
        return startVisibleInterval(() => setNowMs(Date.now()), 1000);
    }, [live]);
    const summaryCache = React.useRef<{ items: CodingAgentTimelineItem[]; lang: string; live: boolean; thoughtLive: boolean; second: number; summary: string } | null>(null);
    const second = live ? Math.floor(nowMs / 1000) : 0;
    const cached = summaryCache.current;
    let summary: string;
    if (cached && cached.lang === lang && cached.live === live && cached.thoughtLive === thoughtLive && cached.second === second && sameSummaryInputs(cached.items, items)) {
        summary = cached.summary;
    } else {
        const visible: CodingAgentProcessSummaryItem[] = [];
        for (let index = 0; index < items.length; index++) {
            if (hiddenDiffUpdates.has(index)) continue;
            const item = items[index];
            if (item.kind === "thinking" && codingThoughtTextIsBlank(item.content)) continue;
            visible.push({
                kind: item.kind,
                content: item.kind === "progress" ? item.content : "",
                timestamp: item.timestamp,
                startedAt: item.startedAt,
            });
        }
        summary = codingAgentProcessSummaryText(visible, lang, {
            live,
            thoughtLive,
            nowMs: live ? nowMs || Date.now() : undefined,
        });
        summaryCache.current = { items, lang, live, thoughtLive, second, summary };
    }
    if (!summary) return null;
    const summaryParts = splitProcessSummaryDuration(summary);
    return (
        <button
            type="button"
            className="caps-process-summary"
            data-testid="coding-agent-process-summary"
            aria-expanded={open}
            onClick={onToggle}
        >
            <span aria-hidden="true" className="assistant-reasoning-mark">
                <CodingAgentProcessIcon kind="brain" className="assistant-reasoning-mark-icon" />
            </span>
            <span className="caps-process-summary-main">
                {summaryParts.label ? <span className="caps-process-summary-text">{summaryParts.label}</span> : null}
                {summaryParts.duration ? <span className="caps-process-summary-time">{`${summaryParts.label ? " · " : ""}${summaryParts.duration}`}</span> : null}
                <span className="caps-process-summary-chevron" aria-hidden="true">
                    <CodingAgentProcessChevron />
                </span>
            </span>
        </button>
    );
}

/**
 * Flat coding-process list: a collapsible count line, then thought and tool rows.
 * Rows stay open while `live` is true (this turn is still streaming or busy).
 * An idle turn folds, including one whose answer body is still empty. The
 * count line stays, and a click opens the rows again. A later live edge
 * follows the turn; a click holds until that edge.
 */
export function CodingAgentProcessTimeline({
    items,
    theme,
    lang,
    lastThinkingIndex,
    liveLabel,
    liveObject,
    live = false,
    goalText,
}: {
    items: CodingAgentTimelineItem[];
    theme: Theme;
    lang: string;
    lastThinkingIndex: number;
    liveLabel?: string;
    liveObject?: string;
    /** True while this assistant turn is still in flight. */
    live?: boolean;
    /**
     * The request the person typed for this round. It names the goal
     * better than the trail's task title (a plan step, a rewritten
     * prompt), so it wins when it is there. An empty value falls back to
     * the title the trail itself carries.
     */
    goalText?: string;
}): React.ReactElement {
    // The tool rows stay listed. The summary line at the end is closing
    // information, not a switch that hides the process; the user can still
    // fold the rows away with it.
    const [folded, setFolded] = React.useState(false);
    const [seenLive, setSeenLive] = React.useState(live);
    // Follow the turn in this render. Waiting for the restart would build
    // every row once on the way down, then throw that tree away.
    let shown = !folded;
    if (live !== seenLive) {
        setSeenLive(live);
        // A live edge opens the rows again; the end of a turn keeps them.
        if (live) {
            setFolded(false);
            shown = true;
        }
    }
    const visibility = useCodingProcessTimelineVisibility(items);
    // While the round is in flight, the newest styled tool row is the call
    // that runs now. The trail owns the tool rows, so the running mark
    // belongs on the row instead of on a second copy in the bubble.
    const runningToolIndex = live ? codingProcessRunningToolIndex(items, visibility.hidden) : -1;
    // The sheen string is the thinking label only while this thought is the
    // current activity. "正在调用工具" and a dropped label are not thinking.
    const thoughtLive = lastThinkingIndex >= 0
        && liveLabel === localizeText(lang, "Thinking", "正在思考", "正在思考");
    // The goal names the round and stays put while the rows fold: a folded
    // trail still says what it was for. The user's own request wins over the
    // task title the trail carries; the title is the fallback for a round
    // that has no user row.
    const trailGoal = React.useMemo(() => codingProcessTimelineGoal(items), [items]);
    const goal = (goalText || "").trim() || trailGoal;
    // The row shows one line; the text behind it can be far longer.
    const goalLine = React.useMemo(() => {
        const cut = cutAtRune(goal, GOAL_TEXT_MAX);
        return cut.length < goal.length ? cut + "\u2026" : cut;
    }, [goal]);
    return (
        <div data-testid="coding-agent-interleaved-timeline" data-process-open={shown ? "true" : "false"}>
            {goal ? (
                <div className="caps-process-goal" data-testid="coding-agent-process-goal">
                    <span className="caps-process-goal-label">{localizeText(lang, "Goal", "目标", "目標")}</span>
                    <span className="caps-process-goal-text" title={codingProcessGoalTooltip(goal)}>{goalLine}</span>
                </div>
            ) : null}
            {shown ? items.map((item, index) => {
                if (visibility.hidden.has(index)) return null;
                const checkNote = visibility.notes.get(index);
                if (checkNote) {
                    return (
                        <div key={item.id} className="caps-process-note-line caps-process-note-line--failed" data-testid="coding-agent-diff-check">
                            {codingProcessDiffCheckDisplay(checkNote, lang)}
                        </div>
                    );
                }
                if (item.kind === "thinking" && codingThoughtTextIsBlank(item.content)) return null;
                const thoughtOwnsLive = index === lastThinkingIndex;
                return (
                    <Fragment key={item.id}>
                        {item.kind === "thinking"
                            ? (
                                <CodingAgentThinkingTimelineItem
                                    item={item}
                                    theme={theme}
                                    lang={lang}
                                    liveLabel={thoughtOwnsLive ? liveLabel : undefined}
                                    liveObject={thoughtOwnsLive ? liveObject : undefined}
                                    durationMs={thoughtDurationMs(items, index, visibility.hidden)}
                                />
                            )
                            // The cheap head check first: a coding event row
                            // is the common case and must not pay a parse.
                            : isStyledToolRowText(item.content) && isTranscriptToolCallText(item.content)
                                ? (
                                    // A session turn reports its tools as styled
                                    // rows. They carry no coding event, so the
                                    // progress feed would drop them.
                                    <CodingAgentTimelineToolRow content={item.content} running={index === runningToolIndex} />
                                )
                                : (
                                    <CodingAgentTimelineProgressItem
                                        id={item.id}
                                        content={item.content}
                                        timestamp={item.timestamp}
                                        theme={theme}
                                        lang={lang}
                                    />
                                )}
                    </Fragment>
                );
            }) : null}
            <CodingAgentProcessSummaryBar
                items={items}
                hiddenDiffUpdates={visibility.hidden}
                lang={lang}
                live={live}
                thoughtLive={thoughtLive}
                open={shown}
                onToggle={() => setFolded((value) => !value)}
            />
        </div>
    );
}

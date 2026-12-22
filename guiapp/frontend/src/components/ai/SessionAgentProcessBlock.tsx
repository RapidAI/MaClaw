import React from "react";
import { localizeText } from "../../i18n";
import type { Theme } from "./aiAssistantPanelTheme";
import { CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import { CodingAgentProcessRoundSummary } from "./CodingAgentProcessTimeline";
import { CodingAgentThinkingTimelineItem } from "./CodingAgentThinkingTimelineItem";
import { codingAgentRoundSummaryParts, type CodingProcessRoundCounts } from "./codingProcessRounds";
import {
    sessionProcessCallRows,
    sessionProcessCounts,
    sessionProcessThinkingPlan,
    type SessionProcessCallRow,
    type SessionProcessThinkingPlan,
    type SessionThoughtPhaseSource,
} from "./assistantProcessBlock";
import { sessionToolIconKind, type AssistantToolCall } from "./assistantToolCall";
import { assistantLiveActivityIconKind, assistantLiveActivityKindForLabel } from "./assistantLiveActivity";
import { codingAgentProcessLivePrefix } from "./CodingAgentProgressStatus";
import type { CodingAgentTimelineItem } from "./useAIAssistant";

/**
 * One operation row of a session turn: a call it made.
 *
 * The row uses the coding trail's own markup, so a session call and a
 * coding call read the same.
 */
const SessionProcessCallRowView = React.memo(function SessionProcessCallRowView({ row }: { row: SessionProcessCallRow }): React.ReactElement {
    return (
        <div className="caps-process-detail" data-testid="assistant-process-call" data-process-kind={row.kind || undefined}>
            <span className="caps-process-icon" aria-hidden="true">
                <CodingAgentProcessIcon kind={row.kind || "other"} />
            </span>
            <span className="caps-process-detail-label">{row.label}</span>
            {row.subject ? (
                <span className="caps-process-detail-subject">{row.subject}</span>
            ) : null}
            {row.object ? (
                <span className="caps-process-detail-object" title={row.object}>
                    {row.isFile ? (
                        <span className="caps-process-detail-file" aria-hidden="true">
                            <CodingAgentProcessIcon kind="read" />
                        </span>
                    ) : null}
                    {row.object}
                </span>
            ) : null}
        </div>
    );
});

/**
 * A settled turn has no goal and no progress: the text it keeps is the
 * answer. The memos below still run — the hook count must not change
 * between renders — but they have nothing to look at.
 */
const NO_THINKING_PLAN: SessionProcessThinkingPlan = {
    goal: "",
    rest: "",
    phases: [],
    liveRowOnGoal: false,
};

/**
 * Same calls, field by field. A live turn re-renders on every token flush
 * with a fresh array around the same calls, so comparing the fields keeps
 * the cached rows and counts valid through the stream.
 */
function sameSessionCalls(
    previous: readonly AssistantToolCall[],
    next: readonly AssistantToolCall[],
): boolean {
    if (previous === next) return true;
    if (previous.length !== next.length) return false;
    for (let index = 0; index < next.length; index++) {
        const before = previous[index];
        const after = next[index];
        if (before === after) continue;
        if (!before || !after) return false;
        if (
            before.id !== after.id
            || before.name !== after.name
            || before.action !== after.action
            || before.detail !== after.detail
        ) {
            return false;
        }
    }
    return true;
}

interface SessionProcessCallCache {
    calls: AssistantToolCall[];
    lang: string;
    liveCallId?: string;
    rows: SessionProcessCallRow[];
    counts: Map<number, CodingProcessRoundCounts>;
}

/** One thought of a session turn, shaped like a coding trail thought. */
function sessionThoughtItem(id: string, content: string): CodingAgentTimelineItem {
    return {
        id,
        sequence: 0,
        kind: "thinking",
        content,
        timestamp: 0,
        startedAt: 0,
    };
}

const EMPTY_LIVE_SESSION_THOUGHT_ITEM: CodingAgentTimelineItem = sessionThoughtItem("session-thought-live", "");

/**
 * The session agent's turn, in the shape the coding trail uses: the goal
 * first, then the operations behind it (its thinking as one block per pure
 * phase, every call on its own row), then the closing line with what the
 * turn did.
 *
 * The pieces are the coding trail's own — the goal row, the thinking item,
 * the call row, the aggregate line — so the two surfaces read alike. One
 * session turn is one round. A thinking phase is the paragraphs that
 * streamed with no tool call between them, so they merge into one block;
 * the phase a call starts paints on its own, and a stack of identical
 * 思考过程 rows repeats the same thing N times.
 */
export const SessionAgentProcessBlock = React.memo(function SessionAgentProcessBlock({
    words,
    reasoning,
    thoughtItems,
    calls,
    theme,
    lang,
    live,
    liveLabel,
    liveObject,
    liveCallId,
    liveNode,
    liveThinking,
    settled,
    renderGoal,
    renderText,
}: {
    /** The model's own words, the tool markers taken out. */
    words: string;
    /** The turn's thinking, as one blob. It paints as one thought block. */
    reasoning: string;
    /**
     * The turn's streamed thinking phases (pendingCodingThoughts). An event
     * gap — the tool call itself — starts a new phase, so only PURE
     * consecutive thoughts share a block and a call-separated thought stays
     * its own. Absent on a restored turn: the blob is then one phase.
     */
    thoughtItems?: readonly SessionThoughtPhaseSource[];
    /** The calls the turn made. */
    calls: AssistantToolCall[];
    theme: Theme;
    lang: string;
    /** True while the turn is still running. */
    live: boolean;
    /** What the turn is doing right now: 正在思考. */
    liveLabel?: string;
    /** The object of the live activity. */
    liveObject?: string;
    /** The call the live strip owns. It is not repeated as a row. */
    liveCallId?: string;
    /** The live strip: the call that runs now. */
    liveNode?: React.ReactNode;
    /** The host says the model is thinking right now. It outranks the label comparison. */
    liveThinking?: boolean;
    /** The turn finished: its text is the answer, not a goal. */
    settled: boolean;
    /** Paints the goal line: inline markdown, so it stays one row. */
    renderGoal: (text: string) => React.ReactNode;
    /** Paints a piece of text: the stream renderer while the turn runs. */
    renderText: (text: string) => React.ReactNode;
}): React.ReactElement | null {
    // The reader's own choice outranks the auto-open: a turn they opened
    // stays open, a turn they closed stays closed.
    const [userOpen, setUserOpen] = React.useState<boolean | undefined>(undefined);
    // A turn the reader watched keeps its rows open when it settles; a turn
    // loaded from history starts folded.
    const [wasLive, setWasLive] = React.useState(live);
    React.useEffect(() => {
        if (live) setWasLive(true);
    }, [live]);
    const open = userOpen ?? wasLive;
    // Stable across re-renders: a live turn re-renders on every token flush,
    // and a fresh callback would keep the memoized closing line re-rendering
    // with it.
    const toggleOpen = React.useCallback(() => {
        setUserOpen((prev) => !(prev ?? wasLive));
    }, [wasLive]);
    // The call rows and counts depend on the calls, not on the streaming
    // text; the live turn re-renders on every token flush, so they are cached
    // on the call fields instead of being rebuilt (and their details
    // JSON-parsed again) on every flush.
    const callCache = React.useRef<SessionProcessCallCache | null>(null);
    const thoughtItemCacheRef = React.useRef<Map<string, CodingAgentTimelineItem>>(new Map());
    const summaryPartsCacheRef = React.useRef<{
        counts: CodingProcessRoundCounts;
        lang: string;
        livePrefix: string | undefined;
        livePrefixKind: ReturnType<typeof assistantLiveActivityIconKind>;
        parts: ReturnType<typeof codingAgentRoundSummaryParts>;
    } | null>(null);
    // While the turn runs it has a goal: what the model said it was about
    // to do. The goal is the model's own words when it wrote any, and its
    // first thought when it went straight to a tool call — a turn like that
    // has no words at all, and a goal read from the words alone would be
    // missing. Once the turn settles the whole text is the answer.
    // The split runs once per turn, not once per render: a live turn
    // re-renders on every token flush.
    const plan = React.useMemo(
        () => (settled ? NO_THINKING_PLAN : sessionProcessThinkingPlan(words, reasoning, thoughtItems)),
        [settled, words, reasoning, thoughtItems],
    );
    const goal = plan.goal;
    const body = settled ? words : plan.rest;
    // The turn's thinking paints one block per phase: the paragraphs a
    // phase carries streamed with no tool call between them, so they are
    // pure consecutive thoughts and share a block; the phase a call starts
    // stays its own. The paragraph that became the goal is not painted
    // twice — its prose grows on the goal line, its phase keeps the rest.
    const phases = plan.phases;
    // The turn is over: the process is history. The goal the model stated,
    // the thoughts and the calls describe the work that is done, and the
    // reader is left with the answer and the artifacts. So a settled turn
    // keeps its answer and nothing else — the trail is gone, the bubble is
    // clean. A turn that ended on a call has no answer of its own, and
    // then nothing is drawn at all.
    if (settled) {
        const answer = (words || "").trim();
        if (!answer) return null;
        return (
            <div className="mc-session-process" data-testid="assistant-process">
                <div className="mc-session-process-body" data-testid="assistant-process-body">
                    {renderText(answer)}
                </div>
            </div>
        );
    }
    // What the turn is doing right now. The coding trail names the same
    // thing in front of its closing line: a call that runs now names
    // itself, and a model that is thinking names its thought.
    const thinkingLabel = localizeText(lang, "Thinking", "正在思考", "正在思考");
    const liveCall = liveCallId ? calls.find((call) => call.id === liveCallId) : undefined;
    // The host knows what it is doing ("正在提取网页"), so its label wins. A
    // call that runs now names itself otherwise, and a model that is
    // thinking names its thought.
    const activity = live
        ? ((liveLabel || "").trim()
            || (liveCall ? codingAgentProcessLivePrefix(sessionToolIconKind(liveCall) || "other", lang) : "")
            || thinkingLabel)
        : "";
    // The prefix fragment's icon follows the label's own precedence: a host
    // label resolves through the activity phrase table (and a bare thinking
    // state keeps the brain mark), a running call wears its tool kind, and
    // the fallback is a thinking round.
    const hostActivityLabel = live ? (liveLabel || "").trim() : "";
    const activityKind = hostActivityLabel
        ? (hostActivityLabel === thinkingLabel
            ? "brain"
            : assistantLiveActivityIconKind(assistantLiveActivityKindForLabel(hostActivityLabel) ?? "calling_tool"))
        : liveCall
            ? (sessionToolIconKind(liveCall) || "other")
            : "brain";
    // A thought is live only while the model is thinking. A call that runs
    // now belongs to the live strip, not to the thought above it.
    const thoughtLive = live && (liveThinking ?? activity === thinkingLabel);
    // The live thought is the last one, and it is usually the last row — but a
    // last thought that became the goal grows on the goal line above, and no
    // row grows then. The rows must not claim the live mark for an earlier
    // settled thought; the closing line still says 正在思考.
    const liveThoughtIsRow = thoughtLive && !plan.liveRowOnGoal;
    // The live strip shows the call that runs now; the rows are the others.
    let callCacheEntry = callCache.current;
    if (
        !callCacheEntry
        || callCacheEntry.lang !== lang
        || callCacheEntry.liveCallId !== liveCallId
        || !sameSessionCalls(callCacheEntry.calls, calls)
    ) {
        callCacheEntry = {
            calls,
            lang,
            liveCallId,
            rows: sessionProcessCallRows(calls, lang, liveCallId),
            counts: new Map(),
        };
        callCache.current = callCacheEntry;
    }
    const rows = callCacheEntry.rows;
    // The count on the closing line names the blocks above it: the thought
    // that became the goal is not in a block, so it is not counted either.
    let counts = callCacheEntry.counts.get(phases.length);
    if (!counts) {
        counts = sessionProcessCounts(calls, phases.length);
        callCacheEntry.counts.set(phases.length, counts);
    }
    // While the live thought row paints, it wears this activity verbatim
    // as its header — prefixing the same words in front of the counts
    // reads as one run-on line (2026-12-18 operator report). A turn whose
    // thought grows on the goal line paints no row, so the closing line
    // stays its live mark.
    const liveSummaryPrefix = live && open && !liveThoughtIsRow ? activity : undefined;
    let summaryPartsCache = summaryPartsCacheRef.current;
    if (
        !summaryPartsCache
        || summaryPartsCache.counts !== counts
        || summaryPartsCache.lang !== lang
        || summaryPartsCache.livePrefix !== liveSummaryPrefix
        || summaryPartsCache.livePrefixKind !== activityKind
    ) {
        summaryPartsCache = {
            counts,
            lang,
            livePrefix: liveSummaryPrefix,
            livePrefixKind: activityKind,
            parts: codingAgentRoundSummaryParts(counts, lang, {
                livePrefix: liveSummaryPrefix,
                livePrefixKind: activityKind,
            }),
        };
        summaryPartsCacheRef.current = summaryPartsCache;
    }
    const summaryParts = summaryPartsCache.parts;
    if (!goal && !body && !phases.length && !rows.length && summaryParts.length === 0) return null;
    return (
        <div className="mc-session-process" data-testid="assistant-process">
            {goal || body ? (
                <div className="mc-session-process-text" data-testid="assistant-process-text">
                    {/* The goal line leads: the same row the coding trail
                        gives its purpose line. */}
                    {goal ? (
                        <div className="caps-process-goal mc-session-process-goal" data-testid="assistant-process-goal">
                            <span className="caps-process-goal-text">{renderGoal(goal)}</span>
                        </div>
                    ) : null}
                    {/* The rest is what follows the goal. It keeps the
                        streaming renderer, which only ever sees a growing
                        tail — the goal line is parsed on its own, so the
                        cache stays one string. */}
                    {body ? (
                        <div className="mc-session-process-body" data-testid="assistant-process-body">
                            {renderText(body)}
                        </div>
                    ) : null}
                </div>
            ) : null}
            {/* Chronological painting: a thinking phase paints before the call
                it led to, so the turn reads in stream order instead of
                collecting thoughts and calls into two separate piles. A folded
                turn (open=false) paints its phases without the call rows. */}
            {Array.from({ length: Math.max(phases.length, open ? rows.length : 0) }, (_, i) => {
                const nodes: React.ReactNode[] = [];
                const phase = phases[i];
                if (phase) {
                    // The live mark rides the last phase only: an earlier phase
                    // is history, and a stack of live marks reads as noise.
                    const isLast = i === phases.length - 1;
                    const rowLive = liveThoughtIsRow && isLast;
                    // While a call runs the model is not thinking, so the last
                    // phase loses its live mark — but the thinking that led to
                    // the call is what the reader is reading, and the turn is
                    // still working: the fold stays open until the turn is over.
                    // A phase the goal consumed is not it: the live thought then
                    // grows on the goal line, and the painted row is history.
                    const stayOpen = live && isLast && !thoughtLive && !plan.liveRowOnGoal;
                    const phaseContent = phase.paragraphs.join("\n\n");
                    let thoughtItem = thoughtItemCacheRef.current.get(phase.id);
                    if (!thoughtItem || thoughtItem.content !== phaseContent) {
                        thoughtItem = sessionThoughtItem(phase.id, phaseContent);
                        thoughtItemCacheRef.current.set(phase.id, thoughtItem);
                    }
                    nodes.push(
                        <CodingAgentThinkingTimelineItem
                            key={phase.id}
                            item={thoughtItem}
                            theme={theme}
                            lang={lang}
                            liveLabel={rowLive ? activity : undefined}
                            liveObject={rowLive ? liveObject : undefined}
                            stayOpen={stayOpen}
                        />,
                    );
                }
                const row = open ? rows[i] : undefined;
                if (row) {
                    nodes.push(
                        <div className="mc-session-process-calls" data-testid="assistant-process-calls" key={row.id}>
                            <SessionProcessCallRowView row={row} />
                        </div>,
                    );
                }
                return <React.Fragment key={`pair-${i}`}>{nodes}</React.Fragment>;
            })}
            {/* A turn that is thinking but has not written anything yet still
                shows its thinking row. A sole thought that became the goal is
                already growing on the goal line, so it must not add an empty
                row here. */}
            {thoughtLive && phases.length === 0 && !plan.liveRowOnGoal ? (
                <CodingAgentThinkingTimelineItem
                    key="session-thought-live"
                    item={EMPTY_LIVE_SESSION_THOUGHT_ITEM}
                    theme={theme}
                    lang={lang}
                    liveLabel={activity}
                    liveObject={liveObject}
                />
            ) : null}
            {/* The call that runs now sits after the rows that finished: it
                is the newest call of the turn, so between the completed
                rows and the closing line is its place in time — a strip
                above the rows read as newest-first (2026-12-11 review).
                It stays visible while the reader folds the rows: the strip
                is the "what is it doing right now" answer. */}
            {liveNode}
            {summaryParts.length > 0 ? (
                <CodingAgentProcessRoundSummary
                    parts={summaryParts}
                    open={open}
                    onToggle={toggleOpen}
                    expandable={rows.length > 0}
                    testId="assistant-process-summary"
                />
            ) : null}
        </div>
    );
});

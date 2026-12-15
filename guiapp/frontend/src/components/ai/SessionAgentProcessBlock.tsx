import React from "react";
import { localizeText } from "../../i18n";
import type { Theme } from "./aiAssistantPanelTheme";
import { CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import { CodingAgentProcessRoundSummary } from "./CodingAgentProcessTimeline";
import { CodingAgentThinkingTimelineItem } from "./CodingAgentThinkingTimelineItem";
import { codingAgentRoundSummaryText } from "./codingProcessRounds";
import {
    sessionProcessCallRows,
    sessionProcessCounts,
    sessionProcessGoalParts,
    type SessionProcessCallRow,
    type SessionProcessGoalParts,
} from "./assistantProcessBlock";
import { sessionToolIconKind, type AssistantToolCall } from "./assistantToolCall";
import { codingAgentProcessLivePrefix } from "./CodingAgentProgressStatus";
import type { CodingAgentTimelineItem } from "./useAIAssistant";

/**
 * One operation row of a session turn: a call it made.
 *
 * The row uses the coding trail's own markup, so a session call and a
 * coding call read the same.
 */
function SessionProcessCallRowView({ row }: { row: SessionProcessCallRow }): React.ReactElement {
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
}

/**
 * A settled turn has no goal and no progress: the text it keeps is the
 * answer. The memos below still run — the hook count must not change
 * between renders — but they have nothing to look at.
 */
const NO_GOAL_PARTS: SessionProcessGoalParts = { goal: "", rest: "", thoughts: [], goalThoughtIndex: -1 };

/** One thought of a session turn, shaped like a coding trail thought. */
function sessionThoughtItem(index: number, content: string): CodingAgentTimelineItem {
    return {
        id: `session-thought-${index}`,
        sequence: index,
        kind: "thinking",
        content,
        timestamp: 0,
        startedAt: 0,
    };
}

/**
 * The session agent's turn, in the shape the coding trail uses: the goal
 * first, then the operations behind it (its thinking as one block, every
 * call on its own row), then the closing line with what the turn did.
 *
 * The pieces are the coding trail's own — the goal row, the thinking item,
 * the call row, the aggregate line — so the two surfaces read alike. One
 * session turn is one round, and its thinking is one block: the paragraphs
 * the transcript split on are one thinking phase with no call between them,
 * and a stack of identical 思考过程 rows repeats the same thing N times.
 */
export function SessionAgentProcessBlock({
    words,
    reasoning,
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
    // While the turn runs it has a goal: what the model said it was about
    // to do. The goal is the model's own words when it wrote any, and its
    // first thought when it went straight to a tool call — a turn like that
    // has no words at all, and a goal read from the words alone would be
    // missing. Once the turn settles the whole text is the answer.
    // The split runs once per turn, not once per render: a live turn
    // re-renders on every token flush.
    const goalParts = React.useMemo(
        () => (settled ? NO_GOAL_PARTS : sessionProcessGoalParts(words, reasoning)),
        [settled, words, reasoning],
    );
    const goal = goalParts.goal;
    const body = settled ? words : goalParts.rest;
    // The turn's thinking paints as ONE block: the paragraphs the
    // transcript split on are one thinking phase (no call sits between
    // them; the block lists its thoughts before its calls), so a stack of
    // identical 思考过程 rows would only repeat the same label. The block
    // keeps the first row's id, so it stays the same item while the
    // thought grows and a settled thought is not parsed again on every
    // flush of the text below it. The thought that became the goal is not
    // part of the block; it is drawn once, on the goal line.
    const thoughts = goalParts.thoughts;
    const thoughtItems = React.useMemo(() => {
        const rows = thoughts
            .map((content, index) => ({ content, index }))
            .filter((entry) => entry.index !== goalParts.goalThoughtIndex);
        if (rows.length === 0) return [];
        return [sessionThoughtItem(
            rows[0].index,
            rows.map((entry) => entry.content.trim()).filter(Boolean).join("\n\n"),
        )];
    }, [thoughts, goalParts.goalThoughtIndex]);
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
    // A thought is live only while the model is thinking. A call that runs
    // now belongs to the live strip, not to the thought above it.
    const thoughtLive = live && (liveThinking ?? activity === thinkingLabel);
    // The live thought is the last one, and it is usually the last row — but a
    // last thought that became the goal grows on the goal line above, and no
    // row grows then. The rows must not claim the live mark for an earlier
    // settled thought; the closing line still says 正在思考.
    const liveThoughtIsRow = thoughtLive && goalParts.goalThoughtIndex !== thoughts.length - 1;
    // The live strip shows the call that runs now; the rows are the others.
    const rows = sessionProcessCallRows(calls, lang, liveCallId);
    // The count on the closing line names the block above it: the thought
    // that became the goal is not in the block, so it is not counted either.
    const counts = sessionProcessCounts(calls, thoughtItems.length);
    const summary = codingAgentRoundSummaryText(counts, lang, {
        livePrefix: live && open ? activity : undefined,
    });
    if (!goal && !body && !thoughts.length && !rows.length && !summary) return null;
    return (
        <div className="mc-session-process" data-testid="assistant-process">
            {goal || body ? (
                <div className="mc-session-process-text" data-testid="assistant-process-text">
                    {/* The goal line leads: the same row the coding trail
                        gives its purpose line. */}
                    {goal ? (
                        <div className="caps-process-goal mc-session-process-goal" data-testid="assistant-process-goal">
                            <span className="caps-process-goal-label">{localizeText(lang, "Goal", "目标", "目標")}</span>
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
            {thoughtItems.map((item) => (
                <CodingAgentThinkingTimelineItem
                    key={item.id}
                    item={item}
                    theme={theme}
                    lang={lang}
                    liveLabel={liveThoughtIsRow ? activity : undefined}
                    liveObject={liveThoughtIsRow ? liveObject : undefined}
                />
            ))}
            {/* A turn that is thinking but has not written anything yet still
                shows its thinking row. */}
            {thoughtLive && thoughts.length === 0 ? (
                <CodingAgentThinkingTimelineItem
                    key="session-thought-live"
                    item={sessionThoughtItem(-1, "")}
                    theme={theme}
                    lang={lang}
                    liveLabel={activity}
                    liveObject={liveObject}
                />
            ) : null}
            {open && rows.length > 0 ? (
                <div className="mc-session-process-calls" data-testid="assistant-process-calls">
                    {rows.map((row) => <SessionProcessCallRowView key={row.id} row={row} />)}
                </div>
            ) : null}
            {/* The call that runs now sits after the rows that finished: it
                is the newest call of the turn, so between the completed
                rows and the closing line is its place in time — a strip
                above the rows read as newest-first (2026-12-11 review).
                It stays visible while the reader folds the rows: the strip
                is the "what is it doing right now" answer. */}
            {liveNode}
            {summary ? (
                <CodingAgentProcessRoundSummary
                    summary={summary}
                    open={open}
                    onToggle={toggleOpen}
                    expandable={rows.length > 0}
                    testId="assistant-process-summary"
                />
            ) : null}
        </div>
    );
}

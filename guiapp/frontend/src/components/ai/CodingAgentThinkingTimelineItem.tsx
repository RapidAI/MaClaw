import React from "react";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import { createReasoningTrailCleanCache, rememberReasoningTrailClean } from "./reasoningTrailCleanCache";
import { codingThoughtTextIsBlank, stripCodingThoughtChrome } from "./assistantLiveActivity";
import { capReasoningForDisplay } from "./assistantReasoningBody";
import type { CodingAgentTimelineItem } from "./useAIAssistant";
import { CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import { useAssistantReasoningFold } from "./assistantReasoningFold";
import { createGrowingThoughtState, renderGrowingThought } from "./assistantReasoningStream";
import { formatCodingAgentDuration } from "./CodingAgentProgressStatus";


/**
 * One reasoning node in a coding turn. MiniMax Code style: the title is a
 * static row (brain mark plus the label, no chevron) and the thought sits
 * inline under it, in the primary ink and without an inner scroll box. A
 * running thought is open, a settled one folds itself; clicking the title
 * folds it back.
 */
export const CodingAgentThinkingTimelineItem = React.memo(function CodingAgentThinkingTimelineItem({
    item,
    theme: t,
    lang,
    liveLabel,
    liveObject,
    stayOpen,
    durationMs,
}: {
    item: CodingAgentTimelineItem;
    theme: Theme;
    lang: string;
    /** Kept so callers can still pass the ordinal. The flat row does not print it. */
    step?: number;
    liveLabel?: string;
    liveObject?: string;
    /**
     * The turn this thought belongs to is still working, but the live
     * activity is elsewhere (a call runs now). The fold stays open — the
     * thinking that led to the call is what the reader was reading — while
     * the title keeps no live mark of its own.
     */
    stayOpen?: boolean;
    /** Milliseconds until the next timeline row. Under one second is omitted. */
    durationMs?: number;
}) {
    const trailCleanRef = React.useRef(createReasoningTrailCleanCache());
    // The audit cleaner cuts a thought at ### T and would drop prose that
    // shared a row with the step banner. Remove those lines first.
    // The body is inline now (no capped scroll box), so the rendered text
    // needs its own bound. Same tail-preserving cap the chat panel uses.
    const readable = React.useMemo(
        () => stripCodingThoughtChrome(capReasoningForDisplay(item.content || "")),
        [item.content],
    );
    const displayReasoning = React.useMemo(
        () => rememberReasoningTrailClean(trailCleanRef.current, item.id, readable),
        [readable, item.id],
    );
    const live = !!liveLabel;
    // The tree the body holds between renders: the text it was built from,
    // the text it was built from the last time, and the incremental
    // parser's cursor. A settled thought that changed must be parsed again;
    // a running one keeps its tree while it is folded.
    const growingRef = React.useRef<ReturnType<typeof createGrowingThoughtState> | null>(null);
    if (growingRef.current == null) growingRef.current = createGrowingThoughtState();
    const blank = codingThoughtTextIsBlank(item.content);
    // A running thought is open; a settled one folds itself so the trail
    // shows the current thinking instead of a wall of finished thoughts.
    // A thought the turn still needs stays open too — the call after it is
    // running, and the turn is not over.
    const fold = useAssistantReasoningFold(live || !!stayOpen);
    const body = React.useMemo(
        () => !blank && displayReasoning.trim()
            ? renderGrowingThought(displayReasoning.trim(), t, fold.isOpen, live, growingRef.current as ReturnType<typeof createGrowingThoughtState>)
            : null,
        [blank, displayReasoning, fold.isOpen, live, t],
    );
    // A settled rule or step banner is not a thought. A live label still needs
    // its header while the model has not written anything yet.
    if (!live && (blank || !displayReasoning.trim())) return null;
    const label = liveLabel || localizeText(lang, "Thinking process", "思考过程", "思考過程");
    const objectText = live ? String(liveObject || "").trim() : "";
    const durationText = !live && typeof durationMs === "number" && durationMs >= 1000
        ? formatCodingAgentDuration(durationMs)
        : undefined;
    const hasBody = body != null;
    const summary = (
        <>
            <span aria-hidden="true" className="assistant-reasoning-mark">
                <CodingAgentProcessIcon kind="brain" className="assistant-reasoning-mark-icon" />
            </span>
            <span className="caps-process-body">
                <span
                    className={live ? "assistant-reasoning-live-label caps-process-verb" : "caps-process-verb"}
                    data-testid="assistant-reasoning-label"
                >
                    {label}
                </span>
                {objectText ? (
                    <span data-testid="assistant-reasoning-object" className="arp-object" title={objectText}>
                        {objectText}
                    </span>
                ) : null}
                {durationText ? <span className="caps-process-count">{`· ${durationText}`}</span> : null}
            </span>
            <span className="caps-process-trail">
                {live ? <span className="caps-process-live-dot assistant-reasoning-live-dot" data-testid="coding-agent-process-live-dot" /> : null}
            </span>
        </>
    );
    const attrs = {
        className: "caps-process-thought",
        "data-testid": "coding-agent-thought",
        "data-live": live ? "true" : "false",
        "data-process-kind": "think" as const,
        "aria-label": objectText ? `${label} ${objectText}` : label,
    };
    const summaryClass = "caps-process-row caps-process-thought-head";
    if (!hasBody) {
        return (
            <div {...attrs} role="status">
                <div className={summaryClass}>{summary}</div>
            </div>
        );
    }
    return (
        <details
            {...attrs}
            {...fold.detailsProps}
        >
            <summary className={summaryClass} {...fold.titleProps}>
                {summary}
            </summary>
            <div
                className="assistant-reasoning-body caps-process-thought-body"
                data-testid="assistant-reasoning-body"
            >
                <div>{body}</div>
            </div>
        </details>
    );
});

export function renderCodingAgentThinkingTimelineItem(
    item: CodingAgentTimelineItem,
    t: Theme,
    lang: string,
    step?: number,
    liveLabel?: string,
    liveObject?: string,
    durationMs?: number,
): React.ReactNode {
    return (
        <CodingAgentThinkingTimelineItem
            item={item}
            theme={t}
            lang={lang}
            step={step}
            liveLabel={liveLabel}
            liveObject={liveObject}
            durationMs={durationMs}
        />
    );
}

import React from "react";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import { createReasoningTrailCleanCache, rememberReasoningTrailClean } from "./reasoningTrailCleanCache";
import { createIncrementalRenderState, renderContentIncremental, streamingMarkdownUsesIncremental, type IncrementalRenderState } from "./IncrementalMarkdownRenderer";
import { reasoningTrailMarkdownOptions, renderContentWithCodeBlocks } from "./aiAssistantMarkdown";
import { codingThoughtTextIsBlank, stripCodingThoughtChrome } from "./assistantLiveActivity";
import { capReasoningForDisplay } from "./assistantReasoningBody";
import type { CodingAgentTimelineItem } from "./useAIAssistant";
import { CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import { useAssistantReasoningFold } from "./assistantReasoningFold";
import { formatCodingAgentDuration } from "./CodingAgentProgressStatus";

/**
 * Open thoughts re-parse on every token. Once the cleaned text only grows,
 * freeze the stable prefix and re-parse the tail. A repair that rewrites the
 * prefix, or a folded thought, falls back to one full parse.
 */
function renderGrowingThought(
    text: string,
    theme: Theme,
    expanded: boolean,
    previousText: React.MutableRefObject<string>,
    rendered: React.MutableRefObject<React.ReactNode>,
    trailState: React.MutableRefObject<IncrementalRenderState>,
): React.ReactNode {
    const previous = previousText.current;
    // A folded thought is not on screen. Keep the tree that is already
    // rendered and do NOT reparse the text per token: a thought that keeps
    // streaming while folded would otherwise cost one full markdown parse
    // per token. Opening it reparses the new tail once.
    if (!expanded) {
        if (previous !== text) previousText.current = text;
        return rendered.current;
    }
    const extend = streamingMarkdownUsesIncremental(text.length)
        && previous.length > 0
        && text.startsWith(previous);
    previousText.current = text;
    const nodes = extend
        ? renderContentIncremental(text, theme, trailState.current, reasoningTrailMarkdownOptions)
        : renderContentWithCodeBlocks(text, theme, reasoningTrailMarkdownOptions);
    if (!extend) trailState.current = createIncrementalRenderState();
    rendered.current = nodes;
    return nodes;
}

/**
 * One reasoning node in a coding turn. MiniMax Code style: the title is a
 * static row (brain mark plus the label, no chevron) and the thought sits
 * inline under it, open by default, in the primary ink and without an inner
 * scroll box. Clicking the title folds the thought back.
 */
export const CodingAgentThinkingTimelineItem = React.memo(function CodingAgentThinkingTimelineItem({
    item,
    theme: t,
    lang,
    liveLabel,
    liveObject,
    durationMs,
}: {
    item: CodingAgentTimelineItem;
    theme: Theme;
    lang: string;
    /** Kept so callers can still pass the ordinal. The flat row does not print it. */
    step?: number;
    liveLabel?: string;
    liveObject?: string;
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
    const previousTextRef = React.useRef("");
    const renderedRef = React.useRef<React.ReactNode>(null);
    const trailStateRef = React.useRef(createIncrementalRenderState());
    const blank = codingThoughtTextIsBlank(item.content);
    // Open by default: the thought is part of the transcript, not a drawer.
    const fold = useAssistantReasoningFold();
    const body = React.useMemo(
        () => !blank && displayReasoning.trim()
            ? renderGrowingThought(displayReasoning.trim(), t, fold.isOpen, previousTextRef, renderedRef, trailStateRef)
            : null,
        [blank, displayReasoning, fold.isOpen, t],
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

import React from "react";
import type { Theme } from "./aiAssistantPanelTheme";
import { CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import { ReasoningFoldContext, useAssistantReasoningFold } from "./assistantReasoningFold";
import type { ReasoningTextBody } from "./assistantReasoningStream";

/**
 * MiniMax Code style: the thought is a static title row (brain mark + label)
 * with its body laid out inline underneath. No surface, no rail and no inner
 * scroll box — the body uses the primary ink and grows with the text, so the
 * transcript reads as one flat surface instead of a panel inside a bubble.
 */
export function reasoningPanelChrome(t: Pick<Theme, "text">): React.CSSProperties {
    return {
        margin: "6px 0 8px 0",
        fontSize: "13px",
        color: t.text,
        boxSizing: "border-box",
    };
}

/**
 * Thinking surface used by the assistant transcript and every other surface
 * that shows a thought (group chat, file companion, remote activity). The
 * title is static: a brain mark plus the label, with no chevron and no
 * collapse hint. The body sits inline under the title: a running thought is
 * open, a settled one folds itself so the transcript shows the thought in
 * flight rather than a wall of finished ones. Clicking the title folds the
 * body back — that is the only way back to a compact transcript.
 */
export const AssistantReasoningPanel = React.memo(function AssistantReasoningPanel({
    label,
    preview,
    theme: t,
    live = false,
    objectLabel,
    children,
}: {
    label: string;
    /** Short single-line summary shown beside the label when nothing is live. */
    preview?: string;
    theme: Theme;
    /** True while the current round is in flight — any live activity title + sheen. */
    live?: boolean;
    /** Plain object after the live action, e.g. model or tool name. Sheen stays on `label`. */
    objectLabel?: string;
    children: React.ReactNode;
}) {
    const fold = useAssistantReasoningFold(live);
    const hasBody = hasRenderableReasoningBody(children);
    const objectText = live ? String(objectLabel || "").trim() : "";
    const statusLabel = objectText ? `${label} ${objectText}` : label;
    const head = (
        <span className="assistant-reasoning-head">
            <span aria-hidden="true" className="assistant-reasoning-mark">
                <CodingAgentProcessIcon kind="brain" className="assistant-reasoning-mark-icon" />
            </span>
            <span className="assistant-reasoning-title">
                <span
                    className={live ? "assistant-reasoning-live-label arp-label" : "arp-label"}
                    data-testid="assistant-reasoning-label"
                    title={label}
                >
                    {label}
                </span>
                {objectText ? (
                    <span
                        data-testid="assistant-reasoning-object"
                        title={objectText}
                        className="arp-object"
                    >
                        {objectText}
                    </span>
                ) : null}
                {preview && !live ? <span className="arp-preview">{preview}</span> : null}
            </span>
            {live ? (
                <span
                    aria-hidden="true"
                    className="assistant-reasoning-live-dot"
                    style={{
                        width: 6,
                        height: 6,
                        borderRadius: "50%",
                        background: t.btnColor,
                        flex: "0 0 auto",
                    }}
                />
            ) : null}
        </span>
    );
    const panelAttrs = {
        className: "assistant-reasoning-panel",
        "data-testid": "assistant-reasoning-panel",
        "data-live": live ? "true" : "false",
        "aria-label": statusLabel,
        style: reasoningPanelChrome(t),
    };
    if (!hasBody) {
        return (
            <div {...panelAttrs} role="status">
                <div className="assistant-reasoning-summary assistant-reasoning-summary--plain">
                    {head}
                </div>
            </div>
        );
    }
    return (
        <details
            {...fold.detailsProps}
            {...panelAttrs}
        >
            <summary className="assistant-reasoning-summary" {...fold.titleProps}>{head}</summary>
            <ReasoningFoldContext.Provider value={fold.isOpen}>
            <div
                className="assistant-reasoning-body"
                data-testid="assistant-reasoning-body"
                // Keep CJK punctuation and its adjacent text together in the
                // thinking trail. `line-break: strict` handles East-Asian
                // opening/closing punctuation without disabling normal CJK
                // wrapping. `word-break: normal` keeps long Chinese thought
                // streams readable instead of overflowing the panel.
                // `overflow-wrap` is an emergency fallback for unbroken tokens.
                style={{ color: t.text, lineBreak: "strict", wordBreak: "normal", overflowWrap: "break-word", lineHeight: 1.6 }}
            >
                <div>{children}</div>
            </div>
            </ReasoningFoldContext.Provider>
        </details>
    );
});

function hasRenderableReasoningBody(children: React.ReactNode): boolean {
    if (children == null || children === false || children === true) return false;
    if (typeof children === "string") return children.trim().length > 0;
    if (Array.isArray(children)) return children.some(hasRenderableReasoningBody);
    if (React.isValidElement(children)) {
        if (children.type === React.Fragment) {
            return hasRenderableReasoningBody((children.props as { children?: React.ReactNode }).children);
        }
        // A body that carries its own text can say whether it is blank, so a
        // blank thought does not become an empty disclosure widget.
        const body = children.type as unknown as ReasoningTextBody;
        if (typeof body?.reasoningTextIsBlank === "function") {
            const text = (children.props as { text?: unknown }).text;
            return !body.reasoningTextIsBlank(typeof text === "string" ? text : "");
        }
    }
    return true;
}

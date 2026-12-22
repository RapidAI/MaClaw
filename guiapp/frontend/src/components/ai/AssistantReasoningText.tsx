import React from "react";
import type { Theme } from "./aiAssistantPanelTheme";
import { capReasoningForDisplay } from "./assistantReasoningBody";
import { useReasoningFoldOpen } from "./assistantReasoningFold";
import { useGrowingReasoningBody, type ReasoningTextBody } from "./assistantReasoningStream";
import { createReasoningTrailCleanCache, rememberReasoningTrailClean } from "./reasoningTrailCleanCache";

/**
 * The body of one thought, for a surface that has no pipeline of its own
 * (the group chat, the file companion).
 *
 * The body goes through the same three steps every other thought surface
 * already uses:
 *
 *  - a length cap (16 000 characters, head and tail kept) — a thought is a
 *    scratch pad, and a megabyte-long one must not paint a megabyte of DOM;
 *  - the trail cleaner — host status lines, role prefixes and audit blocks
 *    are host bookkeeping, not the model's thinking;
 *  - the markdown renderer — a thought is prose with paragraphs, lists and
 *    code fences, not one run-on line.
 *
 * While the thought streams, the cleaner and the markdown parser only pay
 * for the new tail. A thought folded by hand stops parsing altogether: the
 * body stays in the DOM, but a folded body does not reparse per token.
 */
function AssistantReasoningTextImpl({
    id,
    text,
    theme,
    live = false,
}: {
    /** Identity of the thought. A different thought restarts the cleaner. */
    id?: string;
    text: string;
    theme: Theme;
    /** True while the thought is still streaming. */
    live?: boolean;
}): React.ReactElement | null {
    const foldOpen = useReasoningFoldOpen();
    // Outside a reasoning panel there is no fold, so the body is expanded.
    const expanded = foldOpen === null ? true : foldOpen;
    const cacheRef = React.useRef<ReturnType<typeof createReasoningTrailCleanCache> | null>(null);
    if (cacheRef.current == null) cacheRef.current = createReasoningTrailCleanCache();
    const cleaned = React.useMemo(() => {
        // The cap runs first: the cleaner walks the text with several regex
        // passes, and a megabyte trail would make that the dominant cost.
        const capped = capReasoningForDisplay(text || "");
        return rememberReasoningTrailClean(cacheRef.current as NonNullable<typeof cacheRef.current>, id || "", capped);
    }, [id, text]);
    const body = useGrowingReasoningBody(cleaned, theme, expanded, live);
    if (!cleaned.trim()) return null;
    return <>{body}</>;
}

/** A blank thought is no body: the panel draws a plain title row for it. */
export const AssistantReasoningText = Object.assign(
    React.memo(AssistantReasoningTextImpl),
    {
        reasoningTextIsBlank: (text: string): boolean => !(text || "").trim(),
    },
);

export type { ReasoningTextBody };

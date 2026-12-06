import React from "react";
import type { Theme } from "./aiAssistantPanelTheme";
import {
    createIncrementalRenderState,
    renderContentIncremental,
    streamingMarkdownUsesIncremental,
    type IncrementalRenderState,
} from "./IncrementalMarkdownRenderer";
import { reasoningTrailMarkdownOptions, renderContentWithCodeBlocks } from "./aiAssistantMarkdown";

/**
 * The state one growing thought keeps between renders: the text the tree
 * was built from, the tree itself and the incremental parser's cursor.
 */
export type GrowingThoughtState = {
    previousText: React.MutableRefObject<string>;
    rendered: React.MutableRefObject<React.ReactNode>;
    renderedText: React.MutableRefObject<string>;
    trailState: React.MutableRefObject<IncrementalRenderState>;
};

export function createGrowingThoughtState(): GrowingThoughtState {
    return {
        previousText: { current: "" },
        rendered: { current: null },
        renderedText: { current: "" },
        trailState: { current: createIncrementalRenderState() },
    };
}

/**
 * Open thoughts re-parse on every token. Once the cleaned text only grows,
 * freeze the stable prefix and re-parse the tail. A repair that rewrites the
 * prefix, or a folded thought, falls back to one full parse.
 */
export function renderGrowingThought(
    text: string,
    theme: Theme,
    expanded: boolean,
    live: boolean,
    state: GrowingThoughtState,
): React.ReactNode {
    const previous = state.previousText.current;
    // A folded thought is not on screen. Keep the tree that is already
    // rendered and do NOT reparse the text per token: a thought that keeps
    // streaming while folded would otherwise cost one full markdown parse
    // per token. Opening it reparses the new tail once.
    if (!expanded) {
        if (previous !== text) state.previousText.current = text;
        // A running thought folded by hand keeps its tree: the text grows
        // per token, and a parse per token is what the fold avoids. A settled
        // thought is final, so a changed text is parsed once — otherwise the
        // body would keep the words of the row it used to hold.
        if (live && state.rendered.current != null) return state.rendered.current;
        if (state.rendered.current == null || state.renderedText.current !== text) {
            const nodes = renderContentWithCodeBlocks(text, theme, reasoningTrailMarkdownOptions);
            state.rendered.current = nodes;
            state.renderedText.current = text;
            return nodes;
        }
        return state.rendered.current;
    }
    const extend = streamingMarkdownUsesIncremental(text.length)
        && previous.length > 0
        && text.startsWith(previous);
    state.previousText.current = text;
    const nodes = extend
        ? renderContentIncremental(text, theme, state.trailState.current, reasoningTrailMarkdownOptions)
        : renderContentWithCodeBlocks(text, theme, reasoningTrailMarkdownOptions);
    if (!extend) state.trailState.current = createIncrementalRenderState();
    state.rendered.current = nodes;
    // The tree above is for exactly this text. Recording it lets the settle
    // transition (open -> folded) reuse the tree: the folded branch reparses
    // only when the text really changed since the last render.
    state.renderedText.current = text;
    return nodes;
}

/**
 * The body of a thought that keeps growing: one parse per token while it
 * streams, and one full parse once it settles.
 */
export function useGrowingReasoningBody(
    text: string,
    theme: Theme,
    expanded: boolean,
    live: boolean,
): React.ReactNode {
    const stateRef = React.useRef<GrowingThoughtState | null>(null);
    if (stateRef.current == null) stateRef.current = createGrowingThoughtState();
    return React.useMemo(
        () => renderGrowingThought(text, theme, expanded, live, stateRef.current as GrowingThoughtState),
        [text, theme, expanded, live],
    );
}

/**
 * A body component that can tell whether its own text is blank. The
 * reasoning panel uses it to tell an empty thought from a body it cannot
 * inspect, so a blank thought does not become an empty disclosure widget.
 */
export type ReasoningTextBody = {
    reasoningTextIsBlank?: (text: string) => boolean;
};

import React from "react";

/**
 * Fold state for a `<details>` that carries a reasoning body.
 *
 * A thought is open while it is still running and folds itself when it
 * settles: a finished thought is history, and a wall of history pushes the
 * live one out of view. The user only wants to read what is being thought
 * right now. The title still folds a settled body back open on demand, so
 * nothing is lost.
 *
 * The native disclosure toggle is the default action of the summary click, so
 * the browser runs it after the click handlers — React only learns about the
 * new state one `toggle` task later. The title therefore owns the open
 * state: it cancels the native toggle and flips the state itself, so a manual
 * fold lands in the same tick as the click. The `toggle` event stays as the
 * safety net for anything that changes the attribute outside React — it only
 * confirms what the DOM already shows and never fights the click handler.
 */
export function useAssistantReasoningFold(live: boolean): {
    isOpen: boolean;
    /** Props for the title row that folds the body. */
    titleProps: { onClick: (event: React.MouseEvent<HTMLElement>) => void };
    /** Props for the `<details>` host. */
    detailsProps: {
        open: boolean;
        "data-open": "true" | "false";
        onToggle: (event: React.SyntheticEvent<HTMLDetailsElement>) => void;
    };
} {
    const [isOpen, setIsOpen] = React.useState(live);
    // The phase decides the default: a running thought is open, a settled
    // one is folded. A phase change takes the body back to that default, so
    // a manual fold survives the whole phase but not the phase itself.
    const [phase, setPhase] = React.useState(live);
    if (phase !== live) {
        setPhase(live);
        setIsOpen(live);
    }
    const onTitleClick = React.useCallback((event: React.MouseEvent<HTMLElement>) => {
        // React owns the open state, so the native toggle (the default action
        // of this click) has to be cancelled. The browser still reports the
        // result through `toggle`; that handler only confirms it.
        event.preventDefault();
        setIsOpen((value) => !value);
    }, []);
    const onToggle = React.useCallback((event: React.SyntheticEvent<HTMLDetailsElement>) => {
        const next = event.currentTarget.open;
        setIsOpen((value) => (value === next ? value : next));
    }, []);
    return {
        isOpen,
        titleProps: { onClick: onTitleClick },
        detailsProps: {
            open: isOpen,
            "data-open": isOpen ? "true" : "false",
            onToggle,
        },
    };
}

/**
 * Whether the thought body under this provider is on screen.
 *
 * A folded body stays in the DOM, so a thought that keeps streaming would
 * otherwise be parsed again on every token — and the fold is exactly what
 * the reader asked for, so it must also stop the work. A body rendered
 * outside a reasoning panel has no fold state and is always expanded.
 */
export const ReasoningFoldContext = React.createContext<boolean | null>(null);

/** The open state of the nearest reasoning panel, or null outside one. */
export function useReasoningFoldOpen(): boolean | null {
    return React.useContext(ReasoningFoldContext);
}

import React from "react";

/**
 * Fold state for a `<details>` that carries a reasoning body.
 *
 * The native disclosure toggle is the default action of the summary click, so
 * the browser runs it after the click handlers — React only learns about the
 * new state one `toggle` task later. A thought that keeps streaming in that
 * window is parsed once more than it needs to be, and the panel state trails
 * the DOM by a task.
 *
 * The title therefore owns the open state: it cancels the native toggle and
 * flips the state itself, so the fold lands in the same tick as the click.
 * The `toggle` event stays as the safety net for anything that changes the
 * attribute outside React — keyboard activation, a script, or a browser that
 * ignores the cancelled default action. It only ever confirms what the DOM
 * already shows, so it can never fight the click handler.
 */
export function useAssistantReasoningFold(): {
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
    const [isOpen, setIsOpen] = React.useState(true);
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

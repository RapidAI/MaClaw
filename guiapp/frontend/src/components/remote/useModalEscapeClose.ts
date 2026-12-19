import { useEffect, useRef } from "react";

// Open Esc-aware modals, oldest first. Modals stack (the Skill edit form opens
// over the Skill detail view), and only the most recently opened one reacts to
// Escape, so one keypress closes one layer.
const escapeCloseStack: symbol[] = [];

/**
 * Closes a modal when the user presses Escape, unless `disabled` (e.g. busy).
 * `onClose` and `disabled` are read through refs, so neither re-subscribes the
 * window listener; the subscription follows `active` only.
 *
 * A `CustomDialog` prompt opened on top keeps handling Escape itself: it
 * listens on window in the capture phase and stops propagation.
 */
export function useModalEscapeClose(active: boolean, onClose: () => void, disabled = false) {
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const disabledRef = useRef(disabled);
    disabledRef.current = disabled;

    useEffect(() => {
        if (!active) return;
        const token = Symbol("escape-close");
        escapeCloseStack.push(token);
        const handleKeyDown = (e: KeyboardEvent) => {
            if (e.key !== "Escape") return;
            if (disabledRef.current) return;
            if (escapeCloseStack[escapeCloseStack.length - 1] !== token) return;
            onCloseRef.current();
        };
        window.addEventListener("keydown", handleKeyDown);
        return () => {
            const index = escapeCloseStack.indexOf(token);
            if (index >= 0) escapeCloseStack.splice(index, 1);
            window.removeEventListener("keydown", handleKeyDown);
        };
    }, [active]);
}

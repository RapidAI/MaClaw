import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { isPlainEnter } from "./assistantInputShortcuts";
import { buildInputHistoryIndex, matchHistoryPrefixInIndex } from "./inputHistoryAutocompleteUtils";

const EMPTY_MATCHES: string[] = [];

interface UseInputHistoryAutocompleteOptions {
    inputValue: string;
    submittedPrompts: readonly string[];
    applyInputValue: (next: string) => void;
    inputRef: RefObject<HTMLTextAreaElement | null>;
    /** When true (e.g. IME composing), keep list closed. */
    disabled?: boolean;
}

export function useInputHistoryAutocomplete({
    inputValue,
    submittedPrompts,
    applyInputValue,
    inputRef,
    disabled = false,
}: UseInputHistoryAutocompleteOptions) {
    // The history is indexed once per version instead of being walked on every
    // keystroke: the prefix lookup only visits the rows that share the draft's
    // first character.
    const historyIndex = useMemo(() => buildInputHistoryIndex(submittedPrompts), [submittedPrompts]);

    // Always compute raw matches so disable (IME / busy) only hides the popup
    // and does not wipe sticky Esc-dismiss or match identity.
    //
    // The array keeps its identity while the suggestions are unchanged, so the
    // memoized suggestion list is not re-rendered for every keystroke that
    // does not change what is suggested.
    const prevMatchesRef = useRef<string[]>(EMPTY_MATCHES);
    const rawMatches = useMemo(() => {
        const next = matchHistoryPrefixInIndex(inputValue, historyIndex);
        const prev = prevMatchesRef.current;
        if (prev.length === next.length && next.every((text, i) => text === prev[i])) return prev;
        prevMatchesRef.current = next;
        return next;
    }, [inputValue, historyIndex]);
    const matches = disabled ? EMPTY_MATCHES : rawMatches;

    const [open, setOpen] = useState(false);
    const [selectedIndex, setSelectedIndexState] = useState(0);
    // After Esc/accept, stay closed until the draft text changes.
    const dismissedForInputRef = useRef<string | null>(null);
    const prevMatchSetRef = useRef<string[]>(EMPTY_MATCHES);

    useEffect(() => {
        if (disabled) {
            setOpen(false);
            // Keep dismissedForInputRef / selection identity across temporary disable.
            return;
        }
        if (rawMatches.length === 0) {
            setOpen(false);
            setSelectedIndexState(0);
            // Clear sticky dismiss so retyping the same prefix after clearing can reopen.
            dismissedForInputRef.current = null;
            prevMatchSetRef.current = rawMatches;
            return;
        }
        if (dismissedForInputRef.current === inputValue) {
            setOpen(false);
            return;
        }
        dismissedForInputRef.current = null;
        setOpen(true);
        // Reset highlight only when the suggestion set identity changes (not when the
        // draft grows but still yields the same completions).
        if (prevMatchSetRef.current !== rawMatches) {
            prevMatchSetRef.current = rawMatches;
            setSelectedIndexState(0);
        }
        // eslint-disable-next-line react-hooks/exhaustive-deps -- rawMatches identity captures the suggestion set
    }, [disabled, rawMatches, rawMatches.length, inputValue]);

    const safeSelectedIndex = rawMatches.length === 0
        ? 0
        : Math.max(0, Math.min(selectedIndex, rawMatches.length - 1));
    const isOpen = !disabled && open && rawMatches.length > 0;

    const inputValueRef = useRef(inputValue);
    inputValueRef.current = inputValue;
    const rawMatchesLenRef = useRef(rawMatches.length);
    rawMatchesLenRef.current = rawMatches.length;
    const isOpenRef = useRef(isOpen);
    isOpenRef.current = isOpen;

    const setSelectedIndex = useCallback((index: number) => {
        const len = rawMatchesLenRef.current;
        if (len === 0) {
            setSelectedIndexState(0);
            return;
        }
        setSelectedIndexState(Math.max(0, Math.min(index, len - 1)));
    }, []);

    const dismiss = useCallback(() => {
        dismissedForInputRef.current = inputValueRef.current;
        setOpen(false);
        setSelectedIndexState(0);
    }, []);

    const accept = useCallback((index = safeSelectedIndex) => {
        if (disabled || !open || rawMatches.length === 0) return false;
        const pick = rawMatches[Math.max(0, Math.min(index, rawMatches.length - 1))];
        if (!pick) return false;
        applyInputValue(pick);
        // Sticky-close on the completed value so accepting a mid-length item
        // (e.g. "hello" while "hello world" exists) does not immediately reopen.
        dismissedForInputRef.current = pick;
        setOpen(false);
        setSelectedIndexState(0);
        requestAnimationFrame(() => {
            const el = inputRef.current;
            if (!el) return;
            el.focus();
            const end = pick.length;
            el.setSelectionRange(end, end);
        });
        return true;
    }, [applyInputValue, disabled, inputRef, open, rawMatches, safeSelectedIndex]);

    const moveSelection = useCallback((delta: number) => {
        if (disabled || !open || rawMatches.length === 0) return false;
        const len = rawMatches.length;
        setSelectedIndexState((prev) => {
            const clamped = Math.max(0, Math.min(prev, len - 1));
            const next = clamped + delta;
            if (next < 0) return len - 1;
            if (next >= len) return 0;
            return next;
        });
        return true;
    }, [disabled, open, rawMatches.length]);

    // Stable identities for keyboard + list clicks; always delegate to latest impls.
    const acceptRef = useRef(accept);
    acceptRef.current = accept;
    const moveSelectionRef = useRef(moveSelection);
    moveSelectionRef.current = moveSelection;
    const dismissRef = useRef(dismiss);
    dismissRef.current = dismiss;

    const acceptStable = useCallback((index?: number) => {
        return index === undefined ? acceptRef.current() : acceptRef.current(index);
    }, []);

    /**
     * Returns true when the key event was handled by autocomplete
     * (caller should preventDefault / skip send & history recall).
     */
    const handleKeyDown = useCallback((event: KeyboardEvent<HTMLTextAreaElement>): boolean => {
        if (!isOpenRef.current) return false;

        if (event.key === "ArrowDown") {
            event.preventDefault();
            moveSelectionRef.current(1);
            return true;
        }
        if (event.key === "ArrowUp") {
            event.preventDefault();
            moveSelectionRef.current(-1);
            return true;
        }
        if (event.key === "Escape") {
            event.preventDefault();
            dismissRef.current();
            return true;
        }
        // Plain Enter completes; modified Enter stays with the textarea.
        if (isPlainEnter(event)) {
            event.preventDefault();
            acceptRef.current();
            return true;
        }
        // Tab completes; Shift+Tab must fall through for reverse focus navigation.
        if (
            event.key === "Tab"
            && !event.shiftKey
            && !event.ctrlKey
            && !event.metaKey
            && !event.altKey
        ) {
            event.preventDefault();
            acceptRef.current();
            return true;
        }
        return false;
    }, []);

    return useMemo(
        () => ({
            open: isOpen,
            matches,
            selectedIndex: safeSelectedIndex,
            setSelectedIndex,
            accept: acceptStable,
            dismiss,
            handleKeyDown,
        }),
        [isOpen, matches, safeSelectedIndex, setSelectedIndex, acceptStable, dismiss, handleKeyDown],
    );
}

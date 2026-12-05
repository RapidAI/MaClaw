/**
 * Generic primitive for a capped nested pane inside the transcript: it pins
 * the pane to its own bottom while content grows and stops following once the
 * reader scrolls up.
 *
 * NO CURRENT CALLER (2026-12-05): the thinking surface became inline (no
 * inner scroll box), so the reasoning panel and the coding timeline stopped
 * using this hook. It is kept as the primitive for the next capped nested
 * pane; do not assume the thinking pane still pins itself — it does not.
 */
import { useCallback, useEffect, useLayoutEffect, useRef } from "react";
import {
    ASSISTANT_REASONING_NEAR_BOTTOM_PX,
    applyUserScrollFollow,
    isAwayFromBottom,
    runPinnedScroll,
    shouldIgnoreNestedScrollIntent,
    tryPinNestedScroll,
    type AssistantScrollIntentEvent,
} from "./assistantOutputScrollLogic";

export function useNestedPinnedScroll(active: boolean, contentKey: string) {
    const bodyRef = useRef<HTMLDivElement | null>(null);
    const contentRef = useRef<HTMLDivElement | null>(null);
    const pinnedRef = useRef(true);
    const userIntentRef = useRef(false);
    const programmaticRef = useRef(false);
    const rafRef = useRef<number | null>(null);

    const applyScroll = useCallback((_behavior?: ScrollBehavior) => {
        const el = bodyRef.current;
        // A covered transcript is display:none. scrollHeight is 0 there, and
        // writing it would pin the thought to the top once the cover lifts.
        if (!el || !active || el.closest("[hidden]")) return;
        programmaticRef.current = true;
        try {
            if (tryPinNestedScroll(el, pinnedRef.current, userIntentRef.current) === "abandoned") {
                pinnedRef.current = false;
            }
        } finally {
            programmaticRef.current = false;
        }
    }, [active]);

    const cancelScheduled = useCallback(() => {
        if (rafRef.current == null || typeof cancelAnimationFrame !== "function") return;
        cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
    }, []);

    const pinToBottom = useCallback((settleFrames = 1) => {
        const el = bodyRef.current;
        if (!el || !pinnedRef.current) return;
        if (userIntentRef.current && isAwayFromBottom(el, ASSISTANT_REASONING_NEAR_BOTTOM_PX)) {
            pinnedRef.current = false;
            cancelScheduled();
            return;
        }
        runPinnedScroll(
            applyScroll,
            cancelScheduled,
            (id) => { rafRef.current = id; },
            "auto",
            false,
            false,
            settleFrames,
        );
    }, [applyScroll, cancelScheduled]);

    useLayoutEffect(() => {
        if (!active) {
            pinnedRef.current = true;
            userIntentRef.current = false;
            return;
        }
        if (bodyRef.current?.closest("[hidden]")) return;
        pinToBottom(1);
        return cancelScheduled;
    }, [active, contentKey, pinToBottom, cancelScheduled]);

    useEffect(() => {
        const content = contentRef.current;
        if (!content || !active || typeof ResizeObserver === "undefined") return;
        const observer = new ResizeObserver(() => {
            if (pinnedRef.current) applyScroll();
        });
        observer.observe(content);
        return () => observer.disconnect();
    }, [active, applyScroll]);

    const handleUserScrollIntent = useCallback((event?: AssistantScrollIntentEvent) => {
        if (!shouldIgnoreNestedScrollIntent(event)) userIntentRef.current = true;
    }, []);

    const handleScroll = useCallback(() => {
        const el = bodyRef.current;
        if (programmaticRef.current || !el) return;
        const next = applyUserScrollFollow(
            userIntentRef.current,
            isAwayFromBottom(el, ASSISTANT_REASONING_NEAR_BOTTOM_PX),
            !pinnedRef.current,
        );
        pinnedRef.current = !next.userScrolledUp;
        userIntentRef.current = next.userIntent;
    }, []);

    return { bodyRef, contentRef, handleScroll, handleUserScrollIntent };
}

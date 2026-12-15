import { useCallback, useEffect, useRef } from "react";

const MIN_SPLIT_RATIO = 0.2;
const MAX_SPLIT_RATIO = 0.8;

export function useAssistantPreviewResize(setSplitRatio: (ratio: number) => void) {
    const activeCleanupRef = useRef<(() => void) | null>(null);

    useEffect(() => () => {
        activeCleanupRef.current?.();
        activeCleanupRef.current = null;
    }, []);

    return useCallback((startEvent?: MouseEvent | PointerEvent | number) => {
        if (typeof startEvent === "number") {
            setSplitRatio(Math.max(MIN_SPLIT_RATIO, Math.min(MAX_SPLIT_RATIO, startEvent)));
            return;
        }
        const container = document.querySelector('[data-testid="ai-panel-root"]') as HTMLElement | null;
        if (!container) return;

        activeCleanupRef.current?.();

        // A pointer drag also fires compatibility mouse events. Subscribing to
        // both families applied every move twice (two layout reads and two
        // state writes per event), so pick exactly one from the start event.
        const usePointer = typeof document !== "undefined"
            && typeof PointerEvent !== "undefined"
            && !!startEvent
            && "pointerId" in startEvent;
        const pointerId = usePointer ? (startEvent as PointerEvent).pointerId : null;
        // The container does not resize during a drag; read its box once.
        const rect = container.getBoundingClientRect();
        let lastRatio = Number.NaN;
        const applyRatio = (clientX: number) => {
            if (rect.width <= 0) return;
            const nextRatio = Math.max(MIN_SPLIT_RATIO, Math.min(MAX_SPLIT_RATIO, (clientX - rect.left) / rect.width));
            if (nextRatio === lastRatio) return;
            lastRatio = nextRatio;
            setSplitRatio(nextRatio);
        };

        const onPointerMove = (e: PointerEvent) => {
            if (pointerId !== null && e.pointerId !== pointerId) return;
            e.preventDefault();
            applyRatio(e.clientX);
        };
        const onMouseMove = (e: MouseEvent) => applyRatio(e.clientX);
        const stopResize = () => {
            document.removeEventListener("pointermove", onPointerMove);
            document.removeEventListener("pointerup", stopResize);
            document.removeEventListener("pointercancel", stopResize);
            document.removeEventListener("mousemove", onMouseMove);
            document.removeEventListener("mouseup", stopResize);
            document.body.style.cursor = "";
            document.body.style.userSelect = "";
            if (activeCleanupRef.current === stopResize) {
                activeCleanupRef.current = null;
            }
        };
        activeCleanupRef.current = stopResize;
        document.body.style.cursor = "col-resize";
        document.body.style.userSelect = "none";
        if (usePointer) {
            document.addEventListener("pointermove", onPointerMove, { passive: false });
            document.addEventListener("pointerup", stopResize);
            document.addEventListener("pointercancel", stopResize);
        } else {
            document.addEventListener("mousemove", onMouseMove);
            document.addEventListener("mouseup", stopResize);
        }
    }, [setSplitRatio]);
}

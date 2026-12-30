import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";

export const COMPANION_MIN_ZOOM = 0.5;
export const COMPANION_MAX_ZOOM = 4;
export const COMPANION_ZOOM_STEP = 0.25;
const COMPANION_ZOOM_SETTLE_MS = 140;

/** WebKit/Safari trackpad pinch event (fired by WKWebView on macOS). */
interface WebKitGestureEvent extends UIEvent {
    scale: number;
    rotation?: number;
    clientX?: number;
    clientY?: number;
}

export function clampCompanionZoom(value: number): number {
    if (!Number.isFinite(value)) return 1;
    const clamped = Math.min(COMPANION_MAX_ZOOM, Math.max(COMPANION_MIN_ZOOM, value));
    return Math.round(clamped * 1000) / 1000;
}

export function formatCompanionZoomPercent(zoom: number): string {
    return `${Math.round(clampCompanionZoom(zoom) * 100)}%`;
}

function touchDistance(a: Touch, b: Touch): number {
    return Math.hypot(b.clientX - a.clientX, b.clientY - a.clientY);
}

function touchMidpoint(a: Touch, b: Touch): { x: number; y: number } {
    return { x: (a.clientX + b.clientX) / 2, y: (a.clientY + b.clientY) / 2 };
}

function isEditableTarget(target: EventTarget | null): boolean {
    const el = target as HTMLElement | null;
    if (!el || typeof el.closest !== "function") return false;
    return Boolean(el.closest("input, textarea, select, [contenteditable='true']"));
}

export interface CompanionTouchZoomOptions {
    /** Called to keep a focal point stable in a scrollable container. */
    scrollerRef: RefObject<HTMLElement | null>;
    /** Optional wider container for Cmd/Ctrl +/-/0 keyboard zoom (defaults to `scrollerRef`). */
    keyTargetRef?: RefObject<HTMLElement | null>;
    /** Set false to disable gesture listeners (e.g. while loading). */
    enabled?: boolean;
    /** Debounce window before `renderZoom` catches up with `zoom`. */
    settleMs?: number;
    /** Optional initial zoom multiplier. */
    initialZoom?: number;
}

export interface CompanionTouchZoomState {
    /** Live zoom factor (updates immediately during pinch gestures). */
    zoom: number;
    /** Settled zoom factor for expensive re-rasterization (e.g. pdf.js). */
    renderZoom: number;
    /** True while an active pinch gesture is in progress. */
    isPinching: boolean;
    setZoom: (next: number, focal?: { x: number; y: number }) => void;
    zoomIn: () => void;
    zoomOut: () => void;
    resetZoom: () => void;
}

/**
 * Shared macOS trackpad & multi-touch pinch-to-zoom controller for companion
 * reading surfaces. Handles:
 *   - WebKit/WKWebView trackpad gestures (`gesturestart`/`gesturechange`/`gestureend`)
 *   - Trackpad/mouse pinch wheel (`wheel` with `ctrlKey` or `metaKey`)
 *   - Two-finger touch pinch (`touchstart`/`touchmove`/`touchend`/`touchcancel`)
 *   - Keyboard zoom (`Cmd/Ctrl` + `+` / `-` / `0`) inside the reader surface
 */
export function useCompanionTouchZoom({
    scrollerRef,
    keyTargetRef,
    enabled = true,
    settleMs = COMPANION_ZOOM_SETTLE_MS,
    initialZoom = 1,
}: CompanionTouchZoomOptions): CompanionTouchZoomState {
    const [zoom, setZoomState] = useState(() => clampCompanionZoom(initialZoom));
    const [renderZoom, setRenderZoom] = useState(() => clampCompanionZoom(initialZoom));
    const [isPinching, setIsPinching] = useState(false);

    const zoomRef = useRef(zoom);
    zoomRef.current = zoom;
    const settleTimerRef = useRef<number>(0);
    const pendingAnchorRef = useRef<{
        ratio: number;
        clientX: number;
        clientY: number;
    } | null>(null);

    const scheduleRenderZoom = useCallback((next: number, immediate = false) => {
        if (settleTimerRef.current) {
            window.clearTimeout(settleTimerRef.current);
            settleTimerRef.current = 0;
        }
        if (immediate || settleMs <= 0) {
            setRenderZoom(next);
            return;
        }
        settleTimerRef.current = window.setTimeout(() => {
            settleTimerRef.current = 0;
            setRenderZoom(zoomRef.current);
        }, settleMs);
    }, [settleMs]);

    const applyZoom = useCallback((raw: number, focal?: { x: number; y: number }, immediate = false) => {
        const next = clampCompanionZoom(raw);
        const prev = zoomRef.current;
        if (Math.abs(next - prev) < 0.001) {
            if (immediate) scheduleRenderZoom(next, true);
            return;
        }
        const scroller = scrollerRef.current;
        if (scroller && focal) {
            // Accumulate ratios when multiple 120Hz pinch events arrive before
            // React commits, so the focal point never drifts.
            const existing = pendingAnchorRef.current;
            pendingAnchorRef.current = {
                ratio: (existing ? existing.ratio : 1) * (next / prev),
                clientX: focal.x,
                clientY: focal.y,
            };
        } else if (!focal) {
            pendingAnchorRef.current = null;
        }
        zoomRef.current = next;
        setZoomState(next);
        scheduleRenderZoom(next, immediate);
    }, [scheduleRenderZoom, scrollerRef]);

    // Apply focal-point scroll adjustment before paint so pinching never jitters.
    useLayoutEffect(() => {
        const anchor = pendingAnchorRef.current;
        const scroller = scrollerRef.current;
        if (!anchor || !scroller) return;
        pendingAnchorRef.current = null;
        const rect = scroller.getBoundingClientRect();
        const offsetX = anchor.clientX - rect.left;
        const offsetY = anchor.clientY - rect.top;
        const contentX = scroller.scrollLeft + offsetX;
        const contentY = scroller.scrollTop + offsetY;
        const nextScrollLeft = contentX * anchor.ratio - offsetX;
        const nextScrollTop = contentY * anchor.ratio - offsetY;
        if (Number.isFinite(nextScrollLeft)) scroller.scrollLeft = Math.max(0, nextScrollLeft);
        if (Number.isFinite(nextScrollTop)) scroller.scrollTop = Math.max(0, nextScrollTop);
    }, [zoom, scrollerRef]);

    useEffect(() => () => {
        if (settleTimerRef.current) {
            window.clearTimeout(settleTimerRef.current);
            settleTimerRef.current = 0;
        }
    }, []);

    const setZoom = useCallback((next: number, focal?: { x: number; y: number }) => {
        applyZoom(next, focal, true);
    }, [applyZoom]);

    const zoomIn = useCallback(() => {
        const next = Math.round((zoomRef.current + COMPANION_ZOOM_STEP) / COMPANION_ZOOM_STEP) * COMPANION_ZOOM_STEP;
        applyZoom(next, undefined, true);
    }, [applyZoom]);

    const zoomOut = useCallback(() => {
        const next = Math.round((zoomRef.current - COMPANION_ZOOM_STEP) / COMPANION_ZOOM_STEP) * COMPANION_ZOOM_STEP;
        applyZoom(next, undefined, true);
    }, [applyZoom]);

    const resetZoom = useCallback(() => {
        applyZoom(1, undefined, true);
    }, [applyZoom]);

    useEffect(() => {
        const scroller = scrollerRef.current;
        if (!enabled || !scroller) return undefined;

        let gestureActive = false;
        let gestureStartZoom = 1;
        let touchStartDistance = 0;
        let touchStartZoom = 1;
        let pointerCenter: { x: number; y: number } | undefined;

        const updateCenter = (event: MouseEvent) => {
            pointerCenter = { x: event.clientX, y: event.clientY };
        };

        const onWheel = (event: WheelEvent) => {
            // macOS trackpad pinch reports ctrlKey=true on wheel events in Chromium
            // and modern WKWebView; metaKey covers Cmd+scroll.
            if (!event.ctrlKey && !event.metaKey) return;
            event.preventDefault();
            event.stopPropagation();
            // Avoid double-zooming if WKWebView emits both gesture* and ctrl+wheel.
            if (gestureActive) return;
            const rawDelta = event.deltaMode === 1
                ? event.deltaY * 16
                : event.deltaMode === 2
                    ? event.deltaY * 400
                    : event.deltaY;
            const delta = Math.max(-120, Math.min(120, rawDelta));
            const factor = Math.exp(-delta * 0.006);
            applyZoom(zoomRef.current * factor, { x: event.clientX, y: event.clientY }, false);
        };

        const onGestureStart = (rawEvent: Event) => {
            const event = rawEvent as WebKitGestureEvent;
            event.preventDefault();
            gestureActive = true;
            gestureStartZoom = zoomRef.current;
            setIsPinching(true);
        };

        const onGestureChange = (rawEvent: Event) => {
            const event = rawEvent as WebKitGestureEvent;
            event.preventDefault();
            if (!gestureActive) {
                gestureActive = true;
                gestureStartZoom = zoomRef.current;
            }
            const scale = Number.isFinite(event.scale) && event.scale > 0 ? event.scale : 1;
            const focal = typeof event.clientX === "number" && typeof event.clientY === "number"
                ? { x: event.clientX, y: event.clientY }
                : pointerCenter;
            applyZoom(gestureStartZoom * scale, focal, false);
        };

        const onGestureEnd = (rawEvent: Event) => {
            const event = rawEvent as WebKitGestureEvent;
            event.preventDefault();
            if (!gestureActive) return;
            gestureActive = false;
            setIsPinching(false);
            scheduleRenderZoom(zoomRef.current, true);
        };

        const onTouchStart = (event: TouchEvent) => {
            if (event.touches.length === 2) {
                const distance = touchDistance(event.touches[0], event.touches[1]);
                if (distance > 0) {
                    touchStartDistance = distance;
                    touchStartZoom = zoomRef.current;
                    setIsPinching(true);
                }
            } else if (touchStartDistance > 0 && event.touches.length < 2) {
                touchStartDistance = 0;
                setIsPinching(false);
                scheduleRenderZoom(zoomRef.current, true);
            }
        };

        const onTouchMove = (event: TouchEvent) => {
            if (event.touches.length !== 2 || touchStartDistance <= 0) return;
            const distance = touchDistance(event.touches[0], event.touches[1]);
            if (distance <= 0) return;
            event.preventDefault();
            const midpoint = touchMidpoint(event.touches[0], event.touches[1]);
            applyZoom(touchStartZoom * (distance / touchStartDistance), midpoint, false);
        };

        const onTouchEnd = (event: TouchEvent) => {
            if (event.touches.length < 2 && touchStartDistance > 0) {
                touchStartDistance = 0;
                setIsPinching(false);
                scheduleRenderZoom(zoomRef.current, true);
            }
        };

        const onKeyDown = (event: KeyboardEvent) => {
            if ((!event.metaKey && !event.ctrlKey) || event.altKey) return;
            if (isEditableTarget(event.target)) return;
            if (event.key === "=" || event.key === "+") {
                event.preventDefault();
                zoomIn();
            } else if (event.key === "-" || event.key === "_") {
                event.preventDefault();
                zoomOut();
            } else if (event.key === "0") {
                event.preventDefault();
                resetZoom();
            }
        };

        const keyTarget = keyTargetRef?.current ?? scroller;
        scroller.addEventListener("mousemove", updateCenter, { passive: true });
        scroller.addEventListener("wheel", onWheel, { passive: false });
        scroller.addEventListener("gesturestart", onGestureStart, { passive: false });
        scroller.addEventListener("gesturechange", onGestureChange, { passive: false });
        scroller.addEventListener("gestureend", onGestureEnd, { passive: false });
        scroller.addEventListener("touchstart", onTouchStart, { passive: true });
        scroller.addEventListener("touchmove", onTouchMove, { passive: false });
        scroller.addEventListener("touchend", onTouchEnd, { passive: true });
        scroller.addEventListener("touchcancel", onTouchEnd, { passive: true });
        keyTarget.addEventListener("keydown", onKeyDown);

        return () => {
            scroller.removeEventListener("mousemove", updateCenter);
            scroller.removeEventListener("wheel", onWheel);
            scroller.removeEventListener("gesturestart", onGestureStart);
            scroller.removeEventListener("gesturechange", onGestureChange);
            scroller.removeEventListener("gestureend", onGestureEnd);
            scroller.removeEventListener("touchstart", onTouchStart);
            scroller.removeEventListener("touchmove", onTouchMove);
            scroller.removeEventListener("touchend", onTouchEnd);
            scroller.removeEventListener("touchcancel", onTouchEnd);
            keyTarget.removeEventListener("keydown", onKeyDown);
        };
    }, [applyZoom, enabled, keyTargetRef, resetZoom, scheduleRenderZoom, scrollerRef, zoomIn, zoomOut]);

    return {
        zoom,
        renderZoom,
        isPinching,
        setZoom,
        zoomIn,
        zoomOut,
        resetZoom,
    };
}

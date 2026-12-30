// @vitest-environment jsdom
import { useRef } from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import {
    clampCompanionZoom,
    formatCompanionZoomPercent,
    useCompanionTouchZoom,
} from "./useCompanionTouchZoom";

afterEach(() => cleanup());

function Harness() {
    const ref = useRef<HTMLDivElement>(null);
    const { zoom, renderZoom, isPinching, zoomIn, zoomOut, resetZoom } = useCompanionTouchZoom({
        scrollerRef: ref,
        settleMs: 0,
    });
    return (
        <div>
            <div ref={ref} data-testid="scroller" tabIndex={-1}>
                <input data-testid="editor" />
            </div>
            <span data-testid="zoom">{zoom}</span>
            <span data-testid="render-zoom">{renderZoom}</span>
            <span data-testid="pinching">{String(isPinching)}</span>
            <button type="button" data-testid="in" onClick={zoomIn}>+</button>
            <button type="button" data-testid="out" onClick={zoomOut}>-</button>
            <button type="button" data-testid="reset" onClick={resetZoom}>reset</button>
        </div>
    );
}

describe("useCompanionTouchZoom", () => {
    it("clamps and formats zoom percentages", () => {
        expect(clampCompanionZoom(0.1)).toBe(0.5);
        expect(clampCompanionZoom(10)).toBe(4);
        expect(clampCompanionZoom(Number.NaN)).toBe(1);
        expect(formatCompanionZoomPercent(1.25)).toBe("125%");
    });

    it("handles button zoom in, out, and reset", () => {
        render(<Harness />);
        expect(screen.getByTestId("zoom").textContent).toBe("1");
        fireEvent.click(screen.getByTestId("in"));
        expect(screen.getByTestId("zoom").textContent).toBe("1.25");
        fireEvent.click(screen.getByTestId("out"));
        expect(screen.getByTestId("zoom").textContent).toBe("1");
        fireEvent.click(screen.getByTestId("in"));
        fireEvent.click(screen.getByTestId("reset"));
        expect(screen.getByTestId("zoom").textContent).toBe("1");
    });

    it("handles macOS WebKit gesturestart/gesturechange/gestureend pinch", () => {
        render(<Harness />);
        const scroller = screen.getByTestId("scroller");
        act(() => {
            const start = new Event("gesturestart", { bubbles: true, cancelable: true }) as Event & { scale: number };
            start.scale = 1;
            scroller.dispatchEvent(start);
        });
        expect(screen.getByTestId("pinching").textContent).toBe("true");
        act(() => {
            const change = new Event("gesturechange", { bubbles: true, cancelable: true }) as Event & { scale: number };
            change.scale = 1.6;
            scroller.dispatchEvent(change);
        });
        expect(Number(screen.getByTestId("zoom").textContent)).toBeCloseTo(1.6, 2);
        act(() => {
            const end = new Event("gestureend", { bubbles: true, cancelable: true }) as Event & { scale: number };
            end.scale = 1.6;
            scroller.dispatchEvent(end);
        });
        expect(screen.getByTestId("pinching").textContent).toBe("false");
        expect(Number(screen.getByTestId("render-zoom").textContent)).toBeCloseTo(1.6, 2);
    });

    it("handles trackpad ctrl+wheel pinch zoom", () => {
        render(<Harness />);
        const scroller = screen.getByTestId("scroller");
        act(() => {
            scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, ctrlKey: true, bubbles: true, cancelable: true }));
        });
        expect(Number(screen.getByTestId("zoom").textContent)).toBeGreaterThan(1);
    });

    it("handles two-finger touch pinch zoom", () => {
        render(<Harness />);
        const scroller = screen.getByTestId("scroller");
        const makeTouchEvent = (type: string, points: Array<{ clientX: number; clientY: number }>) => {
            const event = new Event(type, { bubbles: true, cancelable: true });
            Object.defineProperty(event, "touches", { value: points });
            return event;
        };
        act(() => {
            scroller.dispatchEvent(makeTouchEvent("touchstart", [
                { clientX: 0, clientY: 0 },
                { clientX: 100, clientY: 0 },
            ]));
        });
        expect(screen.getByTestId("pinching").textContent).toBe("true");
        act(() => {
            scroller.dispatchEvent(makeTouchEvent("touchmove", [
                { clientX: 0, clientY: 0 },
                { clientX: 200, clientY: 0 },
            ]));
        });
        expect(Number(screen.getByTestId("zoom").textContent)).toBeCloseTo(2, 2);
        act(() => {
            scroller.dispatchEvent(makeTouchEvent("touchend", []));
        });
        expect(screen.getByTestId("pinching").textContent).toBe("false");
    });

    it("handles Cmd/Ctrl +/-/0 keyboard zoom and ignores editable inputs", () => {
        render(<Harness />);
        const scroller = screen.getByTestId("scroller");
        const editor = screen.getByTestId("editor");

        fireEvent.keyDown(editor, { key: "=", metaKey: true });
        expect(screen.getByTestId("zoom").textContent).toBe("1");

        fireEvent.keyDown(scroller, { key: "=", metaKey: true });
        expect(screen.getByTestId("zoom").textContent).toBe("1.25");

        fireEvent.keyDown(scroller, { key: "-", ctrlKey: true });
        expect(screen.getByTestId("zoom").textContent).toBe("1");

        fireEvent.keyDown(scroller, { key: "+", metaKey: true });
        expect(screen.getByTestId("zoom").textContent).toBe("1.25");

        fireEvent.keyDown(scroller, { key: "0", metaKey: true });
        expect(screen.getByTestId("zoom").textContent).toBe("1");
    });

    it("accumulates focal-point scroll ratio across rapid pinch events in one batch", () => {
        render(<Harness />);
        const scroller = screen.getByTestId("scroller");
        Object.defineProperty(scroller, "scrollLeft", { value: 100, writable: true, configurable: true });
        Object.defineProperty(scroller, "scrollTop", { value: 200, writable: true, configurable: true });
        scroller.getBoundingClientRect = () => ({
            left: 0, top: 0, right: 400, bottom: 600, width: 400, height: 600, x: 0, y: 0, toJSON: () => ({}),
        });

        act(() => {
            const start = new Event("gesturestart", { bubbles: true, cancelable: true }) as Event & { scale: number };
            start.scale = 1;
            scroller.dispatchEvent(start);
            const change1 = new Event("gesturechange", { bubbles: true, cancelable: true }) as Event & { scale: number; clientX: number; clientY: number };
            change1.scale = 1.5;
            change1.clientX = 100;
            change1.clientY = 100;
            scroller.dispatchEvent(change1);
            const change2 = new Event("gesturechange", { bubbles: true, cancelable: true }) as Event & { scale: number; clientX: number; clientY: number };
            change2.scale = 2.0;
            change2.clientX = 100;
            change2.clientY = 100;
            scroller.dispatchEvent(change2);
        });

        // Total ratio is 2.0: contentX = 100 + 100 = 200 -> 200*2 - 100 = 300;
        // contentY = 200 + 100 = 300 -> 300*2 - 100 = 500.
        expect(scroller.scrollLeft).toBeCloseTo(300, 1);
        expect(scroller.scrollTop).toBeCloseTo(500, 1);
    });

    it("ignores ctrl+wheel while a WebKit gesture is active to prevent double-zoom", () => {
        render(<Harness />);
        const scroller = screen.getByTestId("scroller");
        act(() => {
            const start = new Event("gesturestart", { bubbles: true, cancelable: true }) as Event & { scale: number };
            start.scale = 1;
            scroller.dispatchEvent(start);
            const change = new Event("gesturechange", { bubbles: true, cancelable: true }) as Event & { scale: number };
            change.scale = 1.5;
            scroller.dispatchEvent(change);
            scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100, ctrlKey: true, bubbles: true, cancelable: true }));
        });
        expect(Number(screen.getByTestId("zoom").textContent)).toBeCloseTo(1.5, 2);
    });
});

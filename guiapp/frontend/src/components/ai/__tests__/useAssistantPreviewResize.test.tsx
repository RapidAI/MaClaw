// @vitest-environment jsdom
import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAssistantPreviewResize } from "../useAssistantPreviewResize";

function makeContainer() {
    document.body.innerHTML = '<div data-testid="ai-panel-root"></div>';
    const container = document.querySelector('[data-testid="ai-panel-root"]') as HTMLElement;
    container.getBoundingClientRect = () => ({
        x: 0, y: 0, left: 0, top: 0, right: 1000, bottom: 800, width: 1000, height: 800, toJSON: () => ({}),
    } as DOMRect);
    return container;
}

describe("useAssistantPreviewResize", () => {
    beforeEach(() => {
        document.body.innerHTML = "";
        document.body.style.cursor = "";
        document.body.style.userSelect = "";
    });

    it("handles a mouse drag with a single listener family and one update per move", () => {
        makeContainer();
        const setSplitRatio = vi.fn();
        const { result } = renderHook(() => useAssistantPreviewResize(setSplitRatio));

        result.current(new MouseEvent("mousedown", { clientX: 100 }));
        document.dispatchEvent(new MouseEvent("mousemove", { clientX: 300 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);
        expect(setSplitRatio).toHaveBeenLastCalledWith(0.3);

        // A compatibility pointermove must not apply the same position twice.
        document.dispatchEvent(new MouseEvent("pointermove", { clientX: 300 }));
        document.dispatchEvent(new MouseEvent("mousemove", { clientX: 300 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);

        document.dispatchEvent(new MouseEvent("mouseup"));
        document.dispatchEvent(new MouseEvent("mousemove", { clientX: 500 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);
        expect(document.body.style.cursor).toBe("");
    });

    it("uses only pointer listeners when the drag starts from a pointer event", () => {
        if (typeof PointerEvent === "undefined") return;
        makeContainer();
        const setSplitRatio = vi.fn();
        const { result } = renderHook(() => useAssistantPreviewResize(setSplitRatio));

        result.current(new PointerEvent("pointerdown", { pointerId: 7, clientX: 100 }));
        document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 7, clientX: 500 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);
        expect(setSplitRatio).toHaveBeenLastCalledWith(0.5);

        document.dispatchEvent(new MouseEvent("mousemove", { clientX: 700 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);

        document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 9, clientX: 800 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);

        document.dispatchEvent(new PointerEvent("pointerup", { pointerId: 7 }));
        document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 7, clientX: 900 }));
        expect(setSplitRatio).toHaveBeenCalledTimes(1);
    });
});

// @vitest-environment jsdom
import { render, cleanup } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

const listeners = new Map<string, (payload: unknown) => void>();
const unsubSpy = vi.fn();

vi.mock("../../wailsjs/runtime", () => ({
    EventsOn: (name: string, cb: (payload: unknown) => void) => {
        listeners.set(name, cb);
        return () => {
            listeners.delete(name);
            unsubSpy();
        };
    },
}));

import {
    canWailsResolveNativeFileDrop,
    dispatchNativeFileDropPayload,
    NATIVE_FILE_DROP_EVENT,
    useNativeFileDropTarget,
} from "./nativeFileDrop";

afterEach(() => {
    cleanup();
    listeners.clear();
    unsubSpy.mockClear();
    delete (document as unknown as { elementFromPoint?: unknown }).elementFromPoint;
    delete (window as unknown as { chrome?: unknown }).chrome;
    delete (window as unknown as { _wails?: unknown })._wails;
});

function DropZone({
    targetId,
    enabled = true,
    onDrop,
    children,
}: {
    targetId: string;
    enabled?: boolean;
    onDrop: (paths: string[]) => void;
    children?: React.ReactNode;
}) {
    const ref = useRef<HTMLDivElement | null>(null);
    useNativeFileDropTarget(ref, onDrop, { enabled, targetId });
    return (
        <div ref={ref} data-testid={targetId} data-file-drop-target={targetId}>
            {children}
        </div>
    );
}

describe("nativeFileDrop", () => {
    it("routes native file drop by hit-tested element and cleans up subscription on unmount", () => {
        const onDrop = vi.fn();
        const { getByTestId, unmount } = render(
            <DropZone targetId="ai-panel-body" onDrop={onDrop}>
                <textarea data-testid="ai-input" />
            </DropZone>,
        );

        expect(listeners.has(NATIVE_FILE_DROP_EVENT)).toBe(true);
        const textarea = getByTestId("ai-input");
        (document as unknown as { elementFromPoint: (x: number, y: number) => Element | null }).elementFromPoint = () => textarea;

        listeners.get(NATIVE_FILE_DROP_EVENT)?.({
            files: ["/Users/alice/spec.pdf", " ", "/Users/alice/spec.pdf", "/Users/alice/shot.png"],
            x: 120,
            y: 240,
        });

        expect(onDrop).toHaveBeenCalledTimes(1);
        expect(onDrop).toHaveBeenCalledWith(["/Users/alice/spec.pdf", "/Users/alice/shot.png"]);

        unmount();
        expect(unsubSpy).toHaveBeenCalledTimes(1);
    });

    it("prefers the deepest nested drop target when targets are nested", () => {
        const outerDrop = vi.fn();
        const innerDrop = vi.fn();
        const { getByTestId } = render(
            <DropZone targetId="outer" onDrop={outerDrop}>
                <DropZone targetId="inner" onDrop={innerDrop}>
                    <span data-testid="leaf" />
                </DropZone>
            </DropZone>,
        );

        const leaf = getByTestId("leaf");
        (document as unknown as { elementFromPoint: (x: number, y: number) => Element | null }).elementFromPoint = () => leaf;

        expect(dispatchNativeFileDropPayload({ files: ["/tmp/a.txt"], x: 10, y: 10 })).toBe(true);
        expect(innerDrop).toHaveBeenCalledWith(["/tmp/a.txt"]);
        expect(outerDrop).not.toHaveBeenCalled();
    });

    it("falls back to nested child data-file-drop-target attribute when elementFromPoint is unavailable", () => {
        const panelDrop = vi.fn();
        render(
            <DropZone targetId="ai-panel-body" onDrop={panelDrop}>
                <div data-file-drop-target="ai-composer" />
            </DropZone>,
        );

        expect(dispatchNativeFileDropPayload({
            files: ["/Users/alice/readme.md"],
            x: 50,
            y: 50,
            target: "ai-composer",
        })).toBe(true);
        expect(panelDrop).toHaveBeenCalledWith(["/Users/alice/readme.md"]);
    });

    it("skips disabled or hidden targets", () => {
        const disabledDrop = vi.fn();
        const { getByTestId } = render(
            <DropZone targetId="ai-panel-body" enabled={false} onDrop={disabledDrop} />,
        );
        const zone = getByTestId("ai-panel-body");
        (document as unknown as { elementFromPoint: (x: number, y: number) => Element | null }).elementFromPoint = () => zone;

        expect(dispatchNativeFileDropPayload({ files: ["/tmp/a.txt"], x: 5, y: 5, target: "ai-panel-body" })).toBe(false);
        expect(disabledDrop).not.toHaveBeenCalled();
    });

    it("detects WebView2 native path resolution capability", () => {
        expect(canWailsResolveNativeFileDrop()).toBe(false);
        (window as unknown as { chrome: unknown }).chrome = {
            webview: { postMessageWithAdditionalObjects: vi.fn() },
        };
        (window as unknown as { _wails: unknown })._wails = {
            flags: { enableFileDrop: true },
        };
        expect(canWailsResolveNativeFileDrop()).toBe(true);
    });
});

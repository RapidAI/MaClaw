import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useComposerDraft, useDraftTextGate } from "../useComposerDraft";

afterEach(() => {
    vi.useRealTimers();
});

describe("useComposerDraft", () => {
    it("publishes a typed draft on a trailing tick, not on the keystroke", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useComposerDraft(""));

        act(() => { result.current.schedule("h"); });
        act(() => { result.current.schedule("he"); });
        // The owner still holds the old draft: a keystroke must not make the
        // owner re-render.
        expect(result.current.value).toBe("");

        act(() => { vi.advanceTimersByTime(200); });
        expect(result.current.value).toBe("he");
    });

    it("coalesces a burst of keystrokes into one publish", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useComposerDraft(""));

        act(() => {
            result.current.schedule("h");
            vi.advanceTimersByTime(100);
            result.current.schedule("he");
            vi.advanceTimersByTime(100);
            result.current.schedule("hello");
        });
        expect(result.current.value).toBe("");

        act(() => { vi.advanceTimersByTime(200); });
        expect(result.current.value).toBe("hello");
    });

    it("replaces the draft at once and marks it as an external write", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useComposerDraft(""));

        act(() => { result.current.schedule("typed"); });
        const epochBefore = result.current.epoch;
        act(() => { result.current.replace("inserted"); });

        expect(result.current.value).toBe("inserted");
        expect(result.current.epoch).toBe(epochBefore + 1);

        // A queued publish must not resurrect the typed text.
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.value).toBe("inserted");
    });

    it("ignores the echo of its own draft but follows a real owner change", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useComposerDraft(""));

        act(() => { result.current.schedule("typed"); });
        act(() => { vi.advanceTimersByTime(200); });
        const epochBefore = result.current.epoch;

        // The owner persisted what we handed it and hands the same text back.
        act(() => { result.current.adopt("typed"); });
        expect(result.current.epoch).toBe(epochBefore);

        // A value the owner produced on its own is a real change.
        act(() => { result.current.adopt("restored"); });
        expect(result.current.value).toBe("restored");
        expect(result.current.epoch).toBe(epochBefore + 1);
    });

    it("follows an owner write that takes the field", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useComposerDraft(""));

        act(() => { result.current.schedule("typed"); });
        const epochBefore = result.current.epoch;

        act(() => { result.current.adopt("restored from storage"); });

        expect(result.current.value).toBe("restored from storage");
        expect(result.current.epoch).toBe(epochBefore + 1);
    });

    it("flushes a queued draft on demand", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useComposerDraft(""));

        act(() => { result.current.schedule("send me"); });
        expect(result.current.value).toBe("");

        act(() => { result.current.flush(); });
        expect(result.current.value).toBe("send me");
    });
});

describe("useDraftTextGate", () => {
    it("flips as soon as the user types", () => {
        const { result } = renderHook(() => useDraftTextGate(""));

        expect(result.current.hasText).toBe(false);
        act(() => { result.current.note("h"); });
        expect(result.current.hasText).toBe(true);
        act(() => { result.current.note("h"); });
        expect(result.current.hasText).toBe(true);
        act(() => { result.current.note("   "); });
        expect(result.current.hasText).toBe(false);
    });
});

import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { estimateStreamedTokens, useStreamingTokenSpeed } from "../useStreamingTokenSpeed";

const runtimeEvents = vi.hoisted(() => ({
    handlers: new Map<string, (data: any) => void>(),
}));

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: vi.fn((event: string, handler: (data: any) => void) => {
        runtimeEvents.handlers.set(event, handler);
        return () => runtimeEvents.handlers.delete(event);
    }),
    EventsOff: vi.fn(),
}));

const TOKEN_EVENT = "ai-assistant-token";

function emitTokenEvent(payload: unknown) {
    const handler = runtimeEvents.handlers.get(TOKEN_EVENT);
    if (!handler) throw new Error("token speed event was not subscribed");
    act(() => handler(payload));
}

// Eight CJK chars estimate to 6 tokens (ceil(8*2/3)); the same figure the
// backend's EstimateTextTokens produces for the same text.
const CJK_DELTA = "你好世界早上好。";
const CJK_TOKENS = estimateStreamedTokens(CJK_DELTA);

describe("estimateStreamedTokens", () => {
    it("mirrors the backend's CJK-aware heuristic", () => {
        expect(estimateStreamedTokens("")).toBe(0);
        expect(estimateStreamedTokens("abcd")).toBe(1); // ceil(4/4)
        expect(estimateStreamedTokens("abcde")).toBe(2); // ceil(5/4)
        expect(estimateStreamedTokens("中文")).toBe(2); // ceil(2*2/3)
        expect(estimateStreamedTokens("中文语言")).toBe(3); // ceil(4*2/3)
        expect(estimateStreamedTokens("中文and more")).toBe(2 + Math.ceil(8 / 4));
    });

    it("ignores the reasoning-lane marker", () => {
        expect(estimateStreamedTokens("\x01中文")).toBe(estimateStreamedTokens("中文"));
    });
});

describe("useStreamingTokenSpeed", () => {
    beforeEach(() => {
        vi.useFakeTimers();
        vi.setSystemTime(0);
    });

    afterEach(() => {
        vi.useRealTimers();
    });

    it("publishes a live tokens-per-second estimate while the stream flows", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        // One coalesced delta per second: CJK_TOKENS tokens per second.
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        const reading = result.current.speedBySession["desktop-user:D:/repo"];
        expect(reading?.tps).toBe(CJK_TOKENS);
        expect(reading?.live).toBe(true);
    });

    it("accepts coalesced delta lists like the transcript does", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        // The joined text is estimated as one string, so the figure is the
        // estimate of 16 CJK chars (ceil nonlinearity, like the backend).
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, deltas: [CJK_DELTA, CJK_DELTA] });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, deltas: [CJK_DELTA, CJK_DELTA] });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.tps).toBe(estimateStreamedTokens(CJK_DELTA + CJK_DELTA));
    });

    it("maps an unkeyed event onto the local desktop session", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", sequence: 2, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user"]?.tps).toBe(CJK_TOKENS);
    });

    it("holds the last measured rate dimmed while the model pauses", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]).toEqual({ tps: CJK_TOKENS, live: true });
        // The model turns to a tool call: past the freshness window the rate
        // is no longer a current fact, so it is held dimmed instead of
        // hiding — coding turns spend most wall time inside tool calls.
        act(() => { vi.advanceTimersByTime(5500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]).toEqual({ tps: CJK_TOKENS, live: false });
        // A long execution past the hold window drops the segment entirely.
        act(() => { vi.advanceTimersByTime(90_000); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]).toBeUndefined();
    });

    it("resumes live once tokens flow again after a hold", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(6000); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.live).toBe(false);
        emitTokenEvent({ request_id: "r2", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.live).toBe(true);
    });

    it("resets the sample window after a pause so the new burst is not diluted", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.tps).toBe(CJK_TOKENS);
        // 6s gap: the model paused past the freshness window.
        act(() => { vi.advanceTimersByTime(6000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 3, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(600); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 4, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(400); });
        // The new burst is measured on its own: 6 tokens over 600ms = 10/s.
        // Without the post-pause reset the 8s window would still hold the
        // pre-pause samples and read the same stream at ~2.4 tok/s.
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.tps).toBe(10);
    });

    it("does not double-count replayed sequences of the same round", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 3, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        // Same request, same-or-lower sequence: a re-sent snapshot.
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 3, text: CJK_DELTA });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        // No rate was ever measured, so nothing is published or held.
        expect(result.current.speedBySession["desktop-user:D:/repo"]).toBeUndefined();
    });

    it("restarts the sequence per round and resumes the rate", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 5, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        // A later model round restarts its counter at 1; that is new text.
        emitTokenEvent({ request_id: "r2", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.tps).toBe(CJK_TOKENS);
    });

    it("keeps concurrent sessions separate", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, text: CJK_DELTA });
        emitTokenEvent({ request_id: "r9", session_key: "desktop-user:D:/other", sequence: 1, text: "abcdefgh" });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 2, text: CJK_DELTA });
        emitTokenEvent({ request_id: "r9", session_key: "desktop-user:D:/other", sequence: 2, text: "abcdefgh" });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]?.tps).toBe(CJK_TOKENS);
        expect(result.current.speedBySession["desktop-user:D:/other"]?.tps).toBe(2); // ceil(8/4) per second
    });

    it("ignores malformed payloads and empty deltas", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent("not-json{");
        emitTokenEvent({ request_id: "r1", session_key: "desktop-user:D:/repo", sequence: 1, text: "" });
        act(() => { vi.advanceTimersByTime(2000); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]).toBeUndefined();
    });

    it("ignores skydive action captions on ai-assistant-token", () => {
        const { result } = renderHook(() => useStreamingTokenSpeed());
        emitTokenEvent({ request_id: "skydive-123-1", session_key: "desktop-user:D:/repo", text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(1000); });
        emitTokenEvent({ request_id: "skydive-123-2", session_key: "desktop-user:D:/repo", text: CJK_DELTA });
        act(() => { vi.advanceTimersByTime(500); });
        expect(result.current.speedBySession["desktop-user:D:/repo"]).toBeUndefined();
    });
});

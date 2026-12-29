import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { parseLastTurnUsage, removeLastTurnUsageForSession, useLastTurnUsage, type LastTurnUsage } from "../useLastTurnUsage";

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

const RESPONSE_EVENT = "ai-assistant-response";

function emitResponse(payload: unknown) {
    const handler = runtimeEvents.handlers.get(RESPONSE_EVENT);
    if (!handler) throw new Error("assistant response event was not subscribed");
    act(() => handler(payload));
}

describe("removeLastTurnUsageForSession", () => {
    it("drops only the requested session and preserves other sessions", () => {
        const state: Record<string, LastTurnUsage> = {
            "desktop-user:D:/repo": { durationMs: 1200, inputTokens: 100, outputTokens: 20, totalTokens: 120, completedAt: 1 },
            "desktop-user:D:/other": { durationMs: 900, inputTokens: 50, outputTokens: 5, totalTokens: 55, completedAt: 2 },
        };
        const next = removeLastTurnUsageForSession(state, "desktop-user:D:/repo");
        expect(next).not.toBe(state);
        expect(next["desktop-user:D:/repo"]).toBeUndefined();
        expect(next["desktop-user:D:/other"]).toEqual(state["desktop-user:D:/other"]);
    });

    it("returns the same object when the session has no figures", () => {
        const state: Record<string, LastTurnUsage> = {
            "desktop-user:D:/repo": { durationMs: 1200, inputTokens: 100, outputTokens: 20, totalTokens: 120, completedAt: 1 },
        };
        expect(removeLastTurnUsageForSession(state, "desktop-user:D:/missing")).toBe(state);
        expect(removeLastTurnUsageForSession(state, "")).toBe(state);
    });
});

describe("parseLastTurnUsage", () => {
    it("reads the backend-measured duration and the whole-turn token figures", () => {
        expect(parseLastTurnUsage({
            input_tokens: 12345,
            output_tokens: 678,
            total_tokens: 13023,
            elapsed_ms: 8420,
        }, 99)).toEqual({
            durationMs: 8420,
            inputTokens: 12345,
            outputTokens: 678,
            totalTokens: 13023,
            completedAt: 99,
        });
    });

    it("derives the total from input + output when the host omitted it", () => {
        expect(parseLastTurnUsage({ input_tokens: 300, output_tokens: 40 }, 1)).toEqual({
            durationMs: 0,
            inputTokens: 300,
            outputTokens: 40,
            totalTokens: 340,
            completedAt: 1,
        });
    });

    it("ignores error replies so they never overwrite the last completed turn", () => {
        expect(parseLastTurnUsage({ input_tokens: 100, output_tokens: 10, elapsed_ms: 500, error: "cancelled" }, 1)).toBeNull();
        expect(parseLastTurnUsage({ input_tokens: 100, output_tokens: 10, ElapsedMs: 500, Error: "boom" }, 1)).toBeNull();
    });

    it("ignores a cancelled turn that names cancel_source even when error is empty", () => {
        expect(parseLastTurnUsage({ input_tokens: 90, output_tokens: 0, elapsed_ms: 700, error: "", cancel_source: "host_stop" }, 1)).toBeNull();
        expect(parseLastTurnUsage({ input_tokens: 90, output_tokens: 0, CancelSource: "user_stop" }, 1)).toBeNull();
        // An empty lower-case field must not mask a non-empty camelCase one.
        expect(parseLastTurnUsage({ input_tokens: 90, output_tokens: 0, error: "", Error: "boom" }, 1)).toBeNull();
        expect(parseLastTurnUsage({ input_tokens: 90, output_tokens: 0, cancel_source: "", CancelSource: "user_stop" }, 1)).toBeNull();
    });

    it("keeps a total-only reply and never reports a total below input + output", () => {
        expect(parseLastTurnUsage({ total_tokens: 420, elapsed_ms: 800 }, 1)).toEqual({
            durationMs: 800,
            inputTokens: 0,
            outputTokens: 0,
            totalTokens: 420,
            completedAt: 1,
        });
        expect(parseLastTurnUsage({ input_tokens: 100, output_tokens: 40, total_tokens: 90 }, 1)).toMatchObject({
            totalTokens: 140,
        });
    });

    it("ignores replies without provider usage and accepts camelCase fixtures", () => {
        expect(parseLastTurnUsage({ input_tokens: 0, output_tokens: 0, elapsed_ms: 900 }, 1)).toBeNull();
        expect(parseLastTurnUsage({}, 1)).toBeNull();
        expect(parseLastTurnUsage({ InputTokens: 10, OutputTokens: 2, TotalTokens: 12, ElapsedMs: 1500 }, 1)).toEqual({
            durationMs: 1500,
            inputTokens: 10,
            outputTokens: 2,
            totalTokens: 12,
            completedAt: 1,
        });
    });
});

describe("useLastTurnUsage event parsing", () => {
    it("stores the figures under the normalized session key from a JSON string payload", () => {
        const { result } = renderHook(() => useLastTurnUsage());
        emitResponse(JSON.stringify({
            session_key: "desktop-user:D:/repo",
            input_tokens: 24000,
            output_tokens: 180,
            total_tokens: 24180,
            elapsed_ms: 6100,
        }));
        expect(result.current.usageBySession["desktop-user:D:/repo"]).toMatchObject({
            durationMs: 6100,
            inputTokens: 24000,
            outputTokens: 180,
            totalTokens: 24180,
        });
    });

    it("keeps the last completed turn when the next reply is an error or a cancelled turn", () => {
        const { result } = renderHook(() => useLastTurnUsage());
        emitResponse({ session_key: "desktop-user", input_tokens: 100, output_tokens: 20, total_tokens: 120, elapsed_ms: 1500 });
        emitResponse({ session_key: "desktop-user", error: "network failed" });
        expect(result.current.usageBySession["desktop-user"]).toMatchObject({
            durationMs: 1500,
            inputTokens: 100,
            outputTokens: 20,
            totalTokens: 120,
        });
        emitResponse({ session_key: "desktop-user", input_tokens: 30, output_tokens: 0, elapsed_ms: 400, error: "", cancel_source: "host_stop" });
        expect(result.current.usageBySession["desktop-user"]).toMatchObject({
            durationMs: 1500,
            inputTokens: 100,
            outputTokens: 20,
            totalTokens: 120,
        });
    });

    it("drops events without a session key and resets a single session", () => {
        const { result } = renderHook(() => useLastTurnUsage());
        emitResponse({ session_key: "", input_tokens: 10, output_tokens: 2, elapsed_ms: 50 });
        expect(result.current.usageBySession).toEqual({});
        emitResponse({ session_key: "desktop-user", input_tokens: 10, output_tokens: 2, elapsed_ms: 50 });
        emitResponse({ session_key: "desktop-user:D:/repo", input_tokens: 20, output_tokens: 3, elapsed_ms: 60 });
        act(() => result.current.resetSession("desktop-user"));
        expect(result.current.usageBySession["desktop-user"]).toBeUndefined();
        expect(result.current.usageBySession["desktop-user:D:/repo"]).toMatchObject({ inputTokens: 20, outputTokens: 3, durationMs: 60 });
    });
});

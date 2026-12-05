import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useContextWindowUsage, removeContextWindowUsageForSession, type ContextWindowUsage } from "../useContextWindowUsage";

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

const CONTEXT_EVENT = "ai-assistant-context-usage";

function emitContextEvent(payload: unknown) {
    const handler = runtimeEvents.handlers.get(CONTEXT_EVENT);
    if (!handler) throw new Error("context usage event was not subscribed");
    act(() => handler(payload));
}

describe("removeContextWindowUsageForSession", () => {
    it("drops only the requested session and preserves other live samples", () => {
        const state: Record<string, ContextWindowUsage> = {
            "desktop-user:D:/repo": { used: 42500, max: 102400, estimated: true },
            "desktop-user:D:/other": { used: 1200, max: 102400 },
        };
        const next = removeContextWindowUsageForSession(state, "desktop-user:D:/repo");
        expect(next).not.toBe(state);
        expect(next["desktop-user:D:/repo"]).toBeUndefined();
        expect(next["desktop-user:D:/other"]).toEqual({ used: 1200, max: 102400 });
        expect(state["desktop-user:D:/repo"]).toEqual({ used: 42500, max: 102400, estimated: true });
    });

    it("returns the same object when the session has no live sample", () => {
        const state: Record<string, ContextWindowUsage> = {
            "desktop-user:D:/repo": { used: 42500, max: 102400 },
        };
        expect(removeContextWindowUsageForSession(state, "desktop-user:D:/missing")).toBe(state);
        expect(removeContextWindowUsageForSession(state, "")).toBe(state);
    });
});

describe("useContextWindowUsage event parsing", () => {
    it("parses the capacity-card fields out of the wire event", () => {
        const { result } = renderHook(() => useContextWindowUsage());
        emitContextEvent({
            session_key: "desktop-user:D:/repo",
            context_used_tokens: 24000,
            context_max_tokens: 102400,
            context_usage_estimated: true,
            context_breakdown: {
                system_prompt_tokens: 200,
                messages_tokens: 8000,
                builtin_tool_tokens: 1200,
                mcp_tool_tokens: 400,
                skill_tool_tokens: 100,
            },
            context_cache_hit_rate: 0.981,
        });
        const usage = result.current.usageBySession["desktop-user:D:/repo"];
        expect(usage).toEqual({
            used: 24000,
            max: 102400,
            estimated: true,
            breakdown: { systemPrompt: 200, messages: 8000, toolsBuiltin: 1200, toolsMCP: 400, toolsSkill: 100 },
            cacheHitRate: 0.981,
        });
    });

    it("drops an all-zero breakdown and an absent rate instead of painting empty rows", () => {
        const { result } = renderHook(() => useContextWindowUsage());
        emitContextEvent({
            session_key: "desktop-user:D:/repo",
            context_used_tokens: 42450,
            context_max_tokens: 102400,
            context_breakdown: { system_prompt_tokens: 0, messages_tokens: 0, builtin_tool_tokens: 0, mcp_tool_tokens: 0, skill_tool_tokens: 0 },
        });
        const usage = result.current.usageBySession["desktop-user:D:/repo"];
        expect(usage).toEqual({ used: 42450, max: 102400, estimated: false });
    });

    it("clamps a provider cache rate above 1 and accepts a JSON string payload", () => {
        const { result } = renderHook(() => useContextWindowUsage());
        emitContextEvent(JSON.stringify({
            session_key: "desktop-user:D:/repo",
            context_used_tokens: 900,
            context_max_tokens: 102400,
            context_cache_hit_rate: 1.4,
        }));
        const usage = result.current.usageBySession["desktop-user:D:/repo"];
        expect(usage).toEqual({ used: 900, max: 102400, estimated: false, cacheHitRate: 1 });
    });

    it("ignores malformed breakdown shapes and non-numeric rates", () => {
        const { result } = renderHook(() => useContextWindowUsage());
        emitContextEvent({
            session_key: "desktop-user:D:/repo",
            context_used_tokens: 900,
            context_max_tokens: 102400,
            context_breakdown: "not-an-object",
            context_cache_hit_rate: "high",
        });
        const usage = result.current.usageBySession["desktop-user:D:/repo"];
        expect(usage).toEqual({ used: 900, max: 102400, estimated: false });
    });

    it("drops events without a resolvable session key or window", () => {
        const { result } = renderHook(() => useContextWindowUsage());
        emitContextEvent({ session_key: "", context_used_tokens: 10, context_max_tokens: 100 });
        emitContextEvent({ session_key: "desktop-user:D:/repo", context_used_tokens: 10, context_max_tokens: 0 });
        expect(result.current.usageBySession).toEqual({});
    });
});

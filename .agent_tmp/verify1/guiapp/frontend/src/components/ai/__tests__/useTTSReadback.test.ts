import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useTTSReadback } from "../useTTSReadback";
import { startLevelMeter } from "../ttsLevelMeter";

const { eventHandlers, appApi } = vi.hoisted(() => ({
    eventHandlers: new Map<string, Array<(payload?: unknown) => void>>(),
    appApi: {
        GetAgentVoiceReadback: vi.fn(),
        GetTTSEnabled: vi.fn(),
        SetAgentVoiceReadback: vi.fn(),
        SetTTSEnabled: vi.fn(),
        SpeakAgentOutputSummary: vi.fn(),
    },
}));

vi.mock("../../../../wailsjs/go/main/App", () => appApi);

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: vi.fn((event: string, handler: (payload?: unknown) => void) => {
        const handlers = eventHandlers.get(event) || [];
        handlers.push(handler);
        eventHandlers.set(event, handlers);
        return () => {
            eventHandlers.set(
                event,
                (eventHandlers.get(event) || []).filter((item) => item !== handler),
            );
        };
    }),
    EventsOff: vi.fn((event: string) => {
        eventHandlers.delete(event);
    }),
}));

vi.mock("../ttsLevelMeter", () => ({
    createLevelMeterRefs: () => ({ audioCtx: null, analyser: null, sourceNode: null, raf: 0, throttleTs: 0 }),
    startLevelMeter: vi.fn(),
    stopLevelMeter: vi.fn(),
    destroyLevelMeter: vi.fn(),
}));

const reply = {
    session_key: "desktop-user:E:/snake",
    text: "贪吃蛇可以运行了",
    request_id: "r1",
};

function emit(event: string, payload?: unknown) {
    for (const handler of eventHandlers.get(event) || []) handler(payload);
}

describe("useTTSReadback agent summary", () => {
    beforeEach(() => {
        eventHandlers.clear();
        appApi.GetAgentVoiceReadback.mockReset();
        appApi.GetTTSEnabled.mockReset();
        appApi.SetAgentVoiceReadback.mockReset();
        appApi.SetTTSEnabled.mockReset();
        appApi.SpeakAgentOutputSummary.mockReset();
        appApi.GetTTSEnabled.mockResolvedValue(false);
        appApi.SetAgentVoiceReadback.mockResolvedValue(undefined);
        appApi.SpeakAgentOutputSummary.mockResolvedValue(undefined);
    });

    afterEach(() => {
        cleanup();
    });

    it("speaks a settled coding reply once", async () => {
        appApi.GetAgentVoiceReadback.mockResolvedValue(true);
        const { result } = renderHook(() => useTTSReadback());
        await waitFor(() => expect(result.current.agentVoiceReadback).toBe(true));

        act(() => emit("ai-assistant-response", reply));
        act(() => emit("ai-assistant-response", reply));

        await waitFor(() => expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(1));
        expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledWith("贪吃蛇可以运行了");
    });

    it("retries a reply that arrives before the switch is saved", async () => {
        appApi.GetAgentVoiceReadback.mockResolvedValue(false);
        let resolveSave: (value?: unknown) => void = () => {};
        appApi.SetAgentVoiceReadback.mockImplementation(
            () => new Promise((resolve) => { resolveSave = resolve; }),
        );
        appApi.SpeakAgentOutputSummary
            .mockRejectedValueOnce(new Error("agent voice readback is off"))
            .mockResolvedValue(undefined);

        const { result } = renderHook(() => useTTSReadback());
        await waitFor(() => expect(appApi.GetAgentVoiceReadback).toHaveBeenCalled());
        await act(async () => { await Promise.resolve(); });

        act(() => { result.current.setAgentVoiceReadback(true); });
        act(() => emit("ai-assistant-response", reply));

        await waitFor(() => expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(1));
        await act(async () => { resolveSave(); });
        await waitFor(() => expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(2));
    });

    it("stays silent after the switch is turned off", async () => {
        appApi.GetAgentVoiceReadback.mockResolvedValue(true);
        const { result } = renderHook(() => useTTSReadback());
        await waitFor(() => expect(result.current.agentVoiceReadback).toBe(true));

        act(() => { result.current.setAgentVoiceReadback(false); });
        act(() => emit("ai-assistant-response", reply));

        expect(appApi.SpeakAgentOutputSummary).not.toHaveBeenCalled();
    });

    it("does not turn the switch back on from a stale audio probe", async () => {
        const resolveGets: Array<(value: boolean) => void> = [];
        appApi.GetAgentVoiceReadback.mockImplementation(
            () => new Promise<boolean>((resolve) => { resolveGets.push(resolve); }),
        );
        const { result } = renderHook(() => useTTSReadback());
        await waitFor(() => expect(resolveGets.length).toBe(1));

        act(() => emit("tts:audio", "AAAA"));
        await waitFor(() => expect(resolveGets.length).toBe(2));

        act(() => { result.current.setAgentVoiceReadback(false); });
        await act(async () => {
            for (const resolve of resolveGets) resolve(true);
        });

        expect(result.current.agentVoiceReadback).toBe(false);
        expect(startLevelMeter).not.toHaveBeenCalled();
    });

    it("keeps a toggle until its save is visible to a config read", async () => {
        let phase: "initial" | "stale" | "saved" = "initial";
        appApi.GetAgentVoiceReadback.mockImplementation(() => Promise.resolve(phase !== "stale" && phase !== "initial"));
        let resolveSave: (value?: unknown) => void = () => {};
        appApi.SetAgentVoiceReadback.mockImplementation(
            () => new Promise((resolve) => { resolveSave = resolve; }),
        );
        const { result } = renderHook(() => useTTSReadback());
        await waitFor(() => expect(result.current.agentVoiceReadback).toBe(false));

        phase = "stale";
        act(() => { result.current.setAgentVoiceReadback(true); });
        act(() => emit("config-changed"));
        await act(async () => { await Promise.resolve(); });
        expect(result.current.agentVoiceReadback).toBe(true);

        phase = "saved";
        await act(async () => { resolveSave(); });
        await waitFor(() => expect(appApi.GetAgentVoiceReadback.mock.calls.length).toBeGreaterThan(1));
        expect(result.current.agentVoiceReadback).toBe(true);
    });

    it("retries a summary once after synthesis fails", async () => {
        appApi.GetAgentVoiceReadback.mockResolvedValue(true);
        const { result } = renderHook(() => useTTSReadback());
        await waitFor(() => expect(result.current.agentVoiceReadback).toBe(true));

        act(() => emit("ai-assistant-response", reply));
        await waitFor(() => expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(1));

        act(() => emit("agent-voice-summary-failed", reply.text));
        await waitFor(() => expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(2));
        act(() => emit("agent-voice-summary-failed", reply.text));
        expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(2);
    });

    it("speaks a replaced failure in the current panel language", async () => {
        appApi.GetAgentVoiceReadback.mockResolvedValue(true);
        const { result, rerender } = renderHook(
            ({ lang }: { lang: string }) => useTTSReadback(undefined, lang),
            { initialProps: { lang: "en" } },
        );
        await waitFor(() => expect(result.current.agentVoiceReadback).toBe(true));
        rerender({ lang: "zh-Hans" });

        act(() => emit("ai-assistant-response", {
            session_key: "desktop-user:E:/snake",
            text: "上一轮已经写好了 main.cpp",
            error: "LLM call failed: connection reset",
            request_id: "r2",
        }));

        await waitFor(() => expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledTimes(1));
        expect(appApi.SpeakAgentOutputSummary).toHaveBeenCalledWith("LLM 调用失败。connection reset");
    });
});

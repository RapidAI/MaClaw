// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useBotCollab } from "./useBotCollab";
import type { Assignment, CollabApi, CollabFeatures, SaidItem } from "./botCollab";

const FEATURES: CollabFeatures = { assignments: true, peer_review: false, say: true, rooms: false };

function makeApi(overrides: { said?: () => Promise<SaidItem[]>; assignments?: () => Promise<Assignment[]> } = {}) {
    const api = {
        features: vi.fn(async () => FEATURES),
        said: vi.fn(overrides.said ?? (async () => [{ id: "s1", text: "hello" }])),
        assignments: vi.fn(overrides.assignments ?? (async () => [{ id: "a1", state: "running" }])),
        rooms: vi.fn(async () => []),
        saveRoom: vi.fn(async () => ({ id: "room-1", name: "Room", members: [], created_at: "" })),
        deleteRoom: vi.fn(async () => undefined),
        postRoom: vi.fn(async () => ({
            message: { id: "m1", from: "u", target: "room-1", kind: "chat", text: "", created_at: "" },
            woken: [],
        })),
    } as unknown as CollabApi;
    return api;
}

describe("useBotCollab", () => {
    afterEach(() => {
        vi.useRealTimers();
        vi.restoreAllMocks();
    });

    it("keeps the previous state references when a poll returns the same snapshot", async () => {
        vi.useFakeTimers();
        const api = makeApi();
        const { result } = renderHook(() => useBotCollab(true, api, 5000));
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        const firstSaid = result.current.said;
        const firstAssignments = result.current.assignments;
        expect(firstSaid).toHaveLength(1);
        expect(firstAssignments).toHaveLength(1);

        await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
        expect(result.current.said).toBe(firstSaid);
        expect(result.current.assignments).toBe(firstAssignments);
        expect(api.said).toHaveBeenCalledTimes(2);
    });

    it("updates when an existing item changes content without changing its id", async () => {
        vi.useFakeTimers();
        let text = "first";
        const api = makeApi({ said: async () => [{ id: "s1", text }] as unknown as SaidItem[] });
        const { result } = renderHook(() => useBotCollab(true, api, 5000));
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect((result.current.said[0] as unknown as { text: string }).text).toBe("first");

        text = "second";
        await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
        expect((result.current.said[0] as unknown as { text: string }).text).toBe("second");
    });

    it("does not poll while the window is hidden", async () => {
        vi.useFakeTimers();
        const api = makeApi();
        Object.defineProperty(document, "hidden", { configurable: true, get: () => true });
        try {
            renderHook(() => useBotCollab(true, api, 5000));
            await act(async () => { await vi.advanceTimersByTimeAsync(20000); });
            expect(api.features).not.toHaveBeenCalled();
            expect(api.said).not.toHaveBeenCalled();
            expect(api.assignments).not.toHaveBeenCalled();
        } finally {
            Object.defineProperty(document, "hidden", { configurable: true, get: () => false });
        }
    });
});

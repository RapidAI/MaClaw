import { beforeEach, describe, expect, it, vi } from "vitest";
import * as AppBindings from "../../../../wailsjs/go/main/App";
import {
    forgetProjectTabConversationSyncState,
    loadProjectTabConversation,
    resetProjectTabConversationSyncForTest,
    saveProjectTabConversation,
} from "../projectTabConversationSync";

vi.mock("../../../../wailsjs/go/main/App", () => ({
    LoadProjectTabConversation: vi.fn().mockResolvedValue([]),
    SaveProjectTabConversation: vi.fn().mockResolvedValue(undefined),
    LoadProjectTabConversationVersioned: vi.fn(),
    SyncProjectTabConversation: vi.fn(),
}));

const mocked = AppBindings as unknown as {
    LoadProjectTabConversation: ReturnType<typeof vi.fn>;
    SaveProjectTabConversation: ReturnType<typeof vi.fn>;
    LoadProjectTabConversationVersioned: ReturnType<typeof vi.fn>;
    SyncProjectTabConversation: ReturnType<typeof vi.fn>;
};

describe("projectTabConversationSync", () => {
    beforeEach(() => {
        resetProjectTabConversationSyncForTest();
        vi.clearAllMocks();
        mocked.SaveProjectTabConversation.mockResolvedValue(undefined);
        mocked.LoadProjectTabConversation.mockResolvedValue([]);
    });

    it("loads a versioned snapshot and sends only changed message payloads", async () => {
        const a = { id: "a", role: "user", content: "one" };
        const b = { id: "b", role: "assistant", content: "two" };
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({
            version: 5,
            messages: [a, b],
            archive_count: 0,
        });
        mocked.SyncProjectTabConversation.mockResolvedValue({ ok: true, version: 6, archive_count: 0 });

        const loaded = await loadProjectTabConversation("tab-delta");
        expect(mocked.LoadProjectTabConversation).not.toHaveBeenCalled();
        expect(loaded).toEqual([a, b]);

        const nextB = { ...b, content: "two updated" };
        const c = { id: "c", role: "user", content: "three" };
        await saveProjectTabConversation("tab-delta", [a, nextB, c]);

        expect(mocked.SyncProjectTabConversation).toHaveBeenCalledWith(
            "tab-delta",
            5,
            ["a", "b", "c"],
            [nextB, c],
            false,
        );
        expect(mocked.SaveProjectTabConversation).not.toHaveBeenCalled();
    });

    it("detects a top-level in-place mutation against the acknowledged snapshot", async () => {
        const a = { id: "a", role: "user", content: "one" };
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({ version: 2, messages: [a] });
        mocked.SyncProjectTabConversation.mockResolvedValue({ ok: true, version: 3 });

        await loadProjectTabConversation("tab-mutate");
        a.content = "one edited";
        await saveProjectTabConversation("tab-mutate", [a]);

        expect(mocked.SyncProjectTabConversation).toHaveBeenCalledWith(
            "tab-mutate",
            2,
            ["a"],
            [a],
            false,
        );
    });

    it("sends an empty upsert list when the snapshot is unchanged", async () => {
        const a = { id: "a", role: "user", content: "same" };
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({ version: 4, messages: [a] });
        mocked.SyncProjectTabConversation.mockResolvedValue({ ok: true, version: 5 });

        await loadProjectTabConversation("tab-same");
        await saveProjectTabConversation("tab-same", [a]);

        expect(mocked.SyncProjectTabConversation).toHaveBeenCalledWith(
            "tab-same",
            4,
            ["a"],
            [],
            false,
        );
    });

    it("falls back to the legacy snapshot save on a version conflict and refreshes the version", async () => {
        const a = { id: "a", role: "user", content: "local" };
        const canonical = [{ id: "a", role: "user", content: "server" }];
        mocked.LoadProjectTabConversationVersioned
            .mockResolvedValueOnce({ version: 3, messages: canonical })
            .mockResolvedValueOnce({ version: 8, messages: canonical });
        mocked.SyncProjectTabConversation.mockResolvedValue({
            ok: false,
            conflict: true,
            version: 7,
            messages: canonical,
        });
        mocked.SyncProjectTabConversation.mockResolvedValueOnce({
            ok: false,
            conflict: true,
            version: 7,
            messages: canonical,
        }).mockResolvedValue({ ok: true, version: 9 });

        await loadProjectTabConversation("tab-conflict");
        await saveProjectTabConversation("tab-conflict", [a]);
        expect(mocked.SaveProjectTabConversation).toHaveBeenCalledWith("tab-conflict", [a]);
        expect(mocked.LoadProjectTabConversationVersioned).toHaveBeenCalledTimes(2);

        await saveProjectTabConversation("tab-conflict", [{ ...a, content: "next" }]);
        const lastCall = mocked.SyncProjectTabConversation.mock.calls.at(-1);
        expect(lastCall?.[1]).toBe(8);
    });

    it("uses the versioned clear mutation and starts the next save from the cleared version", async () => {
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({ version: 6, messages: [] });
        mocked.SyncProjectTabConversation
            .mockResolvedValueOnce({ ok: true, cleared: true, version: 7 })
            .mockResolvedValueOnce({ ok: true, version: 8 });

        await loadProjectTabConversation("tab-clear");
        await saveProjectTabConversation("tab-clear", []);
        expect(mocked.SyncProjectTabConversation).toHaveBeenCalledWith("tab-clear", 6, [], [], true);
        expect(mocked.SaveProjectTabConversation).not.toHaveBeenCalled();

        const message = { id: "new", role: "user", content: "fresh" };
        await saveProjectTabConversation("tab-clear", [message]);
        expect(mocked.SyncProjectTabConversation).toHaveBeenLastCalledWith(
            "tab-clear",
            7,
            ["new"],
            [message],
            false,
        );
    });

    it("falls back to the legacy snapshot save when a snapshot has no unique message ids", async () => {
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({ version: 1, messages: [] });
        mocked.SaveProjectTabConversation.mockResolvedValue(undefined);

        await loadProjectTabConversation("tab-idless");
        const idless = { role: "user", content: "no id" };
        await saveProjectTabConversation("tab-idless", [idless]);

        expect(mocked.SaveProjectTabConversation).toHaveBeenCalledWith("tab-idless", [idless]);
        expect(mocked.SyncProjectTabConversation).not.toHaveBeenCalled();
    });

    it("serializes a load behind a pending save for the same tab", async () => {
        const a = { id: "a", role: "user", content: "one" };
        mocked.LoadProjectTabConversationVersioned.mockResolvedValueOnce({ version: 1, messages: [a] });
        await loadProjectTabConversation("tab-order");
        expect(mocked.LoadProjectTabConversationVersioned).toHaveBeenCalledTimes(1);

        let finishSync!: (value: unknown) => void;
        mocked.SyncProjectTabConversation.mockImplementationOnce(
            () => new Promise(resolve => { finishSync = resolve; }),
        );
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({ version: 3, messages: [a] });

        const savePromise = saveProjectTabConversation("tab-order", [{ ...a, content: "two" }]);
        const loadPromise = loadProjectTabConversation("tab-order");
        for (let i = 0; i < 10 && typeof finishSync !== "function"; i += 1) {
            await Promise.resolve();
        }
        expect(typeof finishSync).toBe("function");
        // The queued load waits for the in-flight save instead of reading the
        // pre-save version and clobbering the acknowledged snapshot.
        expect(mocked.LoadProjectTabConversationVersioned).toHaveBeenCalledTimes(1);

        finishSync({ ok: true, version: 2 });
        await savePromise;
        await loadPromise;
        expect(mocked.LoadProjectTabConversationVersioned).toHaveBeenCalledTimes(2);
    });

    it("forgets tab state on deletion", async () => {
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({
            version: 2,
            messages: [{ id: "a", role: "user", content: "x" }],
        });
        mocked.SyncProjectTabConversation.mockResolvedValue({ ok: true, version: 3 });

        await loadProjectTabConversation("tab-forget");
        forgetProjectTabConversationSyncState("tab-forget");
        mocked.LoadProjectTabConversationVersioned.mockResolvedValue({ version: 9, messages: [] });
        await saveProjectTabConversation("tab-forget", [{ id: "b", role: "user", content: "y" }]);

        const lastCall = mocked.SyncProjectTabConversation.mock.calls.at(-1);
        expect(lastCall?.[1]).toBe(9);
    });
});

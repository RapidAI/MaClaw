import { describe, expect, it } from "vitest";
import { EXPERT_TASK_PREVIEW_LIMIT, expertTaskPreviewKey, pruneExpertTaskPreviewMap, prunePreviewStateMap, rememberExpertTaskPreview } from "../assistantPreviewState";

describe("assistant preview state retention", () => {
    it("drops preview snapshots of closed tabs", () => {
        const map = new Map<string, string>([
            ["local", "local-state"],
            ["tab-a", "a-state"],
            ["tab-b", "b-state"],
        ]);
        expect(prunePreviewStateMap(map, new Set(["local", "tab-b"]))).toBe(true);
        expect(Array.from(map.keys())).toEqual(["local", "tab-b"]);
        expect(prunePreviewStateMap(map, new Set(["local", "tab-b"]))).toBe(false);
    });

    it("drops expert task previews of closed tabs while keeping every task of a live tab", () => {
        const liveTab = "expert-builtin-paper";
        const liveA = expertTaskPreviewKey(liveTab, "/tasks/a");
        const liveB = expertTaskPreviewKey(liveTab, "/tasks/b");
        const closed = expertTaskPreviewKey("expert-closed", "/tasks/c");
        const map = new Map<string, string>([
            [liveA, "a"],
            [liveB, "b"],
            [closed, "c"],
            ["plain-closed", "d"],
        ]);
        expect(pruneExpertTaskPreviewMap(map, new Set([liveTab]))).toBe(true);
        expect(Array.from(map.keys())).toEqual([liveA, liveB]);
        expect(pruneExpertTaskPreviewMap(map, new Set([liveTab]))).toBe(false);
    });

    it("bounds expert task previews for one long-lived tab and refreshes re-inserted keys", () => {
        const tab = "expert-builtin-paper";
        const map = new Map<string, string>();
        for (let i = 0; i < EXPERT_TASK_PREVIEW_LIMIT; i += 1) {
            rememberExpertTaskPreview(map, expertTaskPreviewKey(tab, `/tasks/${i}`), `state-${i}`);
        }
        expect(map.size).toBe(EXPERT_TASK_PREVIEW_LIMIT);
        const newestKey = expertTaskPreviewKey(tab, "/tasks/newest");
        rememberExpertTaskPreview(map, newestKey, "newest");
        expect(map.size).toBe(EXPERT_TASK_PREVIEW_LIMIT);
        const oldestKey = expertTaskPreviewKey(tab, "/tasks/0");
        expect(map.has(oldestKey)).toBe(false);
        expect(map.get(newestKey)).toBe("newest");
        // Refreshing an existing key moves it to the newest slot so it is not
        // evicted as the oldest on the next insert.
        rememberExpertTaskPreview(map, oldestKey, "refreshed");
        rememberExpertTaskPreview(map, expertTaskPreviewKey(tab, "/tasks/another"), "another");
        expect(map.get(oldestKey)).toBe("refreshed");
        expect(map.size).toBe(EXPERT_TASK_PREVIEW_LIMIT);
    });
});

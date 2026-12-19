import { describe, expect, it } from "vitest";
import {
    COMPANION_REQUEST_RETENTION_LIMIT,
    rememberCompanionRequestEpoch,
    rememberCompanionRequestId,
} from "./companionRequestRetention";

describe("companion request retention", () => {
    it("keeps remembered request ids bounded while retaining the newest", () => {
        const ids = new Set<string>();
        for (let i = 0; i < COMPANION_REQUEST_RETENTION_LIMIT + 20; i += 1) {
            rememberCompanionRequestId(ids, `req-${i}`);
        }
        expect(ids.size).toBe(COMPANION_REQUEST_RETENTION_LIMIT);
        expect(ids.has("req-0")).toBe(false);
        expect(ids.has("req-19")).toBe(false);
        expect(ids.has("req-20")).toBe(true);
        expect(ids.has(`req-${COMPANION_REQUEST_RETENTION_LIMIT + 19}`)).toBe(true);
    });

    it("refreshes an existing id without growing and ignores empty ids", () => {
        const ids = new Set<string>(["a", "b"]);
        rememberCompanionRequestId(ids, "a", 2);
        expect([...ids]).toEqual(["b", "a"]);
        rememberCompanionRequestId(ids, "", 2);
        expect([...ids]).toEqual(["b", "a"]);
        rememberCompanionRequestId(ids, "c", 2);
        expect([...ids]).toEqual(["a", "c"]);
    });

    it("keeps request epochs bounded and retains the latest epoch per id", () => {
        const epochs = new Map<string, number>();
        rememberCompanionRequestEpoch(epochs, "r1", 0, 4);
        rememberCompanionRequestEpoch(epochs, "r1", 3, 4);
        expect([...epochs]).toEqual([["r1", 3]]);
        for (let i = 0; i < 10; i += 1) {
            rememberCompanionRequestEpoch(epochs, `r-${i}`, i, 4);
        }
        expect([...epochs.keys()]).toEqual(["r-6", "r-7", "r-8", "r-9"]);
    });
});

import { describe, expect, it } from "vitest";
import { buildInputHistoryIndex, matchHistoryPrefix, matchHistoryPrefixInIndex } from "../inputHistoryAutocompleteUtils";

describe("matchHistoryPrefix", () => {
    const history = [
        "hello world",
        "hello there",
        "实现用户登录",
        "实现用户注册功能",
        "hello world", // duplicate
        "other",
    ];

    it("returns empty for empty, exact full matches, or empty history", () => {
        expect(matchHistoryPrefix("", history)).toEqual([]);
        expect(matchHistoryPrefix("other", history)).toEqual([]);
        expect(matchHistoryPrefix("hello", [])).toEqual([]);
        expect(matchHistoryPrefix("hello", ["", null as unknown as string])).toEqual([]);
    });

    it("matches prefix, newest first, de-duplicated", () => {
        expect(matchHistoryPrefix("hello", history)).toEqual([
            "hello world",
            "hello there",
        ]);
        expect(matchHistoryPrefix("实现用户", history)).toEqual([
            "实现用户注册功能",
            "实现用户登录",
        ]);
    });

    it("respects max limit", () => {
        const many = Array.from({ length: 20 }, (_, i) => `prefix-${i}`);
        expect(matchHistoryPrefix("prefix-", many, 3)).toHaveLength(3);
        expect(matchHistoryPrefix("prefix-", many, 3)[0]).toBe("prefix-19");
    });

    it("answers the same through the index as through the one-shot scan", () => {
        const index = buildInputHistoryIndex(history);
        for (const prefix of ["", "h", "hello", "hello ", "实现", "实现用户", "o", "other", "zzz"]) {
            expect(matchHistoryPrefixInIndex(prefix, index)).toEqual(matchHistoryPrefix(prefix, history));
        }
    });

    it("indexes every prefix of a long history without changing the order", () => {
        const many = Array.from({ length: 100 }, (_, i) => `prefix-${i}-${"x".repeat(40)}`);
        const index = buildInputHistoryIndex(many);
        expect(matchHistoryPrefixInIndex("prefix-", index, 8)).toEqual(matchHistoryPrefix("prefix-", many, 8));
        // Only the rows that share the first character are visited.
        expect(index.buckets.get("p")?.length).toBe(100);
        expect(index.buckets.get("q")).toBeUndefined();
        expect(index.newestIndexByText.get("prefix-0-" + "x".repeat(40))).toBe(0);
        expect(index.newestIndexByText.get("prefix-99-" + "x".repeat(40))).toBe(99);
    });
});

// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import {
    countPdfOutlineItems,
    defaultExpandedOutlineIds,
    extractPdfOutline,
    findActiveOutlineId,
    findOutlineAncestorIds,
    flattenPdfOutline,
    resolveVisibleOutlineId,
    type PdfOutlineDocument,
} from "./pdfOutline";

describe("pdfOutline", () => {
    it("returns [] when the document has no outline or throws", async () => {
        expect(await extractPdfOutline({ numPages: 5 })).toEqual([]);
        expect(await extractPdfOutline({ numPages: 5, getOutline: async () => null })).toEqual([]);
        expect(await extractPdfOutline({ numPages: 5, getOutline: async () => [] })).toEqual([]);
        expect(await extractPdfOutline({
            numPages: 5,
            getOutline: async () => {
                throw new Error("corrupt");
            },
        })).toEqual([]);
    });

    it("resolves named and explicit destinations into 1-based pages", async () => {
        const ref1 = { num: 1, gen: 0 };
        const ref4 = { num: 4, gen: 0 };
        const getDestination = vi.fn(async (name: string) => {
            if (name === "sec-intro") return [ref1, { name: "XYZ" }, 0, 700, null];
            return null;
        });
        const getPageIndex = vi.fn(async (ref: unknown) => {
            if (ref === ref1) return 0;
            if (ref === ref4) return 3;
            throw new Error("unknown ref");
        });
        const doc: PdfOutlineDocument = {
            numPages: 10,
            getOutline: async () => [
                {
                    title: "  1.   Introduction ",
                    dest: "sec-intro",
                    items: [
                        { title: "1.1 Background", dest: [ref1, { name: "Fit" }], items: [] },
                        { title: "Broken", dest: [{ num: 99, gen: 0 }], items: [] },
                    ],
                },
                {
                    title: "2. Method",
                    dest: [ref4, { name: "FitH" }, 500],
                    items: [],
                },
                {
                    title: "External",
                    url: "https://example.com/ref",
                    items: [],
                },
            ],
            getDestination,
            getPageIndex,
        };

        const outline = await extractPdfOutline(doc);
        expect(outline).toEqual([
            {
                id: "o_0",
                title: "1. Introduction",
                page: 1,
                items: [
                    { id: "o_0_0", title: "1.1 Background", page: 1, items: [] },
                    { id: "o_0_1", title: "Broken", page: null, items: [] },
                ],
            },
            {
                id: "o_1",
                title: "2. Method",
                page: 4,
                items: [],
            },
            {
                id: "o_2",
                title: "External",
                page: null,
                url: "https://example.com/ref",
                items: [],
            },
        ]);
        expect(countPdfOutlineItems(outline)).toBe(5);
    });

    it("rejects unsafe external urls and out-of-range page numbers", async () => {
        const doc: PdfOutlineDocument = {
            numPages: 2,
            getOutline: async () => [
                { title: "Too far", dest: [5], items: [] },
                { title: "Bad url", url: "javascript:alert(1)", items: [] },
            ],
        };
        const outline = await extractPdfOutline(doc);
        expect(outline[0].page).toBeNull();
        expect(outline[1].url).toBeUndefined();
    });

    it("flattens expanded rows and locates the active item and its ancestors", () => {
        const items = [
            {
                id: "o_0",
                title: "Ch 1",
                page: 1,
                items: [
                    { id: "o_0_0", title: "Sec 1.1", page: 2, items: [] },
                    { id: "o_0_1", title: "Sec 1.2", page: 5, items: [] },
                ],
            },
            {
                id: "o_1",
                title: "Ch 2",
                page: 10,
                items: [],
            },
        ];

        const collapsed = flattenPdfOutline(items, new Set());
        expect(collapsed.map((row) => row.item.id)).toEqual(["o_0", "o_1"]);

        const expanded = defaultExpandedOutlineIds(items);
        const rows = flattenPdfOutline(items, expanded);
        expect(rows.map((row) => [row.item.id, row.depth])).toEqual([
            ["o_0", 0],
            ["o_0_0", 1],
            ["o_0_1", 1],
            ["o_1", 0],
        ]);

        expect(findActiveOutlineId(items, 1)).toBe("o_0");
        expect(findActiveOutlineId(items, 3)).toBe("o_0_0");
        expect(findActiveOutlineId(items, 5)).toBe("o_0_1");
        expect(findActiveOutlineId(items, 12)).toBe("o_1");
        expect(findOutlineAncestorIds(items, "o_0_1")).toEqual(["o_0"]);
        expect(findOutlineAncestorIds(items, "o_1")).toEqual([]);
        expect(resolveVisibleOutlineId(items, "o_0_1", collapsed)).toBe("o_0");
        expect(resolveVisibleOutlineId(items, "o_0_1", rows)).toBe("o_0_1");
    });

    it("caches repeated page refs and prefers deeper node over parent on the same page", async () => {
        const getPageIndex = vi.fn(async (ref: unknown) => (ref as { num: number }).num - 1);
        const doc: PdfOutlineDocument = {
            numPages: 5,
            getOutline: async () => [
                {
                    title: "Ch 1",
                    dest: [{ num: 2, gen: 0 }, { name: "Fit" }],
                    items: [
                        { title: "Sec 1.1", dest: [{ num: 2, gen: 0 }, { name: "Fit" }], items: [] },
                        { title: "Sec 1.2", dest: [{ num: 2, gen: 0 }, { name: "Fit" }], items: [] },
                    ],
                },
            ],
            getPageIndex,
        };
        const outline = await extractPdfOutline(doc);
        expect(getPageIndex).toHaveBeenCalledTimes(1);
        expect(findActiveOutlineId(outline, 2)).toBe("o_0_0");
    });

    it("only expands top-level nodes when the outline is large", () => {
        const items = Array.from({ length: 15 }, (_, i) => ({
            id: `o_${i}`,
            title: `Ch ${i}`,
            page: i * 10 + 1,
            items: [
                {
                    id: `o_${i}_0`,
                    title: `Sec ${i}.1`,
                    page: i * 10 + 2,
                    items: [{ id: `o_${i}_0_0`, title: `Sub ${i}.1.1`, page: i * 10 + 3, items: [] }],
                },
            ],
        }));
        const expanded = defaultExpandedOutlineIds(items);
        expect(expanded.has("o_0")).toBe(true);
        expect(expanded.has("o_0_0")).toBe(false);
    });
});

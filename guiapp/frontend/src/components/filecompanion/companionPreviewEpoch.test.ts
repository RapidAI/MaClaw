import { describe, expect, it } from "vitest";
import { companionDiskPreviewRevision, companionPreviewEpochOnReopen } from "./companionPreviewEpoch";

const pdf = { name: "paper.pdf", size: 10, modified: 1000, previewEpoch: 2 };

describe("companionPreviewEpochOnReopen", () => {
    it("keeps the pdf viewer when the file is unchanged", () => {
        expect(companionPreviewEpochOnReopen(pdf, { name: "paper.pdf", size: 10, modified: 1000 })).toBe(2);
        expect(companionDiskPreviewRevision("paper.pdf", 10, 1000)).toBe("10:1000");
    });

    it("reloads a disk preview when the download replaced the file", () => {
        expect(companionPreviewEpochOnReopen(pdf, { name: "paper.pdf", size: 12, modified: 1000 })).toBe(3);
        expect(companionPreviewEpochOnReopen(pdf, { name: "paper.pdf", size: 10, modified: 2000 })).toBe(3);
        expect(companionDiskPreviewRevision("paper.pdf", 12, 2000)).toBe("12:2000");
    });

    it("does not remount a text document when its body changes", () => {
        const note = { name: "note.md", size: 4, modified: 1, previewEpoch: 5 };
        expect(companionPreviewEpochOnReopen(note, { name: "note.md", size: 8, modified: 9 })).toBe(5);
        expect(companionDiskPreviewRevision("note.md", 8, 9)).toBe("");
    });
});

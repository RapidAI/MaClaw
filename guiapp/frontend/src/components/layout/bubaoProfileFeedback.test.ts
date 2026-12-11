import { beforeEach, describe, expect, it, vi } from "vitest";

const { recordProfileFeedback } = vi.hoisted(() => ({
    recordProfileFeedback: vi.fn(async (..._args: unknown[]) => undefined),
}));

vi.mock("../../../wailsjs/go/main/App", () => ({
    RecordProfileFeedback: (...args: unknown[]) => recordProfileFeedback(...args),
}));

import {
    PROFILE_SUGGESTION_CLASSES,
    profileBriefingClass,
    profileSuggestionClass,
    reportProfileSuggestionFeedback,
} from "./bubaoProfileFeedback";

describe("profile suggestion feedback (stage three)", () => {
    beforeEach(() => {
        recordProfileFeedback.mockClear();
        recordProfileFeedback.mockImplementation(async () => undefined);
    });

    it("knows the five suggestion classes", () => {
        expect(PROFILE_SUGGESTION_CLASSES).toContain("schedule");
        expect(PROFILE_SUGGESTION_CLASSES).toContain("recent-visible");
        expect(profileSuggestionClass({ class: "schedule" } as never)).toBe("schedule");
        expect(profileSuggestionClass({ class: "  finish " } as never)).toBe("finish");
        // 认不出来的类不回报：没有可写的东西。
        expect(profileSuggestionClass({ class: "nope" } as never)).toBe("");
        expect(profileSuggestionClass(null)).toBe("");
    });

    it("reads the card's class off its first known suggestion", () => {
        const briefing = {
            suggestions: [
                { class: "" },
                { class: "closeout" },
                { class: "finish" },
            ],
        } as never;
        expect(profileBriefingClass(briefing)).toBe("closeout");
        expect(profileBriefingClass({ suggestions: [] } as never)).toBe("");
        expect(profileBriefingClass(null)).toBe("");
    });

    it("reports an accepted suggestion", async () => {
        const ok = await reportProfileSuggestionFeedback("suggestion_accepted", "schedule");
        expect(ok).toBe(true);
        expect(recordProfileFeedback).toHaveBeenCalledTimes(1);
        expect(recordProfileFeedback).toHaveBeenCalledWith({ signal: "suggestion_accepted", class: "schedule" });
    });

    it("reports a skipped suggestion", async () => {
        const ok = await reportProfileSuggestionFeedback("suggestion_skipped", "closeout");
        expect(ok).toBe(true);
        expect(recordProfileFeedback).toHaveBeenCalledWith({ signal: "suggestion_skipped", class: "closeout" });
    });

    it("never reports a class it does not know", async () => {
        expect(await reportProfileSuggestionFeedback("suggestion_accepted", "")).toBe(false);
        expect(recordProfileFeedback).not.toHaveBeenCalled();
    });

    it("swallows a failing binding — the user's turn must not break", async () => {
        recordProfileFeedback.mockImplementation(async () => {
            throw new Error("no profile store");
        });
        expect(await reportProfileSuggestionFeedback("suggestion_accepted", "schedule")).toBe(false);
    });
});

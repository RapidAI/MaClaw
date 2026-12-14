import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// The welcome view is too heavy to mount here, so its wiring is pinned by
// reading the shipped source. The decision itself is pure and unit-tested
// in welcomeProfileSuggestions.test.ts; what this file guards is that the
// view actually *uses* those decisions — a helper nobody calls is the same
// as no helper at all.
const here = dirname(fileURLToPath(import.meta.url));
const view = readFileSync(resolve(here, "../AssistantWelcomeView.tsx"), "utf8");

describe("welcome view profile wiring", () => {
    it("lets the profile pick the selected category", () => {
        expect(view).toContain(
            "welcomeSelectedCategory(referenceTaskCategory, visibleReferenceCategories, referenceTaskCategoryPinned, profileCardCategories)",
        );
        // The card categories are what the selection reads: the profile's
        // first category and the category the cards live in can differ.
        expect(view).toContain("const profileCardCategories = useMemo<ReferenceTaskCategory[]>(() => {");
        expect(view).toContain("setReferenceTaskCategory(next)");
        // The old rule only moved the tab when the current category was
        // excluded — the profile's category sat in the rail but never on
        // screen, so everything the profile drove stayed behind one click.
        expect(view).not.toContain("if (!visibleReferenceCategories.includes(referenceTaskCategory)) {");
    });

    it("keeps the user's own pick", () => {
        expect(view).toContain("setReferenceTaskCategoryPinned(true)");
    });

    it("orders the fixed entries with the profile's keywords", () => {
        expect(view).toContain("orderWelcomeTaskSuggestions(list,");
        expect(view).toContain("profileTaskSuggestions?.highlights?.[referenceTaskCategory]");
        // The fixed table must still come from the local constant — the
        // backend only says which keyword it hit.
        expect(view).toContain("REFERENCE_TASK_SUGGESTIONS[referenceTaskCategory]");
    });

    it("reports suggestion_accepted feedback when clicking a profile suggestion card", () => {
        expect(view).toContain("RecordProfileFeedback");
        expect(view).toContain('signal: "suggestion_accepted"');
        expect(view).toContain('dimension: "work_patterns"');
        // The class branch is trim-guarded; an empty class falls back to the
        // title's current_goals report, so the payload carries the raw value.
        expect(view).toContain("class: feedbackClass,");
        expect(view).toContain("value: feedbackValue,");
    });
});

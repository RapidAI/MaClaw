import { describe, expect, it } from "vitest";
import {
    REFERENCE_QUICK_TASKS,
    REFERENCE_TASK_CATEGORIES,
    REFERENCE_TASK_SUGGESTIONS,
    orderWelcomeCategories,
    welcomeSuggestionBlocked,
} from "../welcomeReferenceTasks";

describe("welcome task suggestions (stage four)", () => {
    it("keeps the fixed table intact — it is the third layer", () => {
        expect(REFERENCE_QUICK_TASKS).toHaveLength(4);
        expect(REFERENCE_TASK_CATEGORIES).toHaveLength(8);
        const total = Object.values(REFERENCE_TASK_SUGGESTIONS).reduce((sum, list) => sum + list.length, 0);
        expect(total).toBe(18);
    });

    it("puts the profile's categories first and drops the excluded ones", () => {
        const order = orderWelcomeCategories(
            REFERENCE_TASK_CATEGORIES.map((category) => category.id),
            ["grant", "research"],
            ["writing"],
        );
        expect(order[0]).toBe("grant");
        expect(order[1]).toBe("research");
        expect(order).not.toContain("writing");
        expect(order).toHaveLength(7);
    });

    it("keeps the default order when there is no profile", () => {
        const order = orderWelcomeCategories(
            REFERENCE_TASK_CATEGORIES.map((category) => category.id),
            undefined,
            undefined,
        );
        expect(order).toEqual(REFERENCE_TASK_CATEGORIES.map((category) => category.id));
    });

    it("hides a fixed card the profile put off the table", () => {
        const competitor = REFERENCE_TASK_SUGGESTIONS.business.find((item) => item.id === "competitor");
        expect(competitor).toBeTruthy();
        expect(welcomeSuggestionBlocked(competitor!, ["竞品分析"])).toBe(true);
        expect(welcomeSuggestionBlocked(competitor!, [])).toBe(false);
        const plan = REFERENCE_TASK_SUGGESTIONS.business.find((item) => item.id === "project-plan");
        expect(welcomeSuggestionBlocked(plan!, ["竞品分析"])).toBe(false);
    });
});

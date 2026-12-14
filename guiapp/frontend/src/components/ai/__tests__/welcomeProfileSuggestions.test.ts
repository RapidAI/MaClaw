import { describe, expect, it } from "vitest";
import {
    REFERENCE_QUICK_TASKS,
    REFERENCE_TASK_CATEGORIES,
    REFERENCE_TASK_SUGGESTIONS,
    orderWelcomeCategories,
    orderWelcomeTaskSuggestions,
    welcomeSelectedCategory,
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

    it("promotes the fixed entry the profile hit, and drops nothing", () => {
        // The backend sends the keyword it matched per category; the entry
        // lives here, so the matching happens where the copy is.
        const ordered = orderWelcomeTaskSuggestions(REFERENCE_TASK_SUGGESTIONS.grant, ["科研申报", "申报"]);
        expect(ordered.map((item) => item.id)).toEqual(["proposal", "abstract"]);
        expect(ordered).toHaveLength(REFERENCE_TASK_SUGGESTIONS.grant.length);
    });

    it("keeps the fixed order when the profile hit nothing", () => {
        expect(orderWelcomeTaskSuggestions(REFERENCE_TASK_SUGGESTIONS.grant, []).map((item) => item.id))
            .toEqual(["proposal", "abstract"]);
        expect(orderWelcomeTaskSuggestions(REFERENCE_TASK_SUGGESTIONS.grant, undefined).map((item) => item.id))
            .toEqual(["proposal", "abstract"]);
    });

    it("prefers the longer hit — 「科研申报」比「申报」说得准", () => {
        const ordered = orderWelcomeTaskSuggestions(REFERENCE_TASK_SUGGESTIONS.business, ["合同", "竞品分析"]);
        expect(ordered[0].id).toBe("competitor");
        expect(ordered[1].id).toBe("contract-review");
    });

    it("still shows all 18 fixed entries after the promotion", () => {
        const all = Object.values(REFERENCE_TASK_SUGGESTIONS)
            .flatMap((list) => orderWelcomeTaskSuggestions(list, ["数据", "申报"]));
        expect(all).toHaveLength(18);
    });

    it("follows the profile's category until the user picks a tab", () => {
        // The profile's first category wins: a welcome page that still opens
        // on the default tab shows the fixed table and hides everything the
        // profile drove behind one click.
        expect(welcomeSelectedCategory("business", ["grant", "business"], false)).toBe("grant");
        // A pinned tab is the user's own choice.
        expect(welcomeSelectedCategory("business", ["grant", "business"], true)).toBe("business");
        // The current category was excluded by the profile — move anyway.
        expect(welcomeSelectedCategory("writing", ["grant", "business"], true)).toBe("grant");
        // Nothing visible: keep what we had.
        expect(welcomeSelectedCategory("business", [], false)).toBe("business");
    });

    it("opens on the category that actually carries a profile card", () => {
        // The rail order scores every profile value, a card belongs to the
        // category its own value matched, and only the first three cards
        // ship -- so the profile's first category can be one with no card
        // at all. Opening there shows the fixed table and none of the
        // profile layer.
        // 「竞品分析」是 business 那一栏里的**卡片**，不是一个分类 —— 分类只有
        // REFERENCE_TASK_CATEGORIES 里那八个（rail 上也是从那八个排出来的）。
        // 画像的第一分类「grant」没有卡片时，落到有卡片的那一栏。
        expect(welcomeSelectedCategory("business", ["grant", "business"], false, ["business"])).toBe("business");
        // The profile's first category still wins when it has a card.
        expect(welcomeSelectedCategory("business", ["grant", "business"], false, ["grant"])).toBe("grant");
        // No card anywhere: the profile's first category, as before.
        expect(welcomeSelectedCategory("business", ["grant", "business"], false, [])).toBe("grant");
        // A card in a category the profile excluded does not win.
        expect(welcomeSelectedCategory("business", ["grant", "business"], false, ["writing"])).toBe("grant");
        // The user's own pick still wins over a category with a card.
        expect(welcomeSelectedCategory("business", ["grant", "business"], true, ["grant"])).toBe("business");
        // The current category was excluded: move to the one with a card.
        expect(welcomeSelectedCategory("writing", ["grant", "business"], true, ["business"])).toBe("business");
    });
});

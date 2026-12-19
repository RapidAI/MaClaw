import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const srcRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const welcomeCss = readFileSync(resolve(srcRoot, "styles/partials/100-pet-store-mc.css"), "utf8");

function cssWithoutComments(css: string): string {
    // Closed comments first, then an unterminated one (CSS comments do not
    // nest: one stray open comments out the rest of the sheet).
    return css.replace(/\/\*[\s\S]*?\*\//g, "").replace(/\/\*[\s\S]*$/, "");
}

function ruleBody(selector: string, css: string): string {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = css.match(new RegExp("(?:^|[}\\n])\\s*(?:[^{};]+,\\s*)?\\s*" + escaped + "\\s*(?:,[^{}]*)?\\{([^}]*)\\}"));
    expect(match, selector).toBeTruthy();
    return match![1];
}

const css = cssWithoutComments(welcomeCss);

describe("welcome headline size (今天要完成什么？)", () => {
    it("defines the shared font-size variable and feeds the title from it", () => {
        // The 找布宝管家 pill reads the same variable for its height, so the
        // title must not fall back to a hard-coded px font-size.
        expect(ruleBody(".mc-welcome", css)).toContain("--mc-welcome-title-size: 28px");
        const title = ruleBody(".mc-welcome__title", css);
        expect(title).toContain("font-size: var(--mc-welcome-title-size, 28px) !important");
        expect(title).not.toMatch(/font-size:\s*\d+px/);
    });

    it("keeps the title's breakpoint sizes in cascade order", () => {
        const narrow = css.indexOf("@media (max-width: 1200px) { .mc-welcome { --mc-welcome-title-size: 24px; } }");
        const tablet = css.indexOf("@media (min-width: 761px) and (max-width: 1100px) { .mc-welcome { --mc-welcome-title-size: 28px; } }");
        const desktop = css.indexOf("@media (min-width: 1280px) { .mc-welcome { --mc-welcome-title-size: 30px; } }");
        expect(narrow).toBeGreaterThan(-1);
        // The tablet rule must come after the narrow rule to restore 28px, and
        // desktop (>=1280px) sits last so it wins at wide widths.
        expect(tablet).toBeGreaterThan(narrow);
        expect(desktop).toBeGreaterThan(tablet);
    });

    it("centers the title + 找布宝管家 row and hands the heading margin to the row", () => {
        const row = ruleBody(".mc-welcome .mc-welcome__title-row", css);
        expect(row).toContain("display: flex");
        expect(row).toContain("align-items: center");
        expect(row).toContain("justify-content: center");
        expect(row).toContain("gap: 12px");
        expect(row).toContain("margin: 0 0 10px");
        expect(ruleBody(".mc-welcome .mc-welcome__title-row > .mc-welcome__title", css)).toContain("margin: 0 !important");
    });
});

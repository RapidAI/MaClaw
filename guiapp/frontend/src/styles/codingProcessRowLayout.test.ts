import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const srcRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const markdownCssPath = resolve(srcRoot, "styles/partials/90-im-channels-markdown.css");
const markdownCss = readFileSync(markdownCssPath, "utf8");

/**
 * CSS block comments do not nest: one stray unclosed comment-open comments
 * out every rule up to the NEXT closing marker — silently. That bit the
 * 思考过程 row once: a dangling comment-open after the session-goal pill
 * rule swallowed the whole `.caps-process-row` base rule, and the coding
 * trail's thought head fell back to the UA summary list-item layout — the
 * disclosure marker came back and the label wrapped under the icon
 * (2026-12-10 screenshot). The rule text still sat in the file, so a plain
 * text assertion would pass; the guard has to read the sheet the way the
 * browser does, with comments stripped first.
 */
function cssWithoutComments(css: string): string {
    // Closed comments first, then an unterminated one: a stray comment-open
    // with no closing marker comments the sheet out to EOF (CSS has no
    // nesting), and the guard must read the sheet the way the browser does.
    return css.replace(/\/\*[\s\S]*?\*\//g, "").replace(/\/\*[\s\S]*$/, "");
}

function ruleBody(selector: string, css: string): string {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    // The selector has to start a rule in the comment-stripped sheet. A
    // longer selector that merely ends with the same class is a different box.
    const match = css.match(new RegExp("(?:^|[}\\n])\\s*(?:[^{};]+,\\s*)?\\s*" + escaped + "\\s*(?:,[^{}]*)?\\{([^}]*)\\}"));
    expect(match, selector).toBeTruthy();
    return match![1];
}

describe("coding process row layout (思考过程行)", () => {
    it("keeps the .caps-process-row base rule outside any comment", () => {
        const body = ruleBody(".caps-process-row", cssWithoutComments(markdownCss));
        // The thought head is a <summary>: without display:flex the UA
        // list-item layout stacks the icon above the label and the
        // disclosure marker (governed by list-style in current Chromium —
        // the ::-webkit-details-marker rule is dead there) comes back.
        expect(body).toContain("display: flex");
        expect(body).toContain("align-items: center");
        expect(body).toContain("list-style: none");
        expect(body).toContain("min-height: 28px");
    });

    it("keeps the thought head wiring next to it", () => {
        const css = cssWithoutComments(markdownCss);
        expect(ruleBody(".caps-process-thought-head", css)).toContain("gap: 6px");
        expect(ruleBody(".caps-process-thought-head .caps-process-body", css)).toContain("flex: 0 1 auto");
        expect(ruleBody("summary.caps-process-row", css)).toContain("cursor: pointer");
    });
});

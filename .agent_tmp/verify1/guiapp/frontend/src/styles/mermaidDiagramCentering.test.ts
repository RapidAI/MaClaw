import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const srcRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const markdownCss = readFileSync(resolve(srcRoot, "styles/partials/90-im-channels-markdown.css"), "utf8");

function ruleBody(selector: string, css = markdownCss): string {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    // The selector has to start a rule. A longer selector that merely ends
    // with the same class (the panning will-change rule) is a different box.
    // Earlier selectors in a grouped rule are allowed on the same line/block.
    const match = css.match(new RegExp("(?:^|[}\\n])\\s*(?:[^{};]+,\\s*)?\\s*" + escaped + "\\s*(?:,[^{}]*)?\\{([^}]*)\\}"));
    expect(match, selector).toBeTruthy();
    return match![1];
}

describe("mermaid diagram centering", () => {
    it("centres a zoomed-out chat diagram instead of pinning it to the left", () => {
        // The zoom is the root svg's width as a percentage of the column, so
        // anything under 100% leaves empty space beside the drawing. Without
        // auto margins that space all lands on the right.
        const body = ruleBody(".amd-diagram > svg");
        expect(body).toContain("display: block");
        expect(body).toContain("margin-left: auto");
        expect(body).toContain("margin-right: auto");
    });

    it("keeps the chat diagram box itself full width", () => {
        // Centring has to happen on the drawing, not on its box: the box is the
        // percentage's reference, so shrinking it would shrink the diagram again.
        expect(ruleBody(".amd-diagram")).toContain("max-width: 100%");
        expect(ruleBody(".amd-figure")).toContain("width: 100%");
    });

    it("pins the column width for every chat bubble that can hold a diagram", () => {
        // A diagram svg is width:100% of its bubble. When the bubble is a
        // shrink-wrapped flex item, that percentage has no definite box:
        // Chromium falls back to the replaced element's 300px default and the
        // chart renders at about half the chat width. Every bubble therefore
        // takes the column; its own max-width still caps the diagram. The bot
        // chat entry pins the same rule next to its screenshot rule
        // (DesktopBotWorkspace.css).
        for (const selector of [
            ".mc-conversation-body [data-testid^='assistant-chat-ai-bubble-']:has(.amd-figure)",
            "[data-testid='file-companion-message-assistant']:has(.amd-figure)",
            "[data-testid^='group-msg-content-']:has(.amd-figure)",
            "[data-testid^='ve-msg-content-']:has(.amd-figure)",
            "[data-testid^='ve-local-msg-content-']:has(.amd-figure)",
        ]) {
            expect(ruleBody(selector), selector).toContain("width: 100%");
        }
    });

    it("centres the enlarged preview on the stage while zooming", () => {
        // The canvas is the fitted drawing, placed at the stage centre. Scale
        // grows that box from its own centre, so the chart does not sit on
        // the left of a full-stage layer.
        const canvas = ruleBody(".amd-preview-canvas");
        expect(canvas).toContain("transform-origin: center center");
        expect(canvas).not.toContain("inset:");
        const fitted = ruleBody(".amd-preview-canvas.is-fitted");
        expect(fitted).toContain("left: 50%");
        expect(fitted).toContain("top: 50%");
        expect(ruleBody(".amd-preview-canvas.is-unmeasured")).toContain("inset: 0");
        const drawing = ruleBody(".amd-preview-canvas .amd-diagram");
        expect(drawing).toContain("align-items: center");
        expect(drawing).toContain("justify-content: center");
        expect(drawing).toContain("min-width: 0");
        expect(ruleBody(".amd-preview-canvas .amd-diagram > svg")).toContain("min-width: 0");
    });

    it("centres the document-preview diagram too", () => {
        // Mermaid caps this surface's svg at its own pixel width, so a compact
        // drawing sits at the left of a wide preview column. Auto margins only
        // centre a block-level box, hence display: block next to them.
        const body = ruleBody(".wdp-diagram > svg");
        expect(body).toContain("display: block");
        expect(body).toContain("margin-left: auto");
        expect(body).toContain("margin-right: auto");
    });
});

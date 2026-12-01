import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const here = dirname(fileURLToPath(import.meta.url));
const css = readFileSync(resolve(here, "../../../App.css"), "utf8");

describe("task execution header pending pill", () => {
    it("uses the title ink instead of the warning amber", () => {
        expect(css).toContain("--mc-wait: var(--mc-chrome-ink, var(--theme-text-secondary))");
        expect(css).toMatch(
            /#App \.mc-task-execution-status\[data-status='pending'\] \{\s*background: var\(--mc-wait-bg\) !important;\s*border-color: var\(--mc-wait-border\) !important;\s*color: var\(--mc-wait\) !important;/,
        );
        expect(css).not.toContain("rgba(243,154,36");
    });

    it("does not let the dark warning lock repaint the header pill", () => {
        expect(css).not.toContain("#App[data-ai-theme='dark'] .mc-task-execution-status[data-status='pending']");
        expect(css).not.toContain("#App[data-ai-theme='dark'] .mc-task-execution-status--pending");
    });

    it("keeps pending execution steps on the quiet neutral trio", () => {
        // Reversed on 2026-12-01: pending is the default state of a fresh
        // multi-step plan, and the old --theme-warning amber row wash painted
        // the whole panel tan. Steps now share the header pill's quiet
        // --mc-wait-* treatment with muted text (see AGENTS.md plan-confirmation
        // chrome note); amber stays reserved for genuine needs-action chips.
        const match = css.match(
            /#App \.mc-execution-step\[data-status='pending'\] \{([^}]*)\}/,
        );
        expect(match).not.toBeNull();
        const rule = match?.[1] ?? "";
        expect(rule).toContain("background: var(--mc-wait-bg) !important;");
        expect(rule).toContain("border-color: var(--mc-wait-border) !important;");
        expect(rule).toContain("color: var(--mc-muted) !important;");
        expect(rule).not.toContain("--theme-warning");
    });
});

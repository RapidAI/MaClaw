import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// The step card lives inside the floating coding popover. App.css is assembled
// from src/styles/partials/*, so these read the shipped rules, not a mock.
const here = dirname(fileURLToPath(import.meta.url));
const css = readFileSync(resolve(here, "../../../App.css"), "utf8");

describe("coding workbench step card chrome", () => {
    it("keeps the card inside the floating popover's padding box", () => {
        // Execution-page geometry paints `.mc-execution-timeline` at
        // min(100%, 980px); with content-box padding inside the 420px popover
        // that overflowed by ~38px, and overflow-x:hidden cut the status pills
        // in half. width:auto + border-box is the fix — do not drop it.
        const match = css.match(
            /#App \[data-testid="coding-control-popover"\] \.mc-execution-timeline \{([^}]*)\}/,
        );
        expect(match).not.toBeNull();
        const rule = match?.[1] ?? "";
        expect(rule).toContain("width: auto;");
        expect(rule).toContain("max-width: 100%;");
        expect(rule).toContain("box-sizing: border-box;");
    });

    it("keeps pending step rows on the quiet wait trio in dark mode", () => {
        // Light pending was reversed on 2026-12-01; the dark rule kept the
        // amber --theme-warning wash until the 2026-12 card restyle. Pending is
        // the default of a fresh plan, not a needs-action chip.
        const match = css.match(
            /#App\[data-ai-theme='dark'\] \.mc-execution-step\[data-status='pending'\][^{]*\{([^}]*)\}/,
        );
        expect(match).not.toBeNull();
        const rule = match?.[1] ?? "";
        expect(rule).toContain("background: var(--mc-wait-bg) !important;");
        expect(rule).toContain("border-color: var(--mc-wait-border) !important;");
        expect(rule).toContain("color: var(--mc-muted) !important;");
        expect(rule).not.toContain("--theme-warning");
    });
});

describe("coding workbench step card failed rows", () => {
    it("keeps failed rows quiet with the red title carrying the signal", () => {
        // 2026-12-11: 出错的不要红背景，只要红标题 — no red row wash/border;
        // the red title (plus icon mark + status pill) carries the failure.
        // Status spellings follow the TS predicates: failed|verify_failed|
        // error, and cancelled appears as both spellings in the wild.
        const lightRule = css.match(
            /#App \.mc-execution-step\[data-status='failed'\] \.mc-execution-step-title,[^{}]*\.mc-execution-step-title \{([^}]*)\}/,
        );
        expect(lightRule).not.toBeNull();
        expect(lightRule?.[1] ?? "").toContain("color: var(--theme-danger)");
        const darkRule = css.match(
            /#App\[data-ai-theme='dark'\] \.mc-execution-step\[data-status='failed'\] \.mc-execution-step-title,[^{}]*\.mc-execution-step-title \{([^}]*)\}/,
        );
        expect(darkRule).not.toBeNull();
        expect(darkRule?.[1] ?? "").toContain("color: var(--theme-danger) !important;");
        // The old red row washes must not come back (120 wash + 110 reference skin).
        expect(css).not.toContain("#App .mc-execution-step[data-status='failed'],\n#App .mc-execution-step[data-status='verify_failed'] { background:");
        expect(css).not.toMatch(/\.mc-execution-step\[data-status='failed'\][^{]*\{[^}]*background:\s*rgba\(220, 38, 38/);
    });
});

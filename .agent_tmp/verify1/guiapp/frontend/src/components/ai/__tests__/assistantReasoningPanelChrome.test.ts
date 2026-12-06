import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { reasoningPanelChrome } from "../AssistantReasoningPanel";
import { darkTheme, lightTheme } from "../aiAssistantPanelTheme";

const here = dirname(fileURLToPath(import.meta.url));
const css = readFileSync(resolve(here, "../../../App.css"), "utf8");

describe("reasoningPanelChrome", () => {
    it("keeps the thought inline: no surface, no rail, no recessed fill", () => {
        const light = reasoningPanelChrome(lightTheme);
        expect(light.background).toBeUndefined();
        expect(light.border).toBeUndefined();
        expect(light.borderLeft).toBeUndefined();
        expect(light.boxShadow).toBeUndefined();
        expect(light.borderRadius).toBeUndefined();
        expect(light.color).toBe(lightTheme.text);
        expect(light.fontSize).toBe("13px");
        expect(light.boxSizing).toBe("border-box");

        const dark = reasoningPanelChrome(darkTheme);
        expect(dark.background).toBeUndefined();
        expect(dark.border).toBeUndefined();
        expect(dark.boxShadow).toBeUndefined();
        expect(dark.color).toBe(darkTheme.text);
    });
});

describe("assistant reasoning panel CSS", () => {
    it("does not let a stylesheet !important repaint the thinking panel", () => {
        expect(css).not.toMatch(/\.assistant-reasoning-panel[\s,{][^}]*!important/);
    });

    it("lays the thought body out inline without an inner scroll box", () => {
        expect(css).toMatch(/\.assistant-reasoning-body\s*\{[^}]*padding-left:\s*22px/);
        expect(css).not.toMatch(/\.assistant-reasoning-body\s*\{[^}]*max-height/);
        expect(css).not.toMatch(/\.assistant-reasoning-body\s*\{[^}]*overflow:\s*auto/);
    });

    it("drops the disclosure chevron from the static thinking title", () => {
        expect(css).not.toContain(".assistant-reasoning-summary::before");
        expect(css).toContain(".assistant-reasoning-mark");
    });
});

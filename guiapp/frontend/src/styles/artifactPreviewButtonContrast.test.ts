import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { assistantDarkSchemes } from "../components/ai/assistantDarkSchemes";
import { assistantLightSchemes } from "../components/ai/assistantLightSchemes";

const stylesDir = dirname(fileURLToPath(import.meta.url));
const shell = readFileSync(resolve(stylesDir, "partials/110-mc-app-shell.css"), "utf8");
const tokens = readFileSync(resolve(stylesDir, "partials/00-tokens.css"), "utf8");

function ruleStartingAt(css: string, selector: string): string {
    const start = css.indexOf(`\n${selector}`);
    if (start < 0) throw new Error(`missing rule: ${selector}`);
    const open = css.indexOf("{", start);
    let depth = 0;
    for (let i = open; i < css.length; i += 1) {
        if (css[i] === "{") depth += 1;
        else if (css[i] === "}") {
            depth -= 1;
            if (depth === 0) return css.slice(start + 1, i + 1);
        }
    }
    throw new Error(`unclosed rule: ${selector}`);
}

type Rgb = { r: number; g: number; b: number; a: number };

function parseColor(value: string): Rgb {
    const s = value.trim();
    const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(s);
    if (hex) {
        let h = hex[1];
        if (h.length === 3) h = h.split("").map((c) => c + c).join("");
        const n = parseInt(h, 16);
        return { r: (n >> 16) & 255, g: (n >> 8) & 255, b: n & 255, a: 1 };
    }
    const rgba = /^rgba?\(([^)]+)\)$/i.exec(s);
    if (!rgba) throw new Error(`unparseable colour: ${value}`);
    const p = rgba[1].split(/[,\s/]+/).filter(Boolean).map(Number);
    return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 };
}

/** color-mix(in srgb, a pct%, b) — both operands are opaque. */
function mix(a: Rgb, b: Rgb, pct: number): Rgb {
    const t = pct / 100;
    return { r: a.r * t + b.r * (1 - t), g: a.g * t + b.g * (1 - t), b: a.b * t + b.b * (1 - t), a: 1 };
}

/** Source-over composite of a translucent fill onto an opaque parent. */
function composite(fill: Rgb, parent: Rgb): Rgb {
    return {
        r: fill.r * fill.a + parent.r * (1 - fill.a),
        g: fill.g * fill.a + parent.g * (1 - fill.a),
        b: fill.b * fill.a + parent.b * (1 - fill.a),
        a: 1,
    };
}

function luminance(c: Rgb): number {
    const lin = (v: number) => {
        const s = v / 255;
        return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    };
    return 0.2126 * lin(c.r) + 0.7152 * lin(c.g) + 0.0722 * lin(c.b);
}

function contrastRatio(a: Rgb, b: Rgb): number {
    const la = luminance(a);
    const lb = luminance(b);
    const lighter = Math.max(la, lb);
    const darker = Math.min(la, lb);
    return (lighter + 0.05) / (darker + 0.05);
}

describe("artifact preview button contrast", () => {
    it("keeps the filled preview label on the shared pale primary fill", () => {
        const fill = ruleStartingAt(shell, ".mc-task-artifact-item__actions .mc-artifact-btn--fill");
        expect(fill).toContain("background: var(--mc-btn-primary-bg)");
        expect(fill).toContain("color: var(--mc-btn-primary-ink)");

        const hover = ruleStartingAt(shell, ".mc-task-artifact-item__actions .mc-artifact-btn--fill:hover:not(:disabled)");
        expect(hover).toContain("background: var(--mc-btn-primary-bg-hover)");
        expect(hover).toContain("color: var(--mc-btn-primary-ink)");

        const generic = ruleStartingAt(shell, ".mc-task-result-card__actions button:hover:not(.mc-artifact-btn--fill)");
        expect(generic).toContain("color: var(--mc-btn-primary-ink)");
        expect(generic).not.toContain("!important");
        expect(shell).not.toContain(".mc-task-result-card__actions button:hover {");

        const darkGeneric = "#App[data-ai-theme='dark'] .mc-task-artifacts .mc-task-artifact-item__actions button:hover:not(:disabled):not(.mc-artifact-btn--fill)";
        expect(ruleStartingAt(shell, darkGeneric)).toContain("color: var(--mc-btn-primary-ink)");
        const darkFill = ruleStartingAt(shell, "#App[data-ai-theme='dark'] .mc-task-artifacts .mc-task-artifact-item__actions .mc-artifact-btn--fill");
        expect(darkFill).toContain("color: var(--mc-btn-primary-ink)");
    });

    it("keeps the pale primary label at 4.5:1 on its own fill in every scheme", () => {
        expect(tokens).toContain("--mc-btn-primary-bg: var(--theme-primary-soft)");
        expect(tokens).toContain("--mc-btn-primary-ink: color-mix(in srgb, var(--theme-primary-strong) 55%, var(--theme-text-primary))");

        for (const scheme of [...assistantLightSchemes, ...assistantDarkSchemes]) {
            const v = scheme.cssVars;
            const ink = mix(parseColor(v.primaryStrong), parseColor(v.textPrimary), 55);
            const fill = composite(parseColor(v.primarySoft), parseColor(v.surface));
            expect(contrastRatio(ink, fill), `${scheme.id} primary fill`).toBeGreaterThanOrEqual(4.5);
            const hover = mix(parseColor(v.primary), parseColor(v.surface), 16);
            expect(contrastRatio(ink, hover), `${scheme.id} primary hover`).toBeGreaterThanOrEqual(4.5);
        }
    });
});
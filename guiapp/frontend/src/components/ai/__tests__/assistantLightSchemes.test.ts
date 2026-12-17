import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, it } from "vitest";
import { getInputActionButtonStyle, lightTheme, overlayTheme, relativeLuminance } from "../aiAssistantPanelTheme";
import {
    assistantLightSchemes,
    getAssistantLightScheme,
    isAssistantLightSchemeId,
    readStoredAssistantLightSchemeId,
    ASSISTANT_LIGHT_SCHEME_STORAGE_KEY,
} from "../assistantLightSchemes";
import { buildBootThemePalette, renderBootThemeScript } from "../themeBootPalette";

const here = dirname(fileURLToPath(import.meta.url));
const frontendSrc = resolve(here, "../../..");

function contrastRatio(fg: string, bg: string): number {
    const L1 = relativeLuminance(fg);
    const L2 = relativeLuminance(bg);
    if (L1 == null || L2 == null) throw new Error(`unparseable ${fg} / ${bg}`);
    const lighter = Math.max(L1, L2);
    const darker = Math.min(L1, L2);
    return (lighter + 0.05) / (darker + 0.05);
}

type Rgb = { r: number; g: number; b: number; a: number };

function parseCssColor(value: string): Rgb | null {
    const s = value.trim();
    const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(s);
    if (hex) {
        let h = hex[1];
        if (h.length === 3) h = h.split("").map((c) => c + c).join("");
        const n = parseInt(h, 16);
        return { r: (n >> 16) & 255, g: (n >> 8) & 255, b: n & 255, a: 1 };
    }
    const rgba = /^rgba?\(([^)]+)\)$/i.exec(s);
    if (!rgba) return null;
    const p = rgba[1].split(/[,\s/]+/).filter(Boolean).map(Number);
    return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 };
}

function toHex(c: { r: number; g: number; b: number }): string {
    return "#" + [c.r, c.g, c.b].map((v) => Math.round(v).toString(16).padStart(2, "0")).join("");
}

/** color-mix(in srgb, a pct%, b) — both operands are opaque. */
function mixHex(a: string, b: string, pct: number): string {
    const ca = parseCssColor(a)!;
    const cb = parseCssColor(b)!;
    const t = pct / 100;
    return toHex({ r: ca.r * t + cb.r * (1 - t), g: ca.g * t + cb.g * (1 - t), b: ca.b * t + cb.b * (1 - t) });
}

/** Source-over composite of a translucent tint onto an opaque parent. */
function tintOver(fill: string, parent: string): string {
    const cf = parseCssColor(fill)!;
    const cp = parseCssColor(parent)!;
    return toHex({
        r: cf.r * cf.a + cp.r * (1 - cf.a),
        g: cf.g * cf.a + cp.g * (1 - cf.a),
        b: cf.b * cf.a + cp.b * (1 - cf.a),
    });
}

function parseSchemeBlock(css: string, schemeId: string): Record<string, string> {
    const re = new RegExp(`\\[data-ai-light-scheme='${schemeId}'\\]\\s*\\{([^}]+)\\}`);
    const match = re.exec(css);
    expect(match, `missing CSS block for ${schemeId}`).toBeTruthy();
    const vars: Record<string, string> = {};
    for (const line of match![1].split(";")) {
        const trimmed = line.trim();
        if (!trimmed.startsWith("--theme-")) continue;
        const [name, value] = trimmed.split(":");
        if (name && value) vars[name.trim()] = value.trim();
    }
    return vars;
}

const cssTokenMap = {
    primary: "--theme-primary",
    primaryStrong: "--theme-primary-strong",
    primarySoft: "--theme-primary-soft",
    pageBg: "--theme-page-bg",
    surface: "--theme-surface",
    surfaceMuted: "--theme-surface-muted",
    textPrimary: "--theme-text-primary",
    textSecondary: "--theme-text-secondary",
    textMuted: "--theme-text-muted",
    border: "--theme-border",
    borderSubtle: "--theme-border-subtle",
    success: "--theme-success",
    successBg: "--theme-success-bg",
    warning: "--theme-warning",
    warningBg: "--theme-warning-bg",
    danger: "--theme-danger",
    dangerBg: "--theme-danger-bg",
    linkColor: "--theme-link-color",
    infoBg: "--theme-info-bg",
    onPrimary: "--theme-on-primary",
} as const;

describe("assistant light schemes", () => {
    afterEach(() => {
        window.localStorage.removeItem(ASSISTANT_LIGHT_SCHEME_STORAGE_KEY);
    });

    it("puts Paper White first and uses it as the fallback scheme", () => {
        expect(assistantLightSchemes[0]?.id).toBe("paper");
        expect(getAssistantLightScheme("unknown").id).toBe("paper");
        expect(isAssistantLightSchemeId("paper")).toBe(true);
        expect(isAssistantLightSchemeId("fluent")).toBe(true);
        expect(isAssistantLightSchemeId("not-a-scheme")).toBe(false);
    });

    it("defaults to Paper White when no preference is stored", () => {
        expect(readStoredAssistantLightSchemeId()).toBe("paper");
    });

    it("preserves valid stored preferences", () => {
        window.localStorage.setItem(ASSISTANT_LIGHT_SCHEME_STORAGE_KEY, "notion");
        expect(readStoredAssistantLightSchemeId()).toBe("notion");
        window.localStorage.setItem(ASSISTANT_LIGHT_SCHEME_STORAGE_KEY, "github");
        expect(readStoredAssistantLightSchemeId()).toBe("github");
        window.localStorage.setItem(ASSISTANT_LIGHT_SCHEME_STORAGE_KEY, "fluent");
        expect(readStoredAssistantLightSchemeId()).toBe("fluent");
    });

    it("exposes the Paper White palette tokens", () => {
        const scheme = getAssistantLightScheme("paper");
        // Pure white canvas with near-black ink and neutral gray chrome.
        expect(scheme.cssVars.pageBg).toBe("#ffffff");
        expect(scheme.cssVars.surface).toBe("#ffffff");
        expect(scheme.cssVars.surfaceMuted).toBe("#f5f5f6");
        expect(scheme.cssVars.primary).toBe("#1a1a1a");
        expect(scheme.cssVars.textPrimary).toBe("#1a1a1a");
        expect(scheme.assistantTheme.bg).toBe("#ffffff");
        expect(scheme.assistantTheme.sendBtnBg).toBe("#171717");
    });

    it("exposes the Fluent Azure palette tokens", () => {
        const scheme = getAssistantLightScheme("fluent");
        // Canvas tints so white cards read as raised surfaces (surface stays white).
        expect(scheme.cssVars.pageBg).toBe("#f7f9fc");
        expect(scheme.cssVars.primary).toBe("#2e75cb");
        expect(scheme.cssVars.surface).toBe("#ffffff");
        expect(scheme.assistantTheme.bg).toBe("#f7f9fc");
        expect(scheme.assistantTheme.sendBtnBg).toBe("#1769e8");
    });

    it("keeps overlay/light fallbacks aligned with Paper White", () => {
        const paper = getAssistantLightScheme("paper").assistantTheme;
        expect(lightTheme).toEqual(paper);
        expect(overlayTheme).toEqual(paper);
    });

    it("keeps the :root fallback palette on the default Paper White scheme", () => {
        const tokens = readFileSync(resolve(frontendSrc, "styles/partials/00-tokens.css"), "utf8");
        const paper = getAssistantLightScheme("paper");
        expect(tokens).toContain(`--theme-primary: ${paper.cssVars.primary};`);
        expect(tokens).toContain(`--theme-page-bg: ${paper.cssVars.pageBg};`);
        expect(tokens).toContain(`--theme-surface-muted: ${paper.cssVars.surfaceMuted};`);
        expect(tokens).toContain(`--theme-text-primary: ${paper.cssVars.textPrimary};`);
        expect(tokens).toContain(`--theme-border: ${paper.cssVars.border};`);
        // The pre-paint shadow scale is neutral like Paper White's scheme block.
        expect(tokens).toContain("--shadow-md: 0 1px 2px rgba(0, 0, 0, 0.03), 0 4px 14px -2px rgba(0, 0, 0, 0.07);");
    });

    it("keeps the Paper White rail on its white surface instead of the 7% accent wash", () => {
        const shell = readFileSync(resolve(frontendSrc, "styles/partials/110-mc-app-shell.css"), "utf8");
        // The final cross-page bridge paints #App .sidebar with 7% accent over
        // --mc-surface. With the ink accent that is #efefef, so Paper White has
        // to override the bridge at higher specificity.
        expect(shell).toContain("#App[data-ai-light-scheme='paper'] .sidebar,");
        expect(shell).toContain("#App[data-ai-light-scheme='paper'] .mc-nav-rail {");
        expect(shell).toContain("background: var(--theme-surface) !important;");
    });

    it("keeps Paper White muted text, link and send fill readable", () => {
        const scheme = getAssistantLightScheme("paper");
        expect(contrastRatio(scheme.cssVars.textMuted, scheme.cssVars.pageBg)).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(scheme.cssVars.textMuted, scheme.cssVars.surfaceMuted)).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(scheme.cssVars.linkColor, scheme.cssVars.pageBg)).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(scheme.assistantTheme.sendBtnColor, scheme.assistantTheme.sendBtnBg)).toBeGreaterThanOrEqual(4.5);
    });

    it("uses the selected scheme for light-mode send chrome", () => {
        const fluent = getAssistantLightScheme("fluent").assistantTheme;
        const send = getInputActionButtonStyle(fluent, "light", "send");
        expect(send.background).toBe(fluent.sendBtnBg);
        expect(send.color).toBe(fluent.sendBtnColor);
        const github = getAssistantLightScheme("github").assistantTheme;
        expect(getInputActionButtonStyle(github, "light", "send").background).toBe(github.sendBtnBg);
        expect(getInputActionButtonStyle(github, "light", "send").background).not.toBe(fluent.sendBtnBg);
    });

    it("keeps Fluent muted text and send fill readable", () => {
        const scheme = getAssistantLightScheme("fluent");
        expect(contrastRatio(scheme.cssVars.textMuted, scheme.cssVars.pageBg)).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(scheme.assistantTheme.sendBtnColor, scheme.assistantTheme.sendBtnBg)).toBeGreaterThanOrEqual(4.5);
    });

    it("paints the new-task send mark in the shared accent ink on the pale primary fill", () => {
        const shell = readFileSync(resolve(frontendSrc, "styles/partials/110-mc-app-shell.css"), "utf8");
        expect(shell).toContain("#App [data-testid='ai-panel-root'][data-ai-view='welcome'] .ai-composer button.ai-composer-send");
        expect(shell).toContain("background: var(--mc-btn-primary-bg) !important");
        expect(shell).toContain("color: var(--mc-btn-primary-ink) !important");
        expect(shell).toContain("button.ai-composer-send svg *");
        expect(shell).toContain("stroke-width: 2.25");
        const mark = shell.slice(shell.indexOf("button.ai-composer-send > span"));
        expect(mark.indexOf("border-color: var(--mc-btn-primary-ink) !important")).toBeGreaterThanOrEqual(0);
        expect(mark.indexOf("border-top-color: transparent !important")).toBeGreaterThan(mark.indexOf("border-color: var(--mc-btn-primary-ink) !important"));
        const darkMark = mark.slice(mark.indexOf("data-ai-theme='dark'"));
        const darkRing = darkMark.indexOf("border-color: var(--mc-btn-primary-ink) !important");
        expect(darkRing).toBeGreaterThanOrEqual(0);
        expect(darkMark.indexOf("border-top-color: transparent !important")).toBeGreaterThan(darkRing);
        // The mark rides the shared pale fill, so the accent ink (mixed toward
        // the scheme body ink) has to clear 4.5:1 on the tint itself.
        for (const scheme of assistantLightSchemes) {
            const ink = mixHex(scheme.cssVars.primaryStrong, scheme.cssVars.textPrimary, 55);
            const base = tintOver(scheme.cssVars.primarySoft, scheme.cssVars.surface);
            const hover = mixHex(scheme.cssVars.primary, scheme.cssVars.surface, 16);
            expect(contrastRatio(ink, base), scheme.id + " base").toBeGreaterThanOrEqual(4.5);
            expect(contrastRatio(ink, hover), scheme.id + " hover").toBeGreaterThanOrEqual(4.5);
        }
    });

    it("paints the Bubao workbench send button solid near-black in Paper White only", () => {
        const shell = readFileSync(resolve(frontendSrc, "styles/partials/110-mc-app-shell.css"), "utf8");
        // The workbench host opens by default and covers the assistant panel,
        // so its composer send is the first send button users see.
        expect(shell).toContain("#App[data-ai-light-scheme='paper'] .bubao-composer__send,");
        expect(shell).toContain("#App[data-ai-light-scheme='paper'] .bubao-composer__send:disabled {");
        const bubao = shell.slice(shell.indexOf("#App[data-ai-light-scheme='paper'] .bubao-composer__send,"));
        expect(bubao.indexOf("background: var(--theme-primary) !important")).toBeGreaterThanOrEqual(0);
        expect(bubao.indexOf("border-color: var(--theme-primary) !important")).toBeGreaterThanOrEqual(0);
        expect(bubao.indexOf("color: var(--theme-on-primary) !important")).toBeGreaterThanOrEqual(0);
        expect(bubao.indexOf("opacity: 1 !important")).toBeGreaterThanOrEqual(0);
        // Hover stays solid: the border must match the mixed fill, not turn transparent.
        const hover = bubao.slice(bubao.indexOf(":hover:not(:disabled)"));
        expect(hover.indexOf("color-mix(in srgb, var(--theme-primary) 86%, #ffffff) !important")).toBeGreaterThanOrEqual(0);
        expect(hover.indexOf("border-color: color-mix(in srgb, var(--theme-primary) 86%, #ffffff) !important")).toBeGreaterThan(
            hover.indexOf("background: color-mix(in srgb, var(--theme-primary) 86%, #ffffff) !important"),
        );
        expect(bubao.indexOf(".bubao-composer__send .bubao-send-spinner")).toBeGreaterThanOrEqual(0);
        // The shared base chip stays for explicit schemes and dark mode.
        expect(shell).toContain(".bubao-composer__send {\n    border-color: var(--mc-btn-primary-border);\n    background: var(--mc-btn-primary-bg);");
    });

    it("keeps light interface ink in the rail-to-black band and never pure black", () => {
        const css = readFileSync(resolve(frontendSrc, "styles/partials/120-app-responsive.css"), "utf8");
        const shell = readFileSync(resolve(frontendSrc, "styles/partials/110-mc-app-shell.css"), "utf8");
        expect(css).toContain("[data-ai-light-scheme]:not([data-ai-theme='dark'])");
        expect(css).toContain("--theme-text-primary: var(--mc-chrome-ink)");
        expect(css).toContain("--theme-text-secondary: color-mix(in srgb, var(--mc-chrome-ink) 55%, var(--theme-text-muted))");
        expect(css).toContain("--mc-text-anchor");
        // --office-muted is bound at :root (the default scheme); rebind it on
        // the scheme root so explicit schemes do not inherit the default muted.
        expect(css).toContain("--office-muted: var(--theme-text-muted)");
        // The shared chrome-ink mix freezes its muted seed to the legacy Fluent
        // gray. Reading --office-muted / --theme-text-muted here resolves
        // against :root (the default scheme), so every explicit scheme's ink
        // would drift whenever the default muted changes.
        expect(css).toContain("--mc-chrome-ink: var(--mc-chrome-ink-override, color-mix(in srgb, #5b6b80 38%, var(--mc-text-anchor, #46586f)))");
        expect(css).not.toMatch(/--mc-chrome-ink:[^;]*--office-muted/);
        expect(css).not.toMatch(/--mc-chrome-ink:[^;]*var\(--theme-text-muted/);
        expect(css).not.toContain("--theme-text-muted: var(--office-muted)");
        const office = readFileSync(resolve(frontendSrc, "styles/partials/100-pet-store-mc.css"), "utf8");
        expect(office).not.toContain(":where(.muted, .secondary-text, [class*='muted']) { color: var(--office-muted) !important; }");
        expect(office).toContain(":where(.muted, [class*='muted']) { color: var(--theme-text-muted, var(--office-muted)); }");
        expect(office).toContain(":where(.secondary-text) { color: var(--theme-text-secondary, var(--office-muted)); }");
        expect(shell).not.toMatch(/\.stsm-row-title \{[^}]*office-muted/);
        expect(shell).toMatch(/\.stsm-row-title \{[^}]*color: var\(--theme-text-primary\)/);
        expect(shell).not.toMatch(/--theme-text-primary:\s*#26364a/);
        expect(shell).not.toMatch(/--theme-text-muted:\s*#8a9bb0/);
        const sidebarSurface = "#f0f6ff";
        for (const scheme of assistantLightSchemes) {
            const primary = relativeLuminance(scheme.cssVars.textPrimary);
            const secondary = relativeLuminance(scheme.cssVars.textSecondary);
            const muted = relativeLuminance(scheme.cssVars.textMuted);
            const quote = relativeLuminance(scheme.assistantTheme.quoteText);
            expect(primary, scheme.id).not.toBeNull();
            expect(secondary, scheme.id).not.toBeNull();
            expect(muted, scheme.id).not.toBeNull();
            expect(primary!, scheme.id).toBeLessThan(secondary!);
            expect(secondary!, scheme.id).toBeLessThan(muted!);
            expect(quote, scheme.id).not.toBeNull();
            expect(quote!, scheme.id).toBeGreaterThan(primary!);
            expect(quote!, scheme.id).toBeLessThan(muted!);
            expect(contrastRatio(scheme.cssVars.textPrimary, scheme.cssVars.pageBg), scheme.id).toBeGreaterThanOrEqual(4.5);
            expect(contrastRatio(scheme.cssVars.textSecondary, scheme.cssVars.pageBg), scheme.id).toBeGreaterThanOrEqual(4.5);
            expect(contrastRatio(scheme.cssVars.textMuted, scheme.cssVars.pageBg), scheme.id).toBeGreaterThanOrEqual(4.5);
            expect(contrastRatio(scheme.cssVars.textSecondary, sidebarSurface), scheme.id).toBeGreaterThanOrEqual(4.5);
            expect(contrastRatio(scheme.assistantTheme.text, scheme.assistantTheme.bg), scheme.id).toBeGreaterThanOrEqual(4.5);
            // Paper White (the default) deliberately goes near-black like its
            // reference; every light scheme still stops short of pure black.
            expect(primary!, scheme.id).toBeGreaterThan(relativeLuminance("#0f0f0f")!);
            if (scheme.id !== "paper") {
                expect(primary!, scheme.id).toBeGreaterThan(relativeLuminance("#17263c")!);
            }
            expect(scheme.assistantTheme.boldColor).toBe(scheme.assistantTheme.text);
            expect(scheme.assistantTheme.pathColor).toBe(scheme.cssVars.textSecondary);
            expect(scheme.assistantTheme.promptColor).toBe(scheme.cssVars.textSecondary);
            expect(scheme.assistantTheme.italicColor).toBe(scheme.cssVars.textSecondary);
        }
    });

    it("keeps CSS scheme tokens in sync with TypeScript palettes", () => {
        const css = readFileSync(resolve(frontendSrc, "styles/generated/themeSchemes.generated.css"), "utf8");
        for (const scheme of assistantLightSchemes) {
            const vars = parseSchemeBlock(css, scheme.id);
            for (const [key, cssName] of Object.entries(cssTokenMap)) {
                expect(vars[cssName], `${scheme.id} ${cssName}`).toBe(scheme.cssVars[key as keyof typeof scheme.cssVars]);
            }
        }
    });

    it("paints the first frame with the default Paper White page background", () => {
        const html = readFileSync(resolve(frontendSrc, "../index.html"), "utf8");
        expect(html).toContain("background-color: var(--theme-page-bg, #ffffff)");
        // The boot palette is generated at build time from the scheme modules
        // (single source of truth); index.html only carries a placeholder.
        expect(html).toContain("<!-- @maclaw-boot-theme -->");
        const script = renderBootThemeScript(buildBootThemePalette());
        for (const scheme of assistantLightSchemes) {
            expect(script.toLowerCase(), scheme.id).toContain(scheme.cssVars.pageBg);
        }
        expect(script).not.toContain("aurora' ? '#071018'");
    });
});

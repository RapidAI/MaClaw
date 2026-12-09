import { relativeLuminance } from "./aiAssistantPanelTheme";

export type Rgb = { r: number; g: number; b: number };

/**
 * The part of a panel theme the diagram style reads.
 *
 * The chat card hands over the whole assistant theme and the document
 * preview hands over its own surface tokens, so both paint the same picture
 * from the same code.
 */
export type MermaidThemeSource = {
    bg?: string;
    /** The surface the diagram is drawn on. */
    fieldBg: string;
    text: string;
    linkColor?: string;
    btnColor?: string;
    sendBtnBg?: string;
    /** An explicit accent, when the panel has one. */
    accentColor?: string;
    isDark?: boolean;
};

export const MERMAID_FONT = 'system-ui, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif';
export const MERMAID_STYLE_COLOR = /^#[0-9a-fA-F]{6}$/;

/** A blue seed for themes whose own accent is gray. Hue rotation of gray stays gray. */
const MERMAID_COLOR_SEED = "#3b82f6";

/**
 * Hue offsets that turn one accent into a small, harmonious colour system.
 *
 * The neighbours stay close to the accent so a diagram reads as one palette
 * instead of a rainbow, and the far hues only carry the warm notes. Every
 * entry keeps the same lightness and saturation, so the fills read as one
 * family and the rims read as one family too.
 */
const PALETTE_HUE_OFFSETS = [0, 26, -26, 120, -96, 174];

/** One node colourway: a soft tint that carries a gradient, a saturated rim
 *  in the same hue, and an ink that reads on both gradient stops. */
export type MermaidPaletteEntry = {
    fill: string;
    fillTo: string;
    rim: string;
    ink: string;
};

function parseHexColor(color: string): Rgb | null {
    const match = color.trim().match(/^#([\da-f]{3}|[\da-f]{6})$/i);
    if (!match) return null;
    const hex = match[1].length === 3 ? match[1].split("").map((channel) => channel + channel).join("") : match[1];
    return {
        r: Number.parseInt(hex.slice(0, 2), 16),
        g: Number.parseInt(hex.slice(2, 4), 16),
        b: Number.parseInt(hex.slice(4, 6), 16),
    };
}

function hexColor(rgb: Rgb): string {
    const channel = (value: number) => Math.round(Math.min(255, Math.max(0, value))).toString(16).padStart(2, "0");
    return `#${channel(rgb.r)}${channel(rgb.g)}${channel(rgb.b)}`;
}

function mixRgb(base: Rgb, accent: Rgb, accentShare: number): Rgb {
    const keep = 1 - accentShare;
    return {
        r: base.r * keep + accent.r * accentShare,
        g: base.g * keep + accent.g * accentShare,
        b: base.b * keep + accent.b * accentShare,
    };
}

function colorSpread(rgb: Rgb): number {
    return Math.max(rgb.r, rgb.g, rgb.b) - Math.min(rgb.r, rgb.g, rgb.b);
}

function rotateHue(rgb: Rgb, degrees: number): Rgb {
    const r = rgb.r / 255;
    const g = rgb.g / 255;
    const b = rgb.b / 255;
    const max = Math.max(r, g, b);
    const min = Math.min(r, g, b);
    const lightness = (max + min) / 2;
    const delta = max - min;
    if (delta === 0) return rgb;
    const saturation = lightness > 0.5 ? delta / (2 - max - min) : delta / (max + min);
    let hue = 0;
    if (max === r) hue = ((g - b) / delta) % 6;
    else if (max === g) hue = (b - r) / delta + 2;
    else hue = (r - g) / delta + 4;
    hue = ((hue * 60 + degrees) % 360 + 360) % 360;
    const chroma = (1 - Math.abs(2 * lightness - 1)) * saturation;
    const x = chroma * (1 - Math.abs((hue / 60) % 2 - 1));
    const match = lightness - chroma / 2;
    let red = 0;
    let green = 0;
    let blue = 0;
    if (hue < 60) { red = chroma; green = x; }
    else if (hue < 120) { red = x; green = chroma; }
    else if (hue < 180) { green = chroma; blue = x; }
    else if (hue < 240) { green = x; blue = chroma; }
    else if (hue < 300) { red = x; blue = chroma; }
    else { red = chroma; blue = x; }
    return { r: (red + match) * 255, g: (green + match) * 255, b: (blue + match) * 255 };
}

export function contrastRatio(foreground: string, background: string): number {
    const fg = relativeLuminance(foreground);
    const bg = relativeLuminance(background);
    if (fg == null || bg == null) return 1;
    const lighter = Math.max(fg, bg);
    const darker = Math.min(fg, bg);
    return (lighter + 0.05) / (darker + 0.05);
}

/** Bubble text is tuned for the chat surface. On a node or note fill it often
 *  falls under 4.5:1, so keep it only when it still clears that bar. */
function readableInk(fill: string, preferred: string): string {
    const background = relativeLuminance(fill);
    const foreground = relativeLuminance(preferred);
    if (background != null && foreground != null) {
        const lighter = Math.max(background, foreground);
        const darker = Math.min(background, foreground);
        if ((lighter + 0.05) / (darker + 0.05) >= 4.5) return preferred;
    }
    const darkInk = relativeLuminance("#111111") ?? 0;
    if (background == null) return "#111111";
    const onDark = (background + 0.05) / (darkInk + 0.05);
    const onLight = 1.05 / (background + 0.05);
    return onDark >= onLight ? "#111111" : "#ffffff";
}

/** Node strokes share the fill's hue, so the raw accent can disappear into it.
 *  Nudge toward black or white only until the stroke clears `minimum` on the fill. */
function strokeColor(accent: Rgb, fill: string, dark: boolean, minimum = 3): string {
    const toward: Rgb = dark ? { r: 255, g: 255, b: 255 } : { r: 0, g: 0, b: 0 };
    const accentHex = hexColor(accent);
    if (contrastRatio(accentHex, fill) >= minimum) return accentHex;
    let lo = 0;
    let hi = 1;
    let best = hexColor(toward);
    for (let step = 0; step < 14; step++) {
        const mid = (lo + hi) / 2;
        const candidate = hexColor(mixRgb(accent, toward, mid));
        if (contrastRatio(candidate, fill) >= minimum) {
            best = candidate;
            hi = mid;
        } else {
            lo = mid;
        }
    }
    return best;
}

/** Arrows cross the page and the group fill. A line in the node hue merges
 *  with the box border, so this is a gray of the page that still clears 4.5:1
 *  on every surface it crosses. */
function neutralLine(surfaces: string[], dark: boolean): string {
    const toward: Rgb = dark ? { r: 255, g: 255, b: 255 } : { r: 0, g: 0, b: 0 };
    const anchor = parseHexColor(surfaces[0]) ?? (dark ? { r: 20, g: 20, b: 20 } : { r: 255, g: 255, b: 255 });
    const clears = (candidate: string) => surfaces.every((surface) => contrastRatio(candidate, surface) >= 4.5);
    let lo = 0;
    let hi = 1;
    let best = hexColor(toward);
    for (let step = 0; step < 14; step++) {
        const mid = (lo + hi) / 2;
        const candidate = hexColor(mixRgb(anchor, toward, mid));
        if (clears(candidate)) {
            best = candidate;
            hi = mid;
        } else {
            lo = mid;
        }
    }
    return best;
}

/** The quietest neutral that still clears `minimum` against the bubble. */
function visibleOn(surface: string, dark: boolean, minimum: number): string {
    const parsed = parseHexColor(surface);
    const base = parsed ?? (dark ? { r: 15, g: 23, b: 42 } : { r: 255, g: 255, b: 255 });
    const field = parsed ? surface : hexColor(base);
    const toward: Rgb = dark ? { r: 255, g: 255, b: 255 } : { r: 0, g: 0, b: 0 };
    let lo = 0;
    let hi = 1;
    let best = hexColor(toward);
    for (let step = 0; step < 14; step++) {
        const mid = (lo + hi) / 2;
        const candidate = hexColor(mixRgb(base, toward, mid));
        if (contrastRatio(candidate, field) >= minimum) {
            best = candidate;
            hi = mid;
        } else {
            lo = mid;
        }
    }
    return best;
}

/** Pull a hue-shifted fill toward the page only until the node ink still reads. */
function holdInk(fill: Rgb, ink: string, paper: Rgb): string {
    const plain = hexColor(fill);
    if (contrastRatio(ink, plain) >= 4.5) return plain;
    let lo = 0;
    let hi = 1;
    let best = hexColor(paper);
    for (let step = 0; step < 14; step++) {
        const mid = (lo + hi) / 2;
        const candidate = hexColor(mixRgb(fill, paper, mid));
        if (contrastRatio(ink, candidate) >= 4.5) {
            best = candidate;
            hi = mid;
        } else {
            lo = mid;
        }
    }
    return best;
}

/** A hue can land where neither black nor white quite reaches 4.5:1.
 *  Nudge that fill toward the ink's opposite until the chosen ink clears. */
function liftContrast(fill: Rgb, ink: string): string {
    const plain = hexColor(fill);
    if (contrastRatio(ink, plain) >= 4.5) return plain;
    const toward: Rgb = (relativeLuminance(ink) ?? 0) > 0.5 ? { r: 0, g: 0, b: 0 } : { r: 255, g: 255, b: 255 };
    let lo = 0;
    let hi = 1;
    let best = hexColor(toward);
    for (let step = 0; step < 14; step++) {
        const mid = (lo + hi) / 2;
        const candidate = hexColor(mixRgb(fill, toward, mid));
        if (contrastRatio(ink, candidate) >= 4.5) {
            best = candidate;
            hi = mid;
        } else {
            lo = mid;
        }
    }
    return best;
}

/** The accent of the panel the diagram lives in. */
export function mermaidAccent(theme: MermaidThemeSource): Rgb {
    for (const candidate of [theme.accentColor, theme.linkColor, theme.btnColor, theme.sendBtnBg]) {
        const rgb = parseHexColor(candidate ?? "");
        if (rgb && colorSpread(rgb) >= 28) return rgb;
    }
    return parseHexColor(MERMAID_COLOR_SEED) as Rgb;
}

/** The accent of the panel, as the hex the palette seeds from. Panels that
 *  only carry part of the theme resolve it once and hand it over, so the
 *  document preview and the chat card paint from the same hue. */
export function mermaidAccentHex(theme: MermaidThemeSource): string {
    return hexColor(mermaidAccent(theme));
}

export function mermaidIsDark(theme: MermaidThemeSource): boolean {
    if (typeof theme.isDark === "boolean") return theme.isDark;
    const bg = parseHexColor(theme.fieldBg) || parseHexColor(theme.bg ?? "");
    if (!bg) return false;
    return (0.2126 * bg.r + 0.7152 * bg.g + 0.0722 * bg.b) / 255 < 0.45;
}

/**
 * The colour system every diagram shares.
 *
 * The accent of the surrounding panel seeds the hues, so the diagram follows
 * the app accent and the light/dark mode without a second source of truth.
 * Each entry is a soft tint (the gradient start), a slightly deeper tint of
 * the neighbouring hue (the gradient end), a saturated rim in the same hue,
 * and the ink that reads on both stops.
 */
export function mermaidDiagramPalette(theme: MermaidThemeSource): MermaidPaletteEntry[] {
    return mermaidPaletteFrom(mermaidAccent(theme), mermaidIsDark(theme), theme.text);
}

/** The colourways of one accent. The panel resolves the accent once and
 *  hands it over, so the chat card and the document preview paint the same
 *  hues from the same numbers. */
function mermaidPaletteFrom(accent: Rgb, dark: boolean, text: string): MermaidPaletteEntry[] {
    const paper = dark ? { r: 15, g: 23, b: 42 } : { r: 255, g: 255, b: 255 };
    return PALETTE_HUE_OFFSETS.map((offset) => {
        const hue = rotateHue(accent, offset);
        const neighbour = rotateHue(hue, dark ? 16 : 22);
        // A dark surface takes less tint than a light one: the same share
        // reads as a neon block once the paper is already dark.
        const fill = mixRgb(paper, hue, dark ? 0.16 : 0.15);
        const fillTo = mixRgb(paper, neighbour, 0.26);
        const rim = mixRgb(paper, hue, dark ? 0.78 : 0.8);
        return {
            fill: hexColor(fill),
            fillTo: hexColor(fillTo),
            rim: hexColor(rim),
            ink: readableInk(hexColor(fillTo), text),
        };
    });
}

/** A neutral that still clears 4.5:1 everywhere, pulled toward the accent so
 *  the connectors belong to the diagram and not to the greyscale page. */
function accentLine(surfaces: string[], accent: Rgb, dark: boolean): string {
    const neutral = neutralLine(surfaces, dark);
    const base = parseHexColor(neutral);
    if (!base) return neutral;
    const tinted = hexColor(mixRgb(base, accent, 0.22));
    return surfaces.every((surface) => contrastRatio(tinted, surface) >= 4.5) ? tinted : neutral;
}

/** The colour tokens one diagram needs, computed once. */
type DiagramTokens = {
    dark: boolean;
    accent: Rgb;
    /** The surface the diagram is drawn on, as a colour Mermaid can use. */
    surface: string;
    ink: string;
    chip: string;
    line: string;
    variables: Record<string, string | boolean>;
};

/** The tokens plus the per-node colourways. */
type DiagramStyle = DiagramTokens & { palette: MermaidPaletteEntry[] };

/**
 * The colour system of one panel theme.
 *
 * The accent of the surrounding panel seeds every colour, so the diagram
 * follows the app accent and the light/dark mode from a single source. The
 * per-node colourways live in mermaidDiagramPalette and are painted by
 * reinforceMermaidSvg; the variables here are the fallbacks for the shapes
 * that are drawn outside a .nodes group.
 */
function buildDiagramTokens(theme: MermaidThemeSource): DiagramTokens {
    const dark = mermaidIsDark(theme);
    const accent = mermaidAccent(theme);
    const paper = dark ? { r: 15, g: 23, b: 42 } : { r: 255, g: 255, b: 255 };
    // A panel can hand over a surface that is not a plain colour. The diagram
    // still needs one to sit on, so the first usable colour wins; without one
    // the page the diagram tints are mixed from is the honest stand-in.
    const surface = [theme.fieldBg, theme.bg]
        .find((color): color is string => !!color && MERMAID_STYLE_COLOR.test(color)) ?? hexColor(paper);

    const primary = hexColor(mixRgb(paper, accent, dark ? 0.3 : 0.15));
    // Everything the diagram writes on the page — edge labels on their chip,
    // sequence messages, group titles, class text — takes the page ink. It
    // used to be chosen against the bright gantt bar: on most dark schemes
    // the accent is pale enough that the bar takes black ink, and reusing
    // that here painted black edge labels on the night-blue chip.
    const ink = readableInk(surface, theme.text);
    // The edge chip is the second surface the page ink has to hold on.
    const chip = holdInk(mixRgb(paper, rotateHue(accent, -26), dark ? 0.26 : 0.16), ink, paper);
    // A group box is a quiet surface, not another node.
    const cluster = holdInk(mixRgb(paper, accent, dark ? 0.14 : 0.06), ink, paper);
    const border = strokeColor(accent, primary, dark);
    const line = accentLine([surface, cluster, primary], accent, dark);
    const noteAccent: Rgb = { r: 234, g: 179, b: 8 };
    const note = hexColor(mixRgb(paper, noteAccent, dark ? 0.34 : 0.3));
    // Gantt bars share one text color across the active, done, and critical
    // states, so the bars have to agree on an ink. The done bar is the
    // quietest of them and sets the bar ink; the brighter active bar is then
    // held until that ink reads on it.
    const activeFill = mixRgb(paper, accent, dark ? 0.72 : 0.62);
    const doneFill = mixRgb(paper, accent, dark ? 0.34 : 0.28);
    const critAccent: Rgb = { r: 220, g: 38, b: 38 };
    const barInk = readableInk(hexColor(doneFill), theme.text);
    const active = liftContrast(activeFill, barInk);
    const done = liftContrast(doneFill, barInk);
    const crit = liftContrast(mixRgb(paper, critAccent, dark ? 0.62 : 0.5), barInk);
    const grid = visibleOn(surface, dark, 3);
    const themeVariables: Record<string, string | boolean> = {
        darkMode: dark,
        background: surface,
        primaryColor: primary,
        secondaryColor: chip,
        tertiaryColor: cluster,
        // The HTML label plate is this field. Left unset, a dark chat
        // darkens it by 30% after the contrast check.
        edgeLabelBackground: chip,
        secondaryBorderColor: strokeColor(accent, chip, dark),
        tertiaryBorderColor: strokeColor(accent, cluster, dark),
        fontFamily: MERMAID_FONT,
        fontSize: "14px",
        primaryTextColor: ink,
        classText: ink,
        primaryBorderColor: border,
        textColor: theme.text,
        titleColor: ink,
        lineColor: line,
        arrowheadColor: line,
        // Architecture edges and group boxes default to gray and black.
        // Black dashes disappear on a dark bubble.
        archEdgeColor: line,
        archEdgeArrowColor: line,
        archGroupBorderColor: line,
        // Sequence messages read signalColor, which otherwise copies textColor
        // and stays the bubble gray while flowchart arrows follow lineColor.
        signalColor: line,
        // The message text sits on the page, not on a node fill, so it takes
        // the page ink. Without this it copies the connector gray and
        // disappears on a dark bubble.
        signalTextColor: ink,
        sequenceNumberColor: readableInk(line, theme.text),
        noteBkgColor: note,
        noteTextColor: readableInk(note, theme.text),
        noteBorderColor: strokeColor(noteAccent, note, dark),
        // State transition labels otherwise copy textColor and sit on the
        // hue-shifted chip. Alternate composite regions otherwise stay #efefef.
        transitionLabelColor: ink,
        altBackground: surface,
        // Slice labels use one ink on every wedge. Later wedges are held
        // to that ink; the default stroke is black and vanishes on a dark wedge.
        pieSectionTextColor: ink,
        pieStrokeColor: line,
        pieOuterStrokeColor: line,
        pieOpacity: "1",
        // Text inside a default task bar sits on primaryColor; active and
        // done bars share the bar ink; text outside a bar sits on the page.
        // Clickable text can land in any of those slots, so it takes the bar
        // ink — the one ink held to read on the bars and on the page.
        taskTextColor: ink,
        taskTextOutsideColor: ink,
        taskTextDarkColor: barInk,
        taskTextClickableColor: barInk,
        activeTaskBkgColor: active,
        activeTaskBorderColor: strokeColor(accent, active, dark),
        doneTaskBkgColor: done,
        doneTaskBorderColor: strokeColor(accent, done, dark),
        critBkgColor: crit,
        critBorderColor: strokeColor(critAccent, crit, dark),
        excludeBkgColor: hexColor(mixRgb(paper, accent, dark ? 0.16 : 0.1)),
        gridColor: grid,
        vertLineColor: line,
        // A group box is a tinted panel with a rim of its own, not another
        // node colourway.
        clusterBkg: cluster,
        clusterBorder: strokeColor(accent, cluster, dark),
        // An ER entity is a table. Mermaid derives its row bands from the
        // node colour by forcing the lightness to 100%, which turns a soft
        // accent tint into a saturated cyan. The rows take their own tints.
        rowOdd: hexColor(mixRgb(paper, accent, dark ? 0.38 : 0.22)),
        rowEven: hexColor(mixRgb(paper, accent, dark ? 0.24 : 0.12)),
        // Sequence actors read the node fill and rim so a sequence diagram
        // looks like the flowchart next to it.
        actorBkg: primary,
        actorBorder: border,
        actorTextColor: ink,
        actorLineColor: line,
        labelBoxBkgColor: chip,
        labelBoxBorderColor: strokeColor(accent, chip, dark),
        labelTextColor: ink,
        loopTextColor: ink,
        activationBkgColor: hexColor(mixRgb(paper, accent, dark ? 0.3 : 0.12)),
        activationBorderColor: border,
        nodeBorder: border,
        boxBkgColor: cluster,
        boxBorderColor: border,
        boxTextColor: ink,
    };
    // Mindmap sections use cScale. Mermaid then darkens that scale by 75% in
    // dark mode, which turns an already-dark fill black. These overrides are
    // copied again after that pass. Hue shifts change luminance, so each
    // section gets its own label color.
    for (let i = 0; i < 12; i++) {
        const rotated = mixRgb(paper, rotateHue(accent, i * 30), dark ? 0.4 : 0.22);
        const label = readableInk(hexColor(rotated), ink);
        const fill = liftContrast(rotated, label);
        themeVariables[`cScale${i}`] = fill;
        themeVariables[`cScaleLabel${i}`] = label;
        // One label color is painted on every pie wedge.
        themeVariables[`pie${i + 1}`] = holdInk(rotated, ink, paper);
        if (i < 8) {
            themeVariables[`git${i}`] = fill;
            themeVariables[`gitBranchLabel${i}`] = themeVariables[`cScaleLabel${i}`];
            // Journey task labels are white, and a section title shares the
            // bar class, so the stylesheet paints that title with the bar fill.
            // Hold every bar until the one node ink still reads on it.
            themeVariables[`fillType${i}`] = holdInk(rotated, ink, paper);
        }
    }
    return {
        dark,
        accent,
        surface,
        ink,
        chip,
        line,
        variables: themeVariables,
    };
}

/** The tokens and the node colourways in one pass, so the two can never
 *  disagree about the accent they were derived from. */
function buildDiagramStyle(theme: MermaidThemeSource): DiagramStyle {
    const tokens = buildDiagramTokens(theme);
    return { ...tokens, palette: mermaidPaletteFrom(tokens.accent, tokens.dark, theme.text) };
}

/**
 * The Mermaid configuration for one panel theme.
 */
export function getMermaidTheme(theme: MermaidThemeSource) {
    return {
        startOnLoad: false,
        theme: "base" as const,
        // Chat responses are untrusted model output. Strict mode asks Mermaid to
        // sanitise diagram labels and disables executable click handlers.
        securityLevel: "strict" as const,
        // WebView2 reports MathML support, so Mermaid would emit bare MathML.
        // Inside a label's foreignObject that MathML does not take KaTeX's
        // layout. HTML output uses the KaTeX stylesheet already on the page.
        legacyMathML: true,
        forceLegacyMathML: true,
        suppressErrorRendering: true,
        fontFamily: MERMAID_FONT,
        themeVariables: buildDiagramTokens(theme).variables,
    };
}

function nodeRim(nodeStroke: number): number {
    if (!Number.isFinite(nodeStroke) || !(nodeStroke > 0) || nodeStroke > 1) return 1;
    return nodeStroke;
}

function mermaidKatexInkCss(scope: string, ink: string): string {
    // Mermaid paints every .node path, including KaTeX glyph strokes, and then
    // forces those strokes black at 1px. The formula follows the node ink.
    return `${scope} .katex{color:inherit}${scope} .node .katex path{fill:${ink};stroke:${ink};stroke-width:0.04em}`;
}

/** Same KaTeX ink override for a diagram that does not go through reinforceMermaidSvg. */
export function paintMermaidKatexInk(svg: string, ink: string): string {
    if (!MERMAID_STYLE_COLOR.test(ink)) return svg;
    const id = svg.match(/<svg\b[^>]*\sid="([^"]+)"/)?.[1];
    const close = svg.lastIndexOf("</svg>");
    if (!id || close < 0 || !/^[A-Za-z_][\w-]*$/.test(id)) return svg;
    const css = mermaidKatexInkCss(`#${id}`, ink);
    return `${svg.slice(0, close)}<style>${css}</style>${svg.slice(close)}`;
}

/** Mermaid prefixes every diagram rule with the svg id. One id beats any
 *  number of classes on the page, so the overrides have to live in the svg. */
export function reinforceMermaidSvg(svg: string, theme: MermaidThemeSource, nodeStroke = 1): string {
    const id = svg.match(/<svg\b[^>]*\sid="([^"]+)"/)?.[1];
    const close = svg.lastIndexOf("</svg>");
    if (!id || close < 0 || !/^[A-Za-z_][\w-]*$/.test(id)) return svg;
    // One pass over the theme. The colour tokens and the node colourways
    // are one picture, and they have to agree about the accent they came from.
    const style = buildDiagramStyle(theme);
    const variables = style.variables;
    const ink = style.ink;
    const chip = style.chip;
    const line = style.line;
    const paper = style.surface;
    // A surface the theme cannot name as a colour leaves the diagram without
    // a paper to sit on, so the picture is left to Mermaid alone.
    if (![ink, chip, line, theme.fieldBg].every((color) => MERMAID_STYLE_COLOR.test(color))) return svg;
    const scope = `#${id}`;
    const palette = style.palette;
    const dark = style.dark;
    const defs: string[] = [];
    const rules: string[] = [];

    // Every ordinary node takes the next colourway of the palette. The custom
    // properties ride on the node group, so one pair of rules paints the
    // shape and its label whichever shape Mermaid drew.
    palette.forEach((entry, index) => {
        defs.push(`<linearGradient id="${id}-grad${index}" x1="0%" y1="0%" x2="100%" y2="0%"><stop offset="0%" stop-color="${entry.fill}"/><stop offset="100%" stop-color="${entry.fillTo}"/></linearGradient>`);
        rules.push(`${scope} .nodes > g:nth-child(${palette.length}n+${index + 1}){--mermaid-fill:url(#${id}-grad${index});--mermaid-rim:${entry.rim};--mermaid-ink:${entry.ink}}`);
    });
    // A soft drop shadow lifts the nodes off the page without the heavy rim
    // that reads as an old drawing tool.
    defs.push(`<filter id="${id}-shadow" x="-30%" y="-30%" width="160%" height="160%"><feDropShadow dx="0" dy="1" stdDeviation="1.5" flood-color="${dark ? "#000814" : "#0f2338"}" flood-opacity="${dark ? "0.5" : "0.16"}"/></filter>`);

    // A node is drawn either as one shape that carries the class itself
    // (rect, polygon, circle, path) or as a group that keeps the fill and
    // the rim on two separate paths. Both have to end up with the same paint,
    // so the group is the one that is addressed here.
    const nodeGroup = `${scope} .nodes > g`;
    const nodeShape = `${nodeGroup} > .label-container`;
    const nodeFill = `var(--mermaid-fill,${variables.primaryColor})`;
    const nodeRimPaint = `var(--mermaid-rim,${variables.primaryBorderColor})`;
    rules.push(`${nodeShape}{fill:${nodeFill};stroke:${nodeRimPaint}}`);
    // The fill path carries no rim and the rim path carries no fill. Painting
    // both on both paths doubles the rim and lets the fill show through it.
    rules.push(`${nodeShape} > path[stroke="none"]{fill:${nodeFill};stroke:none}`);
    rules.push(`${nodeShape} > path[fill="none"]{fill:none;stroke:${nodeRimPaint}}`);
    // One shadow for the node. A shadow per path doubles it.
    rules.push(`${nodeShape}{filter:url(#${id}-shadow)}`);
    // A square node and a rounded one are both rectangles in Mermaid's
    // output. One radius keeps a diagram from mixing corners. Only a rect
    // takes it: rx on an ellipse is its radius, and that would collapse it.
    rules.push(`${nodeShape} > rect,${nodeShape}:is(rect){rx:10px;ry:10px}`);
    // An ER entity is a table of paths rather than a node shape. It takes the
    // same shadow to sit on the page like the nodes next to it.
    rules.push(`${nodeGroup} > g.outer-path{filter:url(#${id}-shadow)}`);
    rules.push(`${nodeGroup} .nodeLabel,${nodeGroup} .label text,${nodeGroup} .label span,${nodeGroup} .label p{color:var(--mermaid-ink,${ink});fill:var(--mermaid-ink,${ink})}`);
    rules.push(`${scope} .statediagram .edgeLabel{color:${ink}}`);
    rules.push(`${scope} .stateGroup .alt-composit{fill:${paper}}`);
    rules.push(`${scope} [class*="section-edge-"]{stroke:${line}}`);
    rules.push(`${scope} .edgeLabel .label rect,${scope} .edgeLabel .labelBkg,${scope} .labelBkg>.edgeLabel{opacity:1;background-color:${chip};fill:${chip};color:${ink}}`);
    rules.push(`${scope} .arrowMarkerPath:not([fill]){fill:${line}}`);
    rules.push(`${scope} .arrowMarkerPath:not([stroke]){stroke:${line}}`);
    rules.push(`${scope} text.journey-section,${scope} [class*="task-type-"]~text.task{fill:${ink}}`);
    // Mindmap depth connectors are 17px, 14px, 11px. Section lines are 3px.
    // Only those. A blanket .edge rule would also thin architecture and timeline.
    rules.push(`${scope} [class*="edge-depth-"],${scope} .mindmap-node line{stroke-width:1.25px}`);
    rules.push(`${scope} .edgePath .path{stroke-width:1.5px}`);
    // Node rims use the column's pixel in drawing units. Connector lines
    // stay at one unit so they keep the same scale as their arrowheads.
    rules.push(`${scope} .node rect,${scope} .node circle,${scope} .node ellipse,${scope} .node polygon,${scope} .node path,${scope} .stateGroup rect,${scope} .entityBox,${scope} .transition{stroke-width:${nodeRim(nodeStroke)}px}`);
    // A group box is a tinted panel with a rim of its own.
    rules.push(`${scope} .cluster rect{fill:${variables.clusterBkg};stroke:${variables.clusterBorder};stroke-width:1.25px;rx:12px;ry:12px}`);
    // Sequence actors are drawn as flat rectangles with a hardcoded fill, so
    // they take the accent colourway here and read like the nodes next door.
    rules.push(`${scope} rect.actor{fill:url(#${id}-grad0);stroke:${palette[0].rim};rx:10px;ry:10px;filter:url(#${id}-shadow)}`);
    // Mermaid hardcodes the sequence number in black, which vanishes on a
    // dark bubble.
    rules.push(`${scope} .sequenceNumber{fill:${ink}}`);
    // The state diagram opens with a gray dot and closes with an accent
    // disc. The dot takes the colourway of its node so both ends match.
    rules.push(`${nodeGroup} > circle.state-start{fill:var(--mermaid-rim,${variables.primaryBorderColor});stroke:var(--mermaid-rim,${variables.primaryBorderColor})}`);
    rules.push(`${scope} .cluster .cluster-label,${scope} .cluster .nodeLabel{color:${ink};fill:${ink}}`);
    // The gantt axis is hardcoded black, which vanishes on a dark bubble.
    rules.push(`${scope} .tick text{fill:${ink}}`);
    // A diagram title follows the panel ink rather than the body text, so it
    // stays readable on the surface the diagram is drawn on.
    rules.push(`${scope} .flowchartTitleText,${scope} .statediagramTitleText,${scope} .classTitleText{fill:${ink}}`);
    rules.push(mermaidKatexInkCss(scope, ink));
    const css = rules.join("");
    const defsMarkup = `<defs>${defs.join("")}</defs>`;
    return `${svg.slice(0, close)}${defsMarkup}<style>${css}</style>${svg.slice(close)}`;
}

import React from "react";
import { paperLightScheme } from "./assistantLightSchemes";
import { onyxDarkScheme } from "./assistantDarkSchemes";
import { Z } from "../ui/zIndex";

/* Theme definitions */

export interface Theme {
    bg: string;
    titleBarBg: string;
    titleBarBorder: string;
    titleText: string;
    text: string;
    textMuted: string;
    inputBarBg: string;
    inputBarBorder: string;
    inputText: string;
    codeBg: string;
    codeText: string;
    codeBlockBg: string;
    codeBlockBorder: string;
    codeBlockLang: string;
    borderLeft: string;
    responseBorderLeft: string;
    headingColor: string;
    linkColor: string;
    pathColor: string;
    promptColor: string;
    userColor: string;
    divider: string;
    fieldBg: string;
    fieldBorder: string;
    fieldLabel: string;
    errorText: string;
    errorBg: string;
    errorBorder: string;
    emptyHint: string;
    boldColor: string;
    italicColor: string;
    bulletColor: string;
    quoteBorder: string;
    quoteText: string;
    btnColor: string;
    btnBorder: string;
    actionBtnColor: string;
    closeBtnColor: string;
    sendBtnColor: string;
    sendBtnBorder: string;
    /** Send button background color — use this for button backgrounds, not sendBtnColor.
     *  sendBtnColor is the button text/foreground color. */
    sendBtnBg: string;
    /** Optional flag indicating dark mode — used by sub-components to adapt contrast. */
    isDark?: boolean;
}

// Default light runtime fallback, derived from the Paper White scheme (the
// default light scheme) so the fallback follows the shipped default.
export const lightTheme: Theme = paperLightScheme.assistantTheme;
export const overlayTheme: Theme = paperLightScheme.assistantTheme;


/**
 * Dark runtime fallback. Derived from the Onyx scheme (single source of
 * truth) instead of a hand-written duplicate — the alignment test in
 * assistantDarkSchemes.test.ts fails if these ever drift apart again.
 */
export const darkTheme: Theme = onyxDarkScheme.assistantTheme;

export const AI_THEME_MODE_STORAGE_KEY = "ai_assistant_theme_mode";
export const AI_THEME_MODE_LEGACY_STORAGE_KEY = "maclaw.ai.themeMode";
/* Style constants */

/**
 * Fixed layer fill safe under `.app-scale-layer` (transform: scale).
 * Use inset:0 only — never 100vw/100vh (vw/vh ignore the scaled containing
 * block and clip bottom/right chrome when --ui-scale > 1).
 */
const fixedContainingBlockFill: React.CSSProperties = {
    position: "fixed",
    inset: 0,
    display: "flex",
    flexDirection: "column",
    minHeight: 0,
    minWidth: 0,
    boxSizing: "border-box",
    textAlign: "left",
};

export const overlayStyle: React.CSSProperties = {
    ...fixedContainingBlockFill,
    zIndex: Z.stickyToast,
    background: overlayTheme.bg,
    boxShadow: "0 8px 28px -6px rgba(30, 58, 95, 0.18)",
};

/** Full-bleed AI panel when the inline assistant is maximized. */
export const maximizedInlineStyle: React.CSSProperties = {
    ...fixedContainingBlockFill,
    zIndex: 12000,
    boxShadow: "0 8px 28px -6px rgba(30, 58, 95, 0.18)",
    overflow: "hidden",
};

export const dotBase: React.CSSProperties = {
    width: 10,
    height: 10,
    borderRadius: "50%",
    display: "inline-block",
    cursor: "pointer",
};

/**
 * One height for every control on the composer toolbar row: icon buttons, the
 * permission-mode chip, the working-directory chip and the model chip. CSS
 * keeps the same number in --mc-composer-control-height.
 */
export const COMPOSER_CONTROL_HEIGHT_PX = 28;

export const baseInputBtnStyle: React.CSSProperties = {
    background: "transparent",
    border: "1px solid",
    borderRadius: "10px",
    padding: 0,
    fontSize: "13px",
    fontFamily: "'Segoe UI Symbol', 'Segoe UI', sans-serif",
    cursor: "pointer",
    lineHeight: 1,
    minHeight: `${COMPOSER_CONTROL_HEIGHT_PX}px`,
    minWidth: "30px",
    width: "30px",
    height: `${COMPOSER_CONTROL_HEIGHT_PX}px`,
    flexShrink: 0,
    display: "inline-flex",
    alignItems: "center",
    justifyContent: "center",
    transition: "transform 120ms ease, box-shadow 120ms ease, background 120ms ease, border-color 120ms ease, opacity 120ms ease",
};

export type AssistantInputIconName =
    | "paperclip"
    | "mic"
    | "cornerDownLeft"
    | "stop"
    | "edit"
    | "trash"
    | "eraser"
    | "plus"
    | "target"
    | "search"
    | "repeat"
    | "brain"
    | "compress"
    | "helpCircle"
    | "messagePlus"
    | "layers"
    | "monitor"
    | "shieldCheck"
    | "alertTriangle"
    | "alertCircle"
    | "terminal"
    | "globe"
    | "folder"
    | "play"
    | "pause";

export function AssistantInputIcon({ name, size = 17 }: { name: AssistantInputIconName; size?: number }) {
    const common = {
        fill: "none",
        stroke: "currentColor",
        strokeWidth: 2,
        strokeLinecap: "round" as const,
        strokeLinejoin: "round" as const,
    };
    return (
        <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false" className="aapt-icon">
            {name === "paperclip" && (
                <path {...common} d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 1 1-2.83-2.83l8.49-8.48" />
            )}
            {name === "mic" && (
                <>
                    <path {...common} d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z" />
                    <path {...common} d="M19 10v2a7 7 0 0 1-14 0v-2" />
                    <path {...common} d="M12 19v3" />
                </>
            )}
            {name === "cornerDownLeft" && (
                <path {...common} d="M9 10 4 15l5 5M20 4v7a4 4 0 0 1-4 4H4" />
            )}
            {name === "stop" && (
                <rect {...common} x="7" y="7" width="10" height="10" rx="1.8" />
            )}
            {name === "edit" && (
                <>
                    <path {...common} d="M12 20h9" />
                    <path {...common} d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4 12.5-12.5Z" />
                </>
            )}
            {name === "trash" && (
                <>
                    <path {...common} d="M3 6h18" />
                    <path {...common} d="M8 6V4h8v2" />
                    <path {...common} d="M6 6l1 14h10l1-14" />
                    <path {...common} d="M10 11v5" />
                    <path {...common} d="M14 11v5" />
                </>
            )}
            {name === "eraser" && (
                <>
                    <path {...common} d="m7 21-4-4L14.5 5.5a2.8 2.8 0 0 1 4 4L7 21Z" />
                    <path {...common} d="m11 8 5 5" />
                    <path {...common} d="M7 21h10" />
                </>
            )}
            {name === "plus" && (
                <>
                    <path {...common} d="M12 5v14" />
                    <path {...common} d="M5 12h14" />
                </>
            )}
            {/* 目标 /goal — 箭靶 */}
            {name === "target" && (
                <>
                    <circle {...common} cx="12" cy="12" r="9" />
                    <circle {...common} cx="12" cy="12" r="5" />
                    <circle {...common} cx="12" cy="12" r="1.5" fill="currentColor" stroke="none" />
                </>
            )}
            {/* 旁路查询 /btw — 放大镜（侧问/检索） */}
            {name === "search" && (
                <>
                    <circle {...common} cx="11" cy="11" r="7" />
                    <path {...common} d="m20 20-3.5-3.5" />
                </>
            )}
            {/* 验证循环 /loop — 循环箭头 */}
            {name === "repeat" && (
                <>
                    <path {...common} d="m17 2 4 4-4 4" />
                    <path {...common} d="M3 11v-1a4 4 0 0 1 4-4h14" />
                    <path {...common} d="m7 22-4-4 4-4" />
                    <path {...common} d="M21 13v1a4 4 0 0 1-4 4H3" />
                </>
            )}
            {/* 记忆状态 /memory — 简化大脑轮廓（stroke 友好） */}
            {name === "brain" && (
                <>
                    <path {...common} d="M9.5 2a2.5 2.5 0 0 1 2.45 2H12a2.5 2.5 0 0 1 2.45-2 2.5 2.5 0 0 1 2.5 2.5c0 .4-.1.78-.27 1.12A3.5 3.5 0 0 1 19 9a3.5 3.5 0 0 1-1.4 2.75A3 3 0 0 1 17 17H7a3 3 0 0 1-.6-5.25A3.5 3.5 0 0 1 5 9a3.5 3.5 0 0 1 2.32-3.38A2.5 2.5 0 0 1 7 4.5 2.5 2.5 0 0 1 9.5 2Z" />
                    <path {...common} d="M12 5v12" />
                    <path {...common} d="M9 9.5h.01" />
                    <path {...common} d="M15 9.5h.01" />
                    <path {...common} d="M9 13h.01" />
                    <path {...common} d="M15 13h.01" />
                </>
            )}
            {/* 压缩历史 /compress — 双向收拢箭头 */}
            {name === "compress" && (
                <>
                    <path {...common} d="m7 7 5 5 5-5" />
                    <path {...common} d="m7 17 5-5 5 5" />
                    <path {...common} d="M4 12h16" />
                </>
            )}
            {/* 帮助 /help — 问号圆 */}
            {name === "helpCircle" && (
                <>
                    <circle {...common} cx="12" cy="12" r="9" />
                    <path {...common} d="M9.1 9a3 3 0 0 1 5.8 1c0 2-3 2-3 4" />
                    <circle {...common} cx="12" cy="17" r="0.8" fill="currentColor" stroke="none" />
                </>
            )}
            {/* 开始新对话 — 消息气泡 + */}
            {name === "messagePlus" && (
                <>
                    <path {...common} d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
                    <path {...common} d="M12 7v6" />
                    <path {...common} d="M9 10h6" />
                </>
            )}
            {/* 多模型会诊 /moa — 层叠（多视角合成） */}
            {name === "layers" && (
                <>
                    <path {...common} d="M12 2 2 7l10 5 10-5-10-5Z" />
                    <path {...common} d="m2 12 10 5 10-5" />
                    <path {...common} d="m2 17 10 5 10-5" />
                </>
            )}
            {name === "monitor" && (
                <>
                    <rect {...common} x="3" y="4" width="18" height="13" rx="2" />
                    <path {...common} d="M8 21h8" />
                    <path {...common} d="M12 17v4" />
                </>
            )}
            {name === "shieldCheck" && (
                <>
                    <path {...common} d="M12 3 20 6v5c0 5-3.4 8.6-8 10-4.6-1.4-8-5-8-10V6l8-3Z" />
                    <path {...common} d="m8.5 12 2.2 2.2 4.8-4.8" />
                </>
            )}
            {name === "alertTriangle" && (
                <>
                    <path {...common} d="m12 3 9 17H3L12 3Z" />
                    <path {...common} d="M12 9v4" />
                    <path {...common} d="M12 17h.01" />
                </>
            )}
            {name === "alertCircle" && (
                <>
                    <circle {...common} cx="12" cy="12" r="9" />
                    <path {...common} d="M12 8v4" />
                    <path {...common} d="M12 16h.01" />
                </>
            )}
            {name === "terminal" && (
                <>
                    <rect {...common} x="3" y="4" width="18" height="16" rx="2" />
                    <path {...common} d="m7 9 3 3-3 3" />
                    <path {...common} d="M13 15h4" />
                </>
            )}
            {name === "globe" && (
                <>
                    <circle {...common} cx="12" cy="12" r="9" />
                    <path {...common} d="M3 12h18" />
                    <path {...common} d="M12 3a15 15 0 0 1 4 9 15 15 0 0 1-4 9 15 15 0 0 1-4-9 15 15 0 0 1 4-9Z" />
                </>
            )}
            {name === "folder" && (
                <>
                    <path {...common} d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
                </>
            )}
            {/* 立即运行 — 实心三角（fill 提高辨识度） */}
            {name === "play" && (
                <path d="M8 5.5v13a1 1 0 0 0 1.53.85l10.2-6.5a1 1 0 0 0 0-1.7L9.53 4.65A1 1 0 0 0 8 5.5Z" fill="currentColor" stroke="none" />
            )}
            {/* 暂停 — 双竖条 */}
            {name === "pause" && (
                <>
                    <rect {...common} x="7" y="5" width="3.4" height="14" rx="1.2" />
                    <rect {...common} x="13.6" y="5" width="3.4" height="14" rx="1.2" />
                </>
            )}
        </svg>
    );
}

/** Parse #rgb / #rrggbb (ignores alpha / non-hex). Returns null if unparseable. */
export function parseCssHexColor(input: string | undefined | null): { r: number; g: number; b: number } | null {
    if (!input) return null;
    const s = input.trim();
    const m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(s);
    if (!m) return null;
    let h = m[1];
    if (h.length === 3) {
        h = h.split("").map((c) => c + c).join("");
    }
    const n = parseInt(h, 16);
    return { r: (n >> 16) & 255, g: (n >> 8) & 255, b: n & 255 };
}

/** Relative luminance 0–1 (sRGB, WCAG). Non-hex colors return null. */
export function relativeLuminance(cssColor: string | undefined | null): number | null {
    const rgb = parseCssHexColor(cssColor);
    if (!rgb) return null;
    const lin = (c: number) => {
        const s = c / 255;
        return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    };
    const R = lin(rgb.r);
    const G = lin(rgb.g);
    const B = lin(rgb.b);
    return 0.2126 * R + 0.7152 * G + 0.0722 * B;
}

/**
 * Pick ink color for a solid fill so label stays readable.
 * Light fills (graphite sendBtn) → dark ink; dark fills → white ink.
 */
export function contrastingInkOnFill(fillCss: string, preferred?: string): string {
    if (preferred) {
        // If preferred is also hex, ensure contrast ≥ ~3:1 for large/bold UI text; else keep preferred.
        const Lbg = relativeLuminance(fillCss);
        const Lfg = relativeLuminance(preferred);
        if (Lbg != null && Lfg != null) {
            const lighter = Math.max(Lbg, Lfg);
            const darker = Math.min(Lbg, Lfg);
            const ratio = (lighter + 0.05) / (darker + 0.05);
            if (ratio >= 3) return preferred;
        } else {
            return preferred; // non-hex preferred (e.g. currentColor) — trust caller
        }
    }
    const L = relativeLuminance(fillCss);
    // Threshold ~0.45: mid-light fills get dark ink (e.g. legacy graphite #d4d4d4 ≈ 0.64).
    // New graphite fill #7ea8e0 (≈ 0.38) stays readable via the preferred-ink path in callers.
    if (L == null) return "#ffffff";
    return L > 0.45 ? "#111111" : "#ffffff";
}


/**
 * Resolve filled-CTA background + foreground from theme tokens.
 * Prefer sendBtn* pair; never paint light `btnColor` accent with forced white text.
 */
export function resolvePrimaryFilledColors(
    t: Pick<Theme, "sendBtnBg" | "sendBtnColor" | "btnColor">,
): { bg: string; fg: string } {
    const bg = (t.sendBtnBg && t.sendBtnBg.trim()) || t.btnColor || "#1769e8";
    const preferredFg = (t.sendBtnColor && t.sendBtnColor.trim()) || undefined;
    // If caller only has light btnColor as bg (no sendBtn), auto-ink prevents white-on-light.
    const fg = contrastingInkOnFill(bg, preferredFg);
    return { bg, fg };
}

/**
 * Filled primary CTA styles (Reconnect, Save, Submit, etc.).
 *
 * Dark schemes use light `btnColor` as an *accent/foreground* (links, outlines).
 * Never use `btnColor` as a solid button background with white text — that is
 * the low-contrast failure on graphite/classic/aurora dark modes.
 * Always pair sendBtnBg (fill) + sendBtnColor (label).
 */
export function primaryFilledButtonStyle(
    t: Pick<Theme, "sendBtnBg" | "sendBtnColor" | "sendBtnBorder" | "btnColor">,
    extras: React.CSSProperties = {},
): React.CSSProperties {
    const { bg, fg } = resolvePrimaryFilledColors(t);
    return {
        border: "none",
        background: bg,
        color: fg,
        boxShadow: `inset 0 0 0 1px ${t.sendBtnBorder || bg}`,
        ...extras,
    };
}

/** Form field label color with dark-mode-safe contrast (≥ muted body ink). */
export function formFieldLabelColor(t: Pick<Theme, "fieldLabel" | "textMuted" | "text">): string {
    // Prefer dedicated fieldLabel; fall back to text (not emptyHint / ultra-muted).
    return t.fieldLabel || t.textMuted || t.text || "#c4c4c4";
}

/** Shared input chrome for forms inside dark/light assistant surfaces. */
export function formFieldInputStyle(
    t: Pick<Theme, "fieldBorder" | "fieldBg" | "text" | "inputText">,
    extras: React.CSSProperties = {},
): React.CSSProperties {
    return {
        border: `1px solid ${t.fieldBorder}`,
        background: t.fieldBg,
        color: t.inputText || t.text,
        // Stronger outline on focus is set by callers; default keeps visible edge on dark mixes.
        outline: "none",
        ...extras,
    };
}

export function getInputActionButtonStyle(
    t: Theme,
    themeMode: 'light' | 'dark',
    tone: "neutral" | "attach" | "voice" | "voiceHold" | "send" | "cancel",
    disabled = false,
): React.CSSProperties {
    const dark = themeMode === 'dark';
    const accent = t.btnColor;
    const sendFill = (t.sendBtnBg && t.sendBtnBg.trim()) || accent;
    const sendInk = (t.sendBtnColor && t.sendBtnColor.trim()) || contrastingInkOnFill(sendFill);
    const wash = (amount: string) => `color-mix(in srgb, ${accent} ${amount}, ${t.fieldBg})`;
    const palette = {
        neutral: { color: t.textMuted, border: dark ? t.fieldBorder : t.btnBorder, bg: t.inputBarBg, shadow: dark ? "inset 0 1px 0 rgba(255,255,255,0.04)" : "0 1px 2px rgba(15,23,42,0.05), inset 0 1px 0 rgba(255,255,255,0.88)" },
        attach: { color: accent, border: t.btnBorder, bg: dark ? wash("12%") : wash("8%"), shadow: dark ? "inset 0 1px 0 rgba(255,255,255,0.05)" : `0 1px 2px color-mix(in srgb, ${accent} 12%, transparent), inset 0 1px 0 rgba(255,255,255,0.9)` },
        voice: { color: dark ? t.text : t.textMuted, border: t.fieldBorder, bg: t.inputBarBg, shadow: dark ? "inset 0 1px 0 rgba(255,255,255,0.04)" : "0 1px 2px rgba(15,23,42,0.05), inset 0 1px 0 rgba(255,255,255,0.86)" },
        voiceHold: { color: dark ? t.quoteText : t.textMuted, border: t.btnBorder, bg: wash("10%"), shadow: dark ? `0 0 0 2px color-mix(in srgb, ${accent} 10%, transparent), inset 0 1px 0 rgba(255,255,255,0.05)` : `0 0 0 2px color-mix(in srgb, ${accent} 10%, transparent), inset 0 1px 0 rgba(255,255,255,0.9)` },
        send: { color: sendInk, border: t.sendBtnBorder || sendFill, bg: sendFill, shadow: dark ? `0 4px 10px color-mix(in srgb, ${sendFill} 24%, transparent), inset 0 1px 0 rgba(255,255,255,0.10)` : `0 3px 8px color-mix(in srgb, ${sendFill} 22%, transparent), inset 0 1px 0 rgba(255,255,255,0.16)` },
        cancel: { color: accent, border: t.btnBorder, bg: dark ? wash("10%") : wash("6%"), shadow: dark ? "inset 0 1px 0 rgba(255,255,255,0.05)" : `0 1px 2px color-mix(in srgb, ${accent} 12%, transparent), inset 0 1px 0 rgba(255,255,255,0.9)` },
    }[tone];
    return { ...baseInputBtnStyle, boxSizing: "border-box", color: palette.color, borderColor: palette.border, background: palette.bg, boxShadow: palette.shadow, opacity: disabled ? 0.45 : 1, cursor: disabled ? "default" : "pointer" };
}

export const baseWindowControlBtnStyle: React.CSSProperties = {
    width: "36px",
    height: "28px",
    display: "inline-flex",
    alignItems: "center",
    justifyContent: "center",
    background: "transparent",
    border: "none",
    borderRadius: "4px",
    cursor: "pointer",
    padding: 0,
    lineHeight: 1,
    flexShrink: 0,
    fontFamily: "'Segoe UI Symbol', 'Segoe UI', sans-serif",
    transition: "background 120ms ease, color 120ms ease",
};


export const baseActionBtnStyle: React.CSSProperties = {
    background: "transparent",
    border: "none",
    fontSize: "12px",
    fontFamily: "'Segoe UI Symbol', 'Segoe UI', sans-serif",
    cursor: "pointer",
    padding: 0,
    borderRadius: "4px",
    lineHeight: 1,
    minHeight: "28px",
    minWidth: "28px",
    width: "32px",
    height: "28px",
    display: "inline-flex",
    alignItems: "center",
    justifyContent: "center",
    transition: "background 120ms ease, color 120ms ease",
};

export const AI_PANEL_STATIC_STYLE_ID = "ai-panel-static-style";
export const AI_PANEL_STATIC_STYLE_TEXT = `
    @keyframes blink { 50% { opacity: 0; } }
    @media (prefers-reduced-motion: reduce) {
        .coding-agent-working-dot { animation: none !important; }
    }
    @keyframes ai-spinner-spin { from { transform: rotate(0deg); } to { transform: rotate(360deg); } }
    @keyframes maclaw-spin { to { transform: rotate(360deg); } }
    @keyframes maclaw-brand-breathe {
        0%, 100% { transform: scale(1); opacity: 1; }
        50% { transform: scale(1.03); opacity: 0.92; }
    }
    /* The update-notice pulse tints from the button's own color (the active
       scheme's btnColor), so the ring follows the theme instead of the
       retired legacy green this keyframe used to hardcode. */
    @keyframes ai-update-notice-pulse {
        0%, 100% { box-shadow: inset 0 0 0 1px color-mix(in srgb, currentColor 34%, transparent), 0 0 0 0 color-mix(in srgb, currentColor 28%, transparent); }
        50% { box-shadow: inset 0 0 0 1px color-mix(in srgb, currentColor 52%, transparent), 0 0 0 5px color-mix(in srgb, currentColor 10%, transparent); }
    }
    .pinned-news-card > div { margin-top: 0 !important; margin-bottom: 0 !important; }
    .ai-window-control:hover { background: var(--ai-window-control-hover-bg, rgba(148, 163, 184, 0.14)) !important; }
    .ai-window-control:active { filter: brightness(0.96); }
    .ai-window-control:focus-visible {
        outline: 2px solid color-mix(in srgb, var(--theme-primary) 48%, transparent);
        outline-offset: 1px;
    }
    .ai-titlebar-tool:hover:not(:disabled) { background: var(--ai-titlebar-tool-hover-bg, rgba(148, 163, 184, 0.12)) !important; }
    .ai-titlebar-tool:active:not(:disabled) { filter: brightness(0.96); }
    .ai-titlebar-tool:focus-visible {
        outline: 2px solid color-mix(in srgb, var(--theme-primary) 38%, transparent);
        outline-offset: 1px;
    }
    .ai-update-notice-button { animation: ai-update-notice-pulse 1.35s ease-in-out infinite; }
    .ai-update-menu-item:hover { background: rgba(148, 163, 184, 0.14) !important; }
    .ai-plus-menu-item:hover:not(:disabled) { background: var(--ai-plus-menu-item-hover-bg, color-mix(in srgb, var(--theme-primary) 8%, transparent)) !important; }
    .ai-plus-menu-item:focus-visible:not(:disabled) {
        outline: 2px solid color-mix(in srgb, var(--theme-primary) 38%, transparent);
        outline-offset: -1px;
    }
    .ai-plus-menu-item[data-active="true"]:not(:disabled) {
        background: var(--ai-plus-menu-item-hover-bg, color-mix(in srgb, var(--theme-primary) 8%, transparent)) !important;
    }
    .ai-plus-menu-item:disabled {
        cursor: not-allowed !important;
    }
    .ai-permission-mode-trigger:focus-visible,
    .ai-permission-mode-item:focus-visible {
        outline: 2px solid color-mix(in srgb, var(--theme-primary) 48%, transparent);
        outline-offset: 1px;
    }
    .ai-attachment-row {
        contain: layout style;
        width: fit-content;
    }
    .ai-attachment-name {
        min-width: 6ch;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
        max-width: 220px;
        font-weight: 500;
    }
    .ai-attachment-strip {
        display: flex;
        flex-wrap: wrap;
        width: fit-content;
        max-width: min(100%, 760px);
        align-items: center;
    }
    .ai-attachment-remove:hover:not(:disabled) {
        background: var(--ai-attachment-remove-hover-bg) !important;
        color: var(--ai-attachment-remove-hover-color) !important;
    }
    .ai-attachment-remove:active:not(:disabled) {
        transform: scale(0.94);
    }
    .ai-attachment-remove:focus-visible {
        outline: 2px solid var(--ai-attachment-focus-color) !important;
        outline-offset: 1px;
    }
    @media (pointer: coarse) {
        .ai-attachment-remove {
            width: 36px !important;
            height: 36px !important;
        }
    }
    @media (prefers-reduced-motion: reduce) {
        .ai-update-notice-button { animation: none; }
    }
    @keyframes chat-task-spin { to { transform: rotate(360deg); } }
    @keyframes chat-task-dot-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }
    .chat-task-spin { animation: chat-task-spin 0.9s linear infinite; }
    .chat-task-dot-live { animation: chat-task-dot-pulse 1.5s ease-in-out infinite; }
    /* The context meter's live TPS dot shares the tray dot's pulse: same
       "currently working" language, same 1.5s cadence, one reduced-motion
       guard covers both. */
    .context-meter-live-dot { animation: chat-task-dot-pulse 1.5s ease-in-out infinite; }
    .chat-task-ghost { background: transparent; }
    .chat-task-ghost:hover:not(:disabled) { background: rgba(148, 163, 184, 0.16); }
    .chat-task-ghost:focus-visible { outline: 2px solid color-mix(in srgb, currentColor 40%, transparent); outline-offset: 1px; }
    .chat-task-primary {
        background: color-mix(in srgb, currentColor 8%, transparent);
        border: 1px solid color-mix(in srgb, currentColor 35%, transparent);
        cursor: pointer;
    }
    .chat-task-primary:hover:not(:disabled) { background: color-mix(in srgb, currentColor 16%, transparent); }
    .chat-task-primary:focus-visible { outline: 2px solid color-mix(in srgb, currentColor 45%, transparent); outline-offset: 1px; }
    .chat-task-primary:disabled { opacity: 0.45; cursor: default; }
    .chat-task-chip-x { background: transparent; opacity: 0.72; }
    .chat-task-chip-x:hover { background: color-mix(in srgb, var(--theme-danger) 14%, transparent); color: var(--theme-danger); opacity: 1; }
    .chat-task-chevron { transition: transform 140ms ease; }
    .chat-task-chevron[data-open="true"] { transform: rotate(90deg); }
    .chat-task-input::placeholder { color: currentColor; opacity: 0.45; }
    .chat-task-input:focus { outline: none; box-shadow: 0 0 0 3px color-mix(in srgb, var(--theme-primary) 16%, transparent); }
    .chat-task-soft-primary { transition: filter 120ms ease; }
    .chat-task-soft-primary:hover:not(:disabled) { filter: brightness(0.96); }
    .chat-task-soft-primary:focus-visible { outline: 2px solid color-mix(in srgb, currentColor 42%, transparent); outline-offset: 1px; }
    @media (prefers-reduced-motion: reduce) {
        .chat-task-spin, .chat-task-dot-live, .context-meter-live-dot { animation: none; }
        .chat-task-soft-primary { transition: none; }
    }
    /* Model picker popover (AssistantQuickModelMenuPopover) — the house
       popover vocabulary shared with the composer + menu: accent-tinted
       hover/focus washes instead of raw gray. Selected rows still override
       the app-wide [aria-selected] rule (100-pet-store-mc.css): that rule
       paints ONE flat wash — the scheme's primary-soft in light, a single
       fixed blue in every dark scheme — and its !important would defeat the
       :hover layering below. These rules keep the live scheme accent
       (t.btnColor) with a layered alpha ladder — hover weakest, focus and
       selection at the same strength, selected+focused strongest. A
       selected+focused row is covered by its own combined rule (specificity
       above the plain selected rule), so the keyboard cursor stays visible
       on selected rows. Wash colors arrive as custom properties set inline
       on the container. */
    .qs-model-menu { animation: qs-model-pop-in 150ms cubic-bezier(0.22, 1, 0.36, 1); scrollbar-width: thin; scrollbar-color: rgba(148, 163, 184, 0.45) transparent; }
    /* Transparent base so buttons never fall back to the UA ButtonFace gray;
       hover/focus/selected rules below layer on top of it. */
    .qs-model-menu .qs-model-item { background: transparent; }
    .qs-model-menu button.qs-model-item:hover { background: var(--qs-hover-bg); }
    .qs-model-menu button.qs-model-item[data-focused='true'] { background: var(--qs-focus-bg); }
    .qs-model-menu button.qs-model-item[aria-selected='true'] {
        background: var(--qs-selected-bg) !important;
    }
    .qs-model-menu button.qs-model-item[aria-selected='true']:hover,
    .qs-model-menu button.qs-model-item[aria-selected='true'][data-focused='true'] {
        background: var(--qs-selected-focus-bg) !important;
    }
    .qs-model-menu .qs-model-item-context { background: var(--qs-selected-bg); }
    @keyframes qs-model-pop-in {
        from { opacity: 0; transform: scale(0.985); }
        to { opacity: 1; transform: scale(1); }
    }
    @media (prefers-reduced-motion: reduce) {
        .qs-model-menu { animation: none; }
    }
`;

export function getTitleBarToolButtonStyle(t: Theme, variant: "default" | "danger" | "active" = "default"): React.CSSProperties {
    const isDanger = variant === "danger";
    const isActive = variant === "active";
    return {
        ...baseActionBtnStyle,
        color: isDanger ? t.errorText : (isActive ? t.text : t.actionBtnColor),
        background: isDanger ? t.errorBg : (isActive ? t.divider : "transparent"),
        boxShadow: isActive ? `inset 0 0 0 1px ${t.fieldBorder}` : "none",
        ['--ai-titlebar-tool-hover-bg' as any]: isDanger ? t.errorBg : (isActive ? t.divider : "rgba(148, 163, 184, 0.12)"),
    };
}

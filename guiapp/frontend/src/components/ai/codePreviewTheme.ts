import type { CodePreviewTheme } from './FileTabBar';
import { relativeLuminance, type Theme } from './aiAssistantPanelTheme';
import { markdownPreviewIsDark } from './markdownPreviewInk';

export type { CodePreviewTheme };

// ── Theme Constants ──

/** Light-mode editor chrome: gutter, minimap, path bar, tab strip. Neutral cool gray, crisp and modern. */
export const LIGHT_EDITOR_CHROME_BG = '#f7f8fa';
export const LIGHT_EDITOR_CHROME_BORDER = '#e6e8ec';
const LIGHT_EDITOR_CHROME_HOVER = '#eef0f4';

/** Dark theme for the code preview panel. */
export const darkCodePreviewTheme: CodePreviewTheme = {
    bg: '#0f141b',
    text: '#dce3ed',
    textMuted: '#8d9bb0',
    border: '#232e3e',
    lineNumBg: '#131922',
    lineNumText: '#6d7c92',
    tabBg: '#131922',
    tabActiveBg: '#1b2432',
    tabActiveText: '#f1f5f9',
    tabHoverBg: '#18212e',
    diffAddBg: 'rgba(52, 211, 153, 0.14)',
    diffAddText: '#6ee7b7',
    diffDeleteBg: 'rgba(248, 113, 113, 0.13)',
    diffDeleteText: '#f87171',
    syntaxKeyword: '#93c5fd',
    syntaxString: '#86efac',
    syntaxComment: '#7c8ea6',
    syntaxNumber: '#a5b4fc',
    syntaxFunction: '#e2e8f0',
    syntaxType: '#7dd3fc',
    syntaxOperator: '#cbd5e1',
};

/** Light theme for the code preview panel. */
export const lightCodePreviewTheme: CodePreviewTheme = {
    bg: '#ffffff',
    text: '#1f2937',
    textMuted: '#64748b',
    border: LIGHT_EDITOR_CHROME_BORDER,
    lineNumBg: LIGHT_EDITOR_CHROME_BG,
    lineNumText: '#94a3b8',
    tabBg: LIGHT_EDITOR_CHROME_BG,
    tabActiveBg: '#ffffff',
    tabActiveText: '#111827',
    tabHoverBg: LIGHT_EDITOR_CHROME_HOVER,
    diffAddBg: 'rgba(16, 185, 129, 0.10)',
    diffAddText: '#15803d',
    diffDeleteBg: 'rgba(239, 68, 68, 0.09)',
    diffDeleteText: '#dc2626',
    syntaxKeyword: '#2563eb',
    syntaxString: '#0f766e',
    syntaxComment: '#64748b',
    syntaxNumber: '#4f46e5',
    syntaxFunction: '#334155',
    syntaxType: '#0369a1',
    syntaxOperator: '#334155',
};

/**
 * Derive the source-preview palette from the active assistant scheme.
 *
 * Light canvases keep a neutral editor (white paper, gray chrome) so the
 * chat's blue washes do not surround the source. Ink and syntax still follow
 * the active scheme. Dark canvases keep scheme surfaces, including when
 * `isDark` is omitted.
 */
export function createCodePreviewTheme(theme: Theme): CodePreviewTheme {
    const isDark = theme.isDark === true;
    const success = isDark ? '#7aa89a' : '#3f685b';
    const successBg = `color-mix(in srgb, ${success} ${isDark ? 18 : 12}%, ${theme.fieldBg})`;
    const canvasIsDark = markdownPreviewIsDark(theme.bg);
    const chrome = canvasIsDark
        ? {
            bg: theme.bg,
            border: theme.divider,
            lineNumBg: theme.codeBg,
            tabBg: theme.bg,
            tabActiveBg: theme.fieldBg,
            tabHoverBg: `color-mix(in srgb, ${theme.btnColor} 14%, ${theme.titleBarBg})`,
        }
        : {
            bg: lightCodePreviewTheme.bg,
            border: lightCodePreviewTheme.border,
            lineNumBg: lightCodePreviewTheme.lineNumBg,
            tabBg: lightCodePreviewTheme.tabBg,
            tabActiveBg: lightCodePreviewTheme.tabActiveBg,
            tabHoverBg: lightCodePreviewTheme.tabHoverBg,
        };

    return {
        text: theme.text,
        textMuted: theme.textMuted,
        ...chrome,
        lineNumText: theme.textMuted,
        tabActiveText: theme.headingColor,
        diffAddBg: successBg,
        diffAddText: success,
        diffDeleteBg: theme.errorBg,
        diffDeleteText: theme.errorText,
        syntaxKeyword: theme.linkColor,
        syntaxString: success,
        syntaxComment: theme.textMuted,
        syntaxNumber: theme.pathColor,
        syntaxFunction: theme.codeText || theme.text,
        syntaxType: theme.linkColor,
        syntaxOperator: theme.text,
    };
}

/** Choose the more legible neutral ink for muted semantic fills. */
export function maximumContrastInkOnFill(fillCss: string): string {
    const fillLuminance = relativeLuminance(fillCss);
    if (fillLuminance == null) return '#ffffff';
    const contrast = (foregroundLuminance: number) => {
        const lighter = Math.max(fillLuminance, foregroundLuminance);
        const darker = Math.min(fillLuminance, foregroundLuminance);
        return (lighter + 0.05) / (darker + 0.05);
    };
    return contrast(relativeLuminance('#111111')!) >= contrast(relativeLuminance('#ffffff')!)
        ? '#111111'
        : '#ffffff';
}

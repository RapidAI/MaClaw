import { useMemo } from "react";
import { getAssistantDarkScheme, readStoredAssistantDarkSchemeId } from "./assistantDarkSchemes";
import { getAssistantLightScheme, readStoredAssistantLightSchemeId } from "./assistantLightSchemes";
import type { Theme } from "./aiAssistantPanelTheme";
import { useAssistantThemeMode } from "./useAssistantThemeMode";

/** Markdown 渲染需要的 Theme 对象。
 *
 * 主面板（AIAssistantPanel）用受控的 themeMode/scheme 自己算一份；面板外的
 * surface（布宝工作台、历史对话框）没有这些 props，就按存储里的外观设置
 * 解析 —— 与面板写的是同一份 storage，两边观感一致。 */
export function useAssistantTheme(): Theme {
    const { themeMode } = useAssistantThemeMode(undefined);
    return useMemo<Theme>(() => {
        const base = themeMode === "dark"
            ? getAssistantDarkScheme(readStoredAssistantDarkSchemeId()).assistantTheme
            : getAssistantLightScheme(readStoredAssistantLightSchemeId()).assistantTheme;
        return Object.assign({}, base, { isDark: themeMode === "dark" });
    }, [themeMode]);
}

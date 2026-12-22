import { memo } from "react";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";

interface AssistantScrollLatestButtonProps {
    visible: boolean;
    unreadTail: boolean;
    lang: string;
    theme: Theme;
    onJump: () => void;
}

/** The floating "back to latest" pill shown while the transcript is
 *  scrolled up. Extracted verbatim from AIAssistantPanel.tsx to keep that
 *  file under its line limit; behavior is unchanged. */
export const AssistantScrollLatestButton = memo(function AssistantScrollLatestButton({ visible, unreadTail, lang, theme: t, onJump }: AssistantScrollLatestButtonProps) {
    if (!visible) return null;
    return (
        <button
            type="button"
            data-testid="ai-scroll-latest"
            onClick={onJump}
            style={{
                position: "absolute",
                bottom: 14,
                left: "50%",
                transform: "translateX(-50%)",
                zIndex: 30,
                display: "inline-flex",
                alignItems: "center",
                gap: 5,
                padding: "5px 14px",
                borderRadius: 999,
                border: `1px solid ${t.fieldBorder}`,
                background: t.fieldBg,
                color: t.text,
                boxShadow: t.isDark
                    ? "0 4px 14px rgba(0,0,0,0.4)"
                    : "0 4px 14px rgba(15,23,42,0.14)",
                cursor: "pointer",
                fontSize: 12,
                fontWeight: 600,
                lineHeight: 1.4,
                whiteSpace: "nowrap",
            }}
        >
            {unreadTail
                ? localizeText(lang, "↓ New messages", "↓ 有新消息", "↓ 有新消息")
                : localizeText(lang, "↓ Back to latest", "↓ 回到最新", "↓ 回到最新")}
        </button>
    );
});

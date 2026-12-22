import { memo, type CSSProperties } from "react";
import { localizeText } from "./aiAssistantI18n";
import { AssistantInputIcon, getInputActionButtonStyle } from "./aiAssistantPanelTheme";
import type { AssistantInputActionsProps } from "./AssistantInputActions";

/**
 * Clear and send are one compact trailing pair: both keep the shared composer
 * control footprint (see baseInputBtnStyle) so they line up with the icon
 * buttons on the left instead of one control outgrowing the row. Module scope
 * keeps the object stable across renders.
 */
const TRAILING_ACTION_PAIR_STYLE: CSSProperties = { display: "inline-flex", alignItems: "center", gap: "4px", flexShrink: 0 };
// A disabled button keeps the hit and does not show its title. This host is
// the hover target, sized to the button, so the shortcut sentence still appears.
const SEND_TOOLTIP_HOST_STYLE: CSSProperties = { display: "inline-flex", flexShrink: 0 };

type AssistantInputActionsRightProps = Pick<
    AssistantInputActionsProps,
    "canSend" | "cancelSession" | "cancelTitle" | "handleCancel" | "handleClearInput" | "handleSend" | "inputValue" | "isBusy" | "lang" | "ready" | "showBusySpinner" | "theme" | "themeMode" | "sendButtonTestId" | "sendButtonStyle" | "sendShortcutTitle"
>;

function areInputActionsRightPropsEqual(prev: AssistantInputActionsRightProps, next: AssistantInputActionsRightProps): boolean {
    return prev.canSend === next.canSend
        && prev.cancelSession === next.cancelSession
        && prev.cancelTitle === next.cancelTitle
        && prev.handleCancel === next.handleCancel
        && prev.handleClearInput === next.handleClearInput
        && prev.handleSend === next.handleSend
        && Boolean(prev.inputValue) === Boolean(next.inputValue)
        && prev.isBusy === next.isBusy
        && prev.lang === next.lang
        && prev.ready === next.ready
        && prev.showBusySpinner === next.showBusySpinner
        && prev.theme === next.theme
        && prev.themeMode === next.themeMode
        && prev.sendButtonTestId === next.sendButtonTestId
        && prev.sendButtonStyle === next.sendButtonStyle
        && prev.sendShortcutTitle === next.sendShortcutTitle;
}

export const AssistantInputActionsRight = memo(function AssistantInputActionsRight({ canSend, cancelSession, cancelTitle, handleCancel, handleClearInput, handleSend, inputValue, isBusy, lang, showBusySpinner, theme: t, themeMode, sendButtonTestId, sendButtonStyle, sendShortcutTitle }: AssistantInputActionsRightProps) {
    // The send sits last — the primary action owns the corner.
    if (isBusy && cancelSession) {
        return (
            <span style={TRAILING_ACTION_PAIR_STYLE}>
                <button
                    type="button"
                    onClick={handleCancel}
                    data-testid="ai-cancel-progress"
                    style={getInputActionButtonStyle(t, themeMode, "cancel")}
                    title={cancelTitle || localizeText(
                        lang,
                        "Stop generation (also stops desktop Computer Use if active)",
                        "停止生成（若桌面 Computer Use 进行中会一并停止）",
                        "停止生成（若桌面 Computer Use 進行中會一併停止）",
                    )}
                    aria-label={localizeText(lang, "Cancel", "\u53d6\u6d88")}
                >
                    {showBusySpinner ? <span aria-hidden="true" style={{ width: "14px", height: "14px", borderRadius: "50%", border: `2px solid ${themeMode === "dark" ? "rgba(199, 215, 232, 0.24)" : `color-mix(in srgb, ${t.btnColor} 18%, transparent)`}`, borderTopColor: themeMode === "dark" ? "#c7d7e8" : t.btnColor, borderRightColor: themeMode === "dark" ? "#c7d7e8" : t.btnColor, animation: "ai-spinner-spin 0.8s linear infinite" }} /> : <AssistantInputIcon name="stop" size={13} />}
                    <span className="aia-cancel-a11y">{localizeText(lang, "Cancel", "\u53d6\u6d88")}</span>
                </button>
            </span>
        );
    }
    const sendTitle = sendShortcutTitle || (localizeText(lang, "Send", "\u53d1\u9001") + " (Enter)");
    const sendButton = (
        <button type="button" className="ai-composer-send" onClick={handleSend} disabled={!canSend} style={{ ...getInputActionButtonStyle(t, themeMode, canSend ? "send" : "neutral", !canSend), ...sendButtonStyle, ...(canSend ? null : { pointerEvents: "none" }) }} title={canSend ? sendTitle : undefined} aria-label={localizeText(lang, "Send", "\u53d1\u9001")} data-testid={sendButtonTestId}>
            {isBusy ? <span style={{ width: "12px", height: "12px", borderRadius: "50%", border: `2px solid ${t.textMuted}`, borderTopColor: "transparent", animation: "ai-spinner-spin 0.8s linear infinite" }} /> : <AssistantInputIcon name="cornerDownLeft" size={13} />}
        </button>
    );
    return (
        <span style={TRAILING_ACTION_PAIR_STYLE}>
            <button type="button" onClick={handleClearInput} disabled={!inputValue} style={getInputActionButtonStyle(t, themeMode, "neutral", !inputValue)} title={localizeText(lang, "Clear input", "\u6e05\u9664\u8f93\u5165")} aria-label={localizeText(lang, "Clear input", "\u6e05\u9664\u8f93\u5165")} data-testid="ai-clear-input">
                <AssistantInputIcon name="eraser" size={13} />
            </button>
            {canSend ? sendButton : <span style={SEND_TOOLTIP_HOST_STYLE} title={sendTitle}>{sendButton}</span>}
        </span>
    );
}, areInputActionsRightPropsEqual);

import type { CSSProperties } from "react";
import type { Theme } from "./aiAssistantPanelTheme";
import { primaryFilledButtonStyle } from "./aiAssistantPanelTheme";
import { localizeText } from "./aiAssistantI18n";
import type { CodePreviewTheme } from "./FileTabBar";

export type CodingPlanPreviewApprovalBarProps = {
    lang?: string;
    theme: Theme;
    codeTheme: CodePreviewTheme;
    ready: boolean;
    countdownSecs?: number | null;
    onApprove: () => void;
    onCancel: () => void;
};

/**
 * Confirm/cancel strip rendered above the pending plan document in the
 * preview pane. Approve starts the plan (`/plan approve`); cancel clears it
 * (`/plan reject`) and never writes files.
 */
export function CodingPlanPreviewApprovalBar({
    lang,
    theme,
    codeTheme,
    ready,
    countdownSecs = null,
    onApprove,
    onCancel,
}: CodingPlanPreviewApprovalBarProps) {
    const countdown = ready && typeof countdownSecs === "number"
        ? localizeText(lang, `auto-start in ${countdownSecs}s`, `${countdownSecs}s 后自动开始`, `${countdownSecs}s 後自動開始`)
        : "";
    const base: CSSProperties = {
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        boxSizing: "border-box",
        height: 26,
        padding: "0 12px",
        borderRadius: 6,
        fontSize: 12,
        fontWeight: 600,
        fontFamily: "inherit",
        lineHeight: 1,
        whiteSpace: "nowrap",
        cursor: ready ? "pointer" : "not-allowed",
        opacity: ready ? 1 : 0.5,
    };
    return (
        <div
            data-testid="coding-plan-preview-bar"
            role="region"
            aria-label={localizeText(lang, "Plan awaiting approval", "计划待批准", "計畫待批准")}
            style={{
                display: "flex",
                alignItems: "center",
                gap: 8,
                flexWrap: "wrap",
                padding: "8px 12px",
                borderBottom: `1px solid ${codeTheme.border}`,
                background: codeTheme.tabBg,
                color: codeTheme.text,
                fontSize: 12,
                flexShrink: 0,
            }}
        >
            <span data-testid="coding-plan-preview-bar-title" style={{ fontWeight: 700, color: codeTheme.tabActiveText }}>
                {localizeText(lang, "Plan awaiting approval", "计划待批准", "計畫待批准")}
            </span>
            <span style={{ color: codeTheme.textMuted }}>
                {localizeText(lang, "No files change until you confirm.", "确认后才会改文件。", "確認後才會改檔案。")}
            </span>
            {countdown ? (
                <span data-testid="coding-plan-preview-countdown" style={{ color: codeTheme.textMuted, fontWeight: 600, fontVariantNumeric: "tabular-nums" }}>
                    {countdown}
                </span>
            ) : null}
            <span style={{ marginLeft: "auto", display: "inline-flex", alignItems: "center", gap: 6 }}>
                <button
                    type="button"
                    data-testid="coding-plan-preview-cancel"
                    disabled={!ready}
                    onClick={onCancel}
                    title={localizeText(lang, "Cancel the pending plan", "取消计划，不会改文件", "取消計畫，不會改檔案")}
                    style={{ ...base, border: `1px solid ${theme.errorBorder}`, background: "transparent", color: theme.errorText }}
                >
                    {localizeText(lang, "Cancel plan", "取消计划", "取消計畫")}
                </button>
                <button
                    type="button"
                    data-testid="coding-plan-preview-approve"
                    disabled={!ready}
                    onClick={onApprove}
                    title={localizeText(lang, "Approve the plan and start execution", "批准计划并开始执行", "批准計畫並開始執行")}
                    style={{ ...primaryFilledButtonStyle(theme), ...base }}
                >
                    {localizeText(lang, "Approve plan", "批准计划", "批准計畫")}
                </button>
            </span>
        </div>
    );
}

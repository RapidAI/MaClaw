import type { CodingBannerChrome } from "./CodingWorkbenchControlPanel";
import { localizeText } from "./aiAssistantI18n";

export type CodingPlanGateRowProps = {
    lang?: string;
    chrome: CodingBannerChrome;
    countdownSecs: number | null;
    ready: boolean;
    wizardScreen: boolean;
    pendingPlanEditing: boolean;
    canViewPlan: boolean;
    onToggleEdit: () => void;
    onViewPlan: () => void;
    onApprove: () => void;
    onSkip: () => void;
    onReject: () => void;
};

/**
 * Pending-plan controls inside the coding workbench popover: edit, view the
 * plan document in the preview pane, start, skip, or reject.
 */
export function CodingPlanGateRow({
    lang,
    chrome,
    countdownSecs,
    ready,
    wizardScreen,
    pendingPlanEditing,
    canViewPlan,
    onToggleEdit,
    onViewPlan,
    onApprove,
    onSkip,
    onReject,
}: CodingPlanGateRowProps) {
    return (
        <div className="aap-pending-approval" data-testid="coding-pending-approval">
            <span style={{ color: chrome.accentStrong, fontWeight: 600 }}>
                {localizeText(lang, "Plan awaiting approval", "计划待批准", "計畫待批准")}
            </span>
            {ready && !wizardScreen && typeof countdownSecs === "number" && (
                <span
                    data-testid="coding-plan-gate-countdown"
                    title={localizeText(lang, `auto-start in ${countdownSecs}s`, `${countdownSecs}s 后自动开始`, `${countdownSecs}s 後自動開始`)}
                    style={{ color: chrome.muted, fontWeight: 600, fontVariantNumeric: "tabular-nums" }}
                >
                    {localizeText(lang, `auto-start in ${countdownSecs}s`, `${countdownSecs}s 后自动开始`, `${countdownSecs}s 後自動開始`)}
                </span>
            )}
            <button
                type="button"
                data-testid="coding-plan-view-document"
                className="aap-seg-btn"
                disabled={!canViewPlan}
                onClick={onViewPlan}
                title={localizeText(lang, "Open the plan document in the preview area", "在预览区打开计划文档", "在預覽區開啟計畫文件")}
            >
                {localizeText(lang, "View plan", "查看计划", "查看計畫")}
            </button>
            <button
                type="button"
                data-testid="coding-plan-edit"
                className={`aap-seg-btn${pendingPlanEditing ? " is-active" : ""}`}
                aria-pressed={pendingPlanEditing}
                onClick={onToggleEdit}
                title={localizeText(lang, "Edit pending plan steps before approve", "批准前编辑待批步骤", "批准前編輯待批步驟")}
            >
                {pendingPlanEditing
                    ? localizeText(lang, "Hide editor", "收起编辑", "收起編輯")
                    : localizeText(lang, "Edit plan", "编辑计划", "編輯計畫")}
            </button>
            <button
                type="button"
                data-testid="coding-plan-approve"
                className="aap-seg-btn aap-seg-btn--primary"
                onClick={onApprove}
                disabled={!ready}
                title={localizeText(lang, "Start the confirmed multi-step plan", "开始实施多步计划", "開始實施多步計畫")}
            >
                {localizeText(lang, "Start", "开始实施", "開始實施")}
            </button>
            <button
                type="button"
                data-testid="coding-plan-skip"
                className="aap-seg-btn"
                onClick={onSkip}
                disabled={!ready}
                title={localizeText(lang, "Skip multi-step plan; run original request as one step", "跳过多步规划，按原请求单步执行", "跳過多步規劃，按原請求單步執行")}
            >
                {localizeText(lang, "Skip plan", "跳过规划", "跳過規劃")}
            </button>
            <button
                type="button"
                data-testid="coding-plan-reject"
                className="aap-seg-btn aap-seg-btn--danger"
                onClick={onReject}
                disabled={!ready}
                title={localizeText(lang, "Reject and clear pending plan", "拒绝并清除待批计划", "拒絕並清除待批計畫")}
            >
                {localizeText(lang, "Reject", "拒绝", "拒絕")}
            </button>
        </div>
    );
}

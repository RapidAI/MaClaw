import type { MouseEvent as ReactMouseEvent } from "react";
import { displayHubVersion, getLearnedSkillDescriptionPreview, skillDescriptionTooltip } from "./skillsManagementUtils";

type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;

export interface SkillCardSkill {
    name: string;
    description: string;
    status: string;
    source?: string;
    execution_class?: string;
    hub_version?: string;
    usage_count?: number;
    success_rate?: number;
    last_error?: string;
    review_reason?: string;
    is_maclaw_app?: boolean;
}

type Props = {
    skill: SkillCardSkill;
    selected: boolean;
    busy: boolean;
    detailActionBusy: "repair" | "optimize" | null;
    miniAppShort: string;
    isLearned: boolean;
    isAgentGuidedWorkflow: boolean;
    statusLabel: string;
    executionClassLabel: string;
    executionClassTitle: string;
    reviewReason: string;
    localizeText: LocalizeText;
    onToggleSelect: () => void;
    onOpenDetail: () => void;
    onVerify: () => void;
    onConfigure: () => void;
    onApproveReview: () => void;
    onSelfRepair: () => void;
    onOptimize: () => void;
    onRun: () => void;
    onEdit: () => void;
    onDelete: () => void;
    onToggleStatus: () => void;
};

function statusPillTone(status: string): string {
    switch (status) {
        case "active": return "sk-pill--active";
        case "disabled": return "sk-pill--disabled";
        case "needs_setup":
        case "needs_review": return "sk-pill--info";
        case "staged": return "sk-pill--warning";
        default: return "sk-pill--disabled";
    }
}

function SkillAvatar({ isApp, isWorkflow, name }: { isApp: boolean; isWorkflow: boolean; name: string }) {
    if (isApp) {
        return (
            <div className="sk-card__avatar sk-card__avatar--app" aria-hidden="true">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                    <rect x="3" y="3" width="7" height="7" rx="1.5" />
                    <rect x="14" y="3" width="7" height="7" rx="1.5" />
                    <rect x="3" y="14" width="7" height="7" rx="1.5" />
                    <rect x="14" y="14" width="7" height="7" rx="1.5" />
                </svg>
            </div>
        );
    }
    if (isWorkflow) {
        return (
            <div className="sk-card__avatar sk-card__avatar--workflow" aria-hidden="true">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                    <circle cx="6.5" cy="5.5" r="2.2" />
                    <circle cx="6.5" cy="18.5" r="2.2" />
                    <circle cx="17.5" cy="12" r="2.2" />
                    <path d="M6.5 7.7v8.6" />
                    <path d="M6.5 12h6.2a2.8 2.8 0 0 0 2.8-2.8V9.3" />
                </svg>
            </div>
        );
    }
    const monogram = Array.from((name || "S").trim()).slice(0, 2).join("").toUpperCase() || "S";
    return (
        <div className="sk-card__avatar" aria-hidden="true">
            {monogram}
        </div>
    );
}

export function SkillCard({
    skill,
    selected,
    busy,
    detailActionBusy,
    miniAppShort,
    isLearned,
    isAgentGuidedWorkflow,
    statusLabel,
    executionClassLabel,
    executionClassTitle,
    reviewReason,
    localizeText,
    onToggleSelect,
    onOpenDetail,
    onVerify,
    onConfigure,
    onApproveReview,
    onSelfRepair,
    onOptimize,
    onRun,
    onEdit,
    onDelete,
    onToggleStatus,
}: Props) {
    const descriptionPreview = getLearnedSkillDescriptionPreview(skill.description || "");
    const descriptionTitle = skillDescriptionTooltip(skill.description || "");
    const normalizedStatus = (skill.status || "").trim().toLowerCase();
    const canQuickToggle = normalizedStatus === "active" || normalizedStatus === "disabled";
    const usageCount = skill.usage_count ?? 0;
    const successRate = typeof skill.success_rate === "number" ? skill.success_rate : 0;
    const showOptimize = !isAgentGuidedWorkflow && !skill.last_error && usageCount >= 3 && successRate >= 0.5 && successRate <= 0.85;
    const cleanVersion = displayHubVersion(skill.hub_version);
    const versionBadge = cleanVersion ? (/^[vV]/.test(cleanVersion) ? cleanVersion : `v${cleanVersion}`) : "";
    const cardClassName = [
        "sk-card",
        normalizedStatus === "disabled" ? "sk-card--disabled" : "",
        selected ? "sk-card--selected" : "",
    ].filter(Boolean).join(" ");

    const stopAnd = (fn: () => void) => (e: ReactMouseEvent) => {
        e.stopPropagation();
        fn();
    };

    return (
        <div className={cardClassName} data-testid="skill-card">
            <div className="sk-card__top">
                <SkillAvatar isApp={!!skill.is_maclaw_app} isWorkflow={isAgentGuidedWorkflow} name={skill.name} />
                <div className="sk-card__head-body">
                    <div className="sk-card__title-line">
                        <span
                            role="button"
                            tabIndex={0}
                            className="sk-card__name"
                            onClick={onOpenDetail}
                            onKeyDown={(event) => {
                                if (event.key === "Enter" || event.key === " ") {
                                    event.preventDefault();
                                    onOpenDetail();
                                }
                            }}
                            title={skill.name}
                        >
                            {skill.name}
                        </span>
                        <input
                            type="checkbox"
                            className="sk-card__check"
                            checked={selected}
                            onChange={onToggleSelect}
                            aria-label={localizeText(`Select ${skill.name} for Suite`, `将 ${skill.name} 加入 Suite`, `將 ${skill.name} 加入 Suite`)}
                        />
                    </div>
                    <div className="sk-card__badges">
                        <span className={`sk-pill ${statusPillTone(normalizedStatus)}`} title={normalizedStatus === "needs_review" ? reviewReason : statusLabel}>
                            {statusLabel}
                        </span>
                        {skill.is_maclaw_app && <span className="sk-pill sk-pill--info">{miniAppShort}</span>}
                        {isLearned && <span className="sk-pill">{localizeText("Learned", "自学习", "自學習")}</span>}
                    </div>
                </div>
            </div>

            <div className="sk-card__desc" title={descriptionTitle}>
                {descriptionPreview}
            </div>

            {(normalizedStatus === "needs_setup" || normalizedStatus === "needs_review") && (
                <div className="sk-card__notice">
                    <span className="sk-card__notice-title">
                        {normalizedStatus === "needs_setup"
                            ? localizeText("Needs configuration before use", "需要配置后才能使用", "需要配置後才能使用")
                            : localizeText("Needs review before use", "需要审核后才能使用", "需要審核後才能使用")}
                    </span>
                    {normalizedStatus === "needs_review" && reviewReason && (
                        <div title={reviewReason}>
                            {localizeText("Review reason", "审核原因", "審核原因")}: {getLearnedSkillDescriptionPreview(reviewReason)}
                        </div>
                    )}
                </div>
            )}

            <div className="sk-card__meta">
                {executionClassLabel && (
                    <span className="sk-card__type-tag" title={executionClassTitle}>
                        {executionClassLabel}
                    </span>
                )}
                {versionBadge && <span>{versionBadge}</span>}
                <span>
                    {usageCount > 0
                        ? `${usageCount}${localizeText("x", "次", "次")} / ${Math.round(successRate * 100)}%`
                        : localizeText("Unused", "未使用", "未使用")}
                </span>
            </div>

            <div className="sk-card__footer">
                <div className="sk-card__footer-primary">
                    {normalizedStatus === "staged" && (
                        <button
                            type="button"
                            className="btn-primary sk-card-btn"
                            onClick={onVerify}
                            disabled={busy}
                            title={localizeText("Replay with arguments, verify, and activate", "使用参数重放、验证并激活", "使用參數重放、驗證並啟用")}
                            aria-label={localizeText("Verify and activate", "验证并激活", "驗證並啟用")}
                        >
                            {localizeText("Verify", "验证", "驗證")}
                        </button>
                    )}
                    {normalizedStatus === "needs_setup" && (
                        <button
                            type="button"
                            className="btn-primary sk-card-btn"
                            onClick={onConfigure}
                            disabled={busy}
                            title={localizeText("Configure and enable", "配置并启用", "設定並啟用")}
                            aria-label={localizeText("Configure and enable", "配置并启用", "設定並啟用")}
                        >
                            {localizeText("Configure", "配置", "設定")}
                        </button>
                    )}
                    {normalizedStatus === "needs_review" && (
                        <button
                            type="button"
                            className="btn-primary sk-card-btn"
                            onClick={onApproveReview}
                            disabled={busy}
                            title={localizeText("Review and enable", "审核并启用", "審核並啟用")}
                            aria-label={localizeText("Review and enable", "审核并启用", "審核並啟用")}
                        >
                            {localizeText("OK", "通过", "通過")}
                        </button>
                    )}
                    {!!skill.last_error && !isAgentGuidedWorkflow && (
                        <button
                            type="button"
                            className="btn-secondary sk-card-btn"
                            onClick={onSelfRepair}
                            disabled={busy || detailActionBusy !== null}
                            title={localizeText("Repair now", "立即修复", "立即修復")}
                            aria-label={localizeText("Repair now", "立即修复", "立即修復")}
                        >
                            {localizeText("Fix", "修复", "修復")}
                        </button>
                    )}
                    {showOptimize && (
                        <button
                            type="button"
                            className="btn-secondary sk-card-btn"
                            onClick={onOptimize}
                            disabled={busy || detailActionBusy !== null}
                            title={localizeText("Optimize now", "立即优化", "立即優化")}
                            aria-label={localizeText("Optimize now", "立即优化", "立即優化")}
                        >
                            {localizeText("Opt", "优化", "優化")}
                        </button>
                    )}
                    <button
                        type="button"
                        className="btn-primary sk-card-btn"
                        onClick={onRun}
                        disabled={busy || normalizedStatus !== "active"}
                        title={isAgentGuidedWorkflow
                            ? localizeText("Open an AI-agent project task for this workflow", "在 AI 助手中启动此工作流任务", "在 AI 助手中啟動此工作流程任務")
                            : localizeText("Run", "运行", "執行")}
                        aria-label={isAgentGuidedWorkflow
                            ? localizeText("Start with AI Agent", "用 AI 助手启动", "用 AI 助手啟動")
                            : localizeText("Run", "运行", "執行")}
                    >
                        {isAgentGuidedWorkflow
                            ? localizeText("Start", "启动", "啟動")
                            : localizeText("Run", "运行", "執行")}
                    </button>
                </div>

                <div className="sk-card__footer-secondary">
                    {canQuickToggle && (
                        <button
                            type="button"
                            className="btn-secondary sk-card-icon-btn sk-card-icon-btn--toggle"
                            onClick={stopAnd(onToggleStatus)}
                            disabled={busy}
                            title={normalizedStatus === "active"
                                ? localizeText("Disable skill", "停用技能", "停用技能")
                                : localizeText("Enable skill", "启用技能", "啟用技能")}
                            aria-label={normalizedStatus === "active"
                                ? localizeText("Disable skill", "停用技能", "停用技能")
                                : localizeText("Enable skill", "启用技能", "啟用技能")}
                        >
                            {normalizedStatus === "active" ? (
                                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M18.36 6.64a9 9 0 1 1-12.73 0" />
                                    <line x1="12" y1="2" x2="12" y2="12" />
                                </svg>
                            ) : (
                                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <polygon points="6 4 20 12 6 20 6 4" />
                                </svg>
                            )}
                        </button>
                    )}
                    <button
                        type="button"
                        className="btn-secondary sk-card-btn"
                        onClick={onEdit}
                        disabled={busy}
                        title={localizeText("Edit", "编辑", "編輯")}
                        aria-label={localizeText("Edit", "编辑", "編輯")}
                    >
                        {localizeText("Edit", "编辑", "編輯")}
                    </button>
                    <button
                        type="button"
                        className="btn-secondary sk-card-icon-btn"
                        onClick={onDelete}
                        disabled={busy}
                        title={localizeText("Delete", "删除", "刪除")}
                        aria-label={localizeText("Delete", "删除", "刪除")}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <polyline points="3 6 5 6 21 6" />
                            <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
                        </svg>
                    </button>
                </div>
            </div>
        </div>
    );
}

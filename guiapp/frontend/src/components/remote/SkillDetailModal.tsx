import { useRef } from "react";
import { displayHubVersion } from "./skillsManagementUtils";
import { useModalEscapeClose } from "./useModalEscapeClose";

type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;

const skillDetailDateFormatter = new Intl.DateTimeFormat(undefined, {
    year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "2-digit", second: "2-digit",
});

function formatDateTime(raw?: string): string {
    if (!raw) return "—";
    const parsed = new Date(raw);
    return Number.isNaN(parsed.getTime()) ? "—" : skillDetailDateFormatter.format(parsed);
}

export interface SkillDetailSkill {
    name: string;
    description: string;
    triggers: string[];
    steps: Array<{ action: string; params: Record<string, any>; on_error: string }>;
    status: string;
    created_at: string;
    source?: string;
    source_project?: string;
    execution_class?: string;
    hub_skill_id?: string;
    hub_version?: string;
    usage_count?: number;
    success_rate?: number;
    last_used_at?: string;
    last_error?: string;
    repair_attempt_count?: number;
    last_repair_at?: string;
    repair_history?: Array<{
        timestamp?: string;
        error_class?: string;
        explanation?: string;
        success?: boolean;
    }>;
    optimization_count?: number;
    last_optimized_at?: string;
    verification_run_id?: string;
    verification_gate_status?: string;
    params?: Array<{ name: string; description?: string; required?: boolean }>;
    required_args?: string[];
}

type Props = {
    skill: SkillDetailSkill;
    busy: boolean;
    detailActionBusy: "repair" | "optimize" | null;
    statusLabel: string;
    executionClassLabel: string;
    reviewReason: string;
    isAgentGuidedWorkflow: boolean;
    formatStepText: (steps: SkillDetailSkill["steps"]) => string;
    localizeText: LocalizeText;
    onClose: () => void;
    onVerify: () => void;
    onConfigure: () => void;
    onApproveReview: () => void;
    onSelfRepair: () => void;
    onOptimize: () => void;
    onRun: () => void;
    onEdit: () => void;
};

export function SkillDetailModal({
    skill,
    busy,
    detailActionBusy,
    statusLabel,
    executionClassLabel,
    reviewReason,
    isAgentGuidedWorkflow,
    formatStepText,
    localizeText,
    onClose,
    onVerify,
    onConfigure,
    onApproveReview,
    onSelfRepair,
    onOptimize,
    onRun,
    onEdit,
}: Props) {
    const backdropMouseDownRef = useRef(false);
    useModalEscapeClose(true, onClose, busy);
    const normalizedStatus = (skill.status || "").trim().toLowerCase();
    const cleanVersion = displayHubVersion(skill.hub_version);
    const versionBadge = cleanVersion ? (/^[vV]/.test(cleanVersion) ? cleanVersion : `v${cleanVersion}`) : "";
    const monogram = Array.from((skill.name || "S").trim()).slice(0, 2).join("").toUpperCase() || "S";

    const statusToneClass =
        normalizedStatus === "active"
            ? "sk-pill--active"
            : normalizedStatus === "disabled"
                ? "sk-pill--disabled"
                : normalizedStatus === "staged"
                    ? "sk-pill--warning"
                    : "sk-pill--info";

    return (
        <div
            className="modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label={localizeText("Skill Details", "技能详情", "技能詳情")}
            onMouseDown={(e) => {
                backdropMouseDownRef.current = e.target === e.currentTarget;
            }}
            onClick={(e) => {
                if (!busy && backdropMouseDownRef.current && e.target === e.currentTarget) {
                    onClose();
                }
                backdropMouseDownRef.current = false;
            }}
        >
            <div className="modal-content sk-modal" onClick={(e) => e.stopPropagation()}>
                <div className="modal-header">
                    <div className="sk-modal__header-title">
                        <h3 className="sk-modal__header-title">{localizeText("Skill Details", "技能详情", "技能詳情")}</h3>
                    </div>
                    <button type="button" className="btn-close sk-modal__close" onClick={onClose} disabled={busy} aria-label={localizeText("Close", "关闭", "關閉")}>
                        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M18 6 6 18" />
                            <path d="m6 6 12 12" />
                        </svg>
                    </button>
                </div>

                <div className="modal-body sk-tab-section">
                    <div className="sk-detail-hero">
                        <div className="sk-card__avatar sk-card__avatar--app" aria-hidden="true">
                            {monogram}
                        </div>
                        <div className="sk-detail-hero__info">
                            <h4 className="sk-detail-hero__name">{skill.name}</h4>
                            <div className="sk-detail-hero__badges">
                                <span className={`sk-pill ${statusToneClass}`}>
                                    {statusLabel}
                                </span>
                                {executionClassLabel && <span className="sk-pill">{executionClassLabel}</span>}
                                {skill.source && <span className="sk-pill">{skill.source}</span>}
                                {versionBadge && <span className="sk-pill">{versionBadge}</span>}
                            </div>
                        </div>
                    </div>

                    {normalizedStatus === "needs_review" && (
                        <div className="sk-card__notice">
                            <div className="sk-card__notice-title">{localizeText("Review reason", "审核原因", "審核原因")}</div>
                            <div>{reviewReason}</div>
                        </div>
                    )}

                    <div className="sk-detail-section">
                        <span className="sk-detail-section__label">{localizeText("Description", "描述", "描述")}</span>
                        <div className="sk-detail-desc-text">{skill.description || "—"}</div>
                    </div>

                    <div className="sk-detail-grid sk-detail-grid--even">
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Execution", "执行类型", "執行類型")}</div>
                            <div className="sk-detail-cell__val">{executionClassLabel || "—"}</div>
                        </div>
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Usage", "使用统计", "使用統計")}</div>
                            <div className="sk-detail-cell__val">
                                {(skill.usage_count ?? 0) > 0
                                    ? `${skill.usage_count}${localizeText("x", "次", "次")} / ${Math.round((skill.success_rate ?? 0) * 100)}%`
                                    : localizeText("Unused", "未使用", "未使用")}
                            </div>
                        </div>
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Created", "创建时间", "建立時間")}</div>
                            <div className="sk-detail-cell__val">{formatDateTime(skill.created_at)}</div>
                        </div>
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Last Used", "最近使用", "最近使用")}</div>
                            <div className="sk-detail-cell__val">{formatDateTime(skill.last_used_at)}</div>
                        </div>
                    </div>

                    <div className="sk-detail-section">
                        <span className="sk-detail-section__label">{localizeText("Triggers", "触发短语", "觸發短語")}</span>
                        <div className="sk-trigger-list">
                            {(skill.triggers || []).length > 0
                                ? skill.triggers.map((trigger, index) => <span key={index} className="sk-trigger-chip">{trigger}</span>)
                                : <span className="sk-hint">—</span>}
                        </div>
                    </div>

                    {((skill.params && skill.params.length > 0) || (skill.required_args && skill.required_args.length > 0)) && (
                        <div className="sk-detail-section">
                            <span className="sk-detail-section__label">{localizeText("Parameters", "参数", "參數")}</span>
                            {skill.params && skill.params.length > 0 ? (
                                <div className="sk-detail-grid">
                                    {skill.params.map((p, i) => (
                                        <div key={i} className="sk-detail-cell">
                                            <div className="sk-detail-cell__val">
                                                <code>{p.name}</code>
                                                {p.required && <span className="sk-pill sk-pill--danger"> *</span>}
                                            </div>
                                            {p.description && <div className="sk-detail-cell__label">{p.description}</div>}
                                        </div>
                                    ))}
                                </div>
                            ) : (
                                <div className="sk-trigger-list">
                                    {(skill.required_args || []).map((arg, i) => (
                                        <span key={i} className="sk-pill sk-pill--info">{arg} *</span>
                                    ))}
                                </div>
                            )}
                        </div>
                    )}

                    <div className="sk-detail-section">
                        <span className="sk-detail-section__label">{localizeText("Steps", "操作步骤", "操作步驟")}</span>
                        <pre className="sk-pre">{formatStepText(skill.steps || [])}</pre>
                    </div>

                    <div className="sk-detail-grid sk-detail-grid--even">
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Source Project", "来源项目", "來源項目")}</div>
                            <div className="sk-detail-cell__val">{skill.source_project || "—"}</div>
                        </div>
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Hub Skill ID", "市场技能ID", "市場技能ID")}</div>
                            <div className="sk-detail-cell__val">{skill.hub_skill_id || "—"}</div>
                        </div>
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Last Error", "最近错误", "最近錯誤")}</div>
                            <div className="sk-detail-cell__val">{skill.last_error || "—"}</div>
                        </div>
                        <div className="sk-detail-cell">
                            <div className="sk-detail-cell__label">{localizeText("Repair / Optimize", "修复 / 优化", "修復 / 優化")}</div>
                            <div className="sk-detail-cell__val">
                                {localizeText("Repair attempts", "修复次数", "修復次數")}: {skill.repair_attempt_count ?? 0} · {localizeText("Optimizations", "优化次数", "優化次數")}: {skill.optimization_count ?? 0}
                            </div>
                        </div>
                        {normalizedStatus === "staged" && (
                            <>
                                <div className="sk-detail-cell">
                                    <div className="sk-detail-cell__label">{localizeText("Verification", "验证状态", "驗證狀態")}</div>
                                    <div className="sk-detail-cell__val">{skill.verification_gate_status || localizeText("Pending", "待验证", "待驗證")}</div>
                                </div>
                                <div className="sk-detail-cell">
                                    <div className="sk-detail-cell__label">{localizeText("Verification run", "验证运行 ID", "驗證執行 ID")}</div>
                                    <div className="sk-detail-cell__val">{skill.verification_run_id || "—"}</div>
                                </div>
                            </>
                        )}
                    </div>

                    {skill.repair_history && skill.repair_history.length > 0 && (
                        <div className="sk-detail-section">
                            <span className="sk-detail-section__label">{localizeText("Repair history", "修复历史", "修復歷史")}</span>
                            <div className="sk-tab-section">
                                {skill.repair_history.map((rec, i) => (
                                    <div
                                        key={`${rec.timestamp || "r"}-${i}`}
                                        className={`sk-detail-repair ${rec.success ? "sk-detail-repair--ok" : "sk-detail-repair--warn"}`}
                                    >
                                        <div className="sk-inline-row">
                                            <span>{formatDateTime(rec.timestamp)}</span>
                                            {rec.error_class && <code className="sk-chip">{rec.error_class}</code>}
                                            <span className="sk-hint">
                                                {rec.success
                                                    ? localizeText("verified", "已验证", "已驗證")
                                                    : localizeText("attempted", "已尝试", "已嘗試")}
                                            </span>
                                        </div>
                                        <div>{rec.explanation || "—"}</div>
                                    </div>
                                ))}
                            </div>
                        </div>
                    )}
                </div>

                <div className="modal-footer">
                    {normalizedStatus === "staged" && (
                        <button type="button" className="btn-primary btn--sm" onClick={onVerify} disabled={busy}>
                            {localizeText("Verify and activate", "验证并激活", "驗證並啟用")}
                        </button>
                    )}
                    {normalizedStatus === "needs_setup" && (
                        <button type="button" className="btn-primary btn--sm" onClick={onConfigure} disabled={busy}>
                            {localizeText("Configure and enable", "配置并启用", "設定並啟用")}
                        </button>
                    )}
                    {normalizedStatus === "needs_review" && (
                        <button type="button" className="btn-primary btn--sm" onClick={onApproveReview} disabled={busy}>
                            {localizeText("Approve and Enable", "审核通过并启用", "審核通過並啟用")}
                        </button>
                    )}
                    {!!skill.last_error && !isAgentGuidedWorkflow && (
                        <button
                            type="button"
                            className="btn-secondary btn--sm"
                            onClick={onSelfRepair}
                            disabled={busy || detailActionBusy !== null}
                            title={localizeText(
                                "Run LLM self-repair now (force, skips usage-rate threshold)",
                                "立即用 LLM 尝试自修复（强制，跳过使用率门槛）",
                                "立即用 LLM 嘗試自修復（強制，跳過使用率門檻）",
                            )}
                        >
                            {detailActionBusy === "repair"
                                ? localizeText("Repairing…", "修复中…", "修復中…")
                                : localizeText("Repair now", "立即修复", "立即修復")}
                        </button>
                    )}
                    {(normalizedStatus === "active" || normalizedStatus === "needs_review") && !isAgentGuidedWorkflow && (
                        <button
                            type="button"
                            className="btn-secondary btn--sm"
                            onClick={onOptimize}
                            disabled={busy || detailActionBusy !== null}
                            title={localizeText(
                                "Run LLM optimization now (force, skips auto thresholds and 24h throttle)",
                                "立即用 LLM 尝试优化（强制，跳过自动门槛与 24h 节流）",
                                "立即用 LLM 嘗試優化（強制，跳過自動門檻與 24h 節流）",
                            )}
                        >
                            {detailActionBusy === "optimize"
                                ? localizeText("Optimizing…", "优化中…", "優化中…")
                                : localizeText("Optimize now", "立即优化", "立即優化")}
                        </button>
                    )}
                    <button type="button" className="btn-primary btn--sm" onClick={onRun} disabled={busy || normalizedStatus !== "active"}>
                        {isAgentGuidedWorkflow
                            ? localizeText("Start with AI Agent", "用 AI 助手启动", "用 AI 助手啟動")
                            : localizeText("Run", "运行", "執行")}
                    </button>
                    <button type="button" className="btn-secondary btn--sm" onClick={onEdit} disabled={busy}>
                        {localizeText("Edit", "编辑", "編輯")}
                    </button>
                    <button type="button" className="btn-secondary btn--sm" onClick={onClose} disabled={busy}>
                        {localizeText("Close", "关闭", "關閉")}
                    </button>
                </div>
            </div>
        </div>
    );
}

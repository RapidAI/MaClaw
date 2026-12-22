import { formatMiniAppSkillCount, localizeMiniAppPack, miniAppLabels } from "../../i18n/maclawMiniAppLabels";

type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;

export interface MaclawAppSkillDefinition {
    name: string;
    description: string;
    status: string;
    usage_count?: number;
    success_rate?: number;
    hub_skill_id?: string;
    maclaw_app_count?: number;
    maclaw_app_entry?: string;
}

export function MaclawAppSkillsTab({
    skills,
    loading,
    error,
    busy,
    localizeText,
    onRefresh,
    onOpenAppPanel,
    onOpenMarket,
    onEdit,
    onDelete,
    onUpload,
    uploadingSkill,
}: {
    skills: MaclawAppSkillDefinition[];
    loading: boolean;
    error: string;
    busy: boolean;
    localizeText: LocalizeText;
    onRefresh: () => void;
    onOpenAppPanel?: () => void;
    onOpenMarket: () => void;
    onEdit: (skill: MaclawAppSkillDefinition) => void;
    onDelete: (name: string) => void;
    onUpload: (name: string) => void;
    uploadingSkill: string | null;
}) {
    const statusLabel = (status: string) => {
        switch ((status || "").trim().toLowerCase()) {
            case "active": return localizeText("Active", "启用", "啟用");
            case "disabled": return localizeText("Disabled", "停用", "停用");
            case "needs_setup": return localizeText("Needs Setup", "待配置", "待設定");
            case "needs_review": return localizeText("Needs Review", "待审核", "待審核");
            case "staged": return localizeText("Staged", "待验证", "待驗證");
            case "error": return localizeText("Error", "异常", "異常");
            default: return status || "-";
        }
    };

    const statusTone = (status: string) => {
        switch ((status || "").trim().toLowerCase()) {
            case "active": return "sk-pill--active";
            case "needs_setup":
            case "staged": return "sk-pill--warning";
            case "needs_review": return "sk-pill--info";
            case "error": return "sk-pill--danger";
            default: return "sk-pill--disabled";
        }
    };

    const openPanelLabel = localizeMiniAppPack(localizeText, miniAppLabels.openPanel);
    const skillsHintLabel = localizeMiniAppPack(localizeText, miniAppLabels.skillsHint);
    const definitionColumnLabel = localizeMiniAppPack(localizeText, miniAppLabels.definitionColumn);
    const editSkillLabel = localizeMiniAppPack(localizeText, miniAppLabels.editSkill);
    const noSkillsYetLabel = localizeMiniAppPack(localizeText, miniAppLabels.noSkillsYet);
    const browseMarketSkillsLabel = localizeMiniAppPack(localizeText, miniAppLabels.browseMarketSkills);

    return (
        <div className="sk-tab-section">
            <div className="sk-command-bar">
                <span className="sk-pager__meta">
                    {formatMiniAppSkillCount(skills.length, localizeText)}
                </span>
                <div className="sk-command-bar__actions">
                    <button type="button" className="btn-secondary sk-action-btn" onClick={onRefresh} disabled={loading}>
                        {loading ? localizeText("Refreshing...", "刷新中...", "重新整理中...") : localizeText("Refresh", "刷新", "重新整理")}
                    </button>
                    <button type="button" className="btn-primary sk-action-btn" onClick={onOpenAppPanel} disabled={!onOpenAppPanel}>
                        {openPanelLabel}
                    </button>
                    <button type="button" className="btn-secondary sk-action-btn" onClick={onOpenMarket}>
                        {localizeText("Market", "能力市场", "能力市場")}
                    </button>
                </div>
            </div>
            <div className="sk-info-banner">{skillsHintLabel}</div>

            {loading && <div className="sk-info-banner">{localizeText("Loading...", "加载中...", "載入中...")}</div>}
            {error && <div className="sk-alert">{error}</div>}

            {!loading && skills.length > 0 && (
                <div className="sk-console-section">
                    <div className="sk-extdir-list">
                        {skills.map((skill) => (
                            <div key={skill.name} className="sk-extdir-row">
                                <div className="sk-card__head-body">
                                    <div className="sk-inline-title-row">
                                        <span className="sk-inline-title">{skill.name}</span>
                                        <span className="sk-chip">{skill.maclaw_app_entry || "maclaw.apps.json"}</span>
                                        <span className="sk-pill">{skill.maclaw_app_count || 0} {definitionColumnLabel}</span>
                                        <span className={`sk-pill ${statusTone(skill.status)}`}>{statusLabel(skill.status)}</span>
                                        {skill.hub_skill_id && <span className="sk-pill sk-pill--active">OK</span>}
                                    </div>
                                    <div className="sk-hub-card__meta" title={skill.description || undefined}>{skill.description || "-"}</div>
                                </div>
                                <div className="sk-extdir-row__meta">
                                    <span className="sk-pager__meta">
                                        {(skill.usage_count ?? 0) > 0
                                            ? `${skill.usage_count}${localizeText("x", "次", "次")} / ${Math.round((Number.isFinite(skill.success_rate) ? skill.success_rate! : 0) * 100)}%`
                                            : localizeText("Unused", "未使用", "未使用")}
                                    </span>
                                    <button type="button" className="btn-secondary btn--xs" onClick={() => onEdit(skill)} disabled={busy} title={editSkillLabel}>
                                        {localizeText("Edit", "编辑", "編輯")}
                                    </button>
                                    <button
                                        type="button"
                                        className="btn-secondary btn--xs"
                                        onClick={() => onUpload(skill.name)}
                                        disabled={busy || uploadingSkill === skill.name}
                                    >
                                        {uploadingSkill === skill.name ? localizeText("Uploading...", "上传中...", "上傳中...") : skill.hub_skill_id ? localizeText("Re-upload", "重新上传", "重新上傳") : localizeText("Upload", "上传", "上傳")}
                                    </button>
                                    <button type="button" className="btn-secondary btn-danger btn--xs" onClick={() => onDelete(skill.name)} disabled={busy}>
                                        {localizeText("Delete", "删除", "刪除")}
                                    </button>
                                </div>
                            </div>
                        ))}
                    </div>
                </div>
            )}

            {!loading && skills.length === 0 && !error && (
                <div className="sk-empty">
                    <div className="sk-empty__title">{noSkillsYetLabel}</div>
                    <button type="button" className="btn-secondary sk-action-btn" onClick={onOpenMarket}>
                        {browseMarketSkillsLabel}
                    </button>
                </div>
            )}
        </div>
    );
}

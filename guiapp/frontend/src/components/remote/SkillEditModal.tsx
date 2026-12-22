import { useRef } from "react";
import { useModalEscapeClose } from "./useModalEscapeClose";

type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;

type Props = {
    isConfiguring: boolean;
    isEditing: boolean;
    busy: boolean;
    name: string;
    description: string;
    triggers: string[];
    triggerInput: string;
    stepsYaml: string;
    formError: string;
    localizeText: LocalizeText;
    onNameChange: (value: string) => void;
    onDescriptionChange: (value: string) => void;
    onTriggerInputChange: (value: string) => void;
    onAddTrigger: () => void;
    onRemoveTrigger: (index: number) => void;
    onTriggerKeyDown: (e: React.KeyboardEvent<HTMLInputElement>) => void;
    onStepsYamlChange: (value: string) => void;
    onSubmit: () => void;
    onClose: () => void;
};

export function SkillEditModal({
    isConfiguring,
    isEditing,
    busy,
    name,
    description,
    triggers,
    triggerInput,
    stepsYaml,
    formError,
    localizeText,
    onNameChange,
    onDescriptionChange,
    onTriggerInputChange,
    onAddTrigger,
    onRemoveTrigger,
    onTriggerKeyDown,
    onStepsYamlChange,
    onSubmit,
    onClose,
}: Props) {
    const backdropMouseDownRef = useRef(false);
    useModalEscapeClose(true, onClose, busy);
    const title = isConfiguring
        ? localizeText("Configure Skill", "配置 Skill", "設定 Skill")
        : isEditing
            ? localizeText("Edit Skill", "编辑 Skill", "編輯 Skill")
            : localizeText("New Skill", "新建 Skill", "新建 Skill");

    return (
        <div
            className="modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label={title}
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
            <div className="modal-content sk-modal sk-modal--sm" onClick={(e) => e.stopPropagation()}>
                <div className="modal-header">
                    <h3 className="sk-modal__header-title">{title}</h3>
                    <button type="button" className="btn-close sk-modal__close" onClick={onClose} disabled={busy} aria-label={localizeText("Close", "关闭", "關閉")}>
                        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M18 6 6 18" />
                            <path d="m6 6 12 12" />
                        </svg>
                    </button>
                </div>
                <div className="modal-body sk-tab-section">
                    <div className="form-group sk-form-group">
                        <label className="form-label">{localizeText("Name", "名称", "名稱")}</label>
                        <input
                            className="form-input"
                            value={name}
                            onChange={(e) => onNameChange(e.target.value)}
                            placeholder="skill-name"
                            disabled={isEditing}
                            spellCheck={false}
                        />
                    </div>
                    <div className="form-group sk-form-group">
                        <label className="form-label">{localizeText("Description", "描述", "描述")}</label>
                        <input
                            className="form-input"
                            value={description}
                            onChange={(e) => onDescriptionChange(e.target.value)}
                            placeholder={localizeText("Skill description", "Skill 功能描述", "Skill 功能描述")}
                            spellCheck={false}
                        />
                    </div>
                    <div className="form-group sk-form-group">
                        <label className="form-label">{localizeText("Triggers", "触发短语", "觸發短語")}</label>
                        {triggers.length > 0 && (
                            <div className="sk-trigger-list">
                                {triggers.map((t, i) => (
                                    <button
                                        type="button"
                                        key={`${t}-${i}`}
                                        className="sk-trigger-chip sk-trigger-chip--removable"
                                        onClick={() => onRemoveTrigger(i)}
                                        title={localizeText("Click to remove", "点击移除", "點擊移除")}
                                    >
                                        <span>{t}</span>
                                        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                            <path d="M18 6 6 18" />
                                            <path d="m6 6 12 12" />
                                        </svg>
                                    </button>
                                ))}
                            </div>
                        )}
                        <div className="sk-extdir-bar">
                            <input
                                className="form-input sk-extdir-bar__input"
                                value={triggerInput}
                                onChange={(e) => onTriggerInputChange(e.target.value)}
                                onKeyDown={onTriggerKeyDown}
                                placeholder={localizeText("Type and press Enter to add", "输入后按 Enter 添加", "輸入後按 Enter 添加")}
                                spellCheck={false}
                            />
                            <button type="button" className="btn-secondary btn--sm" onClick={onAddTrigger}>
                                {localizeText("Add", "添加", "添加")}
                            </button>
                        </div>
                    </div>
                    <div className="form-group sk-form-group">
                        <label className="form-label">{localizeText("Steps (YAML)", "操作步骤 (YAML)", "操作步驟 (YAML)")}</label>
                        <textarea
                            className="form-input sk-yaml-textarea"
                            value={stepsYaml}
                            onChange={(e) => onStepsYamlChange(e.target.value)}
                            placeholder={'- action: "bash"\n  params:\n    command: "echo hello"\n  on_error: "stop"'}
                            spellCheck={false}
                        />
                    </div>
                    {formError && <div className="sk-alert">{formError}</div>}
                </div>
                <div className="modal-footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={busy}>
                        {localizeText("Cancel", "取消", "取消")}
                    </button>
                    <button type="button" className="btn-primary btn--sm" onClick={onSubmit} disabled={busy}>
                        {busy
                            ? localizeText("Submitting...", "提交中...", "提交中...")
                            : isConfiguring
                                ? localizeText("Save and enable", "保存并启用", "儲存並啟用")
                                : isEditing
                                    ? localizeText("Save", "保存", "儲存")
                                    : localizeText("Create", "创建", "建立")}
                    </button>
                </div>
            </div>
        </div>
    );
}

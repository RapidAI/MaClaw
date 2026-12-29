import { useMemo, useState } from "react";
import type { Theme } from "../aiAssistantPanelTheme";
import { localizedStyleLabel, localizedStyleSummary, type PPTStyleChoiceOption } from "../pptStyleChoice";
import { TaskConfigIcon } from "./taskConfigIcons";
import { TaskConfigPopoverShell, popoverItemKeyDown, popoverSearchInputStyle } from "./TaskConfigPopoverShell";
import { popoverHeadStyle, popoverItemStyle, popoverListStyle, popoverSepStyle, popoverStatusLineStyle } from "./taskConfigPopoverStyles";
import { tailText } from "../../../i18n/mnTail";

export interface PPTTemplatePickerPopoverProps {
    anchor: HTMLElement | null;
    theme: Theme;
    lang?: string;
    templates: PPTStyleChoiceOption[];
    selectedTemplateId: string | null;
    onSelect: (id: string | null, name: string | null) => void;
    /** 自定义模板改名回调；缺省时不展示改名入口。 */
    onRename?: (id: string, label: string) => void | Promise<void>;
    onClose: () => void;
}

/** PPT 模板弹层。顶部为「自动推荐（按用途）」，随后列出自定义/导入模板与内置模板。 */
export function PPTTemplatePickerPopover({
    anchor,
    theme: t,
    lang,
    templates,
    selectedTemplateId,
    onSelect,
    onRename,
    onClose,
}: PPTTemplatePickerPopoverProps) {
    const [query, setQuery] = useState("");
    const [renamingId, setRenamingId] = useState<string | null>(null);
    const [renameDraft, setRenameDraft] = useState("");
    const [renameSaving, setRenameSaving] = useState(false);
    const [renameError, setRenameError] = useState("");
    const effectiveLang = lang || "zh-Hans";
    const q = query.trim().toLowerCase();
    const selectedId = String(selectedTemplateId || "").trim();

    const autoLabel = tailText(effectiveLang, "Auto (by topic)", "自动推荐");
    const autoDesc = tailText(
        effectiveLang,
        "Pick a matching template automatically from your request",
        "按任务用途自动推荐合适模板",
    );

    const { showAuto, customTemplates, builtinTemplates } = useMemo(() => {
        const matchesAuto = !q || `${autoLabel} ${autoDesc} auto 默认 自动`.toLowerCase().includes(q);
        const filtered = !q
            ? templates
            : templates.filter((item) => {
                const haystack = [
                    item.id,
                    item.label,
                    item.label_en,
                    item.label_hant,
                    item.summary,
                    item.summary_en,
                    item.summary_hant,
                    ...(item.keywords || []),
                ]
                    .filter(Boolean)
                    .join(" ")
                    .toLowerCase();
                return haystack.includes(q);
            });
        return {
            showAuto: matchesAuto,
            customTemplates: filtered.filter((item) => item.builtin === false),
            builtinTemplates: filtered.filter((item) => item.builtin !== false),
        };
    }, [templates, q, autoLabel, autoDesc]);

    const cancelRename = () => {
        setRenamingId(null);
        setRenameDraft("");
        setRenameError("");
    };

    const commitRename = async (id: string) => {
        if (!onRename || renameSaving) return;
        const nextLabel = renameDraft.trim();
        if (!nextLabel) {
            setRenameError(tailText(effectiveLang, "Enter a template name", "请输入模板名称"));
            return;
        }
        const current = templates.find((item) => item.id === id);
        if (current && current.label.trim() === nextLabel) {
            cancelRename();
            return;
        }
        setRenameSaving(true);
        setRenameError("");
        try {
            await onRename(id, nextLabel);
            setRenamingId(null);
            setRenameDraft("");
        } catch (err) {
            setRenameError(err instanceof Error ? err.message : String(err || tailText(effectiveLang, "Rename failed", "改名失败")));
        } finally {
            setRenameSaving(false);
        }
    };

    const renderTemplateItem = (template: PPTStyleChoiceOption) => {
        const label = localizedStyleLabel(template, effectiveLang);
        const summary = localizedStyleSummary(template, effectiveLang);
        const selected = template.id === selectedId;
        const v = popoverItemStyle(t, { selected });
        const accentHex = template.accent ? `#${template.accent.replace(/^#/, "")}` : "";
        const isCustom = template.builtin === false;
        const isRenaming = isCustom && renamingId === template.id;

        if (isRenaming) {
            return (
                <form
                    key={template.id}
                    data-testid={`ppt-template-rename-form-${template.id}`}
                    style={{
                        ...v.item,
                        cursor: "default",
                        gap: 6,
                    }}
                    onSubmit={(e) => {
                        e.preventDefault();
                        void commitRename(template.id);
                    }}
                >
                    <input
                        type="text"
                        data-testid={`ppt-template-rename-input-${template.id}`}
                        aria-label={tailText(effectiveLang, "Template name", "模板名称")}
                        value={renameDraft}
                        maxLength={16}
                        autoFocus
                        disabled={renameSaving}
                        onChange={(e) => {
                            setRenameDraft(e.currentTarget.value);
                            if (renameError) setRenameError("");
                        }}
                        onKeyDown={(e) => {
                            if (e.key === "Enter" && (e.nativeEvent.isComposing || e.keyCode === 229)) {
                                e.preventDefault();
                            }
                        }}
                        style={{
                            flex: 1,
                            minWidth: 0,
                            height: 28,
                            padding: "0 8px",
                            borderRadius: 6,
                            border: `1px solid ${t.fieldBorder}`,
                            background: t.fieldBg,
                            color: t.text,
                            fontSize: 13,
                            outline: "none",
                        }}
                    />
                    <button
                        type="submit"
                        disabled={renameSaving || !renameDraft.trim()}
                        style={{
                            border: "none",
                            borderRadius: 6,
                            padding: "4px 9px",
                            fontSize: 12,
                            fontWeight: 600,
                            background: t.btnColor,
                            color: "#ffffff",
                            cursor: renameSaving || !renameDraft.trim() ? "not-allowed" : "pointer",
                            opacity: renameSaving || !renameDraft.trim() ? 0.55 : 1,
                            flexShrink: 0,
                        }}
                    >
                        {tailText(effectiveLang, "Save", "保存")}
                    </button>
                    <button
                        type="button"
                        disabled={renameSaving}
                        onClick={cancelRename}
                        style={{
                            border: `1px solid ${t.fieldBorder}`,
                            borderRadius: 6,
                            padding: "4px 8px",
                            fontSize: 12,
                            background: "transparent",
                            color: t.textMuted,
                            cursor: renameSaving ? "not-allowed" : "pointer",
                            flexShrink: 0,
                        }}
                    >
                        {tailText(effectiveLang, "Cancel", "取消")}
                    </button>
                </form>
            );
        }

        return (
            <div
                key={template.id}
                role="button"
                tabIndex={0}
                data-testid={`ppt-template-item-${template.id}`}
                className="mc-taskcfg-item"
                style={v.item}
                onClick={() => onSelect(template.id, label)}
                onKeyDown={popoverItemKeyDown(() => onSelect(template.id, label))}
                title={summary || label}
            >
                <span style={v.icon}>
                    {accentHex ? (
                        <span
                            aria-hidden="true"
                            style={{
                                width: 12,
                                height: 12,
                                borderRadius: 999,
                                background: accentHex,
                                boxShadow: "inset 0 0 0 1px rgba(0, 0, 0, 0.12)",
                            }}
                        />
                    ) : (
                        <TaskConfigIcon name="grid" size={15} />
                    )}
                </span>
                <span style={v.meta}>
                    {label}
                    {summary ? (
                        <span style={{ ...v.desc, display: "block" }}>{summary}</span>
                    ) : null}
                </span>
                {isCustom && (
                    <span style={v.badge}>{tailText(effectiveLang, "Custom", "自定义")}</span>
                )}
                {isCustom && onRename && (
                    <button
                        type="button"
                        data-testid={`ppt-template-rename-btn-${template.id}`}
                        aria-label={tailText(effectiveLang, `Rename ${label}`, `重命名 ${label}`)}
                        onClick={(e) => {
                            e.stopPropagation();
                            setRenameError("");
                            setRenamingId(template.id);
                            setRenameDraft(template.label || label);
                        }}
                        onKeyDown={(e) => e.stopPropagation()}
                        style={{
                            border: "none",
                            background: "transparent",
                            color: t.textMuted,
                            fontSize: 12,
                            padding: "2px 6px",
                            borderRadius: 6,
                            cursor: "pointer",
                            flexShrink: 0,
                        }}
                    >
                        {tailText(effectiveLang, "Rename", "改名")}
                    </button>
                )}
                {selected && <TaskConfigIcon name="check" size={14} />}
            </div>
        );
    };

    const totalVisible = (showAuto ? 1 : 0) + customTemplates.length + builtinTemplates.length;

    return (
        <TaskConfigPopoverShell
            anchor={anchor}
            theme={t}
            onClose={onClose}
            onEscape={() => {
                if (!renamingId) return false;
                cancelRename();
                return true;
            }}
            width={440}
            data-testid="task-config-popover-ppt-template"
        >
            <div style={popoverHeadStyle()}>
                <input
                    value={query}
                    onChange={(e) => setQuery(e.currentTarget.value)}
                    placeholder={tailText(effectiveLang, "Search PPT templates", "搜索 PPT 模板")}
                    aria-label={tailText(effectiveLang, "Search PPT templates", "搜索 PPT 模板")}
                    style={popoverSearchInputStyle(t)}
                    autoFocus
                />
            </div>
            {renameError ? (
                <div role="alert" style={popoverStatusLineStyle(t, { error: true, small: true })}>
                    {renameError}
                </div>
            ) : null}
            <div style={popoverListStyle()}>
                {showAuto && (() => {
                    const selected = !selectedId;
                    const v = popoverItemStyle(t, { selected });
                    return (
                        <div
                            role="button"
                            tabIndex={0}
                            data-testid="ppt-template-item-auto"
                            className="mc-taskcfg-item"
                            style={v.item}
                            onClick={() => onSelect(null, null)}
                            onKeyDown={popoverItemKeyDown(() => onSelect(null, null))}
                            title={autoDesc}
                        >
                            <span style={v.icon}><TaskConfigIcon name="spark" size={15} /></span>
                            <span style={v.meta}>
                                {autoLabel}
                                <span style={{ ...v.desc, display: "block" }}>{autoDesc}</span>
                            </span>
                            {selected && <TaskConfigIcon name="check" size={14} />}
                        </div>
                    );
                })()}
                {customTemplates.length > 0 && (
                    <>
                        {showAuto && <div style={popoverSepStyle(t)} />}
                        {customTemplates.map(renderTemplateItem)}
                    </>
                )}
                {builtinTemplates.length > 0 && (
                    <>
                        {(showAuto || customTemplates.length > 0) && <div style={popoverSepStyle(t)} />}
                        {builtinTemplates.map(renderTemplateItem)}
                    </>
                )}
                {totalVisible === 0 && (
                    <div style={{ padding: "10px", fontSize: 12.5, color: t.textMuted }}>
                        {tailText(effectiveLang, "No matching template", "没有匹配的模板")}
                    </div>
                )}
            </div>
        </TaskConfigPopoverShell>
    );
}

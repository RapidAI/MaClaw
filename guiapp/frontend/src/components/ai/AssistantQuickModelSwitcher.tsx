/**
 * Chip that opens the provider and model picker. Used in the assistant
 * composer toolbar (the gap before send) and, by default, the quick-settings bar.
 */
import { memo, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { AssistantQuickModelMenuPopover } from "./AssistantQuickModelMenuPopover";
import {
    modelIdsEqual,
    resolveQuickModelList,
    resolveQuickModelMenuSections,
} from "./assistantQuickModelMenu";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import type { SidebarLLMProviderSummary } from "../../types/appShell";
import { capabilityBandName, capabilityModelMenuLabel, capabilityMultiplierFor } from "../../utils/capabilityModelLabel";
import { presetProviderDisplayName } from "../remote/presetProviderLabel";
import type { AIExecutionProfile } from "./AITabTypes";

const EMPTY_PROVIDERS: SidebarLLMProviderSummary[] = [];

export type AssistantQuickModelSwitcherProps = {
    lang: string;
    theme: Theme;
    active?: boolean;
    availableProviders?: SidebarLLMProviderSummary[];
    currentModel?: string;
    modelOptions?: string[];
    modelMultipliers?: Record<string, number>;
    modelsLoading?: boolean;
    onSwitchProvider?: (providerID: string) => void;
    onSwitchModel?: (modelId: string) => void;
    onOpenModelMenu?: () => void;
    onDismissModelMenu?: () => void;
    activeProfile?: AIExecutionProfile;
    codingInheritsAssistant?: boolean;
    providerSelectionPending?: boolean;
    profileSavePending?: boolean;
    onOpenLLMSettings?: () => void;
    /** Trailing action in the provider list; opens LLM provider management. */
    onAddCustomModel?: () => void;
    chipTestId?: string;
    /** Replaces the whole chip label. Used by the open-task chip. */
    labelOverride?: string;
    titleOverride?: string;
    /** Task chip: clear the pin and follow 模型分配. Omit it on the global chip. */
    onFollowAssignment?: () => void;
    followsAssignment?: boolean;
    /**
     * Overrides the root follow row's label. The task chip says 使用模型分配
     * (or 与编码相同 beside a coding section); a host with different follow
     * semantics — the cloud chip's follow is the 官方模型 reset — supplies
     * its own wording.
     */
    followAssignmentLabel?: string;
    /**
     * Overrides the coding section's follow row label (default 使用模型分配).
     * The cloud coding chip's follow drops the 编码 slot, so it says
     * 与审查相同.
     */
    codingFollowLabel?: string;
    /**
     * Coding tasks only. Adds an 编码 section inside this same menu.
     * Chat and the global assignment chip leave it unset.
     */
    codingSection?: {
        follows: boolean;
        /**
         * The coding pair equals the review pair. The advisor runs on the
         * review slot, so it cannot add a second view in this configuration.
         */
        sameAsReview?: boolean;
        providerId: string;
        providerName: string;
        model: string;
        modelOptions: string[];
        modelsLoading?: boolean;
        providers: SidebarLLMProviderSummary[];
        onFollow: () => void;
        onSwitchProvider: (providerID: string) => void;
        onSwitchModel: (modelId: string) => void;
    };
};

export const AssistantQuickModelSwitcher = memo(function AssistantQuickModelSwitcher({
    lang,
    theme: t,
    active = true,
    availableProviders,
    currentModel,
    modelOptions,
    modelMultipliers,
    modelsLoading,
    onSwitchProvider,
    onSwitchModel,
    onOpenModelMenu,
    onDismissModelMenu,
    activeProfile = "assistant",
    codingInheritsAssistant = false,
    providerSelectionPending = false,
    profileSavePending = false,
    onOpenLLMSettings,
    onAddCustomModel,
    chipTestId = "qs-model-chip",
    labelOverride,
    titleOverride,
    onFollowAssignment,
    followsAssignment = false,
    followAssignmentLabel: followAssignmentLabelOverride,
    codingFollowLabel: codingFollowLabelOverride,
    codingSection,
}: AssistantQuickModelSwitcherProps) {
    const tr = useCallback(
        (en: string, zh: string, zhHant: string = zh) => localizeText(lang, en, zh, zhHant),
        [lang],
    );
    const [menuOpen, setMenuOpen] = useState(false);
    const menuOpenRef = useRef(false);
    menuOpenRef.current = menuOpen;
    const dismissRef = useRef(onDismissModelMenu);
    dismissRef.current = onDismissModelMenu;
    const savePendingRef = useRef(profileSavePending);
    savePendingRef.current = profileSavePending;
    const modelChipRef = useRef<HTMLButtonElement | null>(null);
    const [modelChipEl, setModelChipEl] = useState<HTMLButtonElement | null>(null);
    const setModelChipRef = useCallback((el: HTMLButtonElement | null) => {
        modelChipRef.current = el;
        setModelChipEl(el);
    }, []);

    const providers = availableProviders ?? EMPTY_PROVIDERS;
    const modelList = useMemo(() => resolveQuickModelList(modelOptions, currentModel), [modelOptions, currentModel]);
    const { currentProvider, switchableProviders, showProviders, showModels } = useMemo(
        () => resolveQuickModelMenuSections({
            providers,
            modelList,
            currentModel,
            modelsLoading,
            hasSwitchModel: !!onSwitchModel,
        }),
        [providers, modelList, currentModel, modelsLoading, onSwitchModel],
    );
    const codingProviders = useMemo(() => {
        if (!codingSection) return EMPTY_PROVIDERS;
        const id = String(codingSection.providerId || "").trim();
        const list = codingSection.providers?.length ? codingSection.providers : providers;
        if (!id) return list;
        const index = list.findIndex((item) => item.id === id);
        if (index <= 0) return list;
        const next = list.slice();
        const [picked] = next.splice(index, 1);
        next.unshift(picked);
        return next;
    }, [codingSection, providers]);
    const codingModelList = useMemo(
        () => codingSection ? resolveQuickModelList(codingSection.modelOptions, codingSection.model) : [],
        [codingSection],
    );
    const codingMenu = useMemo(
        () => codingSection ? resolveQuickModelMenuSections({
            providers: codingProviders,
            modelList: codingModelList,
            currentModel: codingSection.model,
            modelsLoading: codingSection.modelsLoading,
            hasSwitchModel: !!codingSection.onSwitchModel,
        }) : null,
        [codingModelList, codingProviders, codingSection],
    );
    const isReadOnlyFollowingCoding = activeProfile === "coding" && codingInheritsAssistant;
    const hasModelMenu = activeProfile !== "none" && (isReadOnlyFollowingCoding || !!(onSwitchProvider || onSwitchModel))
        && (providers.length > 0 || modelList.length > 0 || !!String(currentModel || "").trim());
    const selectedModel = String(currentModel || "").trim();
    const showCapabilityFee = currentProvider?.isHubService === true;
    const selectedModelLabel = selectedModel
        ? capabilityModelMenuLabel(selectedModel, capabilityMultiplierFor(selectedModel, modelMultipliers), showCapabilityFee)
        : "";
    // The follow line names the model the rows already show. A fee badge stays
    // on those rows; a non-official id stays whole.
    const reviewBand = capabilityBandName(selectedModel);
    const reviewModelText = reviewBand && selectedModelLabel.startsWith(`${reviewBand} `)
        ? reviewBand
        : (selectedModelLabel || selectedModel);
    const roleLabel = activeProfile === "coding"
        ? tr("Coding", "编程", "編程")
        : tr("Chat", "会话", "會話");
    const providerName = presetProviderDisplayName(lang, currentProvider?.name);
    const modelPart = selectedModelLabel || (providerName ? "" : tr("Model", "模型", "模型"));
    const normalModelChipLabel = isReadOnlyFollowingCoding
        ? `${tr("Coding · Follows chat", "编程 · 跟随会话", "編程 · 跟隨會話")}${selectedModelLabel ? ` · ${selectedModelLabel}` : ""}`
        : [roleLabel, providerName, modelPart].filter(Boolean).join(" · ");
    const modelChipLabel = labelOverride
        ? labelOverride
        : providerSelectionPending && !isReadOnlyFollowingCoding
        ? `${roleLabel} · ${providerName || tr("Provider", "服务商", "服務商")} · ${tr("choose model", "选择模型", "選擇模型")}`
        : normalModelChipLabel;

    const closeModelMenu = useCallback(() => {
        setMenuOpen(false);
        if (!profileSavePending) onDismissModelMenu?.();
        modelChipRef.current?.focus();
    }, [onDismissModelMenu, profileSavePending]);

    useEffect(() => {
        if (menuOpen && (!active || !hasModelMenu)) {
            setMenuOpen(false);
            if (!profileSavePending) onDismissModelMenu?.();
        }
    }, [active, hasModelMenu, menuOpen, onDismissModelMenu, profileSavePending]);

    // Welcome, chat, and VE each mount their own chip. Leaving a view while the
    // menu is open must drop the staged provider; otherwise the next chip opens
    // already pointing at a choice the user never confirmed.
    useEffect(() => {
        return () => {
            if (menuOpenRef.current && !savePendingRef.current) dismissRef.current?.();
        };
    }, []);

    const openModelMenu = useCallback(() => {
        if (profileSavePending) return;
        if (isReadOnlyFollowingCoding) {
            onOpenLLMSettings?.();
            return;
        }
        if (menuOpen) {
            setMenuOpen(false);
            onDismissModelMenu?.();
            return;
        }
        setMenuOpen(true);
        onOpenModelMenu?.();
    }, [isReadOnlyFollowingCoding, menuOpen, onDismissModelMenu, onOpenLLMSettings, onOpenModelMenu, profileSavePending]);

    const handleSelectProvider = useCallback((name: string) => {
        if (profileSavePending) return;
        onSwitchProvider?.(name);
    }, [onSwitchProvider, profileSavePending]);

    const handleSelectModel = useCallback((modelId: string) => {
        const next = String(modelId || "").trim();
        if (!next) return;
        // A provider switch may still be saving. Forward the model anyway so
        // it replaces that default once the first write finishes, and keep the
        // menu from dismissing the in-flight choice.
        if (profileSavePending) {
            setMenuOpen(false);
            onSwitchModel?.(next);
            return;
        }
        closeModelMenu();
        if (modelIdsEqual(next, currentModel)) return;
        onSwitchModel?.(next);
    }, [closeModelMenu, currentModel, onSwitchModel, profileSavePending]);

    // Not a selection: the menu closes and the host navigates away (LLM
    // settings → provider management), so any staged provider draft is dropped
    // exactly like the unmount cleanup would.
    const handleFollowAssignment = useCallback(() => {
        if (profileSavePending) return;
        closeModelMenu();
        onFollowAssignment?.();
    }, [closeModelMenu, onFollowAssignment, profileSavePending]);

    const handleCodingFollow = useCallback(() => {
        if (profileSavePending) return;
        closeModelMenu();
        codingSection?.onFollow();
    }, [closeModelMenu, codingSection, profileSavePending]);

    const handleCodingProvider = useCallback((providerID: string) => {
        if (profileSavePending) return;
        codingSection?.onSwitchProvider(providerID);
    }, [codingSection, profileSavePending]);

    const handleCodingModel = useCallback((modelId: string) => {
        const next = String(modelId || "").trim();
        if (!next) return;
        if (profileSavePending) {
            setMenuOpen(false);
            codingSection?.onSwitchModel(next);
            return;
        }
        closeModelMenu();
        if (modelIdsEqual(next, codingSection?.model)) return;
        codingSection?.onSwitchModel(next);
    }, [closeModelMenu, codingSection, profileSavePending]);

    const handleAddCustomModel = useCallback(() => {
        if (profileSavePending) return;
        closeModelMenu();
        onAddCustomModel?.();
    }, [closeModelMenu, onAddCustomModel, profileSavePending]);

    const modelChipStyle = useMemo((): CSSProperties => ({
        display: "inline-flex",
        alignItems: "center",
        gap: 5,
        maxWidth: 220,
        padding: "2px 10px",
        borderRadius: 999,
        fontSize: 11,
        fontWeight: 600,
        lineHeight: 1.2,
        cursor: profileSavePending ? "default" : "pointer",
        userSelect: "none",
        border: `1px solid ${t.titleBarBorder}`,
        background: t.fieldBg,
        color: t.promptColor,
        flexShrink: 1,
        minWidth: 0,
        height: 24,
        transition: "border-color 120ms ease, background-color 120ms ease",
    }), [profileSavePending, t.fieldBg, t.promptColor, t.titleBarBorder]);

    if (!hasModelMenu) return null;

    return (
        // Flex, not block: an inline-flex chip on a block wrapper picks up the
        // parent's descender, so the chip sat ~3px below the composer toolbar's
        // icon buttons and inflated the 28px control row to 34px.
        <div className="aqs-model-wrap" style={{ display: "flex", alignItems: "center", minWidth: 0, maxWidth: "100%" }}>
            <button
                type="button"
                ref={setModelChipRef}
                className="mc-composer-model-chip"
                data-testid={chipTestId}
                onClick={openModelMenu}
                disabled={profileSavePending}
                aria-expanded={isReadOnlyFollowingCoding ? undefined : menuOpen}
                aria-haspopup={isReadOnlyFollowingCoding ? undefined : "listbox"}
                style={modelChipStyle}
                title={titleOverride
                    ? titleOverride
                    : isReadOnlyFollowingCoding
                    ? tr("View coding model settings", "查看编程模型设置", "檢視編程模型設定")
                    : tr("Switch model or provider", "切换模型或服务商", "切換模型或服務商")}
            >
                <span className="aqs-model-label">{modelChipLabel}</span>
                <svg
                    width="7"
                    height="7"
                    viewBox="0 0 8 8"
                    aria-hidden="true"
                    focusable="false"
                    style={{ transform: menuOpen ? "rotate(180deg)" : "none", transition: "transform 120ms ease", opacity: 0.75, flexShrink: 0 }}
                >
                    <path d="M1 3l3 3 3-3" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
                </svg>
            </button>
            {!isReadOnlyFollowingCoding && (
                <AssistantQuickModelMenuPopover
                    open={menuOpen}
                    anchorEl={modelChipEl}
                    theme={t}
                    listLabel={tr("Select provider or model", "选择服务商或模型", "選擇服務商或模型")}
                    rootListLabel={codingSection ? tr("Select coding or review model", "选择编码或审查模型", "選擇編碼或審查模型") : undefined}
                    providersLabel={tr("Providers", "服务商", "服務商")}
                    modelsLabel={tr("Models", "模型", "模型")}
                    loadingModelsLabel={tr("Models (loading…)", "模型（加载中…）", "模型（載入中…）")}
                    emptyModelsLabel={tr("No models listed", "暂无模型列表", "暫無模型列表")}
                    loadingModelsHint={tr("Loading models…", "正在加载模型…", "正在載入模型…")}
                    currentProvider={currentProvider}
                    switchableProviders={switchableProviders}
                    showProviders={showProviders}
                    showModels={showModels}
                    modelList={modelList}
                    modelMultipliers={modelMultipliers}
                    showCapabilityDefaults={showCapabilityFee}
                    lang={lang}
                    currentModel={currentModel}
                    modelsLoading={modelsLoading}
                    addCustomModelLabel={tr("Add custom model", "添加自定义模型", "新增自訂模型")}
                    // Hosts without a deep link must see no entry at all, so the
                    // wrapper handler is forwarded only when one exists.
                    onAddCustomModel={onAddCustomModel ? handleAddCustomModel : undefined}
                    onSelectProvider={handleSelectProvider}
                    onSelectModel={handleSelectModel}
                    onClose={closeModelMenu}
                    // A coding task's review slot follows the coding model, so
                    // the review follow row reads 与编码相同 there; a chat
                    // task keeps the assignment wording. A host with its own
                    // follow semantics (the cloud chip resets to the 官方
                    // model) supplies the label itself.
                    followAssignmentLabel={followAssignmentLabelOverride
                        ? followAssignmentLabelOverride
                        : codingSection
                        ? tr("Same as coding", "与编码相同", "與編碼相同")
                        : tr("Use model assignment", "使用模型分配", "使用模型分配")}
                    onFollowAssignment={onFollowAssignment ? handleFollowAssignment : undefined}
                    followsAssignment={followsAssignment}
                    codingSection={codingSection && codingMenu ? {
                        reviewLabel: tr("Review", "审查", "審查"),
                        sectionLabel: tr("Coding", "编码", "編碼"),
                        reviewMenuLabel: tr("Review model", "审查模型", "審查模型"),
                        codingMenuLabel: tr("Coding model", "编码模型", "編碼模型"),
                        // The coding level's follow row clears the coding pin
                        // so the slot uses the 模型分配's coding model. Coding
                        // is the base; there is no same-as-review pin.
                        followLabel: codingFollowLabelOverride
                            ? codingFollowLabelOverride
                            : tr("Use model assignment", "使用模型分配", "使用模型分配"),
                        followDetail: reviewModelText ? [providerName, reviewModelText].filter(Boolean).join(" · ") : "",
                        follows: codingSection.follows,
                        sameAsReview: codingSection.sameAsReview === true,
                        sameAsReviewHint: codingSection.sameAsReview === true
                            ? tr(
                                "Review and coding models are the same: the advisor cannot add an independent view",
                                "审查模型与编码模型相同时，无法提供独立视角",
                                "審查模型與編碼模型相同時，無法提供獨立視角",
                            )
                            : "",
                        currentProvider: codingMenu.currentProvider,
                        switchableProviders: codingMenu.switchableProviders,
                        showProviders: codingMenu.showProviders,
                        showModels: codingMenu.showModels,
                        modelList: codingModelList,
                        currentModel: codingSection.model,
                        modelsLoading: codingSection.modelsLoading,
                        showCapabilityDefaults: codingMenu.currentProvider?.isHubService === true,
                        onFollow: handleCodingFollow,
                        onSelectProvider: handleCodingProvider,
                        onSelectModel: handleCodingModel,
                    } : undefined}
                />
            )}
        </div>
    );
});

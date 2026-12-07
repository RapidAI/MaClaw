/**
 * Fixed-position model/provider picker popover for the assistant model chip
 * (composer toolbar and quick-settings bar, both via AssistantQuickModelSwitcher).
 * Portaled to document.body so parent overflow cannot clip it.
 */
import {
    memo,
    useCallback,
    useEffect,
    useId,
    useLayoutEffect,
    useMemo,
    useRef,
    useState,
    type CSSProperties,
    type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import { createPortal } from "react-dom";
import {
    computeProviderDropdownPos,
    providerDropdownPosEqual,
    type ProviderDropdownPos,
} from "../layout/sidebarProviderDropdownPos";
import { modelIdsEqual } from "./assistantQuickModelMenu";
import type { Theme } from "./aiAssistantPanelTheme";
import type { SidebarLLMProviderSummary } from "../../types/appShell";
import { capabilityBandName, capabilityModelMenuLabel, capabilityMultiplierFor, orderCapabilityModels } from "../../utils/capabilityModelLabel";
import { presetProviderDisplayName } from "../remote/presetProviderLabel";

const MENU_MIN_WIDTH = 200;
const MENU_MAX_WIDTH = 324;

type MenuAction =
    | { kind: "follow" }
    | { kind: "provider"; id: string }
    | { kind: "model"; id: string }
    | { kind: "add-custom" }
    | { kind: "coding-follow" }
    | { kind: "coding-provider"; id: string }
    | { kind: "coding-model"; id: string }
    // First-level rows of a coding task: open one role's picker.
    | { kind: "open-review" }
    | { kind: "open-coding" };

/**
 * Coding tasks only. The menu is two-level: the first level lists
 * 审查模型/编码模型 and each opens this role's provider/model rows.
 */
export type AssistantQuickModelCodingSection = {
    reviewLabel: string;
    sectionLabel: string;
    /** First-level row labels (审查模型 / 编码模型). */
    reviewMenuLabel?: string;
    codingMenuLabel?: string;
    followLabel: string;
    /** Review pair this row applies, shown under the label. */
    followDetail?: string;
    follows: boolean;
    /**
     * The coding pair equals the review pair. The advisor runs on the review
     * slot, so it cannot add a second view in this configuration.
     */
    sameAsReview?: boolean;
    /** Advisory line shown under the coding role row. */
    sameAsReviewHint?: string;
    currentProvider: SidebarLLMProviderSummary | null;
    switchableProviders: SidebarLLMProviderSummary[];
    showProviders: boolean;
    showModels: boolean;
    modelList: string[];
    currentModel?: string;
    modelsLoading?: boolean;
    showCapabilityDefaults?: boolean;
    onFollow: () => void;
    onSelectProvider: (providerID: string) => void;
    onSelectModel: (modelId: string) => void;
};

export type AssistantQuickModelMenuPopoverProps = {
    open: boolean;
    anchorEl: HTMLElement | null;
    theme: Theme;
    listLabel: string;
    /** Coding first level (审查模型/编码模型 rows); falls back to listLabel. */
    rootListLabel?: string;
    providersLabel: string;
    modelsLabel: string;
    loadingModelsLabel: string;
    emptyModelsLabel: string;
    loadingModelsHint: string;
    /** Trailing action under the provider list; opens LLM provider management. */
    addCustomModelLabel?: string;
    onAddCustomModel?: () => void;
    currentProvider: SidebarLLMProviderSummary | null;
    switchableProviders: SidebarLLMProviderSummary[];
    showProviders: boolean;
    showModels: boolean;
    modelList: string[];
    modelMultipliers?: Record<string, number>;
    /** Invent auto/low/mid/high fee defaults. Hub catalogs only. */
    showCapabilityDefaults?: boolean;
    currentModel?: string;
    modelsLoading?: boolean;
    lang?: string;
    /** Stable provider id (legacy callers may supply a display name as fallback). */
    onSelectProvider: (providerID: string) => void;
    onSelectModel: (modelId: string) => void;
    onClose: () => void;
    /** Task chip only. Absent on the global assignment chip, so its indexes stay put. */
    followAssignmentLabel?: string;
    onFollowAssignment?: () => void;
    followsAssignment?: boolean;
    /** Present only for a coding task. The session menu leaves this unset. */
    codingSection?: AssistantQuickModelCodingSection;
};

const labelStyleBase: CSSProperties = {
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
};

const checkColStyle: CSSProperties = {
    width: 12,
    flexShrink: 0,
    textAlign: "center",
    opacity: 0.7,
};

function buildReviewActions(
    showFollow: boolean,
    showProviders: boolean,
    switchableProviders: SidebarLLMProviderSummary[],
    showModels: boolean,
    modelList: string[],
    showAddCustom: boolean,
): MenuAction[] {
    const next: MenuAction[] = [];
    if (showFollow) next.push({ kind: "follow" });
    if (showProviders) {
        for (const p of switchableProviders) next.push({ kind: "provider", id: String(p.id || p.name).trim() });
        if (showAddCustom) next.push({ kind: "add-custom" });
    }
    if (showModels) {
        for (const m of modelList) next.push({ kind: "model", id: m });
    }
    return next;
}

function buildCodingActions(coding: AssistantQuickModelCodingSection): MenuAction[] {
    const next: MenuAction[] = [{ kind: "coding-follow" }];
    if (coding.showProviders) {
        for (const p of coding.switchableProviders) next.push({ kind: "coding-provider", id: String(p.id || p.name).trim() });
    }
    if (coding.showModels) {
        const models = coding.showCapabilityDefaults ? orderCapabilityModels(coding.modelList) : coding.modelList;
        for (const m of models) next.push({ kind: "coding-model", id: m });
    }
    return next;
}

export const AssistantQuickModelMenuPopover = memo(function AssistantQuickModelMenuPopover({
    open,
    anchorEl,
    theme: t,
    listLabel,
    rootListLabel,
    providersLabel,
    modelsLabel,
    loadingModelsLabel,
    emptyModelsLabel,
    loadingModelsHint,
    addCustomModelLabel,
    onAddCustomModel,
    currentProvider,
    switchableProviders,
    showProviders,
    showModels,
    modelList,
    modelMultipliers,
    showCapabilityDefaults = false,
    currentModel,
    modelsLoading,
    lang = "",
    onSelectProvider,
    onSelectModel,
    onClose,
    followAssignmentLabel,
    onFollowAssignment,
    followsAssignment = false,
    codingSection,
}: AssistantQuickModelMenuPopoverProps) {
    const listRef = useRef<HTMLDivElement | null>(null);
    const [pos, setPos] = useState<ProviderDropdownPos | null>(null);
    const [activeIndex, setActiveIndex] = useState(0);
    // Two-level coding menu: the first level lists 审查模型/编码模型 and each
    // entry swaps the rows to that role's provider/model picker.
    const [codingLevel, setCodingLevel] = useState<"root" | "review" | "coding">("root");
    // Keep a ref in sync so Enter/Space never activate a stale index after Arrow keys.
    const activeIndexRef = useRef(0);
    const listId = useId();
    const repositionRafRef = useRef<number | null>(null);
    const wasOpenRef = useRef(false);
    const skipScrollRef = useRef(true);

    const orderedModelList = useMemo(
        () => (showCapabilityDefaults ? orderCapabilityModels(modelList) : modelList),
        [modelList, showCapabilityDefaults],
    );
    const showAddCustom = showProviders && !!addCustomModelLabel && !!onAddCustomModel;
    const showFollow = !!onFollowAssignment;
    // Follow is present only for a task chip. It shifts every later index.
    // The global chip leaves the callback unset, so those indexes stay put.
    const followOffset = showFollow ? 1 : 0;
    const addCustomIndex = followOffset + switchableProviders.length;
    const providerActionCount = followOffset + (showProviders ? switchableProviders.length + (showAddCustom ? 1 : 0) : 0);
    const codingModelList = useMemo(
        () => (codingSection?.showCapabilityDefaults ? orderCapabilityModels(codingSection.modelList) : (codingSection?.modelList || [])),
        [codingSection],
    );
    const reviewActions = useMemo(
        () => buildReviewActions(showFollow, showProviders, switchableProviders, showModels, orderedModelList, showAddCustom),
        [showFollow, showProviders, switchableProviders, showModels, orderedModelList, showAddCustom],
    );
    const actions = useMemo(() => {
        if (!codingSection || codingLevel === "review") return reviewActions;
        if (codingLevel === "coding") return buildCodingActions(codingSection);
        return [
            { kind: "open-review" as const },
            { kind: "open-coding" as const },
        ];
    }, [codingSection, codingLevel, reviewActions]);
    const actionsRef = useRef(actions);
    actionsRef.current = actions;

    const setActive = useCallback((index: number) => {
        const len = actionsRef.current.length;
        const next = len === 0 ? 0 : Math.max(0, Math.min(index, len - 1));
        activeIndexRef.current = next;
        setActiveIndex(next);
    }, []);

    // Level switches compute the highlight against the NEXT level's rows,
    // which actionsRef does not hold yet — clamp against the stale (root)
    // list would drag any index past the two role rows back to 1.
    const setActiveUnclamped = useCallback((index: number) => {
        activeIndexRef.current = index;
        setActiveIndex(index);
    }, []);

    const enterCodingLevel = useCallback((level: "review" | "coding") => {
        setCodingLevel(level);
        skipScrollRef.current = true;
        // The clicked row unmounts on the level switch; keep focus on the
        // (persistent) listbox so arrow keys keep working after a mouse click.
        listRef.current?.focus();
        if (level === "coding") {
            const idx = codingSection?.follows
                ? 0
                : (codingSection
                    ? buildCodingActions(codingSection).findIndex((a) => a.kind === "coding-model" && modelIdsEqual(a.id, codingSection.currentModel))
                    : -1);
            setActiveUnclamped(idx >= 0 ? idx : 0);
            return;
        }
        const idx = (showFollow && followsAssignment)
            ? 0
            : reviewActions.findIndex((a) => a.kind === "model" && modelIdsEqual(a.id, currentModel));
        setActiveUnclamped(idx >= 0 ? idx : 0);
    }, [codingSection, currentModel, followsAssignment, reviewActions, setActiveUnclamped, showFollow]);

    const backToCodingRoot = useCallback(() => {
        setCodingLevel("root");
        skipScrollRef.current = true;
        listRef.current?.focus();
        setActiveUnclamped(0);
    }, [setActiveUnclamped]);

    const updatePos = useCallback(() => {
        if (!anchorEl) return;
        const measured = listRef.current?.offsetWidth;
        const next = computeProviderDropdownPos(anchorEl.getBoundingClientRect(), {
            viewportWidth: window.innerWidth,
            viewportHeight: window.innerHeight,
            menuWidth: measured && measured > 0 ? measured : MENU_MAX_WIDTH,
        });
        setPos((prev) => (providerDropdownPosEqual(prev, next) ? prev : next));
    }, [anchorEl]);

    useEffect(() => {
        if (!open) {
            wasOpenRef.current = false;
            setPos(null);
            activeIndexRef.current = 0;
            setActiveIndex(0);
            setCodingLevel("root");
            skipScrollRef.current = true;
            return;
        }
        if (!wasOpenRef.current) {
            wasOpenRef.current = true;
            skipScrollRef.current = true;
            // A coding task opens at the two-row first level; single-section
            // menus highlight the current choice.
            if (codingSection) {
                setActive(0);
                return;
            }
            const selectedModelIdx = (showFollow && followsAssignment)
                ? actions.findIndex((a) => a.kind === "follow")
                : actions.findIndex((a) => a.kind === "model" && modelIdsEqual(a.id, currentModel));
            setActive(selectedModelIdx >= 0 ? selectedModelIdx : 0);
            return;
        }
        // Catalog refresh while open: clamp, don't yank focus back to current model.
        setActive(activeIndexRef.current);
    }, [open, actions, codingSection, currentModel, followsAssignment, setActive, showFollow]);

    useLayoutEffect(() => {
        if (!open) return;
        updatePos();
        const raf = requestAnimationFrame(() => updatePos());
        return () => cancelAnimationFrame(raf);
    }, [open, updatePos, actions.length, codingLevel, modelsLoading, showProviders, showModels, currentModel]);

    useEffect(() => {
        if (!open) return;
        const schedule = () => {
            if (repositionRafRef.current != null) return;
            repositionRafRef.current = requestAnimationFrame(() => {
                repositionRafRef.current = null;
                updatePos();
            });
        };
        window.addEventListener("resize", schedule);
        window.addEventListener("scroll", schedule, true);
        return () => {
            window.removeEventListener("resize", schedule);
            window.removeEventListener("scroll", schedule, true);
            if (repositionRafRef.current != null) {
                cancelAnimationFrame(repositionRafRef.current);
                repositionRafRef.current = null;
            }
        };
    }, [open, updatePos]);

    // Outside click + Escape owned here (parent only toggles the chip).
    useEffect(() => {
        if (!open) return;
        const onDown = (e: MouseEvent) => {
            const target = e.target as Node;
            if (anchorEl?.contains(target)) return;
            if (listRef.current?.contains(target)) return;
            onClose();
        };
        const onKey = (e: KeyboardEvent) => {
            if (e.key !== "Escape") return;
            e.preventDefault();
            e.stopPropagation();
            onClose();
        };
        document.addEventListener("mousedown", onDown);
        document.addEventListener("keydown", onKey);
        return () => {
            document.removeEventListener("mousedown", onDown);
            document.removeEventListener("keydown", onKey);
        };
    }, [open, anchorEl, onClose]);

    // Focus listbox once open so arrow keys work without an extra Tab.
    useEffect(() => {
        if (!open) return;
        const id = requestAnimationFrame(() => listRef.current?.focus());
        return () => cancelAnimationFrame(id);
    }, [open]);

    const activate = useCallback((index: number) => {
        const action = actionsRef.current[index];
        if (!action) return;
        if (action.kind === "provider") onSelectProvider(action.id);
        else if (action.kind === "model") onSelectModel(action.id);
        else if (action.kind === "follow") onFollowAssignment?.();
        else if (action.kind === "coding-follow") codingSection?.onFollow();
        else if (action.kind === "coding-provider") codingSection?.onSelectProvider(action.id);
        else if (action.kind === "coding-model") codingSection?.onSelectModel(action.id);
        else if (action.kind === "open-review") enterCodingLevel("review");
        else if (action.kind === "open-coding") enterCodingLevel("coding");
        else onAddCustomModel?.();
    }, [codingSection, enterCodingLevel, onAddCustomModel, onFollowAssignment, onSelectProvider, onSelectModel]);

    const onKeyDown = useCallback((e: ReactKeyboardEvent<HTMLDivElement>) => {
        const list = actionsRef.current;
        if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            // Escape steps back one level first; only the first level closes.
            if (codingSection && codingLevel !== "root") {
                backToCodingRoot();
                return;
            }
            onClose();
            return;
        }
        if (codingSection && codingLevel !== "root" && (e.key === "ArrowLeft" || e.key === "Backspace")) {
            e.preventDefault();
            backToCodingRoot();
            return;
        }
        if (list.length === 0) return;

        if (e.key === "ArrowDown") {
            e.preventDefault();
            skipScrollRef.current = false;
            setActive((activeIndexRef.current + 1) % list.length);
            return;
        }
        if (e.key === "ArrowUp") {
            e.preventDefault();
            skipScrollRef.current = false;
            setActive((activeIndexRef.current - 1 + list.length) % list.length);
            return;
        }
        if (e.key === "Home") {
            e.preventDefault();
            skipScrollRef.current = false;
            setActive(0);
            return;
        }
        if (e.key === "End") {
            e.preventDefault();
            skipScrollRef.current = false;
            setActive(list.length - 1);
            return;
        }
        if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            activate(activeIndexRef.current);
        }
    }, [activate, backToCodingRoot, codingLevel, codingSection, onClose, setActive]);

    // Scroll only after user moves highlight (not on initial open — avoids page jump).
    useEffect(() => {
        if (!open || skipScrollRef.current) return;
        const el = listRef.current?.querySelector<HTMLElement>(`[data-qs-option-index="${activeIndex}"]`);
        el?.scrollIntoView({ block: "nearest" });
    }, [activeIndex, open]);

    const surfaceStyle = useMemo((): CSSProperties => ({
        position: "fixed",
        minWidth: MENU_MIN_WIDTH,
        maxWidth: MENU_MAX_WIDTH,
        overflowY: "auto",
        background: t.titleBarBg,
        border: `1px solid ${t.titleBarBorder}`,
        borderRadius: 10,
        boxShadow: "0 10px 28px rgba(15, 23, 42, 0.16)",
        zIndex: 50000,
        padding: 6,
        boxSizing: "border-box",
        outline: "none",
    }), [t.titleBarBg, t.titleBarBorder]);

    const sectionLabelStyle = useMemo((): CSSProperties => ({
        display: "flex",
        alignItems: "center",
        gap: 5,
        padding: "5px 8px 2px",
        fontSize: 9,
        fontWeight: 700,
        letterSpacing: "0.04em",
        textTransform: "uppercase",
        color: t.promptColor,
    }), [t.promptColor]);

    // Accent tick in front of every section header, so 审查/编码/服务商/模型
    // scan as groups instead of floating text lines.
    const SectionLabel = useCallback(({ text }: { text: string }) => (
        <div aria-hidden="true" style={sectionLabelStyle}>
            <span aria-hidden="true" style={{ width: 3, height: 9, borderRadius: 2, background: t.btnColor, opacity: 0.85, flexShrink: 0 }} />
            <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{text}</span>
        </div>
    ), [sectionLabelStyle, t.btnColor]);

    const separatorStyle = useMemo((): CSSProperties => ({
        height: 1,
        margin: "4px 6px",
        background: t.titleBarBorder,
    }), [t.titleBarBorder]);

    const itemStyle = useCallback((opts: { active: boolean; focused: boolean; interactive: boolean }): CSSProperties => ({
        display: "flex",
        alignItems: "center",
        gap: 6,
        width: "100%",
        boxSizing: "border-box",
        padding: "6px 9px",
        border: "none",
        borderRadius: 7,
        background: opts.focused
            ? "rgba(127, 127, 127, 0.18)"
            : opts.active
                ? "rgba(127, 127, 127, 0.12)"
                : "transparent",
        color: t.text,
        fontSize: 12,
        fontWeight: opts.active ? 600 : 400,
        lineHeight: 1.3,
        cursor: opts.interactive ? "pointer" : "default",
        textAlign: "left",
    }), [t.text]);

    // Two-level coding menu: the first level lists the two roles with their
    // current pick, and each entry swaps the rows to that role's picker. The
    // single-section menu (chat/global/quick-settings chips) renders exactly
    // as before.
    const reviewMenuLabel = String(codingSection?.reviewMenuLabel || codingSection?.reviewLabel || "").trim();
    const codingMenuLabel = String(codingSection?.codingMenuLabel || codingSection?.sectionLabel || "").trim();
    const reviewRoleDetail = String(codingSection?.followDetail || "").trim();
    const codingRoleDetail = (() => {
        if (!codingSection) return "";
        if (codingSection.follows) {
            return [codingSection.followLabel, String(codingSection.followDetail || "").trim()].filter(Boolean).join(" · ");
        }
        const providerName = presetProviderDisplayName(lang, codingSection.currentProvider?.name);
        const modelId = String(codingSection.currentModel || "");
        const modelLabel = modelId
            ? capabilityModelMenuLabel(modelId, capabilityMultiplierFor(modelId, modelMultipliers), !!codingSection.showCapabilityDefaults)
            : "";
        return [providerName, modelLabel].filter(Boolean).join(" · ");
    })();
    const showReviewRows = !codingSection || codingLevel === "review";
    const showCodingRows = !!codingSection && codingLevel === "coding";

    const renderRoleRow = (opts: { index: number; testId: string; label: string; detail: string; hint?: string; onOpen: () => void }) => {
        const focused = opts.index === activeIndex;
        return (
            <button
                id={`${listId}-opt-${opts.index}`}
                type="button"
                role="option"
                aria-selected={false}
                data-qs-option-index={opts.index}
                data-testid={opts.testId}
                style={{
                    ...itemStyle({ active: false, focused, interactive: true }),
                    alignItems: opts.detail ? "flex-start" : "center",
                }}
                title={opts.detail ? `${opts.label} · ${opts.detail}` : opts.label}
                onMouseEnter={() => {
                    skipScrollRef.current = true;
                    setActive(opts.index);
                }}
                onClick={opts.onOpen}
            >
                <span aria-hidden="true" style={checkColStyle} />
                <span style={{ display: "flex", flexDirection: "column", minWidth: 0, flex: 1, gap: 1 }}>
                    <span style={labelStyleBase}>{opts.label}</span>
                    {opts.detail ? (
                        <span style={{ ...labelStyleBase, fontSize: 11, fontWeight: 400, color: t.textMuted }}>{opts.detail}</span>
                    ) : null}
                    {opts.hint ? (
                        <span data-testid="qs-model-menu-role-hint" style={{ ...labelStyleBase, fontSize: 11, fontWeight: 400, color: t.textMuted }}>{opts.hint}</span>
                    ) : null}
                </span>
                <span aria-hidden="true" style={{ color: t.textMuted, fontSize: 12, lineHeight: 1, flexShrink: 0, alignSelf: "center" }}>›</span>
            </button>
        );
    };

    const renderBackRow = (label: string) => (
        <button
            type="button"
            data-testid="qs-model-menu-back"
            title={label}
            onClick={backToCodingRoot}
            style={{
                display: "flex",
                alignItems: "center",
                gap: 5,
                width: "100%",
                boxSizing: "border-box",
                padding: "4px 8px 6px",
                margin: "0 0 2px",
                border: "none",
                borderRadius: 7,
                background: "transparent",
                color: t.textMuted,
                fontSize: 11,
                fontWeight: 600,
                cursor: "pointer",
                textAlign: "left",
            }}
        >
            <span aria-hidden="true" style={{ flexShrink: 0, fontSize: 13, lineHeight: 1 }}>‹</span>
            <span style={labelStyleBase}>{label}</span>
        </button>
    );

    if (!open || typeof document === "undefined" || !document.body) return null;

    // Prefer measured free space; never invent a tall box that overflows the viewport strip.
    const maxHeight = pos == null ? 280 : Math.max(40, pos.maxHeight);

    return createPortal(
        <div
            ref={listRef}
            id={listId}
            role="listbox"
            tabIndex={-1}
            data-testid="qs-model-menu"
            aria-label={(codingSection && codingLevel === "root" && rootListLabel) || listLabel}
            aria-activedescendant={actions[activeIndex] ? `${listId}-opt-${activeIndex}` : undefined}
            onKeyDown={onKeyDown}
            style={{
                ...surfaceStyle,
                left: pos?.left ?? 0,
                top: pos?.top == null ? "auto" : pos.top,
                bottom: pos?.bottom == null ? "auto" : pos.bottom,
                maxHeight,
                visibility: pos ? "visible" : "hidden",
                pointerEvents: pos ? "auto" : "none",
            }}
        >
            {codingSection && codingLevel === "root" && (
                <>
                    {renderRoleRow({
                        index: 0,
                        testId: "qs-model-menu-role-review",
                        label: reviewMenuLabel,
                        detail: reviewRoleDetail,
                        onOpen: () => enterCodingLevel("review"),
                    })}
                    {renderRoleRow({
                        index: 1,
                        testId: "qs-model-menu-role-coding",
                        label: codingMenuLabel,
                        detail: codingRoleDetail,
                        hint: codingSection.sameAsReview ? String(codingSection.sameAsReviewHint || "").trim() : "",
                        onOpen: () => enterCodingLevel("coding"),
                    })}
                </>
            )}
            {codingSection && codingLevel !== "root" && renderBackRow(codingLevel === "review" ? reviewMenuLabel : codingMenuLabel)}
            {showReviewRows && showFollow && (
                <button
                    id={`${listId}-opt-0`}
                    type="button"
                    role="option"
                    aria-selected={followsAssignment}
                    data-qs-option-index={0}
                    data-testid="qs-model-menu-follow"
                    style={itemStyle({ active: followsAssignment, focused: activeIndex === 0, interactive: true })}
                    title={followAssignmentLabel}
                    onMouseEnter={() => {
                        skipScrollRef.current = true;
                        setActive(0);
                    }}
                    onClick={() => onFollowAssignment?.()}
                >
                    <span aria-hidden="true" style={checkColStyle}>{followsAssignment ? "✓" : ""}</span>
                    <span style={labelStyleBase}>{followAssignmentLabel}</span>
                </button>
            )}
            {showReviewRows && showProviders && currentProvider && (
                <>
                    <SectionLabel text={providersLabel} />
                    {/* Current provider is context only — not a selectable option. */}
                    <div
                        data-testid="qs-model-menu-current-provider"
                        style={itemStyle({ active: true, focused: false, interactive: false })}
                        title={presetProviderDisplayName(lang, currentProvider.name)}
                    >
                        <span aria-hidden="true" style={checkColStyle}>✓</span>
                        <span style={labelStyleBase}>{presetProviderDisplayName(lang, currentProvider.name)}</span>
                    </div>
                    {switchableProviders.map((p, i) => {
                        const index = followOffset + i;
                        const focused = index === activeIndex;
                        const providerLabel = presetProviderDisplayName(lang, p.name);
                        return (
                            <button
                                key={String(p.id || p.name)}
                                id={`${listId}-opt-${index}`}
                                type="button"
                                role="option"
                                aria-selected={false}
                                data-qs-option-index={index}
                                style={itemStyle({ active: false, focused, interactive: true })}
                                title={providerLabel}
                                onMouseEnter={() => {
                                    skipScrollRef.current = true;
                                    setActive(index);
                                }}
                                onClick={() => onSelectProvider(String(p.id || p.name).trim())}
                            >
                                <span aria-hidden="true" style={checkColStyle} />
                                <span style={labelStyleBase}>{providerLabel}</span>
                            </button>
                        );
                    })}
                    {showAddCustom && (
                        <button
                            type="button"
                            role="option"
                            aria-selected={false}
                            data-qs-option-index={addCustomIndex}
                            data-testid="qs-model-menu-add-custom"
                            id={`${listId}-opt-${addCustomIndex}`}
                            style={itemStyle({ active: false, focused: addCustomIndex === activeIndex, interactive: true })}
                            title={addCustomModelLabel}
                            onMouseEnter={() => {
                                skipScrollRef.current = true;
                                setActive(addCustomIndex);
                            }}
                            onClick={() => onAddCustomModel?.()}
                        >
                            <span aria-hidden="true" style={checkColStyle}>＋</span>
                            <span style={{ ...labelStyleBase, opacity: 0.85 }}>{addCustomModelLabel}</span>
                        </button>
                    )}
                </>
            )}
            {showReviewRows && showModels && (
                <>
                    {showProviders && <div aria-hidden="true" style={separatorStyle} />}
                    <SectionLabel text={modelsLoading ? loadingModelsLabel : modelsLabel} />
                    {orderedModelList.map((modelId, modelIdx) => {
                        const index = providerActionCount + modelIdx;
                        const active = modelIdsEqual(modelId, currentModel)
                            || (capabilityBandName(modelId) !== '' && capabilityBandName(modelId) === capabilityBandName(String(currentModel || '')));
                        const focused = index === activeIndex;
                        const modelLabel = capabilityModelMenuLabel(modelId, capabilityMultiplierFor(modelId, modelMultipliers), showCapabilityDefaults);
                        return (
                            <button
                                key={modelId}
                                id={`${listId}-opt-${index}`}
                                type="button"
                                role="option"
                                aria-selected={active}
                                data-qs-option-index={index}
                                style={itemStyle({ active, focused, interactive: true })}
                                title={modelLabel}
                                onMouseEnter={() => {
                                    skipScrollRef.current = true;
                                    setActive(index);
                                }}
                                onClick={() => onSelectModel(modelId)}
                            >
                                <span aria-hidden="true" style={checkColStyle}>{active ? "✓" : ""}</span>
                                <span style={labelStyleBase}>{modelLabel}</span>
                            </button>
                        );
                    })}
                    {modelsLoading && modelList.length === 0 && (
                        <div style={itemStyle({ active: false, focused: false, interactive: false })}>
                            <span style={{ ...labelStyleBase, opacity: 0.65 }}>{loadingModelsHint}</span>
                        </div>
                    )}
                    {!modelsLoading && modelList.length === 0 && (
                        <div style={itemStyle({ active: false, focused: false, interactive: false })}>
                            <span style={{ ...labelStyleBase, opacity: 0.65 }}>{emptyModelsLabel}</span>
                        </div>
                    )}
                </>
            )}
            {showCodingRows && (
                <>
                    {(() => {
                        const followIndex = actions.findIndex((a) => a.kind === "coding-follow");
                        const focused = followIndex === activeIndex;
                        const followDetail = String(codingSection.followDetail || "").trim();
                        return (
                            <button
                                id={`${listId}-opt-${followIndex}`}
                                type="button"
                                role="option"
                                aria-selected={codingSection.follows}
                                data-qs-option-index={followIndex}
                                data-testid="qs-model-menu-coding-follow"
                                style={{
                                    ...itemStyle({ active: codingSection.follows, focused, interactive: true }),
                                    alignItems: followDetail ? "flex-start" : "center",
                                }}
                                title={followDetail ? `${codingSection.followLabel} · ${followDetail}` : codingSection.followLabel}
                                onMouseEnter={() => {
                                    skipScrollRef.current = true;
                                    setActive(followIndex);
                                }}
                                onClick={() => codingSection.onFollow()}
                            >
                                <span aria-hidden="true" style={checkColStyle}>{codingSection.follows ? "✓" : ""}</span>
                                <span style={{ display: "flex", flexDirection: "column", minWidth: 0, flex: 1, gap: 1 }}>
                                    <span style={labelStyleBase}>{codingSection.followLabel}</span>
                                    {followDetail ? (
                                        <span style={{ ...labelStyleBase, fontSize: 11, fontWeight: 400, color: t.textMuted }}>{followDetail}</span>
                                    ) : null}
                                </span>
                            </button>
                        );
                    })()}
                    {codingSection.showProviders && codingSection.currentProvider && (
                        <>
                            <SectionLabel text={providersLabel} />
                            <div
                                data-testid="qs-model-menu-coding-current-provider"
                                style={itemStyle({ active: true, focused: false, interactive: false })}
                                title={presetProviderDisplayName(lang, codingSection.currentProvider.name)}
                            >
                                <span aria-hidden="true" style={checkColStyle}>✓</span>
                                <span style={labelStyleBase}>{presetProviderDisplayName(lang, codingSection.currentProvider.name)}</span>
                            </div>
                            {codingSection.switchableProviders.map((p) => {
                                const id = String(p.id || p.name).trim();
                                const index = actions.findIndex((a) => a.kind === "coding-provider" && a.id === id);
                                const providerLabel = presetProviderDisplayName(lang, p.name);
                                return (
                                    <button
                                        key={`coding-${id}`}
                                        id={`${listId}-opt-${index}`}
                                        type="button"
                                        role="option"
                                        aria-selected={false}
                                        data-qs-option-index={index}
                                        style={itemStyle({ active: false, focused: index === activeIndex, interactive: true })}
                                        title={providerLabel}
                                        onMouseEnter={() => {
                                            skipScrollRef.current = true;
                                            setActive(index);
                                        }}
                                        onClick={() => codingSection.onSelectProvider(id)}
                                    >
                                        <span aria-hidden="true" style={checkColStyle} />
                                        <span style={labelStyleBase}>{providerLabel}</span>
                                    </button>
                                );
                            })}
                        </>
                    )}
                    {codingSection.showModels && (
                        <>
                            {codingSection.showProviders && <div aria-hidden="true" style={separatorStyle} />}
                            <SectionLabel text={codingSection.modelsLoading ? loadingModelsLabel : modelsLabel} />
                            {codingModelList.map((modelId) => {
                                const index = actions.findIndex((a) => a.kind === "coding-model" && a.id === modelId);
                                const active = modelIdsEqual(modelId, codingSection.currentModel)
                                    || (capabilityBandName(modelId) !== '' && capabilityBandName(modelId) === capabilityBandName(String(codingSection.currentModel || '')));
                                const modelLabel = capabilityModelMenuLabel(modelId, capabilityMultiplierFor(modelId, modelMultipliers), !!codingSection.showCapabilityDefaults);
                                return (
                                    <button
                                        key={`coding-model-${modelId}`}
                                        id={`${listId}-opt-${index}`}
                                        type="button"
                                        role="option"
                                        aria-selected={active}
                                        data-qs-option-index={index}
                                        data-testid={`qs-model-menu-coding-model-${modelId}`}
                                        style={itemStyle({ active, focused: index === activeIndex, interactive: true })}
                                        title={modelLabel}
                                        onMouseEnter={() => {
                                            skipScrollRef.current = true;
                                            setActive(index);
                                        }}
                                        onClick={() => codingSection.onSelectModel(modelId)}
                                    >
                                        <span aria-hidden="true" style={checkColStyle}>{active ? "✓" : ""}</span>
                                        <span style={labelStyleBase}>{modelLabel}</span>
                                    </button>
                                );
                            })}
                        </>
                    )}
                </>
            )}
        </div>,
        document.body,
    );
});

export default AssistantQuickModelMenuPopover;

import { useCallback, useEffect, useId, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import type { Theme } from "../aiAssistantPanelTheme";
import { DEFAULT_EXPERT_ICON } from "../expertTypes";
import { TaskConfigIcon, type TaskConfigIconName } from "./taskConfigIcons";
import { popoverItemKeyDown, TaskConfigPopoverShell } from "./TaskConfigPopoverShell";
import {
    canSpecifyExpert,
    canSpecifyWorkflow,
    expertNeedsSetup,
    isDraftDefault,
    isExpertSpecified,
    isWorkflowChosen,
    needsLocalPath,
    withUserChosenTaskType,
    withRunWindow,
    withExpert,
    withLocalWorkspace,
    withCloudWorkspace,
    withMachine,
    withMachineWorkDir,
    withTaskPlace,
    withRemoteWorkspace,
    withGitWorkspace,
    withLatexTemplate,
    withPPTTemplate,
    withTaskModel,
    withTaskCodingModel,
    withWorkflow,
    taskAnyModelPinned,
    taskCodingModelPinned,
    taskModelPinned,
    workspaceKindsForExpert,
    workspaceSummaryLabel,
    WORKFLOW_AUTO,
    type MachineTarget,
    type RemoteTarget,
    type RunWindow,
    type TaskDraft,
    type TaskType,
} from "./taskDraft";
import { isRunWindowScheduled, nextHourLocalValue, runWindowChipLabel, toDatetimeLocalValue } from "./runWindow";
import { useCloudTaskPlace } from "../../layout/taskPlace";
import { isLatexExpertId, LATEX_BLANK_TEMPLATE_ID, latexBlankTemplateName, type LatexTemplate } from "../../../utils/latexTemplates";
import { LatexTemplatePickerPopover } from "./LatexTemplatePickerPopover";
import { isPPTMakerExpert, localizedStyleLabel, type PPTStyleChoiceOption } from "../pptStyleChoice";
import { PPTTemplatePickerPopover } from "./PPTTemplatePickerPopover";
import type { ExpertOption } from "./ExpertPickerPopover";
import { ExpertPickerPopover } from "./ExpertPickerPopover";
import type { WorkflowOption } from "./WorkflowPickerPopover";
import { WorkflowPickerPopover } from "./WorkflowPickerPopover";
import type { CloudWorkspaceOption } from "./WorkspacePickerPopover";
import { WorkspacePickerPopover } from "./WorkspacePickerPopover";
import { RemoteDirPickerPopover, type RemoteDirListing } from "./RemoteDirPickerPopover";
import { CloudGitConnectDialog, type GitWorkspaceSelection } from "../../layout/CloudGitConnectDialog";
import { WorkspaceTypeBadge } from "./WorkspaceTypeBadge";
import { TaskModelPickerPopover } from "./TaskModelPickerPopover";
import { assignmentForTaskType, codingUsesAssignment, effectiveCodingAssignment, newTaskModelChipValue, withCodingAssignment, type TaskModelCatalog } from "./taskModelChoice";
import { tailText } from "../../../i18n/mnTail"
import { taskTypeClassifyingLabel } from "./taskTypeSuggest"

export type { ExpertOption } from "./ExpertPickerPopover";
export type { WorkflowOption } from "./WorkflowPickerPopover";
export type { CloudWorkspaceOption } from "./WorkspacePickerPopover";

type ConfigMenu = 'machine' | 'type' | 'model' | 'expert' | 'workflow' | 'workspace' | 'latex' | 'ppt' | 'window';

/**
 * 提示态（编程任务缺工作目录等）值文本的柔和砖红：仍然醒目引起注意，
 * 但不像 errorText 那样刺眼（用户反馈「太扎眼」）。真正的错误仍用 errorText。
 */
const WARN_VALUE_COLOR_LIGHT = "#d05656";
const WARN_VALUE_COLOR_DARK = "#e58f8f";

/** 远控被控机器候选（远控 grant；operate=false 的机器只能查看）。 */
export interface RemoteMachineOption {
    grantId: string;
    machineName: string;
    online: boolean;
    operate: boolean;
}

export interface TaskConfigBarProps {
    draft: TaskDraft;
    onChange: (draft: TaskDraft) => void;
    experts: ExpertOption[];
    workflows: WorkflowOption[];
    theme: Theme;
    lang?: string;
    disabled?: boolean;
    /** 展开信号：true 时强制展开四枚 chip（如新建任务向导页签）；只扩不折。 */
    defaultExpanded?: boolean;
    /** 本地子面板「最近目录」。 */
    recentLocalPaths?: string[];
    cloudWorkspaces?: CloudWorkspaceOption[];
    /** 「浏览目录…」；回调可返回所选路径（则直接选中）。 */
    onBrowseLocal?: () => void | Promise<string | null | undefined>;
    /** 「新建云端工作区…」确认名称后创建。 */
    onCreateCloud?: (name: string) => void | Promise<void>;
    /** 云端工作区行右侧「改名」。 */
    onRenameCloud?: (id: string, name: string) => void | Promise<void>;
    /** 「专家市场…」入口。 */
    onOpenMarket?: () => void;
    /** 选中带参数槽的工作流模板时触发（父级打开参数弹窗）。 */
    onPickTemplateParams?: (workflow: WorkflowOption) => void;
    /** 「全部工作流…」入口（仅当还有更多模板时展示）。 */
    hasMoreWorkflows?: boolean;
    onShowAllWorkflows?: () => void;
    /** Installed LaTeX templates. Blank is always offered even when this list is empty. */
    latexTemplates?: LatexTemplate[];
    /** Reload the catalogue when the template menu opens. */
    onPrepareLatexTemplates?: () => void;
    /** Available PPT templates / styles (built-in + custom/imported). */
    pptTemplates?: PPTStyleChoiceOption[];
    /** Reload the PPT template catalogue when the template menu opens. */
    onPreparePPTTemplates?: () => void;
    /** Rename a custom PPT template inline from the picker. */
    onRenamePPTTemplate?: (id: string, label: string) => void | Promise<void>;
    /** 位置 = 云端时工作空间 chip 的服务器说明（maclawsrv 选择），tooltip 展示；chip 只读。 */
    cloudServerLabel?: string;
    /**
     * 远控被控机器候选。非空，或 Hub 已开通云端任务时，显示「位置」chip。
     * 顺序是本机、云端（开通才有）、远控机器。两者都没有时位置恒为本机且不显示该 chip。
     */
    remoteMachines?: RemoteMachineOption[];
    /** 浏览对方电脑上的目录（remote_control list_dirs）；缺省时工作空间 chip 仍锁定为「对方电脑默认」。 */
    onListRemoteDirs?: (grantId: string, path: string) => Promise<RemoteDirListing>;
    /**
     * 展示形态：chip（默认，圆角描边按钮）| bare（无边框轻量文字，用于
     * 输入卡片下方的配置条，视觉退居次位）。
     */
    variant?: "chip" | "bare";
    /** Live 模型分配 catalog. An empty pin follows the row for the task type. */
    modelCatalog?: TaskModelCatalog | null;
    /** Session-type reading is in flight. The switch prompt comes after this clears. */
    classifyingType?: boolean;
}

const CHIP_HEIGHT = 30;
const CHIP_RADIUS = 15;

/** 维度名前面的图标。类型、工作流随当前值变化；工作空间用显示器，避免和种类徽标里的文件夹/云/服务器重复。 */
function configLeadIcon(key: ConfigMenu, draft: TaskDraft, workflowLocked: boolean): TaskConfigIconName {
    switch (key) {
        case 'machine':
            return draft.place === 'cloud' && !draft.machine ? 'cloud' : 'monitor';
        case 'type':
            return draft.taskType === 'coding' ? 'code' : 'chat';
        case 'model':
            return 'cpu';
        case 'expert':
            return 'robot';
        case 'workflow':
            if (workflowLocked) return 'lock';
            return draft.workflowTemplateId === null ? 'ban' : 'spark';
        case 'latex':
            return 'file';
        case 'ppt':
            return 'grid';
        case 'workspace':
            return 'monitor';
        case 'window':
            return 'clock';
    }
}

/**
 * 新任务引导页配置条：折叠态一枚「⚙ 默认」chip；展开态默认一行
 * （类型 · 专家 · 工作流 · 工作空间 · 更多）。模型与运行时段收在「更多」里，
 * 点开后在下一行展开。已指定模型或已定时时这一行直接展开；
 * 用户收起后，同一次设置不会被草稿刷新重新打开。
 * 互斥 / 类型联动全部由 taskDraft.ts 的纯函数保证，UI 只反映状态。
 */
export function TaskConfigBar({
    draft,
    onChange,
    experts,
    workflows,
    theme: t,
    lang,
    disabled,
    defaultExpanded,
    recentLocalPaths,
    cloudWorkspaces,
    onBrowseLocal,
    onCreateCloud,
    onRenameCloud,
    onOpenMarket,
    onPickTemplateParams,
    hasMoreWorkflows,
    onShowAllWorkflows,
    latexTemplates,
    onPrepareLatexTemplates,
    pptTemplates,
    onPreparePPTTemplates,
    onRenamePPTTemplate,
    cloudServerLabel,
    remoteMachines,
    onListRemoteDirs,
    variant = "chip",
    modelCatalog,
    classifyingType = false,
}: TaskConfigBarProps) {
    const bare = variant === "bare";
    const isZh = !!lang?.startsWith("zh");
    const [userExpanded, setUserExpanded] = useState(!!defaultExpanded);
    // defaultExpanded is a live signal (wizard tab marker): expand when it
    // turns true even if the bar was already mounted collapsed. Never collapses.
    useEffect(() => {
        if (defaultExpanded) setUserExpanded(true);
    }, [defaultExpanded]);
    const [menu, setMenu] = useState<ConfigMenu | null>(null);
    // Sending disables the chips, then the status overlays them. The popover
    // is portaled, so it stays clickable unless this closes it. Clearing
    // menu keeps it from reopening when the bar is enabled again.
    const shownMenu = classifyingType || disabled ? null : menu;
    useEffect(() => {
        if (classifyingType || disabled) setMenu(null);
    }, [classifyingType, disabled]);
    const focusTimer = useRef<number | null>(null);
    useEffect(() => () => {
        if (focusTimer.current !== null) window.clearTimeout(focusTimer.current);
    }, []);
    const chipRefs = {
        machine: useRef<HTMLButtonElement | null>(null),
        type: useRef<HTMLButtonElement | null>(null),
        model: useRef<HTMLButtonElement | null>(null),
        expert: useRef<HTMLButtonElement | null>(null),
        workflow: useRef<HTMLButtonElement | null>(null),
        workspace: useRef<HTMLButtonElement | null>(null),
        latex: useRef<HTMLButtonElement | null>(null),
        ppt: useRef<HTMLButtonElement | null>(null),
        window: useRef<HTMLButtonElement | null>(null),
    } satisfies Record<ConfigMenu, RefObject<HTMLButtonElement | null>>;

    const scheduledWindow = isRunWindowScheduled(draft);
    // 远控机器目标：专家/工作流/工作空间/定时在对方电脑上不可配——锁定。
    // 锁定本身不是「已设置」，不把模型/运行时段挤出默认那一行。
    const remoteMachineLocked = draft.machine != null;
    const advancedCustomized = taskAnyModelPinned(draft) || scheduledWindow;
    const advancedId = useId();
    const moreDismissed = useRef(false);
    const [moreOpen, setMoreOpen] = useState(advancedCustomized);
    const moreOpenRef = useRef(moreOpen);
    moreOpenRef.current = moreOpen;
    useEffect(() => {
        if (!advancedCustomized) {
            moreDismissed.current = false;
            return;
        }
        if (!moreDismissed.current) setMoreOpen(true);
    }, [advancedCustomized]);
    const expanded = userExpanded || !isDraftDefault(draft) || scheduledWindow;
    const expertSpecified = isExpertSpecified(draft);
    const workflowLocked = !canSpecifyWorkflow(draft);
    const expertLocked = !canSpecifyExpert(draft);
    const localPathMissing = needsLocalPath(draft);
    const toggleMore = useCallback(() => {
        const next = !moreOpenRef.current;
        // 收起一次已有的模型/定时后，草稿原样刷新不能再把它弹开。
        moreDismissed.current = !next && advancedCustomized;
        if (!next) setMenu((current) => (current === "model" || current === "window" ? null : current));
        setMoreOpen(next);
    }, [advancedCustomized]);
    const cloudPlace = useCloudTaskPlace();
    const showMachineChip = (remoteMachines != null && remoteMachines.length > 0) || cloudPlace.enabled;
    const cloudPlaceSelected = draft.place === 'cloud' && !draft.machine?.grantId;
    const cloudCodingWorkspaceEditable = cloudPlaceSelected && draft.taskType === 'coding';
    const [gitDialogOpen, setGitDialogOpen] = useState(false);
    // 弹层开着时位置经外部路径切到云端会话（非编程）：工作空间 chip 已变只读，关掉弹层。
    useEffect(() => {
        if (cloudPlaceSelected && !cloudCodingWorkspaceEditable) setMenu(current => (current === 'workspace' ? null : current));
    }, [cloudPlaceSelected, cloudCodingWorkspaceEditable]);
    // 专家任务不携带工作空间（§7）：指定专家时云端/远程位置锁定。
    const expertWorkspaceLocked = !workspaceKindsForExpert(draft).includes('cloud');
    const showLatexTemplate = isLatexExpertId(draft.expertId);
    const showPPTTemplate = isPPTMakerExpert(draft.expertId);
    const showExpertTemplate = expertNeedsSetup(draft);
    const latexTemplateId = draft.latexTemplateId || LATEX_BLANK_TEMPLATE_ID;
    const latexTemplateLabel = (() => {
        if (!showLatexTemplate || latexTemplateId === LATEX_BLANK_TEMPLATE_ID) return latexBlankTemplateName(lang || "zh-Hans");
        return draft.latexTemplateName
            || latexTemplates?.find((template) => template.id === latexTemplateId)?.name
            || latexTemplateId;
    })();
    const pptTemplateId = String(draft.pptTemplateId || "").trim() || null;
    const pptTemplateLabel = (() => {
        if (!showPPTTemplate || !pptTemplateId) return tailText(lang ?? "", "Auto", "自动推荐");
        const matched = pptTemplates?.find((template) => template.id === pptTemplateId);
        if (matched) return localizedStyleLabel(matched, lang || "zh-Hans");
        return draft.pptTemplateName || pptTemplateId;
    })();

    const openMenu = useCallback((next: ConfigMenu) => {
        setMenu((prev) => (prev === next ? null : next));
    }, []);
    // Reload once each time the menu opens. The loader's identity changes
    // when the catalogue arrives; depending on it would fetch again forever.
    const prepareLatexRef = useRef(onPrepareLatexTemplates);
    prepareLatexRef.current = onPrepareLatexTemplates;
    const preparePPTRef = useRef(onPreparePPTTemplates);
    preparePPTRef.current = onPreparePPTTemplates;
    useEffect(() => {
        if (shownMenu === 'latex') prepareLatexRef.current?.();
        if (shownMenu === 'ppt') preparePPTRef.current?.();
    }, [shownMenu]);

    const closeMenu = useCallback((focus?: ConfigMenu) => {
        setMenu(null);
        if (focus) {
            // 选中后关闭并聚焦回配置条对应 chip。
            focusTimer.current = window.setTimeout(() => chipRefs[focus].current?.focus(), 0);
        }
    }, [chipRefs, focusTimer]);

    const selectType = (taskType: TaskType) => {
        onChange(withUserChosenTaskType(draft, taskType));
        closeMenu('type');
    };

    const selectExpert = (id: string | null, name: string | null) => {
        onChange(withExpert(draft, id, name));
        closeMenu('expert');
    };

    const selectWorkflow = (id: string | null) => {
        onChange(withWorkflow(draft, id));
        closeMenu('workflow');
    };

    const handlePickTemplateParams = (workflow: WorkflowOption) => {
        closeMenu('workflow');
        onPickTemplateParams?.(workflow);
    };

    const accent = t.btnColor;
    const warnValueColor = t.isDark ? WARN_VALUE_COLOR_DARK : WARN_VALUE_COLOR_LIGHT;
    const REMOTE_LOCKED_TITLE = tailText(lang ?? "", "Not configurable for a task on that computer", "远程机器上的任务不可配置此项");
    const leadIconSize = bare ? 13 : 14;
    const leadIconStyle: CSSProperties = { color: t.textMuted };

    const chipBase: CSSProperties = {
        display: "inline-flex",
        alignItems: "center",
        gap: bare ? 5 : 6,
        height: bare ? 28 : CHIP_HEIGHT,
        padding: bare ? "0 6px" : "0 12px",
        borderRadius: bare ? 8 : CHIP_RADIUS,
        border: bare ? "none" : `1px solid ${t.fieldBorder}`,
        background: bare ? "transparent" : t.bg,
        fontSize: bare ? 12.5 : 13,
        color: t.text,
        cursor: disabled ? "not-allowed" : "pointer",
        userSelect: "none",
        fontFamily: "system-ui, -apple-system, sans-serif",
        opacity: disabled ? 0.5 : 1,
        flexShrink: 1,
        minWidth: 0,
        maxWidth: "100%",
        transition: "border-color 120ms ease, background 120ms ease",
    };

    const chipActive: CSSProperties = bare
        ? {
            color: accent,
            fontWeight: 600,
            background: `color-mix(in srgb, ${accent} 8%, transparent)`,
        }
        : {
            border: `1px solid ${accent}`,
            background: `color-mix(in srgb, ${accent} 9%, ${t.bg})`,
            color: accent,
            fontWeight: 600,
        };

    const chipKey = (label: string): ReactNode => (
        <span style={{ color: t.textMuted, fontWeight: 400 }}>{label}</span>
    );

    const renderChip = (
        key: ConfigMenu,
        testId: string,
        keyLabel: string,
        value: ReactNode,
        options: { active?: boolean; locked?: boolean; warning?: boolean; title?: string; noMenu?: boolean; displayOnly?: boolean; valueMaxWidth?: number } = {},
    ) => {
        const valueColor = options.warning ? warnValueColor : options.active ? accent : t.text;
        const lead = configLeadIcon(key, draft, workflowLocked);
        return (
            <button
                ref={chipRefs[key]}
                type="button"
                data-testid={testId}
                disabled={disabled}
                aria-expanded={shownMenu === key}
                title={options.title}
                onClick={() => { if (!options.noMenu) openMenu(key) }}
                style={{
                    ...chipBase,
                    ...(options.active ? chipActive : {}),
                    ...(options.locked ? { opacity: 0.55 } : {}),
                    ...(options.displayOnly && !disabled ? { cursor: "default" } : {}),
                }}
            >
                <span data-testid={`${testId}-label`} style={{ display: "inline-flex", alignItems: "center", gap: bare ? 4 : 5, flexShrink: 0 }}>
                    <TaskConfigIcon name={lead} size={leadIconSize} style={leadIconStyle} />
                    {chipKey(keyLabel)}
                </span>
                <span
                    data-testid={`${testId}-value`}
                    style={{
                        color: valueColor,
                        fontWeight: options.active || options.warning ? 600 : 400,
                        maxWidth: options.valueMaxWidth ?? 200,
                        minWidth: 0,
                        overflow: "hidden",
                        textOverflow: "ellipsis",
                        whiteSpace: "nowrap",
                    }}
                >
                    {value}
                </span>
                {!options.displayOnly && <TaskConfigIcon name="chevronDown" size={10} style={{ color: options.active ? accent : t.textMuted, flexShrink: 0 }} />}
            </button>
        );
    };

    const collapsedStyle: CSSProperties = bare
        ? {
            ...chipBase,
            color: t.btnColor,
        }
        : {
            ...chipBase,
            border: `1px dashed ${t.fieldBorder}`,
            background: `color-mix(in srgb, ${accent} 4%, ${t.bg})`,
            color: t.btnColor,
        };

    const modelAssignment = assignmentForTaskType(modelCatalog, draft.taskType);
    const codingAssignment = draft.taskType === "coding" ? effectiveCodingAssignment(modelCatalog) : null;
    const modelChip = newTaskModelChipValue(draft, modelCatalog?.providers, modelAssignment, codingAssignment, lang);
    const modelChipText = modelChip.remote
        ? tailText(lang ?? "", "That computer", "对方电脑")
        : modelChip.pinned
            ? modelChip.text
            : modelChip.text
                ? `${tailText(lang ?? "", "Follows assignment", "跟随分配")} · ${modelChip.text}`
                : tailText(lang ?? "", "Model assignment", "模型分配");
    const workspaceLabel = workspaceSummaryLabel(draft, (lang || (isZh ? "zh-Hans" : "en")));
    // 位置 = 云端：工作空间由云端实例托管，chip 只读展示「云端」，tooltip 给出 maclawsrv 服务器信息。
    const cloudWorkspaceTitle = cloudServerLabel
        ? `${tailText(lang ?? "", "Cloud server: ", "云端服务器：")}${cloudServerLabel}`
        : tailText(lang ?? "", "Runs on the cloud server", "任务在云端服务器上执行");

    const moreLabel = moreOpen
        ? tailText(lang ?? "", "Less", "收起")
        : tailText(lang ?? "", "More", "更多");

    return (
        <div
            data-testid="task-config-bar"
            className={bare ? "mc-taskcfg-bar mc-taskcfg-bar--bare" : "mc-taskcfg-bar mc-taskcfg-bar--chip"}
            style={{
                position: classifyingType ? "relative" : undefined,
                ["--mc-taskcfg-accent" as string]: accent,
                ["--mc-taskcfg-muted" as string]: t.textMuted,
                ["--mc-taskcfg-border" as string]: t.fieldBorder,
            }}
        >
            {/* Keep the chip block mounted so an open 更多 row does not
                collapse, and the quick tasks under the strip do not jump. */}
            <div
                data-testid="task-config-chips"
                aria-hidden={classifyingType || undefined}
                style={classifyingType ? { visibility: "hidden" } : undefined}
            >
            {!expanded ? (
                <button
                    ref={chipRefs.type}
                    type="button"
                    data-testid="task-config-collapsed"
                    disabled={disabled}
                    title={tailText(lang ?? "", "Default — Chat · General expert · No workflow · Local", "默认 — 会话 · 通用专家 · 无工作流 · 本地")}
                    onClick={() => setUserExpanded(true)}
                    style={collapsedStyle}
                >
                    <TaskConfigIcon name="gear" size={13} />
                    {tailText(lang ?? "", "Default", "默认")}
                    <TaskConfigIcon name="chevronDown" size={10} style={{ color: t.textMuted }} />
                </button>
            ) : (
                <>
                    <div className="mc-taskcfg-row" data-testid="task-config-primary">
                    {showMachineChip && renderChip('machine', "task-config-chip-machine", tailText(lang ?? "", "Location", "位置"), (
                        cloudPlaceSelected
                            ? tailText(lang ?? "", "Cloud", "云端")
                            : (draft.machine?.machineName?.trim() ? draft.machine.machineName : tailText(lang ?? "", "This computer", "本机"))
                    ), {
                        active: draft.machine != null || cloudPlaceSelected,
                        title: tailText(lang ?? "", "Where this task runs", "任务在哪里执行"),
                    })}
                    {renderChip('type', "task-config-chip-type", tailText(lang ?? "", "Type", "类型"), draft.taskType === 'chat' ? (tailText(lang ?? "", "Chat", "会话")) : (tailText(lang ?? "", "Coding", "编程")), {
                        active: draft.taskType === 'coding',
                        title: tailText(lang ?? "", "Chat / Coding", "会话 / 编程"),
                    })}
                    {renderChip('expert', "task-config-chip-expert", tailText(lang ?? "", "Expert", "专家"), (
                        <span style={{ display: "inline-flex", alignItems: "center", gap: 5 }}>
                            {expertSpecified && (
                                <span aria-hidden="true" style={{ fontSize: 13, lineHeight: 1 }}>
                                    {experts.find(e => e.id === draft.expertId)?.icon?.trim() || DEFAULT_EXPERT_ICON}
                                </span>
                            )}
                            {draft.expertName || (tailText(lang ?? "", "General", "通用专家"))}
                        </span>
                    ), {
                        active: expertSpecified,
                        locked: expertLocked || remoteMachineLocked,
                        noMenu: remoteMachineLocked,
                        title: remoteMachineLocked ? (REMOTE_LOCKED_TITLE) : expertLocked ? (tailText(lang ?? "", "Workflow chosen", "已选择工作流，专家保持通用")) : undefined,
                    })}
                    {showLatexTemplate ? renderChip('latex', "task-config-chip-latex-template", tailText(lang ?? "", "Template", "模板"), latexTemplateLabel, {
                        active: latexTemplateId !== LATEX_BLANK_TEMPLATE_ID,
                        title: tailText(lang ?? "", "Blank template by default. Pick an installed LaTeX template.", "默认空白模板，可改选已安装的 LaTeX 模板"),
                    }) : showPPTTemplate ? renderChip('ppt', "task-config-chip-ppt-template", tailText(lang ?? "", "Template", "模板"), pptTemplateLabel, {
                        active: !!pptTemplateId,
                        title: tailText(lang ?? "", "Auto-picked by topic by default. Choose any available PPT template.", "默认按用途自动推荐，可改选任意可用 PPT 模板"),
                    }) : renderChip('workflow', "task-config-chip-workflow", tailText(lang ?? "", "Workflow", "工作流"), workflowLocked ? (tailText(lang ?? "", "By expert", "由专家决定")) : (draft.workflowTemplateId === null ? (tailText(lang ?? "", "None", "无")) : draft.workflowTemplateId === WORKFLOW_AUTO ? (tailText(lang ?? "", "Auto", "自动判断")) : (workflows.find((w) => w.id === draft.workflowTemplateId)?.title || draft.workflowTemplateId)), {
                        active: isWorkflowChosen(draft),
                        locked: workflowLocked || remoteMachineLocked,
                        noMenu: remoteMachineLocked,
                        title: remoteMachineLocked ? (REMOTE_LOCKED_TITLE) : workflowLocked ? (tailText(lang ?? "", "Expert specified", "已指定专家，工作流由专家决定")) : undefined,
                    })}
                    {renderChip('workspace', "task-config-chip-workspace", tailText(lang ?? "", "Workspace", "工作空间"), remoteMachineLocked ? (
                        draft.machine?.workDir || tailText(lang ?? "", "Default on that computer", "对方电脑默认")
                    ) : cloudPlaceSelected && draft.workspace.kind !== 'git' ? (
                        <WorkspaceTypeBadge kind="cloud" label={cloudCodingWorkspaceEditable ? tailText(lang ?? "", "Cloud default", "云端默认") : tailText(lang ?? "", "Cloud", "云端")} />
                    ) : (
                        <span style={{ display: "inline-flex", alignItems: "center", gap: 5, minWidth: 0, maxWidth: "100%" }}>
                            <WorkspaceTypeBadge
                                kind={draft.workspace.kind}
                                label={draft.workspace.kind === 'local'
                                    ? (tailText(lang ?? "", "Local", "本地"))
                                    : draft.workspace.kind === 'cloud'
                                        ? (tailText(lang ?? "", "Cloud", "云端"))
                                        : draft.workspace.kind === 'git'
                                            ? (draft.workspace.git?.service === 'gitlab' ? 'GitLab' : 'GitHub')
                                            : (tailText(lang ?? "", "Remote", "远程"))}
                            />
                            {draft.workspace.kind === 'local' && !draft.workspace.localPath && !localPathMissing && (
                                <TaskConfigIcon name="home" size={leadIconSize} style={leadIconStyle} />
                            )}
                            <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{workspaceLabel}</span>
                        </span>
                    ), {
                        active: remoteMachineLocked ? !!draft.machine?.workDir : cloudPlaceSelected ? draft.workspace.kind === 'git' : (draft.workspace.kind !== 'local' || localPathMissing),
                        warning: !remoteMachineLocked && !cloudPlaceSelected && localPathMissing,
                        locked: remoteMachineLocked && !onListRemoteDirs,
                        noMenu: (remoteMachineLocked && !onListRemoteDirs) || (cloudPlaceSelected && !cloudCodingWorkspaceEditable),
                        displayOnly: cloudPlaceSelected && !cloudCodingWorkspaceEditable,
                        title: remoteMachineLocked
                            ? (onListRemoteDirs
                                ? tailText(lang ?? "", "Choose a working directory on that computer", "选择对方电脑上的工作目录")
                                : REMOTE_LOCKED_TITLE)
                            : cloudPlaceSelected && !cloudCodingWorkspaceEditable
                                ? cloudWorkspaceTitle
                                : localPathMissing
                                    ? (tailText(lang ?? "", "Coding tasks need a local directory", "编程任务需要选择本地目录"))
                                    : expertSpecified
                                        ? (tailText(lang ?? "", "Choose a local working directory", "可选择本地工作目录"))
                                        : undefined,
                    })}
                    <button
                        type="button"
                        className="mc-taskcfg-more"
                        data-testid="task-config-more"
                        data-customized={advancedCustomized ? "true" : "false"}
                        disabled={disabled}
                        aria-expanded={moreOpen}
                        aria-controls={advancedId}
                        title={moreOpen
                            ? tailText(lang ?? "", "Hide model and run window", "收起模型与运行时段")
                            : advancedCustomized
                                ? tailText(lang ?? "", "Model or run window is set", "已设置模型或运行时段")
                                : tailText(lang ?? "", "Model and run window", "模型与运行时段")}
                        onClick={toggleMore}
                    >
                        {moreLabel}
                        <TaskConfigIcon name="chevronsRight" size={13} />
                    </button>
                    </div>
                    {moreOpen && (
                        <div className="mc-taskcfg-row mc-taskcfg-row--more" id={advancedId} data-testid="task-config-advanced">
                            {renderChip('model', "task-config-chip-model", tailText(lang ?? "", "Model", "模型"), modelChipText, {
                                active: modelChip.pinned,
                                locked: modelChip.remote,
                                noMenu: modelChip.remote,
                                valueMaxWidth: 360,
                                title: modelChip.remote
                                    ? REMOTE_LOCKED_TITLE
                                    : [
                                        String(modelChipText || "").trim(),
                                        tailText(lang ?? "", "Starts from model assignment. A change here affects only this task.", "默认来自模型分配。在这里改只影响这个任务。"),
                                    ].filter(Boolean).join("\n"),
                            })}
                            {renderChip('window', "task-config-chip-window", tailText(lang ?? "", "Window", "运行时段"), runWindowChipLabel(draft.runWindow, (lang || (isZh ? "zh-Hans" : "en"))), {
                                active: scheduledWindow,
                                locked: remoteMachineLocked,
                                noMenu: remoteMachineLocked,
                                title: remoteMachineLocked ? (REMOTE_LOCKED_TITLE) : tailText(lang ?? "", "Run now, or set a start and optional end", "立即执行，或设定开始和结束时间"),
                            })}
                        </div>
                    )}
                </>
            )}
            </div>
            {classifyingType && (
                <div
                    className="mc-taskcfg-type-status"
                    data-testid="task-type-classifying"
                    role="status"
                    aria-live="polite"
                    aria-busy="true"
                    style={{ position: "absolute", top: 0, left: 0 }}
                >
                    <span className="mc-taskcfg-type-status__spin" aria-hidden="true" />
                    <span>{taskTypeClassifyingLabel(lang)}</span>
                </div>
            )}

            {shownMenu === 'machine' && showMachineChip && (
                <MachinePickerPopover
                    anchor={chipRefs.machine.current}
                    theme={t}
                    lang={lang}
                    machines={remoteMachines || []}
                    current={draft.machine}
                    cloudEnabled={cloudPlace.enabled}
                    cloudSelected={cloudPlaceSelected}
                    onSelectLocal={() => { onChange(withTaskPlace(draft, 'local')); closeMenu('machine'); }}
                    onSelectCloud={() => { onChange(withTaskPlace(draft, 'cloud')); closeMenu('machine'); }}
                    onSelectMachine={(target) => { onChange(withMachine(draft, target)); closeMenu('machine'); }}
                    onClose={() => closeMenu('machine')}
                />
            )}
            {shownMenu === 'type' && (
                <TypePickerPopover
                    anchor={chipRefs.type.current}
                    theme={t}
                    lang={lang}
                    taskType={draft.taskType}
                    onSelect={selectType}
                    onClose={() => closeMenu('type')}
                />
            )}
            {shownMenu === 'model' && !draft.machine && (
                <TaskModelPickerPopover
                    anchor={chipRefs.model.current}
                    theme={t}
                    lang={lang}
                    providers={modelCatalog?.providers || []}
                    assignment={modelAssignment}
                    providerId={draft.llmProviderId || ""}
                    model={draft.llmModel || ""}
                    pinned={taskModelPinned(draft)}
                    onFollow={() => onChange(withTaskModel(draft, "", ""))}
                    onPick={(providerId, nextModel) => onChange(withTaskModel(draft, providerId, nextModel))}
                    onClose={() => closeMenu('model')}
                    coding={draft.taskType === "coding" ? {
                        follows: codingUsesAssignment(draft),
                        providerId: (taskCodingModelPinned(draft) ? draft.llmCodingProviderId : codingAssignment?.providerId) || "",
                        model: (taskCodingModelPinned(draft) ? draft.llmCodingModel : codingAssignment?.model) || "",
                        assignment: codingAssignment,
                        onFollow: () => onChange(withCodingAssignment(draft)),
                        onPick: (providerId, nextModel) => onChange(withTaskCodingModel(draft, providerId, nextModel)),
                    } : undefined}
                />
            )}
            {shownMenu === 'expert' && (
                <ExpertPickerPopover
                    anchor={chipRefs.expert.current}
                    theme={t}
                    lang={lang}
                    selectedExpertId={draft.expertId}
                    experts={experts}
                    workflowLocked={expertLocked}
                    onSelect={selectExpert}
                    onOpenMarket={onOpenMarket}
                    onClose={() => closeMenu('expert')}
                />
            )}
            {shownMenu === 'latex' && showLatexTemplate && (
                <LatexTemplatePickerPopover
                    anchor={chipRefs.latex.current}
                    theme={t}
                    lang={lang}
                    templates={latexTemplates || []}
                    selectedTemplateId={latexTemplateId}
                    onSelect={(id, name) => { onChange(withLatexTemplate(draft, id, name)); closeMenu('latex'); }}
                    onClose={() => closeMenu('latex')}
                />
            )}
            {shownMenu === 'ppt' && showPPTTemplate && (
                <PPTTemplatePickerPopover
                    anchor={chipRefs.ppt.current}
                    theme={t}
                    lang={lang}
                    templates={pptTemplates || []}
                    selectedTemplateId={pptTemplateId}
                    onSelect={(id, name) => { onChange(withPPTTemplate(draft, id, name)); closeMenu('ppt'); }}
                    onRename={onRenamePPTTemplate}
                    onClose={() => closeMenu('ppt')}
                />
            )}
            {shownMenu === 'workflow' && !showExpertTemplate && (
                <WorkflowPickerPopover
                    anchor={chipRefs.workflow.current}
                    theme={t}
                    lang={lang}
                    workflows={workflows}
                    selectedWorkflowId={draft.workflowTemplateId}
                    expertLocked={workflowLocked}
                    hasMoreWorkflows={hasMoreWorkflows}
                    onShowAllWorkflows={onShowAllWorkflows}
                    onSelect={selectWorkflow}
                    onPickTemplateParams={handlePickTemplateParams}
                    onClose={() => closeMenu('workflow')}
                />
            )}
            {shownMenu === 'workspace' && draft.machine && onListRemoteDirs && (
                <RemoteDirPickerPopover
                    anchor={chipRefs.workspace.current}
                    theme={t}
                    lang={lang}
                    machine={draft.machine}
                    current={draft.machine.workDir || ""}
                    onList={onListRemoteDirs}
                    onSelect={(workDir) => { onChange(withMachineWorkDir(draft, workDir)); closeMenu('workspace'); }}
                    onClose={() => closeMenu('workspace')}
                />
            )}
            {shownMenu === 'workspace' && !draft.machine && (
                <WorkspacePickerPopover
                    anchor={chipRefs.workspace.current}
                    theme={t}
                    lang={lang}
                    workspace={draft.workspace}
                    taskType={draft.taskType}
                    recentLocalPaths={recentLocalPaths}
                    cloudWorkspaces={cloudWorkspaces}
                    onSelectLocal={(path) => { onChange(withLocalWorkspace(draft, path)); closeMenu('workspace'); }}
                    onSelectCloud={(id, name) => { onChange(withCloudWorkspace(draft, id, name)); closeMenu('workspace'); }}
                    onSelectRemote={(remote: RemoteTarget) => { onChange(withRemoteWorkspace(draft, remote)); closeMenu('workspace'); }}
                    onBrowseLocal={onBrowseLocal}
                    onCreateCloud={onCreateCloud}
                    onRenameCloud={onRenameCloud}
                    expertWorkspaceLocked={expertWorkspaceLocked}
                    cloudCodingOnly={cloudCodingWorkspaceEditable}
                    onOpenGit={() => {
                        setMenu(null);
                        setGitDialogOpen(true);
                    }}
                    onClose={() => closeMenu('workspace')}
                />
            )}
            {gitDialogOpen && (
                <CloudGitConnectDialog
                    lang={lang || (isZh ? "zh-Hans" : "en")}
                    mode="select"
                    selectPlace={cloudPlaceSelected ? 'cloud' : 'local'}
                    initialView={draft.workspace.kind === 'git' && draft.workspace.git ? {
                        connected: true,
                        service: draft.workspace.git.service,
                        origin: draft.workspace.git.origin,
                        repo: draft.workspace.git.repo,
                        ref: draft.workspace.git.ref,
                        dir: draft.workspace.git.dir,
                    } : undefined}
                    initialDestDir={draft.workspace.kind === 'git' ? (draft.workspace.git?.destDir || '') : ''}
                    onBrowseDestDir={onBrowseLocal}
                    onSelect={(selection: GitWorkspaceSelection) => {
                        onChange(withGitWorkspace(draft, selection));
                        setGitDialogOpen(false);
                    }}
                    onClose={() => setGitDialogOpen(false)}
                />
            )}
            {shownMenu === 'window' && (
                <RunWindowPopover
                    anchor={chipRefs.window.current}
                    theme={t}
                    lang={lang}
                    runWindow={draft.runWindow}
                    onChange={(next) => onChange(withRunWindow(draft, next))}
                    onClose={() => closeMenu('window')}
                />
            )}
        </div>
    );
}

function openDatetimePicker(input: HTMLInputElement | null) {
    if (!input) return;
    try {
        if (typeof input.showPicker === "function") {
            input.showPicker();
            return;
        }
    } catch {
        // WebView2 rejects showPicker outside a direct gesture.
    }
    input.focus({ preventScroll: true });
}

function RunWindowDatetimeField({
    label,
    testId,
    pickerLabel,
    value,
    min,
    theme: t,
    onValue,
}: {
    label: string;
    testId: string;
    pickerLabel: string;
    value: string;
    min?: string;
    theme: Theme;
    onValue: (value: string) => void;
}) {
    const inputRef = useRef<HTMLInputElement | null>(null);
    const field: CSSProperties = {
        width: "100%",
        boxSizing: "border-box",
        height: 32,
        borderRadius: 8,
        border: `1px solid ${t.fieldBorder}`,
        background: t.fieldBg,
        color: t.text,
        padding: "0 36px 0 8px",
        fontSize: 13,
        fontFamily: "system-ui, -apple-system, sans-serif",
        colorScheme: t.isDark ? "dark" : "light",
    };
    return (
        <div>
            <label htmlFor={testId} style={{ display: "block", fontSize: 12, color: t.textMuted, marginBottom: 4 }}>{label}</label>
            <span className="mc-taskcfg-datetime-wrap">
                <input
                    ref={inputRef}
                    id={testId}
                    className="mc-taskcfg-datetime"
                    data-testid={testId}
                    type="datetime-local"
                    value={value}
                    min={min}
                    onChange={(event) => onValue(event.target.value)}
                    style={field}
                />
                <button
                    type="button"
                    className="mc-taskcfg-datetime-btn"
                    data-testid={`${testId}-picker`}
                    aria-label={pickerLabel}
                    style={{ color: t.text }}
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={() => openDatetimePicker(inputRef.current)}
                >
                    <TaskConfigIcon name="calendar" size={15} />
                </button>
            </span>
        </div>
    );
}

function RunWindowPopover({
    anchor,
    theme: t,
    lang,
    runWindow,
    onChange,
    onClose,
}: {
    anchor: HTMLElement | null;
    theme: Theme;
    lang?: string;
    runWindow?: RunWindow;
    onChange: (next: RunWindow) => void;
    onClose: () => void;
}) {
    const scheduled = runWindow?.mode === "scheduled";
    const startValue = runWindow?.startAt || "";
    const endValue = runWindow?.endAt || "";
    const chooseImmediate = () => {
        onChange({ mode: "immediate", startAt: "", endAt: "" });
        onClose();
    };
    const chooseScheduled = () => {
        onChange({
            mode: "scheduled",
            startAt: startValue || nextHourLocalValue(),
            endAt: endValue,
        });
    };
    return (
        <TaskConfigPopoverShell anchor={anchor} theme={t} onClose={onClose} width={360} data-testid="task-config-popover-window">
            <div style={{ padding: "8px 10px 12px" }}>
                <div
                    role="button"
                    tabIndex={0}
                    data-testid="run-window-immediate"
                    className="mc-taskcfg-item"
                    onClick={chooseImmediate}
                    onKeyDown={popoverItemKeyDown(chooseImmediate)}
                    style={{
                        padding: "8px 10px",
                        borderRadius: 10,
                        cursor: "pointer",
                        fontSize: 13.5,
                        fontWeight: scheduled ? 400 : 600,
                        color: scheduled ? t.text : t.btnColor,
                        background: scheduled ? "transparent" : `color-mix(in srgb, ${t.btnColor} 9%, ${t.bg})`,
                    }}
                >
                    {tailText(lang ?? "", "Now", "立即")}
                    <span style={{ display: "block", fontSize: 12, fontWeight: 400, color: t.textMuted, marginTop: 2 }}>
                        {tailText(lang ?? "", "Start as soon as the task is created", "创建后马上执行")}
                    </span>
                </div>
                <div
                    role="button"
                    tabIndex={0}
                    data-testid="run-window-scheduled"
                    className="mc-taskcfg-item"
                    onClick={chooseScheduled}
                    onKeyDown={popoverItemKeyDown(chooseScheduled)}
                    style={{
                        padding: "8px 10px",
                        borderRadius: 10,
                        cursor: "pointer",
                        fontSize: 13.5,
                        fontWeight: scheduled ? 600 : 400,
                        color: scheduled ? t.btnColor : t.text,
                        background: scheduled ? `color-mix(in srgb, ${t.btnColor} 9%, ${t.bg})` : "transparent",
                    }}
                >
                    {tailText(lang ?? "", "Scheduled", "定时")}
                    <span style={{ display: "block", fontSize: 12, fontWeight: 400, color: t.textMuted, marginTop: 2 }}>
                        {tailText(lang ?? "", "Wait until the start time. Leave the end empty to run until the work finishes", "到开始时间再执行。结束时间可不填，不填则任务完成即结束")}
                    </span>
                </div>
                {scheduled && (
                    <div style={{ display: "grid", gap: 10, padding: "8px 10px 0" }}>
                        <RunWindowDatetimeField
                            label={tailText(lang ?? "", "Start", "开始")}
                            testId="run-window-start"
                            pickerLabel={tailText(lang ?? "", "Choose start time", "选择开始时间")}
                            value={startValue}
                            min={toDatetimeLocalValue(new Date())}
                            theme={t}
                            onValue={(startAt) => onChange({ mode: "scheduled", startAt, endAt: endValue })}
                        />
                        <RunWindowDatetimeField
                            label={tailText(lang ?? "", "End (optional)", "结束（可选）")}
                            testId="run-window-end"
                            pickerLabel={tailText(lang ?? "", "Choose end time", "选择结束时间")}
                            value={endValue}
                            min={startValue || undefined}
                            theme={t}
                            onValue={(endAt) => onChange({ mode: "scheduled", startAt: startValue, endAt })}
                        />
                    </div>
                )}
            </div>
        </TaskConfigPopoverShell>
    );
}

/** 任务类型弹层（会话 / 编程）。 */
function TypePickerPopover({
    anchor,
    theme: t,
    lang,
    taskType,
    onSelect,
    onClose,
}: {
    anchor: HTMLElement | null;
    theme: Theme;
    lang?: string;
    taskType: TaskType;
    onSelect: (taskType: TaskType) => void;
    onClose: () => void;
}) {
    const options: { value: TaskType; icon: "chat" | "code"; title: string; desc: string }[] = [
        { value: 'chat', icon: "chat", title: tailText(lang ?? "", "Chat", "会话"), desc: tailText(lang ?? "", "Conversational task; workspace can be local / cloud / remote", "直接对话完成任务；工作空间可选本地 / 云端 / 远程") },
        { value: 'coding', icon: "code", title: tailText(lang ?? "", "Coding", "编程"), desc: tailText(lang ?? "", "Develop in a repo; workspace can be local / remote", "在代码仓库中开发；工作空间可选本地 / 远程") },
    ];
    return (
        <TaskConfigPopoverShell anchor={anchor} theme={t} onClose={onClose} width={400} data-testid="task-config-popover-type">
            <div style={{ padding: "6px 8px 10px", overflowY: "auto" }}>
                {options.map((opt) => {
                const selected = taskType === opt.value;
                const item: CSSProperties = {
                    display: "flex",
                    alignItems: "center",
                    gap: 10,
                    padding: "9px 10px",
                    borderRadius: 10,
                    cursor: "pointer",
                    fontSize: 13.5,
                    color: selected ? t.btnColor : t.text,
                    fontWeight: selected ? 600 : 400,
                    background: selected ? `color-mix(in srgb, ${t.btnColor} 9%, ${t.bg})` : "transparent",
                    fontFamily: "system-ui, -apple-system, sans-serif",
                    userSelect: "none",
                };
                const iconBox: CSSProperties = {
                    width: 28,
                    height: 28,
                    borderRadius: 8,
                    background: `color-mix(in srgb, ${t.btnColor} 7%, ${t.fieldBg})`,
                    color: t.btnColor,
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "center",
                    flex: "0 0 28px",
                };
                return (
                    <div
                        key={opt.value}
                        role="button"
                        tabIndex={0}
                        data-testid={`type-item-${opt.value}`}
                        className="mc-taskcfg-item"
                        style={item}
                        onClick={() => onSelect(opt.value)}
                        onKeyDown={popoverItemKeyDown(() => onSelect(opt.value))}
                    >
                        <span style={iconBox}><TaskConfigIcon name={opt.icon} size={15} /></span>
                        <span style={{ flex: 1, minWidth: 0 }}>
                            {opt.title}
                            <span style={{ display: "block", fontSize: 12, fontWeight: 400, color: selected ? t.btnColor : t.textMuted, marginTop: 1 }}>
                                {opt.desc}
                            </span>
                        </span>
                        {selected && <TaskConfigIcon name="check" size={14} />}
                    </div>
                );
            })}
            </div>
        </TaskConfigPopoverShell>
    );
}


/** 位置弹层：本机，开通后紧跟云端，再是各远控被控机器（离线/仅查看不可选）。 */
function MachinePickerPopover({
    anchor,
    theme: t,
    lang,
    machines,
    current,
    cloudEnabled,
    cloudSelected,
    onSelectLocal,
    onSelectCloud,
    onSelectMachine,
    onClose,
}: {
    anchor: HTMLElement | null;
    theme: Theme;
    lang?: string;
    machines: RemoteMachineOption[];
    current?: MachineTarget | null;
    cloudEnabled: boolean;
    cloudSelected: boolean;
    onSelectLocal: () => void;
    onSelectCloud: () => void;
    onSelectMachine: (target: MachineTarget) => void;
    onClose: () => void;
}) {
    const isZh = !!lang?.startsWith("zh");
    const localSelected = current == null && !cloudSelected;
    const row = (
        testId: string,
        icon: TaskConfigIconName,
        title: string,
        desc: string,
        selected: boolean,
        enabled: boolean,
        onPick: () => void,
    ) => {
        const item: CSSProperties = {
            display: "flex",
            alignItems: "center",
            gap: 10,
            padding: "9px 10px",
            borderRadius: 10,
            cursor: enabled ? "pointer" : "not-allowed",
            opacity: enabled ? 1 : 0.5,
            fontSize: 13.5,
            color: selected ? t.btnColor : t.text,
            fontWeight: selected ? 600 : 400,
            background: selected ? `color-mix(in srgb, ${t.btnColor} 9%, ${t.bg})` : "transparent",
            fontFamily: "system-ui, -apple-system, sans-serif",
            userSelect: "none",
        };
        const iconBox: CSSProperties = {
            width: 28,
            height: 28,
            borderRadius: 8,
            background: `color-mix(in srgb, ${t.btnColor} 7%, ${t.fieldBg})`,
            color: t.btnColor,
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            flex: "0 0 28px",
        };
        return (
            <div
                key={testId}
                role="button"
                tabIndex={enabled ? 0 : -1}
                data-testid={testId}
                className="mc-taskcfg-item"
                style={item}
                onClick={() => { if (enabled) onPick(); }}
                onKeyDown={enabled ? popoverItemKeyDown(onPick) : undefined}
            >
                <span style={iconBox}><TaskConfigIcon name={icon} size={15} /></span>
                <span style={{ flex: 1, minWidth: 0 }}>
                    {title}
                    <span style={{ display: "block", fontSize: 12, fontWeight: 400, color: selected ? t.btnColor : t.textMuted, marginTop: 1 }}>
                        {desc}
                    </span>
                </span>
                {selected && <TaskConfigIcon name="check" size={14} />}
            </div>
        );
    };
    return (
        <TaskConfigPopoverShell anchor={anchor} theme={t} onClose={onClose} width={400} data-testid="task-config-popover-machine">
            <div style={{ padding: "6px 8px 10px", overflowY: "auto" }}>
                {row(
                    "machine-item-local",
                    "home",
                    tailText(lang ?? "", "This computer", "本机"),
                    tailText(lang ?? "", "Create and run the task here", "在本机创建并执行任务"),
                    localSelected,
                    true,
                    () => onSelectLocal(),
                )}
                {cloudEnabled ? row(
                    "machine-item-cloud",
                    "cloud",
                    tailText(lang ?? "", "Cloud", "云端"),
                    tailText(lang ?? "", "Create and run the task in the cloud", "在云端创建并执行任务"),
                    cloudSelected,
                    true,
                    () => onSelectCloud(),
                ) : null}
                {machines.map((m) => {
                    const enabled = m.online && m.operate;
                    const desc = !m.online
                        ? tailText(lang ?? "", "Offline", "离线")
                        : !m.operate
                            ? tailText(lang ?? "", "View only", "仅查看")
                            : tailText(lang ?? "", "Create and run on this computer", "在对方电脑上创建并执行");
                    return row(
                        `machine-item-${m.grantId}`,
                        "monitor",
                        m.machineName || (isZh ? "远程电脑" : "Remote computer"),
                        desc,
                        current?.grantId === m.grantId,
                        enabled,
                        () => onSelectMachine({ grantId: m.grantId, machineName: m.machineName }),
                    );
                })}
            </div>
        </TaskConfigPopoverShell>
    );
}

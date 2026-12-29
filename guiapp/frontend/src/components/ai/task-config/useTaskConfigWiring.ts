import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { EventsOn } from "../../../../wailsjs/runtime";
import {
    AbandonUnopenedFreshLatexTask,
    CloudWorkspaceEntitlement,
    CreateCloudWorkspace,
    CreateRunWindowTask,
    CreateTaskUnified,
    RenameCloudWorkspace,
    SuggestNewTaskExpert,
    SuggestNewTaskType,
    EnsureCodingWorkbenchArmed,
    ListExperts,
    ListLatexTemplates,
    ListManagedIndustryExperts,
    GetCloudSrvChoice,
    GetMaclawLLMProfilePanelState,
    ListWorkflowTemplateSummaries,
    SelectWorkingDir,
    SetTabWorkingDir,
} from "../../../../wailsjs/go/main/App";
import {
    EVENT_EXPERT_INSTALLED,
    EVENT_EXPERTS_CHANGED,
    EVENT_NEW_TASK_WIZARD_BLOCKED,
    EVENT_OPEN_CREATE_TASK_LINK,
    EVENT_OPEN_NEW_TASK_WIZARD,
    EVENT_OPEN_TASK_LAUNCH,
    type OpenTaskLaunchDetail,
} from "../../../constants/events";
import type { CreateTaskLink } from "../../../utils/createTaskLink";
import { openExpertConversation } from "../../../utils/expertConversationNavigation";
import type { WelcomePromptSubmitMeta } from "../AssistantWelcomeView";
import { isCloudWorkspacePath } from "../codingTaskMode";
import { builtinExpertIcon, expertDefinitionFromInstallResult, expertTabId, overlayInstalledItems, parseExpertListJSON, parseInstalledManagedIndustryExpertsJSON } from "../expertTypes";
import { extractErrorMessage } from "../participantAddError";
import { applyComposeActionToText, goalCreateCommand, hopCreateCommand, isBtwCommandText, isConversationBranchCommandText, isHistoryResetCommandText, normalizeInstallCommandText, type ComposeAction } from "../composeAction";
import { buildOutgoingMessageMulti } from "../useAIAssistant";
import { draftFromCreateTaskLink } from "./createTaskLinkDraft";
import { codingDirectoryRequired, defaultTaskDraft, draftFromWizardSeed, hasWizardSeedContent, isDraftDefault, localPathKey, withCloudWorkspace, withExpert, withMachine, withTaskPlace, withTaskType, type MachineTarget, type NewTaskWizardSeed, type TaskDraft } from "./taskDraft";
import { startCloudAgentFromNewTask } from "../../layout/cloudAgentAssistant";
import { cloudTaskPlaceSnapshot } from "../../layout/taskPlace";
import { remoteAssistantActive, remoteMachineTargetSnapshot, remoteOpenTask, useRemoteMachineTarget } from "../../layout/remoteAssistantSession";
import { suggestedExpertForDraft, type NewTaskExpertSuggestion } from "./taskExpertSuggest";
import { mismatchedTaskType, taskTypeMismatchCopy, taskTypeStatusTiming, type NewTaskTypeSuggestion } from "./taskTypeSuggest";
import { isRunWindowScheduled, runWindowCreatedNotice, runWindowCreateRequest, validateRunWindow } from "./runWindow";
import { dispatchDueRunWindows, launchRunWindowTask } from "./runWindowDispatch";
import { bindNewTaskCoverDismiss, setNewTaskCoverHeld } from "./newTaskCoverHold";
import {
    createLatexDocumentForTask,
    isLatexExpertId,
    LATEX_EXPERT_ID,
    latexPaperTaskMessage,
    parseLatexTemplateLibrary,
    type LatexTemplate,
} from "../../../utils/latexTemplates";
import { isPPTMakerExpert, type PPTStyleChoiceOption } from "../pptStyleChoice";
import { runTaskConfigSend } from "./taskConfigSend";
import { taskModelCatalogFromPanel, type TaskModelCatalog } from "./taskModelChoice";

function sameLatexTemplateList(left: LatexTemplate[], right: LatexTemplate[]): boolean {
    if (left.length !== right.length) return false;
    for (let i = 0; i < left.length; i += 1) {
        if (left[i]?.id !== right[i]?.id || left[i]?.name !== right[i]?.name) return false;
    }
    return true;
}

function samePPTTemplateList(left: PPTStyleChoiceOption[], right: PPTStyleChoiceOption[]): boolean {
    if (left.length !== right.length) return false;
    for (let i = 0; i < left.length; i += 1) {
        if (
            left[i]?.id !== right[i]?.id
            || left[i]?.label !== right[i]?.label
            || left[i]?.summary !== right[i]?.summary
            || left[i]?.builtin !== right[i]?.builtin
            || left[i]?.accent !== right[i]?.accent
        ) return false;
    }
    return true;
}
import type { CloudWorkspaceOption } from "./WorkspacePickerPopover";
import type { RemoteDirListing } from "./RemoteDirPickerPopover";
import type { ExpertOption, RemoteMachineOption, WorkflowOption } from "./TaskConfigBar";
import { tailText } from "../../../i18n/mnTail"

/** Emoji for a launched expert. Catalog first, then the built-in set. */
function expertIconForLaunch(expertId: string | undefined, experts: ReadonlyArray<{ id?: string; icon?: string }>): string | undefined {
    const id = String(expertId || "").trim();
    if (!id) return undefined;
    const known = experts.find(item => item.id === id);
    return String(known?.icon || "").trim() || builtinExpertIcon(id) || undefined;
}

/** Human-readable size for the cloud workspace row subtitle. */
function formatCloudWorkspaceSize(bytes: number): string {
    const value = Number.isFinite(bytes) ? Math.max(0, bytes) : 0;
    if (value < 1024) return `${value} B`;
    if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
    if (value < 1024 * 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB`;
    return `${(value / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}

/** Localized status text for the entitlement workspace `status` field. */
function cloudWorkspaceStateLabel(status: unknown, isZh: boolean | string): string {
    const raw = (typeof status === "string" ? status : "").trim().toLowerCase();
    switch (raw) {
        case "active": return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Active", "可用");
        case "running": return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Running", "运行中");
        case "stopped": return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Stopped", "已停止");
        case "provisioning": return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Provisioning", "创建中");
        case "error":
        case "failed": return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Error", "异常");
        default: return raw || (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Unknown", "未知"));
    }
}

type RemoteControlOpBinding = (grantId: string, op: string, body: string) => Promise<string>;

/** RemoteControlOp is not in the generated wailsjs typings yet — look it up. */
function remoteControlOpBinding(): RemoteControlOpBinding | null {
    const fn = (window as unknown as { go?: { main?: { App?: { RemoteControlOp?: unknown } } } })
        .go?.main?.App?.RemoteControlOp;
    return typeof fn === 'function' ? (fn as RemoteControlOpBinding) : null;
}

type PrepareTaskGitWorkspaceBinding = (req: Record<string, unknown>) => Promise<{ work_dir?: string; warning?: string }>;
type ConnectTaskGitBinding = (projectPath: string, body: Record<string, unknown>) => Promise<unknown>;

function appMethodBinding<T>(name: string): T | null {
    const fn = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App?.[name];
    return typeof fn === 'function' ? (fn as T) : null;
}

/**
 * Everything the panel must hand in. Field names match the panel's own scope
 * one-to-one so the call site stays a plain shorthand object literal.
 */
export interface TaskConfigWiringOptions {
    activeTab: { id: string; type?: string };
    isLocalTabActive: boolean;
    lang?: string | null;
    taskListProp?: Array<{ working_dir?: unknown }> | null;
    inputRef: { current: HTMLTextAreaElement | null };
    inputValue: string;
    composeAction: unknown;
    inputLocked: boolean;
    /** 启动界面选择 = 新任务（默认）：把新任务创建页顶到最前，盖住恢复的
     * 会话。False turns nothing; the open runs once per false→true flip. */
    startupNewTaskHome?: boolean;
    /** True only while an agent turn is actually executing (busy or cancelling). A running turn no longer blocks the wizard: the welcome page opens over that conversation and the turn keeps running. */
    assistantBusy?: boolean;
    /** Live mic or an ACP mirror must keep the execution surface. The wizard does not cover those. */
    keepExecutionSurface?: boolean;
    /** Empty local startup guide. Sends from that page create a task, same as 新建任务. */
    localGuideVisible?: boolean;
    /** Attachments on the shared composer, snapshotted when a running turn is covered. */
    pendingAttachments?: readonly unknown[];
    /** Files chosen from the picker. They ride along on the new task's first message. */
    selectedFilePaths?: readonly string[];
    /** Puts composer text back on screen (local tab still visible). */
    showComposerText?: (text: string) => void;
    /** New-task screen draft. It is not the conversation composer's text. */
    guideInputValue?: string;
    guideInputRef?: { current: HTMLTextAreaElement | null };
    /** Files the new-task screen itself is holding. Empty unless that screen added them. */
    guidePendingAttachments?: readonly unknown[];
    guideSelectedFilePaths?: readonly string[];
    /**
     * Waits until a clipboard or drop save finishes, then returns that
     * composer's attachment paths. The React list is still stale until paint.
     */
    settleGuideAttachments?: () => Promise<readonly string[]>;
    settleSessionAttachments?: () => Promise<readonly string[]>;
    /** Clears the new-task draft only. */
    clearGuideDraft?: () => void;
    /** Writes the guide box. That box is visible only when this tab is not the local one. */
    updateGuideDraft?: (next: string, options?: { deferParent?: boolean }) => void;
    /** Hold the remote-cover flag so a seed clear stays on the local composer. */
    holdWizardComposer?: () => void;
    /** Write the local composer while that cover flag stays held. */
    fillLocalComposer?: (text: string) => void;
    replacePendingAttachments?: (items: unknown[]) => void;
    /** Picker files, restored with the covered conversation's composer. */
    replaceSelectedFilePaths?: (paths: string[]) => void;
    /**
     * The active tab's own transcript has a user or assistant turn.
     * Raw session messages are not a signal: other tabs' chats stay in that list.
     */
    activeChatVisible?: boolean;
    handleSend: (command?: string) => void;
    handleWelcomePromptSend: (text: string, meta?: WelcomePromptSubmitMeta) => unknown;
    clearComposerDraft: (options?: { clearAttachments?: boolean; focus?: boolean }) => void;
    getTabs: () => Array<{ id: string; type?: string }>;
    getTabState: (tabId: string) => { history?: unknown[]; newTaskWizard?: boolean } | null | undefined;
    saveTabState: (tabId: string, patch: { newTaskWizard: boolean }) => void;
    activateTab: (tabId: string) => void;
    setQueueInteractionStarted: (value: boolean) => void;
    setQueueEditDraftActive: (value: boolean) => void;
    setEditingEntryId: (value: string | null) => void;
    /** App dialog. A scheduled create confirms the start time here. */
    showAlert?: (message: string, title?: string) => Promise<void> | void;
    /**
     * Asks whether a command that does not match the selected type should
     * switch. Confirm switches. Cancel keeps the selected type. Both still
     * create the task. Missing means keep the selected type.
     */
    showConfirm?: (message: string, title?: string, options?: { confirmText?: string; cancelText?: string }) => Promise<boolean> | boolean;
}

/** The object AssistantWelcomeView consumes through its `taskConfig` prop. */
export interface TaskConfigPanelModel {
    draft: TaskDraft;
    onDraftChange: (draft: TaskDraft) => void;
    experts: ExpertOption[];
    workflows: WorkflowOption[];
    latexTemplates?: LatexTemplate[];
    onPrepareLatexTemplates?: () => void;
    pptTemplates?: PPTStyleChoiceOption[];
    onPreparePPTTemplates?: () => void;
    onRenamePPTTemplate?: (id: string, label: string) => void | Promise<void>;
    cloudWorkspaces?: CloudWorkspaceOption[];
    recentLocalPaths: string[];
    onBrowseLocal: () => Promise<string | null>;
    onCreateCloud?: (name: string) => void | Promise<void>;
    onRenameCloud?: (id: string, name: string) => void | Promise<void>;
    disabled: boolean;
    sending: boolean;
    error: string;
    defaultExpanded: boolean;
    /** 远控被控机器候选；非空时配置条显示「位置」chip。 */
    remoteMachines?: RemoteMachineOption[];
    /** 浏览对方电脑上的目录（remote_control list_dirs）；缺省 = 远控未就绪。 */
    onListRemoteDirs?: (grantId: string, path: string) => Promise<RemoteDirListing>;
    /** 位置 = 云端时工作空间 chip 的服务器说明（maclawsrv 选择）。 */
    cloudServerLabel?: string;
    /** 模型分配 catalog. The chip follows the row for the current task type. */
    modelCatalog?: TaskModelCatalog | null;
    /** Session-type reading is in flight. The bar shows the spinner until it finishes. */
    classifyingType: boolean;
}

export interface TaskConfigWiring {
    taskConfig: TaskConfigPanelModel;
    handleSendWithTaskConfig: () => void;
    handleWelcomePromptSendWithTaskConfig: (text: string, meta?: WelcomePromptSubmitMeta) => Promise<unknown>;
    /** Routes composer/queue text: /hop and goal commands open a task page, others send on the current page. */
    launchNewTaskFromText: (text: string, knownPaths?: readonly string[]) => Promise<boolean>;
    /** Welcome page is covering a live conversation so a new task can be created without stopping it. */
    wizardOverlay: boolean;
    dismissWizardOverlay: () => void;
}

/**
 * Owns new-task wizard (TaskConfigBar) state plus the send orchestration that
 * both the composer Enter path and the welcome-card path funnel through.
 * Extracted out of AIAssistantPanel to keep the panel under its line budget.
 */
export function useTaskConfigWiring(options: TaskConfigWiringOptions): TaskConfigWiring {
    const {
        activeTab, isLocalTabActive, lang, taskListProp,
        inputRef, inputValue, composeAction, inputLocked, assistantBusy = false, keepExecutionSurface = false, localGuideVisible = false,
        startupNewTaskHome = false,
        pendingAttachments, selectedFilePaths, showComposerText, guideInputValue = "", guideInputRef, guidePendingAttachments, guideSelectedFilePaths, settleGuideAttachments, settleSessionAttachments, clearGuideDraft, updateGuideDraft, holdWizardComposer, fillLocalComposer, replacePendingAttachments, replaceSelectedFilePaths, activeChatVisible = false,
        handleSend, handleWelcomePromptSend, clearComposerDraft,
        getTabs, getTabState, saveTabState,
        setQueueInteractionStarted, setQueueEditDraftActive, setEditingEntryId,
        showAlert, showConfirm,
    } = options;

    // --- New-task wizard (TaskConfigBar) wiring ---
    // Draft lives here — above both the composer Enter path and the welcome
    // card click path — so a non-default draft intercepts every send.
    const [taskConfigDraft, setTaskConfigDraft] = useState<TaskDraft>(() => defaultTaskDraft());
    const taskConfigDraftRef = useRef(taskConfigDraft);
    taskConfigDraftRef.current = taskConfigDraft;
    // Chip edits during a classification await. The render sync above follows
    // every setState, including a wizard reset, so the await must not read it.
    const chipEditDuringReadRef = useRef<TaskDraft | null>(null);
    const [taskConfigExperts, setTaskConfigExperts] = useState<ExpertOption[]>([]);
    const taskConfigExpertsRef = useRef(taskConfigExperts);
    taskConfigExpertsRef.current = taskConfigExperts;
    const taskConfigExpertsLoadGenRef = useRef(0);
    // Only the read already in flight when the install returned may omit the
    // new expert. Later reads replace this, so uninstall does not bring it back.
    const freshlyInstalledExpertsRef = useRef<Array<{ item: ExpertOption; stamp: number }>>([]);
    const [taskConfigWorkflows, setTaskConfigWorkflows] = useState<WorkflowOption[]>([]);
    const [taskConfigLatexTemplates, setTaskConfigLatexTemplates] = useState<LatexTemplate[]>([]);
    const latexListGenRef = useRef(0);
    const [taskConfigPPTTemplates, setTaskConfigPPTTemplates] = useState<PPTStyleChoiceOption[]>([]);
    const pptListGenRef = useRef(0);
    const [taskConfigCloudWorkspaces, setTaskConfigCloudWorkspaces] = useState<CloudWorkspaceOption[]>([]);
    const cloudListGenRef = useRef(0);
    const [taskConfigError, setTaskConfigError] = useState("");
    const [taskModelCatalog, setTaskModelCatalog] = useState<TaskModelCatalog | null>(null);
    const [taskConfigSending, setTaskConfigSending] = useState(false);
    const taskConfigSendingRef = useRef(false);
    /** True while the session-type status is on the config strip. The switch dialog opens after it clears. */
    const [classifyingTaskType, setClassifyingTaskType] = useState(false);
    /** Failure from the latest banner launch. A second click clears it before send. */
    const lastTaskConfigSendErrorRef = useRef("");
    /**
     * Exact command of a place-locked local coding seed that was applied.
     * Enter of that same sentence keeps the admin's 编程 choice. The guide
     * peels /goal and /hop before classifying, so that decision is taken on
     * the sentence still in the box; the peel itself still rewrites the
     * first message. Empty means classify as usual. A later seed that
     * replaces the draft clears it, and a qualifying seed writes its own
     * command. An open that never applies (no local tab, execution surface
     * stays up, or a reopen that keeps the draft) does not touch it. Success
     * and closing the cover clear it. A failed directory check leaves it so
     * the same command can be retried.
     */
    const bannerCodingCommandRef = useRef("");
    // The cover borrows the one shared draft. Closing it without sending puts
    // the previous draft back; a successful send drops this snapshot.
    const coveredDraftRef = useRef<TaskDraft | null>(null);
    const bannerCodingCommandLocksDraft = (text: string, draft: TaskDraft): boolean => {
        const locked = bannerCodingCommandRef.current;
        if (!locked || draft.taskType !== "coding") return false;
        return (text || "").trim() === locked;
    };
    // The new-task screen is showing. The conversation underneath stays mounted.
    const [wizardOverlay, setWizardOverlay] = useState(false);
    // 远控被控机器候选（SidebarTaskManagement 的 useTaskRemoteControl 发布）。
    const machineTarget = useRemoteMachineTarget();
    const wizardOverlayRef = useRef(false);
    wizardOverlayRef.current = wizardOverlay;
    /** Unsent composer captured when the welcome page covers a live turn. */
    const composerStashRef = useRef<{ text: string; attachments: unknown[]; selectedPaths: string[] } | null>(null);
    const dismissWizardOverlayRef = useRef<() => void>(() => {});

    // Experts + workflows load once per panel mount; failures degrade to empty
    // lists (the bar itself tolerates missing sources). Experts re-load when
    // the backend broadcasts experts:changed (market install/uninstall,
    // local save/delete, managed industry install). A market install also
    // posts the new expert immediately so the picker can use it before that
    // reload finishes.
    const rememberInstalledExpert = useCallback((raw: unknown) => {
        const expert = expertDefinitionFromInstallResult(raw);
        if (!expert) return;
        const option: ExpertOption & { updated_at?: string } = {
            id: expert.id,
            name: expert.name || expert.id,
            description: expert.description || "",
            icon: expert.icon || "",
            updated_at: expert.updated_at || "",
        };
        freshlyInstalledExpertsRef.current = [
            ...freshlyInstalledExpertsRef.current.filter(item => item.item.id !== option.id),
            { item: option, stamp: taskConfigExpertsLoadGenRef.current },
        ];
        setTaskConfigExperts(current => {
            const index = current.findIndex(item => item.id === option.id);
            if (index < 0) return [...current, option];
            const existing = current[index];
            if (existing.name === option.name && existing.description === option.description && existing.icon === option.icon) return current;
            const next = current.slice();
            next[index] = option;
            return next;
        });
    }, []);

    const loadTaskConfigExperts = useCallback(async () => {
        const gen = ++taskConfigExpertsLoadGenRef.current;
        try {
            const [personalResult, managedResult] = await Promise.all([
                Promise.resolve().then(() => ListExperts()).then(value => ({ ok: true, value })).catch(() => ({ ok: false, value: "" })),
                Promise.resolve().then(() => ListManagedIndustryExperts()).then(value => ({ ok: true, value })).catch(() => ({ ok: false, value: "" })),
            ]);
            if (gen !== taskConfigExpertsLoadGenRef.current) return;
            // A failed personal read must not replace the picker with an empty
            // catalog. The install result is already on screen.
            if (!personalResult.ok) return;
            const personalRaw = personalResult.value;
            const managedRaw = managedResult.ok ? managedResult.value : "";
            const personal = parseExpertListJSON(personalRaw);
            const seen = new Set(personal.map(e => e.id));
            const managed = parseInstalledManagedIndustryExpertsJSON(managedRaw).filter(e => !seen.has(e.id));
            const listed = [...personal, ...managed].map(e => ({
                id: e.id,
                name: e.name || e.id,
                description: e.description || "",
                icon: e.icon || "",
            }));
            const overlaid = overlayInstalledItems(listed, freshlyInstalledExpertsRef.current, gen);
            freshlyInstalledExpertsRef.current = overlaid.pending;
            setTaskConfigExperts(overlaid.list);
        } catch {
            // Keep the experts already on screen. A failed reload must not
            // clear the card that was just inserted from the install result.
        }
    }, []);

    useEffect(() => {
        void loadTaskConfigExperts();
    }, [loadTaskConfigExperts]);

    useEffect(() => {
        const off = EventsOn(EVENT_EXPERTS_CHANGED, () => { void loadTaskConfigExperts(); });
        return () => { if (typeof off === "function") off(); };
    }, [loadTaskConfigExperts]);

    useEffect(() => {
        const onInstalled = (event: Event) => {
            rememberInstalledExpert((event as CustomEvent<{ expert?: unknown }>).detail?.expert);
        };
        const onDeleted = (event: Event) => {
            const id = String((event as CustomEvent<{ expertId?: string }>).detail?.expertId || "");
            if (!id) return;
            freshlyInstalledExpertsRef.current = freshlyInstalledExpertsRef.current.filter(item => item.item.id !== id);
            setTaskConfigExperts(current => current.some(item => item.id === id) ? current.filter(item => item.id !== id) : current);
        };
        window.addEventListener(EVENT_EXPERT_INSTALLED, onInstalled);
        window.addEventListener("maclaw:expert-deleted", onDeleted);
        return () => {
            window.removeEventListener(EVENT_EXPERT_INSTALLED, onInstalled);
            window.removeEventListener("maclaw:expert-deleted", onDeleted);
        };
    }, [rememberInstalledExpert]);

    // Cloud workspaces load once per panel mount and re-load after the bar's
    // 「新建云端工作区…」 entry creates one (the entitlement response doubles
    // as the list); failures degrade to an empty list.
    const loadTaskConfigCloudWorkspaces = useCallback(async (): Promise<CloudWorkspaceOption[] | null> => {
        const gen = ++cloudListGenRef.current;
        try {
            const ent = await CloudWorkspaceEntitlement();
            if (gen !== cloudListGenRef.current) return null;
            const rows = (Array.isArray(ent?.workspaces) ? ent.workspaces : [])
                .map((row) => {
                    const id = String(row?.id || "").trim();
                    return {
                        id,
                        name: String(row?.name || "").trim() || id,
                        spec: formatCloudWorkspaceSize(Number(row?.retained_bytes) || Number(row?.used_bytes) || 0),
                        state: cloudWorkspaceStateLabel(row?.status, lang ?? ""),
                    };
                })
                .filter((row) => row.id);
            setTaskConfigCloudWorkspaces(rows);
            return rows;
        } catch {
            if (gen !== cloudListGenRef.current) return null;
            setTaskConfigCloudWorkspaces([]);
            return [];
        }
    }, [lang]);

    useEffect(() => {
        void loadTaskConfigCloudWorkspaces();
    }, [loadTaskConfigCloudWorkspaces]);

    // 云端任务运行所在的 maclawsrv（公有默认或私有节点）。位置切到云端时刷新一次，
    // 设置面板里改过选择后重新选云端也能拿到最新值；读取失败只留空标签。
    const [cloudSrvLabel, setCloudSrvLabel] = useState("");
    const cloudPlaceSelected = taskConfigDraft.place === 'cloud' && !taskConfigDraft.machine?.grantId;
    useEffect(() => {
        if (!cloudPlaceSelected) return;
        let cancelled = false;
        void (async () => {
            try {
                if (typeof GetCloudSrvChoice !== "function") return;
                const next = await GetCloudSrvChoice();
                if (cancelled) return;
                const nodeId = String(next?.node_id || "").trim();
                const nodes = Array.isArray(next?.nodes) ? next.nodes : [];
                if (!nodeId) {
                    setCloudSrvLabel(tailText(lang ?? "", "Public maclawsrv (default)", "公有 maclawsrv（默认）"));
                    return;
                }
                const node = nodes.find((n) => String(n?.node_id || "") === nodeId);
                const name = String(node?.name || "").trim() || nodeId;
                const address = String(node?.address || "").trim();
                const offline = node && !node.online ? ` · ${tailText(lang ?? "", "offline", "离线")}` : "";
                setCloudSrvLabel(`${tailText(lang ?? "", "Private maclawsrv", "私有 maclawsrv")} · ${name}${address ? ` · ${address}` : ""}${offline}`);
            } catch {
                if (!cancelled) setCloudSrvLabel("");
            }
        })();
        return () => { cancelled = true; };
    }, [cloudPlaceSelected, lang]);

    // The new-task picker collects a name before creating, so Hub does not
    // allocate a placeholder 工作区 N. The popover stays open; the new
    // workspace is selected on the draft once the list reloads.
    const handleTaskConfigCreateCloud = useCallback(async (name: string) => {
        const trimmed = name.trim();
        if (!trimmed) {
            throw new Error(tailText(lang ?? "", "Workspace name is required", "请填写工作区名称"));
        }
        try {
            const created = await CreateCloudWorkspace(trimmed);
            setTaskConfigError("");
            const loaded = await loadTaskConfigCloudWorkspaces();
            const id = String(created?.id || "").trim();
            const createdName = String(created?.name || trimmed).trim() || trimmed;
            if (id) {
                if (loaded) {
                    const merged = loaded.some((row) => row.id === id)
                        ? loaded.map((row) => row.id === id ? { ...row, name: createdName } : row)
                        : [{ id, name: createdName, spec: "0 B", state: tailText(lang ?? "", "Active", "可用") }, ...loaded];
                    setTaskConfigCloudWorkspaces(merged);
                }
                setTaskConfigDraft((prev) => withCloudWorkspace(prev, id, createdName));
            }
        } catch (err) {
            setTaskConfigError(extractErrorMessage(err) || (tailText(lang ?? "", "Failed to create cloud workspace", "新建云端工作区失败")));
            throw err;
        }
    }, [lang, loadTaskConfigCloudWorkspaces]);

    const handleTaskConfigRenameCloud = useCallback(async (id: string, name: string) => {
        const workspaceId = id.trim();
        const trimmed = name.trim();
        if (!workspaceId || !trimmed) {
            throw new Error(tailText(lang ?? "", "Workspace name is required", "请填写工作区名称"));
        }
        try {
            const renamed = await RenameCloudWorkspace(workspaceId, trimmed);
            setTaskConfigError("");
            const loaded = await loadTaskConfigCloudWorkspaces();
            const nextName = String(renamed?.name || trimmed).trim() || trimmed;
            if (loaded) {
                setTaskConfigCloudWorkspaces(loaded.map((row) => row.id === workspaceId ? { ...row, name: nextName } : row));
            }
            setTaskConfigDraft((prev) => {
                if (prev.workspace.kind !== "cloud" || prev.workspace.cloudWorkspaceId !== workspaceId) return prev;
                return withCloudWorkspace(prev, workspaceId, nextName);
            });
        } catch (err) {
            setTaskConfigError(extractErrorMessage(err) || (tailText(lang ?? "", "Failed to rename cloud workspace", "云端工作区改名失败")));
            throw err;
        }
    }, [lang, loadTaskConfigCloudWorkspaces]);

    useEffect(() => {
        let cancelled = false;
        void (async () => {
            try {
                const list = await ListWorkflowTemplateSummaries();
                if (cancelled) return;
                setTaskConfigWorkflows((Array.isArray(list) ? list : [])
                    .filter(w => !w.semanticOnly)
                    .map(w => ({
                        id: w.id,
                        title: w.title || w.id,
                        category: w.category || "",
                        phaseCount: w.phaseCount || 0,
                        requiresWorkingDir: !!w.requiresWorkingDir,
                        hasParamSlots: !!w.hasParamSlots,
                    })));
            } catch {
                if (!cancelled) setTaskConfigWorkflows([]);
            }
        })();
        return () => { cancelled = true; };
    }, []);

    // A cancelled or failed read must not stick. Opening the template menu
    // loads again, so a template imported after the first look shows up.
    const loadTaskConfigLatexTemplates = useCallback(async () => {
        const gen = ++latexListGenRef.current;
        try {
            const library = parseLatexTemplateLibrary(await ListLatexTemplates());
            if (gen !== latexListGenRef.current) return;
            setTaskConfigLatexTemplates((prev) => (sameLatexTemplateList(prev, library.templates) ? prev : library.templates));
        } catch {
            if (gen !== latexListGenRef.current) return;
        }
    }, []);

    useEffect(() => {
        if (!isLatexExpertId(taskConfigDraft.expertId)) return;
        void loadTaskConfigLatexTemplates();
    }, [loadTaskConfigLatexTemplates, taskConfigDraft.expertId]);

    const loadTaskConfigPPTTemplates = useCallback(async () => {
        const listFn = appMethodBinding<() => Promise<PPTStyleChoiceOption[]>>('ListPPTStyleChoices');
        if (!listFn) return;
        const gen = ++pptListGenRef.current;
        try {
            const raw = await listFn();
            if (gen !== pptListGenRef.current) return;
            const templates = Array.isArray(raw) ? raw.filter((item) => item?.id && item?.label) : [];
            setTaskConfigPPTTemplates((prev) => (samePPTTemplateList(prev, templates) ? prev : templates));
        } catch {
            if (gen !== pptListGenRef.current) return;
        }
    }, []);

    useEffect(() => {
        if (!isPPTMakerExpert(taskConfigDraft.expertId)) return;
        void loadTaskConfigPPTTemplates();
    }, [loadTaskConfigPPTTemplates, taskConfigDraft.expertId]);

    const handleRenamePPTTemplate = useCallback(async (id: string, label: string) => {
        const renameFn = appMethodBinding<(styleId: string, nextLabel: string) => Promise<{ id?: string; label?: string }>>('RenamePPTStyle');
        if (!renameFn) {
            throw new Error(tailText(lang ?? "", "Rename is unavailable", "当前暂不支持改名"));
        }
        const updated = await renameFn(id, label);
        const nextLabel = String(updated?.label || label).trim() || label;
        setTaskConfigPPTTemplates((prev) => prev.map((item) => (
            item.id === id ? { ...item, label: nextLabel } : item
        )));
        setTaskConfigDraft((prev) => {
            if (prev.pptTemplateId !== id) return prev;
            const next = { ...prev, pptTemplateName: nextLabel };
            taskConfigDraftRef.current = next;
            chipEditDuringReadRef.current = next;
            return next;
        });
    }, [lang]);

    // Recent local directories come from the existing task list (most recent
    // first); directories picked through the native browse dialog are
    // prepended so a fresh pick is immediately re-selectable.
    const [taskConfigBrowsedPaths, setTaskConfigBrowsedPaths] = useState<string[]>([]);
    const taskConfigRecentPaths = useMemo(() => {
        const dirs: string[] = [];
        const seen = new Set<string>();
        // The picker treats slash, case, and a trailing separator as one
        // directory. Counting the raw spelling here would spend the 8 slots
        // on duplicates and drop a later, different folder.
        const push = (path: string) => {
            if (dirs.length >= 8) return;
            const key = localPathKey(path);
            if (!key || key === "\\" || seen.has(key)) return;
            seen.add(key);
            dirs.push(path);
        };
        for (const path of taskConfigBrowsedPaths) push(path);
        for (const task of taskListProp || []) {
            if (dirs.length >= 8) break;
            const dir = String(task?.working_dir || "").trim();
            if (!dir || isCloudWorkspacePath(dir)) continue;
            push(dir);
        }
        return dirs;
    }, [taskListProp, taskConfigBrowsedPaths]);

    // Native directory picker (same binding as the task-management create
    // dialog). Empty string = cancelled; cloud-cache picks are refused like
    // the sidebar dialog does.
    const handleTaskConfigBrowseLocal = useCallback(async () => {
        try {
            const dir = await SelectWorkingDir();
            const path = String(dir || "").trim();
            if (!path) return null;
            if (isCloudWorkspacePath(path)) {
                setTaskConfigError(tailText(lang ?? "", "That folder is a cloud workspace cache. Pick another folder.", "该目录是云端工作区缓存目录，请选择其他目录"));
                return null;
            }
            setTaskConfigError("");
            setTaskConfigBrowsedPaths(prev => {
                const key = localPathKey(path);
                return [path, ...prev.filter(item => localPathKey(item) !== key)];
            });
            return path;
        } catch {
            return null;
        }
    }, [lang]);

    // 浏览对方电脑目录：remote_control list_dirs，供工作空间 chip 的远程目录弹层使用。
    const handleListRemoteDirs = useCallback(async (grantId: string, path: string): Promise<RemoteDirListing> => {
        const fn = remoteControlOpBinding();
        if (!fn) throw new Error(tailText(lang ?? "", "Remote control is not ready", "远程控制尚未就绪"));
        const raw = await fn(grantId, 'list_dirs', JSON.stringify({ path: (path || "").trim() }));
        try {
            const listing = (JSON.parse(raw || '{}') || {}) as RemoteDirListing;
            // The controlled side always fills path on success; an empty
            // reply means a stale build answered — fail loud, not "no subfolders".
            if (!listing.path) throw new Error("empty listing");
            // A malformed reply must not reach .map at render — clamp to arrays.
            if (!Array.isArray(listing.dirs)) listing.dirs = [];
            if (!Array.isArray(listing.roots)) listing.roots = [];
            return listing;
        } catch {
            throw new Error(tailText(lang ?? "", "Failed to read that folder", "目录读取失败"));
        }
    }, [lang]);

    const retireLocalWizardFlag = useCallback(() => {
        const localTab = getTabs().find(tab => tab.type === "local");
        if (localTab && getTabState(localTab.id)?.newTaskWizard) {
            saveTabState(localTab.id, { newTaskWizard: false });
        }
    }, [getTabState, getTabs, saveTabState]);

    const handoffComposer = useCallback((options?: { focus?: boolean }) => {
        // The seeded command has been consumed. The next guide send is a new one.
        bannerCodingCommandRef.current = "";
        coveredDraftRef.current = null;
        const next = defaultTaskDraft();
        // Publish before the next render. A repeated Enter in this turn must
        // not still see the scheduled draft and create another copy.
        taskConfigDraftRef.current = next;
        // The new-task screen over another tab has its own draft. Clearing the
        // shared composer would erase the conversation the user is coming back to.
        if (wizardOverlayRef.current && !isLocalTabActive) clearGuideDraft?.();
        else clearComposerDraft({ clearAttachments: true, focus: options?.focus !== false });
        setTaskConfigDraft(next);
        const coveredTurn = wizardOverlayRef.current;
        setWizardOverlay(false);
        if (coveredTurn) retireLocalWizardFlag();
        const covered = composerStashRef.current;
        composerStashRef.current = null;
        if (covered?.text) showComposerText?.(covered.text);
        if (covered?.attachments?.length) replacePendingAttachments?.(covered.attachments);
        if (covered?.selectedPaths?.length) replaceSelectedFilePaths?.(covered.selectedPaths);
    }, [clearComposerDraft, clearGuideDraft, isLocalTabActive, replacePendingAttachments, replaceSelectedFilePaths, retireLocalWizardFlag, showComposerText]);

    // A confident reading assigns an installed expert before the task is created.
    // No clear fit leaves 通用. An expert the user already chose, a workflow,
    // and a cloud or remote workspace stay as they are.
    const alignTaskExpertWithCommand = useCallback(async (command: string, draft: TaskDraft): Promise<TaskDraft> => {
        const text = (command || "").trim();
        if (!text || (draft.expertId || "").trim() || draft.workflowTemplateId !== null || draft.workspace.kind !== "local" || draft.machine != null) {
            return draft;
        }
        chipEditDuringReadRef.current = null;
        let suggestion: NewTaskExpertSuggestion | null = null;
        try {
            suggestion = await SuggestNewTaskExpert(text) as NewTaskExpertSuggestion;
        } catch (err) {
            console.warn("[task-expert] classify failed", err);
            suggestion = null;
        }
        // Only a chip edit during this await. A wizard reset updates the
        // render ref and must not replace the draft captured at send.
        const live = chipEditDuringReadRef.current ?? draft;
        if ((live.expertId || "").trim() || live.workflowTemplateId !== null || live.workspace.kind !== "local" || live.machine != null) {
            return live;
        }
        const pick = suggestedExpertForDraft(live, suggestion);
        if (!pick) return live;
        const updated = withExpert(live, pick.id, pick.name);
        chipEditDuringReadRef.current = updated;
        taskConfigDraftRef.current = updated;
        setTaskConfigDraft(updated);
        return updated;
    }, []);

    // A confident local or LLM reading that disagrees with the selected type
    // asks once. Agreeing updates the draft (coding drops a cloud workspace).
    // Refusing, a classifier failure, or no dialog keeps the selected type.
    // A type the user picked in the menu is kept and is not read.
    // Experts ignore the type, and a remote workspace already runs as remote
    // coding for both types, so those creates are not asked.
    const alignTaskTypeWithCommand = useCallback(async (command: string, draft: TaskDraft): Promise<TaskDraft> => {
        const text = (command || "").trim();
        if (!text || (draft.expertId || "").trim() || draft.workspace.kind === "remote" || draft.taskTypeExplicit) return draft;
        chipEditDuringReadRef.current = null;
        let suggestion: NewTaskTypeSuggestion | null = null;
        // A local hit can return before the next paint. Waiting to reveal
        // keeps an agreeing read from swapping the chips out and back.
        let revealedAt = 0;
        const reveal = () => {
            if (revealedAt) return;
            revealedAt = performance.now();
            setClassifyingTaskType(true);
        };
        const revealTimer = window.setTimeout(reveal, taskTypeStatusTiming.revealMs);
        try {
            suggestion = await SuggestNewTaskType(text) as NewTaskTypeSuggestion;
        } catch (err) {
            console.warn("[task-type] classify failed", err);
            suggestion = null;
        } finally {
            window.clearTimeout(revealTimer);
        }
        // A chip edit during this read wins. An explicit type, an expert,
        // or a remote workspace means the switch question no longer applies.
        const editedDuringRead = (): TaskDraft => chipEditDuringReadRef.current ?? draft;
        const chosenDuringRead = (): TaskDraft | null => {
            const live = editedDuringRead();
            if (live.taskTypeExplicit || (live.expertId || "").trim() || live.workspace.kind === "remote") return live;
            return null;
        };
        const chosen = chosenDuringRead();
        if (chosen) {
            setClassifyingTaskType(false);
            return chosen;
        }
        const next = mismatchedTaskType(draft.taskType, suggestion);
        if (next) {
            reveal();
            const remain = taskTypeStatusTiming.promptHoldMs - (performance.now() - revealedAt);
            if (remain > 0) await new Promise<void>((resolve) => { window.setTimeout(resolve, remain); });
            const chosenAfterHold = chosenDuringRead();
            if (chosenAfterHold) {
                setClassifyingTaskType(false);
                return chosenAfterHold;
            }
        }
        setClassifyingTaskType(false);
        if (!next) return editedDuringRead();
        const isZh = !!lang?.startsWith("zh");
        const copy = taskTypeMismatchCopy({
            current: draft.taskType,
            suggested: next,
            dropsCloud: draft.workspace.kind === "cloud" && next === "coding",
            isZh: (lang || (isZh ? "zh-Hans" : "en")),
        });
        let accepted = false;
        try {
            accepted = await Promise.resolve(showConfirm?.(copy.message, copy.title, {
                confirmText: copy.confirmText,
                cancelText: copy.cancelText,
            }) ?? false);
        } catch (err) {
            console.warn("[task-type] confirm failed", err);
            accepted = false;
        }
        const live = editedDuringRead();
        if (live.taskTypeExplicit || (live.expertId || "").trim() || live.workspace.kind === "remote") return live;
        if (!accepted) return live;
        const updated = withTaskType(live, next);
        chipEditDuringReadRef.current = updated;
        taskConfigDraftRef.current = updated;
        setTaskConfigDraft(updated);
        return updated;
    }, [lang, showConfirm]);

    const runConfiguredTaskSend = useCallback(async (rawText: string, sendOptions?: { force?: boolean; initialMessage?: string; classifyText?: string; preserveDraft?: boolean }): Promise<boolean> => {
        const force = sendOptions?.force === true;
        const initialMessage = (sendOptions?.initialMessage || "").trim();
        // In-flight guard covers the force path too: a wizard tab with an
        // all-default draft would otherwise double-create tasks on a quick
        // double-Enter (default drafts reach this function only via force).
        // Ref, not the state closure: a second Enter before re-render must not
        // start another create.
        if (taskConfigSendingRef.current) return false;
        taskConfigSendingRef.current = true;
        setTaskConfigSending(true);
        setTaskConfigError("");
        try {
            // A banner launch already chose type and place. Re-reading the
            // command would ask the user to switch, which drops that choice.
            // Local coding cannot create until a directory is picked, so that
            // choice has to survive the later Enter of the same command.
            let draft = taskConfigDraftRef.current;
            const instruction = sendOptions?.classifyText ?? rawText;
            if (sendOptions?.preserveDraft !== true && !bannerCodingCommandLocksDraft(instruction, draft)) {
                draft = await alignTaskExpertWithCommand(instruction, draft);
                draft = await alignTaskTypeWithCommand(instruction, draft);
            }
            const result = await runTaskConfigSend({
                text: rawText,
                draft,
                force,
                initialMessage: initialMessage || undefined,
                isZh: !!lang?.startsWith("zh"),
                lang: lang || undefined,
                bindings: {
                    createTaskUnified: (opts) => CreateTaskUnified(opts as unknown as Parameters<typeof CreateTaskUnified>[0]),
                    abandonFreshLatexTask: (projectPath) => AbandonUnopenedFreshLatexTask(projectPath),
                    ensureCodingArmed: (projectPath) => EnsureCodingWorkbenchArmed(projectPath),
                    openTaskLaunch: (nav) => {
                        const detail: OpenTaskLaunchDetail = {
                            projectPath: nav.projectPath,
                            taskTitle: nav.taskTitle,
                            initialMessage: nav.initialMessage,
                            agentMode: nav.agentMode,
                            cloudWorkspaceId: nav.cloudWorkspaceId,
                            fileWorkspaceId: nav.fileWorkspaceId,
                            remoteHost: nav.remoteHost,
                            remoteSafety: nav.remoteSafety,
                            remoteNeedsReconnect: nav.remoteNeedsReconnect,
                            warning: nav.warning,
                            noWorkflowInterception: nav.noWorkflowInterception,
                            deliverInitialMessage: true,
                            expertId: nav.expertId,
                            expertName: nav.expertName,
                            expertIcon: expertIconForLaunch(nav.expertId, taskConfigExpertsRef.current),
                            latexRelativePath: nav.latexRelativePath,
                        };
                        window.dispatchEvent(new CustomEvent(EVENT_OPEN_TASK_LAUNCH, { detail }));
                    },
                    openExpert: (nav) => {
                        const known = taskConfigExpertsRef.current.find((item) => item.id === nav.id);
                        openExpertConversation(
                            {
                                id: nav.id,
                                name: nav.name,
                                description: nav.description || known?.description,
                                icon: String(known?.icon || "").trim() || builtinExpertIcon(nav.id),
                            },
                            nav.initialMessage,
                            nav.latexDocument,
                            nav.projectPath,
                        );
                    },
                    createRemoteMachineTask: async ({ grantId, name, mode, text, workDir }) => {
                        const fn = remoteControlOpBinding();
                        if (!fn) throw new Error(tailText(lang ?? "", "Remote control is not ready", "远程控制尚未就绪"));
                        const raw = await fn(grantId, 'create_task', JSON.stringify({ name, mode, work_dir: (workDir || "").trim() }));
                        let projectPath = '';
                        try {
                            projectPath = String(JSON.parse(raw || '{}')?.task?.project_path || '').trim();
                        } catch { projectPath = ''; }
                        if (!projectPath) throw new Error(tailText(lang ?? "", "Failed to create task on that computer", "未能在对方电脑上创建任务"));
                        let warning = '';
                        if (text.trim()) {
                            try {
                                await fn(grantId, 'send_message', JSON.stringify({ project_path: projectPath, text }));
                            } catch (err) {
                                warning = tailText(lang ?? "", "Task created on that computer, but the first instruction was not sent", "任务已在对方电脑创建，但首条指令未发出");
                                console.warn("[task-config] remote first message failed", err);
                            }
                        }
                        return { projectPath, warning };
                    },
                    openRemoteMachineTask: ({ grantId, projectPath }) => remoteOpenTask(grantId, projectPath),
                    createCloudAgentTask: ({ name, kind, text, workflowTemplateId, workflowParams, expertId, gitWorkspace }) => startCloudAgentFromNewTask(name, kind, text, lang || "zh-Hans", { workflowTemplateId, workflowParams, expertId, gitWorkspace }),
                    prepareGitWorkspace: async (git) => {
                        const prepare = appMethodBinding<PrepareTaskGitWorkspaceBinding>("PrepareTaskGitWorkspace");
                        if (!prepare) {
                            throw new Error(tailText(lang ?? "", "Repository checkout is unavailable", "仓库拉取功能不可用"));
                        }
                        const res = await prepare({
                            service: git.service,
                            origin: git.origin,
                            repo: git.repo,
                            ref: git.ref || "",
                            dir: git.dir || "",
                            dest_dir: git.destDir || "",
                        });
                        return { workDir: String(res?.work_dir || "").trim(), warning: String(res?.warning || "").trim() || undefined };
                    },
                    connectTaskGit: async (projectPath, git) => {
                        const connect = appMethodBinding<ConnectTaskGitBinding>("ConnectTaskGit");
                        if (!connect) return;
                        await connect(projectPath, {
                            service: git.service,
                            origin: git.origin,
                            repo: git.repo,
                            ref: git.ref || "",
                            dir: git.dir || "",
                            ...(git.commitPolicy ? { commit_policy: git.commitPolicy } : {}),
                            source: git.source === "credential" && git.credentialId ? "credential" : "account",
                            ...(git.source === "credential" && git.credentialId ? { credential_id: git.credentialId } : {}),
                        });
                    },
                    materializeLatexDocument: async ({ projectPath, templateId, templateName, userText }) => {
                        let failure = "";
                        const document = await createLatexDocumentForTask(projectPath, templateId, "", lang || "zh-Hans", (message) => {
                            failure = message;
                        });
                        if (!document?.relative_path) {
                            throw new Error(failure || (tailText(lang ?? "", "The LaTeX document could not be created", "无法创建 LaTeX 文档")));
                        }
                        // Reusing a paper that is already in the chosen folder does
                        // not retarget the expert tab. Point the tools at that
                        // folder before the first message, or they stay on the
                        // directory the expert used last time.
                        const workspacePath = String(document.workspace_path || "").trim();
                        if (workspacePath) {
                            await SetTabWorkingDir(expertTabId(LATEX_EXPERT_ID), workspacePath);
                        }
                        return {
                            relativePath: document.relative_path,
                            initialMessage: latexPaperTaskMessage(lang || "zh-Hans", {
                                id: document.template_id || templateId,
                                name: document.template_name || templateName,
                            }, document, userText),
                        };
                    },
                },
            });
            if (!result.ok) {
                const message = result.error || (tailText(lang ?? "", "Failed to create task", "创建任务失败"));
                lastTaskConfigSendErrorRef.current = message;
                setTaskConfigError(message);
                return false;
            }
            // Success: the launch/expert handoff owns the first message. Reset
            // the composer and the wizard draft. The local guide stays the
            // new-task page — there is no default task to fall back to.
            // The empty guide stays a new-task page, so the next send creates
            // another task. A cover over a live conversation does not: that
            // chat's later sends must stay in the conversation.
            handoffComposer();
            return true;
        } catch (err) {
            const message = extractErrorMessage(err) || (tailText(lang ?? "", "Failed to create task", "创建任务失败"));
            lastTaskConfigSendErrorRef.current = message;
            setTaskConfigError(message);
            return false;
        } finally {
            taskConfigSendingRef.current = false;
            setTaskConfigSending(false);
        }
    }, [alignTaskExpertWithCommand, alignTaskTypeWithCommand, handoffComposer, lang]);

    // The local assistant guide is the new-task page. There is no default
    // task: a send from that page creates a task even when every chip stays
    // on its default. A live local conversation, and project-tab welcomes,
    // keep the legacy path.
    const isNewTaskWizardTabActive = useCallback((): boolean => {
        // The cover paints before the local tab is active. Enter in that gap
        // creates a task; it must not send into the conversation underneath.
        if (wizardOverlay) return true;
        if (!isLocalTabActive) return false;
        return localGuideVisible || !!getTabState(activeTab.id)?.newTaskWizard;
    }, [activeTab.id, getTabState, isLocalTabActive, localGuideVisible, wizardOverlay]);

    const collectGuideFilePaths = useCallback(async (): Promise<string[]> => {
        // Over another tab, the new-task screen must not send that tab's files.
        // A pathless paste is still copying when Enter arrives. Wait for that
        // save and read the hook's list, which is ahead of the next render.
        const separate = wizardOverlay && !isLocalTabActive;
        const settle = separate ? settleGuideAttachments : settleSessionAttachments;
        const pasted = settle
            ? [...await settle()]
            : (separate ? (guidePendingAttachments ?? []) : (pendingAttachments ?? [])).map((item) => {
                if (!item || typeof item !== "object") return "";
                return String((item as { filePath?: unknown }).filePath || "").trim();
            });
        const picked = [...(separate ? (guideSelectedFilePaths ?? []) : (selectedFilePaths ?? []))].map((path) => path.trim());
        return [...picked, ...pasted].filter((path, index, all) => path.length > 0 && all.indexOf(path) === index);
    }, [guidePendingAttachments, guideSelectedFilePaths, isLocalTabActive, pendingAttachments, selectedFilePaths, settleGuideAttachments, settleSessionAttachments, wizardOverlay]);

    const scheduleConfiguredTask = useCallback(async (named: string, initialMessage: string, classifyText = "", preserveDraft = false): Promise<boolean> => {
        const isZh = !!lang?.startsWith("zh");
        const check = validateRunWindow(taskConfigDraftRef.current.runWindow, new Date(), (lang || (isZh ? "zh-Hans" : "en")));
        if (!check.ok) {
            setTaskConfigError(check.error);
            return false;
        }
        if (typeof CreateRunWindowTask !== "function") {
            setTaskConfigError(tailText(lang ?? "", "Run windows are unavailable", "运行时段不可用"));
            return false;
        }
        if (taskConfigSendingRef.current) return false;
        taskConfigSendingRef.current = true;
        setTaskConfigSending(true);
        setTaskConfigError("");
        let created = false;
        let startAt = "";
        let endAt: string | undefined;
        try {
            let draft = taskConfigDraftRef.current;
            if (!preserveDraft && !bannerCodingCommandLocksDraft(classifyText, draft)) {
                draft = await alignTaskExpertWithCommand(classifyText, draft);
                draft = await alignTaskTypeWithCommand(classifyText, draft);
            }
            // 定时同样要求编程任务先选工作目录：保存时就拦下，而不是到点启动才失败。
            if (codingDirectoryRequired(draft)) {
                setTaskConfigError(tailText(
                    lang ?? "",
                    "Coding tasks need a working directory. Choose one under Workspace before scheduling.",
                    "编程任务必须先选择工作目录：请点开「工作空间」选择目录后再定时",
                ));
                return false;
            }
            startAt = draft.runWindow?.startAt || "";
            endAt = draft.runWindow?.endAt;
            await CreateRunWindowTask(runWindowCreateRequest(named, named, initialMessage, draft) as unknown as Parameters<typeof CreateRunWindowTask>[0]);
            created = true;
        } catch (err) {
            setTaskConfigError(extractErrorMessage(err) || (tailText(lang ?? "", "Could not schedule the task", "加入计划任务失败")));
            return false;
        } finally {
            // Hold the send lock through the confirmation. Releasing it here
            // lets a repeated Enter create a second task before the dialog opens.
            if (!created) {
                taskConfigSendingRef.current = false;
                setTaskConfigSending(false);
            }
        }
        const notice = runWindowCreatedNotice(named, startAt, endAt, (lang || (isZh ? "zh-Hans" : "en")));
        try {
            await Promise.resolve(showAlert?.(notice.message, notice.title));
        } catch (err) {
            console.warn("[run-window] created notice failed", err);
        } finally {
            try {
                handoffComposer();
            } finally {
                taskConfigSendingRef.current = false;
                setTaskConfigSending(false);
            }
        }
        // A start time that has already arrived should open now, not on the
        // next 15s poll. Future windows are left pending by the claim check.
        void dispatchDueRunWindows((task) => launchRunWindowTask(task, lang || "zh-Hans")).catch((err) => {
            console.warn("[run-window] dispatch after create failed", err);
        });
        return true;
    }, [alignTaskExpertWithCommand, alignTaskTypeWithCommand, handoffComposer, lang, showAlert]);

    // Name stays the typed text. A file with no text uses the filename so the
    // guide still creates a task instead of falling into a nameless session.
    const startGuideTask = useCallback(async (text: string, wizardActive: boolean, taskName?: string, knownPaths?: readonly string[], preserveDraft = false) => {
        const filePaths = knownPaths ? [...knownPaths] : await collectGuideFilePaths();
        const fileName = filePaths[0] ? (filePaths[0].split(/[/\\]/).pop() || filePaths[0]) : "";
        const typed = (text || "").trim();
        const named = (taskName || typed || fileName).trim();
        if (!named) return Promise.resolve(false);
        // 远控机器目标：本地附件路径在对方电脑上不存在，不能拼进首条消息。
        const remoteTarget = taskConfigDraftRef.current.machine != null;
        const initialMessage = (!remoteTarget && filePaths.length > 0) ? buildOutgoingMessageMulti(text, filePaths) : text || named;
        // Classify the instruction, not a filename standing in for an empty composer.
        const classifyText = (taskName || typed).trim();
        if (isRunWindowScheduled(taskConfigDraftRef.current)) {
            return scheduleConfiguredTask(named, initialMessage, classifyText, preserveDraft);
        }
        return runConfiguredTaskSend(named, { force: wizardActive, initialMessage, classifyText, preserveDraft });
    }, [collectGuideFilePaths, runConfiguredTaskSend, scheduleConfiguredTask]);

    // The local 新建任务 page is not a conversation. Text typed there, including
    // /hop and other commands, opens a task page. /clear /new /reset wipe this
    // page. /branch lists or rewinds it and is sent, not launched.
    const launchNewTaskFromText = useCallback(async (text: string, knownPaths?: readonly string[]) => {
        const raw = (text || "").trim();
        if (isHistoryResetCommandText(raw) || isConversationBranchCommandText(raw)) return false;
        // /goal and /hop replace the classified text with the objective or
        // title. The admin command is the sentence still in the box, so the
        // type lock is decided here and then carried through that rewrite.
        const preserveDraft = bannerCodingCommandLocksDraft(raw, taskConfigDraftRef.current);
        const hop = hopCreateCommand(raw);
        if (hop) return startGuideTask(hop.command, true, hop.title, knownPaths, preserveDraft);
        const goal = goalCreateCommand(raw);
        if (goal) return startGuideTask(goal.command, true, goal.objective, knownPaths, preserveDraft);
        const composed = applyComposeActionToText(raw, (composeAction as ComposeAction | null) ?? null);
        return startGuideTask(composed || raw, true, composeAction ? raw : undefined, knownPaths, preserveDraft);
    }, [composeAction, startGuideTask]);

    // Reset wipes this page inside handleSend. /branch is sent so the backend can rewind.
    const sendOnCurrentPage = useCallback((raw: string, separateScreen: boolean) => {
        // A remote/cloud session covers the panel: a wizard-typed reset command
        // must not leak into the covered session. It drops, like the covered
        // local-guide case in handleWelcomePromptSend.
        if (remoteAssistantActive()) return;
        if (wizardOverlayRef.current && raw) {
            if (separateScreen) handleSend(raw);
            else handleSend();
            dismissWizardOverlayRef.current();
            clearGuideDraft?.();
            return;
        }
        handleSend();
    }, [clearGuideDraft, handleSend]);

    // Composer Enter on the local guide creates a task. /clear /new /reset and
    // /branch stay on this page. A default draft elsewhere keeps the legacy path.
    const handleSendWithTaskConfig = useCallback(() => {
        if (taskConfigSendingRef.current) return;
        const draft = taskConfigDraftRef.current;
        const wizardActive = isNewTaskWizardTabActive();
        const separateScreen = wizardOverlayRef.current && !isLocalTabActive;
        const rawInputValue = separateScreen
            ? (guideInputRef?.current?.value ?? guideInputValue)
            : (inputRef.current?.value ?? inputValue);
        const raw = (rawInputValue || "").trim();
        // Local tab and the cover are the new-task page, even after the local
        // session has picked up a transcript. A project task keeps its own chat.
        if (wizardActive || isLocalTabActive) {
            if (raw && (isHistoryResetCommandText(raw) || isConversationBranchCommandText(raw))) {
                sendOnCurrentPage(raw, separateScreen);
                return;
            }
            void (async () => {
                if (taskConfigSendingRef.current) return;
                const filePaths = await collectGuideFilePaths();
                if (taskConfigSendingRef.current) return;
                if (!raw && filePaths.length === 0) return;
                await launchNewTaskFromText(raw, filePaths);
            })();
            return;
        }
        // Compose mode on any other page keeps its dedicated send path.
        // On the guide it is still a new task; the prefix rides on the first message.
        if (!wizardActive && !isRunWindowScheduled(draft) && (isDraftDefault(draft) || composeAction)) {
            handleSend();
            return;
        }
        const text = applyComposeActionToText(raw, (composeAction as ComposeAction | null) ?? null);
        // A slash the user typed (including fullwidth ／) stays on the command
        // path. A prefix added by compose mode, such as /goal, still creates a task.
        const typedSlash = raw.startsWith("/") || raw.startsWith("／");
        if (typedSlash || isHistoryResetCommandText(text) || isBtwCommandText(text) || normalizeInstallCommandText(text)) {
            // The cover's composer is not the conversation box. Pass that text,
            // then close the cover so the command's reply is visible.
            if (wizardOverlayRef.current && text) {
                if (separateScreen) handleSend(text);
                else handleSend();
                dismissWizardOverlayRef.current();
                clearGuideDraft?.();
            } else {
                handleSend();
            }
            return;
        }
        const taskName = composeAction ? raw : undefined;
        void (async () => {
            if (taskConfigSendingRef.current) return;
            const filePaths = await collectGuideFilePaths();
            if (taskConfigSendingRef.current) return;
            if (!text && filePaths.length === 0) {
                // Empty Enter must not dismiss the guide and reveal an old chat.
                if (!wizardActive) handleSend();
                return;
            }
            if (!text && !wizardActive) {
                handleSend();
                return;
            }
            await startGuideTask(text, wizardActive, taskName, filePaths);
        })();
    }, [clearGuideDraft, collectGuideFilePaths, composeAction, guideInputRef, guideInputValue, handleSend, inputValue, isLocalTabActive, isNewTaskWizardTabActive, launchNewTaskFromText, sendOnCurrentPage, startGuideTask]);

    // Welcome card "send now" path uses the same task create, including files
    // already sitting on the composer.
    const handleWelcomePromptSendWithTaskConfig = useCallback(async (text: string, meta?: WelcomePromptSubmitMeta) => {
        if (taskConfigSendingRef.current) return;
        const draft = taskConfigDraftRef.current;
        const wizardActive = isNewTaskWizardTabActive();
        const trimmed = (text || "").trim();
        // Fullwidth ／ from a Chinese IME is the same slash as "/".
        const commandText = trimmed.startsWith("／") ? `/${trimmed.slice(1)}` : trimmed;
        if (wizardActive || isLocalTabActive) {
            if (commandText && (isHistoryResetCommandText(commandText) || isConversationBranchCommandText(commandText))) {
                // A remote session covers the panel: the command must not leak
                // into the covered session; it drops like the local-active case.
                if (wizardOverlayRef.current && !isLocalTabActive && !remoteAssistantActive()) {
                    handleSend(commandText);
                    dismissWizardOverlayRef.current();
                    clearGuideDraft?.();
                    return;
                }
                // Covered by a remote session: drop the command AND keep the
                // cover — dismissing here would just reveal the covered view.
                if (remoteAssistantActive()) return;
                const pending = handleWelcomePromptSend(commandText, meta);
                if (wizardOverlayRef.current) {
                    dismissWizardOverlayRef.current();
                    clearGuideDraft?.();
                }
                return pending;
            }
            if (commandText) {
                await launchNewTaskFromText(commandText);
                return;
            }
        }
        const composed = applyComposeActionToText(commandText, (composeAction as ComposeAction | null) ?? null);
        const typedSlash = commandText.startsWith("/");
        if (typedSlash || isHistoryResetCommandText(composed) || isBtwCommandText(composed) || normalizeInstallCommandText(composed)) {
            const command = typedSlash ? commandText : composed;
            // The cover over another tab must not clear that tab's composer.
            // handleSend(command) sends only the card text.
            if (wizardOverlayRef.current && !isLocalTabActive && command) {
                handleSend(command);
                dismissWizardOverlayRef.current();
                clearGuideDraft?.();
                return;
            }
            const pending = handleWelcomePromptSend(command, meta);
            if (wizardOverlayRef.current && command) {
                dismissWizardOverlayRef.current();
                clearGuideDraft?.();
            }
            return pending;
        }
        const hasFiles = (await collectGuideFilePaths()).length > 0;
        if ((!isDraftDefault(draft) || wizardActive || isRunWindowScheduled(draft)) && (composed || (wizardActive && hasFiles))) {
            await startGuideTask(composed, wizardActive, composeAction ? commandText : undefined);
            return;
        }
        return handleWelcomePromptSend(composed || text, meta);
    }, [clearGuideDraft, collectGuideFilePaths, composeAction, handleSend, handleWelcomePromptSend, isLocalTabActive, isNewTaskWizardTabActive, launchNewTaskFromText, startGuideTask]);

    // --- New-task wizard page opening (task-pane "新建任务" button) ---
    // Opening the screen does not switch tabs and does not unmount the
    // transcript. Another tab keeps its composer. The local tab has one draft
    // slot, so that text moves into the stash and comes back on Back.
    const pendingWizardSeedRef = useRef<NewTaskWizardSeed | null>(null);
    const openNewTaskWizard = useCallback(() => {
        const seed = pendingWizardSeedRef.current;
        pendingWizardSeedRef.current = null;
        const localTab = getTabs().find(tab => tab.type === "local");
        if (!localTab) return;
        const separate = !isLocalTabActive;
        // A remote/cloud session covers whatever tab is active, including the
        // local guide. The guide-focus paths below only work when the guide is
        // actually on screen, so a covered panel always gets the overlay.
        const covering = remoteAssistantActive();
        // True only while this open is a cover. The visible guide adopts the
        // seed; the cover must give the shared draft back if the user closes it.
        let parkDraft = false;
        const applySeed = () => {
            if (hasWizardSeedContent(seed)) {
                if (parkDraft && !coveredDraftRef.current) {
                    coveredDraftRef.current = taskConfigDraftRef.current;
                }
                // This open replaces the draft. The previous banner sentence is
                // no longer the instruction unless this seed says so itself.
                bannerCodingCommandRef.current = "";
                let next = draftFromWizardSeed(seed);
                if (seed?.place === "local" || seed?.place === "cloud") next = withTaskPlace(next, seed.place);
                if (seed?.placeLocked) taskConfigDraftRef.current = next;
                setTaskConfigDraft(next);
                setTaskConfigError("");
                const command = String(seed?.launchCommand || "").trim();
                // Only the seed that actually landed. Local coding waits for a
                // directory, then Enter sends this same sentence.
                if (seed?.placeLocked && seed.place === "local" && seed.taskType === "coding" && command) {
                    bannerCodingCommandRef.current = command;
                }
                // A template must not keep leftover guide text as its first message.
                // The other tab's composer is a different box and stays put.
                // The guide box is the one on screen only off the local tab.
                if (separate) {
                    clearGuideDraft?.();
                    if (command) {
                        updateGuideDraft?.(command);
                        if (guideInputRef?.current) guideInputRef.current.value = command;
                    }
                } else {
                    // Hold before the clear. The clear writes the local draft only
                    // while the cover flag is up; otherwise a remote cover eats it.
                    holdWizardComposer?.();
                    clearComposerDraft({ clearAttachments: true });
                    if (command) fillLocalComposer?.(command);
                }
            }
            // A banner place must not follow the sidebar tab the user happens to be on.
            if (seed?.placeLocked) return;
            // 位置默认跟随任务栏页签：远控机器、云端（已开通且停在云端页签）、否则本机。
            const target = remoteMachineTargetSnapshot();
            const sel = target.machines.find(m => m.grantId === target.selectedGrantId && m.operate && m.online);
            const machine: MachineTarget | null = sel ? { grantId: sel.grantId, machineName: sel.machineName } : null;
            const cloud = cloudTaskPlaceSnapshot();
            setTaskConfigDraft(d => {
                if (machine) {
                    return d.machine?.grantId === machine.grantId && d.place !== 'cloud' ? d : withMachine(d, machine);
                }
                if (cloud.enabled && cloud.selected) {
                    return d.place === 'cloud' && !d.machine ? d : withTaskPlace(d, 'cloud');
                }
                if (d.place === 'cloud' || d.machine) return withTaskPlace(d, 'local');
                return d;
            });
        };
        const focusGuide = () => {
            window.requestAnimationFrame(() => {
                const node = (separate ? guideInputRef?.current : inputRef.current) ?? inputRef.current;
                node?.focus();
            });
        };
        if (wizardOverlayRef.current) {
            parkDraft = true;
            saveTabState(localTab.id, { newTaskWizard: true });
            applySeed();
            focusGuide();
            return;
        }
        if (!covering && localGuideVisible) {
            if (assistantBusy) setWizardOverlay(true);
            saveTabState(localTab.id, { newTaskWizard: true });
            // The busy guide shares this box. Park the unsent text before the
            // seed replaces it, so Back can put that text back.
            if (assistantBusy && hasWizardSeedContent(seed) && !composerStashRef.current) {
                parkDraft = true;
                composerStashRef.current = {
                    text: inputRef.current?.value ?? inputValue,
                    attachments: [...(pendingAttachments ?? [])],
                    selectedPaths: [...(selectedFilePaths ?? [])],
                };
            }
            applySeed();
            focusGuide();
            return;
        }
        const chatTurn = (entry: unknown) => {
            const msg = entry as { role?: unknown };
            return !!msg && typeof msg === "object" && (msg.role === "user" || msg.role === "assistant");
        };
        const state = getTabState(localTab.id);
        const localHasConversation = (Array.isArray(state?.history) ? state.history : []).some(chatTurn)
            || (isLocalTabActive && activeChatVisible);
        if (keepExecutionSurface && localHasConversation) {
            if (assistantBusy) window.dispatchEvent(new CustomEvent(EVENT_NEW_TASK_WIZARD_BLOCKED));
            return;
        }
        // One draft slot. Move the follow-up out so the new task starts empty.
        const coverLocalConversation = isLocalTabActive && (localHasConversation || assistantBusy || covering);
        if (coverLocalConversation) {
            if (!composerStashRef.current) {
                composerStashRef.current = {
                    text: inputRef.current?.value ?? inputValue,
                    attachments: [...(pendingAttachments ?? [])],
                    selectedPaths: [...(selectedFilePaths ?? [])],
                };
                setTaskConfigDraft(defaultTaskDraft());
                setTaskConfigError("");
                if (hasWizardSeedContent(seed)) holdWizardComposer?.();
                clearComposerDraft({ clearAttachments: true });
            }
            setWizardOverlay(true);
            parkDraft = true;
            saveTabState(localTab.id, { newTaskWizard: true });
            applySeed();
            focusGuide();
            return;
        }
        if (!isLocalTabActive) {
            setWizardOverlay(true);
            parkDraft = true;
            saveTabState(localTab.id, { newTaskWizard: true });
            applySeed();
            focusGuide();
            return;
        }
        setQueueInteractionStarted(false);
        setQueueEditDraftActive(false);
        setEditingEntryId(null);
        if (hasWizardSeedContent(seed)) holdWizardComposer?.();
        clearComposerDraft({ clearAttachments: true });
        saveTabState(localTab.id, { newTaskWizard: true });
        applySeed();
        focusGuide();
    }, [activeChatVisible, assistantBusy, clearComposerDraft, clearGuideDraft, fillLocalComposer, getTabState, getTabs, guideInputRef, holdWizardComposer, inputRef, inputValue, isLocalTabActive, keepExecutionSurface, localGuideVisible, pendingAttachments, saveTabState, selectedFilePaths, setEditingEntryId, setQueueEditDraftActive, setQueueInteractionStarted, updateGuideDraft]);
    useEffect(() => {
        const handler = (event: Event) => {
            const detail = (event as CustomEvent<NewTaskWizardSeed | undefined>).detail;
            const seed: NewTaskWizardSeed | null = detail && hasWizardSeedContent(detail) ? {
                expertId: String(detail.expertId || "").trim() || null,
                expertName: detail.expertName ?? null,
                workflowTemplateId: String(detail.workflowTemplateId || "").trim() || null,
                latexTemplateId: detail.latexTemplateId ?? null,
                latexTemplateName: detail.latexTemplateName ?? null,
                pptTemplateId: detail.pptTemplateId ?? null,
                pptTemplateName: detail.pptTemplateName ?? null,
                taskType: detail.taskType,
                workspace: detail.workspace,
                place: detail.place,
                placeLocked: detail.placeLocked,
                launchCommand: detail.launchCommand,
            } : null;
            pendingWizardSeedRef.current = seed;
            openNewTaskWizard();
        };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, handler);
        return () => window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, handler);
    }, [openNewTaskWizard]);
    // 启动界面选择 = 新任务（设置 → UI 设置，默认）：开一次新任务创建页。
    // 恢复的上次会话被盖住（标题条的「返回被盖住的会话」可回去）；没有会话
    // 时欢迎页本来就开着，这一下只是补齐草稿与页签状态。The prop resolves
    // when the config lands, which can be after this panel mounted (the
    // loading shell follows the env check, not the config read) — so this is
    // an effect on the value, not a mount-only consume. One open per
    // false→true flip: the callback identity churns with its deps and must
    // not re-open the screen on every one.
    const startupHomeOpenedRef = useRef(false);
    useEffect(() => {
        if (!startupNewTaskHome) {
            startupHomeOpenedRef.current = false;
            return;
        }
        if (startupHomeOpenedRef.current) return;
        startupHomeOpenedRef.current = true;
        openNewTaskWizard();
    }, [openNewTaskWizard, startupNewTaskHome]);
    const openCreateTaskLinkRef = useRef<(link: CreateTaskLink) => void>(() => {});
    openCreateTaskLinkRef.current = (link) => {
        const command = String(link?.command || "").trim();
        if (!command || (link.place !== "local" && link.place !== "cloud" && link.place !== "remote")) return;
        if (link.place === "local" && link.type === "coding") {
            pendingWizardSeedRef.current = {
                taskType: "coding",
                place: "local",
                placeLocked: true,
                launchCommand: command,
            };
            openNewTaskWizard();
            return;
        }
        const draft = draftFromCreateTaskLink(link);
        taskConfigDraftRef.current = draft;
        setTaskConfigDraft(draft);
        lastTaskConfigSendErrorRef.current = "";
        void runConfiguredTaskSend(command, {
            force: true,
            initialMessage: command,
            classifyText: "",
            preserveDraft: true,
        }).then((ok) => {
            if (!ok && lastTaskConfigSendErrorRef.current) void showAlert?.(lastTaskConfigSendErrorRef.current);
        });
    };
    useEffect(() => {
        const handler = (event: Event) => {
            const detail = (event as CustomEvent<CreateTaskLink | undefined>).detail;
            if (!detail || typeof detail !== "object") return;
            openCreateTaskLinkRef.current(detail);
        };
        window.addEventListener(EVENT_OPEN_CREATE_TASK_LINK, handler);
        return () => window.removeEventListener(EVENT_OPEN_CREATE_TASK_LINK, handler);
    }, []);
    useEffect(() => {
        let stopped = false;
        let ticking = false;
        const tick = async () => {
            if (stopped || ticking) return;
            ticking = true;
            try {
                await dispatchDueRunWindows((task) => launchRunWindowTask(task, lang || "zh-Hans"));
            } catch (err) {
                console.warn("[run-window] dispatch failed", err);
            } finally {
                ticking = false;
            }
        };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, 15000);
        const onFocus = () => { void tick(); };
        window.addEventListener("focus", onFocus);
        return () => {
            stopped = true;
            window.clearInterval(timer);
            window.removeEventListener("focus", onFocus);
        };
    }, [lang]);
    // The startup guide is the new-task page even before the sidebar button.
    // A live conversation is not: leaving the guide drops the marker so the
    // next message stays in that chat.
    useEffect(() => {
        if (!isLocalTabActive || wizardOverlay) return;
        const marked = !!getTabState(activeTab.id)?.newTaskWizard;
        if (localGuideVisible) {
            if (!marked) saveTabState(activeTab.id, { newTaskWizard: true });
            return;
        }
        if (marked) saveTabState(activeTab.id, { newTaskWizard: false });
    }, [activeTab.id, getTabState, isLocalTabActive, localGuideVisible, saveTabState, wizardOverlay]);
    useEffect(() => {
        setNewTaskCoverHeld(wizardOverlay);
        return () => setNewTaskCoverHeld(false);
    }, [wizardOverlay]);
    // Remote/cloud conversations open outside the tab strip. Their open
    // actions call dismissNewTaskCover; route it to the same gated dismiss a
    // task-tab switch performs.
    useEffect(() => {
        bindNewTaskCoverDismiss(() => {
            if (wizardOverlayRef.current) dismissWizardOverlayRef.current();
        });
        return () => bindNewTaskCoverDismiss(null);
    }, []);
    // A foreground tab switch from any path — including VE/group/history
    // opens that do not route through beforeUser*Open — retires the cover:
    // the new foreground tab is the conversation the user asked to see.
    const foregroundTabIdRef = useRef(activeTab.id);
    useEffect(() => {
        if (activeTab.id === foregroundTabIdRef.current) return;
        foregroundTabIdRef.current = activeTab.id;
        if (wizardOverlayRef.current) dismissWizardOverlayRef.current();
    }, [activeTab.id]);

    const dismissWizardOverlay = useCallback(() => {
        const covered = composerStashRef.current;
        composerStashRef.current = null;
        const parkedDraft = coveredDraftRef.current;
        coveredDraftRef.current = null;
        setWizardOverlay(false);
        retireLocalWizardFlag();
        // The cover is gone. The banner sentence is not the instruction anymore,
        // and the draft it borrowed goes back to the conversation underneath.
        if (parkedDraft || covered) bannerCodingCommandRef.current = "";
        if (parkedDraft) {
            taskConfigDraftRef.current = parkedDraft;
            setTaskConfigDraft(parkedDraft);
        }
        if (!covered) return;
        showComposerText?.(covered.text);
        replacePendingAttachments?.(covered.attachments);
        if (covered.selectedPaths.length) replaceSelectedFilePaths?.(covered.selectedPaths);
    }, [replacePendingAttachments, replaceSelectedFilePaths, retireLocalWizardFlag, showComposerText]);
    dismissWizardOverlayRef.current = dismissWizardOverlay;

    // 远控授权被撤销/机器离线/降级为仅查看时，清掉草稿里失效的机器目标，回退本机。
    useEffect(() => {
        const m = taskConfigDraft.machine;
        if (!m?.grantId) return;
        const live = machineTarget.machines.find(x => x.grantId === m.grantId);
        if (!live || !live.operate || !live.online) {
            setTaskConfigDraft(d => (d.machine ? withMachine(d, null) : d));
        }
    }, [machineTarget.machines, taskConfigDraft.machine]);

    useEffect(() => {
        let cancelled = false;
        const load = () => {
            if (typeof GetMaclawLLMProfilePanelState !== "function") return;
            void Promise.resolve(GetMaclawLLMProfilePanelState()).then((state) => {
                if (!cancelled) setTaskModelCatalog(taskModelCatalogFromPanel(state));
            }).catch(() => {});
        };
        load();
        const off = EventsOn("llm-profiles-changed", load);
        return () => {
            cancelled = true;
            if (typeof off === "function") off();
        };
    }, []);

    // Chip edits must land on the ref immediately. The expert and session-type
    // readings re-read it after an await, which can resolve before paint.
    const updateTaskConfigDraft = useCallback((next: TaskDraft) => {
        chipEditDuringReadRef.current = next;
        taskConfigDraftRef.current = next;
        setTaskConfigDraft(next);
    }, []);

    const taskConfig = useMemo<TaskConfigPanelModel>(() => ({
        draft: taskConfigDraft,
        onDraftChange: updateTaskConfigDraft,
        experts: taskConfigExperts,
        workflows: taskConfigWorkflows,
        latexTemplates: taskConfigLatexTemplates,
        onPrepareLatexTemplates: loadTaskConfigLatexTemplates,
        pptTemplates: taskConfigPPTTemplates,
        onPreparePPTTemplates: loadTaskConfigPPTTemplates,
        onRenamePPTTemplate: handleRenamePPTTemplate,
        cloudWorkspaces: taskConfigCloudWorkspaces,
        recentLocalPaths: taskConfigRecentPaths,
        onBrowseLocal: handleTaskConfigBrowseLocal,
        onCreateCloud: handleTaskConfigCreateCloud,
        onRenameCloud: handleTaskConfigRenameCloud,
        // The cover creates a different task, so the running turn's lock does
        // not disable its chips — including the paint before the local tab is active.
        disabled: inputLocked && !wizardOverlay,
        sending: taskConfigSending,
        error: taskConfigError,
        defaultExpanded: isNewTaskWizardTabActive(),
        remoteMachines: machineTarget.machines.map(m => ({
            grantId: m.grantId,
            machineName: m.machineName,
            online: m.online,
            operate: m.operate,
        })),
        onListRemoteDirs: handleListRemoteDirs,
        cloudServerLabel: cloudSrvLabel,
        modelCatalog: taskModelCatalog,
        classifyingType: classifyingTaskType,
    }), [
        taskConfigDraft, taskConfigExperts, taskConfigWorkflows, taskConfigLatexTemplates, loadTaskConfigLatexTemplates, taskConfigPPTTemplates, loadTaskConfigPPTTemplates, handleRenamePPTTemplate, taskConfigCloudWorkspaces, taskConfigRecentPaths,
        handleTaskConfigBrowseLocal, handleTaskConfigCreateCloud, handleTaskConfigRenameCloud, handleListRemoteDirs, inputLocked, wizardOverlay, taskConfigSending, taskConfigError,
        isNewTaskWizardTabActive, machineTarget.machines, cloudSrvLabel, taskModelCatalog, classifyingTaskType,
        updateTaskConfigDraft,
    ]);

    return { taskConfig, handleSendWithTaskConfig, handleWelcomePromptSendWithTaskConfig, launchNewTaskFromText, wizardOverlay, dismissWizardOverlay };
}

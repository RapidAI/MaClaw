import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ChangeEvent, type KeyboardEvent, type MouseEvent as ReactMouseEvent, type PointerEvent as ReactPointerEvent } from "react";
import { createPortal } from "react-dom";
import { clampDropdownLeft, computeProviderDropdownPos, providerDropdownPosEqual, type ProviderDropdownPos } from "./sidebarProviderDropdownPos";
import { BubaoAnalyzeBoardIntent, BubaoAnalyzeIntent, BubaoBreakdown, BubaoComposeReply, BubaoCreateRoutedTask, BubaoCreateTask, BubaoDispatchPlan, BubaoDispatchTrigger, BubaoImproveTask, BubaoInspectFiles, BubaoPendingActions, BubaoProfileSwitchClass, BubaoRunMBotTask, BubaoScopeMatch, BubaoSendTaskCommand, BubaoSteerTask, BubaoStopTask, BubaoTaskProgress, CancelAIAssistantSessionForSession, CreateScheduledTask, DeleteScheduledTask, ListCloudAgents, LoadConfig, PauseScheduledTask, ResumeScheduledTask, SelectAIAssistantFiles, SetBubaoPetWorking } from "../../../wailsjs/go/main/App";
import { bubaoOpsBindingAvailable, bubaoOpsConfirm, bubaoOpsDisplayReply, bubaoOpsTurn, type BubaoOpsMentionedTask } from "./bubaoOps";
import { BubaoMentionMenu } from "./BubaoMentionMenu";
import {
    buildBubaoMentionCandidates,
    filterBubaoMentionCandidates,
    findActiveMentionQuery,
    insertBubaoMention,
    resolveSubmittedMentions,
    type BubaoMentionCandidate,
    type BubaoMentionSelection,
} from "./bubaoMention";
import { BubaoPermissionModeMenu } from "./BubaoPermissionModeMenu";
import { BubaoPendingBar, type BubaoPendingItem } from "./BubaoPendingBar";
import { bubaoEffectivePermission, getBubaoPermissionChoice, setBubaoPermissionChoice, subscribeBubaoPermission } from "./bubaoPermission";
import { EventsEmit, EventsOff, EventsOn } from "../../../wailsjs/runtime";
import { BugReportButton } from "../ai/BugReportButton";
import {
    hideWindowFromControlEvent,
    stopWindowControlEvent,
    toggleWindowOnce,
    windowHideLabel,
    windowMaximizeLabel,
} from "../ai/aiAssistantControls";
import { WindowCloseIcon, WindowMaximizeIcon, WindowRestoreIcon } from "./WindowControlIcons";
import { logBubaoWorkbench } from "./bubaoWorkbenchDiag";
import { insertTextareaLineBreak, isLineBreakShortcut, isPlainEnter } from "../ai/assistantInputShortcuts";
import { composerShortcutHint } from "../ai/composerShortcutHint";
import { findNewestHistoryAttachments, historyAttachmentsFromSources } from "../ai/promptHistory";
import { useAssistantInputHistory, type ComposerAttachmentSnapshot } from "../ai/useAssistantInputHistory";
import { useTextCompositionGuard } from "../ai/useTextCompositionGuard";
import { useAIAssistantVoiceControls } from "../ai/useAIAssistantVoiceControls";
import { VoiceLevelVisualizer } from "../ai/aiAssistantControls";
import { shouldDispatchASRText } from "../ai/asrTextUtils";
import { useVoiceInput } from "../ai/useVoiceInput";
import { resolveAssistantFont } from "../ai/assistantFonts";
import { AssistantInputIcon, type Theme } from "../ai/aiAssistantPanelTheme";
import { MessageContentRenderer } from "../ai/MessageContentRenderer";
import { useAssistantTheme } from "../ai/useAssistantTheme";
import { AssistantTitleBarNotifications } from "../ai/AssistantTitleBarNotifications";
import { useSharedUnreadCount } from "../ai/useNotifications";
import { BubaoFileIcon } from "./bubaoFileIcon";
import { noteBubaoReturnCloudTask, noteBubaoReturnTask } from "./bubaoReturn";
import { bindBubaoCoverDismiss } from "./bubaoCover";
import { bubaoScheduleWhen, getBubaoSchedules, refreshBubaoSchedules } from "./bubaoSchedules";
import { EVENT_OPEN_NEW_TASK_WIZARD, EVENT_PROJECT_TASK_ACTIVATE } from "../../constants/events";
import { localizeText } from "../../i18n";
import { windowDragHandleProps, windowNoDragRegionProps } from "../../utils/windowDrag";
import { BubaoTitlePet } from "./BubaoTitlePet";
import {
    applyStewardRoute,
    applyStewardTaskStatus,
    bubaoConnectorMatches,
    applyModelDeleteTargetsToPlan,
    attachDeleteTargetsToPlan,
    attachStewardMBotRun,
    attachStewardProjectPath,
    attachStewardScheduleId,
    attachStewardTaskGroup,
    attachStewardTaskModel,
    attachStewardTaskPermission,
    catalogTaskLooksCancelled,
    catalogTaskLooksFinished,
    chooseStewardMBotReply,
    chooseStewardRemoteReply,
    clipStewardDraft,
    commitStewardPlan,
    displayPet,
    getStewardReports,
    getStewardTasks,
    holdStewardFinishUntilLive,
    latestStewardTaskWithPath,
    noteResumedTasks,
    noteStewardCatalog,
    isStewardDeicticStatusAsk,
    resolveStewardContextTarget,
    resolveStewardStatus,
    resolveStewardStatusTarget,
    planStewardTurn,
    removeStewardTask,
    resolveBubaoModel,
    resumeLimit,
    resumeUtterance,
    unfinishedResumeTargets,
    releaseStewardFinishHold,
    sameStewardPath,
    stewardFinishHeldUntilLive,
    stewardPathIsLive,
    stewardCreatePrompt,
    stewardFileKind,
    stewardMBotCreateReply,
    stewardMBotReuseReply,
    stewardRemoteTargetReply,
    stewardReportSentence,
    stewardReportBoardStatus,
    stewardReplyIsComposable,
    stewardBoardStatusForState,
    stewardProgressReplyFromView,
    stewardStatusReplyFromView,
    stewardStatusSentence,
    stewardClarifyTargetReply,
    stewardCensusAsk,
    stewardCensusAskWithIntent,
    stewardEffectiveHostTopic,
    stewardCensusReply,
    stewardCensusUnavailableReply,
    stewardBreakdownQuestion,
    stewardBreakdownReply,
    stewardConnectorHint,
    stewardBreakdownStartedReply,
    stewardDispatchQuestion,
    stewardDispatchReply,
    stewardDispatchStartedReply,
    stewardDispatchTaskPrompt,
    stewardModeForGoal,
    stewardPiecePrompt,
    stewardListAsk,
    stewardTaskListReply,
    stewardPendingListReply,
    stewardListUnavailableReply,
    type StewardBoardIntent,
    type StewardStatusResolution,
    type StewardSubtask,
    stewardRouteIsEligible,
    stewardRouteNeedsAnswer,
    stewardRouteQuestionText,
    stewardSessionKey,
    stewardSmallTalkCandidate,
    stewardSmallTalkFallbackReply,
    stewardTargetConfirmQuestion,
    stewardTargetName,
    subscribeStewardReports,
    subscribeStewardTasks,
    takeStewardReports,
    type BubaoConnector,
    type BubaoProfileRef,
    type BubaoProviderRef,
    type BubaoTaskModelOption,
    type StewardFile,
    type StewardKind,
    type StewardPendingItem,
    type StewardPlan,
    type StewardRoute,
    type StewardDispatchPlan,
    type StewardTask,
} from "./bubaoSteward";
import { bubaoCatalogStatus, bubaoCensusCount, bubaoCensusMatches, bubaoCensusTopic, bubaoListMatches, bubaoListTopic, bubaoPickRows, bubaoRecordsCensus, bubaoTaskEntriesFromBackend, bubaoTaskRecords, bubaoTaskRecordsFromBackend, type BubaoTaskRecord } from "./bubaoTaskCensus";
import { bubaoIntakeShadowPrevText, bubaoIntakeShadowRunningTasks, recordBubaoIntakeShadow, type BubaoIntakeShadowTask } from "./bubaoIntakeShadow";
import { bubaoDispatchCandidates, bubaoDispatchPointsAtExistingWork, type BubaoDispatchPlanResult, type BubaoDispatchRow, type BubaoSurveyRow } from "./bubaoDispatch";
import { BUBBAO_SCOPE_MAX_PIECES, stewardScopeAsksEach, stewardScopePieceGoal, stewardScopePieceName, type BubaoScope, type BubaoScopeRow } from "./bubaoScope";
// 安全读取 Wails 绑定：兼容既有单测对 wailsjs/go/main/App 的部分 mock，
// 在真实桌面端直连 window.go.main.App。
function optionalBubaoAppBinding<T extends (...args: any[]) => any>(name: string): T | null {
    try {
        const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } })?.go?.main?.App;
        const fn = app?.[name];
        return typeof fn === "function" ? (fn as T) : null;
    } catch {
        return null;
    }
}
import { BubaoBoardPanel } from "./BubaoBoardPanel";
import { BubaoOrchestrationPanel } from "./BubaoOrchestrationPanel";
import type { BubaoKanbanRow } from "./bubaoOrchestration";
import { deleteBubaoTask } from "./bubaoTaskActions";
import { bubaoCloudAgentInstanceId, bubaoStatusLabel } from "./bubaoBoard";
import type { BubaoCatalogTask, BubaoSavedPet } from "./bubaoBoard";
import { cloudAgentCatalog, cloudAgentsFromList, openCloudAgent } from "./cloudAgentAssistant";
import type { CloudAgentListItem } from "./taskPlace";
import { dismissNewTaskCover } from "../ai/task-config/newTaskCoverHold";
import {
    appendBubaoChatMessage,
    newBubaoChatSession,
    getBubaoArchivedCount,
    getBubaoChatCleared,
    getBubaoChatMessages,
    getBubaoChatThreads,
    getBubaoChatThread,
    getBubaoThreadMessages,
    getBubaoUserPromptRows,
    setBubaoChatThread,
    subscribeBubaoChat,
    removeBubaoChatMessage,
    updateBubaoChatMessage,
    upsertBubaoChatReport,
    applyBubaoBriefingClass,
    bubaoChatSignature,
    bubaoTaskKeyForPath,
    markBubaoBriefingUsed,
} from "./bubaoChat";
import { BubaoProfileCard } from "./BubaoProfileCard";
import { bubaoProfileUseDecision, normalizeBubaoProfileBriefing, type BubaoProfileBriefing, type BubaoProfileSuggestion } from "./bubaoProfile";
import { profileBriefingClass, profileSuggestionClass, reportProfileSuggestionFeedback } from "./bubaoProfileFeedback";
import { BubaoReportCard } from "./BubaoReportCard";
import { BubaoHistoryDialog } from "./BubaoHistoryDialog";
import { BubaoSessionsDialog } from "./BubaoSessionsDialog";
import { bubaoChatDigestForPrompt } from "./bubaoChatDigest";
import {
    getBubaoInputEntries,
    historyAttachmentsToStewardFiles,
    rememberBubaoInputEntry,
    subscribeBubaoInputHistory,
} from "./bubaoInputHistory";
import {
    loadBubaoVoiceReadback,
    playBubaoAnnouncement,
    saveBubaoVoiceReadback,
    speakBubaoMessage,
    stopBubaoAnnouncements,
} from "./bubaoVoice";

export type { BubaoCatalogTask, BubaoSavedPet };

const BubaoProfileBubble = memo(function BubaoProfileBubble({
    bubbleId,
    briefing,
    lang,
    onPick,
    onOther,
    onSkip,
    onSwitchClass,
}: {
    bubbleId: number;
    briefing: BubaoProfileBriefing;
    lang?: string;
    onPick: (bubbleId: number, briefing: BubaoProfileBriefing, suggestion: BubaoProfileSuggestion) => void;
    onOther: (bubbleId: number, briefing: BubaoProfileBriefing, text: string) => void;
    onSkip: (bubbleId: number, briefing: BubaoProfileBriefing) => void;
    onSwitchClass: (bubbleId: number, cls: string) => void;
}) {
    const handlePick = useCallback((suggestion: BubaoProfileSuggestion) => {
        onPick(bubbleId, briefing, suggestion);
    }, [bubbleId, briefing, onPick]);
    const handleOther = useCallback((text: string) => {
        onOther(bubbleId, briefing, text);
    }, [bubbleId, briefing, onOther]);
    const handleSkip = useCallback(() => {
        onSkip(bubbleId, briefing);
    }, [bubbleId, briefing, onSkip]);
    const handleSwitchClass = useCallback((cls: string) => {
        onSwitchClass(bubbleId, cls);
    }, [bubbleId, onSwitchClass]);
    return (
        <BubaoProfileCard
            briefing={briefing}
            lang={lang}
            onPick={handlePick}
            onOther={handleOther}
            onSkip={handleSkip}
            onSwitchClass={handleSwitchClass}
        />
    );
});

function fileNameFromPath(path: string): string {
    const trimmed = path.trim().replace(/[\\/]+$/, "");
    const slash = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"));
    return slash >= 0 ? trimmed.slice(slash + 1) : trimmed;
}

/** Identity of one attachment across the picker, the digest cache, and the
 * preview's path-less rows. */
function filePromptKey(file: StewardFile): string {
    return ((file.path || file.name) || "").trim().toLowerCase();
}

/** Bound a user-facing warning without splitting a surrogate pair. */
function clipUiText(text: string, max: number): string {
    const runes = Array.from((text || "").trim());
    if (runes.length <= max) return runes.join("");
    return `${runes.slice(0, max).join("")}…`;
}

/** 布宝忙/待确认时识别的话落回草稿框：接在已有内容后面。上一句已经有
 *  收尾标点（或换行）就不再补逗号，读起来不是「…。，…」。 */
function joinSpokenDraft(prev: string, spoken: string): string {
    if (!prev) return spoken;
    return /[，。！？；、…\n]$/.test(prev) ? prev + spoken : `${prev}，${spoken}`;
}

const LIVE_PATHS_EMPTY: readonly string[] = [];
/** 语音等模型回话的时限：超时先说宿主那句，嘴不能一直闲着。 */
const BUBBAO_VOICE_DEADLINE_MS = 2000;

/** 指代问句翻多少条聊天去找「刚才那件事」。够覆盖一来一回的对话就行。 */
const BUBBAO_CONTEXT_TEXTS = 20;

/** 聊天列与任务栏之间那条竖线的可调宽度（拖过才写存档；没拖过时由
 *  CSS 断点的 --bubao-board-width 决定）。上下限保护两侧：任务栏太窄放
 *  不下一行任务，聊天列太窄气泡读不下去。 */
export const BUBAO_BOARD_WIDTH_STORAGE_KEY = "maclaw:bubao-board-width";
export const BUBAO_BOARD_MIN_WIDTH = 200;
export const BUBAO_BOARD_MAX_WIDTH = 560;
const BUBAO_BOARD_DEFAULT_WIDTH = 340;
const BUBAO_CHAT_MIN_WIDTH = 360;

/** 拖动/键盘改宽的上限：常量上限，同时给聊天列留出最小宽度。
 *  （工作台量不到宽度时按 0 处理，只留常量上限。） */
export function bubaoBoardWidthLimit(workbenchWidth: number): number {
    return workbenchWidth > 0
        ? Math.max(BUBAO_BOARD_MIN_WIDTH, Math.min(BUBAO_BOARD_MAX_WIDTH, workbenchWidth - BUBAO_CHAT_MIN_WIDTH))
        : BUBAO_BOARD_MAX_WIDTH;
}

/** 显示/拖动宽度的唯一收口：下限是常量，上限见 bubaoBoardWidthLimit。 */
export function clampBubaoBoardWidth(width: number, workbenchWidth: number): number {
    return Math.min(bubaoBoardWidthLimit(workbenchWidth), Math.max(BUBAO_BOARD_MIN_WIDTH, Math.round(width)));
}

/** 存档里只收一个像样的数字；其余情况（没存过、被清掉、写坏了）返回 null，
 *  让 CSS 断点继续当默认值。 */
function readSavedBubaoBoardWidth(): number | null {
    try {
        const raw = window.localStorage.getItem(BUBAO_BOARD_WIDTH_STORAGE_KEY);
        if (!raw) return null;
        const value = Number(raw);
        if (!Number.isFinite(value) || value <= 0) return null;
        return clampBubaoBoardWidth(value, 0);
    } catch {
        return null;
    }
}

/** CSS 断点的默认值（110-mc-app-shell.css 的 340/264/220），用于 aria 读数
 *  和第一次拖动前的起点 —— 那时还没有内联变量可量。 */
function defaultBubaoBoardWidth(): number {
    if (typeof window === "undefined") return BUBAO_BOARD_DEFAULT_WIDTH;
    if (window.innerWidth <= 820) return 220;
    if (window.innerWidth <= 1024) return 264;
    return BUBAO_BOARD_DEFAULT_WIDTH;
}

interface Props {
    lang?: string;
    underlyingTabId?: string | null;
    /** Live visible-tab identity key (`expertId|projectPath`, empty on the
     * local AI tab). While the cover is open a change means another tab was
     * activated underneath — the cover retires so that task shows. */
    activeTabKey?: string;
    /** 底下页签变了要不要让位。启动默认那一顶盖子传 false：面板启动时
     * 恢复上次任务是它自己做的，不是用户点的任务，让位了就等于把工作台
     * 换成某个任务的 agent 界面（用户要「启动即工作台」）。用户手势打开
     * 的盖子传 true：底下页签变了就是有人抢场，老规矩让位。 */
    retireOnTabChange?: boolean;
    tasks?: BubaoCatalogTask[];
    /** Catalog paths that are executing right now. Leftover output on one of
     * these must not flip the board row to 已完成. */
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    profile?: BubaoProfileRef | null;
    providers?: BubaoProviderRef[];
    availability?: string;
    /** The providers a task may run on. Empty = the picker offers nothing
     * and every task follows the assistant default. */
    taskProviders?: BubaoTaskModelOption[];
    /** 这台机器能接的连接器：只喂聊天里的连接器提示（点名了才提）。
     * 输入区不摆清单 —— 布宝的输入区要保持干净，配置不是它要说的事。 */
    connectors?: BubaoConnector[];
    /** 聊天字体设置：与 agent 轨迹同一份（12–24 的字号 + 会话字体）。
     * 整个工作台按字号缩放；聊天正文（气泡/历史/确认问句）再取会话字形。
     * 缺省 14 与 agent 面板一致。 */
    chatFontSize?: number;
    chatFontFamily?: string;
    /** Markdown 渲染用的主题。产品里由 App 按当前明暗方案传下来（切主题
     * 立刻生效）；预览/测试不传时按存储里的外观设置解析。 */
    theme?: Theme;
    /** Whether this workbench is on the active tab so its embedded
     * notification center owns bell clicks and urgent toasts. */
    notificationsActive?: boolean;
    onOpenTask: (projectPath: string) => void;
    onClose: () => void;
    /** ×＝隐藏窗口：与其它 agent 界面同款（实为 WindowHide）。盖子不跟着
     * 关 —— 窗口再显示时工作台还在原地。缺省时该按钮不渲染。 */
    onHideWindow?: () => void;
    /** 最大化/还原切换。盖子的最大化借用 AI 面板的窗口机制（App 的
     * handleAIPanelMaximizeToggle），缺省时按钮不渲染、标题条双击不响应。 */
    onToggleMaximize?: () => void;
    /** 当前是否处于最大化：决定 □/还原图标与 pressed 态。 */
    maximized?: boolean;
    /** 宿主收到任务状态事件时递增；工作台据此节流刷新待处理条。
     * 事件由宿主统一订阅，工作台不再重复挂同一个事件监听。 */
    pendingTick?: number;
}

/** A stable empty catalog: a fresh [] on every render would break the board's memo. */
const NO_TASKS: BubaoCatalogTask[] = [];

/**
 * 跨任务调度这一轮的结果。
 *
 * none = 不是调度回合（气泡还给宿主）；answered = 调度了，但没什么要派的
 * （只调查不安排）；gate = 有要派的活，摆一道确认门等用户点头。
 */
type BubaoDispatchOutcome =
    | { kind: "none" }
    | { kind: "answered" }
    | { kind: "gate"; plan: StewardPlan };

/** 聊天区下面还有什么：几条新消息，或者一条变长了的老消息。
 *
 * 两者不能混成一句话：「下面还有 3 条新消息」和「下面有更新的内容」说的是
 * 不同的东西 —— 前者是新到的气泡，后者是已经存在的那条被补齐了（富汇报
 * 补结论和产出物、模型换了措辞）。谎称新消息，用户点进去看不到新气泡。 */
interface BubaoUnreadBelow {
    count: number;
    updated: boolean;
}

export function BubaoWorkbench({
    lang,
    underlyingTabId,
    activeTabKey,
    retireOnTabChange = true,
    tasks: catalog = NO_TASKS,
    livePaths,
    savedPet,
    profile,
    providers = [],
    availability = "",
    taskProviders = [],
    connectors = [],
    chatFontSize = 14,
    chatFontFamily = "system",
    theme: themeProp,
    notificationsActive = true,
    onOpenTask,
    onClose,
    onHideWindow,
    onToggleMaximize,
    maximized = false,
    pendingTick = 0,
}: Props) {
    // 气泡与汇报卡片里的 Markdown 需要一份 Theme。产品里 App 把当前方案的
    // Theme 传下来（明暗切换即时生效）；预览/测试没传就按存储的设置解析。
    const storedTheme = useAssistantTheme();
    const theme = themeProp ?? storedTheme;
    const bellUnreadCount = useSharedUnreadCount();
    const bellLabel = bellUnreadCount > 0
        ? localizeText(
            lang,
            `Notifications, ${bellUnreadCount} unread`,
            `通知，${bellUnreadCount} 条未读`,
            `通知，${bellUnreadCount} 條未讀`,
        )
        : localizeText(lang, "Notifications", "通知", "通知");
    const handleBellClick = useCallback(() => {
        window.dispatchEvent(new CustomEvent("maclaw:open-system-notifications", { detail: { toggle: true } }));
    }, []);
    const stewardTasks = useSyncExternalStore(subscribeStewardTasks, getStewardTasks, getStewardTasks);
    const stewardReports = useSyncExternalStore(subscribeStewardReports, getStewardReports, getStewardReports);
    // 聊天消息在模块级 store（bubaoChat.ts）：cover 切走任务 tab 时整体卸载，
    // 组件本地的 useState 会跟着丢，模块级状态不会 —— 切回来聊天还在。
    const chatMessages = useSyncExternalStore(subscribeBubaoChat, getBubaoChatMessages, getBubaoChatMessages);
    // 按任务分道：显示哪几条由线程决定，存档与贴底逻辑照旧。
    const threadMessages = useSyncExternalStore(subscribeBubaoChat, getBubaoThreadMessages, getBubaoThreadMessages);
    const chatThreads = useSyncExternalStore(subscribeBubaoChat, getBubaoChatThreads, getBubaoChatThreads);
    const chatThread = useSyncExternalStore(subscribeBubaoChat, getBubaoChatThread, getBubaoChatThread);
    const archivedCount = useSyncExternalStore(subscribeBubaoChat, getBubaoArchivedCount, getBubaoArchivedCount);
    const chatCleared = useSyncExternalStore(subscribeBubaoChat, getBubaoChatCleared, getBubaoChatCleared);
    const [historyOpen, setHistoryOpen] = useState(false);
    /** 上一场（历史场次）只读对话框（P0-2）。 */
    const [sessionsOpen, setSessionsOpen] = useState(false);
    const [draft, setDraft] = useState("");
    const [attached, setAttached] = useState<StewardFile[]>([]);
    const [pending, setPending] = useState<StewardPlan | null>(null);
    const [working, setWorking] = useState(false);
    const [queuedCount, setQueuedCount] = useState(0);
    const [effects, setEffects] = useState<string[]>([]);
    const [voiceOn, setVoiceOn] = useState(() => loadBubaoVoiceReadback());
    /** The running task the next sentence is aimed at. Empty = normal turn. */
    const [supplementTarget, setSupplementTarget] = useState<StewardTask | null>(null);
    /** 这件活挑的模型。空 = 跟随布宝设置里那套默认。
     *  挑只对**下一件**活生效 —— 已经在跑的活不换模型。 */
    const [modelPick, setModelPick] = useState<{ provider: string; model: string }>({ provider: "", model: "" });
    /** 设置里保存的模型搭配（任务半）解析出的默认标签：没临时挑模型时
     *  输入区 chip 直接显示它，不再只说「跟随布宝设置」。 */
    const [pairingTaskLabel, setPairingTaskLabel] = useState("");
    /** 工作台授权档位（会话级，重启回到「跟随全局」；不写全局完全访问配置）。 */
    const permissionChoice = useSyncExternalStore(subscribeBubaoPermission, getBubaoPermissionChoice, getBubaoPermissionChoice);
    const [globalFullAccess, setGlobalFullAccess] = useState(false);
    const permissionMenuOpenRef = useRef(false);
    /** 派发这一刻真正要钉在任务上的档位；「跟随全局」时按全局完全访问解析。 */
    const effectivePermission = bubaoEffectivePermission(permissionChoice, globalFullAccess);
    /** 模型选择器开没开。 */
    const [modelPickOpen, setModelPickOpen] = useState(false);
    /** 弹层的 fixed 坐标（portal 到 body，锚在 chip 上）。 */
    const [pickPos, setPickPos] = useState<ProviderDropdownPos | null>(null);
    /** chip 外壳：点外面收起与 fixed 定位都靠它。 */
    const modelAnchorRef = useRef<HTMLDivElement>(null);
    /** portal 出去的面板：面板上的点击不算「点外面」。 */
    const modelPanelRef = useRef<HTMLDivElement>(null);
    /** 收盖 Esc 让位用的同步位（弹层开着 = Esc 先归弹层）。 */
    const modelPickOpenRef = useRef(false);
    useEffect(() => {
        modelPickOpenRef.current = modelPickOpen;
    }, [modelPickOpen]);
    /** The bubble that is waiting for its task key. */
    const lastUserBubbleRef = useRef(0);
    const composerRef = useRef<HTMLDivElement>(null);
    const draftRef = useRef<HTMLTextAreaElement>(null);
    /** `@` 任务选择器状态：光标位置、高亮索引、按 Esc 临时收起的 `@` 起点、已选任务映射。 */
    const [mentionCaret, setMentionCaret] = useState(0);
    const [mentionActiveIndex, setMentionActiveIndex] = useState(0);
    const [mentionDismissedStart, setMentionDismissedStart] = useState<number | null>(null);
    const mentionSelectionsRef = useRef<BubaoMentionSelection[]>([]);
    const mentionMenuOpenRef = useRef(false);
    const pendingMentionCaretRef = useRef<number | null>(null);
    const logRef = useRef<HTMLDivElement>(null);
    const cancelBtnRef = useRef<HTMLButtonElement>(null);
    const confirmBtnRef = useRef<HTMLButtonElement>(null);
    const pendingRef = useRef<StewardPlan | null>(null);
    const pendingFilesRef = useRef<StewardFile[]>([]);
    /** A route question (which MBot / which computer) owns the next message. */
    const pendingRouteRef = useRef<{ plan: StewardPlan; files: StewardFile[] } | null>(null);
    /** Per-attachment recognized text, keyed like filePromptKey. */
    const inspectDigestsRef = useRef<Map<string, string>>(new Map());
    /** In-flight inspections so a send can wait briefly for the text. */
    const inspectPromisesRef = useRef<Map<string, Promise<void>>>(new Map());
    /** Invalidates a late route result after cancel/close. */
    const turnSeqRef = useRef(0);
    /** 输入区上方的待处理状态条（P0-1）：只认宿主聚合接口。 */
    const [pendingItems, setPendingItems] = useState<BubaoPendingItem[]>([]);
    const pendingRefreshAtRef = useRef(0);
    const pendingRefreshInFlightRef = useRef(false);
    const refreshPendingActions = useCallback((force = false) => {
        if (typeof BubaoPendingActions !== "function") return;
        const now = Date.now();
        if (!force && now - pendingRefreshAtRef.current < 1500) return;
        if (pendingRefreshInFlightRef.current) return;
        pendingRefreshAtRef.current = now;
        pendingRefreshInFlightRef.current = true;
        void (async () => {
            try {
                const rows = await BubaoPendingActions();
                setPendingItems(Array.isArray(rows) ? rows : []);
            } catch {
                // 读不到待处理不打扰用户；下一次任务事件或焦点回来再拉。
            } finally {
                pendingRefreshInFlightRef.current = false;
            }
        })();
    }, []);
    useEffect(() => {
        refreshPendingActions(true);
        const onFocus = () => refreshPendingActions(true);
        window.addEventListener("focus", onFocus);
        return () => window.removeEventListener("focus", onFocus);
    }, [refreshPendingActions]);
    // 任务状态事件由宿主统一订阅（BubaoWorkbenchHost 已在听），工作台只跟着
    // 宿主递增的 tick 节流刷新 —— 同一事件挂两个监听会让"最后一个 handler"
    // 的测试捕获和真实派发都变得依赖注册顺序。
    useEffect(() => {
        if (pendingTick <= 0) return;
        refreshPendingActions();
    }, [pendingTick, refreshPendingActions]);
    const workingRef = useRef(false);
    const busyRef = useRef(false);
    type BubaoTurnEventPayload = {
        turn_id?: string;
        kind?: string;
        phase?: string;
        handled?: boolean;
        reply?: string;
        source?: string;
        reason?: string;
        delete?: { ids?: string[]; summary?: string; note?: string; used?: boolean; reason?: string };
        dispatch_arrange?: boolean;
        dispatch_plan?: BubaoDispatchPlanResult;
    };
    const activeTurnsRef = useRef<Map<string, {
        kind: "casual_chat" | "delete_targets" | "dispatch";
        replyId: number;
        userBubbleId?: number;
        text: string;
        /** 候选闲聊被连续补充说明合并时，保留每条原始用户文案，供下一次合并精准从 history 末尾去重。 */
        mergedTexts?: string[];
        plan: StewardPlan;
        files: StewardFile[];
        smallTalkTurn?: boolean;
        initialComposing?: boolean;
        thinkingReply?: boolean;
        smallTalkCandidate?: boolean;
        casualChatHistory?: Array<{ role: string; text: string }>;
        casualChatMergedTexts?: string[];
        intakeShadowPrev?: string;
        intakeShadowTasks?: BubaoIntakeShadowTask[];
        deleteCandidates?: Array<{ id: string; name: string; status?: string; projectPath: string }>;
        dispatchRows?: BubaoDispatchRow[];
    }>>(new Map());
    const earlyTurnEventsRef = useRef<Map<string, BubaoTurnEventPayload>>(new Map());
    const supersededTurnIdsRef = useRef<Set<string>>(new Set());
    const handleTurnEventRef = useRef<(event: BubaoTurnEventPayload) => void>(() => {});
    const pendingGatesQueueRef = useRef<Array<{ plan: StewardPlan; files: StewardFile[] }>>([]);
    const queuedSendsRef = useRef<Array<{
        text: string;
        files: StewardFile[];
        voice: boolean;
        opts?: { kind?: StewardKind; workingDir?: string; local?: boolean; onStart?: () => void };
        mentions?: BubaoMentionSelection[];
    }>>([]);
    /** 一轮里读一次任务清单：范围那条路和调度那条路都要看家里，读两遍是
     * 同一份清单付两次钱，而且两次快照未必是同一份。 */
    const taskListRef = useRef<Promise<BubaoTaskRecord[]> | null>(null);

    // —— 聊天 | 任务栏分隔线：拖动调宽（双击恢复默认） ——
    // 宽度只在用户拖过之后才内联成 --bubao-board-width；没拖过时把手（以及
    // aria 读数）跟着 CSS 断点的默认值走，小窗口仍然是 CSS 说了算。
    const workbenchRef = useRef<HTMLElement>(null);
    const boardSplitterRef = useRef<HTMLDivElement>(null);
    const boardResizeStartRef = useRef({ x: 0, width: 0 });
    const boardResizePendingWidthRef = useRef<number | null>(null);
    const boardResizePointerIdRef = useRef<number | null>(null);
    /** 用户拖出来的宽度（存档值）。窗口变窄只收显示宽度，不改这个偏好 ——
     *  否则在大窗口拖到 560、缩一下窗口再放大，用户的宽度就被永久改掉了。 */
    const [boardWidth, setBoardWidth] = useState<number | null>(readSavedBubaoBoardWidth);
    const [workbenchWidth, setWorkbenchWidth] = useState(0);
    const [isBoardResizing, setIsBoardResizing] = useState(false);
    const boardWidthNow = boardWidth == null
        ? defaultBubaoBoardWidth()
        : clampBubaoBoardWidth(boardWidth, workbenchWidth);

    const beginBoardResize = (event: ReactPointerEvent<HTMLElement> | ReactMouseEvent<HTMLElement>) => {
        // 只认主键：右键/中键按下不该把分隔线拽走，也不该吞掉右键菜单。
        if (event.button !== 0) return;
        event.preventDefault();
        event.stopPropagation();
        // 起点取任务栏此刻的真实宽度：内联变量可能还没写过（CSS 断点的
        // 默认值），第一次按下也不能跳。
        const board = workbenchRef.current?.querySelector<HTMLElement>(".bubao-board");
        boardResizeStartRef.current = {
            x: event.clientX,
            width: Math.round(board?.getBoundingClientRect().width || boardWidthNow),
        };
        boardResizePendingWidthRef.current = null;
        const nativeEvent = event.nativeEvent as MouseEvent & { pointerId?: number };
        boardResizePointerIdRef.current = typeof nativeEvent.pointerId === "number" ? nativeEvent.pointerId : null;
        document.body.style.cursor = "col-resize";
        document.body.style.userSelect = "none";
        setIsBoardResizing(true);
    };

    useEffect(() => {
        if (!isBoardResizing) return;
        const applyWidth = (clientX: number) => {
            const workbench = workbenchRef.current;
            const currentWorkbenchWidth = workbench?.clientWidth ?? 0;
            // 分隔线在任务栏左缘：往左拖 = 任务栏变宽。拖动过程中直接写 CSS
            // 变量与 aria-valuenow，避免每次 pointermove 都重渲染整个工作台；
            // 松手时再提交一次 setBoardWidth 存档。
            const raw = boardResizeStartRef.current.width + (boardResizeStartRef.current.x - clientX);
            const next = clampBubaoBoardWidth(raw, currentWorkbenchWidth);
            if (next === boardResizePendingWidthRef.current) return;
            boardResizePendingWidthRef.current = next;
            workbench?.style.setProperty("--bubao-board-width", `${next}px`);
            boardSplitterRef.current?.setAttribute("aria-valuenow", String(next));
        };
        const handlePointerMove = (event: PointerEvent) => {
            if (boardResizePointerIdRef.current !== null && event.pointerId !== boardResizePointerIdRef.current) return;
            event.preventDefault();
            applyWidth(event.clientX);
        };
        const handleMouseMove = (event: MouseEvent) => applyWidth(event.clientX);
        const finish = (event?: PointerEvent) => {
            if (event && boardResizePointerIdRef.current !== null && event.pointerId !== boardResizePointerIdRef.current) return;
            boardResizePointerIdRef.current = null;
            const committed = boardResizePendingWidthRef.current;
            boardResizePendingWidthRef.current = null;
            if (committed !== null) {
                setBoardWidth((prev) => (prev === committed ? prev : committed));
            }
            setIsBoardResizing(false);
        };
        const handleMouseUp = () => finish();
        // 指针移出窗口/失焦时收不到 pointerup：留着 col-resize 光标不放、
        // 下一次移动还会继续改宽，所以失焦一律算松手。
        const handleBlur = () => finish();
        window.addEventListener("pointermove", handlePointerMove, { passive: false });
        window.addEventListener("pointerup", finish);
        window.addEventListener("pointercancel", finish);
        window.addEventListener("blur", handleBlur);
        // 鼠标事件只给没有 PointerEvent 的环境兜底；Chromium 里 pointermove
        // 已经覆盖，重复监听只会把同一帧处理两遍。
        const mouseOnly = typeof window.PointerEvent === "undefined";
        if (mouseOnly) {
            window.addEventListener("mousemove", handleMouseMove);
            window.addEventListener("mouseup", handleMouseUp);
        }
        return () => {
            window.removeEventListener("pointermove", handlePointerMove);
            window.removeEventListener("pointerup", finish);
            window.removeEventListener("pointercancel", finish);
            window.removeEventListener("blur", handleBlur);
            if (mouseOnly) {
                window.removeEventListener("mousemove", handleMouseMove);
                window.removeEventListener("mouseup", handleMouseUp);
            }
            document.body.style.cursor = "";
            document.body.style.userSelect = "";
        };
    }, [isBoardResizing]);

    // 记住用户拖出来的宽度；双击恢复默认（清存档）后重新交回 CSS 断点。
    useEffect(() => {
        if (isBoardResizing) return;
        try {
            if (boardWidth == null) window.localStorage.removeItem(BUBAO_BOARD_WIDTH_STORAGE_KEY);
            else window.localStorage.setItem(BUBAO_BOARD_WIDTH_STORAGE_KEY, String(boardWidth));
        } catch {
            // 存储不可用（隐私模式/嵌入式）时只在本次会话里生效。
        }
    }, [boardWidth, isBoardResizing]);

    // 只记录工作台当前宽度：显示宽度在渲染时按它收口（见 boardWidthNow）。
    // 没拖过（boardWidth == null）时完全不介入，CSS 断点自己的默认值更合适。
    useLayoutEffect(() => {
        const workbench = workbenchRef.current;
        if (!workbench) return;
        const apply = () => {
            const next = workbench.clientWidth;
            setWorkbenchWidth((prev) => (prev === next ? prev : next));
        };
        apply();
        if (typeof ResizeObserver === "undefined") return;
        const observer = new ResizeObserver(apply);
        observer.observe(workbench);
        return () => observer.disconnect();
    }, []);

    const stepBoardWidth = (next: number) => {
        setBoardWidth(clampBubaoBoardWidth(next, workbenchRef.current?.clientWidth ?? workbenchWidth));
    };

    // 语音输入与 agent 输入区同一套（DesktopBotComposer 同款接线）：录音设备
    // 用设置里选的 audio_input_device_id（跟 config-changed 实时换），识别出
    // 的每句话直接走 sendText 发送，而且只带那句话 —— 输入框里的草稿和附件
    // 属于下一次打字发送，语音轮一个都不动（voice never edits the draft）。
    // 布宝正在跑或等确认时发不出去，话不能丢 —— 落回草稿框等下一次发送。
    const [voiceDeviceId, setVoiceDeviceId] = useState("");
    useEffect(() => {
        let live = true;
        const load = () => {
            LoadConfig().then((cfg) => {
                const id = (cfg as { audio_input_device_id?: unknown })?.audio_input_device_id;
                if (live && typeof id === "string") setVoiceDeviceId(id);
                // 「跟随全局」档位要和 agent 输入区的全局完全访问开关同一口径。
                const fullAccess = (cfg as { subagent_full_access?: unknown })?.subagent_full_access;
                if (live && typeof fullAccess === "boolean") setGlobalFullAccess(fullAccess);
                // 模型搭配（P1-1）：任务模型半是新建任务的默认模型。
                const pairing = (cfg as {
                    bubao_model_pairing?: { task?: { provider?: unknown; model?: unknown } };
                })?.bubao_model_pairing;
                if (live) {
                    const provider = typeof pairing?.task?.provider === "string" ? pairing.task.provider.trim() : "";
                    const model = typeof pairing?.task?.model === "string" ? pairing.task.model.trim() : "";
                    setPairingTaskLabel(provider ? `${provider}${model ? ` · ${model}` : ""}` : "");
                }
            }).catch(() => {});
        };
        load();
        const offChanged = EventsOn("config-changed", load);
        const offUpdated = EventsOn("config-updated", load);
        return () => {
            live = false;
            if (typeof offChanged === "function") offChanged();
            if (typeof offUpdated === "function") offUpdated();
        };
    }, []);
    const voice = useVoiceInput((spoken) => {
        if (!shouldDispatchASRText(spoken)) return;
        if (busyRef.current || pendingRef.current) {
            setDraft((prev) => clipStewardDraft(joinSpokenDraft(prev, spoken)));
            return;
        }
        void sendText(spoken, true);
    }, voiceDeviceId, { petIntegration: false, externalStartEvent: false });
    const voiceControls = useAIAssistantVoiceControls({
        inputRef: draftRef,
        petFocusInputSeq: 0,
        petVoiceStartSeq: 0,
        ready: true,
        voiceInput: voice,
    });
    const voiceDisabled = voice.state === "transcribing" || !voice.asrReady;
    const textComposition = useTextCompositionGuard();

    // —— 输入区历史召回（↑/↓，agent composer 同一套 hook）——
    // 文字源 = bubaoChat 的用户行（聊天存档，重启后仍在，清屏即清空）；
    // 附件源 = bubaoInputHistory（会话级，发送时记录，重启后只有文字可召回）。
    const userPromptRows = useSyncExternalStore(subscribeBubaoChat, getBubaoUserPromptRows, getBubaoUserPromptRows);
    const inputEntries = useSyncExternalStore(subscribeBubaoInputHistory, getBubaoInputEntries, getBubaoInputEntries);
    const submittedPrompts = useMemo(() => userPromptRows.map((row) => row.text), [userPromptRows]);
    const submittedPromptAttachments = useMemo(() => {
        const sideTexts = inputEntries.map((entry) => entry.text);
        const sideAttachments = inputEntries.map((entry) => entry.attachments);
        return userPromptRows.map((row) => findNewestHistoryAttachments(sideTexts, sideAttachments, row.text) || undefined);
    }, [userPromptRows, inputEntries]);

    // 召回后光标落到行尾：接着改这条历史要直接能打字（FileCompanionComposer 同款）。
    const applyDraftValue = useCallback((next: string) => {
        const clipped = clipStewardDraft(next);
        setDraft(clipped);
        requestAnimationFrame(() => {
            const input = draftRef.current;
            if (!input) return;
            input.focus();
            input.setSelectionRange(clipped.length, clipped.length);
        });
    }, []);

    const applyHistoryAttachments = useCallback((snapshot: ComposerAttachmentSnapshot) => {
        setAttached(historyAttachmentsToStewardFiles(snapshot.pending));
    }, []);

    const readHistoryAttachments = useCallback((): ComposerAttachmentSnapshot => ({
        pending: historyAttachmentsFromSources(attached.map((file) => ({ filePath: file.path, fileName: file.name })), []),
        selectedFilePaths: [],
    }), [attached]);

    const {
        exitHistoryBrowsing,
        isSelectionCollapsedAtBoundary,
        recallHistory,
        rememberHistoryEdit,
        resetHistoryBrowsing,
    } = useAssistantInputHistory({
        applyInputValue: applyDraftValue,
        applyInputAttachments: applyHistoryAttachments,
        readInputAttachments: readHistoryAttachments,
        inputRef: draftRef,
        inputValue: draft,
        submittedPrompts,
        submittedPromptAttachments,
    });

    // Agent composer vocabulary (AssistantInputComposer): the shortcut
    // sentence lives on the row only while it fits; the send tooltip keeps
    // it when the row is narrow. Same zero-size clipped measure + observer
    // pattern, sized for this flat actions row.
    const shortcutHint = composerShortcutHint(lang ?? "zh-Hans");
    const actionsRef = useRef<HTMLDivElement>(null);
    const [hintFits, setHintFits] = useState(true);
    useLayoutEffect(() => {
        const row = actionsRef.current;
        if (!row) return;
        let cancelled = false;
        const apply = () => {
            if (cancelled) return;
            const measure = row.querySelector<HTMLElement>("[data-bubao-hint-measure]");
            if (!measure) return;
            const natural = measure.offsetWidth;
            if (natural <= 0) return; // layout not ready yet: keep showing
            const style = getComputedStyle(row);
            const rowWidth = Math.max(0, row.clientWidth
                - (parseFloat(style.paddingLeft || "") || 0)
                - (parseFloat(style.paddingRight || "") || 0));
            // Buttons only. The hint counts as a slot when it is in flow
            // (display:none reports offsetWidth 0), so the gap count is right
            // in both states: hidden → 3 gaps, visible → 4 (it sits between
            // the mic and the eraser). The visible hint's own width is the
            // measured natural width (flex-shrink: 0, nowrap).
            const hint = row.querySelector<HTMLElement>("[data-bubao-hint]");
            const hintInFlow = !!hint && hint.offsetWidth > 0;
            let fixed = 0;
            let count = 0;
            for (const node of Array.from(row.children)) {
                const child = node as HTMLElement;
                if (child.hasAttribute("data-bubao-hint-measure-host")) continue;
                if (child === hint) continue;
                if (child.offsetWidth <= 0 && child.offsetHeight <= 0) continue;
                fixed += child.offsetWidth;
                count += 1;
            }
            if (hintInFlow) count += 1;
            const gap = parseFloat(style.columnGap || "") || 0;
            const occupied = fixed + gap * (count - 1) + (hintInFlow ? natural : 0);
            setHintFits(occupied <= rowWidth);
        };
        const resize = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(apply);
        resize?.observe(row);
        apply();
        return () => {
            cancelled = true;
            resize?.disconnect();
        };
    }, [shortcutHint]);

    // 弹层 portal 到 body：输入卡片 overflow:hidden，面板留在卡内会被上沿
    // 裁掉 —— agent 与侧栏状态区的浮层都走 portal + fixed，这里同款。
    // 坐标用侧栏那把尺子（computeProviderDropdownPos）：优先向上开、
    // 贴边收拢、maxHeight 不许出视口；scroll/resize 时重算。
    const pickRafRef = useRef<number | null>(null);
    const updatePickPos = useCallback(() => {
        const anchor = modelAnchorRef.current;
        if (!anchor) return;
        const measured = modelPanelRef.current?.offsetWidth;
        const width = measured && measured > 0 ? measured : 320;
        const rect = anchor.getBoundingClientRect();
        const next = computeProviderDropdownPos(rect, {
            viewportWidth: window.innerWidth,
            viewportHeight: window.innerHeight,
            menuWidth: width,
        });
        // chip 在动作条的右端：右缘对齐读起来才是「从这个控件展开的」；
        // 左对齐（通用下拉的规则）会让面板悬在半空、伸去压右侧的任务列。
        next.left = clampDropdownLeft(rect.right - width, width, window.innerWidth);
        setPickPos((prev) => (providerDropdownPosEqual(prev, next) ? prev : next));
    }, []);
    useLayoutEffect(() => {
        if (!modelPickOpen) {
            setPickPos(null);
            return;
        }
        updatePickPos();
        const raf = requestAnimationFrame(() => updatePickPos());
        return () => cancelAnimationFrame(raf);
        // 输入区的已知位移都会挪动 chip：打字（textarea 长高）、附件条、
        // 快捷键句子进出场、补充条。开着的时候这些一变就重算，别让面板
        // 钉在旧坐标上。
    }, [modelPickOpen, updatePickPos, draft, attached.length, hintFits, supplementTarget]);
    useEffect(() => {
        if (!modelPickOpen) return;
        const schedule = () => {
            if (pickRafRef.current != null) return;
            pickRafRef.current = requestAnimationFrame(() => {
                pickRafRef.current = null;
                updatePickPos();
            });
        };
        window.addEventListener("resize", schedule);
        window.addEventListener("scroll", schedule, true);
        return () => {
            window.removeEventListener("resize", schedule);
            window.removeEventListener("scroll", schedule, true);
            if (pickRafRef.current != null) {
                cancelAnimationFrame(pickRafRef.current);
                pickRafRef.current = null;
            }
        };
    }, [modelPickOpen, updatePickPos]);
    // 点外面收起（portal 面板自己不算外面）。Esc 的归属跟收盖监听同一张
    // 让位表：确认框在顶上时 Esc 归确认框，历史召回让位给退出历史；
    // modelPickOpenRef 压着收盖监听 —— 一按 Esc 只收弹层，不收盖子。
    useEffect(() => {
        if (!modelPickOpen) return;
        const onPointerDown = (event: globalThis.MouseEvent) => {
            const anchor = modelAnchorRef.current;
            const panel = modelPanelRef.current;
            if (!event.target || !(event.target instanceof Node)) return;
            if (anchor?.contains(event.target) || panel?.contains(event.target)) return;
            setModelPickOpen(false);
        };
        const onKeyDown = (event: globalThis.KeyboardEvent) => {
            if (event.key !== "Escape") return;
            if (pendingRef.current || historyEscapeRef.current) return;
            event.preventDefault();
            setModelPickOpen(false);
        };
        document.addEventListener("mousedown", onPointerDown);
        document.addEventListener("keydown", onKeyDown);
        return () => {
            document.removeEventListener("mousedown", onPointerDown);
            document.removeEventListener("keydown", onKeyDown);
        };
    }, [modelPickOpen]);
    // 确认卡一到（发送后宿主回了一张待确认的方案），浮着的弹层就是陈设
    // —— 立刻收起，别让它悬在确认卡上面。
    useEffect(() => {
        if (pending) setModelPickOpen(false);
    }, [pending]);

    // Agent composer growth (useResizableAssistantInput.resizeInput): the
    // field grows with its content — no manual resize handle. The CSS floor
    // (74px) and ceiling (220px) keep the box in the agent's proportions.
    const resizeDraftInput = useCallback(() => {
        const input = draftRef.current;
        if (!input) return;
        input.style.height = "auto";
        input.style.height = `${Math.min(input.scrollHeight, 220)}px`;
    }, []);
    useEffect(() => { resizeDraftInput(); }, [draft, resizeDraftInput]);

    // The board array has to keep its identity between renders: the panel
    // memoizes its cards on it, and a fresh array every render would rebuild
    // every card on every keystroke in the composer.
    const board = useMemo(() => [...stewardTasks].sort((a, b) => b.recency - a.recency), [stewardTasks]);
    const pet = displayPet(savedPet, working || pending != null);
    // The title mascot follows 设置 → 宠物. The working swap above is only
    // the floating desktop pet (and the cover attribute tests read).
    const titleSkin = (savedPet?.skin || "").trim() || "ragdoll";
    const model = resolveBubaoModel(profile, providers, availability);
    // 这件活挑的模型：只对下一件活生效。没挑 = 跟随布宝设置里的默认。
    const modelPickLabel = modelPick.provider
        ? `${modelPick.provider}${modelPick.model ? ` · ${modelPick.model}` : ""}`
        : "";
    // 没临时挑模型时显示设置里保存的模型搭配（P1-1）；没保存搭配才说「跟随布宝设置」。
    const defaultModelLabel = modelPickLabel || pairingTaskLabel || "";
    const modelPickModels = taskProviders.find((option) => option.name === modelPick.provider)?.models || [];

    /** 换服务商：模型跟着换成那个服务商能用的第一个。 */
    function pickModelProvider(name: string) {
        if (!name) {
            setModelPick({ provider: "", model: "" });
            return;
        }
        const models = taskProviders.find((option) => option.name === name)?.models || [];
        setModelPick({
            provider: name,
            model: models.includes(modelPick.model) ? modelPick.model : (models[0] || ""),
        });
    }
    const title = localizeText(lang, "Bubao workbench", "布宝工作台", "布寶工作台");
    // 聊天正文的字形取设置里选的会话字体（agent 轨迹同一份选择）。
    const chatFace = resolveAssistantFont("conversation", chatFontFamily);

    useEffect(() => {
        const live = livePaths ?? LIVE_PATHS_EMPTY;
        for (const task of getStewardTasks()) {
            if (!task.projectPath) continue;
            if (stewardPathIsLive(task.projectPath, live)) {
                releaseStewardFinishHold(task.projectPath);
                if (task.status === "已完成") applyStewardTaskStatus(task.id, "进行中");
                continue;
            }
            if (task.status !== "进行中") continue;
            // Resume already told this row to keep going. The catalog finish bit
            // is the earlier run, so it waits until the path has been live again.
            if (stewardFinishHeldUntilLive(task.projectPath)) continue;
            const hit = catalog.find((item) => sameStewardPath(item.project_path, task.projectPath));
            // Cancel is terminal. A resume hold still blocks it, and the live
            // branch above does not turn 已取消 back into 进行中.
            if (hit && catalogTaskLooksCancelled(hit)) {
                applyStewardTaskStatus(task.id, "已取消");
                continue;
            }
            if (hit && catalogTaskLooksFinished(hit)) applyStewardTaskStatus(task.id, "已完成");
        }
    }, [catalog, stewardTasks, livePaths]);

    // 状态问句要能在重启后找到任务：板面是进程内的，任务列表不是。
    // catalog 一变就记一份快照，status_query 的应答在板面没有匹配时
    // 回落到这里（ListTasks 的持久行 + livePaths）。
    useEffect(() => {
        noteStewardCatalog(catalog, livePaths ?? LIVE_PATHS_EMPTY);
    }, [catalog, livePaths]);

    // 自动滚动：贴底跟随。
    //
    // 「贴底」必须在内容变高之前判断。汇报气泡带卡片高度，渲染完再量
    // scrollHeight，底部那点容差就被新气泡自己吃掉了 —— 一直贴着底读
    // 消息的读者会被误判成「上翻过」，新汇报就停在折叠线以下，跑完的
    // 结果没人看见。所以贴底状态由 scroll 事件维持成粘滞位：读者自己
    // 滚走了才松手，消息变高不算松手。
    //
    // 读者确实滚上去看历史时，不抢他的视口，但要留一个「下面有 N 条」
    // 的口子 —— 结果藏起来和没送到是一回事。
    const stickRef = useRef(true);
    const forceFollowRef = useRef(false);
    const seenIdsRef = useRef(0);
    const sigRef = useRef("");
    const unreadRef = useRef<BubaoUnreadBelow>({ count: 0, updated: false });
    const [unreadBelow, setUnreadBelow] = useState<BubaoUnreadBelow>({ count: 0, updated: false });
    useEffect(() => {
        const log = logRef.current;
        if (!log) return;
        const onScroll = () => {
            const following = log.scrollHeight - (log.scrollTop + log.clientHeight) <= 80;
            stickRef.current = following;
            // 读者自己滚回底部：下面的新东西已经看见了，角标收掉。
            if (following && unreadRef.current.count > 0) {
                unreadRef.current = { count: 0, updated: false };
                setUnreadBelow({ count: 0, updated: false });
            }
        };
        log.addEventListener("scroll", onScroll, { passive: true });
        return () => log.removeEventListener("scroll", onScroll);
    }, []);
    useEffect(() => {
        const log = logRef.current;
        if (!log || threadMessages.length === 0) return;
        // 新消息**按 id 数**，不按条数：活窗口有上限（40 条），满了以后条数
        // 不再涨（旧的滚进归档），按条数数就永远数不到新来的 —— 读者上翻
        // 着看历史，底下的新汇报就永远没有提示。
        // 数新消息按线程数：别的线上刚来的消息不是这一线的「下面有新东西」。
        const fresh = threadMessages.filter((bubble) => bubble.id > seenIdsRef.current).length;
        // 气泡数没变、内容却变了（汇报补了结论、模型换了措辞）：下面还是有
        // 新东西，只是长在已经存在的那条上。
        const sig = bubaoChatSignature(threadMessages);
        const changed = sig !== sigRef.current;
        sigRef.current = sig;
        for (const bubble of threadMessages) {
            if (bubble.id > seenIdsRef.current) seenIdsRef.current = bubble.id;
        }
        if (forceFollowRef.current || stickRef.current) {
            log.scrollTop = log.scrollHeight;
            stickRef.current = true;
            if (unreadRef.current.count > 0) {
                unreadRef.current = { count: 0, updated: false };
                setUnreadBelow({ count: 0, updated: false });
            }
        } else if (fresh > 0) {
            const next = { count: unreadRef.current.count + fresh, updated: unreadRef.current.updated };
            unreadRef.current = next;
            setUnreadBelow(next);
        } else if (changed) {
            // 下面那条变长了（富汇报补了结论和产出物）：它不是新消息，但读者
            // 看不到的是结果 —— 角标要说「下面有更新的内容」，别谎称新消息。
            const next = { count: 0, updated: true };
            unreadRef.current = next;
            setUnreadBelow(next);
        }
        forceFollowRef.current = false;
    }, [threadMessages]);

    // Voice-readback mirror: the announce effect must read the CURRENT switch,
    // not the one captured when the effect bound.
    const voiceOnRef = useRef(voiceOn);
    useEffect(() => { voiceOnRef.current = voiceOn; }, [voiceOn]);

    // 聊天消息现在活得比 cover 久：重新打开盖子时，历史气泡已经在了，
    // 不能把它们当成「新到的」再播一遍。挂载时先把已存在的最大序号吃进
    // 播报指针；这一步必须排在下面「汇报转气泡」的 effect 之前 —— 挂载
    // 那一轮 drain 出来的汇报是真正的新消息，初始化不能把它们吃掉。
    // 程序刚启动那一路（存档比挂载后到）不用挡：启动清屏不装回旧对话，
    // 水合落定后出现的气泡都是本轮新到的（见下面的播报 effect）。
    const spokenIdsRef = useRef<Set<number>>(new Set());
    // 模型的话迟到时，语音最多等这么久就先说宿主那句。
    const voiceDeadlinesRef = useRef<Map<number, ReturnType<typeof setTimeout>>>(new Map());
    useEffect(() => {
        for (const bubble of getBubaoChatMessages()) spokenIdsRef.current.add(bubble.id);
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    // 布宝 watcher 的汇报，变成布宝自己的话。
    //
    // 汇报是模块级状态：工作台关着的时候这个组件不挂载，那段时间跑完的
    // 任务也要记着，等盖子再打开的时候布宝才把它们说出来。盖着的时候来的
    // 汇报，这一句直接接在聊天末尾。
    useEffect(() => {
        const spoken = takeStewardReports()
            .map((report) => ({ report, text: stewardReportSentence(report, lang) }))
            .filter((item) => item.text.trim() !== "");
        if (spoken.length === 0) return;
        for (const item of spoken) {
            logBubaoWorkbench("report", {
                reason: item.report.reason,
                board_status: stewardReportBoardStatus(item.report.reason),
                has_summary: !!item.report.summary,
                attempts: item.report.attempts ?? 0,
            });
        }
        for (const item of spoken) {
            // 同一条汇报只占一个气泡：后端先报状态，再补发结论、完整回答和
            // 产出物，第二次来的落回原来那个气泡，把内容补齐。
            upsertBubaoChatReport(item.report, item.text);
        }
    }, [stewardReports, lang]);

    // Announce new assistant bubbles while the toggle is on. A bubble that is
    // still being composed waits: its wording is not final yet, and speaking
    // the host sentence would leave the voice out of sync with the text. The
    // spoken set walks message ids, so 清屏 resets the array without rewinding
    // it, and a bubble that landed while the switch was off stays silent.
    // 启动清屏之后存档不装回：本轮出现的每一条都是新到的，照常播。
    useEffect(() => {
        // 语音走全量，不走线程：布宝的声音是布宝的声音，不是某条线的。
        // 分道只管眼睛看到哪几条 —— 别的线上刚来的那一句，用户照样听得见。
        for (const bubble of chatMessages) {
            if (bubble.composing) continue;
            // 等结果的那一条还没有话可说：念出来是空的，也不该占掉播报指针。
            if (bubble.thinking) continue;
            if (spokenIdsRef.current.has(bubble.id)) continue;
            spokenIdsRef.current.add(bubble.id);
            if (!voiceOnRef.current) continue;
            if (bubble.role !== "assistant") continue;
            speakBubaoMessage(bubble.text);
        }
    }, [chatMessages]);

    // Playback for the backend's announcements. The audio event is this
    // surface's own channel; closing the cover drops whatever is queued or
    // playing with it.
    useEffect(() => {
        const off = EventsOn("bubao:tts:audio", (b64wav: string) => {
            playBubaoAnnouncement(String(b64wav || ""));
        });
        return () => {
            if (typeof off === "function") off();
            else EventsOff("bubao:tts:audio");
            stopBubaoAnnouncements();
            for (const timer of voiceDeadlinesRef.current.values()) clearTimeout(timer);
            voiceDeadlinesRef.current.clear();
        };
    }, []);

    function normalizeDispatchPlan(
        outcome: Awaited<ReturnType<typeof BubaoDispatchPlan>> | BubaoDispatchPlanResult | null | undefined,
    ): StewardDispatchPlan {
        return {
            survey: (outcome?.survey || []).map((row) => ({
                project_path: String(row?.project_path || ""),
                name: String(row?.name || ""),
                label: String(row?.label || ""),
                project: String(row?.project || ""),
                status: String(row?.status || ""),
                location: String(row?.location || ""),
                working_dir: String(row?.working_dir || ""),
                mode: String(row?.mode || ""),
                round: Number(row?.round || 0),
                started_at: String(row?.started_at || ""),
                finished_at: String(row?.finished_at || ""),
                output: String(row?.output || ""),
                error: String(row?.error || ""),
                end_reason: String(row?.end_reason || ""),
                end_detail: String(row?.end_detail || ""),
                goal: String(row?.goal || ""),
                read_error: String(row?.read_error || ""),
            })),
            findings: (outcome?.findings || [])
                .map((finding) => ({ scope: String(finding?.scope || ""), note: String(finding?.note || "") }))
                .filter((finding) => !!finding.note),
            newTasks: (outcome?.new_tasks || [])
                .map((task) => ({
                    name: String(task?.name || ""),
                    goal: String(task?.goal || ""),
                    project: String(task?.project || ""),
                    why: String(task?.why || ""),
                }))
                .filter((task) => !!task.name && !!task.goal),
            adjustments: (outcome?.adjustments || [])
                .map((adjustment) => ({
                    task: String(adjustment?.task || ""),
                    command: String(adjustment?.command || ""),
                    why: String(adjustment?.why || ""),
                    project_path: String(adjustment?.project_path || ""),
                    status: String(adjustment?.status || ""),
                }))
                .filter((adjustment) => !!adjustment.task && !!adjustment.command),
            source: outcome?.source,
        };
    }

    function presentConfirmGate(plan: StewardPlan, files: StewardFile[]) {
        if (!pendingRef.current) {
            pendingRef.current = plan;
            pendingFilesRef.current = files;
            setPending(plan);
            setEffects([]);
            return;
        }
        pendingGatesQueueRef.current.push({ plan, files });
    }

    function drainNextConfirmGate(): boolean {
        if (pendingRef.current) return true;
        const next = pendingGatesQueueRef.current.shift();
        if (!next) return false;
        pendingRef.current = next.plan;
        pendingFilesRef.current = next.files;
        setPending(next.plan);
        setEffects([]);
        return true;
    }

    function supersedePendingCasualChatCandidates(): string[] {
        const supersededTexts: string[] = [];
        for (const [turnId, ctx] of Array.from(activeTurnsRef.current.entries())) {
            if (ctx.kind !== "casual_chat" || ctx.smallTalkTurn) continue;
            activeTurnsRef.current.delete(turnId);
            if (supersededTurnIdsRef.current.size >= 64) {
                const oldest = supersededTurnIdsRef.current.values().next().value;
                if (oldest) supersededTurnIdsRef.current.delete(oldest);
            }
            supersededTurnIdsRef.current.add(turnId);
            earlyTurnEventsRef.current.delete(turnId);
            removeBubaoChatMessage(ctx.replyId);
            const parts = ctx.mergedTexts && ctx.mergedTexts.length > 0
                ? ctx.mergedTexts
                : (ctx.text || "").trim() ? [(ctx.text || "").trim()] : [];
            for (const part of parts) {
                const t = part.trim();
                if (t) supersededTexts.push(t);
            }
        }
        return supersededTexts;
    }

    function registerActiveTurn(
        turnId: string,
        ctx: {
            kind: "casual_chat" | "delete_targets" | "dispatch";
            replyId: number;
            userBubbleId?: number;
            text: string;
            mergedTexts?: string[];
            plan: StewardPlan;
            files: StewardFile[];
            smallTalkTurn?: boolean;
            initialComposing?: boolean;
            thinkingReply?: boolean;
            smallTalkCandidate?: boolean;
            casualChatHistory?: Array<{ role: string; text: string }>;
            casualChatMergedTexts?: string[];
            intakeShadowPrev?: string;
            intakeShadowTasks?: BubaoIntakeShadowTask[];
            deleteCandidates?: Array<{ id: string; name: string; status?: string; projectPath: string }>;
            dispatchRows?: BubaoDispatchRow[];
        },
    ) {
        activeTurnsRef.current.set(turnId, ctx);
        const early = earlyTurnEventsRef.current.get(turnId);
        if (early) {
            earlyTurnEventsRef.current.delete(turnId);
            handleTurnEventRef.current(early);
        }
        markIdle();
    }

    // 真双工后台处理器事件通道：前台只接待，后台并发搞事，结果按 turn_id 推回对应气泡。
    // 通过 handleTurnEventRef 保持单次订阅，避免切换依赖时重订阅丢事件；
    // 早于 ack 到达的终态事件暂存在 earlyTurnEventsRef，ack 登记后立刻回放。
    handleTurnEventRef.current = (event) => {
        const turnId = event?.turn_id;
        if (!turnId) return;
        if (event.phase !== "completed" && event.phase !== "failed") return;
        if (supersededTurnIdsRef.current.has(turnId)) {
            supersededTurnIdsRef.current.delete(turnId);
            return;
        }
        const ctx = activeTurnsRef.current.get(turnId);
        if (!ctx) {
            if (earlyTurnEventsRef.current.size >= 64) {
                const oldest = earlyTurnEventsRef.current.keys().next().value;
                if (oldest) earlyTurnEventsRef.current.delete(oldest);
            }
            earlyTurnEventsRef.current.set(turnId, event);
            return;
        }
        activeTurnsRef.current.delete(turnId);
        const continueDeferredPlanTurn = (target: typeof ctx) => {
            const runFinalPlan = () => {
                const finalizePlan = (finalPlan: StewardPlan) => {
                    updateBubaoChatMessage(target.replyId, finalPlan.reply, {
                        composing: false,
                        thinking: false,
                    });
                    if (stewardRouteNeedsAnswer(finalPlan)) {
                        const question = stewardRouteQuestionText(finalPlan, lang);
                        if (question) appendBubaoChatMessage("assistant", question);
                        pendingRouteRef.current = { plan: finalPlan, files: target.files };
                        return;
                    }
                    if (finalPlan.needsConfirm) {
                        presentConfirmGate(finalPlan, target.files);
                        return;
                    }
                    void finish(finalPlan, target.files, target.userBubbleId);
                };
                if (stewardRouteIsEligible(target.plan)) {
                    updateBubaoChatMessage(target.replyId, "", { composing: true, thinking: true });
                    void analyzeTurn(target.plan, target.text, target.files)
                        .then(finalizePlan)
                        .catch(() => finalizePlan(target.plan));
                    return;
                }
                finalizePlan(target.plan);
            };
            // 若轻通道判为非闲聊且原本命中跨任务调度门，再走后台 dispatch（关闭 smallTalkCandidate 防循环）。
            if (target.kind === "casual_chat" && target.dispatchRows && target.dispatchRows.length > 0) {
                const submitTurnFn = optionalBubaoAppBinding<(req: {
                    kind: "dispatch";
                    text: string;
                    lang?: string;
                    dispatch_rows?: ReturnType<typeof bubaoDispatchCandidates>["candidates"];
                }) => Promise<{ accepted: boolean; turn_id?: string; phase?: string; reason?: string }>>("BubaoSubmitTurn");
                const { candidates } = bubaoDispatchCandidates(target.plan.goal || target.text, target.dispatchRows);
                if (submitTurnFn && candidates.length > 0) {
                    updateBubaoChatMessage(target.replyId, "", { composing: true, thinking: true });
                    void submitTurnFn({
                        kind: "dispatch",
                        text: (target.plan.goal || target.text || "").trim(),
                        lang: lang || "",
                        dispatch_rows: candidates,
                    }).then((ack) => {
                        if (ack && ack.accepted && ack.turn_id) {
                            registerActiveTurn(ack.turn_id, {
                                kind: "dispatch",
                                replyId: target.replyId,
                                userBubbleId: target.userBubbleId,
                                text: target.text,
                                plan: target.plan,
                                files: target.files,
                                initialComposing: target.initialComposing,
                                thinkingReply: target.thinkingReply,
                                smallTalkCandidate: false,
                                intakeShadowPrev: target.intakeShadowPrev,
                                intakeShadowTasks: target.intakeShadowTasks,
                                dispatchRows: target.dispatchRows,
                            });
                            return;
                        }
                        continueDeferredPlanTurn({ ...target, kind: "dispatch", dispatchRows: undefined });
                    }).catch(() => continueDeferredPlanTurn({ ...target, kind: "dispatch", dispatchRows: undefined }));
                    return;
                }
            }
            const attachedPaths = target.files.map((f) => (f.path || "").trim()).filter(Boolean);
            const opsEligible = bubaoOpsBindingAvailable()
                && (target.files.length === 0 || attachedPaths.length > 0)
                && (target.plan.kind === "config" || target.plan.kind === "create_task");
            if (!opsEligible) {
                runFinalPlan();
                return;
            }
            updateBubaoChatMessage(target.replyId, "", { composing: true, thinking: true });
            void bubaoOpsTurn(target.text ?? "", lang ?? "", undefined, attachedPaths).then((ops) => {
                if (ops && ops.handled && ops.status !== "not_handled") {
                    const opsReply = bubaoOpsDisplayReply(ops, target.plan.reply);
                    updateBubaoChatMessage(target.replyId, opsReply, { composing: false, thinking: false });
                    if (ops.status === "needs_confirm" && ops.pending_token) {
                        const gatePlan: StewardPlan = {
                            ...target.plan,
                            needsConfirm: true,
                            reply: opsReply,
                            confirmQuestion: opsReply,
                            opsToken: ops.pending_token,
                        };
                        presentConfirmGate(gatePlan, target.files);
                        void refreshPendingActions(true);
                    }
                    return;
                }
                runFinalPlan();
            }).catch(runFinalPlan);
        };
        if (event.kind === "casual_chat") {
            const trimmedReply = (event.reply || "").trim();
            if (event.handled || ctx.smallTalkTurn) {
                if (ctx.intakeShadowTasks) {
                    recordBubaoIntakeShadow({
                        text: ctx.text,
                        prev: ctx.intakeShadowPrev || "",
                        kind: "small_talk",
                        plan: ctx.plan,
                        tasks: ctx.intakeShadowTasks,
                    });
                }
                const finalReply = trimmedReply || stewardSmallTalkFallbackReply(ctx.text, lang);
                updateBubaoChatMessage(ctx.replyId, finalReply, { composing: false, thinking: false });
                return;
            }
            if (ctx.intakeShadowTasks && !(ctx.dispatchRows && ctx.dispatchRows.length > 0)) {
                recordBubaoIntakeShadow({
                    text: ctx.text,
                    prev: ctx.intakeShadowPrev || "",
                    kind: ctx.plan.kind,
                    plan: ctx.plan,
                    tasks: ctx.intakeShadowTasks,
                });
            }
            // 候选闲聊/轻问答判为非轻通道：先经过 bubaoOpsTurn（避免把查任务/技能/配置等误建成重任务），
            // ops 未接手时再恢复宿主句（清掉 composing）并走确认门或常规建任务。
            continueDeferredPlanTurn(ctx);
            return;
        }
        if (event.kind === "delete_targets" && ctx.kind === "delete_targets") {
            let resolvedByModel = false;
            const sel = event.delete;
            if (sel && sel.used && Array.isArray(sel.ids)) {
                const byId = new Map((ctx.deleteCandidates || []).map((c) => [c.id, c]));
                const targets = sel.ids
                    .map((id) => byId.get(id))
                    .filter((c): c is NonNullable<typeof c> => Boolean(c))
                    .map((c) => ({ projectPath: c.projectPath, name: c.name, status: c.status }));
                const keepBoardTarget = targets.length === 0
                    && !String(sel.summary || "").trim()
                    && !String(sel.note || "").trim()
                    && Boolean(ctx.plan.deleteTargetId);
                if (!keepBoardTarget) {
                    applyModelDeleteTargetsToPlan(ctx.plan, targets, sel.summary, lang, sel.note);
                    resolvedByModel = true;
                }
            }
            if (!resolvedByModel && !ctx.plan.deleteTargetId) {
                attachDeleteTargetsToPlan(ctx.plan, catalog, lang);
            }
            updateBubaoChatMessage(ctx.replyId, ctx.plan.reply, { composing: false, thinking: false });
            if (ctx.plan.needsConfirm) {
                presentConfirmGate(ctx.plan, ctx.files);
                return;
            }
            void finish(ctx.plan, ctx.files);
            return;
        }
        if (event.kind === "dispatch" && ctx.kind === "dispatch") {
            const outcome = event.dispatch_plan;
            if (event.dispatch_arrange && outcome) {
                if (ctx.intakeShadowTasks) {
                    recordBubaoIntakeShadow({
                        text: ctx.text,
                        prev: ctx.intakeShadowPrev || "",
                        kind: "dispatch",
                        plan: ctx.plan,
                        tasks: ctx.intakeShadowTasks,
                    });
                }
                const dispatchPlan = normalizeDispatchPlan(outcome);
                const reply = stewardDispatchReply(dispatchPlan, lang);
                updateBubaoChatMessage(ctx.replyId, reply, { composing: false, thinking: false });
                const hasWork = dispatchPlan.newTasks.length > 0 || dispatchPlan.adjustments.length > 0;
                if (hasWork) {
                    const gatePlan: StewardPlan = {
                        ...ctx.plan,
                        kind: "dispatch",
                        needsConfirm: true,
                        reply,
                        confirmQuestion: stewardDispatchQuestion(dispatchPlan, lang),
                        dispatch: dispatchPlan,
                    };
                    presentConfirmGate(gatePlan, ctx.files);
                }
                return;
            }
            const resumeDispatchAsPlan = () => {
                if (ctx.intakeShadowTasks) {
                    recordBubaoIntakeShadow({
                        text: ctx.text,
                        prev: ctx.intakeShadowPrev || "",
                        kind: ctx.plan.kind,
                        plan: ctx.plan,
                        tasks: ctx.intakeShadowTasks,
                    });
                }
                continueDeferredPlanTurn(ctx);
            };
            // 不是调度回合：若本身也是闲聊/轻问答候选，先交给后台轻通道判断，避免误建任务并闪出派活模板句。
            if (ctx.smallTalkCandidate) {
                const submitTurnFn = optionalBubaoAppBinding<(req: {
                    kind: "casual_chat";
                    text: string;
                    lang?: string;
                    force_chat?: boolean;
                    history?: Array<{ role: string; text: string }>;
                }) => Promise<{ accepted: boolean; turn_id?: string; phase?: string; reason?: string }>>("BubaoSubmitTurn");
                const casualChatFn = optionalBubaoAppBinding<(req: {
                    text: string;
                    lang?: string;
                    force_chat?: boolean;
                    history?: Array<{ role: string; text: string }>;
                }) => Promise<{ handled: boolean; reply?: string; source?: string; reason?: string }>>("BubaoCasualChat");
                if (submitTurnFn) {
                    updateBubaoChatMessage(ctx.replyId, "", { composing: true, thinking: true });
                    void submitTurnFn({
                        kind: "casual_chat",
                        text: ctx.text,
                        lang: lang || "",
                        force_chat: false,
                        history: ctx.casualChatHistory || [],
                    }).then((ack) => {
                        if (ack && ack.accepted && ack.turn_id) {
                            registerActiveTurn(ack.turn_id, {
                                kind: "casual_chat",
                                replyId: ctx.replyId,
                                text: ctx.text,
                                mergedTexts: ctx.casualChatMergedTexts,
                                plan: ctx.plan,
                                files: ctx.files,
                                smallTalkTurn: false,
                                initialComposing: ctx.initialComposing,
                                thinkingReply: ctx.thinkingReply,
                                intakeShadowPrev: ctx.intakeShadowPrev,
                                intakeShadowTasks: ctx.intakeShadowTasks,
                            });
                            return;
                        }
                        resumeDispatchAsPlan();
                    }).catch(resumeDispatchAsPlan);
                    return;
                }
                if (casualChatFn) {
                    updateBubaoChatMessage(ctx.replyId, "", { composing: true, thinking: true });
                    void casualChatFn({
                        text: ctx.text,
                        lang: lang || "",
                        force_chat: false,
                        history: ctx.casualChatHistory || [],
                    }).then((res) => {
                        const trimmedReply = (res?.reply || "").trim();
                        if (res && res.handled) {
                            if (ctx.intakeShadowTasks) {
                                recordBubaoIntakeShadow({
                                    text: ctx.text,
                                    prev: ctx.intakeShadowPrev || "",
                                    kind: "small_talk",
                                    plan: ctx.plan,
                                    tasks: ctx.intakeShadowTasks,
                                });
                            }
                            const finalReply = trimmedReply || stewardSmallTalkFallbackReply(ctx.text, lang);
                            updateBubaoChatMessage(ctx.replyId, finalReply, { composing: false, thinking: false });
                            return;
                        }
                        resumeDispatchAsPlan();
                    }).catch(resumeDispatchAsPlan);
                    return;
                }
            }
            // 不是调度回合：恢复宿主句并继续常规执行。
            resumeDispatchAsPlan();
        }
    };

    useEffect(() => {
        const off = EventsOn("bubao:turn:event", (raw: unknown) => {
            const event = raw as {
                turn_id?: string;
                kind?: string;
                phase?: string;
                handled?: boolean;
                reply?: string;
                source?: string;
                reason?: string;
            } | null;
            if (event) handleTurnEventRef.current(event);
        });
        return () => {
            activeTurnsRef.current.clear();
            earlyTurnEventsRef.current.clear();
            supersededTurnIdsRef.current.clear();
            pendingGatesQueueRef.current = [];
            queuedSendsRef.current = [];
            if (typeof off === "function") off();
            else EventsOff("bubao:turn:event");
        };
    }, []);

    // Opening the cover must land focus inside it: keyboard users otherwise
    // stay on body, and focusing the composer means the first message can be
    // typed immediately. The confirm dialog re-routes focus when it appears.
    useEffect(() => {
        draftRef.current?.focus({ preventScroll: true });
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    useEffect(() => {
        if (!pending) return;
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key !== "Escape") return;
            // 确认框在顶上时收盖监听已卸载，这里顺手清掉可能残留的
            // 历史召回标志：别让它把确认框关掉之后的第一次收盖 Esc 吞掉。
            historyEscapeRef.current = false;
            event.preventDefault();
            cancel();
        };
        document.addEventListener("keydown", onKey);
        cancelBtnRef.current?.focus();
        return () => {
            document.removeEventListener("keydown", onKey);
            if (draftRef.current && document.contains(draftRef.current)) draftRef.current.focus();
        };
        // cancel reads refs only; re-binding on every pending identity is enough.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [pending]);

    // Without a confirm dialog, Escape closes the cover — the standard
    // full-surface affordance. With one up, the pending effect above owns
    // Escape (cancel first), and this listener is not mounted meanwhile.
    // With the history dialog open it stands down too: document listeners
    // run before the dialog's window listener, so the ref check is what
    // keeps one Escape from closing both.
    const historyOpenRef = useRef(false);
    useEffect(() => {
        historyOpenRef.current = historyOpen || sessionsOpen;
    }, [historyOpen, sessionsOpen]);
    // 输入区召回的 Esc 已在 textarea 的 onKeyDown 里处理掉（退出历史行走）：
    // 那里置位，这里的 document 监听看到就让路 —— 与 historyOpenRef 同一个
    // 让位模式，否则退出历史会连盖子一起收掉（preventDefault 拦不住
    // document 监听）。
    const historyEscapeRef = useRef(false);
    useEffect(() => {
        if (pending) return;
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key !== "Escape") return;
            if (historyEscapeRef.current) {
                historyEscapeRef.current = false;
                return;
            }
            if (historyOpenRef.current) return;
            // 模型弹层开着时让位：这一下 Esc 归弹层（它先注册先跑，收了
            // 弹层；ref 要到下一帧才翻 false，正好压住这一次收盖）。
            if (modelPickOpenRef.current) return;
            // 授权菜单开着时同样让位：这一下 Esc 归菜单，不收盖子。
            if (permissionMenuOpenRef.current) return;
            // `@` 任务选择器开着时同样让位：这一下 Esc 只关选择浮层。
            if (mentionMenuOpenRef.current) return;
            // 通知面板开着时同样让位：这一下 Esc 归通知面板（关面板或退回列表），不收盖子。
            if (document.querySelector('[data-testid="bubao-notification-slot"] [data-testid="notification-panel"]')) return;
            event.preventDefault();
            requestClose();
        };
        document.addEventListener("keydown", onKey);
        return () => document.removeEventListener("keydown", onKey);
        // requestClose reads refs only; pending flips ownership of Escape.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [pending]);

    // The cover sits over the chat column: a tab activated under it (sidebar
    // row click, resume, switcher) opens invisibly underneath — the same
    // "clicked, nothing happened" the remote cover fixes with
    // useRemoteCoverRetireOnTabActivate. The live visible-tab identity key
    // changing IS that activation; retire through requestClose so the pet
    // working state clears exactly like the close button. The ref starts at
    // the mount value, so opening the cover never retires itself.
    //
    // retireOnTabChange=false（启动默认那一顶）：启动时面板自己把上次那个
    // 任务页签恢复成当前页签，身份随之变 —— 那是启动的被动恢复，不是用户
    // 点了任务，盖子不能因此退场（退场 = 启动看到的是某个任务的 agent
    // 界面，不是工作台）。基线照样跟着更新，用户真的点了任务（页签再变
    // 一次）时仍然能判出来。
    const activeTabKeyRef = useRef(activeTabKey);
    useEffect(() => {
        if (activeTabKey === activeTabKeyRef.current) return;
        activeTabKeyRef.current = activeTabKey;
        if (!retireOnTabChange) return;
        requestClose();
        // requestClose reads refs only; a key change is the only trigger.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [activeTabKey, retireOnTabChange]);

    // The new-task wizard opens as a screen INSIDE the panel, while this cover
    // is an App-level sibling of the panel (z-index 9999) — the wizard would
    // open invisibly underneath. The remote cover can stack the wizard over
    // itself because both live inside the panel; this one retires instead.
    // requestClose keeps the pet-working cleanup identical to the close button.
    useEffect(() => {
        const onWizard = () => requestClose();
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, onWizard);
        return () => window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, onWizard);
        // requestClose reads refs only.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    // 启动默认那一顶不跟页签身份走，云端/远端会话又不换页签：用户点开的
    // 会话会停在盖子底下。那些手势（任务行、已经开着的任务、数字员工、
    // 历史会话、专家、项目页签、云端/远端）先调 dismissBubaoCover；这里把
    // 退场绑到 requestClose，宠物工作中状态与关闭按钮/页签切换同一条路。
    useEffect(() => {
        bindBubaoCoverDismiss(() => requestClose());
        return () => bindBubaoCoverDismiss(null);
        // requestClose reads refs only.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    /** 选完文件就开始识别：OCR/文档提取比打字慢，不能等按发送才开始。 */
    function inspectPickedFiles(picked: StewardFile[]) {
        const binding = BubaoInspectFiles as unknown as ((req: unknown) => Promise<unknown>) | undefined;
        if (typeof binding !== "function") return;
        for (const file of picked) {
            if (!file.path) continue;
            const key = filePromptKey(file);
            if (!key || inspectPromisesRef.current.has(key)) continue;
            const task = (async () => {
                try {
                    const result = await binding({
                        files: [{ name: file.name, path: file.path, kind: file.kind }],
                    });
                    const digest = Array.isArray(result)
                        ? result[0] as { text?: string; error?: string } | undefined
                        : undefined;
                    const text = String(digest?.text || "").trim();
                    const error = String(digest?.error || "").trim();
                    if (text) inspectDigestsRef.current.set(key, text);
                    setAttached((prev) => prev.map((row) => (
                        filePromptKey(row) === key
                            ? {
                                ...row,
                                text: text || row.text,
                                recognized: !!text,
                                recognizeError: error || row.recognizeError,
                            }
                            : row
                    )));
                } catch {
                    setAttached((prev) => prev.map((row) => (
                        filePromptKey(row) === key
                            ? { ...row, recognizeError: "附件识别失败" }
                            : row
                    )));
                }
            })();
            inspectPromisesRef.current.set(key, task);
            void task.finally(() => { inspectPromisesRef.current.delete(key); });
        }
    }

    /** Wait briefly for in-flight inspections. A cold OCR model must not hold
     * task creation open forever; the names/paths still go through. */
    async function waitForInspections(files: StewardFile[]) {
        const jobs = files
            .map((file) => inspectPromisesRef.current.get(filePromptKey(file)))
            .filter((job): job is Promise<void> => !!job);
        if (jobs.length === 0) return;
        await new Promise<void>((resolve) => {
            let done = false;
            const finish = () => {
                if (done) return;
                done = true;
                clearTimeout(timer);
                resolve();
            };
            const timer = setTimeout(finish, 6000);
            void Promise.allSettled(jobs).then(finish);
        });
    }

    function filesWithDigests(files: StewardFile[]): StewardFile[] {
        return files.map((file) => {
            const text = inspectDigestsRef.current.get(filePromptKey(file)) || file.text || "";
            return text ? { ...file, text } : file;
        });
    }

    /** Ask the backend where the work should run. Any failure keeps the host
     * plan, so the turn never dies on a classifier. */
    async function analyzeTurn(plan: StewardPlan, text: string, files: StewardFile[]): Promise<StewardPlan> {
        if (!stewardRouteIsEligible(plan)) return plan;
        const analyze = BubaoAnalyzeIntent as unknown as ((req: unknown) => Promise<StewardRoute | null | undefined>) | undefined;
        if (typeof analyze !== "function") return plan;
        try {
            const route = await analyze({
                text,
                lang: lang || "",
                files: files.map((file) => ({
                    name: file.name,
                    path: file.path || "",
                    kind: file.kind,
                    text: file.text || "",
                })),
                host_kind: plan.kind,
                host_mode: plan.mode === "coding_dev" ? "coding" : "chat",
            });
            return applyStewardRoute(plan, route, lang, files.length > 0);
        } catch {
            return plan;
        }
    }

    /** The operator answered "which MBot" or "which computer". Returns true
     * when the answer belonged to the pending route. */
    async function resolvePendingRoute(plan: StewardPlan, files: StewardFile[], text: string): Promise<boolean> {
        const answer = text.trim();
        if (!answer) return false;
        if (plan.place === "mbot" && stewardRouteNeedsAnswer(plan)) {
            const choice = chooseStewardMBotReply(answer, plan.mbotCandidates || []);
            if (!choice) return false;
            appendBubaoChatMessage("user", answer);
            setDraft("");
            busyRef.current = true;
            workingRef.current = true;
            setWorking(true);
            void SetBubaoPetWorking(true);
            try {
                if (choice.bot) {
                    const next: StewardPlan = {
                        ...plan,
                        routeQuestion: "",
                        mbotAction: "reuse",
                        mbotId: choice.bot.id,
                        mbotName: choice.bot.name,
                        needsConfirm: false,
                    };
                    next.reply = stewardMBotReuseReply(next, lang, files.length > 0);
                    appendBubaoChatMessage("assistant", next.reply);
                    await finish(next, files);
                } else {
                    // An explicit "new" answers the question and creates the
                    // bot; the operator already said they want one.
                    const next: StewardPlan = {
                        ...plan,
                        routeQuestion: "",
                        mbotAction: "create",
                        mbotId: "",
                        mbotName: choice.name,
                        needsConfirm: false,
                    };
                    next.reply = stewardMBotCreateReply(next, lang, files.length > 0);
                    appendBubaoChatMessage("assistant", next.reply);
                    await finish(next, files);
                }
            } catch {
                // The answer was consumed even if dispatch broke. Treating it
                // as a new request would run the same sentence twice.
                appendBubaoChatMessage("assistant", localizeText(
                    lang,
                    "That MBot hand-off did not go through. Try again shortly.",
                    "这次没能交给 MBot，稍后再试一次。",
                    "這次沒能交給 MBot，稍後再試一次。",
                ));
            } finally {
                markIdle();
            }
            return true;
        }
        if (plan.place === "remote" && stewardRouteNeedsAnswer(plan)) {
            const grant = chooseStewardRemoteReply(answer, plan.remoteCandidates || []);
            if (!grant) return false;
            appendBubaoChatMessage("user", answer);
            setDraft("");
            const next: StewardPlan = {
                ...plan,
                routeQuestion: "",
                remoteGrantId: grant.grantId,
                remoteMachine: grant.name,
                needsConfirm: true,
            };
            next.reply = stewardRemoteTargetReply(next, lang);
            next.confirmQuestion = stewardTargetConfirmQuestion(next, lang, files.length > 0);
            appendBubaoChatMessage("assistant", next.reply);
            pendingRef.current = next;
            pendingFilesRef.current = files;
            setPending(next);
            setEffects([]);
            // A pending confirmation keeps 布宝 working until the operator
            // answers, matching the host-gate behavior.
            busyRef.current = true;
            workingRef.current = true;
            setWorking(true);
            void SetBubaoPetWorking(true);
            return true;
        }
        return false;
    }

    function stewardStartedSentence(plan: StewardPlan): string {
        if (plan.place === "mbot") {
            return localizeText(
                lang,
                `MBot "${plan.mbotName || "MBot"}" has it.`,
                `MBot「${plan.mbotName || "MBot"}」已经接手了。`,
                `MBot「${plan.mbotName || "MBot"}」已經接手了。`,
            );
        }
        if (plan.place === "cloud") {
            return localizeText(
                lang,
                plan.cloudAgentName
                    ? `The task is running on cloud agent "${plan.cloudAgentName}".`
                    : "The task is running on the new cloud agent.",
                plan.cloudAgentName
                    ? `任务已经在云端 Agent「${plan.cloudAgentName}」上起来了。`
                    : "任务已经在新建的云端 Agent 上起来了。",
                plan.cloudAgentName
                    ? `任務已經在雲端 Agent「${plan.cloudAgentName}」上起來了。`
                    : "任務已經在新建的雲端 Agent 上起來了。",
            );
        }
        if (plan.place === "remote") {
            return localizeText(
                lang,
                `The task is on "${plan.remoteMachine}".`,
                `任务已经发到「${plan.remoteMachine}」上了。`,
                `任務已經發到「${plan.remoteMachine}」上了。`,
            );
        }
        return "";
    }

    /**
     * 把一句话交给一件已经交待出去的活。
     *
     * 它在跑 → 插进去（当前轮接着干，不重启、不换 run）；它不在跑 →
     * 照旧发命令（那是新的一轮）。
     *
     * 这条分界线是文章里最值钱的一条：任务进行中随时加需求、改方向。
     * 插不进去要说清楚是哪一种失败 —— 「没插进去」和「没送达」不是
     * 一回事，用户要知道自己那句话去了哪儿。
     */
    async function sendTaskInstruction(victim: StewardTask, text: string) {
        const body = text.trim();
        if (!body) return;
        const name = victim.name || victim.goal || "";
        // 在跑的那一件：先试插需求。
        if (victim.status === "进行中" && victim.projectPath) {
            try {
                const outcome = await BubaoSteerTask(victim.projectPath, body);
                if (outcome?.accepted) {
                    // 插进去了就说插进去了 —— 点名那件活，不说"已收到"。
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        `I handed "${name}" your addition. It keeps working on it.`,
                        `我把「${name}」的新要求递过去了，它接着干。`,
                        `我把「${name}」的新要求遞過去了，它接著幹。`,
                    ));
                    return;
                }
                // 没插进去：这一轮已经收不到新的调整了。
                appendBubaoChatMessage("assistant", localizeText(
                    lang,
                    `"${name}" has already closed its round, so your addition did not go in. Say it again and it starts a new round.`,
                    `「${name}」这一轮已经收不到了，你那句话没能递进去，再说一遍它就新开一轮。`,
                    `「${name}」這一轮已經收不到了，你那句話沒能遞進去，再說一遍它就新開一輪。`,
                ));
                return;
            } catch {
                // 插需求这条路走不通（任务其实没在跑）：退回发命令。
                // 命令那条路自己会说话，它没送达时也有话说。
            }
        }
        try {
            await BubaoSendTaskCommand(victim.projectPath, body);
        } catch {
            // The row keeps its own status (no row was invented); say
            // plainly that the command did not land.
            appendBubaoChatMessage("assistant", localizeText(
                lang,
                "The command did not reach the task. Try again shortly.",
                "这条命令没有送达到任务，稍后再试一次。",
                "這條命令沒有送達到任務，稍後再試一次。",
            ));
        }
    }

    /** 这条用户话属于哪件活。路径是建任务时给的，所以拿到路径再回填。
     * 异步并发发送时优先使用本轮捕获的 explicitId，避免后发消息覆盖 lastUserBubbleRef 导致串线。 */
    function tagUserBubble(path: string, explicitId?: number) {
        const id = explicitId && explicitId > 0 ? explicitId : lastUserBubbleRef.current;
        const key = bubaoTaskKeyForPath(path);
        if (!id || !key) return;
        updateBubaoChatMessage(id, "", { taskKey: key });
        if (lastUserBubbleRef.current === id) {
            lastUserBubbleRef.current = 0;
        }
    }

    /** 只看这件活的那条线。点行本身是「打开任务」（会把盖子收掉），
     * 这一条是「回到那句话」—— 不离开工作台。 */
    function focusThread(task: StewardTask) {
        const key = bubaoTaskKeyForPath(task.projectPath || "");
        if (!key) return;
        switchThread(key);
    }

    /** 切到某条线（空 = 全部）。切过去就落到那条线的最后一条。 */
    function switchThread(key: string) {
        setBubaoChatThread(key);
        // 切线要落到那条线的最后一条 —— 这正是「回来找不到刚才聊到哪了」
        // 的解法：点哪条线，就回到哪条线的话尾。
        forceFollowRef.current = true;
        stickRef.current = true;
        setUnreadBelow({ count: 0, updated: false });
        unreadRef.current = { count: 0, updated: false };
    }

    /**
     * 补充一句给正在跑的那件活。
     *
     * 输入框里有话就直接递过去；没有就先把输入框标成「正在给这件活
     * 补充」，下一句按补充处理。用户不该被要求先想好两段话。
     */
    async function supplementTask(task: StewardTask) {
        const body = draft.trim();
        if (!body) {
            setSupplementTarget(task);
            draftRef.current?.focus({ preventScroll: true });
            return;
        }
        setDraft("");
        await sendTaskInstruction(task, body);
    }

    /**
     * 用户点了画像卡上的一件建议。
     *
     * 那句话就是交待：布宝把它当成用户自己说的话，建一个任务跑起来。活儿
     * 落在建议点名的那个项目里 —— 建议既然说的是那个项目，就该在那儿做。
     */
    async function runProfileSuggestion(
        briefingId: number,
        briefing: BubaoProfileBriefing,
        suggestion: BubaoProfileSuggestion,
    ) {
        const decision = bubaoProfileUseDecision(briefing, { kind: "suggestion", suggestion });
        // 兜底模板只填草稿：用户改完再自己发，不直接建任务。
        if (decision.draft !== undefined) {
            setDraft(decision.draft);
            draftRef.current?.focus({ preventScroll: true });
            return;
        }
        if (!decision.send) return;
        await sendText(decision.prompt, false, {
            kind: "create_task",
            workingDir: decision.workingDir,
            local: true,
            // 卡片记「已经接下」的时刻 = 这一轮真的开出去了。sendText
            // 前面几道门（正忙着、上一句被问句吃掉、串空）都可能把这一轮
            // 退回来 —— 那时候卡片不能先记上「接下了」，否则活儿没开出来、
            // 卡却灰了，用户再也点不动它。同目录拒绝发生在发送之前，这里
            // 根本不会走到。
            onStart: () => {
                if (decision.mark) markBubaoBriefingUsed(briefingId, decision.mark);
                // 回流：接下了哪一类建议（§10.4）。报不报成都不挡这一轮。
                void reportProfileSuggestionFeedback("suggestion_accepted", profileSuggestionClass(suggestion));
            },
        });
    }

    /**
     * 用户在画像卡上自己写了一句话。
     *
     * 走的是同一件活（用户自己说的），只是没有点名项目：那就落在画像里
     * 最近的那个项目上 —— 卡片本来就是关于这些项目的。
     */
    async function runProfileOther(
        briefingId: number,
        briefing: BubaoProfileBriefing,
        text: string,
    ) {
        const decision = bubaoProfileUseDecision(briefing, { kind: "free_text", text });
        // 自写目录已经是今天接下的目录：发出之前就拒绝。不消耗自写那一次，
        // 也不再标一次编号。
        if (!decision.send) return;
        await sendText(decision.prompt, false, {
            kind: "create_task",
            workingDir: decision.workingDir,
            local: true,
            onStart: () => {
                if (decision.mark) markBubaoBriefingUsed(briefingId, decision.mark);
            },
        });
    }

    /** 用户跳过了这张卡：整张作废，编号和自写都不再可用。 */
    function skipProfileBriefing(briefingId: number, briefing: BubaoProfileBriefing) {
        const decision = bubaoProfileUseDecision(briefing, { kind: "skip" });
        if (decision.mark && markBubaoBriefingUsed(briefingId, decision.mark)) {
            // 回流：跳过了哪一类建议 —— 一条证据，不进雷区（D15）。
            void reportProfileSuggestionFeedback("suggestion_skipped", profileBriefingClass(briefing));
        }
    }

    /** 画像卡内切换场景：只换同一张卡的 suggestions，不产生第二张卡。 */
    async function switchProfileClass(bubbleId: number, cls: string) {
        try {
            const raw = await BubaoProfileSwitchClass(cls);
            const briefing = normalizeBubaoProfileBriefing(raw);
            if (!briefing) return;
            applyBubaoBriefingClass(bubbleId, briefing);
        } catch {
            // 切换失败：保持原场景。
        }
    }

    /**
     * 建一个任务。
     *
     * 挑了模型就走带选项的那条路；没挑的活还是原来那个调用形状 —— 那条
     * 形状有测试钉着，不能为了统一而改它。
     */
    async function createTaskForPlan(
        plan: StewardPlan,
        name: string,
        prompt: string,
        attachments: string[],
    ) {
        const routed = plan.place !== "local" || plan.location !== "";
        const withModel = !!(modelPick.provider || modelPick.model);
        // 只在用户明确选了档位时带上授权快照：「跟随全局」保持老的调用形状，
        // 任务照旧跟随全局设置。档位在这一刻定死，之后改选择不影响这件活。
        const explicitPermission = permissionChoice !== "global" ? effectivePermission : "";
        // 画像卡上的建议点名了项目：活儿落在那个项目里。空的时候还是老
        // 样子（空目录由后端按当前工作目录定）。
        const workingDir = plan.place === "local" ? (plan.workingDir || "") : "";
        if (routed || withModel || explicitPermission) {
            return await BubaoCreateRoutedTask({
                name,
                prompt,
                mode: plan.mode,
                working_dir: workingDir,
                location: plan.place === "cloud" ? "cloud" : plan.place === "remote" ? "remote_device" : "local",
                grant_id: plan.remoteGrantId || "",
                cloud_agent_id: plan.cloudAgentId || "",
                attachments,
                provider: modelPick.provider,
                model: modelPick.model,
                ...(explicitPermission ? { permission_mode: explicitPermission } : {}),
            });
        }
        return await BubaoCreateTask(name, prompt, plan.mode, workingDir, plan.location);
    }

    /**
     * 调度要看的那些件：板面自己交待出去的 + 任务清单里现读的那一份。
     *
     * 同一件事在两边都有时按路径去重，只算一件 —— 但两边的本事要合起来：
     * 板面知道这件活现在的状态，清单知道它跑在哪个目录（项目名从那儿来）。
     * 只留一边就丢一半事实：只剩板面就认不出项目，只剩清单就不知道它还活着。
     */
    function dispatchRows(): BubaoDispatchRow[] {
        const rows: BubaoDispatchRow[] = [];
        const byPath = new Map<string, BubaoDispatchRow>();
        const push = (
            name: string,
            projectPath: string,
            status?: string,
            recency?: number,
            workingDir?: string,
        ) => {
            const path = (projectPath || "").trim();
            if (!path) return;
            const key = path.toLowerCase();
            const existing = byPath.get(key);
            if (existing) {
                // 同一件事：缺的那一半从另一边补上，别把知道的事扔了。
                if (!existing.name && name) existing.name = name.trim();
                if (!existing.status && status) existing.status = status;
                if (!existing.workingDir && workingDir) existing.workingDir = workingDir.trim();
                return;
            }
            const row: BubaoDispatchRow = {
                name: (name || "").trim(),
                projectPath: path,
                workingDir: (workingDir || "").trim() || undefined,
                status,
                recency,
            };
            byPath.set(key, row);
            rows.push(row);
        };
        // 板面自己交待出去的那几件：它们知道自己现在的状态。
        for (const task of getStewardTasks()) {
            push(task.name || task.goal || "", task.projectPath || "", task.status, task.recency);
        }
        // 任务清单里现读的那一份：板面之外还有别的活，还带着它跑在哪个目录。
        for (const record of bubaoTaskRecords(catalog, livePaths ?? LIVE_PATHS_EMPTY)) {
            push(record.name, record.projectPath, record.status, record.recency, record.workingDir);
        }
        return rows;
    }

    /** 现读一次任务清单，这一轮里只读一次。 */
    function readTaskList(): Promise<BubaoTaskRecord[]> {
        if (!taskListRef.current) {
            const pending: Promise<BubaoTaskRecord[]> = bubaoTaskRecordsFromBackend(livePaths, catalog).catch((error) => {
                // 读失败不缓存：别把一次失败记成一整轮的空清单。
                if (taskListRef.current === pending) taskListRef.current = null;
                throw error;
            });
            taskListRef.current = pending;
        }
        return taskListRef.current;
    }

    /**
     * 家里有哪些活：清单里现读的那一份 + 板面自己交待出去的那几件。
     *
     * 范围那条路和调度这条路读的是**同一份** —— 两边认的不是同一批活，就会
     * 出现「调度抢走了范围那一轮」：范围只靠板面行成立时（布宝刚开的活，
     * 清单还没跟上），调度这边认不出来就把活接走了，范围那条路永远跑不到。
     *
     * 一轮里只读一次清单（readTaskList）。
     */
    async function householdRows(): Promise<BubaoScopeRow[]> {
        const rows: BubaoScopeRow[] = [];
        try {
            const records = await readTaskList();
            for (const record of records) {
                rows.push({
                    name: record.name,
                    projectPath: record.projectPath,
                    workingDir: record.workingDir || undefined,
                    recency: record.recency || 0,
                });
            }
        } catch {
            // 读不到家里就照旧：那一路自己会读一次。
            return [];
        }
        // 板面自己交待出去的那几件也在家里：清单还没记上的那几件。
        for (const row of getStewardTasks()) {
            rows.push({
                name: row.name || row.goal || "",
                projectPath: row.projectPath || "",
                recency: row.recency || 0,
            });
        }
        return rows;
    }

    /**
     * 不花钱的那道门：这句话指着家里已有的那几件吗？
     *
     * 指着才继续问模型。门是同步的 —— 宿主那句照旧先落屏，不因为多问一句
     * 就晚一步。
     *
     * 只有「要开新活」那一种回合才轮到调度：问数、问状态、删除、暂停、
     * 发命令、改配置……各有各的路和各自的门。调度去抢就是替别的门放宽了
     * —— 只许收窄不许放宽。
     */
    function dispatchGateRows(text: string, kind: StewardKind): BubaoDispatchRow[] {
        if (kind !== "create_task") return [];
        const goal = (text || "").trim();
        if (!goal) return [];
        const rows = dispatchRows();
        if (!rows.length) return [];
        if (!bubaoDispatchPointsAtExistingWork(goal, rows)) return [];
        return rows;
    }

    /**
     * 跨任务调度这一轮：触发 → 调查 → 判断 → 确认门。
     *
     * 认出来了就把答复落在那条气泡上，有要派的活再摆一道确认门 —— 派活要
     * 用户点头。不是调度回合（none）就把气泡原样还给调用方。
     */
    async function resolveDispatchTurn(
        replyId: number,
        plan: StewardPlan,
        text: string,
        rows: BubaoDispatchRow[],
    ): Promise<BubaoDispatchOutcome> {
        const goal = (plan.goal || text || "").trim();
        if (!goal) return { kind: "none" };
        const { candidates } = bubaoDispatchCandidates(goal, rows);
        if (!candidates.length) return { kind: "none" };
        let focus: string[] = [];
        try {
            const trigger = await BubaoDispatchTrigger({ text: goal, lang: lang || "", rows: candidates });
            if (!trigger?.arrange) return { kind: "none" };
            focus = trigger.focus || [];
        } catch {
            // 问不到模型就不是调度回合：走原来那条路。
            return { kind: "none" };
        }
        let outcome = null;
        try {
            outcome = await BubaoDispatchPlan({
                text: goal,
                lang: lang || "",
                rows: candidates,
                focus,
            });
        } catch {
            outcome = null;
        }
        // 绑定那一层把字段都标成可选：这里收口一次，缺的就当没有，
        // 不让 undefined 混进布宝的话里。
        const dispatch = normalizeDispatchPlan(outcome);
        const reply = stewardDispatchReply(dispatch, lang);
        updateBubaoChatMessage(replyId, reply, { composing: false, thinking: false });
        if (!dispatch.newTasks.length && !dispatch.adjustments.length) {
            // 只调查不安排也是答案：没有要派的活，不必过确认门。
            return { kind: "answered" };
        }
        return {
            kind: "gate",
            plan: {
                ...plan,
                kind: "dispatch",
                needsConfirm: true,
                reply,
                confirmQuestion: stewardDispatchQuestion(dispatch, lang),
                dispatch,
                subtasks: undefined,
            },
        };
    }


    /**
     * 新活落在哪个目录：调查里同一项目的那一件跑在哪，它就跑在哪。
     *
     * 云端/远端跑的那几件**不带路** —— 它们的目录不是本机目录，拿来当新活的
     * 工作目录，活就开到了一个本机上并不存在的地方。没有目录就在当前目录开。
     */
    function dispatchWorkingDir(project: string, survey: BubaoSurveyRow[]): string {
        const wanted = (project || "").trim().toLowerCase();
        if (!wanted) return "";
        for (const row of survey) {
            if ((row.project || "").trim().toLowerCase() !== wanted) continue;
            const location = (row.location || "").trim().toLowerCase();
            if (location && location !== "local") continue;
            return (row.working_dir || "").trim();
        }
        return "";
    }

    /**
     * 派活：新开的每一件各自建任务、各自被盯着、各自汇报；要调整的旧活
     * 各自收一条命令 —— 还在跑的那件走「插需求」，不打断当前这一轮。
     */
    async function applyDispatchPlan(plan: StewardPlan, dispatch: StewardDispatchPlan, files: StewardFile[]) {
        const attachments = files
            .map((file) => (file.path || "").trim())
            .filter((path) => path !== "");
        let opened = 0;
        // 送不进去的那些要明说：用户点的是头，这件事却没送进去 —— 只报一个
        // 成功数，插不进去的那几件就凭空消失了。
        const failed: string[] = [];
        for (const task of dispatch.newTasks) {
            const piecePlan: StewardPlan = {
                ...plan,
                kind: "create_task",
                name: task.name,
                goal: task.goal,
                // 模式按**它自己的**话算：调度句本身不写代码，按它算会把
                // 「抽一个公共模块」这种活开成聊天活儿（那种活干不了）。
                mode: stewardModeForGoal(task.goal),
                needsConfirm: false,
                subtasks: undefined,
                dispatch: undefined,
                workingDir: dispatchWorkingDir(task.project, dispatch.survey),
            };
            const { task: row } = commitStewardPlan(piecePlan, { confirmed: true, files });
            if (!row) {
                failed.push(task.name);
                continue;
            }
            try {
                // 新活带着用户当初那句话：只给模型写的那一句，新活就不知道
                // 用户到底要什么（拆解出来的每一件也一样带着整句交待）。
                const prompt = stewardDispatchTaskPrompt(task.goal, plan.goal, lang);
                const view = await createTaskForPlan(piecePlan, task.name, prompt, attachments);
                const path = String(view?.project_path || "");
                if (path) {
                    attachStewardProjectPath(row.id, path);
                    tagUserBubble(path);
                }
                opened += 1;
            } catch {
                // 这一件没建起来：它自己的行说「需要处理」，别的照跑。
                applyStewardTaskStatus(row.id, "需要处理");
                failed.push(task.name);
            }
        }
        let adjusted = 0;
        for (const adjustment of dispatch.adjustments) {
            const path = (adjustment.project_path || "").trim();
            if (!path) {
                failed.push(adjustment.task);
                continue;
            }
            try {
                if (adjustment.status === "running") {
                    // 还在跑的那件：插进当前这一轮，不打断它。
                    //
                    // 插进去也可能**没插进去**：那一轮已经收口时插需求不报错，
                    // 只回一句「这一轮收不到新的调整了」（bubao_steer.go）。
                    // 不看这个返回值，那一件就会**报成已调整** —— 活儿一件没动。
                    const outcome = await BubaoSteerTask(path, adjustment.command);
                    if (!outcome?.accepted) {
                        failed.push(adjustment.task);
                        continue;
                    }
                } else {
                    await BubaoSendTaskCommand(path, adjustment.command);
                }
                adjusted += 1;
            } catch {
                // 插不进去的那一件必须明说。
                failed.push(adjustment.task);
            }
        }
        appendBubaoChatMessage("assistant", stewardDispatchStartedReply(opened, adjusted, lang, failed));
    }

    /**
     * 「把项目的各个任务都…」：说的是家里**已经存在**的那几件，不是一件新活。
     *
     * 先读一次家里（任务清单 + 板面），认得出来的那几件就是这次的范围 —— 每件
     * 各建一个任务，走拆解那道确认门（用户看得见认的是哪几件）。范围由宿主认：
     * 行名与目录是事实，模型看不见家里有哪几件。
     *
     * 认不出来（话里没有范围，或家里没有对得上的）就照旧：还是一件新活。
     */
    async function scopePieces(plan: StewardPlan): Promise<{ assignment: string; pieces: StewardSubtask[] } | null> {
        const goal = (plan.goal || '').trim();
        // 不是「家里那几件」就别读家里 —— 读一次任务清单不便宜，每一轮建任务都
        // 付这笔钱不值当。
        if (!goal || !stewardScopeAsksEach(goal)) return null;
        const rows = await householdRows();
        if (rows.length < 2) {
            // 读不到家里就照旧：还是一件新活，不瞎猜一批。
            return null;
        }
        let outcome = null;
        try {
            outcome = await BubaoScopeMatch({
                text: goal,
                lang: lang || "",
                rows: rows.map((row) => ({
                    name: row.name,
                    project_path: row.projectPath,
                    working_dir: row.workingDir || undefined,
                    project: row.project || undefined,
                    recency: row.recency || undefined,
                })),
            });
        } catch {
            // 模型不可用时 fail-closed：照旧当一件新活，不瞎猜一批。
            return null;
        }
        const matchedRows = Array.isArray(outcome?.rows) ? outcome.rows : [];
        const action = (outcome?.action || "").trim();
        if (!outcome?.matched || !action || matchedRows.length < 2 || matchedRows.length > BUBBAO_SCOPE_MAX_PIECES) {
            return null;
        }
        const scope: BubaoScope = {
            phrase: (outcome.phrase || goal).trim(),
            action,
            rows: matchedRows.map((row) => ({
                name: (row?.name || "").trim(),
                projectPath: (row?.project_path || "").trim(),
                workingDir: row?.working_dir || undefined,
                project: row?.project || undefined,
            })).filter((row) => !!row.name),
        };
        if (scope.rows.length < 2) return null;
        const nameCounts = new Map<string, number>();
        for (const row of scope.rows) {
            nameCounts.set(row.name, (nameCounts.get(row.name) || 0) + 1);
        }
        logBubaoWorkbench('scope', { phrase: scope.phrase, rows: scope.rows.length });
        return {
            assignment: scope.phrase,
            pieces: scope.rows.map((row) => {
                const label = (nameCounts.get(row.name) || 0) > 1 && row.project
                    ? `${row.name}（${row.project}）`
                    : row.name;
                return {
                    name: stewardScopePieceName(scope, label),
                    goal: stewardScopePieceGoal(scope, label),
                };
            }),
        };
    }

    /**
     * 问后端：这件交待要拆成几件。拆不出来就是一件 —— 原样建一个任务，
     * 和以前一样。问句不拆，操作者说别拆也不拆（后端那两把关）。
     */
    async function breakdownPieces(plan: StewardPlan, files: StewardFile[]): Promise<StewardSubtask[]> {
        try {
            const outcome = await BubaoBreakdown({
                user_text: plan.goal,
                goal: plan.goal,
                name: plan.name,
                lang: lang || "",
                files: files.map((file) => file.name),
                intent: plan.kind,
            });
            const pieces = Array.isArray(outcome?.subtasks) ? outcome.subtasks : [];
            return pieces
                .map((piece) => ({
                    name: String(piece?.name || "").trim(),
                    goal: String(piece?.goal || "").trim(),
                    deliverable: String(piece?.deliverable || "").trim() || undefined,
                    parallel: piece?.parallel === true,
                }))
                .filter((piece) => piece.name !== "" && piece.goal !== "");
        } catch {
            // 拆不出来不是错：这件活还是一件活。
            return [];
        }
    }

    /**
     * 拆出来的每一件各自建一个任务：各自有板面行、各自被盯着、各自汇报。
     *
     * 共享的那份事实（原始交待 + 附件）跟着每一件走 —— 让任务自己去产出，
     * 布宝只负责盯与汇报，不自己拼素材。
     */
    async function createBreakdownTasks(plan: StewardPlan, pieces: StewardSubtask[], files: StewardFile[]) {
        const assignment = (plan.name || plan.goal || "").trim();
        const attachments = files
            .map((file) => (file.path || "").trim())
            .filter((path) => path !== "");
        let started = 0;
        for (const piece of pieces) {
            const piecePlan: StewardPlan = {
                ...plan,
                name: piece.name,
                goal: piece.goal,
                needsConfirm: false,
                subtasks: undefined,
            };
            const { task } = commitStewardPlan(piecePlan, { confirmed: true, files });
            if (!task) continue;
            const prompt = stewardCreatePrompt(
                // 共享的那份事实是**用户原话**（goal），不是板面行上的短名 ——
                // 这一件要知道自己属于哪件事。
                stewardPiecePrompt(piece, plan.goal || assignment, lang),
                files,
                lang,
            );
            try {
                const view = await createTaskForPlan(plan, piece.name, prompt, attachments);
                const path = String(view?.project_path || "");
                if (path) {
                    attachStewardProjectPath(task.id, path);
                    // 这一条用户话属于这件活：分道靠它。
                    tagUserBubble(path);
                }
                attachStewardTaskGroup(task.id, assignment, piece.deliverable);
                if (view?.failed) {
                    applyStewardTaskStatus(task.id, "需要处理");
                } else {
                    started += 1;
                }
            } catch {
                // 这一件没建起来：它自己的行说「需要处理」，别的件照跑。
                applyStewardTaskStatus(task.id, "需要处理");
            }
        }
        appendBubaoChatMessage("assistant", stewardBreakdownStartedReply(assignment, started, lang));
    }

    async function finish(plan: StewardPlan, files: StewardFile[], userBubbleId?: number) {
        // 跨任务调度：新开的每一件各自建任务、要调整的旧活各自收一条命令。
        if (plan.kind === "dispatch" && plan.dispatch) {
            await applyDispatchPlan(plan, plan.dispatch, files);
            return;
        }
        // 拆出来的每一件各自建一个任务。确认之后 finish 再进来时，
        // plan.subtasks 已经在里面了 —— 拆解只发生一次。
        if (plan.subtasks && plan.subtasks.length >= 2) {
            await createBreakdownTasks(plan, plan.subtasks, files);
            return;
        }
        const result = commitStewardPlan(plan, { confirmed: true, files });
        logBubaoWorkbench("commit", {
            kind: plan.kind,
            effects: result.effects.join(","),
            has_task: !!result.task,
            dropped_row: !!result.droppedRow,
        });
        setEffects(result.effects);
        // A dropped 待处理/需要处理 row may own a live scheduler entry; delete
        // it so the schedule does not outlive the row it came from.
        if (result.droppedRow?.scheduleId) {
            try {
                await DeleteScheduledTask(result.droppedRow.scheduleId);
            } catch {
                // The entry stays listed in the scheduler; the row still left.
            }
        }
        if (result.effects.includes("resume")) {
            const targets = plan.resumeTargets || [];
            for (const target of targets) {
                if (!target.projectPath) continue;
                const hit = catalog.find((item) => sameStewardPath(item.project_path, target.projectPath));
                if (hit && catalogTaskLooksFinished(hit)) holdStewardFinishUntilLive(target.projectPath);
            }
            noteResumedTasks(targets);
            for (const target of targets) {
                // A schedule row continues by resuming its scheduler entry;
                // the row goes back to 待处理 (waiting to fire), not 进行中.
                if (target.scheduleId && !target.projectPath) {
                    try {
                        await ResumeScheduledTask(target.scheduleId);
                        for (const row of getStewardTasks()) {
                            if (row.scheduleId === target.scheduleId) {
                                applyStewardTaskStatus(row.id, "待处理");
                                break;
                            }
                        }
                    } catch {
                        // The row stays 已暂停 — the schedule really did not resume.
                        appendBubaoChatMessage("assistant", localizeText(
                            lang,
                            `The schedule for "${target.name}" did not resume. Try again shortly.`,
                            `「${target.name}」的排期没能恢复，稍后再试一次。`,
                            `「${target.name}」的排期沒能恢復，稍後再試一次。`,
                        ));
                    }
                    continue;
                }
                // 若任务正停在步骤边界暂停门上，优先用 BubaoResumeTask 原地恢复同一 run_id；
                // 未处于暂停门时再走 BubaoSendTaskCommand 发起续跑轮次。
                let resumedInPlace = false;
                const resumeFn = optionalBubaoAppBinding<(p: string) => Promise<{ outcome?: string }>>("BubaoResumeTask");
                if (resumeFn) {
                    try {
                        const r = await resumeFn(target.projectPath);
                        if (r && r.outcome === "resumed") {
                            resumedInPlace = true;
                        }
                    } catch {
                        // 非步骤边界暂停：走下方普通续跑命令。
                    }
                }
                if (resumedInPlace) continue;
                try {
                    await BubaoSendTaskCommand(target.projectPath, plan.goal);
                } catch {
                    // The message did not land, so the row must not keep claiming 进行中.
                    // 需要处理 is the truthful word, and the board says so directly.
                    for (const row of getStewardTasks()) {
                        if (sameStewardPath(row.projectPath, target.projectPath)) {
                            applyStewardTaskStatus(row.id, "需要处理");
                            break;
                        }
                    }
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        `"${target.name}" did not pick the message up, so I marked it needs attention.`,
                        `「${target.name}」没能接上，我把它标成需要处理。`,
                        `「${target.name}」沒能接上，我把它標成需要處理。`,
                    ));
                }
            }
            return;
        }
        if (result.effects.includes("command")) {
            const victim = latestStewardTaskWithPath();
            if (victim?.projectPath) {
                tagUserBubble(victim.projectPath, userBubbleId);
                // 任务正在运行中时，直接走分级插话（BubaoSteerTaskWithMode），
                // 避免 mcpSendCommand 硬拒并提示「没有送达」。
                const steerModeFn = optionalBubaoAppBinding<(p: string, t: string, k: string) => Promise<{ accepted?: boolean; note?: string }>>("BubaoSteerTaskWithMode");
                if (victim.status === "进行中" && steerModeFn) {
                    try {
                        const steered = await steerModeFn(victim.projectPath, plan.goal, "append");
                        if (steered?.accepted) {
                            appendBubaoChatMessage("assistant", steered.note || localizeText(
                                lang,
                                `Queued your instruction for "${victim.name}".`,
                                `已把补充要求排进「${victim.name}」，下一步生效。`,
                                `已把補充要求排進「${victim.name}」，下一步生效。`,
                            ));
                            return;
                        }
                    } catch {
                        // 退回下方普通命令路径。
                    }
                }
                try {
                    await BubaoSendTaskCommand(victim.projectPath, plan.goal);
                } catch {
                    // 若刚好在发送瞬间处于 running，再补一次插话兜底。
                    if (steerModeFn) {
                        try {
                            const steered = await steerModeFn(victim.projectPath, plan.goal, "append");
                            if (steered?.accepted) {
                                appendBubaoChatMessage("assistant", steered.note || localizeText(
                                    lang,
                                    `Queued your instruction for "${victim.name}".`,
                                    `已把补充要求排进「${victim.name}」，下一步生效。`,
                                    `已把補充要求排進「${victim.name}」，下一步生效。`,
                                ));
                                return;
                            }
                        } catch {
                            // 仍然失败：如实汇报。
                        }
                    }
                    // The row keeps its own status (no row was invented); say
                    // plainly that the command did not land.
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        "The command did not reach the task. Try again shortly.",
                        "这条命令没有送达到任务，稍后再试一次。",
                        "這條命令沒有送達到任務，稍後再試一次。",
                    ));
                }
            }
            return;
        }
        if (result.effects.includes("improve")) {
            const victim = latestStewardTaskWithPath();
            if (!victim?.projectPath) {
                appendBubaoChatMessage("assistant", localizeText(
                    lang,
                    "There is no task to improve yet.",
                    "还没有可以改进的任务。",
                    "還沒有可以改進的任務。",
                ));
                return;
            }
            try {
                // 布宝自己看结果、自己下改进命令：用户只管说"改进一下"。
                const outcome = await BubaoImproveTask(victim.projectPath);
                const summary = String(outcome?.summary || "").trim();
                if (outcome?.sent) {
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        summary
                            ? `I sent it a better command: ${summary}`
                            : "I sent it a better command. It will run again.",
                        summary
                            ? `我给它送了一条更好的命令：${summary}`
                            : "我给它送了一条更好的命令，它会再跑一遍。",
                        summary
                            ? `我給它送了一條更好的命令：${summary}`
                            : "我給它送了一條更好的命令，它會再跑一遍。",
                    ));
                    return;
                }
                if (outcome?.satisfied) {
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        "It already meets the requirement, so there is nothing to improve.",
                        "它已经满足要求了，没有要改的。",
                        "它已經滿足要求了，沒有要改的。",
                    ));
                    return;
                }
                const gap = String(outcome?.gap || summary || "").trim();
                appendBubaoChatMessage("assistant", localizeText(
                    lang,
                    gap ? `I could not improve it: ${gap}` : "I could not improve it.",
                    gap ? `我没能改进它：${gap}` : "我没能改进它。",
                    gap ? `我沒能改進它：${gap}` : "我沒能改進它。",
                ));
            } catch {
                appendBubaoChatMessage("assistant", localizeText(
                    lang,
                    "The improvement did not go through. Try again shortly.",
                    "改进没有送出去，稍后再试一次。",
                    "改進沒有送出去，稍後再試一次。",
                ));
            }
            return;
        }
        if (result.effects.includes("delete")) {
            // 批量/按关键词从历史任务记录匹配到的真实删除目标：
            // 1) 立即落一条实时文字进度气泡（不设 thinking: true，避免被盖成省略号）；
            // 2) 放入后台异步 2 路并发执行，finish() 立即返回并解锁输入框，让用户马上能发下一条指令。
            const batchTargets = plan.deleteTargets;
            if (batchTargets && batchTargets.length > 0) {
                const total = batchTargets.length;
                const kw = plan.deleteKeyword || "";
                const kwLabel = kw ? `和「${kw}」相关的` : "";
                const progressText = (done: number) => localizeText(
                    lang,
                    `Deleting ${done}/${total} task(s)${kw ? ` matching "${kw}"` : ""} in the background…`,
                    `正在后台删除 ${done}/${total} 件${kwLabel}任务…`,
                    `正在背景刪除 ${done}/${total} 件${kwLabel}任務…`,
                );
                const progressId = appendBubaoChatMessage("assistant", progressText(0));

                void (async () => {
                    let completed = 0;
                    let deleted = 0;
                    const failedNames: string[] = [];
                    const isSettledStatus = (s?: string) => {
                        const lower = String(s || "").trim().toLowerCase();
                        return s === "已完成" || s === "已取消" || s === "失败"
                            || lower === "completed" || lower === "cancelled" || lower === "failed" || lower === "done";
                    };

                    // 2 路并发：兼顾批量删除速度与 Windows 下 SQLite/记忆库锁竞争。
                    const concurrency = Math.min(2, total);
                    let cursor = 0;
                    const worker = async () => {
                        while (cursor < total) {
                            const idx = cursor++;
                            const target = batchTargets[idx];
                            try {
                                await deleteBubaoTask(target.projectPath, {
                                    skipStop: isSettledStatus(target.status),
                                });
                                deleted += 1;
                                for (const row of getStewardTasks()) {
                                    if (row.projectPath && sameStewardPath(row.projectPath, target.projectPath)) {
                                        removeStewardTask(row.id);
                                    }
                                }
                            } catch {
                                failedNames.push(target.name);
                            } finally {
                                completed += 1;
                                updateBubaoChatMessage(progressId, progressText(completed));
                            }
                        }
                    };
                    await Promise.all(Array.from({ length: concurrency }, () => worker()));

                    const summary = failedNames.length === 0
                        ? localizeText(
                            lang,
                            `Deleted ${deleted} task(s)${kw ? ` matching "${kw}"` : ""}.`,
                            `已删除 ${deleted} 件${kwLabel}任务。`,
                            `已刪除 ${deleted} 件${kwLabel}任務。`,
                        )
                        : localizeText(
                            lang,
                            `Deleted ${deleted} task(s); failed to delete ${failedNames.length}: ${failedNames.join(", ")}.`,
                            `已删除 ${deleted} 件任务，有 ${failedNames.length} 件没删掉：${failedNames.join("、")}。`,
                            `已刪除 ${deleted} 件任務，有 ${failedNames.length} 件沒刪掉：${failedNames.join("、")}。`,
                        );
                    updateBubaoChatMessage(progressId, summary);
                })();
                return;
            }
            // 删除目标在计划里就定好了：答复、确认框和真删的是同一件 ——
            // 不在这里「找最新的一件」（那会删掉另一件）。
            const victim = result.task;
            if (victim?.projectPath) {
                try {
                    await BubaoStopTask(victim.projectPath);
                } catch {
                    // The board still records the cancellation.
                }
                applyStewardTaskStatus(victim.id, "已取消");
            }
            return;
        }
        const task = result.task;
        if (!task) return;
        const createsTask = result.effects.some((effect) => (
            effect === "create_task"
            || effect === "config"
            || effect === "manage_local"
            || effect === "manage_cloud"
            || effect === "manage_mbot"
        ));
        if (createsTask) {
            try {
                const prompt = stewardCreatePrompt(plan.goal, files, lang);
                const attachments = files
                    .map((file) => (file.path || "").trim())
                    .filter((path) => path !== "");
                if (plan.place === "mbot") {
                    const outcome = await BubaoRunMBotTask({
                        bot_id: plan.mbotId || "",
                        bot_name: plan.mbotName || "",
                        create: plan.mbotAction === "create",
                        name: plan.mbotName || plan.name,
                        description: plan.goal,
                        text: prompt,
                        attachments,
                    });
                    const botName = String(outcome?.bot_name || plan.mbotName || "MBot");
                    attachStewardMBotRun(
                        task.id,
                        String(outcome?.bot_id || plan.mbotId || ""),
                        botName,
                        String(outcome?.request_id || ""),
                    );
                    logBubaoWorkbench("dispatch", {
                        place: "mbot",
                        create: plan.mbotAction === "create",
                        has_warning: String(outcome?.warning || "").trim() !== "",
                    });
                    const warning = String(outcome?.warning || "").trim();
                    if (warning) {
                        appendBubaoChatMessage("assistant", localizeText(
                            lang,
                            `It is with the MBot, but some attachments did not upload: ${clipUiText(warning, 300)}`,
                            `已经交给 MBot 了，但有附件没有送过去：${clipUiText(warning, 300)}`,
                            `已經交給 MBot 了，但有附件沒有送過去：${clipUiText(warning, 300)}`,
                        ));
                    } else if (plan.mbotAction === "create" || plan.needsConfirm) {
                        appendBubaoChatMessage("assistant", stewardStartedSentence({ ...plan, mbotName: botName }));
                    }
                    return;
                }
                const view = await createTaskForPlan(plan, plan.name, prompt, attachments);
                const path = String(view?.project_path || "");
                if (path) {
                    attachStewardProjectPath(task.id, path);
                    // 这条用户话属于这件活：分道靠它。
                    tagUserBubble(path, userBubbleId);
                }
                // 板面要显示这件活真的跑在哪个模型上。挑的那个没赶上时也得
                // 说清 —— 不许让「回落」看起来像「照办了」。
                attachStewardTaskModel(
                    task.id,
                    String(view?.provider || ""),
                    String(view?.model || ""),
                    String(view?.provider_requested || ""),
                    String(view?.model_requested || ""),
                    view?.model_fell_back === true,
                    String(view?.model_fell_back_reason || ""),
                );
                // 板面显示任务派发时的授权档位快照（P0-3 3B）：远端任务标
                // 「由远端决定」，不显示本机根本无法生效的档位。
                attachStewardTaskPermission(task.id, view?.permission);
                const queued = String(view?.status || "").trim().toLowerCase() === "queued";
                if (queued) {
                    applyStewardTaskStatus(task.id, "排队中");
                } else if (view?.failed) {
                    applyStewardTaskStatus(task.id, "需要处理");
                } else if (catalogTaskLooksFinished({ status: String(view?.status || "") })) {
                    applyStewardTaskStatus(task.id, "已完成");
                }
                logBubaoWorkbench("dispatch", {
                    place: plan.place,
                    routed: plan.place !== "local" || plan.location !== "",
                    has_path: path !== "",
                    failed: view?.failed === true,
                    board_status: view?.failed ? "需要处理"
                        : queued ? "排队中"
                            : catalogTaskLooksFinished({ status: String(view?.status || "") }) ? "已完成" : "进行中",
                    has_warning: String(view?.warning || "").trim() !== "",
                });
                const warning = String(view?.warning || "").trim();
                if (warning) {
                    const failed = view?.failed === true;
                    appendBubaoChatMessage("assistant", failed
                        ? localizeText(
                            lang,
                            `The task was created but did not start: ${clipUiText(warning, 300)}`,
                            `任务建好了，但没有启动：${clipUiText(warning, 300)}`,
                            `任務建好了，但沒有啟動：${clipUiText(warning, 300)}`,
                        )
                        : localizeText(
                            lang,
                            `The task is up, but some attachments did not upload: ${clipUiText(warning, 300)}`,
                            `任务已经建好，但有附件没有送过去：${clipUiText(warning, 300)}`,
                            `任務已經建好，但有附件沒有送過去：${clipUiText(warning, 300)}`,
                        ));
                } else if (queued) {
                    const position = Number(view?.queue_position || 0);
                    const limit = Number(view?.queue_limit || 0);
                    const notice = String(view?.queue_notice || "重启后未开始的排队任务不保留").trim();
                    const positionText = position > 0
                        ? localizeText(
                            lang,
                            ` (position ${position}${limit > 0 ? `, up to ${limit} run at once` : ""})`,
                            `（排第 ${position} 位${limit > 0 ? `，同时最多跑 ${limit} 件` : ""}）`,
                            `（排第 ${position} 位${limit > 0 ? `，同時最多跑 ${limit} 件` : ""}）`,
                        )
                        : "";
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        `It is queued${positionText}. It will start by itself when the tasks ahead finish. ${notice}.`,
                        `已经排上队了${positionText}，前面的任务结束后会自动开始。${notice}。`,
                        `已經排上隊了${positionText}，前面的任務結束後會自動開始。${notice}。`,
                    ));
                } else if (plan.needsConfirm && plan.place !== "local" && !view?.failed) {
                    appendBubaoChatMessage("assistant", stewardStartedSentence(plan));
                }
            } catch (error) {
                // The row stays, but it is not running. A path-less 进行中 row
                // would be the next pause, and the real task would keep going.
                applyStewardTaskStatus(task.id, "需要处理");
                logBubaoWorkbench("dispatch", { place: plan.place, error: true }, "error");
                const detail = String(
                    (error as { message?: unknown } | null)?.message
                    || error
                    || "",
                ).trim();
                const shortDetail = Array.from(detail).slice(0, 200).join("");
                if (plan.place === "local" && plan.mode === "coding_dev" && detail.includes("项目目录")) {
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        "This one needs a project directory before it can start. Pick one in the top bar and tell me again.",
                        "这是编程任务，但还没有选项目目录 —— 先在顶栏选一个目录，再跟我说一次。",
                        "這是編程任務，但還沒有選項目目錄 —— 先在頂欄選一個目錄，再跟我說一次。",
                    ));
                } else if (shortDetail && plan.place !== "local") {
                    appendBubaoChatMessage("assistant", plan.place === "mbot"
                        ? localizeText(
                            lang,
                            `Could not hand it to the MBot: ${shortDetail}`,
                            `没能交给 MBot：${shortDetail}`,
                            `沒能交給 MBot：${shortDetail}`,
                        )
                        : localizeText(
                            lang,
                            `The task did not go out: ${shortDetail}`,
                            `任务没有发出去：${shortDetail}`,
                            `任務沒有發出去：${shortDetail}`,
                        ));
                } else {
                    appendBubaoChatMessage("assistant", localizeText(
                        lang,
                        plan.place === "mbot"
                            ? "That task did not reach the MBot. Try again shortly."
                            : "That task did not come up, so I marked it needs attention.",
                        plan.place === "mbot"
                            ? "这件事没能交给 MBot，稍后再试一次。"
                            : "这项任务没有建起来，所以我把它标成需要处理。",
                        plan.place === "mbot"
                            ? "這件事沒能交給 MBot，稍後再試一次。"
                            : "這項任務沒有建起來，所以我把它標成需要處理。",
                    ));
                }
            }
        }
        if (result.effects.includes("schedule") && ((plan.hour != null && plan.minute != null) || (plan.intervalMinutes ?? 0) > 0)) {
            // An interval task (每10分钟) repeats on a grid anchored at the
            // clock the scheduler defaults to midnight; a clock task keeps its
            // own time. Same arg shape as ArmDesktopBotSchedule: the interval
            // owns the cadence, the clock only anchors it.
            const interval = plan.intervalMinutes ?? 0;
            const hasClock = plan.hour != null && plan.minute != null;
            try {
                // -1 is the scheduler's every-day sentinel, same as the schedule panel.
                const id = await CreateScheduledTask(
                    plan.name,
                    // A daily digest runs its own wording: the operator's
                    // words say "every day", not what to summarize.
                    plan.scheduleAction || plan.goal,
                    hasClock ? (plan.hour as number) : 0,
                    hasClock ? (plan.minute as number) : 0,
                    -1,
                    -1,
                    interval,
                    "",
                    "",
                    "process",
                );
                if (id) {
                    attachStewardScheduleId(task.id, String(id));
                    // Manager.Add does not broadcast scheduled-tasks-changed;
                    // the schedule section must not wait for the next event.
                    void refreshBubaoSchedules();
                }
                else if (task.id) {
                    // No id with no error is not a schedule either; say so on
                    // the row instead of leaving a phantom 待处理 card.
                    applyStewardTaskStatus(task.id, "需要处理");
                }
            } catch {
                // The scheduler refused the slot. The row must not read as a
                // waiting schedule: 需要处理 is the truthful word, and the
                // schedule list will not list what does not exist.
                applyStewardTaskStatus(task.id, "需要处理");
            }
        }
        if (result.effects.includes("pause")) {
            if (task.scheduleId) {
                try {
                    await PauseScheduledTask(task.scheduleId);
                } catch {
                    // The board already shows 已暂停.
                }
            }
            // 优先使用步骤边界真暂停（保留同一 run_id 与上下文）；不支持时回落取消当前会话。
            let pausedGracefully = false;
            const pauseFn = optionalBubaoAppBinding<(p: string, r: string, t: number) => Promise<{ paused?: boolean }>>("BubaoPauseTask");
            if (task.projectPath && pauseFn) {
                try {
                    const st = await pauseFn(task.projectPath, "用户暂停", 0);
                    if (st && st.paused) {
                        pausedGracefully = true;
                    }
                } catch {
                    // 非本机/MBot可暂停任务：回落下方取消会话。
                }
            }
            if (!pausedGracefully) {
                const sessionKey = stewardSessionKey(task.projectPath);
                if (sessionKey) {
                    try {
                        await CancelAIAssistantSessionForSession(sessionKey);
                    } catch {
                        // The board already shows 已暂停.
                    }
                }
            }
        }
    }

    function enqueueSend(entry: {
        text: string;
        files: StewardFile[];
        voice: boolean;
        opts?: { kind?: StewardKind; workingDir?: string; local?: boolean; onStart?: () => void };
        mentions?: BubaoMentionSelection[];
    }) {
        queuedSendsRef.current.push(entry);
        setQueuedCount(queuedSendsRef.current.length);
    }

    function drainQueuedSends() {
        if (busyRef.current || pendingRef.current) return;
        const next = queuedSendsRef.current.shift();
        if (!next) {
            setQueuedCount(0);
            return;
        }
        setQueuedCount(queuedSendsRef.current.length);
        queueMicrotask(() => {
            if (busyRef.current || pendingRef.current) {
                queuedSendsRef.current.unshift(next);
                setQueuedCount(queuedSendsRef.current.length);
                return;
            }
            void sendText(next.text, next.voice, next.opts, next.files, next.mentions);
        });
    }

    function markIdle() {
        busyRef.current = false;
        workingRef.current = false;
        setWorking(false);
        void SetBubaoPetWorking(false);
        drainQueuedSends();
    }

    /** Board-side drop of a never-started row: its scheduler entry (a
     * 待处理 row already registered with the scheduler) goes with it. */
    async function dropBoardRow(task: StewardTask) {
        if (task.scheduleId) {
            try {
                await DeleteScheduledTask(task.scheduleId);
            } catch {
                // The entry stays listed in the scheduler; the row still leaves.
            }
        }
        removeStewardTask(task.id);
    }

    /** 最近的聊天文本（从新到旧）：指代问句靠它找「刚才那件事」。 */
    function bubaoRecentChatTexts(): string[] {
        return getBubaoChatMessages()
            .slice(-BUBBAO_CONTEXT_TEXTS)
            .reverse()
            .map((message) => message.text || '');
    }

    /** 状态问句：去查一次任务的真实状态，按查回来的结果回答。
     *
     * 板面只说得出「在不在」，视图才说得出「做到哪一步了」。回答里带的是
     * 任务自己那一段话（跑着的任务带它最后一段输出，跑完的带结果），不是
     * 一句模板。查不到就留着宿主那句：没有事实就不装懂。 */
    async function refreshStatusReply(replyId: number, text: string) {
        let target: StewardStatusResolution | null = null;
        // 视图读不出东西时，板面知道的答案：指代问到的那一行，板面说得出
        // 「在不在」。没有它，这条气泡会空着 —— 用户问了，得有句话回。
        let fallback = '';
        try {
            if (isStewardDeicticStatusAsk(text)) {
                // 「这个事呢？」：上下文指代得到就查那件事，指代不到就追问
                // 用户 —— 自己猜一件就是把用户的问题答歪了。
                const referent = resolveStewardContextTarget(bubaoRecentChatTexts());
                if (!referent) {
                    logBubaoWorkbench("status-view", { tier: "deictic", clarified: true });
                    updateBubaoChatMessage(replyId, stewardClarifyTargetReply(lang), { composing: false, thinking: false });
                    return;
                }
                target = referent.resolution;
                fallback = stewardStatusSentence(referent.row, lang);
                if (!target.projectPath) {
                    // 这一行还没有目录（还没建出来、排期的那种）：板面只说得出
                    // 「在不在」，就把板面知道的答了 —— 不能留一句「我看看它」
                    // 一直挂在屏幕上。
                    updateBubaoChatMessage(replyId, fallback, { composing: false, thinking: false });
                    return;
                }
            } else {
                target = resolveStewardStatusTarget(text);
            }
            if (!target.projectPath) {
                updateBubaoChatMessage(replyId, "", { composing: false, thinking: false });
                return;
            }
            const view = await BubaoTaskProgress({ project_path: target.projectPath, detail: "summary" });
            const reply = stewardProgressReplyFromView(view, target.label || target.name, lang, text);
            logBubaoWorkbench("status-view", {
                tier: target.tier,
                state: String(view?.status || ""),
                has_text: !!String(view?.text || "").trim(),
                answered: !!reply,
            });
            // 查回来的状态比板面新：板面跟着翻，用户在右侧看到的也是真的。
            const boardStatus = stewardBoardStatusForState(String(view?.status || ""));
            if (boardStatus) {
                for (const row of getStewardTasks()) {
                    if (!sameStewardPath(row.projectPath, target.projectPath)) continue;
                    applyStewardTaskStatus(row.id, boardStatus);
                }
            }
            updateBubaoChatMessage(replyId, reply || fallback, { composing: false, thinking: false });
        } catch {
            // target 声明在 try 外面：catch 里读它不会抛 ReferenceError
            // （那会把整段 async 变成一个 unhandled rejection）。
            logBubaoWorkbench("status-view", { tier: target?.tier ?? "", error: true }, "warn");
            updateBubaoChatMessage(replyId, fallback, { composing: false, thinking: false });
        }
    }

    /** 让模型先判一次这句话问的是板面的哪一面、哪一类事。
     *
     * 模型只出意图，不出数字：件数永远是本机任务清单数出来的。模型没回、
     * 回了废稿、或者压根没配模型：宿主自己的判断照用 —— 板面永远答得出来。 */
    async function readBoardIntent(
        text: string,
        rows: readonly string[] = [],
        rowMeta?: ReadonlyArray<{ name: string; project_path?: string; status?: string; created_at?: string; last_activity?: string; pinned?: boolean }>,
    ): Promise<StewardBoardIntent | null> {
        const analyze = BubaoAnalyzeBoardIntent as unknown as ((req: unknown) => Promise<StewardBoardIntent | null | undefined>) | undefined;
        if (typeof analyze !== "function") return null;
        try {
            const payload: Record<string, unknown> = { text, lang: lang || "", rows: [...rows] };
            if (rowMeta && rowMeta.length > 0) {
                payload.row_meta = [...rowMeta];
            }
            const intent = await analyze(payload);
            if (!intent || !intent.used) return null;
            return intent;
        } catch {
            return null;
        }
    }

    /** 管理类问句：布宝自己数板面。
     *
     * 数字是事实，不进改写模型。清单是现读的 —— 布宝刚派出去的那一件也
     * 算数，不会因为前端那份快照还没刷新就答 0。读不到就说实话，不报
     * 一个假数。
     *
     * 模型先判一次意图（「跟天气有关的事」本地词表剥不出来），任务清单
     * 同时读：两个都不慢，等完就有答案。模型只许收窄，不许放宽。 */
    async function refreshCensusReply(replyId: number, text: string) {
        // 件数问句带话题：「有几个开发任务？」问的是开发那一类，不是板面整体。
        const ask = stewardCensusAsk(text);
        try {
            // 清单先读：模型要**看着清单**挑出哪几件属于用户问的那一类 ——
            // 只把问题给模型，它只能回一个词（「编程」），而词认不出
            // 「开发一个贪吃蛇游戏，c++」。读清单是本机的活，不等模型。
            const entries = await bubaoTaskEntriesFromBackend(livePaths, catalog);
            const catalogByTitle = new Map<string, BubaoCatalogTask>();
            for (const item of catalog) {
                const t = (item.name || "").trim();
                if (t && !catalogByTitle.has(t)) catalogByTitle.set(t, item);
            }
            const censusRowMeta = entries.slice(0, 120).map((entry) => {
                const hit = catalogByTitle.get((entry.title || "").trim());
                return {
                    name: entry.title,
                    project_path: hit?.project_path || undefined,
                    status: hit ? ((hit.status || "").trim() || bubaoCatalogStatus(hit, livePaths ?? LIVE_PATHS_EMPTY)) : undefined,
                    created_at: hit?.created_at || undefined,
                    last_activity: hit?.last_activity || undefined,
                    pinned: hit?.pinned || undefined,
                };
            });
            const intent = await readBoardIntent(text, entries.map((entry) => entry.title), censusRowMeta);
            const merged = stewardCensusAskWithIntent(ask, intent);
            const modelTopic = (intent && intent.topic) || '';
            // 模型挑的那几件（板上真的有的行）。
            const modelRows = intent && intent.used ? (intent.matched || []) : [];
            const hostTopic = stewardEffectiveHostTopic(ask, merged, intent);
            // 话题取模型的还是宿主的：看它认不认得出活（bubaoCensusTopic）。
            const topic = bubaoCensusTopic(entries, modelTopic, hostTopic, modelRows);
            // 行集：模型挑的那几件补进来，宿主按字面认到的那几件照旧算数 ——
            // 模型只许加，不许减（它漏看的那几件不能因此少算）。
            const literal = bubaoCensusMatches(entries, topic);
            // 宿主自己那一类（用户自己那句话里的词）：模型读出的那一类跟它
            // 是同一类时，它认出的那几件也照旧算数（模型不能把同一类的事说
            // 少了）。空话题没有「那一类」—— 空话题在计数那边认领得到全部行。
            const hostLiteral = hostTopic ? bubaoCensusMatches(entries, hostTopic) : [];
            const rows = bubaoPickRows(literal, hostLiteral, modelRows, !!modelTopic && topic === modelTopic);
            const census = bubaoCensusCount(entries, topic, rows);
            const reply = stewardCensusReply(census, merged.question, lang, topic, merged.negated);
            logBubaoWorkbench("census", {
                asked: merged.question,
                topic,
                negated: merged.negated,
                model_topic: (intent && intent.topic) || "",
                running: census.running,
                total: census.total,
            });
            updateBubaoChatMessage(replyId, reply, { composing: false, thinking: false });
        } catch {
            logBubaoWorkbench("census", { asked: ask.question, topic: ask.topic, negated: ask.negated, error: true }, "warn");
            updateBubaoChatMessage(replyId, stewardCensusUnavailableReply(lang), { composing: false, thinking: false });
        }
    }

    /**
     * 清单问句：去翻一遍任务记录，把对得上的名字念出来。
     *
     * 记录是现读的 —— 布宝刚派出去的那一件已经在清单里了。清单是事实，
     * 不进改写模型：模型只会把这些名字说丢。读不到就说实话，不编一份
     * 假清单出来。 */
    /** 板面上还没了结的那几件：待办（待处理/需要处理）+ 排期。
     *
     * 口径就是用户挑的那一条：念板面上已有的待办/排期那几件。 */
    function stewardPendingItems(): StewardPendingItem[] {
        const schedules = getBubaoSchedules();
        const scheduleNames = new Set(
            schedules.map((row) => (row.name || '').trim().toLowerCase()).filter((name) => !!name),
        );
        const items: StewardPendingItem[] = [];
        const seen = new Set<string>();
        for (const row of getStewardTasks()) {
            const status = (row.status || '').trim();
            if (status !== '待处理' && status !== '需要处理') continue;
            const name = (row.name || row.goal || '').trim();
            if (!name) continue;
            const key = name.toLowerCase();
            // 排期那几件由排期清单说 —— 同一件事不说两遍。
            if (seen.has(key) || scheduleNames.has(key)) continue;
            seen.add(key);
            items.push({ name, status });
        }
        for (const row of schedules) {
            const name = (row.name || '').trim();
            if (!name) continue;
            const key = name.toLowerCase();
            if (seen.has(key)) continue;
            seen.add(key);
            items.push({ name, status: '排期', when: bubaoScheduleWhen(row, lang) });
        }
        return items;
    }
    async function refreshListReply(replyId: number, text: string) {
        // 「跟我说要安排的事」：板面上已有的待办/排期那几件。这一族不问模型
        // —— 模型只判意图（「要安排的事」是问板面），判不出板面上有哪几件。
        const ask = stewardListAsk(text);
        if (ask.pending) {
            const items = stewardPendingItems();
            logBubaoWorkbench("task-list", { pending: true, total: items.length });
            updateBubaoChatMessage(replyId, stewardPendingListReply(items, lang), { composing: false, thinking: false });
            return;
        }
        try {
            // 清单先读：模型要看着清单挑出哪几件属于用户问的那一类（跟件数
            // 问句同一套口径）。读清单是本机的活，不等模型。
            const records = await bubaoTaskRecordsFromBackend(livePaths, catalog);
            const catalogByPath = new Map<string, BubaoCatalogTask>();
            for (const item of catalog) {
                const p = (item.project_path || "").trim();
                if (p && !catalogByPath.has(p)) catalogByPath.set(p, item);
            }
            const rowMeta = records.slice(0, 120).map((record) => {
                const hit = record.projectPath ? catalogByPath.get(record.projectPath) : undefined;
                return {
                    name: record.name,
                    project_path: record.projectPath || undefined,
                    status: record.status || undefined,
                    created_at: hit?.created_at || undefined,
                    last_activity: hit?.last_activity || (record.recency ? new Date(record.recency).toISOString() : undefined),
                    pinned: hit?.pinned || undefined,
                };
            });
            const intent = await readBoardIntent(text, records.map((record) => record.name), rowMeta);
            const merged = stewardCensusAskWithIntent(ask, intent);
            const modelTopic = (intent && intent.topic) || '';
            const modelRows = intent && intent.used ? (intent.matched || []) : [];
            const hostTopic = stewardEffectiveHostTopic(ask, merged, intent);
            // 话题取模型的还是宿主的：看它认不认得出清单里的哪几行。
            const topic = bubaoListTopic(records, modelTopic, hostTopic, modelRows);
            // 行集：模型挑的那几件补进来，宿主按字面认到的那几件照旧算数 ——
            // 模型只许加，不许减（它漏看的那几件不能因此少算）。
            const literal = bubaoListMatches(records, topic).map((record) => record.name);
            // 宿主自己那一类：模型读出的那一类跟它是同一类时，它认出的那几件
            // 也照旧算数（空话题没有「那一类」）。
            const hostLiteral = hostTopic ? bubaoListMatches(records, hostTopic).map((record) => record.name) : [];
            const rows = bubaoPickRows(literal, hostLiteral, modelRows, !!modelTopic && topic === modelTopic);
            const matches = bubaoListMatches(records, topic, rows);
            const facetCensus = merged.question !== 'total' ? bubaoRecordsCensus(matches) : null;
            const reply = facetCensus
                ? stewardCensusReply(facetCensus, merged.question, lang, topic, merged.negated)
                : stewardTaskListReply(matches, topic, lang);
            const matchedCount = facetCensus && merged.question !== 'total'
                ? (merged.negated
                    ? Math.max(0, facetCensus.total - facetCensus[merged.question])
                    : facetCensus[merged.question])
                : matches.length;
            logBubaoWorkbench("task-list", {
                asked: merged.question,
                negated: merged.negated,
                topic,
                model_topic: (intent && intent.topic) || "",
                total: records.length,
                matched: matchedCount,
            });
            updateBubaoChatMessage(replyId, reply, { composing: false, thinking: false });
        } catch {
            logBubaoWorkbench("task-list", { asked: ask.question, topic: ask.topic, negated: ask.negated, error: true }, "warn");
            updateBubaoChatMessage(replyId, stewardListUnavailableReply(lang), { composing: false, thinking: false });
        }
    }

    /** 模型的话迟到时，语音先说宿主那句：嘴不能一直等着。 */
    function armVoiceDeadline(replyId: number, hostText: string) {
        const timer = setTimeout(() => {
            voiceDeadlinesRef.current.delete(replyId);
            if (spokenIdsRef.current.has(replyId)) return;
            spokenIdsRef.current.add(replyId);
            if (!voiceOnRef.current) return;
            speakBubaoMessage(hostText);
        }, BUBBAO_VOICE_DEADLINE_MS);
        voiceDeadlinesRef.current.set(replyId, timer);
    }

    function clearVoiceDeadline(replyId: number) {
        const timer = voiceDeadlinesRef.current.get(replyId);
        if (timer === undefined) return;
        clearTimeout(timer);
        voiceDeadlinesRef.current.delete(replyId);
    }

    /** 让布宝用自己的模型把这句话说成人话。
     *
     * 模型只改措辞：事实清单是宿主算好的，模型回的话必须原样带着这些
     * 事实，否则这一轮丢掉模型的话，保留宿主自己那句。模型没回、回了
     * 废稿、或者超时，气泡都留在宿主那句上。 */
    async function composeReply(replyId: number, plan: StewardPlan, text: string) {
        const facts = plan.facts;
        if (!facts) {
            clearVoiceDeadline(replyId);
            updateBubaoChatMessage(replyId, "", { composing: false });
            return;
        }
        try {
            const result = await BubaoComposeReply({
                user_text: text,
                lang: lang || "",
                intent: facts.intent,
                task_name: facts.task_name,
                goal: facts.goal,
                files: facts.files,
                schedule: facts.schedule,
                resume: facts.resume,
                place: plan.place,
                target: plan.place === "local" ? "" : stewardTargetName(plan, lang),
                required: facts.required,
                confirm: facts.confirm,
                // P1-3：协调者提示词的上下文 = 摘要（较早记录）+ 最近原文。
                // 摘要只承担会话记忆；任务进度/清单仍以宿主现查为准。
                digest: bubaoChatDigestForPrompt(),
                recent_chat: bubaoRecentChatTexts(),
            });
            const reply = String(result?.reply || "").trim();
            // 模型没回话时气泡停在宿主那句上 —— 这正是「套话」留在屏幕上的
            // 时刻，日志要能把它和「改写成功」区分开。
            logBubaoWorkbench("compose", {
                intent: facts.intent,
                ok: reply !== "",
                reply_len: reply.length,
            }, reply !== "" ? "info" : "warn");
            clearVoiceDeadline(replyId);
            updateBubaoChatMessage(replyId, reply, { composing: false });
        } catch {
            logBubaoWorkbench("compose", { intent: facts.intent, ok: false, error: true }, "error");
            clearVoiceDeadline(replyId);
            updateBubaoChatMessage(replyId, "", { composing: false });
        }
    }

    // `@` 任务选择器：合并 catalog 与工作台任务，按输入文字实时过滤。
    const mentionCandidates = useMemo(
        () => buildBubaoMentionCandidates(catalog, stewardTasks, livePaths ?? LIVE_PATHS_EMPTY),
        [catalog, stewardTasks, livePaths],
    );
    const activeMention = useMemo(
        () => (pending ? null : findActiveMentionQuery(draft, mentionCaret)),
        [draft, mentionCaret, pending],
    );
    const filteredMentionCandidates = useMemo(
        () => (activeMention ? filterBubaoMentionCandidates(mentionCandidates, activeMention.query) : []),
        [activeMention, mentionCandidates],
    );
    const mentionOpen = activeMention !== null && mentionDismissedStart !== activeMention.start;
    useEffect(() => {
        mentionMenuOpenRef.current = mentionOpen;
    }, [mentionOpen]);
    useEffect(() => {
        setMentionActiveIndex(0);
    }, [activeMention?.start, activeMention?.query]);
    useEffect(() => {
        if (activeMention === null && mentionDismissedStart !== null) {
            setMentionDismissedStart(null);
        }
    }, [activeMention, mentionDismissedStart]);

    useLayoutEffect(() => {
        const target = pendingMentionCaretRef.current;
        if (target === null) return;
        pendingMentionCaretRef.current = null;
        const input = draftRef.current;
        if (input) {
            input.focus();
            input.setSelectionRange?.(target, target);
        }
    }, [draft]);

    const selectMentionCandidate = useCallback((candidate: BubaoMentionCandidate) => {
        if (!activeMention) return;
        const { nextText, nextCaret, selection } = insertBubaoMention(draft, activeMention, candidate);
        const clipped = clipStewardDraft(nextText);
        const clampedCaret = Math.min(nextCaret, clipped.length);
        mentionSelectionsRef.current = [
            ...mentionSelectionsRef.current.filter(
                (item) => item.projectPath !== selection.projectPath && item.token !== selection.token,
            ),
            selection,
        ];
        pendingMentionCaretRef.current = clampedCaret;
        setDraft(clipped);
        setMentionCaret(clampedCaret);
        setMentionDismissedStart(null);
        setMentionActiveIndex(0);
        rememberHistoryEdit(clipped);
    }, [activeMention, draft, rememberHistoryEdit]);

    async function send() {
        if (pendingRef.current) return;
        const resolved = resolveSubmittedMentions(draft, mentionSelectionsRef.current, mentionCandidates);
        if (busyRef.current) {
            const text = draft;
            const files = attached.slice();
            if (!text.trim() && files.length === 0) return;
            enqueueSend({ text, files, voice: false, mentions: resolved.mentions });
            setDraft("");
            setAttached([]);
            mentionSelectionsRef.current = [];
            setMentionCaret(0);
            resetHistoryBrowsing();
            return;
        }
        await sendText(draft, false, undefined, undefined, resolved.mentions);
    }

    /**
     * 处理带 `@任务` 的回合：
     * - 仅点名任务（未附带具体指令）：实时查看任务状态/进度，并提示用户若需其他操作请明说；
     * - 点名任务 + 具体指令：锁定目标任务交给布宝运维执行循环（支持继续、发命令、插话、暂停、停止、重试、改进、改名、改配置、删除等一切任务操作）；
     *   运维循环不可用时安全回落直接指令/插话，绝不误建新任务。
     */
    async function handleMentionedTasksTurn(
        text: string,
        mentions: readonly BubaoMentionSelection[],
        commandText: string,
        files: StewardFile[],
        voice: boolean,
        preset: boolean,
        fromQueue: boolean,
    ) {
        busyRef.current = true;
        const turn = ++turnSeqRef.current;
        if (text.trim()) {
            lastUserBubbleRef.current = appendBubaoChatMessage("user", text);
        }
        rememberBubaoInputEntry(text, files);
        const replyId = appendBubaoChatMessage("assistant", "", undefined, { composing: true, thinking: true });
        if (!voice && !preset && !fromQueue) {
            setDraft("");
            setAttached([]);
            mentionSelectionsRef.current = [];
            setMentionCaret(0);
            resetHistoryBrowsing();
        }
        forceFollowRef.current = true;
        void SetBubaoPetWorking(true);
        workingRef.current = true;
        setWorking(true);

        // 1. 只输入 @任务名，未附带操作指令：并发查看任务状态并提示用户如需其他操作请明说。
        if (!commandText) {
            const lines = await Promise.all(mentions.map(async (target) => {
                let line = "";
                try {
                    const view = await BubaoTaskProgress({ project_path: target.projectPath, detail: "summary" });
                    if (turn === turnSeqRef.current) {
                        const progressReply = stewardProgressReplyFromView(view, target.name, lang, "");
                        const boardStatus = stewardBoardStatusForState(String(view?.status || ""));
                        if (boardStatus) {
                            for (const row of getStewardTasks()) {
                                if (!sameStewardPath(row.projectPath, target.projectPath)) continue;
                                applyStewardTaskStatus(row.id, boardStatus);
                            }
                        }
                        line = (progressReply || "").trim();
                    }
                } catch {
                    // 视图读取失败时回退到已知状态。
                }
                if (!line) {
                    const statusLabel = target.status
                        ? bubaoStatusLabel(target.status, lang)
                        : localizeText(lang, "Unknown", "状态未知", "狀態未知");
                    line = localizeText(
                        lang,
                        `"${target.name}" is currently ${statusLabel}.`,
                        `「${target.name}」当前状态：${statusLabel}。`,
                        `「${target.name}」目前狀態：${statusLabel}。`,
                    );
                }
                return mentions.length > 1 ? `- ${line}` : line;
            }));
            if (turn !== turnSeqRef.current) return;
            const promptHint = localizeText(
                lang,
                "If you need other operations on this task (such as continue, send a command, pause, stop, retry, rename, or delete), please state it explicitly.",
                "如需对任务执行其他操作（如继续、发命令、暂停、停止、重试、改名或删除等），请明说具体操作。",
                "如需對任務執行其他操作（如繼續、發指令、暫停、停止、重試、改名或刪除等），請明說具體操作。",
            );
            updateBubaoChatMessage(replyId, `${lines.join("\n")}\n\n${promptHint}`, { composing: false, thinking: false });
            markIdle();
            return;
        }

        // 2. 附带操作指令：把精确的 project_path 传给运维循环，覆盖全部任务操作。
        const mentionedPayload: BubaoOpsMentionedTask[] = mentions.map((m) => ({
            id: m.projectPath,
            name: m.name,
            project_path: m.projectPath,
            status: m.status,
            working_dir: m.workingDir,
        }));
        if (bubaoOpsBindingAvailable()) {
            const ops = await bubaoOpsTurn(text, lang ?? "", mentionedPayload);
            if (turn !== turnSeqRef.current) return;
            if (ops && ops.handled && ops.status !== "not_handled") {
                const opsReply = bubaoOpsDisplayReply(
                    ops,
                    localizeText(lang, "Done.", "已经处理好了。", "已經處理好了。"),
                );
                updateBubaoChatMessage(replyId, opsReply, { composing: false, thinking: false });
                if (ops.status === "needs_confirm" && ops.pending_token) {
                    const gatePlan: StewardPlan = {
                        kind: "config",
                        name: mentions[0]?.name || "",
                        goal: commandText,
                        needsConfirm: true,
                        reply: opsReply,
                        confirmQuestion: opsReply,
                        hostAuthored: false,
                        mode: "chat",
                        location: "local",
                        place: "local",
                        opsToken: ops.pending_token,
                    };
                    pendingRef.current = gatePlan;
                    pendingFilesRef.current = files;
                    setPending(gatePlan);
                    setEffects([]);
                    void refreshPendingActions(true);
                    return;
                }
                markIdle();
                return;
            }
        }

        // 3. 兜底（无可用运维模型或绑定缺失）：直接把指令发到指定任务，绝不误建新任务。
        const outcomes: string[] = [];
        for (const target of mentions) {
            try {
                const isRunning = target.status === "进行中" || stewardPathIsLive(target.projectPath, livePaths ?? LIVE_PATHS_EMPTY);
                if (isRunning) {
                    const steerModeFn = optionalBubaoAppBinding<(p: string, t: string, k: string) => Promise<{ accepted?: boolean; note?: string }>>("BubaoSteerTaskWithMode");
                    if (steerModeFn) {
                        const res = await steerModeFn(target.projectPath, commandText, "append");
                        outcomes.push(`「${target.name}」：${res?.note || "已发给正在运行的任务。"}`);
                    } else {
                        await BubaoSteerTask(target.projectPath, commandText);
                        outcomes.push(`「${target.name}」：已发给正在运行的任务。`);
                    }
                } else {
                    await BubaoSendTaskCommand(target.projectPath, commandText);
                    outcomes.push(`「${target.name}」：已发送指令，正在执行。`);
                }
            } catch (err) {
                const reason = err instanceof Error ? err.message : String(err || "操作失败");
                outcomes.push(`「${target.name}」：${reason}`);
            }
        }
        if (turn !== turnSeqRef.current) return;
        updateBubaoChatMessage(replyId, outcomes.join("\n"), { composing: false, thinking: false });
        markIdle();
    }

    /**
     * 发一句话。
     *
     * opts 说清这一轮已经知道的事：kind 是「这一轮是什么」（画像卡上的
     * 建议带着自己的交待，不该再被读成问句），workingDir 是活儿要落在
     * 哪个项目里，local 是「就跑在本机这个项目里，别再问放云端还是本机」。
     * onStart 在这一轮真的开出去的那一刻叫一次（被前面的门退回来就不叫），
     * 调用方用它把「已经接下」记在正确的时刻。输入框标着「给某件在跑的活
     * 补充」时，没点名种类的句子走补充、不开新任务，那一次也不叫 onStart。
     * 点名了种类的这一轮（画像卡上的建议）是卡自己的交待，不是输入框的
     * 下一句：不走补充，也不回答、不清掉「交给哪个 MBot / 哪台电脑」，
     * 也不带走、不擦掉输入框里的草稿和附件。
     */
    async function sendText(
        text: string,
        voice = false,
        opts?: { kind?: StewardKind; workingDir?: string; local?: boolean; onStart?: () => void },
        queuedFiles?: StewardFile[],
        explicitMentions?: BubaoMentionSelection[],
    ) {
        if (pendingRef.current) return;
        const fromQueue = queuedFiles !== undefined;
        const preset = !!opts?.kind;
        const resolvedMentions = (!voice && !preset)
            ? resolveSubmittedMentions(
                text,
                explicitMentions ?? mentionSelectionsRef.current,
                mentionCandidates,
            )
            : { mentions: [], commandText: "" };
        if (busyRef.current) {
            const files = queuedFiles ?? ((voice || preset) ? [] : attached.slice());
            if (!text.trim() && files.length === 0) return;
            enqueueSend({ text, files, voice, opts, mentions: resolvedMentions.mentions });
            if (!voice && !preset && !fromQueue) {
                setDraft("");
                setAttached([]);
                mentionSelectionsRef.current = [];
                setMentionCaret(0);
                resetHistoryBrowsing();
            }
            return;
        }
        // 点名了种类的这一轮是卡上自己的交待。它不拿去回答还开着的
        // 「交给哪个 MBot / 哪台电脑」，也不把那一问清掉。
        if (!preset && pendingRouteRef.current) {
            const pending = pendingRouteRef.current;
            try {
                if (await resolvePendingRoute(pending.plan, pending.files, text)) {
                    // The answer consumed the question. A stale copy would
                    // make the next message answer it all over again.
                    pendingRouteRef.current = null;
                    return;
                }
            } catch {
                // The choice did not land; the text becomes a new request.
            }
            if (!text.trim() && attached.length === 0) {
                // An empty send must not throw the question away.
                pendingRouteRef.current = pending;
                return;
            }
            pendingRouteRef.current = null;
        }
        // 语音轮、以及点名了种类的这一轮，只带自己那句话：输入框里的草稿
        // 和附件属于下一次打字发送（DesktopBotWorkspace.send(preset) 同款
        // 契约 —— preset 不清字段）。
        const files = queuedFiles ?? ((voice || preset) ? [] : attached.slice());
        if (!text.trim() && files.length === 0) return;
        // 补充条是输入框下一句的去处。调用方已经点名了这一轮是什么
        // （画像卡上的建议就是交待，要新建任务），那一句不进补充。
        // 记「已经接下」放在这道岔路之后：被补进去的句子没有开出新任务，
        // 不能先把目录记上。
        // 意图分析会把「顺便把海报也做出来」读成一句新活 —— 那正是
        // 2026-12-08「问句被当新活开出来」那类事故的同一形状。
        if (supplementTarget && !opts?.kind) {
            const target = supplementTarget;
            setSupplementTarget(null);
            if (!voice) {
                setDraft("");
                setAttached([]);
            }
            const bubbleId = appendBubaoChatMessage("user", text);
            if (target.projectPath) {
                updateBubaoChatMessage(bubbleId, "", { taskKey: bubaoTaskKeyForPath(target.projectPath) });
            }
            forceFollowRef.current = true;
            // 补充条也是一次真实输入：按现有路径实际产出的种类记一份 shadow 样本。
            recordBubaoIntakeShadow({
                text,
                prev: bubaoIntakeShadowPrevText(getBubaoChatMessages(), text),
                kind: "command",
                targetId: (target.id || "").trim(),
                tasks: bubaoIntakeShadowRunningTasks(getStewardTasks(), livePaths),
            });
            await sendTaskInstruction(target, text);
            resetHistoryBrowsing();
            return;
        }
        // 过了前面那几道门，这一轮真的要开出去了。
        opts?.onStart?.();
        // 用户通过 @ 明确指定了任务：直接走精准任务操作链路，绝不误判为新建任务。
        if (resolvedMentions.mentions.length > 0) {
            await handleMentionedTasksTurn(
                text,
                resolvedMentions.mentions,
                resolvedMentions.commandText,
                files,
                voice,
                preset,
                fromQueue,
            );
            return;
        }
        busyRef.current = true;
        const turn = ++turnSeqRef.current;
        // 一轮一份清单：这一轮里再读就是同一份，不必付第二次钱。
        taskListRef.current = null;
        const resumeTargets = resumeUtterance(text)
            ? unfinishedResumeTargets(getStewardTasks(), catalog, resumeLimit(text), livePaths ?? LIVE_PATHS_EMPTY)
            : [];
        const plan = planStewardTurn(text, files, resumeTargets, lang, opts?.kind);
        const submitTurnFn = optionalBubaoAppBinding<(req: {
            kind: string;
            text: string;
            lang?: string;
            force_chat?: boolean;
            history?: Array<{ role: string; text: string }>;
            delete_candidates?: Array<{
                id: string;
                name: string;
                status?: string;
                project_path?: string;
                created_at?: string;
                last_activity?: string;
                working_dir?: string;
                pinned?: boolean;
                has_output?: boolean;
                preview?: string;
                tags?: string[];
            }>;
            dispatch_rows?: Array<{ name?: string; project_path?: string; working_dir?: string; project?: string; status?: string; recency?: number }>;
        }) => Promise<{ accepted: boolean; turn_id?: string; phase?: string; reason?: string }>>("BubaoSubmitTurn");
        if (plan.kind === "delete" && catalog.length > 0) {
            const candidateList = catalog
                .map((item, idx) => ({
                    id: String(idx),
                    name: (item.name || "").trim() || (item.project_path || "").trim(),
                    status: (item.status || "").trim() || bubaoCatalogStatus(item, livePaths ?? LIVE_PATHS_EMPTY),
                    projectPath: (item.project_path || "").trim(),
                    createdAt: item.created_at || "",
                    lastActivity: item.last_activity || "",
                    workingDir: item.working_dir || "",
                    pinned: Boolean(item.pinned),
                    hasOutput: typeof item.has_output === "boolean" ? item.has_output : undefined,
                    preview: item.preview || "",
                    tags: Array.isArray(item.tags) ? item.tags : undefined,
                }))
                .filter((item) => item.projectPath !== "")
                .slice(0, 200);
            const wireCandidates = candidateList.map((c) => ({
                id: c.id,
                name: c.name,
                status: c.status,
                project_path: c.projectPath,
                ...(c.createdAt ? { created_at: c.createdAt } : {}),
                ...(c.lastActivity ? { last_activity: c.lastActivity } : {}),
                ...(c.workingDir ? { working_dir: c.workingDir } : {}),
                ...(c.pinned ? { pinned: true } : {}),
                ...(c.hasOutput !== undefined ? { has_output: c.hasOutput } : {}),
                ...(c.preview ? { preview: c.preview } : {}),
                ...(c.tags && c.tags.length > 0 ? { tags: c.tags } : {}),
            }));
            if (candidateList.length > 0 && submitTurnFn) {
                if (text.trim()) {
                    lastUserBubbleRef.current = appendBubaoChatMessage("user", text);
                }
                rememberBubaoInputEntry(text, files);
                const replyId = appendBubaoChatMessage("assistant", "", undefined, { composing: true, thinking: true });
                if (!voice && !preset && !fromQueue) {
                    setDraft("");
                    setAttached([]);
                    resetHistoryBrowsing();
                }
                try {
                    const ack = await submitTurnFn({
                        kind: "delete_targets",
                        text,
                        lang: lang || "",
                        delete_candidates: wireCandidates,
                    });
                    if (ack && ack.accepted && ack.turn_id) {
                        registerActiveTurn(ack.turn_id, {
                            kind: "delete_targets",
                            replyId,
                            text,
                            plan,
                            files,
                            deleteCandidates: candidateList,
                        });
                        return;
                    }
                } catch {
                    // 后台提交失败：回落本地匹配并更新气泡。
                }
                if (!plan.deleteTargetId) {
                    attachDeleteTargetsToPlan(plan, catalog, lang);
                }
                updateBubaoChatMessage(replyId, plan.reply, { composing: false, thinking: false });
                if (plan.needsConfirm) {
                    pendingRef.current = plan;
                    pendingFilesRef.current = files;
                    setPending(plan);
                    setEffects([]);
                    return;
                }
                try {
                    await finish(plan, files);
                } finally {
                    markIdle();
                }
                return;
            }
            let resolvedByModel = false;
            try {
                const selectDeleteFn = optionalBubaoAppBinding<(req: {
                    text: string;
                    lang?: string;
                    candidates: typeof wireCandidates;
                }) => Promise<{ ids: string[]; summary?: string; note?: string; used: boolean }>>("BubaoSelectDeleteTargets");
                if (candidateList.length > 0 && selectDeleteFn) {
                    const sel = await selectDeleteFn({
                        text,
                        lang: lang || "",
                        candidates: wireCandidates,
                    });
                    if (sel && sel.used && Array.isArray(sel.ids)) {
                        const byId = new Map(candidateList.map((c) => [c.id, c]));
                        const targets = sel.ids
                            .map((id) => byId.get(id))
                            .filter((c): c is NonNullable<typeof c> => Boolean(c))
                            .map((c) => ({ projectPath: c.projectPath, name: c.name, status: c.status }));
                        // 若用户只是说「删掉这个」且板面已有明确 deleteTargetId，
                        // 模型未选出任何历史记录且无 summary/note 时保留原单件删除行为。
                        const keepBoardTarget = targets.length === 0
                            && !String(sel.summary || "").trim()
                            && !String(sel.note || "").trim()
                            && Boolean(plan.deleteTargetId);
                        if (!keepBoardTarget) {
                            applyModelDeleteTargetsToPlan(plan, targets, sel.summary, lang, sel.note);
                            resolvedByModel = true;
                        }
                    }
                }
            } catch {
                // 模型不可用或离线预览：回落下方本地兜底。
            }
            if (!resolvedByModel && !plan.deleteTargetId) {
                attachDeleteTargetsToPlan(plan, catalog, lang);
            }
        }
        // Shadow-only intake observation: snapshot what the person saw before
        // this turn changes anything. The steward plan kind is the outcome
        // this path produces; the head runs in the backend and never alters
        // the plan or reply.
        const intakeShadowPrev = bubaoIntakeShadowPrevText(getBubaoChatMessages(), text);
        const intakeShadowTasks = bubaoIntakeShadowRunningTasks(getStewardTasks(), livePaths);
        // 跨任务调度：不花钱的那道门（宿主）先过一遍 —— 这句话指着家里已有的
        // 那几件吗？指着才去问模型那是不是调度回合（问的是模型，不是词表）。
        // 这道门是同步的：宿主那句照旧先落屏，不因为多问一句就晚一步。
        // 只有「要开新活」那一种回合才轮到调度（dispatchGateRows 自己认）。
        const dispatchGate = opts?.kind ? [] : dispatchGateRows(text, plan.kind);
        if (opts?.workingDir) plan.workingDir = opts.workingDir;
        if (opts?.local) {
            // 建议已经点名了项目：活儿就跑在那个项目里，不再问一遍
            // 「要放云端还是本机」。
            plan.place = "local";
            plan.location = "";
        }
        const routeEligible = stewardRouteIsEligible(plan) && !opts?.local;
        logBubaoWorkbench("turn", {
            kind: plan.kind,
            place: plan.place,
            mode: plan.mode,
            needs_confirm: plan.needsConfirm,
            route_eligible: routeEligible,
            files: files.length,
            reply_len: plan.reply.length,
        });
        if (plan.kind === "status_query") {
            // 状态问句答得对不对，取决于它落在哪一层：板面（活）、任务
            // 列表（持久）、还是哪里都没有。这一行让答错层级在日志里可见。
            const status = resolveStewardStatus(text);
            logBubaoWorkbench("status", { tier: status.tier, name: status.name, board_status: status.status });
        }
        // 用户刚发了话，这一轮必须回到底部（即使之前上翻着读历史）。
        forceFollowRef.current = true;
        // 纯附件发送（文本为空）不落用户气泡：空的 <p> 在主面板和归档对话框
        // 里都只是一条空行；应答自己会点名附件（stewardFirstReply 的
        // attachmentOnly 分支），轮次不缺头部。召回列表本来也跳过空行。
        if (text.trim()) {
            // 这条用户话属于哪件活，要等活建好才知道（路径是建任务时给的）。
            // 先把 id 记下来，拿到路径再回填 —— 分道靠的是 taskKey。
            lastUserBubbleRef.current = appendBubaoChatMessage("user", text);
        }
        // 附件随行记进会话级召回历史（文字的召回源就是聊天行本身）。
        rememberBubaoInputEntry(text, files);
        // 宿主那句先落屏：模型只改措辞，不改事实。模型的话没回来之前，
        // 用户看到的已经是完整的一句。路由轮次等结果回来再交给改写模型。
        // 删除回合的宿主答复（找到 N 件 / 没有找到，什么也没删）属于安全事实，
        // 绝不交给 composeReply 润色模型改写，避免篡改成「正在删除」。
        const composableNow = !routeEligible && plan.kind !== "delete" && stewardReplyIsComposable(plan) && !!plan.facts;
        if (!composableNow && !plan.needsConfirm) {
            logBubaoWorkbench("compose-skip", { kind: plan.kind, has_facts: !!plan.facts });
        }
        // A route turn's first sentence has no target yet. Keep it composing
        // so voice readback cannot speak "this computer" before the route
        // model answers; the turn clears it with the final sentence.
        // 状态问句先不定稿：它要去查一次任务的真实状态再回答，
        // 查回来的那一句才是给用户看的那一句。
        const statusTurn = plan.kind === "status_query";
        // 管理类问句也先不定稿：它要去数一次板面，数回来的那一句才是给
        // 用户看的那一句。
        const censusTurn = plan.kind === "status_census";
        // 清单问句也一样先不定稿：它要翻一遍任务记录，翻回来的那一句才
        // 是答案。
        const listTurn = plan.kind === "status_list";
        // 闲聊回合（打招呼、寒暄、道谢、问布宝自己等）：直接由布宝在对话里回复，不建任务。
        const smallTalkTurn = plan.kind === "small_talk";
        const casualChatFn = optionalBubaoAppBinding<(req: {
            text: string;
            lang?: string;
            force_chat?: boolean;
            history?: Array<{ role: string; text: string }>;
        }) => Promise<{ handled: boolean; reply?: string; source?: string; reason?: string }>>("BubaoCasualChat");
        const initialComposing = routeEligible || composableNow || statusTurn || censusTurn || listTurn || smallTalkTurn;
        // 等结果的那几类回合：宿主手里没有话可说（plan.reply 是空的）—— 屏幕
        // 上放一个「在工作中」的动态指示，不落一句套话（「我数一下板面上有
        // 几件在跑」）。答案到了，那条气泡才变成答复。
        const waitingTurn = statusTurn || censusTurn || listTurn || smallTalkTurn;
        const thinkingReply = waitingTurn && !plan.reply.trim();
        // 门过了的那一轮：宿主手里没有话可说 —— 它要先调查再判断，屏幕上先放
        // 一个动态指示，别落一句套话（「我看看这几件」）。不是调度回合就把宿主
        // 那句补回去。
        const dispatchCandidate = dispatchGate.length > 0;
        // 潜在闲聊候选：与 dispatchCandidate 解耦。即便前端误判需要问一次跨任务调度，
        // 只要调度返回「不是调度回合」，仍会回落到闲聊模型判定，绝不直接滑进 create_task。
        const smallTalkCandidate = !smallTalkTurn
            && (!!submitTurnFn || !!casualChatFn)
            && plan.kind === "create_task"
            && files.length === 0
            && !opts?.kind
            && !opts?.local
            && !opts?.workingDir
            && stewardSmallTalkCandidate(text);
        // 若上一轮尚在思考中的候选闲聊（force_chat=false）还没返回，用户又发了短句
        // （常见于补充说明或纠正语音错别字），抢占作废旧 turn、移除其空占位气泡，并把
        // 原句与新句合并交给这一轮统一判断，避免旧回复迟到或两条并发各自乱猜。
        const supersededCandidateTexts = smallTalkCandidate
            ? supersedePendingCasualChatCandidates()
            : [];
        const casualChatMergedTexts = supersededCandidateTexts.length > 0
            ? [...supersededCandidateTexts, text.trim()].filter(Boolean)
            : (text.trim() ? [text.trim()] : []);
        const casualChatSubmitText = supersededCandidateTexts.length > 0
            ? casualChatMergedTexts.join("\n")
            : text;
        const casualChatFallbackPlan: StewardPlan = supersededCandidateTexts.length > 0
            ? { ...plan, goal: casualChatSubmitText }
            : plan;
        // 仅在真正要走闲聊模型时才快照历史：排除本轮刚落屏的用户气泡（避免后端再拼一次导致重复），
        // 以及尚未定稿的 thinking/composing 占位气泡。若刚合并了上一轮候选闲聊的原文，
        // 同样从历史末尾摘掉那几条已并入 casualChatSubmitText 的用户气泡。
        const currentUserBubbleId = lastUserBubbleRef.current;
        const casualChatHistory = (() => {
            if (!(smallTalkTurn || smallTalkCandidate) || !(submitTurnFn || casualChatFn)) return [];
            const next = getBubaoChatMessages()
                .filter((msg) => (msg.role === "user" || msg.role === "assistant")
                    && msg.id !== currentUserBubbleId
                    && !msg.briefing
                    && !msg.thinking
                    && !msg.composing
                    && (msg.text || "").trim() !== "")
                .map((msg) => ({ role: msg.role, text: (msg.text || "").trim() }));
            for (let i = supersededCandidateTexts.length - 1; i >= 0; i--) {
                const target = supersededCandidateTexts[i];
                if (next.length > 0 && next[next.length - 1].role === "user" && next[next.length - 1].text === target) {
                    next.pop();
                }
            }
            return next.slice(-10);
        })();
        const holdInitialReply = dispatchCandidate || smallTalkTurn || smallTalkCandidate;
        const replyId = appendBubaoChatMessage("assistant", holdInitialReply ? "" : plan.reply, undefined, {
            composing: holdInitialReply ? true : initialComposing,
            thinking: holdInitialReply ? true : thinkingReply,
        });
        // 像真正的 chatbot 一样：闲聊/轻问答候选永远先走后台轻通道，不先卡在跨任务调度调查里；
        // 提交后立刻返回 turn_id 并解锁输入框，答案通过 bubao:turn:event 推回原气泡。
        // 只有模型确认不是闲聊/轻问答时，才在事件回调里继续走 dispatch → bubaoOpsTurn → 正式任务。
        if (smallTalkTurn || smallTalkCandidate) {
            if (!voice && !preset && !fromQueue) {
                setDraft("");
                setAttached([]);
            }
            if (!fromQueue) resetHistoryBrowsing();
            if (submitTurnFn) {
                try {
                    const ack = await submitTurnFn({
                        kind: "casual_chat",
                        text: casualChatSubmitText,
                        lang: lang || "",
                        force_chat: smallTalkTurn,
                        history: casualChatHistory,
                    });
                    if (ack && ack.accepted && ack.turn_id) {
                        registerActiveTurn(ack.turn_id, {
                            kind: "casual_chat",
                            replyId,
                            userBubbleId: currentUserBubbleId,
                            text: casualChatSubmitText,
                            mergedTexts: casualChatMergedTexts,
                            plan: casualChatFallbackPlan,
                            files,
                            smallTalkTurn,
                            initialComposing,
                            thinkingReply,
                            intakeShadowPrev,
                            intakeShadowTasks,
                            dispatchRows: dispatchCandidate ? dispatchGate : undefined,
                        });
                        return;
                    }
                } catch {
                    // 后台提交异常：回落下面的兼容路径。
                }
            }
            void SetBubaoPetWorking(true);
            workingRef.current = true;
            setWorking(true);
            let chatReply = "";
            let chatHandled = smallTalkTurn;
            if (casualChatFn) {
                try {
                    const res = await casualChatFn({
                        text: casualChatSubmitText,
                        lang: lang || "",
                        force_chat: smallTalkTurn,
                        history: casualChatHistory,
                    });
                    if (turn !== turnSeqRef.current) return;
                    const trimmedReply = (res?.reply || "").trim();
                    if (res && res.handled) {
                        chatHandled = true;
                        chatReply = trimmedReply;
                    }
                } catch {
                    // 模型调用失败：smallTalkTurn 走本地兜底，smallTalkCandidate 退回正常调度/运维/建任务。
                }
            }
            if (turn !== turnSeqRef.current) return;
            if (chatHandled) {
                recordBubaoIntakeShadow({
                    text: casualChatSubmitText,
                    prev: intakeShadowPrev,
                    kind: "small_talk",
                    plan: casualChatFallbackPlan,
                    tasks: intakeShadowTasks,
                });
                const finalReply = chatReply || stewardSmallTalkFallbackReply(text, lang);
                updateBubaoChatMessage(replyId, finalReply, { composing: false, thinking: false });
                markIdle();
                return;
            }
        }
        // 跨任务调度：优先交给 Go 侧常驻后台处理器（真双工，合并 Trigger + Plan 一次跑完）。
        const effectivePlan = smallTalkCandidate ? casualChatFallbackPlan : plan;
        const effectiveText = smallTalkCandidate ? casualChatSubmitText : (text ?? "");
        let dispatchOutcome: BubaoDispatchOutcome = { kind: "none" };
        if (dispatchCandidate && submitTurnFn) {
            const { candidates } = bubaoDispatchCandidates(effectivePlan.goal || effectiveText, dispatchGate);
            if (candidates.length > 0) {
                if (!voice && !preset && !fromQueue) {
                    setDraft("");
                    setAttached([]);
                    resetHistoryBrowsing();
                }
                try {
                    const ack = await submitTurnFn({
                        kind: "dispatch",
                        text: (effectivePlan.goal || effectiveText).trim(),
                        lang: lang || "",
                        dispatch_rows: candidates,
                    });
                    if (ack && ack.accepted && ack.turn_id) {
                        registerActiveTurn(ack.turn_id, {
                            kind: "dispatch",
                            replyId,
                            userBubbleId: currentUserBubbleId,
                            text: effectiveText,
                            plan: effectivePlan,
                            files,
                            initialComposing,
                            thinkingReply,
                            smallTalkCandidate: false,
                            casualChatHistory,
                            casualChatMergedTexts,
                            intakeShadowPrev,
                            intakeShadowTasks,
                            dispatchRows: dispatchGate,
                        });
                        return;
                    }
                } catch {
                    // 回落同步调度路径。
                }
            }
        }
        if (dispatchCandidate) {
            dispatchOutcome = await resolveDispatchTurn(replyId, effectivePlan, effectiveText, dispatchGate);
            if (dispatchOutcome.kind === "none" && !smallTalkCandidate) {
                // 不是调度回合且不是闲聊候选：把宿主那句放回去，「在工作中」的指示也回到它本来的样子。
                updateBubaoChatMessage(replyId, plan.reply, { composing: initialComposing, thinking: thinkingReply });
            }
        }
        recordBubaoIntakeShadow({
            text: effectiveText,
            prev: intakeShadowPrev,
            kind: dispatchOutcome.kind !== "none" ? "dispatch" : effectivePlan.kind,
            plan: effectivePlan,
            tasks: intakeShadowTasks,
        });
        if (composableNow && !smallTalkCandidate) {
            armVoiceDeadline(replyId, plan.reply);
            void composeReply(replyId, plan, text);
        } else if (statusTurn) {
            void refreshStatusReply(replyId, text);
        } else if (censusTurn) {
            void refreshCensusReply(replyId, text);
        } else if (listTurn) {
            void refreshListReply(replyId, text);
        }
        if (!voice && !preset && !fromQueue) {
            setDraft("");
            setAttached([]);
        }
        // 发送结束本次行走：下一条 ↑ 从最新记录重新走。
        if (!fromQueue) resetHistoryBrowsing();
        void SetBubaoPetWorking(true);
        workingRef.current = true;
        setWorking(true);
        // 跨任务调度：方案摆在确认门上 —— 派活要用户点头。
        if (dispatchOutcome.kind === "gate") {
            pendingRef.current = dispatchOutcome.plan;
            pendingFilesRef.current = files;
            setPending(dispatchOutcome.plan);
            setEffects([]);
            return;
        }
        if (dispatchOutcome.kind === "answered") {
            // 只调查不安排：答复已经落在那条气泡上了。
            markIdle();
            return;
        }
        // 统一交给布宝自己的后台运维执行循环（零关键词匹配）：
        // 凡是本机任务管理（查找/筛选/停止/改名/重试/删除等）、排期、配置、
        // Skill、MCP、会话、记忆、知识库、异常台账，模型直接调用登记过的
        // 后端动作完成，绝不新建多余的 Agent 任务；真正需要派活的业务请求
        // 模型返回 not_handled，无缝回退到下方的常规派活链路。
        const attachedPaths = files.map((f) => (f.path || "").trim()).filter(Boolean);
        const opsEligible = bubaoOpsBindingAvailable()
            && !opts?.kind
            && !opts?.local
            && (files.length === 0 || attachedPaths.length > 0)
            && (plan.kind === "config" || plan.kind === "create_task");
        if (opsEligible) {
            if (plan.kind === "config" || smallTalkCandidate) {
                updateBubaoChatMessage(replyId, "", { composing: true, thinking: true });
            }
            const ops = await bubaoOpsTurn(effectiveText, lang ?? "", undefined, attachedPaths);
            if (turn !== turnSeqRef.current) return;
            if (ops && ops.handled && ops.status !== "not_handled") {
                const opsReply = bubaoOpsDisplayReply(ops, effectivePlan.reply);
                updateBubaoChatMessage(replyId, opsReply, { composing: false, thinking: false });
                if (ops.status === "needs_confirm" && ops.pending_token) {
                    const gatePlan: StewardPlan = {
                        ...effectivePlan,
                        needsConfirm: true,
                        reply: opsReply,
                        confirmQuestion: opsReply,
                        opsToken: ops.pending_token,
                    };
                    pendingRef.current = gatePlan;
                    pendingFilesRef.current = files;
                    setPending(gatePlan);
                    setEffects([]);
                    void refreshPendingActions(true);
                    return;
                }
                markIdle();
                return;
            }
            // 没接手/绑定失败：若还要走 analyzeTurn 路由则继续保持 thinking，否则恢复宿主句。
            if ((plan.kind === "config" || smallTalkCandidate) && !routeEligible) {
                updateBubaoChatMessage(replyId, effectivePlan.reply, { composing: initialComposing, thinking: thinkingReply });
            }
        } else if (smallTalkCandidate && !routeEligible) {
            // 不是闲聊也没走 ops 且不需要路由：恢复宿主句，继续后面的建任务链路。
            updateBubaoChatMessage(replyId, effectivePlan.reply, { composing: initialComposing, thinking: thinkingReply });
        }
        if (!routeEligible) {
            if (effectivePlan.needsConfirm) {
                pendingRef.current = effectivePlan;
                pendingFilesRef.current = files;
                setPending(effectivePlan);
                setEffects([]);
                return;
            }
            try {
                await finish(effectivePlan, files, currentUserBubbleId);
            } finally {
                markIdle();
            }
            return;
        }
        let keepWorking = false;
        try {
            await waitForInspections(files);
            if (turn !== turnSeqRef.current) return;
            const finalFiles = filesWithDigests(files);
            const finalPlan = await analyzeTurn(effectivePlan, effectiveText, finalFiles);
            logBubaoWorkbench("route", {
                place: finalPlan.place,
                mode: finalPlan.mode,
                question: finalPlan.routeQuestion || "",
                cloud_agent: !!finalPlan.cloudAgentId || !!finalPlan.cloudAgentName,
                remote_machine: finalPlan.remoteMachine || "",
                mbot_action: finalPlan.mbotAction || "",
            });
            if (turn !== turnSeqRef.current) return;
            if (stewardRouteNeedsAnswer(finalPlan)) {
                // No model rewording for a question: clear composing/thinking with the
                // final host sentence, then add the question.
                updateBubaoChatMessage(replyId, finalPlan.reply, { composing: false, thinking: false });
                const question = stewardRouteQuestionText(finalPlan, lang);
                if (question) appendBubaoChatMessage("assistant", question);
                pendingRouteRef.current = { plan: finalPlan, files: finalFiles };
                return;
            }
            // 「把项目的各个任务都…」：范围由宿主先认（家里已经存在的那几件）。
            // 认出来了，这一轮就是拆开做的 —— 确认门摆出来的那句才是给用户看的，
            // 不必再让模型改写宿主那句（改写会被确认门顶掉，白等一次模型）。
            const scoped = finalPlan.kind === "create_task" && !finalPlan.subtasks?.length
                ? await scopePieces(finalPlan)
                : null;
            const composable = !scoped && stewardReplyIsComposable(finalPlan) && !!finalPlan.facts;
            if (!composable && !finalPlan.needsConfirm) {
                logBubaoWorkbench("compose-skip", { kind: finalPlan.kind, has_facts: !!finalPlan.facts, routed: true });
            }
            if (composable) {
                updateBubaoChatMessage(replyId, finalPlan.reply, { composing: true, thinking: false });
                armVoiceDeadline(replyId, finalPlan.reply);
                void composeReply(replyId, finalPlan, effectiveText);
            } else if (!scoped) {
                // A confirmation keeps the host wording; speak that, not a
                // stale target-less draft.
                updateBubaoChatMessage(replyId, finalPlan.reply, { composing: false, thinking: false });
            }
            if (finalPlan.needsConfirm) {
                // A pending confirmation keeps 布宝 working until the operator
                // answers, matching the host-gate behavior.
                keepWorking = true;
                pendingRef.current = finalPlan;
                pendingFilesRef.current = finalFiles;
                setPending(finalPlan);
                setEffects([]);
                return;
            }
            // 拆解：一句交待可能要拆成几件。拆法先摆给操作者看，认可了才
            // 逐件建任务 —— 拆解不是布宝自己说了算。
            if (finalPlan.kind === "create_task" && !finalPlan.subtasks?.length) {
                // 范围认出来了就是那几件；认不出来才问模型怎么拆 —— 模型只拆措辞，
                // 不认范围（它看不见家里有哪几件）。
                const pieces = scoped ? scoped.pieces : await breakdownPieces(finalPlan, finalFiles);
                if (pieces.length >= 2) {
                    const assignment = scoped ? scoped.assignment : (finalPlan.name || finalPlan.goal || "").trim();
                    const gatePlan: StewardPlan = {
                        ...finalPlan,
                        needsConfirm: true,
                        subtasks: pieces,
                        reply: stewardBreakdownReply(assignment, pieces, lang),
                        confirmQuestion: stewardBreakdownQuestion(assignment, pieces, lang),
                    };
                    updateBubaoChatMessage(replyId, gatePlan.reply, { composing: false, thinking: false });
                    keepWorking = true;
                    pendingRef.current = gatePlan;
                    pendingFilesRef.current = finalFiles;
                    setPending(gatePlan);
                    setEffects([]);
                    return;
                }
            }
            // 这件事能拿哪个连接器接：布宝把它点出来。命中才说 ——
            // 每一句都报一遍清单就成了噪音。
            if (finalPlan.kind === "create_task" && finalPlan.place === "local") {
                const hint = stewardConnectorHint(
                    finalPlan.name,
                    bubaoConnectorMatches(effectiveText, connectors),
                    lang,
                );
                if (hint) appendBubaoChatMessage("assistant", hint);
            }
            // 命令已理解并落屏反馈：后台异步执行，随后在 finally 里统一 markIdle() 解锁输入。
            void finish(finalPlan, finalFiles, currentUserBubbleId);
        } finally {
            if (!keepWorking && turn === turnSeqRef.current) markIdle();
        }
    }

    async function confirm() {
        const plan = pendingRef.current;
        const files = pendingFilesRef.current;
        if (!plan) return;
        pendingRef.current = null;
        pendingFilesRef.current = [];
        setPending(null);
        // 若后台还有排队等确认的门，顺次弹出；否则立即解锁输入。
        if (!drainNextConfirmGate()) {
            markIdle();
        }
        if (plan.opsToken) {
            void (async () => {
                const result = await bubaoOpsConfirm(plan.opsToken!);
                const reply = (result?.reply || "").trim();
                if (reply) appendBubaoChatMessage("assistant", reply);
                void refreshPendingActions(true);
            })();
            return;
        }
        void finish(plan, files);
    }

    function cancel() {
        turnSeqRef.current += 1;
        pendingRouteRef.current = null;
        pendingRef.current = null;
        pendingFilesRef.current = [];
        setPending(null);
        setEffects([]);
        if (!drainNextConfirmGate()) {
            markIdle();
        }
    }

    function requestClose() {
        turnSeqRef.current += 1;
        if (workingRef.current || pendingRef.current) {
            void SetBubaoPetWorking(false);
        }
        onClose();
    }

    // 显式「新开一场」：当前场有内容先快照进历史表，再清当前对话；
    // 任务、任务记录、资料与磁盘文件不动，清屏之后照常继续发消息。
    function newChatSession() {
        void newBubaoChatSession();
        setHistoryOpen(false);
        setSessionsOpen(false);
    }

    const closeHistory = useCallback(() => setHistoryOpen(false), []);

    function toggleVoice() {
        const next = !voiceOn;
        setVoiceOn(next);
        saveBubaoVoiceReadback(next);
    }

    function onDraftKey(event: KeyboardEvent<HTMLTextAreaElement>) {
        if (textComposition.shouldIgnoreKeyDown(event)) return;
        // `@` 任务选择器打开时优先接管 ↑/↓/Enter/Tab/Esc。
        if (mentionOpen) {
            if (event.key === "ArrowDown") {
                if (filteredMentionCandidates.length > 0) {
                    event.preventDefault();
                    setMentionActiveIndex((prev) => (prev + 1) % filteredMentionCandidates.length);
                }
                return;
            }
            if (event.key === "ArrowUp") {
                if (filteredMentionCandidates.length > 0) {
                    event.preventDefault();
                    setMentionActiveIndex((prev) => (prev - 1 + filteredMentionCandidates.length) % filteredMentionCandidates.length);
                }
                return;
            }
            if (event.key === "Escape") {
                event.preventDefault();
                if (activeMention) setMentionDismissedStart(activeMention.start);
                historyEscapeRef.current = true;
                return;
            }
            if ((isPlainEnter(event) || event.key === "Tab") && filteredMentionCandidates.length > 0) {
                event.preventDefault();
                const picked = filteredMentionCandidates[Math.min(mentionActiveIndex, filteredMentionCandidates.length - 1)];
                if (picked) selectMentionCandidate(picked);
                return;
            }
        }
        // 历史召回（agent composer 同款顺序）：↑/↓ 在光标贴边（折叠且不跨行）
        // 时走历史，Esc 退出并放回走前草稿。命中 Esc 时置 historyEscapeRef，
        // 让 document 级的盖子收起监听让路。
        if (event.key === "ArrowUp" && isSelectionCollapsedAtBoundary("up")) {
            if (recallHistory("up")) {
                event.preventDefault();
                return;
            }
        }
        if (event.key === "ArrowDown" && isSelectionCollapsedAtBoundary("down")) {
            if (recallHistory("down")) {
                event.preventDefault();
                return;
            }
        }
        if (event.key === "Escape") {
            if (exitHistoryBrowsing()) {
                event.preventDefault();
                historyEscapeRef.current = true;
            }
            return;
        }
        // Agent composer contract: Ctrl/⌘+Enter inserts the break explicitly
        // (some embedded WebViews swallow it in controlled textareas), plain
        // Enter sends, any other modifier keeps native behavior.
        if (isLineBreakShortcut(event)) {
            event.preventDefault();
            const input = draftRef.current;
            if (input) {
                insertTextareaLineBreak(input, (next) => setDraft(clipStewardDraft(next)), resizeDraftInput);
            }
            return;
        }
        if (!isPlainEnter(event)) return;
        event.preventDefault();
        void send();
    }

    function trapConfirmFocus(event: KeyboardEvent<HTMLDivElement>) {
        if (event.key !== "Tab") return;
        const first = cancelBtnRef.current;
        const last = confirmBtnRef.current;
        if (!first || !last) return;
        if (event.shiftKey && document.activeElement === first) {
            event.preventDefault();
            last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
            event.preventDefault();
            first.focus();
        }
    }

    async function pickFiles() {
        // WebView2 never sets File.path on an <input type="file">.
        // SelectAIAssistantFiles returns the native dialog paths.
        let selected: string[] | undefined;
        try {
            selected = await SelectAIAssistantFiles();
        } catch {
            return;
        }
        if (!Array.isArray(selected) || selected.length === 0) return;
        const next: StewardFile[] = [];
        for (const raw of selected) {
            const path = typeof raw === "string" ? raw.trim() : "";
            if (!path) continue;
            const name = fileNameFromPath(path);
            if (!name) continue;
            next.push({ name, kind: stewardFileKind(name), path });
        }
        if (next.length === 0) return;
        setAttached((prev) => [...prev, ...next]);
        inspectPickedFiles(next);
    }

    function removeFile(index: number) {
        setAttached((prev) => prev.filter((_, i) => i !== index));
    }

    // Agent composer's eraser (ai-clear-input): drops the typed text only —
    // attachments are removed per chip, so a full reset is not implied.
    function clearDraft() {
        setDraft("");
        mentionSelectionsRef.current = [];
        setMentionCaret(0);
        setMentionDismissedStart(null);
        resetHistoryBrowsing();
        draftRef.current?.focus();
    }

    // 输入 onChange：截长 + 同步光标位置供 @ 选择器实时过滤 + 记录行走中的编辑。
    function onDraftChange(event: ChangeEvent<HTMLTextAreaElement>) {
        const clipped = clipStewardDraft(event.target.value);
        const caret = event.target.selectionStart ?? clipped.length;
        if (!clipped) {
            mentionSelectionsRef.current = [];
        }
        setDraft(clipped);
        setMentionCaret(Math.min(caret, clipped.length));
        setMentionDismissedStart(null);
        rememberHistoryEdit(clipped);
    }

    function syncDraftCaret() {
        if (pendingMentionCaretRef.current !== null) return;
        const input = draftRef.current;
        if (!input) return;
        const pos = input.selectionStart ?? input.value.length;
        setMentionCaret((prev) => (prev === pos ? prev : pos));
    }

    function handleDraftBlur() {
        if (activeMention && mentionDismissedStart !== activeMention.start) {
            setMentionDismissedStart(activeMention.start);
        }
    }

    // 汇报卡片上的「亲自操作任务」：跳到这个任务的 agent 会话，
    // 并把布宝的盖子收起来 —— 用户要看的是那个任务，不是这张卡片。
    //
    // 这个回调的身份要稳：卡片是 memo 的，回调每换一次身份，全部卡片就得
    // 跟着重画一遍（用户每敲一个字都重来一遍）。
    const openReportTask = useCallback((projectPath: string) => {
        const path = (projectPath || "").trim();
        if (!path) return;
        // 这一跳是从布宝这边过去的：任务顶上要留一条回来找布宝的路。
        noteBubaoReturnTask(path);
        EventsEmit(EVENT_PROJECT_TASK_ACTIVATE, { projectPath: path, local: true });
        onOpenTask(path);
        onClose();
    }, [onOpenTask, onClose]);

    function activate(task: StewardTask) {
        // 云端任务有它自己的 agent 界面（主面板的云端会话）：从行上的
        // cloud-agent 键解析实例，走任务列表同一条 openCloudAgent 路。
        // remote / MBot 任务才真的没有本机的任务视图 —— 它们的卡片只是一
        // 条状态行，要开就去对应机器或 MBot 的工作台，不能把外来的路径（或
        // 同名的本地路径）递给本地 resume。
        if (task.place === "cloud") {
            void activateCloudTask(task);
            return;
        }
        if (task.place === "remote" || task.place === "mbot") return;
        let path = task.projectPath;
        if (!path) {
            const hit = catalog.find((item) => {
                const name = item.name || "";
                return !!item.project_path && (name === task.goal || name === task.name);
            });
            path = hit?.project_path || "";
        }
        if (!path) return;
        // 这一跳是从布宝这边过去的：任务顶上要留一条回来找布宝的路。
        noteBubaoReturnTask(path);
        EventsEmit(EVENT_PROJECT_TASK_ACTIVATE, { projectPath: path, local: true });
        onOpenTask(path);
        onClose();
    }

    /** 打开一张云端卡片背后的实例。行（或目录）的 project_path 是宿主的
     * cloud-agent 键，实例 id 就在第二段；实例行从 Hub 的列表里对出来，拿
     * 不到（没登录、列表失败）就退回最小行 —— openCloudAgent 真正需要的是
     * id，name/kind 只喂显示。云端会话的面板按 `cloud-agent:<实例id>`
     * 发布自己，归家登记的就是这个实例 id：面板的远端顶栏认它渲染归家
     * 按钮，所以这一跳要 noteBubaoReturnCloudTask。 */
    async function activateCloudTask(task: StewardTask) {
        const instanceId = cloudInstanceIdForTask(task);
        if (!instanceId) return;
        // 这一跳是从布宝这边过去的：云端会话顶栏上留一条回来找布宝的路。
        noteBubaoReturnCloudTask(instanceId);
        let item: CloudAgentListItem | null = null;
        try {
            const rows = cloudAgentCatalog(await ListCloudAgents());
            item = cloudAgentsFromList(rows.instances).find((row) => row.id === instanceId) || null;
        } catch {
            // 列表拿不到不挡跳转：下面的最小行顶上。
        }
        if (!item) {
            item = {
                id: instanceId,
                name: (task.name || task.goal || "").trim(),
                kind: "session",
                status: "",
                updatedAt: "",
            };
        }
        // 与任务列表开云端行同一套让位：云端会话开在共享的远端面上，不
        // 激活任务标签页，开着的新建向导盖子得先收掉。
        dismissNewTaskCover();
        void openCloudAgent(item, lang ?? "");
        onClose();
    }

    /** 行自身的 cloud-agent 键优先；没记上的行退到目录里同名的那条。 */
    function cloudInstanceIdForTask(task: StewardTask): string {
        const own = bubaoCloudAgentInstanceId(task.projectPath);
        if (own) return own;
        const hit = catalog.find((item) => {
            const name = item.name || "";
            return !!item.project_path && (name === task.goal || name === task.name);
        });
        return hit ? bubaoCloudAgentInstanceId(hit.project_path || "") : "";
    }

    const boardHandlersRef = useRef({
        activate,
        dropBoardRow,
        supplementTask,
        focusThread,
        runProfileSuggestion,
        runProfileOther,
        skipProfileBriefing,
        switchProfileClass,
    });
    boardHandlersRef.current = {
        activate,
        dropBoardRow,
        supplementTask,
        focusThread,
        runProfileSuggestion,
        runProfileOther,
        skipProfileBriefing,
        switchProfileClass,
    };
    const handleBoardActivate = useCallback((task: StewardTask) => {
        boardHandlersRef.current.activate(task);
    }, []);
    const handleBoardRemove = useCallback((task: StewardTask) => {
        void boardHandlersRef.current.dropBoardRow(task);
    }, []);
    const handleBoardSupplement = useCallback((task: StewardTask) => {
        void boardHandlersRef.current.supplementTask(task);
    }, []);
    const handleBoardFocusThread = useCallback((task: StewardTask) => {
        boardHandlersRef.current.focusThread(task);
    }, []);
    const handleProfilePick = useCallback((bubbleId: number, briefing: BubaoProfileBriefing, suggestion: BubaoProfileSuggestion) => {
        void boardHandlersRef.current.runProfileSuggestion(bubbleId, briefing, suggestion);
    }, []);
    const handleProfileOther = useCallback((bubbleId: number, briefing: BubaoProfileBriefing, text: string) => {
        void boardHandlersRef.current.runProfileOther(bubbleId, briefing, text);
    }, []);
    const handleProfileSkip = useCallback((bubbleId: number, briefing: BubaoProfileBriefing) => {
        boardHandlersRef.current.skipProfileBriefing(bubbleId, briefing);
    }, []);
    const handleProfileSwitchClass = useCallback((bubbleId: number, cls: string) => {
        void boardHandlersRef.current.switchProfileClass(bubbleId, cls);
    }, []);
    // 窗口控制对（AssistantTitleBar 同款：最大化在左、×在右）搬到任务段
    // 标题行的最右端 —— 那里才是窗口右上角。类名保持 bubao-chat__*：
    // macOS 的 125-host-macos-chrome.css 按类名隐藏，搬家后照常生效。
    // 盖子全窗口盖着工作台，最大化是给整个窗口的；×是隐藏（实为
    // WindowHide），不关盖子 —— 盖子由 Escape、底下的页签激活、板面任务
    // 行来收。
    // BubaoBoardPanel 是 memo 组件、其余 props（board/handlers）都已收敛，
    // 这两份也必须按引用稳定：聊天每来一个 token 都会重渲染工作台，
    // 现造的 JSX/对象会把面板的 memo 击穿，整块板面跟着重渲染。
    const [orchestrationOpen, setOrchestrationOpen] = useState(false);
    const orchestrationRows = useMemo<BubaoKanbanRow[]>(() => (
        board
            .filter((row) => row.projectPath)
            .map((row) => ({
                id: row.id,
                projectPath: row.projectPath || "",
                name: row.name,
                status: row.status,
                controls: row.status === "排队中"
                    ? { stop: true, queue_reorder: true, queue_edit: true }
                    : row.status === "进行中"
                        ? { stop: true, pause: true, steer_append: true, steer_redirect: true, steer_next: true, preempt: true }
                        : row.status === "已暂停"
                            ? { stop: true, resume: true, steer_next: true }
                            : { steer_next: true },
            }))
    ), [board]);
    const boardHeaderExtra = useMemo(() => {
        const orchestrationLabel = orchestrationOpen
            ? localizeText(lang, "Close Command Center", "收起指挥舱", "收起指揮艙")
            : localizeText(lang, "Command Center", "指挥舱", "指揮艙");
        const orchestrationTitle = orchestrationOpen
            ? localizeText(lang, "Close Command Center", "收起多任务指挥舱", "收起多任務指揮艙")
            : localizeText(
                lang,
                "Command Center: multi-task kanban, collaboration & pause all",
                "多任务指挥舱：查看任务看板、协作动态与一键全停",
                "多任務指揮艙：檢視任務看板、協作動態與一鍵全停",
            );
        return (
        <>
            <button
                type="button"
                className="bubao-chat__orchestration-toggle"
                data-testid="bubao-orchestration-toggle"
                {...windowNoDragRegionProps()}
                aria-pressed={orchestrationOpen}
                aria-label={orchestrationLabel}
                title={orchestrationTitle}
                onClick={() => setOrchestrationOpen((open) => !open)}
                onDoubleClick={stopWindowControlEvent}
            >
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                    <rect x="3" y="3" width="18" height="18" rx="3" />
                    <path d="M8 7v7" />
                    <path d="M12 7v4" />
                    <path d="M16 7v9" />
                </svg>
            </button>
            {onToggleMaximize && (
                <button
                    type="button"
                    className="bubao-chat__maximize"
                    data-testid="bubao-maximize-toggle"
                    {...windowNoDragRegionProps()}
                    aria-pressed={maximized}
                    aria-label={windowMaximizeLabel(lang ?? "", maximized)}
                    title={windowMaximizeLabel(lang ?? "", maximized)}
                    onClick={(event) => toggleWindowOnce(event, onToggleMaximize)}
                    onDoubleClick={stopWindowControlEvent}
                >
                    {maximized ? <WindowRestoreIcon /> : <WindowMaximizeIcon />}
                </button>
            )}
            {onHideWindow && (
                <button
                    type="button"
                    className="bubao-chat__hide"
                    data-testid="bubao-hide-window"
                    {...windowNoDragRegionProps()}
                    aria-label={windowHideLabel(lang ?? "")}
                    title={windowHideLabel(lang ?? "")}
                    onMouseDown={(event) => hideWindowFromControlEvent(event, onHideWindow)}
                    onClick={(event) => hideWindowFromControlEvent(event, onHideWindow)}
                >
                    <WindowCloseIcon />
                </button>
            )}
        </>
        );
    }, [orchestrationOpen, maximized, lang, onToggleMaximize, onHideWindow]);
    const boardHeaderBarProps = useMemo(() => ({
        ...windowDragHandleProps(true, { userSelect: "none" }),
        onDoubleClick: () => { onToggleMaximize?.(); },
    }), [onToggleMaximize]);

    return (
        <div
            className="bubao-cover"
            data-testid="bubao-cover"
            // 面板整窗最大化时盖子也要整窗、并且压着最大化面板：否则 AI 面板
            // （fixed, z-index 12000）会盖住工作台，而面板标题条在盖子开着时
            // 整条让位（display:none）—— 最大化/还原/隐藏三个按钮同时消失。
            data-maximized={maximized ? "true" : undefined}
            data-underlying-tab={underlyingTabId || ""}
            data-pet-skin={pet.skin}
            data-pet-enabled={pet.enabled ? "true" : "false"}
            data-pet-persist="false"
            data-effects={effects.join(",")}
            data-bubao-model={model.model}
            data-model={model.model}
            data-bubao-fallback={model.fellBack ? "true" : "false"}
            data-bubao-official={model.official ? "true" : "false"}
            data-bubao-provider={model.providerId}
            style={{
                fontSize: `${chatFontSize}px`,
                ["--bubao-chat-font" as string]: chatFace.contentFamily,
            } as React.CSSProperties}
        >
            <div
                className="mc-task-notification-slot bubao-notification-slot"
                data-notification-tree="true"
                data-testid="bubao-notification-slot"
                {...windowNoDragRegionProps()}
                onDoubleClick={stopWindowControlEvent}
            >
                <AssistantTitleBarNotifications active={notificationsActive} inline={false} bellHidden lang={lang ?? ""} theme={theme} />
            </div>
            <section
                className="bubao-workbench"
                aria-label={title}
                ref={workbenchRef}
                style={boardWidth == null
                    ? undefined
                    : ({ ["--bubao-board-width" as string]: `${boardWidthNow}px` } as React.CSSProperties)}
            >
                {/* 顶部一条两段：聊天段（布宝身份 + 动作图标右聚拢贴任务列
                    分隔线，标题与图标之间的中段留白是窗口拖动区）| 任务段
                    （任务栏自己的「任务」行提升入条，见 BubaoBoardPanel 的
                    headerExtra/headerBarProps）。下一行才是「聊天 | 任务栏」
                    两栏。 */}
                <header
                    className="bubao-chat__bar"
                    {...windowDragHandleProps(true, { userSelect: "none" })}
                    onDoubleClick={() => { onToggleMaximize?.(); }}
                >
                    <BubaoTitlePet skin={titleSkin} animate={savedPet?.motionEnabled} />
                    <div className="bubao-chat__titles">
                        <h1>{title}</h1>
                        {/* 标题后的身份说明：管家，介绍布宝在这台机器上的角色。 */}
                        <span className="bubao-chat__tagline" data-testid="bubao-tagline">
                            {localizeText(lang, "Your MaClaw steward", "您的 MaClaw 管家", "您的 MaClaw 管家")}
                        </span>
                    </div>
                    <div className="bubao-chat__actions">
                        <button
                            type="button"
                            className="bubao-chat__bell"
                            data-testid="bubao-notification-bell"
                            data-notification-anchor="true"
                            data-unread={bellUnreadCount > 0 ? "true" : "false"}
                            {...windowNoDragRegionProps()}
                            onDoubleClick={stopWindowControlEvent}
                            aria-label={bellLabel}
                            aria-haspopup="dialog"
                            title={bellLabel}
                            onClick={handleBellClick}
                        >
                            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                                <path d="M18 9a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9" />
                                <path d="M10 21h4" />
                            </svg>
                            {bellUnreadCount > 0 ? (
                                <span className="bubao-chat__bell-badge" data-testid="bubao-notification-bell-badge" aria-hidden="true">
                                    {bellUnreadCount > 9 ? "9+" : bellUnreadCount}
                                </span>
                            ) : null}
                        </button>
                        <span
                            className="bubao-chat__bug"
                            data-testid="bubao-bug-report"
                            {...windowNoDragRegionProps()}
                            onDoubleClick={stopWindowControlEvent}
                        >
                            <BugReportButton lang={lang ?? ""} />
                        </span>
                        <button
                            type="button"
                            className="bubao-chat__voice"
                            data-testid="bubao-voice-toggle"
                            {...windowNoDragRegionProps()}
                            onDoubleClick={stopWindowControlEvent}
                            aria-pressed={voiceOn}
                            aria-label={localizeText(
                                lang,
                                voiceOn ? "Voice readback ON - click to disable" : "Voice readback OFF - click to enable",
                                voiceOn ? "语音播报已开启，点击关闭" : "语音播报已关闭，点击开启",
                                voiceOn ? "語音播報已開啟，點擊關閉" : "語音播報已關閉，點擊開啟",
                            )}
                            title={localizeText(
                                lang,
                                voiceOn ? "Voice readback ON - click to disable" : "Voice readback OFF - click to enable",
                                voiceOn ? "语音播报已开启，点击关闭" : "语音播报已关闭，点击开启",
                                voiceOn ? "語音播報已開啟，點擊關閉" : "語音播報已關閉，點擊開啟",
                            )}
                            onClick={toggleVoice}
                        >
                            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                                <path d="M4 9v6h4l5 4V5L8 9H4z" />
                                {voiceOn ? (
                                    <>
                                        <path d="M16.5 8.5a5 5 0 0 1 0 7" />
                                        <path d="M19.5 6a9 9 0 0 1 0 12" />
                                    </>
                                ) : (
                                    <path d="M17 9.5l5 5M22 9.5l-5 5" />
                                )}
                            </svg>
                        </button>
                        <button
                            type="button"
                            className="bubao-chat__sessions"
                            data-testid="bubao-sessions"
                            {...windowNoDragRegionProps()}
                            onDoubleClick={stopWindowControlEvent}
                            aria-label={localizeText(lang, "Previous sessions", "上一场", "上一場")}
                            title={localizeText(lang, "View previous sessions; read-only", "上一场（查看历史场次，只读）", "上一場（查看歷史場次，只讀）")}
                            onClick={() => setSessionsOpen(true)}
                        >
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                                <path d="M3 12a9 9 0 1 0 3-6.7" />
                                <path d="M3 4v5h5" />
                                <path d="M12 7v5l3 2" />
                            </svg>
                        </button>
                        <button
                            type="button"
                            className="bubao-chat__clear"
                            data-testid="bubao-clear"
                            {...windowNoDragRegionProps()}
                            onDoubleClick={stopWindowControlEvent}
                            aria-label={localizeText(lang, "Start a new session", "新开一场", "新開一場")}
                            title={localizeText(lang, "Start a new session; tasks and files stay", "新开一场（当前对话先留档，任务与文件不动）", "新開一場（當前對話先留檔，任務與檔案不動）")}
                            onClick={newChatSession}
                        >
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                                <path d="m7 21-4.3-4.3c-1-1-1-2.5 0-3.4l9.6-9.6c1-1 2.5-1 3.4 0l5.6 5.6c1 1 1 2.5 0 3.4L13 21" />
                                <path d="M22 21H7" />
                                <path d="m5 11 9 9" />
                            </svg>
                        </button>
                    </div>
                </header>
                <div className="bubao-chat">
                    {/* 线程条：哪几条线、现在看的是哪一条。空线 = 全部。
                        点一条就切过去 —— 板面点一行也能切。 */}
                    {chatThreads.length > 0 ? (
                        <div className="bubao-threads" data-testid="bubao-threads">
                            <button
                                type="button"
                                className={`bubao-thread${chatThread ? "" : " bubao-thread--active"}`}
                                data-testid="bubao-thread-all"
                                aria-pressed={!chatThread}
                                onClick={() => switchThread("")}
                            >
                                {localizeText(lang, "All", "全部", "全部")}
                            </button>
                            {chatThreads.map((thread) => (
                                <button
                                    key={thread.key}
                                    type="button"
                                    className={`bubao-thread${chatThread === thread.key ? " bubao-thread--active" : ""}`}
                                    data-testid="bubao-thread"
                                    data-thread-key={thread.key}
                                    aria-pressed={chatThread === thread.key}
                                    title={thread.name}
                                    onClick={() => switchThread(thread.key)}
                                >
                                    <span className="bubao-thread__name">{thread.name}</span>
                                    <span className="bubao-thread__count">{thread.count}</span>
                                </button>
                            ))}
                        </div>
                    ) : null}
                    <div className="bubao-chat__log" ref={logRef} role="log" aria-live="polite">
                        {/* 归档横条挂在滚动内容的最顶部：钉在底部时看不见，
                            往上翻就露出来 —— 与 agent 面板「查看更早的对话」同款。 */}
                        {archivedCount > 0 ? (
                            <button
                                type="button"
                                className="bubao-history-banner"
                                data-testid="bubao-history-banner"
                                onClick={() => setHistoryOpen(true)}
                            >
                                {localizeText(
                                    lang,
                                    `View earlier messages (${archivedCount})`,
                                    `查看历史消息（${archivedCount}）`,
                                    `查看歷史訊息（${archivedCount}）`,
                                )}
                            </button>
                        ) : null}
                        {!chatCleared && threadMessages.length === 0 ? (
                            <>
                                <p className="bubao-bubble" data-role="assistant">{localizeText(lang, "I am Bubao, the steward of MaClaw.", "我是布宝，MaClaw 的管家。", "我是布寶，MaClaw 的管家。")}</p>
                                <p className="bubao-bubble" data-role="assistant">{localizeText(
                                    lang,
                                    "Hand me task arrangement, system settings, the local assistant, cloud agents, and MBot. I arrange the work. Writing code, editing files, and running commands happen inside the task. I ask before a deletion, a key change, a deploy, or spending.",
                                    "任务安排、系统配置、本机助手、云端 Agent 和 MBot，都可以交给我。我负责安排；写代码、改文件、跑命令这些具体的事，交给对应的任务去做。删除、改密钥、部署或花钱之前，我会先问你。",
                                    "任務安排、系統設定、本機助手、雲端 Agent 和 MBot，都可以交給我。我負責安排；寫程式、改檔案、跑命令這些具體的事，交給對應的任務去做。刪除、改密鑰、部署或花錢之前，我會先問你。",
                                )}</p>
                                <p className="bubao-bubble" data-role="assistant">{localizeText(lang, "Tell me what to arrange.", "有要安排的，直接跟我说。", "有要安排的，直接跟我說。")}</p>
                                <div className="bubao-welcome-prompts" data-testid="bubao-welcome-prompts">
                                    {[
                                        localizeText(lang, "Check which tasks are running now", "帮我看看现在有哪些任务在跑", "幫我看看現在有哪些任務在跑"),
                                        localizeText(lang, "Schedule a weekly summary every Friday at 18:00", "每周五 18:00 定时整理本周进展", "每週五 18:00 定時整理本週進展"),
                                        localizeText(lang, "Inspect current project status and suggest next steps", "排查当前项目进度，给出下一步建议", "排查目前專案進度，給出下一步建議"),
                                    ].map((prompt) => (
                                        <button
                                            key={prompt}
                                            type="button"
                                            className="bubao-welcome-prompt"
                                            data-testid="bubao-welcome-prompt"
                                            onClick={() => {
                                                setDraft(prompt);
                                                draftRef.current?.focus();
                                            }}
                                        >
                                            {prompt}
                                        </button>
                                    ))}
                                </div>
                            </>
                        ) : null}
                        {threadMessages.map((bubble) => {
                            const briefing = bubble.briefing;
                            return (
                            briefing ? (
                                <BubaoProfileBubble
                                    key={bubble.id}
                                    bubbleId={bubble.id}
                                    briefing={briefing}
                                    lang={lang}
                                    onPick={handleProfilePick}
                                    onOther={handleProfileOther}
                                    onSkip={handleProfileSkip}
                                    onSwitchClass={handleProfileSwitchClass}
                                />
                            ) : bubble.report ? (
                                <BubaoReportCard
                                    key={bubble.id}
                                    report={bubble.report}
                                    lang={lang}
                                    theme={theme}
                                    permissionMode={effectivePermission}
                                    onOpenTask={openReportTask}
                                />
                            ) : bubble.role === "assistant" ? (
                                bubble.thinking ? (
                                    // 等结果：屏幕上只有几个波动的小点 —— 不落套话
                                    // （「我数一下板面上有几件在跑」），答案到了再把
                                    // 这条气泡换成答复。
                                    <div
                                        key={bubble.id}
                                        className="bubao-bubble bubao-bubble--working"
                                        data-role="assistant"
                                        data-testid="bubao-working"
                                        role="status"
                                        aria-label={localizeText(lang, "Working on it", "正在处理", "正在處理")}
                                    >
                                        <span className="bubao-bubble__dot" />
                                        <span className="bubao-bubble__dot" />
                                        <span className="bubao-bubble__dot" />
                                    </div>
                                ) : (bubble.text || '').trim() ? (
                                    // 助手气泡走完整 Markdown 管线：布宝和汇报正文都是
                                    // 模型写的，加粗/列表/表格/代码该按结构显示，而不是
                                    // 把 ** 和 - 原样摊在屏幕上。
                                    <div
                                        key={bubble.id}
                                        className="bubao-bubble"
                                        data-role="assistant"
                                        data-markdown="true"
                                        data-testid="bubao-reply"
                                        data-host-authored="false"
                                    >
                                        <MessageContentRenderer content={bubble.text} theme={theme} />
                                    </div>
                                ) : null
                            ) : (
                                // 用户消息保持 pre-wrap 纯文本：人敲的话不该被当成 Markdown 解析。
                                <p
                                    key={bubble.id}
                                    className="bubao-bubble"
                                    data-role="user"
                                    data-testid="bubao-user"
                                    data-host-authored="false"
                                >
                                    {bubble.text}
                                </p>
                            )
                            );
                        })}
                        {unreadBelow.count > 0 || unreadBelow.updated ? (
                            // 读者滚上去看历史时，新到的汇报停在下面看不见 ——
                            // 给他一个口子：点一下回到最下面那条，结果就不会
                            // 一直躺在折叠线以下。
                            <button
                                type="button"
                                className="bubao-chat__jump"
                                data-testid="bubao-chat-jump-latest"
                                onClick={() => {
                                    const log = logRef.current;
                                    if (!log) return;
                                    log.scrollTop = log.scrollHeight;
                                    stickRef.current = true;
                                    unreadRef.current = { count: 0, updated: false };
                                    setUnreadBelow({ count: 0, updated: false });
                                }}
                            >
                                {unreadBelow.count > 0
                                    ? localizeText(
                                        lang,
                                        `▼ ${unreadBelow.count} new message(s) below`,
                                        `▼ 下面还有 ${unreadBelow.count} 条新消息`,
                                        `▼ 下面還有 ${unreadBelow.count} 條新訊息`,
                                    )
                                    : localizeText(
                                        lang,
                                        "▼ updated content below",
                                        "▼ 下面有更新的内容",
                                        "▼ 下面有更新的內容",
                                    )}
                            </button>
                        ) : null}
                    </div>
                    <BubaoPendingBar
                        lang={lang}
                        items={pendingItems}
                        onOpenTask={(item) => {
                            const path = (item.path || "").trim();
                            if (path) openReportTask(path);
                        }}
                        onSteer={(item) => {
                            const path = (item.path || "").trim();
                            if (!path) return;
                            void supplementTask({
                                id: path,
                                name: (item.name || path).trim(),
                                goal: (item.name || "").trim(),
                                status: "running",
                                recency: 0,
                                hostAuthored: false,
                                referenceFiles: [],
                                projectPath: path,
                            });
                        }}
                        onFocusOps={() => {
                            const button = document.querySelector<HTMLElement>('[data-testid="bubao-confirm"]');
                            button?.focus();
                            logRef.current?.scrollTo?.({ top: logRef.current.scrollHeight });
                        }}
                    />
                    <div className="bubao-composer" ref={composerRef}>
                        <BubaoMentionMenu
                            open={mentionOpen}
                            anchorEl={composerRef.current}
                            candidates={filteredMentionCandidates}
                            activeIndex={mentionActiveIndex}
                            query={activeMention?.query ?? ""}
                            lang={lang}
                            onHoverIndex={setMentionActiveIndex}
                            onSelect={selectMentionCandidate}
                        />
                        {attached.length > 0 && (
                            <ul className="bubao-files">
                                {attached.map((file, index) => (
                                    <li
                                        key={`${file.path}-${index}`}
                                        data-testid="bubao-attachment"
                                        data-recognized={file.recognized ? "true" : undefined}
                                        data-recognize-error={file.recognizeError || undefined}
                                    >
                                        <BubaoFileIcon file={file} />
                                        <span title={file.path || file.name}>{file.name}</span>
                                        <button
                                            type="button"
                                            aria-label={localizeText(lang, `Remove ${file.name}`, `移除${file.name}`, `移除${file.name}`)}
                                            onClick={() => removeFile(index)}
                                        >
                                            ×
                                        </button>
                                    </li>
                                ))}
                            </ul>
                        )}
                        {supplementTarget && (
                            <div className="bubao-supplement" data-testid="bubao-supplement-target">
                                <span className="bubao-supplement__label">
                                    {localizeText(
                                        lang,
                                        `Adding to "${supplementTarget.name || supplementTarget.goal}"`,
                                        `正在给「${supplementTarget.name || supplementTarget.goal}」补充`,
                                        `正在給「${supplementTarget.name || supplementTarget.goal}」補充`,
                                    )}
                                </span>
                                <button
                                    type="button"
                                    data-testid="bubao-supplement-cancel"
                                    aria-label={localizeText(lang, "Cancel adding a requirement", "取消补充", "取消補充")}
                                    onClick={() => { setSupplementTarget(null); setDraft(""); }}
                                >
                                    {localizeText(lang, "Cancel", "取消", "取消")}
                                </button>
                            </div>
                        )}
                        {queuedCount > 0 && (
                            <div className="bubao-composer__queued" data-testid="bubao-queued-hint" role="status">
                                {localizeText(
                                    lang,
                                    `Queued ${queuedCount} — sends automatically after the current reply`,
                                    `已排队 ${queuedCount} 条，上一条完成后自动发送`,
                                    `已排隊 ${queuedCount} 條，上一條完成後自動發送`,
                                )}
                            </div>
                        )}
                        <textarea
                            ref={draftRef}
                            data-testid="bubao-draft"
                            value={draft}
                            aria-label={localizeText(lang, "Tell me what to arrange", "跟我说要安排的事", "跟我說要安排的事")}
                            placeholder={localizeText(lang, "Tell me what to arrange (type @ to mention a task)", "跟我说要安排的事（输入 @ 可指定任务）", "跟我說要安排的事（輸入 @ 可指定任務）")}
                            aria-autocomplete="list"
                            aria-expanded={mentionOpen}
                            aria-controls={mentionOpen ? "bubao-mention-listbox" : undefined}
                            aria-activedescendant={mentionOpen && filteredMentionCandidates.length > 0 ? `bubao-mention-option-${Math.min(mentionActiveIndex, filteredMentionCandidates.length - 1)}` : undefined}
                            onChange={onDraftChange}
                            onClick={syncDraftCaret}
                            onKeyUp={syncDraftCaret}
                            onSelect={syncDraftCaret}
                            onBlur={handleDraftBlur}
                            onCompositionStart={textComposition.onCompositionStart}
                            onCompositionEnd={textComposition.onCompositionEnd}
                            onKeyDown={onDraftKey}
                        />
                        <div
                            className={`bubao-composer__actions${hintFits ? "" : " bubao-composer__actions--tight"}`}
                            ref={actionsRef}
                        >
                            <button
                                type="button"
                                className="bubao-composer__tool bubao-composer__tool--icon bubao-composer__tool--attach"
                                data-testid="bubao-file"
                                aria-label={localizeText(lang, "Choose file", "选择文件", "選擇檔案")}
                                title={localizeText(lang, "Choose file", "选择文件", "選擇檔案")}
                                onClick={() => { void pickFiles(); }}
                            >
                                <AssistantInputIcon name="paperclip" size={13} />
                            </button>
                            <button
                                type="button"
                                className="bubao-composer__tool bubao-composer__tool--icon bubao-composer__tool--voice"
                                data-testid="bubao-voice"
                                aria-pressed={voice.state !== "idle"}
                                disabled={voiceDisabled}
                                aria-label={localizeText(lang, "Voice input", "语音输入", "語音輸入")}
                                title={!voice.asrReady
                                    ? localizeText(lang, "Voice input unavailable - enable the ASR model in settings first", "语音输入不可用，请先在设置中启用 ASR 模型", "語音輸入不可用，請先在設定中啟用 ASR 模型")
                                    : voice.state === "listening"
                                        ? localizeText(lang, "Listening - click to stop", "监听中，点击停止", "監聽中，點擊停止")
                                        : voice.state === "transcribing"
                                            ? localizeText(lang, "Transcribing...", "识别中…", "識別中…")
                                            : localizeText(lang, "Voice input (hold to talk)", "语音输入（按住说话）", "語音輸入（按住說話）")}
                                onClick={voiceControls.handleVoiceClick}
                                onPointerDown={voiceControls.handleVoicePointerDown}
                                onPointerUp={voiceControls.finishVoicePointer}
                                onPointerCancel={voiceControls.finishVoicePointer}
                                onPointerLeave={voiceControls.handleVoicePointerLeave}
                                onContextMenu={(event) => event.preventDefault()}
                            >
                                {voice.state === "transcribing" ? (
                                    <span aria-hidden="true" className="bubao-composer__voice-spinner" />
                                ) : voice.state === "listening" ? (
                                    <VoiceLevelVisualizer
                                        onAudioLevelRef={voice.onAudioLevelRef}
                                        isSpeaking={voice.isSpeaking}
                                        themeColor="var(--theme-text-secondary, #5b6b80)"
                                        speakingColor="var(--theme-primary, #2e75cb)"
                                    />
                                ) : (
                                    <AssistantInputIcon name="mic" size={13} />
                                )}
                            </button>
                            {/* 授权档位：与 agent 输入区同构的选择框，跟在左侧语音键后面。 */}
                            <BubaoPermissionModeMenu
                                active
                                lang={lang}
                                choice={permissionChoice}
                                onChange={setBubaoPermissionChoice}
                                theme={theme}
                                themeMode={theme.isDark ? "dark" : "light"}
                                onOpenChange={(openMenu) => { permissionMenuOpenRef.current = openMenu; }}
                            />
                            <span
                                className="bubao-composer__hint"
                                data-bubao-hint="true"
                                style={hintFits ? undefined : { display: "none" }}
                            >
                                {shortcutHint}
                            </span>
                            <span
                                className="bubao-composer__hint-measure-host"
                                aria-hidden="true"
                                data-bubao-hint-measure-host="true"
                            >
                                <span data-bubao-hint-measure="true">{shortcutHint}</span>
                            </span>
                            {/* 这件活跑在哪个模型上：底部动作条里的一粒小 chip，
                                与 agent 输入区同位同形。没挑 = 跟随布宝设置；
                                挑只对下一件活生效 —— 已经在跑的活不换模型。 */}
                            <div className="bubao-model-anchor" ref={modelAnchorRef}>
                                <button
                                    type="button"
                                    className="bubao-model-chip"
                                    data-testid="bubao-model-toggle"
                                    aria-expanded={modelPickOpen}
                                    aria-haspopup="true"
                                    aria-label={localizeText(
                                        lang,
                                        "Choose the model for the next task",
                                        "给下一件活挑个模型",
                                        "給下一件活挑個模型",
                                    )}
                                    title={localizeText(
                                        lang,
                                        defaultModelLabel
                                            ? `The next task runs on ${defaultModelLabel}`
                                            : "The next task follows the default model",
                                        defaultModelLabel
                                            ? `下一件活跑在 ${defaultModelLabel} 上`
                                            : "下一件活跟随默认模型",
                                        defaultModelLabel
                                            ? `下一件活跑在 ${defaultModelLabel} 上`
                                            : "下一件活跟隨預設模型",
                                    )}
                                    onClick={() => setModelPickOpen((open) => !open)}
                                >
                                    <span className="bubao-model-chip__value" data-testid="bubao-model-value">
                                        {defaultModelLabel || localizeText(
                                            lang,
                                            "Follow the default",
                                            "跟随布宝设置",
                                            "跟隨布寶設定",
                                        )}
                                    </span>
                                    <svg
                                        width="7"
                                        height="7"
                                        viewBox="0 0 8 8"
                                        aria-hidden="true"
                                        focusable="false"
                                    >
                                        <path d="M1 3l3 3 3-3" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
                                    </svg>
                                </button>
                            </div>
                            {modelPickOpen && createPortal(
                                <div
                                    ref={modelPanelRef}
                                    className="bubao-model-pick"
                                    data-testid="bubao-model-pick"
                                    // 首帧布局还没量出坐标：先藏住，useLayoutEffect 会在
                                    // 绘制前把 fixed 坐标钉上（侧栏状态区同款）。
                                    style={pickPos ? {
                                        position: "fixed",
                                        left: pickPos.left,
                                        top: pickPos.top == null ? "auto" : pickPos.top,
                                        bottom: pickPos.bottom == null ? "auto" : pickPos.bottom,
                                        maxHeight: pickPos.maxHeight,
                                    } : {
                                        position: "fixed",
                                        left: 0,
                                        top: 0,
                                        visibility: "hidden",
                                        pointerEvents: "none",
                                    }}
                                >
                                    <div className="bubao-model-pick__fields">
                                        <div className="bubao-model-pick__field">
                                            <label className="bubao-model-pick__label" htmlFor="bubao-model-provider">
                                                {localizeText(lang, "Provider", "服务商", "服務商")}
                                            </label>
                                            <select
                                                id="bubao-model-provider"
                                                className="bubao-model-pick__select"
                                                data-testid="bubao-model-provider"
                                                value={modelPick.provider}
                                                onChange={(event) => pickModelProvider(event.target.value)}
                                            >
                                                <option value="">
                                                    {localizeText(lang, "Follow the default", "跟随布宝设置", "跟隨布寶設定")}
                                                </option>
                                                {taskProviders.map((option) => (
                                                    <option key={option.name} value={option.name}>{option.name}</option>
                                                ))}
                                            </select>
                                        </div>
                                        <div className="bubao-model-pick__field">
                                            <label className="bubao-model-pick__label" htmlFor="bubao-model-model">
                                                {localizeText(lang, "Model", "模型", "模型")}
                                            </label>
                                            <select
                                                id="bubao-model-model"
                                                className="bubao-model-pick__select"
                                                data-testid="bubao-model-model"
                                                value={modelPick.model}
                                                disabled={!modelPick.provider}
                                                onChange={(event) => setModelPick((pick) => ({ ...pick, model: event.target.value }))}
                                            >
                                                {/* 没挑服务商时给一句占位 —— 空白禁用框读起来像坏了。
                                                    选了但那个服务商挂了模型列表是另一种话，别说反。 */}
                                                {modelPickModels.length === 0 && (
                                                    <option value="">
                                                        {modelPick.provider
                                                            ? localizeText(lang, "No models for this provider", "该服务商没有可用模型", "該服務商沒有可用模型")
                                                            : localizeText(lang, "Pick a provider first", "先选服务商", "先選服務商")}
                                                    </option>
                                                )}
                                                {modelPickModels.map((item) => (
                                                    <option key={item} value={item}>{item}</option>
                                                ))}
                                            </select>
                                        </div>
                                    </div>
                                    {modelPick.provider && (
                                        <button
                                            type="button"
                                            className="bubao-model-pick__reset"
                                            data-testid="bubao-model-reset"
                                            onClick={() => setModelPick({ provider: "", model: "" })}
                                        >
                                            {localizeText(lang, "Reset to default", "恢复默认", "恢復預設")}
                                        </button>
                                    )}
                                </div>,
                                document.body,
                            )}
                            <button
                                type="button"
                                className="bubao-composer__tool bubao-composer__tool--icon bubao-composer__clear"
                                data-testid="bubao-clear-input"
                                aria-label={localizeText(lang, "Clear input", "清空输入", "清空輸入")}
                                title={localizeText(lang, "Clear input", "清空输入", "清空輸入")}
                                disabled={!draft.trim()}
                                onClick={clearDraft}
                            >
                                <AssistantInputIcon name="eraser" size={13} />
                            </button>
                            <button
                                type="button"
                                className="bubao-composer__send"
                                data-testid="bubao-send"
                                aria-label={working && (draft.trim() || attached.length > 0)
                                    ? localizeText(lang, "Queue message", "排队发送", "排隊傳送")
                                    : localizeText(lang, "Send", "发送", "傳送")}
                                title={working && (draft.trim() || attached.length > 0)
                                    ? localizeText(lang, "Queue message (Enter)", "排队发送 (Enter)", "排隊傳送 (Enter)")
                                    : hintFits
                                        ? localizeText(lang, "Send (Enter)", "发送 (Enter)", "傳送 (Enter)")
                                        : shortcutHint}
                                disabled={(!draft.trim() && attached.length === 0) || pending != null}
                                onClick={() => { void send(); }}
                            >
                                {working && !draft.trim() && attached.length === 0
                                    ? <span className="bubao-send-spinner" aria-hidden="true" />
                                    : <AssistantInputIcon name="cornerDownLeft" size={13} />}
                            </button>
                        </div>
                        {voice.error && (
                            <span className="bubao-composer__voice-error" role="status" title={voice.error}>
                                {voice.error}
                            </span>
                        )}
                    </div>
                </div>
                {/* 聊天列与任务栏之间的分隔线：拖动调宽，双击恢复默认。网格
                    位置把它钉在任务栏那一列的左缘，从顶部条一直盖到工作台
                    底缘 —— 顶部条已经是两段各自为政（聊天段 | 任务段），
                    中缝贯通才好抓。 */}
                <div
                    ref={boardSplitterRef}
                    className="bubao-board-resize"
                    data-testid="bubao-board-resize"
                    data-resizing={isBoardResizing ? "true" : "false"}
                    role="separator"
                    aria-orientation="vertical"
                    aria-valuemin={BUBAO_BOARD_MIN_WIDTH}
                    aria-valuemax={BUBAO_BOARD_MAX_WIDTH}
                    aria-valuenow={boardWidthNow}
                    aria-label={localizeText(lang, "Resize task board", "调整任务栏宽度", "調整任務欄寬度")}
                    title={localizeText(
                        lang,
                        "Drag to resize · double-click to reset",
                        "拖动调整宽度 · 双击恢复默认",
                        "拖動調整寬度 · 雙擊恢復預設",
                    )}
                    tabIndex={0}
                    onPointerDown={(event) => {
                        beginBoardResize(event);
                        event.currentTarget.setPointerCapture?.(event.pointerId);
                    }}
                    onMouseDown={(event) => {
                        // PointerEvent 不可用的环境（旧内核/jsdom）退回鼠标事件。
                        if (typeof window.PointerEvent === "undefined") beginBoardResize(event);
                    }}
                    onDoubleClick={(event) => {
                        event.preventDefault();
                        setBoardWidth(null);
                    }}
                    onKeyDown={(event) => {
                        if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
                            event.preventDefault();
                            stepBoardWidth(boardWidthNow + (event.key === "ArrowLeft" ? 16 : -16));
                        } else if (event.key === "Home" || event.key === "End") {
                            event.preventDefault();
                            stepBoardWidth(event.key === "Home" ? BUBAO_BOARD_MIN_WIDTH : BUBAO_BOARD_MAX_WIDTH);
                        } else if (event.key === "Enter") {
                            event.preventDefault();
                            setBoardWidth(null);
                        }
                    }}
                />
                <BubaoBoardPanel
                    lang={lang}
                    rows={board}
                    catalog={catalog}
                    livePaths={livePaths}
                    savedPet={savedPet}
                    onActivate={handleBoardActivate}
                    onRemove={handleBoardRemove}
                    onSupplement={handleBoardSupplement}
                    onFocusThread={handleBoardFocusThread}
                    headerExtra={boardHeaderExtra}
                    headerBarProps={boardHeaderBarProps}
                />
            </section>
            {orchestrationOpen && (
                <div
                    className="bubao-confirm"
                    role="dialog"
                    aria-modal="true"
                    aria-label="布宝多任务指挥舱"
                    onClick={() => setOrchestrationOpen(false)}
                    onKeyDown={(event) => {
                        if (event.key === "Escape") {
                            event.stopPropagation();
                            setOrchestrationOpen(false);
                        }
                    }}
                >
                    <div className="bubao-confirm__card bubao-orchestration-modal" onClick={(event) => event.stopPropagation()}>
                        <BubaoOrchestrationPanel
                            rows={orchestrationRows}
                            onSelectTask={(projectPath) => {
                                const task = board.find((item) => item.projectPath === projectPath);
                                setOrchestrationOpen(false);
                                if (task) handleBoardFocusThread(task);
                            }}
                            onStopTask={(projectPath) => {
                                const task = board.find((item) => item.projectPath === projectPath);
                                if (task) void handleBoardRemove(task);
                            }}
                        />
                        <div className="bubao-confirm__actions">
                            <button type="button" onClick={() => setOrchestrationOpen(false)}>关闭</button>
                        </div>
                    </div>
                </div>
            )}
            {pending && (
                <div
                    className="bubao-confirm"
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="bubao-confirm-question"
                    onClick={cancel}
                    onKeyDown={trapConfirmFocus}
                >
                    <div className="bubao-confirm__card" onClick={(event) => event.stopPropagation()}>
                        <p id="bubao-confirm-question">{pending.confirmQuestion || pending.reply}</p>
                        {pending.subtasks && pending.subtasks.length > 0 && (
                            <ul className="bubao-confirm__pieces" data-testid="bubao-breakdown-pieces">
                                {pending.subtasks.map((piece) => (
                                    <li key={piece.name} data-testid="bubao-breakdown-piece">
                                        <span className="bubao-confirm__piece-name">{piece.name}</span>
                                        <span className="bubao-confirm__piece-goal">{piece.goal}</span>
                                        {piece.deliverable && (
                                            <span className="bubao-confirm__piece-product">{piece.deliverable}</span>
                                        )}
                                    </li>
                                ))}
                            </ul>
                        )}
                        {pending.dispatch && (
                            <div className="bubao-confirm__dispatch" data-testid="bubao-dispatch-plan">
                                {pending.dispatch.findings.length > 0 && (
                                    <div className="bubao-confirm__section">
                                        <div className="bubao-confirm__section-label">
                                            {localizeText(lang, "Findings", "现状判断", "現狀判斷")}
                                        </div>
                                        <ul className="bubao-confirm__pieces" data-testid="bubao-dispatch-findings">
                                            {pending.dispatch.findings.map((finding, index) => (
                                                <li key={`${finding.scope || "整体"}-${index}`} data-testid="bubao-dispatch-finding">
                                                    {finding.scope ? `${finding.scope}：` : ""}{finding.note}
                                                </li>
                                            ))}
                                        </ul>
                                    </div>
                                )}
                                {pending.dispatch.newTasks.length > 0 && (
                                    <div className="bubao-confirm__section">
                                        <div className="bubao-confirm__section-label">
                                            {localizeText(lang, "New tasks", "新建任务", "新建任務")}
                                        </div>
                                        <ul className="bubao-confirm__pieces" data-testid="bubao-dispatch-new-tasks">
                                            {pending.dispatch.newTasks.map((task) => (
                                                <li key={task.name} data-testid="bubao-dispatch-new-task">
                                                    <span className="bubao-confirm__piece-name">{task.name}</span>
                                                    <span className="bubao-confirm__piece-goal">
                                                        {task.goal}
                                                        {task.project ? ` · ${task.project}` : ""}
                                                    </span>
                                                </li>
                                            ))}
                                        </ul>
                                    </div>
                                )}
                                {pending.dispatch.adjustments.length > 0 && (
                                    <div className="bubao-confirm__section">
                                        <div className="bubao-confirm__section-label">
                                            {localizeText(lang, "Adjustments", "调整已有任务", "調整已有任務")}
                                        </div>
                                        <ul className="bubao-confirm__pieces" data-testid="bubao-dispatch-adjustments">
                                            {pending.dispatch.adjustments.map((adjustment) => (
                                                <li key={`${adjustment.task}-${adjustment.command}`} data-testid="bubao-dispatch-adjustment">
                                                    <span className="bubao-confirm__piece-name">{adjustment.task}</span>
                                                    <span className="bubao-confirm__piece-goal">{adjustment.command}</span>
                                                </li>
                                            ))}
                                        </ul>
                                    </div>
                                )}
                            </div>
                        )}
                        <div className="bubao-confirm__actions">
                            <button type="button" ref={cancelBtnRef} data-testid="bubao-cancel" onClick={cancel}>
                                {localizeText(lang, "Cancel", "取消", "取消")}
                            </button>
                            <button type="button" ref={confirmBtnRef} data-testid="bubao-confirm" onClick={() => { void confirm(); }}>
                                {localizeText(lang, "Confirm", "确认", "確認")}
                            </button>
                        </div>
                    </div>
                </div>
            )}
            {historyOpen ? <BubaoHistoryDialog lang={lang} theme={theme} onClose={closeHistory} /> : null}
            {sessionsOpen ? <BubaoSessionsDialog lang={lang} theme={theme} onClose={() => setSessionsOpen(false)} /> : null}
        </div>
    );
}

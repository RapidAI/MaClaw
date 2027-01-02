import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react';
import { DesktopBotOptionChips } from './DesktopBotOptionChips';
import { DesktopBotInquiryCard, askUserAllowsMultiple, extractHostAskOptions } from './DesktopBotInquiryCard';
import { DesktopBotOnboardingCard } from './DesktopBotOnboardingCard';
import { DesktopBotMaterialChips, DesktopBotMaterialStrip } from './DesktopBotMaterialStrip';
import { isBareHostCompletionStamp } from './visibleDesktopTurn';
import { desktopBotMessageTimestampMs, formatChatTimeDivider, shouldShowChatTimeDivider } from './chatTimeDivider';
import { MATERIAL_HARD_MAX_BYTES, MATERIAL_MAX_BYTES, formatMaterialSize, isMaterialImage, materialLimitBytes, materialUploadId, splitMaterials, uploadMaterial, withMaterials, type MaterialItem } from './desktopBotMaterials';
import { createPortal } from 'react-dom';
import { Z } from '../ui/zIndex';
import { useDialog } from '../CustomDialog';
import { BrowserOpenURL, EventsOn } from '../../../wailsjs/runtime';
import { EVENT_DESKTOP_STAGE_CLOSED } from '../../constants/events';
import {
    askFrom,
    askKeepsTurn,
    attachedFiles,
    bindDesktopBotResultStore,
    clientMessageIDFrom,
    confirmDesktopBotDeliveryIfPersisted,
    desktopBotRecentChat,
    handleDesktopBotReport,
    handleDesktopBotResult,
    handleDesktopBotView,
    attachmentIdsFrom,
    imagesFrom,
    reportDesktopBotCrossResult,
    responseText,
    runIDFrom,
    runWasInterrupted,
    screenOf,
    sentenceForTurn,
    setDesktopBotResultLang,
    shotPathsFrom,
    turnHasVisibleResult,
    type DesktopBotScreenEvent as ScreenEvent,
} from './desktopBotResultStore';
export {
    handleDesktopBotReport,
    handleDesktopBotResult,
    handleDesktopBotSupplementState,
    handleDesktopBotView,
    runWasInterrupted,
} from './desktopBotResultStore';
import { desktopPictureURL, directPictureGaveUp } from './directDesktop';
import type { ChatInteractionDecision, ChatDesktopOpen } from './chatInteractionCard';
import { HubConnectionBadge } from './HubConnectionBadge';
import { normalizeSidebarHubCredits } from '../../utils/sidebarHubCredits';
import { openLLMProviderManagement, openSettingsTab } from '../../utils/settingsNavigation';
import { startVisibleInterval } from '../../utils/visibleInterval';
import {
    ArmDesktopBotSchedule,
    ArmDesktopBotAdmitCancel,
    ArmDesktopBotAdmitPause,
    LogFrontendDiagnostic,
    CreateDesktopBot,
    CreateDesktopBotWithComputer,
    CreateDesktopBotWithComputerChoice,
    CreateDesktopBotWithKind,
    GetDesktopBotQuota,
    GetDesktopEnvComputers,
    CancelDesktopBotRun,
    PauseDesktopBotRun,
    CancelDesktopBotCommitment,
    CompleteDesktopBotCommitment,
    CancelDesktopBotQueueItem,
    PauseDesktopBotCommitment,
    ResumeDesktopBotCommitment,
    PauseDesktopBotSchedule,
    ResumeDesktopBotSchedule,
    AnswerDesktopBotCommitment,
    ReprioritizeDesktopBotCommitment,
    AppendDesktopBotSupplement,
    UploadDesktopBotMaterialChunk,
    GetBotUploadLimit,
    DeleteDesktopBot,
    DeleteDesktopBotSchedule,
    GetDesktopBotScreen,
    GetHubConnectionState,
    HandBackDesktopBot,
    SetDesktopBotDesktopMode,
    FillBotSecret,
    GetActiveDesktopRuns,
    GetDesktopBotBusy,
    GetDesktopBotSupplements,
    GetDesktopBotLLM,
    SyncDesktopBotLLM,
    GetDesktopProxyMode,
    GetBotNetwork,
    GetDesktopComputer,
    RestartDesktopComputer,
    ResetDesktopComputer,
    GetHubLLMServiceStatus,
    GetMaclawLLMProfilePanelState,
    GetMaclawLLMProviders,
    ArmDesktopBotCrossRun,
    ClaimDesktopBotCrossStart,
    ApproveDesktopBotCrossNote,
    RejectDesktopBotCrossNote,
    GetBotControlMode,
    SetBotControlMode,
    ListDesktopBots,
    ListDesktopNodes,
    ListBotRuntimeNodes,
    GetSelfDesktopServices,
    LoadDesktopBotOrder,
    SaveDesktopBotOrder,
    ClearDesktopBotOrder,
    ListDesktopBotSchedules,
    ListDesktopBotTasks,
    ListDesktopBotActiveRuns,
    ListDesktopBotSSHState,
    CloseDesktopBotSSHSession,
    KillDesktopBotSSHBackgroundTask,
    PostDesktopBotCross,
    PullDesktopBotCrossNotes,
    PullDesktopBotFeed,
    FetchDesktopBotMailFile,
    GetDesktopBotRunOutput,
    SetDesktopBotPrimary,
    PersistDesktopBotPreference,
    QueryDesktopBotTaskStatus,
    RecallBotSecret,
    ReleaseDesktopBotWatch,
    RefreshHubLLMServiceStatus,
    RenameDesktopBot,
    SetDesktopBotAppearance,
    SaveDesktopBotLLM,
    SaveDesktopProxyMode,
    SaveBotNetwork,
    OpenFileOrShowInFolder,
    FetchDesktopBotAttachment,
    FetchDesktopBotContainerFile,
    ReadDesktopBotShot,
    RefetchDesktopBotRunImage,
    SaveBotSecret,
    StageDesktopBotSecret,
    SendDesktopBotTaskTo,
    RelaunchDesktopBotOutbox,
    DesktopBotOutboxSnapshot,
    DesktopBotSetOutboxStatus,
    MarkDesktopBotOutboxFailed,
    ShowItemInFolder,
    SetDesktopBotControl,
    SubmitDesktopBotInteraction,
    OpenDesktopBotInteraction,
    GetDesktopEnvStatus,
    DesktopBotIOSSimulatorFrameFor,
    DesktopBotIOSSimulatorInput,
    DesktopBotIOSSimulatorRelease,
    WatchDesktopBot,
    WakeDesktopBot,
} from '../../../wailsjs/go/main/App';
import { DESKTOP_BOT_LATE_ACK_BUDGET_MS, bindAckCommand, desktopBotAck, desktopBotFoldFallback, desktopBotWithFoldHead, desktopBotIsPlaceholderAck, desktopBotLine, desktopBotNeutralAck, desktopBotStoppingLine, desktopBotUnderstandingLabel, desktopBotVariedFallback, firstAckCommandKeys, landFirstAck, releaseSettledAckCommands, type DesktopBotAckContext, type DesktopBotStatusPayload } from './desktopBotAck';
import { extractDesktopBotAuthRequest } from './desktopBotAuthCard';
import { splitMaterials as splitAckMaterials } from './desktopBotMaterials';
import { continueSessionForSend, desktopThreadOf, routedLine } from './desktopContinueSession';
import { desktopModeOf, effectiveScreenPick, mineScreenURL, sameDesktopScreen, screenNeedsOwnHold, screenPictureFallback, shownScreenURL, withSavedScreenMode, type BotScreen } from './desktopScreens';
import { applyWatchResult, desktopDeviceTabOf, disconnectBot, isAndroidDesktopType, pictureFromWatch } from './desktopViewState';
import { RETURNED_HANDOFF_GRACE_MS, handoffResultAsksAgain, isMachineAttention, returnedHandoffLive, returnedHandoffVerdict, trailingSayAsksTakeover, visibleDesktopText, watchMayRevokeGrant, type HandoffReport, type ReturnedHandoff } from './desktopHandoff';
import { desktopStreamPageURL, desktopStreamWidthForSurface, desktopStreamWidthOverride, desktopViewerFor, desktopViewerSrc, h264FrameSrc, loadDesktopViewer, saveDesktopViewer, type DesktopViewer } from './desktopViewer';
import { DesktopBotAndroidScreen, IOS_SIM_FRAME_POLL_MS, IOS_SIM_FRAME_SLOW_MS } from './DesktopBotAndroidScreen';
import { DesktopBotH264Player } from './DesktopBotH264Player';
import { wakeFailureReason } from './desktopWake';
import { subscribeTeammateWakeReplies, takeTeammateWakeReplies } from './teammateWakeInbox';
import {
    appendDesktopBotReport,
    DESKTOP_BOT_NOT_PRIMARY,
    desktopBotAdmittingSentence,
    desktopBotActivityText,
    desktopBotAskingLabel,
    desktopBotCrossTargetText,
    desktopBotNoteConfirm,
    desktopBotWirePhase,
    desktopAckWorthSaying,
    desktopAckOwedOnDispatch,
    desktopBotHubStartedText,
    desktopBotDelegationDrawn,
    desktopBotReportFeedText,
    desktopBotServerRunText,
    desktopBotNoticeSeen,
    markDesktopBotNotice,
    rememberDesktopBotCrossRun,
    desktopBotQueuedSentence,
    desktopBotLocalControl,
    desktopBotPauseAskSentence,
    desktopFalseStopClaim,
    desktopBotRunningSentence,
    desktopBotStatusUnreachableSentence,
    desktopBotStopFailedSentence,
    desktopBotStopIdleSentence,
    desktopBotStoppedSentence,
    desktopBotTypedConfirmSentence,
    desktopBotWaitingSentence,
    desktopBotWorkingLabel,
    desktopTaskStep,
    foldPlanConfirmation,
    forgetBotPersona,
    clearLiveBotTurn,
    messagesForBot,
    isDesktopBotClearCommand,
    clearedBotMessages,
    desktopBotOnboardingPhase,
    desktopCreditReadout,
    formatDesktopCredit,
    messageNeedsComputerTakeover,
    messageHoldsTheComputer,
    type DesktopCreditReadout,
    type DesktopBotOnboardingPhase,
    forgetDesktopBotOnboarding,
    markDesktopBotOnboarding,
    noteLiveBotTurn,
    personaForBot,
    personasForUser,
    saveBotPersona,
    botMessageStartedAt,
    pendingBotReplyIsStale,
    orphanedPendingReply,
    sideNote,
    userRequestBefore,

    BOT_CONFIRM_TASK,
    protocolControl,
    desktopBotControlText,
    stripConfirmedOrderLead,
    BOT_RETURN_TASK,
    saveBotMessages,
    applySupplementOutcomes,
    type BotPhase,
    type DesktopBot,
    type DesktopBotNoticeBot,
    type DesktopBotFile,
    type DesktopBotMessage,
    type DesktopBotNoReading,
    type DesktopBotDelivery,
    desktopBotDeliveryFromOutbox,
} from './desktopBots';
import { botWindowIsForeground, setBotWindowForeground, subscribeBotUnread, unreadBotReplyCounts, unreadSnapshotFor, watchBotReplies } from './botUnread';
import { dismissNoticeKeys, pickPendingAskNotice, playDesktopBotAttentionChime, pruneResolvedNoticeKeys, type PendingAskNotice } from './desktopBotAttentionNotice';
import { applyBotOrder, botOrderIds, dropIndexForPointer, moveBotToIndex, sameBotOrder, sortBotsByName } from './desktopBotOrder';
import { desktopBotCorrectAttachClaim } from './desktopBotDelivery';
import { activeRunsOccupy, botBusyPhase, reattachStalePending, turnRetiredByHub, TURN_GONE_GRACE_MS } from './desktopBotBusy';
import { BotChipContext, BotMessageBody, botMessageIsStructured, splitBotBeats } from './botMessageBody';
import { classifyBotPath, guiPathsFromMessages } from './desktopPathOrigin';
import { DesktopPictureMissing } from './DesktopPictureMissing';
import { BotFeedGroup, BotFeedLine, botFeedLineOf, botFeedSummary, groupBotFeedTranscript } from './botFeedLine';
import { botChatIsNearBottom, botChatLogStamp, pinBotChatToBottom } from './botChatScroll';
import { BOT_SYNCED_EVENT, noteDesktopBotCleared } from './desktopBotSync';
import { DesktopBotComposer } from './DesktopBotComposer';
import { DesktopBotTaskConfirm, taskAskFingerprint } from './DesktopBotTaskConfirm';
import { BotEditDialog } from './BotEditDialog';
import { BotAvatar } from './BotAvatar';
import { appearancesForUser, botNameTaken, captureBotLookRevisions, defaultAppearance, hubAppearance, hydrateBotLooks, looksToMigrate, markLookMigrated, mergeLooks, nextAppearance, nextBotTitle, saveBotAppearance, storeHubLooks, type BotAppearance } from './botAppearance';
import { BotLLMSettingsDialog, type BotLLMProviderOption, type BotLLMRolesSetting, type BotLLMRoleSetting, type BotLLMSettingsSubmit } from './BotLLMSettingsDialog';
import { applyMBotDefaultPrefill, type MBotPanelProviderSummary, type MBotProfileDefaultSummary } from './botLLMDefaultPrefill';
import { BotComputerSettingsDialog, type DesktopComputerAction, type DesktopComputerResetKind, type DesktopComputerState } from './BotComputerSettingsDialog';
import { BotDesktopNodesDialog } from './BotDesktopNodesDialog';
import { BotStyleDialog } from './BotStyleDialog';
import { BotLocalAccessSettingsDialog } from './BotLocalAccessSettingsDialog';
import { BotCapabilitySettingsDialog } from './BotCapabilitySettingsDialog';
import { consumeBotCapabilityReturn } from '../../utils/botCapabilityNavigation';
import { DesktopBotRelayFiles } from './DesktopBotRelayFiles';
import { DesktopBotProjectNotes } from './DesktopBotProjectNotes';
import { BotNetworkSettingsDialog, BotSettingsTabs, BotSubTabs, type BotSettingsTab, type BotNetworkRouteValue, type BotNetworkState, type DesktopProxyModeState, type DesktopProxyModeValue } from './BotNetworkSettingsDialog';
import { BotVoiceSettingsDialog } from './BotVoiceSettingsDialog';
import { BotMotionSettingsDialog } from './BotMotionSettingsDialog';
import { BotNotificationSettingsDialog } from './BotNotificationSettingsDialog';
import { BotExperienceSettingsDialog } from './BotExperienceSettingsDialog';
import { BotPermissionSettingsDialog } from './BotPermissionSettingsDialog';
import { BotIMSettingsDialog } from './BotIMSettingsDialog';
import { BotFriendsSettingsDialog } from './BotFriendsSettingsDialog';
import { BotSearchEngineSettingsDialog } from './BotSearchEngineSettingsDialog';
import { BotKnowledgeSettingsDialog } from './BotKnowledgeSettingsDialog';
import { TaskResultArtifacts } from '../ai/assistantTaskArtifacts';
import { BotArtifactTable, BotFileArtifactCard } from './BotFileArtifactCard';
import { artifactFileSizes, collectBotArtifacts, ensureSaidFilePath, saveDesktopDeliveredFile, type BotArtifactRow } from './botFileArtifacts';
import { BotFilePreview } from './BotFilePreview';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useBotCollab } from './collab/useBotCollab';
import { BotCollabStatus } from './collab/BotCollabStatus';
import { BotCollabDesktopPanel } from './collab/BotCollabDesktopPanel';
import { ownerDisconnectBotCollabDesktops, type ActiveCollabDesktopViewer } from './collab/botCollabDesktop';
import { BotSaidInline, DesktopBotProcessChip, saidFileIsImage } from './collab/BotSaidInline';
import { BotRoomsDialog } from './collab/BotRoomsDialog';
import {
    BOT_COLLAB_GROUP_PREVIEW_LIMIT,
    collabDisplayTitle,
    defaultBotCollabChatApi,
    groupBotCollabThreads,
    type BotCollabThread,
} from './collab/botCollabChat';
import {
    BotCollabThreadChat,
    collabBotLook,
    collabDirectionLabel,
    collabReadOnlyLabel,
} from './collab/BotCollabChatDialog';
import { applyBotProcessLines, applyBotStatusLine, applyRunScopedText, desktopBotProcessLinesOf, placeChatSays, saidForChat, shownDesktopBotActivity, type BotProcessBucket } from './collab/botCollab';
import { useSaidUnread } from './collab/useSaidUnread';
import { useOptionalToast } from '../Toast';
import { noteDesktopBotRooms } from './desktopBotHeaderBridge';
import './DesktopBotWorkspace.css';
import { DemoSkillPanel } from './DemoSkillPanel';
import { isChineseLang, isTraditionalLang, localizeText, normalizeLang } from '../../i18n';
import { botsMn } from '../../i18n/mnBots';



// Upper bound on the number of checks: two minutes covers a slow admit
// before the watch gives up. The cadence between checks is not fixed — see
// desktopStopWatchDelay.
const DESKTOP_STOP_WATCH_TRIES = 800;
// The same two-minute window, kept as wall clock so the tail can back off
// without stretching the watch.
const DESKTOP_STOP_WATCH_WINDOW_MS = 120_000;
// The first checks keep the old 150 ms cadence: a run that stops right away
// is confirmed exactly as fast as before. Past that the tail backs off,
// because the Wails round trip — not the timer — is what this watch costs.
const DESKTOP_STOP_WATCH_FAST_TRIES = 20;
const DESKTOP_STOP_WATCH_FAST_MS = 150;
const DESKTOP_STOP_WATCH_BACKOFF_MS = [300, 600, 1200];

// desktopStopWatchDelay returns the delay before the next check. The fast
// phase is the old flat interval; the tail grows to one second, which is
// still far finer than the watch needs once the stop has been asked for.
function desktopStopWatchDelay(checksSoFar: number): number {
    if (checksSoFar < DESKTOP_STOP_WATCH_FAST_TRIES) return DESKTOP_STOP_WATCH_FAST_MS;
    const step = checksSoFar - DESKTOP_STOP_WATCH_FAST_TRIES;
    const idx = Math.min(Math.floor(step / 4), DESKTOP_STOP_WATCH_BACKOFF_MS.length - 1);
    return DESKTOP_STOP_WATCH_BACKOFF_MS[idx];
}

// noVNC copies the query value straight onto viewOnly. The string "0" is
// truthy there, so an empty value is what forces the keyboard and pointer on.
function ScreenExpandIcon() {
    return (
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
            <path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M9 4H4v5M15 4h5v5M20 15v5h-5M4 15v5h5" />
        </svg>
    );
}

function ScreenRestoreIcon() {
    return (
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
            <path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M9 4v5H4M15 4v5h5M20 15h-5v5M4 15h5v5" />
        </svg>
    );
}

function SharedDesktopIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
            <rect x="1.5" y="2.5" width="13" height="8.5" rx="1.4" fill="none" stroke="currentColor" strokeWidth="1.3" />
            <path d="M5.5 13.5h5M8 11v2.5" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        </svg>
    );
}

function ScreenWatchIcon() {
    return (
        <svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true">
            <path fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" d="M2.5 12s3.5-6.5 9.5-6.5S21.5 12 21.5 12s-3.5 6.5-9.5 6.5S2.5 12 2.5 12Z" />
            <circle cx="12" cy="12" r="2.6" fill="none" stroke="currentColor" strokeWidth="1.8" />
        </svg>
    );
}

function ScreenControlIcon() {
    return (
        <svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true">
            <path fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" d="M6.5 3.8 18.6 12.2l-6.5.9-2.9 6.2Z" />
        </svg>
    );
}

// The caption under a phone/tablet picture names whose screen this is. It
// needs a shape of its own: next to the mode pills a bare line of small
// muted text reads as one more control.
function ScreenCaptionIcon() {
    return (
        <svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true">
            <rect x="2" y="3" width="12" height="10" rx="1.8" fill="none" stroke="currentColor" strokeWidth="1.3" />
        </svg>
    );
}

function SSHServerIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
            <g fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round">
                <rect x="2" y="2.5" width="12" height="4.6" rx="1.2" />
                <rect x="2" y="8.9" width="12" height="4.6" rx="1.2" />
                <path d="M4.4 4.8h.01M4.4 11.2h.01" strokeWidth="1.7" />
            </g>
        </svg>
    );
}

function SSHTerminalIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
            <g fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round">
                <rect x="1.8" y="2.5" width="12.4" height="11" rx="1.6" />
                <path d="m4.6 6 2.2 2-2.2 2M8.6 10.2h2.8" />
            </g>
        </svg>
    );
}

// Status glyph set for the task card: the leading tile and the icon action
// buttons share the same 16×16 line style as the SSH icons above.
const TASK_ICON_PROPS = {
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.3,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
};

function TaskPlayIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <path {...TASK_ICON_PROPS} d="M5.4 3.6c0-.5.55-.8.97-.53l7.06 4.4a.63.63 0 0 1 0 1.06l-7.06 4.4a.63.63 0 0 1-.97-.53V3.6Z" />
        </svg>
    );
}

function TaskPauseIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <path {...TASK_ICON_PROPS} d="M5.4 3.4v9.2M10.6 3.4v9.2" strokeWidth="1.6" />
        </svg>
    );
}

function TaskStopIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <rect x="3.6" y="3.6" width="8.8" height="8.8" rx="1.6" {...TASK_ICON_PROPS} />
        </svg>
    );
}

function TaskPriorityIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <g {...TASK_ICON_PROPS}>
                <path d="M8 13.2V3.2m0 0L4.8 6.4M8 3.2l3.2 3.2" />
                <path d="M3 13.2h10" strokeWidth="1.1" opacity="0.55" />
            </g>
        </svg>
    );
}

function TaskClockIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <g {...TASK_ICON_PROPS}>
                <circle cx="8" cy="8" r="5.6" />
                <path d="M8 5.2V8l2.2 1.6" />
            </g>
        </svg>
    );
}

function TaskAlertIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <g {...TASK_ICON_PROPS}>
                <path d="M6.9 2.8a1.26 1.26 0 0 1 2.2 0l4.5 8.5A1.2 1.2 0 0 1 12.6 13H3.4a1.2 1.2 0 0 1-1-1.7l4.5-8.5Z" />
                <path d="M8 5.8v3M8 10.6h.01" strokeWidth="1.5" />
            </g>
        </svg>
    );
}

function TaskAnswerIcon() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <g {...TASK_ICON_PROPS}>
                <path d="M2.6 8a5.4 5.4 0 1 1 2.3 4.42L2.7 13.2l.83-2.34A5.37 5.37 0 0 1 2.6 8Z" />
                <path d="M5.6 7h4.8M5.6 9.2h2.8" strokeWidth="1.1" opacity="0.65" />
            </g>
        </svg>
    );
}

// Line drawing of a sleeping device: a computer, a tablet, or a phone. The
// screen stroke draws and fades; the Z marks draw on and drift up. Clicking
// it wakes the device. Z lengths are 52, 39, and 26 (3-4-5 strokes). The
// screen line is 68. The Z marks sit to the right of the bezel so they do
// not cross it. The tablet and phone variants replace the laptop deck with
// a portrait slab and a home button; their screen line carries
// pathLength=68 so the breath draw keeps the same dash timing (dasharray 68
// in the CSS) at any real length.
const SLEEP_ART_VIEWBOX = '0 0 200 128';
const SLEEP_ART_PROPS = {
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.6,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
    'aria-hidden': true,
    focusable: false,
};

// The drifting Z marks are shared by every device variant.
function SleepZMarks() {
    return (
        <>
            <g className="desktop-bot-sleep__z desktop-bot-sleep__z--1">
                <path d="M146 44h16l-16 12h16" />
            </g>
            <g className="desktop-bot-sleep__z desktop-bot-sleep__z--2">
                <path d="M164 28h12l-12 9h12" />
            </g>
            <g className="desktop-bot-sleep__z desktop-bot-sleep__z--3">
                <path d="M178 14h8l-8 6h8" />
            </g>
        </>
    );
}

function SleepArtSvg({ variant, children }: { variant?: 'tablet' | 'phone'; children: ReactNode }) {
    return (
        <svg
            className={'desktop-bot-sleep__art' + (variant ? ` desktop-bot-sleep__art--${variant}` : '')}
            viewBox={SLEEP_ART_VIEWBOX}
            {...SLEEP_ART_PROPS}
        >
            <g className="desktop-bot-sleep__machine">{children}</g>
            <SleepZMarks />
        </svg>
    );
}

function ComputerSleepScene() {
    return (
        <SleepArtSvg>
            <rect x="36" y="48" width="104" height="52" rx="6" />
            <path className="desktop-bot-sleep__breath" d="M54 74h68" />
            <path className="desktop-bot-sleep__deck" d="M24 103H152L160 120H16z" />
        </SleepArtSvg>
    );
}

function TabletSleepScene() {
    return (
        <SleepArtSvg variant="tablet">
            <rect x="58" y="30" width="84" height="88" rx="8" />
            <circle className="desktop-bot-sleep__home" cx="100" cy="110" r="3" />
            <path className="desktop-bot-sleep__breath" pathLength={68} d="M66 64h68" />
        </SleepArtSvg>
    );
}

function PhoneSleepScene() {
    return (
        <SleepArtSvg variant="phone">
            <rect x="70" y="24" width="60" height="100" rx="9" />
            <circle className="desktop-bot-sleep__home" cx="100" cy="115" r="2.5" />
            <path className="desktop-bot-sleep__breath" pathLength={68} d="M78 62h44" />
        </SleepArtSvg>
    );
}

// The sleeping line drawing follows the bot's device class.
function SleepSceneFor(deviceTab: 'computer' | 'phone' | 'tablet') {
    if (deviceTab === 'tablet') return <TabletSleepScene />;
    if (deviceTab === 'phone') return <PhoneSleepScene />;
    return <ComputerSleepScene />;
}

function CreditMark() {
    return (
        <svg className="desktop-bot-workspace__credit-mark" viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" focusable="false">
            <circle cx="8" cy="8" r="5.15" fill="none" stroke="currentColor" strokeWidth="1.3" />
            <path d="M8 5.2v5.6" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        </svg>
    );
}

function CreditTopUpIcon() {
    return (
        <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false">
            <path d="M8 3.25v9.5M3.25 8h9.5" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
        </svg>
    );
}

// A chip with one pin per side and a star. It marks a model this person brought.
function CustomModelIcon() {
    return (
        <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" focusable="false">
            <rect x="7" y="7" width="10" height="10" rx="2.2" fill="none" stroke="currentColor" strokeWidth="1.7" />
            <path fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" d="M12 7V3.75M12 20.25V17M7 12H3.75M20.25 12H17" />
            <path fill="currentColor" d="M12 8.8 12.7 11.3 15.2 12 12.7 12.7 12 15.2 11.3 12.7 8.8 12 11.3 11.3Z" />
        </svg>
    );
}

function customModelDetail(choice: { name?: string; model?: string } | null | undefined): string {
    const name = String(choice?.name ?? '').trim();
    const model = String(choice?.model ?? '').trim();
    if (!name || !model || name === model) return name || model;
    return `${name} · ${model}`;
}

function modelRouteFrom(choice: { mode?: string; choice?: string; name?: string; model?: string } | null | undefined): { route: 'default' | 'custom'; detail: string } {
    const mode = choice?.choice || choice?.mode;
    if (mode !== 'custom') return { route: 'default', detail: '' };
    return { route: 'custom', detail: customModelDetail(choice) };
}

function roleSettingFrom(raw: unknown): BotLLMRoleSetting {
    const role = raw && typeof raw === 'object' ? raw as Record<string, unknown> : {};
    const text = (lower: string, upper: string) => {
        const value = role[lower] ?? role[upper];
        return typeof value === 'string' ? value.trim() : '';
    };
    return {
        unused: role.unused === true || role.Unused === true,
        official: role.official === true || role.Official === true,
        inherit: role.inherit === true || role.Inherit === true,
        name: text('name', 'Name'),
        url: text('url', 'URL'),
        model: text('model', 'Model'),
        protocol: text('protocol', 'Protocol'),
        wireAPI: text('wire_api', 'WireAPI'),
    };
}

function localRolesFromChoice(choice: { local_roles?: unknown; LocalRoles?: unknown } | null | undefined): BotLLMRolesSetting | null {
    return rolesFromBotLLM({ roles: choice?.local_roles ?? choice?.LocalRoles });
}

function installedDesktopNode(node: { node_id?: string; registered?: boolean; status?: string } | null | undefined): boolean {
    if (!node) return false;
    return !!(node.node_id || node.registered || node.status === 'ready' || node.status === 'imported');
}

function intranetDesktopWhere(node: { mode?: string; host?: string; port?: number; user?: string; name?: string } | null | undefined): string {
    if (!node) return '';
    if (node.mode === 'ssh' && node.host) {
        const port = node.port && node.port !== 22 ? `:${node.port}` : '';
        return `${node.user || ''}@${node.host}${port}`.replace(/^@/, '');
    }
    return (node.name || '').trim();
}

// DesktopRuntimeHost is one host the hub says this account's bots run
// on: where the agent's maclawsrv is, and whether the host also carries
// the desktopd that shows the screen.
type DesktopRuntimeHost = {
    id?: string;
    name?: string;
    kind?: string;
    host_kind?: string;
    device_kind?: string;
    platform?: string;
    direct_base?: string;
    advertise_url?: string;
    version?: string;
    desktopd_version?: string;
    srv_version?: string;
    last_seen?: string;
    has_srv?: boolean;
    has_desktopd?: boolean;
    online?: boolean;
};

type DesktopNodeConn = {
    node_id?: string;
    // srv_ready and desktopd_ready come from the hub: they say what the
    // host behind the node provides, not what this computer knows about it.
    srv_ready?: boolean;
    desktopd_ready?: boolean;
    kind?: string;
    host_kind?: string;
    device_kind?: string;
    platform?: string;
    direct_base?: string;
    advertise_url?: string;
    version?: string;
    desktopd_version?: string;
    srv_version?: string;
    last_seen?: string;
    mode?: string;
    host?: string;
    port?: number;
    user?: string;
    name?: string;
    online?: boolean;
    desktopd_url?: string;
    desktopd_addr?: string;
    desktopd_port?: number;
};

function computerPlaceLabel(
    bot: { desktopMode?: string; nodeId?: string } | null | undefined,
    nodes: Array<{ node_id?: string; mode?: string; host?: string; port?: number; user?: string; name?: string }>,
    text: { modeNone: string; computerCloud: string; computerLocal: (where: string) => string; computerLocalPlain: string },
): string {
    if (!bot) return '';
    if ((bot.desktopMode || '') === 'none') return text.modeNone;
    const nodeID = (bot.nodeId || '').trim();
    if (!nodeID) return text.computerCloud;
    const node = nodes.find(item => (item.node_id || '').trim() === nodeID);
    const where = intranetDesktopWhere(node);
    return where ? text.computerLocal(where) : text.computerLocalPlain;
}

// DeviceCopy is the device-word trio every device-flavoured template needs.
type DeviceCopy = { computer: string; deviceTabPhone: string; deviceTabTablet: string };

// deviceWordOf is the copy word for the bot's bound device class: 电脑,
// 手机, or 平板. The device-flavoured copy templates take it.
function deviceWordOf(
    bot: { desktopType?: string } | null | undefined,
    text: DeviceCopy,
): string {
    const kind = desktopDeviceTabOf(bot?.desktopType);
    return kind === 'phone' ? text.deviceTabPhone : kind === 'tablet' ? text.deviceTabTablet : text.computer;
}

type DeviceModeCopy = DeviceCopy & {
    modeNone: string;
    modeShared: (device: string) => string;
    modeIsolated: (device: string) => string;
};

// desktopModeLabelOf is the mode word for the bot's device: a Linux desktop
// reads 电脑·独立, while a phone or tablet bot reads 手机·独立 / 平板·独立 so
// no surface claims a computer the bot does not have.
function desktopModeLabelOf(
    bot: { desktopMode?: string; desktopType?: string } | null | undefined,
    text: DeviceModeCopy,
): string {
    const mode = desktopModeOf(bot?.desktopMode);
    if (mode === 'none') return text.modeNone;
    const device = deviceWordOf(bot, text);
    return mode === 'isolated' ? text.modeIsolated(device) : text.modeShared(device);
}

// botDescriptionOf is the description shown for a bot: the saved text, or
// the device-flavoured default when it has none. A description that still
// carries the pre-device computer default (the bot was created before it
// could be a phone or tablet) reads the default for the device it runs on
// now; a description the person actually wrote is left as written.
function botDescriptionOf(
    bot: { description?: string; desktopType?: string } | null | undefined,
    text: DeviceCopy & { defaultDescription: (device: string) => string },
): string {
    const stored = bot?.description || '';
    const device = deviceWordOf(bot, text);
    if (!stored) return text.defaultDescription(device);
    if (device !== text.computer && stored.trim() === text.defaultDescription(text.computer).trim()) {
        return text.defaultDescription(device);
    }
    return stored;
}

function desktopdPortOf(node: DesktopNodeConn): number {
    if (node.desktopd_port && node.desktopd_port > 0) return node.desktopd_port;
    const raw = (node.desktopd_url || '').trim();
    if (raw) {
        try {
            const parsed = new URL(raw.includes('://') ? raw : `http://${raw}`);
            const port = Number(parsed.port);
            if (port > 0) return port;
        } catch { /* fall back */ }
    }
    const bind = /:(\d+)$/.exec((node.desktopd_addr || '').trim());
    if (bind) {
        const port = Number(bind[1]);
        if (port > 0) return port;
    }
    return 0;
}

function desktopdBindHost(node: DesktopNodeConn): string {
    const raw = (node.desktopd_addr || '').trim();
    if (!raw) return '';
    if (raw.startsWith('[')) {
        const end = raw.indexOf(']');
        return end > 0 ? raw.slice(1, end) : raw;
    }
    return raw.indexOf(':') === raw.lastIndexOf(':') ? raw.replace(/:\d+$/, '') : raw;
}

function desktopdLoopbackHost(host: string): boolean {
    const value = host.toLowerCase().replace(/^::ffff:/, '');
    return value === 'localhost' || value === '::1' || value === '0:0:0:0:0:0:0:1' || value.startsWith('127.');
}

// desktopdDialAddress is the address other machines can dial. A loopback bind
// cannot be reached from here, so the caller shows a warning instead.
function desktopdDialAddress(node: DesktopNodeConn): { address: string; unresolved: boolean } {
    const url = (node.desktopd_url || node.direct_base || node.advertise_url || '').trim();
    if (url) {
        try {
            const parsed = new URL(url.includes('://') ? url : `http://${url}`);
            if (parsed.hostname) {
                const port = parsed.port ? `:${parsed.port}` : '';
                const host = parsed.hostname.includes(':') ? `[${parsed.hostname}]` : parsed.hostname;
                return { address: `${parsed.protocol}//${host}${port}`, unresolved: desktopdLoopbackHost(parsed.hostname) };
            }
        } catch { /* fall through to the bind */ }
    }
    const bind = desktopdBindHost(node);
    const port = desktopdPortOf(node);
    if (bind && desktopdLoopbackHost(bind)) {
        return { address: port > 0 ? `${bind}:${port}` : bind, unresolved: true };
    }
    if (bind && bind !== '0.0.0.0' && bind !== '::') {
        const host = bind.includes(':') ? `[${bind}]` : bind;
        return { address: port > 0 ? `${host}:${port}` : host, unresolved: false };
    }
    const sshHost = (node.host || '').trim();
    if (sshHost && port > 0 && !desktopdLoopbackHost(sshHost)) {
        const host = sshHost.includes(':') ? `[${sshHost}]` : sshHost;
        return { address: `${host}:${port}`, unresolved: false };
    }
    if (url || bind || sshHost) return { address: '', unresolved: true };
    return { address: '', unresolved: false };
}

type DesktopdConnCopy = {
    dash: string;
    linkDirect: string;
    linkHub: string;
    linkCloud: string;
    linkUnknown: string;
    online: string;
    offline: string;
    modeShared: (device: string) => string;
    modeIsolated: (device: string) => string;
    modeNone: string;
    warnOffline: string;
    warnUnresolved: string;
};

type DesktopdConnView = {
    kind: string;
    address: string;
    nodeId: string;
    nodeName: string;
    online: string;
    onlineWarn: boolean;
    addressWarn: boolean;
    desktopMode: string;
    warning: string;
};

function desktopdConnView(
    bot: { desktopMode?: string; nodeId?: string } | null | undefined,
    nodes: DesktopNodeConn[],
    text: DesktopdConnCopy,
    device: string,
): DesktopdConnView | null {
    if (!bot) return null;
    const mode = bot.desktopMode || '';
    const desktopMode = mode === 'none' ? text.modeNone : mode === 'isolated' ? text.modeIsolated(device) : mode === 'shared' || mode === '' ? text.modeShared(device) : mode;
    const nodeID = (bot.nodeId || '').trim();
    if (!nodeID) {
        return {
            kind: text.linkCloud,
            address: text.dash,
            nodeId: text.dash,
            nodeName: text.dash,
            online: text.dash,
            onlineWarn: false,
            addressWarn: false,
            desktopMode,
            warning: '',
        };
    }
    const node = nodes.find(item => (item.node_id || '').trim() === nodeID);
    const dial = node ? desktopdDialAddress(node) : { address: '', unresolved: true };
    const hasDesktopdAddr = !!node && !!(node.desktopd_url || node.desktopd_addr || node.desktopd_port);
    const direct = !!node && (node.mode === 'direct' || (hasDesktopdAddr && !!dial.address && !dial.unresolved));
    const who = node ? [node.name, node.user && node.host ? `${node.user}@${node.host}` : ''].filter(Boolean).join(' · ') : '';
    // A host the hub says carries a desktopd is reached through the hub, so
    // this computer failing to resolve that intranet address is not a fault
    // — the screen still opens. Only an address nothing can reach warns.
    const unresolved = dial.unresolved && !node?.desktopd_ready;
    const warning = [
        node && node.online === false ? text.warnOffline : '',
        !node || unresolved ? text.warnUnresolved : '',
    ].filter(Boolean).join(' ');
    return {
        kind: !node ? text.linkUnknown : direct ? text.linkDirect : text.linkHub,
        address: dial.address || text.dash,
        nodeId: nodeID,
        nodeName: who || text.dash,
        online: !node || typeof node.online !== 'boolean' ? text.dash : node.online ? text.online : text.offline,
        onlineWarn: !!node && node.online === false,
        addressWarn: !!dial.address && unresolved,
        desktopMode,
        warning,
    };
}

function formatPlatformLabel(platform?: string): string {
    const value = (platform || '').trim().toLowerCase();
    if (value === 'windows') return 'Windows';
    if (value === 'macos' || value === 'darwin') return 'macOS';
    if (value === 'linux') return 'Linux';
    if (value === 'android') return 'Android';
    return value ? value : '';
}

function hostFromRawAddress(raw?: string): string {
    const value = (raw || '').trim();
    if (!value) return '';
    try {
        const parsed = new URL(value.includes('://') ? value : `http://${value}`);
        return (parsed.hostname || '').trim().replace(/^\[|\]$/g, '');
    } catch {
        return value.replace(/:\d+$/, '').trim();
    }
}

function classifyNetScope(
    rawHostOrUrl: string | undefined,
    text: { scopeLoopback: string; scopeIntranet: string; scopePublic: string },
): string {
    const host = hostFromRawAddress(rawHostOrUrl).toLowerCase().replace(/^::ffff:/, '');
    if (!host || /\s/.test(host) || host === '0.0.0.0' || host === '::' || host === '0:0:0:0:0:0:0:0') return '';
    if (host === 'localhost' || host === '::1' || host === '0:0:0:0:0:0:0:1' || host.startsWith('127.')) {
        return text.scopeLoopback;
    }
    const ipv4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host);
    if (ipv4) {
        const a = Number(ipv4[1]);
        const b = Number(ipv4[2]);
        if (a === 10 || a === 127 || (a === 192 && b === 168) || (a === 172 && b >= 16 && b <= 31) || (a === 169 && b === 254) || (a === 100 && b >= 64 && b <= 127)) {
            return a === 127 ? text.scopeLoopback : text.scopeIntranet;
        }
        return text.scopePublic;
    }
    if (host.includes(':')) {
        if (host.startsWith('fe80:') || host.startsWith('fc') || host.startsWith('fd')) return text.scopeIntranet;
        return text.scopePublic;
    }
    if (host.endsWith('.local') || host.endsWith('.internal') || host.endsWith('.lan') || host.endsWith('.invalid') || !host.includes('.')) {
        return text.scopeIntranet;
    }
    return text.scopePublic;
}

function nodeNetScopeLabel(
    node: DesktopNodeConn | undefined,
    text: {
        scopeLoopback: string;
        scopeIntranet: string;
        scopePublic: string;
        scopeCloud: string;
        scopeViaTunnel: string;
        scopeDirect: string;
    },
): string {
    if (!node) return text.scopeCloud;
    const candidate = node.desktopd_url || node.direct_base || node.advertise_url || node.host || node.desktopd_addr;
    const scope = classifyNetScope(candidate, text);
    const kind = (node.kind || '').trim().toLowerCase();
    const transport = kind === 'tunnel' ? text.scopeViaTunnel : (node.mode === 'direct' || kind === 'direct') ? text.scopeDirect : '';
    if (scope && transport) return `${scope} · ${transport}`;
    if (scope) return scope;
    if (transport) return transport;
    return node.host_kind === 'gui' ? text.scopeIntranet : text.scopeCloud;
}

function parseNodeServiceVersions(node: DesktopNodeConn | undefined): { desktopd: string; srv: string } {
    if (!node) return { desktopd: '', srv: '' };
    let desktopd = (node.desktopd_version || '').trim();
    let srv = (node.srv_version || '').trim();
    const combined = (node.version || '').trim();
    if (combined) {
        if (!desktopd) {
            const m = /\bdesktopd\s+([^\s/]+)/i.exec(combined);
            if (m) desktopd = m[1].trim();
        }
        if (!srv) {
            const m = /\bsrv\s+([^\s/]+)/i.exec(combined);
            if (m) srv = m[1].trim();
        }
    }
    return { desktopd, srv };
}

function formatNodeLastSeen(iso?: string): string {
    const raw = (iso || '').trim();
    if (!raw) return '';
    const date = new Date(raw);
    if (Number.isNaN(date.getTime())) return '';
    const pad = (n: number) => String(n).padStart(2, '0');
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function botDeviceKindLabel(
    bot: { desktopType?: string },
    computerNode: DesktopNodeConn | undefined,
    text: {
        deviceTabPhone: string;
        deviceTabTablet: string;
        computer: string;
        desktopdDash: string;
        deviceLinux?: string;
        deviceWindows?: string;
        deviceAndroidTablet?: string;
        deviceAndroidPhone?: string;
        deviceIosSim?: string;
    },
): string {
    const dt = (bot.desktopType || '').trim().toLowerCase();
    if (dt === 'android_tablet') return text.deviceAndroidTablet || `Android ${text.deviceTabTablet}`;
    if (dt === 'android_phone') return text.deviceAndroidPhone || `Android ${text.deviceTabPhone}`;
    if (dt === 'windows') return text.deviceWindows || 'Windows (PocketNT)';
    const dk = (computerNode?.device_kind || '').trim().toLowerCase();
    if (dk === 'ios_simulator') return text.deviceIosSim || 'iOS Simulator';
    const plat = formatPlatformLabel(computerNode?.platform);
    if (plat) return `${plat} ${text.computer}`;
    if (dt === 'linux') return text.deviceLinux || `Linux ${text.computer}`;
    return text.computer;
}

function desktopStateLabel(
    state: string | undefined,
    text: {
        stateRunning: string;
        stateAsleep: string;
        stateStopped: string;
        stateUnavailable: string;
        stateUnknown: string;
    },
): string {
    const value = (state || '').trim().toLowerCase();
    if (value === 'running') return text.stateRunning;
    if (value === 'asleep') return text.stateAsleep;
    if (value === 'display_stopped') return text.stateStopped;
    if (value === 'windows_installing') return text.stateUnknown;
    if (value === 'unavailable') return text.stateUnavailable;
    return text.stateUnknown;
}

function desktopLocationSummary(
    bot: { desktopMode?: string; desktopType?: string; nodeId?: string; computerNodeId?: string },
    nodes: DesktopNodeConn[],
    desktopState: string | undefined,
    text: {
        modeNone: string;
        modeShared: (device: string) => string;
        modeIsolated: (device: string) => string;
        computer: string;
        deviceTabPhone: string;
        deviceTabTablet: string;
        desktopdDash: string;
        locCloud: string;
        locIntranet: string;
        locPersonal: string;
        stateRunning: string;
        stateAsleep: string;
        stateStopped: string;
        stateUnavailable: string;
        stateUnknown: string;
    },
): string {
    const mode = desktopModeOf(bot.desktopMode);
    if (mode === 'none') return text.modeNone;
    const compID = (bot.computerNodeId || '').trim();
    const agentID = (bot.nodeId || '').trim();
    const targetID = compID || agentID;
    const node = targetID ? nodes.find(item => (item.node_id || '').trim() === targetID) : undefined;
    const isPersonal = !!node && (node.host_kind === 'gui' || !!compID);
    const where = !targetID ? text.locCloud : isPersonal ? text.locPersonal : text.locIntranet;
    const kind = botDeviceKindLabel(bot, node, text);
    const host = node ? [node.name, node.host ? node.host : ''].filter(Boolean).join(' ') : '';
    const state = desktopState ? desktopStateLabel(desktopState, text) : '';
    const modeWord = mode === 'isolated' ? text.modeIsolated(deviceWordOf(bot, text)) : text.modeShared(deviceWordOf(bot, text));
    return [where + (host ? ` ${host}` : ` ${kind}`), modeWord, state].filter(Boolean).join(' · ');
}

function DesktopdConnDetails({ bot, nodes, defaultSrvNode, desktopState, text }: {
    bot: { id?: string; instanceId?: string; desktopMode?: string; desktopType?: string; nodeId?: string; computerNodeId?: string };
    nodes: DesktopNodeConn[];
    defaultSrvNode?: { id: string; name: string } | null;
    desktopState?: string;
    text: {
        desktopdConn: string;
        desktopdLink: string;
        desktopdAddress: string;
        desktopdNodeId: string;
        desktopdComputerNodeId: string;
        desktopdInstanceId: string;
        desktopdNodeName: string;
        desktopdOnline: string;
        desktopdProvides: string;
        desktopdMode: string;
        desktopdDash: string;
        desktopdDirect: string;
        desktopdHub: string;
        desktopdCloud: string;
        desktopdUnknown: string;
        desktopdOnlineYes: string;
        desktopdOnlineNo: string;
        desktopdWarnOffline: string;
        desktopdWarnUnresolved: string;
        desktopdTagOffline: string;
        desktopdTagUnresolved: string;
        deviceSection: string;
        deviceLocation: string;
        deviceHost: string;
        deviceType: string;
        deviceState: string;
        deviceAccess: string;
        agentSection: string;
        agentNode: string;
        agentProvides: string;
        agentLastSeen: string;
        agentVersion: string;
        desktopdVersionLabel: string;
        desktopdLocationLabel: string;
        srvVersionLabel: string;
        srvLocationLabel: string;
        scopeLoopback: string;
        scopeIntranet: string;
        scopePublic: string;
        scopeCloud: string;
        scopeViaTunnel: string;
        scopeDirect: string;
        accessFrame: string;
        accessDirect: string;
        accessHub: string;
        cloudPool: string;
        publicSrv: string;
        locCloud: string;
        locIntranet: string;
        locPersonal: string;
        stateRunning: string;
        stateAsleep: string;
        stateStopped: string;
        stateUnavailable: string;
        stateUnknown: string;
        copyDiag: string;
        copiedDiag: string;
        splitHostHint: string;
        noDirectFrameHint: string;
        modeShared: (device: string) => string;
        modeIsolated: (device: string) => string;
        modeNone: string;
        computer: string;
        deviceTabPhone: string;
        deviceTabTablet: string;
    };
}) {
    const [copied, setCopied] = useState(false);
    const device = deviceWordOf(bot, text);
    const agentNodeID = (bot.nodeId || '').trim();
    const computerNodeID = (bot.computerNodeId || '').trim();
    const computerTargetID = computerNodeID || agentNodeID;
    const view = desktopdConnView(
        computerNodeID && computerNodeID !== agentNodeID ? { ...bot, nodeId: computerNodeID } : bot,
        nodes,
        {
            dash: text.desktopdDash,
            linkDirect: text.desktopdDirect,
            linkHub: text.desktopdHub,
            linkCloud: text.desktopdCloud,
            linkUnknown: text.desktopdUnknown,
            online: text.desktopdOnlineYes,
            offline: text.desktopdOnlineNo,
            modeShared: text.modeShared,
            modeIsolated: text.modeIsolated,
            modeNone: text.modeNone,
            warnOffline: text.desktopdWarnOffline,
            warnUnresolved: text.desktopdWarnUnresolved,
        },
        device,
    );
    if (!view) return null;
    const tag = (label: string) => (
        <span className="desktop-bot-panel__badge is-danger">{label}</span>
    );
    const isAndroid = (bot.desktopType || '').trim().toLowerCase().startsWith('android_');
    const mode = desktopModeOf(bot.desktopMode);
    const hasDesktop = mode !== 'none';

    const agentHost = agentNodeID
        ? nodes.find(item => String(item?.node_id || '').trim() === agentNodeID)
        : undefined;
    const computerHost = computerTargetID
        ? nodes.find(item => String(item?.node_id || '').trim() === computerTargetID)
        : undefined;
    const splitHosts = !!computerNodeID && computerNodeID !== agentNodeID;

    const provides = agentHost && (agentHost.srv_ready || agentHost.desktopd_ready)
        ? [agentHost.srv_ready ? 'maclawsrv' : '', agentHost.desktopd_ready ? 'desktopd' : ''].filter(Boolean).join(' · ')
        : '';
    const lastSeen = formatNodeLastSeen(computerHost?.last_seen || agentHost?.last_seen);
    const version = (computerHost?.version || agentHost?.version || '').trim();
    const desktopdVer = parseNodeServiceVersions(computerHost).desktopd;
    const srvVer = parseNodeServiceVersions(agentHost).srv;
    const desktopdNetScope = !hasDesktop ? text.desktopdDash : nodeNetScopeLabel(computerHost, text);
    const srvNetScope = agentHost ? nodeNetScopeLabel(agentHost, text) : (defaultSrvNode?.name || defaultSrvNode?.id ? text.scopeCloud : `${text.scopeCloud} · ${text.scopePublic}`);
    const instanceId = (bot.instanceId || '').trim();

    const locationLabel = !hasDesktop
        ? text.modeNone
        : !computerTargetID
            ? text.locCloud
            : (computerHost?.host_kind === 'gui' || !!computerNodeID)
                ? text.locPersonal
                : text.locIntranet;

    const hostDisplay = !hasDesktop
        ? text.desktopdDash
        : computerHost
            ? [computerHost.name, computerHost.user && computerHost.host ? `${computerHost.user}@${computerHost.host}` : ''].filter(Boolean).join(' · ') || computerTargetID
            : computerTargetID || text.cloudPool;

    const deviceTypeDisplay = !hasDesktop ? text.modeNone : botDeviceKindLabel(bot, computerHost, text);
    const screenAccess = !hasDesktop
        ? text.desktopdDash
        : isAndroid
            ? text.accessFrame
            : view.kind === text.desktopdDirect
                ? text.accessDirect
                : text.accessHub;

    const agentNodeDisplay = agentHost
        ? ([agentHost.name, agentHost.user && agentHost.host ? `${agentHost.user}@${agentHost.host}` : ''].filter(Boolean).join(' · ') || agentNodeID)
        : agentNodeID
            ? agentNodeID
            : (defaultSrvNode?.name || defaultSrvNode?.id || text.publicSrv);

    const addressDisplay = view.addressWarn
        ? <>{view.address !== text.desktopdDash ? <span>{view.address}</span> : null}{tag(text.desktopdTagUnresolved)}</>
        : (view.address === text.desktopdDash && isAndroid && !computerTargetID ? text.noDirectFrameHint : view.address);

    const hasBoundNode = !!agentNodeID || !!computerNodeID;
    const diagRows: Array<[string, string, ReactNode]> = [
        ['link', text.desktopdLink, view.kind],
        ['address', text.desktopdAddress, addressDisplay],
        ['node-id', text.desktopdNodeId, <span className="desktop-bot-panel__mono">{agentNodeID || text.desktopdDash}</span>],
        ...(computerNodeID ? [['computer-node-id', text.desktopdComputerNodeId, <span className="desktop-bot-panel__mono">{computerNodeID}{splitHosts ? text.splitHostHint : ''}</span>] as [string, string, ReactNode]] : []),
        ...(instanceId ? [['instance-id', text.desktopdInstanceId, <span className="desktop-bot-panel__mono">{instanceId}</span>] as [string, string, ReactNode]] : []),
        ['node-name', text.desktopdNodeName, view.nodeName],
        ['online', text.desktopdOnline, view.onlineWarn ? tag(text.desktopdTagOffline) : view.online],
        ...(provides ? [['runtime', text.desktopdProvides, provides] as [string, string, ReactNode]] : []),
        ...(version ? [['version', text.agentVersion, <span className="desktop-bot-panel__mono">{version}</span>] as [string, string, ReactNode]] : []),
        ...(lastSeen ? [['last-seen', text.agentLastSeen, lastSeen] as [string, string, ReactNode]] : []),
        ['mode', text.desktopdMode, view.desktopMode],
    ];

    const handleCopyDiag = () => {
        const lines = [
            `bot_id: ${bot.id || ''}`,
            `instance_id: ${instanceId || '—'}`,
            `location: ${locationLabel}`,
            `device: ${deviceTypeDisplay}`,
            `desktop_mode: ${bot.desktopMode || 'shared'}`,
            `desktop_state: ${desktopState || 'unknown'}`,
            `node_id: ${agentNodeID || defaultSrvNode?.id || '—'}`,
            `computer_node_id: ${computerNodeID || '—'}`,
            `link: ${view.kind}`,
            `address: ${view.address}`,
            ...(desktopdVer ? [`desktopd_version: ${desktopdVer}`] : []),
            `desktopd_location: ${desktopdNetScope}`,
            ...(srvVer ? [`srv_version: ${srvVer}`] : []),
            `srv_location: ${srvNetScope}`,
            ...(version ? [`version: ${version}`] : []),
            ...(lastSeen ? [`last_seen: ${lastSeen}`] : []),
        ];
        if (navigator?.clipboard?.writeText) {
            void navigator.clipboard.writeText(lines.join('\n')).then(() => {
                setCopied(true);
                window.setTimeout(() => setCopied(false), 1800);
            }).catch(() => undefined);
        }
    };

    return (
        <>
            {hasDesktop ? (
                <div className="desktop-bot-panel__group" data-testid="desktop-bot-device-section">
                    <h4 className="desktop-bot-panel__group-title">{text.deviceSection}</h4>
                    <dl className="desktop-bot-panel__sheet">
                        <div className="desktop-bot-panel__field">
                            <dt>{text.deviceLocation}</dt>
                            <dd data-testid="desktop-bot-device-location">{locationLabel}</dd>
                        </div>
                        <div className="desktop-bot-panel__field">
                            <dt>{text.deviceHost}</dt>
                            <dd data-testid="desktop-bot-device-host">{hostDisplay}</dd>
                        </div>
                        <div className="desktop-bot-panel__field">
                            <dt>{text.deviceType}</dt>
                            <dd data-testid="desktop-bot-device-type">{deviceTypeDisplay}</dd>
                        </div>
                        <div className="desktop-bot-panel__field">
                            <dt>{text.deviceState}</dt>
                            <dd data-testid="desktop-bot-device-state">{desktopStateLabel(desktopState, text)}</dd>
                        </div>
                        <div className="desktop-bot-panel__field">
                            <dt>{text.desktopdMode}</dt>
                            <dd>{view.desktopMode}</dd>
                        </div>
                        <div className="desktop-bot-panel__field">
                            <dt>{text.deviceAccess}</dt>
                            <dd data-testid="desktop-bot-device-access">{screenAccess}</dd>
                        </div>
                        <div className="desktop-bot-panel__field">
                            <dt>{text.desktopdLocationLabel}</dt>
                            <dd data-testid="desktop-bot-desktopd-location">{desktopdNetScope}</dd>
                        </div>
                        {desktopdVer ? (
                            <div className="desktop-bot-panel__field">
                                <dt>{text.desktopdVersionLabel}</dt>
                                <dd data-testid="desktop-bot-desktopd-service-version" className="desktop-bot-panel__mono">{desktopdVer}</dd>
                            </div>
                        ) : null}
                    </dl>
                </div>
            ) : null}
            <div className="desktop-bot-panel__group" data-testid="desktop-bot-agent-section">
                <h4 className="desktop-bot-panel__group-title">{text.agentSection}</h4>
                <dl className="desktop-bot-panel__sheet">
                    <div className="desktop-bot-panel__field">
                        <dt>{text.agentNode}</dt>
                        <dd data-testid="desktop-bot-agent-node">{agentNodeDisplay}</dd>
                    </div>
                    <div className="desktop-bot-panel__field">
                        <dt>{text.srvLocationLabel}</dt>
                        <dd data-testid="desktop-bot-srv-location">{srvNetScope}</dd>
                    </div>
                    {srvVer ? (
                        <div className="desktop-bot-panel__field">
                            <dt>{text.srvVersionLabel}</dt>
                            <dd data-testid="desktop-bot-srv-version" className="desktop-bot-panel__mono">{srvVer}</dd>
                        </div>
                    ) : null}
                    {provides ? (
                        <div className="desktop-bot-panel__field">
                            <dt>{text.agentProvides}</dt>
                            <dd>{provides}</dd>
                        </div>
                    ) : null}
                    {agentHost && typeof agentHost.online === 'boolean' ? (
                        <div className="desktop-bot-panel__field">
                            <dt>{text.desktopdOnline}</dt>
                            <dd>{agentHost.online ? text.desktopdOnlineYes : tag(text.desktopdTagOffline)}</dd>
                        </div>
                    ) : null}
                    {lastSeen ? (
                        <div className="desktop-bot-panel__field">
                            <dt>{text.agentLastSeen}</dt>
                            <dd>{lastSeen}</dd>
                        </div>
                    ) : null}
                </dl>
            </div>
            <details
                className="desktop-bot-panel__field desktop-bot-panel__field--stack desktop-bot-panel__desktopd"
                data-testid="desktop-bot-desktopd"
                open={hasBoundNode || !!view.warning}
            >
                <summary>{text.desktopdConn}</summary>
                <dl className="desktop-bot-panel__sheet">
                    {diagRows.map(([id, label, value]) => (
                        <div className="desktop-bot-panel__field" key={id}>
                            <dt>{label}</dt>
                            <dd data-testid={`desktop-bot-desktopd-${id}`}>{value}</dd>
                        </div>
                    ))}
                </dl>
                {view.warning ? <p className="desktop-bot-panel__desktopd-warn" data-testid="desktop-bot-desktopd-warn" role="status">{view.warning}</p> : null}
                <button
                    type="button"
                    className="desktop-bot-panel__copy-diag"
                    data-testid="desktop-bot-copy-diag"
                    onClick={handleCopyDiag}
                >{copied ? text.copiedDiag : text.copyDiag}</button>
            </details>
        </>
    );
}

function rolesFromBotLLM(choice: { roles?: unknown; Roles?: unknown } | null | undefined): BotLLMRolesSetting | null {
    const raw = choice?.roles ?? choice?.Roles;
    if (!raw || typeof raw !== 'object') return null;
    const roles = raw as Record<string, unknown>;
    // The decision role is optional: unset means "follow the foreground
    // model". The backend always sends the field, so an unset decision
    // arrives as an empty role — and roleSettingFrom never returns
    // undefined. Reading it as "configured" would show an empty row
    // instead of "follow the foreground model", and saving would pin a
    // decision model the owner never chose.
    const decisionRaw = roles.decision ?? roles.Decision;
    const decision = roleSettingFrom(decisionRaw);
    const decisionConfigured = decisionRaw !== undefined && decisionRaw !== null
        && (decision.official || decision.inherit || decision.name !== '' || decision.model !== '');
    return {
        foreground: roleSettingFrom(roles.foreground ?? roles.Foreground),
        background: roleSettingFrom(roles.background ?? roles.Background),
        computer_use: roleSettingFrom(roles.computer_use ?? roles.ComputerUse),
        grounder: roleSettingFrom(roles.grounder ?? roles.Grounder),
        ...(decisionConfigured ? { decision } : {}),
    };
}

// vnc.html treats a checkbox query as on unless the value is 0, no, or false.
// An empty view_only= is therefore still view-only, which is why takeover
// showed the desktop and ignored every click. The page reads the setting once
// at load, and its matcher keeps the last copy, so replace any existing value.
function desktopFrameSrc(url: string, interactive: boolean): string {
    if (!url) return '';
    const hashAt = url.indexOf('#');
    const base = hashAt >= 0 ? url.slice(0, hashAt) : url;
    const hash = hashAt >= 0 ? url.slice(hashAt) : '';
    const queryAt = base.indexOf('?');
    const path = queryAt >= 0 ? base.slice(0, queryAt) : base;
    const kept = queryAt >= 0
        ? base.slice(queryAt + 1).split('&').filter(part => part !== 'view_only' && !part.startsWith('view_only='))
        : [];
    kept.push(interactive ? 'view_only=0' : 'view_only=1');
    return `${path}?${kept.join('&')}${hash}`;
}

const RETURN_COMMAND = BOT_RETURN_TASK;

// What a takeover is for, read from its reason. 10-31: a takeover only to
// press 发布 was shown as 「请…完成登录」 with 「登录完成，继续」, so Daniel
// was asked to log in while the site was logged in.
export type HandoffKind = 'login' | 'captcha' | 'publish' | 'other';
export function handoffKind(reason: string | undefined | null): HandoffKind {
    const r = String(reason || '').trim();
    if (!r || r === 'login' || /登录|登入|扫码|二维码|log ?in|sign ?in|qr/i.test(r)) return 'login';
    if (/验证码|驗證碼|人机|滑块|captcha|verif|验证|驗證|2fa/i.test(r)) return 'captcha';
    if (/发布|發布|发表|發表|publish|post\b|submit/i.test(r)) return 'publish';
    return 'other';
}
const CONFIRM_COMMAND = BOT_CONFIRM_TASK;

// Composer text starts as a plan. A clear request is then sent as execute.
// A large change stays a plan until the confirm button. Typing the confirm
// sentence stays a plan; only that button passes execute.
// The reading's one-tap corrections: 2 to 4 distinct short strings, or none.

export function desktopBotOptionsOf(understood: Record<string, unknown> | undefined): string[] {
    const raw = understood?.options ?? understood?.Options;
    if (!Array.isArray(raw)) return [];
    const out: string[] = [];
    for (const item of raw) {
        const option = String(item ?? '').trim();
        if (option && !out.includes(option) && option.length <= 30) out.push(option);
        if (out.length === 4) break;
    }
    return out.length >= 2 ? out : [];
}

function oneLine(text: string): string {
    const line = text.trim().split(/\r?\n/).find(part => part.trim()) || '';
    const chars = Array.from(line.trim());
    if (chars.length <= 80) return chars.join('');
    return chars.slice(0, 80).join('');
}

// A status or stop question does not wait on the reading. The local run
// record has 200ms. Hub's task sentence, only when that record is empty, has 800ms.
function withinBudget<T>(work: Promise<T>, ms: number): Promise<T | undefined> {
    return new Promise(resolve => {
        let settled = false;
        const finish = (value: T | undefined) => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            resolve(value);
        };
        const timer = setTimeout(() => finish(undefined), ms);
        work.then(value => finish(value), () => finish(undefined));
    });
}

function phaseFor(_content: string, requested?: BotPhase): BotPhase {
    if (requested === 'execute' || requested === 'plan') return requested;
    return 'execute';
}

type WorkPace = 'direct' | 'confirm' | 'ask' | 'reply' | 'schedule' | 'status';

// workPace is the foreground decision. direct does the work now. confirm is
// the one approval for a large change. ask is the one question when a fact
// only this person knows is missing. reply is a short answer given here, with
// no desktop worker. schedule arms a timer and does not call the worker now.
// A plan turn that forgot the field still waits. An execute turn that forgot
// it starts, and an execute turn never stays a reply. A schedule stays a
// schedule on an execute turn, because the confirmed work is itself timed.
// The execute override also takes an explicit confirm or reply: the person
// already confirmed, so nothing here asks a second time. Go's desktopBotPace
// deliberately keeps confirm on an execute turn — its gate only decides
// whether an empty order fails — and this override is where the no-second-
// confirmation rule actually lives.
function workPace(understood: Record<string, unknown>, turnPhase: BotPhase): WorkPace {
    const raw = String(understood.pace || understood.Pace || '').trim().toLowerCase();
    if (raw === 'ask') return 'ask';
    if (raw === 'schedule') return 'schedule';
    if (raw === 'status') return 'status';
    if (turnPhase === 'execute') return 'direct';
    if (raw === 'reply' || raw === 'direct' || raw === 'confirm') return raw;
    return 'confirm';
}

// An empty order stays a reply only when the model said so, or when a plan
// turn only keeps or withdraws an identity. A direct or confirm reading that
// forgot the order is a failed reading. An execute turn is never turned into
// chat, even when the reading also carries an identity. Cancelling a schedule
// has no work order.
function emptyOrderPace(
    pace: WorkPace,
    instruction: string,
    personaRaw: string,
    turnPhase: BotPhase,
    scheduleMode = '',
): WorkPace | 'failed' {
    if (instruction || pace === 'ask' || pace === 'reply' || pace === 'status') return pace;
    if (pace === 'schedule' && scheduleMode === 'cancel') return pace;
    if (turnPhase !== 'execute' && personaRaw) return 'reply';
    return 'failed';
}

function missedSchedule(error: unknown): boolean {
    return failureMessage(error).includes('no desktop bot schedule matched');
}

// A Go error crosses the generated binding as its own value, not as an Error.
// Reading it as one drops the reason, and the chat then shows nothing but a
// placeholder: that is how every failure here used to become "the backend
// agent is unavailable", including a plain timeout on the reading model.
function failureMessage(error: unknown): string {
    if (error instanceof Error) return error.message;
    if (typeof error === 'string') return error;
    const raw = error && typeof error === 'object' ? (error as { message?: unknown }).message : undefined;
    return String(raw ?? error ?? '');
}

// One reading of one message. Go decides what came back, where the call is
// actually watched, so nothing here matches English error strings across a
// transport boundary any more.
// - read: an arrangement this person can act on.
// - unread: an answer came back and it was not a usable reading.
// - unscheduled: timed work whose time was never named.
// - unreachable: no answer at all.
// The last three are reports about the helper, not verdicts on the message: in
// every one of them, nothing has been sent to the desktop.
type BotReading =
    | { kind: 'read'; told: string; instruction: string; persona: string; pace: WorkPace; understood: Record<string, unknown> }
    | { kind: 'unread' }
    | { kind: 'unscheduled' }
    | { kind: 'unreachable' };

// The reason a turn has no reading. Not good or bad — just what to tell.
// Shared with DesktopBotMessage so the two cannot drift apart again.
type NoReading = DesktopBotNoReading;

function desktopBotCatalog(selfId: string, bots: DesktopBot[]): string {
    const self = selfId.trim();
    if (!self || bots.length === 0) return '';
    return JSON.stringify({
        self,
        bots: bots.filter(bot => bot.id).map(bot => ({
            id: bot.id,
            name: bot.title,
            primary: bot.primary === true,
        })),
    });
}

function crossOf(understood: Record<string, unknown>): { kind: string; target: string; text: string; order: string } | null {
    const raw = understood.cross ?? understood.Cross;
    if (!raw || typeof raw !== 'object') return null;
    const item = raw as Record<string, unknown>;
    const kind = String(item.kind ?? item.Kind ?? '').trim().toLowerCase();
    if (kind !== 'notify' && kind !== 'delegate') return null;
    return {
        kind,
        target: String(item.target ?? item.Target ?? '').trim(),
        text: String(item.text ?? item.Text ?? '').trim(),
        order: String(item.order ?? item.Order ?? '').trim(),
    };
}

async function readDesktopBotTurn(
    _content: string,
    _phase: BotPhase,
    _lang: string,
    _earlier: string[],
    _persona: string,
    _catalog = '',
): Promise<BotReading> {
    // Reading moved to the server. A caller that still asks here gets no
    // local verdict, so nothing is invented in its place.
    return { kind: 'unreachable' };
}

// DESKTOP_BOT_SEND_FIRST_MS: how long a new order may wait for its reading
// before the person's own words go to the bot as the order. The reading is a
// model call with a 90 s budget; on a slow model (qwen4-max, papers 11-12
// 06:00: three messages sat in 「安排中」 about a minute before any reached
// Hub) the bubble looked stuck while nothing had been sent. The worker
// understands the words itself, and a late reading is not applied. A
// primary bot keeps waiting: its reading may hand the work to a teammate.
export const DESKTOP_BOT_SEND_FIRST_MS = 8000;

async function readDesktopBotTurnOrSend(
    content: string,
    phase: BotPhase,
    lang: string,
    earlier: string[],
    persona: string,
    catalog: string,
    sendFirstMs: number,
    onLateTold?: (told: string) => void,
): Promise<BotReading & { sentFirst?: boolean }> {
    const reading = readDesktopBotTurn(content, phase, lang, earlier, persona, catalog);
    if (sendFirstMs <= 0 || !content.trim()) return reading;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let sentFirst = false;
    const first = new Promise<BotReading & { sentFirst?: boolean }>(resolve => {
        timer = setTimeout(() => {
            sentFirst = true;
            resolve({ kind: 'read', told: '', instruction: content.trim(), persona: '', pace: 'direct', understood: {}, sentFirst: true });
        }, sendFirstMs);
    });
    // The work already went out with the typed words. A reading that comes
    // back later still has the bot's own sentence: it may replace the stock
    // receipt, but its instruction is not sent again.
    reading.then(late => {
        if (!sentFirst || !onLateTold || late.kind !== 'read') return;
        const told = String(late.told || '').trim();
        if (told && told !== 'STOP_WORK' && told !== content.trim() && (late.pace === 'direct' || late.pace === 'confirm')) onLateTold(told);
    }, () => undefined);
    try {
        return await Promise.race([reading, first]);
    } finally {
        if (timer) clearTimeout(timer);
    }
}

function botIsPrimary(botId: string, bots: DesktopBot[]): boolean {
    return bots.some(bot => bot.id === botId && bot.primary === true);
}

// The reading failed. Say so in this language and leave the words parked, so
// one click either reads again or sends exactly what was typed.
function noReadingReply(kind: NoReading, words: { orderMissing: string; scheduleMissing: string; readingLost: string }, content: string, phase: BotPhase) {
    return {
        content: kind === 'unscheduled' ? words.scheduleMissing : kind === 'unread' ? words.orderMissing : words.readingLost,
        failed: true,
        phase: undefined,
        noReading: { text: content, phase, kind },
    } as Pick<DesktopBotMessage, 'content' | 'failed' | 'phase' | 'noReading'>;
}

type ScheduleSpec = { name: string; mode: string; interval: number; hour: number; minute: number; day: number };

function scheduleNumber(value: unknown, fallback: number): number {
    if (value === undefined || value === null || value === '') return fallback;
    const n = typeof value === 'number' ? value : Number(value);
    if (!Number.isFinite(n)) return fallback;
    return Math.trunc(n);
}

function scheduleOf(understood: Record<string, unknown>): ScheduleSpec {
    const raw = understood.schedule ?? understood.Schedule;
    const spec = raw && typeof raw === 'object' ? raw as Record<string, unknown> : {};
    return {
        name: String(spec.name ?? spec.Name ?? '').trim(),
        mode: String(spec.mode ?? spec.Mode ?? '').trim().toLowerCase(),
        interval: scheduleNumber(spec.interval_minutes ?? spec.IntervalMinutes, 0),
        hour: scheduleNumber(spec.hour ?? spec.Hour, -1),
        minute: scheduleNumber(spec.minute ?? spec.Minute, -1),
        day: scheduleNumber(spec.day_of_week ?? spec.DayOfWeek ?? spec.dayOfWeek, -1),
    };
}

function armDesktopSchedule(botId: string, understood: Record<string, unknown>, instruction: string) {
    const spec = scheduleOf(understood);
    return ArmDesktopBotSchedule(botId, spec.name, spec.mode || 'create', instruction, spec.interval, spec.hour, spec.minute, spec.day);
}

type ScheduleWords = { scheduleSet: string; scheduleStopped: string };

function scheduleAck(told: string, mode: string, words: ScheduleWords): string {
    if (told) return told;
    return mode === 'cancel' ? words.scheduleStopped : words.scheduleSet;
}

export type DesktopBotScheduleInfo = {
    id: string;
    name: string;
    action: string;
    interval_minutes: number;
    hour: number;
    minute: number;
    day_of_week: number;
    next_run_at?: string;
    status?: string;
};

function normalizeSchedules(value: unknown): DesktopBotScheduleInfo[] {
    const list = Array.isArray(value) ? value : [];
    const out: DesktopBotScheduleInfo[] = [];
    for (const item of list) {
        if (!item || typeof item !== 'object') continue;
        const raw = item as Record<string, unknown>;
        const id = String(raw.id ?? raw.ID ?? '').trim();
        if (!id) continue;
        out.push({
            id,
            name: String(raw.name ?? raw.Name ?? '').trim(),
            action: String(raw.action ?? raw.Action ?? '').trim(),
            interval_minutes: scheduleNumber(raw.interval_minutes ?? raw.IntervalMinutes, 0),
            hour: scheduleNumber(raw.hour ?? raw.Hour, 0),
            minute: scheduleNumber(raw.minute ?? raw.Minute, 0),
            day_of_week: scheduleNumber(raw.day_of_week ?? raw.DayOfWeek, -1),
            next_run_at: String(raw.next_run_at ?? raw.NextRunAt ?? '').trim(),
            status: String(raw.status ?? raw.Status ?? '').trim(),
        });
    }
    return out;
}

const WEEKDAY_ZH = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];
const WEEKDAY_ZH_HANT = ['週日', '週一', '週二', '週三', '週四', '週五', '週六'];
const WEEKDAY_EN = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

function scheduleCount(lang: string, en: string, zhHans: string, zhHant: string, n: number): string {
    return localizeText(lang, en, zhHans, zhHant).replaceAll('{n}', String(n));
}

function scheduleWhen(task: DesktopBotScheduleInfo, lang: string): string {
    if (task.interval_minutes > 0) {
        const n = task.interval_minutes;
        if (n === 1) return localizeText(lang, 'Every minute', '每分钟', '每分鐘');
        if (n === 60) return localizeText(lang, 'Every hour', '每小时', '每小時');
        if (n === 1440) return localizeText(lang, 'Every day', '每天', '每天');
        if (n % 1440 === 0) return scheduleCount(lang, 'Every {n} days', '每 {n} 天', '每 {n} 天', n / 1440);
        if (n % 60 === 0) return scheduleCount(lang, 'Every {n} hours', '每 {n} 小时', '每 {n} 小時', n / 60);
        return scheduleCount(lang, 'Every {n} minutes', '每 {n} 分钟', '每 {n} 分鐘', n);
    }
    const clock = `${String(task.hour).padStart(2, '0')}:${String(task.minute).padStart(2, '0')}`;
    const day = task.day_of_week;
    if (day < 0 || day > 6) {
        return `${localizeText(lang, 'Every day', '每天', '每天')} ${clock}`;
    }
    const name = localizeText(lang, WEEKDAY_EN[day], WEEKDAY_ZH[day], WEEKDAY_ZH_HANT[day]);
    return `${name} ${clock}`;
}

type DesktopBotSSHSessionRow = {
    session_id: string;
    host_id: string;
    host_label?: string;
    status: string;
    last_output?: string;
    created_at?: string;
    updated_at?: number;
};

type DesktopBotSSHBackgroundTaskRow = {
    task_id: string;
    session_id: string;
    command: string;
    task_role?: string;
    status: string;
    pid?: string;
    started_at?: string;
    last_check?: string;
};

type DesktopBotSSHStateRow = {
    scope?: string;
    sessions?: DesktopBotSSHSessionRow[];
    background_tasks?: DesktopBotSSHBackgroundTaskRow[];
};

// What the bubble says when the reply of a finished turn never arrived.
const DESKTOP_BOT_TURN_GONE_TEXT = '这项任务的回复没有送达，运行已经结束。';

type DesktopBotActiveRunRow = {
    run_id: string;
    bot_id: string;
    client_message_id?: string;
    source: string;
    status: string;
    task: string;
    step: string;
    next_step: string;
    phase: string;
    waiting_for_user: boolean;
    stale: boolean;
    started_at: string;
    paused?: boolean;
    pause_expires_at?: string;
    commitment_id?: string;
    commitment_status?: string;
    commitment_wait_reason?: string;
    commitment_execution_health?: string;
    commitment_priority?: number;
    commitment_progress_summary?: string;
    commitment_next_action?: string;
    commitment_open_question?: string;
    commitment_blocker?: string;
    commitment_unverified_reason?: string;
    commitment_next_wake_at?: string;
    commitment_wake_reason?: string;
    // The question this task is parked on, with the choices the bot offered.
    // The task list shows them under the task so a person who missed the
    // question in the chat can still answer it here.
    commitment_pending_ask?: {
        question?: string;
        input_type?: string;
        secret_name?: string;
        options?: string[];
        handoff_answers?: boolean;
        // The waiting contract: whether the task can go on without a reply,
        // which choice it takes, and when (host-decided; never guessed here).
        requirement?: string;
        default_answer?: string;
        asked_at?: string;
        default_apply_at?: string;
    };
};

// A step is a label, not a sentence. The Hub fills `step` with the run's
// closed activity phrase, and with a free-text excerpt of its progress notes
// when there is no phrase yet. A sentence must not land in the step slot,
// and it must not hide the row's own next action either.
const HANDOFF_STEP_MAX = 20;

// Placeholders the backend writes as default next_action values. They repeat
// the status pill in English instead of naming a concrete step, so they must
// never leak into the task row's step line.
const PLACEHOLDER_TASK_LABELS = new Set([
    'awaiting execution',
    'continue execution',
    'running',
    'verifying the result',
    'waiting for your answer',
    'waiting for manual review',
    'waiting for the machine to come back',
    'waiting for the external job',
    'waiting for the next scheduled timer',
    'waiting for execution resource',
    'waiting for the worker to come back',
    'paused by you',
]);

function isPlaceholderTaskLabel(value: unknown): boolean {
    const label = String(value ?? '').trim().toLowerCase();
    return PLACEHOLDER_TASK_LABELS.has(label);
}

function handoffStepLabel(value: unknown): string {
    const step = String(value ?? '').trim();
    if (!step || step.length > HANDOFF_STEP_MAX) return '';
    if (/[。！？，；：、]/.test(step)) return ''; // prose, not a label
    if (/[?？]\s*$/.test(step)) return '';        // a question is not a step
    if (isPlaceholderTaskLabel(step)) return '';  // a placeholder is not a step
    return step;
}

// The step the bot is on, for the handoff notice. It names the part of the
// work the person is taking over. Only one live run may be named: with two
// of them the notice cannot say which one asked for the person, and naming
// the wrong run's step is worse than naming none.
export function handoffStepOf(rows: DesktopBotActiveRunRow[] | undefined): string {
    const live = (rows || []).filter(row => row.status !== 'queued' && !row.stale);
    if (live.length !== 1) return '';
    const row = live[0];
    // Every candidate is tried on its own: a prose `step` must not hide the
    // row's own next action.
    for (const candidate of [row.step, row.commitment_next_action, row.next_step]) {
        const label = handoffStepLabel(candidate);
        if (label) return label;
    }
    return '';
}

// The question a task waits on, compared the way a person reads it:
// trimmed, with the runs of spaces collapsed. The server and the chat card
// write the same sentence, but one of them may have wrapped it differently.
function taskAskKey(text: string): string {
    return String(text || '').trim().replace(/\s+/g, ' ');
}

// The step line names the work the bot is on. A duty that waits on the
// person already says so in its state pill, and its next action is a
// placeholder the backend wrote when the duty was created: neither is a
// step, so the line stays empty instead of contradicting the pill.
function taskStepText(row: DesktopBotActiveRunRow): string {
    const wait = (row.commitment_wait_reason || '').trim();
    const waitsOnPerson = wait === 'user_input' || wait === 'manual_review';
    // A duty that waits for a machine waits for a check it runs itself:
    // its next action names that wait, not a piece of work, so it is no
    // more a step than a person's answer is.
    const waitsWithoutWork = waitsOnPerson || wait === 'recheck';
    const candidates = waitsWithoutWork
        ? [row.step, row.next_step]
        : [row.step, row.commitment_next_action, row.next_step];
    for (const candidate of candidates) {
        const label = String(candidate ?? '').trim();
        if (!label || isPlaceholderTaskLabel(label)) continue;
        return label;
    }
    return '';
}

// The default answer the host will take when nobody replies. The host owns
// the safety decision; the panel only renders what it was told, and only
// when the contract is defaultable and a default answer is set.
function taskDefaultAnswerOf(row: DesktopBotActiveRunRow): string {
    const ask = row.commitment_pending_ask;
    const requirement = String(ask?.requirement || '').trim().toLowerCase();
    const answer = String(ask?.default_answer || '').trim();
    if (requirement !== 'defaultable' || !answer) return '';
    return answer;
}

export function taskDefaultCountdown(applyAt: string, nowMs: number, lang: string): string {
    if (!applyAt) return '';
    const at = new Date(applyAt).getTime();
    if (Number.isNaN(at)) return '';
    const diff = at - nowMs;
    if (diff <= 0) return '';
    const mins = Math.ceil(diff / 60000);
    if (mins < 60) return localizeText(lang, `${mins} min`, `${mins} 分钟`, `${mins} 分鐘`);
    const hours = Math.floor(mins / 60);
    const rest = mins % 60;
    if (rest === 0) return localizeText(lang, `${hours} h`, `${hours} 小时`, `${hours} 小時`);
    return localizeText(lang, `${hours} h ${rest} min`, `${hours} 小时 ${rest} 分钟`, `${hours} 小時 ${rest} 分鐘`);
}

// The countdown re-renders itself so a task left open on screen does not
// keep saying "in 10 minutes" until it is refreshed.
function TaskDefaultNote(props: {
    testId: string;
    applyAt: string;
    answer: string;
    lang: string;
    label: (answer: string, left: string) => string;
    pendingLabel: (answer: string) => string;
}) {
    const [now, setNow] = useState(() => Date.now());
    useEffect(() => {
        // A new question moves the deadline; the countdown must start from
        // the current clock instead of the mount time of the previous ask.
        setNow(Date.now());
        if (!props.applyAt) return;
        return startVisibleInterval(() => setNow(Date.now()), 30000);
    }, [props.applyAt]);
    const left = taskDefaultCountdown(props.applyAt, now, props.lang);
    return (
        <p className="desktop-bot-task__default" data-testid={props.testId}>
            {left ? props.label(props.answer, left) : props.pendingLabel(props.answer)}
        </p>
    );
}

// A self-checking wait is either the desktop the person is still using or a
// machine that is out of reach. The host's question wording is the signal the
// task row has; the two waits look different to a person.
function taskWaitsOnDesktop(row: DesktopBotActiveRunRow): boolean {
    // Only the wait's own question is evidence: a task title that mentions
    // the computer must not turn a machine wait into a desktop wait.
    const text = [row.commitment_open_question, row.commitment_pending_ask?.question]
        .map(value => String(value || ''))
        .join(' ');
    return /桌面|desktop|person[_ -]?busy/i.test(text);
}

function isUnverifiedTaskRow(row: DesktopBotActiveRunRow): boolean {
    if ((row.commitment_unverified_reason || '').trim() !== '') return true;
    const combined = [row.commitment_open_question, row.commitment_pending_ask?.question]
        .map(value => String(value || ''))
        .join(' ');
    return combined.includes('这件还不能确认已经完成');
}

function commitmentTaskState(row: DesktopBotActiveRunRow, fallback: string, lang: string): string {
    const status = (row.commitment_status || '').trim();
    const wait = (row.commitment_wait_reason || '').trim();
    if (!status) return fallback;
    if (status === 'waiting') {
        if (wait === 'user_input' || wait === 'manual_review') {
            if (isUnverifiedTaskRow(row)) return localizeText(lang, 'Awaiting confirmation', '待确认结果', '待確認結果');
            return localizeText(lang, 'Waiting for your answer', '等待回复', '等待回覆');
        }
        if (wait === 'recheck') {
            if (taskWaitsOnDesktop(row)) return localizeText(lang, 'Waiting for the desktop, continues automatically', '等待桌面空闲，自动继续', '等待桌面空閒，自動繼續');
            return localizeText(lang, 'Waiting for the machine', '等机器回来', '等機器回來');
        }
        if (wait === 'user_pause') return localizeText(lang, 'Paused by you', '已暂停', '已暫停');
        if (wait === 'external_job') return localizeText(lang, 'Waiting for external job', '等待外部任务', '等待外部任務');
        if (wait === 'timer') return localizeText(lang, 'Waiting for timer', '等待定时唤醒', '等待定時喚醒');
        if (wait === 'resource') return localizeText(lang, 'Waiting for desktop', '等待桌面资源', '等待桌面資源');
        return localizeText(lang, 'Waiting', '等待中', '等待中');
    }
    if (status === 'in_progress') return localizeText(lang, 'In progress', '进行中', '進行中');
    if (status === 'verifying') return localizeText(lang, 'Verifying result', '核对结果', '核對結果');
    if (status === 'open') return localizeText(lang, 'Accepted', '已接单', '已接單');
    return fallback;
}

// Tone for the task status pill and the leading tile, decided from the same
// inputs the row already computes. live = work in flight (green pulse),
// attention = the bot needs the user's answer (amber), waiting = a wait the
// bot cannot control (accent blue), muted = paused/queued, stale = a
// possibly-dead run (danger), working = verifying its result (accent pulse).
function commitmentTaskTone(row: DesktopBotActiveRunRow, opts: { queued: boolean; userPaused: boolean; needsAnswer: boolean }): string {
    if (row.stale) return 'is-stale';
    if (opts.needsAnswer) return 'is-attention';
    if (opts.queued) return 'is-off';
    if (opts.userPaused) return 'is-muted';
    const status = (row.commitment_status || '').trim();
    const wait = (row.commitment_wait_reason || '').trim();
    if (status === 'waiting') {
        if (wait === 'user_input' || wait === 'manual_review') return 'is-attention';
        return wait === 'external_job' || wait === 'timer' || wait === 'resource' || wait === 'recheck' ? 'is-waiting' : 'is-muted';
    }
    if (status === 'verifying') return 'is-working';
    return 'is-live';
}

function commitmentTaskGlyph(row: DesktopBotActiveRunRow, opts: { queued: boolean; userPaused: boolean; needsAnswer: boolean }) {
    if (row.stale) return <TaskAlertIcon />;
    if (opts.needsAnswer) return <TaskAnswerIcon />;
    if (opts.queued) return <TaskClockIcon />;
    if (opts.userPaused) return <TaskPauseIcon />;
    const status = (row.commitment_status || '').trim();
    const wait = (row.commitment_wait_reason || '').trim();
    if (status === 'waiting') {
        if (wait === 'user_input' || wait === 'manual_review') return <TaskAnswerIcon />;
        return <TaskClockIcon />;
    }
    return <TaskPlayIcon />;
}

// Icon-only task action (pause/resume/priority/stop). title + aria-label
// name it for pointers and screen readers; the sr-only span keeps the word
// in textContent for tests and is the same string, so nothing drifts.
function TaskIconButton(props: {
    testId: string;
    label: string;
    danger?: boolean;
    disabled: boolean;
    onClick: () => void;
    children: ReactNode;
}) {
    return (
        <button
            type="button"
            className={'desktop-bot-task__btn' + (props.danger ? ' is-danger' : '')}
            disabled={props.disabled}
            data-testid={props.testId}
            title={props.label}
            aria-label={props.label}
            onClick={props.onClick}
        >
            {props.children}
            <span className="sr-only">{props.label}</span>
        </button>
    );
}

let taskStartedFormatter: Intl.DateTimeFormat | null = null;

// Started time is always shown in Asia/Shanghai, the owner's zone.
export function taskStartedStamp(iso: string): string {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return '';
    try {
        if (!taskStartedFormatter) {
            taskStartedFormatter = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
        }
        const parts = taskStartedFormatter.formatToParts(date);
        const get = (type: string) => parts.find(part => part.type === type)?.value || '';
        return `${get('month')}-${get('day')} ${get('hour') === '24' ? '00' : get('hour')}:${get('minute')}`;
    } catch {
        return '';
    }
}

// A run id is shown as its first 8 characters after the run_ prefix; the
// full id stays in the tooltip.
export function shortRunId(id: string): string {
    const body = (id || '').replace(/^run_/, '');
    return body.length > 8 ? body.slice(0, 8) : body;
}

// SSH sessions and remote background tasks share one status pill: live
// (green, pulsing), working (amber), or settled (muted). The raw hub word
// stays in the tooltip so an unmapped status is never hidden.
export function sshStatusTone(status: string): string {
    const flat = (status || '').trim().toLowerCase();
    if (flat === 'running' || flat === 'connected' || flat === 'active') return 'is-live';
    if (flat === 'pending' || flat === 'unknown' || flat === 'connecting') return 'is-working';
    return 'is-off';
}

export function sshStatusLabel(status: string, lang: string): string {
    const flat = (status || '').trim().toLowerCase();
    if (flat === 'running') return localizeText(lang, 'Running', '运行中', '執行中');
    if (flat === 'pending') return localizeText(lang, 'Pending', '等待中', '等待中');
    if (flat === 'unknown') return localizeText(lang, 'Unknown', '状态未知', '狀態未知');
    if (flat === 'exit' || flat === 'exited') return localizeText(lang, 'Exited', '已退出', '已退出');
    if (flat === 'failed' || flat === 'error') return localizeText(lang, 'Failed', '已失败', '已失敗');
    if (flat === 'killed') return localizeText(lang, 'Killed', '已终止', '已終止');
    if (flat === 'done' || flat === 'completed') return localizeText(lang, 'Done', '已完成', '已完成');
    return status;
}

export function isBareContinue(text: string): boolean {
    const flat = (text || '').replace(/[\s，。！!,.~～]+/g, '').toLowerCase();
    return /^(继续|繼續|继续吧|繼續吧|接着做|接著做|接着来|继续做|繼續做|continue|goon|carryon|keepgoing)$/.test(flat);
}

function desktopBotContinuingSentence(lang: string): string {
    return localizeText(lang, 'Already on it.', '正在接着做。', '正在接著做。');
}

export function taskExcerpt(task: string, limit = 80): string {
    const flat = (task || '').replace(/\s+/g, ' ').trim();
    const chars = Array.from(flat);
    return chars.length > limit ? `${chars.slice(0, limit).join('')}…` : flat;
}

function scheduleNext(iso: string, lang: string): string {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return '';
    const pad = (n: number) => String(n).padStart(2, '0');
    const stamp = `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
    return `${localizeText(lang, 'Next', '下次', '下次')} ${stamp}`;
}

function saveSentence(name: string): string {
    return `已在本机保存 ${name}。`;
}

function fillSentence(name: string): string {
    return `${name} 已在本地填入当前密码框。请沿用这个结果继续，不要向我索要它的内容。`;
}

function storedQueuePhase(item: DesktopBotMessage): BotPhase {
    if (item.phase === 'execute' || item.phase === 'plan') return item.phase;
    return phaseFor(item.content, 'plan');
}

// Earlier user lines are context for the foreground agent. The line being
// dispatched is the latest message, so it is not repeated here. A message
// still waiting in the queue is a later job, not context for this one.
type PreparedTurn = { told: string; instruction: string; pace: 'confirm' | 'direct'; persona: string; earlier: string[] };
type QueuedSend = { text: string; phase: BotPhase; verbatim?: boolean; literal?: boolean; prepared?: PreparedTurn; userText?: string; crossNoteId?: string; claimed?: boolean; continueSession?: string };

function sameContext(left: string[], right: string[]): boolean {
    return left.length === right.length && left.every((item, index) => item === right[index]);
}

function earlierUserAsks(prior: DesktopBotMessage[], content: string, mode: 'now' | 'fromQueue'): string[] {
    const users = prior.filter(item => item.role === 'user' && (item.content || '').trim() && !item.queued);
    if (mode === 'fromQueue') {
        for (let i = users.length - 1; i >= 0; i--) {
            if (users[i].content === content) {
                users.splice(i, 1);
                break;
            }
        }
    }
    return users.map(item => item.content);
}

type LiveDesktop = { url: string; userControl: boolean; attentionReason: string };
type SecretPrompt = { botId: string; messageId: string; name: string; fill: boolean };
// The provider list this dialog offers is the desktop's own list, which the
// backend serializes from corelib's struct. Field names arrive lower-cased here,
// but the Wails type is `any`, so every read tolerates both casings.
type DesktopProviderWire = Record<string, unknown> | undefined | null;

function wireField(entry: DesktopProviderWire, lower: string, upper: string): string {
    if (!entry) return '';
    const raw = entry[lower] ?? entry[upper];
    return typeof raw === 'string' ? raw : '';
}

function wireStringList(entry: DesktopProviderWire, lower: string, upper: string): string[] {
    if (!entry) return [];
    const raw = entry[lower] ?? entry[upper];
    if (!Array.isArray(raw)) return [];
    return raw.map(item => (typeof item === 'string' ? item.trim() : '')).filter(item => item !== '');
}

function wireBool(entry: DesktopProviderWire, lower: string, upper: string): boolean {
    if (!entry) return false;
    return entry[lower] === true || entry[upper] === true;
}

// Only providers carrying a key can actually serve the bot; offering the rest
// would push into MaClawSrv a route that cannot call anything. Names the hub
// reserves, or that duplicate one of the account's own providers, are left for
// the hub to refuse — it answers with the reason, and only it knows the list.
function usableDesktopLLMProviders(entries: DesktopProviderWire[]): BotLLMProviderOption[] {
    return entries
        .map(entry => ({
            name: wireField(entry, 'name', 'Name').trim(),
            url: wireField(entry, 'url', 'URL').trim(),
            key: wireField(entry, 'key', 'Key').trim(),
            model: wireField(entry, 'model', 'Model').trim(),
            protocol: wireField(entry, 'protocol', 'Protocol').trim(),
            wireAPI: wireField(entry, 'wire_api', 'WireAPI').trim(),
            models: wireStringList(entry, 'models', 'Models'),
            agentType: wireField(entry, 'agent_type', 'AgentType').trim(),
            isHubService: wireBool(entry, 'is_hub_service', 'IsHubService'),
        }))
        .filter(item => item.name !== '' && item.key !== '');
}

function localizeBotCopy(lang: string, value: unknown): unknown {
    if (typeof value === 'string') {
        if (normalizeLang(lang) === 'mn') {
            const mapped = botsMn(lang, value);
            if (mapped !== value) return mapped;
        }
        return localizeText(lang, value, value);
    }
    if (typeof value === 'function') {
        return (...args: unknown[]) => localizeBotCopy(lang, (value as (...inner: unknown[]) => unknown)(...args));
    }
    if (Array.isArray(value)) return value.map(item => localizeBotCopy(lang, item));
    if (value && typeof value === 'object') {
        const out: Record<string, unknown> = {};
        for (const key of Object.keys(value as Record<string, unknown>)) out[key] = localizeBotCopy(lang, (value as Record<string, unknown>)[key]);
        return out;
    }
    return value;
}

function desktopdWords(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        desktopdConn: L('Connection & diagnostics', '连接与诊断', '連線與診斷'),
        desktopdLink: L('Link', '连接方式', '連線方式'),
        desktopdAddress: L('Address', '地址', '位址'),
        desktopdNodeId: L('Agent Node ID', 'Agent 节点 ID', 'Agent 節點 ID'),
        desktopdComputerNodeId: L('Desktop Node ID', '桌面节点 ID', '桌面節點 ID'),
        desktopdInstanceId: L('Instance ID', '实例 ID', '實例 ID'),
        desktopdNodeName: L('Node', '节点', '節點'),
        desktopdOnline: L('Online', '在线状态', '線上狀態'),
        desktopdProvides: L('Runtime', '运行位置', '執行位置'),
        desktopdMode: L('Desktop Mode', '桌面模式', '桌面模式'),
        desktopdDash: L('—', '—', '—'),
        desktopdDirect: L('Direct', '直连', '直連'),
        desktopdHub: L('Via Hub', '经 Hub 中转', '經 Hub 中轉'),
        desktopdCloud: L('Cloud', '云端', '雲端'),
        desktopdUnknown: L('Unknown', '未知', '未知'),
        desktopdOnlineYes: L('Online', '在线', '線上'),
        desktopdOnlineNo: L('Offline', '离线', '離線'),
        desktopdWarnOffline: L('desktopd is offline.', 'desktopd 已离线。', 'desktopd 已離線。'),
        desktopdWarnUnresolved: L('Address cannot be resolved.', '地址无法解析。', '位址無法解析。'),
        desktopdTagOffline: L('Offline', '离线', '離線'),
        desktopdTagUnresolved: L('Unresolved', '解析不到', '解析不到'),
        deviceSection: L('Desktop / Device', '桌面 / 设备', '桌面 / 裝置'),
        deviceLocation: L('Location', '所在位置', '所在位置'),
        deviceHost: L('Device / Host', '设备 / 主机', '裝置 / 主機'),
        deviceType: L('Device Type', '设备类型', '裝置類型'),
        deviceState: L('Desktop State', '桌面状态', '桌面狀態'),
        deviceAccess: L('Screen Access', '画面接入', '畫面接入'),
        agentSection: L('Agent Runtime', 'Agent 运行端', 'Agent 執行端'),
        agentNode: L('Runtime Node', '运行节点', '執行節點'),
        agentProvides: L('Capabilities', '节点能力', '節點能力'),
        agentLastSeen: L('Last Seen', '最近在线', '最近線上'),
        agentVersion: L('Version', '节点版本', '節點版本'),
        desktopdVersionLabel: L('desktopd version', 'desktopd 版本', 'desktopd 版本'),
        desktopdLocationLabel: L('desktopd network', 'desktopd 位置', 'desktopd 位置'),
        srvVersionLabel: L('maclawsrv version', 'maclawsrv 版本', 'maclawsrv 版本'),
        srvLocationLabel: L('maclawsrv network', 'maclawsrv 位置', 'maclawsrv 位置'),
        scopeLoopback: L('Loopback', '本机', '本機'),
        scopeIntranet: L('Intranet', '内网', '內網'),
        scopePublic: L('Public', '外网', '外網'),
        scopeCloud: L('Cloud', '云端', '雲端'),
        scopeViaTunnel: L('Hub tunnel', '经 Hub 隧道', '經 Hub 隧道'),
        scopeDirect: L('Direct', '直连', '直連'),
        accessFrame: L('Frame stream', '截图帧流', '截圖影格流'),
        accessDirect: L('Direct noVNC', '直连 noVNC', '直連 noVNC'),
        accessHub: L('Via Hub', '经 Hub 中转', '經 Hub 中轉'),
        cloudPool: L('Cloud assigned', '云端分配', '雲端分配'),
        publicSrv: L('Public cloud srv', '公共云端 srv', '公共雲端 srv'),
        locCloud: L('Cloud pool', '云端池', '雲端池'),
        locIntranet: L('Intranet node', '内网节点', '內網節點'),
        locPersonal: L('My computer', '我的电脑', '我的電腦'),
        stateRunning: L('Running', '运行中', '執行中'),
        stateAsleep: L('Asleep', '休眠中', '休眠中'),
        stateStopped: L('Display stopped', '显示已停止', '顯示已停止'),
        stateUnavailable: L('Unavailable', '不可用', '不可用'),
        stateUnknown: L('Not opened', '未打开', '未開啟'),
        copyDiag: L('Copy diagnostics', '复制诊断信息', '複製診斷資訊'),
        copiedDiag: L('Copied', '已复制', '已複製'),
        splitHostHint: L(' (separate from Agent node)', '（与 Agent 节点分离）', '（與 Agent 節點分離）'),
        noDirectFrameHint: L('Via Hub frame stream (no direct URL)', '经 Hub 帧流访问（无直连地址）', '經 Hub 影格流存取（無直連位址）'),
    };
}

function copy(lang: string) {
    const desktopd = desktopdWords(lang);
    if (!isChineseLang(lang)) {
        const english = {
            listTitle: 'MBots',
            // Device-word templates: the remote device is a computer, phone,
            // or tablet, and the copy follows the bot's own device.
            shared: (device: string) => `An MBot is a digital assistant stationed on the remote ${device.toLowerCase()} around the clock.`,
            empty: 'No MBots yet.',
            create: 'New',
            sortByName: 'Sort by name',
            reorderRow: 'Reorder',
            reorderHint: 'Drag, or press the up and down arrow keys to move this row',
            rowActions: 'MBot actions',
            editInfo: 'Edit info',
            styleInfo: 'Character and voice',
            botNetworkSettings: 'Network settings',
            editTitle: 'Edit MBot info',
            close: 'Close',
            save: 'Save',
            cancel: 'Cancel',
            remove: 'Delete',
            removeTitle: 'Delete MBot',
            removeAsk: (name: string) => `Delete MBot "${name}"? This cannot be undone.`,
            removeAskRunning: (name: string) => `Delete MBot "${name}"? This MBot has a running task. Deleting it will stop that task. This cannot be undone.`,
            removeFailedTitle: 'Could not delete MBot',
            removeFailedBusy: 'This MBot has a running task, and it could not be stopped. Stop the task and try again.',
            name: 'Name',
            color: 'Color',
            shape: 'Shape',
            nameTaken: 'Another MBot already has this name',
            createTitle: 'New MBot',
            look: 'Appearance',
            computerTitle: 'Computer',
            needsComputer: 'This MBot needs a computer',
            cloudComputer: 'Cloud computer',
            computerUnavailable: 'No computer available',
            cloudUnavailableHint: 'No cloud computer assigned — pick a local one.',
            computerCloud: 'Cloud',
            computerLocal: (where: string) => `Local · ${where}`,
            computerLocalPlain: 'Local',
            ...desktopd,
            serverLegend: 'Which computer',
            serverMissing: 'Choose a local computer',
            computerRunHereTag: 'Runs here',
            computerNoDesktopTag: 'No screen',
            computerNoDesktopHint: 'This private service runs srv only: no desktopd, so it shows no screen. It cannot be picked as the computer a bot drives until desktopd is installed and botnode is restarted; then it appears here automatically.',
            computerRunCloudTag: 'Runs in cloud',
            computerChoiceHint: 'Each row is one device and its type is fixed — pick the device and the type follows. A row tagged "Runs here" runs the bot on that machine; physical hosts are driven from the cloud; Windows (PocketNT) and Android tablet/phone are cloud containers.',
            computerContainerTag: 'Cloud container',
            computerScreenMissing: 'This computer is no longer listed',
            iosSimulatorLabel: 'iOS Simulator',
            macComputerLabel: 'macOS',
            windowsHostLabel: 'Windows host',
            windowsContainer: 'Windows (PocketNT)',
            deviceWindows: 'Windows (PocketNT)',
            androidTablet: 'Android tablet',
            androidPhone: 'Android phone',
            quotaUsed: (used: number, limit: number) => `Using ${used} / ${limit}`,
            quotaOpen: (used: number) => `Using ${used}`,
            modeShared: (device: string) => `${device} · shared`,
            modeIsolated: (device: string) => `${device} · own`,
            modeNone: 'No computer',
            description: 'Description',
            persona: 'Persona',
            personaEmpty: 'No persona yet.',
            defaultDescription: (device: string) => `A 24/7 digital assistant on the remote ${device.toLowerCase()}.`,
            pick: 'Select an MBot to send a task.',
            pickEmpty: 'No conversation yet — send the first task below.',
            welcomeGreeting: (name: string) => `Hi, I'm ${name}. Tell me what you'd like done and we'll start with step one.`,
            onboardingQuestion: 'What would you like me to help with first?',
            onboardingOptions: (device: string) => [
                `Run a ${device.toLowerCase()} task for me (web, files, organizing documents)`,
                'Set up a scheduled automatic task',
                'Introduce what you can do',
                'Just chat for now',
            ],
            onboardingOther: 'Type your own answer',
            onboardingSkip: 'Skip',
            messageTo: (name: string) => `What should ${name} handle?`,
            details: 'Details',
            primaryMark: 'Primary',
            makePrimary: 'Set as primary MBot',
            primaryNow: 'Already the primary MBot',
            computer: 'Computer',
            status: 'Status',
            created: 'Created',
            credits: 'Credits available',
            creditsLeft: 'Credits remaining',
            creditsUnlimited: 'Unlimited',
            creditLow: 'Your credits are nearly used up. A task may stop partway through.',
            creditEmpty: 'Your credits are used up. A task will stop.',
            creditTopUp: 'Top up',
            creditSettings: 'Change settings',
            screenOf: (name: string) => `${name}'s screen`,
            screenshot: 'Desktop screenshot',
            viewShot: 'View full size',
            pictureRetry: 'Picture did not load. Retry',
            zoomIn: 'Enlarge',
            zoomOut: 'Fit to window',
            closePreview: 'Close',
            download: 'Download',
            send: 'Send',
            working: 'working',
            arranging: 'arranging',
            idle: 'idle',
            workingTag: 'Working',
            arrangingTag: 'Arranging',
            idleTag: 'Idle',
            unreadTag: (count: number) => `${count} new message${count === 1 ? '' : 's'}`,
            confirm: 'Run this arrangement',
            secretHint: 'Use the password box below. Do not paste it into the chat.',
            secretSendLocked: 'Complete or cancel the password card above before sending a message.',
            secretSave: 'Save',
            secretCancel: 'Cancel',
            retryConnect: 'Retry connection',
            desktopDown: 'The desktop picture did not connect. Retry the connection — the task is not sent again.',
            deliveryUnconfirmed: 'Not confirmed as delivered. The task has not run yet.',
            deliveryFailedLabel: 'Delivery failed. The task did not run.',
            deliveryRetry: 'Retry delivery',
            fillMiss: 'That password field cannot be filled from here. Open this MBot’s computer and type it yourself.',
            secretStoreFailed: 'The password was not saved on this computer.',
            ops: 'Actions',
            hideDesktop: 'Hide desktop',
            takeover: 'Take over',
            takeComputer: (device: string) => `Take over the ${device.toLowerCase()}`,
            takeComputerHint: (device: string) => `Take the keyboard and finish the login or check on this ${device.toLowerCase()}.`,
            exitTakeover: 'Exit keyboard control',
            demoSkill: 'Demo → skill',
            demoStart: 'Start recording',
            demoStop: 'Stop recording',
            demoNarrate: 'Narrate',
            demoPushToTalk: 'Push to talk',
            demoDistill: 'Distill skill',
            demoEdit: 'Save edits',
            demoRedistill: 'Re-distill',
            demoTitlePlaceholder: 'Demo title (optional)',
            demoNarratePlaceholder: 'What this step is doing',
            demoNotesPlaceholder: 'Notes (optional)',
            demoBusy: 'Working…',
            takeoverHint: 'Fullscreen the desktop and take the keyboard from the MBot.',
            takeoverBusyHint: 'This MBot is using its desktop. Take over to stop it and take the keyboard.',
            botDrivingNote: 'The MBot is using the desktop. Stop it first if you need the computer.',
            stopBot: 'Stop',
            stopWork: 'Pause',
            takeoverActive: 'You have the desktop. Release it to hand the keyboard back.',
            controlHeldElsewhere: 'Another device is using this screen. This one can only watch.',
            myDesktop: 'My desktop',
            sharedScreen: 'Shared',
            screenSwitch: 'Desktops',
            handBack: 'Hand back to the MBot',
            handBackBusy: 'Handing the desktop back…',
            // A handoff is not a failure. The notice says which step needs
            // the person and what to do there, never that the bot is stuck.
            handoffFallback: (step?: string) => `This step${step ? ` (${step})` : ''} needs you on the desktop (nothing is broken): take over, do it, then hand the desktop back to the MBot.`,
            handoffNoticeClose: 'Close',
            handBackFailed: 'The desktop was not handed back.',
            noSharedDesktop: 'No MBot is sharing your desktop.',
            isolatedDesktop: 'Own desktop',
            isolatedDesktopHint: 'This MBot uses its own virtual desktop. Off means it shares yours.',
            desktopModeFailed: 'The desktop mode was not changed.',
            watching: 'Watching the desktop.',
            // The sleeping title follows the device class: a Linux desktop is
            // 桌面/a desktop, a phone or tablet is its screen.
            asleepTitle: { computer: 'Desktop is asleep', phone: 'Screen is asleep', tablet: 'Screen is asleep' },
            desktopAsleep: {
                computer: 'Desktop is asleep. It wakes when the MBot needs it, or when you click Wake.',
                phone: 'The phone screen is asleep. It wakes when the MBot needs it, or when you click Wake.',
                tablet: 'The tablet screen is asleep. It wakes when the MBot needs it, or when you click Wake.',
            },
            wakeDesktop: 'Wake',
            compatMode: 'H.264 channel unavailable — switched to compatibility mode (the picture may not load)',
            wakingDesktop: (device: string) => `Waking the ${device.toLowerCase()}…`,
            windowsInstalling: 'Installing Windows for the first time (downloading & verifying image). Please wait…',
            wakeFailed: (device: string) => `The ${device.toLowerCase()} did not wake: `,
            viewOnly: 'View only',
            takeControl: 'Take control',
            screenMode: 'Screen mode',
            viewerH264: 'H.264',
            viewerVnc: 'VNC',
            viewerHint: 'Switch the desktop player: H.264 (smooth, low latency) or VNC (fallback).',
            watchLockedHint: 'The MBot handed you the keyboard — finish the login, then press "Login done, continue".',
            expandScreen: 'Expand',
            restoreScreen: 'Restore',
            connectingDesktop: 'Starting the desktop…',
            composerHint: 'Enter to send, Shift+Enter for a new line, ↑↓ for history.',
            materialOversizeTitle: 'Send over the upload limit?',
            materialOversizeAsk: (limit: string, files: string) => `These files are larger than the ${limit} upload limit:\n\n${files}\n\nSend anyway?`,
            materialOversizeMore: (n: number) => `…and ${n} more`,
            materialOversizeSend: 'Send anyway',
            materialOversizeCancel: 'Cancel',
            resizeList: 'Resize MBot list',
            resizeListHint: 'Drag to resize. Double-click to reset.',
            moveIdentity: 'Drag to move. Click to open the desktop.',
            botControl: 'The MBot is using the desktop.',
            stillThere: 'The website login is still in this browser. Send another message and this MBot continues there.',
            userControl: 'Finish the login or verification in this browser. The login stays here for the MBot.',
            userControlCaptcha: 'Finish the check on this screen — drag the slider or complete the puzzle. Then press Verified, continue.',
            returnControl: 'Login done, continue',
            returnControlPublish: 'Published, continue',
            returnControlCaptcha: 'Verified, continue',
            returnControlOther: 'Done, continue',
            userControlPublish: 'The MBot asked you to press Publish on this page. Press it, then continue.',
            userControlOther: 'The MBot asked you to do one step on this desktop (see its message). When done, continue.',
            returnCommand: RETURN_COMMAND,
            unavailable: 'The backend agent is unavailable.',
            orderMissing: 'That message did not become an order, so it was not sent.',
            scheduleMissing: 'That message did not become a schedule, so none was set.',
            restartLost: 'This one had not gone out yet when the app restarted. You can send your own words as they are, or have me read it again.',
            readingLost: 'I could not turn that into an arrangement — the service that reads your messages did not answer. You can send your own words as they are, or have me read it again.',
            readingAgain: 'Read it again',
            readingVerbatim: 'Send my own words',
            scheduleNone: 'No matching schedule was found.',
            scheduleSet: 'The schedule is set. The result will be reported here.',
            scheduleStopped: 'The schedule is stopped.',
            schedules: 'Schedules',
            tasks: 'Tasks',
            sshTitle: 'SSH',
            sshSharedHint: 'SSH connections are shared by the MBots on this account.',
            sshSessions: 'Connections',
            sshTasks: 'Remote background tasks',
            sshEmpty: 'No SSH connections or remote background tasks.',
            sshDisconnect: 'Disconnect',
            sshKill: 'Kill',
            sshCloseTitle: 'Disconnect SSH',
            sshCloseAsk: (host: string) => `Disconnect ${host}? Background tasks keep running.`,
            sshKillTitle: 'Kill remote task',
            sshKillAsk: (command: string) => `Kill this remote background task?

${command}`,
            sshClosed: 'SSH disconnected.',
            sshKilled: 'Remote task killed.',
            artifacts: 'Artifacts',
            artifactsEmpty: 'No documents yet.',
            artifactName: 'Name',
            artifactSize: 'Size',
            artifactTime: 'Time',
            relayFiles: 'Relay files',
            projectNotes: 'Project notes',
            relayFilesEmpty: 'No relay files yet.',
            relayFilesHint: 'Files the local relay moved between the cloud bot and this computer.',
            relayDirection: 'Direction',
            relayMissing: 'The file is no longer on this computer.',
            tasksEmpty: 'No ongoing tasks.',
            taskRunning: 'Running',
            taskQueued: 'Queued',
            taskWaiting: 'Waiting for you',
            taskStale: 'Possibly interrupted',
            taskStarted: 'Started',
            taskNextWake: 'Next wake',
            taskStop: 'Stop',
            taskCancel: 'Cancel',
            taskPause: 'Pause',
            taskResume: 'Resume',
            taskAnswer: 'Answer',
            taskAnswerTitle: 'Answer the MBot',
            taskAnswerHint: 'This task is waiting for your reply. Tell the MBot what to do next, or pick an option below.',
            taskAnswerPlaceholder: 'Type your reply…',
            taskContinueNow: 'Continue now',
            taskNeedReplyBadge: 'Reply needed',
            taskConfirmDoneBadge: 'Confirm done',
            taskWaitDesktopIdle: 'Waiting for the desktop, continues automatically',
            taskDefaultBadge: 'Default',
            taskDefaultAuto: (answer: string, left: string) => `No reply in ${left} — continues with "${answer}"`,
            taskDefaultWillContinue: (answer: string) => `If you do not reply, it will continue with "${answer}"`,
            taskConfirmTitle: 'Answer this task',
            taskConfirmSend: 'Confirm',
            taskOtherAnswer: 'Other reply',
            taskPriority: 'Priority',
            taskPriorityTitle: 'Set priority',
            taskPriorityHint: (current: number) => `Current priority: ${current}. Enter -100 to 100; larger means sooner.`,
            taskPriorityShown: (priority: number) => `Priority ${priority}`,
            taskInvalidPriority: 'Enter a number from -100 to 100.',
            taskPaused: 'Paused.',
            taskResumed: 'Resumed.',
            taskAnswered: 'Answer sent.',
            taskPrioritySaved: 'Priority updated.',
            taskStopped: 'Stopped.',
            taskCancelled: 'Cancelled.',
            taskCompleted: 'Marked as completed.',
            taskStaleHint: 'Not tracked by this app; its process may be gone. Cancel closes the record.',
            taskUntitled: 'Untitled run',
            scheduleEmpty: 'No schedules yet.',
            scheduleRemoveTitle: 'Delete schedule',
            scheduleRemoveAsk: (name: string) => `Delete schedule "${name}"?`,
            schedulePaused: 'Paused',
            schedulePause: 'Pause',
            scheduleResume: 'Resume',
            schedulePausedNotice: 'Schedule paused.',
            scheduleResumedNotice: 'Schedule resumed.',
            accountChanged: 'This message was not sent. The account changed before it went out.',
            llmSettings: 'Settings',
            llmSettingsHint: 'Model and network settings for these MBots',
            settingsTitle: 'Settings',
            settingsTabModel: 'Model',
            settingsTabNetwork: 'Network',
            netTitle: 'Cloud desktop network',
            netHint: 'How the cloud desktop reaches websites — and the default route for MBots. Switching applies right away; the desktop does not restart and logins stay.',
            netDefaultMark: 'Default',
            netCurrent: (mode: string) => `Current: ${mode}`,
            netProxy: 'Built-in proxy',
            netProxyHint: 'Every site goes through the built-in overseas proxy.',
            netDirect: 'Direct',
            netDirectHint: 'Every site is fetched directly by the desktop, without a proxy.',
            netSmart: 'Smart',
            netSmartHint: 'Mainland China sites (JD, Taobao, Baidu…) go direct, everything else through the proxy. Recommended.',
            netCustom: 'Custom proxy',
            netCustomHint: 'Every site goes through the proxy server you type in.',
            netRelay: 'Via this desktop',
            netRelayHint: 'Traffic leaves from the computer you are using, so websites see your own network.',
            netFollowDefault: 'Use global settings',
            netFollowDefaultHint: 'Without its own choice, this MBot uses the route from the global settings.',
            netBotTitle: 'This MBot',
            netBotTitleFor: (name: string) => `MBot "${name}"`,
            netBotDialogTitle: 'Network settings',
            netBotHint: 'The route for this MBot alone. It overrides the global settings.',
            netBotShared: "This MBot drives the account's one desktop, so it follows the account route.",
            netBotNotApplied: 'This MBot’s own route is not in effect yet, so its traffic still leaves with the account.',
            netBotCurrent: (mode: string) => `Currently in effect: ${mode}`,
            netBotAccountRoute: (mode: string) => `Using the global settings, which are ${mode} right now.`,
            netProxyUrlLabel: 'Proxy server',
            netProxyUrlPlaceholder: 'http://127.0.0.1:7890',
            netProxyUrlRequired: 'Type the proxy server address.',
            netProxyUrlInvalid: 'That is not a proxy address. Use http://host:port.',
            netProxyUrlPort: 'The proxy address needs a port, like http://127.0.0.1:7890.',
            netLocked: 'Your administrator fixed this setting for the organization, so it cannot be changed here.',
            netIntranetTitle: 'Intranet desktop network',
            netIntranetHint: 'This is the intranet desktop you installed. Its traffic leaves from that machine, and the route you pick here is the one it uses.',
            netIntranetRoute: 'This is the intranet desktop you installed; its traffic leaves from that machine.',
            netSaved: 'Network settings saved.',
            netBotSaved: 'This MBot’s network settings saved.',
            settingsTabComputer: 'Computer',
            settingsTabComputerGroup: 'Computer & Nodes',
            settingsTabPermissionGroup: 'Permissions & Local',
            settingsTabConnectGroup: 'Connect & Collab',
            settingsSubComputerOps: 'Runtime & Reset',
            settingsSubDesktopNodes: 'Intranet Nodes',
            settingsSubTeamPerm: 'Team Permissions',
            settingsSubLocalAccess: 'Local Access',
            settingsSubIM: 'IM Binding',
            settingsSubFriends: 'Friends & Sharing',
            deviceTabPhone: 'Phone',
            deviceTabTablet: 'Tablet',
            androidFetching: 'Fetching the screen…',
            androidStale: 'Frame is stale, retrying.',
            androidControlling: 'Controlling',
            androidBack: 'Back',
            androidHome: 'Home',
            androidKeyboard: 'Keyboard input',
            androidKeyboardError: 'Input did not reach the device',
            settingsTabDesktop: 'Desktops',
            settingsTabLocal: 'This computer',
            settingsTabTools: 'MCP & skills',
            settingsTabVoice: 'Voice',
            settingsTabMotion: 'Motion',
            settingsTabNotification: 'Alerts',
            settingsTabExperience: 'Experience',
            settingsTabPermission: 'Permissions',
            settingsTabIM: 'IM',
            settingsTabFriends: 'Friendly users',
            settingsTabSearch: 'Search',
            settingsTabKnowledge: 'Knowledge',
            pcTitle: 'Cloud computer',
            pcIntranetTitle: 'Intranet desktop',
            pcIntranetShared: 'This is the intranet desktopd you installed under Desktops. MBots created on this machine use it. Cloud MBots stay on the cloud computer. Restarting or resetting affects only the MBots on this machine.',
            pcIntranetRestartConfirm: 'Restart this intranet desktop?',
            pcIntranetResetConfirm: 'Reset this intranet desktop?',
            pcShared: 'MBots created on the cloud share this computer. An MBot created on a machine you installed stays on that machine. Restarting or resetting affects only the MBots on this computer.',
            pcRestart: 'Restart computer',
            pcRestartShort: 'Restart',
            pcRestartDesc: [
                'Like turning a computer off and on again.',
                'Open windows close, and tasks MBots are running on this computer are interrupted.',
                'Your files, installed software and website logins are all kept (logins are saved before shutting down).',
                'Takes about 1 minute.',
                'Try this first when the computer is slow or the browser misbehaves.',
            ],
            pcRestartConfirm: 'Restart the cloud computer?',
            pcRestartForce: 'Interrupt and restart',
            pcRestartWorking: 'Restarting… saving website logins, then starting again. Please keep this window open.',
            pcRestartDone: 'Restarted. The browser opens again the next time you or an MBot uses the computer.',
            pcReset: 'Reset computer',
            pcResetShort: 'Reset',
            pcResetDesc: [
                'Rebuilds part or all of this computer from the current system image; you choose how much is kept below.',
                'Open windows close, and tasks MBots are running on this computer are interrupted.',
                'Takes about 1–3 minutes (longer if a new system has to be downloaded).',
                'Use this only when restarting does not fix the problem.',
            ],
            pcResetConfirm: 'Reset the cloud computer?',
            pcResetForce: 'Interrupt and reset',
            pcResetWorking: 'Resetting software… keeping website logins and your files, clearing changes written outside the data volumes and rebuilding /opt and /usr/local from the current image. Please keep this window open.',
            pcResetSoftware: 'Software reset (default)',
            pcResetSoftwareDesc: [
                'Kept: website logins and browser data (yours and your bots\'), the files in your home folder, apt-installed software and system settings.',
                'Cleared: software you installed outside apt (in /opt and /usr/local), plus changes written into the system outside the data volumes. (The administrator keeps one backup.)',
            ],
            pcResetSoftwareGo: 'Software reset',
            pcResetSoftwareDone: 'Software reset finished. Website logins, home-folder files, apt-installed software and system settings are in place; software installed outside apt (/opt and /usr/local) and system changes written outside the data volumes were rebuilt from the current image.',
            pcResetSystem: 'System reset',
            pcResetSystemDesc: [
                'Kept: website logins and browser data (yours and your bots\'), and the files in your home folder.',
                'Cleared: everything a software reset clears, plus apt-installed software and system settings (/usr, /etc, dpkg and apt state). Everything returns to the current desktop image. (The administrator keeps one backup.)',
            ],
            pcResetSystemGo: 'System reset',
            pcResetSystemWorking: 'Resetting the system… keeping website logins and your files, then rebuilding the system from the current image. Please keep this window open.',
            pcResetSystemDone: 'System reset finished. Website logins and home-folder files are in place; the system matches the current image.',
            pcResetFactory: 'Restore factory settings',
            pcResetFactoryDesc: [
                'Cleared: everything a system reset clears, plus the website logins, browser data, and the files in your home folder. The whole computer returns to its factory state from the current desktop image. (The administrator keeps one backup.)',
                'Afterwards you and your bots have to sign in to every website again.',
            ],
            pcResetFactoryGo: 'Restore factory settings',
            pcResetFactoryAck: 'I understand the website logins, browser data and home-folder files will be removed and cannot be recovered by me',
            pcResetFactoryWorking: 'Restoring factory settings… rebuilding the whole computer from the current image. Please keep this window open.',
            pcResetFactoryDone: 'Factory restore finished. Website logins and home-folder files were removed; you will need to sign in to every website again.',
            pcResetDisabled: 'Your administrator has turned off reset for this organization.',
            pcActiveRuns: (count: number) => `${count} MBot task(s) are running on this computer. Continuing will interrupt them.`,
            pcBusy: 'An MBot is using the computer for a task right now. Continuing will interrupt that task.',
            llmTitle: 'Model for your MBots',
            llmSharedHint: 'Every MBot on this account shares these models. A change here applies to all of them.',
            llmUseDefault: 'Default',
            llmDefaultHint: 'Cloud MBots only. The service decides every role — your Hub route, or the provider an administrator picked.',
            llmUseCustom: 'Custom',
            llmCustomHint: 'Cloud MBots only. Choose a provider and model for each role on this computer.',
            llmProviderLabel: 'Provider',
            llmModelLabel: 'Model',
            llmModelLoading: 'Loading the model list…',
            llmModelEmpty: 'This provider has no models to pick from yet.',
            llmNoProviders: 'No provider on this computer has a key yet. Add one under Settings → Providers first.',
            llmRoleSaveHint: 'Some roles are still only on this computer. Save once to apply them to your MBots.',
            llmTest: 'Test',
            llmTesting: 'Testing…',
            llmTestOk: 'Works — the model replied.',
            llmCustomMark: (detail: string) => detail ? `Using your own model: ${detail}` : 'Using your own model',
        };
        return (normalizeLang(lang) === 'mn' ? localizeBotCopy(lang, english) : english) as typeof english;
    }
    if (isTraditionalLang(lang)) {
        return {
            listTitle: 'MBot',
            shared: (device: string) => `MBot為24小時駐守遠端${device}上的數位助理。`,
            empty: '還沒有 MBot。',
            create: '新建',
            sortByName: '按名字排序',
            reorderRow: '拖動排序',
            reorderHint: '拖動，或按 ↑/↓ 移動這一行',
            rowActions: '更多操作',
            editInfo: '編輯資訊',
            styleInfo: '性格與說話風格',
            botNetworkSettings: '網路設定',
            editTitle: '編輯 MBot 資訊',
            close: '關閉',
            save: '儲存',
            cancel: '取消',
            remove: '刪除',
            removeTitle: '刪除 MBot',
            removeAsk: (name: string) => `確定刪除 MBot「${name}」？此操作不可撤銷。`,
            removeAskRunning: (name: string) => `確定刪除 MBot「${name}」？它有正在執行的任務，刪除將停止該任務。此操作不可撤銷。`,
            removeFailedTitle: '無法刪除 MBot',
            removeFailedBusy: '這個 MBot 有正在執行的任務，而且沒能停下來。請先停止任務，再刪除。',
            name: '名稱',
            color: '顏色',
            shape: '形狀',
            nameTaken: '已有同名 MBot',
            createTitle: '新建 MBot',
            look: '外觀',
            computerTitle: '執行電腦',
            needsComputer: '這個 MBot 需要電腦',
            cloudComputer: '雲端電腦',
            computerUnavailable: '無可用電腦',
            cloudUnavailableHint: '未分配雲端電腦——請選擇一台本地電腦。',
            computerCloud: '雲端',
            computerLocal: (where: string) => `本地 · ${where}`,
            computerLocalPlain: '本地',
            ...desktopd,
            serverLegend: '用哪台電腦',
            serverMissing: '請選擇一台本地電腦',
            computerRunHereTag: '本機運行',
            computerNoDesktopTag: '無畫面',
            computerNoDesktopHint: '這台私有服務只裝了 srv，沒有 desktopd，沒有畫面，不能選作 Bot 的電腦；在這台機器上裝好 desktopd 並重啟 botnode 後會自動出現在這裡。',
            computerRunCloudTag: '雲端運行',
            computerChoiceHint: '每行一台設備，類型固定，選設備即選類型；標了「本機運行」的電腦會在那台機器上運行 Bot，物理機由雲端控制；Windows (PocketNT) 和 Android 平板/手機是雲端容器。',
            computerContainerTag: '雲端容器',
            computerScreenMissing: '這台電腦已經不在列表裡',
            iosSimulatorLabel: 'iOS 模擬器',
            macComputerLabel: 'macOS',
            windowsHostLabel: 'Windows 實體機',
            windowsContainer: 'Windows (PocketNT)',
            deviceWindows: 'Windows (PocketNT)',
            androidTablet: 'Android 平板',
            androidPhone: 'Android 手機',
            quotaUsed: (used: number, limit: number) => `已用 ${used} / ${limit}`,
            quotaOpen: (used: number) => `已用 ${used}`,
            modeShared: (device: string) => `${device}·共用`,
            modeIsolated: (device: string) => `${device}·獨立`,
            modeNone: '無電腦',
            description: '描述',
            persona: '人設',
            personaEmpty: '還沒有人設。',
            defaultDescription: (device: string) => `遠端${device}上的7x24小時數位助理。`,
            pick: '選擇一個 MBot 後發送任務。',
            pickEmpty: '還沒有對話，在下面安排第一件事吧。',
            welcomeGreeting: (name: string) => `Hi，我是「${name}」。告訴我你想完成什麼，我們從第一步開始。`,
            onboardingQuestion: '你最想先讓我幫你做什麼？',
            onboardingOptions: (device: string) => [
                `幫我操作${device}完成任務（網頁、文件、資料整理都行）`,
                '幫我設定一個定時自動任務',
                '介紹一下你能幫我做什麼',
                '先隨便聊聊',
            ],
            onboardingOther: '輸入其他答案',
            onboardingSkip: '跳過',
            messageTo: (name: string) => `有什麼想交給 ${name}？`,
            details: '詳情',
            primaryMark: '主',
            makePrimary: '設為主 MBot',
            primaryNow: '已是主 MBot',
            computer: '電腦',
            status: '狀態',
            created: '建立時間',
            credits: '可用 Credits',
            creditsLeft: '剩餘 Credits',
            creditsUnlimited: '不限制',
            creditLow: '你的 Credits 快用完了，繼續跑任務可能會在中途停住。',
            creditEmpty: '你的 Credits 已經用完，繼續跑任務會停住。',
            creditTopUp: '去充值',
            creditSettings: '修改設定',
            screenOf: (name: string) => `${name} 的螢幕`,
            screenshot: '桌面截圖',
            viewShot: '查看大圖',
            pictureRetry: '圖片沒載入，重試',
            zoomIn: '放大',
            zoomOut: '適合視窗',
            closePreview: '關閉',
            download: '下載',
            send: '發送',
            working: '正在工作',
            arranging: '正在安排',
            idle: '有空',
            workingTag: '工作中',
            arrangingTag: '安排中',
            idleTag: '有空',
            unreadTag: (count: number) => `${count} 條未看訊息`,
            confirm: '按這個安排執行',
            secretHint: '密碼請用下面的密碼框，不要貼進對話。',
            secretSendLocked: '上方有待處理的密鑰卡片，請先填寫「儲存」或點擊「取消」後再傳送。',
            secretSave: '儲存',
            secretCancel: '取消',
            retryConnect: '重試連接',
            desktopDown: '桌面畫面連不上。可以重試連接，不用重發任務。',
            deliveryUnconfirmed: '尚未確認送達，任務還沒有執行。',
            deliveryFailedLabel: '傳送失敗，任務沒有執行。',
            deliveryRetry: '重試傳送',
            fillMiss: '這個密碼框在當前頁面填不了。請打開這個 MBot 的電腦自己輸入。',
            secretStoreFailed: '密碼沒有保存到本機。',
            ops: '操作',
            hideDesktop: '收起桌面',
            takeover: '人類接管',
            takeComputer: (device: string) => `接管${device}`,
            takeComputerHint: (device: string) => `接管這台${device}，用鍵盤和滑鼠完成登入或驗證。`,
            exitTakeover: '退出鍵盤控制',
            demoSkill: '演示錄成技能',
            demoStart: '開始錄製',
            demoStop: '結束錄製',
            demoNarrate: '旁白',
            demoPushToTalk: '按住說話',
            demoDistill: '提煉技能',
            demoEdit: '保存修改',
            demoRedistill: '重新提煉',
            demoTitlePlaceholder: '演示標題（可選）',
            demoNarratePlaceholder: '說明這一步在做什麼',
            demoNotesPlaceholder: '備註（可選）',
            demoBusy: '處理中…',
            takeoverHint: '全螢幕顯示桌面，並把鍵盤交給你。',
            takeoverBusyHint: '這個 MBot 正在操作桌面。接管會先停下它。',
            botDrivingNote: 'MBot 正在操作桌面，需要的話可以先停止它。',
            stopBot: '停止',
            stopWork: '暫停',
            takeoverActive: '你已接管桌面。完成後退出鍵盤控制；若要 MBot 繼續任務，請按「交還給 MBot」。',
            controlHeldElsewhere: '另一台裝置正在操作這塊螢幕，這裡只能看。',
            myDesktop: '我的桌面',
            sharedScreen: '共享',
            screenSwitch: '桌面',
            handBack: '交還給 MBot',
            handBackBusy: '正在交還桌面…',
            handoffFallback: (step?: string) => `現在這一步${step ? `（${step}）` : ''}要你在桌面上接手（不是出錯）：點「人類接管」，做完點「交還給 MBot」，我接著做。`,
            handoffNoticeClose: '關閉',
            handBackFailed: '桌面沒有交還給 MBot。',
            noSharedDesktop: '沒有 MBot 在共用你的桌面。',
            isolatedDesktop: '獨立桌面',
            isolatedDesktopHint: '這個 MBot 使用自己的虛擬桌面。關閉後改回共用你的桌面。',
            desktopModeFailed: '桌面模式沒有改成。',
            watching: '正在觀看桌面。',
            asleepTitle: { computer: '桌面在休眠', phone: '螢幕在休眠', tablet: '螢幕在休眠' },
            desktopAsleep: {
                computer: '桌面在休眠。MBot 需要桌面步驟時會喚醒，或你點「喚醒」。',
                phone: '手機螢幕在休眠。MBot 需要時會喚醒，或你點「喚醒」。',
                tablet: '平板螢幕在休眠。MBot 需要時會喚醒，或你點「喚醒」。',
            },
            wakeDesktop: '喚醒',
            compatMode: 'H.264 通道不可用，已切換到相容模式（畫面可能無法顯示）',
            wakingDesktop: (device: string) => `正在喚醒${device}…`,
            windowsInstalling: '正在首次安裝 Windows 系統（下載與校驗映像檔），請稍候…',
            wakeFailed: (device: string) => `${device}喚醒失敗：`,
            viewOnly: '僅觀看',
            takeControl: '取得控制權',
            screenMode: '螢幕模式',
            viewerH264: 'H.264',
            viewerVnc: 'VNC',
            viewerHint: '切換桌面播放器：H.264（流暢、低延遲）或 VNC（備用）。',
            watchLockedHint: 'MBot 已把鍵盤交給你，完成登入後點「登入完成，繼續」。',
            expandScreen: '放大',
            restoreScreen: '恢復',
            connectingDesktop: '正在連接桌面…',
            composerHint: 'Enter 傳送，Shift+Enter 換行，↑↓ 翻看歷史。',
            materialOversizeTitle: '超過上傳上限，仍要傳送？',
            materialOversizeAsk: (limit: string, files: string) => `這些檔案超過目前的上傳上限（${limit}）：\n\n${files}\n\n仍要傳送嗎？`,
            materialOversizeMore: (n: number) => `…另有 ${n} 個`,
            materialOversizeSend: '仍然傳送',
            materialOversizeCancel: '取消',
            resizeList: '調整 MBot 列表寬度',
            resizeListHint: '拖動調整寬度，雙擊恢復預設。',
            moveIdentity: '拖動可移動。點擊打開桌面。',
            botControl: 'MBot 正在操作桌面。',
            stillThere: '網站登入還在這個瀏覽器裡。再發一條訊息，這個 MBot 會接著操作。',
            userControl: '請在這個桌面的瀏覽器裡完成登入或驗證。登入會留在這個瀏覽器裡，完成後交還。',
            userControlCaptcha: '請直接在這個畫面裡完成驗證（拖動滑塊或拼圖）。完成後點「驗證完成，繼續」。',
            returnControl: '登入完成，繼續',
            returnControlPublish: '已發布，繼續',
            returnControlCaptcha: '驗證完成，繼續',
            returnControlOther: '完成，繼續',
            userControlPublish: 'MBot 請你在這個頁面按「發布」，按完後繼續。',
            userControlOther: 'MBot 請你在這個桌面完成一步操作（見它的訊息），完成後繼續。',
            returnCommand: RETURN_COMMAND,
            unavailable: '後台 agent 不可用。',
            orderMissing: '這句沒整理成可執行的安排，沒有發出。',
            scheduleMissing: '這句沒有整理成定時安排，沒有設定。',
            restartLost: '這句在應用重啟時還沒發出去。可以照你的原話發過去，或讓我再讀一次。',
            readingLost: '這句沒讀成安排——幫我讀話的服務暫時沒回應。可以照你的原話發過去，或讓我再讀一次。',
            readingAgain: '再讀一次',
            readingVerbatim: '照原話發出',
            scheduleNone: '沒有找到要取消的定時安排。',
            scheduleSet: '定時安排已設定。到時會在這裡匯報。',
            scheduleStopped: '定時安排已停止。',
            schedules: '定時任務',
            tasks: '任務',
            sshTitle: 'SSH',
            sshSharedHint: '此帳號的 MBot 共用這些 SSH 連線。',
            sshSessions: '連線',
            sshTasks: '遠端背景任務',
            sshEmpty: '沒有 SSH 連線或遠端背景任務。',
            sshDisconnect: '斷開',
            sshKill: '終止',
            sshCloseTitle: '斷開 SSH',
            sshCloseAsk: (host: string) => `確定斷開 ${host}？背景任務仍會繼續執行。`,
            sshKillTitle: '終止遠端任務',
            sshKillAsk: (command: string) => `確定終止這個遠端背景任務？

${command}`,
            sshClosed: 'SSH 已斷開。',
            sshKilled: '遠端任務已終止。',
            artifacts: '產出物',
            artifactsEmpty: '還沒有產出物。',
            artifactName: '名稱',
            artifactSize: '大小',
            artifactTime: '時間',
            relayFiles: '中繼檔案',
            projectNotes: '專案筆記',
            relayFilesEmpty: '還沒有中繼檔案。',
            relayFilesHint: '本地中繼在雲端 bot 與這台電腦之間搬運過的檔案。',
            relayDirection: '方向',
            relayMissing: '檔案已不在本機。',
            tasksEmpty: '目前沒有進行中的任務。',
            taskRunning: '進行中',
            taskQueued: '排隊中',
            taskWaiting: '等你回覆',
            taskStale: '可能已中斷',
            taskStarted: '開始',
            taskNextWake: '下次喚醒',
            taskStop: '停止',
            taskCancel: '取消',
            taskPause: '暫停',
            taskResume: '繼續',
            taskAnswer: '回覆',
            taskAnswerTitle: '回覆 MBot',
            taskAnswerHint: '這項任務正在等你回覆。告訴我下一步怎麼做，或選下面的選項。',
            taskAnswerPlaceholder: '寫下你的回覆…',
            taskContinueNow: '立即繼續',
            taskNeedReplyBadge: '需要你回覆',
            taskConfirmDoneBadge: '可確認完成',
            taskWaitDesktopIdle: '等待桌面空閒，自動繼續',
            taskDefaultBadge: '預設',
            taskDefaultAuto: (answer: string, left: string) => `未回覆將在 ${left} 後按預設「${answer}」繼續`,
            taskDefaultWillContinue: (answer: string) => `未回覆時將按預設「${answer}」繼續`,
            taskConfirmTitle: '回覆這項任務',
            taskConfirmSend: '確認',
            taskOtherAnswer: '其他回覆',
            taskPriority: '優先級',
            taskPriorityTitle: '設定優先級',
            taskPriorityHint: (current: number) => `目前優先級：${current}。輸入 -100 到 100，數字越大越優先。`,
            taskPriorityShown: (priority: number) => `優先級 ${priority}`,
            taskInvalidPriority: '請輸入 -100 到 100 的數字。',
            taskPaused: '已暫停。',
            taskResumed: '已繼續。',
            taskAnswered: '回覆已發出。',
            taskPrioritySaved: '優先級已更新。',
            taskStopped: '已停止。',
            taskCancelled: '已取消。',
            taskCompleted: '已確認完成。',
            taskStaleHint: '這條記錄仍標為進行中，但可能已沒有在跑。取消會關閉它。',
            taskUntitled: '未命名任務',
            scheduleEmpty: '還沒有定時任務。',
            scheduleRemoveTitle: '刪除定時任務',
            scheduleRemoveAsk: (name: string) => `確定刪除定時任務「${name}」？`,
            schedulePaused: '已暫停',
            schedulePause: '暫停',
            scheduleResume: '繼續',
            schedulePausedNotice: '定時任務已暫停。',
            scheduleResumedNotice: '定時任務已繼續。',
            accountChanged: '這條沒有發出。發出前帳號已經切換。',
            llmSettings: '設定',
            llmSettingsHint: 'MBot 的模型與網路設定',
            settingsTitle: '設定',
            settingsTabModel: '模型',
            settingsTabNetwork: '網路',
            netTitle: '雲桌面網路',
            netHint: '雲桌面存取網站的方式，也是 MBot 的預設出網方式。切換後立即生效，桌面不會重啟，登入狀態保留。',
            netDefaultMark: '預設方式',
            netCurrent: (mode: string) => `目前：${mode}`,
            netProxy: '海外代理',
            netProxyHint: '所有網站都經內建的海外代理存取。',
            netDirect: '直連',
            netDirectHint: '所有網站都不經代理，由桌面直接存取。',
            netSmart: '智慧',
            netSmartHint: '國內網站（京東、淘寶、百度等）直連，其餘經代理。建議使用。',
            netCustom: '自訂代理',
            netCustomHint: '所有網站都走你填寫的代理伺服器。',
            netRelay: '經目前桌面出網',
            netRelayHint: '流量從你正在用的這部電腦出去，網站看到的就是你的本機網路。',
            netFollowDefault: '走全域設定',
            netFollowDefaultHint: '沒有單獨設定時，跟著全域設定的出網方式。',
            netBotTitle: '本 MBot',
            netBotTitleFor: (name: string) => `MBot「${name}」`,
            netBotDialogTitle: '網路設定',
            netBotHint: '只作用於這個 MBot 的出網方式，優先於全域設定。',
            netBotShared: '這個 MBot 與帳號共用一台電腦，出網方式跟隨帳號。',
            netBotNotApplied: '這個 MBot 暫時沒能用上自己選的出網方式，流量仍跟帳號一起出去。',
            netBotCurrent: (mode: string) => `目前生效：${mode}`,
            netBotAccountRoute: (mode: string) => `走全域設定，全域目前是${mode}。`,
            netProxyUrlLabel: '代理伺服器',
            netProxyUrlPlaceholder: 'http://127.0.0.1:7890',
            netProxyUrlRequired: '請填寫代理伺服器網址。',
            netProxyUrlInvalid: '這不是有效的代理網址，請填寫 http://主機:埠。',
            netProxyUrlPort: '代理網址需要帶埠，例如 http://127.0.0.1:7890。',
            netLocked: '管理員已統一設定此項，這裡無法修改。',
            netIntranetTitle: '內網桌面網路',
            netIntranetHint: '這是你在「桌面」裡安裝的內網桌面。流量從那台機器出去，這裡選的出網方式就是它用的方式。',
            netIntranetRoute: '這是你在「桌面」裡安裝的內網桌面，流量從那台機器出去。',
            netSaved: '網路設定已儲存。',
            netBotSaved: '本 MBot 的網路設定已儲存。',
            settingsTabComputer: '電腦',
            settingsTabComputerGroup: '電腦與節點',
            settingsTabPermissionGroup: '權限與本機',
            settingsTabConnectGroup: '連線與協作',
            settingsSubComputerOps: '運行與維護',
            settingsSubDesktopNodes: '內網節點',
            settingsSubTeamPerm: '團隊權限',
            settingsSubLocalAccess: '本機存取',
            settingsSubIM: 'IM 綁定',
            settingsSubFriends: '好友協作',
            deviceTabPhone: '手機',
            deviceTabTablet: '平板',
            androidFetching: '正在取得畫面…',
            androidStale: '畫面暫時重新整理不了，稍候重試。',
            androidControlling: '控制中',
            androidBack: '返回',
            androidHome: '主頁',
            androidKeyboard: '鍵盤輸入',
            androidKeyboardError: '輸入沒有送到裝置',
            settingsTabDesktop: '桌面',
            settingsTabLocal: '本地訪問',
            settingsTabTools: 'MCP 與技能',
            settingsTabVoice: '語音',
            settingsTabMotion: '動效',
            settingsTabNotification: '通知提醒',
            settingsTabExperience: '體驗與提醒',
            settingsTabPermission: '權限',
            settingsTabIM: 'IM',
            settingsTabFriends: '友好用戶',
            settingsTabSearch: '搜尋引擎',
            settingsTabKnowledge: '知識庫',
            pcTitle: '雲端電腦',
            pcIntranetTitle: '內網桌面',
            pcIntranetShared: '這是你在「桌面」裡安裝的內網桌面。在這台機器上建立的 MBot 使用它，雲端 MBot 仍在雲端電腦。重新啟動或重設只影響這台機器上的 MBot。',
            pcIntranetRestartConfirm: '確定重新啟動這台內網桌面？',
            pcIntranetResetConfirm: '確定重設這台內網桌面？',
            pcShared: '在雲端建立的 MBot 共用這台電腦。在你安裝的機器上建立的 MBot 留在那台機器。重新啟動或重設只影響這台電腦上的 MBot。',
            pcRestart: '重新啟動電腦',
            pcRestartShort: '重新啟動',
            pcRestartDesc: [
                '像給電腦關機再開機。',
                '打開的視窗會關閉，這台電腦上 MBot 正在執行的任務會中斷。',
                '檔案、安裝的軟體、網站登入都會保留（關機前會先儲存登入狀態）。',
                '約需 1 分鐘。',
                '電腦卡頓或瀏覽器異常時，先試這個。',
            ],
            pcRestartConfirm: '確定重新啟動雲端電腦？',
            pcRestartForce: '中斷任務並重新啟動',
            pcRestartWorking: '正在重新啟動…先儲存網站登入，再重新開機，請勿關閉視窗。',
            pcRestartDone: '已重新啟動。下次你或 MBot 使用電腦時，瀏覽器會自動打開。',
            pcReset: '重設電腦',
            pcResetShort: '重設',
            pcResetDesc: [
                '按目前系統映像重建這台電腦的一部分或全部，保留多少由你在下方選擇。',
                '打開的視窗會關閉，這台電腦上 MBot 正在執行的任務會中斷。',
                '約需 1–3 分鐘（若需下載新系統會更久）。',
                '重新啟動解決不了問題時再用。',
            ],
            pcResetConfirm: '確定重設雲端電腦？',
            pcResetForce: '中斷任務並重設',
            pcResetWorking: '正在軟體重設…保留網站登入和你的檔案，清除寫在資料卷之外的系統改動，並按目前映像重建 /opt 和 /usr/local，請勿關閉視窗。',
            pcResetSoftware: '軟體重設（預設）',
            pcResetSoftwareDesc: [
                '保留：網站登入和瀏覽器資料（含所有 Bot 的）、主資料夾檔案、apt 安裝的軟體和系統設定。',
                '清除：在 apt 以外自己安裝的軟體（/opt 和 /usr/local），以及寫在資料卷之外的系統改動（管理員會保留一份備份）。',
            ],
            pcResetSoftwareGo: '軟體重設',
            pcResetSoftwareDone: '軟體重設完成，網站登入、主資料夾檔案、apt 安裝的軟體和系統設定都已保留；apt 以外安裝的軟體（/opt 和 /usr/local）和寫在資料卷之外的系統改動已按目前映像重建。',
            pcResetSystem: '系統重設',
            pcResetSystemDesc: [
                '保留：網站登入和瀏覽器資料（含所有 Bot 的）、主資料夾檔案。',
                '清除：軟體重設會清除的全部內容，以及 apt 安裝的軟體和系統設定（/usr、/etc、dpkg 與 apt 記錄），全部恢復成目前桌面映像的樣子（管理員會保留一份備份）。',
            ],
            pcResetSystemGo: '系統重設',
            pcResetSystemWorking: '正在系統重設…保留網站登入和你的檔案，再按目前映像重建系統，請勿關閉視窗。',
            pcResetSystemDone: '系統重設完成，網站登入和主資料夾檔案已保留，系統已恢復成目前映像的樣子。',
            pcResetFactory: '恢復出廠',
            pcResetFactoryDesc: [
                '清除：系統重設會清除的全部內容，以及網站登入、瀏覽器資料和主資料夾檔案——整台電腦恢復成目前桌面映像的出廠狀態（管理員會保留一份備份）。',
                '之後你和 Bot 都要重新登入每個網站。',
            ],
            pcResetFactoryGo: '恢復出廠',
            pcResetFactoryAck: '我知道網站登入、瀏覽器資料和主資料夾檔案都會清除，無法自行取回',
            pcResetFactoryWorking: '正在恢復出廠…按目前映像重建整台電腦，請勿關閉視窗。',
            pcResetFactoryDone: '已恢復出廠。網站登入和主資料夾檔案已清除，你需要重新登入每個網站。',
            pcResetDisabled: '管理員已關閉重設功能。',
            pcActiveRuns: (count: number) => `目前有 ${count} 個 MBot 任務在這台電腦上執行，繼續會中斷它們。`,
            pcBusy: '有 MBot 正在用這台電腦執行任務，繼續會中斷該任務。',
            llmTitle: 'MBot 用的模型',
            llmSharedHint: '這個帳號底下的所有 MBot 共用這裡的模型，改了一起生效。',
            llmUseDefault: '預設',
            llmDefaultHint: '只影響雲端 MBot。前台、後台、電腦操作和定位都跟著 Hub 或管理員的預設。',
            llmUseCustom: '自訂',
            llmCustomHint: '只影響雲端 MBot。在這台電腦上為每個角色指定服務商和模型。',
            llmProviderLabel: '服務商',
            llmModelLabel: '模型',
            llmModelLoading: '正在取得模型清單…',
            llmModelEmpty: '這個服務商暫時沒有可選模型。',
            llmNoProviders: '這台電腦還沒有填好 key 的服務商。先到設定 → 服務商新增一個。',
            llmRoleSaveHint: '有些角色還只在這台電腦上。儲存一次後才會交給 MBot。',
            llmTest: '測試',
            llmTesting: '測試中…',
            llmTestOk: '可用，模型已回覆。',
            llmCustomMark: (detail: string) => detail ? `正在使用自訂模型：${detail}` : '正在使用自訂模型',
        };
    }
    return {
        listTitle: 'MBot',
        shared: (device: string) => `MBot为24小时驻守远程${device}上的数字助理。`,
        empty: '还没有 MBot。',
        create: '新建',
        sortByName: '按名字排序',
        reorderRow: '拖动排序',
        reorderHint: '拖动，或按 ↑/↓ 移动这一行',
        rowActions: '更多操作',
        editInfo: '编辑信息',
        styleInfo: '性格与说话风格',
        botNetworkSettings: '网络设置',
        editTitle: '编辑 MBot 信息',
        close: '关闭',
        save: '保存',
        cancel: '取消',
        remove: '删除',
        removeTitle: '删除 MBot',
        removeAsk: (name: string) => `确定删除 MBot「${name}」？此操作不可撤销。`,
        removeAskRunning: (name: string) => `确定删除 MBot「${name}」？它有正在运行的任务，删除将停止该任务。此操作不可撤销。`,
        removeFailedTitle: '无法删除 MBot',
        removeFailedBusy: '这个 MBot 有正在运行的任务，而且没能停下来。请先停止任务，再删除。',
        name: '名称',
        color: '颜色',
        shape: '形状',
        nameTaken: '已有同名 MBot',
        createTitle: '新建 MBot',
        look: '外观',
        computerTitle: '运行电脑',
        needsComputer: '这个 MBot 需要电脑',
        cloudComputer: '云端电脑',
        computerUnavailable: '无可用电脑',
        cloudUnavailableHint: '未分配云端电脑——请选择一台本地电脑。',
        computerCloud: '云端',
        computerLocal: (where: string) => `本地 · ${where}`,
        computerLocalPlain: '本地',
        ...desktopd,
        serverLegend: '用哪台电脑',
        serverMissing: '请选择一台本地电脑',
        computerRunHereTag: '本机运行',
        computerNoDesktopTag: '无画面',
        computerNoDesktopHint: '这台私有服务只装了 srv，没有 desktopd，没有画面，不能选作 Bot 的电脑；在这台机器上装好 desktopd 并重启 botnode 后会自动出现在这里。',
        computerRunCloudTag: '云端运行',
        computerChoiceHint: '每行一台设备，类型固定，选设备即选类型；标了「本机运行」的电脑会在那台机器上运行 Bot，物理机由云端控制；Windows (PocketNT) 和 Android 平板/手机是云端容器。',
        computerContainerTag: '云端容器',
        computerScreenMissing: '这台电脑已经不在列表里',
        iosSimulatorLabel: 'iOS 模拟器',
        macComputerLabel: 'macOS',
        windowsHostLabel: 'Windows 物理机',
        windowsContainer: 'Windows (PocketNT)',
        deviceWindows: 'Windows (PocketNT)',
        androidTablet: 'Android 平板',
        androidPhone: 'Android 手机',
        quotaUsed: (used: number, limit: number) => `已用 ${used} / ${limit}`,
        quotaOpen: (used: number) => `已用 ${used}`,
        modeShared: (device: string) => `${device}·共用`,
        modeIsolated: (device: string) => `${device}·独立`,
        modeNone: '无电脑',
        description: '描述',
        persona: '人设',
        personaEmpty: '还没有人设。',
        defaultDescription: (device: string) => `远程${device}上的7x24小时数字助理。`,
        pick: '选择一个 MBot 后发送任务。',
        pickEmpty: '还没有对话，在下面安排第一件事吧。',
        welcomeGreeting: (name: string) => `Hi，我是「${name}」。告诉我你想完成什么，我们从第一步开始。`,
        onboardingQuestion: '你最想先让我帮你做什么？',
        onboardingOptions: (device: string) => [
            `帮我操作${device}完成任务（网页、文件、资料整理都行）`,
            '帮我设置一个定时自动任务',
            '介绍一下你能帮我做什么',
            '先随便聊聊',
        ],
        onboardingOther: '输入其他答案',
        onboardingSkip: '跳过',
        messageTo: (name: string) => `有什么想交给 ${name}？`,
        details: '详情',
        primaryMark: '主',
        makePrimary: '设为主 MBot',
        primaryNow: '已是主 MBot',
        computer: '电脑',
        deviceTabPhone: '手机',
        deviceTabTablet: '平板',
        androidFetching: '正在取得画面…',
        androidStale: '画面暂时刷新不了，稍候重试。',
        androidControlling: '控制中',
        androidBack: '返回',
        androidHome: '主页',
        androidKeyboard: '键盘输入',
        androidKeyboardError: '输入没有送达设备',
        status: '状态',
        created: '创建时间',
        credits: '可用 Credits',
        creditsLeft: '剩余 Credits',
        creditsUnlimited: '不限制',
        creditLow: '你的 Credits 快用完了，继续跑任务可能会在中途停住。',
        creditEmpty: '你的 Credits 已经用完，继续跑任务会停住。',
        creditTopUp: '去充值',
        creditSettings: '修改设置',
        screenOf: (name: string) => `${name} 的屏幕`,
        screenshot: '桌面截图',
        viewShot: '查看大图',
        pictureRetry: '图片没载入，重试',
        zoomIn: '放大',
        zoomOut: '适合窗口',
        closePreview: '关闭',
        download: '下载',
        send: '发送',
        working: '正在工作',
        arranging: '正在安排',
        idle: '有空',
        workingTag: '工作中',
        arrangingTag: '安排中',
        idleTag: '有空',
        unreadTag: (count: number) => `${count} 条未看消息`,
        confirm: '按这个安排执行',
        secretHint: '密码请用下面的密码框，不要贴进对话。',
        secretSendLocked: '上方有待处理的密钥卡片，请先填写「保存」或点击「取消」后再发送。',
        secretSave: '保存',
        secretCancel: '取消',
        retryConnect: '重试连接',
        desktopDown: '桌面画面连不上。可以重试连接，不用重发任务。',
        deliveryUnconfirmed: '尚未确认送达，任务还没有执行。',
        deliveryFailedLabel: '传送失败，任务没有执行。',
        deliveryRetry: '重试传送',
        fillMiss: '这个密码框在当前页面填不了。请打开这个 MBot 的电脑自己输入。',
        secretStoreFailed: '密码没有保存到本机。',
        ops: '操作',
        hideDesktop: '收起桌面',
        takeover: '人类接管',
        takeComputer: (device: string) => `接管${device}`,
        takeComputerHint: (device: string) => `接管这台${device}，用键盘和鼠标完成登录或验证。`,
        exitTakeover: '退出键盘控制',
        demoSkill: '演示录成技能',
        demoStart: '开始录制',
        demoStop: '结束录制',
        demoNarrate: '旁白',
        demoPushToTalk: '按住说话',
        demoDistill: '提炼技能',
        demoEdit: '保存修改',
        demoRedistill: '重新提炼',
        demoTitlePlaceholder: '演示标题（可选）',
        demoNarratePlaceholder: '说明这一步在做什么',
        demoNotesPlaceholder: '备注（可选）',
        demoBusy: '处理中…',
        takeoverHint: '全屏显示桌面，并把键盘交给你。',
        takeoverBusyHint: '这个 MBot 正在操作桌面。接管会先停下它。',
        botDrivingNote: 'MBot 正在操作桌面，需要的话可以先停止它。',
        stopBot: '停止',
        stopWork: '暂停',
            takeoverActive: '你已接管桌面。完成后退出键盘控制；若要 MBot 继续任务，请点“交还给 MBot”。',
            controlHeldElsewhere: '另一台设备正在操作这块屏幕，这里只能看。',
        myDesktop: '我的桌面',
        sharedScreen: '共享',
        screenSwitch: '桌面',
        handBack: '交还给 MBot',
        handBackBusy: '正在交还桌面…',
        handoffFallback: (step?: string) => `现在这一步${step ? `（${step}）` : ''}要你在桌面上接手（不是出错）：点「人类接管」，做完点「交还给 MBot」，我接着做。`,
        handoffNoticeClose: '关闭',
        handBackFailed: '桌面没有交还给 MBot。',
        noSharedDesktop: '没有 MBot 在共用你的桌面。',
        isolatedDesktop: '独立桌面',
        isolatedDesktopHint: '这个 MBot 使用自己的虚拟桌面。关闭后改回共用你的桌面。',
        desktopModeFailed: '桌面模式没有改成。',
        watching: '正在观看桌面。',
        asleepTitle: { computer: '桌面在休眠', phone: '屏幕在休眠', tablet: '屏幕在休眠' },
        desktopAsleep: {
            computer: '桌面在休眠。MBot 需要桌面步骤时会唤醒，或你点「唤醒」。',
            phone: '手机屏幕在休眠。MBot 需要时会唤醒，或你点「唤醒」。',
            tablet: '平板屏幕在休眠。MBot 需要时会唤醒，或你点「唤醒」。',
        },
        wakeDesktop: '唤醒',
        compatMode: 'H.264 通道不可用，已切换到兼容模式（画面可能无法显示）',
        wakingDesktop: (device: string) => `正在唤醒${device}…`,
        windowsInstalling: '正在首次安装 Windows 系统（下载与校验镜像），请稍候…',
        wakeFailed: (device: string) => `${device}唤醒失败：`,
        viewOnly: '仅观看',
        takeControl: '取得控制权',
        screenMode: '屏幕模式',
        viewerH264: 'H.264',
        viewerVnc: 'VNC',
        viewerHint: '切换桌面播放器：H.264（流畅、低延迟）或 VNC（备用）。',
        watchLockedHint: 'MBot 已把键盘交给你，完成登录后点“登录完成，继续”。',
        expandScreen: '放大',
        restoreScreen: '恢复',
        connectingDesktop: '正在连接桌面…',
        composerHint: 'Enter 发送，Shift+Enter 换行，↑↓ 翻看历史。',
        materialOversizeTitle: '超过上传上限，仍要发送？',
        materialOversizeAsk: (limit: string, files: string) => `这些文件超过当前的上传上限（${limit}）：\n\n${files}\n\n仍要发送吗？`,
        materialOversizeMore: (n: number) => `…另有 ${n} 个`,
        materialOversizeSend: '仍然发送',
        materialOversizeCancel: '取消',
        resizeList: '调整 MBot 列表宽度',
        resizeListHint: '拖动调整宽度，双击恢复默认。',
        moveIdentity: '拖动可移动。点击打开桌面。',
        botControl: 'MBot 正在操作桌面。',
        stillThere: '网站登录还在这个浏览器里。再发一条消息，这个 MBot 会接着操作。',
        userControl: '请在这个桌面的浏览器里完成登录或验证。登录会留在这个浏览器里，完成后交还。',
        userControlCaptcha: '请直接在这个画面里完成验证（拖动滑块或拼图）。完成后点「验证完成，继续」。',
        returnControl: '登录完成，继续',
        returnControlPublish: '已发布，继续',
        returnControlCaptcha: '验证完成，继续',
        returnControlOther: '完成，继续',
        userControlPublish: 'MBot 请你在这个页面点「发布」，点完后继续。',
        userControlOther: 'MBot 请你在这个桌面完成一步操作（见它的消息），完成后继续。',
        returnCommand: RETURN_COMMAND,
        unavailable: '后台 agent 不可用。',
            orderMissing: '这句没整理成可执行的安排，没有发出。',
            scheduleMissing: '这句没有整理成定时安排，没有设定。',
            restartLost: '这句在应用重启时还没发出去。可以照你的原话发过去，或者让我再读一次。',
            readingLost: '这句没读成安排——帮我读话的服务暂时没有回应。可以照你的原话发过去，或者让我再读一次。',
            readingAgain: '再读一次',
            readingVerbatim: '照原话发出',
        scheduleNone: '没有找到要取消的定时安排。',
        scheduleSet: '定时安排已设定。到时会在这里汇报。',
        scheduleStopped: '定时安排已停止。',
        schedules: '定时任务',
        tasks: '任务',
        sshTitle: 'SSH',
        sshSharedHint: '此账号的 MBot 共用这些 SSH 连接。',
        sshSessions: '连接',
        sshTasks: '远程后台任务',
        sshEmpty: '没有 SSH 连接或远程后台任务。',
        sshDisconnect: '断开',
        sshKill: '终止',
        sshCloseTitle: '断开 SSH',
        sshCloseAsk: (host: string) => `确定断开 ${host}？后台任务仍会继续运行。`,
        sshKillTitle: '终止远程任务',
        sshKillAsk: (command: string) => `确定终止这个远程后台任务？

${command}`,
        sshClosed: 'SSH 已断开。',
        sshKilled: '远程任务已终止。',
        artifacts: '产出物',
        artifactsEmpty: '还没有产出物。',
        artifactName: '名称',
        artifactSize: '大小',
        artifactTime: '时间',
        relayFiles: '中继文件',
        projectNotes: '项目笔记',
        relayFilesEmpty: '还没有中继文件。',
        relayFilesHint: '本地中继在云端 bot 与这台电脑之间搬运过的文件。',
        relayDirection: '方向',
        relayMissing: '文件已不在本机。',
        tasksEmpty: '目前没有进行中的任务。',
        taskRunning: '进行中',
        taskQueued: '排队中',
        taskWaiting: '等你回复',
        taskStale: '可能已中断',
        taskStarted: '开始',
        taskNextWake: '下次唤醒',
        taskStop: '停止',
        taskCancel: '取消',
        taskPause: '暂停',
        taskResume: '继续',
        taskAnswer: '回复',
        taskAnswerTitle: '回复 MBot',
        taskAnswerHint: '这个任务正在等你回复。告诉我下一步怎么做，或选下面的选项。',
        taskAnswerPlaceholder: '写下你的回复…',
        taskContinueNow: '立即继续',
        taskNeedReplyBadge: '需要你回复',
        taskConfirmDoneBadge: '可确认完成',
        taskWaitDesktopIdle: '等待桌面空闲，自动继续',
        taskDefaultBadge: '默认',
        taskDefaultAuto: (answer: string, left: string) => `未回复将在 ${left} 后按默认「${answer}」继续`,
        taskDefaultWillContinue: (answer: string) => `未回复时将按默认「${answer}」继续`,
        taskConfirmTitle: '回复这项任务',
        taskConfirmSend: '确认',
        taskOtherAnswer: '其他回复',
        taskPriority: '优先级',
        taskPriorityTitle: '设置优先级',
        taskPriorityHint: (current: number) => `当前优先级：${current}。输入 -100 到 100，数字越大越优先。`,
        taskPriorityShown: (priority: number) => `优先级 ${priority}`,
        taskInvalidPriority: '请输入 -100 到 100 的数字。',
        taskPaused: '已暂停。',
        taskResumed: '已继续。',
        taskAnswered: '回复已发出。',
        taskPrioritySaved: '优先级已更新。',
        taskStopped: '已停止。',
        taskCancelled: '已取消。',
        taskCompleted: '已确认完成。',
        taskStaleHint: '这条记录仍标为进行中，但可能已没有在跑。取消会关闭它。',
        taskUntitled: '未命名任务',
        scheduleEmpty: '还没有定时任务。',
        scheduleRemoveTitle: '删除定时任务',
        scheduleRemoveAsk: (name: string) => `确定删除定时任务「${name}」？`,
        schedulePaused: '已暂停',
        schedulePause: '暂停',
        scheduleResume: '继续',
        schedulePausedNotice: '定时任务已暂停。',
        scheduleResumedNotice: '定时任务已继续。',
        accountChanged: '这条没有发出。发出前账号已经切换。',
        llmSettings: '设置',
        llmSettingsHint: 'MBot 的模型与网络设置',
        settingsTitle: '设置',
        settingsTabModel: '模型',
        settingsTabNetwork: '网络',
        netTitle: '云桌面网络',
        netHint: '云桌面访问网站的方式，也是 MBot 的默认出网方式。切换后立即生效，桌面不会重启，登录状态保留。',
        netDefaultMark: '默认方式',
        netCurrent: (mode: string) => `当前：${mode}`,
        netProxy: '海外代理',
        netProxyHint: '所有网站都经内置的海外代理访问。',
        netDirect: '直连',
        netDirectHint: '所有网站都不经代理，由桌面直接访问。',
        netSmart: '智能',
        netSmartHint: '国内网站（京东、淘宝、百度等）直连，其余走代理。推荐。',
        netCustom: '自定义代理',
        netCustomHint: '所有网站都走你填写的代理服务器。',
        netRelay: '经当前桌面出网',
        netRelayHint: '流量从你正在用的这台电脑出去，网站看到的就是你本机的网络。',
        netFollowDefault: '走全局设置',
        netFollowDefaultHint: '没有单独设置时，跟着全局设置的出网方式。',
        netBotTitle: '本 MBot',
        netBotTitleFor: (name: string) => `MBot「${name}」`,
        netBotDialogTitle: '网络设置',
        netBotHint: '只作用于这个 MBot 的出网方式，优先于全局设置。',
        netBotShared: '这个 MBot 与账号共用一台电脑，出网方式跟随账号。',
        netBotNotApplied: '这个 MBot 暂时没能用上自己选的出网方式，流量仍跟账号一起出去。',
        netBotCurrent: (mode: string) => `当前生效：${mode}`,
        netBotAccountRoute: (mode: string) => `走全局设置，全局当前是${mode}。`,
        netProxyUrlLabel: '代理服务器',
        netProxyUrlPlaceholder: 'http://127.0.0.1:7890',
        netProxyUrlRequired: '请填写代理服务器地址。',
        netProxyUrlInvalid: '这不是有效的代理地址，请填写 http://主机:端口。',
        netProxyUrlPort: '代理地址需要带端口，例如 http://127.0.0.1:7890。',
        netLocked: '管理员已统一设置该项，这里无法修改。',
        netIntranetTitle: '内网桌面网络',
        netIntranetHint: '这是你在「桌面」里安装的内网桌面。流量从那台机器出去，这里选的出网方式就是它用的方式。',
        netIntranetRoute: '这是你在「桌面」里安装的内网桌面，流量从那台机器出去。',
        netSaved: '网络设置已保存。',
        netBotSaved: '本 MBot 的网络设置已保存。',
        settingsTabComputer: '电脑',
        settingsTabComputerGroup: '电脑与节点',
        settingsTabPermissionGroup: '权限与本机',
        settingsTabConnectGroup: '连接与协作',
        settingsSubComputerOps: '运行与维护',
        settingsSubDesktopNodes: '内网节点',
        settingsSubTeamPerm: '团队权限',
        settingsSubLocalAccess: '本机访问',
        settingsSubIM: 'IM 绑定',
        settingsSubFriends: '好友协作',
        settingsTabDesktop: '桌面',
        settingsTabLocal: '本地访问',
        settingsTabTools: 'MCP 与技能',
        settingsTabVoice: '语音',
        settingsTabMotion: '动效',
        settingsTabNotification: '通知提醒',
        settingsTabExperience: '体验与提醒',
        settingsTabPermission: '权限',
        settingsTabIM: 'IM',
        settingsTabFriends: '友好用户',
        settingsTabSearch: '搜索引擎',
        settingsTabKnowledge: '知识库',
        pcTitle: '云电脑',
        pcIntranetTitle: '内网桌面',
        pcIntranetShared: '这是你在「桌面」里安装的内网桌面。在这台机器上创建的 MBot 使用它，云端 MBot 仍在云电脑。重启或重置只影响这台机器上的 MBot。',
        pcIntranetRestartConfirm: '确定重启这台内网桌面？',
        pcIntranetResetConfirm: '确定重置这台内网桌面？',
        pcShared: '在云端创建的 MBot 共用这台电脑。在你安装的机器上创建的 MBot 留在那台机器。重启或重置只影响这台电脑上的 MBot。',
        pcRestart: '重启电脑',
        pcRestartShort: '重启',
        pcRestartDesc: [
            '像给电脑关机再开机。',
            '打开的窗口会关闭，这台电脑上 MBot 正在跑的任务会中断。',
            '文件、安装的软件、网站登录都保留（关机前会先保存登录状态）。',
            '约需 1 分钟。',
            '电脑卡顿或浏览器异常时，先试这个。',
        ],
        pcRestartConfirm: '确定重启云电脑？',
        pcRestartForce: '中断任务并重启',
        pcRestartWorking: '正在重启…先保存网站登录，再重新开机，请不要关闭窗口。',
        pcRestartDone: '已重启。下次你或 MBot 使用电脑时，浏览器会自动打开。',
        pcReset: '重置电脑',
        pcResetShort: '重置',
        pcResetDesc: [
            '按当前系统镜像重建这台电脑的一部分或全部，保留多少由你在下方选择。',
            '打开的窗口会关闭，这台电脑上 MBot 正在跑的任务会中断。',
            '约需 1–3 分钟（如需下载新系统会更久）。',
            '重启解决不了问题时再用。',
        ],
        pcResetConfirm: '确定重置云电脑？',
        pcResetForce: '中断任务并重置',
        pcResetWorking: '正在软件重置…保留网站登录和你的文件，清除写在数据卷之外的系统改动，并按当前镜像重建 /opt 和 /usr/local，请不要关闭窗口。',
        pcResetSoftware: '软件重置（默认）',
        pcResetSoftwareDesc: [
            '保留：网站登录和浏览器资料（包括所有 Bot 的）、主目录文件、apt 安装的软件和系统设置。',
            '清除：在 apt 以外自己安装的软件（/opt 和 /usr/local），以及写在数据卷之外的系统改动（管理员会保留一份备份）。',
        ],
        pcResetSoftwareGo: '软件重置',
        pcResetSoftwareDone: '软件重置完成，网站登录、主目录文件、apt 安装的软件和系统设置都已保留；apt 以外安装的软件（/opt 和 /usr/local）和写在数据卷之外的系统改动已按当前镜像重建。',
        pcResetSystem: '系统重置',
        pcResetSystemDesc: [
            '保留：网站登录和浏览器资料（包括所有 Bot 的）、主目录文件。',
            '清除：软件重置会清除的全部内容，以及 apt 安装的软件和系统设置（/usr、/etc、dpkg 与 apt 记录），全部恢复成当前桌面镜像的样子（管理员会保留一份备份）。',
        ],
        pcResetSystemGo: '系统重置',
        pcResetSystemWorking: '正在系统重置…保留网站登录和你的文件，再按当前镜像重建系统，请不要关闭窗口。',
        pcResetSystemDone: '系统重置完成，网站登录和主目录文件已保留，系统已恢复成当前镜像的样子。',
        pcResetFactory: '恢复出厂',
        pcResetFactoryDesc: [
            '清除：系统重置会清除的全部内容，以及网站登录、浏览器资料和主目录文件——整台电脑恢复成当前桌面镜像的出厂状态（管理员会保留一份备份）。',
            '之后你和 Bot 都要重新登录每个网站。',
        ],
        pcResetFactoryGo: '恢复出厂',
        pcResetFactoryAck: '我知道网站登录、浏览器资料和主目录文件都会清除，无法自行找回',
        pcResetFactoryWorking: '正在恢复出厂…按当前镜像重建整台电脑，请不要关闭窗口。',
        pcResetFactoryDone: '已恢复出厂。网站登录和主目录文件已清除，你需要重新登录每个网站。',
        pcResetDisabled: '管理员已关闭重置功能。',
        pcActiveRuns: (count: number) => `当前有 ${count} 个 MBot 任务在这台电脑上运行，继续会中断它们。`,
        pcBusy: '有 MBot 正在用这台电脑执行任务，继续会中断该任务。',
        llmTitle: 'MBot 用的模型',
        llmSharedHint: '这个账号下的所有 MBot 共用这里的模型，改了一起生效。',
        llmUseDefault: '默认',
        llmDefaultHint: '只影响云端 MBot。前台、后台、电脑操作和定位都跟着 Hub 或管理员的默认。',
        llmUseCustom: '自定义',
        llmCustomHint: '只影响云端 MBot。在这台电脑上为每个角色指定服务商和模型。',
        llmProviderLabel: '服务商',
        llmModelLabel: '模型',
        llmModelLoading: '正在获取模型列表…',
        llmModelEmpty: '这个服务商暂时没有可选模型。',
        llmNoProviders: '这台电脑还没有填好 key 的服务商。先到设置 → 服务商添加一个。',
        llmRoleSaveHint: '有些角色还只在这台电脑上。保存一次后才会交给 MBot。',
        llmTest: '测试',
        llmTesting: '测试中…',
        llmTestOk: '可用，模型已回复。',
        llmCustomMark: (detail: string) => detail ? `正在使用自定义模型：${detail}` : '正在使用自定义模型',
    };
}

// The first reply is this turn's understanding and method. The child agent
// receives that order, not the raw sentence. The result still lands later,
// on its own bubble.

// Delivery failures are reported the way a colleague would excuse a network
// hiccup, instead of pasting the operator-facing Hub error into the chat. The
// wording maps at display time (named in friendlyFailure), so storage keeps
// the raw error for the log.
function friendlyFailure(raw: string, lang: string): string {
    const detail = String(raw || '').trim();
    if (!detail) return '';
    if (/没有在时限内|timed? ?out|超时|逾時|deadline exceeded/i.test(detail)) {
        return localizeText(lang, 'This task took too long and timed out on my side. The desktop is untouched — please send it again in a bit.', '这个任务等了太久，我这边超时了。稍后再发一次试试。', '這個任務等了太久，我這邊逾時了。稍後再發一次試試。');
    }
    if (/bot system-free credits limit is exhausted|selected model grant credits are exhausted|requires a grant-backed service group|LLM_SERVICE_CREDITS_EXHAUSTED|LLM_SERVICE_CREDITS_REQUIRED/i.test(detail)) {
        return localizeText(lang, 'Your credits are used up. Top up, or switch this MBot to your own model.', '你的 Credits 已经用完。请充值，或把这个 MBot 改成自己的模型。', '你的 Credits 已經用完。請充值，或把這個 MBot 改成自己的模型。');
    }
    if (/LLM_SERVICE_GRANT_EXPIRED|grant has expired/i.test(detail)) {
        return localizeText(lang, 'Your credits have expired. Top up, or switch this MBot to your own model.', '你的 Credits 已过期。请充值，或把这个 MBot 改成自己的模型。', '你的 Credits 已過期。請充值，或把這個 MBot 改成自己的模型。');
    }
    if (/interrupted: service restarted|service restarted while the run|run interrupted/i.test(detail)) {
        return localizeText(lang, 'My server restarted while I was on this, so it stopped partway. Ask me again if you still need it.', '刚才服务器重启，这个任务做到一半停了。还需要的话跟我说一声，我再做一次。', '剛才伺服器重啟，這個任務做到一半停了。還需要的話跟我說一聲，我再做一次。');
    }
    if (/COMMITMENT_CLOSED|already finished or closed|这项任务已结束/i.test(detail)) {
        return localizeText(lang, 'This task has already ended and no longer needs a reply.', '这项任务已结束，无需再回复。', '這項任務已結束，無需再回覆。');
    }
    if (/<(?:!doctype\s+html|html\b|head\b|body\b)/i.test(detail)) {
        const titleMatch = detail.match(/<title[^>]*>([^<]+)<\/title>/i);
        const h1Match = detail.match(/<h1[^>]*>([^<]+)<\/h1>/i);
        const rawLabel = (titleMatch?.[1] || h1Match?.[1] || '').replace(/\s+/g, ' ').trim();
        const label = rawLabel.length > 80 ? `${rawLabel.slice(0, 79)}…` : rawLabel;
        if (label) {
            return localizeText(
                lang,
                `Service temporarily unavailable (${label}). Please try again shortly.`,
                `服务暂时不可用（${label}），请稍后重试。`,
                `服務暫時不可用（${label}），請稍後重試。`,
            );
        }
        return localizeText(
            lang,
            'Service temporarily unavailable. Please try again shortly.',
            '服务暂时不可用，请稍后重试。',
            '服務暫時不可用，請稍後重試。',
        );
    }
    if (/unavailable|不可达/i.test(detail)) {
        return localizeText(lang, 'This one did not go through — I cannot reach my server right now. Please try sending it again in a moment.', '这条没送到——我这边暂时连不上我的服务器。麻烦稍后再发一次。', '這條沒送到——我這邊暫時連不上我的伺服器。麻煩稍後再發一次。');
    }
    return detail;
}

// A failed bubble rewrites an operator error. The question this run asked is
// shown as written, even when it mentions a timeout or an unreachable host.
export function desktopBotBubbleBody(content: string, failed: boolean, question: string, lang: string): string {
    const body = visibleDesktopText(content || '', lang);
    if (failed && (question || '').trim() !== body.trim()) {
        return friendlyFailure(body, lang) || body;
    }
    return body;
}

// The queued variant is only for a line that cannot start yet: an earlier
// message is still being read, or the person still has the keyboard. A job
// that is already running does not use this copy.
function queuedAckReply(content: string, lang: string, wait: 'task' | 'keyboard' | 'ahead' = 'task'): string {
    const flat = content.replace(/\s+/g, ' ').trim();
    const task = flat.length > 16 ? `${flat.slice(0, 15)}…` : flat;
    if (wait === 'ahead') {
        return task
            ? localizeText(lang, "Got it, I'll fold that in and let you know when it's done.", '好，我一起弄好，做完告诉你。', '好，我一起弄好，做完告訴你。')
            : localizeText(lang, "Got it, I'll fold that in and let you know when it's done.", '好，我一起弄好，做完告诉你。', '好，我一起弄好，做完告訴你。');
    }
    if (wait === 'keyboard') {
        return task
            ? localizeText(lang, "OK — once you're done on the desktop I'll do this and tell you how it went.", '好，等你在桌面上弄完我就做这个，做完告诉你。', '好，等你在桌面上弄完我就做這個，做完告訴你。')
            : localizeText(lang, "OK — once you're done on the desktop I'll do this and tell you how it went.", '好，等你在桌面上弄完我就做这个，做完告诉你。', '好，等你在桌面上弄完我就做這個，做完告訴你。');
    }
    return task
        ? localizeText(lang, "OK, I'll do this right after what I'm on now and tell you how it went.", '好，手上这件做完就弄这个，弄好告诉你。', '好，手上這件做完就弄這個，弄好告訴你。')
        : localizeText(lang, "OK, I'll do this right after what I'm on now and tell you how it went.", '好，手上这件做完就弄这个，弄好告诉你。', '好，手上這件做完就弄這個，弄好告訴你。');
}

function messageID() {
    return `m-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

const DESKTOP_BOT_WATCH_INTERVAL_MS = 4000;

// How long the VNC fallback holds before H.264 earns another attempt when
// the view URL never changed — a restarted endpoint or a dead encoder can
// recover without a token remint. A failed retry re-latches the fallback,
// so the cost of a permanently-broken stream is one connect burst per
// interval, not a render loop.
const DESKTOP_H264_RETRY_MS = 5 * 60 * 1000;

// One generation per open of the desktop stage. It starts at the clock so a
// reloaded page does not reuse a generation the previous page already closed.
let nextDesktopWatchEpoch = Date.now();
function takeDesktopWatchEpoch(): number {
    nextDesktopWatchEpoch += 1;
    return nextDesktopWatchEpoch;
}

function pendingReplyIsStale(message: DesktopBotMessage, now = Date.now()): boolean {
    return pendingBotReplyIsStale(message, now);
}

const ChatShot = memo(function ChatShot({ src, alt, openLabel, onOpen }: { src: string; alt: string; openLabel: string; onOpen: (src: string, trigger: HTMLButtonElement) => void }) {
    return (
        <button
            type="button"
            className="desktop-bot-chat__shot-open"
            data-testid="desktop-bot-screenshot-open"
            title={openLabel}
            aria-label={openLabel}
            onClick={event => onOpen(src, event.currentTarget)}
        >
            <img
                className="desktop-bot-chat__shot"
                data-testid="desktop-bot-screenshot"
                alt={alt}
                decoding="async"
                draggable={false}
                src={src}
            />
        </button>
    );
});

// The data URL is built here, not in the workspace render. Typing in the
// composer re-renders that parent, and a screenshot's base64 is up to about
// a megabyte — this boundary skips the copy while the bytes are unchanged.
const InlineChatShot = memo(function InlineChatShot({ mime, data, alt, openLabel, onOpen }: { mime: string; data: string; alt: string; openLabel: string; onOpen: (src: string, trigger: HTMLButtonElement) => void }) {
    return <ChatShot src={`data:${mime};base64,${data}`} alt={alt} openLabel={openLabel} onOpen={onOpen} />;
});

// Above the bot page and the assistant image drawer; alert dialogs stay at 120000.
function BotShotPreview({ src, alt, closeLabel, zoomInLabel, zoomOutLabel, onClose }: { src: string; alt: string; closeLabel: string; zoomInLabel: string; zoomOutLabel: string; onClose: () => void }) {
    const closeRef = useRef<HTMLButtonElement | null>(null);
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [zoomed, setZoomed] = useState(false);
    const zoomedRef = useRef(false);
    zoomedRef.current = zoomed;
    const { backdropProps } = useSafeBackdropDismiss(onClose);
    useEffect(() => { setZoomed(false); }, [src]);

    useEffect(() => {
        closeRef.current?.focus({ preventScroll: true });
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key === 'Escape') {
                event.preventDefault();
                event.stopPropagation();
                if (zoomedRef.current) {
                    setZoomed(false);
                    return;
                }
                onClose();
                return;
            }
            // The preview covers the page. Tab must not walk into the composer
            // or the bot list underneath it.
            if (event.key !== 'Tab') return;
            event.preventDefault();
            event.stopPropagation();
            const controls = Array.from(dialogRef.current?.querySelectorAll<HTMLElement>('button:not([disabled]), [role="button"]') || []);
            if (controls.length === 0) return;
            const current = controls.indexOf(document.activeElement as HTMLElement);
            const next = event.shiftKey
                ? controls[(current <= 0 ? controls.length : current) - 1]
                : controls[(current + 1) % controls.length];
            next.focus({ preventScroll: true });
        };
        document.addEventListener('keydown', onKey, true);
        const html = document.documentElement;
        const prev = { body: document.body.style.overflow, html: html.style.overflow };
        document.body.style.overflow = html.style.overflow = 'hidden';
        return () => {
            document.removeEventListener('keydown', onKey, true);
            document.body.style.overflow = prev.body;
            html.style.overflow = prev.html;
        };
    }, [onClose]);

    const overlay = (
        <div
            ref={dialogRef}
            className={'desktop-bot-shot-preview' + (zoomed ? ' is-zoomed' : '')}
            role="dialog"
            aria-modal="true"
            aria-label={alt}
            data-testid="desktop-bot-shot-preview"
            {...backdropProps}
        >
            <button
                ref={closeRef}
                type="button"
                className="desktop-bot-shot-preview__close"
                data-testid="desktop-bot-shot-preview-close"
                aria-label={closeLabel}
                title={closeLabel}
                onClick={onClose}
            >
                ×
            </button>
            <img
                className={'desktop-bot-shot-preview__image' + (zoomed ? ' is-zoomed' : '')}
                data-testid="desktop-bot-shot-preview-image"
                alt=""
                title={zoomed ? zoomOutLabel : zoomInLabel}
                aria-label={zoomed ? zoomOutLabel : zoomInLabel}
                role="button"
                tabIndex={0}
                aria-pressed={zoomed}
                draggable={false}
                src={src}
                onClick={event => {
                    event.stopPropagation();
                    setZoomed(value => !value);
                }}
                onKeyDown={event => {
                    if (event.key !== 'Enter' && event.key !== ' ') return;
                    event.preventDefault();
                    event.stopPropagation();
                    setZoomed(value => !value);
                }}
            />
        </div>
    );
    if (typeof document === 'undefined') return overlay;
    return createPortal(overlay, document.body);
}

function pictureSrc(shot: unknown): string {
    const record = shot as { mime?: unknown; MIME?: unknown; data?: unknown; Data?: unknown } | undefined;
    const mime = String(record?.mime || record?.MIME || '').trim().toLowerCase();
    const data = String(record?.data || record?.Data || '').replace(/\s+/g, '');
    if ((mime !== 'image/png' && mime !== 'image/jpeg') || !data) return '';
    return `data:${mime};base64,${data}`;
}

const AttachmentShot = memo(function AttachmentShot({ botId, runId, id, alt, openLabel, onOpen, retryLabel }: { botId: string; runId?: string; id: string; alt: string; openLabel: string; onOpen: (src: string, trigger: HTMLButtonElement) => void; retryLabel: string }) {
    const [src, setSrc] = useState('');
    const [missing, setMissing] = useState(false);
    const [attempt, setAttempt] = useState(0);
    useEffect(() => {
        let live = true;
        const load = async () => {
            try {
                const shot = await FetchDesktopBotAttachment(botId, id);
                const next = pictureSrc(shot);
                if (next) {
                    if (live) { setSrc(next); setMissing(false); }
                    return;
                }
            } catch { /* the durable file may be gone; Hub still has the run */ }
            if (runId) {
                try {
                    const shot = await RefetchDesktopBotRunImage(botId, runId, id);
                    const next = pictureSrc(shot);
                    if (next) {
                        if (live) { setSrc(next); setMissing(false); }
                        return;
                    }
                } catch { /* shown as a retry */ }
            }
            if (live) setMissing(true);
        };
        void load();
        return () => { live = false; };
    }, [botId, runId, id, attempt]);
    if (!src && missing) return <DesktopPictureMissing label={retryLabel} onRetry={() => { setMissing(false); setAttempt(value => value + 1); }} />;
    if (!src) return null;
    return <ChatShot src={src} alt={alt} openLabel={openLabel} onOpen={onOpen} />;
});

function shotFileID(path: string): string {
    const base = path.split(/[/\\]/).pop() || '';
    return base.replace(/\.(png|jpe?g)$/i, '');
}

const BotShot = memo(function BotShot({ path, botId, runId, alt, openLabel, onOpen, retryLabel }: { path: string; botId?: string; runId?: string; alt: string; openLabel: string; onOpen: (src: string, trigger: HTMLButtonElement) => void; retryLabel: string }) {
    const [src, setSrc] = useState('');
    const [missing, setMissing] = useState(false);
    const [attempt, setAttempt] = useState(0);
    useEffect(() => {
        let live = true;
        const show = (shot: { mime?: string; data?: string } | null) => {
            const next = pictureSrc(shot);
            if (!live) return;
            if (next) { setSrc(next); setMissing(false); }
            else setMissing(true);
        };
        void ReadDesktopBotShot(path).then(async shot => {
            if (pictureSrc(shot) || !botId || !runId) {
                show(shot);
                return;
            }
            const id = shotFileID(path);
            if (!id) { show(null); return; }
            try {
                show(await RefetchDesktopBotRunImage(botId, runId, id));
            } catch {
                if (live) setMissing(true);
            }
        }).catch(async () => {
            if (!botId || !runId) { if (live) setMissing(true); return; }
            const id = shotFileID(path);
            if (!id) { if (live) setMissing(true); return; }
            try {
                show(await RefetchDesktopBotRunImage(botId, runId, id));
            } catch {
                if (live) setMissing(true);
            }
        });
        return () => { live = false; };
    }, [path, botId, runId, attempt]);
    if (!src && missing) return <DesktopPictureMissing label={retryLabel} onRetry={() => { setMissing(false); setAttempt(value => value + 1); }} />;
    if (!src) return null;
    return <ChatShot src={src} alt={alt} openLabel={openLabel} onOpen={onOpen} />;
});

// Cards in a reply: a link opens in the system browser, a path opens the file
// (or shows it in its folder). botID selects the copy this bot delivered
// when the card still quotes the cloud path.
const botChipOpenLink = (url: string) => BrowserOpenURL(url);

function botPathKind(path: string, message: { localPaths?: string[]; shotPaths?: string[] }) {
    return classifyBotPath(path, { guiPaths: [...(message.localPaths || []), ...(message.shotPaths || [])] });
}

function BotTranscriptChipProvider({ botId, messages, children }: {
    botId: string;
    messages: Parameters<typeof guiPathsFromMessages>[0];
    children: ReactNode;
}) {
    const value = useMemo(() => {
        const guiPaths = guiPathsFromMessages(messages);
        return {
            openLink: botChipOpenLink,
            openPath: (event: { preventDefault: () => void; stopPropagation: () => void }, path: string) => { void openBotFile(event, path, botId); },
            openDesktopPath: (event: { preventDefault: () => void; stopPropagation: () => void }, path: string) => openDesktopContainerFile(botId, event, path),
            pathKind: (path: string) => classifyBotPath(path, { guiPaths }),
        };
    }, [botId, messages]);
    return <BotChipContext.Provider value={value}>{children}</BotChipContext.Provider>;
}

function BotMessageChipProvider({ botId, localPaths, shotPaths, children }: {
    botId: string;
    localPaths?: string[];
    shotPaths?: string[];
    children: ReactNode;
}) {
    const value = useMemo(() => ({
        openLink: botChipOpenLink,
        openPath: (event: { preventDefault: () => void; stopPropagation: () => void }, path: string) => { void openBotFile(event, path, botId); },
        openDesktopPath: (event: { preventDefault: () => void; stopPropagation: () => void }, path: string) => openDesktopContainerFile(botId, event, path),
        pathKind: (path: string) => botPathKind(path, { localPaths, shotPaths }),
    }), [botId, localPaths, shotPaths]);
    return <BotChipContext.Provider value={value}>{children}</BotChipContext.Provider>;
}

function openDesktopContainerFile(botId: string, event: { preventDefault: () => void; stopPropagation: () => void }, filePath: string) {
    event.preventDefault();
    event.stopPropagation();
    void FetchDesktopBotContainerFile(botId, filePath).then(saved => {
        if (!saved) return;
        void OpenFileOrShowInFolder(saved).catch(() => ShowItemInFolder(saved));
    }).catch(() => undefined);
}

function openBotFile(event: { preventDefault: () => void; stopPropagation: () => void }, filePath: string, botID?: string): Promise<void> {
    event.preventDefault();
    event.stopPropagation();
    const openForBot = (window as unknown as { go?: { main?: { App?: { OpenBotFile?: (id: string, path: string) => Promise<void> } } } }).go?.main?.App?.OpenBotFile;
    const open = botID && openForBot ? openForBot(botID, filePath) : OpenFileOrShowInFolder(filePath);
    // Showing the folder is the fallback. If that fails too, the caller can
    // say so; swallowing both left a click that did nothing.
    return open.catch(() => ShowItemInFolder(filePath));
}

// loadSaidPicture fetches a picture a bot sent as its own message, so the
// chat can show it. A large file comes back as a local path; that path is
// read the same way as a screenshot already on this computer.
async function loadSaidPicture(noteId: string, name: string): Promise<{ mime: string; data: string }> {
    const file = await FetchDesktopBotMailFile(noteId, name) as { mime?: string; MIME?: string; data?: string; Data?: string; local_path?: string; LocalPath?: string } | undefined;
    const data = String(file?.data || file?.Data || '').replace(/\s+/g, '');
    const mime = String(file?.mime || file?.MIME || '');
    if (data) return { mime, data };
    const path = String(file?.local_path || file?.LocalPath || '');
    if (!path) return { mime, data: '' };
    const shot = await ReadDesktopBotShot(path) as { mime?: string; MIME?: string; data?: string; Data?: string } | undefined;
    return {
        mime: String(shot?.mime || shot?.MIME || mime),
        data: String(shot?.data || shot?.Data || '').replace(/\s+/g, ''),
    };
}

// openFeedFile downloads a file a bot shared with a Hub message (the same
// bytes on every client). A failure is thrown to the chip, which shows it.
async function loadSaidImage(noteId: string, name: string): Promise<{ mime: string; data: string } | null> {
    const file = await FetchDesktopBotMailFile(noteId, name);
    const mime = String(file?.mime || '').trim().toLowerCase();
    const data = String(file?.data || '').replace(/\s+/g, '');
    if (data && (mime === 'image/png' || mime === 'image/jpeg' || mime === 'image/jpg')) {
        return { mime: mime === 'image/jpg' ? 'image/jpeg' : mime, data };
    }
    if (file?.local_path) {
        const shot = await ReadDesktopBotShot(file.local_path);
        const record = shot as { mime?: unknown; MIME?: unknown; data?: unknown; Data?: unknown } | undefined;
        const kind = String(record?.mime || record?.MIME || mime || '').trim().toLowerCase();
        const bytes = String(record?.data || record?.Data || '').replace(/\s+/g, '');
        if ((kind === 'image/png' || kind === 'image/jpeg') && bytes) return { mime: kind, data: bytes };
    }
    return null;
}

async function openFeedFile(noteId: string, name: string): Promise<void> {
    const file = await FetchDesktopBotMailFile(noteId, name) as { name?: string; mime?: string; data?: string; local_path?: string; LocalPath?: string } | undefined;
    const path = String(file?.local_path || file?.LocalPath || '');
    if (path) {
        // A large file: this app downloaded it from Hub into the bot's folder.
        await OpenFileOrShowInFolder(path).catch(() => ShowItemInFolder(path));
        return;
    }
    if (!file || !file.data) throw new Error('Hub 上没有这个文件');
    saveDesktopFile({ name: file.name || name, mime: file.mime || 'application/octet-stream', data: file.data } as DesktopBotFile);
}

function inlineImageMIME(file: { mime?: string; name?: string }): 'image/png' | 'image/jpeg' {
    const mime = String(file.mime || '').toLowerCase();
    if (mime === 'image/jpeg' || mime === 'image/jpg' || /\.jpe?g$/i.test(file.name || '')) return 'image/jpeg';
    return 'image/png';
}

function fileIsInlineImage(file: { mime?: string; name?: string; data?: string }): boolean {
    const mime = String(file.mime || '').toLowerCase();
    const name = file.name || '';
    const image = mime === 'image/png' || mime === 'image/jpeg' || mime === 'image/jpg' || /\.(png|jpe?g)$/i.test(name);
    return image && !!file.data;
}

function saveDesktopFile(file: DesktopBotFile) {
    const binary = atob(file.data);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
    const blob = new Blob([bytes], { type: file.mime });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = file.name;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
}

type PendingSend = { botId: string; messageId: string; settled: boolean; admitted: boolean;
    // hubSeen marks a turn Hub has listed at least once. A turn Hub never
    // listed is still being admitted here, so it must not be retired by a
    // list that cannot know about it yet.
    hubSeen?: boolean;
    // hubMisses counts the reads in which Hub did not list this turn.
    hubMisses?: number };

// The page chooses the durable turn key before admission starts. A reload in
// the admission window can then still match Hub's delivery exactly; waiting
// for Go to return a generated id left that window uncorrelatable.
let desktopBotTurnRequestSeq = 0;
function newDesktopBotTurnRequestID(): string {
    desktopBotTurnRequestSeq = (desktopBotTurnRequestSeq + 1) % 46656; // 36^3
    const seq = desktopBotTurnRequestSeq.toString(36).padStart(3, '0');
    const random = globalThis.crypto?.randomUUID
        ? globalThis.crypto.randomUUID().replace(/-/g, '').slice(0, 12)
        : `${Math.random().toString(36).slice(2, 10)}${seq}`;
    return `desktop-bot-${Date.now().toString(36)}-${random}`;
}

// Hub's default per-bot cap on concurrent runs (MACLAW_BOT_PARALLEL_RUNS).
// Screen work defaults to one run because parallel runs share one browser
// session; an operator can still raise Hub's cap explicitly.
let DESKTOP_BOT_PARALLEL_RUNS = 1;

export function setDesktopBotParallelRuns(n: number) {
    DESKTOP_BOT_PARALLEL_RUNS = Number.isFinite(n) && n >= 1 ? Math.floor(n) : 1;
}

// The desktop panel follows the user's intent. 'auto' is set by live events
// so the stage stops flashing away, 'user' by the identity chip / 接管, and
// 'off' by 收起 — an auto event never reopens a panel the person collapsed.
type DesktopPanelState = 'auto' | 'user' | 'off' | undefined;
type PanelSection = 'details' | 'computer' | 'schedules' | 'tasks' | 'artifacts' | 'relay' | 'notes';

function requestOwnsStoredMessage(userId: string, sessionKey: string, requestId: string): boolean {
    if (!requestId) return false;
    const split = sessionKey.lastIndexOf(':');
    const botId = split >= 0 ? sessionKey.slice(split + 1) : sessionKey;
    if (!botId) return false;
    return messagesForBot(userId, botId).some(item => item.requestId === requestId);
}

function sessionBotId(sessionKey: string, userId: string): string {
    const split = sessionKey.lastIndexOf(':');
    if (split <= 0 || sessionKey.slice(0, split) !== userId) return '';
    return sessionKey.slice(split + 1);
}

export function formatCreated(ts: number): string {
    if (!ts) return '';
    const date = new Date(ts);
    const pad = (n: number) => String(n).padStart(2, '0');
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

// Hub sends Bot.created_at as RFC3339. An empty or unreadable value stays blank
// instead of pretending the bot was created when this page loaded.
function createdMillis(value: string | undefined): number {
    const parsed = Date.parse(String(value || '').trim());
    return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

// The old list track grew to 360px. The default is five sixths of that.
const LIST_WIDTH_DEFAULT = 300;
const LIST_WIDTH_MIN = 240;
const LIST_WIDTH_MAX = 480;
const LIST_WIDTH_KEY = 'maclaw.desktopBotListWidth.v1';
const LIST_PANEL_BREAKPOINT = 1181;
const LIST_PANEL_WIDTH = 400;

function clampListWidth(value: number, containerWidth = 0, panelBeside = false): number {
    const numeric = Number(value);
    let next = Number.isFinite(numeric) ? numeric : LIST_WIDTH_DEFAULT;
    let max = LIST_WIDTH_MAX;
    if (containerWidth > 0) {
        // Leave the conversation a readable column. The profile panel only
        // takes a real column once the viewport matches the wide-panel rule.
        const chatMin = containerWidth <= 960 ? 240 : 320;
        const reserved = panelBeside ? LIST_PANEL_WIDTH : 0;
        max = Math.min(max, Math.max(LIST_WIDTH_MIN, containerWidth - reserved - chatMin));
    }
    return Math.round(Math.min(max, Math.max(LIST_WIDTH_MIN, next)));
}

// The wide-panel rule is a viewport media query. The workspace is narrower
// than the viewport by the nav rail, so its own width cannot decide this.
function botListPanelBeside(open: boolean): boolean {
    if (!open || typeof window.matchMedia !== 'function') return false;
    return window.matchMedia(`(min-width: ${LIST_PANEL_BREAKPOINT}px)`).matches;
}

// clientX is in viewport pixels. The shell scales the layout with
// transform: scale(var(--ui-scale)), so a raw delta overshoots the pointer.
function pointerToLayout(el: HTMLElement | null): number {
    if (!el) return 1;
    const layout = el.clientWidth;
    const visual = el.getBoundingClientRect().width;
    if (!(layout > 0) || !(visual > 0)) return 1;
    const scale = visual / layout;
    return scale > 0 ? scale : 1;
}

// The identity chip starts centered. A drag stores its place as a fraction of
// the chat column, so the next open and a resized window keep that place.
const IDENTITY_POS_KEY = 'maclaw.desktopBotIdentityPos.v1';
const IDENTITY_MARGIN = 8;
const IDENTITY_DRAG_SLOP = 4;

type IdentityPos = { nx: number; ny: number };

function readIdentityPos(): IdentityPos | null {
    try {
        const raw = window.localStorage.getItem(IDENTITY_POS_KEY);
        if (!raw) return null;
        const parsed = JSON.parse(raw) as { nx?: unknown; ny?: unknown };
        const nx = Number(parsed?.nx);
        const ny = Number(parsed?.ny);
        if (!Number.isFinite(nx) || !Number.isFinite(ny)) return null;
        return { nx: Math.min(1, Math.max(0, nx)), ny: Math.min(1, Math.max(0, ny)) };
    } catch {
        return null;
    }
}

function identityTravel(chat: HTMLElement, chip: HTMLElement) {
    const width = chat.clientWidth;
    const height = chat.clientHeight;
    const scale = pointerToLayout(chat);
    // The composer stays reachable. Its border box is read in the same layout
    // pixels as the chip's top. offsetTop follows a different offsetParent once
    // an ancestor is transformed, and would let the chip sit on the send box.
    // An unlaid-out composer (height 0) is not a limit. A short column still is:
    // the chip then stays at the top margin instead of covering the send box.
    let limitBottom = height;
    const form = chat.querySelector('.desktop-bot-chat__form');
    if (form instanceof HTMLElement && scale > 0) {
        const chatRect = chat.getBoundingClientRect();
        const formRect = form.getBoundingClientRect();
        if (formRect.height > 0 && chatRect.height > 0) {
            const formTop = (formRect.top - chatRect.top) / scale;
            if (Number.isFinite(formTop)) limitBottom = Math.min(height, Math.max(0, formTop));
        }
    }
    return {
        scale,
        width,
        height,
        maxX: Math.max(0, width - chip.offsetWidth - IDENTITY_MARGIN * 2),
        maxY: Math.max(0, limitBottom - chip.offsetHeight - IDENTITY_MARGIN * 2),
    };
}

function identityPixels(pos: IdentityPos, travel: { maxX: number; maxY: number }) {
    return {
        left: IDENTITY_MARGIN + pos.nx * travel.maxX,
        top: IDENTITY_MARGIN + pos.ny * travel.maxY,
    };
}

function identityFraction(left: number, top: number, travel: { maxX: number; maxY: number }): IdentityPos {
    const nx = travel.maxX > 0 ? (left - IDENTITY_MARGIN) / travel.maxX : 0;
    const ny = travel.maxY > 0 ? (top - IDENTITY_MARGIN) / travel.maxY : 0;
    return { nx: Math.min(1, Math.max(0, nx)), ny: Math.min(1, Math.max(0, ny)) };
}

function RowActionIcon({ name }: { name: 'rename' | 'remove' | 'style' | 'network' }) {
    const stroke = {
        fill: 'none',
        stroke: 'currentColor',
        strokeWidth: 1.6,
        strokeLinecap: 'round' as const,
        strokeLinejoin: 'round' as const,
    };
    return (
        <svg className="desktop-bot-workspace__action-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
            {name === 'rename' && (
                <>
                    <path {...stroke} d="M9.2 2.8 13.2 6.8 6.2 13.8H2.2V9.8L9.2 2.8Z" />
                    <path {...stroke} d="m8 4 4 4" />
                </>
            )}
            {name === 'style' && (
                <>
                    <path {...stroke} d="M3 12.5c1.2-3.6 3.1-6.6 6-8.8l3.3 3.3c-2.2 2.9-5.2 4.8-8.8 6" />
                    <path {...stroke} d="M10.4 2.6 13.4 5.6" />
                </>
            )}
            {name === 'remove' && (
                <>
                    <path {...stroke} d="M3 4.2h10" />
                    <path {...stroke} d="M6.2 4.1V2.7h3.6v1.4" />
                    <path {...stroke} d="m4.2 4.2.6 9.2h6.4l.6-9.2" />
                </>
            )}
            {name === 'network' && (
                <>
                    <path {...stroke} d="M1.8 6.1a9 9 0 0 1 12.4 0" />
                    <path {...stroke} d="M4.2 8.7a5.6 5.6 0 0 1 7.6 0" />
                    <path {...stroke} d="M6.5 11.3a2.3 2.3 0 0 1 3 0" />
                    <circle cx="8" cy="13.4" r="0.9" fill="currentColor" stroke="none" />
                </>
            )}
        </svg>
    );
}

// The handle that picks a row up. Six dots, the usual grip shape.
function GripIcon() {
    return (
        <svg className="desktop-bot-workspace__grip-icon" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <circle cx="6" cy="4" r="1.3" fill="currentColor" />
            <circle cx="10" cy="4" r="1.3" fill="currentColor" />
            <circle cx="6" cy="8" r="1.3" fill="currentColor" />
            <circle cx="10" cy="8" r="1.3" fill="currentColor" />
            <circle cx="6" cy="12" r="1.3" fill="currentColor" />
            <circle cx="10" cy="12" r="1.3" fill="currentColor" />
        </svg>
    );
}

// The mark on the button that puts the list back in name order.
function SortByNameIcon() {
    return (
        <svg className="desktop-bot-workspace__sort-icon" viewBox="0 0 16 16" width="15" height="15" aria-hidden="true" focusable="false">
            <path d="M2 4.5h5.5M2 8.5h3.5" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
            <path d="M11.5 3v9M8.5 9l3 3 3-3" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    );
}

function MoreIcon() {
    return (
        <svg className="desktop-bot-workspace__action-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
            <circle cx="3.2" cy="8" r="1.4" fill="currentColor" />
            <circle cx="8" cy="8" r="1.4" fill="currentColor" />
            <circle cx="12.8" cy="8" r="1.4" fill="currentColor" />
        </svg>
    );
}

type BotRowActionsProps = {
    bot: DesktopBot;
    // 开关状态由父组件统一持有（互斥菜单），回调按 botId/bot 传回以保持 memo 稳定。
    open: boolean;
    onOpenChange: (botId: string, open: boolean) => void;
    labels: { rowActions: string; editInfo: string; styleInfo: string; botNetwork: string; remove: string };
    onEdit: (bot: DesktopBot) => void;
    onStyle: (bot: DesktopBot) => void;
    onNetwork: (bot: DesktopBot) => void;
    onDelete: (botId: string) => void;
};

// 行尾的 ⋯ 按钮：编辑/性格/网络/删除收进 portal 小菜单，按钮占真实排版空间，
// 不再以浮层盖住名字与「主」徽标。定位与关闭套路照抄 AssistantPermissionModeMenu：
// 测触发器 rect、右对齐、上下翻转、外点/Escape 关闭、滚动与缩放重定位。
const BotRowActions = memo(function BotRowActions({ bot, open, onOpenChange, labels, onEdit, onStyle, onNetwork, onDelete }: BotRowActionsProps) {
    const botId = bot.id;
    const [menuPosition, setMenuPosition] = useState<{ left: number; top: number; openUp: boolean; maxHeight: number } | null>(null);
    // 收进 ref 再进 effect，父组件重渲染换回调也不必反复拆挂监听。
    const onOpenChangeRef = useRef(onOpenChange);
    onOpenChangeRef.current = onOpenChange;
    const triggerRef = useRef<HTMLButtonElement | null>(null);
    const menuRef = useRef<HTMLDivElement | null>(null);
    const menuId = useMemo(() => `desktop-bot-row-menu-${botId}`, [botId]);

    const updateMenuPosition = useCallback(() => {
        const trigger = triggerRef.current;
        if (!trigger || typeof window === 'undefined') return;
        const rect = trigger.getBoundingClientRect();
        const menuWidth = 168;
        const viewportPadding = 8;
        const menuGap = 6;
        const spaceAbove = Math.max(0, rect.top - menuGap - viewportPadding);
        const spaceBelow = Math.max(0, window.innerHeight - rect.bottom - menuGap - viewportPadding);
        // 挑更宽裕的一侧展开，列表底部行也不让菜单被视口裁掉。
        const openUp = spaceAbove >= spaceBelow;
        const availableHeight = openUp ? spaceAbove : spaceBelow;
        const left = Math.min(
            Math.max(viewportPadding, rect.right - menuWidth),
            Math.max(viewportPadding, window.innerWidth - menuWidth - viewportPadding),
        );
        setMenuPosition({
            left,
            top: openUp ? rect.top - menuGap : rect.bottom + menuGap,
            openUp,
            maxHeight: Math.min(240, availableHeight),
        });
    }, []);

    const setMenuOpen = useCallback((next: boolean) => {
        if (next) updateMenuPosition();
        onOpenChangeRef.current(botId, next);
    }, [botId, updateMenuPosition]);

    const close = useCallback((focusTrigger: boolean) => {
        onOpenChangeRef.current(botId, false);
        if (focusTrigger) triggerRef.current?.focus();
    }, [botId]);

    useEffect(() => {
        if (!open) return;
        const handlePointerDown = (event: globalThis.PointerEvent) => {
            const target = event.target as Node;
            if (!triggerRef.current?.contains(target) && !menuRef.current?.contains(target)) close(false);
        };
        const handleKeyDown = (event: globalThis.KeyboardEvent) => {
            if (event.key === 'Escape') close(true);
        };
        const handleReposition = () => updateMenuPosition();
        document.addEventListener('pointerdown', handlePointerDown);
        document.addEventListener('keydown', handleKeyDown);
        window.addEventListener('resize', handleReposition);
        window.addEventListener('scroll', handleReposition, true);
        return () => {
            document.removeEventListener('pointerdown', handlePointerDown);
            document.removeEventListener('keydown', handleKeyDown);
            window.removeEventListener('resize', handleReposition);
            window.removeEventListener('scroll', handleReposition, true);
        };
    }, [open, updateMenuPosition, close]);

    // 打开时把焦点交给首项，键盘就直接可用；点击项后关闭并回焦触发器。
    useEffect(() => {
        if (open) menuRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus();
    }, [open]);

    const runAction = (action: () => void) => {
        close(false);
        action();
    };

    const items = [
        { key: 'edit' as const, label: labels.editInfo, danger: false, icon: <RowActionIcon name="rename" />, onClick: () => runAction(() => onEdit(bot)) },
        { key: 'style' as const, label: labels.styleInfo, danger: false, icon: <RowActionIcon name="style" />, onClick: () => runAction(() => onStyle(bot)) },
        { key: 'network' as const, label: labels.botNetwork, danger: false, icon: <RowActionIcon name="network" />, onClick: () => runAction(() => onNetwork(bot)) },
        { key: 'delete' as const, label: labels.remove, danger: true, icon: <RowActionIcon name="remove" />, onClick: () => runAction(() => onDelete(botId)) },
    ];

    return (
        <>
            <button
                type="button"
                ref={triggerRef}
                className={'desktop-bot-workspace__more' + (open ? ' is-open' : '')}
                data-testid={`desktop-bot-more-${botId}`}
                aria-haspopup="menu"
                aria-expanded={open}
                aria-controls={open ? menuId : undefined}
                aria-label={labels.rowActions}
                title={labels.rowActions}
                onClick={() => setMenuOpen(!open)}
                onKeyDown={(event: KeyboardEvent<HTMLButtonElement>) => {
                    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                        event.preventDefault();
                        setMenuOpen(true);
                    }
                }}
            >
                <MoreIcon />
            </button>
            {open && menuPosition && typeof document !== 'undefined' && createPortal(
                <div
                    ref={menuRef}
                    id={menuId}
                    role="menu"
                    aria-label={labels.rowActions}
                    className="desktop-bot-workspace__row-menu"
                    style={{ left: menuPosition.left, top: menuPosition.top, transform: menuPosition.openUp ? 'translateY(-100%)' : undefined, zIndex: Z.panelTop, maxHeight: `${menuPosition.maxHeight}px` }}
                >
                    {items.map((item) => (
                        <Fragment key={item.key}>
                            {item.key === 'delete' ? <span className="desktop-bot-workspace__menu-divider" aria-hidden="true" /> : null}
                            <button
                                type="button"
                                role="menuitem"
                                className={'desktop-bot-workspace__row-menuitem' + (item.danger ? ' is-danger' : '')}
                                data-testid={`desktop-bot-${item.key}-${botId}`}
                                onClick={item.onClick}
                                onKeyDown={(event: KeyboardEvent<HTMLButtonElement>) => {
                                    const menuItems = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') || []);
                                    const indexNow = menuItems.indexOf(event.currentTarget);
                                    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                                        event.preventDefault();
                                        menuItems[(indexNow + (event.key === 'ArrowDown' ? 1 : menuItems.length - 1)) % menuItems.length]?.focus();
                                    } else if (event.key === 'Home') {
                                        event.preventDefault();
                                        menuItems[0]?.focus();
                                    } else if (event.key === 'End') {
                                        event.preventDefault();
                                        menuItems[menuItems.length - 1]?.focus();
                                    }
                                }}
                            >
                                <span className="desktop-bot-workspace__row-menuitem-icon">{item.icon}</span>
                                <span>{item.label}</span>
                            </button>
                        </Fragment>
                    ))}
                </div>,
                document.body,
            )}
        </>
    );
});

function readListWidth(): number {
    try {
        const raw = window.localStorage.getItem(LIST_WIDTH_KEY);
        if (raw == null || raw.trim() === '') return LIST_WIDTH_DEFAULT;
        return clampListWidth(Number(raw));
    } catch {
        return LIST_WIDTH_DEFAULT;
    }
}

// botCallMessage is the Hub's own sentence for a failed call (Wails rejects
// with a plain string, other paths with an Error), e.g. a name already taken.
function botCallMessage(error: unknown): string {
    if (typeof error === 'string') return error.trim();
    if (error instanceof Error) return (error.message || '').trim();
    return '';
}

function deleteBotFailureMessage(error: unknown, busyText: string, unavailable: string): string {
    const raw = botCallMessage(error);
    if (/running (?:run|task)|instance has running|instance_busy|BOT_HAS_RUNNING_TASK/i.test(raw)) {
        return busyText;
    }
    return raw || unavailable;
}

const NO_BOT_MESSAGES: DesktopBotMessage[] = [];

function clearMessageHandoff(item: DesktopBotMessage): DesktopBotMessage {
    return { ...item, userControl: false, attentionReason: '', handoffResolved: true };
}

// A delegate has two layers: text is the short human-facing line, order the
// complete instruction the receiving bot runs. Older notes often copied the
// whole order into text, so the visible line is still reduced to a brief;
// the full order stays in workOrder and behind the feed row's expansion.
function desktopBotCrossVisibleText(kind: string, text: string, order: string): string {
    const body = (order || text || '').trim();
    const visible = (text || body).trim();
    return desktopBotCrossTargetText(kind, botFeedSummary(visible) || visible);
}

// listCollapsed: optional prop to hide the list pane while keeping it mounted
// (display:none) so scroll position and row menus survive expand. Not tied to
// App's navRailCollapsed so toggling the function rail keeps the bot list visible.
export function DesktopBotWorkspace({ lang, userId, listCollapsed = false, statusFooter }: { lang: string; userId: string; listCollapsed?: boolean; statusFooter?: ReactNode }) {
    const text = copy(lang);
    const { showConfirm, showAlert, showPrompt } = useDialog();
    const [bots, setBots] = useState<DesktopBot[]>([]);
    // The order the person arranged by dragging. It is kept on this computer
    // (desktop_bot_order.db), so the hub order stays as the hub has it and a
    // create, a rename or a delete never undoes the arrangement.
    const [botOrder, setBotOrder] = useState<string[]>([]);
    // The order while a row is being dragged. Null when no drag is running.
    const [dragOrder, setDragOrder] = useState<string[] | null>(null);
    const [draggingBotId, setDraggingBotId] = useState('');
    const [desktopNodes, setDesktopNodes] = useState<DesktopNodeConn[]>([]);
    const [defaultSrvNode, setDefaultSrvNode] = useState<{ id: string; name: string } | null>(null);
    const botsRef = useRef(bots);
    botsRef.current = bots;
    const pendingCrossNotes = useRef<Array<Record<string, unknown>>>([]);
    const shownRef = useRef<Set<string>>(new Set());
    const markedRef = useRef<Set<string>>(new Set());
    const watchingRef = useRef<Set<string>>(new Set());
    const watchRunRef = useRef<(botId: string, runId: string, kind: 'wake' | 'delegate') => void>(() => {});
    const landCrossRef = useRef<(notes: Array<Record<string, unknown>>) => void>(() => undefined);
    const loadGen = useRef(0);
    // Local writes that happen while a list request is in flight. The response
    // is still applied; these overlays keep a create, rename, or delete that
    // the in-flight snapshot has not seen yet.
    const pendingBots = useRef<DesktopBot[]>([]);
    const hiddenBotIds = useRef<Set<string>>(new Set());
    const renamedBots = useRef<Map<string, { title: string; description: string }>>(new Map());
    const [selectedId, setSelectedId] = useState('');
    const [collabThreads, setCollabThreads] = useState<BotCollabThread[]>([]);
    const [selectedCollabId, setSelectedCollabId] = useState('');
    const [collabPanelOpen, setCollabPanelOpen] = useState(false);
    const [collabPanelTab, setCollabPanelTab] = useState<'details' | 'computer'>('details');
    const [collabViewersByBot, setCollabViewersByBot] = useState<Record<string, ActiveCollabDesktopViewer[]>>({});
    useEffect(() => {
        setCollabPanelTab('details');
    }, [selectedCollabId]);
    const [expandedCollabGroups, setExpandedCollabGroups] = useState<Record<string, boolean>>({});
    const collabGroups = useMemo(() => groupBotCollabThreads(collabThreads), [collabThreads]);
    const selectedCollab = collabThreads.find(thread => thread.id === selectedCollabId) || null;
    // 全局唯一的行操作菜单 id：开新的必关旧的，与触发方式（鼠标/键盘）无关。
    const [rowMenuId, setRowMenuId] = useState<string | null>(null);
    const userIdRef = useRef(userId);
    userIdRef.current = userId;
    // Non-zero while a confirm dialog or its delete request is in progress.
    // The value is the ticket, so a later account switch can clear the lock
    // without the older request unlocking the new account's delete.
    const removeLock = useRef(0);
    const removeSeq = useRef(0);
    const scheduleDeleteLock = useRef(false);
    const scheduleLoadGen = useRef(0);
    // Edit-bot dialog. Drafts live inside the dialog; the parent holds the
    // bot being edited so the row never mutates into a form.
    const [editBot, setEditBot] = useState<DesktopBot | null>(null);
    const [styleBot, setStyleBot] = useState<DesktopBot | null>(null);
    const [roomsOpen, setRoomsOpen] = useState(false);
    const collab = useBotCollab(true);
    const [editSaving, setEditSaving] = useState(false);
    const [editNotice, setEditNotice] = useState('');
    const [createOpen, setCreateOpen] = useState(false);
    const [createSaving, setCreateSaving] = useState(false);
    const [createNotice, setCreateNotice] = useState('');
    const [createQuota, setCreateQuota] = useState<{ limit: number | null; used: number; cloud: boolean | null } | null>(null);
    const [createServers, setCreateServers] = useState<{ id: string; label: string; noDesktop?: boolean }[]>([]);
    const [createServer, setCreateServer] = useState('');
    // The computers this account owns: the screens a bot can drive.
    const [createComputers, setCreateComputers] = useState<{ id: string; label: string; deviceKind?: string; platform?: string; online?: boolean }[]>([]);
    const createQuotaGen = useRef(0);
    const [looks, setLooks] = useState<Record<string, BotAppearance>>(() => appearancesForUser(userId));
    const lookOf = (bot: { id: string; title: string }): BotAppearance => looks[bot.id] || defaultAppearance(bot.title);
    // Hub is the store for the look. SQLite keeps a copy for an older Hub that
    // does not echo color/shape. The WebView quota is not used for this.
    const migratingLooks = useRef(new Set<string>());
    // A list load and the SQLite hydrate both ask to copy the same look. The
    // second ask lands while the first request is still out. It is remembered
    // here and run once that request finishes without Hub keeping the look.
    const migrationAgain = useRef(new Set<string>());
    const hubLookItems = useRef<{ id: string; color?: string; shape?: string }[]>([]);
    // Bots created or edited before any Hub list row exists for them. The list
    // snapshot cannot name them, so a failed copy or a newer color would
    // otherwise have nowhere to be sent again. A later list row replaces this.
    const localOnlyBots = useRef(new Set<string>());
    // Revision of each look when the Hub list now in hubLookItems was requested.
    const hubLookRev = useRef<Record<string, number>>({});
    const migrationItems = () => {
        const items = hubLookItems.current;
        const seen = new Set(items.map(item => item.id));
        const extra: { id: string }[] = [];
        for (const id of localOnlyBots.current) {
            if (!seen.has(id)) extra.push({ id });
        }
        return extra.length ? [...items, ...extra] : items;
    };
    const queueLookMigration = () => {
        const items = migrationItems();
        const sendLook = (id: string, look: BotAppearance, allowRetry: boolean) => {
            const ownerId = userId;
            const sent = look;
            migratingLooks.current.add(id);
            migrationAgain.current.delete(id);
            // Hub kept this look. A 200 that omits it, or a rejected call, did not.
            let accepted = false;
            const finish = () => {
                if (userIdRef.current !== ownerId) return;
                migratingLooks.current.delete(id);
                // The local look moved while this request was out. Hub may have
                // stored the old one, so the current look is sent once.
                // A copy Hub did not accept is sent once more, then it stops.
                // The retry itself must not arm another, or a Hub with no
                // appearance route would be called without end.
                const current = appearancesForUser(ownerId)[id];
                const same = !!current && current.color === sent.color && current.shape === sent.shape;
                if (current && !same) migrationAgain.current.add(id);
                else if (!accepted && allowRetry && same) migrationAgain.current.add(id);
                if (!migrationAgain.current.has(id)) return;
                migrationAgain.current.delete(id);
                const again = looksToMigrate(ownerId, migrationItems()).find(item => item.id === id);
                if (again) sendLook(again.id, again.look, false);
            };
            // This runs inside the list load. A synchronous bridge failure must
            // not reject that load and wipe the bots that Hub just returned.
            try {
                const pending = SetDesktopBotAppearance(id, sent.color, sent.shape);
                void Promise.resolve(pending).then(updated => {
                    const current = appearancesForUser(ownerId)[id];
                    const stillSent = !!current && current.color === sent.color && current.shape === sent.shape;
                    // The response belongs to the look we sent. A newer edit or
                    // a delete that landed while it was out stays as it is.
                    // A 200 that omits the look did not store it, so it stays
                    // unmarked and the waiting pass can send it again.
                    if (stillSent) {
                        const echoed = hubAppearance(updated as { color?: string; shape?: string } | null | undefined);
                        if (echoed) {
                            accepted = true;
                            // Hub may normalize the color. That saved echo is the
                            // look Hub just accepted, so it must not clear the
                            // copied mark or race the insert below.
                            if (echoed.color !== sent.color || echoed.shape !== sent.shape) {
                                saveBotAppearance(ownerId, id, echoed, { keepMark: true });
                            }
                            markLookMigrated(ownerId, id);
                            if (userIdRef.current === ownerId) setLooks(prev => ({ ...prev, [id]: echoed }));
                        }
                    }
                    finish();
                }).catch(() => finish());
            } catch {
                finish();
            }
        };
        for (const { id, look } of looksToMigrate(userId, items)) {
            if (migratingLooks.current.has(id)) {
                migrationAgain.current.add(id);
                continue;
            }
            sendLook(id, look, true);
        }
    };
    const rememberLook = (botId: string, look: BotAppearance, fromHub: boolean) => {
        setLooks(prev => ({ ...prev, [botId]: look }));
        saveBotAppearance(userId, botId, look);
        // Hub's create or rename response already carried this color, so the
        // copy is done. A list row that does not exist yet must not be sent
        // as if Hub had no color.
        if (fromHub) markLookMigrated(userId, botId);
        if (!hubLookItems.current.some(item => item.id === botId)) localOnlyBots.current.add(botId);
        // The copied mark was for the previous look. An older Hub that still
        // has no color on this bot gets the new one now, without waiting for
        // the next visit. A list row that already has a Hub color is not sent.
        queueLookMigration();
    };
    const applyHubLooks = (items: { id: string; color?: string; shape?: string }[], revAtList: Record<string, number>) => {
        hubLookItems.current = items;
        for (const item of items) localOnlyBots.current.delete(item.id);
        hubLookRev.current = revAtList;
        const since = { userId, revision: revAtList };
        storeHubLooks(userId, items, since);
        setLooks(prev => mergeLooks(prev, items, since));
        queueLookMigration();
    };
    useEffect(() => {
        migratingLooks.current = new Set();
        migrationAgain.current = new Set();
        hubLookItems.current = [];
        localOnlyBots.current = new Set();
        hubLookRev.current = {};
        let cancelled = false;
        setLooks(appearancesForUser(userId));
        void hydrateBotLooks(userId).then(next => {
            if (cancelled) return;
            // next already keeps a look saved during this load and omits one
            // cleared during it. The Hub list is the snapshot from when it
            // was requested, so a look saved after that stays. Spreading the
            // previous React map would put a cleared badge back.
            const since = { userId, revision: hubLookRev.current };
            storeHubLooks(userId, hubLookItems.current, since);
            setLooks(mergeLooks(next, hubLookItems.current, since));
            queueLookMigration();
        });
        return () => { cancelled = true; };
    }, [userId]);
    // Model dialog. The choice is per account, not per bot, which is why it is
    // opened from the list header rather than from a row.
    const [llmOpen, setLlmOpen] = useState(false);
    const [creditReadout, setCreditReadout] = useState<DesktopCreditReadout | null>(null);
    const [creditRoute, setCreditRoute] = useState<'default' | 'custom'>('default');
    const [customModelDetailText, setCustomModelDetailText] = useState('');
    const [creditEpoch, setCreditEpoch] = useState(0);
    const creditLoadRef = useRef(0);
    const creditUserRef = useRef(userId);
    const creditSpentRef = useRef<Set<string>>(new Set());
    const [llmProviders, setLlmProviders] = useState<BotLLMProviderOption[]>([]);
    const [llmMode, setLlmMode] = useState<'default' | 'custom'>('default');
    const [llmLocalDesktop, setLlmLocalDesktop] = useState(false);
    const [llmLocalRoles, setLlmLocalRoles] = useState<BotLLMRolesSetting | null>(null);
    const [llmName, setLlmName] = useState('');
    const [llmModel, setLlmModel] = useState('');
    const [llmRoles, setLlmRoles] = useState<BotLLMRolesSetting | null>(null);
    const [llmNeedsRoleSave, setLlmNeedsRoleSave] = useState(false);
    const [llmSaving, setLlmSaving] = useState(false);
    const [llmNotice, setLlmNotice] = useState('');
    // Settings dialog: the Model tab is the model dialog above, the Network tab
    // the desktop proxy mode. Each tab loads and saves on its own.
    const [netOpen, setNetOpen] = useState(false);
    const [localOpen, setLocalOpen] = useState(false);
    const [toolsOpen, setToolsOpen] = useState(false);
    // The capability dialog's 安装 buttons leave for the skills/MCP management
    // pages; the next mount back on this tab reopens it (可返回).
    useEffect(() => {
        if (consumeBotCapabilityReturn()) setToolsOpen(true);
    }, []);
    const [voiceOpen, setVoiceOpen] = useState(false);
    const [motionOpen, setMotionOpen] = useState(false);
    const [notifyOpen, setNotifyOpen] = useState(false);
    const [experienceOpen, setExperienceOpen] = useState(false);
    const [permissionOpen, setPermissionOpen] = useState(false);
    const [imOpen, setImOpen] = useState(false);
    const [friendsOpen, setFriendsOpen] = useState(false);
    const [searchOpen, setSearchOpen] = useState(false);
    const [knowledgeOpen, setKnowledgeOpen] = useState(false);
    const [desktopOpen, setDesktopOpen] = useState(false);
    const [netState, setNetState] = useState<DesktopProxyModeState | null>(null);
    const [netSaving, setNetSaving] = useState(false);
    const [netNotice, setNetNotice] = useState('');
    const [netNoticeTone, setNetNoticeTone] = useState<'success' | 'error'>('error');
    // This MBot's own route. It opens from the bot's row menu as its own
    // dialog (variant "bot"); the settings dialog's network tab is
    // account-wide only and never shows it.
    const [netScope, setNetScope] = useState<'account' | 'bot'>('account');
    const [netBotId, setNetBotId] = useState('');
    const [netBotName, setNetBotName] = useState('');
    const [netBotState, setNetBotState] = useState<BotNetworkState | null>(null);
    const [netBotSaving, setNetBotSaving] = useState(false);
    const [netBotNotice, setNetBotNotice] = useState('');
    const [netBotNoticeTone, setNetBotNoticeTone] = useState<'success' | 'error'>('error');
    // Computer tab: restart / reset the cloud computer shared with every bot.
    const [pcOpen, setPcOpen] = useState(false);
    const [pcState, setPcState] = useState<DesktopComputerState | null>(null);
    const [pcWorking, setPcWorking] = useState<DesktopComputerAction | null>(null);
    const [pcBusy, setPcBusy] = useState<DesktopComputerAction | null>(null);
    const [pcNotice, setPcNotice] = useState('');
    const [pcNoticeTone, setPcNoticeTone] = useState<'success' | 'error'>('error');
    const [messagesByBot, setMessagesByBot] = useState<Record<string, DesktopBotMessage[]>>({});
    const messagesByBotRef = useRef<Record<string, DesktopBotMessage[]>>({});
    const updateMessagesByBot = (update: Record<string, DesktopBotMessage[]> | ((prev: Record<string, DesktopBotMessage[]>) => Record<string, DesktopBotMessage[]>)) => {
        setMessagesByBot(prev => {
            const next = typeof update === 'function' ? update(prev) : update;
            messagesByBotRef.current = next;
            return next;
        });
    };
    // The live mirror wins over durable storage. Storage can lag or fail under
    // WebView quota pressure, but it must never erase a bubble this client just
    // put on screen. When this client has not loaded a bot yet, storage is the fallback.
    const transcriptForBot = (owner: string, botId: string) => messagesByBotRef.current[botId] ?? messagesForBot(owner, botId);
    // Each bot keeps its own unsent draft in a ref so live typing inside
    // DesktopBotComposer does not re-render this 12K-line workspace on every
    // keystroke. Only programmatic clears/resets bump commandDraftEpoch.
    const commandByBotRef = useRef<Record<string, string>>({});
    const [commandDraftEpoch, setCommandDraftEpoch] = useState(0);
    const writeCommandSilent = useCallback((botId: string, next: string) => {
        if (!botId) return;
        const current = commandByBotRef.current;
        if ((current[botId] || '') === next) return;
        const copy = { ...current };
        if (next) copy[botId] = next;
        else delete copy[botId];
        commandByBotRef.current = copy;
    }, []);
    const writeCommand = (botId: string, next: string) => {
        if (!botId) return;
        const prevVal = commandByBotRef.current[botId] || '';
        writeCommandSilent(botId, next);
        if (prevVal !== next) setCommandDraftEpoch(epoch => epoch + 1);
    };
    const [listNotice, setListNotice] = useState('');
    const [askingByBot, setAskingByBot] = useState<Record<string, string>>({});
    // understandingByBot: the first reply is still being written past its
    // budget. The status row says so; no stock chat line stands in for it.
    const [understandingByBot, setUnderstandingByBot] = useState<Record<string, number>>({});
    const [, setTurnEpoch] = useState(0);
    const markUnderstanding = (botId: string, on: boolean) => setUnderstandingByBot(prev => {
        const count = Math.max(0, (prev[botId] || 0) + (on ? 1 : -1));
        if ((prev[botId] || 0) === count) return prev;
        const next = { ...prev };
        if (count > 0) next[botId] = count;
        else delete next[botId];
        return next;
    });
    const [activityByBot, setActivityByBot] = useState<Record<string, { text: string; runId: string; at?: number; closed?: Record<string, true> }>>({});
    // Live run status from MaClawSrv (run id, step, latest progress,
    // background job, next watcher check). Shown in the status row, never
    // as a chat message (Daniel 11-11 21:10).
    const [statusByBot, setStatusByBot] = useState<Record<string, { text: string; runId: string; closed?: Record<string, true> }>>({});
    const [processByBot, setProcessByBot] = useState<Record<string, Record<string, BotProcessBucket>>>({});
    // A thread the person is following up in, or {main:true} for a clearly
    // new message. Empty means the last recent thread (or main) decides.
    const [continueForceByBot, setContinueForceByBot] = useState<Record<string, { session?: string; main?: boolean }>>({});
    const continueForceByBotRef = useRef(continueForceByBot);
    continueForceByBotRef.current = continueForceByBot;
    const [listFailed, setListFailed] = useState(false);
    // The picture follows the panel, not the desktop address. 'auto' is a screen
    // handoff, 'user' is the identity chip / 人类接管, 'off' is 收起. Unset stays closed.
    const [desktopPanels, setDesktopPanels] = useState<Record<string, Exclude<DesktopPanelState, undefined>>>( {});
    // Last section this bot left open. Unset opens on 电脑. 详情, 定时任务, 任务 and 产出物 are restored.
    const [sectionByBot, setSectionByBot] = useState<Record<string, PanelSection>>({});
    const [schedulesByBot, setSchedulesByBot] = useState<Record<string, DesktopBotScheduleInfo[]>>({});
    const [scheduleNotice, setScheduleNotice] = useState('');
    const [scheduleBusy, setScheduleBusy] = useState<Record<string, boolean>>({});
    const [artifactNotice, setArtifactNotice] = useState('');
    const [artifactNoticeError, setArtifactNoticeError] = useState(false);
    const [pathSizes, setPathSizes] = useState<Record<string, number>>({});
    const [activeRunsByBot, setActiveRunsByBot] = useState<Record<string, DesktopBotActiveRunRow[]>>({});
    const [sshStateByBot, setSSHStateByBot] = useState<Record<string, DesktopBotSSHStateRow>>({});
    const [sshNotice, setSSHNotice] = useState<{ text: string; error: boolean } | null>(null);
    // true: the last ListDesktopBotActiveRuns succeeded. false: it failed.
    // Absent: this page has not heard from Hub yet, so the clock still applies.
    const [hubReachableByBot, setHubReachableByBot] = useState<Record<string, boolean>>({});
    const [taskNotice, setTaskNotice] = useState<{ text: string; error: boolean; fromAction?: boolean } | null>(null);
    const [taskBusy, setTaskBusy] = useState<Record<string, boolean>>({});
    // Multi-choice picks keyed by (commitment_id + question + options) so a
    // newer question on the same duty never inherits selections from an older one.
    const [taskMultiPicks, setTaskMultiPicks] = useState<Record<string, string[]>>({});
    // Inline free-text reply drafts & open state per commitment_id, kept in
    // component state so the 5s task poll never wipes out what the person typed.
    const [taskReplyDrafts, setTaskReplyDrafts] = useState<Record<string, string>>({});
    const [taskFreeReplyOpen, setTaskFreeReplyOpen] = useState<Record<string, boolean>>({});
    const taskLoadGen = useRef(0);
    // Shared per-bot monotonic generation across BOTH active-runs pollers and
    // optimistic task mutations (answer/stop) so an older in-flight poll can
    // never overwrite an optimistic transition back to "waiting".
    const activeRunsGenRef = useRef<Record<string, number>>({});
    const bumpActiveRunsGen = (botId: string) => {
        const next = (activeRunsGenRef.current[botId] || 0) + 1;
        activeRunsGenRef.current[botId] = next;
        return next;
    };
    const sshLoadGen = useRef(0);
    const stopInFlightRef = useRef<Set<string>>(new Set());
    const taskReload = useRef<() => void>(() => {});
    const sshReload = useRef<() => void>(() => {});
    const [personaByBot, setPersonaByBot] = useState<Record<string, string>>({});
    // Read-through cache over the persisted onboarding phase: localStorage is
    // the source of truth, this only makes skip/answer re-render the welcome.
    const [onboardingByBot, setOnboardingByBot] = useState<Record<string, DesktopBotOnboardingPhase>>({});
    // The onboarding card is local chrome, not a server ask. Defined early so
    // the render's single welcomePhase read below can use it.
    const onboardingPhaseOf = (botId: string): DesktopBotOnboardingPhase =>
        onboardingByBot[botId] ?? desktopBotOnboardingPhase(userId, botId);
    const [liveDesktop, setLiveDesktop] = useState<Record<string, LiveDesktop | undefined>>({});
    const [screenByBot, setScreenByBot] = useState<Record<string, BotScreen>>({});
    // The address of the device behind a phone or tablet bot, taken from
    // that bot's own watch. It is kept apart from screenByBot on purpose:
    // screenByBot is the shared-screen book, and the screen route, a
    // handoff notice or a mode flip can put the owner's desktop there. A
    // tablet lane that read that address streamed a different screen and,
    // because a live stream stops the frame poll, also stopped the poll
    // that carries the device (2026-12-06).
    const [androidDeviceByBot, setAndroidDeviceByBot] = useState<Record<string, string>>({});
    // The device is asleep or its screen stopped: its address goes with it.
    const forgetAndroidDevice = (botId: string) => setAndroidDeviceByBot(prev => {
        if (!(botId in prev)) return prev;
        const next = { ...prev };
        delete next[botId];
        return next;
    });
    const [screenPick, setScreenPick] = useState('mine');
    const [screenPickTouched, setScreenPickTouched] = useState(false);
    const [handoffNotice, setHandoffNotice] = useState<{ botId: string; reason: string; url: string } | null>(null);
    const dismissedAskNoticeKeysRef = useRef<Set<string>>(new Set());
    const chimePlayedKeysRef = useRef<Set<string>>(new Set());
    const [askNoticeDismissTick, setAskNoticeDismissTick] = useState(0);
    const [modeSaving, setModeSaving] = useState(false);
    // Which bot a hand-back is in flight for; the label follows that bot only.
    const [handingBack, setHandingBack] = useState('');
    const [handBackError, setHandBackError] = useState('');
    const [modeError, setModeError] = useState('');
    const [takeoverByBot, setTakeoverByBot] = useState<Record<string, boolean>>({});
    // H.264 player by default; noVNC stays one click away as the fallback.
    const [desktopViewer, setDesktopViewer] = useState<DesktopViewer>(() => loadDesktopViewer());
    // The URL the h264 player fell back on. A fresh gated URL (reminted
    // token, a different bot's screen) is a new transport and earns h264
    // another attempt — one dead socket must not pin the session to VNC.
    // A manual toggle clears the marker, so an explicit VNC choice holds.
    // null = not latched (an empty-string latch is still a latch: the
    // player's unmount race can fire onUnsupported after the URL cleared).
    const [vncFallbackURL, setVncFallbackURL] = useState<string | null>(null);
    const switchDesktopViewer = () => {
        const next: DesktopViewer = desktopViewer === 'h264' ? 'vnc' : 'h264';
        setVncFallbackURL(null);
        saveDesktopViewer(next);
        setDesktopViewer(next);
    };
    // A handoff the person accepted from the chat. The bot asked them to take
    // the computer, so a still-open run must not take the keyboard back.
    const [takeoverHoldByBot, setTakeoverHoldByBot] = useState<Record<string, boolean>>({});
    // Hub refused this machine the keyboard because another end of the same
    // account already holds that screen.
    const [controlBlockedByBot, setControlBlockedByBot] = useState<Record<string, boolean>>({});
    const [controlGrantedByBot, setControlGrantedByBot] = useState<Record<string, boolean>>({});
    const controlHeldRef = useRef<Record<string, boolean>>({});
    const controlBotRef = useRef('');
    const controlEpochRef = useRef(0);
    const controlWantBotRef = useRef('');
    // Bot id of the claim Hub recorded. A release must use this id: releasing
    // the other shared bot is ignored, and the screen stays locked until the
    // claim expires.
    const controlLeaseBotRef = useRef('');
    // A login or captcha the person gave back. It lives as long as the
    // continuation that return started (desktopHandoff.ts); a second click
    // inside it must not start another task.
    const [handoffEpoch, setHandoffEpoch] = useState(0);
    const handoffClosedRef = useRef<Record<string, ReturnedHandoff>>({});
    const controlClaimedAtRef = useRef<Record<string, number>>({});
    const screenByBotRef = useRef(screenByBot);
    const screensForMode = withSavedScreenMode(bots, screenByBot);
    screenByBotRef.current = screensForMode;
    // A schedule uses that bot's own desktop and has no chat bubble. A positive
    // count means that bot's occurrence is still inside relay.
    const [desktopBusyByBot, setDesktopBusyByBot] = useState<Record<string, number>>({});
    // Chat turns still on the keyboard. A stale bubble is not enough to know
    // the run ended, and a run that asked the person is absent here.
    // How many of each bot's runs are on the keyboard (a set kept by the Go
    // side; one bot may run several jobs at once). 0 / absent: not driving.
    const [desktopRunByBot, setDesktopRunByBot] = useState<Record<string, number>>({});
    // The send closure can be older than the latest busy event. The ref is the
    // gate; the state is what the page paints.
    const desktopRunByBotRef = useRef<Record<string, number>>({});
    const drainDeskRef = useRef<(botId: string, fromList?: boolean) => void>(() => undefined);
    const drainAllDeskRef = useRef<() => void>(() => undefined);
    const drivingSinceRef = useRef<Record<string, number>>({});
    const noteQueuedRef = useRef<(botId: string) => void>(() => undefined);
    const langRef = useRef(lang);
    langRef.current = lang;
    setDesktopBotResultLang(lang);
    const recoverOrphansRef = useRef<(botId: string) => Promise<void>>(async () => undefined);
    // Opening a bot after a restart clears bubbles that never left the app.
    useEffect(() => {
        if (selectedId) void recoverOrphansRef.current(selectedId);
    }, [userId, selectedId]);
    // Files waiting to go with the next message, per bot. Each uploads to the
    // bot's ~/素材/<bot>/ folder as soon as it is attached.
    const [materialsByBot, setMaterialsByBot] = useState<Record<string, MaterialItem[]>>({});
    const [materialPreviewByBot, setMaterialPreviewByBot] = useState<Record<string, Record<string, string>>>({});
    const materialObjectUrlsRef = useRef<Set<string>>(new Set());
    const revokeMaterialObjectUrl = useCallback((url: string | undefined) => {
        if (!url || !materialObjectUrlsRef.current.has(url)) return;
        materialObjectUrlsRef.current.delete(url);
        if (typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
            URL.revokeObjectURL(url);
        }
    }, []);
    useEffect(() => {
        setMaterialPreviewByBot({});
    }, [userId]);
    useEffect(() => () => {
        if (typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
            for (const url of materialObjectUrlsRef.current) URL.revokeObjectURL(url);
        }
        materialObjectUrlsRef.current.clear();
    }, []);
    const loadRemoteMaterialPreview = useCallback(async (botId: string, filePath: string): Promise<string> => {
        const saved = await FetchDesktopBotContainerFile(botId, filePath);
        if (!saved) return '';
        const shot = await ReadDesktopBotShot(saved) as { mime?: string; MIME?: string; data?: string; Data?: string } | undefined;
        const mime = String(shot?.mime || shot?.MIME || '').trim().toLowerCase();
        const data = String(shot?.data || shot?.Data || '').replace(/\s+/g, '');
        if (!mime.startsWith('image/') || !data) return '';
        return `data:${mime};base64,${data}`;
    }, []);
    // The team's material upload limit. The Hub stores it; a Hub that predates
    // the setting (or a failed read) keeps the 200 MB fallback the Hub itself
    // enforces. Mirrored in a ref so the attach callback reads the latest value.
    const [materialMaxBytes, setMaterialMaxBytes] = useState(MATERIAL_MAX_BYTES);
    const materialMaxBytesRef = useRef(MATERIAL_MAX_BYTES);
    materialMaxBytesRef.current = materialMaxBytes;
    // Only a Hub that answered the limit can accept a confirmed oversize
    // send; with the fallback the old Hub would refuse it after the upload.
    const materialLimitKnownRef = useRef(false);
    useEffect(() => {
        let live = true;
        // A different account starts from the fallback again: its Hub has its
        // own limit, and the previous account's value must not leak into it.
        materialLimitKnownRef.current = false;
        materialMaxBytesRef.current = MATERIAL_MAX_BYTES;
        setMaterialMaxBytes(MATERIAL_MAX_BYTES);
        GetBotUploadLimit()
            .then(mb => {
                if (!live) return;
                materialLimitKnownRef.current = true;
                setMaterialMaxBytes(materialLimitBytes(mb));
            })
            .catch(() => { /* older hub: keep the 200 MB fallback */ });
        return () => { live = false; };
    }, [userId]);
    // A removed chip stops its upload. The id is recorded before the chip
    // leaves the list, so a late reply cannot put the chip back.
    const materialStop = useRef<Set<string>>(new Set());
    const patchMaterial = useCallback((botId: string, id: string, patch: Partial<MaterialItem> | null) => {
        setMaterialsByBot(current => {
            const list = current[botId] || [];
            const next = patch === null ? list.filter(item => item.id !== id) : list.map(item => item.id === id ? { ...item, ...patch } : item);
            return { ...current, [botId]: next };
        });
    }, []);
    const addMaterialError = useCallback((botId: string, file: File, error: string) => {
        const item: MaterialItem = { id: materialUploadId(), name: file.name || 'file', size: file.size, sent: 0, status: 'error', error };
        setMaterialsByBot(current => ({ ...current, [botId]: [...(current[botId] || []), item] }));
    }, []);
    const beginMaterialUploads = useCallback((botId: string, files: File[], allowOversize: boolean) => {
        const maxBytes = allowOversize ? MATERIAL_HARD_MAX_BYTES : materialMaxBytesRef.current;
        for (const file of files) {
            const id = materialUploadId();
            let previewUrl: string | undefined;
            if (isMaterialImage(file.name || '', file.type) && typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function') {
                try {
                    previewUrl = URL.createObjectURL(file);
                    materialObjectUrlsRef.current.add(previewUrl);
                } catch {
                    previewUrl = undefined;
                }
            }
            const item: MaterialItem = { id, name: file.name || 'file', size: file.size, sent: 0, status: 'uploading', previewUrl };
            setMaterialsByBot(current => ({ ...current, [botId]: [...(current[botId] || []), item] }));
            void uploadMaterial(
                file,
                botId,
                async (bot, uploadId, name, offset, total, data, oversize) => await UploadDesktopBotMaterialChunk(bot, uploadId, name, offset, total, data, !!oversize),
                sent => patchMaterial(botId, id, { sent }),
                id,
                undefined,
                () => !materialStop.current.has(id),
                maxBytes,
                allowOversize,
            )
                .then(path => {
                    if (materialStop.current.has(id)) return;
                    patchMaterial(botId, id, { status: 'done', path, sent: file.size });
                })
                .catch(error => {
                    if (materialStop.current.has(id)) return;
                    const message = String((error as Error)?.message || error);
                    if (message === 'cancelled') return;
                    patchMaterial(botId, id, { status: 'error', error: message });
                });
        }
    }, [patchMaterial]);
    const attachMaterials = useCallback((botId: string, files: File[]) => {
        if (desktopModeOf(botsRef.current.find(item => item.id === botId)?.desktopMode) === 'none') return;
        const limit = materialMaxBytesRef.current;
        const accepted: File[] = [];
        const oversize: File[] = [];
        for (const file of files) {
            if (file.size <= 0) {
                addMaterialError(botId, file, 'empty');
                continue;
            }
            if (file.size > MATERIAL_HARD_MAX_BYTES) {
                // Past the transport ceiling: confirmation cannot help, so
                // the chip names that absolute number.
                addMaterialError(botId, file, 'too_large_max');
                continue;
            }
            if (file.size > limit) {
                if (materialLimitKnownRef.current) oversize.push(file);
                else addMaterialError(botId, file, 'too_large'); // old hub really refuses it
                continue;
            }
            accepted.push(file);
        }
        if (accepted.length > 0) beginMaterialUploads(botId, accepted, false);
        if (oversize.length === 0) return;
        const t = copy(langRef.current);
        const limitLabel = formatMaterialSize(limit);
        // Keep the dialog readable when a multi-select drops many files; the
        // count still names the whole batch.
        const shown = oversize.slice(0, 5);
        const hidden = oversize.length - shown.length;
        const list = shown.map(file => `${file.name || 'file'} (${formatMaterialSize(file.size)})`).join('\n')
            + (hidden > 0 ? `\n${t.materialOversizeMore(hidden)}` : '');
        void showConfirm(t.materialOversizeAsk(limitLabel, list), t.materialOversizeTitle, {
            confirmText: t.materialOversizeSend,
            cancelText: t.materialOversizeCancel,
        }).then(ok => { if (ok) beginMaterialUploads(botId, oversize, true); });
    }, [addMaterialError, beginMaterialUploads, showConfirm]);
    // Seq is the process-wide hold generation. A snapshot older than the last
    // applied event must not put a finished schedule back on the keyboard.
    const busySeqRef = useRef(0);
    const busyFloorRef = useRef(0);
    const runEpochRef = useRef(0);
    // Picture-only fullscreen. It does not take the keyboard. Takeover stays
    // the control that does.
    const [screenExpandedByBot, setScreenExpandedByBot] = useState<Record<string, boolean>>({});
    const [secretPrompt, setSecretPrompt] = useState<SecretPrompt | null>(null);
    const [secretDraft, setSecretDraft] = useState('');
    const [shotPreview, setShotPreview] = useState<{ userId: string; botId: string; src: string } | null>(null);
    const shotTriggerRef = useRef<HTMLButtonElement | null>(null);
    // Drop a picture that belongs to another account or bot during this render.
    // An effect would paint the previous screenshot over the new chat for a frame.
    if (shotPreview && (shotPreview.userId !== userId || shotPreview.botId !== selectedId)) {
        setShotPreview(null);
        shotTriggerRef.current = null;
    }
    const openShot = useCallback((src: string, trigger: HTMLButtonElement) => {
        shotTriggerRef.current = trigger;
        setShotPreview({ userId, botId: selectedId, src });
    }, [userId, selectedId]);
    const closeShot = useCallback(() => {
        const trigger = shotTriggerRef.current;
        shotTriggerRef.current = null;
        setShotPreview(null);
        if (trigger?.isConnected) trigger.focus({ preventScroll: true });
    }, []);
    const visibleShot = shotPreview && shotPreview.userId === userId && shotPreview.botId === selectedId ? shotPreview.src : '';
    const [retryByBot, setRetryByBot] = useState<Record<string, boolean>>({});
    const [asleepByBot, setAsleepByBot] = useState<Record<string, boolean>>({});
    const [desktopStateByBot, setDesktopStateByBot] = useState<Record<string, string>>({});
    // The person's 唤醒 click: in flight, or failed with the reason. A click
    // during a wake shows the wake, it is not silently dropped; a failure or
    // timeout is said instead of an endless spinner (papers 2026-11-11: Bot 3
    // could not get a display and every click just went back to sleep).
    const [wakeByBot, setWakeByBot] = useState<Record<string, { state: 'waking' | 'installing' | 'failed'; reason?: string }>>({});
    const wakingRef = useRef<Record<string, boolean>>({});
    const [preferredListWidth, setPreferredListWidth] = useState(readListWidth);
    const [listContainerWidth, setListContainerWidth] = useState(0);
    const [listResizing, setListResizing] = useState(false);
    const pendingRef = useRef<Map<string, PendingSend>>(new Map());
    // Ids that name one accepted command, shared by the intake event and the
    // local first-reply timer. Keyed per bot so concurrent starts stay apart.
    const ackCommandsRef = useRef(new Map<string, Set<string>>());
    const panelsRef = useRef(desktopPanels);
    panelsRef.current = desktopPanels;
    const liveRef = useRef(liveDesktop);
    liveRef.current = liveDesktop;
    // Same handoff stays latched until a poll reports the keyboard back and an
    // empty attention reason. A later true is the next handoff.
    const latchRef = useRef<Record<string, boolean>>({});
    const latchRequestRef = useRef<Record<string, string>>({});
    const secretHandled = useRef<Set<string>>(new Set());
    const pendingFitFocus = useRef<'expand' | 'restore' | null>(null);
    const expandBtnRef = useRef<HTMLButtonElement>(null);
    const restoreBtnRef = useRef<HTMLButtonElement>(null);
    const handoffRef = useRef<HTMLIFrameElement>(null);
    // pictureSeq bumps on 唤醒. A poll records the value it started with and
    // must not apply a result if a wake has moved on. wakeArm is the
    // generation whose display is still starting. watchKick re-reads one bot
    // without unmounting the player.
    const pictureSeq = useRef<Record<string, number>>({});
    const wakeArm = useRef<Record<string, number | undefined>>({});
    const openedScan = useRef('');
    const watchKickRef = useRef<Record<string, () => void>>({});
    const frameBotRef = useRef('');
    const stageRef = useRef<HTMLDivElement>(null);
    const workspaceRef = useRef<HTMLElement>(null);
    const preferredListWidthRef = useRef(preferredListWidth);
    const listDragRef = useRef<{ x: number; width: number; container: number; panelBeside: boolean; scale: number; moved: boolean; origin: number } | null>(null);
    const [identityPos, setIdentityPos] = useState<IdentityPos | null>(readIdentityPos);
    const [identityDragging, setIdentityDragging] = useState(false);
    const identityPosRef = useRef(identityPos);
    const chatRef = useRef<HTMLElement>(null);
    const logRef = useRef<HTMLDivElement>(null);
    const logBodyRef = useRef<HTMLDivElement>(null);
    // True while the reader is on the latest line. Moving up, away from that
    // line, clears it. A click in the log does not.
    const followLogRef = useRef(true);
    const pinningLogRef = useRef(false);
    const logScrollTopRef = useRef(0);
    const logResizeFrameRef = useRef(0);
    const logObserverRef = useRef<ResizeObserver | null>(null);
    const openBotForScrollRef = useRef<string | null>(null);
    const pinLogRef = useRef(() => {});
    const applyFollowRef = useRef<(follow: boolean) => void>(() => {});
    const identityRef = useRef<HTMLElement>(null);
    const identitySuppressClick = useRef(false);
    const identityDragRef = useRef<{ pointerId: number; startX: number; startY: number; originLeft: number; originTop: number; moved: boolean; scale: number } | null>(null);
    const secretOpenRef = useRef(false);
    // Scope to the currently selected bot so a pending secret card on another
    // bot never silently blocks sending messages to this bot.
    secretOpenRef.current = secretPrompt !== null && secretPrompt.botId === selectedId;
    const watchMisses = useRef<Record<string, number>>({});
    const watchEpochByBot = useRef<Record<string, number>>({});
    // The stage watches one bot at a time. A newer open replaces this before
    // the previous bot's release runs, so two open bots keep the shared desktop.
    const stageEpoch = useRef(0);
    const artifactOpening = useRef('');
    const artifactNoticeGen = useRef(0);
    // window.setTimeout returns a number; keep the browser handle type so
    // clearTimeout (also window.*) and the identity check stay consistent.
    const artifactNoticeTimer = useRef<number | undefined>(undefined);
    // Sizes already asked for, including files that were missing. Kept off
    // state so a dash does not render the panel again.
    const knownPathSizes = useRef<Record<string, number>>({});
    const selected = selectedCollab ? null : (bots.find(bot => bot.id === selectedId) || null);
    useEffect(() => {
        let live = true;
        let inFlight = false;
        setCollabThreads([]);
        setSelectedCollabId('');
        setExpandedCollabGroups({});
        const loadCollab = async () => {
            if (inFlight) return;
            inFlight = true;
            try {
                const list = await defaultBotCollabChatApi.threads();
                if (!live) return;
                setCollabThreads(list);
                setSelectedCollabId(current => (current && !list.some(item => item.id === current) ? '' : current));
            } catch {
                // Keep the last list on transient errors so the sidebar never flickers.
            } finally {
                inFlight = false;
            }
        };
        void loadCollab();
        const stop = startVisibleInterval(() => { void loadCollab(); }, 15000);
        return () => {
            live = false;
            stop();
        };
    }, [userId]);
    const messages = (selected && messagesByBot[selected.id]) || NO_BOT_MESSAGES;
    // Read once per render, and only while it can show: the greeting and its
    // card live entirely in the empty-transcript state.
    const welcomePhase = selected && messages.length === 0 ? onboardingPhaseOf(selected.id) : '';
    // 群聊按钮现在住在应用顶栏（MainTopHeader）。顶栏读不到这里的选中态，
    // 把可见性与打开回调登记进 desktopBotHeaderBridge：与旧悬浮标题条一致，
    // 只在选中了 Bot 且 hub 侧开了群聊时出现；卸载撤销登记。依赖收窄到可用
    // 性布尔值 —— selected 的对象身份随 bots 刷新变化，不应反复登记。
    const roomsAvailable = !!selected && collab.features.rooms;
    useEffect(() => {
        noteDesktopBotRooms({ visible: roomsAvailable, open: () => setRoomsOpen(true) });
        return () => noteDesktopBotRooms(null);
    }, [roomsAvailable]);
    // Keystrokes rebuild this component. Placement and the document list depend
    // on the transcript and what bots said, not on the characters being typed.
    const placedSays = useMemo(() => {
        const ids = bots.map(bot => bot.id);
        return placeChatSays(collab.said, selected?.id || '', !!selected?.primary, messages.filter(message => !message.pending), ids, ids);
    }, [bots, collab.said, messages, selected]);
    // 「bot 主动说的话」只有在那个 bot 自己的聊天里才会露脸：每个 bot 都有
    // 自己的窗口，所以主聊天里看不到别人家的话（saidForChat 的 ownChats
    // 就是全部 bot）。结果就是一条承诺提醒到了、你没打开那个 bot 的对话，
    // 它就一直没有出口。这里记一份「还没看过」的账：行尾角标 + 一条 toast。
    const saidToast = useOptionalToast();
    const saidBotIds = useMemo(() => bots.map(bot => bot.id), [bots]);
    const visibleSaidIds = useMemo(() => {
        if (!selected) return [] as string[];
        return saidForChat(collab.said, selected.id, !!selected.primary, 0, saidBotIds, saidBotIds).map(item => item.id);
    }, [collab.said, selected, saidBotIds]);
    const saidUnreadState = useSaidUnread({
        items: collab.said,
        liveBots: saidBotIds,
        visibleIds: visibleSaidIds,
        scope: userId,
        bots,
        lang,
        enabled: collab.features.say,
        onNotify: (message) => { saidToast?.showToast(message, 'info', 8000); },
    });
    const artifactRows = useMemo(() => {
        if (!selected) return [];
        return collectBotArtifacts({
            botId: selected.id,
            selfName: selected.title,
            messages,
            said: [...placedSays.after.values()].flat().concat(placedSays.trailing),
        });
    }, [messages, placedSays, selected]);
    const artifactShown = useMemo(() => artifactRows.map(row => {
        if (row.size || row.source.kind !== 'path') return row;
        const size = pathSizes[row.source.path];
        return size > 0 ? { ...row, size } : row;
    }), [artifactRows, pathSizes]);
    const openArtifactRow = (row: BotArtifactRow) => {
        if (artifactOpening.current === row.key) return;
        const gen = ++artifactNoticeGen.current;
        const openingText = localizeText(lang, `Opening ${row.name}…`, `正在打开 ${row.name}…`, `正在打開 ${row.name}…`);
        setArtifactNotice('');
        setArtifactNoticeError(false);
        artifactOpening.current = row.key;
        let failed = false;
        let showed = false;
        const still = () => artifactNoticeGen.current === gen;
        // A local file opens at once. Wait briefly so that case does not flash
        // a status line; a Hub fetch or a cloud path still gets one.
        window.clearTimeout(artifactNoticeTimer.current);
        const noticeTimer = window.setTimeout(() => {
            if (failed || !still()) return;
            showed = true;
            setArtifactNotice(openingText);
            setArtifactNoticeError(false);
        }, 300);
        artifactNoticeTimer.current = noticeTimer;
        const finish = () => {
            window.clearTimeout(noticeTimer);
            if (artifactNoticeTimer.current === noticeTimer) artifactNoticeTimer.current = undefined;
            if (artifactOpening.current === row.key) artifactOpening.current = '';
            if (failed || !showed || !still()) return;
            setArtifactNotice(current => current === openingText ? '' : current);
        };
        const fail = (err: unknown) => {
            failed = true;
            if (!still()) return;
            const raw = err instanceof Error ? err.message : String(err || '');
            setArtifactNoticeError(true);
            setArtifactNotice(raw.trim() || localizeText(lang, 'Could not open this file', '打不开这个文件', '打不開這個檔案'));
        };
        const openPath = (path: string) => OpenFileOrShowInFolder(path).catch(() => ShowItemInFolder(path));
        const source = row.source;
        if (source.kind === 'path') {
            void openBotFile({ preventDefault() {}, stopPropagation() {} }, source.path, source.botId).catch(fail).finally(finish);
            return;
        }
        if (source.kind === 'said') {
            void ensureSaidFilePath(source.botId, source.noteId, row.name).then(path => openPath(path).catch(fail)).catch(fail).finally(finish);
            return;
        }
        if (source.kind !== 'inline') {
            finish();
            return;
        }
        const message = messages.find(item => item.id === source.messageId);
        const file = message?.files?.find(item => item.name === row.name);
        if (!file?.data) {
            fail(new Error(localizeText(lang, 'This file is no longer on the message', '文件不在这条消息里', '檔案不在這則訊息裡')));
            finish();
            return;
        }
        // Saving can fall back to a browser download. Opening a path that
        // was just written must not download the bytes a second time.
        void saveDesktopDeliveredFile(source.botId, file).then(
            path => openPath(path).catch(fail),
            () => {
                try {
                    saveDesktopFile(file);
                } catch (err) {
                    fail(err);
                }
            },
        ).finally(finish);
    };
    useEffect(() => {
        if (!selected) return;
        releaseSettledAckCommands(ackCommandsRef.current, selected.id, messages);
    }, [selected, messages]);
    useEffect(() => () => window.clearTimeout(artifactNoticeTimer.current), []);
    // pendingRef is the turn this process admitted. Message age is only the
    // escape hatch after a reload, when that map is empty.
    // Runs of this bot this window is following right now. Hub admits up to
    // DESKTOP_BOT_PARALLEL_RUNS of them at once (MACLAW_BOT_PARALLEL_RUNS).
    const liveRunsOf = (botId: string, except?: PendingSend) =>
        [...pendingRef.current.values()].filter(value => {
            if (value === except || value.botId !== botId || !value.admitted || value.settled) return false;
            const bubble = (messagesByBot[botId] || []).find(item => item.id === value.messageId);
            return !bubble || (bubble.pending === true && !pendingReplyIsStale(bubble));
        }).length;
    const turnLive = (botId: string) =>
        [...pendingRef.current.values()].some(value => value.botId === botId && !value.settled);
    const botPending = (botId: string) => {
        const phase = busyPhase(botId, messagesByBot[botId] || transcriptForBot(userId, botId));
        return phase === 'plan' || phase === 'execute';
    };
    // Every final-reply path ends the busy row (papers 11-12 06:28, Bot 4's
    // reply arrived and the row kept 「正在一点点推进」): the live push settles
    // its own turn, but a result applied by the store (a result whose id the
    // turn had not bound, the timer pull, a restart, a delivery report) only
    // settles the stored bubble. Once an admitted turn's bubble is no longer
    // pending, or is gone, that turn is over: drop it and, when it was the
    // bot's last, clear the step and status line it left behind.
    useEffect(() => {
        const ended = new Set<string>();
        for (const [key, value] of pendingRef.current) {
            if (value.settled || !value.admitted || !value.messageId) continue;
            const items = messagesByBot[value.botId];
            if (!items) continue;
            const bubble = items.find(item => item.id === value.messageId);
            if (bubble && bubble.pending) continue;
            value.settled = true;
            pendingRef.current.delete(key);
            ended.add(value.botId);
        }
        if (!ended.size) return;
        // pendingRef is not state: re-render so the row reads it again.
        setTurnEpoch(value => value + 1);
        const idle = [...ended].filter(botId => ![...pendingRef.current.values()].some(value => value.botId === botId && !value.settled));
        if (!idle.length) return;
        const drop = <T,>(prev: Record<string, T>) => {
            if (!idle.some(botId => botId in prev)) return prev;
            const next = { ...prev };
            for (const botId of idle) delete next[botId];
            return next;
        };
        setActivityByBot(drop);
        setStatusByBot(drop);
        setUnderstandingByBot(drop);
        // Process notes belong to the run that reported them. The row is
        // gone while the bot idles, but the state would survive until the
        // next run's first process event — the next turn's chip would then
        // open on the previous run's log (2026-12-12).
        setProcessByBot(drop);
    }, [messagesByBot]);
    // Local flags only. A fresh run lookup can hang, and this check decides
    // whether the next line is worth a stop classification.
    const desktopWorkActive = (botId: string) => {
        if (!botId) return false;
        if (botPending(botId)) return true;
        if (desktopRunByBotRef.current[botId]) return true;
        if ((activityByBot[botId]?.text || '').trim()) return true;
        return (desktopBusyByBot[botId] || 0) > 0;
    };
    const busyPhase = (botId: string, items: DesktopBotMessage[]): BotPhase | '' => {
        const live = turnLive(botId);
        return botBusyPhase({
            hubReachable: hubReachableByBot[botId] === true,
            runs: activeRunsByBot[botId],
            turnLive: live,
            pending: items.filter(message => message.role === 'assistant').map(message => ({
                pending: message.pending,
                phase: message.phase,
                stale: pendingReplyIsStale(message),
            })),
        });
    };
    const running = !!selected && botPending(selected.id);
    const handoffMessage = [...messages].reverse().find(message => messageHoldsTheComputer(message));
    const live = selected ? liveDesktop[selected.id] : undefined;
    const liveControl = live?.userControl === true;
    const liveReason = live?.attentionReason || '';
    // Only the latest assistant reply can ask for the computer. An older
    // QR sentence stays in the transcript after the task has moved on.
    const takeoverMessage = (() => {
        const liveQuiet = !!live && live.userControl === false && liveReason === '';
        for (let i = messages.length - 1; i >= 0; i--) {
            const message = messages[i];
            if (message.role !== 'assistant') continue;
            if (message.pending && !(message.content || '').trim()) return undefined;
            if (!messageNeedsComputerTakeover(message)) return undefined;
            if (liveQuiet && !messageHoldsTheComputer(message)) return undefined;
            return message;
        }
        return undefined;
    })();
    const userHasControl = !!handoffMessage;
    const handoff = handoffKind(liveReason || handoffMessage?.attentionReason || '');
    const handoffReturnLabel = handoff === 'publish' ? text.returnControlPublish : handoff === 'captcha' ? text.returnControlCaptcha : handoff === 'other' ? text.returnControlOther : text.returnControl;
    const handoffUserText = handoff === 'publish' ? text.userControlPublish : handoff === 'captcha' ? text.userControlCaptcha : handoff === 'other' ? text.userControlOther : text.userControl;
    // Hub's desktop read is the truth for an older handoff: once it reports
    // nobody is asked to log in or take over and no turn of this bot is
    // pending, a 登录完成，继续 left in the transcript is stale.
    const handoffSettled = !!live && live.userControl === false && liveReason === '' && !messages.some(message => message.role === 'assistant' && message.pending);
    // A turn is driving when its current bubble still holds the keyboard.
    // A handoff on that bubble means the person has the keys. A live flag
    // left from an older poll does not: the bubble is the turn.
    const botDrivingDesktop = (botId: string) => {
        const items = messagesByBot[botId] || transcriptForBot(userId, botId);
        const liveTurn = turnLive(botId);
        const view = liveDesktop[botId];
        const liveHandoff = view?.userControl === true || (view?.attentionReason || '') !== '';
        const personHolds = items.some(message => messageHoldsTheComputer(message));
        for (let i = items.length - 1; i >= 0; i--) {
            const message = items[i];
            if (message.role !== 'assistant' || !message.pending) continue;
            if (!liveTurn && pendingReplyIsStale(message)) continue;
            if (messageHoldsTheComputer(message)) return false;
            // A second job already going does not take a login's keyboard.
            // A pending bubble left from a reload still does: nobody on this
            // page admitted it beside the handoff.
            const id = message.requestId || '';
            const slot = id ? pendingRef.current.get(id) : undefined;
            if (personHolds && slot && slot.botId === botId && slot.admitted && !slot.settled) continue;
            return true;
        }
        if (personHolds) return false;
        return liveTurn && !liveHandoff;
    };
    // The latest assistant turn, skipping a stale pending bubble left from a
    // reload. An older login further up the transcript is not this turn.
    const latestAssistantTurn = (botId: string) => {
        const items = messagesByBot[botId] || transcriptForBot(userId, botId);
        const liveTurn = turnLive(botId);
        for (let i = items.length - 1; i >= 0; i--) {
            const message = items[i];
            if (message.role !== 'assistant') continue;
            if (message.pending && !liveTurn && pendingReplyIsStale(message)) continue;
            return message;
        }
        return undefined;
    };
    // Each bot has its own desktop. Takeover closes only while this bot is
    // using it. A schedule still in relay wins over a login left in the
    // transcript: that count is the schedule, and it is cleared when the
    // schedule hands the keys over. A run mark does not win once this turn
    // has handed the keys to the person. Another bot stays on its own display.
    const botUsingDesktop = (botId: string) => {
        if (!botId) return false;
        const view = liveDesktop[botId];
        // A live handoff says the server has already put the keyboard in the
        // person's hands. A new run that takes the keyboard clears these live
        // flags, so a still-true report wins over a running-job mark or a
        // sibling's later non-handoff bubble.
        if (view?.userControl === true || (view?.attentionReason || '') !== '') return false;
        if (botDrivingDesktop(botId)) return true;
        // A stale handoff in the transcript must not win over a later run;
        // that is why only the live server state is checked before the busy
        // count.
        if ((desktopBusyByBot[botId] || 0) > 0) return true;
        const latest = latestAssistantTurn(botId);
        if (latest && messageHoldsTheComputer(latest)) return false;
        return (desktopRunByBot[botId] || 0) > 0;
    };
    const agentOperating = !!selected && botUsingDesktop(selected.id);
    const takeoverHeld = !!selected && !!takeoverHoldByBot[selected.id];
    // While the bot drives, a person cannot take the keyboard: the panel only
    // offers 停止 (the same stop as the chat pause) and the player stays
    // view-only. The takeover controls return once the run is gone.
    const botDriving = agentOperating && !takeoverHeld;
    const takeover = !!selected && (takeoverHeld || (!!takeoverByBot[selected.id] && !agentOperating));
    const screenExpanded = !!selected && !!screenExpandedByBot[selected.id] && !takeover;
    const panelState = selected ? desktopPanels[selected.id] : undefined;
    const showDesktop = panelState === 'auto' || panelState === 'user';
    // Updated during render, so a watch cleanup sees the stage that this
    // commit left on screen. A switch to another open bot leaves it true.
    const stageShownRef = useRef(false);
    stageShownRef.current = !!(selectedId && showDesktop);
    const listPanelBeside = botListPanelBeside(showDesktop);
    // The pointer handler writes the ref and the CSS variable on each move.
    // Reading the ref while a drag is active keeps a watch poll from painting
    // the width from before that drag.
    const listWidth = clampListWidth(listResizing ? preferredListWidthRef.current : preferredListWidth, listContainerWidth, listPanelBeside);
    const listWidthMax = clampListWidth(LIST_WIDTH_MAX, listContainerWidth, listPanelBeside);
    // The picture belongs to the user's desktop, not to one bot. Switching to
    // another bot whose stage is already open must keep this iframe: waiting
    // for that bot's own poll unmounts noVNC and the picture drops.
    let sharedOpenUrl = '';
    if (showDesktop && selected && !live?.url) {
        for (const [id, panel] of Object.entries(desktopPanels)) {
            if (id === selected.id || (panel !== 'auto' && panel !== 'user')) continue;
            const url = liveDesktop[id]?.url || '';
            // An isolated bot's picture is not the shared desktop. Borrowing it
            // paints the wrong screen while this bot's own poll is still starting.
            if (url && screensForMode[id]?.mode !== 'isolated') {
                sharedOpenUrl = url;
                break;
            }
        }
    }
    const desktopUrl = showDesktop ? screenPictureFallback(screensForMode[selected?.id || '']?.mode, live?.url || '', sharedOpenUrl) : '';
    const screenPickNow = effectiveScreenPick(screenPickTouched, screenPick, selected?.id || '', screensForMode[selected?.id || '']?.mode);
    const shownDesktopUrl = showDesktop ? shownScreenURL(screenPickNow, selected?.id || '', bots, screensForMode, desktopUrl) : '';
    const shownDesktopUrlRef = useRef('');
    shownDesktopUrlRef.current = shownDesktopUrl;
    useEffect(() => {
        const onMessage = (event: MessageEvent) => {
            const data = event.data as { type?: string } | null;
            if (!data || data.type !== 'maclaw-desktop-down') return;
            if (event.source !== handoffRef.current?.contentWindow) return;
            const current = shownDesktopUrlRef.current;
            const next = directPictureGaveUp(current);
            if (!next || next === current) return;
            setLiveDesktop(prev => {
                let changed = false;
                const out = { ...prev };
                for (const [id, view] of Object.entries(out)) {
                    if (view?.url === current) {
                        out[id] = { ...view, url: next };
                        changed = true;
                    }
                }
                return changed ? out : prev;
            });
            setScreenByBot(prev => {
                let changed = false;
                const out = { ...prev };
                for (const [id, screen] of Object.entries(out)) {
                    if (screen?.url === current) {
                        out[id] = { ...screen, url: next };
                        changed = true;
                    }
                }
                return changed ? out : prev;
            });
        };
        window.addEventListener('message', onMessage);
        return () => window.removeEventListener('message', onMessage);
    }, []);
    // Re-arm H.264 once the URL that triggered the fallback is replaced —
    // e.g. the hub reminted a dead handoff token. The marker holds the
    // exact URL that failed, so retrying the same URL never re-arms and a
    // no-decoder environment settles back onto VNC after one attempt.
    useEffect(() => {
        if (desktopViewer !== 'vnc' || vncFallbackURL === null || shownDesktopUrl === vncFallbackURL) return;
        setVncFallbackURL(null);
        setDesktopViewer('h264');
        try {
            void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-bot-stage', ev: 'viewer-rearm' })).catch(() => undefined);
        } catch { /* diagnostics never block the viewer */ }
    }, [desktopViewer, vncFallbackURL, shownDesktopUrl]);
    // And while the latch holds with no fresh URL at all, retry H.264 on a
    // slow cadence — the failed transport may recover without a remint.
    // Only a fallback latch arms this; a manual VNC choice clears the
    // marker and is left alone.
    useEffect(() => {
        if (desktopViewer !== 'vnc' || vncFallbackURL === null) return;
        const timer = window.setInterval(() => {
            setVncFallbackURL(null);
            setDesktopViewer('h264');
            try {
                void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-bot-stage', ev: 'viewer-rearm', retry: true })).catch(() => undefined);
            } catch { /* diagnostics never block the viewer */ }
        }, DESKTOP_H264_RETRY_MS);
        return () => window.clearInterval(timer);
    }, [desktopViewer, vncFallbackURL]);
    const holdBotId = screenNeedsOwnHold(screenPickNow, selectedId, screensForMode, bots);
    // The screen on stage belongs to one bot: the hold bot when the pick
    // points at another display, otherwise the chat bot's own screen. The
    // sleep card and the stream follow that bot, not whoever is selected in
    // the chat.
    const stageBotId = holdBotId || selectedId || '';
    frameBotRef.current = stageBotId;
    // "My desktop" is missing only for an isolated bot: a shared bot's "mine"
    // is its own display and already has retry/loading through its own poll.
    // While a shared-display hold is being fetched, it is still connecting,
    // not missing.
    const ownerDesktopMissing = screenPickNow === 'mine' && !!selected && screensForMode[selected.id]?.mode === 'isolated' && !holdBotId && bots.length > 0 && bots.every(bot => !!screenByBot[bot.id]) && mineScreenURL(bots, screensForMode) === '';
    const storedSection = selected ? sectionByBot[selected.id] : undefined;
    const selectedNoComputer = desktopModeOf(selected?.desktopMode) === 'none';
    let panelSection: PanelSection = storedSection === 'details' || storedSection === 'schedules' || storedSection === 'tasks' || storedSection === 'artifacts' || storedSection === 'relay' || storedSection === 'notes' ? storedSection : 'computer';
    if (selectedNoComputer && panelSection === 'computer') panelSection = 'details';
    const retryForSelected = !!selected && retryByBot[selected.id] === true;
    // A phone or tablet bot shows its own device: the 电脑 tab reads 手机/平板
    // and the picture is a polled screencap, not the noVNC stage.
    const selectedAndroid = isAndroidDesktopType(selected?.desktopType);
    // A phone/tablet panel stacks the mode pills and the device chips right
    // under the picture. Its caption describes that picture, so it must not
    // share the pills' look.
    const deviceScreenCaption = selectedAndroid || screenPickNow === 'ios-simulator';
    const [iosSimReason, setIosSimReason] = useState('');
    const [iosSimGesture, setIosSimGesture] = useState(false);
    const [iosSimUDID, setIosSimUDID] = useState('');
    const [iosSimDevices, setIosSimDevices] = useState<Array<{ udid: string; name: string; runtime?: string }>>([]);
    const iosSimBotRef = useRef('');
    const iosSimUDIDRef = useRef('');
    iosSimUDIDRef.current = iosSimUDID;
    useEffect(() => {
        if (screenPickNow !== 'ios-simulator') {
            const held = iosSimBotRef.current;
            iosSimBotRef.current = '';
            iosSimUDIDRef.current = '';
            setIosSimUDID('');
            if (held) void DesktopBotIOSSimulatorRelease(held).catch(() => undefined);
            return;
        }
        if (!selected?.id) return;
        iosSimBotRef.current = selected.id;
        let alive = true;
        void GetDesktopEnvStatus().then(status => {
            if (!alive) return;
            const rawDevices = Array.isArray(status?.simulator_devices) ? status.simulator_devices : [];
            const devices = rawDevices.filter((d: { udid?: string; name?: string }) => !!d.udid && !!d.name) as Array<{ udid: string; name: string; runtime?: string }>;
            setIosSimDevices(devices);
            const reason = String(status?.sim_reason || status?.simulator_reason || '');
            const gesture = status?.sim_gesture === true || status?.simulator_gesture === true;
            const kept = iosSimUDIDRef.current;
            const chosen: string = devices.length === 1
                ? (devices[0].udid || '')
                : (devices.some((item: { udid?: string }) => item.udid === kept) ? kept : '');
            setIosSimUDID(chosen);
            setIosSimGesture(gesture);
            if (status?.os && status.os !== 'darwin') {
                setIosSimReason(reason || 'iOS Simulator is a macOS-only desktop environment target.');
                setIosSimGesture(false);
                return;
            }
            if (devices.length > 1 && !chosen) {
                setIosSimReason(reason || 'choose a booted iOS Simulator');
                return;
            }
            if (devices.length > 1 && !gesture) {
                setIosSimReason(reason || 'Screenshot only; this simctl cannot inject gestures.');
                return;
            }
            if (devices.length > 1) {
                setIosSimReason('');
                return;
            }
            if (!status?.sim_ready) {
                setIosSimReason(reason || 'iOS Simulator is not ready. Install Xcode and boot a device.');
                setIosSimGesture(false);
                return;
            }
            if (!gesture) {
                setIosSimReason(reason || 'Screenshot only; this simctl cannot inject gestures.');
                return;
            }
            setIosSimReason('');
        }).catch(err => {
            if (alive) setIosSimReason(err instanceof Error ? err.message : String(err));
        });
        return () => { alive = false; };
    }, [screenPickNow, selected?.id]);
    useEffect(() => {
        return () => {
            const held = iosSimBotRef.current;
            iosSimBotRef.current = '';
            if (held) void DesktopBotIOSSimulatorRelease(held).catch(() => undefined);
        };
    }, []);
    const iosSimCanControl = iosSimGesture && !!iosSimUDID && (iosSimDevices.length <= 1 || iosSimDevices.some(item => item.udid === iosSimUDID));
    const selectedDeviceTab = desktopDeviceTabOf(selected?.desktopType);
    // The device word for the screen on stage: a picked bot's own screen can
    // be a phone while the chat bot is a computer.
    const stageDeviceTab = desktopDeviceTabOf(bots.find(item => item.id === stageBotId)?.desktopType);
    const stageDeviceLabel = deviceWordOf(bots.find(item => item.id === stageBotId), text);
    const deviceTabLabel = deviceWordOf(selected, text);
    // The workspace lede names the device the MBots live on. When every bot
    // in the list is the same device class it reads 手机/平板 accordingly; a
    // mixed list (or an empty one) stays with the generic 电脑.
    const ledeDeviceWord = (() => {
        const words = new Set(bots.map(bot => deviceWordOf(bot, text)));
        if (words.size !== 1) return text.computer;
        return words.values().next().value || text.computer;
    })();
    // Asleep: hide the whole screen (no video, no viewer chrome). The wake
    // control is a line drawing of a sleeping computer.
    // The sleep card belongs to the screen on stage. A chat bot that is
    // asleep says nothing about another display the pick put on stage, and
    // that display's own state is what the viewer has to show.
    const stageAsleep = !!stageBotId && asleepByBot[stageBotId] === true && !retryByBot[stageBotId];
    // Voluntary viewing stays view-only while this bot is using its desktop.
    // A handoff keeps the keyboard when this bot is not using it.
    const botAskedForDesktop = (botId: string) => {
        if (!botId) return false;
        if (handoffNotice?.botId === botId) return true;
        const view = liveDesktop[botId];
        if (view?.userControl || view?.attentionReason) return true;
        return transcriptForBot(userId, botId).some(item => messageHoldsTheComputer(item));
    };
    // The chat bot's keyboard belongs to the screen this chat is holding.
    // Another isolated display is its own keyboard, so a login there accepts
    // clicks on its own.
    const otherScreen = screenPickNow !== 'mine' && selected && screenPickNow !== selected.id ? screenPickNow : '';
    // Two missed polls mean the display this chat is holding is down. The
    // screen list can still be holding the last address, and that address
    // would keep the iframe up instead of the retry card. "My desktop" on an
    // isolated bot is a different display, so a failure here leaves it up.
    const viewingThisDisplay = !!selected && (screenPickNow === selected.id || (screenPickNow === 'mine' && screensForMode[selected.id]?.mode !== 'isolated'));
    const ownPictureDown = retryForSelected && viewingThisDisplay;
    const otherIsolated = !!otherScreen && screensForMode[otherScreen]?.mode === 'isolated';
    const otherHandoff = otherIsolated && botAskedForDesktop(otherScreen);
    const shownSharedScreen = screenPickNow === 'mine' || screensForMode[screenPickNow]?.mode === 'shared';
    // The handoff live flags belong to the display the selected bot holds —
    // the shared desktop for a shared bot, its own display for an isolated
    // one. They must not unlock a different display that happens to be up.
    const liveOnShownScreen = !!selected && (screensForMode[selected.id]?.mode === 'isolated' ? screenPickNow === selected.id : shownSharedScreen);
    // The continuation a return started: a pending bubble of this bot that
    // began at or after the return, or a run still marked on its desktop. A
    // bubble already carrying an ask is the next episode waiting on the
    // person, not the return's continuation.
    const returnedHandoffFor = (botId: string): ReturnedHandoff | undefined => {
        const closed = botId ? handoffClosedRef.current[botId] : undefined;
        if (!closed) return undefined;
        const alive = (desktopRunByBotRef.current[botId] || 0) > 0 || transcriptForBot(userId, botId).some(item => (
            item.role === 'assistant' && item.pending === true && !pendingReplyIsStale(item)
            && !messageHoldsTheComputer(item)
            && botMessageStartedAt(item.id) >= closed.at
        ));
        return returnedHandoffLive(closed, Date.now(), alive) ? closed : undefined;
    };
    // The epoch only forces this read to run again after the ref changes or
    // the grace runs out.
    const handoffReturned = (botId: string) => {
        void handoffEpoch;
        return !!returnedHandoffFor(botId);
    };
    // The current ask is on this screen. An older login left in the transcript
    // does not count: the live flags are the keyboard this poll reported.
    const personOperates = !!selected && !handoffReturned(selected.id) && liveOnShownScreen && (liveControl || liveReason !== '');
    // Hand-back is a control-generation boundary, not a continuation reply.
    // Hub ends the takeover before admitting the follow-up run; keeping the
    // interactive document mounted until that admission returns leaves a dead
    // input lease alive for seconds and races the watch stream rebuild.
    const handbackInFlight = !!handingBack && ((!!selected && handingBack === selected.id) || handingBack === screenPickNow);
    const wantsInput = showDesktop && !handbackInFlight && (otherIsolated
        ? otherHandoff && !handoffReturned(otherScreen)
        : takeoverHeld || personOperates || (!agentOperating && takeover));
    const controlBlocked = !!selected && !!controlBlockedByBot[selected.id];
    const stageInteractive = wantsInput && !!selected && controlGrantedByBot[selected.id] === true;
    // Watch and control are different noVNC documents. Reusing the iframe leaves
    // the first page's viewOnly in place, so takeover looks active and clicks do nothing.
    const frameMode = stageInteractive ? 'live' : 'watch';
    // Encode near the size the embedded stage paints. A native-resolution
    // feed into a smaller stage is all decode + canvas cost and no sharpness —
    // that iframe's renderer grew ~900MB in minutes and hit the OOM page
    // (2026-11-24). Watch caps at 10fps like the mobile app; interactive
    // keeps the server default. Expand/restore is deliberately not a sizing
    // dependency: it is a layout transition, and the frame must stay alive on
    // the same browsing context rather than remount into a black cross-origin
    // compositor layer.
    const desktopStageStreamWidth = (expanded: boolean) => {
        // clientWidth is layout px; the shell's ui-zoom transform applies on
        // top of devicePixelRatio. rect/clientWidth folds the transform in.
        const host = workspaceRef.current;
        const uiScale = host && host.clientWidth ? host.getBoundingClientRect().width / host.clientWidth : 1;
        const px = Math.min(2, (globalThis.devicePixelRatio || 1) * (uiScale || 1));
        // Embedded, the stage sits inside the ≤400px .desktop-bot-panel
        // (minus its 32px padding and an 8%-a-side stage gutter, 4% under
        // the 960px viewport media query).
        const panel = host ? Math.min(400, Math.max(0, host.clientWidth - listWidth)) : 0;
        const embedded = panel > 64 ? (panel - 32) * (globalThis.innerWidth <= 960 ? 0.92 : 0.84) : 0;
        const cssWidth = expanded
            ? globalThis.innerWidth
            : stageRef.current?.clientWidth || embedded || globalThis.innerWidth || 1280;
        return desktopStreamWidthForSurface(cssWidth * px);
    };
    // A phone or tablet picture is the polled frame of that device.
    //
    // The lane may stream only the address the bot's OWN watch named, and
    // only when that address is a player page. The shared screen book
    // holds the owner's desktop for a bot that has no page of its own: a
    // tablet lane that read it streamed a different screen and, because a
    // live stream stops the frame poll, also stopped the poll that
    // carries the device (2026-12-06).
    const androidDeviceURL = selectedAndroid ? (androidDeviceByBot[selected?.id || ''] || '') : '';
    const androidStreamSource = useMemo(() => {
        const page = desktopStreamPageURL(androidDeviceURL);
        return page ? h264FrameSrc(page) : '';
    }, [androidDeviceURL]);

    // A computer that publishes its own picture page (view.html) has no
    // H.264 stream. The saved H.264 preference must not turn that page into
    // the in-document player's URL, which would paint nothing.
    const stageViewer = useMemo<DesktopViewer>(() => desktopViewerFor(shownDesktopUrl, desktopViewer), [shownDesktopUrl, desktopViewer]);
    const desktopFrameSource = useMemo(() => {
        const stream = { w: desktopStageStreamWidth(false), ...(stageInteractive ? {} : { fps: 10 }) };
        return desktopViewerSrc(desktopFrameSrc(shownDesktopUrl, stageInteractive), stageViewer, stream);
    }, [shownDesktopUrl, stageInteractive, stageViewer]);
    // A hidden window keeps the stream's WebSocket and decoder burning
    // renderer memory for a picture nobody can see. Quick task switches keep
    // the frame; after a dwell it unmounts and reconnects on return. A live
    // frame is exempt: its connection heartbeats the server-side takeover
    // hold, and unmounting would hand the bot back after ~5s mid-takeover.
    // A hidden start skips the connect entirely rather than paying the dwell.
    const [streamHidden, setStreamHidden] = useState(() => document.hidden);
    useEffect(() => {
        let timer = 0;
        const update = () => {
            window.clearTimeout(timer);
            if (document.hidden && !stageInteractive) timer = window.setTimeout(() => setStreamHidden(true), 60_000);
            else setStreamHidden(false);
        };
        update();
        document.addEventListener('visibilitychange', update);
        return () => {
            window.clearTimeout(timer);
            document.removeEventListener('visibilitychange', update);
        };
    }, [stageInteractive]);
    // No generics here: nested type-parameter lists inside a .tsx arrow
    // body are parsed as JSX by esbuild.
    interface StagePopOutApp {
        DesktopStageWindowSupported?: () => Promise<boolean>;
        DesktopStageWindowPreferred?: () => Promise<boolean>;
        DesktopStageWindowOpen?: () => Promise<boolean>;
        DesktopStageWindowVisible?: () => Promise<boolean>;
        DesktopStageWindowWidth?: () => Promise<number>;
        OpenDesktopStageWindow?: (url: string) => Promise<void>;
        CloseDesktopStageWindow?: () => Promise<void>;
    }
    const stagePopOutBinding = (): StagePopOutApp | undefined => {
        const go = (window as unknown as { go?: { main?: { App?: unknown } } }).go;
        return typeof go === 'object' && go !== null
            ? ((go as { main?: { App?: StagePopOutApp } }).main?.App)
            : undefined;
    };
    // wails3 pop-out: the standalone desktop-stage window (native second
    // window) replaces the in-panel iframe while open, eliminating the
    // cross-origin OOPIF renderer for watch mode. In an RDP composition-hosted
    // WebView that OOPIF is not a reliable presentation surface at all: the
    // stream can arrive and decode while the iframe compositor stays black.
    const [stagePoppedOut, setStagePoppedOut] = useState(false);
    // Resize the existing H.264 socket rather than the iframe document. The
    // player keeps its browsing context/compositing layer and reconnects only
    // its video stream; noVNC scales itself and needs no renegotiation.
    // The fullscreen class and the posted stream width follow a debounced
    // value: takeover can flap (hold granted vs. agent activity resolution)
    // a few times a second, and every is-fullscreen toggle is a layout
    // transition that has killed the cross-origin player OOPIF under
    // WebView2 composition hosting. Fast flaps must never reach the frame.
    const stageFullscreenRaw = takeover || screenExpanded;
    // Diagnostics: every drive-level transition is logged so a flap that
    // precedes a dead frame is visible in maclaw.log with its source. This
    // logs the RAW driver, not the debounced value — catching the flap is
    // the point.
    const stageFsDriveRef = useRef(stageFullscreenRaw);
    const stageFsLogRef = useRef(0);
    const stageFsSkippedRef = useRef(0);
    useEffect(() => {
        if (stageFsDriveRef.current === stageFullscreenRaw) return;
        stageFsDriveRef.current = stageFullscreenRaw;
        // Throttle to one line a second during a hard flap; the count keeps
        // the skipped transitions visible instead of dropping them silently.
        const now = Date.now();
        if (now - stageFsLogRef.current < 1000) { stageFsSkippedRef.current += 1; return; }
        stageFsLogRef.current = now;
        const skipped = stageFsSkippedRef.current;
        stageFsSkippedRef.current = 0;
        try {
            void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-bot-stage', ev: 'fs-drive', on: stageFullscreenRaw, takeover, expanded: screenExpanded, n: skipped + 1 })).catch(() => undefined);
        } catch { /* diagnostics never block the layout */ }
    }, [stageFullscreenRaw, takeover, screenExpanded]);
    const [stageFullscreen, setStageFullscreen] = useState(stageFullscreenRaw);
    useEffect(() => {
        if (stageFullscreen === stageFullscreenRaw) return;
        // Entering follows the user action immediately; leaving (or a flap)
        // must hold for 300ms before the frame's layout actually changes.
        if (stageFullscreenRaw) { setStageFullscreen(true); return; }
        const t = window.setTimeout(() => setStageFullscreen(false), 300);
        return () => window.clearTimeout(t);
    }, [stageFullscreenRaw, stageFullscreen]);
    // The H.264 player renders in-document (DesktopBotH264Player) so it takes
    // the debounced width as a prop — the old cross-origin iframe needed a
    // postMessage round-trip that died with the OOPIF.
    const stageStreamWidth = desktopStageStreamWidth(stageFullscreen);
    // Diagnostics: which surface owns the stage right now. A black panel with
    // a "frame:watch" branch means the iframe is mounted but its renderer is
    // dead; a "picture"/"none" branch means React never re-rendered the frame
    // at all — the two failures need different fixes and the logs must not
    // conflate them.
    const stageBranchRef = useRef('');
    useEffect(() => {
        const branch = !shownDesktopUrl ? 'none'
            : ownPictureDown ? 'picture'
            : stagePoppedOut ? 'popped'
            : streamHidden ? 'hidden'
            : (stageViewer === 'h264' ? 'page:' : 'frame:') + frameMode + ':' + stageViewer;
        if (stageBranchRef.current === branch) return;
        stageBranchRef.current = branch;
        try {
            void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-bot-stage', ev: 'branch', branch, src: !!desktopFrameSource })).catch(() => undefined);
        } catch { /* diagnostics never block the layout */ }
    }, [shownDesktopUrl, ownPictureDown, stagePoppedOut, streamHidden, frameMode, stageViewer, desktopFrameSource]);
    const [stagePopOutSupported, setStagePopOutSupported] = useState(false);
    const stagePopOutCloseRequestedRef = useRef(false);
    const stagePopOutURLRef = useRef('');
    const stagePopOutWidthRef = useRef(0);
    const stagePopOutPendingWidthRef = useRef(0);
    const stagePopOutOpenChainRef = useRef<Promise<void>>(Promise.resolve());
    const stagePopOutOpenGenerationRef = useRef(0);
    const openStagePopOutNow = useCallback(async (url: string, generation: number) => {
        const w3App = stagePopOutBinding();
        if (!w3App || !url || typeof w3App.OpenDesktopStageWindow !== 'function') return false;
        if (generation !== stagePopOutOpenGenerationRef.current) return false;
        let windowWidth = 1280;
        try {
            const reported = await w3App.DesktopStageWindowWidth?.();
            if (typeof reported === 'number' && Number.isFinite(reported) && reported >= 640) windowWidth = reported;
        } catch { /* older binding: use the native default width */ }
        if (generation !== stagePopOutOpenGenerationRef.current) return false;
        // DesktopStageWindowWidth is already physical pixels for the stage
        // window's own screen; applying this window's devicePixelRatio again
        // would be wrong on mixed-DPI multi-monitor setups.
        const streamWidth = desktopStreamWidthForSurface(windowWidth);
        const openURL = streamWidth ? desktopStreamWidthOverride(url, streamWidth) : url;
        if (stagePopOutURLRef.current === openURL) {
            stagePopOutWidthRef.current = streamWidth;
            setStagePoppedOut(true);
            return true;
        }
        stagePopOutCloseRequestedRef.current = false;
        try {
            await w3App.OpenDesktopStageWindow?.(openURL);
            if (generation !== stagePopOutOpenGenerationRef.current) return false;
            stagePopOutURLRef.current = openURL;
            stagePopOutWidthRef.current = streamWidth;
            setStagePoppedOut(true);
            return true;
        } catch { /* probe race or window subsystem busy — keep the iframe */ }
        return false;
    }, []);
    // Serialize navigations in invocation order. Backend window creation is
    // already serialized, but without this overlapping async callers can still
    // finish out of order and leave stagePopOutURLRef describing a different
    // player URL from the one actually loaded in the native window. The
    // generation invalidates queued/in-flight opens after any deliberate close,
    // so an old resize navigation cannot reopen a window the user just closed.
    const openStagePopOut = useCallback((url: string): Promise<boolean> => {
        const generation = stagePopOutOpenGenerationRef.current;
        const run = stagePopOutOpenChainRef.current.then(() => (
            openStagePopOutNow(url, generation)
        ));
        stagePopOutOpenChainRef.current = run.then(() => undefined, () => undefined);
        return run;
    }, [openStagePopOutNow]);
    const closeStagePopOut = useCallback((): Promise<void> => {
        stagePopOutOpenGenerationRef.current += 1;
        const run = stagePopOutOpenChainRef.current.then(async () => {
            const w3App = stagePopOutBinding();
            try { await w3App?.CloseDesktopStageWindow?.(); } catch { /* window may already be gone */ }
        });
        stagePopOutOpenChainRef.current = run.then(() => undefined, () => undefined);
        return run;
    }, []);
    useEffect(() => {
        const off = EventsOn(EVENT_DESKTOP_STAGE_CLOSED, () => {
            stagePopOutOpenGenerationRef.current += 1;
            stagePopOutCloseRequestedRef.current = false;
            stagePopOutURLRef.current = '';
            setStagePoppedOut(false);
        });
        return () => { if (typeof off === 'function') off(); };
    }, []);
    useEffect(() => {
        let cancelled = false;
        const probe = async () => {
            try {
                const w3App = stagePopOutBinding();
                const supported = await w3App?.DesktopStageWindowSupported?.();
                if (!cancelled && supported) setStagePopOutSupported(true);
            } catch { /* older builds: binding absent — keep the iframe */ }
        };
        void probe();
        return () => { cancelled = true; };
    }, []);
    // The remote URL carries the handoff token, view_only, width and fps. When
    // watch/live or the stage size changes, navigate the existing native window
    // to that new player URL instead of leaving it on a dead control generation.
    useEffect(() => {
        if (!stagePoppedOut || !desktopFrameSource) return;
        void openStagePopOut(desktopFrameSource);
    }, [stagePoppedOut, desktopFrameSource, openStagePopOut]);
    // The stage no longer auto-pops out: the H.264 player renders in-document
    // now, so the embedded stage survives the layout transitions that used to
    // kill the cross-origin iframe's OOPIF. The native window stays a manual
    // option only.
    // Closing the native window directly must return the panel to a consistent
    // state. Treat that as the same user intent as "回到主窗口" so the RDP
    // auto-preference does not fight the close every second.
    useEffect(() => {
        if (!stagePoppedOut) return;
        let cancelled = false;
        let probing = false;
        let resizeOpenInFlight = false;
        const timer = window.setInterval(() => {
            if (probing) return;
            // The pop-out is a separate native window: it stays visible when
            // this window is not, so a hidden page must keep probing it.
            probing = true;
            void (async () => {
                try {
                    const binding = stagePopOutBinding();
                    const open = await binding?.DesktopStageWindowOpen?.();
                    if (!cancelled && open === false) {
                        stagePopOutOpenGenerationRef.current += 1;
                        stagePopOutCloseRequestedRef.current = false;
                        stagePopOutURLRef.current = '';
                        setStagePoppedOut(false);
                        return;
                    }
                    // Without a frame source there is nothing to size the
                    // pop-out to, so the width round trip is skipped. The
                    // guard order is unchanged: all three conditions mean
                    // the same early return as before.
                    if (cancelled || !desktopFrameSource) return;
                    const reportedWidth = await binding?.DesktopStageWindowWidth?.();
                    const surfaceWidth = desktopStreamWidthForSurface(typeof reportedWidth === 'number' ? reportedWidth : 0);
                    if (cancelled || !surfaceWidth) return;
                    if (stagePopOutPendingWidthRef.current !== surfaceWidth) {
                        stagePopOutPendingWidthRef.current = surfaceWidth;
                        return;
                    }
                    if (!resizeOpenInFlight && Math.abs(surfaceWidth - stagePopOutWidthRef.current) >= 64) {
                        resizeOpenInFlight = true;
                        void openStagePopOut(desktopFrameSource).finally(() => { resizeOpenInFlight = false; });
                    }
                } catch { /* older binding or transient window subsystem failure */ }
                finally { probing = false; }
            })();
        }, 250);
        return () => { cancelled = true; window.clearInterval(timer); };
    }, [stagePoppedOut, desktopFrameSource, openStagePopOut]);
    // Hidden panels unmount their iframe after the same dwell. The native
    // window is different: minimizing the main window does not minimize the
    // pop-out, so close it only when the pop-out itself is no longer visible
    // (or when the desktop panel is closed). A live frame is exempt from
    // streamHidden already, so this only affects watch mode.
    useEffect(() => {
        if (!stagePoppedOut || (!streamHidden && showDesktop)) return;
        let cancelled = false;
        const closeIfOwnerless = async () => {
            const w3App = stagePopOutBinding();
            if (streamHidden && showDesktop && typeof w3App?.DesktopStageWindowVisible === 'function') {
                try {
                    if (await w3App.DesktopStageWindowVisible()) return;
                } catch { /* older binding or closing window: fail closed below */ }
            }
            if (cancelled) return;
            stagePopOutCloseRequestedRef.current = true;
            stagePopOutURLRef.current = '';
            await closeStagePopOut();
            if (!cancelled) setStagePoppedOut(false);
        };
        void closeIfOwnerless();
        const timer = window.setInterval(() => { void closeIfOwnerless(); }, 5_000);
        return () => { cancelled = true; window.clearInterval(timer); };
    }, [stagePoppedOut, streamHidden, showDesktop, closeStagePopOut]);
    // The native window is a rendering surface for this panel, not an
    // independent browsing session. Leaving it open after the workspace
    // unmounts would keep the stream and decoder alive with no owner.
    useEffect(() => () => {
        void closeStagePopOut();
    }, [closeStagePopOut]);
    const toggleStagePopOut = async () => {
        const w3App = stagePopOutBinding();
        if (!w3App) return;
        if (stagePoppedOut) {
            stagePopOutCloseRequestedRef.current = true;
            stagePopOutURLRef.current = '';
            await closeStagePopOut();
            setStagePoppedOut(false);
            return;
        }
        await openStagePopOut(desktopFrameSource);
    };
    useEffect(() => {
        const botId = selectedId || '';
        const epoch = controlEpochRef.current + 1;
        controlEpochRef.current = epoch;
        const previous = controlBotRef.current;
        const carry = wantsInput && !!previous && !!botId && previous !== botId && !!controlHeldRef.current[previous] && sameDesktopScreen(previous, botId, screenByBotRef.current);
        if (carry) {
            controlHeldRef.current[botId] = true;
            controlClaimedAtRef.current[botId] = controlClaimedAtRef.current[previous] || Date.now();
            controlHeldRef.current[previous] = false;
            setControlGrantedByBot(prev => prev[botId] ? prev : { ...prev, [botId]: true });
        } else if (previous && previous !== botId && controlHeldRef.current[previous]) {
            controlHeldRef.current[previous] = false;
            if (controlLeaseBotRef.current === previous) controlLeaseBotRef.current = '';
            void SetDesktopBotControl(previous, false);
        }
        controlBotRef.current = botId;
        if (!botId || !wantsInput) {
            controlWantBotRef.current = '';
            if (botId && controlHeldRef.current[botId]) {
                controlHeldRef.current[botId] = false;
                if (controlLeaseBotRef.current === botId) controlLeaseBotRef.current = '';
                void SetDesktopBotControl(botId, false);
            }
            if (botId) {
                setControlGrantedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                setControlBlockedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            }
            return;
        }
        controlWantBotRef.current = botId;
        const claim = async () => {
            let granted = false;
            let answered = false;
            try {
                const out = await SetDesktopBotControl(botId, true);
                answered = true;
                granted = out?.input_granted === true;
            } catch {
                answered = false;
            }
            if (controlEpochRef.current !== epoch) {
                // This claim lost the race with a newer one. Releasing it is
                // safe only when the screen we still want is a different one.
                // Another shared bot is the same screen; releasing this bot
                // would take the keyboard away from it.
                const want = controlWantBotRef.current;
                if (granted && want !== botId && !sameDesktopScreen(botId, want, screenByBotRef.current)) {
                    void SetDesktopBotControl(botId, false);
                }
                return;
            }
            if (!answered) {
                if (controlHeldRef.current[botId]) return;
                granted = false;
            }
            controlHeldRef.current[botId] = granted;
            if (granted) {
                controlLeaseBotRef.current = botId;
                controlClaimedAtRef.current[botId] = Date.now();
            } else if (controlLeaseBotRef.current === botId || controlLeaseBotRef.current === previous) controlLeaseBotRef.current = '';
            setControlGrantedByBot(prev => prev[botId] === granted ? prev : { ...prev, [botId]: granted });
            setControlBlockedByBot(prev => {
                const blocked = answered && !granted;
                if (!!prev[botId] === blocked) return prev;
                return { ...prev, [botId]: blocked };
            });
        };
        void claim();
        const timer = window.setInterval(() => { void claim(); }, 8000);
        return () => window.clearInterval(timer);
    }, [selectedId, wantsInput]);
    useEffect(() => () => {
        const lease = controlLeaseBotRef.current;
        const shown = controlWantBotRef.current || controlBotRef.current;
        controlWantBotRef.current = '';
        controlLeaseBotRef.current = '';
        controlEpochRef.current += 1;
        const botId = lease || shown;
        if (!botId || (!lease && !controlHeldRef.current[botId])) return;
        if (lease) controlHeldRef.current[lease] = false;
        if (shown) controlHeldRef.current[shown] = false;
        void SetDesktopBotControl(botId, false);
    }, []);
    const statusPhase = selected ? busyPhase(selected.id, messages) : '';
    const statusText = statusPhase === 'execute' ? text.workingTag : statusPhase === 'plan' ? text.arrangingTag : text.idleTag;

    // 行尾那颗点说的是「这个 bot 有你还没看过的新消息」。数字跟着 bot 的
    // 回复实时变：botUnread 在它本来就要做的那一次 transcript 读取里把每个
    // bot 的未读数算好，一并推过来——这里不自己再扫一遍盘。
    const [unreadByBot, setUnreadByBot] = useState<Record<string, number>>({});
    useEffect(() => {
        if (!userId) {
            setUnreadByBot({});
            return;
        }
        setUnreadByBot(unreadBotReplyCounts(userId));
        return subscribeBotUnread(snapshot => {
            setUnreadByBot(unreadSnapshotFor(userId, snapshot));
        });
    }, [userId]);

    // Looking means this conversation is on screen and the window is in front.
    // The right-hand tabs keep the chat mounted, so the selected bot is enough.
    // Focus and blur own the foreground flag. document.hasFocus() is false
    // while the desktop frame has the keyboard, and that frame is still this
    // window. hasFocus() may raise the flag when this page opens in a window
    // that is already in front; it does not lower the flag. Leaving the page,
    // the window, or this bot stops the watch.
    useEffect(() => {
        const sync = () => {
            watchBotReplies(userId, botWindowIsForeground() && selectedId !== '' ? selectedId : null);
        };
        if (document.hasFocus()) setBotWindowForeground(true);
        sync();
        const onFocus = () => {
            setBotWindowForeground(true);
            sync();
        };
        const onBlur = () => {
            setBotWindowForeground(false);
            sync();
        };
        window.addEventListener('focus', onFocus);
        window.addEventListener('blur', onBlur);
        document.addEventListener('visibilitychange', sync);
        return () => {
            window.removeEventListener('focus', onFocus);
            window.removeEventListener('blur', onBlur);
            document.removeEventListener('visibilitychange', sync);
            watchBotReplies(userId, null);
        };
    }, [userId, selectedId]);

    // A supplement receipt whose run ended while this page was closed never
    // saw the push event. One pull per run per session asks the server for the
    // final state and settles the bubble; a failed pull leaves the key out so
    // a later render can ask again.
    const supplementPullsDone = useRef<Set<string>>(new Set());
    useEffect(() => {
        if (!userId || !selectedId) return;
        const runIds = new Set<string>();
        for (const item of transcriptForBot(userId, selectedId)) {
            if (!item.supplementId || item.supplementOutcome) continue;
            const runId = String(item.supplementRunId || '').trim();
            if (runId !== '') runIds.add(runId);
        }
        for (const runId of runIds) {
            const key = `${userId}:${selectedId}:${runId}`;
            if (supplementPullsDone.current.has(key)) continue;
            supplementPullsDone.current.add(key);
            void GetDesktopBotSupplements(selectedId, runId).then(items => {
                if (Array.isArray(items) && items.length > 0) applySupplementOutcomes(userId, selectedId, runId, items);
            }).catch(() => {
                supplementPullsDone.current.delete(key);
            });
        }
    }, [userId, selectedId, messagesByBot]);

    useLayoutEffect(() => {
        const el = workspaceRef.current;
        if (!el) return;
        const measure = () => {
            const next = el.clientWidth;
            setListContainerWidth(width => width === next ? width : next);
        };
        measure();
        if (typeof ResizeObserver === 'undefined') {
            window.addEventListener('resize', measure);
            return () => window.removeEventListener('resize', measure);
        }
        const observer = new ResizeObserver(measure);
        observer.observe(el);
        return () => observer.disconnect();
    }, [showDesktop]);

    useEffect(() => {
        if (!listResizing) return;
        const previousCursor = document.body.style.cursor;
        const previousSelect = document.body.style.userSelect;
        document.body.style.cursor = 'col-resize';
        document.body.style.userSelect = 'none';
        return () => {
            document.body.style.cursor = previousCursor;
            document.body.style.userSelect = previousSelect;
        };
    }, [listResizing]);

    const rememberMessages = (botId: string, next: DesktopBotMessage[]) => {
        saveBotMessages(userId, botId, next);
        // Persistence can fail when the transcript exceeds WebView's storage
        // quota. The in-memory mirror is still authoritative for a bubble the
        // person has just sent; storage is only the durable copy.
        messagesByBotRef.current = { ...messagesByBotRef.current, [botId]: next };
        updateMessagesByBot(prev => ({ ...prev, [botId]: next }));
    };
    // Storage is written synchronously on every mutation, so reads always come
    // from the store; state is just the mirror. Never mutate first and save
    // from inside a state updater — the updater may run later than the write.
    const commit = (botId: string, next: DesktopBotMessage[]) => {
        rememberMessages(botId, next);
    };
    // The last few chat lines, oldest first, so a status line fits the
    // conversation and never repeats what the bot just said.
    const recentChat = desktopBotRecentChat;
    // Structured state for a status line: what Hub says is on the desktop.
    const statusFor = async (botId: string, lastTask = ''): Promise<DesktopBotStatusPayload> => {
        const rows = await withinBudget(ListDesktopBotActiveRuns(botId) as Promise<DesktopBotActiveRunRow[] | null>, 2500);
        const running = (rows || []).filter(row => row && !row.stale && !row.paused && !row.waiting_for_user && (row.status === 'running' || row.status === 'in_progress' || row.status === 'verifying' || row.commitment_status === 'in_progress' || row.commitment_status === 'verifying'));
        const queued = (rows || []).filter(row => row && row.status === 'queued').length + (queueRef.current.get(botId)?.length || 0);
        return {
            active_run: running.map(row => oneLine(stripConfirmedOrderLead(row.task || '')).slice(0, 120)).filter(task => task && !desktopBotControlText(task)).join(' / ') || undefined,
            current_step: running[0]?.step || running[0]?.next_step || undefined,
            queued: queued || undefined,
            last_task: lastTask || undefined,
        };
    };
    // One composer for every status line. The bubble is written once, when
    // the model answers. The plain fallback is that write only when the
    // model returns nothing; it is not shown first and then replaced.
    const upgradeLine = (ownerId: string, botId: string, messageId: string, kind: 'queued' | 'continuing' | 'status_notice' | 'error' | 'interrupted', fallback: string, said = '', facts: DesktopBotStatusPayload = {}) => {
        void (async () => {
            const status = { ...(await statusFor(botId, said)), ...facts };
            const recent = recentChat(ownerId, botId).filter((_, index, all) => index < all.length - 1 || !all[index].startsWith('我: '));
            return desktopBotLine(kind, { lang: langRef.current, message: said, persona: personaForBot(ownerId, botId), running_task: status.active_run, status, recent }, fallback);
        })().catch(() => fallback).then(line => {
            if (userIdRef.current !== ownerId) return;
            const text = String(line || '').trim() || fallback;
            const stored = transcriptForBot(ownerId, botId);
            if (!stored.some(item => item.id === messageId)) {
                commit(botId, [...stored, { id: messageId, role: 'assistant', content: text, ack: true }]);
                return;
            }
            const next = stored.map(item => item.id === messageId && (item.content !== text || item.pending) ? { ...item, content: text, pending: false } : item);
            commit(botId, next);
            // A failed run first stays pending while its persona line is written.
            // Once that line lands in the durable transcript the delivery really
            // is visible, so this is the point where Hub may retire it.
            const settled = next.find(item => item.id === messageId);
            if (settled?.runId && settled.pending !== true) {
                confirmDesktopBotDeliveryIfPersisted(ownerId, botId, settled.requestId || '', settled.runId);
            }
        });
    };
    noteQueuedRef.current = (botId: string) => {
        const owner = userIdRef.current;
        const stored = transcriptForBot(owner, botId);
        // One wait line per message: Hub may report the same refusal more
        // than once while it retries.
        for (let i = stored.length - 1; i >= 0; i--) {
            if (stored[i].role === 'user') break;
            if (stored[i].ack && !stored[i].pending) return;
        }
        const id = messageID();
        const fallback = desktopBotVariedFallback('queued', langRef.current, desktopBotQueuedSentence(langRef.current), desktopBotRecentChat(owner, botId));
        upgradeLine(owner, botId, id, 'queued', fallback);
    };
    // The model writes the identity. A single hyphen withdraws it. The stored
    // text is what the next understanding call reads, not a phrase list.
    const keepPersona = (owner: string, botId: string, raw: string) => {
        const text = raw.trim();
        if (!text) return;
        if (text === '-') forgetBotPersona(owner, botId);
        else saveBotPersona(owner, botId, text);
        if (userIdRef.current !== owner) return;
        setPersonaByBot(prev => {
            if (text === '-') {
                if (!prev[botId]) return prev;
                const next = { ...prev };
                delete next[botId];
                return next;
            }
            if (prev[botId] === text) return prev;
            return { ...prev, [botId]: text };
        });
    };
    // The live poll is the keyboard. A stored handoff flag that outlives it
    // keeps 登录完成 on screen and tells the person to type into a view-only frame.
    // Another job of this bot is still running after the keyboard was handed
    // over. A quiet desktop poll from that job is not the login ending.
    const handoffHeldBesideSibling = (botId: string) => {
        if (!transcriptForBot(userId, botId).some(item => messageHoldsTheComputer(item))) return false;
        let live = 0;
        for (const value of pendingRef.current.values()) {
            if (value.botId === botId && !value.settled && value.admitted) live += 1;
        }
        return live > 1;
    };
    const clearStoredHandoff = (botId: string) => {
        const stored = transcriptForBot(userId, botId);
        if (!stored.some(item => messageHoldsTheComputer(item) || messageNeedsComputerTakeover(item))) return;
        commit(botId, stored.map(item => (
            item.pending ? item : messageHoldsTheComputer(item) || messageNeedsComputerTakeover(item) ? clearMessageHandoff(item) : item
        )));
        // The keyboard is back, so a message that was waiting out this handoff
        // can run. drainIfIdle no-ops while this bot is still in a turn.
        drainIfIdle(botId);
    };

    // The desktop panel follows the user's intent. 'auto' is set by live events
    // so the stage stops flashing away, 'user' by the identity chip / 接管, and
    // 'off' by 收起. An auto event never reopens a panel the person collapsed —
    // only a keyboard-holding handoff (登录/接管) is an attention request that
    // forces its way back, and a takeover click always opens it explicitly.
    const openPanel = (botId: string, state: Exclude<DesktopPanelState, undefined>, force = false) => {
        setDesktopPanels(prev => {
            const current = prev[botId];
            if (current === 'user' && state === 'auto') return prev;
            if (!force && state === 'auto' && current === 'off') return prev;
            if (current === state) return prev;
            return { ...prev, [botId]: state };
        });
    };
    const botSkipsComputer = (botId: string) => desktopModeOf(botsRef.current.find(item => item.id === botId)?.desktopMode) === 'none';
    const showComputer = (botId: string) => {
        if (botSkipsComputer(botId)) return;
        setSectionByBot(prev => prev[botId] === 'computer' ? prev : { ...prev, [botId]: 'computer' });
    };
    const closePanel = (botId: string) => {
        setDesktopPanels(prev => {
            if (prev[botId] === 'off') return prev;
            return { ...prev, [botId]: 'off' };
        });
        setTakeoverByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        setTakeoverHoldByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
    };
    const clearLiveFlags = (botId: string) => {
        setLiveDesktop(prev => {
            const existing = prev[botId];
            if (!existing || (!existing.userControl && !existing.attentionReason)) return prev;
            return { ...prev, [botId]: { ...existing, userControl: false, attentionReason: '' } };
        });
    };
    // turnStartedAt is the start of the turn this report belongs to; 0 for a
    // desktop-wide watch. Returns true when the report is the episode the
    // person already gave back and must not be applied. Callers that zero a
    // held report must not feed the zeros back here.
    const turnStartOf = (botId: string, requestId: string, messageId = '') => {
        if (messageId) return botMessageStartedAt(messageId);
        if (!requestId) return 0;
        const item = transcriptForBot(userId, botId).find(message => message.requestId === requestId);
        return item ? botMessageStartedAt(item.id) : 0;
    };
    const suppressReturnedHandoff = (botId: string, report: HandoffReport) => {
        const closed = returnedHandoffFor(botId);
        if (!closed) {
            if (handoffClosedRef.current[botId]) delete handoffClosedRef.current[botId];
            return false;
        }
        const verdict = returnedHandoffVerdict(closed, report);
        if (verdict === 'hold') return true;
        if (verdict === 'end') forgetReturnedHandoff(botId);
        return false;
    };
    // One return per episode. False when this bot's return is already live:
    // the caller must not start a second continuation.
    const rememberReturnedHandoff = (botId: string) => {
        if (!botId || returnedHandoffFor(botId)) return false;
        let reason = String(liveRef.current[botId]?.attentionReason || '').trim();
        if (!reason) {
            const items = transcriptForBot(userId, botId);
            for (let i = items.length - 1; i >= 0; i--) {
                const itemReason = String(items[i]?.attentionReason || '').trim();
                if (items[i] && messageHoldsTheComputer(items[i])) {
                    reason = itemReason;
                    break;
                }
            }
        }
        handoffClosedRef.current[botId] = { at: Date.now(), reason };
        setHandoffEpoch(value => value + 1);
        window.setTimeout(() => setHandoffEpoch(value => value + 1), RETURNED_HANDOFF_GRACE_MS + 100);
        return true;
    };
    const forgetReturnedHandoff = (botId: string) => {
        if (!handoffClosedRef.current[botId]) return;
        delete handoffClosedRef.current[botId];
        setHandoffEpoch(value => value + 1);
    };
    const syncLive = (botId: string, view: { url?: string; userControl?: boolean; attentionReason?: string } | null | undefined) => {
        if (view === null || view === undefined) return;
        const url = String(view.url || '');
        if (!url) return;
        const userControl = view.userControl === true;
        const attentionReason = view.attentionReason || '';
        setLiveDesktop(prev => {
            const existing = prev[botId];
            if (existing && existing.url === url && existing.userControl === userControl && existing.attentionReason === attentionReason) return prev;
            return { ...prev, [botId]: { url, userControl, attentionReason } };
        });
    };
    // The bubble must follow the reason that arrives late. The Hub learns
    // the attention class when the run reply settles, a few seconds after the
    // desktop was held, so the first report of a handoff often carries no
    // reason at all (2026-12-05: a payment handoff read as "stuck" for nine
    // seconds). A reason that arrives later replaces the generic line; a
    // bubble the person dismissed stays dismissed, and a bubble that already
    // has a reason keeps it.
    const fillHandoffReason = (botId: string, rawReason: string, url: string) => {
        if (!rawReason) return;
        // The notice keeps the raw class: the line is resolved when it is
        // rendered, so it follows the language the person reads it in.
        setHandoffNotice(prev => {
            if (!prev || prev.botId !== botId) return prev;
            if (prev.reason.trim()) return prev;
            return { ...prev, reason: rawReason, url: url || prev.url };
        });
    };
    // forgetHandoff drops this bot's handoff attention. The page keeps one
    // notice (not a per-bot map), so forgetting is clearing that bot's row.
    const forgetHandoff = (botId: string) => {
        setHandoffNotice(prev => prev?.botId === botId ? null : prev);
    };
    // A URL by itself never opens the stage. Force-open is the rising edge of
    // one handoff. While that handoff is latched, a collapsed panel ignores
    // the same keyboard report and does not write the live flags back.
    const applyScreen = (botId: string, screen: ScreenEvent, requestId = '', messageId = '') => {
        if (!botId || botSkipsComputer(botId)) return;
        if (suppressReturnedHandoff(botId, { reason: screen.reason || '', userControl: screen.userControl, reported: screen.reported, turnStartedAt: turnStartOf(botId, requestId, messageId) })) return;
        const foreignQuiet = requestId !== '' && latchRequestRef.current[botId] !== undefined && latchRequestRef.current[botId] !== '' && requestId !== latchRequestRef.current[botId] && handoffHeldBesideSibling(botId);
        // This run's picture ended. Another job of this bot may still be on
        // the same desktop, so the stage stays until that job is done too.
        const anotherAdmittedTurn = requestId === ''
            ? false
            : [...pendingRef.current.entries()].some(([key, value]) => value.botId === botId && !value.settled && value.admitted && key !== requestId);
        if (screen.cleared) {
            if (foreignQuiet || anotherAdmittedTurn) return;
            latchRef.current[botId] = false;
            delete latchRequestRef.current[botId];
            forgetHandoff(botId);
            setLiveDesktop(prev => prev[botId] ? { ...prev, [botId]: undefined } : prev);
            setDesktopPanels(prev => prev[botId] === 'user' ? prev : { ...prev, [botId]: 'off' });
            setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            return;
        }
        const attention = screen.userControl || screen.reason !== '';
        const latched = latchRef.current[botId] === true;
        if (screen.reported && !screen.userControl && screen.reason === '') {
            if (foreignQuiet) return;
            // Hub says this bot is not waiting. The notice follows that
            // report even when this page never latched the handoff itself.
            forgetHandoff(botId);
            if (!latched) return;
            latchRef.current[botId] = false;
            delete latchRequestRef.current[botId];
            const panel = panelsRef.current[botId];
            if (panel === 'auto' || panel === 'user') {
                const url = screen.url || liveRef.current[botId]?.url || '';
                if (url) syncLive(botId, { url, userControl: false, attentionReason: '' });
                else clearLiveFlags(botId);
            }
            clearStoredHandoff(botId);
            return;
        }
        if (!attention) return;
        const panel = panelsRef.current[botId];
        if (!latched) {
            latchRef.current[botId] = true;
            if (requestId) latchRequestRef.current[botId] = requestId;
            syncLive(botId, { url: screen.url || liveRef.current[botId]?.url || '', userControl: screen.userControl, attentionReason: screen.reason });
            const rawReason = screen.reason;
            // The notice keeps the raw class: the line is resolved when it is
            // rendered, so it follows the language the person reads it in.
            setHandoffNotice({ botId, reason: rawReason, url: screen.url });
            // The runtime's own reason is a fact, not the line to show.
            // A machine code already has a sentence; do not leave the code on screen.
            if (screen.reason && !isMachineAttention(rawReason)) {
                const owner = userIdRef.current;
                const raw = rawReason;
                void desktopBotLine('status_notice', {
                    lang: langRef.current,
                    persona: personaForBot(owner, botId),
                    recent: recentChat(owner, botId),
                    status: { takeover: screen.userControl ? 'person has the desktop' : 'bot needs the person on the desktop', stop_reason: raw },
                }, raw).then(line => {
                    if (userIdRef.current !== owner || !line || line === raw) return;
                    setHandoffNotice(prev => prev?.botId === botId && prev.reason === raw ? { ...prev, reason: line } : prev);
                });
            }
            openPanel(botId, 'auto', true);
            showComputer(botId);
            setRetryByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            return;
        }
        if (panel === 'auto' || panel === 'user') {
            syncLive(botId, { url: screen.url || liveRef.current[botId]?.url || '', userControl: screen.userControl, attentionReason: screen.reason });
        }
        // The attention class can land after the latch: the notice follows
        // the reason that comes later, or the person keeps a vague line for a
        // handoff that names a payment or a login step.
        fillHandoffReason(botId, screen.reason, screen.url);
    };

    useEffect(() => {
        bindDesktopBotResultStore();
    }, []);

    // The watch hold stays for as long as the stage is on screen, including
    // while the picture is still coming up. Two missed polls show the retry
    // card. They do not release the hold or stop asking: a desktop that was
    // just restarted answers a later poll, and releasing here would stop it.
    // Hiding the stage releases the hold. Switching to another bot whose
    // stage is already open does not: both bots share one desktop.
    // Nothing here resends the task.
    useEffect(() => {
        if (!selectedId || !showDesktop || selectedNoComputer) return;
        const botId = selectedId;
        const epoch = takeDesktopWatchEpoch();
        watchEpochByBot.current[botId] = epoch;
        stageEpoch.current = epoch;
        let alive = true;
        let pending = false;
        watchMisses.current[botId] = 0;
        const fail = () => {
            if (!alive) return;
            const misses = (watchMisses.current[botId] || 0) + 1;
            watchMisses.current[botId] = misses;
            if (misses < 2) return;
            // Drop this bot's picture. Another bot showing the same address is
            // the shared desktop, and leaving that copy up hides the retry.
            // A different address is that bot's own display and stays.
            setLiveDesktop(prev => {
                const dead = prev[botId];
                if (!dead && !(botId in prev)) return prev;
                const next = { ...prev };
                delete next[botId];
                const url = dead?.url || '';
                if (url) {
                    for (const [id, view] of Object.entries(next)) {
                        if (view?.url === url) delete next[id];
                    }
                }
                return next;
            });
            setTakeoverByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            setTakeoverHoldByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            setSectionByBot(prev => prev[botId] === 'computer' ? prev : { ...prev, [botId]: 'computer' });
            setRetryByBot(prev => ({ ...prev, [botId]: true }));
        };
        const tick = async () => {
            // One poll at a time. A new call every few seconds used to stack
            // starts, and each one was canceled before the desktop was up.
            if (pending) return;
            pending = true;
            try {
                const requestedAt = Date.now();
                const seq = pictureSeq.current[botId] || 0;
                const view = await WatchDesktopBot(botId, epoch);
                if (!alive) return;
                const picture = pictureFromWatch(view);
                const decision = applyWatchResult(seq, pictureSeq.current[botId] || 0, picture.state, wakeArm.current[botId]);
                if (decision !== 'apply') return;
                setDesktopStateByBot(prev => prev[botId] === picture.state ? prev : { ...prev, [botId]: picture.state });
                if (picture.state === 'running' && wakeArm.current[botId] === seq) delete wakeArm.current[botId];
                if (picture.state === 'unavailable') {
                    watchMisses.current[botId] = 0;
                    setAsleepByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                    setRetryByBot(prev => prev[botId] ? prev : { ...prev, [botId]: true });
                    setLiveDesktop(prev => {
                        if (!(botId in prev)) return prev;
                        const next = { ...prev };
                        delete next[botId];
                        return next;
                    });
                    setScreenByBot(prev => {
                        const existing = prev[botId];
                        if (!existing?.url) return prev;
                        return { ...prev, [botId]: { ...existing, url: '' } };
                    });
                    // The device is not up: its own address is dead too.
                    forgetAndroidDevice(botId);
                    return;
                }
                if (picture.state !== 'running' || (!picture.url && !picture.android)) {
                    // A typed state that is not running has no frame. An old
                    // Hub omits desktop_state; pictureFromWatch already turned
                    // its page into running. A phone or tablet watch answers
                    // running with no page by contract: its viewer polls
                    // frames, so this must not blank the screen. Do not start
                    // the desktop.
                    watchMisses.current[botId] = 0;
                    setRetryByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                    setLiveDesktop(prev => {
                        if (!(botId in prev)) return prev;
                        const next = { ...prev };
                        delete next[botId];
                        return next;
                    });
                    setScreenByBot(prev => {
                        const existing = prev[botId];
                        if (!existing?.url) return prev;
                        return { ...prev, [botId]: { ...existing, url: '' } };
                    });
                    // The screen is not running: the device's own address
                    // would point at a picture that is gone.
                    forgetAndroidDevice(botId);
                    setAsleepByBot(prev => {
                        const down = picture.state === 'asleep' || picture.state === 'display_stopped';
                        if (!!prev[botId] === down) return prev;
                        return { ...prev, [botId]: down };
                    });
                    return;
                }
                const url = picture.url;
                setAsleepByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                watchMisses.current[botId] = 0;
                setRetryByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                const panel = panelsRef.current[botId];
                if (panel !== 'auto' && panel !== 'user') return;
                let userControl = view?.user_control === true;
                let reason = String(view?.attention_reason || '');
                const collabViewers = Array.isArray((view as { active_collab_desktops?: ActiveCollabDesktopViewer[] } | null)?.active_collab_desktops)
                    ? ((view as { active_collab_desktops?: ActiveCollabDesktopViewer[] }).active_collab_desktops || [])
                    : [];
                setCollabViewersByBot(prev => {
                    const existing = prev[botId] || [];
                    if (existing.length === 0 && collabViewers.length === 0) return prev;
                    return { ...prev, [botId]: collabViewers };
                });
                const scanReason = String(view?.scan_reason || '').trim();
                const scanDirection = String(view?.scan_direction || '').trim();
                if (scanReason && (scanDirection === 'to_android' || scanDirection === 'to_gui')) {
                    const scanID = `watch_${botId}_${scanDirection}_${scanReason}`;
                    if (openedScan.current !== scanID) {
                        openedScan.current = scanID;
                        window.dispatchEvent(new CustomEvent('maclaw-android-qr-scan', {
                            detail: { id: scanID, bot_id: botId, reason: scanReason, direction: scanDirection },
                        }));
                    }
                } else {
                    openedScan.current = '';
                }
                // onto the new turn. Zeroing here is local: it is not the quiet
                // report that ends the handoff.
                if (suppressReturnedHandoff(botId, { reason, userControl, reported: true })) {
                    userControl = false;
                    reason = '';
                }
                // A poll that left before a turn started still describes the previous
                // keyboard. Skip bubbles that started after it left. Only when
                // every live bubble is newer is the report the previous keyboard.
                // An older job beside a newer one keeps the login this poll saw.
                if (userControl || reason !== '') {
                    const stored = transcriptForBot(userId, botId);
                    let newerThanPoll = false;
                    let covered = false;
                    for (let i = stored.length - 1; i >= 0; i--) {
                        const message = stored[i];
                        if (message.role !== 'assistant' || !message.pending || pendingReplyIsStale(message)) continue;
                        const started = botMessageStartedAt(message.id);
                        if (started > requestedAt) {
                            newerThanPoll = true;
                            continue;
                        }
                        if (!messageHoldsTheComputer(message)) {
                            commit(botId, stored.map(item => item.id === message.id ? {
                                ...item,
                                handoffUrl: url || item.handoffUrl,
                                userControl,
                                attentionReason: reason,
                                handoffResolved: false,
                            } : item));
                        }
                        covered = true;
                        break;
                    }
                    if (newerThanPoll && !covered) {
                        userControl = false;
                        reason = '';
                    }
                }
                const attention = userControl || reason !== '';
                // A poll that first reports a handoff has to show 电脑. Latch
                // that presentation so later polls do not pull the user back
                // off 详情. A quiet poll means this handoff ended: drop the
                // latch and the login prompt together. The next true is a new handoff.
                if (!attention && latchRef.current[botId] && !handoffHeldBesideSibling(botId)) {
                    latchRef.current[botId] = false;
                    delete latchRequestRef.current[botId];
                    clearStoredHandoff(botId);
                }
                if (attention && !latchRef.current[botId]) {
                    latchRef.current[botId] = true;
                    showComputer(botId);
                }
                syncLive(botId, { url, userControl, attentionReason: reason });
                // A poll can be the only report that carries the reason, so it
                // fills the bubble in too.
                fillHandoffReason(botId, reason, url);
                if (typeof view?.input_granted === 'boolean' && controlHeldRef.current[botId] && view.input_granted === false && watchMayRevokeGrant(requestedAt, controlClaimedAtRef.current[botId] || 0)) {
                    controlHeldRef.current[botId] = false;
                    if (controlLeaseBotRef.current === botId) controlLeaseBotRef.current = '';
                    setControlGrantedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                }
                if (view?.desktop_mode === 'isolated' || view?.desktop_mode === 'shared') {
                    const mode = desktopModeOf(view.desktop_mode);
                    // A phone or tablet has no page at all: its picture is
                    // the polled frame of that device. A page address here
                    // would be another screen (the owner's shared desktop),
                    // and the tablet lane would show it instead of the
                    // device.
                    const android = isAndroidDesktopType(view?.desktop_type);
                    if (android) {
                        // The watch names this bot's own device, and nothing
                        // else does. Hub answers an android watch with no
                        // page at all — an adb serial must never travel as
                        // novnc_url — so this is empty today and the lane
                        // runs on the polled frame.
                        setAndroidDeviceByBot(prev => (prev[botId] === (url || '') ? prev : { ...prev, [botId]: url || '' }));
                    }
                    setScreenByBot(prev => {
                        const existing = prev[botId];
                        if (android) {
                            // The shared-screen book keeps the mode only. A
                            // phone or tablet has no page, and the address
                            // that would land here is the owner's desktop.
                            if (existing && existing.mode === mode && !existing.url) return prev;
                            return { ...prev, [botId]: { url: '', mode } };
                        }
                        if (existing && existing.mode === mode && (existing.url === url || !url)) return prev;
                        return { ...prev, [botId]: { url: url || existing?.url || '', mode } };
                    });
                }
            } catch {
                fail();
            } finally {
                pending = false;
            }
        };
        watchKickRef.current[botId] = () => { void tick(); };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, DESKTOP_BOT_WATCH_INTERVAL_MS);
        return () => {
            alive = false;
            delete watchKickRef.current[botId];
            window.clearInterval(timer);
            // Defer the release one microtask. Switching to another bot whose
            // stage is already open installs the next generation first, and
            // that generation keeps the shared desktop. A real close does not
            // install one, so this release still stops the desktop.
            const released = epoch;
            // This commit already decided the stage is gone. Drop the handoff
            // now, before a login event in the same turn paints it again.
            // Waiting for the release below wipes that newer picture.
            if (!stageShownRef.current) {
                setLiveDesktop(prev => Object.keys(prev).length === 0 ? prev : {});
                setRetryByBot(prev => Object.keys(prev).length === 0 ? prev : {});
            }
            queueMicrotask(() => {
                if (stageEpoch.current !== released) return;
                void ReleaseDesktopBotWatch(botId, released).catch(() => undefined);
            });
        };
    }, [selectedId, showDesktop, selectedNoComputer]);

    // A framed viewer may post "disconnect" when its WebSocket closes
    // (the h264 player is in-document now and reports via onDisconnect;
    // this only matters for a framed viewer that keeps the convention).
    // The player reconnects on its own, so this does not unmount the iframe
    // and does not decide the desktop is asleep. It re-checks the watch for
    // the bot this frame is showing, and only a message from that frame.
    useEffect(() => {
        const onMessage = (ev: MessageEvent) => {
            const frame = handoffRef.current?.contentWindow ?? null;
            const botId = disconnectBot(frame, ev.source, ev.data, frameBotRef.current);
            if (!botId) return;
            watchKickRef.current[botId]?.();
        };
        window.addEventListener('message', onMessage);
        return () => window.removeEventListener('message', onMessage);
    }, []);

    const botScreenKey = bots.filter(bot => desktopModeOf(bot.desktopMode) !== 'none').map(bot => bot.id).join('\n');
    useEffect(() => {
        if (!showDesktop || !botScreenKey) return;
        let alive = true;
        const ids = botScreenKey.split('\n');
        void (async () => {
            const loaded = await Promise.all(ids.map(async id => {
                try {
                    // A phone or tablet has no page: this route answers with
                    // the owner's shared desktop, which is not that device.
                    // Its picture is the polled frame of the device itself.
                    if (isAndroidDesktopType(botsRef.current.find(item => item.id === id)?.desktopType)) return null;
                    const view = await GetDesktopBotScreen(id) as { novnc_url?: string; desktop_mode?: string } | undefined;
                    const saved = desktopModeOf(botsRef.current.find(item => item.id === id)?.desktopMode);
                    return [id, { url: await desktopPictureURL(view), mode: view?.desktop_mode ? desktopModeOf(view.desktop_mode) : saved }] as const;
                } catch {
                    return null;
                }
            }));
            if (!alive) return;
            setScreenByBot(prev => {
                let changed = false;
                const next = { ...prev };
                for (const item of loaded) {
                    if (!item) continue;
                    const [id, screen] = item;
                    // A watch that already published an address is newer than this
                    // list read. Letting the list win swaps in a stale token.
                    const url = next[id]?.url || screen.url;
                    if (next[id]?.url === url && next[id]?.mode === screen.mode) continue;
                    next[id] = { url, mode: screen.mode };
                    changed = true;
                }
                return changed ? next : prev;
            });
        })();
        return () => { alive = false; };
    }, [showDesktop, botScreenKey]);

    // GET does not start noVNC. Hold a display the chat bot's poll is not
    // already holding. A second epoch on the shared owner display would
    // replace that poll and drop the picture.
    useEffect(() => {
        if (!showDesktop || !holdBotId) return;
        const botId = holdBotId;
        const epoch = takeDesktopWatchEpoch();
        let alive = true;
        let pending = false;
        const tick = async () => {
            // Same rule as the chat bot's poll: a hold that is still opening
            // must not be joined by another start.
            if (pending) return;
            pending = true;
            try {
                const seq = pictureSeq.current[botId] || 0;
                const view = await WatchDesktopBot(botId, epoch);
                if (!alive) return;
                const picture = pictureFromWatch(view);
                const decision = applyWatchResult(seq, pictureSeq.current[botId] || 0, picture.state, wakeArm.current[botId]);
                if (decision !== 'apply') return;
                setDesktopStateByBot(prev => prev[botId] === picture.state ? prev : { ...prev, [botId]: picture.state });
                if (picture.state === 'running' && wakeArm.current[botId] === seq) delete wakeArm.current[botId];
                const url = picture.state === 'running' ? picture.url : '';
                const holdScanReason = String(view?.scan_reason || '').trim();
                const holdScanDirection = String(view?.scan_direction || '').trim();
                if (holdScanReason && (holdScanDirection === 'to_android' || holdScanDirection === 'to_gui')) {
                    const scanID = `watch_${botId}_${holdScanDirection}_${holdScanReason}`;
                    if (openedScan.current !== scanID) {
                        openedScan.current = scanID;
                        window.dispatchEvent(new CustomEvent('maclaw-android-qr-scan', {
                            detail: { id: scanID, bot_id: botId, reason: holdScanReason, direction: holdScanDirection },
                        }));
                    }
                }
                const down = picture.state === 'asleep' || picture.state === 'display_stopped';
                setAsleepByBot(prev => {
                    if (!!prev[botId] === down) return prev;
                    return { ...prev, [botId]: down };
                });
                setScreenByBot(prev => {
                    const existing = prev[botId];
                    const next = {
                        url,
                        mode: view?.desktop_mode ? desktopModeOf(view.desktop_mode) : (existing?.mode || desktopModeOf(botsRef.current.find(item => item.id === botId)?.desktopMode)),
                    };
                    if (existing && existing.url === next.url && existing.mode === next.mode) return prev;
                    return { ...prev, [botId]: next };
                });
            } catch {
                // The last picture stays up while this display is still starting.
            } finally {
                pending = false;
            }
        };
        watchKickRef.current[botId] = () => { void tick(); };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, DESKTOP_BOT_WATCH_INTERVAL_MS);
        return () => {
            alive = false;
            delete watchKickRef.current[botId];
            window.clearInterval(timer);
            void ReleaseDesktopBotWatch(botId, epoch).catch(() => undefined);
        };
    }, [showDesktop, holdBotId]);

    useEffect(() => {
        if (!screenExpanded || !selectedId) return;
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key !== 'Escape') return;
            const target = event.target;
            if (target instanceof HTMLElement && target.closest('input, textarea, [contenteditable="true"]')) return;
            event.preventDefault();
            pendingFitFocus.current = 'expand';
            setScreenExpandedByBot(prev => prev[selectedId] ? { ...prev, [selectedId]: false } : prev);
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [screenExpanded, selectedId]);

    useEffect(() => {
        const which = pendingFitFocus.current;
        if (!which) return;
        pendingFitFocus.current = null;
        const node = which === 'restore' ? restoreBtnRef.current : expandBtnRef.current;
        node?.focus({ preventScroll: true });
    }, [screenExpanded]);

    // The stage covers the window. Leave the chat, list, and panel controls
    // out of tab order and hit testing until the picture returns to the column.
    useEffect(() => {
        const stage = stageRef.current;
        if ((!screenExpanded && !takeover) || !stage) return;
        const touched: HTMLElement[] = [];
        let node: HTMLElement | null = stage;
        while (node && node !== document.body) {
            const parent: HTMLElement | null = node.parentElement;
            if (!parent) break;
            for (const sibling of parent.children) {
                if (sibling === node || !(sibling instanceof HTMLElement) || sibling.inert) continue;
                sibling.inert = true;
                touched.push(sibling);
            }
            node = parent;
        }
        return () => {
            for (const element of touched) element.inert = false;
        };
    }, [screenExpanded, takeover, desktopUrl]);

    // This bot starting a drive takes its own keyboard back. A takeover on
    // another bot stays, because that desktop is a different one. A hold is
    // a handoff this bot already asked for, so a still-open run does not
    // clear it.
    useEffect(() => {
        setTakeoverByBot(prev => {
            const next = { ...prev };
            let changed = false;
            for (const id of Object.keys(next)) {
                if (next[id] && !takeoverHoldByBot[id] && botUsingDesktop(id)) {
                    next[id] = false;
                    changed = true;
                }
            }
            return changed ? next : prev;
        });
    }, [takeoverHoldByBot, desktopBusyByBot, desktopRunByBot, bots, messagesByBot, liveDesktop]);

    useEffect(() => {
        const handler = (payload: unknown) => {
            let data: Record<string, unknown>;
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            } catch {
                return;
            }
            const botId = String(data.bot_id || data.BotID || '').trim();
            if (!botId) return;
            const owner = String(data.owner_id || data.OwnerID || '').trim();
            if (owner && owner !== userIdRef.current) return;
            if ('run_driving' in data || 'RunDriving' in data) {
                runEpochRef.current += 1;
                const driving = data.run_driving === true || data.RunDriving === true;
                const countRaw = Number(data.run_count ?? data.RunCount ?? 0);
                const count = driving ? Math.max(1, Number.isFinite(countRaw) ? Math.floor(countRaw) : 1) : 0;
                const prev = desktopRunByBotRef.current;
                let next = prev;
                if (driving) {
                    drivingSinceRef.current[botId] = Date.now();
                    if (prev[botId] !== count) next = { ...prev, [botId]: count };
                } else if (prev[botId]) {
                    next = { ...prev };
                    delete next[botId];
                }
                if (next !== prev) {
                    desktopRunByBotRef.current = next;
                    setDesktopRunByBot(next);
                }
                // A run ending frees a slot: drain when none drive, or when
                // fewer drive than before (below the cap a queued job can go).
                if (next !== prev && (!driving || count < (prev[botId] || 0))) drainAllDeskRef.current();
                if (!('busy' in data) && !('Busy' in data) && !('count' in data) && !('Count' in data)) return;
            }
            const seq = Number(data.seq || data.Seq || 0);
            if (seq > 0 && seq < busySeqRef.current) return;
            const countRaw = data.count ?? data.Count;
            const absolute = seq > 0 && countRaw !== undefined && countRaw !== null && Number.isFinite(Number(countRaw));
            if (seq > 0) {
                busySeqRef.current = seq;
                busyFloorRef.current = seq;
            } else {
                busyFloorRef.current = Math.max(busyFloorRef.current, busySeqRef.current + 1);
            }
            if (absolute) {
                const count = Math.max(0, Number(countRaw));
                setDesktopBusyByBot(prev => {
                    if (count <= 0) {
                        if (!(botId in prev)) return prev;
                        const next = { ...prev };
                        delete next[botId];
                        return next;
                    }
                    if (prev[botId] === count) return prev;
                    return { ...prev, [botId]: count };
                });
                return;
            }
            const busy = data.busy === true || data.Busy === true;
            setDesktopBusyByBot(prev => {
                const count = Math.max(0, (prev[botId] || 0) + (busy ? 1 : -1));
                if (count === (prev[botId] || 0)) return prev;
                if (count === 0) {
                    if (!(botId in prev)) return prev;
                    const next = { ...prev };
                    delete next[botId];
                    return next;
                }
                return { ...prev, [botId]: count };
            });
        };
        const off = EventsOn('desktop-bot-busy', handler);
        return () => { if (typeof off === 'function') off(); };
    }, []);

    // The step the desktop run is in. Empty clears back to the fallback
    // sentence, but only for the run that wrote the step: a second job of
    // this bot keeps the step it reported. A phrase that is not a real step
    // is ignored, so the previous step stays. Asking another bot is a
    // separate label and wins over this.
    useEffect(() => {
        const handler = (payload: unknown) => {
            let data: Record<string, unknown>;
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            } catch {
                return;
            }
            if (!data || typeof data !== 'object') return;
            const botId = String(data.bot_id || data.BotID || '').trim();
            if (!botId) return;
            const runId = String(data.run_id || data.RunID || '').trim();
            const raw = String(data.activity ?? data.Activity ?? '');
            const activity = raw.trim() ? desktopBotActivityText(raw) : '';
            // A real desktop step outranks the "still reading" mark left by
            // a pending first reply: the working line should name the step.
            if (activity) markUnderstanding(botId, false);
            setActivityByBot(prev => {
                if (raw.trim() && !activity) return prev;
                return applyRunScopedText(prev, botId, runId, activity, (text, id, closed, current) => ({
                    text,
                    runId: id,
                    closed,
                    at: text ? Date.now() : current?.at,
                }));
            });
        };
        const off = EventsOn('desktop-bot-activity', handler);
        return () => { if (typeof off === 'function') off(); };
    }, []);

    useEffect(() => {
        const handler = (payload: unknown) => {
            let data: Record<string, unknown>;
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            } catch {
                return;
            }
            if (!data || typeof data !== 'object') return;
            const botId = String(data.bot_id || '').trim();
            if (!botId) return;
            const runId = String(data.run_id || '').trim();
            const line = String(data.status_line || '').replace(/\s+/g, ' ').trim().slice(0, 300);
            setStatusByBot(prev => applyBotStatusLine(prev, botId, runId, line));
        };
        const off = EventsOn('desktop-bot-status', handler);
        const processHandler = (payload: unknown) => {
            let data: Record<string, unknown>;
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            } catch {
                return;
            }
            const botId = String(data?.bot_id || '').trim();
            const runId = String(data?.run_id || '').trim();
            const lines = Array.isArray(data?.process) ? data.process.map(item => String(item || '').trim()).filter(Boolean) : [];
            if (!botId || !lines.length) return;
            setProcessByBot(prev => applyBotProcessLines(prev, botId, runId, lines));
        };
        const offProcess = EventsOn('desktop-bot-process', processHandler);
        return () => {
            if (typeof off === 'function') off();
            if (typeof offProcess === 'function') offProcess();
        };
    }, []);

    // A send that Hub refused is still the pending bubble. This line is only
    // the wait. The result that arrives later still settles that bubble.
    useEffect(() => {
        const handler = (payload: unknown) => {
            let data: Record<string, unknown>;
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            } catch {
                return;
            }
            if (data.waiting !== true && data.Waiting !== true) return;
            const botId = String(data.bot_id || data.BotID || '').trim();
            if (!botId) return;
            noteQueuedRef.current(botId);
        };
        const off = EventsOn('desktop-bot-queued', handler);
        return () => { if (typeof off === 'function') off(); };
    }, []);

    useEffect(() => {
        let cancelled = false;
        const seenRuns = runEpochRef.current;
        void GetDesktopBotBusy(userId).then(view => {
            if (cancelled || userIdRef.current !== userId) return;
            const seq = Number(view?.seq || 0);
            if (seq >= busyFloorRef.current) {
                busySeqRef.current = Math.max(busySeqRef.current, seq);
                busyFloorRef.current = busySeqRef.current;
                const next: Record<string, number> = {};
                for (const mark of view?.marks || []) {
                    const id = String(mark?.bot_id || '').trim();
                    const count = Number(mark?.count || 0);
                    if (!id || count <= 0) continue;
                    next[id] = count;
                }
                setDesktopBusyByBot(next);
            }
            if (runEpochRef.current === seenRuns) {
                const runs: Record<string, number> = {};
                for (const id of view?.runs || []) {
                    const botId = String(id || '').trim();
                    if (botId) runs[botId] = Math.max(1, Number(view?.run_counts?.[botId] || 0));
                }
                desktopRunByBotRef.current = runs;
                setDesktopRunByBot(runs);
            }
        }).catch(() => undefined);
        return () => { cancelled = true; };
    }, [userId]);

    // noVNC latches viewOnly for the life of that document. Focusing after load
    // is what puts the keyboard in the new page; a secret box keeps the focus.
    useEffect(() => {
        if (!takeover) return;
        const frame = handoffRef.current;
        if (!frame) return;
        const focusFrame = () => {
            if (secretOpenRef.current) return;
            try {
                frame.focus({ preventScroll: true });
            } catch {
                frame.focus();
            }
        };
        frame.addEventListener('load', focusFrame);
        return () => frame.removeEventListener('load', focusFrame);
    }, [takeover, desktopUrl, streamHidden]);

    useEffect(() => {
        const gen = ++loadGen.current;
        // Taken before the request leaves. A badge saved while the list is out
        // is newer than the colors in the response.
        const lookRevAtList = captureBotLookRevisions(userId);
        // The previous account's confirm must not keep this account's delete locked.
        removeLock.current = 0;
        setBots([]);
        setDesktopNodes([]);
        setSelectedId('');
        setEditBot(null);
        setEditSaving(false);
        setEditNotice('');
        updateMessagesByBot({});
        setPersonaByBot(personasForUser(userId));
        setOnboardingByBot({});
        commandByBotRef.current = {};
        setCommandDraftEpoch(epoch => epoch + 1);
        setDesktopPanels({});
        setSectionByBot({});
        setLiveDesktop({});
        setTakeoverByBot({});
        setTakeoverHoldByBot({});
        setDesktopBusyByBot({});
        desktopRunByBotRef.current = {};
        setDesktopRunByBot({});
        setScreenExpandedByBot({});
        setSecretPrompt(null);
        setSecretDraft('');
        setRetryByBot({});
        latchRef.current = {};
        secretHandled.current = new Set();
        pendingBots.current = [];
        hiddenBotIds.current = new Set();
        renamedBots.current = new Map();
        setListNotice('');
        setListFailed(false);
        const mergeListed = (server: DesktopBot[]) => {
            const hidden = hiddenBotIds.current;
            const renamed = renamedBots.current;
            const merged = server.filter(bot => !hidden.has(bot.id)).map(bot => {
                const edit = renamed.get(bot.id);
                return edit ? { ...bot, title: edit.title, description: edit.description } : bot;
            });
            for (const bot of pendingBots.current) {
                if (!hidden.has(bot.id) && !merged.some(item => item.id === bot.id)) merged.push(bot);
            }
            pendingBots.current = pendingBots.current.filter(bot => !server.some(item => item.id === bot.id) && !hidden.has(bot.id));
            return merged;
        };
        ListDesktopBots().then(items => {
            if (gen !== loadGen.current) return;
            setListFailed(false);
            const list = (items || []).map(item => ({
                id: item.id,
                title: item.title,
                description: item.description || '',
                createdAt: createdMillis(item.created_at),
                primary: item.primary === true,
                instanceId: (item.instance_id || '').trim(),
                desktopMode: item.desktop_mode,
                nodeId: (item.node_id || '').trim(),
                computerNodeId: (item.computer_node_id || '').trim(),
                desktopType: item.desktop_type,
            }));
            applyHubLooks(items || [], lookRevAtList);
            const merged = mergeListed(list);
            botsRef.current = merged;
            setBots(merged);
            if (pendingCrossNotes.current.length > 0) landCrossRef.current(pendingCrossNotes.current);
            // The live queue is this session's authority. Storage is only the
            // reload copy, so a list that arrives after the user already queued
            // a message must not append that message again.
            const recovered: string[] = [];
            for (const bot of merged) {
                if (queueRef.current.has(bot.id)) continue;
                const queued = transcriptForBot(userId, bot.id).filter(item => item.role === 'user' && item.queued).map(item => ({ text: item.content, phase: storedQueuePhase(item) }));
                if (queued.length === 0) continue;
                queueRef.current.set(bot.id, queued);
                recovered.push(bot.id);
            }
            updateMessagesByBot(prev => {
                let changed = false;
                const next = { ...prev };
                for (const bot of merged) {
                    if (next[bot.id]) continue;
                    next[bot.id] = transcriptForBot(userId, bot.id);
                    changed = true;
                }
                return changed ? next : prev;
            });
            for (const botId of recovered) drainIfIdle(botId);
        }).catch((error: unknown) => {
            if (gen !== loadGen.current) return;
            setBots(mergeListed([]));
            setListFailed(true);
            setListNotice(error instanceof Error && error.message ? error.message : text.unavailable);
        });
        // The hub names the hosts this account's bots run on; the local
        // list knows the machines of this computer. Both belong in one
        // table, so the detail panel can name the host a bot runs on.
        void Promise.all([
            ListDesktopNodes(),
            ListBotRuntimeNodes().catch(() => [] as DesktopRuntimeHost[]),
            GetDesktopBotQuota().catch(() => null),
        ]).then(([view, runtime, quota]) => {
            if (gen !== loadGen.current) return;
            const defID = String(quota?.default_node_id || '').trim();
            const defName = String(quota?.default_node_name || '').trim();
            setDefaultSrvNode(defID || defName ? { id: defID, name: defName } : null);
            const merged: DesktopNodeConn[] = Array.isArray(view?.nodes) ? [...view.nodes] : [];
            for (const host of (Array.isArray(runtime) ? runtime : [])) {
                const id = String(host?.id || '').trim();
                if (!id) continue;
                const entry: DesktopNodeConn = {
                    node_id: id,
                    name: String(host?.name || '').trim() || id,
                    mode: 'hub',
                    online: !!host?.online,
                    srv_ready: !!host?.has_srv,
                    desktopd_ready: !!host?.has_desktopd,
                    kind: String(host?.kind || '').trim() || undefined,
                    host_kind: String(host?.host_kind || '').trim() || undefined,
                    device_kind: String(host?.device_kind || '').trim() || undefined,
                    platform: String(host?.platform || '').trim() || undefined,
                    direct_base: String(host?.direct_base || '').trim() || undefined,
                    advertise_url: String(host?.advertise_url || '').trim() || undefined,
                    version: String(host?.version || '').trim() || undefined,
                    desktopd_version: String(host?.desktopd_version || '').trim() || undefined,
                    srv_version: String(host?.srv_version || '').trim() || undefined,
                    last_seen: String(host?.last_seen || '').trim() || undefined,
                };
                const index = merged.findIndex(node => String(node?.node_id || '').trim() === id);
                if (index >= 0) {
                    // This computer knows how it reaches the node; the hub
                    // knows what the host provides. The hub's copy must not
                    // overwrite the local mode: a machine this GUI dials
                    // directly is not a hub relay, and a wrong mode sends
                    // the troubleshooting panel down the wrong path.
                    const local = merged[index];
                    merged[index] = {
                        ...local,
                        name: String(local?.name || '').trim() || entry.name,
                        online: typeof local?.online === 'boolean' ? local.online : entry.online,
                        srv_ready: entry.srv_ready,
                        desktopd_ready: entry.desktopd_ready,
                        kind: local?.kind || entry.kind,
                        host_kind: local?.host_kind || entry.host_kind,
                        device_kind: local?.device_kind || entry.device_kind,
                        platform: local?.platform || entry.platform,
                        direct_base: local?.direct_base || entry.direct_base,
                        advertise_url: local?.advertise_url || entry.advertise_url,
                        version: local?.version || entry.version,
                        desktopd_version: local?.desktopd_version || entry.desktopd_version,
                        srv_version: local?.srv_version || entry.srv_version,
                        last_seen: local?.last_seen || entry.last_seen,
                    };
                } else {
                    merged.push(entry);
                }
            }
            setDesktopNodes(merged);
        }).catch(() => {
            if (gen !== loadGen.current) return;
            setDesktopNodes([]);
        });
        return () => { loadGen.current += 1; };
    }, [userId]);

    const listRef = useRef<HTMLUListElement | null>(null);
    const dragPointerId = useRef<number | null>(null);
    // The order while a drag runs. Pointer moves can arrive faster than React
    // renders, so the live order is kept here as well: two moves in a row
    // must not both start from the same stale list, or the row lands wrong.
    const dragOrderRef = useRef<string[] | null>(null);
    // The order the rows had when the drag started. A drag that ends where it
    // started moves nothing, and nothing is written.
    const dragStartOrderRef = useRef<string[] | null>(null);
    // The order as it is stored on this computer. A failed write clears the
    // note so the next attempt writes again.
    const persistedOrderRef = useRef<string[] | null>(null);
    // The row whose handle should hold the focus after a move. React moves
    // the row's own node when the order changes, and the browser drops the
    // focus to the page when the focused node is moved; the handle is given
    // the focus back, so the arrow keys keep working after a move.
    const pendingGripFocusRef = useRef<string | null>(null);

    // The order this account arranged. An account that never dragged a row
    // has none, and the list then reads as the name order.
    useEffect(() => {
        let cancelled = false;
        setBotOrder([]);
        // The old account's order says nothing about this one: forget it
        // until the read comes back, so a drag here is never compared with it.
        persistedOrderRef.current = null;
        pendingGripFocusRef.current = null;
        if (typeof LoadDesktopBotOrder !== 'function') return;
        void Promise.resolve(LoadDesktopBotOrder(userId)).then(ids => {
            if (cancelled) return;
            const stored = Array.isArray(ids) ? ids.map(id => String(id || '').trim()).filter(Boolean) : [];
            persistedOrderRef.current = stored;
            setBotOrder(stored);
        }).catch(() => undefined);
        return () => { cancelled = true; };
    }, [userId]);

    // The rows as they are shown: the arranged order while a drag is running,
    // the stored order otherwise. The name order is the fallback.
    const shownBots = useMemo(
        () => applyBotOrder(bots, dragOrder || botOrder, lang),
        [bots, botOrder, dragOrder, lang],
    );

    // The handle keeps the focus when its row moves. React moves the row's
    // own DOM node when the order changes, and the browser drops the focus
    // to the page when the focused node is moved (the HTML focus fixup
    // rule), so the arrow keys would work exactly once. The handle is given
    // the focus back right after the move.
    useLayoutEffect(() => {
        const botId = pendingGripFocusRef.current;
        if (!botId) return;
        pendingGripFocusRef.current = null;
        const list = listRef.current;
        if (!list) return;
        for (const node of Array.from(list.querySelectorAll<HTMLElement>('.desktop-bot-workspace__grip'))) {
            if (node.getAttribute('data-bot-id') !== botId) continue;
            (node as HTMLButtonElement).focus({ preventScroll: true });
            return;
        }
    }, [shownBots]);

    // The order the rows are in, written to this computer. The list reads as
    // the name order until the person arranges it, and a list that reads as
    // the name order keeps no order of its own: a bot created later then
    // lands in its name place instead of at the end.
    //
    // The order before the move is what a no-op is measured against, not the
    // order that was written last: a click on the handle without a drag
    // moves nothing and must write nothing, and a second key press while
    // the first write is still on its way must still move the row.
    const persistBotOrder = useCallback((ids: string[], previous?: string[] | null) => {
        if (previous && sameBotOrder(ids, previous)) return;
        const nameOrder = botOrderIds(sortBotsByName(bots, lang));
        if (sameBotOrder(ids, nameOrder)) {
            // The list reads as the name order, so it keeps no order of its
            // own: the stored one goes, and a later bot lands in its name
            // place instead of at the end.
            setBotOrder([]);
            const stored = persistedOrderRef.current;
            if (!stored || stored.length === 0) return;
            persistedOrderRef.current = [];
            if (typeof ClearDesktopBotOrder !== 'function') return;
            void Promise.resolve(ClearDesktopBotOrder(userId)).catch((error: unknown) => {
                persistedOrderRef.current = null;
                setListNotice(error instanceof Error && error.message ? error.message : text.unavailable);
            });
            return;
        }
        setBotOrder(ids);
        if (typeof SaveDesktopBotOrder !== 'function') return;
        void Promise.resolve(SaveDesktopBotOrder(userId, ids)).then(
            () => { persistedOrderRef.current = ids; },
            (error: unknown) => {
                persistedOrderRef.current = null;
                setListNotice(error instanceof Error && error.message ? error.message : text.unavailable);
            },
        );
    }, [bots, lang, userId, text.unavailable]);

    // Back to the name order. The stored order goes with it.
    const resetBotOrder = useCallback(() => {
        setBotOrder([]);
        setDragOrder(null);
        setDraggingBotId('');
        dragPointerId.current = null;
        dragOrderRef.current = null;
        dragStartOrderRef.current = null;
        pendingGripFocusRef.current = null;
        persistedOrderRef.current = [];
        if (typeof ClearDesktopBotOrder !== 'function') return;
        void Promise.resolve(ClearDesktopBotOrder(userId)).catch((error: unknown) => {
            // The list already reads as the name order. If the disk still
            // holds the old one, it comes back on the next start — say so.
            persistedOrderRef.current = null;
            setListNotice(error instanceof Error && error.message ? error.message : text.unavailable);
        });
    }, [userId, text.unavailable]);

    // The rows on screen, top to bottom. The pointer belongs before the
    // first row whose middle it has not passed.
    const listRowMidpoints = useCallback(() => {
        const list = listRef.current;
        if (!list) return [] as number[];
        return Array.from(list.querySelectorAll<HTMLElement>('[data-bot-row]')).map(row => {
            const rect = row.getBoundingClientRect();
            return rect.top + rect.height / 2;
        });
    }, []);

    const onRowDragStart = useCallback((event: ReactPointerEvent<HTMLButtonElement>, botId: string) => {
        if (event.pointerType === 'mouse' && event.button !== 0) return;
        event.preventDefault();
        event.stopPropagation();
        const ids = botOrderIds(shownBots);
        if (!ids.includes(botId)) return;
        dragPointerId.current = event.pointerId;
        dragOrderRef.current = ids;
        dragStartOrderRef.current = ids;
        setDraggingBotId(botId);
        setDragOrder(ids);
        // preventDefault stops the browser from selecting the text, but it
        // also stops the handle from taking the focus: give the focus back so
        // the arrow keys work right after a drag.
        try { event.currentTarget.focus({ preventScroll: true }); } catch { /* no focus */ }
        // The pointer is captured on the list, not on the handle: the rows
        // move while the drag runs, and a captured handle would go with them.
        try { listRef.current?.setPointerCapture(event.pointerId); } catch { /* no capture */ }
    }, [shownBots]);

    const onListDragMove = useCallback((event: ReactPointerEvent<HTMLUListElement>) => {
        if (!draggingBotId || dragPointerId.current !== event.pointerId) return;
        if (!Number.isFinite(event.clientY)) return;
        const ids = dragOrderRef.current || dragOrder || [];
        const from = ids.indexOf(draggingBotId);
        if (from < 0) return;
        const slot = dropIndexForPointer(listRowMidpoints(), event.clientY);
        // The dragged row leaves the list first, so a slot below it moves up.
        const target = from < slot ? slot - 1 : slot;
        if (target === from) return;
        const next = moveBotToIndex(ids, draggingBotId, target);
        dragOrderRef.current = next;
        setDragOrder(next);
    }, [draggingBotId, dragOrder, listRowMidpoints]);

    const onListDragEnd = useCallback((event: ReactPointerEvent<HTMLUListElement>) => {
        if (!draggingBotId || dragPointerId.current !== event.pointerId) return;
        const ids = dragOrderRef.current || dragOrder || [];
        const previous = dragStartOrderRef.current;
        dragPointerId.current = null;
        dragOrderRef.current = null;
        dragStartOrderRef.current = null;
        setDraggingBotId('');
        setDragOrder(null);
        // The handle keeps the focus after the drag, so the arrow keys can
        // carry on from where the drag left the row.
        pendingGripFocusRef.current = draggingBotId;
        // The capture goes last: releasing it fires lostpointercapture, and the
        // drag is already over by then.
        try { event.currentTarget.releasePointerCapture(event.pointerId); } catch { /* no capture */ }
        if (ids.length === 0) return;
        persistBotOrder(ids, previous);
    }, [draggingBotId, dragOrder, persistBotOrder]);

    // A drag that does not end normally (the system took the pointer, the
    // capture was lost) is dropped, not saved: the list goes back the way it
    // was.
    //
    // The window's blur event is deliberately NOT watched here: it also fires
    // when the focus moves inside the page, and the handle taking the focus
    // during the drag would cancel the drag it just started. A window that
    // really goes away releases the capture, and that arrives as
    // lostpointercapture.
    const cancelRowDrag = useCallback(() => {
        if (dragPointerId.current === null) return;
        dragPointerId.current = null;
        dragOrderRef.current = null;
        dragStartOrderRef.current = null;
        setDraggingBotId('');
        setDragOrder(null);
    }, []);

    // The keyboard path for the same arrangement: the handle takes the
    // focus and the arrow keys move the row one place.
    const moveRowWithKeyboard = useCallback((botId: string, delta: number) => {
        const ids = botOrderIds(shownBots);
        const from = ids.indexOf(botId);
        if (from < 0) return;
        const target = from + delta;
        if (target < 0 || target >= ids.length) return;
        // The handle holds the focus, and the move takes it away; it is given
        // back once the row has moved.
        pendingGripFocusRef.current = botId;
        persistBotOrder(moveBotToIndex(ids, botId, target), ids);
    }, [shownBots, persistBotOrder]);

    const screenIsStale = (sessionKey: string, requestId: string, inFlight?: PendingSend) => {
        const botId = sessionBotId(sessionKey, userId);
        if (!botId || !requestId) return false;
        const owner = [...transcriptForBot(userId, botId)].reverse().find(item => item.requestId === requestId);
        if (!owner) return false;
        if (inFlight && !inFlight.settled && inFlight.messageId === owner.id) return false;
        if (owner.pending && !pendingReplyIsStale(owner)) return false;
        return true;
    };

    // Results are correlated only by the durable client message id. Guessing
    // the sole live job was a pre-correlation fallback: with parallel runs it
    // can attach one run's result to another run's bubble, which is worse than
    // leaving the result for the shared store/report path.
    const claimLivePending = (requestId: string, sessionKey: string) => {
        const known = requestOwnsStoredMessage(userId, sessionKey, requestId);
        const pending: PendingSend | undefined = requestId ? pendingRef.current.get(requestId) : undefined;
        return { pending, pendingKey: requestId, unsent: false, known };
    };

    // One finished turn spends the allowance once. A repeated delivery of the
    // same result must not start another read and cancel the one in flight.
    const noteCreditsSpent = (requestId: string) => {
        const id = requestId.trim();
        if (!id || creditSpentRef.current.has(id)) return;
        creditSpentRef.current.add(id);
        setCreditEpoch(value => value + 1);
    };

    useEffect(() => {
        const handler = (payload: unknown) => {
            const data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            const rawRequestId = String(data.request_id || data.RequestID || '');
            const requestId = clientMessageIDFrom(data) || rawRequestId;
            const sessionKey = String(data.session_key || data.SessionKey || '');
            const { pending, pendingKey, unsent } = claimLivePending(requestId, sessionKey);
            if (unsent) return;
            const screen = screenOf(data);
            const staleScreen = screenIsStale(sessionKey, requestId, pending);
            let heldScreen = false;
            if (!pending || pending.settled) {
                if (!requestId.startsWith('desktop-bot-')) return;
                handleDesktopBotResult(data);
                const colon = sessionKey.lastIndexOf(':');
                if (colon > 0) {
                    markUnderstanding(sessionKey.slice(colon + 1), false);
                    noteCreditsSpent(requestId);
                }
            } else {
                pending.settled = true;
                noteCreditsSpent(requestId || pendingKey);
                pendingRef.current.delete(pendingKey);
                const botId = pending.botId;
                markUnderstanding(botId, false);
                const result = responseText(data);
                const ask = askFrom(data);
                const attached = attachedFiles(data, result.failed);
                const shots = result.failed ? undefined : shotPathsFrom(data);
                const attachmentIds = result.failed ? undefined : attachmentIdsFrom(data);
                const images = result.failed || shots || attachmentIds ? undefined : imagesFrom(data);
                const stored = transcriptForBot(userId, botId);
                // The result's own sentence is a new ask. A screen that still
                // carries the captcha the person just finished is not.
                const said = sentenceForTurn(result, ask);
                heldScreen = suppressReturnedHandoff(botId, { reason: screen.reason || '', userControl: screen.userControl, reported: screen.reported, turnStartedAt: botMessageStartedAt(pending.messageId), settled: true, asksAgain: handoffResultAsksAgain(said, screen.reason || '', screen.userControl || screen.reason !== '') });
                const deliveryRunId = runIDFrom(data);
                if (!turnHasVisibleResult(result, ask, images, shots, attached, attachmentIds)) {
                    clearLiveBotTurn(userId, botId, pending.messageId);
                    commit(botId, stored.filter(item => item.id !== pending.messageId));
                    // A deliberately silent terminal turn has no transcript row
                    // to lose; consuming it is the confirmation.
                    confirmDesktopBotDeliveryIfPersisted(userId, botId, requestId, deliveryRunId, true);
                } else {
                const attention = !heldScreen && (screen.userControl || screen.reason !== '');
                const personaLine = result.failed && !ask;
                const next = stored.map(item => item.id === pending.messageId ? {
                    ...item,
                    content: personaLine ? '' : sentenceForTurn(result, ask),
                    pending: personaLine,
                        failed: result.failed,
                        requestId: requestId || item.requestId,
                        handoffUrl: attention ? (screen.url || item.handoffUrl || '') : '',
                        userControl: attention ? screen.userControl : false,
                        attentionReason: attention ? screen.reason : '',
                        handoffResolved: false,
                        askUser: ask || item.askUser,
                        images,
                        shotPaths: shots,
                        attachmentIds,
                        localPaths: attached.localPaths,
                        files: attached.files,
                        runId: String(data.run_id || data.RunID || '').trim() || item.runId,
                        conversation: String(data.conversation || data.Conversation || item.conversation || '').trim() || item.conversation,
                        conversationAt: String(data.conversation || data.Conversation || item.conversation || '').trim() ? Date.now() : item.conversationAt,
                    } : item);
                    commit(botId, foldPlanConfirmation(next, next.findIndex(item => item.id === pending.messageId)));
                    // commit writes the transcript synchronously. Only after
                    // that write may Hub retire this delivery.
                    confirmDesktopBotDeliveryIfPersisted(userId, botId, requestId, deliveryRunId);
                    markRoutedTurn(botId, requestId, String(data.conversation || ''), String(data.routed_title || ''), String(data.routed_via || ''), pending.messageId);
                    if (!result.silent) reportDesktopBotCrossResult(userId, botId, result.content);
                    // A failed run reads as the runtime wrote it; say it in the persona.
                    if (result.failed && !ask) {
                        const said = sentenceForTurn(result, ask);
                        const cause = String(result.content || '');
                        const earlier = [...stored].reverse().find(item => item.role === 'user')?.content || '';
                        upgradeLine(userId, botId, pending.messageId, runWasInterrupted(cause) ? 'interrupted' : 'error', said, '', { stop_reason: oneLine(cause).slice(0, 240), last_task: oneLine(earlier).slice(0, 160) || undefined });
                    }
                }
                drainIfIdle(botId);
            }
            const botId = sessionBotId(sessionKey, userId);
            if (!botId) return;
            // Refresh the visible transcript before opening or changing the
            // desktop stage. A stage side effect must not be able to leave a
            // already-settled reply hidden behind its old pending bubble.
            // handleDesktopBotResult writes through the shared transcript
            // store when the pending sender belonged to an earlier mount.
            // Read that store here rather than this mount's mirror, which can
            // still be the pending bubble loaded before the result arrived.
            updateMessagesByBot(prev => ({ ...prev, [botId]: messagesForBot(userId, botId) }));
            if (!staleScreen && !heldScreen) {
                if (screen.userControl || screen.reason || screen.cleared || (screen.reported && latchRef.current[botId])) applyScreen(botId, screen, requestId, pending?.messageId || '');
            }
            drainIfIdle(botId);
        };
        const off = EventsOn('ai-assistant-response', handler);
        return () => { if (typeof off === 'function') off(); };
    }, [userId]);

    useEffect(() => {
        const handler = (payload: unknown) => {
            const data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            const requestId = String(data.request_id || data.RequestID || '');
            const sessionKey = String(data.session_key || data.SessionKey || '');
            const { pending, unsent } = claimLivePending(requestId, sessionKey);
            if (unsent) return;
            const screen = screenOf(data);
            const botId = sessionBotId(sessionKey, userId);
            const heldScreen = !!botId && suppressReturnedHandoff(botId, { reason: screen.reason || '', userControl: screen.userControl, reported: screen.reported, turnStartedAt: turnStartOf(botId, requestId, pending?.messageId || '') });
            if (botId && !heldScreen && !screenIsStale(sessionKey, requestId, pending)) applyScreen(botId, screen, requestId, pending?.messageId || '');
            const attention = !heldScreen && (screen.userControl || screen.reason !== '');
            if (!pending || pending.settled) {
                if (!requestId.startsWith('desktop-bot-')) return;
                if (attention) handleDesktopBotView(data);
                if (!botId) return;
                updateMessagesByBot(prev => ({ ...prev, [botId]: messagesForBot(userId, botId) }));
                return;
            }
            if (!attention) return;
            const stored = transcriptForBot(userId, pending.botId);
            const next = stored.map(item => item.id === pending.messageId && item.pending ? {
                ...item,
                handoffUrl: screen.url || item.handoffUrl,
                userControl: screen.reported ? screen.userControl : item.userControl,
                attentionReason: screen.reason || item.attentionReason,
                handoffResolved: false,
            } : item);
            commit(pending.botId, next);
        };
        const off = EventsOn('desktop-bot-view', handler);
        return () => { if (typeof off === 'function') off(); };
    }, [userId]);

    // The server's routing decision for a turn (Hub sticky window or srv
    // content routing): shown on the person's line, never decided here.
    useEffect(() => {
        const off = EventsOn('desktop-bot-routed', (payload: unknown) => {
            const data = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
            markRoutedTurn(String(data.bot_id || ''), String(data.request_id || ''), String(data.session || ''), String(data.title || ''), String(data.via || ''));
        });
        return () => { if (typeof off === 'function') off(); };
    }, [userId]);

    // The server's first sentence. This page only shows it.
    useEffect(() => {
        const off = EventsOn('desktop-bot-intake', (payload: unknown) => {
            const data = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
            const botId = String(data.bot_id || '').trim();
            const requestId = String(data.request_id || '').trim();
            const ack = String(data.ack || '').trim();
            if (!botId) return;
            // A real sentence is the reply. The parked fallback is only for a
            // queue/hold that arrived with nothing to say.
            if ((data.queued === true || data.held === true) && (!ack || desktopBotIsPlaceholderAck(ack, lang))) {
                markUnderstanding(botId, false);
                noteQueuedRef.current(botId);
            }
            if (!ack || desktopBotIsPlaceholderAck(ack, lang)) return;
            const stored = transcriptForBot(userId, botId);
            const keys = bindAckCommand(ackCommandsRef.current, botId, firstAckCommandKeys(stored, requestId));
            if (keys.length === 0) return;
            const next = landFirstAck(stored, keys, ack, lang, messageID);
            if (next === stored) return;
            markUnderstanding(botId, false);
            commit(botId, next);
        });
        return () => { if (typeof off === 'function') off(); };
    }, [userId, lang]);

    useEffect(() => {
        const handler = (payload: unknown) => {
            let data: Record<string, unknown>;
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
            } catch {
                return;
            }
            if (!data || typeof data !== 'object') return;
            handleDesktopBotReport(data);
            const sessionKey = String(data.session_key || data.SessionKey || '');
            const botId = sessionBotId(sessionKey, userId);
            if (!botId) return;
            if (data.schedule_report === true || data.ScheduleReport === true) {
                const requestId = String(data.request_id || data.RequestID || '');
                if (requestId.startsWith('desktop-bot-sched-')) noteCreditsSpent(requestId);
            }
            const screen = screenOf(data);
            if (screen.userControl || screen.reason) applyScreen(botId, screen);
            updateMessagesByBot(prev => ({ ...prev, [botId]: messagesForBot(userId, botId) }));
        };
        const off = EventsOn('desktop-bot-report', handler);
        return () => { if (typeof off === 'function') off(); };
    }, [userId]);

    // The durable outbox is the source of truth for whether a sent turn was
    // ever admitted by the Hub. On every outbox emission (and once on mount)
    // reconcile each item onto the bubble that carries its request id:
    //   queued   -> delivery 'sent', still unconfirmed
    //   admitted -> delivery 'admitted' (the only state that means it ran)
    //   failed   -> delivery 'failed', surfaced with an explicit idempotent
    //               retry; nothing replays it on its own.
    useEffect(() => {
        const reconcile = (items: Array<{ id?: string; bot_id?: string; user_id?: string; status?: string; failed?: string; retryable?: boolean; text?: string }>) => {
            if (!Array.isArray(items) || items.length === 0) return;
            const byBot = new Map<string, typeof items>();
            for (const it of items) {
                const botId = String(it?.bot_id || '');
                if (!botId) continue;
                const list = byBot.get(botId) || [];
                list.push(it);
                byBot.set(botId, list);
            }
            byBot.forEach((list, botId) => {
                const stored = messagesForBot(userId, botId);
                let changed = false;
                const next = stored.map(item => {
                    const rid = item.requestId || item.clientMessageId || '';
                    if (!rid) return item;
                    const row = list.find(it => String(it?.id || '') === rid);
                    if (!row) return item;
                    const status = String(row.status || '');
                    const delivery = desktopBotDeliveryFromOutbox(status, String(row.failed || ''));
                    const retryable = row.retryable === true;
                    const failedText = String(row.failed || '');
                    if (delivery === 'admitted') {
                        // Clear a delivery-level failure painted by a racey
                        // retry click ("already admitted" / "still in flight")
                        // without wiping a later Hub result that set failed.
                        const clearDeliveryFail = item.delivery === 'failed' || !!item.deliveryFailed;
                        if (item.delivery === 'admitted' && !item.pending && !clearDeliveryFail) return item;
                        changed = true;
                        return {
                            ...item,
                            delivery,
                            deliveryRetryable: false,
                            deliveryFailed: '',
                            ...(clearDeliveryFail ? { failed: false } : {}),
                        };
                    }
                    if (delivery === 'failed') {
                        // Surface an unconfirmed/failed send. A still-pending
                        // bubble is unparked so the failed delivery renders
                        // with its own idempotent retry — it is never
                        // auto-resent and never shown as done.
                        changed = true;
                        return { ...item, delivery, deliveryRetryable: retryable, deliveryFailed: failedText, pending: false, failed: true };
                    }
                    // Pre-fix sync settles left the durable row queued under
                    // an already-answered bubble. Heal on the first pass:
                    // outbox status is already 'queued' here, so do not also
                    // require delivery==='sent' — on mount the bubble often
                    // still has no delivery field, and waiting for a second
                    // emit would leave the durable row queued forever.
                    // !pending excludes in-flight turns; skip ack / placeholder
                    // / host-filler so a stale-pending clear that wrote the
                    // takeover hint is not treated as Hub answering.
                    const content = String(item.content || '').trim();
                    const words = copy(langRef.current);
                    const hostFiller = content === String(words.userControl || '').trim()
                        || content === DESKTOP_BOT_TURN_GONE_TEXT;
                    const settledAnswer = !item.pending
                        && !item.failed
                        && !item.ack
                        && !!content
                        && !hostFiller
                        && !desktopBotIsPlaceholderAck(content, langRef.current);
                    if (status === 'queued' && settledAnswer) {
                        void DesktopBotSetOutboxStatus(rid, 'admitted', '').catch(() => {});
                        changed = true;
                        return { ...item, delivery: 'admitted' as DesktopBotDelivery, deliveryRetryable: false, deliveryFailed: '' };
                    }
                    // queued / sent: still in transit, not done.
                    if (item.delivery === delivery && item.deliveryRetryable === retryable) return item;
                    changed = true;
                    return { ...item, delivery, deliveryRetryable: retryable, deliveryFailed: failedText };
                });
                if (changed) commit(botId, next);
            });
        };
        const handler = (payload: unknown) => {
            let data: { items?: Array<{ id?: string; bot_id?: string; user_id?: string; status?: string; failed?: string; retryable?: boolean; text?: string }> };
            try {
                data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as typeof data;
            } catch {
                return;
            }
            if (!data || typeof data !== 'object') return;
            reconcile(data.items || []);
        };
        const off = EventsOn('desktop-bot-outbox', handler);
        // One snapshot on mount catches sends queued/failed before this page
        // subscribed (including across a restart).
        void DesktopBotOutboxSnapshot().then(snapshot => {
            const items = (snapshot && (snapshot as { items?: unknown }).items) || [];
            if (Array.isArray(items)) reconcile(items as never);
        }).catch(() => {});
        return () => { if (typeof off === 'function') off(); };
    }, [userId]);

    // Another client of this person wrote to a transcript (multi-client
    // sync). Storage already holds the merge; the screen follows it.
    useEffect(() => {
        const onSynced = (event: Event) => {
            const detail = (event as CustomEvent<{ userId?: string; botId?: string }>).detail || {};
            const botId = String(detail.botId || '');
            if (!botId || String(detail.userId || '') !== userId) return;
            updateMessagesByBot(prev => ({ ...prev, [botId]: messagesForBot(userId, botId) }));
        };
        window.addEventListener(BOT_SYNCED_EVENT, onSynced);
        return () => window.removeEventListener(BOT_SYNCED_EVENT, onSynced);
    }, [userId]);

    useEffect(() => {
        if (panelSection !== 'artifacts') return;
        const paths: string[] = [];
        for (const row of artifactRows) {
            if (row.source.kind !== 'path' || (row.size && row.size > 0)) continue;
            if (knownPathSizes.current[row.source.path] != null) continue;
            paths.push(row.source.path);
        }
        if (paths.length === 0) return;
        let live = true;
        void artifactFileSizes(paths).then(sizes => {
            if (!live || !sizes) return;
            const found: Record<string, number> = {};
            paths.forEach((path, index) => {
                const size = sizes[index];
                // -1 was not checked (the list was capped). Leave it unset so
                // a later visit can ask again. 0 was checked and is not there.
                if (size == null || size < 0) return;
                knownPathSizes.current[path] = size;
                if (size > 0) found[path] = size;
            });
            if (Object.keys(found).length === 0) return;
            setPathSizes(prev => ({ ...prev, ...found }));
        });
        return () => { live = false; };
    }, [panelSection, artifactRows]);

    useEffect(() => {
        if (!selectedId || panelSection !== 'schedules' || !showDesktop) return;
        const botId = selectedId;
        let live = true;
        const load = () => {
            const gen = ++scheduleLoadGen.current;
            void ListDesktopBotSchedules(botId).then(list => {
                if (!live || gen !== scheduleLoadGen.current) return;
                const nextSchedules = normalizeSchedules(list);
                setSchedulesByBot(prev => (
                    JSON.stringify(prev[botId] ?? null) === JSON.stringify(nextSchedules)
                        ? prev
                        : { ...prev, [botId]: nextSchedules }
                ));
                setScheduleNotice(prev => (prev === '' ? prev : ''));
            }).catch((error: unknown) => {
                if (!live || gen !== scheduleLoadGen.current) return;
                const msg = error instanceof Error && error.message ? error.message : text.unavailable;
                setScheduleNotice(prev => (prev === msg ? prev : msg));
            });
        };
        load();
        const stopPoll = startVisibleInterval(load, 5000);
        const off = EventsOn('scheduled-tasks-changed', load);
        return () => {
            live = false;
            stopPoll();
            if (typeof off === 'function') off();
        };
    }, [selectedId, panelSection, showDesktop, text.unavailable]);

    useEffect(() => {
        if (!selectedId || panelSection !== 'tasks' || !showDesktop) return;
        const botId = selectedId;
        let live = true;
        let lastRunsJson: string | null = null;
        let lastSSHJson: string | null = null;
        const load = () => {
            const gen = ++taskLoadGen.current;
            const runsGen = bumpActiveRunsGen(botId);
            void ListDesktopBotActiveRuns(botId).then(list => {
                if (!live || gen !== taskLoadGen.current || runsGen !== activeRunsGenRef.current[botId]) return;
                const runs = Array.isArray(list) ? list as DesktopBotActiveRunRow[] : [];
                const nextRunsJson = JSON.stringify(runs);
                if (nextRunsJson !== lastRunsJson) {
                    lastRunsJson = nextRunsJson;
                    setActiveRunsByBot(prev => (
                        JSON.stringify(prev[botId] ?? null) === nextRunsJson
                            ? prev
                            : { ...prev, [botId]: runs }
                    ));
                }
                setHubReachableByBot(prev => (prev[botId] === true ? prev : { ...prev, [botId]: true }));
                // Only clear load errors on a successful poll; keep action feedback
                // (e.g. "回复已发出" or a submit failure) visible instead of wiping it.
                setTaskNotice(prev => (prev && !prev.fromAction ? null : prev));
            }).catch((error: unknown) => {
                if (!live || gen !== taskLoadGen.current) return;
                setHubReachableByBot(prev => (prev[botId] === false ? prev : { ...prev, [botId]: false }));
                const msg = error instanceof Error && error.message ? error.message : text.unavailable;
                setTaskNotice(prev => (prev && !prev.fromAction && prev.error && prev.text === msg ? prev : { text: msg, error: true, fromAction: false }));
            });
        };
        const loadSSH = () => {
            const gen = ++sshLoadGen.current;
            void (ListDesktopBotSSHState(botId) as Promise<DesktopBotSSHStateRow>).then(state => {
                if (!live || gen !== sshLoadGen.current) return;
                const nextSSH = state || { sessions: [], background_tasks: [] };
                const nextSSHJson = JSON.stringify(nextSSH);
                if (nextSSHJson !== lastSSHJson) {
                    lastSSHJson = nextSSHJson;
                    setSSHStateByBot(prev => (
                        JSON.stringify(prev[botId] ?? null) === nextSSHJson
                            ? prev
                            : { ...prev, [botId]: nextSSH }
                    ));
                }
                // A recovered load retires only load errors. A success or
                // failure message from a close/kill action stays until the
                // next action instead of being wiped by the background poll.
                setSSHNotice(prev => prev && prev.error ? null : prev);
            }).catch((error: unknown) => {
                if (!live || gen !== sshLoadGen.current) return;
                const msg = friendlyFailure(failureMessage(error), lang) || text.unavailable;
                setSSHNotice(prev => (prev && prev.error && prev.text === msg ? prev : { text: msg, error: true }));
            });
        };
        taskReload.current = load;
        sshReload.current = loadSSH;
        load();
        loadSSH();
        const stopPoll = startVisibleInterval(() => {
            load();
            loadSSH();
        }, 5000);
        const off = EventsOn('desktop-bot-report', load);
        return () => {
            live = false;
            taskReload.current = () => {};
            sshReload.current = () => {};
            stopPoll();
            if (typeof off === 'function') off();
        };
    }, [selectedId, panelSection, showDesktop, text.unavailable]);

    // A turn Hub has listed and no longer lists is over: its reply is not
    // coming, and the busy row would otherwise stay on screen forever
    // (「正在一点点推进」 with nothing running). A turn Hub has never listed
    // is still being admitted here, so it is left alone.
    const settleTurnsHubNoLongerLists = (botId: string, runs: DesktopBotActiveRunRow[]) => {
        const live = new Set<string>();
        for (const row of runs || []) {
            const id = String(row?.client_message_id || '').trim();
            if (id) live.add(id);
        }
        const gone: string[] = [];
        const now = Date.now();
        for (const [key, value] of pendingRef.current) {
            if (value.botId !== botId || value.settled || !value.admitted) continue;
            const id = key.trim();
            if (!id) continue;
            if (live.has(id)) {
                value.hubSeen = true;
                value.hubMisses = 0;
                continue;
            }
            value.hubMisses = (value.hubMisses || 0) + 1;
            const started = botMessageStartedAt(value.messageId);
            const ageMs = started > 0 ? now - started : TURN_GONE_GRACE_MS;
            if (!turnRetiredByHub({ hubSeen: !!value.hubSeen, misses: value.hubMisses, ageMs })) continue;
            value.settled = true;
            pendingRef.current.delete(key);
            gone.push(value.messageId);
        }
        if (!gone.length) return;
        setTurnEpoch(value => value + 1);
        const stored = transcriptForBot(userId, botId);
        const next = stored.map(item => (gone.includes(item.id) && item.pending
            ? { ...item, pending: false, content: (item.content || '').trim() || DESKTOP_BOT_TURN_GONE_TEXT }
            : item));
        commit(botId, next);
    };
    // Busy state for every bot, not only the tasks tab. Hub's active runs
    // are the signal. One read is in flight per bot. A failure waits longer
    // before the next try. A hidden page does not poll. An idle bot that is
    // not the one on screen is read less often than a bot that is working.
    const botIds = bots.map(bot => bot.id).join('\0');
    useEffect(() => {
        const ids = botIds ? botIds.split('\0') : [];
        if (!ids.length) return;
        let live = true;
        const timers = new Map<string, number>();
        const inflight = new Set<string>();
        const failDelay = new Map<string, number>();
        const pageHidden = () => typeof document !== 'undefined' && document.hidden;
        const schedule = (botId: string, delay: number) => {
            const existing = timers.get(botId);
            if (existing) window.clearTimeout(existing);
            timers.set(botId, window.setTimeout(() => { void tick(botId); }, delay));
        };
        const tick = async (botId: string) => {
            if (!live || pageHidden()) return;
            if (inflight.has(botId)) return;
            inflight.add(botId);
            const runsGen = bumpActiveRunsGen(botId);
            try {
                const list = await ListDesktopBotActiveRuns(botId);
                if (!live) return;
                failDelay.delete(botId);
                if (runsGen !== activeRunsGenRef.current[botId]) {
                    schedule(botId, 5000);
                    return;
                }
                const runs = Array.isArray(list) ? list as DesktopBotActiveRunRow[] : [];
                setActiveRunsByBot(prev => ({ ...prev, [botId]: runs }));
                setHubReachableByBot(prev => ({ ...prev, [botId]: true }));
                settleTurnsHubNoLongerLists(botId, runs);
                const stored = transcriptForBot(userId, botId);
                const attached = reattachStalePending(stored, runs);
                if (attached !== stored) commit(botId, attached);
                if (!activeRunsOccupy(runs)) drainDeskRef.current(botId);
                const idle = botId !== selectedId && !activeRunsOccupy(runs);
                schedule(botId, idle ? 30000 : 5000);
            } catch {
                if (!live) return;
                setHubReachableByBot(prev => ({ ...prev, [botId]: false }));
                const waited = failDelay.get(botId) || 5000;
                const nextWait = Math.min(waited * 2, 60000);
                failDelay.set(botId, nextWait);
                schedule(botId, nextWait);
            } finally {
                inflight.delete(botId);
            }
        };
        const onVisible = () => {
            if (!live || pageHidden()) return;
            ids.forEach(id => { if (!inflight.has(id)) void tick(id); });
        };
        document.addEventListener('visibilitychange', onVisible);
        ids.forEach(id => { void tick(id); });
        return () => {
            live = false;
            document.removeEventListener('visibilitychange', onVisible);
            timers.forEach(timer => window.clearTimeout(timer));
        };
    }, [botIds, userId, selectedId]);

    const activeRowKey = (botId: string, row: DesktopBotActiveRunRow) => row.run_id || (row.commitment_id ? `commitment:${row.commitment_id}` : (row.client_message_id ? `queue:${row.client_message_id}` : `queued:${botId}`));

    useEffect(() => {
        setTaskNotice(null);
    }, [selectedId]);

    useEffect(() => {
        if (!taskNotice || !taskNotice.fromAction || taskNotice.error) return;
        const timer = window.setTimeout(() => {
            setTaskNotice(prev => (prev === taskNotice ? null : prev));
        }, 5000);
        return () => window.clearTimeout(timer);
    }, [taskNotice]);

    // Stop and cancel use the same Hub routes as the chat stop: a run with an
    // id goes through CancelDesktopBotRun, a parked queue item through its
    // message id, and an admission still being posted through ArmDesktopBotAdmitCancel.
    const stopActiveRun = async (botId: string, row: DesktopBotActiveRunRow) => {
        const key = activeRowKey(botId, row);
        if (taskBusy[key]) return;
        setTaskBusy(prev => ({ ...prev, [key]: true }));
        try {
            if (row.run_id) await CancelDesktopBotRun(botId, row.run_id);
            else if (row.commitment_id) await CancelDesktopBotCommitment(botId, row.commitment_id);
            else if (row.source === 'queue' && row.client_message_id) await CancelDesktopBotQueueItem(botId, row.client_message_id);
            else await ArmDesktopBotAdmitCancel(botId);
            if (userIdRef.current !== userId) return;
            const cancelledCid = (row.commitment_id || '').trim();
            if (cancelledCid) {
                markTaskAskResolved(botId, row);
                clearTaskMultiPicks(cancelledCid);
                setTaskReplyDrafts(prev => {
                    if (!(cancelledCid in prev)) return prev;
                    const next = { ...prev };
                    delete next[cancelledCid];
                    return next;
                });
                setTaskFreeReplyOpen(prev => {
                    if (!prev[cancelledCid]) return prev;
                    const next = { ...prev };
                    delete next[cancelledCid];
                    return next;
                });
            }
            bumpActiveRunsGen(botId);
            setActiveRunsByBot(prev => ({ ...prev, [botId]: (prev[botId] || []).filter(item => activeRowKey(botId, item) !== key) }));
            setTaskNotice({ text: row.status === 'running' && !row.stale ? text.taskStopped : text.taskCancelled, error: false, fromAction: true });
        } catch (error) {
            setTaskNotice({ text: friendlyFailure(failureMessage(error), lang) || text.unavailable, error: true, fromAction: true });
        } finally {
            setTaskBusy(prev => {
                const next = { ...prev };
                delete next[key];
                return next;
            });
            taskReload.current();
        }
    };

    const completeCommitment = async (botId: string, row: DesktopBotActiveRunRow) => {
        const commitmentId = (row.commitment_id || '').trim();
        if (!commitmentId) return;
        const key = activeRowKey(botId, row);
        if (taskBusy[key]) return;
        setTaskBusy(prev => ({ ...prev, [key]: true }));
        try {
            await CompleteDesktopBotCommitment(botId, commitmentId);
            if (userIdRef.current !== userId) return;
            markTaskAskResolved(botId, row);
            clearTaskMultiPicks(commitmentId);
            setTaskReplyDrafts(prev => {
                if (!(commitmentId in prev)) return prev;
                const next = { ...prev };
                delete next[commitmentId];
                return next;
            });
            setTaskFreeReplyOpen(prev => {
                if (!prev[commitmentId]) return prev;
                const next = { ...prev };
                delete next[commitmentId];
                return next;
            });
            bumpActiveRunsGen(botId);
            setActiveRunsByBot(prev => ({ ...prev, [botId]: (prev[botId] || []).filter(item => activeRowKey(botId, item) !== key) }));
            setTaskNotice({ text: text.taskCompleted, error: false, fromAction: true });
        } catch (error) {
            setTaskNotice({ text: friendlyFailure(failureMessage(error), lang) || text.unavailable, error: true, fromAction: true });
        } finally {
            setTaskBusy(prev => {
                const next = { ...prev };
                delete next[key];
                return next;
            });
            taskReload.current();
        }
    };

    const runCommitmentCommand = async (botId: string, row: DesktopBotActiveRunRow, action: () => Promise<void>, notice: string, onSuccess?: () => void) => {
        if (!row.commitment_id) return;
        const key = activeRowKey(botId, row);
        if (taskBusy[key]) return;
        setTaskBusy(prev => ({ ...prev, [key]: true }));
        try {
            await action();
            if (userIdRef.current === userId) setTaskNotice({ text: notice, error: false, fromAction: true });
            onSuccess?.();
        } catch (error) {
            if (userIdRef.current === userId) setTaskNotice({ text: friendlyFailure(failureMessage(error), lang) || text.unavailable, error: true, fromAction: true });
        } finally {
            setTaskBusy(prev => {
                const next = { ...prev };
                delete next[key];
                return next;
            });
            taskReload.current();
        }
    };

    const pauseActiveRun = async (botId: string, row: DesktopBotActiveRunRow) => {
        await runCommitmentCommand(botId, row, () => PauseDesktopBotCommitment(botId, row.commitment_id || ''), text.taskPaused);
    };

    const resumeActiveRun = async (botId: string, row: DesktopBotActiveRunRow) => {
        await runCommitmentCommand(botId, row, () => ResumeDesktopBotCommitment(botId, row.commitment_id || ''), text.taskResumed);
    };

    // Answering a task that waits on the person. Choices and inline text both
    // go straight to the target commitment so the duty resumes immediately,
    // and optimistic state retires the waiting buttons before the next poll
    // so a double-click cannot submit twice.
    const answerCommitment = async (botId: string, row: DesktopBotActiveRunRow, preset = '') => {
        const commitmentId = (row.commitment_id || '').trim();
        if (!commitmentId) return;
        let answer = preset.trim();
        if (!answer) {
            // Without a recorded question the dialog still says what kind of
            // reply is wanted and what the task is, instead of only the title:
            // "回复" with nothing to answer is what left the person guessing.
            const openQuestion = (row.commitment_open_question || row.commitment_pending_ask?.question || '').trim();
            const promptMessage = openQuestion || [text.taskAnswerHint, row.task || ''].filter(Boolean).join('\n');
            const typed = await showPrompt(promptMessage, text.taskAnswerTitle, {
                confirmText: text.send,
                cancelText: text.cancel,
                placeholder: text.taskAnswerPlaceholder,
            });
            if (typed === null) return;
            answer = typed.trim();
        }
        if (!answer || userIdRef.current !== userId) return;
        const resumingStep = localizeText(lang, 'Answer sent, resuming…', '已收到回复，正在继续…', '已收到回覆，正在繼續…');
        await runCommitmentCommand(botId, row, () => AnswerDesktopBotCommitment(botId, commitmentId, answer), text.taskAnswered, () => {
            markTaskAskResolved(botId, row, answer);
            clearTaskMultiPicks(commitmentId);
            setTaskReplyDrafts(prev => {
                if (!(commitmentId in prev)) return prev;
                const next = { ...prev };
                delete next[commitmentId];
                return next;
            });
            setTaskFreeReplyOpen(prev => {
                if (!prev[commitmentId]) return prev;
                const next = { ...prev };
                delete next[commitmentId];
                return next;
            });
            bumpActiveRunsGen(botId);
            setActiveRunsByBot(prev => {
                const list = prev[botId];
                if (!Array.isArray(list) || list.length === 0) return prev;
                return {
                    ...prev,
                    [botId]: list.map(item => (item.commitment_id === commitmentId ? {
                        ...item,
                        status: item.run_id ? item.status : 'in_progress',
                        waiting_for_user: false,
                        commitment_status: 'in_progress',
                        commitment_wait_reason: 'none',
                        commitment_open_question: '',
                        commitment_pending_ask: undefined,
                        step: resumingStep,
                    } : item)),
                };
            });
        });
    };

    const reprioritizeCommitment = async (botId: string, row: DesktopBotActiveRunRow) => {
        if (!row.commitment_id) return;
        const current = row.commitment_priority || 0;
        const raw = await showPrompt(text.taskPriorityHint(current), text.taskPriorityTitle, {
            confirmText: text.save,
            cancelText: text.cancel,
            defaultValue: String(current),
        });
        if (raw === null || userIdRef.current !== userId) return;
        const trimmed = raw.trim();
        const priority = /^-?\d+$/.test(trimmed) ? Number.parseInt(trimmed, 10) : Number.NaN;
        if (!Number.isFinite(priority) || priority < -100 || priority > 100) {
            setTaskNotice({ text: text.taskInvalidPriority, error: true, fromAction: true });
            return;
        }
        await runCommitmentCommand(botId, row, () => ReprioritizeDesktopBotCommitment(botId, row.commitment_id || '', priority), text.taskPrioritySaved);
    };

    const runSSHCommand = async (botId: string, key: string, action: () => Promise<void>, notice: string) => {
        if (taskBusy[key]) return;
        setTaskBusy(prev => ({ ...prev, [key]: true }));
        try {
            await action();
            if (userIdRef.current === userId) setSSHNotice({ text: notice, error: false });
        } catch (error) {
            if (userIdRef.current === userId) setSSHNotice({ text: friendlyFailure(failureMessage(error), lang) || text.unavailable, error: true });
        } finally {
            setTaskBusy(prev => {
                const next = { ...prev };
                delete next[key];
                return next;
            });
            sshReload.current();
        }
    };

    const closeSSHSession = async (botId: string, row: DesktopBotSSHSessionRow) => {
        const key = `ssh-session:${row.session_id}`;
        const host = row.host_label || row.host_id || row.session_id;
        const confirmed = await showConfirm(text.sshCloseAsk(host), text.sshCloseTitle, {
            confirmText: text.sshDisconnect,
            cancelText: text.cancel,
            confirmVariant: 'danger',
        });
        if (!confirmed || userIdRef.current !== userId) return;
        await runSSHCommand(botId, key, () => CloseDesktopBotSSHSession(botId, row.session_id), text.sshClosed);
    };

    const killSSHTask = async (botId: string, row: DesktopBotSSHBackgroundTaskRow) => {
        const key = `ssh-task:${row.task_id}`;
        const confirmed = await showConfirm(text.sshKillAsk(taskExcerpt(row.command, 200) || row.task_id), text.sshKillTitle, {
            confirmText: text.sshKill,
            cancelText: text.cancel,
            confirmVariant: 'danger',
        });
        if (!confirmed || userIdRef.current !== userId) return;
        await runSSHCommand(botId, key, () => KillDesktopBotSSHBackgroundTask(botId, row.task_id), text.sshKilled);
    };

    const removeSchedule = async (botId: string, task: DesktopBotScheduleInfo) => {
        if (scheduleDeleteLock.current) return;
        scheduleDeleteLock.current = true;
        const gen = loadGen.current;
        try {
            const name = task.name || task.action || task.id;
            const confirmed = await showConfirm(text.scheduleRemoveAsk(name), text.scheduleRemoveTitle, {
                confirmText: text.remove,
                cancelText: text.cancel,
                confirmVariant: 'danger',
            });
            if (!confirmed || gen !== loadGen.current || userIdRef.current !== userId) return;
            await DeleteDesktopBotSchedule(botId, task.id);
            scheduleLoadGen.current += 1;
            setSchedulesByBot(prev => ({
                ...prev,
                [botId]: (prev[botId] || []).filter(item => item.id !== task.id),
            }));
            setScheduleNotice('');
        } catch (error) {
            const message = friendlyFailure(failureMessage(error), lang);
            setScheduleNotice(missedSchedule(error) ? text.scheduleNone : message || text.unavailable);
        } finally {
            scheduleDeleteLock.current = false;
        }
    };

    // The 定时任务 tab is where a timer is held. The task list does not show
    // a duty that is only waiting for its next tick, so the pause entry lives
    // here: the backend holds the schedule's commitment and stops the next
    // occurrence. The row turns right away; the poll confirms it.
    const setSchedulePaused = async (botId: string, task: DesktopBotScheduleInfo, paused: boolean) => {
        if (scheduleBusy[task.id]) return;
        setScheduleBusy(prev => ({ ...prev, [task.id]: true }));
        try {
            if (paused) await PauseDesktopBotSchedule(botId, task.id);
            else await ResumeDesktopBotSchedule(botId, task.id);
            if (userIdRef.current !== userId) return;
            setSchedulesByBot(prev => ({
                ...prev,
                [botId]: (prev[botId] || []).map(item => item.id === task.id ? { ...item, status: paused ? 'paused' : 'active' } : item),
            }));
            setScheduleNotice(paused ? text.schedulePausedNotice : text.scheduleResumedNotice);
        } catch (error) {
            if (userIdRef.current === userId) setScheduleNotice(friendlyFailure(failureMessage(error), lang) || text.unavailable);
        } finally {
            setScheduleBusy(prev => {
                const next = { ...prev };
                delete next[task.id];
                return next;
            });
        }
    };

    const selectBot = (bot: DesktopBot) => {
        setSelectedCollabId('');
        setSelectedId(bot.id);
        setScreenPick('mine');
        setScreenPickTouched(false);
        setHandBackError('');
        setModeError('');
        updateMessagesByBot(prev => prev[bot.id] ? prev : { ...prev, [bot.id]: transcriptForBot(userId, bot.id) });
    };

    const chooseScreen = (pick: string) => {
        setScreenPickTouched(true);
        setScreenPick(pick);
        setHandBackError('');
        if (pick === 'mine' || screenByBot[pick]?.url) return;
        // A phone or tablet has no page of its own: the screen route would
        // answer with the owner's shared desktop, which is not that device.
        // Its picture is the polled frame of the device itself.
        if (isAndroidDesktopType(botsRef.current.find(item => item.id === pick)?.desktopType)) {
            setScreenByBot(prev => (prev[pick]?.url ? { ...prev, [pick]: { ...prev[pick], url: '' } } : prev));
            return;
        }
        void GetDesktopBotScreen(pick).then(async view => {
            const url = await desktopPictureURL(view);
            setScreenByBot(prev => ({
                ...prev,
                [pick]: { url: prev[pick]?.url || url, mode: view?.desktop_mode ? desktopModeOf(view.desktop_mode) : (prev[pick]?.mode || desktopModeOf(botsRef.current.find(item => item.id === pick)?.desktopMode)) },
            }));
        }).catch(() => undefined);
    };

    const openHandoffScreen = (notice: { botId: string; reason: string; url: string }) => {
        if (botSkipsComputer(notice.botId)) {
            setHandoffNotice(prev => prev?.botId === notice.botId ? null : prev);
            return;
        }
        const bot = bots.find(item => item.id === notice.botId);
        if (bot) {
            setSelectedId(bot.id);
            updateMessagesByBot(prev => prev[bot.id] ? prev : { ...prev, [bot.id]: transcriptForBot(userId, bot.id) });
        }
        if (notice.url) {
            setScreenByBot(prev => ({
                ...prev,
                [notice.botId]: { url: notice.url, mode: prev[notice.botId]?.mode || 'shared' },
            }));
        }
        openPanel(notice.botId, 'user', true);
        showComputer(notice.botId);
        chooseScreen(notice.botId);
    };

    const handBackTarget = screenPickNow !== 'mine' ? screenPickNow : (selected?.id || '');
    // Hand-back admits a continuation, so it belongs to a bot that asked for
    // the person. Looking at another screen must not start that task.
    const showHandBack = botAskedForDesktop(handBackTarget) && !handoffReturned(handBackTarget);
    const clearReturnedHandoffRows = (items: DesktopBotMessage[], handoffTurn = '') => {
        const flagged = items.filter(item => messageHoldsTheComputer(item));
        const turn = String(handoffTurn || '').trim();
        const hasTurnMatch = turn !== '' && flagged.some(item => String(item.requestId || '') === turn);
        return items.map(item => {
            if (!messageHoldsTheComputer(item)) return item;
            if (hasTurnMatch) return String(item.requestId || '') === turn ? clearMessageHandoff(item) : item;
            // A paused payment/login ask can still be pending when the person
            // presses 交还. When it is the only flagged row it is that episode,
            // not a parked sibling ask, and leaving it set makes the finished
            // continuation ask for another hand-back.
            if (!item.pending || flagged.length === 1) return clearMessageHandoff(item);
            return item;
        });
    };
    const handBackToBot = async (botId: string) => {
        if (!botId || handingBack === botId || !rememberReturnedHandoff(botId)) return;
        setHandingBack(botId);
        setHandBackError('');
        try {
            const handed = await HandBackDesktopBot(botId);
            const requestId = String(handed?.client_message_id || '').trim();
            // A joined press has no turn of its own: the continuation already
            // running owns the reply, so no pending bubble waits on this key.
            const joined = !!handed?.joined;
            const messageId = !joined && handed?.accepted && requestId ? messageID() : '';
            if (messageId) pendingRef.current.set(requestId, { botId, messageId, settled: false, admitted: true });
            const stored = clearReturnedHandoffRows(transcriptForBot(userId, botId), String(handed?.handoff_client_message_id || ''));
            if (messageId) stored.push({ id: messageId, role: 'assistant', content: '', pending: true, phase: 'execute', requestId });
            const joinedLine = joined ? String(handed?.reply?.send_to_user || handed?.reply?.text || '').trim() : '';
            if (joinedLine) stored.push({ id: messageID(), role: 'assistant', content: joinedLine, phase: 'execute' });
            commit(botId, stored);
            forgetHandoff(botId);
            clearLiveFlags(botId);
            latchRef.current[botId] = false;
            delete latchRequestRef.current[botId];
            setTakeoverByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            setTakeoverHoldByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        } catch (error) {
            const detail = failureMessage(error).trim();
            // Hub hands the desktop back first and only then admits the
            // continuation; MaClawSrv answering late (a slow desktop open)
            // timed out here while the hand-back had already happened and
            // the task did continue (10-22 17:59 / 18:01). Treat a timeout
            // as handed back: drop the takeover overlay, no red error.
            // Hub is the truth: a continuation running there means the
            // hand-back went through, whatever this call reported.
            const timedOut = /没有在时限内|timed? ?out|超时|逾時|deadline exceeded|context canceled/i.test(detail);
            const rows = timedOut ? null : await withinBudget(ListDesktopBotActiveRuns(botId) as Promise<DesktopBotActiveRunRow[] | null>, 2500);
            const handedOnHub = !!rows && rows.some(row => row && row.status === 'running' && !row.stale);
            if (timedOut || handedOnHub) {
                const stored = clearReturnedHandoffRows(transcriptForBot(userId, botId));
                commit(botId, stored);
                forgetHandoff(botId);
                clearLiveFlags(botId);
                latchRef.current[botId] = false;
                delete latchRequestRef.current[botId];
                setTakeoverByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                setTakeoverHoldByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                // No continuation bubble came back, so say once that it goes on.
                const noteId = messageID();
                const fallback = desktopBotVariedFallback('status_notice', langRef.current, desktopBotContinuingSentence(langRef.current), recentChat(userId, botId));
                upgradeLine(userId, botId, noteId, 'status_notice', fallback, '', { takeover: 'handed back to the bot; the task continues' });
            } else {
                forgetReturnedHandoff(botId);
                // Truly not handed back: say so in the persona, in the chat.
                const noteId = messageID();
                const fallback = text.handBackFailed;
                upgradeLine(userId, botId, noteId, 'error', fallback, '', { takeover: 'the person still has the desktop; hand-back did not go through', stop_reason: detail || 'hand-back failed' });
            }
        } finally {
            setHandingBack(prev => prev === botId ? '' : prev);
        }
    };
    // A stale hand-back error goes once the bot drives again.
    useEffect(() => {
        if (handBackError && agentOperating) setHandBackError('');
    }, [handBackError, agentOperating]);
    const saveDesktopMode = async (botId: string, mode: 'isolated' | 'shared') => {
        setModeSaving(true);
        setModeError('');
        try {
            const saved = await SetDesktopBotDesktopMode(botId, mode);
            const next = desktopModeOf(saved || mode);
            setBots(prev => prev.map(bot => bot.id === botId ? { ...bot, desktopMode: next } : bot));
            // A mode flip changes which display this entry names. The old URL
            // still points at the previous display — drop it before it paints
            // as the new mode's screen; the GET below refills the right one.
            setScreenByBot(prev => ({ ...prev, [botId]: { url: prev[botId]?.mode === next ? (prev[botId]?.url || '') : '', mode: next } }));
            const view = await GetDesktopBotScreen(botId);
            const url = await desktopPictureURL(view);
            setScreenByBot(prev => ({
                ...prev,
                [botId]: { url: url || prev[botId]?.url || '', mode: desktopModeOf(view?.desktop_mode || next) },
            }));
        } catch (error) {
            setModeError(failureMessage(error).trim() || text.desktopModeFailed);
        } finally {
            setModeSaving(false);
        }
    };

    const makePrimary = async (botId: string) => {
        const gen = loadGen.current;
        try {
            const items = await SetDesktopBotPrimary(botId);
            if (gen !== loadGen.current || userIdRef.current !== userId) return;
            const flags = new Map((items || []).map(item => [item.id, item.primary === true]));
            setBots(prev => prev.map(bot => ({ ...bot, primary: flags.get(bot.id) === true })));
        } catch (error) {
            if (gen !== loadGen.current) return;
            setListNotice(failureMessage(error).trim() || text.unavailable);
        }
    };

    const create = () => {
        setListNotice('');
        setCreateNotice('');
        setCreateQuota(null);
        setCreateServers([]);
        setCreateServer('');
        setCreateComputers([]);
        setCreateOpen(true);
        const quotaGen = createQuotaGen.current + 1;
        createQuotaGen.current = quotaGen;
        // The private services this account owns without a desktop of their
        // own (私有云端服务). They are not computers, so a hub that cannot
        // answer the list must not empty the list of the machines that can.
        const servicesPromise = GetSelfDesktopServices()
            .then(list => (Array.isArray(list) ? list : []))
            .catch(() => [] as { node_id?: string; name?: string }[]);
        void Promise.all([ListDesktopNodes(), servicesPromise]).then(([view, services]) => {
            if (quotaGen !== createQuotaGen.current) return;
            const nodes = Array.isArray(view?.nodes) ? view.nodes : [];
            const choices: { id: string; label: string; platform?: string; noDesktop?: boolean }[] = [];
            const seen = new Set<string>();
            for (const node of nodes) {
                const id = (node?.node_id || '').trim();
                if (!id || !node.with_srv || seen.has(id)) continue;
                seen.add(id);
                const platform = (node?.platform || '').trim().toLowerCase();
                choices.push({ id, label: intranetDesktopWhere(node) || (node.name || '').trim() || id, platform: platform || undefined });
            }
            // A private service without a desktop is the account's own service
            // too: show it, but it cannot be picked as the computer a bot
            // drives — the hub refuses a bot whose computer has no screen.
            for (const service of services) {
                const id = (service?.node_id || '').trim();
                if (!id || seen.has(id)) continue;
                seen.add(id);
                choices.push({ id, label: (service?.name || '').trim() || id, noDesktop: true });
            }
            const activeID = (nodes.find(node => node?.active && (node.node_id || '').trim() && node.with_srv)?.node_id || '').trim();
            setCreateServers(choices);
            setCreateServer(seen.has(activeID) ? activeID : '');
        }).catch(() => {
            if (quotaGen === createQuotaGen.current) {
                setCreateServers([]);
                setCreateServer('');
            }
        });
        // The computers this account owns: the user picks the one the new bot
        // drives. The agent still runs on a server.
        void GetDesktopEnvComputers().then(list => {
            if (quotaGen !== createQuotaGen.current) return;
            const choices: { id: string; label: string; deviceKind?: string; platform?: string; online?: boolean }[] = [];
            const seen = new Set<string>();
            for (const item of Array.isArray(list) ? list : []) {
                const id = (item?.node_id || '').trim();
                if (!id || seen.has(id)) continue;
                seen.add(id);
                const kind = (item?.device_kind || '').trim();
                const platform = (item?.platform || '').trim().toLowerCase();
                const name = (item?.name || '').trim() || id;
                const kindLabel = kind === 'ios_simulator'
                    ? text.iosSimulatorLabel
                    : kind === 'macos'
                        ? text.macComputerLabel
                        : platform === 'windows'
                            ? text.windowsHostLabel
                            : '';
                choices.push({
                    id,
                    label: kindLabel ? `${name} · ${kindLabel}` : name,
                    deviceKind: kind || undefined,
                    platform: platform || undefined,
                    online: item?.online !== false,
                });
            }
            setCreateComputers(choices);
        }).catch(() => {
            if (quotaGen === createQuotaGen.current) setCreateComputers([]);
        });
        void GetDesktopBotQuota().then(quota => {
            if (quotaGen !== createQuotaGen.current) return;
            const limit = quota?.limit;
            setCreateQuota({
                limit: typeof limit === 'number' ? limit : null,
                used: Number(quota?.used || 0),
                // An older hub does not send cloud_desktop; treat it as available.
                cloud: quota?.cloud_desktop == null ? null : !!quota.cloud_desktop,
            });
        }).catch(() => {
            if (quotaGen === createQuotaGen.current) setCreateQuota(null);
        });
    };

    const submitCreate = async (title: string, description: string, look: BotAppearance, needsComputer = true, nodeID?: string, desktopType?: string, computerNodeID?: string) => {
        if (createSaving) return;
        const gen = loadGen.current;
        setListNotice('');
        setCreateNotice('');
        setCreateSaving(true);
        const desc = description || text.defaultDescription(deviceWordOf({ desktopType }, text));
        let created: Awaited<ReturnType<typeof CreateDesktopBotWithComputer>> | null = null;
        try {
            // No server argument means the list has not offered a choice, so a
            // computer bot follows the computer already in use. A chosen id,
            // or an explicit empty id, is that bot's own server.
            if (computerNodeID) {
                // The user picked one of their own computers: the agent runs
                // on the server (empty is the cloud srv), the screen comes
                // from that computer.
                created = await CreateDesktopBotWithComputerChoice(title, desc, look.color, look.shape, needsComputer, nodeID || '', computerNodeID, desktopType || '');
            } else if (needsComputer && nodeID === undefined && !desktopType) {
                created = await CreateDesktopBot(title, desc, look.color, look.shape);
            } else if (desktopType && desktopType !== 'linux') {
                created = await CreateDesktopBotWithKind(title, desc, look.color, look.shape, needsComputer, nodeID || '', desktopType);
            } else {
                created = await CreateDesktopBotWithComputer(title, desc, look.color, look.shape, needsComputer, nodeID || '');
            }
        } catch (error) {
            if (gen !== loadGen.current) return;
            const message = botCallMessage(error) || text.unavailable;
            // A taken name or a used-up computer grant is fixed in the dialog.
            if (message.includes('已经有一个叫') || message.includes('额度') || message.includes('DESKTOP_QUOTA')) {
                setCreateNotice(message);
                return;
            }
            setCreateOpen(false);
            setListNotice(message);
            return;
        } finally {
            setCreateSaving(false);
        }
        if (gen !== loadGen.current) return;
        const createdID = String(created?.id || '').trim();
        if (!createdID) {
            setCreateOpen(false);
            setListNotice(text.unavailable);
            return;
        }
        const bot: DesktopBot = {
            id: createdID,
            title: created?.title || title,
            description: created?.description || desc,
            createdAt: createdMillis(created?.created_at),
            desktopMode: created?.desktop_mode || (needsComputer ? 'isolated' : 'none'),
            nodeId: !needsComputer ? '' : ((created?.node_id || '').trim() || (nodeID || '').trim()),
            desktopType: (created as { desktop_type?: string })?.desktop_type || (desktopType === 'linux' ? '' : desktopType || ''),
        };
        // Hub already created the bot. A local badge copy must not paint that as a failed create.
        try {
            const echoed = hubAppearance(created);
            rememberLook(bot.id, echoed || look, echoed !== null);
        } catch {
            /* session badge is best-effort */
        }
        pendingBots.current = [...pendingBots.current.filter(item => item.id !== bot.id), bot];
        setBots(prev => prev.some(item => item.id === bot.id) ? prev : [...prev, bot]);
        setCreateOpen(false);
        selectBot(bot);
    };

    const submitEdit = async (title: string, description: string, look?: BotAppearance) => {
        const botId = editBot?.id;
        if (!botId || editSaving) return;
        const gen = loadGen.current;
        setEditSaving(true);
        setEditNotice('');
        let echoed: BotAppearance | null = null;
        try {
            const updated = await RenameDesktopBot(botId, title, description, look?.color || '', look?.shape || '');
            echoed = hubAppearance(updated);
        } catch (error) {
            if (gen !== loadGen.current) return;
            setEditNotice(botCallMessage(error) || text.unavailable);
            return;
        } finally {
            setEditSaving(false);
        }
        if (gen !== loadGen.current) return;
        if (look) rememberLook(botId, echoed || look, echoed !== null);
        renamedBots.current.set(botId, { title, description });
        setBots(prev => prev.map(bot => bot.id === botId ? { ...bot, title, description } : bot));
        setEditBot(null);
    };

    // Bot calls on the official route spend this account's redeemed credits.
    // A custom model does not. The new-user period window is a separate balance
    // and is not what stops these calls. A failed refresh keeps the last numbers.
    useEffect(() => {
        if (creditUserRef.current !== userId) {
            creditUserRef.current = userId;
            setCreditReadout(null);
            setCreditRoute('default');
            setCustomModelDetailText('');
        }
        let cancelled = false;
        // A finished turn passes fresh so the next paint sees the debit. The
        // poll keeps the cached status; forcing a read every 20s is what the
        // cache is there to avoid.
        const load = async (fresh: boolean) => {
            const ticket = ++creditLoadRef.current;
            const current = () => !cancelled && ticket === creditLoadRef.current;
            try {
                // The mark follows the model choice even when the wallet read fails.
                const [choiceResult, statusResult] = await Promise.allSettled([
                    GetDesktopBotLLM(),
                    fresh ? RefreshHubLLMServiceStatus() : GetHubLLMServiceStatus(),
                ]);
                if (!current()) return;
                if (choiceResult.status === 'fulfilled') {
                    const route = modelRouteFrom(choiceResult.value);
                    setCreditRoute(route.route);
                    setCustomModelDetailText(route.detail);
                }
                if (statusResult.status !== 'fulfilled') return;
                // A custom model does not spend this balance, so the chat stays
                // quiet. The list still shows it: that is the account wallet.
                const wallet = normalizeSidebarHubCredits(statusResult.value);
                if (!wallet || wallet.authorized === false) {
                    setCreditReadout((prev) => (prev === null ? prev : null));
                    return;
                }
                const nextReadout = wallet.unlimited
                    ? { total: 0, remaining: 0, notice: '' as const, unlimited: true }
                    : desktopCreditReadout({
                        mode: 'default',
                        authorized: true,
                        total: wallet.total,
                        remaining: wallet.remaining,
                    });
                setCreditReadout((prev) => (
                    prev && nextReadout
                    && prev.total === nextReadout.total
                    && prev.remaining === nextReadout.remaining
                    && prev.notice === nextReadout.notice
                    && Boolean(prev.unlimited) === Boolean(nextReadout.unlimited)
                        ? prev
                        : nextReadout
                ));
            } catch {
                // Keep the previous readout.
            }
        };
        void load(creditEpoch > 0);
        const stopPoll = startVisibleInterval(() => {
            void load(false);
        }, 20_000);
        return () => {
            cancelled = true;
            stopPoll();
        };
    }, [userId, creditEpoch]);

    // Reconcile local role pins once per account. This is not the credits poll:
    // that read only refreshes the cached choice.
    useEffect(() => {
        let cancelled = false;
        void SyncDesktopBotLLM().then(current => {
            if (cancelled || !current) return;
            const route = modelRouteFrom(current);
            setCreditRoute(route.route);
            setCustomModelDetailText(route.detail);
            setLlmNeedsRoleSave(current.needs_role_save === true);
        }).catch(() => {
            // The next settings open tries again.
        });
        return () => { cancelled = true; };
    }, [userId]);

    // Both halves of the model dialog load together: without the provider list
    // the saved choice cannot be shown as selected, and without the saved choice
    // the list has nothing to point at. Either failing leaves nothing to show.
    const closeSecondarySettings = () => {
        setLocalOpen(false);
        setToolsOpen(false);
        setDesktopOpen(false);
        setVoiceOpen(false);
        setMotionOpen(false);
        setNotifyOpen(false);
        setExperienceOpen(false);
        setPermissionOpen(false);
        setImOpen(false);
        setFriendsOpen(false);
        setSearchOpen(false);
        setKnowledgeOpen(false);
    };

    const openLLMSettings = async () => {
        if (llmOpen) return;
        const gen = loadGen.current;
        closeSecondarySettings();
        setLlmNotice('');
        try {
            const [current, rawProviders, nodes, panelState] = await Promise.all([
                SyncDesktopBotLLM(),
                GetMaclawLLMProviders() as Promise<{ providers?: DesktopProviderWire[]; Providers?: DesktopProviderWire[] } | null>,
                ListDesktopNodes().catch(() => null),
                GetMaclawLLMProfilePanelState().catch(() => null) as Promise<{ mbot?: MBotProfileDefaultSummary; providers?: MBotPanelProviderSummary[] } | null>,
            ]);
            if (gen !== loadGen.current) return;
            const entries = rawProviders?.providers ?? rawProviders?.Providers ?? [];
            const usableProviders = usableDesktopLLMProviders(Array.isArray(entries) ? entries : []);
            setLlmNeedsRoleSave(current?.needs_role_save === true);
            const route = modelRouteFrom(current);
            // The dialog and the header read the same response. A failed poll
            // must not leave the mark blank once this read has the choice.
            setCreditRoute(route.route);
            setCustomModelDetailText(route.detail);
            setLlmProviders(usableProviders);
            setLlmMode(route.route);
            const prefilled = applyMBotDefaultPrefill({
                mode: route.route,
                name: String(current?.name ?? '').trim(),
                model: String(current?.model ?? '').trim(),
                roles: rolesFromBotLLM(current),
                providers: usableProviders,
                mbotSummary: panelState?.mbot,
                panelProviders: panelState?.providers,
            });
            setLlmName(prefilled.name);
            setLlmModel(prefilled.model);
            setLlmRoles(prefilled.roles ?? null);
            setLlmLocalRoles(localRolesFromChoice(current));
            if (nodes) {
                const listed = nodes.nodes ?? [];
                setLlmLocalDesktop(Array.isArray(listed) && listed.some(installedDesktopNode));
            }
            setLlmOpen(true);
        } catch (error) {
            if (gen !== loadGen.current) return;
            setListNotice(error instanceof Error && error.message ? error.message : text.unavailable);
        }
    };

    // The settings dialog's network tab: ACCOUNT-wide only. An MBot's own
    // route is configured from its row menu (openBotNetworkSettings), so
    // this entry never loads bot state.
    const openNetworkSettings = async () => {
        if (netOpen) return;
        const gen = loadGen.current;
        closeSecondarySettings();
        setLlmOpen(false);
        setPcOpen(false);
        setNetNotice('');
        setNetNoticeTone('error');
        setNetBotNotice('');
        setNetBotNoticeTone('error');
        setNetScope('account');
        setNetBotId('');
        setNetBotName('');
        setNetBotState(null);
        // Open immediately (temporarily locked until the current mode arrives)
        // so switching to 网络 never vanishes or appears unresponsive on failure.
        setNetState({ mode: 'smart', locked: true });
        setNetOpen(true);
        try {
            const current = await GetDesktopProxyMode();
            if (gen !== loadGen.current) return;
            setNetState(current ?? { mode: 'smart', locked: false });
        } catch (error) {
            if (gen !== loadGen.current) return;
            const message = error instanceof Error && error.message ? error.message : text.unavailable;
            setNetNoticeTone('error');
            setNetNotice(message);
        }
    };

    // One MBot's own network route, opened from its row menu. The account
    // state still loads: "use the global settings" needs to name what the
    // global settings resolve to right now.
    const openBotNetworkSettings = async (bot: DesktopBot) => {
        if (netOpen) return;
        const gen = loadGen.current;
        closeSecondarySettings();
        setNetNotice('');
        setNetNoticeTone('error');
        setNetBotNotice('');
        setNetBotNoticeTone('error');
        setNetScope('bot');
        setNetBotId(bot.id);
        setNetBotName(bot.title);
        try {
            const [current, botNet] = await Promise.all([
                GetDesktopProxyMode(),
                GetBotNetwork(bot.id).catch(() => null),
            ]);
            if (gen !== loadGen.current) return;
            setNetState(current ?? { mode: 'smart', locked: false });
            setNetBotState(botNet ?? null);
            setLlmOpen(false);
            setPcOpen(false);
            setNetOpen(true);
        } catch (error) {
            if (gen !== loadGen.current) return;
            const message = error instanceof Error && error.message ? error.message : text.unavailable;
            setListNotice(message);
        }
    };

    const openComputerSettings = async () => {
        if (pcOpen) return;
        const gen = loadGen.current;
        closeSecondarySettings();
        setLlmOpen(false);
        setNetOpen(false);
        setPcNotice('');
        setPcNoticeTone('error');
        setPcBusy(null);
        // Open immediately with actions disabled so switching to 电脑与节点 never
        // appears unresponsive or hides the 内网节点 sub-tab while fetching or
        // when GetDesktopComputer fails on this machine.
        setPcState({ restart_allowed: false, reset_allowed: false, active_runs: 0 });
        setPcOpen(true);
        try {
            const current = await GetDesktopComputer();
            if (gen !== loadGen.current) return;
            setPcState(current ?? { restart_allowed: true, reset_allowed: true, active_runs: 0 });
        } catch (error) {
            if (gen !== loadGen.current) return;
            const message = error instanceof Error && error.message ? error.message : text.unavailable;
            setPcNoticeTone('error');
            setPcNotice(message);
        }
    };

    const runComputerAction = async (action: DesktopComputerAction, force: boolean, kind?: DesktopComputerResetKind) => {
        if (pcWorking) return;
        const gen = loadGen.current;
        setPcWorking(action);
        setPcBusy(null);
        setPcNotice('');
        try {
            const result = action === 'reset' ? await ResetDesktopComputer(force, kind ?? 'software') : await RestartDesktopComputer(force);
            if (gen !== loadGen.current) return;
            if (result?.busy) {
                setPcBusy(action);
                return;
            }
            setPcNoticeTone('success');
            setPcNotice(action === 'reset' ? (kind === 'factory' ? text.pcResetFactoryDone : kind === 'system' ? text.pcResetSystemDone : text.pcResetSoftwareDone) : text.pcRestartDone);
        } catch (error) {
            if (gen !== loadGen.current) return;
            setPcNoticeTone('error');
            setPcNotice(error instanceof Error && error.message ? error.message : text.unavailable);
        } finally {
            setPcWorking(null);
        }
    };

    const switchSettingsTab = (tab: BotSettingsTab) => {
        if (tab === 'experience' || tab === 'voice' || tab === 'motion' || tab === 'notification') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(false);
            setVoiceOpen(false);
            setMotionOpen(false);
            setNotifyOpen(false);
            setPermissionOpen(false);
            setImOpen(false);
            setSearchOpen(false);
            setKnowledgeOpen(false);
            setFriendsOpen(false);
            setExperienceOpen(true);
            return;
        }
        setExperienceOpen(false);
        if (tab === 'friends') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(false);
            setVoiceOpen(false);
            setMotionOpen(false);
            setNotifyOpen(false);
            setPermissionOpen(false);
            setImOpen(false);
            setSearchOpen(false);
            setKnowledgeOpen(false);
            setFriendsOpen(true);
            return;
        }
        setFriendsOpen(false);
        if (tab === 'knowledge') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(false);
            setVoiceOpen(false);
            setMotionOpen(false);
            setNotifyOpen(false);
            setPermissionOpen(false);
            setImOpen(false);
            setSearchOpen(false);
            setKnowledgeOpen(true);
            return;
        }
        setKnowledgeOpen(false);
        if (tab === 'search') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(false);
            setVoiceOpen(false);
            setMotionOpen(false);
            setNotifyOpen(false);
            setPermissionOpen(false);
            setImOpen(false);
            setSearchOpen(true);
            return;
        }
        setSearchOpen(false);
        if (tab === 'permission') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(false);
            setVoiceOpen(false);
            setMotionOpen(false);
            setNotifyOpen(false);
            setImOpen(false);
            setPermissionOpen(true);
            return;
        }
        setPermissionOpen(false);
        setImOpen(false);
        if (tab === 'im') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(false);
            setVoiceOpen(false);
            setMotionOpen(false);
            setNotifyOpen(false);
            setImOpen(true);
            return;
        }
        setVoiceOpen(false);
        setMotionOpen(false);
        setNotifyOpen(false);
        if (tab === 'tools') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(false);
            setToolsOpen(true);
            return;
        }
        setToolsOpen(false);
        if (tab === 'local') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(false);
            setLocalOpen(true);
            return;
        }
        setLocalOpen(false);
        if (tab === 'desktop') {
            setLlmOpen(false);
            setNetOpen(false);
            setPcOpen(false);
            setDesktopOpen(true);
            return;
        }
        setDesktopOpen(false);
        if (tab === 'computer') {
            void openComputerSettings();
            return;
        }
        setPcOpen(false);
        if (tab === 'network') {
            void openNetworkSettings();
            return;
        }
        setNetOpen(false);
        void openLLMSettings();
    };
    const settingsTabLabels = {
        model: text.settingsTabModel,
        network: text.settingsTabNetwork,
        computer: text.settingsTabComputerGroup,
        desktop: text.settingsTabDesktop,
        local: text.settingsTabLocal,
        tools: text.settingsTabTools,
        experience: text.settingsTabExperience,
        permission: text.settingsTabPermissionGroup,
        im: text.settingsTabConnectGroup,
        friends: text.settingsTabFriends,
        search: text.settingsTabSearch,
        knowledge: text.settingsTabKnowledge,
    };
    const renderSettingsTabs = (active: BotSettingsTab, disabled?: boolean) => {
        const subItems =
            active === 'computer' || active === 'desktop'
                ? [
                    { id: 'computer' as BotSettingsTab, label: text.settingsSubComputerOps },
                    { id: 'desktop' as BotSettingsTab, label: text.settingsSubDesktopNodes },
                ]
                : active === 'permission' || active === 'local'
                    ? [
                        { id: 'permission' as BotSettingsTab, label: text.settingsSubTeamPerm },
                        { id: 'local' as BotSettingsTab, label: text.settingsSubLocalAccess },
                    ]
                    : active === 'im' || active === 'friends'
                        ? [
                            { id: 'im' as BotSettingsTab, label: text.settingsSubIM },
                            { id: 'friends' as BotSettingsTab, label: text.settingsSubFriends },
                        ]
                        : null;
        return (
            <>
                <BotSettingsTabs active={active} labels={settingsTabLabels} disabled={disabled} onSelect={switchSettingsTab} />
                {subItems ? <BotSubTabs active={active} items={subItems} disabled={disabled} onSelect={switchSettingsTab} /> : null}
            </>
        );
    };

    const submitNetwork = async (route: DesktopProxyModeValue, proxyUrl: string) => {
        if (netSaving) return;
        const gen = loadGen.current;
        setNetSaving(true);
        setNetNotice('');
        setNetNoticeTone('error');
        try {
            const saved = await SaveDesktopProxyMode(route, proxyUrl);
            if (gen !== loadGen.current) return;
            setNetState(saved);
            // The account route moved, so the route in effect for a bot that
            // follows the account moved with it.
            if (netBotId) {
                const bot = await GetBotNetwork(netBotId).catch(() => null);
                if (gen !== loadGen.current) return;
                setNetBotState(bot ?? null);
            }
            if (saved?.warning) {
                setNetNotice(saved.warning);
                return;
            }
            setNetNoticeTone('success');
            setNetNotice(text.netSaved);
        } catch (error) {
            if (gen !== loadGen.current) return;
            setNetNoticeTone('error');
            setNetNotice(error instanceof Error && error.message ? error.message : text.unavailable);
        } finally {
            setNetSaving(false);
        }
    };

    // This MBot's own route. It saves on its own, so the account route above
    // stays as it is.
    const submitBotNetwork = async (route: BotNetworkRouteValue, proxyUrl: string) => {
        if (netBotSaving || !netBotId) return;
        const gen = loadGen.current;
        setNetBotSaving(true);
        setNetBotNotice('');
        setNetBotNoticeTone('error');
        try {
            const saved = await SaveBotNetwork(netBotId, route, proxyUrl);
            if (gen !== loadGen.current) return;
            setNetBotState(saved ?? null);
            if (saved && saved.applied === false) {
                // The desktop host could not give this MBot a route of
                // its own: its traffic leaves the machine with the
                // account. The GUI must not claim the route is in effect.
                setNetBotNoticeTone('error');
                setNetBotNotice(text.netBotNotApplied);
                return;
            }
            if (saved?.warning) {
                setNetBotNotice(saved.warning);
                return;
            }
            setNetBotNoticeTone('success');
            setNetBotNotice(text.netBotSaved);
        } catch (error) {
            if (gen !== loadGen.current) return;
            setNetBotNoticeTone('error');
            setNetBotNotice(error instanceof Error && error.message ? error.message : text.unavailable);
        } finally {
            setNetBotSaving(false);
        }
    };

    const submitLLM = async (payload: BotLLMSettingsSubmit) => {
        if (llmSaving) return;
        const gen = loadGen.current;
        setLlmSaving(true);
        setLlmNotice('');
        let saved: { mode?: string; name?: string; model?: string; warning?: string; roles?: BotLLMRolesSetting | null; local_roles?: BotLLMRolesSetting | null } | undefined;
        try {
            const localRoles = payload.localRoles;
            if (payload.mode === 'default') {
                saved = await SaveDesktopBotLLM({ mode: 'default', local_roles: localRoles });
            } else if (payload.roles) {
                saved = await SaveDesktopBotLLM({
                    mode: 'custom',
                    name: payload.name,
                    url: payload.url,
                    key: payload.key,
                    model: payload.model,
                    protocol: payload.protocol,
                    wire_api: payload.wire_api,
                    roles: payload.roles,
                    local_roles: localRoles,
                });
            }
        } catch (error) {
            if (gen !== loadGen.current) return;
            setLlmNotice(error instanceof Error && error.message ? error.message : text.unavailable);
            return;
        } finally {
            setLlmSaving(false);
        }
        if (gen !== loadGen.current) return;
        if (!saved) return;
        // A warning still means the choice was stored. The header follows it
        // immediately, and the dialog stays open so that reason is not dismissed.
        // Bumping the load ticket stops an older wallet read from painting the
        // previous mode back over this one.
        creditLoadRef.current += 1;
        const route = modelRouteFrom(saved);
        setCreditRoute(route.route);
        setCustomModelDetailText(route.detail);
        if (route.route === 'custom') {
            setLlmMode('custom');
            setLlmName(String(saved.name ?? '').trim());
            setLlmModel(String(saved.model ?? '').trim());
            setLlmRoles(rolesFromBotLLM(saved));
        } else {
            setLlmMode('default');
            setLlmName('');
            setLlmModel('');
            setLlmRoles(null);
        }
        setLlmLocalRoles(localRolesFromChoice(saved));
        if (saved.warning) {
            setLlmNotice(saved.warning);
            return;
        }
        setCreditEpoch(value => value + 1);
        setLlmOpen(false);
    };

    const remove = async (botId: string) => {
        if (removeLock.current !== 0) return;
        const ticket = ++removeSeq.current;
        removeLock.current = ticket;
        const gen = loadGen.current;
        const ownerId = userId;
        try {
            const bot = bots.find(item => item.id === botId);
            const name = (bot?.title || '').trim() || botId;
            let running = false;
            try {
                const runs = await ListDesktopBotActiveRuns(botId);
                running = Array.isArray(runs) && runs.length > 0;
            } catch {
                running = false;
            }
            if (gen !== loadGen.current) return;
            const confirmed = await showConfirm(running ? text.removeAskRunning(name) : text.removeAsk(name), text.removeTitle, {
                confirmText: text.remove,
                cancelText: text.cancel,
                confirmVariant: 'danger',
            });
            if (!confirmed || gen !== loadGen.current) return;
            setListNotice('');
            try {
                await DeleteDesktopBot(botId);
            } catch (error) {
                if (gen !== loadGen.current) return;
                const message = deleteBotFailureMessage(error, text.removeFailedBusy, text.unavailable);
                setListNotice(message);
                await showAlert(message, text.removeFailedTitle);
                return;
            }
            // Storage is keyed by the account that confirmed. The live queue is
            // not: after an account switch it belongs to whoever is on screen.
            saveBotMessages(ownerId, botId, []);
            forgetBotPersona(ownerId, botId);
            forgetDesktopBotOnboarding(ownerId, botId);
            saveBotAppearance(ownerId, botId, null);
            localOnlyBots.current.delete(botId);
            if (userIdRef.current === ownerId) {
                setPersonaByBot(prev => {
                    if (!prev[botId]) return prev;
                    const next = { ...prev };
                    delete next[botId];
                    return next;
                });
            }
            if (userIdRef.current === ownerId) {
                queueRef.current.delete(botId);
                for (const [key, value] of pendingRef.current) {
                    if (value.botId === botId) pendingRef.current.delete(key);
                }
            }
            if (gen !== loadGen.current) return;
            hiddenBotIds.current.add(botId);
            pendingBots.current = pendingBots.current.filter(bot => bot.id !== botId);
            renamedBots.current.delete(botId);
            setBots(prev => prev.filter(bot => bot.id !== botId));
            // Dropping a bot drops its accepted-but-unsent queue with it, and no
            // later reply for the gone instance settles into a ghost record.
            setDesktopPanels(prev => {
                const next = { ...prev };
                delete next[botId];
                return next;
            });
            setSectionByBot(prev => {
                if (!prev[botId]) return prev;
                const next = { ...prev };
                delete next[botId];
                return next;
            });
            setLiveDesktop(prev => {
                const next = { ...prev };
                delete next[botId];
                return next;
            });
            setTakeoverByBot(prev => {
                const next = { ...prev };
                delete next[botId];
                return next;
            });
            setTakeoverHoldByBot(prev => {
                if (!prev[botId]) return prev;
                const next = { ...prev };
                delete next[botId];
                return next;
            });
            setScreenExpandedByBot(prev => {
                if (!prev[botId]) return prev;
                const next = { ...prev };
                delete next[botId];
                return next;
            });
            if (editBot?.id === botId) setEditBot(null);
            setSelectedId(current => current === botId ? '' : current);
            updateMessagesByBot(prev => {
                const copy = { ...prev };
                delete copy[botId];
                return copy;
            });
        } finally {
            if (removeLock.current === ticket) removeLock.current = 0;
        }
    };

    // Several jobs of one bot run at once. A message sent while a run is
    // already admitted starts beside it; neither turn is cancelled to make
    // room. The queue only keeps send order while an earlier line is still
    // being read, and it holds desktop work while the person has the keyboard.
    // MaClawSrv keeps each run's supplements on that run, so a new job is not
    // written into the one already going.
    const queueRef = useRef<Map<string, QueuedSend[]>>(new Map());
    // Readings finish out of order. Slots keep the order the person sent them,
    // so a fast later reading cannot run before an earlier one.
    // verbatim marks a queue entry whose reading already failed once: this
    // person chose their own words, so the queue must not read it again.
    type ReadAhead = { text: string; phase: BotPhase; settled: boolean; enqueue: boolean; drop?: boolean; wanted?: boolean; verbatim?: boolean; literal?: boolean; prepared?: PreparedTurn };
    const readAheadRef = useRef<Map<string, ReadAhead[]>>(new Map());
    // Set only while a stop is still deciding whether a live run exists.
    // Cleared before the cancel request returns, after the old slots are marked.
    const stopHoldRef = useRef<Set<string>>(new Set());
    const stopWatchRef = useRef<Map<string, number>>(new Map());
    // Classification for the line now being read. skip means work was idle,
    // so a later "stopped" sentence is not a cancel.
    const stopClassRef = useRef<Map<string, string>>(new Map());
    const stopForTakeoverRef = useRef<(botId: string) => void>(() => {});
    useEffect(() => () => {
        for (const timer of stopWatchRef.current.values()) window.clearTimeout(timer);
    }, []);
    // drainIfIdle and releaseReadAhead are defined further down. Stop fills
    // these in before any click, so a held queue can be put back without a
    // forward call.
    const followUps = {
        drain(botId: string) { void botId; },
        release(ownerId: string, botId: string) { void ownerId; void botId; },
    };

    const dropAutoPanel = (botId: string) => {
        // This turn failed before it had a desktop. Another job already on
        // screen, or a login the person is still using, keeps the picture.
        const sibling = [...pendingRef.current.values()].some(value => value.botId === botId && !value.settled);
        const personHolds = transcriptForBot(userId, botId).some(item => messageHoldsTheComputer(item));
        if (sibling || personHolds || latchRef.current[botId]) return;
        setDesktopPanels(prev => prev[botId] === 'user' ? prev : { ...prev, [botId]: 'off' });
        setLiveDesktop(prev => prev[botId] ? { ...prev, [botId]: undefined } : prev);
        setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        latchRef.current[botId] = false;
        delete latchRequestRef.current[botId];
    };

    // verbatim starts the turn from the person's own words, with no reading.
    // The reading is a helper for the turn, not a gate on it: once it has
    // failed and this person has chosen to send what they typed, that choice
    // is the order.
    const personHoldReason = (botId: string) => {
        const items = transcriptForBot(userId, botId);
        for (let i = items.length - 1; i >= 0; i--) {
            const reason = String(items[i]?.attentionReason || '').trim();
            if (reason && items[i] && messageHoldsTheComputer(items[i])) return reason;
        }
        return String(liveDesktop[botId]?.attentionReason || '').trim();
    };
    // GetActiveDesktopRuns drops an empty run id, so 「刚接下」 comes from the
    // driving flag instead. A timeout is not the same as an empty list.
    const runsOnThisDesktop = async (botId: string) => {
        const rows = await withinBudget(
            GetActiveDesktopRuns(botId) as Promise<Array<{ run_id?: string; task_text?: string; waiting_for_user?: boolean }> | null>,
            200,
        );
        const local = (rows || []).flatMap(item => {
            const runId = String(item?.run_id || '').trim();
            if (!runId) return [];
            const named = oneLine(stripConfirmedOrderLead(String(item?.task_text || '')));
            const title = desktopBotControlText(named) ? '' : named || runId;
            return [{ runId, title, waiting: item?.waiting_for_user === true }];
        });
        if (local.length > 0) return local;
        // This window only knows runs it started. A run from a schedule, an
        // earlier session of the app, or another device is still on Hub, the
        // same list the 任务 tab reads.
        const remote = await withinBudget(ListDesktopBotActiveRuns(botId) as Promise<DesktopBotActiveRunRow[] | null>, 5000);
        if (!remote) return rows ? local : undefined;
        return remote.flatMap(item => {
            const runId = String(item?.run_id || '').trim();
            if (!runId || item?.status !== 'running') return [];
            const named = oneLine(stripConfirmedOrderLead(String(item?.task || '')));
            const title = desktopBotControlText(named) ? '' : named || runId;
            return [{ runId, title, waiting: item?.waiting_for_user === true }];
        });
    };
    // The one job the person could be continuing, as Hub sees it, and the
    // step it is on. This window only knows the runs it started, so its own
    // list cannot say which job they mean. No answer means "not sure": the
    // server's decision writes that line instead, because the server has the
    // conversation and knows which job it resumes.
    const soleHubRunningJob = async (botId: string): Promise<{ job: string; step: string } | null> => {
        const rows = await withinBudget(ListDesktopBotActiveRuns(botId) as Promise<DesktopBotActiveRunRow[] | null>, 800);
        if (!rows) return null;
        const jobs = rows.filter(row => {
            if (!row || row.stale) return false;
            // An open commitment can be picked back up at any status, so it
            // counts as a job the words could mean.
            if (String(row.commitment_id || '').trim()) return true;
            const status = String(row.status || '').trim();
            return status === 'running' || status === 'in_progress' || status === 'verifying';
        });
        if (jobs.length !== 1) return null;
        const job = oneLine(stripConfirmedOrderLead(String(jobs[0]?.task || ''))).slice(0, 120);
        if (!job || desktopBotControlText(job)) return null;
        const step = oneLine(String(jobs[0]?.step || jobs[0]?.next_step || '')).slice(0, 80);
        return { job, step };
    };
    // Take the queue out before any await. A reading that settles during the
    // lookup must not start the next order. Nothing is restored until we know
    // there is no run to cancel, and a stop does not leave the hold behind.
    const holdFollowUps = (botId: string) => {
        stopHoldRef.current.add(botId);
        const queued = [...(queueRef.current.get(botId) || [])];
        queueRef.current.delete(botId);
        const slots = readAheadRef.current.get(`${userId}\0${botId}`) || [];
        const hadNext = queued.length > 0 || slots.some(slot => !slot.settled || !!slot.wanted || !!slot.enqueue);
        for (const slot of slots) {
            slot.drop = true;
            slot.enqueue = false;
        }
        let released = false;
        const release = (keepDropped: boolean) => {
            if (released) return;
            released = true;
            if (!keepDropped) {
                for (const slot of slots) {
                    slot.drop = false;
                    if (slot.settled && slot.wanted) slot.enqueue = true;
                }
                if (queued.length > 0) {
                    const current = queueRef.current.get(botId) || [];
                    queueRef.current.set(botId, [...queued, ...current]);
                }
            }
            stopHoldRef.current.delete(botId);
            if (!keepDropped && userIdRef.current === userId) {
                followUps.release(userId, botId);
                followUps.drain(botId);
            }
        };
        return { hadNext, release };
    };
    // hint is the person's own words about which task they mean. It goes to
    // Hub with the question, so the answer is about that task and not about
    // whatever ran last. An empty hint asks for the recent runs, which is
    // what a question without a task name means.
    const statusSpokenRun = async (ownerId: string, botId: string, hint: string): Promise<string> => {
        const local = await runsOnThisDesktop(botId);
        if (userIdRef.current !== ownerId) return '';
        const running = local?.filter(run => !run.waiting) || [];
        if (local && running.length > 0) return desktopBotRunningSentence(running.map(run => run.title), lang);
        if (local && local.length > 0) return desktopBotWaitingSentence(personHoldReason(botId), lang);
        // The run list already waited. Driving can flip during that wait, and
        // this closure still holds the previous render. The ref is updated
        // with the event, before React renders.
        if (desktopRunByBotRef.current[botId]) return desktopBotAdmittingSentence(lang);
        const remote = String(await withinBudget(QueryDesktopBotTaskStatus(botId, hint, lang), 800) || '').trim();
        if (userIdRef.current !== ownerId) return '';
        return remote || desktopBotStatusUnreachableSentence(lang);
    };
    const stopSpokenRun = async (ownerId: string, botId: string, held: { hadNext: boolean; release: (keepDropped: boolean) => void }, kind: 'stop' | 'pause' = 'stop', asked = true, said = ''): Promise<string> => {
        const local = await runsOnThisDesktop(botId);
        if (userIdRef.current !== ownerId) {
            held.release(false);
            return '';
        }
        const admitting = !!desktopRunByBotRef.current[botId];
        if (!local || local.length === 0) {
            if (admitting && kind === 'pause') {
                held.release(false);
                try {
                    await ArmDesktopBotAdmitPause(botId, asked ? 'pause' : 'takeover');
                } catch {
                    return desktopBotStopFailedSentence('', lang);
                }
                if (userIdRef.current !== ownerId) return '';
                return lang.startsWith('zh') ? '先暂停了。交还或说继续后，同一项接着做。' : 'Paused. Hand it back or say continue, and the same task goes on.';
            }
            if (admitting) {
                // Hub names the run only when the admit call returns, which
                // can take the whole 45-minute budget. Arm the cancel now
                // and drop the next order. The admit path cancels that id.
                held.release(true);
                let reason = '';
                try {
                    await ArmDesktopBotAdmitCancel(botId);
                } catch (error) {
                    reason = failureMessage(error).trim();
                }
                if (userIdRef.current !== ownerId) return '';
                if (reason) return desktopBotLine('stop_failed', { lang, persona: personaForBot(ownerId, botId), recent: recentChat(ownerId, botId), instruction: reason }, desktopBotStopFailedSentence(reason, lang));
                return finishStop(ownerId, botId, [], held.hadNext, kind, asked, said);
            }
            held.release(false);
            if (!local) return desktopBotStatusUnreachableSentence(lang);
            return desktopBotLine('idle', { lang, persona: personaForBot(ownerId, botId), recent: recentChat(ownerId, botId) }, desktopBotStopIdleSentence(lang));
        }
        const hadNext = held.hadNext;
        if (kind === 'pause') {
            held.release(false);
            let reason = '';
            const why = asked ? 'pause' : 'takeover';
            for (const run of local) {
                try {
                    await PauseDesktopBotRun(botId, run.runId, why, 0);
                } catch (error) {
                    reason = failureMessage(error).trim();
                    break;
                }
            }
            if (userIdRef.current !== ownerId) return '';
            if (reason) return desktopBotLine('stop_failed', { lang, persona: personaForBot(ownerId, botId), recent: recentChat(ownerId, botId), instruction: reason }, desktopBotStopFailedSentence(reason, lang));
            if (!asked) return '';
            return lang.startsWith('zh') ? '先暂停了。交还或说继续后，同一项接着做。' : 'Paused. Hand it back or say continue, and the same task goes on.';
        }
        held.release(true);
        let reason = '';
        for (const run of local) {
            try {
                await CancelDesktopBotRun(botId, run.runId);
            } catch (error) {
                reason = failureMessage(error).trim();
                break;
            }
        }
        if (userIdRef.current !== ownerId) return '';
        if (reason) return desktopBotLine('stop_failed', { lang, persona: personaForBot(ownerId, botId), recent: recentChat(ownerId, botId), instruction: reason }, desktopBotStopFailedSentence(reason, lang));
        return finishStop(ownerId, botId, local.map(run => run.title), hadNext, kind, asked, said);
    };
    const desktopOperating = (botId: string, rows: Array<{ runId: string }> | undefined) => {
        if (!rows) return true;
        if (rows.length > 0) return true;
        return !!desktopRunByBotRef.current[botId];
    };
    const releaseStoppedTurns = (ownerId: string, botId: string) => {
        // A line still being read has not reached the desktop. Settling it
        // here would drop that send. Admitted bubbles are the run we just
        // confirmed idle, and they are what keeps 「工作中」 on the header.
        for (const [key, value] of pendingRef.current) {
            if (value.botId !== botId || value.settled || !value.admitted) continue;
            value.settled = true;
            pendingRef.current.delete(key);
            clearLiveBotTurn(ownerId, botId, value.messageId);
        }
        setActivityByBot(prev => {
            if (!(botId in prev)) return prev;
            const next = { ...prev };
            delete next[botId];
            return next;
        });
        setDesktopBusyByBot(prev => {
            if (!(botId in prev)) return prev;
            const next = { ...prev };
            delete next[botId];
            return next;
        });
        if (desktopRunByBotRef.current[botId]) {
            const next = { ...desktopRunByBotRef.current };
            delete next[botId];
            desktopRunByBotRef.current = next;
            setDesktopRunByBot(next);
        }
        return transcriptForBot(ownerId, botId).map(item => {
            if (item.role !== 'assistant' || !item.pending) return item;
            const ticket = item.requestId || '';
            const slot = ticket ? pendingRef.current.get(ticket) : undefined;
            if (slot && slot.botId === botId && !slot.settled) return item;
            return { ...item, pending: false };
        });
    };
    const confirmedStopSentence = (titles: string[], hadNext: boolean, kind: 'stop' | 'pause', ownerId = '', botId = '') => (
        desktopBotLine(kind === 'pause' ? 'pause' : 'stopped', { lang, persona: ownerId && botId ? personaForBot(ownerId, botId) : undefined, running_task: titles.join(' / '), recent: ownerId && botId ? recentChat(ownerId, botId) : undefined, status: { stop_reason: kind === 'pause' ? 'paused at their request' : 'stopped at their request', last_task: titles.join(' / ') || undefined } },
            kind === 'pause' ? desktopBotPauseAskSentence(lang) : desktopBotStoppedSentence(titles, hadNext, lang))
    );
    const watchUntilIdle = (ownerId: string, botId: string, titles: string[], hadNext: boolean, kind: 'stop' | 'pause') => {
        const previous = stopWatchRef.current.get(botId);
        if (previous) window.clearTimeout(previous);
        let tries = 0;
        let settled = false;
        const startedAt = Date.now();
        // The timer handle lives in stopWatchRef so a newer watch for the same
        // bot can replace this one, and so the cleanup paths can cancel it.
        let timer = 0;
        const clear = () => {
            window.clearTimeout(timer);
            if (stopWatchRef.current.get(botId) === timer) stopWatchRef.current.delete(botId);
        };
        const schedule = (delay: number) => {
            timer = window.setTimeout(() => {
                if (settled) return;
                void check();
            }, delay);
            stopWatchRef.current.set(botId, timer);
        };
        const check = async () => {
            tries += 1;
            const attempt = tries;
            void (async () => {
                const rows = await runsOnThisDesktop(botId);
                if (settled || stopWatchRef.current.get(botId) !== timer) return;
                if (userIdRef.current !== ownerId) {
                    settled = true;
                    clear();
                    return;
                }
                const withinWindow = Date.now() - startedAt < DESKTOP_STOP_WATCH_WINDOW_MS;
                if (desktopOperating(botId, rows) && attempt < DESKTOP_STOP_WATCH_TRIES && withinWindow) {
                    schedule(desktopStopWatchDelay(attempt));
                    return;
                }
                settled = true;
                clear();
                if (userIdRef.current !== ownerId) return;
                if (desktopOperating(botId, rows)) {
                    // The admit can outlast the watch. The stop was still
                    // asked for, so the working row must not stay up; no
                    // sentence claims it has stopped.
                    commit(botId, releaseStoppedTurns(ownerId, botId));
                    return;
                }
                commit(botId, releaseStoppedTurns(ownerId, botId));
                const line = await confirmedStopSentence(titles, hadNext, kind, ownerId, botId);
                if (userIdRef.current !== ownerId) return;
                commit(botId, [...transcriptForBot(ownerId, botId), { id: messageID(), role: 'assistant', content: line, chat: true }]);
            })();
        };
        // The first check keeps the old 150 ms cadence, so a stop that lands
        // immediately is still confirmed on the same beat as before.
        schedule(DESKTOP_STOP_WATCH_FAST_MS);
    };
    // The spoken stop is the verified state. A cancel that has not cleared
    // the run list or the driving flag is still stopping, and the confirmation
    // arrives only after that check comes back empty. The cleared bubbles are
    // written before that sentence, so 「工作中」 and 「正在看屏幕」 leave with it.
    // asked is true only when the person asked for this stop (typed it, said
    // it, or pressed pause). A stop made for a takeover says nothing until
    // the run is idle. The still-stopping update is written by the model in
    // the bot's voice; the minimal line is used only when that fails.
    const finishStop = async (ownerId: string, botId: string, titles: string[], hadNext: boolean, kind: 'stop' | 'pause' = 'stop', asked = true, said = '') => {
        const rows = await runsOnThisDesktop(botId);
        if (userIdRef.current !== ownerId) return '';
        if (desktopOperating(botId, rows)) {
            watchUntilIdle(ownerId, botId, titles, hadNext, kind);
            if (!asked) return '';
            const line = await desktopBotStoppingLine({ lang, message: said, persona: personaForBot(ownerId, botId), running_task: titles.join(' / '), recent: recentChat(ownerId, botId) });
            if (userIdRef.current !== ownerId || !stopWatchRef.current.has(botId)) return '';
            return line;
        }
        commit(botId, releaseStoppedTurns(ownerId, botId));
        return confirmedStopSentence(titles, hadNext, kind, ownerId, botId);
    };
    // No pending bubble, so this answer is not the working row
    // 「正在一点点推进」. The question itself is an ordinary user line.
    // A queued copy is already in the thread.
    const answerDesktopControl = (botId: string, content: string, control: 'status' | 'stop' | 'pause', mode: 'now' | 'fromQueue' | 'quiet', source = 'person') => {
        if (control !== 'status') {
            try {
                void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-bot-stop', ev: control, source, mode, bot: botId })).catch(() => undefined);
            } catch {
                // diagnostics never block a stop
            }
        }
        if (mode === 'now') {
            const prior = transcriptForBot(userId, botId);
            commit(botId, [...prior, { id: messageID(), role: 'user', content, createdAt: Date.now() }]);
        }
        const ownerId = userId;
        // One stop at a time per bot. Repeated taps while the first stop is
        // still resolving would each add a reply for the same stop.
        if ((control === 'stop' || control === 'pause') && stopInFlightRef.current.has(botId)) return;
        if (control === 'stop' || control === 'pause') stopInFlightRef.current.add(botId);
        const held = control === 'stop' || control === 'pause' ? holdFollowUps(botId) : undefined;
        void (async () => {
          try {
            const answer = (control === 'stop' || control === 'pause') && held
                ? await stopSpokenRun(ownerId, botId, held, control === 'pause' ? 'pause' : 'stop', source !== 'takeover', content)
                : await statusSpokenRun(ownerId, botId, content);
            if (userIdRef.current !== ownerId || !answer) return;
            const stored = transcriptForBot(ownerId, botId);
            commit(botId, [...stored, { id: messageID(), role: 'assistant', content: answer, chat: true }]);
          } finally {
            if (control === 'stop' || control === 'pause') stopInFlightRef.current.delete(botId);
          }
        })();
    };
    stopForTakeoverRef.current = (botId: string) => answerDesktopControl(botId, '', 'pause', 'quiet', 'takeover');

    const deliverCross = async (botId: string, cross: { kind: string; target: string; text: string; order: string }) => {
        const self = botsRef.current.find(item => item.id === botId);
        const label = desktopBotAskingLabel(cross.target, botsRef.current);
        setAskingByBot(prev => ({ ...prev, [botId]: label }));
        try {
            if (!self?.primary) return { content: DESKTOP_BOT_NOT_PRIMARY, ask: false, noticeBots: undefined as DesktopBotNoticeBot[] | undefined };
            const posted = await PostDesktopBotCross(botId, cross.kind, cross.target, cross.text, cross.order, '');
            if (!posted || posted.ask || !posted.posted) {
                return { content: String(posted?.ask || '').trim() || '你要跟哪一个 MBot 说，说什么？', ask: true, noticeBots: undefined as DesktopBotNoticeBot[] | undefined };
            }
            for (const note of posted.notes || []) {
                const id = String(note?.id || '').trim();
                if (id) markDesktopBotNotice(userId, `${id}:from`);
            }
            const names = (posted.names || []).map(name => String(name || '').trim()).filter(Boolean);
            const noticeBots = names.length > 1
                ? (posted.notes || []).map((note, index) => ({ id: String(note?.target || index), name: names[index] || String(note?.target || '') })).filter(item => item.name)
                : undefined;
            return { content: String(posted.primary_line || '').trim() || names.join('、'), ask: false, noticeBots };
        } catch (error) {
            const raw = failureMessage(error).trim();
            return { content: raw || DESKTOP_BOT_NOT_PRIMARY, ask: false, noticeBots: undefined as DesktopBotNoticeBot[] | undefined };
        } finally {
            setAskingByBot(prev => {
                if (!prev[botId]) return prev;
                const next = { ...prev };
                delete next[botId];
                return next;
            });
        }
    };

    const sayTypedConfirm = (botId: string) => {
        const prior = transcriptForBot(userId, botId);
        commit(botId, [...prior, { id: messageID(), role: 'assistant', content: desktopBotTypedConfirmSentence(lang), chat: true }]);
    };
    const startTask = (botId: string, content: string, phase: BotPhase, mode: 'now' | 'fromQueue', verbatim = false, prepared?: PreparedTurn, literal = false, continueSession = '', wirePhase?: BotPhase | '', askRun = '') => {
        // A stop watch left from an earlier stop belongs to that stop. It
        // must not release or answer for the job starting now.
        const leftover = stopWatchRef.current.get(botId);
        if (leftover && !desktopBotLocalControl(content)) {
            window.clearTimeout(leftover);
            stopWatchRef.current.delete(botId);
        }
        // A choice is the words on the button. 停下 is one of those words,
        // not the stop command, and it is not read again as a new order.
        if (literal) verbatim = true;
        if (!literal && content.trim() === CONFIRM_COMMAND) {
            sayTypedConfirm(botId);
            return;
        }
        const turnPhase = phaseFor(content, phase);
        // A second job starts beside one that is already going. It must not
        // take the keyboard or the desktop watch away from that job. Only the
        // first job, or the continuation that the person asked to resume,
        // takes this bot's keyboard back. Another bot's desktop stays as it is.
        const siblingLive = [...pendingRef.current.values()].some(value => value.botId === botId && !value.settled);
        const takingKeyboard = !siblingLive || content.trim() === RETURN_COMMAND;
        if (!siblingLive) {
            setActivityByBot(prev => {
                if (!(botId in prev)) return prev;
                const next = { ...prev };
                delete next[botId];
                return next;
            });
        }
        const hubRuns = activeRunsByBot[botId] || [];
        const hubKnown = hubReachableByBot[botId] === true;
        let prior = reattachStalePending(transcriptForBot(userId, botId), hubKnown ? hubRuns : []);
        prior = prior.map(item => {
            // A turn this page already admitted stays live, however old the
            // bubble looks. Clearing it here would cancel the other job on
            // screen the moment a second one starts. A bubble Hub still lists
            // by run id stays too: the clock does not retire a live run.
            const ticket = item.requestId || '';
            const live = ticket !== '' && pendingRef.current.get(ticket)?.settled === false;
            const listed = !!item.runId && hubRuns.some(row => row.run_id === item.runId && !row.stale);
            if (item.role === 'assistant' && item.pending && pendingReplyIsStale(item) && !live && !listed) {
                return { ...clearMessageHandoff(item), pending: false, content: item.content || text.userControl };
            }
            if (takingKeyboard && !item.pending && messageHoldsTheComputer(item)) return clearMessageHandoff(item);
            return item;
        });
        const earlier = earlierUserAsks(prior, content, mode);
        const assistantId = messageID();
        const turnRequestId = newDesktopBotTurnRequestID();
        // The durable turn key is on the bubble before the network call starts.
        // Unlike a local placeholder, it survives a reload in the admission
        // window and is the same client_message_id Hub/MaClawSrv idempotency uses.
        const assistantMessage: DesktopBotMessage = { id: assistantId, role: 'assistant', content: '', pending: true, phase: turnPhase, requestId: turnRequestId };
        const userMessage: DesktopBotMessage = { id: messageID(), role: 'user', content, phase: turnPhase, createdAt: Date.now() };
        const next = mode === 'now' ? [...prior, userMessage, assistantMessage] : [...prior, assistantMessage];
        rememberMessages(botId, next);
        noteLiveBotTurn(userId, botId, assistantMessage.id);
        if (takingKeyboard) {
            clearLiveFlags(botId);
            setTakeoverByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
            setTakeoverHoldByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        }
        const pending: PendingSend = { botId, messageId: assistantMessage.id, settled: false, admitted: false };
        const ticket = assistantMessage.requestId || `local:${assistantMessage.id}`;
        pendingRef.current.set(ticket, pending);
        const ownerId = userId;
        // loadGen only tells a stale bot-list response to drop itself. It
        // moves when that request is disposed. Disposal is not a new login.
        // This turn stops only when the login it captured is no longer the
        // one on screen.
        const ownerLeft = () => userIdRef.current !== ownerId;
        const failPending = (raw: string) => {
            if (pending.settled) return;
            pending.settled = true;
            pendingRef.current.delete(ticket);
            clearLiveBotTurn(ownerId, botId, assistantMessage.id);
            const stored = transcriptForBot(ownerId, botId);
            // Nothing was sent. Without a phase this stays a side note, so a
            // confirmation that is still waiting keeps its button.
            commit(botId, stored.map(item => item.id === assistantMessage.id ? { ...item, content: '', pending: true, failed: true, phase: undefined } : item));
            upgradeLine(ownerId, botId, assistantMessage.id, 'error', raw, content.trim(), { stop_reason: raw });
            dropAutoPanel(botId);
            drainIfIdle(botId);
        };
        // No reading was made, so this turn has not started and nothing was
        // sent. The bubble keeps the sentence that was typed and offers the
        // two ways out: read again, or send those words exactly as they are.
        const parkNoReading = (kind: NoReading) => {
            if (pending.settled) return;
            pending.settled = true;
            pendingRef.current.delete(ticket);
            clearLiveBotTurn(ownerId, botId, assistantMessage.id);
            const stored = transcriptForBot(ownerId, botId);
            commit(botId, stored.map(item => item.id === assistantMessage.id
                ? { ...item, ...noReadingReply(kind, text, content, turnPhase), pending: false }
                : item));
            dropAutoPanel(botId);
            drainIfIdle(botId);
        };
        // The message was meant for a run and no run took it — the run had
        // ended, or several were live and picking one would have been a guess.
        // The reason is shown and the words are parked so one click sends them
        // as a new turn; nothing here decides for the person.
        const parkUnrouted = (reason: string, words: string, phase: BotPhase) => {
            if (pending.settled) return;
            pending.settled = true;
            pendingRef.current.delete(ticket);
            clearLiveBotTurn(ownerId, botId, assistantMessage.id);
            const stored = transcriptForBot(ownerId, botId);
            commit(botId, stored.map(item => item.id === assistantMessage.id ? {
                ...item,
                content: reason,
                pending: false,
                failed: true,
                phase: undefined,
                noReading: { text: words, phase, kind: 'unrouted' },
            } : item));
            dropAutoPanel(botId);
            drainIfIdle(botId);
        };
        // Reading the message can take the whole model timeout. If the account
        // changes in that time, the order stays with the account that wrote it.
        const leaveAccount = () => {
            if (pending.settled) return;
            pending.settled = true;
            pendingRef.current.delete(ticket);
            clearLiveBotTurn(ownerId, botId, assistantMessage.id);
            const stored = transcriptForBot(ownerId, botId);
            saveBotMessages(ownerId, botId, stored.map(item => item.id === assistantMessage.id ? { ...item, content: text.accountChanged, pending: false, failed: true, phase: undefined } : item));
        };
        const bubbleGone = () => {
            if (pending.settled) return true;
            const visible = messagesByBotRef.current[botId] ?? transcriptForBot(ownerId, botId);
            if (visible.some(item => item.id === assistantMessage.id && item.pending)) return false;
            sendDiag('bubble_gone');
            pending.settled = true;
            pendingRef.current.delete(ticket);
            clearLiveBotTurn(ownerId, botId, assistantMessage.id);
            return true;
        };
        // ackSaid: a first reply (the reading's sentence or a written line)
        // is already on its way, so a stock line is not needed.
        let ackSaid = false;
        // While the first sentence is still being written, the status row
        // says 正在理解你的话. The chat stays empty until that sentence
        // arrives. The neutral line is posted only when the wait ends with
        // nothing (Daniel 11-12: a stock line such as 「收到，正在看。」 read
        // as a template).
        let understandingShown = false;
        const endUnderstanding = () => {
            if (!understandingShown) return;
            understandingShown = false;
            markUnderstanding(botId, false);
        };
        // One ack bubble per command. A model line already on screen is not
        // followed by the neutral line. The neutral line lands only when the
        // wait produced nothing.
        bindAckCommand(ackCommandsRef.current, botId, [userMessage.id, assistantMessage.id, ticket]);
        const putAckLine = (stored: DesktopBotMessage[], line: string, chips?: string[], anchorId?: string) => {
            const bubbleId = anchorId || assistantMessage.id;
            const bubble = stored.find(item => item.id === bubbleId);
            const keys = bindAckCommand(ackCommandsRef.current, botId, [userMessage.id, bubble?.requestId, bubbleId, ticket]);
            const next = landFirstAck(stored, keys, line, lang, messageID, chips, true);
            if (!desktopBotIsPlaceholderAck(line, lang)) {
                ackSaid = true;
                endUnderstanding();
            }
            return next;
        };
        // One wait for the model's sentence. The neutral line is committed
        // only when that wait returns nothing; it is not posted first and
        // then replaced. landFirstAck keeps a sentence that already arrived
        // (the server's admission) and ignores a later neutral line.
        const postLaterAck = (botId: string, anchorId: string, ctx: DesktopBotAckContext, chips?: string[]) => {
            ackSaid = true;
            if (!understandingShown) {
                understandingShown = true;
                markUnderstanding(botId, true);
            }
            void desktopBotAck({ ...ctx, late: true }, undefined, DESKTOP_BOT_LATE_ACK_BUDGET_MS).then(line => {
                endUnderstanding();
                if (pending.settled || userIdRef.current !== ownerId) return;
                const stored = transcriptForBot(ownerId, botId);
                const next = putAckLine(stored, line, chips, anchorId);
                if (next !== stored) commit(botId, next);
            });
        };
        const sendDiag = (stage: string, extra: Record<string, unknown> = {}) => {
            void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-bot-send', ev: stage, bot: botId, ...extra })).catch(() => undefined);
        };
        void (async () => {
            sendDiag('async_enter');
            let instruction = '';
            let told = '';
            let options: string[] = [];
            let understoodForAck: Record<string, unknown> = {};
            let sendPhase: BotPhase | '' = wirePhase !== undefined ? desktopBotWirePhase(wirePhase) : phase;
            if (verbatim) {
                // No reading was made. The person asked for their own words,
                // and those words are still the clearest order there is.
                instruction = content.trim();
            } else if (prepared && prepared.instruction.trim() && (content.trim() === CONFIRM_COMMAND || sameContext(earlier, prepared.earlier))) {
                // A prepared confirm already holds the arrangement they approved.
                // Any other prepared line was read while it waited; a new line
                // that arrived in that wait is read again. An empty instruction
                // is not an order, so it falls through and is read.
                if (ownerLeft()) {
                    leaveAccount();
                    return;
                }
                if (bubbleGone()) return;
                told = prepared.told;
                instruction = prepared.instruction;
                if (prepared.persona) {
                    keepPersona(ownerId, botId, prepared.persona);
                    void PersistDesktopBotPreference(botId, prepared.persona).catch(() => undefined);
                }
                if (prepared.pace === 'direct' && turnPhase !== 'execute') {
                    const stored = transcriptForBot(ownerId, botId);
                    commit(botId, stored.map(item => item.id === assistantMessage.id ? { ...item, phase: 'execute' as const } : item));
                }
                sendPhase = prepared.pace === 'direct' ? 'execute' : turnPhase;
            } else {
                // The server reads the words. This page forwards them as typed.
                instruction = content.trim();
            }
            if (ownerLeft()) {
                sendDiag('owner_left');
                leaveAccount();
                return;
            }
            if (bubbleGone()) return;
            // The model's own sentence goes in now. With none, the work still
            // starts now and a model-written line is placed above the wait
            // bubble when it arrives (WriteDesktopBotAck). A button accept is
            // verbatim and must not grow another bubble.
            const u = understoodForAck;
            const str = (a: unknown, b: unknown) => String(a ?? b ?? '').trim();
            // A plain "I'm on it" line is filler: the status row already shows
            // the bot working. Speak first only when the line carries something
            // the person can use: an assumption, real options, files, a fallback.
            const ackFiles = splitAckMaterials(content).paths;
            const worthSaying = sendPhase !== 'execute' || desktopAckWorthSaying({
                unclear: str(u.unclear, u.Unclear), assumption: str(u.assumption, u.Assumption),
                options: options.length, files: ackFiles.length, fallback: !!str(u.fallback, u.Fallback),
            });
            // After the receipt, a late reading's sentence still replaces
            // that receipt in place so the person sees the understanding
            // that arrived, without a second first-reply bubble.
            const sentence = told.trim();
            // A stock receipt already on screen is always upgraded: left
            // alone it was the bot's only, mechanical first reply.
            const earlyAckPosted = !sentence && !verbatim && sendPhase === 'execute' && worthSaying;
            const acceptAckCtx: DesktopBotAckContext = {
                kind: 'accept', message: content, lang, persona: personaForBot(ownerId, botId),
                goal: str(u.goal, u.Goal), instruction,
            };
            // 继续 is not a new job. Its line names the job that is being
            // picked back up, in that job's own words, so the person can
            // tell the bot knows what it is continuing. The work card is
            // left out: it would only repeat 继续.
            const continuingAckCtx = (job: string, step?: string): DesktopBotAckContext => ({
                ...acceptAckCtx, kind: 'continuing', goal: '', instruction: '',
                running_task: job, status: step ? { current_step: step } : undefined,
                recent: recentChat(ownerId, botId),
            });
            // Hub's list is asked while the local probe is still in flight:
            // both answers are needed before the line can be written, and the
            // order must not wait for two round trips one after the other.
            const hubSoleJob = isBareContinue(content) ? soleHubRunningJob(botId).catch(() => null) : null;
            // A message sent while another run of this bot is live is first
            // decided (fold into it, change it, stop it, or a separate job);
            // its one first line then says which (rule 3), so the ordinary
            // accept line is held back until that decision.
            let liveRuns: Array<{ run_id?: string; task_text?: string; waiting_for_user?: boolean }> = [];
            try {
                sendDiag('probe_begin');
                // This probe is only a fold hint. A Wails bridge call that never
                // settles must not hold the person's words back from Hub.
                liveRuns = (await withinBudget(GetActiveDesktopRuns(botId) as Promise<typeof liveRuns>, 800)) || [];
                sendDiag('probe_end', { runs: liveRuns.length });
            } catch {
                sendDiag('probe_error');
                liveRuns = [];
            }
            const foldCandidates = liveRuns.filter(item => item && !item.waiting_for_user && String(item.run_id || '').trim() !== '');
            // The job this window knows about, newest first. It is what the
            // line for a new order names as the work already under way.
            const runningTask = String(foldCandidates[0]?.task_text || '');
            // Exactly one job means there is nothing to guess: the line can
            // name it. Zero or several means nobody can tell which one they
            // mean, and a name here would be a guess. Hub's list is the only
            // one that knows every job: this window sees the runs it started.
            // Two jobs here are two jobs on Hub as well, so that case needs
            // no second round trip.
            const soleRunning = hubSoleJob && foldCandidates.length <= 1 ? await hubSoleJob : null;
            // A bare 继续 is not a new order. Its line names the job that is
            // being picked back up. When nobody can name exactly one job it
            // stays quiet and the server's decision writes that line instead:
            // the server has the conversation and knows which job it resumes,
            // so the sentence and the work agree.
            const continueFirstLine = (bot: string, anchor: string): boolean => {
                if (!isBareContinue(content)) return false;
                if (soleRunning) postLaterAck(bot, anchor, continuingAckCtx(soleRunning.job, soleRunning.step), undefined);
                else endUnderstanding();
                return true;
            };
            // The reading already failed (model down or unparseable): the
            // fold check uses the same models, so it would only hold the
            // person's words back. Send them as their own job.
            const readingFailed = !!String(understoodForAck.fallback ?? understoodForAck.Fallback ?? '').trim();
            const deferFirst = foldCandidates.length > 0 && !!content && !readingFailed && !verbatim && sendPhase === 'execute';
            // Single-authority ack: do NOT run local WriteDesktopBotAck before
            // Hub's /bot-intake decides the route. Otherwise a message Hub
            // settles as chat (reply), status, ask, or error gets a premature
            // "I'm on it" bubble claiming a task started when nothing ran.
            // Only fall back to local WriteDesktopBotAck once Hub confirms a
            // deferred task admission and sent no authoritative intake ack.
            const postAdmittedFallbackAck = (stored: DesktopBotMessage[]) => {
                const anchorIdx = stored.findIndex(item => item.id === assistantMessage.id);
                if (anchorIdx > 0 && stored[anchorIdx - 1]?.ack === true) {
                    ackSaid = true;
                    endUnderstanding();
                    return;
                }
                if (earlyAckPosted && !deferFirst) {
                    postLaterAck(botId, assistantMessage.id, {
                        kind: 'accept',
                        message: content,
                        lang,
                        persona: personaForBot(ownerId, botId),
                        goal: str(u.goal, u.Goal),
                        instruction,
                        unclear: str(u.unclear, u.Unclear),
                        assumption: str(u.assumption, u.Assumption),
                        options: options.length >= 2 ? options : undefined,
                        files: ackFiles.map(item => item.split('/').pop() || item),
                        fallback: !!str(u.fallback, u.Fallback),
                    }, options.length >= 2 ? options : undefined);
                    return;
                }
                if (deferFirst) {
                    if (sentence && sentence !== content.trim()) {
                        ackSaid = true;
                        commit(botId, putAckLine(transcriptForBot(ownerId, botId), sentence, options.length >= 2 ? options : undefined, assistantMessage.id));
                        endUnderstanding();
                    } else if (!continueFirstLine(botId, assistantMessage.id)) {
                        postLaterAck(botId, assistantMessage.id, { ...acceptAckCtx, kind: 'accept', running_task: runningTask || undefined, files: ackFiles.map(item => item.split('/').pop() || item) }, options.length >= 2 ? options : undefined);
                    }
                } else if (desktopAckOwedOnDispatch({ sentence, verbatim, phase: sendPhase || phase, earlyAckPosted })) {
                    if (!continueFirstLine(botId, assistantMessage.id)) {
                        postLaterAck(botId, assistantMessage.id, { ...acceptAckCtx, files: ackFiles.map(item => item.split('/').pop() || item) }, options.length >= 2 ? options : undefined);
                    }
                } else {
                    endUnderstanding();
                }
            };
            if (sentence && sentence !== content.trim() && !deferFirst) {
                ackSaid = true;
                const stored = transcriptForBot(ownerId, botId);
                commit(botId, putAckLine(stored, sentence, options.length >= 2 ? options : undefined, assistantMessage.id));
            }
            if (ownerLeft() || bubbleGone()) {
                if (ownerLeft()) leaveAccount();
                return;
            }
            if (pending.settled || ownerLeft() || bubbleGone()) {
                if (ownerLeft()) leaveAccount();
                return;
            }
            // Admitted only once this line is actually a new job. Until then
            // a later line stays behind it, so a supplement is not overtaken
            // by the next command.
            pending.admitted = true;
            // This bot's desktop is already driving, so it does not take this
            // execute. Another bot's run is a different display. The reading's
            // sentence is already in the thread. This pending bubble becomes
            // the wait, and the order is sent once this desktop is free. A
            // drain uses fromQueue, so it does not queue again.
            // The local mark can be stale (a run that ended while this window
            // missed it). Hub's active runs are the truth before queueing.
            // A fresh mark may be a run still being admitted, which Hub does not list yet.
            if (mode === 'now' && sendPhase === 'execute' && desktopRunByBotRef.current[botId] && Date.now() - (drivingSinceRef.current[botId] || 0) > 90_000) {
                const rows = await withinBudget(ListDesktopBotActiveRuns(botId) as Promise<DesktopBotActiveRunRow[] | null>, 3000);
                if (rows) {
                    const local = rows.some(row => row && row.status === 'running' && !row.stale) ? null
                        : await withinBudget(ListDesktopBotTasks(botId) as Promise<Array<{ status?: string }> | null>, 1500);
                    if (local && !local.some(row => row && (row.status === 'running' || row.status === 'queued'))) {
                        const next = { ...desktopRunByBotRef.current };
                        delete next[botId];
                        desktopRunByBotRef.current = next;
                        setDesktopRunByBot(next);
                    }
                }
            }
            if (!ackSaid && !understandingShown) {
                understandingShown = true;
                markUnderstanding(botId, true);
            }
            {
                // From here the order is MaClawSrv's. A restart before this
                // line leaves an orphan the next session offers to resend.
                const marked = transcriptForBot(ownerId, botId).map(item => item.id === assistantMessage.id ? { ...item, dispatched: true } : item);
                if (ownerLeft()) saveBotMessages(ownerId, botId, marked);
                else commit(botId, marked);
            }
            try {
                // A nil Go struct serializes to null; treat it as an empty result
                // instead of crashing the send path reading fields off it.
                sendDiag('send_invoke', { phase: sendPhase || phase, instruction_len: instruction.length });
                const response = (await SendDesktopBotTaskTo(botId, instruction, sendPhase, continueSession, askRun, turnRequestId) ?? {}) as { request_id?: string; RequestID?: string; run_id?: string; RunID?: string; deferred?: boolean; Deferred?: boolean; text?: string; Text?: string; error?: string; Error?: string; send_to_user?: string; SendToUser?: string };
                sendDiag('send_returned');
                const requestId = String(response?.request_id || response?.RequestID || '');
                const deferred = response?.deferred === true || response?.Deferred === true;
                const inline = response as Record<string, unknown>;
                const inlineRunId = runIDFrom(inline);
                const confirmInlineDelivery = (allowInvisible = false) => {
                    // Deferred turns are confirmed by their terminal event. This
                    // synchronous fallback is for old/direct relay paths that
                    // return the final response on the promise itself.
                    if (!deferred) confirmDesktopBotDeliveryIfPersisted(ownerId, botId, requestId || turnRequestId, inlineRunId, allowInvisible);
                };
                const ask = askFrom(inline);
                if (ownerLeft()) {
                    endUnderstanding();
                    pending.settled = true;
                    pendingRef.current.delete(ticket);
                    const stored = transcriptForBot(ownerId, botId);
                    if (!deferred && (response?.text || response?.Text || response?.error || response?.Error || response?.send_to_user || response?.SendToUser || askKeepsTurn(ask))) {
                        const result = responseText(inline);
                        if (!turnHasVisibleResult(result, ask, undefined, undefined, {})) {
                            saveBotMessages(ownerId, botId, stored.filter(item => item.id !== assistantMessage.id));
                            clearLiveBotTurn(ownerId, botId, assistantMessage.id);
                            confirmInlineDelivery(true);
                            return;
                        }
                        const settled = stored.map(item => item.id === assistantMessage.id ? { ...item, content: sentenceForTurn(result, ask), pending: false, failed: result.failed, requestId: requestId || item.requestId, runId: inlineRunId || item.runId, askUser: ask || item.askUser } : item);
                        saveBotMessages(ownerId, botId, foldPlanConfirmation(settled, settled.findIndex(item => item.id === assistantMessage.id)));
                        clearLiveBotTurn(ownerId, botId, assistantMessage.id);
                        confirmInlineDelivery();
                        return;
                    }
                    if (requestId) {
                        saveBotMessages(ownerId, botId, stored.map(item => item.id === assistantMessage.id ? { ...item, requestId } : item));
                        return;
                    }
                    clearLiveBotTurn(ownerId, botId, assistantMessage.id);
                    return;
                }
                if (pending.settled) {
                    endUnderstanding();
                    return;
                }
                if (!deferred && (response?.text || response?.Text || response?.error || response?.Error || response?.send_to_user || response?.SendToUser || askKeepsTurn(ask))) {
                    endUnderstanding();
                    pending.settled = true;
                    pendingRef.current.delete(ticket);
                    clearLiveBotTurn(userId, botId, assistantMessage.id);
                    const result = responseText(inline);
                    const stored = transcriptForBot(userId, botId);
                    if (!turnHasVisibleResult(result, ask, undefined, undefined, {})) {
                        commit(botId, stored.filter(item => item.id !== assistantMessage.id));
                        confirmInlineDelivery(true);
                        drainIfIdle(botId);
                        return;
                    }
                    const screen = screenOf(inline);
                    const said = sentenceForTurn(result, ask);
                    const heldScreen = suppressReturnedHandoff(botId, { reason: screen.reason || '', userControl: screen.userControl, reported: screen.reported, turnStartedAt: botMessageStartedAt(assistantMessage.id), settled: true, asksAgain: handoffResultAsksAgain(said, screen.reason || '', screen.userControl || screen.reason !== '') });
                    const attention = !heldScreen && (screen.userControl || screen.reason !== '');
                    const settled = stored.map(item => item.id === assistantMessage.id ? {
                        ...item,
                        content: said,
                        pending: false,
                        failed: result.failed,
                        handoffUrl: attention ? screen.url : '',
                        userControl: attention ? screen.userControl : false,
                        attentionReason: attention ? screen.reason : '',
                        handoffResolved: false,
                        askUser: ask || item.askUser,
                        runId: inlineRunId || item.runId,
                    } : item);
                    commit(botId, foldPlanConfirmation(settled, settled.findIndex(item => item.id === assistantMessage.id)));
                    confirmInlineDelivery();
                    if (attention) applyScreen(botId, screen, requestId, assistantMessage.id);
                    else if (result.failed) dropAutoPanel(botId);
                    drainIfIdle(botId);
                    return;
                }
                if (requestId) {
                    bindAckCommand(ackCommandsRef.current, botId, [assistantMessage.id, ticket, requestId]);
                    pending.admitted = true;
                    pendingRef.current.delete(ticket);
                    pendingRef.current.set(requestId, pending);
                    const stored = transcriptForBot(userId, botId);
                    const keyed = stored.map(item => item.id === assistantMessage.id ? { ...item, requestId } : item);
                    commit(botId, keyed);
                    if (deferred) {
                        postAdmittedFallbackAck(keyed);
                    } else {
                        endUnderstanding();
                    }
                    // This job is admitted. The next one already read can start
                    // beside it. Waiting for this reply would put the chat back
                    // in one-task mode.
                    drainIfIdle(botId);
                    return;
                }
                endUnderstanding();
                // Nothing to follow. The pending bubble ages out on the stale clock.
                clearLiveBotTurn(userId, botId, assistantMessage.id);
            } catch (error) {
                endUnderstanding();
                if (pending.settled) return;
                pending.settled = true;
                pendingRef.current.delete(ticket);
                clearLiveBotTurn(ownerId, botId, assistantMessage.id);
                const raw = friendlyFailure(failureMessage(error), lang) || text.unavailable;
                const stored = transcriptForBot(ownerId, botId);
                const failed = stored.map(item => item.id === assistantMessage.id ? { ...item, content: ownerLeft() ? raw : '', pending: !ownerLeft(), failed: true } : item);
                if (ownerLeft()) {
                    saveBotMessages(ownerId, botId, failed);
                    return;
                }
                commit(botId, failed);
                upgradeLine(ownerId, botId, assistantMessage.id, 'error', raw, content.trim(), { stop_reason: raw });
                dropAutoPanel(botId);
                drainIfIdle(botId);
            }
        })().catch(error => {
            sendDiag('async_error', { error: failureMessage(error) });
            failPending(friendlyFailure(failureMessage(error), lang) || text.unavailable);
        });
    };

    // A handoff reply has settled the HTTP turn, but the person still has the
    // keyboard. The next ordinary command calls openDesktop, which releases
    // that keyboard before the agent runs, so the login page is taken away.
    // Hold those messages. The continuation the person already asked for is
    // the command that is supposed to take the keyboard, so it goes first
    // even when a reload rebuilt the queue in chat order.
    const continuationQueued = (item: { text: string; phase: BotPhase }) =>
        item.phase === 'execute' && item.text === RETURN_COMMAND;
    const takeNextQueued = (botId: string, queue: QueuedSend[]) => {
        const resumeAt = queue.findIndex(continuationQueued);
        if (resumeAt >= 0) return queue.splice(resumeAt, 1)[0];
        if (transcriptForBot(userId, botId).some(item => messageHoldsTheComputer(item))) return undefined;
        return queue.shift();
    };
    // A live desktop run holds the next execute. A line that is still being
    // read also holds the queue, so two jobs are not started out of order.
    // fromList is the task list saying the local flag is stale.
    const turnStillReading = (botId: string) =>
        [...pendingRef.current.values()].some(value => value.botId === botId && !value.settled && !value.admitted);
    // A bubble this page has already sent is not a lock. A pending bubble
    // left from a reload is: its run is still the one on screen, and the
    // lines parked behind it wait until that reply arrives.
    const pendingBubbleHoldsQueue = (botId: string) =>
        transcriptForBot(userId, botId).some(message => {
            if (message.role !== 'assistant' || !message.pending || pendingReplyIsStale(message)) return false;
            const id = message.requestId || '';
            const slot = id ? pendingRef.current.get(id) : undefined;
            return !(slot && slot.botId === botId && slot.admitted && !slot.settled);
        });
    // A bubble left pending by an app restart while its line was still being
    // read never reached MaClawSrv. It must not hold the queue or show
    // "working" forever: once the server confirms no run is live, it becomes
    // a no-reading bubble with the person's words parked for one-click resend,
    // and the lines parked behind it go out.
    const recoverOrphanedTurns = async (botId: string) => {
        const liveIds = new Set([...pendingRef.current.values()].filter(value => value.botId === botId && !value.settled).map(value => value.messageId));
        const orphans = transcriptForBot(userId, botId).filter(message => orphanedPendingReply(message, liveIds));
        if (orphans.length === 0) return;
        try {
            const runs = (await GetActiveDesktopRuns(botId) as Array<{ run_id?: string }>) || [];
            if (runs.some(run => String(run?.run_id || '').trim() !== '')) return;
        } catch {
            return;
        }
        const ids = new Set(orphans.map(message => message.id));
        const stored = transcriptForBot(userId, botId);
        const fixed = stored.map((item, index) => {
            if (!ids.has(item.id) || !orphanedPendingReply(item, liveIds)) return item;
            let words = '';
            for (let i = index - 1; i >= 0; i--) {
                if (stored[i].role === 'user') { words = stored[i].content || ''; break; }
            }
            clearLiveBotTurn(userId, botId, item.id);
            return {
                ...item,
                pending: false,
                failed: true,
                content: text.restartLost,
                phase: undefined,
                noReading: { text: words, phase: item.phase || 'plan', kind: 'unreachable' as NoReading },
            };
        });
        commit(botId, fixed);
        drainIfIdle(botId);
    };
    recoverOrphansRef.current = recoverOrphanedTurns;
    // A queued copy of an order that Hub took over is not waiting here any
    // more: it must not sit in the transcript as a job that will still start.
    const clearQueuedDelegate = (botId: string, noteId: string, order: string) => {
        const words = (order || '').trim();
        const stored = messagesForBot(userId, botId);
        const next = stored.map(item => (item.queued && (item.crossNoteId === noteId || (words !== '' && item.content === words)) ? { ...item, queued: false } : item));
        if (next.some((item, i) => item !== stored[i])) commit(botId, next);
    };
    // A delegate Hub started itself: one bubble in the target's chat, and a
    // queued copy of the same order is no longer shown as waiting. The
    // bubble carries the order, so the row says what is being worked on
    // instead of the same fixed sentence on every delegation.
    const showHubStartedDelegate = (botId: string, noteId: string, order: string, runId: string) => {
        clearQueuedDelegate(botId, noteId, order);
        // The order row for this note may already be on screen — the
        // mailbox path draws it. One delegation is one row: a notice on
        // top of it would only repeat the task.
        if (!desktopBotDelegationDrawn(messagesForBot(userId, botId), noteId)) {
            appendDesktopBotReport(userId, botId, {
                content: desktopBotHubStartedText(runId, order),
                failed: false,
                requestId: `${noteId}:hub`,
                chat: true,
            });
        }
        updateMessagesByBot(prev => ({ ...prev, [botId]: messagesForBot(userId, botId) }));
    };
    const drainIfIdle = (botId: string, fromList = false) => {
        if (stopHoldRef.current.has(botId)) return;
        const queue = queueRef.current.get(botId);
        if (!queue || queue.length === 0) return;
        // A queued job waits only while the bot is at its parallel cap.
        if (!fromList && Math.max(desktopRunByBotRef.current[botId] || 0, liveRunsOf(botId)) >= DESKTOP_BOT_PARALLEL_RUNS) return;
        if (turnStillReading(botId) || pendingBubbleHoldsQueue(botId)) return;
        const nextSend = takeNextQueued(botId, queue);
        if (!nextSend) return;
        queueRef.current.set(botId, queue);
        const dispatchQueued = (item: QueuedSend) => {
            const stored = transcriptForBot(userId, botId);
            let cleared = false;
            // Dispatching the continuation means the person already finished this
            // handoff. A late reply can have written the prompt back; leave it
            // set and the next ordinary message waits forever.
            const resuming = continuationQueued(item);
            const flaggedCount = resuming ? stored.filter(entry => messageHoldsTheComputer(entry)).length : 0;
            const next = stored.map(entry => {
                let copy = entry;
                if (resuming && messageHoldsTheComputer(copy) && (!copy.pending || flaggedCount === 1)) {
                    copy = clearMessageHandoff(copy);
                }
                if (!cleared && copy.role === 'user' && copy.queued && (copy.content === item.text || (!!item.userText && copy.content === item.userText))) {
                    cleared = true;
                    copy = { ...copy, queued: false };
                }
                return copy;
            });
            commit(botId, next);
            startTask(botId, item.text, item.phase, 'fromQueue', item.verbatim === true, item.prepared, item.literal === true, item.continueSession || '');
        };
        // A handed-off order waits out the turn already on screen. Only this
        // branch is async. Everything else still starts in this turn.
        if (nextSend.crossNoteId) {
            const noteId = nextSend.crossNoteId;
            void (async () => {
                let send = nextSend;
                try {
                    if (!send.claimed) {
                        const claim = await ClaimDesktopBotCrossStart(botId, noteId);
                        if (!claim?.claimed) {
                            // Hub's dispatcher already runs this order: show it as its
                            // own bubble and clear the queued one instead of a silent drop.
                            if (String((claim as { started_by?: string } | null)?.started_by || '') === 'hub') {
                                showHubStartedDelegate(botId, noteId, send.text, String((claim as { run_id?: string } | null)?.run_id || ''));
                            }
                            return;
                        }
                        // Claiming a file-carrying delegate makes Hub copy the
                        // attachments onto this receiver's desktop first and return
                        // the rewritten receiver-local order.
                        const claimedOrder = String(claim.order || claim.text || '').trim();
                        if (claimedOrder) send = { ...send, text: claimedOrder };
                        rememberDesktopBotCrossRun(userId, botId, noteId, String(claim.from || ''));
                    }
                    await ArmDesktopBotCrossRun(botId, noteId);
                } catch {
                    const current = queueRef.current.get(botId) || [];
                    queueRef.current.set(botId, [send, ...current]);
                    return;
                }
                if (stopHoldRef.current.has(botId)) {
                    const current = queueRef.current.get(botId) || [];
                    queueRef.current.set(botId, [send, ...current]);
                    return;
                }
                dispatchQueued(send);
            })();
            return;
        }
        dispatchQueued(nextSend);
    };
    // A fast later reading must not run before an earlier message that is
    // still being classified. A local answer is not a queue item, and it
    // does not hold the ones behind it once it has settled.
    const releaseReadAhead = (ownerId: string, botId: string) => {
        if (stopHoldRef.current.has(botId)) return;
        const slots = readAheadRef.current.get(`${ownerId}\0${botId}`);
        if (!slots || slots.length === 0) return;
        let queued = queueRef.current.get(botId) || [];
        let added = false;
        while (slots.length > 0 && slots[0].settled) {
            const item = slots.shift();
            if (!item?.enqueue) continue;
            queued = [...queued, { text: item.text, phase: item.phase, verbatim: item.verbatim, literal: item.literal, prepared: item.prepared }];
            added = true;
        }
        if (slots.length === 0) readAheadRef.current.delete(`${ownerId}\0${botId}`);
        if (!added || userIdRef.current !== ownerId) return;
        queueRef.current.set(botId, queued);
        drainIfIdle(botId);
    };
    followUps.drain = drainIfIdle;
    followUps.release = releaseReadAhead;
    drainDeskRef.current = drainIfIdle;
    drainAllDeskRef.current = () => {
        for (const id of [...queueRef.current.keys()]) drainIfIdle(id);
    };
    watchRunRef.current = (botId: string, runId: string, kind: 'wake' | 'delegate') => {
        const key = `${runId}:out`;
        if (watchingRef.current.has(key) || desktopBotNoticeSeen(userId, key)) return;
        watchingRef.current.add(key);
        void (async () => {
            for (let i = 0; i < 360; i += 1) {
                if (userIdRef.current !== userId) break;
                try {
                    const out = await GetDesktopBotRunOutput(botId, runId);
                    if (out?.done) {
                        if (!desktopBotNoticeSeen(userId, key)) {
                            appendDesktopBotReport(userId, botId, { content: desktopBotServerRunText(kind, runId, out.text || '', out.error || '', out.status), failed: out.status === 'failed', requestId: key, chat: true });
                            markDesktopBotNotice(userId, key);
                            updateMessagesByBot(prev => ({ ...prev, [botId]: messagesForBot(userId, botId) }));
                        }
                        break;
                    }
                } catch { /* keep watching */ }
                await new Promise(resolve => window.setTimeout(resolve, 10000));
            }
            watchingRef.current.delete(key);
        })();
    };
    landCrossRef.current = (notes) => {
        const bots = botsRef.current;
        if (bots.length === 0) {
            pendingCrossNotes.current = notes;
            return;
        }
        pendingCrossNotes.current = [];
        const known = new Set(bots.map(bot => bot.id));
        const touched = new Set<string>();
        const show = (botId: string) => { if (botId) touched.add(botId); };
        for (const note of notes) {
            const id = String(note.id || '').trim();
            const kind = String(note.kind || '').trim().toLowerCase();
            const from = String(note.from || '').trim();
            const target = String(note.target || '').trim();
            const text = String(note.text || '').trim();
            const order = String(note.order || '').trim();
            if (!id || (kind !== 'notify' && kind !== 'delegate' && kind !== 'result' && kind !== 'report')) continue;
            shownRef.current.add(id);
            const wakeRun = String(note.wake_run_id || '').trim();
            if (wakeRun && target && known.has(target)) watchRunRef.current(target, wakeRun, 'wake');
            if (kind === 'delegate' && String(note.started_by || '') === 'hub' && String(note.run_id || '').trim() && target && known.has(target)) {
                watchRunRef.current(target, String(note.run_id).trim(), 'delegate');
            }
            if (kind === 'report') {
                // A message between bots is shown to the person whether or not
                // an agent (GUI or a server-side wake) already took it.
                const content = desktopBotReportFeedText(note, bots);
                // The workbench no longer paints this report. The primary bot
                // chat is the person's copy, including when no server wake ran.
                if (target && known.has(target) && !desktopBotNoticeSeen(userId, `${id}:target`)) {
                    appendDesktopBotReport(userId, target, { content: content.received, failed: false, requestId: `${id}:target`, chat: true, feed: content.feed });
                    markDesktopBotNotice(userId, `${id}:target`);
                    show(target);
                }
                if (from && known.has(from) && !desktopBotNoticeSeen(userId, `${id}:from`)) {
                    appendDesktopBotReport(userId, from, { content: content.sent, failed: false, requestId: `${id}:from`, chat: true, feed: { noteId: content.feed.noteId, stored: content.feed.stored } });
                    markDesktopBotNotice(userId, `${id}:from`);
                    show(from);
                }
                continue;
            }
            if (kind === 'result') {
                const replyTo = String(note.reply_to || note.replyTo || '').trim();
                const local = replyTo !== '' && target !== '' && desktopBotNoticeSeen(userId, `${replyTo}:result:${target}`);
                if (target && known.has(target) && !local && !desktopBotNoticeSeen(userId, `${id}:target`)) {
                    appendDesktopBotReport(userId, target, { content: text, failed: false, requestId: `${id}:target`, chat: true });
                    markDesktopBotNotice(userId, `${id}:target`);
                    show(target);
                }
                if (from && known.has(from) && !desktopBotNoticeSeen(userId, `${id}:from`)) {
                    appendDesktopBotReport(userId, from, { content: text, failed: false, requestId: `${id}:from`, chat: true });
                    markDesktopBotNotice(userId, `${id}:from`);
                    show(from);
                }
                continue;
            }
            if (from && known.has(from) && !desktopBotNoticeSeen(userId, `${id}:from`)) {
                const name = bots.find(bot => bot.id === target)?.title || target;
                const fromChoice = kind === 'notify' ? 'none' : desktopBotNoteConfirm({ confirm: (note as { confirm?: unknown }).confirm, order, text });
                // The line says WHAT was delegated. "交给 Bot 1 了，他现在去做。"
                // repeated on every delegation and told the person nothing.
                const task = botFeedSummary(order || text);
                const line = kind === 'notify'
                    ? `跟 ${name} 说了一声：${task || text}`
                    : fromChoice === 'confirm'
                        ? `交给 ${name} 了${task ? `：${task}` : ''}。这一步要你在他那边点「允许」才会做。`
                        : `交给 ${name} 了${task ? `：${task}` : ''}。`;
                appendDesktopBotReport(userId, from, { content: line, failed: false, requestId: `${id}:from`, chat: true });
                markDesktopBotNotice(userId, `${id}:from`);
                show(from);
            }
            if (!target || !known.has(target) || desktopBotNoticeSeen(userId, `${id}:target`)) continue;
            const body = order || text;
            const choice = kind === 'delegate' ? desktopBotNoteConfirm({ confirm: (note as { confirm?: unknown }).confirm, order: body, text: body }) : 'none';
            // A note the person already answered is a receipt, not a second
            // pair of buttons: it renders like any other started order.
            const decided = String((note as { approved_at?: unknown }).approved_at || '') !== '' || String((note as { rejected_at?: unknown }).rejected_at || '') !== '';
            if ((choice === 'install' || choice === 'confirm') && !decided) {
                appendDesktopBotReport(userId, target, {
                    content: desktopBotCrossVisibleText(kind, text, order),
                    failed: false,
                    requestId: `${id}:target`,
                    phase: 'plan',
                    workOrder: body,
                    confirm: choice,
                    crossNoteId: id,
                });
            } else if (kind === 'delegate' && (String((note as { started_by?: string }).started_by || '') === 'hub' || String((note as { run_id?: string }).run_id || '').trim() !== '')) {
                // Started by Hub: it runs on the server, so this GUI never
                // queues it. The claim path may already have drawn the
                // notice for this note, and that one carries the task. When
                // it has not, the order row below is the whole story — a
                // second "started on the server" line would only repeat it.
                if (!desktopBotDelegationDrawn(messagesForBot(userId, target), id)) {
                    appendDesktopBotReport(userId, target, {
                        content: desktopBotCrossVisibleText(kind, text, order),
                        failed: false,
                        requestId: `${id}:target`,
                        chat: true,
                        workOrder: body,
                    });
                }
                clearQueuedDelegate(target, id, body);
            } else if (kind === 'delegate') {
                appendDesktopBotReport(userId, target, {
                    content: desktopBotCrossVisibleText(kind, text, order),
                    failed: false,
                    requestId: `${id}:target`,
                    chat: true,
                    workOrder: body,
                });
            } else {
                appendDesktopBotReport(userId, target, {
                    content: desktopBotCrossTargetText(kind, text),
                    failed: false,
                    requestId: `${id}:target`,
                    chat: true,
                });
            }
            markDesktopBotNotice(userId, `${id}:target`);
            show(target);
        }
        if (touched.size === 0) return;
        updateMessagesByBot(prev => {
            const next = { ...prev };
            for (const id of touched) next[id] = messagesForBot(userId, id);
            return next;
        });
    };
    useEffect(() => {
        let cancelled = false;
        let timer: number | null = null;
        const pull = async () => {
            try {
                let notes: Array<Record<string, unknown>> = [];
                try {
                    notes = (await PullDesktopBotCrossNotes()) as Array<Record<string, unknown>>;
                } catch {
                    return;
                }
                if (cancelled || userIdRef.current !== userId) return;
                // Hub's display feed: notes a server-side wake already delivered
                // to an agent are still here until a GUI marks them shown.
                try {
                    const feed = (await PullDesktopBotFeed([], false)) as Array<Record<string, unknown>>;
                    const have = new Set((notes || []).map(n => String(n.id || '')));
                    for (const item of feed || []) if (!have.has(String(item.id || ''))) notes.push(item);
                } catch { /* older Hub: the cross-notes list is all there is */ }
                if (cancelled || userIdRef.current !== userId) return;
                landCrossRef.current(notes || []);
                const shown = [...shownRef.current].filter(id => !markedRef.current.has(id));
                if (shown.length > 0) {
                    try {
                        await PullDesktopBotFeed(shown, false);
                        for (const id of shown) markedRef.current.add(id);
                    } catch { /* try again next poll */ }
                }
            } finally {
                // Reschedule only after this pull settles. Each pull can spend
                // up to the 20s feed timeout, and fixed-cadence intervals would
                // let overlapping ticks stack requests against the Hub.
                if (!cancelled) {
                    timer = window.setTimeout(() => { void pull(); }, 4000);
                }
            }
        };
        void pull();
        return () => {
            cancelled = true;
            if (timer !== null) window.clearTimeout(timer);
        };
    }, [userId]);
    const primaryBotId = bots.find(bot => bot.primary)?.id || '';
    useEffect(() => {
        if (!userId || !primaryBotId) return;
        const landReplies = () => {
            const replies = takeTeammateWakeReplies();
            if (replies.length === 0) return;
            for (const item of replies) {
                appendDesktopBotReport(userId, primaryBotId, {
                    content: item.text,
                    failed: false,
                    requestId: `teammate-wake:${item.requestId}`,
                    chat: true,
                });
            }
            updateMessagesByBot(prev => ({ ...prev, [primaryBotId]: messagesForBot(userId, primaryBotId) }));
        };
        const unsubscribe = subscribeTeammateWakeReplies(landReplies);
        landReplies();
        return unsubscribe;
    }, [userId, primaryBotId]);
    useEffect(() => {
        let pending = false;
        let disposed = false;
        const timer = window.setInterval(() => {
            if (pending || disposed) return;
            // No visibility guard here: draining the queue starts real bot
            // turns, so a minimized window must still run it. The cost of
            // this poll is the round trip per bot, and the concurrent read
            // below is what keeps it cheap.
            const queuedIds = [...queueRef.current.entries()].filter(([, items]) => items.length > 0).map(([id]) => id);
            if (queuedIds.length === 0) return;
            const known = new Set<string>(queuedIds);
            for (const bot of botsRef.current) {
                if (bot.id) known.add(bot.id);
            }
            pending = true;
            void (async () => {
                try {
                    // The bots are independent, so the checks run together. The
                    // serial version spent one round trip per bot in series, so
                    // the last bot waited for all the others.
                    const results = await Promise.all([...known].map(async (id) => {
                        try {
                            const items = await ListDesktopBotTasks(id);
                            const live = (items || []).some(item => {
                                const status = String(item?.status || '').trim().toLowerCase();
                                return status !== 'succeeded' && status !== 'failed' && status !== 'cancelled';
                            });
                            return live;
                        } catch {
                            // A failed read is treated as busy, exactly as the
                            // serial loop treated it.
                            return true;
                        }
                    }));
                    if (disposed || results.some(Boolean)) return;
                    for (const id of queuedIds) drainDeskRef.current(id, true);
                } finally {
                    pending = false;
                }
            })();
        }, 400);
        return () => {
            disposed = true;
            window.clearInterval(timer);
        };
    }, []);
    // A follow-up that is still being read has no queue entry yet. A later
    // command waits for that reading, then starts. It does not wait for the
    // desktop job itself to finish.
    const readAheadOpen = (ownerId: string, botId: string) =>
        (readAheadRef.current.get(`${ownerId}\0${botId}`) || []).some(slot => !slot.settled);

    // verbatim starts the turn from the person's own words, skipping the
    // reading. The reading is a helper for the turn, not a gate on it: once it
    // has failed and this person chose their own words, that choice is the order.
    // A tapped option redirects the run already underway through the
    // supplement path. It never starts, holds, or stops a job. With no live
    // run left the chips are gone, so this only hides them.
    const submitInteraction = async (messageId: string, runId: string, requestId: string, decision: ChatInteractionDecision) => {
        if (!selected || !requestId) return;
        const botId = selected.id;
        if (decision.bot_id && decision.bot_id !== botId) return;
        try {
            const raw = await SubmitDesktopBotInteraction(botId, runId, requestId, JSON.stringify(decision));
            const parsed = JSON.parse(String(raw || '{}')) as { resume?: boolean; mode?: string; done?: boolean };
            if (parsed.done === true) return;
            markAskResolved(botId, messageId);
            const cancelled = decision.choice_ids?.includes('cancel') || decision.choice_ids?.includes('decline') || decision.decline;
            if (cancelled) {
                try { await SetDesktopBotControl(botId, false); } catch { /* the hold expires on its own */ }
            }
            const zh = lang.startsWith('zh');
            const note = cancelled
                ? (zh ? '已取消，这一步不会继续。' : 'Cancelled. This step will not continue.')
                : parsed.mode === 'verify'
                    ? (zh ? '已记下。接下来只核对这台电脑上的实际结果，点一下并不代表已经完成。' : 'Noted. The next step only checks the live result. The click is not completion.')
                    : (zh ? '已记下，继续同一件事。' : 'Noted. Continuing the same task.');
            appendNote(botId, note);
        } catch {
            appendNote(botId, lang.startsWith('zh') ? '没能提交这一选择。' : 'The choice was not submitted.');
        }
    };

    const openInteractionDesktop = async (open: ChatDesktopOpen) => {
        if (!selected || open.botId !== selected.id) return;
        try {
            const watch = await OpenDesktopBotInteraction(open.botId, open.runId, open.requestId, open.leaseId, open.capturedAt) as { novnc_url?: string; NovncURL?: string; user_control?: boolean };
            const url = String(watch?.novnc_url || watch?.NovncURL || '');
            if (!url) return;
            syncLive(open.botId, { url, userControl: true, attentionReason: 'handoff' });
            openPanel(open.botId, 'user');
        } catch {
            appendNote(selected.id, lang.startsWith('zh') ? '打不开这一任务的电脑。' : 'This task’s computer did not open.');
        }
    };

    const pickDesktopBotOption = async (messageId: string, option: string, shown: string, typed = false) => {
        if (!selected) return;
        const botId = selected.id;
        const ownerId = userId;
        const hide = () => commit(botId, transcriptForBot(ownerId, botId).map(item => item.id === messageId ? { ...item, optionsUsed: true } : item));
        hide();
        const langNow = langRef.current;
        // A typed "Other" line goes in as written, like any typed supplement.
        const order = typed ? option : localizeText(langNow, 'Change of plan: do "{name}" instead.', '改成：{name}').replace('{name}', option);
        commit(botId, [...transcriptForBot(ownerId, botId), { id: messageID(), role: 'user', content: shown, createdAt: Date.now() }]);
        try {
            const activeRuns = (await GetActiveDesktopRuns(botId) as Array<{ run_id?: string; waiting_for_user?: boolean }>) || [];
            const live = activeRuns.filter(item => item && String(item.run_id || '').trim() !== '');
            if (live.length === 0) return;
            const runId = live.length === 1 ? String(live[0].run_id || '') : '';
            const receipt = await AppendDesktopBotSupplement(botId, runId, order) as { stage?: string; message?: string; supplement_id?: string } | null;
            const supplementId = String(receipt?.supplement_id || '').trim();
            const runningTask = String((live.length === 1 ? (live[0] as { task_text?: string }).task_text : '') || '');
            // A tapped option changes the running job: its line says so.
            const optionCtx: DesktopBotAckContext = { kind: typed ? 'supplement' : 'change', message: order, lang: langNow, persona: personaForBot(ownerId, botId), running_task: runningTask, instruction: typed ? option : order };
            // The bot's own line for the change, not a stock sentence; with
            // no model line in time, the fold head and the chosen option,
            // replaced in the same bubble by a late model line.
            const line = receipt?.stage === 'queued' ? await desktopBotAck({ ...optionCtx, late: true }, undefined, DESKTOP_BOT_LATE_ACK_BUDGET_MS) : String(receipt?.message || '');
            if (userIdRef.current !== ownerId) return;
            const noteId = messageID();
            const wrote = !!line && !desktopBotIsPlaceholderAck(line, langNow);
            const finalLine = wrote ? line : (receipt?.stage === 'queued' ? desktopBotFoldFallback(optionCtx.kind, langNow, option) : '');
            if (finalLine) {
                commit(botId, [...transcriptForBot(ownerId, botId), { id: noteId, role: 'assistant', content: finalLine, ack: true, supplementId: supplementId || undefined, supplementRunId: runId || undefined }]);
            }
        } catch {
            commit(botId, [...transcriptForBot(ownerId, botId), { id: messageID(), role: 'assistant', content: localizeText(langNow, "Couldn't pass that on. Type it and I'll adjust.", '没能转给正在做的任务，你直接打一句，我按你说的改。'), ack: true }]);
        }
    };

    // markRoutedTurn puts the server's route on the person's line of the
    // turn named by requestId (pending or settled).
    const markRoutedTurn = (botId: string, requestId: string, session: string, title: string, via: string, messageId?: string) => {
        const thread = desktopThreadOf(botId, session);
        if (!botId || !requestId || !thread || (via !== 'content' && via !== 'sticky')) return;
        const id = messageId || pendingRef.current.get(requestId)?.messageId;
        const stored = transcriptForBot(userId, botId);
        const at = stored.findIndex(item => (id && item.id === id) || item.requestId === requestId);
        if (at < 0) return;
        for (let i = at - 1; i >= 0; i--) {
            if (stored[i].role !== 'user') continue;
            if (stored[i].routedTo === thread) return;
            commit(botId, stored.map((item, j) => j === i ? { ...item, routedTo: thread, routedTitle: title.trim() || undefined } : item));
            return;
        }
    };

    // Undo of a server route: the routed turn is stopped when it is still
    // running, and the same words go again as a new matter in main.
    const undoFollowUpRoute = async (botId: string, message: DesktopBotMessage) => {
        const ownerId = userId;
        const stored = transcriptForBot(ownerId, botId);
        const at = stored.findIndex(item => item.id === message.id);
        if (at < 0) return;
        const reply = stored.slice(at + 1).find(item => item.role === 'assistant' && !item.ack);
        commit(botId, stored.map(item => item.id === message.id ? { ...item, routedUndone: true } : item));
        if (reply?.pending && reply.runId) {
            try {
                await CancelDesktopBotRun(botId, reply.runId);
            } catch {
                // The thread keeps the turn; the new message still goes to main.
            }
        }
        if (userIdRef.current !== ownerId) return;
        continueForceByBotRef.current = { ...continueForceByBotRef.current, [botId]: { main: true } };
        setContinueForceByBot(current => ({ ...current, [botId]: { main: true } }));
        await send(String(message.content || ''));
    };

    const send = async (preset?: string, phase?: BotPhase, verbatim = false, prepared?: PreparedTurn, literal = false, continueIn?: string, askRun = '') => {
        if (!selected) return;
        if (!preset && secretOpenRef.current) return;
        const botId = selected.id;
        const content = (preset ?? (commandByBotRef.current[botId] || '')).trim();
        if (!content) return;
        const forced = continueIn
            ? { session: continueIn }
            : continueForceByBotRef.current[botId];
        // Only the person's explicit choice travels; the server routes the rest.
        const continueSession = continueSessionForSend(botId, forced);
        setContinueForceByBot(current => {
            if (!current[botId]) return current;
            const next = { ...current };
            delete next[botId];
            return next;
        });
        // A choice keeps the label. The stop list and the reading do not see it.
        if (literal) verbatim = true;
        if (!literal && !preset && isDesktopBotClearCommand(content)) {
            writeCommand(botId, '');
            noteDesktopBotCleared(userId, botId);
            commit(botId, clearedBotMessages(transcriptForBot(userId, botId)));
            return;
        }
        // Typing the old approval sentence is not an approval and not a task.
        if (!literal && content === CONFIRM_COMMAND) {
            if (!preset) writeCommand(botId, '');
            sayTypedConfirm(botId);
            return;
        }
        // Sending is a new line the person just asked to see. Stop, pause,
        // supplement, and where the words belong are decided on the server.
        // This page always forwards the words. Hub decides steer, new, or queue.
        applyFollowRef.current(true);
        const explicit = phase === 'plan' || phase === 'execute';
        const turnPhase = phaseFor(content, explicit ? phase : undefined);
        startTask(botId, content, turnPhase, 'now', verbatim, prepared, literal, continueSession, explicit ? phase : '', askRun);
        if (!preset) writeCommand(botId, '');
    };

    const markAskResolved = (botId: string, messageId: string) => {
        const stored = transcriptForBot(userId, botId);
        commit(botId, stored.map(item => item.id === messageId ? { ...item, askResolved: true } : item));
    };

    // The chat card and the task row are two doors to the same question.
    // Answering in the task list takes the card's buttons away too, or the
    // person still sees a question that was answered and can send a second
    // answer.
    //
    // The card is recognised by the question it carries or by the answer that
    // was just given: the duty's question and the card's question are the
    // same sentence, but a duty that recorded the sentence it sent instead of
    // the ask still matches on the answer.
    const markTaskAskResolved = (botId: string, row: DesktopBotActiveRunRow, answer = '') => {
        const question = taskAskKey(row.commitment_pending_ask?.question || row.commitment_open_question || '');
        const said = taskAskKey(answer);
        const saidParts = answer
            .split(/[；;]/)
            .map(part => taskAskKey(part))
            .filter(Boolean);
        const isHandoff = Boolean(row.commitment_pending_ask?.handoff_answers);
        if (!question && !said && !isHandoff) return;
        const stored = transcriptForBot(userId, botId);
        let changed = false;
        const next = stored.map(item => {
            if (item.role !== 'assistant' || item.askResolved || !item.askUser) return item;
            const itemQuestion = taskAskKey(item.askUser.question || '');
            const sameQuestion = !!question && !!itemQuestion && (
                itemQuestion === question ||
                (question.length >= 8 && itemQuestion.length >= 8 && (itemQuestion.startsWith(question) || question.startsWith(itemQuestion)))
            );
            const itemOptions = (item.askUser.options || []).map(option => taskAskKey(option)).filter(Boolean);
            const sameAnswer = (!!said && itemOptions.includes(said)) ||
                (saidParts.length > 0 && saidParts.some(part => itemOptions.includes(part)));
            const sameHandoff = isHandoff && item.askUser.takeover === true;
            if (!sameQuestion && !sameAnswer && !sameHandoff) return item;
            changed = true;
            return { ...item, askResolved: true };
        });
        if (changed) commit(botId, next);
    };

    // A duty that asks again starts with no ticks. The picks of the previous
    // question live under the duty's id, and the same option texts would
    // otherwise still be ticked, so the next answer would go out as the old
    // one without the person touching anything.
    const clearTaskMultiPicks = (commitmentID: string) => {
        if (!commitmentID) return;
        const prefix = `${commitmentID}\x1e`;
        setTaskMultiPicks(prev => {
            const keys = Object.keys(prev).filter(k => k === commitmentID || k.startsWith(prefix));
            if (keys.length === 0) return prev;
            const next = { ...prev };
            for (const k of keys) delete next[k];
            return next;
        });
    };

    // The person's answer to a held delegate. The decision is stamped on
    // the row only after Hub accepts it: marking earlier would let the
    // auto-continue scan fire its claim before the approve lands, lose the
    // race (claimed=false), and never retry — continuedPlanRef is marked
    // before the first attempt.
    const decideCrossDelegate = (botId: string, messageId: string, noteId: string, approve: boolean) => {
        const mark = (decision?: 'approved' | 'rejected') => {
            const stored = transcriptForBot(userId, botId);
            commit(botId, stored.map(item => item.id === messageId ? { ...item, crossDecision: decision } : item));
        };
        void (async () => {
            try {
                if (approve) await ApproveDesktopBotCrossNote(botId, noteId);
                else await RejectDesktopBotCrossNote(botId, noteId);
                mark(approve ? 'approved' : 'rejected');
            } catch {
                // No mark: the buttons stay, the person can retry.
            }
        })();
    };

    // The onboarding card is local chrome, not a server ask: answering it just
    // sends the chosen line as the bot's first real task and ends the welcome.
    const answerDesktopBotOnboarding = (botId: string, firstMessage: string) => {
        markDesktopBotOnboarding(userId, botId, 'done');
        setOnboardingByBot(current => ({ ...current, [botId]: 'done' }));
        void send(firstMessage);
    };

    const skipDesktopBotOnboarding = (botId: string) => {
        markDesktopBotOnboarding(userId, botId, 'skipped');
        setOnboardingByBot(current => ({ ...current, [botId]: 'skipped' }));
    };

    // A parked sentence offers one choice each. Taking one takes the buttons
    // away with it: the choice has been made, and a second click would send
    // the same words to the desktop a second time.
    const consumeNoReading = (botId: string, messageId: string) => {
        const stored = transcriptForBot(userId, botId);
        commit(botId, stored.map(item => item.id === messageId && item.noReading ? { ...item, noReading: undefined } : item));
    };

    // Explicit, idempotent retry of an unconfirmed/failed delivery. The same
    // request id is passed back so a duplicate admit binds to this bubble
    // rather than a new line — the order is re-sent, not duplicated. Only a
    // user click triggers it; nothing replays a delivery on its own, and an
    // external side-effecting order is never auto-resent.
    const retryDelivery = async (botId: string, messageId: string) => {
        const stored = messagesForBot(userId, botId);
        const target = stored.find(item => item.id === messageId);
        const requestId = String(target?.clientMessageId || target?.requestId || '').trim();
        if (!requestId) return;
        commit(botId, stored.map(item => item.id === messageId ? { ...item, delivery: 'sent' as DesktopBotDelivery, deliveryFailed: '', failed: false } : item));
        try {
            await RelaunchDesktopBotOutbox(requestId);
        } catch (error) {
            const raw = error instanceof Error ? error.message : String(error || '');
            // Heal / in-flight races: the turn already ran or is still running.
            // Do not paint a hard delivery failure or lock the outbox.
            if (/already admitted|still in flight/i.test(raw)) {
                return;
            }
            const current = messagesForBot(userId, botId);
            commit(botId, current.map(item => item.id === messageId ? { ...item, delivery: 'failed' as DesktopBotDelivery, deliveryFailed: raw || 'retry failed', deliveryRetryable: false, failed: true } : item));
            void MarkDesktopBotOutboxFailed(requestId, raw || 'retry failed').catch(() => {});
        }
    };

    const appendNote = (botId: string, content: string) => {
        const stored = transcriptForBot(userId, botId);
        commit(botId, [...stored, { id: messageID(), role: 'assistant', content, ack: true }]);
    };

    const fillSaved = async (botId: string, name: string, messageId: string) => {
        markAskResolved(botId, messageId);
        try {
            await FillBotSecret(botId, name);
        } catch (error) {
            const raw = error instanceof Error ? error.message : '';
            appendNote(botId, text.fillMiss);
            return;
        }
        await send(fillSentence(name), 'execute');
    };

    const saveSecret = async () => {
        if (!secretPrompt || !secretDraft) return;
        const { botId, messageId, name, fill } = secretPrompt;
        const value = secretDraft;
        try {
            await SaveBotSecret(name, value);
            if (await RecallBotSecret(name) !== true) {
                setSecretDraft('');
                appendNote(botId, text.secretStoreFailed);
                return;
            }
        } catch {
            setSecretDraft('');
            appendNote(botId, text.secretStoreFailed);
            return;
        }
        setSecretDraft('');
        setSecretPrompt(null);
        try { await StageDesktopBotSecret(botId, name, value); } catch { /* the next run says if the value did not arrive */ }
        if (fill) {
            await fillSaved(botId, name, messageId);
            return;
        }
        markAskResolved(botId, messageId);
        await send(saveSentence(name));
    };

    const resumeFromScreenHandoff = (botId: string) => {
        if (!rememberReturnedHandoff(botId)) return;
        closePanel(botId);
        clearLiveFlags(botId);
        latchRef.current[botId] = true;
        const stored = clearReturnedHandoffRows(transcriptForBot(userId, botId));
        commit(botId, stored);
        setHandoffNotice(prev => prev?.botId === botId ? null : prev);
        void send(text.returnCommand, 'execute');
    };

    const openForPerson = (botId: string) => {
        openPanel(botId, 'user');
        setRetryByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        const items = messagesByBot[botId] || transcriptForBot(userId, botId);
        const liveTurn = turnLive(botId);
        let handoff: DesktopBotMessage | undefined;
        for (let i = items.length - 1; i >= 0; i--) {
            const item = items[i];
            const pending = item.role === 'assistant' && item.pending && (liveTurn || !pendingReplyIsStale(item));
            if (pending) {
                // The current turn is on the desktop. An older login must not
                // be copied onto the live view, or takeover opens over that turn.
                if (!messageHoldsTheComputer(item)) return;
                if (item.handoffUrl) handoff = item;
                break;
            }
            if (messageHoldsTheComputer(item) && item.handoffUrl) {
                handoff = item;
                break;
            }
        }
        if (!handoff?.handoffUrl) return;
        latchRef.current[botId] = true;
        syncLive(botId, { url: handoff.handoffUrl, userControl: handoff.userControl === true, attentionReason: handoff.attentionReason || '' });
    };

    const collapseStage = (botId: string) => {
        const handoff = userHasControl || liveControl || liveReason !== '';
        closePanel(botId);
        clearLiveFlags(botId);
        if (handoff) latchRef.current[botId] = true;
    };

    // Fullscreen is voluntary. Leaving it only returns the panel to the column.
    // Finishing a login is the chat's 登录完成，继续, which closes the panel and
    // sends the continuation. Those are different operations.
    const releaseTakeover = (botId: string) => {
        setTakeoverByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        setTakeoverHoldByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
    };

    const enterTakeover = (botId: string) => {
        const bot = bots.find(item => item.id === botId);
        if (desktopModeOf(bot?.desktopMode) === 'none') return;
        if (botUsingDesktop(botId)) stopForTakeoverRef.current(botId);
        setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        setTakeoverHoldByBot(prev => ({ ...prev, [botId]: true }));
        setTakeoverByBot(prev => ({ ...prev, [botId]: true }));
        openPanel(botId, 'user', true);
        showComputer(botId);
    };

    const expandScreen = (botId: string) => {
        if (screenExpandedByBot[botId]) return;
        pendingFitFocus.current = 'restore';
        setScreenExpandedByBot(prev => prev[botId] ? prev : { ...prev, [botId]: true });
    };

    const restoreScreen = (botId: string) => {
        if (!screenExpandedByBot[botId]) return;
        pendingFitFocus.current = 'expand';
        setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
    };

    const toggleTakeover = () => {
        if (!selected) return;
        const botId = selected.id;
        if (agentOperating && !takeoverByBot[botId]) {
            enterTakeover(botId);
            return;
        }
        if (takeoverByBot[botId]) {
            releaseTakeover(botId);
            return;
        }
        setScreenExpandedByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
        setTakeoverByBot(prev => ({ ...prev, [botId]: true }));
        openPanel(botId, 'user');
        showComputer(botId);
    };

    const togglePanel = () => {
        if (!selected) return;
        if (showDesktop) collapseStage(selected.id);
        else openForPerson(selected.id);
    };

    const retryConnection = async (botId: string) => {
        // Explicit human 唤醒. Watching / opening 电脑 must not start the desktop.
        if (wakingRef.current[botId]) {
            setWakeByBot(prev => ({ ...prev, [botId]: { state: 'waking' } }));
            return;
        }
        wakingRef.current[botId] = true;
        setWakeByBot(prev => ({ ...prev, [botId]: { state: 'waking' } }));
        try {
            await wakeDesktopOnce(botId);
        } finally {
            wakingRef.current[botId] = false;
        }
    };

    const wakeDesktopOnce = async (botId: string) => {
        const epoch = watchEpochByBot.current[botId] || takeDesktopWatchEpoch();
        watchEpochByBot.current[botId] = epoch;
        stageEpoch.current = epoch;
        const seq = (pictureSeq.current[botId] || 0) + 1;
        pictureSeq.current[botId] = seq;
        wakeArm.current[botId] = seq;
        try {
            const view = await WakeDesktopBot(botId, epoch);
            if ((pictureSeq.current[botId] || 0) !== seq) return;
            if (stageEpoch.current !== epoch) return;
            const panel = panelsRef.current[botId];
            if (panel !== 'auto' && panel !== 'user') return;
            const picture = pictureFromWatch(view);
            // Old Hub wake answers with a page and no desktop_state. That is
            // running. A typed state that is not running did not come up. A
            // phone or tablet answers running with no page: the container is
            // up and the frame viewer starts on it. adb_not_ready means the
            // container is already up and connect is still retrying; that is
            // not a failed wake.
            if (picture.state === 'adb_not_ready') {
                setAsleepByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                setWakeByBot(prev => ({ ...prev, [botId]: { state: 'waking' } }));
                return;
            }
            if (picture.state === 'windows_installing') {
                setAsleepByBot(prev => prev[botId] ? { ...prev, [botId]: false } : prev);
                setWakeByBot(prev => ({ ...prev, [botId]: { state: 'installing' } }));
                return;
            }
            if (picture.state !== 'running' || (!picture.url && !picture.android)) {
                delete wakeArm.current[botId];
                setAsleepByBot(prev => ({ ...prev, [botId]: true }));
                setWakeByBot(prev => ({ ...prev, [botId]: { state: 'failed', reason: wakeFailureReason('') } }));
                return;
            }
            setWakeByBot(prev => { const next = { ...prev }; delete next[botId]; return next; });
            setRetryByBot(prev => ({ ...prev, [botId]: false }));
            setAsleepByBot(prev => ({ ...prev, [botId]: false }));
            syncLive(botId, { url: picture.url, userControl: view?.user_control === true, attentionReason: String(view?.attention_reason || '') });
            openPanel(botId, 'user');
        } catch (err) {
            if ((pictureSeq.current[botId] || 0) === seq) delete wakeArm.current[botId];
            setWakeByBot(prev => ({ ...prev, [botId]: { state: 'failed', reason: wakeFailureReason(err) } }));
            if (stageEpoch.current !== epoch) return;
            const panel = panelsRef.current[botId];
            if (panel !== 'auto' && panel !== 'user') return;
            setAsleepByBot(prev => ({ ...prev, [botId]: true }));
        }
    };

    useEffect(() => {
        if (!selected) return;
        const msg = [...messages].reverse().find(item => item.interaction?.kind !== 'native_handoff' && item.askUser && !item.askResolved && item.askUser.secretName && (item.askUser.inputType === 'secret' || item.askUser.inputType === 'secret_fill'));
        if (msg?.askUser?.secretName) {
            if (secretHandled.current.has(msg.id)) return;
            secretHandled.current.add(msg.id);
            const name = msg.askUser.secretName;
            const fill = msg.phase === 'execute' && msg.askUser.inputType === 'secret_fill';
            if (!fill) {
                setSecretPrompt({ botId: selected.id, messageId: msg.id, name, fill: false });
                return;
            }
            void (async () => {
                let exists = false;
                try { exists = await RecallBotSecret(name) === true; } catch { exists = false; }
                if (exists) await fillSaved(selected.id, name, msg.id);
                else setSecretPrompt({ botId: selected.id, messageId: msg.id, name, fill: true });
            })();
            return;
        }
        // A commitment answer wakeup runs asynchronously on MaClawSrv without a
        // relayed PostDesktopMessage response, so its follow-up secret ask (e.g.
        // payment password after enabling auto-pay) arrives via commitment_pending_ask.
        const waitingSecret = (activeRunsByBot[selected.id] || []).find(row => {
            const ask = row.commitment_pending_ask;
            const inputType = String(ask?.input_type || '').trim().toLowerCase();
            return row.waiting_for_user && Boolean(ask?.secret_name) && (inputType === 'secret' || inputType === 'secret_fill');
        });
        if (!waitingSecret?.commitment_pending_ask?.secret_name) {
            setSecretPrompt(prev => (prev && prev.botId === selected.id && prev.messageId.startsWith('commitment-secret:') ? null : prev));
            return;
        }
        const secretKey = `commitment-secret:${waitingSecret.commitment_id || waitingSecret.run_id}:${waitingSecret.commitment_pending_ask.secret_name}:${waitingSecret.commitment_pending_ask.asked_at || ''}`;
        if (secretHandled.current.has(secretKey)) return;
        secretHandled.current.add(secretKey);
        setSecretPrompt({
            botId: selected.id,
            messageId: secretKey,
            name: waitingSecret.commitment_pending_ask.secret_name,
            fill: false,
        });
    }, [selectedId, messages, activeRunsByBot]);

    const continuedPlanRef = useRef<Set<string>>(new Set());
    const confirmMessage = (() => {
        if (!selected) return null;
        let blocked = false;
        let crossedSubstantive = false;
        for (let i = messages.length - 1; i >= 0; i--) {
            const item = messages[i];
            if (item.role !== 'assistant' || sideNote(item)) continue;
            if (item.pending && (turnLive(selected.id) || !pendingReplyIsStale(item))) {
                blocked = true;
                continue;
            }
            if (item.pending) continue;
            // A later line still being read can change this plan, so the
            // button waits for that line. An older job that is already
            // running does not: confirming this plan starts beside it.
            if (item.phase === 'plan' && !item.failed && desktopTaskStep(userRequestBefore(messages, i), item) === 'arrange') {
                // A person-gated delegate (the server's confirm/install
                // choice) never continues on its own: the 允许/拒绝 buttons
                // on the row are the only way through. Auto-continuing it
                // made the gate hollow — held delegates ran with nobody
                // ever confirming anything (2026-12-05, SciCalc).
                // Install orders are not gated at all: installing inside the
                // receiver bot's own cloud desktop is the workflow itself
                // (2026-12-04 decision). Only payment/deletion waits — and
                // only until the person taps 允许: an approved row continues
                // through the normal claim path, which is immediate and also
                // covers a restart where Hub's dispatch somehow missed it.
                // The claim is atomic, so a Hub-dispatched note simply
                // answers claimed=false and nothing runs twice.
                if (item.crossNoteId && item.confirm === 'confirm' && item.crossDecision !== 'approved') continue;
                // A row already continued stays continued — skipping it here
                // is what lets an older held delegate surface next when a
                // backlog of them piled up (2026-12-04: three held delegates
                // in one conversation).
                if (continuedPlanRef.current.has(`${selected.id}\0${item.id}`)) continue;
                // A cross-bot delegate waits on the person alone — no newer
                // bot output can unblock or revise it — so noise and even
                // substantive newer lines must not bury it (2026-12-04: every
                // held delegate wrote feed rows after itself, the scan hit
                // them first, and the confirm never fired). The bot's own
                // arranged plan still yields to substantive newer output.
                if (!item.crossNoteId && crossedSubstantive) continue;
                return { id: item.id, disabled: blocked };
            }
            // Feed notices and cross-chat lines are informational noise: they
            // arrive after a held delegate by design, so letting them bury
            // the plan is what deadlocked the confirmation flow.
            if (item.chat) continue;
            crossedSubstantive = true;
        }
        return null;
    })();

    // There is no bare "proceed?" button. A plan the worker arranged goes on
    // by itself, exactly as the old button did, once nothing newer is still
    // being read. Consequential calls keep the worker's own gates (peer
    // review, the payment-password stop); the person can interrupt any time.
    const runArrangedPlan = () => {
        if (!confirmMessage) return;

            if (!selected || confirmMessage.disabled) return;
            const stored = transcriptForBot(userId, selected.id);
            const plan = stored.find(item => item.id === confirmMessage.id);
            const order = (plan?.workOrder || plan?.content || '').trim();
            if (!order || order === CONFIRM_COMMAND) return;
            const noteId = (plan?.crossNoteId || '').trim();
            const botId = selected.id;
            const queueOrder = (claimed: boolean, text = order) => {
                const queued = queueRef.current.get(botId) || [];
                queueRef.current.set(botId, [...queued, { text, phase: 'execute', verbatim: true, crossNoteId: noteId || undefined, claimed }]);
                const current = transcriptForBot(userId, botId);
                const qid = messageID();
                const qline = desktopBotQueuedSentence(lang);
                upgradeLine(userId, botId, qid, 'queued', qline, text);
            };
            const atCap = () => Math.max(desktopRunByBotRef.current[botId] || 0, liveRunsOf(botId)) >= DESKTOP_BOT_PARALLEL_RUNS;
            if (!noteId) {
                if (atCap()) {
                    queueOrder(false);
                    return;
                }
                void startTask(botId, order, 'execute', 'fromQueue', true);
                return;
            }
            void (async () => {
                let claimedOrder = order;
                try {
                    const claim = await ClaimDesktopBotCrossStart(botId, noteId);
                    if (!claim?.claimed) return;
                    // Hub copies delegate attachments before answering the claim;
                    // its order names the receiver-local copies, not the sender's paths.
                    claimedOrder = String(claim.order || claim.text || '').trim() || order;
                    rememberDesktopBotCrossRun(userId, botId, noteId, String(claim.from || ''));
                } catch {
                    return;
                }
                if (atCap()) {
                    queueOrder(true, claimedOrder);
                    return;
                }
                try { await ArmDesktopBotCrossRun(botId, noteId); } catch { /* the run id note is best-effort */ }
                void startTask(botId, claimedOrder, 'execute', 'fromQueue', true);
            })();
            };
    useEffect(() => {
        if (!confirmMessage || confirmMessage.disabled || !selected) return;
        const key = `${selected.id}\0${confirmMessage.id}`;
        if (continuedPlanRef.current.has(key)) return;
        continuedPlanRef.current.add(key);
        runArrangedPlan();
    // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [confirmMessage?.id, confirmMessage?.disabled, selected?.id]);

    const personAtKeyboard = liveControl || liveReason !== '' || userHasControl;
    const stageStatusText = personOperates
        ? handoffUserText
        : agentOperating && personAtKeyboard
        ? text.takeoverBusyHint
        : takeover && !liveControl && liveReason === ''
            ? text.takeoverActive
            : personAtKeyboard
                ? handoffUserText
                // Only a bot that is really driving the desktop (a desktop
                // step running, a run lease on this bot) is "operating"; a
                // turn still pending in the transcript (e.g. a run that died
                // with a service restart) is not.
                : (statusPhase && agentOperating ? text.botControl : text.watching);

    const secretForSelected = secretPrompt && selected && secretPrompt.botId === selected.id ? secretPrompt : null;
    // One union of every live run's process notes: the chip reads this, so a
    // second run's poll cannot flicker the log of the run that reported first.
    const processLinesForSelected = selected ? desktopBotProcessLinesOf(processByBot[selected.id]) : [];

    const persistListWidth = (width: number) => {
        preferredListWidthRef.current = width;
        setPreferredListWidth(width);
        try { localStorage.setItem(LIST_WIDTH_KEY, String(width)); } catch { /* private mode */ }
    };
    const resizeListTo = (next: number) => {
        const container = workspaceRef.current?.clientWidth || listContainerWidth;
        const width = clampListWidth(next, container, botListPanelBeside(showDesktop));
        // The column is already at the room the window can give. Keep a wider
        // saved width so it comes back when the profile panel closes.
        if (next > listWidth && width <= listWidth && preferredListWidthRef.current >= listWidth) return;
        if (width === preferredListWidthRef.current) return;
        persistListWidth(width);
    };
    const onListResizePointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
        if (event.button !== 0) return;
        const container = workspaceRef.current?.clientWidth || listContainerWidth;
        const origin = preferredListWidthRef.current;
        // Paint the width that is on screen. A click that never moves puts the
        // saved preference back, so a clamped window does not forget it.
        preferredListWidthRef.current = listWidth;
        listDragRef.current = {
            x: event.clientX,
            width: listWidth,
            container,
            panelBeside: botListPanelBeside(showDesktop),
            scale: pointerToLayout(workspaceRef.current),
            moved: false,
            origin,
        };
        setListResizing(true);
        event.currentTarget.setPointerCapture?.(event.pointerId);
    };
    const onListResizePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
        const drag = listDragRef.current;
        if (!drag) return;
        const next = clampListWidth(drag.width + (event.clientX - drag.x) / drag.scale, drag.container, drag.panelBeside);
        if (next === preferredListWidthRef.current) return;
        drag.moved = true;
        preferredListWidthRef.current = next;
        workspaceRef.current?.style.setProperty('--desktop-bot-list-width', `${next}px`);
        event.currentTarget.setAttribute('aria-valuenow', String(next));
    };
    const finishListResize = (event: ReactPointerEvent<HTMLDivElement>) => {
        const drag = listDragRef.current;
        if (!drag) return;
        listDragRef.current = null;
        if (event.currentTarget.hasPointerCapture?.(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
        if (!drag.moved) {
            preferredListWidthRef.current = drag.origin;
            setListResizing(false);
            return;
        }
        const width = preferredListWidthRef.current;
        setPreferredListWidth(width);
        setListResizing(false);
        try { localStorage.setItem(LIST_WIDTH_KEY, String(width)); } catch { /* private mode */ }
    };
    const onListResizeKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
        if (event.key === 'ArrowLeft') { event.preventDefault(); resizeListTo(listWidth - 16); }
        else if (event.key === 'ArrowRight') { event.preventDefault(); resizeListTo(listWidth + 16); }
        else if (event.key === 'Home') { event.preventDefault(); resizeListTo(LIST_WIDTH_MIN); }
        else if (event.key === 'End') { event.preventDefault(); resizeListTo(listWidthMax); }
    };

    const paintIdentity = (pos: IdentityPos | null) => {
        const header = identityRef.current;
        const chat = chatRef.current;
        if (!header) return;
        // The pointer owns the pixels until it lets go. A resize notification
        // in the middle of a drag would snap the chip back to the last fraction.
        if (identityDragRef.current) return;
        if (!pos || !chat) {
            header.style.left = '';
            header.style.top = '';
            header.style.transform = '';
            header.classList.remove('is-placed');
            return;
        }
        const travel = identityTravel(chat, header);
        if (travel.width <= 0 || travel.height <= 0) return;
        const px = identityPixels(pos, travel);
        header.style.left = `${Math.round(px.left)}px`;
        header.style.top = `${Math.round(px.top)}px`;
        header.style.transform = 'none';
        header.classList.add('is-placed');
    };
    useLayoutEffect(() => {
        paintIdentity(identityPosRef.current);
    }, [identityPos, selectedId]);
    useLayoutEffect(() => {
        const chat = chatRef.current;
        if (!chat || typeof ResizeObserver === 'undefined') return;
        const observer = new ResizeObserver(() => paintIdentity(identityPosRef.current));
        observer.observe(chat);
        const form = chat.querySelector('.desktop-bot-chat__form');
        if (form) observer.observe(form);
        return () => observer.disconnect();
    }, [selectedId]);

    const logStamp = useMemo(() => botChatLogStamp(messages), [messages]);
    const secretMessageId = secretForSelected?.messageId || '';
    applyFollowRef.current = (follow: boolean) => {
        followLogRef.current = follow;
        logRef.current?.classList.toggle('is-following', follow);
    };
    pinLogRef.current = () => {
        if (!followLogRef.current) return;
        const log = logRef.current;
        if (!log) return;
        // Assigning scrollTop fires scroll on this turn. That event is ours.
        pinningLogRef.current = true;
        try {
            pinBotChatToBottom(log);
        } finally {
            pinningLogRef.current = false;
            logScrollTopRef.current = log.scrollTop;
        }
    };
    const onLogScroll = () => {
        const log = logRef.current;
        if (!log || pinningLogRef.current) return;
        const top = log.scrollTop;
        const previous = logScrollTopRef.current;
        logScrollTopRef.current = top;
        if (botChatIsNearBottom(log)) {
            applyFollowRef.current(true);
            return;
        }
        // Growth below the fold keeps scrollTop. Only an upward move leaves the tail.
        if (top < previous - 1) applyFollowRef.current(false);
    };
    useEffect(() => () => {
        logObserverRef.current?.disconnect();
        logObserverRef.current = null;
        if (logResizeFrameRef.current && typeof cancelAnimationFrame === 'function') {
            cancelAnimationFrame(logResizeFrameRef.current);
            logResizeFrameRef.current = 0;
        }
    }, []);
    useLayoutEffect(() => {
        if (openBotForScrollRef.current !== selectedId) {
            openBotForScrollRef.current = selectedId;
            applyFollowRef.current(true);
        } else {
            applyFollowRef.current(followLogRef.current);
        }
        const log = logRef.current;
        const body = logBodyRef.current;
        if (!log || !body) {
            logObserverRef.current?.disconnect();
        } else if (typeof ResizeObserver !== 'undefined') {
            if (!logObserverRef.current) {
                // The body grows when a picture or a wrapped line settles. The
                // log box changes when the column does. One observer covers both.
                logObserverRef.current = new ResizeObserver(() => {
                    const scroller = logRef.current;
                    if (scroller && botChatIsNearBottom(scroller)) applyFollowRef.current(true);
                    if (!followLogRef.current || logResizeFrameRef.current || typeof requestAnimationFrame !== 'function') return;
                    logResizeFrameRef.current = requestAnimationFrame(() => {
                        logResizeFrameRef.current = 0;
                        pinLogRef.current();
                    });
                });
            }
            logObserverRef.current.observe(log);
            logObserverRef.current.observe(body);
        }
        let frame = 0;
        if (followLogRef.current) {
            pinLogRef.current();
            if (typeof requestAnimationFrame === 'function') {
                frame = requestAnimationFrame(() => pinLogRef.current());
            }
        }
        return () => {
            if (frame && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(frame);
        };
    }, [selectedId, logStamp, running, secretMessageId]);

    const onIdentityPointerDown = (event: ReactPointerEvent<HTMLButtonElement>) => {
        if (event.button !== 0) return;
        const chat = chatRef.current;
        const header = identityRef.current;
        if (!chat || !header) return;
        const scale = pointerToLayout(chat);
        const chatRect = chat.getBoundingClientRect();
        const headerRect = header.getBoundingClientRect();
        identityDragRef.current = {
            pointerId: event.pointerId,
            startX: event.clientX,
            startY: event.clientY,
            originLeft: (headerRect.left - chatRect.left) / scale,
            originTop: (headerRect.top - chatRect.top) / scale,
            moved: false,
            scale,
        };
        // Capture and the iframe shield start inside this handler. The desktop
        // picture is another document; a shield that waits for React to paint
        // is still up only after the pointer can already have entered it.
        event.currentTarget.setPointerCapture?.(event.pointerId);
        workspaceRef.current?.classList.add('is-identity-dragging');
        if (!identityDragging) setIdentityDragging(true);
    };
    const onIdentityPointerMove = (event: ReactPointerEvent<HTMLButtonElement>) => {
        const drag = identityDragRef.current;
        if (!drag || drag.pointerId !== event.pointerId) return;
        const chat = chatRef.current;
        const header = identityRef.current;
        if (!chat || !header) return;
        const dx = (event.clientX - drag.startX) / drag.scale;
        const dy = (event.clientY - drag.startY) / drag.scale;
        if (!drag.moved && Math.hypot(dx, dy) < IDENTITY_DRAG_SLOP) return;
        const travel = identityTravel(chat, header);
        if (travel.width <= 0 || travel.height <= 0) return;
        drag.moved = true;
        const left = Math.min(IDENTITY_MARGIN + travel.maxX, Math.max(IDENTITY_MARGIN, drag.originLeft + dx));
        const top = Math.min(IDENTITY_MARGIN + travel.maxY, Math.max(IDENTITY_MARGIN, drag.originTop + dy));
        identityPosRef.current = identityFraction(left, top, travel);
        header.style.left = `${Math.round(left)}px`;
        header.style.top = `${Math.round(top)}px`;
        header.style.transform = 'none';
        header.classList.add('is-placed');
    };
    const finishIdentityDrag = (event: ReactPointerEvent<HTMLButtonElement>) => {
        const drag = identityDragRef.current;
        if (!drag || drag.pointerId !== event.pointerId) return;
        identityDragRef.current = null;
        workspaceRef.current?.classList.remove('is-identity-dragging');
        if (event.currentTarget.hasPointerCapture?.(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
        setIdentityDragging(false);
        if (!drag.moved) return;
        // The click that follows pointerup must not open the desktop. Capture
        // can end with lostpointercapture before that click, so both arm the
        // suppressor. pointercancel does not send a click and must not arm it.
        // A pointerup whose click never arrives clears the flag on the next turn.
        if (event.type !== 'pointercancel') {
            identitySuppressClick.current = true;
            window.setTimeout(() => {
                identitySuppressClick.current = false;
            }, 0);
        }
        const pos = identityPosRef.current;
        setIdentityPos(pos);
        try {
            if (pos) localStorage.setItem(IDENTITY_POS_KEY, JSON.stringify(pos));
        } catch { /* private mode */ }
    };
    const onIdentityClick = () => {
        if (identitySuppressClick.current) {
            identitySuppressClick.current = false;
            return;
        }
        togglePanel();
    };
    const customModelMark = creditRoute === 'custom' ? text.llmCustomMark(customModelDetailText) : '';
    const botRowActionLabels = useMemo(() => ({
        rowActions: text.rowActions,
        editInfo: text.editInfo,
        styleInfo: text.styleInfo,
        botNetwork: text.botNetworkSettings,
        remove: text.remove,
    }), [text.rowActions, text.editInfo, text.styleInfo, text.botNetworkSettings, text.remove]);
    const rowActionHandlersRef = useRef({ openBotNetworkSettings, remove });
    rowActionHandlersRef.current = { openBotNetworkSettings, remove };
    const handleRowMenuOpenChange = useCallback((botId: string, next: boolean) => {
        setRowMenuId(next ? botId : null);
    }, []);
    const handleRowEdit = useCallback((bot: DesktopBot) => {
        setEditBot(bot);
        setEditNotice('');
    }, []);
    const handleRowStyle = useCallback((bot: DesktopBot) => {
        setStyleBot(bot);
    }, []);
    const handleRowNetwork = useCallback((bot: DesktopBot) => {
        void rowActionHandlersRef.current.openBotNetworkSettings(bot);
    }, []);
    const handleRowDelete = useCallback((botId: string) => {
        void rowActionHandlersRef.current.remove(botId);
    }, []);
    useEffect(() => {
        dismissedAskNoticeKeysRef.current.clear();
        chimePlayedKeysRef.current.clear();
        setAskNoticeDismissTick(t => t + 1);
    }, [userId]);

    useEffect(() => {
        pruneResolvedNoticeKeys({
            bots,
            activeRunsByBot,
            messagesByBot,
            collabAssignments: collab.assignments,
            dismissedKeys: dismissedAskNoticeKeysRef.current,
            chimeKeys: chimePlayedKeysRef.current,
        });
    }, [bots, activeRunsByBot, messagesByBot, collab.assignments]);

    const pendingAskNotice: PendingAskNotice | null = useMemo(
        () => pickPendingAskNotice({
            bots,
            selectedBotId: selectedId,
            activeRunsByBot,
            messagesByBot,
            collabAssignments: collab.assignments,
            dismissedKeys: dismissedAskNoticeKeysRef.current,
        }),
        [bots, selectedId, activeRunsByBot, messagesByBot, collab.assignments, askNoticeDismissTick],
    );

    useEffect(() => {
        const handoffKey = handoffNotice ? `handoff:${handoffNotice.botId}:${handoffNotice.reason}` : '';
        const askKey = !handoffNotice && pendingAskNotice ? (pendingAskNotice.questionKey || pendingAskNotice.key) : '';
        let shouldChime = false;
        if (handoffKey && !chimePlayedKeysRef.current.has(handoffKey)) {
            chimePlayedKeysRef.current.add(handoffKey);
            shouldChime = true;
        }
        if (askKey && !chimePlayedKeysRef.current.has(askKey)) {
            chimePlayedKeysRef.current.add(askKey);
            shouldChime = true;
        }
        if (shouldChime) {
            playDesktopBotAttentionChime();
        }
    }, [handoffNotice, pendingAskNotice]);

    const openPendingAskNotice = (notice: PendingAskNotice) => {
        dismissNoticeKeys(dismissedAskNoticeKeysRef.current, notice);
        setAskNoticeDismissTick(t => t + 1);
        setSelectedCollabId('');
        setSelectedId(notice.botId);
        updateMessagesByBot(prev => prev[notice.botId] ? prev : { ...prev, [notice.botId]: transcriptForBot(userId, notice.botId) });
        requestAnimationFrame(() => {
            const log = chatRef.current?.querySelector('.desktop-bot-chat__log');
            if (log) log.scrollTop = log.scrollHeight;
        });
    };

    const groupedTranscript = useMemo(
        () => (selected ? groupBotFeedTranscript(messages, selected.title) : []),
        [messages, selected],
    );
    const collabBusyList = useMemo(() => {
        if (!collab.features.assignments) return [];
        return bots.flatMap(bot => {
            const phase = busyPhase(bot.id, messagesByBot[bot.id] || transcriptForBot(userId, bot.id));
            return phase === 'execute' || phase === 'plan'
                ? [{ bot: bot.id, phase, task: shownDesktopBotActivity(activityByBot[bot.id]) }]
                : [];
        });
    }, [collab.features.assignments, bots, messagesByBot, userId, activityByBot, busyPhase]);
    return (
        <section
            ref={workspaceRef}
            className={'desktop-bot-workspace' + (listResizing ? ' is-list-resizing' : '') + (identityDragging ? ' is-identity-dragging' : '') + (listCollapsed ? ' is-list-collapsed' : '')}
            data-testid="desktop-bot-workspace"
            data-user-id={userId}
            style={{ '--desktop-bot-list-width': `${listWidth}px` } as CSSProperties}
        >
            {/* 忙碌描边：一次膨胀，贴着身体。必须和头像在同一份文档里。
                display:none / hidden 会让 Chromium 丢掉这张滤镜，圈就没了。
                颜色写死在这里：滤镜不在头像节点上，读不到头像上的 CSS 变量。 */}
            <svg width="0" height="0" aria-hidden="true" focusable="false" style={{ position: 'absolute' }}>
                <filter id="bot-avatar-busy-ring" x="-40%" y="-40%" width="180%" height="180%" colorInterpolationFilters="sRGB">
                    <feMorphology in="SourceAlpha" operator="dilate" radius="1.5" result="dil" />
                    <feFlood floodColor="#b45309" result="flood" />
                    <feComposite in="flood" in2="dil" operator="in" result="stroke" />
                    <feGaussianBlur in="stroke" stdDeviation="0.8" result="blur" />
                    <feComponentTransfer in="blur" result="glow">
                        <feFuncA type="linear" slope="0.7" />
                    </feComponentTransfer>
                    <feMerge>
                        <feMergeNode in="glow" />
                        <feMergeNode in="stroke" />
                        <feMergeNode in="SourceGraphic" />
                    </feMerge>
                </filter>
            </svg>
            {handoffNotice ? (
                <div
                    className="desktop-bot-handoff-notice"
                    data-testid="desktop-bot-handoff-notice"
                    role="button"
                    tabIndex={0}
                    onClick={() => openHandoffScreen(handoffNotice)}
                    onKeyDown={(event) => {
                        // Keys on the × button bubble here; only the wrapper
                        // itself opens the takeover, or Enter on × would
                        // preventDefault its click away and open instead.
                        if (event.target !== event.currentTarget) return;
                        if (event.key !== 'Enter' && event.key !== ' ') return;
                        event.preventDefault();
                        openHandoffScreen(handoffNotice);
                    }}
                >
                    <strong>{bots.find(bot => bot.id === handoffNotice.botId)?.title || text.myDesktop}</strong>
                    <span>{isMachineAttention(handoffNotice.reason) ? visibleDesktopText(handoffNotice.reason, lang) : (handoffNotice.reason || text.handoffFallback(handoffStepOf(activeRunsByBot[handoffNotice.botId])))}</span>
                    {/* Dismiss only clears the bubble; the click must not fall
                        through to the open-handoff handler on the wrapper. The
                        latch stays, so the same episode does not re-nag. */}
                    <button
                        type="button"
                        className="desktop-bot-handoff-notice__close"
                        data-testid="desktop-bot-handoff-notice-close"
                        aria-label={text.handoffNoticeClose}
                        title={text.handoffNoticeClose}
                        onClick={(event) => {
                            event.stopPropagation();
                            setHandoffNotice(null);
                        }}
                    >
                        <svg width="10" height="10" viewBox="0 0 14 14" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true">
                            <path d="M3 3l8 8M11 3l-8 8" />
                        </svg>
                    </button>
                </div>
            ) : pendingAskNotice ? (
                <div
                    className="desktop-bot-handoff-notice desktop-bot-ask-notice"
                    data-testid="desktop-bot-ask-notice"
                    role="button"
                    tabIndex={0}
                    aria-live="polite"
                    title={localizeText(lang, 'Click to open this MBot', '点击跳转到该 MBot 处理', '點擊跳轉到該 MBot 處理')}
                    onClick={() => openPendingAskNotice(pendingAskNotice)}
                    onKeyDown={(event) => {
                        if (event.target !== event.currentTarget) return;
                        if (event.key !== 'Enter' && event.key !== ' ') return;
                        event.preventDefault();
                        openPendingAskNotice(pendingAskNotice);
                    }}
                >
                    <strong>
                        {pendingAskNotice.botTitle} · {
                            pendingAskNotice.kind === 'secret'
                                ? (lang.startsWith('en') ? 'Credential needed' : lang.includes('Hant') ? '需要輸入憑據' : '需要输入凭据')
                                : pendingAskNotice.kind === 'confirm'
                                    ? (lang.startsWith('en') ? 'Needs confirmation' : lang.includes('Hant') ? '需要確認' : '需要确认')
                                    : pendingAskNotice.kind === 'text'
                                        ? (lang.startsWith('en') ? 'Needs your reply' : lang.includes('Hant') ? '需要你回覆' : '需要你回复')
                                        : (lang.startsWith('en') ? 'Needs your choice' : lang.includes('Hant') ? '需要你選擇' : '需要你选择')
                        }
                    </strong>
                    <span>{pendingAskNotice.question}</span>
                    <button
                        type="button"
                        className="desktop-bot-handoff-notice__close"
                        data-testid="desktop-bot-ask-notice-close"
                        aria-label={text.handoffNoticeClose}
                        title={text.handoffNoticeClose}
                        onClick={(event) => {
                            event.stopPropagation();
                            dismissNoticeKeys(dismissedAskNoticeKeysRef.current, pendingAskNotice);
                            setAskNoticeDismissTick(t => t + 1);
                        }}
                    >
                        <svg width="10" height="10" viewBox="0 0 14 14" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true">
                            <path d="M3 3l8 8M11 3l-8 8" />
                        </svg>
                    </button>
                </div>
            ) : null}
            <aside className="desktop-bot-workspace__list-pane" aria-label={text.listTitle}>
                <header className="desktop-bot-workspace__bar">
                    <HubConnectionBadge lang={lang} />
                    <div className="desktop-bot-workspace__bar-head">
                        <div className="desktop-bot-workspace__bar-actions">
                            {customModelMark ? (
                                <span
                                    className="desktop-bot-workspace__custom-model"
                                    data-testid="desktop-bot-custom-model"
                                    role="img"
                                    title={customModelMark}
                                    aria-label={customModelMark}
                                >
                                    <CustomModelIcon />
                                </span>
                            ) : null}
                            <button type="button" className="desktop-bot-workspace__create" data-testid="desktop-bot-create" onClick={create}>
                                <svg className="desktop-bot-workspace__btn-icon" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
                                    <path d="M8 3.25v9.5M3.25 8h9.5" />
                                </svg>
                                <span>{text.create}</span>
                            </button>
                            <button type="button" className="desktop-bot-workspace__settings" data-testid="desktop-bot-llm" aria-label={text.llmSettingsHint} title={text.llmSettingsHint} onClick={() => { void openLLMSettings(); }}>
                                <svg className="desktop-bot-workspace__btn-icon" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <line x1="2.5" y1="5" x2="4.4" y2="5" />
                                    <line x1="7.6" y1="5" x2="13.5" y2="5" />
                                    <circle cx="6" cy="5" r="1.6" />
                                    <line x1="2.5" y1="11" x2="8.9" y2="11" />
                                    <line x1="12.1" y1="11" x2="13.5" y2="11" />
                                    <circle cx="10.5" cy="11" r="1.6" />
                                </svg>
                                <span>{text.llmSettings}</span>
                            </button>
                            {botOrder.length > 0 ? (
                                <button
                                    type="button"
                                    className="desktop-bot-workspace__sort-by-name"
                                    data-testid="desktop-bot-sort-by-name"
                                    aria-label={text.sortByName}
                                    title={text.sortByName}
                                    onClick={() => { resetBotOrder(); }}
                                >
                                    <SortByNameIcon />
                                </button>
                            ) : null}
                        </div>
                    </div>
                </header>
                {listNotice ? <p className="desktop-bot-workspace__empty" data-testid="desktop-bot-list-error" role="status">{listNotice}</p> : null}
                {bots.length === 0 && collabGroups.length === 0 && !listFailed ? (
                    <p className="desktop-bot-workspace__empty" data-testid="desktop-bot-empty">{text.empty}</p>
                ) : (
                    <ul
                        ref={listRef}
                        className="desktop-bot-workspace__list"
                        onPointerMove={onListDragMove}
                        onPointerUp={onListDragEnd}
                        onPointerCancel={cancelRowDrag}
                        onLostPointerCapture={cancelRowDrag}
                    >
                        {shownBots.length > 0 ? (
                            <li
                                className="desktop-bot-workspace__section-header"
                                role="presentation"
                                data-testid="desktop-bot-section-mine"
                            >
                                <span className="desktop-bot-workspace__section-label">
                                    {localizeText(lang, 'My Bots', '我的 Bot', '我的 Bot')}
                                </span>
                                <span className="desktop-bot-workspace__section-count" aria-hidden="true">
                                    {shownBots.length}
                                </span>
                                <span className="desktop-bot-workspace__section-line" aria-hidden="true" />
                            </li>
                        ) : null}
                        {shownBots.map(bot => {
                            const description = botDescriptionOf(bot, text);
                            const rowPhase = busyPhase(bot.id, messagesByBot[bot.id] || transcriptForBot(userId, bot.id));
                            const modeLabel = desktopModeLabelOf(bot, text);
                            // 聊天回复的未读 + 主动说话的未读（承诺提醒走的是后者）。
                            const unreadCount = (unreadByBot[bot.id] || 0) + (saidUnreadState.counts[bot.id] || 0);
                            const isSelected = !selectedCollab && selectedId === bot.id;
                            return (
                                <li
                                    key={bot.id}
                                    className={'desktop-bot-workspace__row' + (isSelected ? ' is-selected' : '') + (draggingBotId === bot.id ? ' is-dragging' : '') + (rowPhase ? ' is-busy' : '')}
                                    data-testid={`desktop-bot-${bot.id}`}
                                    data-bot-row=""
                                >
                                    <button
                                        type="button"
                                        className="desktop-bot-workspace__grip"
                                        data-testid={`desktop-bot-grip-${bot.id}`}
                                        data-bot-id={bot.id}
                                        aria-label={`${text.reorderRow} ${bot.title}. ${text.reorderHint}`}
                                        aria-keyshortcuts="ArrowUp ArrowDown"
                                        title={text.reorderHint}
                                        onPointerDown={(event) => onRowDragStart(event, bot.id)}
                                        onKeyDown={(event) => {
                                            if (event.key === 'ArrowUp') {
                                                event.preventDefault();
                                                moveRowWithKeyboard(bot.id, -1);
                                            } else if (event.key === 'ArrowDown') {
                                                event.preventDefault();
                                                moveRowWithKeyboard(bot.id, 1);
                                            }
                                        }}
                                    >
                                        <GripIcon />
                                    </button>
                                    <button type="button" className="desktop-bot-workspace__open" aria-pressed={isSelected} onClick={() => selectBot(bot)}>
                                        <BotAvatar className="desktop-bot-workspace__avatar" color={lookOf(bot).color} shape={lookOf(bot).shape} />
                                        <span className="desktop-bot-workspace__who">
                                            <span className="desktop-bot-workspace__titleline">
                                                <strong>{bot.title}</strong>
                                                {bot.primary ? <em className="desktop-bot-workspace__primary" data-testid={`desktop-bot-primary-${bot.id}`}>{text.primaryMark}</em> : null}
                                                <em className="desktop-bot-workspace__mode" data-testid={`desktop-bot-mode-${bot.id}`}>{modeLabel}</em>
                                            </span>
                                            <span>{description}</span>
                                        </span>
                                        {rowPhase ? (
                                            <span className="desktop-bot-workspace__sr">{rowPhase === 'execute' ? text.workingTag : text.arrangingTag}</span>
                                        ) : null}
                                        {unreadCount > 0 ? (
                                            <span
                                                className="desktop-bot-workspace__state is-unread"
                                                data-testid={`desktop-bot-row-unread-${bot.id}`}
                                                title={text.unreadTag(unreadCount)}
                                            >
                                                {/* 看得见的点和数字对读屏是噪音（会念成一个孤零零的
                                                    "2"），真正要说的话放进 sr-only，名字里才完整。 */}
                                                <i aria-hidden="true" />
                                                <b aria-hidden="true">{unreadCount > 99 ? '99+' : unreadCount}</b>
                                                <span className="desktop-bot-workspace__sr">{' '}{text.unreadTag(unreadCount)}</span>
                                            </span>
                                        ) : null}
                                    </button>
                                    <BotRowActions
                                        bot={bot}
                                        open={rowMenuId === bot.id}
                                        onOpenChange={handleRowMenuOpenChange}
                                        labels={botRowActionLabels}
                                        onEdit={handleRowEdit}
                                        onStyle={handleRowStyle}
                                        onNetwork={handleRowNetwork}
                                        onDelete={handleRowDelete}
                                    />
                                </li>
                            );
                        })}
                        {collabGroups.length > 0 ? (
                            <li
                                className={'desktop-bot-workspace__section-header is-collab' + (shownBots.length > 0 ? ' has-divider' : '')}
                                role="presentation"
                                data-testid="desktop-bot-section-collab"
                            >
                                <span className="desktop-bot-workspace__section-label">
                                    {localizeText(lang, 'Collaboration Bots', '协作 Bot', '協作 Bot')}
                                </span>
                                <span className="desktop-bot-workspace__section-count" aria-hidden="true">
                                    {collabThreads.length}
                                </span>
                                <span className="desktop-bot-workspace__section-line" aria-hidden="true" />
                            </li>
                        ) : null}
                        {collabGroups.map(group => {
                            const groupLabel = group.contact || localizeText(lang, 'Collaboration', '协作用户', '協作使用者');
                            const hasMore = group.threads.length > BOT_COLLAB_GROUP_PREVIEW_LIMIT;
                            const isExpanded = !!expandedCollabGroups[group.key];
                            let visibleThreads = hasMore && !isExpanded
                                ? group.threads.slice(0, BOT_COLLAB_GROUP_PREVIEW_LIMIT)
                                : group.threads;
                            if (hasMore && !isExpanded && selectedCollab && !visibleThreads.some(t => t.id === selectedCollab.id)) {
                                const activeInGroup = group.threads.find(t => t.id === selectedCollab.id);
                                if (activeInGroup) visibleThreads = [...visibleThreads, activeInGroup];
                            }
                            const hiddenCount = group.threads.length - visibleThreads.length;
                            return (
                                <Fragment key={`collab-group-${group.key || 'unknown'}`}>
                                    <li
                                        className="desktop-bot-workspace__collab-divider"
                                        role="presentation"
                                        data-testid={`desktop-bot-collab-group-${group.key || 'unknown'}`}
                                    >
                                        <span className="desktop-bot-workspace__collab-divider-line" aria-hidden="true" />
                                        <span className="desktop-bot-workspace__collab-divider-name" title={groupLabel}>{groupLabel}</span>
                                        <span className="desktop-bot-workspace__collab-divider-line" aria-hidden="true" />
                                    </li>
                                    {visibleThreads.map(thread => {
                                        const isSelected = selectedCollab?.id === thread.id;
                                        const dirLabel = collabDirectionLabel(thread.direction, lang);
                                        const displayTitle = collabDisplayTitle(thread);
                                        const subtitle = thread.lastMessage || dirLabel;
                                        return (
                                            <li
                                                key={thread.id}
                                                className={'desktop-bot-workspace__row desktop-bot-workspace__row--collab' + (isSelected ? ' is-selected' : '')}
                                                data-testid={`desktop-bot-collab-${thread.id}`}
                                            >
                                                <button
                                                    type="button"
                                                    className="desktop-bot-workspace__open desktop-bot-workspace__open--collab"
                                                    aria-pressed={isSelected}
                                                    onClick={() => {
                                                        setRowMenuId(null);
                                                        setSelectedCollabId(thread.id);
                                                    }}
                                                >
                                                    <BotAvatar
                                                        className="desktop-bot-workspace__avatar"
                                                        color={collabBotLook(thread).color}
                                                        shape={collabBotLook(thread).shape}
                                                    />
                                                    <span className="desktop-bot-workspace__who">
                                                        <span className="desktop-bot-workspace__titleline">
                                                            <strong>{displayTitle}</strong>
                                                            <em className={'desktop-bot-workspace__collab-dir' + (thread.direction === 'incoming' ? ' is-incoming' : '')}>
                                                                {dirLabel}
                                                            </em>
                                                            {thread.direction === 'incoming' ? (
                                                                <em className="desktop-bot-workspace__collab-dir is-readonly" data-testid={`desktop-bot-collab-readonly-${thread.id}`}>
                                                                    {collabReadOnlyLabel(lang)}
                                                                </em>
                                                            ) : null}
                                                        </span>
                                                        <span>{subtitle}</span>
                                                    </span>
                                                </button>
                                            </li>
                                        );
                                    })}
                                    {hasMore && (isExpanded || hiddenCount > 0) ? (
                                        <li className="desktop-bot-workspace__collab-toggle-row">
                                            <button
                                                type="button"
                                                className="desktop-bot-workspace__collab-toggle"
                                                data-testid={`desktop-bot-collab-toggle-${group.key || 'unknown'}`}
                                                aria-expanded={isExpanded}
                                                onClick={() => {
                                                    setExpandedCollabGroups(prev => ({
                                                        ...prev,
                                                        [group.key]: !prev[group.key],
                                                    }));
                                                }}
                                            >
                                                {isExpanded
                                                    ? localizeText(lang, 'Collapse', '收起', '收合')
                                                    : localizeText(lang, `Show more (${hiddenCount})`, `展开更多（还有 ${hiddenCount} 个）`, `展開更多（還有 ${hiddenCount} 個）`)}
                                            </button>
                                        </li>
                                    ) : null}
                                </Fragment>
                            );
                        })}
                    </ul>
                )}
                <footer className="desktop-bot-workspace__lede">
                    <div className="desktop-bot-workspace__lede-credits">
                        {creditReadout ? (
                            <span className="desktop-bot-workspace__credit-readout" data-testid="desktop-bot-list-credits" data-notice={creditReadout.notice || 'ok'}>
                                <CreditMark />
                                <span className="desktop-bot-workspace__credit-label">{text.creditsLeft} </span>
                                <span className="desktop-bot-workspace__credit-figures">
                                    {creditReadout.unlimited ? text.creditsUnlimited : `${formatDesktopCredit(creditReadout.remaining)} / ${formatDesktopCredit(creditReadout.total)}`}
                                </span>
                            </span>
                        ) : null}
                        <button type="button" className="desktop-bot-workspace__lede-topup" data-testid="desktop-bot-list-topup" aria-label={text.creditTopUp} title={text.creditTopUp} onClick={() => openSettingsTab('redeem')}><CreditTopUpIcon /></button>
                    </div>
                    <p className="desktop-bot-workspace__lede-desc">{text.shared(ledeDeviceWord)}</p>
                </footer>
                {statusFooter ? (
                    <div className="desktop-bot-workspace__status-footer" data-testid="desktop-bot-status-footer">
                        {statusFooter}
                    </div>
                ) : null}
            </aside>
            <div
                className={'desktop-bot-workspace__resize' + (listResizing ? ' is-dragging' : '')}
                data-testid="desktop-bot-list-resize"
                role="separator"
                aria-orientation="vertical"
                aria-valuemin={LIST_WIDTH_MIN}
                aria-valuemax={listWidthMax}
                aria-valuenow={listWidth}
                aria-label={text.resizeList}
                title={text.resizeListHint}
                tabIndex={0}
                onPointerDown={onListResizePointerDown}
                onPointerMove={onListResizePointerMove}
                onPointerUp={finishListResize}
                onPointerCancel={finishListResize}
                onLostPointerCapture={finishListResize}
                onDoubleClick={() => persistListWidth(LIST_WIDTH_DEFAULT)}
                onKeyDown={onListResizeKeyDown}
            />
            <section ref={chatRef} className="desktop-bot-chat" data-testid="desktop-bot-chat" aria-label={selectedCollab ? collabDisplayTitle(selectedCollab) : (selected ? selected.title : text.pick)}>
                {selectedCollab ? (
                    <div className="desktop-bot-collab-pane" data-testid="desktop-bot-collab-pane">
                        <header
                            ref={identityRef}
                            className={'desktop-bot-chat__header desktop-bot-collab-pane__header' + (identityDragging ? ' is-dragging' : '')}
                            data-testid="desktop-bot-collab-header"
                        >
                            <button
                                type="button"
                                className={'desktop-bot-chat__identity-btn desktop-bot-collab-pane__identity-card' + (collabPanelOpen ? ' is-open' : '')}
                                data-testid="desktop-bot-collab-open-details"
                                aria-pressed={collabPanelOpen}
                                aria-expanded={collabPanelOpen}
                                title={text.moveIdentity}
                                onPointerDown={onIdentityPointerDown}
                                onPointerMove={onIdentityPointerMove}
                                onPointerUp={finishIdentityDrag}
                                onPointerCancel={finishIdentityDrag}
                                onLostPointerCapture={finishIdentityDrag}
                                onClick={() => {
                                    if (identitySuppressClick.current) {
                                        identitySuppressClick.current = false;
                                        return;
                                    }
                                    setCollabPanelOpen(open => !open);
                                }}
                            >
                                <BotAvatar
                                    className="desktop-bot-workspace__avatar desktop-bot-chat__avatar"
                                    color={collabBotLook(selectedCollab).color}
                                    shape={collabBotLook(selectedCollab).shape}
                                />
                                <span className="desktop-bot-chat__identity">
                                    <strong>{collabDisplayTitle(selectedCollab)}</strong>
                                    <span className="desktop-bot-chat__status desktop-bot-collab-pane__meta" data-testid="desktop-bot-collab-meta">
                                        <i aria-hidden="true" />
                                        <span className="desktop-bot-collab-pane__meta-text" title={[selectedCollab.contact, collabDirectionLabel(selectedCollab.direction, lang), selectedCollab.direction === 'incoming' ? collabReadOnlyLabel(lang) : ''].filter(Boolean).join(' · ')}>
                                            {[selectedCollab.contact, collabDirectionLabel(selectedCollab.direction, lang), selectedCollab.direction === 'incoming' ? collabReadOnlyLabel(lang) : ''].filter(Boolean).join(' · ')}
                                        </span>
                                    </span>
                                </span>
                                <svg className="desktop-bot-chat__chevron" viewBox="0 0 16 16" aria-hidden="true" data-testid="desktop-bot-collab-chevron">
                                    <path d="M6 3.5 11 8l-5 4.5" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
                                </svg>
                            </button>
                        </header>
                        <BotCollabThreadChat
                            key={selectedCollab.id}
                            thread={selectedCollab}
                            lang={lang}
                            variant="workspace"
                            className="desktop-bot-collab-chat"
                            onMessageSent={(sentThread, sentText) => {
                                const nowIso = new Date().toISOString();
                                setCollabThreads(prev => prev.map(item => (
                                    item.id === sentThread.id
                                        ? { ...item, lastMessage: sentText, lastActivityAt: nowIso }
                                        : item
                                )));
                            }}
                        />
                    </div>
                ) : selected ? (
                    <>
                        <header ref={identityRef} className={'desktop-bot-chat__header' + (identityDragging ? ' is-dragging' : '')} data-testid="desktop-bot-identity">
                            <button
                                type="button"
                                className={'desktop-bot-chat__identity-btn' + (showDesktop ? ' is-open' : '')}
                                data-testid="desktop-bot-open-desktop"
                                aria-pressed={showDesktop}
                                aria-expanded={showDesktop}
                                title={text.moveIdentity}
                                onPointerDown={onIdentityPointerDown}
                                onPointerMove={onIdentityPointerMove}
                                onPointerUp={finishIdentityDrag}
                                onPointerCancel={finishIdentityDrag}
                                onLostPointerCapture={finishIdentityDrag}
                                onClick={onIdentityClick}
                            >
                                <BotAvatar className="desktop-bot-workspace__avatar desktop-bot-chat__avatar" color={lookOf(selected).color} shape={lookOf(selected).shape} />
                                <span className="desktop-bot-chat__identity">
                                    <strong>{selected.title}</strong>
                                    <span className={'desktop-bot-chat__status' + (statusPhase ? ' is-working' : '')} data-testid="desktop-bot-status"><i aria-hidden="true" />{statusText}</span>
                                </span>
                                <svg className="desktop-bot-chat__chevron" viewBox="0 0 16 16" aria-hidden="true" data-testid="desktop-bot-identity-chevron">
                                    <path d="M6 3.5 11 8l-5 4.5" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
                                </svg>
                            </button>
                        </header>
                        {collab.features.assignments ? <BotCollabStatus assignments={collab.assignments} bots={bots} lang={lang} busy={collabBusyList} /> : null}
                        <div
                            ref={logRef}
                            className="desktop-bot-chat__log"
                            data-testid="desktop-bot-log"
                            onScroll={onLogScroll}
                        >
                            <BotTranscriptChipProvider botId={selected.id} messages={messages}>
                            <div ref={logBodyRef} className="desktop-bot-chat__log-body">
                            {messages.length === 0 && welcomePhase !== 'done' ? (
                                <div key={selected.id} className="desktop-bot-chat__welcome" data-testid="desktop-bot-welcome">
                                    <div className="desktop-bot-chat__entry desktop-bot-chat__entry--assistant" data-message-role="assistant">
                                        <div className="desktop-bot-chat__bubble desktop-bot-chat__bubble--assistant is-plain" data-testid="desktop-bot-welcome-greeting">
                                            {text.welcomeGreeting(selected.title)}
                                        </div>
                                    </div>
                                    {welcomePhase !== 'skipped' ? (
                                        <DesktopBotOnboardingCard
                                            question={text.onboardingQuestion}
                                            options={text.onboardingOptions(deviceTabLabel)}
                                            otherPlaceholder={text.onboardingOther}
                                            skipLabel={text.onboardingSkip}
                                            onPick={option => answerDesktopBotOnboarding(selected.id, option)}
                                            onOther={typed => answerDesktopBotOnboarding(selected.id, typed)}
                                            onSkip={() => skipDesktopBotOnboarding(selected.id)}
                                        />
                                    ) : null}
                                </div>
                            ) : messages.length === 0 ? (
                                <p className="desktop-bot-chat__pick" data-testid="desktop-bot-pick">{text.pickEmpty}</p>
                            ) : null}
                            {(() => {
                                let lastDividerTimeMs = 0;
                                const renderTimeDivider = (key: string, tsMs: number) => {
                                    if (!shouldShowChatTimeDivider(lastDividerTimeMs, tsMs)) {
                                        if (tsMs > 0) lastDividerTimeMs = tsMs;
                                        return null;
                                    }
                                    lastDividerTimeMs = tsMs;
                                    return (
                                        <div key={`${key}:time`} className="desktop-bot-chat__time-divider" data-testid="desktop-bot-time-divider" role="separator">
                                            <span>{formatChatTimeDivider(tsMs, lang)}</span>
                                        </div>
                                    );
                                };
                                const renderAfterSaysForIds = (ids: string[]) => {
                                    if (!collab.features.say || ids.length === 0) return null;
                                    const afterSays = ids.flatMap(id => placedSays.after.get(id) || []);
                                    if (!afterSays.length) return null;
                                    const prevMs = lastDividerTimeMs;
                                    for (let si = afterSays.length - 1; si >= 0; si--) {
                                        const candidate = afterSays[si];
                                        if (candidate.message_kind === 'process') continue;
                                        const parsed = candidate.created_at ? Date.parse(candidate.created_at) : 0;
                                        if (Number.isFinite(parsed) && parsed > lastDividerTimeMs) {
                                            lastDividerTimeMs = parsed;
                                            break;
                                        }
                                    }
                                    return (
                                        <BotSaidInline items={afterSays} bots={bots} lookOf={lookOf} lang={lang} selfId={selected?.id || ''} prevTimeMs={prevMs} onOpenFile={openFeedFile} ensureFile={ensureSaidFilePath} loadFile={loadSaidPicture} onOpenShot={openShot} onPickOption={reply => { void send(reply, undefined, true, undefined, true); }} openLabel={text.viewShot} />
                                    );
                                };
                                return groupedTranscript.map(item => {
                                if (item.type === 'feedGroup') {
                                    const lines = item.entries.map(entry => entry.line);
                                    const groupTs = desktopBotMessageTimestampMs(item.entries[0]?.message);
                                    const divider = renderTimeDivider(item.id, groupTs);
                                    const lastGroupTs = desktopBotMessageTimestampMs(item.entries[item.entries.length - 1]?.message);
                                    if (lastGroupTs > 0) lastDividerTimeMs = lastGroupTs;
                                    const afterSaysNode = renderAfterSaysForIds(item.entries.map(entry => entry.message.id));
                                    return (
                                        <Fragment key={item.id}>
                                            {divider}
                                            <div className="desktop-bot-chat__entry desktop-bot-chat__entry--feed" data-message-role="feed">
                                                <BotFeedGroup lines={lines} onOpenFile={openFeedFile} />
                                            </div>
                                            {afterSaysNode}
                                        </Fragment>
                                    );
                                }
                                const message = item.message;
                                const sentMaterials = message.role === 'user' ? splitMaterials(message.content || '') : { text: message.content, paths: [] as string[] };
                                const rawBody = desktopBotBubbleBody(sentMaterials.text, message.failed === true, message.askUser?.question || '', lang);
                                const hasAttachments = !!(message.files?.length || message.localPaths?.length || message.images?.length || message.shotPaths?.length || message.attachmentIds?.length);
                                const fullBody = message.role === 'assistant'
                                    ? desktopBotCorrectAttachClaim(stripConfirmedOrderLead(rawBody), hasAttachments, lang)
                                    : rawBody;
                                const gatedDelegate = !!(message.crossNoteId && message.confirm === 'confirm');
                                const feedLine = !gatedDelegate && message.role === 'assistant' && (message.chat || message.crossNoteId) && !message.askUser && !message.localPaths?.length && !message.files?.length
                                    ? botFeedLineOf(message.content || '', selected.title, { feed: message.feed, failed: message.failed, requestId: message.requestId, detail: message.workOrder })
                                    : null;
                                if (feedLine) {
                                    const divider = renderTimeDivider(message.id, desktopBotMessageTimestampMs(message));
                                    const afterSaysNode = renderAfterSaysForIds([message.id]);
                                    return (
                                        <Fragment key={message.id}>
                                            {divider}
                                            <div className="desktop-bot-chat__entry desktop-bot-chat__entry--feed" data-message-role="feed">
                                                <BotFeedLine line={feedLine} onOpenFile={openFeedFile} />
                                            </div>
                                            {afterSaysNode}
                                        </Fragment>
                                    );
                                }
                                const hasNoticeBots = message.role === 'assistant' && !!(message.noticeBots && message.noticeBots.length > 0);
                                const hasInteractive = message.role === 'assistant' && !!(
                                    gatedDelegate
                                    || (message.options && message.options.length >= 2 && !message.optionsUsed && running)
                                    || (message.askUser?.options && message.askUser.options.length > 0 && !message.askResolved && !message.userControl)
                                    || message.delivery === 'failed'
                                    || (message.delivery === 'sent' && !message.failed)
                                    || message.noReading
                                    || (takeoverMessage && takeoverMessage.id === message.id)
                                    || (secretForSelected && secretForSelected.messageId === message.id)
                                );
                                if (message.role === 'assistant' && !message.failed && !hasAttachments && !hasNoticeBots && !hasInteractive) {
                                    const trimmedBody = fullBody.trim();
                                    if (!trimmedBody || isBareHostCompletionStamp(trimmedBody)) {
                                        return null;
                                    }
                                }
                                const divider = renderTimeDivider(message.id, desktopBotMessageTimestampMs(message));
                                // Extract host-formatted A/B options from plain assistant bubbles that
                                // did not carry structured askUser.options (e.g. replayed or say turns).
                                const extractedMsgOptions = message.role === 'assistant' && !message.pending && !message.failed && !message.askUser?.options?.length && !message.askResolved && !message.userControl
                                    ? extractHostAskOptions(fullBody)
                                    : null;
                                const displayFullBody = extractedMsgOptions ? extractedMsgOptions.bodyBefore : fullBody;
                                // Separate beats the bot split with a "---" line show as separate
                                // short bubbles; attachments, options and cards stay on the last one.
                                const beats = message.role === 'assistant' && !message.failed && !message.askUser ? splitBotBeats(displayFullBody) : [displayFullBody];
                                const body = beats[beats.length - 1];
                                const structured = message.role === 'assistant' && ((!message.failed && botMessageIsStructured(body)) || /maclaw:\/\/nav\/[a-z0-9-]+/i.test(body));
                                const hasBubbleContent = body.trim() !== '' || sentMaterials.paths.length > 0 || hasAttachments || hasNoticeBots;
                                return (
                                <BotMessageChipProvider key={message.id} botId={selected.id} localPaths={message.localPaths} shotPaths={message.shotPaths}>
                                <Fragment>
                                {divider}
                                {beats.slice(0, -1).filter(beat => beat.trim() !== '' && !isBareHostCompletionStamp(beat)).map((beat, beatIndex) => (
                                    <div key={`${message.id}:beat${beatIndex}`} className="desktop-bot-chat__entry desktop-bot-chat__entry--assistant" data-message-role="assistant" data-testid="desktop-bot-beat">
                                        <div className={`desktop-bot-chat__bubble desktop-bot-chat__bubble--assistant${botMessageIsStructured(beat) ? '' : ' is-plain'}`}>
                                            {botMessageIsStructured(beat) ? <BotMessageBody text={beat} /> : beat}
                                        </div>
                                    </div>
                                ))}
                                <div className={`desktop-bot-chat__entry desktop-bot-chat__entry--${message.role}`} data-message-role={message.role}>
                                    {hasBubbleContent ? (
                                    <div className={`desktop-bot-chat__bubble desktop-bot-chat__bubble--${message.role}${message.failed ? ' is-failed' : ''}${structured ? '' : ' is-plain'}`}>
                                        {structured ? <BotMessageBody text={body} /> : body}
                                        {sentMaterials.paths.length ? (
                                            <DesktopBotMaterialChips
                                                paths={sentMaterials.paths}
                                                userId={userId}
                                                botId={selected.id}
                                                lang={lang}
                                                previewByPath={materialPreviewByBot[selected.id]}
                                                loadRemotePreview={loadRemoteMaterialPreview}
                                                onPreview={openShot}
                                            />
                                        ) : null}
                                        {message.role === 'assistant' && message.noticeBots && message.noticeBots.length > 0 ? (
                                            <span className="desktop-bot-chat__notice-bots" data-testid="desktop-bot-notice-bots">
                                                {message.noticeBots.map(bot => (
                                                    <BotAvatar key={bot.id} className="desktop-bot-chat__notice-avatar" title={bot.name} {...lookOf(bots.find(item => item.id === bot.id) || { id: bot.id, title: bot.name })} />
                                                ))}
                                            </span>
                                        ) : null}
                                        {message.role === 'assistant' && !message.failed && message.shotPaths?.length ? message.shotPaths.map(path => (
                                            <BotShot key={path} path={path} botId={selected.id} runId={message.runId} alt={text.screenshot} openLabel={text.viewShot} onOpen={openShot} retryLabel={text.pictureRetry} />
                                        )) : null}
                                        {message.role === 'assistant' && !message.failed && !message.shotPaths?.length && message.attachmentIds?.length && selected ? message.attachmentIds.map(id => (
                                            <AttachmentShot key={id} botId={selected.id} runId={message.runId} id={id} alt={text.screenshot} openLabel={text.viewShot} onOpen={openShot} retryLabel={text.pictureRetry} />
                                        )) : null}
                                        {message.role === 'assistant' && !message.failed && !message.shotPaths?.length && message.images?.length ? message.images.map((image, index) => (
                                            <InlineChatShot
                                                key={`${message.id}:${index}:${image.data.length}`}
                                                mime={image.mime}
                                                data={image.data}
                                                alt={text.screenshot}
                                                openLabel={text.viewShot}
                                                onOpen={openShot}
                                            />
                                        )) : null}
                                        {message.role === 'assistant' && !message.failed && message.localPaths?.length ? (
                                            <TaskResultArtifacts paths={message.localPaths} messageId={message.id} lang={lang} onOpen={(event, path) => { void openBotFile(event, path, selected.id).catch(() => {}); }} />
                                        ) : null}
                                        {message.role === 'assistant' && !message.failed && !message.localPaths?.length && message.files?.length ? (
                                            <>
                                                {message.files.filter(file => saidFileIsImage(file) && file.data).map(file => (
                                                    <InlineChatShot
                                                        key={file.name}
                                                        mime={file.mime}
                                                        data={file.data}
                                                        alt={file.name}
                                                        openLabel={text.viewShot}
                                                        onOpen={openShot}
                                                    />
                                                ))}
                                                {message.files.some(file => !(saidFileIsImage(file) && file.data)) ? (
                                                    <BotFileArtifactCard
                                                        messageId={message.id}
                                                        lang={lang}
                                                        files={message.files.filter(file => !(saidFileIsImage(file) && file.data)).map(file => ({
                                                            name: file.name,
                                                            ensurePath: () => saveDesktopDeliveredFile(selected.id, file),
                                                            onOpen: async () => { saveDesktopFile(file); },
                                                        }))}
                                                    />
                                                ) : null}
                                            </>
                                        ) : null}
                                    </div>
                                    ) : null}
                                    {message.role === 'user' && message.routedTo && !message.routedUndone ? (
                                        <div className="desktop-bot-chat__routed" data-testid="desktop-bot-routed">
                                            <span>{routedLine(lang, message.routedTitle)}</span>
                                            <button
                                                type="button"
                                                className="desktop-bot-chat__continue-clear"
                                                data-testid="desktop-bot-routed-undo"
                                                onClick={() => { void undoFollowUpRoute(selected.id, message); }}
                                            >{lang.startsWith('zh') ? '改为新的事' : 'New message'}</button>
                                        </div>
                                    ) : null}
                                    {message.role === 'assistant' && !message.pending && desktopThreadOf(selected.id, message.conversation) ? (
                                        <button
                                            type="button"
                                            className="desktop-bot-chat__continue-pick"
                                            data-testid="desktop-bot-continue-thread"
                                            onClick={() => setContinueForceByBot(current => ({ ...current, [selected.id]: { session: message.conversation } }))}
                                        >{lang.startsWith('zh') ? '继续这个任务' : 'Continue this task'}</button>
                                    ) : null}
                                    {message.role === 'assistant' && message.options && message.options.length >= 2 && !message.optionsUsed && running ? (
                                        <DesktopBotOptionChips
                                            options={message.options}
                                            lang={lang}
                                            onPick={option => { void pickDesktopBotOption(message.id, option, option); }}
                                            onOther={typed => { void pickDesktopBotOption(message.id, typed, typed, true); }}
                                        />
                                    ) : null}
                                    {/* No confirm button: an arranged plan continues on its own (runArrangedPlan).
                                        A person-gated cross-bot delegate is the exception — it waits for
                                        the explicit 允许/拒绝 here. */}
                                    {message.role === 'assistant' && !message.pending && message.crossNoteId && message.confirm === 'confirm' ? (
                                        <div className="desktop-bot-chat__choices" data-testid="desktop-bot-cross-decision">
                                            {!message.crossDecision ? (
                                                <span className="desktop-bot-chat__cross-hint">{lang.startsWith('zh') ? '这一步涉及付款或删除，等你决定：' : 'This step involves payment or deletion — your call:'}</span>
                                            ) : null}
                                            {message.crossDecision ? (
                                                <span className="desktop-bot-chat__cross-decision">{message.crossDecision === 'approved' ? (lang.startsWith('zh') ? '已允许，交由 MBot 执行。' : 'Allowed.') : (lang.startsWith('zh') ? '已拒绝。' : 'Rejected.')}</span>
                                            ) : (
                                                <>
                                                    <button type="button" data-testid="desktop-bot-cross-approve" onClick={() => decideCrossDelegate(selected.id, message.id, message.crossNoteId || '', true)}>
                                                        <span className="desktop-bot-chat__choice-key" aria-hidden="true">✓</span>
                                                        <span>{lang.startsWith('zh') ? '允许' : 'Allow'}</span>
                                                    </button>
                                                    <button type="button" data-testid="desktop-bot-cross-reject" onClick={() => decideCrossDelegate(selected.id, message.id, message.crossNoteId || '', false)}>
                                                        <span className="desktop-bot-chat__choice-key" aria-hidden="true">✕</span>
                                                        <span>{lang.startsWith('zh') ? '拒绝' : 'Reject'}</span>
                                                    </button>
                                                </>
                                            )}
                                        </div>
                                    ) : null}
                                    {message.role === 'assistant' && !message.pending ? (() => {
                                        const authReq = extractDesktopBotAuthRequest(message.content);
                                        if (!authReq) return null;
                                        return (
                                            <div className="desktop-bot-auth-card" data-testid="desktop-bot-auth-card">
                                                <div className="desktop-bot-auth-card__head">
                                                    <span className="desktop-bot-auth-card__badge" aria-hidden="true">!</span>
                                                    <span className="desktop-bot-auth-card__title">
                                                        {lang.startsWith('zh') ? `需要 ${authReq.service} 授权` : `${authReq.service} authorization required`}
                                                    </span>
                                                </div>
                                                {authReq.code ? (
                                                    <div className="desktop-bot-auth-card__code-row">
                                                        <span className="desktop-bot-auth-card__code-label">{lang.startsWith('zh') ? '验证码' : 'Code'}</span>
                                                        <code className="desktop-bot-auth-card__code">{authReq.code}</code>
                                                        <button
                                                            type="button"
                                                            className="desktop-bot-auth-card__copy"
                                                            onClick={e => {
                                                                void navigator.clipboard?.writeText(authReq.code);
                                                                const btn = e.currentTarget;
                                                                const orig = lang.startsWith('zh') ? '复制' : 'Copy';
                                                                const prevTimer = Number(btn.dataset.copyTimer || 0);
                                                                if (prevTimer) window.clearTimeout(prevTimer);
                                                                btn.textContent = lang.startsWith('zh') ? '已复制' : 'Copied';
                                                                const timer = window.setTimeout(() => {
                                                                    if (btn.isConnected) {
                                                                        btn.textContent = orig;
                                                                        delete btn.dataset.copyTimer;
                                                                    }
                                                                }, 1500);
                                                                btn.dataset.copyTimer = String(timer);
                                                            }}
                                                        >
                                                            {lang.startsWith('zh') ? '复制' : 'Copy'}
                                                        </button>
                                                    </div>
                                                ) : null}
                                                <div className="desktop-bot-auth-card__actions">
                                                    <button
                                                        type="button"
                                                        className="desktop-bot-auth-card__primary"
                                                        onClick={() => BrowserOpenURL(authReq.url)}
                                                    >
                                                        {lang.startsWith('zh') ? `前往 ${authReq.service} 授权 →` : `Authorize ${authReq.service} →`}
                                                    </button>
                                                </div>
                                            </div>
                                        );
                                    })() : null}
                                    {((message.askUser?.options && message.askUser.options.length > 0) || extractedMsgOptions) && !message.askResolved && !message.userControl ? (
                                        <DesktopBotInquiryCard
                                            question={(() => {
                                                const q = (message.askUser?.question || extractedMsgOptions?.question || '').trim();
                                                // Avoid duplicating the exact question already shown in the bubble above.
                                                if (q && body.trim() && body.includes(q)) return '';
                                                return q;
                                            })()}
                                            options={message.askUser?.options?.length ? message.askUser.options : (extractedMsgOptions?.options || [])}
                                            allowMultiple={message.askUser?.options?.length ? askUserAllowsMultiple(message.askUser.inputType) : Boolean(extractedMsgOptions?.allowMultiple)}
                                            lang={lang}
                                            onSubmit={reply => {
                                                markAskResolved(selected.id, message.id);
                                                void send(reply, undefined, true, undefined, true, message.conversation, message.runId || '');
                                            }}
                                        />
                                    ) : null}
                                    {/* Delivery truth from the durable outbox. 'sent' means the order left
                                        this app but the Hub never confirmed it — shown as unconfirmed, not
                                        done. 'failed' shows the error plus an explicit idempotent retry.
                                        Nothing here re-sends on its own. */}
                                    {message.role === 'assistant' && message.delivery === 'failed' ? (
                                        <div className="desktop-bot-chat__delivery desktop-bot-chat__delivery--failed" data-testid="desktop-bot-delivery-failed">
                                            <span className="desktop-bot-chat__delivery-text">{message.deliveryFailed ? `${text.deliveryFailedLabel} ${message.deliveryFailed}` : text.deliveryFailedLabel}</span>
                                            {message.deliveryRetryable ? (
                                                <button type="button" className="desktop-bot-chat__action" data-testid="desktop-bot-delivery-retry" onClick={() => { void retryDelivery(selected.id, message.id); }}>{text.deliveryRetry}</button>
                                            ) : null}
                                        </div>
                                    ) : null}
                                    {/* delivery='sent' means Hub has not admitted the turn.
                                        Offer 「重试传送」 even while pending: a window-close
                                        abandon stays pending forever and would otherwise have
                                        no button. Relaunch refuses a live finish in this
                                        process; after a restart every abandoned row is idle. */}
                                    {message.role === 'assistant' && message.delivery === 'sent' && !message.failed ? (
                                        <div className="desktop-bot-chat__delivery desktop-bot-chat__delivery--pending" data-testid="desktop-bot-delivery-unconfirmed">
                                            <span className="desktop-bot-chat__delivery-text">{text.deliveryUnconfirmed}</span>
                                            <button type="button" className="desktop-bot-chat__action" data-testid="desktop-bot-delivery-retry" onClick={() => { void retryDelivery(selected.id, message.id); }}>{text.deliveryRetry}</button>
                                        </div>
                                    ) : null}
                                    {message.noReading ? (
                                        <div className="desktop-bot-chat__choices" data-testid="desktop-bot-no-reading">
                                            {/* Timed work whose time was never named cannot be armed by a
                                                verbatim resend; only the person can say when it should run. */}
                                            {message.noReading.kind === 'unscheduled' ? null : (
                                                <button type="button" data-testid="desktop-bot-reading-verbatim" onClick={() => { consumeNoReading(selected.id, message.id); void send(message.noReading!.text, message.noReading!.phase, true); }}>
                                                    <span className="desktop-bot-chat__choice-key" aria-hidden="true">→</span>
                                                    <span>{text.readingVerbatim}</span>
                                                </button>
                                            )}
                                            {/* Reading it again only makes sense when the reading failed. A
                                                message that was routed nowhere was understood perfectly well;
                                                offering to re-read it would send the person back into the
                                                same branch that just declined it. */}
                                            {message.noReading.kind === 'unrouted' ? null : (
                                                <button type="button" data-testid="desktop-bot-reading-again" onClick={() => { consumeNoReading(selected.id, message.id); void send(message.noReading!.text, message.noReading!.phase); }}>
                                                    <span className="desktop-bot-chat__choice-key" aria-hidden="true">⟳</span>
                                                    <span>{text.readingAgain}</span>
                                                </button>
                                            )}
                                        </div>
                                    ) : null}
                                    {takeoverMessage && takeoverMessage.id === message.id && !takeover && !botUsingDesktop(selected.id) && !selectedNoComputer ? (
                                        <button
                                            type="button"
                                            className="desktop-bot-chat__action"
                                            data-testid="desktop-bot-take-computer"
                                            title={botUsingDesktop(selected.id) ? text.takeoverBusyHint : text.takeComputerHint(deviceTabLabel)}
                                            onClick={() => enterTakeover(selected.id)}
                                        >{text.takeComputer(deviceTabLabel)}</button>
                                    ) : null}
                                    {secretForSelected && secretForSelected.messageId === message.id ? (
                                        <form className="desktop-bot-chat__secret" data-testid="desktop-bot-secret" onSubmit={event => { event.preventDefault(); void saveSecret(); }}>
                                            <p>{text.secretHint}</p>
                                            <label>
                                                {secretForSelected.name}
                                                <input type="password" autoComplete="off" data-testid="desktop-bot-secret-input" value={secretDraft} onChange={event => setSecretDraft(event.target.value)} />
                                            </label>
                                            <div className="desktop-bot-chat__secret-actions">
                                                <button type="submit" className="desktop-bot-chat__action" data-testid="desktop-bot-secret-save">{text.secretSave}</button>
                                                <button type="button" className="desktop-bot-chat__action desktop-bot-chat__action--quiet" data-testid="desktop-bot-secret-cancel" onClick={() => { setSecretPrompt(null); setSecretDraft(''); markAskResolved(selected.id, message.id); }}>{text.secretCancel}</button>
                                            </div>
                                        </form>
                                    ) : null}
                                </div>
                                {renderAfterSaysForIds([message.id])}
                                </Fragment>
                                </BotMessageChipProvider>
                                );
                            });
                            })()}
                            {!!selected && !handoffReturned(selected.id) && !selectedNoComputer && !handoffSettled && takeover && (personOperates || (!!handoffMessage && !agentOperating)) ? (
                                <p className="desktop-bot-chat__entry">
                                    <button type="button" className="desktop-bot-chat__action" data-testid="desktop-bot-return-control" onClick={() => resumeFromScreenHandoff(selected.id)}>{handoffReturnLabel}</button>
                                </p>
                            ) : null}
                            {collab.features.say ? (
                                <BotSaidInline items={placedSays.trailing} bots={bots} lookOf={lookOf} lang={lang} selfId={selected?.id || ''} prevTimeMs={desktopBotMessageTimestampMs(messages[messages.length - 1])} onOpenFile={openFeedFile} ensureFile={ensureSaidFilePath} loadFile={loadSaidPicture} onOpenShot={openShot} onPickOption={reply => { void send(reply, undefined, true, undefined, true); }} openLabel={text.viewShot} />
                            ) : null}
                            {(() => {
                                if (!selected || takeoverMessage || takeover || botUsingDesktop(selected.id) || selectedNoComputer) return null;
                                const waitingHandoff = (activeRunsByBot[selected.id] || []).some(row => row.waiting_for_user && Boolean(row.commitment_pending_ask?.handoff_answers));
                                const trailingSays = placedSays.trailing;
                                const lastSay = trailingSays.length > 0 ? trailingSays[trailingSays.length - 1] : null;
                                const sayAsksTakeover = !handoffSettled && !handoffReturned(selected.id) && trailingSayAsksTakeover(lastSay?.text, lastSay?.message_kind);
                                if (!waitingHandoff && !sayAsksTakeover) return null;
                                return (
                                    <p className="desktop-bot-chat__entry">
                                        <button
                                            type="button"
                                            className="desktop-bot-chat__action"
                                            data-testid="desktop-bot-take-computer"
                                            title={text.takeComputerHint(deviceTabLabel)}
                                            onClick={() => enterTakeover(selected.id)}
                                        >{text.takeComputer(deviceTabLabel)}</button>
                                    </p>
                                );
                            })()}
                            {secretForSelected && !messages.some(item => item.id === secretForSelected.messageId) ? (
                                <div className="desktop-bot-chat__msg desktop-bot-chat__msg--assistant">
                                    <form className="desktop-bot-chat__secret" data-testid="desktop-bot-secret" onSubmit={event => { event.preventDefault(); void saveSecret(); }}>
                                        <p>{text.secretHint}</p>
                                        <label>
                                            {secretForSelected.name}
                                            <input type="password" autoComplete="off" data-testid="desktop-bot-secret-input" value={secretDraft} onChange={event => setSecretDraft(event.target.value)} />
                                        </label>
                                        <div className="desktop-bot-chat__secret-actions">
                                            <button type="submit" className="desktop-bot-chat__action" data-testid="desktop-bot-secret-save">{text.secretSave}</button>
                                            <button type="button" className="desktop-bot-chat__action desktop-bot-chat__action--quiet" data-testid="desktop-bot-secret-cancel" onClick={() => { setSecretPrompt(null); setSecretDraft(''); }}>{text.secretCancel}</button>
                                        </div>
                                    </form>
                                </div>
                            ) : null}
                            </div>
                            </BotTranscriptChipProvider>
                        </div>
                        {creditReadout && creditRoute !== 'custom' && creditReadout.notice ? (
                            <div className="desktop-bot-credit" role="status" data-testid="desktop-bot-credit-notice">
                                <p>{creditReadout.notice === 'empty' ? text.creditEmpty : text.creditLow}</p>
                                <div className="desktop-bot-credit__actions">
                                    <button type="button" className="desktop-bot-credit__link" data-testid="desktop-bot-credit-topup" onClick={() => openSettingsTab('redeem')}>{text.creditTopUp}</button>
                                    <button type="button" className="desktop-bot-credit__link" data-testid="desktop-bot-credit-settings" onClick={() => { void openLLMSettings(); }}>{text.creditSettings}</button>
                                </div>
                            </div>
                        ) : null}
                        {botPending(selected.id) ? (
                            <p className="desktop-bot-chat__processing" data-testid="desktop-bot-processing" role="status">
                                <button type="button" className="desktop-bot-chat__processing-mark" data-testid="desktop-bot-pause" aria-label={text.stopWork} onClick={() => answerDesktopControl(selected.id, '', 'pause', 'quiet', 'pause-button')} />
                                <span className="desktop-bot-chat__processing-label">{understandingByBot[selected.id] && !askingByBot[selected.id] ? desktopBotUnderstandingLabel(lang) : desktopBotWorkingLabel(askingByBot[selected.id] || '', shownDesktopBotActivity(activityByBot[selected.id]))}{liveRunsOf(selected.id) > 1 ? <span className="desktop-bot-chat__processing-count" data-testid="desktop-bot-run-count">{lang.startsWith('zh') ? ` · ${liveRunsOf(selected.id)} 件同时在做` : ` · ${liveRunsOf(selected.id)} jobs at once`}</span> : null}</span>
                                {statusByBot[selected.id]?.text ? (
                                    <span className="desktop-bot-chat__processing-status" data-testid="desktop-bot-status-line" title={statusByBot[selected.id].text}>{statusByBot[selected.id].text}</span>
                                ) : null}
                                {processLinesForSelected.length ? (
                                    <DesktopBotProcessChip id={`status-${selected.id}`} text={processLinesForSelected.join('\n')} count={processLinesForSelected.length} lang={lang} />
                                ) : null}
                            </p>
                        ) : null}
                        {desktopThreadOf(selected.id, continueSessionForSend(selected.id, continueForceByBot[selected.id])) ? (
                            <div className="desktop-bot-chat__continue" data-testid="desktop-bot-continue">
                                <span>{lang.startsWith('zh') ? '接着你选的任务说' : 'Continuing the task you picked'}</span>
                                <button
                                    type="button"
                                    className="desktop-bot-chat__continue-clear"
                                    data-testid="desktop-bot-continue-clear"
                                    aria-label={lang.startsWith('zh') ? '改为新的事' : 'Start a new message'}
                                    onClick={() => setContinueForceByBot(current => ({ ...current, [selected.id]: { main: true } }))}
                                >{lang.startsWith('zh') ? '改为新的事' : 'New message'}</button>
                            </div>
                        ) : null}
                        <DesktopBotComposer
                            userId={userId}
                            botId={selected.id}
                            lang={lang}
                            value={commandByBotRef.current[selected.id] || ''}
                            draftVersion={commandDraftEpoch}
                            onChange={next => writeCommandSilent(selected.id, next)}
                            onLeaveBotDraft={writeCommandSilent}
                            onSubmit={() => {
                                if (secretOpenRef.current) return;
                                const pending = materialsByBot[selected.id] || [];
                                if (pending.some(item => item.status === 'uploading' || item.status === 'error')) return;
                                const doneItems = pending.filter(item => item.status === 'done' && item.path);
                                const paths = doneItems.map(item => item.path as string);
                                if (paths.length === 0) { void send(); return; }
                                const previewEntries = doneItems.filter(item => item.previewUrl);
                                if (previewEntries.length > 0) {
                                    setMaterialPreviewByBot(current => {
                                        const nextForBot = { ...(current[selected.id] || {}) };
                                        for (const entry of previewEntries) {
                                            if (entry.path && entry.previewUrl) nextForBot[entry.path] = entry.previewUrl;
                                        }
                                        return { ...current, [selected.id]: nextForBot };
                                    });
                                }
                                const draft = commandByBotRef.current[selected.id] || '';
                                const content = withMaterials(draft, paths, lang);
                                writeCommand(selected.id, '');
                                setMaterialsByBot(current => ({
                                    ...current,
                                    [selected.id]: (current[selected.id] || []).filter(item => item.status !== 'done'),
                                }));
                                void send(content);
                            }}
                            disabled={!!secretForSelected}
                            disabledReason={secretForSelected ? text.secretSendLocked : undefined}
                            onDisabledSendClick={secretForSelected ? () => {
                                const card = document.querySelector('[data-testid="desktop-bot-secret"]');
                                if (card instanceof HTMLElement) {
                                    card.scrollIntoView({ behavior: 'smooth', block: 'center' });
                                    const input = card.querySelector('input');
                                    if (input instanceof HTMLInputElement) input.focus();
                                }
                            } : undefined}
                            placeholder={text.messageTo(selected.title)}
                            ariaLabel={text.messageTo(selected.title)}
                            sendLabel={text.send}
                            leading={(
                                <DesktopBotMaterialStrip
                                    items={materialsByBot[selected.id] || []}
                                    lang={lang}
                                    disabled={!!secretForSelected}
                                    allowAttach={!selectedNoComputer}
                                    maxBytes={materialMaxBytes}
                                    onAttach={files => attachMaterials(selected.id, files)}
                                    onRemove={id => {
                                        materialStop.current.add(id);
                                        const target = (materialsByBot[selected.id] || []).find(item => item.id === id);
                                        revokeMaterialObjectUrl(target?.previewUrl);
                                        patchMaterial(selected.id, id, null);
                                    }}
                                    onPreview={openShot}
                                />
                            )}
                            onFiles={selectedNoComputer ? undefined : files => attachMaterials(selected.id, files)}
                            readyWithoutText={(materialsByBot[selected.id] || []).some(item => item.status === 'done')}
                            holdSend={(materialsByBot[selected.id] || []).some(item => item.status === 'uploading' || item.status === 'error')}
                            onVoiceText={spoken => { void send(spoken); }}
                        />
                        <p className="desktop-bot-chat__hint">{secretForSelected ? text.secretHint : text.composerHint}</p>
                    </>
                ) : (
                    <p className="desktop-bot-chat__pick" data-testid="desktop-bot-pick">{text.pick}</p>
                )}
            </section>
            {selectedCollab && collabPanelOpen ? (() => {
                const collabTitle = collabDisplayTitle(selectedCollab);
                const dirLabel = [
                    collabDirectionLabel(selectedCollab.direction, lang),
                    selectedCollab.direction === 'incoming' ? collabReadOnlyLabel(lang) : '',
                ].filter(Boolean).join(' · ');
                const relatedAssignments = (collab.assignments || []).filter(item => item.target_bot === selectedCollab.botId);
                const showCollabComputerTab =
                    selectedCollab.direction === 'incoming' ||
                    selectedCollab.desktopAccessLevel === 'view' ||
                    selectedCollab.desktopAccessLevel === 'takeover';
                const activeCollabTab = showCollabComputerTab ? collabPanelTab : 'details';
                return (
                    <aside className="desktop-bot-panel desktop-bot-collab-detail" data-testid="desktop-bot-collab-panel" aria-label={collabTitle}>
                        <div className="desktop-bot-panel__toolbar">
                            <button
                                type="button"
                                className="desktop-bot-panel__close"
                                data-testid="desktop-bot-collab-panel-close"
                                aria-label={text.hideDesktop}
                                onClick={() => setCollabPanelOpen(false)}
                            >
                                ×
                            </button>
                        </div>
                        <div className="desktop-bot-panel__who">
                            <BotAvatar
                                className="desktop-bot-panel__avatar"
                                color={collabBotLook(selectedCollab).color}
                                shape={collabBotLook(selectedCollab).shape}
                            />
                            <h2>{collabTitle}</h2>
                            <p className="desktop-bot-panel__description">
                                {selectedCollab.direction === 'outgoing'
                                    ? localizeText(lang, 'Collaborative guest bot · Uses the owner’s model and runtime settings', '协作机器人 · 使用主人配置的模型与运行环境', '協作機器人 · 使用主人設定的模型與執行環境')
                                    : localizeText(lang, 'Shared collaboration bot · Replies stay inside this collaboration', '已共享的协作机器人 · 回复仅在当前协作内传递', '已共用的協作機器人 · 回覆僅在當前協作內傳遞')}
                            </p>
                        </div>
                        {showCollabComputerTab ? (
                            <div className="desktop-bot-panel__tabs" role="tablist" data-testid="desktop-bot-collab-tabs">
                                <button
                                    type="button"
                                    role="tab"
                                    aria-selected={activeCollabTab === 'details'}
                                    data-testid="desktop-bot-collab-tab-details"
                                    onClick={() => setCollabPanelTab('details')}
                                >
                                    {text.details}
                                </button>
                                <button
                                    type="button"
                                    role="tab"
                                    aria-selected={activeCollabTab === 'computer'}
                                    data-testid="desktop-bot-collab-tab-computer"
                                    onClick={() => setCollabPanelTab('computer')}
                                >
                                    {localizeText(lang, 'Computer', '电脑', '電腦')}
                                </button>
                            </div>
                        ) : null}
                        {activeCollabTab === 'computer' ? (
                            <div className="desktop-bot-panel__details" data-testid="desktop-bot-collab-computer">
                                <BotCollabDesktopPanel
                                    thread={selectedCollab}
                                    lang={lang}
                                    onGrantChanged={nextLevel => {
                                        setCollabThreads(prev =>
                                            prev.map(t => (t.id === selectedCollab.id ? { ...t, desktopAccessLevel: nextLevel } : t)),
                                        );
                                    }}
                                />
                            </div>
                        ) : (
                        <div className="desktop-bot-panel__details" data-testid="desktop-bot-collab-details">
                            <dl className="desktop-bot-collab-detail__list">
                                <div className="desktop-bot-collab-detail__row">
                                    <dt>{localizeText(lang, 'Collaborator', '协作对象', '協作對象')}</dt>
                                    <dd>{selectedCollab.contact || '—'}</dd>
                                </div>
                                <div className="desktop-bot-collab-detail__row">
                                    <dt>{localizeText(lang, 'Relationship', '协作方向', '協作方向')}</dt>
                                    <dd>{dirLabel}</dd>
                                </div>
                                <div className="desktop-bot-collab-detail__row">
                                    <dt>{localizeText(lang, 'Configuration', '配置归属', '設定歸屬')}</dt>
                                    <dd>{localizeText(lang, 'Managed by owner (read-only)', '由主人管理（协作方仅可发指令与看结果）', '由主人管理（協作方僅可發指令與看結果）')}</dd>
                                </div>
                                <div className="desktop-bot-collab-detail__row">
                                    <dt>{localizeText(lang, 'Bot ID', 'Bot ID', 'Bot ID')}</dt>
                                    <dd><code>{selectedCollab.botId}</code></dd>
                                </div>
                                <div className="desktop-bot-collab-detail__row">
                                    <dt>{localizeText(lang, 'Invite ID', '协作 ID', '協作 ID')}</dt>
                                    <dd><code>{selectedCollab.inviteId}</code></dd>
                                </div>
                                {selectedCollab.lastActivityAt ? (
                                    <div className="desktop-bot-collab-detail__row">
                                        <dt>{localizeText(lang, 'Last activity', '最近动态', '最近動態')}</dt>
                                        <dd>{selectedCollab.lastActivityAt.replace('T', ' ').slice(0, 19)}</dd>
                                    </div>
                                ) : null}
                            </dl>
                            <div className="desktop-bot-collab-detail__section">
                                <h3>{localizeText(lang, 'Delegated tasks', '协作任务', '協作任務')}</h3>
                                {relatedAssignments.length === 0 ? (
                                    <p className="desktop-bot-collab-detail__empty">
                                        {localizeText(lang, 'No delegated tasks yet.', '暂无委派任务记录。', '暫無委派任務紀錄。')}
                                    </p>
                                ) : (
                                    <ul className="desktop-bot-collab-detail__tasks">
                                        {relatedAssignments.slice(0, 12).map(task => (
                                            <li key={task.id} className="desktop-bot-collab-detail__task">
                                                <strong>{task.task}</strong>
                                                <span>{task.state}{task.last_report ? ` · ${task.last_report.slice(0, 80)}` : ''}</span>
                                            </li>
                                        ))}
                                    </ul>
                                )}
                            </div>
                        </div>
                        )}
                    </aside>
                );
            })() : selected && showDesktop ? (
                <aside className="desktop-bot-panel" data-testid="desktop-bot-panel" aria-label={selected.title}>
                    <div className="desktop-bot-panel__toolbar">
                        <button type="button" className="desktop-bot-panel__close" data-testid="desktop-bot-stage-close" aria-label={text.hideDesktop} onClick={() => collapseStage(selected.id)}>×</button>
                    </div>
                    <div className="desktop-bot-panel__who">
                        <BotAvatar className={'desktop-bot-panel__avatar' + (statusPhase ? ' is-busy' : '')} color={lookOf(selected).color} shape={lookOf(selected).shape} />
                        <h2>{selected.title}</h2>
                        <p className="desktop-bot-panel__description">{botDescriptionOf(selected, text)}</p>
                    </div>
                    {(collabViewersByBot[selected.id] || []).length > 0 ? (() => {
                        const viewers = collabViewersByBot[selected.id] || [];
                        const first = viewers[0];
                        const actionLabel = first.mode === 'takeover' ? '正在接管' : '正在观看';
                        const extra = viewers.length > 1 ? `（另有 ${viewers.length - 1} 人观看）` : '';
                        return (
                            <div
                                data-testid="owner-collab-desktop-banner"
                                style={{
                                    display: 'flex',
                                    alignItems: 'center',
                                    justifyContent: 'space-between',
                                    gap: 8,
                                    margin: '0 16px 8px',
                                    padding: '8px 12px',
                                    borderRadius: 8,
                                    background: '#161b22',
                                    color: '#f0f6fc',
                                    fontSize: 12,
                                }}
                            >
                                <span>{`${first.viewer_contact || first.viewer_user_id} ${actionLabel} ${selected.title} 桌面${extra}`}</span>
                                <button
                                    type="button"
                                    data-testid="owner-collab-desktop-disconnect"
                                    style={{
                                        background: '#da3633',
                                        color: '#fff',
                                        border: 'none',
                                        borderRadius: 6,
                                        padding: '4px 10px',
                                        fontSize: 12,
                                        cursor: 'pointer',
                                        flexShrink: 0,
                                    }}
                                    onClick={() => {
                                        void ownerDisconnectBotCollabDesktops(selected.id)
                                            .then(() => setCollabViewersByBot(prev => ({ ...prev, [selected.id]: [] })))
                                            .catch(() => {});
                                    }}
                                >
                                    立即断开
                                </button>
                            </div>
                        );
                    })() : null}
                    <div className="desktop-bot-panel__tabs" role="tablist">
                        <button type="button" role="tab" id="desktop-bot-tab-details" aria-selected={panelSection === 'details'} aria-controls="desktop-bot-details" data-testid="desktop-bot-tab-details" onClick={() => setSectionByBot(prev => prev[selected.id] === 'details' ? prev : { ...prev, [selected.id]: 'details' })}>{text.details}</button>
                        <button type="button" role="tab" id="desktop-bot-tab-schedules" aria-selected={panelSection === 'schedules'} aria-controls="desktop-bot-schedules" data-testid="desktop-bot-tab-schedules" onClick={() => setSectionByBot(prev => prev[selected.id] === 'schedules' ? prev : { ...prev, [selected.id]: 'schedules' })}>{text.schedules}</button>
                        <button type="button" role="tab" id="desktop-bot-tab-tasks" aria-selected={panelSection === 'tasks'} aria-controls="desktop-bot-tasks" data-testid="desktop-bot-tab-tasks" onClick={() => setSectionByBot(prev => prev[selected.id] === 'tasks' ? prev : { ...prev, [selected.id]: 'tasks' })}>
                            <span>{text.tasks}</span>
                            {(() => {
                                const waitingCount = (activeRunsByBot[selected.id] || []).filter(row => {
                                    if (!row || row.stale) return false;
                                    const st = (row.commitment_status || row.status || '').trim();
                                    if (st === 'in_progress' || st === 'completed' || st === 'closed') return false;
                                    const wait = (row.commitment_wait_reason || '').trim();
                                    return row.waiting_for_user === true || wait === 'user_input' || wait === 'manual_review';
                                }).length;
                                return waitingCount > 0 ? (
                                    <span
                                        className="desktop-bot-panel__tab-badge"
                                        data-testid="desktop-bot-tab-tasks-badge"
                                        aria-label={localizeText(lang, `${waitingCount} waiting for reply`, `${waitingCount} 项等待回复`, `${waitingCount} 項等待回覆`)}
                                    >
                                        {waitingCount}
                                    </span>
                                ) : null;
                            })()}
                        </button>
                        <button type="button" role="tab" id="desktop-bot-tab-artifacts" aria-selected={panelSection === 'artifacts'} aria-controls="desktop-bot-artifacts" data-testid="desktop-bot-tab-artifacts" onClick={() => setSectionByBot(prev => prev[selected.id] === 'artifacts' ? prev : { ...prev, [selected.id]: 'artifacts' })}>{text.artifacts}</button>
                        <button type="button" role="tab" id="desktop-bot-tab-relay" aria-selected={panelSection === 'relay'} aria-controls="desktop-bot-relay" data-testid="desktop-bot-tab-relay" onClick={() => setSectionByBot(prev => prev[selected.id] === 'relay' ? prev : { ...prev, [selected.id]: 'relay' })}>{text.relayFiles}</button>
                        <button type="button" role="tab" id="desktop-bot-tab-notes" aria-selected={panelSection === 'notes'} aria-controls="desktop-bot-notes" data-testid="desktop-bot-tab-notes" onClick={() => setSectionByBot(prev => prev[selected.id] === 'notes' ? prev : { ...prev, [selected.id]: 'notes' })}>{text.projectNotes}</button>
                        {selectedNoComputer ? null : <button type="button" role="tab" id="desktop-bot-tab-computer" aria-selected={panelSection === 'computer'} aria-controls="desktop-bot-computer" data-testid="desktop-bot-tab-computer" onClick={() => showComputer(selected.id)}>{deviceTabLabel}</button>}
                    </div>
                    {panelSection === 'details' ? (
                        <div className="desktop-bot-panel__details" id="desktop-bot-details" data-testid="desktop-bot-details" role="tabpanel" aria-labelledby="desktop-bot-tab-details">
                            <dl className="desktop-bot-panel__sheet">
                                <div className="desktop-bot-panel__field">
                                    <dt>{text.status}</dt>
                                    <dd>
                                        <span className={'desktop-bot-panel__badge' + (statusPhase ? ' is-working' : '')}>
                                            <i aria-hidden="true" />
                                            {statusText}
                                        </span>
                                    </dd>
                                </div>
                                <div className="desktop-bot-panel__field">
                                    <dt>{deviceTabLabel}</dt>
                                    <dd>
                                        <span data-testid="desktop-bot-computer-place">{computerPlaceLabel(selected, desktopNodes, text)}</span>
                                        <span className="desktop-bot-panel__loc-summary" data-testid="desktop-bot-location-summary">
                                            {desktopLocationSummary(selected, desktopNodes, desktopStateByBot[selected.id], text)}
                                        </span>
                                    </dd>
                                </div>
                                <DesktopdConnDetails
                                    bot={selected}
                                    nodes={desktopNodes}
                                    defaultSrvNode={defaultSrvNode}
                                    desktopState={desktopStateByBot[selected.id]}
                                    text={text}
                                />
                                <div className="desktop-bot-panel__field">
                                    <dt>{text.created}</dt>
                                    <dd>{formatCreated(selected.createdAt) || '—'}</dd>
                                </div>
                                {creditReadout && creditRoute !== 'custom' ? (
                                    <>
                                        <div className="desktop-bot-panel__field">
                                            <dt>{text.credits}</dt>
                                            <dd data-testid="desktop-bot-credits-total">{creditReadout.unlimited ? text.creditsUnlimited : formatDesktopCredit(creditReadout.total)}</dd>
                                        </div>
                                        <div className="desktop-bot-panel__field">
                                            <dt>{text.creditsLeft}</dt>
                                            <dd data-testid="desktop-bot-credits-left">{creditReadout.unlimited ? text.creditsUnlimited : formatDesktopCredit(creditReadout.remaining)}</dd>
                                        </div>
                                    </>
                                ) : null}
                                <div className="desktop-bot-panel__field desktop-bot-panel__field--stack">
                                    <dt>{text.description}</dt>
                                    <dd>{botDescriptionOf(selected, text)}</dd>
                                </div>
                                <div className="desktop-bot-panel__field desktop-bot-panel__field--stack">
                                    <dt>{text.persona}</dt>
                                    <dd data-testid="desktop-bot-persona">{personaByBot[selected.id] || text.personaEmpty}</dd>
                                </div>
                            </dl>
                            {desktopModeOf(selected.desktopMode) !== 'none' ? (
                                <label className="desktop-bot-panel__mode" data-testid="desktop-bot-isolated-toggle">
                                    <input
                                        type="checkbox"
                                        checked={desktopModeOf(selected.desktopMode) === 'isolated'}
                                        disabled={modeSaving}
                                        onChange={event => { void saveDesktopMode(selected.id, event.target.checked ? 'isolated' : 'shared'); }}
                                    />
                                    <span>
                                        <strong>{text.isolatedDesktop}</strong>
                                        <small>{text.isolatedDesktopHint}</small>
                                    </span>
                                </label>
                            ) : null}
                            {modeError ? <p className="desktop-screen-switch__error" data-testid="desktop-bot-mode-error" role="status">{modeError}</p> : null}
                            <button
                                type="button"
                                className="desktop-bot-panel__action"
                                data-testid="desktop-bot-set-primary"
                                disabled={selected.primary === true}
                                onClick={() => { void makePrimary(selected.id); }}
                            >{selected.primary ? text.primaryNow : text.makePrimary}</button>
                            <p className="desktop-bot-panel__note"><SharedDesktopIcon /><span>{text.shared(deviceTabLabel)}</span></p>
                        </div>
                    ) : panelSection === 'tasks' ? (
                        <div className="desktop-bot-panel__schedules" id="desktop-bot-tasks" data-testid="desktop-bot-tasks" role="tabpanel" aria-labelledby="desktop-bot-tab-tasks">
                            {taskNotice ? (
                                <p
                                    className={'desktop-bot-task__notice' + (taskNotice.error ? ' is-error' : '')}
                                    data-testid="desktop-bot-task-notice"
                                    role="status"
                                >
                                    {taskNotice.text}
                                </p>
                            ) : null}
                            {(activeRunsByBot[selected.id] || []).length === 0 ? (
                                taskNotice ? null : <p className="desktop-bot-panel__empty" data-testid="desktop-bot-task-empty">{text.tasksEmpty}</p>
                            ) : (
                                <ul className="desktop-bot-schedule-list">
                                    {(activeRunsByBot[selected.id] || []).map(row => {
                                        const key = activeRowKey(selected.id, row);
                                        const stopKey = row.run_id || row.commitment_id || (row.client_message_id ? `queue:${row.client_message_id}` : 'queued');
                                        const queued = row.status === 'queued';
                                        const fallbackState = queued ? text.taskQueued : row.stale ? text.taskStale : row.waiting_for_user ? text.taskWaiting : text.taskRunning;
                                        const state = commitmentTaskState(row, fallbackState, lang);
                                        const started = taskStartedStamp(row.started_at);
                                        const nextWake = taskStartedStamp(row.commitment_next_wake_at || '');
                                        const title = taskExcerpt(row.task) || text.taskUntitled;
                                        const rawStep = taskStepText(row);
                                        const rawQuestion = String(row.commitment_open_question || '').trim();
                                        const pendingAsk = row.commitment_pending_ask;
                                        const defaultAnswer = taskDefaultAnswerOf(row);
                                        const rawPendingQuestion = String(pendingAsk?.question || '').trim();
                                        const fullQuestion = rawQuestion || rawPendingQuestion;
                                        // Suppress step when it merely echoes the open question so the
                                        // task row never prints the exact same question twice.
                                        const stepDuplicatesQuestion = !!rawStep && (
                                            (!!rawQuestion && taskAskKey(rawStep) === taskAskKey(rawQuestion)) ||
                                            (!!rawPendingQuestion && taskAskKey(rawStep) === taskAskKey(rawPendingQuestion))
                                        );
                                        const step = stepDuplicatesQuestion ? '' : taskExcerpt(rawStep, 120);
                                        const blocker = taskExcerpt(row.commitment_blocker || '', 160);
                                        const priority = row.commitment_priority || 0;
                                        const waitReason = row.commitment_wait_reason || '';
                                        const userPaused = row.paused === true || waitReason === 'user_pause';
                                        const unverifiedConfirm = (waitReason === 'user_input' || waitReason === 'manual_review') && isUnverifiedTaskRow(row);
                                        const needsReplyBadge = (waitReason === 'user_input' || waitReason === 'manual_review') && !defaultAnswer && !unverifiedConfirm;
                                        const recheckWait = waitReason === 'recheck' && row.commitment_status === 'waiting';
                                        const waitsOnPerson = waitReason === 'user_input' || waitReason === 'manual_review';
                                        const commitmentId = (row.commitment_id || '').trim();
                                        const commitmentLiveWait = row.commitment_status !== 'in_progress' && row.commitment_status !== 'completed' && row.commitment_status !== 'closed';
                                        const needsAnswer = !!commitmentId && waitsOnPerson && commitmentLiveWait;
                                        const showConfirmBlock = needsAnswer && (!!pendingAsk || unverifiedConfirm);
                                        const inlineOpen = !!commitmentId && !!taskFreeReplyOpen[commitmentId];
                                        const askKey = commitmentId ? taskAskFingerprint(commitmentId, fullQuestion, pendingAsk?.options) : '';
                                        const multiPicks = askKey ? (taskMultiPicks[askKey] || []) : [];
                                        const draft = commitmentId ? (taskReplyDrafts[commitmentId] || '') : '';
                                        // A duty that waits for a machine can be held like any other waiting duty:
                                        // the person may know the machine is off for a while and want to stop the
                                        // checks without ending the work.
                                        const controlPausable = row.commitment_status === 'open' || (row.commitment_status === 'waiting' && (waitReason === 'external_job' || waitReason === 'timer' || waitReason === 'user_input' || waitReason === 'manual_review' || waitReason === 'recheck'));
                                        const canPause = !!commitmentId && !row.stale && !userPaused && ((!!row.run_id && (row.status === 'running' || row.status === 'in_progress' || row.status === 'verifying' || row.commitment_status === 'in_progress' || row.commitment_status === 'verifying')) || controlPausable);
                                        // A self-checking wait can also be pushed forward now: the
                                        // person may know the desktop is free without waiting for the
                                        // next check tick.
                                        const canResume = !!commitmentId && (userPaused || recheckWait);
                                        const rowFlags = { queued, userPaused, needsAnswer };
                                        const tone = commitmentTaskTone(row, rowFlags);
                                        const glyph = commitmentTaskGlyph(row, rowFlags);
                                        const stopLabel = queued || row.stale ? text.taskCancel : text.taskStop;
                                        const metaBits = [
                                            priority !== 0 ? text.taskPriorityShown(priority) : '',
                                            started ? `${text.taskStarted} ${started}` : '',
                                            nextWake ? `${text.taskNextWake} ${nextWake}` : '',
                                        ].filter(Boolean);
                                        return (
                                            <li key={key} className="desktop-bot-schedule desktop-bot-task" data-testid="desktop-bot-task-row">
                                                <span className={`desktop-bot-task__tile ${tone}`} aria-hidden="true">{glyph}</span>
                                                <div className="desktop-bot-schedule__body">
                                                    <div className="desktop-bot-task__head">
                                                        <div className="desktop-bot-schedule__name" title={row.task || row.run_id}>{title}</div>
                                                        <div className="desktop-bot-task__controls">
                                                            {needsAnswer && !showConfirmBlock ? (
                                                                <button
                                                                    type="button"
                                                                    className="desktop-bot-task__answer"
                                                                    disabled={!!taskBusy[key]}
                                                                    data-testid={`desktop-bot-task-answer-${commitmentId}`}
                                                                    onClick={() => {
                                                                        setTaskFreeReplyOpen(prev => ({ ...prev, [commitmentId]: !prev[commitmentId] }));
                                                                    }}
                                                                >
                                                                    {text.taskAnswer}
                                                                </button>
                                                            ) : null}
                                                            {canPause ? (
                                                                <TaskIconButton testId={`desktop-bot-task-pause-${commitmentId}`} label={text.taskPause} disabled={!!taskBusy[key]} onClick={() => { void pauseActiveRun(selected.id, row); }}>
                                                                    <TaskPauseIcon />
                                                                </TaskIconButton>
                                                            ) : null}
                                                            {canResume ? (
                                                                <TaskIconButton testId={`desktop-bot-task-resume-${commitmentId}`} label={recheckWait && !userPaused ? text.taskContinueNow : text.taskResume} disabled={!!taskBusy[key]} onClick={() => { void resumeActiveRun(selected.id, row); }}>
                                                                    <TaskPlayIcon />
                                                                </TaskIconButton>
                                                            ) : null}
                                                            {commitmentId ? (
                                                                <TaskIconButton testId={`desktop-bot-task-priority-${commitmentId}`} label={text.taskPriority} disabled={!!taskBusy[key]} onClick={() => { void reprioritizeCommitment(selected.id, row); }}>
                                                                    <TaskPriorityIcon />
                                                                </TaskIconButton>
                                                            ) : null}
                                                            <TaskIconButton testId={`desktop-bot-task-stop-${stopKey}`} label={stopLabel} danger disabled={!!taskBusy[key]} onClick={() => { void stopActiveRun(selected.id, row); }}>
                                                                <TaskStopIcon />
                                                            </TaskIconButton>
                                                        </div>
                                                    </div>
                                                    <div className="desktop-bot-schedule__when">
                                                        <span className={`desktop-bot-task__state ${tone}`}><i aria-hidden="true" />{state}</span>
                                                        {needsReplyBadge ? <span className="desktop-bot-task__badge is-required" data-testid={`desktop-bot-task-required-${row.commitment_id}`}>{text.taskNeedReplyBadge}</span> : null}
                                                        {unverifiedConfirm ? <span className="desktop-bot-task__badge is-unverified" data-testid={`desktop-bot-task-unverified-${row.commitment_id}`}>{text.taskConfirmDoneBadge}</span> : null}
                                                        {metaBits.length > 0 ? <span className="desktop-bot-task__meta">{metaBits.join(' · ')}</span> : null}
                                                        {row.run_id ? <span className="desktop-bot-task__run" title={row.run_id}>{shortRunId(row.run_id)}</span> : null}
                                                    </div>
                                                    {step ? <p className="desktop-bot-schedule__action">{step}</p> : null}
                                                    {!showConfirmBlock && rawQuestion ? (
                                                        <p className="desktop-bot-schedule__action" data-testid="desktop-bot-task-question">{rawQuestion}</p>
                                                    ) : null}
                                                    {needsAnswer && !rawQuestion && !rawPendingQuestion ? (
                                                        <p className="desktop-bot-schedule__action desktop-bot-task__answer-hint" data-testid="desktop-bot-task-answer-hint">{text.taskAnswerHint}</p>
                                                    ) : null}
                                                    {showConfirmBlock ? (
                                                        <DesktopBotTaskConfirm
                                                            commitmentId={commitmentId}
                                                            question={fullQuestion}
                                                            pendingAsk={pendingAsk}
                                                            lang={lang}
                                                            busy={!!taskBusy[key]}
                                                            draft={draft}
                                                            freeOpen={inlineOpen}
                                                            multiPicks={multiPicks}
                                                            defaultAnswer={defaultAnswer}
                                                            defaultBadgeLabel={text.taskDefaultBadge}
                                                            defaultNote={defaultAnswer ? (
                                                                <TaskDefaultNote
                                                                    testId={`desktop-bot-task-default-${commitmentId}`}
                                                                    applyAt={pendingAsk?.default_apply_at || ''}
                                                                    answer={defaultAnswer}
                                                                    lang={lang}
                                                                    label={text.taskDefaultAuto}
                                                                    pendingLabel={text.taskDefaultWillContinue}
                                                                />
                                                            ) : null}
                                                            onDraftChange={value => setTaskReplyDrafts(prev => ({ ...prev, [commitmentId]: value }))}
                                                            onToggleFree={open => setTaskFreeReplyOpen(prev => ({ ...prev, [commitmentId]: open }))}
                                                            onToggleMulti={option => {
                                                                setTaskMultiPicks(prev => {
                                                                    const current = prev[askKey] || [];
                                                                    const next = current.includes(option) ? current.filter(item => item !== option) : [...current, option];
                                                                    return { ...prev, [askKey]: next };
                                                                });
                                                            }}
                                                            onSubmit={answer => { void answerCommitment(selected.id, row, answer); }}
                                                            onConfirmComplete={unverifiedConfirm ? () => { void completeCommitment(selected.id, row); } : undefined}
                                                            onFocusChat={() => {
                                                                const input = document.querySelector<HTMLTextAreaElement>('textarea[data-testid="desktop-bot-command"], .desktop-bot-chat__form textarea');
                                                                if (input) {
                                                                    input.focus();
                                                                    input.scrollIntoView?.({ block: 'nearest' });
                                                                }
                                                            }}
                                                        />
                                                    ) : needsAnswer && inlineOpen ? (
                                                        <div className="desktop-bot-task__reply-box desktop-bot-task__reply-box--standalone" data-testid={`desktop-bot-task-inline-${commitmentId}`}>
                                                            <textarea
                                                                className="desktop-bot-task__reply-input"
                                                                data-testid={`desktop-bot-task-input-${commitmentId}`}
                                                                rows={2}
                                                                autoFocus
                                                                value={draft}
                                                                disabled={!!taskBusy[key]}
                                                                placeholder={localizeText(lang, 'Type your reply… (Enter to send, Shift+Enter for newline)', '输入回复内容…（Enter 发送，Shift+Enter 换行）', '輸入回覆內容…（Enter 發送，Shift+Enter 換行）')}
                                                                onChange={event => setTaskReplyDrafts(prev => ({ ...prev, [commitmentId]: event.target.value }))}
                                                                onKeyDown={event => {
                                                                    if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                                                                        event.preventDefault();
                                                                        if (draft.trim() && !taskBusy[key]) void answerCommitment(selected.id, row, draft);
                                                                    } else if (event.key === 'Escape') {
                                                                        event.preventDefault();
                                                                        setTaskFreeReplyOpen(prev => ({ ...prev, [commitmentId]: false }));
                                                                    }
                                                                }}
                                                            />
                                                            <div className="desktop-bot-task__reply-actions">
                                                                <button
                                                                    type="button"
                                                                    className="desktop-bot-task__reply-cancel"
                                                                    disabled={!!taskBusy[key]}
                                                                    onClick={() => setTaskFreeReplyOpen(prev => ({ ...prev, [commitmentId]: false }))}
                                                                >
                                                                    {text.cancel}
                                                                </button>
                                                                <button
                                                                    type="button"
                                                                    className="desktop-bot-task__reply-submit"
                                                                    data-testid={`desktop-bot-task-submit-${commitmentId}`}
                                                                    disabled={!!taskBusy[key] || !draft.trim()}
                                                                    onClick={() => { void answerCommitment(selected.id, row, draft); }}
                                                                >
                                                                    <span>{taskBusy[key] ? localizeText(lang, 'Sending…', '发送中…', '發送中…') : text.send}</span>
                                                                </button>
                                                            </div>
                                                        </div>
                                                    ) : null}
                                                    {blocker ? <p className="desktop-bot-schedule__action" data-testid="desktop-bot-task-blocker">{blocker}</p> : null}
                                                    {row.stale ? <p className="desktop-bot-schedule__action">{text.taskStaleHint}</p> : null}
                                                </div>
                                            </li>
                                        );
                                    })}
                                </ul>
                            )}
                            {(() => {
                                const sshLoaded = Object.prototype.hasOwnProperty.call(sshStateByBot, selected.id);
                                const sshState = sshStateByBot[selected.id] || { sessions: [], background_tasks: [] };
                                const sessions = Array.isArray(sshState.sessions) ? sshState.sessions : [];
                                const sshTasks = Array.isArray(sshState.background_tasks) ? sshState.background_tasks : [];
                                const sshIsEmpty = sessions.length === 0 && sshTasks.length === 0;
                                return (
                                    <section className="desktop-bot-ssh-panel" data-testid="desktop-bot-ssh-panel" aria-label={text.sshTitle}>
                                        <div className="desktop-bot-ssh-panel__head">
                                            <span className="desktop-bot-ssh-panel__glyph" aria-hidden="true"><SSHTerminalIcon /></span>
                                            <h3 className="desktop-bot-ssh-panel__title">{text.sshTitle}</h3>
                                            {!sshIsEmpty ? <span className="desktop-bot-ssh-panel__count" aria-hidden="true">{sessions.length + sshTasks.length}</span> : null}
                                        </div>
                                        <p className="desktop-bot-ssh-panel__hint">{text.sshSharedHint}</p>
                                        {sshNotice ? <p className={'desktop-bot-ssh-panel__notice' + (sshNotice.error ? ' is-error' : '')} data-testid="desktop-bot-ssh-notice" role="status">{sshNotice.text}</p> : null}
                                        {sshIsEmpty ? (
                                            sshNotice || !sshLoaded ? null : (
                                                <div className="desktop-bot-ssh-panel__vacant" data-testid="desktop-bot-ssh-empty">
                                                    <SSHTerminalIcon />
                                                    <p>{text.sshEmpty}</p>
                                                </div>
                                            )
                                        ) : (
                                            <>
                                                {sessions.length > 0 ? (
                                                    <>
                                                        <h4 className="desktop-bot-ssh-panel__heading">{text.sshSessions}<span className="desktop-bot-ssh-panel__count">{sessions.length}</span></h4>
                                                        <ul className="desktop-bot-ssh-rows">
                                                            {sessions.map(row => {
                                                                const key = `ssh-session:${row.session_id}`;
                                                                const host = row.host_label || row.host_id || row.session_id;
                                                                const started = taskStartedStamp(row.created_at || '');
                                                                return (
                                                                    <li key={row.session_id} className="desktop-bot-ssh-row" data-testid="desktop-bot-ssh-session-row">
                                                                        <span className="desktop-bot-ssh-row__glyph" aria-hidden="true"><SSHServerIcon /></span>
                                                                        <div className="desktop-bot-ssh-row__body">
                                                                            <div className="desktop-bot-ssh-row__top">
                                                                                <span className="desktop-bot-ssh-row__name" title={host}>{host}</span>
                                                                                {row.status ? <span className={`desktop-bot-ssh-status ${sshStatusTone(row.status)}`} title={row.status}><i />{sshStatusLabel(row.status, lang)}</span> : null}
                                                                            </div>
                                                                            <div className="desktop-bot-ssh-row__meta">
                                                                                {started ? <span>{text.taskStarted} {started}</span> : null}
                                                                                <span className="desktop-bot-ssh-row__id" title={row.session_id}>{shortRunId(row.session_id)}</span>
                                                                            </div>
                                                                            {row.last_output ? <div className="desktop-bot-ssh-panel__output" data-testid={`desktop-bot-ssh-output-${row.session_id}`} title={row.last_output}>{taskExcerpt(row.last_output, 160)}</div> : null}
                                                                        </div>
                                                                        <div className="desktop-bot-ssh-row__actions">
                                                                            <button type="button" className="desktop-bot-ssh-row__btn" disabled={!!taskBusy[key]} data-testid={`desktop-bot-ssh-close-${row.session_id}`} onClick={() => { void closeSSHSession(selected.id, row); }}>{text.sshDisconnect}</button>
                                                                        </div>
                                                                    </li>
                                                                );
                                                            })}
                                                        </ul>
                                                    </>
                                                ) : null}
                                                {sshTasks.length > 0 ? (
                                                    <>
                                                        <h4 className="desktop-bot-ssh-panel__heading">{text.sshTasks}<span className="desktop-bot-ssh-panel__count">{sshTasks.length}</span></h4>
                                                        <ul className="desktop-bot-ssh-rows">
                                                            {sshTasks.map(row => {
                                                                const key = `ssh-task:${row.task_id}`;
                                                                const started = taskStartedStamp(row.started_at || '');
                                                                const active = row.status === 'pending' || row.status === 'running' || row.status === 'unknown';
                                                                return (
                                                                    <li key={row.task_id} className={'desktop-bot-ssh-row' + (active ? '' : ' desktop-bot-ssh-row--plain')} data-testid="desktop-bot-ssh-task-row">
                                                                        <span className="desktop-bot-ssh-row__glyph" aria-hidden="true"><SSHTerminalIcon /></span>
                                                                        <div className="desktop-bot-ssh-row__body">
                                                                            <div className="desktop-bot-ssh-row__top">
                                                                                <span className="desktop-bot-ssh-row__name desktop-bot-ssh-row__cmd" title={row.command}>{taskExcerpt(row.command, 120) || row.task_id}</span>
                                                                                {row.status ? <span className={`desktop-bot-ssh-status ${sshStatusTone(row.status)}`} title={row.status}><i />{sshStatusLabel(row.status, lang)}</span> : null}
                                                                            </div>
                                                                            <div className="desktop-bot-ssh-row__meta">
                                                                                {row.pid ? <span>PID {row.pid}</span> : null}
                                                                                {started ? <span>{text.taskStarted} {started}</span> : null}
                                                                            </div>
                                                                        </div>
                                                                        {active ? (
                                                                            <div className="desktop-bot-ssh-row__actions">
                                                                                <button type="button" className="desktop-bot-ssh-row__btn" disabled={!!taskBusy[key]} data-testid={`desktop-bot-ssh-kill-${row.task_id}`} onClick={() => { void killSSHTask(selected.id, row); }}>{text.sshKill}</button>
                                                                            </div>
                                                                        ) : null}
                                                                    </li>
                                                                );
                                                            })}
                                                        </ul>
                                                    </>
                                                ) : null}
                                            </>
                                        )}
                                    </section>
                                );
                            })()}
                        </div>
                    ) : panelSection === 'schedules' ? (
                        <div className="desktop-bot-panel__schedules" id="desktop-bot-schedules" data-testid="desktop-bot-schedules" role="tabpanel" aria-labelledby="desktop-bot-tab-schedules">
                            {scheduleNotice ? <p className="desktop-bot-panel__empty" data-testid="desktop-bot-schedule-notice">{scheduleNotice}</p> : null}
                            {(schedulesByBot[selected.id] || []).length === 0 && !scheduleNotice ? (
                                <p className="desktop-bot-panel__empty" data-testid="desktop-bot-schedule-empty">{text.scheduleEmpty}</p>
                            ) : (
                                <ul className="desktop-bot-schedule-list">
                                    {(schedulesByBot[selected.id] || []).map(task => {
                                        const when = scheduleWhen(task, lang);
                                        const next = scheduleNext(task.next_run_at || '', lang);
                                        const paused = task.status === 'paused';
                                        return (
                                            <li key={task.id} className="desktop-bot-schedule" data-testid="desktop-bot-schedule-row">
                                                <div className="desktop-bot-schedule__body">
                                                    <div className="desktop-bot-schedule__name">{task.name || task.action}</div>
                                                    <div className="desktop-bot-schedule__when">{when}{next ? ` · ${next}` : ''}{paused ? ` · ${text.schedulePaused}` : ''}</div>
                                                    {task.action && task.action !== task.name ? <p className="desktop-bot-schedule__action">{task.action}</p> : null}
                                                </div>
                                                <div className="desktop-bot-schedule__actions">
                                                    <button type="button" className="desktop-bot-schedule__action-btn" data-testid={`desktop-bot-schedule-pause-${task.id}`} disabled={!!scheduleBusy[task.id]} onClick={() => { void setSchedulePaused(selected.id, task, !paused); }}>{paused ? text.scheduleResume : text.schedulePause}</button>
                                                    <button type="button" className="desktop-bot-schedule__delete" data-testid={`desktop-bot-schedule-delete-${task.id}`} onClick={() => { void removeSchedule(selected.id, task); }}>{text.remove}</button>
                                                </div>
                                            </li>
                                        );
                                    })}
                                </ul>
                            )}
                        </div>
                    ) : panelSection === 'artifacts' ? (
                        <div className="desktop-bot-panel__artifacts" id="desktop-bot-artifacts" data-testid="desktop-bot-artifacts" role="tabpanel" aria-labelledby="desktop-bot-tab-artifacts">
                            <BotArtifactTable
                                rows={artifactShown}
                                nameLabel={text.artifactName}
                                sizeLabel={text.artifactSize}
                                timeLabel={text.artifactTime}
                                emptyLabel={text.artifactsEmpty}
                                notice={artifactNotice}
                                noticeError={artifactNoticeError}
                                onOpen={openArtifactRow}
                            />
                        </div>
                    ) : panelSection === 'relay' ? (
                        <DesktopBotRelayFiles
                            botId={selected.id}
                            lang={lang}
                            labels={{
                                name: text.artifactName,
                                direction: text.relayDirection,
                                size: text.artifactSize,
                                time: text.artifactTime,
                                empty: text.relayFilesEmpty,
                                hint: text.relayFilesHint,
                                missing: text.relayMissing,
                            }}
                        />
                    ) : panelSection === 'notes' ? (
                        <DesktopBotProjectNotes botId={selected.id} lang={lang} />
                    ) : (
                        <div className="desktop-bot-panel__computer" id="desktop-bot-computer" data-testid="desktop-bot-computer" role="tabpanel" aria-labelledby="desktop-bot-tab-computer">
                            {/* A phone or tablet only ever shows its own device frame; the pick chips would be dead controls. */}
                            {!selectedAndroid && <div className="desktop-screen-switch" role="group" aria-label={text.screenSwitch} data-testid="desktop-screen-switch">
                                <button
                                    type="button"
                                    aria-pressed={screenPickNow === 'mine'}
                                    data-testid="desktop-screen-mine"
                                    className={screenPickNow === 'mine' ? 'is-selected' : ''}
                                    onClick={() => chooseScreen('mine')}
                                >{text.myDesktop}</button>
                                <button
                                    type="button"
                                    aria-pressed={screenPickNow === 'ios-simulator'}
                                    data-testid="desktop-screen-ios-simulator"
                                    className={screenPickNow === 'ios-simulator' ? 'is-selected' : ''}
                                    onClick={() => chooseScreen('ios-simulator')}
                                >iOS Simulator</button>
                                {bots.filter(bot => desktopModeOf(bot.desktopMode) !== 'none').map(bot => {
                                    const shared = screensForMode[bot.id]?.mode !== 'isolated';
                                    return (
                                        <button
                                            type="button"
                                            key={bot.id}
                                            aria-pressed={screenPickNow === bot.id}
                                            data-testid={`desktop-screen-bot-${bot.id}`}
                                            className={screenPickNow === bot.id ? 'is-selected' : ''}
                                            onClick={() => chooseScreen(bot.id)}
                                        >
                                            {bot.title}
                                            {shared ? <em>{text.sharedScreen}</em> : null}
                                        </button>
                                    );
                                })}
                            </div>}
                            {handBackError ? <p className="desktop-screen-switch__error" data-testid="desktop-bot-handback-error" role="status">{handBackError}</p> : null}
                            {stageAsleep ? (
                                <div className="desktop-bot-sleep" data-testid="desktop-bot-sleep">
                                    <p className="desktop-bot-sleep__label" data-testid="desktop-bot-asleep-label">{text.asleepTitle[stageDeviceTab]}</p>
                                    <button type="button" className="desktop-bot-sleep__wake" data-testid="desktop-bot-wake" title={text.wakeDesktop} aria-label={text.desktopAsleep[stageDeviceTab]} onClick={() => void retryConnection(stageBotId)}>
                                        {SleepSceneFor(stageDeviceTab)}
                                        <span>{text.wakeDesktop}</span>
                                    </button>
                                    {wakeByBot[stageBotId]?.state === 'installing' ? (
                                        <p className="desktop-bot-sleep__status" data-testid="desktop-bot-waking" role="status">{text.windowsInstalling}</p>
                                    ) : wakeByBot[stageBotId]?.state === 'waking' ? (
                                        <p className="desktop-bot-sleep__status" data-testid="desktop-bot-waking" role="status">{text.wakingDesktop(stageDeviceLabel)}</p>
                                    ) : wakeByBot[stageBotId]?.state === 'failed' ? (
                                        <p className="desktop-bot-sleep__error" data-testid="desktop-bot-wake-failed" role="alert">{text.wakeFailed(stageDeviceLabel)}{wakeByBot[stageBotId]?.reason}</p>
                                    ) : null}
                                </div>
                            ) : screenPickNow === 'ios-simulator' && selected ? (
                                <>
                                {iosSimDevices.length > 1 ? (
                                    <label className="desktop-screen-switch__error" data-testid="desktop-ios-sim-picker">
                                        iOS Simulator
                                        <select
                                            value={iosSimUDID}
                                            onChange={event => {
                                                const next = event.target.value;
                                                iosSimUDIDRef.current = next;
                                                setIosSimUDID(next);
                                                setIosSimReason(next ? (iosSimGesture ? '' : 'Screenshot only; this simctl cannot inject gestures.') : 'choose a booted iOS Simulator');
                                            }}
                                        >
                                            <option value="">choose a booted iOS Simulator</option>
                                            {iosSimDevices.map(device => (
                                                <option key={device.udid} value={device.udid}>{device.name}{device.runtime ? ` (${device.runtime})` : ''}</option>
                                            ))}
                                        </select>
                                    </label>
                                ) : null}
                                <DesktopBotAndroidScreen
                                    botId={selected.id}
                                    reason={iosSimCanControl ? '' : iosSimReason}
                                    inputEnabled={iosSimCanControl}
                                    pollMs={IOS_SIM_FRAME_POLL_MS}
                                    staleMs={IOS_SIM_FRAME_SLOW_MS}
                                    loadFrame={iosSimUDID
                                        ? (id => DesktopBotIOSSimulatorFrameFor(id, iosSimUDID))
                                        : (async () => ({ desktop_state: 'not_ready' }))}
                                    sendInput={iosSimCanControl
                                        ? ((id, input) => DesktopBotIOSSimulatorInput(id, { ...input, udid: iosSimUDID }))
                                        : undefined}
                                    labels={{
                                        fetching: text.androidFetching,
                                        stale: text.androidStale,
                                        deviceFallback: 'iOS Simulator',
                                        viewOnly: text.viewOnly,
                                        takeControl: text.takeControl,
                                        controlling: text.androidControlling,
                                        back: text.androidBack,
                                        home: text.androidHome,
                                        expand: text.expandScreen,
                                        restore: text.restoreScreen,
                                        keyboard: text.androidKeyboard,
                                        keyboardError: text.androidKeyboardError,
                                    }}
                                />
                                </>
                            ) : selectedAndroid ? (
                                <DesktopBotAndroidScreen
                                    botId={selected.id}
                                    streamURL={androidStreamSource}
                                    labels={{
                                        fetching: text.androidFetching,
                                        stale: text.androidStale,
                                        deviceFallback: text.screenOf(selected.title),
                                        viewOnly: text.viewOnly,
                                        takeControl: text.takeControl,
                                        controlling: text.androidControlling,
                                        back: text.androidBack,
                                        home: text.androidHome,
                                        expand: text.expandScreen,
                                        restore: text.restoreScreen,
                                        keyboard: text.androidKeyboard,
                                        keyboardError: text.androidKeyboardError,
                                    }}
                                />
                            ) : !ownPictureDown && shownDesktopUrl ? (
                                <div ref={stageRef} className={'desktop-bot-stage' + (stageInteractive ? ' is-user' : ' is-bot') + (stageFullscreen ? ' is-fullscreen' : '')} data-testid="desktop-bot-stage">
                                    <div className="desktop-bot-stage__bar">
                                        <p title={stageStatusText}>{stageStatusText}</p>
                                        {controlBlocked ? <p className="desktop-bot-stage__held" data-testid="desktop-bot-control-held" role="status">{text.controlHeldElsewhere}</p> : null}
                                        {vncFallbackURL !== null ? (
                                            <p className="desktop-bot-stage__held" data-testid="desktop-bot-compat-mode" role="status">{text.compatMode}</p>
                                        ) : null}
                                        {takeover || showHandBack ? (
                                            <div className="desktop-bot-stage__bar-actions">
                                                {showHandBack ? (
                                                    <button type="button" data-testid="desktop-bot-handback" disabled={handingBack === handBackTarget} onClick={() => { void handBackToBot(handBackTarget); }}>
                                                        {handingBack === handBackTarget ? text.handBackBusy : text.handBack}
                                                    </button>
                                                ) : null}
                                                {takeover ? (
                                                    <button type="button" data-testid="desktop-bot-exit-takeover" onClick={() => releaseTakeover(selected.id)}>{text.exitTakeover}</button>
                                                ) : null}
                                            </div>
                                        ) : null}
                                    </div>
                                    <div className="desktop-bot-stage__frame">
                                        {stagePoppedOut ? (
                                            <div className="desktop-bot-stage__loading" data-testid="desktop-bot-stage-popped">
                                                {localizeText(lang, 'Desktop is open in the native window.', '桌面已在独立窗口打开。', '桌面已在獨立視窗開啟。')}
                                            </div>
                                        ) : null}
                                        {streamHidden || stagePoppedOut ? null : stageViewer === 'h264' ? (
                                        <DesktopBotH264Player
                                            key={frameMode}
                                            url={desktopFrameSource}
                                            streamWidth={stageStreamWidth}
                                            onDisconnect={() => {
                                                const botId = frameBotRef.current;
                                                if (botId) watchKickRef.current[botId]?.();
                                            }}
                                            onStopped={() => {
                                                // The gate already knows the
                                                // display is down; swap to the
                                                // asleep view now instead of
                                                // waiting for the next poll.
                                                const botId = frameBotRef.current;
                                                if (!botId) return;
                                                setAsleepByBot(prev => prev[botId] ? prev : { ...prev, [botId]: true });
                                                watchKickRef.current[botId]?.();
                                            }}
                                            onUnsupported={() => { setVncFallbackURL(shownDesktopUrl); setDesktopViewer('vnc'); }}
                                            onStreamFailed={() => {
                                                // The noVNC page rides the same handoff token. A desktop that is
                                                // not answering (asleep, or its watch failed) answers 502
                                                // there as well: switching would trade a clear
                                                // "unavailable" for a blank frame. Keep H.264 and let it
                                                // retry — the channel may come back.
                                                const botId = frameBotRef.current;
                                                if (botId && (asleepByBot[botId] || retryByBot[botId])) return;
                                                setVncFallbackURL(shownDesktopUrl);
                                                setDesktopViewer('vnc');
                                            }}
                                        />
                                        ) : (
                                        <iframe
                                            key={frameMode + ':' + stageViewer}
                                            ref={handoffRef}
                                            className="desktop-bot-chat__handoff"
                                            data-testid="desktop-bot-handoff"
                                            data-input={frameMode}
                                            title="desktop"
                                            data-viewer={stageViewer}
                                            allow="clipboard-read; clipboard-write"
                                            src={desktopFrameSource}
                                            tabIndex={screenExpanded && !stageInteractive ? -1 : undefined}
                                            onFocus={screenExpanded && !stageInteractive ? () => { restoreBtnRef.current?.focus({ preventScroll: true }); } : undefined}
                                        />
                                        )}
                                        {stageInteractive ? null : (
                                            <div className="desktop-bot-stage__shield" data-testid="desktop-bot-screen-shield" aria-hidden="true" />
                                        )}
                                        {takeover || stagePoppedOut ? null : screenExpanded ? (
                                            <button type="button" ref={restoreBtnRef} className="desktop-bot-stage__fit is-restore" data-testid="desktop-bot-screen-restore" aria-keyshortcuts="Escape" onClick={() => restoreScreen(selected.id)}>
                                                <ScreenRestoreIcon />
                                                {text.restoreScreen}
                                            </button>
                                        ) : (
                                            <button type="button" ref={expandBtnRef} className="desktop-bot-stage__fit" data-testid="desktop-bot-screen-expand" aria-label={text.expandScreen} title={text.expandScreen} onClick={() => expandScreen(selected.id)}>
                                                <ScreenExpandIcon />
                                            </button>
                                        )}
                                    </div>
                                    <div className="desktop-bot-stage__dock">
                                        <div className="desktop-bot-stage__mode" role="group" aria-label={text.screenMode}>
                                            <button
                                                type="button"
                                                className="desktop-bot-stage__mode-btn"
                                                data-testid="desktop-bot-watch-only"
                                                aria-pressed={!stageInteractive}
                                                disabled={stageInteractive && !takeover}
                                                title={stageInteractive && !takeover ? text.watchLockedHint : text.watching}
                                                onClick={() => { if (takeover) releaseTakeover(selected.id); }}
                                            >
                                                <ScreenWatchIcon />
                                                {text.viewOnly}
                                            </button>
                                            <button
                                                type="button"
                                                className="desktop-bot-stage__mode-btn"
                                                data-testid="desktop-bot-take-control"
                                                aria-pressed={stageInteractive}
                                                disabled={stageInteractive || otherIsolated}
                                                title={agentOperating ? text.takeoverBusyHint : text.takeoverHint}
                                                onClick={() => enterTakeover(selected.id)}
                                            >
                                                <ScreenControlIcon />
                                                {text.takeControl}
                                            </button>
                                        </div>
                                        {desktopStreamPageURL(shownDesktopUrl) ? (
                                        <button
                                            type="button"
                                            className="desktop-bot-stage__mode-btn desktop-bot-stage__viewer"
                                            data-testid="desktop-bot-viewer-switch"
                                            title={text.viewerHint}
                                            onClick={switchDesktopViewer}
                                        >
                                            <span className={'desktop-bot-stage__viewer-opt' + (stageViewer === 'h264' ? ' is-on' : '')}>{text.viewerH264}</span>
                                            <span className="desktop-bot-stage__viewer-sep" aria-hidden="true">/</span>
                                            <span className={'desktop-bot-stage__viewer-opt' + (stageViewer === 'vnc' ? ' is-on' : '')}>{text.viewerVnc}</span>
                                        </button>
                                        ) : null}
                                        {stagePopOutSupported && !screenExpanded ? (
                                            <button
                                                type="button"
                                                className="desktop-bot-stage__mode-btn desktop-bot-stage__viewer"
                                                data-testid="desktop-bot-stage-popout"
                                                aria-pressed={stagePoppedOut}
                                                title={stagePoppedOut ? '回到主窗口面板' : '弹出独立桌面窗口'}
                                                onClick={() => { void toggleStagePopOut(); }}
                                            >
                                                {stagePoppedOut ? '回到主窗口' : '独立窗口'}
                                            </button>
                                        ) : null}
                                    </div>
                                </div>
                            ) : ownerDesktopMissing && !ownPictureDown ? (
                                <div className="desktop-bot-screen" data-testid="desktop-bot-screen">
                                    <p>{text.noSharedDesktop}</p>
                                </div>
                            ) : retryForSelected ? (
                                <div className="desktop-bot-screen" data-testid="desktop-bot-screen">
                                    <p>{text.desktopDown}</p>
                                    <button type="button" data-testid="desktop-bot-wake" onClick={() => void retryConnection(selected.id)}>{text.wakeDesktop}</button>
                                    {wakeByBot[selected.id]?.state === 'installing' ? (
                                        <p className="desktop-bot-sleep__status" data-testid="desktop-bot-waking" role="status">{text.windowsInstalling}</p>
                                    ) : wakeByBot[selected.id]?.state === 'waking' ? (
                                        <p className="desktop-bot-sleep__status" data-testid="desktop-bot-waking" role="status">{text.wakingDesktop(deviceTabLabel)}</p>
                                    ) : wakeByBot[selected.id]?.state === 'failed' ? (
                                        <p className="desktop-bot-sleep__error" data-testid="desktop-bot-wake-failed" role="alert">{text.wakeFailed(deviceTabLabel)}{wakeByBot[selected.id]?.reason}</p>
                                    ) : null}
                                </div>
                            ) : (
                                <div className="desktop-bot-screen" data-testid="desktop-bot-screen">
                                    <div className="desktop-bot-stage__loading" data-testid="desktop-bot-stage-loading">
                                        <span className="desktop-bot-stage__loading-dot" aria-hidden="true" />
                                        {text.connectingDesktop}
                                    </div>
                                </div>
                            )}
                            {stageAsleep ? null : (
                                <p className={'desktop-bot-screen__caption' + (deviceScreenCaption ? ' desktop-bot-screen__caption--device' : '')}>
                                    {deviceScreenCaption ? <ScreenCaptionIcon /> : null}
                                    {text.screenOf(selected.title)}
                                </p>
                            )}
                            <DemoSkillPanel
                                botId={selected.id}
                                labels={{
                                    demoSkill: text.demoSkill,
                                    start: text.demoStart,
                                    stop: text.demoStop,
                                    narrate: text.demoNarrate,
                                    pushToTalk: text.demoPushToTalk,
                                    distill: text.demoDistill,
                                    edit: text.demoEdit,
                                    redistill: text.demoRedistill,
                                    titlePlaceholder: text.demoTitlePlaceholder,
                                    narratePlaceholder: text.demoNarratePlaceholder,
                                    notesPlaceholder: text.demoNotesPlaceholder,
                                    busy: text.demoBusy,
                                }}
                            />
                            <div className="desktop-bot-chat__ops" data-testid="desktop-bot-ops" aria-label={text.ops}>
                                {botDriving ? (
                                    <>
                                        <span className="desktop-bot-chat__ops-note" role="status">{text.botDrivingNote}</span>
                                        <button
                                            type="button"
                                            data-testid="desktop-bot-takeover"
                                            className="desktop-bot-chat__takeover"
                                            disabled={otherIsolated}
                                            title={text.takeoverBusyHint}
                                            onClick={() => enterTakeover(selected.id)}
                                        >{text.takeover}</button>
                                        <button
                                            type="button"
                                            data-testid="desktop-bot-panel-stop"
                                            className="desktop-bot-chat__stop"
                                            onClick={() => answerDesktopControl(selected.id, '', 'stop', 'quiet', 'panel-stop')}
                                        >{text.stopBot}</button>
                                    </>
                                ) : selectedNoComputer ? null : <button
                                    type="button"
                                    data-testid="desktop-bot-takeover"
                                    className={'desktop-bot-chat__takeover' + (takeover ? ' is-active' : '')}
                                    disabled={otherIsolated}
                                    title={agentOperating ? text.takeoverBusyHint : text.takeoverHint}
                                    onClick={toggleTakeover}
                                >
                                    {takeover ? text.exitTakeover : text.takeover}
                                </button>}
                            </div>
                        </div>
                    )}
                </aside>
            ) : null}
            <BotFilePreview lang={lang} botId={selectedId} />
            {visibleShot ? <BotShotPreview src={visibleShot} alt={text.screenshot} closeLabel={text.closePreview} zoomInLabel={text.zoomIn} zoomOutLabel={text.zoomOut} onClose={closeShot} /> : null}
            {createOpen ? (
                <BotEditDialog
                    key="create"
                    testId="bot-create-dialog"
                    initialTitle={nextBotTitle(bots)}
                    initialDescription=""
                    initialAppearance={nextAppearance(bots.map(lookOf))}
                    isNameTaken={name => botNameTaken(name, bots)}
                    labels={{
                        title: text.createTitle,
                        name: text.name,
                        description: text.description,
                        color: text.color,
                        shape: text.shape,
                        nameTaken: text.nameTaken,
                        look: text.look,
                        computerTitle: text.computerTitle,
                        save: text.create,
                        cancel: text.cancel,
                        close: text.close,
                    }}
                    notice={createNotice}
                    saving={createSaving}
                    computer={(() => {
                        const cloudMissing = createQuota?.cloud === false;
                        // No assigned cloud computer and no own LAN node means a
                        // computer cannot be offered at all: the checkbox locks
                        // off and only a no-computer bot can be created.
                        const noComputerAnywhere = cloudMissing && createServers.length === 0;
                        const quotaLocked = createQuota != null && createQuota.limit != null && createQuota.used >= createQuota.limit;
                        return {
                            label: text.needsComputer,
                            quota: createQuota == null ? '' : (createQuota.limit == null ? text.quotaOpen(createQuota.used) : text.quotaUsed(createQuota.used, createQuota.limit)),
                            locked: noComputerAnywhere || quotaLocked,
                            unavailable: noComputerAnywhere,
                            unavailableText: text.computerUnavailable,
                            servers: createServers,
                            server: createServer,
                            cloudAvailable: !cloudMissing,
                            cloudHint: text.cloudUnavailableHint,
                            cloudLabel: text.cloudComputer,
                            serverMissing: text.serverMissing,
                            runHereTag: text.computerRunHereTag,
                            noDesktopTag: text.computerNoDesktopTag,
                            noDesktopHint: text.computerNoDesktopHint,
                            runCloudTag: text.computerRunCloudTag,
                            computerHint: text.computerChoiceHint,
                            containerTypes: [
                                { id: 'windows', label: text.windowsContainer },
                                { id: 'android_tablet', label: text.androidTablet },
                                { id: 'android_phone', label: text.androidPhone },
                            ],
                            containerTag: text.computerContainerTag,
                            computers: createComputers,
                            computerLegend: text.serverLegend,
                        };
                    })()}
                    onClose={() => setCreateOpen(false)}
                    onSubmit={(title, description, look, needsComputer, server, desktopType, computerNodeID) => { void submitCreate(title, description, look, needsComputer !== false, server, desktopType, computerNodeID); }}
                />
            ) : null}
            {roomsOpen && collab.features.rooms ? <BotRoomsDialog bots={bots} lang={lang} onClose={() => setRoomsOpen(false)} /> : null}
            {styleBot ? <BotStyleDialog key={styleBot.id} botId={styleBot.id} botTitle={styleBot.title} lang={lang} onClose={() => setStyleBot(null)} /> : null}
            {editBot ? (
                <BotEditDialog
                    key={editBot.id}
                    initialTitle={editBot.title}
                    initialDescription={editBot.description}
                    initialAppearance={lookOf(editBot)}
                    isNameTaken={name => botNameTaken(name, bots, editBot.id)}
                    labels={{
                        title: text.editTitle,
                        color: text.color,
                        shape: text.shape,
                        nameTaken: text.nameTaken,
                        look: text.look,
                        name: text.name,
                        description: text.description,
                        save: text.save,
                        cancel: text.cancel,
                        close: text.close,
                    }}
                    notice={editNotice}
                    saving={editSaving}
                    onClose={() => setEditBot(null)}
                    onSubmit={(title, description, look) => { void submitEdit(title, description, look); }}
                />
            ) : null}
            {llmOpen ? (
                <BotLLMSettingsDialog
                    labels={{
                        title: text.llmTitle,
                        sharedHint: text.llmSharedHint,
                        useDefault: text.llmUseDefault,
                        defaultHint: text.llmDefaultHint,
                        useCustom: text.llmUseCustom,
                        customHint: text.llmCustomHint,
                        providerLabel: text.llmProviderLabel,
                        modelLabel: text.llmModelLabel,
                        modelLoading: text.llmModelLoading,
                        modelEmpty: text.llmModelEmpty,
                        noProviders: text.llmNoProviders,
                        roleSaveHint: text.llmRoleSaveHint,
                        test: text.llmTest,
                        testing: text.llmTesting,
                        testOk: text.llmTestOk,
                        save: text.save,
                        cancel: text.cancel,
                        close: text.close,
                    }}
                    heading={text.settingsTitle}
                    tabs={<BotSettingsTabs active="model" labels={settingsTabLabels} disabled={llmSaving} onSelect={switchSettingsTab} />}
                    providers={llmProviders}
                    initialMode={llmMode}
                    initialName={llmName}
                    initialModel={llmModel}
                    initialRoles={llmRoles}
                    localDesktop={llmLocalDesktop}
                    initialLocalRoles={llmLocalRoles}
                    needsRoleSave={llmNeedsRoleSave}
                    notice={llmNotice}
                    saving={llmSaving}
                    lang={lang}
                    onAddProvider={openLLMProviderManagement}
                    onClose={() => setLlmOpen(false)}
                    onSubmit={payload => { void submitLLM(payload); }}
                />
            ) : null}
            {netOpen && netState ? (
                <BotNetworkSettingsDialog
                    variant={netScope}
                    labels={{
                        heading: netScope === 'bot' ? text.netBotDialogTitle : text.settingsTitle,
                        title: netState.intranet ? text.netIntranetTitle : text.netTitle,
                        hint: netState.intranet ? text.netIntranetHint : text.netHint,
                        current: text.netCurrent,
                        modes: {
                            proxy: { name: text.netProxy, hint: text.netProxyHint },
                            direct: { name: text.netDirect, hint: text.netDirectHint },
                            smart: { name: text.netSmart, hint: text.netSmartHint },
                            custom: { name: text.netCustom, hint: text.netCustomHint },
                            relay: { name: text.netRelay, hint: text.netRelayHint },
                        },
                        followDefault: { name: text.netFollowDefault, hint: text.netFollowDefaultHint },
                        locked: text.netLocked,
                        save: text.save,
                        cancel: text.cancel,
                        close: text.close,
                        botTitle: text.netBotTitle,
                        botTitleFor: text.netBotTitleFor,
                        botShared: text.netBotShared,
                        botNotApplied: text.netBotNotApplied,
                        botHint: text.netBotHint,
                        botCurrent: text.netBotCurrent,
                        botAccountRoute: text.netBotAccountRoute,
                        proxyUrlLabel: text.netProxyUrlLabel,
                        proxyUrlPlaceholder: text.netProxyUrlPlaceholder,
                        proxyUrlRequired: text.netProxyUrlRequired,
                        proxyUrlInvalid: text.netProxyUrlInvalid,
                        proxyUrlPort: text.netProxyUrlPort,
                        intranetHint: text.netIntranetRoute,
                        defaultMark: text.netDefaultMark,
                    }}
                    state={netState}
                    notice={netNotice}
                    noticeTone={netNoticeTone}
                    saving={netSaving}
                    botName={netScope === 'bot' ? netBotName : undefined}
                    botState={netScope === 'bot' ? netBotState : undefined}
                    botSaving={netBotSaving}
                    botNotice={netBotNotice}
                    botNoticeTone={netBotNoticeTone}
                    tabs={netScope === 'account' ? <BotSettingsTabs active="network" labels={settingsTabLabels} disabled={netSaving} onSelect={switchSettingsTab} /> : undefined}
                    onClose={() => setNetOpen(false)}
                    onSubmit={(route, proxyUrl) => { void submitNetwork(route, proxyUrl); }}
                    onSubmitBot={(route, proxyUrl) => { void submitBotNetwork(route, proxyUrl); }}
                />
            ) : null}
            {localOpen ? (
                <BotLocalAccessSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={renderSettingsTabs('local')}
                    onClose={() => setLocalOpen(false)}
                />
            ) : null}
            {toolsOpen ? (
                <BotCapabilitySettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    botId={selected?.id || ''}
                    tabs={<BotSettingsTabs active="tools" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setToolsOpen(false)}
                />
            ) : null}
            {desktopOpen ? (
                <BotDesktopNodesDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={renderSettingsTabs('desktop')}
                    onClose={() => setDesktopOpen(false)}
                />
            ) : null}
            {experienceOpen ? (
                <BotExperienceSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={<BotSettingsTabs active="experience" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setExperienceOpen(false)}
                />
            ) : null}
            {voiceOpen ? (
                <BotVoiceSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={<BotSettingsTabs active="voice" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setVoiceOpen(false)}
                />
            ) : null}
            {motionOpen ? (
                <BotMotionSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={<BotSettingsTabs active="motion" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setMotionOpen(false)}
                />
            ) : null}
            {notifyOpen ? (
                <BotNotificationSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={<BotSettingsTabs active="notification" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setNotifyOpen(false)}
                />
            ) : null}
            {permissionOpen ? (
                <BotPermissionSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={renderSettingsTabs('permission')}
                    onClose={() => setPermissionOpen(false)}
                    onUploadLimitSaved={mb => {
                        // A successful save proves this Hub understands the
                        // setting and allow_oversize, so an earlier failed
                        // read must not keep the composer on the 200 MB path.
                        // The ref is updated now as well: a re-render is not
                        // guaranteed before the next attach reads it.
                        materialLimitKnownRef.current = true;
                        const bytes = materialLimitBytes(mb);
                        materialMaxBytesRef.current = bytes;
                        setMaterialMaxBytes(bytes);
                    }}
                />
            ) : null}
            {imOpen ? (
                <BotIMSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={renderSettingsTabs('im')}
                    onClose={() => setImOpen(false)}
                />
            ) : null}
            {friendsOpen ? (
                <BotFriendsSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={renderSettingsTabs('friends')}
                    onClose={() => setFriendsOpen(false)}
                />
            ) : null}
            {searchOpen ? (
                <BotSearchEngineSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={<BotSettingsTabs active="search" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setSearchOpen(false)}
                />
            ) : null}
            {knowledgeOpen ? (
                <BotKnowledgeSettingsDialog
                    heading={text.settingsTitle}
                    lang={lang}
                    tabs={<BotSettingsTabs active="knowledge" labels={settingsTabLabels} onSelect={switchSettingsTab} />}
                    onClose={() => setKnowledgeOpen(false)}
                />
            ) : null}
            {pcOpen && pcState ? (
                <BotComputerSettingsDialog
                    labels={{
                        heading: text.settingsTitle,
                        title: pcState.intranet ? text.pcIntranetTitle : text.pcTitle,
                        shared: pcState.intranet ? text.pcIntranetShared : text.pcShared,
                        actions: {
                            restart: {
                                name: text.pcRestart, button: text.pcRestart, short: text.pcRestartShort, description: text.pcRestartDesc,
                                confirmTitle: pcState.intranet ? text.pcIntranetRestartConfirm : text.pcRestartConfirm, confirmButton: text.pcRestart, forceButton: text.pcRestartForce,
                                working: text.pcRestartWorking,
                            },
                            reset: {
                                name: text.pcReset, button: text.pcReset, short: text.pcResetShort, description: text.pcResetDesc,
                                confirmTitle: pcState.intranet ? text.pcIntranetResetConfirm : text.pcResetConfirm, confirmButton: text.pcReset, forceButton: text.pcResetForce,
                                working: text.pcResetWorking,
                            },
                        },
                        resetDisabled: text.pcResetDisabled,
                        resetKinds: {
                            software: {
                                name: text.pcResetSoftware,
                                description: text.pcResetSoftwareDesc,
                                button: text.pcResetSoftwareGo,
                                working: text.pcResetWorking,
                            },
                            system: {
                                name: text.pcResetSystem,
                                description: text.pcResetSystemDesc,
                                button: text.pcResetSystemGo,
                                working: text.pcResetSystemWorking,
                            },
                            factory: {
                                name: text.pcResetFactory,
                                description: text.pcResetFactoryDesc,
                                button: text.pcResetFactoryGo,
                                ack: text.pcResetFactoryAck,
                                working: text.pcResetFactoryWorking,
                            },
                        },
                        activeRuns: text.pcActiveRuns,
                        busy: text.pcBusy,
                        close: text.close,
                        cancel: text.cancel,
                    }}
                    state={pcState}
                    working={pcWorking}
                    busy={pcBusy}
                    notice={pcNotice}
                    noticeTone={pcNoticeTone}
                    tabs={renderSettingsTabs('computer', pcWorking !== null)}
                    onClose={() => { if (!pcWorking) { setPcOpen(false); setPcBusy(null); } }}
                    onCancelConfirm={() => setPcBusy(null)}
                    onRun={(action, force, kind) => { void runComputerAction(action, force, kind); }}
                />
            ) : null}
        </section>
    );
}


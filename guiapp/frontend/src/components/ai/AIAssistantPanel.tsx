import { Fragment, lazy, memo, Suspense, useState, useRef, useCallback, useEffect, useMemo, useSyncExternalStore, type ClipboardEvent, type DragEvent } from "react";
import { type CancelAIAssistantResult, type ChatMessage } from "./useAIAssistant";
import { attachmentInfoFromFilePath, buildAttachmentDisplayText, findLastIndex, isPinnedNewsMessage, isImageFilePath, buildOutgoingMessageMulti, setActiveSessionKey, getActiveSessionKey, forgetAIAssistantSessionRounds } from "./useAIAssistant";
import { userTurnDisplayOptions, stripUserTurnPromptArtifacts } from "./userTurnDisplay";
import { useVoiceInput } from "./useVoiceInput";
import { useVoiceTextSubmit } from "./useVoiceTextSubmit";
import { cloneWorkflowUIState, useWorkflowState, type WorkflowUIState } from "./useWorkflowState";
import { changedPreviewFilePath, cloneCodePreviewState, initialState as initialCodePreviewState, previewFocusAfterTabChange, useCodePreviewState, willDismissPreviewAfterClosingAll, willDismissPreviewAfterClosingFile, type CodePreviewUIState } from "./useCodePreviewState";
import { CloudAgentFilesButton, useCloudAgentPreview } from "./useCloudAgentPreview";
import { PLUGIN_DRAFT_PROMPT_EVENT, useRunningPluginPreviews } from "../plugins/pluginPreview";
import { RepoWikiButton, RepoWikiSettingsDialog, useRepoWiki } from "./useRepoWiki";
import { useBufferQueue } from "./useBufferQueue";
import type { AttachmentInfo } from "./useBufferQueue";
import { assistantMessageHasVisibleBody, reasoningTrailMarkdownOptions, renderMessage } from "./aiAssistantMarkdown";
import { ChatBubblesProvider } from "./ChatBubbleFrame";
import {
    formatRecordingCompletionDisplay,
    formatRecordingCompletionMessage,
    isRecordingInputLocked,
    type RecordingCompleteResult,
} from "./RecordingSessionCard";
import { bindStreamingMarkdown, createIncrementalRenderState, streamingMarkdownUsesIncremental, type IncrementalRenderState } from "./IncrementalMarkdownRenderer";
import { streamTextRevision } from "./streamTextRevision";
import { compactSettledTurnHistory } from "./assistantHistoryCompaction";
import { matchTaskSnapshotForProject, buildExecutionSnapshotRaw, executionSnapshotRawIsRunning } from "./taskExecutionSnapshot";
import { formFieldInputStyle, formFieldLabelColor, maximizedInlineStyle, overlayStyle, primaryFilledButtonStyle, type Theme } from "./aiAssistantPanelTheme";
import { getAssistantDarkScheme } from "./assistantDarkSchemes";
import { DEFAULT_ASSISTANT_LIGHT_SCHEME_ID, getAssistantLightScheme } from "./assistantLightSchemes";
import { assistantMessageFontStyle } from "./assistantFonts";
import "./ensureAIAssistantPanelStyles";
import { localizeText } from "./aiAssistantI18n";
import { remoteAssistantActive, remoteAssistantCanSend, remoteAssistantClose, remoteAssistantSend, remoteAssistantSending, remoteAssistantStop, useRemoteAssistantSession } from "../layout/remoteAssistantSession";
import { cloudAgentSessionStatus, cloudAssistantInstanceId } from "../layout/cloudAgentAssistant";
import { CloudGitConnectDialog, type GitConnectView } from "../layout/CloudGitConnectDialog";
import { SidebarToggleCluster, type SidebarTogglesState } from "../layout/SidebarToggleCluster";
import { CodingConflictLogStrip, CodingExecutionPlanCard } from "./aiCodingWorkbenchMiniPanels";
import { ProjectSearchPanel, useProjectSearch } from "./ProjectSearchPanel";
import { AgentVoiceToggle } from "./AgentVoiceToggle";
import { CloudAgentModelSwitcher } from "./CloudAgentModelSwitcher";
import { useTTSReadback } from "./useTTSReadback";
import { useAIAssistantVoiceControls } from "./useAIAssistantVoiceControls";
import { useAssistantOutputScroll } from "./useAssistantOutputScroll";
import { ChatSessionLocator } from "./ChatSessionLocator";
import { chatSessionLocatorTurnDetails, chatSessionLocatorTurns, type ChatSessionLocatorTurnDetails } from "./chatSessionLocatorModel";
import { useConversationViewArchive } from "./useConversationViewArchive";
import { scrollTopDeltaCssPx } from "./conversationRenderWindow";
import { useConversationRenderWindow } from "./useConversationRenderWindow";
import { useNewTaskGuideDraft } from "./useNewTaskGuideDraft";
import { useResizableAssistantInput } from "./useResizableAssistantInput";
import { useAssistantInputHistory, type ComposerAttachmentSnapshot } from "./useAssistantInputHistory";
import { useAssistantLocalDraftSync } from "./useAssistantLocalDraftSync";
import { useComposerDraft, useDraftTextGate } from "./useComposerDraft";
import { historyAttachmentsFromSources } from "./promptHistory";
import { usePastedImageAttachments } from "./usePastedImageAttachments";
import { useNativeFileDropTarget } from "../../utils/nativeFileDrop";
import { useCiteMermaidDiagramDraft } from "./useCiteMermaidDiagramDraft";
import { useContinueEditTaskResultDraft } from "./useContinueEditTaskResultDraft";
import { useAssistantPreviewResize } from "./useAssistantPreviewResize";
import { getAssistantInitLabel } from "./aiAssistantStatusLabels";
import { AssistantConversationBody } from "./AssistantConversationBody";
import { AssistantMCPPickers, EMPTY_PENDING_MCP_RESOURCES, useAssistantMCPResources } from "./useAssistantMCPResources";
import { RemoteAssistantActivity, RemoteCodingPlanChecklist } from "./RemoteAssistantActivity";
import { CloudWorkflowPanel } from "./CloudWorkflowPanel";
import { isViewerReducerEnabled, viewerOwnsRaw } from "./viewerReducerFlag";
import { legacyFromViewerEvent, parseViewerEvent } from "./reduceViewerEvent";
import { useRemoteAssistantChatNodes } from "./remoteAssistantChatNodes";
import { AssistantTitleBar } from "./AssistantTitleBar";
import { AssistantTitleBarNotifications } from "./AssistantTitleBarNotifications";
import { getBubaoCoverOpen, subscribeBubaoCoverOpen } from "../layout/bubaoCover";
import { chatTaskInSession, codingStepsAllPassed, executionSecondaryChromeStyle, formatTaskCreatedAt, handleTaskExecutionHeaderDoubleClick, openChatWorkForSession, resolveTaskExecutionStatus } from "./assistantTaskExecutionChrome";
import { windowDragHandleProps, windowNoDragRegionProps } from "../../utils/windowDrag";
import { TaskMoreActions } from "./TaskMoreActions";
import { TaskTabSwitcher } from "./TaskTabSwitcher";
import { TaskHideWindowButton } from "./TaskHideWindowButton";
import { TaskMaximizeWindowButton } from "./TaskMaximizeWindowButton";
import { KnowledgeDialog } from "./KnowledgeDialog";
import { AssistantInputStack } from "./AssistantInputStack";
import type { AssistantPermissionMode } from "./AssistantInputComposerTypes";
import type { ComposeAction, FireSlashCommand, PlusMenuActionId } from "./composeAction";
import { applyComposeActionToText, btwQueryFromText, getComposeActionPlaceholder, goalCreateCommand, isBtwCommandText, isConversationBranchCommandText, isGoalSessionControlCommandText, isHistoryResetCommandText, isInstallCommandText, normalizeInstallCommandText } from "./composeAction";
import { InlineChatCard } from "./InlineChatCard";
import { syncLocalStartMenuTemplates, type WelcomeComposerProps, type WelcomePromptSubmitMeta } from "./AssistantWelcomeView";
import { useTaskConfigWiring } from "./task-config/useTaskConfigWiring";
import { WelcomeTemplateSaveOfferBanner } from "./WelcomeTemplateSaveOffer";
import {
    loadRemoteSSHPassword,
    recallRemoteSSHPassword,
    remoteSSHPasswordKeyringReady,
    remoteSSHPasswordVaultKey,
    saveRemoteSSHPassword,
    saveWelcomeCustomTemplate,
    shouldOfferWelcomeTemplateSave,
    type WelcomeTemplateSaveOffer,
} from "./welcomeTaskMemory";
import { AssistantWorkflowMaximizeSuggestion } from "./AssistantWorkflowMaximizeSuggestion";
import { useAssistantThemeMode } from "./useAssistantThemeMode";
import { activeCodingAgentProgress, codingAgentComposerStatusText, codingAgentMessagesHavePlainTrail, codingAgentToolOperandText, codingAgentTurnFileChanges, latestCodingAgentTurnSnapshot, renderCodingAgentWorkingTrail } from "./CodingAgentProgressStatus";
import { isToolProgressMessage } from "./aiAssistantProgressUtils";
import { assistantLiveActivityIconKind, assistantLiveActivityLabel, assistantLiveActivityObject, assistantMessageOwnsLiveActivityAt, codingBubbleHostsLiveTitle, codingLiveAnswerStarted, codingLiveReasoningCue, codingShownLiveLabel, codingTimelineLiveThoughtIndex, codingTimelineThoughtIsCurrent, extractInFlightToolName, latchLiveModel, resolveAssistantLiveActivity, resolveLiveModelTarget, resolveStandaloneLiveActivityLabel, resolveTaskLiveModelPin } from "./assistantLiveActivity";
import { IconBranch, IconDownload, IconHourglass, IconPause, IconRocket } from "./WorkbenchIcons";
import { AITabBar } from "./AITabBar";
import { localAssistantTabTitle } from "./aiAssistantI18n";
import { getAITabDisplayTitle } from "./AITabItem";
import { useAITabManager } from "./useAITabManager";
import { closeAssistantProjectTab } from "./assistantProjectTabClose";
import { releaseIdleTaskTabs, type IdleTaskSwitchContext } from "./idleTaskTabClose";
import { composerExpertForOpenTab, projectSendExpertId, SessionWorkingDirChip } from "./SessionWorkingDirChip";
import { normalizeCloudTaskKind, TaskExecutionHeading } from "./TaskExecutionHeading";
import { AssistantBubaoReturn } from "./AssistantBubaoReturn";
import { assistantTaskTitle } from "./taskListTitle";
import { looksLikeRawParticipantId } from "./localAIIdentity";
import { useAddGroupParticipantToTab } from "./useAddGroupParticipantToTab";
import { useAddLocalMaclawToTab } from "./useAddLocalMaclawToTab";
import { useProjectContextLoader } from "./useProjectContextLoader";
import { AssistantActiveTabContent } from "./AssistantActiveTabContent";
import { AssistantDragHandle } from "./AssistantDragHandle";
import { usePendingAssistantTabOpen } from "./usePendingAssistantTabOpen";
import type { PendingProjectTabOpen } from "./usePendingAssistantTabOpen";
import type { AIAssistantPanelProps } from "./aiAssistantPanelTypes";
import { collapseDuplicatePendingUnfinishedSlots, latestAssistantTurnIncomplete, latestPendingUnfinishedStatus, loadProjectTabMsgIds, mergeChatMessages, mergeProjectRoundHistory, PROJECT_TAB_MSG_IDS_KEY, projectHistoryIndexOfMessage, projectHistorySubstantiveDelta, projectLiveTailDelta, sameProjectLiveMessages, withoutProjectContextMessages } from "./aiAssistantProjectTabState";
import { loadProjectTabConversation } from "./projectTabConversationSync";
import { codingLiveHeaderProgress, codingTimelineForDisplay, progressMessagesForStage } from "./codingTimelineDisplay";
import { codingTimelineOwnedProgressTexts, compactCodingAgentProgressMessages, latestCodingToolTrailAt, retainAssistantProgressText } from "./compactCodingAgentProgressMessages";
import { CodingAgentPreviewFocusContext } from "./CodingAgentProgressStatus";
import { CodingAgentProcessTimeline } from "./CodingAgentProcessTimeline";
import { codingRoundGoalTexts, codingRoundThoughtGoalBlocked } from "./codingRoundGoal";
import { GoalStageCommand, withGoalStageCommand } from "./goalStageCommand";
import { goalStageProcessLive } from "./goalStagePresentation";
import { GoalChecklistOverlay } from "./GoalChecklistOverlay";

import { BugReportButton } from "./BugReportButton";
import { TabParticipantInviteDialog } from "./TabParticipantInviteDialog";
import { AIAssistantRenameGroupDialog } from "./AIAssistantRenameGroupDialog";
import { WorkflowFormInlinePrompt, WorkflowReviewInlinePrompt } from "./WorkflowInlinePrompts";
import { activeAssistantTaskIdentity, assistantSessionIsSending, buildProjectTabRecentMessages, chatHistoriesEquivalent, collapseHostGoalChecklist, expertIdFromSessionKey, expertSessionForProjectTask, expertSessionKey, expertTaskSessionKey, goalChecklistMessageId, goalChecklistOverlayBodyFromText, goalTerminalSessionKeysNext, latestHostGoalChecklistText, projectTabOwnsExpertQueue, formatGoalChecklistFromRecord, isACPAssistantSessionKey, isExpertSessionKey, isVisibleHostGoalChecklist, logAIPanelDiagnostic, rewriteHostGoalChecklistBody, messageAfterSessionFloor, messageBelongsToSession, messageBelongsToSessionOrLegacy, messageIsLocalSession, nextGoalChecklistHistory, noteProjectTabLiveHistory, normalizeAssistantSessionKey, normalizeProjectSessionPath, projectPathFromSessionKey, projectSessionKey, projectTabLiveMessages, purgeDeletedExpertTabLocalCache, purgeDeletedProjectTabLocalCache, sessionKeyListHas, sessionKeysMatch, shouldBlockAssistantTabOpenOnTaskRegistration, useBusyTaskRunsSignal, useTranscriptLiveWork, filterLiveProjectTranscriptMessages, visibleProjectTranscript, type ActiveAssistantTaskIdentity, type ProjectTabLiveHistory } from "./aiAssistantPanelSessionUtils";
import { expertTabId } from "./expertTypes";
import { PPTStyleChooser } from "./PPTStyleChooser";
import { withConfirmedPPTStyle, type PPTStyleChoice } from "./pptStyleChoice";
import { ExpertOptimizeEditorDialog } from "./ExpertOptimizeEditorDialog";
import { useExpertOptimize } from "./useExpertOptimize";
import { AdoptBaseCodingWorkbenchConflict, AdoptCodingWorkbenchConflict, ApplyCodingWorkbenchConflictPreviewSide, CancelAIAssistantSessionForSession, ClearAIAssistantHistoryForSession, ClearCodingWorkbenchConflictLog, ComputerUseStop, CreateTaskUnified, DiscardAllCodingWorkbenchConflicts, DiscardCodingWorkbenchConflict, EnsureAssistantTabTask, EnsureCodingWorkbenchArmed, ExportCodingWorkbenchConflictLog, GetCodingWorkbenchCheckpointSidecarStats, GetCodingWorkbenchConflictDiffs, GetCodingWorkbenchConflictFilePreview, GetCodingWorkbenchConflictFileTriple, GetCodingWorkbenchPermission, GetCodingWorkbenchPlanMode, GetCodingWorkbenchRoutePref, GetCodingWorkbenchStatus, GetCodingWorkbenchWorktreeMode, GetComputerUseStatus, GetConversationBranchPoints, GroupDiscussionRenameConsultation, KeepMainCodingWorkbenchConflict, ListCodingWorkbenchCheckpoints, ListCodingWorkbenchConflicts, ListPendingScopeApprovals, ListWorkflowTemplateSummaries, LoadAIAssistantUIMessageDetail, LoadConfig, OpenCodingWorkbenchConflictFile, PatchConfigFields, PrepareRemoteCodingEnvironment, PrepareRemoteOpsDiagnosisEnvironment, PruneCodingWorkbenchCheckpoints, RefreshWorkflowV2StateForTab, RenameTask, ResolveCodingWorkbenchConflict, RestoreCodingWorkbenchCheckpointByLabel, RestoreCodingWorkbenchCheckpointEx, ResumeCloudWorkspaceTask, RunCodingWorkbenchBackgroundVerify, SaveCodingWorkbenchCheckpoint, SelectProjectDir, SetCodingWorkbenchConflictUIState, SetCodingWorkbenchPermission, SetCodingWorkbenchPlanMode, SetCodingWorkbenchRoutePref, SetCodingWorkbenchSessionPlan, SetCodingWorkbenchWorktreeMode, UpdateCodingWorkbenchPendingPlan, WriteCodingWorkbenchConflictFileContent } from "../../../wailsjs/go/main/App";
import { AssistantArchivedDetailDialog, type AssistantArchivedDetailState } from "./AssistantArchivedDetailDialog";
import { formatGoalSessionPlan, suggestSessionPlanFromMessages } from "./codingSessionPlanUtils";
import { CodingAgentPlanChecklist, codingPlanDoneCount } from "./CodingAgentPlanChecklist";
import { CodingPlanGateRow } from "./CodingPlanGateRow";
import { CODING_PLAN_DOCUMENT_PATH } from "./codingPlanDocument";
import { useCodingPlanPreviewDocument } from "./useCodingPlanPreviewDocument";
import { CodingSubAgentsChip } from "./CodingSubAgentsChip";
import CodingReviewCards, { codingReviewSnapshotFrom, type CodingReviewCard, type CodingReviewSummaryView } from "./CodingReviewCards";
import { openSubagentPreviewTab } from "./subagentPreviewNav";
import { SubagentPreviewNavBridge } from "./SubagentPreviewNavBridge";
import { notifyCodingWorkbenchSteps } from "./codingWorkbenchStepsBus";
import { ContextWindowMeter } from "./ContextWindowMeter";
import { useContextWindowUsage } from "./useContextWindowUsage";
import { useLastTurnUsage } from "./useLastTurnUsage";
import { useStreamingTokenSpeed } from "./useStreamingTokenSpeed";
import { buildCodingBannerChrome, CodingStepMark, codingStepDisplayStatus, codingStepIsActive, codingStepIsFailed, codingStepPresentedLabel, codingChecklistAllDone, codingPlanAwaitingStart, codingStepsClockFrom, codingStepsClockIsCurrent, codingStepsSnapshotRegresses, codingSharedExecutionStatus, codingWorkbenchStepsFromPayload, CodingWorkbenchControlPanel, CodingControlSection, presentCodingAgentChecklist } from "./CodingWorkbenchControlPanel";
import { CodingConflictSidePanel } from "./CodingConflictSidePanel";
import { AssistantPureCodingEmptyState } from "./AssistantPureCodingEmptyState";
import { NewTaskWizardWelcomePane } from "./NewTaskWizardWelcomePane";
import { agentModeFromTaskTags, CLOUD_WORKSPACE_FILES_CHANGED_EVENT, cloudWorkingDirForActiveTab, cloudWorkspaceIdFromPath, cloudWorkspaceIdFromTab, cloudWorkspaceRevealMatchesTab, cloudWorkspaceSharePermissionFromTags, ensureCloudWorkspaceLeaseBeforeSend, FOCUS_CLOUD_WORKSPACE_TREE_EVENT, isActiveCloudWorkspacePreview, isCloudWorkspacePath, nextTabWorkingDir, parseWailsEventObject, remoteHostFromTaskTags, resolveRemoteWorkspaceDisplay, REVEAL_CLOUD_WORKSPACE_FILES_EVENT, type CloudWorkspaceReveal, type TabWorkingDir } from "./codingTaskMode";
import { canDispatchCodingIntent, resolveCodingTaskPhase } from "./codingTaskRuntime";
import { EventsOff, EventsOn } from "../../../wailsjs/runtime";
import { EVENT_EXPERT_TASK_DELETED, EVENT_EXPERT_TASK_RETIRED, EVENT_PROJECT_TASK_CLOSED, EVENT_PROJECT_TASK_DELETED, EVENT_PROJECT_TASK_HISTORY_UPDATED } from "../../constants/events";
import { useProjectTaskActivateEvent } from "./useProjectTaskActivateEvent";
import { useRemoteCoverRetireOnTabActivate } from "./useRemoteCoverRetireOnTabActivate";
import { useComposerClipboardGuards } from "./useComposerClipboardGuards";
import { getWailsAppModule } from "../../utils/wailsAppModule";
import { useDialog } from "../CustomDialog";
import { ComputerUseOperatorPanel } from "./ComputerUseOperatorPanel";
import { callAgentBrowserClose, callAgentBrowserConfirm, callAgentBrowserFinish, callAgentBrowserInput, callAgentBrowserSetControl, callAgentBrowserSubmitSecret, mergeAgentBrowserStage, type AgentBrowserStageState } from "./AgentBrowserStage";
import { ComputerUseQuickBar } from "./ComputerUseQuickBar";
import { GoalQuickBar } from "./GoalQuickBar";
import { goalBlocksNewGoalCreate, goalDrivesComposerBusy, type GoalBarSnapshot } from "./goalQuickBarModel";

function getSessionGoalBarFn(): ((sessionKey: string) => Promise<GoalBarSnapshot>) | null {
    const fn = (window as unknown as {
        go?: { main?: { App?: { GetSessionGoalBar?: (sessionKey: string) => Promise<GoalBarSnapshot> } } };
    })?.go?.main?.App?.GetSessionGoalBar;
    return typeof fn === "function" ? fn : null;
}
import { ChatTaskTray } from "./ChatTaskTray";
import { chatTaskTerminal } from "./chatTaskModel";
import { useChatTaskActionBridge, useRunChatTaskInBackground } from "./useChatTaskPanelWiring";
import { AssistantQuickSettingsBar } from "./AssistantQuickSettingsBar";
import { ExpertTabEmptyBanner, ProjectPreparingBanner } from "./assistantPanelInlineBanners";
import { AssistantQuickModelSwitcher } from "./AssistantQuickModelSwitcher";
import { codingRouteChipModel } from "./codingRouteChipModel";
import { ComputerUseReadinessBanner } from "./ComputerUseReadinessBanner";
import { canShowWorkbenchLanding, useWorkbenchLandingMode } from "./useWorkbenchLandingMode";
import { useCloudTreeRefresh } from "./useCloudTreeRefresh";
import { useCloudWorkspacePreviewEvents } from "./useCloudWorkspacePreviewEvents";
import { useAssistantExternalChatEvents } from "./useAssistantExternalChatEvents";
import { useWorkflowStartingLabel } from "./useWorkflowStartingLabel";
import { chatExportTurns } from "./chatExport";
import { useOptionalToast } from "../Toast";
export { isHistoryDiscussionReadOnly } from "./historyDiscussionUtils";
import { agentViewHiddenFieldValue, canShowAssistantCodingPreviewForTab, codePreviewEventsEnabled, codePreviewHasTaskResult, codePreviewModeFromState, commitRestoredCodePreview, expertTaskPreviewKey, hasRestorableProjectConversation, pruneExpertTaskPreviewMap, prunePreviewStateMap, rememberExpertTaskPreview, isWorkflowPhaseRunningStatus, isWorkflowPhaseTerminalStatus, normalizeRestoredProjectHistoryContent, normalizeWorkflowPhaseStatus, commitHeldProjectTranscript, projectTranscriptBase, readStoredAssistantPreviewState, retainStoredTranscript, shouldApplyRestoredAssistantPreview, shouldReopenTaskResultPreview, shouldShowSourcePreviewForAgentMode, shouldShowSourcePreviewForWorkflow, suppressWorkflowReviewActions, withCodePreviewVisibleIfContent, writeStoredAssistantPreviewState, type ConversationBranchPointLike, type StoredAssistantPreviewState } from "./assistantPreviewState";
import type { SidebarLLMProviderSummary } from "../../types/appShell";
import { useAssistantPreviewOpenEvents } from "./useAssistantPreviewOpenEvents";
import { chatImagePreviewIdentity, MarkdownImagePreviewProvider, safeRemoteImageURL } from "./markdownMedia";
import { useCloudWorkspaceSearchFileOpen } from "./useCloudWorkspaceSearchFileOpen";
import { useLatexPaperPreviewOpen } from "./useLatexPaperPreviewOpen";
import { dispatchOpenLatexDocument, latexRelativePathForProject } from "./latexDocumentOpen";
import { isLatexExpertId } from "../../utils/latexTemplates";
export { canShowAssistantCodingPreviewForTab, codePreviewEventsEnabled, codePreviewModeFromState, shouldApplyRestoredAssistantPreview, shouldShowSourcePreviewForAgentMode, shouldShowSourcePreviewForWorkflow, withCodePreviewVisibleIfContent } from "./assistantPreviewState";
import { LOCAL_HIGH_RISK_APPROVAL_KIND, REMOTE_DIRECTORY_WRITE_APPROVAL_KIND, REMOTE_HIGH_RISK_APPROVAL_KIND, REMOTE_PATH_ACCESS_APPROVAL_KIND, scopeApprovalShouldAutoDismiss } from "./assistantApprovalKinds";
import { commandGrantAppliesToVisibleTab, visibleCodingProject } from "./taskCommandGrant";
import { RemoteReconnectForm, RemoteReconnectSuccessToast } from "./RemoteReconnectForm";
import { ScopeApprovalDialog, type ScopeApprovalDecision } from "./ScopeApprovalDialog";
import { SaveTaskDialog } from "./SaveTaskDialog";
import { normalizeLang } from "../../i18n";

const AssistantPreviewPane = lazy(() => import("./AssistantPreviewPane").then((module) => ({ default: module.AssistantPreviewPane })));
import { AssistantScrollLatestButton } from "./AssistantScrollLatestButton";
import { ARCHIVED_VIEW_MESSAGES, CODING_PLAN_GATE_AUTO_APPROVE_SECS, EMPTY_BRANCH_POINT_MAP, EMPTY_BRANCH_POINTS, EMPTY_CHAT_MESSAGES, EMPTY_CODING_TURN_FILES, EMPTY_PENDING_ATTACHMENTS, EMPTY_PLUGIN_PREVIEW_PAGES, EMPTY_PROGRESS_MESSAGES, EMPTY_PROGRESS_NODES, EMPTY_SELECTED_FILE_PATHS, NOOP_CALLBACK, emptyAssistantMessages, emptyAssistantProgressMessages, getEmptyAssistantMessages, getEmptyAssistantProgressMessages, liveTextFingerprint, noopAssistantMessagesSubscribe, noopAssistantProgressSubscribe, replyCardFingerprint, taskGitBindingKey, type PendingScopeApproval } from "./aiAssistantPanelShared";

export const AIAssistantPanel = memo(function AIAssistantPanel(props: AIAssistantPanelProps & any) {
    const { onClose, lang, startOnWorkbenchHome = false, activeAssistantTask: activeAssistantTaskProp = null, chatFontSize = 14, chatFontFamily = "system", codingFontFamily = "system", chatBubblesEnabled = true, themeMode: controlledThemeMode, darkSchemeId, lightSchemeId = DEFAULT_ASSISTANT_LIGHT_SCHEME_ID, onThemeModeChange, audioInputDeviceId, audioOutputDeviceId, petVoiceStartSeq = 0, petFocusInputSeq = 0, pendingVEOpen, onPendingVEOpenHandled, pendingHistoryDiscussionOpen, onPendingHistoryDiscussionOpenHandled, appUpdateAvailable, onOpenAppReleaseNotes, onOpenAppUpdate, onDismissAppUpdate, availableProviders, currentModel, contactProviderName, contactModelId, contactIsHubService, modelOptions, modelMultipliers, modelsLoading, onSwitchProvider, onSwitchModel, onOpenModelMenu, onDismissModelMenu, activeExecutionProfile, codingInheritsAssistant, providerSelectionPending, profileSavePending, onOpenLLMSettings, onAddCustomModel, onLanguageChange, onActiveExecutionProfileChange, statusSlot, tasks: taskListProp, tasksLoaded: tasksLoadedProp, onOpenTask: onOpenTaskProp, brandId, brandDisplayName, brandDisplayNameCN, taskModelProviders, taskModelCurrent, taskModelOptions, taskModelLoading, onSwitchTaskProvider, onSwitchTaskModel, onOpenTaskModelMenu, onDismissTaskModelMenu, taskModelLabel, taskModelTitle, onFollowTaskModel, taskModelFollows, taskModelProviderName, taskModelIsHubService, taskModelSettled, taskModelSavePending, taskModelWhenSaved, taskModelCoding } = props;
    const state = props.state || props;
    const actions = props.actions || props;
    const panelWindow = props.window || props;
    // Nav rail + task pane collapse toggles (from App); optional so embeds/tests render without them.
    const sidebarToggles = (props.sidebarToggles || undefined) as SidebarTogglesState | undefined;
    const bubaoCoverOpen = useSyncExternalStore(subscribeBubaoCoverOpen, getBubaoCoverOpen, getBubaoCoverOpen);
    const { messages: propMessages, messagesStore, progressStore, progressMessages: propProgressMessages = [], sending, sendingSessionKey: rawSendingSessionKey, busySessionKeys: rawBusySessionKeys, offscreenLiveSessionKeys: rawOffscreenLiveSessionKeys, streaming, streamingSessionKey: rawStreamingSessionKey, streamingSessionKeys: rawStreamingSessionKeys, visualBusy, ready, initStatus, selectedFilePath: selectedFilePathFromState = "", submittedPrompts = [], submittedPromptAttachments = [], draftInputValue = "", draftInputExternal = false, trialReflectEnabled = false, scrollToTopSeq, onboardingIncomplete, showTraceEntry = false, active: panelActive = true, agentView = null, chatTasks = [], startupNewTaskHome = false } = state;
    // The hook's transcript lives in an external store so a stream flush
    // re-renders this panel without waking the App root. Panels fed a plain
    // `messages` prop (tests, embeds) read that instead.
    const storeMessages = useSyncExternalStore(
        messagesStore ? messagesStore.subscribe : noopAssistantMessagesSubscribe,
        messagesStore ? messagesStore.get : getEmptyAssistantMessages,
    );
    const messages = messagesStore ? storeMessages : (propMessages ?? emptyAssistantMessages);
    // The progress list follows the transcript: it lives in its own external
    // store, so a progress flush re-renders this panel without waking the
    // App root. Panels fed a plain `progressMessages` prop (tests, embeds)
    // read that instead.
    const storeProgressMessages = useSyncExternalStore(
        progressStore ? progressStore.subscribe : noopAssistantProgressSubscribe,
        progressStore ? progressStore.get : getEmptyAssistantProgressMessages,
    );
    const progressMessages = progressStore ? storeProgressMessages : propProgressMessages;
    const { browseFile, clearSelectedFile, setSelectedFilePaths, removeSelectedFile, sendMessage, sendBtwMessage, injectSupplementary, guideLaunchReference, clearHistory, recordSubmittedPrompt, setDraftInputValue, executeAction, refreshNews, onOpenOnboarding, cancelSession, onOpenTutorial, onTaskPrefsChanged, submitAgentView, dismissAgentView, deactivateRecordingSession, dispatchChatTask, resumeChatTask, cancelChatTask, steerChatTask, answerChatTask, isSessionIdle, waitForForegroundIdle, isExpertSessionIdle, waitForExpertSessionIdle, publishDraftInputValue } = actions;
    const selectedFilePaths = Array.isArray(state.selectedFilePaths) ? state.selectedFilePaths : (selectedFilePathFromState ? [selectedFilePathFromState] : []);
    const selectedFilePath = selectedFilePaths[0] || "";
    const { inline, maximized = false, onToggleMaximize, onHideWindow } = panelWindow || {};
    // The composer owns the draft while the user types; the panel learns
    // about it on a trailing tick (see useComposerDraft). A keystroke must not
    // re-render this panel — one keystroke measured 8 panel commits and ~56 ms
    // of React work, which is what made typing drop characters on slow
    // machines.
    const draft = useComposerDraft(draftInputValue);
    const draftTextGate = useDraftTextGate(draftInputValue);
    // Mirrors the text the composer owns right now. The published draft lags
    // behind by a tick, but the tab switch has to save (and keep open) the
    // text the user actually typed.
    const liveDraftRef = useRef(draftInputValue);
    const [composeAction, setComposeAction] = useState<ComposeAction | null>(null);
    const [cancelPending, setCancelPending] = useState(false);
    const [editingEntryId, setEditingEntryId] = useState<string | null>(null);
    const [queueEditDraftActive, setQueueEditDraftActive] = useState(false);
    const [knowledgeDialogOpen, setKnowledgeDialogOpen] = useState(false);
    const [saveTaskDialogOpen, setSaveTaskDialogOpen] = useState(false);
    const [saveTaskName, setSaveTaskName] = useState("");
    const [savingTask, setSavingTask] = useState(false);
    const [chatExportBusy, setChatExportBusy] = useState(false);
    const chatExportBusyRef = useRef(false);
    const toast = useOptionalToast();
    const [permissionMode, setPermissionMode] = useState<AssistantPermissionMode>("request");
    const [permissionModeProject, setPermissionModeProject] = useState("");
    const [taskCommandAllowed, setTaskCommandAllowed] = useState(false);
    const taskCommandGrantEpochRef = useRef(0);
    // Coding tab on screen. The approval dialog can outlive a tab switch, so the hint must follow this path.
    const visibleCodingProjectRef = useRef("");
    // Last project whose command grant we applied. A new tab must not keep the previous hint while status loads.
    const commandGrantProjectRef = useRef("");
    // Project whose permission tier is already on screen. Status must not overwrite a newer choice.
    const permissionModeProjectRef = useRef("");
    /** Remote coding SSH reconnect form. Password is recalled from the local vault, then the OS keyring. */
    const [remoteReconnect, setRemoteReconnect] = useState<{
        needsReconnect: boolean;
        safety?: "diagnosis";
        host: string;
        user: string;
        port: number;
        workDir: string;
        password: string;
        connecting: boolean;
        error: string;
        success: string;
        sessionPlan: string;
    }>({ needsReconnect: false, host: "", user: "", port: 22, workDir: "", password: "", connecting: false, error: "", success: "", sessionPlan: "" });
    /** Project whose reconnect state has been hydrated from the backend. */
    const [remoteReconnectStatusPath, setRemoteReconnectStatusPath] = useState("");
    /** Advances after SSH reconnect so the already-mounted source tree reloads. */
    const [remoteWorkspaceRefreshToken, setRemoteWorkspaceRefreshToken] = useState(0);
    const {
        localWorkspaceRefreshToken,
        bumpLocalWorkspaceRefresh,
        cloudTreeRefreshTabIdRef,
        scheduleCloudTreeRefresh,
        clearCloudTreeRefreshTimer,
    } = useCloudTreeRefresh();
    /** Avoid auto-reconnect loops: key = projectPath|user@host:port after one attempt (success or fail). */
    const remoteAutoReconnectKeyRef = useRef("");
    /** In-flight SSH reconnect owner (`projectPath|user@host:port`), so different remote tabs never block each other. */
    const remoteReconnectInFlightRef = useRef("");
    /**
     * Identity (`user@host:port`) the current form password is bound to.
     * Used so blur/status can detect real host switches vs same-target edits.
     */
    const remotePasswordBoundIdentityRef = useRef("");
    /** Last host we already asked the OS keyring about, so status polls do not repeat the lookup. */
    const remotePasswordRecallAttemptRef = useRef("");
    /** Invalidates a keyring read when the coding tab effect runs again. */
    const remotePasswordRecallGenerationRef = useRef(0);
    /** Bumps when a keyring recall fills the vault, so auto-reconnect can run after the async read. */
    const [remotePasswordHydratedKey, setRemotePasswordHydratedKey] = useState("");
    /** Latest reconnect form snapshot — keeps reconnect handler identity stable. */
    const remoteReconnectRef = useRef(remoteReconnect);
    remoteReconnectRef.current = remoteReconnect;
    /** Pure coding session plan editor (local + remote). */
    const [codingSessionPlan, setCodingSessionPlan] = useState("");
    /** Sessions whose goal the backend reported complete/cleared: the checklist float retires. */
    const [goalTerminalSessions, setGoalTerminalSessions] = useState<Set<string>>(() => new Set());
    const [codingExecutionPlan, setCodingExecutionPlan] = useState("");
    const [codingRequirementRestatement, setCodingRequirementRestatement] = useState("");
    const [codingPlanMode, setCodingPlanMode] = useState<"auto" | "approve" | "off">("auto");
    const [codingPendingApproval, setCodingPendingApproval] = useState(false);
    const [codingPlanDialogue, setCodingPlanDialogue] = useState(false);
    const [codingPendingPlanEditing, setCodingPendingPlanEditing] = useState(false);
    const [codingPendingPlanDraft, setCodingPendingPlanDraft] = useState("");
    const [codingPendingPlanSaving, setCodingPendingPlanSaving] = useState(false);
    const [codingStepStatuses, setCodingStepStatuses] = useState<Array<{ index: number; title?: string; status: string; summary?: string; verify_cmd?: string; verify_ok?: boolean; blocked_by?: string[]; block_reason?: string; child_task_id?: string }>>([]);
    const [codingExecutionStatus, setCodingExecutionStatus] = useState("");
    const [codingSessionCost, setCodingSessionCost] = useState("");
    const [codingReviewCards, setCodingReviewCards] = useState<CodingReviewCard[]>([]);
    const [codingReviewSummary, setCodingReviewSummary] = useState<CodingReviewSummaryView | null>(null);
    const applyCodingReviewSnapshot = (source: any) => {
        const snap = codingReviewSnapshotFrom(source);
        setCodingReviewCards(snap.cards);
        setCodingReviewSummary(snap.summary);
    };
    const [codingContextUsedTokens, setCodingContextUsedTokens] = useState(0);
    const [codingContextMaxTokens, setCodingContextMaxTokens] = useState(0);
    const {
        usageBySession: contextUsageBySession,
        resetSession: resetContextWindowUsage,
        setScopedSessionKey: setContextUsageScopedSessionKey,
    } = useContextWindowUsage();
    const { usageBySession: lastTurnUsageBySession, resetSession: resetLastTurnUsage } = useLastTurnUsage();
    const [codingWorktreeMode, setCodingWorktreeMode] = useState<"auto" | "always" | "off">("auto");
    const [codingRouteInfo, setCodingRouteInfo] = useState("");
    const [codingConflictCount, setCodingConflictCount] = useState(0);
    const [codingConflicts, setCodingConflicts] = useState<Array<{ id: string; step_index?: number; path?: string; kind?: string; files?: string[] }>>([]);
    const [codingConflictOpen, setCodingConflictOpen] = useState(false);
    /** Peak isolation-conflict count in the current wave (for side-panel progress). */
    const [codingConflictPeak, setCodingConflictPeak] = useState(0);
    const [codingConflictDiffs, setCodingConflictDiffs] = useState<Array<{ path: string; status: string; unified?: string; three_way?: string; base_head?: string }>>([]);
    const [codingConflictActiveId, setCodingConflictActiveId] = useState("");
    const [codingConflictSelected, setCodingConflictSelected] = useState<string[]>([]);
    const [codingConflictFocusFile, setCodingConflictFocusFile] = useState("");
    const [codingConflictPreview, setCodingConflictPreview] = useState<{ side: string; path: string; content: string; truncated?: boolean; missing?: boolean } | null>(null);
    const [codingConflictPreviewSide, setCodingConflictPreviewSide] = useState<"main" | "theirs" | "base">("main");
    const [codingConflictEditDraft, setCodingConflictEditDraft] = useState("");
    const [codingConflictTriple, setCodingConflictTriple] = useState<{
        main?: { content?: string; missing?: boolean };
        theirs?: { content?: string; missing?: boolean };
        base?: { content?: string; missing?: boolean };
    } | null>(null);
    const [codingConflictLog, setCodingConflictLog] = useState<string[]>([]);
    const [codingConflictBusy, setCodingConflictBusy] = useState(false);
    const codingConflictUIPersistTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
    const codingConflictSelectedRef = useRef<string[]>([]);
    const codingConflictFocusFileRef = useRef("");
    /** Triple-column preview scroll sync (base/main/theirs). */
    const codingConflictTripleScrollRefs = useRef<Record<"base" | "main" | "theirs", HTMLDivElement | null>>({
        base: null,
        main: null,
        theirs: null,
    });
    const codingConflictTripleScrollLock = useRef(false);
    const [codingSidecarStats, setCodingSidecarStats] = useState<{ total_bytes?: number; max_bytes?: number; usage_ratio?: number; dir_count?: number; user_bytes?: number } | null>(null);
    const [codingHooksInfo, setCodingHooksInfo] = useState<{ active: boolean; phases: string[]; count: number; failOnError: boolean } | null>(null);
    const [codingRoutePref, setCodingRoutePref] = useState<"auto" | "primary" | "reasoning" | "vision">("auto");
    const [codingRouteCaps, setCodingRouteCaps] = useState<Array<{ pref: string; available?: boolean; model?: string; source?: string; note?: string }>>([]);
    const [codingCheckpointLabel, setCodingCheckpointLabel] = useState("");
    const [codingCheckpointFiles, setCodingCheckpointFiles] = useState<string[]>([]);
    const [codingCheckpointSnapshots, setCodingCheckpointSnapshots] = useState(0);
    const [codingCheckpointHistory, setCodingCheckpointHistory] = useState<Array<{ label: string; summary?: string; snapshot_count?: number; current?: boolean; created_at?: number }>>([]);
    const [codingBackgroundVerify, setCodingBackgroundVerify] = useState("");
    const [codingCheckpointBusy, setCodingCheckpointBusy] = useState(false);
    const [codingBgVerifyBusy, setCodingBgVerifyBusy] = useState(false);
    const [codingSessionPlanDraft, setCodingSessionPlanDraft] = useState("");
    const [codingSessionPlanEditing, setCodingSessionPlanEditing] = useState(false);
    const [codingSessionPlanSaving, setCodingSessionPlanSaving] = useState(false);
    const [codingControlExpanded, setCodingControlExpanded] = useState(false);
    const [skillRecordingTabId, setSkillRecordingTabId] = useState<string | null>(null);
    const [skillRecordingCount, setSkillRecordingCount] = useState(0);
    const [skillRecordingCard, setSkillRecordingCard] = useState<any>(null);
    const [skillRecordingBusy, setSkillRecordingBusy] = useState(false);
    const { showConfirm, showAlert } = useDialog();
    // Bumped on /clear so in-flight workbench status fetches cannot restore the previous turn's
    // checklist; ignore-project stays set until the next real send so late cancelled-turn events
    // cannot repaint the strip without blocking other coding tabs.
    const codingWorkbenchTurnEpochRef = useRef(0);
    // Bumped when a live coding-workbench-steps snapshot is applied. A status
    // poll that started earlier must not paint an older pending plan back
    // over a plan that has already been confirmed.
    const codingWorkbenchStepsGenRef = useRef(0);
    // Newest step stamp already applied. A late snapshot with an older stamp
    // must not put the start / skip / reject buttons back.
    const codingStepsClockRef = useRef({ seq: 0, unix: 0, started: false });
    // Which coding task the checklist clock and 需求理解 belong to.
    // Null until the first render so the first task does not look like a switch.
    const codingChecklistOwnerRef = useRef<string | null>(null);
    // False when this snapshot is older than the steps already shown.
    // A clear keeps the clock, so a late copy of the pending plan cannot
    // come back after the list was retired. Project and turn switches zero it.
    const rememberCodingSteps = (incoming: ReturnType<typeof codingWorkbenchStepsFromPayload>, seq?: unknown): boolean => {
        const next = codingStepsClockFrom(seq, incoming);
        const clock = codingStepsClockRef.current;
        if (!codingStepsClockIsCurrent(clock, next, incoming.length === 0)) return false;
        if (codingStepsSnapshotRegresses(clock.started, clock, next, incoming)) return false;
        if (next.seq > clock.seq) clock.seq = next.seq;
        if (incoming.length > 0 && next.unix > clock.unix) clock.unix = next.unix;
        clock.started = incoming.length > 0 && !codingPlanAwaitingStart(incoming);
        return true;
    };
    const codingWorkbenchIgnoreProjectRef = useRef("");
    const isCodingWorkbenchHydrationSuppressed = (projectPath: string) => {
        const ignored = codingWorkbenchIgnoreProjectRef.current;
        return !!ignored && ignored === normalizeProjectSessionPath(projectPath);
    };
    // Panel stays mounted across app-page navigation to retain task-tab state; close panel-owned
    // overlays when it becomes inactive so nothing unexpected reappears when the user returns.
    useEffect(() => {
        if (panelActive) return;
        setKnowledgeDialogOpen(false);
        setSaveTaskDialogOpen(false);
        clearExpertOptimizeDraft();
    // Keep a live approval request in memory: the backend may still be awaiting the decision,
    // its rendering is gated below, and it becomes available again if the user returns in time.
    }, [panelActive]);
    const activeTabIdForRecRef = useRef<string>("local");
    const inputRef = useRef<HTMLTextAreaElement | null>(null);
    // True only while a new task is being created. The welcome composer is the
    // one on screen then, and a paste must not attach to a message already sent.
    const blockComposerFilesRef = useRef(false);
    // The composer's own publish is an echo, not an outside write: the owner
    // mirrors it back with a lag. Without the split, the panel could not tell
    // "the field changed behind my back" from "my own snapshot came back" —
    // and adopting the mirror rolled the field back and ate the characters
    // typed since the snapshot.
    //
    // A host that provides no publish path cannot make that distinction. It
    // gets the owner write instead, which is the behaviour before the split.
    const publishDraft = publishDraftInputValue ?? setDraftInputValue;
    const { flushLocalDraft, syncLocalDraft } = useAssistantLocalDraftSync(publishDraft);
    const guideDraft = useNewTaskGuideDraft(draftInputValue, syncLocalDraft, blockComposerFilesRef, draftInputExternal);
    const cancelRestoreSeqRef = useRef(0);
    const closeAllPreviewPanelsRef = useRef<(() => void) | null>(null);
    const pendingSkillRecDataRef = useRef<any>(null);
    const skillRecResolvedRef = useRef(false);
    const skillRecBusyRef = useRef(false);
    const skillRecEpochRef = useRef(0);
    // After a stop or abandon, ignore late "still recording" events until the next start.
    const skillRecSuppressLiveRef = useRef(false);
    const { themeMode, setThemeMode } = useAssistantThemeMode(controlledThemeMode, onThemeModeChange);
    const { ttsEnabled, setTtsEnabled, agentVoiceReadback, setAgentVoiceReadback, ttsPlaying } = useTTSReadback(audioOutputDeviceId, lang);
    const t = useMemo(() => {
        const base = themeMode === 'dark'
            ? getAssistantDarkScheme(darkSchemeId).assistantTheme
            : getAssistantLightScheme(lightSchemeId).assistantTheme;
        return Object.assign({}, base, { isDark: themeMode === 'dark' });
    }, [themeMode, darkSchemeId, lightSchemeId]);
    const showMaximizeToggle = inline && !!onToggleMaximize;
    // Tracks pure-coding tab so config-changed does not stomp per-task request/workspace mode.
    const pureCodingTabRef = useRef(false);
    // Active pure-coding session key (desktop-user:<path>) for scoping goal-state-changed.
    const pureCodingSessionKeyRef = useRef("");
    // Assigned after tab history state exists. The listener below is registered first.
    const syncGoalChecklistRef = useRef<(payload: unknown) => void>(() => {});
    // Permission mode for pure coding tabs is loaded after activeTab is available.
    useEffect(() => {
        LoadConfig().then((cfg) => {
            // Pure coding tabs load tier from sticky; do not overwrite with global.
            if (!pureCodingTabRef.current) {
                setPermissionMode(cfg?.subagent_full_access === true ? "full" : "request");
            }
        }).catch(() => { /* ignore */ });
        const off = EventsOn("config-changed", (cfg: any) => {
            // Global full-access only drives non-coding tabs; pure coding uses GetCodingWorkbenchPermission.
            if (cfg && typeof cfg.subagent_full_access === "boolean" && cfg.subagent_full_access && !pureCodingTabRef.current) {
                setPermissionMode("full");
            }
        });
        return () => { if (typeof off === "function") off(); };
    }, []);
    // Stable callbacks for the memoized quick-settings bar (inline arrows would
    // defeat memo on every keystroke-triggered panel re-render).
    const handleQuickThemeToggle = useCallback(() => {
        setThemeMode(themeMode === "dark" ? "light" : "dark");
    }, [themeMode, setThemeMode]);
    const handleQuickTtsToggle = useCallback(() => {
        setTtsEnabled(!ttsEnabled);
    }, [ttsEnabled, setTtsEnabled]);
    const handleAgentVoiceToggle = useCallback(() => {
        setAgentVoiceReadback(!agentVoiceReadback);
    }, [agentVoiceReadback, setAgentVoiceReadback]);
    // Skill recording: sync state from backend events (per-tab)
    useEffect(() => {
        const off = EventsOn("skill-recording-state-changed", (state: any) => {
            if (skillRecSuppressLiveRef.current || skillRecBusyRef.current) return;
            if (state && typeof state.recording === "boolean") {
                if (state.recording) {
                    setSkillRecordingTabId(state.tabId || null);
                } else {
                    setSkillRecordingTabId(null);
                }
            }
            if (state && typeof state.count === "number") {
                setSkillRecordingCount(state.count);
            }
        });
        // Check initial state on mount
        (window as any).go?.main?.App?.IsSkillRecording?.().then((recording: boolean) => {
            if (recording) {
                (window as any).go?.main?.App?.GetSkillRecordingTabID?.().then((tabId: string) => {
                    setSkillRecordingTabId(tabId || "local");
                }).catch(() => { setSkillRecordingTabId("local"); });
                (window as any).go?.main?.App?.GetSkillRecordingCount?.().then((count: number) => {
                    setSkillRecordingCount(count || 0);
                }).catch(() => {});
            }
        }).catch(() => { /* ignore */ });
        return () => { if (typeof off === "function") off(); };
    }, []);
    // SubAgent scope / commit approval: interactive confirmation when a call
    // exceeds its scope. Two task tabs can each be blocked on an approval at
    // the same time, so requests queue: overwriting the visible one left the
    // first turn blocked forever with no prompt on screen.
    const [scopeApprovalPending, setScopeApprovalPending] = useState<PendingScopeApproval | null>(null);
    const scopeApprovalPendingRef = useRef<PendingScopeApproval | null>(null);
    scopeApprovalPendingRef.current = scopeApprovalPending;
    const scopeApprovalQueuedRef = useRef<PendingScopeApproval[]>([]);
    const [scopeApprovalCountdown, setScopeApprovalCountdown] = useState(0);
    // Drop one request. Dropping the head promotes the next one together with
    // its own countdown, in the same update, so a queued prompt never inherits
    // the previous window (or auto-dismisses on arrival).
    const dropScopeApproval = useCallback((approvalID: string) => {
        if (!approvalID) return;
        const head = scopeApprovalPendingRef.current;
        if (head && head.id !== approvalID) {
            scopeApprovalQueuedRef.current = scopeApprovalQueuedRef.current.filter(item => item.id !== approvalID);
            return;
        }
        const [next, ...rest] = scopeApprovalQueuedRef.current;
        scopeApprovalQueuedRef.current = rest;
        scopeApprovalPendingRef.current = next || null;
        setScopeApprovalPending(next || null);
        setScopeApprovalCountdown(next ? next.remainingSeconds ?? next.timeoutSeconds : 0);
    }, []);
    const enqueueScopeApproval = useCallback((request: PendingScopeApproval) => {
        if (scopeApprovalPendingRef.current) {
            if (!scopeApprovalQueuedRef.current.some(item => item.id === request.id)) {
                scopeApprovalQueuedRef.current = [...scopeApprovalQueuedRef.current, request];
            }
            return;
        }
        scopeApprovalPendingRef.current = request;
        setScopeApprovalPending(request);
        setScopeApprovalCountdown(request.remainingSeconds ?? request.timeoutSeconds);
    }, []);
    useEffect(() => {
        const off = EventsOn("subagent-scope-approval", (payload: unknown) => {
            if (!payload || typeof payload !== "object") return;
            const data = payload as Record<string, unknown>;
            if (!data.id) return;
            const timeoutSec = typeof data.timeout_seconds === "number" ? data.timeout_seconds : 10;
            enqueueScopeApproval({
                id: data.id as string,
                tool: (data.tool as string) || "",
                path: (data.path as string) || "",
                projectPath: (data.project_path as string) || "",
                tabProject: visibleCodingProjectRef.current,
                directory: (data.directory as string) || "",
                timeoutSeconds: timeoutSec,
                kind: (data.kind as string) || "",
                message: (data.message as string) || "",
                autoAllow: typeof data.auto_allow === "boolean" ? data.auto_allow : true,
                maintenance: data.maintenance === true,
            });
        });
        return () => { if (typeof off === "function") off(); };
    }, [enqueueScopeApproval]);
    // A webview reload or crash recovery drops this panel's live prompt while
    // the backend keeps waiting on the answer. Adopt whatever is still pending;
    // ids already shown are deduped by the queue.
    useEffect(() => {
        let cancelled = false;
        void (async () => {
            try {
                const rows = await ListPendingScopeApprovals();
                if (cancelled || !Array.isArray(rows)) return;
                for (const row of rows) {
                    if (!row || typeof row !== "object" || !row.id) continue;
                    const timeoutSec = Number(row.timeout_seconds) || 0;
                    const remaining = Number(row.remaining_seconds);
                    enqueueScopeApproval({
                        id: String(row.id),
                        tool: String(row.tool || ""),
                        path: String(row.path || ""),
                        projectPath: String(row.project_path || ""),
                        tabProject: visibleCodingProjectRef.current,
                        directory: String(row.directory || ""),
                        timeoutSeconds: timeoutSec,
                        // A restored request keeps the window it has left. Zero
                        // means its backend timer is already due, so the head
                        // must not restart a full countdown for it.
                        remainingSeconds: Number.isFinite(remaining) ? Math.max(0, Math.floor(remaining)) : undefined,
                        kind: String(row.kind || ""),
                        message: String(row.message || ""),
                        autoAllow: row.auto_allow === true,
                        maintenance: row.maintenance === true,
                    });
                }
            } catch { /* host without the binding */ }
        })();
        return () => { cancelled = true; };
    }, [enqueueScopeApproval]);
    // Countdown timer for scope approval auto-allow.
    useEffect(() => {
        if (!scopeApprovalPending || scopeApprovalCountdown <= 0) return;
        const timer = setTimeout(() => {
            setScopeApprovalCountdown(prev => prev - 1);
        }, 1000);
        return () => clearTimeout(timer);
    }, [scopeApprovalPending, scopeApprovalCountdown]);
    // Auto-dismiss 1 second before backend timeout to avoid a race where the user clicks "deny" after auto-allow.
    useEffect(() => {
        if (scopeApprovalShouldAutoDismiss(scopeApprovalPending, scopeApprovalCountdown)) {
            dropScopeApproval(scopeApprovalPending?.id || "");
        }
    }, [dropScopeApproval, scopeApprovalPending, scopeApprovalCountdown]);
    // The backend withdraws a pending approval when its task is cancelled or the
    // loop exits. Drop the modal with it: its buttons would resolve nothing.
    useEffect(() => {
        const off = EventsOn("subagent-scope-approval-resolved", (payload: unknown) => {
            const id = payload && typeof payload === "object"
                ? String((payload as Record<string, unknown>).id || "").trim()
                : "";
            if (!id) return;
            dropScopeApproval(id);
        });
        return () => { if (typeof off === "function") off(); };
    }, [dropScopeApproval]);
    const handleScopeApprovalResolve = useCallback(async (decision: ScopeApprovalDecision) => {
        const pending = scopeApprovalPendingRef.current;
        if (!pending) return;
        dropScopeApproval(pending.id);
        try {
            const { ResolveScopeApproval } = await import("../../../wailsjs/go/main/App");
            await ResolveScopeApproval(pending.id, decision);
            const stillOnTask = commandGrantAppliesToVisibleTab(pending.tabProject, visibleCodingProjectRef.current);
            if (decision === "full_access" && (pending.kind === LOCAL_HIGH_RISK_APPROVAL_KIND || pending.kind === REMOTE_HIGH_RISK_APPROVAL_KIND) && stillOnTask) {
                taskCommandGrantEpochRef.current += 1;
                setTaskCommandAllowed(true);
            }
            // Path 完全访问 turns on global full access, so the effective tier can
            // become 完全控制 while the button still shows the previous choice.
            if (decision === "full_access" && stillOnTask) {
                const saved = await GetCodingWorkbenchPermission(pending.tabProject);
                if (!commandGrantAppliesToVisibleTab(pending.tabProject, visibleCodingProjectRef.current)) return;
                if (saved === "full" || saved === "workspace" || saved === "request") {
                    setPermissionMode(saved);
                    setPermissionModeProject(pending.tabProject);
                }
            }
        } catch { /* expired or already resolved */ }
    }, [dropScopeApproval]);
    const finishSkillRecordingRequest = useCallback(() => {
        skillRecBusyRef.current = false;
        setSkillRecordingBusy(false);
    }, []);
    const handleToggleSkillRecording = useCallback(() => {
        if (skillRecBusyRef.current) return;
        const currentTabId = activeTabIdForRecRef.current;
        const isRecordingCurrentTab = skillRecordingTabId === currentTabId;
        if (isRecordingCurrentTab) {
            // Keep the recording tab id until stop finishes: clearing it early puts "Record Skill" back while the recorder still holds entries.
            const epoch = skillRecEpochRef.current;
            skillRecBusyRef.current = true;
            setSkillRecordingBusy(true);
            // The backend may spend a few seconds asking the LLM for a professional name/summary — show a transient preparing card.
            setSkillRecordingCard({
                id: `skill-rec-preparing-${Date.now()}`,
                type: "skill_recording_preparing",
                title: (localizeText(lang, "Recording stopped", "录制已停止")),
                description: lang === "en"
                    ? "Generating skill name and summary…"
                    : "正在生成 Skill 名称与逻辑总结…",
                fields: [],
                actions: [],
                metadata: {},
            });
            // Stop recording → show result card
            const stop = (window as any).go?.main?.App?.StopSkillRecording;
            if (!stop) {
                finishSkillRecordingRequest();
                setSkillRecordingCard(null);
                return;
            }
            stop().then((data: any) => {
                if (skillRecEpochRef.current !== epoch) return;
                const stopError = data && data.error ? String(data.error) : "";
                if (stopError && !/no operations/i.test(stopError) && !/not recording/i.test(stopError)) {
                    skillRecSuppressLiveRef.current = false;
                    setSkillRecordingCard({
                        id: `skill-rec-stop-failed-${Date.now()}`,
                        type: "skill_recording_empty",
                        title: (localizeText(lang, "Couldn't stop recording", "停止录制失败")),
                        description: stopError,
                        fields: [],
                        actions: [{ key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" }],
                        metadata: {},
                    });
                    return;
                }
                skillRecSuppressLiveRef.current = true;
                setSkillRecordingTabId(null);
                if (!stopError) {
                    // Has recorded operations → show save card
                    pendingSkillRecDataRef.current = data;
                    skillRecResolvedRef.current = false;
                    setSkillRecordingCard({
                        id: `skill-rec-card-${Date.now()}`,
                        type: "skill_recording_done",
                        title: lang === "en"
                            ? `Recording complete. ${data.count} operations captured.`
                            : `录制完成，共记录 ${data.count} 个操作步骤。`,
                        description: lang === "en"
                            ? "Save as a self-learned Skill?"
                            : "是否保存为自学习 Skill？",
                        fields: [
                            { key: "name", label: (localizeText(lang, "Skill Name", "Skill 名称")), type: "text", defaultValue: data.suggested_name || "", placeholder: "my-skill" },
                            { key: "description", label: (localizeText(lang, "Description", "描述")), type: "text", defaultValue: data.suggested_description || "" },
                        ],
                        actions: [
                            { key: "save", label: (localizeText(lang, "Save as Skill", "保存为 Skill")), style: "primary" },
                            { key: "cancel", label: (localizeText(lang, "Discard", "放弃")), style: "default" },
                        ],
                        metadata: { summary: data.summary || [], security_warnings: data.security_warnings || [] },
                    });
                } else if (/no operations/i.test(stopError)) {
                    // No operations recorded → show info card (no fields, just dismiss button)
                    pendingSkillRecDataRef.current = null;
                    setSkillRecordingCard({
                        id: `skill-rec-empty-${Date.now()}`,
                        type: "skill_recording_empty",
                        title: lang === "en"
                            ? "Recording stopped — no operations captured."
                            : "录制已停止 — 没有记录到可用操作。",
                        description: lang === "en"
                            ? "Only the following operations are recorded as Skill steps:\n• Commands (bash)\n• File writes (write_file)\n• File edits (edit_file)\n\nSearch, read, screenshot and other query operations are not included.\nTry again after letting the AI execute some commands or write files."
                            : "只有以下操作会被记录为 Skill 步骤：\n• 命令执行（bash）\n• 文件写入（write_file）\n• 文件编辑（edit_file）\n\n搜索、读取、截图等查询操作不会被录制。\n请让 AI 执行一些命令或写入文件后再试。",
                        fields: [],
                        actions: [
                            { key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" },
                        ],
                        metadata: {},
                    });
                } else {
                    pendingSkillRecDataRef.current = null;
                    setSkillRecordingCard({
                        id: `skill-rec-idle-${Date.now()}`,
                        type: "skill_recording_empty",
                        title: (localizeText(lang, "Recording already stopped", "录制已经结束")),
                        description: (localizeText(lang, "Nothing is waiting to be saved.", "没有等待保存的录制内容。")),
                        fields: [],
                        actions: [{ key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" }],
                        metadata: {},
                    });
                }
            }).catch(() => {
                if (skillRecEpochRef.current !== epoch) return;
                skillRecSuppressLiveRef.current = false;
                setSkillRecordingCard(null);
            }).finally(() => {
                if (skillRecEpochRef.current !== epoch) return;
                finishSkillRecordingRequest();
            });
        } else if (skillRecordingTabId) {
            // Another tab is recording — cannot start a new one
            return;
        } else {
            const tabId = currentTabId;
            const start = (window as any).go?.main?.App?.StartSkillRecording;
            if (!start) return;
            const epoch = skillRecEpochRef.current;
            skillRecBusyRef.current = true;
            setSkillRecordingBusy(true);
            start(tabId).then((result: string) => {
                if (skillRecEpochRef.current !== epoch) return;
                if (result === "ok") {
                    skillRecSuppressLiveRef.current = false;
                    setSkillRecordingTabId(tabId);
                    setSkillRecordingCount(0);
                    skillRecResolvedRef.current = false;
                    // Show recording started as a non-interactive info card
                    setSkillRecordingCard({
                        id: `skill-rec-start-${Date.now()}`,
                        type: "skill_recording_started",
                        title: (localizeText(lang, "Skill recording started", "Skill 录制已开始")),
                        description: lang === "en"
                            ? "All commands, file writes, and edits will be recorded. Click Pause to the left of Tasks to stop.\n\nWork as usual — recording continues in the background."
                            : "所有命令执行、文件写入、文件编辑将被记录。点击「任务」左侧的「暂停」即可停止。\n\n正常使用即可，录制在后台静默进行。",
                        fields: [],
                        actions: [{ key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" }],
                        metadata: {},
                    });
                    return;
                }
                const unsaved = /unsaved/i.test(result || "");
                setSkillRecordingCard({
                    id: `skill-rec-start-failed-${Date.now()}`,
                    type: "skill_recording_empty",
                    title: (localizeText(lang, "Couldn't start recording", "录制未能开始")),
                    description: unsaved
                        ? ((localizeText(lang, "A previous recording is still waiting to be saved. Discard it before starting another.", "上一段录制还没保存或放弃，需要先放弃才能重新开始。")))
                        : (result || ((localizeText(lang, "Try again in a moment.", "请稍后再试。")))),
                    fields: [],
                    actions: unsaved
                        ? [{ key: "discard", label: (localizeText(lang, "Discard unsaved recording", "放弃未保存的录制")), style: "primary" }]
                        : [{ key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" }],
                    metadata: {},
                });
            }).catch(() => {
                if (skillRecEpochRef.current !== epoch) return;
                setSkillRecordingCard({
                    id: `skill-rec-start-failed-${Date.now()}`,
                    type: "skill_recording_empty",
                    title: (localizeText(lang, "Couldn't start recording", "录制未能开始")),
                    description: (localizeText(lang, "Try again in a moment.", "请稍后再试。")),
                    fields: [],
                    actions: [{ key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" }],
                    metadata: {},
                });
            }).finally(() => {
                if (skillRecEpochRef.current !== epoch) return;
                finishSkillRecordingRequest();
            });
        }
    }, [finishSkillRecordingRequest, skillRecordingTabId, lang]);
    // Handle inline card resolve for skill recording
    const handleResolveSkillRecordingCard = useCallback((action: string, values: Record<string, string>) => {
        // For empty/info cards (no pending data), just dismiss
        const data = pendingSkillRecDataRef.current;
        if (!data) {
            // Empty and failure cards have no payload. Discard is the explicit
            // release for a recorder still holding an unsaved session.
            if (action === "discard") {
                const pending = (window as any).go?.main?.App?.ResolveSkillRecording?.("cancel", "", "");
                if (pending && typeof pending.catch === "function") pending.catch(() => {});
            }
            return;
        }
        // Prevent double-submit
        if (skillRecResolvedRef.current) return;
        skillRecResolvedRef.current = true;
        pendingSkillRecDataRef.current = null;

        const epoch = skillRecEpochRef.current;
        skillRecBusyRef.current = true;
        setSkillRecordingBusy(true);
        const settle = () => {
            if (skillRecEpochRef.current !== epoch) return;
            skillRecBusyRef.current = false;
            setSkillRecordingBusy(false);
        };
        if (action === "cancel") {
            const pending = (window as any).go?.main?.App?.ResolveSkillRecording?.("cancel", "", "");
            if (pending && typeof pending.finally === "function") pending.catch(() => {}).finally(settle);
            else settle();
        } else {
            // action === "save"
            const name = (values.name || "").trim() || data.suggested_name || "my-skill";
            const desc = (values.description || "").trim() || data.suggested_description || "";
            const pending = (window as any).go?.main?.App?.ResolveSkillRecording?.("save", name, desc);
            if (!pending?.then) {
                settle();
                return;
            }
            pending.then((result: any) => {
                if (skillRecEpochRef.current !== epoch) return;
                // Surface portability warnings (e.g. machine-specific paths that
                // could not be parameterized automatically) after a successful save.
                const warnings: string[] = (result && Array.isArray(result.portability_warnings)) ? result.portability_warnings : [];
                if (result && result.status === "saved" && warnings.length > 0) {
                    setSkillRecordingCard({
                        id: `skill-rec-warn-${Date.now()}`,
                        type: "skill_recording_saved_warnings",
                        title: lang === "en"
                            ? `Skill "${result.name || name}" saved with portability notes.`
                            : `Skill「${result.name || name}」已保存，但有可移植性提示。`,
                        description: (lang === "en"
                            ? "Some machine-specific details may need manual adjustment:\n"
                            : "以下内容可能需要手动调整（含特定机器的信息）：\n")
                            + warnings.map((w: string) => `• ${w}`).join("\n"),
                        fields: [],
                        actions: [{ key: "cancel", label: (localizeText(lang, "OK", "知道了")), style: "default" }],
                        metadata: {},
                    });
                }
            }).catch(() => { /* ignore */ }).finally(settle);
        }
    }, [lang]);
    const abandonSkillRecording = useCallback(() => {
        skillRecEpochRef.current += 1;
        skillRecSuppressLiveRef.current = true;
        skillRecBusyRef.current = false;
        setSkillRecordingBusy(false);
        setSkillRecordingTabId(null);
        setSkillRecordingCard(null);
        pendingSkillRecDataRef.current = null;
        skillRecResolvedRef.current = true;
        const pending = (window as any).go?.main?.App?.ResolveSkillRecording?.("cancel", "", "");
        if (pending && typeof pending.catch === "function") pending.catch(() => {});
    }, []);
    const { tabState, activeTab, activateTab, createVETab, createGroupTab, createProjectTab, waitForProjectTabSession, createExpertTab, closeTab, discardDeletedProjectTabs, discardDeletedExpertTabs, hydrateClosedExpertTabHistory, discardOrphanProjectTabs, clearTabConversation, stashProjectTabHistory, setLatexRelativePath, markSessionFloor, saveTabState, getTabState, getTabs, hasProjectTab, upgradeVETabToGroup, renameGroupTab, renameLocalTab, renameProjectTabs, tabLimitError, clearTabLimitError, landedTranscriptEpoch, adoptBackendTranscript, backendTranscriptGeneration, loadProjectMemoryFallback } = useAITabManager();
    const { requested: workbenchHomeRequested, dismiss: dismissWorkbenchHome } = useWorkbenchLandingMode(startOnWorkbenchHome, activeTab.id, activeTab.type);
    cloudTreeRefreshTabIdRef.current = activeTab.id;
    visibleCodingProjectRef.current = visibleCodingProject(activeTab);
    // The step clock is one counter for the whole panel. Switching tasks has
    // to zero it, or a task whose steps_revision is lower never replaces the
    // previous task's 需求理解.
    {
        const checklistOwner = visibleCodingProjectRef.current
            ? normalizeProjectSessionPath(visibleCodingProjectRef.current)
            : "";
        if (codingChecklistOwnerRef.current !== checklistOwner) {
            codingChecklistOwnerRef.current = checklistOwner;
            codingStepsClockRef.current = { seq: 0, unix: 0, started: false };
            // In-flight status polls captured the previous generation. Bumping
            // it makes their results lose to this task instead of painting
            // the previous 需求理解 after the switch.
            codingWorkbenchStepsGenRef.current += 1;
            if (codingRequirementRestatement || codingExecutionPlan || codingSessionPlan || codingPendingApproval || codingStepStatuses.length > 0) {
                setCodingRequirementRestatement("");
                setCodingExecutionPlan("");
                setCodingSessionPlan("");
                setCodingStepStatuses([]);
                setCodingExecutionStatus("");
                setCodingPendingApproval(false);
                setCodingPendingPlanEditing(false);
                setCodingPendingPlanDraft("");
            }
        }
    }
    permissionModeProjectRef.current = permissionModeProject;
    const projectTabRenameRequestRef = useRef<Map<string, number>>(new Map());
    const [projectTabSessionReadyRevisions, setProjectTabSessionReadyRevisions] = useState<Record<string, number>>({});
    // Quick model controls use this stable task classification; never infer it
    // from prompt text, visible panels, or routing choices.
    useEffect(() => {
        onActiveExecutionProfileChange?.(activeTab?.executionProfile || "none");
    }, [activeTab?.executionProfile, onActiveExecutionProfileChange]);
    // Publish open project-tab paths so the sidebar can block deleting active tasks.
    useEffect(() => {
        const onChange = props.onOpenProjectTabsChange as ((paths: string[]) => void) | undefined;
        if (typeof onChange !== "function") return;
        const paths = tabState.tabs
            .filter(t => t.type === "project" && t.projectPath)
            .map(t => normalizeProjectSessionPath(t.projectPath))
            .filter((p): p is string => !!p);
        // Stable order so set-equality in App does not depend on tab UI order.
        paths.sort();
        onChange(paths);
    }, [tabState.tabs, props.onOpenProjectTabsChange]);
    // Publish stable project identities as well as paths. Cloud workspace tabs
    // can be rebound to a new local cache directory while keeping the same
    // workspace id; the task sidebar must still know that the task is open.
    useEffect(() => {
        const onChange = props.onOpenProjectTabIdentitiesChange as ((identities: Array<{ projectPath: string; cloudWorkspaceId?: string }>) => void) | undefined;
        if (typeof onChange !== "function") return;
        const identities = tabState.tabs
            .filter(t => t.type === "project" && t.projectPath)
            .map(t => {
                const projectPath = normalizeProjectSessionPath(t.projectPath);
                if (!projectPath) return null;
                const cloudWorkspaceId = String(t.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(t.projectPath) || undefined;
                return cloudWorkspaceId ? { projectPath, cloudWorkspaceId } : { projectPath };
            })
            .filter((item): item is { projectPath: string; cloudWorkspaceId?: string } => !!item);
        identities.sort((a, b) => `${a.cloudWorkspaceId || ""}\0${a.projectPath}`.localeCompare(`${b.cloudWorkspaceId || ""}\0${b.projectPath}`));
        onChange(identities);
    }, [tabState.tabs, props.onOpenProjectTabIdentitiesChange]);
    // Expert tabs do not have a project path, but each has a durable sidebar
    // task keyed by expert id. Publish those ids so the sidebar cannot remove
    // the task that makes an already-open expert reachable again.
    useEffect(() => {
        const onChange = props.onOpenExpertTabsChange as ((expertIDs: string[]) => void) | undefined;
        if (typeof onChange !== "function") return;
        const ids = Array.from(new Set(
            tabState.tabs
                .filter(t => t.type === "expert" && t.expertId)
                .map(t => String(t.expertId || "").trim())
                .filter(Boolean),
        )).sort();
        onChange(ids);
    }, [tabState.tabs, props.onOpenExpertTabsChange]);
    // Pure coding workbench: load per-task permission tier (request|workspace|full).
    useEffect(() => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        const pureCoding = activeTab?.agentMode === "coding_dev" || activeTab?.agentMode === "remote_coding_dev";
        const wasPureCoding = pureCodingTabRef.current;
        pureCodingTabRef.current = !!(pureCoding && projectPath);
        pureCodingSessionKeyRef.current = pureCoding && projectPath ? projectSessionKey(projectPath) : "";
        let cancelled = false;
        if (!pureCoding || !projectPath) {
            setPermissionModeProject("");
            setRemoteReconnectStatusPath("");
            // Only re-fetch global config when actually leaving a pure-coding tab.
            // Ordinary task-to-task switches already keep global permissionMode synced
            // via mount LoadConfig and config-changed events.
            if (wasPureCoding) {
                void LoadConfig().then((cfg) => {
                    if (cancelled || pureCodingTabRef.current) return;
                    setTaskCommandAllowed(false);
                    setPermissionMode(cfg?.subagent_full_access === true ? "full" : "request");
                }).catch(() => { /* ignore */ });
            }
            return () => { cancelled = true; };
        }
        // Pure-coding permission tier is supplied by GetCodingWorkbenchStatus
        // below (st.permission_mode) so switching coding tabs does not pay for
        // a redundant GetCodingWorkbenchPermission IPC roundtrip.
        return () => { cancelled = true; };
    }, [activeTab?.id, activeTab?.agentMode, activeTab?.projectPath, activeTab?.type]);
    // Pure coding: when /goal creates/updates an objective, mirror it into the session-plan banner.
    useEffect(() => {
        const off = EventsOn("goal-state-changed", (payload: any) => {
            syncGoalChecklistRef.current(payload);
            // The live goal status retires the float outright on complete/clear
            // (goalTerminalSessionKeysNext) — the transcript card can lag the
            // record while the coding turn streams.
            setGoalTerminalSessions(prev => goalTerminalSessionKeysNext(prev, payload?.user_id, payload?.status) || prev);
            if (!pureCodingTabRef.current) return;
            // Normalize path separators (Go may emit Windows `\`, FE uses `/`).
            const goalUser = normalizeAssistantSessionKey(String(payload?.user_id || ""));
            const activeSession = normalizeAssistantSessionKey(pureCodingSessionKeyRef.current);
            // Only apply goals belonging to the active pure-coding tab.
            if (activeSession && goalUser && goalUser !== activeSession) return;
            const objective = String(payload?.objective || "").trim();
            const planText = formatGoalSessionPlan({
                objective,
                understanding: payload?.understanding,
                steps: payload?.steps,
            });
            if (!planText) return;
            const status = String(payload?.status || "").toLowerCase();
            // Active (or newly created) goals refresh the session plan; terminal states leave the plan.
            if (status && status !== "active" && status !== "paused") return;
            setCodingSessionPlan(planText);
            setCodingSessionPlanDraft(planText);
            setRemoteReconnect(prev => ({ ...prev, sessionPlan: planText }));
        });
        return () => { if (typeof off === "function") off(); };
    }, []);
    // Pure coding: load session plan + remote reconnect status.
    const codingWorkbenchStateActiveRef = useRef(false);
    useEffect(() => {
        const recallGeneration = ++remotePasswordRecallGenerationRef.current;
        remotePasswordRecallAttemptRef.current = "";
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        const pureCoding = activeTab?.agentMode === "coding_dev" || activeTab?.agentMode === "remote_coding_dev";
        const isRemote = activeTab?.agentMode === "remote_coding_dev";
        if (!pureCoding || !projectPath) {
            // Skip resetting 30+ coding states when switching between two
            // non-coding tabs — passing fresh `[]` literals prevents React
            // from bailing out and forces an extra full panel re-render.
            if (!codingWorkbenchStateActiveRef.current) return;
            codingWorkbenchStateActiveRef.current = false;
            commandGrantProjectRef.current = "";
            setTaskCommandAllowed(false);
            setCodingSessionPlan("");
            setCodingExecutionPlan("");
            setCodingRequirementRestatement("");
            setCodingPlanMode("auto");
            setCodingPendingApproval(false);
            setCodingPlanDialogue(false);
            codingStepsClockRef.current = { seq: 0, unix: 0, started: false };
            setCodingStepStatuses([]);
            setCodingExecutionStatus("");
            setCodingSessionCost("");
            setCodingReviewCards([]);
            setCodingReviewSummary(null);
            setCodingContextUsedTokens(0);
            setCodingContextMaxTokens(0);
            setCodingWorktreeMode("auto");
            setCodingRouteInfo("");
            setCodingConflictCount(0);
            setCodingConflicts([]);
            setCodingConflictOpen(false);
            setCodingConflictDiffs([]);
            setCodingConflictActiveId("");
            setCodingConflictSelected([]);
            setCodingConflictFocusFile("");
            setCodingConflictPreview(null);
            setCodingConflictEditDraft("");
            setCodingConflictTriple(null);
            setCodingConflictLog([]);
            setCodingRoutePref("auto");
            setCodingRouteCaps([]);
            setCodingCheckpointLabel("");
            setCodingCheckpointFiles([]);
            setCodingCheckpointSnapshots(0);
            setCodingCheckpointHistory([]);
            setCodingSidecarStats(null);
            setCodingHooksInfo(null);
            setCodingBackgroundVerify("");
            setCodingSessionPlanDraft("");
            setCodingSessionPlanEditing(false);
            setCodingPendingPlanEditing(false);
            setCodingPendingPlanDraft("");
            setRemoteReconnect(prev => (prev.needsReconnect || prev.host || prev.password || prev.success
                ? { needsReconnect: false, host: "", user: "", port: 22, workDir: "", password: "", connecting: false, error: "", success: "", sessionPlan: "" }
                : prev));
            return;
        }
        codingWorkbenchStateActiveRef.current = true;
        let cancelled = false;
        setRemoteReconnectStatusPath("");
        // The reconnect form is rendered from one shared state object. Clear
        // its visual state before hydrating the newly active coding project so
        // an in-flight connection from the previous tab cannot make this tab
        // appear to be connecting to the previous host.
        setRemoteReconnect(prev => (prev.needsReconnect || prev.host || prev.user || prev.password || prev.connecting || prev.error || prev.success || prev.sessionPlan
            ? { needsReconnect: false, host: "", user: "", port: 22, workDir: "", password: "", connecting: false, error: "", success: "", sessionPlan: "" }
            : prev));
        if (commandGrantProjectRef.current !== projectPath) {
            commandGrantProjectRef.current = projectPath;
            setTaskCommandAllowed(false);
        }
        const statusEpoch = codingWorkbenchTurnEpochRef.current;
        const grantEpochAtFetch = taskCommandGrantEpochRef.current;
        const stepsGen = codingWorkbenchStepsGenRef.current;
        void GetCodingWorkbenchStatus(projectPath).then((st) => {
            if (cancelled || remotePasswordRecallGenerationRef.current !== recallGeneration || !st || statusEpoch !== codingWorkbenchTurnEpochRef.current) return;
            setRemoteReconnectStatusPath(projectPath);
            const tier = String(st.permission_mode || "");
            if ((tier === "full" || tier === "workspace" || tier === "request") && permissionModeProjectRef.current !== projectPath) {
                setPermissionMode(tier);
                setPermissionModeProject(projectPath);
            }
            if (taskCommandGrantEpochRef.current === grantEpochAtFetch) {
                setTaskCommandAllowed(!!st.session_high_risk_access);
            }
            const plan = String(st.session_plan || "").trim();
            setCodingSessionPlan(plan);
            const mode = String(st.plan_mode || "auto").toLowerCase();
            setCodingPlanMode(mode === "approve" || mode === "off" ? mode : "auto");
            setCodingPlanDialogue(!!st.plan_dialogue);
            // Opening a project starts this read immediately. A steps snapshot
            // that arrives while it is in flight already has the confirmed plan.
            const incomingSteps = codingWorkbenchStepsFromPayload(st.step_statuses);
            if (stepsGen === codingWorkbenchStepsGenRef.current && rememberCodingSteps(incomingSteps, st.steps_revision)) {
                setCodingExecutionPlan(String(st.execution_plan || "").trim());
                setCodingRequirementRestatement(String(st.requirement_restatement || "").trim());
                const pending = !!st.pending_approval;
                setCodingPendingApproval(pending);
                if (!pending) {
                    setCodingPendingPlanEditing(false);
                }
                setCodingStepStatuses(incomingSteps);
                setCodingExecutionStatus(codingSharedExecutionStatus(st));
            }
            {
                const inTok = Number(st.session_input_tokens) || 0;
                const outTok = Number(st.session_output_tokens) || 0;
                if (inTok > 0 || outTok > 0) {
                    setCodingSessionCost(`in=${inTok} out=${outTok}`);
                } else {
                    setCodingSessionCost("");
                }
                setCodingContextUsedTokens(Number(st.context_used_tokens) || 0);
                setCodingContextMaxTokens(Number(st.context_max_tokens) || 0);
            }
            applyCodingReviewSnapshot(st);
            {
                const wm = String(st.worktree_mode || "auto").toLowerCase();
                setCodingWorktreeMode(wm === "always" || wm === "off" ? wm : "auto");
            }
            {
                const model = String(st.route_model || "").trim();
                const src = String(st.route_source || "").trim();
                if (model) {
                    setCodingRouteInfo(src ? `${model} (${src})` : model);
                } else {
                    setCodingRouteInfo("");
                }
            }
            setCodingConflictCount(Number(st.conflict_count) || (Array.isArray(st.conflicts) ? st.conflicts.length : 0) || 0);
            setCodingConflictLog(Array.isArray(st.conflict_log) ? st.conflict_log.map(String).slice(-8) : []);
            const mappedConflicts = Array.isArray(st.conflicts) ? st.conflicts.map((c: any) => ({
                id: String(c.id || ""),
                step_index: Number(c.step_index) || 0,
                path: String(c.path || ""),
                kind: String(c.kind || ""),
                files: Array.isArray(c.files) ? c.files.map(String) : [],
            })) : [];
            setCodingConflicts(mappedConflicts);
            const restoredActive = String(st.conflict_active_id || "").trim();
            const restoredSelected = Array.isArray(st.conflict_selected) ? st.conflict_selected.map(String).filter(Boolean) : [];
            const restoredFocus = String(st.conflict_focus_file || "").trim();
            if (restoredActive && mappedConflicts.some((c) => c.id === restoredActive)) {
                setCodingConflictActiveId(restoredActive);
                setCodingConflictSelected(restoredSelected);
                codingConflictSelectedRef.current = restoredSelected;
                setCodingConflictFocusFile(restoredFocus);
                codingConflictFocusFileRef.current = restoredFocus;
                setCodingConflictOpen(true);
                // Load diffs for restored active conflict (keep multi-select).
                void GetCodingWorkbenchConflictDiffs(projectPath, restoredActive).then((diffs) => {
                    setCodingConflictDiffs(Array.isArray(diffs) ? diffs.map((d: any) => ({
                        path: String(d.path || ""),
                        status: String(d.status || ""),
                        unified: String(d.unified || ""),
                        three_way: String(d.three_way || ""),
                        base_head: String(d.base_head || ""),
                    })) : []);
                    if (restoredFocus) {
                        void GetCodingWorkbenchConflictFilePreview(projectPath, restoredActive, restoredFocus, "main").then((prev) => {
                            setCodingConflictPreview({
                                side: String(prev?.side || "main"),
                                path: String(prev?.path || restoredFocus),
                                content: String(prev?.content || ""),
                                truncated: !!prev?.truncated,
                                missing: !!prev?.missing,
                            });
                            setCodingConflictPreviewSide("main");
                        }).catch(() => { /* ignore */ });
                    }
                }).catch(() => setCodingConflictDiffs([]));
            }
            {
                const rp = String(st.route_pref || "auto").toLowerCase();
                setCodingRoutePref(rp === "primary" || rp === "reasoning" || rp === "vision" ? rp : "auto");
            }
            setCodingRouteCaps(Array.isArray(st.route_capabilities) ? st.route_capabilities.map((c: any) => ({
                pref: String(c.pref || ""),
                available: c.available !== false,
                model: String(c.model || ""),
                source: String(c.source || ""),
                note: String(c.note || ""),
            })) : []);
            setCodingCheckpointLabel(String(st.checkpoint_label || "").trim());
            setCodingCheckpointFiles(Array.isArray(st.checkpoint_files) ? st.checkpoint_files.map(String) : []);
            setCodingCheckpointSnapshots(Number(st.checkpoint_snapshots) || 0);
            setCodingCheckpointHistory(Array.isArray(st.checkpoint_history) ? st.checkpoint_history.map((e: any) => ({
                label: String(e.label || ""),
                summary: String(e.summary || ""),
                snapshot_count: Number(e.snapshot_count) || 0,
                current: !!e.current,
                created_at: Number(e.created_at) || 0,
            })).filter((e: { label: string }) => !!e.label) : []);
            setCodingBackgroundVerify(String(st.background_verify || "").trim());
            if (st.hooks_active) {
                setCodingHooksInfo({
                    active: true,
                    phases: Array.isArray(st.hooks_phases) ? st.hooks_phases.map(String) : [],
                    count: Number(st.hooks_command_count) || 0,
                    failOnError: !!st.hooks_fail_on_error,
                });
            } else {
                setCodingHooksInfo(null);
            }
            if (!codingSessionPlanEditing) {
                setCodingSessionPlanDraft(plan);
            }
            // Apply remote reconnect fields before optional follow-up RPCs so a
            // missing/throwing sidecar binding cannot skip SSH form hydration.
            if (!isRemote) {
                setRemoteReconnect(prev => (prev.needsReconnect || prev.host || prev.password
                    ? { needsReconnect: false, host: "", user: "", port: 22, workDir: "", password: "", connecting: false, error: "", success: "", sessionPlan: "" }
                    : prev));
            } else {
                const needs = !!st.needs_reconnect;
                const safety = st.remote_safety === "diagnosis"
                    ? "diagnosis"
                    : (activeTab.remoteSafety === "diagnosis" ? "diagnosis" : undefined);
                const host = String(st.remote_host || activeTab.remoteHost || "").trim();
                const user = String(st.remote_user || "").trim();
                const port = Number(st.remote_port) > 0 ? Number(st.remote_port) : 22;
                const workDir = String(st.remote_work_dir || "").trim();
                // Vault + identity binding outside setState (updater must stay pure).
                if (!needs) {
                    const projectPrefix = `${projectPath}|`;
                    // Do not clear another tab's reconnect reservation merely
                    // because this tab is already connected.
                    if (remoteAutoReconnectKeyRef.current.startsWith(projectPrefix)) {
                        remoteAutoReconnectKeyRef.current = "";
                    }
                    if (remoteReconnectInFlightRef.current.startsWith(projectPrefix)) {
                        remoteReconnectInFlightRef.current = "";
                    }
                    remotePasswordBoundIdentityRef.current = "";
                    setRemoteReconnect(prev => ({
                        ...prev,
                        needsReconnect: false,
                        safety,
                        host: host || prev.host || "",
                        user: user || prev.user || "",
                        port: (host || user) ? port : (prev.port || 22),
                        workDir: workDir || prev.workDir || "",
                        password: "",
                        sessionPlan: plan || prev.sessionPlan,
                        error: "",
                        success: prev.success,
                        connecting: false,
                    }));
                } else if (host && user) {
                    const rememberedPassword = safety === "diagnosis" ? "" : loadRemoteSSHPassword(host, user, port);
                    const nextBoundKey = remoteSSHPasswordVaultKey(host, user, port);
                    const boundKey = remotePasswordBoundIdentityRef.current;
                    const identityChanged = !!(boundKey && nextBoundKey !== boundKey);
                    remotePasswordBoundIdentityRef.current = nextBoundKey;
                    // localStorage is easy to lose and can be older than the OS keyring.
                    // Reconcile once per target before auto-reconnect. Skip when the
                    // bridge is not ready so a later poll can retry.
                    if (safety !== "diagnosis" && remoteSSHPasswordKeyringReady()) {
                        const recallKey = `${projectPath}|${nextBoundKey}`;
                        if (remotePasswordRecallAttemptRef.current !== recallKey) {
                            remotePasswordRecallAttemptRef.current = recallKey;
                            const snapshotPassword = rememberedPassword;
                            void recallRemoteSSHPassword(host, user, port).then((pw) => {
                                if (cancelled || remotePasswordRecallGenerationRef.current !== recallGeneration || remotePasswordRecallAttemptRef.current !== recallKey) return;
                                const latest = remoteReconnectRef.current;
                                const userEdited = !!latest.password
                                    && latest.password !== snapshotPassword
                                    && latest.password !== pw;
                                if (latest.connecting || userEdited) return;
                                const usable = pw || snapshotPassword;
                                if (!usable) return;
                                setRemotePasswordHydratedKey(recallKey);
                                if (!pw || pw === latest.password) return;
                                setRemoteReconnect(prev => {
                                    if (prev.connecting) return prev;
                                    if (remoteSSHPasswordVaultKey(prev.host, prev.user, prev.port) !== nextBoundKey) return prev;
                                    if (prev.password && prev.password !== snapshotPassword && prev.password !== pw) return prev;
                                    return { ...prev, password: pw };
                                });
                            });
                        }
                    }
                    setRemoteReconnect(prev => {
                        let nextPassword = "";
                        if (prev.connecting) {
                            nextPassword = prev.password;
                        } else if (identityChanged) {
                            nextPassword = rememberedPassword || "";
                        } else {
                            nextPassword = prev.password || rememberedPassword || "";
                        }
                        return {
                            ...prev,
                            needsReconnect: true,
                            safety,
                            host: host || prev.host || "",
                            user: user || prev.user || "",
                            port: port || prev.port || 22,
                            workDir: workDir || prev.workDir || "",
                            password: nextPassword,
                            sessionPlan: plan || prev.sessionPlan,
                            error: prev.error || "",
                            success: "",
                            connecting: prev.connecting,
                        };
                    });
                } else {
                    // Server has not yet filled host/user — keep form, mark needs only.
                    setRemoteReconnect(prev => ({
                        ...prev,
                        needsReconnect: true,
                        safety,
                        workDir: workDir || prev.workDir || "",
                        sessionPlan: plan || prev.sessionPlan,
                        error: prev.error || "",
                        success: "",
                        connecting: prev.connecting,
                    }));
                }
            }
            try {
                void GetCodingWorkbenchCheckpointSidecarStats(projectPath).then((ss) => {
                    if (!ss) {
                        setCodingSidecarStats(null);
                        return;
                    }
                    setCodingSidecarStats({
                        total_bytes: Number(ss.total_bytes) || 0,
                        max_bytes: Number(ss.max_bytes) || 0,
                        usage_ratio: Number(ss.usage_ratio) || 0,
                        dir_count: Number(ss.dir_count) || 0,
                        user_bytes: Number(ss.user_bytes) || 0,
                    });
                }).catch(() => { /* ignore */ });
            } catch {
                /* optional binding may be absent in tests */
            }
        }).catch(() => {
            if (!cancelled && isRemote) {
                setRemoteReconnectStatusPath(projectPath);
                setRemoteReconnect(prev => ({
                    ...prev,
                    needsReconnect: true,
                    host: activeTab.remoteHost || prev.host,
                    success: "",
                }));
            }
        });
        return () => { cancelled = true; };
        // codingSessionPlanEditing intentionally omitted to avoid refetch loops while typing.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [activeTab?.id, activeTab?.agentMode, activeTab?.projectPath, activeTab?.type, activeTab?.remoteHost]);
    // Live Todo checklist while multi-step pure-coding (local + remote) runs:
    // backend emits coding-workbench-steps on each step status change.
    useEffect(() => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        const pureCoding = activeTab?.agentMode === "coding_dev" || activeTab?.agentMode === "remote_coding_dev";
        if (!pureCoding || !projectPath) return;
        const normPath = (p: string) => String(p || "").replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
        const expected = normPath(projectPath);
        const applySteps = (raw: any, seq?: unknown): boolean => {
            // A missing list is an empty checklist (status omits it). It still
            // has to lose to a newer snapshot, or the poll that follows a
            // shapeless event paints the approval gate back on.
            const next = codingWorkbenchStepsFromPayload(raw);
            if (!rememberCodingSteps(next, seq)) return false;
            setCodingStepStatuses(next);
            // A step that has left "pending" means the gate is gone. Drop a
            // half-open plan editor so it cannot reappear on the next poll.
            if (!codingPlanAwaitingStart(next)) setCodingPendingPlanEditing(false);
            return true;
        };
        // The steps snapshot already carries pending_approval. Applying it here
        // drops the start/skip/reject gate as soon as the plan is confirmed,
        // instead of leaving it up until the turn's status poll.
        const applyPendingApproval = (source: any) => {
            if (!source || typeof source !== "object") return;
            const pendingKey = Object.prototype.hasOwnProperty.call(source, "pending_approval")
                ? "pending_approval"
                : (Object.prototype.hasOwnProperty.call(source, "pendingApproval") ? "pendingApproval" : "");
            if (!pendingKey) return;
            const pending = !!source[pendingKey];
            setCodingPendingApproval(pending);
            if (!pending) setCodingPendingPlanEditing(false);
        };
        const onWorkbench = (payload: any) => {
            // The chip and the preview views refresh their own polls on every
            // received snapshot through the nudge bus; they never subscribe to
            // the raw event name, so tests can keep picking this handler.
            notifyCodingWorkbenchSteps();
            if (viewerOwnsRaw(payload)) return;
            if (!pureCodingTabRef.current || isCodingWorkbenchHydrationSuppressed(projectPath)) return;
            // Render points the checklist at the new task before this listener
            // is replaced. A snapshot for the task we just left must not land.
            if (normalizeProjectSessionPath(projectPath) !== (codingChecklistOwnerRef.current || "")) return;
            const epoch = codingWorkbenchTurnEpochRef.current;
            const pp = normPath(String(payload?.project_path || payload?.projectPath || ""));
            const eventUser = normalizeAssistantSessionKey(String(payload?.user_id || payload?.userId || ""));
            const activeSession = normalizeAssistantSessionKey(pureCodingSessionKeyRef.current);
            // An expert task keeps its own workbench. Its document path can
            // match this project, and that snapshot is not this coding tab.
            if (isExpertSessionKey(eventUser)) return;
            // Path wins when both are present: a task-suffixed user id can
            // differ from the project session key while still naming this project.
            if (pp && expected && pp !== expected) return;
            if (!pp && eventUser && activeSession && eventUser !== activeSession) return;
            const hasStepList = Array.isArray(payload?.step_statuses) || Array.isArray(payload?.stepStatuses);
            // A snapshot with no task identity used to paint whichever tab was open.
            if (hasStepList && !pp && !(eventUser && activeSession)) return;
            if (Array.isArray(payload?.step_statuses) || Array.isArray(payload?.stepStatuses)) {
                if (isCodingWorkbenchHydrationSuppressed(projectPath) || epoch !== codingWorkbenchTurnEpochRef.current) return;
                if (!applySteps(payload?.step_statuses ?? payload?.stepStatuses, payload?.steps_revision ?? payload?.stepsRevision)) return;
                setCodingExecutionStatus(codingSharedExecutionStatus(payload));
                codingWorkbenchStepsGenRef.current += 1;
                applyPendingApproval(payload);
                applyCodingReviewSnapshot(payload);
                if (Object.prototype.hasOwnProperty.call(payload, "plan_dialogue") || Object.prototype.hasOwnProperty.call(payload, "planDialogue")) {
                    setCodingPlanDialogue(!!(payload.plan_dialogue ?? payload.planDialogue));
                }
                // The event is a snapshot. An empty plan or restatement is a
                // clear: resume drops the generic continue paraphrase, and a
                // new single-task turn drops the previous execution plan.
                const planKey = Object.prototype.hasOwnProperty.call(payload, "execution_plan")
                    ? "execution_plan"
                    : (Object.prototype.hasOwnProperty.call(payload, "executionPlan") ? "executionPlan" : "");
                if (planKey) setCodingExecutionPlan(String(payload[planKey] ?? "").trim());
                const understoodKey = Object.prototype.hasOwnProperty.call(payload, "requirement_restatement")
                    ? "requirement_restatement"
                    : (Object.prototype.hasOwnProperty.call(payload, "requirementRestatement") ? "requirementRestatement" : "");
                if (understoodKey) setCodingRequirementRestatement(String(payload[understoodKey] ?? "").trim());
                return;
            }
            // Fallback: re-poll status if payload shape unexpected.
            const stepsGen = codingWorkbenchStepsGenRef.current;
            const checklistOwnerAtPoll = codingChecklistOwnerRef.current;
            void GetCodingWorkbenchStatus(projectPath).then((st) => {
                if (!st || isCodingWorkbenchHydrationSuppressed(projectPath) || epoch !== codingWorkbenchTurnEpochRef.current) return;
                if (checklistOwnerAtPoll !== codingChecklistOwnerRef.current) return;
                if (stepsGen !== codingWorkbenchStepsGenRef.current) return;
                if (!applySteps(st.step_statuses, st.steps_revision)) return;
                setCodingExecutionStatus(codingSharedExecutionStatus(st));
                codingWorkbenchStepsGenRef.current += 1;
                applyPendingApproval(st);
                setCodingExecutionPlan(String(st.execution_plan || "").trim());
                setCodingRequirementRestatement(String(st.requirement_restatement || "").trim());
            });
        };
        const off = EventsOn("coding-workbench-steps", onWorkbench);
        const offViewer = EventsOn("viewer-event", (payload: unknown) => {
            if (!isViewerReducerEnabled()) return;
            const event = parseViewerEvent(payload);
            if (!event) return;
            const legacy = legacyFromViewerEvent(event);
            if (!legacy || legacy.kind !== "workbench") return;
            onWorkbench(legacy.payload);
        });
        return () => {
            if (typeof off === "function") off();
            if (typeof offViewer === "function") offViewer();
        };
    }, [activeTab?.id, activeTab?.agentMode, activeTab?.projectPath, activeTab?.type]);
    // After a pure-coding turn finishes, refresh session/execution plan (auto-plan is written mid-turn).
    useEffect(() => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        const pureCoding = activeTab?.agentMode === "coding_dev" || activeTab?.agentMode === "remote_coding_dev";
        if (!pureCoding || !projectPath) return;
        const expectedSession = projectSessionKey(projectPath);
        const off = EventsOn("ai-assistant-response", (payload: any) => {
            if (!pureCodingTabRef.current || isCodingWorkbenchHydrationSuppressed(projectPath)) return;
            const sk = normalizeAssistantSessionKey(String(payload?.session_key || payload?.SessionKey || ""));
            if (sk && expectedSession && sk !== normalizeAssistantSessionKey(expectedSession)) return;
            const epoch = codingWorkbenchTurnEpochRef.current;
            const stepsGen = codingWorkbenchStepsGenRef.current;
            const checklistOwnerAtPoll = codingChecklistOwnerRef.current;
            void GetCodingWorkbenchStatus(projectPath).then((st) => {
                if (!st || isCodingWorkbenchHydrationSuppressed(projectPath) || epoch !== codingWorkbenchTurnEpochRef.current) return;
                if (checklistOwnerAtPoll !== codingChecklistOwnerRef.current) return;
                setCodingSessionPlan(String(st.session_plan || "").trim());
                const mode = String(st.plan_mode || "auto").toLowerCase();
                setCodingPlanMode(mode === "approve" || mode === "off" ? mode : "auto");
                setCodingPlanDialogue(!!st.plan_dialogue);
                // A steps snapshot that landed while this poll was in flight is
                // newer. Keep its plan, steps, and approval flag.
                const incomingSteps = codingWorkbenchStepsFromPayload(st.step_statuses);
                if (stepsGen === codingWorkbenchStepsGenRef.current && rememberCodingSteps(incomingSteps, st.steps_revision)) {
                    setCodingExecutionPlan(String(st.execution_plan || "").trim());
                    setCodingRequirementRestatement(String(st.requirement_restatement || "").trim());
                    const pending = !!st.pending_approval;
                    setCodingPendingApproval(pending);
                    if (!pending) {
                        setCodingPendingPlanEditing(false);
                    }
                    setCodingStepStatuses(incomingSteps);
                    setCodingExecutionStatus(codingSharedExecutionStatus(st));
                }
                {
                    const inTok = Number(st.session_input_tokens) || 0;
                    const outTok = Number(st.session_output_tokens) || 0;
                    if (inTok > 0 || outTok > 0) {
                        setCodingSessionCost(`in=${inTok} out=${outTok}`);
                    } else {
                        setCodingSessionCost("");
                    }
                    setCodingContextUsedTokens(Number(st.context_used_tokens) || 0);
                    setCodingContextMaxTokens(Number(st.context_max_tokens) || 0);
                }
                applyCodingReviewSnapshot(st);
                {
                    const model = String(st.route_model || "").trim();
                    const src = String(st.route_source || "").trim();
                    if (model) {
                        setCodingRouteInfo(src ? `${model} (${src})` : model);
                    }
                }
                setCodingConflictCount(Number(st.conflict_count) || (Array.isArray(st.conflicts) ? st.conflicts.length : 0) || 0);
                setCodingCheckpointLabel(String(st.checkpoint_label || "").trim());
                setCodingBackgroundVerify(String(st.background_verify || "").trim());
            }).catch(() => { /* ignore */ });
        });
        return () => { if (typeof off === "function") off(); };
    }, [activeTab?.id, activeTab?.agentMode, activeTab?.projectPath, activeTab?.type]);
    const handleRemoteCodingReconnect = useCallback(async (opts?: { auto?: boolean }) => {
        const maxAttempts = 3;
        const retryDelayMs = [500, 1_000] as const;
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        // Capture tab identity before awaiting SSH. The user may switch tabs
        // while the connection is in flight; its queued IM prompt must still
        // belong to the tab that initiated this reconnect.
        const reconnectTabId = activeTab?.type === "project" ? activeTab.id : "";
        if (!projectPath) return;
        const snap = remoteReconnectRef.current;
        const host = snap.host.trim();
        const user = snap.user.trim();
        const workDir = snap.workDir.trim();
        const port = snap.port > 0 ? snap.port : 22;
        // Auto: vault only (never use half-typed React state password).
        // Manual: form password (user may have edited a bad remembered value).
        const password = opts?.auto
            ? loadRemoteSSHPassword(host, user, port)
            : snap.password;
        if (!host || !user || !workDir || !password) {
            if (opts?.auto) return;
            setRemoteReconnect(prev => ({
                ...prev,
                error: localizeText(lang, "Host, user, password and remote work directory are required", "主机、用户名、密码和远程工作目录均为必填", "主機、使用者名稱、密碼和遠端工作目錄均為必填"),
                success: "",
            }));
            return;
        }
        const autoKey = `${projectPath}|${remoteSSHPasswordVaultKey(host, user, port)}`;
        if (remoteReconnectInFlightRef.current === autoKey) return;
        if (opts?.auto) {
            // Effect may have already reserved autoKey; only skip when another attempt is mid-flight.
            if (remoteAutoReconnectKeyRef.current === autoKey && remoteReconnectInFlightRef.current === autoKey) {
                return;
            }
            remoteAutoReconnectKeyRef.current = autoKey;
        }
        remoteReconnectInFlightRef.current = autoKey;
        setRemoteReconnect(prev => ({
            ...prev,
            connecting: true,
            error: "",
            success: "",
            // Prefill so the form shows what auto is trying when it fails.
            password: prev.password || password,
        }));
        try {
            let st: any;
            let lastError: unknown;
            let ok = false;
            for (let attempt = 1; attempt <= maxAttempts; attempt++) {
                try {
                    const prepareRemoteEnvironment = snap.safety === "diagnosis"
                        ? PrepareRemoteOpsDiagnosisEnvironment
                        : PrepareRemoteCodingEnvironment;
                    await prepareRemoteEnvironment(projectPath, host, user, password, workDir, port);
                    st = await GetCodingWorkbenchStatus(projectPath);
                    ok = !st?.needs_reconnect && !!st?.armed;
                    if (ok) break;
                    lastError = st?.message || "reconnect incomplete";
                } catch (error) {
                    lastError = error;
                }
                if (attempt < maxAttempts) {
                    const retryNumber = attempt + 1;
                    if (activeTabRef.current.id === reconnectTabId
                        && activeTabRef.current.type === "project"
                        && activeTabRef.current.projectPath === projectPath) {
                        setRemoteReconnect(prev => ({
                            ...prev,
                            connecting: true,
                            error: "",
                            success: localizeText(lang, `Reconnect attempt ${attempt} failed; retrying (${retryNumber}/${maxAttempts})…`, `第 ${attempt} 次重连失败，正在重试（${retryNumber}/${maxAttempts}）…`, `第 ${attempt} 次重新連線失敗，正在重試（${retryNumber}/${maxAttempts}）…`),
                        }));
                    }
                    await new Promise<void>(resolve => window.setTimeout(resolve, retryDelayMs[attempt - 1]));
                }
            }
            if (!ok) throw lastError instanceof Error ? lastError : new Error(String(lastError || "reconnect failed"));
            const reconnectTabIsActive = activeTabRef.current.id === reconnectTabId
                && activeTabRef.current.type === "project"
                && activeTabRef.current.projectPath === projectPath;
            if (ok) {
                if (snap.safety !== "diagnosis") {
                    saveRemoteSSHPassword(host, user, password, port, workDir);
                }
                if (reconnectTabIsActive) setRemoteWorkspaceRefreshToken(token => token + 1);
                // Allow a future auto-reconnect after a later disconnect.
                remoteAutoReconnectKeyRef.current = "";
                remotePasswordBoundIdentityRef.current = remoteSSHPasswordVaultKey(host, user, port);
            } else {
                // Password shown on failure is bound to this target.
                remotePasswordBoundIdentityRef.current = remoteSSHPasswordVaultKey(host, user, port);
            }
            if (reconnectTabIsActive) setRemoteReconnect(prev => ({
                ...prev,
                connecting: false,
                // Keep password filled on failure so user can retry/edit; clear only after success.
                password: ok ? "" : (prev.password || password),
                needsReconnect: !ok,
                error: ok ? "" : (st?.message || localizeText(lang, "Reconnect incomplete", "重连未完成", "重連未完成")),
                success: ok
                    ? (snap.safety === "diagnosis"
                        ? localizeText(lang, "Reconnected. You can continue this remote maintenance task.", "已重新连接。可以继续此远程维护任务。", "已重新連線。可以繼續此遠端維護任務。")
                        : localizeText(lang, "Reconnected. You can continue sending messages in this remote coding session.", "已重新连接。可以继续在本远程编程会话中发送消息。", "已重新連線。可以繼續在本遠端程式工作階段中傳送訊息。"))
                    : "",
                sessionPlan: String(st?.session_plan || prev.sessionPlan || ""),
            }));
            if (reconnectTabIsActive && ok && st?.session_plan) {
                setCodingSessionPlan(String(st.session_plan));
                setCodingSessionPlanDraft(String(st.session_plan));
            }
            if (ok) {
                if (reconnectTabIsActive) requestAnimationFrame(() => inputRef.current?.focus());
                // An IM-started remote task must not send its prompt until the
                // workbench is armed.  Keep the prompt in tab state (rather than
                // an event payload) so automatic and manual reconnect share the
                // same one-shot path and no password ever leaves the browser vault.
                const tabId = reconnectTabId;
                const pendingState = tabId ? getTabState(tabId) : undefined;
                const pendingInitial = pendingState?.pendingRemoteInitialMessage;
                if (tabId && pendingInitial?.text.trim()) {
                    if (preparingProjectTabIdsRef.current.has(tabId)) {
                        pendingRemoteInitialSendRef.current.set(tabId, { text: pendingInitial.text, projectPath });
                    } else {
                        // Clear only once the send handoff has been accepted.
                        // If the UI unmounts or a transient route error occurs,
                        // retaining this state allows a later reconnect to retry
                        // instead of silently losing an IM-started task.
                        void sendMessageForTabRef.current?.(pendingInitial.text, { tabId, project_path: projectPath, ...userTurnDisplayOptions(pendingInitial.text) })
                            .then((sent) => {
                                if (sent === false) return;
                                const current = getTabState(tabId);
                                if (current?.pendingRemoteInitialMessage?.text === pendingInitial.text) {
                                    saveTabState(tabId, { ...current, pendingRemoteInitialMessage: undefined });
                                }
                            })
                            .catch((error) => console.warn("[AIAssistantPanel] pending remote initial send failed", { tabId, projectPath, error }));
                    }
                }
            }
        } catch (err) {
            // autoKey stays set on failure so we do not loop on a bad/stale password.
            remotePasswordBoundIdentityRef.current = remoteSSHPasswordVaultKey(host, user, port);
            const msg = err instanceof Error ? err.message : String(err || "reconnect failed");
            const reconnectTabIsActive = activeTabRef.current.id === reconnectTabId
                && activeTabRef.current.type === "project"
                && activeTabRef.current.projectPath === projectPath;
            if (reconnectTabIsActive) setRemoteReconnect(prev => ({
                ...prev,
                connecting: false,
                error: msg,
                success: "",
                password: prev.password || password,
            }));
        } finally {
            if (remoteReconnectInFlightRef.current === autoKey) remoteReconnectInFlightRef.current = "";
        }
    }, [activeTab?.id, activeTab?.projectPath, activeTab?.type, getTabState, lang, saveTabState]);
    /**
     * On identity-field blur: trim values and recall vault password only when the
     * bound target actually changed — never clobber a password the user is editing
     * for the same host/user/port.
     */
    const hydrateRemoteReconnectIdentity = useCallback(() => {
        const snap = remoteReconnectRef.current;
        const host = snap.host.trim();
        const user = snap.user.trim();
        const port = snap.port > 0 ? snap.port : 22;
        const nextBoundKey = (host && user) ? remoteSSHPasswordVaultKey(host, user, port) : "";
        const boundKey = remotePasswordBoundIdentityRef.current;
        // First commit (bound empty) or real host/user/port switch.
        const targetChanged = !!nextBoundKey && nextBoundKey !== boundKey;
        const remembered = nextBoundKey ? loadRemoteSSHPassword(host, user, port) : "";
        if (targetChanged) {
            remotePasswordBoundIdentityRef.current = nextBoundKey;
            if (remembered) {
                const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
                const nextAutoKey = `${projectPath}|${nextBoundKey}`;
                // New target with a known password may auto once after blur commit.
                if (remoteAutoReconnectKeyRef.current !== nextAutoKey) {
                    remoteAutoReconnectKeyRef.current = "";
                }
            }
        }
        setRemoteReconnect(prev => {
            const nextPassword = targetChanged
                ? (remembered || "")
                : prev.password; // same bound target: keep whatever the user typed
            if (
                prev.host === host
                && prev.user === user
                && prev.port === port
                && prev.password === nextPassword
            ) {
                return prev;
            }
            return {
                ...prev,
                host,
                user,
                port,
                password: nextPassword,
            };
        });
    }, [activeTab?.projectPath, activeTab?.type]);
    // Silent reconnect only with a fully remembered vault password — never mid-typing.
    // Handler is stable (reads remoteReconnectRef), so this does not re-fire on password keystrokes.
    useEffect(() => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        // The reconnect form is project-owned; do not reuse a previous tab's
        // hydrated state during the brief tab-switch render.
        if (remoteReconnectStatusPath !== projectPath) return;
        if (!remoteReconnect.needsReconnect || remoteReconnect.connecting) return;
        const host = remoteReconnect.host.trim();
        const user = remoteReconnect.user.trim();
        const workDir = remoteReconnect.workDir.trim();
        const port = remoteReconnect.port > 0 ? remoteReconnect.port : 22;
        if (!host || !user || !workDir) return;
        // Incident passwords stay explicit even when this host was used for development.
        if (remoteReconnect.safety === "diagnosis") return;
        if (!projectPath) return;
        const autoKey = `${projectPath}|${remoteSSHPasswordVaultKey(host, user, port)}`;
        // Wait until the keyring has confirmed the password. A stale local copy
        // must not open the SSH session ahead of the password that last worked.
        if (remoteSSHPasswordKeyringReady() && remotePasswordHydratedKey !== autoKey) return;
        if (!loadRemoteSSHPassword(host, user, port)) return;
        // Reserve before async so Strict Mode / double-effect cannot start two prepares.
        if (remoteAutoReconnectKeyRef.current === autoKey) return;
        if (remoteReconnectInFlightRef.current === autoKey) return;
        remoteAutoReconnectKeyRef.current = autoKey;
        remotePasswordBoundIdentityRef.current = remoteSSHPasswordVaultKey(host, user, port);
        void handleRemoteCodingReconnect({ auto: true });
    }, [
        remoteReconnect.needsReconnect,
        remoteReconnect.connecting,
        remoteReconnect.host,
        remoteReconnect.user,
        remoteReconnect.workDir,
        remoteReconnect.port,
        remoteReconnect.safety,
        remoteReconnectStatusPath,
        remotePasswordHydratedKey,
        activeTab?.projectPath,
        activeTab?.type,
        handleRemoteCodingReconnect,
    ]);
    const handleSaveCodingSessionPlan = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        const next = codingSessionPlanDraft.trim();
        setCodingSessionPlanSaving(true);
        try {
            await SetCodingWorkbenchSessionPlan(projectPath, next);
            setCodingSessionPlan(next);
            setCodingSessionPlanEditing(false);
            setRemoteReconnect(prev => ({ ...prev, sessionPlan: next }));
        } catch {
            // keep draft open on failure
        } finally {
            setCodingSessionPlanSaving(false);
        }
    }, [activeTab?.projectPath, activeTab?.type, codingSessionPlanDraft]);
    const handleCodingPlanModeChange = useCallback(async (mode: "auto" | "approve" | "off") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        const previous = codingPlanMode;
        setCodingPlanMode(mode);
        try {
            await SetCodingWorkbenchPlanMode(projectPath, mode);
            const saved = await GetCodingWorkbenchPlanMode(projectPath);
            const next = String(saved || "auto").toLowerCase();
            setCodingPlanMode(next === "approve" || next === "off" ? next : "auto");
        } catch {
            setCodingPlanMode(previous);
        }
    }, [activeTab?.projectPath, activeTab?.type, codingPlanMode]);
    // Declared here, ahead of the gate handler: the handler latches the
    // countdown off, and the tick effects further down own the interval.
    const [codingGateCountdownSecs, setCodingGateCountdownSecs] = useState<number | null>(null);
    const codingGateHoldRef = useRef(false);
    const codingGateDecidedRef = useRef(false);
    // Each claim bumps this. A refused send may finish after a newer click
    // (or after the gate closed) and must not release that newer claim.
    const codingGateAttemptRef = useRef(0);
    /** Approve / skip / reject pending multi-step plan via the lifecycle-aware task route. */
    const handleCodingPlanGate = useCallback(async (action: "approve" | "skip" | "reject", ownedAttempt?: number) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        // A refused command is not a decision. Only the attempt that still
        // owns the gate gets the window back; an older failure must not
        // restart the clock over a click that already landed.
        const restorePlanGateClock = (attempt: number) => {
            if (attempt !== codingGateAttemptRef.current) return;
            codingGateDecidedRef.current = false;
            setCodingGateCountdownSecs(CODING_PLAN_GATE_AUTO_APPROVE_SECS);
        };
        const dispatchReady = !!projectPath && canDispatchCodingIntent(resolveCodingTaskPhase({
            agentMode: activeTab?.agentMode,
            preparing: preparingProjectTabIdsRef.current.has(activeTab.id),
            remoteNeedsReconnect: activeTab?.agentMode === "remote_coding_dev" && (
                remoteReconnectStatusPath === projectPath
                    ? remoteReconnect.needsReconnect
                    : !!activeTab.remoteNeedsReconnect
            ),
        }));
        if (!dispatchReady) {
            if (ownedAttempt != null) restorePlanGateClock(ownedAttempt);
            return;
        }
        const cmd = action === "approve" ? "/plan approve" : action === "skip" ? "/plan skip" : "/plan reject";
        // Stop the auto-approve clock before the await. Approve and skip leave
        // the gate open until status catches up; a still-running countdown
        // would send /plan approve on top of this command. A click claims a
        // new attempt so an in-flight auto-fire that later fails cannot
        // release this one. The auto-fire passes the attempt it already claimed.
        const attempt = ownedAttempt ?? (++codingGateAttemptRef.current);
        codingGateDecidedRef.current = true;
        setCodingGateCountdownSecs(null);
        // Optimistic clear for reject; approve/skip keep pending until runner starts.
        if (action === "reject") {
            setCodingPendingApproval(false);
            setCodingPendingPlanEditing(false);
        }
        let accepted = false;
        // A refused command reopens the window only after this attempt has
        // finished looking. Reopening before the status read lets the interval
        // fire another approve while this one is still in flight. The attempt
        // token drops the reopen when a newer click, or the gate closing,
        // already owns the clock.
        const reopenIfRefused = (attempt: number) => {
            if (!accepted) restorePlanGateClock(attempt);
        };
        try {
            // Persist in-progress edits before approve so runner uses latest plan.
            // Skip discards multi-step plan — no need to rewrite pending steps.
            if (action === "approve" && codingPendingPlanEditing && codingPendingPlanDraft.trim()) {
                try {
                    const updated = await UpdateCodingWorkbenchPendingPlan(projectPath, codingPendingPlanDraft.trim());
                    if (updated?.markdown) {
                        setCodingExecutionPlan(String(updated.markdown));
                    }
                    setCodingPendingPlanEditing(false);
                } catch { /* keep draft; still attempt gate action */ }
            }
            // A newer click during the plan save owns the gate. This attempt
            // must not send a second /plan command on top of it.
            if (attempt !== codingGateAttemptRef.current) return;
            const sent = await sendMessageForTabRef.current?.(cmd, {
                tabId: activeTab.id,
                project_path: projectPath,
                // "/plan approve" is the host's command, not something the
                // person typed. It must not become the goal of the round it
                // opens — the goal stays the request the plan came from.
                hostAuthored: true,
            });
            // false (lease, history clear, ACP) and a missing sender both mean
            // the plan command never started. Falling through still reads
            // status, so a rejected-looking gate is put back if the server
            // still has the plan.
            accepted = sent === true;
            // Refresh sticky status (pending flag + steps). Drop the result
            // when a live steps snapshot arrived while the read was in flight:
            // that snapshot is the confirmed plan, and this read can still be
            // the pre-confirm copy.
            const epoch = codingWorkbenchTurnEpochRef.current;
            const stepsGen = codingWorkbenchStepsGenRef.current;
            const checklistOwnerAtPoll = codingChecklistOwnerRef.current;
            const st = await GetCodingWorkbenchStatus(projectPath);
            if (isCodingWorkbenchHydrationSuppressed(projectPath) || epoch !== codingWorkbenchTurnEpochRef.current) {
                reopenIfRefused(attempt);
                return;
            }
            if (checklistOwnerAtPoll !== codingChecklistOwnerRef.current) {
                reopenIfRefused(attempt);
                return;
            }
            if (stepsGen !== codingWorkbenchStepsGenRef.current) {
                reopenIfRefused(attempt);
                return;
            }
            const incomingSteps = codingWorkbenchStepsFromPayload(st?.step_statuses);
            if (!rememberCodingSteps(incomingSteps, st?.steps_revision)) {
                reopenIfRefused(attempt);
                return;
            }
            setCodingPendingApproval(!!st?.pending_approval);
            setCodingStepStatuses(incomingSteps);
            setCodingExecutionStatus(codingSharedExecutionStatus(st));
            setCodingExecutionPlan(String(st?.execution_plan || "").trim());
            setCodingRequirementRestatement(String(st?.requirement_restatement || "").trim());
            // A cleared plan closes the gate, and that close drops this claim.
            // Reopening here would flash a fresh window onto a plan that is gone.
            if (st?.pending_approval) reopenIfRefused(attempt);
        } catch {
            // Re-sync pending if reject optimistic clear failed. Skip when a
            // newer steps snapshot already replaced this read.
            try {
                const stepsGen = codingWorkbenchStepsGenRef.current;
                const st = await GetCodingWorkbenchStatus(projectPath);
                if (stepsGen !== codingWorkbenchStepsGenRef.current) {
                    reopenIfRefused(attempt);
                    return;
                }
                const incomingSteps = codingWorkbenchStepsFromPayload(st?.step_statuses);
                if (!rememberCodingSteps(incomingSteps, st?.steps_revision)) {
                    reopenIfRefused(attempt);
                    return;
                }
                setCodingPendingApproval(!!st?.pending_approval);
                setCodingStepStatuses(incomingSteps);
                setCodingExecutionStatus(codingSharedExecutionStatus(st));
                if (st?.pending_approval) reopenIfRefused(attempt);
            } catch {
                reopenIfRefused(attempt);
            }
        }
    }, [activeTab?.agentMode, activeTab?.id, activeTab?.projectPath, activeTab?.remoteNeedsReconnect, activeTab?.type, codingPendingPlanEditing, codingPendingPlanDraft, remoteReconnect.needsReconnect, remoteReconnectStatusPath]);
    const handleSavePendingPlanEdit = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        const md = codingPendingPlanDraft.trim();
        if (!md) return;
        setCodingPendingPlanSaving(true);
        try {
            const updated = await UpdateCodingWorkbenchPendingPlan(projectPath, md);
            setCodingExecutionPlan(String(updated?.markdown || md));
            setCodingPendingPlanDraft(String(updated?.markdown || md));
            setCodingPendingPlanEditing(false);
            const stepsGen = codingWorkbenchStepsGenRef.current;
            const st = await GetCodingWorkbenchStatus(projectPath);
            if (stepsGen !== codingWorkbenchStepsGenRef.current) return;
            const incomingSteps = codingWorkbenchStepsFromPayload(st?.step_statuses);
            if (!rememberCodingSteps(incomingSteps, st?.steps_revision)) return;
            setCodingStepStatuses(incomingSteps);
            setCodingExecutionStatus(codingSharedExecutionStatus(st));
            setCodingPendingApproval(!!st?.pending_approval);
        } catch { /* keep editor open */ }
        finally { setCodingPendingPlanSaving(false); }
    }, [activeTab?.projectPath, activeTab?.type, codingPendingPlanDraft]);
    const handleCodingWorktreeModeChange = useCallback(async (mode: "auto" | "always" | "off") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        const previous = codingWorktreeMode;
        setCodingWorktreeMode(mode);
        try {
            await SetCodingWorkbenchWorktreeMode(projectPath, mode);
            const saved = await GetCodingWorkbenchWorktreeMode(projectPath);
            const next = String(saved || "auto").toLowerCase();
            setCodingWorktreeMode(next === "always" || next === "off" ? next : "auto");
        } catch {
            setCodingWorktreeMode(previous);
        }
    }, [activeTab?.projectPath, activeTab?.type, codingWorktreeMode]);
    const handleCodingRoutePrefChange = useCallback(async (pref: "auto" | "primary" | "reasoning" | "vision") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        const previous = codingRoutePref;
        setCodingRoutePref(pref);
        try {
            await SetCodingWorkbenchRoutePref(projectPath, pref);
            const saved = await GetCodingWorkbenchRoutePref(projectPath);
            const next = String(saved || "auto").toLowerCase();
            setCodingRoutePref(next === "primary" || next === "reasoning" || next === "vision" ? next : "auto");
        } catch {
            setCodingRoutePref(previous);
        }
    }, [activeTab?.projectPath, activeTab?.type, codingRoutePref]);
    const refreshCodingConflicts = useCallback(async (): Promise<Array<{ id: string; step_index?: number; path?: string; kind?: string; files?: string[] }>> => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return [];
        try {
            const list = await ListCodingWorkbenchConflicts(projectPath);
            const mapped = Array.isArray(list) ? list.map((c: any) => ({
                id: String(c.id || ""),
                step_index: Number(c.step_index) || 0,
                path: String(c.path || ""),
                kind: String(c.kind || ""),
                files: Array.isArray(c.files) ? c.files.map(String) : [],
            })) : [];
            setCodingConflicts(mapped);
            setCodingConflictCount(mapped.length);
            return mapped;
        } catch {
            return [];
        }
    }, [activeTab?.projectPath, activeTab?.type]);
    const persistCodingConflictUIState = useCallback((activeId: string, selected: string[], focusFile: string) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        codingConflictSelectedRef.current = selected;
        codingConflictFocusFileRef.current = focusFile;
        if (codingConflictUIPersistTimer.current) {
            clearTimeout(codingConflictUIPersistTimer.current);
        }
        codingConflictUIPersistTimer.current = setTimeout(() => {
            void SetCodingWorkbenchConflictUIState(projectPath, activeId, focusFile, selected.join(",")).catch(() => { /* ignore */ });
        }, 300);
    }, [activeTab?.projectPath, activeTab?.type]);
    const openCodingConflict = useCallback(async (id: string, opts?: { keepSelection?: boolean; focusFile?: string }) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id) return;
        setCodingConflictActiveId(id);
        setCodingConflictOpen(true);
        const selected = opts?.keepSelection ? codingConflictSelectedRef.current : [];
        if (!opts?.keepSelection) {
            setCodingConflictSelected([]);
            codingConflictSelectedRef.current = [];
        }
        const focus = String(opts?.focusFile || codingConflictFocusFileRef.current || "").trim();
        if (focus) {
            setCodingConflictFocusFile(focus);
            codingConflictFocusFileRef.current = focus;
        }
        try {
            const diffs = await GetCodingWorkbenchConflictDiffs(projectPath, id);
            setCodingConflictDiffs(Array.isArray(diffs) ? diffs.map((d: any) => ({
                path: String(d.path || ""),
                status: String(d.status || ""),
                unified: String(d.unified || ""),
                three_way: String(d.three_way || ""),
                base_head: String(d.base_head || ""),
            })) : []);
        } catch {
            setCodingConflictDiffs([]);
        }
        persistCodingConflictUIState(id, selected, focus);
    }, [activeTab?.projectPath, activeTab?.type, persistCodingConflictUIState]);
    const toggleCodingConflictFile = useCallback((path: string) => {
        setCodingConflictSelected((prev) => {
            const next = prev.includes(path) ? prev.filter((p) => p !== path) : [...prev, path];
            codingConflictSelectedRef.current = next;
            persistCodingConflictUIState(codingConflictActiveId, next, codingConflictFocusFileRef.current);
            return next;
        });
    }, [codingConflictActiveId, persistCodingConflictUIState]);
    const loadCodingConflictPreview = useCallback(async (filePath: string, side: "main" | "theirs" | "base") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !codingConflictActiveId || !filePath) return;
        setCodingConflictFocusFile(filePath);
        codingConflictFocusFileRef.current = filePath;
        setCodingConflictPreviewSide(side);
        persistCodingConflictUIState(codingConflictActiveId, codingConflictSelectedRef.current, filePath);
        try {
            const prev = await GetCodingWorkbenchConflictFilePreview(projectPath, codingConflictActiveId, filePath, side);
            const content = String(prev?.content || "");
            setCodingConflictPreview({
                side: String(prev?.side || side),
                path: String(prev?.path || filePath),
                content,
                truncated: !!prev?.truncated,
                missing: !!prev?.missing,
            });
            setCodingConflictEditDraft(prev?.missing ? "" : content);
            try {
                const triple = await GetCodingWorkbenchConflictFileTriple(projectPath, codingConflictActiveId, filePath);
                setCodingConflictTriple({
                    main: { content: String(triple?.main?.content || ""), missing: !!triple?.main?.missing },
                    theirs: { content: String(triple?.theirs?.content || ""), missing: !!triple?.theirs?.missing },
                    base: { content: String(triple?.base?.content || ""), missing: !!triple?.base?.missing },
                });
                codingConflictTripleScrollLock.current = false;
            } catch {
                setCodingConflictTriple(null);
            }
        } catch {
            setCodingConflictPreview({ side, path: filePath, content: "", missing: true });
            setCodingConflictEditDraft("");
            setCodingConflictTriple(null);
        }
    }, [activeTab?.projectPath, activeTab?.type, codingConflictActiveId, persistCodingConflictUIState]);
    const syncCodingConflictTripleScroll = useCallback((source: "base" | "main" | "theirs", scrollTop: number, scrollLeft: number) => {
        if (codingConflictTripleScrollLock.current) return;
        codingConflictTripleScrollLock.current = true;
        const refs = codingConflictTripleScrollRefs.current;
        (["base", "main", "theirs"] as const).forEach((key) => {
            if (key === source) return;
            const el = refs[key];
            if (!el) return;
            if (el.scrollTop !== scrollTop) el.scrollTop = scrollTop;
            if (el.scrollLeft !== scrollLeft) el.scrollLeft = scrollLeft;
        });
        requestAnimationFrame(() => {
            codingConflictTripleScrollLock.current = false;
        });
    }, []);
    const handleExportConflictLog = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        try {
            await ExportCodingWorkbenchConflictLog(projectPath);
            const st = await GetCodingWorkbenchStatus(projectPath);
            setCodingConflictLog(Array.isArray(st?.conflict_log) ? st.conflict_log.map(String).slice(-8) : []);
        } catch {
            /* empty log or backend error */
        }
    }, [activeTab?.projectPath, activeTab?.type]);
    const clearLocalConflictPanelState = useCallback((opts?: { close?: boolean; keepActiveId?: string }) => {
        setCodingConflictSelected([]);
        codingConflictSelectedRef.current = [];
        setCodingConflictPreview(null);
        setCodingConflictEditDraft("");
        setCodingConflictTriple(null);
        setCodingConflictFocusFile("");
        codingConflictFocusFileRef.current = "";
        setCodingConflictDiffs([]);
        if (opts?.close) {
            setCodingConflictActiveId("");
            setCodingConflictOpen(false);
        } else if (opts?.keepActiveId) {
            setCodingConflictActiveId(opts.keepActiveId);
        }
    }, []);
    const closeCodingConflictSidePanel = useCallback(() => {
        // Keep list/log; only hide the side pane so reopening is instant.
        setCodingConflictOpen(false);
    }, []);
    const handleWriteConflictEdit = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !codingConflictActiveId || !codingConflictFocusFile) return;
        const activeId = codingConflictActiveId;
        setCodingConflictBusy(true);
        try {
            await WriteCodingWorkbenchConflictFileContent(projectPath, activeId, codingConflictFocusFile, codingConflictEditDraft);
            clearLocalConflictPanelState();
            await refreshCodingConflicts();
            const list = await ListCodingWorkbenchConflicts(projectPath);
            const stillThere = Array.isArray(list) && list.some((c: any) => String(c.id || "") === activeId);
            if (stillThere) {
                await openCodingConflict(activeId, { keepSelection: false });
            } else {
                clearLocalConflictPanelState({ close: true });
            }
            // Refresh status for conflict log strip.
            try {
                const st = await GetCodingWorkbenchStatus(projectPath);
                setCodingConflictLog(Array.isArray(st?.conflict_log) ? st.conflict_log.map(String).slice(-8) : []);
            } catch { /* ignore */ }
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, codingConflictActiveId, codingConflictFocusFile, codingConflictEditDraft, refreshCodingConflicts, openCodingConflict, clearLocalConflictPanelState]);
    const handleResolveSelectedConflictFiles = useCallback(async (action: "adopt" | "keep" | "base") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !codingConflictActiveId || codingConflictSelected.length === 0) return;
        const activeId = codingConflictActiveId;
        setCodingConflictBusy(true);
        try {
            await ResolveCodingWorkbenchConflict(projectPath, activeId, action, codingConflictSelected.join(","));
            clearLocalConflictPanelState();
            await refreshCodingConflicts();
            const list = await ListCodingWorkbenchConflicts(projectPath);
            const stillThere = Array.isArray(list) && list.some((c: any) => String(c.id || "") === activeId);
            if (stillThere) {
                await openCodingConflict(activeId, { keepSelection: false });
            } else {
                clearLocalConflictPanelState({ close: true });
            }
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, codingConflictActiveId, codingConflictSelected, refreshCodingConflicts, openCodingConflict, clearLocalConflictPanelState]);
    const handleApplyPreviewSide = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !codingConflictActiveId || !codingConflictFocusFile) return;
        const activeId = codingConflictActiveId;
        setCodingConflictBusy(true);
        try {
            await ApplyCodingWorkbenchConflictPreviewSide(projectPath, activeId, codingConflictFocusFile, codingConflictPreviewSide);
            clearLocalConflictPanelState();
            await refreshCodingConflicts();
            const list = await ListCodingWorkbenchConflicts(projectPath);
            const stillThere = Array.isArray(list) && list.some((c: any) => String(c.id || "") === activeId);
            if (stillThere) {
                await openCodingConflict(activeId, { keepSelection: false });
            } else {
                clearLocalConflictPanelState({ close: true });
            }
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, codingConflictActiveId, codingConflictFocusFile, codingConflictPreviewSide, refreshCodingConflicts, openCodingConflict, clearLocalConflictPanelState]);
    const handleOpenConflictFile = useCallback(async (filePath: string, side: "main" | "theirs") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !codingConflictActiveId || !filePath) return;
        try {
            await OpenCodingWorkbenchConflictFile(projectPath, codingConflictActiveId, filePath, side);
        } catch { /* ignore */ }
    }, [activeTab?.projectPath, activeTab?.type, codingConflictActiveId]);
    const handleAdoptConflict = useCallback(async (id: string, filesCSV = "") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id) return;
        setCodingConflictBusy(true);
        try {
            await AdoptCodingWorkbenchConflict(projectPath, id, filesCSV);
            await refreshCodingConflicts();
            if (!filesCSV) {
                clearLocalConflictPanelState({ close: true });
            } else {
                clearLocalConflictPanelState();
                const list = await ListCodingWorkbenchConflicts(projectPath);
                const stillThere = Array.isArray(list) && list.some((c: any) => String(c.id || "") === id);
                if (stillThere) {
                    await openCodingConflict(id, { keepSelection: false });
                } else {
                    clearLocalConflictPanelState({ close: true });
                }
            }
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingConflicts, clearLocalConflictPanelState, openCodingConflict]);
    const handleDiscardConflict = useCallback(async (id: string) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id) return;
        setCodingConflictBusy(true);
        try {
            await DiscardCodingWorkbenchConflict(projectPath, id);
            await refreshCodingConflicts();
            if (codingConflictActiveId === id) {
                clearLocalConflictPanelState({ close: true });
            }
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingConflicts, codingConflictActiveId, clearLocalConflictPanelState]);
    const handleDiscardAllConflicts = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        setCodingConflictBusy(true);
        try {
            await DiscardAllCodingWorkbenchConflicts(projectPath);
            await refreshCodingConflicts();
            clearLocalConflictPanelState({ close: true });
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingConflicts, clearLocalConflictPanelState]);
    const refreshCodingWorkbenchStatusFields = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        try {
            const epoch = codingWorkbenchTurnEpochRef.current;
            const stepsGen = codingWorkbenchStepsGenRef.current;
            const checklistOwnerAtPoll = codingChecklistOwnerRef.current;
            const st = await GetCodingWorkbenchStatus(projectPath);
            if (!st || isCodingWorkbenchHydrationSuppressed(projectPath) || epoch !== codingWorkbenchTurnEpochRef.current) return;
            if (checklistOwnerAtPoll !== codingChecklistOwnerRef.current) return;
            const incomingSteps = codingWorkbenchStepsFromPayload(st.step_statuses);
            const liveSteps = stepsGen === codingWorkbenchStepsGenRef.current && rememberCodingSteps(incomingSteps, st.steps_revision);
            setCodingSessionPlan(String(st.session_plan || "").trim());
            applyCodingReviewSnapshot(st);
            if (liveSteps) {
                setCodingExecutionPlan(String(st.execution_plan || "").trim());
                setCodingRequirementRestatement(String(st.requirement_restatement || "").trim());
            }
            setCodingCheckpointLabel(String(st.checkpoint_label || "").trim());
            setCodingCheckpointFiles(Array.isArray(st.checkpoint_files) ? st.checkpoint_files.map(String) : []);
            setCodingCheckpointSnapshots(Number(st.checkpoint_snapshots) || 0);
            setCodingCheckpointHistory(Array.isArray(st.checkpoint_history) ? st.checkpoint_history.map((e: any) => ({
                label: String(e.label || ""),
                summary: String(e.summary || ""),
                snapshot_count: Number(e.snapshot_count) || 0,
                current: !!e.current,
                created_at: Number(e.created_at) || 0,
            })).filter((e: { label: string }) => !!e.label) : []);
            setCodingBackgroundVerify(String(st.background_verify || "").trim());
            if (st.hooks_active) {
                setCodingHooksInfo({
                    active: true,
                    phases: Array.isArray(st.hooks_phases) ? st.hooks_phases.map(String) : [],
                    count: Number(st.hooks_command_count) || 0,
                    failOnError: !!st.hooks_fail_on_error,
                });
            } else {
                setCodingHooksInfo(null);
            }
            if (liveSteps) {
                const pending = !!st.pending_approval;
                setCodingPendingApproval(pending);
                if (!pending) {
                    setCodingPendingPlanEditing(false);
                }
                setCodingStepStatuses(incomingSteps);
                setCodingExecutionStatus(codingSharedExecutionStatus(st));
            }
        } catch { /* ignore */ }
    }, [activeTab?.projectPath, activeTab?.type]);
    const handleSaveCodingCheckpoint = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        setCodingCheckpointBusy(true);
        try {
            const label = await SaveCodingWorkbenchCheckpoint(projectPath, "");
            setCodingCheckpointLabel(String(label || "").trim());
            await refreshCodingWorkbenchStatusFields();
        } catch { /* ignore */ }
        finally { setCodingCheckpointBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingWorkbenchStatusFields]);
    const handleRestoreCodingCheckpoint = useCallback(async (withFiles = false, label = "") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        setCodingCheckpointBusy(true);
        try {
            if (label) {
                await RestoreCodingWorkbenchCheckpointByLabel(projectPath, label, withFiles);
            } else {
                await RestoreCodingWorkbenchCheckpointEx(projectPath, withFiles);
            }
            await refreshCodingWorkbenchStatusFields();
            // Refresh list if history present.
            try {
                const list = await ListCodingWorkbenchCheckpoints(projectPath);
                setCodingCheckpointHistory(Array.isArray(list) ? list.map((e: any) => ({
                    label: String(e.label || ""),
                    summary: String(e.summary || ""),
                    snapshot_count: Number(e.snapshot_count) || 0,
                    current: !!e.current,
                    created_at: Number(e.created_at) || 0,
                })).filter((e: { label: string }) => !!e.label) : []);
            } catch { /* ignore */ }
        } catch { /* ignore */ }
        finally { setCodingCheckpointBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingWorkbenchStatusFields]);
    const handleKeepMainConflictFile = useCallback(async (id: string, filePath: string) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id || !filePath) return;
        setCodingConflictBusy(true);
        try {
            await KeepMainCodingWorkbenchConflict(projectPath, id, filePath);
            await refreshCodingConflicts();
            await openCodingConflict(id);
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingConflicts, openCodingConflict]);
    const handleAdoptBaseConflictFile = useCallback(async (id: string, filePath: string) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id || !filePath) return;
        setCodingConflictBusy(true);
        try {
            await AdoptBaseCodingWorkbenchConflict(projectPath, id, filePath);
            await refreshCodingConflicts();
            await openCodingConflict(id);
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingConflicts, openCodingConflict]);
    /** After a whole-conflict resolve: refresh list, clear active diffs, close side panel if none left. */
    const finalizeWholeConflictResolve = useCallback(async () => {
        const remaining = await refreshCodingConflicts();
        setCodingConflictDiffs([]);
        setCodingConflictActiveId("");
        setCodingConflictSelected([]);
        codingConflictSelectedRef.current = [];
        setCodingConflictPreview(null);
        setCodingConflictEditDraft("");
        setCodingConflictTriple(null);
        setCodingConflictFocusFile("");
        codingConflictFocusFileRef.current = "";
        if (remaining.length === 0) {
            clearLocalConflictPanelState({ close: true });
        }
        // remaining > 0: auto-open effect loads the next conflict when activeId is empty.
    }, [refreshCodingConflicts, clearLocalConflictPanelState]);
    const handleKeepMainConflictAll = useCallback(async (id: string) => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id) return;
        setCodingConflictBusy(true);
        try {
            // Empty filesCSV = keep main for all remaining files (discard isolation).
            await KeepMainCodingWorkbenchConflict(projectPath, id, "");
            await finalizeWholeConflictResolve();
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, finalizeWholeConflictResolve]);
    const handleResolveConflictBatch = useCallback(async (id: string, action: "adopt" | "keep" | "base") => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath || !id) return;
        setCodingConflictBusy(true);
        try {
            await ResolveCodingWorkbenchConflict(projectPath, id, action, "");
            await finalizeWholeConflictResolve();
        } catch { /* ignore */ }
        finally { setCodingConflictBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, finalizeWholeConflictResolve]);
    const refreshCodingSidecarStats = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        try {
            const st = await GetCodingWorkbenchCheckpointSidecarStats(projectPath);
            if (st && (Number(st.total_bytes) > 0 || Number(st.max_bytes) > 0 || Number(st.dir_count) > 0)) {
                setCodingSidecarStats({
                    total_bytes: Number(st.total_bytes) || 0,
                    max_bytes: Number(st.max_bytes) || 0,
                    usage_ratio: Number(st.usage_ratio) || 0,
                    dir_count: Number(st.dir_count) || 0,
                    user_bytes: Number(st.user_bytes) || 0,
                });
            } else {
                setCodingSidecarStats(st ? {
                    total_bytes: Number(st.total_bytes) || 0,
                    max_bytes: Number(st.max_bytes) || 0,
                    usage_ratio: Number(st.usage_ratio) || 0,
                    dir_count: Number(st.dir_count) || 0,
                    user_bytes: Number(st.user_bytes) || 0,
                } : null);
            }
        } catch { /* ignore */ }
    }, [activeTab?.projectPath, activeTab?.type]);
    const handlePruneCheckpoints = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        setCodingCheckpointBusy(true);
        try {
            await PruneCodingWorkbenchCheckpoints(projectPath);
            await refreshCodingWorkbenchStatusFields();
            await refreshCodingSidecarStats();
        } catch { /* ignore */ }
        finally { setCodingCheckpointBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type, refreshCodingWorkbenchStatusFields, refreshCodingSidecarStats]);
    const handleRunCodingBgVerify = useCallback(async () => {
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        if (!projectPath) return;
        setCodingBgVerifyBusy(true);
        try {
            await RunCodingWorkbenchBackgroundVerify(projectPath);
            setCodingBackgroundVerify("后台验证运行中…");
            // Poll a few times for completion.
            for (let i = 0; i < 8; i++) {
                await new Promise((r) => setTimeout(r, 1500));
                const st = await GetCodingWorkbenchStatus(projectPath);
                const sum = String(st?.background_verify || "").trim();
                if (sum && sum !== "后台验证运行中…") {
                    setCodingBackgroundVerify(sum);
                    break;
                }
                if (sum) setCodingBackgroundVerify(sum);
            }
        } catch { /* ignore */ }
        finally { setCodingBgVerifyBusy(false); }
    }, [activeTab?.projectPath, activeTab?.type]);
    // Filled after displayMessages is computed; used by "extract plan from chat".
    const displayMessagesForPlanRef = useRef<Array<{ role?: string; content?: string }>>([]);
    const handleExtractCodingSessionPlan = useCallback(() => {
        const suggested = suggestSessionPlanFromMessages(displayMessagesForPlanRef.current);
        if (!suggested) {
            setCodingSessionPlanEditing(true);
            setCodingSessionPlanDraft(codingSessionPlan || "");
            return;
        }
        setCodingSessionPlanDraft(suggested);
        setCodingSessionPlanEditing(true);
    }, [codingSessionPlan]);
    const handlePermissionModeChange = useCallback(async (mode: AssistantPermissionMode) => {
        const previous = permissionMode;
        const previousAllowed = taskCommandAllowed;
        const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
        const pureCoding = activeTab?.agentMode === "coding_dev" || activeTab?.agentMode === "remote_coding_dev";
        if (pureCoding && projectPath) {
            const next = mode === "full" || mode === "workspace" ? mode : "request";
            if (next === previous && next !== "request") {
                setPermissionModeProject(projectPath);
                return;
            }
            setPermissionMode(next);
            setPermissionModeProject(projectPath);
            const dropCommandGrant = next === "request" || previous === "full";
            if (dropCommandGrant) {
                taskCommandGrantEpochRef.current += 1;
                setTaskCommandAllowed(false);
            }
            try {
                // Await sticky/global write so the next pure-coding turn sees full
                // control immediately (no race with rapid send after mode change).
                await SetCodingWorkbenchPermission(projectPath, next);
                const saved = await GetCodingWorkbenchPermission(projectPath);
                // A tab switch while this save is in flight must not paint the
                // previous task's tier or 以后允许 hint onto the task now on screen.
                if (!commandGrantAppliesToVisibleTab(projectPath, visibleCodingProjectRef.current)) return;
                if (saved === "full" || saved === "workspace" || saved === "request") {
                    setPermissionMode(saved);
                }
            } catch {
                if (commandGrantAppliesToVisibleTab(projectPath, visibleCodingProjectRef.current)) {
                    setPermissionMode(previous);
                    setTaskCommandAllowed(previousAllowed);
                }
            }
            return;
        }
        const next = mode === "full" ? "full" : "request";
        setPermissionMode(next);
        try {
            const saved = await PatchConfigFields({ subagent_full_access: next === "full" });
            if (!pureCodingTabRef.current) {
                setPermissionMode(saved?.subagent_full_access === true ? "full" : "request");
            }
        } catch {
            if (!pureCodingTabRef.current) {
                setPermissionMode(previous);
            }
        }
    }, [permissionMode, taskCommandAllowed, activeTab?.agentMode, activeTab?.projectPath, activeTab?.type]);
    activeTabIdForRecRef.current = activeTab?.id || "local";
    const activateTabRef = useRef(activateTab);
    activateTabRef.current = activateTab;
    const { workflowStartingLabel, setWorkflowStartingLabel } = useWorkflowStartingLabel(activateTabRef);
    const [renameGroupTargetTabId, setRenameGroupTargetTabId] = useState<string | null>(null);
    const [renameGroupValue, setRenameGroupValue] = useState("");
    const [renameGroupError, setRenameGroupError] = useState("");
    const [renameGroupSaving, setRenameGroupSaving] = useState(false);
    const renameGroupTargetTab = renameGroupTargetTabId ? tabState.tabs.find(tab => tab.id === renameGroupTargetTabId && tab.type === "group" && !tab.readOnly) : undefined;
    const openRenameGroupDialog = useCallback((tab: typeof tabState.tabs[number]) => {
        if (tab.type !== "group" || tab.readOnly) return;
        setRenameGroupTargetTabId(tab.id);
        setRenameGroupValue(getAITabDisplayTitle(tab, lang));
        setRenameGroupError("");
    }, [lang]);
    const closeRenameGroupDialog = useCallback(() => {
        setRenameGroupTargetTabId(null);
        setRenameGroupValue("");
        setRenameGroupError("");
        setRenameGroupSaving(false);
    }, []);
    useEffect(() => {
        if (!panelActive) closeRenameGroupDialog();
    }, [closeRenameGroupDialog, panelActive]);
    const submitRenameGroupDialog = useCallback(async () => {
        if (!renameGroupTargetTab || renameGroupSaving) return;
        const title = renameGroupValue.trim();
        if (!title) {
            setRenameGroupError(localizeText(lang, "Group name cannot be empty", "群名不能为空", "群名不能為空"));
            return;
        }
        if (title.length > 60) {
            setRenameGroupError(localizeText(lang, "Group name must be 60 characters or fewer", "群名不能超过 60 个字符", "群名不能超過 60 個字元"));
            return;
        }
        setRenameGroupSaving(true);
        try {
            if (renameGroupTargetTab.discussionId) {
                await GroupDiscussionRenameConsultation(renameGroupTargetTab.discussionId, title);
            }
            renameGroupTab(renameGroupTargetTab.id, title);
            closeRenameGroupDialog();
        } catch (error) {
            setRenameGroupSaving(false);
            setRenameGroupError(error instanceof Error ? error.message : String(error || localizeText(lang, "Failed to rename group", "修改群名失败", "修改群名失敗")));
        }
    }, [closeRenameGroupDialog, lang, renameGroupSaving, renameGroupTab, renameGroupTargetTab, renameGroupValue]);
    const clearedProjectTabIdsRef = useRef<Set<string>>(new Set());
    /** Turns older than this floor belong to a previous task of the same expert. */
    const sessionFloorByTabIdRef = useRef<Map<string, number>>(new Map());
    /** Reset floor per expert, recorded before the new task's tab is created. */
    const freshExpertFloorRef = useRef<Map<string, number>>(new Map());
    const sessionFloorFor = (tabId: string, tabFloor?: number) => {
        const stored = Number(tabFloor || 0);
        const live = sessionFloorByTabIdRef.current.get(tabId) || 0;
        return Math.max(Number.isFinite(stored) ? stored : 0, live);
    };
    /**
     * Clear and send both mutate the same backend session memory. A new prompt
     * must wait for an in-progress clear rather than racing it and being erased.
     */
    const sessionHistoryClearPromisesRef = useRef<Map<string, Promise<boolean>>>(new Map());
    /**
     * A rejected backend clear must remain visible after its promise settles.
     * Otherwise the next send can silently reuse the old server-side context.
     */
    const failedSessionHistoryClearRef = useRef<Set<string>>(new Set());
    const ensureProjectSessionHistoryCleared = useCallback((rawSessionKey: string): Promise<boolean> => {
        const sessionKey = rawSessionKey.trim();
        if (!sessionKey) return Promise.resolve(false);
        const inFlight = sessionHistoryClearPromisesRef.current.get(sessionKey);
        if (inFlight) return inFlight;
        const clearPromise = ClearAIAssistantHistoryForSession(sessionKey)
            .then(() => {
                failedSessionHistoryClearRef.current.delete(sessionKey);
                return true;
            })
            .catch((error) => {
                // Keep a durable failure marker after this promise is removed.
                // The next send will retry the clear instead of using old context.
                failedSessionHistoryClearRef.current.add(sessionKey);
                console.warn("[AIAssistantPanel] failed to clear project history", { sessionKey, error });
                return false;
            });
        sessionHistoryClearPromisesRef.current.set(sessionKey, clearPromise);
        void clearPromise.finally(() => {
            if (sessionHistoryClearPromisesRef.current.get(sessionKey) === clearPromise) {
                sessionHistoryClearPromisesRef.current.delete(sessionKey);
            }
        });
        return clearPromise;
    }, []);
    const resetCodingWorkbenchTurnUI = useCallback((projectPath: string) => {
        codingWorkbenchIgnoreProjectRef.current = normalizeProjectSessionPath(projectPath);
        codingWorkbenchTurnEpochRef.current += 1;
        setCodingExecutionPlan("");
        setCodingRequirementRestatement("");
        setCodingPendingApproval(false);
        setCodingPendingPlanEditing(false);
        setCodingPendingPlanDraft("");
        codingStepsClockRef.current = { seq: 0, unix: 0, started: false };
        setCodingStepStatuses([]);
        setCodingExecutionStatus("");
        setCodingContextUsedTokens(0);
        setCodingContextMaxTokens(0);
        resetContextWindowUsage(projectSessionKey(projectPath));
        resetLastTurnUsage(projectSessionKey(projectPath));
    }, [resetContextWindowUsage, resetLastTurnUsage]);
    const projectStreamHistoryRef = useRef<{ tabId: string; messages: ChatMessage[] } | null>(null);
    // Per-tab merge memo for the live-history sync effect. Streaming token
    // deltas usually replace only the last live row, so the effect can patch
    // that row in the last merged transcript instead of re-merging the whole
    // conversation every token. committed=false means the tab cache advanced
    // on the stream ref while the persisted tab state intentionally did not.
    const projectHistoryMergeCacheRef = useRef<Map<string, {
        sessionKey: string;
        floor: number;
        history: ChatMessage[] | null;
        live: ChatMessage[];
        merged: ChatMessage[];
        tailIndex: number;
        committed: boolean;
    }>>(new Map());
    const activeSessionStreamingRef = useRef(false);
    const clearActiveHistory = useCallback(async () => {
        // Close all right-side preview panels (workflow doc, code preview, agent view)
        closeAllPreviewPanelsRef.current?.();
        // Clear any pending skill recording card
        setSkillRecordingCard(null);
        if (activeTab.type === "project") {
            // Transcript and the coding plan checklist are separate React
            // trees; backend /clear already drops sticky workbench memory.
            // Match the exact key the meter reads: a project task owned by an
            // expert uses an expert task session, not the bare project key.
            const clearedSessionKey = activeTab.sessionKey || expertSessionForProjectTask(taskListProp, activeTab.projectPath) || projectSessionKey(activeTab.projectPath || "");
            const projectContextKey = projectSessionKey(activeTab.projectPath || "");
            resetContextWindowUsage(clearedSessionKey);
            resetLastTurnUsage(clearedSessionKey);
            if (projectContextKey && projectContextKey !== clearedSessionKey) {
                resetContextWindowUsage(projectContextKey);
                resetLastTurnUsage(projectContextKey);
            }
            if (activeTab.agentMode === "coding_dev" || activeTab.agentMode === "remote_coding_dev") {
                resetCodingWorkbenchTurnUI(activeTab.projectPath || "");
            }
            // Clear frontend state first so the welcome view appears immediately.
            clearTabConversation(activeTab.id);
            projectStreamHistoryRef.current = null; setProjectTabMessages([]);
            clearedProjectTabIdsRef.current.add(activeTab.id);
            projectConversationHydrationGenerationByTabIdRef.current.set(
                activeTab.id,
                (projectConversationHydrationGenerationByTabIdRef.current.get(activeTab.id) || 0) + 1,
            );
            projectConversationHydrationByTabIdRef.current.delete(activeTab.id);
            latestProjectCloseSnapshotRef.current = {
                tabId: activeTab.id,
                projectPath: activeTab.projectPath,
                messages: [],
                inputText: "",
                scrollTop: 0,
            };
            // Clear preparing state if tab was in context-restore phase.
            preparingProjectTabIdsRef.current.delete(activeTab.id);
            setPreparingProjectTabIds(prev => {
                if (!prev.has(activeTab.id)) return prev;
                const next = new Set(prev);
                next.delete(activeTab.id);
                return next;
            });
            // Clear any in-flight round tracking for this tab so displayMessages'
            // roundMessages path doesn't pull stale messages from shared state,
            // and hasActiveDetachedProjectRound doesn't keep isBusy=true.
            const roundKey = activeTab.projectPath ? projectSessionKey(activeTab.projectPath) : '';
            let roundsChanged = false;
            if (roundKey && projectTabRoundsRef.current.has(roundKey)) {
                projectTabRoundsRef.current.delete(roundKey);
                roundsChanged = true;
            }
            for (const [key, detached] of detachedProjectRoundsRef.current) {
                if (detached.tabId === activeTab.id) {
                    detachedProjectRoundsRef.current.delete(key);
                    roundsChanged = true;
                }
            }
            if (roundsChanged) {
                setProjectTabRouteVersion(version => version + 1);
                setDetachedProjectRoundVersion(version => version + 1);
            }
            setQueueInteractionStarted(false);
            setQueueEditDraftActive(false);
            setEditingEntryId(null);
            // ClearAIAssistantHistoryForSession owns the backend transaction: it
            // cancels an active agent, clears memory, and resets per-session state
            // under the session's synchronization. Do not issue a separate cancel
            // in parallel, which can race the clear with a late write.
            if (activeTab.projectPath) {
                const sessionKey = activeTab.sessionKey || expertSessionForProjectTask(taskListProp, activeTab.projectPath) || `desktop-user:${activeTab.projectPath}`;
                // Invalidate all session-owned transient state before the async
                // cancel returns. Otherwise an open file picker or late stream
                // event can revive attachments/messages after a clear.
                forgetAIAssistantSessionRounds(sessionKey);
                // The project transcript is restored from this same session
                // owner. Clearing only the tab snapshot would make a later
                // activation repopulate the conversation from backend memory.
                await ensureProjectSessionHistoryCleared(sessionKey);
                if (activeTab.agentMode === "coding_dev" || activeTab.agentMode === "remote_coding_dev") {
                    // Invalidate fetches started after the UI reset but before
                    // sticky workbench memory was actually wiped.
                    codingWorkbenchTurnEpochRef.current += 1;
                }
            }
            return;
        }
        if (activeTab.type === "ve" || activeTab.type === "group") {
            clearTabConversation(activeTab.id);
            return;
        }
        if (activeTab.type === "expert") {
            // Expert tab: clear UI history and wipe agent memory for this expert
            // (cancel-only would leave conversation context for the next turn).
            clearTabConversation(activeTab.id);
            projectStreamHistoryRef.current = null; setProjectTabMessages([]);
            // Mark as explicitly cleared: blocks residual session events from
            // resurrecting the old conversation until the user sends again.
            clearedProjectTabIdsRef.current.add(activeTab.id);
            setQueueInteractionStarted(false);
            setQueueEditDraftActive(false);
            setEditingEntryId(null);
            const sessionKey = expertTaskSessionKey(activeTab.expertId, activeTab.projectPath);
            if (sessionKey) {
                forgetAIAssistantSessionRounds(sessionKey);
                resetContextWindowUsage(sessionKey);
                resetLastTurnUsage(sessionKey);
                ClearAIAssistantHistoryForSession(sessionKey).catch(() => {});
            }
            return;
        }
        // Local tab: full reset to show welcome/guide page.
        setQueueInteractionStarted(false);
        setQueueEditDraftActive(false);
        setEditingEntryId(null);
        resetContextWindowUsage("desktop-user");
        resetLastTurnUsage("desktop-user");
        await clearHistory();
    }, [activeTab.agentMode, activeTab.id, activeTab.type, activeTab.projectPath, activeTab.expertId, clearHistory, clearTabConversation, ensureProjectSessionHistoryCleared, resetCodingWorkbenchTurnUI, resetContextWindowUsage, resetLastTurnUsage, taskListProp]);
    const isLocalTabActive = activeTab.id === "local";
    const isProjectTabActive = activeTab.type === "project";
    const isExpertTabActive = activeTab.type === "expert";
    const [resolvedWorkingDir, setResolvedWorkingDir] = useState<TabWorkingDir | null>(null);
    // Per-tab cache of resolved working directories (keyed by tab id, "local" for the main tab) so the execution header can show the directory.
    const [workingDirByTab, setWorkingDirByTab] = useState<Record<string, string>>({});
    const [cloudReveal, setCloudReveal] = useState<TabWorkingDir | null>(null);
    const pendingCloudRevealRef = useRef<CloudWorkspaceReveal | null>(null);
    const handleWorkingDirResolved = useCallback((path: string, tabId: string) => {
        setResolvedWorkingDir(prev => nextTabWorkingDir(prev, tabId, path));
        const key = tabId || "local";
        setWorkingDirByTab(prev => (prev[key] === path ? prev : { ...prev, [key]: path }));
    }, []);
    // Drop cached directories for tabs that no longer exist.
    useEffect(() => {
        const liveIds = new Set(tabState.tabs.map(tab => tab.id));
        setWorkingDirByTab(prev => {
            const keys = Object.keys(prev);
            if (keys.every(key => liveIds.has(key))) return prev;
            const next: Record<string, string> = {};
            for (const key of keys) if (liveIds.has(key)) next[key] = prev[key];
            return next;
        });
    }, [tabState.tabs]);
    const resolvedDirForActive = cloudWorkingDirForActiveTab({
        tabId: activeTab.id,
        projectPath: activeTab.projectPath,
        stored: resolvedWorkingDir,
        pending: pendingCloudRevealRef.current,
    });
    // Path shown in the execution header meta row; the cache is filled by the
    // session working-directory chip once it resolves the active tab.
    const activeTabWorkingDirPath = workingDirByTab[activeTab?.id || ""] || "";
    useEffect(() => {
        const identity = activeAssistantTaskIdentity(activeTab, resolvedDirForActive);
        // Completes the task-row trail: a click log records the row that was
        // acted on, this records the tab that actually became visible. A row
        // whose click lands on another task shows the two paths side by side.
        logAIPanelDiagnostic({
            tag: "task-row",
            event: "active_task",
            tabId: activeTab?.id || "",
            tabType: activeTab?.type || "",
            projectPath: identity?.projectPath || "",
            expertId: identity?.expertId || "",
            sessionKey: activeTab?.sessionKey || "",
        });
        const onChange = props.onActiveAssistantTaskChange as ((identity: ActiveAssistantTaskIdentity | null) => void) | undefined;
        if (typeof onChange !== "function") return;
        onChange(identity);
    }, [activeTab?.id, activeTab?.type, activeTab?.expertId, activeTab?.projectPath, activeTab?.sessionKey, resolvedDirForActive, props.onActiveAssistantTaskChange]);
    const revealForActive = cloudReveal?.tabId === activeTab.id ? cloudReveal.path : "";
    // Expert optimization ("专家优化") controller, extracted to useExpertOptimize.
    const { expertOptimizeBusy, expertOptimizeDraft, handleOptimizeExpert, clearExpertOptimizeDraft } = useExpertOptimize({ activeExpertId: isExpertTabActive ? activeTab.expertId : null, lang, showAlert });
    const isCodingDevEnvironment = isProjectTabActive && activeTab.agentMode === "coding_dev";
    const isRemoteCodingDevEnvironment = isProjectTabActive && activeTab.agentMode === "remote_coding_dev";
    const isPureCodingEnvironment = isCodingDevEnvironment || isRemoteCodingDevEnvironment;
    // Hide the command-grant hint until this tab's permission tier has loaded.
    // Full control also sets the grant flag, and the default tier is 请求授权,
    // so showing the hint early would sit beside the wrong mode.
    const taskCommandHint = taskCommandAllowed
        && permissionMode !== "full"
        && permissionModeProject === (activeTab?.type === "project" ? (activeTab.projectPath || "") : "");
    const isCloudWorkspaceEnvironment = isActiveCloudWorkspacePreview({
        isProjectTab: isProjectTabActive,
        projectPath: activeTab.projectPath,
        workingDir: resolvedDirForActive,
        revealPath: revealForActive,
        pendingReveal: pendingCloudRevealRef.current,
    });
    const cloudPreviewRoot = isCloudWorkspacePath(resolvedDirForActive)
        ? resolvedDirForActive
        : (isCloudWorkspacePath(activeTab.projectPath) ? activeTab.projectPath : "");
    // The remote coding engine is reused for maintenance diagnostics, but the
    // visible label must describe the user's job rather than that implementation.
    const isRemoteMaintenanceEnvironment = isRemoteCodingDevEnvironment && activeTab.remoteSafety === "diagnosis";
    // The tab carries the launch-time reconnect signal synchronously. Status RPC
    // hydration follows asynchronously, so include both sources to avoid briefly
    // announcing a connected remote workbench with an enabled composer.
    const activeRemoteProjectPath = isRemoteCodingDevEnvironment ? (activeTab.projectPath || "") : "";
    const remoteCodingNeedsReconnect = isRemoteCodingDevEnvironment && (
        remoteReconnectStatusPath === activeRemoteProjectPath
            ? remoteReconnect.needsReconnect
            : !!activeTab.remoteNeedsReconnect
    );
    // Float control chrome: see buildCodingBannerChrome (dark local = muted sage, not neon green).
    const codingBannerChrome = useMemo(
        () => buildCodingBannerChrome({
            isDark: !!t.isDark,
            remote: isRemoteCodingDevEnvironment,
            theme: t,
        }),
        [isRemoteCodingDevEnvironment, t],
    );
    // Auto-expand floating coding controls on interrupts.
    // Keyed by project tab so switching pure-coding tasks does not skip / re-use the previous edge state.
    const codingInterruptScopeKey = isProjectTabActive
        ? `project:${activeTab.projectPath || activeTab.id}`
        : (isPureCodingEnvironment ? `tab:${activeTab.id}` : "");
    const prevCodingInterruptRef = useRef({ key: "", conflicts: false, reconnect: false });
    useEffect(() => {
        if (!isPureCodingEnvironment || !codingInterruptScopeKey) {
            setCodingControlExpanded(false);
            setCodingConflictOpen(false);
            prevCodingInterruptRef.current = { key: "", conflicts: false, reconnect: false };
            return;
        }
        const conflicts = codingConflictCount > 0;
        const reconnect = remoteCodingNeedsReconnect;
        const prev = prevCodingInterruptRef.current;
        if (prev.key !== codingInterruptScopeKey) {
            // New coding tab/session: open float only for SSH reconnect; plan/steps surface in the preview pane.
            setCodingControlExpanded(reconnect);
            setCodingConflictOpen(conflicts);
            // Drop previous tab's active conflict UI until the new session status loads.
            setCodingConflictActiveId("");
            setCodingConflictDiffs([]);
            setCodingConflictSelected([]);
            codingConflictSelectedRef.current = [];
            setCodingConflictPreview(null);
            setCodingConflictEditDraft("");
            setCodingConflictTriple(null);
            setCodingConflictFocusFile("");
            codingConflictFocusFileRef.current = "";
            setCodingConflictPeak(conflicts ? codingConflictCount : 0);
            prevCodingInterruptRef.current = { key: codingInterruptScopeKey, conflicts, reconnect };
            return;
        }
        // Rising edge only so the user can re-collapse without being forced open again.
        // Conflicts open the side panel (not the float) — see below.
        // Pending plans/steps now surface in the right preview pane, so do not auto-expand the coding panel.
        if (reconnect && !prev.reconnect) {
            setCodingControlExpanded(true);
        }
        // New isolation conflicts open the dedicated side panel (three-way lives there).
        if (conflicts && !prev.conflicts) {
            setCodingConflictOpen(true);
        }
        prevCodingInterruptRef.current = { key: codingInterruptScopeKey, conflicts, reconnect };
    }, [isPureCodingEnvironment, codingInterruptScopeKey, codingConflictCount, remoteCodingNeedsReconnect]);
    // A mirrored remote/cloud session covers whatever local tab is active, so
    // the type-ahead queue key follows it — entries typed while a cloud task
    // runs belong to that task, the same way local entries belong to the
    // active tab's session.
    const remoteChat = useRemoteAssistantSession();
    // The cover must also cover VE/group tabs: the chat column is the only
    // place the remote view renders, and a VE active tab would otherwise keep
    // it hidden (the task-list cloud row then opens "nothing").
    const showChatUI = !!remoteChat || isLocalTabActive || isProjectTabActive || isExpertTabActive;
    const remoteQueueSessionKey = remoteChat ? `remote-control:${remoteChat.grantId}:${remoteChat.projectPath}` : '';
    const activeSessionKey = isProjectTabActive && activeTab.projectPath
        ? (activeTab.sessionKey || expertSessionForProjectTask(taskListProp, activeTab.projectPath) || `desktop-user:${activeTab.projectPath}`)
        : (isExpertTabActive && activeTab.expertId ? expertTaskSessionKey(activeTab.expertId, activeTab.projectPath) : 'desktop-user');
    const { speedBySession: tokenSpeedBySession } = useStreamingTokenSpeed(activeSessionKey);
    const {
        handlePaste: handlePasteBase,
        handleDragOver: handleDragOverBase,
        handleDrop: handleDropBase,
        attachFilePaths: handleNativeDropBase,
        pendingAttachments,
        setPendingAttachments,
        settlePendingAttachments,
    } = usePastedImageAttachments(activeSessionKey, { disabled: !ready || cancelPending });
    const { queue, addEntry, removeEntry, updateEntry, reorderEntry, extractEntry } = useBufferQueue(remoteQueueSessionKey || activeSessionKey);
    const firingEntryIdsRef = useRef<Set<string>>(new Set());
    const drainingEntryIdsRef = useRef<Set<string>>(new Set());
    const [queueInFlightVersion, setQueueInFlightVersion] = useState(0);
    const [queueInteractionStarted, setQueueInteractionStarted] = useState(false);
    const refreshQueueInFlight = useCallback(() => setQueueInFlightVersion(version => version + 1), []);
    useEffect(() => {
        setActiveSessionKey(activeSessionKey);
        setContextUsageScopedSessionKey(activeSessionKey);
        return () => {
            if (getActiveSessionKey() === activeSessionKey) setActiveSessionKey('');
        };
    }, [activeSessionKey, setContextUsageScopedSessionKey]);
    const [projectTabMessages, setProjectTabMessages] = useState<ChatMessage[]>(() => {
        if (activeTab.type !== "project" && activeTab.type !== "expert") return [];
        const history = getTabState(activeTab.id)?.history;
        return Array.isArray(history) ? history as ChatMessage[] : [];
    });
    const projectTabLiveRef = useRef<ProjectTabLiveHistory>({ tabId: activeTab.id, messages: [] });
    projectTabLiveRef.current = noteProjectTabLiveHistory(
        projectTabLiveRef.current,
        activeTab.id,
        projectTabMessages,
    );
    const [projectTabRouteVersion, setProjectTabRouteVersion] = useState(0);
    const [panelSendInFlightSessionKeys, setPanelSendInFlightSessionKeys] = useState<Set<string>>(() => new Set());
    const markPanelSendInFlight = useCallback((sessionKey: string, inFlight: boolean) => {
        const key = String(sessionKey || '').trim();
        if (!key) return;
        setPanelSendInFlightSessionKeys(prev => {
            const has = prev.has(key);
            if (has === inFlight) return prev;
            const next = new Set(prev);
            if (inFlight) next.add(key);
            else next.delete(key);
            return next;
        });
    }, []);
    const [preparingProjectTabIds, setPreparingProjectTabIds] = useState<Set<string>>(() => new Set());
    const preparingProjectTabIdsRef = useRef<Set<string>>(new Set());
    const [preparingProjectTabModes, setPreparingProjectTabModes] = useState<Map<string, NonNullable<PendingProjectTabOpen["prepareMode"]>>>(() => new Map());
    const deferredProjectInitialSendsRef = useRef<Map<string, Array<{ text: string; options?: Record<string, unknown> }>>>(new Map());
    /** IM remote prompts awaiting SSH reconnect, keyed by their project tab. */
    const pendingRemoteInitialSendRef = useRef<Map<string, { text: string; projectPath: string }>>(new Map());
    const projectPrepareTimersRef = useRef<Map<string, number>>(new Map());
    const sendMessageForTabRef = useRef<((text: string, options?: Record<string, unknown>) => Promise<boolean>) | null>(null);
    const launchNewTaskFromTextRef = useRef<((text: string, knownPaths?: readonly string[]) => Promise<boolean>) | null>(null);
    /** Event-driven entry points share the same lifecycle gate as the composer. */
    const dispatchTaskIntentRef = useRef<((text: string, options?: Record<string, unknown>) => Promise<boolean>) | null>(null);
    const activeTabIdRef = useRef<string>(activeTab.id);
    const activeTabRef = useRef(activeTab);
    const latestDisplayMessagesRef = useRef<ChatMessage[]>([]);
    /**
     * Project-agent history is keyed by project path, independently from the
     * tab-session snapshot. Track only in-flight reads: existing local history
     * is the durable completion marker, while an empty backend response must
     * remain retryable on a later task activation.
     */
    const projectConversationHydrationByTabIdRef = useRef<Map<string, Promise<void>>>(new Map());
    /** Monotonic lifecycle token per tab; invalidates late hydration after close/delete/reopen. */
    const projectConversationHydrationGenerationByTabIdRef = useRef<Map<string, number>>(new Map());
    const latestProjectCloseSnapshotRef = useRef<{
        tabId: string;
        projectPath?: string;
        messages: ChatMessage[];
        inputText: string;
        scrollTop: number;
    } | null>(null);
    activeTabIdRef.current = activeTab.id;
    activeTabRef.current = activeTab;
    const paintTranscriptIfViewEmpty = useCallback((tabId: string, stored: unknown[] | undefined) => {
        if (!tabId || activeTabIdRef.current !== tabId) return;
        setProjectTabMessages(prev => {
            if (activeTabIdRef.current !== tabId) return prev;
            const next = retainStoredTranscript(prev, stored);
            return chatHistoriesEquivalent(prev, next) ? prev : next;
        });
    }, []);
    syncGoalChecklistRef.current = (payload: unknown) => {
        const record = payload as Parameters<typeof formatGoalChecklistFromRecord>[0];
        const goalUser = normalizeAssistantSessionKey(String((payload as { user_id?: string } | null)?.user_id || ""));
        if (!goalUser) return;
        // A deleted goal (goal-cleared) retires its checklist card: the float
        // reads that card, and a goal that no longer exists must not keep
        // floating. Completion keeps the card; the float hides on its body.
        const cleared = String((record as { status?: string } | null)?.status || "").trim().toLowerCase() === "cleared";
        const content = cleared ? "" : formatGoalChecklistFromRecord(record);
        if (!content && !cleared) return;
        const tabs = getTabs().filter(tab => (tab.type === "project" && tab.projectPath) || (tab.type === "expert" && tab.expertId));
        for (const tab of tabs) {
            const sessionKey = tab.type === "expert"
                ? expertTaskSessionKey(tab.expertId, tab.projectPath)
                : (tab.sessionKey || expertSessionForProjectTask(taskListProp, tab.projectPath) || projectSessionKey(tab.projectPath));
            if (normalizeAssistantSessionKey(sessionKey) !== goalUser) continue;
            const existingState = getTabState(tab.id);
            const history = (Array.isArray(existingState?.history) ? existingState.history : []) as ChatMessage[];
            if (cleared) {
                const cardId = goalChecklistMessageId(goalUser);
                if (!history.some(message => message.id === cardId)) continue;
                const nextHistory = history.filter(message => message.id !== cardId);
                saveTabState(tab.id, { ...existingState, history: nextHistory });
                if (activeTabIdRef.current === tab.id) {
                    if (projectStreamHistoryRef.current?.tabId === tab.id) projectStreamHistoryRef.current = { tabId: tab.id, messages: nextHistory };
                    setProjectTabMessages(nextHistory);
                }
                continue;
            }
            const active = activeTabIdRef.current === tab.id;
            const nextHistory = nextGoalChecklistHistory({
                history,
                liveHistory: active ? (projectStreamHistoryRef.current?.tabId === tab.id ? projectStreamHistoryRef.current.messages : projectTabLiveMessages(projectTabLiveRef.current, tab.id)) : undefined,
                cleared: clearedProjectTabIdsRef.current.has(tab.id),
                sessionKey: goalUser,
                content,
            });
            if (!nextHistory) continue;
            saveTabState(tab.id, { ...existingState, history: nextHistory });
            if (active) { if (projectStreamHistoryRef.current?.tabId === tab.id) projectStreamHistoryRef.current = { tabId: tab.id, messages: nextHistory }; setProjectTabMessages(nextHistory); }
        }
    };
    useEffect(() => () => {
        for (const timer of projectPrepareTimersRef.current.values()) {
            window.clearTimeout(timer);
        }
        projectPrepareTimersRef.current.clear();
    }, []);
    const prevActiveTabIdRef = useRef<string>(activeTab.id);
    const restoredPreviewStateRef = useRef<StoredAssistantPreviewState | null | undefined>(undefined);
    if (restoredPreviewStateRef.current === undefined) {
        restoredPreviewStateRef.current = readStoredAssistantPreviewState();
    }
    const restoredPreviewApplyingRef = useRef(false);
    const restoredPreviewOwnerProjectPathRef = useRef<string | undefined>(restoredPreviewStateRef.current?.ownerProjectPath);
    const previewStateMapRef = useRef<Map<string, { workflow: WorkflowUIState; code: CodePreviewUIState; previewMode: "workflow" | "code" }>>(
        restoredPreviewStateRef.current
            ? new Map([[restoredPreviewStateRef.current.ownerTabId, {
                workflow: cloneWorkflowUIState(restoredPreviewStateRef.current.workflow),
                code: cloneCodePreviewState(restoredPreviewStateRef.current.code),
                previewMode: restoredPreviewStateRef.current.previewMode,
            }]])
            : new Map(),
    );
    const previewOwnerTabRef = useRef<string>(restoredPreviewStateRef.current?.ownerTabId || (canShowAssistantCodingPreviewForTab(activeTab) ? activeTab.id : "local"));
    const previewOwnerResetPendingRef = useRef(false);
    const agentViewOwnerTabRef = useRef<string>(activeTab.id);
    // Declared early so the tab-switch effect can snapshot/restore without TDZ issues.
    // Updated after useCodePreviewState below.
    const codePreviewStateRef = useRef<CodePreviewUIState>(
        restoredPreviewStateRef.current
            ? cloneCodePreviewState(restoredPreviewStateRef.current.code)
            : initialCodePreviewState(),
    );
    const autoOpenedCodePreviewTabRef = useRef<string | null>(null);
    // Tracks history snapshots already compacted when saved on tab switch so
    // quiet switch-back/switch-away passes skip rescanning unchanged histories.
    const compactedTabHistoriesRef = useRef<WeakSet<ChatMessage[]>>(new WeakSet());
    // Assigned once file-focus state exists. A tab change re-aims an open
    // preview at a created or modified file, and leaves a closed preview tied.
    const alignPreviewBodyFocusRef = useRef<(state: CodePreviewUIState) => void>(() => {});
    useEffect(() => {
        const prevTabId = prevActiveTabIdRef.current;
        const currentTabId = activeTab.id;
        if (prevTabId === currentTabId) return;
        flushLocalDraft();
        const multipleTabsExist = tabState.tabs.length > 1;
        if (multipleTabsExist) {
            const currentTabCanOwnPreview = canShowAssistantCodingPreviewForTab(activeTab);
            // Ref is synced every render after useCodePreviewState; effect deps only
            // list activeTab.id, so read the ref for the latest open files/active flag.
            const liveCode = codePreviewStateRef.current;
            const ownerTabId = previewOwnerTabRef.current;
            const ownerTab = tabState.tabs.find(t => t.id === ownerTabId);
            const leavingTab = tabState.tabs.find(t => t.id === prevTabId);

            // Prefer snapshotting the tab we leave; fall back to the preview owner when
            // leaving a non-owning tab (e.g. VE) while path-scoped events still updated live state.
            const snapshotTabId =
                canShowAssistantCodingPreviewForTab(leavingTab) && prevTabId !== currentTabId
                    ? prevTabId
                    : (canShowAssistantCodingPreviewForTab(ownerTab) && ownerTabId !== currentTabId
                        ? ownerTabId
                        : null);
            if (snapshotTabId) {
                previewStateMapRef.current.set(snapshotTabId, {
                    workflow: getWorkflowSnapshot(),
                    code: cloneCodePreviewState(liveCode),
                    previewMode: codePreviewModeFromState(liveCode),
                });
            }

            if (currentTabCanOwnPreview && ownerTabId !== currentTabId) {
                const savedState = previewStateMapRef.current.get(currentTabId);
                if (savedState) {
                    restoreWorkflowState(savedState.workflow);
                    // Sync ref + map before setState flushes so same-tick pure-coding
                    // auto-open / persist see restored userClosed and active.
                    const codeClone = commitRestoredCodePreview(
                        savedState.code,
                        restoreCodePreviewState,
                        codePreviewStateRef,
                    );
                    previewStateMapRef.current.set(currentTabId, {
                        ...savedState,
                        code: codeClone,
                        previewMode: codePreviewModeFromState(codeClone),
                    });
                } else {
                    resetWorkflowState();
                    resetCodePreviewState();
                    codePreviewStateRef.current = initialCodePreviewState();
                }
                previewOwnerTabRef.current = currentTabId;
                // Do not clear autoOpenedCodePreviewTabRef: reopen would wipe userClosed.
                // Re-emit full workflow state from backend for the new active tab.
                if (activeTab.type === "project" && activeTab.projectPath) {
                    RefreshWorkflowV2StateForTab(activeTab.projectPath, [activeTab.id]).catch(() => {});
                }
            }
        }

        const prevTab = tabState.tabs.find(t => t.id === prevTabId);
        if (prevTab && (prevTab.type === "project" || prevTab.type === "expert")) {
            const scrollTop = outputContainerRef.current?.scrollTop || 0;
            const streamedHistory = projectStreamHistoryRef.current;
            let historyToSave = streamedHistory?.tabId === prevTabId ? streamedHistory.messages : projectTabMessages;
            if (prevTab.type === "expert") {
                const floor = sessionFloorFor(prevTab.id, prevTab.sessionFloorMs);
                historyToSave = historyToSave.filter((message: ChatMessage) => messageAfterSessionFloor(message, floor));
            }
            const prevRound = findProjectRoundForTab(prevTabId, prevTab.projectPath);
            if (sending && prevRound) {
                const prevSessionKey = prevTab.sessionKey || prevRound.sessionKey || projectSessionKey(prevTab.projectPath);
                const sinceRound = prevSessionKey ? messages.slice(prevRound.baseline) : [];
                const joinedIds = prevTab.type === "project"
                    ? new Set(filterLiveProjectTranscriptMessages(historyToSave, sinceRound, prevSessionKey).map((message) => message.id))
                    : null;
                // A blank owner is the local transcript. It must not ride into
                // this task just because the tab was sending when we left it.
                const inFlightMessages = sinceRound.filter((message: ChatMessage) => (
                    prevTab.type === "project"
                        ? messageBelongsToSession(message, prevSessionKey)
                        : messageBelongsToSessionOrLegacy(message, prevSessionKey)
                ) || !!joinedIds?.has(message.id));
                if (inFlightMessages.length > 0) {
                    const incoming = prevTab.type === "expert"
                        ? inFlightMessages.filter((m: ChatMessage) => messageAfterSessionFloor(m, sessionFloorFor(prevTab.id, prevTab.sessionFloorMs)))
                        : inFlightMessages;
                    if (incoming.length > 0) historyToSave = mergeProjectRoundHistory(historyToSave, historyToSave, incoming);
                }
            }
            // The view can be the empty snapshot, or only the new live row,
            // from before the session file landed. Stored turns that snapshot
            // never painted stay in the cache.
            const storedHistory = (getTabState(prevTabId)?.history || []) as ChatMessage[];
            const storedForSave = prevTab.type === "expert"
                ? storedHistory.filter((message: ChatMessage) => messageAfterSessionFloor(message, sessionFloorFor(prevTab.id, prevTab.sessionFloorMs)))
                : storedHistory;
            historyToSave = retainStoredTranscript(historyToSave, storedForSave);
            // The hidden tab's cache holds the compacted history: settled tool
            // turns outside the newest rounds retire their transcript, thinking
            // trail, timeline and tool-call arguments. Switching back restores
            // the compacted form; the archive keeps the full bodies.
            // Only pass `history` when it actually changed from the stored
            // snapshot so quiet tab switches do not invalidate the persistence
            // encoding cache or rewrite session files on disk.
            const alreadyCompacted = historyToSave === storedHistory && compactedTabHistoriesRef.current.has(storedHistory);
            const compactedHistory = alreadyCompacted ? storedHistory : compactSettledTurnHistory(historyToSave);
            const historyUnchanged = compactedHistory === storedHistory
                || (compactedHistory.length === storedHistory.length
                    && compactedHistory.every((msg, idx) => msg === storedHistory[idx]));
            if (historyUnchanged) {
                if (!alreadyCompacted) compactedTabHistoriesRef.current.add(storedHistory);
                saveTabState(prevTabId, {
                    scrollTop,
                    inputText: liveDraftRef.current,
                });
            } else {
                compactedTabHistoriesRef.current.add(compactedHistory);
                saveTabState(prevTabId, {
                    history: compactedHistory,
                    scrollTop,
                    inputText: liveDraftRef.current,
                });
            }
        }
        if (activeTab.type === "project" || activeTab.type === "expert") {
            const restored = getTabState(currentTabId);
            const hasPendingRoundForTab = activeTab.type === "project" && !!findProjectRoundForTab(currentTabId, activeTab.projectPath);
            if (!sending && !hasPendingRoundForTab) {
                // Only drop round tracking for the idle tab being entered. A
                // blanket clear also wiped rounds belonging to off-screen tasks
                // that are still running, so their response never landed in the
                // tab cache and switching back showed an empty transcript.
                for (const [key, round] of Array.from(projectTabRoundsRef.current.entries())) {
                    if (round.tabId === currentTabId) projectTabRoundsRef.current.delete(key);
                }
            }
            if (restored) {
                if (projectStreamHistoryRef.current?.tabId !== currentTabId) projectStreamHistoryRef.current = null;
                const nextHistory = (restored.history || []) as ChatMessage[];
                setProjectTabMessages(prev => (prev === nextHistory ? prev : nextHistory));
                liveDraftRef.current = restored.inputText || "";
                draftTextGate.note(restored.inputText || "");
                draft.replace(restored.inputText || "");
            } else {
                projectStreamHistoryRef.current = null;
                setProjectTabMessages(prev => (prev.length === 0 ? prev : []));
                liveDraftRef.current = "";
                draftTextGate.note("");
                draft.replace("");
            }
        } else if (activeTab.id === "local") {
            liveDraftRef.current = draftInputValue;
            draftTextGate.note(draftInputValue);
            draft.replace(draftInputValue);
        }
        // Switching tabs always re-anchors the transcript on the newest tail.
        // A saved scrollTop clamps against re-laid-out content and can strand
        // the view mid-conversation with the follow latch set, so the restore
        // is never applied. The rAF waits for the restored history to commit;
        // the settle frames cover late growth, and force clears the
        // scrolled-up latch carried over from the tab we left.
        requestAnimationFrame(() => scrollToBottom("auto", true, 2));
        // Compose mode is session-UI state, not per-tab draft — clear on switch.
        setComposeAction(null);
        alignPreviewBodyFocusRef.current(codePreviewStateRef.current);
        prevActiveTabIdRef.current = currentTabId;
    }, [activeTab.id]); // eslint-disable-line react-hooks/exhaustive-deps
    // A session file can land after this task is already on screen. The switch
    // effect only reads the cache when the active tab changes, so paint here.
    useEffect(() => {
        if (!landedTranscriptEpoch) return;
        const tab = activeTabRef.current;
        if (!tab || (tab.type !== "project" && tab.type !== "expert")) return;
        paintTranscriptIfViewEmpty(tab.id, getTabState(tab.id)?.history);
    }, [getTabState, landedTranscriptEpoch, paintTranscriptIfViewEmpty]);
    // Track which tab owns the agentView — when agentView is set, record the
    // current active tab as its owner. Only show agentView when owning tab is active.
    useEffect(() => {
        if (agentView) {
            agentViewOwnerTabRef.current = activeTab.id;
        }
    }, [agentView]); // eslint-disable-line react-hooks/exhaustive-deps
    const projectTabRoundSeqRef = useRef(0);
    const projectTabRoundsRef = useRef<Map<string, { tabId: string | null; projectPath: string; sessionKey: string; baseline: number; seq: number }>>(new Map());
    const findProjectRoundForTab = useCallback((tabId: string, projectPath?: string | null) => {
		const tabSessionKey = getTabs().find(tab => tab.id === tabId)?.sessionKey || "";
		if (tabSessionKey) {
			const bySession = projectTabRoundsRef.current.get(tabSessionKey);
			if (bySession && bySession.tabId === tabId) return bySession;
		}
        const sessionKey = projectSessionKey(projectPath);
        if (sessionKey) {
            const byPath = projectTabRoundsRef.current.get(sessionKey);
            if (byPath && (byPath.tabId === tabId || byPath.projectPath === projectPath)) return byPath;
        }
        for (const round of projectTabRoundsRef.current.values()) {
            if (round.tabId === tabId) return round;
        }
        return undefined;
    }, [getTabs]);
    const detachedProjectRoundsRef = useRef<Map<string, { tabId: string; messageIds: Set<string> }>>(new Map());
    const [detachedProjectRoundVersion, setDetachedProjectRoundVersion] = useState(0);
    const projectTabMsgIdsRef = useRef<Set<string>>(null!);
    if (!projectTabMsgIdsRef.current) {
        projectTabMsgIdsRef.current = loadProjectTabMsgIds();
    }
    const projectTabIdsPersistTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const persistProjectTabMsgIds = useCallback(() => {
        if (projectTabIdsPersistTimerRef.current) clearTimeout(projectTabIdsPersistTimerRef.current);
        projectTabIdsPersistTimerRef.current = setTimeout(() => {
            projectTabIdsPersistTimerRef.current = null;
            try {
                const ids = projectTabMsgIdsRef.current;
                if (ids.size === 0) {
                    localStorage.removeItem(PROJECT_TAB_MSG_IDS_KEY);
                } else {
                    const arr = [...ids];
                    const toStore = arr.length > 200 ? arr.slice(-200) : arr;
                    localStorage.setItem(PROJECT_TAB_MSG_IDS_KEY, JSON.stringify(toStore));
                }
            } catch { /* ignore */ }
        }, 500);
    }, []);
    useEffect(() => {
        if (detachedProjectRoundsRef.current.size === 0) return;
        let changed = false;
        const latestById = new Map(messages.map((m: ChatMessage) => [m.id, m]));
        for (const [key, detached] of detachedProjectRoundsRef.current) {
            const latestDetachedMessages = [...detached.messageIds]
                .map(id => latestById.get(id))
                .filter((m): m is ChatMessage => !!m);
            if (latestDetachedMessages.length === 0) {
                detachedProjectRoundsRef.current.delete(key);
                changed = true;
                continue;
            }
            const existingState = getTabState(detached.tabId);
            const existingHistory = (Array.isArray(existingState?.history) ? existingState?.history : []) as ChatMessage[];
            const nextHistory = mergeProjectRoundHistory(existingHistory, existingHistory, latestDetachedMessages);
            if (!chatHistoriesEquivalent(existingHistory, nextHistory)) {
                saveTabState(detached.tabId, {
                    ...existingState,
                    history: nextHistory,
                });
                if (activeTabIdRef.current === detached.tabId) {
                    setProjectTabMessages(nextHistory);
                }
            }
            const assistantStillPending = latestDetachedMessages.some(message => message.role === "assistant" && !message.content && !message.fields?.length && !message.actions?.length && !message.localFilePath && !message.localFilePaths?.length && !message.thumbnailBase64 && !message.imageKey && !message.codingTimeline?.length && !message.pendingCodingThoughts?.length);
            if (!assistantStillPending) {
                detachedProjectRoundsRef.current.delete(key);
                changed = true;
            }
        }
        if (changed) setDetachedProjectRoundVersion(version => version + 1);
    }, [getTabState, messages, saveTabState]);
    const expertSessionFloorKey = tabState.tabs
        .filter(tab => tab.type === "expert" && tab.sessionFloorMs)
        .map(tab => `${tab.id}:${tab.sessionFloorMs}`)
        .join("|");
    useEffect(() => {
        const projectTabs = getTabs().filter(tab => (tab.type === "project" && tab.projectPath) || (tab.type === "expert" && tab.expertId));
        const mergeCache = projectHistoryMergeCacheRef.current;
        if (projectTabs.length === 0) {
            mergeCache.clear();
            return;
        }
        const openTabIds = new Set(projectTabs.map(tab => tab.id));
        for (const cachedTabId of mergeCache.keys()) {
            if (!openTabIds.has(cachedTabId)) mergeCache.delete(cachedTabId);
        }
        // Only the visible streaming transcript defers commits. Hidden tabs keep
        // committing every change so closing a background tab cannot drop its
        // tail; their unchanged live rows still hit the cache fast path below.
        const tabStreamingNow = (tabId: string): boolean => activeTabIdRef.current === tabId && activeSessionStreamingRef.current;
        for (const tab of projectTabs) {
            const sessionKey = tab.type === "expert" ? expertTaskSessionKey(tab.expertId, tab.projectPath) : (tab.sessionKey || expertSessionForProjectTask(taskListProp, tab.projectPath) || `desktop-user:${tab.projectPath}`);
            const floor = sessionFloorFor(tab.id, tab.sessionFloorMs);
            const existingState = getTabState(tab.id);
            const existingHistory = (Array.isArray(existingState?.history) ? existingState.history : []) as ChatMessage[];
            // A LaTeX paper boundary drops the previous paper's turns from this
            // shared expert tab. Live events are already filtered; stored history
            // has to be filtered too, or the next merge puts the old transcript back.
            const keptHistory = tab.type === "expert"
                ? existingHistory.filter((message) => messageAfterSessionFloor(message, floor))
                : existingHistory;
            const flooredLive = messages.filter((message: ChatMessage) => messageAfterSessionFloor(message, floor));
            // Goal stages keep the task-folder key. The open tab may be the
            // workspace path. Save the same rows the transcript paints.
            const liveMessages = tab.type === "project"
                ? filterLiveProjectTranscriptMessages(keptHistory, flooredLive, sessionKey)
                : flooredLive.filter((message: ChatMessage) => messageBelongsToSession(message, sessionKey));
            if (liveMessages.length === 0) {
                mergeCache.delete(tab.id);
                if (keptHistory.length !== existingHistory.length) {
                    saveTabState(tab.id, { ...existingState, history: keptHistory });
                    if (activeTabIdRef.current === tab.id) setProjectTabMessages(keptHistory);
                }
                continue;
            }
            // Skip syncing into a cleared/empty tab — prevents cancel responses or
            // residual streaming tokens from resurrecting after "New Task" clears
            // the conversation. New rounds populate tab state via the wasSending
            // effect and displayMessages' liveProjectMessages merge instead.
            // Expert tabs: only block when the tab was explicitly cleared (tracked
            // in clearedProjectTabIdsRef). A fresh expert tab may backfill live
            // session messages into an empty state — this is the channel that
            // persists the new conversation after clear → re-chat.
            if (keptHistory.length === 0) {
                if (tab.type === "project" || clearedProjectTabIdsRef.current.has(tab.id)) {
                    mergeCache.delete(tab.id);
                    continue;
                }
            }
            const streamingNow = tabStreamingNow(tab.id);
            const historyKey = existingHistory.length > 0 ? existingHistory : null;
            const cached = mergeCache.get(tab.id);
            const lastLiveId = liveMessages[liveMessages.length - 1]?.id;
            if (cached && cached.sessionKey === sessionKey && cached.floor === floor && cached.history === historyKey) {
                if (sameProjectLiveMessages(cached.live, liveMessages)) {
                    if (!streamingNow) {
                        if (!cached.committed) {
                            // The stream ended without another row change after a
                            // deferred token update. Commit the held merged transcript.
                            saveTabState(tab.id, { ...existingState, history: cached.merged });
                            if (activeTabIdRef.current === tab.id) {
                                projectStreamHistoryRef.current = null;
                                setProjectTabMessages(cached.merged);
                            }
                            mergeCache.set(tab.id, { ...cached, history: cached.merged, committed: true });
                        } else if (activeTabIdRef.current === tab.id && projectStreamHistoryRef.current?.tabId === tab.id) {
                            // Already committed: drop the stale streaming snapshot so
                            // the display does not keep merging an idle tab.
                            projectStreamHistoryRef.current = null;
                        }
                    }
                    continue;
                }
                const tail = projectLiveTailDelta(cached.live, liveMessages);
                if (tail && cached.tailIndex >= 0 && cached.tailIndex < cached.merged.length && cached.merged[cached.tailIndex]?.id === tail.previous.id) {
                    const previousMergedTail = cached.merged[cached.tailIndex];
                    const mergedTail = mergeProjectRoundHistory([previousMergedTail], [previousMergedTail], [tail.next])[0] ?? tail.next;
                    let committedTail: ChatMessage | undefined;
                    for (let i = existingHistory.length - 1; i >= 0; i -= 1) {
                        if (existingHistory[i]?.id === tail.next.id) {
                            committedTail = existingHistory[i];
                            break;
                        }
                    }
                    const substantive = !streamingNow || projectHistorySubstantiveDelta(committedTail ? [committedTail] : undefined, [mergedTail]);
                    const nextHistory = cached.merged.slice();
                    nextHistory[cached.tailIndex] = mergedTail;
                    if (substantive) {
                        saveTabState(tab.id, { ...existingState, history: nextHistory });
                    }
                    if (activeTabIdRef.current === tab.id) {
                        projectStreamHistoryRef.current = streamingNow ? { tabId: tab.id, messages: nextHistory } : null;
                        if (substantive) setProjectTabMessages(nextHistory);
                    }
                    mergeCache.set(tab.id, {
                        sessionKey,
                        floor,
                        history: substantive ? nextHistory : historyKey,
                        live: liveMessages,
                        merged: nextHistory,
                        tailIndex: cached.tailIndex,
                        committed: substantive,
                    });
                    continue;
                }
            }
            const nextHistory = collapseDuplicatePendingUnfinishedSlots(mergeProjectRoundHistory(keptHistory, keptHistory, liveMessages));
            const tailIndex = projectHistoryIndexOfMessage(nextHistory, lastLiveId);
            if (chatHistoriesEquivalent(existingHistory as ChatMessage[] | undefined, nextHistory)) {
                if (!streamingNow && activeTabIdRef.current === tab.id && projectStreamHistoryRef.current?.tabId === tab.id) {
                    projectStreamHistoryRef.current = null;
                }
                mergeCache.set(tab.id, {
                    sessionKey,
                    floor,
                    history: historyKey,
                    live: liveMessages,
                    merged: existingHistory,
                    tailIndex: projectHistoryIndexOfMessage(existingHistory, lastLiveId),
                    committed: true,
                });
                continue;
            }
            const substantive = !streamingNow || projectHistorySubstantiveDelta(existingHistory, nextHistory);
            let addedId = false;
            for (const message of liveMessages) {
                if (!projectTabMsgIdsRef.current.has(message.id)) {
                    projectTabMsgIdsRef.current.add(message.id);
                    addedId = true;
                }
            }
            if (addedId) {
                persistProjectTabMsgIds();
            }
            if (substantive) {
                saveTabState(tab.id, {
                    ...existingState,
                    history: nextHistory,
                });
            }
            if (activeTabIdRef.current === tab.id) {
                projectStreamHistoryRef.current = streamingNow ? { tabId: tab.id, messages: nextHistory } : null;
                if (substantive) setProjectTabMessages(nextHistory);
            }
            mergeCache.set(tab.id, {
                sessionKey,
                floor,
                history: substantive ? nextHistory : historyKey,
                live: liveMessages,
                merged: nextHistory,
                tailIndex,
                committed: substantive,
            });
        }
    }, [expertSessionFloorKey, getTabState, getTabs, messages, panelSendInFlightSessionKeys, persistProjectTabMsgIds, rawBusySessionKeys, rawSendingSessionKey, rawStreamingSessionKey, rawStreamingSessionKeys, saveTabState, sending, streaming, taskListProp]);
    const rawDisplayMessages = useMemo(() => {
        if (!isProjectTabActive && !isExpertTabActive) {
            if (projectTabRoundsRef.current.size > 0) {
                const earliestProjectBaseline = Math.min(...Array.from(projectTabRoundsRef.current.values()).map(round => round.baseline));
                return messages.filter((message: ChatMessage, index: number) => {
                    if (!messageIsLocalSession(message)) return false;
                    const owner = typeof message.sessionKey === "string" ? message.sessionKey.trim() : "";
                    return !!owner || index < earliestProjectBaseline;
                });
            }
            if (projectTabMsgIdsRef.current.size > 0) {
                return messages.filter((m: ChatMessage) => messageIsLocalSession(m) && !projectTabMsgIdsRef.current.has(m.id));
            }
            return messages.filter(messageIsLocalSession);
        }
        // Global `sending` stays true while any session is busy. Only this
        // tab's session may hide a coding trail that the live row omitted.
        const thisSessionSending = assistantSessionIsSending({
            sessionKey: activeSessionKey,
            sending,
            sendingSessionKey: rawSendingSessionKey,
            busySessionKeys: rawBusySessionKeys,
            panelInFlightKeys: panelSendInFlightSessionKeys,
            fallbackRoundActive: isProjectTabActive
                ? !!findProjectRoundForTab(activeTab.id, activeTab.projectPath)
                : isExpertTabActive && projectTabRoundsRef.current.size === 0,
        });
        // While activeTab.id has just switched and the tab-switch effect has not
        // yet committed projectTabMessages, read the destination tab's cached
        // history directly so the first render never mixes the previous tab's
        // transcript with the new tab's session key.
        const activeTabBaseHistory = prevActiveTabIdRef.current !== activeTab.id
            ? ((getTabState(activeTab.id)?.history || []) as ChatMessage[])
            : projectTabMessages;
        const heldProject = projectStreamHistoryRef.current;
        // A stream started before the session file landed only has the live
        // row. Keep the restored turns under that row.
        const projectHistory = projectTranscriptBase(
            activeTabBaseHistory,
            heldProject?.tabId === activeTab.id ? heldProject.messages : undefined,
            thisSessionSending,
        );
        if (isExpertTabActive) {
            // Expert tab: tab-state history (welcome seed + persisted conversation)
            // merged with live session events keyed by desktop-user:expert:<id>.
            // The floor applies to stored history as well as live events, so a
            // new LaTeX paper cannot render the previous paper's turns.
            const expertFloor = sessionFloorFor(activeTab.id, activeTab.sessionFloorMs);
            const expertHistory = projectHistory.filter((message: ChatMessage) => messageAfterSessionFloor(message, expertFloor));
            const liveExpertMessages = messages.filter((message: ChatMessage) => messageBelongsToSession(message, activeSessionKey) && messageAfterSessionFloor(message, expertFloor));
            if (liveExpertMessages.length === 0) return expertHistory;
            if (expertHistory.length === 0) {
                // After an explicit clear, ignore residual session events until the user sends again.
                return clearedProjectTabIdsRef.current.has(activeTab.id) ? expertHistory : liveExpertMessages;
            }
            return mergeProjectRoundHistory(expertHistory, expertHistory, liveExpertMessages, undefined, thisSessionSending);
        }
        const mergedProjectMessages = visibleProjectTranscript({
            history: projectHistory,
            live: messages,
            activeSessionKey,
            trustMissingTimeline: thisSessionSending,
            cleared: clearedProjectTabIdsRef.current.has(activeTab.id),
        });
        const activeProjectRound = findProjectRoundForTab(activeTab.id, activeTab.projectPath);
        if (!sending || !activeProjectRound) return mergedProjectMessages;
        // Only rows that name this session. A missing key used to match every
        // open task (messageBelongsToSessionOrLegacy), so another run's
        // unscoped tokens were painted into whichever tab was in front.
        const roundMessages = messages.slice(activeProjectRound.baseline).filter((message: ChatMessage) => messageBelongsToSession(message, activeSessionKey));
        if (roundMessages.length === 0) return mergedProjectMessages;
        return mergeProjectRoundHistory(mergedProjectMessages, mergedProjectMessages, roundMessages, undefined, thisSessionSending);
    }, [activeSessionKey, activeTab.id, activeTab.projectPath, activeTab.sessionFloorMs, findProjectRoundForTab, isExpertTabActive, isProjectTabActive, messages, panelSendInFlightSessionKeys, projectTabMessages, projectTabRouteVersion, rawBusySessionKeys, rawSendingSessionKey, sending]);
    const displayMessages = useMemo(
        () => collapseHostGoalChecklist(collapseDuplicatePendingUnfinishedSlots(rawDisplayMessages)),
        [rawDisplayMessages],
    );
    latestDisplayMessagesRef.current = displayMessages;
    displayMessagesForPlanRef.current = displayMessages as Array<{ role?: string; content?: string }>;
    const prevSendingRef = useRef(sending);
    // Length before the latest growth. A goal round can commit its messages one render before sending flips.
    const projectRoundMessageCountRef = useRef(messages.length);
    const latestMessageCountRef = useRef(messages.length);
    if (latestMessageCountRef.current !== messages.length) {
        const previousCount = latestMessageCountRef.current;
        latestMessageCountRef.current = messages.length;
        projectRoundMessageCountRef.current = messages.length < previousCount ? 0 : previousCount;
    }
    useEffect(() => {
        const heldProjectHistory = !sending ? projectStreamHistoryRef.current : null;
        if (heldProjectHistory?.tabId === activeTab.id) {
            const heldTabId = heldProjectHistory.tabId;
            const floor = sessionFloorFor(heldTabId, activeTab.sessionFloorMs);
            const expertTab = activeTab.type === "expert";
            setProjectTabMessages(prev => {
                if (activeTabIdRef.current !== heldTabId) return prev;
                const stored = getTabState(heldTabId)?.history;
                const next = commitHeldProjectTranscript(prev, stored, heldProjectHistory.messages);
                const floored = expertTab ? next.filter((message) => messageAfterSessionFloor(message, floor)) : next;
                return chatHistoriesEquivalent(prev, floored) ? prev : floored;
            });
        }
        if (!sending) projectStreamHistoryRef.current = null;
        const wasSending = prevSendingRef.current;
        prevSendingRef.current = sending;
        if (!wasSending && sending && isProjectTabActive && activeTab.projectPath && !findProjectRoundForTab(activeTab.id, activeTab.projectPath)) {
            const sessionKey = activeTab.sessionKey || projectSessionKey(activeTab.projectPath);
            if (sessionKey) {
                projectTabRoundsRef.current.set(sessionKey, {
                    tabId: activeTab.id,
                    projectPath: activeTab.projectPath,
                    sessionKey,
                    baseline: projectRoundMessageCountRef.current,
                    seq: projectTabRoundSeqRef.current,
                });
                setProjectTabRouteVersion(version => version + 1);
            }
        }
        if (wasSending && !sending && projectTabRoundsRef.current.size > 0) {
            const rounds = Array.from(projectTabRoundsRef.current.entries());
            for (const [roundKey, round] of rounds) {
                const roundSessionKey = round.sessionKey || roundKey;
                const newMessages = roundSessionKey
                    ? messages.slice(round.baseline).filter((message: ChatMessage) => messageBelongsToSession(message, roundSessionKey))
                    : [];
                if (round.tabId) {
                    const existingState = getTabState(round.tabId);
                    const savedHistory = Array.isArray(existingState?.history) ? existingState.history as ChatMessage[] : undefined;
                    const heldForRound = heldProjectHistory?.tabId === round.tabId ? heldProjectHistory.messages : undefined;
                    if (newMessages.length > 0 || (savedHistory && savedHistory.length > 0) || (heldForRound && heldForRound.length > 0)) {
                        // Fresh rows replace the same id. A copy that stopped earlier keeps the further coding trail.
                        if (isProjectTabActive && activeTab.id === round.tabId) {
                            setProjectTabMessages(prev => collapseDuplicatePendingUnfinishedSlots(mergeProjectRoundHistory(prev, savedHistory, newMessages, heldForRound)));
                        }
                        saveTabState(round.tabId, {
                            ...existingState,
                            history: collapseDuplicatePendingUnfinishedSlots(mergeProjectRoundHistory(savedHistory, savedHistory, newMessages, heldForRound)),
                        });
                        for (const m of newMessages) projectTabMsgIdsRef.current.add(m.id);
                    }
                }
                projectTabRoundsRef.current.delete(roundKey);
            }
            setProjectTabRouteVersion(version => version + 1);
            persistProjectTabMsgIds();
        }
    }, [activeTab.id, activeTab.projectPath, findProjectRoundForTab, getTabState, isProjectTabActive, messages, persistProjectTabMsgIds, projectTabMessages, saveTabState, sending]);
    const { loadProjectContext } = useProjectContextLoader();
    const setProjectTabPreparing = useCallback((tabId: string, preparing: boolean, mode: PendingProjectTabOpen["prepareMode"] = "restore-context") => {
        const currentRef = preparingProjectTabIdsRef.current;
        if (preparing) {
            currentRef.add(tabId);
        } else {
            currentRef.delete(tabId);
        }
        setPreparingProjectTabIds(prev => {
            const has = prev.has(tabId);
            if (has === preparing) return prev;
            const next = new Set(prev);
            if (preparing) next.add(tabId);
            else next.delete(tabId);
            return next;
        });
        setPreparingProjectTabModes(prev => {
            const current = prev.get(tabId);
            if (preparing && current === (mode || "restore-context")) return prev;
            if (!preparing && !prev.has(tabId)) return prev;
            const next = new Map(prev);
            if (preparing) next.set(tabId, mode || "restore-context");
            else next.delete(tabId);
            return next;
        });
    }, []);
    const finishProjectTabPreparing = useCallback((tabId: string, projectPath?: string) => {
        const timer = projectPrepareTimersRef.current.get(tabId);
        if (timer !== undefined) {
            window.clearTimeout(timer);
            projectPrepareTimersRef.current.delete(tabId);
        }
        setProjectTabPreparing(tabId, false);
        const deferred = deferredProjectInitialSendsRef.current.get(tabId) || [];
        deferredProjectInitialSendsRef.current.delete(tabId);
        for (const deferredSend of deferred) {
            void sendMessageForTabRef.current?.(deferredSend.text, {
                ...deferredSend.options,
                tabId,
                project_path: projectPath,
            });
        }
        const pendingRemote = pendingRemoteInitialSendRef.current.get(tabId);
        if (pendingRemote) {
            pendingRemoteInitialSendRef.current.delete(tabId);
            void sendMessageForTabRef.current?.(pendingRemote.text, {
                tabId,
                project_path: projectPath || pendingRemote.projectPath,
                ...userTurnDisplayOptions(pendingRemote.text),
            }).then((sent) => {
                if (sent === false) return;
                const current = getTabState(tabId);
                if (current?.pendingRemoteInitialMessage?.text === pendingRemote.text) {
                    saveTabState(tabId, { ...current, pendingRemoteInitialMessage: undefined });
                }
            }).catch((error) => console.warn("[AIAssistantPanel] pending remote initial send after prepare failed", {
                tabId,
                projectPath: projectPath || pendingRemote.projectPath,
                error,
            }));
        }
    }, [getTabState, saveTabState, setProjectTabPreparing]);
    // App callback upserts the sidebar; the direct binding is for isolated hosts.
    const registerAssistantTabTask = useCallback(async (tabType: string, tabIdentity: string, title: string, projectPath?: string) => {
        try {
            if (props.onEnsureAssistantTabTask) {
                await props.onEnsureAssistantTabTask(tabType, tabIdentity, title, projectPath);
                return true;
            }
            const created = await EnsureAssistantTabTask(tabType, tabIdentity, title, projectPath || "");
            return !!created?.project_path;
        } catch (error) {
            if (shouldBlockAssistantTabOpenOnTaskRegistration(tabType)) throw error;
            console.warn("[task_management] assistant tab task not registered:", error);
            return false;
        }
    }, [props.onEnsureAssistantTabTask]);

    const createProjectTabWithContext = useCallback((projectPath: string, taskTitle: string, options?: { prepareMode?: PendingProjectTabOpen["prepareMode"]; openIntent?: "activate" | "restore"; cloudWorkspaceId?: string; fileWorkspaceId?: string; agentMode?: PendingProjectTabOpen["agentMode"]; remoteHost?: string; remoteSafety?: "diagnosis"; remoteNeedsReconnect?: boolean; sessionKey?: string; focus?: boolean } | boolean) => {
        const sessionKey = typeof options === "object" ? String(options.sessionKey || "").trim() : "";
        const cloudWorkspaceId = typeof options === "object" ? String(options.cloudWorkspaceId || "").trim() : "";
        const fileWorkspaceId = typeof options === "object" ? String(options.fileWorkspaceId || "").trim() : "";
        const openIntent = typeof options === "object" ? options.openIntent : undefined;
        const tabExisted = sessionKey
            ? getTabs().some(tab => tab.type === "project" && tab.sessionKey === sessionKey)
            : hasProjectTab(projectPath, cloudWorkspaceId || undefined);
        const prepareMode = typeof options === "object" ? options.prepareMode : "restore-context";
        const agentMode = typeof options === "object" ? options.agentMode : undefined;
        const remoteHost = typeof options === "object" ? options.remoteHost : undefined;
        const remoteSafety = typeof options === "object" ? options.remoteSafety : undefined;
        const remoteNeedsReconnect = typeof options === "object" ? options.remoteNeedsReconnect : undefined;
        const startedAt = performance.now();
        // ACP mirrors stay on their external session. Any other session key
        // is the task owner, so the chip must read again after registration
        // publishes the task's working directory.
        const refreshOnSessionReady = prepareMode === "new-agent" || (sessionKey !== "" && !isACPAssistantSessionKey(sessionKey));
        const scheduleNewAgentReady = (readyTab: { id: string; projectPath?: string }, delayMs: number, reason: string, options?: { skipInitialOpenCheck?: boolean }) => {
            const isStillOpen = () => getTabs().some(openTab => openTab.id === readyTab.id && openTab.type === "project" && openTab.projectPath === readyTab.projectPath);
            if (!options?.skipInitialOpenCheck && !isStillOpen()) return;
            const existingTimer = projectPrepareTimersRef.current.get(readyTab.id);
            if (existingTimer !== undefined) window.clearTimeout(existingTimer);
            const timer = window.setTimeout(() => {
                projectPrepareTimersRef.current.delete(readyTab.id);
                if (!isStillOpen()) return;
                finishProjectTabPreparing(readyTab.id, readyTab.projectPath);
                console.info("[AIAssistantPanel] project tab prepared", { tabId: readyTab.id, projectPath: readyTab.projectPath, prepareMode, agentMode: agentMode || null, reason, elapsedMs: Math.round(performance.now() - startedAt) });
            }, Math.max(0, delayMs));
            projectPrepareTimersRef.current.set(readyTab.id, timer);
        };
		const tab = createProjectTab(projectPath, taskTitle, {
            agentMode,
            remoteHost,
            remoteSafety,
            remoteNeedsReconnect,
            sessionKey,
            openIntent, ...(typeof options === "object" && options.focus === false ? { focus: false } : {}),
            cloudWorkspaceId: cloudWorkspaceId || undefined,
            fileWorkspaceId: fileWorkspaceId || undefined,
            ...(refreshOnSessionReady ? {
                onSessionReady: (readyTab: { id: string; projectPath?: string }) => {
                    setProjectTabSessionReadyRevisions(previous => ({
                        ...previous,
                        [readyTab.id]: (previous[readyTab.id] || 0) + 1,
                    }));
                    if (prepareMode !== "new-agent") return;
                    scheduleNewAgentReady(readyTab, 0, "session-ready");
                },
            } : {}),
		});
		// ACP's owner and transcript live exclusively in its external session.
		// Never hydrate a path-owned project transcript/context into this mirror.
		if (tab && sessionKey) return tab;
		// A task can already have a restored tab entry when the user clicks its
		// row in task management (for example after application startup).  That
		// activation used to skip the whole restore branch below, leaving the
		// project tab blank even though the project-scoped conversation is still
		// available from the backend.  Keep the transcript restore independent
		// from whether the tab itself was newly created.
		const restoreBackendConversationIfNeeded = (): Promise<void> => {
			if (!tab?.projectPath || clearedProjectTabIdsRef.current.has(tab.id)) return Promise.resolve();
			const initialState = getTabState(tab.id);
			if (hasRestorableProjectConversation(withoutProjectContextMessages(initialState?.history))) {
				paintTranscriptIfViewEmpty(tab.id, initialState?.history);
				return Promise.resolve();
			}
			const inFlightOrLoaded = projectConversationHydrationByTabIdRef.current.get(tab.id);
			if (inFlightOrLoaded) return inFlightOrLoaded;
			const hydrationGeneration = projectConversationHydrationGenerationByTabIdRef.current.get(tab.id) || 0;

			let restore!: Promise<void>;
			restore = (async () => {
				try {
					const transcriptGeneration = backendTranscriptGeneration(tab.id);
					// A copied task seeds its visual transcript, including the
					// coding process list, inside CreateProjectTabSession.
					// Reading before that write sees an empty file and falls
					// through to conversation memory. Memory only has the
					// concatenated reasoning, so the tool rows disappear and
					// the slim copy is saved back over the seed.
					// The tracker resolves on failure as well; it does not reject.
					await waitForProjectTabSession(tab.id);
					if (clearedProjectTabIdsRef.current.has(tab.id)
						|| (projectConversationHydrationGenerationByTabIdRef.current.get(tab.id) || 0) !== hydrationGeneration
						|| !getTabs().some(openTab => openTab.id === tab.id && openTab.type === "project" && openTab.projectPath === tab.projectPath)) return;
					let session: unknown = null;
					try {
						session = await loadProjectTabConversation(tab.id);
					} catch (error) {
						console.warn("[AIAssistantPanel] failed to load tab session transcript", { tabId: tab.id, projectPath: tab.projectPath, error });
					}
					if (clearedProjectTabIdsRef.current.has(tab.id)
						|| (projectConversationHydrationGenerationByTabIdRef.current.get(tab.id) || 0) !== hydrationGeneration
						|| !getTabs().some(openTab => openTab.id === tab.id && openTab.type === "project" && openTab.projectPath === tab.projectPath)) return;
					// A row saved while the session file was loading stays in the
					// cache. Adopting still merges that tail after the file.
					// Returning here used to leave the tail on screen and skip
					// both the file and project memory.
					const adopted = adoptBackendTranscript(tab.id, Array.isArray(session) ? session : [], transcriptGeneration);
					if (adopted === null) return;
					if (hasRestorableProjectConversation(withoutProjectContextMessages(adopted))) {
						paintTranscriptIfViewEmpty(tab.id, adopted);
						return;
					}
					const restoredHistory = await loadProjectMemoryFallback(tab.projectPath!);
					if (restoredHistory.length === 0
						|| clearedProjectTabIdsRef.current.has(tab.id)
						|| (projectConversationHydrationGenerationByTabIdRef.current.get(tab.id) || 0) !== hydrationGeneration
						|| !getTabs().some(openTab => openTab.id === tab.id && openTab.type === "project" && openTab.projectPath === tab.projectPath)) return;
					const existing = getTabState(tab.id);
					const existingRows = withoutProjectContextMessages(existing?.history);
					// A turn saved while project memory was loading stays after
					// that memory. The checks above already left a transcript
					// that was there before the read alone.
					const nextHistory = hasRestorableProjectConversation(existingRows)
						? mergeChatMessages(restoredHistory, existingRows)
						: mergeChatMessages(existingRows, restoredHistory);
					saveTabState(tab.id, {
						...existing,
						history: nextHistory,
					});
					if (activeTabIdRef.current === tab.id) {
						setProjectTabMessages(nextHistory);
					}
				} catch (error) {
					console.warn("[AIAssistantPanel] failed to restore backend project history", { projectPath: tab.projectPath, error });
				} finally {
					// The message state, not this promise, records successful hydration.
					// Remove empty and failed results so a later activation can retry.
					if (projectConversationHydrationByTabIdRef.current.get(tab.id) === restore) {
						projectConversationHydrationByTabIdRef.current.delete(tab.id);
					}
				}
			})();
			projectConversationHydrationByTabIdRef.current.set(tab.id, restore);
			return restore;
		};
		if (tab && tab.projectPath && tabExisted) {
			// An activation request only focuses the already-open tab. Reloading
			// its transcript here would clobber a conversation the user is
			// actively reading. An empty view still catches up from the cache.
			if (openIntent === "activate") {
				paintTranscriptIfViewEmpty(tab.id, getTabState(tab.id)?.history);
				// The cache can be empty because the session file landed after
				// startup hydration, or an off-screen round never landed. The
				// restore no-ops when the cache already holds a transcript, so
				// this only retries the backend for a genuinely empty tab.
				void restoreBackendConversationIfNeeded();
				return tab;
			}
			void restoreBackendConversationIfNeeded();
			return tab;
		}
		if (tab && tab.projectPath && !tabExisted) {
            const projectPathForTab = tab.projectPath;
            setProjectTabPreparing(tab.id, true, prepareMode || "restore-context");
            console.info("[AIAssistantPanel] project tab preparing", { tabId: tab.id, projectPath: projectPathForTab, prepareMode: prepareMode || "restore-context" });
            if (prepareMode === "new-agent") {
                // A cloud workspace task opened as a new agent still owns its
                // backend conversation; hydrate it while the session prepares.
                void restoreBackendConversationIfNeeded();
                scheduleNewAgentReady(tab, 5000, "session-ready-timeout", { skipInitialOpenCheck: true });
                return tab;
            }
            const restorePromise = restoreBackendConversationIfNeeded();
            let contextSettledResolve!: () => void;
            const contextSettledPromise = new Promise<void>((resolve) => {
                contextSettledResolve = resolve;
            });
            // Run project context recall concurrently with session transcript hydration
            // while still applying the context card only after transcript restore settles.
            loadProjectContext(projectPathForTab, (msg) => {
                void restorePromise.then(() => {
                    if (clearedProjectTabIdsRef.current.has(tab.id)
                        || !getTabs().some(openTab => openTab.id === tab.id && openTab.type === "project" && openTab.projectPath === projectPathForTab)) return;
                    const existing = getTabState(tab.id);
                    const nextHistory = [msg, ...withoutProjectContextMessages(existing?.history)];
                    saveTabState(tab.id, {
                        ...existing,
                        history: nextHistory,
                    });
                    if (activeTabIdRef.current === tab.id) {
                        setProjectTabMessages(nextHistory);
                    }
                });
            }, () => {
                contextSettledResolve();
            });
            void Promise.all([restorePromise, contextSettledPromise]).then(() => {
                finishProjectTabPreparing(tab.id, projectPathForTab);
                console.info("[AIAssistantPanel] project tab prepared", { tabId: tab.id, projectPath: projectPathForTab, elapsedMs: Math.round(performance.now() - startedAt) });
            });
        }
        return tab;
    }, [adoptBackendTranscript, backendTranscriptGeneration, createProjectTab, finishProjectTabPreparing, getTabs, hasProjectTab, loadProjectContext, getTabState, loadProjectMemoryFallback, paintTranscriptIfViewEmpty, saveTabState, setProjectTabPreparing, waitForProjectTabSession]);

    // Mode B: VS Code programming agent → open/activate matching project tab so
    // acp- foreground rounds land in the same workspace session as the agent.
    useEffect(() => {
        const off = EventsOn("acp-mode-b-message", (payload: unknown) => {
            let data: any = payload;
            try {
                if (typeof payload === "string") data = JSON.parse(payload);
            } catch {
                return;
            }
            if (!data || data.role !== "user") return;
            const projectPath = normalizeProjectSessionPath(String(data.project_path || data.projectPath || ""));
            if (!projectPath) return;
            const sessionKey = String(data.session_key || data.sessionKey || "").trim();
            if (!sessionKey) return;
            void (async () => {
                try {
                    // VS Code reconnects on every GUI start and must not mint a sidebar row.
                    const tab = createProjectTabWithContext(projectPath, "VS Code / ACP", {
                        prepareMode: "restore-context",
                        agentMode: "coding_dev",
                        sessionKey,
                    });
                    if (tab?.id) activateTab(tab.id);
                    setActiveSessionKey(sessionKey);
                    logAIPanelDiagnostic({
                        event: "acp_mode_b_open_project",
                        projectPath,
                        sessionKey,
                        requestId: String(data.request_id || ""),
                        tabId: tab?.id || "",
                    });
                } catch (error) {
                    console.error("[task_management] open ACP assistant tab failed:", error);
                }
            })();
        });
        return () => {
            if (typeof off === "function") off();
            else EventsOff("acp-mode-b-message");
        };
    }, [activateTab, createProjectTabWithContext]);

    // MCP host: open the task tab for a task this GUI is running for another tool.
    // Chat stays a conversation tab. Only coding_dev asks for the programming agent.
    useEffect(() => {
        const off = EventsOn("mcp-host-message", (payload: unknown) => {
            let data: any = payload;
            try {
                if (typeof payload === "string") data = JSON.parse(payload);
            } catch {
                return;
            }
            if (!data || data.role !== "user") return;
            // 布宝 created or commanded this task from its workbench. The round
            // runs in the background while the user stays in the workbench, so
            // opening/activating the task tab here would yank them out of it.
            // The round itself is background-marked and stays offscreen until
            // that task's own tab is opened.
            if (data.background === true) return;
            const projectPath = normalizeProjectSessionPath(String(data.project_path || data.projectPath || ""));
            if (!projectPath) return;
            const sessionKey = String(data.session_key || data.sessionKey || "").trim();
            if (!sessionKey) return;
            const title = String(data.name || "").trim() || "MCP";
            const mode = String(data.mode || "");
            void (async () => {
                try {
                    const tab = createProjectTabWithContext(projectPath, title, {
                        prepareMode: "restore-context",
                        sessionKey,
                        ...(mode === "coding_dev" ? { agentMode: "coding_dev" as const } : {}),
                    });
                    if (tab?.id) activateTab(tab.id);
                    setActiveSessionKey(sessionKey);
                    logAIPanelDiagnostic({
                        event: "mcp_host_open_project",
                        projectPath,
                        sessionKey,
                        requestId: String(data.request_id || ""),
                        tabId: tab?.id || "",
                    });
                } catch (error) {
                    console.error("[task_management] open MCP assistant tab failed:", error);
                }
            })();
        });
        return () => {
            if (typeof off === "function") off();
            else EventsOff("mcp-host-message");
        };
    }, [activateTab, createProjectTabWithContext]);

    const messagesLengthRef = useRef(messages.length);
    messagesLengthRef.current = messages.length;
    const sendMessageForTab = useCallback(async (text: string, options?: Record<string, unknown>): Promise<boolean> => {
        const modelWrite = taskModelWhenSaved?.(); if (modelWrite) await modelWrite;
        // Queue sends carry their durable session owner explicitly. Keep this
        // panel-only routing hint out of the backend payload after using it.
        const queueSessionKey = typeof options?.queue_session_key === "string" ? options.queue_session_key.trim() : "";
        const sendOptions = { ...(options || {}) };
        delete sendOptions.queue_session_key;
        const queuedExpertId = expertIdFromSessionKey(queueSessionKey) || undefined;
        const forceLocalQueueRoute = queueSessionKey === "desktop-user";
        const optionProjectPath = typeof sendOptions.project_path === "string" ? sendOptions.project_path : undefined;
        const optionTabId = typeof sendOptions.tabId === "string" ? sendOptions.tabId : undefined;
        const liveActiveTab = activeTabRef.current;
        // An expert task key embeds its workspace path. That path is not a
        // project-tab send: the expert route owns it. Treating it as a project
        // path would drop expert_id and run the turn on desktop-user:<path>.
        const activeRouteKey = getActiveSessionKey();
        const queuedProjectPath = isExpertSessionKey(queueSessionKey) ? undefined : (projectPathFromSessionKey(queueSessionKey) || undefined);
        const queuedExpertPath = isExpertSessionKey(queueSessionKey) ? (projectPathFromSessionKey(queueSessionKey) || undefined) : undefined;
        const projectTabOwnsThisExpertQueue = projectTabOwnsExpertQueue(liveActiveTab.type, queueSessionKey);
        const activeSessionProjectPath = isExpertSessionKey(activeRouteKey) ? undefined : (projectPathFromSessionKey(activeRouteKey) || undefined);
        const resolvedACPProjectPath = queueSessionKey.startsWith("desktop-user:acp:")
            ? getTabs().find(tab => tab.type === "project" && tab.sessionKey === queueSessionKey)?.projectPath
            : undefined;
        const resolvedProjectPath = queuedProjectPath
			|| resolvedACPProjectPath
            || optionProjectPath
            || (projectTabOwnsThisExpertQueue ? (queuedExpertPath || (liveActiveTab.type === "project" ? liveActiveTab.projectPath : undefined)) : undefined)
            || (!forceLocalQueueRoute && !queuedExpertId && liveActiveTab.type === "project" ? liveActiveTab.projectPath : undefined)
            || (!forceLocalQueueRoute && !queuedExpertId ? activeSessionProjectPath : undefined)
            || undefined;
        const resolvedTab = resolvedProjectPath
            ? getTabs().find(t => t.type === "project" && t.projectPath === resolvedProjectPath)
            : undefined;
        const resolvedTabId = optionTabId || resolvedTab?.id || (liveActiveTab.type === "project" ? liveActiveTab.id : undefined);
        const activeExpertOwnsSend = liveActiveTab.type === "expert" && !queuedProjectPath && !optionProjectPath;
        const expertRouteOwnsSend = !projectTabOwnsThisExpertQueue && (!!queuedExpertId || activeExpertOwnsSend);
        const isProjectSend = !!resolvedProjectPath && !expertRouteOwnsSend;
        const resolvedExpertId = queuedExpertId || (!forceLocalQueueRoute && liveActiveTab.type === "expert" ? liveActiveTab.expertId : undefined);
        // Reset commands must wipe the target session's transcript and durable
        // history. Sending them as chat only clears backend memory and leaves
        // the previous turns on screen (and restorable from tab snapshots).
        if (isHistoryResetCommandText(text)) {
            if (isProjectSend && resolvedProjectPath) {
                const targetIsActive = liveActiveTab.type === "project" && (
                    resolvedTabId === liveActiveTab.id
                    || liveActiveTab.projectPath === resolvedProjectPath
                );
                if (targetIsActive) {
                    await clearActiveHistory();
                    return true;
                }
                if (resolvedTabId) {
                    clearTabConversation(resolvedTabId);
                    clearedProjectTabIdsRef.current.add(resolvedTabId);
                    projectConversationHydrationGenerationByTabIdRef.current.set(
                        resolvedTabId,
                        (projectConversationHydrationGenerationByTabIdRef.current.get(resolvedTabId) || 0) + 1,
                    );
                    projectConversationHydrationByTabIdRef.current.delete(resolvedTabId);
                    preparingProjectTabIdsRef.current.delete(resolvedTabId);
                    setPreparingProjectTabIds(prev => {
                        if (!prev.has(resolvedTabId)) return prev;
                        const next = new Set(prev);
                        next.delete(resolvedTabId);
                        return next;
                    });
                    const sessionKey = resolvedTab?.sessionKey || projectSessionKey(resolvedProjectPath);
                    let roundsChanged = false;
                    if (sessionKey && projectTabRoundsRef.current.has(sessionKey)) {
                        projectTabRoundsRef.current.delete(sessionKey);
                        roundsChanged = true;
                    }
                    for (const [key, detached] of detachedProjectRoundsRef.current) {
                        if (detached.tabId === resolvedTabId) {
                            detachedProjectRoundsRef.current.delete(key);
                            roundsChanged = true;
                        }
                    }
                    if (roundsChanged) {
                        setProjectTabRouteVersion(version => version + 1);
                        setDetachedProjectRoundVersion(version => version + 1);
                    }
                    if (sessionKey) {
                        forgetAIAssistantSessionRounds(sessionKey);
                        resetContextWindowUsage(sessionKey);
                        resetLastTurnUsage(sessionKey);
                        const projectContextKey = projectSessionKey(resolvedProjectPath);
                        if (projectContextKey && projectContextKey !== sessionKey) {
                            resetContextWindowUsage(projectContextKey);
                            resetLastTurnUsage(projectContextKey);
                        }
                        await ensureProjectSessionHistoryCleared(sessionKey);
                    }
                    return true;
                }
            }
            if (resolvedExpertId) {
                if (liveActiveTab.type === "expert" && liveActiveTab.expertId === resolvedExpertId) {
                    await clearActiveHistory();
                    return true;
                }
                const expertTab = getTabs().find(tab => tab.type === "expert" && tab.expertId === resolvedExpertId);
                const expertTabId = optionTabId || expertTab?.id;
                if (expertTabId) {
                    clearTabConversation(expertTabId);
                    clearedProjectTabIdsRef.current.add(expertTabId);
                }
                const sessionKey = expertTaskSessionKey(resolvedExpertId, expertTab?.projectPath || (liveActiveTab.type === "expert" ? liveActiveTab.projectPath : ""));
                if (sessionKey) {
                    forgetAIAssistantSessionRounds(sessionKey);
                    resetContextWindowUsage(sessionKey);
                    resetLastTurnUsage(sessionKey);
                    ClearAIAssistantHistoryForSession(sessionKey).catch(() => {});
                }
                return true;
            }
            // VE/group (and the visible local tab) own the composer here — match
            // the title-bar eraser. A queued local reset while another session is
            // showing must not call clearActiveHistory, or it would wipe that tab.
            if (liveActiveTab.type === "ve" || liveActiveTab.type === "group" || liveActiveTab.type === "local" || liveActiveTab.id === "local") {
                await clearActiveHistory();
            } else {
                await clearHistory();
            }
            return true;
        }
        // Local tab sends open a task. A card uiAction and /branch stay on this session.
        if (liveActiveTab.type === "local" && !isProjectSend && !expertRouteOwnsSend && sendOptions.uiAction !== true && !isConversationBranchCommandText(text) && !isConversationBranchCommandText(typeof sendOptions.displayText === "string" ? sendOptions.displayText : "")) {
            const launch = launchNewTaskFromTextRef.current;
            if (!launch) return false;
            const visible = typeof sendOptions.displayText === "string" ? sendOptions.displayText.trim() : "";
            const paths = (Array.isArray(sendOptions.displayAttachments) ? sendOptions.displayAttachments : []).map((item) => (
                item && typeof item === "object" ? String((item as { filePath?: unknown }).filePath || "").trim() : ""
            )).filter((path) => path.length > 0);
            return launch(visible || (paths.length > 0 ? "" : text.trim()), paths.length > 0 ? paths : undefined);
        }
        // ACP owns the turn lifecycle outside the desktop project assistant.
        // Its mirror may share a working directory with a normal project tab, so
        // never let composer input fall through to that path-owned conversation.
        if (liveActiveTab.type === "project" && isACPAssistantSessionKey(liveActiveTab.sessionKey)) {
            return Promise.resolve(false);
        }
        if (isProjectSend && resolvedProjectPath) {
            // Re-acquire the Hub writer lease before the first command on a
            // cloud-workspace tab. This is the single gate for every project
            // send — manual input, queued auto-drain, and deferred initial
            // sends all pass through here; the helper dedups repeat calls once
            // the lease is held (or while one resume is still in flight).
            // Returning false keeps the caller's draft/queue entry intact.
            const leaseWorkspaceId = cloudWorkspaceIdFromTab({
                cloudWorkspaceId: resolvedTab?.cloudWorkspaceId,
                fileWorkspaceId: resolvedTab?.fileWorkspaceId,
                projectPath: resolvedProjectPath,
            });
            if (leaseWorkspaceId) {
                const lease = await ensureCloudWorkspaceLeaseBeforeSend({
                    workspaceId: leaseWorkspaceId,
                    projectPath: resolvedProjectPath,
                    resume: ResumeCloudWorkspaceTask,
                });
                if (!lease.ok) {
                    console.warn("[AIAssistantPanel] cloud workspace lease recovery failed; send blocked", {
                        projectPath: resolvedProjectPath,
                        workspaceId: leaseWorkspaceId,
                        error: lease.error || "",
                    });
                    return false;
                }
            }
            const sessionKey = resolvedTab?.sessionKey || projectSessionKey(resolvedProjectPath);
            const pendingClear = sessionHistoryClearPromisesRef.current.get(sessionKey);
            const retryFailedClear = !pendingClear && failedSessionHistoryClearRef.current.has(sessionKey);
            const canDeferForClear = !!resolvedTabId
                && getTabs().some(openTab => (
                    openTab.id === resolvedTabId
                    && openTab.type === "project"
                    && openTab.projectPath === resolvedProjectPath
                ));
            const clearBarrier = pendingClear || (retryFailedClear
                ? ensureProjectSessionHistoryCleared(sessionKey)
                : undefined);
            if (clearBarrier) {
                if (!canDeferForClear) return Promise.resolve(false);
                // Keep this send bound to the tab that the user was viewing when
                // it was submitted. A later tab switch, close, or task deletion
                // must not retarget the prompt once the clear settles.
                const tabIdAtSubmit = resolvedTabId;
                return clearBarrier.then((cleared) => {
                    // If backend clearing failed, reject the queued prompt rather
                    // than attaching it to the pre-clear conversation context.
                    if (!cleared) return false;
                    const tabIsStillOpen = !!tabIdAtSubmit && getTabs().some(openTab => (
                        openTab.id === tabIdAtSubmit
                        && openTab.type === "project"
                        && openTab.projectPath === resolvedProjectPath
                    ));
                    if (!tabIsStillOpen) return false;
                    clearedProjectTabIdsRef.current.delete(tabIdAtSubmit);
                    return sendMessageForTab(text, {
                        ...sendOptions,
                        tabId: tabIdAtSubmit,
                        project_path: resolvedProjectPath,
                    });
                });
            }
            if (resolvedTabId) clearedProjectTabIdsRef.current.delete(resolvedTabId);
            if (isCodingWorkbenchHydrationSuppressed(resolvedProjectPath)) {
                codingWorkbenchIgnoreProjectRef.current = "";
            }
            const mergedOptions: Record<string, unknown> = {
                ...sendOptions,
                tabId: resolvedTabId,
                project_path: resolvedProjectPath,
            };
            // An older expert task is shown on a project tab. Its running turn
            // lives on the task session, so this send has to join that session.
            const archivedExpertKey = expertSessionForProjectTask(taskListProp, resolvedProjectPath)
                || (projectTabOwnsThisExpertQueue ? queueSessionKey : "");
            const archivedExpertId = expertIdFromSessionKey(archivedExpertKey);
            if (archivedExpertId) mergedOptions.expert_id = archivedExpertId;
            const personaExpertId = projectSendExpertId(mergedOptions.expert_id, resolvedTab, liveActiveTab, taskListProp);
            if (personaExpertId) mergedOptions.expert_id = personaExpertId;
			// ACP turns are already executing through the external host. Never route
			// a queued UI action into the path-owned desktop project conversation.
			if (queueSessionKey.startsWith("desktop-user:acp:")) {
				return Promise.resolve(false);
			}
            const pendingIMCompletion = resolvedTabId ? getTabState(resolvedTabId)?.pendingIMCompletion : undefined;
            if (pendingIMCompletion) {
                if (!mergedOptions.im_platform) mergedOptions.im_platform = pendingIMCompletion.platform;
                if (!mergedOptions.im_target_uid) mergedOptions.im_target_uid = pendingIMCompletion.targetUID;
				if (mergedOptions.im_is_group === undefined) mergedOptions.im_is_group = pendingIMCompletion.isGroup;
                if (!mergedOptions.im_task_title) mergedOptions.im_task_title = pendingIMCompletion.taskTitle;
            }
            const contextTabId = String(mergedOptions.tabId || '');
            const heldHistory = projectStreamHistoryRef.current;
            const contextHistory = contextTabId === liveActiveTab.id
                ? projectTranscriptBase(projectTabMessages, heldHistory?.tabId === contextTabId ? heldHistory.messages : undefined, true)
                : ((getTabState(contextTabId)?.history || []) as ChatMessage[]);
            (mergedOptions as Record<string, unknown>).recentMessages = buildProjectTabRecentMessages(contextHistory);
            console.info("[AIAssistantPanel] send route project", {
                tabId: mergedOptions.tabId,
                projectPath: mergedOptions.project_path,
                activeTabId: liveActiveTab.id,
                activeTabType: liveActiveTab.type,
                activeSessionProjectPath: activeSessionProjectPath || undefined,
                textLength: text.trim().length,
                recentMessages: Array.isArray((mergedOptions as Record<string, unknown>).recentMessages) ? ((mergedOptions as Record<string, unknown>).recentMessages as unknown[]).length : 0,
            });
            logAIPanelDiagnostic({
                event: "send_route_project",
                tabId: mergedOptions.tabId,
                projectPath: mergedOptions.project_path,
                activeTabId: liveActiveTab.id,
                activeTabType: liveActiveTab.type,
                activeSessionProjectPath: activeSessionProjectPath || "",
                textLength: text.trim().length,
                recentMessages: Array.isArray((mergedOptions as Record<string, unknown>).recentMessages) ? ((mergedOptions as Record<string, unknown>).recentMessages as unknown[]).length : 0,
            });
            const roundSeq = projectTabRoundSeqRef.current + 1;
            projectTabRoundSeqRef.current = roundSeq;
            const roundKey = archivedExpertKey || projectSessionKey(resolvedProjectPath);
            if (roundKey) {
                projectTabRoundsRef.current.set(roundKey, {
                    tabId: typeof mergedOptions.tabId === "string" ? mergedOptions.tabId : null,
                    projectPath: resolvedProjectPath,
                    sessionKey: roundKey,
                    baseline: messagesLengthRef.current,
                    seq: roundSeq,
                });
                setProjectTabRouteVersion(version => version + 1);
            }
            if (archivedExpertKey) markPanelSendInFlight(archivedExpertKey, true);
            return sendMessage(text, mergedOptions).then((sent: boolean) => {
                const currentRound = roundKey ? projectTabRoundsRef.current.get(roundKey) : undefined;
                if (sent === false && currentRound?.seq === roundSeq) {
                    projectTabRoundsRef.current.delete(roundKey);
                    setProjectTabRouteVersion(version => version + 1);
                }
                if (sent !== false && pendingIMCompletion && resolvedTabId) {
                    const current = getTabState(resolvedTabId);
                    if (current?.pendingIMCompletion) {
                        saveTabState(resolvedTabId, { ...current, pendingIMCompletion: undefined });
                    }
                }
                return sent;
            }, (err: unknown) => {
                const currentRound = roundKey ? projectTabRoundsRef.current.get(roundKey) : undefined;
                if (currentRound?.seq === roundSeq) {
                    projectTabRoundsRef.current.delete(roundKey);
                    setProjectTabRouteVersion(version => version + 1);
                }
                throw err;
            }).finally(() => {
                if (archivedExpertKey) markPanelSendInFlight(archivedExpertKey, false);
            });
        }
        if (resolvedExpertId) {
            // The backend session is desktop-user:expert:<id>:task:<path> when
            // this tab has a task. The persona still comes from expert_id.
            const expertTab = getTabs().find(tab => tab.type === "expert" && tab.expertId === resolvedExpertId);
            const expertTabId = optionTabId || expertTab?.id || (liveActiveTab.type === "expert" ? liveActiveTab.id : undefined);
            if (expertTabId) clearedProjectTabIdsRef.current.delete(expertTabId);
            const mergedOptions: Record<string, unknown> = {
                ...sendOptions,
                tabId: expertTabId,
                expert_id: resolvedExpertId,
            };
            const expertProjectPath = String(queuedExpertPath || expertTab?.projectPath || (liveActiveTab.type === "expert" ? liveActiveTab.projectPath : "") || "").trim();
            if (expertProjectPath) mergedOptions.project_path = expertProjectPath;
            const expertKey = expertTaskSessionKey(resolvedExpertId, expertProjectPath);
            const expertFloor = sessionFloorFor(String(expertTabId || ""), expertTab?.sessionFloorMs ?? (liveActiveTab.type === "expert" ? liveActiveTab.sessionFloorMs : undefined));
            const expertHeld = projectStreamHistoryRef.current;
            const expertHistory = (expertTabId === liveActiveTab.id
                ? projectTranscriptBase(projectTabMessages, expertHeld?.tabId === expertTabId ? expertHeld.messages : undefined, true)
                : (((expertTabId ? getTabState(expertTabId)?.history : []) || []) as ChatMessage[])
            ).filter((message: ChatMessage) => messageAfterSessionFloor(message, expertFloor));
            (mergedOptions as Record<string, unknown>).recentMessages = buildProjectTabRecentMessages(expertHistory as ChatMessage[]);
            console.info("[AIAssistantPanel] send route expert", {
                tabId: expertTabId,
                expertId: resolvedExpertId,
                sessionKey: expertKey,
                textLength: text.trim().length,
            });
            logAIPanelDiagnostic({
                event: "send_route_expert",
                tabId: expertTabId,
                expertId: resolvedExpertId,
                sessionKey: expertKey,
                textLength: text.trim().length,
            });
            markPanelSendInFlight(expertKey, true);
            return sendMessage(text, mergedOptions).finally(() => markPanelSendInFlight(expertKey, false));
        }
        const activeProjectRounds = Array.from(projectTabRoundsRef.current.values());
        console.info("[AIAssistantPanel] send route local", {
            activeTabId: liveActiveTab.id,
            textLength: text.trim().length,
            detachedProjectTabIds: activeProjectRounds.map(round => round.tabId).filter(Boolean),
            detachedProjectPaths: activeProjectRounds.map(round => round.projectPath).filter(Boolean),
        });
        logAIPanelDiagnostic({
            event: "send_route_local",
            activeTabId: liveActiveTab.id,
            activeTabType: liveActiveTab.type,
            activeSessionProjectPath: activeSessionProjectPath || "",
            textLength: text.trim().length,
            detachedProjectTabId: activeProjectRounds.map(round => round.tabId).filter(Boolean).join(","),
            detachedProjectPath: activeProjectRounds.map(round => round.projectPath).filter(Boolean).join(","),
        });
        const localSessionKey = 'desktop-user';
        markPanelSendInFlight(localSessionKey, true);
        // Only include tabId for tabs that can own a workflow preview (local/project).
        // VE/group tabs don't run workflows — sending their tab ID would overwrite
        // the local tab's event_scope_id mapping on the backend.
        const localTab = forceLocalQueueRoute ? getTabs().find(tab => tab.type === "local") : liveActiveTab;
        const shouldIncludeTabScope = !!localTab && canShowAssistantCodingPreviewForTab(localTab);
        const localOptions = shouldIncludeTabScope
            ? { ...sendOptions, tabId: localTab.id }
            : sendOptions;
        const localSend = sendMessage(text, localOptions as any);
        return localSend.finally(() => markPanelSendInFlight(localSessionKey, false));
    }, [clearActiveHistory, clearHistory, clearTabConversation, ensureProjectSessionHistoryCleared, getTabState, getTabs, markPanelSendInFlight, messages, persistProjectTabMsgIds, projectTabMessages, resetContextWindowUsage, resetLastTurnUsage, saveTabState, sendMessage, taskListProp, taskModelWhenSaved]);
    sendMessageForTabRef.current = sendMessageForTab;
    const sendProjectMessageAfterPrepare = useCallback((text: string, options?: Record<string, unknown>): Promise<boolean> => {
        const tabId = typeof options?.tabId === "string" ? options.tabId : "";
        const projectPath = typeof options?.project_path === "string" ? options.project_path : "";
        if (tabId && projectPath && preparingProjectTabIdsRef.current.has(tabId)) {
            const deferred = deferredProjectInitialSendsRef.current.get(tabId) || [];
            deferred.push({ text, options });
            deferredProjectInitialSendsRef.current.set(tabId, deferred);
            console.info("[AIAssistantPanel] defer project send until prepare completes", { tabId, projectPath, textLength: text.trim().length });
            return Promise.resolve(true);
        }
        return sendMessageForTab(text, options);
    }, [sendMessageForTab]);
    const closeTabWithProjectCleanup = useCallback((tabId: string, options?: { suppressNewTaskGuide?: boolean }) => closeAssistantProjectTab(tabId, {
        getTabs, getTabState, saveTabState, closeTab, messages,
        activeTabIdRef, latestDisplayMessagesRef, latestProjectCloseSnapshotRef, clearedProjectTabIdsRef,
        projectConversationHydrationGenerationByTabIdRef, projectConversationHydrationByTabIdRef,
        projectTabRoundsRef, detachedProjectRoundsRef, projectTabMsgIdsRef, projectPrepareTimersRef,
        deferredProjectInitialSendsRef, pendingRemoteInitialSendRef, previewStateMapRef, previewOwnerTabRef,
        previewOwnerResetPendingRef, skillRecordingTabId, setSkillRecordingTabId, abandonSkillRecording, setProjectTabPreparing,
        setProjectTabRouteVersion, setDetachedProjectRoundVersion, persistProjectTabMsgIds,
    }, options), [abandonSkillRecording, closeTab, getTabState, getTabs, messages, persistProjectTabMsgIds, saveTabState, setDetachedProjectRoundVersion, setProjectTabPreparing, setProjectTabRouteVersion, setSkillRecordingTabId, skillRecordingTabId]);
    const idleTaskSwitchRef = useRef<IdleTaskSwitchContext | null>(null);
    const dismissCoveredNewTaskRef = useRef<(() => void) | null>(null);
    const activateSwitchingTab = useCallback((tabId: string) => {
        if (remoteAssistantActive()) remoteAssistantClose();
        dismissCoveredNewTaskRef.current?.(); releaseIdleTaskTabs(idleTaskSwitchRef.current, { nextTabId: tabId });
        activateTab(tabId);
        // Already-open task: the click does not change tabs when this one is
        // current, so the switch effect never re-reads a transcript that
        // landed in the cache after the empty snapshot.
        paintTranscriptIfViewEmpty(tabId, getTabState(tabId)?.history);
    }, [activateTab, getTabState, paintTranscriptIfViewEmpty]);
    // Any tab activation retires the covered remote view (see hook doc).
    useRemoteCoverRetireOnTabActivate(tabState.activeTabId);
    const createProjectTabFromSearch = useCallback((
        projectPath: string,
        taskTitle: string,
        options?: {
            autoSend?: boolean;
            agentMode?: "coding_dev" | "remote_coding_dev";
            remoteHost?: string;
            remoteSafety?: "diagnosis";
            tags?: string[];
        },
    ) => {
        const agentMode = options?.agentMode || agentModeFromTaskTags(options?.tags);
        const remoteHost = options?.remoteHost || remoteHostFromTaskTags(options?.tags);
        // Await Ensure before opening the tab so the first user message cannot
        // race past sticky re-arm (history/search restore of pure coding).
        // Also re-arm when tags are missing but sticky/index still classifies
        // the path as pure coding (Ensure returns kind).
        void (async () => {
            const tabExistedInList = hasProjectTab(projectPath);
            let resolvedMode = agentMode;
            let resolvedHost = remoteHost;
            let resolvedRemoteSafety = options?.remoteSafety;
            let remoteNeedsReconnect = false;
            try {
                const arm = await EnsureCodingWorkbenchArmed(projectPath);
                if (!resolvedMode) {
                    if (arm?.kind === "remote") resolvedMode = "remote_coding_dev";
                    else if (arm?.kind === "local") resolvedMode = "coding_dev";
                }
                if (resolvedMode === "remote_coding_dev") {
                    remoteNeedsReconnect = !!(arm?.needs_reconnect);
                    resolvedRemoteSafety = arm?.remote_safety === "diagnosis" ? "diagnosis" : resolvedRemoteSafety;
                    if (!resolvedHost && arm?.remote_host) {
                        resolvedHost = arm.remote_host;
                    }
                }
            } catch (err) {
                console.warn("[AIAssistantPanel] EnsureCodingWorkbenchArmed from search failed", err);
                if (resolvedMode === "remote_coding_dev") remoteNeedsReconnect = true;
            }
            // Search can surface ordinary project memory in addition to Task
            // Management rows. Register it before creating a secondary project
            // tab so that every newly opened tab has a durable task-list entry.
            if (!tabExistedInList) {
                try {
                    if (!await registerAssistantTabTask("project", projectPath, taskTitle, projectPath)) return;
                } catch (error) {
                    console.error("[task_management] create project assistant task failed:", error);
                    return;
                }
            }
            dismissCoveredNewTaskRef.current?.(); releaseIdleTaskTabs(idleTaskSwitchRef.current, { projectPath });
            const tab = createProjectTabWithContext(projectPath, taskTitle, {
                prepareMode: "restore-context",
                agentMode: resolvedMode,
                remoteHost: resolvedHost,
                remoteSafety: resolvedMode === "remote_coding_dev" ? resolvedRemoteSafety : undefined,
                remoteNeedsReconnect: resolvedMode === "remote_coding_dev" ? remoteNeedsReconnect : undefined,
            });
            if (!tab || !options?.autoSend || tabExistedInList) return;
            const existingState = getTabState(tab.id);
            const hasExistingConversation = existingState?.history?.some((m: any) => m && (m.role === "user" || m.role === "assistant"));
            if (!hasExistingConversation) {
                void sendProjectMessageAfterPrepare(taskTitle, { tabId: tab.id, project_path: tab.projectPath });
            }
        })();
        return null;
    }, [createProjectTabWithContext, getTabState, hasProjectTab, registerAssistantTabTask, sendProjectMessageAfterPrepare]);
    const closeProjectTabByPath = useCallback((projectPath: string) => {
        const normalizedPath = normalizeProjectSessionPath(projectPath);
        // Live cloud tabs may sit on a cache path; also match by workspace id.
        const wsId = cloudWorkspaceIdFromPath(projectPath);
        const tab = getTabs().find(t => t.type === "project" && (normalizeProjectSessionPath(t.projectPath) === normalizedPath
            || (!!wsId && (t.cloudWorkspaceId === wsId || cloudWorkspaceIdFromPath(t.projectPath) === wsId))));
        if (tab) { console.info("[AIAssistantPanel] closing project tab", { projectPath, tabId: tab.id }); closeTabWithProjectCleanup(tab.id); }
    }, [closeTabWithProjectCleanup, getTabs]);
    useEffect(() => {
        const off = EventsOn(EVENT_PROJECT_TASK_CLOSED, (projectPath: string) => {
            if (typeof projectPath === "string" && projectPath.trim()) {
                closeProjectTabByPath(projectPath);
            }
        });
        return () => {
            if (typeof off === "function") off();
            else EventsOff(EVENT_PROJECT_TASK_CLOSED);
        };
    }, [closeProjectTabByPath]);
    useProjectTaskActivateEvent({ activateTab: activateSwitchingTab, getTabs });
    useEffect(() => {
        const offDeleted = EventsOn(EVENT_PROJECT_TASK_DELETED, (projectPath: string) => {
            if (typeof projectPath === "string" && projectPath.trim()) {
                const normalizedPath = normalizeProjectSessionPath(projectPath);
                for (const tab of getTabs()) {
                    if (tab.type !== "project" || normalizeProjectSessionPath(tab.projectPath) !== normalizedPath) continue;
                    projectConversationHydrationGenerationByTabIdRef.current.set(
                        tab.id,
                        (projectConversationHydrationGenerationByTabIdRef.current.get(tab.id) || 0) + 1,
                    );
                    projectConversationHydrationByTabIdRef.current.delete(tab.id);
                }
                purgeDeletedProjectTabLocalCache(projectPath);
                discardDeletedProjectTabs(projectPath);
            }
        });
        const offExpertDeleted = EventsOn(EVENT_EXPERT_TASK_DELETED, (expertId: string) => {
            if (typeof expertId === "string" && expertId.trim()) {
                purgeDeletedExpertTabLocalCache(expertId);
                discardDeletedExpertTabs(expertId);
            }
        });
        const offExpertRetired = EventsOn(EVENT_EXPERT_TASK_RETIRED, (expertId: string) => {
            if (typeof expertId === "string" && expertId.trim()) {
                purgeDeletedExpertTabLocalCache(expertId);
                // The backend already promoted the next task's transcript into
                // this session; clearing it here would discard that handoff.
                discardDeletedExpertTabs(expertId, { keepBackendSession: true });
                // Seed the closed-tab cache so reopening the expert shows the
                // promoted conversation instead of an empty page.
                hydrateClosedExpertTabHistory(expertId);
            }
        });
        return () => {
            if (typeof offDeleted === "function") offDeleted();
            else EventsOff(EVENT_PROJECT_TASK_DELETED);
            if (typeof offExpertDeleted === "function") offExpertDeleted();
            else EventsOff(EVENT_EXPERT_TASK_DELETED);
            if (typeof offExpertRetired === "function") offExpertRetired();
            else EventsOff(EVENT_EXPERT_TASK_RETIRED);
        };
    }, [discardDeletedExpertTabs, discardDeletedProjectTabs, getTabs, hydrateClosedExpertTabHistory]);
    // A task transfer replaces the destination task's durable transcript from
    // outside its tab: the cloud task is created (and its tab opened) before
    // the backend copies the source chat over. Re-hydrate only a tab that is
    // still blank so an active conversation is never overwritten by the
    // backend snapshot.
    useEffect(() => {
        const off = EventsOn(EVENT_PROJECT_TASK_HISTORY_UPDATED, (projectPath: string) => {
            const target = normalizeProjectSessionPath(typeof projectPath === "string" ? projectPath : "");
            if (!target) return;
            const targetTabs = getTabs().filter(candidate => candidate.type === "project" && normalizeProjectSessionPath(candidate.projectPath) === target);
            for (const tab of targetTabs) {
                if (!tab.id || clearedProjectTabIdsRef.current.has(tab.id)) continue;
                const state = getTabState(tab.id);
                if (hasRestorableProjectConversation(withoutProjectContextMessages(state?.history))) continue;
                projectConversationHydrationGenerationByTabIdRef.current.set(
                    tab.id,
                    (projectConversationHydrationGenerationByTabIdRef.current.get(tab.id) || 0) + 1,
                );
                projectConversationHydrationByTabIdRef.current.delete(tab.id);
                void (async () => {
                    try {
                        const restored = await loadProjectMemoryFallback(target);
                        if (restored.length === 0) return;
                        if (!getTabs().some(openTab => openTab.id === tab.id && openTab.type === "project" && normalizeProjectSessionPath(openTab.projectPath) === target)) return;
                        const existing = getTabState(tab.id);
                        const existingRows = withoutProjectContextMessages(existing?.history);
                        const nextHistory = hasRestorableProjectConversation(existingRows)
                            ? mergeChatMessages(restored, existingRows)
                            : mergeChatMessages(existingRows, restored);
                        saveTabState(tab.id, { ...existing, history: nextHistory });
                        if (activeTabIdRef.current === tab.id) setProjectTabMessages(nextHistory);
                    } catch (error) {
                        console.warn("[AIAssistantPanel] failed to restore transferred task history", { projectPath: target, error });
                    }
                })();
            }
        });
        return () => {
            if (typeof off === "function") off();
            else EventsOff(EVENT_PROJECT_TASK_HISTORY_UPDATED);
        };
    }, [getTabState, getTabs, loadProjectMemoryFallback, saveTabState]);
    // Keep the AI panel task switcher consistent with the sidebar task list:
    // any open project tab that NO task-list row claims (e.g. its delete/hide
    // event fired while the GUI was not listening) is reaped by the tab
    // manager with close semantics. Rows that exist but are sidebar-invisible
    // still claim their tabs — invisibility is a view decision, not deletion.
    // Gated on the first ListTasks having settled: a slow initial load must
    // not prune legitimate tabs against a not-yet-populated list.
    useEffect(() => {
        if (!taskListProp || tasksLoadedProp === false) return;
        discardOrphanProjectTabs(taskListProp);
    }, [discardOrphanProjectTabs, tabState.tabs, taskListProp, tasksLoadedProp]);
    const addParticipantToTab = useAddGroupParticipantToTab({ getTabState, upgradeVETabToGroup });
    const addLocalMaclawToTab = useAddLocalMaclawToTab({ getTabState, upgradeVETabToGroup });
    const [participantInviteTargetTabId, setParticipantInviteTargetTabId] = useState<string | null>(null);
    const participantInviteTargetTab = participantInviteTargetTabId ? tabState.tabs.find(t => t.id === participantInviteTargetTabId) || null : null;
    useEffect(() => {
        if (!panelActive) setParticipantInviteTargetTabId(null);
    }, [panelActive]);
    const latexEntryWatch = usePendingAssistantTabOpen({
        lang,
        createVETab,
        createGroupTab,
        createProjectTab: createProjectTabWithContext,
        createExpertTab,
        activateTab: activateSwitchingTab,
        beforeUserProjectOpen: (projectPath, cloudWorkspaceId) => { dismissCoveredNewTaskRef.current?.(); releaseIdleTaskTabs(idleTaskSwitchRef.current, { projectPath, cloudWorkspaceId }); },
        beforeUserExpertOpen: (expertId) => { dismissCoveredNewTaskRef.current?.(); releaseIdleTaskTabs(idleTaskSwitchRef.current, { expertId }); }, newTaskCoverHeld: () => dismissCoveredNewTaskRef.current != null, visibleExpertId: () => activeTabRef.current?.type === "expert" ? String(activeTabRef.current.expertId || "") : "", expertSessionIdle: (expertId) => isExpertSessionIdle ? isExpertSessionIdle(expertId) : isSessionIdle?.(expertSessionKey(expertId)) !== false, whenExpertSessionIdle: (expertId) => waitForExpertSessionIdle ? waitForExpertSessionIdle(expertId) : waitForForegroundIdle?.(expertSessionKey(expertId)),
        getTabState,
        saveTabState,
        getTabList: getTabs,
        setLatexRelativePath,
        hasProjectTab,
        sendMessage: sendProjectMessageAfterPrepare,
        pendingVEOpen,
        onPendingVEOpenHandled,
        pendingHistoryDiscussionOpen,
        onPendingHistoryDiscussionOpenHandled,
        pendingProjectTabOpen: props.pendingProjectTabOpen,
        onPendingProjectTabOpenHandled: props.onPendingProjectTabOpenHandled,
        pendingExpertOpen: props.pendingExpertOpen,
        onPendingExpertOpenHandled: props.onPendingExpertOpenHandled,
        resetExpertConversation: async (expertId, archivedProjectPath, keepConversation) => {
            const tabId = expertTabId(expertId);
            const tab = getTabs().find(item => item.type === "expert" && item.expertId === expertId);
            const history = ((tab ? getTabState(tab.id)?.history : getTabState(tabId)?.history) || []) as ChatMessage[];
            // The caller snapshots the path before the new task is attached.
            // Reading the tab again here can archive the old chat onto the new task.
            const previousPath = archivedProjectPath !== undefined ? String(archivedProjectPath || "").trim() : String(tab?.projectPath || "").trim();
            if (previousPath && history.length > 0) await stashProjectTabHistory(previousPath, history);
            // Cover may rise during the archive save. Do not clear the held conversation.
            if (keepConversation?.()) return;
            const floor = Date.now();
            freshExpertFloorRef.current.set(expertId, floor);
            sessionFloorByTabIdRef.current.set(tabId, floor);
            if (tab) {
                clearTabConversation(tab.id);
                markSessionFloor(tab.id, floor);
                if (activeTabRef.current.id === tab.id) { projectStreamHistoryRef.current = null; setProjectTabMessages([]); }
                clearedProjectTabIdsRef.current.add(tab.id);
            } else if (getTabState(tabId)) {
                clearTabConversation(tabId);
            }
            // The new task view starts empty. Do not clear the backend session:
            // that cancel is what stopped the previous task's live turn.
            const sessionKey = expertSessionKey(expertId);
            if (sessionKey) forgetAIAssistantSessionRounds(sessionKey);
        },
        markExpertSessionFloor: (expertId) => {
            const floor = freshExpertFloorRef.current.get(expertId) || 0;
            if (!floor) return;
            const tabId = expertTabId(expertId);
            sessionFloorByTabIdRef.current.set(tabId, floor);
            markSessionFloor(tabId, floor);
        },
        // Wizard expert handoff: deliver the composer's first message through
        // the freshly opened expert tab (backend expert branch triggers on it).
        sendExpertMessage: (text, expertId, projectPath) => {
            const tab = getTabs().find(item => item.type === "expert" && item.expertId === expertId);
            // The launch names the task that owns this turn. The tab is one
            // view for every task of the expert, and reading it instead would
            // deliver the command into whichever task that view still shows.
            const taskPath = String(projectPath || "").trim() || String(tab?.projectPath || "").trim();
            return sendMessageForTab(text, { queue_session_key: expertTaskSessionKey(expertId, taskPath), ...userTurnDisplayOptions(text) });
        },
        onEnsureExpertTask: props.onEnsureExpertTask,
        onEnsureAssistantTabTask: props.onEnsureAssistantTabTask,
    });
    useEffect(() => {
        if (!tabLimitError) return;
        const timer = setTimeout(clearTabLimitError, 3000);
        return () => clearTimeout(timer);
    }, [tabLimitError, clearTabLimitError]);
    const codingPreviewOwnerTab = tabState.tabs.find(tab => tab.id === previewOwnerTabRef.current);
    // The event scope determines which workflow events are accepted by useWorkflowState.
    // Each tab has a scope ID (tab.id). Expert tasks share one tab, so those events
    // also carry the task directory and a path change swaps the saved preview.
    const codingPreviewEventScope = canShowAssistantCodingPreviewForTab(activeTab) ? activeTab.id : (codingPreviewOwnerTab?.id || "local");
    // Code preview events still use project_path for routing (they don't carry event_scope_id yet).
    const codePreviewPathScope = (canShowAssistantCodingPreviewForTab(activeTab) ? activeTab.projectPath : codingPreviewOwnerTab?.projectPath) || undefined;
    const previewWorkspacePath = (isPureCodingEnvironment || isCloudWorkspaceEnvironment)
        ? ((isCloudWorkspaceEnvironment && cloudPreviewRoot) || activeTab.projectPath || undefined)
        : (isLatexExpertId(activeTab.expertId) ? (activeTab.projectPath || undefined) : undefined);
    const { state: workflowState, openDocPreview, closeDocPreview, setSplitRatio: setWorkflowSplitRatio, dismissMaximizeSuggestion, getSnapshot: getWorkflowSnapshot, restoreState: restoreWorkflowState, resetState: resetWorkflowState } = useWorkflowState(codingPreviewEventScope, codePreviewPathScope);
    const sourcePreviewAllowed = shouldShowSourcePreviewForWorkflow(workflowState.workflowType)
        || shouldShowSourcePreviewForAgentMode(activeTab.agentMode)
        || isCloudWorkspaceEnvironment;
    const [taskResultPreviewOpen, setTaskResultPreviewOpen] = useState(false);
    const taskResultPreviewGenRef = useRef(0);
    const workTaskTab = activeTab.type === "expert" || (activeTab.type === "project" && String(activeTab.projectPath || "").trim() !== "");
    // Assigned below (where the file-focus nonces live): an agent write to a
    // preview file focuses the file body instead of the directory tree.
    const focusAgentFileWriteRef = useRef<(() => void) | null>(null);
    // Registered before the local preview hook so this cover's event listener
    // is not the one tests and the local tab treat as current. Events stay off.
    const cloudAgentPreview = useCloudAgentPreview(remoteChat, focusAgentFileWriteRef);
    const { state: codePreviewState, closePanel: closeCodePreviewRaw, reopenPanel: reopenCodePreview, activatePassive: activateCodePreviewPassive, selectFile: selectCodeFile, focusFile: focusCodeFile, openWorkspaceFile, adoptPreviewFile, replaceWorkspaceFileContent, closeFile: closeCodeFileRaw, closeOtherFiles: closeOtherCodeFiles, closeFilesToTheRight: closeCodeFilesToTheRight, closeAllFiles: closeAllCodeFilesRaw, moveFile: moveCodeFile, toggleFilePinned: toggleCodeFilePinned, restoreState: restoreCodePreviewState, resetSession: resetCodePreviewState } = useCodePreviewState(codePreviewPathScope, codePreviewEventsEnabled(sourcePreviewAllowed, activeTab.expertId, workTaskTab), { previewWorkspacePath, latexResultTab: isLatexExpertId(activeTab.expertId), taskResultTab: activeTab.type === "expert", expertId: activeTab.expertId, markTaskResult: workTaskTab && !sourcePreviewAllowed, onAgentFileWrite: () => focusAgentFileWriteRef.current?.() });
    const cancelTaskResultPreview = useCallback(() => {
        taskResultPreviewGenRef.current += 1;
        setTaskResultPreviewOpen(false);
    }, []);
    const closeCodePreview = useCallback(() => {
        cancelTaskResultPreview();
        closeCodePreviewRaw();
    }, [cancelTaskResultPreview, closeCodePreviewRaw]);
    // closeFile can dismiss the pane without closeCodePreview; cancel in-flight
    // task-result fetches synchronously so a late response cannot reopen it.
    const closeCodeFile = useCallback((filePath: string) => {
        if (willDismissPreviewAfterClosingFile(codePreviewStateRef.current, filePath, previewWorkspacePath)) {
            cancelTaskResultPreview();
        }
        closeCodeFileRaw(filePath);
    }, [cancelTaskResultPreview, closeCodeFileRaw, previewWorkspacePath]);
    const closeAllCodeFiles = useCallback(() => {
        if (willDismissPreviewAfterClosingAll(codePreviewStateRef.current, previewWorkspacePath)) {
            cancelTaskResultPreview();
        }
        closeAllCodeFilesRaw();
    }, [cancelTaskResultPreview, closeAllCodeFilesRaw, previewWorkspacePath]);
    useEffect(() => {
        if (!previewOwnerResetPendingRef.current) return;
        // A pending reset was armed while the previous owner tab died. If the
        // tab-switch effect already moved the owner to a live preview-capable
        // tab (and restored that tab's own snapshot), the local reset must
        // not clobber it.
        if (previewOwnerTabRef.current !== "local") return;
        previewOwnerResetPendingRef.current = false;
        const state = previewStateMapRef.current.get("local");
        if (state) {
            restoreWorkflowState(state.workflow);
            commitRestoredCodePreview(state.code, restoreCodePreviewState, codePreviewStateRef);
        } else {
            resetWorkflowState();
            resetCodePreviewState();
            codePreviewStateRef.current = initialCodePreviewState();
        }
    }, [activeTab.id, restoreWorkflowState, restoreCodePreviewState, resetWorkflowState, resetCodePreviewState]);
    useEffect(() => {
        const restored = restoredPreviewStateRef.current;
        if (!restored) return;
        const currentOwner = tabState.tabs.find(tab => tab.id === previewOwnerTabRef.current);
        if (!canShowAssistantCodingPreviewForTab(currentOwner)) {
            const restoredPath = normalizeProjectSessionPath(restored.ownerProjectPath);
            const ownerTab = restoredPath
                ? tabState.tabs.find(tab => tab.type === "project" && normalizeProjectSessionPath(tab.projectPath) === restoredPath)
                : tabState.tabs.find(tab => tab.id === "local");
            if (!ownerTab) return;
            const nextOwnerTabId = ownerTab.id;
            if (nextOwnerTabId !== restored.ownerTabId) {
                const saved = previewStateMapRef.current.get(restored.ownerTabId);
                if (saved) {
                    previewStateMapRef.current.delete(restored.ownerTabId);
                    previewStateMapRef.current.set(nextOwnerTabId, saved);
                }
                previewOwnerTabRef.current = nextOwnerTabId;
            }
        }
        if (previewOwnerTabRef.current !== activeTab.id) return;
        // Guard against painting a pending old-project snapshot onto a brand-new
        // coding tab that reassigned preview ownership on tab switch.
        if (!shouldApplyRestoredAssistantPreview({
            restoredOwnerTabId: restored.ownerTabId,
            restoredOwnerProjectPath: restored.ownerProjectPath,
            activeTabId: activeTab.id,
            activeTabType: activeTab.type,
            activeTabProjectPath: activeTab.projectPath,
        })) {
            return;
        }
        restoredPreviewApplyingRef.current = true;
        restoredPreviewStateRef.current = null;
        restoredPreviewOwnerProjectPathRef.current = undefined;
        const workflowClone = cloneWorkflowUIState(restored.workflow);
        workflowStateRef.current = workflowClone;
        const codeClone = commitRestoredCodePreview(
            restored.code,
            restoreCodePreviewState,
            codePreviewStateRef,
        );
        previewStateMapRef.current.set(previewOwnerTabRef.current, {
            workflow: workflowClone,
            code: codeClone,
            previewMode: codePreviewModeFromState(codeClone),
        });
        restoreWorkflowState(restored.workflow);
    }, [activeTab.id, activeTab.type, activeTab.projectPath, tabState.tabs, restoreWorkflowState, restoreCodePreviewState]);
    const workflowStateRef = useRef(workflowState);
    workflowStateRef.current = workflowState;
    const expertTaskPreviewRef = useRef<Map<string, { workflow: WorkflowUIState; code: CodePreviewUIState; previewMode: "workflow" | "code" }>>(new Map());
    const expertPreviewBindingRef = useRef<{ tabId: string; path: string }>({
        tabId: activeTab.id,
        path: activeTab.type === "expert" ? normalizeProjectSessionPath(activeTab.projectPath) : "",
    });
    useEffect(() => {
        const nextPath = activeTab.type === "expert" ? normalizeProjectSessionPath(activeTab.projectPath) : "";
        const prev = expertPreviewBindingRef.current;
        expertPreviewBindingRef.current = { tabId: activeTab.id, path: nextPath };
        // A tab-id change is handled by the tab-switch snapshot. This only runs
        // when the same expert tab is rebound to another task.
        if (activeTab.type !== "expert" || prev.tabId !== activeTab.id || prev.path === nextPath) return;
        if (prev.path) {
            rememberExpertTaskPreview(expertTaskPreviewRef.current, expertTaskPreviewKey(activeTab.id, prev.path), {
                workflow: getWorkflowSnapshot(),
                code: cloneCodePreviewState(codePreviewStateRef.current),
                previewMode: codePreviewModeFromState(codePreviewStateRef.current),
            });
        }
        const saved = nextPath ? expertTaskPreviewRef.current.get(expertTaskPreviewKey(activeTab.id, nextPath)) : undefined;
        if (saved) {
            const workflowClone = cloneWorkflowUIState(saved.workflow);
            workflowStateRef.current = workflowClone;
            restoreWorkflowState(workflowClone);
            const codeClone = commitRestoredCodePreview(saved.code, restoreCodePreviewState, codePreviewStateRef);
            previewStateMapRef.current.set(activeTab.id, {
                workflow: workflowClone,
                code: codeClone,
                previewMode: codePreviewModeFromState(codeClone),
            });
        } else {
            resetWorkflowState();
            resetCodePreviewState();
            codePreviewStateRef.current = initialCodePreviewState();
            previewStateMapRef.current.delete(activeTab.id);
        }
        if (nextPath) {
            RefreshWorkflowV2StateForTab(nextPath, [activeTab.id]).catch(() => {});
        }
    }, [activeTab.id, activeTab.projectPath, activeTab.type, getWorkflowSnapshot, resetCodePreviewState, resetWorkflowState, restoreCodePreviewState, restoreWorkflowState]);
    // Discarded/deleted tabs bypass closeAssistantProjectTab; reconcile the
    // per-tab preview snapshots (including expert task snapshots keyed by
    // tabId\0path) so closing tabs drops their workflow/code preview state.
    useEffect(() => {
        const liveTabIds = new Set(tabState.tabs.map(tab => tab.id));
        // A restored preview owner may point at a backend tab that has not
        // merged into tabState yet (the restore effect runs before this and
        // keeps the state until that tab arrives). Keep that pending key.
        const protectedTabIds = new Set(liveTabIds);
        const restoredOwnerTabId = restoredPreviewStateRef.current?.ownerTabId;
        if (restoredOwnerTabId) protectedTabIds.add(restoredOwnerTabId);
        prunePreviewStateMap(previewStateMapRef.current, protectedTabIds);
        pruneExpertTaskPreviewMap(expertTaskPreviewRef.current, liveTabIds);
        if (liveTabIds.size > 0 && !protectedTabIds.has(previewOwnerTabRef.current)) {
            previewOwnerTabRef.current = "local";
            previewOwnerResetPendingRef.current = true;
        }
    }, [tabState.tabs]);
    codePreviewStateRef.current = codePreviewState;
    const currentPreviewModeRef = useRef<"workflow" | "code">("workflow");
    const persistPreviewStateRef = useRef<number | null>(null);
    const previewPersistTabsRef = useRef(tabState.tabs);
    previewPersistTabsRef.current = tabState.tabs;
    const persistPreviewState = useCallback((options?: { immediate?: boolean }) => {
        const save = () => {
            persistPreviewStateRef.current = null;
            const ownerTabId = previewOwnerTabRef.current;
            const ownerTab = previewPersistTabsRef.current.find(tab => tab.id === ownerTabId);
            if (!canShowAssistantCodingPreviewForTab(ownerTab)) return;
            const savedOwnerState = previewStateMapRef.current.get(ownerTabId);
            const ownerIsActiveTab = ownerTabId === activeTabIdRef.current;
            const workflowToPersist = !ownerIsActiveTab && savedOwnerState ? savedOwnerState.workflow : workflowStateRef.current;
            const codeToPersist = !ownerIsActiveTab && savedOwnerState ? savedOwnerState.code : codePreviewStateRef.current;
            // writeStoredAssistantPreviewState encodes synchronously; cloning the
            // whole preview tree here only added a second deep copy.
            writeStoredAssistantPreviewState({
                ownerTabId,
                ownerProjectPath: ownerTab?.projectPath || restoredPreviewOwnerProjectPathRef.current,
                previewMode: !ownerIsActiveTab && savedOwnerState ? savedOwnerState.previewMode : currentPreviewModeRef.current,
                workflow: workflowToPersist,
                code: codeToPersist,
            });
        };
        if (persistPreviewStateRef.current) {
            window.clearTimeout(persistPreviewStateRef.current);
            persistPreviewStateRef.current = null;
        }
        if (options?.immediate) {
            save();
            return;
        }
        persistPreviewStateRef.current = window.setTimeout(save, 500);
    }, []);
    useEffect(() => {
        if (restoredPreviewApplyingRef.current) {
            restoredPreviewApplyingRef.current = false;
            return;
        }
        persistPreviewState();
    }, [workflowState, codePreviewState, persistPreviewState]);
    useEffect(() => () => {
        if (persistPreviewStateRef.current) {
            window.clearTimeout(persistPreviewStateRef.current);
            persistPreviewStateRef.current = null;
        }
        persistPreviewState({ immediate: true });
    }, [persistPreviewState]);
    const showAgentView = !!agentView && (agentViewOwnerTabRef.current === activeTab.id || (agentView.id?.startsWith("workflow:form:") ?? false));
    const codingPreviewAllowed = canShowAssistantCodingPreviewForTab(activeTab);
    // Suppress workflow doc preview when a workflow form is showing — the form
    // is the current phase's data collection step; the doc panel has no content
    // yet (document is produced only after form submission + agent loop).
    const workflowFormActive = showAgentView && (agentView?.id?.startsWith("workflow:form:") ?? false);
    const [workflowFormGeneratingPhaseID, setWorkflowFormGeneratingPhaseID] = useState<string | null>(null);
    const workflowAwaitingForm = workflowState.active && workflowState.awaitingForm;
    const latexPaperTab = isLatexExpertId(activeTab.expertId);
    const latexSourcePath = String(activeTab.latexRelativePath || "").trim() || latexRelativePathForProject(activeTab.projectPath || "");
    // An empty workflow card is what the paper expert showed when no phase document
    // existed. A workflow that actually collected a document still stays available.
    const showWorkflowPreview = codingPreviewAllowed && workflowState.splitMode && !workflowFormActive
        && !(latexPaperTab && workflowState.phaseDocuments.size === 0);
    const hasTaskResult = codePreviewHasTaskResult(codePreviewState);
    // Source files are neither rendered nor retained outside an active programming
    // workflow, avoiding unnecessary updates and persisted source content.
    // A task's own create or rewrite is the exception: that file is the result
    // the user previews and edits, including a template that was only modified.
    useEffect(() => {
        if (sourcePreviewAllowed || isCloudWorkspaceEnvironment || taskResultPreviewOpen || latexPaperTab || hasTaskResult) return;
        if (codePreviewState.active || codePreviewState.files.size > 0) {
            resetCodePreviewState();
            codePreviewStateRef.current = initialCodePreviewState();
        }
    }, [sourcePreviewAllowed, isCloudWorkspaceEnvironment, taskResultPreviewOpen, latexPaperTab, hasTaskResult, codePreviewState.active, codePreviewState.files.size, resetCodePreviewState]);
    useLatexPaperPreviewOpen({
        tabId: activeTab.id,
        projectPath: activeTab.projectPath,
        latexPaperTab,
        latexSourcePath,
        entryWatch: latexEntryWatch,
        files: codePreviewState.files,
        adoptPreviewFile,
        setTaskResultPreviewOpen,
    });
    // Local/remote coding stays closed until a file is created or modified, or
    // the user opens preview. Cloud workspaces auto-open once per tab. A later
    // visit recovers a real edit without clearing userClosed. Reads do not.
    useEffect(() => {
        if ((!isPureCodingEnvironment && !isCloudWorkspaceEnvironment) || !codingPreviewAllowed || !sourcePreviewAllowed) {
            if (autoOpenedCodePreviewTabRef.current === activeTab.id) {
                autoOpenedCodePreviewTabRef.current = null;
            }
            return;
        }
        if (autoOpenedCodePreviewTabRef.current === activeTab.id) {
            // Prefer ref: same-tick tab restore updates the ref before setState flushes.
            const cp = codePreviewStateRef.current;
            if (cp.active || cp.userClosed) return;
            // A read landing in the background tab list is not a file change.
            // Opening here used to pop the working directory over the chat.
            const changedPath = changedPreviewFilePath(cp);
            if (changedPath) {
                if (cp.activeFilePath !== changedPath) selectCodeFile(changedPath);
                activateCodePreviewPassive();
            } else if (cp.files.size === 0 && isCloudWorkspaceEnvironment) {
                // Cache path can resolve after the first coding-tab visit.
                reopenCodePreview();
            }
            return;
        }
        autoOpenedCodePreviewTabRef.current = activeTab.id;
        // First coding-tab visit: drop orphan files from another project when we
        // own the panel and have no per-tab snapshot (including localStorage owner).
        if (
            previewOwnerTabRef.current === activeTab.id
            && !previewStateMapRef.current.has(activeTab.id)
            && codePreviewStateRef.current.files.size > 0
        ) {
            resetCodePreviewState();
            codePreviewStateRef.current = initialCodePreviewState();
        }
        if (isCloudWorkspaceEnvironment && !codePreviewStateRef.current.userClosed) {
            reopenCodePreview();
        }
    }, [isPureCodingEnvironment, isCloudWorkspaceEnvironment, codingPreviewAllowed, sourcePreviewAllowed, activeTab.id, codePreviewState.active, codePreviewState.files.size, codePreviewState.userClosed, activateCodePreviewPassive, reopenCodePreview, resetCodePreviewState, selectCodeFile]);
    const cloudAgentCover = !!(remoteChat?.cloud && remoteChat.projectPath);
    // 云端实例的模型切换芯片（输入区底栏，与本地芯片同一槽位）。useMemo 钉住
    // 元素身份：AssistantInputStack 是 shallow memo，云端会话原本全部 props
    // 稳定、面板随流式重渲时 composer 子树整体跳过——内联构造的元素会把它
    // 打穿。依赖只用原始值，会话切换（projectPath 变化）时才重建。
    const cloudModelChip = useMemo(() => (remoteChat?.cloud ? (
        <CloudAgentModelSwitcher
            instanceId={remoteChat.projectPath}
            cloudKind={remoteChat.cloudKind || ""}
            lang={lang}
            theme={t}
            active={panelActive}
            showToast={(message, tone, durationMs) => toast?.showToast(message, tone, durationMs)}
        />
    ) : null), [remoteChat?.cloud, remoteChat?.projectPath, remoteChat?.cloudKind, lang, t, panelActive, toast]);
    const showCodePreview = cloudAgentCover
        ? cloudAgentPreview.active
        : codingPreviewAllowed && (sourcePreviewAllowed || taskResultPreviewOpen || latexPaperTab || hasTaskResult) && codePreviewState.active;
    // Isolation conflicts open a dedicated right-hand side panel (not the float popover).
    const showCodingConflictPanel = isPureCodingEnvironment && codingConflictOpen && codingConflictCount > 0;
    // When the side panel is open without an active conflict, load the first one for diffs/3-way.
    useEffect(() => {
        if (!showCodingConflictPanel) return;
        if (codingConflictActiveId) return;
        const firstId = codingConflicts[0]?.id;
        if (!firstId) return;
        void openCodingConflict(firstId);
    }, [showCodingConflictPanel, codingConflictActiveId, codingConflicts, openCodingConflict]);
    // Drop stale "open" flag once the last conflict is gone so a later conflict can rising-edge open again.
    useEffect(() => {
        if (codingConflictCount === 0 && codingConflictOpen) {
            setCodingConflictOpen(false);
        }
    }, [codingConflictCount, codingConflictOpen]);
    // Track peak conflict count for resolution progress (resets when wave clears).
    useEffect(() => {
        if (codingConflictCount === 0) {
            setCodingConflictPeak(0);
            return;
        }
        setCodingConflictPeak((prev) => Math.max(prev, codingConflictCount));
    }, [codingConflictCount]);
    const [browserStage, setBrowserStage] = useState<AgentBrowserStageState | null>(null);
    const showBrowserPreview = !!browserStage?.open;
    const handleCloseBrowserPreview = useCallback(() => {
        setBrowserStage((prev) => (prev ? { ...prev, open: false } : prev));
        callAgentBrowserClose();
    }, []);
    useEffect(() => {
        const off = EventsOn("agent-browser-stage", (payload: unknown) => {
            setBrowserStage((prev) => mergeAgentBrowserStage(prev, (payload && typeof payload === "object") ? payload as Partial<AgentBrowserStageState> : null));
        });
        return () => { if (typeof off === "function") off(); };
    }, []);
    const pluginPreviewPages = useRunningPluginPreviews(previewWorkspacePath || "");
    const showPluginPreview = !cloudAgentCover && !isCloudWorkspaceEnvironment && pluginPreviewPages.length > 0;
    const anySplitActive = cloudAgentCover
        ? showCodePreview
        : showWorkflowPreview || showCodePreview || showAgentView || showCodingConflictPanel || showBrowserPreview || showPluginPreview;
    const paneCodePreviewState = cloudAgentCover ? cloudAgentPreview.state : codePreviewState;
    const paneCloseCodePreview = cloudAgentCover ? cloudAgentPreview.closePanel : closeCodePreview;
    const paneCloseCodeFile = cloudAgentCover ? cloudAgentPreview.closeFile : closeCodeFile;
    const paneCloseOtherCodeFiles = cloudAgentCover ? cloudAgentPreview.closeOtherFiles : closeOtherCodeFiles;
    const paneCloseCodeFilesToTheRight = cloudAgentCover ? cloudAgentPreview.closeFilesToTheRight : closeCodeFilesToTheRight;
    const paneCloseAllCodeFiles = cloudAgentCover ? cloudAgentPreview.closeAllFiles : closeAllCodeFiles;
    const paneMoveCodeFile = cloudAgentCover ? cloudAgentPreview.moveFile : moveCodeFile;
    const paneToggleCodeFilePinned = cloudAgentCover ? cloudAgentPreview.toggleFilePinned : toggleCodeFilePinned;
    const paneSelectCodeFile = cloudAgentCover ? cloudAgentPreview.selectFile : selectCodeFile;
    const paneOpenWorkspaceFile = cloudAgentCover ? cloudAgentPreview.openWorkspaceFile : openWorkspaceFile;
    const paneReplaceWorkspaceFileContent = cloudAgentCover ? cloudAgentPreview.replaceWorkspaceFileContent : replaceWorkspaceFileContent;
    const paneProjectPath = cloudAgentCover ? remoteChat?.projectPath : previewWorkspacePath;
    const paneWorkspaceRefreshToken = cloudAgentCover ? cloudAgentPreview.refreshToken : (isRemoteCodingDevEnvironment ? remoteWorkspaceRefreshToken : localWorkspaceRefreshToken);
    const paneWorkspaceResetOnRefresh = cloudAgentCover ? false : (!isRemoteCodingDevEnvironment && !isCloudWorkspaceEnvironment);
    const paneCloudMode = cloudAgentCover || isCloudWorkspaceEnvironment;
    const paneShowAgentView = cloudAgentCover ? false : showAgentView;
    const paneShowWorkflowPreview = cloudAgentCover ? false : showWorkflowPreview;
    const paneShowBrowserPreview = cloudAgentCover ? false : showBrowserPreview;
    const paneShowConflict = cloudAgentCover ? false : showCodingConflictPanel;
    const splitRatio = anySplitActive ? workflowState.splitRatio : 1;
    // Keep the preview overlay mounted after the first open so it can slide back
    // out instead of vanishing the moment the last preview surface closes.
    const [previewPaneEverOpened, setPreviewPaneEverOpened] = useState(false);
    useEffect(() => {
        if (anySplitActive) setPreviewPaneEverOpened(true);
    }, [anySplitActive]);
    if (!cloudAgentCover) currentPreviewModeRef.current = showCodePreview && !showWorkflowPreview ? "code" : "workflow";
    const workflowCurrentPhaseMeta = useMemo(
        () => workflowState.phases.find(phase => phase.id === workflowState.currentPhaseID),
        [workflowState.currentPhaseID, workflowState.phases],
    );
    const workflowCurrentPhaseStatus = normalizeWorkflowPhaseStatus(workflowCurrentPhaseMeta?.status);
    const workflowCurrentPhaseRunning = isWorkflowPhaseRunningStatus(workflowCurrentPhaseStatus);
    const workflowCurrentPhaseTerminal = isWorkflowPhaseTerminalStatus(workflowCurrentPhaseStatus);
    const workflowCurrentPhaseExpectsDocument = workflowCurrentPhaseMeta?.expectsDocument !== false;
    const workflowAwaitingReview = workflowState.active && workflowCurrentPhaseStatus === "waiting_confirm";
    const workflowReviewPhaseName = workflowCurrentPhaseMeta?.name || workflowState.currentPhaseID;
    const workflowFormPhaseName = workflowCurrentPhaseMeta?.name || workflowState.currentPhaseID;
    const workflowCurrentPhaseID = workflowState.currentPhaseID || "";
    const lastWorkflowFormRouteRef = useRef<{ viewID: string; phaseID: string; workflowID: string; userID: string; eventScopeID: string } | null>(null);
    useEffect(() => {
        if (!workflowState.active) {
            lastWorkflowFormRouteRef.current = null;
            return;
        }
        const cachedWorkflowID = lastWorkflowFormRouteRef.current?.workflowID;
        if (cachedWorkflowID && workflowState.workflowID && cachedWorkflowID !== workflowState.workflowID) {
            lastWorkflowFormRouteRef.current = null;
        }
        if (!workflowFormActive || !agentView?.id?.startsWith("workflow:form:")) return;
        const phaseID = agentViewHiddenFieldValue(agentView, "_workflow_phase") || workflowCurrentPhaseID;
        lastWorkflowFormRouteRef.current = {
            viewID: agentView.id,
            phaseID,
            workflowID: agentViewHiddenFieldValue(agentView, "_workflow_id") || workflowState.workflowID,
            userID: agentViewHiddenFieldValue(agentView, "_workflow_user_id") || activeSessionKey,
            eventScopeID: agentViewHiddenFieldValue(agentView, "_workflow_event_scope_id"),
        };
    }, [activeSessionKey, agentView, workflowCurrentPhaseID, workflowFormActive, workflowState.active, workflowState.workflowID]);
    const startPreviewResize = useAssistantPreviewResize(setWorkflowSplitRatio);
    // Toggle the entire right-side area (workflow / code / conflict) open/closed
    const handleTogglePreviewPanel = useCallback(() => {
        if (!codingPreviewAllowed) return;
        if (isLatexExpertId(activeTab.expertId) && activeTab.projectPath) {
            if (latexEntryWatch.pending(String(activeTab.projectPath || "").trim())) return;
            if (showCodePreview) {
                closeCodePreview();
            } else if (shouldReopenTaskResultPreview(codePreviewStateRef.current)) {
                reopenCodePreview();
            } else {
                dispatchOpenLatexDocument({
                    projectPath: activeTab.projectPath,
                    relativePath: latexSourcePath,
                });
            }
            return;
        }
        if (isCloudWorkspaceEnvironment || isPureCodingEnvironment) {
            if (codePreviewStateRef.current.active || codingConflictOpen) {
                closeCodePreview();
                closeCodingConflictSidePanel();
            } else {
                reopenCodePreview();
            }
            return;
        }
        if (shouldReopenTaskResultPreview(codePreviewStateRef.current)) {
            reopenCodePreview();
            return;
        }
        if (workflowState.splitMode || codePreviewStateRef.current.active || codingConflictOpen) {
            closeDocPreview();
            closeCodePreview();
            closeCodingConflictSidePanel();
        } else {
            openDocPreview();
            const cp = codePreviewStateRef.current;
            if (sourcePreviewAllowed && cp.files.size > 0 && !cp.active) {
                activateCodePreviewPassive();
            }
        }
    }, [activeTab.expertId, activeTab.projectPath, latexSourcePath, codingPreviewAllowed, isCloudWorkspaceEnvironment, isPureCodingEnvironment, showCodePreview, sourcePreviewAllowed, workflowState.splitMode, codingConflictOpen, closeDocPreview, closeCodePreview, closeCodingConflictSidePanel, openDocPreview, activateCodePreviewPassive, reopenCodePreview]);
    // Force-open the right-side preview area from the task "more actions" menu
    // (unlike the title-bar toggle, this never closes an already-open area).
    const handleOpenPreviewPanel = useCallback(() => {
        if (!codingPreviewAllowed) return;
        if (isLatexExpertId(activeTab.expertId) && activeTab.projectPath) {
            if (latexEntryWatch.pending(String(activeTab.projectPath || "").trim())) return;
            if (!showCodePreview) {
                if (shouldReopenTaskResultPreview(codePreviewStateRef.current)) {
                    reopenCodePreview();
                } else {
                    dispatchOpenLatexDocument({
                        projectPath: activeTab.projectPath,
                        relativePath: latexSourcePath,
                    });
                }
            }
            return;
        }
        if (isCloudWorkspaceEnvironment || isPureCodingEnvironment) {
            reopenCodePreview();
            return;
        }
        if (shouldReopenTaskResultPreview(codePreviewStateRef.current)) {
            reopenCodePreview();
            return;
        }
        if (workflowState.splitMode || codePreviewStateRef.current.active || codingConflictOpen) return;
        openDocPreview();
        const cp = codePreviewStateRef.current;
        if (sourcePreviewAllowed && cp.files.size > 0 && !cp.active) {
            activateCodePreviewPassive();
        }
    }, [activeTab.expertId, activeTab.projectPath, latexSourcePath, codingPreviewAllowed, isCloudWorkspaceEnvironment, isPureCodingEnvironment, showCodePreview, sourcePreviewAllowed, workflowState.splitMode, codingConflictOpen, openDocPreview, activateCodePreviewPassive, reopenCodePreview]);
    const [fileFocusNonce, setFileFocusNonce] = useState(0);
    const [treeFocusNonce, setTreeFocusNonce] = useState(0);
    const [repoWikiFocusNonce, setRepoWikiFocusNonce] = useState(0);
    const fileFocusNonceRef = useRef(0);
    const treeFocusNonceRef = useRef(0);
    fileFocusNonceRef.current = fileFocusNonce;
    treeFocusNonceRef.current = treeFocusNonce;
    // An agent create/modify event — or a read surfaced via force_open /
    // auto_open_preview — landed on a preview file (useCodePreviewState).
    // Focus the file body instead of leaving the directory tree selected, and
    // let it win over an older tree focus so a fresh preview opens on that file.
    focusAgentFileWriteRef.current = () => {
        const next = Math.max(treeFocusNonceRef.current, fileFocusNonceRef.current) + 1;
        fileFocusNonceRef.current = next;
        setFileFocusNonce(next);
    };
    const repoWikiAdoptFile = useCallback((file: Parameters<typeof adoptPreviewFile>[0]) => {
        if (cloudAgentCover) {
            cloudAgentPreview.openRepoWikiFile(file);
            return;
        }
        adoptPreviewFile(file);
        focusCodeFile(file.filePath);
    }, [adoptPreviewFile, cloudAgentCover, cloudAgentPreview.openRepoWikiFile, focusCodeFile]);
    const handleRepoWikiOpened = useCallback(() => {
        focusAgentFileWriteRef.current?.();
        setRepoWikiFocusNonce((value) => value + 1);
    }, []);
    const taskResultPreviewTabIdRef = useRef(activeTab.id);
    if (taskResultPreviewTabIdRef.current !== activeTab.id) {
        taskResultPreviewTabIdRef.current = activeTab.id;
        taskResultPreviewGenRef.current += 1;
        setTaskResultPreviewOpen(false);
    }
    alignPreviewBodyFocusRef.current = (state) => {
        const decision = previewFocusAfterTabChange(state, fileFocusNonceRef.current, treeFocusNonceRef.current);
        if (decision.selectPath && state.activeFilePath !== decision.selectPath) {
            selectCodeFile(decision.selectPath);
        }
        if (decision.fileFocusNonce !== fileFocusNonceRef.current) {
            fileFocusNonceRef.current = decision.fileFocusNonce;
            setFileFocusNonce(decision.fileFocusNonce);
        }
        if (decision.treeFocusNonce !== treeFocusNonceRef.current) {
            treeFocusNonceRef.current = decision.treeFocusNonce;
            setTreeFocusNonce(decision.treeFocusNonce);
        }
    };
    const taskResultPreviewAllowed = canShowAssistantCodingPreviewForTab(activeTab);
    useEffect(() => {
        const onTree = () => {
            const next = Math.max(treeFocusNonceRef.current, fileFocusNonceRef.current) + 1;
            treeFocusNonceRef.current = next;
            setTreeFocusNonce(next);
        };
        window.addEventListener(FOCUS_CLOUD_WORKSPACE_TREE_EVENT, onTree);
        return () => window.removeEventListener(FOCUS_CLOUD_WORKSPACE_TREE_EVENT, onTree);
    }, []);
    // A deliverable preview on the cloud cover opens the instance pane, whose
    // directory tab lists that jail. A failed open must not close a directory
    // the user already has up. LaTeX stays on the covered tab's own opener.
    const openCloudPreviewPane = useCallback((open: boolean) => {
        if (!open) return;
        setPreviewPaneEverOpened(true);
        cloudAgentPreview.openFiles();
    }, [cloudAgentPreview.openFiles]);
    // Task-result previews and LaTeX documents both open in the code-preview
    // pane; see useAssistantPreviewOpenEvents for the request contract.
    useAssistantPreviewOpenEvents({
        // This panel stays mounted on the bots page. A preview click there
        // belongs to the bot pane, not this hidden one.
        allowed: taskResultPreviewAllowed && panelActive,
        sessionKey: activeTab.id,
        lang,
        openWorkspaceFile,
        openTaskResultFile: cloudAgentCover ? paneOpenWorkspaceFile : undefined,
        openTaskResultPane: cloudAgentCover ? openCloudPreviewPane : undefined,
        generationRef: taskResultPreviewGenRef,
        openPreviewPane: setTaskResultPreviewOpen,
        focusOpenedFile: () => {
            const next = Math.max(treeFocusNonceRef.current, fileFocusNonceRef.current) + 1;
            fileFocusNonceRef.current = next;
            setFileFocusNonce(next);
        },
    });
    useCloudWorkspaceSearchFileOpen({
        ready: isCloudWorkspaceEnvironment,
        projectPath: activeTab.projectPath,
        workspaceId: cloudWorkspaceIdFromPath(cloudPreviewRoot) || cloudWorkspaceIdFromPath(activeTab.projectPath),
        openWorkspaceFile,
        reopenPreview: reopenCodePreview,
        holdPreview: () => setTaskResultPreviewOpen(true),
    });
    // Keep ref updated so clearActiveHistory (defined earlier) can close all preview panels
    closeAllPreviewPanelsRef.current = () => {
        closeDocPreview();
        closeCodePreview();
        closeCodingConflictSidePanel();
        resetWorkflowState();
        if (agentView) dismissAgentView(agentView.id, undefined, { force: true });
    };
    const idlePlaceholderText = getComposeActionPlaceholder(composeAction, lang)
        || (isRemoteMaintenanceEnvironment
            ? localizeText(lang, "Describe the maintenance task on the remote host...", "描述远程主机上的维护任务…", "描述遠端主機上的維護任務…")
            : isRemoteCodingDevEnvironment
            ? localizeText(lang, "Describe coding work on the remote host...", "描述远程主机上的开发任务…", "描述遠端主機上的開發任務…")
            : isCodingDevEnvironment
            ? localizeText(lang, "Describe coding work in this programming environment...", "在编程环境中描述你的开发任务…", "在程式開發環境中描述你的開發任務…")
            : ((localizeText(lang, "Enter a task or command...", "\u8f93\u5165\u4efb\u52a1\u6216\u6307\u4ee4\u2026"))));
    const savedFileLabel = (localizeText(lang, "Saved file", "\u6587\u4ef6\u5df2\u4fdd\u5b58"));
    const hasActiveDetachedProjectRound = useMemo(() => (
        isProjectTabActive && Array.from(detachedProjectRoundsRef.current.values()).some(detached => detached.tabId === activeTab.id)
    ), [activeTab.id, detachedProjectRoundVersion, isProjectTabActive]);
    const hasForegroundProjectRound = projectTabRoundsRef.current.size > 0;
    const hasForegroundRoundForActiveProject = isProjectTabActive && !!findProjectRoundForTab(activeTab.id, activeTab.projectPath);
    const sendingSessionKey = typeof rawSendingSessionKey === "string" && rawSendingSessionKey.trim() ? rawSendingSessionKey.trim() : "";
    const streamingSessionKey = typeof rawStreamingSessionKey === "string" && rawStreamingSessionKey.trim() ? rawStreamingSessionKey.trim() : "";
    const busySessionKeys = useMemo(
        () => Array.isArray(rawBusySessionKeys) ? rawBusySessionKeys.map(key => String(key || '').trim()).filter(Boolean) : [],
        [rawBusySessionKeys],
    );
    const streamingSessionKeys = useMemo(
        () => Array.isArray(rawStreamingSessionKeys) ? rawStreamingSessionKeys.map(key => String(key || '').trim()).filter(Boolean) : [],
        [rawStreamingSessionKeys],
    );
    // Backend continuations of tasks that are not this tab. They are not this
    // tab's work, but the sidebar has to mark their rows running: the durable
    // snapshot still carries the pause/pending state the round resumed from.
    const offscreenLiveSessionKeys = useMemo(
        () => Array.isArray(rawOffscreenLiveSessionKeys) ? rawOffscreenLiveSessionKeys.map(key => String(key || '').trim()).filter(Boolean) : [],
        [rawOffscreenLiveSessionKeys],
    );
    // A running background chat task is the same kind of invisible work: the
    // header already counts it for the open tab, so the sidebar must count it
    // for every row. A task waiting for the user's answer is not running.
    const chatTaskLiveSessionKeys = useMemo(() => {
        const keys = new Set<string>();
        for (const task of chatTasks) {
            if (chatTaskTerminal(String(task?.status || ""))) continue;
            if (task?.status === "needs_input") continue;
            const key = normalizeAssistantSessionKey(task?.sessionKey);
            if (key) keys.add(key);
        }
        return Array.from(keys).sort();
    }, [chatTasks]);
    const openChatWork = useMemo(
        () => openChatWorkForSession(chatTasks, activeSessionKey),
        [activeSessionKey, chatTasks],
    );
    const sidebarLiveSessionKeys = useMemo(() => {
        if (offscreenLiveSessionKeys.length === 0 && chatTaskLiveSessionKeys.length === 0) return busySessionKeys;
        // Keep the existing in-flight order and append the extra identities.
        // Re-sorting the whole set would republish a payload that only moved.
        const keys = [...busySessionKeys];
        const seen = new Set(keys);
        for (const key of chatTaskLiveSessionKeys) {
            if (seen.has(key)) continue;
            seen.add(key);
            keys.push(key);
        }
        for (const key of offscreenLiveSessionKeys) {
            if (seen.has(key)) continue;
            seen.add(key);
            keys.push(key);
        }
        return keys;
    }, [busySessionKeys, chatTaskLiveSessionKeys, offscreenLiveSessionKeys]);
    useEffect(() => {
        if (projectTabRoundsRef.current.size === 0 || !Array.isArray(rawBusySessionKeys)) return;
        const busySet = new Set(busySessionKeys.map(key => normalizeAssistantSessionKey(key)));
        let changed = false;
        for (const [roundKey, round] of Array.from(projectTabRoundsRef.current.entries())) {
            const roundSessionKey = normalizeAssistantSessionKey(round.sessionKey || roundKey) || normalizeAssistantSessionKey(projectSessionKey(round.projectPath));
            if (!roundSessionKey || busySet.has(roundSessionKey)) continue;
            const newMessages = messages.slice(round.baseline).filter((message: ChatMessage) => messageBelongsToSessionOrLegacy(message, roundSessionKey));
            if (newMessages.length > 0 && round.tabId) {
                const existingState = getTabState(round.tabId);
                const savedHistory = existingState?.history as ChatMessage[] | undefined;
                const nextHistory = mergeProjectRoundHistory(savedHistory, savedHistory, newMessages);
                saveTabState(round.tabId, {
                    ...existingState,
                    history: nextHistory,
                });
                if (activeTabIdRef.current === round.tabId) {
                    setProjectTabMessages(nextHistory);
                }
                for (const message of newMessages) {
                    projectTabMsgIdsRef.current.add(message.id);
                }
                persistProjectTabMsgIds();
            }
            projectTabRoundsRef.current.delete(roundKey);
            changed = true;
            console.info("[AIAssistantPanel] project round session idle", {
                tabId: round.tabId,
                projectPath: round.projectPath,
                sessionKey: roundSessionKey,
                messageCount: newMessages.length,
            });
            logAIPanelDiagnostic({
                event: "project_round_session_idle",
                tabId: round.tabId || "",
                projectPath: round.projectPath,
                sessionKey: roundSessionKey,
                messageCount: newMessages.length,
            });
        }
        if (changed) setProjectTabRouteVersion(version => version + 1);
    }, [busySessionKeys, getTabState, messages, persistProjectTabMsgIds, rawBusySessionKeys, saveTabState]);
    const hasExplicitBusySessionList = Array.isArray(rawBusySessionKeys);
    // Durable snapshot of the active task's execution state. Live round
    // tracking (busySessionKeys) only covers sessions this panel instance
    // sent, so a task still running after a switch/restore (e.g. remote
    // coding steps) would leave the composer looking idle while the badge
    // shows 进行中.
    const activeTaskExecutionSnapshot = useMemo(() => {
        const activeTask = matchTaskSnapshotForProject(taskListProp, String(activeTab?.projectPath || ""));
        const raw = buildExecutionSnapshotRaw({
            activeTask,
            workflowCurrentPhaseStatus,
            workflowAwaitingReview,
            workflowActive: workflowState.active,
            codingStepStatuses,
        });
        return { task: activeTask, raw };
    }, [activeTab?.projectPath, codingStepStatuses, taskListProp, workflowAwaitingReview, workflowCurrentPhaseStatus, workflowState.active]);
    const cloudShareReadOnly = cloudWorkspaceSharePermissionFromTags(activeTaskExecutionSnapshot.task?.tags) === 'read';
    const remoteChatRef = useRef(remoteChat);
    remoteChatRef.current = remoteChat;
    // Wizard cover sits ABOVE the remote view; composer writes are local then.
    const wizardCoverActiveRef = useRef(false);
    const cloudShareReadOnlyRef = useRef(cloudShareReadOnly);
    cloudShareReadOnlyRef.current = cloudShareReadOnly;
    const codingChecklistSteps = useMemo(() => presentCodingAgentChecklist(codingExecutionPlan, codingStepStatuses), [codingExecutionPlan, codingStepStatuses]);
    // Same count the composer checklist shows (done or skipped; a failed row
    // deliberately does not advance it), so the popover header cannot disagree
    // with the bar over the composer.
    const codingStepsProgress = useMemo(() => {
        const total = codingChecklistSteps.length;
        const done = total > 0 ? codingPlanDoneCount(codingChecklistSteps) : 0;
        return { done, total, pct: total > 0 ? Math.round((done / total) * 100) : 0 };
    }, [codingChecklistSteps]);
    // Start / Skip / Reject stay up only while every step is still unstarted.
    // The checklist applies the same rule to its own buttons.
    const codingPlanGateOpen = codingPendingApproval && codingPlanAwaitingStart(codingChecklistSteps);
    // While a goal command owns the session, the goal quick bar hosts the
    // changed-files chip in its right half; the plan checklist drops its copy.
    const [goalQuickBarVisible, setGoalQuickBarVisible] = useState(false);
    // The goal bar owns the goal snapshot. This mirrors its running and
    // non-terminal state so the composer shows the same Stop control, treats
    // the entire goal execution as one running command for the input queue, and
    // holds queued `/goal <objective>` entries until the active/paused goal
    // reaches a terminal state or is cleared.
    const [goalComposerState, setGoalComposerState] = useState<{
        sessionKey: string;
        running: boolean;
        blocksCreate: boolean;
        settled: boolean;
    } | null>(null);
    // Bridges the brief gap after dispatching `/goal <objective>` (whose
    // SendAIMessage RPC returns before handleGoalCreate finishes and whose ack
    // turn completes immediately while the first continuation is scheduled in
    // 2s) before GoalQuickBar confirms `active`.
    const [pendingGoalLaunch, setPendingGoalLaunch] = useState<{ sessionKey: string; sawLiveWork: boolean } | null>(null);
    const handleGoalSnapshotChange = useCallback((sessionKey: string, snap: GoalBarSnapshot | null) => {
        const running = goalDrivesComposerBusy(snap);
        const blocksCreate = goalBlocksNewGoalCreate(snap);
        if (running) {
            setPendingGoalLaunch(prev => (prev && sessionKeysMatch(prev.sessionKey, sessionKey) ? null : prev));
        }
        setGoalComposerState(prev => {
            const settled = prev && sessionKeysMatch(prev.sessionKey, sessionKey) ? prev.settled : false;
            if (
                prev
                && sessionKeysMatch(prev.sessionKey, sessionKey)
                && prev.running === running
                && prev.blocksCreate === blocksCreate
                && prev.settled === settled
            ) {
                return prev;
            }
            return { sessionKey, running, blocksCreate, settled };
        });
    }, []);
    const handleGoalSnapshotSettled = useCallback((sessionKey: string, settled: boolean) => {
        setGoalComposerState(prev => {
            if (prev && sessionKeysMatch(prev.sessionKey, sessionKey)) {
                return prev.settled === settled ? prev : { ...prev, settled };
            }
            return { sessionKey, running: false, blocksCreate: false, settled };
        });
    }, []);
    useEffect(() => {
        setGoalComposerState(null);
        setPendingGoalLaunch(prev => (prev && sessionKeysMatch(prev.sessionKey, activeSessionKey) ? prev : null));
    }, [activeSessionKey]);
    const goalComposerRunning = !!goalComposerState
        && sessionKeysMatch(goalComposerState.sessionKey, activeSessionKey)
        && goalComposerState.running;
    const goalBlocksCreate = !!goalComposerState
        && sessionKeysMatch(goalComposerState.sessionKey, activeSessionKey)
        && goalComposerState.blocksCreate;
    const pendingGoalLaunchActive = !!pendingGoalLaunch
        && sessionKeysMatch(pendingGoalLaunch.sessionKey, activeSessionKey);
    const [cloudGitConnectOpen, setCloudGitConnectOpen] = useState(false);
    const [taskGitConnectOpen, setTaskGitConnectOpen] = useState(false);
    const [taskGitOverride, setTaskGitOverride] = useState<{ path: string; baseKey: string; view: GitConnectView } | null>(null);
    const durableTaskGit = activeTaskExecutionSnapshot.task?.git;
    const durableTaskGitKey = taskGitBindingKey(durableTaskGit);
    const durableTaskPath = activeTaskExecutionSnapshot.task
        ? String(activeTaskExecutionSnapshot.task.project_path || activeTaskExecutionSnapshot.task.active_workflow?.project_path || "")
        : "";
    const taskGitProjectPath = durableTaskPath && isPureCodingEnvironment && !isCloudWorkspaceEnvironment && !remoteChat ? durableTaskPath : "";
    const taskGitBinding = taskGitProjectPath
        ? (taskGitOverride?.path === taskGitProjectPath && taskGitOverride.baseKey === durableTaskGitKey ? taskGitOverride.view : durableTaskGit)
        : undefined;
    const taskGit = taskGitBinding?.connected ? taskGitBinding : undefined;
    const cloudGitNeedsConnect = !!(remoteChat?.cloud && remoteChat.cloudGit && !remoteChat.cloudGit.connected);
    const headerGit = remoteChat?.cloudGit?.connected ? remoteChat.cloudGit : taskGit;
    const headerGitRef = remoteChat?.cloudGit?.connected ? "" : (taskGit?.ref || "");
    const headerGitDir = remoteChat?.cloudGit?.connected ? "" : (taskGit?.dir || "");
    const openRepositoryManager = taskGitProjectPath
        ? () => setTaskGitConnectOpen(true)
        : (cloudGitNeedsConnect ? () => setCloudGitConnectOpen(true) : undefined);
    useEffect(() => { setTaskGitConnectOpen(false); }, [taskGitProjectPath]);
    const { workspace: remoteWorkspace, label: remoteWorkspaceLabel } = resolveRemoteWorkspaceDisplay({ isRemoteCodingDev: isRemoteCodingDevEnvironment, isLive: remoteReconnectStatusPath === activeRemoteProjectPath, liveHost: remoteReconnect.host, liveWorkDir: remoteReconnect.workDir, livePort: remoteReconnect.port, tabHost: activeTab.remoteHost, tags: activeTaskExecutionSnapshot.task?.tags });
    const activeTaskSnapshotRunning = useMemo(() => executionSnapshotRawIsRunning(activeTaskExecutionSnapshot.raw), [activeTaskExecutionSnapshot]);
    const hasExplicitStreamingSessionList = Array.isArray(rawStreamingSessionKeys);
    const panelSessionIsSending = sessionKeyListHas(panelSendInFlightSessionKeys, activeSessionKey);
    const activeSessionIsSending = panelSessionIsSending || (hasExplicitBusySessionList
        ? sessionKeyListHas(busySessionKeys, activeSessionKey)
        : sending && (sendingSessionKey
            ? sessionKeysMatch(sendingSessionKey, activeSessionKey)
            : (isProjectTabActive ? hasForegroundRoundForActiveProject : ((isLocalTabActive || isExpertTabActive) && !hasForegroundProjectRound))));
    const activeSessionIsStreaming = hasExplicitStreamingSessionList
        ? sessionKeyListHas(streamingSessionKeys, activeSessionKey)
        : streaming && (streamingSessionKey
            ? sessionKeysMatch(streamingSessionKey, activeSessionKey)
            : (isProjectTabActive ? hasForegroundRoundForActiveProject : ((isLocalTabActive || isExpertTabActive) && !hasForegroundProjectRound)));
    const isBusy = (hasExplicitBusySessionList ? activeSessionIsSending : hasActiveDetachedProjectRound || activeSessionIsSending);
    // The round painting this transcript can own a different key than the open
    // tab (goal stages and the coding workbench keep the task-folder key while
    // the tab may use the workspace path). Follow that live round too, so the
    // badge, the composer, and the live thought all agree with the tokens
    // still arriving for it.
    const liveWork = useTranscriptLiveWork({ messages: displayMessages, busySessionKeys, streamingSessionKeys, busy: isBusy, streaming: activeSessionIsStreaming });
    const liveWorkSessionKey = liveWork.sessionKey;
    const liveWorkActive = liveWork.active;
    const liveWorkStreaming = liveWork.streaming;
    activeSessionStreamingRef.current = liveWorkStreaming;
    // Reconcile a newly dispatched `/goal <objective>` with the backend goal
    // store. Do NOT query GetSessionGoalBar before the ack round has actually
    // started (`sawLiveWork`), because SendAIMessage resolves as soon as the
    // backend goroutine is enqueued — querying early reads the previous
    // completed goal and prematurely releases the next queued `/goal`. Once
    // `sawLiveWork` has been observed and `liveWorkActive` drops back to false
    // (or after a safety fallback if no round starts), reconcile and release.
    useEffect(() => {
        if (!pendingGoalLaunchActive || !pendingGoalLaunch) return;
        if (goalComposerRunning) {
            setPendingGoalLaunch(null);
            return;
        }
        if (liveWorkActive) {
            if (!pendingGoalLaunch.sawLiveWork) {
                setPendingGoalLaunch(prev => (prev && !prev.sawLiveWork ? { ...prev, sawLiveWork: true } : prev));
            }
            return;
        }
        const getGoalBar = getSessionGoalBarFn();
        if (!getGoalBar) {
            setPendingGoalLaunch(null);
            return;
        }
        let cancelled = false;
        const targetSessionKey = activeSessionKey;
        const reconcile = () => {
            void Promise.resolve(getGoalBar(targetSessionKey))
                .then((snap) => {
                    if (cancelled) return;
                    if (snap && typeof snap === "object") {
                        handleGoalSnapshotChange(targetSessionKey, snap);
                        handleGoalSnapshotSettled(targetSessionKey, true);
                    }
                    setPendingGoalLaunch(prev => (prev && sessionKeysMatch(prev.sessionKey, targetSessionKey) ? null : prev));
                })
                .catch(() => {
                    if (cancelled) return;
                    setPendingGoalLaunch(prev => (prev && sessionKeysMatch(prev.sessionKey, targetSessionKey) ? null : prev));
                });
        };
        if (pendingGoalLaunch.sawLiveWork) {
            reconcile();
            return () => {
                cancelled = true;
            };
        }
        const fallbackTimer = window.setTimeout(reconcile, 1500);
        return () => {
            cancelled = true;
            window.clearTimeout(fallbackTimer);
        };
    }, [activeSessionKey, goalComposerRunning, handleGoalSnapshotChange, handleGoalSnapshotSettled, liveWorkActive, pendingGoalLaunch, pendingGoalLaunchActive]);
    // Stop the work the user can see. When that round owns another session key,
    // a bare cancel would look up the tab key, find nothing, and leave the
    // spinner running with no way to stop it.
    const cancelLiveWork = useCallback(async (): Promise<CancelAIAssistantResult> => {
        if (!cancelSession) return { canceledText: '' };
        const target = liveWorkSessionKey && !sessionKeysMatch(liveWorkSessionKey, activeSessionKey)
            ? liveWorkSessionKey
            : (goalComposerRunning ? activeSessionKey : undefined);
        // A running goal between continuation turns has no tracked round to
        // cancel. Force the backend stop so the goal itself pauses.
        const forceBackend = goalComposerRunning
            || ((activeTaskSnapshotRunning || openChatWork === 'running') && !liveWorkActive);
        return cancelSession(target, forceBackend);
    }, [activeSessionKey, activeTaskSnapshotRunning, cancelSession, goalComposerRunning, liveWorkActive, liveWorkSessionKey, openChatWork]);
    useEffect(() => {
        if (!workflowFormGeneratingPhaseID) return;
        if (
            workflowAwaitingReview
            || workflowCurrentPhaseTerminal
            || !workflowCurrentPhaseExpectsDocument
            || workflowFormGeneratingPhaseID !== workflowCurrentPhaseID
            || (!workflowAwaitingForm && !workflowCurrentPhaseRunning && !isBusy)
        ) {
            setWorkflowFormGeneratingPhaseID(null);
        }
    }, [isBusy, workflowAwaitingForm, workflowAwaitingReview, workflowCurrentPhaseExpectsDocument, workflowCurrentPhaseID, workflowCurrentPhaseRunning, workflowCurrentPhaseTerminal, workflowFormGeneratingPhaseID]);
    const workflowFormGeneratingDocument = !!workflowCurrentPhaseID
        && workflowFormGeneratingPhaseID === workflowCurrentPhaseID
        && workflowCurrentPhaseExpectsDocument
        && !workflowFormActive
        && !workflowAwaitingReview
        && (isBusy || workflowCurrentPhaseRunning);
    idleTaskSwitchRef.current = {
        tabs: getTabs(),
        activeTabId: activeTab.id,
        tasks: taskListProp || [],
        maxTabs: tabState.maxVETabs,
        get draftText() { return liveDraftRef.current; },
        unsentAttachmentCount: pendingAttachments.length + selectedFilePaths.length,
        preparingTabIds: preparingProjectTabIdsRef.current,
        recordingTabId: skillRecordingTabId,
        busySessionKeys,
        streamingSessionKeys,
        sendingSessionKey,
        inFlightSessionKeys: panelSendInFlightSessionKeys,
        activeExecutionBusy: liveWorkActive || activeTaskSnapshotRunning,
        activeAwaitingUser: workflowAwaitingForm || workflowAwaitingReview || workflowFormGeneratingDocument || !!scopeApprovalPending,
        scopeApprovalProjectPath: scopeApprovalPending?.projectPath || "",
        getTabState,
        closeTab: closeTabWithProjectCleanup,
    };
    const activeSessionHasWork = liveWorkActive;
    const displayProgressMessages = activeSessionHasWork ? progressMessages : EMPTY_PROGRESS_MESSAGES;
    useEffect(() => {
        if (!(sending || streaming) || isBusy || activeSessionIsStreaming) return;
        console.info("[AIAssistantPanel] active session idle while another session is busy", {
            activeTabId: activeTab.id,
            activeTabType: activeTab.type,
            activeSessionKey,
            sending,
            sendingSessionKey: sendingSessionKey || undefined,
            busySessionKeys,
            streaming,
            streamingSessionKey: streamingSessionKey || undefined,
            streamingSessionKeys,
        });
    }, [activeSessionIsStreaming, activeSessionKey, activeTab.id, activeTab.type, busySessionKeys, isBusy, panelSessionIsSending, sending, sendingSessionKey, streaming, streamingSessionKey, streamingSessionKeys]);
    const activeProjectPreparing = isProjectTabActive && preparingProjectTabIds.has(activeTab.id);
    const activeProjectPrepareMode = activeProjectPreparing ? (preparingProjectTabModes.get(activeTab.id) || "restore-context") : "restore-context";
    const codingTaskPhase = resolveCodingTaskPhase({
        agentMode: isPureCodingEnvironment ? activeTab.agentMode : undefined,
        preparing: activeProjectPreparing,
        remoteNeedsReconnect: remoteCodingNeedsReconnect,
    });
    const codingTaskReadyForIntents = canDispatchCodingIntent(codingTaskPhase);
    const cloudWorkbench = remoteChat?.workbench;
    const cloudPlanMarkdown = String(cloudWorkbench?.execution_plan || "").trim();
    const cloudPlanGateOpen = !!(cloudAgentCover && cloudWorkbench?.pending_approval && codingPlanAwaitingStart(codingWorkbenchStepsFromPayload(cloudWorkbench.step_statuses)));
    // Pending plans open as a markdown document in the preview pane; the same
    // gate state feeds the approve/cancel bar rendered above that tab.
    const planDoc = useCodingPlanPreviewDocument(cloudAgentCover ? {
        enabled: true, gateOpen: cloudPlanGateOpen, markdown: cloudPlanMarkdown, projectPath: remoteChat?.projectPath || "",
        scopeKey: `cloud:${remoteChat?.projectPath || ""}`, lang, hasPlanDocumentTab: paneCodePreviewState.files.has(CODING_PLAN_DOCUMENT_PATH),
        adoptPreviewFile: cloudAgentPreview.openRepoWikiFile, closeCodeFile: cloudAgentPreview.closeFile, focusFileBody: () => {},
    } : {
        enabled: isPureCodingEnvironment && !remoteChat && codingPreviewAllowed, gateOpen: codingPlanGateOpen, markdown: codingExecutionPlan,
        projectPath: activeTab?.type === "project" ? (activeTab.projectPath || "") : "", scopeKey: activeTab?.id || "", lang,
        hasPlanDocumentTab: codePreviewState.files.has(CODING_PLAN_DOCUMENT_PATH), adoptPreviewFile, closeCodeFile,
        focusFileBody: () => { focusAgentFileWriteRef.current?.(); },
    });
    const planApproval = useMemo(() => {
        if (cloudAgentCover) return cloudPlanGateOpen ? { ready: !!remoteChat?.canSend, countdownSecs: null, onApprove: () => { void remoteAssistantSend("按计划开始"); }, onCancel: () => { void remoteAssistantSend("取消这个计划"); } } : null;
        return codingPlanGateOpen ? { ready: codingTaskReadyForIntents, countdownSecs: codingGateCountdownSecs, onApprove: () => { void handleCodingPlanGate("approve"); }, onCancel: () => { void handleCodingPlanGate("reject"); } } : null;
    }, [cloudAgentCover, cloudPlanGateOpen, remoteChat?.canSend, codingPlanGateOpen, codingTaskReadyForIntents, codingGateCountdownSecs, handleCodingPlanGate]);
    // Plan-gate auto-approve: the local workbench gate starts a countdown when
    // it opens; with no explicit approve/skip/reject by expiry it fires the
    // same handler a 开始实施 click uses (lifecycle guards + status resync
    // live there). Editing the plan, a not-yet-dispatchable workbench, or a
    // cloud cover pauses the tick (codingGatePauseRef). The cover hides both
    // gate surfaces but leaves this tab mounted. The new-task wizard covers
    // the workbench without unmounting the bar, so that pause is
    // codingGateHoldRef, assigned once wizardScreen exists. Switching tabs
    // resets the window via activeSessionKey. A decision latches the timer
    // off immediately. Approve and skip keep the gate open until the runner
    // starts; a later session-key change must not open a second window on
    // top of that command.
    const codingGatePauseRef = useRef(false);
    codingGatePauseRef.current = codingPendingPlanEditing || !codingTaskReadyForIntents || !!remoteChat;
    const handleCodingPlanGateRef = useRef<((action: "approve" | "skip" | "reject", ownedAttempt?: number) => Promise<void>) | null>(null);
    handleCodingPlanGateRef.current = handleCodingPlanGate;
    useEffect(() => {
        if (!codingPlanGateOpen) {
            // Drop any in-flight claim. A send that fails after the gate
            // closed must not put a countdown back on the next plan.
            codingGateAttemptRef.current += 1;
            codingGateDecidedRef.current = false;
            setCodingGateCountdownSecs(null);
            return;
        }
        // A click or the auto-fire already claimed this open gate. Keep the
        // interval — a refused send releases the latch and still needs ticks —
        // but do not open a second 60s window on top of a command that landed.
        if (!codingGateDecidedRef.current) {
            setCodingGateCountdownSecs(CODING_PLAN_GATE_AUTO_APPROVE_SECS);
        }
        const timer = window.setInterval(() => {
            if (codingGateDecidedRef.current || codingGatePauseRef.current || codingGateHoldRef.current) return;
            setCodingGateCountdownSecs((v) => (v === null ? v : Math.max(0, v - 1)));
        }, 1000);
        return () => window.clearInterval(timer);
    }, [codingPlanGateOpen, activeSessionKey]);
    useEffect(() => {
        if (codingGateCountdownSecs !== 0 || !codingPlanGateOpen) return;
        if (codingGateDecidedRef.current) return;
        // Held at zero (editor, reconnect, or a cover that opened on the last
        // tick). Leave one second so the window resumes when the hold lifts
        // instead of sticking at 0 with no further render to notice.
        if (codingGatePauseRef.current || codingGateHoldRef.current) {
            setCodingGateCountdownSecs(1);
            return;
        }
        codingGateDecidedRef.current = true;
        setCodingGateCountdownSecs(null);
        const attempt = ++codingGateAttemptRef.current;
        void handleCodingPlanGateRef.current?.("approve", attempt);
    }, [codingGateCountdownSecs, codingPlanGateOpen, codingPendingPlanEditing, codingTaskReadyForIntents, remoteChat]);
    const codingEnvDescription = useMemo(() => {
        if (!isPureCodingEnvironment) return "";
        if (isRemoteCodingDevEnvironment) {
            if (remoteCodingNeedsReconnect) {
                return isRemoteMaintenanceEnvironment
                    ? localizeText(lang, "SSH session is not connected. Reconnect below to continue this remote maintenance task.", "SSH 未连接或已断开。请在下方重连以继续此远程维护任务。", "SSH 未連線或已中斷。請在下方重新連線以繼續此遠端維護任務。")
                    : localizeText(lang, "SSH session is not connected. Reconnect below (password is remembered on this device) to continue multi-turn remote coding.", "SSH 未连接或已断开。请在下方重连（本机已记忆密码时会自动填充/重连）以继续多轮远程编程。", "SSH 未連線或已中斷。請在下方重連（本機已記憶密碼時會自動填入/重連）以繼續多輪遠端程式開發。");
            }
            if (activeProjectPreparing && activeProjectPrepareMode === "new-agent") {
                return isRemoteMaintenanceEnvironment
                    ? localizeText(lang, "Connecting SSH and preparing remote maintenance diagnostics (read-only inspection first)…", "正在连接 SSH 并准备远程维护诊断（先进行只读检查）…", "正在連線 SSH 並準備遠端維護診斷（先進行唯讀檢查）…")
                    : localizeText(lang, "Connecting SSH (source preview + local Skill/MCP)…", "正在连接 SSH（源码预览 + 本机 Skill/MCP）…", "正在連線 SSH（原始碼預覽 + 本機 Skill/MCP）…");
            }
            return isRemoteMaintenanceEnvironment
                ? localizeText(lang, "Remote maintenance task: inspect the host via SSH before making changes. Diagnostics start read-only; risky repairs require confirmation. Skill/MCP/web search run on this machine.", "远程维护任务：通过 SSH 检查主机后再执行变更。诊断默认只读；高风险修复需要确认。Skill、MCP、联网检索在本机运行。", "遠端維護任務：透過 SSH 檢查主機後再執行變更。診斷預設唯讀；高風險修復需要確認。Skill、MCP、聯網檢索在本機執行。")
                : localizeText(lang, "Remote host via SSH. Skill/MCP on this machine. Multi-turn. Source preview on the right.", "远端 SSH 改码；Skill/MCP 在本机。可多轮续写。右侧为源码预览。", "遠端 SSH 改碼；Skill/MCP 在本機。可多輪續寫。右側為原始碼預覽。");
        }
        if (activeProjectPreparing && activeProjectPrepareMode === "new-agent") {
            return localizeText(lang, "Starting coding environment (tools, Skill/MCP, source preview)…", "正在启动编程环境（工具 / Skill / MCP / 源码预览）…", "正在啟動程式環境（工具 / Skill / MCP / 原始碼預覽）…");
        }
        return localizeText(lang, "Tools, Skill/MCP, multi-turn session memory, and source preview are on. Follow-up messages continue in this coding environment.", "工具、Skill/MCP、多轮会话记忆与源码预览已启用；后续消息仍在本编程环境中续写。", "工具、Skill/MCP、多輪工作階段記憶與原始碼預覽已啟用；後續訊息仍在本程式環境中續寫。");
    }, [isPureCodingEnvironment, isRemoteCodingDevEnvironment, isRemoteMaintenanceEnvironment, remoteCodingNeedsReconnect, activeProjectPreparing, activeProjectPrepareMode, lang]);
    // Live record_audio card: hard-lock composer (no type-ahead / no queue) so the
    // user only uses pause/stop on the recording card until it finishes.
    const recordingActive = useMemo(
        () => isRecordingInputLocked(displayMessages, activeSessionIsStreaming),
        [activeSessionIsStreaming, displayMessages],
    );
    // Paste/drop guards: mic-live and covered-remote blocks (see hook doc).
    const { handlePaste, handleDragOver, handleDrop, handleNativeDrop } = useComposerClipboardGuards({
        recordingActive, cloudShareReadOnlyRef, blockComposerFilesRef, wizardCoverActiveRef,
        handlePasteBase, handleDragOverBase, handleDropBase, handleNativeDropBase,
    });
    const isACPMirrorTabActive = activeTab.type === "project" && isACPAssistantSessionKey(activeTab.sessionKey);
    const baseInputLocked = remoteChat ? !remoteChat.canSend : (liveWorkActive || cancelPending || !codingTaskReadyForIntents || recordingActive || isACPMirrorTabActive || cloudShareReadOnly);
    const inputLocked = remoteChat ? baseInputLocked : (baseInputLocked || goalComposerRunning || pendingGoalLaunchActive);
    // Busy agent allows type-ahead queue; live mic does not — keep submitLocked true
    // for lock UI, but send paths hard-return when recordingActive.
    const submitLocked = inputLocked;
    const prevSubmitLockedRef = useRef(submitLocked);
    const prevShowChatUIRef = useRef(showChatUI);
    // Drain intent is session-owned. A tab switch must not let one session's
    // completed send or busy-submit arm another session's manual queue.
    const continueQueueDrainSessionKeysRef = useRef<Set<string>>(new Set());
    const queueAutoDrainArmedSessionKeysRef = useRef<Set<string>>(new Set());
    const latestSubmitLockedRef = useRef(submitLocked);
    const latestShowChatUIRef = useRef(showChatUI);
    latestSubmitLockedRef.current = submitLocked;
    latestShowChatUIRef.current = showChatUI;
    const showThinkingState = liveWorkStreaming;
    const showProcessingState = workflowAwaitingForm || workflowFormGeneratingDocument || (isBusy && (!activeSessionIsStreaming || hasActiveDetachedProjectRound));
    const inputVisualBusy = liveWorkActive || activeTaskSnapshotRunning || openChatWork === 'running' || workflowAwaitingForm || workflowFormGeneratingDocument;
    const showBusySpinner = inputVisualBusy;
    // The mirrored round runs the composer's busy state for remote/cloud the
    // same way liveWorkActive does for a local turn: send becomes Stop with
    // the spinner, Enter routes into the type-ahead queue, and typing stays
    // open (inputLocked above only reflects send permission).
    const remoteComposerBusy = !!remoteChat
        && !!remoteChat.canSend
        && (remoteChat.busy || (!!remoteChat.live && !remoteChat.live.responded) || !!remoteChat.activity?.stopping);
    const composerVisualBusy = remoteChat ? remoteComposerBusy : (inputVisualBusy || goalComposerRunning || pendingGoalLaunchActive);
    const composerShowBusySpinner = remoteChat ? remoteComposerBusy : (showBusySpinner || goalComposerRunning || pendingGoalLaunchActive);
    const headerProgressMessages = useMemo<ChatMessage[]>(
        () => progressMessagesForStage(displayProgressMessages, displayMessages, activeSessionKey),
        [activeSessionKey, displayMessages, displayProgressMessages],
    );
    const codingAgentTurnSnapshot = useMemo(() => activeSessionHasWork ? latestCodingAgentTurnSnapshot(headerProgressMessages) : null, [activeSessionHasWork, headerProgressMessages]);
    const codingTurnFiles = useMemo(() => isPureCodingEnvironment ? codingAgentTurnFileChanges(headerProgressMessages) : EMPTY_CODING_TURN_FILES, [headerProgressMessages, isPureCodingEnvironment]);
    const codingAgentProgress = useMemo(() => codingAgentTurnSnapshot?.latest || activeCodingAgentProgress(headerProgressMessages, activeSessionHasWork), [activeSessionHasWork, codingAgentTurnSnapshot, headerProgressMessages]);
    const liveAssistantDisplayTimeline = useMemo(() => {
        if (!isPureCodingEnvironment) return undefined;
        for (let index = displayMessages.length - 1; index >= 0; index -= 1) {
            if (displayMessages[index]?.role === "assistant") return codingTimelineForDisplay(displayMessages[index]);
        }
        return undefined;
    }, [displayMessages, isPureCodingEnvironment]);
    const liveCodingProgress = useMemo(
        () => codingLiveHeaderProgress(codingAgentProgress, liveAssistantDisplayTimeline, codingAgentTurnSnapshot, headerProgressMessages),
        [codingAgentProgress, codingAgentTurnSnapshot, headerProgressMessages, liveAssistantDisplayTimeline],
    );
    const codingHasPlainTrail = useMemo(
        () => isPureCodingEnvironment && codingAgentMessagesHavePlainTrail(displayProgressMessages),
        [displayProgressMessages, isPureCodingEnvironment],
    );
    const codingWorkingTrail = useMemo(() => {
        if (!isPureCodingEnvironment || !(isBusy || showThinkingState) || codingHasPlainTrail) return null;
        if (displayProgressMessages.some((message: ChatMessage) => message.role === "progress")) return null;
        return renderCodingAgentWorkingTrail(t, lang);
    }, [codingHasPlainTrail, displayProgressMessages, isBusy, isPureCodingEnvironment, lang, showThinkingState, t]);
    const liveAssistantCueRef = useRef({
        messageId: "",
        reasoningText: "",
        hasReasoning: false,
        answerStarted: false,
        hasAnswerProse: false,
        thoughtIsCurrent: undefined as boolean | undefined,
        embeddedToolCall: null as { name?: string; action?: string } | null,
    });
    const liveAssistantCue = useMemo(() => {
        const embedded = liveWorkActive;
        let next = {
            messageId: "",
            reasoningText: "",
            hasReasoning: false,
            answerStarted: false,
            hasAnswerProse: false,
            thoughtIsCurrent: undefined as boolean | undefined,
            embeddedToolCall: null as { name?: string; action?: string } | null,
        };
        for (let i = displayMessages.length - 1; i >= 0; i--) {
            const message = displayMessages[i];
            if (message?.role !== "assistant") continue;
            const call = embedded ? message.toolCalls?.[message.toolCalls.length - 1] : undefined;
            const messageId = message.id || "";
            const displayTimeline = isPureCodingEnvironment ? codingTimelineForDisplay(message) : message.codingTimeline;
            const cueMessage = displayTimeline && displayTimeline !== message.codingTimeline
                ? { ...message, codingTimeline: displayTimeline }
                : message;
            const thoughtIsCurrent = isPureCodingEnvironment ? codingTimelineThoughtIsCurrent(displayTimeline) : undefined;
            const prevCue = liveAssistantCueRef.current;
            // Answer prose only grows. A tool-call marker is not prose, so the
            // latch waits for real answer text, then skips rescanning it.
            const proseKnown = prevCue.messageId === messageId
                && prevCue.hasAnswerProse
                && message.reasoningLive !== true;
            // While reasoning is live, later thought tokens do not change the
            // status prefix the header reads.
            const thoughtKnown = !proseKnown
                && prevCue.messageId === messageId
                && prevCue.hasReasoning
                && message.reasoningLive === true;
            const reasoning = proseKnown
                ? { reasoningText: "", hasReasoning: false, answerProse: true }
                : thoughtKnown
                    ? { reasoningText: prevCue.reasoningText, hasReasoning: true, answerProse: false }
                    : codingLiveReasoningCue(cueMessage);
            const hasAnswerProse = proseKnown || (!thoughtKnown && message.reasoningLive !== true && reasoning.answerProse);
            const answerStarted = proseKnown || hasAnswerProse
                ? true
                : thoughtKnown
                    ? false
                    : codingLiveAnswerStarted(cueMessage);
            next = {
                messageId,
                reasoningText: reasoning.reasoningText,
                hasReasoning: reasoning.hasReasoning,
                answerStarted,
                hasAnswerProse,
                thoughtIsCurrent,
                embeddedToolCall: call || null,
            };
            break;
        }
        const prev = liveAssistantCueRef.current;
        const prevCall = prev.embeddedToolCall;
        const nextCall = next.embeddedToolCall;
        const sameCall = prevCall === nextCall || (!!prevCall && !!nextCall && prevCall.name === nextCall.name && prevCall.action === nextCall.action);
        if (
            prev.messageId === next.messageId
            && prev.reasoningText === next.reasoningText
            && prev.hasReasoning === next.hasReasoning
            && prev.answerStarted === next.answerStarted
            && prev.hasAnswerProse === next.hasAnswerProse
            && prev.thoughtIsCurrent === next.thoughtIsCurrent
            && sameCall
        ) {
            return prev;
        }
        liveAssistantCueRef.current = next;
        return next;
    }, [displayMessages, isPureCodingEnvironment, liveWorkActive]);
    const liveReasoningKind = useMemo(() => resolveAssistantLiveActivity({
        streaming: liveWorkStreaming,
        busy: liveWorkActive,
        hasReasoning: liveAssistantCue.hasReasoning,
        reasoningText: liveAssistantCue.reasoningText,
        progressMessages: headerProgressMessages,
        codingProgress: liveCodingProgress,
        latestToolCall: liveAssistantCue.embeddedToolCall,
        answerStarted: liveAssistantCue.answerStarted,
        thoughtIsCurrent: liveAssistantCue.thoughtIsCurrent,
    }), [headerProgressMessages, liveAssistantCue, liveCodingProgress, liveWorkActive, liveWorkStreaming]);
    const liveModelLatchRef = useRef<ReturnType<typeof resolveLiveModelTarget> | null>(null);
    const liveModelScopeRef = useRef("");
    const liveModelEditBeforeReadRef = useRef(false);
    // The name belongs to the current in-flight LLM request. A busy flag can
    // drop between tool calls and come back; when the backend advances to the
    // next outbound LLM request (liveRoundSeq) or the user sends a new message,
    // the latch resets so a mid-turn model switch is reflected immediately.
    const liveModelTurn = liveWorkActive || liveWorkStreaming;
    let liveModelUserKey = "";
    for (let index = displayMessages.length - 1; index >= 0; index -= 1) {
        const message = displayMessages[index];
        if (message?.role !== "user") continue;
        liveModelUserKey = String(message.id || index);
        break;
    }
    const liveModelScope = `${normalizeProjectSessionPath(activeAssistantTaskProp?.projectPath)}\0${liveModelUserKey}\0${state.liveRoundSeq ?? 0}`;
    if (liveModelScopeRef.current !== liveModelScope) {
        liveModelScopeRef.current = liveModelScope;
        liveModelLatchRef.current = null;
        liveModelEditBeforeReadRef.current = false;
    }
    if (liveModelTurn && taskModelSettled === false && taskModelSavePending) {
        liveModelEditBeforeReadRef.current = true;
    }
    const liveModelKnown = taskModelSettled !== false && !liveModelEditBeforeReadRef.current;
    const liveModelPin = resolveTaskLiveModelPin({
        known: liveModelKnown,
        taskFollows: taskModelFollows,
        taskProviderName: taskModelProviderName,
        taskModelId: taskModelCurrent,
        taskIsHubService: taskModelIsHubService,
        taskCoding: taskModelCoding,
    });
    const liveModelCandidate = liveModelKnown
        ? resolveLiveModelTarget({
            contactProviderName,
            contactModelId,
            contactIsHubService,
            currentModel,
            providers: (availableProviders || []) as SidebarLLMProviderSummary[],
            ...liveModelPin,
        })
        : { providerName: "", modelId: "", isHubService: false };
    let liveModel = liveModelCandidate;
    if (liveModelTurn) {
        const latchedLiveModel = latchLiveModel(liveModelLatchRef.current, true, liveModelKnown, liveModelCandidate);
        liveModelLatchRef.current = latchedLiveModel.held;
        liveModel = latchedLiveModel.value;
    }
    const liveHeader = useMemo(() => {
        if (!liveReasoningKind) return undefined;
        // A pin replaces 模型分配 for this task. The contact profile is that
        // assignment, so naming it shows the system default while the request
        // uses the pin. Until this task's choice is read, name nothing.
        const toolName = extractInFlightToolName({ codingProgress: liveCodingProgress, progressMessages: headerProgressMessages, reasoningText: liveAssistantCue.reasoningText, latestToolCall: liveAssistantCue.embeddedToolCall });
        const workTarget = (liveCodingProgress?.event || "").trim().toLowerCase() === "tool_started"
            ? (liveReasoningKind === "consulting_advisor"
                ? (liveCodingProgress?.model || "").trim() || undefined
                : codingAgentToolOperandText(liveCodingProgress, lang, 72))
            : undefined;
        const object = assistantLiveActivityObject(liveReasoningKind, lang, { providerName: liveModel.providerName, modelId: liveModel.modelId, isHubService: liveModel.isHubService, toolName, target: workTarget });
        return { label: assistantLiveActivityLabel(liveReasoningKind, lang, toolName), object: object || undefined, kind: assistantLiveActivityIconKind(liveReasoningKind) };
    }, [headerProgressMessages, lang, liveAssistantCue, liveCodingProgress, liveModel.isHubService, liveModel.modelId, liveModel.providerName, liveReasoningKind]);
    const liveReasoningLabel = liveHeader?.label;
    const liveReasoningObject = liveHeader?.object;
    const projectSearch = useProjectSearch(lang);
    useEffect(() => {
        if (!panelActive) projectSearch.close();
    }, [panelActive, projectSearch.close]);
    useEffect(() => {
        const openHeaderSearch = (event: Event) => {
            const detail = (event as CustomEvent<{ query?: string; epoch?: number }>).detail;
            const query = detail?.query || "";
            if (!query.trim()) {
                projectSearch.close();
                return;
            }
            projectSearch.openWithQuery(query, detail?.epoch);
        };
        const closeHeaderSearch = () => projectSearch.close();
        window.addEventListener("maclaw:open-task-search", openHeaderSearch);
        window.addEventListener("maclaw:close-task-search", closeHeaderSearch);
        return () => {
            window.removeEventListener("maclaw:open-task-search", openHeaderSearch);
            window.removeEventListener("maclaw:close-task-search", closeHeaderSearch);
        };
    }, [projectSearch.openWithQuery, projectSearch.close]);
    const handleProjectSearchSwitch = useCallback(async (msg: string) => {
        if (remoteAssistantActive()) return;
        if (liveWorkActive && cancelSession) {
            const ok = await showConfirm(
                localizeText(lang, "A task is running. Stop it and switch tasks?", "\u5f53\u524d\u6709\u4efb\u52a1\u6b63\u5728\u6267\u884c\u3002\u662f\u5426\u4e2d\u6b62\u5f53\u524d\u4efb\u52a1\u5e76\u5207\u6362\uff1f"),
                localizeText(lang, "Stop current task?", "\u4e2d\u6b62\u5f53\u524d\u4efb\u52a1\uff1f"),
                {
                    confirmText: localizeText(lang, "Stop and switch", "\u4e2d\u6b62\u5e76\u5207\u6362"),
                    cancelText: localizeText(lang, "Cancel", "\u53d6\u6d88"),
                    confirmVariant: 'danger',
                },
            );
            if (!ok) return;
            await cancelLiveWork();
        }
        await sendMessageForTab(msg);
    }, [cancelLiveWork, cancelSession, lang, liveWorkActive, sendMessageForTab, showConfirm]);
    const deriveTaskNameFromMessages = useCallback(() => {
        const firstUser = messages.find((m: ChatMessage) => m.role === "user");
        // Task names come from what the user said. The first message of older
        // tasks still carries the composer's file-picker block in storage, and
        // that prompt machinery must not become the task title.
        const text = firstUser && typeof firstUser.content === "string"
            ? stripUserTurnPromptArtifacts(firstUser.content)
            : "";
        const runes = [...text];
        return runes.length > 30 ? runes.slice(0, 30).join("") + "..." : text || ((localizeText(lang, "Saved task", "\u5df2\u4fdd\u5b58\u4efb\u52a1")));
    }, [lang, messages]);

    const openSaveTaskDialog = useCallback(async () => {
        if (!isLocalTabActive) return;
        let suggested = deriveTaskNameFromMessages();
        try {
            const { SuggestCurrentTaskName } = await getWailsAppModule();
            if (typeof SuggestCurrentTaskName === "function") {
                const backendName = String(await SuggestCurrentTaskName() || "").trim();
                if (backendName) suggested = backendName;
            }
        } catch (error) {
            console.warn("[AIAssistantPanel] SuggestCurrentTaskName failed:", error);
        }
        setSaveTaskName(suggested);
        setSaveTaskDialogOpen(true);
    }, [deriveTaskNameFromMessages, isLocalTabActive]);
    const exportCurrentChatPDF = useCallback(async () => {
        if (chatExportBusyRef.current) return;
        const turns = chatExportTurns(displayMessages);
        if (turns.length === 0) {
            toast?.showToast(localizeText(lang, "Nothing to export yet", "还没有可导出的对话内容", "還沒有可匯出的對話內容"), "warning");
            return;
        }
        const taskTitle = String(assistantTaskTitle(activeTab, lang, taskListProp) || deriveTaskNameFromMessages()).trim();
        chatExportBusyRef.current = true;
        setChatExportBusy(true);
        try {
            const { ExportChatPDF } = await getWailsAppModule();
            if (typeof ExportChatPDF !== "function") {
                toast?.showToast(localizeText(lang, "This version cannot export PDFs. Please update the app.", "当前版本不支持导出 PDF，请更新应用", "當前版本不支援匯出 PDF，請更新應用"), "error");
                return;
            }
            const saved = String(await ExportChatPDF(taskTitle, turns) || "").trim();
            if (!saved) return; // The save dialog was cancelled.
            toast?.showToast(localizeText(lang, `Exported to ${saved}`, `已导出到 ${saved}`, `已匯出到 ${saved}`), "success", 7000);
        } catch (error) {
            const message = error instanceof Error && error.message.trim() ? error.message.trim() : String(error || "").trim();
            toast?.showToast(message || localizeText(lang, "Export failed", "导出失败", "匯出失敗"), "error", 9000);
        } finally {
            chatExportBusyRef.current = false;
            setChatExportBusy(false);
        }
    }, [activeTab, deriveTaskNameFromMessages, displayMessages, lang, taskListProp, toast]);
    useEffect(() => {
        const handler = () => { void openSaveTaskDialog(); };
        window.addEventListener('ai-save-current-chat-as-task', handler);
        return () => window.removeEventListener('ai-save-current-chat-as-task', handler);
    }, [openSaveTaskDialog]);
    useCloudWorkspacePreviewEvents({
        activeTab,
        resolvedDirForActive: resolvedDirForActive || "",
        isCloudWorkspaceEnvironment,
        pendingCloudRevealRef,
        setCloudReveal,
        setResolvedWorkingDir,
        reopenCodePreview,
        bumpLocalWorkspaceRefresh,
        scheduleCloudTreeRefresh,
        clearCloudTreeRefreshTimer,
    });

    useAssistantExternalChatEvents(dispatchTaskIntentRef);

    const submitSaveTask = useCallback(async () => {
        if (savingTask) return;
        const taskName = saveTaskName.trim() || deriveTaskNameFromMessages();
        setSavingTask(true);
        try {
            const { SaveCurrentChatAsTask } = await getWailsAppModule();
            if (typeof SaveCurrentChatAsTask !== "function") return;
            await SaveCurrentChatAsTask(taskName);
            setSaveTaskDialogOpen(false);
            onTaskPrefsChanged?.();
        } catch (err) {
            console.error("[SaveCurrentChatAsTask] failed:", err);
        } finally {
            setSavingTask(false);
        }
    }, [deriveTaskNameFromMessages, onTaskPrefsChanged, saveTaskName, savingTask]);

    const handleForkCurrentChat = useCallback(async (taskName: string) => {
        let derivedName = taskName;
        if (!derivedName) {
            derivedName = deriveTaskNameFromMessages();
        }
        try {
            const { SaveCurrentChatAsTask } = await getWailsAppModule();
            const result = await SaveCurrentChatAsTask(derivedName);
            if (!result || !result.project_path) return;
            dismissCoveredNewTaskRef.current?.(); const tab = createProjectTab(result.project_path, result.name || derivedName);
            if (tab) {
                saveTabState(tab.id, { history: [...messages], scrollTop: 0, inputText: "" });
            }
            onTaskPrefsChanged?.();
        } catch (err) {
            console.error("[SaveCurrentChat] failed:", err);
        }
    }, [createProjectTab, deriveTaskNameFromMessages, messages, onTaskPrefsChanged, saveTabState]);
    const initLabel = getAssistantInitLabel(initStatus, lang);
    const preparingPlaceholderText = activeProjectPrepareMode === "new-agent"
        ? (isRemoteCodingDevEnvironment
            ? (isRemoteMaintenanceEnvironment
                ? localizeText(lang, "Preparing remote maintenance... type ahead, Enter will wait", "正在准备远程维护… 可预输入，Enter 会等待", "正在準備遠端維護… 可預輸入，Enter 會等待")
                : localizeText(lang, "Creating remote coding environment... type ahead, Enter will wait", "正在创建远程编程环境… 可预输入，Enter 会等待", "正在建立遠端程式開發環境… 可預輸入，Enter 會等待"))
            : isCodingDevEnvironment
            ? localizeText(lang, "Creating coding environment... type ahead, Enter will wait", "正在创建编程环境… 可预输入，Enter 会等待", "正在建立程式開發環境… 可預輸入，Enter 會等待")
            : ((localizeText(lang, "Creating project session... type ahead, Enter will wait", "正在创建项目会话… 可预输入，Enter 会等待"))))
        : ((localizeText(lang, "Restoring task context... type ahead, Enter will wait", "正在恢复任务上下文… 可预输入，Enter 会等待")));
    const placeholderText = !ready
        ? initLabel
        : isACPMirrorTabActive
            ? ((localizeText(lang, "This ACP session is controlled by its external client", "此 ACP 会话由外部客户端控制")))
            : remoteChat && !remoteChat.canSend
            ? (remoteChat.offline
                ? localizeText(lang, "This computer is offline", "对方离线", "對方離線")
                : (remoteChat.cloud
                    ? localizeText(lang, "This cloud task is read-only", "此云端任务为只读", "此雲端任務為唯讀")
                    : localizeText(lang, "This remote task is read-only", "此远控任务为只读", "此遠控任務為唯讀")))
            : remoteChat && remoteComposerBusy
            ? localizeText(lang, "Task running — press Enter to queue", "任务运行中，输入后回车将排队", "任務運行中，輸入後 Enter 將排隊")
            : cloudShareReadOnly
            ? localizeText(lang, "This shared task is read-only", "此共享任务为只读", "此共享任務為唯讀")
            : recordingActive
            ? (lang === "en"
                ? "Recording in progress — use Pause / Stop on the card above"
                : "录音进行中 — 请使用上方录音卡片的暂停/停止")
            : activeProjectPreparing
            ? preparingPlaceholderText
            : remoteCodingNeedsReconnect
            ? localizeText(lang, "Reconnect SSH above... type ahead, Enter will wait", "请先在上方重新连接 SSH… 可预输入，Enter 会等待", "請先在上方重新連線 SSH… 可預輸入，Enter 會等待")
            : workflowFormGeneratingDocument
            ? ((localizeText(lang, "Generating the workflow document...", "正在生成工作流文档…")))
            : workflowAwaitingForm
            ? (workflowFormActive
                ? ((localizeText(lang, "Fill in the workflow form on the right to continue", "请在右侧工作流表单填写并提交")))
                : ((localizeText(lang, "Opening the workflow form on the right...", "正在打开右侧工作流表单…"))))
            : workflowAwaitingReview
            ? ((localizeText(lang, "Review the document on the right, then confirm or provide feedback", "请先查看右侧文档，再确认推进或输入补充意见")))
            : isPureCodingEnvironment
            ? (codingAgentComposerStatusText(codingAgentProgress, lang) || idlePlaceholderText)
            : idlePlaceholderText;
    const inputValue = draft.value;
    const remoteDraft = useComposerDraft('');
    const remoteDraftTextGate = useDraftTextGate("");
    const remoteDraftKey = remoteChat ? `${remoteChat.grantId}:${remoteChat.projectPath}` : '';
    useEffect(() => { remoteDraft.replace(''); }, [remoteDraftKey, remoteDraft.replace]);
    const composerValue = remoteChat ? remoteDraft.value : inputValue;
    const updateInputValue = useCallback((nextValue: string, options?: { deferParent?: boolean }) => {
        const deferred = options?.deferParent === true;
        if (remoteChatRef.current && !wizardCoverActiveRef.current) {
            remoteDraftTextGate.note(nextValue);
            // Typing defers the publish to a trailing tick; an external write
            // replaces the draft right away so the composer follows it.
            if (deferred) remoteDraft.schedule(nextValue);
            else remoteDraft.replace(nextValue);
            return;
        }
        liveDraftRef.current = nextValue;
        draftTextGate.note(nextValue);
        if (deferred) draft.schedule(nextValue);
        else draft.replace(nextValue);
        if (activeTab.type === "project" || activeTab.type === "expert") {
            saveTabState(activeTab.id, { inputText: nextValue });
            return;
        }
        syncLocalDraft(nextValue, deferred);
    }, [activeTab.id, activeTab.type, draft.replace, draft.schedule, draftTextGate.note, remoteDraft.replace, remoteDraft.schedule, remoteDraftTextGate.note, saveTabState, syncLocalDraft]);
    const insertTemplateRef = useRef<((template: string) => void) | null>(null);
    const mcpRes = useAssistantMCPResources({ activeTabKey: activeTab?.id || "local", onInsertExpandedPrompt: useCallback((text: string) => insertTemplateRef.current?.(text), []) });
    const { activeMCPResources, removePendingMCPResource, clearPendingMCPResources } = mcpRes;
    const canSend = remoteChat
        ? remoteChat.canSend && remoteDraftTextGate.hasText
        : ready && !recordingActive && !cloudShareReadOnly && !isACPMirrorTabActive && (draftTextGate.hasText || pendingAttachments.length > 0 || selectedFilePaths.length > 0 || activeMCPResources.length > 0);
    const [welcomeTemplateOffer, setWelcomeTemplateOffer] = useState<WelcomeTemplateSaveOffer | null>(null);
    // Drop the save-offer when switching tabs.
    useEffect(() => {
        setWelcomeTemplateOffer(null);
    }, [activeTab.id]);
    const handleWelcomePromptSelect = useCallback((text: string, _meta?: WelcomePromptSubmitMeta) => {
        // Filled prompts from WelcomePromptParamDialog — free-form text, not slash commands.
        setComposeAction(null);
        setWelcomeTemplateOffer(null);
        updateInputValue(text);
        requestAnimationFrame(() => {
            if (inputRef.current) {
                inputRef.current.focus();
                inputRef.current.style.height = "auto";
                inputRef.current.style.height = inputRef.current.scrollHeight + "px";
                // Params are already filled in the dialog; place caret at end for review/send.
                inputRef.current.selectionStart = text.length;
                inputRef.current.selectionEnd = text.length;
            }
        });
    }, [updateInputValue, inputRef]);
    useEffect(() => {
        const onPluginDraft = (event: Event) => {
            const detail = (event as CustomEvent<{ text?: string }>)?.detail;
            const text = typeof detail?.text === "string" ? detail.text : "";
            if (!text.trim()) return;
            updateInputValue(text);
            requestAnimationFrame(() => {
                if (inputRef.current) {
                    inputRef.current.focus();
                    inputRef.current.style.height = "auto";
                    inputRef.current.style.height = inputRef.current.scrollHeight + "px";
                    inputRef.current.selectionStart = text.length;
                    inputRef.current.selectionEnd = text.length;
                }
            });
        };
        window.addEventListener(PLUGIN_DRAFT_PROMPT_EVENT, onPluginDraft);
        return () => window.removeEventListener(PLUGIN_DRAFT_PROMPT_EVENT, onPluginDraft);
    }, [updateInputValue, inputRef]);
    const selectedFileName = selectedFilePath ? selectedFilePath.split(/[/\\]/).pop() || selectedFilePath : "";
    const pinnedNewsRef = useRef<ChatMessage[]>(EMPTY_CHAT_MESSAGES);
    const { pinnedNews, otherMessages } = useMemo(() => {
        let hasPinned = false;
        for (let i = 0; i < displayMessages.length; i += 1) {
            if (isPinnedNewsMessage(displayMessages[i])) {
                hasPinned = true;
                break;
            }
        }
        if (!hasPinned) {
            pinnedNewsRef.current = EMPTY_CHAT_MESSAGES;
            return { pinnedNews: EMPTY_CHAT_MESSAGES, otherMessages: displayMessages };
        }
        const pinned: ChatMessage[] = [];
        const other: ChatMessage[] = [];
        for (const m of displayMessages) {
            if (isPinnedNewsMessage(m)) {
                if (pinned.length < 2) pinned.push(m);
            } else {
                other.push(m);
            }
        }
        const prev = pinnedNewsRef.current;
        const stablePinned = prev.length === pinned.length && prev.every((m, idx) => m === pinned[idx])
            ? prev
            : (pinnedNewsRef.current = pinned);
        return { pinnedNews: stablePinned, otherMessages: other };
    }, [displayMessages]);
    // The goal card stays in history (collapseHostGoalChecklist keeps exactly
    // one) but the floating overlay owns its on-screen spot, top-right. A
    // completed goal retires the float (goalChecklistOverlayBodyFromText).
    // The scan runs per transcript render; the regex parse only re-runs when
    // the checklist text itself changes, since the tail re-renders per token.
    const latestGoalChecklistText = useMemo(
        () => (remoteChat ? "" : latestHostGoalChecklistText(otherMessages)),
        [otherMessages, remoteChat],
    );
    const goalChecklistOverlayText = useMemo(
        () => goalChecklistOverlayBodyFromText(latestGoalChecklistText),
        [latestGoalChecklistText],
    );
    const { remoteTranscript, remoteRenderedMessages, remoteRenderedProgress, remoteEmptyContent } = useRemoteAssistantChatNodes({ remoteChat, lang, theme: t });
    const conversationArchive = useConversationViewArchive({ messages: remoteChat ? remoteTranscript : otherMessages, scope: remoteChat ? `remote-control:${remoteChat.grantId}:${remoteChat.projectPath}` : ((isProjectTabActive || isExpertTabActive) && activeTab.id ? `tab:${activeTab.id}` : "desktop"), enabled: remoteChat ? true : ready, lang, theme: t });
    // 查看详情 for compacted turns: the hot row keeps the terminal answer;
    // the archive keeps the full body. Fetched per click, cached per scope+id.
    const [archivedDetail, setArchivedDetail] = useState<AssistantArchivedDetailState | null>(null);
    const archivedDetailCacheRef = useRef<Map<string, ChatMessage>>(new Map());
    const openArchivedDetail = useCallback((id: string) => {
        const trimmed = id.trim();
        if (!trimmed || remoteChat) return;
        const scope = (isProjectTabActive || isExpertTabActive) && activeTab.id ? `tab:${activeTab.id}` : "desktop";
        const cacheKey = `${scope}\0${trimmed}`;
        const cached = archivedDetailCacheRef.current.get(cacheKey);
        if (cached) {
            setArchivedDetail({ id: trimmed, status: "ready", message: cached });
            return;
        }
        setArchivedDetail({ id: trimmed, status: "loading" });
        if (typeof LoadAIAssistantUIMessageDetail !== "function") {
            setArchivedDetail({ id: trimmed, status: "missing" });
            return;
        }
        LoadAIAssistantUIMessageDetail(scope, trimmed).then((row) => {
            const message = row && row.id ? (row as ChatMessage) : null;
            if (!message) {
                setArchivedDetail({ id: trimmed, status: "missing" });
                return;
            }
            archivedDetailCacheRef.current.set(cacheKey, message);
            setArchivedDetail({ id: trimmed, status: "ready", message });
        }).catch(() => {
            setArchivedDetail({ id: trimmed, status: "missing" });
        });
    }, [activeTab.id, isExpertTabActive, isProjectTabActive, remoteChat]);
    const closeArchivedDetail = useCallback(() => setArchivedDetail(null), []);
    const transcriptMessages = conversationArchive.visibleMessages;
    const locatorTurns = useMemo(
        () => chatSessionLocatorTurns(conversationArchive.locatorMessages),
        [conversationArchive.locatorMessages],
    );
    // Hover-card material is built lazily per hover, not copied on every
    // streaming flush. Negative lookups stay uncached — a turn whose archive
    // rows have not loaded yet resolves on a later hover.
    const locatorDetailsCacheRef = useRef<{
        source: readonly ChatMessage[] | null;
        map: Map<string, ChatSessionLocatorTurnDetails>;
    }>({ source: null, map: new Map() });
    const getLocatorTurnDetails = useCallback((id: string): ChatSessionLocatorTurnDetails | undefined => {
        const source = conversationArchive.getLocatorSourceMessages();
        const cache = locatorDetailsCacheRef.current;
        if (cache.source !== source) {
            cache.source = source;
            cache.map.clear();
        }
        const cached = cache.map.get(id);
        if (cached) return cached;
        const computed = chatSessionLocatorTurnDetails(id, source);
        if (computed) cache.map.set(id, computed);
        return computed;
    }, [conversationArchive.getLocatorSourceMessages]);
    const [branchPoints, setBranchPoints] = useState<ConversationBranchPointLike[]>(EMPTY_BRANCH_POINTS);
    useEffect(() => {
        if (!isLocalTabActive || otherMessages.length < 2 || sending || streaming) {
            setBranchPoints(prev => (prev.length === 0 ? prev : EMPTY_BRANCH_POINTS));
            return;
        }
        let cancelled = false;
        GetConversationBranchPoints()
            .then(points => {
                if (cancelled) return;
                const next = Array.isArray(points) && points.length > 0 ? points : EMPTY_BRANCH_POINTS;
                setBranchPoints(prev => (prev === next ? prev : next));
            })
            .catch(() => {
                if (!cancelled) setBranchPoints(prev => (prev.length === 0 ? prev : EMPTY_BRANCH_POINTS));
            });
        return () => {
            cancelled = true;
        };
    }, [isLocalTabActive, otherMessages.length, sending, streaming]);
    const branchPointByDisplayIndex = useMemo(() => {
        if (remoteChat || branchPoints.length === 0) return EMPTY_BRANCH_POINT_MAP;
        const map = new Map<number, ConversationBranchPointLike>();
        const offset = otherMessages.length - transcriptMessages.length;
        for (const point of branchPoints) {
            const index = Number(point?.index);
            if (!Number.isInteger(index) || index < offset) continue;
            map.set(index - offset, point);
        }
        return map.size > 0 ? map : EMPTY_BRANCH_POINT_MAP;
    }, [branchPoints, otherMessages.length, remoteChat, transcriptMessages.length]);
    // Keep active workflow and preview surfaces out of the welcome landing.
    const workflowExecutionActive = workflowState.active || workflowCurrentPhaseRunning || workflowState.splitMode || codePreviewState.active || showAgentView || codingConflictOpen;
    const landing = canShowWorkbenchLanding({ enabled: startOnWorkbenchHome, requested: workbenchHomeRequested, local: isLocalTabActive, coding: isPureCodingEnvironment, activeTask: !!activeAssistantTaskProp, progress: displayProgressMessages.length, thinking: showThinkingState, processing: showProcessingState, preparing: activeProjectPreparing, form: workflowAwaitingForm, generating: workflowFormGeneratingDocument, review: workflowAwaitingReview, starting: !!workflowStartingLabel, queue: queue.length, editing: queueEditDraftActive, interacted: queueInteractionStarted, workflowActive: workflowExecutionActive });
    // The local tab is the new-task wizard, not a task. Stored recovery
    // cards and leftover transcripts do not turn it into an execution page.
    // A live turn still paints so it can be stopped.
    const localIdleGuide = isLocalTabActive && !recordingActive && !liveWorkActive && !showThinkingState && !showProcessingState;
    const showWelcomeViewBase = ready && !onboardingIncomplete && !activeAssistantTaskProp && !workflowExecutionActive && (localIdleGuide || (conversationArchive.earlierCount === 0 && (landing || (otherMessages.length === 0 && displayProgressMessages.length === 0 && !showThinkingState && !showProcessingState && !activeProjectPreparing && !workflowAwaitingForm && !workflowFormGeneratingDocument && !workflowAwaitingReview && !workflowStartingLabel && queue.length === 0 && !queueEditDraftActive && !queueInteractionStarted && (isLocalTabActive || (isProjectTabActive && !isPureCodingEnvironment))))));
    const taskCreatedTimestamp = displayMessages.find((message: ChatMessage) => message.role === "user")?.timestamp ?? displayMessages[0]?.timestamp;
    const taskCreatedLabel = useMemo(() => formatTaskCreatedAt(taskCreatedTimestamp, lang), [taskCreatedTimestamp, lang]);
    const pendingUnfinishedStatus = isLocalTabActive ? "" : latestPendingUnfinishedStatus(displayMessages);
    const assistantTurnIncomplete = latestAssistantTurnIncomplete(displayMessages);
    const taskExecutionStatus = useMemo(() => resolveTaskExecutionStatus({
        lang,
        raw: activeTaskExecutionSnapshot.raw,
        pendingReview: !!activeTaskExecutionSnapshot.task?.active_workflow?.pending_review || workflowAwaitingReview,
        cancelPending,
        busy: liveWorkActive,
        // Restoring a tab or painting a restored phase is local UI work. It
        // must not outrank the durable pause/interrupt the sidebar row shows.
        backgroundPhaseActive: activeProjectPreparing || workflowCurrentPhaseRunning,
        hasOutput: activeTaskExecutionSnapshot.task?.has_output === true,
        hasMessages: displayMessages.length > 0,
        workflowActive: workflowState.active,
        codingStepCount: codingStepStatuses.length,
        codingStepsAllPassed: codingStepsAllPassed(codingStepStatuses),
        awaitingUserReview: workflowAwaitingReview,
        pendingUnfinishedStatus,
        turnIncomplete: assistantTurnIncomplete,
        openChatWork,
        executionStatus: codingExecutionStatus,
    }), [activeProjectPreparing, activeTaskExecutionSnapshot, assistantTurnIncomplete, cancelPending, codingExecutionStatus, codingStepStatuses, displayMessages.length, liveWorkActive, openChatWork, pendingUnfinishedStatus, lang, workflowAwaitingReview, workflowCurrentPhaseRunning, workflowState.active]);
    // One flag for the checklist, the chip, and the execution timeline. A
    // stored running step is only the cursor once this is false.
    const taskExecutionLive = taskExecutionStatus.tone === "running";
    const repoWikiProjectPath = cloudAgentCover
        ? String(remoteChat?.projectPath || "")
        : (isPureCodingEnvironment ? String(activeTab.projectPath || "") : "");
    const repoWikiAvailable = isPureCodingEnvironment || !!(cloudAgentCover && normalizeCloudTaskKind(remoteChat?.cloudKind) === "coding");
    const repoWiki = useRepoWiki({
        projectPath: repoWikiProjectPath,
        available: repoWikiAvailable,
        activeFilePath: cloudAgentCover ? cloudAgentPreview.state.activeFilePath : codePreviewState.activeFilePath,
        adoptFile: repoWikiAdoptFile,
        onOpened: handleRepoWikiOpened,
        executionSettled: cloudAgentCover
            ? !!remoteChat && !remoteComposerBusy && !remoteAssistantSending()
            : ["completed", "failed", "cancelled"].includes(taskExecutionStatus.tone),
    });
    // A finished checklist is not pinned over the composer, even if the approval
    // flag is stale. A finished session gets the same treatment: once the turn
    // lands on completed/cancelled, a leftover pending or running cursor — or a
    // lone restatement — has nothing left to report, so the bar folds away
    // instead of pinning a stale summary over the next prompt. A failed row is
    // not a close: that card stays so the failure can be read, and an
    // awaiting-start plan keeps its gate.
    // failed and waiting_review are the shared projection. A dependency skip
    // is still status skipped, so the all-skipped close must not hide it.
    const codingProjectionOpen = codingExecutionStatus === "failed" || codingExecutionStatus === "waiting_review";
    const codingChecklistRetired = !codingPlanGateOpen
        && !codingProjectionOpen
        && !codingChecklistSteps.some((step) => codingStepIsFailed(String(step?.status || "")))
        && (codingChecklistAllDone(codingChecklistSteps)
            || ((taskExecutionStatus.tone === "completed" || taskExecutionStatus.tone === "cancelled")
                && (codingChecklistSteps.length > 0 || !!codingRequirementRestatement)));
    // Report the live running signal so the sidebar task stats can merge it with
    // the durable snapshot (a pure agent loop run leaves no running snapshot).
    useEffect(() => {
        const onChange = props.onActiveTaskRunningChange as ((running: boolean) => void) | undefined;
        if (typeof onChange !== "function") return;
        onChange(taskExecutionLive);
    }, [taskExecutionLive, props.onActiveTaskRunningChange]);
    // Publish every busy task identity (project paths + expert IDs) so the
    // sidebar can mark all concurrently running rows — including detached
    // runs, backend continuations of a task that is not on screen, and
    // background chat tasks — as 进行中 (see useBusyTaskRunsSignal).
    useBusyTaskRunsSignal(sidebarLiveSessionKeys, props.onBusyTaskRunsChange);
    const pureCodingEmptyTitle = isRemoteMaintenanceEnvironment
        ? (remoteCodingNeedsReconnect
            ? localizeText(lang, "Remote maintenance needs SSH reconnect", "远程维护需要重新连接 SSH", "遠端維護需要重新連線 SSH")
            : localizeText(lang, "Remote maintenance ready", "远程维护已就绪", "遠端維護已就緒"))
        : isRemoteCodingDevEnvironment
        ? (remoteCodingNeedsReconnect
            ? localizeText(lang, "Remote coding environment needs SSH reconnect", "远程编程环境需要重新连接 SSH", "遠端程式環境需要重新連線 SSH")
            : localizeText(lang, "Remote coding environment connected", "远程编程环境已连接", "遠端程式環境已連線"))
        : localizeText(lang, "Coding environment ready", "编程环境已就绪", "程式環境已就緒");
    const pureCodingEmptyDescription = isRemoteMaintenanceEnvironment
        ? (remoteCodingNeedsReconnect
            ? localizeText(lang, "Reconnect above before continuing this maintenance task.", "请先在上方重新连接，再继续此维护任务。", "請先在上方重新連線，再繼續此維護任務。")
            : localizeText(lang, "Describe the incident or maintenance goal below. The assistant starts with read-only checks and asks before risky repairs.", "在下方描述故障或维护目标。助手会先进行只读检查，并在高风险修复前请求确认。", "在下方描述故障或維護目標。助手會先進行唯讀檢查，並在高風險修復前請求確認。"))
        : remoteCodingNeedsReconnect
            ? localizeText(lang, "Reconnect above before sending a programming task.", "请先在上方重新连接，再发送编程任务。", "請先在上方重新連線，再傳送程式任務。")
            : localizeText(lang, "Enter a programming task below to start working in this repository.", "在下方输入编程任务，即可开始处理此仓库。", "在下方輸入程式任務，即可開始處理此倉庫。");
    const showPureCodingEmptyState = isPureCodingEnvironment
        && ready
        && !onboardingIncomplete
        && !activeProjectPreparing
        && displayMessages.length === 0
        && conversationArchive.earlierCount === 0
        && !showThinkingState
        && !showProcessingState;
    const pureCodingEmptyContent = showPureCodingEmptyState ? (
        <AssistantPureCodingEmptyState
            remote={isRemoteCodingDevEnvironment}
            remoteHost={activeTab.remoteHost}
            title={pureCodingEmptyTitle}
            description={pureCodingEmptyDescription}
            theme={t}
        />
    ) : undefined;
    // Returning to an empty welcome state should clear any leftover save offer.
    useEffect(() => {
        if (showWelcomeViewBase) setWelcomeTemplateOffer(null);
    }, [showWelcomeViewBase]);
    const hasConversation = otherMessages.length + displayProgressMessages.length > 0 || conversationArchive.earlierCount > 0;

    // Clear the workflow-starting indicator only when a definitive workflow UI takes over.
    // Do NOT clear on transient states (isBusy, showThinkingState) — they flash briefly
    // and the welcome page would return before the real workflow UI arrives.
    useEffect(() => {
        if (workflowStartingLabel && (hasConversation || workflowAwaitingForm || workflowFormGeneratingDocument || workflowAwaitingReview)) {
            setWorkflowStartingLabel(null);
        }
    }, [workflowStartingLabel, hasConversation, workflowAwaitingForm, workflowFormGeneratingDocument, workflowAwaitingReview]);
    const chatProgressMessages = useMemo(
        () => activeSessionHasWork ? displayProgressMessages.filter((msg: ChatMessage) => !isToolProgressMessage(msg)) : displayProgressMessages,
        [activeSessionHasWork, displayProgressMessages],
    );
    const compactProgressMessages = useMemo(() => compactCodingAgentProgressMessages(chatProgressMessages), [chatProgressMessages]);
    // Only use the last progress message when it is actually rendered. Tool
    // status is displayed by the processing indicator instead of a chat row;
    // scrolling for it would create a needless jump without new visible text.
    const lastRenderedProgressMessage = compactProgressMessages.at(-1);
    const localProgressActivityKey = lastRenderedProgressMessage?.id || "";
    const remoteLiveParts = remoteChat?.live?.parts;
    const remoteLastPart = remoteLiveParts && remoteLiveParts.length > 0 ? remoteLiveParts[remoteLiveParts.length - 1] : undefined;
    const remoteTailMsg = remoteTranscript.length > 0 ? remoteTranscript[remoteTranscript.length - 1] : undefined;
    const progressActivityKey = remoteChat
        ? `${remoteChat.live?.requestId || ""}|${remoteLiveParts?.length || 0}|${remoteLastPart?.kind || ""}:${remoteLastPart?.text?.length || 0}|${remoteTailMsg?.codingTimeline?.length || 0}`
        : localProgressActivityKey;
    const wizardScrollSuspendRef = useRef(false);
    const { clearScrolledUp, handleScroll, handleUserScrollIntent, jumpToUserTurn, outputContainerRef, outputEndRef, scrolledUp, scrollToBottom, unreadTail } = useAssistantOutputScroll({ activityKey: progressActivityKey, conversationKey: remoteChat ? `remote:${remoteChat.grantId}:${remoteChat.projectPath}` : activeTab.id, hasConversation: remoteChat ? remoteTranscript.length > 0 : hasConversation, messages: remoteChat ? remoteTranscript : displayMessages, ready: remoteChat ? true : ready, scrollToTopSeq, suspendedRef: wizardScrollSuspendRef });
    // Screen-based DOM window over the live transcript: pinned at the bottom
    // only the viewport plus two read screens stay mounted (enabled for both
    // local and cloud/remote chats so long cloud sessions stay 60fps).
    const conversationRenderWindow = useConversationRenderWindow({
        containerRef: outputContainerRef,
        messages: remoteChat ? remoteTranscript : transcriptMessages,
        conversationKey: remoteChat ? `remote-render:${remoteChat.grantId}:${remoteChat.projectPath}` : `render:${activeTab.id}`,
        suspendedRef: wizardScrollSuspendRef,
        enabled: remoteChat ? true : ready,
    });
    const renderWindowStart = conversationRenderWindow.windowStart;
    const pendingLocatorJumpRef = useRef("");
    const jumpToLocatorTurn = useCallback((id: string) => {
        if (jumpToUserTurn(id)) return;
        // The row may be unmounted by the render window; expand it first and
        // retry once the DOM commit lands.
        if (conversationRenderWindow.revealMessage(id)) {
            pendingLocatorJumpRef.current = id;
            return;
        }
        conversationArchive.revealArchiveMessage(id);
    }, [conversationArchive.revealArchiveMessage, conversationRenderWindow.revealMessage, jumpToUserTurn]);
    useEffect(() => {
        const id = pendingLocatorJumpRef.current;
        if (!id) return;
        pendingLocatorJumpRef.current = "";
        if (jumpToUserTurn(id)) return;
        conversationArchive.revealArchiveMessage(id);
    }, [conversationArchive.revealArchiveMessage, jumpToUserTurn, renderWindowStart]);
    const scrollTranscriptBy = useCallback((deltaY: number) => {
        const scroller = outputContainerRef.current;
        if (!scroller || !deltaY) return;
        handleUserScrollIntent({ type: "wheel", deltaY, target: scroller, currentTarget: scroller });
        scroller.scrollTop += scrollTopDeltaCssPx(deltaY, scroller);
    }, [handleUserScrollIntent, outputContainerRef]);
    useEffect(() => {
        if (activeTab.type !== "project") return;
        const previous = latestProjectCloseSnapshotRef.current;
        const keepScroll = !!remoteChat && previous?.tabId === activeTab.id;
        latestProjectCloseSnapshotRef.current = {
            tabId: activeTab.id,
            projectPath: activeTab.projectPath,
            messages: displayMessages,
            inputText: liveDraftRef.current,
            scrollTop: keepScroll ? (previous?.scrollTop || 0) : (outputContainerRef.current?.scrollTop || 0),
        };
    }, [activeTab.id, activeTab.projectPath, activeTab.type, displayMessages, outputContainerRef, remoteChat]);
    const handleInputResizeEnd = useCallback(() => {
        scrollToBottom("auto", true, 2);
    }, [scrollToBottom]);
    const { inputAreaHeight, resizeInput, startInputResize } = useResizableAssistantInput(inputRef, handleInputResizeEnd);
    useContinueEditTaskResultDraft({ lang, inputRef, updateInputValue, resizeInput });
    useCiteMermaidDiagramDraft({ lang, inputRef, updateInputValue, resizeInput });
    useEffect(() => {
        if (activeTab.type === "project" || activeTab.type === "expert") return;
        // Only a write from the outside owns the field. Our own echo lags
        // behind the text the composer owns: adopting it would roll the field
        // back to a snapshot and eat the characters typed since.
        if (!draftInputExternal) return;
        draft.adopt(draftInputValue);
    }, [activeTab.type, draft.adopt, draftInputExternal, draftInputValue]);
    useEffect(() => {
        const timer = setTimeout(() => inputRef.current?.focus(), 100);
        return () => clearTimeout(timer);
    }, []);
    useEffect(() => {
        return () => {
            if (projectTabIdsPersistTimerRef.current) {
                clearTimeout(projectTabIdsPersistTimerRef.current);
                projectTabIdsPersistTimerRef.current = null;
            }
            firingEntryIdsRef.current.clear();
            drainingEntryIdsRef.current.clear();
            continueQueueDrainSessionKeysRef.current.clear();
            queueAutoDrainArmedSessionKeysRef.current.clear();
        };
    }, []);
    useEffect(() => {
        if (!maximized && inline) return;
        const handler = (e: KeyboardEvent) => {
            if (e.key !== "Escape") return;
            if (inline && maximized) {
                onToggleMaximize?.();
                return;
            }
            if (!inline) onClose();
        };
        window.addEventListener("keydown", handler);
        return () => window.removeEventListener("keydown", handler);
    }, [onClose, inline, maximized, onToggleMaximize]);
    const applyInputValue = useCallback((nextValue: string) => {
        updateInputValue(nextValue);
        requestAnimationFrame(() => {
            resizeInput();
            if (!inputRef.current) return;
            inputRef.current.focus();
            const caret = nextValue.length;
            inputRef.current.setSelectionRange(caret, caret);
        });
    }, [resizeInput, updateInputValue]);
    const pendingAttachmentsRef = useRef(pendingAttachments);
    pendingAttachmentsRef.current = pendingAttachments;
    const selectedFilePathsRef = useRef(selectedFilePaths);
    selectedFilePathsRef.current = selectedFilePaths;
    const readInputAttachments = useCallback((): ComposerAttachmentSnapshot => ({
        pending: historyAttachmentsFromSources(pendingAttachmentsRef.current, []),
        selectedFilePaths: selectedFilePathsRef.current,
    }), []);
    const applyInputAttachments = useCallback((next: ComposerAttachmentSnapshot) => {
        setPendingAttachments(next.pending.map(item => ({ ...item })));
        if (setSelectedFilePaths) setSelectedFilePaths(next.selectedFilePaths);
        else if (next.selectedFilePaths.length === 0) clearSelectedFile?.();
    }, [clearSelectedFile, setPendingAttachments, setSelectedFilePaths]);
    const { acceptHistoryText, exitHistoryBrowsing, isSelectionCollapsedAtBoundary, recallHistory, rememberHistoryEdit, resetHistoryBrowsing } = useAssistantInputHistory({
        applyInputValue,
        applyInputAttachments,
        readInputAttachments,
        inputRef,
        inputValue,
        submittedPrompts,
        submittedPromptAttachments,
    });
    const recordPrompt = useCallback((text: string, attachments?: AttachmentInfo[]) => {
        const normalized = historyAttachmentsFromSources(attachments || [], []);
        if (normalized.length > 0) recordSubmittedPrompt?.(text, normalized);
        else recordSubmittedPrompt?.(text);
    }, [recordSubmittedPrompt]);
    const handleComposeActionChange = useCallback((action: ComposeAction | null) => {
        setComposeAction(action);
        requestAnimationFrame(() => inputRef.current?.focus());
    }, []);
    const clearComposerDraft = useCallback((options?: { clearAttachments?: boolean; focus?: boolean }) => {
        resetHistoryBrowsing();
        setComposeAction(null);
        updateInputValue("");
        if (inputRef.current) {
            // Controlled <textarea> keeps the previous DOM value until React re-renders.
            // Clear it immediately so a rapid second Enter cannot re-read the same draft
            // via `inputRef.current?.value ?? inputValue` and double-queue/send.
            inputRef.current.value = "";
            inputRef.current.style.height = "auto";
        }
        if (options?.clearAttachments) {
            setPendingAttachments([]);
            clearSelectedFile?.();
            clearPendingMCPResources();
        }
        if (options?.focus !== false) {
            requestAnimationFrame(() => inputRef.current?.focus());
        }
    }, [clearPendingMCPResources, clearSelectedFile, resetHistoryBrowsing, setPendingAttachments, updateInputValue]);
    useChatTaskActionBridge({ resumeChatTask, cancelChatTask, steerChatTask, answerChatTask });
    const handleRunChatTaskInBackground = useRunChatTaskInBackground({
        inputRef,
        inputValue,
        activeSessionKey,
        projectPath: isProjectTabActive ? activeTab.projectPath || "" : "",
        dispatchChatTask,
        clearComposerDraft,
    });
    const newConversationInFlightRef = useRef(false);
    const handlePlusMenuAction = useCallback((actionId: PlusMenuActionId) => {
        if (actionId === "newConversation") {
            // Same behavior as the title-bar "New conversation" control.
            if (inputLocked || newConversationInFlightRef.current) return;
            newConversationInFlightRef.current = true;
            // Clear local draft/attachments immediately for snappier UI while history resets.
            clearComposerDraft({ clearAttachments: true, focus: true });
            void Promise.resolve(clearActiveHistory()).finally(() => {
                newConversationInFlightRef.current = false;
            });
            return;
        }
        if (actionId === "mcpResource") { mcpRes.openResourcePicker(); return; }
        if (actionId === "mcpPrompt") { mcpRes.openPromptPicker(); }
    }, [clearActiveHistory, clearComposerDraft, inputLocked, mcpRes.openPromptPicker, mcpRes.openResourcePicker]);
    /** Shared /btw dispatch used by typed send, voice, queue drain, and queue fire. */
    const dispatchBtwText = useCallback(async (commandText: string): Promise<boolean> => {
        if (!sendBtwMessage || !isBtwCommandText(commandText)) return false;
        // /btw on the new-task page is a new task, not a side query on this session.
        if (isLocalTabActive) return (await launchNewTaskFromTextRef.current?.(commandText.trim())) === true;
        const recorded = commandText.trim();
        try {
            await sendBtwMessage(btwQueryFromText(recorded));
            // Only record after a successful handoff so failed sends can be retried cleanly.
            recordPrompt(recorded);
            return true;
        } catch (err: unknown) {
            console.warn("[AIAssistantPanel] /btw send failed", err);
            return false;
        }
    }, [isLocalTabActive, recordPrompt, sendBtwMessage]);
    const handleInsertTemplate = useCallback((template: string) => {
        setComposeAction(null);
        updateInputValue(template);
        requestAnimationFrame(() => {
            if (!inputRef.current) return;
            inputRef.current.focus();
            inputRef.current.style.height = "auto";
            inputRef.current.style.height = inputRef.current.scrollHeight + "px";
            const caret = template.length;
            inputRef.current.setSelectionRange(caret, caret);
        });
    }, [updateInputValue]);
    insertTemplateRef.current = handleInsertTemplate;
    const fireSlashInFlightRef = useRef(false);
    const handleFireSlashCommand = useCallback(async (command: FireSlashCommand) => {
        // Under the wizard cover a palette pick must not leak into the covered
        // remote session; typed slashes still launch through the wiring on Enter.
        if (wizardCoverActiveRef.current) return;
        if (remoteAssistantActive()) {
            if (!remoteAssistantCanSend() || remoteAssistantSending()) return;
            remoteDraftTextGate.note("");
            remoteDraft.replace("");
            const sent = await remoteAssistantSend(command);
            if (!sent) {
                const current = inputRef.current?.value ?? remoteDraft.value;
                remoteDraft.replace(current.trim() ? current : command);
            }
            return;
        }
        if (!ready || fireSlashInFlightRef.current) return;
        // Slash palette actions are task intents too.  Do not let this UI-only
        // shortcut bypass a preparing/disconnected remote coding lifecycle.
        if (!codingTaskReadyForIntents) {
            addEntry(command, [], { autoDrain: true, steerWhenBusy: false });
            queueAutoDrainArmedSessionKeysRef.current.add(activeSessionKey);
            return;
        }
        fireSlashInFlightRef.current = true;
        setComposeAction(null);
        // Immediate slash commands (/help, /memory, …) are handled before the agent
        // loop on the backend — always send now, never park them behind the busy queue.
        clearScrolledUp();
        try {
            const sent = await sendMessageForTab(command);
            if (sent !== false) recordPrompt(command);
        } finally {
            fireSlashInFlightRef.current = false;
            requestAnimationFrame(() => inputRef.current?.focus());
        }
    }, [activeSessionKey, addEntry, clearScrolledUp, codingTaskReadyForIntents, ready, recordPrompt, sendMessageForTab]);
    const handleClearInput = useCallback(() => {
        if (remoteChatRef.current && !wizardCoverActiveRef.current) {
            remoteDraftTextGate.note("");
            remoteDraft.replace("");
            return;
        }
        clearComposerDraft({ clearAttachments: false });
    }, [clearComposerDraft]);
    const sendInFlightRef = useRef(false);
    /**
     * Single dispatch path for non-composer callers (window events, branch
     * controls, integrations). Those callers do not have an input widget to
     * enforce the lifecycle themselves, so queue their intent until the owning
     * coding environment is prepared and, for remote workbenches, connected.
     */
    const dispatchTaskIntent = useCallback(async (text: string, options?: Record<string, unknown>): Promise<boolean> => {
        const trimmed = text.trim();
        if (!trimmed) return false;
        if (remoteAssistantActive()) {
            if (!remoteAssistantCanSend() || remoteAssistantSending()) return false;
            return remoteAssistantSend(trimmed);
        }
        if (!codingTaskReadyForIntents) {
            const queued = addEntry(trimmed, [], { autoDrain: true, steerWhenBusy: false });
            if (queued) queueAutoDrainArmedSessionKeysRef.current.add(activeSessionKey);
            return queued !== null;
        }
        return sendMessageForTab(trimmed, options);
    }, [activeSessionKey, addEntry, codingTaskReadyForIntents, sendMessageForTab]);
    dispatchTaskIntentRef.current = dispatchTaskIntent;
    /** Welcome param dialog "Send now": dispatch without requiring a second click. */
    const handleWelcomePromptSend = useCallback(async (text: string, meta?: WelcomePromptSubmitMeta) => {
        const trimmed = (text || "").trim();
        if (!trimmed || cloudShareReadOnlyRef.current || remoteAssistantActive()) return;
        if (startOnWorkbenchHome) dismissWorkbenchHome();
        setComposeAction(null);
        if (!ready) {
            handleWelcomePromptSelect(trimmed, meta);
            return;
        }
        // Live mic: do not queue — user must finish via the recording card.
        if (recordingActive || isACPMirrorTabActive) return;
        // Busy: queue like voice input so the message is not dropped.
        if (inputLocked || submitLocked) {
            addEntry(trimmed, [], { autoDrain: true });
            // Still offer save after queueing a scenario prompt.
            if (meta && shouldOfferWelcomeTemplateSave({ body: trimmed, title: meta.title })) {
                setWelcomeTemplateOffer({ title: meta.title, body: trimmed });
            }
            return;
        }
        if (sendInFlightRef.current) {
            handleWelcomePromptSelect(trimmed, meta);
            return;
        }
        sendInFlightRef.current = true;
        clearComposerDraft({ clearAttachments: true });
        clearScrolledUp();
        try {
            const sent = await sendMessageForTab(trimmed);
            if (sent !== false) {
                recordPrompt(trimmed);
                if (meta && shouldOfferWelcomeTemplateSave({ body: trimmed, title: meta.title })) {
                    setWelcomeTemplateOffer({ title: meta.title, body: trimmed });
                }
            }
        } catch (err: unknown) {
            console.warn("[AIAssistantPanel] Welcome prompt send failed", err);
            updateInputValue(trimmed);
        } finally {
            sendInFlightRef.current = false;
        }
    }, [
        dismissWorkbenchHome,
        startOnWorkbenchHome,
        ready,
        recordingActive,
        inputLocked,
        submitLocked,
        addEntry,
        clearComposerDraft,
        clearScrolledUp,
        sendMessageForTab,
        recordPrompt,
        handleWelcomePromptSelect,
        updateInputValue,
    ]);
    const handleWelcomeTemplateOfferSave = useCallback(() => {
        if (!welcomeTemplateOffer) return;
        const { templates } = saveWelcomeCustomTemplate({
            title: welcomeTemplateOffer.title,
            body: welcomeTemplateOffer.body,
        });
        // This save entry point is outside AssistantWelcomeView; keep its
        // snapshot on the same ordered, password-free sync path.
        syncLocalStartMenuTemplates(templates);
        setWelcomeTemplateOffer(null);
    }, [welcomeTemplateOffer]);
    const handleWelcomeTemplateOfferDismiss = useCallback(() => {
        setWelcomeTemplateOffer(null);
    }, []);
    const submitRecognizedVoiceText = useVoiceTextSubmit({
        addEntry,
        clearComposerDraft,
        codingTaskReadyForIntents,
        composeAction,
        dispatchBtwText,
        inputLocked,
        newConversationInFlightRef,
        ready,
        recordSubmittedPrompt: recordPrompt,
        recordingActive,
        refreshQueueInFlight,
        sendBtwMessage,
        sendInFlightRef,
        sendMessageForTab,
        setComposeAction,
        updateInputValue,
    });
    const voiceInput = useVoiceInput(submitRecognizedVoiceText, audioInputDeviceId || '');
    const { finishVoicePointer, handleVoiceClick, handleVoicePointerDown, handleVoicePointerLeave } = useAIAssistantVoiceControls({
        inputRef,
        petFocusInputSeq,
        petVoiceStartSeq,
        ready,
        voiceInput,
    });
    const pptStyleChoiceRef = useRef<PPTStyleChoice | null>(null);
    const handlePPTStyleChoice = useCallback((choice: PPTStyleChoice | null) => {
        pptStyleChoiceRef.current = choice;
    }, []);
    const handleCancelEdit = useCallback(() => setEditingEntryId(null), []);
    const handleSend = useCallback(async (source?: unknown) => {
        if (remoteAssistantActive()) {
            if (!remoteAssistantCanSend()) return;
            const commanded = typeof source === "string" ? source.trim() : "";
            const text = (commanded || (inputRef.current?.value ?? "")).trim();
            if (!text) return;
            // A pending ack is transient — keep the draft so nothing vanishes.
            if (remoteAssistantSending()) return;
            // Editing a queued row owns Enter: the composer text re-queues as
            // the entry (the original row was extracted into the composer),
            // the same rule the local queue keeps.
            const editing = queueEditDraftActive;
            // Busy round = local parity: Enter creates a durable type-ahead
            // queue entry that drains when the task idles; the running turn
            // is untouched.
            if (remoteComposerBusy || editing) {
                addEntry(text, [], { autoDrain: remoteComposerBusy ? true : undefined, steerWhenBusy: false });
                remoteDraftTextGate.note("");
                remoteDraft.replace("");
                return;
            }
            remoteDraftTextGate.note("");
            remoteDraft.replace("");
            const sent = await remoteAssistantSend(text);
            if (!sent) {
                const current = inputRef.current?.value ?? remoteDraft.value;
                remoteDraft.replace(current.trim() ? current : text);
            }
            return;
        }
        if (cloudShareReadOnlyRef.current) return;
        if (startOnWorkbenchHome && workbenchHomeRequested) dismissWorkbenchHome();
        if (recordingActive) return;
        const commanded = typeof source === "string" ? source.trim() : "";
        const rawInputValue = commanded || (inputRef.current?.value ?? inputValue);
        const sendAttachments = commanded ? [] as typeof pendingAttachments : pendingAttachments;
        const sendPaths = commanded ? [] as string[] : selectedFilePaths;
        const sendMCPResources = commanded ? EMPTY_PENDING_MCP_RESOURCES : activeMCPResources;
        const clearDraft: typeof clearComposerDraft = commanded ? () => undefined : clearComposerDraft;
        const text = applyComposeActionToText(rawInputValue, composeAction);
        const asPPTModelText = (value: string) => (
            activeTab.type === "expert" && activeTab.expertId === "builtin-pptx-maker"
                ? withConfirmedPPTStyle(value, pptStyleChoiceRef.current)
                : value
        );
        if (isHistoryResetCommandText(text) && sendAttachments.length === 0 && sendPaths.length === 0) {
            if (newConversationInFlightRef.current) return;
            newConversationInFlightRef.current = true;
            clearDraft({ clearAttachments: true });
            void Promise.resolve(sendMessageForTab(text)).finally(() => {
                newConversationInFlightRef.current = false;
            });
            return;
        }
        // Prevent duplicate submits before the session reports busy, but keep
        // the type-ahead queue usable while an existing session is running.
        if (sendInFlightRef.current && !submitLocked && !queueEditDraftActive) return;
        // Clear reconnect success once the user continues coding.
        if (remoteReconnect.success) {
            setRemoteReconnect(prev => (prev.success ? { ...prev, success: "" } : prev));
        }
        // Do this before the /btw and install fast paths. Those paths normally
        // bypass busy-state queuing, but a disconnected remote workbench must
        // not dispatch any tab-owned command until SSH reconnect succeeds.
        if (!codingTaskReadyForIntents && !queueEditDraftActive) {
            if (!text && sendAttachments.length === 0 && sendPaths.length === 0) return;
            const attachments: AttachmentInfo[] = [...sendAttachments];
            for (const fp of sendPaths) {
                const fileName = fp.split(/[/\\]/).pop() || fp;
                const ext = "." + (fileName.split(".").pop() || "").toLowerCase();
                attachments.push({ filePath: fp, isImage: isImageFilePath(fp), fileName, extension: ext });
            }
            setQueueInteractionStarted(true);
            addEntry(asPPTModelText(text || rawInputValue), attachments, { autoDrain: true, steerWhenBusy: false });
            queueAutoDrainArmedSessionKeysRef.current.add(activeSessionKey);
            setComposeAction(null);
            clearDraft({ clearAttachments: true });
            return;
        }
        if (isBtwCommandText(text) && sendBtwMessage) {
            sendInFlightRef.current = true;
            // Clear immediately — SendBtwQuery only resolves after the full side-query loop.
            clearDraft({ clearAttachments: true });
            try {
                const ok = await dispatchBtwText(text);
                if (!ok) {
                    // Restore draft so the user can retry after a hard failure.
                    updateInputValue(text);
                    setComposeAction("btw");
                }
            } finally {
                sendInFlightRef.current = false;
            }
            return;
        }
        // /skill /mcp /plugin install commands: always dispatch now (backend
        // handles them before the agent loop). If a send is already in flight,
        // queue the command so it is not silently dropped (matches voice path).
        // Normalize fullwidth slash / CLI prefix / aliases before send.
        const installText = normalizeInstallCommandText(text);
        if (installText) {
            if (sendInFlightRef.current) {
                addEntry(installText, [], { autoDrain: true });
                setComposeAction(null);
                clearDraft({ clearAttachments: true });
                return;
            }
            sendInFlightRef.current = true;
            setComposeAction(null);
            clearDraft({ clearAttachments: true });
            clearScrolledUp();
            try {
                const sent = await sendMessageForTab(installText);
                if (sent !== false) recordPrompt(installText);
            } catch (err: unknown) {
                console.warn("[AIAssistantPanel] install command send failed", err);
                updateInputValue(installText);
            } finally {
                sendInFlightRef.current = false;
                refreshQueueInFlight();
            }
            return;
        }
        const goalControlBypass = !baseInputLocked && !queueEditDraftActive && isGoalSessionControlCommandText(text) && sendAttachments.length === 0 && sendPaths.length === 0;
        if ((submitLocked && !goalControlBypass) || queueEditDraftActive) {
            if (!text && sendAttachments.length === 0 && sendPaths.length === 0) {
                if (queueEditDraftActive) {
                    setQueueEditDraftActive(false);
                    clearDraft({ clearAttachments: false });
                }
                return;
            }
            console.info("[AIAssistantPanel] queue input", {
                activeTabId: activeTab.id,
                activeTabType: activeTab.type,
                projectPath: activeTab.projectPath || "",
                submitLocked,
                queueEditDraftActive,
                sending,
                sendingSessionKey: sendingSessionKey || undefined,
                busySessionKeys,
                streaming,
                streamingSessionKey: streamingSessionKey || undefined,
                streamingSessionKeys,
                activeSessionKey,
                activeSessionIsSending,
                activeSessionIsStreaming,
                cancelPending,
                textLength: text.length,
                attachmentCount: sendAttachments.length + sendPaths.length,
                composeAction: composeAction || undefined,
            });
            const attachments: AttachmentInfo[] = [...sendAttachments];
            for (const fp of sendPaths) {
                const fileName = fp.split(/[/\\]/).pop() || fp;
                const ext = "." + (fileName.split(".").pop() || "").toLowerCase();
                attachments.push({ filePath: fp, isImage: isImageFilePath(fp), fileName, extension: ext });
            }
            setQueueInteractionStarted(true);
            // Queue stores the composed command text so /goal (and similar) survive drain.
            addEntry(asPPTModelText(text || rawInputValue), attachments, {
                autoDrain: submitLocked,
                // Enter creates a normal durable next-turn queue item. The
                // user explicitly chooses same-turn steering with this entry's
                // fire/attach button after it appears in the queue.
                steerWhenBusy: false,
            });
            if (submitLocked) {
                queueAutoDrainArmedSessionKeysRef.current.add(activeSessionKey);
            }
            setQueueEditDraftActive(false);
            clearDraft({ clearAttachments: true });
            return;
        }
        if (!text && sendPaths.length === 0 && sendAttachments.length === 0 && sendMCPResources.length === 0) return;
        const allFilePaths: string[] = [...sendPaths];
        for (const att of sendAttachments) {
            if (att.filePath.trim()) allFilePaths.push(att.filePath.trim());
        }
        const displayAttachments = [
            ...sendAttachments.map(att => ({
                filePath: att.filePath,
                fileName: att.fileName,
                extension: att.extension,
                isImage: att.isImage,
            })),
            ...sendPaths.map(attachmentInfoFromFilePath),
        ];
        sendInFlightRef.current = true;
        clearDraft({ clearAttachments: true });
        clearScrolledUp();
        try {
            const outgoing = allFilePaths.length > 0 ? buildOutgoingMessageMulti(asPPTModelText(text), allFilePaths) : asPPTModelText(text);
            const sent = await sendMessageForTab(outgoing, {
                displayText: buildAttachmentDisplayText(text, displayAttachments),
                displayAttachments,
                ...(sendMCPResources.length > 0 ? { mcp_resources: sendMCPResources } : {}),
            });
            if (sent !== false) {
                if (
                    !(showWelcomeViewBase && isLocalTabActive)
                    && !!goalCreateCommand(text)
                    && !!getSessionGoalBarFn()
                ) {
                    setPendingGoalLaunch({ sessionKey: activeSessionKey, sawLiveWork: false });
                }
                recordPrompt(text, displayAttachments);
            }
            // The shared send path refused the turn (e.g. cloud workspace lease
            // recovery failed). Restore the draft so the user can retry instead
            // of losing the text — but never clobber typing started mid-flight.
            else if (!(inputRef.current?.value || "").trim()) updateInputValue(text);
        } finally {
            sendInFlightRef.current = false;
        }
    }, [activeMCPResources, activeSessionIsSending, activeSessionIsStreaming, activeSessionKey, baseInputLocked, clearScrolledUp, activeTab.expertId, activeTab.id, activeTab.projectPath, activeTab.type, addEntry, busySessionKeys, cancelPending, clearComposerDraft, codingTaskReadyForIntents, composeAction, dismissWorkbenchHome, dispatchBtwText, inputValue, isLocalTabActive, pendingAttachments, queueEditDraftActive, recordPrompt, recordingActive, refreshQueueInFlight, remoteComposerBusy, remoteReconnect.success, selectedFilePaths, sendBtwMessage, sendMessageForTab, sending, sendingSessionKey, showWelcomeViewBase, startOnWorkbenchHome, streaming, streamingSessionKey, streamingSessionKeys, submitLocked, updateInputValue, workbenchHomeRequested]);

    // --- New-task wizard (TaskConfigBar) wiring ---
    // Draft state, expert/workflow loading and the send orchestration live in
    // task-config/useTaskConfigWiring.ts; the panel only forwards its own scope.
    const taskConfigWiring = useTaskConfigWiring({
        activeTab, isLocalTabActive, lang, taskListProp, inputRef, inputValue,
        composeAction, inputLocked, assistantBusy: isBusy || cancelPending, keepExecutionSurface: recordingActive || isACPMirrorTabActive, localGuideVisible: showWelcomeViewBase && isLocalTabActive,
        startupNewTaskHome,
        pendingAttachments, selectedFilePaths,
        // Stash restore runs while the cover flag is still up; the text is the local composer's.
        showComposerText: (text) => { wizardCoverActiveRef.current = false; updateInputValue(text); },
        replacePendingAttachments: (items) => setPendingAttachments(items as typeof pendingAttachments), replaceSelectedFilePaths: (paths) => setSelectedFilePaths?.(paths),
        activeChatVisible: conversationArchive.earlierCount > 0 || otherMessages.some((message: ChatMessage) => message.role === "user" || message.role === "assistant"),
        handleSend, handleWelcomePromptSend,
        clearComposerDraft, guideInputValue: guideDraft.guideInputValue, guideInputRef: guideDraft.guideInputRef,
        guidePendingAttachments: guideDraft.guideAttachments, guideSelectedFilePaths: guideDraft.guidePaths, settleGuideAttachments: guideDraft.settleGuideAttachments, settleSessionAttachments: settlePendingAttachments, clearGuideDraft: guideDraft.clearGuideDraft,
        updateGuideDraft: guideDraft.updateGuideDraft,
        holdWizardComposer: () => { wizardCoverActiveRef.current = true; },
        fillLocalComposer: (text: string) => { wizardCoverActiveRef.current = true; updateInputValue(text); if (inputRef.current) inputRef.current.value = text; },
        getTabs, getTabState, saveTabState,
        activateTab, setQueueInteractionStarted, setQueueEditDraftActive, setEditingEntryId,
        showAlert, showConfirm,
    });
    launchNewTaskFromTextRef.current = taskConfigWiring.launchNewTaskFromText;
    wizardCoverActiveRef.current = taskConfigWiring.wizardOverlay;
    const composerExpert = composerExpertForOpenTab(activeTab, taskListProp, taskConfigWiring.taskConfig.experts);
    dismissCoveredNewTaskRef.current = taskConfigWiring.wizardOverlay ? taskConfigWiring.dismissWizardOverlay : null;
    wizardScrollSuspendRef.current = taskConfigWiring.wizardOverlay;
    const showWelcomeView = remoteChat ? false : showWelcomeViewBase;
    // A visible local welcome page is still hidden under the remote view, so
    // the wizard overlay must paint over it instead of relying on the guide.
    const wizardScreen = taskConfigWiring.wizardOverlay && ready && (!showWelcomeViewBase || !!remoteChat);
    // The new-task wizard covers the workbench. Pause the plan clock while it
    // is up; the ref is read by the countdown effect declared above.
    codingGateHoldRef.current = !!wizardScreen;
    const newTaskHome = showWelcomeView || wizardScreen;
    const separateGuide = wizardScreen && !isLocalTabActive;
    // The chat column must also paint while a cover is up over a VE/group
    // tab: the column is the only place the mirrored remote view and the
    // wizard render, and a VE active tab would otherwise keep both hidden
    // (a task-list cloud row or 新建任务 would then visibly do nothing).
    const showChatColumn = showChatUI || wizardScreen;
    // The same covers hide the VE/group panes (they stay mounted underneath).
    const conversationPanesCovered = !!remoteChat || separateGuide;
    const warmupChrome = !ready && !onboardingIncomplete && !showWelcomeView;
    const startupWarmup = warmupChrome && isLocalTabActive;
    const separateGuideWasRef = useRef(false);
    useEffect(() => {
        if (separateGuideWasRef.current && !separateGuide) guideDraft.dropGuideFiles();
        separateGuideWasRef.current = separateGuide;
    }, [separateGuide, guideDraft.dropGuideFiles]);
    const title = remoteChat
        ? remoteChat.taskName
        : startupWarmup
        ? initLabel
        : showWelcomeView && isLocalTabActive
        ? localizeText(lang, "New task", "新建任务", "新建任務")
        : (activeTab ? assistantTaskTitle(activeTab, lang, taskListProp) : localAssistantTabTitle(lang));

    useEffect(() => {
        // A mirrored remote/cloud session owns the queue while it is open —
        // its entries drain through remoteAssistantSend below, never through
        // a local sendMessageForTab turn.
        if (remoteChat) return;
        if (queue.length === 0) {
            continueQueueDrainSessionKeysRef.current.delete(activeSessionKey);
            queueAutoDrainArmedSessionKeysRef.current.delete(activeSessionKey);
        }
        // A diarized voice recording calls its speaker turns synchronously.
        // The second turn may enter the buffer before the first send has made
        // submitLocked true, so the ref is the authoritative immediate guard.
        // Install slash commands may drain while the agent is busy (backend
        // handles them before the agent loop); other queue items still wait
        // for !submitLocked.
        const headText = queue[0]?.text?.trim() ?? "";
        const headIsInstall = headText.length > 0 && isInstallCommandText(headText);
        const headIsReset = isHistoryResetCommandText(headText);
        const headIsGoalControl = isGoalSessionControlCommandText(headText);
        const headGuideOwnsQueue = showWelcomeView && isLocalTabActive && !headIsReset && !isConversationBranchCommandText(headText);
        const headIsGoalCreate = !headGuideOwnsQueue && !!goalCreateCommand(headText);
        const goalQuickBarMounted = !showWelcomeView && !remoteChat && !wizardScreen;
        const hasGoalBarAPI = !!getSessionGoalBarFn();
        const goalSnapshotSettled = !goalQuickBarMounted
            || !hasGoalBarAPI
            || (!!goalComposerState && sessionKeysMatch(goalComposerState.sessionKey, activeSessionKey) && goalComposerState.settled);
        const readyBase = ready && showChatUI && !sendInFlightRef.current;
        // A remote coding queue must never drain through a stale/disconnected SSH
        // workbench. Install commands also wait here: this tab owns a remote
        // coding session, so every queued control turn must retain that ordering.
        // /clear /new /reset interrupt the current turn and do not need SSH.
        // Treat an active goal's full multi-turn lifecycle as one running command:
        // queued entries wait until the goal finishes, and queued `/goal <objective>`
        // commands also wait while a paused or awaiting-user goal still owns the session.
        const effectiveSubmitLocked = headIsGoalControl ? baseInputLocked : submitLocked;
        const goalQueueHold = !headIsReset && !headIsInstall && !headIsGoalControl && (
            (headIsGoalCreate && goalBlocksCreate)
            || (!headGuideOwnsQueue && !goalSnapshotSettled)
        );
        const readyToDrainQueue = readyBase && (codingTaskReadyForIntents || headIsReset) && (!effectiveSubmitLocked || headIsInstall || headIsReset) && !goalQueueHold;
        const becameIdle = prevSubmitLockedRef.current && readyToDrainQueue;
        const returnedToChatIdle = !prevShowChatUIRef.current && readyToDrainQueue;
        const continueIdleDrain = continueQueueDrainSessionKeysRef.current.has(activeSessionKey) && readyToDrainQueue;
        const armedIdleDrain = queueAutoDrainArmedSessionKeysRef.current.has(activeSessionKey) && readyToDrainQueue;
        const persistedAutoDrain = !!queue[0]?.autoDrain && readyToDrainQueue;
        // A card on a project session repeats its resume prompt for every
        // drained line, so that queue waits. On the local page the line opens
        // a task. /branch is an immediate command on this same session.
        const hasPendingSlotCard = displayMessages.some((msg: ChatMessage) =>
            (msg.unfinishedSlot?.actions?.length ?? 0) > 0
            || (msg.recoverableSession?.actions?.length ?? 0) > 0);
        if (!remoteAssistantActive() && (isLocalTabActive || !hasPendingSlotCard) && (becameIdle || returnedToChatIdle || continueIdleDrain || armedIdleDrain || persistedAutoDrain) && queue.length > 0 && !queueEditDraftActive) {
            const entry = queue[0];
            if (firingEntryIdsRef.current.has(entry.id) || drainingEntryIdsRef.current.has(entry.id)) {
                prevSubmitLockedRef.current = submitLocked;
                prevShowChatUIRef.current = showChatUI;
                return;
            }
            continueQueueDrainSessionKeysRef.current.delete(activeSessionKey);
            queueAutoDrainArmedSessionKeysRef.current.delete(activeSessionKey);
            drainingEntryIdsRef.current.add(entry.id);
            refreshQueueInFlight();
            const entryText = entry.text.trim();
            const entrySessionKey = entry.sessionKey?.trim() || activeSessionKey;
            const sendEntryAsTurn = (outgoing: string) => sendMessageForTab(outgoing, {
                queue_session_key: entrySessionKey,
                displayText: buildAttachmentDisplayText(entry.text, entry.attachments),
                displayAttachments: entry.attachments,
            });
            console.info("[AIAssistantPanel] drain queued input", {
                activeTabId: activeTab.id,
                activeTabType: activeTab.type,
                projectPath: activeTab.projectPath || "",
                entrySessionKey,
                entryId: entry.id,
                textLength: entryText.length,
                attachmentCount: entry.attachments.length,
            });
            // Preserve /btw side-query semantics when draining the buffer queue.
            const entryIsBtw = isBtwCommandText(entryText) && !!sendBtwMessage;
            // Install commands must go through the plain send path (same as
            // handleFireEntry), not attachment-wrapping multi builders.
            const entryInstall = normalizeInstallCommandText(entryText);
            // A queued line on the new-task guide belongs to a new task page,
            // not the local session hiding behind the guide.
            const guideOwnsQueue = showWelcomeView && isLocalTabActive && !isHistoryResetCommandText(entryText) && !isConversationBranchCommandText(entryText);
            const drainPromise = guideOwnsQueue
                ? taskConfigWiring.launchNewTaskFromText(entry.text, entry.attachments.map((att) => att.filePath))
                : entryIsBtw
                ? dispatchBtwText(entryText)
                : entryInstall
                    ? sendEntryAsTurn(entryInstall)
                    : (isHistoryResetCommandText(entryText) || isConversationBranchCommandText(entryText))
                        ? sendEntryAsTurn(entryText)
                        : sendEntryAsTurn(buildOutgoingMessageMulti(entry.text, entry.attachments.map(att => att.filePath)));
            drainPromise.then((sent: boolean) => {
                if (sent === false) {
                    // The send was refused (e.g. cloud workspace lease recovery
                    // failed). Keep the entry in the queue but stop auto-drain
                    // retries so a persistent refusal cannot spin a drain loop;
                    // the user can still fire it manually once resolved.
                    updateEntry(entry.id, entry.text, entry.attachments, { autoDrain: false, steerWhenBusy: false });
                    return;
                }
				// A session forget/queue clear may have removed this item while the
				// send was unresolved. Only the operation that still owns the durable
				// queue item may continue draining or mutate prompt history.
				if (!removeEntry(entry.id)) return;
                if (!guideOwnsQueue && !!goalCreateCommand(entryText) && hasGoalBarAPI) {
                    setPendingGoalLaunch({ sessionKey: entrySessionKey, sawLiveWork: false });
                }
				continueQueueDrainSessionKeysRef.current.add(entrySessionKey);
                // dispatchBtwText already records the prompt; only record normal sends here.
                if (!entryIsBtw) recordPrompt(entryInstall ?? entry.text, entryInstall ? [] : entry.attachments);
            }).catch(() => {}).finally(() => {
                drainingEntryIdsRef.current.delete(entry.id);
                refreshQueueInFlight();
            });
        }
        prevSubmitLockedRef.current = submitLocked;
        prevShowChatUIRef.current = showChatUI;
    }, [activeSessionKey, activeTab.id, activeTab.projectPath, activeTab.type, baseInputLocked, codingTaskReadyForIntents, dispatchBtwText, displayMessages, goalBlocksCreate, goalComposerRunning, goalComposerState, isLocalTabActive, pendingGoalLaunchActive, queue, queueEditDraftActive, queueInFlightVersion, ready, recordPrompt, refreshQueueInFlight, remoteChat, removeEntry, sendBtwMessage, sendMessageForTab, showChatUI, showWelcomeView, submitLocked, taskConfigWiring.launchNewTaskFromText, updateEntry, wizardScreen]);
    // The mirrored task's own drain: once the round goes idle, the queue head
    // goes out one entry per idle window — remoteAssistantSend starts the next
    // turn, busy flips true, and the next drain waits for it to settle. A
    // refused send (transport gone, send rejected) stops the retry loop by
    // clearing autoDrain, exactly like the local queue does.
    const remoteDrainInFlightRef = useRef(false);
    useEffect(() => {
        if (!remoteChat) {
            remoteDrainInFlightRef.current = false;
            return;
        }
        if (!remoteChat.canSend || remoteComposerBusy || remoteAssistantSending() || queueEditDraftActive) {
            remoteDrainInFlightRef.current = false;
            return;
        }
        // Only entries queued as auto-drain (busy-Enter, persisted resumes)
        // fire on idle. An edited re-queue (autoDrain unset) waits for its
        // manual fire button — the same split the local drain triggers keep.
        const head = queue.find(entry => entry.autoDrain === true);
        if (!head || remoteDrainInFlightRef.current) return;
        remoteDrainInFlightRef.current = true;
        // Mark the row so a concurrent fire click cannot double-send it, and
        // the tray dims it like the local drain does.
        drainingEntryIdsRef.current.add(head.id);
        refreshQueueInFlight();
        void remoteAssistantSend(head.text).then(ok => {
            remoteDrainInFlightRef.current = false;
            drainingEntryIdsRef.current.delete(head.id);
            refreshQueueInFlight();
            if (ok !== false) removeEntry(head.id);
            else updateEntry(head.id, head.text, head.attachments, { autoDrain: false, steerWhenBusy: false });
        });
    }, [queue, queueEditDraftActive, remoteChat, remoteComposerBusy, removeEntry, updateEntry]);
    const handleFireEntry = useCallback(async (id: string) => {
        if (remoteAssistantActive()) {
            // Remote "send now": the entry goes out immediately; while the
            // mirrored task is busy the srv parks it and the row shows the
            // same 排队中 badge a typed steer gets.
            if (!remoteAssistantCanSend() || firingEntryIdsRef.current.has(id) || drainingEntryIdsRef.current.has(id)) return;
            const entry = queue.find(item => item.id === id);
            if (!entry) return;
            firingEntryIdsRef.current.add(id);
            refreshQueueInFlight();
            const sent = await remoteAssistantSend(entry.text);
            firingEntryIdsRef.current.delete(id);
            refreshQueueInFlight();
            if (sent !== false) removeEntry(id);
            return;
        }
        if (firingEntryIdsRef.current.has(id) || drainingEntryIdsRef.current.has(id)) return;
        const entry = queue.find(item => item.id === id);
        if (!entry) return;
        // "Send now" is still a coding-task intent. A queued remote task may
        // outlive the connection that created it, so it must wait for the same
        // lifecycle gate as typed, voice, slash-palette, and auto-drained input.
        // Leaving the entry intact lets the normal drain resume it after SSH
        // reconnects (or project preparation completes).
        const fireText = entry.text.trim();
        if (!codingTaskReadyForIntents && !isHistoryResetCommandText(fireText)) {
            queueAutoDrainArmedSessionKeysRef.current.add(entry.sessionKey?.trim() || activeSessionKey);
            return;
        }
        const entrySessionKey = entry.sessionKey?.trim() || activeSessionKey;
        const sendEntryAsTurn = (text: string) => sendMessageForTab(text, {
            queue_session_key: entrySessionKey,
            displayText: buildAttachmentDisplayText(entry.text, entry.attachments),
            displayAttachments: entry.attachments,
        });
        firingEntryIdsRef.current.add(id);
        refreshQueueInFlight();
        const entryText = entry.text.trim();
        try {
            // /btw is a side query, not a main-loop inject — keep its semantics.
            if (isBtwCommandText(entryText) && sendBtwMessage) {
                const ok = await dispatchBtwText(entryText);
				if (ok) removeEntry(id);
                return;
            }
            // Install slash commands must go through the main send path (backend
            // handles them before the agent loop), not guide/inject.
            const fireInstall = normalizeInstallCommandText(entryText);
            if (fireInstall) {
                const sent = await sendEntryAsTurn(fireInstall);
                if (sent !== false) {
					if (removeEntry(id)) recordPrompt(fireInstall);
                }
                return;
            }
            if (isHistoryResetCommandText(entryText)) {
                const sent = await sendEntryAsTurn(entryText);
                if (sent !== false) removeEntry(id);
                return;
            }
            if (!baseInputLocked && isGoalSessionControlCommandText(entryText)) {
                const sent = await sendEntryAsTurn(entryText);
                if (sent !== false) {
                    if (removeEntry(id)) recordPrompt(entryText);
                }
                return;
            }
            const outgoing = buildOutgoingMessageMulti(entry.text, entry.attachments.map(att => att.filePath));
            let injected = false;
            // Local-session lines open a task. Other owners still steer that turn.
            if (entrySessionKey === "desktop-user") {
                injected = (await sendEntryAsTurn(entry.text)) !== false;
            } else if (guideLaunchReference) {
                injected = await guideLaunchReference(outgoing, entrySessionKey, entry.id);
            } else if (injectSupplementary) {
                injected = await injectSupplementary(outgoing, entrySessionKey);
            }
            if (!injected) {
                // A turn can finish between rendering the busy state and the
                // steer RPC. Keep the entry, stop retrying steer, and let the
                // normal queue drain submit it as the next turn.
                updateEntry(id, entry.text, entry.attachments, { autoDrain: true, steerWhenBusy: false });
                return;
            }
			if (removeEntry(id)) recordPrompt(entry.text, entry.attachments);
        } catch {
            updateEntry(id, entry.text, entry.attachments, { autoDrain: true, steerWhenBusy: false });
            return;
        } finally {
            firingEntryIdsRef.current.delete(id);
            refreshQueueInFlight();
        }
    }, [activeSessionKey, baseInputLocked, codingTaskReadyForIntents, dispatchBtwText, guideLaunchReference, injectSupplementary, queue, recordPrompt, refreshQueueInFlight, remoteAssistantCanSend, remoteAssistantSend, removeEntry, sendBtwMessage, sendMessageForTab, updateEntry]);
    useEffect(() => {
        if (remoteAssistantActive()) return;
        if (activeProjectPreparing || cancelPending || recordingActive) return;
        // Preserve conversational order. In particular, a later ordinary
        // message must not jump ahead of a queued slash/control turn.
        const pendingSteer = queue[0]?.steerWhenBusy ? queue[0] : undefined;
        if (!pendingSteer) return;
        if (!activeSessionIsSending && !activeSessionIsStreaming) {
            // The turn ended before the effect ran. Convert to an ordinary
            // auto-draining follow-up instead of claiming it was attached.
            updateEntry(pendingSteer.id, pendingSteer.text, pendingSteer.attachments, { autoDrain: true, steerWhenBusy: false });
            return;
        }
        if (firingEntryIdsRef.current.has(pendingSteer.id) || drainingEntryIdsRef.current.has(pendingSteer.id)) return;
        void handleFireEntry(pendingSteer.id);
    }, [activeProjectPreparing, activeSessionIsSending, activeSessionIsStreaming, cancelPending, handleFireEntry, queue, recordingActive, remoteChat, updateEntry]);
    const handleDeleteEntry = useCallback((id: string) => {
        if (firingEntryIdsRef.current.has(id) || drainingEntryIdsRef.current.has(id)) return;
        removeEntry(id);
    }, [removeEntry]);
    // A queued entry cannot be attached or sent until its coding task has
    // completed setup and, for remote workbenches, SSH is connected. Reflect
    // that in the row controls instead of allowing a no-op "Send now" click.
    const isQueueEntryInFlight = useCallback((id: string) => (
        // A mirrored remote/cloud round has no local coding-task lifecycle —
        // only the explicit fire/drain marks count there.
        (!remoteChat && !codingTaskReadyForIntents)
        || firingEntryIdsRef.current.has(id)
        || drainingEntryIdsRef.current.has(id)
    ), [codingTaskReadyForIntents, queueInFlightVersion, remoteChat]);
    const handleReorderEntry = useCallback((fromIndex: number, toIndex: number) => {
        const moving = queue[fromIndex];
        const target = queue[toIndex];
        if (!moving || !target) return;
        const isInFlight = (id: string) => firingEntryIdsRef.current.has(id) || drainingEntryIdsRef.current.has(id);
        if (isInFlight(moving.id) || isInFlight(target.id)) return;
        reorderEntry(fromIndex, toIndex);
    }, [queue, reorderEntry]);
    const handleEditEntry = useCallback((id: string) => {
        if (firingEntryIdsRef.current.has(id) || drainingEntryIdsRef.current.has(id)) return;
        const entry = extractEntry(id);
        if (!entry) return;
        setQueueInteractionStarted(true);
        setEditingEntryId(null);
        setQueueEditDraftActive(true);
        updateInputValue(entry.text);
        setPendingAttachments([...entry.attachments]);
        clearSelectedFile?.();
        resetHistoryBrowsing();
        requestAnimationFrame(() => {
            resizeInput();
            if (!inputRef.current) return;
            inputRef.current.focus();
            const caret = entry.text.length;
            inputRef.current.setSelectionRange(caret, caret);
        });
    }, [clearSelectedFile, extractEntry, resetHistoryBrowsing, resizeInput, setPendingAttachments, updateInputValue]);
    const handleSaveEdit = useCallback((id: string, text: string, attachments: AttachmentInfo[]) => {
        updateEntry(id, text, attachments);
        setEditingEntryId(null);
    }, [updateEntry]);
    const handleCancel = useCallback(async () => {
        if (remoteAssistantActive()) {
            if (!remoteAssistantCanSend()) return;
            await remoteAssistantStop();
            return;
        }
        if (cancelPending) return;
        // If workflow is awaiting form input (no active agent loop), dismiss the
        // workflow form and cancel the workflow instead of calling cancelSession.
        if (workflowAwaitingForm) {
            const liveWorkflowFormRoute = agentView?.id?.startsWith("workflow:form:")
                ? {
                    viewID: agentView.id,
                    phaseID: agentViewHiddenFieldValue(agentView, "_workflow_phase") || workflowCurrentPhaseID,
                    workflowID: agentViewHiddenFieldValue(agentView, "_workflow_id") || workflowState.workflowID,
                    userID: agentViewHiddenFieldValue(agentView, "_workflow_user_id") || activeSessionKey,
                    eventScopeID: agentViewHiddenFieldValue(agentView, "_workflow_event_scope_id"),
                }
                : null;
            const cachedWorkflowFormRoute = lastWorkflowFormRouteRef.current;
            const canUseCachedWorkflowFormRoute = !!cachedWorkflowFormRoute
                && (!workflowState.workflowID || !cachedWorkflowFormRoute.workflowID || cachedWorkflowFormRoute.workflowID === workflowState.workflowID)
                && (!workflowCurrentPhaseID || !cachedWorkflowFormRoute.phaseID || cachedWorkflowFormRoute.phaseID === workflowCurrentPhaseID);
            const workflowFormRoute = liveWorkflowFormRoute || (canUseCachedWorkflowFormRoute ? cachedWorkflowFormRoute : null);
            const workflowFormViewID = workflowFormRoute
                ? workflowFormRoute.viewID
                : workflowCurrentPhaseID
                    ? `workflow:form:${workflowCurrentPhaseID}`
                    : "";
            if (workflowFormViewID) {
                void dismissAgentView(workflowFormViewID, {
                    __cancel_workflow: true,
                    _workflow_phase: workflowFormRoute ? workflowFormRoute.phaseID : workflowCurrentPhaseID,
                    _workflow_id: workflowFormRoute ? workflowFormRoute.workflowID : workflowState.workflowID,
                    _workflow_user_id: workflowFormRoute ? workflowFormRoute.userID : activeSessionKey,
                    _workflow_event_scope_id: workflowFormRoute ? workflowFormRoute.eventScopeID : "",
                });
                return;
            }
        }
        if (!cancelSession) return;
        const restoreSeq = ++cancelRestoreSeqRef.current;
        const previousInputValue = inputValue;
        setCancelPending(true);
        try {
            // If Computer Use is active, hard-stop it together with generation cancel
            // so desktop click/type loops do not continue after the user hits stop.
            try {
                const cu: any = await GetComputerUseStatus();
                if (cu && (cu.session_active || cu.paused || (cu.step_count ?? 0) > 0) && !cu.stopped) {
                    await ComputerUseStop();
                }
            } catch {
                /* ignore CU stop failures */
            }
            const { canceledText } = await cancelLiveWork();
            if (cancelRestoreSeqRef.current !== restoreSeq) return;
            if (draftInputValue === previousInputValue) {
                updateInputValue(canceledText);
            }
            resetHistoryBrowsing();
            requestAnimationFrame(() => {
                resizeInput();
                inputRef.current?.focus();
            });
        } finally {
            setCancelPending(false);
        }
    }, [activeSessionKey, agentView, cancelLiveWork, cancelPending, cancelSession, draftInputValue, dismissAgentView, inputValue, resetHistoryBrowsing, resizeInput, updateInputValue, workflowAwaitingForm, workflowCurrentPhaseID, workflowState.workflowID]);
    const panelSubmitAgentView = useCallback((viewId: string | undefined, data: Record<string, unknown>) => {
        if (typeof viewId === "string" && viewId.startsWith("workflow:form:")) {
            const submittedPhaseID = typeof data?._workflow_phase === "string" && data._workflow_phase.trim()
                ? data._workflow_phase.trim()
                : workflowCurrentPhaseID;
            const submittedPhase = workflowState.phases.find(phase => phase.id === submittedPhaseID);
            if (submittedPhaseID && submittedPhase?.expectsDocument !== false) {
                setWorkflowFormGeneratingPhaseID(submittedPhaseID);
            }
        }
        return submitAgentView?.(viewId, data);
    }, [submitAgentView, workflowCurrentPhaseID, workflowState.phases]);
    // Wrap executeAction so that on project tabs, a project round is
    // pre-registered before the send. executeAction's internal sendMessage
    // call goes through optionsForActiveSession (which adds project_path),
    // but it doesn't set up projectTabRoundsRef with the correct baseline.
    // Without pre-registration, the wasSending effect's fallback uses a
    // stale baseline (after messages are added), causing responses to not
    // appear in the project tab's message list.
    // Keep projectTabMessages in a ref so panelExecuteAction stays referentially
    // stable across 80ms project/coding streaming updates instead of invalidating
    // msgRenderCacheRef and resetting incremental Markdown render state every flush.
    const projectTabMessagesRef = useRef(projectTabMessages);
    projectTabMessagesRef.current = projectTabMessages;

    const panelExecuteAction = useCallback((command: string) => {
        // Workflow review "supplement_focus": focus input box after disabling buttons.
        // This must be handled at the Panel level (not in useAIAssistant hook)
        // because inputRef is a Panel-local ref not accessible from the hook.
        if (command === '__wf_review__ supplement_focus') {
            executeAction(command); // disables buttons in hook
            requestAnimationFrame(() => inputRef.current?.focus());
            return;
        }
        // Message-card actions ultimately invoke the same agent session as a
        // typed task. In a pure coding tab, keep them behind the lifecycle
        // gate so stale confirmation/recovery cards cannot send into a remote
        // workbench while its SSH connection is unavailable.
        if (isPureCodingEnvironment && !codingTaskReadyForIntents) return;
        const latestProjectTabMessages = projectTabMessagesRef.current;
        const routeOptions = isProjectTabActive && activeTab.projectPath
            ? {
                project_path: activeTab.projectPath,
                tabId: activeTab.id,
                recentMessages: buildProjectTabRecentMessages(projectTranscriptBase(latestProjectTabMessages, projectStreamHistoryRef.current?.tabId === activeTab.id ? projectStreamHistoryRef.current.messages : undefined, true)),
            }
            : isExpertTabActive && activeTab.expertId
                ? {
                    expert_id: activeTab.expertId,
                    tabId: activeTab.id,
                    ...(activeTab.projectPath ? { project_path: activeTab.projectPath } : {}),
                    recentMessages: buildProjectTabRecentMessages(projectTranscriptBase(latestProjectTabMessages, projectStreamHistoryRef.current?.tabId === activeTab.id ? projectStreamHistoryRef.current.messages : undefined, true)),
                }
                : undefined;
        // Preserve the single-argument callback contract for local actions;
        // some panel integrations intentionally expose only that legacy shape.
        const executeRoutedAction = (actionCommand: string) => routeOptions
            ? executeAction(actionCommand, routeOptions)
            : executeAction(actionCommand);
        if (!isProjectTabActive || !activeTab.projectPath) {
            return executeRoutedAction(command);
        }
        // Commands handled entirely in the frontend — they call Wails bindings
        // directly without sendMessage. Do NOT pre-register a project round
        // for these (it would create a stale round that's never consumed).
        if (command.startsWith('__resolve_critical_confirm__') || command.startsWith('__view_trace__')) {
            return executeRoutedAction(command);
        }
        // Pre-register the project round with correct baseline (current
        // messages.length BEFORE executeAction adds user+placeholder).
        const roundKey = activeTab.sessionKey || projectSessionKey(activeTab.projectPath);
        if (roundKey && !projectTabRoundsRef.current.has(roundKey)) {
            const roundSeq = projectTabRoundSeqRef.current + 1;
            projectTabRoundSeqRef.current = roundSeq;
            projectTabRoundsRef.current.set(roundKey, {
                tabId: activeTab.id,
                projectPath: activeTab.projectPath,
                sessionKey: roundKey,
                baseline: messagesLengthRef.current,
                seq: roundSeq,
            });
            setProjectTabRouteVersion(version => version + 1);
        }
        // Call the original executeAction which handles all special command
        // logic (__workflow_choice__, __confirm_execution__, etc.) and
        // internally calls sendMessage with proper options.
        return executeRoutedAction(command);
    }, [activeTab.expertId, activeTab.id, activeTab.projectPath, codingTaskReadyForIntents, executeAction, isExpertTabActive, isProjectTabActive, isPureCodingEnvironment]);

    const buddyConfirmPathRef = useRef('');
    const buddyConfirmUntilRef = useRef(0);
    const buddyProjectPathRef = useRef(activeTab.projectPath);
    buddyProjectPathRef.current = activeTab.projectPath;
    const panelExecuteActionRef = useRef(panelExecuteAction);
    panelExecuteActionRef.current = panelExecuteAction;
    // Stable trampoline for cached message nodes so switching tabs (which
    // updates panelExecuteAction's closure deps) never wipes
    // msgRenderCachePartitionsRef across all tasks.
    const stablePanelExecuteAction = useCallback((command: string) => panelExecuteActionRef.current(command), []);
    useEffect(() => {
        const norm = (value: string) => value.replace(/\\/g, '/');
        const onConfirm = (ev: Event) => {
            const path = (ev as CustomEvent<{ projectPath?: string }>).detail?.projectPath || '';
            const want = norm(path);
            const have = norm(String(buddyProjectPathRef.current || ''));
            if (want && want === have) {
                buddyConfirmPathRef.current = '';
                buddyConfirmUntilRef.current = 0;
                panelExecuteActionRef.current('__wf_review__ confirm');
                return;
            }
            // The project tab may still be switching. Drop the request if it
            // never arrives, so a later visit does not confirm on its own.
            buddyConfirmPathRef.current = path;
            buddyConfirmUntilRef.current = Date.now() + 1500;
        };
        window.addEventListener('buddy:confirm-review', onConfirm);
        return () => window.removeEventListener('buddy:confirm-review', onConfirm);
    }, []);
    useEffect(() => {
        const wantRaw = buddyConfirmPathRef.current;
        if (!wantRaw) return;
        if (Date.now() > buddyConfirmUntilRef.current) {
            buddyConfirmPathRef.current = '';
            return;
        }
        const want = wantRaw.replace(/\\/g, '/');
        const have = String(activeTab.projectPath || '').replace(/\\/g, '/');
        if (!have || want !== have) return;
        buddyConfirmPathRef.current = '';
        buddyConfirmUntilRef.current = 0;
        panelExecuteAction('__wf_review__ confirm');
    }, [activeTab.projectPath, panelExecuteAction]);

    const handleRecordingComplete = useCallback((result: RecordingCompleteResult, messageId: string) => {
        // Deactivate before sending completion so input unlocks and the card
        // does not re-arm if the list re-renders mid-upload.
        try {
            deactivateRecordingSession?.(messageId);
        } catch {
            /* ignore */
        }
        const payload = formatRecordingCompletionMessage(result);
        if (remoteAssistantActive()) return;
        // A recording card can complete while a remote coding workbench is
        // reconnecting. Route through the same lifecycle-aware dispatcher so
        // its completion never jumps ahead of that task's SSH recovery.
        void dispatchTaskIntent(payload, { uiAction: true, displayText: formatRecordingCompletionDisplay(result, lang) });
    }, [deactivateRecordingSession, dispatchTaskIntent, lang]);

    const lastAssistantIdx = useMemo(() => findLastIndex(transcriptMessages, m => m.role === 'assistant'), [transcriptMessages]);
    const lastAssistantMessage = transcriptMessages[lastAssistantIdx];
    const lastAssistantOwnsLiveActivity = assistantMessageOwnsLiveActivityAt(transcriptMessages, lastAssistantIdx, liveWorkStreaming, isPureCodingEnvironment && liveWorkActive);
    const lastAssistantTimeline = isPureCodingEnvironment && lastAssistantMessage?.role === "assistant" ? codingTimelineForDisplay(lastAssistantMessage) : undefined;
    const codingTimelineOwnsLiveThought = codingTimelineLiveThoughtIndex(lastAssistantTimeline, !!codingShownLiveLabel(lastAssistantOwnsLiveActivity, liveReasoningLabel, liveReasoningKind, lastAssistantMessage), liveReasoningKind) >= 0;
    const bubbleHostsLiveTitle = isPureCodingEnvironment && !(lastAssistantTimeline?.length) && !!lastAssistantMessage && codingBubbleHostsLiveTitle(lastAssistantMessage, assistantMessageHasVisibleBody(lastAssistantMessage), lastAssistantOwnsLiveActivity, liveReasoningKind);
    const standaloneLiveActivityLabel = resolveStandaloneLiveActivityLabel({
        liveLabel: liveReasoningLabel,
        liveKind: liveReasoningKind,
        coding: isPureCodingEnvironment,
        lastAssistantOwnsLive: lastAssistantOwnsLiveActivity,
        lastMessageRole: transcriptMessages[transcriptMessages.length - 1]?.role,
        timelineOwnsLiveThought: codingTimelineOwnsLiveThought,
        bubbleHostsLiveTitle,
    });
    const hideWorkingTrail = !!(standaloneLiveActivityLabel || codingTimelineOwnsLiveThought || bubbleHostsLiveTitle);

    // Per-message render cache partitioned by (coding mode, expertId, tab/remote id)
    // so switching between recent tasks keeps each task's rendered nodes warm
    // instead of evicting one another from a shared 200-entry pool.
    const msgRenderCachePartitionsRef = useRef<Map<string, Map<string, { contentKey: string; node: ReturnType<typeof renderMessage>; message?: ChatMessage; branchKey?: string }>>>(new Map());
    const coveredOtherNodesRef = useRef<React.ReactNode[] | null>(null);
    const coveredProgressNodesRef = useRef<React.ReactNode[] | null>(null);
    // Incremental Markdown render state for the streaming (last) assistant message.
    // This avoids re-parsing the entire message content on every 80ms token flush.
    // Only the "active tail" (last incomplete paragraph) is re-parsed each frame;
    // completed paragraphs are frozen as cached React nodes.
    const incrementalStateRef = useRef<{ messageId: string; state: IncrementalRenderState }>({
        messageId: '', state: createIncrementalRenderState(),
    });
    // Same treatment for the streaming reasoning trail (thinking panel): it
    // grows token-by-token and would otherwise get a full Markdown re-parse
    // on every 80ms flush, stalling the main thread (frozen spinner/scroll).
    const reasoningIncrementalStateRef = useRef<{ messageId: string; state: IncrementalRenderState }>({
        messageId: '', state: createIncrementalRenderState(),
    });
    // Global theme, lang, label, or callback change invalidates every partition.
    // Per-tab coding mode and expertId are isolated via partition key below.
    // NOTE: isBusy is NOT included here — last-assistant busy only affects
    // the Working... placeholder, handled via the per-message contentKey below.
    const prevRenderConfigRef = useRef<{ t: Theme; lang: string; savedFileLabel: string; execAction: typeof stablePanelExecuteAction } | null>(null);
    if (!prevRenderConfigRef.current || prevRenderConfigRef.current.t !== t || prevRenderConfigRef.current.lang !== lang || prevRenderConfigRef.current.savedFileLabel !== savedFileLabel || prevRenderConfigRef.current.execAction !== stablePanelExecuteAction) {
        prevRenderConfigRef.current = { t, lang, savedFileLabel, execAction: stablePanelExecuteAction };
        msgRenderCachePartitionsRef.current.clear();
        // Also invalidate incremental state on config change (theme colors affect rendered nodes)
        incrementalStateRef.current = { messageId: '', state: createIncrementalRenderState() };
        reasoningIncrementalStateRef.current = { messageId: '', state: createIncrementalRenderState() };
    }
    const renderCachePartitionKey = `${isPureCodingEnvironment ? "1" : "0"}\0${activeTab.expertId || ""}\0${remoteChat ? `remote:${remoteChat.grantId}:${remoteChat.projectPath}` : activeTab.id}`;
    // The floating checklist overlay owns the 目标清单 card while mounted;
    // keep the mount condition in one place so the transcript card and the
    // float never paint at the same time.
    const goalChecklistFloatActive = !showWelcomeView && !wizardScreen && !projectSearch.open && ready && !!goalChecklistOverlayText && !goalTerminalSessions.has(normalizeAssistantSessionKey(activeSessionKey));
    const renderedOtherMessages = useMemo(() => {
        const partitions = msgRenderCachePartitionsRef.current;
        let cache = partitions.get(renderCachePartitionKey);
        if (cache) {
            // Refresh LRU order so frequently used partitions stay warm.
            partitions.delete(renderCachePartitionKey);
            partitions.set(renderCachePartitionKey, cache);
        } else {
            cache = new Map();
            partitions.set(renderCachePartitionKey, cache);
            while (partitions.size > 12) {
                const oldestPartition = partitions.keys().next().value;
                if (oldestPartition === undefined) break;
                partitions.delete(oldestPartition);
            }
        }
        // Cap cache size to prevent unbounded growth across long sessions.
        // Evict only the oldest entries incrementally (Map preserves insertion
        // order) instead of clearing the entire cache and forcing a full
        // transcript re-parse spike on a streaming flush.
        while (cache.size > 200) {
            const oldestKey = cache.keys().next().value;
            if (oldestKey === undefined) break;
            cache.delete(oldestKey);
        }
        // The cover is already on screen. Rebuilding the coding timeline on each
        // token walks the tall transcript and freezes the new-task page.
        const coveredOther = coveredOtherNodesRef.current;
        if (taskConfigWiring.wizardOverlay && coveredOther && coveredOther.length > 0) return coveredOther;
        // Rows above the render window stay out of the tree entirely: no
        // Markdown parse, no bubbles. `idx` keeps the absolute transcript
        // index so last-message and branch lookups still line up.
        const windowedTranscript = renderWindowStart > 0 ? transcriptMessages.slice(renderWindowStart) : transcriptMessages;
        // The goal row names the request the person typed for that round.
        // Computed lazily only when a pure-coding row actually renders a
        // timeline, skipping two full-transcript walks on every non-coding
        // flush or cache-hit pass.
        let roundGoalTexts: Map<string, string> | undefined;
        let roundThoughtGoalBlocked: Set<string> | undefined;
        const coveredNodes = windowedTranscript.map((msg: ChatMessage, offset: number) => {
            const idx = renderWindowStart + offset;
            // The floating GoalChecklistOverlay owns the 目标清单 card while
            // it is mounted. Once it retires (goal finished/cleared or the
            // view is covered), the normal path renders it inline —
            // renderMessage turns both the system row and legacy host user
            // rows into the same checklist card — so the goal's final state
            // stays in the scroll feed instead of vanishing with the float.
            // isVisibleHostGoalChecklist is the same predicate the collapse
            // uses to own these rows.
            if (goalChecklistFloatActive && isVisibleHostGoalChecklist(msg)) {
                return null;
            }
            const isLast = idx === lastAssistantIdx;
            const branchPoint = msg.role === 'user' ? branchPointByDisplayIndex.get(idx) : undefined;
            const branchKey = branchPoint ? `${Number(branchPoint.index ?? idx)}:${Number(branchPoint.branches || 0)}` : "";
            // Settled rows keep their object across token flushes. The live assistant follows the round.
            const settled = cache.get(msg.id);
            if (!isLast && settled?.message === msg && (settled.branchKey ?? "") === branchKey) {
                cache.delete(msg.id);
                cache.set(msg.id, settled);
                return settled.node;
            }
            const messageOwnsLive = isLast && lastAssistantOwnsLiveActivity;
            // Appends use an O(1) length/tail fingerprint. Replacement paths
            // increment the message's external revision, covering corrections
            // that keep both the length and sampled tail unchanged. Settled
            // rows below retain the full-text key.
            const liveStreamingTail = messageOwnsLive && liveWorkStreaming && msg.role === 'assistant';
            const shownLiveLabel = isPureCodingEnvironment ? codingShownLiveLabel(messageOwnsLive, liveReasoningLabel, liveReasoningKind, msg) : (messageOwnsLive ? liveReasoningLabel : undefined);
            const codingTimeline = isPureCodingEnvironment && msg.role === "assistant" ? codingTimelineForDisplay(msg) : undefined;
            const fieldKey = msg.fields?.length
                ? msg.fields.map((field) => `${field.label}:${String(field.value || "").length}`).join(",")
                : "";
            if (codingTimeline?.length) {
                if (!roundGoalTexts) {
                    roundGoalTexts = codingRoundGoalTexts(transcriptMessages);
                    roundThoughtGoalBlocked = codingRoundThoughtGoalBlocked(transcriptMessages);
                }
                const lastThinkingIndex = codingTimelineLiveThoughtIndex(codingTimeline, !!shownLiveLabel, liveReasoningKind);
                const replyCacheId = `${msg.id}\0reply`;
                // The live tail key fingerprints the content instead of copying it.
                // Cards are part of the bubble: a final round can keep the
                // streamed text and only add actions or a question card, and a
                // key without them reuses the pre-card node.
                const replyKey = `${liveStreamingTail ? liveTextFingerprint(msg.content, streamTextRevision(msg.id)) : (msg.content ?? "")}|${fieldKey}|${shownLiveLabel ?? ""}|${messageOwnsLive ? 1 : 0}|${isLast && activeSessionHasWork ? 1 : 0}|${replyCardFingerprint(msg)}`;
                const replyCached = cache.get(replyCacheId);
                const reply = replyCached?.contentKey === replyKey ? replyCached.node : renderMessage(
                    suppressWorkflowReviewActions(msg),
                    stablePanelExecuteAction,
                    t,
                    isLast,
                    savedFileLabel,
                    lang,
                    isLast && activeSessionHasWork,
                    messageOwnsLive && liveWorkStreaming && msg.content
                        ? bindStreamingMarkdown(incrementalStateRef.current, msg.id, t)
                        : undefined,
                    handleRecordingComplete,
                    true,
                    undefined,
                    undefined,
                    undefined,
                    isLast && activeSessionHasWork,
                    isLatexExpertId(activeTab.expertId),
                );
                if (!replyCached || replyCached.contentKey !== replyKey) cache.set(replyCacheId, { contentKey: replyKey, node: reply });
                const timelineNode = (
                    <Fragment key={msg.id}>
                        <GoalStageCommand text={msg.goalStageCommand} />
                        <CodingAgentProcessTimeline
                            items={codingTimeline}
                            theme={t}
                            lang={lang}
                            lastThinkingIndex={lastThinkingIndex}
                            liveLabel={shownLiveLabel}
                            liveObject={liveReasoningObject}
                            live={goalStageProcessLive(messageOwnsLive, liveWorkStreaming, activeSessionHasWork, msg.goalStageSettled)}
                            goalText={roundGoalTexts.get(msg.id)}
                            thoughtGoalAllowed={!roundThoughtGoalBlocked!.has(msg.id)}
                            liveStatusPrefix={[shownLiveLabel, liveReasoningObject].filter(Boolean).join(" ") || undefined}
                            liveStatusPrefixKind={liveHeader?.kind ?? null}
                            liveStatusShownElsewhere={!remoteChat && !!standaloneLiveActivityLabel}
                        />
                        {reply}
                    </Fragment>
                );
                if (!isLast) cache.set(msg.id, { contentKey: "", node: timelineNode, message: msg });
                return timelineNode;
            }
            // Content key captures message-specific fields that affect render.
            // isBusy is included only for the last assistant (Working... placeholder).
            // Include the actual text, not just its length. Tool retries and stream
            // corrections can replace content in place without changing the length.
            // That full-text guard stays for every settled row; the live streaming
            // tail fingerprints its text instead (see liveStreamingTail above),
            // so its key drops the full copies here.
            const liveObjectForMessage = shownLiveLabel ? liveReasoningObject : undefined;
            // Live reasoning uses the same O(1) append fingerprint and explicit
            // replacement revision as the visible answer and result text.
            const reasoningFingerprint = liveStreamingTail
                ? liveTextFingerprint(msg.reasoning, streamTextRevision(msg.id))
                : (msg.reasoning ?? '');
            const contentKey = `${liveStreamingTail ? liveTextFingerprint(msg.content, streamTextRevision(msg.id)) : (msg.content ?? '__undefined__')}|${msg.kind ?? ''}|${reasoningFingerprint}|${fieldKey}|${msg.toolCalls?.map((call) => call.id).join(',') ?? ''}|${liveStreamingTail ? liveTextFingerprint(msg.resultText, streamTextRevision(msg.id)) : (msg.resultText ?? '')}|${msg.resultStatus ?? ''}|${msg.cancelSource ?? ''}|${replyCardFingerprint(msg)}|${isLast ? 1 : 0}|${isLast && isBusy ? 1 : 0}|${isLast && activeSessionHasWork ? 1 : 0}|${messageOwnsLive && liveWorkStreaming ? 1 : 0}|${shownLiveLabel ?? ''}|${liveObjectForMessage ?? ''}|${msg.localFilePath ?? ''}|${msg.localFilePaths?.join('\n') ?? ''}|${msg.attachments?.length ?? 0}|${msg.thumbnailBase64 ? 1 : 0}|${msg.imageKey ? 1 : 0}|${msg.recordingSession ? `${msg.recordingSession.active ? 1 : 0}:${msg.recordingSession.title}` : ''}|${isPureCodingEnvironment ? 1 : 0}|${isLatexExpertId(activeTab.expertId) ? 1 : 0}|${msg.goalStageCommand ?? ''}`;
            const cached = cache.get(msg.id);
            if (cached && cached.contentKey === contentKey && (cached.branchKey ?? "") === branchKey) {
                cache.delete(msg.id);
                cache.set(msg.id, cached);
                return cached.node;
            }
            // For the last assistant message while its content is streaming, use incremental
            // Markdown rendering to avoid O(content.length) full re-parse every 80ms.
            // The incremental renderer freezes completed paragraphs and only re-parses
            // the active tail (~20 lines), keeping per-frame cost < 1ms regardless of
            // total message length.
            let node: ReturnType<typeof renderMessage>;
            // Reasoning counts too: round 1 streams a long thinking trail before
            // the answer body reaches 2KB, and that trail needs the same
            // freeze-the-stable-part treatment to keep flushes cheap.
            const longStreamingContent = !!(msg.content && streamingMarkdownUsesIncremental(msg.content.length));
            const longStreamingReasoning = !!(msg.reasoning && streamingMarkdownUsesIncremental(msg.reasoning.length));
            if (messageOwnsLive && liveWorkStreaming && msg.role === 'assistant' && (longStreamingContent || longStreamingReasoning)) {
                node = renderMessage(
                    suppressWorkflowReviewActions(msg), stablePanelExecuteAction, t, isLast, savedFileLabel, lang, true,
                    bindStreamingMarkdown(incrementalStateRef.current, msg.id, t),
                    handleRecordingComplete, isPureCodingEnvironment,
                    bindStreamingMarkdown(reasoningIncrementalStateRef.current, msg.id, t, reasoningTrailMarkdownOptions),
                    shownLiveLabel, liveObjectForMessage, true, isLatexExpertId(activeTab.expertId),
                );
            } else {
                // Reset incremental state when streaming ends
                // so the final render is a clean full parse (100% correct).
                if (isLast && msg.role === 'assistant' && !liveWorkStreaming) {
                    if (incrementalStateRef.current.messageId === msg.id) {
                        incrementalStateRef.current = { messageId: '', state: createIncrementalRenderState() };
                    }
                    if (reasoningIncrementalStateRef.current.messageId === msg.id) {
                        reasoningIncrementalStateRef.current = { messageId: '', state: createIncrementalRenderState() };
                    }
                }
                node = renderMessage(suppressWorkflowReviewActions(msg), stablePanelExecuteAction, t, isLast, savedFileLabel, lang, messageOwnsLive && liveWorkStreaming, undefined, handleRecordingComplete, isPureCodingEnvironment, undefined, shownLiveLabel, liveObjectForMessage, isLast && activeSessionHasWork, isLatexExpertId(activeTab.expertId));
            }
            node = withGoalStageCommand(msg.id, msg.goalStageCommand, node);
            // A compacted turn's bubble is the terminal answer only. The
            // archive holds the full body; the button fetches it on demand.
            if (msg.compactedToolTurn && !isLast) {
                node = (
                    <div key={`${msg.id}-compacted`} data-compacted-turn="">
                        {node}
                        <button
                            type="button"
                            data-testid="compacted-turn-detail"
                            onClick={() => openArchivedDetail(msg.id)}
                            style={{
                                marginTop: "4px",
                                background: "none",
                                border: "none",
                                padding: 0,
                                color: t.textMuted,
                                cursor: "pointer",
                                fontSize: "12px",
                            }}
                        >
                            {localizeText(lang, "Process detail released · View archive", "过程明细已释放，查看归档详情", "過程明細已釋放，查看歸檔詳情")}
                        </button>
                    </div>
                );
            }
            if (branchPoint) {
                const branchIdx = Number(branchPoint.index ?? idx);
                const branchCount = Number(branchPoint.branches || 0);
                const branchTitle = branchCount > 1
                    ? localizeText(lang, `Branch from here (#${branchIdx}, ${branchCount} paths)`, `从此处分支 (#${branchIdx}，${branchCount} 条路径)`)
                    : localizeText(lang, `Branch from here (#${branchIdx})`, `从此处分支 (#${branchIdx})`);
                const wrappedNode = (
                    <div key={`branch-wrap-${msg.id}`} className="branch-hover-container aap-branch-wrap">
                        {node}
                        <button
                            type="button"
                            className="branch-btn"
                            aria-label={branchTitle}
                            title={branchTitle}
                            onClick={() => {
                                window.dispatchEvent(new CustomEvent('ai-send-branch-command', { detail: { command: `/branch ${branchIdx}` } }));
                            }}
                            style={{
                                position: 'absolute', top: 2, right: 4,
                                background: 'transparent', border: 'none',
                                cursor: 'pointer', fontSize: 11, opacity: 0,
                                transition: 'opacity 0.15s',
                                color: t.textMuted, padding: '2px 6px', borderRadius: 4,
                            }}
                        ><IconBranch size={12} color="currentColor" /></button>
                    </div>
                );
                cache.set(msg.id, { contentKey, node: wrappedNode, message: isLast ? undefined : msg, branchKey });
                return wrappedNode;
            }
            cache.set(msg.id, { contentKey, node, message: isLast ? undefined : msg, branchKey });
            return node;
        });
        if (coveredNodes.length > 0) coveredOtherNodesRef.current = coveredNodes;
        return coveredNodes;
    }, [transcriptMessages, renderWindowStart, stablePanelExecuteAction, t, lastAssistantIdx, lastAssistantOwnsLiveActivity, savedFileLabel, lang, isBusy, activeSessionHasWork, liveWorkStreaming, liveReasoningKind, liveReasoningLabel, liveReasoningObject, standaloneLiveActivityLabel, remoteChat, branchPointByDisplayIndex, goalChecklistFloatActive, handleRecordingComplete, isPureCodingEnvironment, activeTab.expertId, renderCachePartitionKey, taskConfigWiring.wizardOverlay, openArchivedDetail]);
    // Only rows already on the live assistant's timeline leave the feed.
    // A previous answer's timeline must not hide the next continuation.
    // retainAssistantProgressText only reads (m.role, m.toolCalls) from
    // otherMessages — streaming text/reasoning flushes every 80ms do not change
    // toolCalls, so stabilize the slice reference to avoid re-rendering every
    // progress row on every token flush.
    const otherToolCallMessagesRef = useRef<Array<{ role?: string; toolCalls?: ChatMessage["toolCalls"] }>>([]);
    const otherToolCallMessages = useMemo(() => {
        const next: Array<{ role?: string; toolCalls?: ChatMessage["toolCalls"] }> = [];
        for (let i = 0; i < otherMessages.length; i++) {
            const m = otherMessages[i];
            if (m.toolCalls && m.toolCalls.length > 0) {
                next.push(m);
            }
        }
        const prev = otherToolCallMessagesRef.current;
        if (
            prev.length === next.length &&
            prev.every((p, idx) => p.role === next[idx].role && p.toolCalls === next[idx].toolCalls)
        ) {
            return prev;
        }
        otherToolCallMessagesRef.current = next;
        return next;
    }, [otherMessages]);
    const renderedProgressMessages = useMemo(() => {
        const coveredProgress = taskConfigWiring.wizardOverlay ? coveredProgressNodesRef.current : null;
        if (coveredProgress && coveredProgress.length > 0) return coveredProgress;
        if (compactProgressMessages.length === 0) return EMPTY_PROGRESS_NODES;
        const liveTimeline = isPureCodingEnvironment ? lastAssistantTimeline : undefined;
        const ownedProgress = codingTimelineOwnedProgressTexts(liveTimeline);
        // 工具 · cards older than the newest Read/Edit/$ are already painted.
        // A later card is the next command, including after a concluded timeline.
        const latestToolAt = isPureCodingEnvironment ? latestCodingToolTrailAt(liveTimeline, compactProgressMessages) : 0;
        const visibleProgress = compactProgressMessages.filter((message) =>
            retainAssistantProgressText(message.content || "", ownedProgress, latestToolAt, message.timestamp || 0, otherToolCallMessages));
        if (visibleProgress.length === 0) return EMPTY_PROGRESS_NODES;
        const progressNodes = visibleProgress.map((message) => (
            <Fragment key={message.id}>
                {renderMessage(suppressWorkflowReviewActions(message), stablePanelExecuteAction, t, false, savedFileLabel, lang, false, undefined, undefined, isPureCodingEnvironment)}
            </Fragment>
        ));
        if (progressNodes.length > 0) coveredProgressNodesRef.current = progressNodes;
        return progressNodes;
    }, [compactProgressMessages, lastAssistantTimeline, stablePanelExecuteAction, t, savedFileLabel, lang, isPureCodingEnvironment, otherToolCallMessages, taskConfigWiring.wizardOverlay]);
    // maximizedInlineStyle uses inset:0 (not 100vw/100vh) so UI scale transform cannot clip chrome.
    const containerStyle: React.CSSProperties = !inline
        ? overlayStyle
        : maximized
            ? { ...maximizedInlineStyle, background: t.bg }
            : {
                display: "flex",
                flex: "1 1 0%",
                flexDirection: "column",
                minWidth: 0,
                minHeight: 0,
                boxSizing: "border-box",
                overflow: "hidden",
                background: t.bg,
                textAlign: "left",
                width: "100%",
                height: "100%",
                position: "relative",
            };
    const scopeApprovalIsHighRisk = scopeApprovalPending?.kind === REMOTE_HIGH_RISK_APPROVAL_KIND || scopeApprovalPending?.kind === LOCAL_HIGH_RISK_APPROVAL_KIND;
    const scopeApprovalIsRemoteHighRisk = scopeApprovalPending?.kind === REMOTE_HIGH_RISK_APPROVAL_KIND;
    const scopeApprovalIsRemoteScope = scopeApprovalPending?.kind === REMOTE_DIRECTORY_WRITE_APPROVAL_KIND || scopeApprovalPending?.kind === REMOTE_PATH_ACCESS_APPROVAL_KIND;
    const scopeApprovalIsRemoteMaintenance = (scopeApprovalIsRemoteHighRisk || scopeApprovalIsRemoteScope) && scopeApprovalPending?.maintenance === true;
    const skillRecordingHere = !!activeTab?.id && skillRecordingTabId === activeTab.id;
    const skillRecordingElsewhere = !!skillRecordingTabId && !skillRecordingHere;
    const skillRecordingAwaitingDecision = !!skillRecordingCard && (skillRecordingCard.type === "skill_recording_preparing" || skillRecordingCard.type === "skill_recording_done");
    const wizardComposerUnlocked = taskConfigWiring.wizardOverlay;
    const creatingTask = taskConfigWiring.taskConfig.sending;
    blockComposerFilesRef.current = creatingTask;
    const handleWelcomePlusMenuAction = useCallback((actionId: PlusMenuActionId) => { if (wizardComposerUnlocked && actionId === "newConversation") return; handlePlusMenuAction(actionId); }, [handlePlusMenuAction, wizardComposerUnlocked]);
    // The wizard composer sends the LOCAL draft; panel `canSend` may key off
    // the covered remote session's draft, so enable by the welcome-page rule.
    const wizardComposerCanSend = ready && !recordingActive && (draftTextGate.hasText || pendingAttachments.length > 0 || selectedFilePaths.length > 0);
    const newTaskWelcomeComposer: WelcomeComposerProps = {
        browseFile, canSend: creatingTask ? false : (wizardComposerUnlocked ? wizardComposerCanSend : canSend), cancelPending: wizardComposerUnlocked ? false : cancelPending, cancelSession: creatingTask ? undefined : cancelSession, clearSelectedFile, composeAction,
        exitHistoryBrowsing, finishVoicePointer, handleCancel, handleClearInput, handleDragOver, handleDrop, handlePaste,
        handleSend: taskConfigWiring.handleSendWithTaskConfig, handleVoiceClick, handleVoicePointerDown, handleVoicePointerLeave,
        hardLockInput: creatingTask, inputLocked: creatingTask || (wizardComposerUnlocked ? false : inputLocked), inputRef, inputValue, ownDraft: true, draftEpoch: draft.epoch, isBusy: creatingTask || (wizardComposerUnlocked ? false : inputVisualBusy),
        isSelectionCollapsedAtBoundary, onComposeActionChange: handleComposeActionChange, onFireSlashCommand: handleFireSlashCommand, onInsertTemplate: handleInsertTemplate,
        onPlusMenuAction: handleWelcomePlusMenuAction,
        onPermissionModeChange: handlePermissionModeChange, pendingAttachments, permissionMode, taskCommandAllowed: taskCommandHint,
        showWorkspacePermissionOption: isPureCodingEnvironment, ready, recallHistory, rememberHistoryEdit, removeSelectedFile, resizeInput,
        selectedFilePaths, setPendingAttachments, showBusySpinner: wizardComposerUnlocked ? false : showBusySpinner, submittedPrompts, submittedPromptAttachments,
        onHistoryTextAccepted: acceptHistoryText, updateInputValue, voiceInput,
        ...(separateGuide ? {
            browseFile: guideDraft.browseGuideFile,
            canSend: creatingTask ? false : ready && (!!guideDraft.guideInputValue.trim() || guideDraft.guideAttachments.length > 0 || guideDraft.guidePaths.length > 0),
            clearSelectedFile: guideDraft.clearGuideFiles,
            handleDragOver: guideDraft.handleGuideDragOver,
            handleDrop: guideDraft.handleGuideDrop,
            handlePaste: guideDraft.handleGuidePaste,
            inputRef: guideDraft.guideInputRef,
            inputValue: guideDraft.guideInputValue,
            ownDraft: false,
            pendingAttachments: guideDraft.guideAttachments,
            removeSelectedFile: guideDraft.removeGuideFile,
            selectedFilePaths: guideDraft.guidePaths,
            setPendingAttachments: guideDraft.setGuideAttachments,
            updateInputValue: guideDraft.updateGuideDraft,
        } : {}),
    };
    const tabCanPreviewChatImage = canShowAssistantCodingPreviewForTab(activeTab);
    const previewChatImage = useCallback((src: string, alt: string): boolean => {
        if (!tabCanPreviewChatImage) return false;
        const remote = safeRemoteImageURL(src);
        if (!remote) return false;
        const identity = chatImagePreviewIdentity(remote, alt);
        setPreviewPaneEverOpened(true);
        setTaskResultPreviewOpen(true);
        adoptPreviewFile({
            filePath: identity.filePath,
            fileName: identity.fileName,
            content: "",
            original: "",
            opType: "modify",
            language: "image",
            updatedAt: Date.now(),
            remoteImageURL: identity.remoteImageURL,
        });
        const next = Math.max(treeFocusNonceRef.current, fileFocusNonceRef.current) + 1;
        fileFocusNonceRef.current = next;
        setFileFocusNonce(next);
        return true;
    }, [adoptPreviewFile, tabCanPreviewChatImage]);
    const newTaskWelcome = newTaskHome ? (
        <NewTaskWizardWelcomePane
            active={panelActive}
            composer={newTaskWelcomeComposer}
            cover={wizardScreen}
            hidden={projectSearch.open}
            lang={lang}
            onPromptSelect={handleWelcomePromptSelect}
            onPromptSend={taskConfigWiring.handleWelcomePromptSendWithTaskConfig}
            pinnedNews={pinnedNews}
            taskConfig={taskConfigWiring.taskConfig}
            theme={t}
            themeMode={themeMode}
        />
    ) : null;
    const panelBodyRef = useRef<HTMLDivElement | null>(null);
    const panelCanAcceptFileDrop = panelActive && !projectSearch.open && !creatingTask && !knowledgeDialogOpen && !saveTaskDialogOpen && !scopeApprovalPending
        && (separateGuide || (ready && !cancelPending && !recordingActive && !cloudShareReadOnly && !isACPMirrorTabActive && (!remoteChat || wizardScreen)));
    useNativeFileDropTarget(panelBodyRef, separateGuide ? guideDraft.handleGuideNativeDrop : handleNativeDrop, { enabled: panelCanAcceptFileDrop, targetId: "ai-panel-body" });
    const conversationChrome = useMemo(() => ({ inline: !!inline, maximized: !!maximized, onHideWindow, onToggleMaximize, onActivateTab: activateSwitchingTab, onCloseTab: closeTabWithProjectCleanup }), [inline, maximized, onHideWindow, onToggleMaximize, activateSwitchingTab, closeTabWithProjectCleanup]);
    const statsSessionKey = normalizeAssistantSessionKey(remoteChat?.sessionKey || activeSessionKey);
    const liveContextUsage = contextUsageBySession[statsSessionKey];
    const contextUsedTokens = liveContextUsage?.used ?? (isPureCodingEnvironment ? codingContextUsedTokens : 0);
    const contextMaxTokens = liveContextUsage?.max ?? (isPureCodingEnvironment ? codingContextMaxTokens : 0);
    const contextUsageEstimated = liveContextUsage?.estimated ?? false;
    // Same session key the meter reads: the figures of the just-completed
    // turn for this tab, absent until a turn completes in this app run.
    const activeLastTurnUsage = lastTurnUsageBySession[normalizeAssistantSessionKey(activeSessionKey)];
    // The speed tracker maps an unkeyed local event to desktop-user, mirroring
    // the session owner the backend stamps onto the stream.
    const activeTokenSpeed = tokenSpeedBySession[statsSessionKey || "desktop-user"];
    return (
        <MarkdownImagePreviewProvider onPreviewImage={previewChatImage}>
        <div data-testid="ai-panel-root" data-ai-view={newTaskHome ? "welcome" : "execution"} data-ai-maximized={maximized ? "true" : undefined} style={containerStyle}>
            <style>{`.branch-hover-container:hover .branch-btn { opacity: 0.7 !important; } .branch-hover-container .branch-btn:hover { opacity: 1 !important; background: ${t.fieldBg} !important; }`}</style>
            {inline && newTaskHome && <AssistantDragHandle />}
            <div
                data-testid="ai-execution-secondary-titlebar"
                aria-hidden={!newTaskHome ? true : undefined}
                style={!newTaskHome ? executionSecondaryChromeStyle : undefined}
            >
                <AssistantTitleBar active={panelActive} clearHistory={clearActiveHistory} clearHistoryDisabled={inputLocked} hideNotifications={!newTaskHome} bellHidden inline={!!inline} lang={lang} maximized={!!maximized} onClose={onClose} onDismissAppUpdate={onDismissAppUpdate} onHideWindow={onHideWindow} onOpenAppReleaseNotes={onOpenAppReleaseNotes} onOpenAppUpdate={onOpenAppUpdate} onOpenKnowledge={() => setKnowledgeDialogOpen(true)} onOpenTutorial={onOpenTutorial} onReturnToCoveredConversation={wizardScreen ? taskConfigWiring.dismissWizardOverlay : undefined} onOptimizeExpert={isExpertTabActive && activeTab.expertId && !newTaskHome ? handleOptimizeExpert : undefined} onSaveCurrentTask={isLocalTabActive && !newTaskHome ? openSaveTaskDialog : undefined} onToggleMaximize={onToggleMaximize} onTogglePreviewPanel={handleTogglePreviewPanel} optimizeExpertBusy={expertOptimizeBusy} previewPanelOpen={showWorkflowPreview || showCodePreview || showCodingConflictPanel} previewAvailable={isPureCodingEnvironment || isCloudWorkspaceEnvironment || latexPaperTab || hasTaskResult} refreshNews={refreshNews} showMaximizeToggle={showMaximizeToggle} sidebarToggles={sidebarToggles} theme={t} themeMode={themeMode} title={title} trialReflectEnabled={trialReflectEnabled} updateAvailable={appUpdateAvailable} workflowActive={workflowState.active} />
            </div>
            {/* Column shell: chat|preview row on top, full-bleed bottom chrome under both (quick-settings / status strip spans into the code-preview column). */}
            <div className="aap-panel-main" data-testid="ai-panel-main">
            <div className="aap-panel-row" data-testid="ai-panel-content-row">
            <div ref={panelBodyRef} className="aap-panel-body" data-testid="ai-panel-body" data-file-drop-target={panelCanAcceptFileDrop ? "ai-panel-body" : undefined} onDragOver={separateGuide ? guideDraft.handleGuideDragOver : handleDragOver} onDrop={separateGuide ? guideDraft.handleGuideDrop : handleDrop}>
            <KnowledgeDialog open={panelActive && knowledgeDialogOpen} onClose={() => setKnowledgeDialogOpen(false)} lang={lang} theme={t} />
            {panelActive && scopeApprovalPending && (
                <ScopeApprovalDialog
                    // One instance per request: the dialog latches its own
                    // "already answered" guard, so reusing it for the next
                    // queued approval would leave its buttons inert.
                    key={scopeApprovalPending.id}
                    lang={lang}
                    approval={scopeApprovalPending}
                    isHighRisk={scopeApprovalIsHighRisk}
                    isRemoteHighRisk={scopeApprovalIsRemoteHighRisk}
                    isRemoteMaintenance={scopeApprovalIsRemoteMaintenance}
                    countdown={scopeApprovalCountdown}
                    onResolve={handleScopeApprovalResolve}
                />
            )}
            {panelActive && saveTaskDialogOpen && (
                <SaveTaskDialog
                    lang={lang}
                    theme={t}
                    taskName={saveTaskName}
                    onTaskNameChange={setSaveTaskName}
                    saving={savingTask}
                    onClose={() => setSaveTaskDialogOpen(false)}
                    onSubmit={submitSaveTask}
                />
            )}
            <div
                data-testid="ai-execution-secondary-tabs"
                aria-label={!showWelcomeView ? localizeText(lang, "Conversation tabs", "对话标签", "對話標籤") : undefined}
                hidden={showWelcomeView || projectSearch.open}
                style={executionSecondaryChromeStyle}
            >
            <AITabBar tabs={tabState.tabs} activeTabId={tabState.activeTabId} theme={t} onActivate={activateSwitchingTab} onClose={closeTabWithProjectCleanup} onInviteToTab={(tab) => {
                if (tab.type === "ve") {
                    const tabSt = getTabState(tab.id);
                    const sessionId = tabSt?.sessionId || tab.discussionId;
                    const currentParticipants = tab.participants || (tab.veId ? [tab.veId] : []);
                    const title = String(tab.title || "").trim();
                    const veId = String(tab.veId || "").trim();
                    const titleLooksRaw = looksLikeRawParticipantId(title);
                    const participantNames = veId && title && title !== veId && !titleLooksRaw ? { [veId]: title } : undefined;
                    upgradeVETabToGroup(tab.id, currentParticipants, sessionId, participantNames);
                }
                setParticipantInviteTargetTabId(tab.id);
                activateSwitchingTab(tab.id);
            }} onAddLocalMaclawToTab={addLocalMaclawToTab} onRenameGroupTab={openRenameGroupDialog} onRenameLocalTab={renameLocalTab} onRenameProjectTab={(tab, title) => {
                if (!tab.projectPath) return;
                const projectPath = tab.projectPath;
                const requestId = (projectTabRenameRequestRef.current.get(projectPath) || 0) + 1;
                projectTabRenameRequestRef.current.set(projectPath, requestId);
                void RenameTask(projectPath, title).then((displayTitle) => {
                    if (projectTabRenameRequestRef.current.get(projectPath) !== requestId) return;
                    const syncedTitle = String(displayTitle || "").trim();
                    if (syncedTitle) renameProjectTabs(projectPath, syncedTitle);
                }).catch(() => { /* the current tab title stays unchanged on failure */ });
            }} lang={lang} recordingTabId={skillRecordingTabId} />
            </div>
            {tabLimitError && <div data-testid="ai-tab-limit-error" style={{ padding: "6px 12px", fontSize: 12, color: t.errorText, background: t.errorBg, borderBottom: `1px solid ${t.errorBorder}`, textAlign: "center" }}>{tabLimitError}</div>}
            {showChatColumn && (
            <div className="aap-chat-column" data-testid="ai-chat-column" data-search-open={projectSearch.open ? "true" : undefined}>
                {!remoteChat && isPureCodingEnvironment && (
                    <CodingWorkbenchControlPanel
                        lang={lang}
                        theme={t}
                        chrome={codingBannerChrome}
                        remote={isRemoteCodingDevEnvironment}
                        intent={isRemoteMaintenanceEnvironment ? "remote_maintenance" : undefined}
                        remoteHost={activeTab?.remoteHost}
                        preparing={activeProjectPreparing}
                        prepareMode={activeProjectPrepareMode || undefined}
                        stepStatuses={codingChecklistSteps}
                        executionLive={taskExecutionLive}
                        pendingApproval={codingPlanGateOpen}
                        conflictCount={codingConflictCount}
                        lockExpanded={remoteCodingNeedsReconnect}
                        expanded={codingControlExpanded}
                        onExpandedChange={setCodingControlExpanded}
                        envDescription={codingEnvDescription}
                        // Task header above is 72px; rest the chip just below it, inside the client area.
                        defaultTop={80}
                    >
                        {/* Defer heavy control tree until expanded — parent would otherwise rebuild it every chat render. */}
                        {!codingControlExpanded ? null : remoteCodingNeedsReconnect ? (
                            <RemoteReconnectForm
                                lang={lang}
                                theme={t}
                                reconnect={remoteReconnect}
                                onFieldChange={setRemoteReconnect}
                                onBlurIdentity={hydrateRemoteReconnectIdentity}
                                onSubmit={() => { void handleRemoteCodingReconnect({}); }}
                            />
                        ) : (
                            <>
                                {isRemoteCodingDevEnvironment && remoteReconnect.success ? (
                                    <RemoteReconnectSuccessToast
                                        lang={lang}
                                        theme={t}
                                        message={remoteReconnect.success}
                                        onDismiss={() => setRemoteReconnect(prev => ({ ...prev, success: "" }))}
                                    />
                                ) : null}
                                <CodingControlSection title={localizeText(lang, "Status & controls", "状态与控制", "狀態與控制")} chrome={codingBannerChrome}>
                                <div className="aap-plan" data-testid="coding-session-plan">
                                <div className="aap-plan-head">
                                    <span style={{ fontSize: 11, fontWeight: 600, color: codingBannerChrome.muted }}>
                                        {localizeText(lang, "Session plan", "会话目标", "工作階段目標")}
                                    </span>
                                    {!codingSessionPlanEditing && (
                                        <>
                                            <button
                                                type="button"
                                                data-testid="coding-session-plan-edit"
                                                className="cwcp-link"
                                                onClick={() => {
                                                    setCodingSessionPlanDraft(codingSessionPlan);
                                                    setCodingSessionPlanEditing(true);
                                                }}
                                            >
                                                {codingSessionPlan
                                                    ? localizeText(lang, "Edit", "编辑", "編輯")
                                                    : localizeText(lang, "Set goal", "设置目标", "設定目標")}
                                            </button>
                                            <button
                                                type="button"
                                                data-testid="coding-session-plan-extract"
                                                className="cwcp-link"
                                                onClick={handleExtractCodingSessionPlan}
                                                title={localizeText(lang, "Fill from the earliest user message in this chat", "用本对话最早的用户消息填充目标", "用本對話最早的使用者訊息填入目標")}
                                            >
                                                {localizeText(lang, "From chat", "从对话提取", "從對話擷取")}
                                            </button>
                                        </>
                                    )}
                                </div>
                                {codingSessionPlanEditing ? (
                                    <div className="aap-plan-col">
                                        <textarea
                                            data-testid="coding-session-plan-input"
                                            value={codingSessionPlanDraft}
                                            onChange={(e) => setCodingSessionPlanDraft(e.target.value)}
                                            rows={2}
                                            placeholder={localizeText(lang, "Overall coding goal for this multi-turn session…", "本多轮编程会话的总体目标…", "本多輪程式工作階段的總體目標…")}
                                            style={{ width: "100%", resize: "vertical", minHeight: 44, padding: "6px 8px", borderRadius: "var(--radius-md, 8px)", border: `1px solid ${t.fieldBorder}`, background: t.fieldBg, color: t.text, fontSize: 12, lineHeight: 1.4, boxSizing: "border-box" }}
                                        />
                                        <div className="aap-plan-actions">
                                            <button type="button" data-testid="coding-session-plan-cancel" className="aap-seg-btn" onClick={() => { setCodingSessionPlanEditing(false); setCodingSessionPlanDraft(codingSessionPlan); }}>
                                                {localizeText(lang, "Cancel", "取消", "取消")}
                                            </button>
                                            <button type="button" data-testid="coding-session-plan-extract-edit" className="aap-seg-btn" onClick={handleExtractCodingSessionPlan}>
                                                {localizeText(lang, "From chat", "从对话提取", "從對話擷取")}
                                            </button>
                                            <button type="button" data-testid="coding-session-plan-save" className="aap-seg-btn aap-seg-btn--primary" disabled={codingSessionPlanSaving} onClick={() => { void handleSaveCodingSessionPlan(); }}>
                                                {localizeText(lang, "Save", "保存", "儲存")}
                                            </button>
                                        </div>
                                    </div>
                                ) : (
                                    <>
                                        <div
                                            data-testid="coding-session-plan-text"
                                            className={"aap-plan-goal" + (codingSessionPlan ? " is-clamped" : "")}
                                            title={codingSessionPlan || undefined}
                                            style={{ color: codingBannerChrome.muted }}
                                        >
                                            {codingSessionPlan
                                                ? (codingSessionPlan.length > 240 ? `${codingSessionPlan.slice(0, 240)}…` : codingSessionPlan)
                                                : localizeText(lang, "No session plan yet — set one to keep multi-turn focus.", "尚未设置会话目标 — 设置后多轮续写会始终对齐目标。", "尚未設定工作階段目標 — 設定後多輪續寫會始終對齊目標。")}
                                        </div>
                                        <div data-testid="coding-plan-mode" className="aap-settings">
                                            <div className="aap-setting-row">
                                                <span className="aap-setting-label">
                                                    {localizeText(lang, "Task handling", "任务处理", "任務處理")}
                                                </span>
                                                <div
                                                    className="aap-seg-group"
                                                    role="group"
                                                    aria-label={localizeText(lang, "Task handling", "任务处理", "任務處理")}
                                                >
                                                    {(["auto", "approve", "off"] as const).map((mode) => (
                                                        <button
                                                            key={mode}
                                                            type="button"
                                                            data-testid={`coding-plan-mode-${mode}`}
                                                            className={`aap-seg-btn${codingPlanMode === mode ? " is-active" : ""}`}
                                                            aria-pressed={codingPlanMode === mode}
                                                            onClick={() => { void handleCodingPlanModeChange(mode); }}
                                                        >
                                                            {mode === "auto"
                                                                ? localizeText(lang, "Adaptive", "自动决策", "自動決策")
                                                                : mode === "approve"
                                                                    ? localizeText(lang, "Plan first", "先给计划", "先給計畫")
                                                                    : localizeText(lang, "Fast execute", "快速执行", "快速執行")}
                                                        </button>
                                                    ))}
                                                </div>
                                                {codingPlanDialogue && (
                                                    <span data-testid="coding-plan-dialogue" className="aap-setting-note">
                                                        {localizeText(lang, "Planning", "规划中", "規劃中")}
                                                    </span>
                                                )}
                                            </div>
                                            <div className="aap-setting-row">
                                                <span className="aap-setting-label">
                                                    {localizeText(lang, "Worktree", "Worktree", "Worktree")}
                                                </span>
                                                <div
                                                    className="aap-seg-group"
                                                    role="group"
                                                    aria-label={localizeText(lang, "Worktree", "Worktree", "Worktree")}
                                                >
                                                    {(["auto", "always", "off"] as const).map((mode) => (
                                                        <button
                                                            key={`wt-${mode}`}
                                                            type="button"
                                                            data-testid={`coding-worktree-mode-${mode}`}
                                                            className={`aap-seg-btn${codingWorktreeMode === mode ? " is-active" : ""}`}
                                                            aria-pressed={codingWorktreeMode === mode}
                                                            onClick={() => { void handleCodingWorktreeModeChange(mode); }}
                                                            title={mode === "auto"
                                                                ? localizeText(lang, "Isolate write steps only when parallel", "仅在并行写改时隔离", "僅在並行寫改時隔離")
                                                                : mode === "always"
                                                                    ? localizeText(lang, "Every write step in a git worktree", "每个写步骤使用 worktree", "每個寫步驟使用 worktree")
                                                                    : localizeText(lang, "Never use worktrees", "不使用 worktree", "不使用 worktree")}
                                                        >
                                                            {mode === "auto"
                                                                ? localizeText(lang, "Auto", "自动", "自動")
                                                                : mode === "always"
                                                                    ? localizeText(lang, "Always", "总是", "總是")
                                                                    : localizeText(lang, "Off", "关闭", "關閉")}
                                                        </button>
                                                    ))}
                                                </div>
                                            </div>
                                            {codingPlanGateOpen && (
                                                <CodingPlanGateRow
                                                    lang={lang}
                                                    chrome={codingBannerChrome}
                                                    countdownSecs={codingGateCountdownSecs}
                                                    ready={codingTaskReadyForIntents}
                                                    wizardScreen={wizardScreen}
                                                    pendingPlanEditing={codingPendingPlanEditing}
                                                    canViewPlan={!!codingExecutionPlan.trim()}
                                                    onToggleEdit={() => {
                                                        setCodingPendingPlanDraft(codingExecutionPlan || codingPendingPlanDraft);
                                                        setCodingPendingPlanEditing((v) => !v);
                                                    }}
                                                    onViewPlan={planDoc.openPlanDocument}
                                                    onApprove={() => { void handleCodingPlanGate("approve"); }}
                                                    onSkip={() => { void handleCodingPlanGate("skip"); }}
                                                    onReject={() => { void handleCodingPlanGate("reject"); }}
                                                />
                                            )}
                                        </div>
                                        {codingChecklistSteps.length > 0 && (
                                            // Width/background/padding are owned by the popover
                                            // shell rules; the card only accumulates step rows.
                                            <div data-testid="coding-step-statuses" className="mc-execution-timeline" style={{ marginTop: 8, border: `1px solid ${codingBannerChrome.border}`, fontSize: 11, color: codingBannerChrome.muted }}>
                                                <div className="mc-execution-head">
                                                    <span className="mc-execution-head-title">
                                                        <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
                                                            <path d="M2.6 3.6h10.8M2.6 8h10.8M2.6 12.4h6.8" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                                                        </svg>
                                                        {localizeText(lang, "Steps", "执行步骤", "執行步驟")}
                                                    </span>
                                                    <span className="mc-execution-head-progress">
                                                        <span data-testid="coding-step-progress" className="mc-execution-head-count">
                                                            {`${codingStepsProgress.done}/${codingStepsProgress.total}`}
                                                        </span>
                                                        <span className="mc-execution-track" aria-hidden="true">
                                                            <span
                                                                className="mc-execution-fill"
                                                                style={{
                                                                    width: `${codingStepsProgress.pct}%`,
                                                                    background: codingStepsProgress.done === codingStepsProgress.total
                                                                        ? "var(--mc-done, #64748b)"
                                                                        : codingBannerChrome.accent,
                                                                }}
                                                            />
                                                        </span>
                                                    </span>
                                                </div>
                                                {codingChecklistSteps.map((st) => {
                                                    const shown = codingStepDisplayStatus(st);
                                                    const statusLabel = codingStepPresentedLabel(lang, shown, taskExecutionLive, taskExecutionStatus.label);
                                                    const timelineActive = codingStepIsActive(st.status) && taskExecutionLive;
                                                    // data-status=running is what the shell paints as a live row.
                                                    // Keep the raw status on data-step-status and drop that paint
                                                    // once the task itself has stopped.
                                                    const shownStatus = codingStepIsActive(st.status) && !taskExecutionLive ? "held" : st.status;
                                                    return (
                                                        // display/gap/align/margin/color on the row are
                                                        // forced by the .mc-execution-step shell rules; the
                                                        // live emphasis (fontWeight) stays inline.
                                                        <div key={st.index} data-testid={`coding-step-${st.index}`} data-status={shownStatus} data-step-status={st.status} className="mc-execution-step" aria-current={timelineActive ? "step" : undefined} style={{ fontWeight: timelineActive ? 600 : 400 }}>
                                                            <span className="aap-step-icon" aria-hidden="true">
                                                                <CodingStepMark status={shown} live={taskExecutionLive} />
                                                            </span>
                                                            <span className="aap-step-index" aria-hidden="true">{`T${st.index}`}</span>
                                                            <span className="aap-step-summary" title={[st.title, st.summary].filter(Boolean).join("\n") || undefined}>
                                                                <span className="mc-execution-step-title">{st.title || statusLabel}</span>
                                                                {st.summary ? <small className="mc-execution-step-summary">{st.summary}</small> : null}
                                                            </span>
                                                            <span className="aap-step-status" aria-label={statusLabel}>{statusLabel}</span>
                                                        </div>
                                                    );
                                                })}
                                            </div>
                                        )}
                                        <CodingReviewCards lang={lang} cards={codingReviewCards} summary={codingReviewSummary} muted={codingBannerChrome.muted} />
                                        {(codingSessionCost || codingRouteInfo || codingConflictCount > 0 || codingCheckpointLabel || codingBackgroundVerify) ? (
                                            <div data-testid="coding-session-cost" style={{ marginTop: 4, fontSize: 11, color: codingBannerChrome.muted, display: "flex", flexWrap: "wrap", gap: 8, alignItems: "center" }}>
                                                {codingSessionCost ? (
                                                    <span>{localizeText(lang, "Session usage", "会话用量", "工作階段用量")}: {codingSessionCost}</span>
                                                ) : null}
                                                {codingRouteInfo ? (
                                                    <span data-testid="coding-route-info">{localizeText(lang, "Route", "路由", "路由")}: {codingRouteInfo}</span>
                                                ) : null}
                                                {codingCheckpointLabel ? (
                                                    <span
                                                        data-testid="coding-checkpoint-label"
                                                        title={codingCheckpointFiles.length > 0
                                                            ? codingCheckpointFiles.slice(0, 12).join("\n") + (codingCheckpointFiles.length > 12 ? `\n…(+${codingCheckpointFiles.length - 12})` : "")
                                                            : undefined}
                                                    >
                                                        {localizeText(lang, "Checkpoint", "检查点", "檢查點")}: {codingCheckpointLabel}
                                                        {codingCheckpointFiles.length > 0 ? ` · ${codingCheckpointFiles.length} files` : ""}
                                                        {codingCheckpointSnapshots > 0 ? ` · ${codingCheckpointSnapshots} snaps` : ""}
                                                    </span>
                                                ) : null}
                                                {codingBackgroundVerify ? (
                                                    <span className="aap-bg-verify" data-testid="coding-bg-verify" title={codingBackgroundVerify}>
                                                        {localizeText(lang, "BG verify", "后台验证", "背景驗證")}: {codingBackgroundVerify.length > 48 ? `${codingBackgroundVerify.slice(0, 48)}…` : codingBackgroundVerify}
                                                    </span>
                                                ) : null}
                                                {codingConflictCount > 0 ? (
                                                    <button
                                                        type="button"
                                                        data-testid="coding-conflicts"
                                                        onClick={() => {
                                                            // Open dedicated right-hand conflict side panel (three-way lives there).
                                                            setCodingConflictOpen(true);
                                                            if (codingConflicts[0]?.id) {
                                                                void openCodingConflict(codingConflicts[0].id);
                                                            }
                                                        }}
                                                        className="aap-conflicts-btn"
                                                        title={localizeText(lang, "Open conflict side panel", "打开冲突侧栏", "開啟衝突側欄")}
                                                    >
                                                        {codingConflictOpen
                                                            ? localizeText(lang, `Conflicts: ${codingConflictCount} (side panel)`, `冲突: ${codingConflictCount}（侧栏）`, `衝突: ${codingConflictCount}（側欄）`)
                                                            : localizeText(lang, `Conflicts: ${codingConflictCount} →`, `冲突: ${codingConflictCount} →`, `衝突: ${codingConflictCount} →`)}
                                                    </button>
                                                ) : null}
                                            </div>
                                        ) : null}
                                        <div data-testid="coding-checkpoint-bg" className="aap-chip-row">
                                            <button
                                                type="button"
                                                data-testid="coding-checkpoint-save"
                                                className="aap-seg-btn"
                                                disabled={codingCheckpointBusy}
                                                onClick={() => { void handleSaveCodingCheckpoint(); }}
                                            >
                                                {localizeText(lang, "Save checkpoint", "保存检查点", "儲存檢查點")}
                                            </button>
                                            <button
                                                type="button"
                                                data-testid="coding-checkpoint-restore"
                                                className="aap-seg-btn"
                                                disabled={codingCheckpointBusy || !codingCheckpointLabel}
                                                onClick={() => { void handleRestoreCodingCheckpoint(false); }}
                                                title={codingCheckpointLabel
                                                    ? localizeText(lang, `Restore plan: ${codingCheckpointLabel}`, `恢复计划: ${codingCheckpointLabel}`, `還原計畫: ${codingCheckpointLabel}`)
                                                    : localizeText(lang, "No checkpoint yet", "尚无检查点", "尚無檢查點")}
                                            >
                                                {localizeText(lang, "Restore plan", "恢复计划", "還原計畫")}
                                            </button>
                                            <button
                                                type="button"
                                                data-testid="coding-checkpoint-restore-files"
                                                className="aap-seg-btn"
                                                disabled={codingCheckpointBusy || !codingCheckpointLabel || codingCheckpointSnapshots <= 0}
                                                onClick={() => { void handleRestoreCodingCheckpoint(true); }}
                                                title={codingCheckpointSnapshots > 0
                                                    ? localizeText(lang, `Restore plan + ${codingCheckpointSnapshots} file snapshots`, `恢复计划 + ${codingCheckpointSnapshots} 个文件快照`, `還原計畫 + ${codingCheckpointSnapshots} 個檔案快照`)
                                                    : localizeText(lang, "No file snapshots in checkpoint", "检查点无文件内容快照", "檢查點無檔案內容快照")}
                                            >
                                                {localizeText(lang, "Restore files", "恢复文件", "還原檔案")}
                                            </button>
                                            {codingCheckpointHistory.length > 1 ? (
                                                <select
                                                    data-testid="coding-checkpoint-history"
                                                    className="cwcp-select"
                                                    disabled={codingCheckpointBusy}
                                                    defaultValue=""
                                                    onChange={(e) => {
                                                        const raw = e.target.value;
                                                        e.target.value = "";
                                                        if (!raw) return;
                                                        // Values: "plan:<label>" | "files:<label>"
                                                        const colon = raw.indexOf(":");
                                                        const mode = colon > 0 ? raw.slice(0, colon) : "plan";
                                                        const lab = colon > 0 ? raw.slice(colon + 1) : raw;
                                                        if (!lab) return;
                                                        void handleRestoreCodingCheckpoint(mode === "files", lab);
                                                    }}
                                                    title={localizeText(lang, "Restore plan or files from a checkpoint", "从检查点恢复计划或文件", "從檢查點還原計畫或檔案")}
                                                >
                                                    <option value="">
                                                        {localizeText(lang, `History (${codingCheckpointHistory.length})`, `历史 (${codingCheckpointHistory.length})`, `歷史 (${codingCheckpointHistory.length})`)}
                                                    </option>
                                                    <optgroup label={localizeText(lang, "Restore plan", "恢复计划", "還原計畫")}>
                                                        {codingCheckpointHistory.map((e) => (
                                                            <option key={`plan-${e.label}`} value={`plan:${e.label}`} title={e.summary || e.label}>
                                                                {e.current ? "★ " : ""}{e.label}
                                                            </option>
                                                        ))}
                                                    </optgroup>
                                                    <optgroup label={localizeText(lang, "Restore plan + files", "恢复计划+文件", "還原計畫+檔案")}>
                                                        {codingCheckpointHistory.map((e) => (
                                                            <option
                                                                key={`files-${e.label}`}
                                                                value={`files:${e.label}`}
                                                                title={e.summary || e.label}
                                                                disabled={!e.snapshot_count}
                                                            >
                                                                {e.current ? "★ " : ""}{e.label}{e.snapshot_count ? ` · ${e.snapshot_count}s` : " · no snaps"}
                                                            </option>
                                                        ))}
                                                    </optgroup>
                                                </select>
                                            ) : null}
                                            <button
                                                type="button"
                                                data-testid="coding-bg-verify-run"
                                                className="aap-seg-btn"
                                                disabled={codingBgVerifyBusy}
                                                onClick={() => { void handleRunCodingBgVerify(); }}
                                            >
                                                {codingBgVerifyBusy
                                                    ? localizeText(lang, "Verifying…", "验证中…", "驗證中…")
                                                    : localizeText(lang, "BG verify", "后台验证", "背景驗證")}
                                            </button>
                                            <button
                                                type="button"
                                                data-testid="coding-checkpoint-prune"
                                                className="aap-seg-btn"
                                                disabled={codingCheckpointBusy}
                                                onClick={() => { void handlePruneCheckpoints(); }}
                                                title={localizeText(lang, "Prune old checkpoint sidecar files", "清理非当前检查点侧车文件", "清理非目前檢查點側車檔案")}
                                            >
                                                {localizeText(lang, "Prune snaps", "清理快照", "清理快照")}
                                            </button>
                                            {codingSidecarStats && (Number(codingSidecarStats.max_bytes) > 0) ? (
                                                <span
                                                    data-testid="coding-sidecar-stats"
                                                    title={localizeText(lang, "Checkpoint sidecar disk usage", "检查点侧车磁盘用量", "檢查點側車磁碟用量")}
                                                    style={{
                                                        fontSize: 11,
                                                        color: (Number(codingSidecarStats.usage_ratio) >= 0.85) ? "var(--theme-danger)" : codingBannerChrome.muted,
                                                        fontWeight: (Number(codingSidecarStats.usage_ratio) >= 0.85) ? 600 : 400,
                                                    }}
                                                >
                                                    {`sidecar ${(Number(codingSidecarStats.total_bytes) / (1024 * 1024)).toFixed(1)}/${(Number(codingSidecarStats.max_bytes) / (1024 * 1024)).toFixed(0)}MB`}
                                                    {Number(codingSidecarStats.dir_count) > 0 ? ` · ${codingSidecarStats.dir_count}` : ""}
                                                </span>
                                            ) : null}
                                            {codingHooksInfo?.active ? (
                                                <span
                                                    data-testid="coding-hooks-info"
                                                    title={[
                                                        localizeText(lang, "Project hooks from .maclaw/hooks.json", "项目钩子来自 .maclaw/hooks.json", "專案鉤子來自 .maclaw/hooks.json"),
                                                        codingHooksInfo.phases.join(", "),
                                                        codingHooksInfo.failOnError ? "fail_on_error" : "",
                                                    ].filter(Boolean).join(" · ")}
                                                    style={{
                                                        fontSize: 11,
                                                        color: codingHooksInfo.failOnError ? "var(--theme-danger)" : codingBannerChrome.accentStrong,
                                                        fontWeight: codingHooksInfo.failOnError ? 600 : 400,
                                                    }}
                                                >
                                                    {`hooks ${codingHooksInfo.count}`}
                                                    {codingHooksInfo.phases.length > 0
                                                        ? ` · ${codingHooksInfo.phases.slice(0, 4).join(",")}${codingHooksInfo.phases.length > 4 ? "…" : ""}`
                                                        : ""}
                                                    {codingHooksInfo.failOnError ? " · fail" : ""}
                                                </span>
                                            ) : null}
                                        </div>
                                        <div data-testid="coding-route-pref" className="aap-chip-row">
                                            <span style={{ fontWeight: 600, color: codingBannerChrome.muted }}>
                                                {localizeText(lang, "Model", "选模", "選模")}
                                            </span>
                                            {(["auto", "primary", "reasoning", "vision"] as const).map((pref) => {
                                                const cap = codingRouteCaps.find((c) => c.pref === pref);
                                                const routeModel = codingRouteChipModel(pref, cap, taskModelCoding ? taskModelCoding.model : taskModelCurrent);
                                                const isFallback = !!cap?.source && (cap.source === "fallback" || cap.source === "primary") && (pref === "reasoning" || pref === "vision") && !!cap?.note;
                                                const title = [
                                                    routeModel ? `model: ${routeModel}` : "",
                                                    cap?.source ? `source: ${cap.source}` : "",
                                                    cap?.note || "",
                                                    (pref === "reasoning" || pref === "vision")
                                                        ? localizeText(lang, "Configure in Settings → LLM Cache → Model routes", "在 设置 → LLM 缓存 → 模型路由 配置", "在 設定 → LLM 快取 → 模型路由 配置")
                                                        : "",
                                                ].filter(Boolean).join(" · ") || pref;
                                                return (
                                                <button
                                                    key={pref}
                                                    type="button"
                                                    data-testid={`coding-route-pref-${pref}`}
                                                    className={`aap-seg-btn${codingRoutePref === pref ? " is-active" : ""}`}
                                                    aria-pressed={codingRoutePref === pref}
                                                    title={title}
                                                    onClick={() => { void handleCodingRoutePrefChange(pref); }}
                                                    style={isFallback && codingRoutePref !== pref ? { opacity: 0.72 } : undefined}
                                                >
                                                    {pref}{routeModel && pref !== "auto" ? ` · ${routeModel.length > 18 ? `${routeModel.slice(0, 16)}…` : routeModel}` : ""}
                                                </button>
                                                );
                                            })}
                                        </div>
                                        {/* Full conflict log + three-way live in the side panel; keep a mini strip only when side is closed. */}
                                        {!showCodingConflictPanel ? (
                                            <CodingConflictLogStrip
                                                conflictLog={codingConflictLog}
                                                activeProjectPath={activeTab?.type === "project" ? (activeTab.projectPath || "") : ""}
                                                lang={lang}
                                                t={t}
                                                onExport={() => { void handleExportConflictLog(); }}
                                                onCleared={() => setCodingConflictLog([])}
                                            />
                                        ) : null}
                                        {codingExecutionPlan || (codingPendingApproval && codingPendingPlanEditing) ? (
                                            <CodingExecutionPlanCard executionPlan={codingExecutionPlan} pendingApproval={codingPlanGateOpen} pendingPlanEditing={codingPendingPlanEditing} pendingPlanSaving={codingPendingPlanSaving} pendingPlanDraft={codingPendingPlanDraft} setPendingPlanDraft={setCodingPendingPlanDraft} onSavePlanEdit={() => { void handleSavePendingPlanEdit(); }} lang={lang} t={t} />
                                        ) : null}
                                    </>
                                )}
                            </div>
                                </CodingControlSection>
                            </>
                        )}
                    </CodingWorkbenchControlPanel>
                )}
                <AssistantWorkflowMaximizeSuggestion inline={!!inline} lang={lang} maximized={!!maximized} onDismiss={dismissMaximizeSuggestion} onToggleMaximize={onToggleMaximize} suggestMaximize={workflowState.suggestMaximize} theme={t} themeMode={themeMode} />
                <ProjectSearchPanel search={projectSearch} lang={lang} theme={t} inline={!!inline} active={panelActive} onProjectSwitch={handleProjectSearchSwitch} onCreateProjectTab={createProjectTabFromSearch} onCloseProjectTab={closeProjectTabByPath} onForkCurrentChat={handleForkCurrentChat} onTaskPrefsChanged={onTaskPrefsChanged} />
                {workflowStartingLabel && !hasConversation && !showThinkingState && !showProcessingState && (
                    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: '12px', background: t.bg, color: t.textMuted }}>
                        <div className="aap-wf-icon"><IconRocket size={28} color="currentColor" /></div>
                        <div className="aap-wf-title">
                            {`${localizeText(lang, 'Starting workflow:', '正在启动工作流：')}${normalizeLang(lang) === 'zh-Hans' || normalizeLang(lang) === 'zh-Hant' ? '' : ' '}${workflowStartingLabel}`}
                        </div>
                        <div className="aap-wf-sub">
                            {localizeText(lang, 'Please wait...', '请稍候...')}
                        </div>
                    </div>
                )}
                {showWelcomeView ? newTaskWelcome : (<div hidden={wizardScreen || undefined} style={{ display: wizardScreen ? "none" : "contents" }}>
                <div
                    className="mc-task-execution-header"
                    data-testid="task-execution-header"
                    {...windowDragHandleProps(!!inline, { minHeight: 72 })}
                    onDoubleClick={(event) => handleTaskExecutionHeaderDoubleClick(event, inline ? onToggleMaximize : undefined)}
                >
                    {/* Restore-only: the collapse pair lives in the task pane's
                        search row; this header shows it just while the pane is
                        collapsed (then it carries the rail toggle too, whose
                        search-row home is gone with the pane). */}
                    {sidebarToggles?.paneCollapsed && (
                        <div {...windowNoDragRegionProps({ flexShrink: 0, display: 'flex', alignItems: 'center' })}>
                            <SidebarToggleCluster {...sidebarToggles} lang={lang} />
                        </div>
                    )}
                    <TaskExecutionHeading activeTab={activeTab} lang={lang} status={remoteChat ? (remoteChat.cloud ? cloudAgentSessionStatus(remoteChat, lang) : { tone: remoteChat.canSend ? "running" : "pending", label: remoteChat.canSend ? remoteChat.machineName : localizeText(lang, remoteChat.offline ? "Offline" : "Read-only", remoteChat.offline ? "离线" : "只读", remoteChat.offline ? "離線" : "唯讀") }) : (warmupChrome ? { tone: "pending", label: startupWarmup ? "" : initLabel } : taskExecutionStatus)} taskCreatedLabel={remoteChat ? "" : taskCreatedLabel} workingDirPath={remoteChat ? "" : activeTabWorkingDirPath} remoteWorkspace={remoteChat ? null : remoteWorkspace} remoteWorkspaceLabel={remoteChat ? (remoteChat.serverLabel || remoteChat.machineName) : remoteWorkspaceLabel} gitRepo={headerGit?.repo || ""} gitService={headerGit?.service || ""} gitOrigin={headerGit?.origin || ""} gitRef={headerGitRef} gitDir={headerGitDir} onManageRepository={openRepositoryManager} cloudTaskKind={remoteChat?.cloud ? (remoteChat.cloudKind || "") : ""} title={title} />
                    <div className="mc-task-execution-actions" data-testid="task-execution-actions" {...windowNoDragRegionProps()}>
                        <div className="mc-task-notification-slot" data-notification-tree="true" data-testid="task-notification-slot" {...windowNoDragRegionProps()}>
                            {/* The visible bell lives on the sidebar status row; this
                                host stays mounted (hidden bell) so the panel, urgent
                                toasts and the open-system-notifications listener keep
                                working from there. */}
                            <AssistantTitleBarNotifications active={panelActive && !wizardScreen && !bubaoCoverOpen} inline={false} bellHidden lang={lang} theme={t} />
                        </div>
                        <AgentVoiceToggle lang={lang} enabled={agentVoiceReadback} playing={ttsPlaying && agentVoiceReadback} onToggle={handleAgentVoiceToggle} />
                        {repoWiki.available ? <RepoWikiButton lang={lang} generating={repoWiki.status.generating || repoWiki.loading} onClick={repoWiki.open} /> : null}
                        {remoteChat ? <>
                        {/* 布宝归家：云端会话也是从布宝那边跳过来的，顶栏同样留一条回去的路。 */}
                        <AssistantBubaoReturn lang={lang} activeCloudInstancePath={remoteChat.cloud ? remoteChat.projectPath : ""} />
                        {cloudAgentCover ? <CloudAgentFilesButton lang={lang} onOpen={() => { setPreviewPaneEverOpened(true); cloudAgentPreview.openFiles(); window.dispatchEvent(new CustomEvent(FOCUS_CLOUD_WORKSPACE_TREE_EVENT)); }} /> : null}
                        <button className="task-pause-btn task-icon-btn" data-action="cancel" type="button" onClick={() => { void handleCancel(); }} disabled={!remoteChat.canSend || !!remoteChat.activity?.stopping} aria-busy={!!remoteChat.activity?.stopping} aria-label={localizeText(lang, remoteChat.activity?.stopping ? "Stopping…" : "Pause task", remoteChat.activity?.stopping ? "正在停止…" : "暂停任务", remoteChat.activity?.stopping ? "正在停止…" : "暫停任務")} title={localizeText(lang, remoteChat.activity?.stopping ? "Stopping…" : "Pause task", remoteChat.activity?.stopping ? "正在停止…" : "暂停任务", remoteChat.activity?.stopping ? "正在停止…" : "暫停任務")}>{remoteChat.activity?.stopping ? <IconHourglass size={16} /> : <IconPause size={16} />}</button>
                        {/* Leaving the covered view lives in the switcher (tab activation retires it). */}
                        <TaskTabSwitcher tabs={tabState.tabs} activeTabId={tabState.activeTabId} lang={lang} onActivate={activateSwitchingTab} onClose={closeTabWithProjectCleanup} tasks={taskListProp} onOpenTask={onOpenTaskProp} />
                        <BugReportButton lang={lang} />
                        </> : startupWarmup ? null : <>
                        {/* 布宝归家：这个任务是从布宝工作台转过来的，给一条回去的路。 */}
                        <AssistantBubaoReturn lang={lang} activeProjectPath={activeTab?.type === "project" ? activeTab.projectPath : ""} />
                        {skillRecordingHere ? <button className="task-skill-pause-btn" data-testid="skill-recording-pause-btn" type="button" onClick={handleToggleSkillRecording} disabled={skillRecordingBusy} aria-busy={skillRecordingBusy} aria-label={localizeText(lang, "Pause skill recording", "暂停 Skill 录制", "暫停 Skill 錄製")} title={localizeText(lang, `Pause skill recording (${skillRecordingCount} steps)`, `暂停 Skill 录制（已记录 ${skillRecordingCount} 步）`, `暫停 Skill 錄製（已記錄 ${skillRecordingCount} 步）`)}><span className="aiti-recording-dot" aria-hidden="true" /><IconPause size={14} /></button> : null}
                        <TaskTabSwitcher tabs={tabState.tabs} activeTabId={tabState.activeTabId} lang={lang} onActivate={activateSwitchingTab} onClose={closeTabWithProjectCleanup} tasks={taskListProp} onOpenTask={onOpenTaskProp} />
                        <BugReportButton lang={lang} />
                        <button className="task-export-btn task-icon-btn" data-testid="task-export-btn" type="button" onClick={() => { void exportCurrentChatPDF(); }} disabled={chatExportBusy} aria-busy={chatExportBusy} aria-label={localizeText(lang, "Export as PDF", "导出为 PDF", "匯出為 PDF")} title={localizeText(lang, "Export this conversation as a PDF", "将本次对话导出为 PDF", "將本次對話匯出為 PDF")}><IconDownload size={16} /></button>
                        <TaskMoreActions lang={lang} onSave={openSaveTaskDialog} onClear={clearActiveHistory} onCopyTitle={() => { const titleText = String(assistantTaskTitle(activeTab, lang, taskListProp) || deriveTaskNameFromMessages()).trim(); if (titleText && typeof navigator !== "undefined" && navigator.clipboard?.writeText) return navigator.clipboard.writeText(titleText); }} onPreview={codingPreviewAllowed ? handleOpenPreviewPanel : undefined} onRecordSkill={skillRecordingHere ? undefined : handleToggleSkillRecording} recordSkillDisabled={skillRecordingElsewhere} recordSkillPending={!skillRecordingHere && (skillRecordingBusy || skillRecordingAwaitingDecision)} />
                        </>}
                        {inline && (onHideWindow || onToggleMaximize) ? (
                            <div className="mc-task-execution-window-controls" data-testid="task-window-controls" role="group" aria-label={localizeText(lang, "Window controls", "窗口控制", "窗口控制")}>
                                {onToggleMaximize ? <TaskMaximizeWindowButton lang={lang} maximized={!!maximized} onToggleMaximize={onToggleMaximize} /> : null}
                                {onHideWindow ? <TaskHideWindowButton lang={lang} onHideWindow={onHideWindow} /> : null}
                            </div>
                        ) : null}
                    </div>
                </div>
                <div style={{ position: "relative", flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
                <div ref={outputContainerRef} data-testid="ai-output-container" className="ai-chat-scrollbar mc-task-execution" style={{ flex: 1, minHeight: 0, maxHeight: "none", padding: isPureCodingEnvironment && !remoteChat ? "40px 10px 8px" : "8px 10px", fontSize: `${chatFontSize}px`, lineHeight: 1.5, overflowY: "auto", overflowX: "hidden", scrollbarGutter: "stable", textAlign: "left", color: t.text, background: t.bg, ...assistantMessageFontStyle(isPureCodingEnvironment && !remoteChat ? "coding" : "conversation", isPureCodingEnvironment && !remoteChat ? codingFontFamily : chatFontFamily), whiteSpace: "normal", overflowWrap: "break-word", wordBreak: "normal" }} onScroll={handleScroll} onWheel={handleUserScrollIntent} onTouchMove={handleUserScrollIntent} onPointerDown={handleUserScrollIntent}>
                    {remoteChat ? null : conversationArchive.banner}
                    {remoteChat ? null : conversationArchive.dialog}
                    <AssistantArchivedDetailDialog state={remoteChat ? null : archivedDetail} lang={lang} theme={t} onClose={closeArchivedDetail} />
                    {isExpertTabActive && displayMessages.length === 0 && conversationArchive.earlierCount === 0 ? (
                        <ExpertTabEmptyBanner activeTab={activeTab} lang={lang} theme={t} />
                    ) : null}
                    {remoteChat || !showPureCodingEmptyState ? null : pureCodingEmptyContent}
                    {/* Stand-in for the unmounted head of the transcript. Its
                        height is the exact height the removed rows had, so the
                        scrollbar and the reader's position survive trimming. */}
                    <div
                        ref={conversationRenderWindow.spacerRef}
                        data-testid="ai-transcript-window-spacer"
                        aria-hidden="true"
                        style={{ height: conversationRenderWindow.spacerPx, flexShrink: 0, pointerEvents: "none" }}
                    />
                    <ChatBubblesProvider enabled={chatBubblesEnabled !== false}>
                    <CodingAgentPreviewFocusContext.Provider value={cloudAgentCover ? cloudAgentPreview.focusPath : focusCodeFile}>
                    <AssistantConversationBody emptyContent={remoteChat ? remoteEmptyContent : (isPureCodingEnvironment ? null : undefined)} initLabel={initLabel} initStatus={initStatus} lang={lang} messages={remoteChat ? remoteTranscript : (displayMessages.length > 0 || conversationArchive.earlierCount === 0 ? displayMessages : ARCHIVED_VIEW_MESSAGES)} onOpenOnboarding={onOpenOnboarding} onboardingIncomplete={onboardingIncomplete} pinnedNews={remoteChat ? EMPTY_CHAT_MESSAGES : pinnedNews} ready={remoteChat ? true : ready} renderedOtherMessages={remoteChat ? (renderWindowStart > 0 && remoteRenderedMessages ? remoteRenderedMessages.slice(renderWindowStart) : remoteRenderedMessages) : renderedOtherMessages} renderedProgressMessages={remoteChat ? remoteRenderedProgress : renderedProgressMessages} liveActivityLabel={remoteChat ? undefined : standaloneLiveActivityLabel} liveActivityObject={remoteChat ? undefined : (standaloneLiveActivityLabel ? liveReasoningObject : undefined)} busyAccessory={remoteChat ? <RemoteAssistantActivity session={remoteChat} lang={lang} theme={t} /> : (hideWorkingTrail ? null : codingWorkingTrail)} theme={t} brandId={brandId} brandDisplayName={brandDisplayName} brandDisplayNameCN={brandDisplayNameCN} />
                    </CodingAgentPreviewFocusContext.Provider>
                    </ChatBubblesProvider>
                    <div ref={outputEndRef} />
                </div>
                {locatorTurns.length > 0 || (!remoteChat && conversationArchive.earlierCount > 0) ? (
                    <ChatSessionLocator
                        turns={locatorTurns}
                        lang={lang}
                        theme={t}
                        sessionKey={activeSessionKey}
                        onDetails={getLocatorTurnDetails}
                        onWarm={conversationArchive.ensureArchiveRows}
                        onJump={jumpToLocatorTurn}
                        onTranscriptWheel={scrollTranscriptBy}
                    />
                ) : null}
                <AssistantScrollLatestButton visible={scrolledUp} unreadTail={unreadTail} lang={lang} theme={t} onJump={() => scrollToBottom("auto", true, 2)} />
                </div></div>)}
                {wizardScreen ? newTaskWelcome : null}
                {activeProjectPreparing && !remoteChat && <ProjectPreparingBanner prepareMode={activeProjectPrepareMode} isRemoteCodingDev={isRemoteCodingDevEnvironment} isRemoteMaintenance={isRemoteMaintenanceEnvironment} isCodingDev={isCodingDevEnvironment} lang={lang} theme={t} />}
                {!showWelcomeView && skillRecordingCard && <InlineChatCard card={skillRecordingCard} onResolve={(cardId, action, values) => { const resolvedCardId = cardId; setSkillRecordingCard((prev: any) => prev ? { ...prev, resolved: true, resolvedAction: action, resolvedValues: values } : null); handleResolveSkillRecordingCard(action, values); setTimeout(() => setSkillRecordingCard((prev: any) => prev && prev.id === resolvedCardId ? null : prev), 2000); }} theme={{ cardBg: t.fieldBg, cardBorder: t.titleBarBorder, textColor: t.text, mutedColor: t.promptColor, accentColor: "#4f7f6f", inputBg: t.fieldBg, inputBorder: t.titleBarBorder, buttonBg: "#4f7f6f", buttonText: "#fff", dangerColor: "var(--theme-danger)" }} lang={lang} />}
                {!showWelcomeView && codingPreviewAllowed && (workflowAwaitingForm || workflowFormGeneratingDocument) && (
                    <WorkflowFormInlinePrompt
                        formActive={workflowFormActive}
                        generatingDocument={workflowFormGeneratingDocument}
                        lang={lang}
                        phaseName={workflowFormPhaseName}
                        theme={t}
                    />
                )}
                {!showWelcomeView && codingPreviewAllowed && workflowAwaitingReview && (
                    <WorkflowReviewInlinePrompt
                        lang={lang}
                        onAbort={() => panelExecuteAction('__wf_review__ abort')}
                        onConfirm={() => panelExecuteAction('__wf_review__ confirm')}
                        onRequestRevision={() => panelExecuteAction('__wf_review__ supplement_focus')}
                        onViewDocument={() => openDocPreview(workflowState.currentPhaseID)}
                        phaseName={workflowReviewPhaseName}
                        theme={t}
                    />
                )}
                {!showWelcomeView && welcomeTemplateOffer && (
                    <WelcomeTemplateSaveOfferBanner
                        lang={lang}
                        theme={t}
                        title={welcomeTemplateOffer.title}
                        onSave={handleWelcomeTemplateOfferSave}
                        onDismiss={handleWelcomeTemplateOfferDismiss}
                    />
                )}
                {/* The files clause mirrors hideFileChanges: while the goal bar
                    hosts the chip, files alone must not mount an empty section.
                    A retired checklist still mounts for that chip but stripped
                    to it — the finished steps do not come back with it. */}
                {!showWelcomeView && !wizardScreen && remoteChat ? <RemoteCodingPlanChecklist session={remoteChat} lang={lang} theme={t} onOpenFile={cloudAgentCover ? cloudAgentPreview.focusPath : undefined} /> : null}
                {/* Cloud workflow surface: phases + form/review gates mirrored
                    from the instance's V2 machine via workflow_state frames. */}
                {!showWelcomeView && !wizardScreen && remoteChat ? <CloudWorkflowPanel session={remoteChat} lang={lang} theme={t} /> : null}
                {/* Subagent preview tabs: the chip's rows and the catalog
                    footer dispatch through the nav bus; this panel owns the
                    code-preview state, so the handler lives here and adopts
                    virtual documents (coding-subagents/*.md) the preview
                    panel renders from the subagent flags. */}
                <SubagentPreviewNavBridge
                    enabled={!showWelcomeView && !remoteChat && isPureCodingEnvironment && activeTab.type === "project"}
                    lang={lang}
                    projectPath={activeTab.type === "project" ? (activeTab.projectPath || "") : ""}
                    adoptPreviewFile={adoptPreviewFile}
                    focusFile={(filePath) => {
                        focusCodeFile(filePath);
                        focusAgentFileWriteRef.current?.();
                    }}
                    previewAllowed={codingPreviewAllowed}
                />
                {!showWelcomeView && !remoteChat && isPureCodingEnvironment && ((!codingChecklistRetired && (codingPendingApproval || codingStepStatuses.length > 0 || !!codingRequirementRestatement)) || (codingTurnFiles.files.length > 0 && !goalQuickBarVisible)) ? (
                    <CodingAgentPlanChecklist
                        lang={lang}
                        theme={t}
                        chrome={codingBannerChrome}
                        steps={codingChecklistRetired ? [] : codingChecklistSteps}
                        fileChanges={codingTurnFiles.files}
                        understanding={codingChecklistRetired ? "" : codingRequirementRestatement}
                        pendingApproval={!codingChecklistRetired && codingPendingApproval}
                        ready={codingTaskReadyForIntents}
                        executionLive={taskExecutionLive}
                        executionStatusLabel={taskExecutionStatus.label}
                        onOpenFile={codingPreviewAllowed ? focusCodeFile : undefined}
                        hideFileChanges={goalQuickBarVisible}
                        onApprove={() => { void handleCodingPlanGate("approve"); }}
                        onSkip={() => { void handleCodingPlanGate("skip"); }}
                        onReject={() => { void handleCodingPlanGate("reject"); }}
                        // The wizard holds the clock. Null keeps the bar from
                        // promising an auto-start that is paused. A workbench
                        // that cannot dispatch yet is handled inside the bar
                        // (ready=false): the number stays, the phrase does not.
                        gateCountdownSecs={wizardScreen ? null : codingGateCountdownSecs}
                        trailing={<CodingSubAgentsChip
                            lang={lang}
                            theme={t}
                            chrome={codingBannerChrome}
                            projectPath={activeTab.type === "project" ? (activeTab.projectPath || "") : ""}
                            onOpenFile={codingPreviewAllowed ? focusCodeFile : undefined}
                            onOpenChild={codingPreviewAllowed ? ((childTaskID, title) => openSubagentPreviewTab({ projectPath: activeTab.projectPath || "", childTaskID, title })) : undefined}
                            onOpenCatalog={codingPreviewAllowed ? (() => openSubagentPreviewTab({ projectPath: activeTab.projectPath || "" })) : undefined}
                        />}
                    />
                ) : !showWelcomeView && !remoteChat && !wizardScreen && isPureCodingEnvironment ? (
                    // Same chip standalone when the bar above is not mounted: a
                    // session that only spawned explore children has no steps
                    // or requirement restatement, so without this the subagent
                    // card would have nowhere to live. The chip renders null
                    // with no children and :empty hides the wrapper, so the
                    // strip costs nothing otherwise. The ternary (not two
                    // sibling conditions) keeps the bar and this mount
                    // mutually exclusive by construction.
                    <div className="capc-subs-standalone">
                        <CodingSubAgentsChip
                            lang={lang}
                            theme={t}
                            chrome={codingBannerChrome}
                            projectPath={activeTab.type === "project" ? (activeTab.projectPath || "") : ""}
                            onOpenFile={codingPreviewAllowed ? focusCodeFile : undefined}
                            onOpenChild={codingPreviewAllowed ? ((childTaskID, title) => openSubagentPreviewTab({ projectPath: activeTab.projectPath || "", childTaskID, title })) : undefined}
                            onOpenCatalog={codingPreviewAllowed ? (() => openSubagentPreviewTab({ projectPath: activeTab.projectPath || "" })) : undefined}
                        />
                    </div>
                ) : null}
                {!showWelcomeView && activeTab.type === "expert" && activeTab.expertId === "builtin-pptx-maker" && (
                    <PPTStyleChooser lang={lang} inputValue={inputValue} onChoice={handlePPTStyleChoice} />
                )}
                {!showWelcomeView && !remoteChat && <ComputerUseReadinessBanner lang={lang} theme={t} />}
                {!showWelcomeView && !remoteChat && <ComputerUseQuickBar lang={lang} theme={t} themeMode={themeMode} />}
                {!showWelcomeView && !remoteChat && !isPureCodingEnvironment && !isACPMirrorTabActive && !isExpertTabActive && <ChatTaskTray tasks={chatTasks.filter((task: { sessionKey?: string }) => chatTaskInSession(task.sessionKey, activeSessionKey))} canDispatch={draftTextGate.hasText && !!dispatchChatTask} lang={lang} theme={t} onRunInBackground={handleRunChatTaskInBackground} onCancel={taskID => { void cancelChatTask?.(taskID); }} />}
                {!showWelcomeView && !remoteChat && !wizardScreen && <GoalQuickBar lang={lang} theme={t} sessionKey={activeSessionKey} fileChanges={isPureCodingEnvironment ? codingTurnFiles.files : undefined} fileChangesChrome={codingBannerChrome} onOpenFile={codingPreviewAllowed ? focusCodeFile : undefined} onVisibilityChange={setGoalQuickBarVisible} onSnapshotChange={handleGoalSnapshotChange} onSnapshotSettled={handleGoalSnapshotSettled} />}
                {!showWelcomeView && !remoteChat && !wizardScreen && (
                    <ContextWindowMeter
                        lang={lang}
                        usedTokens={contextUsedTokens}
                        maxTokens={contextMaxTokens}
                        mutedColor={t.promptColor}
                        estimated={contextUsageEstimated}
                        breakdown={liveContextUsage?.breakdown}
                        cacheHitRate={liveContextUsage?.cacheHitRate}
                        tokensPerSecond={activeTokenSpeed?.tps || 0}
                        tpsLive={activeTokenSpeed?.live ?? true}
                        lastTurnUsage={activeLastTurnUsage}
                    />
                )}
                {goalChecklistFloatActive ? (
                    <GoalChecklistOverlay
                        lang={lang}
                        theme={t}
                        text={goalChecklistOverlayText}
                        // Rest under the coding workbench chip when it shares the top-right corner.
                        defaultTop={isPureCodingEnvironment && !remoteChat ? 124 : 80}
                    />
                ) : null}
                {!showWelcomeView && !wizardScreen && remoteChat && (!remoteChat.canSend || !!remoteChat.error) ? <div data-testid={remoteChat.canSend ? "ai-remote-error" : "ai-remote-readonly"} role="alert" style={{ display: "flex", alignItems: "center", gap: 8, margin: "0 12px 6px", color: remoteChat.error ? "var(--theme-danger, #b42318)" : "var(--theme-text-secondary, #667085)", fontSize: 12, fontWeight: 600 }}>{remoteChat.canSend ? null : <span style={{ display: "inline-flex", padding: "1px 6px", borderRadius: 999, border: "1px solid color-mix(in srgb, currentColor 35%, transparent)", lineHeight: 1.4 }}>{localizeText(lang, remoteChat.offline ? "Offline" : "Read-only", remoteChat.offline ? "离线" : "只读", remoteChat.offline ? "離線" : "唯讀")}</span>}<span style={{ fontWeight: 500 }}>{remoteChat.error || (remoteChat.offline ? localizeText(lang, "This computer is offline. You cannot operate it from here.", "对方离线，暂时不能操作。", "對方離線，暫時不能操作。") : (remoteChat.cloud ? localizeText(lang, "This cloud task is read-only", "此云端任务为只读", "此雲端任務為唯讀") : localizeText(lang, "This remote task is read-only", "此远控任务为只读", "此遠控任務為唯讀")))}</span></div> : !showWelcomeView && !wizardScreen && cloudShareReadOnly ? <div data-testid="ai-cloud-share-readonly" style={{ display: "flex", alignItems: "center", gap: 8, margin: "0 12px 6px", color: "var(--theme-text-secondary, #667085)", fontSize: 12, fontWeight: 600 }}><span style={{ display: "inline-flex", padding: "1px 6px", borderRadius: 999, border: "1px solid color-mix(in srgb, currentColor 35%, transparent)", lineHeight: 1.4 }}>{localizeText(lang, "Read-only", "只读", "唯讀")}</span><span style={{ fontWeight: 500 }}>{localizeText(lang, "This shared task is read-only", "此共享任务为只读", "此共享任務為唯讀")}</span><button type="button" data-testid="ai-cloud-share-copy-local" onClick={() => { const source = String(activeTab?.projectPath || "").trim(); if (source) window.dispatchEvent(new CustomEvent("maclaw:copy-read-share-as-local", { detail: { projectPath: source } })); }} style={{ marginLeft: "auto", border: 0, background: "transparent", color: "inherit", font: "inherit", fontWeight: 600, cursor: "pointer", padding: 0 }}>{localizeText(lang, "Copy as local task", "复制为本地任务", "複製為本機任務")}</button></div> : null}
                {!showWelcomeView && !wizardScreen && <AssistantInputStack active={panelActive} browseFile={remoteChat ? NOOP_CALLBACK : browseFile} canSend={canSend} cancelPending={cancelPending} clearSelectedFile={clearSelectedFile} composeAction={composeAction} editingEntryId={editingEntryId} exitHistoryBrowsing={exitHistoryBrowsing} finishVoicePointer={finishVoicePointer} handleCancel={handleCancel} handleCancelEdit={handleCancelEdit} handleClearInput={handleClearInput} handleDragOver={handleDragOver} handleDrop={handleDrop} fileDropDisabled={!!remoteChat} handleEditEntry={handleEditEntry} handlePaste={handlePaste} handleSaveEdit={handleSaveEdit} handleFireEntry={handleFireEntry} handleSend={handleSend} isEntryInFlight={isQueueEntryInFlight} handleVoiceClick={cloudShareReadOnly || remoteChat ? NOOP_CALLBACK : handleVoiceClick} handleVoicePointerDown={cloudShareReadOnly || remoteChat ? NOOP_CALLBACK : handleVoicePointerDown} handleVoicePointerLeave={handleVoicePointerLeave} inputAreaHeight={inputAreaHeight} inputLocked={inputLocked} hardLockInput={recordingActive || cloudShareReadOnly || (!!remoteChat && !remoteChat.canSend)} inputRef={inputRef} inputValue={composerValue} ownDraft draftEpoch={remoteChat ? remoteDraft.epoch : draft.epoch} inline={false} flushBottom isBusy={composerVisualBusy} cancelTitle={remoteChat ? localizeText(lang, "Stop the running task on the remote", "停止远端正在运行的任务", "停止遠端正在運行的任務") : undefined} cancelSession={remoteChat ? (remoteChat.canSend ? 'remote-stop' : undefined) : cancelSession} isSelectionCollapsedAtBoundary={isSelectionCollapsedAtBoundary} lang={lang} onComposeActionChange={handleComposeActionChange} onFireSlashCommand={handleFireSlashCommand} onInsertTemplate={handleInsertTemplate} onPlusMenuAction={handlePlusMenuAction} onPermissionModeChange={handlePermissionModeChange} onRemoveMCPResource={removePendingMCPResource} pendingAttachments={remoteChat ? EMPTY_PENDING_ATTACHMENTS : pendingAttachments} pendingMCPResources={remoteChat ? EMPTY_PENDING_MCP_RESOURCES : activeMCPResources} permissionMode={permissionMode} taskCommandAllowed={taskCommandHint} showWorkspacePermissionOption={isPureCodingEnvironment && !remoteChat} placeholderText={placeholderText} queue={queue} ready={ready} recallHistory={recallHistory} rememberHistoryEdit={rememberHistoryEdit} removeEntry={handleDeleteEntry} removeSelectedFile={removeSelectedFile} reorderEntry={handleReorderEntry} resizeInput={resizeInput} selectedFilePaths={remoteChat ? EMPTY_SELECTED_FILE_PATHS : selectedFilePaths} setPendingAttachments={remoteChat ? NOOP_CALLBACK : setPendingAttachments} showBusySpinner={composerShowBusySpinner} startInputResize={startInputResize} submittedPrompts={submittedPrompts} submittedPromptAttachments={submittedPromptAttachments} onHistoryTextAccepted={acceptHistoryText} theme={t} themeMode={themeMode}
                    // 云端实例的模型切换芯片与本地一样进输入区底栏：会话实例单级
                    // 菜单，编程实例分 编码/审查 两级；选择只影响这个实例的下一轮。
                    toolbarEndContent={remoteChat ? cloudModelChip : <AssistantQuickModelSwitcher lang={lang} theme={t} active={panelActive} availableProviders={onSwitchTaskProvider ? taskModelProviders : availableProviders} currentModel={onSwitchTaskProvider ? taskModelCurrent : currentModel} modelOptions={onSwitchTaskProvider ? taskModelOptions : modelOptions} modelMultipliers={modelMultipliers} modelsLoading={onSwitchTaskProvider ? !!taskModelLoading : modelsLoading} onSwitchProvider={onSwitchTaskProvider || onSwitchProvider} onSwitchModel={onSwitchTaskModel || onSwitchModel} onOpenModelMenu={onSwitchTaskProvider ? onOpenTaskModelMenu : onOpenModelMenu} onDismissModelMenu={onSwitchTaskProvider ? onDismissTaskModelMenu : onDismissModelMenu} activeProfile={activeExecutionProfile} codingInheritsAssistant={onSwitchTaskProvider ? false : codingInheritsAssistant} providerSelectionPending={onSwitchTaskProvider ? false : providerSelectionPending} profileSavePending={onSwitchTaskProvider ? !!taskModelSavePending : profileSavePending} onOpenLLMSettings={onOpenLLMSettings} onAddCustomModel={onAddCustomModel} chipTestId="composer-model-chip" labelOverride={taskModelLabel} titleOverride={taskModelTitle} onFollowAssignment={onFollowTaskModel} followsAssignment={!!taskModelFollows} codingSection={taskModelCoding} />} trailingToolbarContent={!remoteChat && (activeTab?.type === "local" || activeTab?.type === "project" || activeTab?.type === "expert") ? (
                    // Working-directory chip inside the composer toolbar, after the
                    // permission-mode button: the primary entry for viewing/changing
                    // where this session operates.
                    <SessionWorkingDirChip
                        key={activeTab?.type === "local" ? "local" : activeTab.id}
                        // Every assistant tab has an optional private directory. Until it
                        // is set, project and expert tabs dynamically follow the main tab.
                        tabId={activeTab?.type === "local" ? "" : activeTab.id}
                        sessionReadyRevision={activeTab?.type === "project" ? projectTabSessionReadyRevisions[activeTab.id] || 0 : 0}
                        theme={t}
                        lang={lang}
                        onWorkingDirChange={bumpLocalWorkspaceRefresh}
                        onWorkingDirResolved={handleWorkingDirResolved}
                        onSwitchError={(message) => { void showAlert(message, localizeText(lang, "Working directory", "工作目录", "工作目錄")); }}
                        remoteHost={remoteWorkspace.host}
                        remoteWorkDir={remoteWorkspace.workDir}
                        remotePort={remoteWorkspace.port}
                        expert={composerExpert}
                        onOpenCloudFiles={() => {
                            reopenCodePreview();
                            window.dispatchEvent(new CustomEvent(FOCUS_CLOUD_WORKSPACE_TREE_EVENT));
                        }}
                    />
                ) : undefined} updateInputValue={updateInputValue} voiceInput={voiceInput} />}
            </div>
            )}
            <AssistantActiveTabContent activeTab={activeTab} tabs={tabState.tabs} isLocalTabActive={isLocalTabActive} isProjectTabActive={isProjectTabActive} coverActive={conversationPanesCovered} lang={lang} theme={t} getTabState={getTabState} saveTabState={saveTabState} onAddParticipantToTab={addParticipantToTab} conversationChrome={conversationChrome} />
            {cloudGitConnectOpen && remoteChat?.cloudGit ? (
                <CloudGitConnectDialog lang={lang} instanceId={cloudAssistantInstanceId()} onClose={() => setCloudGitConnectOpen(false)} />
            ) : null}
            {taskGitConnectOpen && taskGitProjectPath ? (
                <CloudGitConnectDialog
                    key={taskGitProjectPath}
                    lang={lang}
                    projectPath={taskGitProjectPath}
                    initialView={taskGit}
                    onClose={() => setTaskGitConnectOpen(false)}
                    onConnected={(_repo, view) => {
                        if (view) setTaskGitOverride({ path: taskGitProjectPath, baseKey: durableTaskGitKey, view });
                    }}
                />
            ) : null}
            {panelActive && renameGroupTargetTab && (
                <AIAssistantRenameGroupDialog
                    error={renameGroupError}
                    lang={lang}
                    onClose={closeRenameGroupDialog}
                    onSubmit={submitRenameGroupDialog}
                    onValueChange={value => { setRenameGroupValue(value); if (renameGroupError) setRenameGroupError(""); }}
                    saving={renameGroupSaving}
                    theme={t}
                    value={renameGroupValue}
                />
            )}
            {panelActive && participantInviteTargetTab && <TabParticipantInviteDialog key={participantInviteTargetTab.id} tab={participantInviteTargetTab} lang={lang} theme={t} onClose={() => setParticipantInviteTargetTabId(null)} onAddParticipantToTab={addParticipantToTab} />}
            {panelActive && <ExpertOptimizeEditorDialog lang={lang} draft={expertOptimizeDraft} onClose={clearExpertOptimizeDraft} />}
            {panelActive && repoWiki.settingsOpen ? <RepoWikiSettingsDialog lang={lang} theme={t} enabled={repoWiki.status.enabled} loading={repoWiki.loading} error={repoWiki.status.error} onToggle={repoWiki.setEnabled} onClose={repoWiki.closeSettings} /> : null}
            <AssistantMCPPickers active={panelActive} lang={lang} theme={t} themeMode={themeMode} resourcePickerOpen={mcpRes.resourcePickerOpen} promptPickerOpen={mcpRes.promptPickerOpen} onCloseResourcePicker={mcpRes.closeResourcePicker} onClosePromptPicker={mcpRes.closePromptPicker} onSelectResource={mcpRes.addPendingMCPResource} onApplyPrompt={mcpRes.handleApplyMCPPrompt} />
            </div>
            {(!showWelcomeView && !projectSearch.open && previewPaneEverOpened) ? (
                <Suspense fallback={null}>
                    <AssistantPreviewPane concealed={newTaskHome}
                        agentView={agentView}
                        codePreviewState={paneCodePreviewState}
                        closeCodePreview={paneCloseCodePreview}
                        closeCodeFile={paneCloseCodeFile}
                        closeOtherCodeFiles={paneCloseOtherCodeFiles}
                        closeCodeFilesToTheRight={paneCloseCodeFilesToTheRight}
                        closeAllCodeFiles={paneCloseAllCodeFiles}
                        moveCodeFile={paneMoveCodeFile}
                        toggleCodeFilePinned={paneToggleCodeFilePinned}
                        closeDocPreview={closeDocPreview}
                        dismissAgentView={dismissAgentView}
                        lang={lang}
                        selectCodeFile={paneSelectCodeFile}
                        projectPath={paneProjectPath}
                        paperWorkspace={isLatexExpertId(activeTab.expertId)}
                        workspaceRefreshToken={paneWorkspaceRefreshToken}
                        workspaceResetOnRefresh={paneWorkspaceResetOnRefresh}
                        cloudMode={paneCloudMode}
                        cloudDownloadName={cloudAgentCover ? (remoteChat?.taskName || '') : ''}
                        fileFocusNonce={fileFocusNonce}
                        treeFocusNonce={treeFocusNonce}
                        repoWikiFocusNonce={repoWikiFocusNonce}
                        onOpenRepoWikiPage={repoWiki.openPage}
                        planApproval={planApproval}
                        openWorkspaceFile={paneOpenWorkspaceFile}
                        replaceWorkspaceFileContent={paneReplaceWorkspaceFileContent}
                        submitAgentView={panelSubmitAgentView}
                        showCodePreview={showCodePreview}
                        showAgentView={paneShowAgentView}
                        showWorkflowPreview={paneShowWorkflowPreview}
                        showBrowserPreview={paneShowBrowserPreview}
                        pluginPages={showPluginPreview ? pluginPreviewPages : EMPTY_PLUGIN_PREVIEW_PAGES}
                        browserStage={browserStage}
                        onBrowserSetHold={callAgentBrowserSetControl}
                        onBrowserInput={callAgentBrowserInput}
                        onBrowserConfirm={callAgentBrowserConfirm}
                        onBrowserSecret={callAgentBrowserSubmitSecret}
                        onBrowserFinish={callAgentBrowserFinish}
                        onCloseBrowser={handleCloseBrowserPreview}
                        showConflict={paneShowConflict}
                        conflictCount={codingConflictCount}
                        onCloseConflict={closeCodingConflictSidePanel}
                        conflictContent={showCodingConflictPanel ? (
                            <CodingConflictSidePanel
                                lang={lang}
                                theme={t}
                                embedded
                                busy={codingConflictBusy}
                                progressTotal={codingConflictPeak}
                                conflicts={codingConflicts}
                                activeId={codingConflictActiveId}
                                diffs={codingConflictDiffs}
                                selected={codingConflictSelected}
                                focusFile={codingConflictFocusFile}
                                preview={codingConflictPreview}
                                previewSide={codingConflictPreviewSide}
                                editDraft={codingConflictEditDraft}
                                triple={codingConflictTriple}
                                conflictLog={codingConflictLog}
                                onClose={closeCodingConflictSidePanel}
                                onOpenConflict={(id) => { void openCodingConflict(id); }}
                                onDiscardAll={() => { void handleDiscardAllConflicts(); }}
                                onDiscard={(id) => { void handleDiscardConflict(id); }}
                                onResolveBatch={(id, action) => { void handleResolveConflictBatch(id, action); }}
                                onToggleFile={toggleCodingConflictFile}
                                onSelectAll={(paths) => {
                                    setCodingConflictSelected(paths);
                                    codingConflictSelectedRef.current = paths;
                                    persistCodingConflictUIState(codingConflictActiveId, paths, codingConflictFocusFileRef.current);
                                }}
                                onClearSelection={() => {
                                    setCodingConflictSelected([]);
                                    codingConflictSelectedRef.current = [];
                                    persistCodingConflictUIState(codingConflictActiveId, [], codingConflictFocusFileRef.current);
                                }}
                                onResolveSelected={(action) => { void handleResolveSelectedConflictFiles(action); }}
                                onAdoptFile={(id, path) => { void handleAdoptConflict(id, path); }}
                                onKeepMainFile={(id, path) => { void handleKeepMainConflictFile(id, path); }}
                                onAdoptBaseFile={(id, path) => { void handleAdoptBaseConflictFile(id, path); }}
                                onOpenFile={(path, side) => { void handleOpenConflictFile(path, side); }}
                                onLoadPreview={(path, side) => { void loadCodingConflictPreview(path, side); }}
                                onApplyPreviewSide={() => { void handleApplyPreviewSide(); }}
                                onWriteEdit={() => { void handleWriteConflictEdit(); }}
                                onEditDraftChange={setCodingConflictEditDraft}
                                onExportLog={() => { void handleExportConflictLog(); }}
                                onClearLog={() => {
                                    const projectPath = activeTab?.type === "project" ? (activeTab.projectPath || "") : "";
                                    if (!projectPath) return;
                                    void ClearCodingWorkbenchConflictLog(projectPath).then(() => setCodingConflictLog([])).catch(() => { /* ignore */ });
                                }}
                                syncTripleScroll={syncCodingConflictTripleScroll}
                                tripleScrollRefs={codingConflictTripleScrollRefs}
                            />
                        ) : null}
                        splitRatio={splitRatio}
                        startPreviewResize={startPreviewResize}
                        onToggleMaximize={onToggleMaximize}
                        theme={t}
                        workflowState={workflowState}
                    />
                </Suspense>
            ) : null}
            <ComputerUseOperatorPanel lang={lang} dark={themeMode === "dark"} />
            </div>
            {/* Full-bleed footer under content-row (chat|preview). Always mounted so welcome/guide and VE/group tabs keep the same chrome as normal chat. */}
            <AssistantQuickSettingsBar active={panelActive} hidden={projectSearch.open} lang={lang} theme={t} themeMode={themeMode} onToggleTheme={handleQuickThemeToggle} ttsEnabled={ttsEnabled} ttsPlaying={ttsPlaying} onToggleTts={handleQuickTtsToggle} availableProviders={availableProviders} currentModel={currentModel} modelOptions={modelOptions} modelMultipliers={modelMultipliers} modelsLoading={modelsLoading} onSwitchProvider={onSwitchProvider} onSwitchModel={onSwitchModel} onOpenModelMenu={onOpenModelMenu} onDismissModelMenu={onDismissModelMenu} activeProfile={activeExecutionProfile} codingInheritsAssistant={codingInheritsAssistant} providerSelectionPending={providerSelectionPending} profileSavePending={profileSavePending} onOpenLLMSettings={onOpenLLMSettings} onAddCustomModel={onAddCustomModel} onLanguageChange={onLanguageChange} statusSlot={statusSlot} hideModelChip={showChatUI && !showWelcomeView} />
            </div>
        </div>
        </MarkdownImagePreviewProvider>
    );
});



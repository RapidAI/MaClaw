import { BugReportScreenshotPreviewDataURL, CheckEnvironment, CheckinHubLLMService, ClampMaximizedWindowToWorkArea, SetMainWindowScreenPosition, RestoreMainWindowGeometry, ConsumeCreditGiftHandoff, ConsumeReferralHandoff, CreateExpertTask, CreateRemoteCodingTask, CreateRemoteOpsDiagnosisTask, CreateTask, CreateTaskForTransfer, CreateTaskWithCloudWorkspace, CreateTaskWithMode, DeleteSkillDetailed, DeleteTask, EnsureAssistantTabTask, EnsureCodingWorkbenchArmed, FetchMaclawLLMProfileModels, FetchProviderModels, GetAdaptiveWindowSize, GetAllLLMProfileTokenUsage, GetAllLLMTokenUsage, GetBootIntroSoundEnabled, GetBrandInfo, GetChatBubblesEnabled, GetChatFontFamily, GetChatFontSize, GetCodingFontFamily, GetDigitalEmployeeFeatureStatus, GetEnvCheckInterval, GetFramelessTopInset, GetHubLLMServiceStatus, GetLansengerLocalMode, GetLansengerStatus, GetMessengerStatus, GetMaclawLLMProfilePanelState, GetMaclawLLMProviders, GetMoASessionState, GetPreviewAutoOpen, GetQQBotLocalMode, GetQQBotStatus, GetSystemInfo, GetStartupView, GetTelegramLocalMode, GetTelegramStatus, GetThirdPartyGatewayLocalMode, GetThirdPartyGatewayStatus, GetUIZoomFactor, GetUserHomeDir, GetWeixinLocalMode, GetWeixinStatus, GroupDiscussionAcceptInvite, GroupDiscussionProcessPendingInvites, GroupDiscussionPublishProfile, GroupDiscussionRejectInvite, GroupDiscussionStatus, HasPendingBugReportUpload, HideTask, IsGossipAllowed, IsNativeRoundedCorners, ListBackgroundLoops, ListMyBugReports, ListRemoteHubs, ListSkills, ListSkillsWithInstallStatus, ListTasks, LoadConfigForUI, OpenSystemUrl, PackLog, PatchConfigFields, PinTask, PingMaclawLLM, PrepareLocalCodingEnvironment, PrepareRemoteCodingEnvironment, PrepareRemoteOpsDiagnosisEnvironment, QuickSaveMaclawLLMProfile, ReadBBS, ReadThanks, ReadTutorial, RefreshMaclawLLMProfileHealth, RenameTask, ResizeWindow, RespondDigitalEmployeeSensitiveRequest, ResumeCloudWorkspaceTask, ResumeProject, ResumeTask, RetryAboutProblemReport, SaveConfig, SelectBugReportScreenshots, SelectProjectDir, SetBootIntroSoundEnabled, SetBugReportEnabled, SetDefaultLaunchMode, SetLanguage, SetMaclawLLMCurrentModel, SetMoASticky, SetMoAStickyPreset, SetStartupView, SetTaskbarBadgeCount, ShouldCheckEnvironment, ShowFileCompanion, ShowItemInFolder, SubmitAboutProblemReport, UpdateLastEnvCheckTime } from '../wailsjs/go/main/App';
import { BrowserOpenURL, EventsEmit, EventsOff, EventsOn, Quit, WindowGetPosition, WindowGetSize, WindowHide, WindowIsFullscreen, WindowIsMaximised, WindowSetSize, WindowToggleMaximise, WindowUnmaximise } from '../wailsjs/runtime';
import { DesktopBotAccess, GetCurrentLanguage, PullDesktopBotDeliveries } from '../wailsjs/go/main/App';
import { beginBotAccessRead, botOpenDecision, currentBotAccessEnabled, navigationEpoch, publishBotAccess } from './components/bots/botOpenGate';
import { applyBotBusyMotion } from './components/bots/botBusyMotion';
import { reportFrontendIssue } from './frontendIssueReport';
import { appVersion, buildNumber } from './version';
// Keep the in-app navigation and About artwork aligned with the packaged
// Windows/tray icon rather than the legacy standalone SVG mark.
import appIcon from './assets/images/appicon.png';
import qianxinIcon from './assets/images/qianxin.png';
import lobsterOffline from './assets/images/lobster_offline.svg';
import lobsterHalf from './assets/images/lobster_half.svg';
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { a2a, corelib } from '../wailsjs/go/models';
import { EVENT_CLOUD_WORKSPACE_SHARE_PASSWORD, EVENT_OPEN_NEW_TASK_WIZARD, EVENT_OPEN_PROBLEM_REPORT, EVENT_OPEN_TASK_LAUNCH, EVENT_PROJECT_INDEX_CHANGED, EVENT_PROJECT_TASK_ACTIVATE, EVENT_TASKS_CHANGED, EVENT_TOKEN_BANK_CREDIT, type OpenTaskLaunchDetail } from './constants/events';
import { BubaoWorkbenchHost } from './components/layout/BubaoWorkbenchHost';
import { petMotionAllowed } from './components/petMotion';
import { bubaoLiveProjectPaths } from './components/layout/bubaoLivePaths';
import { CloudWorkspaceShareJoinDialog } from './components/layout/CloudWorkspaceShareDialog';
import { hasLoadedOnboardingFlag, shouldReopenOnboardingForInactiveHub, shouldReopenOnboardingForOfflineLLM } from './components/remote/onboardingFlow';
import { useRemotePanel } from './components/remote/useRemotePanel';
import { TERMINAL_SESSION_STATUSES } from './components/remote/types';
import type { SessionTab } from './components/remote/sessionTabs';
import { startVisibleInterval } from './utils/visibleInterval';
import { useStartupPerfProbe, reportInteractiveAfterPaint } from './components/startup/useStartupPerfProbe';
import { defaultModelForQuickProvider } from './components/ai/assistantQuickModelMenu';
import { useOpenTaskModelChoice } from './components/ai/useOpenTaskModelChoice';
import { setViewerReducerEnabled } from './components/ai/viewerReducerFlag';
import { useAudioDevices } from './components/ai/useAudioDevices';
import type { VirtualEmployeeEntry } from './components/ai/VirtualEmployeeTab';
import type { AIExecutionProfile } from './components/ai/AITabTypes';
import { createWindowMaximizeRestoreSession } from './utils/windowRestoreGeometry';
import { SuggestCombobox } from './components/ui/SuggestCombobox';
import { readClipboardImageBase64 } from './utils/clipboardImage';
import { problemReportDescriptionPreview, problemReportStoredKind, problemReportUserDescription } from './utils/problemReportPreview';
import { clampBugReportDescription } from './components/ai/BugReportButton';
import { ProblemReportMarkEditor } from './components/ai/ProblemReportMarkEditor';
import { emptyBugReportShotExport, type BugReportShotExporter } from './components/ai/bugReportAnnotate';
import { appendProblemReportScreenshotPaths, problemReportAnnotatedExports, problemReportPasteExtension, problemReportPastedImages, problemReportShotAdded, problemReportShotMounts, removeProblemReportScreenshotPath, type ProblemReportAnnotationExport } from './components/ai/problemReportAnnotate';
import { PetCompanionSurface } from './components/pet/PetCompanionSurface';

const windowMaximizeRestore = createWindowMaximizeRestoreSession({
    getSize: WindowGetSize,
    getPosition: WindowGetPosition,
    setSize: WindowSetSize,
    setPosition: (x, y) => { void SetMainWindowScreenPosition(x, y).catch(() => undefined); },
    restoreFrame: (geometry) => {
        void RestoreMainWindowGeometry(geometry.x, geometry.y, geometry.width, geometry.height).catch(() => undefined);
    },
});

/** Toggle maximise, then clamp to work area (Win10 frameless taskbar overflow). */
async function toggleMaximiseAndClampWorkArea(): Promise<void> {
    const op = windowMaximizeRestore.beginMaximize();
    try {
        const wasMax = await WindowIsMaximised().catch(() => false);
        if (!windowMaximizeRestore.isCurrent(op)) return;
        if (!wasMax) await windowMaximizeRestore.rememberNormal(op);
        if (!windowMaximizeRestore.isCurrent(op)) return;
        if (wasMax) {
            // Restore leaves maximized itself and applies the saved rect.
            // Toggling first paints the OS placement, which pins the WebView
            // to the bottom-right of the still-large frame. Fall back to the
            // OS toggle only when no pre-maximize rect was captured.
            if (!windowMaximizeRestore.restoreNormal()) {
                WindowToggleMaximise();
            }
            return;
        }
        WindowToggleMaximise();
        await new Promise((r) => setTimeout(r, 80));
        if (!windowMaximizeRestore.isCurrent(op) || windowMaximizeRestore.shouldSkipClamp()) return;
        await ClampMaximizedWindowToWorkArea();
    } catch {
        // Window state APIs may be unavailable during shutdown.
    }
}

// Last-resort geometry for the rare case where GetAdaptiveWindowSize is not
// callable while ResizeWindow still is (for example during a partial frontend
// reload). screen.* is expressed in WebView CSS pixels, the same logical space
// Wails accepts for WindowSetSize. Keep a 10% margin so this fallback remains
// inside a taskbar/work-area boundary at 125% and 150% display scaling.
function getSafeFallbackWindowSize(): { width: number; height: number } {
    const screenWidth = window.screen?.width || 1360;
    const screenHeight = window.screen?.height || 850;
    return {
        width: Math.max(640, Math.min(1360, Math.floor(screenWidth * 0.9))),
        height: Math.max(480, Math.min(850, Math.floor(screenHeight * 0.9))),
    };
}

const BUG_REPORT_SCREENSHOT_MAX_BYTES = 10 * 1024 * 1024;
// Matches the sidebar's CLOUD_RESTORE_LIST_WAIT_MS fallback: upper bound for
// how long the cloud-sync indicator may stay visible on a hung Hub restore.
const CLOUD_TASKS_LOADING_FALLBACK_MS = 8000;
// A fast no-op restore (cloud not configured) must not flash the indicator;
// only show it when the Hub round-trip takes long enough to notice.
const CLOUD_TASKS_LOADING_INDICATOR_DELAY_MS = 400;
// The backend emits both project-index:changed and tasks:changed per logical
// change, and cloud restore fires a burst; collapse them into one ListTasks.
const TASK_LIST_REFRESH_DEBOUNCE_MS = 250;

// Last authoritative task list, persisted so the sidebar renders local tasks
// instantly at startup instead of waiting for the memory store to boot. The
// mount-time refreshTasks replaces it with the live list once ListTasks
// settles; cloud workspace tasks still restore once via the shared restore.
const TASK_ITEMS_SNAPSHOT_KEY = 'task_items_snapshot_v1';
const TASK_ITEMS_SNAPSHOT_CAP = 200;
// Task pane width survives relaunch; the drag handler clamps to this range.
// The 2026-12-20 widening re-seats the default at 339px under a fresh key:
// the persist effect writes on mount, so almost every install carries the
// old default (308) in storage under the legacy key — reading it back must
// not pin the old width. Only a value the operator deliberately dragged
// (≠ the old default) migrates; the new key holds post-widening choices,
// so a dragged 308 stays a 308.
const TASK_PANE_WIDTH_KEY = 'maclaw:task-pane-width-v2';
const TASK_PANE_WIDTH_LEGACY_KEY = 'maclaw:task-pane-width';
const TASK_PANE_WIDTH_PREVIOUS_DEFAULT = 308;
const TASK_PANE_WIDTH_MIN = 180;
const TASK_PANE_WIDTH_MAX = 460;
const TASK_PANE_WIDTH_DEFAULT = 339;
function readSavedTaskPaneWidth(): number {
    const clamp = (value: number) => Math.min(TASK_PANE_WIDTH_MAX, Math.max(TASK_PANE_WIDTH_MIN, value));
    try {
        const raw = window.localStorage.getItem(TASK_PANE_WIDTH_KEY);
        const parsed = raw ? Number.parseInt(raw, 10) : NaN;
        if (Number.isFinite(parsed)) return clamp(parsed);
        const legacy = window.localStorage.getItem(TASK_PANE_WIDTH_LEGACY_KEY);
        const legacyParsed = legacy ? Number.parseInt(legacy, 10) : NaN;
        if (Number.isFinite(legacyParsed) && legacyParsed !== TASK_PANE_WIDTH_PREVIOUS_DEFAULT) {
            return clamp(legacyParsed);
        }
    } catch {
        // Fall through to the default.
    }
    return TASK_PANE_WIDTH_DEFAULT;
}
function isSyntheticAssistantTaskItem(item: { project_path?: unknown; tags?: unknown; name?: unknown } | null | undefined): boolean {
    return isAutoACPAssistantTabTaskItem(item) || isVEAssistantTabTaskItem(item);
}
function loadTaskItemsSnapshot(): Array<{ project_path: string; [key: string]: unknown }> {
    try {
        const raw = localStorage.getItem(TASK_ITEMS_SNAPSHOT_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        if (!Array.isArray(parsed)) return [];
        return parsed.filter(item => item && typeof item.project_path === 'string' && item.project_path.trim() !== '' && !isSyntheticAssistantTaskItem(item));
    } catch {
        return [];
    }
}
function saveTaskItemsSnapshot(items: ReadonlyArray<unknown>): void {
    try {
        const kept = items.filter(item => !isSyntheticAssistantTaskItem(item as { project_path?: unknown; tags?: unknown; name?: unknown }));
        localStorage.setItem(TASK_ITEMS_SNAPSHOT_KEY, JSON.stringify(kept.slice(0, TASK_ITEMS_SNAPSHOT_CAP)));
    } catch {
        // Quota or serialization issues must never break the task list.
    }
}

import { isVirtualEmployeeOnline } from './components/ai/virtualEmployeeStatus';
import { participantIdentityMatches } from './components/ai/participantIdentity';
import { applyVirtualEmployeeOverrides, favoriteEmployeeAliasIds, favoriteEmployeeIDInAliasSet, filterOnlineVirtualEmployees, isOwnVirtualEmployeeId, mergeVirtualEmployeeList, normalizeFavoriteEmployeeNames, residentVirtualEmployeeAliases, virtualEmployeeFromEventPayload, virtualEmployeeOverrideKey } from './utils/virtualEmployeeEvents';
import type { VirtualEmployeeEventPatch } from './utils/virtualEmployeeEvents';
import { isDigitalEmployeeAuthorizationUsable, shouldShowDigitalEmployeeFeatureTabs } from './components/ai/digitalEmployeeFeature';
import type { HistoryDiscussionSummary } from './components/layout/SidebarHistorySessions';
import { activeCodingAgentProgress, latestCodingAgentTurnSnapshot } from './components/ai/CodingAgentProgressStatus';
import { readStoredAssistantThemeMode, writeStoredAssistantThemeMode } from './components/ai/assistantThemeStorage';
import { publishUIAppearance } from './components/ai/uiAppearanceSync';
import { agentModeFromTaskTags, cloudWorkspaceIdFromTaskFields, cloudWorkspaceSharePermissionFromTags, isCloudWorkspaceShareReadOnlyMessage, isExplicitTaskCopy, remoteHostFromTaskTags } from './components/ai/codingTaskMode';
import { normalizeCodingTaskLaunch, type CodingTaskLaunch } from './components/ai/codingTaskLaunch';
import { saveRemoteSSHPassword } from './components/ai/welcomeTaskMemory';

const sidebarNumFmt0 = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });
const sidebarNumFmt1 = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });
const sidebarNumFmt2 = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
const sidebarExpiryDateFormatter = new Intl.DateTimeFormat(undefined, { year: '2-digit', month: '2-digit', day: '2-digit' });
import { getAssistantDarkScheme, readStoredAssistantDarkSchemeId, writeStoredAssistantDarkSchemeId, type AssistantDarkSchemeId } from './components/ai/assistantDarkSchemes';
import { getAssistantLightScheme, readStoredAssistantLightSchemeId, writeStoredAssistantLightSchemeId, type AssistantLightSchemeId } from './components/ai/assistantLightSchemes';
import { chatFontFamilySaveQueue, chatFontSizeSaveQueue, clampChatFontSize, codingFontFamilySaveQueue, decideConfigChatFontSize, decideConfigFontFamily, normalizeAssistantFontId, serialNewestHasStarted, snapshotConfirmsDraft } from './components/ai/assistantFonts';
import { chatBubblesEchoClearsDraft, chatBubblesFromRead, chatBubblesSaveQueue } from './components/ai/chatBubblesSetting';
import { notePreviewAutoOpenGate, previewAutoOpenEchoClearsDraft, previewAutoOpenFromRead, previewAutoOpenSaveQueue } from './components/ai/previewAutoOpenSetting';
import { adoptBootIntroSoundValue, bootIntroSoundSaveQueue, mirrorBootIntroSoundToStorage } from './components/startup/bootIntroSoundSetting';
import { STARTUP_VIEW_BUBAO_WORKBENCH, STARTUP_VIEW_NEW_TASK, adoptStartupViewValue, normalizeStartupView, startupViewSaveQueue } from './components/startup/startupViewSetting';
import { useAIAssistant, emitDesktopPetState } from './components/ai/useAIAssistant';
import { START_VOICE_INPUT_EVENT } from './components/ai/useVoiceInput';
import { useDialog } from './components/CustomDialog';
import { buildHubCardStoreURL, buildHubCreditsURL, buildHubMaclawAppManualURL } from './utils/hubCredits';
import { reportBillingTimezoneOnAuthenticatedLaunch } from './utils/reportBillingTimezone';
import { restoreCloudWorkspaceTasksShared } from './utils/cloudWorkspaceTaskRestore';
import { inferProviderModelFetchProtocol } from './utils/providerModelFetchProtocol';
import { normalizeSidebarHubCredits } from './utils/sidebarHubCredits';
import {
    getSidebarUsage,
    patchSidebarUsage,
    providersAvailableForSwitch,
    setSidebarCredits,
    setSidebarProviders,
    resetSidebarUsage,
    setSidebarUsage,
    subscribeSidebarUsage,
    updateSidebarCredits,
} from './utils/sidebarUsageStore';
import { fetchPassthroughCommandCount, fetchVisibleScheduledTaskCount } from './utils/sidebarWorkCounts';
import { getSidebarUsageForProvider, selectSidebarCurrentProvider, sidebarEditorUsageProfile, sidebarTurnUsageProfile, sumSidebarProfileUsage, sumSidebarProviderProfiles, workbenchTurnUsageProfiles } from './utils/sidebarProviderSelection';
import { buildSidebarModelOptions, replaceCachedModelsWithLiveCatalog } from './utils/sidebarModelOptions';
import { isQoderProvider, providerNameForModelFetch } from './components/remote/providerLogos';
import { capabilityBandName, hubOfficialModelAliases, multipliersFromModelItems } from './utils/capabilityModelLabel';

const EMPTY_MODEL_MULTIPLIERS: Record<string, number> = {};
import { contactedProfileForExecution, contactedProfileModel, contactedProfileProviderID, contactedProfileProviderName, quickModelWriteProfile } from './utils/contactedModelRoute';
import { applySavedUIZoomFactor, recommendUIScale, subscribeDisplayScaleChanges, uiScaleEquals } from './utils/uiScale';
import { getWailsAppModule } from './utils/wailsAppModule';
import { htmlLang, localizeText as textForLang, normalizeLang, t as translateKey } from './i18n';
import { presetProviderDisplayName } from './components/remote/presetProviderLabel';
import { miniAppLabels, pickMiniAppLabel } from './i18n/maclawMiniAppLabels';
import { ToolConfiguration } from './components/tools/ToolConfiguration';
import { PROJECT_PAGE_SIZE, knownProviderEndpoints, recommendedModels, subscriptionUrls, getModelDisplayName, localizeModelNote, type ProviderEndpoint } from './config/providerCatalog';
import { TOOL_NAMES, getToolLabel, isToolTab, normalizeToolTab } from './config/toolCatalog';
import { getSettingsTabOptions, resolveSettingsTabId, type SettingsTabId, type SettingsTabVisibility } from './config/settingsTabs';
import { OPEN_SETTINGS_EVENT, openLLMProviderManagement, openPetStore, openSettingsTab, type OpenSettingsDetail } from './utils/settingsNavigation';
import { OPEN_GUI_NAV_EVENT, guiNavAction } from './utils/guiNavLink';
import { requestRailMiddleFocus } from './components/layout/railMiddleFocus';
import { grantSolo, settingsNavIsSolo, type SoloSettingsTab } from './utils/settingsSolo';
import { OPEN_FILE_LIBRARY_EVENT } from './utils/fileLibraryNavigation';
import { OPEN_EXPERT_CONVERSATION_EVENT } from './utils/expertConversationNavigation';
import { SettingsPage } from './components/settings/SettingsPage';
import { AppSidebarShell } from './components/layout/AppSidebarShell';
import { isLansengerChannelEnabled, SidebarSystemStatus } from './components/layout/SidebarSystemStatus';
import { useSidebarCollapse } from './components/layout/useSidebarCollapse';
import { isProjectTabOpen, type TaskContextMenu } from './components/layout/SidebarTaskManagement';
import { buddyConfirmTarget, buddyFocusTarget, buildBuddySnapshot } from './components/layout/buddySnapshot';
import { coerceActiveAssistantTask, expertIDFromTaskTags, isAutoACPAssistantTabTaskItem, isVEAssistantTabTaskItem, normalizeProjectSessionPath, purgeDeletedExpertTabLocalCache, purgeDeletedProjectTabLocalCache, sameActiveAssistantTask, type ActiveAssistantTaskIdentity } from './components/ai/aiAssistantPanelSessionUtils';
import { FavoriteEmployeeReplacePicker } from './components/layout/FavoriteEmployeeReplacePicker';
import { countActiveBackgroundLoops, countLiveAISessions } from './components/layout/backgroundTaskCount';
import { taskbarInProgressCount } from './components/layout/taskbarInProgressCount';
import { useBotAccessEnabled, useInProgressBotTaskCount } from './components/layout/useInProgressBotTaskCount';
import { useCloudAgentsEnabled } from './components/layout/cloudAgentAvailability';
import { MAX_USER_FAVORITES, normalizeFavoriteEmployeeIds } from './components/settings/favoriteEmployees';
import { MainTopHeader } from './components/layout/MainTopHeader';
import { AppStatusMessageBar, llmLimitReasonCodeOf } from './components/layout/AppStatusMessageBar';
import { useOpenCloudDriveTab } from './components/layout/useOpenCloudDriveTab';
import { ToolRepairProgressDialog } from './components/modals/ToolRepairProgressDialog';
import { UpdateModal } from './components/modals/UpdateModal';
import { useAppUpdateFlow } from './components/layout/useAppUpdateFlow';
import { checkAppUpdate } from './utils/checkAppUpdate';
import { buildPendingUpdateDialog } from './utils/pendingUpdateNotice';
import { InstallLogModal } from './components/modals/InstallLogModal';
import { ProjectProxySettingsDialog } from './components/modals/ProjectProxySettingsDialog';
import { InstallSkillModal } from './components/modals/InstallSkillModal';
import { RemoteActivationDialog } from './components/modals/RemoteActivationDialog';
import { ProviderSelectorDialog } from './components/modals/ProviderSelectorDialog';
import { ConfirmDialog } from './components/modals/ConfirmDialog';
import { DataMigrationOverlay } from './components/DataMigrationOverlay';
import { EnvCheckSplash } from './components/startup/EnvCheckSplash';
import { resetIntroState, waitForIntroFirstPass } from './components/startup/hideBootSplash';
import type { RemoteCenterHubOption, SidebarHubCredits, SidebarLLMProviderSummary, SidebarTokenUsageStat } from './types/appShell';
import { AIAssistantPanel, TutorialPage, ApiStorePage, ProjectManagerPage, RemoteSessionsPage, AppsPage, SkillsPage, MCPPage, PluginsPage, GossipPage, WorkflowsPage, UtilitiesPage, MobileDocumentsPanel, LatexTemplateLibraryPage, DesktopBotWorkspace, OnboardingWizard, AboutPanel, ThanksModal } from './appLazyComponents';
import { bindDesktopBotResultStore } from './components/bots/desktopBotResultStore';
import { BotsPageErrorBoundary } from './components/bots/BotsPageErrorBoundary';
import { AIAssistantErrorBoundary } from './components/ai/AIAssistantErrorBoundary';
import { desktopBotAccountId } from './components/bots/desktopBots';
import { meetingRecordCommand, meetingRecordFailMessage, meetingRecordTaskTitle } from './components/pages/utilitiesMeetingRecord';
import { type ExpertDefinition } from './components/ai/expertTypes';
import {
    LATEX_BLANK_TEMPLATE_ID,
    LATEX_EXPERT_ID,
    LATEX_TEMPLATES_NAV_TAB,
    createLatexDocumentForTask,
    expertTaskIsLive,
    isLatexExpertId,
    latexExpertStub,
    type LatexExpertTaskOptions,
    type LatexTemplate,
} from './utils/latexTemplates';
import { openNewTaskWizard } from './components/ai/task-config/openNewTaskWizard';
import { PLUGIN_AUTHOR_DEFAULT_COMMAND, PLUGIN_AUTHOR_EXPERT_ID } from './components/ai/task-config/taskConfigSend';
import { BotLocalAccessPrompt } from './components/bots/BotLocalAccessPrompt';
import { LocalACPPermissionPrompt } from './components/bots/LocalACPPermissionPrompt';
import { AndroidQRScanDialog } from './components/bots/AndroidQRScanDialog';
import { BotCollabChatHost } from './components/bots/collab/BotCollabChatHost';
import type { PendingExpertOpen } from './components/ai/usePendingAssistantTabOpen';

const APP_VERSION = appVersion
const MACLAW_CODE_REPOSITORY_URL = "https://github.com/rapidai/maclaw";
const unavailableDigitalEmployeeFeatureStatus = { visible: false, reason: 'unavailable' };

function callBackend<T>(call: () => T | Promise<T>): Promise<T> {
    return Promise.resolve().then(call);
}

/** @deprecated Prefer importing expertIDFromTaskTags from aiAssistantPanelSessionUtils. */
export { expertIDFromTaskTags };

function safeEventsOn(eventName: string, callback: (...args: any[]) => void) {
    try {
        return EventsOn(eventName, callback);
    } catch {
        return undefined;
    }
}

function safeEventsOff(eventName: string, ...additionalEventNames: string[]) {
    try {
        EventsOff(eventName, ...additionalEventNames);
    } catch {
        // Runtime events are unavailable in a plain browser dev session.
    }
}

function safeBrowserOpenURL(url: string) {
    try {
        BrowserOpenURL(url);
    } catch {
        window.open(url, "_blank", "noopener,noreferrer");
    }
}
function fetchDigitalEmployeeFeatureStatus() {
    return callBackend(() => GetDigitalEmployeeFeatureStatus())
        .then((status: any) => status || { visible: false })
        .catch(() => unavailableDigitalEmployeeFeatureStatus);
}

type SensitivePermissionRequest = {
    request_id: string;
    session_id?: string;
    query: string; kind?: string;
    timeout_seconds?: number;
};

type SidebarProviderStateWire = {
    providers?: Array<{
        id?: string; ID?: string;
        name?: string; Name?: string;
        url?: string; URL?: string;
        key?: string; Key?: string;
        model?: string; Model?: string;
        models?: string[]; Models?: string[];
        protocol?: string; Protocol?: string;
        agent_type?: string; AgentType?: string;
        auth_type?: string; AuthType?: string;
        is_hub_service?: boolean; IsHubService?: boolean;
        supports_vision?: boolean; SupportsVision?: boolean;
    }>;
    Providers?: Array<{
        id?: string; ID?: string;
        name?: string; Name?: string;
        url?: string; URL?: string;
        key?: string; Key?: string;
        model?: string; Model?: string;
        models?: string[]; Models?: string[];
        protocol?: string; Protocol?: string;
        agent_type?: string; AgentType?: string;
        auth_type?: string; AuthType?: string;
        is_hub_service?: boolean; IsHubService?: boolean;
        supports_vision?: boolean; SupportsVision?: boolean;
    }>;
    current?: string;
    Current?: string;
} | null;

const VE_EVENT_PROFILE_OVERRIDE_TTL_MS = 60_000;
const VE_SIDEBAR_LIST_POLL_BASE_MS = 45_000;
const VE_SIDEBAR_LIST_POLL_MAX_MS = 180_000;
const VE_SIDEBAR_LIST_POLL_JITTER_MS = 10_000;
const VE_SIDEBAR_LIST_EVENT_THROTTLE_MS = 1_500;

function App() {
    useStartupPerfProbe();
    const logStartupTrace = (stage: string, extra?: Record<string, unknown>) => {
        const logFn = (window as any).go?.main?.App?.LogFrontendDiagnostic;
        const payload = { tag: 'startup-trace', stage, ts: Date.now(), ...extra };
        console.log('[startup-trace]', stage, extra || '');
        if (typeof logFn === 'function') {
            try { void Promise.resolve(logFn(payload)).catch(() => {}); } catch {}
        }
    };
    // app-render-begin marks "React began rendering"; emit once per mount.
    // A bare call in the body fired a Wails binding plus a log line on every
    // paint and dominated ~/.maclaw logs (10k+ lines in one session).
    useEffect(() => {
        logStartupTrace('app-render-begin');
    }, []);
    // The task panel reduces viewer-event only when the desktop says so.
    // A missing binding (unit tests) leaves the flag off so raw events still paint.
    useEffect(() => {
        const fn = (window as unknown as { go?: { main?: { App?: { ViewerReducerEnabled?: () => unknown } } } }).go?.main?.App?.ViewerReducerEnabled;
        if (typeof fn !== 'function') return;
        try {
            const result = fn();
            const apply = (on: unknown) => {
                if (on === true) setViewerReducerEnabled(true);
            };
            if (result && typeof (result as Promise<unknown>).then === 'function') {
                void (result as Promise<unknown>).then(apply).catch(() => undefined);
            } else {
                apply(result);
            }
        } catch {
            // vitest has no Wails binding
        }
    }, []);
    // Bind before the pull. A result that finished while this GUI was offline
    // is written into the bot transcript even if the Bots page is not the one
    // on screen, and the same pull when the page opens is a no-op once acked.
    useEffect(() => {
        bindDesktopBotResultStore();
    }, []);
    const { showAlert, showConfirm } = useDialog();
    const [config, setConfig] = useState<corelib.AppConfig | null>(null);
    const reportedBillingTimezoneForAccountRef = useRef("");

    useEffect(() => {
        reportBillingTimezoneOnAuthenticatedLaunch(config, reportedBillingTimezoneForAccountRef);
    }, [config]);
    const [navTab, setNavTab] = useState<string>("ai");
    const desktopDeliveryPullAt = useRef(0);
    useEffect(() => {
        if (!config?.remote_hub_url) return;
        const now = Date.now();
        const first = desktopDeliveryPullAt.current === 0;
        if (!first && navTab !== 'bots') return;
        if (!first && now - desktopDeliveryPullAt.current < 20000) return;
        desktopDeliveryPullAt.current = now;
        void PullDesktopBotDeliveries().catch(() => {
            if (desktopDeliveryPullAt.current === now) desktopDeliveryPullAt.current = now - 20000;
        });
    }, [config?.remote_hub_url, navTab]);
    // A run this process is not waiting on (sent before a GUI restart or
    // upgrade, papers 11-11 22:06: Bot 2's snake run finished at 22:10 after
    // the GUI was upgraded mid-run) is only picked up by a pull. Pulling only
    // on a tab change left it unfetched until Hub's 2-minute safeguard said it
    // as text and the screenshots never showed. So pull on a timer too.
    const navTabForDeliveryRef = useRef(navTab);
    navTabForDeliveryRef.current = navTab;
    useEffect(() => {
        if (!config?.remote_hub_url) return;
        const timer = window.setInterval(() => {
            const now = Date.now();
            const every = document.hidden ? 120000 : (navTabForDeliveryRef.current === 'bots' ? 20000 : 60000);
            if (now - desktopDeliveryPullAt.current < every) return;
            desktopDeliveryPullAt.current = now;
            void PullDesktopBotDeliveries().catch(() => {
                if (desktopDeliveryPullAt.current === now) desktopDeliveryPullAt.current = now - every;
            });
        }, 10000);
        return () => window.clearInterval(timer);
    }, [config?.remote_hub_url]);
    // A notification request can originate from a page whose notification panel
    // is not mounted yet. Keep it pending until the AI surface has rendered.
    const [pendingSystemNotifications, setPendingSystemNotifications] = useState(false);
    const [pendingTaskSearch, setPendingTaskSearch] = useState<string | null>(null);
    // Keep Utilities alive after its first visit so long-running virtual-repository
    // work continues when the user briefly switches to the AI assistant.
    const [utilitiesPageVisited, setUtilitiesPageVisited] = useState(false);
    const [appsPageVisited, setAppsPageVisited] = useState(false);
    const [remoteInitialSessionTab, setRemoteInitialSessionTab] = useState<SessionTab>("background");
    const audioDevices = useAudioDevices();
    const [aiPanelMaximized, setAiPanelMaximized] = useState(false);
    const aiPanelMaximizedWindowRef = useRef(false);
    // State mirror of aiPanelMaximizedWindowRef for data-window-move-locked:
    // the ref stays the synchronous source of truth for the restore logic.
    const [aiPanelOwnsWindowMaximize, setAiPanelOwnsWindowMaximize] = useState(false);
    const aiPanelMaximizeSeqRef = useRef(0);
    const [windowMaximized, setWindowMaximized] = useState(false);
    const [windowFullscreen, setWindowFullscreen] = useState(false);
    const restoreAIPanelOwnedWindowMaximize = useCallback(() => {
        // Only undo a native maximize this panel applied. If the window was
        // already maximized, restoring the assistant must keep that size.
        if (!aiPanelMaximizedWindowRef.current) return false;
        aiPanelMaximizedWindowRef.current = false;
        setAiPanelOwnsWindowMaximize(false);
        if (!windowMaximizeRestore.restoreNormal()) {
            try {
                WindowUnmaximise();
            } catch {
                // Window state can be unavailable while closing; CSS restore still applies.
            }
        }
        setWindowMaximized(false);
        return true;
    }, []);
    useEffect(() => {
        let debounceTimer: ReturnType<typeof setTimeout> | null = null;
        let clampTimer: ReturnType<typeof setTimeout> | null = null;
        const requestClamp = () => {
            // Coalesce rapid resize clamps (monitor move / DPI); backend also
            // no-ops when geometry already matches work area.
            if (clampTimer) clearTimeout(clampTimer);
            clampTimer = setTimeout(() => {
                if (windowMaximizeRestore.shouldSkipClamp()) return;
                void callBackend(() => ClampMaximizedWindowToWorkArea()).catch(() => undefined);
            }, 80);
        };
        // Best-effort "window still fills the monitor work area" check. The
        // clamped pseudo-max frame (zoomed bit cleared, rect = work area)
        // must keep its ownership claim; a truly restored frame must not.
        // screen tracks the monitor the window sits on.
        const frameCoversWorkAreaApprox = () => {
            const slack = 8; // CSS px, covers rounding and invisible borders
            return window.outerWidth >= screen.availWidth - slack
                && window.outerHeight >= screen.availHeight - slack;
        };
        const applyWindowState = (isMax: boolean, isFs: boolean) => {
            const maximised = !!(isMax || isFs);
            setWindowMaximized(maximised);
            // Fullscreen is tracked apart from maximise: a maximised shell
            // must stay draggable (Windows restores it, then moves it, so the
            // window can be pulled onto another monitor), while real
            // fullscreen keeps data-window-move-locked armed.
            setWindowFullscreen(!!isFs);
            // A native restore that did not come through the panel's own
            // restore path (Win+Down, OS snap) leaves its ownership claim —
            // and its saved restore rect — stale. Release it so the move lock
            // clears on the now-normal window and a later panel restore does
            // not yank the window back to the old rect. The panel's own
            // restore clears the ref before unmaximising, so it never trips
            // this branch.
            //
            // A frame that still covers the work area is kept: the work-area
            // clamp can clear WS_MAXIMIZE without restoring, so IsZoomed is
            // not by itself proof the window left its maximised footprint.
            if (!maximised && aiPanelMaximizedWindowRef.current && !frameCoversWorkAreaApprox()) {
                aiPanelMaximizedWindowRef.current = false;
                setAiPanelOwnsWindowMaximize(false);
            }
            // Clamp when maximised (mount / toggle / resize / DPI).
            if (maximised) {
                requestClamp();
            }
        };
        const syncMaximized = (immediate = false) => {
            const run = () => {
                // Window state is a 3-state enum: normal | maximised | fullscreen.
                // The title bar restore button should show "restore" icon when the
                // window is in ANY non-normal state (maximised OR fullscreen).
                Promise.all([callBackend(() => WindowIsMaximised()), callBackend(() => WindowIsFullscreen())]).then(
                    ([isMax, isFs]) => applyWindowState(!!isMax, !!isFs)
                ).catch(() => undefined);
            };
            if (immediate) {
                run();
                return;
            }
            if (debounceTimer) clearTimeout(debounceTimer);
            debounceTimer = setTimeout(run, 150);
        };
        const onResize = () => syncMaximized(false);
        // Immediate sync on mount so data-maximized is correct before first paint settles
        // (startup may already be maximised on low-res displays).
        syncMaximized(true);
        window.addEventListener('resize', onResize);
        return () => {
            window.removeEventListener('resize', onResize);
            if (debounceTimer) clearTimeout(debounceTimer);
            if (clampTimer) clearTimeout(clampTimer);
        };
    }, []);
    const navTabRef = useRef(navTab);
    const botOpenEpochRef = useRef(0);
    const startupNavAppliedRef = useRef(false);
    const setNavTabNow = useCallback((tab: string) => {
        botOpenEpochRef.current = navigationEpoch(botOpenEpochRef.current, tab, navTabRef.current);
        if (tab === 'utilities' || tab === 'tools') setUtilitiesPageVisited(true);
        if (tab === 'apps') setAppsPageVisited(true);
        navTabRef.current = tab;
        setNavTab(tab);
    }, []);
    // The mini-app entry is opt-in: only an explicit true shows it.
    const showAppEntryEnabled = config?.show_app_entry === true;
    const showWorkflowEntryEnabled = config?.show_workflow_entry !== false;
    const pluginsEnabled = (config as any)?.plugins_enabled === true;
	const showUtilitiesEntryEnabled = (config as any)?.show_utilities_entry !== false;
    const showToolsEntryEnabled = (config as any)?.show_tools_entry !== false;
    useEffect(() => {
        const openAppsPanel = () => {
            if (showAppEntryEnabled) setNavTabNow('apps');
        };
        window.addEventListener('maclaw:open-apps-panel', openAppsPanel);
        return () => window.removeEventListener('maclaw:open-apps-panel', openAppsPanel);
    }, [setNavTabNow, showAppEntryEnabled]);
    useEffect(() => {
        if (!showAppEntryEnabled && navTab === 'apps') setNavTabNow('ai');
    }, [navTab, setNavTabNow, showAppEntryEnabled]);
    useEffect(() => {
        if (!showWorkflowEntryEnabled && navTab === 'workflows') setNavTabNow('ai');
    }, [navTab, setNavTabNow, showWorkflowEntryEnabled]);
    useEffect(() => {
        if (!pluginsEnabled && navTab === 'plugins') setNavTabNow('ai');
    }, [navTab, setNavTabNow, pluginsEnabled]);
	useEffect(() => {
		if (!showUtilitiesEntryEnabled && navTab === 'utilities') setNavTabNow('ai');
	}, [navTab, setNavTabNow, showUtilitiesEntryEnabled]);
	useEffect(() => {
		if (!showToolsEntryEnabled && navTab === 'tools') setNavTabNow('ai');
	}, [navTab, setNavTabNow, showToolsEntryEnabled]);
    useEffect(() => { navTabRef.current = navTab; }, [navTab]);
    const [bbsContent, setBbsContent] = useState<string>("");
    const [tutorialContent, setTutorialContent] = useState<string>("");
    const [thanksContent, setThanksContent] = useState<string>(""); // New state for thanks content
    const [showThanksModal, setShowThanksModal] = useState<boolean>(false); // New state for thanks modal
    const [refreshStatus, setRefreshStatus] = useState<string>("");
    const [lastUpdateTime, setLastUpdateTime] = useState<string>("");
    const [refreshKey, setRefreshKey] = useState<number>(0);
    const [activeTool, setActiveTool] = useState<string>("claude");
    const [taskManagementPaneWidth, setTaskManagementPaneWidth] = useState(readSavedTaskPaneWidth);
    const [isTaskManagementResizing, setIsTaskManagementResizing] = useState(false);
    // Collapse toggles for 功能栏 (nav rail) + 任务列表 (task pane): title-bar buttons,
    // Ctrl+B / Ctrl+Shift+B, divider double-click and the 工作台 nav item share this state.
    const { navRailCollapsed, taskPaneCollapsed, toggleNavRailCollapsed, toggleTaskPaneCollapsed, openTaskPane } = useSidebarCollapse(navTab);
    const taskManagementResizeStartX = useRef(0);
    const taskManagementResizeStartWidth = useRef(308);
    const taskManagementResizePointerId = useRef<number | null>(null);
    const [toolDropdownOpen, setToolDropdownOpen] = useState(false);
    const [taskContextMenu, setTaskContextMenu] = useState<TaskContextMenu>(null);
    /** Project paths with an open AI assistant tab — used to block task-list remove. */
    const [openProjectTabPaths, setOpenProjectTabPaths] = useState<string[]>([]);
    /** Stable identities for open project tabs; cloud tabs may be rebound to a new cache path. */
    const [openProjectTabIdentities, setOpenProjectTabIdentities] = useState<Array<{ projectPath: string; cloudWorkspaceId?: string }>>([]);
    /** Expert IDs with an open AI assistant tab — protects their durable task rows. */
    const [openExpertTabIDs, setOpenExpertTabIDs] = useState<string[]>([]);
    const handleOpenProjectTabsChange = useCallback((paths: string[]) => {
        setOpenProjectTabPaths(prev => {
            // Order-independent equality: tab reorder should not thrash sidebar props.
            if (prev.length === paths.length) {
                const prevSet = new Set(prev);
                if (paths.every((p) => prevSet.has(p))) {
                    return prev;
                }
            }
            return paths;
        });
    }, []);
    const handleOpenProjectTabIdentitiesChange = useCallback((identities: Array<{ projectPath: string; cloudWorkspaceId?: string }>) => {
        const next = identities
            .map((item) => ({
                projectPath: String(item?.projectPath || '').trim(),
                cloudWorkspaceId: String(item?.cloudWorkspaceId || '').trim() || undefined,
            }))
            .filter((item) => !!item.projectPath)
            .sort((a, b) => `${a.cloudWorkspaceId || ''}\0${a.projectPath}`.localeCompare(`${b.cloudWorkspaceId || ''}\0${b.projectPath}`));
        setOpenProjectTabIdentities(prev => {
            if (prev.length === next.length && prev.every((item, index) => item.projectPath === next[index].projectPath && item.cloudWorkspaceId === next[index].cloudWorkspaceId)) {
                return prev;
            }
            return next;
        });
    }, []);
    const handleOpenExpertTabsChange = useCallback((expertIDs: string[]) => {
        setOpenExpertTabIDs(prev => {
            if (prev.length === expertIDs.length) {
                const prevSet = new Set(prev);
                if (expertIDs.every(id => prevSet.has(id))) return prev;
            }
            return expertIDs;
        });
    }, []);
    /** Currently visible assistant tab's task-list identity. Null on the local AI tab. */
    const [activeAssistantTask, setActiveAssistantTask] = useState<ActiveAssistantTaskIdentity | null>(null);
    const handleActiveAssistantTaskChange = useCallback((identity: ActiveAssistantTaskIdentity | null) => {
        const next = coerceActiveAssistantTask(identity);
        setActiveAssistantTask(prev => (sameActiveAssistantTask(prev, next) ? prev : next));
    }, []);
    /** Live "executing" signal for the visible assistant tab (mirrors the header badge). */
    const [activeAssistantTaskRunning, setActiveAssistantTaskRunning] = useState(false);
    /**
     * Live "running" signal for every assistant tab with an in-flight run
     * (normalized project paths plus expert IDs). Unlike the single
     * visible-tab boolean above, this set also covers runs detached from the
     * visible tab so the sidebar can show every concurrently running task
     * under 进行中.
     */
    const [busyTaskRuns, setBusyTaskRuns] = useState<{ projectPaths: string[]; expertIds: string[] }>({ projectPaths: [], expertIds: [] });
    const handleBusyTaskRunsChange = useCallback((runs: { projectPaths: string[]; expertIds: string[] }) => {
        setBusyTaskRuns(prev => {
            const next = {
                projectPaths: Array.isArray(runs?.projectPaths) ? runs.projectPaths.filter(p => !!p) : [],
                expertIds: Array.isArray(runs?.expertIds) ? runs.expertIds.filter(id => !!id) : [],
            };
            const same = prev.projectPaths.length === next.projectPaths.length
                && prev.expertIds.length === next.expertIds.length
                && prev.projectPaths.every((p, i) => p === next.projectPaths[i])
                && prev.expertIds.every((id, i) => id === next.expertIds[i]);
            return same ? prev : next;
        });
    }, []);
    const hideTaskGuarded = useCallback(async (projectPath: string, tags?: string[], force?: boolean): Promise<boolean> => {
        // Guard against silent deletion of an open task. The sidebar's remove
        // flow passes force after the user confirms in the dialog; DeleteTask
        // then broadcasts the closed/deleted events that retire the open tab.
        const copied = isExplicitTaskCopy(tags);
        const cloudWorkspaceId = copied ? '' : cloudWorkspaceIdFromTaskFields({ project_path: projectPath, tags });
        if (!force && isProjectTabOpen(projectPath, openProjectTabPaths, cloudWorkspaceId, openProjectTabIdentities)) {
            return false;
        }
        // A copy keeps the expert tag for its icon. The shared expert transcript
        // belongs to the original row, so removing the copy must not purge it.
        const expertID = copied ? '' : expertIDFromTaskTags(tags);
        // Only the newest task of an expert owns the expert tab and its history.
        // Deleting an older task must not close that tab or drop its cache.
        const row = taskItemsRef.current.find(item => normalizeProjectSessionPath(item.project_path) === normalizeProjectSessionPath(projectPath));
        const rowTags = row?.tags && row.tags.length > 0 ? row.tags : tags;
        const liveExpertTask = !!expertID && expertTaskIsLive(
            row ? { project_path: row.project_path, tags: rowTags, created_at: row.created_at } : { project_path: projectPath, tags },
            taskItemsRef.current,
        );
        if (!force && liveExpertTask && openExpertTabIDs.includes(expertID)) {
            return false;
        }
        await DeleteTask(projectPath);
        purgeDeletedProjectTabLocalCache(projectPath);
        // Expert history is keyed by expert id, not the task workspace path.
        if (liveExpertTask) purgeDeletedExpertTabLocalCache(expertID);
        // Optimistically drop the deleted row immediately so the sidebar does
        // not wait for a full ListTasks(1000) round-trip, and bump the refresh
        // generation so an older in-flight ListTasks cannot resurrect it.
        const deletedPath = normalizeProjectSessionPath(projectPath);
        taskRefreshGenerationRef.current += 1;
        setTaskItems(prev => {
            const next = prev.filter(item => normalizeProjectSessionPath(item.project_path) !== deletedPath);
            return next.length === prev.length ? prev : next;
        });
        return true;
    }, [openExpertTabIDs, openProjectTabIdentities, openProjectTabPaths]);
    const [renamingTaskPath, setRenamingTaskPath] = useState<string | null>(null);
    const [renameValue, setRenameValue] = useState("");
    const [taskItems, setTaskItems] = useState<Array<{ id?: string; name?: string; project_path: string; working_dir?: string; execution_dir?: string; workflow_type?: string; active_workflow?: { id?: string; type?: string; phase?: string; status?: string; project_path?: string; pending_review?: boolean }; preview?: string; tags?: string[]; created_at?: string; last_activity?: string; pinned?: boolean; has_output?: boolean }>>(() => loadTaskItemsSnapshot());
    // Starts true: the mount effect below fires the first ListTasks immediately.
    const [tasksLoading, setTasksLoading] = useState(true);
    // Flips once the first ListTasks settles. The AI panel's orphan-tab
    // reconcile must wait for this: with a large memory store the first load
    // can outlast the grace window, and pruning against a not-yet-loaded
    // empty list would discard legitimate tabs.
    const [taskListLoaded, setTaskListLoaded] = useState(false);
    // Persist the authoritative list for instant startup render. The snapshot
    // initializer reads it before the first ListTasks; only save once a real
    // list has arrived so an empty cold start never clobbers it.
    useEffect(() => {
        if (!taskListLoaded) return;
        // Task refreshes can arrive in bursts (project index, task changed,
        // coding session start/end). Serializing up to 200 rows and synchronously
        // writing localStorage on every intermediate array stalls the UI thread;
        // coalesce the snapshot until the list has been quiet for a moment.
        const timer = window.setTimeout(() => saveTaskItemsSnapshot(taskItems), 250);
        return () => window.clearTimeout(timer);
    }, [taskItems, taskListLoaded]);
    // True while a cloud workspace restore is in flight from this component.
    // Kept separate from tasksLoading so local tasks stay visible while cloud
    // tasks sync in the background.
    const [cloudTasksLoading, setCloudTasksLoading] = useState(false);
    const cloudTasksLoadingGenRef = useRef(0);
    // Cancels the in-flight restore indicator (timers + state) on effect
    // cleanup, so no timer or late promise can setState after unmount.
    const cloudTasksLoadingCancelRef = useRef<(() => void) | null>(null);
    const taskItemsRef = useRef(taskItems);
    taskItemsRef.current = taskItems;
    // A ListTasks response can complete after a task was just created locally.
    // Keep a monotonically increasing generation so an older response never
    // overwrites that optimistic, durable task-management entry.
    const taskRefreshGenerationRef = useRef(0);
    const taskRefreshInFlightRef = useRef(0);
    const eventTaskRefreshTimerRef = useRef(0);
    const [status, setStatus] = useState("");
    const [activeTab, setActiveTab] = useState(0);
    const [tabStartIndex, setTabStartIndex] = useState(0);
    const [settingsTab, setSettingsTab] = useState<SettingsTabId>('general');
    // Solo settings hide the category rail only for the tab that asked: knowledge, IM, or email.
    const [settingsNavSoloTab, setSettingsNavSoloTab] = useState<SoloSettingsTab | ''>('');
    const [memoryTraceFocus, setMemoryTraceFocus] = useState<{ value: string; seq: number }>({ value: "", seq: 0 });
    const [imSubTab, setImSubTab] = useState<'qq' | 'telegram' | 'slack' | 'messenger' | 'weixin' | 'lansenger' | 'thirdparty'>('qq');
    const [qqBotStatus, setQQBotStatus] = useState<string>('disconnected');
    const [qqBotLocalMode, setQQBotLocalModeState] = useState<boolean>(true);
    const [telegramStatus, setTelegramStatus] = useState<string>('disconnected');
    const [telegramLocalMode, setTelegramLocalModeState] = useState<boolean>(true);
    const [weixinStatus, setWeixinStatus] = useState<string>('disconnected');
    const [weixinLocalMode, setWeixinLocalModeState] = useState<boolean>(true);
    const [thirdPartyGatewayStatus, setThirdPartyGatewayStatus] = useState<string>('disconnected');
    const [thirdPartyGatewayLocalMode, setThirdPartyGatewayLocalModeState] = useState<boolean>(true);
    const [lansengerStatus, setLansengerStatus] = useState<string>('disconnected');
    const [messengerStatus, setMessengerStatus] = useState<string>('disconnected');
    const [lansengerLocalMode, setLansengerLocalModeState] = useState<boolean>(true);
    const [imAuditPlatform, setIMAuditPlatform] = useState<string | null>(null);
    const [weixinQRCode, setWeixinQRCode] = useState<string>('');
    const [weixinQRLoading, setWeixinQRLoading] = useState<boolean>(false);
    const [weixinQRWaiting, setWeixinQRWaiting] = useState<boolean>(false);
    const [weixinQRError, setWeixinQRError] = useState<string>('');
    const [qqBotQRCode, setQQBotQRCode] = useState<string>('');
    const [qqBotQRLoading, setQQBotQRLoading] = useState<boolean>(false);
    const [qqBotQRWaiting, setQQBotQRWaiting] = useState<boolean>(false);
    const [qqBotQRError, setQQBotQRError] = useState<string>('');
    const [installLocation, setInstallLocation] = useState<'user' | 'project'>('user');
    const [installProject, setInstallProject] = useState<string>("");
    const [isBatchInstalling, setIsBatchInstalling] = useState(false);
    const [isMarketplaceInstalling, setIsMarketplaceInstalling] = useState(false);
    const [isLoading, setIsLoading] = useState(true);
    const [isManualCheck, setIsManualCheck] = useState(false);
    /** Allows every loading-shell exit to use the same safe window transition. */
    const loadingShellCtlRef = useRef<{
        finish: (reason: string) => void;
        begin: (reason: string) => number;
        complete: (reason: string) => void;
    } | null>(null);
    // Onboarding is rendered through a portal and must not appear above the
    // compact environment-check shell. It becomes eligible only after the
    // environment-check completion path has resized the native window.
    const [mainWindowReadyForOverlays, setMainWindowReadyForOverlays] = useState(false);
    const mainWindowReadyForOverlaysRef = useRef(false);
    const [showMaclawLLMPopup, setShowMaclawLLMPopup] = useState(false);
    const [referralHandoff, setReferralHandoff] = useState<{ handoff: string; hubUrl: string } | null>(null);
    const [hubAuthRejectedPrompt, setHubAuthRejectedPrompt] = useState(false);
    const [uiZoom, setUiZoom] = useState<number>(1);
    const [uiZoomAuto, setUiZoomAuto] = useState<boolean>(true);
    const [chatFontSize, setChatFontSize] = useState<number>(14);
    const [chatFontFamily, setChatFontFamily] = useState<string>("system");
    const [codingFontFamily, setCodingFontFamily] = useState<string>("system");
    const [chatBubblesEnabled, setChatBubblesEnabled] = useState(true);
    // 开机品牌视频声音。The static pre-React splash reads the localStorage mirror.
    const [bootIntroSoundEnabled, setBootIntroSoundEnabled] = useState(true);
    // 启动界面选择（设置 → UI 设置）：新任务创建页（默认）或布宝工作台。
    const [startupView, setStartupView] = useState<string>(STARTUP_VIEW_NEW_TASK);
    // 真实配置读过之前不算数：加载壳跟环境检查走，可能先落 placeholder
    // config 就挂载面板 —— 那一刻的「默认值」不是存储的选择，别急着开
    // 新任务页（存了布宝工作台的用户会先被向导盖住恢复的会话）。
    const [startupViewResolved, setStartupViewResolved] = useState(false);
    const [previewAutoOpenEnabled, setPreviewAutoOpenEnabled] = useState(true);
    // Startup hydration reads are tagged with these counters. A user choice or a
    // config-changed payload bumps the matching counter so an earlier read cannot
    // overwrite that newer value. The config-load retry closes the loading shell
    // without waiting for GetChatFont*, and a SaveConfig lock can hold the read
    // past the click.
    const assistantFontEpochRef = useRef({ size: 0, chat: 0, coding: 0 });
    // Face last applied to the transcript. An omitted family on a snapshot is
    // the stored default; this says whether that default would change the screen.
    const assistantFontShownRef = useRef({ chat: "system", coding: "system" });
    // Size the slider has shown but whose save echo has not been accepted yet.
    // A full config snapshot still carries the previous size and must not move the thumb.
    const chatFontSizeDraftRef = useRef<number | null>(null);
    const chatFontFamilyDraftRef = useRef<string | null>(null);
    const codingFontFamilyDraftRef = useRef<string | null>(null);
    const chatBubblesEpochRef = useRef(0);
    const chatBubblesDraftRef = useRef<boolean | null>(null);
    const previewAutoOpenEpochRef = useRef(0);
    const previewAutoOpenDraftRef = useRef<boolean | null>(null);
    const bootIntroSoundEpochRef = useRef(0);
    const bootIntroSoundDraftRef = useRef<boolean | null>(null);
    const startupViewEpochRef = useRef(0);
    const startupViewDraftRef = useRef<string | null>(null);
    const selectChatFontSize = useCallback((value: number | ((current: number) => number)) => {
        assistantFontEpochRef.current.size += 1;
        setChatFontSize(value);
    }, []);
    const selectChatFontFamily = useCallback((fontId: string) => {
        assistantFontEpochRef.current.chat += 1;
        assistantFontShownRef.current.chat = fontId;
        setChatFontFamily(fontId);
    }, []);
    const selectCodingFontFamily = useCallback((fontId: string) => {
        assistantFontEpochRef.current.coding += 1;
        assistantFontShownRef.current.coding = fontId;
        setCodingFontFamily(fontId);
    }, []);
    const selectChatBubblesEnabled = useCallback((enabled: boolean) => {
        chatBubblesEpochRef.current += 1;
        setChatBubblesEnabled(enabled);
    }, []);
    const selectBootIntroSoundEnabled = useCallback((enabled: boolean) => {
        bootIntroSoundEpochRef.current += 1;
        setBootIntroSoundEnabled(enabled);
    }, []);
    const selectStartupView = useCallback((view: string) => {
        startupViewEpochRef.current += 1;
        setStartupView(normalizeStartupView(view));
    }, []);
    // Every write of the preview-auto-open switch also moves the module gate
    // the code-preview event handler reads, so a flip takes effect without a
    // remount even while the settings page keeps the panel mounted.
    const applyPreviewAutoOpenEnabled = useCallback((enabled: boolean) => {
        notePreviewAutoOpenGate(enabled);
        setPreviewAutoOpenEnabled(enabled);
    }, []);
    const selectPreviewAutoOpenEnabled = useCallback((enabled: boolean) => {
        previewAutoOpenEpochRef.current += 1;
        applyPreviewAutoOpenEnabled(enabled);
    }, [applyPreviewAutoOpenEnabled]);
    const [pendingVEOpen, setPendingVEOpen] = useState<VirtualEmployeeEntry | null>(null);
    const [pendingHistoryDiscussionOpen, setPendingHistoryDiscussionOpen] = useState<HistoryDiscussionSummary | null>(null);
    const [pendingProjectTabOpen, setPendingProjectTabOpen] = useState<CodingTaskLaunch | null>(null);
    // Project-tab opens are a one-slot handoff to the assistant panel. Queue all
    // producers so a skill run cannot be overwritten by an unrelated task event.
    const [projectTabOpenQueue, setProjectTabOpenQueue] = useState<CodingTaskLaunch[]>([]);
    const [pendingExpertOpen, setPendingExpertOpen] = useState<PendingExpertOpen | null>(null);
    // Expert opens are a one-slot handoff. Queue them so two scheduled expert
    // tasks due in the same minute cannot drop the first prompt.
    const [expertOpenQueue, setExpertOpenQueue] = useState<PendingExpertOpen[]>([]);
    const enqueueExpertOpen = useCallback((next: PendingExpertOpen) => {
        setExpertOpenQueue(queue => [...queue, next]);
    }, []);
    useEffect(() => {
        if (pendingExpertOpen || expertOpenQueue.length === 0) return;
        setPendingExpertOpen(expertOpenQueue[0]);
        setExpertOpenQueue(([, ...rest]) => rest);
    }, [pendingExpertOpen, expertOpenQueue]);
    const [skillRunQueue, setSkillRunQueue] = useState<string[]>([]);
    const [skillRunLaunchInFlight, setSkillRunLaunchInFlight] = useState(false);
    const skillRunPendingRef = useRef<{ launchId: string; skillName: string; projectPath: string } | null>(null);
    const skillRunLaunchInFlightRef = useRef(false);
    // Agent-guided workflows also create isolated assistant tasks. Keep their
    // launch queue separate from one-step runs so a double-click does not
    // create duplicate Book-PDF tasks, while different requested workflows
    // still open deterministically one at a time.
    const [agentWorkflowLaunchQueue, setAgentWorkflowLaunchQueue] = useState<string[]>([]);
    const [agentWorkflowLaunchInFlight, setAgentWorkflowLaunchInFlight] = useState(false);
    const agentWorkflowPendingRef = useRef<{ launchId: string; skillName: string; projectPath: string } | null>(null);
    const agentWorkflowLaunchInFlightRef = useRef(false);
    const skillRunLaunchSequenceRef = useRef(0);

    const enqueueProjectTabOpen = useCallback((launch: CodingTaskLaunch) => {
        setProjectTabOpenQueue(queue => [...queue, launch]);
    }, []);

    useEffect(() => {
        if (pendingProjectTabOpen || projectTabOpenQueue.length === 0) return;
        setPendingProjectTabOpen(projectTabOpenQueue[0]);
        setProjectTabOpenQueue(([, ...queue]) => queue);
    }, [pendingProjectTabOpen, projectTabOpenQueue]);

    const finishSkillRunLaunch = useCallback(() => {
        if (!skillRunLaunchInFlightRef.current) return;
        skillRunLaunchInFlightRef.current = false;
        setSkillRunLaunchInFlight(false);
        setSkillRunQueue(([, ...queue]) => queue);
    }, []);

    const finishAgentWorkflowLaunch = useCallback(() => {
        if (!agentWorkflowLaunchInFlightRef.current) return;
        agentWorkflowLaunchInFlightRef.current = false;
        setAgentWorkflowLaunchInFlight(false);
        setAgentWorkflowLaunchQueue(([, ...queue]) => queue);
    }, []);

    useEffect(() => {
        const runSkill = (e: Event) => {
            const name = String((e as CustomEvent).detail?.name || '').trim();
            if (!name) return;
            // Move to the assistant immediately while its isolated task/tab is
            // being created; never silently discard a user-initiated run.
            setNavTabNow('ai');
            setSkillRunQueue(queue => [...queue, name]);
        };
        window.addEventListener('maclaw:run-skill', runSkill);
        return () => window.removeEventListener('maclaw:run-skill', runSkill);
    }, [setNavTabNow]);

    useEffect(() => {
        const startAgentGuidedWorkflow = (e: Event) => {
            const name = String((e as CustomEvent).detail?.name || '').trim();
            if (!name) return;
            // Unlike maclaw:run-skill, this never invokes the GUI runner. The
            // assistant receives the workflow as context and can carry out its
            // research/confirmation/sub-agent stages interactively.
            setNavTabNow('ai');
            setAgentWorkflowLaunchQueue(queue => queue.includes(name) ? queue : [...queue, name]);
        };
        window.addEventListener('maclaw:start-agent-guided-workflow', startAgentGuidedWorkflow);
        return () => window.removeEventListener('maclaw:start-agent-guided-workflow', startAgentGuidedWorkflow);
    }, [setNavTabNow]);

    useEffect(() => {
        if (agentWorkflowLaunchInFlight || agentWorkflowPendingRef.current || agentWorkflowLaunchQueue.length === 0) return;
        const skillName = agentWorkflowLaunchQueue[0];
        const launchId = `agent-workflow-${++skillRunLaunchSequenceRef.current}`;
        agentWorkflowLaunchInFlightRef.current = true;
        setAgentWorkflowLaunchInFlight(true);

        void callBackend(() => CreateTask(`Agent workflow: ${skillName}`, ''))
                .then((created) => {
                    if (!created?.project_path) {
                        throw new Error('agent-guided workflow task was not created');
                    }
                    agentWorkflowPendingRef.current = { launchId, skillName, projectPath: created.project_path };
                    enqueueProjectTabOpen({
                        launchId,
                        projectPath: created.project_path,
                        taskTitle: created.name || `Agent workflow: ${skillName}`,
                        initialMessage: `Use the installed agent-guided workflow ${JSON.stringify(skillName)} for my request. First inspect its instructions with manage_skill(action="info", name=${JSON.stringify(skillName)}), then follow that workflow. Start by asking me for the topic, audience, and any requirements; do not call the one-step GUI Skill Runner for this workflow.`,
                        autoSend: true,
                        prepareMode: 'new-agent',
                    });
                })
                .catch((error) => {
                    console.error('[skills] failed to open agent-guided workflow task', { skillName, error });
                    finishAgentWorkflowLaunch();
                })
                .catch(() => {});
    }, [agentWorkflowLaunchInFlight, agentWorkflowLaunchQueue, enqueueProjectTabOpen, finishAgentWorkflowLaunch]);

    useEffect(() => {
        if (skillRunLaunchInFlight || skillRunPendingRef.current || skillRunQueue.length === 0) return;
        const skillName = skillRunQueue[0];
        const launchId = `skill-run-${++skillRunLaunchSequenceRef.current}`;
        skillRunLaunchInFlightRef.current = true;
        setSkillRunLaunchInFlight(true);

        // A skill run gets an isolated, project-backed assistant tab. Process
        // requests one at a time, with each finished task queued for the
        // assistant's single-slot handoff.
        void callBackend(() => CreateTask(`Run skill: ${skillName}`, ''))
            .then((created) => {
                if (!created?.project_path) {
                    throw new Error('skill run task was not created');
                }
                skillRunPendingRef.current = { launchId, skillName, projectPath: created.project_path };
                enqueueProjectTabOpen({
                    launchId,
                    projectPath: created.project_path,
                    taskTitle: created.name || `Run skill: ${skillName}`,
                    // Preserve the skill name as one literal argument even if
                    // a third-party package uses quotes or backslashes in it.
                    initialMessage: `run skill ${JSON.stringify(skillName)}`,
                    autoSend: true,
                    prepareMode: 'new-agent',
                });
            })
            .catch((error) => {
                console.error('[skills] failed to open a dedicated skill-run tab', { skillName, error });
                finishSkillRunLaunch();
            })
            .catch(() => {});
    }, [enqueueProjectTabOpen, finishSkillRunLaunch, skillRunLaunchInFlight, skillRunQueue]);

    const handlePendingProjectTabOpenHandled = useCallback((result: { outcome: "opened" | "rejected"; launchId?: string }) => {
        setPendingProjectTabOpen(null);
        const pendingAgentWorkflow = agentWorkflowPendingRef.current;
        if (pendingAgentWorkflow && result.launchId === pendingAgentWorkflow.launchId) {
            agentWorkflowPendingRef.current = null;
            if (result.outcome === "rejected") {
                // A rejected tab has no route back to this task, so do not leave
                // an inaccessible agent-workflow task in Task Management.
                void callBackend(() => HideTask(pendingAgentWorkflow.projectPath)).catch((error) => {
                    console.warn('[skills] failed to hide rejected agent-workflow task', { skillName: pendingAgentWorkflow.skillName, projectPath: pendingAgentWorkflow.projectPath, error });
                });
            }
            finishAgentWorkflowLaunch();
        }
        const pendingSkillRun = skillRunPendingRef.current;
        // Only the receipt for this exact skill request may advance the skill
        // queue. A normal task can be handled while a skill task waits its turn.
        if (!pendingSkillRun || result.launchId !== pendingSkillRun.launchId) return;
        skillRunPendingRef.current = null;
        if (result.outcome === "rejected") {
            console.warn('[skills] dedicated skill-run tab was not opened', { skillName: pendingSkillRun.skillName });
            // The task has no tab when creation is rejected (for example at the
            // tab limit), so do not leave an inaccessible task row behind.
            void callBackend(() => HideTask(pendingSkillRun.projectPath)).catch((error) => {
                console.warn('[skills] failed to hide rejected skill-run task', { projectPath: pendingSkillRun.projectPath, error });
            });
        }
        finishSkillRunLaunch();
    }, [finishAgentWorkflowLaunch, finishSkillRunLaunch]);

    // Onboarding is a portal rendered outside #App. Route every request
    // through this guard so it cannot appear while the compact environment
    // check shell is still the visible application surface.
    const onboardingRequestedRef = useRef(false);
    const requestOnboarding = useCallback(() => {
        if (mainWindowReadyForOverlaysRef.current) {
            // The request has been shown. Leave it clear so a later environment
            // check, which drops and restores overlay readiness, cannot open
            // the wizard again after the user finished or dismissed it.
            onboardingRequestedRef.current = false;
            setShowMaclawLLMPopup(true);
            return;
        }
        onboardingRequestedRef.current = true;
    }, []);

    useEffect(() => {
        if (!mainWindowReadyForOverlays || !onboardingRequestedRef.current) return;
        onboardingRequestedRef.current = false;
        setShowMaclawLLMPopup(true);
    }, [mainWindowReadyForOverlays]);

    useEffect(() => {
        const applyHandoff = (payload: any) => {
            const handoff = String(payload?.handoff || payload?.Handoff || "").trim();
            const hubUrl = String(payload?.hub_url || payload?.HubURL || "").trim();
            if (!handoff || !hubUrl) return;
            setReferralHandoff({ handoff, hubUrl });
            requestOnboarding();
        };
        const unsubscribe = safeEventsOn("referral-handoff", (payload: any) => {
            applyHandoff(payload);
        });
        void callBackend(() => ConsumeReferralHandoff()).then(applyHandoff).catch(() => {});
        return () => { if (typeof unsubscribe === "function") unsubscribe(); };
    }, [requestOnboarding]);

    const [creditGiftLaunch, setCreditGiftLaunch] = useState<{ code: string; seq: number }>({ code: '', seq: 0 });
    // Increments on every provider-management deep link (agent model menu "add
    // custom model", bot model settings "添加服务商") so the LLM settings panel
    // auto-opens provider management (0 = no pending request).
    const [llmProviderDialogAutoOpenSeq, setLLMProviderDialogAutoOpenSeq] = useState(0);
    const [petStoreAutoOpenSeq, setPetStoreAutoOpenSeq] = useState(0);
    useEffect(() => {
        const applyGift = (payload: any) => {
            const code = String(payload?.code || payload?.Code || '').trim();
            if (!code) return;
            // The same code has to be a new value. A second click of one link
            // otherwise never reaches the claim form.
            setCreditGiftLaunch((current) => ({ code, seq: current.seq + 1 }));
            setNavTabNow('settings');
            setSettingsNavSoloTab('');
            setSettingsTab('tokenBank');
        };
        const unsubscribe = safeEventsOn(EVENT_TOKEN_BANK_CREDIT, applyGift);
        void callBackend(() => ConsumeCreditGiftHandoff()).then(applyGift).catch(() => {});
        return () => { if (typeof unsubscribe === "function") unsubscribe(); };
    }, [setNavTabNow]);

    useEffect(() => {
        if (navTab !== 'tokenbank') return;
        setNavTabNow('settings');
        setSettingsNavSoloTab('');
        setSettingsTab('tokenBank');
    }, [navTab, setNavTabNow]);

    const [cloudShareJoinURL, setCloudShareJoinURL] = useState('');
    useEffect(() => {
        const applySharePassword = (payload: any) => {
            const url = String(payload?.url || payload?.URL || "").trim();
            if (url) setCloudShareJoinURL(url);
        };
        const unsubscribe = safeEventsOn(EVENT_CLOUD_WORKSPACE_SHARE_PASSWORD, applySharePassword);
        return () => { if (typeof unsubscribe === "function") unsubscribe(); };
    }, []);

    // --- Favorite Employees state ---
    const [favoriteEmployeeIds, setFavoriteEmployeeIds] = useState<string[]>([]);
    const [favoriteEmployeeNames, setFavoriteEmployeeNames] = useState<Record<string, string>>({});
    const favoriteEmployeeIdsRef = useRef<string[]>([]);
    const favoriteEmployeeNamesRef = useRef<Record<string, string>>({});
    const [veList, setVeList] = useState<VirtualEmployeeEntry[]>([]);
    const veEventProfileOverridesRef = useRef<Map<string, { employee: VirtualEmployeeEventPatch; expiresAt: number }>>(new Map());
    const [digitalEmployeeFeatureStatus, setDigitalEmployeeFeatureStatus] = useState<any>({ visible: false, actual_count: 0 });
    const digitalEmployeeStatusInFlightRef = useRef<Promise<void> | null>(null);
    const digitalEmployeeStatusRefreshAgainRef = useRef(false);
    const digitalEmployeeStatusGenerationRef = useRef(0);
    const [showFavReplacePicker, setShowFavReplacePicker] = useState<{ ve: VirtualEmployeeEntry } | null>(null);

    // Load favorite employees from config
    useEffect(() => {
        setFavoriteEmployeeIds(normalizeFavoriteEmployeeIds(config?.favorite_employees));
    }, [config?.favorite_employees]);
    useEffect(() => { favoriteEmployeeIdsRef.current = favoriteEmployeeIds; }, [favoriteEmployeeIds]);

    useEffect(() => {
        setFavoriteEmployeeNames(normalizeFavoriteEmployeeNames((config as any)?.favorite_employee_names));
    }, [(config as any)?.favorite_employee_names]);
    useEffect(() => { favoriteEmployeeNamesRef.current = favoriteEmployeeNames; }, [favoriteEmployeeNames]);

    // Fetch VE list for sidebar favorites resolution
    useEffect(() => {
        if (!config?.remote_hub_url || !config?.remote_machine_id) {
            veEventProfileOverridesRef.current.clear();
            setVeList([]);
            return;
        }
        veEventProfileOverridesRef.current.clear();
        let cancelled = false;
        let pollTimer: ReturnType<typeof setTimeout> | undefined;
        let eventThrottleTimer: ReturnType<typeof setTimeout> | undefined;
        let pendingEventRefresh = false;
        let consecutiveFailures = 0;
        let skipNextPoll = false;
        let fetchInFlight: Promise<void> | undefined;
        let fetchAfterInFlight = false;
        let requestSeq = 0;
        const scheduleNextPoll = () => {
            if (cancelled) return;
            if (pollTimer) clearTimeout(pollTimer);
            const failureMultiplier = Math.max(1, 2 ** Math.min(consecutiveFailures, 3));
            const delay = Math.min(VE_SIDEBAR_LIST_POLL_MAX_MS, VE_SIDEBAR_LIST_POLL_BASE_MS * failureMultiplier);
            const jitter = Math.floor(Math.random() * VE_SIDEBAR_LIST_POLL_JITTER_MS);
            pollTimer = setTimeout(() => {
                pollTimer = undefined;
                if (skipNextPoll) {
                    skipNextPoll = false;
                    scheduleNextPoll();
                    return;
                }
                fetchVeList().finally(scheduleNextPoll);
            }, delay + jitter);
        };
        const fetchVeList = () => {
            if (fetchInFlight) {
                fetchAfterInFlight = true;
                return fetchInFlight;
            }
            const seq = requestSeq + 1;
            requestSeq = seq;
            fetchInFlight = (async () => {
                const mod = await getWailsAppModule();
                if (cancelled || seq !== requestSeq) return;
                if ((mod as any).ListVirtualEmployees) {
                    const list: VirtualEmployeeEntry[] = await (mod as any).ListVirtualEmployees();
                    if (!cancelled && seq === requestSeq) {
                        if (!Array.isArray(list)) {
                            throw new Error("ListVirtualEmployees returned a non-array response");
                        }
                        consecutiveFailures = 0;
                        setVeList(applyVirtualEmployeeOverrides(filterOnlineVirtualEmployees(list), veEventProfileOverridesRef.current));
                    }
                }
            })().catch(() => {
                if (!cancelled && seq === requestSeq) consecutiveFailures += 1;
            }).finally(() => {
                fetchInFlight = undefined;
                if (!cancelled && fetchAfterInFlight) {
                    fetchAfterInFlight = false;
                    void fetchVeList();
                }
            });
            return fetchInFlight;
        };
        const requestEventRefresh = () => {
            if (cancelled) return;
            if (eventThrottleTimer) {
                pendingEventRefresh = true;
                return;
            }
            skipNextPoll = true;
            void fetchVeList();
            eventThrottleTimer = setTimeout(() => {
                eventThrottleTimer = undefined;
                if (pendingEventRefresh) {
                    pendingEventRefresh = false;
                    skipNextPoll = true;
                    void fetchVeList();
                }
            }, VE_SIDEBAR_LIST_EVENT_THROTTLE_MS);
        };
        const applyVEEvent = (eventData: any) => {
            if (cancelled) return;
            const employee = virtualEmployeeFromEventPayload(eventData);
            if (employee) {
                const key = virtualEmployeeOverrideKey(employee);
                if (key) veEventProfileOverridesRef.current.set(key, { employee, expiresAt: Date.now() + VE_EVENT_PROFILE_OVERRIDE_TTL_MS });
                setVeList(prev => mergeVirtualEmployeeList(prev, employee));
            }
            requestEventRefresh();
        };
        fetchVeList().finally(scheduleNextPoll);
        // Refresh on VE status changes
        const unsub1 = safeEventsOn("ve:list_update", applyVEEvent);
        const unsub2 = safeEventsOn("ve:status_change", applyVEEvent);
        return () => {
            cancelled = true;
            if (pollTimer) clearTimeout(pollTimer);
            if (eventThrottleTimer) clearTimeout(eventThrottleTimer);
            if (typeof unsub1 === "function") unsub1(); else safeEventsOff("ve:list_update");
            if (typeof unsub2 === "function") unsub2(); else safeEventsOff("ve:status_change");
        };
    }, [config?.remote_hub_url, config?.remote_machine_id]);

    const refreshDigitalEmployeeFeatureStatus = useCallback(() => {
        if (digitalEmployeeStatusInFlightRef.current) {
            digitalEmployeeStatusRefreshAgainRef.current = true;
            return digitalEmployeeStatusInFlightRef.current;
        }
        const generation = digitalEmployeeStatusGenerationRef.current;
        const request = fetchDigitalEmployeeFeatureStatus()
            .then((status) => {
                if (digitalEmployeeStatusGenerationRef.current === generation) {
                    setDigitalEmployeeFeatureStatus(status);
                }
            })
            .finally(() => {
                digitalEmployeeStatusInFlightRef.current = null;
                if (digitalEmployeeStatusRefreshAgainRef.current) {
                    digitalEmployeeStatusRefreshAgainRef.current = false;
                    void refreshDigitalEmployeeFeatureStatus();
                }
            });
        digitalEmployeeStatusInFlightRef.current = request;
        return request;
    }, []);

    useEffect(() => {
        digitalEmployeeStatusGenerationRef.current += 1;
        const refresh = () => {
            refreshDigitalEmployeeFeatureStatus()
                .then(() => undefined)
                .catch(() => undefined);
        };
        refresh();
        const subscriptions = [
            ["digital-employee-authorization-changed", safeEventsOn("digital-employee-authorization-changed", refresh)] as const,
            ["ve:status_change", safeEventsOn("ve:status_change", refresh)] as const,
            ["ve:list_update", safeEventsOn("ve:list_update", refresh)] as const,
            ["ve:approved", safeEventsOn("ve:approved", refresh)] as const,
            ["ve:rejected", safeEventsOn("ve:rejected", refresh)] as const,
            ["ve:disabled", safeEventsOn("ve:disabled", refresh)] as const,
        ];
        return () => {
            subscriptions.forEach(([name, unsubscribe]) => {
                if (typeof unsubscribe === "function") unsubscribe();
                else safeEventsOff(name);
            });
        };
    }, [config?.remote_hub_url, config?.remote_machine_id, refreshDigitalEmployeeFeatureStatus]);

    useEffect(() => {
        let cancelled = false;
        let timer: number | undefined;
        const expiresAt = digitalEmployeeFeatureStatus?.authorization?.expires_at;
        const schedule = () => {
            if (!expiresAt) return;
            const expiresAtMs = new Date(expiresAt).getTime();
            if (!Number.isFinite(expiresAtMs)) return;
            const remainingMs = expiresAtMs - Date.now();
            if (remainingMs <= 0) {
                void refreshDigitalEmployeeFeatureStatus();
                return;
            }
            timer = window.setTimeout(() => {
                if (cancelled) return;
                if (new Date(expiresAt).getTime() <= Date.now()) {
                    void refreshDigitalEmployeeFeatureStatus();
                } else {
                    schedule();
                }
            }, Math.min(remainingMs + 1000, 60 * 60 * 1000));
        };
        schedule();
        return () => {
            cancelled = true;
            if (timer !== undefined) window.clearTimeout(timer);
        };
    }, [digitalEmployeeFeatureStatus?.authorization?.expires_at, refreshDigitalEmployeeFeatureStatus]);

    // Settings still require usable authorization, but the main navigation should stay available
    // when Hub configuration, cached employees, or favorites already prove the feature is reachable.
    const digitalEmployeeAuthorizationUsable = isDigitalEmployeeAuthorizationUsable(digitalEmployeeFeatureStatus?.authorization);
    const hasDigitalEmployeeHubConfig = Boolean(config?.remote_hub_url && config?.remote_machine_id);
    const veNavigationAvailable = shouldShowDigitalEmployeeFeatureTabs(digitalEmployeeFeatureStatus, Date.now(), veList)
        || digitalEmployeeAuthorizationUsable
        || hasDigitalEmployeeHubConfig
        || veList.length > 0
        || favoriteEmployeeIds.length > 0;
    const veAuthorized = veNavigationAvailable;
    const veSettingsAuthorized = digitalEmployeeAuthorizationUsable;
    // Desktop-bot grant from the rail poll (useSidebarHubAccess); gates the
    // taskbar bot-task badge and bot-task polling.
    const botAccessEnabled = useBotAccessEnabled();
    // 云端 Agent settings tab follows the Hub tenant switch. The shared store
    // polls on its own, so the tab stays correct even while the task pane is
    // collapsed or this session never mounted the workbench sidebar.
    const cloudAgentsEnabled = useCloudAgentsEnabled();
    // Shared visibility gates for every settings-tab resolution below.
    const settingsTabVisibility = useMemo<SettingsTabVisibility>(
        () => ({
            hideVirtualEmployee: !veNavigationAvailable,
            hideCloudAgent: !cloudAgentsEnabled,
        }),
        [veNavigationAvailable, cloudAgentsEnabled],
    );
    // Sync setState only — startTransition deferred paint and caused intermittent blank settings.
    const selectSettingsTab = useCallback((tab: SettingsTabId) => {
        setSettingsNavSoloTab('');
        setSettingsTab(resolveSettingsTabId(tab, settingsTabVisibility));
    }, [settingsTabVisibility]);
    const patchConfigFieldsForSettings = useCallback(
        (patch: Record<string, any>) => callBackend(() => PatchConfigFields(patch)),
        [],
    );
    const handleSettingsLLMStatusChange = useCallback((online: boolean, configured: boolean) => {
        setMaclawLLMOnline(online);
        setMaclawLLMConfigured(configured);
    }, []);
    useEffect(() => {
        const openSettings = (e: Event) => {
            const detail = (e as CustomEvent<Partial<OpenSettingsDetail>>).detail;
            const tab = resolveSettingsTabId(detail?.tab, settingsTabVisibility);
            setNavTabNow('settings');
            selectSettingsTab(tab);
            setSettingsNavSoloTab(grantSolo(tab, detail?.hideSettingsNav === true));
            if (detail?.autoOpenProviderDialog === true) {
                setLLMProviderDialogAutoOpenSeq(seq => seq + 1);
            }
            if (detail?.autoOpenPetStore === true) {
                setPetStoreAutoOpenSeq(seq => seq + 1);
            }
        };
        window.addEventListener(OPEN_SETTINGS_EVENT, openSettings);
        return () => window.removeEventListener(OPEN_SETTINGS_EVENT, openSettings);
    }, [setNavTabNow, selectSettingsTab, settingsTabVisibility]);
    useEffect(() => {
        if (navTab === 'settings' && settingsNavSoloTab === settingsTab) return;
        if (settingsNavSoloTab !== '') setSettingsNavSoloTab('');
    }, [navTab, settingsTab, settingsNavSoloTab]);
    const openMISDataSettings = useCallback(() => {
        setNavTabNow('settings');
        selectSettingsTab('misData');
    }, [setNavTabNow, selectSettingsTab]);
    useEffect(() => {
        if (veAuthorized) return;
        setPendingVEOpen(null);
        setPendingHistoryDiscussionOpen(null);
    }, [veAuthorized]);

    const residentEmployeeAliasSet = useMemo(() => {
        const aliases = new Set<string>();
        veList.filter(ve => ve.resident).forEach(ve => {
            residentVirtualEmployeeAliases(ve).forEach(alias => {
                const normalized = String(alias || '').trim();
                if (normalized) aliases.add(normalized);
            });
        });
        return aliases;
    }, [veList]);

    const userFavoriteEmployeeIds = useMemo(() => {
        return favoriteEmployeeIds.filter(id => !favoriteEmployeeIDInAliasSet(id, residentEmployeeAliasSet));
    }, [favoriteEmployeeIds, residentEmployeeAliasSet]);

    // Resolve favorite IDs to display slots
    const favoriteEmployeeSlots = useMemo(() => {
        const residentVE = veList.find(ve => {
            if (!ve.resident || !isVirtualEmployeeOnline(ve)) return false;
            if (isOwnVirtualEmployeeId(ve.id, config?.remote_machine_id) || isOwnVirtualEmployeeId(ve.machine_id || '', config?.remote_machine_id)) return false;
            return true;
        });
        const residentSlots = residentVE ? (() => {
            const participantId = String(residentVE.machine_id || residentVE.id || '').trim();
            if (!participantId) return [];
            const customName = favoriteEmployeeNames[participantId] || favoriteEmployeeNames[residentVE.id] || (residentVE.machine_id ? favoriteEmployeeNames[residentVE.machine_id] : '');
            return [{ veId: participantId, name: customName || residentVE.name || participantId.slice(0, 6), online: true, skillDescription: residentVE.skill_description || '', avatarDataURL: residentVE.avatar_data_url || '', resident: true, accessPolicy: residentVE.access_policy || '', registeredAt: residentVE.registered_at || '', machineId: residentVE.machine_id || '', allowedDepartments: residentVE.whitelist || [] }];
        })() : [];
        const userSlots = userFavoriteEmployeeIds.flatMap(id => {
            if (isOwnVirtualEmployeeId(id, config?.remote_machine_id)) return [];
            const ve = veList.find(v => participantIdentityMatches(v.id, id) || participantIdentityMatches(v.machine_id, id));
            if (!ve || !isVirtualEmployeeOnline(ve)) return [];
            if (ve && (isOwnVirtualEmployeeId(ve.id, config?.remote_machine_id) || isOwnVirtualEmployeeId(ve.machine_id || '', config?.remote_machine_id))) return [];
            const participantId = String(ve?.machine_id || id).trim();
            if ([id, ve.id, ve.machine_id || '', participantId].some(alias => favoriteEmployeeIDInAliasSet(alias, residentEmployeeAliasSet))) return [];
            const customName = favoriteEmployeeNames[id] || favoriteEmployeeNames[participantId] || (ve?.id ? favoriteEmployeeNames[ve.id] : '');
            return { veId: participantId, name: customName || ve?.name || id.slice(0, 6), online: isVirtualEmployeeOnline(ve), skillDescription: ve?.skill_description || '', avatarDataURL: ve?.avatar_data_url || '', accessPolicy: ve?.access_policy || '', registeredAt: ve?.registered_at || '', machineId: ve?.machine_id || '', allowedDepartments: ve?.whitelist || [] };
        });
        return [...residentSlots, ...userSlots];
    }, [userFavoriteEmployeeIds, veList, config?.remote_machine_id, favoriteEmployeeNames, residentEmployeeAliasSet]);

    const favoriteEmployeeReplaceSlots = useMemo(() => {
        return userFavoriteEmployeeIds.map(id => {
            const ve = veList.find(v => participantIdentityMatches(v.id, id) || participantIdentityMatches(v.machine_id, id));
            const participantId = String(ve?.machine_id || id).trim();
            const customName = favoriteEmployeeNames[id] || favoriteEmployeeNames[participantId] || (ve?.id ? favoriteEmployeeNames[ve.id] : '');
            return { veId: participantId || id, name: customName || ve?.name || id.slice(0, 6) };
        });
    }, [userFavoriteEmployeeIds, favoriteEmployeeNames, veList]);

    const saveFavoriteEmployeeConfig = useCallback(async (newList: string[], newNames: Record<string, string>, options?: { throwOnError?: boolean }) => {
        const normalized = normalizeFavoriteEmployeeIds(newList);
        const normalizedNames = normalizeFavoriteEmployeeNames(newNames);
        const previousIds = favoriteEmployeeIdsRef.current;
        const previousNames = favoriteEmployeeNamesRef.current;
        setFavoriteEmployeeIds(normalized);
        setFavoriteEmployeeNames(normalizedNames);
        try {
            const updated = await callBackend(() => PatchConfigFields({ favorite_employees: normalized, favorite_employee_names: normalizedNames }));
            setConfig(new corelib.AppConfig(updated));
        } catch (error) {
            if (options?.throwOnError) {
                setFavoriteEmployeeIds(previousIds);
                setFavoriteEmployeeNames(previousNames);
                throw error;
            }
        }
    }, []);

    const updateFavoriteEmployees = useCallback(async (newList: string[]) => {
        await saveFavoriteEmployeeConfig(newList, favoriteEmployeeNames);
    }, [favoriteEmployeeNames, saveFavoriteEmployeeConfig]);

    const updateFavoriteEmployeeNames = useCallback(async (newNames: Record<string, string>) => {
        await saveFavoriteEmployeeConfig(favoriteEmployeeIds, newNames, { throwOnError: true });
    }, [favoriteEmployeeIds, saveFavoriteEmployeeConfig]);

    const handleSetFavoriteEmployee = useCallback((ve: VirtualEmployeeEntry) => {
        if (ve.resident) return;
        const favoriteId = String(ve.machine_id || ve.id || '').trim();
        if (!favoriteId) return;
        if (favoriteEmployeeIds.some(id => participantIdentityMatches(id, favoriteId) || participantIdentityMatches(id, ve.id) || participantIdentityMatches(id, ve.machine_id))) return;
        // Ensure the VE is in veList so favoriteEmployeeSlots can resolve it immediately.
        // Without this, if veList hasn't loaded yet or the fetch failed, the slot would
        // show a fallback name (id.slice(0,6)) instead of the actual VE name.
        if (isVirtualEmployeeOnline(ve)) setVeList(prev => prev.some(v => v.id === ve.id || (!!v.machine_id && !!ve.machine_id && v.machine_id === ve.machine_id)) ? prev : [...prev, ve]);
        if (userFavoriteEmployeeIds.length < MAX_USER_FAVORITES) {
            updateFavoriteEmployees([...userFavoriteEmployeeIds, favoriteId]);
        } else {
            setShowFavReplacePicker({ ve });
        }
    }, [favoriteEmployeeIds, updateFavoriteEmployees, userFavoriteEmployeeIds]);

    const handleAddFavoriteEmployeeFromSettings = useCallback((veId: string) => {
        const existing = veList.find(v => participantIdentityMatches(v.id, veId) || participantIdentityMatches(v.machine_id, veId));
        handleSetFavoriteEmployee(existing || {
            id: veId,
            name: veId,
            skill_description: '',
            access_policy: 'public',
            status: 'active',
            online_status: 'online',
        });
    }, [handleSetFavoriteEmployee, veList]);

    const handleReplaceFavorite = useCallback((index: number) => {
        if (!showFavReplacePicker) return;
        if (index < 0 || index >= userFavoriteEmployeeIds.length) {
            setShowFavReplacePicker(null);
            return;
        }
        const ve = showFavReplacePicker.ve;
        if (ve.resident) {
            setShowFavReplacePicker(null);
            return;
        }
        // Ensure the VE is in veList for immediate resolution (same as handleSetFavoriteEmployee)
        if (isVirtualEmployeeOnline(ve)) setVeList(prev => prev.some(v => v.id === ve.id || (!!v.machine_id && !!ve.machine_id && v.machine_id === ve.machine_id)) ? prev : [...prev, ve]);
        const newList = [...userFavoriteEmployeeIds];
        const previousId = newList[index];
        newList[index] = String(ve.machine_id || ve.id || '').trim() || ve.id;
        const nextNames = { ...favoriteEmployeeNames };
        favoriteEmployeeAliasIds(previousId, veList).forEach(id => { delete nextNames[id]; });
        saveFavoriteEmployeeConfig(newList, nextNames);
        setShowFavReplacePicker(null);
    }, [favoriteEmployeeNames, saveFavoriteEmployeeConfig, showFavReplacePicker, userFavoriteEmployeeIds, veList]);

    const handleRemoveFavoriteEmployee = useCallback((veId: string) => {
        const target = veList.find(v => participantIdentityMatches(v.id, veId) || participantIdentityMatches(v.machine_id, veId));
        if (target?.resident) return;
        const aliases = new Set(favoriteEmployeeAliasIds(veId, veList));
        const nextIds = favoriteEmployeeIds.filter(id => !favoriteEmployeeIDInAliasSet(id, aliases));
        const nextNames = { ...favoriteEmployeeNames };
        aliases.forEach(id => { delete nextNames[id]; });
        saveFavoriteEmployeeConfig(nextIds, nextNames);
    }, [favoriteEmployeeIds, favoriteEmployeeNames, saveFavoriteEmployeeConfig, veList]);

    const handleRenameFavoriteEmployee = useCallback(async (veId: string, name: string) => {
        const nextName = name.trim();
        if (!nextName) return;
        const ve = veList.find(v => participantIdentityMatches(v.id, veId) || participantIdentityMatches(v.machine_id, veId));
        const favoriteId = favoriteEmployeeIds.find(id => participantIdentityMatches(id, veId) || participantIdentityMatches(id, ve?.id) || participantIdentityMatches(id, ve?.machine_id)) || veId;
        await updateFavoriteEmployeeNames({ ...favoriteEmployeeNames, [favoriteId]: nextName });
        setVeList(prev => prev.map(item => (
            participantIdentityMatches(item.id, veId) || participantIdentityMatches(item.machine_id, veId) || participantIdentityMatches(item.id, ve?.id) || participantIdentityMatches(item.machine_id, ve?.machine_id)
                ? { ...item, name: nextName }
                : item
        )));
    }, [favoriteEmployeeIds, favoriteEmployeeNames, updateFavoriteEmployeeNames, veList]);

    const handleReorderFavorites = useCallback((newOrder: string[]) => {
        updateFavoriteEmployees(newOrder.filter(id => !favoriteEmployeeIDInAliasSet(id, residentEmployeeAliasSet)));
    }, [residentEmployeeAliasSet, updateFavoriteEmployees]);

    const handleStartFavoriteVEConversation = useCallback((veId: string) => {
        const ve = veList.find(v => participantIdentityMatches(v.id, veId) || participantIdentityMatches(v.machine_id, veId));
        if (ve) {
            setPendingVEOpen(ve);
        } else {
            // VE not in list yet (still loading or removed): create a minimal entry and let Hub/runtime decide reachability.
            setPendingVEOpen({ id: veId, name: veId.slice(0, 8), skill_description: '', access_policy: 'public', status: 'active', online_status: 'online' });
        }
    }, [veList]);

    // Brand info from backend
    const [brandInfo, setBrandInfo] = useState<{id: string, displayName: string, displayNameCN: string, slogan: string, author: string, businessContact: string, websiteURL: string, githubURL: string, iconPath: string} | null>(null);
    const [brandInfoLoaded, setBrandInfoLoaded] = useState(false);
    const currentIcon = brandInfo?.id === 'qianxin' ? qianxinIcon : appIcon;
    const [aiThemeMode, setAIThemeMode] = useState<'light' | 'dark'>(() => {
        return readStoredAssistantThemeMode();
    });
    const [aiDarkSchemeId, setAIDarkSchemeId] = useState<AssistantDarkSchemeId>(() => {
        return readStoredAssistantDarkSchemeId();
    });
    const handleAIDarkSchemeChange = useCallback((schemeId: AssistantDarkSchemeId) => {
        setAIDarkSchemeId(schemeId);
        writeStoredAssistantDarkSchemeId(schemeId);
    }, []);
    const [aiLightSchemeId, setAILightSchemeId] = useState<AssistantLightSchemeId>(() => {
        return readStoredAssistantLightSchemeId();
    });
    const handleAILightSchemeChange = useCallback((schemeId: AssistantLightSchemeId) => {
        setAILightSchemeId(schemeId);
        writeStoredAssistantLightSchemeId(schemeId);
    }, []);
    // 布宝工作台的 Markdown（气泡、汇报正文）要一份完整 Theme：面板外的
    // useAssistantTheme 只能按存储解析，这里用 App 的实时状态算 —— 切主题
    // 工作台立刻跟着变，不用等重挂。
    const bubaoWorkbenchTheme = useMemo(() => {
        const base = aiThemeMode === 'dark'
            ? getAssistantDarkScheme(aiDarkSchemeId).assistantTheme
            : getAssistantLightScheme(aiLightSchemeId).assistantTheme;
        return Object.assign({}, base, { isDark: aiThemeMode === 'dark' });
    }, [aiThemeMode, aiDarkSchemeId, aiLightSchemeId]);
    // macOS / Windows 11: OS provides native rounded corners for the window.
    // When true, CSS border-radius/border/box-shadow on #App are removed.
    const [nativeRounded, setNativeRounded] = useState(() => {
        // Synchronous best-guess for SSR/initial render: macOS always has native
        // rounding. navigator.platform is deprecated but available synchronously.
        return /mac/i.test(navigator.platform);
    });
    // Windows 10 uses an opaque frameless WebView2 shell to prevent DWM from
    // clipping the outer pixels at scaled DPI. Do not add CSS window decoration
    // there either: it can read as a cropped frame. Linux keeps the CSS frame;
    // macOS / Windows 11 use native window corners instead.
    const [useCSSWindowCorners] = useState(() => {
        const platform = navigator.platform || '';
        return !/win|mac/i.test(platform);
    });
    // WebView2 already applies Windows display DPI. A fractional CSS transform
    // on the root can round outside its physical client rectangle at 125% / 150%
    // scaling and crop an outer edge. Native Win11 corners do not change that
    // WebView2 rasterisation boundary, so Auto stays at the native size on every
    // Windows version. Manual UI zoom remains an explicit user choice.
    const isWindowsHost = /win/i.test(navigator.platform || '');
    // The initial render does not yet know the OS build. Avoid a one-frame
    // Win10-only edge inset on Windows 11; after the native query resolves,
    // only genuine legacy Windows frameless shells receive it.
    const [nativeRoundedResolved, setNativeRoundedResolved] = useState(() => /mac/i.test(navigator.platform));
    const isLegacyWindowsFrameless = isWindowsHost && nativeRoundedResolved && !nativeRounded;
    const disableAutoUIScaleTransform = isWindowsHost;
    const disableAutoUIScaleTransformRef = useRef(disableAutoUIScaleTransform);
    disableAutoUIScaleTransformRef.current = disableAutoUIScaleTransform;
    const applyFramelessTopInset = useCallback((topInset: unknown) => {
        const insetPx = typeof topInset === 'number' && topInset > 0 ? Math.min(Math.round(topInset), 16) : 0;
        document.documentElement.style.setProperty('--dwm-top-offset', `${insetPx}px`);
    }, []);
    const refreshFramelessTopInset = useCallback(() => {
        void callBackend(() => GetFramelessTopInset())
            .then(applyFramelessTopInset)
            .catch(() => applyFramelessTopInset(0));
    }, [applyFramelessTopInset]);
    // Confirm from backend (authoritative) on mount.
    // Clear boot-time inline colours so the CSS theme token owns the opaque
    // shell; writing a literal scheme colour here can fringe at fractional DPI.
    useEffect(() => {
        let disposed = false;
        let retryTimer: ReturnType<typeof setTimeout> | undefined;
        Promise.all([
            callBackend(() => IsNativeRoundedCorners()).catch(() => null),
            callBackend(() => GetFramelessTopInset()).catch(() => 0),
        ]).then(([rounded, topInset]) => {
            if (disposed) return;
            if (rounded !== null) {
                setNativeRounded(rounded);
            }
            // Even if the native query fails, resolve the platform gate and
            // use the conservative Windows 10 safe-edge fallback.
            setNativeRoundedResolved(true);
            document.documentElement.style.backgroundColor = '';
            document.body.style.backgroundColor = '';
            // Windows DWM may reserve an invisible top frame on frameless windows.
            // CSS #App uses padding-top: var(--dwm-top-offset) to compensate.
            // Set on :root only — do not set on .app-viewport (would shadow).
            applyFramelessTopInset(topInset);
            // Wails can expose the frontend just before the main HWND is
            // discoverable. Re-read after the first compositor frame so a
            // transient 0 inset cannot persist until a later resize.
            retryTimer = setTimeout(refreshFramelessTopInset, 240);
        });
        return () => {
            disposed = true;
            if (retryTimer) clearTimeout(retryTimer);
        };
    }, [applyFramelessTopInset, refreshFramelessTopInset]);
    useEffect(() => {
        let timer: ReturnType<typeof setTimeout> | undefined;
        const refreshAfterResize = () => {
            if (timer) clearTimeout(timer);
            // Moving between monitors can change the window DPI without a
            // remount. Refresh the native metric after WebView2 settles.
            timer = setTimeout(refreshFramelessTopInset, 150);
        };
        window.addEventListener('resize', refreshAfterResize);
        return () => {
            window.removeEventListener('resize', refreshAfterResize);
            if (timer) clearTimeout(timer);
        };
    }, [refreshFramelessTopInset]);
    // When zoom is Auto, re-evaluate after display DPI / resolution changes
    // (monitor move, OS scale change, RDP, etc.). Win10 intentionally keeps
    // Auto at 100% to avoid a fractional root transform; manual UI zoom is
    // still applied exactly as selected in UI Settings.
    useEffect(() => {
        if (!uiZoomAuto) {
            return;
        }
        const applyRecommended = () => {
            const next = recommendUIScale({ disableAutoTransform: disableAutoUIScaleTransform });
            setUiZoom((prev) => (uiScaleEquals(prev, next) ? prev : next));
        };
        applyRecommended();
        if (disableAutoUIScaleTransform) {
            return;
        }
        return subscribeDisplayScaleChanges(applyRecommended);
    }, [disableAutoUIScaleTransform, uiZoomAuto]);
    // Keep the native window and web content on the same scheme token without
    // creating a transparent shell at fractional DPI.
    useEffect(() => {
        const shellPageBg = aiThemeMode === 'dark'
            ? getAssistantDarkScheme(aiDarkSchemeId).cssVars.pageBg
            : getAssistantLightScheme(aiLightSchemeId).cssVars.pageBg;
        document.documentElement.style.setProperty('--theme-page-bg', shellPageBg);
        document.body.style.setProperty('--theme-page-bg', shellPageBg);
        document.documentElement.style.backgroundColor = '';
        document.body.style.backgroundColor = '';
    }, [aiThemeMode, aiDarkSchemeId, aiLightSchemeId]);
    // The companion window is another process with its own WebView profile, so
    // it cannot see this localStorage. Publish the same choice beside config.json.
    useEffect(() => {
        publishUIAppearance({
            themeMode: aiThemeMode,
            darkSchemeId: aiDarkSchemeId,
            lightSchemeId: aiLightSchemeId,
        });
    }, [aiThemeMode, aiDarkSchemeId, aiLightSchemeId]);
    const brandDisplayTitle = brandInfo ? `${brandInfo.displayNameCN} ${brandInfo.displayName}` : '\u7801\u5361\u9f99 MaClaw';
    const brandSidebarName = brandInfo?.displayName || 'MaClaw';
    
    // MaClaw LLM online status (lobster indicator)
    const [maclawLLMOnline, setMaclawLLMOnline] = useState<boolean>(false);
    const [maclawLLMConfigured, setMaclawLLMConfigured] = useState<boolean>(false);
    // First cold-start ping. State, not a ref: a failed ping leaves `maclawLLMOnline`
    // false, and React will not re-render for that, so the gate would never run.
    const [maclawLLMStartupPing, setMaclawLLMStartupPing] = useState<{ online: boolean } | null>(null);
    const hubCheckinFlightRef = useRef(false);
    const [moaSession, setMoaSession] = useState<{
        available: boolean;
        active: boolean;
        label?: string;
        preset?: string;
        presets?: Array<{ id: string; display_name?: string; ref_count?: number; enabled?: boolean }>;
    }>({ available: false, active: false });
    const [activeExecutionProfile, setActiveExecutionProfile] = useState<AIExecutionProfile>('none');
    const [llmProfilePanelState, setLLMProfilePanelState] = useState<any>(null);
    const llmProfilePanelStateRef = useRef<any>(null);
    llmProfilePanelStateRef.current = llmProfilePanelState;
    const [quickDraftProvider, setQuickDraftProvider] = useState<{ profile: AIExecutionProfile; providerID: string } | null>(null);
    const [quickModelsLoadingForProviderID, setQuickModelsLoadingForProviderID] = useState('');
    const [quickModelMultipliersByProvider, setQuickModelMultipliersByProvider] = useState<Record<string, Record<string, number>>>({});
    const [quickFetchedModelsByProvider, setQuickFetchedModelsByProvider] = useState<Record<string, string[]>>({});
    const [quickProfileSavePending, setQuickProfileSavePending] = useState(false);
    const quickProfileSaveSeqRef = useRef(0);
    const queuedQuickSelectionRef = useRef<{ profile: AIExecutionProfile; providerID: string; model: string } | null>(null);
    const pendingCatalogApplyRef = useRef<{ profile: AIExecutionProfile; providerID: string } | null>(null);
    const commitQuickProfileSelectionRef = useRef<(profile: AIExecutionProfile, providerID: string, model: string, revisionOverride?: string) => void>(() => {});
    const quickModelFetchSeqRef = useRef(0);
    // One live catalog request per provider. A second click joins that request
    // instead of refreshing credentials twice. The latest caller token decides
    // which response is allowed to update the menu.
    const quickModelFetchesRef = useRef(new Map<string, Promise<any>>());
    const catalogTokenByProviderRef = useRef(new Map<string, number>());
    const refreshQuickProfileModelsRef = useRef<(providerID: string) => void>(() => {});
    const activeExecutionProfileRef = useRef<AIExecutionProfile>('none');
    const llmProfilePanelSeqRef = useRef(0);
    const llmProfileHealthRefreshSeqRef = useRef(0);
    const sidebarTokenUsageSeqRef = useRef(0);
    const maclawLLMFirstPingDone = useRef(false);
    const llmOnboardingGateStarted = useRef(false);
    const llmOnboardingRetryTimer = useRef<number | null>(null);
    const onboardingDoneRef = useRef(false);

    useEffect(() => {
        // activeTab 0 is Original (hidden), so configurable models start at 1.
        // We map activeTab to a 0-based index for the configurable list.
        const localActiveIndex = activeTab > 0 ? activeTab - 1 : 0;

        if (localActiveIndex < tabStartIndex) {
            setTabStartIndex(localActiveIndex);
        } else if (localActiveIndex >= tabStartIndex + 4) {
            setTabStartIndex(localActiveIndex - 3);
        }
    }, [activeTab]);

    const [showModelSettings, setShowModelSettings] = useState(false);
    const [showProxySettings, setShowProxySettings] = useState(false);

    useEffect(() => {
        if (navTab !== 'ai' && aiPanelMaximized) {
            aiPanelMaximizeSeqRef.current += 1;
            void restoreAIPanelOwnedWindowMaximize();
            setAiPanelMaximized(false);
        }
    }, [navTab, aiPanelMaximized, restoreAIPanelOwnedWindowMaximize]);

    useEffect(() => {
        if (showModelSettings && activeTab === 0) {
            setActiveTab(1);
        }
    }, [showModelSettings, activeTab]);

    // Clear fetched model list when switching provider tabs
    useEffect(() => {
        setFetchedModelList([]);
        setModelListOpen(false);
    }, [activeTab, activeTool]);

    const [showInstallSkillModal, setShowInstallSkillModal] = useState(false);
    const [selectedSkillsToInstall, setSelectedSkillsToInstall] = useState<string[]>([]);
    const installSkillConfigReady = Boolean(config);
    const installSkillTargetProjectPath = installLocation === 'project' && installProject
        ? String(config?.projects?.find((proj: any) => proj.id === installProject)?.path || "")
        : "";

    // Load skills with install status when install modal is shown or location/project changes
    useEffect(() => {
        if (showInstallSkillModal && installSkillConfigReady) {
            // Load skills with install status
            callBackend(() => ListSkillsWithInstallStatus(activeTool, installLocation, installSkillTargetProjectPath))
                .then(list => setSkills(list || []))
                .catch(err => console.error('Failed to load skills:', err));
        }
    }, [showInstallSkillModal, installLocation, installSkillTargetProjectPath, activeTool, installSkillConfigReady]);

    // Load skills when navigating to skills tab
    useEffect(() => {
        if (navTab === 'skills') {
            callBackend(() => ListSkills(activeTool))
                .then(list => setSkills(list || []))
                .catch(err => console.error('Failed to load skills:', err));
        }
    }, [navTab, activeTool]);

    const [toolStatuses, setToolStatuses] = useState<any[]>([]);
    const [envLogs, setEnvLogs] = useState<string[]>([]);
    const [showLogs, setShowLogs] = useState(false);
    const [toolRepairStatus, setToolRepairStatus] = useState<{show: boolean, toolName: string, status: 'installing' | 'success' | 'failed', message: string}>({show: false, toolName: '', status: 'installing', message: ''});
    const [onDemandInstallingTool, setOnDemandInstallingTool] = useState<string>("");  // Track which tool is being installed on-demand
    const [backgroundInstallStatus, setBackgroundInstallStatus] = useState<string>("");
    const [backgroundInstallingTool, setBackgroundInstallingTool] = useState<string>("");  // Track which tool is being installed in background
    const [selectedProjectForLaunch, setSelectedProjectForLaunch] = useState<string>("");
    const [launchProjectKeyword, setLaunchProjectKeyword] = useState<string>("");
    const [projectSearchKeyword, setProjectSearchKeyword] = useState<string>("");
    const [projectSortMode, setProjectSortMode] = useState<'default' | 'name-asc' | 'name-desc' | 'path-asc' | 'path-desc'>('default');
    const [projectCurrentPage, setProjectCurrentPage] = useState<number>(1);
    const [showInstallLog, setShowInstallLog] = useState(false);
    const [showProblemReport, setShowProblemReport] = useState(false);
    const [problemKind, setProblemKind] = useState<'bug' | 'feature'>('bug');
    const [problemDescription, setProblemDescription] = useState('');
    const [problemScreenshots, setProblemScreenshots] = useState<string[]>([]);
    const [problemMarkPath, setProblemMarkPath] = useState('');
    const [problemMarkHost, setProblemMarkHost] = useState<HTMLDivElement | null>(null);
    const [problemScreenshotPreviews, setProblemScreenshotPreviews] = useState<Record<string, string>>({});
    const problemShotExportsRef = useRef(new Map<string, { current: BugReportShotExporter }>());
    const problemShotSeenRef = useRef(new Set<string>());
    // Latches after the first open. Closing must not unmount the dialog: a new
    // portal target remounts the mark editors and drops their strokes.
    const problemReportMountedRef = useRef(false);
    const problemScreenshotsRef = useRef(problemScreenshots);
    problemScreenshotsRef.current = problemScreenshots;
    const [problemBusy, setProblemBusy] = useState(false);
    const [problemMessage, setProblemMessage] = useState('');
    const [problemRetryAvailable, setProblemRetryAvailable] = useState(false);
    const [myProblemReports, setMyProblemReports] = useState<any[]>([]);
    const problemDescriptionRef = useRef<HTMLTextAreaElement | null>(null);
    const problemReportDialogRef = useRef<HTMLDivElement | null>(null);
    const problemReportReturnFocusRef = useRef<HTMLElement | null>(null);
    const problemBusyRef = useRef(problemBusy);
    problemBusyRef.current = problemBusy;
    useEffect(() => {
        let cancelled = false;
        if (problemScreenshots.length === 0) {
            setProblemScreenshotPreviews(previous => Object.keys(previous).length === 0 ? previous : {});
            return;
        }
        const activePaths = new Set(problemScreenshots);
        setProblemScreenshotPreviews(previous => {
            const keys = Object.keys(previous);
            if (keys.every(path => activePaths.has(path))) return previous;
            return Object.fromEntries(Object.entries(previous).filter(([path]) => activePaths.has(path)));
        });
        // The effect only reruns when the selected paths change. Avoid an
        // in-flight marker here: React StrictMode intentionally remounts effects
        // during development, and a cancelled first request must not suppress the
        // replacement request.
        const missing = problemScreenshots.filter(path => !problemScreenshotPreviews[path]);
        if (missing.length === 0) return;
        void Promise.all(missing.map(async path => {
            try { return [path, await BugReportScreenshotPreviewDataURL(path)] as const; }
            catch { return [path, ''] as const; }
        })).then(entries => {
            if (cancelled) return;
            setProblemScreenshotPreviews(previous => {
                const next = Object.fromEntries(Object.entries(previous).filter(([path]) => problemScreenshots.includes(path)));
                entries.forEach(([path, preview]) => { if (preview) next[path] = preview; });
                return next;
            });
        });
        return () => { cancelled = true; };
    }, [problemScreenshots]);
    useEffect(() => {
        setProblemMarkPath(current => (current && problemScreenshots.includes(current) ? current : (problemScreenshots[0] || '')));
        const live = new Set(problemScreenshots);
        for (const path of problemShotExportsRef.current.keys()) {
            if (!live.has(path)) problemShotExportsRef.current.delete(path);
        }
    }, [problemScreenshots]);
    const filterVisibleProblemReports = useCallback((items: unknown): any[] => {
        if (!Array.isArray(items)) return [];
        return items.filter((item: any) => String(item?.status || '').trim().toLowerCase() !== 'archived');
    }, []);
    const openProblemReportDialog = useCallback(() => {
        problemReportReturnFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        setProblemMessage('');
        setShowProblemReport(true);
        ListMyBugReports().then((result: any) => setMyProblemReports(filterVisibleProblemReports(result?.items))).catch(() => setMyProblemReports([]));
        HasPendingBugReportUpload().then(setProblemRetryAvailable).catch(() => setProblemRetryAvailable(false));
    }, [filterVisibleProblemReports]);
    useEffect(() => {
        const onOpen = () => openProblemReportDialog();
        window.addEventListener(EVENT_OPEN_PROBLEM_REPORT, onOpen);
        return () => window.removeEventListener(EVENT_OPEN_PROBLEM_REPORT, onOpen);
    }, [openProblemReportDialog]);
    const problemReportStatusLabel = (status: unknown) => {
        const normalized = String(status || '').trim().toLowerCase();
        const keys: Record<string, string> = {
            pending: 'problemReportStatusPending', fixed: 'problemReportStatusFixed', deferred: 'problemReportStatusDeferred',
            rejected: 'problemReportStatusRejected', archived: 'problemReportStatusArchived',
        };
        return keys[normalized] ? t(keys[normalized]) : String(status || '');
    };
    useEffect(() => {
        if (!showProblemReport) return;
        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape' && !problemBusyRef.current) {
                setShowProblemReport(false);
                return;
            }
            if (event.key !== 'Tab') return;
            const dialog = problemReportDialogRef.current;
            if (!dialog) return;
            const focusable = Array.from(dialog.querySelectorAll<HTMLElement>(
                'button:not(:disabled), input:not(:disabled), textarea:not(:disabled), select:not(:disabled), [href], [tabindex]:not([tabindex="-1"])'
            )).filter(element => element.closest('[hidden]') == null);
            if (!focusable.length) {
                event.preventDefault();
                return;
            }
            const first = focusable[0];
            const last = focusable[focusable.length - 1];
            if (event.shiftKey && document.activeElement === first) {
                event.preventDefault();
                last.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
                event.preventDefault();
                first.focus();
            }
        };
        window.addEventListener('keydown', handleKeyDown);
        const frame = window.requestAnimationFrame(() => problemDescriptionRef.current?.focus());
        return () => {
            window.cancelAnimationFrame(frame);
            window.removeEventListener('keydown', handleKeyDown);
            problemReportReturnFocusRef.current?.focus();
            problemReportReturnFocusRef.current = null;
        };
    }, [showProblemReport]);
    const isWindows = /window/i.test(navigator.userAgent);
    const [lang, setLang] = useState("en");
    useEffect(() => {
        document.documentElement.lang = htmlLang(lang);
    }, [lang]);
    const translate = useCallback((key: string) => translateKey(key, lang), [lang]);
    const formatText = useCallback((key: string, values: Record<string, string> = {}) => {
        return Object.entries(values).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, value), translate(key));
    }, [translate]);
    const localizeText = useCallback((en: string, zhHans: string, zhHant?: string) => textForLang(lang, en, zhHans, zhHant), [lang]);
    const [toastMessage, setToastMessage] = useState<string>("");
    const [showToast, setShowToast] = useState(false);
    // toastKey remounts stacked toasts to replay the fade; duration overrides .toast's baked-in 3s.
    const [toastDuration, setToastDuration] = useState(3000); const [toastKey, setToastKey] = useState(0);
    const toastTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const [sensitivePermissionRequest, setSensitivePermissionRequest] = useState<SensitivePermissionRequest | null>(null);
    const sensitivePermissionRequestRef = useRef<SensitivePermissionRequest | null>(null);
    const [sensitivePermissionQueue, setSensitivePermissionQueue] = useState<SensitivePermissionRequest[]>([]);
    const [skills, setSkills] = useState<corelib.Skill[]>([]);

    const [showAddSkillModal, setShowAddSkillModal] = useState(false);
    const [gossipAllowed, setGossipAllowed] = useState(true);
    const [showRemoteActivationModal, setShowRemoteActivationModal] = useState(false);
    const [pendingRemoteLaunchTool, setPendingRemoteLaunchTool] = useState<string>("");
    const [remoteActivationDraft, setRemoteActivationDraft] = useState({ hub_id: "", hub_url: "", hubcenter_url: "", email: "" });
    const [remoteCenterHubs, setRemoteCenterHubs] = useState<RemoteCenterHubOption[]>([]);
    const [loadingRemoteCenterHubs, setLoadingRemoteCenterHubs] = useState(false);
    const [newSkillName, setNewSkillName] = useState("");
    const [newSkillDesc, setNewSkillDesc] = useState("");
    const [newSkillType, setNewSkillType] = useState("address");
    const [newSkillValue, setNewSkillValue] = useState("");
    const [selectedSkill, setSelectedSkill] = useState<string | null>(null);
    const [skillContextMenu, setSkillContextMenu] = useState<{ x: number, y: number, visible: boolean, skillName: string | null }>({
        x: 0, y: 0, visible: false, skillName: null
    });

    const [confirmDialog, setConfirmDialog] = useState<{
        show: boolean;
        title: string;
        message: string;
        onConfirm: () => void;
        onCancel?: () => void;
        confirmText?: string;
        cancelText?: string;
    }>({
        show: false,
        title: "",
        message: "",
        onConfirm: () => { }
    });

    // Provider selector state
    const [showProviderSelector, setShowProviderSelector] = useState(false);
    const [showModelRecommend, setShowModelRecommend] = useState(false);
    const [fetchedModelList, setFetchedModelList] = useState<{id: string; name?: string}[]>([]);
    const [fetchingModelList, setFetchingModelList] = useState(false);
    const [modelListOpen, setModelListOpen] = useState(false);
    const [providerFilter, setProviderFilter] = useState<'all' | 'china' | 'global'>('all');
    const [selectedProviderForUrl, setSelectedProviderForUrl] = useState<ProviderEndpoint | null>(null);
    const [hoveredProvider, setHoveredProvider] = useState<{ provider: ProviderEndpoint, x: number, y: number } | null>(null);

    const showToastMessage = useCallback((message: string, duration: number = 3000) => {
        setToastMessage(message); setToastDuration(duration); setToastKey(key => key + 1); setShowToast(true);
        if (toastTimerRef.current) {
            clearTimeout(toastTimerRef.current);
        }
        toastTimerRef.current = setTimeout(() => {
            setShowToast(false);
            toastTimerRef.current = null;
        }, duration);
    }, []);

    useEffect(() => () => {
        if (toastTimerRef.current) {
            clearTimeout(toastTimerRef.current);
            toastTimerRef.current = null;
        }
    }, []);

    useEffect(() => {
        const unsubscribe = safeEventsOn('plugin-notification', (payload: { plugin?: string; level?: string; title?: string; text?: string }) => {
            const pluginName = String(payload?.plugin || '').trim();
            const title = String(payload?.title || '').trim();
            const text = String(payload?.text || '').trim();
            const body = [title, text].filter(Boolean).join(': ');
            if (!body) return;
            const prefix = pluginName ? `[${pluginName}] ` : '';
            const level = String(payload?.level || '').toLowerCase();
            showToastMessage(`${prefix}${body}`, level === 'error' || level === 'warning' ? 5000 : 3500);
        });
        return () => {
            if (typeof unsubscribe === 'function') unsubscribe();
            else safeEventsOff('plugin-notification');
        };
    }, [showToastMessage]);

    useEffect(() => {
        sensitivePermissionRequestRef.current = sensitivePermissionRequest;
    }, [sensitivePermissionRequest]);

    useEffect(() => {
        const unsubscribe = safeEventsOn('digital-employee-sensitive-request', (payload: SensitivePermissionRequest) => {
            const requestId = String(payload?.request_id || '').trim();
            if (!requestId) return;
            const request = { ...payload, request_id: requestId };
            const current = sensitivePermissionRequestRef.current;
            if (!current) {
                sensitivePermissionRequestRef.current = request;
                setSensitivePermissionRequest(request);
            } else if (current.request_id !== requestId) {
                setSensitivePermissionQueue(queue => queue.some(item => item.request_id === requestId) ? queue : [...queue, request]);
            }
            // Brief pet reaction for a sensitive authorization prompt. It briefly
            // overrides an in-progress speaking state; the next speaking push (≤900ms
            // throttle) reasserts itself, and the TTL drops the pet back to idle.
            emitDesktopPetState('alert', 've:sensitive-request', 1500);
            const timeoutMs = Math.max(1, Number(payload?.timeout_seconds || 60)) * 1000;
            window.setTimeout(() => {
                setSensitivePermissionRequest(current => {
                    if (current?.request_id !== requestId) return current;
                    sensitivePermissionRequestRef.current = null;
                    return null;
                });
                setSensitivePermissionQueue(queue => queue.filter(item => item.request_id !== requestId));
            }, timeoutMs);
        });
        return () => {
            if (typeof unsubscribe === 'function') unsubscribe();
            else safeEventsOff('digital-employee-sensitive-request');
        };
    }, []);

    useEffect(() => {
        if (sensitivePermissionRequest || sensitivePermissionQueue.length === 0) return;
        sensitivePermissionRequestRef.current = sensitivePermissionQueue[0];
        setSensitivePermissionRequest(sensitivePermissionQueue[0]);
        setSensitivePermissionQueue(queue => queue.slice(1));
    }, [sensitivePermissionQueue, sensitivePermissionRequest]);

    const respondSensitivePermission = useCallback(async (decision: 'allow' | 'deny') => {
        const request = sensitivePermissionRequest;
        if (!request) return;
        sensitivePermissionRequestRef.current = null;
        setSensitivePermissionRequest(null);
        setSensitivePermissionQueue(queue => queue.filter(item => item.request_id !== request.request_id));
        try {
            await callBackend(() => RespondDigitalEmployeeSensitiveRequest(request.request_id, decision));
        } catch (err: any) {
            showToastMessage(err?.message || String(err || localizeText('Failed to respond', '响应失败', '回應失敗')));
        }
    }, [sensitivePermissionRequest]);

    const handleShowThanks = async () => {
        try {
            const content = await callBackend(() => ReadThanks());
            setThanksContent(content);
            setShowThanksModal(true);
        } catch (err) {
            console.error("Failed to read thanks content:", err);
            showToastMessage(t("refreshFailed") + err, 5000);
        }
    };

    useEffect(() => {
        if (navTab !== 'about' || thanksContent.trim()) return;
        let cancelled = false;
        callBackend(() => ReadThanks())
            .then((content) => {
                if (!cancelled) setThanksContent(content || "");
            })
            .catch((err) => console.error("Failed to preload thanks content:", err));
        return () => { cancelled = true; };
    }, [navTab, thanksContent]);

    const handleDeleteSkill = async (name: string) => {
        if (name === "Claude Official Documentation Skill Package" || name === "\u8d85\u80fd\u529b\u6280\u80fd\u5305") {
            showToastMessage(t("cannotDeleteSystemSkill"));
            return;
        }

        setConfirmDialog({
            show: true,
            title: t("confirmDelete"),
            message: t("confirmDeleteSkill"),
            onConfirm: async () => {
                try {
                    const result = await callBackend(() => DeleteSkillDetailed(name, activeTool));
                    if (!result || result.state !== 'committed' || result.cleanup_status !== 'clear' || result.ok !== true) {
                        throw new Error(`delete not committed: state=${result?.state || 'unknown'} cleanup_status=${result?.cleanup_status || 'unknown'} reason=${result?.failure_reason || 'unknown'}`);
                    }
                    const list = await callBackend(() => ListSkills(activeTool));
                    setSkills(list || []);
                    if (selectedSkill === name) setSelectedSkill(null);
                    showToastMessage(t("skillDeleted"));
                    setConfirmDialog(prev => ({ ...prev, show: false }));
                } catch (err) {
                    showToastMessage(t("skillDeleteError").replace("{error}", err as string));
                }
            }
        });
    };

    const {
        showUpdateModal,
        setShowUpdateModal,
        updateResult,
        appUpdateAvailable,
        isDownloading,
        downloadProgress,
        activeDownloadSource,
        downloadError,
        setDownloadError,
        installerPath,
        isInstallingUpdate,
        setIsInstallingUpdate,
        updateDecisionPending,
        handleUpdateResultChange,
        handleOpenAppUpdate,
        handleOpenAppReleaseNotes,
        handleDismissAppUpdate,
        handleDownload,
        handleCancelDownload,
        handleInstall,
        handleRollbackRelease,
        handleDeferInstall,
        handleDeferInstallToNextStartup,
        handleIgnoreThisUpdate,
    } = useAppUpdateFlow({
        brandDisplayName: brandInfo?.displayName,
        isWindows,
        translate,
        formatText,
        showToastMessage,
    });

    const handleAIPanelMaximizeToggle = useCallback(async () => {
        if (aiPanelMaximized) {
            aiPanelMaximizeSeqRef.current += 1;
            await restoreAIPanelOwnedWindowMaximize();
            setAiPanelMaximized(false);
            return;
        }
        const maximizeSeq = ++aiPanelMaximizeSeqRef.current;
        setAiPanelMaximized(true);
        try {
            const alreadyMaximized = await callBackend(() => WindowIsMaximised());
            if (maximizeSeq !== aiPanelMaximizeSeqRef.current || navTabRef.current !== 'ai') return;
            if (alreadyMaximized) return;
            aiPanelMaximizedWindowRef.current = true;
            setAiPanelOwnsWindowMaximize(true);
            // Native maximize waits ~80ms before clamping. Await it so a fast
            // restore cannot be overwritten by the delayed maximize.
            await toggleMaximiseAndClampWorkArea();
            if (maximizeSeq !== aiPanelMaximizeSeqRef.current || navTabRef.current !== 'ai') {
                restoreAIPanelOwnedWindowMaximize();
            }
        } catch {
            restoreAIPanelOwnedWindowMaximize();
        }
    }, [aiPanelMaximized, restoreAIPanelOwnedWindowMaximize]);

    const handleWindowHide = useCallback((e: React.MouseEvent) => {
        e.preventDefault();
        e.stopPropagation();
        void callBackend(() => WindowHide());
    }, []);

    const handleWindowMaximizeToggle = useCallback((e?: React.MouseEvent) => {
        if (e) {
            e.preventDefault();
            e.stopPropagation();
        }
        // AI panel maximization may use native maximize, but never native
        // fullscreen because WebView2 IME input can fail there.
        if (aiPanelMaximized) {
            aiPanelMaximizeSeqRef.current += 1;
            void restoreAIPanelOwnedWindowMaximize();
            setAiPanelMaximized(false);
        } else {
            setWindowMaximized(m => !m); // optimistic update for instant icon feedback
            void toggleMaximiseAndClampWorkArea();
        }
    }, [aiPanelMaximized, restoreAIPanelOwnedWindowMaximize, toggleMaximiseAndClampWorkArea]);

    const taskManagementPaneWidthRef = useRef(taskManagementPaneWidth);
    taskManagementPaneWidthRef.current = taskManagementPaneWidth;

    const handleTaskManagementResizeStart = useCallback((
        e: React.MouseEvent<HTMLDivElement> | React.PointerEvent<HTMLDivElement> | number,
    ) => {
        if (typeof e === 'number') {
            setTaskManagementPaneWidth(Math.min(460, Math.max(180, e)));
            return;
        }
        e.preventDefault();
        e.stopPropagation();
        taskManagementResizeStartX.current = e.clientX;
        taskManagementResizeStartWidth.current = taskManagementPaneWidthRef.current;
        const nativeEvent = e.nativeEvent as MouseEvent & { pointerId?: number };
        taskManagementResizePointerId.current = typeof nativeEvent.pointerId === 'number' ? nativeEvent.pointerId : null;
        document.body.style.cursor = 'col-resize';
        document.body.style.userSelect = 'none';
        setIsTaskManagementResizing(true);
    }, []);

    useEffect(() => {
        if (!isTaskManagementResizing) return;
        const applyWidth = (clientX: number) => {
            const nextWidth = taskManagementResizeStartWidth.current + clientX - taskManagementResizeStartX.current;
            setTaskManagementPaneWidth(Math.min(460, Math.max(180, nextWidth)));
        };
        const handleMove = (event: MouseEvent) => {
            applyWidth(event.clientX);
        };
        const handlePointerMove = (event: PointerEvent) => {
            if (taskManagementResizePointerId.current !== null && event.pointerId !== taskManagementResizePointerId.current) return;
            event.preventDefault();
            applyWidth(event.clientX);
        };
        const handleUp = (event?: PointerEvent) => {
            if (event && taskManagementResizePointerId.current !== null && event.pointerId !== taskManagementResizePointerId.current) return;
            taskManagementResizePointerId.current = null;
            setIsTaskManagementResizing(false);
        };
        const handleMouseUp = () => handleUp();
        window.addEventListener('pointermove', handlePointerMove, { passive: false });
        window.addEventListener('pointerup', handleUp);
        window.addEventListener('pointercancel', handleUp);
        window.addEventListener('mousemove', handleMove);
        window.addEventListener('mouseup', handleMouseUp);
        return () => {
            window.removeEventListener('pointermove', handlePointerMove);
            window.removeEventListener('pointerup', handleUp);
            window.removeEventListener('pointercancel', handleUp);
            window.removeEventListener('mousemove', handleMove);
            window.removeEventListener('mouseup', handleMouseUp);
            document.body.style.cursor = '';
            document.body.style.userSelect = '';
        };
    }, [isTaskManagementResizing]);

    // Persist the pane width so the next launch reopens at the same size.
    // Skipped mid-drag: the effect would otherwise run on every pointermove.
    useEffect(() => {
        if (isTaskManagementResizing) return;
        try {
            window.localStorage.setItem(TASK_PANE_WIDTH_KEY, String(taskManagementPaneWidth));
        } catch {
            // localStorage may be unavailable in embedded/dev contexts.
        }
    }, [taskManagementPaneWidth, isTaskManagementResizing]);



    const logEndRef = useRef<HTMLTextAreaElement>(null);

    useEffect(() => {
        if (logEndRef.current) {
            logEndRef.current.scrollTop = logEndRef.current.scrollHeight;
        }
    }, [envLogs]);

    // Bumped when the user picks a language. A startup read that resolves later
    // must not publish the previous tag: that write is what the companion follows.
    const languageChoiceGen = useRef(0);
    // Set once the saved config language has been applied, so the fast startup
    // read cannot paint over it.
    const languageHydrated = useRef(false);
    useEffect(() => {
        // OS UI language (or a saved config.language) comes from Go.
        // WebView2 navigator.language is often en-US even on a Chinese desktop,
        // so it must not choose the shell language. Do not write config here.
        // This read only paints. applyInitialLanguage already published, and a
        // late SetLanguage from here would put that tag back over a choice.
        const seenLanguageChoice = languageChoiceGen.current;
        const languageReady = callBackend(() => GetCurrentLanguage())
            .then((detected) => normalizeLang(detected))
            .catch(() => "en");
        void languageReady.then((initialLang) => {
            if (languageChoiceGen.current !== seenLanguageChoice || languageHydrated.current) return;
            setLang(initialLang);
        });

        // Load brand info from backend
        callBackend(() => GetBrandInfo()).then((info: any) => {
            setBrandInfo(info);
        }).catch(() => {
            setBrandInfo(null);
        }).finally(() => {
            setBrandInfoLoaded(true);
        });

        // Environment Check Logic
        const logHandler = (msg: string) => {
            setEnvLogs(prev => (prev.length >= 500 ? [...prev.slice(-499), msg] : [...prev, msg]));
            // Only show logs panel for serious errors (installation failures, download failures)
            const lowerMsg = msg.toLowerCase();
            const isSerialError = (lowerMsg.includes("failed") || lowerMsg.includes("error")) &&
                                  (lowerMsg.includes("install") || lowerMsg.includes("download") ||
                                   lowerMsg.includes("npm") || lowerMsg.includes("node"));
            if (isSerialError) {
                setShowLogs(true);
            }
        };
        // loadingShellSeq increments when a new loading session starts (startup or
        // manual env re-check). finishLoadingShell only applies to the active seq so
        // a late timeout from the first boot cannot close a later manual check early,
        // and a permanent "finished" flag cannot block manual re-checks.
        let loadingShellSeq = 0;
        let completedWindowTransitionSeq = -1;
        let loadingSafetyTimer: number | null = null;
        const clearLoadingSafetyTimer = () => {
            if (loadingSafetyTimer != null) {
                window.clearTimeout(loadingSafetyTimer);
                loadingSafetyTimer = null;
            }
        };
        const finishLoadingShell = (reason: string, seq: number = loadingShellSeq) => {
            // Ignore stale completions from a previous loading session.
            if (seq !== loadingShellSeq) return;
            clearLoadingSafetyTimer();
            logStartupTrace('finish-loading-shell', { reason, seq });
            reportInteractiveAfterPaint(reason);
            setIsLoading(false);
            setIsManualCheck(false);
            // Avoid a second blank gate: isLoading=false with config still null
            // renders only "loadingConfig" (looks like a white screen).
            // Use an explicit empty projects array so later config.projects.* access is safe.
            setConfig((prev) => {
                if (prev) return prev;
                logStartupTrace('config-placeholder-applied', { reason, seq });
                return new corelib.AppConfig({ projects: [] });
            });
        };
        const scheduleMainWindowOverlayReadiness = (seq: number) => {
            // Onboarding is a portal outside #App. Give the workbench two paint
            // frames after the native resize has completed before admitting
            // overlays, avoiding a portal over the compact loading shell.
            window.requestAnimationFrame(() => {
                window.requestAnimationFrame(() => {
                    if (seq === loadingShellSeq) {
                        mainWindowReadyForOverlaysRef.current = true;
                        setMainWindowReadyForOverlays(true);
                    }
                });
            });
        };
        const resizeMainWindow = async () => {
            const fallbackSize = getSafeFallbackWindowSize();
            try {
                const size: any = await callBackend(() => GetAdaptiveWindowSize());
                const w = size?.width || fallbackSize.width;
                const h = size?.height || fallbackSize.height;
                await callBackend(() => ResizeWindow(w, h));
                return true;
            } catch {
                try {
                    await callBackend(() => ResizeWindow(fallbackSize.width, fallbackSize.height));
                    return true;
                } catch {
                    return false;
                }
            }
        };
        const completeWindowTransition = async (reason: string, seq: number) => {
            // The event and the safety timer can race. Complete the native
            // resize and the React loading-shell transition exactly once for
            // each startup/manual-check sequence.
            if (seq !== loadingShellSeq || completedWindowTransitionSeq === seq) return;
            completedWindowTransitionSeq = seq;
            clearLoadingSafetyTimer();
            logStartupTrace('complete-window-transition', { reason, seq });

            // The brand clip loops until the environment screen is done, but
            // a fast environment check must not cut the title short: hold the
            // splash until one complete pass was on screen. The wait gives
            // up on its own when the clip cannot play.
            if (reason !== 'user-dismiss') {
                const played = await waitForIntroFirstPass();
                logStartupTrace('intro-first-pass', { reason, seq, played });
                // A newer loading session took over while the title played.
                if (seq !== loadingShellSeq) return;
            }

            // The environment-check window must stay at its compact startup size
            // until this very moment: the native resize and the splash swap land in
            // the same tick, so the operator never watches the small splash window
            // balloon into the main geometry. Awaiting the native resize ack here
            // kept the splash on screen at full main size for up to 2.5s.
            // Closing the shell before the ack is safe, but showing a portaled
            // onboarding dialog is not safe until the resize itself completed:
            // the overlay gate below still opens only off the resize ack.
            const resizePromise = resizeMainWindow();
            void resizePromise.then((resized) => {
                if (resized) scheduleMainWindowOverlayReadiness(seq);
            });
            finishLoadingShell(reason, seq);
        };
        const armLoadingSafetyTimer = (seq: number) => {
            clearLoadingSafetyTimer();
            // Safety net: if env-check-done is missed (event race) or never emitted,
            // promote the window to the main workbench instead of leaving the
            // compact environment-check geometry behind a portal.
            loadingSafetyTimer = window.setTimeout(() => {
                if (seq === loadingShellSeq) {
                    logStartupTrace('env-check-done-timeout', { seq });
                    void completeWindowTransition('timeout', seq);
                }
            }, 15000);
        };
        const beginLoadingShell = (reason: string) => {
            loadingShellSeq += 1;
            const seq = loadingShellSeq;
            logStartupTrace('begin-loading-shell', { reason, seq });
            // Manual environment checks can start after the initial workbench
            // is ready. Reset the guard synchronously so a portal request that
            // arrives before React's next render still cannot cover this shell.
            mainWindowReadyForOverlaysRef.current = false;
            setMainWindowReadyForOverlays(false);
            // A new environment check plays the brand title from its first
            // frame again and holds for a complete pass, like the first run.
            resetIntroState();
            setIsLoading(true);
            armLoadingSafetyTimer(seq);
            return seq;
        };
        loadingShellCtlRef.current = {
            finish: (reason: string) => { void completeWindowTransition(reason, loadingShellSeq); },
            begin: beginLoadingShell,
            complete: (reason: string) => { void completeWindowTransition(reason, loadingShellSeq); },
        };
        // Startup already mounts with isLoading=true — arm the first safety timer.
        armLoadingSafetyTimer(loadingShellSeq);
        const doneHandler = async () => {
            const seq = loadingShellSeq;
            logStartupTrace('env-check-done-received', { seq });
            await completeWindowTransition('env-check-done', seq);
        };

        safeEventsOn("env-log", logHandler);
        safeEventsOn("env-check-done", doneHandler);
        safeEventsOn("show-env-logs", () => {
            setEnvLogs([]);
            setShowLogs(true);
            setIsManualCheck(true);
        });

        // Tool repair events
        safeEventsOn("tool-repair-start", (toolName: string) => {
            setToolRepairStatus({show: true, toolName, status: 'installing', message: ''});
        });
        safeEventsOn("tool-repair-success", (toolName: string, version: string) => {
            setToolRepairStatus({show: true, toolName, status: 'success', message: version});
            // Auto-close after 2 seconds on success
            setTimeout(() => {
                setToolRepairStatus(prev => ({...prev, show: false}));
            }, 2000);
        });
        safeEventsOn("tool-repair-failed", (toolName: string, error: string) => {
            setToolRepairStatus({show: true, toolName, status: 'failed', message: error});
        });

        void callBackend(() => CheckEnvironment(false)); // Start checks

        // A silent install cannot report failure: the app quit before the
        // installer ran and the installer shows nothing. Surface a launch that
        // never landed so a failed update is not mistaken for a good one.
        void languageReady.then((initialLang) => buildPendingUpdateDialog({
            translate: key => translateKey(key, initialLang),
            callBackend,
            closeDialog: () => setConfirmDialog(prev => ({ ...prev, show: false })),
        }).then(dialog => {
            if (!dialog) return;
            setConfirmDialog(prev => {
                // Another startup dialog (for example the environment check)
                // may already be up; do not silently replace it.
                if (prev.show) return prev;
                return { ...prev, ...dialog };
            });
        })).catch(() => {});

        // Check whether an environment check is due (interval comes back with
        // the dialog's message; the settings-side interval editor is gone).
        void languageReady.then((initialLang) => callBackend(() => ShouldCheckEnvironment()).then(due => {
            if (due) {
                // Fetch interval again to use in message
                callBackend(() => GetEnvCheckInterval()).then(days => {
                    const localT = (key: string) => translateKey(key, initialLang);

                    setConfirmDialog({
                        show: true,
                        title: localT("envCheckDueTitle"),
                        message: localT("envCheckDueMessage").replace("{days}", days.toString()),
                        onConfirm: () => {
                            setConfirmDialog(prev => ({ ...prev, show: false }));
                            void callBackend(() => UpdateLastEnvCheckTime());
                            setEnvLogs([]);
                            setShowLogs(true);
                            setIsManualCheck(true);
                            loadingShellCtlRef.current?.begin('manual-env-check');
                            void callBackend(() => CheckEnvironment(true));
                        },
                        onCancel: () => {
                            setConfirmDialog(prev => ({ ...prev, show: false }));
                            void callBackend(() => UpdateLastEnvCheckTime()); // Reset timer even if cancelled
                        }
                    });
                }).catch(() => {});
            }
        }).catch(() => {}));

        // Font size and both assistant faces. The retry below must call this too:
        // the first LoadConfigForUI can lose a race with SaveConfig, and a recovered
        // config used to leave the transcript on the default face.
        // Tag the reads with the epoch from when this effect started. The same tag
        // covers the retry, so a choice made while the shell is already open is not
        // replaced by the recovered snapshot or by GetChatFont* resolving later.
        const fontHydrationEpoch = {
            size: assistantFontEpochRef.current.size,
            chat: assistantFontEpochRef.current.chat,
            coding: assistantFontEpochRef.current.coding,
        };
        // Same tag as the font reads, including the retry below. A choice or a
        // config echo while this load is in flight moves the epoch, and the
        // recovered snapshot must not turn the switch back.
        const bubbleHydrationEpoch = chatBubblesEpochRef.current;
        const previewAutoOpenHydrationEpoch = previewAutoOpenEpochRef.current;
        const bootIntroSoundHydrationEpoch = bootIntroSoundEpochRef.current;
        const startupViewHydrationEpoch = startupViewEpochRef.current;
        const applyStartupAssistantFonts = (loaded: { chat_font_size?: number; chat_font_family?: string; coding_font_family?: string; chat_bubbles_enabled?: boolean; preview_auto_open?: boolean; boot_intro_sound_enabled?: boolean; startup_view?: string } | null | undefined) => {
            // The retry closes the shell without waiting for GetChatFontSize.
            // Apply the size already on this config, clamped the same way as
            // GetChatFontSize, so the transcript does not stay at 14 until that read returns.
            if (typeof loaded?.chat_font_size === "number" && loaded.chat_font_size >= 12 && assistantFontEpochRef.current.size === fontHydrationEpoch.size) {
                setChatFontSize(clampChatFontSize(loaded.chat_font_size));
            }
            callBackend(() => GetChatFontSize()).then((s) => {
                if (assistantFontEpochRef.current.size !== fontHydrationEpoch.size) return;
                if (s >= 12) setChatFontSize(clampChatFontSize(s));
            }).catch(() => {});
            if (typeof loaded?.chat_font_family === "string" && assistantFontEpochRef.current.chat === fontHydrationEpoch.chat) {
                const id = normalizeAssistantFontId("conversation", loaded.chat_font_family);
                assistantFontShownRef.current.chat = id;
                setChatFontFamily(id);
            }
            if (typeof loaded?.coding_font_family === "string" && assistantFontEpochRef.current.coding === fontHydrationEpoch.coding) {
                const id = normalizeAssistantFontId("coding", loaded.coding_font_family);
                assistantFontShownRef.current.coding = id;
                setCodingFontFamily(id);
            }
            callBackend(() => GetChatFontFamily()).then((id) => {
                if (assistantFontEpochRef.current.chat !== fontHydrationEpoch.chat) return;
                if (typeof id !== "string") return;
                const normalized = normalizeAssistantFontId("conversation", id);
                assistantFontShownRef.current.chat = normalized;
                setChatFontFamily(normalized);
            }).catch(() => {});
            callBackend(() => GetCodingFontFamily()).then((id) => {
                if (assistantFontEpochRef.current.coding !== fontHydrationEpoch.coding) return;
                if (typeof id !== "string") return;
                const normalized = normalizeAssistantFontId("coding", id);
                assistantFontShownRef.current.coding = normalized;
                setCodingFontFamily(normalized);
            }).catch(() => {});
            if (chatBubblesEpochRef.current === bubbleHydrationEpoch) {
                const startupBubbles = chatBubblesFromRead(loaded?.chat_bubbles_enabled, chatBubblesDraftRef.current, bubbleHydrationEpoch, chatBubblesEpochRef.current);
                if (startupBubbles) {
                    if (chatBubblesEchoClearsDraft(startupBubbles.enabled, chatBubblesDraftRef.current, serialNewestHasStarted(chatBubblesSaveQueue))) {
                        chatBubblesDraftRef.current = null;
                    }
                    setChatBubblesEnabled(startupBubbles.enabled);
                }
                callBackend(() => GetChatBubblesEnabled()).then((on) => {
                    if (chatBubblesEpochRef.current !== bubbleHydrationEpoch) return;
                    if (chatBubblesDraftRef.current != null) return;
                    setChatBubblesEnabled(on !== false);
                }).catch(() => {});
            }
            if (previewAutoOpenEpochRef.current === previewAutoOpenHydrationEpoch) {
                const startupPreviewAutoOpen = previewAutoOpenFromRead(loaded?.preview_auto_open, previewAutoOpenDraftRef.current, previewAutoOpenHydrationEpoch, previewAutoOpenEpochRef.current);
                if (startupPreviewAutoOpen) {
                    if (previewAutoOpenEchoClearsDraft(startupPreviewAutoOpen.enabled, previewAutoOpenDraftRef.current, serialNewestHasStarted(previewAutoOpenSaveQueue))) {
                        previewAutoOpenDraftRef.current = null;
                    }
                    applyPreviewAutoOpenEnabled(startupPreviewAutoOpen.enabled);
                }
                callBackend(() => GetPreviewAutoOpen()).then((on) => {
                    if (previewAutoOpenEpochRef.current !== previewAutoOpenHydrationEpoch) return;
                    if (previewAutoOpenDraftRef.current != null) return;
                    applyPreviewAutoOpenEnabled(on !== false);
                }).catch(() => {});
            }
            if (bootIntroSoundEpochRef.current === bootIntroSoundHydrationEpoch) {
                // The mirror feeds the static pre-React splash on the next
                // launch; adoptBootIntroSoundValue keeps it in step.
                adoptBootIntroSoundValue(loaded?.boot_intro_sound_enabled, bootIntroSoundDraftRef, serialNewestHasStarted(bootIntroSoundSaveQueue), setBootIntroSoundEnabled);
                callBackend(() => GetBootIntroSoundEnabled()).then((on) => {
                    if (bootIntroSoundEpochRef.current !== bootIntroSoundHydrationEpoch) return;
                    if (bootIntroSoundDraftRef.current != null) return;
                    mirrorBootIntroSoundToStorage(on !== false);
                    setBootIntroSoundEnabled(on !== false);
                }).catch(() => {});
            }
            if (startupViewEpochRef.current === startupViewHydrationEpoch) {
                adoptStartupViewValue(loaded?.startup_view, startupViewDraftRef, serialNewestHasStarted(startupViewSaveQueue), setStartupView);
                callBackend(() => GetStartupView()).then((view) => {
                    if (startupViewEpochRef.current !== startupViewHydrationEpoch) return;
                    if (startupViewDraftRef.current != null) return;
                    setStartupView(normalizeStartupView(view));
                }).catch(() => {});
            }
        };

        // Config Logic — LoadConfigForUI omits NLSkills (skills come from ListNLSkills).
        callBackend(() => LoadConfigForUI()).then((cfg) => {
            logStartupTrace('config-loaded-ok', { hasConfig: !!cfg, keys: cfg ? Object.keys(cfg).length : 0 });
            // Apply default launch mode setting on startup
            if (cfg.default_launch_mode === 'remote') {
                cfg.remote_enabled = true;
            } else if (cfg.default_launch_mode === 'local') {
                cfg.remote_enabled = false;
            }
            setConfig(cfg);
            // The startup view acts only on a real config read (see the
            // startupViewResolved comment above).
            setStartupViewResolved(true);
            // The busy bot animation follows the system reduced-motion
            // preference unless the user turned it on in the bot settings.
            applyBotBusyMotion(!!cfg?.bot_busy_motion_always);

            // Apply saved UI zoom factor (0 = Auto / DPI-adaptive)
            callBackend(() => GetUIZoomFactor()).then((z) => {
                applySavedUIZoomFactor(z, setUiZoomAuto, setUiZoom, {
                    disableAutoTransform: disableAutoUIScaleTransformRef.current,
                });
            }).catch(() => {
                applySavedUIZoomFactor(0, setUiZoomAuto, setUiZoom, {
                    disableAutoTransform: disableAutoUIScaleTransformRef.current,
                });
            });
            applyStartupAssistantFonts(cfg);

            if (cfg && cfg.language && languageChoiceGen.current === seenLanguageChoice) {
                languageHydrated.current = true;
                const savedLang = normalizeLang(cfg.language);
                setLang(savedLang);
                void callBackend(() => SetLanguage(savedLang));
            }

            // Automatic update check on startup disabled - use "Online Update" button instead
            if (cfg && cfg.current_project) {
                setSelectedProjectForLaunch(cfg.current_project);
            } else if (cfg && cfg.projects && cfg.projects.length > 0) {
                setSelectedProjectForLaunch(cfg.projects[0].id);
            }
            if (cfg) {
                // Both modes default to AI assistant panel on startup
                if (!startupNavAppliedRef.current) {
                    startupNavAppliedRef.current = true;
                    if (navTabRef.current === "ai") setNavTabNow("ai");
                }

                // Keep track of the last active tool for settings/launch logic
                const lastActiveTool = normalizeToolTab(cfg.active_tool);
                setActiveTool(lastActiveTool);

                callBackend(() => ReadBBS()).then(content => setBbsContent(content)).catch(err => console.error(err));

                const toolCfg = (cfg as any)[lastActiveTool];
                if (toolCfg && toolCfg.models) {
                    const idx = toolCfg.models.findIndex((m: any) => m.model_name === toolCfg.current_model);
                    if (idx !== -1) setActiveTab(idx);

                    // NOTE: removed auto-popup of provider config when no API key is set.
                    // Users can open it manually via the provider config button.
                }
            }
        }).catch(err => {
            logStartupTrace('config-load-failed', { error: String(err) });
            console.error("Failed to load config on startup:", err);
            setStatus(localizeText("Error loading config: ", "加载配置失败：", "載入設定失敗：") + err);
            // Fallback: retry once after a short delay. If the config file was
            // being written by a concurrent SaveConfig, it should be ready now.
            setTimeout(() => {
                callBackend(() => LoadConfigForUI()).then((cfg) => {
                    setConfig(cfg);
                    // The startup view acts only on a real config read; the
                    // retry is the recovered real read.
                    setStartupViewResolved(true);
                    // The first config load can race a concurrent write. Keep the
                    // retry path in sync with the normal startup path so a
                    // recovered Auto setting does not remain at the bootstrap
                    // 100% scale on Win11/Linux/macOS.
                    callBackend(() => GetUIZoomFactor()).then((z) => {
                        applySavedUIZoomFactor(z, setUiZoomAuto, setUiZoom, {
                            disableAutoTransform: disableAutoUIScaleTransformRef.current,
                        });
                    }).catch(() => {
                        applySavedUIZoomFactor(0, setUiZoomAuto, setUiZoom, {
                            disableAutoTransform: disableAutoUIScaleTransformRef.current,
                        });
                    });
                    applyStartupAssistantFonts(cfg);
                    if (cfg && cfg.language && languageChoiceGen.current === seenLanguageChoice) {
                        languageHydrated.current = true;
                        const savedLang = normalizeLang(cfg.language);
                        setLang(savedLang);
                        void callBackend(() => SetLanguage(savedLang));
                    }
                    // Config recovered late — leave loading shell (and clear safety timer).
                    if (loadingShellCtlRef.current) {
                        loadingShellCtlRef.current.finish('config-retry-ok');
                    } else {
                        setIsLoading(false);
                    }
                }).catch(err2 => {
                    console.error("Retry load config also failed:", err2);
                    // Placeholder config is applied inside finishLoadingShell when prev is null.
                    if (loadingShellCtlRef.current) {
                        loadingShellCtlRef.current.finish('config-retry-failed');
                    } else {
                        setConfig(new corelib.AppConfig({ projects: [] }));
                        setIsLoading(false);
                    }
                });
            }, 1500);
        });

        // Listen for external config changes (e.g. from Tray)
        const applyConfigChange = (cfg: corelib.AppConfig, bubbleEpochAtRead?: number, previewEpochAtRead?: number, bootSoundEpochAtRead?: number) => {
            setConfig(cfg);
            // Prefer the payload's zoom field to avoid an extra backend round-trip.
            if (typeof cfg.ui_zoom_factor === 'number') {
                applySavedUIZoomFactor(cfg.ui_zoom_factor, setUiZoomAuto, setUiZoom, {
                    disableAutoTransform: disableAutoUIScaleTransformRef.current,
                });
            } else {
                callBackend(() => GetUIZoomFactor()).then((z) => {
                    applySavedUIZoomFactor(z, setUiZoomAuto, setUiZoom, {
                        disableAutoTransform: disableAutoUIScaleTransformRef.current,
                    });
                }).catch(() => {});
            }
            if (typeof cfg.chat_font_size === 'number' && cfg.chat_font_size >= 12) {
                const decision = decideConfigChatFontSize(cfg.chat_font_size, chatFontSizeDraftRef.current);
                if (decision.action === 'apply') {
                    if (snapshotConfirmsDraft(decision.size, chatFontSizeDraftRef.current, serialNewestHasStarted(chatFontSizeSaveQueue))) {
                        chatFontSizeDraftRef.current = null;
                    }
                    assistantFontEpochRef.current.size += 1;
                    setChatFontSize(decision.size);
                }
            } else if (chatFontSizeDraftRef.current == null) {
                const sizeEpoch = assistantFontEpochRef.current.size + 1;
                assistantFontEpochRef.current.size = sizeEpoch;
                callBackend(() => GetChatFontSize()).then((s) => {
                    if (assistantFontEpochRef.current.size !== sizeEpoch) return;
                    if (chatFontSizeDraftRef.current != null) return;
                    if (s >= 12) {
                        setChatFontSize(clampChatFontSize(s));
                    }
                }).catch(() => {});
            }
            const chatFamily = decideConfigFontFamily("conversation", cfg.chat_font_family, chatFontFamilyDraftRef.current, assistantFontShownRef.current.chat);
            if (chatFamily.action === "apply") {
                if (snapshotConfirmsDraft(chatFamily.id, chatFontFamilyDraftRef.current, serialNewestHasStarted(chatFontFamilySaveQueue))) {
                    chatFontFamilyDraftRef.current = null;
                }
                assistantFontEpochRef.current.chat += 1;
                assistantFontShownRef.current.chat = chatFamily.id;
                setChatFontFamily(chatFamily.id);
            } else if (chatFamily.action === "read") {
                // The snapshot omitted the key. Read disk instead of leaving a
                // custom face on screen, and do not invent system if that read fails.
                const chatEpoch = assistantFontEpochRef.current.chat + 1;
                assistantFontEpochRef.current.chat = chatEpoch;
                callBackend(() => GetChatFontFamily()).then((raw) => {
                    if (assistantFontEpochRef.current.chat !== chatEpoch) return;
                    if (chatFontFamilyDraftRef.current != null) return;
                    if (typeof raw !== "string") return;
                    const id = normalizeAssistantFontId("conversation", raw);
                    assistantFontShownRef.current.chat = id;
                    setChatFontFamily(id);
                }).catch(() => {});
            }
            const codingFamily = decideConfigFontFamily("coding", cfg.coding_font_family, codingFontFamilyDraftRef.current, assistantFontShownRef.current.coding);
            if (codingFamily.action === "apply") {
                if (snapshotConfirmsDraft(codingFamily.id, codingFontFamilyDraftRef.current, serialNewestHasStarted(codingFontFamilySaveQueue))) {
                    codingFontFamilyDraftRef.current = null;
                }
                assistantFontEpochRef.current.coding += 1;
                assistantFontShownRef.current.coding = codingFamily.id;
                setCodingFontFamily(codingFamily.id);
            } else if (codingFamily.action === "read") {
                const codingEpoch = assistantFontEpochRef.current.coding + 1;
                assistantFontEpochRef.current.coding = codingEpoch;
                callBackend(() => GetCodingFontFamily()).then((raw) => {
                    if (assistantFontEpochRef.current.coding !== codingEpoch) return;
                    if (codingFontFamilyDraftRef.current != null) return;
                    if (typeof raw !== "string") return;
                    const id = normalizeAssistantFontId("coding", raw);
                    assistantFontShownRef.current.coding = id;
                    setCodingFontFamily(id);
                }).catch(() => {});
            }
            // A payload is the write that just landed. A reload is tagged when
            // the read started, so an older LoadConfig cannot turn the switch
            // back after this echo has already cleared the draft.
            const bubbleEpoch = bubbleEpochAtRead ?? chatBubblesEpochRef.current;
            const bubbles = chatBubblesFromRead(cfg.chat_bubbles_enabled, chatBubblesDraftRef.current, bubbleEpoch, chatBubblesEpochRef.current);
            if (bubbles) {
                if (chatBubblesEchoClearsDraft(bubbles.enabled, chatBubblesDraftRef.current, serialNewestHasStarted(chatBubblesSaveQueue))) {
                    chatBubblesDraftRef.current = null;
                }
                chatBubblesEpochRef.current += 1;
                setChatBubblesEnabled(bubbles.enabled);
            }
            const previewEpoch = previewEpochAtRead ?? previewAutoOpenEpochRef.current;
            const previewAutoOpen = previewAutoOpenFromRead(cfg.preview_auto_open, previewAutoOpenDraftRef.current, previewEpoch, previewAutoOpenEpochRef.current);
            if (previewAutoOpen) {
                if (previewAutoOpenEchoClearsDraft(previewAutoOpen.enabled, previewAutoOpenDraftRef.current, serialNewestHasStarted(previewAutoOpenSaveQueue))) {
                    previewAutoOpenDraftRef.current = null;
                }
                previewAutoOpenEpochRef.current += 1;
                applyPreviewAutoOpenEnabled(previewAutoOpen.enabled);
            }
            const bootSoundEpoch = bootSoundEpochAtRead ?? bootIntroSoundEpochRef.current;
            if (bootSoundEpoch === bootIntroSoundEpochRef.current && adoptBootIntroSoundValue(cfg.boot_intro_sound_enabled, bootIntroSoundDraftRef, serialNewestHasStarted(bootIntroSoundSaveQueue), setBootIntroSoundEnabled)) {
                bootIntroSoundEpochRef.current += 1;
            }
            if (adoptStartupViewValue(cfg.startup_view, startupViewDraftRef, serialNewestHasStarted(startupViewSaveQueue), setStartupView)) {
                startupViewEpochRef.current += 1;
            }
            const tool = normalizeToolTab(cfg.active_tool);
            setActiveTool(tool);
            const toolCfg = (cfg as any)[tool];
            if (toolCfg && toolCfg.models) {
                const idx = toolCfg.models.findIndex((m: any) => m.model_name === toolCfg.current_model);
                if (idx !== -1) setActiveTab(idx);
            }
            // Config refreshes are frequent background events; they must not
            // navigate away from the user's current page.
        };
        const handleConfigChange = (cfg?: corelib.AppConfig) => {
            if (cfg) {
                applyConfigChange(cfg);
                return;
            }
            const bubbleEpoch = chatBubblesEpochRef.current;
            const previewEpoch = previewAutoOpenEpochRef.current;
            const bootSoundEpoch = bootIntroSoundEpochRef.current;
            void callBackend(() => LoadConfigForUI()).then((loaded) => {
                applyConfigChange(loaded, bubbleEpoch, previewEpoch, bootSoundEpoch);
            }).catch((err) => {
                console.warn('Failed to reload config after config event:', err);
            });
        };
        safeEventsOn("config-changed", handleConfigChange);
        safeEventsOn("config-updated", handleConfigChange);

        // QQ Bot status listener
        safeEventsOn("qqbot-status-changed", (status: string) => {
            setQQBotStatus(status);
        });
        // Fetch initial QQ Bot status
        callBackend(() => GetQQBotStatus()).then(setQQBotStatus).catch(() => {});
        callBackend(() => GetQQBotLocalMode()).then(setQQBotLocalModeState).catch(() => {});

        // Telegram Bot status listener
        safeEventsOn("telegram-status-changed", (status: string) => {
            setTelegramStatus(status);
        });
        callBackend(() => GetTelegramStatus()).then(setTelegramStatus).catch(() => {});
        callBackend(() => GetTelegramLocalMode()).then(setTelegramLocalModeState).catch(() => {});

        safeEventsOn("messenger-status-changed", (status: string) => {
            setMessengerStatus(status);
        });
        callBackend(() => GetMessengerStatus()).then(setMessengerStatus).catch(() => {});

        // WeChat status listener
        safeEventsOn("weixin-status-changed", (status: string) => {
            setWeixinStatus(status);
        });
        callBackend(() => GetWeixinStatus()).then(setWeixinStatus).catch(() => {});
        callBackend(() => GetWeixinLocalMode()).then(setWeixinLocalModeState).catch(() => {});

        safeEventsOn("thirdparty-gateway-status-changed", (status: string) => {
            setThirdPartyGatewayStatus(status);
        });
        callBackend(() => GetThirdPartyGatewayStatus()).then(setThirdPartyGatewayStatus).catch(() => {});
        callBackend(() => GetThirdPartyGatewayLocalMode()).then(setThirdPartyGatewayLocalModeState).catch(() => {});

        // Hub security policy: refresh gossip visibility when policy changes (Req 6.1)
        callBackend(() => IsGossipAllowed()).then(setGossipAllowed).catch(() => {});
        safeEventsOn("hub-security-policy-changed", () => {
            callBackend(() => IsGossipAllowed()).then(setGossipAllowed).catch(() => {});
        });

        // Hub auth rejected: admin unbound this user — prompt to re-register.
        safeEventsOn("hub-auth-rejected", () => {
            setHubAuthRejectedPrompt(true);
        });

        return () => {
            clearLoadingSafetyTimer();
            loadingShellCtlRef.current = null;
            safeEventsOff("env-log");
            safeEventsOff("env-check-done");
            safeEventsOff("show-env-logs");
            safeEventsOff("tool-repair-start");
            safeEventsOff("tool-repair-success");
            safeEventsOff("tool-repair-failed");
            safeEventsOff("config-changed");
            safeEventsOff("config-updated");
            safeEventsOff("qqbot-status-changed");
            safeEventsOff("telegram-status-changed");
            safeEventsOff("messenger-status-changed");
            safeEventsOff("weixin-status-changed");
            safeEventsOff("thirdparty-gateway-status-changed");
            safeEventsOff("hub-security-policy-changed");
            safeEventsOff("hub-auth-rejected");
        };
    }, []);

    useEffect(() => {
        if (!brandInfoLoaded) return;
        safeEventsOn("lansenger-status-changed", (status: string) => {
            setLansengerStatus(status);
        });
        callBackend(() => GetLansengerStatus()).then(setLansengerStatus).catch(() => {});
        callBackend(() => GetLansengerLocalMode()).then(setLansengerLocalModeState).catch(() => {});
        return () => {
            safeEventsOff("lansenger-status-changed");
        };
    }, [brandInfoLoaded]);

    // One startup ping for the onboarding gate and the initial status dot.
    // The recurring probe lives in the profile-health poll below so the same
    // assistant endpoint is not probed twice per cycle.
    useEffect(() => {
        callBackend(() => PingMaclawLLM()).then((s: any) => {
            setMaclawLLMOnline(!!s.online);
            setMaclawLLMConfigured(!!s.configured);
            if (!maclawLLMFirstPingDone.current) {
                maclawLLMFirstPingDone.current = true;
                setMaclawLLMStartupPing({ online: !!s.online });
            }
        }).catch(() => {
            setMaclawLLMOnline(false);
            if (!maclawLLMFirstPingDone.current) {
                maclawLLMFirstPingDone.current = true;
                setMaclawLLMStartupPing({ online: false });
            }
        });
    }, []);

    // Open the LLM step only after config and the first ping both exist.
    // `maclawLLMStartupPing` is the wake-up: a failed ping does not change
    // `maclawLLMOnline` from its initial false, so that state cannot be the dependency.
    // The 5s retry stays armed across later config refreshes. Finishing onboarding
    // during that window updates onboardingDoneRef and the retry stays closed.
    useEffect(() => () => {
        if (llmOnboardingRetryTimer.current !== null) {
            window.clearTimeout(llmOnboardingRetryTimer.current);
            llmOnboardingRetryTimer.current = null;
        }
    }, []);
    useEffect(() => {
        if (hasLoadedOnboardingFlag(config)) onboardingDoneRef.current = !!config?.onboarding_done;
        if (llmOnboardingGateStarted.current || !hasLoadedOnboardingFlag(config) || !maclawLLMStartupPing) return;
        const online = maclawLLMStartupPing.online;
        llmOnboardingGateStarted.current = true;
        if (!shouldReopenOnboardingForOfflineLLM(!!config?.onboarding_done, online)) return;

        llmOnboardingRetryTimer.current = window.setTimeout(() => {
            llmOnboardingRetryTimer.current = null;
            if (onboardingDoneRef.current) return;
            callBackend(() => PingMaclawLLM()).then((s: any) => {
                if (onboardingDoneRef.current || s?.online) return;
                requestOnboarding();
            }).catch(() => {
                if (!onboardingDoneRef.current) requestOnboarding();
            });
        }, 5000);
    }, [config, maclawLLMStartupPing, requestOnboarding]);

    const applyLanguage = useCallback((newLang: string) => {
        languageChoiceGen.current += 1;
        languageHydrated.current = true;
        const normalized = normalizeLang(newLang);
        setLang(normalized);
        void callBackend(() => SetLanguage(normalized));
        void callBackend(() => PatchConfigFields({ language: normalized })).then((saved) => {
            if (saved) setConfig(new corelib.AppConfig(saved));
        }).catch((err) => console.error('Failed to save language:', err));
    }, []);

    const handleLangChange = (e: React.ChangeEvent<HTMLSelectElement>) => {
        applyLanguage(e.target.value);
    };

    const activeToolRef = useRef(activeTool);
    activeToolRef.current = activeTool;
    const showToastMessageRef = useRef(showToastMessage);
    showToastMessageRef.current = showToastMessage;

    const switchTool = useCallback((tool: string) => {
        if (tool === 'bots') {
            const accessRead = beginBotAccessRead();
            const request = ++botOpenEpochRef.current;
            setToolDropdownOpen(false);
            const finishBotOpen = (enabled: boolean, message?: string) => {
                if (request !== botOpenEpochRef.current) return;
                const decision = botOpenDecision(botOpenEpochRef.current, request, enabled, navTabRef.current);
                if (decision.toast) {
                    showToastMessageRef.current(message || localizeText('MBot is not enabled on this Hub', '服务器没有开通MBot功能', '伺服器沒有開通 MBot 功能'));
                }
                if (decision.leave) {
                    setNavTabNow('ai');
                    setToolDropdownOpen(false);
                    return;
                }
                if (decision.open) {
                    setNavTabNow('bots');
                    setToolDropdownOpen(false);
                }
            };
            void accessRead;
            // The click is the person's decision: a background rail refresh
            // that started meanwhile must not swallow it (2026-10-22: the
            // Bot entry did nothing). Only a newer click or another page
            // cancels it, through the epoch.
            const grantedBefore = currentBotAccessEnabled();
            let settled = false;
            // A slow Hub read must not leave the click without effect when
            // the rail already showed the entry because access was granted.
            const slow = window.setTimeout(() => {
                if (settled || !grantedBefore) return;
                settled = true;
                reportFrontendIssue('bot-open', 'access read slow; opening with last grant');
                finishBotOpen(true);
            }, 4000);
            void Promise.resolve().then(() => DesktopBotAccess()).then(access => {
                window.clearTimeout(slow);
                const enabled = !!access?.enabled;
                publishBotAccess(enabled);
                if (settled && enabled) return;
                settled = true;
                finishBotOpen(enabled, access?.message);
            }).catch((error: unknown) => {
                window.clearTimeout(slow);
                // A transport failure is not a grant decision: open with the
                // grant the rail already had, otherwise say why nothing opened.
                reportFrontendIssue('bot-open', `access read failed: ${String((error as Error)?.message || error || '')}`);
                if (settled) return;
                settled = true;
                if (grantedBefore) finishBotOpen(true);
                else showToastMessageRef.current(localizeText('Could not reach the server. Try MBot again in a moment.', '暂时连不上服务器，请稍后再点 MBot。', '暫時連不上伺服器，請稍後再點 MBot。'));
            });
            return;
        }
        botOpenEpochRef.current += 1;
        // External editor/CLI tool tabs are retired; keep navigation on the built-in assistant.
        if (isToolTab(tool)) {
            setNavTabNow('ai');
            setToolDropdownOpen(false);
            return;
        }
        if (tool === 'apps') {
            setAppsPageVisited(true);
        }
        setNavTabNow(tool);
        setToolDropdownOpen(false);
        // The gear and other rail entries open the full settings page, rail included.
        if (tool === 'settings') setSettingsNavSoloTab('');
        if (tool === 'message') {
            setNavTabNow('ai');
            setToolDropdownOpen(false);
            return;
        }
        if (tool === 'tutorial') {
            setShowModelSettings(false);
            callBackend(() => ReadTutorial()).then(content => setTutorialContent(content)).catch(err => console.error(err));
        }
        if (tool === 'skills') {
            setShowModelSettings(false);
            callBackend(() => ListSkills(activeToolRef.current)).then(list => setSkills(list || [])).catch(err => console.error(err));
        }
    }, [localizeText, setNavTabNow]);

    // Single-click on a task whose tab is already open: focus-only activation.
    // The assistant panel resolves the tab (project by path/cloud id, expert by
    // id) and selects it; no recovery, transcript hydration, or remount runs.
    // An older expert task owns a project tab, so its expert id must not focus
    // the live expert tab instead.
    const activateTaskInstance = useCallback((projectPath: string, task?: { tags?: string[]; working_dir?: string }) => {
        const copied = isExplicitTaskCopy(task?.tags);
        const cloudWorkspaceId = copied ? '' : cloudWorkspaceIdFromTaskFields({ tags: task?.tags, project_path: projectPath, working_dir: task?.working_dir });
        try {
            EventsEmit(EVENT_PROJECT_TASK_ACTIVATE, {
                projectPath,
                cloudWorkspaceId: cloudWorkspaceId || undefined,
            });
        } catch (error) {
            console.warn('[task_management] activate event emit failed:', error);
        }
        switchTool('ai');
    }, [switchTool]);

    const openBackgroundTaskMonitor = useCallback(() => {
        setRemoteInitialSessionTab('background');
        setNavTabNow('remote');
        setToolDropdownOpen(false);
        if (typeof window !== 'undefined') window.dispatchEvent(new CustomEvent('maclaw:focus-background-tasks'));
    }, [setNavTabNow]);

    // Assigned after handleHubCheckin. The banner listener is registered
    // above that callback, and the ref keeps the click on the live handler.
    const hubCheckinFromNavRef = useRef<(() => Promise<boolean> | boolean | void) | null>(null);
    const onlineUpdateFromNavRef = useRef<(() => void) | null>(null);

    // A pinned banner whose link is maclaw://nav/<id> opens that rail page.
    // http(s) stays in the banner and goes to the system browser.
    const openPinnedGuiNav = (event: Event) => {
        const detail = (event as CustomEvent<{ id?: string; settled?: Promise<boolean> }>).detail;
        const id = String(detail?.id || "");
        const action = guiNavAction(id);
        if (!action) return;
        if (action.kind === "tasks") {
            openBackgroundTaskMonitor();
            return;
        }
        if (action.kind === "assistant") {
            switchTool("ai");
            requestRailMiddleFocus(action.focus);
            openTaskPane();
            return;
        }
        if (action.kind === "checkin") {
            const run = hubCheckinFromNavRef.current?.();
            // The banner waits on this promise and counts the press only when
            // Hub accepted the check-in. A missing handler is a failure.
            if (detail) {
                detail.settled = Promise.resolve(run ?? false).then(
                    (ok) => ok !== false,
                    () => false,
                );
            }
            return;
        }
        if (action.kind === "companion") {
            void ShowFileCompanion().catch((err: unknown) => {
                const detail = err instanceof Error ? err.message : String(err || "");
                showToastMessage(localizeText('Unable to open the companion', '无法打开伴读', '無法開啟伴讀') + (detail ? `: ${detail}` : ""));
            });
            return;
        }
        if (action.kind === "update") {
            void onlineUpdateFromNavRef.current?.();
            return;
        }
        if (action.kind === "settings") {
            if (action.providers) {
                openLLMProviderManagement();
                return;
            }
            if (action.petStore) {
                openPetStore();
                return;
            }
            openSettingsTab(action.tab, action.solo ? { hideSettingsNav: true } : undefined);
            return;
        }
        switchTool(action.tool);
    };
    const openPinnedGuiNavRef = useRef(openPinnedGuiNav);
    openPinnedGuiNavRef.current = openPinnedGuiNav;
    useEffect(() => {
        const onOpen = (event: Event) => openPinnedGuiNavRef.current(event);
        window.addEventListener(OPEN_GUI_NAV_EVENT, onOpen);
        return () => window.removeEventListener(OPEN_GUI_NAV_EVENT, onOpen);
    }, []);

    useEffect(() => {
        const revealSystemNotifications = () => {
            // MBot hosts its own notification panel in MainTopHeader so clicking
            // the status-row bell opens notifications in place without leaving MBot.
            if (navTab !== 'ai' && navTab !== 'bots') {
                setPendingSystemNotifications(true);
                setNavTabNow('ai');
            }
        };
        window.addEventListener('maclaw:open-system-notifications', revealSystemNotifications);
        return () => window.removeEventListener('maclaw:open-system-notifications', revealSystemNotifications);
    }, [navTab, setNavTabNow]);

    // Sidebar dock theme toggle: flip the shell theme. Persist here too so the
    // choice survives even if the assistant panel (which also writes storage)
    // is unmounted at the moment of the toggle.
    useEffect(() => {
        const toggleAITheme = () => setAIThemeMode(prev => {
            const next = prev === 'dark' ? 'light' : 'dark';
            writeStoredAssistantThemeMode(next);
            return next;
        });
        window.addEventListener('maclaw:toggle-ai-theme', toggleAITheme);
        return () => window.removeEventListener('maclaw:toggle-ai-theme', toggleAITheme);
    }, []);

    useEffect(() => {
        const revealTaskSearch = (event: Event) => {
            // MainTopHeader is present on task, monitor, tools and settings
            // pages while the search panel itself belongs to the retained AI
            // surface. Defer the open until that surface is active so the
            // hidden panel's cleanup cannot immediately close it again.
            if (navTab === 'ai') return;
            const query = String((event as CustomEvent<{ query?: unknown }>).detail?.query ?? '');
            setPendingTaskSearch(query);
            setNavTabNow('ai');
        };
        window.addEventListener('maclaw:open-task-search', revealTaskSearch);
        return () => window.removeEventListener('maclaw:open-task-search', revealTaskSearch);
    }, [navTab, setNavTabNow]);

    useEffect(() => {
        const revealFileLibrary = (event: Event) => {
            const detail = (event as CustomEvent<{ documentId?: string; query?: string }>).detail;
            if (!String(detail?.documentId || '').trim() && detail?.query == null) return;
            if (navTabRef.current === 'files') return;
            setNavTabNow('files');
        };
        window.addEventListener(OPEN_FILE_LIBRARY_EVENT, revealFileLibrary);
        return () => window.removeEventListener(OPEN_FILE_LIBRARY_EVENT, revealFileLibrary);
    }, [setNavTabNow]);

    useOpenCloudDriveTab(navTabRef, setNavTabNow);

    useEffect(() => {
        const openExpertFromSearch = (event: Event) => {
            const detail = (event as CustomEvent<{ expert?: ExpertDefinition; initialMessage?: string; latexDocument?: { relativePath?: string }; projectPath?: string; backgroundLaunch?: boolean }>).detail;
            const expert = detail?.expert;
            // Narrow before use: reading `expert.id` in the guard also proves it is defined.
            if (!expert || !String(expert.id || '').trim()) return;
            const initialMessage = String(detail?.initialMessage || '').trim();
            const relativePath = String(detail?.latexDocument?.relativePath || '').trim();
            const projectPath = String(detail?.projectPath || '').trim();
            enqueueExpertOpen({
                expert,
                ...(initialMessage ? { initialMessage } : {}),
                ...(relativePath ? { latexDocument: { relativePath } } : {}),
                ...(projectPath ? { projectPath } : {}),
                ...(detail?.backgroundLaunch === true ? { backgroundLaunch: true } : {}),
            });
            setNavTabNow('ai');
        };
        window.addEventListener(OPEN_EXPERT_CONVERSATION_EVENT, openExpertFromSearch);
        return () => window.removeEventListener(OPEN_EXPERT_CONVERSATION_EVENT, openExpertFromSearch);
    }, [enqueueExpertOpen, setNavTabNow]);

    useEffect(() => {
        if (navTab !== 'ai' || pendingTaskSearch === null) return;
        const query = pendingTaskSearch;
        setPendingTaskSearch(null);
        const timer = window.setTimeout(() => {
            window.dispatchEvent(new CustomEvent('maclaw:open-task-search', { detail: { query } }));
        }, 0);
        return () => window.clearTimeout(timer);
    }, [navTab, pendingTaskSearch]);

    // Re-emit after the AI panel mounts so AssistantTitleBarNotifications can
    // handle requests that came from the task/monitor pages.
    useEffect(() => {
        if (navTab !== 'ai' || !pendingSystemNotifications) return;
        setPendingSystemNotifications(false);
        const timer = window.setTimeout(() => {
            // This request originated on another page. Explicitly open the inbox
            // after navigation so a panel that was already open while hidden is
            // not accidentally toggled closed by the hand-off event.
            window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications', { detail: { toggle: false } }));
        }, 0);
        return () => window.clearTimeout(timer);
    }, [navTab, pendingSystemNotifications]);

    useEffect(() => {
        // Keep settingsTab aligned with the tabs actually shown in the rail
        // (virtualEmployee hides without DE navigation; the desktop-bot tabs
        // hide when Hub revokes Bot access).
        const next = resolveSettingsTabId(settingsTab, settingsTabVisibility);
        if (next !== settingsTab) setSettingsTab(next);
    }, [settingsTab, settingsTabVisibility]);

    const handleSkillContext = (e: React.MouseEvent, skillName: string) => {
        e.preventDefault();
        e.stopPropagation();

        if (skillName === "Claude Official Documentation Skill Package" || skillName === "\u8d85\u80fd\u529b\u6280\u80fd\u5305") {
             return;
        }

        setSelectedSkill(skillName);
        setSkillContextMenu({
            x: e.clientX,
            y: e.clientY,
            visible: true,
            skillName: skillName
        });
    };

    const t = translate;
    const runOnlineUpdate = useCallback(() => {
        setStatus(t("checkingUpdate"));
        // A manual re-check is a fresh attempt: drop any stale "installing"
        // state left by a launch that never quit, so the dialog is usable.
        setIsInstallingUpdate(false);
        const preferBeta = Boolean(config?.prefer_beta_channel);
        checkAppUpdate(APP_VERSION, preferBeta).then((res: any) => {
            console.log(preferBeta ? "CheckUpdateBeta result:" : "CheckUpdate result:", res);
            handleUpdateResultChange(res);
            setShowUpdateModal(true);
            setStatus("");
        }).catch((err: any) => {
            console.error(preferBeta ? "CheckUpdateBeta error:" : "CheckUpdate error:", err);
            setStatus(localizeText('Update check failed: ', '检查更新失败：', '檢查更新失敗：') + err);
            handleUpdateResultChange({
                has_update: false,
                check_failed: true,
                message: localizeText('Unable to check for updates. Check your connection and try again.', '无法检查更新，请检查网络后重试。', '無法檢查更新，請檢查網路後重試。'),
                release_url: ""
            });
            setShowUpdateModal(true);
        });
    }, [config?.prefer_beta_channel, handleUpdateResultChange, localizeText, t]);
    onlineUpdateFromNavRef.current = runOnlineUpdate;
    const applyBugReportEnabled = (requested: boolean) => SetBugReportEnabled(requested).then(saved => setConfig(new corelib.AppConfig(saved)));
    // Reset re-runs the diagnostic session: disable restores settings saved at session
    // start, enable clears logs/trajectories; reuses problemBusy so all busy guards apply.
    const resetProblemReportSession = async () => {
        setProblemBusy(true); setProblemMessage('');
        try {
            await applyBugReportEnabled(false); await applyBugReportEnabled(true);
            showToastMessage(t('problemReportResetToast'), 5000);
        } catch (err: any) { setProblemMessage(String(err?.message || err)); } finally { setProblemBusy(false); }
    };
    if (showProblemReport) problemReportMountedRef.current = true;
    const problemReportDialogLive = showProblemReport || problemReportMountedRef.current;
    const problemShotMount = problemReportShotMounts(problemScreenshots, problemMarkPath, problemShotSeenRef.current);
    problemShotSeenRef.current = new Set(problemShotMount.seen);
    const problemShotExporter = (path: string) => {
        const found = problemShotExportsRef.current.get(path);
        if (found) return found;
        const created = { current: emptyBugReportShotExport };
        problemShotExportsRef.current.set(path, created);
        return created;
    };
    const activateProblemShot = (path: string) => {
        if (!path || path === problemMarkPath || !problemScreenshots.includes(path)) return;
        setProblemMarkPath(path);
    };
    const addProblemReportScreenshots = (incoming: readonly unknown[]) => {
        const previous = problemScreenshotsRef.current;
        const next = appendProblemReportScreenshotPaths(previous, incoming);
        const added = problemReportShotAdded(previous, next);
        if (!added && next.length === previous.length) return;
        problemScreenshotsRef.current = next;
        setProblemScreenshots(next);
        if (added) setProblemMarkPath(added);
    };
    const onProblemReportPaste = async (event: React.ClipboardEvent<HTMLDivElement>) => {
        const images = problemReportPastedImages(event.clipboardData);
        if (images.length === 0) return;
        event.preventDefault();
        event.stopPropagation();
        if (problemBusy) return;
        if (problemScreenshotsRef.current.length >= 12) {
            setProblemMessage(t('problemReportScreenshotCount').replace('{count}', '12'));
            return;
        }
        try {
            const slots = Math.max(0, 12 - problemScreenshotsRef.current.length);
            const accepted = images.slice(0, slots);
            const oversized = accepted.find(file => file.size > BUG_REPORT_SCREENSHOT_MAX_BYTES);
            if (oversized) throw new Error(`Screenshot ${oversized.name || ''} exceeds the 10 MB limit`);
            const savePastedImage = (window as any).go?.main?.App?.SavePastedImage;
            if (typeof savePastedImage !== 'function') throw new Error('Pasted image support is unavailable');
            const paths = await Promise.all(accepted.map(async file => {
                const base64 = await readClipboardImageBase64(file);
                return savePastedImage(base64, problemReportPasteExtension(file));
            }));
            addProblemReportScreenshots(paths);
        } catch (err: any) {
            setProblemMessage(String(err?.message || err));
        }
    };
    const sendProblemReport = async (retry: boolean) => {
        const limited = clampBugReportDescription(problemDescription);
        if (limited !== problemDescription) {
            setProblemDescription(limited);
            setProblemMessage(t('problemReportDescriptionTooLong'));
            return;
        }
        const description = limited.trim();
        if (!description) return;
        const exported: Record<string, ProblemReportAnnotationExport> = {};
        for (const path of problemScreenshots) {
            const slot = problemShotExportsRef.current.get(path);
            exported[path] = slot ? slot.current() : emptyBugReportShotExport();
        }
        const collected = problemReportAnnotatedExports(problemScreenshots, exported);
        if ('error' in collected) {
            if (collected.path) setProblemMarkPath(collected.path);
            setProblemMessage(t('problemReportMarkFailed'));
            return;
        }
        setProblemBusy(true);
        setProblemMessage('');
        try {
            const report = retry
                ? await RetryAboutProblemReport(problemKind, description, problemScreenshots, collected.annotated)
                : await SubmitAboutProblemReport(problemKind, description, problemScreenshots, collected.annotated);
            setProblemRetryAvailable(false);
            setProblemMessage(t('problemReportSubmitted').replace('{id}', String(report?.id || '')));
            setProblemDescription('');
            problemScreenshotsRef.current = [];
            setProblemScreenshots([]);
            setProblemMarkPath('');
            problemShotSeenRef.current = new Set();
            problemShotExportsRef.current.clear();
            const mine = await ListMyBugReports();
            setMyProblemReports(filterVisibleProblemReports((mine as any)?.items));
        } catch (err: any) {
            setProblemMessage(String(err?.message || err));
            setProblemRetryAvailable(await HasPendingBugReportUpload().catch(() => false));
        } finally {
            setProblemBusy(false);
        }
    };
    const allProjects = config?.projects || [];
    const normalizedProjectKeyword = projectSearchKeyword.trim().toLowerCase();
    const filteredAndSortedProjects = useMemo(() => {
        const filtered = normalizedProjectKeyword.length === 0
            ? allProjects
            : allProjects.filter((proj: any) =>
                (proj.name || "").toLowerCase().includes(normalizedProjectKeyword) ||
                (proj.path || "").toLowerCase().includes(normalizedProjectKeyword)
            );

        if (projectSortMode === 'default') return filtered;

        const sorted = [...filtered];
        sorted.sort((a: any, b: any) => {
            const nameA = (a.name || "").toLowerCase();
            const nameB = (b.name || "").toLowerCase();
            const pathA = (a.path || "").toLowerCase();
            const pathB = (b.path || "").toLowerCase();
            switch (projectSortMode) {
                case 'name-asc':
                    return nameA.localeCompare(nameB);
                case 'name-desc':
                    return nameB.localeCompare(nameA);
                case 'path-asc':
                    return pathA.localeCompare(pathB);
                case 'path-desc':
                    return pathB.localeCompare(pathA);
                default:
                    return 0;
            }
        });
        return sorted;
    }, [allProjects, normalizedProjectKeyword, projectSortMode]);

    const totalProjectPages = Math.max(1, Math.ceil(filteredAndSortedProjects.length / PROJECT_PAGE_SIZE));
    const safeProjectCurrentPage = Math.min(projectCurrentPage, totalProjectPages);
    const projectPageStartIndex = (safeProjectCurrentPage - 1) * PROJECT_PAGE_SIZE;
    const pagedProjects = useMemo(() => (
        filteredAndSortedProjects.slice(projectPageStartIndex, projectPageStartIndex + PROJECT_PAGE_SIZE)
    ), [filteredAndSortedProjects, projectPageStartIndex]);
    const normalizedLaunchProjectKeyword = launchProjectKeyword.trim().toLowerCase();
    const launchProjectOptions = useMemo(() => {
        const candidates = normalizedLaunchProjectKeyword.length === 0
            ? allProjects
            : allProjects.filter((proj: any) =>
                (proj.name || "").toLowerCase().includes(normalizedLaunchProjectKeyword) ||
                (proj.path || "").toLowerCase().includes(normalizedLaunchProjectKeyword)
            );
        return [...candidates].sort((a: any, b: any) => {
            if (a.id === config?.current_project) return -1;
            if (b.id === config?.current_project) return 1;
            return (a.name || "").localeCompare((b.name || ""));
        });
    }, [allProjects, normalizedLaunchProjectKeyword, config?.current_project]);
    const resolvedLaunchProject = useMemo(() => {
        if (!config?.projects || config.projects.length === 0) return null;
        return config.projects.find((p: any) => p.id === selectedProjectForLaunch)
            || config.projects.find((p: any) => p.id === config.current_project)
            || config.projects[0];
    }, [config, selectedProjectForLaunch]);
    const launchProjectSelectOptions = useMemo(() => {
        if (normalizedLaunchProjectKeyword.length > 0) return launchProjectOptions;
        if (!resolvedLaunchProject) return launchProjectOptions;
        if (launchProjectOptions.some((p: any) => p.id === resolvedLaunchProject.id)) {
            return launchProjectOptions;
        }
        return [resolvedLaunchProject, ...launchProjectOptions];
    }, [launchProjectOptions, normalizedLaunchProjectKeyword, resolvedLaunchProject]);
    const launchProjectSelectValue = useMemo(() => {
        if (!resolvedLaunchProject) return launchProjectSelectOptions[0]?.id || "";
        return launchProjectSelectOptions.some((p: any) => p.id === resolvedLaunchProject.id)
            ? resolvedLaunchProject.id
            : launchProjectSelectOptions[0]?.id || "";
    }, [launchProjectSelectOptions, resolvedLaunchProject]);
    const activeLaunchProject = useMemo(() => (
        launchProjectSelectOptions.find((p: any) => p.id === launchProjectSelectValue) || null
    ), [launchProjectSelectOptions, launchProjectSelectValue]);
    const launchPanelProject = activeLaunchProject || resolvedLaunchProject;
    const hasSelectableLaunchProject = !!activeLaunchProject;
    const updateResolvedLaunchProject = (updater: (project: any) => any) => {
        if (!config?.projects || !launchPanelProject) return;
        const newProjects = config.projects.map((project: any) =>
            project.id === launchPanelProject.id ? updater(project) : project
        );
        const newConfig = new corelib.AppConfig({ ...config, projects: newProjects });
        setConfig(newConfig);
        void callBackend(() => PatchConfigFields({ projects: newProjects })).then((saved) => setConfig(new corelib.AppConfig(saved))).catch((err) => console.error('Failed to save launch project:', err));
    };
    useEffect(() => {
        if (launchProjectSelectOptions.length === 0) return;
        const nextId = launchProjectSelectOptions[0]?.id || "";
        if (!nextId) return;
        if (resolvedLaunchProject && launchProjectSelectOptions.some((p: any) => p.id === resolvedLaunchProject.id)) return;
        if (selectedProjectForLaunch === nextId) return;
        setSelectedProjectForLaunch(nextId);
    }, [launchProjectSelectOptions, resolvedLaunchProject, selectedProjectForLaunch]);
    const getSelectedProjectForRemote = () => activeLaunchProject?.path || "";
    const normalizeIssueItems = (items: any): string[] => {
        if (!Array.isArray(items)) return [];
        return items.map((item: any) => {
            if (typeof item === 'string') return item;
            if (item?.message) return item.message;
            if (item?.detail) return item.detail;
            return JSON.stringify(item);
        });
    };


    const {
        remoteActivationStatus,
        remoteConnectionStatus,
        remoteToolReadiness,
        remotePTYProbe,
        remoteToolLaunchProbe,
        remoteSmokeReport,
        remoteSessions,
        remoteInputDrafts,
        setRemoteInputDrafts,
        remoteBusy,
        selectedRemoteTool,
        setSelectedRemoteTool,
        remoteToolMetadata,
        visibleRemoteTools,
        selectedRemoteToolInfo,
        selectedRemoteToolCanStart,
        selectedRemoteToolUnavailableReason,
        selectedRemoteToolBadges,
        remoteSuggestedAction,
        getRemoteToolLabel,
        getRemoteToolConfigHint,
        getRemoteToolSmokeHint,
        getRemoteReadinessDetail,
        getRemoteLaunchDetail,
        getRemoteSmokeDetail,
        refreshRemotePanel,
        refreshRemoteReadiness,
        refreshRemotePTYProbe,
        refreshRemoteLaunchProbe,
        runRemoteSmoke,
        activateRemoteWithEmail,
        reconnectRemote,
        startRemoteSession,
        quickStartRemoteSession,
        installSelectedRemoteTool,
        saveRemoteConfigField,
        sendRemoteInput,
        killRemoteSession,
        refreshSessionsOnly,
        clearRemoteActivationState,
        invitationCodeRequired,
        invitationCode,
        setInvitationCode,
        invitationCodeError,
        providers,
        selectedProvider,
        setSelectedProvider,
    } = useRemotePanel({
        config,
        setConfig,
        setToolStatuses,
        getSelectedProjectForRemote,
        selectedProjectForLaunch,
        navTab,
        translate,
        formatText,
        localizeText,
        showToastMessage,
        onDemandInstallingTool,
        setOnDemandInstallingTool,
    });

    const groupDiscussionConfig = (config as any)?.group_discussion || {};
    const groupDiscussionConfigReady = Boolean(config);
    const groupDiscussionEnabled = groupDiscussionConfig.enabled;
    const groupDiscussionDiscoverable = groupDiscussionConfig.discoverable;

    const refreshGroupDiscussionStatus = useCallback(async () => {
        try {
            await GroupDiscussionProcessPendingInvites();
        } catch {
            // Policy processing is best-effort; still show current Hub status if possible.
        }
        try {
            await GroupDiscussionStatus();
        } catch {
            // Background poll failure is non-fatal.
        }
    }, []);

    const publishGroupDiscussionProfile = useCallback(async () => {
        try {
            await GroupDiscussionPublishProfile();
            await refreshGroupDiscussionStatus();
        } catch {
            // Background profile publish failure is non-fatal.
        }
    }, [refreshGroupDiscussionStatus]);

    const handleGroupDiscussionAcceptInvite = useCallback(async (inviteId: string) => {
        await GroupDiscussionAcceptInvite(inviteId, { accepted_by: "user" } as unknown as a2a.GroupInvitationResponse);
        await refreshGroupDiscussionStatus();
    }, [refreshGroupDiscussionStatus]);

    const handleGroupDiscussionRejectInvite = useCallback(async (inviteId: string) => {
        await GroupDiscussionRejectInvite(inviteId, { reason: "rejected_by_user" } as a2a.GroupInvitationResponse);
        await refreshGroupDiscussionStatus();
    }, [refreshGroupDiscussionStatus]);

    const handleOpenExperienceTrace = useCallback((focus?: string) => {
        setMemoryTraceFocus((prev) => ({ value: String(focus || "").trim(), seq: prev.seq + 1 }));
        setNavTabNow('settings');
        selectSettingsTab('memory');
    }, [selectSettingsTab]);

    useEffect(() => {
        const openPetSettings = () => {
            setNavTabNow('settings');
            selectSettingsTab('pet');
        };
        const unsubscribe = safeEventsOn('open-pet-settings', openPetSettings);
        return unsubscribe;
    }, [selectSettingsTab]);

    useEffect(() => {
        // Desktop pet click (OnFloatingButtonClicked in Go) shows the main
        // window and emits this event with { source, voice }. Switch to the AI
        // assistant panel; when the pet is configured for voice conversation
        // (voice=true), also ask the assistant panel to open voice input.
        const handleSwitchToAIPanel = (payload: any) => {
            setNavTabNow('ai');
            if (payload && payload.voice === true) {
                // The AI panel stays mounted (only hidden), so its voice input
                // hook is already listening for this window event.
                window.dispatchEvent(new CustomEvent(START_VOICE_INPUT_EVENT));
            }
        };
        const unsubscribe = safeEventsOn('switch-to-ai-panel', handleSwitchToAIPanel);
        return unsubscribe;
    }, [setNavTabNow]);

    useEffect(() => {
        if (!groupDiscussionConfigReady || groupDiscussionEnabled === false) return;
        refreshGroupDiscussionStatus();
        return startVisibleInterval(refreshGroupDiscussionStatus, 60000);
    }, [groupDiscussionConfigReady, groupDiscussionEnabled, refreshGroupDiscussionStatus]);

    useEffect(() => {
        if (!groupDiscussionConfigReady || groupDiscussionEnabled === false || groupDiscussionDiscoverable === false) return;
        publishGroupDiscussionProfile();
        // Profile publish: receiver dedupes frames, so the refocus tick is free.
        return startVisibleInterval(publishGroupDiscussionProfile, 300000);
    }, [groupDiscussionConfigReady, groupDiscussionEnabled, groupDiscussionDiscoverable, publishGroupDiscussionProfile]);

    const aiAssistant = useAIAssistant({ refreshSessionsOnly, lang, showConfirm });
    const codingAgentTurnSnapshot = useMemo(
        () => aiAssistant.sending ? latestCodingAgentTurnSnapshot(aiAssistant.progressMessages || []) : null,
        [aiAssistant.sending, aiAssistant.progressMessages],
    );
    const codingAgentProgress = useMemo(
        () => codingAgentTurnSnapshot?.latest || activeCodingAgentProgress(aiAssistant.progressMessages || [], aiAssistant.sending),
        [codingAgentTurnSnapshot, aiAssistant.sending, aiAssistant.progressMessages],
    );
    const refreshTasks = useCallback(() => {
        // An explicit refresh supersedes any queued event-driven debounce so
        // delete/create flows issue one ListTasks instead of two overlapping ones.
        if (eventTaskRefreshTimerRef.current) {
            window.clearTimeout(eventTaskRefreshTimerRef.current);
            eventTaskRefreshTimerRef.current = 0;
        }
        const generation = ++taskRefreshGenerationRef.current;
        taskRefreshInFlightRef.current += 1;
        setTasksLoading(true);
        // Loading state tracks in-flight COUNT, not generation: a response
        // discarded as stale (e.g. upsertTaskItem bumped the generation) must
        // still end the spinner when no newer refresh is actually in flight.
        const settle = () => {
            taskRefreshInFlightRef.current -= 1;
            if (taskRefreshInFlightRef.current <= 0) {
                taskRefreshInFlightRef.current = 0;
                setTasksLoading(false);
            }
        };
        // Cloud workspace recovery can materialize more than the old 50-row
        // cap. Keep the complete task-management list visible after restore.
        callBackend(() => ListTasks(1000)).then((r: any) => {
            settle();
            // Any successful response proves a real list arrived, so the
            // orphan-tab reconcile gate may open even when this particular
            // response is too stale to apply (reconcile reads the latest
            // taskListProp, not this payload).
            setTaskListLoaded(true);
            if (generation === taskRefreshGenerationRef.current) {
                setTaskItems((Array.isArray(r) ? r : []).filter((item: { project_path?: unknown; tags?: unknown; name?: unknown }) => !isSyntheticAssistantTaskItem(item)));
            }
        }).catch(() => {
            // Preserve the last known list on a transient refresh failure rather
            // than making a newly-created task disappear from the sidebar. Do
            // NOT mark the list loaded: on a cold start the last known list is
            // empty, and the orphan-tab reconcile must stay gated until a real
            // ListTasks result has arrived.
            settle();
        });
    }, []);
    // A coding run start/end flips the live running signal from the assistant
    // panel. Re-pull the task list at that boundary so the backend coding
    // runtime merge (running/pending snapshot on the durable row) is applied
    // when the run starts and cleared when it finishes, even if the run was
    // launched from another tab. The busy-task-runs set extends the same
    // boundary to runs detached from the visible tab: when a background run
    // finishes, its durable row re-buckets off the live signal and the fresh
    // snapshot must be in place. The first render is skipped: the mount
    // effect above already pulls the list. The trailing debounce coalesces
    // signal flapping (e.g. "Stopping" while cancelling flips
    // running→pending→running) into one ListTasks per burst.
    const activeAssistantTaskRunningMountedRef = useRef(false);
    const activeAssistantTaskRunningRefreshTimerRef = useRef(0);
    useEffect(() => {
        if (!activeAssistantTaskRunningMountedRef.current) {
            activeAssistantTaskRunningMountedRef.current = true;
            return;
        }
        window.clearTimeout(activeAssistantTaskRunningRefreshTimerRef.current);
        activeAssistantTaskRunningRefreshTimerRef.current = window.setTimeout(() => {
            activeAssistantTaskRunningRefreshTimerRef.current = 0;
            refreshTasks();
        }, TASK_LIST_REFRESH_DEBOUNCE_MS);
        return () => {
            window.clearTimeout(activeAssistantTaskRunningRefreshTimerRef.current);
            activeAssistantTaskRunningRefreshTimerRef.current = 0;
        };
    }, [activeAssistantTaskRunning, busyTaskRuns, refreshTasks]);
    // Insert a newly-created row immediately and invalidate any ListTasks
    // request that was started before creation. Without the generation bump,
    // a slower stale response can replace the optimistic row and make a new
    // task disappear from the sidebar until the next manual refresh.
    const upsertTaskItem = useCallback((created: any, limit = 1000) => {
        if (!created?.project_path) return;
        if (isSyntheticAssistantTaskItem(created)) return;
        taskRefreshGenerationRef.current += 1;
        setTaskItems(prev => [created, ...prev.filter(item => item.project_path !== created.project_path)].slice(0, limit));
    }, []);
    /** Single registration gateway for every route that opens an AI expert. */
    const ensureExpertTask = useCallback(async (expert: ExpertDefinition, existing?: { relativePath?: string; projectPath?: string }) => {
        try {
            const expectedPath = String(existing?.projectPath || '').trim();
            // A launch that already has a task must not call CreateExpertTask.
            // That lookup returns the newest task of this expert, and copying
            // its name onto this path makes two books look like one row.
            let projectPath = expectedPath;
            if (!projectPath) {
                const created = await CreateExpertTask(expert.id, expert.name);
                projectPath = String(created?.project_path || '').trim();
                if (projectPath) upsertTaskItem(created);
            } else {
                refreshTasks();
            }
            if (!projectPath) {
                throw new Error('task record was not created');
            }
            if (!isLatexExpertId(expert.id)) {
                return { projectPath };
            }
            const existingRelativePath = String(existing?.relativePath || '').trim();
            if (existingRelativePath) {
                return { projectPath, relativePath: existingRelativePath };
            }
            const document = await createLatexDocumentForTask(
                projectPath,
                LATEX_BLANK_TEMPLATE_ID,
                '',
                lang,
                (message) => {
                    showAlert(localizeText(
                        `The LaTeX document could not be created: ${message}`,
                        `无法创建 LaTeX 文档：${message}`,
                        `無法建立 LaTeX 文件：${message}`,
                    ));
                },
            );
            return {
                projectPath,
                relativePath: document?.relative_path || '',
            };
        } catch (error) {
            console.error('[task_management] create expert task failed:', error);
            showAlert(localizeText(
                'The expert could not be opened because its task could not be saved to Task Management. Please try again.',
                '无法打开专家：任务项未能保存到左侧任务管理。请稍后重试。',
                '無法開啟專家：任務項未能儲存到左側任務管理。請稍後重試。',
            ));
            refreshTasks();
            throw error;
        }
    }, [lang, refreshTasks, showAlert, upsertTaskItem]);
    /** Sidebar create dialog: open the new-task page so a local folder can be chosen before the expert task exists. */
    const createExpertTask = useCallback((expert: ExpertDefinition, options?: LatexExpertTaskOptions) => {
        const id = String(expert?.id || "").trim();
        if (!id) return;
        openTaskPane();
        switchTool('ai');
        openNewTaskWizard({
            expertId: id,
            expertName: String(expert?.name || "").trim() || id,
            ...(isLatexExpertId(id) ? {
                latexTemplateId: options?.latexTemplateId || LATEX_BLANK_TEMPLATE_ID,
                latexTemplateName: options?.latexTemplateName || null,
            } : {}),
        });
    }, [switchTool]);
    /** 插件页「新建插件」：本机编程任务交给内置插件开发专家，命令是待补全的模板句。 */
    const createPluginAuthorTask = useCallback(() => {
        openTaskPane();
        switchTool('ai');
        openNewTaskWizard({
            expertId: PLUGIN_AUTHOR_EXPERT_ID,
            expertName: '插件开发专家',
            taskType: 'coding',
            place: 'local',
            placeLocked: true,
            launchCommand: PLUGIN_AUTHOR_DEFAULT_COMMAND,
        });
    }, [openTaskPane, switchTool]);
    /** Durable registration gateway for every secondary assistant tab. */
    const ensureAssistantTabTask = useCallback(async (tabType: string, tabIdentity: string, title: string, projectPath?: string) => {
        // Digital-employee chats stay on the VE tab. Registering them created a
        // same-named local chat task in the sidebar.
        if (String(tabType || '').trim().toLowerCase() === 've') return;
        const created = await EnsureAssistantTabTask(tabType, tabIdentity, title, projectPath || '');
        if (!created?.project_path) {
            throw new Error('assistant tab task record was not created');
        }
        upsertTaskItem(created);
    }, [upsertTaskItem]);
    /** One frontend gateway for every project/coding task handoff into the AI tab. */
    const openCodingTask = useCallback((launch: Partial<CodingTaskLaunch>, options?: { skipTaskListRefresh?: boolean }) => {
        const normalized = normalizeCodingTaskLaunch(launch);
        if (!normalized) return false;
        enqueueProjectTabOpen(normalized);
        switchTool('ai');
        if (!options?.skipTaskListRefresh) {
            refreshTasks();
        }
        return true;
    }, [enqueueProjectTabOpen, refreshTasks, switchTool]);

    // Welcome-page TaskConfigBar wizard: the task record was already created
    // via CreateTaskUnified; open its assistant tab and auto-send the first
    // message (design new-task-wizard §6.4).
    useEffect(() => {
        const openTaskLaunch = (event: Event) => {
            const detail = (event as CustomEvent<OpenTaskLaunchDetail>).detail;
            const projectPath = String(detail?.projectPath || '').trim();
            if (!projectPath) return;
            openCodingTask({
                projectPath,
                taskTitle: String(detail?.taskTitle || '').trim() || projectPath,
                initialMessage: String(detail?.initialMessage || '').trim() || undefined,
                autoSend: true,
                prepareMode: 'new-agent',
                agentMode: detail?.agentMode,
                cloudWorkspaceId: String(detail?.cloudWorkspaceId || '').trim() || undefined,
                fileWorkspaceId: String(detail?.fileWorkspaceId || '').trim() || undefined,
                remoteHost: String(detail?.remoteHost || '').trim() || undefined,
                remoteSafety: detail?.remoteSafety === 'diagnosis' ? 'diagnosis' : undefined,
                remoteNeedsReconnect: detail?.remoteNeedsReconnect === true,
                warning: String(detail?.warning || '').trim() || undefined,
                noWorkflowInterception: detail?.noWorkflowInterception === true,
                deliverInitialMessage: detail?.deliverInitialMessage === true,
                ...(detail?.backgroundLaunch === true ? { backgroundLaunch: true } : {}),
                expertId: String(detail?.expertId || '').trim() || undefined, expertName: String(detail?.expertName || '').trim() || undefined, expertIcon: String(detail?.expertIcon || '').trim() || undefined,
                latexRelativePath: String(detail?.latexRelativePath || '').trim() || undefined,
            });
        };
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, openTaskLaunch);
        return () => window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, openTaskLaunch);
    }, [openCodingTask]);

    // Task-pane "新建任务" button: reveal the AI assistant (the retained panel
    // owns the actual wizard-opening logic via the same event).
    useEffect(() => {
        const revealAI = () => setNavTabNow('ai');
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, revealAI);
        return () => window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, revealAI);
    }, [setNavTabNow]);

    // Skip the navTab effect's first run: the dedicated mount effect below
    // fires the initial ListTasks and navTab starts as 'ai', so without this
    // guard startup would issue two concurrent ListTasks requests.
    const navTabTaskRefreshFirstRef = useRef(true);

    useEffect(() => {
        if (navTabTaskRefreshFirstRef.current) {
            navTabTaskRefreshFirstRef.current = false;
            return;
        }
        if (navTab === 'ai') refreshTasks();
    }, [navTab, refreshTasks]);

    useEffect(() => {
        return safeEventsOn('im-startmenu-task-created', (raw: any) => {
            const payload = typeof raw === 'string' ? (() => { try { return JSON.parse(raw); } catch { return {}; } })() : (raw || {});
            const projectPath = String(payload.project_path || '').trim();
            if (!projectPath) return;
            const agentMode = payload.agent_mode === 'coding_dev' || payload.agent_mode === 'remote_coding_dev'
                ? payload.agent_mode
                : undefined;
            openCodingTask({
                projectPath,
                taskTitle: String(payload.task_title || '').trim() || projectPath,
                initialMessage: String(payload.initial_message || '').trim(),
                autoSend: payload.auto_send !== false,
                prepareMode: payload.prepare_mode === 'restore-context' ? 'restore-context' : 'new-agent',
                agentMode,
                remoteHost: String(payload.remote_host || '').trim() || undefined,
                remoteSafety: payload.remote_safety === 'diagnosis' ? 'diagnosis' : undefined,
                remoteNeedsReconnect: payload.remote_needs_reconnect === true,
				imPlatform: String(payload.im_platform || '').trim() || undefined,
				imTargetUID: String(payload.im_target_uid || '').trim() || undefined,
				imIsGroup: payload.im_is_group === true,
            });
        });
    }, [openCodingTask]);

    // Fire the first ListTasks at mount instead of waiting for the
    // assistant-ready/cloud-restore path below, so the sidebar list starts
    // loading as early as possible. The ready/restore flow still refreshes
    // again afterwards to pick up recovered cloud workspace tasks.
    useEffect(() => {
        refreshTasks();
    }, [refreshTasks]);

    useEffect(() => {
        let effectActive = true;
        const refresh = () => {
            if (!effectActive) return;
            // Trailing debounce: one ListTasks per burst of change events,
            // not one per event (each change emits two, cloud restore a storm).
            window.clearTimeout(eventTaskRefreshTimerRef.current);
            eventTaskRefreshTimerRef.current = window.setTimeout(() => {
                eventTaskRefreshTimerRef.current = 0;
                if (navTabRef.current === 'ai') refreshTasks();
            }, TASK_LIST_REFRESH_DEBOUNCE_MS);
        };
        const restoreCloudTasks = () => {
            const generation = ++cloudTasksLoadingGenRef.current;
            let settled = false;
            let showTimer = 0;
            let fallbackTimer = 0;
            const finish = () => {
                if (settled) return;
                settled = true;
                window.clearTimeout(showTimer);
                window.clearTimeout(fallbackTimer);
                if (generation === cloudTasksLoadingGenRef.current) setCloudTasksLoading(false);
            };
            // Safety net: never leave the cloud-sync indicator on if the Hub
            // restore promise neither resolves nor rejects.
            fallbackTimer = window.setTimeout(finish, CLOUD_TASKS_LOADING_FALLBACK_MS);
            showTimer = window.setTimeout(() => {
                if (generation === cloudTasksLoadingGenRef.current) setCloudTasksLoading(true);
            }, CLOUD_TASKS_LOADING_INDICATOR_DELAY_MS);
            cloudTasksLoadingCancelRef.current = finish;
            // Shared with the sidebar mount effect: startup restores cloud
            // workspace tasks from the Hub once, not once per trigger.
            void restoreCloudWorkspaceTasksShared()
                .then(() => { finish(); refresh(); })
                .catch(() => { finish(); /* keep the last local list if Hub restore fails */ });
        };
        const offProjectIndexChanged = safeEventsOn(EVENT_PROJECT_INDEX_CHANGED, refresh);
        const offTasksChanged = safeEventsOn(EVENT_TASKS_CHANGED, refresh);
        // A workflow reaching a terminal state never triggers tasks:changed,
        // so refresh the sidebar task list from its phase_update event.
        const offWorkflowPhaseUpdate = safeEventsOn('workflow:phase_update', (state: any) => {
            const status = String(state?.status || '').toLowerCase();
            if (status && status !== 'active' && status !== 'running') refresh();
        });
        // Coding runs emit session start/end around the coding runtime
        // attempt. The task list merges that ledger into each row's status, so
        // a session boundary is another point where the durable running
        // snapshot appears or clears (the debounced refresh coalesces bursts).
        const offCodeSessionStart = safeEventsOn('code:session_start', refresh);
        const offCodeSessionEnd = safeEventsOn('code:session_end', refresh);
        // The ready event can fire before this listener is mounted when the
        // assistant restores a persisted session quickly. Restore immediately
        // for an already-ready assistant; otherwise keep the event fallback.
        const offAssistantReady = aiAssistant.ready
            ? undefined
            : safeEventsOn('ai-assistant-init-progress', (status: string) => {
                if (status === 'ready') restoreCloudTasks();
            });
        if (aiAssistant.ready) restoreCloudTasks();
        return () => {
            effectActive = false;
            cloudTasksLoadingCancelRef.current?.();
            cloudTasksLoadingCancelRef.current = null;
            window.clearTimeout(eventTaskRefreshTimerRef.current);
            eventTaskRefreshTimerRef.current = 0;
            if (typeof offProjectIndexChanged === 'function') offProjectIndexChanged(); else safeEventsOff(EVENT_PROJECT_INDEX_CHANGED);
            if (typeof offTasksChanged === 'function') offTasksChanged(); else safeEventsOff(EVENT_TASKS_CHANGED);
            if (typeof offWorkflowPhaseUpdate === 'function') offWorkflowPhaseUpdate(); else safeEventsOff('workflow:phase_update');
            if (typeof offCodeSessionStart === 'function') offCodeSessionStart(); else safeEventsOff('code:session_start');
            if (typeof offCodeSessionEnd === 'function') offCodeSessionEnd(); else safeEventsOff('code:session_end');
            if (typeof offAssistantReady === 'function') offAssistantReady(); else safeEventsOff('ai-assistant-init-progress');
        };
    }, [aiAssistant.ready, refreshTasks]);

    const resumeTask = useCallback(async (projectPath: string, task?: { project_path?: string; name?: string; tags?: string[]; working_dir?: string }): Promise<boolean> => {
        const startedAt = performance.now();
        try {
            // Normalize separators so Windows path variants still match list tags.
            const norm = (p: string) => p.replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
            const want = norm(projectPath);
            const currentRow = task && norm(task.project_path || '') === want ? task : undefined;
            const proj = currentRow || taskItemsRef.current.find(p => norm(p.project_path || '') === want);
            console.info("[task_management] open requested", { taskPath: projectPath, foundInList: !!proj });
            // A copy keeps the expert tag for display, but its chat is a new
            // project session. Every expert task opens on its own record, so
            // two tasks of one expert never share a tab.
            const copiedTask = isExplicitTaskCopy(proj?.tags);
            const cloudWorkspaceId = cloudWorkspaceIdFromTaskFields({
                tags: proj?.tags,
                project_path: projectPath,
                working_dir: proj?.working_dir,
            });
            const errorText = (error: unknown) => {
                if (error instanceof Error) return error.message.trim();
                if (error && typeof error === 'object' && 'message' in error) {
                    return String((error as { message?: unknown }).message || '').trim();
                }
                return String(error || '').trim();
            };
            // A reader denial used to stop here and pop a dialog. The task
            // still opens; the list and assistant show the read-only mark
            // and the composer stays disabled.
            let readOnlyShare = cloudWorkspaceSharePermissionFromTags(proj?.tags) === 'read';
            let cloudWorkspacePrepared = false;
            if (cloudWorkspaceId) {
                try {
                    const bound = await ResumeCloudWorkspaceTask(cloudWorkspaceId, projectPath);
                    if (!bound?.project_path) {
                        throw new Error(localizeText(
                            'Unable to open the cloud workspace task',
                            '无法打开云端工作区任务',
                            '無法開啟雲端工作區任務',
                        ));
                    }
                    projectPath = bound.project_path;
                    cloudWorkspacePrepared = true;
                    if (cloudWorkspaceSharePermissionFromTags(bound?.tags) === 'read') readOnlyShare = true;
                } catch (error) {
                    if (!isCloudWorkspaceShareReadOnlyMessage(errorText(error))) throw error;
                    readOnlyShare = true;
                }
            }
            if (readOnlyShare) {
                const stampPath = norm(projectPath);
                setTaskItems(prev => {
                    let changed = false;
                    const next = prev.map(item => {
                        if (norm(item.project_path || '') !== stampPath) return item;
                        const tags = item.tags || [];
                        if (tags.includes('cloud_workspace_share:read')) return item;
                        changed = true;
                        return {
                            ...item,
                            tags: [...tags.filter(tag => tag !== 'cloud_workspace_share:write'), 'cloud_workspace_share:read'],
                        };
                    });
                    return changed ? next : prev;
                });
            }
            const title = proj?.name || projectPath.split(/[\\/]/).pop() || projectPath;
            // Tags from the task list are the source of truth for pure coding restore.
            // Prefer durable tags from the history list; Ensure can also recover
            // kind from sticky/disk when the list cache is briefly stale.
            let agentMode: 'coding_dev' | 'remote_coding_dev' | undefined = agentModeFromTaskTags(proj?.tags);
            let remoteHost = remoteHostFromTaskTags(proj?.tags);
            let remoteSafety: 'diagnosis' | undefined;
            // Fast-path ordinary local tasks whose authoritative tags are
            // already in the sidebar list: open the tab immediately and let
            // backend context switch / sticky cleanup run in parallel instead
            // of stalling the switch on an extra serial IPC round-trip.
            // Require non-empty tags so rows with missing/unloaded tags still
            // wait for EnsureCodingWorkbenchArmed to recover coding kind.
            if (!cloudWorkspaceId && proj && !agentMode && Array.isArray(proj.tags) && proj.tags.length > 0) {
                void ResumeTask(projectPath).catch((err) => {
                    console.warn("[task_management] background ResumeTask failed", err);
                });
                void EnsureCodingWorkbenchArmed(projectPath).catch((err) => {
                    console.warn("[task_management] background EnsureCodingWorkbenchArmed failed", err);
                });
                console.info("[task_management] task ready (fast-path)", { taskPath: projectPath, title, autoSend: false, elapsedMs: Math.round(performance.now() - startedAt) });
                return openCodingTask({
                    projectPath,
                    taskTitle: title,
                    autoSend: false,
                    prepareMode: 'new-agent',
                    ...(!copiedTask ? { expertId: expertIDFromTaskTags(proj?.tags) || undefined } : {}),
                }, { skipTaskListRefresh: true });
            }
            // Re-arm pure coding workbench from sticky/disk memory in parallel with
            // resuming the task so switching does not wait on two serial IPC hops.
            // When ResumeCloudWorkspaceTask already prepared the cloud mount above,
            // call ResumeProject directly to avoid a duplicate PrepareCloudWorkspace.
            let remoteNeedsReconnect = false;
            const resumeCall = cloudWorkspacePrepared ? ResumeProject(projectPath) : ResumeTask(projectPath);
            const armCall = EnsureCodingWorkbenchArmed(projectPath).then(
                (status) => ({ ok: true as const, status }),
                (error) => ({ ok: false as const, error }),
            );
            const [, armResult] = await Promise.all([resumeCall, armCall]);
            if (armResult.ok) {
                const armStatus = armResult.status;
                if (!agentMode) {
                    if (armStatus?.kind === 'remote') agentMode = 'remote_coding_dev';
                    else if (armStatus?.kind === 'local') agentMode = 'coding_dev';
                }
                if (agentMode === 'remote_coding_dev') {
                    remoteNeedsReconnect = !!(armStatus?.needs_reconnect);
                    remoteSafety = armStatus?.remote_safety === 'diagnosis' ? 'diagnosis' : undefined;
                    if (!remoteHost && armStatus?.remote_host) {
                        remoteHost = armStatus.remote_host;
                    }
                }
                console.info("[task_management] coding workbench arm", {
                    taskPath: projectPath,
                    agentMode: agentMode || null,
                    kind: armStatus?.kind || null,
                    armed: !!armStatus?.armed,
                    needsReconnect: remoteNeedsReconnect,
                    turns: armStatus?.turn_count ?? 0,
                });
            } else {
                console.warn("[task_management] EnsureCodingWorkbenchArmed failed", armResult.error);
                if (agentMode === 'remote_coding_dev') remoteNeedsReconnect = true;
            }
            console.info("[task_management] task ready", { taskPath: projectPath, title, autoSend: false, agentMode, elapsedMs: Math.round(performance.now() - startedAt) });
            return openCodingTask({
                projectPath,
                taskTitle: title,
                autoSend: false,
                // Cloud reopen waits for the saved transcript before the
                // preparing lock drops. A local reopen stays a new agent so it
                // does not pick up that context-restore wait.
                prepareMode: cloudWorkspaceId ? 'restore-context' : 'new-agent',
                agentMode,
                remoteHost,
                remoteSafety,
                remoteNeedsReconnect: agentMode === 'remote_coding_dev' ? remoteNeedsReconnect : undefined,
                // A copy shares the files. The workspace id stays off the tab
                // identity so this reopen does not focus the original chat.
                ...(copiedTask && cloudWorkspaceId ? { fileWorkspaceId: cloudWorkspaceId } : {}),
                ...(!copiedTask && cloudWorkspaceId ? { cloudWorkspaceId } : {}),
                ...(!copiedTask ? { expertId: expertIDFromTaskTags(proj?.tags) || undefined } : {}),
            }, { skipTaskListRefresh: !!proj && !cloudWorkspaceId });
        } catch (error) {
            console.error("resumeTask failed:", error);
            const message = error instanceof Error
                ? error.message.trim()
                : (error && typeof error === 'object' && 'message' in error
                    ? String((error as { message?: unknown }).message || '').trim()
                    : String(error || '').trim());
            if (isCloudWorkspaceShareReadOnlyMessage(message)) {
                const title = projectPath.split(/[\\/]/).pop() || projectPath;
                return openCodingTask({
                    projectPath,
                    taskTitle: title,
                    autoSend: false,
                    prepareMode: 'restore-context',
                });
            }
            if (message && !message.includes('已取消')) {
                showAlert(message);
            }
            return false;
        }
    }, [lang, openCodingTask, refreshTasks, setTaskItems, showAlert, switchTool]);

    const createTask = useCallback(async (
        name: string,
        workingDir?: string,
        mode?: 'coding_dev' | 'remote_coding_dev',
        remote?: { host: string; port: number; user: string; password: string; workDir: string; safety?: 'diagnosis' },
        workspaceId?: string,
        keepExplicitTitle?: boolean,
    ) => {
        const taskName = name.trim();
        if (!taskName) return;
        try {
            let created: Awaited<ReturnType<typeof CreateTask>> | null = null;
            let agentMode: 'coding_dev' | 'remote_coding_dev' | undefined;
            let remoteHost: string | undefined;
            let remoteSafety: 'diagnosis' | undefined;
            const localWorkDir = (workingDir || '').trim();
            const cloudWorkspaceId = (workspaceId || '').trim();
            const remotePort = Number.isInteger(remote?.port) && (remote?.port || 0) > 0 && (remote?.port || 0) < 65536
                ? remote!.port
                : 22;

            if (mode === 'remote_coding_dev') {
                if (!remote?.host?.trim() || !remote?.user?.trim() || !remote?.password || !remote?.workDir?.trim()) {
                    throw new Error('远程编程需要填写主机、用户名、密码和远程工作目录');
                }
                agentMode = 'remote_coding_dev';
                remoteHost = remote.host.trim();
                remoteSafety = remote.safety === 'diagnosis' ? 'diagnosis' : undefined;
                const createRemoteTask = remote.safety === 'diagnosis'
                    ? CreateRemoteOpsDiagnosisTask
                    : CreateRemoteCodingTask;
                created = await createRemoteTask(
                    taskName,
                    remoteHost,
                    remote.user.trim(),
                    remote.workDir.trim(),
                    remotePort,
                );
                if (!created?.project_path) {
                    throw new Error('创建远程编程任务失败');
                }
                // Connect SSH and arm RemoteCodingSubAgent before opening the tab so
                // autoSend runs pure remote coding (with source preview events).
                try {
                    const prepareRemoteEnvironment = remote.safety === 'diagnosis'
                        ? PrepareRemoteOpsDiagnosisEnvironment
                        : PrepareRemoteCodingEnvironment;
                    await prepareRemoteEnvironment(
                        created.project_path,
                        remoteHost,
                        remote.user.trim(),
                        remote.password,
                        remote.workDir.trim(),
                        remotePort,
                    );
                } catch (prepareError) {
                    // The task may be a reused remote-project record. Keep it on
                    // transient SSH failures so the user can reconnect from the
                    // same task/tab; hiding it here could hide an existing task.
                    throw prepareError;
                }
                // A production-incident password should be entered explicitly
                // for every diagnosis. Standard remote development retains its
                // existing reconnect convenience behavior.
                if (remote.safety !== 'diagnosis') {
                    saveRemoteSSHPassword(
                        remoteHost,
                        remote.user.trim(),
                        remote.password,
                        remotePort,
                        remote.workDir.trim(),
                    );
                }
            } else if (cloudWorkspaceId) {
                agentMode = mode === 'coding_dev' ? 'coding_dev' : undefined;
                created = await ResumeCloudWorkspaceTask(cloudWorkspaceId, '');
                let cloudCreated = false;
                if (!created?.project_path) {
                    created = await CreateTaskWithCloudWorkspace(taskName, localWorkDir, mode || '', cloudWorkspaceId);
                    cloudCreated = !!created?.project_path;
                }
                if (!created?.project_path) {
                    throw new Error('创建云端工作区任务失败');
                }
                if (agentMode === 'coding_dev') {
                    const cloudWorkDir = (created.working_dir || localWorkDir || '').trim();
                    try {
                        await PrepareLocalCodingEnvironment(created.project_path, cloudWorkDir);
                    } catch (prepareError) {
                        // Resume must keep the 1:1 task if coding-env arming fails.
                        // Hide only a task we just created so a retry can bind a replacement.
                        if (cloudCreated) {
                            try {
                                await HideTask(created.project_path);
                            } catch (hideError) {
                                console.warn("HideTask after prepare failure failed:", hideError);
                            }
                        }
                        throw prepareError;
                    }
                }
            } else if (mode === 'coding_dev') {
                agentMode = 'coding_dev';
                created = keepExplicitTitle
                    ? await CreateTaskForTransfer(taskName, localWorkDir, agentMode)
                    : await CreateTaskWithMode(taskName, localWorkDir, agentMode);
                if (!created?.project_path) {
                    throw new Error('创建编程开发任务失败');
                }
                // Arm local CodingSubAgent so the first auto-sent message executes
                // with tool-using coding path and source preview file events.
                try {
                    await PrepareLocalCodingEnvironment(created.project_path, localWorkDir);
                } catch (prepareError) {
                    // A conversion already copied the files into this record.
                    // Hiding it tells the caller the task was not created, so
                    // a retry creates another one, and a later success can
                    // delete the cloud Agent against only a hidden record.
                    // Opening the task arms the coding workbench again.
                    if (keepExplicitTitle) {
                        console.warn("PrepareLocalCodingEnvironment after transfer failed:", prepareError);
                    } else {
                        // Wizard attempts hide the record so a failed arm
                        // does not leave a coding task the user never opened.
                        try {
                            await HideTask(created.project_path);
                        } catch (hideError) {
                            console.warn("HideTask after prepare failure failed:", hideError);
                        }
                        throw prepareError;
                    }
                }
            } else if (keepExplicitTitle) {
                created = await CreateTaskForTransfer(taskName, localWorkDir, '');
            } else {
                created = await CreateTask(taskName, localWorkDir);
            }

            if (created?.project_path) {
                upsertTaskItem(created);
            } else {
                refreshTasks();
                return;
            }
            openCodingTask({
                projectPath: created.project_path,
                taskTitle: created.name || taskName.split('\n')[0]?.trim() || taskName,
                prepareMode: 'new-agent',
                // Creating a task prepares its environment only. The user's
                // first request is entered deliberately in the assistant tab.
                autoSend: false,
                agentMode,
                remoteHost,
                remoteSafety,
                newTaskContext: {
                    kind: 'new-task',
                    // Chat tasks may also be created against a chosen folder.
                    workingDir: mode !== 'remote_coding_dev' ? (created.working_dir || localWorkDir) : undefined,
                    remoteWorkDir: mode === 'remote_coding_dev' ? remote?.workDir.trim() : undefined,
                    remoteUser: mode === 'remote_coding_dev' ? remote?.user.trim() : undefined,
                    remotePort: mode === 'remote_coding_dev' ? remotePort : undefined,
                },
            });
            // Callers that must address the new task afterwards (a task
            // transfer carries its chat onto this path) get the identity back.
            return { projectPath: created.project_path };
        } catch (error) {
            console.error("CreateTask failed:", error);
            // Re-throw so the create dialog can surface the error (e.g. SSH connect failed).
            throw error;
        }
    }, [openCodingTask, switchTool, upsertTaskItem]);

    const meetingRecordInFlightRef = useRef(false);
    /**
     * Utilities → 会议记录.
     * Task title is human-readable; auto-sent text is a tool-router start-recording marker.
     */
    const startMeetingRecord = useCallback(async () => {
        if (meetingRecordInFlightRef.current) return;
        meetingRecordInFlightRef.current = true;
        const taskTitle = meetingRecordTaskTitle(lang);
        const failMsg = meetingRecordFailMessage(lang);
        const command = meetingRecordCommand(lang);
        try {
            const created = await CreateTask(taskTitle, '');
            if (!created?.project_path) {
                showToastMessage(failMsg, 4000);
                return;
            }
            upsertTaskItem(created);
            // Unified task handoff keeps the tab request and navigation atomic.
            openCodingTask({
                projectPath: created.project_path,
                taskTitle: created.name || taskTitle,
                initialMessage: command,
                prepareMode: 'new-agent',
                autoSend: true,
            });
        } catch (error) {
            console.error('startMeetingRecord failed:', error);
            showToastMessage(failMsg, 4000);
        } finally {
            meetingRecordInFlightRef.current = false;
        }
    }, [lang, openCodingTask, showToastMessage, upsertTaskItem]);

    const normalizeSidebarProviderState = useCallback((data?: SidebarProviderStateWire) => {
        const list = (data?.providers ?? data?.Providers ?? [])
            .map((provider): SidebarLLMProviderSummary => {
                const url = provider?.url ?? provider?.URL ?? '';
                const key = provider?.key ?? provider?.Key ?? '';
                const isHub = !!(provider?.is_hub_service ?? provider?.IsHubService);
                const supportsVision = !!(provider?.supports_vision ?? provider?.SupportsVision);
                const model = String(provider?.model ?? provider?.Model ?? '').trim();
                const rawModels = provider?.models ?? provider?.Models ?? [];
                const models = Array.isArray(rawModels)
                    ? rawModels.map((m) => String(m || '').trim()).filter(Boolean)
                    : [];
                return {
                    id: String(provider?.id ?? provider?.ID ?? '').trim() || undefined,
                    name: provider?.name ?? provider?.Name ?? '',
                    url,
                    isHubService: isHub,
                    supportsVision,
                    configured: isHub || (!!url && !!key),
                    model,
                    models,
                    protocol: String(provider?.protocol ?? provider?.Protocol ?? '').trim() || undefined,
                    agentType: String(provider?.agent_type ?? provider?.AgentType ?? '').trim() || undefined,
                    authType: String(provider?.auth_type ?? provider?.AuthType ?? '').trim() || undefined,
                };
            })
            .filter((provider) => !!provider.name);
        const current = data?.current ?? data?.Current ?? '';
        return { providers: list, current };
    }, []);

    const refreshLLMProfilePanelState = useCallback(async () => {
        const seq = ++llmProfilePanelSeqRef.current;
        try {
            const next = await callBackend(() => GetMaclawLLMProfilePanelState());
            if (seq !== llmProfilePanelSeqRef.current) return null;
            setLLMProfilePanelState(next);
            return next;
        } catch {
            if (seq === llmProfilePanelSeqRef.current) setLLMProfilePanelState(null);
            return null;
        }
    }, []);

    // Keep probe completion subordinate to the most recent assignment read.
    // The health endpoint returns the same panel shape, but a result is only
    // useful if its starting assignment generation is still current.
    const refreshLLMProfileHealth = useCallback(() => {
        const healthSeq = ++llmProfileHealthRefreshSeqRef.current;
        const panelSeq = llmProfilePanelSeqRef.current;
        return callBackend(() => RefreshMaclawLLMProfileHealth()).then((next: any) => {
            if (next
                && healthSeq === llmProfileHealthRefreshSeqRef.current
                && panelSeq === llmProfilePanelSeqRef.current) {
                setLLMProfilePanelState(next);
                // This is the only periodic upstream probe, so the status
                // dot and the provider quick-switch gate derive their
                // online/configured flags from the assistant result instead
                // of a second ping.
                const assistant = next.assistant;
                if (assistant) {
                    setMaclawLLMOnline(String(assistant.health || '') === 'configured');
                    setMaclawLLMConfigured(!!assistant.configured);
                }
            }
            return next;
        }).catch(() => null);
    }, []);

    useEffect(() => {
        void refreshLLMProfilePanelState().then((next) => {
            if (next) void refreshLLMProfileHealth();
        });
        const off = safeEventsOn('llm-profiles-changed', () => {
            // Save/provider events invalidate backend probe records. Refresh
            // both the selection and health now instead of showing the safe
            // interim "unverified" state until the next periodic poll.
            // The server snapshot does not include the live model catalog, so
            // reload that after the snapshot is applied.
            void refreshLLMProfilePanelState().then((next) => {
                if (!next) return;
                void refreshLLMProfileHealth();
                const profile = quickModelWriteProfile(activeExecutionProfileRef.current);
                const summary = profile === 'coding' ? (next as any)?.coding : (next as any)?.assistant;
                const providerID = String(summary?.provider_id ?? summary?.providerID ?? '').trim();
                if (providerID) refreshQuickProfileModelsRef.current(providerID);
            });
        });
        // A successful real chat can verify providers that do not support the
        // optional /models health probe. Read the refreshed state only: running
        // another probe here would immediately overwrite that stronger evidence.
        const offHealth = safeEventsOn('llm-profile-health-changed', () => {
            void refreshLLMProfilePanelState();
        });
        // A model request that was refused for a limit reports it here. The
        // status row has to learn the cause while the person is waiting, not
        // on the next ten minute health poll.
        const offLimit = safeEventsOn('llm-limit-changed', () => {
            void refreshLLMProfilePanelState();
        });
        return () => {
            llmProfilePanelSeqRef.current += 1;
            llmProfileHealthRefreshSeqRef.current += 1;
            if (typeof off === 'function') off(); else safeEventsOff('llm-profiles-changed');
            if (typeof offHealth === 'function') offHealth(); else safeEventsOff('llm-profile-health-changed');
            if (typeof offLimit === 'function') offLimit(); else safeEventsOff('llm-limit-changed');
        };
    }, [refreshLLMProfileHealth, refreshLLMProfilePanelState]);

    // Profile health is intentionally refreshed through its own dual-profile
    // API. The legacy assistant-only ping above remains for onboarding only.
    // 10 minutes, not 60 seconds: a fixed metronome probe is exactly the
    // traffic pattern upstream providers flag as abnormal.
    useEffect(() => {
        const stopHealth = startVisibleInterval(() => { void refreshLLMProfileHealth(); }, 10 * 60 * 1000);
        return () => {
            llmProfileHealthRefreshSeqRef.current += 1;
            stopHealth();
        };
    }, [refreshLLMProfileHealth]);

    const refreshSidebarTokenUsage = useCallback(async () => {
        const refreshSeq = ++sidebarTokenUsageSeqRef.current;
        const normalizeProviderURL = (value?: string) => String(value || '').trim().replace(/\/+$/, '');
        try {
            const [usageMap, profileUsageMap, providerState] = await Promise.all([
                GetAllLLMTokenUsage() as Promise<Record<string, SidebarTokenUsageStat> | null>,
                GetAllLLMProfileTokenUsage() as Promise<Record<string, SidebarTokenUsageStat> | null>,
                GetMaclawLLMProviders() as Promise<SidebarProviderStateWire>,
            ]);
            const normalizedMap = usageMap || {};
            const profileUsage = profileUsageMap || {};
            const normalizedProviderState = normalizeSidebarProviderState(providerState);
            const providerSummaries: SidebarLLMProviderSummary[] = normalizedProviderState.providers.length > 0
                ? normalizedProviderState.providers
                : providers.map((provider): SidebarLLMProviderSummary => ({
                    name: provider.name,
                    url: (provider as any).url || (provider as any).URL || '',
                    isHubService: !!(provider as any).is_hub_service || !!(provider as any).IsHubService,
                    supportsVision: !!(provider as any).supports_vision || !!(provider as any).SupportsVision,
                })).filter((provider) => !!provider.name);
            const legacyCurrentProviderName = selectSidebarCurrentProvider(
                providerSummaries,
                normalizedProviderState.current || selectedProvider || providers[0]?.name || '',
                normalizedMap,
            );
            const turnSummaries = llmProfilePanelState ? {
                assistant: llmProfilePanelState.assistant,
                coding: llmProfilePanelState.coding,
                foreground: llmProfilePanelState.foreground,
            } : null;
            const usageForProfile = (profile: '' | 'assistant' | 'coding' | 'foreground') => {
                const summary = profile === 'coding'
                    ? llmProfilePanelState?.coding
                    : profile === 'foreground'
                        ? llmProfilePanelState?.foreground
                        : profile === 'assistant'
                            ? llmProfilePanelState?.assistant
                            : null;
                const providerID = String(summary?.provider_id ?? summary?.providerID ?? '').trim();
                const providerName = String(summary?.provider_name ?? summary?.providerName ?? '').trim() || legacyCurrentProviderName;
                const numbers = summary && providerID && profile
                    ? (profile === 'foreground'
                        ? sumSidebarProviderProfiles(profileUsage, providerID, workbenchTurnUsageProfiles)
                        : sumSidebarProfileUsage(profileUsage, profile, providerID))
                    : getSidebarUsageForProvider(normalizedMap, providerName);
                return { summary, providerID, providerName, numbers };
            };
            // The switcher writes the assistant or coding assignment. The card
            // meter follows the role that actually recorded the calls.
            const editorProfile = sidebarEditorUsageProfile(activeExecutionProfile);
            const editor = usageForProfile(editorProfile);
            const workbenchProfile = sidebarTurnUsageProfile(activeExecutionProfile, turnSummaries);
            const contacted = workbenchProfile !== '' && workbenchProfile !== editorProfile
                ? usageForProfile(workbenchProfile)
                : null;
            let hubStatus: Awaited<ReturnType<typeof GetHubLLMServiceStatus>> | null = null;
            try {
                hubStatus = await callBackend(() => GetHubLLMServiceStatus());
            } catch {
                hubStatus = null;
            }
            const hubServiceURL = normalizeProviderURL(hubStatus?.hub_llm_base_url);
            const describeUsage = (picked: ReturnType<typeof usageForProfile>) => {
                // Names are editable and therefore not stable identifiers. Prefer
                // the profile's provider ID so vision state cannot be taken from
                // another provider that happens to share the same name.
                const provider = picked.providerID
                    ? providerSummaries.find((item) => item.id === picked.providerID)
                        ?? providerSummaries.find((item) => item.name === picked.providerName)
                    : providerSummaries.find((item) => item.name === picked.providerName);
                const providerURL = normalizeProviderURL(provider?.url);
                const summaryVision = picked.summary?.supports_vision === true || picked.summary?.supportsVision === true;
                return {
                    provider: picked.providerName,
                    isHubService: !!provider?.isHubService || (!!hubServiceURL && !!providerURL && hubServiceURL === providerURL),
                    supportsVision: picked.summary ? summaryVision : provider?.supportsVision === true,
                    ...picked.numbers,
                };
            };
            const hubCredits = normalizeSidebarHubCredits(hubStatus);
            if (refreshSeq !== sidebarTokenUsageSeqRef.current) return;
            // These three live in the sidebar store. App does not subscribe,
            // so a poll re-renders the status card and not the rest of the
            // tree. The poll runs every 60s while idle and every 10s while an
            // agent is calling the model. A poll that returns the same content
            // keeps the previous reference and notifies nobody. The comparison
            // is conservative: when it cannot prove the content is unchanged
            // it updates, so no update is ever hidden.
            const nextUsage = {
                ...describeUsage(editor),
                ...(contacted ? { contacted: describeUsage(contacted) } : {}),
            };
            setSidebarUsage(nextUsage);
            setSidebarCredits(hubCredits);
            setSidebarProviders(providerSummaries);
        } catch {
            if (refreshSeq !== sidebarTokenUsageSeqRef.current) return;
            setSidebarUsage({ provider: '', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0, localCacheRequests: 0, localCacheHits: 0 });
            setSidebarCredits(null);
            setSidebarProviders([]);
        }
    }, [activeExecutionProfile, llmProfilePanelState, normalizeSidebarProviderState, providers, selectedProvider]);

    useEffect(() => {
        const delayedRefreshTimers = new Set<number>();
        const queueDelayedRefresh = (delayMs: number) => {
            const timer = window.setTimeout(() => {
                delayedRefreshTimers.delete(timer);
                void refreshSidebarTokenUsage();
            }, delayMs);
            delayedRefreshTimers.add(timer);
        };
        void refreshSidebarTokenUsage();
        // Debounce token usage change events: during an active agent loop, the
        // "llm-token-usage-changed" event fires after EVERY LLM call (potentially
        // every 3-10 seconds). Each refresh triggers GetMaclawLLMProviders →
        // syncHubLLMServiceStatusIntoConfig → Hub HTTP request. Without debounce,
        // a 20-iteration agent loop generates 20 Hub requests in rapid succession.
        // With debounce, we coalesce them into at most one refresh per 10 seconds.
        let tokenUsageDebounceTimer: number | undefined;
        const onTokenUsageChanged = () => {
            if (tokenUsageDebounceTimer !== undefined) {
                window.clearTimeout(tokenUsageDebounceTimer);
            }
            tokenUsageDebounceTimer = window.setTimeout(() => {
                tokenUsageDebounceTimer = undefined;
                void refreshSidebarTokenUsage();
            }, 10_000);
        };
        const offTokenUsageChanged = safeEventsOn("llm-token-usage-changed", onTokenUsageChanged);
        const offHubLLMServiceChanged = safeEventsOn("hub-llm-service-changed", () => {
            // hub-llm-service-changed is rare (redeem, provider switch) — refresh immediately.
            void refreshSidebarTokenUsage();
        });
        const stopUsagePoll = startVisibleInterval(() => { void refreshSidebarTokenUsage(); }, 60 * 1000);
        return () => {
            sidebarTokenUsageSeqRef.current += 1;
            stopUsagePoll();
            if (tokenUsageDebounceTimer !== undefined) window.clearTimeout(tokenUsageDebounceTimer);
            delayedRefreshTimers.forEach((timer) => window.clearTimeout(timer));
            if (typeof offTokenUsageChanged === 'function') offTokenUsageChanged(); else safeEventsOff("llm-token-usage-changed");
            if (typeof offHubLLMServiceChanged === 'function') offHubLLMServiceChanged(); else safeEventsOff("hub-llm-service-changed");
        };
    }, [refreshSidebarTokenUsage]);

    const handleLLMProviderChanged = useCallback(() => {
        void refreshSidebarTokenUsage();
        // Provider management can make a just-tested provider eligible for
        // execution profiles. Refresh this independent, filtered directory
        // directly instead of relying solely on the asynchronous Wails event.
        void refreshLLMProfilePanelState();
        void callBackend(() => LoadConfigForUI()).then((freshConfig) => setConfig(freshConfig)).catch((err) => {
            console.warn('Failed to reload config after LLM provider change:', err);
        });
    }, [refreshLLMProfilePanelState, refreshSidebarTokenUsage]);

    const openHubCreditsPage = useCallback(() => {
        const url = buildHubCreditsURL((config as any)?.remote_hub_url, (config as any)?.remote_viewer_token, (config as any)?.remote_tenant_id, (config as any)?.remote_email, (config as any)?.remote_user_id, (config as any)?.remote_mobile);
        if (url) {
            safeBrowserOpenURL(url);
            return;
        }
        showAlert(localizeText('Hub URL is missing, so the Credits page cannot be opened.', 'Hub 地址缺失，暂时无法打开 Credits 页面。'));
    }, [config, lang, showAlert]);

    const handleHubCheckin = useCallback(async (): Promise<boolean> => {
        if (hubCheckinFlightRef.current) return false;
        hubCheckinFlightRef.current = true;
        const title = localizeText('Check-in', '\u7b7e\u5230', '\u7c3d\u5230');
        // The banner click used to finish in a short toast, which was easy to
        // miss after the card left. The progress alert stays up until the
        // result replaces it: dismissing it mid-request left a silent gap,
        // and a second click was swallowed.
        void showAlert(
            localizeText('Checking in\u2026', '\u6b63\u5728\u7b7e\u5230\u2026', '\u6b63\u5728\u7c3d\u5230\u2026'),
            title,
            { pending: true },
        );
        try {
            const result = await callBackend(() => CheckinHubLLMService());
            if (result?.success === false) {
                throw new Error(localizeText('Check-in failed', '\u7b7e\u5230\u5931\u8d25', '\u7c3d\u5230\u5931\u6557'));
            }
            let message = localizeText('Already checked in today', '\u4eca\u65e5\u5df2\u7b7e\u5230', '\u4eca\u65e5\u5df2\u7c3d\u5230');
            if (!result?.already_checked_in) {
                const credits = Math.round((Number(result?.credits_awarded) || 0) * 100) / 100;
                const days = Math.max(0, Math.trunc(Number(result?.checkin?.duration_days) || 0));
                message = days > 0 ? localizeText(
                    `Checked in! ${credits} credits awarded, valid for ${days} days`,
                    `\u7b7e\u5230\u6210\u529f\uff0c\u5df2\u5956\u52b1 ${credits} \u79ef\u5206\uff0c${days} \u5929\u5185\u6709\u6548`,
                    `\u7c3d\u5230\u6210\u529f\uff0c\u5df2\u734e\u52f5 ${credits} \u7a4d\u5206\uff0c${days} \u5929\u5167\u6709\u6548`,
                ) : localizeText(
                    `Checked in! ${credits} credits awarded`,
                    `\u7b7e\u5230\u6210\u529f\uff0c\u5df2\u5956\u52b1 ${credits} \u79ef\u5206`,
                    `\u7c3d\u5230\u6210\u529f\uff0c\u5df2\u734e\u52f5 ${credits} \u7a4d\u5206`,
                );
            }
            // Flip today's check-in to its claimed state right away; the status
            // refresh below reconciles the full balance view.
            updateSidebarCredits((prev) => prev && prev.checkin ? { ...prev, checkin: { ...prev.checkin, checkedInToday: true } } : prev);
            void refreshSidebarTokenUsage();
            await showAlert(message, title);
            return true;
        } catch (err: any) {
            const failed = localizeText('Check-in failed', '\u7b7e\u5230\u5931\u8d25', '\u7c3d\u5230\u5931\u6557');
            const detail = String(err?.message || '').trim();
            await showAlert(
                detail && detail !== failed
                    ? localizeText(`Check-in failed: ${detail}`, `\u7b7e\u5230\u5931\u8d25\uff1a${detail}`, `\u7c3d\u5230\u5931\u6557\uff1a${detail}`)
                    : failed,
                title,
            );
            return false;
        } finally {
            hubCheckinFlightRef.current = false;
        }
    }, [localizeText, refreshSidebarTokenUsage, showAlert]);
    hubCheckinFromNavRef.current = handleHubCheckin;

    const openServiceRedeemPage = useCallback(() => {
        setNavTabNow('settings');
        selectSettingsTab('redeem');
    }, [selectSettingsTab]);

    const openLLMSettingsPage = useCallback(() => {
        setNavTabNow('settings');
        selectSettingsTab('llm');
    }, [selectSettingsTab]);

    const openIMSettingsPage = useCallback(() => {
        setNavTabNow('settings');
        selectSettingsTab('im');
    }, [selectSettingsTab]);

    const maclawLLMOnlineRef = useRef(maclawLLMOnline);
    maclawLLMOnlineRef.current = maclawLLMOnline;
    useEffect(() => () => { resetSidebarUsage(); }, []);

    const handleQuickSwitchProvider = useCallback((providerName: string) => {
        // Optimistic update: immediately show new provider name in sidebar
        patchSidebarUsage({ provider: providerName });
        // Switching main provider clears sticky multi-model council on backend.
        setMoaSession(prev => ({ ...prev, active: false }));
        callBackend(() => PatchConfigFields({ maclaw_llm_current_provider: providerName })).then((saved) => {
            setConfig(new corelib.AppConfig(saved));
            // Refresh sidebar display with authoritative data from backend
            void refreshSidebarTokenUsage();
            // Toast notification
            const shownProvider = presetProviderDisplayName(lang, providerName);
            const toastMsg = localizeText(
                `Switched to "${shownProvider}". Takes effect from the next request.`,
                `已切换为「${providerName}」，将从下一个请求开始生效`,
                `已切換為「${providerName}」，將從下一個請求開始生效`,
            );
            showToastMessage?.(toastMsg);
        }).catch((err) => {
            console.error('Failed to switch LLM provider:', err);
            // Revert optimistic update on failure
            void refreshSidebarTokenUsage();
            const errMsg = localizeText(
                `Failed to switch provider: ${err}`,
                `切换服务商失败：${err}`,
                `切換服務商失敗：${err}`,
            );
            showAlert(errMsg);
        });
    }, [lang, refreshSidebarTokenUsage, showAlert]);

    // Sidebar model quick-switch: options + current model for the active provider.
    const [sidebarModelOptions, setSidebarModelOptions] = useState<string[]>([]);
    const [sidebarCurrentModel, setSidebarCurrentModel] = useState('');
    const [sidebarModelsLoading, setSidebarModelsLoading] = useState(false);
    const sidebarModelsSeqRef = useRef(0);

    const lookupProviderSnapshot = useCallback((providerName: string) => {
        const snap = getSidebarUsage();
        const name = String(providerName || '').trim();
        const listed = providersAvailableForSwitch(maclawLLMOnlineRef.current, snap);
        return snap.providers.find((p) => p.name === name)
            || listed.find((p) => p.name === name)
            || null;
    }, []);

    // The provider name and the summary list live in the sidebar store, so a
    // token-count poll does not re-render App. This effect still resets the
    // model catalog when the provider name changes, and seeds the configured
    // model when summaries arrive for the same provider.
    useEffect(() => {
        const resetCatalog = (name: string) => {
            const current = lookupProviderSnapshot(name);
            const configured = String(current?.model || '').trim();
            setSidebarCurrentModel(configured);
            setSidebarModelOptions(buildSidebarModelOptions({
                configuredModel: configured,
                cachedModels: current?.models,
            }));
            sidebarModelsSeqRef.current += 1;
            setSidebarModelsLoading(false);
        };
        const seedCatalog = (name: string) => {
            const current = lookupProviderSnapshot(name);
            const configured = String(current?.model || '').trim();
            if (!configured) return;
            setSidebarCurrentModel((prev) => (prev === configured ? prev : configured));
            setSidebarModelOptions((prev) => {
                if (prev.length === 0) {
                    return buildSidebarModelOptions({
                        configuredModel: configured,
                        cachedModels: current?.models,
                    });
                }
                if (prev.includes(configured)) return prev;
                return buildSidebarModelOptions({
                    configuredModel: configured,
                    cachedModels: current?.models,
                    fetchedModels: prev,
                });
            });
        };
        let prevName = getSidebarUsage().usage.provider;
        let prevProviders = getSidebarUsage().providers;
        resetCatalog(prevName);
        seedCatalog(prevName);
        return subscribeSidebarUsage(() => {
            const snap = getSidebarUsage();
            const name = snap.usage.provider;
            if (name !== prevName) {
                prevName = name;
                prevProviders = snap.providers;
                resetCatalog(name);
                seedCatalog(name);
                return;
            }
            if (snap.providers !== prevProviders) {
                prevProviders = snap.providers;
                seedCatalog(name);
            }
        });
    }, [lookupProviderSnapshot]);

    const refreshSidebarModelOptions = useCallback(async () => {
        const seq = ++sidebarModelsSeqRef.current;
        const providerAtStart = getSidebarUsage().usage.provider;
        // Immediate local fallback so the open menu never shows another provider's models.
        const snapshot = lookupProviderSnapshot(providerAtStart);
        const snapshotConfigured = String(snapshot?.model || '').trim();
        setSidebarCurrentModel(snapshotConfigured);
        setSidebarModelOptions(buildSidebarModelOptions({
            configuredModel: snapshotConfigured,
            cachedModels: snapshot?.models,
        }));
        setSidebarModelsLoading(true);
        try {
            // Prefer full provider payload (includes key for fetch); summaries may omit secrets.
            const raw = await callBackend(() => GetMaclawLLMProviders()) as SidebarProviderStateWire;
            if (seq !== sidebarModelsSeqRef.current) return;
            const normalized = normalizeSidebarProviderState(raw);
            const currentName = normalized.current || providerAtStart;
            const list = (raw?.providers ?? raw?.Providers ?? []) as Array<Record<string, any>>;
            const wire = list.find((p) => String(p?.name ?? p?.Name ?? '') === currentName)
                || list.find((p) => String(p?.name ?? p?.Name ?? '') === providerAtStart);
            const summary = normalized.providers.find((p) => p.name === currentName)
                || normalized.providers.find((p) => p.name === providerAtStart);
            const configured = String(wire?.model ?? wire?.Model ?? summary?.model ?? snapshotConfigured).trim();
            const cached = Array.isArray(wire?.models ?? wire?.Models)
                ? (wire?.models ?? wire?.Models).map((m: any) => String(m || '').trim()).filter(Boolean)
                : (summary?.models || snapshot?.models || []);
            const url = String(wire?.url ?? wire?.URL ?? summary?.url ?? snapshot?.url ?? '').trim();
            const key = String(wire?.key ?? wire?.Key ?? '').trim();
            const protocol = String(wire?.protocol ?? wire?.Protocol ?? summary?.protocol ?? 'openai').trim() || 'openai';
            const agentType = String(wire?.agent_type ?? wire?.AgentType ?? summary?.agentType ?? 'openclaw').trim() || 'openclaw';
            const authType = String(wire?.auth_type ?? wire?.AuthType ?? summary?.authType ?? '').trim().toLowerCase();
            const isManagedAuth = authType === 'oauth' || authType === 'sso';
            const isHub = !!(summary?.isHubService || wire?.is_hub_service || wire?.IsHubService);

            let fetched: string[] = [];
            if (url && (key || isManagedAuth || isHub)) {
                try {
                    const items = await callBackend(() => {
                        const fetchArgs: [string, string, string, string, string?] = [url, key, protocol, agentType];
                        const fetchProviderName = providerNameForModelFetch(currentName);
                        if (fetchProviderName) fetchArgs.push(fetchProviderName);
                        return FetchProviderModels(...fetchArgs);
                    }) as Array<{ id?: string; name?: string }>;
                    if (seq !== sidebarModelsSeqRef.current) return;
                    fetched = (items || []).map((m) => String(m?.id || m?.name || '').trim()).filter(Boolean);
                } catch {
                    // Fall back to configured / cached models below.
                    fetched = [];
                }
            }

            if (seq !== sidebarModelsSeqRef.current) return;
            const catalogInput = {
                configuredModel: configured,
                cachedModels: cached,
                fetchedModels: fetched,
            };
            const options = isQoderProvider(currentName)
                ? replaceCachedModelsWithLiveCatalog(catalogInput)
                : buildSidebarModelOptions(catalogInput);
            setSidebarCurrentModel(configured);
            setSidebarModelOptions(options);
        } catch {
            if (seq !== sidebarModelsSeqRef.current) return;
            const current = lookupProviderSnapshot(providerAtStart);
            const configured = String(current?.model || snapshotConfigured).trim();
            setSidebarCurrentModel(configured);
            setSidebarModelOptions(buildSidebarModelOptions({
                configuredModel: configured,
                cachedModels: current?.models,
            }));
        } finally {
            if (seq === sidebarModelsSeqRef.current) setSidebarModelsLoading(false);
        }
    }, [
        normalizeSidebarProviderState,
        lookupProviderSnapshot,
    ]);

    const handleQuickSwitchModel = useCallback((modelId: string) => {
        const next = String(modelId || '').trim();
        if (!next) return;
        const previous = sidebarCurrentModel;
        setSidebarCurrentModel(next);
        setSidebarModelOptions((prev) => (
            prev.includes(next) ? prev : buildSidebarModelOptions({ configuredModel: next, fetchedModels: prev })
        ));
        callBackend(() => SetMaclawLLMCurrentModel(next)).then(() => {
            void refreshSidebarTokenUsage();
            const toastMsg = localizeText(
                `Model switched to "${next}". Takes effect from the next request.`,
                `已切换模型为「${next}」，将从下一个请求开始生效`,
                `已切換模型為「${next}」，將從下一個請求開始生效`,
            );
            showToastMessage?.(toastMsg);
        }).catch((err) => {
            console.error('Failed to switch LLM model:', err);
            setSidebarCurrentModel(previous);
            void refreshSidebarTokenUsage();
            void refreshSidebarModelOptions();
            const errMsg = localizeText(
                `Failed to switch model: ${err}`,
                `切换模型失败：${err}`,
                `切換模型失敗：${err}`,
            );
            showAlert(errMsg);
        });
    }, [lang, refreshSidebarTokenUsage, refreshSidebarModelOptions, showAlert, sidebarCurrentModel]);

    // The old provider/model fields above remain temporarily for legacy status
    // refreshes. All visible quick writes below are profile-scoped and never
    // call PatchConfigFields/SetMaclawLLMCurrentModel.
    const quickWriteProfile = quickModelWriteProfile(activeExecutionProfile);
    const activeProfileSummary = useMemo(() => {
        return quickWriteProfile === 'coding'
            ? (llmProfilePanelState?.coding ?? null)
            : (llmProfilePanelState?.assistant ?? null);
    }, [llmProfilePanelState, quickWriteProfile]);
    const effectiveProfileProviderID = String(activeProfileSummary?.provider_id ?? activeProfileSummary?.providerID ?? '').trim();
    const selectedQuickProviderID = quickDraftProvider?.profile === quickWriteProfile
        ? quickDraftProvider.providerID
        : effectiveProfileProviderID;
    const quickProfileProvider = useMemo((): SidebarLLMProviderSummary | null => {
        if (!activeProfileSummary) return null;
        const id = selectedQuickProviderID;
        const name = String(activeProfileSummary.provider_name ?? activeProfileSummary.providerName ?? '').trim();
        const provider = (llmProfilePanelState?.providers || []).find((item: any) => String(item?.id ?? item?.ID ?? '').trim() === id);
        if (!provider && !name) return null;
        return {
            id,
            name: String(provider?.name ?? provider?.Name ?? name).trim(),
            url: '',
            isHubService: !!(provider?.is_hub_service ?? provider?.isHubService),
            supportsVision: provider?.supports_vision === true || provider?.supportsVision === true,
            model: String(activeProfileSummary.model ?? '').trim(),
            models: Array.isArray(provider?.models ?? provider?.Models) ? (provider?.models ?? provider?.Models) : [],
            configured: String(activeProfileSummary.health ?? '') !== 'invalid',
        };
    }, [activeProfileSummary, llmProfilePanelState, selectedQuickProviderID]);
    const quickModelRaw = selectedQuickProviderID === effectiveProfileProviderID
        ? String(activeProfileSummary?.model ?? '').trim()
        : '';
    const quickModel = quickProfileProvider?.isHubService
        ? (capabilityBandName(quickModelRaw) || quickModelRaw)
        : quickModelRaw;
    const contactedProfileSummary = contactedProfileForExecution(
        activeExecutionProfile,
        llmProfilePanelState ? {
            assistant: llmProfilePanelState.assistant,
            coding: llmProfilePanelState.coding,
            foreground: llmProfilePanelState.foreground,
        } : null,
    );
    const contactedProviderID = contactedProfileProviderID(contactedProfileSummary);
    const contactedProviderName = contactedProfileProviderName(contactedProfileSummary);
    const contactedModelId = contactedProfileModel(contactedProfileSummary);
    const contactedProviderRecord = (llmProfilePanelState?.providers || []).find((provider: any) => {
        const id = String(provider?.id ?? provider?.ID ?? '').trim();
        return !!contactedProviderID && id === contactedProviderID;
    });
    const contactedIsHubService = !!(contactedProviderRecord?.is_hub_service ?? contactedProviderRecord?.isHubService);
    const quickModelOptions = useMemo(() => {
        // Official model names are the four aliases. A live catalog must not
        // swap them for whatever upstream ids the hub advertised this request.
        if (quickProfileProvider?.isHubService) return hubOfficialModelAliases();
        const catalogInput = {
            configuredModel: quickModel,
            cachedModels: quickProfileProvider?.models,
            fetchedModels: quickFetchedModelsByProvider[selectedQuickProviderID],
        };
        return isQoderProvider(quickProfileProvider?.name)
            ? replaceCachedModelsWithLiveCatalog(catalogInput)
            : buildSidebarModelOptions(catalogInput);
    }, [quickFetchedModelsByProvider, quickModel, quickProfileProvider?.isHubService, quickProfileProvider?.models, quickProfileProvider?.name, selectedQuickProviderID]);
    const quickModelMultipliers = quickModelMultipliersByProvider[selectedQuickProviderID] ?? EMPTY_MODEL_MULTIPLIERS;
    const quickProfileProviders = useMemo((): SidebarLLMProviderSummary[] => {
        const providers = (llmProfilePanelState?.providers || []).map((provider: any) => ({
            id: String(provider?.id ?? provider?.ID ?? '').trim() || undefined,
            name: String(provider?.name ?? provider?.Name ?? '').trim(),
            url: '',
            isHubService: !!(provider?.is_hub_service ?? provider?.isHubService),
            supportsVision: provider?.supports_vision === true || provider?.supportsVision === true,
            model: String(provider?.model ?? provider?.Model ?? '').trim() || undefined,
            models: Array.isArray(provider?.models ?? provider?.Models) ? (provider?.models ?? provider?.Models) : [],
            configured: true,
        })).filter((provider: SidebarLLMProviderSummary) => !!provider.id && !!provider.name);
        // The shared picker treats its first provider as the current context.
        // A draft stays first while a provider switch is still saving.
        return providers.sort((a: SidebarLLMProviderSummary, b: SidebarLLMProviderSummary) => {
            if (a.id === selectedQuickProviderID) return -1;
            if (b.id === selectedQuickProviderID) return 1;
            return a.name.localeCompare(b.name);
        });
    }, [llmProfilePanelState, selectedQuickProviderID]);
    useEffect(() => {
        // A draft only mirrors the provider shown while its model list or save
        // is still catching up. A new profile snapshot makes that draft stale.
        // A selection already written by QuickSave stays on the profile.
        pendingCatalogApplyRef.current = null;
        setQuickDraftProvider(null);
        setQuickModelsLoadingForProviderID('');
    }, [activeExecutionProfile, llmProfilePanelState?.revision]);
    const dismissQuickProfileProviderDraft = useCallback(() => {
        // Closing the menu cancels a provider that is still waiting on its
        // catalog. A save already in flight, or one that finished, is kept.
        pendingCatalogApplyRef.current = null;
        if (!quickProfileSavePending) setQuickDraftProvider(null);
    }, [quickProfileSavePending]);
    const refreshQuickProfileModels = useCallback((providerID: string) => {
        providerID = String(providerID || '').trim();
        if (!providerID) return;
        // A newer fetch for this provider replaces an older one. Do not key this
        // off the panel read sequence: a quick save bumps that sequence and would
        // drop the catalog the open menu is waiting on.
        const fetchKey = providerID;
        const requestSeq = ++quickModelFetchSeqRef.current;
        catalogTokenByProviderRef.current.set(providerID, requestSeq);
        setQuickModelsLoadingForProviderID(providerID);
        // The profile directory intentionally omits endpoints and credentials.
        // Resolve them in the backend by stable provider ID, then merge its
        // catalog into the shared directory. A newer token for this provider
        // drops an older response.
        let request = quickModelFetchesRef.current.get(fetchKey);
        if (!request) {
            request = callBackend(() => FetchMaclawLLMProfileModels(providerID));
            quickModelFetchesRef.current.set(fetchKey, request);
            void request.finally(() => {
                if (quickModelFetchesRef.current.get(fetchKey) === request) {
                    quickModelFetchesRef.current.delete(fetchKey);
                }
            }).catch(() => {
                // The request's consumer below deliberately falls back to the
                // cached catalog. Consume this bookkeeping branch too so a
                // rejected Wails call never becomes an unhandled rejection.
            });
        }
        void request.then((items: any) => {
            if (catalogTokenByProviderRef.current.get(providerID) !== requestSeq) return;
            const providerRecord = (llmProfilePanelStateRef.current?.providers || []).find((item: any) => String(item?.id ?? item?.ID ?? '').trim() === providerID);
            const providerIsHub = !!(providerRecord?.is_hub_service ?? providerRecord?.isHubService);
            if (providerIsHub) {
                const waiting = pendingCatalogApplyRef.current;
                if (waiting && waiting.providerID === providerID) {
                    pendingCatalogApplyRef.current = null;
                    commitQuickProfileSelectionRef.current(waiting.profile, providerID, capabilityBandName(String(providerRecord?.model ?? providerRecord?.Model ?? '')) || 'auto');
                }
                return;
            }
            const fetched = Array.isArray(items)
                ? items.map((item) => String(item?.id ?? item?.ID ?? item?.name ?? item?.Name ?? '').trim()).filter(Boolean)
                : [];
            setQuickModelMultipliersByProvider((previous) => ({
                ...previous,
                [providerID]: multipliersFromModelItems(Array.isArray(items) ? items : []),
            }));
            if (fetched.length > 0) {
                setQuickFetchedModelsByProvider((previous) => ({ ...previous, [providerID]: fetched }));
            }
            const waiting = pendingCatalogApplyRef.current;
            if (waiting && waiting.providerID === providerID && fetched.length > 0) {
                pendingCatalogApplyRef.current = null;
                commitQuickProfileSelectionRef.current(waiting.profile, providerID, fetched[0]);
            }
        }).catch(() => {
            // The menu already has the configured/cached catalog. A failed live
            // refresh should not interrupt an otherwise valid model change.
        }).finally(() => {
            if (catalogTokenByProviderRef.current.get(providerID) === requestSeq) {
                setQuickModelsLoadingForProviderID('');
            }
        });
    }, []);
    refreshQuickProfileModelsRef.current = refreshQuickProfileModels;
    activeExecutionProfileRef.current = activeExecutionProfile;
    const handleOpenProfileModelMenu = useCallback(() => {
        const profile = quickWriteProfile;
        const providerID = selectedQuickProviderID;
        if (!providerID) return;
        if (profile === 'coding' && activeProfileSummary?.inherit_assistant === true) {
            openLLMSettingsPage();
            return;
        }
        refreshQuickProfileModels(providerID);
    }, [activeProfileSummary?.inherit_assistant, openLLMSettingsPage, quickWriteProfile, refreshQuickProfileModels, selectedQuickProviderID]);
    const commitQuickProfileSelection = useCallback((profile: AIExecutionProfile, providerID: string, model: string, revisionOverride?: string) => {
        model = String(model || '').trim();
        providerID = String(providerID || '').trim();
        const revision = String(revisionOverride || llmProfilePanelState?.revision || '').trim();
        if (!model || !providerID || !revision || (profile !== 'assistant' && profile !== 'coding')) return;
        // An explicit model wins over a catalog id that has not been written yet.
        pendingCatalogApplyRef.current = null;
        if (quickProfileSavePending && !revisionOverride) {
            queuedQuickSelectionRef.current = { profile, providerID, model };
            return;
        }
        if (profile === 'coding' && activeProfileSummary?.inherit_assistant === true) {
            openLLMSettingsPage();
            return;
        }
        const saveSeq = ++quickProfileSaveSeqRef.current;
        setQuickProfileSavePending(true);
        callBackend(() => QuickSaveMaclawLLMProfile(profile, providerID, model, revision)).then((next) => {
            if (saveSeq !== quickProfileSaveSeqRef.current) return;
            // The backend event normally schedules a fresh read too, but the
            // returned snapshot arrives first. Invalidate any in-flight health
            // result immediately so it cannot paint the previous assignment
            // over this authoritative post-save state.
            llmProfilePanelSeqRef.current += 1;
            setLLMProfilePanelState(next);
            setQuickDraftProvider(null);
            // QuickSave emits llm-profiles-changed. Its assignment refresh
            // then starts exactly one health probe for the new revision. Do
            // not start another one here: it would immediately be invalidated
            // by that event refresh and can consume a duplicate network check.
            void refreshSidebarTokenUsage();
            const queued = queuedQuickSelectionRef.current;
            queuedQuickSelectionRef.current = null;
            const nextRevision = String(next?.revision ?? next?.Revision ?? '').trim();
            const followUp = queued && nextRevision && (queued.providerID !== providerID || queued.model !== model);
            if (!followUp) {
                // A coding quick switch latches a following review row on the
                // backend: the review model stays on the outgoing coding pair
                // and stops following. Say so — otherwise the review row's new
                // pin reads as a silent change. llmProfilePanelState here is
                // the pre-save snapshot (the callback keys on its revision).
                const reviewWasFollowing = profile === 'coding'
                    && llmProfilePanelState?.profiles?.coding?.inherit_assistant === true;
                const latchedReviewModel = reviewWasFollowing && next?.profiles?.coding?.inherit_assistant !== true
                    ? String(next?.profiles?.coding?.model || '').trim()
                    : '';
                if (latchedReviewModel) {
                    showToastMessage?.(localizeText(
                        `Switched to "${model}". The review model stays on "${latchedReviewModel}" and no longer follows the coding model; re-enable following in model assignments.`,
                        `已切换为「${model}」。审查模型保持在「${latchedReviewModel}」，不再跟随编码；在「模型分配」里可重新开启跟随。`,
                        `已切換為「${model}」。審查模型保持在「${latchedReviewModel}」，不再跟隨編碼；在「模型分配」裡可重新開啟跟隨。`,
                    ));
                } else {
                    showToastMessage?.(localizeText(
                        `Switched to "${model}". Takes effect from the next request.`,
                        `已切换为「${model}」，将从下一个请求开始生效。`,
                        `已切換為「${model}」，將從下一個請求開始生效。`,
                    ));
                }
            }
            if (followUp && queued) {
                queueMicrotask(() => commitQuickProfileSelectionRef.current(queued.profile, queued.providerID, queued.model, nextRevision));
            }
        }).catch((err) => {
            if (saveSeq !== quickProfileSaveSeqRef.current) return;
            queuedQuickSelectionRef.current = null;
            const message = String(err || '');
            if (message.includes('follows assistant')) {
                openLLMSettingsPage();
                return;
            }
            showAlert(localizeText(`Failed to update model: ${message}`, `模型更新失败：${message}`, `模型更新失敗：${message}`));
            void refreshLLMProfilePanelState();
        }).finally(() => {
            if (saveSeq === quickProfileSaveSeqRef.current) setQuickProfileSavePending(false);
        });
    }, [activeProfileSummary, lang, llmProfilePanelState?.revision, openLLMSettingsPage, quickProfileSavePending, refreshLLMProfilePanelState, refreshSidebarTokenUsage, showAlert, showToastMessage]);
    commitQuickProfileSelectionRef.current = commitQuickProfileSelection;
    const handleProfileQuickSwitchProvider = useCallback((providerID: string) => {
        if (quickProfileSavePending) return;
        const profile = quickWriteProfile;
        if (profile === 'coding' && activeProfileSummary?.inherit_assistant === true) {
            openLLMSettingsPage();
            return;
        }
        // Provider display names are editable and can be duplicated. The
        // picker sends its stable id, with the name lookup retained only for
        // an older caller that did not yet have ids.
        const provider = quickProfileProviders.find((item) => item.id === providerID)
            ?? quickProfileProviders.find((item) => item.name === providerID);
        if (!provider?.id) return;
        const model = defaultModelForQuickProvider(provider);
        const sameAssignment = provider.id === effectiveProfileProviderID
            && model !== ''
            && model === String(activeProfileSummary?.model ?? '').trim();
        if (sameAssignment) {
            pendingCatalogApplyRef.current = null;
            refreshQuickProfileModels(provider.id);
            return;
        }
        setQuickDraftProvider({ profile, providerID: provider.id });
        refreshQuickProfileModels(provider.id);
        // Persist immediately so the next session reads this provider. When the
        // directory has no model yet, the catalog response applies the first id.
        // Closing the menu before that response cancels the apply.
        if (model) {
            pendingCatalogApplyRef.current = null;
            commitQuickProfileSelection(profile, provider.id, model);
        } else {
            pendingCatalogApplyRef.current = { profile, providerID: provider.id };
        }
    }, [activeProfileSummary, commitQuickProfileSelection, effectiveProfileProviderID, openLLMSettingsPage, quickProfileProviders, quickProfileSavePending, quickWriteProfile, refreshQuickProfileModels]);
    const handleProfileQuickSwitchModel = useCallback((modelId: string) => {
        const profile = quickWriteProfile;
        if (profile === 'coding' && activeProfileSummary?.inherit_assistant === true) {
            openLLMSettingsPage();
            return;
        }
        commitQuickProfileSelection(profile, selectedQuickProviderID, String(modelId || '').trim());
    }, [activeProfileSummary?.inherit_assistant, commitQuickProfileSelection, openLLMSettingsPage, quickWriteProfile, selectedQuickProviderID]);

    const openTaskModel = useOpenTaskModelChoice({
        projectPath: activeAssistantTask?.projectPath,
        providers: quickProfileProviders,
        lang,
        showToast: showToastMessage,
    });

    const refreshMoASession = useCallback(() => {
        callBackend(() => GetMoASessionState()).then((raw: any) => {
            const presets = Array.isArray(raw?.presets)
                ? raw.presets.filter((p: any) => p && typeof p === 'object')
                : [];
            setMoaSession({
                available: !!raw?.available,
                active: !!raw?.sticky,
                label: String(raw?.display_name || raw?.preset || '').trim() || undefined,
                preset: String(raw?.preset || '').trim() || undefined,
                presets,
            });
        }).catch(() => {
            setMoaSession({ available: false, active: false });
        });
    }, []);

    useEffect(() => {
        refreshMoASession();
        const off = safeEventsOn('moa-session-changed', () => refreshMoASession());
        return () => {
            if (typeof off === 'function') off();
            else safeEventsOff('moa-session-changed');
        };
    }, [refreshMoASession]);

    const handleToggleMoASticky = useCallback((on: boolean, presetId?: string) => {
        const op = on
            ? () => SetMoAStickyPreset(presetId && presetId !== '_default_' ? presetId : '_default_')
            : () => SetMoASticky(false);
        callBackend(op).then(() => {
            setMoaSession(prev => ({ ...prev, active: on, preset: on ? (presetId || prev.preset) : undefined }));
            const toastMsg = on
                ? localizeText('Multi-model council kept on for this session.', '已开启本会话多模型会诊', '已開啟本會話多模型會診')
                : localizeText('Multi-model council session mode turned off.', '已关闭本会话多模型会诊', '已關閉本會話多模型會診');
            showToastMessage?.(toastMsg);
            refreshMoASession();
        }).catch((err) => {
            const errMsg = localizeText(
                `Failed to toggle multi-model council: ${err}`,
                `切换多模型会诊失败：${err}`,
                `切換多模型會診失敗：${err}`,
            );
            showAlert(errMsg);
            refreshMoASession();
        });
    }, [lang, refreshMoASession, showAlert]);

    const openHubCardStorePage = useCallback(async () => {
        try {
            const freshConfig = await callBackend(() => LoadConfigForUI());
            const sourceConfig = freshConfig || config;
            const url = buildHubCardStoreURL((sourceConfig as any)?.remote_hub_url, (sourceConfig as any)?.remote_tenant_id, (sourceConfig as any)?.remote_email, (sourceConfig as any)?.remote_viewer_token, (sourceConfig as any)?.remote_hubcenter_url, (sourceConfig as any)?.remote_hub_id, undefined, (sourceConfig as any)?.remote_tenant_name, (sourceConfig as any)?.remote_user_id, (sourceConfig as any)?.remote_mobile);
            if (url) {
                safeBrowserOpenURL(url);
                return;
            }
            showAlert(localizeText('Hub URL is missing, so the card store cannot be opened.', 'Hub 地址缺失，暂时无法打开服务卡商店。', 'Hub 位址缺失，暫時無法打開服務卡商店。'));
        } catch (error) {
            showAlert(String(error || localizeText('Failed to open card store', '打开服务卡商店失败', '打開服務卡商店失敗')));
        }
    }, [config, lang, showAlert]);

    const openMaclawAppManualPage = useCallback(async () => {
        try {
            const freshConfig = await callBackend(() => LoadConfigForUI());
            const sourceConfig = freshConfig || config;
            const url = buildHubMaclawAppManualURL((sourceConfig as any)?.remote_hub_url, lang);
            if (url) {
                safeBrowserOpenURL(url);
                return;
            }
            showAlert(pickMiniAppLabel(lang, miniAppLabels.manualMissingHub));
        } catch (error) {
            showAlert(String(error || pickMiniAppLabel(lang, miniAppLabels.manualOpenFailed)));
        }
    }, [config, lang, showAlert]);

    const formatSidebarCredit = useCallback((value: number) => {
        if (!Number.isFinite(value)) return '0';
        if (Math.abs(value) >= 1000) return sidebarNumFmt0.format(value);
        if (Math.abs(value) >= 10) return sidebarNumFmt1.format(value);
        return sidebarNumFmt2.format(value);
    }, []);

    const formatSidebarTokens = useCallback((value: number) => {
        if (!Number.isFinite(value) || value <= 0) return '0';
        if (value >= 1000000) return `${(value / 1000000).toFixed(value >= 10000000 ? 0 : 1)}M`;
        if (value >= 1000) return `${(value / 1000).toFixed(value >= 10000 ? 0 : 1)}K`;
        return String(value);
    }, []);

    const formatSidebarExpiry = useCallback((value?: string) => {
        if (!value) return '-';
        const d = new Date(value);
        if (Number.isNaN(d.getTime())) return value;
        return sidebarExpiryDateFormatter.format(d);
    }, []);

    const noHubAuthorizationText = localizeText('None', '无', '無');
    const longTermHubExpiryText = localizeText('Long-term', '长期', '長期');
    const unlimitedHubCreditText = localizeText('Unlimited', '无限', '無限');
    const freeUseHubCreditText = localizeText('Free use', '畅用', '暢用');

    const formatSidebarHubExpiry = useCallback((credits: SidebarHubCredits | null) => {
        if (!credits) return '-';
        if (!credits.authorized) return noHubAuthorizationText;
        if (!credits.expiresAt) return longTermHubExpiryText;
        return formatSidebarExpiry(credits.expiresAt);
    }, [formatSidebarExpiry, longTermHubExpiryText, noHubAuthorizationText]);

    const formatSidebarHubTotalCredits = useCallback((credits: SidebarHubCredits | null) => {
        if (!credits) return '-';
        if (!credits.authorized) return noHubAuthorizationText;
        if (credits.unlimited) return unlimitedHubCreditText;
        return formatSidebarCredit(credits.total);
    }, [formatSidebarCredit, noHubAuthorizationText, unlimitedHubCreditText]);

    const formatSidebarHubUsedCredits = useCallback((credits: SidebarHubCredits | null) => {
        if (!credits) return '-';
        if (!credits.authorized) return noHubAuthorizationText;
        return formatSidebarCredit(credits.used);
    }, [formatSidebarCredit, noHubAuthorizationText]);

    const activeRemoteSessionForTool = useMemo(() => {
        return remoteSessions.find((session) => {
            if (session.tool !== activeTool) return false;
            const status = String(session.status || session.summary?.status || "").toLowerCase();
            return !TERMINAL_SESSION_STATUSES.has(status);
        }) || null;
    }, [remoteSessions, activeTool]);

    // Track manageable background loops for the taskbar, and the scheduled
    // and passthrough counts for the sidebar badge. The counts do not copy
    // task prompts or command bodies. The badge stays on the rail after the
    // workbench unmounts, so this refresh must not stop when the user opens
    // 任务监控.
    const [sidebarBgLoops, setSidebarBgLoops] = useState<any[]>([]);
    const [sidebarScheduledCount, setSidebarScheduledCount] = useState(0);
    const [sidebarPassthroughCount, setSidebarPassthroughCount] = useState(0);
    useEffect(() => {
        let cancelled = false;
        let inFlight = false;
        const sameBackgroundLoops = (previous: any[], next: any[]): boolean => {
            if (previous === next) return true;
            if (!Array.isArray(previous) || !Array.isArray(next) || previous.length !== next.length) return false;
            for (let i = 0; i < previous.length; i += 1) {
                const a = previous[i];
                const b = next[i];
                if (a === b) continue;
                if (!a || !b) return false;
                if (a.id !== b.id || a.slot_kind !== b.slot_kind || a.description !== b.description
                    || a.iteration !== b.iteration || a.max_iter !== b.max_iter
                    || a.status !== b.status || a.runtime_status !== b.runtime_status
                    || a.session_id !== b.session_id || a.started_at !== b.started_at
                    || a.queued_count !== b.queued_count) {
                    return false;
                }
            }
            return true;
        };
        const refresh = async () => {
            if (inFlight) return;
            inFlight = true;
            try {
                const [loops, scheduled, passthrough] = await Promise.allSettled([
                    ListBackgroundLoops(),
                    fetchVisibleScheduledTaskCount(),
                    fetchPassthroughCommandCount(),
                ]);
                if (cancelled) return;
                if (loops.status === 'fulfilled') {
                    const next = Array.isArray(loops.value) ? loops.value : [];
                    setSidebarBgLoops(previous => sameBackgroundLoops(previous, next) ? previous : next);
                }
                if (scheduled.status === 'fulfilled') {
                    const next = Number.isFinite(scheduled.value) ? scheduled.value : 0;
                    setSidebarScheduledCount(previous => previous === next ? previous : next);
                }
                if (passthrough.status === 'fulfilled') {
                    const next = Number.isFinite(passthrough.value) ? passthrough.value : 0;
                    setSidebarPassthroughCount(previous => previous === next ? previous : next);
                }
            } finally {
                inFlight = false;
            }
        };
        void refresh();
        const cleanupLoops = safeEventsOn("background-loops-changed", refresh);
        const cleanupScheduled = safeEventsOn("scheduled-tasks-changed", refresh);
        const stopInterval = startVisibleInterval(() => { void refresh(); }, 5000);
        return () => {
            cancelled = true;
            stopInterval();
            if (typeof cleanupLoops === "function") cleanupLoops(); else safeEventsOff("background-loops-changed");
            if (typeof cleanupScheduled === "function") cleanupScheduled(); else safeEventsOff("scheduled-tasks-changed");
        };
    }, []);

    const activeBackgroundLoopCount = useMemo(() => countActiveBackgroundLoops(sidebarBgLoops), [sidebarBgLoops]);
    const scheduledTaskCount = sidebarScheduledCount;
    const passthroughTaskCount = sidebarPassthroughCount;

    const backgroundTaskCount = useMemo(
        () => activeBackgroundLoopCount + countLiveAISessions(remoteSessions),
        [remoteSessions, activeBackgroundLoopCount],
    );
    const workbenchTaskCounts = useMemo(
        () => ({
            background: backgroundTaskCount,
            scheduled: scheduledTaskCount,
            passthrough: passthroughTaskCount,
        }),
        [backgroundTaskCount, scheduledTaskCount, passthroughTaskCount],
    );

    // Windows taskbar overlay: how many tasks are still in progress. Zero
    // clears the badge. Bot tasks wait for config so a signed-out "local"
    // transcript is not counted. The push runs again once the main window is
    // ready, so a count that arrived before the taskbar button existed is
    // not dropped. Pushes are cosmetic and never block on failure.
    const taskbarBotAccess = botAccessEnabled;
    const taskbarBotTasks = useInProgressBotTaskCount(
        config === null ? '' : desktopBotAccountId(config),
        config !== null && taskbarBotAccess,
    );
    const taskbarInProgress = useMemo(
        () => taskbarInProgressCount({
            tasks: taskItems,
            signals: { busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask },
            botTasks: taskbarBotTasks,
            backgroundLoops: sidebarBgLoops,
            remoteSessions,
        }),
        [taskItems, busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask, taskbarBotTasks, sidebarBgLoops, remoteSessions],
    );
    useEffect(() => {
        // The Wails bridge can land after first paint (index.html polls up to
        // 4s for window.go), so a missing binding defers the push instead of
        // dropping it: a count that never changes again would otherwise never
        // reach the backend.
        const push = () => {
            try {
                const pushed = SetTaskbarBadgeCount(taskbarInProgress);
                if (pushed && typeof pushed.catch === 'function') pushed.catch(() => {});
            } catch {
                // Binding absent in embedded or test shells.
            }
        };
        const app = (globalThis as any).window?.go?.main?.App;
        if (app && typeof app.SetTaskbarBadgeCount === 'function') {
            push();
            return;
        }
        let tries = 0;
        let timer = 0;
        const pushWhenReady = () => {
            const ready = (globalThis as any).window?.go?.main?.App;
            if (!ready || typeof ready.SetTaskbarBadgeCount !== 'function') {
                if (++tries < 10) timer = window.setTimeout(pushWhenReady, 500);
                return;
            }
            push();
        };
        timer = window.setTimeout(pushWhenReady, 500);
        return () => window.clearTimeout(timer);
    }, [taskbarInProgress, mainWindowReadyForOverlays]);

    // USB companion display: mirror the same census the sidebar shows. Both
    // sides call the identical helpers (taskStatusBucketFor / live-running
    // signals), so the device cannot drift from the task list.
    const buddySnapshot = useMemo(
        () => buildBuddySnapshot(taskItems, { busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask }),
        [taskItems, busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask],
    );
    // Leftover has_output must not finish a steward task whose run is still live.
    const bubaoLivePaths = useMemo(
        () => bubaoLiveProjectPaths(taskItems, { busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask }),
        [taskItems, busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask],
    );
    useEffect(() => {
        const payload = JSON.stringify(buddySnapshot);
        let tries = 0;
        let timer = 0;
        const push = () => {
            const bridge = (globalThis as any).window?.go?.main?.App;
            if (!bridge || typeof bridge.BuddyPushSnapshot !== 'function') {
                if (++tries < 10) timer = window.setTimeout(push, 500);
                return;
            }
            try {
                const result = bridge.BuddyPushSnapshot(payload);
                if (result && typeof result.catch === 'function') result.catch(() => {});
            } catch {
                // Binding absent in embedded or test shells.
            }
        };
        // Coalesce bursts of task updates into one push; the Go runner adds
        // its own 200ms flush window on top of this debounce.
        timer = window.setTimeout(push, 250);
        return () => window.clearTimeout(timer);
    }, [buddySnapshot]);

    // Age labels ("12 分钟") change without a task-list edit. Push on a
    // half-minute tick; an unchanged label does not become a new state frame.
    // Skipped while hidden: the receiver dedupes frames, and the tick fires
    // once on visibility restore to refresh stale age labels.
    useEffect(() => {
        const stopBuddyTick = startVisibleInterval(() => {
            const payload = JSON.stringify(
                buildBuddySnapshot(
                    taskItems,
                    { busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask },
                    Date.now(),
                ),
            );
            const bridge = (globalThis as any).window?.go?.main?.App;
            if (!bridge || typeof bridge.BuddyPushSnapshot !== 'function') return;
            try {
                const result = bridge.BuddyPushSnapshot(payload);
                if (result && typeof result.catch === 'function') result.catch(() => {});
            } catch {
                // Binding absent in embedded or test shells.
            }
        }, 30_000);
        return () => stopBuddyTick();
    }, [taskItems, busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask]);

    useEffect(() => {
        const mood = activeAssistantTaskRunning ? 'busy' : 'idle';
        let tries = 0;
        let timer = 0;
        const push = () => {
            const bridge = (globalThis as any).window?.go?.main?.App;
            if (!bridge || typeof bridge.BuddyPushPet !== 'function') {
                if (++tries < 10) timer = window.setTimeout(push, 500);
                return;
            }
            try {
                const result = bridge.BuddyPushPet(mood);
                if (result && typeof result.catch === 'function') result.catch(() => {});
            } catch {
                // Binding absent in embedded or test shells.
            }
        };
        timer = window.setTimeout(push, 250);
        return () => window.clearTimeout(timer);
    }, [activeAssistantTaskRunning]);

    const buddyFocusSignals = useRef({ busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask });
    buddyFocusSignals.current = { busyTaskRuns, activeAssistantTaskRunning, activeAssistantTask };
    const activateTaskFromBuddy = useRef(activateTaskInstance);
    activateTaskFromBuddy.current = activateTaskInstance;
    const buddyConfirmTimer = useRef(0);
    useEffect(() => {
        const off = EventsOn('buddy:input', (payload: { gesture?: string; index?: number } | undefined) => {
            if (!payload) return;
            if (payload.gesture === 'confirm') {
                window.clearTimeout(buddyConfirmTimer.current);
                buddyConfirmTimer.current = 0;
                const target = buddyConfirmTarget(taskItemsRef.current, buddyFocusSignals.current);
                if (!target?.project_path) return;
                activateTaskFromBuddy.current(target.project_path, target);
                if (target.active_workflow?.pending_review) {
                    const projectPath = target.project_path;
                    buddyConfirmTimer.current = window.setTimeout(() => {
                        buddyConfirmTimer.current = 0;
                        window.dispatchEvent(new CustomEvent('buddy:confirm-review', {
                            detail: { projectPath },
                        }));
                    }, 400);
                }
                return;
            }
            if (payload.gesture !== 'tap') return;
            const target = buddyFocusTarget(taskItemsRef.current, buddyFocusSignals.current, payload.index);
            if (target?.project_path) activateTaskFromBuddy.current(target.project_path, target);
        });
        return () => {
            window.clearTimeout(buddyConfirmTimer.current);
            if (typeof off === 'function') off();
            else EventsOff('buddy:input');
        };
    }, []);

    // Show onboarding only after the environment-check completion path has
    // resized and painted the main workbench. The wizard is portaled to
    // document.body, so rendering it earlier would place it over the compact
    // environment-check shell.
    const onboardingRegCheckDone = useRef(false);
    useEffect(() => {
        if (onboardingRegCheckDone.current || !mainWindowReadyForOverlays || !hasLoadedOnboardingFlag(config) || remoteActivationStatus === null) return;
        onboardingRegCheckDone.current = true;
        if (shouldReopenOnboardingForInactiveHub(!!config?.onboarding_done, !!remoteActivationStatus.activated)) {
            requestOnboarding();
        }
    }, [config, mainWindowReadyForOverlays, remoteActivationStatus, requestOnboarding]);
    const hasActiveRemoteSessionForTool = !!activeRemoteSessionForTool;

    useEffect(() => {
        setProjectCurrentPage(1);
    }, [projectSearchKeyword, projectSortMode]);

    useEffect(() => {
        if (projectCurrentPage !== safeProjectCurrentPage) {
            setProjectCurrentPage(safeProjectCurrentPage);
        }
    }, [projectCurrentPage, safeProjectCurrentPage]);

    useEffect(() => {
        if (!config?.projects || config.projects.length === 0) {
            if (selectedProjectForLaunch !== "") setSelectedProjectForLaunch("");
            return;
        }
        const exists = config.projects.some((p: any) => p.id === selectedProjectForLaunch);
        if (!exists) {
            const fallback = config.projects.find((p: any) => p.id === config.current_project) || config.projects[0];
            setSelectedProjectForLaunch(fallback.id);
        }
    }, [config, selectedProjectForLaunch]);

    // Extract provider name from model name
    // Examples: "AICodeMirror-Claude" -> "AICodeMirror", "Doubao-Codex" -> "Doubao", "GLM" -> "GLM"
    const getProviderPrefix = (modelName: string): string => {
        // Match pattern like "Provider-Tool" (e.g., "AICodeMirror-Claude", "DeepSeek-Codex")
        const match = modelName.match(/^(.+?)-(Claude|Gemini|Codex)$/i);
        if (match) {
            return match[1];
        }
        // For names without tool suffix, return the full name as provider
        return modelName;
    };

    const handleApiKeyChange = (newKey: string) => {
        if (!config) return;
        setFetchedModelList([]);

        // Deep clone the entire config
        const configCopy = JSON.parse(JSON.stringify(config));

        // Get current model info
        const currentModel = configCopy[activeTool].models[activeTab];
        const currentModelName = currentModel.model_name;
        const isCurrentCustom = currentModel.is_custom;

        // Update current model's API key
        configCopy[activeTool].models[activeTab].api_key = newKey;

        const providerPrefix = getProviderPrefix(currentModelName);

        // Skip syncing for "Original" model and custom models
        if (providerPrefix !== "Original" && !isCurrentCustom) {
            TOOL_NAMES.forEach(tool => {
                if (configCopy[tool] && configCopy[tool].models && Array.isArray(configCopy[tool].models)) {
                    configCopy[tool].models.forEach((model: any, index: number) => {
                        if (tool === activeTool && index === activeTab) return;
                        if (model.is_custom) return;

                        const modelProvider = getProviderPrefix(model.model_name);
                        if (modelProvider === providerPrefix) {
                            configCopy[tool].models[index].api_key = newKey;
                        }
                    });
                }
            });
        }

        const newConfig = new corelib.AppConfig(configCopy);
        setConfig(newConfig);
    };

    const handleDeleteModel = () => {
        if (!config) return;
        const toolCfg = JSON.parse(JSON.stringify((config as any)[activeTool]));
        const modelToDelete = toolCfg.models[activeTab];
        if (modelToDelete.model_name === "Original") return;

        const message = t("confirmDeleteMessage").replace("{name}", getModelDisplayName(modelToDelete.model_name, lang));

        setConfirmDialog({
            show: true,
            title: t("confirmDelete"),
            message: message,
            onConfirm: () => {
                const newModels = toolCfg.models.filter((_: any, i: number) => i !== activeTab);
                const newConfig = new corelib.AppConfig({ ...config, [activeTool]: { ...toolCfg, models: newModels } });

                // Adjust active tab if it was the last one
                const newActiveTab = Math.max(0, activeTab - 1);
                setActiveTab(newActiveTab);

                setConfig(newConfig);
                setConfirmDialog({ ...confirmDialog, show: false });
                // We don't save immediately here to allow user to cancel or make other changes,
                // but the "Save Changes" button will call SaveConfig which triggers sync.
                // Actually, for sync to work, we need to save.
            }
        });
    };

    const handleModelUrlChange = (newUrl: string) => {
        if (!config) return;
        setFetchedModelList([]);
        const toolCfg = JSON.parse(JSON.stringify((config as any)[activeTool]));
        toolCfg.models[activeTab].model_url = newUrl;
        const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
        setConfig(newConfig);
    };

    // Get protocol type for current tool
    const getToolProtocol = (): 'anthropic' | 'gemini' | 'openai' => {
        if (activeTool === 'claude') {
            return 'anthropic';
        } else if (activeTool === 'gemini') {
            return 'gemini';
        } else {
            return 'openai'; // codex, opencode, codebuddy, iflow, kilo
        }
    };

    // Filter providers by current tool's protocol, excluding those already in the model list
    const getFilteredProviders = (): ProviderEndpoint[] => {
        const protocol = getToolProtocol();
        let filtered = knownProviderEndpoints.filter(p => p.protocol === protocol);

        if (providerFilter !== 'all') {
            filtered = filtered.filter(p => p.region === providerFilter);
        }

        // Exclude providers already used by another model to avoid duplicate custom tabs.
        if (config) {
            const toolCfg = (config as any)[activeTool];
            if (toolCfg?.models) {
                const existingNames = new Set(
                    toolCfg.models
                        .filter((_: any, idx: number) => idx !== activeTab)
                        .map((m: any) => (m.model_name || '').toLowerCase().trim())
                );
                filtered = filtered.filter(p => !existingNames.has(p.name.toLowerCase().trim()));
            }
        }

        return filtered;
    };

    // Confirm provider selection and fill URL
    const confirmProviderSelection = (provider?: ProviderEndpoint) => {
        const selectedProvider = provider || selectedProviderForUrl;
        if (selectedProvider) {
            if (config) {
                setFetchedModelList([]);
                const toolCfg = JSON.parse(JSON.stringify((config as any)[activeTool]));
                const currentModel = toolCfg.models?.[activeTab];
                if (currentModel) {
                    const oldName = currentModel.model_name;
                    currentModel.model_url = selectedProvider.url;
                    if (currentModel.is_custom) {
                        const otherNames = new Set(
                            toolCfg.models
                                .filter((_: any, idx: number) => idx !== activeTab)
                                .map((m: any) => (m.model_name || '').toLowerCase().trim())
                        );
                        const shouldUseProviderName = !oldName || /^Custom\d*$/i.test(oldName.trim());
                        if (shouldUseProviderName) {
                            let nextName = selectedProvider.name;
                            let suffix = 2;
                            while (otherNames.has(nextName.toLowerCase().trim())) {
                                nextName = `${selectedProvider.name} ${suffix}`;
                                suffix += 1;
                            }
                            currentModel.model_name = nextName;
                            if (toolCfg.current_model === oldName) {
                                toolCfg.current_model = nextName;
                            }
                        }
                    }
                    if (!currentModel.model_id) {
                        currentModel.model_id = getDefaultModelId(activeTool, selectedProvider.name);
                    }
                    if (activeTool === 'codex' && !currentModel.wire_api) {
                        currentModel.wire_api = 'responses';
                    }
                    const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
                    setConfig(newConfig);
                }
            } else {
                handleModelUrlChange(selectedProvider.url);
            }
            setShowProviderSelector(false);
            setSelectedProviderForUrl(null);
            setHoveredProvider(null);
        }
    };

    const handleModelNameChange = (name: string) => {
        if (!config) return;
        const toolCfg = JSON.parse(JSON.stringify((config as any)[activeTool]));
        const currentModel = toolCfg.models[activeTab];
        const oldName = currentModel.model_name;

        // Check for duplicate names (case-insensitive)
        const nameLower = name.toLowerCase().trim();
        const isDuplicate = toolCfg.models.some((m: any, idx: number) => {
            if (idx === activeTab) return false; // Skip current model
            return m.model_name.toLowerCase().trim() === nameLower;
        });

        if (isDuplicate) {
            // Show warning and don't update
            setStatus(localizeText(
                `Name "${name}" already exists, please use a different name`,
                `名称“${name}”已存在，请使用其他名称`,
                `名稱「${name}」已存在，請使用其他名稱`,
            ));
            return;
        }

        currentModel.model_name = name;

        // If the renamed model is the current_model, update current_model as well
        if (toolCfg.current_model === oldName) {
            toolCfg.current_model = name;
        }

        const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
        setConfig(newConfig);
    };

    const handleModelIdChange = (id: string) => {
        if (!config) return;
        const toolCfg = JSON.parse(JSON.stringify((config as any)[activeTool]));
        toolCfg.models[activeTab].model_id = id;
        const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
        setConfig(newConfig);
    };

    const handleWireApiChange = (api: string) => {
        if (!config) return;
        const toolCfg = JSON.parse(JSON.stringify((config as any)[activeTool]));
        toolCfg.models[activeTab].wire_api = api;
        const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
        setConfig(newConfig);
    };

    const getWireApiValue = () => {
        if (!config) return "";
        const model = (config as any)[activeTool]?.models?.[activeTab];
        const wireApi = model?.wire_api || "";
        return activeTool === "codex" && !wireApi ? "responses" : wireApi;
    };

    const getDefaultModelId = (tool: string, provider: string) => {
        const p = provider.toLowerCase();
        if (tool === "claude") {
            if (p.includes("glm")) return "glm-4.7";
            if (p.includes("kimi")) return "kimi-k2-thinking";
            if (p.includes("doubao")) return "doubao-seed-code-preview-latest";
            if (p.includes("minimax")) return "MiniMax-M2.1";
            if (p.includes("aigocode")) return "claude-3-5-sonnet-20241022";
            if (p.includes("aicodemirror")) return "Haiku";
            if (p.includes("coderelay")) return "claude-3-5-sonnet-20241022";
            if (p.includes("摩尔线程")) return "GLM-4.7";
            if (p.includes("快手")) return "kat-coder-pro-v1";
        } else if (tool === "gemini") {
            return "gemini-2.0-flash-exp";
        } else if (tool === "codex") {
            if (p.includes("tokenplan")) return "auto";
            if (p.includes("aigocode") || p.includes("aicodemirror") || p.includes("coderelay")) return "gpt-5.2-codex";
            if (p.includes("星辰大模型") || p.includes("xingchen")) return "TeleChat3-438B-A24B";
            if (p.includes("deepseek")) return "deepseek-chat";
            if (p.includes("glm")) return "glm-5.1";
            if (p.includes("doubao")) return "doubao-seed-code-preview-latest";
            if (p.includes("kimi")) return "kimi-for-coding";
            if (p.includes("minimax")) return "MiniMax-M2.1";
        } else if (tool === "opencode" || tool === "codebuddy" || tool === "iflow" || tool === "kilo") {
            if (p.includes("tokenplan")) return "auto";
            if (p.includes("星辰大模型") || p.includes("xingchen")) return "TeleChat3-438B-A24B";
            if (p.includes("deepseek")) return "deepseek-chat";
            if (p.includes("glm")) return "glm-5.1";
            if (p.includes("doubao")) return "doubao-seed-code-preview-latest";
            if (p.includes("kimi")) return "kimi-for-coding";
            if (p.includes("minimax")) return "MiniMax-M2.1";
            if (p.includes("摩尔线程")) return "GLM-4.7";
            if (p.includes("快手")) return "kat-coder-pro-v1";
        }
        return "";
    };

    const getKnownModelOptions = (tool: string, provider: string): { id: string; name?: string }[] => {
        const names = [provider, getProviderPrefix(provider)].filter(Boolean);
        const recommended = names.flatMap(name => recommendedModels[name] || []);
        const options = recommended.map(model => ({
            id: model.id,
            name: model.note ? `${model.id} (${localizeModelNote(lang, model.note)})` : model.id,
        }));
        const defaultId = getDefaultModelId(tool, provider);
        if (defaultId && !options.some(model => model.id === defaultId)) {
            options.unshift({ id: defaultId, name: defaultId });
        }
        return options;
    };

    const handleModelSwitch = (modelName: string) => {
        if (!config) return;

        const toolCfg = (config as any)[activeTool];
        if (!toolCfg || toolCfg.current_model === modelName) return;
        const targetModel = toolCfg.models.find((m: any) => m.model_name === modelName);
        if (modelName !== "Original" && (!targetModel || !targetModel.api_key || targetModel.api_key.trim() === "")) {
            setStatus(localizeText("Please configure API Key first!", "请先配置 API Key！", "請先配置 API Key！"));
            const idx = toolCfg.models.findIndex((m: any) => m.model_name === modelName);
            if (idx !== -1) setActiveTab(idx);

            setShowModelSettings(true);
            setTimeout(() => setStatus(""), 2000);
            return;
        }

        const newToolCfg = { ...toolCfg, current_model: modelName };
        const newConfig = new corelib.AppConfig({ ...config, [activeTool]: newToolCfg });
        setConfig(newConfig);
        setStatus(t("syncing"));
        callBackend(() => PatchConfigFields({ tool_current_model: { tool: activeTool, model: modelName } })).then((saved) => {
            setConfig(new corelib.AppConfig(saved));
            setStatus(t("switched"));
            setTimeout(() => setStatus(""), 1500);
        }).catch(err => {
            setStatus(localizeText("Error syncing: ", "同步失败：", "同步失敗：") + err);
        });
    };

    const getCurrentProject = () => {
        if (!config || !config.projects) return null;
        return config.projects.find((p: any) => p.id === config.current_project) || config.projects[0];
    };

    const handleProjectSwitch = (projectId: string) => {
        if (!config) return;
        const newConfig = new corelib.AppConfig({ ...config, current_project: projectId });
        setConfig(newConfig);
        setSelectedProjectForLaunch(projectId);
        setStatus(t("projectSwitched"));
        setTimeout(() => setStatus(""), 1500);
        void callBackend(() => PatchConfigFields({ current_project: projectId })).then((saved) => setConfig(new corelib.AppConfig(saved))).catch((err) => console.error('Failed to save current project:', err));
    };

    const handleSelectDir = () => {
        if (!config) return;
        callBackend(() => SelectProjectDir()).then((dir) => {
            if (dir && dir.length > 0) {
                const currentProj = getCurrentProject();
                if (!currentProj) return;
                const projects = config.projects || [];

                const newProjects = projects.map((p: any) =>
                    p.id === currentProj.id ? { ...p, path: dir } : p
                );

                const newConfig = new corelib.AppConfig({ ...config, projects: newProjects, project_dir: dir });
                setConfig(newConfig);
                setStatus(t("dirUpdated"));
                setTimeout(() => setStatus(""), 1500);
                void callBackend(() => PatchConfigFields({ projects: newProjects })).then((saved) => setConfig(new corelib.AppConfig(saved))).catch((err) => console.error('Failed to save project directory:', err));
            }
        });
    };

    const handleYoloChange = (checked: boolean) => {
        if (!config) return;
        const currentProj = getCurrentProject();
        if (!currentProj) return;
        const projects = config.projects || [];

        const newProjects = projects.map((p: any) =>
            p.id === currentProj.id ? { ...p, yolo_mode: checked } : p
        );

        const newConfig = new corelib.AppConfig({ ...config, projects: newProjects });
        setConfig(newConfig);
        setStatus(t("saved"));
        setTimeout(() => setStatus(""), 1500);
        void callBackend(() => PatchConfigFields({ projects: newProjects })).then((saved) => setConfig(new corelib.AppConfig(saved))).catch((err) => console.error('Failed to save project yolo mode:', err));
    };

    const openRemoteActivationModal = (toolName: string) => {
        const configuredHubCenterURL = config?.remote_hubcenter_url || "";
        const nextHubCenterURL = /(?:^|\/\/|\[)(?:127(?:\.\d{1,3}){3}|0\.0\.0\.0|::1|localhost)(?::|\]|\/|$)/i.test(configuredHubCenterURL) ? "" : configuredHubCenterURL;
        const nextEmail = config?.remote_email || "";
        setPendingRemoteLaunchTool(toolName);
        setRemoteActivationDraft({
            hub_id: (config as any)?.remote_hub_id || "",
            hub_url: config?.remote_hub_url || "",
            hubcenter_url: nextHubCenterURL,
            email: nextEmail,
        });
        setRemoteCenterHubs([]);
        setShowRemoteActivationModal(true);
        if (nextEmail.trim()) {
            void loadRemoteHubsFromCenter(nextHubCenterURL, nextEmail, false);
        }
    };

    const loadRemoteHubsFromCenter = async (centerURLArg?: string, emailArg?: string, notifyOnEmpty = true) => {
        const centerURL = (centerURLArg ?? remoteActivationDraft.hubcenter_url).trim();
        const email = (emailArg ?? remoteActivationDraft.email).trim();
        if (!email) {
            showToastMessage(t("remoteEmailRequired"), 3000);
            return;
        }
        setLoadingRemoteCenterHubs(true);
        try {
            const hubs = await callBackend(() => ListRemoteHubs(centerURL, email)) as RemoteCenterHubOption[];
            setRemoteCenterHubs(Array.isArray(hubs) ? hubs : []);
            if (Array.isArray(hubs) && hubs.length > 0) {
                setRemoteActivationDraft((prev) => {
                    const currentHubURL = prev.hub_url.trim().replace(/\/+$/, "");
                    if (!prev.hub_id.trim() && currentHubURL) {
                        const matched = hubs.find((hub) => String(hub.base_url || "").trim().replace(/\/+$/, "") === currentHubURL);
                        if (matched?.hub_id) {
                            return { ...prev, hub_id: matched.hub_id, hub_url: matched.base_url || prev.hub_url };
                        }
                    }
                    if (prev.hub_url.trim()) {
                        return prev;
                    }
                    return { ...prev, hub_id: hubs[0].hub_id || "", hub_url: hubs[0].base_url || "" };
                });
            } else if (notifyOnEmpty) {
                showToastMessage(t("remoteNoRegisteredHubs"), 3000);
            }
        } catch (err) {
            console.error("Failed to load remote hubs from center:", err);
            setRemoteCenterHubs([]);
            showToastMessage(formatText("remoteLoadHubListFailed", { error: String(err) }), 4000);
        } finally {
            setLoadingRemoteCenterHubs(false);
        }
    };

    const activateRemoteFromDialog = async () => {
        if (!config) return;
        const hubURL = remoteActivationDraft.hub_url.trim();
        const hubID = remoteActivationDraft.hub_id.trim();
        const hubCenterURL = remoteActivationDraft.hubcenter_url.trim();
        const safeHubCenterURL = /(?:^|\/\/|\[)(?:127(?:\.\d{1,3}){3}|0\.0\.0\.0|::1|localhost)(?::|\]|\/|$)/i.test(hubCenterURL) ? "" : hubCenterURL;
        const email = remoteActivationDraft.email.trim();
        const newConfig = new corelib.AppConfig({
            ...config,
            remote_hub_id: hubID,
            remote_hub_url: hubURL,
            remote_hubcenter_url: safeHubCenterURL,
            remote_email: email,
            remote_enabled: true,
        });
        setConfig(newConfig);
        const saved = await callBackend(() => PatchConfigFields({
            remote_hub_id: hubID,
            remote_hub_url: hubURL,
            remote_hubcenter_url: safeHubCenterURL,
            remote_email: email,
            remote_enabled: true,
        }));
        setConfig(new corelib.AppConfig(saved));
        const activated = await activateRemoteWithEmail();
        if (!activated) {
            return;
        }
        setShowRemoteActivationModal(false);
        if (pendingRemoteLaunchTool) {
            const tool = pendingRemoteLaunchTool;
            setPendingRemoteLaunchTool("");
            await quickStartRemoteSession(tool as any);
        }
    };

    const configForAddProjectRef = useRef(config);
    configForAddProjectRef.current = config;

    const handleAddNewProject = useCallback(async () => {
        const currentConfig = configForAddProjectRef.current;
        if (!currentConfig) return;

        const existingProjects = currentConfig.projects || [];
        let baseName = "Project";
        let newName = "";
        let i = 1;
        while (true) {
            newName = `${baseName} ${i}`;
            if (!existingProjects.some((p: any) => p.name === newName)) break;
            i++;
        }

        const homeDir = await callBackend(() => GetUserHomeDir());
        const newId = Math.random().toString(36).substr(2, 9);
        const newProject = {
            id: newId,
            name: newName,
            path: homeDir || "",
            yolo_mode: false
        };

        const newProjects = [...existingProjects, newProject];
        const newConfig = new corelib.AppConfig({ ...currentConfig, projects: newProjects });
        setConfig(newConfig);
        void callBackend(() => PatchConfigFields({ projects: newProjects })).then((saved) => setConfig(new corelib.AppConfig(saved))).catch((err) => console.error('Failed to save new project:', err));
        setStatus(t("saved"));
        setTimeout(() => setStatus(""), 1500);
    }, [t]);

    const handleOpenSubscribe = (modelName: string) => {
        const url = subscriptionUrls[modelName];
        if (url) {
            safeBrowserOpenURL(url);
        }
    };

    const save = () => {
        if (!config) return;

        // Sanitize: Ensure Custom models have a name (prevent empty tab button)
        const configCopy = JSON.parse(JSON.stringify(config));
        TOOL_NAMES.forEach(tool => {
            if (configCopy[tool] && configCopy[tool].models) {
                configCopy[tool].models.forEach((model: any) => {
                    if (model.is_custom && (!model.model_name || model.model_name.trim() === '')) {
                        model.model_name = 'Custom';
                    }
                });
            }
        });

        // Only patch the tool configs + active_tool that the Model Settings panel edits.
        // Using PatchConfigFields (atomic load→merge→save under configMu) instead of
        // Full-overwrite save eliminates the TOCTOU race where a stale frontend
        // snapshot overwrites backend-owned fields (credentials, LLM provider, onboarding).
        const patch: Record<string, any> = { active_tool: configCopy.active_tool };
        TOOL_NAMES.forEach(tool => {
            if (configCopy[tool]) {
                patch[tool] = configCopy[tool];
            }
        });

        setConfig(new corelib.AppConfig(configCopy));
        setStatus(t("saving"));
        callBackend(() => PatchConfigFields(patch)).then((saved) => {
            setConfig(new corelib.AppConfig(saved));
            setStatus(t("saved"));
            setTimeout(() => {
                setStatus("");
                setShowModelSettings(false);
            }, 1000);
        }).catch(err => {
            setStatus(localizeText("Error saving: ", "保存失败：", "儲存失敗：") + err);
        });
    };

    const performSendLog = async () => {
        const subject = t("sendLogSubject");
        const logContent = envLogs.join('\n');

        try {
            // Get correct OS info from backend with fallback
            let sysInfo = { os: "unknown", arch: "unknown", os_version: "unknown" };
            try {
                sysInfo = await GetSystemInfo();
            } catch (e) {
                console.error("GetSystemInfo failed:", e);
                // Fallback if backend call fails
                sysInfo.os = /mac/i.test(navigator.platform) ? "darwin" : navigator.platform;
            }

            // Pack log to zip
            const zipPath = await PackLog(logContent);

            // Show in folder
            await ShowItemInFolder(zipPath);

            // Prepare mailto body
            const instruction = localizeText(
                'Please attach the zip file (aicoder_log_....zip) from the opened folder to this email.\n\n',
                'Please attach the zip file (aicoder_log_....zip) from the opened folder to this email.\n\n',
                'Please attach the zip file (aicoder_log_....zip) from the opened folder to this email.\n\n',
            );

            const body = `Product: ${brandInfo?.displayName || 'MaClaw'}
Version: ${APP_VERSION}

System Information:
OS: ${sysInfo.os}
OS Version: ${sysInfo.os_version}
Architecture: ${sysInfo.arch}

${instruction}`;

            const mailtoLink = `mailto:znsoft@163.com?subject=${encodeURIComponent(subject)}&body=${encodeURIComponent(body)}`;

            await OpenSystemUrl(mailtoLink);
        } catch (e) {
            console.error("Failed to pack/send log:", e);
            showAlert("Failed to send log: " + e);
        }
    };

    // Hooks must run on every render before any early return (isLoading / !config).
    // Placing these after the loading gate caused: "Rendered more hooks than during
    // the previous render" → full black screen when env-check finished.
    const settingsTabOptions = useMemo(
        () => getSettingsTabOptions(lang, settingsTabVisibility),
        [lang, settingsTabVisibility],
    );
    const resolvedSettingsTab = useMemo(
        () => resolveSettingsTabId(settingsTab, settingsTabVisibility),
        [settingsTab, settingsTabVisibility],
    );
    // The panel's state and actions were fresh object literals on every App
    // render, so the panel could never be memoized: any unrelated App state
    // change handed it new props and re-rendered the whole assistant surface.
    // Both are now built once per real change.
    //
    // They must live ABOVE the loading gate, together with the two memos
    // above. A hook that only runs on the main-UI path makes the
    // env-check → main transition call MORE hooks than the previous render,
    // and React rejects that with "Rendered more hooks than during the
    // previous render" (#310) — which unmounts the whole root and leaves a
    // white screen right after the environment check finishes.
    // 启动界面选择（设置 → UI 设置）：布宝工作台 = 启动默认开着盖子；
    // 新任务 = 盖子不开，新任务创建页顶到最前（盖住恢复的会话）。
    // The view value is normalized at every write, so direct compares are
    // safe; the resolved gate keeps the placeholder-config window from
    // acting on the default before the stored choice is known.
    const bubaoCoverDefaultOpen = startupViewResolved && startupView === STARTUP_VIEW_BUBAO_WORKBENCH;
    const startupNewTaskHome = startupViewResolved && startupView === STARTUP_VIEW_NEW_TASK;
    const aiPanelState = useMemo(() => ({
        ...aiAssistant.panelState,
        selectedFilePath: aiAssistant.selectedFilePaths?.[0] ?? "",
        onboardingIncomplete: !config?.onboarding_done && !showMaclawLLMPopup,
        showTraceEntry: !!config?.show_ai_trace_entry,
        active: navTab === 'ai',
        startupNewTaskHome,
    }), [aiAssistant.panelState, aiAssistant.selectedFilePaths, config?.onboarding_done, config?.show_ai_trace_entry, showMaclawLLMPopup, navTab, startupNewTaskHome]);
    const aiPanelActions = useMemo(() => ({
        ...aiAssistant.panelActions,
        onOpenOnboarding: requestOnboarding,
        onTaskPrefsChanged: () => { void refreshSessionsOnly(); },
    }), [aiAssistant.panelActions, requestOnboarding, refreshSessionsOnly]);
    // Stable props for the memoized AIAssistantPanel. Inline arrows/objects at
    // the JSX call site gave the panel a new prop set on every App render,
    // which turned React.memo into a no-op for an 8.6k-line subtree.
    const switchToolRef = useRef(switchTool);
    switchToolRef.current = switchTool;
    const handleAssistantCloseToSettings = useCallback(() => { switchToolRef.current('settings'); }, []);
    const handlePendingVEOpenDismiss = useCallback(() => setPendingVEOpen(null), []);
    const handlePendingHistoryDiscussionDismiss = useCallback(() => setPendingHistoryDiscussionOpen(null), []);
    const handlePendingExpertOpenDismiss = useCallback(() => setPendingExpertOpen(null), []);
    const handleAssistantWindowHide = useCallback(() => { void callBackend(() => WindowHide()); }, []);
    const handleAssistantStatusOpenLLMSettings = useCallback(() => {
        setNavTabNow('settings');
        selectSettingsTab('llm');
    }, [setNavTabNow, selectSettingsTab]);
    const handleBubaoOpenTask = useCallback((projectPath: string) => { void resumeTask(projectPath); }, [resumeTask]);
    // Stable sidebar callbacks. Inline arrows at the AppSidebarShell JSX call
    // site defeated the shell's memo on every App render and rebuilt the whole
    // task list subtree.
    const handleSidebarTaskSwitchBlocked = useCallback(() => {
        showToastMessage(localizeText('System is warming up. Please switch later.', '系统正在预热，请稍后切换。', '系統正在預熱，請稍後切換。'));
    }, [showToastMessage]);
    const handleSidebarOpenVEConversation = useCallback((ve: VirtualEmployeeEntry) => {
        switchToolRef.current('ai');
        setPendingVEOpen(ve);
    }, []);
    const handleSidebarOpenHistoryDiscussion = useCallback((discussion: HistoryDiscussionSummary) => {
        switchToolRef.current('ai');
        setPendingHistoryDiscussionOpen(discussion);
    }, []);
    const handleSidebarRemoveFavoriteEmployee = useCallback((ve: VirtualEmployeeEntry) => {
        handleRemoveFavoriteEmployee(ve.id);
    }, [handleRemoveFavoriteEmployee]);
    const appStatusMessageBarProps = useMemo(() => ({
        status,
        lang,
        config,
        qqBotStatus,
        telegramStatus,
        weixinStatus,
        lansengerStatus,
        messengerStatus,
        maclawLLMOnline,
        maclawLLMConfigured,
        // The limit the last model request was refused for. The status row
        // names it, so a rate limited model does not read as "unreachable".
        maclawLLMReasonCode: llmLimitReasonCodeOf(llmProfilePanelState),
        remoteActivated: !!remoteActivationStatus?.activated,
        showLansenger: true as const,
        navTab,
        settingsTab: resolvedSettingsTab,
        backgroundInstallStatus,
        lobsterOffline,
        lobsterHalf,
        onOpenIMSettings: openIMSettingsPage,
        onOpenLLMSettings: handleAssistantStatusOpenLLMSettings,
    }), [status, lang, config, qqBotStatus, telegramStatus, weixinStatus, lansengerStatus, messengerStatus, maclawLLMOnline, maclawLLMConfigured, llmProfilePanelState, remoteActivationStatus, navTab, resolvedSettingsTab, backgroundInstallStatus, lobsterOffline, lobsterHalf, openIMSettingsPage, handleAssistantStatusOpenLLMSettings]);
    const assistantStatusSlot = useMemo(() => (
        <AppStatusMessageBar
            variant="inline"
            {...appStatusMessageBarProps}
        />
    ), [appStatusMessageBarProps]);
    const assistantPanelWindow = useMemo(() => ({
        inline: true,
        maximized: aiPanelMaximized,
        onToggleMaximize: handleAIPanelMaximizeToggle,
        onHideWindow: handleAssistantWindowHide,
    }), [aiPanelMaximized, handleAIPanelMaximizeToggle, handleAssistantWindowHide]);
    const assistantSidebarToggles = useMemo(() => ({
        paneCollapsed: taskPaneCollapsed,
        railCollapsed: navRailCollapsed,
        onTogglePane: toggleTaskPaneCollapsed,
        onToggleRail: toggleNavRailCollapsed,
    }), [taskPaneCollapsed, navRailCollapsed, toggleTaskPaneCollapsed, toggleNavRailCollapsed]);
    const sidebarProfileSummaries = useMemo(
        () => (llmProfilePanelState ? { assistant: llmProfilePanelState.assistant, coding: llmProfilePanelState.coding, foreground: llmProfilePanelState.foreground } : null),
        [llmProfilePanelState],
    );
    const botStatusFooter = useMemo(() => {
        if (navTab !== 'bots') return null;
        return (
            <SidebarSystemStatus
                lang={lang}
                maclawLLMOnline={maclawLLMOnline}
                showLansenger
                remoteActivationStatus={remoteActivationStatus}
                qqBotStatus={qqBotStatus}
                qqBotEnabled={config?.qqbot_enabled === true}
                telegramStatus={telegramStatus}
                telegramEnabled={config?.telegram_bot_enabled === true}
                weixinStatus={weixinStatus}
                weixinEnabled={config?.weixin_enabled === true}
                lansengerStatus={lansengerStatus}
                lansengerEnabled={isLansengerChannelEnabled(config)}
                messengerStatus={messengerStatus}
                messengerEnabled={config?.messenger_enabled === true}
                backgroundTaskCount={backgroundTaskCount}
                workbenchTaskCounts={workbenchTaskCounts}
                botTaskCount={taskbarBotAccess ? taskbarBotTasks : undefined}
                onOpenBackgroundTasks={openBackgroundTaskMonitor}
                localLLMCacheEnabled={(config as any)?.llm_prompt_cache?.enabled === true}
                formatSidebarTokens={formatSidebarTokens}
                formatSidebarHubExpiry={formatSidebarHubExpiry}
                formatSidebarHubTotalCredits={formatSidebarHubTotalCredits}
                formatSidebarHubUsedCredits={formatSidebarHubUsedCredits}
                formatSidebarCredit={formatSidebarCredit}
                unlimitedHubCreditText={unlimitedHubCreditText}
                noHubAuthorizationText={noHubAuthorizationText}
                openHubCreditsPage={openHubCreditsPage}
                openServiceRedeemPage={openServiceRedeemPage}
                openLLMSettingsPage={openLLMSettingsPage}
                openIMSettingsPage={openIMSettingsPage}
                openHubCardStorePage={openHubCardStorePage}
                codingAgentProgress={codingAgentProgress}
                codingAgentTurnSnapshot={codingAgentTurnSnapshot}
                isDark={aiThemeMode === 'dark'}
                availableProviders={quickProfileProviders}
                onSwitchProvider={handleProfileQuickSwitchProvider}
                currentModel={quickModel}
                modelOptions={quickModelOptions}
                modelMultipliers={quickModelMultipliers}
                modelsLoading={quickModelsLoadingForProviderID === selectedQuickProviderID}
                onSwitchModel={handleProfileQuickSwitchModel}
                onOpenModelMenu={handleOpenProfileModelMenu}
                onDismissModelMenu={dismissQuickProfileProviderDraft}
                moaSticky={moaSession}
                onToggleMoASticky={handleToggleMoASticky}
                profileSummaries={sidebarProfileSummaries}
                activeProfile={activeExecutionProfile}
                codingInheritsAssistant={activeProfileSummary?.inherit_assistant === true}
                providerSelectionPending={!!quickDraftProvider && quickDraftProvider.profile === activeExecutionProfile}
                profileSavePending={quickProfileSavePending}
                showPinnedBanner={false}
            />
        );
    }, [
        navTab, lang, maclawLLMOnline, remoteActivationStatus,
        qqBotStatus, telegramStatus, weixinStatus, lansengerStatus, messengerStatus, config,
        backgroundTaskCount, workbenchTaskCounts, taskbarBotAccess, taskbarBotTasks, openBackgroundTaskMonitor,
        formatSidebarTokens, formatSidebarHubExpiry, formatSidebarHubTotalCredits, formatSidebarHubUsedCredits, formatSidebarCredit,
        unlimitedHubCreditText, noHubAuthorizationText,
        openHubCreditsPage, openServiceRedeemPage, openLLMSettingsPage, openIMSettingsPage, openHubCardStorePage,
        codingAgentProgress, codingAgentTurnSnapshot, aiThemeMode,
        quickProfileProviders, handleProfileQuickSwitchProvider, quickModel, quickModelOptions, quickModelMultipliers,
        quickModelsLoadingForProviderID, selectedQuickProviderID, handleProfileQuickSwitchModel,
        handleOpenProfileModelMenu, dismissQuickProfileProviderDraft,
        moaSession, handleToggleMoASticky, sidebarProfileSummaries, activeExecutionProfile,
        activeProfileSummary, quickDraftProvider, quickProfileSavePending,
    ]);
    const bubaoSavedPet = useMemo(() => ({
        skin: (config?.pet_skin || '').trim() || 'ragdoll',
        enabled: !!config?.pet_enabled,
        // 设置→布宝 的宠物动画开关叠加在全局宠物动作开关之上：
        // 任一关闭，标题栏都只留一个静止形象。
        motionEnabled: petMotionAllowed(config) && config?.bubao_title_pet_animated !== false,
    }), [config]);

    if (isLoading) {
        logStartupTrace('render-gate-isLoading', { envLogsCount: envLogs.length, isManualCheck });
        return (
            <EnvCheckSplash
                themeMode={aiThemeMode}
                darkSchemeId={aiDarkSchemeId}
                lightSchemeId={aiLightSchemeId}
                nativeRounded={nativeRounded}
                useCSSWindowCorners={useCSSWindowCorners}
                isLegacyWindowsFrameless={isLegacyWindowsFrameless}
                t={t}
                envLogs={envLogs}
                showLogs={showLogs}
                isManualCheck={isManualCheck}
                logEndRef={logEndRef}
                onToggleLogs={() => setShowLogs(!showLogs)}
                onDismiss={() => {
                    if (loadingShellCtlRef.current) {
                        // A manual check can be dismissed before its completion
                        // event. Still restore the main geometry first so an
                        // onboarding portal can never inherit the compact shell.
                        loadingShellCtlRef.current.complete('user-dismiss');
                    } else {
                        setIsLoading(false);
                        setIsManualCheck(false);
                    }
                }}
                onQuit={Quit}
            />
        );
    }

    if (!config) {
        logStartupTrace('render-gate-no-config');
        return (
            <div
                className="main-content app-config-loading"
                data-ai-theme={aiThemeMode}
                data-windows-legacy-frameless={isLegacyWindowsFrameless ? "true" : undefined}
                role="status"
                aria-live="polite"
            >
                {t("loadingConfig")}
            </div>
        );
    }

    // Shared props for the shell status cluster (AI inline quick-settings row +
    // tool-page full-width strip) are memoized above the loading gate.

    const toolCfg = isToolTab(navTab)
        ? (config as any)[navTab]
        : null;

    const currentProject = getCurrentProject();
    const isRemoteCapableActiveTool = remoteToolMetadata.some(
        (meta) => meta.name === activeTool && meta.supports_remote === true
    );
    const launchMode = config?.default_launch_mode === 'remote' ? 'remote' : 'local';
    const launchRemoteEnabled = launchMode === 'remote';
    const setLaunchMode = async (mode: 'local' | 'remote') => {
        if (!config) return;
        const newConfig = new corelib.AppConfig({
            ...config,
            default_launch_mode: mode,
            remote_enabled: mode === 'remote',
        });
        setConfig(newConfig);
        try {
            await callBackend(() => SetDefaultLaunchMode(mode));
            const freshConfig = await callBackend(() => LoadConfigForUI());
            setConfig(freshConfig);
        } catch (err) {
            setStatus(localizeText("Error: ", "错误：", "錯誤：") + err);
            try {
                const freshConfig = await callBackend(() => LoadConfigForUI());
                setConfig(freshConfig);
            } catch {
                // Keep the optimistic UI state if recovery load fails.
            }
        }
    };
    const virtualEmployeeLayoutClassName = veSettingsAuthorized
        ? 'settings-ve-layout'
        : 'settings-ve-layout settings-ve-layout--favorites-only';
    return (
        <div
            className="app-viewport"
            data-ai-theme={aiThemeMode}
            data-ai-dark-scheme={aiThemeMode === 'dark' ? aiDarkSchemeId : undefined}
            data-ai-light-scheme={aiThemeMode === 'light' ? aiLightSchemeId : undefined}
            style={{ ['--ui-scale' as any]: String(uiZoom) } as React.CSSProperties}
        >
            <DataMigrationOverlay />
            <BotLocalAccessPrompt lang={lang} />
            <LocalACPPermissionPrompt lang={lang} />
            <PetCompanionSurface lang={lang} />
            <div className="app-scale-layer">
                <div id="App" data-nav-tab={navTab} data-ai-theme={aiThemeMode} data-ai-dark-scheme={aiThemeMode === 'dark' ? aiDarkSchemeId : undefined} data-ai-light-scheme={aiThemeMode === 'light' ? aiLightSchemeId : undefined} data-native-rounded={nativeRounded ? "true" : undefined} data-css-window-corners={useCSSWindowCorners ? "true" : "false"} data-windows-legacy-frameless={isLegacyWindowsFrameless ? "true" : undefined} data-maximized={windowMaximized ? "true" : undefined} data-window-move-locked={windowFullscreen || aiPanelOwnsWindowMaximize ? "true" : undefined}>
            <AppSidebarShell
                navTab={navTab}
                settingsTab={resolvedSettingsTab}
                settingsNavSoloTab={settingsNavSoloTab}
                taskManagementPaneWidth={taskManagementPaneWidth}
                taskPaneCollapsed={taskPaneCollapsed}
                navRailCollapsed={navRailCollapsed}
                onToggleTaskPane={toggleTaskPaneCollapsed}
                onToggleRail={toggleNavRailCollapsed}
                onRequestTaskPaneOpen={openTaskPane}
                aiThemeMode={aiThemeMode}
                aiDarkSchemeId={aiDarkSchemeId}
                aiLightSchemeId={aiLightSchemeId}
                brandInfo={brandInfo}
                currentIcon={currentIcon}
                brandSidebarName={brandSidebarName}
                switchTool={switchTool}
                lang={lang}
                maclawLLMOnline={maclawLLMOnline}
                showLansenger
                remoteActivationStatus={remoteActivationStatus}
                qqBotStatus={qqBotStatus}
                telegramStatus={telegramStatus}
                weixinStatus={weixinStatus}
                lansengerStatus={lansengerStatus}
                messengerStatus={messengerStatus}
                backgroundTaskCount={backgroundTaskCount}
                workbenchTaskCounts={workbenchTaskCounts}
                onOpenBackgroundTasks={openBackgroundTaskMonitor}
                t={t}
                gossipAllowed={gossipAllowed}
                config={config}
                activeTool={activeTool}
                toolDropdownOpen={toolDropdownOpen}
                setToolDropdownOpen={setToolDropdownOpen}
                tasks={taskItems}
                tasksLoading={tasksLoading && !taskListLoaded}
                cloudTasksLoading={cloudTasksLoading}
                renamingTaskPath={renamingTaskPath}
                setRenamingTaskPath={setRenamingTaskPath}
                renameValue={renameValue}
                setRenameValue={setRenameValue}
                resumeTask={resumeTask}
                assistantReady={aiAssistant.ready}
                onTaskSwitchBlocked={handleSidebarTaskSwitchBlocked}
                createTask={createTask}
                onCreateExpertTask={createExpertTask}
                refreshTasks={refreshTasks}
                taskContextMenu={taskContextMenu}
                setTaskContextMenu={setTaskContextMenu}
                renameTask={RenameTask}
                pinTask={PinTask}
                hideTask={hideTaskGuarded}
                activateTask={activateTaskInstance}
                openProjectTabPaths={openProjectTabPaths}
                openProjectTabIdentities={openProjectTabIdentities}
                openExpertTabIDs={openExpertTabIDs}
                activeAssistantTask={activeAssistantTask}
                activeAssistantTaskRunning={activeAssistantTaskRunning}
                busyTaskRuns={busyTaskRuns}
                formatSidebarTokens={formatSidebarTokens}
                formatSidebarHubExpiry={formatSidebarHubExpiry}
                formatSidebarHubTotalCredits={formatSidebarHubTotalCredits}
                formatSidebarHubUsedCredits={formatSidebarHubUsedCredits}
                formatSidebarCredit={formatSidebarCredit}
                unlimitedHubCreditText={unlimitedHubCreditText}
                noHubAuthorizationText={noHubAuthorizationText}
                openHubCreditsPage={openHubCreditsPage}
                openServiceRedeemPage={openServiceRedeemPage}
                openLLMSettingsPage={openLLMSettingsPage}
                openIMSettingsPage={openIMSettingsPage}
                openHubCardStorePage={openHubCardStorePage}
                codingAgentProgress={codingAgentProgress}
                codingAgentTurnSnapshot={codingAgentTurnSnapshot}
                handleTaskManagementResizeStart={handleTaskManagementResizeStart}
                isTaskManagementResizing={isTaskManagementResizing}
                onOpenVEConversation={handleSidebarOpenVEConversation}
                onOpenHistoryDiscussion={handleSidebarOpenHistoryDiscussion}
                favoriteEmployees={favoriteEmployeeSlots}
                veAuthorized={veAuthorized}
                digitalEmployeeFeatureStatus={digitalEmployeeFeatureStatus}
                showDigitalEmployeeNavigation={veNavigationAvailable}
                onStartVEConversation={handleStartFavoriteVEConversation}
                onReorderFavorites={handleReorderFavorites}
                onRenameFavoriteEmployee={handleRenameFavoriteEmployee}
                onSetFavoriteEmployee={handleSetFavoriteEmployee}
                onRemoveFavoriteEmployeeById={handleRemoveFavoriteEmployee}
                onRemoveFavoriteEmployee={handleSidebarRemoveFavoriteEmployee}
                favoriteEmployeeIds={userFavoriteEmployeeIds}
                favoriteEmployeeNames={favoriteEmployeeNames}
                showAppEntry={showAppEntryEnabled}
				showUtilitiesEntry={showUtilitiesEntryEnabled}
				showToolsEntry={showToolsEntryEnabled}
				showCloudWorkspaceManagement={true}
				showCloudWorkspaceCreation={true}
				restoreCloudWorkspaceTasks
                showCodingToolEntry={false}
                availableProviders={quickProfileProviders}
                onSwitchProvider={handleProfileQuickSwitchProvider}
                currentModel={quickModel}
                modelOptions={quickModelOptions}
                modelMultipliers={quickModelMultipliers}
                modelsLoading={quickModelsLoadingForProviderID === selectedQuickProviderID}
                onSwitchModel={handleProfileQuickSwitchModel}
                onOpenModelMenu={handleOpenProfileModelMenu}
                onDismissModelMenu={dismissQuickProfileProviderDraft}
                providerSelectionPending={!!quickDraftProvider && quickDraftProvider.profile === activeExecutionProfile}
                profileSavePending={quickProfileSavePending}
                profileSummaries={sidebarProfileSummaries}
                activeProfile={activeExecutionProfile}
                codingInheritsAssistant={activeProfileSummary?.inherit_assistant === true}
                moaSticky={moaSession}
                onToggleMoASticky={handleToggleMoASticky}
            />
            <div className="main-container" data-ai-theme={aiThemeMode} data-ai-dark-scheme={aiThemeMode === 'dark' ? aiDarkSchemeId : undefined} data-ai-light-scheme={aiThemeMode === 'light' ? aiLightSchemeId : undefined}>
                {/* AI and non-AI panes use separate Suspense roots so a page chunk load
                    never blanks the shared header/status chrome (fallback={null} used to). */}
                {/* Keep the assistant mounted while another page is open. Project tabs own
                    live streams, drafts and restore work; unmounting this tree on a brief
                    trip to System/Background Tasks re-runs tab restoration and can replace
                    the active project view with the empty welcome screen. */}
                <div className="ai-main-panel-host" hidden={navTab !== 'ai'}>
                    <Suspense fallback={
                        <div className="app-main-content-loading" role="status" aria-live="polite">
                            {localizeText('Loading assistant…', '加载助手…', '載入助手…')}
                        </div>
                    }>
                    <div className="ai-main-panel-shell">
                    <AIAssistantErrorBoundary lang={lang}>
                    <AIAssistantPanel
                            onClose={handleAssistantCloseToSettings}
                            startOnWorkbenchHome
                            lang={lang}
                            brandId={brandInfo?.id}
                            brandDisplayName={brandInfo?.displayName}
                            brandDisplayNameCN={brandInfo?.displayNameCN}
                            chatFontSize={chatFontSize}
                            chatFontFamily={chatFontFamily}
                            codingFontFamily={codingFontFamily}
                            chatBubblesEnabled={chatBubblesEnabled}
                            themeMode={aiThemeMode}
                            darkSchemeId={aiDarkSchemeId}
                            lightSchemeId={aiLightSchemeId}
                            onThemeModeChange={setAIThemeMode}
                            audioInputDeviceId={(config as any)?.audio_input_device_id || ''}
                            audioOutputDeviceId={(config as any)?.audio_output_device_id || ''}
                            pendingVEOpen={pendingVEOpen}
                            onPendingVEOpenHandled={handlePendingVEOpenDismiss}
                            pendingHistoryDiscussionOpen={pendingHistoryDiscussionOpen}
                            onPendingHistoryDiscussionOpenHandled={handlePendingHistoryDiscussionDismiss}
                            pendingProjectTabOpen={pendingProjectTabOpen}
                            onPendingProjectTabOpenHandled={handlePendingProjectTabOpenHandled}
                            pendingExpertOpen={pendingExpertOpen}
                            onPendingExpertOpenHandled={handlePendingExpertOpenDismiss}
                            onEnsureExpertTask={ensureExpertTask}
                            onEnsureAssistantTabTask={ensureAssistantTabTask}
                            onOpenProjectTabsChange={handleOpenProjectTabsChange}
                            onOpenProjectTabIdentitiesChange={handleOpenProjectTabIdentitiesChange}
                            onOpenExpertTabsChange={handleOpenExpertTabsChange}
                            onActiveAssistantTaskChange={handleActiveAssistantTaskChange}
                            onActiveTaskRunningChange={setActiveAssistantTaskRunning}
                            onBusyTaskRunsChange={handleBusyTaskRunsChange}
                            activeAssistantTask={activeAssistantTask}
                            appUpdateAvailable={appUpdateAvailable}
                            onOpenAppReleaseNotes={handleOpenAppReleaseNotes}
                            onOpenAppUpdate={handleOpenAppUpdate}
                            onDismissAppUpdate={handleDismissAppUpdate}
                            taskModelProviders={openTaskModel?.providers}
                            taskModelCurrent={openTaskModel?.currentModel}
                            taskModelOptions={openTaskModel?.modelOptions}
                            taskModelLoading={openTaskModel?.modelsLoading}
                            onSwitchTaskProvider={openTaskModel?.onSwitchProvider}
                            onSwitchTaskModel={openTaskModel?.onSwitchModel}
                            onOpenTaskModelMenu={openTaskModel?.onOpenModelMenu}
                            onDismissTaskModelMenu={openTaskModel?.onDismissModelMenu}
                            taskModelLabel={openTaskModel?.label}
                            taskModelTitle={openTaskModel?.title}
                            onFollowTaskModel={openTaskModel?.onFollow}
                            taskModelFollows={openTaskModel?.followsAssignment}
                            taskModelProviderName={openTaskModel?.providerName}
                            taskModelIsHubService={openTaskModel?.isHubService}
                            taskModelSettled={openTaskModel?.settled}
                            taskModelSavePending={openTaskModel?.savePending}
                            taskModelWhenSaved={openTaskModel?.whenSaved}
                            taskModelCoding={openTaskModel?.coding}
                            availableProviders={quickProfileProviders}
                            onSwitchProvider={handleProfileQuickSwitchProvider}
                            currentModel={quickModel}
                            contactProviderName={contactedProviderName}
                            contactModelId={contactedModelId}
                            contactIsHubService={contactedIsHubService}
                            modelOptions={quickModelOptions}
                            modelMultipliers={quickModelMultipliers}
                            modelsLoading={quickModelsLoadingForProviderID === selectedQuickProviderID}
                            onSwitchModel={handleProfileQuickSwitchModel}
                            onOpenModelMenu={handleOpenProfileModelMenu}
                            onDismissModelMenu={dismissQuickProfileProviderDraft}
                            providerSelectionPending={!!quickDraftProvider && quickDraftProvider.profile === quickWriteProfile}
                            profileSavePending={quickProfileSavePending}
                            activeExecutionProfile={quickWriteProfile}
                            codingInheritsAssistant={activeProfileSummary?.inherit_assistant === true}
                            onOpenLLMSettings={openLLMSettingsPage}
                            onAddCustomModel={openLLMProviderManagement}
                            onActiveExecutionProfileChange={setActiveExecutionProfile}
                            onLanguageChange={applyLanguage}
                            tasks={taskItems}
                            tasksLoaded={taskListLoaded}
                            onOpenTask={resumeTask}
                            statusSlot={assistantStatusSlot}
                            state={aiPanelState}
                            actions={aiPanelActions}
                            window={assistantPanelWindow}
                            sidebarToggles={assistantSidebarToggles}
                    />
                    </AIAssistantErrorBoundary>
                    <BubaoWorkbenchHost
                        lang={lang}
                        defaultOpen={bubaoCoverDefaultOpen}
                        savedPet={bubaoSavedPet}
                        underlyingTabId={activeAssistantTask?.projectPath || null}
                        activeTabKey={activeAssistantTask ? `${activeAssistantTask.expertId || ''}|${activeAssistantTask.projectPath || ''}` : ''}
                        tasks={taskItems}
                        livePaths={bubaoLivePaths}
                        chatFontSize={chatFontSize}
                        chatFontFamily={chatFontFamily}
                        theme={bubaoWorkbenchTheme}
                        onHideWindow={handleAssistantWindowHide}
                        onToggleMaximize={handleAIPanelMaximizeToggle}
                        maximized={aiPanelMaximized}
                        onOpenTask={handleBubaoOpenTask}
                    />
                    </div>
                    </Suspense>
                </div>
                {navTab !== 'ai' && <MainTopHeader
                    navTab={navTab}
                    settingsTab={resolvedSettingsTab}
                    lang={lang}
                    t={t}
                    activeTool={activeTool}
                    switchTool={switchTool}
                    handleAddNewProject={handleAddNewProject}
                    setRefreshStatus={setRefreshStatus}
                    setTutorialContent={setTutorialContent}
                    setRefreshKey={setRefreshKey}
                    setShowModelSettings={setShowModelSettings}
                    setSelectedSkillsToInstall={setSelectedSkillsToInstall}
                    setShowInstallSkillModal={setShowInstallSkillModal}
                    handleWindowHide={handleWindowHide}
                    handleWindowMaximizeToggle={handleWindowMaximizeToggle}
                    windowMaximized={windowMaximized}
                    railCollapsed={navRailCollapsed}
                    onToggleRail={toggleNavRailCollapsed}
                    notificationTheme={bubaoWorkbenchTheme}
                />}
                {navTab !== 'ai' && navTab !== 'utilities' && navTab !== 'tools' && <div className="main-content elegant-scrollbar app-main-content" data-nav-tab={navTab} style={navTab === 'skills' || navTab === 'bots' || navTab === 'plugins' ? { display: 'flex', flexDirection: 'column', minHeight: 0, overflow: 'hidden', ...(navTab === 'bots' ? { paddingBottom: 0 } : {}) } : undefined}>
                {/* Bots tab: the nav-rail toggle / Ctrl+Shift+B only collapses the left
                    navigation rail (AppSidebarShell). Keep the MBot list pane visible so
                    collapsing the rail never strands the workspace on an empty prompt. */}
                {navTab === 'bots' && <BotsPageErrorBoundary lang={lang}><Suspense fallback={<div role="status">{localizeText('Loading MBots…', '正在加载 MBot…', '正在載入 MBot…')}</div>}><DesktopBotWorkspace lang={lang} userId={desktopBotAccountId(config)} statusFooter={botStatusFooter} /></Suspense></BotsPageErrorBoundary>}
                {/* Settings is outside page Suspense. General panels are eager so the default
                    open path never depends on a lazy chunk (OEM intermittent blank fix). */}
                {navTab === 'settings' ? (
                        <SettingsPage
                            tabs={settingsTabOptions}
                            activeTab={resolvedSettingsTab}
                            onChangeTab={selectSettingsTab}
                            hideNav={settingsNavIsSolo(settingsNavSoloTab, resolvedSettingsTab)}
                            lang={lang}
                            t={t}
                            localizeText={localizeText}
                            config={config}
                            setConfig={setConfig}
                            onLanguageChange={handleLangChange}
                            isWindows={isWindows}
                            patchConfigFields={patchConfigFieldsForSettings}
                            onLLMStatusChange={handleSettingsLLMStatusChange}
                            onProviderChanged={handleLLMProviderChanged}
                            onRequestIdentityVerification={requestOnboarding}
                            showToastMessage={showToastMessage}
                            tokenBankClaimCode={creditGiftLaunch.code}
                            tokenBankClaimSeq={creditGiftLaunch.seq}
                            llmProviderDialogAutoOpenSeq={llmProviderDialogAutoOpenSeq}
                            petStoreAutoOpenSeq={petStoreAutoOpenSeq}
                            memoryTraceFocus={memoryTraceFocus}
                            imSubTab={imSubTab}
                            setImSubTab={setImSubTab}
                            imAuditPlatform={imAuditPlatform}
                            setIMAuditPlatform={setIMAuditPlatform}
                            saveRemoteConfigField={saveRemoteConfigField}
                            qqBotStatus={qqBotStatus}
                            setQQBotStatus={setQQBotStatus}
                            qqBotLocalMode={qqBotLocalMode}
                            setQQBotLocalModeState={setQQBotLocalModeState}
                            telegramStatus={telegramStatus}
                            setTelegramStatus={setTelegramStatus}
                            telegramLocalMode={telegramLocalMode}
                            setTelegramLocalModeState={setTelegramLocalModeState}
                            weixinStatus={weixinStatus}
                            setWeixinStatus={setWeixinStatus}
                            weixinLocalMode={weixinLocalMode}
                            setWeixinLocalModeState={setWeixinLocalModeState}
                            thirdPartyGatewayStatus={thirdPartyGatewayStatus}
                            setThirdPartyGatewayStatus={setThirdPartyGatewayStatus}
                            thirdPartyGatewayLocalMode={thirdPartyGatewayLocalMode}
                            setThirdPartyGatewayLocalModeState={setThirdPartyGatewayLocalModeState}
                            showLansenger
                            lansengerStatus={lansengerStatus}
                            setLansengerStatus={setLansengerStatus}
                            lansengerLocalMode={lansengerLocalMode}
                            setLansengerLocalModeState={setLansengerLocalModeState}
                            weixinQRCode={weixinQRCode}
                            setWeixinQRCode={setWeixinQRCode}
                            weixinQRLoading={weixinQRLoading}
                            setWeixinQRLoading={setWeixinQRLoading}
                            weixinQRWaiting={weixinQRWaiting}
                            setWeixinQRWaiting={setWeixinQRWaiting}
                            weixinQRError={weixinQRError}
                            setWeixinQRError={setWeixinQRError}
                            qqBotQRCode={qqBotQRCode}
                            setQQBotQRCode={setQQBotQRCode}
                            qqBotQRLoading={qqBotQRLoading}
                            setQQBotQRLoading={setQQBotQRLoading}
                            qqBotQRWaiting={qqBotQRWaiting}
                            setQQBotQRWaiting={setQQBotQRWaiting}
                            qqBotQRError={qqBotQRError}
                            setQQBotQRError={setQQBotQRError}
                            veNavigationAvailable={veNavigationAvailable}
                            cloudAgentAvailable={cloudAgentsEnabled}
                            veSettingsAuthorized={veSettingsAuthorized}
                            virtualEmployeeLayoutClassName={virtualEmployeeLayoutClassName}
                            userFavoriteEmployeeIds={userFavoriteEmployeeIds}
                            veList={veList}
                            onAddFavoriteEmployee={handleAddFavoriteEmployeeFromSettings}
                            onRemoveFavoriteEmployee={handleRemoveFavoriteEmployee}
                            onReorderFavorites={handleReorderFavorites}
                            audioDevices={audioDevices}
                            uiZoom={uiZoom}
                            setUiZoom={setUiZoom}
                            uiZoomAuto={uiZoomAuto}
                            setUiZoomAuto={setUiZoomAuto}
                            disableAutoUIScaleTransform={disableAutoUIScaleTransform}
                            chatFontSize={chatFontSize}
                            setChatFontSize={selectChatFontSize}
                            chatFontSizeDraftRef={chatFontSizeDraftRef}
                            chatFontFamilyDraftRef={chatFontFamilyDraftRef}
                            codingFontFamilyDraftRef={codingFontFamilyDraftRef}
                            chatFontFamily={chatFontFamily}
                            setChatFontFamily={selectChatFontFamily}
                            codingFontFamily={codingFontFamily}
                            setCodingFontFamily={selectCodingFontFamily}
                            darkSchemeId={aiDarkSchemeId}
                            setDarkSchemeId={handleAIDarkSchemeChange}
                            lightSchemeId={aiLightSchemeId}
                            setLightSchemeId={handleAILightSchemeChange}
                            chatBubblesEnabled={chatBubblesEnabled}
                            setChatBubblesEnabled={selectChatBubblesEnabled}
                            chatBubblesDraftRef={chatBubblesDraftRef}
                            previewAutoOpenEnabled={previewAutoOpenEnabled}
                            bootIntroSoundEnabled={bootIntroSoundEnabled}
                            setBootIntroSoundEnabled={selectBootIntroSoundEnabled}
                            bootIntroSoundDraftRef={bootIntroSoundDraftRef}
                            setPreviewAutoOpenEnabled={selectPreviewAutoOpenEnabled}
                            previewAutoOpenDraftRef={previewAutoOpenDraftRef}
                            startupView={startupView}
                            setStartupView={selectStartupView}
                            startupViewDraftRef={startupViewDraftRef}
                        />
                ) : (
                <Suspense
                    fallback={
                        <div className="app-main-content-loading" role="status" aria-live="polite">
                            {localizeText('Loading…', '\u52a0\u8f7d\u4e2d\u2026', '\u8f09\u5165\u4e2d\u2026')}
                        </div>
                    }
                >
                    {navTab === 'tutorial' && (
                        <TutorialPage
                            lang={lang}
                            refreshStatus={refreshStatus}
                            refreshKey={refreshKey}
                            tutorialContent={tutorialContent}
                            switchTool={(tool) => { if (tool === 'ai') openTaskPane(); switchTool(tool); }}
                        />
                    )}
                    {navTab === 'gossip' && gossipAllowed && (
                        <GossipPage lang={lang} />
                    )}
                    {navTab === 'remote' && (
                        <RemoteSessionsPage
                            lang={lang}
                            remoteSessions={remoteSessions}
                            remoteInputDrafts={remoteInputDrafts}
                            setRemoteInputDrafts={setRemoteInputDrafts}
                            killRemoteSession={killRemoteSession}
                            refreshSessionsOnly={refreshSessionsOnly}
                            showToastMessage={showToastMessage}
                            localizeText={localizeText}
                            initialSessionTab={remoteInitialSessionTab}
                            onSessionTabChange={setRemoteInitialSessionTab}
                            botUserId={desktopBotAccountId(config)}
                        />
                    )}
                    {navTab === 'api-store' && (
                        <ApiStorePage
                            lang={lang}
                            t={t}
                            chatFontSize={chatFontSize}
                            setChatFontSize={selectChatFontSize}
                            chatFontSizeDraftRef={chatFontSizeDraftRef}
                        />
                    )}
                    {isToolTab(navTab) && (
                        <ToolConfiguration
                            toolName={navTab}
                            toolCfg={toolCfg}
                            showModelSettings={showModelSettings}
                            setShowModelSettings={setShowModelSettings}
                            handleModelSwitch={handleModelSwitch}
                            t={t}
                            lang={lang}
                        />
                    )}
                    {navTab === 'projects' && (
                        <ProjectManagerPage
                            config={config}
                            setConfig={setConfig}
                            t={t}
                            projectSearchKeyword={projectSearchKeyword}
                            setProjectSearchKeyword={setProjectSearchKeyword}
                            projectSortMode={projectSortMode}
                            setProjectSortMode={setProjectSortMode}
                            filteredAndSortedProjects={filteredAndSortedProjects}
                            pagedProjects={pagedProjects}
                            projectPageStartIndex={projectPageStartIndex}
                            projectPageSize={PROJECT_PAGE_SIZE}
                            safeProjectCurrentPage={safeProjectCurrentPage}
                            totalProjectPages={totalProjectPages}
                            setProjectCurrentPage={setProjectCurrentPage}
                            selectedProjectForLaunch={selectedProjectForLaunch}
                            setSelectedProjectForLaunch={setSelectedProjectForLaunch}
                        />
                    )}

                    {showAppEntryEnabled && (navTab === 'apps' || appsPageVisited) && (
                        <div style={{ display: navTab === 'apps' ? undefined : 'none', height: '100%', minHeight: 0 }} hidden={navTab !== 'apps'}>
                            <Suspense fallback={null}>
                                <AppsPage lang={lang} onOpenMISDataSettings={openMISDataSettings} onOpenManual={openMaclawAppManualPage} />
                            </Suspense>
                        </div>
                    )}

                    {navTab === 'workflows' && (
                        <WorkflowsPage lang={lang} onStartWorkflow={(workflowType) => {
                            switchTool('ai');
                            openNewTaskWizard({ workflowTemplateId: workflowType });
                        }} />
                    )}

                    {navTab === 'skills' && (
                        <SkillsPage localizeText={localizeText} />
                    )}

                    {navTab === 'files' && (
                        <MobileDocumentsPanel lang={lang} open inline onClose={() => switchTool('ai')} />
                    )}

                    {navTab === LATEX_TEMPLATES_NAV_TAB && (
                        <LatexTemplateLibraryPage
                            lang={lang}
                            onUseTemplate={(template: LatexTemplate) => {
                                switchTool('ai');
                                openNewTaskWizard({
                                    expertId: LATEX_EXPERT_ID,
                                    expertName: latexExpertStub(lang).name,
                                    latexTemplateId: template.id || LATEX_BLANK_TEMPLATE_ID,
                                    latexTemplateName: template.name,
                                });
                            }}
                            onClose={() => switchTool('ai')}
                        />
                    )}

                    {navTab === 'mcp' && (
                        <MCPPage translate={translate} />
                    )}

                    {pluginsEnabled && navTab === 'plugins' && (
                        <PluginsPage projectDir={resolvedLaunchProject?.path || ''} onOpenPluginUI={(name) => {
                            switchTool('ai');
                            window.dispatchEvent(new CustomEvent('maclaw:open-plugin-preview', { detail: name }));
                        }} onNewPluginTask={createPluginAuthorTask} />
                    )}

                    {navTab === 'about' && (
                        <AboutPanel
                            currentIcon={currentIcon}
                            brandInfo={brandInfo}
                            appVersion={APP_VERSION}
                            buildNumber={buildNumber}
                            thanksContent={thanksContent}
                            config={config}
                            lang={lang}
                            t={t}
                            onOpenWebsite={() => safeBrowserOpenURL(brandInfo?.websiteURL || "https://www.maclaw.top")}
                            onCheckUpdate={runOnlineUpdate}
                            onShowInstallLog={() => setShowInstallLog(true)}
                            onOpenProblemReport={openProblemReportDialog}
                            onOpenBugReport={() => safeBrowserOpenURL("https://github.com/rapidai/maclaw/issues/new")}
                            onOpenGithub={() => BrowserOpenURL(MACLAW_CODE_REPOSITORY_URL)}
                            onRegister={requestOnboarding}
                            onClearRegistration={async () => {
                                await clearRemoteActivationState();
                                // clearRemoteActivationState already refreshes config + activation status
                                // via refreshRemotePanel(). Additionally clear onboarding_done flag
                                // so the wizard can be re-triggered on next "Register" click.
                                try {
                                    const saved = await PatchConfigFields({ onboarding_done: false });
                                    setConfig(new corelib.AppConfig(saved));
                                } catch (e) {
                                    console.error("Failed to clear onboarding_done:", e);
                                }
                            }}
                            onRegistrationContactUpdated={() => {
                                void callBackend(() => LoadConfigForUI()).then((freshConfig) => setConfig(new corelib.AppConfig(freshConfig))).catch((err) => console.error("Failed to refresh registration contact:", err));
                            }}
                        />
                    )}
                </Suspense>
                )}
                </div>}
				{((showUtilitiesEntryEnabled && navTab === 'utilities') || (showToolsEntryEnabled && navTab === 'tools') || utilitiesPageVisited) && (
					<div className="main-content elegant-scrollbar app-main-content" data-nav-tab={navTab === 'tools' ? 'tools' : 'utilities'} hidden={navTab !== 'utilities' && navTab !== 'tools'}>
                        <Suspense fallback={
                            <div className="app-main-content-loading" role="status" aria-live="polite">
                                {localizeText('Loading…', '加载中…', '載入中…')}
                            </div>
                        }>
							<UtilitiesPage mode={navTab === 'tools' ? 'tools' : 'experts'} lang={lang} active={navTab === 'utilities' || navTab === 'tools'} onStartMeetingRecord={startMeetingRecord} onOpenExpert={(expert) => {
                                openTaskPane();
                                switchTool('ai');
                                openNewTaskWizard({ expertId: expert.id, expertName: expert.name });
                            }} onOpenVirtualRepositoryTask={(launch) => {
                                openCodingTask({ projectPath: launch.project_path, taskTitle: launch.task_title, prepareMode: 'new-agent', autoSend: false, agentMode: launch.agent_mode, remoteHost: launch.remote_host, remoteNeedsReconnect: false });
                            }} />
                        </Suspense>
                    </div>
                )}

                {/* Global Action Bar (Footer) */}
                {/* AI tab hosts this bar inline in the quick-settings row; MBot hosts
                    the shared user status row flush with the window bottom like the
                    workbench; keep a full-width strip only on tool / settings / utilities pages. */}
                {navTab !== 'ai' && navTab !== 'bots' && (
                    <div className="global-action-bar" data-ai-theme={aiThemeMode} data-ai-dark-scheme={aiThemeMode === 'dark' ? aiDarkSchemeId : undefined} data-ai-light-scheme={aiThemeMode === 'light' ? aiLightSchemeId : undefined}>
                        <AppStatusMessageBar {...appStatusMessageBarProps} />
                    </div>
                )}
        </div>

            {/* Modals */}
            {showRemoteActivationModal && (
                <RemoteActivationDialog
                    draft={remoteActivationDraft}
                    setDraft={setRemoteActivationDraft}
                    remoteCenterHubs={remoteCenterHubs}
                    loadingRemoteCenterHubs={loadingRemoteCenterHubs}
                    remoteBusy={remoteBusy}
                    t={t}
                    onLoadRemoteHubs={() => loadRemoteHubsFromCenter()}
                    onActivate={activateRemoteFromDialog}
                    onClose={() => { setShowRemoteActivationModal(false); setPendingRemoteLaunchTool(""); setRemoteCenterHubs([]); }}
                />
            )}

            {showInstallLog && (
                <InstallLogModal
                    envLogs={envLogs}
                    t={t}
                    onClose={() => setShowInstallLog(false)}
                    onCopied={() => showToastMessage(t("logsCopied"))}
                    onSendLog={async (hasError) => {
                        if (hasError) {
                            await performSendLog();
                        } else {
                            setConfirmDialog({
                                show: true,
                                title: t("confirmSendLog"),
                                message: t("confirmSendLogMessage"),
                                onConfirm: async () => {
                                    setConfirmDialog({ ...confirmDialog, show: false });
                                    await performSendLog();
                                }
                            });
                        }
                    }}
                />
            )}

            {/* Tool Repair Progress Dialog */}
            {toolRepairStatus.show && (
                <ToolRepairProgressDialog
                    status={toolRepairStatus}
                    t={t}
                    onClose={() => setToolRepairStatus(prev => ({ ...prev, show: false }))}
                />
            )}

            {problemShotMount.mounts.map(path => (
                <ProblemReportMarkEditor key={path} lang={lang} path={path} portalHost={problemMarkHost} active={showProblemReport && problemMarkHost !== null && path === problemMarkPath} disabled={problemBusy} exporter={problemShotExporter(path)} failedLabel={t('problemReportMarkFailed')} />
            ))}
            {problemReportDialogLive && (
                <div className={showProblemReport ? 'modal-overlay' : 'problem-report-overlay-parked'} aria-hidden={showProblemReport ? undefined : true} role="presentation" onMouseDown={(event) => {
                    if (event.target === event.currentTarget && !problemBusy) setShowProblemReport(false);
                }}>
                    <div ref={problemReportDialogRef} className={`modal-content problem-report-dialog${problemScreenshots.length > 0 ? ' gui-bug-report-dialog' : ''}`} role="dialog" aria-modal={showProblemReport ? true : undefined} aria-busy={problemBusy} aria-labelledby="problem-report-title" aria-describedby="problem-report-description" onPaste={(event) => { void onProblemReportPaste(event); }}>
                        <div className="about-contact-dialog__header problem-report-dialog__header">
                            <h3 id="problem-report-title">{t('problemReport')}</h3>
                            <button className="modal-close" disabled={problemBusy} onClick={() => setShowProblemReport(false)} aria-label={t('close')}>&times;</button>
                        </div>
                        <p className="about-contact-dialog__desc problem-report-dialog__intro" id="problem-report-description">{t('problemReportDesc')}</p>
                        <div className="setting-row problem-report-dialog__collection">
                            <div className="problem-report-dialog__collection-copy"><strong>{t('problemReportEnable')}</strong><div className="setting-desc">{t('problemReportEnableDesc')}</div></div>
                            <div className="problem-report-dialog__collection-controls">
                                <button type="button" className="btn-link about-action-button problem-report-dialog__reset" disabled={problemBusy} onClick={resetProblemReportSession}>
                                    {problemBusy ? t('loading') : t('problemReportReset')}
                                </button>
                                <label className="switch"><input type="checkbox" checked={config?.bug_report_enabled ?? true} disabled={problemBusy} onChange={async (event) => {
                                setProblemBusy(true);
                                setProblemMessage('');
                                try {
                                    await applyBugReportEnabled(event.target.checked);
                                } catch (err: any) {
                                    // This controlled input remains bound to the last persisted
                                    // config snapshot, so a failed native write naturally rolls
                                    // back without mutating the DOM behind React's back.
                                    setProblemMessage(String(err?.message || err));
                                } finally {
                                    setProblemBusy(false);
                                }
                            }} /><span className="slider"></span></label>
                            </div>
                        </div>
                        <div className="gui-bug-report-tools" role="group" aria-label={t('problemReportKind')}>
                            <div className="gui-bug-report-tools__group">
                                <button type="button" className="gui-bug-report-tool" aria-pressed={problemKind === 'bug'} disabled={problemBusy} onClick={() => setProblemKind('bug')}>{t('problemReportKindBug')}</button>
                                <button type="button" className="gui-bug-report-tool" aria-pressed={problemKind === 'feature'} disabled={problemBusy} onClick={() => setProblemKind('feature')}>{t('problemReportKindFeature')}</button>
                            </div>
                        </div>
                        {problemKind === 'feature' ? <div className="setting-desc">{t('problemReportFeatureHint')}</div> : null}
                        <label className="problem-report-dialog__field"><span className="form-label">{t(problemKind === 'feature' ? 'problemReportFeatureDescription' : 'problemReportDescription')} <em>*</em></span><textarea ref={problemDescriptionRef} className="form-input" rows={5} value={problemDescription} onChange={event => setProblemDescription(event.target.value)} placeholder={t(problemKind === 'feature' ? 'problemReportFeaturePlaceholder' : 'problemReportDescriptionPlaceholder')} /></label>
                        <div className="problem-report-dialog__field problem-report-dialog__attachments-editor">
                            <div className="problem-report-dialog__attachment-head">
                                <span className="form-label">{t('problemReportScreenshots')}</span>
                                <button type="button" className="btn-link about-action-button" disabled={problemBusy || problemScreenshots.length >= 12} onClick={async () => {
                                    try {
                                        // Wails may resolve to null when the native file dialog is cancelled.
                                        // Treat cancellation exactly like selecting no files so the report dialog remains mounted.
                                        const result = await SelectBugReportScreenshots();
                                        const files = Array.isArray(result) ? result : [];
                                        if (!files.length) return;
                                        addProblemReportScreenshots(files);
                                    } catch (err: any) {
                                        setProblemMessage(String(err?.message || err));
                                    }
                                }}>{t('problemReportAddScreenshots')}</button>
                            </div>
                            {problemScreenshots.length > 0 ? (
                                <>
                                    <ul className="problem-report-dialog__attachment-list" aria-label={t('problemReportScreenshots')}>
                                        {problemScreenshots.map((path) => {
                                            const name = path.split(/[\\/]/).pop() || path;
                                            const preview = problemScreenshotPreviews[path];
                                            return (
                                                <li key={path}>
                                                    <button type="button" aria-pressed={path === problemMarkPath} aria-label={t('problemReportSelectShot').replace('{name}', name)} disabled={problemBusy} onClick={() => activateProblemShot(path)} style={{ padding: 0, border: 0, background: 'transparent', boxShadow: path === problemMarkPath ? '0 0 0 2px var(--theme-primary)' : undefined, borderRadius: 4 }}>
                                                        {preview ? <img className="problem-report-dialog__attachment-preview" src={preview} alt="" /> : <span className="problem-report-dialog__attachment-placeholder" aria-hidden="true">IMG</span>}
                                                    </button>
                                                    <span className="problem-report-dialog__attachment-name" title={path}>{name}</span>
                                                    <button
                                                        type="button"
                                                        className="btn-link problem-report-dialog__attachment-remove"
                                                        aria-label={t('problemReportRemoveScreenshot').replace('{name}', name)}
                                                        title={t('problemReportRemoveScreenshot').replace('{name}', name)}
                                                        disabled={problemBusy}
                                                        onClick={() => {
                                                            const next = removeProblemReportScreenshotPath(problemScreenshotsRef.current, path);
                                                            if (next.length === problemScreenshotsRef.current.length) return;
                                                            problemScreenshotsRef.current = next;
                                                            setProblemScreenshots(next);
                                                            setProblemScreenshotPreviews(prev => {
                                                                if (!(path in prev)) return prev;
                                                                const next = { ...prev };
                                                                delete next[path];
                                                                return next;
                                                            });
                                                        }}
                                                    >
                                                        &times;
                                                    </button>
                                                </li>
                                            );
                                        })}
                                    </ul>
                                    <div className="setting-desc">{t('problemReportScreenshotCount').replace('{count}', String(problemScreenshots.length))}</div>
                                    <div ref={setProblemMarkHost} />
                                </>
                            ) : (
                                <div className="setting-desc">{t('problemReportNoScreenshots')} {t('problemReportPasteScreenshot')}</div>
                            )}
                        </div>
                        {myProblemReports.length > 0 && (
                            <section className="problem-report-dialog__history" aria-labelledby="problem-report-history-title">
                                <span className="form-label" id="problem-report-history-title">{t('myProblemReports')}</span>
                                <div className="problem-report-dialog__history-list">
                                    {myProblemReports.map((report, index) => {
                                        const storedKind = problemReportStoredKind(report?.description);
                                        const preview = problemReportDescriptionPreview(problemReportUserDescription(report?.description));
                                        const historyText = storedKind && preview.text ? `${storedKind} · ${preview.text}` : (preview.text || storedKind);
                                        return (
                                            <div className="problem-report-dialog__history-item" key={String(report?.id || index)}>
                                                <div className="problem-report-dialog__history-main">
                                                    <code title={String(report?.id || '')}>{report.id}</code>
                                                    {historyText ? <span className="problem-report-dialog__history-desc" title={preview.title || undefined}>{historyText}</span> : null}
                                                </div>
                                                <span className="problem-report-dialog__history-status">{problemReportStatusLabel(report.status)}</span>
                                            </div>
                                        );
                                    })}
                                </div>
                            </section>
                        )}
                        {problemMessage && <div className="about-contact-dialog__message problem-report-dialog__message" role="status">{problemMessage}</div>}
                        <div className="modal-actions problem-report-dialog__actions">
                            <button className="btn-hide" disabled={problemBusy} onClick={() => setShowProblemReport(false)}>
                                {t('close')}
                            </button>
                            {problemRetryAvailable && (
                                <button
                                    className="btn-link about-action-button"
                                    disabled={problemBusy || !problemDescription.trim()}
                                    onClick={() => { void sendProblemReport(true); }}
                                >
                                    {problemBusy ? t('loading') : t('problemReportRetry')}
                                </button>
                            )}
                            <button
                                className="btn-primary"
                                disabled={problemBusy || !problemDescription.trim()}
                                onClick={() => { void sendProblemReport(false); }}
                            >
                                {problemBusy ? t('loading') : t('problemReportSubmit')}
                            </button>
                        </div>
                    </div>
                </div>
            )}
            {showUpdateModal && updateResult && (
                <UpdateModal
                    updateResult={updateResult}
                    appVersion={APP_VERSION}
                    isDownloading={isDownloading}
                    downloadProgress={downloadProgress}
                    activeDownloadSource={activeDownloadSource}
                    installerPath={installerPath}
                    downloadError={downloadError}
                    isInstalling={isInstallingUpdate}
                    needsElevationHint={isWindows}
                    preferBetaChannel={config?.prefer_beta_channel}
                    updateDecisionPending={updateDecisionPending}
                    t={t}
                    onCancelDownload={handleCancelDownload}
                    onDownload={handleDownload}
                    onInstall={handleInstall}
                    onDeferInstall={handleDeferInstall}
                    onDeferInstallToNextStartup={handleDeferInstallToNextStartup}
                    onIgnoreUpdate={handleIgnoreThisUpdate}
                    onUpdateResultChange={handleUpdateResultChange}
                    onRollbackReleaseChange={handleRollbackRelease}
                    onClose={() => {
                        setShowUpdateModal(false);
                        setDownloadError("");
                    }}
                />
            )}

            {showModelSettings && config && (
                <div className="modal-overlay">
                    <div className="modal-content provider-config-modal">
                        <div className="provider-config-header">
                            <h3>{t("modelSettings")}</h3>
                            <button className="modal-close" onClick={() => setShowModelSettings(false)}>&times;</button>
                        </div>

                        <div className="provider-config-model-tabs-wrap">
                            {(() => {
                                const allModels = (config as any)[activeTool].models;
                                // Filter: show only non-Original models
                                const customModels = allModels.filter((m: any) => m.is_custom);
                                const nonCustomModels = allModels.filter((m: any) => !m.is_custom && m.model_name !== "Original");

                                // Always show all custom models (user can add/remove them)
                                const configurableModels = [...nonCustomModels, ...customModels];
                                const showArrows = configurableModels.length >= 5;

                                return (
                                    <div className="tabs provider-config-tabs">
                                        {showArrows && (
                                            <div className="provider-config-arrow-slot">
                                                {tabStartIndex > 0 && (
                                                    <button
                                                        className="provider-config-arrow-button"
                                                        onClick={() => setTabStartIndex(Math.max(0, tabStartIndex - 1))}
                                                        aria-label={localizeText("Previous providers", "上一页服务商", "上一頁服務商")}
                                                    >
                                                        {'<'}
                                                    </button>
                                                )}
                                            </div>
                                        )}

                                        <div className="provider-config-tab-strip">
                                            {(showArrows ? configurableModels.slice(tabStartIndex, tabStartIndex + 4) : configurableModels).map((model: any, index: number) => {
                                                const globalIndex = allModels.findIndex((m: any) => m.model_name === model.model_name);
                                                const name = model.model_name.toLowerCase();
                                                let badge: { tone: 'accent' | 'warning' | 'neutral' | 'success'; label: string } | null = null;

                                                if (model.has_subscription) {
                                                    badge = { tone: 'accent', label: t("subscription") };
                                                } else if (name.includes("glm") || name.includes("kimi") || name.includes("doubao") || name.includes("minimax")) {
                                                    badge = { tone: 'accent', label: t("monthly") };
                                                } else if (name.includes("deepseek")) {
                                                    badge = { tone: 'warning', label: t("premium") };
                                                } else if (name.includes("xiaomi")) {
                                                    badge = { tone: 'warning', label: t("bigSpender") };
                                                } else if (model.is_custom) {
                                                    badge = { tone: 'neutral', label: t("customized") };
                                                } else if (["aicodemirror", "aigocode", "noin.ai", "gaccode", "coderelay"].some(p => name.includes(p))) {
                                                    badge = { tone: 'success', label: t("forward") };
                                                }

                                                return (
                                                    <button
                                                        key={globalIndex}
                                                        className={`tab-button provider-config-tab-button ${activeTab === globalIndex ? 'active' : ''}`}
                                                        onClick={() => setActiveTab(globalIndex)}
                                                    >
                                                        {getModelDisplayName(model.model_name, lang)}
                                                        {badge && (
                                                            <span className="provider-config-tab-badge" data-tone={badge.tone}>
                                                                {badge.label}
                                                            </span>
                                                        )}
                                                    </button>
                                                );
                                            })}
                                        </div>

                                        {showArrows && (
                                            <div className="provider-config-arrow-slot">
                                                {tabStartIndex + 4 < configurableModels.length && (
                                                    <button
                                                        className="provider-config-arrow-button"
                                                        onClick={() => setTabStartIndex(Math.min(configurableModels.length - 4, tabStartIndex + 1))}
                                                        aria-label={localizeText("Next providers", "下一页服务商", "下一頁服務商")}
                                                    >
                                                        {'>'}
                                                    </button>
                                                )}
                                            </div>
                                        )}
                                    </div>
                                );
                            })()}
                        </div>

                        <div className="provider-config-form-row">
                            {(config as any)[activeTool].models[activeTab].is_custom && (
                                <div className="form-group provider-config-form-group">
                                    <label className="form-label">{t("providerName")}</label>
                                    <input
                                        type="text"
                                        className="form-input"
                                        data-field="model-name"
                                        value={(config as any)[activeTool].models[activeTab].model_name}
                                        onChange={(e) => handleModelNameChange(e.target.value)}
                                        placeholder={t("customProviderPlaceholder")}
                                        spellCheck={false}
                                        autoComplete="off"
                                    />
                                </div>
                            )}

                            {(config as any)[activeTool].models[activeTab].model_name !== "Original" && (
                                <div className="form-group provider-config-form-group">
                                    <label className="form-label">
                                        {t("modelName")}
                                        {activeTool === 'codebuddy' && <span className="provider-config-model-label-hint">{localizeText("(Supports multiple, separated by comma)", "（支持多个，用逗号分隔）", "（支援多個，用逗號分隔）")}</span>}
                                    </label>
                                    <div className="provider-config-model-select-shell">
                                        <div className="provider-config-model-select-row">
                                            {(() => {
                                                const currentModel = (config as any)[activeTool].models[activeTab];
                                                const modelOptions = fetchedModelList.length > 0
                                                    ? fetchedModelList
                                                    : getKnownModelOptions(activeTool, currentModel.model_name);
                                                const currentModelId = currentModel.model_id || '';
                                                const optionsId = `provider-config-model-options-${activeTool}-${activeTab}`;
                                                return (
                                                    <SuggestCombobox
                                                        shellClassName="provider-config-model-combobox"
                                                        inputClassName="form-input provider-config-model-select"
                                                        toggleClassName="provider-config-model-toggle"
                                                        listClassName="provider-config-model-options"
                                                        optionClassName="provider-config-model-option"
                                                        optionValueClassName="provider-config-model-option-id"
                                                        optionDescriptionClassName="provider-config-model-option-name"
                                                        listboxId={optionsId}
                                                        inputProps={{ "data-field": "model-id" }}
                                                        value={currentModelId}
                                                        options={modelOptions.map((model) => ({
                                                            value: model.id || '',
                                                            description: model.name && model.name !== model.id ? model.name : undefined,
                                                        }))}
                                                        open={modelListOpen}
                                                        onOpenChange={setModelListOpen}
                                                        onChange={handleModelIdChange}
                                                        disabled={fetchingModelList}
                                                        openOnEnter
                                                        toggleLabel={localizeText("Show model list", "显示模型列表", "顯示模型列表")}
                                                        emptyText={localizeText("No matching models", "没有匹配的模型", "沒有匹配的模型")}
                                                        placeholder={fetchingModelList
                                                            ? localizeText("Loading...", "加载中...", "載入中...")
                                                            : modelOptions.length > 0
                                                                ? localizeText("Select or type model name", "选择或输入模型名称", "選擇或輸入模型名稱")
                                                                : localizeText("Type model name or click Models", "输入模型名称或点击《模型》获取", "輸入模型名稱或點擊《模型》獲取")}
                                                    />
                                                );
                                                })()}
                                            <button
                                                type="button"
                                                className="btn-link provider-config-fetch-button"
                                                disabled={fetchingModelList}
                                                data-loading={fetchingModelList ? 'true' : 'false'}
                                                onClick={async () => {
                                                    const currentModel = (config as any)[activeTool]?.models?.[activeTab];
                                                    if (!currentModel) return;
                                                    const url = currentModel.model_url;
                                                    const key = currentModel.api_key;
                                                    if (!url || !key) {
                                                        setStatus(localizeText("Please fill in API URL and API Key first", "请先填写 API URL 和 API Key", "請先填寫 API URL 和 API Key"));
                                                        return;
                                                    }
                                                    const protocol = inferProviderModelFetchProtocol(activeTool, currentModel.model_url);
                                                    setFetchingModelList(true);
                                                    setFetchedModelList([]);
                                                    setModelListOpen(false);
                                                    try {
                                                        const userAgent = currentModel.agent_type || currentModel.user_agent || 'openclaw';
                                                        const models = await FetchProviderModels(url, key, protocol, userAgent);
                                                        if (models && models.length > 0) {
                                                            setFetchedModelList(models.map((m: any) => ({ id: m.id || '', name: m.name || '' })));
                                                            setModelListOpen(true);
                                                        } else {
                                                            setModelListOpen(false);
                                                            setStatus(localizeText("Provider returned empty model list", "服务商返回的模型列表为空", "服務商返回的模型列表為空"));
                                                        }
                                                    } catch (e) {
                                                        setModelListOpen(false);
                                                        setStatus(localizeText("Fetch models failed: ", "获取模型列表失败：", "取得模型列表失敗：") + e);
                                                    } finally {
                                                        setFetchingModelList(false);
                                                    }
                                                }}
                                                title={localizeText("Fetch available models from provider", "从服务商获取可用模型", "從服務商取得可用模型")}
                                            >
                                                {fetchingModelList
                                                    ? localizeText("Loading...", "加载中...", "載入中...")
                                                    : localizeText("Models", "模型", "模型")}
                                            </button>
                                        </div>
                                    </div>
                                </div>
                            )}

                            {activeTool === "codex" && (
                                <div className="form-group provider-config-form-group--wire">
                                    <label className="form-label">{localizeText("Wire API", "Wire API", "Wire API")}</label>
                    <input
                        type="text"
                        className="form-input"
                        data-field="wire-api"
                        value={getWireApiValue()}
                        onChange={(e) => handleWireApiChange(e.target.value)}
                        placeholder="responses"
                        spellCheck={false}
                                        autoComplete="off"
                                    />
                                </div>
                            )}</div>

                        {(config as any)[activeTool].models[activeTab].model_name !== "Original" && (
                            <>

                                <div className="form-group">
                                    <div className="provider-config-field-head">
                                        <label className="form-label provider-config-field-label">{t("apiKey")}</label>
                                        {!(config as any)[activeTool].models[activeTab].is_custom && (
                                                <button
                                                    className="btn-link provider-config-link-small"
                                                    onClick={() => handleOpenSubscribe((config as any)[activeTool].models[activeTab].model_name)}
                                                >
                                                    {t("getKey")}
                                                </button>
                                            )
                                        }
                                    </div>
                                    <input
                                        type="password"
                                        className="form-input"
                                        data-field="api-key"
                                        value={(config as any)[activeTool].models[activeTab].api_key}
                                        onChange={(e) => handleApiKeyChange(e.target.value)}
                                        placeholder={t("enterKey")}
                                        spellCheck={false}
                                        autoComplete="off"
                                    />
                                </div>

                                <div className="form-group">
                                        <div className="provider-config-field-head">
                                            <label className="form-label provider-config-field-label">{t("apiEndpoint")}</label>
                                            {(config as any)[activeTool].models[activeTab].is_custom && (
                                                <button
                                                    className="btn-link provider-config-link-small"
                                                    onClick={() => {
                                                        setProviderFilter('all');
                                                        setSelectedProviderForUrl(null);
                                                        setShowProviderSelector(true);
                                                    }}
                                                >
                                                    {t("knownProviders")}
                                                </button>
                                            )}
                                        </div>
                                        <input
                                            type="text"
                                            className="form-input"
                                            data-field="api-url"
                                            value={(config as any)[activeTool].models[activeTab].model_url}
                                            onChange={(e) => handleModelUrlChange(e.target.value)}
                                            placeholder="https://api.example.com/v1"
                                            spellCheck={false}
                                            autoComplete="off"
                                            readOnly={!(config as any)[activeTool].models[activeTab].is_custom}
                                            data-readonly={!(config as any)[activeTool].models[activeTab].is_custom ? 'true' : 'false'}
                                        />
                                    </div>
                            </>
                        )}

                        <div className="provider-config-actions">
                            <button className="btn-primary provider-config-action-primary" onClick={save}>{t("saveChanges")}</button>
                            {(config as any)[activeTool].models[activeTab].is_custom && (
                                <button
                                    className="btn-hide provider-config-action-danger"
                                    onClick={() => {
                                        const allModels = (config as any)[activeTool].models;
                                        const customModels = allModels.filter((m: any) => m.is_custom);
                                        if (customModels.length <= 1) {
                                            showToastMessage(t("cannotRemoveLastCustom"));
                                            return;
                                        }
                                        setConfirmDialog({
                                            show: true,
                                            title: t("confirmDelete"),
                                            message: t("removeCustomProvider"),
                                            onConfirm: () => {
                                                const newModels = allModels.filter((_: any, idx: number) => idx !== activeTab);
                                                const toolCfg = { ...(config as any)[activeTool], models: newModels };
                                                const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
                                                setConfig(newConfig);
                                                setActiveTab(0);
                                                setConfirmDialog({ ...confirmDialog, show: false });
                                            }
                                        });
                                    }}
                                >
                                    {t("delete")}
                                </button>
                            )}
                            {(() => {
                                const allModels = (config as any)[activeTool].models;
                                const customModels = allModels.filter((m: any) => m.is_custom);
                                const canAddMore = customModels.length < 6;
                                return canAddMore && (
                                    <button
                                        className="btn-hide provider-config-action-info"
                                        onClick={() => {
                                            const customCount = customModels.length;
                                            if (customCount >= 6) {
                                                showToastMessage(t("maxCustomProviders"));
                                                return;
                                            }
                                            const newCustomName = customCount === 1 ? "Custom1" : `Custom${customCount}`;
                                            const newCustom = {
                                                model_name: newCustomName,
                                                model_id: "",
                                                model_url: "",
                                                api_key: "",
                                                wire_api: activeTool === "codex" ? "responses" : "",
                                                is_custom: true
                                            };
                                            // Ensure custom models are always at the end
                                            const nonCustom = allModels.filter((m: any) => !m.is_custom);
                                            const existingCustom = allModels.filter((m: any) => m.is_custom);
                                            const newModels = [...nonCustom, ...existingCustom, newCustom];
                                            const toolCfg = { ...(config as any)[activeTool], models: newModels };
                                            const newConfig = new corelib.AppConfig({ ...config, [activeTool]: toolCfg });
                                            setConfig(newConfig);
                                            // Switch to the newly added custom provider
                                            setActiveTab(newModels.length - 1);
                                            // Reset tab scroll to show the new tab
                                            const configurableCount = newModels.filter((m: any) => m.model_name !== "Original").length;
                                            setTabStartIndex(Math.max(0, configurableCount - 4));
                                        }}
                                    >
                                        + {t("addCustomProvider")}
                                    </button>
                                );
                            })()}
                            <button className="btn-hide provider-config-action-secondary" onClick={() => setShowModelSettings(false)}>{t("close")}</button>
                        </div>
                    </div>
                </div>
            )}

            {showProviderSelector && (
                <ProviderSelectorDialog
                    providers={getFilteredProviders()}
                    providerFilter={providerFilter}
                    setProviderFilter={setProviderFilter}
                    selectedProvider={selectedProviderForUrl}
                    setSelectedProvider={setSelectedProviderForUrl}
                    hoveredProvider={hoveredProvider}
                    setHoveredProvider={setHoveredProvider}
                    lang={lang}
                    t={t}
                    localizeText={localizeText}
                    onConfirm={confirmProviderSelection}
                    onClose={() => { setShowProviderSelector(false); setSelectedProviderForUrl(null); setHoveredProvider(null); }}
                />
            )}

            <CloudWorkspaceShareJoinDialog
                open={!!cloudShareJoinURL}
                lang={lang}
                themeMode={aiThemeMode}
                shareURL={cloudShareJoinURL}
                onClose={() => setCloudShareJoinURL('')}
            />
            {/* MaClaw Onboarding Wizard */}
            {/* MaClaw Onboarding Wizard */}
            {showMaclawLLMPopup && (
                <Suspense fallback={<div className="modal-overlay" role="status">{localizeText('Loading…', '正在加载…', '正在載入…')}</div>}>
                <OnboardingWizard
                    lang={lang}
                    hubUrl={referralHandoff?.hubUrl || config?.remote_hub_url || ""}
                    email={config?.remote_email || ""}
                    referralHandoff={referralHandoff?.handoff}
                    brandId={brandInfo?.id}
                    brandDisplayName={brandInfo?.displayName}
                    onClose={() => { setShowMaclawLLMPopup(false); setReferralHandoff(null); }}
                    onLLMConfigured={() => {
                        setMaclawLLMOnline(true);
                        setMaclawLLMConfigured(true);
                        // Reload config to pick up CodeGen model injected into tool configs by SSO.
                        // Delay slightly to avoid racing with SaveConfig writing the file.
                        setTimeout(() => {
                            callBackend(() => LoadConfigForUI()).then((c: any) => setConfig(c)).catch((err) => {
                                console.error("Failed to reload config after LLM configured:", err);
                                // Retry once after a short delay
                                setTimeout(() => {
                                    callBackend(() => LoadConfigForUI()).then((c: any) => setConfig(c)).catch((err2) => {
                                        console.error("Retry reload config also failed:", err2);
                                    });
                                }, 1000);
                            });
                        }, 500);
                    }}
                    onRegistered={async () => {
                        console.info("[onboarding] App:onRegistered:start");
                        await refreshRemotePanel();
                        console.info("[onboarding] App:onRegistered:done");
                    }}
                    onMigrationCompleted={async () => {
                        try {
                            const restored = await callBackend(() => LoadConfigForUI());
                            setConfig(new corelib.AppConfig(restored));
                        } catch (error) {
                            console.warn('[onboarding] failed to refresh restored config snapshot:', error);
                        }
                        try {
                            await refreshRemotePanel();
                        } catch (error) {
                            console.warn('[onboarding] failed to refresh remote panel after migration:', error);
                        }
                    }}
                    onOnboardingCompleted={async () => {
                        const saved = await callBackend(() => PatchConfigFields({ onboarding_done: true }));
                        setConfig(new corelib.AppConfig(saved));
                    }}
                    onSaveField={(patch) => {
                        return saveRemoteConfigField(patch as any);
                    }}
                />
                </Suspense>
            )}

            {hubAuthRejectedPrompt && (
                <ConfirmDialog
                    title={localizeText('Hub Binding Expired', 'Hub 绑定已失效', 'Hub 綁定已失效')}
                    message={localizeText(
                        'Your Hub account has been unbound by the administrator. Would you like to re-register?',
                        '管理员已解除您的 Hub 绑定，是否重新注册？',
                        '管理員已解除您的 Hub 綁定，是否重新註冊？'
                    )}
                    t={(key) => key === 'cancel' ? localizeText('Later', '稍后', '稍後') : localizeText('Re-register', '重新注册', '重新註冊')}
                    onCancel={() => setHubAuthRejectedPrompt(false)}
                    onConfirm={() => { setHubAuthRejectedPrompt(false); requestOnboarding(); }}
                />
            )}

            {sensitivePermissionRequest && (
                <div className="modal-overlay" data-testid="sensitive-permission-dialog">
                    <div className="modal-content sensitive-permission-modal">
                        <h3>{sensitivePermissionRequest.kind === 'commit' ? localizeText('Digital employee action', '\u6570\u5b57\u5458\u5de5\u64cd\u4f5c\u786e\u8ba4', '\u6578\u4f4d\u54e1\u5de5\u64cd\u4f5c\u78ba\u8a8d') : localizeText('Sensitive Information Request', '\u654f\u611f\u4fe1\u606f\u67e5\u8be2\u786e\u8ba4', '\u654f\u611f\u8cc7\u8a0a\u67e5\u8a62\u78ba\u8a8d')}</h3>
                        <p className="sensitive-permission-modal__copy">
                            {sensitivePermissionRequest.kind === 'commit' ? localizeText('A digital employee wants to send a file into this conversation. Allow runs this call once.', '\u6570\u5b57\u5458\u5de5\u8981\u628a\u6587\u4ef6\u53d1\u8fdb\u5f53\u524d\u4f1a\u8bdd\u3002\u5141\u8bb8\u53ea\u653e\u884c\u8fd9\u4e00\u6b21\u3002', '\u6578\u4f4d\u54e1\u5de5\u8981\u628a\u6a94\u6848\u767c\u9032\u76ee\u524d\u5c0d\u8a71\u3002\u5141\u8a31\u53ea\u653e\u884c\u9019\u4e00\u6b21\u3002') : localizeText('A digital employee is requesting permission to answer a password or sensitive information query.', '\u6570\u5b57\u5458\u5de5\u6b63\u5728\u8bf7\u6c42\u8bb8\u53ef\uff0c\u4ee5\u56de\u590d\u5bc6\u7801\u6216\u654f\u611f\u4fe1\u606f\u67e5\u8be2\u3002', '\u6578\u5b57\u54e1\u5de5\u6b63\u5728\u8acb\u6c42\u8a31\u53ef\uff0c\u4ee5\u56de\u8986\u5bc6\u78bc\u6216\u654f\u611f\u8cc7\u8a0a\u67e5\u8a62\u3002')}
                        </p>
                        <div className="sensitive-permission-modal__query">
                            {sensitivePermissionRequest.query}
                        </div>
                        <p className="sensitive-permission-modal__note">
                            {localizeText('No response within 1 minute will be treated as denied.', '1 \u5206\u949f\u5185\u672a\u54cd\u5e94\u5c06\u9ed8\u8ba4\u62d2\u7edd\u3002', '1 \u5206\u9418\u5167\u672a\u56de\u61c9\u5c07\u9810\u8a2d\u62d2\u7d55\u3002')}
                            {sensitivePermissionQueue.length > 0 ? ' ' + localizeText('{count} pending request(s).', '\u8fd8\u6709 {count} \u4e2a\u5f85\u786e\u8ba4\u8bf7\u6c42\u3002', '\u9084\u6709 {count} \u500b\u5f85\u78ba\u8a8d\u8acb\u6c42\u3002').replace('{count}', String(sensitivePermissionQueue.length)) : ''}
                        </p>
                        <div className="modal-actions sensitive-permission-modal__actions">
                            <button className="btn-secondary" onClick={() => respondSensitivePermission('deny')}>{localizeText('Deny', '\u62d2\u7edd', '\u62d2\u7d55')}</button>
                            <button className="btn-primary" onClick={() => respondSensitivePermission('allow')}>{localizeText('Allow', '\u5141\u8bb8', '\u5141\u8a31')}</button>
                        </div>
                    </div>
                </div>
            )}

            {/* Thanks Modal */}
            {showThanksModal && (
                <Suspense fallback={null}>
                    <ThanksModal
                        content={thanksContent}
                        t={t}
                        onClose={() => setShowThanksModal(false)}
                    />
                </Suspense>
            )}

            {/* Confirm Dialog */}
            {confirmDialog.show && (
                <ConfirmDialog
                    title={confirmDialog.title}
                    message={confirmDialog.message}
                    t={t}
                    onCancel={() => {
                        setConfirmDialog({ ...confirmDialog, show: false });
                        confirmDialog.onCancel?.();
                    }}
                    onConfirm={confirmDialog.onConfirm}
                    confirmText={confirmDialog.confirmText}
                    cancelText={confirmDialog.cancelText}
                />
            )}

            {/* Favorite Employee Replace Picker */}
            {showFavReplacePicker && (
                <FavoriteEmployeeReplacePicker
                    currentSlots={favoriteEmployeeReplaceSlots}
                    newVeName={showFavReplacePicker.ve.name}
                    onReplace={handleReplaceFavorite}
                    onCancel={() => setShowFavReplacePicker(null)}
                    lang={lang}
                />
            )}

            {/* Proxy Settings Dialog (project-level only) */}
            {showProxySettings && config && (
                <ProjectProxySettingsDialog
                    config={config}
                    selectedProjectForLaunch={selectedProjectForLaunch}
                    setConfig={setConfig}
                    t={t}
                    saveLabel={localizeText("Save", "保存", "儲存")}
                    onClose={() => setShowProxySettings(false)}
                />
            )}

            {showInstallSkillModal && config && (
                <InstallSkillModal
                    config={config}
                    skills={skills}
                    activeTool={activeTool}
                    installLocation={installLocation}
                    setInstallLocation={setInstallLocation}
                    installProject={installProject}
                    setInstallProject={setInstallProject}
                    selectedSkillsToInstall={selectedSkillsToInstall}
                    setSelectedSkillsToInstall={setSelectedSkillsToInstall}
                    isBatchInstalling={isBatchInstalling}
                    setIsBatchInstalling={setIsBatchInstalling}
                    isMarketplaceInstalling={isMarketplaceInstalling}
                    setIsMarketplaceInstalling={setIsMarketplaceInstalling}
                    t={t}
                    switchTool={switchTool}
                    showToastMessage={showToastMessage}
                    onClose={() => setShowInstallSkillModal(false)}
                />
            )}

            {showToast && (
                <div key={toastKey} className="toast" style={{ animationDuration: `${toastDuration}ms` }}>{toastMessage}</div>
            )}
            <AndroidQRScanDialog />
            <BotCollabChatHost lang={lang} />
                </div>
            </div>
        </div>
    );
}
export default App;

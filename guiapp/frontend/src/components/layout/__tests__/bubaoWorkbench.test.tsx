// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useState, type ReactElement } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { DialogProvider } from '../../CustomDialog';
import { ToastProvider } from '../../Toast';
import { EVENT_BUBAO_PROFILE_BRIEFING, EVENT_BUBAO_QUEUE_UPDATE, EVENT_BUBAO_TASK_STATUS, EVENT_OPEN_BUBAO_WORKBENCH, EVENT_OPEN_NEW_TASK_WIZARD, EVENT_PROJECT_TASK_ACTIVATE } from '../../../constants/events';
import { LEGACY_TASK_LIST_ORDER_STORAGE_KEY } from '../SidebarTaskManagement';
import { resetCloudAssistantForTests } from '../cloudAgentAssistant';
import { resetAttachmentFileTypeIconCacheForTests } from '../../ai/attachmentFileTypeIcon';
import { maximizedInlineStyle } from '../../ai/aiAssistantPanelTheme';
import { resetCloudAgentsEnabledForTests } from '../cloudAgentAvailability';
import { resetCloudTaskPlaceForTests } from '../taskPlace';
import { applyStewardReport, applyStewardRoute, parseStewardReport, planStewardTurn, resetStewardForTests, stewardReportSentence, stewardTaskByMBotRequest, type BubaoProfileRef, type BubaoProviderRef, type StewardReport } from '../bubaoSteward';
import { appendBubaoBriefingMessage, appendBubaoChatMessage, bubaoChatHydrationSettledForTests, getBubaoChatMessages, resetBubaoChatForTests, setBubaoChatPersistBridgeForTests, BUBAO_CHAT_HOT_MESSAGES, type BubaoChatPersistedState } from '../bubaoChat';
import { flushBubaoChatDigestNow } from '../bubaoChatDigest';
import { normalizeBubaoProfileBriefing, type BubaoProfileBriefing } from '../bubaoProfile';
import { resetBubaoInputHistoryForTests } from '../bubaoInputHistory';
import { resetBubaoMbotReportsForTests } from '../bubaoMbot';
import { bumpBubaoUnread, getBubaoUnreadCount, resetBubaoUnreadForTests } from '../bubaoUnread';
import { getBubaoReturnCloudTask, getBubaoReturnTask, noteBubaoReturnTask, resetBubaoReturnTaskForTests } from '../bubaoReturn';
import { dismissBubaoCover, getBubaoCoverOpen, resetBubaoCoverForTests } from '../bubaoCover';
import { resetBubaoPermissionForTests } from '../bubaoPermission';
import { BUBAO_VOICE_STORAGE_KEY } from '../bubaoVoice';
import { BUBAO_BOARD_MAX_WIDTH, BUBAO_BOARD_MIN_WIDTH, BUBAO_BOARD_WIDTH_STORAGE_KEY, bubaoBoardWidthLimit, clampBubaoBoardWidth } from '../BubaoWorkbench';
import { resetBubaoDefaultImageIconForTests } from '../bubaoFileIcon';
import { isWindowDragArmTarget } from '../../../utils/windowDrag';

// The suite registers these matchers through expect.extend below; declare them
// so tsc (npm run build) sees the augmented Assertion instead of TS2339.
declare module 'vitest' {
    interface Assertion<T = any> {
        toHaveAttribute(name: string, expected: string): void;
        toHaveValue(expected: string): void;
    }
}

const {
    voiceHandlers,
    voiceOptions,
    voiceDevices,
    voiceMockState,
    voiceToggle,
    bubaoCreateTaskMock,
    bubaoAnalyzeIntentMock,
    bubaoAnalyzeBoardIntentMock,
    bubaoInspectFilesMock,
    bubaoCreateRoutedTaskMock,
    bubaoBreakdownMock,
    bubaoDispatchTriggerMock,
    bubaoScopeMatchMock,
    bubaoDispatchPlanMock,
    bubaoConnectorsMock,
    bubaoProfileBriefingMock,
    bubaoProfileSwitchClassMock,
    bubaoRunMBotTaskMock,
    bubaoStopTaskMock,
    bubaoSendCommandMock,
    bubaoSteerTaskMock,
    bubaoImproveTaskMock,
    bubaoOpsTurnMock,
    bubaoOpsConfirmMock,
    bubaoTaskStatusMock,
    bubaoPatrolConfirmMock,
    bubaoChatRotateSessionMock,
    bubaoChatListSessionsMock,
    bubaoChatLoadSessionMock,
    bubaoChatDigestGetMock,
    bubaoChatDigestUpdateMock,
    bubaoChatDigestResumeMock,
    listTasksMock,
    bubaoComposeReplyMock,
    setBubaoPetWorkingMock,
    resolveBubaoModelMock,
    resolveBubaoPairingMock,
    patchConfigFieldsMock,
    saveConfigMock,
    createScheduledTaskMock,
    pauseScheduledTaskMock,
    cancelSessionMock,
    selectAIAssistantFilesMock,
    fileTypeIconMock,
    defaultImageIconMock,
    createDesktopBotMock,
    createCloudAgentMock,
    toolsCallMock,
    localRelayMCPMock,
    speakBubaoMessageMock,
    eventsEmitMock,
    eventsOnMock,
    getPanelMock,
    loadConfigMock,
    listExpertsMock,
    cloudWorkspaceEntitlementMock,
    getMaclawLLMProvidersMock,
    captureBugReportMock,
    listCloudAgentsMock,
    bubaoHideWindowMock,
    bubaoMaximizeToggleMock,
    bubaoChatPersistEpoch,
    loadBubaoChatStateMock,
    saveBubaoChatStateMock,
} = vi.hoisted(() => ({
    voiceHandlers: [] as Array<(text: string) => void>,
    voiceOptions: [] as unknown[],
    voiceDevices: [] as string[],
    // useVoiceInput 的替身状态：用例在 render 前改这里来摆「ASR 未就绪 /
    // 出错」等布宝工作台要照实显示的语音状态。
    voiceMockState: { state: 'idle', asrReady: true, error: '' as string | null },
    voiceToggle: vi.fn(),
    bubaoCreateTaskMock: vi.fn(),
    bubaoAnalyzeIntentMock: vi.fn(),
    bubaoInspectFilesMock: vi.fn(),
    bubaoCreateRoutedTaskMock: vi.fn(),
    bubaoBreakdownMock: vi.fn(),
    bubaoDispatchTriggerMock: vi.fn(),
    bubaoScopeMatchMock: vi.fn(),
    bubaoDispatchPlanMock: vi.fn(),
    bubaoConnectorsMock: vi.fn(),
    bubaoProfileBriefingMock: vi.fn(),
    bubaoProfileSwitchClassMock: vi.fn(),
    bubaoRunMBotTaskMock: vi.fn(),
    bubaoStopTaskMock: vi.fn(),
    bubaoSendCommandMock: vi.fn(),
    bubaoSteerTaskMock: vi.fn(),
    bubaoImproveTaskMock: vi.fn(),
    bubaoOpsTurnMock: vi.fn(),
    bubaoOpsConfirmMock: vi.fn(),
    bubaoTaskStatusMock: vi.fn(),
    bubaoPatrolConfirmMock: vi.fn(),
    bubaoChatRotateSessionMock: vi.fn(),
    bubaoChatListSessionsMock: vi.fn(),
    bubaoChatLoadSessionMock: vi.fn(),
    bubaoChatDigestGetMock: vi.fn(),
    bubaoChatDigestUpdateMock: vi.fn(),
    bubaoChatDigestResumeMock: vi.fn(),
    listTasksMock: vi.fn(),
    bubaoComposeReplyMock: vi.fn(),
    setBubaoPetWorkingMock: vi.fn(),
    resolveBubaoModelMock: vi.fn(),
    resolveBubaoPairingMock: vi.fn(),
    patchConfigFieldsMock: vi.fn(),
    saveConfigMock: vi.fn(),
    createScheduledTaskMock: vi.fn(),
    pauseScheduledTaskMock: vi.fn(),
    cancelSessionMock: vi.fn(),
    selectAIAssistantFilesMock: vi.fn(),
    fileTypeIconMock: vi.fn(),
    defaultImageIconMock: vi.fn(),
    createDesktopBotMock: vi.fn(),
    createCloudAgentMock: vi.fn(),
    toolsCallMock: vi.fn(),
    localRelayMCPMock: vi.fn(),
    speakBubaoMessageMock: vi.fn(),
    eventsEmitMock: vi.fn(),
    eventsOnMock: vi.fn((..._args: unknown[]) => vi.fn()),
    getPanelMock: vi.fn(),
    loadConfigMock: vi.fn(),
    listExpertsMock: vi.fn(),
    cloudWorkspaceEntitlementMock: vi.fn(),
    captureBugReportMock: vi.fn().mockResolvedValue(''),
    listCloudAgentsMock: vi.fn(),
    bubaoHideWindowMock: vi.fn(),
    bubaoMaximizeToggleMock: vi.fn(),
    // 存档水合是异步的。上一个用例还没落定的那次 Load 不能写进下一个用例：
    // 代数对不上就永远不返回，hydrate 的 then 不会去改这一轮的消息。
    bubaoChatPersistEpoch: { n: 0 },
    loadBubaoChatStateMock: vi.fn(),
    saveBubaoChatStateMock: vi.fn(),
    getMaclawLLMProvidersMock: vi.fn(),
    bubaoAnalyzeBoardIntentMock: vi.fn().mockResolvedValue({ used: false, facet: 'total', topic: '', negated: false }),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    OpenFileOrShowInFolder: vi.fn(),
    OpenProjectDirectory: vi.fn(),
    SelectWorkingDir: vi.fn(),
    GetRemoteCodingTaskMeta: vi.fn().mockResolvedValue({ host: '10.0.0.8', user: 'ubuntu', port: 22, work_dir: '/app' }),
    UpdateRemoteCodingTaskMeta: vi.fn().mockResolvedValue(undefined),
    TestRemoteSSHConnection: vi.fn().mockResolvedValue('SSH ok'),
    CloudWorkspaceEntitlement: (...args: unknown[]) => cloudWorkspaceEntitlementMock(...args),
    CreateCloudWorkspace: vi.fn(),
    ProvisionCloudWorkspaceTask: vi.fn(),
    CloudWorkspaceTaskProvisionStatus: vi.fn(),
    CompleteCloudWorkspaceTaskProvision: vi.fn(),
    AbortCloudWorkspaceTaskProvision: vi.fn(),
    RenameCloudWorkspace: vi.fn(),
    DeleteCloudWorkspace: vi.fn(),
    ForceDeleteCloudWorkspace: vi.fn(),
    RestoreCloudWorkspace: vi.fn(),
    RestoreCloudWorkspaceTasks: vi.fn().mockResolvedValue([]),
    CloudWorkspaceCacheDir: vi.fn().mockResolvedValue({ local_path: '' }),
    PrepareCloudWorkspace: vi.fn().mockResolvedValue({ local_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a' }),
    ResumeCloudWorkspaceTask: vi.fn().mockResolvedValue({ working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces-readonly/tenant_default/cws_a' }),
    SyncCloudWorkspaceFiles: vi.fn().mockResolvedValue({ local_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a' }),
    GetCodingWorkbenchDirectory: vi.fn().mockResolvedValue({ root: '', entries: [] }),
    DeleteCodingWorkbenchEntry: vi.fn().mockResolvedValue(undefined),
    DownloadCloudAgentWorkspace: vi.fn().mockResolvedValue(''),
    GetCodingWorkbenchFilePreview: vi.fn(),
    GetCodingWorkbenchEntryProperties: vi.fn(),
    IsCodingWorkbenchVSCodeAvailable: vi.fn().mockResolvedValue(false),
    OpenCodingWorkbenchFileInVSCode: vi.fn(),
    OpenCodingWorkbenchFileLocally: vi.fn(),
    DownloadCodingWorkbenchEntry: vi.fn(),
    ExportLatexSubmissionZip: vi.fn(),
    ListExperts: (...args: unknown[]) => listExpertsMock(...args),
    ListLatexTemplates: vi.fn().mockResolvedValue('{"templates":[]}'),
    ListManagedIndustryExperts: vi.fn().mockResolvedValue('[]'),
    GetCloudWorkspaceShare: vi.fn().mockResolvedValue({ recipients: [] }),
    CreateCloudWorkspaceShare: vi.fn(),
    StopCloudWorkspaceShare: vi.fn(),
    UpdateCloudWorkspaceShareRecipient: vi.fn(),
    RemoveCloudWorkspaceShareRecipient: vi.fn(),
    CopyTaskFilesToCloudWorkspace: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
    CopyCloudWorkspaceTaskFilesToLocal: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
    CreateCloudAgent: (...args: unknown[]) => createCloudAgentMock(...args),
    CopyTaskFilesToCloudAgent: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
    CopyCloudAgentFilesToLocal: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
    ClearTransferredTaskFiles: vi.fn().mockResolvedValue(undefined),
    RetireTransferredLocalTask: vi.fn().mockResolvedValue(undefined),
    DeleteCloudAgent: vi.fn().mockResolvedValue(undefined),
    DuplicateTask: vi.fn(),
    ChooseFileCompanionFiles: vi.fn().mockResolvedValue([]),
    ShowFileCompanion: vi.fn().mockResolvedValue(undefined),
    LoadConfig: (...args: unknown[]) => loadConfigMock(...args),
    RenameCloudAgent: vi.fn(),
    ResumeCloudAgent: vi.fn(),
    StopCloudAgent: vi.fn(),
    UploadDirectoryToCloudAgent: vi.fn(),
    UploadFilesToCloudAgent: vi.fn(),
    SaveConfig: (...args: unknown[]) => saveConfigMock(...args),
    CreateScheduledTask: (...args: unknown[]) => createScheduledTaskMock(...args),
    PauseScheduledTask: (...args: unknown[]) => pauseScheduledTaskMock(...args),
    CancelAIAssistantSessionForSession: (...args: unknown[]) => cancelSessionMock(...args),
    SelectAIAssistantFiles: (...args: unknown[]) => selectAIAssistantFilesMock(...args),
    AIAssistantFileTypeIconDataURL: (...args: unknown[]) => fileTypeIconMock(...args),
    AIAssistantDefaultImageIconDataURL: (...args: unknown[]) => defaultImageIconMock(...args),
    CreateDesktopBot: (...args: unknown[]) => createDesktopBotMock(...args),
    toolsCall: (...args: unknown[]) => toolsCallMock(...args),
    localRelayMCP: (...args: unknown[]) => localRelayMCPMock(...args),
    BubaoCreateTask: (...args: unknown[]) => bubaoCreateTaskMock(...args),
    BubaoOpsTurn: (...args: unknown[]) => bubaoOpsTurnMock(...args),
    BubaoOpsConfirm: (...args: unknown[]) => bubaoOpsConfirmMock(...args),
    BubaoAnalyzeIntent: (...args: unknown[]) => bubaoAnalyzeIntentMock(...args),
    BubaoAnalyzeBoardIntent: (...args: unknown[]) => bubaoAnalyzeBoardIntentMock(...args),
    BubaoInspectFiles: (...args: unknown[]) => bubaoInspectFilesMock(...args),
    BubaoCreateRoutedTask: (...args: unknown[]) => bubaoCreateRoutedTaskMock(...args),
    BubaoBreakdown: (...args: unknown[]) => bubaoBreakdownMock(...args),
    BubaoDispatchTrigger: (...args: unknown[]) => bubaoDispatchTriggerMock(...args),
    BubaoScopeMatch: (...args: unknown[]) => bubaoScopeMatchMock(...args),
    BubaoDispatchPlan: (...args: unknown[]) => bubaoDispatchPlanMock(...args),
    BubaoConnectors: (...args: unknown[]) => bubaoConnectorsMock(...args),
    BubaoProfileBriefing: (...args: unknown[]) => bubaoProfileBriefingMock(...args),
    BubaoProfileSwitchClass: (...args: unknown[]) => bubaoProfileSwitchClassMock(...args),
    BubaoRunMBotTask: (...args: unknown[]) => bubaoRunMBotTaskMock(...args),
    BubaoStopTask: (...args: unknown[]) => bubaoStopTaskMock(...args),
    BubaoSendTaskCommand: (...args: unknown[]) => bubaoSendCommandMock(...args),
    BubaoSteerTask: (...args: unknown[]) => bubaoSteerTaskMock(...args),
    BubaoImproveTask: (...args: unknown[]) => bubaoImproveTaskMock(...args),
    BubaoTaskStatus: (...args: unknown[]) => bubaoTaskStatusMock(...args),
    BubaoTaskProgress: (...args: unknown[]) => bubaoTaskStatusMock(...args),
    BubaoPatrolConfirm: (...args: unknown[]) => bubaoPatrolConfirmMock(...args),
    BubaoChatRotateSession: (...args: unknown[]) => bubaoChatRotateSessionMock(...args),
    BubaoChatListSessions: (...args: unknown[]) => bubaoChatListSessionsMock(...args),
    BubaoChatLoadSession: (...args: unknown[]) => bubaoChatLoadSessionMock(...args),
    BubaoChatDigestGet: (...args: unknown[]) => bubaoChatDigestGetMock(...args),
    BubaoChatDigestUpdate: (...args: unknown[]) => bubaoChatDigestUpdateMock(...args),
    BubaoChatDigestResume: (...args: unknown[]) => bubaoChatDigestResumeMock(...args),
    BubaoChatDeleteSession: vi.fn().mockResolvedValue(undefined),
    BubaoPendingActions: vi.fn().mockResolvedValue([]),
    ListTasks: (...args: unknown[]) => listTasksMock(...args),
    BubaoComposeReply: (...args: unknown[]) => bubaoComposeReplyMock(...args),
    SpeakBubaoMessage: (...args: unknown[]) => speakBubaoMessageMock(...args),
    SetBubaoPetWorking: (...args: unknown[]) => setBubaoPetWorkingMock(...args),
    CaptureGUIBugReportScreenshot: (...args: unknown[]) => captureBugReportMock(...args),
    DiscardGUIBugReportScreenshot: vi.fn().mockResolvedValue(undefined),
    GUIBugReportScreenshotDataURL: vi.fn().mockResolvedValue(''),
    SubmitGUIBugReport: vi.fn(),
    ResolveBubaoAssistantModel: (...args: unknown[]) => resolveBubaoModelMock(...args),
    ResolveBubaoModelPairing: (...args: unknown[]) => resolveBubaoPairingMock(...args),
    PatchConfigFields: (...args: unknown[]) => patchConfigFieldsMock(...args),
    GetMaclawLLMProfilePanelState: (...args: unknown[]) => getPanelMock(...args),
    GetMaclawLLMProviders: (...args: unknown[]) => getMaclawLLMProvidersMock(...args),
    SaveMaclawLLMProfiles: vi.fn().mockResolvedValue(undefined),
    FetchMaclawLLMProfileModels: vi.fn().mockResolvedValue([]),
    TestMaclawLLMProfile: vi.fn().mockResolvedValue(undefined),
    ListCloudAgents: (...args: unknown[]) => listCloudAgentsMock(...args),
    // 水合要对着返回值调 .catch。vi.fn() 没装实现时返回 undefined，
    // 宿主一挂载就崩。读不到存档按产品路径拒绝：hydrate 接住后内存照旧。
    LoadBubaoChatState: () => {
        const pending = loadBubaoChatStateMock();
        if (pending != null && typeof (pending as { then?: unknown }).then === 'function') {
            return pending;
        }
        return Promise.reject(new Error('no bubao chat archive'));
    },
    SaveBubaoChatState: (...args: unknown[]) => saveBubaoChatStateMock(...args),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsEmit: (...args: unknown[]) => eventsEmitMock(...args),
    EventsOn: (...args: unknown[]) => eventsOnMock(...args),
    EventsOff: vi.fn(),
}));

vi.mock('../../ai/useVoiceInput', () => ({
    useVoiceInput: (onTranscribed: (text: string) => void, device?: string, options?: unknown) => {
        voiceHandlers.push(onTranscribed);
        voiceOptions.push(options);
        voiceDevices.push(device ?? '');
        return {
            state: voiceMockState.state,
            asrReady: voiceMockState.asrReady,
            toggle: voiceToggle,
            startHold: vi.fn(),
            stopHold: vi.fn(),
            holdRecording: false,
            duration: 0,
            isSpeaking: false,
            segmentCount: 0,
            error: voiceMockState.error,
            onAudioLevelRef: { current: null },
        };
    },
}));

import { SidebarTaskManagement } from '../SidebarTaskManagement';
import { BubaoWorkbench, type BubaoCatalogTask, type BubaoSavedPet } from '../BubaoWorkbench';
import { BubaoWorkbenchHost } from '../BubaoWorkbenchHost';
import { BubaoModelAssignment } from '../../remote/BubaoModelAssignment';
import { BubaoModelPairingCard } from '../../remote/BubaoModelPairingCard';
import { LLMProfileAssignments } from '../../remote/LLMProfileAssignments';

const keptTask = {
    id: 'task-kept',
    name: 'Kept task',
    project_path: 'D:/work/tasks/kept',
    last_activity: '2026-01-02T03:04:05Z',
};

const hubProvider: BubaoProviderRef = { id: 'prov-hub', name: 'MaClaw官方', is_hub_service: true, models: ['auto', 'high'] };
const otherProvider: BubaoProviderRef = { id: 'prov-other', name: 'Other', models: ['gpt'] };

const panelState = {
    providers: [
        { id: 'prov-hub', name: 'MaClaw官方', is_hub_service: true, models: ['auto', 'high'], connection_test_passed: true },
        { id: 'prov-other', name: 'Other', models: ['gpt'], connection_test_passed: true },
    ],
    profiles: {
        version: 1,
        assistant: { provider_id: 'prov-hub', model: 'auto' },
        coding: { provider_id: 'prov-hub', model: 'auto', inherit_assistant: true },
        caption: {},
    },
    assistant: { provider_id: 'prov-hub', provider_name: 'MaClaw官方', model: 'auto' },
    coding: { provider_id: 'prov-hub', provider_name: 'MaClaw官方', model: 'auto', inherit_assistant: true },
    revision: 'rev-bubao',
};

function renderDesk(extra?: {
    underlyingTabId?: string | null;
    activeTabKey?: string;
    catalog?: BubaoCatalogTask[];
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    profile?: BubaoProfileRef | null;
    providers?: BubaoProviderRef[];
    availability?: string;
    defaultOpen?: boolean;
    /** 工作台右上角的窗口控制对。缺省给两个空 mock —— 产品里 App 总是
     * 传，测试的 DOM 因此与生产一致；传 undefined 才是「没有这对按钮」。 */
    onHideWindow?: () => void | undefined;
    onToggleMaximize?: () => void | undefined;
    maximized?: boolean;
}) {
    const onOpenTask = vi.fn();
    const state = {
        underlyingTabId: extra?.underlyingTabId ?? keptTask.project_path,
        activeTabKey: extra?.activeTabKey,
        catalog: extra?.catalog ?? [keptTask],
        livePaths: extra?.livePaths,
        sidebarTasks: [keptTask],
        savedPet: extra?.savedPet,
        profile: extra?.profile,
        providers: extra?.providers,
        availability: extra?.availability,
        defaultOpen: extra?.defaultOpen,
        // 传键但值为 undefined = 「宿主没给这对回调」（按钮不渲染）；
        // 不传键 = 缺省 mock，DOM 与生产一致。
        onHideWindow: extra && 'onHideWindow' in extra ? extra.onHideWindow : bubaoHideWindowMock,
        onToggleMaximize: extra && 'onToggleMaximize' in extra ? extra.onToggleMaximize : bubaoMaximizeToggleMock,
        maximized: extra?.maximized ?? false,
    };
    function Desk() {
        return (
            <DialogProvider>
                <SidebarTaskManagement
                    lang="zh"
                    tasks={state.sidebarTasks}
                    renamingTaskPath={null}
                    setRenamingTaskPath={vi.fn()}
                    renameValue=""
                    setRenameValue={vi.fn()}
                    resumeTask={onOpenTask}
                    createTask={vi.fn()}
                    refreshTasks={vi.fn()}
                    taskContextMenu={null}
                    setTaskContextMenu={vi.fn()}
                    renameTask={vi.fn()}
                    pinTask={vi.fn()}
                    hideTask={vi.fn()}
                    showCloudWorkspaceManagement
                />
                <BubaoWorkbenchHost
                    lang="zh"
                    underlyingTabId={state.underlyingTabId}
                    activeTabKey={state.activeTabKey}
                    tasks={state.catalog}
                    livePaths={state.livePaths}
                    savedPet={state.savedPet}
                    profile={state.profile}
                    providers={state.providers}
                    availability={state.availability}
                    defaultOpen={state.defaultOpen}
                    onHideWindow={state.onHideWindow}
                    onToggleMaximize={state.onToggleMaximize}
                    maximized={state.maximized}
                    onOpenTask={onOpenTask}
                />
            </DialogProvider>
        );
    }
    const view = render(<Desk />);
    function paint() {
        view.rerender(<Desk />);
    }
    return {
        onOpenTask,
        ...view,
        showCatalog(catalog: BubaoCatalogTask[]) {
            state.catalog = catalog;
            paint();
        },
        updateDesk(next: Partial<typeof state>) {
            Object.assign(state, next);
            paint();
        },
    };
}

function openWorkbench() {
    fireEvent.click(screen.getByTestId('task-pane-bubao'));
    return screen.findByTestId('bubao-cover');
}

function typeDraft(text: string) {
    fireEvent.change(screen.getByTestId('bubao-draft'), { target: { value: text } });
}

function sendDraft(text: string) {
    typeDraft(text);
    fireEvent.click(screen.getByTestId('bubao-send'));
}

// A turn that does no binding still clears its busy flag on a microtask.
async function settleTurn() {
    await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
    });
}

function replyText(): string {
    return screen.getAllByTestId('bubao-reply').map((node) => node.textContent || '').join('\n');
}

expect.extend({
    toHaveAttribute(received: Element, name: string, expected: string) {
        const actual = received?.getAttribute?.(name);
        return {
            pass: actual === expected,
            message: () => `attribute ${name}: expected ${JSON.stringify(expected)}, received ${JSON.stringify(actual)}`,
        };
    },
    toHaveValue(received: { value?: string }, expected: string) {
        return {
            pass: received?.value === expected,
            message: () => `value: expected ${JSON.stringify(expected)}, received ${JSON.stringify(received?.value)}`,
        };
    },
});

async function taskByGoal(goal: string): Promise<HTMLElement> {
    let row: HTMLElement | undefined;
    await waitFor(() => {
        row = screen.getAllByTestId('bubao-task').find((item) => item.getAttribute('data-goal') === goal);
        if (!row) throw new Error(`no task for ${goal}`);
    });
    return row as HTMLElement;
}

describe('布宝工作台', () => {
    beforeEach(() => {
        resetStewardForTests();
        // 聊天 store 是模块级状态（bubaoChat.ts），跨用例共享。
        bubaoChatPersistEpoch.n += 1;
        const chatEpoch = bubaoChatPersistEpoch.n;
        loadBubaoChatStateMock.mockReset();
        loadBubaoChatStateMock.mockImplementation(() => Promise.resolve({
            messages: [],
            archived: [],
            spokenKeys: [],
            cleared: false,
            lastSeq: 0,
        }).then((state) => {
            if (chatEpoch !== bubaoChatPersistEpoch.n) return new Promise(() => {});
            return state;
        }));
        saveBubaoChatStateMock.mockReset();
        saveBubaoChatStateMock.mockResolvedValue(undefined);
        resetBubaoChatForTests();
        // 附件召回历史同样是模块级状态（bubaoInputHistory.ts）。
        resetBubaoInputHistoryForTests();
        // 未读角标的计数同样是模块级状态（bubaoUnread.ts），跨用例共享。
        resetBubaoUnreadForTests();
        // 「布宝归家」的来路也是模块级状态（bubaoReturn.ts）。
        resetBubaoReturnTaskForTests();
        // 盖子开闭的发布值同样住在模块级（bubaoCover.ts），面板标题条读它让位。
        resetBubaoCoverForTests();
        // 授权档位住在模块内存（bubaoPermission.ts），每个用例从「跟随全局」开始。
        resetBubaoPermissionForTests();
        // 右上角窗口控制对的回调也是跨用例共享的 mock。
        bubaoHideWindowMock.mockReset();
        bubaoMaximizeToggleMock.mockReset();
        resetBubaoMbotReportsForTests();
        voiceOptions.length = 0;
        voiceDevices.length = 0;
        voiceMockState.state = 'idle';
        voiceMockState.asrReady = true;
        voiceMockState.error = '';
        voiceToggle.mockReset();
        bubaoCreateTaskMock.mockReset();
        bubaoCreateTaskMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made' });
        bubaoTaskStatusMock.mockReset();
        bubaoTaskStatusMock.mockRejectedValue(new Error('no task'));
        bubaoChatRotateSessionMock.mockReset();
        bubaoChatRotateSessionMock.mockResolvedValue({ session_id: '', archived: false });
        bubaoChatListSessionsMock.mockReset();
        bubaoChatListSessionsMock.mockResolvedValue([]);
        bubaoChatLoadSessionMock.mockReset();
        bubaoChatLoadSessionMock.mockResolvedValue(null);
        bubaoChatDigestGetMock.mockReset();
        bubaoChatDigestGetMock.mockResolvedValue(null);
        bubaoChatDigestUpdateMock.mockReset();
        bubaoChatDigestUpdateMock.mockResolvedValue(null);
        bubaoChatDigestResumeMock.mockReset();
        bubaoChatDigestResumeMock.mockResolvedValue(null);
        // 任务清单：布宝数板面时现读这一份。
        listTasksMock.mockReset();
        listTasksMock.mockResolvedValue([]);
        // 板面问句的意图判读：默认模型不说话，宿主自己的判断作数。
        bubaoAnalyzeBoardIntentMock.mockReset();
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({ used: false, facet: 'total', topic: '', negated: false });
        // Default route: no opinion. The host plan stays local, which is what
        // every pre-routing case in this suite expects.
        bubaoAnalyzeIntentMock.mockReset();
        bubaoAnalyzeIntentMock.mockResolvedValue(undefined);
        bubaoInspectFilesMock.mockReset();
        bubaoInspectFilesMock.mockResolvedValue([]);
        bubaoCreateRoutedTaskMock.mockReset();
        bubaoCreateRoutedTaskMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made' });
        // 拆解：默认拆不出来（只有一件活的时候）。
        bubaoBreakdownMock.mockReset();
        // 跨任务调度：默认不是调度回合 —— 只有话里指着家里已有的那几件才会问。
        bubaoDispatchTriggerMock.mockReset();
        bubaoDispatchTriggerMock.mockResolvedValue({ arrange: false });
        bubaoScopeMatchMock.mockReset();
        bubaoScopeMatchMock.mockResolvedValue({ matched: false });
        bubaoDispatchPlanMock.mockReset();
        bubaoDispatchPlanMock.mockResolvedValue({ survey: [], findings: [], new_tasks: [], adjustments: [] });
        // 连接器清单：这台机器默认什么都没装 —— 工作台会直说没装。
        bubaoConnectorsMock.mockReset();
        bubaoConnectorsMock.mockResolvedValue([]);
        bubaoBreakdownMock.mockResolvedValue({ subtasks: [] });
        // 服务商清单：建任务能挑的模型就在这份清单里。
        getMaclawLLMProvidersMock.mockReset();
        getMaclawLLMProvidersMock.mockResolvedValue({ providers: [], current: '' });
        bubaoRunMBotTaskMock.mockReset();
        bubaoRunMBotTaskMock.mockResolvedValue({ bot_id: 'bot-1', bot_name: '小助', request_id: 'desktop-bot-bubao-test', location: 'mbot' });
        bubaoStopTaskMock.mockReset();
        bubaoStopTaskMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'cancelled', name: 'made', task_id: 'task-made' });
        bubaoSendCommandMock.mockReset();
    bubaoSteerTaskMock.mockReset();
    bubaoSteerTaskMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', task_id: 'task-made', run_id: 'run-1', accepted: true, running: true });
        bubaoSendCommandMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made' });
        bubaoImproveTaskMock.mockReset();
        bubaoImproveTaskMock.mockResolvedValue({ sent: true, satisfied: false, command: '把并发调到 16 再跑一遍', summary: '我把并发调大了' });
        // 运维循环：默认不接手（返回 null），老用例照旧走派活路径。
        bubaoOpsTurnMock.mockReset();
        bubaoOpsTurnMock.mockResolvedValue(null);
        bubaoOpsConfirmMock.mockReset();
        bubaoOpsConfirmMock.mockResolvedValue(null);
        bubaoPatrolConfirmMock.mockReset();
        bubaoPatrolConfirmMock.mockResolvedValue({ ok: true, status: 'confirmed', reply: '照你点头的办了。' });
        bubaoComposeReplyMock.mockReset();
    // 没有模型时后端回空：宿主那句留在屏幕上，不动。
    bubaoComposeReplyMock.mockResolvedValue({ reply: '', source: 'template' });
    speakBubaoMessageMock.mockReset();
        window.localStorage.removeItem(BUBAO_VOICE_STORAGE_KEY);
        window.localStorage.removeItem(BUBAO_BOARD_WIDTH_STORAGE_KEY);
        setBubaoPetWorkingMock.mockReset();
        setBubaoPetWorkingMock.mockResolvedValue(undefined);
        resolveBubaoModelMock.mockReset();
        resolveBubaoModelMock.mockImplementation(() => new Promise(() => {}));
        resolveBubaoPairingMock.mockReset();
        resolveBubaoPairingMock.mockResolvedValue({ saved: false, available: true, presets: [] });
        patchConfigFieldsMock.mockReset();
        patchConfigFieldsMock.mockResolvedValue({});
        saveConfigMock.mockReset();
        createScheduledTaskMock.mockReset();
        createScheduledTaskMock.mockResolvedValue('sched-1');
        pauseScheduledTaskMock.mockReset();
        pauseScheduledTaskMock.mockResolvedValue(undefined);
        cancelSessionMock.mockReset();
        cancelSessionMock.mockResolvedValue('');
        selectAIAssistantFilesMock.mockReset();
        selectAIAssistantFilesMock.mockResolvedValue([]);
        // A shell lookup must not answer from an earlier test's cache: the
        // shared attachment cache keeps one entry per extension across cases.
        fileTypeIconMock.mockReset();
        fileTypeIconMock.mockRejectedValue(new Error('no shell icon in tests'));
        defaultImageIconMock.mockReset();
        defaultImageIconMock.mockRejectedValue(new Error('no image type icon in tests'));
        resetAttachmentFileTypeIconCacheForTests();
        resetBubaoDefaultImageIconForTests();
        createDesktopBotMock.mockReset();
        createCloudAgentMock.mockReset();
        toolsCallMock.mockReset();
        localRelayMCPMock.mockReset();
        eventsEmitMock.mockReset();
        loadConfigMock.mockReset();
        loadConfigMock.mockResolvedValue({});
        listExpertsMock.mockReset();
        listExpertsMock.mockResolvedValue('[]');
        cloudWorkspaceEntitlementMock.mockReset();
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: false });
        listCloudAgentsMock.mockReset();
        listCloudAgentsMock.mockRejectedValue(new Error('no cloud list in this test'));
        getPanelMock.mockReset();
        getPanelMock.mockResolvedValue(panelState);
        eventsOnMock.mockReset();
        eventsOnMock.mockImplementation(() => vi.fn());
    });

    afterEach(() => {
        cleanup();
        resetStewardForTests();
        resetBubaoChatForTests();
        resetBubaoInputHistoryForTests();
        resetBubaoUnreadForTests();
        resetBubaoReturnTaskForTests();
        resetBubaoMbotReportsForTests();
        resetCloudTaskPlaceForTests();
        resetCloudAgentsEnabledForTests();
        resetCloudAssistantForTests();
        delete (window as unknown as { go?: unknown }).go;
    });

    it('places 布偶娘 between 新建任务 and the icon cluster and opens 布宝工作台', async () => {
        renderDesk();
        const create = screen.getByTestId('task-pane-new-task-wizard');
        const bubao = screen.getByTestId('task-pane-bubao');
        const toolbarEnd = document.querySelector('.mc-task-pane__toolbar-end');
        expect(create.compareDocumentPosition(bubao) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(toolbarEnd).toBeTruthy();
        expect(bubao.compareDocumentPosition(toolbarEnd as Node) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(bubao).toHaveAttribute('aria-label', '布宝工作台');
        expect(bubao.querySelector('img')).toBeTruthy();
        const toolbar = bubao.closest('.mc-task-pane__toolbar');
        expect(toolbar).toHaveAttribute('data-bubao', 'on');
        expect(toolbar).toHaveAttribute('data-tool-gap', '1');

        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.mc-task-pane__tool-group\s*\{[^}]*gap:\s*3px/);
        expect(css).toMatch(/\[data-bubao='on'\] \.mc-task-pane__tool-group\s*\{[^}]*gap:\s*1px/);
        expect(css).toMatch(/\.mc-task-pane__toolbar-divider\s*\{[^}]*margin:\s*0 3px/);
        expect(css).toMatch(/\[data-bubao='on'\] \.mc-task-pane__toolbar-divider\s*\{[^}]*margin:\s*0 1px/);

        const wizard = vi.fn();
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, wizard);
        fireEvent.click(bubao);
        expect(wizard).not.toHaveBeenCalled();
        const cover = await screen.findByTestId('bubao-cover');
        expect(within(cover).getByRole('heading', { level: 1, name: '布宝工作台' })).toBeTruthy();
        expect(cover.textContent).toContain('任务');
        expect(cover.textContent).not.toContain('事项');
        expect(cover).toHaveAttribute('data-underlying-tab', keptTask.project_path);
        window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, wizard);
    });

    it('shows the steward tagline after the title and hosts the agent bug-report control', async () => {
        renderDesk();
        const cover = await openWorkbench();
        const bar = cover.querySelector<HTMLElement>('.bubao-chat__bar');
        expect(bar).toBeTruthy();
        const heading = within(bar as HTMLElement).getByRole('heading', { level: 1, name: '布宝工作台' });
        const tagline = within(bar as HTMLElement).getByTestId('bubao-tagline');
        expect(tagline.textContent).toBe('您的 MaClaw 管家');
        // The tagline sits after the title in document order — same line block.
        expect(heading.compareDocumentPosition(tagline) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        // The shared agent control, unchanged: same testid and accessible name.
        const bug = within(bar as HTMLElement).getByTestId('task-bug-report-btn');
        expect(bug.tagName).toBe('BUTTON');
        expect(bug.getAttribute('aria-label')).toBe('故障报告');
        const wrapper = within(bar as HTMLElement).getByTestId('bubao-bug-report');
        expect(wrapper.contains(bug)).toBe(true);
        expect(isWindowDragArmTarget(bug)).toBe(false);
        // 四枚动作图标收进同一组：auto 外边距把整组推到条的右缘（贴着任务列
        // 分隔线）。对齐挂在组上，增删按钮、bug 控件缺席都不散。
        const actions = bar?.querySelector<HTMLElement>('.bubao-chat__actions');
        expect(actions).toBeTruthy();
        for (const testid of ['bubao-bug-report', 'bubao-voice-toggle', 'bubao-sessions', 'bubao-clear']) {
            expect(actions?.contains(within(bar as HTMLElement).getByTestId(testid))).toBe(true);
        }
    });

    it('splits the top strip into a chat segment and a board segment on one row', async () => {
        renderDesk();
        const cover = await openWorkbench();
        const workbench = cover.querySelector<HTMLElement>('.bubao-workbench');
        const bar = cover.querySelector<HTMLElement>('.bubao-chat__bar');
        const chat = cover.querySelector<HTMLElement>('.bubao-chat');
        const board = screen.getByTestId('bubao-board');
        // 顶部一条两段：聊天段标题条只占第一列，任务栏从顶部条一直贯到底缘
        //（自己的「任务/搜索/新建」行提升入条，与聊天段并排）。
        expect(bar?.parentElement).toBe(workbench);
        expect(bar?.closest('.bubao-chat')).toBeNull();
        expect(chat?.parentElement).toBe(workbench);
        expect(board.parentElement).toBe(workbench);
        expect(within(board).getByTestId('bubao-board-search')).toBeTruthy();
        expect(within(board).getByTestId('bubao-board-new')).toBeTruthy();
        // jsdom 不做布局：把「条占一列 / 板贯两行」钉在 CSS 上。
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-workbench\s*\{[^}]*display:\s*grid/);
        expect(css).toMatch(/\.bubao-chat__bar\s*\{[^}]*grid-column:\s*1\s*;/);
        expect(css).toMatch(/\.bubao-chat\s*\{[^}]*grid-column:\s*1/);
        expect(css).toMatch(/\.bubao-board\s*\{[^}]*grid-column:\s*2/);
        expect(css).toMatch(/\.bubao-board\s*\{[^}]*grid-row:\s*1\s*\/\s*3/);
        // 两段底边线连成一条：同高、同样的下边框。
        expect(css).toMatch(/\.bubao-board__bar\s*\{[^}]*min-height:\s*56px/);
        expect(css).toMatch(/\.bubao-board__bar\s*\{[^}]*border-bottom:\s*1px solid var\(--theme-border/);
        // 动作图标组贴着分隔线：auto 外边距把整组推到条的右缘（对齐挂在组上）。
        expect(css).toMatch(/\.bubao-chat__actions\s*\{[^}]*margin-left:\s*auto/);
    });

    it('resizes the task board by dragging the divider between chat and board', async () => {
        renderDesk();
        const cover = await openWorkbench();
        const workbench = cover.querySelector<HTMLElement>('.bubao-workbench');
        const divider = screen.getByTestId('bubao-board-resize');
        expect(divider.getAttribute('role')).toBe('separator');
        expect(divider.getAttribute('aria-orientation')).toBe('vertical');
        // jsdom 的 innerWidth=1024 → CSS 断点的默认宽度是 264。没拖过时工作台
        // 上不写内联变量：宽度仍然归 CSS 断点管。
        expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe('');
        expect(divider.getAttribute('aria-valuenow')).toBe('264');
        // 往左拖 100px：分隔线跟着手走，任务栏变宽 100px。
        fireEvent.pointerDown(divider, { clientX: 900, pointerId: 7 });
        fireEvent.pointerMove(window, { clientX: 800, pointerId: 7 });
        fireEvent.pointerUp(window, { pointerId: 7 });
        await waitFor(() => expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe('364px'));
        // 往右拖 50px：收窄 50px。起点取任务栏真实宽度（拖出来的 364），不跳。
        fireEvent.pointerDown(divider, { clientX: 800, pointerId: 8 });
        fireEvent.pointerMove(window, { clientX: 850, pointerId: 8 });
        fireEvent.pointerUp(window, { pointerId: 8 });
        await waitFor(() => expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe('314px'));
        expect(window.localStorage.getItem(BUBAO_BOARD_WIDTH_STORAGE_KEY)).toBe('314');
        // 键盘也能调：Home 落到下限，End 落到上限。
        fireEvent.keyDown(divider, { key: 'Home' });
        await waitFor(() => expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe(`${BUBAO_BOARD_MIN_WIDTH}px`));
        fireEvent.keyDown(divider, { key: 'End' });
        await waitFor(() => expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe(`${BUBAO_BOARD_MAX_WIDTH}px`));
        // 双击恢复默认：内联变量撤掉，存档一起清掉，CSS 断点重新接管。
        fireEvent.doubleClick(divider);
        await waitFor(() => expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe(''));
        await waitFor(() => expect(window.localStorage.getItem(BUBAO_BOARD_WIDTH_STORAGE_KEY)).toBeNull());
    });

    it('keeps the chat column readable when the board would be dragged past its limit', () => {
        // 工作台量不到宽度（jsdom / 旧内核）时只剩常量上下限。
        expect(bubaoBoardWidthLimit(0)).toBe(BUBAO_BOARD_MAX_WIDTH);
        // 726px 的工作台给聊天列留 360：任务栏最多 366，不是 560。
        expect(bubaoBoardWidthLimit(726)).toBe(366);
        // 工作台比两侧下限之和还窄时，下限优先。
        expect(bubaoBoardWidthLimit(400)).toBe(BUBAO_BOARD_MIN_WIDTH);
        expect(clampBubaoBoardWidth(120, 0)).toBe(BUBAO_BOARD_MIN_WIDTH);
        expect(clampBubaoBoardWidth(900, 0)).toBe(BUBAO_BOARD_MAX_WIDTH);
        expect(clampBubaoBoardWidth(900, 726)).toBe(366);
        expect(clampBubaoBoardWidth(333.6, 0)).toBe(334);
    });

    it('restores a saved board width and ignores a corrupt one', async () => {
        window.localStorage.setItem(BUBAO_BOARD_WIDTH_STORAGE_KEY, '420');
        renderDesk();
        let cover = await openWorkbench();
        let workbench = cover.querySelector<HTMLElement>('.bubao-workbench');
        // 存档在挂载时读一次：工作台一开就是用户上次拖出来的宽度。
        expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe('420px');
        cleanup();
        // 写坏的值不猜：退回 CSS 断点的默认宽度（jsdom innerWidth=1024 → 264）。
        window.localStorage.setItem(BUBAO_BOARD_WIDTH_STORAGE_KEY, 'not-a-width');
        renderDesk();
        cover = await openWorkbench();
        workbench = cover.querySelector<HTMLElement>('.bubao-workbench');
        expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe('');
        expect(screen.getByTestId('bubao-board-resize').getAttribute('aria-valuenow')).toBe('264');
    });

    it('ignores non-primary buttons on the divider', async () => {
        renderDesk();
        const cover = await openWorkbench();
        const workbench = cover.querySelector<HTMLElement>('.bubao-workbench');
        const divider = screen.getByTestId('bubao-board-resize');
        // 右键按下不该开始拖动（也就不会吞掉右键菜单、不会锁住光标）。
        fireEvent.pointerDown(divider, { clientX: 900, pointerId: 9, button: 2 });
        fireEvent.pointerMove(window, { clientX: 800, pointerId: 9 });
        fireEvent.pointerUp(window, { pointerId: 9 });
        expect(workbench?.style.getPropertyValue('--bubao-board-width')).toBe('');
        expect(document.body.style.cursor).toBe('');
    });

    it('opens the same capture flow as the agent when the bug-report button is clicked', async () => {
        renderDesk();
        await openWorkbench();
        captureBugReportMock.mockClear();
        fireEvent.click(screen.getByTestId('task-bug-report-btn'));
        await waitFor(() => expect(captureBugReportMock).toHaveBeenCalledTimes(1));
        // The capture lands in the shared report dialog (same component the
        // agent header mounts), so the flow is not a look-alike icon.
        expect(await screen.findByRole('dialog', { name: '故障报告' })).toBeTruthy();
    });

    it('accepts documents and images, keeps them on the created task, and does not run domain work', async () => {
        const { onOpenTask } = renderDesk();
        await openWorkbench();
        const file = screen.getByTestId('bubao-file');
        expect(file.tagName).toBe('BUTTON');
        expect(file.getAttribute('type')).not.toBe('file');
        expect(getComputedStyle(file).display).not.toBe('none');
        const picked = ['D:\\materials\\brief.pdf', 'D:\\materials\\shot.png'];
        selectAIAssistantFilesMock.mockResolvedValueOnce([]);
        fireEvent.click(file);
        await waitFor(() => expect(selectAIAssistantFilesMock).toHaveBeenCalledTimes(1));
        expect((screen.getByTestId('bubao-send') as HTMLButtonElement).disabled).toBe(true);
        selectAIAssistantFilesMock.mockResolvedValueOnce(picked);
        fireEvent.click(file);
        await waitFor(() => expect((screen.getByTestId('bubao-send') as HTMLButtonElement).disabled).toBe(false));
        expect(selectAIAssistantFilesMock).toHaveBeenCalledTimes(2);
        expect(screen.getAllByTestId('bubao-attachment').map((node) => node.textContent || '')).toEqual([
            expect.stringContaining('brief.pdf'),
            expect.stringContaining('shot.png'),
        ]);
        const actions = document.querySelector('.bubao-composer__actions');
        expect(actions).toBeTruthy();
        expect(file.parentElement).toBe(actions);
        expect(screen.getByTestId('bubao-voice').parentElement).toBe(actions);
        expect(screen.getByTestId('bubao-send').parentElement).toBe(actions);
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-composer__actions\s*\{[^}]*display:\s*flex/);
        sendDraft('安排整理这些材料');
        const row = await screen.findByTestId('bubao-task');
        await waitFor(() => expect(row).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        expect(row).toHaveAttribute('data-files', 'brief.pdf,shot.png');
        expect(row).toHaveAttribute('data-goal', '安排整理这些材料');
        expect(row).toHaveAttribute('data-host-authored', 'false');
        expect(row).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-reply')).toHaveAttribute('data-host-authored', 'false');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        const prompt = bubaoCreateTaskMock.mock.calls.map((call) => String(call[1] || '')).join('\n');
        expect(prompt).toContain('安排整理这些材料');
        for (const path of picked) {
            expect(prompt).toContain(path);
            const name = path.slice(path.lastIndexOf('\\') + 1);
            expect(prompt).toContain(name);
        }
        expect(prompt).not.toBe('安排整理这些材料');
        expect(bubaoCreateTaskMock).toHaveBeenCalledWith(
            '安排整理这些材料',
            expect.stringContaining(picked[0]),
            'chat',
            '',
            '',
        );
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        expect(toolsCallMock).not.toHaveBeenCalled();
        expect(localRelayMCPMock).not.toHaveBeenCalled();
        expect(createCloudAgentMock).not.toHaveBeenCalled();
        expect(createDesktopBotMock).not.toHaveBeenCalled();
        expect(saveConfigMock).not.toHaveBeenCalled();
        expect(onOpenTask).not.toHaveBeenCalled();
        expect(resolveBubaoModelMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-model', 'auto');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-fallback', 'false');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-official', 'true');
    });

    // M3 按任务选模型：挑的那对模型要真的进到建任务里去，板面要显示它
    // 实际跑在哪个上，挑没赶上时还不能静默。
    it('挑了模型就把模型带进建任务', async () => {
        getMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MaClaw官方', model: 'auto', models: ['auto'], is_hub_service: true, connection_test_passed: true },
                { name: 'DeepSeek', model: 'deepseek-chat', models: ['deepseek-chat', 'deepseek-reasoner'], connection_test_passed: true },
            ],
            current: 'MaClaw官方',
        });
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-model-toggle'));
        fireEvent.change(screen.getByTestId('bubao-model-provider'), { target: { value: 'DeepSeek' } });
        await waitFor(() => expect(screen.getByTestId('bubao-model-model')).toHaveValue('deepseek-chat'));
        fireEvent.change(screen.getByTestId('bubao-model-model'), { target: { value: 'deepseek-reasoner' } });
        expect(screen.getByTestId('bubao-model-value').textContent || '').toContain('DeepSeek');
        sendDraft('把材料整理成周报');
        await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalled());
        const opts = bubaoCreateRoutedTaskMock.mock.calls[0][0] as { provider?: string; model?: string };
        expect(opts.provider).toBe('DeepSeek');
        expect(opts.model).toBe('deepseek-reasoner');
        // 挑了就不能退回旧的那条调用。
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('板面显示这件活真的跑在哪个模型上', async () => {
        getMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'DeepSeek', model: 'deepseek-chat', models: ['deepseek-chat'], connection_test_passed: true },
            ],
            current: 'DeepSeek',
        });
        bubaoCreateRoutedTaskMock.mockResolvedValue({
            project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made',
            provider: 'DeepSeek', model: 'deepseek-reasoner',
            provider_requested: 'DeepSeek', model_requested: 'deepseek-reasoner',
            model_fell_back: false,
        });
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-model-toggle'));
        fireEvent.change(screen.getByTestId('bubao-model-provider'), { target: { value: 'DeepSeek' } });
        sendDraft('把材料整理成周报');
        const chip = await screen.findByTestId('bubao-task-model');
        expect(chip.textContent || '').toContain('deepseek-reasoner');
        expect(chip.getAttribute('data-fell-back')).toBeNull();
    });

    // 弹层的 Escape 归属：模型弹层开着时，Esc 只收弹层 —— 收盖监听让位，
    // 不许一按 Esc 把整个工作台一起收掉。
    it('Esc 只收模型弹层，不收盖子', async () => {
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-model-toggle'));
        expect(screen.getByTestId('bubao-model-pick')).toBeTruthy();
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-model-pick')).toBeNull();
        expect(screen.getByTestId('bubao-cover')).toBeTruthy();
    });

    it('点弹层外面收起模型弹层，面板自己不算外面', async () => {
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-model-toggle'));
        expect(screen.getByTestId('bubao-model-pick')).toBeTruthy();
        fireEvent.mouseDown(screen.getByTestId('bubao-model-provider'));
        expect(screen.getByTestId('bubao-model-pick')).toBeTruthy();
        fireEvent.mouseDown(screen.getByTestId('bubao-draft'));
        expect(screen.queryByTestId('bubao-model-pick')).toBeNull();
    });

    // P0-3 工作台授权选择框：四档与 agent 输入区同构；默认跟随全局保持旧调用
    // 形状，明确选了档位才随任务带 permission_mode，且改档只影响之后的活。
    it('授权选择框四档齐全，选了档位就随任务带 permission_mode', async () => {
        renderDesk();
        await openWorkbench();
        const trigger = await screen.findByTestId('bubao-permission-mode');
        expect(trigger).toHaveAttribute('data-permission-mode', 'global');
        expect(trigger.textContent || '').toContain('跟随全局');
        fireEvent.click(trigger);
        expect(screen.getByTestId('bubao-permission-menu')).toBeTruthy();
        for (const mode of ['global', 'request', 'workspace', 'full']) {
            expect(screen.getByTestId(`bubao-permission-option-${mode}`)).toBeTruthy();
        }
        fireEvent.click(screen.getByTestId('bubao-permission-option-workspace'));
        expect(screen.queryByTestId('bubao-permission-menu')).toBeNull();
        expect(screen.getByTestId('bubao-permission-mode')).toHaveAttribute('data-permission-mode', 'workspace');
        expect(screen.getByTestId('bubao-permission-mode').textContent || '').toContain('智能授权');
        sendDraft('把材料整理成周报');
        await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalled());
        const opts = bubaoCreateRoutedTaskMock.mock.calls[0][0] as { permission_mode?: string };
        expect(opts.permission_mode).toBe('workspace');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('选始终授权先过风险确认框，取消不生效，勾选确认后才生效', async () => {
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-permission-mode'));
        fireEvent.click(screen.getByTestId('bubao-permission-option-full'));
        const dialog = await screen.findByTestId('ai-full-control-confirm-dialog');
        // 文案要说明这是工作台会话级，而不是全局持久化。
        expect(dialog.textContent || '').toContain('只在布宝工作台生效');
        fireEvent.click(screen.getByTestId('ai-full-control-confirm-cancel'));
        await waitFor(() => expect(screen.queryByTestId('ai-full-control-confirm-dialog')).toBeNull());
        expect(screen.getByTestId('bubao-permission-mode')).toHaveAttribute('data-permission-mode', 'global');

        fireEvent.click(screen.getByTestId('bubao-permission-mode'));
        fireEvent.click(screen.getByTestId('bubao-permission-option-full'));
        const accept = await screen.findByTestId('ai-full-control-confirm-accept') as HTMLButtonElement;
        expect(accept.disabled).toBe(true);
        fireEvent.click(within(screen.getByTestId('ai-full-control-confirm-ack')).getByRole('checkbox'));
        expect(accept.disabled).toBe(false);
        fireEvent.click(accept);
        await waitFor(() => expect(screen.queryByTestId('ai-full-control-confirm-dialog')).toBeNull());
        expect(screen.getByTestId('bubao-permission-mode')).toHaveAttribute('data-permission-mode', 'full');
        sendDraft('把材料整理成周报');
        await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalled());
        const opts = bubaoCreateRoutedTaskMock.mock.calls[0][0] as { permission_mode?: string };
        expect(opts.permission_mode).toBe('full');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('Esc 只收授权菜单，不收盖子', async () => {
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-permission-mode'));
        expect(screen.getByTestId('bubao-permission-menu')).toBeTruthy();
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-permission-menu')).toBeNull();
        expect(screen.getByTestId('bubao-cover')).toBeTruthy();
    });

    it('挑的那个没赶上要说清楚', async () => {
        getMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'DeepSeek', model: 'deepseek-chat', models: ['deepseek-chat'], connection_test_passed: true },
            ],
            current: 'DeepSeek',
        });
        bubaoCreateRoutedTaskMock.mockResolvedValue({
            project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made',
            provider: 'MaClaw官方', model: 'auto',
            provider_requested: 'DeepSeek', model_requested: 'deepseek-reasoner',
            model_fell_back: true, model_fell_back_reason: '没有找到可用的服务商',
        });
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('bubao-model-toggle'));
        fireEvent.change(screen.getByTestId('bubao-model-provider'), { target: { value: 'DeepSeek' } });
        sendDraft('把材料整理成周报');
        const chip = await screen.findByTestId('bubao-task-model');
        // 回落要显眼：不能看起来像照办了。
        expect(chip.getAttribute('data-fell-back')).toBe('true');
        expect(screen.getByTestId('bubao-task-model-fallback').textContent || '').toContain('已回落');
        expect(chip.getAttribute('title') || '').toContain('DeepSeek');
    });


    // M2 拆解与多交付：一句交待拆成几件，先给操作者看，认可了才逐件建任务。
    it('一句交待拆成几件：先摆给操作者看，认可了才逐件建任务', async () => {
        bubaoBreakdownMock.mockResolvedValue({
            subtasks: [
                { name: '做 PPT', goal: '把材料扩写成 PPT', deliverable: 'PPT', parallel: true },
                { name: '做海报', goal: '把材料扩写成海报', deliverable: '海报', parallel: true },
                { name: '写演讲稿', goal: '把材料扩写成演讲稿', deliverable: '演讲稿', parallel: false },
            ],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('把附件扩写并出 PPT、海报、LED、视频、演讲稿');
        // 确认门先摆出来：一个任务都还没建。
        const pieces = await screen.findByTestId('bubao-breakdown-pieces');
        expect(pieces.textContent || '').toContain('做 PPT');
        expect(pieces.textContent || '').toContain('写演讲稿');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(bubaoCreateRoutedTaskMock).not.toHaveBeenCalled();
        // 认可了才建：一件一个任务，各自一行。
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(3));
        const rows = await screen.findAllByTestId('bubao-task');
        expect(rows.length).toBe(3);
        // 板面上是一张卡：交待是卡名，每件是卡里的一行。
        const cards = screen.getAllByTestId('bubao-card');
        expect(cards.length).toBe(1);
        expect(cards[0].textContent || '').toContain('做 PPT');
        const prompts = bubaoCreateTaskMock.mock.calls.map((call) => String(call[1] || '')).join('\n');
        const names = bubaoCreateTaskMock.mock.calls.map((call) => String(call[0] || ''));
        // 每一件各叫各的。
        expect(names).toEqual(['做 PPT', '做海报', '写演讲稿']);
        // 共享的那份事实跟着每一件走。
        expect(prompts).toContain('把附件扩写并出 PPT、海报、LED、视频、演讲稿');
        expect(prompts).toContain('把材料扩写成海报');
    });

    // 「把项目的各个任务都…」：说的是家里已经存在的那几件，不是另起一件新活。
    it('「把项目的各个任务都…」：范围是家里那几件，先摆给操作者看', async () => {
        listTasksMock.mockResolvedValue([
            { id: 's1', name: '优化 neon以及metal GPU上的推理性能', project_path: 'D:/work/QmStampRegV26/neon', active_workflow: { status: 'completed' } },
            { id: 's2', name: '提升龙芯平台推理性能', project_path: 'D:/work/QmStampRegV26/loongson', active_workflow: { status: 'completed' } },
            { id: 's3', name: '提升mips平台推理性能', project_path: 'D:/work/QmStampRegV26/mips', active_workflow: { status: 'completed' } },
            { id: 'w1', name: '北京天气', project_path: 'D:/work/weather', active_workflow: { status: 'completed' } },
        ]);
        bubaoScopeMatchMock.mockResolvedValue({
            matched: true,
            phrase: 'QmStampRegV26项目的各个任务',
            action: '优化下性能',
            rows: [
                { name: '优化 neon以及metal GPU上的推理性能', project_path: 'D:/work/QmStampRegV26/neon' },
                { name: '提升龙芯平台推理性能', project_path: 'D:/work/QmStampRegV26/loongson' },
                { name: '提升mips平台推理性能', project_path: 'D:/work/QmStampRegV26/mips' },
            ],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('帮我把QmStampRegV26项目的各个任务都优化下性能');
        // 范围是家里那三件：确认门先摆出来，一个任务都还没建。
        const pieces = await screen.findByTestId('bubao-breakdown-pieces');
        expect(pieces.textContent || '').toContain('提升龙芯平台推理性能');
        expect(pieces.textContent || '').toContain('提升mips平台推理性能');
        // 别的项目的那件不在范围里。
        expect(pieces.textContent || '').not.toContain('北京天气');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        // 认出了范围就不用再让模型改写那句：确认门摆出来的那句才是给用户看的。
        expect(bubaoComposeReplyMock).not.toHaveBeenCalled();
        // 认可了才建：一件一个任务，各自一行。
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(3));
        const names = bubaoCreateTaskMock.mock.calls.map((call) => String(call[0] || ''));
        expect(names.join('|')).toContain('提升龙芯平台推理性能');
        // 每一件的交待里点着它自己 —— 任务知道自己负责哪一件。
        const prompts = bubaoCreateTaskMock.mock.calls.map((call) => String(call[1] || '')).join('\n');
        expect(prompts).toContain('「提升龙芯平台推理性能」这一件');
    });

    it('不是「家里那几件」就不读家里：建任务那轮不白读任务清单', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('把材料整理成周报');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
        // 读一次任务清单不便宜 —— 不是「家里那几件」就别读。
        expect(listTasksMock).not.toHaveBeenCalled();
    });

    it('拆不出来就是一件活：老样子建一个任务', async () => {
        bubaoBreakdownMock.mockResolvedValue({ subtasks: [] });
        renderDesk();
        await openWorkbench();
        sendDraft('把这份材料整理成周报');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
        expect(screen.queryByTestId('bubao-breakdown-pieces')).toBeNull();
    });

    it('拆解被取消时不留垃圾任务行', async () => {
        bubaoBreakdownMock.mockResolvedValue({
            subtasks: [
                { name: '做 PPT', goal: '做 PPT' },
                { name: '做海报', goal: '做海报' },
            ],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('把附件扩写并出 PPT 和海报');
        await screen.findByTestId('bubao-breakdown-pieces');
        fireEvent.click(screen.getByTestId('bubao-cancel'));
        await waitFor(() => expect(screen.queryByTestId('bubao-confirm')).toBeNull());
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.queryAllByTestId('bubao-task').length).toBe(0);
    });
    it('paints the picked attachments with the type icon and keeps the name', async () => {
        renderDesk();
        await openWorkbench();
        // Documents answer from the association keyed by the picker path; the
        // per-path lookup must never see the image: an association can claim
        // an image type with a placeholder-looking glyph, so images answer
        // with the Windows classic image-type icon instead.
        fileTypeIconMock.mockImplementation(async (path: string) => {
            if (path === 'D:\\materials\\brief.pdf') return 'data:image/png;base64,SHELLPDF';
            throw new Error(`unexpected path ${path}`);
        });
        defaultImageIconMock.mockResolvedValue('data:image/png;base64,WINIMG');
        selectAIAssistantFilesMock.mockResolvedValueOnce(['D:\\materials\\brief.pdf', 'D:\\materials\\shot.png']);
        fireEvent.click(screen.getByTestId('bubao-file'));
        const chips = await screen.findAllByTestId('bubao-attachment');
        expect(chips.map((node) => node.textContent || '')).toEqual([
            expect.stringContaining('brief.pdf'),
            expect.stringContaining('shot.png'),
        ]);
        const icons = await screen.findAllByTestId('bubao-attachment-icon');
        expect(icons.map((node) => (node as HTMLImageElement).getAttribute('src'))).toEqual([
            'data:image/png;base64,SHELLPDF',
            'data:image/png;base64,WINIMG',
        ]);
        for (const icon of icons) {
            expect(icon.className).toContain('bubao-file-icon');
            expect(icon.getAttribute('alt')).toBe('');
        }
        // The image never reached the per-path shell lookup.
        expect(defaultImageIconMock).toHaveBeenCalledTimes(1);
        // Hovering the name tells the full path the chip stands for.
        expect((chips[0].querySelector('span') as HTMLElement).title).toBe('D:\\materials\\brief.pdf');
    });

    it('falls back to the extension letter badge when the shell has no association', async () => {
        renderDesk();
        await openWorkbench();
        // The default beforeEach mock rejects: no shell answer for anything.
        selectAIAssistantFilesMock.mockResolvedValueOnce(['D:\\materials\\brief.pdf']);
        fireEvent.click(screen.getByTestId('bubao-file'));
        await screen.findByTestId('bubao-attachment');
        const badge = await screen.findByTestId('bubao-attachment-badge');
        expect(badge.textContent).toBe('PDF');
        expect(screen.queryByTestId('bubao-attachment-icon')).toBeNull();
        // The chip still names the file while the icon is being resolved.
        expect(screen.getByTestId('bubao-attachment').textContent).toContain('brief.pdf');
    });

    it('downgrades to the letter badge when the shell icon cannot be decoded', async () => {
        renderDesk();
        await openWorkbench();
        fileTypeIconMock.mockResolvedValue('data:image/png;base64,BROKEN');
        selectAIAssistantFilesMock.mockResolvedValueOnce(['D:\\materials\\brief.pdf']);
        fireEvent.click(screen.getByTestId('bubao-file'));
        const icon = await screen.findByTestId('bubao-attachment-icon');
        fireEvent.error(icon);
        const badge = await screen.findByTestId('bubao-attachment-badge');
        expect(badge.textContent).toBe('PDF');
        expect(screen.queryByTestId('bubao-attachment-icon')).toBeNull();
    });

    it('answers an image with the letter badge when the host has no image type icon', async () => {
        renderDesk();
        await openWorkbench();
        // The default beforeEach mock rejects: macOS/Linux and a desktop
        // without the icon mechanism land here, never hitting the per-path
        // shell lookup for an image.
        selectAIAssistantFilesMock.mockResolvedValueOnce(['D:\\materials\\shot.png']);
        fireEvent.click(screen.getByTestId('bubao-file'));
        const badge = await screen.findByTestId('bubao-attachment-badge');
        expect(badge.textContent).toBe('PNG');
        expect(screen.queryByTestId('bubao-attachment-icon')).toBeNull();
        expect(fileTypeIconMock).not.toHaveBeenCalled();
    });

    it('sends recognized speech straight through, like the agent input area', async () => {
        renderDesk();
        await openWorkbench();
        // 与 agent 输入区同一套接线：不接宠物、不接全局启动事件；连续模式
        // 的命令过滤走默认开启（背景闲聊不进布宝）。
        expect(voiceOptions.at(-1)).toEqual({ petIntegration: false, externalStartEvent: false });
        const spoken = voiceHandlers.at(-1);
        expect(spoken).toBeTypeOf('function');
        await act(async () => {
            spoken?.('安排周报');
        });
        // 话直接走发送路径开了任务，草稿框不落字（voice never edits the draft）。
        expect(screen.getByTestId('bubao-draft')).toHaveValue('');
        const row = await taskByGoal('安排周报');
        expect(row.getAttribute('data-status')).toBe('进行中');
        expect(bubaoCreateTaskMock).toHaveBeenCalled();
    });

    it('keeps the typed draft while a voice turn sends its own words', async () => {
        renderDesk();
        await openWorkbench();
        typeDraft('帮我把这份文件整理成一页纪要');
        const spoken = voiceHandlers.at(-1);
        await act(async () => {
            spoken?.('安排周报');
        });
        const row = await taskByGoal('安排周报');
        expect(row.getAttribute('data-status')).toBe('进行中');
        // 语音轮只带那句话：打字打到一半的草稿属于下一次发送，一个字都不动
        // （DesktopBotWorkspace.send(preset) 的契约）。
        expect(screen.getByTestId('bubao-draft')).toHaveValue('帮我把这份文件整理成一页纪要');
    });

    it('keeps attached files while a voice turn sends its own words', async () => {
        selectAIAssistantFilesMock.mockResolvedValueOnce(['D:\\materials\\brief.pdf']);
        renderDesk();
        await openWorkbench();
        fireEvent.click(screen.getByTestId('bubao-file'));
        await waitFor(() => expect(screen.getAllByTestId('bubao-attachment')).toHaveLength(1));
        const spoken = voiceHandlers.at(-1);
        await act(async () => {
            spoken?.('安排周报');
        });
        await waitFor(() => expect(screen.getAllByTestId('bubao-user').some((node) => (node.textContent || '').includes('安排周报'))).toBe(true));
        expect(screen.getAllByTestId('bubao-attachment')).toHaveLength(1);
    });

    it('ignores punctuation-only speech', async () => {
        renderDesk();
        await openWorkbench();
        const spoken = voiceHandlers.at(-1);
        await act(async () => {
            spoken?.('。。。');
        });
        expect(screen.queryByTestId('bubao-user')).toBeNull();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('records the configured microphone device for the voice input', async () => {
        loadConfigMock.mockResolvedValue({ audio_input_device_id: 'dev-42' });
        renderDesk();
        await openWorkbench();
        await waitFor(() => expect(voiceDevices.at(-1)).toBe('dev-42'));
    });

    it('shows the voice button as unavailable while ASR is not ready', async () => {
        voiceMockState.asrReady = false;
        renderDesk();
        await openWorkbench();
        const mic = screen.getByTestId('bubao-voice');
        expect(mic.getAttribute('disabled')).not.toBeNull();
        expect(mic.getAttribute('title')).toContain('语音输入不可用');
    });

    it('shows the voice error below the composer when recording fails', async () => {
        voiceMockState.error = 'Microphone access denied';
        renderDesk();
        const cover = await openWorkbench();
        const errorNode = cover.querySelector('.bubao-composer__voice-error');
        expect(errorNode?.textContent).toBe('Microphone access denied');
    });

    it('parks recognized speech in the draft while a confirmation card is open', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        sendDraft('删除这项任务');
        // 确认卡开着：识别的话发不出去，落回草稿框等下一次发送，不丢。
        const spoken = voiceHandlers.at(-1);
        await act(async () => {
            spoken?.('顺便把周报归档');
        });
        expect(screen.getByTestId('bubao-draft')).toHaveValue('顺便把周报归档');
        await act(async () => {
            spoken?.('再检查一遍结果');
        });
        expect(screen.getByTestId('bubao-draft')).toHaveValue('顺便把周报归档，再检查一遍结果');
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-confirm')).toBeTruthy();
    });

    it('keeps an IME Enter in the draft and sends on the following Enter', async () => {
        renderDesk();
        await openWorkbench();
        const draft = screen.getByTestId('bubao-draft');
        typeDraft('安排周报');
        fireEvent.keyDown(draft, { key: 'Enter', isComposing: true });
        fireEvent.keyDown(draft, { key: 'Enter', keyCode: 229 });
        fireEvent.compositionStart(draft);
        fireEvent.keyDown(draft, { key: 'Enter' });
        fireEvent.compositionEnd(draft);
        fireEvent.keyDown(draft, { key: 'Enter' });
        expect(screen.queryByTestId('bubao-task')).toBeNull();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(draft).toHaveValue('安排周报');
        expect(screen.queryByTestId('bubao-reply')).toBeNull();

        fireEvent.keyDown(draft, { key: 'Enter' });
        const row = await taskByGoal('安排周报');
        expect(row.getAttribute('data-status')).toBe('进行中');
        expect(screen.queryByText('事项')).toBeNull();
    });

    it('paints the management reply while create and the model binding are still pending', async () => {
        let resolveCreate: (value: Record<string, string>) => void = () => {};
        bubaoCreateTaskMock.mockImplementation(() => new Promise((resolve) => {
            resolveCreate = resolve;
        }));
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        expect(screen.getByTestId('bubao-reply').textContent).toContain('任务');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-model', 'auto');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
        fireEvent.click(screen.getByTestId('bubao-send'));
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
        resolveCreate({ project_path: 'D:/work/tasks/made', status: 'running', name: '安排周报', task_id: 'task-made' });
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
    });

    it('asks before delete, secret, deploy, and spending, then only arranges work', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));

        sendDraft('删除这项任务');
        const dialog = screen.getByRole('dialog');
        expect(dialog).toHaveAttribute('aria-modal', 'true');
        expect(document.activeElement).toBe(screen.getByTestId('bubao-cancel'));
        expect(screen.getByTestId('bubao-cover').contains(dialog)).toBe(true);
        const card = dialog.querySelector('.bubao-confirm__card');
        expect(card?.querySelector('.bubao-confirm__actions')?.contains(screen.getByTestId('bubao-confirm'))).toBe(true);
        expect(card?.querySelector('.bubao-confirm__actions')?.contains(screen.getByTestId('bubao-cancel'))).toBe(true);
        expect(card?.textContent).toContain('任务');
        expect(card?.textContent).not.toContain('事项');
        const confirmCss = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(confirmCss).toMatch(/\.bubao-confirm__card\s*\{[^}]*flex-direction:\s*column/);
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', '');
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoStopTaskMock).toHaveBeenCalledWith('D:/work/tasks/made'));
        const cancelled = screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-project-path') === 'D:/work/tasks/made');
        expect(cancelled).toHaveAttribute('data-status', '已取消');
        expect(cancelled).toHaveAttribute('data-goal', '安排周报');
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '删除这项任务')).toBe(false);
        expect(screen.getAllByTestId('bubao-task').length).toBe(1);

        const secret = 'sk-live-secret-123';
        sendDraft(`帮我把 API key 改成 ${secret}`);
        expect(screen.getByRole('dialog')).toBeTruthy();
        expect(replyText()).not.toContain(secret);
        expect(screen.getAllByTestId('bubao-user').some((node) => (node.textContent || '').includes(secret))).toBe(true);
        expect(saveConfigMock).not.toHaveBeenCalled();
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        const secretRow = await taskByGoal('更新密钥');
        expect(secretRow).toHaveAttribute('data-status', '进行中');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('更新密钥', '更新密钥', 'chat', '', ''));
        expect(replyText()).not.toContain(secret);
        expect(bubaoCreateTaskMock.mock.calls.map((call) => String(call[1] || '')).join('\n')).not.toContain(secret);
        expect(saveConfigMock).not.toHaveBeenCalled();

        sendDraft('部署到生产环境');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalledWith('部署到生产环境', '部署到生产环境', 'coding_dev', '', '');
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('部署到生产环境', '部署到生产环境', 'coding_dev', '', ''));

        sendDraft('花钱买一杯咖啡');
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('花钱买一杯咖啡', '花钱买一杯咖啡', 'chat', '', ''));
        expect(toolsCallMock).not.toHaveBeenCalled();
        expect(localRelayMCPMock).not.toHaveBeenCalled();
    });

    it('schedules, pauses, commands, and manages agents without doing the work itself', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));

        sendDraft('每天整理周报');
        expect(createScheduledTaskMock).not.toHaveBeenCalled();
        expect(replyText()).toContain('具体时间');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '每天整理周报')).toBe(false);
        await settleTurn();

        sendDraft('每天 8:30 整理周报');
        const scheduleRow = await taskByGoal('每天 8:30 整理周报');
        expect(scheduleRow).toHaveAttribute('data-status', '待处理');
        expect(scheduleRow).toHaveAttribute('data-hour', '8');
        expect(scheduleRow).toHaveAttribute('data-minute', '30');
        await waitFor(() => expect(createScheduledTaskMock).toHaveBeenCalledWith(
            '每天 8:30 整理周报',
            '每天 8:30 整理周报',
            8,
            30,
            -1,
            -1,
            0,
            '',
            '',
            'process',
        ));
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);

        sendDraft('暂停这项工作');
        await waitFor(() => expect(cancelSessionMock).toHaveBeenCalledWith('desktop-user:D:/work/tasks/made'));
        const running = screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报');
        expect(running).toHaveAttribute('data-status', '已暂停');
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '暂停这项工作')).toBe(false);
        expect(scheduleRow).toHaveAttribute('data-status', '待处理');
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();

        sendDraft('请用命令行编译');
        await taskByGoal('请用命令行编译');
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        expect(bubaoCreateTaskMock).toHaveBeenCalledWith('请用命令行编译', '请用命令行编译', 'chat', '', '');

        sendDraft('发命令 继续检查');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '发命令 继续检查'));
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '发命令 继续检查')).toBe(false);

        sendDraft('帮我看一下 mbot');
        await taskByGoal('帮我看一下 mbot');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('帮我看一下 mbot', '帮我看一下 mbot', 'chat', '', ''));
        expect(createDesktopBotMock).not.toHaveBeenCalled();

        sendDraft('看看云端 Agent 的状态');
        await taskByGoal('看看云端 Agent 的状态');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('看看云端 Agent 的状态', '看看云端 Agent 的状态', 'chat', '', ''));
        expect(createCloudAgentMock).not.toHaveBeenCalled();

        sendDraft('本机助手现在在做什么');
        await taskByGoal('本机助手现在在做什么');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('本机助手现在在做什么', '本机助手现在在做什么', 'chat', '', ''));

        sendDraft('把字体设置大一点');
        await taskByGoal('把字体设置大一点');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('把字体设置大一点', '把字体设置大一点', 'chat', '', ''));
        expect(saveConfigMock).not.toHaveBeenCalled();
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(toolsCallMock).not.toHaveBeenCalled();
        expect(localRelayMCPMock).not.toHaveBeenCalled();
    });

    it('配置意图交给布宝运维循环直接处理，不派活也不调工具', async () => {
        bubaoOpsTurnMock.mockResolvedValueOnce({
            handled: true,
            status: 'done',
            reply: '设置改好了，启动弹窗以后不再出现。',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('把设置里的启动弹窗关掉');
        await waitFor(() => expect(bubaoOpsTurnMock).toHaveBeenCalled());
        const req = bubaoOpsTurnMock.mock.calls[0][0] as { text?: string; lang?: string };
        expect(req.text).toBe('把设置里的启动弹窗关掉');
        expect(typeof req.lang).toBe('string');
        await waitFor(() => expect(replyText()).toContain('设置改好了'));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(saveConfigMock).not.toHaveBeenCalled();
        expect(toolsCallMock).not.toHaveBeenCalled();
    });

    it('运维循环停在确认门时，点头后调用确认绑定而不是派活', async () => {
        bubaoOpsTurnMock.mockResolvedValueOnce({
            handled: true,
            status: 'needs_confirm',
            reply: '这一步要你点头：改配置。',
            pending_token: 'ops-token-1',
        });
        bubaoOpsConfirmMock.mockResolvedValueOnce({
            handled: true,
            status: 'done',
            reply: '照你点头的办了：配置改好了。',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('把设置里的机器人令牌换成新的');
        await screen.findByTestId('bubao-confirm');
        expect(document.getElementById('bubao-confirm-question')?.textContent || '').toContain('要你点头');
        expect(bubaoOpsConfirmMock).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoOpsConfirmMock).toHaveBeenCalledWith('ops-token-1'));
        await waitFor(() => expect(replyText()).toContain('照你点头的办了'));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('未命中前端正则的任务管理请求也交给布宝后台运维循环，不创建多余的 Agent 任务', async () => {
        bubaoOpsTurnMock.mockResolvedValueOnce({
            handled: true,
            status: 'done',
            reply: '找到 2 件没有聊天记录的空任务：新建任务1、新建任务2。',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('找到没有聊天记录的任务');
        await waitFor(() => expect(bubaoOpsTurnMock).toHaveBeenCalledWith(expect.objectContaining({
            text: '找到没有聊天记录的任务',
        })));
        await waitFor(() => expect(replyText()).toContain('找到 2 件没有聊天记录的空任务'));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(bubaoCreateRoutedTaskMock).not.toHaveBeenCalled();
        expect(screen.queryByTestId('bubao-task')).toBeNull();
    });

    it('pauses a scheduled task through the existing scheduler', async () => {
        createScheduledTaskMock.mockResolvedValue('sched-8');
        renderDesk();
        await openWorkbench();
        sendDraft('暂停这项工作');
        expect(replyText()).toContain('没有进行中或待处理');
        expect(replyText()).not.toContain('事项');
        expect(screen.queryByTestId('bubao-task')).toBeNull();
        expect(pauseScheduledTaskMock).not.toHaveBeenCalled();
        expect(cancelSessionMock).not.toHaveBeenCalled();
        await settleTurn();

        sendDraft('每天 8:30 整理周报');
        const row = await taskByGoal('每天 8:30 整理周报');
        expect(row).toHaveAttribute('data-status', '待处理');
        sendDraft('暂停这项工作');
        await waitFor(() => expect(pauseScheduledTaskMock).toHaveBeenCalledWith('sched-8'));
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已暂停');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(cancelSessionMock).not.toHaveBeenCalled();
    });

    it('puts an interval ask on the minute grid instead of making a task', async () => {
        // 2026-12-07 的事故：每10分钟列下进行中的任务状态 → 立刻起了一个
        // 一次性普通任务。间隔式定时必须落在调度器上：间隔占第 7 参，
        // 时钟只作锚点，间隔任务把锚点交给调度器的午夜网格。
        renderDesk();
        await openWorkbench();
        sendDraft('每10分钟列下进行中的任务状态');
        const row = await taskByGoal('每10分钟列下进行中的任务状态');
        expect(row).toHaveAttribute('data-status', '待处理');
        expect(row.getAttribute('data-hour')).toBeNull();
        await waitFor(() => expect(createScheduledTaskMock).toHaveBeenCalledWith(
            '每10分钟列下进行中的任务状态',
            '每10分钟列下进行中的任务状态',
            0,
            0,
            -1,
            -1,
            10,
            '',
            '',
            'process',
        ));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(replyText()).toContain('每10分钟');
        expect(replyText()).toContain('排好了');
    });

    // 「游戏开发得怎么样了」—— 问的是已经在跑的那件事。布宝得去查它的
    // 真实状态再回答，而不是拿一句模板把问句顶回去。
    it('板面「补充需求」把话插进在跑的那一轮，不新开一轮', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        await settleTurn();

        // 在跑的行有「补充需求」按钮：点了它，输入框里的那句话递给这件活。
        const supplement = await screen.findByTestId('bubao-task-supplement');
        typeDraft('顺便把海报也做了');
        fireEvent.click(supplement);

        await waitFor(() => expect(bubaoSteerTaskMock).toHaveBeenCalledWith(
            'D:/work/tasks/made',
            '顺便把海报也做了',
        ));
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        // 插进去的话要点名那件活 —— 宿主句不许是模板，也不许说「已收到」。
        expect(replyText()).toContain('安排周报');
        expect(replyText()).toContain('递过去了');
    });

    it('插不进去时说清楚是哪一种失败，不装成已接受', async () => {
        bubaoSteerTaskMock.mockResolvedValue({
            project_path: 'D:/work/tasks/made',
            task_id: 'task-made',
            run_id: 'run-1',
            accepted: false,
            running: false,
            reason: '这一轮已经收不到新的调整了',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        await settleTurn();

        const supplement = await screen.findByTestId('bubao-task-supplement');
        typeDraft('顺便把海报也做了');
        fireEvent.click(supplement);

        await waitFor(() => expect(bubaoSteerTaskMock).toHaveBeenCalled());
        await waitFor(() => expect(replyText()).toContain('没能递进去'));
    });

    it('命令仍是命令：插需求不劫持「发命令」的说法', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        await settleTurn();

        sendDraft('发命令 继续检查');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith(
            'D:/work/tasks/made',
            '发命令 继续检查',
        ));
        expect(bubaoSteerTaskMock).not.toHaveBeenCalled();
    });

    it('状态问句查一次任务的真实状态，按查回来的结果回答', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('开发一个游戏');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        bubaoTaskStatusMock.mockResolvedValue({
            status: 'running',
            text: '正在改编译错误',
            round: 2,
            location: 'cloud',
        });
        sendDraft('游戏开发得怎么样了？');
        await waitFor(() => expect(bubaoTaskStatusMock).toHaveBeenCalledWith(expect.objectContaining({ project_path: 'D:/work/tasks/made' })));
        await waitFor(() => expect(replyText()).toContain('正在改编译错误'));
        expect(replyText()).toContain('还在跑');
        // 状态问句不另开一个任务。
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
    });

    it('查回来的状态比板面新：板面跟着翻', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('开发一个游戏');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        bubaoTaskStatusMock.mockResolvedValue({ status: 'completed', text: '编译通过，游戏能跑了', round: 1 });
        sendDraft('游戏开发得怎么样了？');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已完成'));
        expect(replyText()).toContain('跑完了');
    });

    it('超出并发上限的新任务显示排队中，并如实说明位置和重启不保留', async () => {
        bubaoCreateTaskMock.mockResolvedValue({
            project_path: 'bubao-queue-3',
            status: 'queued',
            name: '安排周报',
            queue_position: 2,
            queue_limit: 4,
            queue_notice: '重启后未开始的排队任务不保留',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        expect(row).toHaveAttribute('data-status', '排队中');
        expect(row).toHaveAttribute('data-project-path', 'bubao-queue-3');
        await waitFor(() => expect(replyText()).toContain('已经排上队了'));
        expect(replyText()).toContain('排第 2 位');
        expect(replyText()).toContain('同时最多跑 4 件');
        expect(replyText()).toContain('重启后未开始的排队任务不保留');
    });

    it('排队中的任务轮到执行时，板面那一行切到真实路径并变成进行中', async () => {
        bubaoCreateTaskMock.mockResolvedValue({
            project_path: 'bubao-queue-7',
            status: 'queued',
            name: '安排周报',
            queue_position: 1,
            queue_limit: 1,
        });
        const captured: Record<string, (...args: unknown[]) => void> = {};
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            const [name, cb] = args;
            if (typeof name === 'string' && typeof cb === 'function') {
                captured[name] = cb as (...args: unknown[]) => void;
            }
            return vi.fn();
        });
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        expect(row).toHaveAttribute('data-status', '排队中');
        expect(captured[EVENT_BUBAO_QUEUE_UPDATE]).toBeTruthy();
        act(() => {
            captured[EVENT_BUBAO_QUEUE_UPDATE]?.({
                queue_id: 'bubao-queue-7',
                project_path: 'D:/work/tasks/made',
                name: '安排周报',
                status: 'running',
                provider: 'MaClaw官方',
                model: 'test-model',
            });
        });
        await waitFor(() => {
            const updated = screen.getAllByTestId('bubao-task').find((item) => item.getAttribute('data-goal') === '安排周报');
            expect(updated).toHaveAttribute('data-status', '进行中');
            expect(updated).toHaveAttribute('data-project-path', 'D:/work/tasks/made');
        });
    });

    it('查不到任务状态时，宿主那句留在屏幕上', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('开发一个游戏');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        sendDraft('游戏开发得怎么样了？');
        await waitFor(() => expect(bubaoTaskStatusMock).toHaveBeenCalled());
        await waitFor(() => expect(replyText()).toContain('还在做'));
    });

    it('「这个事呢？」：上下文指代得到就查那件事', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('开发一个游戏');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        bubaoTaskStatusMock.mockResolvedValue({ status: 'running', text: '正在改编译错误', round: 2 });
        // 指代问句：指的是刚交待出去的那件事。
        sendDraft('这个事呢?');
        await waitFor(() => expect(bubaoTaskStatusMock).toHaveBeenCalledWith(expect.objectContaining({ project_path: 'D:/work/tasks/made' })));
        await waitFor(() => expect(replyText()).toContain('正在改编译错误'));
        // 不另开一个任务。
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
    });

    it('指代到的那一行没有目录：答板面知道的，不留一句「我看看它」', async () => {
        const { showCatalog } = renderDesk();
        await openWorkbench();
        await act(async () => {
            // 这一行还没建出来：没有目录，查不了真实状态。
            showCatalog([{ name: '安排周报', project_path: '' }]);
        });
        sendDraft('这个事呢?');
        await waitFor(() => expect(replyText()).toContain('安排周报'));
        // 板面只说得出「在不在」：就把知道的答了，别留一句「我看看它」挂着。
        expect(replyText()).not.toContain('我看看它到哪一步了');
        expect(bubaoTaskStatusMock).not.toHaveBeenCalled();
    });

    it('指代不到时追问用户，不自己猜一件', async () => {
        const { showCatalog } = renderDesk();
        await openWorkbench();
        // 板面上两件事，上下文又没点到哪一件 —— 说不准是哪一件。
        await act(async () => {
            showCatalog([
                { name: '安排周报', project_path: 'D:/work/tasks/made' },
                { name: '查北京天气', project_path: 'D:/work/tasks/weather' },
            ]);
        });
        sendDraft('这个事呢?');
        await waitFor(() => expect(replyText()).toContain('哪一件'));
        // 没有指代就不去查任何一件：猜一件就是把用户的问题答歪。
        expect(bubaoTaskStatusMock).not.toHaveBeenCalled();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('shows 已完成 when the catalog task finishes', async () => {
        const { showCatalog } = renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        showCatalog([{ name: '安排周报', project_path: 'D:/work/tasks/made', active_workflow: { status: 'completed' } }]);
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已完成'));
    });

    it('does not call a live run finished just because an earlier turn left output', async () => {
        const { showCatalog, updateDesk } = renderDesk({ livePaths: ['D:/work/tasks/made'] });
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        expect(row).toHaveAttribute('data-status', '进行中');
        const recency = row.getAttribute('data-recency');
        showCatalog([{ name: '安排周报', project_path: 'D:/work/tasks/made', has_output: true, status: '' }]);
        await settleTurn();
        const live = screen.getByTestId('bubao-task');
        expect(live).toHaveAttribute('data-status', '进行中');
        expect(live.getAttribute('data-recency')).toBe(recency);
        expect(replyText()).not.toContain('事项');
        updateDesk({ livePaths: [] });
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已完成'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        updateDesk({ livePaths: ['D:/work/tasks/made'] });
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
    });

    it('does not finish a steward task that is still waiting for review', async () => {
        const { showCatalog } = renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        const recency = row.getAttribute('data-recency');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            status: '',
            active_workflow: { phase: 'review', pending_review: true },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            status: '',
            active_workflow: { phase: 'confirm' },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            active_workflow: { status: 'completed', phase: 'review', pending_review: true },
        }]);
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已完成'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        expect(replyText()).not.toContain('事项');
    });

    it('does not finish a steward task whose phase says the run failed', async () => {
        const { showCatalog } = renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        const recency = row.getAttribute('data-recency');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            status: '',
            active_workflow: { phase: '失败' },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            status: '',
            active_workflow: { phase: 'blocked' },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            active_workflow: { status: 'completed', phase: '失败' },
        }]);
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已完成'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        expect(replyText()).not.toContain('事项');
    });

    it('does not continue a steward task whose status word says the run failed', async () => {
        const { showCatalog, updateDesk } = renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        const recency = row.getAttribute('data-recency');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            active_workflow: { status: 'failed', phase: 'execute', pending_review: true },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        bubaoSendCommandMock.mockClear();
        sendDraft('继续推进');
        await act(async () => {
            await Promise.resolve();
        });
        expect(replyText()).toContain('没有未完成');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
        updateDesk({ livePaths: ['D:/work/tasks/made'] });
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        sendDraft('继续推进');
        expect(replyText()).toContain('「安排周报」现在是进行中');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '继续推进'));
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
    });

    it('does not keep a cancelled run going because its phase still says execute', async () => {
        const { showCatalog, updateDesk } = renderDesk({ livePaths: ['D:/work/tasks/made'] });
        await openWorkbench();
        sendDraft('安排周报');
        const row = await taskByGoal('安排周报');
        const recency = row.getAttribute('data-recency');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            active_workflow: { status: 'cancelled', phase: 'execute', pending_review: true },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        updateDesk({ livePaths: [] });
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已取消'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        bubaoSendCommandMock.mockClear();
        bubaoCreateTaskMock.mockClear();
        sendDraft('继续推进');
        await act(async () => {
            await Promise.resolve();
        });
        expect(replyText()).toContain('没有未完成');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        updateDesk({ livePaths: ['D:/work/tasks/made'] });
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已取消');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
    });

    it('opens the task agent from a board row and leaves the underlying task in place', async () => {
        const { onOpenTask, updateDesk } = renderDesk({
            catalog: [{ name: '只有名字', project_path: 'D:/catalog/named' }],
        });
        await openWorkbench();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-underlying-tab', keptTask.project_path);
        updateDesk({
            sidebarTasks: [{ ...keptTask, last_activity: '2026-01-02T03:04:05Z' }],
            underlyingTabId: 'D:/work/tasks/other',
        });
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-underlying-tab', keptTask.project_path);
        expect(screen.getAllByText('Kept task').length).toBeGreaterThan(0);
        expect(onOpenTask).not.toHaveBeenCalled();

        bubaoCreateTaskMock.mockResolvedValueOnce({});
        sendDraft('只有名字');
        const named = await taskByGoal('只有名字');
        expect(named).toHaveAttribute('data-host-authored', 'false');
        fireEvent.click(named);
        expect(eventsEmitMock).toHaveBeenCalledWith(EVENT_PROJECT_TASK_ACTIVATE, { projectPath: 'D:/catalog/named', local: true });
        // 这一跳是从布宝这边过去的：任务顶上要留一条「归家」的路。
        expect(getBubaoReturnTask()).toBe('d:/catalog/named');
        expect(onOpenTask).toHaveBeenCalledWith('D:/catalog/named');
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
    });

    it('drops the 归家 trail once the workbench is back on screen', async () => {
        renderDesk();
        await screen.findByTestId('task-pane-bubao');
        noteBubaoReturnTask('D:/work/tasks/kept');
        expect(getBubaoReturnTask()).toBe('d:/work/tasks/kept');
        await openWorkbench();
        expect(getBubaoReturnTask()).toBe('');
    });

    it('does not emit an activation when the row has no path and no catalog match', async () => {
        const { onOpenTask } = renderDesk({ catalog: [] });
        await openWorkbench();
        bubaoCreateTaskMock.mockResolvedValueOnce({});
        sendDraft('没有落点的安排');
        fireEvent.click(await taskByGoal('没有落点的安排'));
        expect(eventsEmitMock).not.toHaveBeenCalled();
        expect(onOpenTask).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toBeTruthy();
    });

    // 云端行的跳转：行上的 project_path 是宿主的 cloud-agent 键，点击把
    // 实例开进主面板的云端会话（与任务列表 openCloudRow 同一条路），工作台
    // 的盖子收起来。remote / MBot 行照旧原地不动。
    describe('板面云端行跳到云端 agent 会话', () => {
        /** 造一条云端行：走完 analyze → 确认 → routed create 的生产路径，
            返回值把行钉到 cloud-agent 键上 —— 不走捷径另造行形状。 */
        async function seedCloudRow(): Promise<HTMLElement> {
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'cloud', mode: 'chat', cloud_agent_id: 'cag_1', cloud_agent_name: '云A', confidence: 0.9,
            });
            bubaoCreateRoutedTaskMock.mockResolvedValueOnce({
                project_path: 'cloud-agent\\cag_1\\task_9', status: 'running', name: '云上整理', task_id: 'task_9',
            });
            renderDesk();
            await openWorkbench();
            sendDraft('在云端整理周报');
            fireEvent.click(await screen.findByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalledTimes(1));
            const row = await taskByGoal('在云端整理周报');
            await waitFor(() => expect(row).toHaveAttribute('data-project-path', 'cloud-agent\\cag_1\\task_9'));
            return row;
        }

        function bindCloudBindings(op: (grant: string, name: string) => Promise<string>) {
            const grant = vi.fn(async () => 'grant-9');
            (window as unknown as { go?: unknown }).go = { main: { App: { OpenCloudAgentGrant: grant, RemoteControlOp: op } } };
            return grant;
        }

        it('opens the instance session in the main panel and closes the cover', async () => {
            const row = await seedCloudRow();
            listCloudAgentsMock.mockResolvedValueOnce({
                instances: [{ id: 'cag_1', name: '云A', kind: 'session', status: 'running', updated_at: '2026-12-07T00:00:00Z' }],
                enabled: true,
            });
            const grant = bindCloudBindings(vi.fn(async (_grant: string, name: string) => (
                name === 'cloud_list_tasks' ? '{"tasks":[{"id":"task_9"}]}' : '{}'
            )));
            fireEvent.click(row);
            await waitFor(() => expect(grant).toHaveBeenCalledWith('cag_1'));
            expect(screen.queryByTestId('bubao-cover')).toBeNull();
            // 云端会话顶栏同样挂归家小条：这一跳记下的是实例来路，
            // 本地来路保持空 —— 两条来路互斥。
            expect(getBubaoReturnCloudTask()).toBe('cag_1');
            expect(getBubaoReturnTask()).toBe('');
        });

        it('still jumps on the row id when the hub list is unreachable', async () => {
            const row = await seedCloudRow();
            const grant = bindCloudBindings(vi.fn(async () => '{}'));
            fireEvent.click(row);
            await waitFor(() => expect(grant).toHaveBeenCalledWith('cag_1'));
            expect(screen.queryByTestId('bubao-cover')).toBeNull();
        });
    });

    it('does not write task recency or project history when the workbench opens and closes', async () => {
        renderDesk();
        await screen.findByTestId('task-pane-bubao');
        const keys: string[] = [];
        const original = Storage.prototype.setItem;
        Storage.prototype.setItem = function (key: string, value: string) {
            keys.push(String(key));
            return original.call(this, key, value);
        };
        try {
            await openWorkbench();
            // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
            fireEvent.keyDown(document, { key: 'Escape' });
            expect(screen.queryByTestId('bubao-cover')).toBeNull();
            expect(keys).not.toContain('ai_assistant_project_tab_histories');
            expect(keys).not.toContain(LEGACY_TASK_LIST_ORDER_STORAGE_KEY);
            expect(keys.some((key) => key.includes('last_activity'))).toBe(false);
        } finally {
            Storage.prototype.setItem = original;
        }
        expect(setBubaoPetWorkingMock).not.toHaveBeenCalled();
    });

    it('announces the cover state so the panel title bar can yield to it', async () => {
        const desk = renderDesk();
        expect(getBubaoCoverOpen()).toBe(false);
        await openWorkbench();
        expect(getBubaoCoverOpen()).toBe(true);
        // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(getBubaoCoverOpen()).toBe(false);
        // defaultOpen 的宿主一挂载就发布「开着」（useLayoutEffect，首帧前
        // 落地）；卸载要收回，否则切走 AI 标签页后标题条还以为自己盖着布宝。
        cleanup();
        renderDesk({ defaultOpen: true });
        expect(getBubaoCoverOpen()).toBe(true);
        cleanup();
        expect(getBubaoCoverOpen()).toBe(false);
    });

    it('follows a startup default that resolves after mount, but a user close wins', () => {
        // 启动界面选择 = 新任务（默认）挂载：盖子不开，新任务创建页在前。
        const desk = renderDesk({ defaultOpen: false });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
        // 配置落地把选择翻成布宝工作台：用户没碰过盖子，跟着默认开。
        // 挂载到落地之间落下的布宝汇报留了个未读角标 —— 盖子这就在眼前，
        // 迟到的默认一并把它清掉（与挂载即开那条 effect 同一口径）。
        act(() => { bumpBubaoUnread(); });
        desk.updateDesk({ defaultOpen: true });
        expect(screen.getByTestId('bubao-cover')).not.toBeNull();
        expect(getBubaoCoverOpen()).toBe(true);
        expect(getBubaoUnreadCount()).toBe(0);
        // 启动默认那一顶不跟页签身份退场（coverOrigin = 'startup'）。
        desk.updateDesk({ activeTabKey: 'other|tab' });
        expect(screen.queryByTestId('bubao-cover')).not.toBeNull();
        // 用户关掉：迟到的启动默认不许再把它顶回去。
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
        expect(getBubaoCoverOpen()).toBe(false);
        desk.updateDesk({ defaultOpen: false });
        desk.updateDesk({ defaultOpen: true });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
        expect(getBubaoCoverOpen()).toBe(false);
    });

    it('lets the title bars drag the window but keeps every control out of it', async () => {
        renderDesk();
        const cover = await openWorkbench();
        const bar = cover.querySelector<HTMLElement>('.bubao-chat__bar');
        expect(bar).toBeTruthy();
        expect(bar!.hasAttribute('data-window-drag')).toBe(true);
        expect(bar!.style.getPropertyValue('--wails-draggable')).toBe('drag');
        expect(bar!.style.getPropertyValue('user-select')).toBe('none');
        // The heading and avatar arm the native move; the bar's own controls
        // are plain controls inside the region, so clicking them never drags.
        expect(isWindowDragArmTarget(within(bar as HTMLElement).getByRole('heading', { level: 1 }))).toBe(true);
        // Every bar control overrides the inherited CSS drag var for the
        // macOS/Linux path, where computed style inherits from the region.
        for (const testid of ['bubao-bug-report', 'bubao-voice-toggle', 'bubao-clear']) {
            const control = within(bar as HTMLElement).getByTestId(testid) as HTMLElement;
            expect(isWindowDragArmTarget(control)).toBe(false);
            expect(control.style.getPropertyValue('--wails-draggable')).toBe('no-drag');
        }
        // 窗口控制对搬到了任务段的头部行（窗口右上角），那一整行也是
        // 窗口拖动区 —— 工具钮和窗口控制同样不参与拖动。
        const boardBar = cover.querySelector<HTMLElement>('.bubao-board__bar');
        expect(boardBar).toBeTruthy();
        expect(boardBar!.hasAttribute('data-window-drag')).toBe(true);
        expect(boardBar!.style.getPropertyValue('--wails-draggable')).toBe('drag');
        for (const testid of ['bubao-board-search', 'bubao-board-new', 'bubao-maximize-toggle', 'bubao-hide-window']) {
            const control = within(boardBar as HTMLElement).getByTestId(testid) as HTMLElement;
            expect(isWindowDragArmTarget(control)).toBe(false);
            expect(control.style.getPropertyValue('--wails-draggable')).toBe('no-drag');
        }
    });

    it('hides the window from the × control without closing the cover', async () => {
        // ×与其它 agent 界面同款：实为隐藏窗口（WindowHide）。盖子不跟着
        // 关 —— 窗口再显示时工作台还在原地，布宝的进行中状态也不清。
        renderDesk();
        await openWorkbench();
        fireEvent.click(screen.getByTestId('bubao-hide-window'));
        expect(bubaoHideWindowMock).toHaveBeenCalledTimes(1);
        expect(screen.queryByTestId('bubao-cover')).not.toBeNull();
        expect(setBubaoPetWorkingMock).not.toHaveBeenCalled();
    });

    it('toggles maximize from the □ control and reads the maximized state', async () => {
        const desk = renderDesk();
        const cover = await openWorkbench();
        const maximize = screen.getByTestId('bubao-maximize-toggle');
        expect(maximize).toHaveAttribute('aria-pressed', 'false');
        expect(maximize).toHaveAttribute('title', '最大化窗口');
        expect(cover.getAttribute('data-maximized')).toBeNull();
        fireEvent.click(maximize);
        expect(bubaoMaximizeToggleMock).toHaveBeenCalledTimes(1);
        // 盖子开着的时候由 App 把最大化翻成真状态（aiPanelMaximized）；
        // 状态回来后按钮变还原（pressed + 还原窗口）。
        desk.updateDesk({ maximized: true });
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-maximized', 'true');
        expect(screen.getByTestId('bubao-maximize-toggle')).toHaveAttribute('aria-pressed', 'true');
        expect(screen.getByTestId('bubao-maximize-toggle')).toHaveAttribute('title', '还原窗口');
        desk.updateDesk({ maximized: false });
        expect(screen.getByTestId('bubao-cover').getAttribute('data-maximized')).toBeNull();
        expect(screen.getByTestId('bubao-maximize-toggle')).toHaveAttribute('aria-pressed', 'false');
    });

    it('lifts the maximized cover above the full-bleed AI panel', () => {
        // 面板最大化是 fixed + z-index 12000（aiAssistantPanelTheme
        // maximizedInlineStyle），会盖住内容区里的工作台；而面板标题条在
        // 盖子开着时整条让位（display:none）。盖子不升成整窗一层、不压过
        // 面板，最大化后工作台连同它自己的最大化/还原/隐藏按钮就一起消失。
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        const rule = css.match(/\.bubao-cover\[data-maximized='true'\]\s*\{([^}]*)\}/);
        expect(rule).not.toBeNull();
        expect(rule![1]).toMatch(/position:\s*fixed/);
        // 相对比较而不是写死 12001：面板最大化层的 z-index 变了，这条测试
        // 要逼着盖子的层级一起改，否则面板又会盖回去。
        const coverZ = Number(rule![1].match(/z-index:\s*(\d+)/)?.[1]);
        expect(Number.isFinite(coverZ)).toBe(true);
        expect(coverZ).toBeGreaterThan(Number(maximizedInlineStyle.zIndex));
    });

    it('double-click on the bar toggles maximize, bar controls do not leak it', async () => {
        renderDesk();
        const cover = await openWorkbench();
        const bar = cover.querySelector<HTMLElement>('.bubao-chat__bar');
        fireEvent.dblClick(bar as HTMLElement);
        expect(bubaoMaximizeToggleMock).toHaveBeenCalledTimes(1);
        // 顶栏自己的按钮（语音）双击不能把最大化也翻一遍。
        fireEvent.dblClick(screen.getByTestId('bubao-voice-toggle'));
        expect(bubaoMaximizeToggleMock).toHaveBeenCalledTimes(1);
        // 任务段的头部行也是窗口拖动区：空白处双击同样切换最大化。
        const boardBar = cover.querySelector<HTMLElement>('.bubao-board__bar');
        fireEvent.dblClick(boardBar as HTMLElement);
        expect(bubaoMaximizeToggleMock).toHaveBeenCalledTimes(2);
        // 任务段的工具钮双击也不能翻最大化。
        fireEvent.dblClick(screen.getByTestId('bubao-board-search'));
        expect(bubaoMaximizeToggleMock).toHaveBeenCalledTimes(2);
    });

    it('omits the window-control pair when the host does not provide it', async () => {
        // 预览/测试没传窗口回调时按钮不渲染：渲染条件与其它 agent 界面一致。
        renderDesk({ onHideWindow: undefined, onToggleMaximize: undefined });
        await openWorkbench();
        expect(screen.queryByTestId('bubao-hide-window')).toBeNull();
        expect(screen.queryByTestId('bubao-maximize-toggle')).toBeNull();
    });

    it('retires the cover when another tab activates underneath it', async () => {
        const desk = renderDesk({ activeTabKey: 'expert-a|' });
        await openWorkbench();
        // Re-reporting the same identity is not a tab activation.
        desk.updateDesk({ activeTabKey: 'expert-a|' });
        expect(screen.queryByTestId('bubao-cover')).not.toBeNull();
        // A sidebar row click switches the visible tab under the cover; the
        // cover must retire or that task opens invisibly underneath.
        desk.updateDesk({ activeTabKey: '|D:/work/tasks/other' });
        await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
    });

    it('retires the cover when the new-task wizard opens over it', async () => {
        renderDesk();
        await openWorkbench();
        // The wizard is a screen inside the panel; under this cover it would
        // be invisible, so the cover steps aside instead.
        act(() => { window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD)); });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
    });

    it('retires the cover when a sidebar cloud row opens underneath', async () => {
        // 云端会话开在共享的远端面上，不激活助手页签 —— activeTabKey 不变，
        // 上面那条页签让位规则收不到。任务列表的云端行手势得自己让盖子
        // 退场，否则会话开在盖子底下，用户看到的是「点了没反应」。
        const grant = vi.fn(async () => 'grant-1');
        const op = vi.fn(async (_grant: string, name: string) => (
            name === 'cloud_list_tasks' ? '{"tasks":[]}' : '{}'
        ));
        // 任务栏的云端页签读的是 window.go 上的列表绑定（它自己轮询），
        // 与模块 mock 的 ListCloudAgents 不是一条路。
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: [{ id: 'cag_1', name: '云端演示', kind: 'session', status: 'idle', updated_at: '2026-11-23T12:00:00Z' }],
                        enabled: true,
                    }),
                    OpenCloudAgentGrant: grant,
                    RemoteControlOp: op,
                },
            },
        };
        renderDesk();
        await openWorkbench();
        fireEvent.click(await screen.findByTestId('task-machine-tab-cloud'));
        const folder = await screen.findByTestId('task-folder-cloud');
        fireEvent.click(within(folder).getByText('云端演示'));
        await waitFor(() => expect(grant).toHaveBeenCalledWith('cag_1'));
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
    });

    it('keeps the startup default cover when the panel restores the last task tab', async () => {
        // 启动默认盖子在布宝工作台上：不等侧边栏按钮，挂载即打开。
        const desk = renderDesk({ defaultOpen: true });
        expect(screen.getByTestId('bubao-cover')).not.toBeNull();
        // 启动时面板自己把上次那个任务页签恢复成当前页签，页签身份随之一
        // 变 —— 那是启动的被动恢复，不是用户点了任务。盖子不能因此退场：
        // 退场了用户看到的就是某个任务的 agent 界面，而不是工作台。
        desk.updateDesk({ activeTabKey: '|D:/work/tasks/other' });
        await waitFor(() => expect(screen.getByTestId('bubao-cover')).not.toBeNull());
        // 用户真的点了任务：任务列表那一行走显式退场（dismissBubaoCover）。
        act(() => { dismissBubaoCover(); });
        await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
    });

    it('retires the startup cover when the operator clicks a task row', async () => {
        // 启动默认盖子压着面板：任务列表在盖子外面，点得到。点一行要能
        // 切到那个任务的 agent 界面 —— 盖子必须让位。
        renderDesk({ defaultOpen: true });
        expect(screen.getByTestId('bubao-cover')).not.toBeNull();
        const row = screen.getAllByTestId('sidebar-task-row')
            .find(el => (el.textContent || '').includes('Kept task'));
        expect(row).toBeTruthy();
        // data-testid 挂在外层，行本体（带 onClick 的那一层）是 .sidebar-task-row。
        const clickable = (row as HTMLElement).querySelector('.sidebar-task-row') as HTMLElement;
        fireEvent.click(clickable);
        await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
    });

    it('stays closed once the default cover is dismissed', () => {
        const desk = renderDesk({ defaultOpen: true });
        // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
        // 之后的普通重渲染（任务列表刷新等）不得把盖子重新盖上：
        // 「默认」只管这一次启动。
        desk.updateDesk({});
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
    });

    it('starts voice readback on, persists an off choice, and reopens with it', async () => {
        renderDesk();
        await openWorkbench();
        const toggle = screen.getByTestId('bubao-voice-toggle');
        expect(toggle).toHaveAttribute('aria-pressed', 'true');
        fireEvent.click(toggle);
        expect(toggle).toHaveAttribute('aria-pressed', 'false');
        expect(window.localStorage.getItem(BUBAO_VOICE_STORAGE_KEY)).toBe('off');
        // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
        await openWorkbench();
        expect(screen.getByTestId('bubao-voice-toggle')).toHaveAttribute('aria-pressed', 'false');
        // Turning it back on clears the stored off so the default still rules.
        fireEvent.click(screen.getByTestId('bubao-voice-toggle'));
        expect(screen.getByTestId('bubao-voice-toggle')).toHaveAttribute('aria-pressed', 'true');
        expect(window.localStorage.getItem(BUBAO_VOICE_STORAGE_KEY)).toBeNull();
    });

    it('speaks the assistant reply once and leaves the user row silent', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('帮我查一下北京天气');
        await settleTurn();
        expect(speakBubaoMessageMock).toHaveBeenCalledTimes(1);
        expect(String(speakBubaoMessageMock.mock.calls[0][0] || '').length).toBeGreaterThan(0);
    });

    it('stays silent while voice readback is off', async () => {
        window.localStorage.setItem(BUBAO_VOICE_STORAGE_KEY, 'off');
        renderDesk();
        await openWorkbench();
        expect(screen.getByTestId('bubao-voice-toggle')).toHaveAttribute('aria-pressed', 'false');
        sendDraft('帮我查一下北京天气');
        await settleTurn();
        expect(speakBubaoMessageMock).not.toHaveBeenCalled();
    });

    it('刚打开程序：上一场的对话不装回，本轮新到的才播', async () => {
        // 存档比挂载后到（LoadBubaoChatState 是异步的）：启动清屏只取去重
        // 键和序号，上一次的对话不装回界面 —— 工作台开场只等本轮的画像卡，
        // 上一场的话既不上屏也不进播报。
        let release: (state: BubaoChatPersistedState) => void = () => {};
        setBubaoChatPersistBridgeForTests({
            load: () => new Promise<BubaoChatPersistedState>((resolve) => { release = resolve; }),
            save: async () => {},
        });
        // 存取通道不用手动还原：beforeEach 的 resetBubaoChatForTests 连它
        // 一起复位（resetBubaoChatForTests 里）。
        renderDesk({ defaultOpen: true });
        release({
            messages: [
                { role: 'user', text: '上次的问题', id: 1 },
                { role: 'assistant', text: '上次的回答，不要再念一遍', id: 2 },
            ],
            archived: [],
            spokenKeys: [],
            cleared: false,
            lastSeq: 2,
        });
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        // 上一场的对话不上屏：用户行与布宝回复一个都没有。
        expect(screen.queryByTestId('bubao-user')).toBeNull();
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
        // 本轮新到的照常播。
        sendDraft('帮我查一下北京天气');
        await settleTurn();
        expect(speakBubaoMessageMock).toHaveBeenCalledTimes(1);
    });

    it('shows 布偶娘 while working and restores the saved pet without persisting it', async () => {
        let resolveCreate: (value: Record<string, string>) => void = () => {};
        bubaoCreateTaskMock.mockImplementation(() => new Promise((resolve) => {
            resolveCreate = resolve;
        }));
        renderDesk({ savedPet: { skin: 'penguin', enabled: false } });
        await openWorkbench();
        const cover = screen.getByTestId('bubao-cover');
        expect(cover).toHaveAttribute('data-pet-skin', 'penguin');
        expect(cover).toHaveAttribute('data-pet-enabled', 'false');
        expect(cover).toHaveAttribute('data-pet-persist', 'false');
        sendDraft('安排周报');
        expect(cover).toHaveAttribute('data-pet-skin', 'ragdoll');
        expect(cover).toHaveAttribute('data-pet-enabled', 'true');
        expect(setBubaoPetWorkingMock).toHaveBeenCalledWith(true);
        // Routing adds an async step before create; wait for it before
        // releasing the pending create.
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
        resolveCreate({ project_path: 'D:/work/tasks/made', status: 'running', name: '安排周报', task_id: 'task-made' });
        await waitFor(() => expect(cover).toHaveAttribute('data-pet-skin', 'penguin'));
        expect(cover).toHaveAttribute('data-pet-enabled', 'false');
        expect(setBubaoPetWorkingMock).toHaveBeenLastCalledWith(false);
        expect(setBubaoPetWorkingMock).toHaveBeenCalledTimes(2);
        // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(setBubaoPetWorkingMock).toHaveBeenCalledTimes(2);
    });

    it('releases the pet when a confirmation is cancelled or the cover closes', async () => {
        renderDesk({ savedPet: { skin: 'penguin', enabled: false } });
        await openWorkbench();
        sendDraft('删除这项任务');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-pet-skin', 'ragdoll');
        fireEvent.click(screen.getByTestId('bubao-cancel'));
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-pet-skin', 'penguin');
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(setBubaoPetWorkingMock).toHaveBeenLastCalledWith(false);

        sendDraft('部署到生产环境');
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-pet-skin', 'penguin');

        sendDraft('花钱买一杯咖啡');
        fireEvent.click(screen.getByRole('dialog'));
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();

        sendDraft('部署到生产环境');
        // 盖子的让位路径换成向导事件：×已经是隐藏窗口了，而确认框占着
        // Escape（按一下只会取消确认）。requestClose 的收尾逻辑不变。
        act(() => { window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD)); });
        expect(setBubaoPetWorkingMock).toHaveBeenLastCalledWith(false);
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
    });

    it('uses official auto until another provider is ready, then falls back without a new profile write', async () => {
        const { rerender, onOpenTask } = renderDesk({
            profile: { provider_id: 'prov-other', model: 'gpt', inherit_assistant: false },
            providers: [hubProvider, otherProvider],
            availability: 'ready',
        });
        await openWorkbench();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-model', 'gpt');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-fallback', 'false');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-official', 'false');
        rerender(
            <DialogProvider>
                <BubaoWorkbenchHost
                    lang="zh"
                    underlyingTabId={keptTask.project_path}
                    profile={{ provider_id: 'prov-other', model: 'gpt', inherit_assistant: false }}
                    providers={[hubProvider, otherProvider]}
                    availability="rate_limited"
                    onOpenTask={onOpenTask}
                />
            </DialogProvider>,
        );
        await act(async () => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_BUBAO_WORKBENCH));
        });
        const cover = await screen.findByTestId('bubao-cover');
        expect(cover).toHaveAttribute('data-bubao-model', 'auto');
        expect(cover).toHaveAttribute('data-bubao-fallback', 'true');
        expect(cover).toHaveAttribute('data-bubao-official', 'true');
        expect(saveConfigMock).not.toHaveBeenCalled();
    });

    it('keeps a hub band other than auto on that band when the service is limited', () => {
        render(
            <BubaoWorkbench
                lang="zh"
                profile={{ provider_id: 'prov-hub', model: 'high' }}
                providers={[hubProvider, otherProvider]}
                availability="unavailable"
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-model', 'high');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-official', 'true');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-bubao-fallback', 'false');
    });

    it('sizes the cover with the chat font setting and takes the conversation face', () => {
        render(
            <BubaoWorkbench
                lang="zh"
                chatFontSize={18}
                chatFontFamily="maple-mono"
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );
        const cover = screen.getByTestId('bubao-cover');
        // The cover root carries the setting: every em font-size in the bubao
        // block scales from it, the same way the agent transcript container
        // takes chatFontSize inline.
        expect(cover.style.fontSize).toBe('18px');
        expect(cover.style.getPropertyValue('--bubao-chat-font')).toContain('Maple Mono');
    });

    it('keeps the agent default 14px and system face when the setting is absent', () => {
        render(
            <BubaoWorkbench
                lang="zh"
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );
        const cover = screen.getByTestId('bubao-cover');
        expect(cover.style.fontSize).toBe('14px');
        // system = the assistant stack, not an empty declaration.
        expect(cover.style.getPropertyValue('--bubao-chat-font')).toContain('Segoe UI');
    });

    it('edits the 布宝助手 assignment without following the chat agent', async () => {
        const seen: Array<BubaoProfileRef | null> = [];
        function Harness() {
            const [profile, setProfile] = useState<BubaoProfileRef | null>(null);
            return (
                <BubaoModelAssignment
                    lang="zh"
                    providers={[hubProvider, otherProvider]}
                    profile={profile}
                    onChange={(next) => {
                        seen.push(next);
                        setProfile(next);
                    }}
                />
            );
        }
        render(<Harness />);
        expect(screen.getByTestId('bubao-model-readout').textContent).toContain('MaClaw 官方 · auto');
        // The hub provider row and the "official auto" option are the same
        // service: the dropdown lists MaClaw once, not as "MaClaw 官方" +
        // "MaClaw官方".
        const providerOptions = Array.from((screen.getByLabelText('布宝助手服务商') as HTMLSelectElement).options);
        expect(providerOptions.filter((option) => option.textContent?.includes('MaClaw'))).toHaveLength(1);
        expect(providerOptions.map((option) => option.value)).toEqual(['', 'prov-other']);
        fireEvent.change(screen.getByLabelText('布宝助手服务商'), { target: { value: 'prov-other' } });
        expect(seen.at(-1)).toEqual({ provider_id: 'prov-other', model: 'gpt', inherit_assistant: false });
        fireEvent.change(screen.getByLabelText('布宝助手服务商'), { target: { value: '' } });
        expect(seen.at(-1)).toBeNull();
        // A named official band still saves against the hub row.
        fireEvent.change(screen.getByLabelText('布宝助手模型'), { target: { value: 'high' } });
        expect(seen.at(-1)).toEqual({ provider_id: 'prov-hub', model: 'high', inherit_assistant: false });

        render(<LLMProfileAssignments lang="zh" section="profiles" />);
        expect(await screen.findByTestId('bubao-model-assignment')).toBeTruthy();
        cleanup();
        render(<LLMProfileAssignments lang="zh" section="roles" />);
        await screen.findByText('Caption 模型');
        expect(screen.queryByTestId('bubao-model-assignment')).toBeNull();
    });

    it('shows a saved official band on the single official row', () => {
        render(
            <BubaoModelAssignment
                lang="zh"
                providers={[hubProvider, otherProvider]}
                profile={{ provider_id: 'prov-hub', model: 'high', inherit_assistant: false }}
                onChange={vi.fn()}
            />,
        );
        expect((screen.getByLabelText('布宝助手服务商') as HTMLSelectElement).value).toBe('');
        expect((screen.getByLabelText('布宝助手模型') as HTMLSelectElement).value).toBe('high');
        expect(screen.getByTestId('bubao-model-readout').textContent).toContain('MaClaw 官方 · high');
    });

    it('saves a whole model pairing preset atomically and shows the resolved combo', async () => {
        const suggestions = [
            { preset: 'quick', assistant: { provider: 'MaClaw官方', model: 'auto' }, task: { provider: 'MaClaw官方', model: 'low' }, available: true, assistant_resolved: { provider_name: 'MaClaw官方', model: 'auto' }, task_resolved: { provider: 'MaClaw官方', model: 'low', fell_back: false } },
            { preset: 'balanced', assistant: { provider: 'MaClaw官方', model: 'auto' }, task: { provider: 'DeepSeek', model: 'deepseek-reasoner' }, available: true, assistant_resolved: { provider_name: 'MaClaw官方', model: 'auto' }, task_resolved: { provider: 'DeepSeek', model: 'deepseek-reasoner', fell_back: false } },
            { preset: 'max', assistant: { provider: 'MaClaw官方', model: 'auto' }, task: { provider: 'MaClaw官方', model: 'high' }, available: true, assistant_resolved: { provider_name: 'MaClaw官方', model: 'auto' }, task_resolved: { provider: 'MaClaw官方', model: 'high', fell_back: false } },
        ];
        resolveBubaoPairingMock.mockResolvedValueOnce({ saved: false, available: true, presets: suggestions });
        resolveBubaoPairingMock.mockResolvedValue({
            saved: true,
            available: true,
            pairing: { preset: 'balanced', assistant: { provider: 'MaClaw官方', model: 'auto' }, task: { provider: 'DeepSeek', model: 'deepseek-reasoner' } },
            assistant: { provider_name: 'MaClaw官方', model: 'auto', official: true, fell_back: false },
            task: { provider: 'DeepSeek', model: 'deepseek-reasoner', fell_back: false, available: true },
            presets: suggestions,
        });
        render(
            <BubaoModelPairingCard
                lang="zh"
                providers={[hubProvider, { ...otherProvider, connection_test_passed: true } as BubaoProviderRef]}
            />,
        );
        const balanced = await screen.findByTestId('bubao-pairing-preset-balanced');
        expect(screen.getByTestId('bubao-pairing-task-balanced').textContent).toContain('DeepSeek · deepseek-reasoner');
        expect(screen.getByTestId('bubao-pairing-assistant-balanced').textContent).toContain('MaClaw官方 · auto');
        expect(screen.getByTestId('bubao-model-pairing-desc').textContent).toContain('消耗主要花在任务模型上');

        fireEvent.click(balanced);
        await waitFor(() => expect(patchConfigFieldsMock).toHaveBeenCalledWith({
            bubao_model_pairing: {
                preset: 'balanced',
                assistant: { provider: 'MaClaw官方', model: 'auto' },
                task: { provider: 'DeepSeek', model: 'deepseek-reasoner' },
            },
        }));
        // 一次保存把助手与任务两半一起写下去。
        expect(patchConfigFieldsMock).toHaveBeenCalledTimes(1);
        await waitFor(() => expect(screen.getByTestId('bubao-pairing-active-balanced').textContent).toContain('生效中'));
    });

    it('marks the active model pairing unavailable when its provider is gone', async () => {
        resolveBubaoPairingMock.mockResolvedValue({
            saved: true,
            available: false,
            pairing: { preset: 'custom', assistant: { provider: 'MaClaw官方', model: 'auto' }, task: { provider: 'Gone', model: 'm' } },
            assistant: { provider_name: 'MaClaw官方', model: 'auto', official: true, fell_back: false },
            task: { provider: 'MaClaw官方', model: 'auto', fell_back: true, model_fell_back_reason: '没有找到可用的服务商', available: false },
            presets: [],
        });
        render(<BubaoModelPairingCard lang="zh" providers={[hubProvider]} />);
        const badge = await screen.findByTestId('bubao-pairing-active-custom');
        expect(badge.textContent).toContain('已失效');
        expect(screen.getByTestId('bubao-model-pairing-invalid').textContent).toContain('已回落');
        expect(screen.getByTestId('bubao-pairing-task-custom').textContent).toContain('MaClaw官方 · auto');
    });

    it('saves a custom pairing with both halves from the configured providers', async () => {
        resolveBubaoPairingMock.mockResolvedValue({
            saved: false,
            available: true,
            presets: [
                { preset: 'quick', assistant: { provider: 'MaClaw官方', model: 'auto' }, task: { provider: 'MaClaw官方', model: 'auto' }, available: true },
            ],
        });
        render(
            <BubaoModelPairingCard
                lang="zh"
                providers={[hubProvider, { ...otherProvider, connection_test_passed: true } as BubaoProviderRef]}
            />,
        );
        fireEvent.click(await screen.findByTestId('bubao-pairing-preset-custom'));
        const taskProvider = await screen.findByTestId('bubao-pairing-custom-task-provider');
        fireEvent.change(taskProvider, { target: { value: 'Other' } });
        fireEvent.change(screen.getByTestId('bubao-pairing-custom-task-model'), { target: { value: 'gpt' } });
        fireEvent.click(screen.getByTestId('bubao-pairing-custom-save'));
        await waitFor(() => expect(patchConfigFieldsMock).toHaveBeenCalledWith({
            bubao_model_pairing: {
                preset: 'custom',
                assistant: { provider: '', model: 'auto' },
                task: { provider: 'Other', model: 'gpt' },
            },
        }));
    });

    it('shows the saved model pairing task default on the composer chip', async () => {
        loadConfigMock.mockResolvedValue({
            bubao_model_pairing: {
                preset: 'balanced',
                assistant: { provider: 'MaClaw官方', model: 'auto' },
                task: { provider: 'DeepSeek', model: 'deepseek-reasoner' },
            },
        });
        renderDesk();
        await openWorkbench();
        await waitFor(() => {
            expect(screen.getByTestId('bubao-model-value').textContent).toContain('DeepSeek · deepseek-reasoner');
        });
    });

    it('scrolls the chat log so the reply is in view', async () => {
        renderDesk();
        await openWorkbench();
        const log = document.querySelector('.bubao-chat__log') as HTMLElement;
        Object.defineProperty(log, 'scrollHeight', { configurable: true, value: 900 });
        sendDraft('安排周报');
        await act(async () => { await Promise.resolve(); });
        expect(log.scrollTop).toBe(900);
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
    });

    it('opens the new-task wizard page from the empty board and retires the cover', async () => {
        renderDesk();
        await openWorkbench();
        const idle = document.querySelector('.bubao-board__idle');
        expect(idle).toBeTruthy();
        // The CTA reads "+新建任务": the same plus glyph as the task-pane
        // toolbar button, before the localized label.
        const cta = idle?.querySelector('.bubao-board__new');
        expect(cta?.querySelector('svg')).toBeTruthy();
        expect(cta?.textContent).toContain('新建任务');
        expect(idle?.textContent).toContain('交给我的任务会出现在这里');
        expect(idle?.textContent).not.toContain('事项');
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-board__idle\s*\{[^}]*justify-content:\s*center/);
        // Typography contract of the 2026-12-07 pass: the composer field reads
        // like the agent composer, the +CTA like the task-pane toolbar button,
        // and the empty hint stays quieter than the CTA.
        expect(css).toMatch(/\.bubao-composer textarea\s*\{[^}]*BlinkMacSystemFont/);
        expect(css).toMatch(/\.bubao-composer textarea\s*\{[^}]*font-size:\s*14px/);
        expect(css).toMatch(/\.bubao-board__new\s*\{[^}]*background:\s*transparent/);
        expect(css).toMatch(/\.bubao-board__new\s*\{[^}]*color:\s*var\(--theme-primary/);
        // The 布宝 surface sizes itself in em against the 14px composer base,
        // so the same 13px/12px steps read 0.929em/0.857em here.
        expect(css).toMatch(/\.bubao-board__new\s*\{[^}]*font-size:\s*0\.929em/);
        expect(css).toMatch(/\.bubao-board__empty\s*\{[^}]*font-size:\s*0\.857em/);
        const wizard = vi.fn();
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, wizard);
        fireEvent.click(screen.getByTestId('bubao-new-task'));
        // The wizard lives inside the assistant panel; the cover retires on the
        // same event so the wizard page is the thing the operator now sees.
        expect(wizard).toHaveBeenCalledTimes(1);
        await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
        window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, wizard);
    });

    it('continues the unfinished catalog tasks without creating a new one', async () => {
        const sentence = '对这三个未完成任务进行推进';
        renderDesk({
            catalog: [
                { name: '知识库找不到', project_path: 'D:/work/tasks/kb', active_workflow: { status: 'running' }, last_activity: '2026-12-06T08:00:00Z' },
                { name: '已经做完', project_path: 'D:/work/tasks/done', active_workflow: { status: 'completed' }, last_activity: '2026-12-07T08:00:00Z' },
                { name: 'GUI 样式', project_path: 'D:/work/tasks/gui', status: '已暂停', last_activity: '2026-12-05T08:00:00Z' },
                { name: '更早的进行中', project_path: 'D:/work/tasks/old', active_workflow: { status: 'running' }, last_activity: '2026-01-01T08:00:00Z' },
                { name: '更老的进行中', project_path: 'D:/work/tasks/older', active_workflow: { status: 'running' }, last_activity: '2025-01-01T08:00:00Z' },
                keptTask,
            ],
        });
        await openWorkbench();
        sendDraft(sentence);
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(replyText()).toContain('知识库找不到');
        expect(replyText()).toContain('GUI 样式');
        expect(replyText()).toContain('更早的进行中');
        expect(replyText()).not.toContain('更老的进行中');
        expect(replyText()).not.toContain('已经做完');
        expect(replyText()).not.toContain('Kept task');
        expect(replyText()).not.toContain('停在');
        expect(replyText()).toContain('「知识库找不到」现在是进行中');
        expect(replyText()).toContain('「GUI 样式」现在是已暂停');
        await waitFor(() => expect(bubaoSendCommandMock.mock.calls.map((call) => call[0])).toEqual([
            'D:/work/tasks/kb',
            'D:/work/tasks/gui',
            'D:/work/tasks/old',
        ]));
        expect(bubaoSendCommandMock.mock.calls.every((call) => call[1] === sentence)).toBe(true);
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', 'resume');
        for (const name of ['知识库找不到', 'GUI 样式', '更早的进行中']) {
            const row = await taskByGoal(name);
            expect(row).toHaveAttribute('data-status', '进行中');
            expect(row).toHaveAttribute('data-host-authored', 'false');
        }
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === sentence)).toBe(false);
        expect(toolsCallMock).not.toHaveBeenCalled();
        expect(localRelayMCPMock).not.toHaveBeenCalled();
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(cancelSessionMock).not.toHaveBeenCalled();
    });

    it('continues only the one task a sentence names as 一个', async () => {
        const catalog = [
            { name: '知识库找不到', project_path: 'D:/work/tasks/kb', active_workflow: { status: 'running' }, last_activity: '2026-12-06T08:00:00Z' },
            { name: '已经做完', project_path: 'D:/work/tasks/done', active_workflow: { status: 'completed' }, last_activity: '2026-12-07T08:00:00Z' },
            { name: 'GUI 样式', project_path: 'D:/work/tasks/gui', status: '已暂停', last_activity: '2026-12-05T08:00:00Z' },
            { name: '更早的进行中', project_path: 'D:/work/tasks/old', active_workflow: { status: 'running' }, last_activity: '2026-01-01T08:00:00Z' },
            keptTask,
        ];
        renderDesk({ catalog });
        await openWorkbench();
        sendDraft('继续推进这一个');
        expect(replyText()).toContain('「知识库找不到」现在是进行中');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('GUI 样式');
        expect(replyText()).not.toContain('更早的进行中');
        expect(replyText()).not.toContain('已经做完');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock.mock.calls.map((call) => call[0])).toEqual([
            'D:/work/tasks/kb',
        ]));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();

        cleanup();
        resetStewardForTests();
        bubaoSendCommandMock.mockClear();
        renderDesk({ catalog });
        await openWorkbench();
        sendDraft('继续推进这十一个');
        await waitFor(() => expect(bubaoSendCommandMock.mock.calls.map((call) => call[0])).toEqual([
            'D:/work/tasks/kb',
            'D:/work/tasks/gui',
            'D:/work/tasks/old',
        ]));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('continues a live task whose catalog row only remembers earlier output', async () => {
        renderDesk({
            livePaths: ['D:/work/tasks/live'],
            catalog: [
                { name: '还在写', project_path: 'D:/work/tasks/live', has_output: true, last_activity: '2026-12-07T08:00:00Z' },
                { name: '只是有输出', project_path: 'D:/work/tasks/old-output', has_output: true, last_activity: '2026-12-07T09:00:00Z' },
                keptTask,
            ],
        });
        await openWorkbench();
        sendDraft('继续推进');
        expect(replyText()).toContain('「还在写」现在是进行中');
        expect(replyText()).not.toContain('只是有输出');
        expect(replyText()).not.toContain('Kept task');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledTimes(1));
        expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/live', '继续推进');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('continues a catalog task that is waiting for review', async () => {
        renderDesk({
            catalog: [
                {
                    name: '等确认',
                    project_path: 'D:/work/tasks/review',
                    has_output: true,
                    active_workflow: { phase: 'review', pending_review: true },
                    last_activity: '2026-12-07T08:00:00Z',
                },
                {
                    name: '被打断',
                    project_path: 'D:/work/tasks/cut',
                    active_workflow: { status: 'interrupted' },
                    last_activity: '2026-12-06T08:00:00Z',
                },
                {
                    name: '已经做完',
                    project_path: 'D:/work/tasks/done',
                    has_output: true,
                    active_workflow: { status: 'completed', phase: 'review' },
                    last_activity: '2026-12-07T09:00:00Z',
                },
                keptTask,
            ],
        });
        await openWorkbench();
        sendDraft('继续推进');
        expect(replyText()).toContain('「等确认」现在是待处理');
        expect(replyText()).toContain('「被打断」现在是待处理');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('已经做完');
        expect(replyText()).not.toContain('Kept task');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock.mock.calls.map((call) => call[0])).toEqual([
            'D:/work/tasks/review',
            'D:/work/tasks/cut',
        ]));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect((await taskByGoal('等确认'))).toHaveAttribute('data-status', '进行中');
        expect((await taskByGoal('被打断'))).toHaveAttribute('data-status', '进行中');
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '已经做完')).toBe(false);
    });

    it('does not continue a catalog task that failed and left output', async () => {
        renderDesk({
            catalog: [
                {
                    name: '写失败了',
                    project_path: 'D:/work/tasks/failed',
                    has_output: true,
                    active_workflow: { phase: '失败' },
                    last_activity: '2026-12-07T09:00:00Z',
                },
                {
                    name: '卡住了',
                    project_path: 'D:/work/tasks/blocked',
                    has_output: true,
                    active_workflow: { phase: 'blocked' },
                    last_activity: '2026-12-07T08:00:00Z',
                },
                keptTask,
            ],
        });
        await openWorkbench();
        sendDraft('继续推进');
        await act(async () => {
            await Promise.resolve();
        });
        expect(replyText()).toContain('没有未完成');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('写失败了');
        expect(replyText()).not.toContain('卡住了');
        expect(replyText()).not.toContain('事项');
        expect(screen.queryByTestId('bubao-task')).toBeNull();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
    });

    it('does not continue a catalog task whose status word is failed while its phase still says execute', async () => {
        renderDesk({
            catalog: [
                {
                    name: '门禁失败',
                    project_path: 'D:/work/tasks/failed',
                    has_output: true,
                    active_workflow: { status: 'failed', phase: 'execute', pending_review: true },
                    last_activity: '2026-12-07T09:00:00Z',
                },
                {
                    name: '还在写',
                    project_path: 'D:/work/tasks/live',
                    active_workflow: { status: 'running', phase: 'execute' },
                    last_activity: '2026-12-07T08:00:00Z',
                },
                {
                    name: '报错了',
                    project_path: 'D:/work/tasks/errored',
                    has_output: true,
                    active_workflow: { status: 'error', phase: 'active' },
                    last_activity: '2026-12-07T07:00:00Z',
                },
                {
                    name: '堵住了',
                    project_path: 'D:/work/tasks/stuck',
                    active_workflow: { status: 'blocked', phase: 'running' },
                    last_activity: '2026-12-07T06:00:00Z',
                },
                {
                    name: '阶段里提到失败',
                    project_path: 'D:/work/tasks/phase-fail',
                    active_workflow: { status: 'running', phase: '失败' },
                    last_activity: '2026-12-07T05:00:00Z',
                },
                keptTask,
            ],
        });
        await openWorkbench();
        sendDraft('继续推进');
        expect(replyText()).toContain('「还在写」现在是进行中');
        expect(replyText()).toContain('「阶段里提到失败」现在是进行中');
        expect(replyText()).not.toContain('门禁失败');
        expect(replyText()).not.toContain('报错了');
        expect(replyText()).not.toContain('堵住了');
        expect(replyText()).not.toContain('Kept task');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock.mock.calls.map((call) => call[0])).toEqual([
            'D:/work/tasks/live',
            'D:/work/tasks/phase-fail',
        ]));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '门禁失败')).toBe(false);
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '报错了')).toBe(false);
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '堵住了')).toBe(false);
        expect((await taskByGoal('还在写'))).toHaveAttribute('data-status', '进行中');
        expect((await taskByGoal('阶段里提到失败'))).toHaveAttribute('data-status', '进行中');
    });

    it('does not continue a catalog task the workflow already cancelled', async () => {
        renderDesk({
            catalog: [
                {
                    name: '已经取消',
                    project_path: 'D:/work/tasks/gone',
                    has_output: true,
                    active_workflow: { status: 'canceled', phase: 'running', pending_review: true },
                    last_activity: '2026-12-07T09:00:00Z',
                },
                {
                    name: '还在写',
                    project_path: 'D:/work/tasks/live',
                    active_workflow: { status: 'running', phase: 'execute' },
                    last_activity: '2026-12-07T08:00:00Z',
                },
                keptTask,
            ],
        });
        await openWorkbench();
        sendDraft('继续推进');
        expect(replyText()).toContain('「还在写」现在是进行中');
        expect(replyText()).not.toContain('已经取消');
        expect(replyText()).not.toContain('Kept task');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock.mock.calls.map((call) => call[0])).toEqual([
            'D:/work/tasks/live',
        ]));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '已经取消')).toBe(false);
        expect((await taskByGoal('还在写'))).toHaveAttribute('data-status', '进行中');
    });

    it('resumes a paused steward task in place', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        bubaoCreateTaskMock.mockClear();
        sendDraft('暂停这项工作');
        await waitFor(() => expect(cancelSessionMock).toHaveBeenCalledWith('desktop-user:D:/work/tasks/made'));
        const paused = screen.getByTestId('bubao-task');
        expect(paused).toHaveAttribute('data-goal', '安排周报');
        expect(paused).toHaveAttribute('data-status', '已暂停');
        const recency = paused.getAttribute('data-recency');
        cancelSessionMock.mockClear();
        sendDraft('继续推进');
        expect(replyText()).toContain('安排周报');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '继续推进'));
        const row = screen.getByTestId('bubao-task');
        expect(row).toHaveAttribute('data-goal', '安排周报');
        expect(row).toHaveAttribute('data-status', '进行中');
        expect(row.getAttribute('data-recency')).toBe(recency);
        expect(screen.getAllByTestId('bubao-task').length).toBe(1);
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(cancelSessionMock).not.toHaveBeenCalled();
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(pauseScheduledTaskMock).not.toHaveBeenCalled();
    });

    it('keeps a resumed task going when the catalog only remembers earlier output', async () => {
        const { showCatalog, updateDesk } = renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        sendDraft('暂停这项工作');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已暂停'));
        const recency = screen.getByTestId('bubao-task').getAttribute('data-recency');
        showCatalog([{ name: '安排周报', project_path: 'D:/work/tasks/made', has_output: true, status: '' }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已暂停');
        sendDraft('继续推进');
        expect(replyText()).toContain('「安排周报」现在是已暂停');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '继续推进'));
        await settleTurn();
        const row = screen.getByTestId('bubao-task');
        expect(row).toHaveAttribute('data-status', '进行中');
        expect(row).toHaveAttribute('data-goal', '安排周报');
        expect(row.getAttribute('data-recency')).toBe(recency);
        expect(screen.getAllByTestId('bubao-task').length).toBe(1);
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
        updateDesk({ livePaths: ['D:/work/tasks/made'] });
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        updateDesk({ livePaths: [] });
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已完成'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
    });

    it('does not cancel a just-resumed task while its earlier finish snapshot is on hold', async () => {
        const { showCatalog, updateDesk } = renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        sendDraft('暂停这项工作');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已暂停'));
        const recency = screen.getByTestId('bubao-task').getAttribute('data-recency');
        showCatalog([{ name: '安排周报', project_path: 'D:/work/tasks/made', has_output: true, status: '' }]);
        await settleTurn();
        sendDraft('继续推进');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '继续推进'));
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        showCatalog([{
            name: '安排周报',
            project_path: 'D:/work/tasks/made',
            has_output: true,
            active_workflow: { status: 'cancelled', phase: 'execute' },
        }]);
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
        updateDesk({ livePaths: ['D:/work/tasks/made'] });
        await settleTurn();
        expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中');
        updateDesk({ livePaths: [] });
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '已取消'));
        expect(screen.getByTestId('bubao-task').getAttribute('data-recency')).toBe(recency);
    });

    it('says there is nothing unfinished instead of creating a task', async () => {
        renderDesk({
            catalog: [{ name: '已经做完', project_path: 'D:/work/tasks/done', status: 'completed', last_activity: '2026-12-07T08:00:00Z' }],
        });
        await openWorkbench();
        sendDraft('继续推进');
        await act(async () => {
            await Promise.resolve();
        });
        expect(replyText()).toContain('没有未完成');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', 'resume');
        expect(screen.queryByTestId('bubao-task')).toBeNull();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
    });

    it('does not resume a new request or a command that happens to say 继续推进', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('继续写代码');
        await taskByGoal('继续写代码');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('继续写代码', '继续写代码', 'coding_dev', '', ''));
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', 'create_task');

        sendDraft('推进这个新功能');
        await taskByGoal('推进这个新功能');
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledWith('推进这个新功能', '推进这个新功能', 'chat', '', ''));

        sendDraft('发命令 继续推进');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '发命令 继续推进'));
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', 'command');
        expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-goal') === '发命令 继续推进')).toBe(false);
    });

    it('does not invent a running row for a command, so pause still reaches the real task', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('发命令 看进度');
        expect(replyText()).toContain('没有可以发命令');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(screen.queryByTestId('bubao-task')).toBeNull();
        expect(bubaoSendCommandMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', '');
        await settleTurn();

        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        const recency = screen.getByTestId('bubao-task').getAttribute('data-recency');
        sendDraft('发命令 继续检查');
        await waitFor(() => expect(bubaoSendCommandMock).toHaveBeenCalledWith('D:/work/tasks/made', '发命令 继续检查'));
        await settleTurn();
        const commanded = screen.getByTestId('bubao-task');
        expect(commanded).toHaveAttribute('data-goal', '安排周报');
        expect(commanded).toHaveAttribute('data-status', '进行中');
        expect(commanded.getAttribute('data-recency')).toBe(recency);
        expect(screen.getByTestId('bubao-cover')).toHaveAttribute('data-effects', 'command');

        sendDraft('暂停这项工作');
        await waitFor(() => expect(cancelSessionMock).toHaveBeenCalledWith('desktop-user:D:/work/tasks/made'));
        const paused = screen.getByTestId('bubao-task');
        expect(paused).toHaveAttribute('data-goal', '安排周报');
        expect(paused).toHaveAttribute('data-status', '已暂停');
        expect(screen.getAllByTestId('bubao-task').length).toBe(1);
    });

    it('cancels an existing task in place and only records a row when nothing can be stopped', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('删除这项任务');
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        const receipt = await taskByGoal('删除这项任务');
        expect(receipt).toHaveAttribute('data-status', '已取消');
        expect(screen.getAllByTestId('bubao-task').length).toBe(1);
        expect(bubaoStopTaskMock).not.toHaveBeenCalled();
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        await settleTurn();

        sendDraft('安排周报');
        await waitFor(() => expect(screen.getAllByTestId('bubao-task').some((row) => row.getAttribute('data-project-path') === 'D:/work/tasks/made')).toBe(true));
        sendDraft('删除这项任务');
        fireEvent.click(screen.getByTestId('bubao-confirm'));
        await waitFor(() => expect(bubaoStopTaskMock).toHaveBeenCalledWith('D:/work/tasks/made'));
        const kept = screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报');
        expect(kept).toHaveAttribute('data-status', '已取消');
        expect(screen.getAllByTestId('bubao-task').filter((row) => row.getAttribute('data-goal') === '删除这项任务').length).toBe(1);
        expect(screen.getAllByTestId('bubao-task').length).toBe(2);
    });

    it('marks a create that did not land as 需要处理 so pause still reaches the live task', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        bubaoCreateTaskMock.mockRejectedValueOnce(new Error('create failed'));
        sendDraft('再安排一份纪要');
        await waitFor(() => {
            const row = screen.getAllByTestId('bubao-task').find((item) => item.getAttribute('data-goal') === '再安排一份纪要');
            expect(row).toHaveAttribute('data-status', '需要处理');
        });
        expect(replyText()).toContain('没有建起来');
        expect(replyText()).toContain('任务');
        expect(replyText()).not.toContain('事项');
        expect(screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报')).toHaveAttribute('data-status', '进行中');
        await settleTurn();

        sendDraft('暂停这项工作');
        await waitFor(() => expect(cancelSessionMock).toHaveBeenCalledWith('desktop-user:D:/work/tasks/made'));
        expect(screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报')).toHaveAttribute('data-status', '已暂停');
        expect(screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '再安排一份纪要')).toHaveAttribute('data-status', '需要处理');
    });

    it('names a human phase and skips a machine phase when continuing', async () => {
        renderDesk({
            catalog: [
                { name: '知识库找不到', project_path: 'D:/work/tasks/kb', active_workflow: { status: 'running', phase: '需求确认' }, last_activity: '2026-12-06T08:00:00Z' },
                { name: '机器阶段', project_path: 'D:/work/tasks/machine', active_workflow: { status: 'running', phase: 'implementation' }, last_activity: '2026-12-04T08:00:00Z' },
                { name: '路径阶段', project_path: 'D:/work/tasks/path', active_workflow: { status: 'running', phase: 'D:/work/tasks/path/src' }, last_activity: '2026-12-03T08:00:00Z' },
            ],
        });
        await openWorkbench();
        sendDraft('对这三个未完成任务进行推进');
        const reply = replyText();
        expect(reply).toContain('「知识库找不到」现在是进行中，停在需求确认');
        expect(reply).toContain('「机器阶段」现在是进行中');
        expect(reply).toContain('「路径阶段」现在是进行中');
        expect(reply).not.toContain('停在implementation');
        expect(reply).not.toContain('停在D:');
        expect(reply).not.toContain('事项');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        const row = await taskByGoal('知识库找不到');
        expect(row.querySelector('.bubao-task__status')?.textContent).toBe('进行中');
        expect(document.querySelector('.bubao-board__idle')).toBeNull();
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-task__status\s*\{[^}]*border-radius:\s*999px/);
    });

    // 布宝 watcher：任务跑完、失败、卡住都要主动汇报，不能交待完就不管。
    describe('布宝 watcher 的任务汇报', () => {
        const reportFor = (over: Partial<StewardReport> = {}): StewardReport => ({
            projectPath: 'D:/work/tasks/made',
            name: '安排周报',
            reason: 'completed',
            mcpStatus: 'completed',
            text: '全部做完了',
            runId: 'run-1',
            at: Date.now(),
            key: '',
            ...over,
        });

        it('看不懂的后端载荷不能变成一条汇报', () => {
            expect(parseStewardReport(null)).toBeNull();
            expect(parseStewardReport('not json')).toBeNull();
            expect(parseStewardReport({})).toBeNull();
            expect(parseStewardReport({ project_path: 'D:/work/tasks/made' })).toBeNull();
            const parsed = parseStewardReport({
                project_path: 'D:/work/tasks/made',
                name: '安排周报',
                reason: 'completed',
                mcp_status: 'completed',
                text: '全部做完了',
                run_id: 'run-9',
            });
            expect(parsed?.runId).toBe('run-9');
            expect(parsed?.mcpStatus).toBe('completed');
        });

        it('失败的任务在板面上记成需要处理', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({ reason: 'failed', mcpStatus: 'failed', text: '编译失败' }));
            });
            await waitFor(() => {
                expect(screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报'))
                    .toHaveAttribute('data-status', '需要处理');
            });
        });

        it('跑完的任务从进行中挪到已结束', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor());
            });
            // 这一行的结局由后端的权威状态说了算：板面直接记成已完成。
            const row = await taskByGoal('安排周报');
            expect(row).toHaveAttribute('data-status', '已完成');
        });

        it('工作台关着的时候跑完了，打开时布宝把这件事说出来', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
            fireEvent.keyDown(document, { key: 'Escape' });
            await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
            // 盖子关着的时候任务跑完了。汇报要攒着，不能跟着界面一起没了。
            act(() => {
                applyStewardReport(reportFor());
            });
            expect(screen.queryByTestId('bubao-report')).toBeNull();
            await openWorkbench();
            const bubble = await screen.findByTestId('bubao-report');
            expect(bubble.textContent).toContain('安排周报');
            expect(bubble.textContent).toContain('全部做完了');
            expect(bubble).toHaveAttribute('data-reason', 'completed');
            expect(bubble).toHaveAttribute('data-role', 'assistant');
        });


        // P1-4 巡场：报告走既有汇报通道落回主对话；建议卡确认前不派活，
        // 确认时才调 BubaoPatrolConfirm（并带上当前授权档位）。
        it('巡场报告落在主对话并摆出建议卡，确认前不派活', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            const row = await taskByGoal('安排周报');
            const createdBefore = bubaoCreateRoutedTaskMock.mock.calls.length;
            const report = parseStewardReport({
                project_path: 'bubao://patrol',
                name: '布宝巡场',
                reason: 'patrol',
                mcp_status: 'patrol',
                text: '巡场报告（范围内 1 件任务）',
                run_id: 'patrol:task-patrol-1:2026-12-15',
                conclusion: '- 安排周报正在编译模块，失败 3 次',
                patrol_mode: 'confirm_dispatch',
                patrol_suggestions: [
                    { id: 'patrol-1', kind: 'new_task', name: '补测试', goal: '给模块补单元测试', project_name: '甲项目', project_path: 'D:/work/tasks/made', status: 'pending' },
                ],
            });
            expect(report?.reason).toBe('patrol');
            act(() => {
                applyStewardReport(report!);
            });
            const card = await screen.findByTestId('bubao-report');
            expect(card.getAttribute('data-reason')).toBe('patrol');
            expect(screen.getByTestId('bubao-report-conclusion').textContent).toContain('安排周报');
            expect(screen.getByTestId('bubao-patrol-card')).toBeTruthy();
            expect(screen.queryByTestId('bubao-report-open-task')).toBeNull();
            // 巡场不改板面状态：原先的任务仍在进行中。
            expect(row).toHaveAttribute('data-status', '进行中');
            expect(bubaoPatrolConfirmMock).not.toHaveBeenCalled();
            expect(bubaoCreateRoutedTaskMock.mock.calls.length).toBe(createdBefore);
            bubaoPatrolConfirmMock.mockResolvedValueOnce({ ok: true, status: 'confirmed', reply: '照你点头的办了：新开了任务「补测试」。' });
            fireEvent.click(screen.getByTestId('bubao-patrol-confirm'));
            await waitFor(() => expect(bubaoPatrolConfirmMock).toHaveBeenCalledTimes(1));
            expect(bubaoPatrolConfirmMock.mock.calls[0][0]).toEqual(expect.objectContaining({ suggestion_id: 'patrol-1' }));
            expect(bubaoPatrolConfirmMock.mock.calls[0][0].permission_mode).toBe('request');
            await waitFor(() => expect(screen.getByTestId('bubao-patrol-status').textContent).toContain('已确认'));
            expect(bubaoCreateRoutedTaskMock.mock.calls.length).toBe(createdBefore);
        });
        it('同一条汇报不刷屏', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({ reason: 'failed', mcpStatus: 'failed', text: '编译失败' }));
                applyStewardReport(reportFor({ reason: 'failed', mcpStatus: 'failed', text: '编译失败' }));
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
        });

        // 任务跑完，用户要的是结果：状态、结论、完整回答、产出物，外加一扇
        // 直接跳进那个任务去接着操作的门。
        it('汇报卡片给出结论、完整回答和产出物，还能跳进那个任务', async () => {
            const { onOpenTask } = renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({
                    conclusion: '周报已经写好，产出物就在输出目录里。',
                    body: '我把三份表合成了周报，放在 D:\\out\\report.docx。',
                    attachments: [{ name: 'report.docx', path: 'D:\\out\\report.docx' }],
                }));
            });
            const card = await screen.findByTestId('bubao-report');
            expect(card.getAttribute('data-reason')).toBe('completed');
            expect(screen.getByTestId('bubao-report-conclusion').textContent).toContain('周报已经写好');
            expect(screen.getByTestId('bubao-report-body').textContent).toContain('report.docx');
            expect(screen.getAllByTestId('bubao-report-artifact').length).toBe(1);
            // 「亲自操作任务」把用户送进那个任务的 agent 会话。
            fireEvent.click(screen.getByTestId('bubao-report-open-task'));
            expect(onOpenTask).toHaveBeenCalledWith('D:/work/tasks/made');
        });

        // 重试用完了：卡片要明确请用户亲自接管，并且给一扇跳进任务的门。
        it('重试用完了：卡片请用户亲自接管', async () => {
            const { onOpenTask } = renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({
                    reason: 'takeover',
                    mcpStatus: 'failed',
                    text: '编译失败',
                    attempts: 3,
                }));
            });
            const card = await screen.findByTestId('bubao-report');
            expect(card.getAttribute('data-reason')).toBe('takeover');
            expect(card.getAttribute('data-tone')).toBe('attention');
            expect(screen.getByTestId('bubao-report-takeover').textContent).toContain('亲自接管');
            // 「亲自操作任务」把用户送进那个任务去接着做。
            fireEvent.click(screen.getByTestId('bubao-report-open-task'));
            expect(onOpenTask).toHaveBeenCalledWith('D:/work/tasks/made');
        });

        // 任务自己的回答就是模型写的正文（标题、列表、加粗），布宝的结论也是
        // 模型写的：两者都要走 Markdown 管线，不能把 ** 和 - 原样摊在屏幕上。
        it('汇报卡片的结论与完整回答按 Markdown 渲染', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({
                    conclusion: '**结论**：周报已经写好。',
                    body: '## 核心信息\n\n- **阴**，-4°C ~ 2°C\n- 空气质量优',
                }));
            });
            const card = await screen.findByTestId('bubao-report');
            const conclusion = screen.getByTestId('bubao-report-conclusion');
            const body = screen.getByTestId('bubao-report-body');
            // 标记不留在屏幕上，粗体是真的 <strong>。
            expect(card.textContent).not.toContain('**');
            expect(within(conclusion).getByText('结论').tagName).toBe('STRONG');
            expect(within(body).getByText('阴').tagName).toBe('STRONG');
            // 标题与列表按结构渲染：没有 ## / - 前缀，列表项有圆点。
            expect(body.textContent).not.toContain('##');
            expect(body.textContent).not.toContain('- 空气');
            expect(body.textContent).toContain('•');
        });

        it('远程任务的产出物只报个名字，不提供本机打开', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({
                    attachments: [{ name: 'remote.pdf', path: '/home/ops/remote.pdf', remote: true }],
                }));
            });
            const card = await screen.findByTestId('bubao-report');
            expect(card.textContent).toContain('在另一台机器上');
            expect(card.textContent).toContain('remote.pdf');
            expect(screen.queryByTestId('bubao-report-artifact-open')).toBeNull();
        });

        it('后端补发的结论和产出物并进同一条汇报，不另开一个气泡', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor());
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            act(() => {
                applyStewardReport(reportFor({
                    conclusion: '周报已经写好。',
                    body: '完整回答',
                    attachments: [{ name: 'report.docx', path: 'D:/out/report.docx' }],
                    enriched: true,
                }));
            });
            await waitFor(() => {
                expect(screen.getAllByTestId('bubao-report').length).toBe(1);
            });
            expect(screen.getByTestId('bubao-report-conclusion').textContent).toContain('周报已经写好');
            expect(screen.getByTestId('bubao-report-body').textContent).toContain('完整回答');
        });

        // 清屏就是清屏：用户看过并清掉的那条汇报，补发的时候不许原样回来。
        it('清屏之后补发的汇报不把气泡复活', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor());
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            fireEvent.click(screen.getByTestId('bubao-clear'));
            await waitFor(() => expect(screen.queryByTestId('bubao-report')).toBeNull());
            // 后端补发的富汇报这时才到：用户已经看过并清掉了，不该回来。
            act(() => {
                applyStewardReport(reportFor({
                    conclusion: '周报已经写好。',
                    body: '完整回答',
                    attachments: [{ name: 'report.docx', path: 'D:/out/report.docx' }],
                    enriched: true,
                }));
            });
            await act(async () => { await Promise.resolve(); });
            expect(screen.queryByTestId('bubao-report')).toBeNull();
        });

        // 文件太多列不下的时候，得说清楚一共几个、还剩几个没列。
        it('文件太多没列全的时候说清楚还剩几个', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({
                    attachments: [{ name: 'a.txt', path: 'D:/out/a.txt' }],
                    attachmentsTotal: 5,
                    attachmentsTruncated: true,
                }));
            });
            const card = await screen.findByTestId('bubao-report');
            expect(card.textContent).toContain('a.txt');
            expect(screen.getByTestId('bubao-report-artifacts-more').textContent).toContain('4');
        });

        // 产物一行排多个靠 CSS 网格（.bubao-report-artifacts 钩子，窄容器退回
        // 单列）；主产物排第一由后端排好 —— 卡片照载荷顺序渲染，不能再排一遍。
        it('产物卡片带上网格钩子，并按后端给的顺序渲染', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor({
                    attachments: [
                        { name: '北京建成1000年.pptx', path: 'D:/out/北京建成1000年.pptx' },
                        { name: 'slide_001.png', path: 'D:/out/slide_001.png' },
                        { name: 'slide_002.png', path: 'D:/out/slide_002.png' },
                    ],
                }));
            });
            const card = await screen.findByTestId('bubao-report');
            const artifacts = within(card).getByTestId('bubao-report-artifacts');
            expect(artifacts.className).toContain('bubao-report-artifacts');
            const names = within(artifacts)
                .getAllByTestId('bubao-report-artifact')
                .map((item) => item.querySelector('.mc-task-artifact__name')?.textContent);
            expect(names).toEqual(['北京建成1000年.pptx', 'slide_001.png', 'slide_002.png']);
            // 网格只挂在布宝卡的钩子上：auto-fit 把空轨道收掉（单个产物仍占
            // 满一行），min() 守住窄容器不横向溢出；全局的产物行仍是 flex，
            // 工作台结果卡（每张最多五个按钮）不并排。
            const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
            expect(css).toMatch(/\.bubao-report-artifacts \.mc-task-artifacts__row\s*\{[^}]*grid-template-columns:\s*repeat\(auto-fit,\s*minmax\(min\(230px,\s*100%\),\s*1fr\)\)/);
            expect(css).toMatch(/\.bubao-report-artifacts \.mc-task-artifact-item\s*\{[^}]*min-width:\s*0/);
            expect(css).toMatch(/\.mc-task-artifacts__row \{ display: flex; flex-wrap: wrap; gap: 12px; \}/);
        });

        // 总数是跟着富汇报一起到的：并进原来那条时不能把它弄丢。
        it('补发的富汇报带过来的产出物总数并进原来那条', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport(reportFor());
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            act(() => {
                applyStewardReport(reportFor({
                    attachments: [{ name: 'a.txt', path: 'D:/out/a.txt' }],
                    attachmentsTotal: 5,
                    attachmentsTruncated: true,
                    enriched: true,
                }));
            });
            await waitFor(() => {
                expect(screen.getByTestId('bubao-report-artifacts-more').textContent).toContain('4');
            });
            expect(screen.getAllByTestId('bubao-report').length).toBe(1);
        });

        // 结论是布宝自己写的人话：它得进布宝说出口的那一句里。
        it('结论进布宝自己的话里', () => {
            const report = reportFor({ text: '全部做完了', conclusion: '周报已经写好，产出物就在输出目录里。' });
            expect(stewardReportSentence(report, 'zh')).toContain('周报已经写好');
        });

        it('后端载荷里的结论、完整回答和产出物都读得出来', () => {
            const parsed = parseStewardReport({
                project_path: 'D:/work/tasks/made',
                name: '安排周报',
                reason: 'completed',
                mcp_status: 'completed',
                text: '全部做完了',
                run_id: 'run-3',
                conclusion: '周报已经写好。',
                body: '完整回答',
                attachments: [{ name: 'report.docx', path: 'D:/out/report.docx' }],
                enriched: true,
            });
            expect(parsed?.conclusion).toBe('周报已经写好。');
            expect(parsed?.body).toBe('完整回答');
            expect(parsed?.attachments?.length).toBe(1);
            expect(parsed?.attachments?.[0]?.name).toBe('report.docx');
            expect(parsed?.enriched).toBe(true);
        });

        it('后端推来的汇报进到板面和聊天里', async () => {
            const captured: { handler?: (...args: unknown[]) => void } = {};
            eventsOnMock.mockImplementation((...args: unknown[]) => {
                const [name, cb] = args;
                if (name === EVENT_BUBAO_TASK_STATUS && typeof cb === 'function') {
                    captured.handler = cb as (...args: unknown[]) => void;
                }
                return vi.fn();
            });
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            expect(captured.handler).toBeTruthy();
            act(() => {
                captured.handler?.({
                    project_path: 'D:/work/tasks/made',
                    name: '安排周报',
                    reason: 'stalled',
                    mcp_status: 'failed',
                    text: '这一轮没有进展',
                    run_id: 'run-7',
                });
            });
            await waitFor(() => {
                expect(screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报'))
                    .toHaveAttribute('data-status', '需要处理');
            });
            const bubble = await screen.findByTestId('bubao-report');
            expect(bubble).toHaveAttribute('data-reason', 'stalled');
            expect(bubble.textContent).toContain('没有进展');
        });
        // 汇报的桥接在宿主上：把后端事件的回调抓下来，才能演一遍真实的通路。
        const captureReportHandler = () => {
            const captured: { handler?: (...args: unknown[]) => void } = {};
            eventsOnMock.mockImplementation((...args: unknown[]) => {
                const [name, cb] = args;
                if (name === EVENT_BUBAO_TASK_STATUS && typeof cb === 'function') {
                    captured.handler = cb as (...args: unknown[]) => void;
                }
                return vi.fn();
            });
            return captured;
        };

        const renderWithToast = () => {
            const onOpenTask = vi.fn();
            render(
                <ToastProvider>
                    <DialogProvider>
                        <SidebarTaskManagement
                            lang="zh"
                            tasks={[keptTask]}
                            renamingTaskPath={null}
                            setRenamingTaskPath={vi.fn()}
                            renameValue=""
                            setRenameValue={vi.fn()}
                            resumeTask={onOpenTask}
                            createTask={vi.fn()}
                            refreshTasks={vi.fn()}
                            taskContextMenu={null}
                            setTaskContextMenu={vi.fn()}
                            renameTask={vi.fn()}
                            pinTask={vi.fn()}
                            hideTask={vi.fn()}
                            showCloudWorkspaceManagement
                        />
                        <BubaoWorkbenchHost
                            lang="zh"
                            underlyingTabId={keptTask.project_path}
                            tasks={[keptTask]}
                            onOpenTask={onOpenTask}
                        />
                    </DialogProvider>
                </ToastProvider>
            );
        };

        it('盖子关着的时候，失败的任务会弹一条应用内提示', async () => {
            const captured = captureReportHandler();
            renderWithToast();
            act(() => {
                captured.handler?.({
                    // 后端送的是 Windows 路径。
                    project_path: 'D:\\work\\tasks\\made',
                    name: '会坏的活',
                    reason: 'failed',
                    mcp_status: 'failed',
                    text: '编译失败',
                    run_id: 'run-1',
                });
            });
            await waitFor(() => {
                const alerts = screen.getAllByRole('alert');
                expect(alerts.some((node) => (node.textContent || '').includes('会坏的活'))).toBe(true);
            });
        });

        it('盖子开着的时候，布宝在聊天里说，不再多敲一次门', async () => {
            const captured = captureReportHandler();
            renderWithToast();
            await openWorkbench();
            act(() => {
                captured.handler?.({
                    project_path: 'D:\\work\\tasks\\made',
                    name: '会坏的活',
                    reason: 'failed',
                    mcp_status: 'failed',
                    text: '编译失败',
                    run_id: 'run-1',
                });
            });
            const bubble = await screen.findByTestId('bubao-report');
            expect(bubble.textContent).toContain('会坏的活');
            expect(screen.queryAllByRole('alert').length).toBe(0);
        });

        it('后端送来的 Windows 路径也能对上板面那一行', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            act(() => {
                applyStewardReport({
                    projectPath: 'D:\\work\\tasks\\made',
                    name: '安排周报',
                    reason: 'failed',
                    mcpStatus: 'failed',
                    text: '编译失败',
                    runId: 'run-1',
                    at: Date.now(),
                    key: '',
                });
            });
            await waitFor(() => {
                expect(screen.getAllByTestId('bubao-task').find((row) => row.getAttribute('data-goal') === '安排周报'))
                    .toHaveAttribute('data-status', '需要处理');
            });
        });

        // 侧边栏布宝按钮上的未读角标。
        function reportPayload(runId: string, reason = 'completed') {
            return {
                project_path: 'D:/work/tasks/made',
                name: '安排周报',
                reason,
                mcp_status: reason,
                text: '这一轮的结果',
                run_id: runId,
            };
        }

        it('盖子关着的时候布宝来消息，侧边栏按钮上留一个未读角标，打开工作台后归零', async () => {
            const captured = captureReportHandler();
            renderDesk();
            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')).toBeNull();
            expect(screen.getByTestId('task-pane-bubao')).toHaveAttribute('aria-label', '布宝工作台');

            act(() => {
                captured.handler?.(reportPayload('run-1'));
            });

            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')?.textContent).toBe('1');
            expect(screen.getByTestId('task-pane-bubao')).toHaveAttribute('aria-label', '布宝工作台，1 条未读');
            expect(screen.getByTestId('task-pane-bubao')).toHaveAttribute('data-unread', 'true');

            // 用户打开工作台 → 布宝在聊天里把这件事说了 → 角标归零。
            await openWorkbench();
            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')).toBeNull();
            expect(screen.getByTestId('task-pane-bubao')).toHaveAttribute('aria-label', '布宝工作台');

            // 归零不是把计数关掉：盖子再关上，下一条还没说出口的汇报要重新
            // 点亮角标。
            // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
            fireEvent.keyDown(document, { key: 'Escape' });
            await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
            act(() => {
                captured.handler?.(reportPayload('run-2'));
            });
            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')?.textContent).toBe('1');
        });

        it('未读角标超过 9 条显示 9+，读屏播报真实条数', async () => {
            const captured = captureReportHandler();
            renderDesk();
            act(() => {
                for (let i = 0; i < 12; i += 1) {
                    captured.handler?.(reportPayload(`run-${i}`));
                }
            });
            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')?.textContent).toBe('9+');
            expect(screen.getByTestId('task-pane-bubao')).toHaveAttribute('aria-label', '布宝工作台，12 条未读');
        });

        it('盖子开着的时候来的汇报不算未读', async () => {
            const captured = captureReportHandler();
            renderDesk();
            await openWorkbench();
            act(() => {
                captured.handler?.(reportPayload('run-1'));
            });
            // 用户正看着，布宝在聊天里自己说了，角标不用再亮。
            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')).toBeNull();
        });

        it('同一条汇报重复投递不重复计未读', async () => {
            const captured = captureReportHandler();
            renderDesk();
            act(() => {
                captured.handler?.(reportPayload('run-1'));
                captured.handler?.(reportPayload('run-1'));
            });
            expect(screen.getByTestId('task-pane-bubao').querySelector('.mc-task-pane__bubao__badge')?.textContent).toBe('1');
        });
    });

    // 用户自己要求改进：布宝自己去看结果、自己下改进命令，用户不用盯着。
    it('用户说「改进这个任务」，布宝自己去改进', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await taskByGoal('安排周报');
        sendDraft('改进这个任务');
        await waitFor(() => expect(bubaoImproveTaskMock).toHaveBeenCalledWith('D:/work/tasks/made'));
        // 布宝说清楚它干了什么：不是空口一句「改好了」。
        await waitFor(() => expect(replyText()).toContain('更好的命令'));
        expect(replyText()).toContain('我把并发调大了');
    });

    it('清屏只清聊天与归档，任务板保持原样', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await taskByGoal('安排周报');
        expect(screen.getAllByTestId('bubao-reply').length).toBeGreaterThan(0);
        // 归档里也放一点历史，让清屏有东西可清。
        act(() => {
            for (let i = 0; i < 45; i++) appendBubaoChatMessage('assistant', `填充 ${i}`);
        });
        expect(screen.queryByTestId('bubao-history-banner')).not.toBeNull();
        fireEvent.click(screen.getByTestId('bubao-clear'));
        expect(screen.queryByTestId('bubao-user')).toBeNull();
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
        expect(screen.queryByTestId('bubao-history-banner')).toBeNull();
        // 欢迎语跟着清掉：清屏之后聊天区是空的，再启动也不欢迎（存档里
        // 有东西，开场只等本轮的画像卡）。
        expect(screen.queryByText('有要安排的，直接跟我说。')).toBeNull();
        // 任务板不受影响：行还在，状态没被清屏动过。
        const row = await taskByGoal('安排周报');
        expect(row.getAttribute('data-status')).toBe('进行中');
    });

    it('上一场入口只读查看历史场次，接着这场聊把消息接进当前对话', async () => {
        bubaoChatListSessionsMock.mockResolvedValue([
            { session_id: 'chat-old', message_count: 2, ended_at: '2026-12-15T10:00:00Z' },
        ]);
        bubaoChatLoadSessionMock.mockResolvedValue({
            session_id: 'chat-old',
            message_count: 2,
            messages: [
                { id: 1, role: 'user', text: '上一场的问题' },
                { id: 2, role: 'assistant', text: '上一场的回答' },
            ],
            spoken_keys: [],
        });
        renderDesk();
        await openWorkbench();
        fireEvent.click(screen.getByTestId('bubao-sessions'));
        const dialog = await screen.findByTestId('bubao-sessions-dialog');
        expect(bubaoChatListSessionsMock).toHaveBeenCalled();
        const row = await within(dialog).findByTestId('bubao-session-row');
        fireEvent.click(row);
        await waitFor(() => expect(within(dialog).getAllByTestId('bubao-session-message').length).toBe(2));
        // 只读查看阶段：没有把旧消息塞进当前对话。
        expect(screen.queryByTestId('bubao-user')).toBeNull();
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
        fireEvent.click(within(dialog).getByTestId('bubao-session-resume'));
        await waitFor(() => expect(screen.queryByTestId('bubao-sessions-dialog')).toBeNull());
        expect(await screen.findByText('上一场的问题')).toBeTruthy();
        expect(screen.getByText('上一场的回答')).toBeTruthy();
    });

    it('切走任务再切回来，聊天内容还在', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await taskByGoal('安排周报');
        expect(screen.getAllByTestId('bubao-user').length).toBe(1);
        // ×是隐藏窗口了；盖子的关闭走 Escape（requestClose 的正式入口）。
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
        await openWorkbench();
        expect(screen.getAllByTestId('bubao-user').length).toBe(1);
        expect(replyText().length).toBeGreaterThan(0);
    });

    // 布宝自己的回话也是模型写的（要点、列表），活窗口里的气泡要和历史
    // 对话框走同一条 Markdown 管线，不能只在归档里才渲染。
    it('活窗口里的助手气泡按 Markdown 渲染，用户气泡保持纯文本', async () => {
        renderDesk();
        await openWorkbench();
        act(() => {
            appendBubaoChatMessage('assistant', '**要点**：\n- 先核对文件\n- 再汇总成表格');
            appendBubaoChatMessage('user', '**这不是 Markdown**');
        });
        const reply = screen.getByTestId('bubao-reply');
        expect(within(reply).getByText('要点').tagName).toBe('STRONG');
        // 列表按结构渲染成圆点行，不是把 "- " 原样摊出来。
        expect(reply.textContent).not.toContain('**');
        expect(reply.textContent).not.toContain('- 先核对文件');
        expect(reply.textContent).toContain('•');
        // 人敲的话不该被当成 Markdown 解析：星号原样留着。
        expect(screen.getByTestId('bubao-user').textContent).toBe('**这不是 Markdown**');
    });

    // 管理类问句：布宝自己数板面回答，不建任务。
    it('answers a management question from the task list instead of opening a task', async () => {
        listTasksMock.mockResolvedValue([
            { id: 'r1', name: '写周报', project_path: 'D:/tasks/r1', active_workflow: { status: 'running' } },
            { id: 'w1', name: '北京天气', project_path: 'D:/tasks/w1', active_workflow: { status: 'pending_review' } },
        ]);
        renderDesk();
        await openWorkbench();
        sendDraft('现在有几个运行中的任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('1 个任务在跑'));
        // 答复要点名在跑的那一件事，不能只报一个数。
        expect(screen.getByTestId('bubao-reply').textContent).toContain('写周报');
        // 问件数不建任务，也不把问句交给改写模型。
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(bubaoComposeReplyMock).not.toHaveBeenCalled();
        // 板面上也不留一条名字是问句的垃圾行。
        expect(screen.queryAllByTestId('bubao-task')).toHaveLength(0);
    });

    it('模型先判一次意图：它读出的那一类说了算', async () => {
        listTasksMock.mockResolvedValue([
            { id: 'r1', name: '写周报', project_path: 'D:/tasks/r1', active_workflow: { status: 'running' } },
            { id: 'w1', name: '北京天气', project_path: 'D:/tasks/w1', active_workflow: { status: 'pending_review' } },
        ]);
        // 模型读出「天气」这一类 —— 答复就该是这一类，不是板面总数。
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({ used: true, facet: 'total', topic: '天气', negated: false });
        renderDesk();
        await openWorkbench();
        sendDraft('现在有几个任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('北京天气'));
        expect(screen.getByTestId('bubao-reply').textContent).toContain('跟「天气」对得上的任务');
        // 模型是被问过的，问题是用户那一句。
        expect(bubaoAnalyzeBoardIntentMock).toHaveBeenCalled();
        const asked = bubaoAnalyzeBoardIntentMock.mock.calls[0][0] as { text?: string };
        expect(asked.text).toContain('现在有几个任务');
    });
    it('模型看着板面挑出哪几件属于那一类：名字里没有那个词的活也算', async () => {
        // 「有几个编程任务?」：板面上是「开发一个贪吃蛇游戏，c++」—— 名字里
        // 没有「编程」，按字面认一件都认不出。模型看着清单挑出来的那几件
        // 才是答案（件数仍然是本机数出来的）。
        listTasksMock.mockResolvedValue([
            { id: 's1', name: '开发一个贪吃蛇游戏，c++', project_path: 'D:/tasks/s1', active_workflow: { status: 'completed' } },
            { id: 'w1', name: '北京天气', project_path: 'D:/tasks/w1', active_workflow: { status: 'pending_review' } },
        ]);
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({
            used: true,
            facet: 'total',
            topic: '编程',
            negated: false,
            matched: ['开发一个贪吃蛇游戏，c++'],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('有几个编程任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('开发一个贪吃蛇游戏'));
        expect(screen.getByTestId('bubao-reply').textContent).toContain('跟「编程」对得上的任务');
        // 模型是**看着板面**问的：板面的行名都发过去了。
        const asked = bubaoAnalyzeBoardIntentMock.mock.calls[0][0] as { rows?: string[] };
        expect(asked.rows).toContain('开发一个贪吃蛇游戏，c++');
    });
    it('模型漏看的那几件照旧算数：数字不许比模型不参与时更小', async () => {
        // 模型只挑了贪吃蛇那一件 ——「编程规范检查」按字面就属于「编程」，
        // 它漏看了不能因此少报（板上明摆着的活）。
        listTasksMock.mockResolvedValue([
            { id: 's1', name: '开发一个贪吃蛇游戏，c++', project_path: 'D:/tasks/s1', active_workflow: { status: 'completed' } },
            { id: 's2', name: '编程规范检查', project_path: 'D:/tasks/s2', active_workflow: { status: 'completed' } },
        ]);
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({
            used: true,
            facet: 'total',
            topic: '编程',
            negated: false,
            matched: ['开发一个贪吃蛇游戏，c++'],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('有几个编程任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('开发一个贪吃蛇游戏'));
        const reply = screen.getByTestId('bubao-reply').textContent || '';
        // 两件都在：模型挑的那一件 + 宿主按字面认到的那一件。
        expect(reply).toContain('编程规范检查');
        expect(reply).toContain('跟「编程」对得上的任务现在一共有 2 个');
    });
    it('模型读成另一类、收窄了同一类：宿主认出的那几件照旧算数', async () => {
        // 用户问「开发任务」，模型读成「编程」并只挑了两件 —— 它挑的那两件
        // 在宿主按字面认出的那几件里：两类讲的是同一件事。宿主认出的那几件
        // 照旧算数，同一类里数字不许比模型不参与时更小。
        listTasksMock.mockResolvedValue([
            { id: 'd1', name: '开发一个贪吃蛇游戏', project_path: 'D:/tasks/d1', active_workflow: { status: 'completed' } },
            { id: 'd2', name: '开发一个俄罗斯方块', project_path: 'D:/tasks/d2', active_workflow: { status: 'completed' } },
            { id: 'd3', name: '开发文档整理', project_path: 'D:/tasks/d3', active_workflow: { status: 'completed' } },
        ]);
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({
            used: true,
            facet: 'total',
            topic: '编程',
            negated: false,
            matched: ['开发一个贪吃蛇游戏', '开发一个俄罗斯方块'],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('有几个开发任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('开发文档整理'));
        const reply = screen.getByTestId('bubao-reply').textContent || '';
        expect(reply).toContain('跟「编程」对得上的任务现在一共有 3 个');
    });
    it('清单问句问状态面（「有没有出异常的任务？」）：按状态面回答，不把残留词当话题乱匹', async () => {
        listTasksMock.mockResolvedValue([
            { id: 'r1', name: '封装跨平台SDK并端到端测试', project_path: 'D:/tasks/r1', active_workflow: { status: 'running' } },
            { id: 'c1', name: '检查确认本机的NPU有没有被用于嵌入模型推理', project_path: 'D:/tasks/c1', active_workflow: { status: 'completed' } },
        ]);
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({
            used: true,
            facet: 'flagged',
            topic: '',
            negated: false,
            matched: [],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('有没有出异常的任务？');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('现在没有状态不对的任务'));
        const reply = screen.getByTestId('bubao-reply').textContent || '';
        expect(reply).toContain('1 个在跑');
        expect(reply).not.toContain('没有出异常');
        expect(reply).not.toContain('NPU');
    });
    it('清单问句带宿主未识别的状态词（「有没有卡死的任务？」）：模型用 facet 收窄后不再复活残留话题', async () => {
        listTasksMock.mockResolvedValue([
            { id: 'f1', name: '导出季度报表', project_path: 'D:/tasks/f1', active_workflow: { status: 'failed' } },
            { id: 'c1', name: '卡死复现记录', project_path: 'D:/tasks/c1', active_workflow: { status: 'completed' } },
        ]);
        bubaoAnalyzeBoardIntentMock.mockResolvedValue({
            used: true,
            facet: 'flagged',
            topic: '',
            negated: false,
            matched: [],
        });
        renderDesk();
        await openWorkbench();
        sendDraft('有没有卡死的任务？');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('导出季度报表'));
        const reply = screen.getByTestId('bubao-reply').textContent || '';
        expect(reply).toContain('1 个任务状态不对');
        expect(reply).not.toContain('卡死复现记录');
    });
    it('清单问句问运行中（「有哪些任务在运行？」）：只答进行中的那几件', async () => {
        listTasksMock.mockResolvedValue([
            { id: 'r1', name: '封装跨平台SDK并端到端测试', project_path: 'D:/tasks/r1', active_workflow: { status: 'running' } },
            { id: 'c1', name: '北京天气', project_path: 'D:/tasks/c1', active_workflow: { status: 'completed' } },
        ]);
        renderDesk();
        await openWorkbench();
        sendDraft('有哪些任务在运行？');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('封装跨平台SDK并端到端测试'));
        const reply = screen.getByTestId('bubao-reply').textContent || '';
        expect(reply).toContain('1 个任务在跑');
        expect(reply).not.toContain('北京天气');
    });
    it('任务清单读不到时说实话，不报一个假数', async () => {
        listTasksMock.mockRejectedValue(new Error('store not ready'));
        renderDesk();
        await openWorkbench();
        sendDraft('现在有几个运行中的任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('读不到任务列表'));
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    // 等结果的时候不落套话：屏幕上只有一个「在工作中」的动态指示，
    // 答复到了才把那条气泡换成答复。
    it('件数问句在等结果时只有工作指示，不落「我数一下板面上有几件在跑」', async () => {
        listTasksMock.mockResolvedValue([
            { id: 'r1', name: '写周报', project_path: 'D:/tasks/r1', active_workflow: { status: 'running' } },
        ]);
        // 意图模型还没回：这一轮就停在等结果那一步。
        let resolveIntent: (value: Record<string, unknown>) => void = () => {};
        bubaoAnalyzeBoardIntentMock.mockImplementation(() => new Promise((resolve) => {
            resolveIntent = resolve;
        }));
        renderDesk();
        await openWorkbench();
        sendDraft('现在有几个运行中的任务?');
        await waitFor(() => expect(screen.getByTestId('bubao-working')).toBeTruthy());
        // 读屏也念得出来：这是一个状态区，不是静悄悄的小点。
        expect(screen.getByTestId('bubao-working').getAttribute('role')).toBe('status');
        // 等结果的时候没有一句话落在屏幕上。
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
        expect(document.body.textContent || '').not.toContain('我数一下板面上有几件在跑');
        // 答案到了，那条气泡才变成答复。
        await act(async () => {
            resolveIntent({ used: false, facet: 'total', topic: '', negated: false });
        });
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('1 个任务在跑'));
        expect(screen.queryByTestId('bubao-working')).toBeNull();
    });

    it('「这个事呢？」在等结果时也是工作指示，不先说「我看看它」', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('开发一个游戏');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-project-path', 'D:/work/tasks/made'));
        // 任务视图还没读回来：这一轮就停在等结果那一步。
        let resolveStatus: (value: Record<string, unknown>) => void = () => {};
        bubaoTaskStatusMock.mockImplementation(() => new Promise((resolve) => {
            resolveStatus = resolve;
        }));
        sendDraft('这个事呢?');
        await waitFor(() => expect(screen.getByTestId('bubao-working')).toBeTruthy());
        expect(document.body.textContent || '').not.toContain('我看看它到哪一步了');
        await act(async () => {
            resolveStatus({ status: 'running', text: '正在改编译错误', round: 2 });
        });
        await waitFor(() => expect(replyText()).toContain('正在改编译错误'));
        expect(screen.queryByTestId('bubao-working')).toBeNull();
    });

    it('超过活窗口的历史自动归档，横条打开分页的历史对话框', async () => {
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await taskByGoal('安排周报');
        act(() => {
            for (let i = 0; i < 20; i++) appendBubaoChatMessage('assistant', `填充 ${i}`);
            appendBubaoChatMessage('assistant', '**加粗**说明');
            for (let i = 20; i < 90; i++) appendBubaoChatMessage('assistant', `填充 ${i}`);
        });
        const banner = screen.getByTestId('bubao-history-banner');
        expect(banner.textContent).toContain('查看历史消息');
        fireEvent.click(banner);
        const dialog = screen.getByTestId('bubao-history-dialog');
        // 归档 53 条（93 − 40），第一页只渲染 24 条。
        let rows = within(dialog).getAllByTestId('bubao-history-row');
        expect(rows.length).toBe(24);
        // 助手行走 MessageContentRenderer 的 Markdown 管线。
        expect(within(dialog).getAllByText('加粗').some((node) => node.tagName === 'STRONG')).toBe(true);
        fireEvent.click(within(dialog).getByTestId('bubao-history-more'));
        rows = within(dialog).getAllByTestId('bubao-history-row');
        expect(rows.length).toBe(48);
        fireEvent.click(within(dialog).getByTestId('bubao-history-more'));
        rows = within(dialog).getAllByTestId('bubao-history-row');
        expect(rows.length).toBe(53);
        expect(within(dialog).queryByTestId('bubao-history-more')).toBeNull();
        fireEvent.click(within(dialog).getByTestId('bubao-history-close'));
        expect(screen.queryByTestId('bubao-history-dialog')).toBeNull();
    });

    it('Escape 关掉历史对话框，盖子留着', async () => {
        renderDesk();
        await openWorkbench();
        act(() => {
            for (let i = 0; i < 50; i++) appendBubaoChatMessage('assistant', `填充 ${i}`);
        });
        fireEvent.click(screen.getByTestId('bubao-history-banner'));
        const dialog = screen.getByTestId('bubao-history-dialog');
        fireEvent.keyDown(dialog, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-history-dialog')).toBeNull();
        expect(screen.queryByTestId('bubao-cover')).not.toBeNull();
    });

    // 布宝用自己的模型改写措辞：事实是宿主算好的，模型只换说法。
    it('lets the bound model reword the reply, and keeps the host wording when the model says nothing', async () => {
        bubaoComposeReplyMock.mockResolvedValueOnce({
            reply: '贪吃蛇交给任务了 —— 它自己写、自己跑一遍，有问题自己改。',
            source: 'model',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('开发一个 c++ 的贪吃蛇游戏');
        // 宿主那句先落屏，模型的话到了才换上去。
        expect(screen.getByTestId('bubao-reply').textContent).toContain('任务');
        await waitFor(() => expect(screen.getByTestId('bubao-reply').textContent).toContain('贪吃蛇交给任务了'));
        expect(bubaoComposeReplyMock).toHaveBeenCalledTimes(1);
        const request = bubaoComposeReplyMock.mock.calls[0][0] as Record<string, unknown>;
        expect(String(request.goal || '')).toContain('贪吃蛇');
        expect(request.confirm).toBe(false);
        // 模型的话也是任务口径，不说「事项」。
        expect(screen.getByTestId('bubao-reply').textContent).not.toContain('事项');
    });

    // P1-3：摘要与最近原文只随协调者改写请求发送（会话记忆，不是事实源）。
    it('sends the chat digest and recent raw lines to the coordinator reply call', async () => {
        const updateDigest = vi.fn(async () => ({
            session_id: 'current',
            from_id: 1,
            to_id: 2,
            rev: 1,
            sections: { decisions: ['周报定在周五下午'], preferences: [], open_questions: [], files: [], task_names: [] },
        }));
        setBubaoChatPersistBridgeForTests({
            load: async () => ({ messages: [], archived: [], spokenKeys: [], cleared: true, lastSeq: 0 }),
            save: async () => {},
            rotate: async () => ({ session_id: '', archived: false }),
            getDigest: async () => null,
            updateDigest,
            resumeDigest: async () => null,
        });
        renderDesk();
        await openWorkbench();
        act(() => {
            appendBubaoChatMessage('user', '以后周报都放周五下午');
            appendBubaoChatMessage('assistant', '记住了，周报放周五下午');
        });
        await flushBubaoChatDigestNow();
        await waitFor(() => expect(updateDigest).toHaveBeenCalled());
        sendDraft('开发一个 c++ 的贪吃蛇游戏');
        await waitFor(() => expect(bubaoComposeReplyMock).toHaveBeenCalled());
        const request = bubaoComposeReplyMock.mock.calls[0][0] as Record<string, unknown>;
        expect((request.digest as { sections?: { decisions?: string[] } } | undefined)?.sections?.decisions).toContain('周报定在周五下午');
        expect(Array.isArray(request.recent_chat)).toBe(true);
        expect((request.recent_chat as string[]).join('\n')).toContain('以后周报都放周五下午');
    });

    // 跑完的结果必须看得见：汇报气泡停在折叠线以下，等于没送到。
    // 「贴底」要在内容变高之前判断 —— 汇报气泡有卡片高度，渲染完再量，
    // 一直贴着底的读者会被误判成「自己上翻过」。
    describe('布宝工作台：跑完的结果别停在折叠线以下', () => {
        const reportFor = (over: Partial<StewardReport> = {}): StewardReport => ({
            projectPath: 'D:/work/tasks/made',
            name: '安排周报',
            reason: 'completed',
            mcpStatus: 'completed',
            text: '全部做完了',
            runId: 'run-scroll',
            at: Date.now(),
            key: '',
            ...over,
        });

        /** 给日志容器一套可量的几何：视口 300 高，内容 scrollHeight 高。 */
        function fakeLogGeometry(log: HTMLElement) {
            let scrollHeight = 900;
            Object.defineProperty(log, 'scrollHeight', { configurable: true, get: () => scrollHeight });
            Object.defineProperty(log, 'clientHeight', { configurable: true, get: () => 300 });
            return { grow: (next: number) => { scrollHeight = next; } };
        }

        it('新汇报到了就把视口带到最下面那条', async () => {
            renderDesk();
            await openWorkbench();
            const log = document.querySelector('.bubao-chat__log') as HTMLElement;
            const geometry = fakeLogGeometry(log);
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            await settleTurn();
            expect(log.scrollTop).toBe(900);
            // 汇报气泡有卡片高度：内容长高，视口还停在原来那条上。
            geometry.grow(1400);
            act(() => {
                applyStewardReport(reportFor({
                    conclusion: '周报已经写好',
                    attachments: [{ name: 'report.docx', path: 'D:/out/report.docx' }],
                }));
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            // 一直贴着底的读者必须被带到最下面，否则结果停在折叠线以下。
            expect(log.scrollTop).toBe(1400);
        });

        it('汇报分两次到（先状态，后结论和产出物），视口两次都跟到底', async () => {
            renderDesk();
            await openWorkbench();
            const log = document.querySelector('.bubao-chat__log') as HTMLElement;
            const geometry = fakeLogGeometry(log);
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            await settleTurn();
            // 先到的是状态那一句。
            act(() => {
                applyStewardReport(reportFor({ text: '已完成' }));
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            expect(log.scrollTop).toBe(900);
            // 后到的是富汇报：结论、完整回答、产出物都补进同一个气泡，卡片更高。
            geometry.grow(1400);
            act(() => {
                applyStewardReport(reportFor({
                    text: '已完成 **北京天气 PDF**，附件已发送。',
                    conclusion: '北京天气报告已经整理成 PDF 并发给你。',
                    attachments: [{ name: 'beijing_weather.pdf', path: 'D:/out/beijing_weather.pdf' }],
                }));
            });
            await waitFor(() => expect(screen.getByTestId('bubao-report-conclusion').textContent).toContain('北京天气报告'));
            // 卡片长高了，视口还得跟到底 —— 结果不许停在折叠线以下。
            expect(log.scrollTop).toBe(1400);
        });

        it('活窗口塞满以后，新来的汇报照样要提示（不能按条数数）', async () => {
            renderDesk();
            await openWorkbench();
            const log = document.querySelector('.bubao-chat__log') as HTMLElement;
            const geometry = fakeLogGeometry(log);
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            await settleTurn();
            // 活窗口只留 40 条：塞满以后条数不再涨（旧的滚进归档）。
            act(() => {
                for (let index = 0; index < 45; index += 1) appendBubaoChatMessage('assistant', `填充 ${index}`);
            });
            await waitFor(() => expect(getBubaoChatMessages().length).toBe(BUBAO_CHAT_HOT_MESSAGES));
            geometry.grow(1400);
            log.scrollTop = 0;
            fireEvent.scroll(log);
            act(() => {
                applyStewardReport(reportFor({ conclusion: '周报已经写好' }));
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            expect(log.scrollTop).toBe(0);
            // 条数没涨（旧的滚进归档），按 id 数才数得到这条新汇报。
            expect(screen.getByTestId('bubao-chat-jump-latest').textContent).toContain('1');
        });

        it('下面那条变长了（富汇报补了结论），角标说「有更新的内容」，不谎称新消息', async () => {
            renderDesk();
            await openWorkbench();
            const log = document.querySelector('.bubao-chat__log') as HTMLElement;
            const geometry = fakeLogGeometry(log);
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            await settleTurn();
            // 先到的是状态那一句，读者在底部，跟着走。
            act(() => {
                applyStewardReport(reportFor({ text: '已完成' }));
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            // 读者往上翻看历史。
            geometry.grow(1400);
            log.scrollTop = 0;
            fireEvent.scroll(log);
            // 富汇报补上结论和产出物：气泡数没变，那条内容变长了。
            act(() => {
                applyStewardReport(reportFor({
                    text: '已完成 **北京天气 PDF**，附件已发送。',
                    conclusion: '北京天气报告已经整理成 PDF 并发给你。',
                    attachments: [{ name: 'beijing_weather.pdf', path: 'D:/out/beijing_weather.pdf' }],
                }));
            });
            await waitFor(() => expect(screen.getByTestId('bubao-report-conclusion').textContent).toContain('北京天气报告'));
            expect(log.scrollTop).toBe(0);
            const jump = screen.getByTestId('bubao-chat-jump-latest');
            expect(jump.textContent).toContain('更新的内容');
            // 不是新气泡，就别谎称新消息。
            expect(jump.textContent).not.toContain('条新消息');
        });

        it('读者自己滚上去看历史时，留一个「下面还有 N 条」的口子', async () => {
            renderDesk();
            await openWorkbench();
            const log = document.querySelector('.bubao-chat__log') as HTMLElement;
            const geometry = fakeLogGeometry(log);
            sendDraft('安排周报');
            await taskByGoal('安排周报');
            await settleTurn();
            geometry.grow(1400);
            // 读者往上翻：滚到顶。
            log.scrollTop = 0;
            fireEvent.scroll(log);
            act(() => {
                applyStewardReport(reportFor({ conclusion: '周报已经写好' }));
            });
            await waitFor(() => expect(screen.getAllByTestId('bubao-report').length).toBe(1));
            // 不抢他的视口，但下面有东西这件事得看得见。
            expect(log.scrollTop).toBe(0);
            const jump = screen.getByTestId('bubao-chat-jump-latest');
            expect(jump.textContent).toContain('1');
            fireEvent.click(jump);
            expect(log.scrollTop).toBe(1400);
            await waitFor(() => expect(screen.queryByTestId('bubao-chat-jump-latest')).toBeNull());
        });
    });

    describe('routes by attachment and target', () => {
        it('feeds recognized attachment text into routing and the task prompt', async () => {
            const path = 'D:\\materials\\shot.png';
            selectAIAssistantFilesMock.mockResolvedValueOnce([path]);
            bubaoInspectFilesMock.mockResolvedValueOnce([{
                name: 'shot.png', path, kind: 'image', text: '报错：登录空指针', recognized: true,
            }]);
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({ place: 'local', mode: 'coding', confidence: 0.9 });
            renderDesk();
            await openWorkbench();
            fireEvent.click(screen.getByTestId('bubao-file'));
            await waitFor(() => expect(screen.getByTestId('bubao-attachment')).toHaveAttribute('data-recognized', 'true'));
            sendDraft('修一下这个报错');
            await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
            const inspectRequest = bubaoInspectFilesMock.mock.calls[0][0] as { files?: Array<{ path?: string }> };
            expect(inspectRequest.files?.[0]?.path).toBe(path);
            const routeRequest = bubaoAnalyzeIntentMock.mock.calls[0][0] as { files?: Array<{ text?: string }>; host_mode?: string };
            expect(routeRequest.files?.[0]?.text).toContain('登录空指针');
            expect(routeRequest.host_mode).toBe('chat');
            const create = bubaoCreateTaskMock.mock.calls[0] as unknown[];
            expect(create[2]).toBe('coding_dev');
            expect(String(create[1] || '')).toContain('登录空指针');
        });

        it('routes a cloud task through the confirmation and reuses the named agent', async () => {
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'cloud', mode: 'chat', cloud_agent_id: 'cag_1', cloud_agent_name: '云A', confidence: 0.9,
            });
            renderDesk();
            await openWorkbench();
            sendDraft('在云端整理周报');
            const dialog = await screen.findByRole('dialog');
            expect(dialog.textContent).toContain('云A');
            // The agent's name is its first task; the operator must read this
            // as a NEW task on that agent, not as appending to the old one.
            expect(dialog.textContent).toContain('新建一个任务');
            expect(replyText()).toContain('新建一个任务');
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            fireEvent.click(screen.getByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalledTimes(1));
            const request = bubaoCreateRoutedTaskMock.mock.calls[0][0] as Record<string, unknown>;
            expect(request.location).toBe('cloud');
            expect(request.cloud_agent_id).toBe('cag_1');
            expect(request.grant_id).toBe('');
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        });

        it('creates a new cloud agent when the operator did not name one', async () => {
            // 2026-12-07 incident: 「在云端开发一个c++贪吃蛇游戏」 was sent into
            // the running 「北京天气，生成pdf」 agent. The host no longer picks an
            // existing instance on its own, so the confirm offers a new agent.
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({ place: 'cloud', mode: 'coding', confidence: 0.9 });
            bubaoCreateRoutedTaskMock.mockResolvedValueOnce({
                project_path: 'cloud-agent/cag_new/task_1', status: 'running', name: '贪吃蛇', task_id: 'task_1',
            });
            renderDesk();
            await openWorkbench();
            sendDraft('在云端开发一个 c++ 贪吃蛇游戏');
            const dialog = await screen.findByRole('dialog');
            expect(dialog.textContent).toContain('新建一个 Agent');
            expect(dialog.textContent).not.toContain('北京天气');
            fireEvent.click(screen.getByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalledTimes(1));
            const request = bubaoCreateRoutedTaskMock.mock.calls[0][0] as Record<string, unknown>;
            expect(request.location).toBe('cloud');
            expect(request.cloud_agent_id).toBe('');
        });

        it('never names a cloud agent the dispatch will not reuse', () => {
            // A route that carries only a name (no id) must not put that name
            // in the confirmation: the dispatch would create a new agent.
            const plan = planStewardTurn('做一份周报', [], [], 'zh-Hans');
            const next = applyStewardRoute(plan, {
                place: 'cloud',
                mode: 'chat',
                cloud_agent_name: '北京天气，生成pdf',
            }, 'zh-Hans');
            expect(next.cloudAgentId).toBe('');
            expect(next.cloudAgentName).toBe('');
            expect(next.confirmQuestion).toContain('新建一个 Agent');
            expect(next.reply).toContain('新建一个');
            expect(next.reply).not.toContain('北京天气');
        });

        it('asks which MBot when the operator did not name one, then dispatches to the answer', async () => {
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'mbot',
                mbot_action: 'ask',
                question: 'mbot_choose',
                mbot_candidates: [{ id: 'b1', name: '小助' }],
                mbot_total: 1,
            });
            renderDesk();
            await openWorkbench();
            sendDraft('让 MBot 整理周报');
            await waitFor(() => expect(replyText()).toContain('要交给哪个 MBot'));
            expect(replyText()).toContain('小助');
            expect(bubaoRunMBotTaskMock).not.toHaveBeenCalled();
            expect(screen.queryByTestId('bubao-task')).toBeNull();
            sendDraft('小助');
            await waitFor(() => expect(bubaoRunMBotTaskMock).toHaveBeenCalledTimes(1));
            const request = bubaoRunMBotTaskMock.mock.calls[0][0] as Record<string, unknown>;
            expect(request.bot_id).toBe('b1');
            expect(request.bot_name).toBe('小助');
            expect(request.create).toBe(false);
            expect(String(request.text || '')).toContain('让 MBot 整理周报');
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            // The answer consumed the question. A later message that happens
            // to name the bot must be a new request, not a second dispatch.
            sendDraft('小助 帮我整理周报');
            await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
            expect(bubaoRunMBotTaskMock).toHaveBeenCalledTimes(1);
        });

        it('confirms a new MBot before creating and dispatching it', async () => {
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'mbot', mbot_action: 'create', mbot_name: '小助', confidence: 0.9,
            });
            renderDesk();
            await openWorkbench();
            sendDraft('创建一个 MBot 小助');
            const dialog = await screen.findByRole('dialog');
            expect(dialog.textContent).toContain('新建一个 MBot「小助」');
            expect(bubaoRunMBotTaskMock).not.toHaveBeenCalled();
            fireEvent.click(screen.getByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoRunMBotTaskMock).toHaveBeenCalledTimes(1));
            const request = bubaoRunMBotTaskMock.mock.calls[0][0] as Record<string, unknown>;
            expect(request.create).toBe(true);
            expect(request.name).toBe('小助');
            expect(request.bot_id).toBe('');
        });

        it('settles the board row and reports the MBot result event', async () => {
            const captured: Record<string, (...args: unknown[]) => void> = {};
            eventsOnMock.mockImplementation((...args: unknown[]) => {
                const [name, cb] = args;
                if (typeof name === 'string' && typeof cb === 'function') {
                    captured[name] = cb as (...args: unknown[]) => void;
                }
                return vi.fn();
            });
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'mbot', mbot_action: 'reuse', mbot_id: 'b1', mbot_name: '小助', confidence: 0.9,
            });
            renderDesk();
            await openWorkbench();
            sendDraft('让 MBot 整理周报');
            await waitFor(() => expect(bubaoRunMBotTaskMock).toHaveBeenCalledTimes(1));
            expect(typeof captured['ai-assistant-response']).toBe('function');
            await waitFor(() => expect(stewardTaskByMBotRequest('desktop-bot-bubao-test')).toBeTruthy());
            await taskByGoal('让 MBot 整理周报');
            await act(async () => {
                captured['ai-assistant-response']?.({
                    request_id: 'desktop-bot-bubao-test',
                    run_id: 'run-1',
                    send_to_user: '周报整理好了',
                });
            });
            await waitFor(() => expect(stewardTaskByMBotRequest('desktop-bot-bubao-test')?.status).toBe('已完成'));
            await waitFor(() => {
                expect(screen.getAllByTestId('bubao-task').find((node) => node.getAttribute('data-goal') === '让 MBot 整理周报'))
                    .toHaveAttribute('data-status', '已完成');
            });
            const bubble = await screen.findByTestId('bubao-report');
            expect(bubble.textContent).toContain('周报整理好了');
            expect(bubble.textContent).toContain('MBot「小助」');
        });
        it('sends picked attachments with a cloud task and reports an upload warning', async () => {
            const path = 'D:\\materials\\brief.pdf';
            selectAIAssistantFilesMock.mockResolvedValueOnce([path]);
            bubaoInspectFilesMock.mockResolvedValueOnce([{
                name: 'brief.pdf', path, kind: 'document', text: '正文', recognized: true,
            }]);
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'cloud', mode: 'chat', cloud_agent_id: 'cag_1', cloud_agent_name: '云A', confidence: 0.9,
            });
            bubaoCreateRoutedTaskMock.mockResolvedValueOnce({
                project_path: 'cloud-agent/cag_1/task_1',
                status: 'running',
                name: '整理',
                task_id: 'task_1',
                warning: 'brief.pdf：上传失败',
            });
            renderDesk();
            await openWorkbench();
            fireEvent.click(screen.getByTestId('bubao-file'));
            await waitFor(() => expect(screen.getByTestId('bubao-attachment')).toBeTruthy());
            sendDraft('在云端整理这份材料');
            await screen.findByRole('dialog');
            fireEvent.click(screen.getByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoCreateRoutedTaskMock).toHaveBeenCalledTimes(1));
            const request = bubaoCreateRoutedTaskMock.mock.calls[0][0] as Record<string, unknown>;
            expect(request.attachments).toEqual([path]);
            await waitFor(() => expect(replyText()).toContain('有附件没有送过去'));
            expect(replyText()).toContain('brief.pdf');
        });

        it('sends picked attachments to the MBot and reports an upload warning', async () => {
            const path = 'D:\\materials\\brief.pdf';
            selectAIAssistantFilesMock.mockResolvedValueOnce([path]);
            bubaoInspectFilesMock.mockResolvedValueOnce([{
                name: 'brief.pdf', path, kind: 'document', text: '正文', recognized: true,
            }]);
            bubaoAnalyzeIntentMock.mockResolvedValueOnce({
                place: 'mbot', mbot_action: 'reuse', mbot_id: 'b1', mbot_name: '小助', confidence: 0.9,
            });
            bubaoRunMBotTaskMock.mockResolvedValueOnce({
                bot_id: 'b1',
                bot_name: '小助',
                request_id: 'desktop-bot-bubao-test',
                warning: 'brief.pdf：上传失败',
            });
            renderDesk();
            await openWorkbench();
            fireEvent.click(screen.getByTestId('bubao-file'));
            await waitFor(() => expect(screen.getByTestId('bubao-attachment')).toBeTruthy());
            sendDraft('让 MBot 整理这份材料');
            await waitFor(() => expect(bubaoRunMBotTaskMock).toHaveBeenCalledTimes(1));
            const request = bubaoRunMBotTaskMock.mock.calls[0][0] as Record<string, unknown>;
            expect(request.attachments).toEqual([path]);
            await waitFor(() => expect(replyText()).toContain('有附件没有送过去'));
            expect(replyText()).toContain('brief.pdf');
        });
    });

    describe('keeps a confirmation turn in the host wording and never sends it to the model', () => {
        it('keeps a confirmation turn in the host wording and never sends it to the model', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('删除这项任务');
            await waitFor(() => expect(screen.getByRole('dialog')).toBeTruthy());
            expect(bubaoComposeReplyMock).not.toHaveBeenCalled();
            const card = screen.getByRole('dialog').querySelector('.bubao-confirm__card');
            expect(card?.textContent).toContain('删除');
            expect(card?.textContent).toContain('任务');
            expect(card?.textContent).not.toContain('事项');
        });
    });

    describe('输入区历史召回（↑/↓）', () => {
        async function pressArrow(key: 'ArrowUp' | 'ArrowDown', times = 1) {
            const draft = screen.getByTestId('bubao-draft');
            for (let i = 0; i < times; i++) {
                await act(async () => {
                    fireEvent.keyDown(draft, { key });
                });
            }
            return draft;
        }

        function sendSpinner(): Element | null {
            return screen.getByTestId('bubao-send').querySelector('.bubao-send-spinner');
        }

        // 一轮真正跑完：任务行落板 + 发送钮的 working spinner 消失。之后的
        // 第二次发送才不会被 busyRef/working 挡掉。
        async function waitTurnDone(goal: string) {
            await taskByGoal(goal);
            await waitFor(() => expect(sendSpinner()).toBeNull());
        }

        it('空输入框 ↑ 召回最新用户原话，↑↓ 行走，到底 ↓ 放回走前草稿', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('整理周报');
            await waitTurnDone('整理周报');
            sendDraft('再跑一遍冒烟');
            await waitTurnDone('再跑一遍冒烟');

            expect(await pressArrow('ArrowUp')).toHaveValue('再跑一遍冒烟');
            expect(await pressArrow('ArrowUp')).toHaveValue('整理周报');
            // 到顶再 ↑ 停在最早一条。
            expect(await pressArrow('ArrowUp')).toHaveValue('整理周报');
            expect(await pressArrow('ArrowDown')).toHaveValue('再跑一遍冒烟');
            expect(await pressArrow('ArrowDown')).toHaveValue('');
        });

        it('Esc 退出历史放回走前草稿，盖子不跟着收；再按一次才是收盖子', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('整理周报');
            await waitTurnDone('整理周报');

            await pressArrow('ArrowUp');
            expect(screen.getByTestId('bubao-draft')).toHaveValue('整理周报');
            fireEvent.keyDown(screen.getByTestId('bubao-draft'), { key: 'Escape' });
            expect(screen.getByTestId('bubao-draft')).toHaveValue('');
            // 退出历史的 Esc 不收盖子：textarea 置 historyEscapeRef，document
            // 级的收盖子监听看到就让路。
            expect(screen.getByTestId('bubao-cover')).toBeTruthy();
            // 不在行走中，Esc 回到标准语义：收盖子。
            fireEvent.keyDown(screen.getByTestId('bubao-draft'), { key: 'Escape' });
            await waitFor(() => expect(screen.queryByTestId('bubao-cover')).toBeNull());
        });

        it('行走时改字按条保留，召回的文本直接发送并入历史', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('第一句');
            await waitTurnDone('第一句');
            sendDraft('第二句');
            await waitTurnDone('第二句');

            expect(await pressArrow('ArrowUp')).toHaveValue('第二句');
            typeDraft('第二句（改）');
            expect(await pressArrow('ArrowUp')).toHaveValue('第一句');
            expect(await pressArrow('ArrowDown')).toHaveValue('第二句（改）');
            fireEvent.click(screen.getByTestId('bubao-send'));
            await waitFor(() => {
                const users = screen.getAllByTestId('bubao-user');
                expect(users[users.length - 1]?.textContent).toBe('第二句（改）');
            });
            expect(await pressArrow('ArrowUp')).toHaveValue('第二句（改）');
        });

        it('带附件的行连附件一起召回，无附件的行把 chips 替换为空', async () => {
            selectAIAssistantFilesMock.mockResolvedValue(['D:/docs/周报.xlsx']);
            renderDesk();
            await openWorkbench();
            fireEvent.click(screen.getByTestId('bubao-file'));
            await waitFor(() => expect(screen.getByTestId('bubao-attachment')).toBeTruthy());
            sendDraft('按这个表整理');
            await waitTurnDone('按这个表整理');
            sendDraft('纯文字的一句');
            await waitTurnDone('纯文字的一句');

            expect(await pressArrow('ArrowUp')).toHaveValue('纯文字的一句');
            expect(screen.queryByTestId('bubao-attachment')).toBeNull();
            expect(await pressArrow('ArrowUp')).toHaveValue('按这个表整理');
            expect(screen.getByTestId('bubao-attachment')).toBeTruthy();
        });

        it('清屏之后无可召回；纯附件发送不落空用户气泡，也不进行走列表', async () => {
            selectAIAssistantFilesMock.mockResolvedValue(['D:/docs/brief.pdf']);
            renderDesk();
            await openWorkbench();
            sendDraft('要被清掉的话');
            await waitTurnDone('要被清掉的话');
            fireEvent.click(screen.getByTestId('bubao-clear'));
            expect(await pressArrow('ArrowUp')).toHaveValue('');

            // 纯附件发送（文本为空）：不再落空文本用户气泡 —— 应答自己点名
            // 附件，主面板与归档对话框都不会出现空行；↑ 仍然无事发生。
            fireEvent.click(screen.getByTestId('bubao-file'));
            await waitFor(() => expect(screen.getByTestId('bubao-attachment')).toBeTruthy());
            fireEvent.click(screen.getByTestId('bubao-send'));
            await waitFor(() => expect(sendSpinner()).toBeNull());
            expect(screen.queryByTestId('bubao-user')).toBeNull();
            await waitFor(() => expect(replyText()).toContain('brief.pdf'));
            expect(await pressArrow('ArrowUp')).toHaveValue('');
        });

        it('启动清屏之后，上一场的用户行不再召回', async () => {
            // 启动清屏（bubaoChat.ts）不把存档装回界面：上一场的请求不在
            // 活窗口里，↑ 也就召不回它 —— 召回源与屏幕上看到的是同一份。
            loadBubaoChatStateMock.mockResolvedValue({
                messages: [{ role: 'user', text: '上一场对话里的请求', id: 1 }],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 1,
            });
            renderDesk();
            await openWorkbench();
            await waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
            // 界面上没有上一场的气泡，↑ 也是空的。
            expect(screen.queryByTestId('bubao-user')).toBeNull();
            expect(await pressArrow('ArrowUp')).toHaveValue('');
        });
    });

    describe('布宝能接什么', () => {
        // 输入区保持干净：连接器清单不摆出来（装没装都不摆）——
        // 连接器只在聊天里被点名时才提（下面两条钉住这个）。
        it('输入区不摆连接器清单', async () => {
            bubaoConnectorsMock.mockResolvedValue([
                { id: 'jd', name: '京东 MCP', source: 'market', health: 'healthy' },
                { id: 'fs', name: '飞书连接器', source: 'local', health: 'healthy' },
            ]);
            renderDesk();
            await openWorkbench();
            await waitFor(() => expect(bubaoConnectorsMock).toHaveBeenCalled());
            expect(screen.queryByTestId('bubao-connectors')).toBeNull();
        });

        it('一个都没装的时候输入区也不说这件事', async () => {
            bubaoConnectorsMock.mockResolvedValue([]);
            renderDesk();
            await openWorkbench();
            await waitFor(() => expect(bubaoConnectorsMock).toHaveBeenCalled());
            expect(screen.queryByTestId('bubao-connectors')).toBeNull();
            expect(screen.queryByText('还没装连接器 —— 布宝只能用通用工具做。')).toBeNull();
        });

        it('用户点了名，布宝就把能接的那个点出来', async () => {
            bubaoConnectorsMock.mockResolvedValue([
                { id: 'jd', name: '京东 MCP', source: 'market', health: 'healthy' },
            ]);
            renderDesk();
            await openWorkbench();
            sendDraft('查一下京东价格');
            await waitFor(() => expect(replyText()).toContain('京东 MCP'));
        });

        it('「每天给我汇总一次」排到默认时段，汇总的交待说的是真实状态', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('每天给我汇总一次');
            await waitFor(() => expect(createScheduledTaskMock).toHaveBeenCalledTimes(1));
            const call = createScheduledTaskMock.mock.calls[0] as unknown[];
            expect(call[2]).toBe(8);
            expect(call[3]).toBe(30);
            expect(String(call[1])).toContain('真实状态');
            expect(String(call[1])).toContain('每天给我汇总一次');
        });

        it('用户没点名就不报连接器', async () => {
            bubaoConnectorsMock.mockResolvedValue([
                { id: 'jd', name: '京东 MCP', source: 'market', health: 'healthy' },
            ]);
            renderDesk();
            await openWorkbench();
            sendDraft('写一份周报');
            await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalled());
            expect(replyText()).not.toContain('京东 MCP');
        });

        // 跨任务调度：这一轮冲着家里已有的那几件来的 —— 先调查再判断，
        // 据此的安排摆给操作者看，点头了才派活。
        it('跨任务调度：调查完给出方案，点头了才派活', async () => {
            bubaoDispatchTriggerMock.mockResolvedValue({ arrange: true, focus: ['Q4 规划'] });
            bubaoDispatchPlanMock.mockResolvedValue({
                survey: [{ project_path: 'D:/work/tasks/q4', name: 'Q4 规划', project: 'Q4', status: 'running' }],
                findings: [{ scope: '', note: '两个项目卡在同一个接口上' }],
                new_tasks: [{ name: '抽出公共接口', goal: '抽一个公共模块', project: 'Q4' }],
                adjustments: [],
                source: 'model',
            });
            renderDesk({
                // has_output: false 的行侧边栏看不见 —— 布宝调度也看不见。
                catalog: [{ name: 'Q4 规划', project_path: 'D:/work/tasks/q4', status: 'running', has_output: true }],
            });
            await openWorkbench();
            sendDraft('看看Q4规划还有什么要安排的');
            // 先问过模型这是不是调度回合 —— 问的是模型，不是词表。
            await waitFor(() => expect(bubaoDispatchTriggerMock).toHaveBeenCalled());
            // 确认门摆出来：调查说了什么、要开什么。
            const gate = await screen.findByTestId('bubao-dispatch-plan');
            expect(gate.textContent || '').toContain('两个项目卡在同一个接口上');
            expect(gate.textContent || '').toContain('抽出公共接口');
            // 还没点头就不派活 —— 派活要人过。
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            fireEvent.click(screen.getByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalled());
            const call = bubaoCreateTaskMock.mock.calls[0] as unknown[];
            expect(String(call[0])).toContain('抽出公共接口');
        });

        // 范围那条路认得出来的回合归它：模型不用被问「这是不是调度回合」。
        it('范围优先：范围认得出来的回合不进调度', async () => {
            renderDesk({
                catalog: [
                    { name: '任务一', project_path: 'D:/work/projects/QmStampRegV26/one', status: 'running', has_output: true },
                    { name: '任务二', project_path: 'D:/work/projects/QmStampRegV26/two', status: 'running', has_output: true },
                ],
            });
            // 家里现读的那一份：范围那条路要读得到家里才认得出范围。
            listTasksMock.mockResolvedValue([
                { name: '任务一', project_path: 'D:/work/projects/QmStampRegV26/one', status: 'running', has_output: true },
                { name: '任务二', project_path: 'D:/work/projects/QmStampRegV26/two', status: 'running', has_output: true },
            ]);
            bubaoScopeMatchMock.mockResolvedValue({
                matched: true,
                phrase: 'QmStampRegV26项目的各个任务',
                action: '优化一遍',
                rows: [
                    { name: '任务一', project_path: 'D:/work/projects/QmStampRegV26/one' },
                    { name: '任务二', project_path: 'D:/work/projects/QmStampRegV26/two' },
                ],
            });
            await openWorkbench();
            sendDraft('把QmStampRegV26项目的各个任务都优化一遍');
            // 调度模型判不是调度回合后，交给后端 BubaoScopeMatch 语义认领并摆出确认门。
            await screen.findByTestId('bubao-breakdown-pieces');
            expect(bubaoScopeMatchMock).toHaveBeenCalled();
        });

        // 管理类问句各有各的路：调度不抢，问数就答数。
        it('管理类问句不进调度', async () => {
            renderDesk();
            await openWorkbench();
            sendDraft('现在有几个任务在跑');
            await waitFor(() => expect(listTasksMock).toHaveBeenCalled());
            expect(bubaoDispatchTriggerMock).not.toHaveBeenCalled();
        });

        // 插需求可能被拒（那一轮已经收口）：那一件没送进去，必须明说。
        it('插需求被拒要明说：那一件没送进去', async () => {
            bubaoDispatchTriggerMock.mockResolvedValue({ arrange: true, focus: ['Q4 规划'] });
            bubaoDispatchPlanMock.mockResolvedValue({
                survey: [{ project_path: 'D:/work/tasks/q4', name: 'Q4 规划', label: 'Q4 规划', project: 'Q4', status: 'running' }],
                findings: [],
                new_tasks: [],
                adjustments: [{ task: 'Q4 规划', command: '改成调用公共接口', project_path: 'D:/work/tasks/q4', status: 'running' }],
                source: 'model',
            });
            // 插需求被拒：不报错，只回一句「这一轮收不到新的调整了」。
            bubaoSteerTaskMock.mockResolvedValue({
                project_path: 'D:/work/tasks/q4',
                accepted: false,
                running: false,
                reason: '这一轮已经收不到新的调整了',
            });
            renderDesk({
                catalog: [{ name: 'Q4 规划', project_path: 'D:/work/tasks/q4', status: 'running', has_output: true }],
            });
            await openWorkbench();
            sendDraft('看看Q4规划还有什么要安排的');
            const gate = await screen.findByTestId('bubao-dispatch-plan');
            expect(gate.textContent || '').toContain('Q4 规划');
            fireEvent.click(screen.getByTestId('bubao-confirm'));
            await waitFor(() => expect(bubaoSteerTaskMock).toHaveBeenCalled());
            // 活儿一件没动，就不能说「已调整」。
            await waitFor(() => expect(replyText()).toContain('没送进去'));
            expect(replyText()).toContain('Q4 规划');
        });
    });
});

// 布宝开机给的那张卡：用户画像 + 从画像里挑出来的几件可做的事。
//
// 这一组钉的是产品契约：卡摆在工作台里、每一条都带着依据、点一条就
// 当作交待开出任务、活儿落在建议点名的那个项目里。
describe('布宝开机给的那张画像卡', () => {
    const profileBriefing = (): BubaoProfileBriefing => {
        const briefing = normalizeBubaoProfileBriefing({
            key: 'profile-2026-12-10-abcdef',
            greeting: '这台机器上有 2 个项目，最近在动「天气看板」。',
            profile: {
                project_count: 2,
                projects: [
                    { name: '天气看板', path: 'D:/work/weather', kind: 'coding_dev' },
                    { name: '报表工具', path: 'D:/work/report', kind: 'coding_dev' },
                ],
                focus: 'coding_dev',
                threads: ['go'],
            },
            suggestions: [
                {
                    title: '把「天气看板」的部署说明补齐',
                    why: '它最近在动，但产出还没写清',
                    prompt: '在「天气看板」里补一份部署说明。',
                    project_path: 'D:/work/weather',
                    project_name: '天气看板',
                },
                {
                    title: '给「报表工具」补一份 README',
                    why: '它有产出但没有说明',
                    prompt: '在「报表工具」里整理一份 README。',
                    project_path: 'D:/work/report',
                    project_name: '报表工具',
                },
            ],
        });
        return briefing!;
    };

    beforeEach(() => {
        resetStewardForTests();
        resetBubaoChatForTests();
        resetBubaoInputHistoryForTests();
        resetBubaoUnreadForTests();
        resetBubaoReturnTaskForTests();
        resetBubaoCoverForTests();
        resetBubaoMbotReportsForTests();
        // 这组 describe 在「布宝工作台」外面，走不到那边给 Load 装的实现。
        // 拒绝即「没有存档」：空对象落定会把测试刚写入的画像卡清掉。
        loadBubaoChatStateMock.mockReset();
        loadBubaoChatStateMock.mockRejectedValue(new Error('no bubao chat archive'));
        saveBubaoChatStateMock.mockReset();
        saveBubaoChatStateMock.mockResolvedValue(undefined);
        bubaoCreateTaskMock.mockReset();
        bubaoCreateTaskMock.mockResolvedValue({ project_path: 'D:/work/weather', status: 'running', name: '画像建议' });
        bubaoComposeReplyMock.mockReset();
        bubaoComposeReplyMock.mockResolvedValue('');
        bubaoProfileBriefingMock.mockReset();
        // 宿主挂载时会补拉一次那张卡：读不到不是错。
        bubaoProfileBriefingMock.mockResolvedValue({});
        bubaoProfileSwitchClassMock.mockReset();
        loadConfigMock.mockReset();
        loadConfigMock.mockResolvedValue({});
    });

    it('卡摆在工作台里，每一件都带着依据', async () => {
        renderDesk();
        await openWorkbench();
        act(() => {
            appendBubaoBriefingMessage(profileBriefing());
        });
        const card = screen.getByTestId('bubao-profile-card');
        expect(card.textContent).toContain('天气看板');
        const options = screen.getAllByTestId('bubao-profile-option');
        expect(options).toHaveLength(2);
        expect(options[0].textContent).toContain('把「天气看板」的部署说明补齐');
        // 依据不能少：那是这张卡和一句套话的区别。
        expect(options[0].textContent).toContain('产出还没写清');
    });

    it('刚打开程序：上一场的对话不装回，屏幕上只剩本轮的画像卡', async () => {
        // 启动清屏（bubaoChat.ts）：存档里的上一场对话不装回界面。本轮的
        // 卡由事件送来 —— 用户在界面上看到的只有它，一条旧气泡都没有。
        loadBubaoChatStateMock.mockResolvedValue({
            messages: [
                { role: 'user', text: '上一场的问题', id: 1 },
                { role: 'assistant', text: '上一场的回答', id: 2 },
            ],
            archived: [{ role: 'assistant', text: '更早的一句', id: 3 }],
            spokenKeys: [],
            cleared: false,
            lastSeq: 3,
        });
        const captured: Record<string, (...args: unknown[]) => void> = {};
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            const [name, cb] = args;
            if (typeof name === 'string' && typeof cb === 'function') {
                captured[name] = cb as (...args: unknown[]) => void;
            }
            return vi.fn();
        });
        renderDesk();
        await openWorkbench();
        await waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        // 旧对话不上屏：用户行、布宝回复、历史横条一个都没有。
        expect(screen.queryByTestId('bubao-user')).toBeNull();
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
        expect(screen.queryByTestId('bubao-history-banner')).toBeNull();
        // 本轮的卡由事件送来，是聊天区唯一的内容。
        act(() => {
            captured[EVENT_BUBAO_PROFILE_BRIEFING]?.({ ...profileBriefing() });
        });
        expect(screen.getByTestId('bubao-profile-card')).toBeTruthy();
        expect(screen.queryByTestId('bubao-user')).toBeNull();
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
    });

    it('点一条建议，布宝就把它当交待开出任务，活儿落在那个项目里', async () => {
        renderDesk();
        await openWorkbench();
        act(() => {
            appendBubaoBriefingMessage(profileBriefing());
        });
        fireEvent.click(screen.getAllByTestId('bubao-profile-option')[0]);
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
        const call = bubaoCreateTaskMock.mock.calls[0] as unknown[];
        // 那句话就是交待：原样发给任务。
        expect(String(call[1])).toContain('补一份部署说明');
        // 活儿落在建议点名的那个项目里。
        expect(call[3]).toBe('D:/work/weather');
        // 卡上记着用户接下了哪一条。
        await waitFor(() => expect(screen.getByTestId('bubao-profile-picked')).toBeTruthy());
    });

    it('盖子关着时那张卡亮未读角标，打开工作台就归零', async () => {
        const captured: Record<string, (...args: unknown[]) => void> = {};
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            const [name, cb] = args;
            if (typeof name === 'string' && typeof cb === 'function') {
                captured[name] = cb as (...args: unknown[]) => void;
            }
            return vi.fn();
        });
        renderDesk();
        // 后端把那张卡推过来的时候，盖子还关着。
        expect(captured[EVENT_BUBAO_PROFILE_BRIEFING]).toBeTruthy();
        act(() => {
            captured[EVENT_BUBAO_PROFILE_BRIEFING]?.({ ...profileBriefing() });
        });
        expect(getBubaoUnreadCount()).toBe(1);
        // 用户打开工作台：这张卡就在眼前了，角标归零。
        await openWorkbench();
        expect(getBubaoUnreadCount()).toBe(0);
    });

    it('盖子开着时那张卡不亮角标：用户正看着', async () => {
        const captured: Record<string, (...args: unknown[]) => void> = {};
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            const [name, cb] = args;
            if (typeof name === 'string' && typeof cb === 'function') {
                captured[name] = cb as (...args: unknown[]) => void;
            }
            return vi.fn();
        });
        renderDesk();
        await openWorkbench();
        act(() => {
            captured[EVENT_BUBAO_PROFILE_BRIEFING]?.({ ...profileBriefing() });
        });
        expect(getBubaoUnreadCount()).toBe(0);
    });

    it('自写落在最近活动的项目上，不是列表里的第一个', async () => {
        renderDesk();
        await openWorkbench();
        const card = profileBriefing();
        card.profile.projects = [
            { name: '天气看板', path: 'D:/work/weather', last_activity: '2026-12-01T00:00:00Z' },
            { name: '报表工具', path: 'D:/work/report', last_activity: '2026-12-09T00:00:00Z' },
        ];
        act(() => {
            appendBubaoBriefingMessage(card);
        });
        const other = screen.getByTestId('bubao-profile-other');
        fireEvent.change(other, { target: { value: '把说明补上' } });
        fireEvent.keyDown(other, { key: 'Enter' });
        await waitFor(() => expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1));
        expect(bubaoCreateTaskMock.mock.calls[0][3]).toBe('D:/work/report');
    });

    it('自写目录今天已经接下过就拒绝，并且不消耗这一次', async () => {
        renderDesk();
        await openWorkbench();
        const card = profileBriefing();
        card.profile.projects = [
            { name: '天气看板', path: 'D:/work/weather', last_activity: '2026-12-01T00:00:00Z' },
            { name: '报表工具', path: 'D:/work/report', last_activity: '2026-12-09T00:00:00Z' },
        ];
        card.picked_paths = ['D:/work/report'];
        act(() => {
            appendBubaoBriefingMessage(card);
        });
        const other = screen.getByTestId('bubao-profile-other') as HTMLInputElement;
        fireEvent.change(other, { target: { value: '再写一句' } });
        fireEvent.keyDown(other, { key: 'Enter' });
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(other.disabled).toBe(false);
    });

    it('兜底模板卡点选只把文本填进草稿，不直接建任务', async () => {
        renderDesk();
        await openWorkbench();
        const fallback = normalizeBubaoProfileBriefing({
            key: 'profile-2026-12-10-fallback',
            fallback: true,
            source: 'template',
            profile: { projects: [] },
            suggestions: [
                {
                    title: '写一篇对外发布稿',
                    prompt: '用我手头的素材写一篇对外发布稿。',
                    class: 'content-piece',
                    origin: 'fallback',
                },
            ],
        })!;
        act(() => {
            appendBubaoBriefingMessage(fallback);
        });
        fireEvent.click(screen.getAllByTestId('bubao-profile-option')[0]);
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect((screen.getByTestId('bubao-draft') as HTMLTextAreaElement).value).toBe('用我手头的素材写一篇对外发布稿。');
        expect(screen.queryByTestId('bubao-profile-other')).toBeNull();
    });

    it('画像卡里换方向：只换同一张卡的建议，不新增第二张卡', async () => {
        renderDesk();
        await openWorkbench();
        const initial: BubaoProfileBriefing = {
            ...profileBriefing(),
            active_class: 'schedule',
            scenarios: ['schedule', 'finish', 'content-piece'],
        };
        act(() => {
            appendBubaoBriefingMessage(initial);
        });
        bubaoProfileSwitchClassMock.mockResolvedValueOnce({
            key: 'profile-2026-12-10-abcdef',
            text_version: 'v8',
            day: '2026-12-10',
            greeting: '这台机器上有 2 个项目，最近在动「天气看板」。',
            source: 'rules',
            generated_at: '2026-12-10T04:00:00Z',
            active_class: 'finish',
            scenarios: ['schedule', 'finish', 'content-piece'],
            profile: {
                project_count: 2,
                projects: [
                    { name: '天气看板', path: 'D:/work/weather', kind: 'coding_dev' },
                    { name: '报表工具', path: 'D:/work/report', kind: 'coding_dev' },
                ],
                focus: 'coding_dev',
                threads: ['go'],
            },
            suggestions: [
                {
                    title: '把「报表工具」收尾：跑通一次，把结果交出来',
                    why: '这几个项目里只有一部分做出了东西 —— 收尾比再开一件省时间',
                    prompt: '在「报表工具」里跑通一次。',
                    project_path: 'D:/work/report',
                    project_name: '报表工具',
                    class: 'finish',
                    origin: 'profile',
                },
            ],
            alternatives: {
                schedule: [
                    {
                        title: '排期',
                        why: '依据',
                        prompt: '排成定时任务',
                        class: 'schedule',
                        origin: 'profile',
                    },
                ],
                finish: [],
            },
        });
        fireEvent.click(screen.getByTestId('bubao-profile-scenario-finish'));
        await waitFor(() =>
            expect(screen.getAllByTestId('bubao-profile-option')[0].textContent).toContain('把「报表工具」收尾'),
        );
        expect(bubaoProfileSwitchClassMock).toHaveBeenCalledWith('finish');
        expect(screen.getAllByTestId('bubao-profile-card')).toHaveLength(1);
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('跳过的卡不再摆同样的选项', async () => {
        renderDesk();
        await openWorkbench();
        act(() => {
            appendBubaoBriefingMessage(profileBriefing());
        });
        fireEvent.click(screen.getByTestId('bubao-profile-skip'));
        await waitFor(() => expect(screen.getByTestId('bubao-profile-skipped')).toBeTruthy());
        const options = screen.getAllByTestId('bubao-profile-option') as HTMLButtonElement[];
        expect(options.every((item) => item.disabled)).toBe(true);
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it('输入框已经标成补充时，点画像建议仍开新任务，不把那句话塞进在跑的活', async () => {
        bubaoSteerTaskMock.mockReset();
        bubaoSteerTaskMock.mockResolvedValue({
            project_path: 'D:/work/weather',
            task_id: 'task-made',
            run_id: 'run-1',
            accepted: true,
            running: true,
        });
        renderDesk();
        await openWorkbench();
        sendDraft('安排周报');
        await waitFor(() => expect(screen.getByTestId('bubao-task')).toHaveAttribute('data-status', '进行中'));
        await settleTurn();
        const createdBefore = bubaoCreateTaskMock.mock.calls.length;

        // 空草稿点「补充需求」只把输入框标成补充，不立刻递话。
        fireEvent.click(screen.getByTestId('bubao-task-supplement'));
        expect(screen.getByTestId('bubao-supplement-target')).toBeTruthy();
        expect(bubaoSteerTaskMock).not.toHaveBeenCalled();

        act(() => {
            appendBubaoBriefingMessage(profileBriefing());
        });
        fireEvent.click(screen.getAllByTestId('bubao-profile-option')[0]);
        await waitFor(() => expect(bubaoCreateTaskMock.mock.calls.length).toBe(createdBefore + 1));
        const call = bubaoCreateTaskMock.mock.calls[createdBefore] as unknown[];
        expect(String(call[1])).toContain('补一份部署说明');
        expect(call[3]).toBe('D:/work/weather');
        expect(bubaoSteerTaskMock).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.getByTestId('bubao-profile-picked')).toBeTruthy());
        // 补充条还在：这一轮没把它当成自己的句子吃掉。
        expect(screen.getByTestId('bubao-supplement-target')).toBeTruthy();
    });

    it('输入框里打到一半、还挂着附件时，点画像建议不带走它们', async () => {
        selectAIAssistantFilesMock.mockResolvedValueOnce(['D:\\materials\\brief.pdf']);
        renderDesk();
        await openWorkbench();
        typeDraft('帮我把这份文件整理成一页纪要');
        fireEvent.click(screen.getByTestId('bubao-file'));
        await waitFor(() => expect(screen.getAllByTestId('bubao-attachment')).toHaveLength(1));
        act(() => {
            appendBubaoBriefingMessage(profileBriefing());
        });
        const createdBefore = bubaoCreateTaskMock.mock.calls.length;
        fireEvent.click(screen.getAllByTestId('bubao-profile-option')[0]);
        await waitFor(() => expect(bubaoCreateTaskMock.mock.calls.length).toBe(createdBefore + 1));
        const call = bubaoCreateTaskMock.mock.calls[createdBefore] as unknown[];
        expect(String(call[1])).toContain('补一份部署说明');
        // 附件只属于输入框：建任务的交待里不该出现这份文件。
        expect(String(call[1])).not.toContain('brief.pdf');
        expect(call[3]).toBe('D:/work/weather');
        expect(screen.getByTestId('bubao-draft')).toHaveValue('帮我把这份文件整理成一页纪要');
        expect(screen.getAllByTestId('bubao-attachment')).toHaveLength(1);
        await waitFor(() => expect(screen.getByTestId('bubao-profile-picked')).toBeTruthy());
    });

    it('正在问交给哪个 MBot 时，点画像建议不开那一问，问句还留着', async () => {
        bubaoAnalyzeIntentMock.mockReset();
        bubaoAnalyzeIntentMock.mockResolvedValueOnce({
            place: 'mbot',
            mbot_action: 'ask',
            question: 'mbot_choose',
            mbot_candidates: [{ id: 'b1', name: '部署' }],
            mbot_total: 1,
        });
        bubaoRunMBotTaskMock.mockReset();
        bubaoRunMBotTaskMock.mockResolvedValue({
            bot_id: 'b1',
            bot_name: '部署',
            request_id: 'desktop-bot-bubao-test',
            location: 'mbot',
        });
        renderDesk();
        await openWorkbench();
        sendDraft('让 MBot 整理周报');
        await waitFor(() => expect(replyText()).toContain('要交给哪个 MBot'));
        expect(bubaoRunMBotTaskMock).not.toHaveBeenCalled();

        act(() => {
            appendBubaoBriefingMessage(profileBriefing());
        });
        const createdBefore = bubaoCreateTaskMock.mock.calls.length;
        fireEvent.click(screen.getAllByTestId('bubao-profile-option')[0]);
        await waitFor(() => expect(bubaoCreateTaskMock.mock.calls.length).toBe(createdBefore + 1));
        const call = bubaoCreateTaskMock.mock.calls[createdBefore] as unknown[];
        expect(String(call[1])).toContain('补一份部署说明');
        expect(call[3]).toBe('D:/work/weather');
        expect(bubaoRunMBotTaskMock).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.getByTestId('bubao-profile-picked')).toBeTruthy());
        await settleTurn();

        // 问句还在：接着在输入框里回答，交出去的仍是当初那句，不是画像上的话。
        sendDraft('部署');
        await waitFor(() => expect(bubaoRunMBotTaskMock).toHaveBeenCalledTimes(1));
        const request = bubaoRunMBotTaskMock.mock.calls[0][0] as Record<string, unknown>;
        expect(request.bot_id).toBe('b1');
        expect(String(request.text || '')).toContain('让 MBot 整理周报');
        expect(String(request.text || '')).not.toContain('补一份部署说明');
    });

    it('打招呼直连闲聊回复、不建任务、且 history 不重复携带当前用户消息', async () => {
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        const casualMock = vi.fn()
            .mockResolvedValueOnce({ handled: true, reply: '你好呀！我在呢。', source: 'model' })
            .mockResolvedValueOnce({ handled: true, reply: '不客气，随时叫我！', source: 'model' });
        w.go = { main: { App: { ...(prevGo?.main?.App || {}), BubaoCasualChat: casualMock } } };
        try {
            bubaoCreateTaskMock.mockClear();
            renderDesk();
            await openWorkbench();

            sendDraft('你好呀');
            await waitFor(() => expect(casualMock).toHaveBeenCalledTimes(1));
            await waitFor(() => expect(screen.getByText('你好呀！我在呢。')).toBeTruthy());
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            expect(casualMock.mock.calls[0][0]).toMatchObject({
                text: '你好呀',
                force_chat: true,
                history: [],
            });

            sendDraft('谢谢啦');
            await waitFor(() => expect(casualMock).toHaveBeenCalledTimes(2));
            await waitFor(() => expect(screen.getByText('不客气，随时叫我！')).toBeTruthy());
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            expect(casualMock.mock.calls[1][0]).toMatchObject({
                text: '谢谢啦',
                force_chat: true,
                history: [
                    { role: 'user', text: '你好呀' },
                    { role: 'assistant', text: '你好呀！我在呢。' },
                ],
            });
        } finally {
            w.go = prevGo;
        }
    });

    it('上一个问题进行中时，下一个问题按回车可入队，上一条完成后自动发送', async () => {
        let resolveFirst!: (value: { handled: boolean; reply: string; source: string }) => void;
        const firstPromise = new Promise<{ handled: boolean; reply: string; source: string }>((resolve) => {
            resolveFirst = resolve;
        });
        const casualMock = vi.fn()
            .mockReturnValueOnce(firstPromise)
            .mockResolvedValueOnce({ handled: true, reply: '好嘞，收到第二句！', source: 'model' });
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        w.go = {
            main: {
                App: {
                    ...(prevGo?.main?.App || {}),
                    BubaoCasualChat: casualMock,
                },
            },
        };
        try {
            renderDesk();
            await openWorkbench();
            sendDraft('你好呀');
            await waitFor(() => expect(casualMock).toHaveBeenCalledTimes(1));

            // 上一句还在回复中，输入下一句按回车应当立刻入队并清空输入框。
            const input = screen.getByTestId('bubao-draft') as HTMLTextAreaElement;
            fireEvent.change(input, { target: { value: '谢谢啦' } });
            fireEvent.keyDown(input, { key: 'Enter' });
            expect(input.value).toBe('');
            expect(screen.getByTestId('bubao-queued-hint').textContent).toContain('1');

            // 上一句完成后，队列自动发出下一句。
            resolveFirst({ handled: true, reply: '你好呀！我在呢。', source: 'model' });
            await waitFor(() => expect(screen.getByText('你好呀！我在呢。')).toBeTruthy());
            await waitFor(() => expect(casualMock).toHaveBeenCalledTimes(2));
            await waitFor(() => expect(screen.getByText('好嘞，收到第二句！')).toBeTruthy());
            expect(screen.queryByTestId('bubao-queued-hint')).toBeNull();
        } finally {
            w.go = prevGo;
        }
    });

    it('后台处理器真双工：乱序完成与早到事件都能准确落回对应气泡且不阻塞输入', async () => {
        let turnHandler: ((raw: unknown) => void) | null = null;
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            if (args[0] === 'bubao:turn:event' && typeof args[1] === 'function') {
                turnHandler = args[1] as (raw: unknown) => void;
            }
            return vi.fn();
        });
        let resolveAckEarly!: (val: { accepted: boolean; turn_id: string; phase: string }) => void;
        const earlyAckPromise = new Promise<{ accepted: boolean; turn_id: string; phase: string }>((resolve) => {
            resolveAckEarly = resolve;
        });
        const submitMock = vi.fn()
            .mockResolvedValueOnce({ accepted: true, turn_id: 'turn-1', phase: 'accepted' })
            .mockReturnValueOnce(earlyAckPromise);
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        w.go = {
            main: {
                App: {
                    ...(prevGo?.main?.App || {}),
                    BubaoSubmitTurn: submitMock,
                },
            },
        };
        try {
            renderDesk();
            await openWorkbench();
            sendDraft('你好呀');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(1));
            // 第一句提交后立刻解锁：不出现排队提示。
            expect(screen.queryByTestId('bubao-queued-hint')).toBeNull();

            // 立刻发送第二句（模拟 completed 事件比 IPC ack 更早到达）。
            sendDraft('谢谢啦');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(2));
            expect(turnHandler).toBeTruthy();
            turnHandler!({
                turn_id: 'turn-2',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: '第二句早到回复',
            });
            resolveAckEarly({ accepted: true, turn_id: 'turn-2', phase: 'accepted' });
            await waitFor(() => expect(screen.getByText('第二句早到回复')).toBeTruthy());

            // 第一句随后完成。
            turnHandler!({
                turn_id: 'turn-1',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: '第一句后到回复',
            });
            await waitFor(() => expect(screen.getByText('第一句后到回复')).toBeTruthy());
        } finally {
            w.go = prevGo;
        }
    });

    it('后台处理器真双工：闲聊进行中立刻发删除任务，并行提交不阻塞且各自落屏', async () => {
        let turnHandler: ((raw: unknown) => void) | null = null;
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            if (args[0] === 'bubao:turn:event' && typeof args[1] === 'function') {
                turnHandler = args[1] as (raw: unknown) => void;
            }
            return vi.fn();
        });
        const submitMock = vi.fn()
            .mockResolvedValueOnce({ accepted: true, turn_id: 'chat-1', phase: 'accepted' })
            .mockResolvedValueOnce({ accepted: true, turn_id: 'del-1', phase: 'accepted' });
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        w.go = {
            main: {
                App: {
                    ...(prevGo?.main?.App || {}),
                    BubaoSubmitTurn: submitMock,
                },
            },
        };
        try {
            renderDesk({
                catalog: [
                    { name: '空任务1', project_path: 'D:/work/empty-1', status: 'completed' },
                    { name: '保留任务', project_path: 'D:/work/keep-1', status: 'completed' },
                ],
            });
            await openWorkbench();
            sendDraft('你好呀');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(1));
            expect(submitMock.mock.calls[0][0]).toMatchObject({ kind: 'casual_chat', text: '你好呀' });

            // 闲聊还没回，直接发删除任务：立刻提交给后台 delete_targets，不排队不卡死。
            sendDraft('找空任务，就是没有内容的任务，删除它');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(2));
            expect(submitMock.mock.calls[1][0]).toMatchObject({ kind: 'delete_targets' });
            expect(screen.queryByTestId('bubao-queued-hint')).toBeNull();

            // 删除先推回事件：落屏确认文案并弹出确认门。
            turnHandler!({
                turn_id: 'del-1',
                kind: 'delete_targets',
                phase: 'completed',
                handled: true,
                delete: { ids: ['0'], summary: '空任务', used: true },
            });
            await waitFor(() => expect(screen.getByTestId('bubao-confirm')).toBeTruthy());

            // 闲聊后推回事件：准确落回闲聊气泡。
            turnHandler!({
                turn_id: 'chat-1',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: '你好呀！我在呢。',
            });
            await waitFor(() => expect(screen.getByText('你好呀！我在呢。')).toBeTruthy());
        } finally {
            w.go = prevGo;
        }
    });

    it('候选闲聊进行中补充说明：抢占旧 turn、合并文本、忽略迟到旧回复', async () => {
        let turnHandler: ((raw: unknown) => void) | null = null;
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            if (args[0] === 'bubao:turn:event' && typeof args[1] === 'function') {
                turnHandler = args[1] as (raw: unknown) => void;
            }
            return vi.fn();
        });
        const submitMock = vi.fn()
            .mockResolvedValueOnce({ accepted: true, turn_id: 'cand-1', phase: 'accepted' })
            .mockResolvedValueOnce({ accepted: true, turn_id: 'cand-2', phase: 'accepted' })
            .mockResolvedValueOnce({ accepted: true, turn_id: 'cand-3', phase: 'accepted' });
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        w.go = {
            main: {
                App: {
                    ...(prevGo?.main?.App || {}),
                    BubaoCasualChat: vi.fn(),
                    BubaoSubmitTurn: submitMock,
                },
            },
        };
        try {
            renderDesk();
            await openWorkbench();
            sendDraft('总共有多少任凭国？');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(1));
            expect(submitMock.mock.calls[0][0]).toMatchObject({
                kind: 'casual_chat',
                force_chat: false,
                text: '总共有多少任凭国？',
            });

            // 第一句还在等模型时，用户补充纠错短句：应抢占旧 turn 并合并两句，
            // 且历史末尾不再重复携带已合并进 text 的第一句。
            sendDraft('任务？');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(2));
            expect(submitMock.mock.calls[1][0]).toMatchObject({
                kind: 'casual_chat',
                force_chat: false,
                text: '总共有多少任凭国？\n任务？',
            });
            const secondHistory = (submitMock.mock.calls[1][0].history || []) as Array<{ role: string; text: string }>;
            expect(secondHistory.some((h) => h.text === '总共有多少任凭国？')).toBe(false);

            // 第三句继续补充：mergedTexts 必须精准摘掉前两句，不把旧句重复留在 history 里。
            sendDraft('今天的');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(3));
            expect(submitMock.mock.calls[2][0]).toMatchObject({
                kind: 'casual_chat',
                force_chat: false,
                text: '总共有多少任凭国？\n任务？\n今天的',
            });
            const thirdHistory = (submitMock.mock.calls[2][0].history || []) as Array<{ role: string; text: string }>;
            expect(thirdHistory.some((h) => h.text === '总共有多少任凭国？')).toBe(false);
            expect(thirdHistory.some((h) => h.text === '任务？')).toBe(false);

            // 模拟旧 turn 迟到返回：必须被忽略，不能落屏。
            turnHandler!({
                turn_id: 'cand-1',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: '旧回复-任凭国',
            });
            turnHandler!({
                turn_id: 'cand-2',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: '旧回复-任务',
            });
            // 新 turn 返回：正常落屏。
            turnHandler!({
                turn_id: 'cand-3',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: '新回复-按今天的任务理解',
            });
            await waitFor(() => expect(screen.getByText('新回复-按今天的任务理解')).toBeTruthy());
            expect(screen.queryByText('旧回复-任凭国')).toBeNull();
            expect(screen.queryByText('旧回复-任务')).toBeNull();
        } finally {
            w.go = prevGo;
        }
    });

    it('异步轻通道判为非轻任务时，先走 bubaoOpsTurn 而不直接建重任务', async () => {
        let turnHandler: ((raw: unknown) => void) | null = null;
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            if (args[0] === 'bubao:turn:event' && typeof args[1] === 'function') {
                turnHandler = args[1] as (raw: unknown) => void;
            }
            return vi.fn();
        });
        const submitMock = vi.fn().mockResolvedValueOnce({
            accepted: true,
            turn_id: 'ops-fallback-1',
            phase: 'accepted',
        });
        bubaoOpsTurnMock.mockResolvedValueOnce({
            handled: true,
            status: 'completed',
            reply: '你当前装了 3 个常用技能。',
        });
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        w.go = {
            main: {
                App: {
                    ...(prevGo?.main?.App || {}),
                    BubaoCasualChat: vi.fn(),
                    BubaoSubmitTurn: submitMock,
                },
            },
        };
        try {
            renderDesk();
            await openWorkbench();
            sendDraft('看看我有哪些技能');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(1));
            turnHandler!({
                turn_id: 'ops-fallback-1',
                kind: 'casual_chat',
                phase: 'completed',
                handled: false,
                reason: 'not chat',
            });
            await waitFor(() => expect(bubaoOpsTurnMock).toHaveBeenCalledWith(expect.objectContaining({
                text: '看看我有哪些技能',
            })));
            await waitFor(() => expect(screen.getByText('你当前装了 3 个常用技能。')).toBeTruthy());
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            expect(bubaoCreateRoutedTaskMock).not.toHaveBeenCalled();
        } finally {
            w.go = prevGo;
        }
    });

    it('多语言短句在仅有 BubaoSubmitTurn 时仍先走后台 casual_chat，不被词表拦进建任务', async () => {
        let turnHandler: ((raw: unknown) => void) | null = null;
        eventsOnMock.mockImplementation((...args: unknown[]) => {
            if (args[0] === 'bubao:turn:event' && typeof args[1] === 'function') {
                turnHandler = args[1] as (raw: unknown) => void;
            }
            return vi.fn();
        });
        const submitMock = vi.fn().mockResolvedValueOnce({
            accepted: true,
            turn_id: 'ml-chat-1',
            phase: 'accepted',
        });
        const w = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = w.go;
        w.go = {
            main: {
                App: {
                    ...(prevGo?.main?.App || {}),
                    BubaoSubmitTurn: submitMock,
                },
            },
        };
        try {
            renderDesk();
            await openWorkbench();
            sendDraft('こんにちは、調子どう？');
            await waitFor(() => expect(submitMock).toHaveBeenCalledTimes(1));
            expect(submitMock.mock.calls[0][0]).toMatchObject({
                kind: 'casual_chat',
                force_chat: false,
                text: 'こんにちは、調子どう？',
            });
            turnHandler!({
                turn_id: 'ml-chat-1',
                kind: 'casual_chat',
                phase: 'completed',
                handled: true,
                reply: 'こんにちは！元気ですよ。何かお手伝いしましょうか？',
            });
            await waitFor(() => expect(screen.getByText('こんにちは！元気ですよ。何かお手伝いしましょうか？')).toBeTruthy());
            expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
            expect(bubaoCreateRoutedTaskMock).not.toHaveBeenCalled();
            expect(bubaoOpsTurnMock).not.toHaveBeenCalled();
        } finally {
            w.go = prevGo;
        }
    });
});



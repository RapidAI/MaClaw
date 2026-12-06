// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useState, type ReactElement } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { DialogProvider } from '../../CustomDialog';
import { EVENT_OPEN_BUBAO_WORKBENCH, EVENT_OPEN_NEW_TASK_WIZARD, EVENT_PROJECT_TASK_ACTIVATE } from '../../../constants/events';
import { LEGACY_TASK_LIST_ORDER_STORAGE_KEY } from '../SidebarTaskManagement';
import { resetCloudAssistantForTests } from '../cloudAgentAssistant';
import { resetCloudAgentsEnabledForTests } from '../cloudAgentAvailability';
import { resetCloudTaskPlaceForTests } from '../taskPlace';
import { resetStewardForTests, type BubaoProfileRef, type BubaoProviderRef } from '../bubaoSteward';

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
    voiceToggle,
    bubaoCreateTaskMock,
    bubaoStopTaskMock,
    bubaoSendCommandMock,
    setBubaoPetWorkingMock,
    resolveBubaoModelMock,
    saveConfigMock,
    createScheduledTaskMock,
    pauseScheduledTaskMock,
    cancelSessionMock,
    selectAIAssistantFilesMock,
    createDesktopBotMock,
    createCloudAgentMock,
    toolsCallMock,
    localRelayMCPMock,
    eventsEmitMock,
    eventsOnMock,
    getPanelMock,
    loadConfigMock,
    listExpertsMock,
    cloudWorkspaceEntitlementMock,
} = vi.hoisted(() => ({
    voiceHandlers: [] as Array<(text: string) => void>,
    voiceOptions: [] as unknown[],
    voiceToggle: vi.fn(),
    bubaoCreateTaskMock: vi.fn(),
    bubaoStopTaskMock: vi.fn(),
    bubaoSendCommandMock: vi.fn(),
    setBubaoPetWorkingMock: vi.fn(),
    resolveBubaoModelMock: vi.fn(),
    saveConfigMock: vi.fn(),
    createScheduledTaskMock: vi.fn(),
    pauseScheduledTaskMock: vi.fn(),
    cancelSessionMock: vi.fn(),
    selectAIAssistantFilesMock: vi.fn(),
    createDesktopBotMock: vi.fn(),
    createCloudAgentMock: vi.fn(),
    toolsCallMock: vi.fn(),
    localRelayMCPMock: vi.fn(),
    eventsEmitMock: vi.fn(),
    eventsOnMock: vi.fn(() => vi.fn()),
    getPanelMock: vi.fn(),
    loadConfigMock: vi.fn(),
    listExpertsMock: vi.fn(),
    cloudWorkspaceEntitlementMock: vi.fn(),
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
    CreateDesktopBot: (...args: unknown[]) => createDesktopBotMock(...args),
    toolsCall: (...args: unknown[]) => toolsCallMock(...args),
    localRelayMCP: (...args: unknown[]) => localRelayMCPMock(...args),
    BubaoCreateTask: (...args: unknown[]) => bubaoCreateTaskMock(...args),
    BubaoStopTask: (...args: unknown[]) => bubaoStopTaskMock(...args),
    BubaoSendTaskCommand: (...args: unknown[]) => bubaoSendCommandMock(...args),
    SetBubaoPetWorking: (...args: unknown[]) => setBubaoPetWorkingMock(...args),
    ResolveBubaoAssistantModel: (...args: unknown[]) => resolveBubaoModelMock(...args),
    GetMaclawLLMProfilePanelState: (...args: unknown[]) => getPanelMock(...args),
    SaveMaclawLLMProfiles: vi.fn().mockResolvedValue(undefined),
    FetchMaclawLLMProfileModels: vi.fn().mockResolvedValue([]),
    TestMaclawLLMProfile: vi.fn().mockResolvedValue(undefined),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsEmit: (...args: unknown[]) => eventsEmitMock(...args),
    EventsOn: (..._args: unknown[]) => eventsOnMock(),
    EventsOff: vi.fn(),
}));

vi.mock('../../ai/useVoiceInput', () => ({
    useVoiceInput: (onTranscribed: (text: string) => void, _device?: string, options?: unknown) => {
        voiceHandlers.push(onTranscribed);
        voiceOptions.push(options);
        return {
            state: 'idle',
            asrReady: false,
            toggle: voiceToggle,
            startHold: vi.fn(),
            stopHold: vi.fn(),
            holdRecording: false,
            duration: 0,
            isSpeaking: false,
            segmentCount: 0,
            error: '',
            onAudioLevelRef: { current: null },
        };
    },
}));

import { SidebarTaskManagement } from '../SidebarTaskManagement';
import { BubaoWorkbench, type BubaoCatalogTask, type BubaoSavedPet } from '../BubaoWorkbench';
import { BubaoWorkbenchHost } from '../BubaoWorkbenchHost';
import { BubaoModelAssignment } from '../../remote/BubaoModelAssignment';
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
    catalog?: BubaoCatalogTask[];
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    profile?: BubaoProfileRef | null;
    providers?: BubaoProviderRef[];
    availability?: string;
}) {
    const onOpenTask = vi.fn();
    const state = {
        underlyingTabId: extra?.underlyingTabId ?? keptTask.project_path,
        catalog: extra?.catalog ?? [keptTask],
        livePaths: extra?.livePaths,
        sidebarTasks: [keptTask],
        savedPet: extra?.savedPet,
        profile: extra?.profile,
        providers: extra?.providers,
        availability: extra?.availability,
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
                    tasks={state.catalog}
                    livePaths={state.livePaths}
                    savedPet={state.savedPet}
                    profile={state.profile}
                    providers={state.providers}
                    availability={state.availability}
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
        voiceHandlers.length = 0;
        voiceOptions.length = 0;
        voiceToggle.mockReset();
        bubaoCreateTaskMock.mockReset();
        bubaoCreateTaskMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made' });
        bubaoStopTaskMock.mockReset();
        bubaoStopTaskMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'cancelled', name: 'made', task_id: 'task-made' });
        bubaoSendCommandMock.mockReset();
        bubaoSendCommandMock.mockResolvedValue({ project_path: 'D:/work/tasks/made', status: 'running', name: 'made', task_id: 'task-made' });
        setBubaoPetWorkingMock.mockReset();
        setBubaoPetWorkingMock.mockResolvedValue(undefined);
        resolveBubaoModelMock.mockReset();
        resolveBubaoModelMock.mockImplementation(() => new Promise(() => {}));
        saveConfigMock.mockReset();
        createScheduledTaskMock.mockReset();
        createScheduledTaskMock.mockResolvedValue('sched-1');
        pauseScheduledTaskMock.mockReset();
        pauseScheduledTaskMock.mockResolvedValue(undefined);
        cancelSessionMock.mockReset();
        cancelSessionMock.mockResolvedValue('');
        selectAIAssistantFilesMock.mockReset();
        selectAIAssistantFilesMock.mockResolvedValue([]);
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
        getPanelMock.mockReset();
        getPanelMock.mockResolvedValue(panelState);
        eventsOnMock.mockReset();
        eventsOnMock.mockImplementation(() => vi.fn());
    });

    afterEach(() => {
        cleanup();
        resetStewardForTests();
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

    it('lands recognized speech in the draft and does not send it', async () => {
        renderDesk();
        await openWorkbench();
        expect(voiceOptions.at(-1)).toEqual({ petIntegration: false, externalStartEvent: false, commandFilter: false });
        const spoken = voiceHandlers.at(-1);
        expect(spoken).toBeTypeOf('function');
        await act(async () => {
            spoken?.('语音安排周报');
        });
        expect(screen.getByTestId('bubao-draft')).toHaveValue('语音安排周报');
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
        expect(screen.queryByTestId('bubao-reply')).toBeNull();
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
        expect(bubaoCreateTaskMock).toHaveBeenCalledTimes(1);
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
        expect(onOpenTask).toHaveBeenCalledWith('D:/catalog/named');
        expect(screen.queryByTestId('bubao-cover')).toBeNull();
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
            fireEvent.click(screen.getByTestId('bubao-close'));
            expect(screen.queryByTestId('bubao-cover')).toBeNull();
            expect(keys).not.toContain('ai_assistant_project_tab_histories');
            expect(keys).not.toContain(LEGACY_TASK_LIST_ORDER_STORAGE_KEY);
            expect(keys.some((key) => key.includes('last_activity'))).toBe(false);
        } finally {
            Storage.prototype.setItem = original;
        }
        expect(setBubaoPetWorkingMock).not.toHaveBeenCalled();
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
        resolveCreate({ project_path: 'D:/work/tasks/made', status: 'running', name: '安排周报', task_id: 'task-made' });
        await waitFor(() => expect(cover).toHaveAttribute('data-pet-skin', 'penguin'));
        expect(cover).toHaveAttribute('data-pet-enabled', 'false');
        expect(setBubaoPetWorkingMock).toHaveBeenLastCalledWith(false);
        expect(setBubaoPetWorkingMock).toHaveBeenCalledTimes(2);
        fireEvent.click(screen.getByTestId('bubao-close'));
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
        fireEvent.click(screen.getByTestId('bubao-close'));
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
        fireEvent.change(screen.getByLabelText('布宝助手服务商'), { target: { value: 'prov-other' } });
        expect(seen.at(-1)).toEqual({ provider_id: 'prov-other', model: 'gpt', inherit_assistant: false });
        fireEvent.change(screen.getByLabelText('布宝助手服务商'), { target: { value: '' } });
        expect(seen.at(-1)).toBeNull();
        fireEvent.change(screen.getByLabelText('布宝助手服务商'), { target: { value: 'prov-hub' } });
        fireEvent.change(screen.getByLabelText('布宝助手模型'), { target: { value: 'high' } });
        expect(seen.at(-1)).toEqual({ provider_id: 'prov-hub', model: 'high', inherit_assistant: false });

        render(<LLMProfileAssignments lang="zh" section="profiles" />);
        expect(await screen.findByTestId('bubao-model-assignment')).toBeTruthy();
        cleanup();
        render(<LLMProfileAssignments lang="zh" section="roles" />);
        await screen.findByText('Caption 模型');
        expect(screen.queryByTestId('bubao-model-assignment')).toBeNull();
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

    it('focuses the composer from the empty board without opening the wizard', async () => {
        renderDesk();
        await openWorkbench();
        const idle = document.querySelector('.bubao-board__idle');
        expect(idle).toBeTruthy();
        expect(idle?.textContent).toContain('交给我的任务会出现在这里');
        expect(idle?.textContent).not.toContain('事项');
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-board__idle\s*\{[^}]*justify-content:\s*center/);
        const wizard = vi.fn();
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, wizard);
        fireEvent.click(screen.getByTestId('bubao-new-task'));
        expect(document.activeElement).toBe(screen.getByTestId('bubao-draft'));
        expect(wizard).not.toHaveBeenCalled();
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
});

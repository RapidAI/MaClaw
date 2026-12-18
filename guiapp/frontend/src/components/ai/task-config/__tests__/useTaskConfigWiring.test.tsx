import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { CloudWorkspaceEntitlement, CreateCloudWorkspace, CreateLatexDocument, CreateRunWindowTask, CreateTaskUnified, GetMaclawLLMProfilePanelState, ListLatexTemplates, RenameCloudWorkspace, SetTabWorkingDir, SuggestNewTaskExpert, SuggestNewTaskType } from '../../../../../wailsjs/go/main/App';
import { useTaskConfigWiring, type TaskConfigWiringOptions } from '../useTaskConfigWiring';
import { defaultTaskDraft, withCloudWorkspace, withExpert, withLocalWorkspace, withMachine, withRemoteWorkspace, withRunWindow, withTaskType, withUserChosenTaskType, withWorkflow, WORKFLOW_AUTO } from '../taskDraft';
import { taskTypeStatusTiming } from '../taskTypeSuggest';
import { bindRemoteTaskOpener, publishRemoteMachineTarget } from '../../../layout/remoteAssistantSession';
import { dismissNewTaskCover } from '../newTaskCoverHold';
import { LATEX_EXPERT_ID } from '../../../../utils/latexTemplates';
import { EVENT_NEW_TASK_WIZARD_BLOCKED, EVENT_OPEN_CREATE_TASK_LINK, EVENT_OPEN_NEW_TASK_WIZARD, EVENT_OPEN_TASK_LAUNCH } from '../../../../constants/events';

const selectWorkingDirMock = vi.fn();
vi.mock('../../../../../wailsjs/go/main/App', () => ({
    ListExperts: vi.fn().mockResolvedValue('[]'),
    ListManagedIndustryExperts: vi.fn().mockResolvedValue(''),
    ListWorkflowTemplateSummaries: vi.fn().mockResolvedValue([]),
    ListLatexTemplates: vi.fn().mockResolvedValue('{"categories":[],"templates":[]}'),
    CloudWorkspaceEntitlement: vi.fn().mockResolvedValue({ workspaces: [] }),
    CreateCloudWorkspace: vi.fn(),
    RenameCloudWorkspace: vi.fn(),
    CreateTaskUnified: vi.fn(),
    SuggestNewTaskType: vi.fn().mockResolvedValue({ suggested: '', confident: false }),
    SuggestNewTaskExpert: vi.fn().mockResolvedValue({ expertId: '', confident: false }),
    CreateRunWindowTask: vi.fn(),
    ListRunWindowTasks: vi.fn().mockResolvedValue([]),
    ClaimRunWindowTask: vi.fn(),
    ReleaseRunWindowTask: vi.fn(),
    MarkRunWindowTaskStarted: vi.fn(),
    MarkRunWindowTaskFailed: vi.fn(),
    CreateLatexDocument: vi.fn(),
    SetTabWorkingDir: vi.fn(),
    EnsureCodingWorkbenchArmed: vi.fn().mockResolvedValue(undefined),
    GetMaclawLLMProfilePanelState: vi.fn().mockResolvedValue(null),
    SelectWorkingDir: (...args: unknown[]) => selectWorkingDirMock(...args),
}));

vi.mock('../../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => () => {}),
}));

const taskTypePromptHoldMs = taskTypeStatusTiming.promptHoldMs;
beforeEach(() => {
    taskTypeStatusTiming.promptHoldMs = 0;
});
afterEach(() => {
    taskTypeStatusTiming.promptHoldMs = taskTypePromptHoldMs;
    vi.useRealTimers();
});

function makeOptions(overrides?: Partial<TaskConfigWiringOptions>): TaskConfigWiringOptions {
    return {
        activeTab: { id: 'tab-1' },
        isLocalTabActive: true,
        lang: 'zh',
        taskListProp: [{ working_dir: 'D:/from/tasklist' }],
        inputRef: { current: null },
        inputValue: '',
        composeAction: null,
        inputLocked: false,
        activeChatVisible: false,
        handleSend: vi.fn(),
        handleWelcomePromptSend: vi.fn(),
        clearComposerDraft: vi.fn(),
        getTabs: () => [{ id: 'tab-1', type: 'local' }],
        getTabState: () => null,
        saveTabState: vi.fn(),
        activateTab: vi.fn(),
        setQueueInteractionStarted: vi.fn(),
        setQueueEditDraftActive: vi.fn(),
        setEditingEntryId: vi.fn(),
        ...overrides,
    };
}

describe('useTaskConfigWiring model catalog', () => {
    afterEach(() => {
        cleanup();
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue(null);
    });

    it('publishes the model assignment for the new-task chip', async () => {
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue({
            providers: [{ id: 'devin', name: 'Devin', model: 'swe-2-max', is_hub_service: true }],
            assistant: { provider_id: 'devin', provider_name: 'Devin', model: 'swe-2-max' },
            coding: { provider_id: 'devin', provider_name: 'Devin', model: 'swe-2-max' },
        } as any);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));
        await waitFor(() => {
            expect(result.current.taskConfig.modelCatalog?.chat?.model).toBe('swe-2-max');
            expect(result.current.taskConfig.modelCatalog?.providers[0]?.name).toBe('Devin');
        });
    });
});

describe('useTaskConfigWiring onBrowseLocal', () => {
    afterEach(() => {
        cleanup();
        selectWorkingDirMock.mockReset();
    });

    it('returns the picked path and prepends it to recentLocalPaths', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/picked/dir');
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));

        let picked: string | null | undefined;
        await act(async () => {
            picked = await result.current.taskConfig.onBrowseLocal();
        });
        expect(picked).toBe('D:/picked/dir');
        expect(result.current.taskConfig.recentLocalPaths[0]).toBe('D:/picked/dir');
        expect(result.current.taskConfig.recentLocalPaths).toContain('D:/from/tasklist');
    });

    it('returns null on cancel and leaves recentLocalPaths unchanged', async () => {
        selectWorkingDirMock.mockResolvedValue('');
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));

        let picked: string | null | undefined = 'sentinel';
        await act(async () => {
            picked = await result.current.taskConfig.onBrowseLocal();
        });
        expect(picked).toBeNull();
        expect(result.current.taskConfig.recentLocalPaths).toEqual(['D:/from/tasklist']);
    });

    it('dedupes a re-picked path to the front instead of duplicating it', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/from/tasklist');
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));
        await waitFor(() => {
            expect(result.current.taskConfig.recentLocalPaths).toEqual(['D:/from/tasklist']);
        });

        let picked: string | null | undefined;
        await act(async () => {
            picked = await result.current.taskConfig.onBrowseLocal();
        });
        expect(picked).toBe('D:/from/tasklist');
        expect(result.current.taskConfig.recentLocalPaths).toEqual(['D:/from/tasklist']);
    });

    it('collapses slash and case variants before the 8-directory cap', async () => {
        selectWorkingDirMock.mockResolvedValue('D:\\work\\a');
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            taskListProp: [
                { working_dir: 'D:/work/a' },
                { working_dir: 'D:\\work\\a\\' },
                { working_dir: '\\' },
                { working_dir: 'D:/work/b' },
                { working_dir: 'D:/work/c' },
                { working_dir: 'D:/work/d' },
                { working_dir: 'D:/work/e' },
                { working_dir: 'D:/work/f' },
                { working_dir: 'D:/work/g' },
                { working_dir: 'D:/Work/H' },
            ],
        })));
        expect(result.current.taskConfig.recentLocalPaths).toEqual([
            'D:/work/a',
            'D:/work/b',
            'D:/work/c',
            'D:/work/d',
            'D:/work/e',
            'D:/work/f',
            'D:/work/g',
            'D:/Work/H',
        ]);

        await act(async () => {
            await result.current.taskConfig.onBrowseLocal();
        });
        expect(result.current.taskConfig.recentLocalPaths).toEqual([
            'D:\\work\\a',
            'D:/work/b',
            'D:/work/c',
            'D:/work/d',
            'D:/work/e',
            'D:/work/f',
            'D:/work/g',
            'D:/Work/H',
        ]);
    });
});

describe('useTaskConfigWiring cloud workspace name', () => {
    afterEach(() => {
        cleanup();
        vi.mocked(CloudWorkspaceEntitlement).mockReset();
        vi.mocked(CloudWorkspaceEntitlement).mockResolvedValue({ workspaces: [] } as never);
        vi.mocked(CreateCloudWorkspace).mockReset();
        vi.mocked(RenameCloudWorkspace).mockReset();
    });

    it('creates a named workspace and selects it on the draft', async () => {
        vi.mocked(CreateCloudWorkspace).mockResolvedValue({ id: 'cws-new', name: '标书项目' } as never);
        vi.mocked(CloudWorkspaceEntitlement).mockResolvedValue({
            workspaces: [{ id: 'cws-new', name: '标书项目', status: 'active', retained_bytes: 0 }],
        } as never);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));

        await act(async () => {
            await result.current.taskConfig.onCreateCloud?.('  标书项目  ');
        });

        expect(CreateCloudWorkspace).toHaveBeenCalledWith('标书项目');
        expect(result.current.taskConfig.draft.workspace).toEqual({
            kind: 'cloud',
            cloudWorkspaceId: 'cws-new',
            cloudName: '标书项目',
        });
        expect(result.current.taskConfig.cloudWorkspaces?.[0]).toMatchObject({ id: 'cws-new', name: '标书项目' });
        expect(result.current.taskConfig.error).toBe('');
    });

    it('renames the selected cloud workspace and keeps the draft name in sync', async () => {
        vi.mocked(RenameCloudWorkspace).mockResolvedValue({ id: 'cws-1', name: '标书项目' } as never);
        vi.mocked(CloudWorkspaceEntitlement).mockResolvedValue({
            workspaces: [{ id: 'cws-1', name: '标书项目', status: 'active', retained_bytes: 0 }],
        } as never);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));
        act(() => {
            result.current.taskConfig.onDraftChange(withCloudWorkspace(defaultTaskDraft(), 'cws-1', '工作区 1'));
        });

        await act(async () => {
            await result.current.taskConfig.onRenameCloud?.('cws-1', '标书项目');
        });

        expect(RenameCloudWorkspace).toHaveBeenCalledWith('cws-1', '标书项目');
        expect(result.current.taskConfig.draft.workspace).toEqual({
            kind: 'cloud',
            cloudWorkspaceId: 'cws-1',
            cloudName: '标书项目',
        });
    });

    it('opens the first cloud task on that workspace conversation', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/first-cloud' });
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                inputValue: '整理讲义',
            })));
            act(() => {
                result.current.taskConfig.onDraftChange(withCloudWorkspace(defaultTaskDraft(), 'cws-math', '数学'));
            });
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(launches.length).toBeGreaterThan(0));
            const detail = launches.at(-1)?.detail as { projectPath?: string; cloudWorkspaceId?: string; fileWorkspaceId?: string };
            expect(detail.projectPath).toBe('D:/tasks/first-cloud');
            expect(detail.cloudWorkspaceId).toBe('cws-math');
            expect(detail.fileWorkspaceId).toBeUndefined();
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('keeps a second cloud task on its own tab and still names the shared files', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/second-cloud', ownConversation: true });
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                inputValue: '再出一份习题',
            })));
            act(() => {
                result.current.taskConfig.onDraftChange(withCloudWorkspace(defaultTaskDraft(), 'cws-math', '数学'));
            });
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(launches.length).toBeGreaterThan(0));
            const detail = launches.at(-1)?.detail as { projectPath?: string; cloudWorkspaceId?: string; fileWorkspaceId?: string };
            expect(detail.projectPath).toBe('D:/tasks/second-cloud');
            expect(detail.cloudWorkspaceId).toBeUndefined();
            expect(detail.fileWorkspaceId).toBe('cws-math');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('keeps a created workspace visible when the entitlement refresh omits it', async () => {
        vi.mocked(CreateCloudWorkspace).mockResolvedValue({ id: 'cws-new', name: '标书项目' } as never);
        vi.mocked(CloudWorkspaceEntitlement).mockResolvedValue({ workspaces: [] } as never);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));

        await act(async () => {
            await result.current.taskConfig.onCreateCloud?.('标书项目');
        });

        expect(result.current.taskConfig.cloudWorkspaces?.some((row) => row.id === 'cws-new' && row.name === '标书项目')).toBe(true);
    });

    it('labels Hub status active as 可用', async () => {
        vi.mocked(CloudWorkspaceEntitlement).mockResolvedValue({
            workspaces: [{ id: 'cws-1', name: '工作区 1', status: 'active', retained_bytes: 0 }],
        } as never);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions()));
        await waitFor(() => {
            expect(result.current.taskConfig.cloudWorkspaces?.[0]?.state).toBe('可用');
        });
        expect(result.current.taskConfig.cloudWorkspaces?.[0]?.spec).toBe('0 B');
    });
});

describe('useTaskConfigWiring new-task wizard opening', () => {
    afterEach(async () => {
        // The cover settles on a timer. Flush it inside act so a later test
        // does not see that setState.
        await act(async () => {
            await new Promise((resolve) => setTimeout(resolve, 0));
            await new Promise((resolve) => setTimeout(resolve, 0));
        });
        cleanup();
    });

    it('keeps the guide draft when the wizard is opened from another tab', async () => {
        const clearComposerDraft = vi.fn();
        const activateTab = vi.fn();
        const saveTabState = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            activeTab: { id: 'proj-1', type: 'project' },
            isLocalTabActive: false,
            inputValue: 'half written',
            clearComposerDraft,
            activateTab,
            saveTabState,
            getTabs: () => [{ id: 'tab-1', type: 'local' }, { id: 'proj-1', type: 'project' }],
            getTabState: () => ({ history: [] }),
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        expect(result.current.wizardOverlay).toBe(true);
        expect(clearComposerDraft).not.toHaveBeenCalled();
        expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: true });
        expect(activateTab).not.toHaveBeenCalled();
    });

    it('covers the restored conversation when the startup view is the new task', () => {
        // 启动界面选择 = 新任务（默认）：恢复的上次会话被新任务创建页盖住，
        // 返回被盖住的会话可以回去。
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            inputValue: 'restored composer text',
            activeChatVisible: true,
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            startupNewTaskHome: true,
        })));
        expect(result.current.wizardOverlay).toBe(true);
    });

    it('opens the startup page once per false→true flip and survives callback churn', () => {
        const { result, rerender } = renderHook(
            ({ home }: { home: boolean }) => useTaskConfigWiring(makeOptions({
                activeChatVisible: true,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
                startupNewTaskHome: home,
            })),
            { initialProps: { home: true } },
        );
        expect(result.current.wizardOverlay).toBe(true);
        act(() => { result.current.dismissWizardOverlay(); });
        expect(result.current.wizardOverlay).toBe(false);
        // Same value re-renders (new callback identity) must not re-open.
        rerender({ home: true });
        expect(result.current.wizardOverlay).toBe(false);
        // The setting flipping back re-arms the one-shot open.
        rerender({ home: false });
        rerender({ home: true });
        expect(result.current.wizardOverlay).toBe(true);
    });

    it('opens nothing when the startup view is the workbench', () => {
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            activeChatVisible: true,
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            startupNewTaskHome: false,
        })));
        expect(result.current.wizardOverlay).toBe(false);
    });

    it('opens over another tab without switching or clearing its draft', async () => {
        const activateTab = vi.fn();
        const clearComposerDraft = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            activeTab: { id: 'proj-1', type: 'project' },
            isLocalTabActive: false,
            assistantBusy: true,
            inputValue: 'follow up',
            clearComposerDraft,
            activateTab,
            getTabs: () => [{ id: 'tab-1', type: 'local' }, { id: 'proj-1', type: 'project' }],
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        expect(result.current.wizardOverlay).toBe(true);
        expect(activateTab).not.toHaveBeenCalled();
        expect(clearComposerDraft).not.toHaveBeenCalled();
    });

    it('creates a task from the cover before the local tab is active', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/new' });
        const handleSend = vi.fn();
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                activeTab: { id: 'proj-1', type: 'project' },
                isLocalTabActive: false,
                inputValue: 'project follow up',
                guideInputValue: '写一份周报',
                handleSend,
                getTabs: () => [{ id: 'tab-1', type: 'local' }, { id: 'proj-1', type: 'project' }],
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            })));

            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });
            expect(result.current.wizardOverlay).toBe(true);
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '写一份周报' }));
        } finally {
            create.mockReset();
        }
    });

    it('prefills the new-task draft from a LaTeX template or a workflow', async () => {
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD, {
                detail: {
                    expertId: LATEX_EXPERT_ID,
                    expertName: 'LaTeX 论文专家',
                    latexTemplateId: 'tpl-ieee',
                    latexTemplateName: 'IEEE',
                },
            }));
        });
        await waitFor(() => {
            expect(result.current.taskConfig.draft.expertId).toBe(LATEX_EXPERT_ID);
        });
        expect(result.current.taskConfig.draft.latexTemplateId).toBe('tpl-ieee');
        expect(result.current.taskConfig.draft.latexTemplateName).toBe('IEEE');
        expect(result.current.taskConfig.draft.workflowTemplateId).toBeNull();

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD, {
                detail: { workflowTemplateId: 'coding' },
            }));
        });
        await waitFor(() => {
            expect(result.current.taskConfig.draft.workflowTemplateId).toBe('coding');
        });
        expect(result.current.taskConfig.draft.expertId).toBeNull();
    });

    it('loads LaTeX templates again after the first catalogue read fails', async () => {
        let fail = true;
        vi.mocked(ListLatexTemplates).mockImplementation(async () => {
            if (fail) throw new Error('busy');
            return JSON.stringify({ categories: [], templates: [{ id: 'tpl-ieee', name: 'IEEE' }] });
        });
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));
            act(() => {
                result.current.taskConfig.onDraftChange(withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家'));
            });
            await waitFor(() => {
                expect(vi.mocked(ListLatexTemplates).mock.calls.length).toBeGreaterThan(0);
            });
            fail = false;
            act(() => {
                result.current.taskConfig.onPrepareLatexTemplates?.();
            });
            await waitFor(() => {
                expect(result.current.taskConfig.latexTemplates?.some((template) => template.id === 'tpl-ieee')).toBe(true);
            });
        } finally {
            vi.mocked(ListLatexTemplates).mockReset();
            vi.mocked(ListLatexTemplates).mockResolvedValue('{"categories":[],"templates":[]}');
        }
    });

    it('points the LaTeX expert at the folder the document was written into', async () => {
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/expert' } as never);
        vi.mocked(CreateLatexDocument).mockResolvedValue(JSON.stringify({
            project_path: 'D:/tasks/expert',
            relative_path: 'main.tex',
            main_file: 'main.tex',
            template_id: 'blank',
            workspace_path: 'F:/latex-test',
            created: false,
        }));
        vi.mocked(SetTabWorkingDir).mockResolvedValue(undefined as never);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                inputValue: '改一下摘要',
                localGuideVisible: true,
            })));
            act(() => {
                result.current.taskConfig.onDraftChange(withLocalWorkspace(
                    withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家'),
                    'F:/latex-test',
                ));
            });
            act(() => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => {
                expect(SetTabWorkingDir).toHaveBeenCalledWith('expert-builtin-latex-paper', 'F:/latex-test');
            });
        } finally {
            vi.mocked(CreateTaskUnified).mockReset();
            vi.mocked(CreateLatexDocument).mockReset();
            vi.mocked(SetTabWorkingDir).mockReset();
        }
    });

    it('marks the clean local tab as a wizard page when the sidebar button is clicked', async () => {
        const saveTabState = vi.fn();
        renderHook(() => useTaskConfigWiring(makeOptions({ saveTabState })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        await waitFor(() => {
            expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: true });
        });
    });

    it('does not cover the guide because some other session still has messages', async () => {
        const saveTabState = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: true,
            activeChatVisible: false,
            getTabState: () => ({ history: [] }),
            saveTabState,
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        await waitFor(() => {
            expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: true });
        });
        expect(result.current.wizardOverlay).toBe(false);
    });

    it('does not reset the guide when new task is opened while that page is already showing', async () => {
        const saveTabState = vi.fn();
        const clearComposerDraft = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: 'half written',
            clearComposerDraft,
            getTabState: () => ({ history: [{ role: 'user', content: 'old' }] }),
            saveTabState,
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        await waitFor(() => {
            expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: true });
        });
        expect(result.current.wizardOverlay).toBe(false);
        expect(clearComposerDraft).not.toHaveBeenCalled();
    });

    it('unlocks the visible guide while another task is running without clearing the draft', async () => {
        const clearComposerDraft = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            assistantBusy: true,
            inputLocked: true,
            inputValue: 'half written',
            clearComposerDraft,
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        await waitFor(() => {
            expect(result.current.wizardOverlay).toBe(true);
        });
        expect(clearComposerDraft).not.toHaveBeenCalled();
        expect(result.current.taskConfig.disabled).toBe(false);
    });

    it('parks an unsent draft when a turn is running before any transcript exists', async () => {
        const showComposerText = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            assistantBusy: true,
            localGuideVisible: false,
            activeChatVisible: false,
            inputValue: 'follow up',
            getTabState: () => ({ history: [] }),
            showComposerText,
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        await waitFor(() => {
            expect(result.current.wizardOverlay).toBe(true);
        });

        act(() => {
            result.current.dismissWizardOverlay();
        });
        expect(showComposerText).toHaveBeenCalledWith('follow up');
    });

    it('does not leave the guide when Enter is pressed with an empty composer', async () => {
        const handleSend = vi.fn();
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '   ',
            handleSend,
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).not.toHaveBeenCalled();
        expect(create).not.toHaveBeenCalled();
    });

    it('creates a task from an attachment when the guide has no typed text', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/file' });
        const handleSend = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                handleSend,
                pendingAttachments: [{ filePath: 'D:/cases/contract.pdf' }],
            })));
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: 'contract.pdf' }));
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toContain('D:/cases/contract.pdf');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('returns covered attachments to the conversation after the new task is created', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/new' });
        const attachment = { filePath: 'D:/notes/a.txt' };
        const replacePendingAttachments = vi.fn();
        const replaceSelectedFilePaths = vi.fn();
        const showComposerText = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            assistantBusy: true,
            inputLocked: true,
            inputValue: 'follow up',
            pendingAttachments: [attachment],
            selectedFilePaths: ['D:/picked/spec.md'],
            replacePendingAttachments,
            replaceSelectedFilePaths,
            showComposerText,
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        await waitFor(() => expect(result.current.wizardOverlay).toBe(true));

        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(showComposerText).toHaveBeenCalledWith('follow up');
        expect(replacePendingAttachments).toHaveBeenCalledWith([attachment]);
        expect(replaceSelectedFilePaths).toHaveBeenCalledWith(['D:/picked/spec.md']);
        create.mockReset();
    });

    it('puts a scheduled new task on the plan list instead of starting it', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        const schedule = CreateRunWindowTask as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        schedule.mockReset();
        schedule.mockResolvedValue('rw-1');
        const showAlert = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '夜间整理笔记',
            showAlert,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(defaultTaskDraft(), {
                mode: 'scheduled',
                startAt: '2099-01-02T01:00',
                endAt: '2099-01-02T06:30',
            }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(schedule).toHaveBeenCalled());
        expect(create).not.toHaveBeenCalled();
        expect(schedule.mock.calls[0]?.[0]).toEqual(expect.objectContaining({
            prompt: '夜间整理笔记',
            startAt: '2099-01-02T01:00',
            endAt: '2099-01-02T06:30',
        }));
        expect(showAlert).toHaveBeenCalledWith(
            '定时任务「夜间整理笔记」已经创建，将于 2099-01-02 01:00 启动。\n2099-01-02 06:30 如果任务未完成，将暂停。',
            '定时任务已创建',
        );
    });

    it('refuses to schedule a coding task without a local directory', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        const schedule = CreateRunWindowTask as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        schedule.mockReset();
        schedule.mockResolvedValue('rw-1');
        const showAlert = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '夜间重构模块',
            showAlert,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(withTaskType(defaultTaskDraft(), 'coding'), {
                mode: 'scheduled',
                startAt: '2099-01-02T01:00',
                endAt: '',
            }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(schedule).not.toHaveBeenCalled();
        expect(create).not.toHaveBeenCalled();
        expect(result.current.taskConfig.error).toContain('工作目录');
    });

    it('does not create another scheduled task while the confirmation is open', async () => {
        const schedule = CreateRunWindowTask as unknown as ReturnType<typeof vi.fn>;
        const handleSend = vi.fn();
        schedule.mockReset();
        let resolveAlert: () => void = () => {};
        schedule.mockResolvedValue('rw-1');
        const showAlert = vi.fn(() => new Promise<void>((resolve) => {
            resolveAlert = resolve;
        }));
        const clearComposerDraft = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '夜间整理笔记',
            showAlert,
            handleSend,
            clearComposerDraft,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(defaultTaskDraft(), {
                mode: 'scheduled',
                startAt: '2099-01-02T01:00',
                endAt: '',
            }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(showAlert).toHaveBeenCalledTimes(1));
        expect(schedule).toHaveBeenCalledTimes(1);
        expect(clearComposerDraft).not.toHaveBeenCalled();

        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        expect(schedule).toHaveBeenCalledTimes(1);
        expect(handleSend).not.toHaveBeenCalled();

        await act(async () => {
            resolveAlert();
        });
        await waitFor(() => expect(clearComposerDraft).toHaveBeenCalled());
        expect(result.current.taskConfig.draft.runWindow?.mode).toBe('immediate');
    });

    it('creates a task when the guide send types /goal', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/typed-goal' });
        const handleSend = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                inputValue: '/goal 整理周报',
                handleSend,
            })));
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '整理周报' }));
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toBe('/goal 整理周报');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('keeps /goal status inside a project task', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: false,
            activeTab: { id: 'task-2', type: 'project' },
            inputValue: '/goal status',
            handleSend,
            getTabs: () => [{ id: 'tab-1', type: 'local' }, { id: 'task-2', type: 'project' }],
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(create).not.toHaveBeenCalled();
    });

    it('creates a task when the guide send is in compose mode', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/goal' });
        const handleSend = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                composeAction: 'goal',
                inputValue: '整理周报',
                handleSend,
            })));
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '整理周报' }));
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toBe('/goal 整理周报');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('does not create a task for a reset command typed under compose mode', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            composeAction: 'goal',
            inputValue: '/clear',
            handleSend,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(create).not.toHaveBeenCalled();
    });

    it('creates a goal task when a welcome card is sent in compose mode', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/goal-card' });
        const handleWelcomePromptSend = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                composeAction: 'goal',
                handleWelcomePromptSend,
            })));
            await act(async () => {
                await result.current.handleWelcomePromptSendWithTaskConfig('整理周报');
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleWelcomePromptSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '整理周报' }));
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toBe('/goal 整理周报');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('applies compose mode when a welcome card stays on the current page', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleWelcomePromptSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: false,
            localGuideVisible: false,
            composeAction: 'goal',
            handleWelcomePromptSend,
        })));
        await act(async () => {
            await result.current.handleWelcomePromptSendWithTaskConfig('整理周报');
        });
        expect(handleWelcomePromptSend).toHaveBeenCalledWith('/goal 整理周报', undefined);
        expect(create).not.toHaveBeenCalled();
    });

    it('routes a fullwidth slash welcome card to the command path', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleWelcomePromptSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            handleWelcomePromptSend,
        })));
        await act(async () => {
            await result.current.handleWelcomePromptSendWithTaskConfig('／clear');
        });
        expect(handleWelcomePromptSend).toHaveBeenCalledWith('/clear', undefined);
        expect(create).not.toHaveBeenCalled();
    });

    it('does not create a task for a fullwidth reset command on the guide', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '／clear',
            handleSend,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(handleSend.mock.calls[0]).toEqual([]);
        expect(create).not.toHaveBeenCalled();
    });

    it('sends /branch on the guide instead of creating a task', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '/branch 3',
            handleSend,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(handleSend.mock.calls[0]).toEqual([]);
        expect(create).not.toHaveBeenCalled();
    });

    it('sends a bare /branch list command on the guide', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '／branch',
            handleSend,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(create).not.toHaveBeenCalled();
    });

    it('creates a task for /branches typed on the guide', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/branches' });
        const handleSend = vi.fn();
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                localGuideVisible: true,
                inputValue: '/branches',
                handleSend,
            })));
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalledWith(expect.objectContaining({ name: '/branches' })));
            expect(handleSend).not.toHaveBeenCalled();
        } finally {
            create.mockReset();
        }
    });

    it('creates a task for /hop typed on the cover over another task', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/hop-weather' });
        const handleSend = vi.fn();
        const clearGuideDraft = vi.fn();
        const showComposerText = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        const guide = { current: { value: '/hop run 北京天气', focus() {} } as HTMLTextAreaElement };
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                isLocalTabActive: false,
                activeTab: { id: 'task-2', type: 'project' },
                inputValue: 'covered draft',
                guideInputValue: '/hop run 北京天气',
                guideInputRef: guide,
                handleSend,
                clearGuideDraft,
                showComposerText,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            })));

            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });
            expect(result.current.wizardOverlay).toBe(true);

            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());

            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '北京天气' }));
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toBe('/hop run 北京天气');
            expect(result.current.wizardOverlay).toBe(false);
            expect(clearGuideDraft).toHaveBeenCalled();
            expect(showComposerText).not.toHaveBeenCalled();
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('creates a task for a fullwidth /hop typed on the cover', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/hop-weather' });
        const handleSend = vi.fn();
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                isLocalTabActive: false,
                activeTab: { id: 'task-2', type: 'project' },
                guideInputValue: '／hop run 北京天气',
                handleSend,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            })));
            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '北京天气' }));
            expect(result.current.wizardOverlay).toBe(false);
        } finally {
            create.mockReset();
        }
    });

    it('creates a task for a /hop welcome card on the cover without clearing the other composer', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/hop-card' });
        const handleSend = vi.fn();
        const handleWelcomePromptSend = vi.fn();
        const clearComposerDraft = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                isLocalTabActive: false,
                activeTab: { id: 'task-2', type: 'project' },
                inputValue: 'covered draft',
                handleSend,
                handleWelcomePromptSend,
                clearComposerDraft,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            })));
            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });
            await act(async () => {
                await result.current.handleWelcomePromptSendWithTaskConfig('/hop run 北京天气');
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(handleWelcomePromptSend).not.toHaveBeenCalled();
            expect(clearComposerDraft).not.toHaveBeenCalled();
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toBe('/hop run 北京天气');
            expect(result.current.wizardOverlay).toBe(false);
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('sends a reset welcome card from the cover without clearing the other composer', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const handleWelcomePromptSend = vi.fn();
        const clearComposerDraft = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: false,
            activeTab: { id: 'task-2', type: 'project' },
            inputValue: 'covered draft',
            handleSend,
            handleWelcomePromptSend,
            clearComposerDraft,
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
        })));
        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        await act(async () => {
            await result.current.handleWelcomePromptSendWithTaskConfig('/clear');
        });
        expect(handleSend).toHaveBeenCalledWith('/clear');
        expect(handleWelcomePromptSend).not.toHaveBeenCalled();
        expect(clearComposerDraft).not.toHaveBeenCalled();
        expect(create).not.toHaveBeenCalled();
        expect(result.current.wizardOverlay).toBe(false);
    });

    it('sends /branch from the cover into the covered conversation', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const clearGuideDraft = vi.fn();
        const guide = { current: { value: '/branch 1', focus() {} } as HTMLTextAreaElement };
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: false,
            activeTab: { id: 'task-2', type: 'project' },
            inputValue: 'covered draft',
            guideInputValue: '/branch 1',
            guideInputRef: guide,
            handleSend,
            clearGuideDraft,
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
        })));
        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledWith('/branch 1');
        expect(clearGuideDraft).toHaveBeenCalled();
        expect(create).not.toHaveBeenCalled();
        expect(result.current.wizardOverlay).toBe(false);
    });

    it('sends a /branch welcome card on the local page', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleWelcomePromptSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            handleWelcomePromptSend,
        })));
        await act(async () => {
            await result.current.handleWelcomePromptSendWithTaskConfig('／branch 2');
        });
        expect(handleWelcomePromptSend).toHaveBeenCalledWith('/branch 2', undefined);
        expect(create).not.toHaveBeenCalled();
    });

    it('returns to the covered local conversation after a slash command', async () => {
        const handleSend = vi.fn();
        const showComposerText = vi.fn();
        const input = { current: { value: 'follow up', focus() {} } as HTMLTextAreaElement };
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: true,
            assistantBusy: true,
            inputRef: input,
            inputValue: 'follow up',
            handleSend,
            showComposerText,
            getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
        })));
        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        input.current.value = '/clear';
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(handleSend.mock.calls[0]).toEqual([]);
        expect(result.current.wizardOverlay).toBe(false);
        expect(showComposerText).toHaveBeenCalledWith('follow up');
    });

    it('creates a task when /hop is typed in the standing 新建任务 conversation', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/hop-standing' });
        const handleSend = vi.fn();
        const launches: CustomEvent[] = [];
        const listener = (event: Event) => launches.push(event as CustomEvent);
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                isLocalTabActive: true,
                localGuideVisible: false,
                inputValue: '/hop run 北京天气',
                handleSend,
                getTabState: () => ({ history: [{ role: 'user', content: 'earlier' }] }),
            })));
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '北京天气' }));
            expect(String((launches.at(-1)?.detail as { initialMessage?: string })?.initialMessage || '')).toBe('/hop run 北京天气');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, listener);
            create.mockReset();
        }
    });

    it('creates a task for ordinary text left on the standing 新建任务 page', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockResolvedValue({ projectPath: 'D:/tasks/from-guide' });
        const handleSend = vi.fn();
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                isLocalTabActive: true,
                localGuideVisible: false,
                inputValue: '查一下北京天气',
                handleSend,
                getTabState: () => ({ history: [{ role: 'user', content: 'earlier' }] }),
            })));
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(create).toHaveBeenCalled());
            expect(handleSend).not.toHaveBeenCalled();
            expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ name: '查一下北京天气' }));
        } finally {
            create.mockReset();
        }
    });

    it('keeps /hop inside a project task', async () => {
        const create = CreateTaskUnified as unknown as ReturnType<typeof vi.fn>;
        create.mockClear();
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: false,
            activeTab: { id: 'task-2', type: 'project' },
            inputValue: '/hop run 北京天气',
            handleSend,
            getTabs: () => [{ id: 'tab-1', type: 'local' }, { id: 'task-2', type: 'project' }],
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalledTimes(1);
        expect(create).not.toHaveBeenCalled();
    });

    it('opens the wizard over a running conversation without clearing it', async () => {
        let wizard = false;
        const saveTabState = vi.fn((_id: string, patch: { newTaskWizard: boolean }) => {
            wizard = patch.newTaskWizard;
        });
        const clearComposerDraft = vi.fn();
        const setQueueInteractionStarted = vi.fn();
        const setEditingEntryId = vi.fn();
        const showComposerText = vi.fn();
        const replacePendingAttachments = vi.fn();
        const replaceSelectedFilePaths = vi.fn();
        const blockedSpy = vi.fn();
        const attachment = { fileName: 'note.txt' };
        window.addEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, blockedSpy);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                assistantBusy: true,
                inputLocked: true,
                inputValue: 'follow up',
                pendingAttachments: [attachment],
                selectedFilePaths: ['D:/picked/spec.md'],
                showComposerText,
                replacePendingAttachments,
                replaceSelectedFilePaths,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }], newTaskWizard: wizard }),
                saveTabState,
                clearComposerDraft,
                setQueueInteractionStarted,
                setEditingEntryId,
            })));

            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });

            await waitFor(() => {
                expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: true });
            });
            expect(result.current.wizardOverlay).toBe(true);
            expect(result.current.taskConfig.disabled).toBe(false);
            expect(setQueueInteractionStarted).not.toHaveBeenCalled();
            expect(setEditingEntryId).not.toHaveBeenCalled();
            expect(clearComposerDraft).toHaveBeenCalledTimes(1);
            expect(blockedSpy).not.toHaveBeenCalled();

            act(() => {
                result.current.dismissWizardOverlay();
            });
            expect(result.current.wizardOverlay).toBe(false);
            expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: false });
            expect(showComposerText).toHaveBeenCalledWith('follow up');
            expect(replacePendingAttachments).toHaveBeenCalledWith([attachment]);
            expect(replaceSelectedFilePaths).toHaveBeenCalledWith(['D:/picked/spec.md']);
        } finally {
            window.removeEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, blockedSpy);
        }
    });

    it('covers a finished conversation instead of deleting it', async () => {
        const saveTabState = vi.fn();
        const showComposerText = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            assistantBusy: false,
            inputLocked: false,
            inputValue: 'next thought',
            getTabState: () => ({ history: [{ role: 'assistant', content: 'done' }] }),
            saveTabState,
            showComposerText,
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });

        expect(result.current.wizardOverlay).toBe(true);
        await waitFor(() => {
            expect(saveTabState).toHaveBeenCalledWith('tab-1', { newTaskWizard: true });
        });

        act(() => {
            result.current.dismissWizardOverlay();
        });
        expect(result.current.wizardOverlay).toBe(false);
        expect(showComposerText).toHaveBeenCalledWith('next thought');
    });

    it('explains itself instead of covering a live recording', async () => {
        const saveTabState = vi.fn();
        const blockedSpy = vi.fn();
        window.addEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, blockedSpy);
        try {
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
                assistantBusy: true,
                keepExecutionSurface: true,
                inputLocked: true,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
                saveTabState,
            })));

            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });

            await waitFor(() => {
                expect(blockedSpy).toHaveBeenCalled();
            });
            expect(saveTabState).not.toHaveBeenCalled();
            expect(result.current.wizardOverlay).toBe(false);
        } finally {
            window.removeEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, blockedSpy);
        }
    });

    it('leaves no stale wizard flag for non-busy input locks (e.g. recording)', async () => {
        const saveTabState = vi.fn();
        const blockedSpy = vi.fn();
        window.addEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, blockedSpy);
        try {
            renderHook(() => useTaskConfigWiring(makeOptions({
                inputLocked: true,
                assistantBusy: false,
                keepExecutionSurface: true,
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
                saveTabState,
            })));

            act(() => {
                window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            });

            await new Promise((resolve) => setTimeout(resolve, 10));
            expect(saveTabState).not.toHaveBeenCalled();
            expect(blockedSpy).not.toHaveBeenCalled();
        } finally {
            window.removeEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, blockedSpy);
        }
    });

    it('drops the cover when a remote or cloud task opens outside the tab strip', async () => {
        const showComposerText = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            assistantBusy: true,
            localGuideVisible: false,
            activeChatVisible: false,
            inputValue: 'follow up',
            getTabState: () => ({ history: [] }),
            showComposerText,
        })));

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        await waitFor(() => expect(result.current.wizardOverlay).toBe(true));

        act(() => {
            dismissNewTaskCover();
        });
        expect(result.current.wizardOverlay).toBe(false);
        expect(showComposerText).toHaveBeenCalledWith('follow up');
    });

    it('drops the cover when another assistant tab takes focus', async () => {
        const { result, rerender } = renderHook(
            ({ activeTab }) => useTaskConfigWiring(makeOptions({
                activeTab,
                isLocalTabActive: false,
                assistantBusy: true,
                inputValue: 'follow up',
                getTabs: () => [{ id: 'tab-1', type: 'local' }, { id: 'proj-1', type: 'project' }, { id: 'proj-2', type: 'project' }],
                getTabState: () => ({ history: [{ role: 'user', content: 'hi' }] }),
            })),
            { initialProps: { activeTab: { id: 'proj-1', type: 'project' } } },
        );

        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        await waitFor(() => expect(result.current.wizardOverlay).toBe(true));

        rerender({ activeTab: { id: 'proj-2', type: 'project' } });
        await waitFor(() => expect(result.current.wizardOverlay).toBe(false));
    });
});

describe('useTaskConfigWiring task type suggestion', () => {
    const suggest = SuggestNewTaskType as unknown as ReturnType<typeof vi.fn>;
    const suggestExpert = SuggestNewTaskExpert as unknown as ReturnType<typeof vi.fn>;

    afterEach(() => {
        cleanup();
        suggest.mockReset();
        suggest.mockResolvedValue({ suggested: '', confident: false });
        suggestExpert.mockReset();
        suggestExpert.mockResolvedValue({ expertId: '', confident: false });
        vi.mocked(CreateTaskUnified).mockReset();
        vi.mocked(CreateRunWindowTask).mockReset();
    });

    function guide(overrides?: Partial<TaskConfigWiringOptions>) {
        return makeOptions({
            localGuideVisible: true,
            inputValue: '修复登录空指针',
            ...overrides,
        });
    }

    it('creates a coding task when the user accepts the switch', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'local' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/fix' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(defaultTaskDraft(), 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).toHaveBeenCalledWith('修复登录空指针');
        expect(showConfirm).toHaveBeenCalledWith(
            expect.stringContaining('「编程」'),
            '改为编程任务？',
            expect.objectContaining({ confirmText: '改为编程', cancelText: '保持会话' }),
        );
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'coding_dev' }));
    });

    it('keeps the selected type and still creates when the user refuses', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'llm' });
        const showConfirm = vi.fn().mockResolvedValue(false);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'chat' }));
    });

    it('does not ask when the command already matches the selected type', async () => {
        suggest.mockResolvedValue({ suggested: 'chat', confident: true, source: 'local' });
        const showConfirm = vi.fn();
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '总结会议纪要',
            showConfirm,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'chat' }));
    });

    it('still creates the selected type when classification fails', async () => {
        suggest.mockRejectedValue(new Error('classifier down'));
        const showConfirm = vi.fn();
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'chat' }));
    });

    it('drops the cloud workspace when a coding switch is accepted, then needs a directory', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'local' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/code' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        act(() => {
            result.current.taskConfig.onDraftChange(withCloudWorkspace(defaultTaskDraft(), 'cws-1', '讲义'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        expect(showConfirm.mock.calls[0]?.[0]).toContain('云端工作区');
        // 云端退回本地默认后没有目录：编程任务被目录规则拦下，草稿落在本地。
        expect(create).not.toHaveBeenCalled();
        expect(result.current.taskConfig.error).toContain('工作目录');
        expect(result.current.taskConfig.draft.workspace).toEqual({ kind: 'local' });
    });

    it('switches a coding draft to chat and keeps the chosen directory', async () => {
        suggest.mockResolvedValue({ suggested: 'chat', confident: true, source: 'local' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/mail' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '写一封请假邮件',
            showConfirm,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(
                { ...defaultTaskDraft(), taskType: 'coding' },
                'D:/repo',
            ));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(showConfirm).toHaveBeenCalledWith(
            expect.stringContaining('「会话」'),
            '改为会话任务？',
            expect.objectContaining({ confirmText: '改为会话', cancelText: '保持编程' }),
        );
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            mode: 'chat',
            workingDir: 'D:/repo',
        }));
    });

    it('classifies the objective of a /goal command', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'local' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/goal' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '/goal 修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(defaultTaskDraft(), 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).toHaveBeenCalledWith('修复登录空指针');
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'coding_dev' }));
    });

    it('does not retype an expert task or a remote workspace', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'local' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/expert' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withExpert(defaultTaskDraft(), 'expert-1', '通用'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
        expect(suggestExpert).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();

        await waitFor(() => expect(result.current.taskConfig.sending).toBe(false));
        suggest.mockClear();
        create.mockClear();
        act(() => {
            result.current.taskConfig.onDraftChange(withRemoteWorkspace(defaultTaskDraft(), {
                host: 'dev.example',
                port: 22,
                user: 'me',
                password: 'secret',
                workDir: '/src',
            }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'remote_coding_dev' }));
    });

    it('does not classify a filename standing in for an empty composer', async () => {
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/file' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '',
            pendingAttachments: [{ filePath: 'D:/cases/contract.pdf' }],
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
    });

    it('stores the switched type on a scheduled task', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'llm' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const schedule = vi.mocked(CreateRunWindowTask);
        schedule.mockResolvedValue('rw-1' as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            showConfirm,
            showAlert: vi.fn(),
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(
                withLocalWorkspace(defaultTaskDraft(), 'D:/repo'),
                {
                    mode: 'scheduled',
                    startAt: '2099-01-02T01:00',
                    endAt: '',
                },
            ));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(schedule).toHaveBeenCalled());
        expect(vi.mocked(CreateTaskUnified)).not.toHaveBeenCalled();
        expect(schedule.mock.calls[0]?.[0]).toEqual(expect.objectContaining({
            draft: expect.objectContaining({ taskType: 'coding' }),
        }));
    });

    it('shows the session-type judgment before the switch prompt', async () => {
        let finish: (value: { suggested: string; confident: boolean; source: string }) => void = () => {};
        suggest.mockReturnValue(new Promise((resolve) => {
            finish = resolve;
        }));
        let answer: (accepted: boolean) => void = () => {};
        const showConfirm = vi.fn(() => new Promise<boolean>((resolve) => {
            answer = resolve;
        }));
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(result.current.taskConfig.classifyingType).toBe(true));
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create).not.toHaveBeenCalled();
        await act(async () => {
            finish({ suggested: 'coding', confident: true, source: 'llm' });
        });
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(result.current.taskConfig.classifyingType).toBe(false);
        expect(create).not.toHaveBeenCalled();
        await act(async () => {
            answer(false);
        });
        await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
        expect(create.mock.calls[0]?.[0]).toEqual(expect.objectContaining({ mode: 'chat' }));
    });

    it('holds the session-type status until the switch prompt', async () => {
        taskTypeStatusTiming.promptHoldMs = 640;
        vi.useFakeTimers();
        let finish: (value: { suggested: string; confident: boolean; source: string }) => void = () => {};
        suggest.mockReturnValue(new Promise((resolve) => {
            finish = resolve;
        }));
        const showConfirm = vi.fn(() => new Promise<boolean>(() => {}));
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
            await vi.advanceTimersByTimeAsync(0);
        });
        expect(suggest).toHaveBeenCalled();
        await act(async () => {
            await vi.advanceTimersByTimeAsync(159);
        });
        expect(result.current.taskConfig.classifyingType).toBe(false);
        await act(async () => {
            await vi.advanceTimersByTimeAsync(1);
        });
        expect(result.current.taskConfig.classifyingType).toBe(true);
        expect(showConfirm).not.toHaveBeenCalled();
        await act(async () => {
            finish({ suggested: 'coding', confident: true, source: 'llm' });
            await vi.advanceTimersByTimeAsync(0);
        });
        expect(showConfirm).not.toHaveBeenCalled();
        expect(result.current.taskConfig.classifyingType).toBe(true);
        await act(async () => {
            await vi.advanceTimersByTimeAsync(639);
        });
        expect(showConfirm).not.toHaveBeenCalled();
        await act(async () => {
            await vi.advanceTimersByTimeAsync(1);
        });
        expect(showConfirm).toHaveBeenCalledTimes(1);
        expect(result.current.taskConfig.classifyingType).toBe(false);
    });

    it('does not flash the session-type status when the reading agrees immediately', async () => {
        vi.useFakeTimers();
        suggest.mockResolvedValue({ suggested: 'chat', confident: true, source: 'local' });
        const showConfirm = vi.fn();
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '总结会议纪要',
            showConfirm,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
            await vi.advanceTimersByTimeAsync(0);
        });
        expect(result.current.taskConfig.classifyingType).toBe(false);
        expect(create).toHaveBeenCalled();
        await act(async () => {
            await vi.advanceTimersByTimeAsync(400);
        });
        expect(result.current.taskConfig.classifyingType).toBe(false);
        expect(showConfirm).not.toHaveBeenCalled();
    });

    it('a type pick during the reading skips the switch prompt', async () => {
        let finish: (value: { suggested: string; confident: boolean; source: string }) => void = () => {};
        suggest.mockReturnValue(new Promise((resolve) => {
            finish = resolve;
        }));
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(result.current.taskConfig.classifyingType).toBe(true));
        act(() => {
            result.current.taskConfig.onDraftChange(withUserChosenTaskType(result.current.taskConfig.draft, 'chat'));
        });
        await act(async () => {
            finish({ suggested: 'coding', confident: true, source: 'llm' });
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(showConfirm).not.toHaveBeenCalled();
        expect(result.current.taskConfig.classifyingType).toBe(false);
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'chat' }));
    });

    it('keeps a coding pick made while the expert reading is in flight', async () => {
        let finishExpert: (value: { expertId: string; expertName: string; confident: boolean; source: string }) => void = () => {};
        suggestExpert.mockReturnValue(new Promise((resolve) => {
            finishExpert = resolve;
        }));
        suggest.mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/code' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(suggestExpert).toHaveBeenCalled());
        act(() => {
            result.current.taskConfig.onDraftChange(withUserChosenTaskType(
                withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'),
                'coding',
            ));
        });
        await act(async () => {
            finishExpert({
                expertId: 'builtin-paper-translate',
                expertName: '论文翻译',
                confident: true,
                source: 'llm',
            });
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            expertId: 'builtin-paper-translate',
            expertName: '论文翻译',
            mode: 'coding_dev',
            workingDir: 'D:/repo',
        }));
    });

    it('skips session-type judgment when a type is picked and no expert fits', async () => {
        let finishExpert: (value: { expertId: string; expertName: string; confident: boolean; source: string }) => void = () => {};
        suggestExpert.mockReturnValue(new Promise((resolve) => {
            finishExpert = resolve;
        }));
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'llm' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(suggestExpert).toHaveBeenCalled());
        act(() => {
            result.current.taskConfig.onDraftChange(withUserChosenTaskType(result.current.taskConfig.draft, 'chat'));
        });
        await act(async () => {
            finishExpert({ expertId: '', expertName: '', confident: false, source: 'llm' });
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            expertId: '',
            mode: 'chat',
        }));
    });

    it('keeps a directory chosen while session-type judgment is in flight', async () => {
        let finish: (value: { suggested: string; confident: boolean; source: string }) => void = () => {};
        suggest.mockReturnValue(new Promise((resolve) => {
            finish = resolve;
        }));
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '总结会议纪要',
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(suggest).toHaveBeenCalled());
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(result.current.taskConfig.draft, 'D:/notes'));
        });
        await act(async () => {
            finish({ suggested: 'chat', confident: true, source: 'local' });
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            mode: 'chat',
            workingDir: 'D:/notes',
        }));
    });

    it('does not ask to switch type after an expert is chosen during the reading', async () => {
        let finish: (value: { suggested: string; confident: boolean; source: string }) => void = () => {};
        suggest.mockReturnValue(new Promise((resolve) => {
            finish = resolve;
        }));
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(suggest).toHaveBeenCalled());
        act(() => {
            result.current.taskConfig.onDraftChange(withExpert(result.current.taskConfig.draft, 'builtin-paper-translate', '论文翻译'));
        });
        await act(async () => {
            finish({ suggested: 'coding', confident: true, source: 'llm' });
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            expertId: 'builtin-paper-translate',
            expertName: '论文翻译',
            mode: 'chat',
        }));
    });

    it('does not judge the session type after the user picks one', async () => {
        suggest.mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/code' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        act(() => {
            result.current.taskConfig.onDraftChange(withUserChosenTaskType(
                withLocalWorkspace(defaultTaskDraft(), 'D:/repo'),
                'coding',
            ));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(result.current.taskConfig.classifyingType).toBe(false);
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'coding_dev' }));
    });

    it('does not judge the session type when the user confirms the default chat type', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'llm' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '修复登录空指针',
            showConfirm,
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withUserChosenTaskType(defaultTaskDraft(), 'chat'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ mode: 'chat' }));
    });

    it('does not create a second task while the type question is open', async () => {
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'local' });
        let answer: (accepted: boolean) => void = () => {};
        const showConfirm = vi.fn(() => new Promise<boolean>((resolve) => {
            answer = resolve;
        }));
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/one' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(defaultTaskDraft(), 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(create).not.toHaveBeenCalled();
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        expect(showConfirm).toHaveBeenCalledTimes(1);
        await act(async () => {
            answer(true);
        });
        await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
        expect(create.mock.calls[0]?.[0]).toEqual(expect.objectContaining({ mode: 'coding_dev' }));
    });
});

describe('useTaskConfigWiring expert suggestion', () => {
    const suggest = SuggestNewTaskType as unknown as ReturnType<typeof vi.fn>;
    const suggestExpert = SuggestNewTaskExpert as unknown as ReturnType<typeof vi.fn>;

    afterEach(() => {
        cleanup();
        suggest.mockReset();
        suggest.mockResolvedValue({ suggested: '', confident: false });
        suggestExpert.mockReset();
        suggestExpert.mockResolvedValue({ expertId: '', confident: false });
        vi.mocked(CreateTaskUnified).mockReset();
        vi.mocked(CreateRunWindowTask).mockReset();
    });

    function guide(overrides?: Partial<TaskConfigWiringOptions>) {
        return makeOptions({
            localGuideVisible: true,
            inputValue: '把这篇论文翻译成英文',
            ...overrides,
        });
    }

    it('creates the matching expert and does not ask about the session type', async () => {
        suggestExpert.mockResolvedValue({
            expertId: 'builtin-paper-translate',
            expertName: '论文翻译专家',
            confident: true,
            source: 'local',
        });
        suggest.mockResolvedValue({ suggested: 'coding', confident: true, source: 'local' });
        const showConfirm = vi.fn().mockResolvedValue(true);
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/translate' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({ showConfirm })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggestExpert).toHaveBeenCalledWith('把这篇论文翻译成英文');
        expect(suggest).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            expertId: 'builtin-paper-translate',
            expertName: '论文翻译专家',
        }));
    });

    it('stays on 通用 and still classifies the session type when no expert fits', async () => {
        suggestExpert.mockResolvedValue({ expertId: '', confident: false });
        suggest.mockResolvedValue({ suggested: 'chat', confident: true, source: 'local' });
        const showConfirm = vi.fn();
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/chat' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '北京今天天气',
            showConfirm,
        })));
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggest).toHaveBeenCalledWith('北京今天天气');
        expect(showConfirm).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            expertId: '',
            mode: 'chat',
        }));
    });

    it('does not classify an expert when a workflow or a cloud workspace is already chosen', async () => {
        suggestExpert.mockResolvedValue({
            expertId: 'builtin-pptx-maker',
            expertName: 'PPT 制作专家',
            confident: true,
        });
        const create = vi.mocked(CreateTaskUnified);
        create.mockResolvedValue({ projectPath: 'D:/tasks/flow' } as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide()));
        act(() => {
            result.current.taskConfig.onDraftChange(withWorkflow(defaultTaskDraft(), WORKFLOW_AUTO));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggestExpert).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({ expertId: '' }));

        await waitFor(() => expect(result.current.taskConfig.sending).toBe(false));
        suggestExpert.mockClear();
        create.mockClear();
        act(() => {
            result.current.taskConfig.onDraftChange(withCloudWorkspace(defaultTaskDraft(), 'cws-1', '讲义'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(create).toHaveBeenCalled());
        expect(suggestExpert).not.toHaveBeenCalled();
        expect(create.mock.calls.at(-1)?.[0]).toEqual(expect.objectContaining({
            expertId: '',
            mode: 'cloud',
        }));
    });

    it('stores the matched expert on a scheduled task', async () => {
        suggestExpert.mockResolvedValue({
            expertId: 'builtin-pptx-maker',
            expertName: 'PPT 制作专家',
            confident: true,
            source: 'llm',
        });
        const schedule = vi.mocked(CreateRunWindowTask);
        schedule.mockResolvedValue('rw-1' as never);
        const { result } = renderHook(() => useTaskConfigWiring(guide({
            inputValue: '做一个项目介绍PPT',
            showAlert: vi.fn(),
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(defaultTaskDraft(), {
                mode: 'scheduled',
                startAt: '2099-01-02T01:00',
                endAt: '',
            }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(schedule).toHaveBeenCalled());
        expect(vi.mocked(CreateTaskUnified)).not.toHaveBeenCalled();
        expect(suggest).not.toHaveBeenCalled();
        expect(schedule.mock.calls[0]?.[0]).toEqual(expect.objectContaining({
            draft: expect.objectContaining({
                expertId: 'builtin-pptx-maker',
                expertName: 'PPT 制作专家',
            }),
        }));
    });
});

describe('useTaskConfigWiring remote machine target', () => {
    const MACHINE = { grantId: 'g1', machineName: '办公电脑', online: true, operate: true };

    const publish = (machines: Array<typeof MACHINE>, selectedGrantId = 'g1') => {
        publishRemoteMachineTarget({ machines, selectedGrantId });
    };

    afterEach(() => {
        cleanup();
        publishRemoteMachineTarget({ machines: [], selectedGrantId: '' });
        bindRemoteTaskOpener(null);
        delete (window as unknown as { go?: unknown }).go;
        vi.mocked(CreateTaskUnified).mockReset();
    });

    it('falls back to local when the picked grant is downgraded to view-only', async () => {
        publish([MACHINE]);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));
        act(() => {
            result.current.taskConfig.onDraftChange(withMachine(defaultTaskDraft(), { grantId: 'g1', machineName: '办公电脑' }));
        });
        expect(result.current.taskConfig.draft.machine?.grantId).toBe('g1');
        act(() => {
            publish([{ ...MACHINE, operate: false }]);
        });
        await waitFor(() => expect(result.current.taskConfig.draft.machine).toBeNull());
    });

    it('falls back to local when the picked machine goes offline', async () => {
        publish([MACHINE]);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));
        act(() => {
            result.current.taskConfig.onDraftChange(withMachine(defaultTaskDraft(), { grantId: 'g1', machineName: '办公电脑' }));
        });
        act(() => {
            publish([{ ...MACHINE, online: false }]);
        });
        await waitFor(() => expect(result.current.taskConfig.draft.machine).toBeNull());
    });

    it('creates remotely and keeps local attachment paths out of the first message', async () => {
        const ops: Array<{ grantId: string; op: string; body: string }> = [];
        (window as unknown as { go: unknown }).go = {
            main: {
                App: {
                    RemoteControlOp: vi.fn(async (grantId: string, op: string, body: string) => {
                        ops.push({ grantId, op, body });
                        if (op === 'create_task') return JSON.stringify({ task: { project_path: 'D:/remote/task-1' } });
                        return '{}';
                    }),
                },
            },
        };
        const openSpy = vi.fn();
        bindRemoteTaskOpener(openSpy);
        publish([MACHINE]);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '分析这个文件',
            pendingAttachments: [{ filePath: 'D:/cases/contract.pdf' }],
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withMachine(defaultTaskDraft(), { grantId: 'g1', machineName: '办公电脑' }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(ops.some(o => o.op === 'create_task')).toBe(true));
        const send = ops.find(o => o.op === 'send_message');
        expect(send).toBeTruthy();
        expect(send?.grantId).toBe('g1');
        const body = JSON.parse(send?.body || '{}');
        expect(body.project_path).toBe('D:/remote/task-1');
        expect(String(body.text || '')).toContain('分析这个文件');
        expect(String(body.text || '')).not.toContain('D:/cases/contract.pdf');
        expect(openSpy).toHaveBeenCalledWith('g1', 'D:/remote/task-1');
        expect(vi.mocked(CreateTaskUnified)).not.toHaveBeenCalled();
    });

    it('create_task carries the chosen remote work_dir', async () => {
        const ops: Array<{ grantId: string; op: string; body: string }> = [];
        (window as unknown as { go: unknown }).go = {
            main: {
                App: {
                    RemoteControlOp: vi.fn(async (grantId: string, op: string, body: string) => {
                        ops.push({ grantId, op, body });
                        if (op === 'create_task') return JSON.stringify({ task: { project_path: 'D:/remote/task-2' } });
                        return '{}';
                    }),
                },
            },
        };
        bindRemoteTaskOpener(vi.fn());
        publish([MACHINE]);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            inputValue: '整理这个仓库',
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withMachine(defaultTaskDraft(), {
                grantId: 'g1', machineName: '办公电脑', workDir: 'D:/remote/repo',
            }));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(ops.some(o => o.op === 'create_task')).toBe(true));
        const create = ops.find(o => o.op === 'create_task');
        expect(JSON.parse(create?.body || '{}').work_dir).toBe('D:/remote/repo');
    });

    it('onListRemoteDirs calls the list_dirs op and returns the parsed listing', async () => {
        const listing = { path: 'D:/work', parent: 'D:/', dirs: [{ name: 'repo', path: 'D:/work/repo' }] };
        const op = vi.fn(async (_grantId: string, _op: string, _body: string) => JSON.stringify(listing));
        (window as unknown as { go: unknown }).go = { main: { App: { RemoteControlOp: op } } };
        publish([MACHINE]);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));
        const got = await result.current.taskConfig.onListRemoteDirs?.('g1', 'D:/work');
        expect(op).toHaveBeenCalledWith('g1', 'list_dirs', JSON.stringify({ path: 'D:/work' }));
        expect(got?.path).toBe('D:/work');
        expect(got?.dirs?.[0]?.name).toBe('repo');
    });

    it('onListRemoteDirs rejects a reply with no path (stale controlled build)', async () => {
        // Old controlled desktops answer list_dirs with an error or "{}"; an
        // empty listing must surface as a failure, not a dead "no subfolders" pane.
        (window as unknown as { go: unknown }).go = { main: { App: { RemoteControlOp: vi.fn(async () => '{}') } } };
        publish([MACHINE]);
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));
        const pending = result.current.taskConfig.onListRemoteDirs?.('g1', 'D:/work');
        expect(pending).toBeTruthy();
        await expect(pending).rejects.toThrow();
    });
});

describe('useTaskConfigWiring create-task link', () => {
    beforeEach(() => {
        vi.mocked(CreateTaskUnified).mockReset();
        vi.mocked(SuggestNewTaskType).mockReset();
        vi.mocked(SuggestNewTaskExpert).mockReset();
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: '', confident: false } as never);
        vi.mocked(SuggestNewTaskExpert).mockResolvedValue({ expertId: '', confident: false } as never);
    });

    afterEach(() => {
        cleanup();
    });

    function link(detail: Record<string, unknown>) {
        window.dispatchEvent(new CustomEvent(EVENT_OPEN_CREATE_TASK_LINK, { detail }));
    }

    it('opens the new-task page for local coding and does not create yet', () => {
        const order: string[] = [];
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: true,
            holdWizardComposer: () => order.push('hold'),
            clearComposerDraft: () => order.push('clear'),
            fillLocalComposer: (text) => order.push('fill:' + text),
        })));
        act(() => link({
            place: 'local', type: 'coding', command: 'build it',
            host: '', port: 0, user: '', password: '', workDir: '',
        }));
        expect(CreateTaskUnified).not.toHaveBeenCalled();
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(order).toEqual(['hold', 'clear', 'fill:build it']);
        expect(result.current.taskConfig.draft.taskType).toBe('coding');
        expect(result.current.taskConfig.draft.place).toBe('local');
    });

    it('creates a local chat without reclassifying the command', async () => {
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'coding', confident: true } as never);
        const showAlert = vi.fn();
        renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true, showAlert })));
        await act(async () => {
            link({
                place: 'local', type: 'chat', command: 'hello world',
                host: '', port: 0, user: '', password: '', workDir: '',
            });
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(SuggestNewTaskExpert).not.toHaveBeenCalled();
        expect(showAlert).not.toHaveBeenCalled();
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'chat' });
    });

    it('creates a remote coding task with the server fields', async () => {
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/remote' } as never);
        renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true })));
        await act(async () => {
            link({
                place: 'remote', type: 'coding', command: 'fix it',
                host: '10.0.0.8', port: 22, user: 'root', password: 'p@ss', workDir: '/srv/app',
            });
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({
            mode: 'remote_coding_dev',
            remote: { host: '10.0.0.8', port: 22, user: 'root', password: 'p@ss', workDir: '/srv/app' },
        });
    });

    it('reports a failed launch without dropping the admin type', async () => {
        vi.mocked(CreateTaskUnified).mockRejectedValue(new Error('disk full'));
        const showAlert = vi.fn();
        renderHook(() => useTaskConfigWiring(makeOptions({ localGuideVisible: true, showAlert })));
        await act(async () => {
            link({
                place: 'local', type: 'chat', command: 'hello world',
                host: '', port: 0, user: '', password: '', workDir: '',
            });
        });
        await waitFor(() => expect(showAlert).toHaveBeenCalled());
        expect(showAlert.mock.calls[0][0]).toContain('disk full');
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
    });

    it('prefills the guide box when the local tab is not the one on screen', () => {
        const guideInput = { value: '', focus: () => {} };
        const updateGuideDraft = vi.fn((text: string) => { guideInput.value = text; });
        renderHook(() => useTaskConfigWiring(makeOptions({
            isLocalTabActive: false,
            activeTab: { id: 'other', type: 'project' },
            getTabs: () => [{ id: 'local-1', type: 'local' }, { id: 'other', type: 'project' }],
            updateGuideDraft,
            guideInputRef: { current: guideInput as HTMLTextAreaElement },
        })));
        act(() => link({
            place: 'local', type: 'coding', command: 'build it',
            host: '', port: 0, user: '', password: '', workDir: '',
        }));
        expect(CreateTaskUnified).not.toHaveBeenCalled();
        expect(updateGuideDraft).toHaveBeenCalledWith('build it');
        expect(guideInput.value).toBe('build it');
    });

    function localCodingBox() {
        const input = { value: '', focus: () => {} };
        const options = makeOptions({
            localGuideVisible: true,
            inputRef: { current: input as HTMLTextAreaElement },
            fillLocalComposer: (text: string) => { input.value = text; },
            clearComposerDraft: () => { input.value = ''; },
        });
        return { input, options };
    }

    function openLocalCoding(command = 'build it') {
        window.dispatchEvent(new CustomEvent(EVENT_OPEN_CREATE_TASK_LINK, {
            detail: {
                place: 'local', type: 'coding', command,
                host: '', port: 0, user: '', password: '', workDir: '',
            },
        }));
    }

    it('keeps the admin coding type when the prefilled command is sent', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(SuggestNewTaskExpert).mockResolvedValue({ expertId: 'builtin-pptx-maker', name: 'PPT', confident: true } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const showConfirm = vi.fn().mockResolvedValue(true);
        const { input, options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ ...options, showConfirm })));
        act(() => openLocalCoding());
        expect(input.value).toBe('build it');
        input.value = '  build it  ';
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(SuggestNewTaskExpert).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'coding_dev' });
    });

    it('keeps the admin coding type when the prefilled command is a goal slash', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(SuggestNewTaskExpert).mockResolvedValue({ expertId: 'builtin-pptx-maker', name: 'PPT', confident: true } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const showConfirm = vi.fn().mockResolvedValue(true);
        const launched: Array<{ initialMessage?: string; agentMode?: string }> = [];
        const onLaunch = (event: Event) => {
            launched.push((event as CustomEvent).detail);
        };
        window.addEventListener(EVENT_OPEN_TASK_LAUNCH, onLaunch);
        try {
            const { input, options } = localCodingBox();
            const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ ...options, showConfirm })));
            act(() => openLocalCoding('/goal 整理周报'));
            expect(input.value).toBe('/goal 整理周报');
            input.value = '  /goal 整理周报  ';
            act(() => {
                result.current.taskConfig.onDraftChange(withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'));
            });
            await act(async () => {
                result.current.handleSendWithTaskConfig();
            });
            await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
            expect(SuggestNewTaskType).not.toHaveBeenCalled();
            expect(SuggestNewTaskExpert).not.toHaveBeenCalled();
            expect(showConfirm).not.toHaveBeenCalled();
            expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'coding_dev' });
            expect(launched[0]?.initialMessage).toBe('/goal 整理周报');
            expect(launched[0]?.agentMode).toBe('coding_dev');
        } finally {
            window.removeEventListener(EVENT_OPEN_TASK_LAUNCH, onLaunch);
        }
    });

    it('still skips classification when the same command is retried after a missing directory', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const { options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(options));
        act(() => openLocalCoding());
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(result.current.taskConfig.error).toContain('工作目录'));
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(CreateTaskUnified).not.toHaveBeenCalled();
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(SuggestNewTaskExpert).not.toHaveBeenCalled();
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'coding_dev' });
    });

    it('classifies again when the prefilled command is edited', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        const { input, options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(options));
        act(() => openLocalCoding());
        input.value = 'explain this';
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(SuggestNewTaskType).toHaveBeenCalledWith('explain this'));
        expect(SuggestNewTaskExpert).toHaveBeenCalledWith('explain this');
    });

    it('keeps a type the user picked and does not reclassify the prefilled command', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'coding', confident: true, source: 'llm' } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const showConfirm = vi.fn().mockResolvedValue(true);
        const { options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ ...options, showConfirm })));
        act(() => openLocalCoding());
        act(() => {
            result.current.taskConfig.onDraftChange(withUserChosenTaskType(result.current.taskConfig.draft, 'chat'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(showConfirm).not.toHaveBeenCalled();
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'chat' });
    });

    it('drops the lock when a later wizard seed replaces the draft', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const showConfirm = vi.fn().mockResolvedValue(false);
        const { input, options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ ...options, showConfirm })));
        act(() => openLocalCoding());
        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD, {
                detail: { taskType: 'coding', workspace: { kind: 'local', localPath: 'D:/repo' } },
            }));
        });
        expect(input.value).toBe('');
        input.value = 'build it';
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(SuggestNewTaskType).toHaveBeenCalledWith('build it'));
        expect(showConfirm).toHaveBeenCalled();
    });

    it('keeps the lock when 新建任务 is opened again without a new seed', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const { options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(options));
        act(() => openLocalCoding());
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'));
        });
        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'coding_dev' });
    });

    it('does not lock a command whose wizard open never landed', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const showConfirm = vi.fn().mockResolvedValue(false);
        const input = { value: '', focus: () => {} };
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({
            localGuideVisible: false,
            keepExecutionSurface: true,
            activeChatVisible: true,
            showConfirm,
            inputRef: { current: input as HTMLTextAreaElement },
            fillLocalComposer: (text: string) => { input.value = text; },
        })));
        act(() => openLocalCoding());
        expect(input.value).toBe('');
        expect(result.current.taskConfig.draft.taskType).toBe('chat');
        input.value = 'build it';
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(withTaskType(defaultTaskDraft(), 'coding'), 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(SuggestNewTaskType).toHaveBeenCalledWith('build it'));
        expect(showConfirm).toHaveBeenCalled();
    });

    it('keeps the admin coding type when that command is scheduled', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateRunWindowTask).mockResolvedValue('rw-1' as never);
        const { options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ ...options, showAlert: vi.fn() })));
        act(() => openLocalCoding());
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(
                withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'),
                { mode: 'scheduled', startAt: '2099-01-02T01:00', endAt: '' },
            ));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateRunWindowTask).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(SuggestNewTaskExpert).not.toHaveBeenCalled();
        expect(CreateTaskUnified).not.toHaveBeenCalled();
        expect(vi.mocked(CreateRunWindowTask).mock.calls[0]?.[0]).toEqual(expect.objectContaining({
            draft: expect.objectContaining({ taskType: 'coding' }),
        }));
    });

    it('keeps the admin coding type when a prefilled goal command is scheduled', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateRunWindowTask).mockReset();
        vi.mocked(CreateRunWindowTask).mockResolvedValue('rw-1' as never);
        const { options } = localCodingBox();
        const { result } = renderHook(() => useTaskConfigWiring(makeOptions({ ...options, showAlert: vi.fn() })));
        act(() => openLocalCoding('/goal 整理周报'));
        act(() => {
            result.current.taskConfig.onDraftChange(withRunWindow(
                withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'),
                { mode: 'scheduled', startAt: '2099-01-02T01:00', endAt: '' },
            ));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateRunWindowTask).toHaveBeenCalled());
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
        expect(SuggestNewTaskExpert).not.toHaveBeenCalled();
        expect(CreateTaskUnified).not.toHaveBeenCalled();
        expect(vi.mocked(CreateRunWindowTask).mock.calls[0]?.[0]).toEqual(expect.objectContaining({
            initialMessage: '/goal 整理周报',
            draft: expect.objectContaining({ taskType: 'coding' }),
        }));
    });

    function projectTabOptions(overrides?: Partial<TaskConfigWiringOptions>): TaskConfigWiringOptions {
        return makeOptions({
            isLocalTabActive: false,
            activeTab: { id: 'task-2', type: 'project' },
            getTabs: () => [{ id: 'local-1', type: 'local' }, { id: 'task-2', type: 'project' }],
            ...overrides,
        });
    }

    it('sends the project conversation after a local coding link cover is closed', () => {
        const handleSend = vi.fn();
        const { result } = renderHook(() => useTaskConfigWiring(projectTabOptions({
            inputValue: 'hello project',
            handleSend,
        })));
        act(() => openLocalCoding());
        expect(result.current.wizardOverlay).toBe(true);
        expect(result.current.taskConfig.draft.taskType).toBe('coding');
        act(() => {
            result.current.dismissWizardOverlay();
        });
        expect(result.current.wizardOverlay).toBe(false);
        expect(result.current.taskConfig.draft.taskType).toBe('chat');
        act(() => {
            result.current.handleSendWithTaskConfig();
        });
        expect(handleSend).toHaveBeenCalled();
        expect(CreateTaskUnified).not.toHaveBeenCalled();
        expect(SuggestNewTaskType).not.toHaveBeenCalled();
    });

    it('restores the draft that was under a local coding link cover', () => {
        const { result } = renderHook(() => useTaskConfigWiring(projectTabOptions()));
        act(() => {
            result.current.taskConfig.onDraftChange(withExpert(defaultTaskDraft(), 'expert-1', '通用'));
        });
        act(() => openLocalCoding());
        expect(result.current.taskConfig.draft.taskType).toBe('coding');
        expect(result.current.taskConfig.draft.expertId).toBeFalsy();
        act(() => {
            result.current.dismissWizardOverlay();
        });
        expect(result.current.taskConfig.draft.expertId).toBe('expert-1');
        expect(result.current.taskConfig.draft.taskType).toBe('chat');
    });

    it('classifies again after the local coding cover is closed', async () => {
        vi.mocked(SuggestNewTaskType).mockResolvedValue({ suggested: 'chat', confident: true, source: 'llm' } as never);
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const input = { value: 'build it', focus() {} };
        const { result } = renderHook(() => useTaskConfigWiring(projectTabOptions({
            inputRef: { current: input as HTMLTextAreaElement },
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(withTaskType(defaultTaskDraft(), 'coding'), 'D:/repo'));
        });
        act(() => openLocalCoding('build it'));
        act(() => {
            result.current.dismissWizardOverlay();
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(SuggestNewTaskType).toHaveBeenCalledWith('build it'));
    });

    it('does not put the covered draft back after the coding task is created', async () => {
        vi.mocked(CreateTaskUnified).mockResolvedValue({ projectPath: 'D:/tasks/banner' } as never);
        const guideInput = { value: '', focus() {} };
        const updateGuideDraft = vi.fn((text: string) => { guideInput.value = text; });
        const { result } = renderHook(() => useTaskConfigWiring(projectTabOptions({
            updateGuideDraft,
            guideInputRef: { current: guideInput as HTMLTextAreaElement },
        })));
        act(() => {
            result.current.taskConfig.onDraftChange(withExpert(defaultTaskDraft(), 'expert-1', '通用'));
        });
        act(() => openLocalCoding('build it'));
        expect(guideInput.value).toBe('build it');
        act(() => {
            result.current.taskConfig.onDraftChange(withLocalWorkspace(result.current.taskConfig.draft, 'D:/repo'));
        });
        await act(async () => {
            result.current.handleSendWithTaskConfig();
        });
        await waitFor(() => expect(CreateTaskUnified).toHaveBeenCalled());
        expect(vi.mocked(CreateTaskUnified).mock.calls[0][0]).toMatchObject({ mode: 'coding_dev' });
        act(() => {
            result.current.dismissWizardOverlay();
        });
        expect(result.current.taskConfig.draft.expertId).toBeFalsy();
        expect(result.current.taskConfig.draft.taskType).toBe('chat');
    });
});

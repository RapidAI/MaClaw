// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { __resetWorkspaceDirectoryCacheForTests } from '../../ai/CodePreviewWorkspace';
import { __resetCloudAgentWorkspaceDownloadsForTests, downloadCloudAgentProjectWorkspace } from '../../ai/remoteWorkspaceDownload';
import { abbreviateTaskFolderLabel, cloudWorkspaceNameMapFromEntitlement, countRunningTaskRows, groupTasksByWorkingDirectory, groupTasksIntoFolders, isStatsTabEngaged, layoutWorkdirEntries, newTaskSeedForWorkdirFolder, TASK_WORKDIR_PIN_STORAGE_KEY, isActiveTaskRow, isProjectTabOpen, localWorkspaceFolderName, normalizeTaskFolderOrder, reorderTaskListFolders, SidebarTaskManagement, sortTaskManagementItems, TASK_ARCHIVE_EXPANDED_STORAGE_KEY, TASK_ARCHIVE_STORAGE_KEY, TASK_FOLDER_COLLAPSE_STORAGE_KEY, TASK_FOLDER_ORDER_STORAGE_KEY, LEGACY_TASK_LIST_ORDER_STORAGE_KEY, TASK_WORKDIR_COLLAPSE_STORAGE_KEY, taskCreationLabel, taskRecentTimeLabel, taskHomeFolderKind, taskListFolderKind, taskListStatusKind, taskOrderKey, taskSecondaryLabelFor, taskStatusBucketFor, taskWorkdirCollapseKey, taskWorkingDirectoryIdentity, workflowStatusForTask, workflowStatusForTaskRow, workdirFolderTaskType } from '../SidebarTaskManagement';
import { listedTaskTitle } from '../../ai/describeTaskTitle';
import { draftFromWizardSeed } from '../../ai/task-config/taskDraft';
import { useState, type ComponentProps, type ReactElement } from 'react';
import { OpenProjectDirectory, SelectWorkingDir } from '../../../../wailsjs/go/main/App';
import { EventsEmit } from '../../../../wailsjs/runtime';
import { EVENT_NEW_TASK_WIZARD_BLOCKED, EVENT_OPEN_CLOUD_DRIVE, EVENT_OPEN_CREATE_CODING_TASK, EVENT_OPEN_NEW_TASK_WIZARD } from '../../../constants/events';
import { OPEN_SETTINGS_EVENT } from '../../../utils/settingsNavigation';
import { DialogProvider } from '../../CustomDialog';
import { requestCloudAgentListRefresh, resetCloudAssistantForTests } from '../cloudAgentAssistant';
import { noteCloudAgentsEnabled, resetCloudAgentsEnabledForTests } from '../cloudAgentAvailability';
import { cloudTaskPlaceSnapshot, resetCloudTaskPlaceForTests } from '../taskPlace';
import { CloudAgentFilesDialog } from '../CloudAgentFilesDialog';
import { remoteAssistantSessionSnapshot } from '../remoteAssistantSession';
import { __resetCloudWorkspaceDisplayNamesForTests, __resetCloudWorkspaceLeaseEnsureForTests, markCloudWorkspaceLeaseEnsured, rememberCloudWorkspaceDisplayName } from '../../ai/codingTaskMode';
import { __resetCloudWorkspaceTaskRestoreForTests } from '../../../utils/cloudWorkspaceTaskRestore';

const {
    openFileOrShowInFolderMock,
    openProjectDirectoryMock,
    selectWorkingDirMock,
    eventsEmitMock,
    cloudWorkspaceEntitlementMock,
    createCloudWorkspaceMock,
    provisionCloudWorkspaceTaskMock,
    cloudWorkspaceTaskProvisionStatusMock,
    completeCloudWorkspaceTaskProvisionMock,
    abortCloudWorkspaceTaskProvisionMock,
    renameCloudWorkspaceMock,
    deleteCloudWorkspaceMock,
    forceDeleteCloudWorkspaceMock,
    restoreCloudWorkspaceMock,
    restoreCloudWorkspaceTasksMock,
    prepareCloudWorkspaceMock,
    resumeCloudWorkspaceTaskMock,
    syncCloudWorkspaceFilesMock,
    getCodingWorkbenchDirectoryMock,
    deleteCodingWorkbenchEntryMock,
    downloadCloudAgentWorkspaceMock,
    cloudWorkspaceCacheDirMock,
    listExpertsMock,
    listLatexTemplatesMock,
    listManagedIndustryExpertsMock,
    getCloudWorkspaceShareMock,
    createCloudWorkspaceShareMock,
    stopCloudWorkspaceShareMock,
    updateCloudWorkspaceShareRecipientMock,
    removeCloudWorkspaceShareRecipientMock,
    copyTaskFilesToCloudWorkspaceMock,
    copyCloudWorkspaceTaskFilesToLocalMock,
    createCloudAgentMock,
    copyTaskFilesToCloudAgentMock,
    copyCloudAgentFilesToLocalMock,
    clearTransferredTaskFilesMock,
    retireTransferredLocalTaskMock,
    deleteCloudAgentMock,
    duplicateTaskMock,
    chooseFileCompanionFilesMock,
    showFileCompanionMock,
    getTaskTokenUsageMock,
} = vi.hoisted(() => {
    return {
        openFileOrShowInFolderMock: vi.fn(),
        openProjectDirectoryMock: vi.fn(),
        selectWorkingDirMock: vi.fn(),
        eventsEmitMock: vi.fn(),
        cloudWorkspaceEntitlementMock: vi.fn().mockResolvedValue({ enabled: false }),
        createCloudWorkspaceMock: vi.fn(),
        provisionCloudWorkspaceTaskMock: vi.fn(),
        cloudWorkspaceTaskProvisionStatusMock: vi.fn(),
        completeCloudWorkspaceTaskProvisionMock: vi.fn(),
        abortCloudWorkspaceTaskProvisionMock: vi.fn(),
        renameCloudWorkspaceMock: vi.fn(),
        deleteCloudWorkspaceMock: vi.fn(),
        forceDeleteCloudWorkspaceMock: vi.fn(),
        restoreCloudWorkspaceMock: vi.fn(),
        restoreCloudWorkspaceTasksMock: vi.fn().mockResolvedValue([]),
        prepareCloudWorkspaceMock: vi.fn().mockResolvedValue({ local_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a' }),
        resumeCloudWorkspaceTaskMock: vi.fn().mockResolvedValue({ working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces-readonly/tenant_default/cws_a' }),
        syncCloudWorkspaceFilesMock: vi.fn().mockResolvedValue({ local_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a' }),
        getCodingWorkbenchDirectoryMock: vi.fn().mockResolvedValue({ root: '', entries: [] }),
        deleteCodingWorkbenchEntryMock: vi.fn().mockResolvedValue(undefined),
        downloadCloudAgentWorkspaceMock: vi.fn().mockResolvedValue(''),
        cloudWorkspaceCacheDirMock: vi.fn().mockResolvedValue({ local_path: '' }),
        listExpertsMock: vi.fn().mockResolvedValue('[]'),
        listLatexTemplatesMock: vi.fn().mockResolvedValue('{"templates":[]}'),
        listManagedIndustryExpertsMock: vi.fn().mockResolvedValue('[]'),
        getCloudWorkspaceShareMock: vi.fn().mockResolvedValue({ recipients: [] }),
        createCloudWorkspaceShareMock: vi.fn().mockImplementation(async (_id: string, permission: string) => ({
            share_url: 'https://hub.example/hub/cloud-workspaces/shares/abc',
            token: 'abc',
            default_permission: permission || 'read',
            recipients: [],
        })),
        stopCloudWorkspaceShareMock: vi.fn().mockResolvedValue(undefined),
        updateCloudWorkspaceShareRecipientMock: vi.fn().mockResolvedValue(undefined),
        removeCloudWorkspaceShareRecipientMock: vi.fn().mockResolvedValue(undefined),
        copyTaskFilesToCloudWorkspaceMock: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
        copyCloudWorkspaceTaskFilesToLocalMock: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
        createCloudAgentMock: vi.fn().mockResolvedValue({ id: 'cag_new', name: 'Build dashboard', kind: 'session', status: 'idle' }),
        copyTaskFilesToCloudAgentMock: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
        copyCloudAgentFilesToLocalMock: vi.fn().mockResolvedValue({ files: 0, bytes: 0 }),
        clearTransferredTaskFilesMock: vi.fn().mockResolvedValue(undefined),
        retireTransferredLocalTaskMock: vi.fn().mockResolvedValue(undefined),
        deleteCloudAgentMock: vi.fn().mockResolvedValue(undefined),
        duplicateTaskMock: vi.fn().mockResolvedValue({
            project_path: 'D:/work/tasks/build-dashboard-copy',
            name: '（副本）Build dashboard',
            tags: ['task_management', 'task_copy'],
        }),
        chooseFileCompanionFilesMock: vi.fn().mockResolvedValue([]),
        showFileCompanionMock: vi.fn().mockResolvedValue(undefined),
        getTaskTokenUsageMock: vi.fn().mockResolvedValue({ project_path: '', estimated_tokens: 0 }),
    };
});

vi.mock('../../../../wailsjs/go/main/App', () => ({
    OpenFileOrShowInFolder: openFileOrShowInFolderMock,
    OpenProjectDirectory: openProjectDirectoryMock,
    SelectWorkingDir: selectWorkingDirMock,
    GetRemoteCodingTaskMeta: vi.fn().mockResolvedValue({ host: '10.0.0.8', user: 'ubuntu', port: 22, work_dir: '/app' }),
    UpdateRemoteCodingTaskMeta: vi.fn().mockResolvedValue(undefined),
    TestRemoteSSHConnection: vi.fn().mockResolvedValue('SSH ok'),
    CloudWorkspaceEntitlement: cloudWorkspaceEntitlementMock,
    CreateCloudWorkspace: createCloudWorkspaceMock,
    ProvisionCloudWorkspaceTask: provisionCloudWorkspaceTaskMock,
    CloudWorkspaceTaskProvisionStatus: cloudWorkspaceTaskProvisionStatusMock,
    CompleteCloudWorkspaceTaskProvision: completeCloudWorkspaceTaskProvisionMock,
    AbortCloudWorkspaceTaskProvision: abortCloudWorkspaceTaskProvisionMock,
    RenameCloudWorkspace: renameCloudWorkspaceMock,
    DeleteCloudWorkspace: deleteCloudWorkspaceMock,
    ForceDeleteCloudWorkspace: forceDeleteCloudWorkspaceMock,
    RestoreCloudWorkspace: restoreCloudWorkspaceMock,
    RestoreCloudWorkspaceTasks: restoreCloudWorkspaceTasksMock,
    CloudWorkspaceCacheDir: cloudWorkspaceCacheDirMock,
    PrepareCloudWorkspace: prepareCloudWorkspaceMock,
    ResumeCloudWorkspaceTask: resumeCloudWorkspaceTaskMock,
    SyncCloudWorkspaceFiles: syncCloudWorkspaceFilesMock,
    GetCodingWorkbenchDirectory: (...args: unknown[]) => getCodingWorkbenchDirectoryMock(...args),
    DeleteCodingWorkbenchEntry: (...args: unknown[]) => deleteCodingWorkbenchEntryMock(...args),
    DownloadCloudAgentWorkspace: (...args: unknown[]) => downloadCloudAgentWorkspaceMock(...args),
    GetCodingWorkbenchFilePreview: vi.fn(),
    GetCodingWorkbenchEntryProperties: vi.fn(),
    IsCodingWorkbenchVSCodeAvailable: vi.fn().mockResolvedValue(false),
    OpenCodingWorkbenchFileInVSCode: vi.fn(),
    OpenCodingWorkbenchFileLocally: vi.fn(),
    DownloadCodingWorkbenchEntry: vi.fn(),
    ExportLatexSubmissionZip: vi.fn(),
    ListExperts: listExpertsMock,
    ListLatexTemplates: listLatexTemplatesMock,
    ListManagedIndustryExperts: listManagedIndustryExpertsMock,
    GetCloudWorkspaceShare: getCloudWorkspaceShareMock,
    CreateCloudWorkspaceShare: createCloudWorkspaceShareMock,
    StopCloudWorkspaceShare: stopCloudWorkspaceShareMock,
    UpdateCloudWorkspaceShareRecipient: updateCloudWorkspaceShareRecipientMock,
    RemoveCloudWorkspaceShareRecipient: removeCloudWorkspaceShareRecipientMock,
    CopyTaskFilesToCloudWorkspace: copyTaskFilesToCloudWorkspaceMock,
    CopyCloudWorkspaceTaskFilesToLocal: copyCloudWorkspaceTaskFilesToLocalMock,
    CreateCloudAgent: createCloudAgentMock,
    CopyTaskFilesToCloudAgent: copyTaskFilesToCloudAgentMock,
    CopyCloudAgentFilesToLocal: copyCloudAgentFilesToLocalMock,
    ClearTransferredTaskFiles: clearTransferredTaskFilesMock,
    RetireTransferredLocalTask: retireTransferredLocalTaskMock,
    DeleteCloudAgent: deleteCloudAgentMock,
    DuplicateTask: duplicateTaskMock,
    ChooseFileCompanionFiles: (...args: unknown[]) => chooseFileCompanionFilesMock(...args),
    ShowFileCompanion: (...args: unknown[]) => showFileCompanionMock(...args),
    GetTaskTokenUsage: (...args: unknown[]) => getTaskTokenUsageMock(...args),
    LoadConfig: vi.fn().mockResolvedValue({}),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsEmit: eventsEmitMock,
    EventsOn: vi.fn(() => vi.fn()),
}));

const baseProject = {
    id: 'task-1',
    name: 'Build dashboard',
    project_path: 'D:/work/tasks/build-dashboard',
    preview: 'Recent task preview',
};

function renderTaskManagement(overrides: Partial<ComponentProps<typeof SidebarTaskManagement>> = {}) {
    const props: ComponentProps<typeof SidebarTaskManagement> = {
        lang: 'en',
        tasks: [baseProject],
        renamingTaskPath: null,
        setRenamingTaskPath: vi.fn(),
        renameValue: '',
        setRenameValue: vi.fn(),
        resumeTask: vi.fn(),
        createTask: vi.fn(),
        refreshTasks: vi.fn(),
        taskContextMenu: null,
        setTaskContextMenu: vi.fn(),
        renameTask: vi.fn(),
        pinTask: vi.fn(),
        hideTask: vi.fn(),
        // Cloud workspace tests exercise the legacy project-management surface
        // explicitly; production App wiring keeps this feature disabled.
        showCloudWorkspaceManagement: true,
        ...overrides,
    };
    const wrap = (node: ReactElement) => <DialogProvider>{node}</DialogProvider>;
    const view = render(wrap(<SidebarTaskManagement {...props} />));
    const rerenderWith = (next: Partial<ComponentProps<typeof SidebarTaskManagement>> = {}) => {
        Object.assign(props, next);
        view.rerender(wrap(<SidebarTaskManagement {...props} />));
    };
    return {
        ...props,
        container: view.container,
        rerender: (ui: ReactElement) => view.rerender(wrap(ui)),
        rerenderWith,
    };
}

/** Confirms the remove dialog opened by the task context menu (label follows lang). */
async function confirmRemoveDialog(labelText = 'Remove') {
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: labelText }));
}

function reactPropHandler(el: Element, name: string): ((event: { detail?: number; relatedTarget?: EventTarget | null; currentTarget?: unknown }) => void) | null {
    const key = Object.keys(el).find(item => item.startsWith('__reactProps$'));
    const props = key ? (el as unknown as Record<string, Record<string, unknown>>)[key] : null;
    const handler = props?.[name];
    return typeof handler === 'function'
        ? handler as (event: { detail?: number; relatedTarget?: EventTarget | null; currentTarget?: unknown }) => void
        : null;
}

function TaskRenameHarness({
    tasks,
    renameTask,
    resumeTask = vi.fn(),
}: {
    tasks: ComponentProps<typeof SidebarTaskManagement>['tasks'];
    renameTask: ComponentProps<typeof SidebarTaskManagement>['renameTask'];
    resumeTask?: ComponentProps<typeof SidebarTaskManagement>['resumeTask'];
}) {
    const [renamingTaskPath, setRenamingTaskPath] = useState<string | null>(null);
    const [renameValue, setRenameValue] = useState('');
    const [taskContextMenu, setTaskContextMenu] = useState<ComponentProps<typeof SidebarTaskManagement>['taskContextMenu']>(null);
    return (
        <SidebarTaskManagement
            lang="zh"
            tasks={tasks}
            renamingTaskPath={renamingTaskPath}
            setRenamingTaskPath={setRenamingTaskPath}
            renameValue={renameValue}
            setRenameValue={setRenameValue}
            resumeTask={resumeTask}
            createTask={vi.fn()}
            refreshTasks={vi.fn()}
            taskContextMenu={taskContextMenu}
            setTaskContextMenu={setTaskContextMenu}
            renameTask={renameTask}
            pinTask={vi.fn()}
            hideTask={vi.fn()}
        />
    );
}

/**
 * Opens the create-task dialog the way remaining entries do: the welcome
 * coding-card event. The header "新建任务" button now opens the assistant
 * wizard page instead (see EVENT_OPEN_NEW_TASK_WIZARD). The event carries a
 * mode prefill; reset it to the pristine default (local/chat).
 */
function openCreateDialog() {
    act(() => {
        window.dispatchEvent(new CustomEvent(EVENT_OPEN_CREATE_CODING_TASK, { detail: { mode: 'coding_dev' } }));
    });
    fireEvent.click(screen.getByTestId('task-workspace-kind-local'));
}

afterEach(async () => {
    resetCloudTaskPlaceForTests();
    resetCloudAgentsEnabledForTests();
    delete (window as unknown as { go?: unknown }).go;
    // Flush pending openEditRemoteDialog / save / test microtasks so unmount is quiet.
    await act(async () => {
        resetCloudAssistantForTests();
        await Promise.resolve();
    });
    eventsEmitMock.mockClear();
    selectWorkingDirMock.mockReset();
    openFileOrShowInFolderMock.mockReset();
    openProjectDirectoryMock.mockReset();
    openProjectDirectoryMock.mockResolvedValue(undefined);
    cloudWorkspaceEntitlementMock.mockReset();
    cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: false });
    createCloudWorkspaceMock.mockReset();
    provisionCloudWorkspaceTaskMock.mockReset();
    cloudWorkspaceTaskProvisionStatusMock.mockReset();
    completeCloudWorkspaceTaskProvisionMock.mockReset();
    abortCloudWorkspaceTaskProvisionMock.mockReset();
    renameCloudWorkspaceMock.mockReset();
    deleteCloudWorkspaceMock.mockReset();
    forceDeleteCloudWorkspaceMock.mockReset();
    restoreCloudWorkspaceMock.mockReset();
    restoreCloudWorkspaceTasksMock.mockReset();
    restoreCloudWorkspaceTasksMock.mockResolvedValue([]);
    prepareCloudWorkspaceMock.mockReset();
    prepareCloudWorkspaceMock.mockResolvedValue({ local_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a' });
    resumeCloudWorkspaceTaskMock.mockReset();
    resumeCloudWorkspaceTaskMock.mockResolvedValue({ working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces-readonly/tenant_default/cws_a' });
    syncCloudWorkspaceFilesMock.mockReset();
    syncCloudWorkspaceFilesMock.mockResolvedValue({ local_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a' });
    getCodingWorkbenchDirectoryMock.mockReset();
    getCodingWorkbenchDirectoryMock.mockResolvedValue({ root: '', entries: [] });
    deleteCodingWorkbenchEntryMock.mockReset();
    deleteCodingWorkbenchEntryMock.mockResolvedValue(undefined);
    downloadCloudAgentWorkspaceMock.mockReset();
    downloadCloudAgentWorkspaceMock.mockResolvedValue('');
    cloudWorkspaceCacheDirMock.mockReset();
    cloudWorkspaceCacheDirMock.mockResolvedValue({ local_path: '' });
    listExpertsMock.mockReset();
    listExpertsMock.mockResolvedValue('[]');
    listLatexTemplatesMock.mockReset();
    listLatexTemplatesMock.mockResolvedValue('{"templates":[]}');
    listManagedIndustryExpertsMock.mockReset();
    listManagedIndustryExpertsMock.mockResolvedValue('[]');
    __resetCloudWorkspaceDisplayNamesForTests();
    __resetCloudWorkspaceLeaseEnsureForTests();
    __resetCloudWorkspaceTaskRestoreForTests();
    localStorage.removeItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY);
    localStorage.removeItem(TASK_FOLDER_ORDER_STORAGE_KEY);
    localStorage.removeItem(TASK_ARCHIVE_STORAGE_KEY);
    localStorage.removeItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY);
    localStorage.removeItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY);
    document.getElementById('App')?.remove();
});

describe('isProjectTabOpen', () => {
    it('matches normalized path separators and drive case', () => {
        expect(isProjectTabOpen('D:/work/tasks/a', ['D:\\work\\tasks\\a'])).toBe(true);
        expect(isProjectTabOpen('d:/work/tasks/a', ['D:/work/tasks/a'])).toBe(true);
        expect(isProjectTabOpen('D:/work/tasks/a', ['D:/work/tasks/b'])).toBe(false);
        expect(isProjectTabOpen('D:/work/tasks/a', undefined)).toBe(false);
        expect(isProjectTabOpen('', ['D:/work/tasks/a'])).toBe(false);
        expect(isProjectTabOpen('E:/cache/tenant/cws-42', ['D:/old-cache/cws-42'], 'cws-42', [
            { projectPath: 'D:/old-cache/cws-42', cloudWorkspaceId: 'cws-42' },
        ])).toBe(true);
    });
});

describe('isActiveTaskRow', () => {
    it('highlights the matching project task and ignores other open tabs', () => {
        expect(isActiveTaskRow(baseProject, { projectPath: 'D:\\work\\tasks\\build-dashboard' })).toBe(true);
        expect(isActiveTaskRow(baseProject, { projectPath: 'D:/work/tasks/other' })).toBe(false);
        expect(isActiveTaskRow(baseProject, null)).toBe(false);
        expect(isActiveTaskRow(baseProject, {})).toBe(false);
    });

    it('highlights expert rows by expert id, not by a coincidental project path', () => {
        const expertTask = { ...baseProject, tags: ['task_management', 'source:expert:paper-review'] };
        expect(isActiveTaskRow(expertTask, { expertId: 'paper-review' })).toBe(true);
        expect(isActiveTaskRow(expertTask, { expertId: 'other' })).toBe(false);
        expect(isActiveTaskRow(expertTask, { projectPath: baseProject.project_path })).toBe(false);
        expect(isActiveTaskRow(baseProject, { expertId: 'paper-review' })).toBe(false);
    });

    it('highlights only the open LaTeX paper when several share the expert', () => {
        const older = { ...baseProject, project_path: 'D:/work/tasks/latex-1', tags: ['task_management', 'source:expert:builtin-latex-paper'] };
        const newer = { ...baseProject, project_path: 'D:/work/tasks/latex-2', tags: ['task_management', 'source:expert:builtin-latex-paper'] };
        const active = { expertId: 'builtin-latex-paper', projectPath: 'D:\\work\\tasks\\latex-2' };
        expect(isActiveTaskRow(newer, active)).toBe(true);
        expect(isActiveTaskRow(older, active)).toBe(false);
        expect(isActiveTaskRow(older, { expertId: 'builtin-latex-paper' })).toBe(true);
    });

    it('keys each task of the same expert by its own path', () => {
        const first = { ...baseProject, project_path: 'D:/tasks/expert-a', tags: ['task_management', 'source:expert:paper-review'] };
        const second = { ...baseProject, project_path: 'D:/tasks/expert-b', tags: ['task_management', 'source:expert:paper-review'] };
        expect(taskOrderKey(first)).toBe('path:D:/tasks/expert-a');
        expect(taskOrderKey(second)).toBe('path:D:/tasks/expert-b');
        // A legacy expert row without a path still has a stable identity.
        expect(taskOrderKey({ ...baseProject, project_path: '', tags: ['task_management', 'source:expert:paper-review'] })).toBe('expert:paper-review');
    });

    it('does not treat a copied task as the open source row', () => {
        const expert = { ...baseProject, tags: ['task_management', 'source:expert:paper-review'] };
        const expertCopy = { ...baseProject, project_path: 'D:/tasks/expert-copy', tags: ['task_management', 'source:expert:paper-review', 'task_copy'] };
        expect(isActiveTaskRow(expert, { expertId: 'paper-review' })).toBe(true);
        expect(isActiveTaskRow(expertCopy, { expertId: 'paper-review' })).toBe(false);
        expect(isActiveTaskRow(expertCopy, { projectPath: 'D:/tasks/expert-copy' })).toBe(true);

        const cloud = { ...baseProject, project_path: 'D:/tasks/cloud', tags: ['task_management', 'cloud_workspace:cws_a'] };
        const cloudCopy = { ...baseProject, project_path: 'D:/tasks/cloud-copy', tags: ['task_management', 'cloud_workspace:cws_a', 'task_copy'] };
        expect(taskOrderKey(cloud)).toBe('cloud:cws_a');
        expect(taskOrderKey(cloudCopy)).toBe('path:D:/tasks/cloud-copy');
        expect(isActiveTaskRow(cloud, { projectPath: 'D:/tasks/cloud', cloudWorkspaceId: 'cws_a' })).toBe(true);
        expect(isActiveTaskRow(cloudCopy, { projectPath: 'D:/tasks/cloud', cloudWorkspaceId: 'cws_a' })).toBe(false);
        const cachePath = 'E:/cache/cloud-workspaces/tenant/cws_a';
        const cloudOnCache = { ...cloud, working_dir: cachePath };
        const copyOnCache = { ...cloudCopy, working_dir: cachePath };
        expect(isActiveTaskRow(cloudOnCache, { projectPath: cachePath, cloudWorkspaceId: 'cws_a' })).toBe(true);
        expect(isActiveTaskRow(copyOnCache, { projectPath: cachePath, cloudWorkspaceId: 'cws_a' })).toBe(false);
        const extraOpen = { projectPath: 'D:/tasks/cloud-copy', cloudWorkspaceId: 'cws_a' };
        expect(isActiveTaskRow(copyOnCache, extraOpen)).toBe(true);
        expect(isActiveTaskRow(cloudOnCache, extraOpen)).toBe(false);
    });

    it('highlights a cloud workspace row even when resume rebound the tab onto a cache path', () => {
        const cloudTask = {
            ...baseProject,
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
            tags: ['task_management', 'cloud_workspace:cws_math'],
        };
        expect(isActiveTaskRow(cloudTask, {
            projectPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math/chapter-1.md',
        })).toBe(true);
        expect(isActiveTaskRow(cloudTask, {
            projectPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_other',
        })).toBe(false);
        expect(isActiveTaskRow(baseProject, {
            projectPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
        })).toBe(false);
        const cacheOnlyOnWorkDir = {
            ...baseProject,
            project_path: 'D:/work/tasks/math-book',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
        };
        expect(isActiveTaskRow(cacheOnlyOnWorkDir, {
            projectPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math/chapter-1.md',
        })).toBe(true);
        expect(isActiveTaskRow(cacheOnlyOnWorkDir, {
            projectPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
        })).toBe(true);
        const taggedOnly = {
            ...baseProject,
            project_path: 'D:/work/tasks/math-book',
            tags: ['task_management', 'cloud_workspace:cws_math'],
        };
        expect(isActiveTaskRow(taggedOnly, {
            projectPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
            cloudWorkspaceId: 'cws_math',
        })).toBe(true);
    });

    it('does not highlight sibling tasks that merely share a local working_dir', () => {
        const direct = {
            ...baseProject,
            id: 'probe-direct',
            name: 'Direct probe',
            project_path: 'D:/work/repo_probe',
            working_dir: 'D:/work/repo_probe',
        };
        const siblingA = {
            ...baseProject,
            id: 'probe-a',
            name: 'Probe A',
            project_path: 'C:/Users/me/.maclaw/data/tasks/probe-a',
            working_dir: 'D:/work/repo_probe',
        };
        const siblingB = {
            ...baseProject,
            id: 'probe-b',
            name: 'Probe B',
            project_path: 'C:/Users/me/.maclaw/data/tasks/probe-b',
            working_dir: 'D:/work/repo_probe',
        };
        expect(isActiveTaskRow(direct, { projectPath: 'D:/work/repo_probe' })).toBe(true);
        expect(isActiveTaskRow(siblingA, { projectPath: 'D:/work/repo_probe' })).toBe(false);
        expect(isActiveTaskRow(siblingB, { projectPath: 'D:/work/repo_probe' })).toBe(false);
    });
});

describe('countRunningTaskRows', () => {
    it('counts durable running rows and skips completed, paused and pending rows', () => {
        const running = { ...baseProject, id: 'r1', project_path: 'D:/work/tasks/r1', active_workflow: { status: 'running' } };
        const runningPhase = { ...baseProject, id: 'r2', project_path: 'D:/work/tasks/r2', active_workflow: { phase: 'executing plan' } };
        const completed = { ...baseProject, id: 'c1', project_path: 'D:/work/tasks/c1', active_workflow: { status: 'completed' } };
        const paused = { ...baseProject, id: 'p1', project_path: 'D:/work/tasks/p1', active_workflow: { status: 'paused' } };
        const pending = { ...baseProject, id: 'w1', project_path: 'D:/work/tasks/w1', active_workflow: { status: 'pending_review' } };
        expect(countRunningTaskRows([running, runningPhase, completed, paused, pending])).toBe(2);
    });

    it('treats detached busy runs as in progress even when the durable row is stale', () => {
        const stale = { ...baseProject, id: 's1', project_path: 'D:/work/tasks/stale', active_workflow: { status: 'pending' } };
        expect(countRunningTaskRows([stale])).toBe(0);
        expect(countRunningTaskRows([stale], { busyTaskRuns: { projectPaths: ['D:/work/tasks/stale'], expertIds: [] } })).toBe(1);
        const expertRow = { ...baseProject, id: 's2', project_path: 'D:/work/tasks/expert', tags: ['task_management', 'source:expert:paper-review'] };
        expect(countRunningTaskRows([expertRow], { busyTaskRuns: { projectPaths: [], expertIds: ['paper-review'] } })).toBe(1);
    });

    it('counts only the open task when several tasks share an expert', () => {
        const mongolian = { ...baseProject, id: 'm', project_path: 'D:/tasks/mongolian', name: '西里尔', tags: ['task_management', 'source:expert:book-writer'], active_workflow: { status: 'pending' } };
        const quantum = { ...baseProject, id: 'q', project_path: 'D:/tasks/quantum', name: '算子', tags: ['task_management', 'source:expert:book-writer'], active_workflow: { status: 'pending' } };
        const literacy = { ...baseProject, id: 'l', project_path: 'D:/tasks/literacy', name: '识字', tags: ['task_management', 'source:expert:book-writer'], active_workflow: { status: 'pending' } };
        const active = { expertId: 'book-writer', projectPath: 'D:/tasks/quantum' };
        expect(isActiveTaskRow(quantum, active)).toBe(true);
        expect(isActiveTaskRow(mongolian, active)).toBe(false);
        expect(isActiveTaskRow(literacy, active)).toBe(false);
        expect(countRunningTaskRows([mongolian, quantum, literacy], {
            activeAssistantTaskRunning: true,
            activeAssistantTask: active,
        })).toBe(1);
        expect(countRunningTaskRows([mongolian, quantum, literacy], {
            busyTaskRuns: { projectPaths: ['D:/tasks/quantum'], expertIds: [] },
        })).toBe(1);
    });

    it('counts only the busy task when sibling rows share a local working_dir', () => {
        const direct = { ...baseProject, id: 'd', project_path: 'D:/work/repo_probe', working_dir: 'D:/work/repo_probe', active_workflow: { status: 'pending' } };
        const siblingA = { ...baseProject, id: 'a', project_path: 'C:/Users/me/.maclaw/data/tasks/probe-a', working_dir: 'D:/work/repo_probe', active_workflow: { status: 'pending' } };
        const siblingB = { ...baseProject, id: 'b', project_path: 'C:/Users/me/.maclaw/data/tasks/probe-b', working_dir: 'D:/work/repo_probe', active_workflow: { status: 'pending' } };
        expect(countRunningTaskRows([direct, siblingA, siblingB], {
            busyTaskRuns: { projectPaths: ['D:/work/repo_probe'], expertIds: [] },
        })).toBe(1);
    });

    it("counts the visible assistant tab's run via the live signal", () => {
        const row = { ...baseProject, id: 'v1', project_path: 'D:/work/tasks/visible', active_workflow: { status: 'pending' } };
        expect(countRunningTaskRows([row], {
            activeAssistantTaskRunning: true,
            activeAssistantTask: { projectPath: 'D:\\work\\tasks\\visible' },
        })).toBe(1);
        expect(countRunningTaskRows([row], {
            activeAssistantTask: { projectPath: 'D:\\work\\tasks\\visible' },
        })).toBe(0);
    });

    it('matches a cloud row by workspace id when the busy path is the cache path', () => {
        const cloudRow = {
            ...baseProject,
            id: 'cw1',
            project_path: 'D:/work/tasks/math-book',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
        };
        expect(countRunningTaskRows([cloudRow], {
            busyTaskRuns: { projectPaths: ['C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math/chapter-1.md'], expertIds: [] },
        })).toBe(1);
        expect(countRunningTaskRows([cloudRow], {
            busyTaskRuns: { projectPaths: ['C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_other/chapter-1.md'], expertIds: [] },
        })).toBe(0);
        const cache = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math';
        const copy = {
            ...cloudRow,
            id: 'cw-copy',
            project_path: 'D:/work/tasks/math-book-copy',
            tags: ['task_management', 'cloud_workspace:cws_math', 'task_copy'],
            working_dir: cache,
        };
        expect(countRunningTaskRows([cloudRow, copy], {
            busyTaskRuns: { projectPaths: [cache], expertIds: [] },
        })).toBe(1);
        expect(countRunningTaskRows([cloudRow, copy], {
            activeAssistantTaskRunning: true,
            activeAssistantTask: { projectPath: 'D:/work/tasks/math-book-copy', cloudWorkspaceId: 'cws_math' },
        })).toBe(1);
    });

    it('returns zero for an empty list', () => {
        expect(countRunningTaskRows([])).toBe(0);
    });
});

describe('taskSecondaryLabelFor', () => {
    const cloudTask = {
        name: '长江学者申请',
        preview: '长江学者申请',
        project_path: 'D:/work/tasks/cloud-named',
        tags: ['task_management', 'cloud_workspace:cws_named'],
    };

    it('keeps a local task preview unchanged', () => {
        expect(taskSecondaryLabelFor(baseProject)).toBe('Recent task preview');
    });

    it('shows the Hub workspace name under a renamed cloud task', () => {
        const names = cloudWorkspaceNameMapFromEntitlement({
            workspaces: [{ id: 'cws_named', name: '长江学者课题申请材料' }],
            deleted: [],
        });
        expect(taskSecondaryLabelFor(cloudTask, names)).toBe('长江学者课题申请材料');
    });

    it('prefers the workspace name over a distinct preview snippet', () => {
        const names = new Map([['cws_named', '标书项目']]);
        expect(taskSecondaryLabelFor({
            ...cloudTask,
            preview: '最近编辑了投标文件',
        }, names)).toBe('标书项目');
    });

    it('reads recently deleted workspace names', () => {
        const names = cloudWorkspaceNameMapFromEntitlement({
            workspaces: [],
            deleted: [{ id: 'cws_named', name: '旧标书工作区' }],
        });
        expect(taskSecondaryLabelFor(cloudTask, names)).toBe('旧标书工作区');
    });

    it('uses the remembered display name when entitlement is empty', () => {
        rememberCloudWorkspaceDisplayName('cws_named', '缓存工作区名');
        expect(taskSecondaryLabelFor(cloudTask, new Map())).toBe('缓存工作区名');
    });

    it('lets an active workspace name win over a deleted alias', () => {
        const names = cloudWorkspaceNameMapFromEntitlement({
            workspaces: [{ id: 'cws_named', name: '当前名' }],
            deleted: [{ id: 'cws_named', name: '已删除名' }],
        });
        expect(names.get('cws_named')).toBe('当前名');
        expect(taskSecondaryLabelFor(cloudTask, names)).toBe('当前名');
    });

    it('does not leak a workspace id or task preview when the Hub name is unknown', () => {
        expect(taskSecondaryLabelFor({
            ...cloudTask,
            name: '新建云端工作区任务',
            preview: '新建云端工作区任务',
            tags: ['task_management', 'cloud_workspace:cws_offline'],
        }, new Map())).toBe('');
        expect(taskSecondaryLabelFor({
            ...cloudTask,
            preview: '最近编辑了投标文件',
        }, new Map())).toBe('');
    });

    it('resolves the workspace name from a cache path when tags are missing', () => {
        const names = new Map([['cws_named', '标书项目']]);
        expect(taskSecondaryLabelFor({
            preview: '长江学者申请',
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_named',
        }, names)).toBe('标书项目');
    });

    it('does not show a cache path when the cloud workspace id cannot be parsed', () => {
        expect(taskSecondaryLabelFor({
            preview: '最近编辑了投标文件',
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/',
        })).toBe('');
    });

    it('keeps a local path fallback when the preview is empty', () => {
        expect(taskSecondaryLabelFor({
            preview: '',
            project_path: 'D:/work/tasks/build-dashboard',
        })).toBe('D:/work/tasks/build-dashboard');
    });
});

describe('SidebarTaskManagement', () => {
    it('keeps the assistant task pane disconnected from cloud project management', () => {
        renderTaskManagement({ showCloudWorkspaceManagement: false });

        expect(cloudWorkspaceEntitlementMock).not.toHaveBeenCalled();
        expect(screen.queryByTestId('task-cloud-overview')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-list')).toBeNull();
        expect(screen.getByTestId('task-cloud-drive').getAttribute('aria-label')).toBe('Cloud drive');
    });

    it('opens the cloud drive from the toolbar with a disk icon, not the workspace cloud', async () => {
        renderTaskManagement({ lang: 'zh' });
        await act(async () => {
            await Promise.resolve();
        });

        const driveButton = screen.getByTestId('task-cloud-drive');
        const workspaceButton = screen.getByTestId('task-cloud-overview');
        expect(driveButton.getAttribute('aria-label')).toBe('云盘');
        expect(driveButton.getAttribute('title')).toBe('云盘，与手机端共享');
        expect(driveButton.closest('.mc-task-pane__tool-group')).toBe(workspaceButton.closest('.mc-task-pane__tool-group'));
        expect(screen.getByTestId('task-pane-new-task-wizard').contains(driveButton)).toBe(false);
        expect(driveButton.querySelector('ellipse')).toBeTruthy();
        expect(workspaceButton.querySelector('ellipse')).toBeNull();
        const drivePaths = Array.from(driveButton.querySelectorAll('path')).map(node => node.getAttribute('d')).join('|');
        const workspacePaths = Array.from(workspaceButton.querySelectorAll('path')).map(node => node.getAttribute('d')).join('|');
        expect(drivePaths).not.toBe(workspacePaths);

        const listener = vi.fn();
        window.addEventListener(EVENT_OPEN_CLOUD_DRIVE, listener);
        try {
            fireEvent.click(driveButton);
            expect(listener).toHaveBeenCalledTimes(1);
        } finally {
            window.removeEventListener(EVENT_OPEN_CLOUD_DRIVE, listener);
        }
        expect(screen.queryByTestId('task-cloud-overview-dialog')).toBeNull();
    });

    it('opens the knowledge base from the toolbar gap beside New Task', async () => {
        renderTaskManagement({ lang: 'zh' });
        await act(async () => {
            await Promise.resolve();
        });

        const knowledgeButton = screen.getByTestId('task-knowledge');
        const createButton = screen.getByTestId('task-pane-new-task-wizard');
        const driveButton = screen.getByTestId('task-cloud-drive');
        expect(knowledgeButton.getAttribute('aria-label')).toBe('知识库');
        expect(knowledgeButton.getAttribute('title')).toBe('打开知识库');
        expect(knowledgeButton.classList.contains('mc-task-pane__knowledge')).toBe(true);
        expect(createButton.contains(knowledgeButton)).toBe(false);
        const knowledgeGroup = knowledgeButton.closest('.mc-task-pane__tool-group');
        const driveGroup = driveButton.closest('.mc-task-pane__tool-group');
        expect(knowledgeGroup).toBeTruthy();
        expect(driveGroup).toBeTruthy();
        expect(knowledgeGroup).not.toBe(driveGroup);
        const toolbarEnd = knowledgeButton.closest('.mc-task-pane__toolbar-end');
        expect(toolbarEnd?.contains(driveButton)).toBe(true);
        const divider = toolbarEnd?.querySelector('.mc-task-pane__toolbar-divider');
        expect(divider).toBeTruthy();
        expect(Boolean(knowledgeGroup!.compareDocumentPosition(divider!) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
        expect(Boolean(divider!.compareDocumentPosition(driveGroup!) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
        expect(knowledgeButton.querySelectorAll('path').length).toBe(2);
        const companionButton = screen.getByTestId('task-pane-file-companion');
        expect(companionButton.getAttribute('aria-label')).toBe('伴读');
        expect(companionButton.getAttribute('title')).toBe('打开伴读');
        expect(companionButton.textContent).toBe('');
        expect(companionButton.closest('.mc-task-pane__tool-group')).toBe(knowledgeGroup);
        expect(Boolean(companionButton.compareDocumentPosition(knowledgeButton) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
        showFileCompanionMock.mockClear();
        chooseFileCompanionFilesMock.mockClear();
        fireEvent.click(companionButton);
        expect(showFileCompanionMock).toHaveBeenCalledTimes(1);
        expect(chooseFileCompanionFilesMock).not.toHaveBeenCalled();

        const openSettingsEvents: Array<{ tab?: string }> = [];
        const listener = (event: Event) => {
            openSettingsEvents.push((event as CustomEvent<{ tab?: string }>).detail);
        };
        window.addEventListener(OPEN_SETTINGS_EVENT, listener);
        try {
            fireEvent.click(knowledgeButton);
            expect(openSettingsEvents).toEqual([{ tab: 'knowledge', hideSettingsNav: true }]);
        } finally {
            window.removeEventListener(OPEN_SETTINGS_EVENT, listener);
        }
    });

    it('keeps cloud task rows and their marker when project management is hidden', () => {
        const cloudTask = {
            ...baseProject,
            id: 'cloud-task-1',
            name: 'Cloud workspace task',
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            tags: ['task_management', 'cloud_workspace:cws_a'],
            // Cloud workspace rows remain durable even before an output file exists.
            has_output: false,
        };
        renderTaskManagement({ showCloudWorkspaceManagement: false, tasks: [cloudTask] });

        expect(screen.getByText('Cloud workspace task')).toBeTruthy();
        // The trailing kind glyph is gone (2026-12-03): the workspace badge
        // under the title is the marker that stays.
        expect(screen.queryByTestId('task-cloud-workspace-icon')).toBeNull();
        expect(screen.getByTestId('workspace-badge-cloud').textContent || '').toMatch(/Cloud|云端|雲端/);
        expect(screen.queryByTestId('task-cloud-workspace-badge')).toBeNull();
        expect(screen.queryByTestId('task-cloud-overview')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-list')).toBeNull();
    });
    it('renders the task type glyph after the title, still labelled for screen readers', async () => {
        // A remote-coding row: one of the kinds that still carries a trailing
        // glyph (plain/coding/cloud-workspace rows draw none now).
        const remoteTask = {
            ...baseProject,
            id: 'remote-task-order',
            name: 'Ordered remote task',
            tags: ['task_management', 'remote_coding_dev', 'remote_host:10.0.0.8'],
        };
        let view!: ReturnType<typeof renderTaskManagement>;
        // Mounting kicks off async state updates; act keeps them flushed.
        await act(async () => { view = renderTaskManagement({ tasks: [remoteTask] }); });
        const container = view.container;

        const titleRow = container.querySelector('.mc-sidebar-task-title-row');
        expect(titleRow).toBeTruthy();
        const children = Array.from(titleRow!.children);
        const titleIndex = children.findIndex(el => el.classList.contains('stsm-row-title'));
        const iconIndex = children.findIndex(el => el.getAttribute('role') === 'img');
        expect(titleIndex).toBeGreaterThanOrEqual(0);
        // The glyph used to lead the row; it must stay behind the title so the
        // name reads first. Without this a refactor can silently revert it.
        expect(iconIndex).toBeGreaterThan(titleIndex);
        // role="img" is what makes the aria-label announce at all.
        expect(children[iconIndex].getAttribute('aria-label')).toBeTruthy();
    });

    it('keeps the cloud task entry beside New Task while a task is open', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: true, quota: 5, used: 0, workspaces: [] });
        renderTaskManagement({
            lang: 'zh',
            showCloudWorkspaceManagement: false,
            showCloudWorkspaceCreation: true,
            activeAssistantTask: { projectPath: baseProject.project_path },
        });

        const cloudButton = await screen.findByTestId('task-cloud-create');
        const createButton = screen.getByTestId('task-pane-new-task-wizard');
        expect(cloudButton.getAttribute('aria-label')).toBe('创建云端工作区任务');
        expect(createButton.textContent).toContain('新建任务');
        expect(createButton.contains(cloudButton)).toBe(false);
        expect(cloudButton.closest('.mc-task-pane__tool-group')).toBeTruthy();
        fireEvent.click(cloudButton);
        expect(await screen.findByRole('dialog', { name: '创建云端工作区任务' })).toBeTruthy();
    });
    it('execution-page new-task button opens the assistant wizard page instead of the create dialog', () => {
        renderTaskManagement({
            lang: 'zh',
            activeAssistantTask: { projectPath: baseProject.project_path },
        });

        const listener = vi.fn();
        window.addEventListener('maclaw:open-new-task-wizard', listener);
        try {
            act(() => {
                fireEvent.click(screen.getByTestId('task-pane-new-task-wizard'));
            });
            expect(listener).toHaveBeenCalledTimes(1);
        } finally {
            window.removeEventListener('maclaw:open-new-task-wizard', listener);
        }
        expect(screen.queryByTestId('task-create-guidance')).toBeNull();
        expect(screen.queryByTestId('execution-task-new-task-wizard')).toBeNull();
    });
    it('toggles the theme from the sidebar dock', () => {
        const dispatchSpy = vi.spyOn(window, 'dispatchEvent');
        try {
            renderTaskManagement();
            const lightToggle = screen.getByTestId('sidebar-theme-toggle');
            expect(lightToggle.getAttribute('aria-label')).toBe('Switch to dark mode');
            fireEvent.click(lightToggle);
            expect(dispatchSpy).toHaveBeenCalledWith(expect.objectContaining({ type: 'maclaw:toggle-ai-theme' }));
            // Icon/label follow the active theme mode.
            renderTaskManagement({ themeMode: 'dark' });
            expect(screen.getAllByTestId('sidebar-theme-toggle')[1].getAttribute('aria-label')).toBe('Switch to light mode');
        } finally {
            dispatchSpy.mockRestore();
        }
    });

    it('filters the task list by status chips', () => {
        const runningTask = { ...baseProject, id: 'task-running', name: 'Running task', project_path: 'D:/work/tasks/running-task', active_workflow: { status: 'running' } };
        const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
        renderTaskManagement({ tasks: [runningTask, doneTask] });

        expect(screen.getByTestId('task-filter-all').textContent).toContain('2');
        expect(screen.queryByTestId('task-filter-paused')).toBeNull();
        expect(screen.queryByTestId('task-filter-shared')).toBeNull();

        const statusGroup = screen.getByTestId('task-filter-all').closest('.mc-task-filter-row');
        expect(statusGroup).toBeTruthy();
        // All-local list on the default filter: the workspace line hides —
        // 本地 2 is redundant with 全部 2 — and returns with cloud/remote tasks.
        expect(screen.queryByTestId('task-workspace-filter-local')).toBeNull();
        // Title and status chips share one head line inside the filter stack.
        expect(statusGroup?.parentElement?.classList.contains('mc-task-filter-head')).toBe(true);
        expect(statusGroup?.parentElement?.parentElement?.classList.contains('mc-task-filter-stack')).toBe(true);
        expect(statusGroup?.classList.contains('mc-task-filter-row--line')).toBe(true);
        expect(statusGroup?.classList.contains('mc-task-filter-row--grid')).toBe(false);
        const filterCss = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        // Pins the single-line filters: the row uses the --line variant, which
        // must stay no-wrap (chips keep the base no-shrink, overflowing rows
        // scroll instead) and stretch to the full stack width.
        expect(filterCss).toMatch(/\.mc-task-pane \.mc-task-filter-row--line \{[^}]*flex-wrap: nowrap/s);
        expect(filterCss).toMatch(/\.mc-task-pane \.mc-task-filter-row--line \{[^}]*width: 100%/s);
        // The legacy narrow-track @container fallbacks were removed when both
        // rows became single-line (nothing matches :not(--line) anymore and
        // the 160px breakpoint is unreachable at the 280px sidebar minimum).
        // Re-adding one must come together with a wrapping row layout.
        expect(filterCss).not.toContain('@container task-filters');
        expect((statusGroup as HTMLElement).getAttribute('style')).toBeNull();
        expect(screen.getByTestId('task-filter-all').className).toContain('mc-task-filter-btn');
        expect(screen.getByTestId('task-filter-all').querySelector('.mc-task-filter-btn__label')?.textContent).toBe('All');
        expect(screen.getByTestId('task-filter-all').getAttribute('data-count')).toBe('2');
        expect(screen.getByTestId('task-filter-all').getAttribute('aria-label')).toBe('All 2');
        // Zero-count chips hide (same conditional-chip rule as paused/shared):
        // nothing pending reads as an absent chip, not a “0” pill.
        expect(screen.queryByTestId('task-filter-pending')).toBeNull();

        fireEvent.click(screen.getByTestId('task-filter-completed'));
        expect(screen.getByTestId('task-filter-completed').getAttribute('aria-pressed')).toBe('true');
        expect(screen.queryByText('Running task')).toBeNull();
        expect(screen.getByText('Done task')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-filter-all'));
        expect(screen.getByText('Running task')).toBeTruthy();
        expect(screen.getByText('Done task')).toBeTruthy();
    });

    it('floats the stats panel over the pane without ever shifting the layout below', () => {
        vi.useFakeTimers();
        try {
            const runningTask = { ...baseProject, id: 'task-running', name: 'Running task', project_path: 'D:/work/tasks/running-task', active_workflow: { status: 'running' } };
            const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
            renderTaskManagement({ tasks: [runningTask, doneTask] });

            const stack = screen.getByTestId('task-filter-all').closest('.mc-task-filter-stack') as HTMLElement;
            const zone = stack.parentElement as HTMLElement;
            // The zone is the positioning context and also owns the machine
            // tab row: floating drops the panel out of flow, the zone collapses
            // to the tabs' height, and the card never moves the list below.
            expect(zone.classList.contains('mc-task-machine-zone')).toBe(true);
            expect(zone.contains(screen.getByTestId('task-machine-tab-local'))).toBe(true);
            expect(stack.getAttribute('data-stats-mode')).toBe('hidden');

            // Hover intent: hovering 本机 floats the card only after the
            // 140ms delay, so driving across the tab row does not flash it.
            fireEvent.mouseEnter(screen.getByTestId('task-machine-tab-local'));
            expect(stack.getAttribute('data-stats-mode')).toBe('hidden');
            act(() => { vi.advanceTimersByTime(140); });
            expect(stack.getAttribute('data-stats-mode')).toBe('float');

            // Leave grace: closing waits 200ms, and moving into the card
            // cancels the pending close.
            fireEvent.mouseLeave(screen.getByTestId('task-machine-tab-local'));
            act(() => { vi.advanceTimersByTime(150); });
            expect(stack.getAttribute('data-stats-mode')).toBe('float');
            fireEvent.mouseEnter(stack);
            act(() => { vi.advanceTimersByTime(300); });
            expect(stack.getAttribute('data-stats-mode')).toBe('float');

            // Picking a filter pins the card even after the pointer leaves:
            // the filtered state stays visible and clearable without ever
            // re-entering the flow (no reflow, no flicker).
            fireEvent.click(screen.getByTestId('task-filter-completed'));
            fireEvent.mouseLeave(stack);
            act(() => { vi.advanceTimersByTime(400); });
            expect(stack.getAttribute('data-stats-mode')).toBe('float');

            // Back to All clears the pin and the card hides — same zero-shift
            // rule; the list below never moves in either direction.
            fireEvent.click(screen.getByTestId('task-filter-all'));
            act(() => { vi.advanceTimersByTime(400); });
            expect(stack.getAttribute('data-stats-mode')).toBe('hidden');

            // The CSS keeps both modes out of the flow graph: absolute in
            // float, display:none in hidden.
            const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
            expect(css).toMatch(/\.mc-task-machine-zone \{[^}]*position: relative;/s);
            expect(css).toMatch(/\.mc-task-pane \.mc-task-filter-stack\[data-stats-mode='float'\] \{[^}]*position: absolute;/s);
            expect(css).toMatch(/\.mc-task-pane \.mc-task-filter-stack\[data-stats-mode='hidden'\] \{[^}]*display: none;/s);
        } finally {
            vi.useRealTimers();
        }
    });

    it('verifies :hover at timer fire time so replayed stale events never float or strand the card', () => {
        vi.useFakeTimers();
        try {
            // Arm the verification the way a hover-capable platform reports
            // ((hover: hover)). jsdom's matches(':hover') is always false, so
            // the tab element gets a controllable stand-in for the real hover
            // chain; leaving it false plays "pointer is elsewhere".
            vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(hover: hover)', media: query }));
            const runningTask = { ...baseProject, id: 'task-running', name: 'Running task', project_path: 'D:/work/tasks/running-task', active_workflow: { status: 'running' } };
            renderTaskManagement({ tasks: [runningTask] });
            const stack = screen.getByTestId('task-filter-all').closest('.mc-task-filter-stack') as HTMLElement;
            const tab = screen.getByTestId('task-machine-tab-local') as HTMLElement;
            const realMatches = tab.matches.bind(tab);
            let tabHovered = false;
            vi.spyOn(tab, 'matches').mockImplementation(((sel: string) => (sel === ':hover' ? tabHovered : realMatches(sel))) as typeof tab.matches);
            const mode = () => stack.getAttribute('data-stats-mode');

            // Genuine hover floats the card after the intent delay.
            tabHovered = true;
            fireEvent.mouseEnter(tab);
            act(() => { vi.advanceTimersByTime(140); });
            expect(mode()).toBe('float');

            // A replayed leave (Chromium re-dispatches boundary events at the
            // last coordinates after DOM mutations) must not close the card
            // while the pointer is genuinely still on the tab: the close
            // chain re-verifies and keeps it.
            fireEvent.mouseLeave(tab);
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');

            // Real leave closes after two consecutive absent verifications.
            tabHovered = false;
            fireEvent.mouseLeave(tab);
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('hidden');

            // THE FIELD BUG: a replayed enter that arrives after the pointer
            // has left must never float the card again.
            fireEvent.mouseEnter(tab);
            act(() => { vi.advanceTimersByTime(300); });
            expect(mode()).toBe('hidden');

            // A rejected enter must not strand the hover: once the chain
            // stops lying, a plain mousemove on the tab re-arms the open.
            tabHovered = true;
            fireEvent.mouseMove(tab);
            act(() => { vi.advanceTimersByTime(140); });
            expect(mode()).toBe('float');
        } finally {
            vi.unstubAllGlobals();
            vi.useRealTimers();
        }
    });

    it('a replayed enter inside the leave-grace window cannot cancel the pending close', () => {
        vi.useFakeTimers();
        try {
            vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(hover: hover)', media: query }));
            renderTaskManagement();
            const stack = screen.getByTestId('task-filter-all').closest('.mc-task-filter-stack') as HTMLElement;
            const tab = screen.getByTestId('task-machine-tab-local') as HTMLElement;
            const realMatches = tab.matches.bind(tab);
            let tabHovered = false;
            vi.spyOn(tab, 'matches').mockImplementation(((sel: string) => (sel === ':hover' ? tabHovered : realMatches(sel))) as typeof tab.matches);
            const mode = () => stack.getAttribute('data-stats-mode');

            tabHovered = true;
            fireEvent.mouseEnter(tab);
            act(() => { vi.advanceTimersByTime(140); });
            expect(mode()).toBe('float');

            // Pointer leaves (close chain armed); a replayed enter lands
            // within the grace window and must be dropped at the entry check
            // instead of resetting the pending close.
            tabHovered = false;
            fireEvent.mouseLeave(tab);
            fireEvent.mouseEnter(tab);
            act(() => { vi.advanceTimersByTime(100); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('hidden');
        } finally {
            vi.unstubAllGlobals();
            vi.useRealTimers();
        }
    });

    it('the safety-net poll closes a card left open with no verification timers', () => {
        vi.useFakeTimers();
        try {
            vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(hover: hover)', media: query }));
            renderTaskManagement();
            const stack = screen.getByTestId('task-filter-all').closest('.mc-task-filter-stack') as HTMLElement;
            const tab = screen.getByTestId('task-machine-tab-local') as HTMLElement;
            const realMatches = tab.matches.bind(tab);
            let tabHovered = false;
            vi.spyOn(tab, 'matches').mockImplementation(((sel: string) => (sel === ':hover' ? tabHovered : realMatches(sel))) as typeof tab.matches);
            const mode = () => stack.getAttribute('data-stats-mode');

            tabHovered = true;
            fireEvent.mouseEnter(tab);
            act(() => { vi.advanceTimersByTime(140); });
            expect(mode()).toBe('float');

            // Simulate the field-stuck shape: the verification chain died (a
            // replayed read cancelled it) and no further events arrive. The
            // poll must still reel the card in after two absent rounds.
            tabHovered = false;
            act(() => { vi.advanceTimersByTime(600); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(600); });
            expect(mode()).toBe('hidden');
        } finally {
            vi.unstubAllGlobals();
            vi.useRealTimers();
        }
    });

    it('keyboard focus opens the card via :focus-visible and blur closes it', () => {
        vi.useFakeTimers();
        try {
            vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(hover: hover)', media: query }));
            renderTaskManagement();
            const stack = screen.getByTestId('task-filter-all').closest('.mc-task-filter-stack') as HTMLElement;
            const tab = screen.getByTestId('task-machine-tab-local') as HTMLElement;
            const realMatches = tab.matches.bind(tab);
            let tabFocusVisible = false;
            vi.spyOn(tab, 'matches').mockImplementation(((sel: string) => (sel === ':focus-visible' ? tabFocusVisible : realMatches(sel))) as typeof tab.matches);
            const mode = () => stack.getAttribute('data-stats-mode');

            // React delegates onFocus through focusin, so the prop handler is
            // invoked directly with a minimal event carrying currentTarget.
            const focus = reactPropHandler(tab, 'onFocus');
            const blur = reactPropHandler(tab, 'onBlur');
            expect(focus).not.toBeNull();
            expect(blur).not.toBeNull();

            tabFocusVisible = true;
            focus?.({ currentTarget: tab });
            act(() => { vi.advanceTimersByTime(140); });
            expect(mode()).toBe('float');

            // Blur re-arms the verified close chain: two absent rounds close.
            tabFocusVisible = false;
            blur?.({ currentTarget: tab });
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('hidden');
        } finally {
            vi.unstubAllGlobals();
            vi.useRealTimers();
        }
    });

    it('a slow panel crossing is rescued by the close chain and a replayed panel-enter cannot cancel it', () => {
        vi.useFakeTimers();
        try {
            vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(hover: hover)', media: query }));
            renderTaskManagement();
            const stack = screen.getByTestId('task-filter-all').closest('.mc-task-filter-stack') as HTMLElement;
            const tab = screen.getByTestId('task-machine-tab-local') as HTMLElement;
            const realTabMatches = tab.matches.bind(tab);
            const realStackMatches = stack.matches.bind(stack);
            let tabHovered = false;
            let panelHovered = false;
            vi.spyOn(tab, 'matches').mockImplementation(((sel: string) => (sel === ':hover' ? tabHovered : realTabMatches(sel))) as typeof tab.matches);
            vi.spyOn(stack, 'matches').mockImplementation(((sel: string) => (sel === ':hover' ? panelHovered : realStackMatches(sel))) as typeof stack.matches);
            const mode = () => stack.getAttribute('data-stats-mode');

            tabHovered = true;
            fireEvent.mouseEnter(tab);
            act(() => { vi.advanceTimersByTime(140); });
            expect(mode()).toBe('float');

            // Pointer leaves the tab toward the panel; the first verification
            // round mid-gap reads absent (streak 1, chain re-arms)...
            tabHovered = false;
            fireEvent.mouseLeave(tab);
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');

            // ...and a replayed panel-enter with the pointer still in the gap
            // must not cancel the chain.
            fireEvent.mouseEnter(stack);

            // The user finally arrives on the panel before the second round:
            // that round reads present and keeps the card (slow crossing
            // rescued by the keep branch).
            panelHovered = true;
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');

            // Leaving the panel closes after two absent rounds.
            panelHovered = false;
            fireEvent.mouseLeave(stack);
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('float');
            act(() => { vi.advanceTimersByTime(200); });
            expect(mode()).toBe('hidden');
        } finally {
            vi.unstubAllGlobals();
            vi.useRealTimers();
        }
    });

    it('isStatsTabEngaged decides from the live hover/focus chain and trusts events where it cannot evaluate', () => {
        const el = document.createElement('button');
        document.body.appendChild(el);
        const realMatches = el.matches.bind(el);
        const flags = { hover: false, focusVisible: false };
        vi.spyOn(el, 'matches').mockImplementation(((sel: string) => {
            if (sel === ':hover') return flags.hover;
            if (sel === ':focus-visible') return flags.focusVisible;
            return realMatches(sel);
        }) as typeof el.matches);

        // Platform cannot evaluate (jsdom, touch): trust the event stream.
        expect(isStatsTabEngaged(el, false)).toBe(true);
        expect(isStatsTabEngaged(null, false)).toBe(true);

        // Platform can evaluate: a detached or un-hovered tab is not engaged.
        expect(isStatsTabEngaged(el, true)).toBe(false);
        flags.hover = true;
        expect(isStatsTabEngaged(el, true)).toBe(true);
        flags.hover = false;
        flags.focusVisible = true;
        expect(isStatsTabEngaged(el, true)).toBe(true);

        // A detached node never counts as engaged, even when its flags lie.
        flags.focusVisible = false;
        flags.hover = true;
        el.remove();
        expect(isStatsTabEngaged(el, true)).toBe(false);
    });

    it('keeps the stats panel structurally hidden on the cloud tab (hover leaks and filter pins included)', async () => {
        vi.useFakeTimers();
        try {
            (window as unknown as { go?: unknown }).go = {
                main: { App: { ListCloudAgents: async () => ({
                    instances: [{ id: 'cag_1', name: '云端演示', kind: 'session', status: 'idle', updated_at: '2026-11-23T12:00:00Z' }],
                    enabled: true,
                }) } },
            };
            const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
            renderTaskManagement({ tasks: [baseProject, doneTask] });
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const stackMode = () => (document.querySelector('.mc-task-filter-stack') as HTMLElement).getAttribute('data-stats-mode');
            expect(stackMode()).toBe('hidden');

            // A local filter alone pins the card on machine tabs...
            fireEvent.click(screen.getByTestId('task-filter-completed'));
            expect(stackMode()).toBe('float');
            // ...but never on the cloud tab: the gate lives in the mode itself,
            // so a stale hover-open timer or a carried filter cannot pop the
            // card there (chips do not belong to the cloud list — visibleTasks
            // still counts local tasks while the cloud list is on screen).
            fireEvent.click(screen.getByTestId('task-machine-tab-cloud'));
            expect(stackMode()).toBe('hidden');
            fireEvent.mouseEnter(screen.getByTestId('task-machine-tab-local'));
            await act(async () => { vi.advanceTimersByTime(140); });
            expect(stackMode()).toBe('hidden');

            // Back to 本机 the carried filter pins the card again immediately.
            fireEvent.click(screen.getByTestId('task-machine-tab-local'));
            expect(stackMode()).toBe('float');
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps the filter line out of the default all-local view and never strands a selection', () => {
        const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
        const { rerenderWith } = renderTaskManagement({ tasks: [] });

        // Empty list on defaults: seven zero-count chips are noise.
        expect(screen.getByText('Recent tasks')).toBeTruthy();
        expect(screen.queryByTestId('task-filter-all')).toBeNull();
        expect(screen.queryByTestId('task-workspace-filter-local')).toBeNull();

        // First task brings the status chips back; the all-local workspace
        // line stays hidden — 本地 1 is redundant with 全部 1 until cloud or
        // remote tasks appear.
        rerenderWith({ tasks: [baseProject] });
        expect(screen.getByTestId('task-filter-all')).toBeTruthy();
        expect(screen.queryByTestId('task-workspace-filter-local')).toBeNull();

        // An active status filter never strands the user: its chip stays
        // while the filtered view is empty, so it can be deselected.
        rerenderWith({ tasks: [doneTask] });
        fireEvent.click(screen.getByTestId('task-filter-completed'));
        rerenderWith({ tasks: [] });
        expect(screen.getByTestId('task-filter-all')).toBeTruthy();
        expect(screen.getByTestId('task-filter-completed')).toBeTruthy();
        expect(screen.queryByTestId('task-workspace-filter-local')).toBeNull();
    });

    it('scrolls overflowing task rows inside the list and keeps filters pinned', () => {
        const tasks = Array.from({ length: 12 }, (_, i) => ({
            ...baseProject,
            id: `task-${i}`,
            name: `Task ${i}`,
            project_path: `D:/work/tasks/task-${i}`,
        }));
        renderTaskManagement({
            tasks,
            activeAssistantTask: { projectPath: tasks[0].project_path },
        });

        const pane = document.querySelector('.mc-task-pane') as HTMLElement;
        const list = screen.getByTestId('sidebar-task-list');
        expect(pane.classList.contains('stsm-pane')).toBe(true);
        expect(list.classList.contains('stsm-task-list')).toBe(true);
        expect(screen.queryByTestId('sidebar-default-task-row')).toBeNull();
        expect(list.contains(screen.getByText('Task 11'))).toBe(true);
        expect(list.contains(screen.getByTestId('task-filter-all'))).toBe(false);
        expect(pane.contains(screen.getByTestId('task-filter-all'))).toBe(true);
        expect(screen.queryByTestId('current-task-card')).toBeNull();
        expect(list.parentElement?.classList.contains('mc-task-pane')).toBe(true);
    });

    it('scrolls overflowing rows on the home recent-task list with filters pinned', () => {
        const tasks = Array.from({ length: 12 }, (_, i) => ({
            ...baseProject,
            id: `task-home-${i}`,
            name: `Home task ${i}`,
            project_path: `D:/work/tasks/home-task-${i}`,
        }));
        renderTaskManagement({ tasks });

        const pane = document.querySelector('.mc-task-pane') as HTMLElement;
        const list = screen.getByTestId('sidebar-task-list');
        expect(pane.getAttribute('data-execution-sidebar')).toBe('false');
        expect(screen.queryByTestId('current-task-card')).toBeNull();
        expect(screen.queryByTestId('sidebar-default-task-row')).toBeNull();
        expect(list.contains(screen.getByText('Home task 11'))).toBe(true);
        expect(list.contains(screen.getByTestId('task-filter-all'))).toBe(false);
        expect(pane.contains(screen.getByTestId('task-filter-all'))).toBe(true);
    });

    it('keeps a visible scrollbar on the task list inside the sidebar content slot', async () => {
        const { readFileSync } = await import('node:fs');
        const { join } = await import('node:path');
        const css = readFileSync(join(process.cwd(), 'src/App.css'), 'utf8');
        expect(css).not.toMatch(/\[data-testid='sidebar-ai-content-slot'\] \*/);
        expect(css).not.toMatch(/\[data-testid='sidebar-ai-content-slot'\]::-webkit-scrollbar\s*\{[^}]*display:\s*none/);
        expect(css).toMatch(/\[data-testid='sidebar-ai-content-slot'\] \.mc-task-list::-webkit-scrollbar \{\s*display:\s*block;/);
    });

    it('counts the live-running assistant task as in progress instead of completed', () => {
        // A pure agent loop run leaves no running snapshot on the durable row,
        // and has_output stays true from earlier runs — without the live signal
        // the task would be misfiled into the completed bucket.
        const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
        renderTaskManagement({
            tasks: [doneTask],
            activeAssistantTask: { projectPath: 'D:/work/tasks/done-task' },
            activeAssistantTaskRunning: true,
        });

        expect(screen.getByTestId('task-filter-running').textContent).toContain('1');
        // Zero-count chips hide: the live signal leaves completed empty, so
        // the chip is absent rather than reading “0” — and the filtered list
        // follows the same bucket override as the chip counts.
        expect(screen.queryByTestId('task-filter-completed')).toBeNull();
        // The open row mirrors the live signal, not the stale has_output snapshot.
        expect(screen.getByTestId('sidebar-task-row').getAttribute('data-status')).toBe('running');

        fireEvent.click(screen.getByTestId('task-filter-running'));
        expect(within(screen.getByTestId('sidebar-task-row')).getByText('Done task')).toBeTruthy();
    });

    it('marks in-progress rows with a spinner and other statuses with distinct glyphs', () => {
        expect(taskListStatusKind({ liveRunning: true, bucket: 'completed', tone: 'success' })).toBe('running');
        expect(taskListStatusKind({ bucket: 'paused', tone: 'warning' })).toBe('paused');
        expect(taskListStatusKind({ bucket: 'paused', tone: 'info' })).toBe('paused');
        expect(taskListStatusKind({ bucket: 'pending', tone: 'info' })).toBe('pending');
        expect(taskListStatusKind({ bucket: 'other', tone: 'danger' })).toBe('failed');
        expect(taskListStatusKind({ bucket: 'completed', tone: 'success' })).toBe('completed');
        expect(taskListStatusKind({ bucket: 'other', tone: 'neutral' })).toBe('cancelled');
        expect(taskListStatusKind({ bucket: 'other' })).toBe('idle');
        expect(taskStatusBucketFor({ active_workflow: { status: 'failed' }, has_output: true })).toBe('other');
        expect(taskStatusBucketFor({ active_workflow: { status: 'completed' }, has_output: true })).toBe('completed');
        expect(taskStatusBucketFor({ active_workflow: { status: 'completed', phase: 'quality_review' } })).toBe('completed');
        expect(taskStatusBucketFor({ active_workflow: { status: 'completed', phase: 'execute' } })).toBe('completed');
        expect(taskStatusBucketFor({ active_workflow: { status: 'completed', phase: 'pause' } })).toBe('completed');
        expect(taskStatusBucketFor({ active_workflow: { status: 'paused', phase: 'execute' } })).toBe('paused');
        expect(taskListStatusKind({ bucket: 'paused', tone: 'success' })).toBe('completed');
        expect(taskStatusBucketFor({ active_workflow: { status: 'failed', phase: 'execute' }, has_output: true })).toBe('other');
        expect(taskStatusBucketFor({ active_workflow: { status: 'active', phase: 'execution', pending_review: true } })).toBe('pending');
        expect(taskStatusBucketFor({ active_workflow: { status: 'active', phase: 'review' } })).toBe('running');
        expect(taskStatusBucketFor({ active_workflow: { status: 'completed', pending_review: true } })).toBe('completed');
        expect(taskStatusBucketFor({ has_output: true })).toBe('completed');
        expect(taskListStatusKind({ bucket: 'pending', tone: 'success' })).toBe('completed');

        renderTaskManagement({
            tasks: [
                { ...baseProject, id: 'task-running', name: 'Running task', project_path: 'D:/work/tasks/running-task', active_workflow: { status: 'running' } },
                { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true },
                { ...baseProject, id: 'task-review', name: 'Review task', project_path: 'D:/work/tasks/review-task', active_workflow: { status: 'pending_review', pending_review: true, phase: 'quality_review' } },
                { ...baseProject, id: 'task-failed', name: 'Failed task', project_path: 'D:/work/tasks/failed-task', active_workflow: { status: 'blocked', phase: 'implementation' } },
                { ...baseProject, id: 'task-paused', name: 'Paused task', project_path: 'D:/work/tasks/paused-task', active_workflow: { status: 'paused', phase: 'implement' } },
                { ...baseProject, id: 'task-idle', name: 'Idle task', project_path: 'D:/work/tasks/idle-task' },
            ],
        });

        const markFor = (name: string) => {
            const title = screen.getByText(name);
            const row = title.closest('[data-testid="sidebar-task-row"]') as HTMLElement;
            return within(row).getByTestId('task-status-mark');
        };

        const runningMark = markFor('Running task');
        expect(runningMark.getAttribute('data-status')).toBe('running');
        expect(runningMark.getAttribute('aria-label')).toBe('In progress');
        expect(runningMark.querySelector('.mc-task-status__spin')).toBeTruthy();
        expect(runningMark.closest('[data-testid="sidebar-task-row"]')?.getAttribute('data-status')).toBe('running');

        const doneMark = markFor('Done task');
        expect(doneMark.getAttribute('data-status')).toBe('completed');
        expect(doneMark.querySelector('.mc-task-status__spin')).toBeNull();
        expect(doneMark.querySelector('svg')).toBeTruthy();

        expect(markFor('Review task').getAttribute('data-status')).toBe('pending');
        expect(markFor('Review task').getAttribute('aria-label')).toBe('Review needed');
        expect(markFor('Failed task').getAttribute('data-status')).toBe('failed');
        expect(markFor('Failed task').getAttribute('aria-label')).toBe('Needs attention');
        const pausedMark = markFor('Paused task');
        expect(pausedMark.getAttribute('data-status')).toBe('paused');
        expect(pausedMark.getAttribute('aria-label')).toBe('Paused');
        expect(pausedMark.querySelector('.mc-task-status__spin')).toBeNull();
        expect(pausedMark.closest('.sidebar-task-row')?.getAttribute('title')).toContain('Paused · Implement');

        const idleMark = markFor('Idle task');
        expect(idleMark.getAttribute('data-status')).toBe('idle');
        expect(idleMark.querySelector('.mc-task-status__idle')).toBeTruthy();
        expect(idleMark.closest('[data-testid="sidebar-task-row"]')?.getAttribute('data-status')).toBeNull();
    });

    it('keeps task cards compact and draws a frame only on the selected card', () => {
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        const earlier = readFileSync(join(process.cwd(), 'src/styles/partials/100-pet-store-mc.css'), 'utf8');
        const row = css.match(/\.mc-task-pane \.sidebar-task-row \{\s*position: relative;[\s\S]*?\n\}/)?.[0] ?? '';
        expect(row).toMatch(/min-height:\s*0;/);
        expect(row).toMatch(/margin:\s*0 4px;/);
        expect(row).toMatch(/padding:\s*2px 8px !important;/);
        expect(row).toMatch(/border:\s*1px solid transparent;/);
        expect(row).not.toMatch(/border:[^;]*!important/);
        expect(row).not.toMatch(/border:\s*1px solid var\(--theme-border\);/);
        expect(row).not.toMatch(/padding:\s*7px/);
        // The selected frame is the inset box-shadow ring: macOS WebKit drops
        // a sub-pixel border stroke when the fixed context-menu scrim mounts
        // and rebuilds layers (2026-11-30 right-click report), so the frame
        // must NOT ride border-color — the 1px border stays transparent and
        // only stabilizes layout.
        // Strip comments first: the rule body explains WHY border-color is
        // banned and would otherwise trip the not.toMatch below.
        const active = (css.match(/\.mc-task-pane \.sidebar-task-row\.is-active \{[\s\S]*?\n\}/)?.[0] ?? '').replace(/\/\*[\s\S]*?\*\//g, '');
        expect(active).toMatch(/box-shadow:\s*inset 3px 0 0 var\(--mc-accent, #2e75cb\),\s*inset 0 0 0 1px color-mix\(in srgb, var\(--theme-primary\) 32%, var\(--theme-border\)\) !important;/);
        expect(active).not.toMatch(/border-color/);
        expect(css).not.toMatch(/\.sidebar-task-row:hover:not\(\.is-active\)[^{]*\{[^}]*border-color/);
        const officeHover = earlier.match(/\.sidebar-task-row:hover:not\(\.is-busy\):not\(\.is-active\) \{[^}]+\}/)?.[0] ?? '';
        expect(officeHover).not.toMatch(/border-color/);
        // A border-color here would outrank the task-pane rule if it ever
        // gained !important. The pane rule is the only selected frame.
        expect(earlier).toMatch(/\.sidebar-task-row\.is-active \{ background: var\(--theme-primary-soft\) !important; box-shadow: none !important; \}/);
        expect(earlier).not.toMatch(/\.mc-task-pane \.sidebar-task-row:hover:not\(\.is-active\) \{[^}]*border-color/);
        // An interrupted transition can park a painted value at its start
        // state on the same layer rebuild, so the frame primitives (border-
        // color, box-shadow) stay out of the row transitions in both partials.
        const baseShell = readFileSync(join(process.cwd(), 'src/styles/partials/20-app-shell.css'), 'utf8');
        const baseRow = baseShell.match(/\.sidebar-task-row \{\s*position: relative;[\s\S]*?\n\}/)?.[0] ?? '';
        expect(baseRow).not.toMatch(/transition:[^;]*box-shadow/);
        const paneRowTransition = earlier.match(/\.mc-task-pane \.sidebar-task-row \{ transition:[^}]+\}/)?.[0] ?? '';
        expect(paneRowTransition).not.toMatch(/border-color|box-shadow/);
        const taskList = readFileSync(join(process.cwd(), 'src/components/layout/SidebarTaskManagement.tsx'), 'utf8');
        expect(taskList).not.toMatch(/boxShadow: 'inset 3px 0 0 var\(--theme-primary\), inset 0 0 0 1px/);
        // Bold CJK ellipsis clips when the title line box drops to 1.2.
        expect(css).toMatch(/\.mc-task-pane \.sidebar-task-row \.stsm-row-title \{\s*line-height: 1\.35;/);
    });

    it('does not let the status-mark layout rule override paused, cancelled, and idle colors', () => {
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        const layout = css.match(/\.mc-task-pane \.sidebar-task-row > \.mc-task-status \{[^}]+\}/)?.[0] ?? '';
        expect(layout).not.toMatch(/\bcolor\s*:/);
        expect(css).toMatch(/\.mc-task-status\[data-status='paused'\] \{ color: var\(--theme-text-secondary/);
        expect(css).toMatch(/\.mc-task-status\[data-status='pending'\] \{ color: var\(--theme-warning/);
        expect(css).toMatch(/\.mc-task-status\[data-status='cancelled'\],\s*\.mc-task-status\[data-status='idle'\] \{ color: var\(--theme-text-muted/);
    });

    it('counts every concurrently running task as in progress, not just the active tab', () => {
        // Two pure agent loop runs execute in parallel; the first keeps running
        // as a detached round after the user switches to the second. Both busy
        // identities — not only the visible tab's — must land in the running
        // bucket.
        const taskA = { ...baseProject, id: 'task-a', name: 'Task A', project_path: 'D:/work/tasks/task-a', has_output: true };
        const taskB = { ...baseProject, id: 'task-b', name: 'Task B', project_path: 'D:/work/tasks/task-b', has_output: true };
        renderTaskManagement({
            tasks: [taskA, taskB],
            activeAssistantTask: { projectPath: 'D:/work/tasks/task-a' },
            activeAssistantTaskRunning: true,
            busyTaskRuns: { projectPaths: ['D:/work/tasks/task-a', 'D:/work/tasks/task-b'], expertIds: [] },
        });

        expect(screen.getByTestId('task-filter-running').textContent).toContain('2');
        // completed sits at 0, so its chip is hidden by the zero-count rule.
        expect(screen.queryByTestId('task-filter-completed')).toBeNull();

        fireEvent.click(screen.getByTestId('task-filter-running'));
        const rows = screen.getAllByTestId('sidebar-task-row');
        expect(rows).toHaveLength(2);
        expect(within(rows[0]).getByText('Task A')).toBeTruthy();
        expect(within(rows[1]).getByText('Task B')).toBeTruthy();
    });

    it('marks detached expert and cloud-workspace runs as in progress by their busy identities', () => {
        // Expert rows carry no project path; cloud rows may be rebound onto a
        // cache path that differs from the durable row. Both must match the
        // busy identity (expert id / cloud workspace id) rather than the path.
        const expertTask = {
            ...baseProject,
            id: 'task-expert',
            name: 'Expert task',
            project_path: '',
            working_dir: '',
            tags: ['task_management', 'source:expert:exp_1'],
        };
        const cloudTask = {
            ...baseProject,
            id: 'task-cloud',
            name: 'Cloud task',
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_9',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_9',
            tags: ['task_management', 'cloud_workspace:cws_9'],
            has_output: true,
        };
        renderTaskManagement({
            tasks: [expertTask, cloudTask],
            busyTaskRuns: {
                projectPaths: ['C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_9/cache-resume-path'],
                expertIds: ['exp_1'],
            },
        });

        expect(screen.getByTestId('task-filter-running').textContent).toContain('2');
        // completed sits at 0, so its chip is hidden by the zero-count rule.
        expect(screen.queryByTestId('task-filter-completed')).toBeNull();

        fireEvent.click(screen.getByTestId('task-filter-running'));
        const rows = screen.getAllByTestId('sidebar-task-row');
        expect(rows).toHaveLength(2);
        expect(screen.getByText('Expert task')).toBeTruthy();
        expect(screen.getByText('Cloud task')).toBeTruthy();
    });

    it('shows an explanation notice when the new-task wizard is blocked by a running task', () => {
        renderTaskManagement();
        act(() => {
            window.dispatchEvent(new CustomEvent(EVENT_NEW_TASK_WIZARD_BLOCKED));
        });
        expect(screen.getByTestId('task-list-notice').textContent).toContain('running');
    });

    it('shows the paused chip only when a paused task exists and filters to it', () => {
        const pausedTask = { ...baseProject, id: 'task-paused', name: 'Paused task', project_path: 'D:/work/tasks/paused-task', active_workflow: { status: 'paused' } };
        renderTaskManagement({ tasks: [pausedTask] });

        const pausedChip = screen.getByTestId('task-filter-paused');
        expect(pausedChip.closest('.mc-task-filter-row')?.classList.contains('mc-task-filter-row--line')).toBe(true);
        expect(screen.queryByTestId('task-filter-shared')).toBeNull();
        fireEvent.click(pausedChip);
        expect(pausedChip.getAttribute('aria-pressed')).toBe('true');
        expect(screen.getByText('Paused task')).toBeTruthy();
    });

    it('marks each task row with a workspace type badge matching its kind', () => {
        const localTask = { ...baseProject, id: 'task-local', name: 'Local task', project_path: 'D:/work/tasks/local-task', working_dir: 'D:/work/tasks/local-task', tags: ['task_management'], last_activity: new Date(Date.now() - 3 * 60_000).toISOString() };
        const cloudTask = {
            ...baseProject,
            id: 'task-cloud',
            name: 'Cloud task',
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            tags: ['task_management', 'cloud_workspace:cws_a'],
        };
        const remoteTask = {
            ...baseProject,
            id: 'task-remote',
            name: 'Remote task',
            project_path: 'D:/work/tasks/remote-task',
            tags: ['remote_coding_dev', 'remote_host:10.0.0.8', 'remote_user:ubuntu', 'remote_port:22', 'remote_workdir:/app'],
        };
        renderTaskManagement({ tasks: [localTask, cloudTask, remoteTask] });

        const rows = screen.getAllByTestId('sidebar-task-row');
        // The local task has a last run, so it is listed again under 最近任务.
        expect(rows).toHaveLength(4);
        const rowsByName = (name: string) => screen.getAllByText(name).map(el => el.closest('[data-task-path]') as HTMLElement);
        const workspaceLine = (row: HTMLElement) => row.querySelector('[data-testid="task-working-dir"]') as HTMLElement;

        const localRows = rowsByName('Local task');
        expect(localRows).toHaveLength(2);
        for (const localRow of localRows) {
            expect(localRow.querySelector('[data-testid="workspace-badge-local"]')).toBeNull();
            expect(localRow.querySelector('[data-testid="task-working-dir"]')).toBeNull();
            expect(localRow.querySelector('.mc-sidebar-task-time')?.textContent || '').toMatch(/minute|分钟|分鐘/);
            expect(localRow.querySelector('.mc-sidebar-task-title-row time')).toBeNull();
            // The full path stays on the row tooltip.
            expect(localRow.querySelector('.sidebar-task-row')?.getAttribute('title') || '').toContain('D:/work/tasks/local-task');
        }
        const recentLocal = localRows.find(row => row.closest('[data-testid="task-folder-recent"]'))!;
        const folderLocal = localRows.find(row => !row.closest('[data-testid="task-folder-recent"]'))!;
        // The place mark sits with the status mark, so the last-run time
        // starts under the name instead of under the laptop.
        expect(recentLocal.querySelector('.sidebar-task-row > [data-testid="task-place-icon-local"]')).toBeTruthy();
        expect(recentLocal.querySelector('.mc-sidebar-task-title-row [data-testid="task-place-icon-local"]')).toBeNull();
        expect(folderLocal.querySelector('[data-testid="task-place-icon-local"]')).toBeNull();
        expect(localWorkspaceFolderName('C:\\Users\\me\\.maclaw\\data\\tasks\\北京天气-1\\workspace')).toBe('北京天气-1');
        expect(localWorkspaceFolderName('D:\\work\\coding-project\\')).toBe('coding-project');
        expect(localWorkspaceFolderName('D:\\projects\\workspace')).toBe('workspace');
        expect(localWorkspaceFolderName('D:\\work\\tasks\\client\\site\\workspace')).toBe('workspace');

        const cloudRow = rowsByName('Cloud task')[0];
        expect(cloudRow.querySelector('[data-testid="workspace-badge-cloud"]')).toBeTruthy();
        expect(workspaceLine(cloudRow).textContent).toMatch(/Cloud|云端|雲端/);
        expect(workspaceLine(cloudRow).textContent).not.toMatch(/Cloud workspace|云端工作区|雲端工作區/i);
        expect(workspaceLine(cloudRow).textContent).not.toMatch(/cloud-workspaces/i);

        const remoteRow = rowsByName('Remote task')[0];
        expect(remoteRow.querySelector('[data-testid="workspace-badge-remote"]')).toBeTruthy();
        expect(workspaceLine(remoteRow).textContent).toContain('10.0.0.8/app');
        expect(workspaceLine(remoteRow).textContent).not.toContain(':22');
        expect(workspaceLine(remoteRow).querySelector('.stsm-workspace-value')?.getAttribute('title')).toBe('10.0.0.8/app');
        expect(remoteRow.querySelector('.sidebar-task-row')?.getAttribute('title') || '').toContain('10.0.0.8/app');
    });

    it('falls back to a generic label when a remote task has no host meta', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                id: 'task-remote-no-host',
                name: 'Remote no host',
                project_path: 'D:/work/tasks/remote-no-host',
                tags: ['remote_coding_dev'],
            }],
        });

        const row = screen.getByText('Remote no host').closest('[data-task-path]') as HTMLElement;
        expect(row.querySelector('[data-testid="workspace-badge-remote"]')).toBeTruthy();
        expect(row.querySelector('[data-testid="task-working-dir"]')?.textContent).toContain('Remote server');
    });

    it('filters the task list by workspace type chips', () => {
        const localTask = { ...baseProject, id: 'task-local', name: 'Local task', project_path: 'D:/work/tasks/local-task', working_dir: 'D:/work/tasks/local-task', tags: ['task_management'] };
        const cloudTask = {
            ...baseProject,
            id: 'task-cloud',
            name: 'Cloud task',
            project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            tags: ['task_management', 'cloud_workspace:cws_a'],
        };
        const remoteTask = {
            ...baseProject,
            id: 'task-remote',
            name: 'Remote task',
            project_path: 'D:/work/tasks/remote-task',
            tags: ['remote_coding_dev', 'remote_host:10.0.0.8'],
        };
        renderTaskManagement({ tasks: [localTask, cloudTask, remoteTask] });

        // The workspace row has no "all" chip (the status row's 全部 shows the
        // total); a selected workspace chip toggles back off instead.
        expect(screen.queryByTestId('task-workspace-filter-all')).toBeNull();
        expect(screen.getByTestId('task-workspace-filter-local').textContent).toContain('1');
        expect(screen.getByTestId('task-workspace-filter-cloud').textContent).toContain('1');
        expect(screen.getByTestId('task-workspace-filter-remote').textContent).toContain('1');
        // The workspace line keeps the same single-line --line geometry as the
        // status chips (pinned from the status-chips test, whose all-local
        // fixture now hides this row entirely).
        const workspaceGroup = screen.getByTestId('task-workspace-filter-local').closest('.mc-task-filter-row');
        expect(workspaceGroup?.classList.contains('mc-task-filter-row--line')).toBe(true);
        expect(workspaceGroup?.classList.contains('mc-task-filter-row--grid')).toBe(false);

        fireEvent.click(screen.getByTestId('task-workspace-filter-cloud'));
        expect(screen.getByTestId('task-workspace-filter-cloud').getAttribute('aria-pressed')).toBe('true');
        expect(screen.getByText('Cloud task')).toBeTruthy();
        expect(screen.queryByText('Local task')).toBeNull();
        expect(screen.queryByText('Remote task')).toBeNull();

        fireEvent.click(screen.getByTestId('task-workspace-filter-remote'));
        expect(screen.getByText('Remote task')).toBeTruthy();
        expect(screen.queryByText('Cloud task')).toBeNull();

        fireEvent.click(screen.getByTestId('task-workspace-filter-remote'));
        expect(screen.getByTestId('task-workspace-filter-remote').getAttribute('aria-pressed')).toBe('false');
        expect(screen.getByText('Local task')).toBeTruthy();
        expect(screen.getByText('Cloud task')).toBeTruthy();
        expect(screen.getByText('Remote task')).toBeTruthy();
    });

    it('shows a loading bar instead of the empty state while tasks load', () => {
        renderTaskManagement({ tasks: [], tasksLoading: true });
        expect(screen.getByTestId('task-list-loading')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-sync-progress')).toBeNull();
        expect(screen.queryByText('No tasks')).toBeNull();
        expect(screen.queryByTestId('sidebar-default-task-row')).toBeNull();
    });

    it('shows the empty state once loading finished with no tasks', () => {
        renderTaskManagement({ tasks: [], tasksLoading: false });
        expect(screen.queryByTestId('task-list-loading')).toBeNull();
        expect(screen.getByText('No tasks')).toBeTruthy();
    });

    it('does not treat an empty filter group as a full-list load', () => {
        const runningTask = { ...baseProject, id: 'task-running', name: 'Running task', project_path: 'D:/work/tasks/running-task', active_workflow: { status: 'running' } };
        const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
        const { rerenderWith } = renderTaskManagement({
            tasks: [doneTask],
            tasksLoading: true,
            showCloudWorkspaceManagement: false,
            showCloudWorkspaceCreation: false,
        });
        // Completed is selectable while it has a task; once the swap empties
        // the group the selected chip stays, and the view must read as an
        // empty group — not as a full-list load.
        fireEvent.click(screen.getByTestId('task-filter-completed'));
        rerenderWith({ tasks: [runningTask], tasksLoading: true });
        expect(screen.queryByTestId('task-list-loading')).toBeNull();
        expect(screen.queryByTestId('task-cloud-sync-progress')).toBeNull();
        expect(screen.getByText('No tasks in this group')).toBeTruthy();
        expect(screen.queryByText('Running task')).toBeNull();
    });

    it('moves a row above its siblings only when the task really runs', () => {
        const older = { ...baseProject, id: 'older', name: 'Older task', project_path: 'D:/work/tasks/older', created_at: '2026-01-01T00:00:00Z', last_activity: '2026-09-01T00:00:00Z' };
        const newer = { ...baseProject, id: 'newer', name: 'Newer task', project_path: 'D:/work/tasks/newer', created_at: '2026-08-01T00:00:00Z', last_activity: '2026-01-01T00:00:00Z' };
        const view = renderTaskManagement({ tasks: [older, newer] });
        // Both tasks carry last_activity, so the 最近任务 band mirrors them on
        // top; order assertions only care about the real folder's rows.
        const names = () => screen.getAllByTestId('sidebar-task-row')
            .filter(row => !row.closest('[data-testid="task-folder-recent"]'))
            .map(row => row.textContent || '');

        // The task that ran last leads, regardless of creation order.
        expect(names()[0]).toContain('Older task');
        expect(names()[1]).toContain('Newer task');

        // A refresh with unchanged activity (a plain open) keeps the order.
        view.rerenderWith({ tasks: [{ ...older }, newer] });
        expect(names()[0]).toContain('Older task');
        expect(names()[1]).toContain('Newer task');

        // A real run (new memory entries) lifts the task above its siblings.
        view.rerenderWith({ tasks: [{ ...newer, last_activity: '2026-09-02T00:00:00Z' }, older] });
        expect(names()[0]).toContain('Newer task');
        expect(names()[1]).toContain('Older task');
    });

    it('lists recently opened tasks in a 最近任务 band above the folders', () => {
        const groupedA = { ...baseProject, id: 'ga', name: 'Grouped A', project_path: 'D:/work/tasks/ga', working_dir: 'D:/work/proj', created_at: '2026-01-01T00:00:00Z', last_activity: '2026-09-02T00:00:00Z' };
        const groupedB = { ...baseProject, id: 'gb', name: 'Grouped B', project_path: 'D:/work/tasks/gb', working_dir: 'D:/work/proj', created_at: '2026-01-02T00:00:00Z', last_activity: '2026-09-01T00:00:00Z' };
        const solo = { ...baseProject, id: 'solo', name: 'Solo task', project_path: 'D:/work/tasks/solo', working_dir: 'D:/work/other', created_at: '2026-01-03T00:00:00Z', last_activity: '2026-08-01T00:00:00Z' };
        const untouched = { ...baseProject, id: 'untouched', name: 'Untouched task', project_path: 'D:/work/tasks/untouched', created_at: '2026-09-01T00:00:00Z' };
        renderTaskManagement({ tasks: [groupedA, groupedB, solo, untouched] });

        const band = screen.getByTestId('task-folder-recent');
        const rows = within(band).getAllByTestId('sidebar-task-row').map(row => row.textContent || '');
        // groupedA/groupedB share a directory so the whole group lands in the
        // band as one folder entry; a task that was never opened does not count.
        expect(rows.filter(text => text.includes('Grouped'))).toHaveLength(2);
        expect(rows.some(text => text.includes('Solo task'))).toBe(true);
        expect(rows.some(text => text.includes('Untouched task'))).toBe(false);
        const bandGroup = within(band).getByTestId('task-workdir-folder');
        expect(within(bandGroup).getAllByTestId('sidebar-task-row')).toHaveLength(2);
        // Members share one directory, so run time decides who leads the group
        // (creation order would put Grouped B first).
        const groupRows = within(bandGroup).getAllByTestId('sidebar-task-row').map(row => row.textContent || '');
        expect(groupRows[0]).toContain('Grouped A');
        expect(groupRows[1]).toContain('Grouped B');
    });

    it('keeps cloud agents on the 云端 tab only and mixes both places into 最近任务', async () => {
        const resumeTask = vi.fn();
        const openGrant = vi.fn(async () => 'grant-1');
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: [{
                            id: 'cag_1',
                            name: '云端演示',
                            kind: 'session',
                            status: 'idle',
                            updated_at: '2026-11-23T12:00:00Z',
                        }],
                        enabled: true,
                    }),
                    OpenCloudAgentGrant: openGrant,
                    RemoteControlOp: vi.fn(async (_grant: string, name: string) => {
                        if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
                        if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\nhello'] });
                        return '{}';
                    }),
                },
            },
        };
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            tasks: [
                { ...baseProject, name: '本地演示', last_activity: '2026-11-23T11:00:00Z' },
                {
                    ...baseProject,
                    id: 'ws',
                    name: '工作区',
                    project_path: 'D:/tasks/ws',
                    tags: ['task_management', 'cloud_workspace:cws_a'],
                    last_activity: '2026-11-23T10:00:00Z',
                },
            ],
        });
        await act(async () => {
            await Promise.resolve();
        });
        // 本机树下不再重复云端分组：云端列表只住在机器栏的云端页签里。
        expect(screen.queryByTestId('task-folder-cloud')).toBeNull();
        const localPlace = screen.getByTestId('task-place-local');
        expect(localPlace.textContent).toContain('本地');
        const recent = screen.getByTestId('task-folder-recent');
        // The place mark says where the task runs: both local rows (本地演示
        // and the cloud-WORKSPACE 工作区) wear the laptop, and only the
        // cloud-agent row wears the cloud outline.
        expect(within(recent).getAllByTestId('task-place-icon-local')).toHaveLength(2);
        expect(within(recent).getAllByTestId('task-place-icon-cloud')).toHaveLength(1);
        expect(within(recent).queryByTestId('cloud-agent-kind')).toBeNull();
        expect(within(recent).queryByTestId('workspace-badge-local')).toBeNull();
        // The cloud row's time line stays bare: idle adds no word, and the
        // kind word (会话/编程) lives in the folder grouping, never under a row.
        const recentCloudTime = within(recent).getByTestId('cloud-agent-task-row').querySelector('time');
        expect(recentCloudTime?.textContent ?? '').not.toContain('会话');
        expect(screen.getAllByTestId('cloud-agent-task-row')).toHaveLength(1);
        // The trailing cloud-workspace glyph is gone (2026-12-03) — nothing
        // left to mis-file into the cloud-agent folder grouping.
        expect(screen.queryAllByTestId('task-cloud-workspace-icon')).toHaveLength(0);
        fireEvent.click(screen.getByTestId('task-machine-tab-cloud'));
        const cloudFolder = await screen.findByTestId('task-folder-cloud');
        expect(cloudFolder.textContent).toContain('云端');
        expect(within(cloudFolder).getByText('云端演示')).toBeTruthy();
        // The local cloud-WORKSPACE task (工作区) stays out of the cloud-agent
        // folder — the check the removed glyph used to carry.
        expect(within(cloudFolder).queryByText('工作区')).toBeNull();
        expect(within(cloudFolder).queryByTestId('task-place-icon-cloud')).toBeNull();
        expect(within(cloudFolder).getAllByTestId('task-status-mark').length).toBeGreaterThan(0);
        // No kind line under the rows — the folder already says 会话, and an
        // idle row's time line stays bare.
        expect(within(cloudFolder).queryByTestId('cloud-agent-kind')).toBeNull();
        const cloudRowTime = within(cloudFolder).getByTestId('cloud-agent-task-row').querySelector('time');
        expect(cloudRowTime?.textContent ?? '').not.toContain('会话');
        fireEvent.click(within(cloudFolder).getByText('云端演示'));
        await waitFor(() => {
            expect(openGrant).toHaveBeenCalledWith('cag_1');
            const session = remoteAssistantSessionSnapshot();
            expect(session?.taskName).toBe('云端演示');
            expect(session?.projectPath).toBe('cloud-agent:cag_1');
            expect(session?.offline).toBe(false);
            expect(session?.canSend).toBe(true);
        });
        expect(resumeTask).not.toHaveBeenCalled();
    });

    it('keeps 最近任务 and folder order when a cloud row is opened', async () => {
        const openGrant = vi.fn(async () => 'grant-1');
        // The Hub lists rows by creation time; pass them shuffled so the
        // assertions pin the client's run-time sort, not the payload order.
        const stampOf: Record<string, string> = {
            cag_f: '2026-11-23T10:00:00Z',
            cag_a: '2026-11-23T14:00:00Z',
            cag_d: '2026-11-23T09:00:00Z',
            cag_b: '2026-11-23T12:00:00Z',
            cag_e: '2026-11-23T08:00:00Z',
            cag_c: '2026-11-23T11:00:00Z',
        };
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: Object.keys(stampOf).map(id => ({
                            id,
                            name: `云端${id.slice(4).toUpperCase()}`,
                            kind: 'session',
                            status: 'idle',
                            updated_at: stampOf[id],
                        })),
                        enabled: true,
                    }),
                    OpenCloudAgentGrant: openGrant,
                    RemoteControlOp: vi.fn(async (_grant: string, name: string) => {
                        if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
                        return '{}';
                    }),
                },
            },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        await act(async () => {
            await Promise.resolve();
        });
        fireEvent.click(screen.getByTestId('task-machine-tab-cloud'));
        // Band cap is 5, so the band shows the newest five and stays a subset.
        const cloudFolder = await screen.findByTestId('task-folder-cloud');
        const band = screen.getByTestId('task-folder-recent');
        const bandOrder = () => within(band).getAllByTestId('cloud-agent-task-row').map(row => row.getAttribute('data-cloud-agent'));
        const folderOrder = () => within(cloudFolder).getAllByTestId('cloud-agent-task-row').map(row => row.getAttribute('data-cloud-agent'));
        expect(bandOrder()).toEqual(['cag_a', 'cag_b', 'cag_c', 'cag_f', 'cag_d']);
        expect(folderOrder()).toEqual(['cag_a', 'cag_b', 'cag_c', 'cag_f', 'cag_d', 'cag_e']);

        // Opening the oldest row (outside the band) must not lift it into the
        // band or move any row: the hub stamp advances only when a turn
        // really runs.
        fireEvent.click(within(cloudFolder).getByText('云端E'));
        await waitFor(() => {
            expect(openGrant).toHaveBeenCalledWith('cag_e');
        });
        await act(async () => {
            await Promise.resolve();
        });
        expect(bandOrder()).toEqual(['cag_a', 'cag_b', 'cag_c', 'cag_f', 'cag_d']);
        expect(folderOrder()).toEqual(['cag_a', 'cag_b', 'cag_c', 'cag_f', 'cag_d', 'cag_e']);
    });

    it('keeps the newer cloud list when an older response arrives later', async () => {
        vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
        try {
            const pending: Array<(value: unknown) => void> = [];
            const row = (status: string, lastTurn: string, requestId: string) => ({
                instances: [{
                    id: 'cag_1',
                    name: '云端演示',
                    kind: 'session',
                    status,
                    updated_at: '2026-11-23T12:00:00Z',
                    last_turn_status: lastTurn,
                    last_turn_request_id: requestId,
                }],
                enabled: true,
            });
            (window as unknown as { go?: unknown }).go = {
                main: { App: { ListCloudAgents: () => new Promise(resolve => { pending.push(resolve); }) } },
            };
            renderTaskManagement({ lang: 'zh', tasks: [] });
            await act(async () => { await Promise.resolve(); });
            const firstWave = pending.length;
            expect(firstWave).toBeGreaterThanOrEqual(2);
            await act(async () => { vi.advanceTimersByTime(30000); });
            expect(pending.length).toBe(firstWave + 1);
            const mark = () => within(screen.getByTestId('cloud-agent-task-row')).getByTestId('task-status-mark');
            await act(async () => {
                pending[firstWave]({ ...row('idle', 'finished', 'req-2') });
                await Promise.resolve();
            });
            expect(mark().getAttribute('data-status')).toBe('completed');
            await act(async () => {
                pending[firstWave - 1]({ ...row('running', 'running', 'req-1') });
                await Promise.resolve();
            });
            expect(mark().getAttribute('data-status')).toBe('completed');
            expect(mark().getAttribute('aria-label')).toBe('已完成');
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps the 本机 empty state working without the cloud folder (band permitting)', async () => {
        // 没有本地任务、云端实例也从没被打开（updated_at 为空 → 不进最近 band）
        // 时，删除本机树里的云端分组后列表会真正变空，空状态必须顶上。
        (window as unknown as { go?: unknown }).go = {
            main: { App: { ListCloudAgents: async () => ({
                instances: [{ id: 'cag_1', name: '云端演示', kind: 'session', status: 'idle', updated_at: '' }],
                enabled: true,
            }) } },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        await screen.findByTestId('task-machine-tab-cloud');
        expect(screen.queryByTestId('task-folder-recent')).toBeNull();
        expect(screen.getByText('暂无任务')).toBeTruthy();
        cleanup();
        // 打开过的云端实例（updated_at 可作 recency）进最近 band：band 替列表
        // 占位，此时不再叠加「暂无任务」。
        (window as unknown as { go?: unknown }).go = {
            main: { App: { ListCloudAgents: async () => ({
                instances: [{ id: 'cag_1', name: '云端演示', kind: 'session', status: 'idle', updated_at: '2026-11-23T12:00:00Z' }],
                enabled: true,
            }) } },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        await screen.findByTestId('task-folder-recent');
        expect(screen.queryByText('暂无任务')).toBeNull();
        cleanup();
        // 搜索词把最近 band 收起来：即便云端实例能匹配（匹配结果只在云端页签
        // 出现），本机页签也不能留空白，且文案要区分「没有匹配的任务」。
        (window as unknown as { go?: unknown }).go = {
            main: { App: { ListCloudAgents: async () => ({
                instances: [{ id: 'cag_1', name: '云端演示', kind: 'session', status: 'idle', updated_at: '2026-11-23T12:00:00Z' }],
                enabled: true,
            }) } },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        fireEvent.change(await screen.findByTestId('task-pane-search'), { target: { value: '云端' } });
        await waitFor(() => {
            expect(screen.getByText('没有匹配的任务')).toBeTruthy();
        });
    });

    it('shows the cloud machine tab only when Hub has enabled cloud agents', async () => {
        (window as unknown as { go?: unknown }).go = {
            main: { App: { ListCloudAgents: async () => ({ instances: [], enabled: false }) } },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        await act(async () => {
            await Promise.resolve();
            await Promise.resolve();
        });
        expect(screen.queryByTestId('task-machine-tab-cloud')).toBeNull();
        cleanup();
        (window as unknown as { go?: unknown }).go = {
            main: { App: { ListCloudAgents: async () => ({ instances: [], enabled: true }) } },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        await waitFor(() => {
            expect(screen.getByTestId('task-machine-tab-cloud').textContent).toContain('云端');
        });
        expect(screen.queryByTestId('task-folder-cloud')).toBeNull();
        const tabs = screen.getAllByRole('tab').map(tab => tab.getAttribute('data-testid'));
        expect(tabs[0]).toBe('task-machine-tab-local');
        expect(tabs[1]).toBe('task-machine-tab-cloud');
        expect(cloudTaskPlaceSnapshot()).toEqual({ enabled: true, selected: false });
        fireEvent.click(screen.getByTestId('task-machine-tab-cloud'));
        await waitFor(() => {
            expect(cloudTaskPlaceSnapshot()).toEqual({ enabled: true, selected: true });
        });
        fireEvent.click(screen.getByTestId('task-machine-tab-local'));
        await waitFor(() => {
            expect(cloudTaskPlaceSnapshot().selected).toBe(false);
        });
    });

    it('defaults the next new task to 云端 while a cloud task is open', async () => {
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: [{
                            id: 'cag_1',
                            name: '云端演示',
                            kind: 'session',
                            status: 'idle',
                            updated_at: '2026-11-23T12:00:00Z',
                        }],
                        enabled: true,
                    }),
                    OpenCloudAgentGrant: async () => 'grant-1',
                    RemoteControlOp: async (_grant: string, name: string) => {
                        if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
                        if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
                        return '{}';
                    },
                },
            },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        fireEvent.click(await screen.findByTestId('task-machine-tab-cloud'));
        const cloudFolder = await screen.findByTestId('task-folder-cloud');
        fireEvent.click(within(cloudFolder).getByText('云端演示'));
        await waitFor(() => {
            expect(cloudTaskPlaceSnapshot()).toEqual({ enabled: true, selected: true });
            expect(screen.getByTestId('task-machine-tab-cloud').getAttribute('aria-selected')).toBe('true');
        });
    });

    it('keeps the cloud catalog when a later list refresh fails', async () => {
        const instance = {
            id: 'cag_1',
            name: '云端演示',
            kind: 'session',
            status: 'idle',
            updated_at: '2026-11-23T12:00:00Z',
        };
        let list: () => Promise<unknown> = async () => ({ instances: [instance], enabled: true });
        (window as unknown as { go?: unknown }).go = {
            main: { App: { ListCloudAgents: () => list() } },
        };
        renderTaskManagement({ lang: 'zh', tasks: [] });
        // 本机树不再有云端分组，先点页签才看得到云端列表。
        expect(screen.queryByTestId('task-folder-cloud')).toBeNull();
        fireEvent.click(await screen.findByTestId('task-machine-tab-cloud'));
        const cloudFolder = await screen.findByTestId('task-folder-cloud');
        expect(within(cloudFolder).getByText('云端演示')).toBeTruthy();
        await waitFor(() => {
            expect(cloudTaskPlaceSnapshot()).toEqual({ enabled: true, selected: true });
        });

        list = async () => {
            throw new Error('hub down');
        };
        await act(async () => {
            requestCloudAgentListRefresh();
        });
        await act(async () => {
            await Promise.resolve();
        });
        expect(screen.getByTestId('task-machine-tab-cloud').textContent).toContain('云端');
        expect(within(screen.getByTestId('task-folder-cloud')).getByText('云端演示')).toBeTruthy();
        expect(cloudTaskPlaceSnapshot()).toEqual({ enabled: true, selected: true });

        list = async () => ({ instances: [], enabled: false });
        await act(async () => {
            requestCloudAgentListRefresh();
        });
        await waitFor(() => {
            expect(screen.queryByTestId('task-machine-tab-cloud')).toBeNull();
            expect(screen.queryByTestId('task-folder-cloud')).toBeNull();
            expect(cloudTaskPlaceSnapshot()).toEqual({ enabled: false, selected: false });
        });
    });

    it('keeps the 最近任务 band count at the configured entry cap', () => {
        const tasks = Array.from({ length: 7 }, (_, i) => ({
            ...baseProject,
            id: `recent-${i}`,
            name: `Recent ${i}`,
            project_path: `D:/work/tasks/recent-${i}`,
            working_dir: `D:/work/dir-${i}`,
            created_at: `2026-01-0${i + 1}T00:00:00Z`,
            last_activity: `2026-09-0${i + 1}T00:00:00Z`,
        }));
        renderTaskManagement({ tasks });
        const band = screen.getByTestId('task-folder-recent');
        // Default is five entries, newest activity first.
        const rows = within(band).getAllByTestId('sidebar-task-row').map(row => row.textContent || '');
        expect(rows).toHaveLength(5);
        expect(rows[0]).toContain('Recent 6');
        expect(rows[4]).toContain('Recent 2');
    });

    it('always sorts rows by the last finish time, ignoring a saved manual order', () => {
        const older = { ...baseProject, id: 'older', name: 'Older task', project_path: 'D:/work/tasks/older', created_at: '2026-01-01T00:00:00Z', last_activity: '2026-09-01T00:00:00Z' };
        const newer = { ...baseProject, id: 'newer', name: 'Newer task', project_path: 'D:/work/tasks/newer', created_at: '2026-08-01T00:00:00Z', last_activity: '2026-01-01T00:00:00Z' };
        // An older build saved a drag arrangement that puts the older row first.
        localStorage.setItem(LEGACY_TASK_LIST_ORDER_STORAGE_KEY, JSON.stringify([taskOrderKey(newer), taskOrderKey(older)]));
        try {
            const view = renderTaskManagement({ tasks: [older, newer] });
            // The 最近任务 band mirrors these rows; assert on the real folder.
            const realRows = () => screen.getAllByTestId('sidebar-task-row')
                .filter(row => !row.closest('[data-testid="task-folder-recent"]'));
            const names = () => realRows().map(row => row.textContent || '');
            // The task that finished last leads even though the saved order
            // listed it second, and the retired key is cleared on mount.
            expect(names()[0]).toContain('Older task');
            expect(names()[1]).toContain('Newer task');
            expect(localStorage.getItem(LEGACY_TASK_LIST_ORDER_STORAGE_KEY)).toBeNull();

            // A later finish lifts its row: there is no drag surface left.
            view.rerenderWith({ tasks: [{ ...newer, last_activity: '2026-09-03T00:00:00Z' }, older] });
            expect(names()[0]).toContain('Newer task');
            expect(names()[1]).toContain('Older task');
            expect(screen.queryByTestId('task-drag-handle')).toBeNull();
        } finally {
            localStorage.removeItem(LEGACY_TASK_LIST_ORDER_STORAGE_KEY);
        }
    });

    it('sorts by pinned state and last run time', () => {
        const older = { ...baseProject, id: 'older', project_path: 'D:/work/tasks/older', created_at: '2026-01-01T00:00:00Z', last_activity: '2026-09-01T00:00:00Z' };
        const newer = { ...baseProject, id: 'newer', project_path: 'D:/work/tasks/newer', created_at: '2026-08-01T00:00:00Z', last_activity: '2026-01-01T00:00:00Z' };
        const pinned = { ...baseProject, id: 'pinned', project_path: 'D:/work/tasks/pinned', pinned: true, created_at: '2025-01-01T00:00:00Z' };

        // The task that ran last leads, even when it was created earlier.
        expect(sortTaskManagementItems([older, newer, pinned]).map(task => task.id)).toEqual(['pinned', 'older', 'newer']);
        // A later run lifts the row: opening writes nothing, so only a real
        // run's memory entries move it. rerun keeps the id 'newer'.
        const rerun = { ...newer, last_activity: '2026-09-02T00:00:00Z' };
        expect(sortTaskManagementItems([older, rerun, pinned]).map(task => task.id)).toEqual(['pinned', 'newer', 'older']);

        const legacyA = { ...baseProject, id: 'legacy-a', project_path: 'D:/work/tasks/legacy-a', last_activity: '2026-09-01T00:00:00Z' };
        const legacyB = { ...baseProject, id: 'legacy-b', project_path: 'D:/work/tasks/legacy-b', last_activity: '2026-01-01T00:00:00Z' };
        expect(sortTaskManagementItems([legacyB, legacyA]).map(task => task.id)).toEqual(['legacy-a', 'legacy-b']);
        expect(sortTaskManagementItems([{ ...legacyB, last_activity: '2026-09-03T00:00:00Z' }, legacyA]).map(task => task.id)).toEqual(['legacy-b', 'legacy-a']);

        // A task that never ran borrows its creation time, so a fresh task
        // starts on top until another task actually runs past it.
        const neverRan = { ...baseProject, id: 'never', project_path: 'D:/work/tasks/never', created_at: '2026-07-01T00:00:00Z' };
        expect(sortTaskManagementItems([neverRan, newer, older]).map(task => task.id)).toEqual(['older', 'never', 'newer']);
    });

    it('highlights the task matching the current AI tab and clears it for the local assistant', () => {
        const expertTask = {
            id: 'task-expert',
            name: 'Paper review',
            project_path: 'D:/work/tasks/expert-paper',
            tags: ['task_management', 'source:expert:paper-review'],
        };
        const rendered = renderTaskManagement({
            tasks: [baseProject, expertTask],
            activeAssistantTask: { projectPath: baseProject.project_path },
        });
        const { rerender, container, ...props } = rendered;
        expect(container.querySelectorAll('[data-testid="sidebar-task-row"]').length).toBe(2);

        const rows = screen.getAllByTestId('sidebar-task-row');
        expect(rows[0].getAttribute('data-active')).toBe('true');
        expect(rows[1].getAttribute('data-active')).toBe('false');
        expect(rows[0].querySelector('.sidebar-task-row')?.classList.contains('is-active')).toBe(true);
        expect(rows[0].querySelector('.sidebar-task-row')?.getAttribute('aria-current')).toBe('true');
        expect(rows[0].querySelector('.sidebar-task-row')?.getAttribute('style') || '').toContain('theme-primary');

        rerender(<SidebarTaskManagement {...props} tasks={[baseProject, expertTask]} activeAssistantTask={{ expertId: 'paper-review' }} />);
        const expertRows = screen.getAllByTestId('sidebar-task-row');
        expect(expertRows[0].getAttribute('data-active')).toBe('false');
        expect(expertRows[1].getAttribute('data-active')).toBe('true');

        rerender(<SidebarTaskManagement {...props} tasks={[baseProject, expertTask]} activeAssistantTask={null} />);
        const cleared = screen.getAllByTestId('sidebar-task-row');
        expect(cleared.every((row) => row.getAttribute('data-active') === 'false')).toBe(true);
        expect(cleared.every((row) => !row.querySelector('.sidebar-task-row.is-active'))).toBe(true);
    });

    it('highlights only one row when multiple sibling tasks share a working_dir or cloud workspace', () => {
        const direct = {
            ...baseProject,
            id: 'probe-direct',
            name: 'Direct probe',
            project_path: 'D:/work/repo_probe',
            working_dir: 'D:/work/repo_probe',
            last_activity: '2026-12-27T05:00:00Z',
        };
        const siblingA = {
            ...baseProject,
            id: 'probe-a',
            name: 'Probe A',
            project_path: 'C:/Users/me/.maclaw/data/tasks/probe-a',
            working_dir: 'D:/work/repo_probe',
            last_activity: '2026-12-27T04:00:00Z',
        };
        const siblingB = {
            ...baseProject,
            id: 'probe-b',
            name: 'Probe B',
            project_path: 'C:/Users/me/.maclaw/data/tasks/probe-b',
            working_dir: 'D:/work/repo_probe',
            last_activity: '2026-12-27T03:00:00Z',
        };
        const rendered = renderTaskManagement({
            tasks: [direct, siblingA, siblingB],
            activeAssistantTask: { projectPath: 'D:/work/repo_probe' },
        });
        const { rerender, container, ...props } = rendered;
        const activeRows = Array.from(container.querySelectorAll('[data-testid="sidebar-task-row"][data-active="true"]'));
        expect(activeRows.length).toBeGreaterThanOrEqual(1);
        expect(new Set(activeRows.map((row) => row.getAttribute('data-task-path')))).toEqual(new Set(['D:/work/repo_probe']));

        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_shared';
        const cloudPrimary = {
            ...baseProject,
            id: 'cloud-1',
            name: 'Cloud 1',
            project_path: cachePath,
            working_dir: cachePath,
            tags: ['task_management', 'cloud_workspace:cws_shared'],
            last_activity: '2026-12-27T05:00:00Z',
        };
        const cloudSibling = {
            ...baseProject,
            id: 'cloud-2',
            name: 'Cloud 2',
            project_path: 'C:/Users/me/.maclaw/data/tasks/cloud-2',
            working_dir: cachePath,
            tags: ['task_management', 'cloud_workspace:cws_shared'],
            last_activity: '2026-12-27T04:00:00Z',
        };
        rerender(
            <SidebarTaskManagement
                {...props}
                tasks={[cloudPrimary, cloudSibling]}
                activeAssistantTask={{ projectPath: cachePath, cloudWorkspaceId: 'cws_shared' }}
            />,
        );
        const activeCloudRows = Array.from(container.querySelectorAll('[data-testid="sidebar-task-row"][data-active="true"]'));
        expect(activeCloudRows.length).toBeGreaterThanOrEqual(1);
        expect(new Set(activeCloudRows.map((row) => row.getAttribute('data-task-path')))).toEqual(new Set([cachePath]));
    });

    it('scrolls the current task into view once the matching row mounts', () => {
        const original = HTMLElement.prototype.scrollIntoView;
        const scrollIntoView = vi.fn();
        HTMLElement.prototype.scrollIntoView = scrollIntoView;
        try {
            const rendered = renderTaskManagement({
                tasks: [],
                activeAssistantTask: { projectPath: baseProject.project_path },
            });
            expect(scrollIntoView).not.toHaveBeenCalled();
            const { rerender, container, ...props } = rendered;
            expect(container.querySelector('[data-testid="sidebar-task-row"]')).toBeNull();
            rerender(<SidebarTaskManagement {...props} tasks={[baseProject]} activeAssistantTask={{ projectPath: baseProject.project_path }} />);
            expect(scrollIntoView).toHaveBeenCalled();
            scrollIntoView.mockClear();
            rerender(<SidebarTaskManagement {...props} tasks={[baseProject]} activeAssistantTask={{ projectPath: baseProject.project_path }} taskListVisible={false} />);
            expect(scrollIntoView).not.toHaveBeenCalled();
            rerender(<SidebarTaskManagement {...props} tasks={[baseProject]} activeAssistantTask={{ projectPath: baseProject.project_path }} taskListVisible={true} />);
            expect(scrollIntoView).toHaveBeenCalled();
        } finally {
            HTMLElement.prototype.scrollIntoView = original;
        }
    });

    it('phrases the last run as a relative time under the title', () => {
        const now = Date.parse('2026-12-01T12:00:00Z');
        expect(taskRecentTimeLabel('', 'zh', now)).toBe('');
        expect(taskRecentTimeLabel('2026-12-01T11:59:30Z', 'zh', now)).toBe('刚刚');
        expect(taskRecentTimeLabel('2026-12-01T11:57:00Z', 'en', now)).toBe('3 minutes ago');
        expect(taskRecentTimeLabel('2026-12-01T11:00:00Z', 'zh', now)).toBe('1 小时前');
        expect(taskRecentTimeLabel('2026-12-01T00:00:00Z', 'en', now)).toBe('12 hours ago');
        expect(taskRecentTimeLabel('2026-11-30T11:00:00Z', 'zh', now)).toBe('昨天');
        expect(taskRecentTimeLabel('2026-11-29T12:00:00Z', 'zh', now)).toBe('2 天前');
        expect(taskRecentTimeLabel('2026-11-28T12:00:00Z', 'zh-Hant', now)).toBe('3 天前');
    });

    it('aligns the status mark with the title line instead of the whole card', () => {
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        const layout = css.match(/\.mc-task-pane \.sidebar-task-row > \.mc-task-status \{[^}]+\}/)?.[0] ?? '';
        expect(layout).toMatch(/align-self:\s*flex-start/);
        expect(layout).not.toMatch(/align-self:\s*center/);
        const more = css.match(/\.mc-task-pane \.sidebar-task-row \.mc-task-row-more:hover,[\s\S]*?\}/)?.[0] ?? '';
        expect(more).toMatch(/\.mc-task-pane \.sidebar-task-row \.mc-task-row-more:active/);
        expect(more).toMatch(/background:\s*transparent/);
        expect(more).toMatch(/transform:\s*none/);
        const time = css.match(/\.mc-sidebar-task-time \{[^}]+\}/)?.[0] ?? '';
        expect(time).toMatch(/color:\s*var\(--theme-text-muted\)/);
        expect(time).toMatch(/font-size:\s*10px/);
        expect(time).not.toMatch(/transparent/);
        const center = css.match(/\.mc-task-pane \.sidebar-task-row > span:not\(\.mc-task-status\)[^{]*\{[^}]+\}/)?.[0] ?? '';
        expect(center).toMatch(/align-self:\s*center/);
        expect(center).toMatch(/:not\(\[data-testid\^="task-place-icon-"\]\)/);
        const place = css.match(/\.mc-task-pane \.sidebar-task-row > span\[data-testid\^="task-place-icon-"\] \{[^}]+\}/)?.[0] ?? '';
        expect(place).toMatch(/align-self:\s*flex-start/);
        expect(place).toMatch(/margin-top:\s*1px/);
        expect(css).not.toMatch(/\.sidebar-task-row > \[data-testid\^="task-place-icon-"\]/);
    });

    it('shows the real workflow status and a stable task creation time rather than activity time', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                active_workflow: { type: 'coding', phase: 'quality_review', pending_review: true },
                created_at: '2026-01-01T00:00:00.000Z',
            }],
        });

        expect(screen.getByTestId('task-workflow-status').textContent).toBe('Review needed · Quality Review');
        expect(screen.getByLabelText('Task status: Review needed · Quality Review')).toBeTruthy();
        expect(screen.getByTestId('task-created-at').textContent).toMatch(/^Created 2026-01-01 /);
        expect(screen.queryByText('Stage output')).toBeNull();
    });

    it('classifies workflow state without treating a coding task as active runtime', () => {
        expect(workflowStatusForTask({ status: 'blocked', phase: 'implement' }, 'en')).toEqual({
            label: 'Needs attention', detail: 'Implement', tone: 'danger',
        });
        expect(workflowStatusForTask({ status: 'failed' }, 'zh-Hans')).toEqual({
            label: '失败', detail: undefined, tone: 'danger',
        });
        expect(workflowStatusForTask({ status: 'interrupted', pending_review: true }, 'zh-Hans')).toEqual({
            label: '已中断', detail: undefined, tone: 'warning',
        });
        expect(workflowStatusForTask({ status: 'paused', phase: 'implement' }, 'en')).toEqual({
            label: 'Paused', detail: 'Implement', tone: 'warning',
        });
        expect(workflowStatusForTask(undefined, 'en')).toBeNull();
        expect(taskCreationLabel('2026-01-01T00:00:00.000Z', 'en')).toMatch(/^Created 2026-01-01 /);
        expect(taskCreationLabel('not-a-date', 'en')).toBe('');
    });

    it('falls back to output-based completion when no workflow snapshot survives', () => {
        expect(workflowStatusForTaskRow(null, 'en')).toBeNull();
        expect(workflowStatusForTaskRow({ has_output: true }, 'en')).toEqual({
            label: 'Completed', tone: 'success',
        });
        // A genuinely running workflow still wins over stale output.
        expect(workflowStatusForTaskRow({ active_workflow: { status: 'running' }, has_output: true }, 'en')).toEqual({
            label: 'In progress', detail: undefined, tone: 'info',
        });
        // Terminal snapshots (cancelled) win over output too.
        expect(workflowStatusForTaskRow({ active_workflow: { status: 'cancelled' }, has_output: true }, 'en')).toEqual({
            label: 'Cancelled', detail: undefined, tone: 'neutral',
        });
    });

    it('keeps completed and cancelled workflow snapshots distinct', () => {
        expect(workflowStatusForTask({ status: 'completed', phase: 'review' }, 'en')).toEqual({
            label: 'Completed', detail: 'Review', tone: 'success',
        });
        expect(workflowStatusForTask({ status: 'cancelled', phase: 'implementation' }, 'en')).toEqual({
            label: 'Cancelled', detail: 'Implementation', tone: 'neutral',
        });
        expect(workflowStatusForTask({ status: 'cancelled', phase: 'implementation', pending_review: true }, 'en')).toEqual({
            label: 'Cancelled', detail: 'Implementation', tone: 'neutral',
        });
        expect(workflowStatusForTask({ status: 'completed', phase: 'review', pending_review: true }, 'en')).toEqual({
            label: 'Completed', detail: 'Review', tone: 'success',
        });
        expect(workflowStatusForTask({ status: ' COMPLETED ', phase: 'review' }, 'en')).toEqual({
            label: 'Completed', detail: 'Review', tone: 'success',
        });
        expect(workflowStatusForTask({ status: 'succeeded', phase: 'review' }, 'en')).toEqual({
            label: 'Completed', detail: 'Review', tone: 'success',
        });
        expect(workflowStatusForTask({ status: 'canceled', phase: 'review', pending_review: true }, 'en')).toEqual({
            label: 'Cancelled', detail: 'Review', tone: 'neutral',
        });
    });

    it('opens the current task row on a single click', () => {
        const resumeTask = vi.fn();
        const activateTask = vi.fn();
        renderTaskManagement({
            resumeTask,
            activateTask,
            activeAssistantTask: { projectPath: baseProject.project_path },
            openProjectTabPaths: [baseProject.project_path],
        });

        fireEvent.click(screen.getByTestId('sidebar-task-row').querySelector('.sidebar-task-row') as HTMLElement);

        expect(activateTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path }));
        expect(resumeTask).not.toHaveBeenCalled();
    });

    it('opens a closed task on a single click', async () => {
        let releaseResume: () => void = () => {};
        const resumeTask = vi.fn(() => new Promise<void>((resolve) => { releaseResume = resolve; }));
        renderTaskManagement({ resumeTask });

        fireEvent.click(screen.getByText('Build dashboard'));
        expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path }));

        // The rest of the same double-click gesture must not resume again.
        fireEvent.click(screen.getByText('Build dashboard'));
        fireEvent.doubleClick(screen.getByText('Build dashboard'));
        expect(resumeTask).toHaveBeenCalledTimes(1);
        await act(async () => { releaseResume(); });
    });

    it('opens again immediately when the previous open failed', async () => {
        const resumeTask = vi.fn().mockResolvedValue(false);
        renderTaskManagement({ resumeTask });

        fireEvent.click(screen.getByText('Build dashboard'));
        await waitFor(() => expect(resumeTask).toHaveBeenCalledTimes(1));

        fireEvent.click(screen.getByText('Build dashboard'));
        await waitFor(() => expect(resumeTask).toHaveBeenCalledTimes(2));
    });

    it('reveals the in-app cloud file panel when a cloud workspace task is restored by double-click', async () => {
        const resumeTask = vi.fn().mockResolvedValue(undefined);
        const revealed: Array<{ projectPath: string; workingDir: string }> = [];
        const onReveal = (event: Event) => {
            const detail = (event as CustomEvent<{ projectPath?: string; workingDir?: string }>).detail;
            revealed.push({
                projectPath: String(detail?.projectPath || ''),
                workingDir: String(detail?.workingDir || ''),
            });
        };
        window.addEventListener('ai-reveal-cloud-workspace-files', onReveal);
        try {
            renderTaskManagement({
                lang: 'zh',
                resumeTask,
                tasks: [{
                    ...baseProject,
                    name: '云端工作区任务1',
                    tags: ['task_management', 'cloud_workspace:cws_a'],
                    working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
                }],
            });
            fireEvent.doubleClick(screen.getByText('云端工作区任务1'));
            await waitFor(() => {
                expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({
                    project_path: baseProject.project_path,
                    tags: ['task_management', 'cloud_workspace:cws_a'],
                }));
            });
            expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
            expect(revealed).toEqual([{
                projectPath: baseProject.project_path,
                workingDir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            }]);
        } finally {
            window.removeEventListener('ai-reveal-cloud-workspace-files', onReveal);
        }
    });

    it('keeps task-management rows visible even when output backing is lost', () => {
        renderTaskManagement({
            tasks: [
                { ...baseProject, has_output: false, tags: ['task_management', 'task_user_created'] },
                { ...baseProject, id: 'task-2', name: 'Legacy task', project_path: 'D:/work/tasks/legacy', has_output: false, tags: ['manual_task', 'recent_task'] },
            ],
        });

        expect(screen.getByText('Build dashboard')).toBeTruthy();
        expect(screen.getByText('Legacy task')).toBeTruthy();
    });

    it('hides recent projects without tangible output', () => {
        renderTaskManagement({
            tasks: [
                { ...baseProject, has_output: false },
                { ...baseProject, id: 'task-2', name: 'Saved report', project_path: 'D:/work/tasks/saved-report', has_output: true },
            ],
        });

        expect(screen.queryByText('Build dashboard')).toBeNull();
        expect(screen.getByText('Saved report')).toBeTruthy();
    });

    it('shows the empty state when every recent project lacks output', () => {
        renderTaskManagement({ tasks: [{ ...baseProject, has_output: false }] });

        expect(screen.getByText('No tasks')).toBeTruthy();
        expect(screen.queryByText('No saved tasks')).toBeNull();
        expect(screen.queryByText('Build dashboard')).toBeNull();
    });

    it('uses system-style SVG icons instead of text type labels', () => {
        const { container } = renderTaskManagement({
            tasks: [
                baseProject,
                { ...baseProject, id: 'task-2', name: 'Forked task', project_path: 'D:/work/tasks/forked-task', tags: ['forked_task'] },
                { ...baseProject, id: 'task-3', name: 'Pinned task', project_path: 'D:/work/tasks/pinned-task', pinned: true },
                { ...baseProject, id: 'task-4', name: 'Pinned cloud', project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_pinned', tags: ['task_management'], pinned: true },
                { ...baseProject, id: 'task-5', name: 'Pinned coding', project_path: 'D:/work/tasks/pinned-coding', tags: ['coding_dev', 'task_management'], pinned: true },
            ],
        });

        // Plain chat rows carry no trailing type glyph anymore; fork/pin markers stay.
        expect(screen.queryByLabelText('Task')).toBeNull();
        expect(screen.getByLabelText('Referenced task').querySelector('svg')).toBeTruthy();
        const pinIcons = screen.getAllByLabelText('Pinned task');
        expect(pinIcons).toHaveLength(3);
        pinIcons.forEach(icon => expect(icon.querySelector('svg')).toBeTruthy());
        expect(screen.queryByTestId('task-pinned-badge')).toBeNull();
        expect(screen.queryByText('Pinned')).toBeNull();
        const pinnedRow = container.querySelector('[data-task-path="D:/work/tasks/pinned-task"]');
        expect(pinnedRow?.querySelector('.stsm-badge-row')).toBeNull();
        expect(container.textContent).not.toContain('TASK');
        expect(container.textContent).not.toContain('REF');
        expect(container.textContent).not.toContain('PIN');
    });

    it('shows an expert task as a normal resumable task item', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                id: 'expert-task-1',
                name: 'Literature Search Expert',
                project_path: 'D:/work/tasks/literature-search-expert',
                tags: ['task_management', 'source:expert:expert-literature-search'],
            }],
        });

        expect(screen.getByText('Literature Search Expert')).toBeTruthy();
        expect(screen.getByTestId('sidebar-task-row')).toBeTruthy();
    });

    it('uses a clear SVG create icon instead of a plain plus glyph', () => {
        renderTaskManagement();

        const createButton = screen.getByTestId('task-pane-new-task-wizard');

        expect(createButton.querySelector('svg')).toBeTruthy();
        expect(createButton.textContent).not.toContain('+');
    });

    it('puts machine tabs above the task list and keeps this computer on the left', () => {
        renderTaskManagement({ lang: 'zh' });
        const bar = screen.getByTestId('task-machine-bar');
        const list = screen.getByTestId('sidebar-task-list');
        const local = screen.getByTestId('task-machine-tab-local');
        const add = screen.getByTestId('task-machine-add');
        expect(bar.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(local.compareDocumentPosition(add) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(local.textContent).toContain('本机');
        expect(add.textContent).toBe('+');
        expect(screen.queryByRole('button', { name: /结束对本机/ })).toBeNull();
    });

    it('opens task search on the right from the pane field and closes it when cleared', () => {
        const seen: Array<{ type: string; detail?: unknown }> = [];
        const listener = (event: Event) => {
            const custom = event as CustomEvent;
            seen.push({ type: custom.type, detail: custom.detail });
        };
        window.addEventListener('maclaw:open-task-search', listener);
        window.addEventListener('maclaw:close-task-search', listener);
        try {
            renderTaskManagement({ lang: 'zh' });
            expect(screen.getByTestId('task-pane-search').getAttribute('placeholder')).toBe('搜索任务、云盘、知识库等');
            fireEvent.change(screen.getByTestId('task-pane-search'), { target: { value: '打印' } });
            expect(seen).toEqual([{ type: 'maclaw:open-task-search', detail: { query: '打印', epoch: 1 } }]);
            fireEvent.change(screen.getByTestId('task-pane-search'), { target: { value: '打印 ' } });
            expect(seen).toHaveLength(1);
            expect(screen.getByTestId('task-pane-search').getAttribute('role')).toBe('combobox');
            const panel = document.createElement('div');
            panel.id = 'project-search-panel';
            const row = document.createElement('div');
            row.className = 'psp-row';
            row.tabIndex = 0;
            panel.appendChild(row);
            document.body.appendChild(panel);
            fireEvent.keyDown(screen.getByTestId('task-pane-search'), { key: 'ArrowDown' });
            expect(document.activeElement).toBe(row);
            panel.remove();
            fireEvent.click(screen.getByRole('button', { name: '清除搜索' }));
            expect(seen.at(-1)).toEqual({ type: 'maclaw:close-task-search', detail: null });
            expect((screen.getByTestId('task-pane-search') as HTMLInputElement).value).toBe('');
        } finally {
            window.removeEventListener('maclaw:open-task-search', listener);
            window.removeEventListener('maclaw:close-task-search', listener);
        }
    });

    it('hosts the sidebar collapse toggles at the search row while the pane is mounted', () => {
        const onTogglePane = vi.fn();
        const onToggleRail = vi.fn();
        renderTaskManagement({
            lang: 'zh',
            sidebarToggles: { paneCollapsed: false, railCollapsed: false, onTogglePane, onToggleRail },
        });

        // Both buttons live in the search row's wrapper, next to the field.
        const row = screen.getByTestId('task-pane-search-row');
        const paneToggle = row.querySelector('[data-testid="task-pane-toggle"]');
        const railToggle = row.querySelector('[data-testid="nav-rail-toggle"]');
        expect(paneToggle).toBeTruthy();
        expect(railToggle).toBeTruthy();
        expect(paneToggle!.getAttribute('title')).toBe('收起任务列表 (Ctrl+B)');
        expect(railToggle!.getAttribute('title')).toBe('收起功能栏 (Ctrl+Shift+B)');
        fireEvent.click(paneToggle!);
        fireEvent.click(railToggle!);
        expect(onTogglePane).toHaveBeenCalledTimes(1);
        expect(onToggleRail).toHaveBeenCalledTimes(1);
    });

    it('header 新建任务 button opens the assistant wizard page instead of the create dialog', () => {
        renderTaskManagement();

        const wizardEvent = new CustomEvent('maclaw:open-new-task-wizard');
        const listener = vi.fn();
        window.addEventListener('maclaw:open-new-task-wizard', listener);
        try {
            fireEvent.click(screen.getByTestId('task-pane-new-task-wizard'));
            expect(listener).toHaveBeenCalledTimes(1);
            expect(wizardEvent.type).toBe('maclaw:open-new-task-wizard');
        } finally {
            window.removeEventListener('maclaw:open-new-task-wizard', listener);
        }
        // The legacy create dialog stays closed.
        expect(screen.queryByTestId('task-create-guidance')).toBeNull();
    });

    it('requests saving the current main chat as a task from the header button', () => {
        const dispatchSpy = vi.spyOn(window, 'dispatchEvent');
        renderTaskManagement();

        const saveButton = screen.getByTitle('Save current chat as task');
        expect(screen.getByText('Save as Task')).toBeTruthy();
        expect(saveButton.querySelector('svg')).toBeTruthy();
        fireEvent.click(saveButton);

        expect(dispatchSpy).toHaveBeenCalledWith(expect.objectContaining({ type: 'ai-save-current-chat-as-task' }));
    });

    it('blocks task switching while the assistant is warming up', () => {
        const resumeTask = vi.fn();
        const onTaskSwitchBlocked = vi.fn();
        renderTaskManagement({ assistantReady: false, resumeTask, onTaskSwitchBlocked });

        fireEvent.click(screen.getByText('Build dashboard'));

        expect(resumeTask).not.toHaveBeenCalled();
        expect(onTaskSwitchBlocked).toHaveBeenCalledTimes(1);
    });

    it('skips restore progress when the matching assistant tab is already open', async () => {
        const resumeTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({
            resumeTask,
            openProjectTabPaths: [baseProject.project_path],
        });

        fireEvent.doubleClick(screen.getByText('Build dashboard'));

        await waitFor(() => expect(resumeTask).toHaveBeenCalledTimes(1));
        expect(screen.queryByText('Restoring...')).toBeNull();
        expect(screen.queryByLabelText('Restoring task')).toBeNull();
    });

    it('shows restore progress for an already-open cloud workspace tab that has not recovered its lock', async () => {
        const cloudTask = {
            id: 'task-cloud',
            name: 'AI math foundations',
            project_path: 'D:/work/tasks/math-book',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
            tags: ['task_management', 'cloud_workspace:cws_math'],
        };
        let resolveOpen: () => void = () => {};
        const resumeTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveOpen = resolve;
        }));
        renderTaskManagement({
            tasks: [cloudTask],
            resumeTask,
            openProjectTabPaths: [cloudTask.project_path],
            openProjectTabIdentities: [{ projectPath: cloudTask.project_path, cloudWorkspaceId: 'cws_math' }],
        });

        fireEvent.doubleClick(screen.getByText('AI math foundations'));

        expect(resumeTask).toHaveBeenCalledTimes(1);
        expect(screen.getByLabelText('Restoring...')).toBeTruthy();
        expect(screen.getByLabelText('Restoring task')).toBeTruthy();
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();

        resolveOpen();
        await waitFor(() => expect(screen.queryByText('Restoring...')).toBeNull());
    });

    it('skips restore progress for an already-open cloud workspace tab that already holds the lock', async () => {
        markCloudWorkspaceLeaseEnsured('cws_math');
        const cloudTask = {
            id: 'task-cloud',
            name: 'AI math foundations',
            project_path: 'D:/work/tasks/math-book',
            working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
            tags: ['task_management', 'cloud_workspace:cws_math'],
        };
        const resumeTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({
            tasks: [cloudTask],
            resumeTask,
            openProjectTabPaths: [cloudTask.project_path],
            openProjectTabIdentities: [{ projectPath: cloudTask.project_path, cloudWorkspaceId: 'cws_math' }],
        });

        fireEvent.doubleClick(screen.getByText('AI math foundations'));

        await waitFor(() => expect(resumeTask).toHaveBeenCalledTimes(1));
        expect(screen.queryByText('Restoring...')).toBeNull();
        expect(screen.queryByLabelText('Restoring task')).toBeNull();
    });

    it('shows restore progress and ignores duplicate opens while a task is opening', async () => {
        let resolveOpen: () => void = () => {};
        const resumeTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveOpen = resolve;
        }));
        renderTaskManagement({ resumeTask });

        fireEvent.doubleClick(screen.getByText('Build dashboard'));
        fireEvent.doubleClick(screen.getByText('Build dashboard'));

        expect(resumeTask).toHaveBeenCalledTimes(1);
        expect(screen.getByLabelText('Restoring...')).toBeTruthy();
        expect(screen.getByLabelText('Restoring task')).toBeTruthy();
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
        const busyRow = screen.getByLabelText('Restoring task').closest('.sidebar-task-row') as HTMLElement;
        expect(busyRow.classList.contains('is-busy')).toBe(true);
        expect(busyRow.style.opacity).toBe('');
        expect(busyRow.querySelector('[data-testid="task-working-dir"]')).toBeNull();
        expect(busyRow.querySelector('.sidebar-task-progress__track')).toBeTruthy();

        resolveOpen();
        await waitFor(() => expect(screen.queryByText('Restoring...')).toBeNull());
        expect(busyRow.querySelector('[data-testid="workspace-badge-local"]')).toBeNull();
        expect(busyRow.querySelector('.sidebar-task-progress__track')).toBeNull();
    });

    it('passes the clicked task row when reopening it', async () => {
        const expertTask = {
            ...baseProject,
            tags: ['task_management', 'source:expert:expert-paper'],
        };
        const resumeTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ tasks: [expertTask], resumeTask });

        fireEvent.doubleClick(screen.getByText('Build dashboard'));

        await waitFor(() => expect(resumeTask).toHaveBeenCalledWith(
            expertTask.project_path,
            expect.objectContaining({ tags: expertTask.tags }),
        ));
    });

    it('emits project close event when removing a task', async () => {
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const refreshTasks = vi.fn();
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            hideTask,
            refreshTasks,
            setTaskContextMenu,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(baseProject.project_path, undefined, true));
        expect(EventsEmit).toHaveBeenCalledWith('project-task:closed', baseProject.project_path);
        expect(refreshTasks).toHaveBeenCalledTimes(1);
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
    });

    it('shows an inline progress bar on the task being removed', async () => {
        let finishRemove: (() => void) | undefined;
        const hideTask = vi.fn(() => new Promise<void>(resolve => { finishRemove = resolve; }));
        renderTaskManagement({
            hideTask,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        expect((await screen.findByTestId('task-remove-progress')).getAttribute('aria-label')).toBe('Removing task');
        expect(screen.getByLabelText('Removing task...')).toBeTruthy();
        const removingRow = screen.getByText('Build dashboard').closest('[data-testid="sidebar-task-row"]') as HTMLElement;
        expect(removingRow.querySelector('[data-testid="task-working-dir"]')).toBeNull();
        expect(removingRow.contains(screen.getByTestId('task-remove-progress'))).toBe(true);
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
        const removingMark = screen.getByTestId('task-status-mark');
        expect(removingMark.getAttribute('data-status')).toBe('running');
        expect(removingMark.getAttribute('aria-label')).toBe('Removing task...');
        expect(removingMark.querySelector('.mc-task-status__spin')).toBeTruthy();
        expect(hideTask).toHaveBeenCalledWith(baseProject.project_path, undefined, true);

        finishRemove?.();
        await waitFor(() => expect(screen.queryByTestId('task-remove-progress')).toBeNull());
    });

    it('keeps the task in place and reports a failed removal', async () => {
        const hideTask = vi.fn().mockRejectedValue(new Error('backend unavailable'));
        const refreshTasks = vi.fn();
        renderTaskManagement({
            hideTask,
            refreshTasks,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        expect((await screen.findByTestId('task-remove-error')).textContent).toContain('backend unavailable');
        expect(screen.getByText('Build dashboard')).toBeTruthy();
        expect(screen.queryByTestId('task-remove-progress')).toBeNull();
        expect(EventsEmit).not.toHaveBeenCalledWith('project-task:closed', baseProject.project_path);
        expect(refreshTasks).not.toHaveBeenCalled();
    });

    it('keeps each task removal error visible when concurrent removals fail', async () => {
        const secondProject = { ...baseProject, id: 'task-2', name: 'Review notes', project_path: 'D:/work/tasks/review-notes' };
        const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
        const hideTask = vi.fn((projectPath: string) => Promise.reject(new Error(projectPath === baseProject.project_path ? 'first failure' : 'second failure')));
        const { rerender } = renderTaskManagement({
            tasks: [baseProject, secondProject],
            hideTask,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();
        await screen.findByText('first failure');

        rerender(<SidebarTaskManagement
            lang="en"
            tasks={[baseProject, secondProject]}
            renamingTaskPath={null}
            setRenamingTaskPath={vi.fn()}
            renameValue=""
            setRenameValue={vi.fn()}
            resumeTask={vi.fn()}
            createTask={vi.fn()}
            refreshTasks={vi.fn()}
            taskContextMenu={{ x: 10, y: 20, projectPath: secondProject.project_path, name: secondProject.name, pinned: false }}
            setTaskContextMenu={vi.fn()}
            renameTask={vi.fn()}
            pinTask={vi.fn()}
            hideTask={hideTask}
        />);
        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        await screen.findByText('second failure');
        expect(screen.getAllByTestId('task-remove-error')).toHaveLength(2);
        consoleError.mockRestore();
    });

    it('does not announce or refresh when the guarded removal is skipped', async () => {
        const hideTask = vi.fn().mockResolvedValue(false);
        const refreshTasks = vi.fn();
        renderTaskManagement({
            hideTask,
            refreshTasks,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(baseProject.project_path, undefined, true));
        expect(screen.getByText('Build dashboard')).toBeTruthy();
        expect(screen.queryByTestId('task-remove-progress')).toBeNull();
        expect(screen.queryByTestId('task-remove-error')).toBeNull();
        expect(EventsEmit).not.toHaveBeenCalledWith('project-task:closed', baseProject.project_path);
        expect(refreshTasks).not.toHaveBeenCalled();
    });

    it('keeps progress on every row while separate removals are in flight', async () => {
        const secondProject = { ...baseProject, id: 'task-2', name: 'Review notes', project_path: 'D:/work/tasks/review-notes' };
        const pending = new Map<string, () => void>();
        const hideTask = vi.fn((projectPath: string) => new Promise<void>(resolve => { pending.set(projectPath, resolve); }));
        const { rerender } = renderTaskManagement({
            tasks: [baseProject, secondProject],
            hideTask,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();
        await screen.findByTestId('task-remove-progress');

        rerender(<SidebarTaskManagement
            lang="en"
            tasks={[baseProject, secondProject]}
            renamingTaskPath={null}
            setRenamingTaskPath={vi.fn()}
            renameValue=""
            setRenameValue={vi.fn()}
            resumeTask={vi.fn()}
            createTask={vi.fn()}
            refreshTasks={vi.fn()}
            taskContextMenu={{ x: 10, y: 20, projectPath: secondProject.project_path, name: secondProject.name, pinned: false }}
            setTaskContextMenu={vi.fn()}
            renameTask={vi.fn()}
            pinTask={vi.fn()}
            hideTask={hideTask}
        />);
        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        await waitFor(() => expect(screen.getAllByTestId('task-remove-progress')).toHaveLength(2));
        expect(hideTask).toHaveBeenCalledTimes(2);

        pending.get(baseProject.project_path)?.();
        pending.get(secondProject.project_path)?.();
        await waitFor(() => expect(screen.queryByTestId('task-remove-progress')).toBeNull());
    });

    it('still refreshes after remove when project close event emit fails', async () => {
        eventsEmitMock.mockImplementationOnce(() => { throw new Error('runtime unavailable'); });
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const refreshTasks = vi.fn();
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            hideTask,
            refreshTasks,
            setTaskContextMenu,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByText('Remove'));
        await confirmRemoveDialog();

        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(baseProject.project_path, undefined, true));
        expect(refreshTasks).toHaveBeenCalledTimes(1);
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
    });

    it('confirms before removing a task whose tab is open, then removes it', async () => {
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const refreshTasks = vi.fn();
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            hideTask,
            refreshTasks,
            setTaskContextMenu,
            openProjectTabPaths: [baseProject.project_path.replace(/\//g, '\\')],
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        // The remove entry stays available even while the tab is open.
        const removeItem = screen.getByTestId('task-context-remove');
        expect(removeItem.getAttribute('data-disabled')).toBeNull();
        expect(removeItem.getAttribute('aria-disabled')).toBeNull();
        fireEvent.click(removeItem);

        const dialog = await screen.findByRole('dialog');
        expect(within(dialog).getByText(/currently open/)).toBeTruthy();
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
        expect(hideTask).not.toHaveBeenCalled();

        fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));

        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(baseProject.project_path, undefined, true));
        expect(EventsEmit).toHaveBeenCalledWith('project-task:closed', baseProject.project_path);
        expect(refreshTasks).toHaveBeenCalledTimes(1);
    });

    it('keeps the task when the removal confirm is cancelled', async () => {
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const refreshTasks = vi.fn();
        renderTaskManagement({
            hideTask,
            refreshTasks,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        fireEvent.click(screen.getByTestId('task-context-remove'));
        const dialog = await screen.findByRole('dialog');
        fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));

        await act(async () => { await Promise.resolve(); });
        expect(hideTask).not.toHaveBeenCalled();
        expect(refreshTasks).not.toHaveBeenCalled();
        expect(screen.getByText('Build dashboard')).toBeTruthy();
    });

    it('confirms before removing a task whose expert tab is open', async () => {
        const expertTask = {
            ...baseProject,
            tags: ['task_management', 'source:expert:expert-paper'],
        };
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const refreshTasks = vi.fn();
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            tasks: [expertTask],
            hideTask,
            refreshTasks,
            setTaskContextMenu,
            openExpertTabIDs: ['expert-paper'],
            taskContextMenu: { x: 10, y: 20, projectPath: expertTask.project_path, name: expertTask.name, pinned: false, tags: expertTask.tags },
        });

        const removeItem = screen.getByTestId('task-context-remove');
        expect(removeItem.getAttribute('data-disabled')).toBeNull();
        fireEvent.click(removeItem);

        const dialog = await screen.findByRole('dialog');
        expect(within(dialog).getByText(/currently open/)).toBeTruthy();
        expect(hideTask).not.toHaveBeenCalled();

        fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));

        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(expertTask.project_path, expertTask.tags, true));
        expect(refreshTasks).toHaveBeenCalledTimes(1);
    });

    it('activates an open task instance on single click without resuming', async () => {
        const resumeTask = vi.fn();
        const activateTask = vi.fn();
        renderTaskManagement({
            resumeTask,
            activateTask,
            openProjectTabPaths: [baseProject.project_path.replace(/\//g, '\\')],
        });

        fireEvent.click(screen.getByText('Build dashboard'));

        expect(activateTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path }));
        expect(resumeTask).not.toHaveBeenCalled();
    });

    it('opens a closed task from the title and keeps the more button from opening it', () => {
        const resumeTask = vi.fn();
        const activateTask = vi.fn();
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({ resumeTask, activateTask, setTaskContextMenu });

        expect(screen.queryByTestId('task-working-dir')).toBeNull();
        fireEvent.click(screen.getByText('Build dashboard'));
        expect(activateTask).not.toHaveBeenCalled();
        expect(OpenProjectDirectory).not.toHaveBeenCalled();
        expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path }));
        expect(setTaskContextMenu).not.toHaveBeenCalled();

        const more = screen.getByTestId('task-row-more');
        expect(more.getAttribute('aria-haspopup')).toBe('menu');
        fireEvent.keyDown(more, { key: 'Enter' });
        fireEvent.keyDown(more, { key: ' ' });
        expect(resumeTask).toHaveBeenCalledTimes(1);
        fireEvent.click(more);
        expect(resumeTask).toHaveBeenCalledTimes(1);
        expect(setTaskContextMenu).toHaveBeenCalledWith(expect.objectContaining({
            projectPath: baseProject.project_path,
            name: 'Build dashboard',
        }));
    });

    it('anchors a keyboard context menu on the task row and keeps a pointer menu on the click', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({ setTaskContextMenu });
        const row = screen.getByText('Build dashboard').closest('.sidebar-task-row') as HTMLElement;
        row.getBoundingClientRect = () => ({
            x: 40, y: 64, left: 40, top: 64, right: 280, bottom: 108,
            width: 240, height: 44, toJSON() { return {}; },
        });

        fireEvent.contextMenu(row, { clientX: 0, clientY: 0 });
        expect(setTaskContextMenu).toHaveBeenCalledWith(expect.objectContaining({ x: 40, y: 108 }));

        fireEvent.contextMenu(row, { clientX: 18, clientY: 22 });
        expect(setTaskContextMenu).toHaveBeenLastCalledWith(expect.objectContaining({ x: 18, y: 22 }));
    });

    it('still restores on double-click even when the task instance is open', async () => {
        const resumeTask = vi.fn().mockResolvedValue(undefined);
        const activateTask = vi.fn();
        renderTaskManagement({
            resumeTask,
            activateTask,
            openProjectTabPaths: [baseProject.project_path],
        });

        // A real double-click dispatches click, click, dblclick: the two clicks
        // focus the open instance first (harmless, the tab layer dedups), then
        // the restore path runs for cloud lock recovery / re-arm.
        fireEvent.click(screen.getByText('Build dashboard'));
        fireEvent.click(screen.getByText('Build dashboard'));
        fireEvent.doubleClick(screen.getByText('Build dashboard'));

        expect(activateTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path }));
        await waitFor(() => expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path })));
    });

    it('activates an open expert task instance on single click', () => {
        const expertTask = {
            ...baseProject,
            tags: ['task_management', 'source:expert:expert-paper'],
        };
        const resumeTask = vi.fn();
        const activateTask = vi.fn();
        renderTaskManagement({
            tasks: [expertTask],
            resumeTask,
            activateTask,
            openExpertTabIDs: ['expert-paper'],
        });

        fireEvent.click(screen.getByText('Build dashboard'));

        expect(activateTask).toHaveBeenCalledWith(expertTask.project_path, expect.objectContaining({ tags: expertTask.tags }));
        expect(resumeTask).not.toHaveBeenCalled();
    });

    it('highlights rows whose task instance is open', () => {
        const secondProject = { ...baseProject, id: 'task-2', name: 'Review notes', project_path: 'D:/work/tasks/review-notes' };
        renderTaskManagement({
            tasks: [baseProject, secondProject],
            openProjectTabPaths: [baseProject.project_path],
        });

        const openRow = screen.getByText('Build dashboard').closest('[data-task-path]');
        const closedRow = screen.getByText('Review notes').closest('[data-task-path]');
        expect(openRow?.getAttribute('data-open')).toBe('true');
        expect(openRow?.querySelector('.sidebar-task-row')?.className).toContain('is-open');
        expect(closedRow?.getAttribute('data-open')).toBe('false');
        expect(closedRow?.querySelector('.sidebar-task-row')?.className).not.toContain('is-open');
    });


    it('shows unfinished workflow affordance without changing default task open', async () => {
        const resumeTask = vi.fn();
        renderTaskManagement({
            resumeTask,
            tasks: [{ ...baseProject, active_workflow: { type: 'coding', phase: 'tasks', project_path: 'D:/work/tasks/source-workflow' } }],
        });

        expect(screen.getByTestId('task-workflow-status').textContent).toBe('In progress · Tasks');

        fireEvent.doubleClick(screen.getByText('Build dashboard'));
        expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({ project_path: baseProject.project_path }));
    });

    it('creates a task from the header add button', () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        expect(screen.queryByLabelText('Task command')).toBeNull();
        expect(screen.getByTestId('task-create-guidance')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New task');
    });

    it('exposes local and remote coding modes in the create dialog footer', () => {
        renderTaskManagement();

        openCreateDialog();

        const codingToggle = screen.getByRole('button', { name: 'Coding' });
        const remoteToggle = screen.getByRole('button', { name: 'Remote' });
        expect(codingToggle).toBeTruthy();
        expect(remoteToggle).toBeTruthy();
        expect(codingToggle.getAttribute('aria-pressed')).toBe('false');
        expect(remoteToggle.getAttribute('aria-pressed')).toBe('false');
        expect(codingToggle.closest('[role=group]')).toBeTruthy();
    });

    it('creates a coding development task when the coding option is selected', () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Coding' }));
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New local coding task', undefined, 'coding_dev');
    });

    it('opens create dialog prefilled from welcome coding-task event (local)', async () => {
        const createTask = vi.fn();
        renderTaskManagement({
            createTask,
            tasks: [{
                ...baseProject,
                tags: ['coding_dev'],
                working_dir: 'D:/work/coding-project',
            }],
        });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                // Post-param-dialog commands are fully filled (no [placeholder] fill-in).
                detail: { mode: 'coding_dev', name: '按需求实现功能\n需求描述：审核流程' },
            }));
        });

        await screen.findByTestId('task-create-guidance');
        expect(screen.getByRole('heading', { name: 'Create local coding task' })).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Coding' }).getAttribute('aria-pressed')).toBe('true');
        expect(screen.getByRole('button', { name: 'Remote' }).getAttribute('aria-pressed')).toBe('false');
        // Prefers last coding task workdir
        expect(document.getElementById('task-working-directory')?.getAttribute('title')).toBe('D:/work/coding-project');

        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith(
                '按需求实现功能\n需求描述：审核流程',
                'D:/work/coding-project',
                'coding_dev',
            );
        });
    });

    it('auto-creates a local coding task from welcome event without opening dialog', async () => {
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: {
                    mode: 'coding_dev',
                    name: 'Implement feature\nRequirement: login',
                    workingDir: 'D:/work/app',
                    autoCreate: true,
                },
            }));
        });

        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith(
                'Implement feature\nRequirement: login',
                'D:/work/app',
                'coding_dev',
            );
        });
        expect(screen.queryByRole('heading', { name: /Create local coding task/i })).toBeNull();
    });

    it('auto-creates a remote coding task from welcome event', async () => {
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: {
                    mode: 'remote_coding_dev',
                    name: 'Fix production 5xx',
                    autoCreate: true,
                    remote: {
                        host: '10.0.0.8',
                        port: 22,
                        user: 'ubuntu',
                        password: 'secret',
                        workDir: '/app',
                    },
                },
            }));
        });

        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith(
                'Fix production 5xx',
                undefined,
                'remote_coding_dev',
                {
                    host: '10.0.0.8',
                    port: 22,
                    user: 'ubuntu',
                    password: 'secret',
                    workDir: '/app',
                },
            );
        });
    });

    it('falls back to a prefilled create dialog when welcome auto-create fails', async () => {
        const createTask = vi.fn().mockRejectedValue(new Error('无法连接到远程服务器 root@10.0.0.8:22，请检查网络和凭据'));
        renderTaskManagement({ createTask });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: {
                    mode: 'remote_coding_dev',
                    name: 'Develop a new project remotely',
                    autoCreate: true,
                    remote: {
                        host: '10.0.0.8',
                        port: 22,
                        user: 'root',
                        password: 'bad-password',
                        workDir: '/home',
                    },
                },
            }));
        });

        await waitFor(() => expect(createTask).toHaveBeenCalled());
        // The fallback dialog must open with the error visible. Previously the
        // in-flight create guard swallowed openCreateDialog, leaving the user
        // with zero feedback after the welcome param dialog closed.
        expect(await screen.findByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();
        await waitFor(() => {
            expect(screen.getByTestId('create-task-error').textContent).toContain('无法连接到远程服务器');
        });
        expect((screen.getByLabelText('Host / domain') as HTMLInputElement).value).toBe('10.0.0.8');
        expect((screen.getByLabelText('Username') as HTMLInputElement).value).toBe('root');
        expect((screen.getByLabelText('Password') as HTMLInputElement).value).toBe('bad-password');
        expect((screen.getByLabelText('Remote work directory') as HTMLInputElement).value).toBe('/home');
    });

    it('shows in-flight progress while welcome auto-create is running', async () => {
        let resolveCreate: () => void = () => {};
        const createTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ createTask });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: {
                    mode: 'remote_coding_dev',
                    name: 'Develop a new project remotely',
                    autoCreate: true,
                    remote: { host: '10.0.0.8', port: 22, user: 'root', password: 'pw', workDir: '/home' },
                },
            }));
        });

        // While the create is in flight (SSH dial can take seconds), the user
        // must see progress instead of a silent welcome page.
        expect(await screen.findByTestId('task-autocreate-progress')).toBeTruthy();
        expect(screen.getByTestId('task-autocreate-progress').textContent).toMatch(/Connecting SSH|\u6b63\u5728\u8fde\u63a5 SSH|\u6b63\u5728\u9023\u7dda SSH/i);
        expect(screen.queryByRole('dialog', { name: 'Create remote coding task' })).toBeNull();

        await act(async () => {
            resolveCreate();
            await Promise.resolve();
        });
        await waitFor(() => expect(screen.queryByTestId('task-autocreate-progress')).toBeNull());
        // Success path: no fallback dialog.
        expect(screen.queryByRole('dialog', { name: 'Create remote coding task' })).toBeNull();
    });

    it('opens the prefilled dialog instead of dropping a welcome event during an in-flight create', async () => {
        let resolveCreate: () => void = () => {};
        const createTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ createTask });

        // First auto-create goes in flight.
        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'coding_dev', name: 'First task', autoCreate: true },
            }));
        });
        await screen.findByTestId('task-autocreate-progress');

        // Second welcome event arrives while the first is still running: it must
        // surface as a prefilled (busy) dialog, not vanish silently.
        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'coding_dev', name: 'Second task', autoCreate: true },
            }));
        });

        expect(await screen.findByRole('dialog', { name: 'Create local coding task' })).toBeTruthy();
        expect(screen.getByTestId('task-create-guidance')).toBeTruthy();
        // No second auto-create while the first is in flight.
        expect(createTask).toHaveBeenCalledTimes(1);
        // Controls reflect the in-flight create, then unlock when it settles.
        expect((screen.getByRole('button', { name: 'Create & open' }) as HTMLButtonElement).disabled).toBe(true);
        await act(async () => {
            resolveCreate();
            await Promise.resolve();
        });
        await waitFor(() => {
            expect((screen.getByRole('button', { name: 'Create & open' }) as HTMLButtonElement).disabled).toBe(false);
        });
    });

    it('does not let stale create completion close a newer forced dialog', async () => {
        let resolveCreate: () => void = () => {};
        const createTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ createTask });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'coding_dev', name: 'First task', autoCreate: true },
            }));
        });
        await screen.findByTestId('task-autocreate-progress');

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'remote_coding_dev', name: 'Second remote task', autoCreate: true },
            }));
        });
        expect(await screen.findByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();

        await act(async () => {
            resolveCreate();
            await Promise.resolve();
        });

        expect(screen.getByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();
        expect(screen.getByTestId('task-create-guidance')).toBeTruthy();
    });

    it('does not leak a stale create failure into a newer forced dialog', async () => {
        let rejectCreate: (error: Error) => void = () => {};
        const createTask = vi.fn(() => new Promise<void>((_resolve, reject) => {
            rejectCreate = reject;
        }));
        const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
        renderTaskManagement({ createTask });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'coding_dev', name: 'First task', autoCreate: true },
            }));
        });
        await screen.findByTestId('task-autocreate-progress');

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'remote_coding_dev', name: 'Second remote task', autoCreate: true },
            }));
        });
        expect(await screen.findByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();

        await act(async () => {
            rejectCreate(new Error('stale SSH failure'));
            await Promise.resolve();
        });

        expect(screen.getByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();
        expect(screen.getByTestId('task-create-guidance')).toBeTruthy();
        expect(screen.queryByTestId('create-task-error')).toBeNull();
        consoleError.mockRestore();
    });

    it('opens create dialog prefilled from welcome coding-task event (remote)', async () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                id: 'remote-1',
                name: 'Remote coding',
                project_path: 'D:/work/tasks/remote-1',
                tags: [
                    'remote_coding_dev',
                    'remote_host:10.0.0.8',
                    'remote_user:ubuntu',
                    'remote_port:2222',
                    'remote_workdir:/home/ubuntu/app',
                ],
            }],
        });

        // After param dialog, filled commands usually have no [placeholders] left.
        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'remote_coding_dev', name: '排查修复线上故障\n现象：5xx 增多' },
            }));
        });

        await screen.findByTestId('task-create-guidance');
        expect(screen.getByRole('heading', { name: 'Create remote coding task' })).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Remote' }).getAttribute('aria-pressed')).toBe('true');
        expect(screen.getByTestId('remote-coding-fields')).toBeTruthy();
        // Non-secret SSH meta reused from last remote coding task; password stays empty.
        expect((screen.getByLabelText('Host / domain') as HTMLInputElement).value).toBe('10.0.0.8');
        expect((screen.getByLabelText('Port') as HTMLInputElement).value).toBe('2222');
        expect((screen.getByLabelText('Username') as HTMLInputElement).value).toBe('ubuntu');
        expect((screen.getByLabelText('Remote work directory') as HTMLInputElement).value).toBe('/home/ubuntu/app');
        expect((screen.getByLabelText('Password') as HTMLInputElement).value).toBe('');

        // Host/user/workdir prefilled → first empty env field is password.
        await waitFor(() => {
            expect(document.activeElement).toBe(screen.getByLabelText('Password'));
        });
    });

    it('focuses remote host when SSH meta is empty', async () => {
        renderTaskManagement({ tasks: [baseProject] });

        act(() => {
            window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
                detail: { mode: 'remote_coding_dev', name: '热修代码' },
            }));
        });

        await screen.findByTestId('task-create-guidance');
        await waitFor(() => {
            expect(document.activeElement).toBe(screen.getByLabelText('Host / domain'));
        });
    });

    it('shows remote SSH fields and creates a remote coding task', () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(document.getElementById('task-management-remote-coding-mode')!);
        expect(screen.getByTestId('remote-coding-fields')).toBeTruthy();
        expect(screen.queryByLabelText('Choose working folder')).toBeNull();
        fireEvent.change(screen.getByLabelText('Host / domain'), { target: { value: '10.0.0.8' } });
        fireEvent.change(screen.getByLabelText('Port'), { target: { value: '22' } });
        fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'ubuntu' } });
        fireEvent.change(screen.getByLabelText('Password'), { target: { value: 's3cret' } });
        fireEvent.change(screen.getByLabelText('Remote work directory'), { target: { value: '/home/ubuntu/app' } });
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New remote coding task', undefined, 'remote_coding_dev', {
            host: '10.0.0.8',
            port: 22,
            user: 'ubuntu',
            password: 's3cret',
            workDir: '/home/ubuntu/app',
        });
    });

    it('moves manual remote creation to the task-list connection progress', async () => {
        let resolveCreate: () => void = () => {};
        const createTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Remote' }));
        fireEvent.change(screen.getByLabelText('Host / domain'), { target: { value: '10.0.0.8' } });
        fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'ubuntu' } });
        fireEvent.change(screen.getByLabelText('Password'), { target: { value: 's3cret' } });
        fireEvent.change(screen.getByLabelText('Remote work directory'), { target: { value: '/home/ubuntu/app' } });
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(await screen.findByTestId('task-autocreate-progress')).toBeTruthy();
        expect(screen.queryByRole('dialog', { name: 'Create remote coding task' })).toBeNull();

        await act(async () => {
            resolveCreate();
            await Promise.resolve();
        });
        await waitFor(() => expect(screen.queryByTestId('task-autocreate-progress')).toBeNull());
    });

    it('prefills remote SSH blanks when switching to remote mode in the create dialog', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                id: 'remote-1',
                tags: [
                    'remote_coding_dev',
                    'remote_host:10.1.1.1',
                    'remote_user:deploy',
                    'remote_port:2200',
                    'remote_workdir:/srv/app',
                ],
            }],
        });

        openCreateDialog();
        fireEvent.click(document.getElementById('task-management-remote-coding-mode')!);

        expect((screen.getByLabelText('Host / domain') as HTMLInputElement).value).toBe('10.1.1.1');
        expect((screen.getByLabelText('Port') as HTMLInputElement).value).toBe('2200');
        expect((screen.getByLabelText('Username') as HTMLInputElement).value).toBe('deploy');
        expect((screen.getByLabelText('Remote work directory') as HTMLInputElement).value).toBe('/srv/app');
        expect((screen.getByLabelText('Password') as HTMLInputElement).value).toBe('');
    });

    it('requires remote SSH fields before allowing submit', () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Remote' }));

        const ok = screen.getByRole('button', { name: 'Create & open' }) as HTMLButtonElement;
        expect(ok.disabled).toBe(true);
        fireEvent.click(ok);
        expect(createTask).not.toHaveBeenCalled();
    });

    it('rejects an invalid remote SSH port instead of silently using the default port', async () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Remote' }));
        fireEvent.change(screen.getByLabelText('Host / domain'), { target: { value: '10.0.0.8' } });
        fireEvent.change(screen.getByLabelText('Port'), { target: { value: '22abc' } });
        fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'ubuntu' } });
        fireEvent.change(screen.getByLabelText('Password'), { target: { value: 's3cret' } });
        fireEvent.change(screen.getByLabelText('Remote work directory'), { target: { value: '/home/ubuntu/app' } });
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).not.toHaveBeenCalled();
        expect((await screen.findByTestId('create-task-error')).textContent).toContain('Port must be a whole number from 1 to 65535.');
    });

    it('does not auto-create a welcome remote task with an invalid SSH port', async () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        window.dispatchEvent(new CustomEvent('ai-open-create-coding-task', {
            detail: {
                mode: 'remote_coding_dev',
                name: 'Deploy the service',
                autoCreate: true,
                remote: { host: '10.0.0.8', port: 70000, user: 'ubuntu', password: 's3cret', workDir: '/srv/app' },
            },
        }));

        expect(await screen.findByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();
        expect(createTask).not.toHaveBeenCalled();
        expect(screen.getByTestId('create-task-error').textContent).toContain('Port must be a whole number from 1 to 65535.');
    });

    it('surfaces createTask failures for remote coding', async () => {
        const createTask = vi.fn().mockRejectedValue(new Error('无法连接到远程服务器'));
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(document.getElementById('task-management-remote-coding-mode')!);
        fireEvent.change(screen.getByLabelText('Host / domain'), { target: { value: '10.0.0.1' } });
        fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'root' } });
        fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'bad' } });
        fireEvent.change(screen.getByLabelText('Remote work directory'), { target: { value: '/tmp' } });
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        await waitFor(() => expect(screen.getByTestId('create-task-error').textContent).toContain('无法连接到远程服务器'));
        // Dialog stays open on failure; title reflects remote coding mode.
        expect(screen.getByRole('dialog', { name: 'Create remote coding task' })).toBeTruthy();
        expect(screen.getByTestId('task-create-guidance')).toBeTruthy();
        expect((screen.getByLabelText('Host / domain') as HTMLInputElement).value).toBe('10.0.0.1');
        expect((screen.getByLabelText('Username') as HTMLInputElement).value).toBe('root');
        expect((screen.getByLabelText('Password') as HTMLInputElement).value).toBe('bad');
        expect((screen.getByLabelText('Remote work directory') as HTMLInputElement).value).toBe('/tmp');
        await waitFor(() => {
            expect(document.activeElement).toBe(screen.getByLabelText('Password'));
        });
    });

    it('passes coding mode together with the selected working folder', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/selected-folder');
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Choose working folder' }));
        await waitFor(() => expect(screen.getByText('D:/work/selected-folder')).toBeTruthy());
        fireEvent.click(screen.getByLabelText('Coding'));
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New local coding task', 'D:/work/selected-folder', 'coding_dev');
    });

    it('passes the selected working folder when creating a task', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/selected-folder');
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Choose working folder' }));

        expect(SelectWorkingDir).toHaveBeenCalledTimes(1);
        await waitFor(() => expect(screen.getByText('D:/work/selected-folder')).toBeTruthy());
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New task', 'D:/work/selected-folder');
    });

    it('does not prefill a cloud workspace cache dir when creating a chat task', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                project_path: 'D:/tasks/cloud-a',
                tags: ['cloud_workspace:cws_a'],
                working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a',
            }],
        });

        openCreateDialog();

        expect(document.getElementById('task-working-directory')?.getAttribute('title')).toBe('Choose working folder');
    });

    it('prefills the last local coding workdir instead of a newer cloud workspace cache dir', () => {
        renderTaskManagement({
            tasks: [
                {
                    ...baseProject,
                    project_path: 'D:/tasks/cloud-a',
                    tags: ['cloud_workspace:cws_a'],
                    working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a',
                },
                {
                    ...baseProject,
                    id: 'task-2',
                    project_path: 'D:/tasks/local-coding',
                    tags: ['coding_dev'],
                    working_dir: 'D:/work/coding-project',
                },
            ],
        });

        openCreateDialog();

        expect(document.getElementById('task-working-directory')?.getAttribute('title')).toBe('D:/work/coding-project');
    });

    it('rejects a manually picked cloud workspace cache folder', async () => {
        selectWorkingDirMock.mockResolvedValue('C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a');
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Choose working folder' }));

        await screen.findByText(/cloud workspace cache/);
        expect(document.getElementById('task-working-directory')?.getAttribute('title')).toBe('Choose working folder');

        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));
        expect(createTask).toHaveBeenCalledWith('New task');
    });

    it('shows the pure-coding badge without a trailing type icon for coding_dev tags', () => {
        renderTaskManagement({
            tasks: [
                { ...baseProject, id: 'coding-1', name: 'Coding feature', project_path: 'D:/work/tasks/coding-feature', tags: ['coding_dev'] },
            ],
        });

        expect(screen.queryByLabelText('Local pure coding environment')).toBeNull();
        expect(screen.getByTestId('task-coding-badge').textContent || '').toMatch(/Pure coding|纯编程|純程式/i);
    });

    it('shows Edit remote SSH in context menu for remote coding tasks', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            setTaskContextMenu,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                isRemoteCoding: true,
                tags: ['remote_coding_dev', 'remote_host:10.0.0.8', 'remote_user:ubuntu', 'remote_port:22', 'remote_workdir:/app'],
            },
        });
        expect(screen.getByTestId('task-context-edit-remote-ssh')).toBeTruthy();
        expect(screen.getByText(/Edit remote SSH|编辑远程 SSH|編輯遠端 SSH/i)).toBeTruthy();
    });

    it('opens the local task directory in the file manager from the context menu', async () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            lang: 'zh',
            setTaskContextMenu,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                workingDir: 'F:/workprj/test-rune',
            },
        });
        expect(screen.getByTestId('task-context-open-directory')).toBeTruthy();
        expect(screen.getByText('打开目录')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-context-open-directory'));

        await waitFor(() => expect(OpenProjectDirectory).toHaveBeenCalledWith('F:/workprj/test-rune'));
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
    });

    it('falls back to the execution sandbox when the task has no working dir', async () => {
        renderTaskManagement({
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                executionDir: 'D:/work/tasks/build-dashboard/workspace',
            },
        });
        expect(screen.getByTestId('task-context-open-directory')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-context-open-directory'));

        await waitFor(() => expect(OpenProjectDirectory).toHaveBeenCalledWith('D:/work/tasks/build-dashboard/workspace'));
    });

    it('hides Open Directory when the task has no local directory', () => {
        renderTaskManagement({
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        expect(screen.queryByTestId('task-context-open-directory')).toBeNull();
    });

    it('hides Open Directory for remote coding tasks and cloud workspace tasks', () => {
        const setTaskContextMenu = vi.fn();
        const { rerender } = renderTaskManagement({
            setTaskContextMenu,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                isRemoteCoding: true,
                tags: ['remote_coding_dev', 'remote_host:10.0.0.8', 'remote_user:ubuntu', 'remote_port:22', 'remote_workdir:/app'],
            },
        });
        expect(screen.queryByTestId('task-context-open-directory')).toBeNull();

        rerender(<SidebarTaskManagement
            lang="en"
            tasks={[baseProject]}
            renamingTaskPath={null}
            setRenamingTaskPath={vi.fn()}
            renameValue=""
            setRenameValue={vi.fn()}
            resumeTask={vi.fn()}
            createTask={vi.fn()}
            refreshTasks={vi.fn()}
            taskContextMenu={{
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a',
            }}
            setTaskContextMenu={setTaskContextMenu}
            renameTask={vi.fn()}
            pinTask={vi.fn()}
            hideTask={vi.fn()}
        />);
        expect(screen.queryByTestId('task-context-open-directory')).toBeNull();
    });

    it('forks a task from the context menu and opens the copy', async () => {
        const refreshTasks = vi.fn();
        const resumeTask = vi.fn().mockResolvedValue(true);
        duplicateTaskMock.mockClear();
        renderTaskManagement({
            lang: 'zh',
            refreshTasks,
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                tags: ['coding_dev'],
            },
        });

        fireEvent.click(screen.getByTestId('task-context-copy'));

        await waitFor(() => expect(duplicateTaskMock).toHaveBeenCalledWith(baseProject.project_path));
        expect(screen.getByTestId('task-context-copy').textContent || '').toMatch(/复制/);
        await waitFor(() => expect(refreshTasks).toHaveBeenCalled());
        expect(resumeTask).toHaveBeenCalledWith('D:/work/tasks/build-dashboard-copy', expect.objectContaining({
            project_path: 'D:/work/tasks/build-dashboard-copy',
            name: '（副本）Build dashboard',
        }));
    });

    it('opens the new-task page prefilled from the context menu', () => {
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '本地编程任务',
                    pinned: false,
                    tags: ['coding_dev'],
                    workingDir: 'D:/work/coding-project',
                },
            });
            expect(screen.getByTestId('task-context-new-task').textContent || '').toMatch(/新任务/);
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({
            taskType: 'coding',
            workspace: { kind: 'local', localPath: 'D:/work/coding-project' },
        });
    });

    it('reuses the managed execution directory when the source task has no working_dir tag', () => {
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '中国人奇强',
                    pinned: false,
                    tags: ['task_management', 'task_user_created'],
                    executionDir: 'D:/data/tasks/renqiqiang-1793152750000000000/workspace',
                },
            });
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({
            taskType: 'chat',
            workspace: { kind: 'local', localPath: 'D:/data/tasks/renqiqiang-1793152750000000000/workspace' },
        });
    });

    it('prefers the explicit working_dir tag over the managed execution directory', () => {
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '本地编程任务',
                    pinned: false,
                    tags: ['coding_dev'],
                    workingDir: 'D:/work/coding-project',
                    executionDir: 'D:/work/tasks/coding-project/workspace',
                },
            });
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({
            taskType: 'coding',
            workspace: { kind: 'local', localPath: 'D:/work/coding-project' },
        });
    });

    it('prefills the new-task page with the expert and remote target from a task row', () => {
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '远程运维',
                    pinned: false,
                    tags: ['remote_coding_dev', 'remote_host:10.0.0.8', 'remote_user:ubuntu', 'remote_port:2222', 'remote_workdir:/app'],
                },
            });
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({
            taskType: 'coding',
            workspace: {
                kind: 'remote',
                remote: { host: '10.0.0.8', port: 2222, user: 'ubuntu', password: '', workDir: '/app' },
            },
        });
    });

    it('prefills the new-task page with the source expert', () => {
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '论文评审',
                    pinned: false,
                    tags: ['task_management', 'source:expert:paper-review'],
                },
            });
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({ expertId: 'paper-review', expertName: 'paper-review' });
    });

    it('prefills the new-task page with the cloud workspace from a task row', () => {
        rememberCloudWorkspaceDisplayName('cws_new_task', '经营分析');
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '经营分析',
                    pinned: false,
                    tags: ['cloud_workspace:cws_new_task'],
                    workingDir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_new_task',
                },
            });
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({
            taskType: 'chat',
            workspace: { kind: 'cloud', cloudWorkspaceId: 'cws_new_task', cloudName: '经营分析' },
        });
    });

    it('prefills the workflow template from the source task', () => {
        const seen: Array<Record<string, unknown>> = [];
        const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
        window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        try {
            renderTaskManagement({
                lang: 'zh',
                taskContextMenu: {
                    x: 10,
                    y: 20,
                    projectPath: baseProject.project_path,
                    name: '编码工作流',
                    pinned: false,
                    tags: ['task_management'],
                    workflowTemplateId: 'coding_workflow',
                },
            });
            fireEvent.click(screen.getByTestId('task-context-new-task'));
        } finally {
            window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
        }
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({ workflowTemplateId: 'coding_workflow', taskType: 'chat' });
    });

    it('hides Edit remote SSH for ordinary tasks', () => {
        renderTaskManagement({
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
                isRemoteCoding: false,
            },
        });
        expect(screen.queryByTestId('task-context-edit-remote-ssh')).toBeNull();
    });

    it('shows Browse in the context menu for cloud workspace tasks', async () => {
        renderTaskManagement({
            lang: 'zh',
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
            },
        });
        expect(screen.getByTestId('task-context-browse-cloud')).toBeTruthy();
        expect(screen.getByText('浏览')).toBeTruthy();
        expect(screen.queryByTestId('task-context-browse-cloud')?.getAttribute('data-disabled')).toBeNull();
        expect(screen.getByTestId('task-context-share-cloud')).toBeTruthy();
        expect(screen.getByText('分享…')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-context-share-cloud'));
        expect(await screen.findByTestId('task-cloud-share-dialog')).toBeTruthy();
        expect(screen.getByText('分享「云端工作区任务1」')).toBeTruthy();
    });

    it('hides Share in the context menu for received cloud shares', () => {
        renderTaskManagement({
            lang: 'zh',
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a', 'cloud_workspace_share:read'],
            },
        });
        expect(screen.getByTestId('task-context-browse-cloud')).toBeTruthy();
        expect(screen.queryByTestId('task-context-share-cloud')).toBeNull();
    });

    it('hides Browse for ordinary tasks', () => {
        renderTaskManagement({
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        expect(screen.queryByTestId('task-context-browse-cloud')).toBeNull();
    });

    it('resolves the on-disk cache then opens the local cache folder', async () => {
        const resumeTask = vi.fn();
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a';
        cloudWorkspaceCacheDirMock.mockResolvedValueOnce({ local_path: cachePath });
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: 'C:/stale-cache',
            },
        });
        const revealed: Array<{ projectPath: string; workingDir: string }> = [];
        const onReveal = (event: Event) => {
            const detail = (event as CustomEvent<{ projectPath?: string; workingDir?: string }>).detail;
            revealed.push({
                projectPath: String(detail?.projectPath || ''),
                workingDir: String(detail?.workingDir || ''),
            });
        };
        window.addEventListener('ai-reveal-cloud-workspace-files', onReveal);
        try {
            fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
            await waitFor(() => {
                expect(cloudWorkspaceCacheDirMock).toHaveBeenCalledWith('cws_a');
            });
            await waitFor(() => {
                expect(OpenProjectDirectory).toHaveBeenCalledWith(cachePath);
            });
            await waitFor(() => {
                expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({
                    project_path: baseProject.project_path,
                    tags: ['cloud_workspace:cws_a'],
                    working_dir: cachePath,
                }));
            });
            expect(prepareCloudWorkspaceMock).not.toHaveBeenCalled();
            expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
            expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
            expect(revealed).toEqual([{ projectPath: baseProject.project_path, workingDir: cachePath }]);
            expect(screen.queryByTestId('task-browse-cloud-progress')).toBeNull();
        } finally {
            window.removeEventListener('ai-reveal-cloud-workspace-files', onReveal);
        }
    });

    it('opens the known local cache folder without waiting for Hub pull', async () => {
        const resumeTask = vi.fn();
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a';
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: cachePath,
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        await waitFor(() => {
            expect(OpenProjectDirectory).toHaveBeenCalledWith(cachePath);
        });
        await waitFor(() => {
            expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({
                working_dir: cachePath,
            }));
        });
        expect(screen.queryByTestId('task-browse-cloud-progress')).toBeNull();
        expect(prepareCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(cloudWorkspaceCacheDirMock).not.toHaveBeenCalled();
        expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
    });

    it('falls back to the on-disk cache when the task working dir cannot be opened', async () => {
        const resumeTask = vi.fn();
        const stalePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_stale';
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a';
        openProjectDirectoryMock.mockRejectedValueOnce(new Error('not a directory'));
        cloudWorkspaceCacheDirMock.mockResolvedValueOnce({ local_path: cachePath });
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: stalePath,
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        await waitFor(() => {
            expect(OpenProjectDirectory).toHaveBeenCalledWith(stalePath);
        });
        await waitFor(() => {
            expect(OpenProjectDirectory).toHaveBeenCalledWith(cachePath);
        });
        await waitFor(() => {
            expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({
                working_dir: cachePath,
            }));
        });
        expect(prepareCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
    });

    it('keeps the in-app file browser available when the local cache path cannot be opened natively', async () => {
        const resumeTask = vi.fn();
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a';
        openProjectDirectoryMock.mockRejectedValue(new Error('not a directory'));
        cloudWorkspaceCacheDirMock.mockResolvedValueOnce({ local_path: cachePath });
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: cachePath,
            },
        });
        const revealed: string[] = [];
        const onReveal = (event: Event) => {
            revealed.push(String((event as CustomEvent<{ projectPath?: string }>).detail?.projectPath || ''));
        };
        window.addEventListener('ai-reveal-cloud-workspace-files', onReveal);
        try {
            fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
            await waitFor(() => {
                expect(revealed).toEqual([baseProject.project_path]);
                expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({
                    working_dir: cachePath,
                }));
            });
            expect(screen.queryByText('无法打开本地缓存文件夹')).toBeNull();
            expect(OpenProjectDirectory).toHaveBeenCalledTimes(1);
            expect(prepareCloudWorkspaceMock).not.toHaveBeenCalled();
            expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
        } finally {
            window.removeEventListener('ai-reveal-cloud-workspace-files', onReveal);
        }
    });

    it('shows progress while Browse is resolving a missing local cache path', async () => {
        let finish: (value: { local_path: string }) => void = () => {};
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a';
        prepareCloudWorkspaceMock.mockImplementationOnce(() => new Promise(resolve => {
            finish = resolve;
        }));
        renderTaskManagement({
            lang: 'zh',
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        expect(await screen.findByTestId('task-browse-cloud-progress')).toBeTruthy();
        expect(screen.getByText('正在打开本地缓存文件夹…')).toBeTruthy();
        await act(async () => {
            finish({ local_path: cachePath });
        });
        await waitFor(() => {
            expect(OpenProjectDirectory).toHaveBeenCalledWith(cachePath);
            expect(screen.queryByTestId('task-browse-cloud-progress')).toBeNull();
        });
    });

    it('shows a notice when Browse cannot prepare the cloud workspace', async () => {
        const resumeTask = vi.fn();
        prepareCloudWorkspaceMock.mockRejectedValueOnce(new Error('workspace id is required'));
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: 'C:/stale-cache',
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        expect(await screen.findByText('workspace id is required')).toBeTruthy();
        await waitFor(() => {
            expect(resumeTask).toHaveBeenCalledWith(baseProject.project_path, expect.objectContaining({
                project_path: baseProject.project_path,
                tags: ['cloud_workspace:cws_a'],
            }));
        });
        expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
        expect(OpenProjectDirectory).not.toHaveBeenCalled();
    });

    it('scrubs local cache paths from Browse errors', async () => {
        prepareCloudWorkspaceMock.mockRejectedValueOnce(new Error('open C:/Users/me/.maclaw/data/cloud-workspaces/t/cws_a/a.md: EOF'));
        renderTaskManagement({
            lang: 'zh',
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        expect(await screen.findByText('无法打开本地缓存文件夹')).toBeTruthy();
        expect(screen.queryByText(/cloud-workspaces/i)).toBeNull();
        expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
    });

    it('browses a copied read-only cloud task without taking a writer lease', async () => {
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces-readonly/tenant_default/cws_a';
        renderTaskManagement({
            lang: 'zh',
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: 'D:/tasks/cloud-copy',
                name: '（副本）云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a', 'cloud_workspace_share:read', 'task_copy'],
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        await waitFor(() => expect(OpenProjectDirectory).toHaveBeenCalledWith(cachePath));
        expect(resumeCloudWorkspaceTaskMock).toHaveBeenCalledWith('cws_a', 'D:/tasks/cloud-copy');
        expect(prepareCloudWorkspaceMock).not.toHaveBeenCalled();
    });

    it('lets double-click cancel an in-flight Browse resume', async () => {
        let finish: (value: { local_path: string }) => void = () => {};
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a';
        const resumeTask = vi.fn();
        prepareCloudWorkspaceMock.mockImplementationOnce(() => new Promise(resolve => {
            finish = resolve;
        }));
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            tasks: [{
                ...baseProject,
                name: '云端工作区任务1',
                tags: ['cloud_workspace:cws_a'],
                working_dir: cachePath,
            }],
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '云端工作区任务1',
                pinned: false,
                tags: ['cloud_workspace:cws_a'],
                workingDir: 'C:/stale-cache',
            },
        });
        fireEvent.click(screen.getByTestId('task-context-browse-cloud'));
        expect(await screen.findByTestId('task-browse-cloud-progress')).toBeTruthy();
        fireEvent.doubleClick(screen.getByText('云端工作区任务1'));
        expect(resumeTask).toHaveBeenCalledTimes(1);
        await act(async () => {
            finish({ local_path: cachePath });
        });
        await waitFor(() => {
            expect(screen.queryByTestId('task-browse-cloud-progress')).toBeNull();
        });
        expect(resumeTask).toHaveBeenCalledTimes(1);
    });

    it('keeps the task context menu on screen', () => {
        renderTaskManagement({
            taskContextMenu: {
                x: 20000,
                y: 20000,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        const menu = screen.getByTestId('task-context-menu');
        expect(Number.parseFloat(menu.style.left)).toBeLessThan(window.innerWidth);
        expect(Number.parseFloat(menu.style.top)).toBeLessThan(window.innerHeight);
        expect(Number.parseFloat(menu.style.left)).toBeGreaterThanOrEqual(8);
        expect(Number.parseFloat(menu.style.top)).toBeGreaterThanOrEqual(8);
    });

    it('portals the task context menu out of the sidebar above the workbench cover', () => {
        const appHost = document.createElement('div');
        appHost.id = 'App';
        document.body.appendChild(appHost);
        const setTaskContextMenu = vi.fn();
        try {
            const { container } = renderTaskManagement({
                setTaskContextMenu,
                taskContextMenu: {
                    x: 260,
                    y: 120,
                    projectPath: baseProject.project_path,
                    name: baseProject.name,
                    pinned: false,
                },
            });
            const menu = screen.getByTestId('task-context-menu');
            const scrim = document.querySelector('.stsm-menu-scrim');
            // .sidebar has z-index:100 and forms its own stacking context; the
            // menu must portal into #App with z-index > 12001 so the workbench
            // cover (9999, 12001 maximized) never clips its right edge.
            expect(menu.parentElement).toBe(appHost);
            expect(scrim?.parentElement).toBe(appHost);
            expect(container.contains(menu)).toBe(false);
            expect(Number(menu.style.zIndex)).toBeGreaterThan(12001);
            expect(menu.style.overflowY).toBe('auto');

            // Scrolling inside a tall menu on a short window must not dismiss it,
            // while scrolling outside (e.g. the task list) still closes it.
            fireEvent.scroll(menu);
            expect(setTaskContextMenu).not.toHaveBeenCalled();
            fireEvent.scroll(window);
            expect(setTaskContextMenu).toHaveBeenCalledWith(null);
        } finally {
            appHost.remove();
        }
    });

    it('attaches theme attributes when portaling to document.body without #App', () => {
        expect(document.getElementById('App')).toBeNull();
        renderTaskManagement({
            themeMode: 'dark',
            taskContextMenu: {
                x: 20,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        const menu = screen.getByTestId('task-context-menu');
        expect(menu.parentElement).toBe(document.body);
        expect(menu.getAttribute('data-ai-theme')).toBe('dark');
    });

    it('opens rename on the clicked row when that task is also listed under recent', async () => {
        localStorage.removeItem('maclaw.sidebar-recent-folder-collapsed.v1');
        const renameTask = vi.fn().mockResolvedValue('Detector task');
        const task = {
            ...baseProject,
            id: 'dup-rename',
            name: 'Detector task',
            project_path: 'D:/work/tasks/qmobjdetv26',
            working_dir: 'D:/work/qmobjdetv26',
            tags: ['coding_dev', 'task_management'],
            created_at: '2026-11-18T02:00:00Z',
            last_activity: '2026-11-18T02:36:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[task]} renameTask={renameTask} />
            </DialogProvider>,
        );
        const coding = await screen.findByTestId('task-folder-coding');
        const recent = screen.getByTestId('task-folder-recent');
        expect(within(recent).getAllByTestId('sidebar-task-row')).toHaveLength(1);
        expect(within(coding).getAllByTestId('sidebar-task-row')).toHaveLength(1);

        fireEvent.contextMenu(within(coding).getByText('Detector task'));
        const renameItem = screen.getByTestId('task-context-rename');
        fireEvent.mouseDown(renameItem);
        fireEvent.click(renameItem);

        const input = await screen.findByTestId('task-rename-input');
        expect(within(coding).getByTestId('task-rename-input')).toBe(input);
        expect(within(recent).queryByTestId('task-rename-input')).toBeNull();
        expect((input as HTMLInputElement).value).toBe('Detector task');

        await act(async () => {
            await new Promise(resolve => setTimeout(resolve, 0));
        });
        expect(screen.getByTestId('task-rename-input')).toBeTruthy();
        expect(screen.queryByTestId('task-context-menu')).toBeNull();

        fireEvent.change(screen.getByTestId('task-rename-input'), { target: { value: '检测指令' } });
        fireEvent.blur(screen.getByTestId('task-rename-input'));
        await waitFor(() => expect(renameTask).toHaveBeenCalledWith(task.project_path, '检测指令'));
    });

    it('renames from the stored name and lets the field take Space and Escape', async () => {
        const renameTask = vi.fn().mockResolvedValue('ok');
        const stored = '检测程序输出说明'.repeat(5);
        expect(listedTaskTitle({ name: stored })).not.toBe(stored);
        const task = {
            ...baseProject,
            id: 'raw-rename',
            name: stored,
            project_path: 'D:/work/tasks/raw-rename',
            working_dir: 'D:/work/raw-rename',
            tags: ['task_management'],
            created_at: '2026-11-18T02:00:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[task]} renameTask={renameTask} />
            </DialogProvider>,
        );
        fireEvent.contextMenu(await screen.findByText(listedTaskTitle({ name: stored })));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        const input = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        expect(input.value).toBe(stored);

        expect(fireEvent.keyDown(input, { key: ' ' })).toBe(true);
        fireEvent.keyDown(input, { key: 'Escape' });
        expect(screen.queryByTestId('task-rename-input')).toBeNull();
        expect(renameTask).not.toHaveBeenCalled();
    });

    it('saves a stored command edited down to its shortened title', async () => {
        const renameTask = vi.fn().mockResolvedValue('ok');
        const stored = '检测程序输出说明'.repeat(5);
        const shortened = listedTaskTitle({ name: stored });
        expect(shortened).not.toBe(stored);
        const task = {
            ...baseProject,
            id: 'short-rename',
            name: stored,
            project_path: 'D:/work/tasks/short-rename',
            working_dir: 'D:/work/short-rename',
            tags: ['task_management'],
            created_at: '2026-11-18T02:00:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[task]} renameTask={renameTask} />
            </DialogProvider>,
        );
        fireEvent.contextMenu(await screen.findByText(shortened));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        const input = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        expect(input.value).toBe(stored);
        fireEvent.change(input, { target: { value: shortened } });
        fireEvent.blur(input);
        await waitFor(() => expect(renameTask).toHaveBeenCalledWith(task.project_path, shortened));
    });

    it('saves the field text when composition is ahead of rename state', async () => {
        const renameTask = vi.fn().mockResolvedValue('合成名');
        const task = {
            ...baseProject,
            id: 'ime-rename',
            name: 'Alpha task',
            project_path: 'D:/work/tasks/ime-rename',
            tags: ['task_management'],
            created_at: '2026-11-18T02:00:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[task]} renameTask={renameTask} />
            </DialogProvider>,
        );
        fireEvent.contextMenu(await screen.findByText('Alpha task'));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        const input = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        expect(input.value).toBe('Alpha task');
        const saveBlur = reactPropHandler(input, 'onBlur');
        expect(saveBlur).toBeTypeOf('function');
        await act(async () => {
            saveBlur?.({ relatedTarget: null, currentTarget: { value: '合成名' } });
            await Promise.resolve();
        });
        expect(renameTask).toHaveBeenCalledWith(task.project_path, '合成名');
    });

    it('keeps the next rename open when the previous field blurs as it unmounts', async () => {
        const renameTask = vi.fn().mockResolvedValue('ok');
        const alpha = {
            ...baseProject,
            id: 'rename-a',
            name: 'Alpha task',
            project_path: 'D:/work/tasks/rename-a',
            tags: ['task_management'],
            created_at: '2026-11-18T02:00:00Z',
        };
        const beta = {
            ...baseProject,
            id: 'rename-b',
            name: 'Beta task',
            project_path: 'D:/work/tasks/rename-b',
            tags: ['task_management'],
            created_at: '2026-11-18T02:01:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[alpha, beta]} renameTask={renameTask} />
            </DialogProvider>,
        );
        const folder = await screen.findByTestId('task-folder-session');
        fireEvent.contextMenu(within(folder).getByText('Alpha task'));
        fireEvent.mouseDown(screen.getByTestId('task-context-rename'));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        const first = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        expect(first.value).toBe('Alpha task');
        fireEvent.change(first, { target: { value: 'Alpha edited' } });
        const staleBlur = reactPropHandler(first, 'onBlur');
        expect(staleBlur).toBeTypeOf('function');

        fireEvent.contextMenu(within(folder).getByText('Beta task'));
        const renameItem = screen.getByTestId('task-context-rename');
        fireEvent.mouseDown(renameItem);
        fireEvent.click(renameItem);

        const input = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        expect(input.value).toBe('Beta task');
        await act(async () => {
            staleBlur?.({ relatedTarget: null });
            await Promise.resolve();
        });
        expect(renameTask).not.toHaveBeenCalled();
        expect((screen.getByTestId('task-rename-input') as HTMLInputElement).value).toBe('Beta task');
    });

    it('does not close a newer rename when an earlier save finishes', async () => {
        let finishSave: (value: string) => void = () => {};
        const renameTask = vi.fn().mockImplementation(() => new Promise<string>(resolve => {
            finishSave = resolve;
        }));
        const alpha = {
            ...baseProject,
            id: 'rename-save-a',
            name: 'Alpha task',
            project_path: 'D:/work/tasks/rename-save-a',
            tags: ['task_management'],
            created_at: '2026-11-18T02:00:00Z',
        };
        const beta = {
            ...baseProject,
            id: 'rename-save-b',
            name: 'Beta task',
            project_path: 'D:/work/tasks/rename-save-b',
            tags: ['task_management'],
            created_at: '2026-11-18T02:01:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[alpha, beta]} renameTask={renameTask} />
            </DialogProvider>,
        );
        const folder = await screen.findByTestId('task-folder-session');
        fireEvent.contextMenu(within(folder).getByText('Alpha task'));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        const first = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        fireEvent.change(first, { target: { value: 'Alpha edited' } });
        fireEvent.blur(first);
        expect(renameTask).toHaveBeenCalledWith(alpha.project_path, 'Alpha edited');

        fireEvent.contextMenu(within(folder).getByText('Beta task'));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        expect((await screen.findByTestId('task-rename-input') as HTMLInputElement).value).toBe('Beta task');

        await act(async () => {
            finishSave('Alpha edited');
            await Promise.resolve();
            await Promise.resolve();
        });
        expect((screen.getByTestId('task-rename-input') as HTMLInputElement).value).toBe('Beta task');
        expect(renameTask).toHaveBeenCalledTimes(1);
    });

    it('opens the task clicked as a rename field loses focus', async () => {
        const renameTask = vi.fn().mockResolvedValue('ok');
        const resumeTask = vi.fn().mockResolvedValue(true);
        const alpha = {
            ...baseProject,
            id: 'rename-open-a',
            name: 'Alpha task',
            project_path: 'D:/work/tasks/rename-open-a',
            tags: ['task_management'],
            created_at: '2026-11-18T02:00:00Z',
        };
        const beta = {
            ...baseProject,
            id: 'rename-open-b',
            name: 'Beta task',
            project_path: 'D:/work/tasks/rename-open-b',
            tags: ['task_management'],
            created_at: '2026-11-18T02:01:00Z',
        };
        render(
            <DialogProvider>
                <TaskRenameHarness tasks={[alpha, beta]} renameTask={renameTask} resumeTask={resumeTask} />
            </DialogProvider>,
        );
        const folder = await screen.findByTestId('task-folder-session');
        fireEvent.contextMenu(within(folder).getByText('Alpha task'));
        fireEvent.click(screen.getByTestId('task-context-rename'));
        const input = await screen.findByTestId('task-rename-input') as HTMLInputElement;
        input.focus();
        expect(document.activeElement).toBe(input);

        const betaRow = within(folder).getAllByTestId('sidebar-task-row').find(row => row.getAttribute('data-task-path') === beta.project_path);
        const betaButton = betaRow?.querySelector('.sidebar-task-row');
        expect(betaButton).toBeTruthy();
        const openClick = reactPropHandler(betaButton as Element, 'onClick');
        expect(openClick).toBeTypeOf('function');

        act(() => {
            openClick?.({ detail: 1 });
        });
        expect(resumeTask).not.toHaveBeenCalled();

        act(() => {
            input.blur();
        });
        await act(async () => {
            openClick?.({ detail: 1 });
            await Promise.resolve();
            await Promise.resolve();
        });
        expect(resumeTask).toHaveBeenCalledWith(beta.project_path, expect.objectContaining({ project_path: beta.project_path }));
    });

    it('closes the cloud task menu on Escape, scroll, and resize', async () => {
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: [{
                            id: 'cag_menu',
                            name: '云端菜单',
                            kind: 'session',
                            status: 'idle',
                            updated_at: '2026-11-23T12:00:00Z',
                        }],
                        enabled: true,
                    }),
                },
            },
        };
        renderTaskManagement({ tasks: [] });
        const row = await screen.findByTestId('cloud-agent-task-row');
        const openMenu = () => fireEvent.click(within(row).getByTestId('task-row-more'));
        openMenu();
        expect(screen.getByTestId('cloud-agent-context-menu')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape', isComposing: true, keyCode: 229 });
        expect(screen.getByTestId('cloud-agent-context-menu')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('cloud-agent-context-menu')).toBeNull();
        openMenu();
        fireEvent.scroll(window);
        expect(screen.queryByTestId('cloud-agent-context-menu')).toBeNull();
        openMenu();
        fireEvent(window, new Event('resize'));
        expect(screen.queryByTestId('cloud-agent-context-menu')).toBeNull();
    });

    it('closes the task context menu on Escape', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            setTaskContextMenu,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        fireEvent.keyDown(window, { key: 'Escape', isComposing: true, keyCode: 229 });
        expect(setTaskContextMenu).not.toHaveBeenCalled();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
    });

    it('closes the task context menu when the list scrolls or the window resizes', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            setTaskContextMenu,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        fireEvent.scroll(window);
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
        setTaskContextMenu.mockClear();
        fireEvent(window, new Event('resize'));
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
    });

    it('suppresses the native menu and closes when right-clicking outside', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            setTaskContextMenu,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: baseProject.name,
                pinned: false,
            },
        });
        const menu = screen.getByTestId('task-context-menu');
        expect(fireEvent.contextMenu(menu)).toBe(false);
        expect(setTaskContextMenu).not.toHaveBeenCalled();
        const scrim = document.querySelector('.stsm-menu-scrim');
        expect(scrim).toBeTruthy();
        expect(fireEvent.contextMenu(scrim as Element)).toBe(false);
        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
    });

    it('opens edit remote SSH dialog with host/user/port/workdir and test button', async () => {
        const { GetRemoteCodingTaskMeta, UpdateRemoteCodingTaskMeta, TestRemoteSSHConnection } = await import('../../../../wailsjs/go/main/App');
        renderTaskManagement({
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: 'Remote fix',
                pinned: false,
                isRemoteCoding: true,
                tags: ['remote_coding_dev', 'remote_host:10.0.0.8', 'remote_user:ubuntu', 'remote_port:22', 'remote_workdir:/app'],
            },
        });
        fireEvent.click(screen.getByTestId('task-context-edit-remote-ssh'));
        await waitFor(() => {
            expect(screen.getByTestId('edit-remote-ssh-dialog')).toBeTruthy();
        });
        await waitFor(() => {
            expect(GetRemoteCodingTaskMeta).toHaveBeenCalled();
            expect((screen.getByTestId('edit-remote-host') as HTMLInputElement).value).toBe('10.0.0.8');
        });
        expect((screen.getByTestId('edit-remote-user') as HTMLInputElement).value).toBe('ubuntu');
        expect((screen.getByTestId('edit-remote-port') as HTMLInputElement).value).toBe('22');
        expect((screen.getByTestId('edit-remote-workdir') as HTMLInputElement).value).toBe('/app');
        expect(screen.getByTestId('edit-remote-password')).toBeTruthy();
        expect(screen.getByTestId('edit-remote-test-ssh')).toBeTruthy();

        fireEvent.change(screen.getByTestId('edit-remote-host'), { target: { value: '10.0.0.9' } });
        fireEvent.change(screen.getByTestId('edit-remote-workdir'), { target: { value: '/new/app' } });
        fireEvent.click(screen.getByTestId('edit-remote-save'));
        await waitFor(() => {
            expect(UpdateRemoteCodingTaskMeta).toHaveBeenCalledWith(
                baseProject.project_path,
                '10.0.0.9',
                'ubuntu',
                '/new/app',
                22,
            );
        });
        await waitFor(() => {
            expect(screen.getByTestId('edit-remote-info')).toBeTruthy();
        });

        fireEvent.change(screen.getByTestId('edit-remote-password'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByTestId('edit-remote-test-ssh'));
        await waitFor(() => {
            expect(TestRemoteSSHConnection).toHaveBeenCalledWith(
                '10.0.0.9',
                'ubuntu',
                'secret',
                '/new/app',
                22,
            );
        });
        await waitFor(() => {
            expect(screen.getByTestId('edit-remote-info').textContent || '').toMatch(/SSH|ok|连接|連線/i);
        });
        // Wait until testing flag clears so Close is allowed.
        await waitFor(() => {
            expect((screen.getByTestId('edit-remote-test-ssh') as HTMLButtonElement).disabled).toBe(false);
        });
        fireEvent.click(within(screen.getByTestId('edit-remote-ssh-dialog')).getByRole('button', { name: /Close|关闭|關閉/i }));
        await waitFor(() => {
            expect(screen.queryByTestId('edit-remote-ssh-dialog')).toBeNull();
        });
        await act(async () => {
            await Promise.resolve();
        });
    });

    it('shows a remote pure-coding badge for remote_coding_dev tags', () => {
        renderTaskManagement({
            tasks: [
                {
                    ...baseProject,
                    id: 'remote-1',
                    name: 'Remote fix',
                    project_path: 'D:/work/tasks/remote-fix',
                    tags: ['remote_coding_dev', 'remote_host:10.0.0.8'],
                },
            ],
        });

        expect(screen.getByLabelText('Remote pure coding environment')).toBeTruthy();
        expect(screen.getByTestId('task-remote-coding-badge').textContent || '').toMatch(/Remote coding|远程编程|遠端程式/i);
        expect(screen.getByTestId('task-remote-coding-badge').textContent || '').toContain('10.0.0.8');
    });

    it('does not show a remote-coding badge on a cloud workspace row', () => {
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                id: 'cloud-remote-overlap',
                name: '人工智能数学基础',
                project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
                working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_math',
                tags: ['task_management', 'cloud_workspace:cws_math', 'remote_coding_dev', 'remote_host:www.driverdevelop.com'],
            }],
        });

        expect(screen.getByTestId('workspace-badge-cloud').textContent || '').toContain('云端');
        expect(screen.queryByTestId('task-cloud-workspace-badge')).toBeNull();
        expect(screen.queryByTestId('task-remote-coding-badge')).toBeNull();
        expect(screen.queryByTestId('task-coding-badge')).toBeNull();
        expect(screen.getByTestId('sidebar-task-row').getAttribute('data-task-kind')).toBe('cloud_workspace');
        expect(screen.getByTestId('sidebar-task-row').getAttribute('data-pure-coding')).toBe('false');
    });

    it('does not stack a pure-coding badge on a cloud workspace row', () => {
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                id: 'cloud-coding-overlap',
                name: '长江学者申请',
                project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_scholar',
                working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_scholar',
                tags: ['task_management', 'cloud_workspace:cws_scholar', 'coding_dev'],
            }],
        });

        expect(screen.getByTestId('workspace-badge-cloud').textContent || '').toContain('云端');
        expect(screen.queryByTestId('task-cloud-workspace-badge')).toBeNull();
        expect(screen.queryByTestId('task-coding-badge')).toBeNull();
        expect(screen.queryByTestId('task-remote-coding-badge')).toBeNull();
        expect(screen.getByTestId('sidebar-task-row').getAttribute('data-task-kind')).toBe('cloud_workspace');
        expect(screen.getByTestId('sidebar-task-row').getAttribute('data-pure-coding')).toBe('false');
    });

    it('merges the cloud workspace mark into the last-run-time line', () => {
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                id: 'cloud-merge-time',
                name: '投标跟进',
                created_at: new Date(Date.now() - 30_000).toISOString(),
                tags: ['task_management', 'cloud_workspace:cws_mergetime'],
            }],
        });

        const row = screen.getByTestId('sidebar-task-row');
        const timeEl = row.querySelector('.mc-sidebar-task-time') as HTMLElement;
        const workspaceEl = row.querySelector('[data-testid="task-working-dir"]') as HTMLElement;
        // 标志不再单独占一行：与上次运行时间同行（.stsm-time-line），且在时间之后。
        expect(timeEl.textContent || '').toContain('刚刚');
        expect(timeEl.parentElement).toBe(workspaceEl.parentElement);
        expect(timeEl.parentElement?.className).toBe('stsm-time-line');
        expect(workspaceEl.compareDocumentPosition(timeEl) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
        expect(workspaceEl.textContent || '').toContain('云端');
        // 字体/图标与时间（10px）一致：徽标文字由 stsm-time-line 规则收至 10px，图标随 iconSize 传 10。
        expect(workspaceEl.style.fontSize).toBe('10px');
        expect(workspaceEl.querySelector('[data-testid="workspace-badge-cloud"] svg')?.getAttribute('width')).toBe('10');
        // 合并行徽标降到 muted 色阶（中性 wash），不再用 success 绿。
        const shellCss = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        const mergedBadge = shellCss.match(/\.mc-task-pane \.stsm-time-line \.mc-workspace-kind \{[\s\S]*?\n\}/)?.[0] ?? '';
        expect(mergedBadge).toContain('font-size: 10px');
        expect(mergedBadge).toContain('var(--theme-text-muted)');
        expect(mergedBadge).toContain('var(--theme-text-secondary)');
        expect(mergedBadge).not.toContain('var(--theme-success)');
    });

    it('keeps the remote workspace line stacked under the time line (no merge)', () => {
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                id: 'remote-stacked',
                name: 'Remote build',
                created_at: new Date(Date.now() - 30_000).toISOString(),
                tags: ['remote_coding_dev', 'remote_host:10.0.0.8', 'remote_user:ubuntu', 'remote_port:22', 'remote_workdir:/app'],
            }],
        });

        const row = screen.getByTestId('sidebar-task-row');
        const timeEl = row.querySelector('.mc-sidebar-task-time') as HTMLElement;
        const workspaceEl = row.querySelector('[data-testid="task-working-dir"]') as HTMLElement;
        expect(timeEl).toBeTruthy();
        expect(workspaceEl).toBeTruthy();
        // 远程行保持堆叠：时间与工作空间行各占一行，都是行主体的直接子元素。
        expect(timeEl.parentElement).toBe(workspaceEl.parentElement);
        expect(timeEl.parentElement?.className).toBe('stsm-row-body');
        expect(workspaceEl.textContent || '').toContain('10.0.0.8/app');
        // 未并入时间行时保持原尺寸（12px 文字 / 11px 图标）。
        expect(workspaceEl.style.fontSize).toBe('12px');
        expect(workspaceEl.querySelector('[data-testid="workspace-badge-remote"] svg')?.getAttribute('width')).toBe('11');
    });

    it('marks cloud workspace tasks with the workspace badge, no trailing glyph', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                id: 'cloud-1',
                name: 'Cloud task',
                project_path: 'D:/work/tasks/cloud',
                tags: ['task_management', 'cloud_workspace:cws_1'],
            }],
        });

        // No trailing glyph any more (2026-12-03): the badge under the title
        // and the row's data-task-kind are the markers.
        expect(screen.queryByLabelText('Cloud workspace task')).toBeNull();
        expect(screen.getByTestId('workspace-badge-cloud').textContent || '').toMatch(/Cloud|云端|雲端/);
        expect(screen.getByTestId('task-working-dir').textContent || '').not.toMatch(/Cloud workspace|云端工作区|雲端工作區/i);
        expect(screen.queryByTestId('task-cloud-workspace-badge')).toBeNull();
        expect(screen.getByTestId('sidebar-task-row').getAttribute('data-task-kind')).toBe('cloud_workspace');
    });

    it('shows the Hub cloud workspace name under a renamed cloud task', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValueOnce({
            enabled: true,
            workspaces: [{ id: 'cws_named', name: '长江学者课题申请材料' }],
        });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                id: 'cloud-named',
                name: '长江学者申请',
                preview: '长江学者申请',
                project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_named',
                working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_named',
                tags: ['task_management', 'cloud_workspace:cws_named'],
            }],
        });

        await waitFor(() => {
            expect(screen.getByTestId('task-working-dir').textContent).toContain('长江学者课题申请材料');
        });
        expect(screen.getByTestId('workspace-badge-cloud').textContent || '').toContain('云端');
        expect(screen.queryByTestId('task-cloud-workspace-badge')).toBeNull();
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
        const title = screen.getByTestId('sidebar-task-row').querySelector('.sidebar-task-row')?.getAttribute('title') || '';
        expect(title).toContain('长江学者申请');
        expect(title).toContain('长江学者课题申请材料');
        expect(title).not.toMatch(/云端工作区|Cloud workspace/i);
        expect(title).not.toMatch(/cloud-workspaces/i);
        expect(title).not.toContain('C:/Users/me/.maclaw');
    });

    it('does not use a cache path as the cloud task title when the name is empty', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValueOnce({
            enabled: true,
            workspaces: [{ id: 'cws_named', name: '标书项目' }],
        });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                name: '',
                preview: '',
                project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_named',
                working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_named',
                tags: ['task_management', 'cloud_workspace:cws_named'],
            }],
        });

        await waitFor(() => {
            expect(screen.getByTestId('sidebar-task-row').textContent || '').toContain('标书项目');
        });
        const row = screen.getByTestId('sidebar-task-row');
        expect(row.textContent || '').not.toMatch(/cloud-workspaces/i);
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
    });

    it('prefers the workspace name over a meaningful cloud task preview', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValueOnce({
            enabled: true,
            workspaces: [{ id: 'cws_named_preview', name: '标书项目' }],
        });
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                name: '投标跟进',
                preview: '最近编辑了投标文件',
                project_path: 'D:/work/tasks/cloud-named-preview',
                tags: ['task_management', 'cloud_workspace:cws_named_preview'],
            }],
        });

        await waitFor(() => {
            expect(screen.getByTestId('task-working-dir').textContent).toContain('标书项目');
        });
        expect(screen.getByTestId('workspace-badge-cloud')).toBeTruthy();
        // The workspace name now lives in the workspace line, not the subtitle.
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
        expect(screen.queryByText('最近编辑了投标文件')).toBeNull();
    });

    it('does not show a workspace id or duplicate title when Hub naming data is unavailable', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValueOnce({ enabled: true, workspaces: [] });
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                name: '新建云端工作区任务',
                preview: '新建云端工作区任务',
                tags: ['task_management', 'cloud_workspace:cws_offline'],
            }],
        });

        await waitFor(() => expect(cloudWorkspaceEntitlementMock).toHaveBeenCalled());
        const row = screen.getByTestId('sidebar-task-row');
        expect(row.textContent || '').toContain('新建云端工作区任务');
        expect(row.textContent || '').not.toContain('cws_offline');
        expect(screen.getByTestId('workspace-badge-cloud')).toBeTruthy();
        expect(screen.getByTestId('task-working-dir').textContent || '').not.toMatch(/Cloud workspace|云端工作区|雲端工作區/i);
        expect(screen.queryByTestId('task-cloud-workspace-badge')).toBeNull();
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
    });

    it('uses a recently deleted Hub workspace name in the task subtitle', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValueOnce({
            enabled: true,
            workspaces: [],
            deleted: [{ id: 'cws_deleted', name: '旧标书工作区' }],
        });
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                name: '长江学者申请',
                preview: '长江学者申请',
                tags: ['task_management', 'cloud_workspace:cws_deleted'],
            }],
        });

        await waitFor(() => {
            expect(screen.getByTestId('task-working-dir').textContent).toContain('旧标书工作区');
        });
        expect(screen.getByTestId('workspace-badge-cloud')).toBeTruthy();
        expect(screen.queryByTestId('task-secondary-label')).toBeNull();
    });

    it('shows the maintenance intent for remote diagnosis tasks', () => {
        renderTaskManagement({
            tasks: [{
                ...baseProject,
                id: 'remote-maintenance-1',
                name: 'Diagnose incident',
                project_path: 'D:/work/tasks/remote-maintenance',
                tags: ['remote_coding_dev', 'remote_host:ops.example.test', 'source:remote_ops_diagnosis'],
            }],
        });

        const badge = screen.getByTestId('task-remote-coding-badge');
        expect(badge.textContent || '').toMatch(/Remote maintenance|远程维护|遠端維護/i);
        expect(badge.textContent || '').not.toMatch(/Remote coding|远程编程|遠端程式/i);
        expect(badge.textContent || '').toContain('ops.example.test');
    });

    it('keeps pure-coding badge visible when the coding task is also pinned', () => {
        renderTaskManagement({
            tasks: [
                {
                    ...baseProject,
                    id: 'coding-pinned',
                    name: 'Pinned coding',
                    project_path: 'D:/work/tasks/pinned-coding',
                    pinned: true,
                    tags: ['coding_dev'],
                },
            ],
        });

        expect(screen.queryByLabelText('Local pure coding environment')).toBeNull();
        expect(screen.getByTestId('task-coding-badge')).toBeTruthy();
    });

    it('marks the create dialog with the current theme', () => {
        renderTaskManagement({ themeMode: 'dark' });

        openCreateDialog();

        expect(screen.getByRole('dialog').closest('.modal-backdrop')?.getAttribute('data-ai-theme')).toBe('dark');
    });

    it('falls back to the app theme when the portaled create dialog has no theme prop', () => {
        const appRoot = document.createElement('div');
        appRoot.id = 'App';
        appRoot.setAttribute('data-ai-theme', 'dark');
        document.body.appendChild(appRoot);
        renderTaskManagement({ themeMode: undefined });

        openCreateDialog();

        expect(screen.getByRole('dialog').closest('.modal-backdrop')?.getAttribute('data-ai-theme')).toBe('dark');
    });

    it('carries the selected dark scheme into the portaled create dialog', () => {
        const appRoot = document.createElement('div');
        appRoot.id = 'App';
        appRoot.setAttribute('data-ai-theme', 'dark');
        appRoot.setAttribute('data-ai-dark-scheme', 'graphite');
        document.body.appendChild(appRoot);
        renderTaskManagement({ themeMode: 'dark' });

        openCreateDialog();

        expect(screen.getByRole('dialog').closest('.modal-backdrop')?.getAttribute('data-ai-dark-scheme')).toBe('graphite');
    });

    it('portals the create dialog outside the sidebar container so the backdrop covers the window', () => {
        const { container } = renderTaskManagement();

        openCreateDialog();

        const backdrop = screen.getByRole('dialog').closest('.modal-backdrop');
        expect(backdrop).toBeTruthy();
        expect(backdrop?.parentElement).toBe(document.body);
        expect(container.contains(backdrop)).toBe(false);
    });

    it('raises the create dialog backdrop above app chrome and fixed dropdowns', () => {
        renderTaskManagement();

        openCreateDialog();

        const backdrop = screen.getByRole('dialog').closest('.modal-backdrop') as HTMLElement;
        expect(Number(backdrop.style.zIndex)).toBeGreaterThan(99999);
    });

    it('dismisses any task context menu before opening the create dialog', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({
            setTaskContextMenu,
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });

        openCreateDialog();

        expect(setTaskContextMenu).toHaveBeenCalledWith(null);
        expect(screen.getByRole('dialog', { name: 'Create task' })).toBeTruthy();
    });

    it('does not ask the parent to clear a missing context menu when opening the create dialog', () => {
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({ setTaskContextMenu, taskContextMenu: null });

        openCreateDialog();

        expect(setTaskContextMenu).not.toHaveBeenCalled();
        expect(screen.getByRole('dialog', { name: 'Create task' })).toBeTruthy();
    });

    it('closes the create dialog with Escape from any dialog control', () => {
        renderTaskManagement();

        openCreateDialog();
        fireEvent.keyDown(screen.getByRole('button', { name: 'Cancel' }), { key: 'Escape' });

        expect(screen.queryByRole('dialog')).toBeNull();
    });

    it('does not close the create dialog when a backdrop click starts inside the dialog', () => {
        renderTaskManagement();

        openCreateDialog();
        const input = screen.getByRole('dialog');
        const backdrop = input.closest('.modal-backdrop') as HTMLElement;
        const dialog = input.closest('.modal-content') as HTMLElement;

        fireEvent.mouseDown(dialog);
        fireEvent.click(backdrop);

        expect(screen.getByRole('dialog')).toBeTruthy();
    });

    it('creates a default-titled task without a command field', () => {
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        expect(screen.queryByLabelText('Task command')).toBeNull();
        expect(screen.getByTestId('task-create-guidance')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New task');
    });

    it('ignores duplicate create clicks while the task is being created', async () => {
        let resolveCreate: () => void = () => {};
        const createTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ createTask });

        const createButton = screen.getByTestId('task-pane-new-task-wizard');
        fireEvent.click(createButton);
        openCreateDialog();
        const submitButton = screen.getByRole('button', { name: 'Create & open' });
        fireEvent.click(submitButton);
        fireEvent.click(submitButton);

        expect(createTask).toHaveBeenCalledTimes(1);
        expect((createButton as HTMLButtonElement).disabled).toBe(true);
        expect((submitButton as HTMLButtonElement).disabled).toBe(true);

        resolveCreate();
        await waitFor(() => expect((createButton as HTMLButtonElement).disabled).toBe(false));
    });

    it('keeps the cloud task entry beside New Task without restoring project management', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: true, quota: 5, used: 0, workspaces: [] });
        renderTaskManagement({ lang: 'zh', showCloudWorkspaceManagement: false, showCloudWorkspaceCreation: true });

        const cloudButton = await screen.findByTestId('task-cloud-create');
        expect(screen.queryByTestId('task-cloud-overview')).toBeNull();
        fireEvent.click(cloudButton);

        expect(await screen.findByRole('dialog', { name: '创建云端工作区任务' })).toBeTruthy();
        expect(screen.getByTestId('task-workspace-kind-cloud')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-overview-dialog')).toBeNull();
    });

    it('opens the management dialog from the header cloud button, not the create-task wizard', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '工作区 1' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        const cloudButton = await screen.findByTestId('task-cloud-overview');
        fireEvent.click(cloudButton);
        expect(await screen.findByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.getByRole('dialog', { name: '云端工作区' })).toBeTruthy();
        expect(screen.queryByRole('dialog', { name: '创建云端工作区任务' })).toBeNull();
        expect(screen.queryByTestId('task-workspace-kind-cloud')).toBeNull();
    });

    it('shows a disabled cloud task type when entitlement is not granted', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: false });
        renderTaskManagement({ lang: 'zh', showCloudWorkspaceManagement: false, showCloudWorkspaceCreation: true });

        expect(await screen.findByTestId('task-cloud-create')).toBeTruthy();

        openCreateDialog();

        expect(screen.getByRole('dialog', { name: '创建任务' })).toBeTruthy();
        const cloudBtn = await screen.findByTestId('task-workspace-kind-cloud') as HTMLButtonElement;
        expect(cloudBtn.disabled).toBe(true);
        expect(cloudBtn.getAttribute('aria-label')).toBe('云端工作区');
        await waitFor(() => {
            expect(screen.getByTestId('task-cloud-workspace-denied').textContent).toContain('未开放云端工作区');
        });
        fireEvent.click(cloudBtn);
        expect(screen.queryByTestId('task-cloud-workspace-list')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-create')).toBeNull();
        expect(document.getElementById('task-working-directory')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-workspace-hub-banner')).toBeNull();
        expect(screen.queryByTestId('task-cloud-overview')).toBeNull();
    });

    it('shows a header-style cloud SVG icon and lists bound versus blank workspaces', async () => {
        const resumeTask = vi.fn().mockResolvedValue(undefined);
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 2,
            workspaces: [
                { id: 'cws_a', name: '标书项目' },
                { id: 'cws_b', name: '空白工作区' },
            ],
            deleted: [],
        });
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            tasks: [{
                ...baseProject,
                name: '跨设备任务',
                tags: ['task_management', 'cloud_workspace:cws_a'],
            }],
        });

        const cloudButton = await screen.findByTestId('task-cloud-overview');
        const createButton = screen.getByTestId('task-pane-new-task-wizard');
        const themeButton = screen.getByTestId('sidebar-theme-toggle');
        const cloudSvg = cloudButton.querySelector('svg');
        const cloudPath = cloudSvg?.querySelector('path');
        expect(cloudSvg).toBeTruthy();
        expect(cloudSvg?.getAttribute('width')).toBe('18');
        expect(cloudPath?.getAttribute('fill')).toBe('none');
        expect(cloudPath?.getAttribute('stroke')).toBe('currentColor');
        expect(createButton.classList.contains('mc-task-pane__create-group')).toBe(true);
        expect(createButton.contains(cloudButton)).toBe(false);
        expect(createButton.contains(themeButton)).toBe(false);
        expect(cloudButton.closest('.mc-task-pane__tool-group')).toBe(themeButton.closest('.mc-task-pane__tool-group'));
        fireEvent.click(cloudButton);
        expect(await screen.findByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-summary').textContent).toBe('现有 2 个工作区 / 最多 5 个 · 1 个已关联任务 · 1 个未关联');
        expect(screen.getByTestId('task-cloud-overview-summary').getAttribute('title')).toBe('Hub 管理员最多允许 5 个云端工作区');
        expect(screen.getAllByText('1 个关联任务').length).toBeGreaterThan(0);
        expect(screen.getByText('无关联任务')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-delete-blocked')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-cloud-overview-bound'));
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-task').textContent).toContain('跨设备任务');
        expect(resumeTask).not.toHaveBeenCalled();
    });

    it('opens a share dialog from an owned cloud task row', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: true, quota: 5, used: 1, workspaces: [{ id: 'cws_a', name: '标书项目' }] });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                name: '跨设备任务',
                tags: ['task_management', 'cloud_workspace:cws_a'],
            }],
        });

        fireEvent.click(screen.getByTestId('task-cloud-share'));
        expect(await screen.findByTestId('task-cloud-share-dialog')).toBeTruthy();
        expect(screen.getByText('分享「跨设备任务」')).toBeTruthy();
        expect(await screen.findByTestId('task-cloud-share-ttl-never')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-share-password')).toBeTruthy();
        fireEvent.change(screen.getByTestId('task-cloud-share-password'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByTestId('task-cloud-share-ttl-7d'));
        fireEvent.click(await screen.findByTestId('task-cloud-share-generate'));
        await waitFor(() => expect(createCloudWorkspaceShareMock).toHaveBeenCalledWith('cws_a', 'read', 'secret', '7d', false));
        expect(await screen.findByTestId('task-cloud-share-url')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-share-permission-write'));
        expect(screen.getByTestId('task-cloud-share-update-permission')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-share-update-permission'));
        await waitFor(() => expect(createCloudWorkspaceShareMock).toHaveBeenCalledWith('cws_a', 'write', '', '7d', false));
    });

    it('keeps the share dialog open when selecting the password ends on the backdrop', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: true, quota: 5, used: 1, workspaces: [{ id: 'cws_a', name: '标书项目' }] });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                name: '跨设备任务',
                tags: ['task_management', 'cloud_workspace:cws_a'],
            }],
        });

        fireEvent.click(screen.getByTestId('task-cloud-share'));
        const password = await screen.findByTestId('task-cloud-share-password');
        const backdrop = password.closest('.modal-backdrop') as HTMLElement;

        fireEvent.mouseDown(password);
        fireEvent.click(backdrop);
        expect(screen.getByTestId('task-cloud-share-dialog')).toBeTruthy();

        fireEvent.change(password, { target: { value: 'secret' } });
        fireEvent.keyDown(password, { key: 'a', ctrlKey: true });
        expect(screen.getByTestId('task-cloud-share-dialog')).toBeTruthy();
        expect((password as HTMLInputElement).selectionStart).toBe(0);
        expect((password as HTMLInputElement).selectionEnd).toBe('secret'.length);

        fireEvent.mouseDown(backdrop);
        fireEvent.click(backdrop);
        expect(screen.queryByTestId('task-cloud-share-dialog')).toBeNull();
    });

    it('marks a received shared cloud task with the owner and hides the share button', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: true, quota: 5, used: 0, workspaces: [] });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                name: '跨设备任务',
                tags: ['task_management', 'cloud_workspace:cws_a', 'cloud_workspace_share:read', 'cloud_workspace_shared_from:u1@x.com'],
            }],
        });

        expect(screen.getByTestId('task-cloud-share-readonly').textContent).toBe('只读');
        expect(screen.getByTestId('task-cloud-shared-from').textContent).toBe('来自 u1@x.com');
        expect(screen.queryByTestId('task-cloud-share')).toBeNull();
    });

    it('copies a read-only shared cloud task as a local task', async () => {
        const resumeTask = vi.fn().mockResolvedValue(true);
        duplicateTaskMock.mockResolvedValue({
            project_path: 'D:/work/tasks/local-copy',
            name: '（副本）跨设备任务',
            tags: ['task_management', 'task_copy'],
        });
        renderTaskManagement({
            lang: 'zh',
            resumeTask,
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: baseProject.project_path,
                name: '跨设备任务',
                pinned: false,
                tags: ['task_management', 'cloud_workspace:cws_a', 'cloud_workspace_share:read', 'cloud_workspace_shared_from:u1@x.com'],
            },
        });

        const item = screen.getByTestId('task-context-copy');
        expect(item.textContent || '').toContain('复制为本地任务');
        fireEvent.click(item);
        await waitFor(() => expect(duplicateTaskMock).toHaveBeenCalledWith(baseProject.project_path));
        await waitFor(() => expect(resumeTask).toHaveBeenCalledWith('D:/work/tasks/local-copy', expect.objectContaining({
            project_path: 'D:/work/tasks/local-copy',
            tags: ['task_management', 'task_copy'],
        })));
    });

    it('copies a read-only share as a local task from the assistant action', async () => {
        const resumeTask = vi.fn().mockResolvedValue(true);
        duplicateTaskMock.mockResolvedValue({
            project_path: 'D:/work/tasks/local-copy',
            name: '（副本）跨设备任务',
            tags: ['task_management', 'task_copy'],
        });
        renderTaskManagement({ lang: 'zh', resumeTask });

        window.dispatchEvent(new CustomEvent('maclaw:copy-read-share-as-local', {
            detail: { projectPath: baseProject.project_path },
        }));

        await waitFor(() => expect(duplicateTaskMock).toHaveBeenCalledWith(baseProject.project_path));
        await waitFor(() => expect(resumeTask).toHaveBeenCalledWith('D:/work/tasks/local-copy', expect.objectContaining({
            project_path: 'D:/work/tasks/local-copy',
        })));
    });

    it('omits the hub quota from the overview summary when it is unknown', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                tags: ['task_management', 'cloud_workspace:cws_a'],
            }],
        });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        const summary = await screen.findByTestId('task-cloud-overview-summary');
        expect(summary.textContent).toBe('共 1 个工作区 · 1 个已关联任务 · 0 个未关联');
        expect(summary.getAttribute('title')).toBeNull();
    });

    it('selects a blank workspace in the management dialog without creating a task', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_b', name: '空白工作区' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-blank'));
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-selected').textContent).toContain('空白工作区');
        expect(screen.queryByRole('dialog', { name: '创建云端工作区任务' })).toBeNull();
    });

    it('deletes an unlinked workspace from the overview into recently deleted', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_b', name: '人工智能数学基础书编写' }],
            deleted: [],
        });
        deleteCloudWorkspaceMock.mockResolvedValue({
            id: 'cws_b',
            name: '人工智能数学基础书编写',
            deleted_at: '2026-08-29T00:00:00Z',
            purge_after: '2026-09-05T00:00:00Z',
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(screen.getByTestId('task-cloud-overview-blank-delete'));
        fireEvent.click(screen.getByText('确认删除'));
        await waitFor(() => {
            expect(deleteCloudWorkspaceMock).toHaveBeenCalledWith('cws_b');
        });
        expect(screen.queryByTestId('task-cloud-overview-blank')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-deleted')).toBeTruthy();
        expect(screen.getByText('人工智能数学基础书编写')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-restore')).toBeTruthy();
    });

    it('selects the remaining workspace after the open one is deleted', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 2,
            workspaces: [
                { id: 'cws_a', name: '标书项目' },
                { id: 'cws_b', name: '空白工作区' },
            ],
            deleted: [],
        });
        deleteCloudWorkspaceMock.mockResolvedValue({
            id: 'cws_b',
            name: '空白工作区',
            deleted_at: '2026-08-29T00:00:00Z',
        });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{
                ...baseProject,
                name: '跨设备任务',
                tags: ['task_management', 'cloud_workspace:cws_a'],
            }],
        });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(screen.getByTestId('task-cloud-overview-blank'));
        fireEvent.click(screen.getByTestId('task-cloud-overview-blank-delete'));
        fireEvent.click(screen.getByText('确认删除'));
        await waitFor(() => {
            expect(deleteCloudWorkspaceMock).toHaveBeenCalledWith('cws_b');
            expect(screen.getByTestId('task-cloud-overview-selected').textContent).toContain('标书项目');
        });
        expect(screen.getByTestId('task-cloud-overview-bound').getAttribute('aria-pressed')).toBe('true');
        expect(screen.queryByText('选择一个工作区进行管理。')).toBeNull();
    });

    it('restores a recently deleted workspace from the overview', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{
                id: 'cws_dead',
                name: '旧项目',
                deleted_at: '2026-08-27T10:00:00Z',
                purge_after: '2026-09-03T10:00:00Z',
            }],
        });
        restoreCloudWorkspaceMock.mockResolvedValue({
            id: 'cws_dead',
            name: '旧项目',
            used_bytes: 0,
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-deleted')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-overview-restore'));
        await waitFor(() => {
            expect(restoreCloudWorkspaceMock).toHaveBeenCalledWith('cws_dead');
        });
        await waitFor(() => {
            expect(screen.queryByTestId('task-cloud-overview-deleted')).toBeNull();
        });
        expect(screen.getByTestId('task-cloud-overview-blank')).toBeTruthy();
    });

    it('asks to permanently delete a workspace in a custom dialog instead of window.confirm', async () => {
        const confirmSpy = vi.spyOn(window, 'confirm');
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{
                id: 'cws_dead',
                name: '人工智能数学基础书编写',
                deleted_at: '2026-08-27T10:00:00Z',
                purge_after: '2026-09-03T10:00:00Z',
            }],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        const forceDelete = await screen.findByTestId('task-cloud-overview-force-delete');
        expect(forceDelete.getAttribute('aria-label')).toBe('强制删除「人工智能数学基础书编写」');
        fireEvent.click(forceDelete);

        const dialog = await screen.findByRole('dialog', { name: '强制删除' });
        expect(within(dialog).getByText('永久删除此项及全部远程文件？')).toBeTruthy();
        expect(within(dialog).getByText('人工智能数学基础书编写')).toBeTruthy();
        expect(within(dialog).getByText('此操作不可撤销')).toBeTruthy();
        expect(confirmSpy).not.toHaveBeenCalled();
        expect(forceDeleteCloudWorkspaceMock).not.toHaveBeenCalled();

        fireEvent.click(within(dialog).getByRole('button', { name: '取消' }));
        await waitFor(() => expect(screen.queryByRole('dialog', { name: '强制删除' })).toBeNull());
        expect(forceDeleteCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        confirmSpy.mockRestore();
    });

    it('names the workspace in the force-delete dialog when the row has no display name', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{ id: 'cws_anon' }],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-force-delete'));
        const unnamed = await screen.findByRole('dialog', { name: '强制删除' });
        expect(within(unnamed).getByText('永久删除此工作区及全部远程文件？')).toBeTruthy();
        expect(within(unnamed).getByText('此操作不可撤销')).toBeTruthy();
    });

    it('permanently deletes a recently deleted workspace after custom dialog confirmation', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{
                id: 'cws_dead',
                name: '人工智能数学基础书编写',
                deleted_at: '2026-08-27T10:00:00Z',
                purge_after: '2026-09-03T10:00:00Z',
            }],
        });
        forceDeleteCloudWorkspaceMock.mockResolvedValue(undefined);
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-force-delete'));
        fireEvent.click(within(await screen.findByRole('dialog', { name: '强制删除' })).getByRole('button', { name: '确定' }));

        await waitFor(() => expect(forceDeleteCloudWorkspaceMock).toHaveBeenCalledWith('cws_dead'));
        await waitFor(() => expect(screen.queryByTestId('task-cloud-overview-deleted')).toBeNull());
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-overview-bound')).toBeNull();
        expect(screen.queryByTestId('task-cloud-overview-blank')).toBeNull();
    });

    it('does not purge after confirm if the workspace left recently deleted', async () => {
        const item = { id: 'cws_dead', name: '人工智能数学基础书编写' };
        let finishOverviewReload: (value: unknown) => void = () => {};
        cloudWorkspaceEntitlementMock
            .mockResolvedValueOnce({
                enabled: true,
                quota: 5,
                used: 0,
                workspaces: [],
                deleted: [item],
            })
            .mockImplementationOnce(() => new Promise(resolve => {
                finishOverviewReload = resolve;
            }));
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-force-delete'));
        expect(await screen.findByRole('dialog', { name: '强制删除' })).toBeTruthy();

        await act(async () => {
            finishOverviewReload({
                enabled: true,
                quota: 5,
                used: 0,
                workspaces: [],
                deleted: [],
            });
        });
        await waitFor(() => expect(screen.queryByTestId('task-cloud-overview-deleted')).toBeNull());

        fireEvent.click(within(screen.getByRole('dialog', { name: '强制删除' })).getByRole('button', { name: '确定' }));
        expect(await screen.findByTestId('task-cloud-overview-error')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-error').textContent).toContain('最近删除');
        expect(forceDeleteCloudWorkspaceMock).not.toHaveBeenCalled();
    });

    it('keeps a recently deleted workspace visible when permanent delete fails', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{
                id: 'cws_dead',
                name: '人工智能数学基础书编写',
            }],
        });
        forceDeleteCloudWorkspaceMock.mockRejectedValue(new Error('purge denied'));
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-force-delete'));
        fireEvent.click(within(await screen.findByRole('dialog', { name: '强制删除' })).getByRole('button', { name: '确定' }));

        expect(await screen.findByTestId('task-cloud-overview-error')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-error').textContent).toContain('purge denied');
        expect(forceDeleteCloudWorkspaceMock).toHaveBeenCalledWith('cws_dead');
        expect(screen.getByTestId('task-cloud-overview-deleted')).toBeTruthy();
        expect(screen.getByText('人工智能数学基础书编写')).toBeTruthy();
    });

    it('keeps the cloud workspace overview open when the force-delete dialog is dismissed with Escape', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{
                id: 'cws_dead',
                name: '人工智能数学基础书编写',
            }],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-force-delete'));
        expect(await screen.findByRole('dialog', { name: '强制删除' })).toBeTruthy();

        fireEvent.keyDown(window, { key: 'Escape' });
        await waitFor(() => expect(screen.queryByRole('dialog', { name: '强制删除' })).toBeNull());
        expect(forceDeleteCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
    });

    it('does not list a deleted cloud task as an unlinked workspace', async () => {
        const hideTask = vi.fn().mockImplementation(async () => {
            cloudWorkspaceEntitlementMock.mockResolvedValue({
                enabled: true,
                quota: 5,
                used: 0,
                workspaces: [],
                deleted: [{ id: 'cws_a', name: '人工智能数学基础书编写' }],
            });
        });
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '人工智能数学基础书编写' }],
            deleted: [],
        });
        const cloudTask = {
            ...baseProject,
            name: '人工智能数学基础书编写',
            tags: ['task_management', 'cloud_workspace:cws_a'],
        };
        renderTaskManagement({
            lang: 'zh',
            hideTask,
            tasks: [cloudTask],
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: cloudTask.project_path,
                name: cloudTask.name,
                pinned: false,
                tags: cloudTask.tags,
            },
        });

        fireEvent.click(screen.getByTestId('task-context-remove'));
        await confirmRemoveDialog('删除');
        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(cloudTask.project_path, undefined, true));

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        await waitFor(() => {
            expect(screen.queryByTestId('task-cloud-overview-bound')).toBeNull();
            expect(screen.queryByTestId('task-cloud-overview-blank')).toBeNull();
            expect(screen.getByTestId('task-cloud-overview-deleted')).toBeTruthy();
        });
        expect(within(screen.getByTestId('task-cloud-overview-deleted')).getByText('人工智能数学基础书编写')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-overview-syncing')).toBeNull();
        expect((screen.getByTestId('task-cloud-overview-new') as HTMLButtonElement).disabled).toBe(false);
    });

    it('stops waiting for a restored task after that cloud task is removed', async () => {
        let resolveRestore: (value: unknown[]) => void = () => {};
        restoreCloudWorkspaceTasksMock.mockImplementation(() => new Promise(resolve => {
            resolveRestore = resolve;
        }));
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '人工智能数学基础书编写' }],
            deleted: [],
        });
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const cloudTask = {
            ...baseProject,
            name: '人工智能数学基础书编写',
            tags: ['task_management', 'cloud_workspace:cws_a'],
        };
        renderTaskManagement({
            lang: 'zh',
            hideTask,
            tasks: [cloudTask],
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: cloudTask.project_path,
                name: cloudTask.name,
                pinned: false,
                tags: cloudTask.tags,
            },
        });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-syncing')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-overview-close'));
        fireEvent.click(screen.getByTestId('task-context-remove'));
        await confirmRemoveDialog('删除');
        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(cloudTask.project_path, undefined, true));
        resolveRestore([{
            name: '人工智能数学基础书编写',
            project_path: cloudTask.project_path,
            tags: ['task_management', 'cloud_workspace:cws_a'],
        }]);

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        await waitFor(() => {
            expect(screen.queryByTestId('task-cloud-overview-syncing')).toBeNull();
        });
        expect((screen.getByTestId('task-cloud-overview-new') as HTMLButtonElement).disabled).toBe(false);
    });

    it('does not restore a deleted workspace from a stale entitlement fetch', async () => {
        let resolveEntitlement: (value: unknown) => void = () => {};
        cloudWorkspaceEntitlementMock.mockImplementationOnce(() => new Promise(resolve => {
            resolveEntitlement = resolve;
        })).mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [{ id: 'cws_a', name: '人工智能数学基础书编写' }],
        });
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const cloudTask = {
            ...baseProject,
            name: '人工智能数学基础书编写',
            tags: ['task_management', 'cloud_workspace:cws_a'],
        };
        const rendered = renderTaskManagement({
            lang: 'zh',
            hideTask,
            tasks: [cloudTask],
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: cloudTask.project_path,
                name: cloudTask.name,
                pinned: false,
                tags: cloudTask.tags,
            },
        });

        fireEvent.click(screen.getByTestId('task-context-remove'));
        await confirmRemoveDialog('删除');
        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(cloudTask.project_path, undefined, true));
        rendered.rerender(
            <SidebarTaskManagement
                lang="zh"
                tasks={[]}
                renamingTaskPath={null}
                setRenamingTaskPath={rendered.setRenamingTaskPath}
                renameValue=""
                setRenameValue={rendered.setRenameValue}
                resumeTask={rendered.resumeTask}
                createTask={rendered.createTask}
                refreshTasks={rendered.refreshTasks}
                taskContextMenu={null}
                setTaskContextMenu={rendered.setTaskContextMenu}
                renameTask={rendered.renameTask}
                pinTask={rendered.pinTask}
                hideTask={hideTask}
            />,
        );
        await act(async () => {
            resolveEntitlement({
                enabled: true,
                quota: 5,
                used: 1,
                workspaces: [{ id: 'cws_a', name: '人工智能数学基础书编写' }],
                deleted: [],
            });
        });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        await waitFor(() => {
            expect(screen.queryByTestId('task-cloud-overview-blank')).toBeNull();
        });
    });

    it('shows an overview error when deleting an unlinked workspace fails', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_b', name: '人工智能数学基础书编写' }],
            deleted: [],
        });
        deleteCloudWorkspaceMock.mockRejectedValue(new Error('占用中（其他设备）'));
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-blank-delete'));
        fireEvent.click(screen.getByText('确认删除'));
        expect(await screen.findByTestId('task-cloud-overview-error')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-error').textContent).toContain('占用中');
        expect(screen.getByTestId('task-cloud-overview-blank')).toBeTruthy();
    });

    it('creates a cloud workspace from the overview new button', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [],
            deleted: [],
        });
        createCloudWorkspaceMock.mockResolvedValue({ id: 'cws_new', name: '工作区 1' });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-close'));
        expect(screen.queryByTestId('task-cloud-overview-dialog')).toBeNull();

        fireEvent.click(screen.getByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-new'));
        await waitFor(() => expect(createCloudWorkspaceMock).toHaveBeenCalled());
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.queryByRole('dialog', { name: '创建云端工作区任务' })).toBeNull();
    });

    it('adds another default workspace from the overview when one already exists', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 10,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '工作区 1' }],
            deleted: [],
        });
        createCloudWorkspaceMock.mockResolvedValue({ id: 'cws_b', name: '工作区 2' });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-blank')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-overview-blank').textContent).toContain('工作区 1');
        createCloudWorkspaceMock.mockClear();
        fireEvent.click(await screen.findByTestId('task-cloud-overview-new'));
        await waitFor(() => expect(createCloudWorkspaceMock).toHaveBeenCalledWith(''));
        expect(screen.queryByTestId('task-cloud-overview-error')).toBeNull();
        await waitFor(() => {
            expect(screen.getByTestId('task-cloud-overview-selected').textContent).toContain('工作区 2');
        });
    });

    it('ignores a second overview new click while create is in flight', async () => {
        let resolveCreate: (value: { id: string; name: string }) => void = () => {};
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 10,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '工作区 1' }],
            deleted: [],
        });
        createCloudWorkspaceMock.mockImplementation(() => new Promise(resolve => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        const createNew = await screen.findByTestId('task-cloud-overview-new');
        fireEvent.click(createNew);
        fireEvent.click(createNew);
        expect(createCloudWorkspaceMock).toHaveBeenCalledTimes(1);
        await waitFor(() => {
            expect(createNew.textContent).toContain('正在创建');
        });
        await act(async () => {
            resolveCreate({ id: 'cws_b', name: '工作区 2' });
        });
        await waitFor(() => {
            expect(screen.getByTestId('task-cloud-overview-selected').textContent).toContain('工作区 2');
        });
        expect(screen.getByTestId('task-cloud-overview-new').textContent).toContain('新建云端工作区');
    });

    it('closes the cloud overview with Escape and does not stack it on the create dialog', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-dialog')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('task-cloud-overview-dialog')).toBeNull();

        openCreateDialog();
        expect(await screen.findByRole('dialog', { name: '创建任务' })).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(screen.queryByRole('dialog', { name: '创建任务' })).toBeNull();
    });

    it('downloads the whole cloud directory from the file manager header', async () => {
        __resetCloudAgentWorkspaceDownloadsForTests();
        __resetWorkspaceDirectoryCacheForTests();
        let resolveDownload: (value: string) => void = () => {};
        downloadCloudAgentWorkspaceMock.mockImplementationOnce(() => new Promise(resolve => {
            resolveDownload = resolve;
        }));
        render(
            <DialogProvider>
                <CloudAgentFilesDialog
                    lang="zh"
                    themeMode="light"
                    item={{ id: 'cloud_agent_1', name: '标书项目', kind: 'coding', status: 'running', updatedAt: '2026-11-29T00:00:00Z' }}
                    onClose={vi.fn()}
                />
            </DialogProvider>,
        );

        const download = screen.getByTestId('cloud-agent-files-download') as HTMLButtonElement;
        const refresh = screen.getByRole('button', { name: '刷新云端文件' });
        expect(download.textContent).toContain('下载');
        expect(download.compareDocumentPosition(refresh) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        fireEvent.click(download);
        expect(download.getAttribute('aria-busy')).toBe('true');
        expect(download.textContent).toContain('下载中');
        expect(download.disabled).toBe(true);
        fireEvent.click(download);
        expect(downloadCloudAgentWorkspaceMock).toHaveBeenCalledTimes(1);
        expect(downloadCloudAgentWorkspaceMock).toHaveBeenCalledWith('cloud_agent_1', '标书项目');

        await act(async () => {
            resolveDownload('C:/Users/me/Downloads/标书项目.tar.gz');
        });
        await waitFor(() => expect(download.disabled).toBe(false));
        expect(screen.getByTestId('cloud-agent-files-download-notice').textContent).toContain('已保存到 C:/Users/me/Downloads/标书项目.tar.gz');

        downloadCloudAgentWorkspaceMock.mockRejectedValueOnce(new Error('云端打包失败'));
        fireEvent.click(download);
        expect((await screen.findByTestId('cloud-agent-files-download-error')).textContent).toContain('云端打包失败');
        expect(screen.queryByTestId('cloud-agent-files-download-notice')).toBeNull();
    });

    it('shows a pack started from the file tree as already downloading', async () => {
        __resetCloudAgentWorkspaceDownloadsForTests();
        let resolveDownload: (value: string) => void = () => {};
        downloadCloudAgentWorkspaceMock.mockImplementation(() => new Promise(resolve => {
            resolveDownload = resolve;
        }));
        void downloadCloudAgentProjectWorkspace('cloud-agent:cloud_agent_1', '标书项目');
        render(
            <DialogProvider>
                <CloudAgentFilesDialog
                    lang="zh"
                    themeMode="light"
                    item={{ id: 'cloud_agent_1', name: '标书项目', kind: 'coding', status: 'running', updatedAt: '2026-11-29T00:00:00Z' }}
                    onClose={vi.fn()}
                />
            </DialogProvider>,
        );
        const download = screen.getByTestId('cloud-agent-files-download') as HTMLButtonElement;
        expect(download.disabled).toBe(true);
        expect(download.textContent).toContain('下载中');
        fireEvent.click(download);
        expect(downloadCloudAgentWorkspaceMock).toHaveBeenCalledTimes(1);
        await act(async () => {
            resolveDownload('C:/Users/me/Downloads/标书项目.tar.gz');
        });
        expect((await screen.findByTestId('cloud-agent-files-download-notice')).textContent).toContain('已保存到 C:/Users/me/Downloads/标书项目.tar.gz');
        expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
        expect(download.disabled).toBe(false);
    });

    it('packs a cloud task once from the context menu and keeps a single .tar.gz name', async () => {
        __resetCloudAgentWorkspaceDownloadsForTests();
        let resolveDownload: (value: string) => void = () => {};
        downloadCloudAgentWorkspaceMock.mockImplementation(() => new Promise(resolve => {
            resolveDownload = resolve;
        }));
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: [{
                            id: 'cag_1',
                            name: 'notes.tar.gz',
                            kind: 'coding',
                            status: 'idle',
                            updated_at: '2026-11-23T12:00:00Z',
                        }],
                        enabled: true,
                    }),
                },
            },
        };
        renderTaskManagement({ lang: 'en', tasks: [] });
        fireEvent.click(await screen.findByTestId('task-machine-tab-cloud'));
        const row = await screen.findByTestId('cloud-agent-task-row');
        fireEvent.contextMenu(row.querySelector('.sidebar-task-row') as HTMLElement);
        fireEvent.click(await screen.findByTestId('cloud-agent-context-download'));
        await waitFor(() => expect(downloadCloudAgentWorkspaceMock).toHaveBeenCalledWith('cag_1', 'notes'));
        fireEvent.contextMenu(row.querySelector('.sidebar-task-row') as HTMLElement);
        fireEvent.click(await screen.findByTestId('cloud-agent-context-download'));
        expect(downloadCloudAgentWorkspaceMock).toHaveBeenCalledTimes(1);
        await act(async () => {
            resolveDownload('D:/out/notes.tar.gz');
        });
        expect((await screen.findByTestId('task-list-notice')).textContent).toContain('Saved to D:/out/notes.tar.gz');
    });

    it('opens a cloud workspace file manager and deletes a file from the context menu', async () => {
        __resetWorkspaceDirectoryCacheForTests();
        const cachePath = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_b';
        syncCloudWorkspaceFilesMock.mockResolvedValue({ local_path: cachePath });
        getCodingWorkbenchDirectoryMock.mockResolvedValue({
            root: cachePath,
            entries: [{ name: 'notes.md', path: 'notes.md', is_dir: false }],
        });
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_b', name: '云端工作区测试1' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(syncCloudWorkspaceFilesMock).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('task-cloud-overview-files'));
        await waitFor(() => expect(syncCloudWorkspaceFilesMock).toHaveBeenCalledWith('cws_b'));
        const files = await screen.findByTestId('task-cloud-overview-files-dialog');
        expect(within(files).getByRole('heading', { name: '云端工作区测试1' })).toBeTruthy();
        const file = await within(files).findByText('notes.md');
        expect(within(files).queryByTestId('code-preview-workspace-header')).toBeNull();
        const synced = syncCloudWorkspaceFilesMock.mock.calls.length;
        let releaseSync: (value: { local_path: string }) => void = () => {};
        syncCloudWorkspaceFilesMock.mockImplementationOnce(() => new Promise(resolve => {
            releaseSync = resolve;
        }));
        const listed = getCodingWorkbenchDirectoryMock.mock.calls.length;
        fireEvent.click(within(files).getByRole('button', { name: '刷新云端文件' }));
        await waitFor(() => expect(syncCloudWorkspaceFilesMock.mock.calls.length).toBeGreaterThan(synced));
        expect(getCodingWorkbenchDirectoryMock.mock.calls.length).toBe(listed);
        await act(async () => {
            releaseSync({ local_path: cachePath });
        });
        await waitFor(() => expect(getCodingWorkbenchDirectoryMock.mock.calls.length).toBeGreaterThan(listed));
        syncCloudWorkspaceFilesMock.mockRejectedValueOnce(new Error('hub down'));
        fireEvent.click(within(files).getByRole('button', { name: '刷新云端文件' }));
        expect((await within(files).findByTestId('task-cloud-overview-files-refresh-error')).textContent).toContain('hub down');
        expect(within(files).getByText('notes.md')).toBeTruthy();
        fireEvent.click(file);
        expect(file.closest('button')?.getAttribute('data-selected')).toBe('true');
        const backdrop = screen.getByTestId('task-cloud-overview-files-dialog');
        fireEvent.mouseDown(backdrop);
        fireEvent.mouseEnter(backdrop.querySelector('.mc-cloud-files') as HTMLElement);
        fireEvent.click(backdrop);
        expect(screen.getByTestId('task-cloud-overview-files-dialog')).toBeTruthy();
        fireEvent.contextMenu(file, { clientX: 40, clientY: 40 });
        expect(screen.getByTestId('code-preview-workspace-context-menu')).toBeTruthy();
        fireEvent.mouseDown(file);
        expect(screen.queryByTestId('code-preview-workspace-context-menu')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-files-dialog')).toBeTruthy();
        fireEvent.contextMenu(file, { clientX: 40, clientY: 40 });
        const menu = await screen.findByTestId('code-preview-workspace-context-menu');
        expect(within(menu).queryByTestId('code-preview-workspace-context-preview')).toBeNull();
        expect(within(menu).getByTestId('code-preview-workspace-context-delete').textContent).toBe('删除');
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('code-preview-workspace-context-menu')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-files-dialog')).toBeTruthy();

        fireEvent.contextMenu(file, { clientX: 40, clientY: 40 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        expect(await screen.findByTestId('code-preview-workspace-properties')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('code-preview-workspace-properties')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-files-dialog')).toBeTruthy();

        fireEvent.contextMenu(file, { clientX: 40, clientY: 40 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        const confirm = await screen.findByRole('dialog', { name: '删除文件' });
        fireEvent.click(within(confirm).getByRole('button', { name: '删除' }));
        await waitFor(() => expect(deleteCodingWorkbenchEntryMock).toHaveBeenCalledWith(cachePath, 'notes.md'));
        await waitFor(() => expect(within(files).queryByText('notes.md')).toBeNull());

        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('task-cloud-overview-files-dialog')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('task-cloud-overview-dialog')).toBeNull();
    });

    it('keeps the cloud overview open when viewing files fails', async () => {
        syncCloudWorkspaceFilesMock.mockRejectedValue(new Error('hub down'));
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_b', name: '云端工作区测试1' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(screen.getByTestId('task-cloud-overview-files'));
        const error = await screen.findByTestId('task-cloud-overview-files-error');
        expect(error.textContent).toContain('hub down');
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('task-cloud-overview-files-dialog')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
    });

    it('cancels an open rename or delete prompt with Escape before closing the overview', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_b', name: '空白工作区' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        const dialog = await screen.findByTestId('task-cloud-overview-dialog');
        fireEvent.click(screen.getByTestId('task-cloud-overview-rename'));
        expect(within(dialog).getByRole('button', { name: '保存' })).toBeTruthy();
        const nameInput = within(dialog).getByRole('textbox', { name: '工作区名称' });
        fireEvent.keyDown(nameInput, { key: 'Enter', isComposing: true, keyCode: 229 });
        expect(renameCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(within(dialog).getByRole('button', { name: '保存' })).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape', isComposing: true, keyCode: 229 });
        expect(within(dialog).getByRole('button', { name: '保存' })).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(within(dialog).queryByRole('button', { name: '保存' })).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-rename')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-cloud-overview-blank-delete'));
        expect(screen.getByTestId('task-cloud-overview-blank-delete-confirm')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-overview-blank-delete'));
        expect(screen.queryByTestId('task-cloud-overview-blank-delete-confirm')).toBeNull();
        fireEvent.click(screen.getByTestId('task-cloud-overview-blank-delete'));
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('task-cloud-overview-blank-delete-confirm')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('task-cloud-overview-dialog')).toBeNull();
    });

    it('shows Hub-down and lease state on overview rows', async () => {
        cloudWorkspaceEntitlementMock
            .mockResolvedValueOnce({
                enabled: true,
                quota: 5,
                used: 1,
                workspaces: [{
                    id: 'cws_busy',
                    name: '占用中',
                    lease_in_use: true,
                    lease_holder: 'other-pc',
                    reconcile_required: true,
                    reconcile_reason: 'watch queue overflow',
                }],
                deleted: [],
            })
            .mockRejectedValueOnce(new Error('hub down'));
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-blank')).toBeTruthy();
        expect(screen.getAllByTestId('task-cloud-workspace-lease')[0].textContent).toContain('占用中（其他设备');
        expect(screen.getAllByTestId('task-cloud-workspace-reconcile')[0].textContent).toContain('完整扫描');
        expect(await screen.findByTestId('task-cloud-overview-hub-banner')).toBeTruthy();
    });

    it('keeps the overview open when a linked task cannot switch yet', async () => {
        const resumeTask = vi.fn();
        const onTaskSwitchBlocked = vi.fn();
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        renderTaskManagement({
            lang: 'zh',
            assistantReady: false,
            onTaskSwitchBlocked,
            resumeTask,
            tasks: [{
                ...baseProject,
                name: '跨设备任务',
                tags: ['task_management', 'cloud_workspace:cws_a'],
            }],
        });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        fireEvent.click(await screen.findByTestId('task-cloud-overview-bound'));
        expect(screen.getByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect(resumeTask).not.toHaveBeenCalled();
        expect(onTaskSwitchBlocked).not.toHaveBeenCalled();
    });

    it('still refreshes restored tasks if the overview or create dialog opens first', async () => {
        let resolveRestore: (value: unknown[]) => void = () => {};
        restoreCloudWorkspaceTasksMock.mockImplementation(() => new Promise(resolve => {
            resolveRestore = resolve;
        }));
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        const refreshTasks = vi.fn();
        renderTaskManagement({ lang: 'zh', refreshTasks, tasks: [] });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-syncing')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-cloud-overview-close'));
        openCreateDialog();

        expect(refreshTasks).not.toHaveBeenCalled();
        resolveRestore([]);
        await waitFor(() => expect(refreshTasks).toHaveBeenCalled());
    });

    it('does not create a cloud task from a blank workspace while restore is still syncing', async () => {
        let resolveRestore: (value: unknown[]) => void = () => {};
        restoreCloudWorkspaceTasksMock.mockImplementation(() => new Promise(resolve => {
            resolveRestore = resolve;
        }));
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh', tasks: [] });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        const blank = await screen.findByTestId('task-cloud-overview-blank') as HTMLButtonElement;
        const createNew = screen.getByTestId('task-cloud-overview-new') as HTMLButtonElement;
        expect(blank.disabled).toBe(false);
        expect(createNew.disabled).toBe(true);
        fireEvent.click(blank);
        fireEvent.click(createNew);
        expect(screen.queryByRole('dialog', { name: '创建云端工作区任务' })).toBeNull();

        resolveRestore([]);
        await waitFor(() => {
            expect((screen.getByTestId('task-cloud-overview-blank') as HTMLButtonElement).disabled).toBe(false);
        });
    });

    it('keeps blank workspaces disabled until restored tasks land in the list', async () => {
        restoreCloudWorkspaceTasksMock.mockResolvedValue([{
            name: '跨设备任务',
            project_path: 'D:/cloud/cws_a',
            tags: ['task_management', 'cloud_workspace:cws_a'],
        }]);
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        const rendered = renderTaskManagement({ lang: 'zh', tasks: [] });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-syncing')).toBeTruthy();
        expect((screen.getByTestId('task-cloud-overview-blank') as HTMLButtonElement).disabled).toBe(false);

        rendered.rerender(
            <SidebarTaskManagement
                lang="zh"
                tasks={[{
                    ...baseProject,
                    name: '跨设备任务',
                    project_path: 'D:/cloud/cws_a',
                    tags: ['task_management', 'cloud_workspace:cws_a'],
                }]}
                renamingTaskPath={null}
                setRenamingTaskPath={rendered.setRenamingTaskPath}
                renameValue=""
                setRenameValue={rendered.setRenameValue}
                resumeTask={rendered.resumeTask}
                createTask={rendered.createTask}
                refreshTasks={rendered.refreshTasks}
                taskContextMenu={null}
                setTaskContextMenu={rendered.setTaskContextMenu}
                renameTask={rendered.renameTask}
                pinTask={rendered.pinTask}
                hideTask={rendered.hideTask}
            />,
        );

        await waitFor(() => {
            expect(screen.queryByTestId('task-cloud-overview-syncing')).toBeNull();
        });
        expect(screen.getByTestId('task-cloud-overview-bound')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-overview-blank')).toBeNull();
    });

    it('waits for restored tasks even when Hub returns PascalCase task rows', async () => {
        restoreCloudWorkspaceTasksMock.mockResolvedValue([{
            Name: '跨设备任务',
            ProjectPath: 'D:/cloud/cws_a',
            WorkingDir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_a',
            Tags: ['task_management', 'cloud_workspace:cws_a'],
        }]);
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh', tasks: [] });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        await waitFor(() => expect(restoreCloudWorkspaceTasksMock).toHaveBeenCalled());
        await act(async () => {
            await Promise.resolve();
        });
        expect(screen.getByTestId('task-cloud-overview-syncing')).toBeTruthy();
        expect((screen.getByTestId('task-cloud-overview-blank') as HTMLButtonElement).disabled).toBe(false);
    });

    it('keeps the theme toggle after the cloud workspace button when the grant is off', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: false, reason: 'not_granted' });
        renderTaskManagement({ lang: 'zh' });

        const driveButton = screen.getByTestId('task-cloud-drive');
        const cloudButton = await screen.findByTestId('task-cloud-overview');
        const themeButton = screen.getByTestId('sidebar-theme-toggle');
        expect(driveButton.compareDocumentPosition(cloudButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(cloudButton.compareDocumentPosition(themeButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        fireEvent.click(cloudButton);
        expect(await screen.findByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect((await screen.findByTestId('task-cloud-overview-denied')).textContent).toContain('尚未向你开放云端工作区');
        const createNew = screen.getByTestId('task-cloud-overview-new') as HTMLButtonElement;
        expect(createNew.disabled).toBe(true);
        expect(createNew.getAttribute('title')).toContain('尚未向你开放云端工作区');
    });

    it('does not say the workspace list is empty while access is still loading', async () => {
        let resolveEntitlement: (value: unknown) => void = () => {};
        cloudWorkspaceEntitlementMock.mockImplementation(() => new Promise(resolve => {
            resolveEntitlement = resolve;
        }));
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(screen.getByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-checking')).toBeTruthy();
        expect(screen.queryByText('暂无云端工作区。')).toBeNull();
        expect(screen.queryByText('选择一个工作区进行管理。')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-selected').textContent).toContain('正在检查云端工作区权限');
        expect(screen.queryByTestId('task-cloud-overview-summary')).toBeNull();
        expect((screen.getByTestId('task-cloud-overview-new') as HTMLButtonElement).disabled).toBe(true);

        resolveEntitlement({ enabled: true, quota: 5, used: 0, workspaces: [], deleted: [] });
        expect(await screen.findByText('暂无云端工作区。')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-overview-checking')).toBeNull();
        expect(screen.getByTestId('task-cloud-overview-selected').textContent).toContain('选择一个工作区进行管理。');
        await waitFor(() => expect((screen.getByTestId('task-cloud-overview-new') as HTMLButtonElement).disabled).toBe(false));
    });

    it('keeps the overview open and explains a revoked grant', async () => {
        cloudWorkspaceEntitlementMock
            .mockResolvedValueOnce({
                enabled: true,
                quota: 5,
                used: 1,
                workspaces: [{ id: 'cws_a', name: '标书项目' }],
                deleted: [],
            })
            .mockResolvedValueOnce({ enabled: false, reason: 'not_granted' });
        renderTaskManagement({ lang: 'zh' });

        fireEvent.click(await screen.findByTestId('task-cloud-overview'));
        expect(await screen.findByTestId('task-cloud-overview-dialog')).toBeTruthy();
        expect((await screen.findByTestId('task-cloud-overview-denied')).textContent).toContain('尚未向你开放云端工作区');
        expect(screen.getByTestId('task-cloud-overview')).toBeTruthy();
    });

    it('explains an unbound machine instead of a generic grant denial', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({ enabled: false, reason: 'machine_unbound' });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();
        await waitFor(() => {
            expect(screen.getByTestId('task-cloud-workspace-denied').textContent).toContain('尚未绑定 Hub 用户');
        });
        expect((screen.getByTestId('task-workspace-kind-cloud') as HTMLButtonElement).disabled).toBe(true);
    });

    it('shows a non-blocking Hub-down banner and keeps cloud type visible but disabled', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: false,
            hub_unavailable: true,
            banner: 'Hub 不可用，云端工作区暂不可用',
        });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();

        expect(screen.getByRole('dialog', { name: '创建任务' })).toBeTruthy();
        expect((await screen.findByTestId('task-cloud-workspace-hub-banner')).textContent).toBe('Hub 不可用，云端工作区暂不可用');
        expect((await screen.findByTestId('task-workspace-kind-cloud') as HTMLButtonElement).disabled).toBe(true);
        expect(screen.queryByTestId('task-cloud-workspace-list')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-create')).toBeNull();
        expect(document.getElementById('task-working-directory')).toBeTruthy();
    });

    it('shows local/cloud workspace controls when entitlement is granted', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{
                id: 'cws_a',
                name: '标书项目',
                used_bytes: 2048,
                retained_bytes: 4096,
                updated_at: '2026-08-28T10:00:00Z',
                lease_in_use: true,
                lease_holder: 'other-pc',
            }],
            deleted: [],
        });
        const createTask = vi.fn();
        renderTaskManagement({ lang: 'zh', createTask });

        openCreateDialog();
        expect(await screen.findByTestId('task-workspace-kind')).toBeTruthy();
        expect(screen.getByTestId('task-workspace-kind-local')).toBeTruthy();
        expect(screen.getByTestId('task-workspace-kind-cloud')).toBeTruthy();
        expect(document.getElementById('task-working-directory')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-workspace-list')).toBeNull();

        fireEvent.click(screen.getByTestId('task-workspace-kind-cloud'));
        expect(await screen.findByTestId('task-cloud-workspace-list')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-workspace-create')).toBeTruthy();
        expect(document.getElementById('task-working-directory')).toBeNull();
        expect(screen.getByText('标书项目')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-workspace-row').textContent).toContain('4.0 KB');
        expect(screen.getByTestId('task-cloud-workspace-lease').textContent).toContain('占用中（其他设备');
        expect((screen.getByRole('button', { name: '创建并打开' }) as HTMLButtonElement).disabled).toBe(false);

        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_a');
        });
    });

    it('treats cloud workspace as its own type and does not keep local coding mode', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        const createTask = vi.fn();
        renderTaskManagement({ lang: 'zh', createTask });

        openCreateDialog();
        fireEvent.click(document.getElementById('task-management-coding-mode')!);
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(screen.getByTestId('task-workspace-kind-cloud').getAttribute('aria-pressed')).toBe('true');
        expect(document.getElementById('task-management-coding-mode')?.getAttribute('aria-pressed')).toBe('false');
        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_a');
        });
        expect(createTask.mock.calls[0][2]).toBeUndefined();
    });

    it('auto-selects a free cloud workspace ahead of one occupied on another device', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 2,
            workspaces: [
                { id: 'cws_busy', name: '占用中', lease_in_use: true, lease_holder: 'other-pc' },
                { id: 'cws_free', name: '空闲' },
            ],
            deleted: [],
        });
        const createTask = vi.fn();
        renderTaskManagement({ lang: 'zh', createTask });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_free');
        });
    });

    it('prefers an unbound cloud workspace; Open existing reopens the bound task', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 2,
            workspaces: [
                { id: 'cws_bound', name: '已绑定' },
                { id: 'cws_free', name: '空闲工作区' },
            ],
            deleted: [],
        });
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({
            lang: 'zh',
            createTask,
            tasks: [{
                ...baseProject,
                tags: ['task_management', 'cloud_workspace:cws_bound'],
            }],
        });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        const workspaceList = await screen.findByTestId('task-cloud-workspace-list');
        expect(within(workspaceList).getByText('空闲工作区')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-workspace-bound').textContent).toContain('已有任务');

        fireEvent.click(within(workspaceList).getByText('已绑定'));
        expect(screen.getByRole('button', { name: '打开现有任务' })).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: '打开现有任务' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_bound');
        });
        expect(createCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(screen.queryByRole('button', { name: '打开现有任务' })).toBeNull();
        expect(await screen.findByTestId('task-list-notice')).toBeTruthy();
        expect(screen.getByTestId('task-list-notice').textContent).toContain('现有任务');
    });

    it('Create & open on a bound workspace provisions a new Hub workspace and opens a new panel', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_bound', name: '工作区 1' }],
            deleted: [],
        });
        provisionCloudWorkspaceTaskMock.mockResolvedValue({
            operation_id: 'op-1',
            workspace_id: 'cws_new',
            cloud_task_id: 'ct-new',
            state: 'provisioning',
        });
        completeCloudWorkspaceTaskProvisionMock.mockResolvedValue({
            operation_id: 'op-1',
            workspace_id: 'cws_new',
            cloud_task_id: 'ct-new',
            state: 'active',
        });
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({
            lang: 'zh',
            createTask,
            tasks: [{
                ...baseProject,
                name: '云端工作区任务1',
                tags: ['task_management', 'cloud_workspace:cws_bound'],
                project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_bound',
                working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_bound',
            }],
        });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(within(await screen.findByTestId('task-cloud-workspace-list')).getByText('工作区 1')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-workspace-bound').textContent).toContain('新面板');
        expect(screen.getByRole('button', { name: '打开现有任务' })).toBeTruthy();
        expect((screen.getByRole('button', { name: '创建并打开' }) as HTMLButtonElement).disabled).toBe(false);

        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => {
            expect(provisionCloudWorkspaceTaskMock).toHaveBeenCalledWith('新建云端工作区任务', '', '', '');
        });
        expect(completeCloudWorkspaceTaskProvisionMock).toHaveBeenCalledWith('op-1');
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_new');
        });
        expect(screen.queryByTestId('task-list-notice')).toBeNull();
        expect(screen.queryByRole('button', { name: '创建并打开' })).toBeNull();
    });

    it('releases a workspace provisioned for a bound create if opening fails', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_bound', name: '工作区 1' }],
            deleted: [],
        });
        provisionCloudWorkspaceTaskMock.mockResolvedValue({
            operation_id: 'op-1',
            workspace_id: 'cws_new',
            cloud_task_id: 'ct-new',
            state: 'provisioning',
        });
        abortCloudWorkspaceTaskProvisionMock.mockResolvedValue({
            operation_id: 'op-1',
            workspace_id: 'cws_new',
            cloud_task_id: 'ct-new',
            state: 'aborted',
        });
        const createTask = vi.fn().mockRejectedValue(new Error('prepare failed'));
        renderTaskManagement({
            lang: 'zh',
            createTask,
            tasks: [{
                ...baseProject,
                name: '云端工作区任务1',
                tags: ['task_management', 'cloud_workspace:cws_bound'],
            }],
        });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => expect(provisionCloudWorkspaceTaskMock).toHaveBeenCalledWith('新建云端工作区任务', '', '', ''));
        await waitFor(() => expect(abortCloudWorkspaceTaskProvisionMock).toHaveBeenCalledWith('op-1', 'prepare failed'));
        expect(await screen.findByTestId('create-task-error')).toBeTruthy();
        const activeRows = screen.queryAllByTestId('task-cloud-workspace-row');
        expect(activeRows.some(row => row.textContent?.includes('工作区 2'))).toBe(false);
    });

    it('treats a cloud cache path as bound even when tags are missing', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_bound', name: '工作区 1' }],
            deleted: [],
        });
        provisionCloudWorkspaceTaskMock.mockResolvedValue({
            operation_id: 'op-1',
            workspace_id: 'cws_new',
            cloud_task_id: 'ct-new',
            state: 'provisioning',
        });
        completeCloudWorkspaceTaskProvisionMock.mockResolvedValue({
            operation_id: 'op-1',
            workspace_id: 'cws_new',
            cloud_task_id: 'ct-new',
            state: 'active',
        });
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({
            lang: 'zh',
            createTask,
            tasks: [{
                ...baseProject,
                name: '云端工作区任务1',
                project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_bound',
            }],
        });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(await screen.findByTestId('task-cloud-workspace-bound')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_new');
        });
        expect(provisionCloudWorkspaceTaskMock).toHaveBeenCalledWith('新建云端工作区任务', '', '', '');
        expect(completeCloudWorkspaceTaskProvisionMock).toHaveBeenCalledWith('op-1');
        expect(screen.queryByTestId('task-list-notice')).toBeNull();
    });

    it('disables Create & open on a bound workspace when quota is full', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 1,
            used: 1,
            workspaces: [{ id: 'cws_bound', name: '工作区 1' }],
            deleted: [],
        });
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({
            lang: 'zh',
            createTask,
            tasks: [{
                ...baseProject,
                tags: ['cloud_workspace:cws_bound'],
            }],
        });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(await screen.findByRole('button', { name: '打开现有任务' })).toBeTruthy();
        expect((screen.getByRole('button', { name: '创建并打开' }) as HTMLButtonElement).disabled).toBe(true);
        fireEvent.click(screen.getByRole('button', { name: '打开现有任务' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_bound');
        });
        expect(createCloudWorkspaceMock).not.toHaveBeenCalled();
    });

    it('shows sidebar progress while a cloud workspace task is being opened', async () => {
        let resolveCreate: () => void = () => {};
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        const createTask = vi.fn(() => new Promise<void>((resolve) => {
            resolveCreate = resolve;
        }));
        renderTaskManagement({ lang: 'zh', createTask });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        fireEvent.click(await screen.findByRole('button', { name: '创建并打开' }));
        expect(await screen.findByTestId('task-autocreate-progress')).toBeTruthy();
        expect(screen.getByTestId('task-autocreate-progress').textContent).toContain('正在打开云端工作区');
        expect(screen.queryByRole('button', { name: '创建并打开' })).toBeNull();

        await act(async () => {
            resolveCreate();
        });
        await waitFor(() => expect(screen.queryByTestId('task-autocreate-progress')).toBeNull());
    });

    it('keeps a just-created cloud workspace if a stale entitlement fetch returns later', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        createCloudWorkspaceMock.mockResolvedValue({ id: 'cws_new', name: '工作区 2' });
        const createTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ lang: 'zh', createTask });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(await screen.findByText('标书项目')).toBeTruthy();

        let resolveStale: (value: unknown) => void = () => {};
        cloudWorkspaceEntitlementMock.mockImplementation(() => new Promise(resolve => {
            resolveStale = resolve;
        }));
        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        fireEvent.click(screen.getByTestId('task-cloud-workspace-create'));
        expect(await screen.findByText('工作区 2')).toBeTruthy();

        await act(async () => {
            resolveStale({
                enabled: true,
                quota: 5,
                used: 1,
                workspaces: [{ id: 'cws_a', name: '标书项目' }],
                deleted: [],
            });
        });
        expect(screen.getByText('工作区 2')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: '创建并打开' }));
        await waitFor(() => {
            expect(createTask).toHaveBeenCalledWith('新建云端工作区任务', undefined, undefined, undefined, 'cws_new');
        });
    });

    it('shows cloud workspace controls when Wails returns PascalCase entitlement fields', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            Enabled: true,
            Quota: 5,
            Used: 1,
            Workspaces: [{
                ID: 'cws_a',
                Name: '标书项目',
                UsedBytes: 2048,
                UpdatedAt: '2026-08-28T10:00:00Z',
                LeaseInUse: true,
                LeaseHolder: 'other-pc',
            }],
            Deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();
        expect(await screen.findByTestId('task-workspace-kind')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-workspace-kind-cloud'));
        expect(await screen.findByTestId('task-cloud-workspace-list')).toBeTruthy();
        expect(screen.getByText('标书项目')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-workspace-lease').textContent).toContain('占用中（其他设备');
    });

    it('maps Hub nested lease onto the occupied badge', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{
                id: 'cws_a',
                name: '标书项目',
                used_bytes: 2048,
                updated_at: '2026-08-28T10:00:00Z',
                lease: { held: true, machine_id: 'm-other', machine_name: 'other-pc', is_self: false },
            }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect((await screen.findByTestId('task-cloud-workspace-lease')).textContent).toContain('占用中（其他设备：other-pc）');
    });

    it('keeps the cloud type visible for remote coding but does not open a cloud workspace', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目' }],
            deleted: [],
        });
        const createTask = vi.fn();
        renderTaskManagement({ createTask });

        openCreateDialog();
        expect(await screen.findByTestId('task-workspace-kind-cloud')).toBeTruthy();
        fireEvent.click(document.getElementById('task-management-remote-coding-mode')!);

        expect((screen.getByTestId('task-workspace-kind-cloud') as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId('task-workspace-kind-cloud').getAttribute('aria-pressed')).toBe('false');
        expect(screen.queryByTestId('task-cloud-workspace-list')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-create')).toBeNull();
        expect(screen.getByTestId('remote-coding-fields')).toBeTruthy();
        expect(createCloudWorkspaceMock).not.toHaveBeenCalled();

        fireEvent.change(screen.getByLabelText('Host / domain'), { target: { value: '10.0.0.8' } });
        fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'ubuntu' } });
        fireEvent.change(screen.getByLabelText('Password'), { target: { value: 's3cret' } });
        fireEvent.change(screen.getByLabelText('Remote work directory'), { target: { value: '/home/ubuntu/app' } });
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        expect(createTask).toHaveBeenCalledWith('New remote coding task', undefined, 'remote_coding_dev', {
            host: '10.0.0.8',
            port: 22,
            user: 'ubuntu',
            password: 's3cret',
            workDir: '/home/ubuntu/app',
        });
        expect(createTask.mock.calls[0].length).toBe(4);
    });

    it('restores cloud workspace tasks into the list after entitlement loads', async () => {
        const refreshTasks = vi.fn();
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_a', name: '标书项目', task_name: '跨设备任务', task_mode: 'coding_dev' }],
            deleted: [],
        });
        restoreCloudWorkspaceTasksMock.mockResolvedValue([{
            project_path: 'C:/Users/me/.maclaw/data/tasks/cloud-1',
            name: '跨设备任务',
            tags: ['task_management', 'cloud_workspace:cws_a', 'coding_dev'],
        }]);
        renderTaskManagement({ lang: 'zh', refreshTasks });

        await waitFor(() => {
            expect(restoreCloudWorkspaceTasksMock).toHaveBeenCalled();
        });
        await waitFor(() => {
            expect(refreshTasks).toHaveBeenCalled();
        });
    });

    it('disables new cloud workspace when quota is reached', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 1,
            used: 1,
            workspaces: [{ id: 'cws_full', name: '已占用' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        const createBtn = await screen.findByTestId('task-cloud-workspace-create') as HTMLButtonElement;
        expect(createBtn.disabled).toBe(true);
        expect(createBtn.title).toContain('配额');
        fireEvent.click(createBtn);
        expect(createCloudWorkspaceMock).not.toHaveBeenCalled();
    });

    it('treats the workspace list length as used when Hub omits used', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 1,
            workspaces: [{ id: 'cws_full', name: '已占用' }],
            deleted: [],
        });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        const createBtn = await screen.findByTestId('task-cloud-workspace-create') as HTMLButtonElement;
        expect(createBtn.disabled).toBe(true);
        expect(createBtn.title).toContain('配额');
    });

    it('keeps restore and force-delete out of the create-task cloud picker', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 1,
            workspaces: [{ id: 'cws_live', name: '进行中' }],
            deleted: [{
                id: 'cws_dead',
                name: '旧项目',
                deleted_at: '2026-08-27T10:00:00Z',
                purge_after: '2026-09-03T10:00:00Z',
            }],
        });
        renderTaskManagement({ lang: 'zh' });

        openCreateDialog();
        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(await screen.findByTestId('task-cloud-workspace-list')).toBeTruthy();
        expect(screen.getByTestId('task-cloud-workspace-row').textContent).toContain('进行中');
        expect(screen.getByTestId('task-cloud-workspace-create')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-workspace-deleted')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-restore')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-force-delete')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-rename')).toBeNull();
        expect(screen.queryByTestId('task-cloud-workspace-delete')).toBeNull();
    });
});

describe('cloud sync progress indicator', () => {
    // Disable every internal cloud-sync trigger so the indicator is driven
    // solely by the cloudTasksLoading prop from App's assistant-ready path.
    const cloudSyncOffProps = {
        showCloudWorkspaceManagement: false,
        showCloudWorkspaceCreation: false,
    } as const;

    it('shows the indicator while cloud tasks load, without hiding local tasks', () => {
        renderTaskManagement({ ...cloudSyncOffProps, cloudTasksLoading: true });
        expect(screen.getByTestId('task-cloud-sync-progress')).toBeTruthy();
        expect(screen.queryByTestId('task-list-loading')).toBeNull();
        // Local rows stay visible while the cloud sync runs.
        expect(screen.getByText('Build dashboard')).toBeTruthy();
    });

    it('hides the indicator when no cloud sync is in flight', () => {
        renderTaskManagement({ ...cloudSyncOffProps, cloudTasksLoading: false });
        expect(screen.queryByTestId('task-cloud-sync-progress')).toBeNull();
    });

    it('merges local load and cloud sync into a single progress bar at startup', () => {
        renderTaskManagement({
            ...cloudSyncOffProps,
            tasks: [],
            tasksLoading: true,
            cloudTasksLoading: true,
        });
        expect(screen.getByTestId('task-list-loading')).toBeTruthy();
        expect(screen.getByText('Loading tasks…')).toBeTruthy();
        expect(screen.queryByTestId('task-cloud-sync-progress')).toBeNull();
        expect(screen.queryByText('Syncing cloud tasks…')).toBeNull();
        expect(screen.queryByText('No tasks')).toBeNull();
        expect(screen.queryByTestId('sidebar-default-task-row')).toBeNull();
        expect(screen.getAllByRole('status').filter(el => {
            const id = el.getAttribute('data-testid');
            return id === 'task-list-loading' || id === 'task-cloud-sync-progress';
        })).toHaveLength(1);
    });

    it('keeps one bar and switches to cloud-sync copy after local rows arrive', () => {
        const view = renderTaskManagement({
            ...cloudSyncOffProps,
            tasks: [],
            tasksLoading: true,
            cloudTasksLoading: true,
        });
        expect(screen.getByTestId('task-list-loading')).toBeTruthy();
        view.rerenderWith({ tasks: [baseProject], tasksLoading: false, cloudTasksLoading: true });
        expect(screen.queryByTestId('task-list-loading')).toBeNull();
        expect(screen.getByTestId('task-cloud-sync-progress')).toBeTruthy();
        expect(screen.getByText('Syncing cloud tasks…')).toBeTruthy();
        expect(screen.getByText('Build dashboard')).toBeTruthy();
    });

    it('hides the empty state while cloud sync can still fill an empty list', () => {
        renderTaskManagement({
            ...cloudSyncOffProps,
            tasks: [],
            tasksLoading: false,
            cloudTasksLoading: true,
        });
        expect(screen.getByTestId('task-cloud-sync-progress')).toBeTruthy();
        expect(screen.queryByText('No tasks')).toBeNull();
        expect(screen.queryByTestId('sidebar-default-task-row')).toBeNull();
    });

    it('still shows an empty-group message while cloud syncs other rows', () => {
        const runningTask = { ...baseProject, id: 'task-running', name: 'Running task', project_path: 'D:/work/tasks/running-task', active_workflow: { status: 'running' } };
        const doneTask = { ...baseProject, id: 'task-done', name: 'Done task', project_path: 'D:/work/tasks/done-task', has_output: true };
        const { rerenderWith } = renderTaskManagement({
            ...cloudSyncOffProps,
            tasks: [doneTask],
            tasksLoading: false,
            cloudTasksLoading: true,
        });
        // Select completed while it has a task; the sync swap then empties the
        // group, and the selected zero-count chip must stay (stranding rule).
        fireEvent.click(screen.getByTestId('task-filter-completed'));
        rerenderWith({ tasks: [runningTask] });
        expect(screen.getByTestId('task-cloud-sync-progress')).toBeTruthy();
        expect(screen.getByText('No tasks in this group')).toBeTruthy();
        expect(screen.queryByText('Running task')).toBeNull();
    });
});


describe('create dialog expert type picker', () => {
    const codeExpert = {
        id: 'expert-code-reviewer',
        name: 'Code Reviewer',
        description: 'Reviews code quality and style',
        icon: '🔍',
        system_prompt: '',
        tools: [],
        skills: [],
        builtin: false,
        created_at: '',
        updated_at: '',
    };
    const paperExpert = {
        id: 'expert-paper-writer',
        name: 'Paper Writer',
        description: 'Drafts academic paper sections',
        icon: '✍️',
        system_prompt: '',
        tools: [],
        skills: [],
        builtin: false,
        created_at: '',
        updated_at: '',
    };

    beforeEach(() => {
        listExpertsMock.mockResolvedValue(JSON.stringify([codeExpert, paperExpert]));
    });

    it('keeps the general expert default on the chat type and submits via createTask', async () => {
        const createTask = vi.fn().mockResolvedValue(undefined);
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask, onCreateExpertTask });

        openCreateDialog();
        expect(screen.getByTestId('task-expert-type')).toBeTruthy();
        expect(screen.getByTestId('task-expert-picker-toggle').textContent).toContain('General expert');
        // Working directory row stays visible without a concrete expert.
        expect(document.getElementById('task-working-directory')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));

        await waitFor(() => expect(createTask).toHaveBeenCalledWith('New task'));
        expect(onCreateExpertTask).not.toHaveBeenCalled();
    });

    it('filters the expert list, hides the working directory row, and submits via onCreateExpertTask', async () => {
        const createTask = vi.fn().mockResolvedValue(undefined);
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask, onCreateExpertTask });

        openCreateDialog();
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));

        const filter = await screen.findByTestId('task-expert-filter');
        fireEvent.change(filter, { target: { value: 'paper' } });

        expect(screen.queryByText('Code Reviewer')).toBeNull();
        const paperOption = await screen.findByText('Paper Writer');
        fireEvent.click(paperOption.closest('button')!);

        // Picker collapses and the working directory row is gone.
        expect(screen.queryByTestId('task-expert-picker')).toBeNull();
        expect(document.getElementById('task-working-directory')).toBeNull();
        expect(screen.getByTestId('task-expert-picker-toggle').textContent).toContain('Paper Writer');

        fireEvent.click(screen.getByRole('button', { name: 'Continue' }));

        await waitFor(() => expect(onCreateExpertTask).toHaveBeenCalledWith(expect.objectContaining({ id: 'expert-paper-writer' })));
        expect(createTask).not.toHaveBeenCalled();
    });

    it('clears a previously picked working folder once an expert is selected', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/selected-folder');
        const createTask = vi.fn().mockResolvedValue(undefined);
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask, onCreateExpertTask });

        openCreateDialog();
        fireEvent.click(screen.getByRole('button', { name: 'Choose working folder' }));
        await waitFor(() => expect(screen.getByText('D:/work/selected-folder')).toBeTruthy());

        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));
        fireEvent.click((await screen.findByText('Code Reviewer')).closest('button')!);
        // Working directory row is hidden and the stale folder is dropped.
        expect(document.getElementById('task-working-directory')).toBeNull();

        // Switching back to the general expert restores the row without the stale folder.
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));
        fireEvent.click(within(screen.getByTestId('task-expert-picker')).getByText('General expert'));
        expect(document.getElementById('task-working-directory')?.getAttribute('title')).toBe('Choose working folder');

        // Back to the expert; the ignored folder must not reach the create call.
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));
        fireEvent.click(within(screen.getByTestId('task-expert-picker')).getByText('Code Reviewer'));
        fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
        await waitFor(() => expect(onCreateExpertTask).toHaveBeenCalledWith(expect.objectContaining({ id: 'expert-code-reviewer' })));
        expect(createTask).not.toHaveBeenCalled();
    });

    it('merges installed managed-industry experts and skips catalog placeholders', async () => {
        listManagedIndustryExpertsMock.mockResolvedValue(JSON.stringify([
            { asset_id: 'asset-1', local_expert_id: 'managed-local-1', installed: true, name: 'Industry Paper Pro', description: 'Managed paper expert', icon: '🏭' },
            { asset_id: 'asset-2', local_expert_id: '', installed: false, name: 'Paid Expert', description: 'Purchase required', icon: '🔒', purchase_required: true },
        ]));
        const createTask = vi.fn().mockResolvedValue(undefined);
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask, onCreateExpertTask });

        openCreateDialog();
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));

        // Installed managed expert is selectable via its real local id…
        const managedOption = await screen.findByText('Industry Paper Pro');
        fireEvent.click(managedOption.closest('button')!);
        // …while the purchase-required placeholder never appears.
        expect(screen.queryByText('Paid Expert')).toBeNull();

        fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
        await waitFor(() => expect(onCreateExpertTask).toHaveBeenCalledWith(expect.objectContaining({ id: 'managed-local-1' })));
        expect(createTask).not.toHaveBeenCalled();
    });

    it('can return to the blank LaTeX template after picking another one', async () => {
        listExpertsMock.mockResolvedValue(JSON.stringify([{
            id: 'builtin-latex-paper',
            name: 'LaTeX Paper',
            description: 'Writes papers',
            icon: '📄',
            system_prompt: '',
            tools: [],
            skills: [],
            builtin: true,
            created_at: '',
            updated_at: '',
        }]));
        listLatexTemplatesMock.mockResolvedValue(JSON.stringify({
            templates: [{ id: 'tpl-ieee', name: 'IEEE' }],
        }));
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ onCreateExpertTask });

        openCreateDialog();
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));
        fireEvent.click((await screen.findByText('LaTeX Paper')).closest('button')!);
        fireEvent.click(screen.getByTestId('task-latex-template-picker-toggle'));
        const picker = screen.getByTestId('task-latex-template-picker');
        const ieee = await within(picker).findByText('IEEE');
        expect(within(picker).getByText('Blank template')).toBeTruthy();
        fireEvent.click(ieee.closest('button')!);
        expect(screen.getByTestId('task-latex-template-picker-toggle').textContent).toContain('IEEE');

        fireEvent.click(screen.getByTestId('task-latex-template-picker-toggle'));
        const reopened = screen.getByTestId('task-latex-template-picker');
        fireEvent.click(within(reopened).getByText('Blank template').closest('button')!);
        fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
        await waitFor(() => expect(onCreateExpertTask).toHaveBeenCalled());
        const options = onCreateExpertTask.mock.calls[0][1] as { latexTemplateId?: string; latexTemplateName?: string };
        expect(options.latexTemplateId).toBe('blank');
        expect(options.latexTemplateName).toBeUndefined();
    });

    it('keeps Create & open after an expert is picked and the type switches to cloud', async () => {
        cloudWorkspaceEntitlementMock.mockResolvedValue({
            enabled: true,
            quota: 5,
            used: 0,
            workspaces: [{ id: 'cws_free', name: 'Free' }],
            deleted: [],
        });
        const createTask = vi.fn().mockResolvedValue(undefined);
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask, onCreateExpertTask, showCloudWorkspaceCreation: true });

        openCreateDialog();
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));
        fireEvent.click((await screen.findByText('Code Reviewer')).closest('button')!);
        expect(screen.getByRole('button', { name: 'Continue' })).toBeTruthy();

        fireEvent.click(await screen.findByTestId('task-workspace-kind-cloud'));
        expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull();
        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));
        await waitFor(() => expect(createTask).toHaveBeenCalled());
        expect(onCreateExpertTask).not.toHaveBeenCalled();
    });

    it('hides the expert row for the local coding type and submits createTask with the mode', async () => {
        const createTask = vi.fn().mockResolvedValue(undefined);
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ createTask, onCreateExpertTask });

        openCreateDialog();
        expect(screen.getByTestId('task-expert-type')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Coding' }));
        expect(screen.queryByTestId('task-expert-type')).toBeNull();

        fireEvent.click(screen.getByRole('button', { name: 'Create & open' }));
        await waitFor(() => expect(createTask).toHaveBeenCalledWith('New local coding task', undefined, 'coding_dev'));
        expect(onCreateExpertTask).not.toHaveBeenCalled();
    });

    it('resets the expert selection to the general expert when the dialog is closed and reopened', async () => {
        const onCreateExpertTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ onCreateExpertTask });

        openCreateDialog();
        fireEvent.click(screen.getByTestId('task-expert-picker-toggle'));
        fireEvent.click((await screen.findByText('Code Reviewer')).closest('button')!);
        expect(screen.getByTestId('task-expert-picker-toggle').textContent).toContain('Code Reviewer');

        fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
        openCreateDialog();

        expect(screen.getByTestId('task-expert-picker-toggle').textContent).toContain('General expert');
        expect(document.getElementById('task-working-directory')).toBeTruthy();
    });
});

describe('task workspace transfer', () => {
    const cloudTask = {
        ...baseProject,
        id: 'task-cloud',
        name: 'Cloud research task',
        project_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a',
        tags: ['task_management', 'cloud_workspace:cws_a'],
    };
    const localMenu = {
        x: 10,
        y: 20,
        projectPath: baseProject.project_path,
        name: baseProject.name,
        pinned: false,
    };

    beforeEach(() => {
        selectWorkingDirMock.mockReset();
        selectWorkingDirMock.mockResolvedValue('');
        createCloudAgentMock.mockReset();
        createCloudAgentMock.mockResolvedValue({ id: 'cag_new', name: 'Build dashboard', kind: 'session', status: 'idle' });
        copyTaskFilesToCloudAgentMock.mockReset();
        copyTaskFilesToCloudAgentMock.mockResolvedValue({ files: 0, bytes: 0 });
        copyCloudAgentFilesToLocalMock.mockReset();
        copyCloudAgentFilesToLocalMock.mockResolvedValue({ files: 0, bytes: 0 });
        clearTransferredTaskFilesMock.mockReset();
        clearTransferredTaskFilesMock.mockResolvedValue(undefined);
        retireTransferredLocalTaskMock.mockReset();
        retireTransferredLocalTaskMock.mockResolvedValue(undefined);
        deleteCloudAgentMock.mockReset();
        deleteCloudAgentMock.mockResolvedValue(undefined);
    });

    async function openCloudAgentTransfer(
        kind: 'session' | 'coding' = 'coding',
        overrides: Partial<ComponentProps<typeof SidebarTaskManagement>> = {},
    ) {
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    ListCloudAgents: async () => ({
                        instances: [{
                            id: 'cag_1',
                            name: 'Cloud research task',
                            kind,
                            status: 'idle',
                            updated_at: '2026-11-23T12:00:00Z',
                        }],
                        enabled: true,
                    }),
                },
            },
        };
        renderTaskManagement({ tasks: [baseProject], ...overrides });
        fireEvent.click(await screen.findByTestId('task-machine-tab-cloud'));
        const row = await screen.findByTestId('cloud-agent-task-row');
        fireEvent.contextMenu(row.querySelector('.sidebar-task-row') as HTMLElement);
        fireEvent.click(await screen.findByTestId('cloud-agent-context-move-to-local'));
        return screen.findByTestId('task-transfer-dialog');
    }

    it('does not offer a transfer for a cloud workspace task', () => {
        noteCloudAgentsEnabled(true);
        renderTaskManagement({
            tasks: [cloudTask],
            taskContextMenu: {
                x: 10,
                y: 20,
                projectPath: cloudTask.project_path,
                name: cloudTask.name,
                pinned: false,
                tags: cloudTask.tags,
            },
        });
        expect(screen.queryByTestId('task-context-move-to-cloud')).toBeNull();
        expect(screen.queryByTestId('task-context-move-to-local')).toBeNull();
        expect(screen.queryByTestId('cloud-agent-context-move-to-local')).toBeNull();
    });

    it('hides Move to cloud until cloud Agents are enabled', () => {
        renderTaskManagement({ taskContextMenu: localMenu });
        expect(screen.queryByTestId('task-context-move-to-cloud')).toBeNull();
    });

    it('offers Move to cloud for an ordinary local task', () => {
        noteCloudAgentsEnabled(true);
        renderTaskManagement({ taskContextMenu: localMenu });
        expect(screen.getByTestId('task-context-move-to-cloud')).toBeTruthy();
        expect(screen.queryByTestId('task-context-move-to-local')).toBeNull();
    });

    it('does not offer Move to cloud for a remote coding task', () => {
        noteCloudAgentsEnabled(true);
        renderTaskManagement({
            taskContextMenu: { ...localMenu, isRemoteCoding: true, tags: ['remote_coding_dev'] },
        });
        expect(screen.queryByTestId('task-context-move-to-cloud')).toBeNull();
    });

    it('copies a local task into a new cloud Agent and keeps the original', async () => {
        noteCloudAgentsEnabled(true);
        copyTaskFilesToCloudAgentMock.mockResolvedValue({ files: 7, bytes: 2048 });
        const hideTask = vi.fn().mockResolvedValue(undefined);
        const refreshTasks = vi.fn();
        renderTaskManagement({ hideTask, refreshTasks, taskContextMenu: localMenu });

        fireEvent.click(screen.getByTestId('task-context-move-to-cloud'));
        const dialog = await screen.findByTestId('task-transfer-dialog');
        expect((within(dialog).getByTestId('task-transfer-keep-source') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        await waitFor(() => expect(createCloudAgentMock).toHaveBeenCalledWith('Build dashboard', 'session'));
        await waitFor(() => expect(copyTaskFilesToCloudAgentMock).toHaveBeenCalledWith(baseProject.project_path, 'cag_new'));
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
        expect(clearTransferredTaskFilesMock).not.toHaveBeenCalled();
        expect(hideTask).not.toHaveBeenCalled();
        expect(retireTransferredLocalTaskMock).not.toHaveBeenCalled();
        expect(copyTaskFilesToCloudWorkspaceMock).not.toHaveBeenCalled();
        expect(refreshTasks).toHaveBeenCalled();
        expect(screen.getByTestId('task-list-notice').textContent).toContain('7 files');
    });

    it('creates a coding cloud Agent from a coding task', async () => {
        noteCloudAgentsEnabled(true);
        renderTaskManagement({
            taskContextMenu: { ...localMenu, tags: ['task_management', 'coding_dev'] },
        });
        fireEvent.click(screen.getByTestId('task-context-move-to-cloud'));
        fireEvent.click(within(await screen.findByTestId('task-transfer-dialog')).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(createCloudAgentMock).toHaveBeenCalledWith('Build dashboard', 'coding'));
    });

    it('removes the local task only after its files are cleared', async () => {
        noteCloudAgentsEnabled(true);
        copyTaskFilesToCloudAgentMock.mockResolvedValue({ files: 2, bytes: 10 });
        const hideTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ hideTask, taskContextMenu: localMenu });
        fireEvent.click(screen.getByTestId('task-context-move-to-cloud'));
        const dialog = await screen.findByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        await waitFor(() => expect(clearTransferredTaskFilesMock).toHaveBeenCalledWith(baseProject.project_path));
        await waitFor(() => expect(retireTransferredLocalTaskMock).toHaveBeenCalledWith(baseProject.project_path));
        expect(hideTask).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
        expect(screen.getByTestId('task-list-notice').textContent).toContain('2 files');
    });

    it('does not create a second cloud Agent when the file copy is retried', async () => {
        noteCloudAgentsEnabled(true);
        copyTaskFilesToCloudAgentMock.mockRejectedValueOnce(new Error('disk full'));
        const hideTask = vi.fn();
        renderTaskManagement({ hideTask, taskContextMenu: localMenu });
        fireEvent.click(screen.getByTestId('task-context-move-to-cloud'));
        const dialog = await screen.findByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('were not copied');
        expect(clearTransferredTaskFilesMock).not.toHaveBeenCalled();
        expect(hideTask).not.toHaveBeenCalled();
        expect(retireTransferredLocalTaskMock).not.toHaveBeenCalled();

        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(copyTaskFilesToCloudAgentMock).toHaveBeenCalledTimes(2));
        expect(createCloudAgentMock).toHaveBeenCalledTimes(1);
    });

    it('keeps the original task when local files cannot be removed', async () => {
        noteCloudAgentsEnabled(true);
        clearTransferredTaskFilesMock.mockRejectedValueOnce(new Error('busy'));
        const hideTask = vi.fn();
        renderTaskManagement({ hideTask, taskContextMenu: localMenu });
        fireEvent.click(screen.getByTestId('task-context-move-to-cloud'));
        const dialog = await screen.findByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('original task stays');
        expect(hideTask).not.toHaveBeenCalled();
        expect(retireTransferredLocalTaskMock).not.toHaveBeenCalled();
    });

    it('finishes removing the original task after its files were already cleared', async () => {
        noteCloudAgentsEnabled(true);
        retireTransferredLocalTaskMock.mockRejectedValueOnce(new Error('list busy')).mockResolvedValue(undefined);
        const hideTask = vi.fn().mockResolvedValue(undefined);
        renderTaskManagement({ hideTask, taskContextMenu: localMenu });
        fireEvent.click(screen.getByTestId('task-context-move-to-cloud'));
        const dialog = await screen.findByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('could not be removed from the list');
        expect(clearTransferredTaskFilesMock).toHaveBeenCalledTimes(1);
        expect(hideTask).not.toHaveBeenCalled();
        const keep = within(dialog).getByTestId('task-transfer-keep-source') as HTMLInputElement;
        expect(keep.disabled).toBe(true);
        fireEvent.click(keep);
        expect(within(dialog).getByTestId('task-transfer-hint').textContent).toContain('no longer stay on this computer');

        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(retireTransferredLocalTaskMock).toHaveBeenCalledTimes(2));
        expect(clearTransferredTaskFilesMock).toHaveBeenCalledTimes(1);
        expect(hideTask).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
    });

    it('copies cloud Agent files into a local coding task and keeps the cloud task', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/target');
        copyCloudAgentFilesToLocalMock.mockResolvedValue({ files: 3, bytes: 512 });
        const createTask = vi.fn().mockResolvedValue({ projectPath: 'D:/work/tasks/moved' });
        await openCloudAgentTransfer('coding', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        await waitFor(() => expect(copyCloudAgentFilesToLocalMock).toHaveBeenCalledWith('cag_1', 'D:/work/target'));
        await waitFor(() => expect(createTask).toHaveBeenCalledWith('Cloud research task', 'D:/work/target', 'coding_dev', undefined, undefined, true));
        expect(deleteCloudAgentMock).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
        expect(screen.getByTestId('task-list-notice').textContent).toContain('3 files');
    });

    it('does not delete the cloud Agent when a visible file could not be copied', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/target');
        copyCloudAgentFilesToLocalMock.mockResolvedValue({ files: 2, bytes: 20, skipped: 1 });
        const createTask = vi.fn().mockResolvedValue({ projectPath: 'D:/work/tasks/moved' });
        await openCloudAgentTransfer('coding', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('cloud task was kept');
        expect(createTask).not.toHaveBeenCalled();
        expect(deleteCloudAgentMock).not.toHaveBeenCalled();

        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(createTask).toHaveBeenCalledTimes(1));
        expect(copyCloudAgentFilesToLocalMock).toHaveBeenCalledTimes(1);
        expect(deleteCloudAgentMock).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
    });

    it('deletes the cloud Agent after the local task exists', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/target');
        const createTask = vi.fn().mockResolvedValue({ projectPath: 'D:/work/tasks/moved' });
        await openCloudAgentTransfer('coding', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        await waitFor(() => expect(createTask).toHaveBeenCalledWith('Cloud research task', 'D:/work/target', 'coding_dev', undefined, undefined, true));
        await waitFor(() => expect(deleteCloudAgentMock).toHaveBeenCalledWith('cag_1'));
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
    });

    it('does not create a second local task when deleting the cloud Agent fails', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/target');
        deleteCloudAgentMock.mockRejectedValueOnce(new Error('busy'));
        const createTask = vi.fn().mockResolvedValue({ projectPath: 'D:/work/tasks/moved' });
        await openCloudAgentTransfer('coding', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('local task is ready');
        expect(createTask).toHaveBeenCalledTimes(1);

        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(deleteCloudAgentMock).toHaveBeenCalledTimes(2));
        expect(createTask).toHaveBeenCalledTimes(1);
        expect(copyCloudAgentFilesToLocalMock).toHaveBeenCalledTimes(1);
    });

    it('keeps the cloud Agent when a failed delete is retried with the original kept', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/target');
        deleteCloudAgentMock.mockRejectedValueOnce(new Error('busy'));
        const createTask = vi.fn().mockResolvedValue({ projectPath: 'D:/work/tasks/moved' });
        await openCloudAgentTransfer('coding', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('local task is ready');
        expect(deleteCloudAgentMock).toHaveBeenCalledTimes(1);

        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
        expect(deleteCloudAgentMock).toHaveBeenCalledTimes(1);
        expect(createTask).toHaveBeenCalledTimes(1);
    });

    it('keeps the folder that already received the files when creating the local task is retried', async () => {
        selectWorkingDirMock.mockResolvedValueOnce('D:/work/target');
        copyCloudAgentFilesToLocalMock.mockResolvedValue({ files: 3, bytes: 9 });
        const createTask = vi.fn()
            .mockRejectedValueOnce(new Error('nope'))
            .mockResolvedValue({ projectPath: 'D:/work/tasks/moved' });
        await openCloudAgentTransfer('session', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('was not created');
        expect(createTask).toHaveBeenCalledWith('Cloud research task', 'D:/work/target', undefined, undefined, undefined, true);
        expect((within(dialog).getByTestId('task-transfer-pick-dir') as HTMLButtonElement).disabled).toBe(true);
        expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target');

        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(createTask).toHaveBeenCalledTimes(2));
        expect(createTask).toHaveBeenLastCalledWith('Cloud research task', 'D:/work/target', undefined, undefined, undefined, true);
        expect(copyCloudAgentFilesToLocalMock).toHaveBeenCalledTimes(1);
        expect(selectWorkingDirMock).toHaveBeenCalledTimes(1);
    });

    it('does not delete the cloud Agent when the local task has no identity', async () => {
        selectWorkingDirMock.mockResolvedValue('D:/work/target');
        const createTask = vi.fn().mockResolvedValue(undefined);
        await openCloudAgentTransfer('session', { createTask });
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));

        const alert = await screen.findByTestId('task-transfer-error');
        expect(alert.textContent).toContain('was not created');
        expect(alert.textContent).not.toContain('was not created:');
        expect(deleteCloudAgentMock).not.toHaveBeenCalled();
        expect(copyCloudAgentFilesToLocalMock).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId('task-transfer-dialog')).toBeTruthy();

        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        await waitFor(() => expect(createTask).toHaveBeenCalledTimes(2));
        expect(deleteCloudAgentMock).not.toHaveBeenCalled();
        expect(copyCloudAgentFilesToLocalMock).toHaveBeenCalledTimes(1);
    });

    it('cancels the move when the folder picker is dismissed', async () => {
        selectWorkingDirMock.mockResolvedValueOnce('');
        const createTask = vi.fn();
        await openCloudAgentTransfer('coding', { createTask });
        fireEvent.click(within(screen.getByTestId('task-transfer-dialog')).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.queryByTestId('task-transfer-dialog')).toBeNull());
        expect(createTask).not.toHaveBeenCalled();
        expect(copyCloudAgentFilesToLocalMock).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.getByTestId('task-list-notice').textContent).toContain('cancelled'));
    });

    it('keeps an already chosen folder when a later picker visit is dismissed', async () => {
        selectWorkingDirMock.mockResolvedValueOnce('D:/work/target');
        selectWorkingDirMock.mockResolvedValueOnce('');
        await openCloudAgentTransfer('coding');
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await waitFor(() => expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target'));

        fireEvent.click(within(dialog).getByTestId('task-transfer-pick-dir'));
        await act(async () => { await Promise.resolve(); });

        expect(screen.getByTestId('task-transfer-dialog')).toBeTruthy();
        expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target');
        expect(screen.queryByTestId('task-list-notice')).toBeNull();
    });
});

describe('new task seed for a directory folder', () => {
    it('keeps the folder directory and the session type the new-task page can hold', () => {
        expect(workdirFolderTaskType('coding', [])).toBe('coding');
        expect(workdirFolderTaskType('session', [])).toBe('chat');
        const coding = { tags: ['coding_dev'], working_dir: 'E:/old' };
        const chat = { tags: [] as string[], working_dir: 'E:/old' };
        expect(workdirFolderTaskType('archive', [coding, coding, chat])).toBe('coding');
        expect(workdirFolderTaskType('archive', [coding, chat])).toBe('coding');
        expect(workdirFolderTaskType('archive', [chat, coding])).toBe('chat');
        expect(workdirFolderTaskType('archive', [chat, chat, coding])).toBe('chat');

        expect(newTaskSeedForWorkdirFolder({
            kind: 'coding',
            directoryKey: 'local:f:/test-prog',
            directoryTitle: 'F:/test-prog',
            tasks: [{ tags: ['coding_dev'], working_dir: 'F:/other' }],
        })).toEqual({
            taskType: 'coding',
            workspace: { kind: 'local', localPath: 'F:/test-prog' },
        });

        expect(newTaskSeedForWorkdirFolder({
            kind: 'coding',
            directoryKey: 'cloud:cws_folder',
            tasks: [{ tags: ['coding_dev', 'cloud_workspace:cws_folder'], working_dir: 'C:/cache/cws_folder' }],
            cloudName: '经营分析',
        })).toEqual({
            taskType: 'chat',
            workspace: { kind: 'cloud', cloudWorkspaceId: 'cws_folder', cloudName: '经营分析' },
        });
        expect(draftFromWizardSeed(newTaskSeedForWorkdirFolder({
            kind: 'coding',
            directoryKey: 'cloud:cws_folder',
            tasks: [{ tags: ['coding_dev'], working_dir: 'C:/cache/cws_folder' }],
            cloudName: '经营分析',
        })).workspace.kind).toBe('cloud');

        expect(newTaskSeedForWorkdirFolder({
            kind: 'coding',
            directoryKey: 'remote:home.rapidai.tech:55:/home/proj',
            tasks: [
                { tags: ['remote_coding_dev', 'remote_host:home.rapidai.tech', 'remote_port:55'] },
                { tags: ['remote_coding_dev', 'remote_host:home.rapidai.tech', 'remote_user:ubuntu', 'remote_port:55', 'remote_workdir:/home/proj'] },
            ],
        })).toEqual({
            taskType: 'coding',
            workspace: {
                kind: 'remote',
                remote: { host: 'home.rapidai.tech', port: 55, user: 'ubuntu', password: '', workDir: '/home/proj' },
            },
        });
    });
});

describe('task list folders', () => {
    const chat = { ...baseProject, id: 'chat-1', name: 'Design a site', project_path: 'D:/work/tasks/chat', tags: [] as string[] };
    const coding = { ...baseProject, id: 'code-1', name: 'Coding feature', project_path: 'D:/work/tasks/code', tags: ['coding_dev'] };
    const remote = { ...baseProject, id: 'remote-1', name: 'Remote fix', project_path: 'D:/work/tasks/remote', tags: ['remote_coding_dev'] };

    const folderOrder = () => [...screen.getByTestId('sidebar-task-list').querySelectorAll('.stsm-task-folder')]
        .map(el => el.getAttribute('data-testid'));

    it('puts chats in Sessions and coding environments in Coding', () => {
        expect(taskListFolderKind(chat)).toBe('session');
        expect(taskListFolderKind(coding)).toBe('coding');
        expect(groupTasksIntoFolders([coding, chat, remote]).map(folder => folder.kind)).toEqual(['session', 'coding']);
        expect(normalizeTaskFolderOrder(['coding', 'nope', 'coding'])).toEqual(['coding', 'session']);
        expect(reorderTaskListFolders(['session', 'coding'], 'coding', 'session')).toEqual(['coding', 'session']);

        renderTaskManagement({ lang: 'zh', tasks: [chat, coding, remote] });

        const session = screen.getByTestId('task-folder-session');
        const codingFolder = screen.getByTestId('task-folder-coding');
        expect(within(session).getByText('会话')).toBeTruthy();
        expect(within(codingFolder).getByText('编程')).toBeTruthy();
        expect(within(session).getByText('Design a site')).toBeTruthy();
        expect(within(session).queryByText('Coding feature')).toBeNull();
        expect(within(codingFolder).getByText('Coding feature')).toBeTruthy();
        expect(within(codingFolder).getByText('Remote fix')).toBeTruthy();
        expect(session.querySelector('.stsm-task-folder__icon')).toBeTruthy();
        expect(session.querySelector('.stsm-task-folder__grip')).toBeNull();
        expect(screen.getByTestId('task-folder-toggle-session').classList.contains('is-draggable')).toBe(true);
        const folderCss = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(folderCss).not.toMatch(/\.stsm-task-folder__grip/);
        expect(folderCss).toMatch(/\[data-folder-drop-target='before'\] > \.stsm-task-folder__head \{[^}]*box-shadow: inset 0 2px 0/);
        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding']);
    });

    it('collapses a folder without hiding the other', () => {
        renderTaskManagement({ tasks: [chat, coding] });
        fireEvent.click(screen.getByTestId('task-folder-toggle-session'));
        expect(screen.getByTestId('task-folder-session').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Design a site')).toBeNull();
        expect(screen.getByText('Coding feature')).toBeTruthy();
        expect(JSON.parse(localStorage.getItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY) || '[]')).toEqual(['session']);

        fireEvent.click(screen.getByTestId('task-folder-toggle-session'));
        expect(screen.getByText('Design a site')).toBeTruthy();
    });

    it('reorders folders by dragging and keeps that order', () => {
        renderTaskManagement({ tasks: [chat, coding] });
        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding']);

        fireEvent.pointerDown(screen.getByTestId('task-folder-toggle-coding'), { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId('task-folder-session'), { pointerId: 1, clientX: 30, clientY: 60 });
        expect(screen.getByTestId('task-folder-session').getAttribute('data-folder-drop-target')).toBe('before');
        fireEvent.pointerUp(screen.getByTestId('task-folder-session'), { pointerId: 1, clientX: 30, clientY: 60 });

        expect(folderOrder()).toEqual(['task-folder-coding', 'task-folder-session']);
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('true');
        expect(JSON.parse(localStorage.getItem(TASK_FOLDER_ORDER_STORAGE_KEY) || '[]')).toEqual(['coding', 'session']);

        fireEvent.click(screen.getByTestId('task-folder-toggle-coding'));
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('true');

        cleanup();
        renderTaskManagement({ tasks: [chat, coding] });
        expect(folderOrder()).toEqual(['task-folder-coding', 'task-folder-session']);
    });

    it('keeps a plain click on a folder head from dragging or reordering', () => {
        renderTaskManagement({ tasks: [chat, coding] });

        const toggle = screen.getByTestId('task-folder-toggle-coding');
        fireEvent.pointerDown(toggle, { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerUp(toggle, { pointerId: 1, clientX: 9, clientY: 9 });
        fireEvent.click(toggle);

        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding']);
        // A plain click toggles the folder (the drag never armed).
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('false');
    });

    it('does not drag a folder when it is the only one', () => {
        renderTaskManagement({ tasks: [chat] });
        expect(screen.queryByTestId('task-folder-coding')).toBeNull();
        expect(screen.getByTestId('task-folder-toggle-session').classList.contains('is-draggable')).toBe(false);
        expect(screen.getByTestId('task-folder-toggle-session').querySelector('.stsm-task-folder__grip')).toBeNull();
        fireEvent.keyDown(screen.getByTestId('task-folder-toggle-session'), { key: 'Enter' });
        expect(screen.getByTestId('task-folder-session').getAttribute('data-expanded')).toBe('false');
    });

    it('keeps a collapsed folder closed when the same task identity is refreshed', () => {
        const view = renderTaskManagement({
            tasks: [chat, coding],
            activeAssistantTask: { projectPath: coding.project_path },
        });
        fireEvent.click(screen.getByTestId('task-folder-toggle-coding'));
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('false');

        view.rerenderWith({ activeAssistantTask: { projectPath: coding.project_path } });
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Coding feature')).toBeNull();
    });

    it('opens a collapsed folder when the active task moves into it', () => {
        localStorage.setItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY, JSON.stringify(['coding']));
        const view = renderTaskManagement({
            tasks: [chat, coding],
            activeAssistantTask: { projectPath: chat.project_path },
        });
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('false');

        view.rerenderWith({ activeAssistantTask: { projectPath: coding.project_path } });
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('true');
        expect(screen.getByText('Coding feature')).toBeTruthy();
    });

    it('does not scroll when collapsing a folder that does not hold the active task', () => {
        const original = HTMLElement.prototype.scrollIntoView;
        const scrollIntoView = vi.fn();
        HTMLElement.prototype.scrollIntoView = scrollIntoView;
        try {
            renderTaskManagement({
                tasks: [chat, coding],
                activeAssistantTask: { projectPath: chat.project_path },
            });
            scrollIntoView.mockClear();
            fireEvent.click(screen.getByTestId('task-folder-toggle-coding'));
            expect(screen.getByTestId('task-folder-coding').getAttribute('data-expanded')).toBe('false');
            expect(scrollIntoView).not.toHaveBeenCalled();
        } finally {
            HTMLElement.prototype.scrollIntoView = original;
        }
    });

    it('keeps rows in their type folder (rows are not draggable)', () => {
        renderTaskManagement({ tasks: [chat, coding] });
        const rowOf = (name: string) => screen.getAllByTestId('sidebar-task-row').find(item => (item.textContent || '').includes(name)) as HTMLElement;
        expect(rowOf('Coding feature').querySelector('.sidebar-task-row')?.getAttribute('draggable')).toBeNull();
        expect(within(screen.getByTestId('task-folder-session')).getByText('Design a site')).toBeTruthy();
        expect(within(screen.getByTestId('task-folder-coding')).getByText('Coding feature')).toBeTruthy();
    });

    it('marks a downward folder drop on the far side of the target', () => {
        renderTaskManagement({ tasks: [chat, coding] });
        fireEvent.pointerDown(screen.getByTestId('task-folder-toggle-session'), { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId('task-folder-coding'), { pointerId: 1, clientX: 30, clientY: 60 });
        expect(screen.getByTestId('task-folder-coding').getAttribute('data-folder-drop-target')).toBe('after');
    });

    it('nests tasks that share a working directory under that directory name', () => {
        const source = { ...baseProject, id: 'code-a', name: '编程开发测试', project_path: 'D:/work/tasks/a', working_dir: 'F:/test-prog', tags: ['coding_dev'], created_at: '2026-10-14T10:00:00Z' };
        const copy = { ...baseProject, id: 'code-b', name: '（副本）编程开发测试', project_path: 'D:/work/tasks/b', working_dir: 'F:\\test-prog\\', tags: ['coding_dev', 'task_copy'], created_at: '2026-10-15T10:00:00Z' };
        const other = { ...baseProject, id: 'code-c', name: '图形界面', project_path: 'D:/work/tasks/c', working_dir: 'D:/work/ui', tags: ['coding_dev'], created_at: '2026-10-13T10:00:00Z' };
        const chatA = { ...baseProject, id: 'chat-a', name: '会话甲', project_path: 'D:/work/tasks/d', working_dir: 'F:/test-prog', tags: [] as string[], created_at: '2026-10-12T10:00:00Z' };
        const chatB = { ...baseProject, id: 'chat-b', name: '会话乙', project_path: 'D:/work/tasks/e', working_dir: 'F:/test-prog', tags: [] as string[], created_at: '2026-10-11T10:00:00Z' };
        const alone = { ...baseProject, id: 'code-d', name: '单独任务', project_path: 'D:/work/tasks/f', working_dir: 'D:/only-once', tags: ['coding_dev'], created_at: '2026-10-10T10:00:00Z' };

        expect(taskWorkingDirectoryIdentity(source)?.key).toBe('local:f:/test-prog');
        expect(taskWorkingDirectoryIdentity(copy)?.key).toBe(taskWorkingDirectoryIdentity(source)?.key);
        expect(abbreviateTaskFolderLabel('very-long-directory-name')).toBe('very-long-directo…');
        expect(abbreviateTaskFolderLabel('workspace/long-name')).toBe('workspa…/long-name');
        expect(abbreviateTaskFolderLabel('test-prog')).toBe('test-prog');
        expect(taskWorkingDirectoryIdentity({ ...source, working_dir: '', execution_dir: '', project_path: 'F:/test-prog' })).toBeNull();

        const sameLeaf = groupTasksByWorkingDirectory([
            { ...source, id: 'l1', project_path: 'D:/work/tasks/l1', working_dir: 'D:/alpha/src' },
            { ...source, id: 'l2', project_path: 'D:/work/tasks/l2', working_dir: 'D:/alpha/src' },
            { ...source, id: 'r1', project_path: 'D:/work/tasks/r1', working_dir: 'D:/beta/src' },
            { ...source, id: 'r2', project_path: 'D:/work/tasks/r2', working_dir: 'D:/beta/src' },
        ]);
        expect(sameLeaf.map(entry => entry.kind === 'folder' ? entry.folder.label : '')).toEqual(['alpha/src', 'beta/src']);
        const drives = groupTasksByWorkingDirectory([
            { ...source, id: 'd1', project_path: 'D:/work/tasks/d1', working_dir: 'F:/test-prog' },
            { ...source, id: 'd2', project_path: 'D:/work/tasks/d2', working_dir: 'F:/test-prog' },
            { ...source, id: 'd3', project_path: 'D:/work/tasks/d3', working_dir: 'D:/test-prog' },
            { ...source, id: 'd4', project_path: 'D:/work/tasks/d4', working_dir: 'D:/test-prog' },
        ]);
        expect(drives.map(entry => entry.kind === 'folder' ? entry.folder.label : '')).toEqual(['F:/test-prog', 'D:/test-prog']);
        const sameParent = groupTasksByWorkingDirectory([
            { ...source, id: 's1', project_path: 'D:/work/tasks/s1', working_dir: 'D:/work/src' },
            { ...source, id: 's2', project_path: 'D:/work/tasks/s2', working_dir: 'D:/work/src' },
            { ...source, id: 's3', project_path: 'D:/work/tasks/s3', working_dir: 'E:/work/src' },
            { ...source, id: 's4', project_path: 'D:/work/tasks/s4', working_dir: 'E:/work/src' },
        ]);
        expect(sameParent.map(entry => entry.kind === 'folder' ? entry.folder.label : '')).toEqual(['D:/work/src', 'E:/work/src']);
        const pinnedTogether = layoutWorkdirEntries([
            { ...source, id: 'solo', project_path: 'D:/work/tasks/solo', working_dir: 'D:/solo', pinned: false },
            { ...source, id: 'plain', project_path: 'D:/work/tasks/plain', pinned: false },
            { ...source, id: 'pin', project_path: 'D:/work/tasks/pin', pinned: true },
        ], 'coding', new Set());
        expect(pinnedTogether.map(entry => entry.kind === 'folder' ? 'folder' : entry.task.id)).toEqual(['solo', 'folder']);
        expect(pinnedTogether[1].kind === 'folder' && pinnedTogether[1].folder.tasks.map(task => task.id)).toEqual(['pin', 'plain']);
        const folderKey = taskWorkdirCollapseKey('coding', 'local:f:/test-prog');
        const lifted = layoutWorkdirEntries([
            { ...source, id: 'plain', project_path: 'D:/work/tasks/plain', pinned: false },
            { ...source, id: 'pin', project_path: 'D:/work/tasks/pin', pinned: true },
            { ...source, id: 'solo', project_path: 'D:/work/tasks/solo', working_dir: 'D:/solo', pinned: true },
        ], 'coding', new Set([folderKey]));
        expect(lifted.map(entry => entry.kind)).toEqual(['folder', 'task']);

        renderTaskManagement({ lang: 'zh', tasks: [source, copy, other, alone, chatA, chatB] });

        const codingFolder = screen.getByTestId('task-folder-coding');
        const workdir = within(codingFolder).getByTestId('task-workdir-folder');
        expect(workdir.getAttribute('data-workdir-key')).toBe('local:f:/test-prog');
        expect(within(workdir).getByTestId('task-workdir-toggle').querySelector('.stsm-task-folder__label')?.textContent).toBe('test-prog');
        expect(within(workdir).getByText('编程开发测试')).toBeTruthy();
        expect(within(workdir).getByText('（副本）编程开发测试')).toBeTruthy();
        expect(within(workdir).queryByText('图形界面')).toBeNull();
        expect(within(workdir).queryByText('单独任务')).toBeNull();
        expect(within(codingFolder).getByText('图形界面')).toBeTruthy();
        expect(within(codingFolder).getByText('单独任务')).toBeTruthy();

        const sessionFolder = screen.getByTestId('task-folder-session');
        const sessionDir = within(sessionFolder).getByTestId('task-workdir-folder');
        expect(within(sessionDir).getByText('会话甲')).toBeTruthy();
        expect(within(sessionDir).getByText('会话乙')).toBeTruthy();
        expect(within(sessionDir).queryByText('编程开发测试')).toBeNull();

        fireEvent.click(within(workdir).getByTestId('task-workdir-toggle'));
        expect(workdir.getAttribute('data-expanded')).toBe('false');
        expect(within(workdir).queryByText('编程开发测试')).toBeNull();
        expect(within(codingFolder).getByText('图形界面')).toBeTruthy();
        expect(JSON.parse(localStorage.getItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY) || '[]')).toEqual(['coding:local:f:/test-prog']);

        fireEvent.click(within(workdir).getByTestId('task-workdir-toggle'));
        expect(within(workdir).getByText('编程开发测试')).toBeTruthy();
    });

    it('pins a directory folder from its menu without pulling a pinned task out of it', () => {
        localStorage.removeItem(TASK_WORKDIR_PIN_STORAGE_KEY);
        try {
            const source = { ...baseProject, tags: ['coding_dev'] as string[], working_dir: 'F:/test-prog' };
            const older = { ...source, id: 'a', name: '文件夹甲', project_path: 'D:/work/tasks/a', created_at: '2026-10-01T00:00:00Z' };
            const newer = { ...source, id: 'b', name: '文件夹乙', project_path: 'D:/work/tasks/b', created_at: '2026-10-02T00:00:00Z', pinned: true };
            const solo = { ...baseProject, id: 'solo', name: '单独置顶', project_path: 'D:/work/tasks/solo', tags: ['coding_dev'], working_dir: 'D:/solo', pinned: true, created_at: '2026-10-03T00:00:00Z' };
            renderTaskManagement({ lang: 'zh', tasks: [older, newer, solo] });

            const codingFolder = screen.getByTestId('task-folder-coding');
            const workdir = within(codingFolder).getByTestId('task-workdir-folder');
            expect(workdir.getAttribute('data-pinned')).toBe('false');
            expect(within(workdir).getByTestId('task-workdir-toggle').getAttribute('title')).toContain('右键置顶');
            expect(within(workdir).getByText('文件夹乙')).toBeTruthy();
            expect(within(workdir).getByText('文件夹甲')).toBeTruthy();
            expect((codingFolder.textContent || '').indexOf('单独置顶')).toBeLessThan((codingFolder.textContent || '').indexOf('文件夹乙'));
            expect((workdir.textContent || '').indexOf('文件夹乙')).toBeLessThan((workdir.textContent || '').indexOf('文件夹甲'));

            fireEvent.contextMenu(within(workdir).getByTestId('task-workdir-toggle'));
            expect(screen.getByTestId('task-workdir-context-menu').textContent).toContain('置顶');
            fireEvent.click(screen.getByTestId('task-workdir-context-pin'));

            const pinnedFolder = screen.getByTestId('task-workdir-folder');
            expect(pinnedFolder.getAttribute('data-pinned')).toBe('true');
            expect(within(pinnedFolder).getByTestId('task-workdir-toggle').getAttribute('title')).toContain('右键取消置顶');
            const pinnedBadge = within(pinnedFolder).getByTestId('task-workdir-pinned');
            const taskPinIcon = within(pinnedFolder).getByLabelText('置顶任务');
            expect(pinnedBadge.getAttribute('role')).toBe('img');
            expect(pinnedBadge.getAttribute('aria-label')).toBe('置顶文件夹');
            expect(pinnedBadge.getAttribute('title')).toBe('置顶文件夹');
            expect(pinnedBadge.textContent).toBe('');
            expect(pinnedBadge.querySelector('svg')).toBeTruthy();
            expect(pinnedBadge.querySelector('svg')?.innerHTML).toBe(taskPinIcon.querySelector('svg')?.innerHTML);
            const pinnedText = screen.getByTestId('task-folder-coding').textContent || '';
            expect(pinnedText.indexOf('test-prog')).toBeLessThan(pinnedText.indexOf('单独置顶'));
            expect(within(pinnedFolder).getByText('文件夹乙')).toBeTruthy();

            fireEvent.contextMenu(screen.getByTestId('task-workdir-toggle'));
            expect(screen.getByTestId('task-workdir-context-menu').textContent).toContain('取消置顶');
            fireEvent.click(screen.getByTestId('task-workdir-context-pin'));
            expect(screen.getByTestId('task-workdir-folder').getAttribute('data-pinned')).toBe('false');
            expect(JSON.parse(localStorage.getItem(TASK_WORKDIR_PIN_STORAGE_KEY) || '[]')).toEqual([]);
            const restored = screen.getByTestId('task-folder-coding').textContent || '';
            expect(restored.indexOf('单独置顶')).toBeLessThan(restored.indexOf('文件夹乙'));
        } finally {
            localStorage.removeItem(TASK_WORKDIR_PIN_STORAGE_KEY);
        }
    });

    it('creates a task from a directory folder using that directory and the tasks session type', () => {
        const listen = () => {
            const seen: Array<Record<string, unknown>> = [];
            const listener = (event: Event) => { seen.push(((event as CustomEvent).detail || {}) as Record<string, unknown>); };
            window.addEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener);
            return {
                seen,
                stop: () => window.removeEventListener(EVENT_OPEN_NEW_TASK_WIZARD, listener),
            };
        };
        const codingA = { ...baseProject, id: 'code-a', name: '编程甲', project_path: 'D:/work/tasks/code-a', working_dir: 'F:/test-prog', tags: ['coding_dev'] };
        const codingB = { ...baseProject, id: 'code-b', name: '编程乙', project_path: 'D:/work/tasks/code-b', working_dir: 'F:/test-prog', tags: ['coding_dev', 'source:expert:paper-review'] };
        const chatA = { ...baseProject, id: 'chat-a', name: '会话甲', project_path: 'D:/work/tasks/chat-a', working_dir: 'D:/notes', tags: ['source:expert:paper-review'] };
        const chatB = { ...baseProject, id: 'chat-b', name: '会话乙', project_path: 'D:/work/tasks/chat-b', working_dir: 'D:/notes', tags: [] as string[] };
        const remoteTags = ['remote_coding_dev', 'remote_host:home.rapidai.tech', 'remote_user:ubuntu', 'remote_port:55', 'remote_workdir:/home/proj'];
        const remoteA = { ...baseProject, id: 'remote-a', name: '巡检甲', project_path: 'D:/work/tasks/ra', tags: remoteTags };
        const remoteB = { ...baseProject, id: 'remote-b', name: '巡检乙', project_path: 'D:/work/tasks/rb', tags: [...remoteTags] };
        const cloudA = { ...baseProject, id: 'cloud-a', name: '云端甲', project_path: 'D:/work/tasks/ca', tags: ['cloud_workspace:cws_folder', 'coding_dev'], working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_folder' };
        const cloudB = { ...baseProject, id: 'cloud-b', name: '云端乙', project_path: 'D:/work/tasks/cb', tags: ['cloud_workspace:cws_folder', 'coding_dev', 'task_copy'], working_dir: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_folder' };
        const archivedA = { ...baseProject, id: 'arch-a', name: '归档甲', project_path: 'D:/work/tasks/arch-a', working_dir: 'E:/old', tags: ['coding_dev'] };
        const archivedB = { ...baseProject, id: 'arch-b', name: '归档乙', project_path: 'D:/work/tasks/arch-b', working_dir: 'E:/old', tags: ['coding_dev'] };

        rememberCloudWorkspaceDisplayName('cws_folder', '经营分析');
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(archivedA), taskOrderKey(archivedB)]));
        localStorage.setItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY, '1');
        renderTaskManagement({
            lang: 'zh',
            tasks: [codingA, codingB, chatA, chatB, remoteA, remoteB, cloudA, cloudB, archivedA, archivedB],
        });

        const codingFolders = within(screen.getByTestId('task-folder-coding')).getAllByTestId('task-workdir-folder');
        fireEvent.contextMenu(within(codingFolders[0]).getByTestId('task-workdir-toggle'));
        const codingMenu = screen.getByTestId('task-workdir-context-menu');
        expect(codingMenu.textContent).toContain('新建任务');
        expect(codingMenu.textContent).toContain('置顶');
        const codingSeen = listen();
        try {
            const codingFolders = within(screen.getByTestId('task-folder-coding')).getAllByTestId('task-workdir-folder');
            const localFolder = codingFolders.find(folder => folder.getAttribute('data-workdir-key') === 'local:f:/test-prog');
            expect(localFolder).toBeTruthy();
            fireEvent.contextMenu(within(localFolder as HTMLElement).getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-new-task'));
        } finally {
            codingSeen.stop();
        }
        expect(screen.queryByTestId('task-workdir-context-menu')).toBeNull();
        expect(codingSeen.seen).toHaveLength(1);
        expect(codingSeen.seen[0]).toEqual({
            taskType: 'coding',
            workspace: { kind: 'local', localPath: 'F:/test-prog' },
        });
        expect(codingSeen.seen[0]).not.toHaveProperty('expertId');

        const sessionSeen = listen();
        try {
            fireEvent.contextMenu(within(screen.getByTestId('task-folder-session')).getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-new-task'));
        } finally {
            sessionSeen.stop();
        }
        expect(sessionSeen.seen[0]).toEqual({
            taskType: 'chat',
            workspace: { kind: 'local', localPath: 'D:/notes' },
        });
        expect(sessionSeen.seen[0]).not.toHaveProperty('expertId');

        const remoteSeen = listen();
        try {
            const remoteFolder = within(screen.getByTestId('task-folder-coding')).getAllByTestId('task-workdir-folder')
                .find(folder => (folder.getAttribute('data-workdir-key') || '').startsWith('remote:'));
            fireEvent.contextMenu(within(remoteFolder as HTMLElement).getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-new-task'));
        } finally {
            remoteSeen.stop();
        }
        expect(remoteSeen.seen[0]).toEqual({
            taskType: 'coding',
            workspace: {
                kind: 'remote',
                remote: { host: 'home.rapidai.tech', port: 55, user: 'ubuntu', password: '', workDir: '/home/proj' },
            },
        });

        const cloudSeen = listen();
        try {
            const cloudFolder = within(screen.getByTestId('task-folder-coding')).getAllByTestId('task-workdir-folder')
                .find(folder => folder.getAttribute('data-workdir-key') === 'cloud:cws_folder');
            fireEvent.contextMenu(within(cloudFolder as HTMLElement).getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-new-task'));
        } finally {
            cloudSeen.stop();
        }
        expect(cloudSeen.seen[0]).toEqual({
            taskType: 'chat',
            workspace: { kind: 'cloud', cloudWorkspaceId: 'cws_folder', cloudName: '经营分析' },
        });
        expect(draftFromWizardSeed(cloudSeen.seen[0]).workspace).toEqual({
            kind: 'cloud',
            cloudWorkspaceId: 'cws_folder',
            cloudName: '经营分析',
        });

        const archiveSeen = listen();
        try {
            fireEvent.contextMenu(within(screen.getByTestId('task-folder-archive')).getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-new-task'));
        } finally {
            archiveSeen.stop();
        }
        expect(archiveSeen.seen[0]).toEqual({
            taskType: 'coding',
            workspace: { kind: 'local', localPath: 'E:/old' },
        });
    });

    it('keeps newest-finish order when a folder is pinned and unpinned', () => {
        localStorage.removeItem(TASK_WORKDIR_PIN_STORAGE_KEY);
        const source = { ...baseProject, tags: ['coding_dev'] as string[], working_dir: 'F:/maclaw' };
        const older = { ...source, id: 'a', name: '目录甲', project_path: 'D:/work/tasks/a', created_at: '2026-10-01T00:00:00Z' };
        const newer = { ...source, id: 'b', name: '目录乙', project_path: 'D:/work/tasks/b', created_at: '2026-10-02T00:00:00Z' };
        const kept = { ...baseProject, id: 'kept', name: '较早单独', project_path: 'D:/work/tasks/kept', tags: ['coding_dev'], working_dir: 'D:/kept', created_at: '2026-09-01T00:00:00Z' };
        const fresh = { ...baseProject, id: 'fresh', name: '新的单独', project_path: 'D:/work/tasks/fresh', tags: ['coding_dev'], working_dir: 'D:/fresh', created_at: '2026-10-20T00:00:00Z' };
        try {
            renderTaskManagement({ lang: 'zh', tasks: [older, newer, kept, fresh] });
            const before = screen.getByTestId('task-folder-coding').textContent || '';
            expect(before.indexOf('新的单独')).toBeLessThan(before.indexOf('较早单独'));

            fireEvent.contextMenu(screen.getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-pin'));

            const after = screen.getByTestId('task-folder-coding').textContent || '';
            expect(after.indexOf('maclaw')).toBeLessThan(after.indexOf('新的单独'));
            expect(after.indexOf('新的单独')).toBeLessThan(after.indexOf('较早单独'));
            expect(screen.getByTestId('task-workdir-folder').getAttribute('data-expanded')).toBe('true');

            const toggle = screen.getByTestId('task-workdir-toggle');
            fireEvent.mouseDown(toggle, { button: 2 });
            fireEvent.click(toggle);
            expect(screen.getByTestId('task-workdir-folder').getAttribute('data-expanded')).toBe('true');
            fireEvent.mouseDown(toggle, { button: 0 });
            fireEvent.click(toggle);
            expect(screen.getByTestId('task-workdir-folder').getAttribute('data-expanded')).toBe('false');

            fireEvent.contextMenu(screen.getByTestId('task-workdir-toggle'));
            fireEvent.click(screen.getByTestId('task-workdir-context-pin'));
            const restored = screen.getByTestId('task-folder-coding').textContent || '';
            expect(restored.indexOf('新的单独')).toBeLessThan(restored.indexOf('maclaw'));
            // Unpinned, the directory falls back to its newest-finish slot,
            // which is above the much older standalone task.
            expect(restored.indexOf('maclaw')).toBeLessThan(restored.indexOf('较早单独'));
        } finally {
            localStorage.removeItem(TASK_WORKDIR_PIN_STORAGE_KEY);
        }
    });

    it('groups remote tasks by the remote working directory', () => {
        const tags = ['remote_coding_dev', 'remote_host:home.rapidai.tech', 'remote_port:55', 'remote_workdir:/home/proj'];
        const first = { ...baseProject, id: 'remote-a', name: '巡检甲', project_path: 'D:/work/tasks/ra', tags, created_at: '2026-10-15T08:00:00Z' };
        const second = { ...baseProject, id: 'remote-b', name: '巡检乙', project_path: 'D:/work/tasks/rb', working_dir: 'D:/unrelated', tags: [...tags], created_at: '2026-10-14T08:00:00Z' };
        renderTaskManagement({ lang: 'zh', tasks: [first, second] });
        const workdir = within(screen.getByTestId('task-folder-coding')).getByTestId('task-workdir-folder');
        expect(within(workdir).getByTestId('task-workdir-toggle').querySelector('.stsm-task-folder__label')?.textContent).toBe('proj');
        expect(within(workdir).getByText('巡检甲')).toBeTruthy();
        expect(within(workdir).getByText('巡检乙')).toBeTruthy();
        expect(workdir.getAttribute('aria-label')).toContain('home.rapidai.tech');
    });

    it('opens a collapsed directory when its task becomes active, and keeps it collapsed when the pair is split', () => {
        const source = { ...baseProject, id: 'code-a', name: '编程开发测试', project_path: 'D:/work/tasks/a', working_dir: 'F:/test-prog', tags: ['coding_dev'], created_at: '2026-10-14T10:00:00Z' };
        const copy = { ...baseProject, id: 'code-b', name: '（副本）编程开发测试', project_path: 'D:/work/tasks/b', working_dir: 'F:/test-prog', tags: ['coding_dev', 'task_copy'], created_at: '2026-10-15T10:00:00Z' };
        const collapseKey = 'coding:0:local:f:/test-prog';
        localStorage.setItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY, JSON.stringify([collapseKey]));
        const view = renderTaskManagement({ lang: 'zh', tasks: [source, copy] });
        expect(screen.getByTestId('task-workdir-folder').getAttribute('data-expanded')).toBe('false');

        view.rerenderWith({ activeAssistantTask: { projectPath: source.project_path } });
        expect(screen.getByTestId('task-workdir-folder').getAttribute('data-expanded')).toBe('true');
        expect(screen.getByText('编程开发测试')).toBeTruthy();

        localStorage.setItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY, JSON.stringify([collapseKey]));
        view.rerenderWith({
            tasks: [source],
            activeAssistantTask: { projectPath: source.project_path },
        });
        expect(screen.queryByTestId('task-workdir-folder')).toBeNull();
        expect(screen.getByText('编程开发测试')).toBeTruthy();
        expect(JSON.parse(localStorage.getItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY) || '[]')).toEqual([collapseKey]);
    });

    it('moves a task into a collapsed Archive folder and restores it to its home folder', () => {
        expect(taskHomeFolderKind(chat)).toBe('session');
        expect(taskHomeFolderKind(coding)).toBe('coding');
        expect(normalizeTaskFolderOrder(['archive', 'coding', 'nope', 'coding'])).toEqual(['coding', 'session']);
        expect(reorderTaskListFolders(['archive', 'session', 'coding'], 'archive', 'session')).toEqual(['session', 'coding']);
        expect(reorderTaskListFolders(['session', 'coding'], 'coding', 'archive')).toEqual(['session', 'coding']);
        const archived = new Set([taskOrderKey(coding)]);
        expect(taskListFolderKind(coding, archived)).toBe('archive');
        expect(taskListFolderKind(chat, archived)).toBe('session');
        expect(groupTasksIntoFolders([coding, chat, remote], ['coding', 'session'], archived).map(folder => folder.kind)).toEqual(['coding', 'session', 'archive']);

        const codingMenu = {
            x: 12,
            y: 24,
            projectPath: coding.project_path,
            name: coding.name,
            pinned: false,
            tags: coding.tags,
            orderKey: taskOrderKey(coding),
            archived: false,
        };
        const view = renderTaskManagement({
            lang: 'zh',
            tasks: [chat, coding, remote],
            taskContextMenu: codingMenu,
        });

        const menuItems = () => [...screen.getByTestId('task-context-menu').querySelectorAll('[role="menuitem"]')].map(item => item.getAttribute('data-testid'));
        expect(menuItems()).toContain('task-context-archive');
        expect(menuItems()).toContain('task-context-remove');
        fireEvent.click(screen.getByTestId('task-context-archive'));

        expect(screen.queryByText('Coding feature')).toBeNull();
        expect(within(screen.getByTestId('task-folder-coding')).getByText('Remote fix')).toBeTruthy();
        expect(within(screen.getByTestId('task-folder-session')).getByText('Design a site')).toBeTruthy();
        const archive = screen.getByTestId('task-folder-archive');
        expect(archive.getAttribute('data-expanded')).toBe('false');
        expect(within(archive).getByText('归档')).toBeTruthy();
        expect(archive.querySelector('.stsm-task-folder__count')?.textContent).toBe('1');
        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding', 'task-folder-archive']);
        expect(screen.getByTestId('task-folder-toggle-archive').classList.contains('is-draggable')).toBe(false);
        expect(JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]')).toEqual([taskOrderKey(coding)]);
        expect(JSON.parse(localStorage.getItem(TASK_FOLDER_ORDER_STORAGE_KEY) || '[]')).toEqual([]);

        fireEvent.click(screen.getByTestId('task-folder-toggle-archive'));
        expect(archive.getAttribute('data-expanded')).toBe('true');
        expect(within(archive).getByText('Coding feature')).toBeTruthy();
        expect(localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY)).toBe('1');

        view.rerenderWith({
            taskContextMenu: { ...codingMenu, archived: true },
        });
        expect(menuItems()).toEqual(['task-context-restore', 'task-context-properties', 'task-context-remove']);
        fireEvent.click(screen.getByTestId('task-context-restore'));
        expect(screen.queryByTestId('task-folder-archive')).toBeNull();
        expect(within(screen.getByTestId('task-folder-coding')).getByText('Coding feature')).toBeTruthy();
        expect(within(screen.getByTestId('task-folder-coding')).getByText('Remote fix')).toBeTruthy();
        expect(JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]')).toEqual([]);
    });

    it('keeps Archive collapsed, last, and immovable across a reload', () => {
        const extra = { ...chat, id: 'chat-2', name: 'Notes', project_path: 'D:/work/tasks/notes' };
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat)]));
        localStorage.setItem(TASK_FOLDER_ORDER_STORAGE_KEY, JSON.stringify(['archive', 'session', 'coding']));
        const setTaskContextMenu = vi.fn();
        renderTaskManagement({ lang: 'zh', tasks: [chat, extra, coding], setTaskContextMenu });

        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding', 'task-folder-archive']);
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Design a site')).toBeNull();
        expect(screen.getByTestId('task-folder-toggle-archive').classList.contains('is-draggable')).toBe(false);
        expect(screen.getByTestId('task-folder-toggle-session').classList.contains('is-draggable')).toBe(true);

        fireEvent.click(screen.getByTestId('task-folder-toggle-archive'));
        const archivedRow = within(screen.getByTestId('task-folder-archive')).getByText('Design a site').closest('.sidebar-task-row') as HTMLElement;
        fireEvent.contextMenu(archivedRow, { clientX: 30, clientY: 40 });
        expect(setTaskContextMenu).toHaveBeenCalledWith(expect.objectContaining({
            archived: true,
            orderKey: taskOrderKey(chat),
            projectPath: chat.project_path,
        }));

        const sessionRow = within(screen.getByTestId('task-folder-session')).getByText('Notes').closest('.sidebar-task-row') as HTMLElement;
        fireEvent.contextMenu(sessionRow, { clientX: 32, clientY: 48 });
        expect(setTaskContextMenu).toHaveBeenLastCalledWith(expect.objectContaining({
            archived: false,
            orderKey: taskOrderKey(extra),
        }));

        fireEvent.pointerDown(screen.getByTestId('task-folder-toggle-archive'), { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId('task-folder-session'), { pointerId: 1, clientX: 30, clientY: 60 });
        fireEvent.pointerUp(screen.getByTestId('task-folder-session'), { pointerId: 1, clientX: 30, clientY: 60 });
        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding', 'task-folder-archive']);

        fireEvent.pointerDown(screen.getByTestId('task-folder-toggle-coding'), { button: 0, pointerId: 2, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId('task-folder-archive'), { pointerId: 2, clientX: 30, clientY: 60 });
        expect(screen.getByTestId('task-folder-archive').hasAttribute('data-folder-drop-target')).toBe(false);
        fireEvent.pointerUp(screen.getByTestId('task-folder-archive'), { pointerId: 2, clientX: 30, clientY: 60 });
        expect(folderOrder()).toEqual(['task-folder-session', 'task-folder-coding', 'task-folder-archive']);

        fireEvent.pointerDown(screen.getByTestId('task-folder-toggle-coding'), { button: 0, pointerId: 3, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId('task-folder-session'), { pointerId: 3, clientX: 30, clientY: 60 });
        fireEvent.pointerUp(screen.getByTestId('task-folder-session'), { pointerId: 3, clientX: 30, clientY: 60 });
        expect(folderOrder()).toEqual(['task-folder-coding', 'task-folder-session', 'task-folder-archive']);
        expect(JSON.parse(localStorage.getItem(TASK_FOLDER_ORDER_STORAGE_KEY) || '[]')).toEqual(['coding', 'session']);
    });

    it('opens a collapsed home folder when a task is restored into it', () => {
        const extra = { ...chat, id: 'chat-2', name: 'Notes', project_path: 'D:/work/tasks/notes' };
        localStorage.setItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY, JSON.stringify(['session']));
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat)]));
        renderTaskManagement({
            lang: 'zh',
            tasks: [chat, extra, coding],
            taskContextMenu: {
                x: 8,
                y: 16,
                projectPath: chat.project_path,
                name: chat.name,
                pinned: false,
                tags: chat.tags,
                orderKey: taskOrderKey(chat),
                archived: true,
            },
        });
        expect(screen.getByTestId('task-folder-session').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Notes')).toBeNull();

        fireEvent.click(screen.getByTestId('task-context-restore'));

        expect(screen.getByTestId('task-folder-session').getAttribute('data-expanded')).toBe('true');
        expect(within(screen.getByTestId('task-folder-session')).getByText('Design a site')).toBeTruthy();
        expect(within(screen.getByTestId('task-folder-session')).getByText('Notes')).toBeTruthy();
        expect(screen.queryByTestId('task-folder-archive')).toBeNull();
        expect(JSON.parse(localStorage.getItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY) || '[]')).toEqual([]);
    });

    it('opens a collapsed directory when a task is restored into it', () => {
        const archivedChat = { ...chat, working_dir: 'D:/work/site' };
        const extra = { ...chat, id: 'chat-2', name: 'Notes', project_path: 'D:/work/tasks/notes', working_dir: 'D:/work/site' };
        const identity = taskWorkingDirectoryIdentity(archivedChat);
        const collapseKey = taskWorkdirCollapseKey('session', identity?.key || '');
        localStorage.setItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY, JSON.stringify([collapseKey]));
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(archivedChat)]));
        renderTaskManagement({
            lang: 'zh',
            tasks: [archivedChat, extra, coding],
            taskContextMenu: {
                x: 8,
                y: 16,
                projectPath: archivedChat.project_path,
                name: archivedChat.name,
                pinned: false,
                tags: archivedChat.tags,
                workingDir: archivedChat.working_dir,
                orderKey: taskOrderKey(archivedChat),
                archived: true,
            },
        });
        expect(screen.queryByTestId('task-workdir-folder')).toBeNull();
        expect(screen.queryByText('Design a site')).toBeNull();
        expect(screen.getByText('Notes')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-context-restore'));

        const workdir = screen.getByTestId('task-workdir-folder');
        expect(workdir.getAttribute('data-expanded')).toBe('true');
        expect(within(workdir).getByText('Design a site')).toBeTruthy();
        expect(within(workdir).getByText('Notes')).toBeTruthy();
        expect(JSON.parse(localStorage.getItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY) || '[]')).toEqual([]);
    });

    it('keeps the Archive menu next to the pointer', () => {
        const previousHeight = window.innerHeight;
        Object.defineProperty(window, 'innerHeight', { configurable: true, value: 480 });
        try {
            renderTaskManagement({
                lang: 'zh',
                tasks: [chat],
                taskContextMenu: {
                    x: 24,
                    y: 460,
                    projectPath: chat.project_path,
                    name: chat.name,
                    pinned: false,
                    tags: chat.tags,
                    orderKey: taskOrderKey(chat),
                    archived: true,
                },
            });
            const menuEl = screen.getByTestId('task-context-menu');
            const itemCount = menuEl.querySelectorAll('[role="menuitem"]').length;
            // The reserve follows the items actually shown (contextMenuPosition):
            // the menu bottoms out just above the viewport edge instead of
            // jumping a full stale menu-height above the pointer. With y=460 on
            // a 480px viewport the clamp is what decides `top`.
            const menuHeight = Math.min(480 - 16, 8 + itemCount * 32);
            expect(Number.parseFloat(menuEl.style.top)).toBe(480 - menuHeight);
        } finally {
            Object.defineProperty(window, 'innerHeight', { configurable: true, value: previousHeight });
        }
    });

    it('scrolls the Archive folder into view without opening it', () => {
        const original = HTMLElement.prototype.scrollIntoView;
        const scrollIntoView = vi.fn();
        HTMLElement.prototype.scrollIntoView = scrollIntoView;
        try {
            renderTaskManagement({
                lang: 'zh',
                tasks: [chat, coding],
                taskContextMenu: {
                    x: 8,
                    y: 16,
                    projectPath: chat.project_path,
                    name: chat.name,
                    pinned: false,
                    tags: chat.tags,
                    orderKey: taskOrderKey(chat),
                },
            });
            fireEvent.click(screen.getByTestId('task-context-archive'));
            const archive = screen.getByTestId('task-folder-archive');
            expect(archive.getAttribute('data-expanded')).toBe('false');
            const scrolled = scrollIntoView.mock.instances.find(node => (
                node instanceof HTMLElement && node.getAttribute('data-testid') === 'task-folder-toggle-archive'
            ));
            expect(scrolled).toBeTruthy();
        } finally {
            HTMLElement.prototype.scrollIntoView = original;
        }
    });

    it('scrolls the archived row when Archive is already open', () => {
        const original = HTMLElement.prototype.scrollIntoView;
        const scrollIntoView = vi.fn();
        HTMLElement.prototype.scrollIntoView = scrollIntoView;
        try {
            localStorage.setItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY, '1');
            renderTaskManagement({
                lang: 'zh',
                tasks: [chat, coding],
                taskContextMenu: {
                    x: 8,
                    y: 16,
                    projectPath: chat.project_path,
                    name: chat.name,
                    pinned: false,
                    tags: chat.tags,
                    orderKey: taskOrderKey(chat),
                },
            });
            fireEvent.click(screen.getByTestId('task-context-archive'));
            const scrolled = scrollIntoView.mock.instances.find(node => (
                node instanceof HTMLElement && node.getAttribute('data-task-order-key') === taskOrderKey(chat)
            ));
            expect(scrolled).toBeTruthy();
            expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('true');
        } finally {
            HTMLElement.prototype.scrollIntoView = original;
        }
    });

    it('shows archived tasks when a filter leaves only Archive', () => {
        const done = { ...chat, has_output: true };
        const doneCoding = { ...coding, has_output: true };
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(done)]));
        const view = renderTaskManagement({ lang: 'zh', tasks: [done, doneCoding] });
        fireEvent.click(screen.getByTestId('task-filter-completed'));
        expect(screen.getByTestId('task-folder-coding')).toBeTruthy();
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Design a site')).toBeNull();

        view.rerenderWith({ tasks: [done, coding] });
        const archive = screen.getByTestId('task-folder-archive');
        expect(archive.getAttribute('data-expanded')).toBe('true');
        expect(within(archive).getByText('Design a site')).toBeTruthy();
        expect(screen.queryByTestId('task-folder-coding')).toBeNull();
        expect(localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY)).not.toBe('1');

        fireEvent.click(screen.getByTestId('task-folder-toggle-archive'));
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Design a site')).toBeNull();
        expect(localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY)).not.toBe('1');

        fireEvent.click(screen.getByTestId('task-folder-toggle-archive'));
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('true');
        expect(screen.getByText('Design a site')).toBeTruthy();
        expect(localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY)).not.toBe('1');

        fireEvent.click(screen.getByTestId('task-filter-all'));
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('false');
        expect(within(screen.getByTestId('task-folder-coding')).getByText('Coding feature')).toBeTruthy();
    });

    it('collapses an already open Archive for real when a filter leaves only Archive', () => {
        const done = { ...chat, has_output: true };
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(done)]));
        localStorage.setItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY, '1');
        renderTaskManagement({ lang: 'zh', tasks: [done, coding] });
        fireEvent.click(screen.getByTestId('task-filter-completed'));
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('true');
        expect(screen.getByText('Design a site')).toBeTruthy();

        fireEvent.click(screen.getByTestId('task-folder-toggle-archive'));
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('false');
        expect(screen.queryByText('Design a site')).toBeNull();
        expect(localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY)).toBe('0');

        fireEvent.click(screen.getByTestId('task-folder-toggle-archive'));
        expect(screen.getByTestId('task-folder-archive').getAttribute('data-expanded')).toBe('true');
        expect(screen.getByText('Design a site')).toBeTruthy();
        expect(localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY)).toBe('1');
    });

    it('scrolls the restored task into view', () => {
        const original = HTMLElement.prototype.scrollIntoView;
        const scrollIntoView = vi.fn();
        HTMLElement.prototype.scrollIntoView = scrollIntoView;
        try {
            localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat)]));
            renderTaskManagement({
                lang: 'zh',
                tasks: [chat, coding],
                taskContextMenu: {
                    x: 8,
                    y: 16,
                    projectPath: chat.project_path,
                    name: chat.name,
                    pinned: false,
                    tags: chat.tags,
                    orderKey: taskOrderKey(chat),
                    archived: true,
                },
            });
            fireEvent.click(screen.getByTestId('task-context-restore'));
            const scrolled = scrollIntoView.mock.instances.find(node => (
                node instanceof HTMLElement && node.getAttribute('data-task-order-key') === taskOrderKey(chat)
            ));
            expect(scrolled).toBeTruthy();
        } finally {
            HTMLElement.prototype.scrollIntoView = original;
        }
    });

    it('deletes an archived task from its menu', async () => {
        const hideTask = vi.fn().mockResolvedValue(undefined);
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat)]));
        localStorage.setItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY, '1');
        const view = renderTaskManagement({
            tasks: [chat, coding],
            hideTask,
            taskContextMenu: {
                x: 8,
                y: 16,
                projectPath: chat.project_path,
                name: chat.name,
                pinned: false,
                tags: chat.tags,
                orderKey: taskOrderKey(chat),
                archived: true,
            },
        });
        expect([...screen.getByTestId('task-context-menu').querySelectorAll('[role="menuitem"]')].map(item => item.getAttribute('data-testid'))).toEqual([
            'task-context-restore',
            'task-context-properties',
            'task-context-remove',
        ]);
        expect(screen.getByText('Design a site')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-context-remove'));
        await confirmRemoveDialog();
        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(chat.project_path, undefined, true));
        expect(JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]')).toEqual([taskOrderKey(chat)]);
        expect(screen.queryByTestId('task-folder-archive')).toBeNull();
        expect(screen.queryByText('Design a site')).toBeNull();
        expect(screen.getByText('Coding feature')).toBeTruthy();

        view.rerenderWith({ tasks: [coding] });
        expect(JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]')).toEqual([]);
        view.rerenderWith({ tasks: [chat, coding] });
        expect(within(screen.getByTestId('task-folder-session')).getByText('Design a site')).toBeTruthy();
    });

    it('drops archive membership when that task is deleted', async () => {
        const hideTask = vi.fn().mockResolvedValue(undefined);
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat), taskOrderKey(coding)]));
        renderTaskManagement({
            tasks: [chat, coding],
            hideTask,
            taskContextMenu: {
                x: 8,
                y: 16,
                projectPath: chat.project_path,
                name: chat.name,
                pinned: false,
                tags: chat.tags,
                orderKey: taskOrderKey(chat),
            },
        });
        fireEvent.click(screen.getByTestId('task-context-remove'));
        await confirmRemoveDialog();
        await waitFor(() => expect(hideTask).toHaveBeenCalledWith(chat.project_path, undefined, true));
        expect(JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]')).toEqual([taskOrderKey(chat), taskOrderKey(coding)]);
        expect(screen.queryByText('Design a site')).toBeNull();
    });

    it('keeps archive membership when deletion is refused', async () => {
        const hideTask = vi.fn().mockResolvedValue(false);
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat)]));
        renderTaskManagement({
            tasks: [chat, coding],
            hideTask,
            taskContextMenu: {
                x: 8,
                y: 16,
                projectPath: chat.project_path,
                name: chat.name,
                pinned: false,
                tags: chat.tags,
                orderKey: taskOrderKey(chat),
            },
        });
        fireEvent.click(screen.getByTestId('task-context-remove'));
        await confirmRemoveDialog();
        await waitFor(() => expect(hideTask).toHaveBeenCalled());
        expect(JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]')).toEqual([taskOrderKey(chat)]);
    });

    it('restores a chat from Archive into Sessions', () => {
        const menu = {
            x: 8,
            y: 16,
            projectPath: chat.project_path,
            name: chat.name,
            pinned: false,
            tags: chat.tags,
            orderKey: taskOrderKey(chat),
            archived: true,
        };
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([taskOrderKey(chat)]));
        renderTaskManagement({
            lang: 'zh',
            tasks: [chat, coding],
            taskContextMenu: menu,
        });
        expect([...screen.getByTestId('task-context-menu').querySelectorAll('[role="menuitem"]')].map(item => item.textContent)).toEqual(['恢复', '属性', '删除']);
        fireEvent.click(screen.getByTestId('task-context-restore'));
        expect(screen.queryByTestId('task-folder-archive')).toBeNull();
        expect(within(screen.getByTestId('task-folder-session')).getByText('Design a site')).toBeTruthy();
        expect(within(screen.getByTestId('task-folder-coding')).getByText('Coding feature')).toBeTruthy();
    });

    it('carries the managed execution directory into the row context menu', () => {
        const setTaskContextMenu = vi.fn();
        const sandboxTask = { ...chat, execution_dir: 'D:/work/tasks/chat/workspace' };
        renderTaskManagement({ lang: 'zh', tasks: [sandboxTask], setTaskContextMenu });
        const row = within(screen.getByTestId('task-folder-session')).getByText('Design a site').closest('.sidebar-task-row') as HTMLElement;
        fireEvent.contextMenu(row, { clientX: 12, clientY: 16 });
        expect(setTaskContextMenu).toHaveBeenCalledWith(expect.objectContaining({
            projectPath: sandboxTask.project_path,
            workingDir: undefined,
            executionDir: 'D:/work/tasks/chat/workspace',
        }));
    });
});

describe('task properties menu item', () => {
    it('opens the 属性 dialog with the row record fields and the estimated token count', async () => {
        getTaskTokenUsageMock.mockResolvedValueOnce({ project_path: 'D:/work/tasks/code', estimated_tokens: 12345 });
        renderTaskManagement({
            lang: 'zh',
            tasks: [{ ...baseProject, name: 'Coding feature', project_path: 'D:/work/tasks/code' }],
            taskContextMenu: {
                x: 12,
                y: 24,
                projectPath: 'D:/work/tasks/code',
                name: 'Coding feature',
                storedName: '移植 GUI framework 到 Go 语言',
                pinned: false,
                workingDir: 'D:/work/tasks/code',
                executionDir: 'D:/work/tasks/code/workspace',
                // No timezone offset: parsed as local time, so the rendered
                // clock does not depend on the runner's zone.
                createdAt: '2026-12-18T07:15:00',
                lastActivity: '2026-12-18T09:30:00',
                statusLabel: '进行中',
                archived: false,
            },
        });

        // 属性 sits at the inspect/mutate boundary: after the row's informational
        // items (renamed/复制/打开目录), before the state changers (置顶/归档/删除).
        const labels = [...screen.getByTestId('task-context-menu').querySelectorAll('[role="menuitem"]')].map(item => item.textContent);
        expect(labels).toContain('属性');
        expect(labels.indexOf('属性')).toBeGreaterThan(labels.indexOf('打开目录'));
        expect(labels.indexOf('属性')).toBeLessThan(labels.indexOf('置顶'));
        fireEvent.click(screen.getByTestId('task-context-properties'));

        await waitFor(() => expect(screen.getByTestId('task-properties-dialog')).toBeTruthy());
        expect(getTaskTokenUsageMock).toHaveBeenCalledWith('D:/work/tasks/code');
        expect(screen.getByTestId('task-properties-value-name').textContent).toBe('移植 GUI framework 到 Go 语言');
        expect(screen.getByTestId('task-properties-value-dir').textContent).toBe('D:/work/tasks/code');
        expect(screen.getByTestId('task-properties-value-status').textContent).toBe('进行中');
        expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('12,345（估算）');
        expect(screen.getByTestId('task-properties-value-created').textContent).toBe('2026-12-18 07:15');
        expect(screen.getByTestId('task-properties-value-last-run').textContent).toBe('2026-12-18 09:30');

        fireEvent.click(screen.getByTestId('task-properties-ok'));
        await waitFor(() => expect(screen.queryByTestId('task-properties-dialog')).toBeNull());
    });

    it('shows a dash when the token usage lookup fails', async () => {
        getTaskTokenUsageMock.mockRejectedValueOnce(new Error('boom'));
        renderTaskManagement({
            lang: 'zh',
            tasks: [baseProject],
            taskContextMenu: { x: 10, y: 20, projectPath: baseProject.project_path, name: baseProject.name, pinned: false },
        });
        fireEvent.click(screen.getByTestId('task-context-properties'));
        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('—'));
    });
});

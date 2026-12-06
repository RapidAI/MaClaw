/**
 * Merged preview header: the panel header hosts the refresh button and the
 * workspace tree's own header row is suppressed (empty-files view).
 */
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { CodePreviewPanel, lightCodePreviewTheme } from '../CodePreviewPanel';
import { __resetWorkspaceDirectoryCacheForTests } from '../CodePreviewWorkspace';
import { __resetCloudAgentWorkspaceDownloadsForTests } from '../remoteWorkspaceDownload';
import { __resetCloudWorkspaceDisplayNamesForTests } from '../codingTaskMode';

const getDirectory = vi.fn(async () => ({ root: 'C:/proj', entries: [{ name: 'a.go', path: 'a.go', is_dir: false }] }));
const downloadCloudAgentWorkspace = vi.fn(async (..._args: unknown[]) => 'D:/out/task.tar.gz');
const cloudEntitlement = vi.fn(async () => ({ workspaces: [] as Array<{ id: string; name: string }> }));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetCodingWorkbenchDirectory: () => getDirectory(),
    GetCodingWorkbenchFilePreview: vi.fn(async () => ({ path: 'a.go', content: '', language: 'go' })),
    GetCodingWorkbenchEntryProperties: vi.fn(async () => ({})),
    IsCodingWorkbenchVSCodeAvailable: vi.fn(async () => false),
    OpenCodingWorkbenchFileInVSCode: vi.fn(async () => false),
    OpenCodingWorkbenchFileLocally: vi.fn(async () => undefined),
    DownloadCodingWorkbenchEntry: vi.fn(async () => ''),
    DownloadCloudAgentWorkspace: (...args: unknown[]) => downloadCloudAgentWorkspace(...args),
    DeleteCodingWorkbenchEntry: vi.fn(async () => undefined),
    CloudWorkspaceEntitlement: () => cloudEntitlement(),
    PreviewTaskResultFile: vi.fn(async () => ({ kind: 'pdf' })),
    PptxPreviewEnsure: vi.fn(async () => ({ images: [] })),
    PptxSlideThumbnailDataURL: vi.fn(async () => ''),
    AIAssistantAttachmentFullDataURL: vi.fn(async () => ''),
}));

vi.mock('../../CustomDialog', () => ({
    useDialog: () => ({
        showAlert: vi.fn(),
        showConfirm: vi.fn(async () => true),
        showPrompt: vi.fn(),
    }),
}));

beforeEach(() => {
    __resetCloudAgentWorkspaceDownloadsForTests();
    getDirectory.mockClear();
    downloadCloudAgentWorkspace.mockClear();
    downloadCloudAgentWorkspace.mockResolvedValue('D:/out/task.tar.gz');
    cloudEntitlement.mockReset();
    cloudEntitlement.mockResolvedValue({ workspaces: [] });
    __resetWorkspaceDirectoryCacheForTests();
    __resetCloudWorkspaceDisplayNamesForTests();
});

function renderPanel(extra: Record<string, unknown> = {}) {
    return render(
        <CodePreviewPanel
            files={new Map()}
            activeFilePath=""
            onSelectFile={vi.fn()}
            onClose={vi.fn()}
            theme={lightCodePreviewTheme}
            lang="zh-Hans"
            projectPath="cloud-task"
            {...extra}
        />,
    );
}

describe('CodePreviewPanel merged header', () => {
    it('cloud mode: header hosts the only refresh button and suppresses the workspace row', async () => {
        renderPanel({ cloudMode: true });
        expect(await screen.findByText('a.go')).toBeTruthy();
        expect(screen.getAllByRole('button', { name: '刷新云端文件' })).toHaveLength(1);
        expect(screen.queryByTestId('code-preview-workspace-root-label')).toBeNull();
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(1));
        fireEvent.click(screen.getByTestId('code-preview-header-refresh'));
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(2));
        expect(screen.queryByTestId('code-preview-header-download')).toBeNull();
    });

    it('cloud agent: download sits before refresh and packs the workspace', async () => {
        const instanceId = `cag_${'cd'.repeat(16)}`;
        renderPanel({
            cloudMode: true,
            projectPath: `cloud-agent:${instanceId}`,
            cloudDownloadName: '俄罗斯方块',
        });
        expect(await screen.findByText('a.go')).toBeTruthy();
        const download = screen.getByTestId('code-preview-header-download');
        const refresh = screen.getByTestId('code-preview-header-refresh');
        expect(download.textContent).toBe('下载');
        expect(download.compareDocumentPosition(refresh) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(screen.queryByTestId('code-preview-workspace-download-all')).toBeNull();
        expect(screen.getAllByRole('button', { name: '刷新云端文件' })).toHaveLength(1);
        fireEvent.click(download);
        await waitFor(() => expect(downloadCloudAgentWorkspace).toHaveBeenCalledWith(instanceId, '俄罗斯方块'));
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent).toContain('已保存到 D:/out/task.tar.gz');
        cleanup();
        renderPanel({
            cloudMode: true,
            lang: 'zh-Hant',
            projectPath: `cloud-agent:${instanceId}`,
            cloudDownloadName: '俄罗斯方块',
        });
        expect((await screen.findByTestId('code-preview-header-download')).textContent).toBe('下載');
        expect(screen.getByRole('button', { name: '重新整理雲端檔案' }).textContent).toBe('重新整理');
        expect(screen.getByTestId('code-preview-header').textContent).toContain('雲端工作區');
    });

    it('local mode: header shows the working directory path and refresh reloads the tree', async () => {
        renderPanel({ projectPath: 'F:/test-prog' });
        expect(await screen.findByText('a.go')).toBeTruthy();
        expect(screen.getByTestId('code-preview-header').textContent).toContain('F:/test-prog');
        expect(screen.getAllByRole('button', { name: '刷新工作目录' })).toHaveLength(1);
        expect(screen.queryByTestId('code-preview-workspace-root-label')).toBeNull();
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(1));
        fireEvent.click(screen.getByTestId('code-preview-header-refresh'));
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(2));
    });

    it('dismisses the panel entirely when there is no project path', () => {
        // An empty preview without a workspace is dismissed outright instead of
        // rendering a disabled header — see shouldDismissEmptyPreviewWithoutWorkspace.
        renderPanel({ projectPath: undefined });
        expect(screen.queryByTestId('code-preview-header-refresh')).toBeNull();
    });
});

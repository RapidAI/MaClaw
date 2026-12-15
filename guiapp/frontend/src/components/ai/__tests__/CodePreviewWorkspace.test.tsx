import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { dismissCloudAgentPreviewOpens } from '../cloudAgentVisualPreview';
import { __resetWorkspaceDirectoryCacheForTests, CodePreviewWorkspace, isLikelyBinaryName, isLocalDiskPath, workspaceErrorMessage, workspaceFileIconKind, workspaceVisualAbsPath } from '../CodePreviewWorkspace';
import { __resetCloudAgentWorkspaceDownloadsForTests } from '../remoteWorkspaceDownload';

const getDirectory = vi.fn();
const getFilePreview = vi.fn();
const getEntryProperties = vi.fn();
const isVSCodeAvailable = vi.fn();
const openFileInVSCode = vi.fn();
const downloadEntry = vi.fn();
const downloadWorkspace = vi.fn();
const openLocally = vi.fn();
const deleteEntry = vi.fn();
const showConfirm = vi.fn(async (..._args: unknown[]) => true);

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetCodingWorkbenchDirectory: (...args: unknown[]) => getDirectory(...args),
    GetCodingWorkbenchFilePreview: (...args: unknown[]) => getFilePreview(...args),
    GetCodingWorkbenchEntryProperties: (...args: unknown[]) => getEntryProperties(...args),
    IsCodingWorkbenchVSCodeAvailable: (...args: unknown[]) => isVSCodeAvailable(...args),
    OpenCodingWorkbenchFileInVSCode: (...args: unknown[]) => openFileInVSCode(...args),
    OpenCodingWorkbenchFileLocally: (...args: unknown[]) => openLocally(...args),
    DownloadCodingWorkbenchEntry: (...args: unknown[]) => downloadEntry(...args),
    DownloadCloudAgentWorkspace: (...args: unknown[]) => downloadWorkspace(...args),
    DeleteCodingWorkbenchEntry: (...args: unknown[]) => deleteEntry(...args),
}));

vi.mock('../../CustomDialog', () => ({
    useDialog: () => ({
        showAlert: vi.fn(),
        showConfirm: (...args: unknown[]) => showConfirm(...args),
        showPrompt: vi.fn(),
    }),
}));

async function withCloudWorkspacePrepare(prepare: (...args: unknown[]) => unknown, run: () => Promise<void>) {
    const previous = (window as unknown as { go?: unknown }).go;
    (window as unknown as { go: unknown }).go = { main: { App: { PrepareCloudWorkspacePreviewFile: prepare } } };
    try {
        await run();
    } finally {
        (window as unknown as { go?: unknown }).go = previous;
    }
}

const theme = {
    bg: '#fff', text: '#182230', textMuted: '#607080', border: '#d8dee8', lineNumBg: '#f8fafc', lineNumText: '#94a3b8',
    tabBg: '#f8fafc', tabActiveBg: '#fff', tabActiveText: '#123b65', tabHoverBg: '#eef2f7', diffAddBg: '#eef7f2',
    diffAddText: '#3f685b', diffDeleteBg: '#fff0ef', diffDeleteText: '#c43d34', syntaxKeyword: '#2f5f98',
    syntaxString: '#4f7f6f', syntaxComment: '#64748b', syntaxNumber: '#2f5f98', syntaxFunction: '#334155', syntaxType: '#2f5f98', syntaxOperator: '#334155',
};

beforeEach(() => {
    __resetCloudAgentWorkspaceDownloadsForTests();
    __resetWorkspaceDirectoryCacheForTests();
    getDirectory.mockReset();
    getFilePreview.mockReset();
    getEntryProperties.mockReset();
    isVSCodeAvailable.mockReset();
    isVSCodeAvailable.mockResolvedValue(false);
    openFileInVSCode.mockReset();
    downloadEntry.mockReset();
    downloadEntry.mockResolvedValue('');
    downloadWorkspace.mockReset();
    downloadWorkspace.mockResolvedValue('');
    openLocally.mockReset();
    openLocally.mockResolvedValue(undefined);
    deleteEntry.mockReset();
    deleteEntry.mockResolvedValue(undefined);
    showConfirm.mockReset();
    showConfirm.mockResolvedValue(true);
});

afterEach(() => {
    cleanup();
    __resetCloudAgentWorkspaceDownloadsForTests();
    __resetWorkspaceDirectoryCacheForTests();
});

describe('CodePreviewWorkspace hidden entries', () => {
    it('clears the previous local tree as soon as the working directory changes', async () => {
        let resolveNew: ((value: unknown) => void) | undefined;
        getDirectory
            .mockResolvedValueOnce({ root: 'C:/old-project', entries: [{ name: 'old.go', path: 'old.go', is_dir: false }] })
            .mockImplementationOnce(() => new Promise((resolve) => { resolveNew = resolve; }));
        const view = render(<CodePreviewWorkspace projectPath="local-task" refreshToken={0} resetOnRefresh lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        await screen.findByText('old.go');

        view.rerender(<CodePreviewWorkspace projectPath="local-task" refreshToken={1} resetOnRefresh lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(screen.queryByText('old.go')).toBeNull();
        expect(screen.getByTestId('code-preview-workspace-root-loading')).toBeTruthy();

        resolveNew?.({ root: 'C:/Users/ma139/Desktop/prog-test', entries: [{ name: 'hello.cpp', path: 'hello.cpp', is_dir: false }] });
        expect(await screen.findByText('hello.cpp')).toBeTruthy();
        expect(screen.queryByText('old.go')).toBeNull();
    });

    it('drops stale child listings when the working directory root changes', async () => {
        getDirectory
            .mockResolvedValueOnce({
                root: 'C:/old-project',
                entries: [
                    { name: '.maclaw-tmp', path: '.maclaw-tmp', is_dir: true },
                    { name: 'src', path: 'src', is_dir: true },
                ],
            })
            .mockResolvedValueOnce({ root: 'C:/old-project', path: 'src', entries: [{ name: 'old.go', path: 'src/old.go', is_dir: false }] })
            .mockResolvedValueOnce({
                root: 'C:/Users/ma139/Desktop/prog-test',
                entries: [
                    { name: 'hello.cpp', path: 'hello.cpp', is_dir: false },
                    { name: 'build', path: 'build', is_dir: true },
                ],
            });
        const view = render(<CodePreviewWorkspace projectPath="local-task" refreshToken={0} resetOnRefresh lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.click(await screen.findByTestId('code-preview-workspace-directory'));
        await screen.findByText('old.go');

        view.rerender(<CodePreviewWorkspace projectPath="local-task" refreshToken={1} resetOnRefresh lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('hello.cpp')).toBeTruthy();
        expect(screen.getByText('build')).toBeTruthy();
        expect(screen.queryByText('old.go')).toBeNull();
        expect(screen.queryByText('.maclaw-tmp')).toBeNull();
        expect(getDirectory.mock.calls.filter(call => call[1] === 'src')).toHaveLength(1);
    });

    it('replaces a cached tree when the live working directory root changes', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: 'C:/old-project', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({ root: 'C:/old-project', path: 'src', entries: [{ name: 'old.go', path: 'src/old.go', is_dir: false }] });
        const first = render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.click(await screen.findByTestId('code-preview-workspace-directory'));
        await screen.findByText('old.go');
        first.unmount();

        getDirectory.mockResolvedValueOnce({
            root: 'C:/Users/ma139/Desktop/prog-test',
            entries: [{ name: 'hello.cpp', path: 'hello.cpp', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('hello.cpp')).toBeTruthy();
        expect(screen.queryByText('old.go')).toBeNull();
        expect(screen.queryByText('src')).toBeNull();
    });

    it('does not render dot-prefixed directories from the listing', async () => {
        getDirectory.mockResolvedValue({
            root: 'C:/Users/ma139/Desktop/prog-test',
            entries: [
                { name: '.maclaw-tmp', path: '.maclaw-tmp', is_dir: true },
                { name: '.git', path: '.git', is_dir: true },
                { name: 'hello.cpp', path: 'hello.cpp', is_dir: false },
                { name: 'build', path: 'build', is_dir: true },
            ],
        });
        render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('hello.cpp')).toBeTruthy();
        expect(screen.getByText('build')).toBeTruthy();
        expect(screen.queryByText('.maclaw-tmp')).toBeNull();
        expect(screen.queryByText('.git')).toBeNull();
    });

    it('hides the local cache path in cloud file properties', async () => {
        getDirectory.mockResolvedValueOnce({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'report.md', path: 'report.md', is_dir: false }],
        });
        getEntryProperties.mockResolvedValueOnce({
            name: 'report.md',
            path: 'report.md',
            abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc/report.md',
            is_dir: false,
            size: 128,
            size_known: true,
            modified_at: 1_720_000_000,
            mode: '0644',
            extension: 'md',
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        const properties = await screen.findByTestId('code-preview-workspace-properties');
        expect(properties.textContent).toContain('report.md');
        expect(properties.textContent).not.toContain('完整路径');
        expect(properties.textContent).not.toMatch(/cloud-workspaces/i);
    });

    it('labels a cloud workspace without exposing the local cache path', async () => {
        getDirectory.mockResolvedValueOnce({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: '南京天气预报报告.pdf', path: '南京天气预报报告.pdf', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('云端工作区')).toBeTruthy();
        expect(screen.getByTestId('code-preview-workspace-root-label').textContent).toBe('云端文件');
        expect(screen.queryByTestId('code-preview-workspace-download-all')).toBeNull();
        expect(screen.queryByText(/cloud-workspaces/i)).toBeNull();
        expect(await screen.findByText('南京天气预报报告.pdf')).toBeTruthy();
    });
});

describe('CodePreviewWorkspace cloud agent archive download', () => {
    const instanceId = `cag_${'ab'.repeat(16)}`;

    function renderCloudAgent(extra: Record<string, unknown> = {}) {
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'main.cpp', path: 'main.cpp', is_dir: false }],
        });
        return render(
            <CodePreviewWorkspace
                projectPath={`cloud-agent:${instanceId}`}
                cloudMode
                cloudDownloadName="俄罗斯方块"
                lang="zh-Hans"
                theme={theme}
                onOpenFile={vi.fn()}
                {...extra}
            />,
        );
    }

    it('places Download immediately before Refresh and packs the whole workspace', async () => {
        downloadWorkspace.mockResolvedValue('D:/out/俄罗斯方块.tar.gz');
        renderCloudAgent({ hideTitle: true });
        const download = await screen.findByTestId('code-preview-workspace-download-all');
        const refresh = screen.getByRole('button', { name: '刷新云端文件' });
        expect(download.textContent).toBe('下载');
        expect(download.compareDocumentPosition(refresh) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(screen.queryByText('云端工作区')).toBeNull();
        const header = screen.getByTestId('code-preview-workspace-header');
        expect(header.style.getPropertyValue('--wails-draggable')).toBe('no-drag');
        expect(screen.getByTestId('code-preview-workspace-root-label').style.minWidth).toBe('0px');
        fireEvent.click(download);
        await waitFor(() => expect(downloadWorkspace).toHaveBeenCalledWith(instanceId, '俄罗斯方块'));
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent).toContain('已保存到 D:/out/俄罗斯方块.tar.gz');
    });

    it('stays quiet when the save dialog is cancelled and reports a pack failure', async () => {
        downloadWorkspace.mockResolvedValueOnce('');
        renderCloudAgent();
        fireEvent.click(await screen.findByTestId('code-preview-workspace-download-all'));
        await waitFor(() => expect(downloadWorkspace).toHaveBeenCalledTimes(1));
        expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();

        downloadWorkspace.mockRejectedValueOnce(new Error('云端归档结果无法读取'));
        fireEvent.click(screen.getByTestId('code-preview-workspace-download-all'));
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent).toContain('云端归档结果无法读取');
    });

    it('ignores a second click while the archive is still packing', async () => {
        let resolveDownload: ((value: string) => void) | undefined;
        downloadWorkspace.mockImplementationOnce(() => new Promise((resolve) => { resolveDownload = resolve; }));
        renderCloudAgent();
        const download = await screen.findByTestId('code-preview-workspace-download-all');
        fireEvent.click(download);
        fireEvent.click(download);
        expect(downloadWorkspace).toHaveBeenCalledTimes(1);
        expect(download.textContent).toBe('下载中…');
        resolveDownload?.('D:/out/workspace.tar.gz');
        await waitFor(() => expect(screen.getByTestId('code-preview-workspace-download-all').textContent).toBe('下载'));
    });

    it('hides its own button when the host header owns refresh, and still hands the action up', async () => {
        const ready = vi.fn();
        renderCloudAgent({ hideHeader: true, onDownloadReady: ready });
        expect(await screen.findByText('main.cpp')).toBeTruthy();
        expect(screen.queryByTestId('code-preview-workspace-download-all')).toBeNull();
        await waitFor(() => expect(ready).toHaveBeenCalledWith(expect.any(Function), false));
        const download = ready.mock.calls.at(-1)?.[0] as () => void;
        downloadWorkspace.mockResolvedValue('D:/out/俄罗斯方块.tar.gz');
        await act(async () => {
            download();
            await Promise.resolve();
        });
        await waitFor(() => expect(downloadWorkspace).toHaveBeenCalledWith(instanceId, '俄罗斯方块'));
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent).toContain('已保存到 D:/out/俄罗斯方块.tar.gz');
    });

    it('keeps the same pack when the file list unmounts and comes back', async () => {
        let resolveDownload: ((value: string) => void) | undefined;
        downloadWorkspace.mockImplementationOnce(() => new Promise((resolve) => { resolveDownload = resolve; }));
        const first = renderCloudAgent({ hideTitle: true });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-download-all'));
        await waitFor(() => expect(downloadWorkspace).toHaveBeenCalledTimes(1));
        first.unmount();

        renderCloudAgent({ hideTitle: true });
        const download = await screen.findByTestId('code-preview-workspace-download-all');
        await waitFor(() => expect(download.textContent).toBe('下载中…'));
        fireEvent.click(download);
        expect(downloadWorkspace).toHaveBeenCalledTimes(1);
        resolveDownload?.('D:/out/俄罗斯方块.tar.gz');
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent).toContain('已保存到 D:/out/俄罗斯方块.tar.gz');
    });

    it('caps a long task name used as the archive file name', async () => {
        const longName = `方块${'很'.repeat(90)}`;
        renderCloudAgent({ cloudDownloadName: longName });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-download-all'));
        await waitFor(() => expect(downloadWorkspace).toHaveBeenCalledWith(instanceId, Array.from(longName).slice(0, 80).join('')));
    });

    it('drops a .tar.gz suffix from the task name before the binding appends one', async () => {
        renderCloudAgent({ cloudDownloadName: '俄罗斯方块.TAR.GZ' });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-download-all'));
        await waitFor(() => expect(downloadWorkspace).toHaveBeenCalledWith(instanceId, '俄罗斯方块'));
    });
});

describe('CodePreviewWorkspace merged header', () => {
    it('vertically centers the working-directory title with the refresh button', async () => {
        getDirectory.mockResolvedValueOnce({
            root: 'F:/test-prog',
            entries: [{ name: 'a.go', path: 'a.go', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        const header = await screen.findByTestId('code-preview-workspace-header');
        expect(header.style.display).toBe('flex');
        expect(header.style.alignItems).toBe('center');
        expect(header.style.height).toBe('42px');
        expect(screen.getByRole('button', { name: '刷新工作目录' })).toBeTruthy();
        expect(screen.getByTestId('code-preview-workspace-root-label').textContent).toBe('F:/test-prog');
    });

    it('keeps path and refresh but drops the duplicate title when hideTitle is set', async () => {
        getDirectory.mockResolvedValueOnce({
            root: 'F:/test-prog',
            entries: [{ name: 'a.go', path: 'a.go', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="local-task" hideTitle lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByTestId('code-preview-workspace-root-label')).toBeTruthy();
        expect(screen.getByTestId('code-preview-workspace-root-label').textContent).toBe('F:/test-prog');
        expect(screen.getByRole('button', { name: '刷新工作目录' })).toBeTruthy();
        expect(screen.queryByText('工作目录')).toBeNull();
    });

    it('hides its own header row when hideHeader is set', async () => {
        getDirectory.mockResolvedValueOnce({
            root: 'C:/proj',
            entries: [{ name: 'a.go', path: 'a.go', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="local-task" hideHeader lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('a.go')).toBeTruthy();
        expect(screen.queryByText('工作目录')).toBeNull();
        expect(screen.queryByTestId('code-preview-workspace-root-label')).toBeNull();
        expect(screen.queryByRole('button', { name: '刷新工作目录' })).toBeNull();
    });

    it('exposes refresh and busy state through onRefreshReady', async () => {
        let resolveRefresh: ((value: unknown) => void) | undefined;
        getDirectory
            .mockResolvedValueOnce({ root: 'C:/proj', entries: [{ name: 'a.go', path: 'a.go', is_dir: false }] })
            .mockImplementationOnce(() => new Promise((resolve) => { resolveRefresh = resolve; }));
        const ready = vi.fn();
        render(<CodePreviewWorkspace projectPath="local-task" hideHeader onRefreshReady={ready} lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('a.go')).toBeTruthy();
        const lastCall = () => ready.mock.calls[ready.mock.calls.length - 1];
        const refresh = lastCall()[0] as () => void;
        expect(typeof refresh).toBe('function');
        expect(lastCall()[1]).toBe(false);
        act(() => refresh());
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(2));
        await waitFor(() => expect(lastCall()[1]).toBe(true));
        await act(async () => { resolveRefresh?.({ root: 'C:/proj', entries: [{ name: 'a.go', path: 'a.go', is_dir: false }] }); });
        await waitFor(() => expect(lastCall()[1]).toBe(false));
    });

    it('reloads an open folder on refresh and does not reuse a collapsed folder cache', async () => {
        const listing = (openName: string, shutName: string) => async (_project: unknown, path: unknown) => {
            if (path === 'open') return { root: 'C:/proj', path: 'open', entries: [{ name: openName, path: `open/${openName}`, is_dir: false }] };
            if (path === 'shut') return { root: 'C:/proj', path: 'shut', entries: [{ name: shutName, path: `shut/${shutName}`, is_dir: false }] };
            return {
                root: 'C:/proj',
                entries: [
                    { name: 'open', path: 'open', is_dir: true },
                    { name: 'shut', path: 'shut', is_dir: true },
                ],
            };
        };
        getDirectory.mockImplementation(listing('old-open.txt', 'old-shut.txt'));
        const ready = vi.fn();
        render(<CodePreviewWorkspace projectPath="local-task" hideHeader onRefreshReady={ready} lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        const folderButton = (name: string) => screen.getByText(name).closest('button') as HTMLButtonElement;
        fireEvent.click(await screen.findByText('open'));
        expect(await screen.findByText('old-open.txt')).toBeTruthy();
        fireEvent.click(screen.getByText('shut'));
        expect(await screen.findByText('old-shut.txt')).toBeTruthy();
        fireEvent.click(folderButton('shut'));
        expect(screen.queryByText('old-shut.txt')).toBeNull();

        getDirectory.mockImplementation(listing('new-open.txt', 'new-shut.txt'));
        const refresh = ready.mock.calls[ready.mock.calls.length - 1][0] as () => void;
        act(() => refresh());
        expect(await screen.findByText('new-open.txt')).toBeTruthy();
        expect(screen.queryByText('old-open.txt')).toBeNull();
        fireEvent.click(folderButton('shut'));
        expect(await screen.findByText('new-shut.txt')).toBeTruthy();
        expect(screen.queryByText('old-shut.txt')).toBeNull();
    });
});

describe('workspaceFileIconKind', () => {
    it('assigns distinct SVG badges to common file families', () => {
        expect(workspaceFileIconKind('component.tsx')).toEqual({ badge: 'TS', kind: 'code' });
        expect(workspaceFileIconKind('settings.json')).toEqual({ badge: '{}', kind: 'data' });
        expect(workspaceFileIconKind('README.md')).toEqual({ badge: 'TXT', kind: 'text' });
        expect(workspaceFileIconKind('layout.html')).toEqual({ badge: '<>', kind: 'markup' });
        expect(workspaceFileIconKind('LICENSE')).toEqual({ badge: 'FILE', kind: 'file' });
        expect(workspaceFileIconKind('guide.pdf')).toEqual({ badge: 'PDF', kind: 'file' });
        expect(workspaceFileIconKind('photo.PNG')).toEqual({ badge: 'IMG', kind: 'file' });
    });
});

describe('isLikelyBinaryName', () => {
    it('detects office and archive extensions and ignores missing or trailing dots', () => {
        expect(isLikelyBinaryName('人工智能数学入门教程.pdf')).toBe(true);
        expect(isLikelyBinaryName('notes.PDF')).toBe(true);
        expect(isLikelyBinaryName('pack.tar.gz')).toBe(true);
        expect(isLikelyBinaryName('report.md')).toBe(false);
        expect(isLikelyBinaryName('pdf')).toBe(false);
        expect(isLikelyBinaryName('.pdf')).toBe(false);
        expect(isLikelyBinaryName('file.')).toBe(false);
    });
});

describe('CodePreviewWorkspace context menu', () => {
    it('shows properties for a file from the right-click menu', async () => {
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        getEntryProperties.mockResolvedValue({ name: 'main.go', path: 'main.go', abs_path: '/remote/app/main.go', is_dir: false, size: 1536, size_known: true, modified_at: 1_720_000_000, mode: '0644', extension: 'go' });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        fireEvent.mouseDown(screen.getByTestId('code-preview-workspace-context-properties'));
        expect(screen.getByTestId('code-preview-workspace-context-menu')).toBeTruthy();
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        expect((await screen.findByTestId('code-preview-workspace-properties')).textContent).toContain('main.go');
        expect(screen.getByTestId('code-preview-workspace-properties').textContent).toContain('File');
        expect(screen.getByTestId('code-preview-workspace-properties').textContent).toContain('/remote/app/main.go');
        expect(screen.getByTestId('code-preview-workspace-properties').textContent).toContain('1.5 KB');
        expect(screen.getByTestId('code-preview-workspace-properties').textContent).toContain('0644');
    });

    it('localizes the context menu and file properties in simplified Chinese', async () => {
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        getEntryProperties.mockResolvedValue({ name: 'main.go', path: 'main.go', abs_path: '/remote/app/main.go', is_dir: false, size: 1536, size_known: true, modified_at: 1_720_000_000, mode: '0644', extension: 'go' });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-CN" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-preview').textContent).toBe('预览');
        expect(screen.getByTestId('code-preview-workspace-context-properties').textContent).toBe('属性');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        const properties = await screen.findByTestId('code-preview-workspace-properties');
        expect(properties.textContent).toContain('属性');
        expect(properties.textContent).toContain('名称');
        expect(properties.textContent).toContain('main.go');
        expect(properties.textContent).toContain('类型');
        expect(properties.textContent).toContain('文件 (.go)');
        expect(properties.textContent).toContain('完整路径');
        expect(properties.textContent).toContain('/remote/app/main.go');
        expect(properties.textContent).toContain('修改时间');
        expect(properties.textContent).toContain('权限');
        expect(properties.textContent).toContain('0644');
    });

    it('uses traditional Chinese for the context menu and folder properties', async () => {
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] });
        getEntryProperties.mockResolvedValue({ name: 'src', path: 'src', abs_path: '/remote/app/src', is_dir: true, size_known: false, modified_at: 1_720_000_000, mode: '0755' });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-Hant" theme={theme} onOpenFile={vi.fn()} />);
        const directory = await screen.findByTestId('code-preview-workspace-directory');
        fireEvent.contextMenu(directory, { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-preview').textContent).toBe('預覽資料夾');
        expect(screen.getByTestId('code-preview-workspace-context-properties').textContent).toBe('屬性');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        const properties = await screen.findByTestId('code-preview-workspace-properties');
        expect(properties.textContent).toContain('類型');
        expect(properties.textContent).toContain('資料夾');
        expect(properties.textContent).toContain('完整路徑');
        expect(properties.textContent).toContain('/remote/app/src');
        expect(properties.textContent).toContain('未計算');
        expect(properties.textContent).toContain('權限');
        expect(properties.textContent).toContain('0755');
    });

    it('keeps a distinct properties region while metadata is loading and closes it on request', async () => {
        let resolveProperties: ((value: unknown) => void) | undefined;
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        getEntryProperties.mockImplementationOnce(() => new Promise((resolve) => { resolveProperties = resolve; }));
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        const properties = await screen.findByTestId('code-preview-workspace-properties');
        expect(properties.tagName).toBe('SECTION');
        expect(properties.getAttribute('role')).toBe('region');
        expect(screen.getByRole('status').textContent).toContain('Loading properties');
        fireEvent.click(screen.getByRole('button', { name: 'Close properties' }));
        expect(screen.queryByTestId('code-preview-workspace-properties')).toBeNull();
        resolveProperties?.({ name: 'main.go', path: 'main.go', abs_path: '/remote/app/main.go', is_dir: false, size: 2, size_known: true, mode: '0644' });
    });

    it('opens the context menu from the keyboard and restores focus after Escape', async () => {
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        file.focus();
        fireEvent.keyDown(file, { key: 'ContextMenu' });
        const menu = await screen.findByTestId('code-preview-workspace-context-menu');
        expect(menu.getAttribute('role')).toBe('menu');
        fireEvent.keyDown(window, { key: 'Escape' });
        await waitFor(() => expect(screen.queryByTestId('code-preview-workspace-context-menu')).toBeNull());
        await waitFor(() => expect(document.activeElement).toBe(file));
    });

    it('opens a file from the right-click preview action', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        getFilePreview.mockResolvedValue({ path: 'main.go', abs_path: '/remote/app/main.go', content: 'package main', language: 'go' });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={onOpenFile} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-preview'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({ filePath: 'main.go', content: 'package main' })));
    });

    it('opens a local .docx in the Word preview instead of requesting a text extract', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({ root: 'D:/proj', entries: [{ name: 'brief.docx', path: 'docs/brief.docx', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('brief.docx'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: 'docs/brief.docx',
            fileName: 'brief.docx',
            absPath: 'D:/proj/docs/brief.docx',
            language: 'docx',
            content: '',
        })));
        expect(getFilePreview).not.toHaveBeenCalled();
    });

    it('opens a local .pptx in the slide preview instead of requesting a text preview', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({ root: 'D:/proj', entries: [{ name: 'demo.pptx', path: 'docs/demo.pptx', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        const file = await screen.findByText('demo.pptx');
        fireEvent.click(file);
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: 'docs/demo.pptx',
            fileName: 'demo.pptx',
            absPath: 'D:/proj/docs/demo.pptx',
            language: 'pptx',
        })));
        expect(getFilePreview).not.toHaveBeenCalled();
    });

    it('opens a local PDF in the preview pane instead of requesting a text preview', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/Desktop/LLM中的数学',
            entries: [{ name: '大语言模型中的流形原理与应用-v2.5.0.pdf', path: '大语言模型中的流形原理与应用-v2.5.0.pdf', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="C:/Users/me/.maclaw/data/tasks/task-1" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('大语言模型中的流形原理与应用-v2.5.0.pdf'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: '大语言模型中的流形原理与应用-v2.5.0.pdf',
            fileName: '大语言模型中的流形原理与应用-v2.5.0.pdf',
            absPath: 'C:/Users/me/Desktop/LLM中的数学/大语言模型中的流形原理与应用-v2.5.0.pdf',
            language: 'pdf',
            content: '',
        })));
        expect(getFilePreview).not.toHaveBeenCalled();
    });

    it('opens a local raster image in the image viewer instead of the binary notice', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [{ name: 'shot.png', path: 'assets/shot.png', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('shot.png'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: 'assets/shot.png',
            fileName: 'shot.png',
            absPath: 'D:/proj/assets/shot.png',
            language: 'image',
            content: '',
        })));
        expect(getFilePreview).not.toHaveBeenCalled();
        expect(openLocally).not.toHaveBeenCalled();
    });

    it('opens a local ZIP in the zip preview instead of requesting a text preview', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [{ name: 'bundle.zip', path: 'release/bundle.zip', is_dir: false }],
        });
        getEntryProperties.mockResolvedValueOnce({
            size: 12,
            size_known: true,
            modified_unix_nano: 50,
        });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('bundle.zip'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: 'release/bundle.zip',
            fileName: 'bundle.zip',
            absPath: 'D:/proj/release/bundle.zip',
            language: 'zip',
            content: '',
            previewRevision: '50:12',
        })));
        expect(getFilePreview).not.toHaveBeenCalled();
        expect(openLocally).not.toHaveBeenCalled();
    });

    it('stamps a local image click with the file version and refreshes when it changes', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [{ name: 'shot.png', path: 'assets/shot.png', is_dir: false }],
        });
        getEntryProperties.mockResolvedValueOnce({
            size: 6,
            size_known: true,
            modified_unix_nano: 100,
        });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('shot.png'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            absPath: 'D:/proj/assets/shot.png',
            language: 'image',
            previewRevision: '100:6',
        })));
        expect(getEntryProperties).toHaveBeenCalledWith('D:/proj', 'assets/shot.png');
        expect(getFilePreview).not.toHaveBeenCalled();
        getEntryProperties.mockResolvedValueOnce({
            size: 8,
            size_known: true,
            modified_unix_nano: 200,
        });
        fireEvent.click(screen.getByText('shot.png'));
        await waitFor(() => expect(onOpenFile).toHaveBeenLastCalledWith(expect.objectContaining({
            previewRevision: '200:8',
        })));
    });

    it('still opens a local image when its version cannot be read', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [{ name: 'shot.png', path: 'shot.png', is_dir: false }],
        });
        getEntryProperties.mockRejectedValueOnce(new Error('preview is not ready'));
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('shot.png'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            absPath: 'D:/proj/shot.png',
            language: 'image',
            content: '',
        })));
        expect(onOpenFile.mock.calls[0][0].previewRevision).toBeUndefined();
        expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
    });

    it('keeps an SVG click on the text preview so the page can render', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [{ name: 'icon.svg', path: 'icon.svg', is_dir: false }],
        });
        getFilePreview.mockResolvedValue({ path: 'icon.svg', content: '<svg></svg>', language: 'xml', abs_path: 'D:/proj/icon.svg' });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('icon.svg'));
        await waitFor(() => expect(getFilePreview).toHaveBeenCalledWith('D:/proj', 'icon.svg'));
        expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            fileName: 'icon.svg',
            content: '<svg></svg>',
            language: 'xml',
        }));
        expect(openLocally).not.toHaveBeenCalled();
    });

    it('keeps an absolute PDF entry path when the listing already resolved it', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [{ name: 'notes.PDF', path: 'D:/papers/notes.PDF', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="en" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('notes.PDF'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            absPath: 'D:/papers/notes.PDF',
            language: 'pdf',
        })));
        expect(getFilePreview).not.toHaveBeenCalled();
    });

    it('builds a visual preview path from the listed work root', () => {
        expect(workspaceVisualAbsPath(
            'C:/Users/me/.maclaw/data/tasks/task-1',
            'C:\\Users\\me\\Desktop\\LLM中的数学',
            'docs/report.pdf',
        )).toBe('C:\\Users\\me\\Desktop\\LLM中的数学/docs/report.pdf');
        expect(workspaceVisualAbsPath('D:/proj', '', 'docs/demo.pptx')).toBe('D:/proj/docs/demo.pptx');
        expect(workspaceVisualAbsPath('D:/proj', 'D:/other', 'D:/papers/notes.pdf')).toBe('D:/papers/notes.pdf');
        expect(isLocalDiskPath('C:/Users/me/Desktop/a.pdf', 'Win32')).toBe(true);
        expect(isLocalDiskPath('\\\\server\\share\\a.pdf', 'Win32')).toBe(true);
        expect(isLocalDiskPath('/remote/app/a.pdf', 'Win32')).toBe(false);
        expect(isLocalDiskPath('/home/me/a.pdf', 'Linux')).toBe(true);
        expect(isLocalDiskPath('remote-task/a.pdf', 'Linux')).toBe(false);
    });

    it('ignores an in-flight text preview after a PDF is opened', async () => {
        let resolvePreview: ((value: unknown) => void) | undefined;
        getFilePreview.mockImplementationOnce(() => new Promise((resolve) => { resolvePreview = resolve; }));
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [
                { name: 'main.go', path: 'main.go', is_dir: false },
                { name: 'notes.pdf', path: 'notes.pdf', is_dir: false },
            ],
        });
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('main.go'));
        fireEvent.click(screen.getByText('notes.pdf'));
        resolvePreview?.({ path: 'main.go', content: 'package main', language: 'go' });
        await act(async () => { await Promise.resolve(); });
        expect(onOpenFile).toHaveBeenCalledTimes(1);
        expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({ fileName: 'notes.pdf', language: 'pdf' }));
    });

    it('keeps a remote PDF on the text preview path instead of a POSIX path', async () => {
        const onOpenFile = vi.fn();
        const platform = navigator.platform;
        Object.defineProperty(navigator, 'platform', { value: 'Win32', configurable: true });
        getDirectory.mockResolvedValue({
            root: '/remote/app',
            entries: [{ name: 'notes.pdf', path: 'notes.pdf', is_dir: false }],
        });
        getFilePreview.mockRejectedValue(new Error('binary files cannot be previewed'));
        try {
            render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('notes.pdf'));
            expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('无法预览二进制文件');
            expect(getFilePreview).toHaveBeenCalledWith('remote-task', 'notes.pdf');
            expect(onOpenFile).not.toHaveBeenCalled();
        } finally {
            Object.defineProperty(navigator, 'platform', { value: platform, configurable: true });
        }
    });

    it('keeps a remote raster image on the binary notice instead of a POSIX path', async () => {
        const onOpenFile = vi.fn();
        const platform = navigator.platform;
        Object.defineProperty(navigator, 'platform', { value: 'Win32', configurable: true });
        getDirectory.mockResolvedValue({
            root: '/remote/app',
            entries: [{ name: 'shot.png', path: 'shot.png', is_dir: false }],
        });
        getFilePreview.mockRejectedValue(new Error('binary files cannot be previewed'));
        try {
            render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('shot.png'));
            expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('无法预览二进制文件');
            expect(getFilePreview).toHaveBeenCalledWith('remote-task', 'shot.png');
            expect(onOpenFile).not.toHaveBeenCalled();
            expect(openLocally).not.toHaveBeenCalled();
        } finally {
            Object.defineProperty(navigator, 'platform', { value: platform, configurable: true });
        }
    });

    it('clears a binary preview notice when a local PDF opens', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'D:/proj',
            entries: [
                { name: 'payload.dat', path: 'payload.dat', is_dir: false },
                { name: 'notes.pdf', path: 'notes.pdf', is_dir: false },
            ],
        });
        getFilePreview.mockRejectedValue(new Error('binary files cannot be previewed'));
        render(<CodePreviewWorkspace projectPath="D:/proj" lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('payload.dat'));
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('无法预览二进制文件');
        fireEvent.click(screen.getByText('notes.pdf'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({ language: 'pdf' })));
        expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
    });

    it('localizes binary preview notices for Chinese and English', async () => {
        expect(workspaceErrorMessage(new Error('binary files cannot be previewed'), true, 'zh-Hans')).toBe('无法预览二进制文件。可双击或右键「在本地打开」。');
        expect(workspaceErrorMessage({ message: 'GetCodingWorkbenchFilePreview: binary files cannot be previewed' }, true, 'zh-Hant')).toBe('無法預覽二進位檔案。可按兩下或右鍵「在本機開啟」。');
        expect(workspaceErrorMessage('Error: binary files cannot be previewed.', false, 'en')).toBe('Binary files cannot be previewed.');
        expect(workspaceErrorMessage('binary files cannot be previewed', false, 'zh-Hans')).toBe('无法预览二进制文件。');
        expect(workspaceErrorMessage(
            new Error('create local VS Code cache: mkdir C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\t\\cws\\tmp'),
            true,
            'zh-Hans',
        )).toBe('无法创建本地 VS Code 缓存。');
        expect(workspaceErrorMessage('delete is only available for cloud workspaces', true, 'zh-Hans')).toBe('仅云端工作区支持删除文件。');
        expect(workspaceErrorMessage('local file deleted, but remote delete failed: hub returned 500', true, 'zh-Hans')).toBe('本地缓存已删除，但云端文件删除失败。');
        expect(workspaceErrorMessage('remote file deleted, but local cache remove failed: access denied', true, 'zh-Hans')).toBe('云端文件已删除，但本地缓存未能移除。');
        expect(workspaceErrorMessage('cloud workspace file is not in the local cache', true, 'zh-Hans')).toBe('云端文件还没有下载到本地，暂时无法预览。');
        expect(workspaceErrorMessage('preview is not ready', true, 'zh-Hans')).toBe('预览还没准备好，请重试。');
        expect(workspaceErrorMessage('云端归档结果无法读取', true, 'en')).toBe('The cloud archive could not be read.');
        expect(workspaceErrorMessage('没有可导出的文件', true, 'en')).toBe('There are no files to download.');
        expect(workspaceErrorMessage('归档暂时读取失败', true, 'zh-Hans')).toBe('归档暂时读取失败，请重试。');
        expect(workspaceErrorMessage('归档已过期，请重新打包下载', true, 'en')).toBe('The archive expired. Pack and download it again.');
        expect(workspaceErrorMessage('归档读取位置无效', true, 'en')).toBe('The archive could not be read from that position. Pack it again.');
        expect(workspaceErrorMessage('下载任务较多，请稍后重试', true, 'zh-Hant')).toBe('下載工作較多，請稍後重試。');
        expect(workspaceErrorMessage('保存下载文件失败: access denied', true, 'zh-Hans')).toBe('保存下载文件失败。');
    });

    it('does not launch a second local open while the first is still in flight', async () => {
        let resolveOpen: ((value?: unknown) => void) | undefined;
        openLocally.mockImplementationOnce(() => new Promise((resolve) => { resolveOpen = resolve; }));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'notes.zip', path: 'notes.zip', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByText('notes.zip');
        fireEvent.click(file);
        await waitFor(() => expect(openLocally).toHaveBeenCalledTimes(1));
        fireEvent.click(file);
        fireEvent.doubleClick(file);
        expect(openLocally).toHaveBeenCalledTimes(1);
        resolveOpen?.();
        await act(async () => { await Promise.resolve(); });
        expect(openLocally).toHaveBeenCalledTimes(1);
    });

    it('lets a failed local open be retried immediately', async () => {
        openLocally.mockRejectedValueOnce(new Error('entry cannot be opened locally'));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'notes.zip', path: 'notes.zip', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByText('notes.zip');
        fireEvent.click(file);
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('无法在本地打开该项。');
        fireEvent.click(file);
        await waitFor(() => expect(openLocally).toHaveBeenCalledTimes(2));
    });

    it('opens a cloud PDF from the local cache in the viewer', async () => {
        const onOpenFile = vi.fn();
        const prepare = vi.fn(async () => ({
            abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/南京天气预报报告.pdf',
            size: 4,
            size_known: true,
            modified_at: 10,
            modified_unix_nano: 10_000,
        }));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: '南京天气预报报告.pdf', path: '南京天气预报报告.pdf', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            const file = await screen.findByText('南京天气预报报告.pdf');
            expect(file.closest('button')?.getAttribute('title')).toContain('单击预览');
            fireEvent.click(file);
            await waitFor(() => expect(prepare).toHaveBeenCalledWith('cloud-task', '南京天气预报报告.pdf'));
            expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                filePath: '南京天气预报报告.pdf',
                language: 'pdf',
                content: '',
                absPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/南京天气预报报告.pdf',
                previewRevision: '10000:4',
            }));
            expect(openLocally).not.toHaveBeenCalled();
            expect(getFilePreview).not.toHaveBeenCalled();
            expect(getEntryProperties).not.toHaveBeenCalled();
            expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
        });
    });

    it('opens a cloud-workspace raster image from the downloaded cache', async () => {
        const onOpenFile = vi.fn();
        const prepare = vi.fn(async () => ({
            abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/shot.png',
            size: 8,
            size_known: true,
            modified_unix_nano: 30_000,
        }));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'shot.png', path: 'shot.png', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            const file = await screen.findByText('shot.png');
            expect(file.closest('button')?.getAttribute('title')).toContain('单击预览');
            fireEvent.click(file);
            await waitFor(() => expect(prepare).toHaveBeenCalledWith('cloud-task', 'shot.png'));
            expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                filePath: 'shot.png',
                language: 'image',
                content: '',
                absPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/shot.png',
                previewRevision: '30000:8',
            }));
            expect(openLocally).not.toHaveBeenCalled();
            expect(getFilePreview).not.toHaveBeenCalled();
        });
    });

    it('stamps a cloud-workspace PDF with the cache file version', async () => {
        const onOpenFile = vi.fn();
        const prepare = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'report.pdf', path: 'report.pdf', is_dir: false }],
        });
        prepare.mockResolvedValueOnce({
            abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/report.pdf',
            size: 12,
            size_known: true,
            modified_at: 10,
            modified_unix_nano: 10_000,
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                absPath: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/report.pdf',
                previewRevision: '10000:12',
            })));
            prepare.mockResolvedValueOnce({
                abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws/report.pdf',
                size: 12,
                size_known: true,
                modified_at: 11,
                modified_unix_nano: 11_000,
            });
            fireEvent.click(screen.getByText('report.pdf'));
            await waitFor(() => expect(onOpenFile).toHaveBeenLastCalledWith(expect.objectContaining({
                previewRevision: '11000:12',
            })));
            expect(getEntryProperties).not.toHaveBeenCalled();
        });
    });

    it('does not open a cloud-workspace PDF when the download fails', async () => {
        const onOpenFile = vi.fn();
        const prepare = vi.fn(async () => { throw new Error('cloud workspace file is not in the local cache'); });
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'report.pdf', path: 'report.pdf', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('云端文件还没有下载到本地');
            expect(onOpenFile).not.toHaveBeenCalled();
            expect(openLocally).not.toHaveBeenCalled();
        });
    });

    it('opens the cloud-workspace file the download wrote', async () => {
        const onOpenFile = vi.fn();
        const live = 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_live/report.pdf';
        const prepare = vi.fn(async () => ({
            abs_path: live,
            size: 9,
            size_known: true,
            modified_unix_nano: 20_000,
        }));
        getDirectory.mockResolvedValue({
            root: '',
            entries: [{ name: 'report.pdf', path: 'report.pdf', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="C:/Users/me/.maclaw/data/cloud-workspaces-readonly/tenant/cws_live/cwi_old" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            await waitFor(() => expect(prepare).toHaveBeenCalledWith(
                'C:/Users/me/.maclaw/data/cloud-workspaces-readonly/tenant/cws_live/cwi_old',
                'report.pdf',
            ));
            expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                absPath: live,
                previewRevision: '20000:9',
            }));
        });
    });

    it('does not open a cloud-workspace PDF when the download omits its path', async () => {
        const onOpenFile = vi.fn();
        const prepare = vi.fn(async () => ({ size: 12, size_known: true, modified_unix_nano: 10_000 }));
        getDirectory.mockResolvedValue({
            root: '',
            entries: [{ name: 'report.pdf', path: 'report.pdf', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_live" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('云端文件还没有下载到本地');
            expect(onOpenFile).not.toHaveBeenCalled();
        });
    });

    it('does not open a cloud-workspace PDF from listing size alone', async () => {
        const onOpenFile = vi.fn();
        const prepare = vi.fn(async () => ({ size: 12, size_known: true }));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'report.pdf', path: 'report.pdf', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('云端文件还没有下载到本地');
            expect(onOpenFile).not.toHaveBeenCalled();
        });
    });

    it('drops a cloud-workspace PDF download that finishes after the preview closed', async () => {
        let release: (props: unknown) => void = () => {};
        const onOpenFile = vi.fn();
        const prepare = vi.fn(() => new Promise((resolve) => { release = resolve; }));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'report.pdf', path: 'report.pdf', is_dir: false }],
        });
        await withCloudWorkspacePrepare(prepare, async () => {
            render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            await waitFor(() => expect(prepare).toHaveBeenCalled());
            dismissCloudAgentPreviewOpens('cloud-task');
            await act(async () => { release({ size: 4, size_known: true, modified_unix_nano: 10_000 }); });
            expect(onOpenFile).not.toHaveBeenCalled();
            expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
        });
    });

    it('opens an unrecognized cloud binary locally after preview rejects it', async () => {
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws',
            entries: [{ name: 'payload.dat', path: 'payload.dat', is_dir: false }],
        });
        getFilePreview.mockRejectedValue(new Error('binary files cannot be previewed'));
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.click(await screen.findByText('payload.dat'));
        await waitFor(() => expect(openLocally).toHaveBeenCalledWith('cloud-task', 'payload.dat'));
        expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
    });

    it('hides local cache paths in cloud workspace load errors', async () => {
        getDirectory.mockRejectedValueOnce(new Error('open C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\t\\cws: access denied'));
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        const status = await screen.findByTestId('code-preview-workspace-notice');
        expect(status.textContent).toContain('无法加载云端文件。');
        expect(status.textContent).not.toMatch(/cloud-workspaces/i);
    });

    it('omits the local cache path when opening a cloud workspace file', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'report.md', path: 'report.md', is_dir: false }],
        });
        getFilePreview.mockResolvedValue({
            path: 'report.md',
            abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc/report.md',
            content: '# report',
            language: 'markdown',
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.click(await screen.findByText('report.md'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: 'report.md',
            absPath: undefined,
            content: '# report',
        })));
    });

    it('opens a cloud tex file for editing without the cache path', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'main.tex', path: 'paper/main.tex', is_dir: false }],
        });
        getFilePreview.mockResolvedValue({
            path: 'paper/main.tex',
            abs_path: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc/paper/main.tex',
            content: '\\documentclass{article}',
            language: 'plaintext',
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.contextMenu(await screen.findByText('main.tex'), { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-preview').textContent).toBe('编辑 LaTeX');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-preview'));
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: 'paper/main.tex',
            fileName: 'main.tex',
            absPath: undefined,
            language: 'latex',
            latexWorkbench: true,
            content: '\\documentclass{article}',
        })));
        expect(JSON.stringify(onOpenFile.mock.calls)).not.toMatch(/cloud-workspaces/i);
    });

    it('shows and invokes Open with VS Code only when VS Code is available', async () => {
        isVSCodeAvailable.mockResolvedValue(true);
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-context-open-vscode'));
        await waitFor(() => expect(openFileInVSCode).toHaveBeenCalledWith('remote-task', 'main.go'));
    });

    it('does not offer VS Code for cloud workspace files', async () => {
        isVSCodeAvailable.mockResolvedValue(true);
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'main.go', path: 'main.go', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-open-vscode')).toBeNull();
    });

    it('offers Download on cloud files and directories and saves through the backend dialog', async () => {
        downloadEntry.mockResolvedValue('D:/Downloads/report.md');
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [
                { name: 'report.md', path: 'report.md', is_dir: false },
                { name: 'docs', path: 'docs', is_dir: true },
            ],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-download').textContent).toBe('下载');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-download'));
        await waitFor(() => expect(downloadEntry).toHaveBeenCalledWith('cloud-task', 'report.md'));
        expect((await screen.findByTestId('code-preview-workspace-notice')).textContent || '').toContain('已保存到 D:/Downloads/report.md');

        downloadEntry.mockResolvedValueOnce('D:/Downloads/docs.tar');
        fireEvent.contextMenu(await screen.findByText('docs'), { clientX: 40, clientY: 40 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-download'));
        await waitFor(() => expect(downloadEntry).toHaveBeenCalledWith('cloud-task', 'docs'));
    });

    it('double-click still opens a cloud pdf with the OS app', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: '人工智能数学入门教程.pdf', path: '人工智能数学入门教程.pdf', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        fireEvent.doubleClick(await screen.findByText('人工智能数学入门教程.pdf'));
        await waitFor(() => expect(openLocally).toHaveBeenCalledWith('cloud-task', '人工智能数学入门教程.pdf'));
        expect(openLocally).toHaveBeenCalledTimes(1);
        expect(getFilePreview).not.toHaveBeenCalled();
    });

    it('offers Preview for a cloud PDF and still offers Open locally', async () => {
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'guide.pdf', path: 'guide.pdf', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByText('guide.pdf'), { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-preview').textContent).toBe('预览');
        expect(screen.getByTestId('code-preview-workspace-context-open-local').textContent).toBe('在本地打开');
    });

    it('caches a cloud-agent PDF locally before opening it in the viewer', async () => {
        const onOpenFile = vi.fn();
        const materialize = vi.fn(async () => 'C:/Users/me/AppData/Local/Temp/maclaw-cloud-preview/cag/report.pdf');
        const previous = (window as unknown as { go?: unknown }).go;
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'report.pdf', path: 'docs/report.pdf', is_dir: false }],
        });
        try {
            render(<CodePreviewWorkspace projectPath="cloud-agent:cag_test" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            await waitFor(() => expect(materialize).toHaveBeenCalledWith('cloud-agent:cag_test', 'docs/report.pdf'));
            expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                filePath: 'docs/report.pdf',
                language: 'pdf',
                absPath: 'C:/Users/me/AppData/Local/Temp/maclaw-cloud-preview/cag/report.pdf',
                content: '',
            }));
            expect(openLocally).not.toHaveBeenCalled();
            expect(getFilePreview).not.toHaveBeenCalled();
        } finally {
            (window as unknown as { go?: unknown }).go = previous;
        }
    });

    it('opens a cloud-agent ZIP archive from the local cache', async () => {
        const onOpenFile = vi.fn();
        const materialize = vi.fn(async () => 'C:/Users/me/AppData/Local/Temp/maclaw-cloud-preview/cag/bundle.zip');
        const previous = (window as unknown as { go?: unknown }).go;
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'bundle.zip', path: 'release/bundle.zip', is_dir: false }],
        });
        try {
            render(<CodePreviewWorkspace projectPath="cloud-agent:cag_test" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('bundle.zip'));
            await waitFor(() => expect(materialize).toHaveBeenCalledWith('cloud-agent:cag_test', 'release/bundle.zip'));
            expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                filePath: 'release/bundle.zip',
                fileName: 'bundle.zip',
                language: 'zip',
                absPath: 'C:/Users/me/AppData/Local/Temp/maclaw-cloud-preview/cag/bundle.zip',
                content: '',
            }));
            expect(openLocally).not.toHaveBeenCalled();
            expect(getFilePreview).not.toHaveBeenCalled();
        } finally {
            (window as unknown as { go?: unknown }).go = previous;
        }
    });

    it('opens a cloud-agent raster image from the local cache', async () => {
        const onOpenFile = vi.fn();
        const materialize = vi.fn(async () => 'C:/Users/me/AppData/Local/Temp/maclaw-cloud-preview/cag/shot.png');
        const previous = (window as unknown as { go?: unknown }).go;
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'shot.png', path: 'assets/shot.png', is_dir: false }],
        });
        try {
            render(<CodePreviewWorkspace projectPath="cloud-agent:cag_test" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            const file = await screen.findByText('shot.png');
            expect(file.closest('button')?.getAttribute('title')).toContain('单击预览');
            fireEvent.click(file);
            await waitFor(() => expect(materialize).toHaveBeenCalledWith('cloud-agent:cag_test', 'assets/shot.png'));
            expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({
                filePath: 'assets/shot.png',
                fileName: 'shot.png',
                language: 'image',
                absPath: 'C:/Users/me/AppData/Local/Temp/maclaw-cloud-preview/cag/shot.png',
                content: '',
            }));
            expect(openLocally).not.toHaveBeenCalled();
            expect(getFilePreview).not.toHaveBeenCalled();
        } finally {
            (window as unknown as { go?: unknown }).go = previous;
        }
    });

    it('opens a cloud-agent image locally when the cache step fails', async () => {
        const materialize = vi.fn(async () => { throw new Error('preview is not ready'); });
        const previous = (window as unknown as { go?: unknown }).go;
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'shot.png', path: 'assets/shot.png', is_dir: false }],
        });
        try {
            render(<CodePreviewWorkspace projectPath="cloud-agent:cag_test" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
            fireEvent.click(await screen.findByText('shot.png'));
            await waitFor(() => expect(openLocally).toHaveBeenCalledWith('cloud-agent:cag_test', 'assets/shot.png'));
        } finally {
            (window as unknown as { go?: unknown }).go = previous;
        }
    });

    it('does not open a cloud-agent PDF after the preview was closed', async () => {
        let release: (saved: string) => void = () => {};
        const onOpenFile = vi.fn();
        const materialize = vi.fn(() => new Promise<string>((resolve) => { release = resolve; }));
        const previous = (window as unknown as { go?: unknown }).go;
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'report.pdf', path: 'docs/report.pdf', is_dir: false }],
        });
        try {
            render(<CodePreviewWorkspace projectPath="cloud-agent:cag_closed" cloudMode lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
            fireEvent.click(await screen.findByText('report.pdf'));
            await waitFor(() => expect(materialize).toHaveBeenCalled());
            dismissCloudAgentPreviewOpens('cloud-agent:cag_closed');
            await act(async () => { release('C:/temp/report.pdf'); });
            expect(onOpenFile).not.toHaveBeenCalled();
            expect(openLocally).not.toHaveBeenCalled();
        } finally {
            (window as unknown as { go?: unknown }).go = previous;
        }
    });

    it('opens a cloud-agent PDF locally when the cache step fails', async () => {
        const materialize = vi.fn(async () => { throw new Error('preview is not ready'); });
        const previous = (window as unknown as { go?: unknown }).go;
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        getDirectory.mockResolvedValue({
            root: 'cloud-agent',
            entries: [{ name: 'report.docx', path: 'report.docx', is_dir: false }],
        });
        try {
            render(<CodePreviewWorkspace projectPath="cloud-agent:cag_test" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
            fireEvent.click(await screen.findByText('report.docx'));
            await waitFor(() => expect(openLocally).toHaveBeenCalledWith('cloud-agent:cag_test', 'report.docx'));
        } finally {
            (window as unknown as { go?: unknown }).go = previous;
        }
    });

    it('offers Open locally on cloud files and opens the cached copy', async () => {
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [
                { name: 'report.md', path: 'report.md', is_dir: false },
                { name: 'docs', path: 'docs', is_dir: true },
            ],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-open-local').textContent).toBe('在本地打开');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-open-local'));
        await waitFor(() => expect(openLocally).toHaveBeenCalledWith('cloud-task', 'report.md'));

        fireEvent.contextMenu(await screen.findByText('docs'), { clientX: 40, clientY: 40 });
        expect(screen.queryByTestId('code-preview-workspace-context-open-local')).toBeNull();
    });

    it('does not offer Open locally for ordinary local working directories', async () => {
        getDirectory.mockResolvedValue({ root: 'D:/work/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-open-local')).toBeNull();
        fireEvent.doubleClick(screen.getByTestId('code-preview-workspace-file'));
        expect(openLocally).not.toHaveBeenCalled();
    });

    it('hides Download for ordinary local working directories', async () => {
        getDirectory.mockResolvedValue({ root: 'D:/work/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-download')).toBeNull();
    });

    it('offers Delete on cloud files after a custom confirm and removes the listing', async () => {
        const onFileDeleted = vi.fn();
        getDirectory
            .mockResolvedValueOnce({
                root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
                entries: [
                    { name: 'report.md', path: 'report.md', is_dir: false },
                    { name: 'keep.md', path: 'keep.md', is_dir: false },
                ],
            })
            .mockResolvedValueOnce({
                root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
                entries: [{ name: 'keep.md', path: 'keep.md', is_dir: false }],
            });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} onFileDeleted={onFileDeleted} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-delete').textContent).toBe('删除');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(showConfirm.mock.calls[0][0]).toContain('将同时删除本地缓存和云端文件');
        expect(showConfirm.mock.calls[0][1]).toBe('删除文件');
        expect(showConfirm.mock.calls[0][2]).toMatchObject({ confirmVariant: 'danger', confirmText: '删除' });
        await waitFor(() => expect(deleteEntry).toHaveBeenCalledWith('cloud-task', 'report.md'));
        await waitFor(() => expect(screen.queryByText('report.md')).toBeNull());
        expect(screen.getByText('keep.md')).toBeTruthy();
        expect(onFileDeleted).toHaveBeenCalledWith('report.md');
    });

    it('closes each deleted file even when another delete is already in flight', async () => {
        let resolveFirst: ((value?: unknown) => void) | undefined;
        const onFileDeleted = vi.fn();
        deleteEntry
            .mockImplementationOnce(() => new Promise((resolve) => { resolveFirst = resolve; }))
            .mockResolvedValueOnce(undefined);
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [
                { name: 'a.md', path: 'a.md', is_dir: false },
                { name: 'b.md', path: 'b.md', is_dir: false },
            ],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} onFileDeleted={onFileDeleted} />);
        fireEvent.contextMenu(await screen.findByText('a.md'), { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        await waitFor(() => expect(deleteEntry).toHaveBeenCalledWith('cloud-task', 'a.md'));
        fireEvent.contextMenu(screen.getByText('b.md'), { clientX: 40, clientY: 40 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        await waitFor(() => expect(deleteEntry).toHaveBeenCalledWith('cloud-task', 'b.md'));
        await waitFor(() => expect(onFileDeleted).toHaveBeenCalledWith('b.md'));
        await act(async () => { resolveFirst?.(); });
        await waitFor(() => expect(onFileDeleted).toHaveBeenCalledWith('a.md'));
    });

    it('selects a cloud file in the file manager without previewing it', async () => {
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'report.md', path: 'report.md', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode manageFiles lang="zh-Hans" theme={theme} onOpenFile={onOpenFile} />);
        const file = await screen.findByText('report.md');
        fireEvent.click(file);
        expect(file.closest('button')?.getAttribute('data-selected')).toBe('true');
        expect(getFilePreview).not.toHaveBeenCalled();
        expect(onOpenFile).not.toHaveBeenCalled();
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-preview')).toBeNull();
        expect(screen.getByTestId('code-preview-workspace-context-delete')).toBeTruthy();
        expect(screen.getByTestId('code-preview-workspace-context-download')).toBeTruthy();
    });

    it('hides folder preview in the file manager and describes a double-click open', async () => {
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [
                { name: 'docs', path: 'docs', is_dir: true },
                { name: 'slide.pptx', path: 'slide.pptx', is_dir: false },
            ],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode manageFiles lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        const folder = (await screen.findByText('docs')).closest('button');
        fireEvent.contextMenu(folder!, { clientX: 20, clientY: 20 });
        expect(folder?.getAttribute('data-selected')).toBe('true');
        expect(screen.queryByTestId('code-preview-workspace-context-preview')).toBeNull();
        expect(screen.getByTestId('code-preview-workspace-context-delete').textContent).toBe('删除文件夹');
        expect(screen.getByTestId('code-preview-workspace-context-download')).toBeTruthy();
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        const properties = await screen.findByTestId('code-preview-workspace-properties');
        expect(properties.parentElement?.classList.contains('cpws-properties')).toBe(true);
        await waitFor(() => expect(getEntryProperties).toHaveBeenCalled());
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('code-preview-workspace-properties')).toBeNull();
        expect(folder?.getAttribute('aria-expanded')).toBe('false');
        fireEvent.click(folder!);
        expect(folder?.getAttribute('aria-expanded')).toBe('true');
        fireEvent.click(folder!, { detail: 2 });
        expect(folder?.getAttribute('aria-expanded')).toBe('true');
        const slide = screen.getByText('slide.pptx').closest('button');
        expect(slide?.getAttribute('title')).toContain('双击在本地打开');
        expect(slide?.getAttribute('title')).not.toContain('单击在本地打开');
    });

    it('does not delete a cloud file when the custom confirm is cancelled', async () => {
        showConfirm.mockResolvedValueOnce(false);
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'report.md', path: 'report.md', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(deleteEntry).not.toHaveBeenCalled();
        expect(screen.getByText('report.md')).toBeTruthy();
    });

    it('does not offer Delete for ordinary local working directories', async () => {
        getDirectory.mockResolvedValue({ root: 'D:/work/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="local-task" lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-delete')).toBeNull();
    });

    it('confirms cloud folder deletion with the custom dialog then deletes the directory', async () => {
        getDirectory
            .mockResolvedValueOnce({
                root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
                entries: [{ name: 'docs', path: 'docs', is_dir: true }],
            })
            .mockResolvedValueOnce({
                root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
                entries: [],
            });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByText('docs'), { clientX: 30, clientY: 30 });
        expect(screen.getByTestId('code-preview-workspace-context-delete').textContent).toBe('删除文件夹');
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(showConfirm.mock.calls[0][1]).toBe('删除文件夹');
        await waitFor(() => expect(deleteEntry).toHaveBeenCalledWith('cloud-task', 'docs'));
        await waitFor(() => expect(screen.queryByText('docs')).toBeNull());
    });

    it('still deletes the original cloud file if the task changes while confirm is open', async () => {
        let resolveConfirm: ((value: boolean) => void) | undefined;
        const onFileDeleted = vi.fn();
        showConfirm.mockImplementationOnce(() => new Promise((resolve) => { resolveConfirm = resolve; }));
        getDirectory.mockImplementation(async (projectPath: string) => (
            projectPath === 'cloud-task-a'
                ? { root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws-a', entries: [{ name: 'report.md', path: 'report.md', is_dir: false }] }
                : { root: 'C:/Users/me/.maclaw/data/cloud-workspaces/t/cws-b', entries: [{ name: 'other.md', path: 'other.md', is_dir: false }] }
        ));
        const view = render(<CodePreviewWorkspace projectPath="cloud-task-a" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} onFileDeleted={onFileDeleted} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        view.rerender(<CodePreviewWorkspace projectPath="cloud-task-b" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} onFileDeleted={onFileDeleted} />);
        expect(await screen.findByText('other.md')).toBeTruthy();
        await act(async () => { resolveConfirm?.(true); });
        await waitFor(() => expect(deleteEntry).toHaveBeenCalledWith('cloud-task-a', 'report.md'));
        expect(onFileDeleted).not.toHaveBeenCalled();
        expect(screen.getByText('other.md')).toBeTruthy();
        expect(screen.queryByText('report.md')).toBeNull();
    });

    it('shows a notice when cloud file deletion fails after confirm', async () => {
        const onFileDeleted = vi.fn();
        deleteEntry.mockRejectedValueOnce(new Error('cloud workspace is read-only'));
        getDirectory.mockResolvedValue({
            root: 'C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc',
            entries: [{ name: 'report.md', path: 'report.md', is_dir: false }],
        });
        render(<CodePreviewWorkspace projectPath="cloud-task" cloudMode lang="zh-Hans" theme={theme} onOpenFile={vi.fn()} onFileDeleted={onFileDeleted} />);
        fireEvent.contextMenu(await screen.findByText('report.md'), { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-delete'));
        const notice = await screen.findByTestId('code-preview-workspace-notice');
        expect(notice.textContent || '').toContain('云端工作区当前为只读。');
        expect(notice.getAttribute('role')).toBe('alert');
        expect(await screen.findByText('report.md')).toBeTruthy();
        expect(onFileDeleted).not.toHaveBeenCalled();
    });

    it('explains that remote VS Code files are local temporary copies', async () => {
        isVSCodeAvailable.mockResolvedValue(true);
        openFileInVSCode.mockResolvedValue(true);
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-context-open-vscode'));
        const notice = await screen.findByTestId('code-preview-workspace-notice');
        expect(notice.textContent).toMatch(/local temporary copy/i);
        expect(notice.style.fontSize).toBe('11px');
        expect(notice.style.fontWeight).toBe('400');
        expect(notice.style.background).toBe('rgb(248, 250, 252)');
        expect(notice.getAttribute('role')).toBe('status');
    });

    it('allows the workspace notice to be dismissed', async () => {
        isVSCodeAvailable.mockResolvedValue(true);
        openFileInVSCode.mockResolvedValue(true);
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-CN" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-context-open-vscode'));
        await screen.findByTestId('code-preview-workspace-notice');

        fireEvent.click(screen.getByRole('button', { name: '关闭提示' }));

        expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
    });

    it('automatically dismisses an informational workspace notice', async () => {
        isVSCodeAvailable.mockResolvedValue(true);
        openFileInVSCode.mockResolvedValue(true);
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        vi.useFakeTimers();
        try {
            fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
            fireEvent.click(screen.getByTestId('code-preview-workspace-context-open-vscode'));
            await act(async () => { await Promise.resolve(); });
            expect(screen.getByTestId('code-preview-workspace-notice')).toBeTruthy();

            await act(async () => { await vi.advanceTimersByTimeAsync(8_000); });

            expect(screen.queryByTestId('code-preview-workspace-notice')).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not show a completed VS Code download notice after switching projects', async () => {
        let resolveOpen: ((value: boolean) => void) | undefined;
        isVSCodeAvailable.mockResolvedValue(true);
        openFileInVSCode.mockImplementationOnce(() => new Promise<boolean>((resolve) => { resolveOpen = resolve; }));
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/old', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] })
            .mockResolvedValueOnce({ root: '/remote/new', entries: [] });
        const view = render(<CodePreviewWorkspace projectPath="old-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.contextMenu(await screen.findByTestId('code-preview-workspace-file'), { clientX: 30, clientY: 30 });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-context-open-vscode'));

        view.rerender(<CodePreviewWorkspace projectPath="new-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await screen.findByText('/remote/new');
        resolveOpen?.(true);
        await Promise.resolve();

        expect(screen.queryByText(/local temporary copy/i)).toBeNull();
    });

    it('does not show Open with VS Code when VS Code is unavailable', async () => {
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-open-vscode')).toBeNull();
    });

    it('does not show Open with VS Code for non-source files', async () => {
        isVSCodeAvailable.mockResolvedValue(true);
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [{ name: 'README.md', path: 'README.md', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const file = await screen.findByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(file, { clientX: 30, clientY: 30 });
        expect(screen.queryByTestId('code-preview-workspace-context-open-vscode')).toBeNull();
    });

    it('does not let a stale file preview replace a newer selection', async () => {
        let resolveFirst: ((value: unknown) => void) | undefined;
        const onOpenFile = vi.fn();
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [
            { name: 'first.go', path: 'first.go', is_dir: false },
            { name: 'second.go', path: 'second.go', is_dir: false },
        ] });
        getFilePreview
            .mockImplementationOnce(() => new Promise((resolve) => { resolveFirst = resolve; }))
            .mockResolvedValueOnce({ path: 'second.go', abs_path: '/remote/app/second.go', content: 'second', language: 'go' });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={onOpenFile} />);
        const [first, second] = await screen.findAllByTestId('code-preview-workspace-file');
        fireEvent.click(first);
        fireEvent.click(second);
        await waitFor(() => expect(onOpenFile).toHaveBeenCalledWith(expect.objectContaining({ filePath: 'second.go', content: 'second' })));
        resolveFirst?.({ path: 'first.go', abs_path: '/remote/app/first.go', content: 'first', language: 'go' });
        await Promise.resolve();
        expect(onOpenFile).toHaveBeenCalledTimes(1);
    });

    it('keeps cached directory entries visible when background revalidation fails', async () => {
        getDirectory.mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'cached.go', path: 'cached.go', is_dir: false }] });
        const first = render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await screen.findByText('cached.go');
        first.unmount();

        getDirectory.mockRejectedValueOnce(new Error('SSH reconnecting'));
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        expect(screen.getByText('cached.go')).toBeTruthy();
        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('SSH reconnecting'));
        expect(screen.getByText('cached.go')).toBeTruthy();
    });

    it('reloads the root directory when a remote SSH reconnect is reported', async () => {
        getDirectory
            .mockRejectedValueOnce(new Error('SSH session not connected'))
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'main.go', path: 'main.go', is_dir: false }] });
        const view = render(<CodePreviewWorkspace projectPath="remote-task" refreshToken={0} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('SSH session not connected'));

        view.rerender(<CodePreviewWorkspace projectPath="remote-task" refreshToken={1} lang="en" theme={theme} onOpenFile={vi.fn()} />);

        expect(await screen.findByText('main.go')).toBeTruthy();
        expect(getDirectory.mock.calls.length).toBeGreaterThanOrEqual(2);
    });

    it('keeps the refresh control available after the initial remote directory request fails', async () => {
        getDirectory
            .mockRejectedValueOnce(new Error('SSH session not connected'))
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'recovered.go', path: 'recovered.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await screen.findByText('SSH session not connected');

        fireEvent.click(screen.getByRole('button', { name: 'Refresh working directory' }));

        expect(await screen.findByText('recovered.go')).toBeTruthy();
        expect(screen.queryByText('SSH session not connected')).toBeNull();
    });

    it('shows a recoverable inline error when a remote child directory fails to load', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockRejectedValueOnce(new Error('remote directory timed out'))
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [{ name: 'main.go', path: 'src/main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.click(await screen.findByTestId('code-preview-workspace-directory'));
        const error = await screen.findByTestId('code-preview-workspace-directory-error');
        expect(error.textContent).toContain('remote directory timed out');

        fireEvent.click(screen.getByRole('button', { name: 'Retry' }));

        expect(await screen.findByText('main.go')).toBeTruthy();
        expect(screen.queryByTestId('code-preview-workspace-directory-error')).toBeNull();
    });

    it('lets a manual refresh supersede a pending remote root request', async () => {
        let resolveOld: ((value: unknown) => void) | undefined;
        getDirectory
            .mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }))
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'fresh.go', path: 'fresh.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(1));

        const refresh = screen.getByRole('button', { name: 'Refresh working directory' });
        expect(refresh.getAttribute('aria-busy')).toBe('true');
        fireEvent.click(refresh);

        expect(await screen.findByText('fresh.go')).toBeTruthy();
        expect(getDirectory).toHaveBeenCalledTimes(2);
        resolveOld?.({ root: '/remote/app', entries: [{ name: 'stale.go', path: 'stale.go', is_dir: false }] });
        await Promise.resolve();
        expect(screen.queryByText('stale.go')).toBeNull();
    });

    it('clears stale child loading state when the remote root is manually refreshed', async () => {
        let resolveOldChild: ((value: unknown) => void) | undefined;
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockImplementationOnce(() => new Promise((resolve) => { resolveOldChild = resolve; }))
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.click(await screen.findByTestId('code-preview-workspace-directory'));
        expect(await screen.findByText('Loading...')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Refresh working directory' }));

        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(3));
        await waitFor(() => expect(screen.queryByText('Loading...')).toBeNull());
        resolveOldChild?.({ root: '/remote/app', path: 'src', entries: [{ name: 'stale.go', path: 'src/stale.go', is_dir: false }] });
        await Promise.resolve();
        expect(screen.queryByText('stale.go')).toBeNull();
    });

    it('renders remote directory loading states as subtle status text', async () => {
        let resolveRoot: ((value: unknown) => void) | undefined;
        getDirectory.mockImplementationOnce(() => new Promise((resolve) => { resolveRoot = resolve; }));
        render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-CN" theme={theme} onOpenFile={vi.fn()} />);

        const loading = await screen.findByTestId('code-preview-workspace-root-loading');
        expect(loading.getAttribute('role')).toBe('status');
        expect(loading.textContent).toContain('正在加载工作目录');
        expect(loading.style.fontSize).toBe('10.5px');
        expect(loading.style.fontWeight).toBe('400');
        expect(loading.style.color).toBe('rgb(96, 112, 128)');
        const rootLabel = screen.getByTestId('code-preview-workspace-root-label');
        expect(rootLabel.textContent).toContain('正在定位目录');
        expect(rootLabel.style.fontSize).toBe('10.5px');
        expect(rootLabel.style.color).toBe('rgb(148, 163, 184)');

        resolveRoot?.({ root: '/remote/app', entries: [] });
    });

    it('renders an empty remote directory as a quiet status instead of body text', async () => {
        getDirectory.mockResolvedValue({ root: '/remote/empty', entries: [] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);

        const empty = await screen.findByTestId('code-preview-workspace-empty');
        expect(empty.getAttribute('role')).toBe('status');
        expect(empty.style.fontSize).toBe('10.5px');
        expect(empty.style.fontWeight).toBe('400');
        expect(screen.getByTestId('code-preview-workspace-root-label').textContent).toBe('/remote/empty');
    });

    it('hides the empty-directory status while a listing error is showing', async () => {
        getDirectory.mockResolvedValueOnce({ root: '/home/znsoft/prj8', entries: [] });
        const first = render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-CN" theme={theme} onOpenFile={vi.fn()} />);
        await screen.findByTestId('code-preview-workspace-empty');
        first.unmount();

        getDirectory.mockRejectedValueOnce(new Error('remote SSH command failed'));
        render(<CodePreviewWorkspace projectPath="remote-task" lang="zh-CN" theme={theme} onOpenFile={vi.fn()} />);
        const alert = await screen.findByRole('alert');
        expect(alert.textContent).toContain('远程 SSH 命令失败');
        expect(screen.queryByTestId('code-preview-workspace-empty')).toBeNull();
    });

    it('localizes remote path and session failures', () => {
        expect(workspaceErrorMessage(new Error("[Errno 2] No such file or directory: '/home/znsoft/prj8'"), false, 'zh-CN')).toContain('路径不存在');
        expect(workspaceErrorMessage(new Error('[Errno 13] Permission denied: \'/home/znsoft/prj8\''), false, 'zh-CN')).toContain('没有权限读取该路径');
        expect(workspaceErrorMessage(new Error('ssh session spark is closed'), false, 'zh-CN')).toContain('远程 SSH 会话已断开');
        expect(workspaceErrorMessage(new Error('SSH session not connected; re-attach remote coding with password'), false, 'en')).toContain('SSH session not connected');
        expect(workspaceErrorMessage(new Error('ssh exec channel: command timed out after 15s'), false, 'zh-CN')).toContain('远程命令超时');
        expect(workspaceErrorMessage(new Error('404 Not Found'), false, 'zh-CN')).toBe('404 Not Found');
    });

    it('retries immediately after reconnect even if the old SSH directory request is still pending', async () => {
        let resolveOld: ((value: unknown) => void) | undefined;
        getDirectory
            .mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }))
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'fresh.go', path: 'fresh.go', is_dir: false }] });
        const view = render(<CodePreviewWorkspace projectPath="remote-task" refreshToken={0} lang="en" theme={theme} onOpenFile={vi.fn()} />);

        view.rerender(<CodePreviewWorkspace projectPath="remote-task" refreshToken={1} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        expect(await screen.findByText('fresh.go')).toBeTruthy();

        resolveOld?.({ root: '/remote/app', entries: [{ name: 'stale.go', path: 'stale.go', is_dir: false }] });
        await Promise.resolve();
        expect(screen.queryByText('stale.go')).toBeNull();
        expect(screen.getByText('fresh.go')).toBeTruthy();
    });

    it('does not issue another refresh just because the expanded tree re-renders', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [] });
        const view = render(<CodePreviewWorkspace projectPath="remote-task" refreshToken={0} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await screen.findByTestId('code-preview-workspace-directory');
        view.rerender(<CodePreviewWorkspace projectPath="remote-task" refreshToken={1} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(2));

        fireEvent.click(screen.getByTestId('code-preview-workspace-directory'));
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(3));
    });

    it('does not recurse forever when a remote directory listing contains a path cycle', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'loop', path: 'loop', is_dir: true }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'loop', entries: [{ name: 'workspace', path: '', is_dir: true }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        fireEvent.click(await screen.findByTestId('code-preview-workspace-directory'));
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(2));
        expect(screen.getByText('workspace')).toBeTruthy();
    });

    it('waits for the refreshed root before revalidating expanded folders', async () => {
        let reconnecting = false;
        let resolveRoot: ((value: unknown) => void) | undefined;
        const refreshedChildren: string[] = [];
        getDirectory.mockImplementation((_projectPath: string, path: string) => {
            if (!path) {
                if (!reconnecting) return Promise.resolve({ root: '/remote/app', entries: [
                    { name: 'one', path: 'one', is_dir: true },
                    { name: 'two', path: 'two', is_dir: true },
                ] });
                return new Promise((resolve) => { resolveRoot = resolve; });
            }
            if (reconnecting) refreshedChildren.push(path);
            return Promise.resolve({ root: '/remote/app', path, entries: [] });
        });
        const view = render(<CodePreviewWorkspace projectPath="remote-task" refreshToken={0} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const directories = await screen.findAllByTestId('code-preview-workspace-directory');
        for (const directory of directories) fireEvent.click(directory);
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(3));

        reconnecting = true;
        view.rerender(<CodePreviewWorkspace projectPath="remote-task" refreshToken={1} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await waitFor(() => expect(resolveRoot).toBeTypeOf('function'));
        expect(refreshedChildren).toEqual([]);

        resolveRoot?.({ root: '/remote/app', entries: directories.map((_, index) => ({ name: index ? 'two' : 'one', path: index ? 'two' : 'one', is_dir: true })) });
        await waitFor(() => expect(refreshedChildren).toEqual(['one', 'two']));
    });

    it('limits reconnect refreshes of expanded folders to three concurrent requests', async () => {
        let reconnecting = false;
        let activeChildRequests = 0;
        let peakChildRequests = 0;
        const pendingChildren: Array<() => void> = [];
        getDirectory.mockImplementation((_projectPath: string, path: string) => {
            if (!path) return Promise.resolve({ root: '/remote/app', entries: [
                { name: 'one', path: 'one', is_dir: true },
                { name: 'two', path: 'two', is_dir: true },
                { name: 'three', path: 'three', is_dir: true },
                { name: 'four', path: 'four', is_dir: true },
            ] });
            if (!reconnecting) return Promise.resolve({ root: '/remote/app', path, entries: [] });
            activeChildRequests++;
            peakChildRequests = Math.max(peakChildRequests, activeChildRequests);
            return new Promise((resolve) => {
                pendingChildren.push(() => { activeChildRequests--; resolve({ root: '/remote/app', path, entries: [] }); });
            });
        });
        const view = render(<CodePreviewWorkspace projectPath="remote-task" refreshToken={0} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const directories = await screen.findAllByTestId('code-preview-workspace-directory');
        for (const directory of directories) fireEvent.click(directory);
        await waitFor(() => expect(getDirectory).toHaveBeenCalledTimes(5));

        reconnecting = true;
        view.rerender(<CodePreviewWorkspace projectPath="remote-task" refreshToken={1} lang="en" theme={theme} onOpenFile={vi.fn()} />);
        await waitFor(() => expect(pendingChildren.length).toBe(3));
        expect(peakChildRequests).toBeLessThanOrEqual(3);
        pendingChildren.splice(0, 3).forEach(resolve => resolve());
        await waitFor(() => expect(pendingChildren.length).toBe(1));
        pendingChildren.shift()?.();
        await waitFor(() => expect(activeChildRequests).toBe(0));
    });

    it('refreshes an already expanded folder from its context-menu preview action', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [{ name: 'old.go', path: 'src/old.go', is_dir: false }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [{ name: 'new.go', path: 'src/new.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const directory = await screen.findByTestId('code-preview-workspace-directory');
        fireEvent.click(directory);
        await screen.findByText('old.go');
        fireEvent.contextMenu(directory, { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-preview'));
        await screen.findByText('new.go');
        expect(screen.queryByText('old.go')).toBeNull();
    });

    it('reuses a loaded child directory when it is collapsed and reopened', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [{ name: 'main.go', path: 'src/main.go', is_dir: false }] });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const directory = await screen.findByTestId('code-preview-workspace-directory');
        fireEvent.click(directory);
        await screen.findByText('main.go');
        fireEvent.click(directory);
        expect(screen.queryByText('main.go')).toBeNull();
        fireEvent.click(directory);
        expect(await screen.findByText('main.go')).toBeTruthy();
        expect(getDirectory).toHaveBeenCalledTimes(2);
    });

    it('refreshes a cached child directory after its freshness window expires', async () => {
        let now = 1_000;
        const nowSpy = vi.spyOn(Date, 'now').mockImplementation(() => now);
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [{ name: 'old.go', path: 'src/old.go', is_dir: false }] })
            .mockResolvedValueOnce({ root: '/remote/app', path: 'src', entries: [{ name: 'new.go', path: 'src/new.go', is_dir: false }] });
        try {
            render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
            const directory = await screen.findByTestId('code-preview-workspace-directory');
            fireEvent.click(directory);
            await screen.findByText('old.go');
            fireEvent.click(directory);
            now += 15_001;
            fireEvent.click(directory);
            await screen.findByText('new.go');
            expect(getDirectory).toHaveBeenCalledTimes(3);
        } finally {
            nowSpy.mockRestore();
        }
    });

    it('does not let a stale properties request overwrite a newer selection', async () => {
        let resolveFirst: ((value: unknown) => void) | undefined;
        getDirectory.mockResolvedValue({ root: '/remote/app', entries: [
            { name: 'first.go', path: 'first.go', is_dir: false },
            { name: 'second.go', path: 'second.go', is_dir: false },
        ] });
        getEntryProperties
            .mockImplementationOnce(() => new Promise((resolve) => { resolveFirst = resolve; }))
            .mockResolvedValueOnce({ name: 'second.go', path: 'second.go', abs_path: '/remote/app/second.go', is_dir: false, size: 2, size_known: true, modified_at: 1_720_000_000, mode: '0644', extension: 'go' });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const [first, second] = await screen.findAllByTestId('code-preview-workspace-file');
        fireEvent.contextMenu(first, { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        fireEvent.contextMenu(second, { clientX: 30, clientY: 30 });
        fireEvent.click(screen.getByTestId('code-preview-workspace-context-properties'));
        await waitFor(() => expect(screen.getByTestId('code-preview-workspace-properties').textContent).toContain('/remote/app/second.go'));
        resolveFirst?.({ name: 'first.go', path: 'first.go', abs_path: '/remote/app/first.go', is_dir: false, size: 1, size_known: true, modified_at: 1_720_000_000, mode: '0644', extension: 'go' });
        await Promise.resolve();
        expect(screen.getByTestId('code-preview-workspace-properties').textContent).toContain('/remote/app/second.go');
        expect(screen.getByTestId('code-preview-workspace-properties').textContent).not.toContain('/remote/app/first.go');
    });
});

describe('CodePreviewWorkspace virtualized entries', () => {
    it('renders only the viewport for 500 entries and preserves scrolling and keyboard focus', async () => {
        getDirectory.mockResolvedValue({
            root: '/remote/app',
            entries: Array.from({ length: 500 }, (_, index) => ({ name: `file-${String(index).padStart(4, '0')}.go`, path: `file-${String(index).padStart(4, '0')}.go`, is_dir: false })),
        });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const scroller = document.querySelector('.cpws-entries') as HTMLDivElement;
        Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: 240 });
        await screen.findByText('file-0000.go');

        const tree = screen.getByTestId('code-preview-workspace-tree');
        expect(tree.style.height).toBe('12000px');
        expect(screen.getAllByTestId('code-preview-workspace-file')).toHaveLength(22);
        expect(tree.querySelectorAll('svg')).toHaveLength(22);
        expect(tree.querySelectorAll('*')).toHaveLength(132);
        expect(screen.queryByText('file-0499.go')).toBeNull();

        const first = screen.getByText('file-0000.go').closest('button') as HTMLButtonElement;
        act(() => first.focus());
        scroller.scrollTop = 1200;
        fireEvent.scroll(scroller);
        expect(screen.getByText('file-0000.go')).toBeTruthy();
        expect(screen.getByText('file-0050.go')).toBeTruthy();
        expect(first.isConnected).toBe(true);
        expect(document.activeElement).toBe(first);
        expect(screen.getAllByTestId('code-preview-workspace-file')).toHaveLength(23);

        const lastWindowEntry = screen.getByText('file-0065.go').closest('button') as HTMLButtonElement;
        fireEvent.keyDown(lastWindowEntry, { key: 'Tab' });
        await waitFor(() => expect(document.activeElement).toBe(screen.getByText('file-0066.go').closest('button')));
        expect(scroller.scrollTop).toBe(1368);
    });

    it('keeps the directory truncation notice reachable at the bottom', async () => {
        getDirectory
            .mockResolvedValueOnce({ root: '/remote/app', entries: [{ name: 'src', path: 'src', is_dir: true }] })
            .mockResolvedValueOnce({
                root: '/remote/app', path: 'src', truncated: true,
                entries: Array.from({ length: 500 }, (_, index) => ({ name: `file-${index}.go`, path: `src/file-${index}.go`, is_dir: false })),
            });
        render(<CodePreviewWorkspace projectPath="remote-task" lang="en" theme={theme} onOpenFile={vi.fn()} />);
        const scroller = document.querySelector('.cpws-entries') as HTMLDivElement;
        Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: 240 });
        fireEvent.click(await screen.findByTestId('code-preview-workspace-directory'));
        await screen.findByText('file-0.go');
        expect(screen.queryByText('Showing the first 500 items.')).toBeNull();

        scroller.scrollTop = 502 * 24 - 240;
        fireEvent.scroll(scroller);

        expect(await screen.findByText('Showing the first 500 items.')).toBeTruthy();
        expect(screen.getByText('file-499.go')).toBeTruthy();
    });
});

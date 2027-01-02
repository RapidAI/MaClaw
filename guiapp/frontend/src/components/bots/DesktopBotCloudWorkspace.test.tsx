import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DesktopBotCloudWorkspace } from './DesktopBotCloudWorkspace';

const mocks = vi.hoisted(() => ({
    listTree: vi.fn(),
    downloadFile: vi.fn(),
    openFile: vi.fn(),
    showFolder: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    ListDesktopBotWorkspaceTree: mocks.listTree,
    DownloadDesktopBotWorkspaceFile: mocks.downloadFile,
    OpenFileOrShowInFolder: mocks.openFile,
    ShowItemInFolder: mocks.showFolder,
}));

describe('DesktopBotCloudWorkspace', () => {
    beforeEach(() => {
        mocks.listTree.mockReset();
        mocks.downloadFile.mockReset();
        mocks.openFile.mockReset().mockResolvedValue(undefined);
        mocks.showFolder.mockReset().mockResolvedValue(undefined);
    });

    it('loads entries, enters a folder, and downloads a file', async () => {
        mocks.listTree
            .mockResolvedValueOnce({
                path: '/home/desktop/work/bot1',
                entries: [
                    { name: 'abc123', path: '/home/desktop/work/bot1/abc123', is_dir: true, size: 0, mtime_unix: 1700000000 },
                    { name: 'report.pdf', path: '/home/desktop/work/bot1/report.pdf', is_dir: false, size: 2048, mtime_unix: 1700000000 },
                ],
            })
            .mockResolvedValueOnce({
                path: '/home/desktop/work/bot1/abc123',
                entries: [
                    { name: 'note.txt', path: '/home/desktop/work/bot1/abc123/note.txt', is_dir: false, size: 12, mtime_unix: 1700000000 },
                ],
            });
        mocks.downloadFile.mockResolvedValueOnce('C:\\Users\\alice\\MaClaw\\bot1\\workspace\\note.txt');

        render(<DesktopBotCloudWorkspace botId="bot1" lang="zh-CN" />);

        await waitFor(() => {
            expect(screen.getByTestId('desktop-bot-cloud-workspace-table')).toBeTruthy();
        });
        expect(mocks.listTree).toHaveBeenCalledWith('bot1', '', '');

        fireEvent.click(screen.getByText('abc123'));
        await waitFor(() => {
            expect(mocks.listTree).toHaveBeenCalledWith('bot1', '', '/home/desktop/work/bot1/abc123');
        });
        expect(screen.getByTestId('desktop-bot-cloud-workspace-up')).toBeTruthy();

        fireEvent.click(screen.getByText('note.txt'));
        await waitFor(() => {
            expect(mocks.downloadFile).toHaveBeenCalledWith('bot1', '/home/desktop/work/bot1/abc123/note.txt');
            expect(mocks.openFile).toHaveBeenCalledWith('C:\\Users\\alice\\MaClaw\\bot1\\workspace\\note.txt');
        });
    });

    it('shows empty state when workspace has no files', async () => {
        mocks.listTree.mockResolvedValueOnce({ path: '/home/desktop/work/bot1', entries: [] });
        render(<DesktopBotCloudWorkspace botId="bot1" lang="zh-CN" />);
        await waitFor(() => {
            expect(screen.getByTestId('desktop-bot-cloud-workspace-empty')).toBeTruthy();
        });
    });
});

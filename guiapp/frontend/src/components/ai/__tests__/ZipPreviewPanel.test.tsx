import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { lightCodePreviewTheme } from '../CodePreviewPanel';
import { ZipPreviewPanel } from '../ZipPreviewPanel';

const listZip = vi.fn();

vi.mock('../../../utils/wailsAppModule', () => ({
    getWailsAppModule: vi.fn(async () => ({ GetZipPreviewDirectory: (...args: unknown[]) => listZip(...args) })),
}));

beforeEach(() => {
    listZip.mockReset();
});

afterEach(() => {
    cleanup();
});

describe('ZipPreviewPanel', () => {
    it('shows folders and files, enters a folder, and returns to the parent', async () => {
        listZip.mockImplementation(async (_path: string, inner: string) => {
            if (inner === 'docs') {
                return {
                    path: 'docs',
                    entries: [
                        { name: 'sub', path: 'docs/sub', is_dir: true },
                        { name: 'readme.txt', path: 'docs/readme.txt', is_dir: false },
                    ],
                };
            }
            return {
                path: '',
                entries: [
                    { name: 'docs', path: 'docs', is_dir: true },
                    { name: 'root.txt', path: 'root.txt', is_dir: false },
                ],
            };
        });
        render(<ZipPreviewPanel absPath="D:/archive/demo.zip" fileName="demo.zip" theme={lightCodePreviewTheme} lang="zh-Hans" />);

        expect(await screen.findByTestId('zip-preview-directory')).toBeTruthy();
        expect(listZip).toHaveBeenCalledWith('D:/archive/demo.zip', '');
        expect(screen.getByTestId('zip-preview-file').tagName).toBe('DIV');
        expect(screen.getByTestId('zip-preview-file').textContent).toContain('root.txt');

        fireEvent.click(screen.getByTestId('zip-preview-directory'));
        await waitFor(() => expect(listZip).toHaveBeenLastCalledWith('D:/archive/demo.zip', 'docs'));
        expect(await screen.findByText('readme.txt')).toBeTruthy();
        expect(screen.getByTestId('zip-preview-crumb').textContent).toBe('docs');

        fireEvent.click(screen.getByTestId('zip-preview-up'));
        await waitFor(() => expect(listZip).toHaveBeenLastCalledWith('D:/archive/demo.zip', ''));
        expect(await screen.findByText('root.txt')).toBeTruthy();
    });

    it('lists the root folder again from the breadcrumb', async () => {
        listZip.mockImplementation(async (_path: string, inner: string) => (
            inner === 'docs'
                ? { path: 'docs', entries: [{ name: 'a.txt', path: 'docs/a.txt', is_dir: false }] }
                : { path: '', entries: [{ name: 'docs', path: 'docs', is_dir: true }] }
        ));
        render(<ZipPreviewPanel absPath="D:/archive/demo.zip" fileName="demo.zip" theme={lightCodePreviewTheme} lang="en" />);
        fireEvent.click(await screen.findByTestId('zip-preview-directory'));
        expect(await screen.findByText('a.txt')).toBeTruthy();
        fireEvent.click(screen.getByTestId('zip-preview-root'));
        await waitFor(() => expect(listZip).toHaveBeenLastCalledWith('D:/archive/demo.zip', ''));
        expect(await screen.findByTestId('zip-preview-directory')).toBeTruthy();
    });

    it('keeps the current folder when the UI language changes', async () => {
        listZip.mockImplementation(async (_path: string, inner: string) => (
            inner === 'docs'
                ? { path: 'docs', entries: [{ name: 'a.txt', path: 'docs/a.txt', is_dir: false }] }
                : { path: '', entries: [{ name: 'docs', path: 'docs', is_dir: true }] }
        ));
        const view = render(<ZipPreviewPanel absPath="D:/archive/demo.zip" fileName="demo.zip" theme={lightCodePreviewTheme} lang="zh-Hans" />);
        fireEvent.click(await screen.findByTestId('zip-preview-directory'));
        expect(await screen.findByText('a.txt')).toBeTruthy();
        expect(listZip).toHaveBeenCalledTimes(2);
        view.rerender(<ZipPreviewPanel absPath="D:/archive/demo.zip" fileName="demo.zip" theme={lightCodePreviewTheme} lang="en" />);
        expect(screen.getByText('a.txt')).toBeTruthy();
        await waitFor(() => expect(listZip).toHaveBeenCalledTimes(2));
    });

    it('renders an empty folder and truncation notice', async () => {
        listZip.mockResolvedValueOnce({ path: '', entries: [] });
        const view = render(<ZipPreviewPanel absPath="D:/archive/empty.zip" theme={lightCodePreviewTheme} lang="zh-Hans" />);
        expect(await screen.findByTestId('zip-preview-empty')).toBeTruthy();
        view.unmount();

        listZip.mockResolvedValueOnce({
            path: '',
            entries: [{ name: 'a.txt', path: 'a.txt', is_dir: false }],
            truncated: true,
        });
        render(<ZipPreviewPanel absPath="D:/archive/big.zip" theme={lightCodePreviewTheme} lang="zh-Hans" />);
        expect(await screen.findByTestId('zip-preview-truncated')).toBeTruthy();
    });

    it('localizes an invalid archive error', async () => {
        listZip.mockRejectedValueOnce(new Error('GetZipPreviewDirectory: 不是有效的 ZIP 文件'));
        render(<ZipPreviewPanel absPath="D:/archive/broken.zip" theme={lightCodePreviewTheme} lang="en" />);
        expect((await screen.findByTestId('zip-preview-error')).textContent).toContain('This is not a valid ZIP file');
    });
});

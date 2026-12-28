import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MATERIAL_HARD_MAX_BYTES, MATERIAL_MAX_BYTES, filesFromTransfer, materialLimitBytes, materialsBlock, splitMaterials, uploadMaterial, withMaterials } from './desktopBotMaterials';
import { DesktopBotMaterialChips, DesktopBotMaterialStrip, resetSentMaterialPreviewCacheForTests } from './DesktopBotMaterialStrip';

const iconLookups = vi.hoisted(() => [] as string[]);

vi.mock('../ai/attachmentFileTypeIcon', () => ({
    fileTypeIconCacheKey: (filePath: string) => {
        const name = filePath.split(/[\\/]/).pop() || filePath;
        const dot = name.lastIndexOf('.');
        return dot < 0 ? name.toLowerCase() : name.slice(dot).toLowerCase();
    },
    loadFileTypeIcon: (filePath: string) => {
        iconLookups.push(filePath);
        return Promise.resolve(
            filePath.toLowerCase().endsWith('.pdf') ? '' : 'data:image/png;base64,AAAA',
        );
    },
    resolvedFileTypeIcons: new Map<string, string>(),
    attachmentKindLabel: (fileName: string) => {
        const raw = (fileName.match(/\.([^./\\]+)$/)?.[1] || '').trim();
        return raw ? raw.slice(0, 4).toUpperCase() : 'FILE';
    },
}));

function fakeFile(bytes: number[], name: string) {
    const data = new Uint8Array(bytes);
    const make = (from: number, to: number): Blob & { name: string } => {
        const part = data.slice(from, to);
        return { name, size: part.length, slice: (a: number, b: number) => make(from + a, from + Math.min(b, part.length)), arrayBuffer: async () => part.buffer } as unknown as Blob & { name: string };
    };
    return make(0, data.length);
}

describe('uploadMaterial', () => {
    it('sends chunks in order and returns the remote path', async () => {
        const calls: Array<[number, number, string]> = [];
        const progress: number[] = [];
        const upload = vi.fn(async (_bot: string, _id: string, _name: string, offset: number, total: number, data: string) => {
            calls.push([offset, total, atob(data)]);
            return offset + atob(data).length >= total ? { done: true, path: '~/素材/助手/a.bin' } : { done: false };
        });
        const path = await uploadMaterial(fakeFile([97, 98, 99, 100, 101], 'a.bin'), 'bot', upload, sent => progress.push(sent), 'up-test-0001', 2);
        expect(path).toBe('~/素材/助手/a.bin');
        expect(calls).toEqual([[0, 5, 'ab'], [2, 5, 'cd'], [4, 5, 'e']]);
        expect(progress).toEqual([2, 4, 5]);
    });

    it('refuses oversize files and surfaces upload errors', async () => {
        const upload = vi.fn();
        const big = { name: 'v.mp4', size: MATERIAL_MAX_BYTES + 1, slice: () => fakeFile([], 'x') } as unknown as Blob & { name: string };
        await expect(uploadMaterial(big, 'bot', upload, () => undefined)).rejects.toThrow('too_large');
        expect(upload).not.toHaveBeenCalled();
        const failing = vi.fn(async () => { throw new Error('MaClawSrv 不可达'); });
        await expect(uploadMaterial(fakeFile([1], 'a'), 'bot', failing, () => undefined)).rejects.toThrow('不可达');
        expect(failing).toHaveBeenCalledTimes(3);
    });

    it('uses the team limit when one is configured', async () => {
        // The same 2 GB file is refused at the 200 MB fallback but accepted
        // once the person confirms an oversize send.
        const oversizeArgs: Array<boolean | undefined> = [];
        const upload = vi.fn(async (_bot: string, _id: string, _name: string, _offset: number, _total: number, _data: string, oversize?: boolean) => {
            oversizeArgs.push(oversize);
            return { done: true, path: '~/素材/助手/v.mp4' };
        });
        const big = { name: 'v.mp4', size: MATERIAL_HARD_MAX_BYTES, slice: () => fakeFile([1], 'x') } as unknown as Blob & { name: string };
        await expect(uploadMaterial(big, 'bot', upload, () => undefined)).rejects.toThrow('too_large');
        await expect(uploadMaterial(big, 'bot', upload, () => undefined, undefined, MATERIAL_HARD_MAX_BYTES, undefined, MATERIAL_HARD_MAX_BYTES, true)).resolves.toBe('~/素材/助手/v.mp4');
        expect(upload).toHaveBeenCalledTimes(1);
        expect(oversizeArgs).toEqual([true]);
        // The team setting stops at 1 GB; a confirmed send may go to the 2 GB
        // transport ceiling.
        expect(materialLimitBytes(1024)).toBe(1024 * 1024 * 1024);
        expect(materialLimitBytes(512)).toBe(512 * 1024 * 1024);
        // A missing or out-of-range value falls back to the 200 MB Hub default.
        expect(materialLimitBytes(0)).toBe(MATERIAL_MAX_BYTES);
        expect(materialLimitBytes(5000)).toBe(1024 * 1024 * 1024);
    });

    it('resumes from the server offset and stops when the chip is gone', async () => {
        const calls: number[] = [];
        const upload = vi.fn(async (_bot: string, _id: string, _name: string, offset: number) => {
            calls.push(offset);
            if (offset === 0) return { received: 2 };
            if (calls.filter(item => item === 2).length === 1) return { received: 2 };
            return offset + 2 >= 5 ? { done: true, path: '~/素材/助手/a.bin', received: 5 } : { received: offset + 2 };
        });
        const path = await uploadMaterial(fakeFile([97, 98, 99, 100, 101], 'a.bin'), 'bot', upload, () => undefined, 'up-test-0001', 2);
        expect(path).toBe('~/素材/助手/a.bin');
        expect(calls).toEqual([0, 2, 2, 4]);
        const stalled = vi.fn(async () => ({ received: 0 }));
        await expect(uploadMaterial(fakeFile([97, 98, 99], 'a.bin'), 'bot', stalled, () => undefined, 'up-test-0002', 2)).rejects.toThrow('stalled');
        const cancelled = vi.fn(async () => { throw new Error('cancelled'); });
        await expect(uploadMaterial(fakeFile([97], 'a.bin'), 'bot', cancelled, () => undefined)).rejects.toThrow('cancelled');
        expect(cancelled).toHaveBeenCalledTimes(1);
        const blocked = vi.fn();
        await expect(uploadMaterial(fakeFile([97], 'a.bin'), 'bot', blocked, () => undefined, 'up-test-0003', undefined, () => false)).rejects.toThrow('cancelled');
        expect(blocked).not.toHaveBeenCalled();
    });
});

describe('filesFromTransfer', () => {
    it('keeps a file that is only on the item list, once', () => {
        const file = new File(['png'], 'shot.png', { type: 'image/png' });
        const again = new File(['png'], 'shot.png', { type: 'image/png', lastModified: file.lastModified });
        const got = filesFromTransfer({
            items: [{ kind: 'file', getAsFile: () => file }, { kind: 'string', getAsFile: () => null }],
            files: [again],
        });
        expect(got).toEqual([file]);
        expect(filesFromTransfer({ files: { length: 0 }, items: [] })).toEqual([]);
    });
    it('does not duplicate a clipboard image when items and files have different lastModified timestamps', () => {
        const fromItem = new File(['png-bytes'], 'image.png', { type: 'image/png', lastModified: 1700000000001 });
        const fromFiles = new File(['png-bytes'], 'image.png', { type: 'image/png', lastModified: 1700000000015 });
        const got = filesFromTransfer({
            items: [{ kind: 'file', getAsFile: () => fromItem }],
            files: [fromFiles],
        });
        expect(got).toEqual([fromItem]);
    });
    it('falls back to files when items has no files', () => {
        const file = new File(['png-bytes'], 'image.png', { type: 'image/png' });
        expect(filesFromTransfer({ items: [{ kind: 'string', getAsFile: () => null }], files: [file] })).toEqual([file]);
    });
});

describe('materials block', () => {
    it('round-trips text and paths', () => {
        const content = withMaterials('用这些图发小红书', ['~/素材/助手/a.png', '~/素材/助手/b.mp4'], 'zh');
        expect(content).toBe('用这些图发小红书\n\n[素材]\n- ~/素材/助手/a.png\n- ~/素材/助手/b.mp4');
        expect(splitMaterials(content)).toEqual({ text: '用这些图发小红书', paths: ['~/素材/助手/a.png', '~/素材/助手/b.mp4'] });
    });
    it('fills in a sentence when only files are sent, and leaves plain text alone', () => {
        expect(withMaterials('  ', ['~/素材/x/a.png'], 'zh').startsWith('这些是给你的素材。\n\n[素材]')).toBe(true);
        expect(withMaterials('hi', [], 'en')).toBe('hi');
        expect(materialsBlock([])).toBe('');
        expect(splitMaterials('普通消息')).toEqual({ text: '普通消息', paths: [] });
        expect(splitMaterials('a\n[素材]\nnot a list')).toEqual({ text: 'a\n[素材]\nnot a list', paths: [] });
    });
});

describe('DesktopBotMaterialStrip', () => {
    afterEach(() => {
        iconLookups.length = 0;
        resetSentMaterialPreviewCacheForTests();
        cleanup();
    });
    it('shows progress, errors and done files, and attaches picked files', async () => {
        const onAttach = vi.fn();
        const onRemove = vi.fn();
        render(<DesktopBotMaterialStrip lang="zh" onAttach={onAttach} onRemove={onRemove} items={[
            { id: '1', name: 'a.png', size: 100, sent: 50, status: 'uploading' },
            { id: '2', name: 'b.mp4', size: 300 * 1024 * 1024, sent: 0, status: 'error', error: 'too_large' },
            { id: '3', name: 'c.pdf', size: 2048, sent: 2048, status: 'done', path: '~/素材/x/c.pdf' },
            { id: '4', name: 'D:\\clips\\录屏2026.mov', size: 10, sent: 10, status: 'done', path: '~/素材/x/录屏2026.mov' },
        ]} />);
        const items = screen.getAllByTestId('desktop-bot-material');
        expect(screen.getByRole('list', { name: '已附加文件' })).toBeTruthy();
        expect(items[0].textContent).toContain('a.png');
        expect(items[0].textContent).toContain('50%');
        await waitFor(() => expect(items[0].querySelector('[data-testid="desktop-bot-material-icon"]')?.getAttribute('src')).toBe('data:image/png;base64,AAAA'));
        expect(items[1].textContent).toContain('b.mp4');
        expect(items[1].textContent).toContain('超过 200 MB');
        expect(items[2].textContent).toContain('c.pdf');
        expect(items[2].textContent).not.toContain('~/素材');
        expect(items[2].querySelector('.desktop-bot-materials__meta')?.className).toContain('is-quiet');
        expect(items[0].querySelector('.desktop-bot-materials__meta')?.className).not.toContain('is-quiet');
        expect(items[2].getAttribute('title')).toBe('c.pdf · 2 KB');
        await waitFor(() => expect(items[2].querySelector('.desktop-bot-materials__badge')?.textContent).toBe('PDF'));
        expect(items[3].textContent).toContain('录屏2026.mov');
        expect(items[3].textContent).not.toContain('D:\\clips');
        expect(items[3].textContent).not.toContain('~/素材');
        await waitFor(() => expect(iconLookups).toContain('D:\\clips\\录屏2026.mov'));
        expect(iconLookups).not.toContain('~/素材/x/录屏2026.mov');
        expect(iconLookups).toContain('a.png');
        const attach = screen.getByTestId('desktop-bot-attach');
        expect(attach.className).not.toContain('desktop-bot-chat__action');
        expect(attach.querySelector('svg')).toBeTruthy();
        fireEvent.click(screen.getAllByTestId('desktop-bot-material-remove')[1]);
        expect(onRemove).toHaveBeenCalledWith('2');
        const file = new File(['x'], 'pick.png', { type: 'image/png' });
        fireEvent.change(screen.getByTestId('desktop-bot-attach-input'), { target: { files: [file] } });
        expect(onAttach).toHaveBeenCalledWith([file]);
    });
    it('names the configured limit on a too-large chip', () => {
        render(<DesktopBotMaterialStrip lang="zh" maxBytes={1024 * 1024 * 1024} onAttach={vi.fn()} onRemove={vi.fn()} items={[
            { id: '1', name: 'v.mp4', size: 1500 * 1024 * 1024, sent: 0, status: 'error', error: 'too_large' },
        ]} />);
        expect(screen.getByTestId('desktop-bot-material').textContent).toContain('超过 1 GB');
    });
    it('names the transport ceiling when confirmation cannot help', () => {
        render(<DesktopBotMaterialStrip lang="zh" maxBytes={1024 * 1024 * 1024} onAttach={vi.fn()} onRemove={vi.fn()} items={[
            { id: '1', name: 'v.mp4', size: 3 * 1024 * 1024 * 1024, sent: 0, status: 'error', error: 'too_large_max' },
        ]} />);
        expect(screen.getByTestId('desktop-bot-material').textContent).toContain('超过 2 GB');
    });
    it('renders sent file chips by name', () => {
        render(<DesktopBotMaterialChips paths={['~/素材/x/封面.png']} />);
        expect(screen.getByTestId('desktop-bot-message-materials').textContent).toContain('封面.png');
    });
    it('keeps the paperclip as a wash icon and parks chips on their own row', () => {
        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');
        const attach = css.match(/\.desktop-bot-materials__attach\s*\{[^}]*\}/)?.[0] || '';
        expect(attach).toContain('width: 30px');
        expect(attach).toContain('height: 28px');
        expect(attach).toMatch(/background:\s*color-mix/);
        expect(attach).not.toMatch(/background:\s*var\(--mc-accent/);
        expect(attach).not.toMatch(/rgba\(255,\s*255,\s*255/);
        expect(attach).toContain('box-sizing: border-box');
        expect(css).toMatch(/\.desktop-bot-chat__form\s*\{[^}]*padding:\s*12px 12px 10px/);
        expect(css).toMatch(/\.desktop-bot-chat__form textarea\s*\{[^}]*min-width:\s*0/);
        expect(css).toMatch(/\.desktop-bot-materials__strip\s*\{[^}]*flex:\s*1 0 100%/);
        expect(css).toMatch(/\.desktop-bot-materials__strip\s*\{[^}]*max-height:\s*120px/);
        expect(css).toMatch(/\.desktop-bot-materials__strip \.desktop-bot-materials__name\s*\{[^}]*flex:\s*1 1 auto/);
        expect(css).toMatch(/\.desktop-bot-materials__strip \.desktop-bot-materials__name\s*\{[^}]*max-width:\s*220px/);
        expect(css).toMatch(/\.desktop-bot-materials__strip \.desktop-bot-materials__meta\s*\{[^}]*flex-shrink:\s*0/);
        expect(css).toMatch(/\.desktop-bot-materials__strip \.desktop-bot-materials__meta\.is-quiet\s*\{[^}]*clip:\s*rect/);
        expect(css).not.toMatch(/\.desktop-bot-materials__strip \.desktop-bot-materials__name\s*,/);
    });
    it('omits the chip row when nothing is attached', () => {
        render(<DesktopBotMaterialStrip lang="zh" onAttach={vi.fn()} onRemove={vi.fn()} items={[]} />);
        expect(screen.queryByRole('list', { name: '已附加文件' })).toBeNull();
        expect(screen.getByTestId('desktop-bot-attach')).toBeTruthy();
    });
    it('renders clickable image thumbnails in the pending strip and falls back on error', async () => {
        const onPreview = vi.fn();
        render(<DesktopBotMaterialStrip lang="zh" onAttach={vi.fn()} onRemove={vi.fn()} onPreview={onPreview} items={[
            { id: '1', name: 'image.png', size: 120, sent: 120, status: 'done', path: '~/素材/x/image.png', previewUrl: 'blob:test-image' },
        ]} />);
        const thumb = screen.getByTestId('desktop-bot-material-thumb') as HTMLButtonElement;
        expect(thumb.querySelector('img')?.getAttribute('src')).toBe('blob:test-image');
        fireEvent.click(thumb);
        expect(onPreview).toHaveBeenCalledWith('blob:test-image', thumb);
        fireEvent.error(thumb.querySelector('img')!);
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-material-thumb')).toBeNull());
    });
    it('renders clickable image thumbnails in sent messages from local cache or remote loader', async () => {
        const onPreview = vi.fn();
        const loadRemotePreview = vi.fn(async (_botId: string, path: string) =>
            path.endsWith('remote.png') ? 'data:image/png;base64,BBBB' : '',
        );
        render(
            <DesktopBotMaterialChips
                botId="bot_1"
                lang="zh"
                paths={['~/素材/x/local.png', '~/素材/x/remote.png', '~/素材/x/doc.pdf']}
                previewByPath={{ '~/素材/x/local.png': 'blob:local-img' }}
                loadRemotePreview={loadRemotePreview}
                onPreview={onPreview}
            />,
        );
        await waitFor(() => expect(screen.getAllByTestId('desktop-bot-material-sent-thumb')).toHaveLength(2));
        const thumbs = screen.getAllByTestId('desktop-bot-material-sent-thumb') as HTMLButtonElement[];
        expect(thumbs[0].querySelector('img')?.getAttribute('src')).toBe('blob:local-img');
        expect(thumbs[1].querySelector('img')?.getAttribute('src')).toBe('data:image/png;base64,BBBB');
        expect(loadRemotePreview).toHaveBeenCalledTimes(1);
        expect(loadRemotePreview).toHaveBeenCalledWith('bot_1', '~/素材/x/remote.png');
        fireEvent.click(thumbs[0]);
        expect(onPreview).toHaveBeenCalledWith('blob:local-img', thumbs[0]);
        expect(screen.getByTestId('desktop-bot-message-materials').textContent).toContain('doc.pdf');
    });
    it('deduplicates concurrent remote preview fetches and caches misses', async () => {
        const loadRemotePreview = vi.fn(async (_botId: string, path: string) =>
            path.endsWith('shared.png') ? 'data:image/png;base64,CCCC' : '',
        );
        const { unmount } = render(
            <>
                <DesktopBotMaterialChips userId="u1" botId="bot_1" paths={['~/素材/x/shared.png']} loadRemotePreview={loadRemotePreview} />
                <DesktopBotMaterialChips userId="u1" botId="bot_1" paths={['~/素材/x/shared.png']} loadRemotePreview={loadRemotePreview} />
                <DesktopBotMaterialChips userId="u1" botId="bot_1" paths={['~/素材/x/missing.png']} loadRemotePreview={loadRemotePreview} />
            </>,
        );
        await waitFor(() => expect(screen.getAllByTestId('desktop-bot-material-sent-thumb')).toHaveLength(2));
        expect(loadRemotePreview).toHaveBeenCalledTimes(2);
        unmount();

        // Remounting for the same user should hit both the success cache and miss cache.
        render(
            <>
                <DesktopBotMaterialChips userId="u1" botId="bot_1" paths={['~/素材/x/shared.png']} loadRemotePreview={loadRemotePreview} />
                <DesktopBotMaterialChips userId="u1" botId="bot_1" paths={['~/素材/x/missing.png']} loadRemotePreview={loadRemotePreview} />
            </>,
        );
        expect(screen.getAllByTestId('desktop-bot-material-sent-thumb')).toHaveLength(1);
        expect(loadRemotePreview).toHaveBeenCalledTimes(2);

        // A different user must not reuse the previous user's cache entry.
        render(<DesktopBotMaterialChips userId="u2" botId="bot_1" paths={['~/素材/x/shared.png']} loadRemotePreview={loadRemotePreview} />);
        await waitFor(() => expect(loadRemotePreview).toHaveBeenCalledTimes(3));
    });
});

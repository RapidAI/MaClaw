import { fireEvent, render, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { lightCodePreviewTheme } from '../../ai/CodePreviewPanel';
import { fitDocxToPane } from '../../ai/DocxPreviewPanel';
import { FilePreviewView, filePreviewUsesSpecialRenderer, isAssistantSourcePreview } from '../FilePreviewView';
import { PreviewTaskResultFile, SaveCodingWorkbenchTextFile } from '../../../../wailsjs/go/main/App';

vi.mock('docx-preview', () => ({
    renderAsync: vi.fn(async (_data: ArrayBuffer, el: HTMLElement) => {
        const page = document.createElement('section');
        page.textContent = 'rendered-docx';
        el.appendChild(page);
    }),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(),
    EventsOff: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    PreviewTaskResultFile: vi.fn(async (path: string) => {
        if (String(path).endsWith('.pdf')) {
            return { kind: 'pdf', preview_url: '/maclaw-preview/v1/file?t=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' };
        }
        if (String(path).endsWith('.png')) {
            return { kind: 'image', preview_url: '/maclaw-preview/v1/file?t=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb' };
        }
        if (String(path).endsWith('.docx')) {
            return { kind: 'docx', preview_url: '/maclaw-preview/v1/file?t=cccccccccccccccccccccccccccccccc' };
        }
        if (String(path).endsWith('.xlsx')) {
            return { kind: 'xlsx', preview_url: '/maclaw-preview/v1/file?t=dddddddddddddddddddddddddddddddd', content: 'plain' };
        }
        if (String(path).includes('missing.html')) {
            throw new Error('文件不存在');
        }
        if (String(path).endsWith('.html')) {
            return { kind: 'text', language: 'html', content: '<html><body>Hi</body></html>' };
        }
        if (String(path).endsWith('.mp4') || String(path).endsWith('.mp3')) {
            return {
                kind: String(path).endsWith('.mp3') ? 'audio' : 'video',
                preview_url: '/maclaw-preview/v1/file?t=eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee',
            };
        }
        return { kind: 'text', content: 'plain' };
    }),
    AIAssistantAttachmentFullDataURL: vi.fn(async () => ''),
    PptxPreviewEnsure: vi.fn(async () => ({
        images: ['D:/decks/slide_001.png'],
    })),
    PptxSlideThumbnailDataURL: vi.fn(async () => 'data:image/png;base64,thumb'),
    SaveCodingWorkbenchTextFile: vi.fn(async () => undefined),
    CompileLatexWorkbenchFile: vi.fn(async () => ({})),
    GetCodingWorkbenchFilePreview: vi.fn(async () => ({ content: '' })),
    GetZipPreviewDirectory: vi.fn(async () => ({
        path: '',
        entries: [
            { name: 'docs', path: 'docs', is_dir: true },
            { name: 'readme.txt', path: 'readme.txt', is_dir: false },
        ],
    })),
}));

describe('filePreviewUsesSpecialRenderer', () => {
    it('covers visual and formatted documents, not source', () => {
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.pptx', absPath: 'D:/a.pptx' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.pptx' })).toBe(false);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.docx', absPath: 'D:/a.docx' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.docx' })).toBe(false);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.xlsx', absPath: 'D:/a.xlsx' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.xlsx' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'bundle.zip', absPath: 'D:/bundle.zip' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'bundle.zip' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.md' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.html' })).toBe(false);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'icon.svg' })).toBe(false);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'a.go' })).toBe(false);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'main.tex', absPath: 'D:/paper/main.tex' })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'main.tex', latexWorkbench: true })).toBe(true);
        expect(filePreviewUsesSpecialRenderer({ fileName: 'main.tex' })).toBe(false);
        expect(isAssistantSourcePreview({ fileName: 'icon.svg' })).toBe(true);
        expect(isAssistantSourcePreview({ fileName: 'photo.png' })).toBe(false);
    });
});

describe('FilePreviewView', () => {
    it('renders a Word document in its own layout instead of a text extract', async () => {
        const fetchMock = vi.fn(async () => ({
            ok: true,
            arrayBuffer: async () => new ArrayBuffer(8),
        }));
        vi.stubGlobal('fetch', fetchMock);
        const { getByTestId, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'brief.docx', absPath: 'D:/docs/brief.docx' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        await waitFor(() => expect(getByTestId('docx-preview-panel').textContent).toContain('rendered-docx'));
        expect(queryByTestId('office-preview-panel')).toBeNull();
        expect(fetchMock).toHaveBeenCalled();
        vi.unstubAllGlobals();
    });

    it('renders a workbook in the grid layout instead of a text extract', async () => {
        const fetchMock = vi.fn(async () => ({
            ok: true,
            arrayBuffer: async () => new ArrayBuffer(8),
        }));
        vi.stubGlobal('fetch', fetchMock);
        const { getByTestId, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'sheet.xlsx', absPath: 'D:/docs/sheet.xlsx' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        await waitFor(() => expect(getByTestId('xlsx-preview-panel')).toBeTruthy());
        expect(queryByTestId('office-preview-panel')).toBeNull();
        expect(fetchMock).toHaveBeenCalled();
        vi.unstubAllGlobals();
    });

    it('renders a ZIP archive as a folder listing instead of source text', async () => {
        const { getByTestId, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'bundle.zip', absPath: 'D:/docs/bundle.zip' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        await waitFor(() => expect(getByTestId('zip-preview-panel')).toBeTruthy());
        expect(getByTestId('zip-preview-directory').textContent).toContain('docs');
        expect(getByTestId('zip-preview-file').textContent).toContain('readme.txt');
        expect(queryByTestId('code-preview-plain-view')).toBeNull();
    });

    it('yields a workbook without a local original to the parent extract view', () => {
        const { getByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'sheet.xlsx', content: '提取文本' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            >
                <div data-testid="extract-child">提取文本</div>
            </FilePreviewView>,
        );
        expect(getByTestId('extract-child')).toBeTruthy();
        expect(getByTestId('extract-child').textContent).toContain('提取文本');
    });

    it('renders a workbook without a local original as the office extract', () => {
        const { getByTestId, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'sheet.xlsx', content: '发放明细表 提取行' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        expect(getByTestId('office-preview-panel')).toBeTruthy();
        expect(getByTestId('office-preview-panel').textContent).toContain('发放明细表');
        expect(queryByTestId('xlsx-preview-panel')).toBeNull();
    });

    it('scales a wide Word page down to the preview pane and keeps the left edge', () => {
        const scroll = document.createElement('div');
        const body = document.createElement('div');
        const wrapper = document.createElement('div');
        wrapper.className = 'maclaw-docx-wrapper';
        wrapper.style.alignItems = 'center';
        const page = document.createElement('section');
        wrapper.appendChild(page);
        body.appendChild(wrapper);
        Object.defineProperty(wrapper, 'scrollWidth', { configurable: true, value: 800 });
        Object.defineProperty(scroll, 'clientWidth', { configurable: true, value: 408 });
        let top = 240;
        Object.defineProperty(scroll, 'scrollTop', {
            configurable: true,
            get: () => top,
            set: (value: number) => { top = value; },
        });
        fitDocxToPane(scroll, body);
        expect(wrapper.style.alignItems).toBe('flex-start');
        expect(body.style.getPropertyValue('zoom')).toBe('0.5');
        expect(scroll.scrollLeft).toBe(0);
        expect(top).toBe(240);
    });

    it('fits a Word page beside the annotator rail instead of under it', () => {
        const scroll = document.createElement('div');
        const annotator = document.createElement('div');
        annotator.className = 'companion-doc-annotator companion-doc-annotator--sheet';
        const rail = document.createElement('div');
        rail.className = 'companion-pdf-bookmark-column companion-annotator-rail';
        Object.defineProperty(rail, 'offsetWidth', { configurable: true, value: 156 });
        annotator.appendChild(rail);
        const body = document.createElement('div');
        body.className = 'companion-doc-annotator-body';
        const wrapper = document.createElement('div');
        wrapper.className = 'maclaw-docx-wrapper';
        wrapper.appendChild(document.createElement('section'));
        body.appendChild(wrapper);
        annotator.appendChild(body);
        scroll.appendChild(annotator);
        Object.defineProperty(wrapper, 'scrollWidth', { configurable: true, value: 800 });
        Object.defineProperty(scroll, 'clientWidth', { configurable: true, value: 808 });
        fitDocxToPane(scroll, body);
        // 808 pane - 156 rail - 8 gap = 644 left for the 800-wide sheet.
        expect(body.style.getPropertyValue('zoom')).toBe(String(644 / 800));
        expect(scroll.scrollLeft).toBe(0);
    });

    it('drops a Word page tree that finishes after the preview is gone', async () => {
        const docx = await import('docx-preview');
        const renderAsync = vi.mocked(docx.renderAsync);
        const original = renderAsync.getMockImplementation();
        let finish: () => void = () => {};
        renderAsync.mockImplementation(async (_data: ArrayBuffer, el: HTMLElement) => {
            await new Promise<void>((resolve) => { finish = resolve; });
            const page = document.createElement('section');
            page.textContent = 'late-docx';
            el.appendChild(page);
        });
        const fetchMock = vi.fn(async () => ({
            ok: true,
            arrayBuffer: async () => new ArrayBuffer(8),
        }));
        vi.stubGlobal('fetch', fetchMock);
        try {
            const view = render(
                <FilePreviewView
                    file={{ fileName: 'brief.docx', absPath: 'D:/docs/brief.docx' }}
                    theme={lightCodePreviewTheme}
                    lang="zh"
                />,
            );
            await waitFor(() => expect(renderAsync).toHaveBeenCalled());
            const bodyHost = renderAsync.mock.calls.at(-1)?.[1] as HTMLElement;
            view.unmount();
            finish();
            await waitFor(() => expect(bodyHost.childElementCount).toBe(0));
        } finally {
            if (original) renderAsync.mockImplementation(original);
            vi.unstubAllGlobals();
        }
    });

    it('drops a Word page tree when layout throws after the preview is gone', async () => {
        const docx = await import('docx-preview');
        const renderAsync = vi.mocked(docx.renderAsync);
        const original = renderAsync.getMockImplementation();
        let finish: () => void = () => {};
        renderAsync.mockImplementation(async (_data: ArrayBuffer, body: HTMLElement, style?: HTMLElement) => {
            await new Promise<void>((resolve) => { finish = resolve; });
            const page = document.createElement('section');
            page.textContent = 'partial-docx';
            body.appendChild(page);
            style?.appendChild(document.createElement('style'));
            throw new Error('layout failed');
        });
        const fetchMock = vi.fn(async () => ({
            ok: true,
            arrayBuffer: async () => new ArrayBuffer(8),
        }));
        vi.stubGlobal('fetch', fetchMock);
        try {
            const view = render(
                <FilePreviewView
                    file={{ fileName: 'brief.docx', absPath: 'D:/docs/brief.docx' }}
                    theme={lightCodePreviewTheme}
                    lang="zh"
                />,
            );
            await waitFor(() => expect(renderAsync).toHaveBeenCalled());
            const call = renderAsync.mock.calls.at(-1);
            const bodyHost = call?.[1] as HTMLElement;
            const styleHost = call?.[2] as HTMLElement;
            view.unmount();
            finish();
            await waitFor(() => {
                expect(bodyHost.childElementCount).toBe(0);
                expect(styleHost.childElementCount).toBe(0);
            });
        } finally {
            if (original) renderAsync.mockImplementation(original);
            vi.unstubAllGlobals();
        }
    });

    it('renders a PDF reader', async () => {
        const { getByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'report.pdf', absPath: 'D:/docs/report.pdf', language: 'pdf' }}
                theme={lightCodePreviewTheme}
                lang="en"
            />,
        );
        await waitFor(() => expect(getByTestId('pdf-preview-panel')).toBeTruthy());
    });

    it('keeps raster images as images even if a parent passes children', async () => {
        const { queryByText, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'photo.png', absPath: 'D:/docs/photo.png' }}
                theme={lightCodePreviewTheme}
                lang="en"
            >
                <div>diff-child</div>
            </FilePreviewView>,
        );
        expect(queryByText('diff-child')).toBeNull();
        await waitFor(() => expect(
            queryByTestId('image-preview-loading')
            || queryByTestId('image-preview-panel')
            || queryByTestId('image-preview-error'),
        ).toBeTruthy());
    });

    it('paints a cited remote image without reading a local file', () => {
        const { getByTestId } = render(
            <FilePreviewView
                file={{
                    fileName: 'image.png',
                    filePath: 'chat-image-abc.png',
                    language: 'image',
                    content: '',
                    remoteImageURL: 'https://upload.wikimedia.org/wikipedia/commons/thumb/roofline.png',
                }}
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        const panel = getByTestId('image-preview-panel');
        expect(panel.querySelector('img')?.getAttribute('src')).toBe('https://upload.wikimedia.org/wikipedia/commons/thumb/roofline.png');
    });

    it('reloads a local image when its preview revision changes', async () => {
        const preview = vi.mocked(PreviewTaskResultFile);
        preview.mockClear();
        const file = {
            fileName: 'photo.png',
            absPath: 'D:/docs/photo.png',
            language: 'image',
            content: '',
            previewRevision: '1:6',
        };
        const view = render(
            <FilePreviewView file={file} theme={lightCodePreviewTheme} lang="en" />,
        );
        await waitFor(() => expect(preview).toHaveBeenCalledTimes(1));
        await waitFor(() => {
            const src = view.getByTestId('image-preview-panel').querySelector('img')?.getAttribute('src') || '';
            expect(src).toContain('v=1%3A6');
        });

        view.rerender(
            <FilePreviewView file={{ ...file, previewRevision: '2:8' }} theme={lightCodePreviewTheme} lang="en" />,
        );
        await waitFor(() => expect(preview).toHaveBeenCalledTimes(2));
        await waitFor(() => {
            const src = view.getByTestId('image-preview-panel').querySelector('img')?.getAttribute('src') || '';
            expect(src).toContain('v=2%3A8');
        });
    });

    it('lets a parent source view replace an SVG image', () => {
        const { getByText, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'icon.svg', absPath: 'D:/icon.svg' }}
                theme={lightCodePreviewTheme}
                lang="en"
            >
                <div>svg-source</div>
            </FilePreviewView>,
        );
        expect(getByText('svg-source')).toBeTruthy();
        expect(queryByTestId('image-preview-panel')).toBeNull();
    });

    it('lets a parent source view replace the HTML iframe', () => {
        const { getByText, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'page.html', content: '<html></html>' }}
                theme={lightCodePreviewTheme}
                lang="en"
            >
                <div>html-source</div>
            </FilePreviewView>,
        );
        expect(getByText('html-source')).toBeTruthy();
        expect(queryByTestId('html-preview-panel')).toBeNull();
    });

    it('lets a parent diff replace rendered markdown', () => {
        const { getByText, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'README.md', language: 'markdown', content: '# New' }}
                theme={lightCodePreviewTheme}
                lang="en"
            >
                <div>diff-child</div>
            </FilePreviewView>,
        );
        expect(getByText('diff-child')).toBeTruthy();
        expect(queryByTestId('code-preview-markdown-view')).toBeNull();
    });

    it('opens a cloud tex file in the editor instead of compiling a cache path', () => {
        const { getByTestId, queryByTestId } = render(
            <FilePreviewView
                file={{
                    fileName: 'main.tex',
                    filePath: 'paper/main.tex',
                    content: '\\documentclass{article}',
                    language: 'latex',
                    latexWorkbench: true,
                }}
                projectPath="cloud-task"
                theme={lightCodePreviewTheme}
                lang="zh"
            >
                <div>source-child</div>
            </FilePreviewView>,
        );
        expect(getByTestId('latex-workbench-editor')).toBeTruthy();
        expect((getByTestId('latex-workbench-source') as HTMLTextAreaElement).value).toBe('\\documentclass{article}');
        expect(queryByTestId('latex-preview-status')).toBeNull();
    });

    it('saves a LaTeX document into its own workspace', async () => {
        const { getByTestId } = render(
            <FilePreviewView
                file={{
                    fileName: 'main.tex',
                    filePath: 'main.tex',
                    projectPath: 'latex-task',
                    content: '\\documentclass{article}',
                    language: 'latex',
                    latexWorkbench: true,
                }}
                projectPath="other-task"
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        fireEvent.change(getByTestId('latex-workbench-source'), { target: { value: '\\documentclass{article}\n% edited' } });
        fireEvent.click(getByTestId('latex-workbench-save'));
        await waitFor(() => expect(SaveCodingWorkbenchTextFile).toHaveBeenCalledWith(
            'latex-task',
            'main.tex',
            '\\documentclass{article}\n% edited',
        ));
    });

    it('keeps an unsaved draft when the open paper gains an absolute path', () => {
        vi.mocked(SaveCodingWorkbenchTextFile).mockClear();
        const file = {
            fileName: 'main.tex',
            filePath: 'main.tex',
            projectPath: 'latex-task',
            content: 'old-source',
            language: 'latex',
            latexWorkbench: true,
            updatedAt: 1,
        };
        const view = render(
            <FilePreviewView file={file} projectPath="latex-task" theme={lightCodePreviewTheme} lang="zh" />,
        );
        fireEvent.change(view.getByTestId('latex-workbench-source'), { target: { value: 'draft' } });
        view.rerender(
            <FilePreviewView
                file={{ ...file, absPath: 'D:/tasks/latex/workspace/main.tex', content: 'from-disk', updatedAt: 2 }}
                projectPath="latex-task"
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        expect((view.getByTestId('latex-workbench-source') as HTMLTextAreaElement).value).toBe('draft');
        expect(SaveCodingWorkbenchTextFile).not.toHaveBeenCalled();
    });

    it('opens the next paper instead of keeping the previous main.tex', async () => {
        const file = {
            fileName: 'main.tex',
            filePath: 'main.tex',
            content: 'alpha',
            language: 'latex',
            latexWorkbench: true,
            updatedAt: 1,
        };
        const view = render(
            <FilePreviewView
                file={{ ...file, projectPath: 'task-a' }}
                projectPath="task-a"
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        fireEvent.change(view.getByTestId('latex-workbench-source'), { target: { value: 'alpha-edited' } });
        view.rerender(
            <FilePreviewView
                file={{ ...file, projectPath: 'task-b', content: 'beta' }}
                projectPath="task-b"
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        expect((view.getByTestId('latex-workbench-source') as HTMLTextAreaElement).value).toBe('beta');
        await waitFor(() => expect(SaveCodingWorkbenchTextFile).toHaveBeenCalledWith('task-a', 'main.tex', 'alpha-edited'));
        expect(SaveCodingWorkbenchTextFile).not.toHaveBeenCalledWith('task-b', 'main.tex', 'alpha-edited');
    });

    it('falls through to children for source files', () => {
        const { getByText } = render(
            <FilePreviewView
                file={{ fileName: 'main.go', content: 'package main', language: 'go' }}
                theme={lightCodePreviewTheme}
                lang="en"
            >
                <div>source-child</div>
            </FilePreviewView>,
        );
        expect(getByText('source-child')).toBeTruthy();
    });

    it('rejects protocol-relative image URLs', async () => {
        const { getByTestId, queryByRole } = render(
            <FilePreviewView
                file={{ fileName: 'shot.png', dataUrl: '//evil.example/x.png' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            />,
        );
        await waitFor(() => expect(getByTestId('image-preview-error')).toBeTruthy());
        expect(queryByRole('img')).toBeNull();
    });

    it('classifies a deck by absPath when the display name has no extension', async () => {
        const { queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: '布偶小猫5岁生日', absPath: 'D:/docs/cat.pptx' }}
                theme={lightCodePreviewTheme}
                lang="zh"
            >
                <div>fallback-plain</div>
            </FilePreviewView>,
        );
        await waitFor(() => expect(queryByTestId('pptx-preview-panel') || queryByTestId('pptx-preview-loading')).toBeTruthy());
    });

    it('falls back to the extract when the HTML original cannot be read', async () => {
        const { getByTestId, queryByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'page.html', absPath: 'D:/docs/missing.html', content: '# extract only' }}
                theme={lightCodePreviewTheme}
                lang="en"
            />,
        );
        await waitFor(() => expect(getByTestId('html-preview-panel')).toBeTruthy());
        expect(queryByTestId('html-preview-error')).toBeNull();
    });

    it('loads original HTML when the extract is not a document', async () => {
        const { getByTestId } = render(
            <FilePreviewView
                file={{ fileName: 'page.html', absPath: 'D:/docs/page.html', content: '# not html' }}
                theme={lightCodePreviewTheme}
                lang="en"
            />,
        );
        await waitFor(() => expect(getByTestId('html-preview-panel')).toBeTruthy());
    });

    it('seeks video and audio previews, queues until metadata, and clamps past the end', async () => {
        const proto = HTMLMediaElement.prototype;
        const time = new WeakMap<HTMLMediaElement, number>();
        const ready = new WeakMap<HTMLMediaElement, number>();
        const length = new WeakMap<HTMLMediaElement, number>();
        const prior = {
            currentTime: Object.getOwnPropertyDescriptor(proto, 'currentTime'),
            readyState: Object.getOwnPropertyDescriptor(proto, 'readyState'),
            duration: Object.getOwnPropertyDescriptor(proto, 'duration'),
        };
        const define = (key: 'currentTime' | 'readyState' | 'duration', map: WeakMap<HTMLMediaElement, number>, fallback: number) => {
            Object.defineProperty(proto, key, {
                configurable: true,
                get() { return map.has(this) ? map.get(this)! : fallback; },
                set(value: number) { map.set(this, value); },
            });
        };
        define('currentTime', time, 0);
        define('readyState', ready, 0);
        define('duration', length, Number.NaN);
        const restore = () => {
            (['currentTime', 'readyState', 'duration'] as const).forEach((key) => {
                const desc = prior[key];
                if (desc) Object.defineProperty(proto, key, desc);
                else delete (proto as unknown as Record<string, unknown>)[key];
            });
        };
        const seek = (path: string, seconds: number) => {
            window.dispatchEvent(new CustomEvent('file-companion:seek', { detail: { path, seconds } }));
        };
        try {
            const videoPath = 'D:/media/clip.mp4';
            const videoView = render(
                <FilePreviewView
                    file={{ fileName: 'clip.mp4', absPath: videoPath }}
                    theme={lightCodePreviewTheme}
                    lang="zh"
                />,
            );
            await waitFor(() => expect(videoView.getByTestId('media-preview-panel').getAttribute('data-kind')).toBe('video'));
            const video = videoView.container.querySelector('video') as HTMLMediaElement;
            expect(video).toBeTruthy();
            seek(videoPath, 725);
            expect(video.currentTime).toBe(0);
            Object.defineProperty(video, 'readyState', { value: 1, configurable: true });
            fireEvent.loadedMetadata(video);
            expect(video.currentTime).toBe(725);
            Object.defineProperty(video, 'duration', { value: 100, configurable: true });
            seek(videoPath, 5000);
            expect(video.currentTime).toBeCloseTo(99.95);
            seek(videoPath, -1);
            expect(video.currentTime).toBeCloseTo(99.95);
            seek('D:/media/other.mp4', 3);
            expect(video.currentTime).toBeCloseTo(99.95);
            videoView.unmount();

            const audioPath = 'D:/media/talk.mp3';
            const audioView = render(
                <FilePreviewView
                    file={{ fileName: 'talk.mp3', absPath: audioPath }}
                    theme={lightCodePreviewTheme}
                    lang="zh"
                />,
            );
            await waitFor(() => expect(audioView.getByTestId('media-preview-panel').getAttribute('data-kind')).toBe('audio'));
            const audio = audioView.container.querySelector('audio') as HTMLMediaElement;
            expect(audio).toBeTruthy();
            Object.defineProperty(audio, 'readyState', { value: 1, configurable: true });
            Object.defineProperty(audio, 'duration', { value: 10000, configurable: true });
            seek(audioPath, 3723);
            expect(audio.currentTime).toBe(3723);
            audioView.unmount();
        } finally {
            restore();
        }
    });
});

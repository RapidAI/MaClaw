import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { CodePreviewPanel, lightCodePreviewTheme } from '../CodePreviewPanel';
import type { CodeFile } from '../useCodePreviewState';

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetCodingWorkbenchDirectory: vi.fn(async () => ({ root: 'F:/repo', entries: [] })),
    GetCodingWorkbenchFilePreview: vi.fn(async () => ({ path: '', content: '', language: '' })),
    GetCodingWorkbenchEntryProperties: vi.fn(async () => ({})),
    IsCodingWorkbenchVSCodeAvailable: vi.fn(async () => false),
    OpenCodingWorkbenchFileInVSCode: vi.fn(async () => false),
    OpenCodingWorkbenchFileLocally: vi.fn(async () => undefined),
    DownloadCodingWorkbenchEntry: vi.fn(async () => ''),
    ExportLatexSubmissionZip: vi.fn(async () => ''),
    DeleteCodingWorkbenchEntry: vi.fn(async () => undefined),
    CloudWorkspaceEntitlement: vi.fn(async () => ({ workspaces: [] })),
    PreviewTaskResultFile: vi.fn(async () => ({})),
    PptxPreviewEnsure: vi.fn(async () => ({ images: [] })),
    PptxSlideThumbnailDataURL: vi.fn(async () => ''),
    AIAssistantAttachmentFullDataURL: vi.fn(async () => ''),
}));

function wiki(filePath: string, content: string): CodeFile {
    return {
        filePath,
        fileName: filePath.split('/').pop() || 'wiki.md',
        content,
        opType: 'read',
        language: 'markdown',
        updatedAt: 1,
        projectPath: 'F:/repo',
        repoWiki: true,
    };
}

function renderWiki(file: CodeFile, extra: Record<string, unknown> = {}) {
    return render(
        <CodePreviewPanel
            files={new Map([[file.filePath, file]])}
            activeFilePath={file.filePath}
            onSelectFile={vi.fn()}
            onClose={vi.fn()}
            theme={lightCodePreviewTheme}
            lang="zh-Hans"
            projectPath="F:/repo"
            fileFocusNonce={1}
            hideHeaderClose
            {...extra}
        />,
    );
}

describe('CodePreviewPanel repo wiki anchors', () => {
    const originalRect = HTMLElement.prototype.getBoundingClientRect;
    const originalScroll = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollTop');
    const tops = new WeakMap<Element, number>();

    afterEach(() => {
        HTMLElement.prototype.getBoundingClientRect = originalRect;
        if (originalScroll) Object.defineProperty(HTMLElement.prototype, 'scrollTop', originalScroll);
    });

    function installScrollGeometry() {
        HTMLElement.prototype.getBoundingClientRect = function () {
            const top = this.id === '核心模块' ? 640 : 0;
            return { top, left: 0, right: 100, bottom: top + 20, width: 100, height: 20, x: 0, y: top, toJSON() { return {}; } } as DOMRect;
        };
        Object.defineProperty(HTMLElement.prototype, 'scrollTop', {
            configurable: true,
            get() { return tops.get(this) ?? 0; },
            set(value: number) { tops.set(this, value); },
        });
    }

    it('opens the home and previous pages from the leading navigation', () => {
        const onOpenRepoWikiPage = vi.fn();
        renderWiki(wiki('.repowiki/modules.md', '[返回首页](index.md) | [上一页](architecture.md)\n\n# 模块介绍\n'), { onOpenRepoWikiPage });

        fireEvent.click(screen.getByRole('link', { name: '返回首页' }));
        expect(onOpenRepoWikiPage).toHaveBeenLastCalledWith('.repowiki/index.md', '');

        fireEvent.click(screen.getByRole('link', { name: '上一页' }));
        expect(onOpenRepoWikiPage).toHaveBeenLastCalledWith('.repowiki/architecture.md', '');
    });

    it('scrolls a same-page heading inside the preview', () => {
        installScrollGeometry();
        const scrollIntoView = vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(() => {});
        renderWiki(wiki('.repowiki/index.md', '# 项目介绍\n\n[本节](#核心模块)\n\n## 核心模块\n\n正文\n'));
        fireEvent.click(screen.getByRole('link', { name: '本节' }));
        const heading = document.getElementById('核心模块');
        const scroller = heading?.closest('.ai-chat-scrollbar') as HTMLElement | null;
        expect(scroller?.scrollTop).toBe(640);
        expect(scrollIntoView).not.toHaveBeenCalled();
        scrollIntoView.mockRestore();
    });

    it('scrolls a heading after the destination page replaces the current one', () => {
        installScrollGeometry();
        const scrollIntoView = vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(() => {});
        const onOpenRepoWikiPage = vi.fn();
        const index = wiki('.repowiki/index.md', '# 项目介绍\n\n[模块](modules.md#核心模块)\n');
        const view = renderWiki(index, { onOpenRepoWikiPage });
        fireEvent.click(screen.getByRole('link', { name: '模块' }));
        expect(onOpenRepoWikiPage).toHaveBeenCalledWith('.repowiki/modules.md', '核心模块');
        expect(scrollIntoView).not.toHaveBeenCalled();

        const modules = wiki('.repowiki/modules.md', '# 模块介绍\n\n## 核心模块\n\n说明\n');
        view.rerender(
            <CodePreviewPanel
                files={new Map([[modules.filePath, modules]])}
                activeFilePath={modules.filePath}
                onSelectFile={vi.fn()}
                onClose={vi.fn()}
                theme={lightCodePreviewTheme}
                lang="zh-Hans"
                projectPath="F:/repo"
                fileFocusNonce={2}
                hideHeaderClose
                onOpenRepoWikiPage={onOpenRepoWikiPage}
            />,
        );
        const heading = document.getElementById('核心模块');
        const scroller = heading?.closest('.ai-chat-scrollbar') as HTMLElement | null;
        expect(scroller?.scrollTop).toBe(640);
        expect(scrollIntoView).not.toHaveBeenCalled();
        scrollIntoView.mockRestore();
    });
});

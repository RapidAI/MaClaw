/**
 * Content dispatcher for in-app file preview.
 *
 * Visual types (PPTX slides, PDF reader, images, audio/video, HTML, Word/Excel
 * as formatted markdown) render here. Callers pass `children` for source/diff.
 */
import React, { useEffect, useRef, useState } from 'react';
import { AIAssistantAttachmentFullDataURL, PreviewTaskResultFile } from '../../../wailsjs/go/main/App';
import { MarkdownPreview } from '../ai/CodePreviewMarkdown';
import type { CodePreviewTheme } from '../ai/FileTabBar';
import { LatexPreviewPanel } from '../ai/LatexPreviewPanel';
import { CompanionPdfReader } from '../ai/CompanionPdfReader';
import { CompanionDocAnnotator } from '../filecompanion/CompanionDocAnnotator';
import { useCompanionTouchZoom } from '../filecompanion/useCompanionTouchZoom';
import { PdfPreviewPanel } from '../ai/PdfPreviewPanel';
import { DocxPreviewPanel } from '../ai/DocxPreviewPanel';
import { PptxPreviewPanel } from '../ai/PptxPreviewPanel';
import { XlsxPreviewPanel } from '../ai/XlsxPreviewPanel';
import { ZipPreviewPanel } from '../ai/ZipPreviewPanel';
import {
    isTaskResultPdfPreviewURL,
    localizeTaskResultPreviewError,
    taskResultPreviewURLRevision,
    type TaskResultPreviewPayload,
} from '../ai/taskResultPreview';
import {
    fileExtFromName,
    filePreviewKindFromName,
    isChromeLessPreviewKind,
    previewSourceName,
    type FilePreviewKind,
} from './filePreviewKind';
import { safeRemoteImageURL } from '../ai/markdownMedia';
import { tailText } from '../../i18n/mnTail'

export type FilePreviewSource = {
    fileName?: string;
    filePath?: string;
    absPath?: string;
    content?: string;
    language?: string;
    dataUrl?: string;
    latexWorkbench?: boolean;
    latexReadError?: string;
    /** Workspace that owns this LaTeX file. Saving uses this, not the pane's task. */
    projectPath?: string;
    previewTruncated?: boolean;
    updatedAt?: number;
    /** http(s) image cited in chat. Shown directly; not loaded from disk. */
    remoteImageURL?: string;
    /** Changes when a deck is rewritten so the slide pane loads the new pages. */
    previewRevision?: string;
};

export type FilePreviewViewProps = {
    file?: FilePreviewSource | null;
    theme: CodePreviewTheme;
    lang?: string;
    projectPath?: string;
    onLatexSourceChange?: (content: string) => void;
    /** Companion PDF reader. Other callers keep the iframe. */
    pdfAnnotate?: boolean;
    /** Latest PDF text selection, and the selection menu's export action. */
    onPdfSelection?: (text: string, page: number) => void;
    onExportPdfSelection?: (text: string, page: number) => void;
    /** Companion document annotations for markdown / office extracts: the
     *  preview gets highlights, placed notes, and bookmarks keyed to this
     *  document path. Other callers leave it unset and keep a plain render. */
    docAnnotate?: string;
    matchLineIndexes?: number[];
    activeMatchLine?: number;
    children?: React.ReactNode;
};

const EMPTY_MATCHES: number[] = [];

function previewName(file: FilePreviewSource | null | undefined): string {
    return previewSourceName(file?.absPath, file?.filePath, file?.fileName);
}

function isTokenizedPreviewURL(value: string): boolean {
    return isTaskResultPdfPreviewURL(value);
}

function isInlineImageSrc(value: string): boolean {
    if (value.startsWith('blob:') || isTokenizedPreviewURL(value)) return true;
    return value.startsWith('data:image/') && !/^data:image\/svg\+xml/i.test(value);
}

function isInlineMediaSrc(value: string): boolean {
    if (value.startsWith('blob:') || isTokenizedPreviewURL(value)) return true;
    return value.startsWith('data:video/') || value.startsWith('data:audio/');
}

function looksLikeHtmlDocument(value: string): boolean {
    const head = value.trim().slice(0, 512);
    if (!head) return false;
    return /<!doctype\s+html|<html[\s>]|<head[\s>]|<body[\s>]/i.test(head);
}

function useProvidedOrFetchedText(
    absPath: string | undefined,
    content: string | undefined,
    lang: string,
    usable: boolean,
) {
    const provided = String(content || '');
    const [text, setText] = useState(usable ? provided : '');
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(!usable && Boolean(String(absPath || '').trim()));

    useEffect(() => {
        if (usable) {
            setText(provided);
            setError('');
            setLoading(false);
            return;
        }
        const path = String(absPath || '').trim();
        if (!path) {
            setText(provided);
            setLoading(false);
            return;
        }
        let cancelled = false;
        setLoading(true);
        setError('');
        void (async () => {
            try {
                const result = await PreviewTaskResultFile(path) as TaskResultPreviewPayload;
                if (cancelled) return;
                setText(String(result?.content || provided));
                setLoading(false);
            } catch (err) {
                if (cancelled) return;
                if (provided.trim()) {
                    setText(provided);
                    setError('');
                    setLoading(false);
                    return;
                }
                setError(localizeTaskResultPreviewError(err instanceof Error ? err.message : String(err || ''), lang));
                setLoading(false);
            }
        })();
        return () => {
            cancelled = true;
        };
    }, [absPath, lang, provided, usable]);

    return { text, error, loading };
}

function fillStyle(theme: CodePreviewTheme): React.CSSProperties {
    return {
        display: 'flex',
        flexDirection: 'column',
        height: '100%',
        minHeight: 0,
        background: theme.bg,
        color: theme.text,
        boxSizing: 'border-box',
    };
}

function PreviewStatus({
    testId,
    theme,
    children,
    danger,
}: {
    testId: string;
    theme: CodePreviewTheme;
    children: React.ReactNode;
    danger?: boolean;
}) {
    return (
        <div
            data-testid={testId}
            role="status"
            style={{
                ...fillStyle(theme),
                padding: 20,
                color: danger ? theme.diffDeleteText : theme.textMuted,
                fontSize: 13,
                lineHeight: 1.6,
            }}
        >
            {children}
        </div>
    );
}

function previewSrcFromPayload(
    result: TaskResultPreviewPayload | null | undefined,
    inline: (value: string) => boolean,
): string {
    const previewURL = String(result?.preview_url || '').trim();
    if (isTokenizedPreviewURL(previewURL)) return previewURL;
    const url = String(result?.data_url || '').trim();
    return inline(url) ? url : '';
}

function ImagePreviewPanel({
    absPath,
    dataUrl,
    remoteImageURL,
    revision,
    theme,
    lang,
}: {
    absPath?: string;
    dataUrl?: string;
    remoteImageURL?: string;
    revision?: string;
    theme: CodePreviewTheme;
    lang: string;
}) {
    const isZh = lang.startsWith('zh');
    const remote = safeRemoteImageURL(remoteImageURL || '');
    const [src, setSrc] = useState(remote);
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(!remote);
    const scrollRef = useRef<HTMLDivElement>(null);
    const { zoom } = useCompanionTouchZoom({ scrollerRef: scrollRef, enabled: !loading && !error, settleMs: 0 });

    useEffect(() => {
        let cancelled = false;
        const fail = (message: string) => {
            if (cancelled) return;
            setError(localizeTaskResultPreviewError(message, lang) || message);
            setLoading(false);
        };
        const show = (next: string) => {
            if (cancelled || !next) return false;
            // The lease URL is stable for one path. A rewritten file keeps
            // that path, so the revision has to change the request the
            // <img> actually fetches.
            const stamped = isTokenizedPreviewURL(next)
                ? taskResultPreviewURLRevision(next, revision || '')
                : next;
            setSrc(stamped);
            setError('');
            setLoading(false);
            return true;
        };
        const cited = safeRemoteImageURL(remoteImageURL || '');
        if (cited) {
            show(cited);
            return () => {
                cancelled = true;
            };
        }
        if (dataUrl && isInlineImageSrc(dataUrl)) {
            show(dataUrl);
            return () => {
                cancelled = true;
            };
        }
        setLoading(true);
        setSrc('');
        setError('');
        const path = String(absPath || '').trim();
        if (!path) {
            fail(tailText(lang, 'No image to preview', '没有可预览的图片'));
            return () => {
                cancelled = true;
            };
        }
        void (async () => {
            try {
                const result = await PreviewTaskResultFile(path) as TaskResultPreviewPayload;
                if (cancelled) return;
                if (show(previewSrcFromPayload(result, isInlineImageSrc))) return;
                const fallback = String(await AIAssistantAttachmentFullDataURL(path) || '');
                if (fallback && isInlineImageSrc(fallback) && show(fallback)) return;
                fail(tailText(lang, 'This image cannot be previewed', '无法预览该图片'));
            } catch (err) {
                fail(err instanceof Error ? err.message : String(err || ''));
            }
        })();
        return () => {
            cancelled = true;
        };
    }, [absPath, dataUrl, remoteImageURL, revision, isZh, lang]);

    if (error) return <PreviewStatus testId="image-preview-error" theme={theme} danger>{error}</PreviewStatus>;
    if (loading) {
        return (
            <PreviewStatus testId="image-preview-loading" theme={theme}>
                {tailText(lang, 'Loading image preview…', '正在加载图片预览…')}
            </PreviewStatus>
        );
    }
    return (
        <div
            ref={scrollRef}
            data-testid="image-preview-panel"
            tabIndex={-1}
            style={{
                ...fillStyle(theme),
                alignItems: zoom > 1 ? 'flex-start' : 'center',
                justifyContent: zoom > 1 ? 'flex-start' : 'center',
                overflow: 'auto',
                padding: 16,
                WebkitOverflowScrolling: 'touch',
                touchAction: 'pan-x pan-y',
            }}
        >
            <img
                src={src}
                alt=""
                referrerPolicy="no-referrer"
                draggable={false}
                style={{
                    maxWidth: zoom > 1 ? 'none' : zoom < 1 ? `${Math.round(zoom * 100)}%` : '100%',
                    maxHeight: zoom > 1 ? 'none' : zoom < 1 ? `${Math.round(zoom * 100)}%` : '100%',
                    width: zoom > 1 ? `${Math.round(zoom * 100)}%` : undefined,
                    objectFit: 'contain',
                    borderRadius: 8,
                    margin: zoom > 1 ? 'auto' : undefined,
                }}
            />
        </div>
    );
}

function MediaPreviewPanel({
    kind,
    absPath,
    theme,
    lang,
}: {
    kind: 'video' | 'audio';
    absPath?: string;
    theme: CodePreviewTheme;
    lang: string;
}) {
    const isZh = lang.startsWith('zh');
    const [src, setSrc] = useState('');
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(true);
    const mediaRef = useRef<HTMLVideoElement | HTMLAudioElement | null>(null);
    const pendingSeconds = useRef<number | null>(null);
    const commitSeek = (seconds: number) => {
        const el = mediaRef.current;
        if (!el || el.readyState < 1) {
            pendingSeconds.current = seconds;
            return;
        }
        let next = seconds;
        const duration = el.duration;
        if (Number.isFinite(duration) && duration > 0 && next > duration) {
            next = Math.max(0, duration - 0.05);
        }
        el.currentTime = next;
        pendingSeconds.current = null;
    };

    useEffect(() => {
        const onSeek = (event: Event) => {
            const detail = (event as CustomEvent<{ path?: string; seconds?: number }>).detail;
            if (!detail || String(detail.path || '') !== String(absPath || '')) return;
            const seconds = Number(detail.seconds);
            if (!Number.isFinite(seconds) || seconds < 0) return;
            commitSeek(seconds);
        };
        window.addEventListener('file-companion:seek', onSeek);
        return () => window.removeEventListener('file-companion:seek', onSeek);
    }, [absPath]);

    useEffect(() => {
        let cancelled = false;
        const fail = (message: string) => {
            if (cancelled) return;
            setError(localizeTaskResultPreviewError(message, lang) || message);
            setLoading(false);
        };
        setLoading(true);
        setSrc('');
        setError('');
        const path = String(absPath || '').trim();
        if (!path) {
            fail(tailText(lang, 'No media file to preview', '没有可预览的媒体文件'));
            return () => {
                cancelled = true;
            };
        }
        void (async () => {
            try {
                const result = await PreviewTaskResultFile(path) as TaskResultPreviewPayload;
                if (cancelled) return;
                const src = previewSrcFromPayload(result, isInlineMediaSrc);
                if (src) {
                    setSrc(src);
                    setLoading(false);
                    return;
                }
                fail(tailText(lang, 'This media file cannot be previewed', '无法预览该媒体文件'));
            } catch (err) {
                fail(err instanceof Error ? err.message : String(err || ''));
            }
        })();
        return () => {
            cancelled = true;
        };
    }, [absPath, isZh, lang]);

    if (error) return <PreviewStatus testId="media-preview-error" theme={theme} danger>{error}</PreviewStatus>;
    if (loading) {
        return (
            <PreviewStatus testId="media-preview-loading" theme={theme}>
                {tailText(lang, 'Loading media preview…', '正在加载媒体预览…')}
            </PreviewStatus>
        );
    }
    const mediaStyle: React.CSSProperties = { width: '100%', maxHeight: '100%', outline: 'none' };
    return (
        <div data-testid="media-preview-panel" data-kind={kind} style={{ ...fillStyle(theme), alignItems: 'center', justifyContent: 'center', padding: 16 }}>
            {kind === 'video' ? (
                <video
                    ref={(el) => { mediaRef.current = el; }}
                    controls
                    src={src}
                    style={mediaStyle}
                    onLoadedMetadata={() => {
                        if (pendingSeconds.current !== null) commitSeek(pendingSeconds.current);
                    }}
                />
            ) : (
                <audio
                    ref={(el) => { mediaRef.current = el; }}
                    controls
                    src={src}
                    style={{ width: '100%' }}
                    onLoadedMetadata={() => {
                        if (pendingSeconds.current !== null) commitSeek(pendingSeconds.current);
                    }}
                />
            )}
        </div>
    );
}

function HtmlPreviewPanel({
    absPath,
    content,
    theme,
    lang,
}: {
    absPath?: string;
    content?: string;
    theme: CodePreviewTheme;
    lang: string;
}) {
    const isZh = lang.startsWith('zh');
    const provided = String(content || '');
    const { text: markup, error, loading } = useProvidedOrFetchedText(
        absPath,
        content,
        lang,
        looksLikeHtmlDocument(provided),
    );

    if (error) return <PreviewStatus testId="html-preview-error" theme={theme} danger>{error}</PreviewStatus>;
    if (loading) {
        return (
            <PreviewStatus testId="html-preview-loading" theme={theme}>
                {tailText(lang, 'Loading HTML preview…', '正在加载 HTML 预览…')}
            </PreviewStatus>
        );
    }
    if (!markup.trim()) {
        return (
            <PreviewStatus testId="html-preview-empty" theme={theme}>
                {tailText(lang, 'This HTML file has no content to preview', '该 HTML 文件没有可预览的内容')}
            </PreviewStatus>
        );
    }
    return (
        <div data-testid="html-preview-frame" style={fillStyle(theme)}>
            <iframe
                data-testid="html-preview-panel"
                title={tailText(lang, 'HTML preview', 'HTML 预览')}
                sandbox=""
                srcDoc={markup}
                style={{ flex: 1, minHeight: 0, width: '100%', height: '100%', border: 'none', background: theme.bg }}
            />
        </div>
    );
}

function OfficePreviewPanel({
    absPath,
    content,
    theme,
    lang,
    docAnnotate,
    matchLineIndexes,
    activeMatchLine,
}: {
    absPath?: string;
    content?: string;
    theme: CodePreviewTheme;
    lang: string;
    docAnnotate?: string;
    matchLineIndexes?: number[];
    activeMatchLine?: number;
}) {
    const isZh = lang.startsWith('zh');
    const { text, error, loading } = useProvidedOrFetchedText(
        absPath,
        content,
        lang,
        Boolean(String(content || '').trim()),
    );

    if (error) return <PreviewStatus testId="office-preview-error" theme={theme} danger>{error}</PreviewStatus>;
    if (loading) {
        return (
            <PreviewStatus testId="office-preview-loading" theme={theme}>
                {tailText(lang, 'Loading document preview…', '正在加载文档预览…')}
            </PreviewStatus>
        );
    }
    if (!text.trim()) {
        return (
            <PreviewStatus testId="office-preview-empty" theme={theme}>
                {tailText(lang, 'This document has no content to preview', '该文档没有可预览的内容')}
            </PreviewStatus>
        );
    }
    return (
        <div data-testid="office-preview-panel">
            {docAnnotate ? (
                <CompanionDocAnnotator path={docAnnotate} lang={lang}>
                    <MarkdownPreview
                        content={text}
                        theme={theme}
                        matchLineIndexes={matchLineIndexes}
                        activeMatchLine={activeMatchLine}
                    />
                </CompanionDocAnnotator>
            ) : (
                <MarkdownPreview
                    content={text}
                    theme={theme}
                    matchLineIndexes={matchLineIndexes}
                    activeMatchLine={activeMatchLine}
                />
            )}
        </div>
    );
}

export function filePreviewKindOf(file?: FilePreviewSource | null): FilePreviewKind {
    if (!file) return 'text';
    return filePreviewKindFromName(previewName(file), file.language);
}

export function isVisualFilePreview(file?: FilePreviewSource | null): boolean {
    if (!file) return false;
    const kind = filePreviewKindOf(file);
    if (kind === 'pptx' || kind === 'docx' || kind === 'xlsx') return Boolean(file.absPath);
    if (kind === 'latex') return Boolean(file.absPath) || Boolean(file.latexWorkbench);
    return isChromeLessPreviewKind(kind);
}

/** HTML / SVG stay source files in the assistant; the library still uses a visual host. */
export function isAssistantSourcePreview(file?: FilePreviewSource | null): boolean {
    if (!file) return false;
    if (filePreviewKindOf(file) === 'html') return true;
    return fileExtFromName(previewName(file)) === '.svg';
}

/**
 * True when FilePreviewView should own the body in the assistant.
 * HTML/SVG stay false so CodePreviewPanel can pass source / diff children.
 */
export function filePreviewUsesSpecialRenderer(file?: FilePreviewSource | null): boolean {
    if (!file || isAssistantSourcePreview(file)) return false;
    const kind = filePreviewKindOf(file);
    if (kind === 'pptx' || kind === 'docx') return Boolean(file.absPath);
    // Workbooks render the grid with a local original; without one they fall
    // back to the office extract view, so never hand them to PlainCodeView.
    if (kind === 'xlsx') return true;
    if (kind === 'latex') return Boolean(file.absPath) || Boolean(file.latexWorkbench);
    return kind === 'pdf' || kind === 'image' || kind === 'video' || kind === 'audio'
        || kind === 'zip' || kind === 'office' || kind === 'markdown';
}

export const FilePreviewView = React.memo(function FilePreviewView({
    file,
    theme,
    lang = 'en',
    projectPath = '',
    onLatexSourceChange,
    pdfAnnotate = false,
    onPdfSelection,
    onExportPdfSelection,
    docAnnotate = '',
    matchLineIndexes = EMPTY_MATCHES,
    activeMatchLine = -1,
    children,
}: FilePreviewViewProps) {
    if (!file) return <>{children}</>;
    const name = previewName(file);
    const kind = filePreviewKindOf(file);
    const diskPath = String(file.absPath || '').trim() || String(file.filePath || '').trim();
    const absPath = kind === 'pptx' || kind === 'docx' ? String(file.absPath || '').trim() : diskPath;
    const fileKey = `${name}:${absPath}:${file.language || ''}:${file.remoteImageURL || ''}`;
    // Assistant source/diff wins for HTML, SVG, Markdown, and Office extracts
    // (including workbooks without a local original). Raster images, PDF,
    // PPTX, and media keep their visual viewers.
    const yieldToParent = Boolean(children) && (
        kind === 'html' || kind === 'office' || kind === 'xlsx' || kind === 'markdown'
        || (kind === 'image' && isAssistantSourcePreview(file))
    );
    if (yieldToParent) return <>{children}</>;

    if (kind === 'pptx' && file.absPath) {
        return <PptxPreviewPanel key={fileKey} absPath={file.absPath} revision={file.previewRevision || ""} theme={theme} lang={lang} docAnnotate={docAnnotate} />;
    }
    if (kind === 'docx' && file.absPath) {
        return <DocxPreviewPanel key={fileKey} absPath={file.absPath} revision={file.previewRevision || ""} theme={theme} lang={lang} docAnnotate={docAnnotate} />;
    }
    if (kind === 'xlsx' && file.absPath) {
        const sheet = (
            <XlsxPreviewPanel
                key={fileKey}
                absPath={file.absPath}
                theme={theme}
                lang={lang}
                fallbackContent={file.content}
            />
        );
        return docAnnotate ? (
            <CompanionDocAnnotator path={docAnnotate} lang={lang}>{sheet}</CompanionDocAnnotator>
        ) : sheet;
    }
    const latexProject = String(file.projectPath || projectPath || '').trim();
    if (kind === 'latex' && file.latexWorkbench && latexProject && file.filePath) {
        return (
            <LatexPreviewPanel
                key={`${latexProject}:${file.filePath}`}
                projectPath={latexProject}
                relativePath={file.filePath}
                initialContent={file.content || ''}
                truncated={file.previewTruncated === true}
                readError={file.latexReadError || ''}
                theme={theme}
                lang={lang}
                onSourceChange={onLatexSourceChange}
                updatedAt={file.updatedAt || 0}
            />
        );
    }
    const latexAbs = String(file.absPath || '').trim();
    if (kind === 'latex' && latexAbs) {
        return <LatexPreviewPanel key={fileKey} absPath={latexAbs} theme={theme} lang={lang} />;
    }
    if (kind === 'pdf' && pdfAnnotate) {
        return (
            <CompanionPdfReader
                key={fileKey}
                absPath={absPath || name}
                dataUrl={file.dataUrl}
                revision={file.previewRevision || ""}
                theme={theme}
                lang={lang}
                onPdfSelection={onPdfSelection}
                onExportSelection={onExportPdfSelection}
            />
        );
    }
    if (kind === 'pdf') {
        return (
            <PdfPreviewPanel
                key={fileKey}
                absPath={absPath || name}
                dataUrl={file.dataUrl}
                revision={file.previewRevision || ""}
                theme={theme}
                lang={lang}
            />
        );
    }
    if (kind === 'image') {
        return <ImagePreviewPanel key={fileKey} absPath={absPath} dataUrl={file.dataUrl} remoteImageURL={file.remoteImageURL} revision={file.previewRevision || ""} theme={theme} lang={lang} />;
    }
    if (kind === 'video' || kind === 'audio') {
        return <MediaPreviewPanel key={fileKey} kind={kind} absPath={absPath} theme={theme} lang={lang} />;
    }
    if (kind === 'zip') {
        return (
            <ZipPreviewPanel
                key={fileKey}
                absPath={absPath}
                fileName={name}
                revision={file.previewRevision || ""}
                theme={theme}
                lang={lang}
            />
        );
    }
    if (kind === 'html') {
        return <HtmlPreviewPanel key={fileKey} absPath={absPath} content={file.content} theme={theme} lang={lang} />;
    }
    if (kind === 'office' || kind === 'xlsx') {
        return (
            <OfficePreviewPanel
                key={fileKey}
                absPath={absPath}
                content={file.content}
                theme={theme}
                lang={lang}
                docAnnotate={docAnnotate}
                matchLineIndexes={matchLineIndexes}
                activeMatchLine={activeMatchLine}
            />
        );
    }
    if (kind === 'markdown') {
        const preview = (
            <MarkdownPreview
                content={file.content || ''}
                theme={theme}
                matchLineIndexes={matchLineIndexes}
                activeMatchLine={activeMatchLine}
            />
        );
        return docAnnotate ? (
            <CompanionDocAnnotator key={fileKey} path={docAnnotate} lang={lang}>
                {preview}
            </CompanionDocAnnotator>
        ) : preview;
    }
    // Plain text reads like a document page in the companion: read-only, so
    // the annotator can paint marks the same way it does on markdown.
    if (kind === 'text' && docAnnotate) {
        return (
            <CompanionDocAnnotator key={fileKey} path={docAnnotate} lang={lang}>
                <pre className="companion-doc-text" data-testid="doc-text-view">{file.content || ''}</pre>
            </CompanionDocAnnotator>
        );
    }
    return <>{children}</>;
});

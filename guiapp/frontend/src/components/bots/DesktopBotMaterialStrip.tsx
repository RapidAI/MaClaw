import { useEffect, useRef, useState } from 'react';
import { localizeText } from '../../i18n';
import { attachmentKindLabel, fileTypeIconCacheKey, loadFileTypeIcon, resolvedFileTypeIcons } from '../ai/attachmentFileTypeIcon';
import { formatMaterialSize, isMaterialImage, materialFileName, MATERIAL_HARD_MAX_BYTES, MATERIAL_MAX_BYTES, type MaterialItem } from './desktopBotMaterials';

const SENT_PREVIEW_CACHE_MAX = 100;
const SENT_PREVIEW_MISS_TTL_MS = 60_000;
const sentMaterialPreviewCache = new Map<string, string>();
const sentMaterialPreviewMisses = new Map<string, number>();
const sentMaterialPreviewInFlight = new Map<string, Promise<string>>();

function readSentPreview(key: string): string {
    const cached = sentMaterialPreviewCache.get(key);
    if (!cached) return '';
    // Promote on hit so eviction behaves as LRU rather than FIFO.
    sentMaterialPreviewCache.delete(key);
    sentMaterialPreviewCache.set(key, cached);
    return cached;
}

function isSentPreviewMiss(key: string): boolean {
    const at = sentMaterialPreviewMisses.get(key);
    if (at === undefined) return false;
    if (Date.now() - at > SENT_PREVIEW_MISS_TTL_MS) {
        sentMaterialPreviewMisses.delete(key);
        return false;
    }
    return true;
}

function rememberSentPreview(key: string, url: string): void {
    if (sentMaterialPreviewCache.has(key)) {
        sentMaterialPreviewCache.delete(key);
    } else if (sentMaterialPreviewCache.size >= SENT_PREVIEW_CACHE_MAX) {
        const oldest = sentMaterialPreviewCache.keys().next().value;
        if (oldest !== undefined) sentMaterialPreviewCache.delete(oldest);
    }
    sentMaterialPreviewCache.set(key, url);
    sentMaterialPreviewMisses.delete(key);
}

function rememberSentPreviewMiss(key: string): void {
    if (sentMaterialPreviewMisses.has(key)) {
        sentMaterialPreviewMisses.delete(key);
    } else if (sentMaterialPreviewMisses.size >= SENT_PREVIEW_CACHE_MAX) {
        const oldest = sentMaterialPreviewMisses.keys().next().value;
        if (oldest !== undefined) sentMaterialPreviewMisses.delete(oldest);
    }
    sentMaterialPreviewMisses.set(key, Date.now());
}

function fetchSentPreviewCached(
    cacheKey: string,
    botId: string,
    path: string,
    loadRemotePreview: (botId: string, path: string) => Promise<string>,
): Promise<string> {
    const existing = sentMaterialPreviewInFlight.get(cacheKey);
    if (existing) return existing;
    const pending = loadRemotePreview(botId, path)
        .then(url => {
            if (url) rememberSentPreview(cacheKey, url);
            else rememberSentPreviewMiss(cacheKey);
            return url || '';
        })
        .catch(() => {
            rememberSentPreviewMiss(cacheKey);
            return '';
        })
        .finally(() => {
            sentMaterialPreviewInFlight.delete(cacheKey);
        });
    sentMaterialPreviewInFlight.set(cacheKey, pending);
    return pending;
}

export function resetSentMaterialPreviewCacheForTests(): void {
    sentMaterialPreviewCache.clear();
    sentMaterialPreviewMisses.clear();
    sentMaterialPreviewInFlight.clear();
}

function words(lang: string, maxBytes: number) {
    const size = formatMaterialSize(maxBytes);
    return {
        attach: localizeText(lang, 'Attach files', '添加素材'),
        attached: localizeText(lang, 'Attached files', '已附加文件'),
        remove: localizeText(lang, 'Remove', '移除'),
        preview: localizeText(lang, 'Preview image', '预览图片'),
        // The limit is the team's configured one, so the chip names the real
        // number instead of a hardcoded 200 MB.
        tooLarge: localizeText(lang, 'Over ${size}', '超过 ${size}').split('${size}').join(size),
        failed: localizeText(lang, 'Upload failed', '上传失败'),
    };
}

function materialBaseName(item: Pick<MaterialItem, 'name' | 'path'>): string {
    const fromName = (item.name || '').split(/[\\/]/).pop()?.trim() || '';
    if (fromName) return fromName;
    return (item.path || '').split(/[\\/]/).pop()?.trim() || '';
}

// The shell resolves an association from the extension, and an exe, shortcut,
// or icon file from the path itself. Keep the path the picker stored in
// `name`; the chip still shows only the last segment.
function materialIconSource(item: Pick<MaterialItem, 'name' | 'path'>): string {
    const name = (item.name || '').trim();
    if (name) return name;
    return (item.path || '').trim();
}

function MaterialTypeIcon({ filePath }: { filePath: string }) {
    const cacheKey = fileTypeIconCacheKey(filePath);
    const [iconURL, setIconURL] = useState<string | null>(() => resolvedFileTypeIcons.get(cacheKey) ?? null);
    useEffect(() => {
        let active = true;
        const known = resolvedFileTypeIcons.get(cacheKey);
        if (known) {
            setIconURL(known);
            return;
        }
        setIconURL(null);
        void loadFileTypeIcon(filePath).then(url => {
            if (active) setIconURL(url);
        });
        return () => { active = false; };
    }, [cacheKey, filePath]);
    if (iconURL) {
        return <img className="desktop-bot-materials__icon" data-testid="desktop-bot-material-icon" src={iconURL} alt="" draggable={false} />;
    }
    const label = attachmentKindLabel(filePath, '');
    if (iconURL === null) {
        return <span className="desktop-bot-materials__badge" aria-hidden="true" />;
    }
    return <span className={`desktop-bot-materials__badge${label.length > 3 ? ' is-long' : ''}`} aria-hidden="true">{label}</span>;
}

function MaterialThumbOrIcon({ previewUrl, filePath, fileName, previewPrefix, onPreview }: {
    previewUrl?: string;
    filePath: string;
    fileName: string;
    previewPrefix: string;
    onPreview?: (src: string, trigger: HTMLButtonElement) => void;
}) {
    const [broken, setBroken] = useState(false);
    useEffect(() => {
        setBroken(false);
    }, [previewUrl]);

    if (previewUrl && !broken) {
        const label = `${previewPrefix} ${fileName}`;
        if (onPreview) {
            return (
                <button
                    type="button"
                    className="desktop-bot-materials__thumb"
                    data-testid="desktop-bot-material-thumb"
                    aria-label={label}
                    title={label}
                    onClick={event => onPreview(previewUrl, event.currentTarget)}
                >
                    <img src={previewUrl} alt="" draggable={false} onError={() => setBroken(true)} />
                </button>
            );
        }
        return (
            <span className="desktop-bot-materials__thumb" data-testid="desktop-bot-material-thumb" aria-hidden="true">
                <img src={previewUrl} alt="" draggable={false} onError={() => setBroken(true)} />
            </span>
        );
    }
    return <MaterialTypeIcon filePath={filePath} />;
}

export function materialErrorText(code: string | undefined, lang: string, maxBytes = MATERIAL_MAX_BYTES): string {
    // too_large_max is the transport ceiling: the person cannot confirm past
    // it, so the chip names that absolute number instead of the team setting.
    if (code === 'too_large_max') return words(lang, MATERIAL_HARD_MAX_BYTES).tooLarge;
    const w = words(lang, maxBytes);
    return code === 'too_large' ? w.tooLarge : w.failed;
}

// The attach button and the files waiting to go with the next message.
export function DesktopBotMaterialStrip({ items, lang, disabled, allowAttach = true, maxBytes = MATERIAL_MAX_BYTES, onAttach, onRemove, onPreview }: {
    items: MaterialItem[];
    lang: string;
    disabled?: boolean;
    allowAttach?: boolean;
    maxBytes?: number;
    onAttach: (files: File[]) => void;
    onRemove: (id: string) => void;
    onPreview?: (src: string, trigger: HTMLButtonElement) => void;
}) {
    const input = useRef<HTMLInputElement>(null);
    const w = words(lang, maxBytes);
    return (
        <div className="desktop-bot-materials" data-testid="desktop-bot-materials">
            {items.length > 0 && (
                <div className="desktop-bot-materials__strip" role="list" aria-label={w.attached}>
                    {items.map(item => {
                        const fileName = materialBaseName(item);
                        const iconSource = materialIconSource(item);
                        const sizeLabel = formatMaterialSize(item.size);
                        const meta = item.status === 'uploading'
                            ? `${item.size > 0 ? Math.floor((item.sent / item.size) * 100) : 0}%`
                            : item.status === 'error'
                                ? materialErrorText(item.error, lang, maxBytes)
                                : sizeLabel;
                        return (
                            <span key={item.id} className={`desktop-bot-materials__item is-${item.status}`} role="listitem" data-testid="desktop-bot-material" title={item.status === 'uploading' ? fileName : `${fileName} · ${sizeLabel}`}>
                                <MaterialThumbOrIcon
                                    previewUrl={item.previewUrl}
                                    filePath={iconSource}
                                    fileName={fileName}
                                    previewPrefix={w.preview}
                                    onPreview={onPreview}
                                />
                                <span className="desktop-bot-materials__name">{fileName}</span>
                                <span className={`desktop-bot-materials__meta${item.status === 'done' ? ' is-quiet' : ''}`}>{meta}</span>
                                <button type="button" className="desktop-bot-materials__remove" data-testid="desktop-bot-material-remove" aria-label={`${w.remove} ${fileName}`} title={`${w.remove} ${fileName}`} onClick={() => onRemove(item.id)}>×</button>
                            </span>
                        );
                    })}
                </div>
            )}
            {allowAttach ? (
                <>
                    <button
                        type="button"
                        className="desktop-bot-materials__attach"
                        data-testid="desktop-bot-attach"
                        disabled={disabled}
                        aria-label={w.attach}
                        title={w.attach}
                        onClick={() => input.current?.click()}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
                            <path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48" />
                        </svg>
                    </button>
                    <input
                        ref={input}
                        type="file"
                        multiple
                        hidden
                        data-testid="desktop-bot-attach-input"
                        onChange={event => {
                            const files = Array.from(event.target.files || []);
                            event.target.value = '';
                            if (files.length) onAttach(files);
                        }}
                    />
                </>
            ) : null}
        </div>
    );
}

function SentMaterialChip({ path, userId, botId, lang, localPreview, loadRemotePreview, onPreview }: {
    path: string;
    userId?: string;
    botId?: string;
    lang: string;
    localPreview?: string;
    loadRemotePreview?: (botId: string, path: string) => Promise<string>;
    onPreview?: (src: string, trigger: HTMLButtonElement) => void;
}) {
    const fileName = materialFileName(path);
    const isImage = isMaterialImage(path);
    const cacheKey = botId ? `${userId || ''}\0${botId}\0${path}` : '';
    const [remoteSrc, setRemoteSrc] = useState<string>(() => (cacheKey ? sentMaterialPreviewCache.get(cacheKey) || '' : ''));
    const [broken, setBroken] = useState(false);

    useEffect(() => {
        setBroken(false);
        if (!isImage || localPreview || !botId || !loadRemotePreview || !cacheKey) {
            setRemoteSrc('');
            return;
        }
        const cached = readSentPreview(cacheKey);
        if (cached) {
            setRemoteSrc(cached);
            return;
        }
        if (isSentPreviewMiss(cacheKey)) {
            setRemoteSrc('');
            return;
        }
        setRemoteSrc('');
        let active = true;
        void fetchSentPreviewCached(cacheKey, botId, path, loadRemotePreview).then(url => {
            if (!active || !url) return;
            setRemoteSrc(url);
        });
        return () => { active = false; };
    }, [botId, cacheKey, isImage, loadRemotePreview, localPreview, path]);

    const src = localPreview || remoteSrc;
    if (isImage && src && !broken) {
        const label = `${localizeText(lang, 'Preview image', '预览图片')} ${fileName}`;
        if (onPreview) {
            return (
                <button
                    type="button"
                    className="desktop-bot-materials__sent-thumb"
                    data-testid="desktop-bot-material-sent-thumb"
                    title={label}
                    aria-label={label}
                    onClick={event => onPreview(src, event.currentTarget)}
                >
                    <img src={src} alt={fileName} decoding="async" draggable={false} onError={() => setBroken(true)} />
                </button>
            );
        }
        return (
            <span className="desktop-bot-materials__sent-thumb" data-testid="desktop-bot-material-sent-thumb" title={fileName}>
                <img src={src} alt={fileName} decoding="async" draggable={false} onError={() => setBroken(true)} />
            </span>
        );
    }

    return (
        <span className="desktop-bot-materials__item is-done" title={path}>📄 {fileName}</span>
    );
}

// Read-only chips for the files a sent message carried.
export function DesktopBotMaterialChips({ paths, userId, botId, lang = 'zh', previewByPath, loadRemotePreview, onPreview }: {
    paths: string[];
    userId?: string;
    botId?: string;
    lang?: string;
    previewByPath?: Record<string, string>;
    loadRemotePreview?: (botId: string, path: string) => Promise<string>;
    onPreview?: (src: string, trigger: HTMLButtonElement) => void;
}) {
    if (paths.length === 0) return null;
    return (
        <span className="desktop-bot-materials__sent" data-testid="desktop-bot-message-materials">
            {paths.map(path => (
                <SentMaterialChip
                    key={path}
                    path={path}
                    userId={userId}
                    botId={botId}
                    lang={lang}
                    localPreview={previewByPath?.[path]}
                    loadRemotePreview={loadRemotePreview}
                    onPreview={onPreview}
                />
            ))}
        </span>
    );
}

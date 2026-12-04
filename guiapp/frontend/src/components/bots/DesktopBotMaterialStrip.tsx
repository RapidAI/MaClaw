import { useEffect, useRef, useState } from 'react';
import { localizeText } from '../../i18n';
import { attachmentKindLabel, fileTypeIconCacheKey, loadFileTypeIcon, resolvedFileTypeIcons } from '../ai/attachmentFileTypeIcon';
import { formatMaterialSize, materialFileName, MATERIAL_HARD_MAX_BYTES, MATERIAL_MAX_BYTES, type MaterialItem } from './desktopBotMaterials';

function words(lang: string, maxBytes: number) {
    const size = formatMaterialSize(maxBytes);
    return {
        attach: localizeText(lang, 'Attach files', '添加素材'),
        attached: localizeText(lang, 'Attached files', '已附加文件'),
        remove: localizeText(lang, 'Remove', '移除'),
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

export function materialErrorText(code: string | undefined, lang: string, maxBytes = MATERIAL_MAX_BYTES): string {
    // too_large_max is the transport ceiling: the person cannot confirm past
    // it, so the chip names that absolute number instead of the team setting.
    if (code === 'too_large_max') return words(lang, MATERIAL_HARD_MAX_BYTES).tooLarge;
    const w = words(lang, maxBytes);
    return code === 'too_large' ? w.tooLarge : w.failed;
}

// The attach button and the files waiting to go with the next message.
export function DesktopBotMaterialStrip({ items, lang, disabled, allowAttach = true, maxBytes = MATERIAL_MAX_BYTES, onAttach, onRemove }: {
    items: MaterialItem[];
    lang: string;
    disabled?: boolean;
    allowAttach?: boolean;
    maxBytes?: number;
    onAttach: (files: File[]) => void;
    onRemove: (id: string) => void;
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
                                <MaterialTypeIcon filePath={iconSource} />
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

// Read-only chips for the files a sent message carried.
export function DesktopBotMaterialChips({ paths }: { paths: string[] }) {
    if (paths.length === 0) return null;
    return (
        <span className="desktop-bot-materials__sent" data-testid="desktop-bot-message-materials">
            {paths.map(path => (
                <span key={path} className="desktop-bot-materials__item is-done" title={path}>📄 {materialFileName(path)}</span>
            ))}
        </span>
    );
}

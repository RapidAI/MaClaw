import { BotAvatar } from '../BotAvatar';
import type { BotAppearance } from '../botAppearance';
import { Fragment, memo, useCallback, useEffect, useState } from 'react';
import { BotFileArtifactCard } from '../BotFileArtifactCard';
import { visibleDesktopText } from '../desktopHandoff';
import { BotMessageBody, botMessageIsStructured } from '../botMessageBody';
import { DesktopBotAuthCardView } from '../DesktopBotAuthCardView';
import { DesktopBotInquiryCard, extractHostAskOptions } from '../DesktopBotInquiryCard';
import { isBareHostCompletionStamp } from '../visibleDesktopTurn';
import { formatChatTimeDivider, shouldShowChatTimeDivider } from '../chatTimeDivider';
import { botName, saidTextIsFileLabelOnly, type BotRef, type SaidItem } from './botCollab';

// Bytes of one file on a said note. The chat fetches them to preview a picture.
export type SaidFileBytes = { mime?: string; MIME?: string; data?: string };

const IMAGE_MIME = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp']);
// A said file is at most 8 MB. Anything larger stays a chip instead of a data URL.
const SAID_PICTURE_DATA_MAX = 12_000_000;
let saidTimeFormatter: Intl.DateTimeFormat | null = null;

function formatSaidTime(iso: string): string {
    const parsed = new Date(iso);
    if (Number.isNaN(parsed.getTime())) return '';
    if (!saidTimeFormatter) {
        saidTimeFormatter = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' });
    }
    return saidTimeFormatter.format(parsed);
}

function saidMime(raw: string): string {
    const mime = raw.toLowerCase().split(';')[0].trim();
    return mime === 'image/jpg' ? 'image/jpeg' : mime;
}

// A screenshot said as its own message arrives as a file (png/jpeg). The
// chat shows that picture, not a download chip.
export function saidFileIsImage(file: { name?: string; mime?: string; MIME?: string }): boolean {
    const mime = saidMime(String(file.mime || file.MIME || ''));
    // A stated type wins. A report named report.png with a pdf type stays a file.
    if (mime) return IMAGE_MIME.has(mime);
    return /\.(png|jpe?g|gif|webp)$/i.test(String(file.name || ''));
}

// saidPictureMime is the type to put on the preview. An empty fetch type
// falls back to the file name; a stated non-image type does not.
export function saidPictureMime(name: string, raw: string): string {
    const mime = saidMime(raw);
    if (IMAGE_MIME.has(mime)) return mime;
    if (mime) return '';
    if (/\.jpe?g$/i.test(name)) return 'image/jpeg';
    if (/\.gif$/i.test(name)) return 'image/gif';
    if (/\.webp$/i.test(name)) return 'image/webp';
    if (/\.png$/i.test(name)) return 'image/png';
    return '';
}

function saidPictureData(data: string): boolean {
    if (!data || data.length > SAID_PICTURE_DATA_MAX || data.length % 4 !== 0) return false;
    return /^[A-Za-z0-9+/]+={0,2}$/.test(data);
}

// saidPictureSource is the img src for one fetched file, or '' when the
// bytes are not a picture the chat can show.
export function saidPictureSource(name: string, file: SaidFileBytes | null | undefined): string {
    const mime = saidPictureMime(name, String(file?.mime || file?.MIME || ''));
    const data = String(file?.data || '').replace(/\s+/g, '');
    if (!mime || !saidPictureData(data)) return '';
    return `data:${mime};base64,${data}`;
}


export type SaidImage = { mime: string; data: string };

// SaidImageInline paints a png or jpeg from a said note. The bytes are
// fetched the same way a staged screenshot is: not left as a file chip.
function SaidImageInline({ noteId, name, mime, loadImage }: { noteId: string; name: string; mime?: string; loadImage?: (noteId: string, name: string) => Promise<SaidImage | null> }) {
    const [src, setSrc] = useState('');
    useEffect(() => {
        if (!loadImage) return;
        let live = true;
        void loadImage(noteId, name).then(image => {
            const kind = String(image?.mime || mime || '').toLowerCase();
            const data = String(image?.data || '').replace(/\s+/g, '');
            if (!live || (kind !== 'image/png' && kind !== 'image/jpeg') || !data) return;
            setSrc(`data:${kind};base64,${data}`);
        }).catch(() => undefined);
        return () => { live = false; };
    }, [noteId, name, mime, loadImage]);
    if (!src) return <span className="bot-said__image-pending">{name}</span>;
    return <img className="bot-said__image" data-testid={`bot-said-image-${noteId}-${name}`} alt={name} src={src} />;
}

// SaidFileChip opens one file a server-started turn said with its message
// (Hub keeps the bytes on the said note). A failure shows on the chip.
function SaidFileChip({ noteId, name, onOpenFile }: { noteId: string; name: string; onOpenFile?: (noteId: string, name: string) => Promise<void> }) {
    const [error, setError] = useState('');
    return (
        <button
            type="button"
            className="desktop-bot-chat__file-chip bot-said__file"
            data-testid={`bot-said-file-${noteId}-${name}`}
            title={error || name}
            disabled={!onOpenFile}
            onClick={() => { if (onOpenFile) onOpenFile(noteId, name).then(() => setError('')).catch(e => setError(String((e as Error)?.message || e))); }}
        >
            📎 {name}{error ? ` (${error})` : ''}
        </button>
    );
}

// First non-empty line. The rest stays behind the disclosure. This does
// not look for log phrases; the server already marked the message process.
export function processNoteSummary(text: string): string {
    const line = String(text || '').split('\n').map(part => part.trim()).find(Boolean) || '';
    return line.length > 96 ? `${line.slice(0, 96)}…` : line;
}

/** A process note is one collapsed row. It is not a chat bubble. */
export const DesktopBotProcessNote = memo(function DesktopBotProcessNote({ id, text, lang = 'zh-Hans' }: { id: string; text: string; lang?: string }) {
    const summary = processNoteSummary(text) || (lang.startsWith('zh') ? '过程' : 'Progress');
    return (
        <details className="desktop-bot-chat__process" data-message-kind="process" data-testid={`desktop-bot-process-${id}`}>
            <summary>{summary}</summary>
            <pre className="desktop-bot-chat__process-body">{text}</pre>
        </details>
    );
});

/** Working-row variant: a quiet count chip, not the note text. The latest
    note already shows in the status line beside it (desktop_status_line.go
    appends desktopLatestProcess), so a text summary there duplicated that
    line and, unstyled, wrapped into a paragraph that squeezed the status
    line out of the row (2026-12-12). The full log stays behind the click. */
export const DesktopBotProcessChip = memo(function DesktopBotProcessChip({ id, text, count, lang = 'zh-Hans' }: { id: string; text: string; count: number; lang?: string }) {
    const label = lang.startsWith('zh') ? `过程 (${count})` : `Process (${count})`;
    return (
        <details className="desktop-bot-chat__process-chip" data-message-kind="process" data-testid={`desktop-bot-process-${id}`}>
            <summary>{label}</summary>
            <pre className="desktop-bot-chat__process-chip-body">{text}</pre>
        </details>
    );
});

function SaidPicture({ noteId, name, loadFile, onOpenShot, openLabel, onReady, onFail }: {
    noteId: string;
    name: string;
    loadFile: (noteId: string, name: string) => Promise<SaidFileBytes | null | undefined>;
    onOpenShot?: (src: string, trigger: HTMLButtonElement) => void;
    openLabel: string;
    onReady: (name: string) => void;
    onFail: (name: string) => void;
}) {
    const [src, setSrc] = useState('');
    useEffect(() => {
        let live = true;
        loadFile(noteId, name).then(file => {
            if (!live) return;
            const next = saidPictureSource(name, file);
            if (!next) {
                onFail(name);
                return;
            }
            setSrc(next);
            onReady(name);
        }).catch(() => { if (live) onFail(name); });
        return () => { live = false; };
    }, [noteId, name, loadFile, onReady, onFail]);
    if (!src) return null;
    return (
        <button
            type="button"
            className="desktop-bot-chat__shot-open"
            data-testid={`bot-said-image-${noteId}-${name}`}
            title={openLabel}
            aria-label={openLabel}
            onClick={event => onOpenShot?.(src, event.currentTarget)}
        >
            <img
                className="desktop-bot-chat__shot"
                data-testid="desktop-bot-screenshot"
                alt={name}
                decoding="async"
                draggable={false}
                src={src}
                onError={() => onFail(name)}
            />
        </button>
    );
}

function SaidEntry({ item, bots, lookOf, lang, selfId = '', onOpenFile, ensureFile, loadFile, onOpenShot, onPickOption, openLabel }: {
    item: SaidItem;
    bots: BotRef[];
    lookOf: (bot: { id: string; title: string }) => BotAppearance;
    lang: string;
    selfId?: string;
    onOpenFile?: (noteId: string, name: string) => Promise<void>;
    ensureFile?: (botId: string, noteId: string, name: string) => Promise<string>;
    loadFile?: (noteId: string, name: string) => Promise<SaidFileBytes | null | undefined>;
    onOpenShot?: (src: string, trigger: HTMLButtonElement) => void;
    onPickOption?: (reply: string, item: SaidItem) => void;
    openLabel: string;
}) {
    const files = item.files || [];
    const pictures = loadFile ? files.filter(saidFileIsImage) : [];
    const [ready, setReady] = useState<Record<string, boolean>>({});
    const [failed, setFailed] = useState<Record<string, boolean>>({});
    const onReady = useCallback((name: string) => {
        setReady(prev => (prev[name] ? prev : { ...prev, [name]: true }));
    }, []);
    const onFail = useCallback((name: string) => {
        setFailed(prev => (prev[name] ? prev : { ...prev, [name]: true }));
    }, []);
    // The "文件：" line stays until the file is actually on screen, so a
    // slow fetch does not leave an empty gap under the name.
    const rawSaidText = visibleDesktopText(item.text || '', lang);
    if (files.length === 0 && (!rawSaidText.trim() || isBareHostCompletionStamp(rawSaidText))) {
        return null;
    }
    const extractedOptions = onPickOption ? extractHostAskOptions(rawSaidText) : null;
    const saidText = extractedOptions ? extractedOptions.bodyBefore : rawSaidText;
    // The 「文件：name（5 KB）」 label line is noise once the file itself is on
    // screen — as a picture, as an artifact-card row, or even as the fallback
    // chip. Documents always render in the card, so the label of a document
    // say is redundant the moment it arrives (2026-12-05: ensemble.py showed
    // as the label bubble and again as the 产出物 card right under it).
    const everyFileShown = files.length > 0 && files.every(file => {
        if (!saidFileIsImage(file)) return true;
        return ready[file.name] || failed[file.name];
    });
    const hideLabel = everyFileShown && saidTextIsFileLabelOnly(saidText, files.map(file => file.name));
    const bot = bots.find(b => b.id === item.from) || { id: item.from, title: item.from };
    const chips = files.filter(file => !pictures.some(picture => picture.name === file.name) || failed[file.name]);
    const documents = chips.filter(file => !saidFileIsImage(file));
    const failedPictures = chips.filter(file => saidFileIsImage(file));
    return (
        <div className="desktop-bot-chat__entry desktop-bot-chat__entry--assistant bot-said" data-message-role="said" data-testid={`bot-said-${item.id}`}>
            {item.from !== selfId ? (
                <span className="bot-said__who">
                    <BotAvatar className="desktop-bot-chat__notice-avatar" title={bot.title} {...lookOf(bot)} />
                    {botName(bots, item.from, lang)}
                    {item.created_at ? <time dateTime={item.created_at}>{formatSaidTime(item.created_at)}</time> : null}
                </span>
            ) : null}
            {!hideLabel && saidText ? (
                botMessageIsStructured(saidText)
                    ? <div className="desktop-bot-chat__bubble desktop-bot-chat__bubble--assistant"><BotMessageBody text={saidText} /></div>
                    : <div className="desktop-bot-chat__bubble desktop-bot-chat__bubble--assistant is-plain">{saidText}</div>
            ) : null}
            <DesktopBotAuthCardView content={rawSaidText} lang={lang} />
            {extractedOptions && onPickOption ? (
                <DesktopBotInquiryCard
                    question={extractedOptions.question}
                    options={extractedOptions.options}
                    allowMultiple={extractedOptions.allowMultiple}
                    lang={lang}
                    onSubmit={reply => onPickOption(reply, item)}
                />
            ) : null}
            {pictures.filter(file => !failed[file.name]).map(file => (
                <SaidPicture key={file.sha256 || file.name} noteId={item.id} name={file.name} loadFile={loadFile as NonNullable<typeof loadFile>} onOpenShot={onOpenShot} openLabel={openLabel} onReady={onReady} onFail={onFail} />
            ))}
            {documents.length > 0 ? (
                <BotFileArtifactCard
                    messageId={item.id}
                    lang={lang}
                    files={documents.map(file => ({
                        name: file.name,
                        testId: `bot-said-file-${item.id}-${file.name}`,
                        ensurePath: ensureFile ? () => ensureFile(item.from, item.id, file.name) : undefined,
                        onOpen: onOpenFile ? () => onOpenFile(item.id, file.name) : undefined,
                    }))}
                />
            ) : null}
            {failedPictures.length > 0 ? (
                <div className="bot-said__files">
                    {failedPictures.map(file => <SaidFileChip key={file.sha256 || file.name} noteId={item.id} name={file.name} onOpenFile={onOpenFile} />)}
                </div>
            ) : null}
        </div>
    );
}

/** Messages bots said to the person directly, shown in the chat with the speaker's name and avatar. */
export function BotSaidInline({ items, bots, lookOf, lang = 'zh-Hans', selfId = '', prevTimeMs = 0, onOpenFile, ensureFile, loadFile, onOpenShot, onPickOption, openLabel = '查看图片' }: {
    items: SaidItem[];
    bots: BotRef[];
    lookOf: (bot: { id: string; title: string }) => BotAppearance;
    lang?: string;
    // selfId is the bot this chat belongs to. Its own says need no name and
    // avatar — the whole window already says who is speaking (2026-12-05).
    // A teammate's say landing in the primary bot's chat keeps the header:
    // there it is real attribution.
    selfId?: string;
    prevTimeMs?: number;
    onOpenFile?: (noteId: string, name: string) => Promise<void>;
    ensureFile?: (botId: string, noteId: string, name: string) => Promise<string>;
    loadFile?: (noteId: string, name: string) => Promise<SaidFileBytes | null | undefined>;
    onOpenShot?: (src: string, trigger: HTMLButtonElement) => void;
    onPickOption?: (reply: string, item: SaidItem) => void;
    openLabel?: string;
}) {
    if (!items.length) return null;
    let lastMs = prevTimeMs > 0 ? prevTimeMs : 0;
    return (
        <>
            {items.map(item => {
                if (item.message_kind === 'process') {
                    return (
                        <div key={item.id} className="desktop-bot-chat__entry desktop-bot-chat__entry--assistant bot-said" data-message-role="said" data-message-kind="process" data-testid={`bot-said-${item.id}`}>
                            {item.from !== selfId ? (
                                <span className="bot-said__who">
                                    <BotAvatar className="desktop-bot-chat__notice-avatar" title={(bots.find(b => b.id === item.from) || { title: item.from }).title} {...lookOf(bots.find(b => b.id === item.from) || { id: item.from, title: item.from })} />
                                    {botName(bots, item.from, lang)}
                                </span>
                            ) : null}
                            <DesktopBotProcessNote id={item.id} text={item.text} lang={lang} />
                        </div>
                    );
                }
                const saidText = visibleDesktopText(item.text || '', lang);
                if (!(item.files && item.files.length > 0) && (!saidText.trim() || isBareHostCompletionStamp(saidText))) {
                    return null;
                }
                const parsedMs = item.created_at ? Date.parse(item.created_at) : 0;
                const itemMs = Number.isFinite(parsedMs) && parsedMs > 0 ? parsedMs : 0;
                let divider: JSX.Element | null = null;
                if (itemMs > 0) {
                    if (shouldShowChatTimeDivider(lastMs, itemMs)) {
                        divider = (
                            <div key={`${item.id}:time`} className="desktop-bot-chat__time-divider" data-testid="desktop-bot-time-divider" role="separator">
                                <span>{formatChatTimeDivider(itemMs, lang)}</span>
                            </div>
                        );
                    }
                    lastMs = itemMs;
                }
                return (
                    <Fragment key={item.id}>
                        {divider}
                        <SaidEntry item={item} bots={bots} lookOf={lookOf} lang={lang} selfId={selfId} onOpenFile={onOpenFile} ensureFile={ensureFile} loadFile={loadFile} onOpenShot={onOpenShot} onPickOption={onPickOption} openLabel={openLabel} />
                    </Fragment>
                );
            })}
        </>
    );
}

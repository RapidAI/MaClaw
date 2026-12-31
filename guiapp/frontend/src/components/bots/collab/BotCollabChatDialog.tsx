import { Fragment, useEffect, useId, useRef, useState, type ClipboardEvent, type DragEvent, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../../hooks/useModalFocusTrap';
import { isChineseLang, intlLocale } from '../../../i18n/langSelect';
import { tailText } from '../../../i18n/mnTail';
import { startVisibleInterval } from '../../../utils/visibleInterval';
import { BotAvatar } from '../BotAvatar';
import { defaultAppearance, hubAppearance, type BotAppearance } from '../botAppearance';
import { formatChatTimeDivider, shouldShowChatTimeDivider } from '../chatTimeDivider';
import {
    collabDisplayTitle,
    defaultBotCollabChatApi,
    newBotCollabClientMessageId,
    type BotCollabChatApi,
    type BotCollabChatOpenDetail,
    type BotCollabFile,
    type BotCollabMessage,
    type BotCollabThread,
    type BotCollabThreadPage,
    type BotCollabThreadStatus,
    type BotCollabUploadFile,
} from './botCollabChat';

const THREAD_POLL_MS = 15000;

function Icon({ size = 14, children }: { size?: number; children: ReactNode }) {
    return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8"
            strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{children}</svg>
    );
}
const IconChat = ({ size = 18 }: { size?: number }) => (
    <Icon size={size}>
        <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
        <line x1="8" y1="9" x2="16" y2="9" />
        <line x1="8" y1="13" x2="13" y2="13" />
    </Icon>
);
const IconSend = () => (
    <Icon><line x1="22" y1="2" x2="11" y2="13" /><polygon points="22 2 15 22 11 13 2 9 22 2" /></Icon>
);
const IconPaperclip = () => (
    <Icon><path d="M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48" /></Icon>
);
const IconFile = () => (
    <Icon size={13}><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" /><polyline points="14 2 14 8 20 8" /></Icon>
);

export function collabBotLook(thread: Pick<BotCollabThread, 'botId' | 'title' | 'contact' | 'color' | 'shape'>): BotAppearance {
    return hubAppearance({ color: thread.color, shape: thread.shape })
        || defaultAppearance(collabDisplayTitle(thread) || thread.botId);
}

const COLLAB_MAX_FILES = 3;
const COLLAB_MAX_FILE_BYTES = 8 * 1024 * 1024;

function fileToBase64(file: File): Promise<string> {
    return new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => {
            const raw = typeof reader.result === 'string' ? reader.result : '';
            const idx = raw.indexOf(',');
            resolve(idx >= 0 ? raw.slice(idx + 1) : raw);
        };
        reader.onerror = () => reject(new Error(`读取文件失败：${file.name}`));
        reader.readAsDataURL(file);
    });
}

function formatFileSize(bytes: number): string {
    if (!bytes || bytes <= 0) return '';
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
const IconClose = () => (
    <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
        <path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
);

const AVATAR_COLORS = ['#4f7cf0', '#8b5cf6', '#0ea5e9', '#10b981', '#f59e0b', '#ef5350', '#ec4899', '#14b8a6'];
export function collabAvatarColor(id: string): string {
    let h = 0;
    for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) >>> 0;
    return AVATAR_COLORS[h % AVATAR_COLORS.length];
}
export function collabInitialsOf(name: string): string {
    const chars = Array.from((name || '').trim());
    if (!chars.length) return '?';
    return /[\u4e00-\u9fff]/.test(chars[0]) ? chars.slice(-2).join('') : chars.slice(0, 2).join('').toUpperCase();
}
export function BotCollabMemberAvatar({ id, name, size = 26, className = 'bot-rooms__avatar' }: { id: string; name: string; size?: number; className?: string }) {
    return (
        <span aria-hidden="true" className={className} style={{ width: size, height: size, background: collabAvatarColor(id), fontSize: Math.round(size * 0.38) }}>
            {collabInitialsOf(name)}
        </span>
    );
}

const CLOCK_FORMATTERS = new Map<string, Intl.DateTimeFormat>();
function clockText(iso: unknown, lang: string): string {
    const t = Date.parse(String(iso || ''));
    if (!Number.isFinite(t)) return '';
    const d = new Date(t);
    const now = new Date();
    const hh = String(d.getHours()).padStart(2, '0');
    const mm = String(d.getMinutes()).padStart(2, '0');
    if (now.getFullYear() === d.getFullYear() && now.getMonth() === d.getMonth() && now.getDate() === d.getDate()) {
        return `${hh}:${mm}`;
    }
    const mo = String(d.getMonth() + 1).padStart(2, '0');
    const day = String(d.getDate()).padStart(2, '0');
    if (isChineseLang(lang)) return `${mo}-${day} ${hh}:${mm}`;
    const locale = intlLocale(lang);
    let formatter = CLOCK_FORMATTERS.get(locale);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric' });
        CLOCK_FORMATTERS.set(locale, formatter);
    }
    return `${formatter.format(d)} ${hh}:${mm}`;
}

export function collabDirectionLabel(direction: BotCollabThread['direction'], lang: string): string {
    return direction === 'outgoing'
        ? tailText(lang, 'Invited by me', '我邀请的')
        : tailText(lang, 'Invited me', '邀请我的');
}

export function collabReadOnlyLabel(lang: string): string {
    return tailText(lang, 'Read-only / Audit', '只读/审计');
}

/** 友好用户 collaboration conversations: thread list plus one thread chat. */
export function BotCollabChatDialog({
    initialTarget = null,
    onClose,
    api = defaultBotCollabChatApi,
    pollMs = 4000,
    lang = 'zh-Hans',
}: {
    initialTarget?: BotCollabChatOpenDetail | null;
    onClose: () => void;
    api?: BotCollabChatApi;
    pollMs?: number;
    lang?: string;
}) {
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [threads, setThreads] = useState<BotCollabThread[]>([]);
    const [openId, setOpenId] = useState('');
    const [loading, setLoading] = useState(true);
    const [notice, setNotice] = useState('');
    const targetRef = useRef<BotCollabChatOpenDetail | null>(
        initialTarget && (initialTarget.pseudoId || (initialTarget.inviteId && initialTarget.botId)) ? initialTarget : null,
    );
    const targetResolvedRef = useRef(!targetRef.current);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);

    useEffect(() => {
        let live = true;
        const tick = async () => {
            try {
                const list = await api.threads();
                if (!live) return;
                setThreads(list);
                setNotice('');
                if (!targetResolvedRef.current) {
                    targetResolvedRef.current = true;
                    const target = targetRef.current;
                    if (target) {
                        const hit = list.find((thread) => (
                            (!!target.pseudoId && thread.id === target.pseudoId)
                            || (!!target.inviteId && !!target.botId && thread.inviteId === target.inviteId && thread.botId === target.botId)
                        ));
                        if (hit) setOpenId(hit.id);
                    }
                }
            } catch (e) {
                if (!live) return;
                setNotice(e instanceof Error && e.message ? e.message : tailText(lang, 'Could not load collaboration chats', '读取协作会话失败'));
            } finally {
                if (live) setLoading(false);
            }
        };
        void tick();
        const stop = startVisibleInterval(() => { void tick(); }, THREAD_POLL_MS);
        return () => { live = false; stop(); };
        /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [api]);

    const open = threads.find((thread) => thread.id === openId) || null;
    const handleEscape = () => {
        if (openId) setOpenId('');
        else onClose();
    };
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: handleEscape });
    const title = open ? open.title : tailText(lang, 'Collaboration chats', '协作会话');
    const subtitle = open
        ? [open.contact, collabDirectionLabel(open.direction, lang), open.direction === 'incoming' ? collabReadOnlyLabel(lang) : ''].filter(Boolean).join(' · ')
        : threads.length
            ? tailText(lang, `${threads.length} collaboration chat${threads.length > 1 ? 's' : ''}`, `${threads.length} 个协作会话`)
            : '';

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-edit-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-edit-dialog bot-rooms-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-collab-chat-dialog" tabIndex={-1} {...dialogProps}>
                <div className="modal-header custom-dialog__header">
                    <div className="custom-dialog__heading">
                        <span className="bot-rooms__mark" aria-hidden="true"><IconChat /></span>
                        <span className="bot-rooms__heading-text">
                            <h3 id={titleId} className="custom-dialog__title">{title}</h3>
                            {subtitle ? <span className="bot-rooms__subtitle">{subtitle}</span> : null}
                        </span>
                    </div>
                    <button type="button" className="btn-close custom-dialog__close" aria-label={tailText(lang, 'Close', '关闭')} onClick={onClose}>
                        <IconClose />
                    </button>
                </div>
                <div className="modal-body custom-dialog__body">
                    {open ? (
                        <BotCollabThreadChat key={open.id} thread={open} api={api} pollMs={pollMs} lang={lang} />
                    ) : loading && threads.length === 0 ? (
                        <p className="bot-room-chat__log-empty">{tailText(lang, 'Loading collaboration chats…', '正在读取协作会话…')}</p>
                    ) : threads.length === 0 ? (
                        <div className="bot-rooms__empty" data-testid="bot-collab-chat-empty">
                            <span className="bot-rooms__empty-icon" aria-hidden="true"><IconChat size={24} /></span>
                            <p className="bot-rooms__empty-title">{tailText(lang, 'No collaboration chats yet', '还没有协作会话')}</p>
                            <p className="bot-rooms__empty-hint">
                                {tailText(
                                    lang,
                                    'Once a friendly-user invitation is accepted, the collaboration chat appears here. You can also open it from a 协作消息 notice in the bell.',
                                    '在 MBot 设置 → 友好用户 中邀请对方并被接受后，这里会出现协作会话；也可以从消息铃铛里的协作消息打开。',
                                )}
                            </p>
                        </div>
                    ) : (
                        <ul className="bot-rooms__list">
                            {threads.map((thread) => {
                                const detail = [thread.contact, collabDirectionLabel(thread.direction, lang)].filter(Boolean).join(' · ');
                                return (
                                    <li key={thread.id} className="bot-rooms__item">
                                        <button type="button" className="bot-rooms__open" data-testid={`bot-collab-thread-${thread.id}`} onClick={() => setOpenId(thread.id)}>
                                            <span className="bot-rooms__stack" aria-hidden="true">
                                                <BotAvatar
                                                    color={collabBotLook(thread).color}
                                                    shape={collabBotLook(thread).shape}
                                                    className="bot-rooms__avatar"
                                                />
                                            </span>
                                            <span className="bot-rooms__meta">
                                                <strong className="bot-rooms__name">
                                                    {thread.title}
                                                    {thread.direction === 'incoming' ? (
                                                        <em className="desktop-bot-workspace__collab-dir is-readonly" data-testid={`bot-collab-readonly-badge-${thread.id}`}>
                                                            {collabReadOnlyLabel(lang)}
                                                        </em>
                                                    ) : null}
                                                </strong>
                                                <small className="bot-rooms__members-line">
                                                    {thread.lastMessage ? `${detail} · ${thread.lastMessage}` : detail}
                                                </small>
                                            </span>
                                        </button>
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                    {notice ? <p className="custom-dialog__notice" role="alert">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    {open ? <button type="button" className="btn-secondary bot-room-back" data-testid="bot-collab-chat-back" onClick={() => setOpenId('')}>{tailText(lang, 'Back to list', '返回列表')}</button> : null}
                    <button type="button" className="btn-secondary" onClick={onClose}>{tailText(lang, 'Close', '关闭')}</button>
                </div>
            </div>
        </div>
    );
}

export function BotCollabThreadChat({ thread, api = defaultBotCollabChatApi, pollMs = 4000, lang = 'zh-Hans', className = '', variant = 'dialog', onMessageSent }: { thread: BotCollabThread; api?: BotCollabChatApi; pollMs?: number; lang?: string; className?: string; variant?: 'dialog' | 'workspace'; onMessageSent?: (thread: BotCollabThread, text: string) => void }) {
    const [items, setItems] = useState<BotCollabMessage[]>([]);
    const [status, setStatus] = useState<BotCollabThreadStatus | null>(null);
    const [draft, setDraft] = useState('');
    const [pendingFiles, setPendingFiles] = useState<File[]>([]);
    const [sending, setSending] = useState(false);
    const [loading, setLoading] = useState(true);
    const [notice, setNotice] = useState('');
    const [loadError, setLoadError] = useState('');
    const loadedRef = useRef(false);
    const inputRef = useRef<HTMLTextAreaElement>(null);
    const fileInputRef = useRef<HTMLInputElement>(null);
    const logRef = useRef<HTMLDivElement>(null);
    const stickRef = useRef(true);
    const aliveRef = useRef(true);
    const inFlightRef = useRef(false);
    const queuedRef = useRef<boolean | null>(null);
    const nextSeqRef = useRef(0);
    const seenRef = useRef<Set<string>>(new Set());
    const sendingRef = useRef(false);
    const latestAtRef = useRef('');
    const markedAtRef = useRef('');
    const botLook = collabBotLook(thread);

    const rememberLatest = (entries: BotCollabMessage[]) => {
        for (const message of entries) {
            const at = (message.at || '').trim();
            if (at > latestAtRef.current) latestAtRef.current = at;
        }
    };

    // Opening a collaboration thread reads it: report the newest loaded
    // message stamp to the Hub so the MBot bell clears this thread only.
    const syncMarkRead = () => {
        if (!api.markRead) return;
        const latest = latestAtRef.current;
        if (!latest || latest <= markedAtRef.current) return;
        markedAtRef.current = latest;
        void api.markRead(thread.inviteId, thread.botId, latest).catch(() => {
            if (markedAtRef.current === latest) markedAtRef.current = '';
        });
    };

    const applyPage = (page: BotCollabThreadPage, full: boolean) => {
        rememberLatest(page.entries);
        if (page.status) {
            setStatus(page.status);
        }
        if (full) {
            const ids = new Set<string>();
            for (const message of page.entries) ids.add(message.id);
            seenRef.current = ids;
            loadedRef.current = true;
            setLoadError('');
            setItems(page.entries);
            nextSeqRef.current = page.next;
            return;
        }
        // A later poll is just as authoritative as the first load: once it
        // answers, the thread is no longer in its failed initial state even
        // when the page carries no new rows.
        loadedRef.current = true;
        setLoadError('');
        const fresh = page.entries.filter((message) => !seenRef.current.has(message.id));
        if (fresh.length) {
            for (const message of fresh) seenRef.current.add(message.id);
            setItems((prev) => [...prev, ...fresh]);
        }
        if (page.next > nextSeqRef.current) nextSeqRef.current = page.next;
    };

    const refresh = async (full = false) => {
        if (inFlightRef.current) {
            queuedRef.current = full || Boolean(queuedRef.current);
            return;
        }
        inFlightRef.current = true;
        try {
            const page = await api.messages(thread.inviteId, thread.botId, full ? 0 : nextSeqRef.current);
            if (!aliveRef.current) return;
            applyPage(page, full);
            syncMarkRead();
        } catch (e) {
            // Keep the last view: a failed poll is not an empty thread. Before
            // the first successful load, say so instead of showing "no messages".
            if (aliveRef.current && !loadedRef.current) {
                setLoadError(e instanceof Error && e.message ? e.message : tailText(lang, 'Could not load messages', '读取协作消息失败'));
            }
        } finally {
            inFlightRef.current = false;
            if (aliveRef.current) setLoading(false);
            const queued = queuedRef.current;
            if (queued !== null) {
                queuedRef.current = null;
                if (aliveRef.current) void refresh(Boolean(queued));
            }
        }
    };

    useEffect(() => {
        aliveRef.current = true;
        return () => { aliveRef.current = false; };
    }, []);

    useEffect(() => {
        let live = true;
        void refresh(true);
        const stop = startVisibleInterval(() => { if (live) void refresh(false); }, pollMs);
        return () => { live = false; stop(); };
        /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [api, thread.inviteId, thread.botId, pollMs]);

    useEffect(() => {
        inputRef.current?.focus({ preventScroll: true });
    }, []);

    useEffect(() => {
        if (!stickRef.current) return;
        const el = logRef.current;
        if (el) el.scrollTop = el.scrollHeight;
    }, [items]);

    const autoGrow = () => {
        const el = inputRef.current;
        if (!el) return;
        el.style.height = 'auto';
        el.style.height = Math.min(el.scrollHeight, 120) + 'px';
    };

    const addFiles = (incoming: FileList | File[] | null) => {
        if (!incoming || incoming.length === 0) return;
        const arr = Array.from(incoming);
        const accepted: File[] = [];
        let warning = '';
        for (const file of arr) {
            if (file.size <= 0 || file.size > COLLAB_MAX_FILE_BYTES) {
                warning = tailText(lang, `File must be 1B–8MB: ${file.name}`, `附件大小需在 1B 到 8MB 之间：${file.name}`);
                continue;
            }
            accepted.push(file);
        }
        if (accepted.length > 0) {
            setPendingFiles((prev) => {
                const combined = [...prev, ...accepted];
                if (combined.length > COLLAB_MAX_FILES && !warning) {
                    warning = tailText(lang, `Up to ${COLLAB_MAX_FILES} files per message`, `单条消息最多添加 ${COLLAB_MAX_FILES} 个附件`);
                }
                return combined.slice(0, COLLAB_MAX_FILES);
            });
        }
        setNotice(warning);
    };

    const removePendingFile = (index: number) => {
        setPendingFiles((prev) => prev.filter((_, i) => i !== index));
    };

    const openFile = async (msg: BotCollabMessage, file: BotCollabFile) => {
        if (!api.downloadFile) return;
        const noteId = msg.noteId || msg.id;
        try {
            setNotice('');
            await api.downloadFile(thread.inviteId, thread.botId, noteId, file.name);
        } catch (e) {
            setNotice(e instanceof Error && e.message ? e.message : tailText(lang, 'Could not download file', '下载附件失败'));
        }
    };

    const send = async () => {
        if (thread.direction === 'incoming') return;
        const text = draft.trim();
        const filesToSend = pendingFiles.slice(0, COLLAB_MAX_FILES);
        if ((!text && filesToSend.length === 0) || sendingRef.current) return;
        sendingRef.current = true;
        setSending(true);
        setNotice('');
        const sentDraft = draft;
        const clientMessageId = newBotCollabClientMessageId();
        try {
            if (filesToSend.length > 0 && api.sendWithFiles) {
                const uploads: BotCollabUploadFile[] = [];
                for (const file of filesToSend) {
                    uploads.push({
                        name: file.name,
                        mime: file.type || undefined,
                        data: await fileToBase64(file),
                    });
                }
                await api.sendWithFiles(thread.inviteId, thread.botId, thread.direction, text, clientMessageId, uploads);
            } else {
                await api.send(thread.inviteId, thread.botId, thread.direction, text, clientMessageId);
            }
            // Only clear the text that was sent: anything typed while the send
            // was in flight is the next message and must survive.
            setDraft((prev) => (prev === sentDraft ? '' : prev));
            setPendingFiles([]);
            if (inputRef.current && inputRef.current.value === sentDraft) inputRef.current.style.height = '';
            const optimisticFiles: BotCollabFile[] | undefined = filesToSend.length > 0
                ? filesToSend.map((f) => ({ name: f.name, mime: f.type || undefined, size: f.size }))
                : undefined;
            const displayText = text || tailText(lang, 'Sent attachment(s).', '请查收附件。');
            const optimistic: BotCollabMessage = {
                id: clientMessageId,
                seq: nextSeqRef.current + 1,
                role: 'user',
                content: displayText,
                at: new Date().toISOString(),
                files: optimisticFiles,
            };
            seenRef.current.add(clientMessageId);
            stickRef.current = true;
            setItems((prev) => [...prev, optimistic]);
            if (thread.direction === 'outgoing') {
                setStatus({ state: 'queued', updatedAt: new Date().toISOString() });
            }
            onMessageSent?.(thread, displayText);
            void refresh(true);
        } catch (e) {
            setNotice(e instanceof Error && e.message ? e.message : tailText(lang, 'Could not send', '发送失败'));
        } finally {
            sendingRef.current = false;
            setSending(false);
        }
    };

    const readOnly = thread.direction === 'incoming';
    const isWorkspace = variant === 'workspace';
    const displayBotName = collabDisplayTitle(thread) || thread.title || thread.botId;
    const botName = thread.title || thread.botId;
    const otherName = thread.direction === 'outgoing'
        ? displayBotName
        : (thread.contact || tailText(lang, 'The other side', '对方'));

    const renderFileChips = (it: BotCollabMessage) => (
        it.files && it.files.length > 0 ? (
            <div className="bot-collab-chat__files" data-testid={`bot-collab-chat-files-${it.id}`}>
                {it.files.map((file, idx) => (
                    api.downloadFile ? (
                        <button
                            key={`${file.name}-${idx}`}
                            type="button"
                            className="bot-collab-chat__file-chip"
                            onClick={() => { void openFile(it, file); }}
                            title={tailText(lang, `Download and open ${file.name}`, `下载并打开 ${file.name}`)}
                        >
                            <IconFile />
                            <span>{file.name}</span>
                            {file.size > 0 ? <small>{formatFileSize(file.size)}</small> : null}
                        </button>
                    ) : (
                        <span key={`${file.name}-${idx}`} className="bot-collab-chat__file-chip">
                            <IconFile />
                            <span>{file.name}</span>
                            {file.size > 0 ? <small>{formatFileSize(file.size)}</small> : null}
                        </span>
                    )
                ))}
            </div>
        ) : null
    );

    const renderWorkspaceMessages = () => {
        let lastDividerTimeMs = 0;
        return items.map((it) => {
            const tsMs = Date.parse(String(it.at || ''));
            const validTs = Number.isFinite(tsMs) && tsMs > 0 ? tsMs : 0;
            const showDivider = validTs > 0 && shouldShowChatTimeDivider(lastDividerTimeMs, validTs);
            if (validTs > 0) lastDividerTimeMs = validTs;
            const divider = showDivider ? (
                <div key={`${it.id}:time`} className="desktop-bot-chat__time-divider" data-testid="bot-collab-time-divider" role="separator">
                    <span>{formatChatTimeDivider(validTs, lang)}</span>
                </div>
            ) : null;
            const fromInviteeBot = readOnly && it.role === 'user';
            const me = !readOnly && it.role === 'user';
            const roleClass = me ? 'user' : 'assistant';
            if (readOnly) {
                const name = fromInviteeBot ? displayBotName : otherName;
                return (
                    <Fragment key={it.id}>
                        {divider}
                        <div className="desktop-bot-chat__entry desktop-bot-chat__entry--assistant desktop-bot-collab-audit-entry" data-testid={`bot-collab-chat-msg-${it.id}`}>
                            <div className="desktop-bot-collab-audit-sender">
                                {fromInviteeBot ? (
                                    <BotAvatar color={botLook.color} shape={botLook.shape} className="desktop-bot-collab-audit-avatar" />
                                ) : (
                                    <BotCollabMemberAvatar id="inviter" name={name} size={20} className="desktop-bot-collab-audit-avatar" />
                                )}
                                <span>{name}</span>
                            </div>
                            <div className="desktop-bot-chat__bubble desktop-bot-chat__bubble--assistant is-plain">
                                {it.content}
                                {renderFileChips(it)}
                            </div>
                        </div>
                    </Fragment>
                );
            }
            return (
                <Fragment key={it.id}>
                    {divider}
                    <div
                        className={`desktop-bot-chat__entry desktop-bot-chat__entry--${roleClass}`}
                        data-message-role={roleClass}
                        data-testid={`bot-collab-chat-msg-${it.id}`}
                    >
                        <div className={`desktop-bot-chat__bubble desktop-bot-chat__bubble--${roleClass} is-plain`}>
                            {it.content}
                            {renderFileChips(it)}
                        </div>
                    </div>
                </Fragment>
            );
        });
    };

    const composerDropHandlers = {
        onDragOver: (e: DragEvent) => { if (api.sendWithFiles && e.dataTransfer?.types?.includes('Files')) e.preventDefault(); },
        onDrop: (e: DragEvent) => {
            if (!api.sendWithFiles) return;
            if (e.dataTransfer?.files?.length) {
                e.preventDefault();
                addFiles(e.dataTransfer.files);
            }
        },
        onPaste: (e: ClipboardEvent) => {
            if (!api.sendWithFiles) return;
            if (e.clipboardData?.files?.length) {
                e.preventDefault();
                addFiles(e.clipboardData.files);
            }
        },
    };

    const attachControl = api.sendWithFiles ? (
        <>
            <input
                ref={fileInputRef}
                type="file"
                multiple
                hidden
                data-testid="bot-collab-chat-file-input"
                onChange={(e) => {
                    addFiles(e.target.files);
                    e.target.value = '';
                }}
            />
            <button
                type="button"
                className={isWorkspace ? 'desktop-bot-materials__attach' : 'btn-secondary bot-collab-chat__attach'}
                data-testid="bot-collab-chat-attach"
                disabled={sending || pendingFiles.length >= COLLAB_MAX_FILES}
                title={tailText(lang, 'Attach files (up to 3, 8MB each)', '添加附件（最多 3 个，单个不超过 8MB）')}
                aria-label={tailText(lang, 'Attach files', '添加附件')}
                onClick={() => fileInputRef.current?.click()}
            >
                <IconPaperclip />
            </button>
        </>
    ) : null;

    return (
        <div className={`${isWorkspace ? 'desktop-bot-collab-chat--workspace ' : ''}bot-room-chat${className ? ` ${className}` : ''}`} data-testid="bot-collab-chat">
            {isWorkspace ? (
                <div className="desktop-bot-chat__log" data-testid="bot-collab-chat-log" ref={logRef}
                    onScroll={(e) => {
                        const el = e.currentTarget;
                        stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
                    }}>
                    <div className="desktop-bot-chat__log-body">
                        {loading && items.length === 0 ? (
                            <p className="desktop-bot-chat__pick">{tailText(lang, 'Loading messages…', '正在读取协作消息…')}</p>
                        ) : loadError && items.length === 0 ? (
                            <p className="desktop-bot-chat__pick" role="alert" data-testid="bot-collab-chat-load-error">{loadError}</p>
                        ) : items.length === 0 ? (
                            <p className="desktop-bot-chat__pick">
                                {readOnly
                                    ? tailText(lang, 'No collaboration records yet. Messages between the inviter and this bot appear here for audit.', '暂无协作记录。对方发起协作指令后，这里仅展示交流历史供审计查看。')
                                    : tailText(lang, 'No messages yet. Send one to start collaborating.', '还没有消息，发一条消息开始协作。')}
                            </p>
                        ) : renderWorkspaceMessages()}
                    </div>
                </div>
            ) : (
            <div className="bot-room-chat__log" data-testid="bot-collab-chat-log" ref={logRef}
                onScroll={(e) => {
                    const el = e.currentTarget;
                    stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
                }}>
                {loading && items.length === 0 ? (
                    <p className="bot-room-chat__log-empty">{tailText(lang, 'Loading messages…', '正在读取协作消息…')}</p>
                ) : loadError && items.length === 0 ? (
                    <p className="bot-room-chat__log-empty" role="alert" data-testid="bot-collab-chat-load-error">{loadError}</p>
                ) : items.length === 0 ? (
                    <p className="bot-room-chat__log-empty">
                        {readOnly
                            ? tailText(lang, 'No collaboration records yet. Messages between the inviter and this bot appear here for audit.', '暂无协作记录。对方发起协作指令后，这里仅展示交流历史供审计查看。')
                            : tailText(lang, 'No messages yet. Send one to start collaborating.', '还没有消息，发一条消息开始协作。')}
                    </p>
                ) : null}
                {items.map((it) => {
                    const fromInviteeBot = readOnly && it.role === 'user';
                    const me = !readOnly && it.role === 'user';
                    const name = readOnly
                        ? (fromInviteeBot ? botName : otherName)
                        : (me ? tailText(lang, 'Me', '我') : otherName);
                    const showBotAvatar = readOnly ? fromInviteeBot : !me;
                    const time = clockText(it.at, lang);
                    return (
                        <div key={it.id} className={`bot-room-chat__msg${me ? ' is-me' : ''}`} data-testid={`bot-collab-chat-msg-${it.id}`}>
                            {showBotAvatar ? (
                                <BotAvatar color={botLook.color} shape={botLook.shape} className="bot-rooms__avatar" />
                            ) : (
                                <BotCollabMemberAvatar id={me ? 'human' : 'inviter'} name={name} />
                            )}
                            <div className="bot-room-chat__bubble">
                                <span className="bot-room-chat__meta">
                                    <strong>{name}</strong>
                                    {time ? <time>{time}</time> : null}
                                </span>
                                <span className="bot-room-chat__text">{it.content}</span>
                                {renderFileChips(it)}
                            </div>
                        </div>
                    );
                })}
            </div>
            )}
            {status && (status.state === 'queued' || status.state === 'running') ? (
                <div className={isWorkspace ? 'desktop-bot-chat__processing desktop-bot-collab-chat__processing' : 'bot-collab-chat__working'} data-testid="bot-collab-chat-working" role="status" aria-live="polite">
                    <BotAvatar color={botLook.color} shape={botLook.shape} className="bot-rooms__avatar" />
                    <span>
                        {(() => {
                            if (thread.direction === 'incoming') {
                                return status.state === 'running'
                                    ? tailText(lang, `Your ${displayBotName} is running ${otherName}'s command…`, `你的 ${displayBotName} 正在执行 ${otherName} 的指令…`)
                                    : tailText(lang, `Command received from ${otherName}, queued for ${displayBotName}…`, `已收到 ${otherName} 的指令，等待 ${displayBotName} 接单…`);
                            }
                            return status.state === 'running'
                                ? tailText(lang, `${displayBotName} is running your command…`, `${displayBotName} 正在执行指令…`)
                                : tailText(lang, `Queued for ${displayBotName}…`, `已发送，等待 ${displayBotName} 接单…`);
                        })()}
                    </span>
                </div>
            ) : null}
            {readOnly ? (
                <div className="bot-collab-chat__readonly" data-testid="bot-collab-chat-readonly" role="note">
                    {tailText(lang, `Read-only audit view: showing collaboration history between ${otherName} and ${botName}.`, `只读审计视图：仅展示 ${otherName} 与 ${botName} 的协作记录。`)}
                </div>
            ) : (
                <>
                    {pendingFiles.length > 0 ? (
                        <div className="bot-collab-chat__pending-files" data-testid="bot-collab-chat-pending-files">
                            {pendingFiles.map((file, idx) => (
                                <span key={`${file.name}-${idx}`} className="bot-collab-chat__pending-chip">
                                    <IconFile />
                                    <span>{file.name}</span>
                                    <button
                                        type="button"
                                        className="bot-collab-chat__pending-remove"
                                        aria-label={tailText(lang, `Remove ${file.name}`, `移除 ${file.name}`)}
                                        onClick={() => removePendingFile(idx)}
                                    >
                                        ×
                                    </button>
                                </span>
                            ))}
                        </div>
                    ) : null}
                    <div
                        className={isWorkspace ? 'desktop-bot-chat__form' : 'bot-room-chat__form'}
                        {...composerDropHandlers}
                    >
                        {attachControl}
                        <textarea ref={inputRef} data-testid="bot-collab-chat-input" rows={isWorkspace ? 1 : 2} maxLength={16000} value={draft}
                            placeholder={isWorkspace
                                ? tailText(lang, `Message ${displayBotName}…`, `给 ${displayBotName} 发消息…`)
                                : tailText(lang, 'Write a collaboration command or message…', '输入协作指令或消息…')}
                            onChange={(e) => { setDraft(e.target.value); autoGrow(); }}
                            onKeyDown={(e) => {
                                if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                                    e.preventDefault();
                                    void send();
                                }
                            }} />
                        <button
                            type="button"
                            className={isWorkspace ? 'desktop-bot-chat__send' : 'btn-primary bot-room-chat__send'}
                            data-testid="bot-collab-chat-send"
                            disabled={sending || (!draft.trim() && pendingFiles.length === 0)}
                            onClick={() => { void send(); }}
                        >
                            {isWorkspace ? tailText(lang, 'Send', '发送') : <><IconSend />{tailText(lang, 'Send', '发送')}</>}
                        </button>
                    </div>
                </>
            )}
            {notice ? <p className="custom-dialog__notice" role="alert">{notice}</p> : null}
        </div>
    );
}

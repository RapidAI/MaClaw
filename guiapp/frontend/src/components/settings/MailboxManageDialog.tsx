import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { intlLocale, localizeText, normalizeLang } from '../../i18n';
import { localizeMailboxServerText } from '../../i18n/mailboxServerText';
import type { MouseEvent as ReactMouseEvent, ReactNode } from 'react';
import { createPortal } from 'react-dom';
import ReactMarkdown, { type Components as MarkdownComponents } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { usePortalThemeAttributes } from '../../hooks/usePortalThemeAttributes';
import { BrowserOpenURL } from '../../../wailsjs/runtime';
import { useDialog } from '../CustomDialog';
import { IconCheck, IconCross, IconPaperclip, IconRefresh } from '../ai/WorkbenchIcons';
import { sanitizeEmailHtml } from '../../utils/emailHtml';
import {
    MailboxBrowseDelete,
    MailboxBrowseMarkRead,
    MailboxBrowseMessages,
    MailboxBrowseRead,
    MailboxBrowseStart,
} from '../../../wailsjs/go/main/App';

// Chunk limits per server call. Keep in sync with mailbox.DeleteUIDCap and
// mailbox.OrganizeMaxUIDs on the Go side; the batch bar splits larger
// selections into sequential calls.
const DELETE_CHUNK = 100;
const MARK_CHUNK = 200;
// The list is a window of the newest messages, not the whole folder.
// Keep in sync with the limit passed to MailboxBrowseStart.
// A page shorter than this is the rest of the folder.
export const MESSAGE_PAGE = 30;

const MAILBOX_SAFE_HREF_RE = /^(https?:\/\/|mailto:|tel:)/i;
const MAILBOX_REMARK_PLUGINS = [remarkGfm];
const MAILBOX_MARKDOWN_COMPONENTS: MarkdownComponents = {
    a: ({ href, children }) => {
        const safeHref = typeof href === 'string' && MAILBOX_SAFE_HREF_RE.test(href) ? href : '';
        if (!safeHref) return <span>{children}</span>;
        return (
            <a
                href={safeHref}
                onClick={event => { event.preventDefault(); BrowserOpenURL(safeHref); }}
            >{children}</a>
        );
    },
    // Remote images stay unloaded from markdown too.
    img: ({ alt }) => (alt ? <span className="mailbox-md__img-alt">[{alt}]</span> : null),
};

function chunkUIDs(uids: number[], size: number): number[][] {
    const out: number[][] = [];
    for (let i = 0; i < uids.length; i += size) {
        out.push(uids.slice(i, i + size));
    }
    return out;
}

function seenKey(folder: string, uid: number) {
    return `${folder}\0${uid}`;
}

// A browse delete may carry the next page from the same IMAP login.
// No `messages` field means this call listed nothing, so the caller refills.
// An empty array is a real empty folder. `list_error` means the delete
// finished and only the page read failed. `not_deleted` is the number of
// requested messages the server still had after the delete was verified, and
// `not_deleted_uids` names them; absent means the backend did not verify.
function pageFromDelete(result: unknown): {
    messages?: MessageRow[];
    listError?: string;
    notDeleted?: number;
    notDeletedUIDs?: number[];
} | undefined {
    if (!result || typeof result !== 'object') return undefined;
    const row = result as { messages?: unknown; list_error?: unknown; not_deleted?: unknown; not_deleted_uids?: unknown };
    const notDeleted = typeof row.not_deleted === 'number' && Number.isFinite(row.not_deleted)
        ? Math.max(0, Math.trunc(row.not_deleted))
        : undefined;
    const notDeletedUIDs = Array.isArray(row.not_deleted_uids)
        ? (row.not_deleted_uids as unknown[]).filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
        : undefined;
    if (Array.isArray(row.messages)) return { messages: row.messages as MessageRow[], notDeleted, notDeletedUIDs };
    if (typeof row.list_error === 'string' && row.list_error.trim()) return { listError: row.list_error, notDeleted, notDeletedUIDs };
    if (notDeleted !== undefined) return { notDeleted, notDeletedUIDs };
    return undefined;
}

type FolderRow = { name: string; special?: string };
type MessageRow = {
    uid: number;
    from?: string;
    to?: string;
    subject?: string;
    date?: string;
    seen?: boolean;
    has_attachment?: boolean;
};
type MessageView = MessageRow & { body?: string; html?: string; truncated?: boolean; attachments?: string[] };
// What one browse delete verified: the page it read, how many requested
// messages the server still has (0 = all gone), and which uids those are.
// A missing count means the backend did not verify the outcome.
type DeleteOutcome = {
    page?: { messages?: MessageRow[]; listError?: string; notDeleted?: number; notDeletedUIDs?: number[] };
    unremoved?: number;
    kept?: number[];
};
type StartPage = {
    folders?: FolderRow[];
    box?: string;
    messages?: MessageRow[];
    unseen?: Record<string, number>;
    // Total message count per folder. This is the folder size the dialog
    // shows; `unseen` is only the unread part of it.
    counts?: Record<string, number>;
    error?: string;
    // Present once browse has resolved trash. Empty means there is no trash
    // folder, so every delete in this account is permanent.
    trash_box?: string;
};

function textFor(lang: string, en: string, hans: string, hant: string) {
    return localizeText(lang, en, hans, hant);
}

function errText(lang: string, err: unknown) {
    const raw = err && typeof err === 'object' && 'message' in err && typeof (err as { message: unknown }).message === 'string'
        ? (err as { message: string }).message
        : String(err || '');
    return localizeMailboxServerText(lang, raw);
}

/* ------------------------------------------------------------------ */
/* SVG icons (24×24 stroke, matching WorkbenchIcons conventions)       */
/* ------------------------------------------------------------------ */

type IconProps = { size?: number; className?: string };

function mailSvg({ size = 16, className, children }: IconProps & { children: ReactNode }) {
    return (
        <svg
            width={size}
            height={size}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth={1.65}
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            focusable="false"
            className={className}
            style={{ display: 'block', flexShrink: 0 }}
        >
            {children}
        </svg>
    );
}

const IconInbox = (p: IconProps) => mailSvg({ ...p, children: (
    <><polyline points="22 12 16 12 14 15 10 15 8 12 2 12" /><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z" /></>
) });

const IconSend = (p: IconProps) => mailSvg({ ...p, children: (
    <><line x1="22" y1="2" x2="11" y2="13" /><polygon points="22 2 15 22 11 13 2 9 22 2" /></>
) });

const IconDraft = (p: IconProps) => mailSvg({ ...p, children: (
    <><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" /><polyline points="14 2 14 8 20 8" /><line x1="16" y1="13" x2="8" y2="13" /><line x1="16" y1="17" x2="8" y2="17" /></>
) });

const IconJunk = (p: IconProps) => mailSvg({ ...p, children: (
    <><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" /><line x1="12" y1="8" x2="12" y2="12" /><line x1="12" y1="16" x2="12.01" y2="16" /></>
) });

const IconTrash = (p: IconProps) => mailSvg({ ...p, children: (
    <><polyline points="3 6 5 6 21 6" /><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" /></>
) });

const IconArchive = (p: IconProps) => mailSvg({ ...p, children: (
    <><polyline points="21 8 21 21 3 21 3 8" /><rect x="1" y="3" width="22" height="5" /><line x1="10" y1="12" x2="14" y2="12" /></>
) });

const IconLayers = (p: IconProps) => mailSvg({ ...p, children: (
    <><polygon points="12 2 2 7 12 12 22 7 12 2" /><polyline points="2 17 12 22 22 17" /><polyline points="2 12 12 17 22 12" /></>
) });

const IconMailRead = (p: IconProps) => mailSvg({ ...p, children: (
    <><path d="M4 4h16c1.1 0 2 .9 2 2v12c0 1.1-.9 2-2 2H4c-1.1 0-2-.9-2-2V6c0-1.1.9-2 2-2z" /><polyline points="22,6 12,13 2,6" /></>
) });

const IconMailUnread = (p: IconProps) => mailSvg({ ...p, children: (
    <><path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24" /><line x1="1" y1="1" x2="23" y2="23" /></>
) });

const FOLDER_ICONS: Record<string, (p: IconProps) => ReactNode> = {
    inbox: IconInbox,
    drafts: IconDraft,
    sent: IconSend,
    junk: IconJunk,
    trash: IconTrash,
    archive: IconArchive,
    all: IconLayers,
};

function FolderGlyph({ special }: { special?: string }) {
    const Glyph = (special && FOLDER_ICONS[special]) || IconInbox;
    return <Glyph size={15} className="mailbox-manage__folder-glyph" />;
}

/* ------------------------------------------------------------------ */
/* Formatting helpers                                                  */
/* ------------------------------------------------------------------ */

// Mail lists read best compact: time only for today, month/day this year,
// full date once another year is involved. locale is intlLocale(lang) so the
// month follows the UI language.
const MAIL_TIME_FORMATTERS = new Map<string, Intl.DateTimeFormat>();
const MAIL_MONTH_DAY_FORMATTERS = new Map<string, Intl.DateTimeFormat>();
const MAIL_YEAR_DATE_FORMATTERS = new Map<string, Intl.DateTimeFormat>();
const MAIL_FULL_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

function getMailFormatter(
    cache: Map<string, Intl.DateTimeFormat>,
    locale: string,
    options: Intl.DateTimeFormatOptions,
): Intl.DateTimeFormat {
    let formatter = cache.get(locale);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(locale, options);
        cache.set(locale, formatter);
    }
    return formatter;
}

function formatWhen(raw: string | undefined, locale: string) {
    const value = raw?.trim() || '';
    if (!value) return '';
    const parsed = Date.parse(value);
    if (Number.isNaN(parsed)) return value;
    const date = new Date(parsed);
    const now = new Date();
    const time = getMailFormatter(MAIL_TIME_FORMATTERS, locale, { hour: '2-digit', minute: '2-digit' }).format(date);
    if (
        date.getFullYear() === now.getFullYear()
        && date.getMonth() === now.getMonth()
        && date.getDate() === now.getDate()
    ) {
        return time;
    }
    if (date.getFullYear() !== now.getFullYear()) {
        return getMailFormatter(MAIL_YEAR_DATE_FORMATTERS, locale, { month: 'short', day: 'numeric', year: 'numeric' }).format(date);
    }
    const monthDay = getMailFormatter(MAIL_MONTH_DAY_FORMATTERS, locale, { month: 'short', day: 'numeric' }).format(date);
    return `${monthDay} ${time}`;
}

// The reading pane is where mail gets quoted, filed and replied to, so its
// header needs the full precise date — no year-dropping shortcuts here.
function formatWhenFull(raw: string | undefined, locale: string) {
    const value = raw?.trim() || '';
    if (!value) return '';
    const parsed = Date.parse(value);
    if (Number.isNaN(parsed)) return value;
    return getMailFormatter(MAIL_FULL_FORMATTERS, locale, {
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
    }).format(new Date(parsed));
}

// Prefer the display name in `"Name" <addr>` forms; plain addresses pass through.
function shortFrom(raw?: string) {
    const value = raw?.trim() || '';
    if (!value) return '';
    const named = /^"?([^"]+?)"?\s*<[^>]*>$/.exec(value);
    if (named?.[1]?.trim()) return named[1].trim();
    return value;
}

/** The bare address inside `"Name" <addr>`; empty when the input is only a name. */
function fromAddress(raw?: string) {
    const match = /<([^>]+)>/.exec(raw?.trim() || '');
    return match?.[1]?.trim() || '';
}

// A sender avatar chip: the first grapheme of the display name on a stable hue.
function senderHue(raw?: string) {
    let hash = 0;
    const key = raw || '';
    for (let i = 0; i < key.length; i++) hash = (hash * 31 + key.charCodeAt(i)) % 360;
    return hash;
}

function folderLabel(lang: string, t: (en: string, hans: string, hant: string) => string, folder: FolderRow) {
    // "Archive" is already the verb Архивлах. The folder name needs the noun.
    const archive = normalizeLang(lang) === 'mn'
        ? t('Mail archive', '归档', '封存')
        : t('Archive', '归档', '封存');
    const role = ({
        inbox: t('Inbox', '收件箱', '收件匣'),
        drafts: t('Drafts', '草稿', '草稿'),
        sent: t('Sent', '已发送', '已傳送'),
        junk: t('Junk', '垃圾邮件', '垃圾郵件'),
        trash: t('Trash', '已删除', '已刪除'),
        archive,
        all: t('All mail', '全部邮件', '全部郵件'),
    } as Record<string, string>)[folder.special || ''];
    return role || folder.name;
}

// Plain text reads as Markdown only when it carries Markdown shapes. A
// marker-free note stays pre-wrapped text: collapsing its single newlines
// into spaces would scramble a plain-text letter.
const MARKDOWN_HINT = /(^|\n)[ ]{0,3}(?:#{1,6}\s|[-*+]\s|\d+[.)]\s|>\s|```)|\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|(^\|\S.+\|$)/m;

function looksLikeMarkdown(text: string): boolean {
    return MARKDOWN_HINT.test(text || '');
}

/* ------------------------------------------------------------------ */
/* The dialog                                                          */
/* ------------------------------------------------------------------ */

export function MailboxManageDialog({
    lang,
    account,
    onClose,
}: {
    lang: string;
    account: { id: string; name: string; address: string };
    onClose: () => void;
}) {
    const t = (en: string, hans: string, hant: string) => textFor(lang, en, hans, hant);
    const locale = intlLocale(lang);
    const { showConfirm } = useDialog();
    const portalThemeAttributes = usePortalThemeAttributes();
    const closeRef = useRef<HTMLButtonElement>(null);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const folderGen = useRef(0);
    const messageGen = useRef(0);
    const readGen = useRef(0);
    // Set synchronously for the whole delete, including the gap before React
    // re-renders `batchBusy` / `actionUid`. Folder switches and opens check it.
    const busyRef = useRef(false);
    const messagesRef = useRef<MessageRow[]>([]);
    const readingRef = useRef<MessageView | null>(null);
    const selectedUidRef = useRef<number | null>(null);
    // True when the last server page was full, so older mail may exist.
    // A failed reload must not clear it: the next delete still has to refill.
    const pageFullRef = useRef(false);
    // Uids removed during this dialog session, keyed with the folder. A mark
    // that lands after the delete must not touch the unread badge again.
    const removedKeysRef = useRef(new Set<string>());
    // Seen flips that have not necessarily rendered yet. finishDelete reads
    // this so an in-flight mark-read is not counted a second time.
    const seenFlipRef = useRef(new Map<string, boolean>());
    const [folders, setFolders] = useState<FolderRow[]>([]);
    const [box, setBox] = useState('');
    const [unseen, setUnseen] = useState<Record<string, number>>({});
    // Total messages per folder, from STATUS MESSAGES. The badge next to a
    // folder is its size; unread is only the tooltip detail.
    const [counts, setCounts] = useState<Record<string, number>>({});
    const [messages, setMessages] = useState<MessageRow[]>([]);
    const [reading, setReading] = useState<MessageView | null>(null);
    const [selectedUid, setSelectedUid] = useState<number | null>(null);
    const [error, setError] = useState('');
    const [loading, setLoading] = useState<'folders' | 'messages' | 'read' | ''>('folders');
    const [startNonce, setStartNonce] = useState(0);
    const [actionUid, setActionUid] = useState<number | null>(null);
    const [batchBusy, setBatchBusy] = useState(false);
    // What the running batch is doing. Marking mail is quick; deleting a
    // batch needs one command per message on some servers, so the bar must
    // say it is working instead of just disabling the buttons.
    const [batchAction, setBatchAction] = useState<'' | 'delete'>('');
    // Selected message uids of the current folder. Cleared when the folder or
    // the account changes; intersected with the fresh list on refresh.
    const [selection, setSelection] = useState<Set<number>>(new Set());
    // How many messages the last batch delete really removed. The folder list
    // is a window that refills right away, so without this number a delete
    // that worked looks like nothing happened.
    const [lastDeleteCount, setLastDeleteCount] = useState(0);
    // Rendering controls. `plainView` flips the reading pane between the
    // sanitized HTML and the plain text; `showRemote` re-renders with remote
    // pictures after the user asks for them.
    const [plainView, setPlainView] = useState(false);
    const [showRemote, setShowRemote] = useState(false);
    // null until browse says whether this account has a trash folder.
    const [trashBox, setTrashBox] = useState<string | null>(null);
    messagesRef.current = messages;
    readingRef.current = reading;
    selectedUidRef.current = selectedUid;
    const listBusy = batchBusy || actionUid !== null;

    useEffect(() => {
        // The dialog is opened from the settings page's manage button. Return
        // keyboard focus there instead of dropping it on <body> after close.
        const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        closeRef.current?.focus();
        const onKey = (event: KeyboardEvent) => {
            if (event.key === 'Escape') onCloseRef.current();
        };
        window.addEventListener('keydown', onKey);
        return () => {
            window.removeEventListener('keydown', onKey);
            if (previousFocus?.isConnected) previousFocus.focus();
        };
    }, []);

    useEffect(() => {
        const mine = ++folderGen.current;
        messageGen.current += 1;
        readGen.current += 1;
        setError('');
        setLoading('folders');
        setReading(null);
        setSelectedUid(null);
        setFolders([]);
        setMessages([]);
        setUnseen({});
        setCounts({});
        setSelection(new Set());
        setLastDeleteCount(0);
        pageFullRef.current = false;
        removedKeysRef.current = new Set();
        seenFlipRef.current = new Map();
        setTrashBox(null);
        void MailboxBrowseStart(account.id).then(page => {
            if (mine !== folderGen.current) return;
            const start = (page || {}) as StartPage;
            const rows = Array.isArray(start.folders) ? start.folders : [];
            const listed = Array.isArray(start.messages) ? start.messages : [];
            setFolders(rows);
            setBox(start.box || '');
            setMessages(listed);
            pageFullRef.current = listed.length >= MESSAGE_PAGE;
            setTrashBox(typeof start.trash_box === 'string' ? start.trash_box : null);
            setUnseen(start.unseen && typeof start.unseen === 'object' ? start.unseen : {});
            setCounts(start.counts && typeof start.counts === 'object' ? start.counts : {});
            setError(start.error || '');
            setLoading('');
        }).catch((err: unknown) => {
            if (mine !== folderGen.current) return;
            setError(errText(lang, err));
            setLoading('');
        });
        return () => {
            folderGen.current += 1;
        };
    }, [account.id, startNonce]);

    // Unread is only a detail of the folder-size badge now (its tooltip), and
    // a folder the server reported as fully read has no entry yet. A move can
    // add unread mail to the trash, so a positive delta may create the entry.
    const adjustUnseen = useCallback((folder: string, delta: number) => {
        if (!folder || delta === 0) return;
        setUnseen(prev => {
            const current = prev[folder];
            const next = Math.max(0, (current ?? 0) + delta);
            if (next === current || (current === undefined && next === 0)) return prev;
            return { ...prev, [folder]: next };
        });
    }, []);

    // Keep the folder-size badge honest after a delete. A move takes the same
    // messages out of this folder and puts them in the trash.
    const adjustCount = useCallback((folder: string, delta: number) => {
        if (!folder || delta === 0) return;
        setCounts(prev => {
            const current = prev[folder];
            if (current === undefined) return prev;
            const next = Math.max(0, current + delta);
            if (next === current) return prev;
            return { ...prev, [folder]: next };
        });
    }, []);

    // A server page is the seen state. Drop local flips for those uids so a
    // later delete does not trust a mark that the server has since replaced.
    // A uid the server still lists is not removed, so mark-read must work on it.
    const noteServerRows = (folder: string, rows: MessageRow[]) => {
        for (const row of rows) {
            const key = seenKey(folder, row.uid);
            seenFlipRef.current.delete(key);
            removedKeysRef.current.delete(key);
        }
    };

    const acceptServerPage = (folder: string, fresh: MessageRow[]) => {
        // Keep a mark that has not finished. The page was read on the delete
        // connection and still has the old flag; wiping it makes the row jump
        // back to unread and blocks the rollback if that mark then fails.
        const merged = fresh.map(row => {
            const key = seenKey(folder, row.uid);
            removedKeysRef.current.delete(key);
            const flipped = seenFlipRef.current.get(key);
            if (flipped === undefined || flipped === Boolean(row.seen)) return row;
            return { ...row, seen: flipped };
        });
        const freshUids = new Set(merged.map(row => row.uid));
        setMessages(merged);
        setReading(prev => {
            if (!prev) return prev;
            const match = merged.find(row => row.uid === prev.uid);
            if (!match || Boolean(match.seen) === Boolean(prev.seen)) return prev;
            return { ...prev, seen: Boolean(match.seen) };
        });
        pageFullRef.current = merged.length >= MESSAGE_PAGE;
        setSelection(prev => {
            let changed = false;
            const next = new Set<number>();
            for (const uid of prev) {
                if (freshUids.has(uid)) next.add(uid);
                else changed = true;
            }
            return changed ? next : prev;
        });
    };

    const selectFolder = (name: string) => {
        // Rapid switches stay safe: every bump of messageGen retires the
        // previous folder's in-flight response, so no loading guard is needed.
        // A delete in flight keeps this folder; its own reload fills the page.
        if (busyRef.current) return;
        if (name === box && !error) return;
        readGen.current += 1;
        const mine = ++messageGen.current;
        setBox(name);
        setError('');
        setLoading('messages');
        setReading(null);
        setSelectedUid(null);
        setPlainView(false);
        setShowRemote(false);
        setSelection(new Set());
        setLastDeleteCount(0);
        setMessages([]);
        pageFullRef.current = false;
        void MailboxBrowseMessages(account.id, name, MESSAGE_PAGE).then(list => {
            if (mine !== messageGen.current) return;
            const listed = Array.isArray(list) ? list as MessageRow[] : [];
            setMessages(listed);
            noteServerRows(name, listed);
            pageFullRef.current = listed.length >= MESSAGE_PAGE;
            setLoading('');
        }).catch((err: unknown) => {
            if (mine !== messageGen.current) return;
            setMessages([]);
            setError(errText(lang, err));
            setLoading('');
        });
    };

    // Mark one message read or unread and keep the list, badge and reading
    // pane honest. The optimistic flip lands first; the server call just
    // decides whether it stays. An automatic mark (from opening a mail) fails
    // silently — POP3 mailboxes have no server-side seen flag at all, and a
    // transient IMAP failure resyncs on the next reload — while a manual
    // toggle reports the rollback.
    const applySeen = async (uid: number, seen: boolean, silent = false) => {
        const folder = box;
        const key = seenKey(folder, uid);
        // Deleted while this mark was still starting. The badge already
        // counted the removal from the row that was on screen.
        if (removedKeysRef.current.has(key)) return;
        const flipped = seenFlipRef.current.get(key);
        const wasSeen = flipped !== undefined
            ? flipped
            : messagesRef.current.find(m => m.uid === uid)?.seen ?? (readingRef.current?.uid === uid ? readingRef.current.seen : undefined);
        if (folder && wasSeen === !seen) {
            seenFlipRef.current.set(key, seen);
            setMessages(prev => prev.map(m => (m.uid === uid ? { ...m, seen } : m)));
            setReading(prev => (prev && prev.uid === uid ? { ...prev, seen } : prev));
            adjustUnseen(folder, seen ? -1 : 1);
        }
        try {
            await MailboxBrowseMarkRead(account.id, folder, [uid], seen);
        } catch {
            if (removedKeysRef.current.has(key) || seenFlipRef.current.get(key) !== seen) return;
            seenFlipRef.current.set(key, !seen);
            setMessages(prev => prev.map(m => (m.uid === uid ? { ...m, seen: !seen } : m)));
            setReading(prev => (prev && prev.uid === uid ? { ...prev, seen: !seen } : prev));
            adjustUnseen(folder, seen ? 1 : -1);
            if (!silent) {
                setError(t('Could not reach the server; the change was rolled back.', '无法连接服务器，本次修改已回退。', '無法連接伺服器，本次修改已回退。'));
            }
        }
    };

    const openMessage = (uid: number) => {
        if (busyRef.current) return;
        const mine = ++readGen.current;
        setError('');
        setSelectedUid(uid);
        setReading(null);
        setPlainView(false);
        setShowRemote(false);
        setLoading('read');
        void MailboxBrowseRead(account.id, box, uid).then(view => {
            if (mine !== readGen.current) return;
            const next = view as MessageView;
            setReading(next);
            setLoading('');
            // Reading a message marks it read, like every mainstream client.
            if (!next.seen) void applySeen(uid, true, true);
        }).catch((err: unknown) => {
            if (mine !== readGen.current) return;
            setError(errText(lang, err));
            setLoading('');
        });
    };

    const toggleSeen = async (message: MessageRow) => {
        if (actionUid !== null || batchBusy || busyRef.current) return;
        setActionUid(message.uid);
        try {
            await applySeen(message.uid, !message.seen);
        } finally {
            setActionUid(null);
        }
    };

    /* -------------------------------------------------------------- */
    /* Multi-select and batch operations                                */
    /* -------------------------------------------------------------- */

    const toggleSelect = (uid: number) => {
        if (busyRef.current) return;
        setLastDeleteCount(0);
        setSelection(prev => {
            const next = new Set(prev);
            if (next.has(uid)) next.delete(uid);
            else next.add(uid);
            return next;
        });
    };

    const allSelected = messages.length > 0 && messages.every(m => selection.has(m.uid));

    const toggleSelectAll = () => {
        if (busyRef.current) return;
        setLastDeleteCount(0);
        setSelection(allSelected ? new Set() : new Set(messages.map(m => m.uid)));
    };

    // The list is only the newest MESSAGE_PAGE rows. Dropping deleted rows
    // locally leaves a hole, and deleting the whole page looks like an empty
    // folder even when older mail is still there. Reload that window so the
    // next messages are ready for another pass. `showLoading` is only for the
    // empty page; a partial delete keeps the remaining rows quiet.
    const refillMessages = async (folder: string, showLoading: boolean) => {
        const mine = ++messageGen.current;
        const foldersSnap = folderGen.current;
        if (showLoading) setLoading('messages');
        try {
            const list = await MailboxBrowseMessages(account.id, folder, MESSAGE_PAGE);
            if (mine !== messageGen.current || foldersSnap !== folderGen.current) return;
            const fresh = Array.isArray(list) ? list as MessageRow[] : [];
            acceptServerPage(folder, fresh);
        } catch (err) {
            if (mine !== messageGen.current || foldersSnap !== folderGen.current) return;
            throw err;
        } finally {
            if (showLoading && mine === messageGen.current && foldersSnap === folderGen.current) {
                setLoading(current => (current === 'messages' ? '' : current));
            }
        }
    };

    // Apply a successful delete to the list that is on screen now, then refill
    // it. Uses the refs because a read can finish while the IMAP delete is in
    // flight; the closure captured at click time would clear the wrong pane.
    const finishDelete = async (
        folder: string,
        generation: number,
        foldersSnap: number,
        removed: number[],
        outcome?: DeleteOutcome,
    ) => {
        if (removed.length === 0) return;
        if (messageGen.current !== generation || folderGen.current !== foldersSnap) return;
        const gone = new Set(removed);
        // Captured before an optimistic hide. The hide re-renders and would
        // otherwise make the badge loop see an empty list.
        const listedNow = messagesRef.current;
        const attached = outcome?.page;
        const unremoved = outcome?.unremoved;
        // The server confirmed every requested message is gone. A page that
        // still lists one is then a stale view, not mail: it must not bring
        // the row back or keep it selected.
        const verifiedGone = attached !== undefined && unremoved === 0;
        // UIDs the backend verified as still on the server. They stay on the
        // list even when the page read that followed the delete failed. A
        // verified-gone result wins over any stale uid list.
        const kept = new Set(verifiedGone ? [] : [...(outcome?.kept ?? []), ...(attached?.notDeletedUIDs ?? [])]);
        // An older backend does not report `not_deleted`. Keep the previous
        // heuristic for that case: a full page that repeats the selection is
        // a stale window, so relist it once.
        const unverified = attached !== undefined && unremoved === undefined;
        // A same-login page can still list a uid we just asked to delete.
        // That row is not gone: keep its in-flight mark and the open pane.
        let pageRows = attached?.messages;
        // Selecting a whole page and deleting it often gets that same page
        // back: the list was read before the expunge was visible. When the
        // backend verified the removal, relist instead of painting those
        // ghosts. A server that really kept some messages reports them in
        // `not_deleted`, and then the page is the truth and is kept.
        const stalePage = !!pageRows
            && pageRows.some(row => gone.has(row.uid))
            && (verifiedGone || (unverified && pageRows.length >= MESSAGE_PAGE));
        if (stalePage) {
            const snapshot = listedNow;
            const remain = snapshot.reduce((count, row) => count + (gone.has(row.uid) ? 0 : 1), 0);
            const showLoading = remain === 0;
            const mine = ++messageGen.current;
            if (showLoading) {
                setMessages(snapshot.filter(row => !gone.has(row.uid)));
                setLoading('messages');
            }
            try {
                const list = await MailboxBrowseMessages(account.id, folder, MESSAGE_PAGE);
                if (mine !== messageGen.current || foldersSnap !== folderGen.current) return;
                pageRows = Array.isArray(list) ? list as MessageRow[] : [];
            } catch (err) {
                if (mine !== messageGen.current || foldersSnap !== folderGen.current) return;
                if (showLoading) setMessages(snapshot);
                throw err;
            } finally {
                if (showLoading && mine === messageGen.current && foldersSnap === folderGen.current) {
                    setLoading(current => (current === 'messages' ? '' : current));
                }
            }
        }
        const pageUids = pageRows ? new Set(pageRows.map(row => row.uid)) : null;
        const serverSeen = new Map<number, boolean>();
        if (pageRows) {
            for (const row of pageRows) serverSeen.set(row.uid, Boolean(row.seen));
        }
        const stillListed = (uid: number) => kept.has(uid) || (!verifiedGone && (pageUids?.has(uid) ?? false));
        let delta = 0;
        let remain = 0;
        // Unread messages that really left this folder. A move carries them
        // into the trash; its unread detail has to follow.
        let unreadLeft = 0;
        for (const row of listedNow) {
            if (!gone.has(row.uid)) {
                remain += 1;
                continue;
            }
            const flipped = seenFlipRef.current.get(seenKey(folder, row.uid));
            const localSeen = flipped !== undefined ? flipped : Boolean(row.seen);
            if (stillListed(row.uid)) {
                // A kept message the page did not list has no server seen
                // state to compare; leave the badge alone.
                if (!serverSeen.has(row.uid)) continue;
                const shownSeen = flipped !== undefined ? flipped : serverSeen.get(row.uid) === true;
                if (localSeen !== shownSeen) delta += shownSeen ? -1 : 1;
                continue;
            }
            if (!localSeen) {
                delta -= 1;
                unreadLeft += 1;
            }
        }
        for (const uid of removed) {
            if (stillListed(uid)) continue;
            const key = seenKey(folder, uid);
            removedKeysRef.current.add(key);
            seenFlipRef.current.delete(key);
        }
        if (delta !== 0) adjustUnseen(folder, delta);
        // Folder size: the messages that really left this folder. A delete
        // outside the trash moves them into the trash, which grows by the same
        // count. `unremoved` is absent only for an older backend that never
        // verified, and then the whole request counts as removed.
        const left = unremoved === undefined ? removed.length : Math.max(0, removed.length - unremoved);
        if (left > 0) {
            adjustCount(folder, -left);
            const permanent = trashBox !== null && (trashBox === '' || trashBox === folder);
            if (!permanent && trashBox) {
                adjustCount(trashBox, left);
                if (unreadLeft > 0) adjustUnseen(trashBox, unreadLeft);
            }
        }
        const vanished = (uid: number) => gone.has(uid) && !stillListed(uid);
        setMessages(prev => prev.filter(row => !vanished(row.uid)));
        setSelection(prev => {
            let changed = false;
            const next = new Set<number>();
            for (const uid of prev) {
                if (vanished(uid)) changed = true;
                else next.add(uid);
            }
            return changed ? next : prev;
        });
        setReading(prev => (prev && vanished(prev.uid) ? null : prev));
        if (selectedUidRef.current !== null && vanished(selectedUidRef.current)) {
            // Also drops a read that has not landed yet.
            readGen.current += 1;
            setSelectedUid(null);
            setLoading(current => (current === 'read' ? '' : current));
        }
        // The delete call already read the next page on the same login.
        // A page that still listed the deleted uids was relisted above. When
        // the backend verified every uid gone, drop any such row the server
        // still shows: that is a stale read, not a message.
        if (pageRows) {
            const painted = verifiedGone ? pageRows.filter(row => !gone.has(row.uid)) : pageRows;
            // A message the server verified as kept stays on screen even when
            // the new page window has moved past it. It was on the previous
            // window, so it is newer than every row of the new page.
            const onPage = new Set(painted.map(row => row.uid));
            const survivors = !verifiedGone && kept.size > 0
                ? listedNow.filter(row => kept.has(row.uid) && !onPage.has(row.uid))
                : [];
            acceptServerPage(folder, survivors.length > 0 ? [...survivors, ...painted] : painted);
            return;
        }
        // The delete landed and only the page read failed. Keep pageFullRef
        // so the next delete still refills, and do not pretend the folder is empty.
        if (attached?.listError) {
            throw new Error(attached.listError);
        }
        // A short page is the whole folder, so the rows already removed are
        // the truth and another login would only repeat them. A full page,
        // or a full page whose reload failed earlier, can still hide older mail.
        if (pageFullRef.current) {
            await refillMessages(folder, remain === 0);
        }
    };

    // Trash was resolved by browse. An empty name means this account has no
    // trash folder, so every delete expunges. Inside the trash folder the
    // same expunge happens. Until browse says, keep the move wording.
    const deletesPermanently = trashBox !== null && (trashBox === '' || trashBox === box);

    const deleteConfirmText = (count: number, subject?: string) => {
        if (subject) {
            if (deletesPermanently) {
                return t(
                    `Permanently delete “${subject}”? This cannot be undone.`,
                    `彻底删除「${subject}」？此操作无法恢复。`,
                    `徹底刪除「${subject}」？此操作無法復原。`,
                );
            }
            return t(
                `Move “${subject}” to the trash folder?`,
                `将「${subject}」移到已删除文件夹？`,
                `將「${subject}」移到已刪除資料夾？`,
            );
        }
        if (deletesPermanently) {
            return t(
                `Permanently delete ${count} selected message(s)? This cannot be undone.`,
                `彻底删除选中的 ${count} 封邮件？此操作无法恢复。`,
                `徹底刪除選中的 ${count} 封郵件？此操作無法復原。`,
            );
        }
        return t(
            `Move ${count} selected message(s) to the trash folder?`,
            `将选中的 ${count} 封邮件移到已删除文件夹？`,
            `將選中的 ${count} 封郵件移到已刪除資料夾？`,
        );
    };

    // Batch delete moves every selected message to the trash in chunks of
    // DELETE_CHUNK. Chunks apply sequentially; the first failure stops the
    // run and the already-moved part stays deleted (reported, not rolled back).
    const deleteSelected = async () => {
        if (batchBusy || busyRef.current) return;
        const folder = box;
        const generation = messageGen.current;
        const foldersSnap = folderGen.current;
        const rows = messages.filter(m => selection.has(m.uid));
        if (rows.length === 0) return;
        const confirmed = await showConfirm(
            deleteConfirmText(rows.length),
            t('Delete mail', '删除邮件', '刪除郵件'),
            { confirmVariant: 'danger' },
        );
        if (!confirmed) return;
        busyRef.current = true;
        setBatchBusy(true);
        setBatchAction('delete');
        setError('');
        try {
            const done: number[] = [];
            let failure: unknown = null;
            // Only the last successful call's page is the folder after every
            // chunk that landed. A later call with no page drops it so the
            // refill below sees the server, not a page from an earlier chunk.
            let attached: DeleteOutcome['page'];
            // Verified count and uids of requested messages the server kept.
            // undefined once any chunk did not verify the outcome.
            let unremoved: number | undefined = 0;
            const kept: number[] = [];
            for (const part of chunkUIDs(rows.map(m => m.uid), DELETE_CHUNK)) {
                try {
                    const result = await MailboxBrowseDelete(account.id, folder, part);
                    done.push(...part);
                    attached = pageFromDelete(result);
                    if (attached?.notDeleted === undefined || unremoved === undefined) unremoved = undefined;
                    else unremoved += attached.notDeleted;
                    if (attached?.notDeletedUIDs) kept.push(...attached.notDeletedUIDs);
                } catch (err: unknown) {
                    failure = err;
                    break;
                }
            }
            let refillError: unknown = null;
            try {
                await finishDelete(folder, generation, foldersSnap, done, { page: attached, unremoved, kept });
            } catch (err: unknown) {
                refillError = err;
            }
            // The list refills from the server, so report the verified number
            // that really left the folder. An older backend cannot verify;
            // for it, keep the previous "all requested" meaning.
            const removedCount = unremoved === undefined
                ? done.length
                : Math.max(0, done.length - unremoved);
            setLastDeleteCount(removedCount);
            if (failure) {
                setError(errText(lang, failure) + (done.length > 0
                    ? t(' Some messages were deleted.', '（前面的邮件已删除，后面的没有执行。）', '（前面的郵件已刪除，後面的沒有執行。）')
                    : ''));
            } else if (refillError) {
                setError(errText(lang, refillError));
            } else if (unremoved !== undefined && unremoved > 0) {
                setError(t(
                    `${unremoved} of the selected messages could not be deleted and stay in the list.`,
                    `选中的邮件里有 ${unremoved} 封未能删除，仍保留在列表里。`,
                    `選中的郵件裡有 ${unremoved} 封未能刪除，仍保留在列表裡。`,
                ));
            }
        } finally {
            busyRef.current = false;
            setBatchBusy(false);
            setBatchAction('');
        }
    };

    // Batch read/unread flips the rows first and lets the server calls keep
    // them. Failed chunks roll back their own uids, so the pane stays honest.
    const markSelected = async (seen: boolean) => {
        if (batchBusy || busyRef.current) return;
        const targets = messages.filter(m => selection.has(m.uid) && Boolean(m.seen) !== seen);
        if (targets.length === 0) return;
        setBatchBusy(true);
        setError('');
        const affected = targets.map(m => m.uid);
        setMessages(prev => prev.map(m => (affected.includes(m.uid) ? { ...m, seen } : m)));
        setReading(prev => (prev && affected.includes(prev.uid) ? { ...prev, seen } : prev));
        adjustUnseen(box, seen ? -affected.length : affected.length);
        const undone: number[] = [];
        try {
            for (const part of chunkUIDs(affected, MARK_CHUNK)) {
                try {
                    await MailboxBrowseMarkRead(account.id, box, part, seen);
                } catch {
                    undone.push(...part);
                }
            }
            if (undone.length > 0) {
                setMessages(prev => prev.map(m => (undone.includes(m.uid) ? { ...m, seen: !seen } : m)));
                setReading(prev => (prev && undone.includes(prev.uid) ? { ...prev, seen: !seen } : prev));
                adjustUnseen(box, seen ? undone.length : -undone.length);
                setError(t('Could not reach the server; some changes were rolled back.', '无法连接服务器，部分修改已回退。', '無法連接伺服器，部分修改已回退。'));
            }
        } finally {
            setBatchBusy(false);
        }
    };

    const deleteMessage = async (message: MessageRow) => {
        if (actionUid !== null || batchBusy || busyRef.current) return;
        const folder = box;
        const generation = messageGen.current;
        const foldersSnap = folderGen.current;
        const subject = message.subject?.trim() || t('(no subject)', '（无主题）', '（無主題）');
        const confirmed = await showConfirm(
            deleteConfirmText(1, subject),
            t('Delete mail', '删除邮件', '刪除郵件'),
            { confirmVariant: 'danger' },
        );
        if (!confirmed) return;
        busyRef.current = true;
        setActionUid(message.uid);
        setError('');
        setLastDeleteCount(0);
        try {
            const result = await MailboxBrowseDelete(account.id, folder, [message.uid]);
            const attached = pageFromDelete(result);
            await finishDelete(folder, generation, foldersSnap, [message.uid], {
                page: attached,
                unremoved: attached?.notDeleted,
                kept: attached?.notDeletedUIDs,
            });
            if (attached?.notDeleted) {
                setError(t(
                    'The server kept this message. It is still in the folder.',
                    '服务器没有删除这封邮件，它仍在文件夹里。',
                    '伺服器沒有刪除這封郵件，它仍在資料夾裡。',
                ));
            }
        } catch (err: unknown) {
            setError(errText(lang, err));
        } finally {
            busyRef.current = false;
            setActionUid(null);
        }
    };

    // Refresh re-syncs folders, unread badges and the current folder's list.
    // The selection keeps only the uids that survive the reload.
    const refresh = () => {
        if (loading || batchBusy || actionUid !== null || busyRef.current) return;
        const mine = ++folderGen.current;
        setLoading('messages');
        setError('');
        setLastDeleteCount(0);
        void MailboxBrowseStart(account.id).then(async page => {
            if (mine !== folderGen.current) return;
            const start = (page || {}) as StartPage;
            if (Array.isArray(start.folders)) setFolders(start.folders);
            setTrashBox(typeof start.trash_box === 'string' ? start.trash_box : null);
            if (start.unseen && typeof start.unseen === 'object') setUnseen(start.unseen);
            if (start.counts && typeof start.counts === 'object') setCounts(start.counts);
            const target = start.box && start.box !== box ? box : start.box || box;
            if (!target) {
                const listed = Array.isArray(start.messages) ? start.messages : [];
                setMessages(listed);
                noteServerRows(start.box || '', listed);
                pageFullRef.current = listed.length >= MESSAGE_PAGE;
                setBox(start.box || '');
                setLoading('');
                return;
            }
            try {
                const list = await MailboxBrowseMessages(account.id, target, MESSAGE_PAGE);
                if (mine !== folderGen.current) return;
                const fresh = Array.isArray(list) ? list as MessageRow[] : [];
                const freshUids = new Set(fresh.map(row => row.uid));
                setMessages(fresh);
                noteServerRows(target, fresh);
                pageFullRef.current = fresh.length >= MESSAGE_PAGE;
                setSelection(prev => new Set([...prev].filter(uid => freshUids.has(uid))));
                setError('');
            } catch (err: unknown) {
                if (mine !== folderGen.current) return;
                setError(errText(lang, err));
            }
            setLoading('');
        }).catch((err: unknown) => {
            if (mine !== folderGen.current) return;
            setError(errText(lang, err));
            setLoading('');
        });
    };

    const readMessageUid = reading?.uid ?? null;
    const sanitized = useMemo(() => {
        if (!reading || plainView) return { html: '', hasBlockedImages: false };
        return sanitizeEmailHtml(reading.html || '', showRemote);
    }, [reading, plainView, showRemote]);
    const hasHtmlPart = Boolean(reading?.html && reading.html.trim());
    const bodyText = reading?.body || '';
    const markdownBody = useMemo(() => (bodyText && looksLikeMarkdown(bodyText) ? bodyText : ''), [bodyText]);

    // Links inside rendered HTML go through the system browser; the sanitizer
    // already removed every other scheme.
    const onHtmlClick = (event: ReactMouseEvent<HTMLDivElement>) => {
        const anchor = (event.target as HTMLElement).closest?.('a');
        if (!anchor) return;
        event.preventDefault();
        const href = anchor.getAttribute('href') || '';
        if (/^(https?:|mailto:|tel:)/i.test(href)) BrowserOpenURL(href);
    };

    const sender = reading?.from || '';
    const senderAddr = fromAddress(sender);

    const dialog = (
        <div
            className="modal-backdrop mailbox-manage-overlay"
            {...portalThemeAttributes}
            onMouseDown={event => { if (event.target === event.currentTarget) onClose(); }}
        >
            <div
                className="modal-content mailbox-manage"
                role="dialog"
                aria-modal="true"
                aria-labelledby="mailbox-manage-title"
                data-testid="mailbox-manage-dialog"
            >
                <header className="modal-header mailbox-manage__header">
                    <div className="mailbox-manage__header-main">
                        <h3 id="mailbox-manage-title">
                            <IconMailRead size={17} className="mailbox-manage__title-glyph" />
                            {t('Manage mail', '邮箱管理', '郵箱管理')}
                        </h3>
                        <p className="mailbox-manage__account">{account.name} · {account.address}</p>
                    </div>
                    <div className="mailbox-manage__header-actions">
                        <button
                            type="button"
                            className="mailbox-manage__tool"
                            title={t('Refresh', '刷新', '重新整理')}
                            aria-label={t('Refresh', '刷新', '重新整理')}
                            disabled={loading !== '' || listBusy}
                            onClick={refresh}
                        ><IconRefresh size={15} /></button>
                        <button
                            ref={closeRef}
                            type="button"
                            className="btn-close mailbox-manage__close"
                            aria-label={t('Close', '关闭', '關閉')}
                            onClick={onClose}
                        >×</button>
                    </div>
                </header>
                {error && <p className="email-settings-notice email-settings-notice--err mailbox-manage__error" role="alert">{error}</p>}
                <div className="modal-body mailbox-manage__body">
                    <ul className="mailbox-manage__folders" aria-label={t('Folders', '文件夹', '資料夾')}>
                        {folders.map(folder => {
                            // The badge is the folder size, which is what a
                            // delete changes. Unread is the tooltip detail; an
                            // older backend without counts falls back to it so
                            // the number seen then stays valid.
                            const unread = unseen[folder.name] || 0;
                            const known = counts[folder.name] !== undefined;
                            const total = counts[folder.name] ?? unread;
                            const badgeLabel = !known
                                // An older backend sends only unread; keep the
                                // old wording so the meaning does not change.
                                ? t('{{count}} unread', `${unread} 封未读`, `${unread} 封未讀`).replace('{{count}}', String(unread))
                                : unread > 0
                                    ? t('{{total}} messages, {{unread}} unread', `共 ${total} 封，${unread} 封未读`, `共 ${total} 封，${unread} 封未讀`)
                                        .replace('{{total}}', String(total))
                                        .replace('{{unread}}', String(unread))
                                    : t('{{total}} messages', `共 ${total} 封`, `共 ${total} 封`).replace('{{total}}', String(total));
                            return (
                                <li key={folder.name}>
                                    <button
                                        type="button"
                                        className={`mailbox-manage__folder${folder.name === box ? ' mailbox-manage__folder--current' : ''}`}
                                        aria-current={folder.name === box ? 'true' : undefined}
                                        title={folder.name}
                                        disabled={listBusy}
                                        onClick={() => selectFolder(folder.name)}
                                    >
                                        <FolderGlyph special={folder.special} />
                                        <span className="mailbox-manage__folder-name">{folderLabel(lang, t, folder)}</span>
                                        {total > 0 && <span className="mailbox-manage__badge" title={badgeLabel} aria-label={badgeLabel}>{total > 999 ? '999+' : total}</span>}
                                    </button>
                                </li>
                            );
                        })}
                        {loading === 'folders' && <li className="mailbox-manage__empty">{t('Loading folders…', '正在读取文件夹…', '正在讀取資料夾…')}</li>}
                        {loading !== 'folders' && folders.length === 0 && !error && <li className="mailbox-manage__empty">{t('No folders.', '没有文件夹。', '沒有資料夾。')}</li>}
                        {loading !== 'folders' && folders.length === 0 && !!error && (
                            <li>
                                <button type="button" className="mailbox-manage__folder" onClick={() => setStartNonce(nonce => nonce + 1)}>
                                    {t('Try again', '再试一次', '再試一次')}
                                </button>
                            </li>
                        )}
                    </ul>
                    <div className="mailbox-manage__list-col">
                        <div className="mailbox-manage__batchbar" data-testid="mailbox-manage-batchbar">
                            <button
                                type="button"
                                role="checkbox"
                                aria-checked={allSelected ? 'true' : 'false'}
                                aria-label={t('Select all', '全选', '全選')}
                                title={t('Select all', '全选', '全選')}
                                className={`mailbox-manage__check mailbox-manage__check--all${allSelected ? ' mailbox-manage__check--on' : ''}`}
                                disabled={listBusy}
                                onClick={toggleSelectAll}
                            >{allSelected && <IconCheck size={11} />}</button>
                            <span className="mailbox-manage__batchbar__label" aria-live="polite">
                                {batchAction === 'delete'
                                    ? t('Deleting…', '正在删除…', '正在刪除…')
                                    : selection.size > 0
                                    ? t('{{count}} selected', `已选 ${selection.size} 封`, `已選 ${selection.size} 封`).replace('{{count}}', String(selection.size))
                                    : lastDeleteCount > 0
                                        ? t('{{count}} deleted', `已删除 ${lastDeleteCount} 封`, `已刪除 ${lastDeleteCount} 封`).replace('{{count}}', String(lastDeleteCount))
                                        : t('Select all', '全选', '全選')}
                            </span>
                            {selection.size > 0 && (
                                <div className="mailbox-manage__batchbar__actions">
                                    <button
                                        type="button"
                                        className="mailbox-manage__tool"
                                        title={t('Mark as read', '标为已读', '標為已讀')}
                                        aria-label={t('Mark as read', '标为已读', '標為已讀')}
                                        disabled={listBusy}
                                        onClick={() => { void markSelected(true); }}
                                    ><IconMailRead size={14} /></button>
                                    <button
                                        type="button"
                                        className="mailbox-manage__tool"
                                        title={t('Mark as unread', '标为未读', '標為未讀')}
                                        aria-label={t('Mark as unread', '标为未读', '標為未讀')}
                                        disabled={listBusy}
                                        onClick={() => { void markSelected(false); }}
                                    ><IconMailUnread size={14} /></button>
                                    <button
                                        type="button"
                                        className="mailbox-manage__tool mailbox-manage__tool--danger"
                                        title={t('Delete selected', '删除所选', '刪除所選')}
                                        aria-label={t('Delete selected', '删除所选', '刪除所選')}
                                        disabled={listBusy}
                                        data-testid="mailbox-manage-batch-delete"
                                        onClick={() => { void deleteSelected(); }}
                                    ><IconTrash size={14} /></button>
                                    <button
                                        type="button"
                                        className="mailbox-manage__tool"
                                        title={t('Clear selection', '取消选择', '取消選擇')}
                                        aria-label={t('Clear selection', '取消选择', '取消選擇')}
                                        disabled={listBusy}
                                        onClick={() => setSelection(new Set())}
                                    ><IconCross size={14} /></button>
                                </div>
                            )}
                        </div>
                        <ul className="mailbox-manage__messages" aria-label={t('Messages', '邮件', '郵件')}>
                            {messages.map(message => (
                                <li
                                    key={message.uid}
                                    className={`mailbox-manage__item${selection.has(message.uid) ? ' mailbox-manage__item--checked' : ''}${selectedUid === message.uid ? ' mailbox-manage__item--current' : ''}`}
                                >
                                    <button
                                        type="button"
                                        role="checkbox"
                                        aria-checked={selection.has(message.uid) ? 'true' : 'false'}
                                        aria-label={t('Select message', '选择邮件', '選擇郵件')}
                                        className={`mailbox-manage__check${selection.has(message.uid) ? ' mailbox-manage__check--on' : ''}`}
                                        disabled={listBusy}
                                        onClick={() => toggleSelect(message.uid)}
                                    >{selection.has(message.uid) && <IconCheck size={11} />}</button>
                                    <button
                                        type="button"
                                        className={`mailbox-manage__message${message.seen ? '' : ' mailbox-manage__message--unread'}${selectedUid === message.uid ? ' mailbox-manage__message--current' : ''}`}
                                        aria-current={selectedUid === message.uid ? 'true' : undefined}
                                        disabled={listBusy}
                                        onClick={() => openMessage(message.uid)}
                                    >
                                        <span className="mailbox-manage__row-top">
                                            <span className="mailbox-manage__from" title={message.from || undefined}>
                                                {shortFrom(message.from) || t('(unknown sender)', '（未知发件人）', '（未知寄件人）')}
                                            </span>
                                            {message.has_attachment && <IconPaperclip size={12} className="mailbox-manage__attach" />}
                                            <span className="mailbox-manage__when">{formatWhen(message.date, locale)}</span>
                                        </span>
                                        <span className="mailbox-manage__subject" title={message.subject?.trim() || undefined}>
                                            {message.subject?.trim() || t('(no subject)', '（无主题）', '（無主題）')}
                                        </span>
                                    </button>
                                    <div className="mailbox-manage__row-actions">
                                        <button
                                            type="button"
                                            className="mailbox-manage__tool"
                                            title={message.seen
                                                ? t('Mark as unread', '标为未读', '標為未讀')
                                                : t('Mark as read', '标为已读', '標為已讀')}
                                            aria-label={message.seen
                                                ? t('Mark as unread', '标为未读', '標為未讀')
                                                : t('Mark as read', '标为已读', '標為已讀')}
                                            disabled={actionUid !== null || batchBusy}
                                            onClick={event => { event.stopPropagation(); void toggleSeen(message); }}
                                        >{message.seen ? <IconMailUnread size={14} /> : <IconMailRead size={14} />}</button>
                                        <button
                                            type="button"
                                            className="mailbox-manage__tool mailbox-manage__tool--danger"
                                            title={t('Delete', '删除', '刪除')}
                                            aria-label={t('Delete', '删除', '刪除')}
                                            disabled={actionUid !== null || batchBusy}
                                            onClick={event => { event.stopPropagation(); void deleteMessage(message); }}
                                        ><IconTrash size={14} /></button>
                                    </div>
                                </li>
                            ))}
                            {loading === 'messages' && <li className="mailbox-manage__empty">{t('Loading messages…', '正在读取邮件…', '正在讀取郵件…')}</li>}
                            {box && loading !== 'messages' && messages.length === 0 && !error && <li className="mailbox-manage__empty">{t('This folder is empty.', '这个文件夹里没有邮件。', '這個資料夾裡沒有郵件。')}</li>}
                        </ul>
                    </div>
                    <section className="mailbox-manage__pane">
                        {loading === 'read' && <div className="mailbox-manage__placeholder"><p>{t('Opening…', '正在打开…', '正在打開…')}</p></div>}
                        {reading && (
                            <article className="mailbox-manage__view" data-testid="mailbox-manage-view">
                                <header className="mailbox-manage__view__head">
                                    <div className="mailbox-manage__view__title-row">
                                        <h4>{reading.subject?.trim() || t('(no subject)', '（无主题）', '（無主題）')}</h4>
                                        <div className="mailbox-manage__view__tools">
                                            {hasHtmlPart && (
                                                <div className="mailbox-manage__seg" role="group" aria-label={t('Body format', '正文格式', '正文格式')}>
                                                    <button
                                                        type="button"
                                                        className={`mailbox-manage__seg__btn${!plainView ? ' mailbox-manage__seg__btn--on' : ''}`}
                                                        onClick={() => setPlainView(false)}
                                                    >{t('Rich', '渲染', '渲染')}</button>
                                                    <button
                                                        type="button"
                                                        className={`mailbox-manage__seg__btn${plainView ? ' mailbox-manage__seg__btn--on' : ''}`}
                                                        onClick={() => setPlainView(true)}
                                                    >{t('Plain text', '纯文本', '純文字')}</button>
                                                </div>
                                            )}
                                            <button
                                                type="button"
                                                className="mailbox-manage__tool"
                                                title={reading.seen
                                                    ? t('Mark as unread', '标为未读', '標為未讀')
                                                    : t('Mark as read', '标为已读', '標為已讀')}
                                                aria-label={reading.seen
                                                    ? t('Mark as unread', '标为未读', '標為未讀')
                                                    : t('Mark as read', '标为已读', '標為已讀')}
                                                disabled={listBusy}
                                                onClick={() => { void toggleSeen(reading); }}
                                            >{reading.seen ? <IconMailUnread size={14} /> : <IconMailRead size={14} />}</button>
                                            <button
                                                type="button"
                                                className="mailbox-manage__tool mailbox-manage__tool--danger"
                                                title={t('Delete', '删除', '刪除')}
                                                aria-label={t('Delete', '删除', '刪除')}
                                                disabled={listBusy}
                                                onClick={() => { void deleteMessage(reading); }}
                                            ><IconTrash size={14} /></button>
                                        </div>
                                    </div>
                                    <div className="mailbox-manage__view__meta">
                                        <span className="mailbox-manage__avatar" style={{ background: `hsl(${senderHue(sender)} 42% 46%)` }} aria-hidden="true">
                                            {(shortFrom(sender) || '?').slice(0, 1).toUpperCase()}
                                        </span>
                                        <div className="mailbox-manage__view__meta-text">
                                            <p className="mailbox-manage__view__from">
                                                <strong>{shortFrom(sender) || t('(unknown sender)', '（未知发件人）', '（未知寄件人）')}</strong>
                                                {senderAddr && <span className="mailbox-manage__view__addr">{senderAddr}</span>}
                                                {reading.date && <span className="mailbox-manage__view__date">{formatWhenFull(reading.date, locale)}</span>}
                                            </p>
                                            {reading.to && <p className="mailbox-manage__view__to">{t('To', '收件人', '收件人')}: {reading.to}</p>}
                                        </div>
                                    </div>
                                    {!!reading.attachments?.length && (
                                        <div className="mailbox-manage__att-row">
                                            <IconPaperclip size={13} className="mailbox-manage__att-glyph" />
                                            {reading.attachments.map((name, index) => (
                                                <span key={`${index}-${name}`} className="mailbox-manage__att-chip" title={name}>{name}</span>
                                            ))}
                                        </div>
                                    )}
                                    {sanitized.hasBlockedImages && !plainView && (
                                        <div className="mailbox-manage__remote-bar">
                                            <span>{t('Remote pictures are hidden.', '已隐藏远程图片。', '已隱藏遠端圖片。')}</span>
                                            <button type="button" onClick={() => setShowRemote(true)}>
                                                {t('Show pictures', '显示图片', '顯示圖片')}
                                            </button>
                                        </div>
                                    )}
                                </header>
                                <div className="mailbox-manage__view__body">
                                    {!plainView && hasHtmlPart && (
                                        <div
                                            className="email-html-body mailbox-manage__html"
                                            data-testid="mailbox-manage-html"
                                            onClick={onHtmlClick}
                                            dangerouslySetInnerHTML={{ __html: sanitized.html }}
                                        />
                                    )}
                                    {(plainView || !hasHtmlPart) && (markdownBody ? (
                                        <div className="mailbox-md" data-testid="mailbox-manage-markdown">
                                            <ReactMarkdown
                                                remarkPlugins={MAILBOX_REMARK_PLUGINS}
                                                components={MAILBOX_MARKDOWN_COMPONENTS}
                                            >
                                                {markdownBody}
                                            </ReactMarkdown>
                                        </div>
                                    ) : (
                                        <div className="mailbox-manage__plaintext" data-testid="mailbox-manage-plaintext">{bodyText || t('(no text)', '（没有正文）', '（沒有正文）')}</div>
                                    ))}
                                    {reading.truncated && <p className="mailbox-manage__truncated">{t('The rest of this message was not loaded.', '正文后面的内容没有继续加载。', '正文後面的內容沒有繼續載入。')}</p>}
                                </div>
                            </article>
                        )}
                        {!reading && loading !== 'read' && (
                            <div className="mailbox-manage__placeholder">
                                <IconMailRead size={30} className="mailbox-manage__placeholder-glyph" />
                                <p>{t('Select a message to read it here.', '选择一封邮件，在这里查看内容。', '選擇一封郵件，在這裡查看內容。')}</p>
                            </div>
                        )}
                    </section>
                </div>
            </div>
        </div>
    );
    // The settings page scales and clips its content. A dialog left inside
    // that page is cut off, so this one is drawn on the document root.
    return typeof document === 'undefined' ? dialog : createPortal(dialog, document.body);
}

import { useState, type ReactNode } from 'react';
import { BotMessageBody, botMessageIsStructured } from './botMessageBody';

// botFeedLine: bot-to-bot traffic (Hub feed items) as one compact, quiet card
// for the person: who → who, what kind, a short summary. Run ids and raw
// prompts stay behind a click; files show as chips; help/errors stand out.
// Icons are 16px stroke glyphs (语言对齐 bot-settings-tabs__icon), not emoji:
// the collaboration stream reads as calm chrome, not sticker noise.

export type BotFeedKind = '交代任务' | '开始执行' | '交来文件' | '待审核' | '退回修改' | '完成' | '受阻' | '求助' | '出错' | '进展' | '消息';

export interface BotFeedMeta {
    // The other bot's name, as shown in the message head.
    from?: string;
    to?: string;
    // The topic word desktopBotReportFeedText used (完成了, 交来文件, ...).
    word?: string;
    // The Hub note that carried the files, and which of them Hub stored
    // (only those can be fetched and opened on any client).
    noteId?: string;
    stored?: string[];
}

export interface BotFeedRoomEntry {
    speaker: string;
    text: string;
}

export interface BotFeedRoomData {
    roomName: string;
    said: string;
    recent: BotFeedRoomEntry[];
    coListeners: string[];
    serverWoken: boolean;
    crossUser: boolean;
}

export interface BotFeedLineData {
    from: string;
    to: string;
    kind: BotFeedKind;
    summary: string;
    full: string;
    files: string[];
    alert: boolean;
    // Set when the files can be fetched from Hub: the note that carried them.
    noteId?: string;
    // Names Hub stored; undefined means unknown (an older message), try it.
    stored?: string[];
    // Structured view for group-room prompts so raw bilingual LLM instructions
    // and internal room ids stay out of the human-facing UI.
    room?: BotFeedRoomData;
}

const SUMMARY_MAX = 60;

const WORD_KIND: Record<string, BotFeedKind> = {
    完成了: '完成', 卡住了: '受阻', 有个问题: '求助', 交来文件: '交来文件', 交来任务: '交代任务',
    交代: '交代任务', 进展: '进展', 说: '消息', 回复: '消息',
};

// Internal bot↔bot briefs (peer review, accept/return) keep their full text
 // for the receiving bot, but the person only sees a short human label.
const REVIEW_ASK = /请审核|please\s*review|action\s*=\s*accept_result|assignment\s*=/i;
const REVIEW_OK = /审核\s*\/?\s*review\s+(accepted|通过)|review\s+accepted/i;
const REVIEW_BACK = /审核\s*\/?\s*review\s+(returned|退回)|return_result|review\s+returned/i;
const INTERNAL_BRIEF = /任务\s*\/?\s*task\s*:|结果\s*\/?\s*result\s*:|action\s*=\s*(accept_result|return_result|delegate)/i;

// 16px 线性图标（viewBox/描边参数与 bot-settings-tabs__icon 同一套语言），
// 颜色由 CSS 的 --feed-accent 按状态给：完成=绿、求助=琥珀、出错=红、
// 交代/文件=主题蓝，其余中性。emoji 不再上屏。
const KIND_GLYPH: Record<BotFeedKind, ReactNode> = {
    交代任务: (<>
        <path d="M5.5 3.5H4.1a1.1 1.1 0 0 0-1.1 1.1v8.3a1.1 1.1 0 0 0 1.1 1.1h7.8a1.1 1.1 0 0 0 1.1-1.1V4.6a1.1 1.1 0 0 0-1.1-1.1h-1.4" />
        <rect x="5.5" y="2" width="5" height="3" rx="0.9" />
        <path d="M6.3 8.6h3.4M6.3 11h2.2" />
    </>),
    开始执行: <path d="M5.75 3.5l6.75 4.5-6.75 4.5z" />,
    交来文件: <path d="M14.3 7.4l-6.1 6.1a4 4 0 0 1-5.7-5.7l6.1-6.1a2.7 2.7 0 0 1 3.8 3.8l-6.1 6.1a1.3 1.3 0 0 1-1.9-1.9l5.7-5.6" />,
    待审核: (<>
        <circle cx="7.2" cy="7.2" r="4.4" />
        <path d="M10.5 10.5l3 3" />
    </>),
    退回修改: (<>
        <path d="M5.5 5.2H11a2.5 2.5 0 0 1 0 5H6.8" />
        <path d="M7.5 3.2L5.2 5.2l2.3 2" />
    </>),
    完成: <path d="M3.2 8.7l3.2 3.1 6.4-7" />,
    受阻: (<>
        <circle cx="8" cy="8" r="5.9" />
        <path d="M4.2 11.8l7.6-7.6" />
    </>),
    求助: (<>
        <circle cx="8" cy="8" r="5.9" />
        <path d="M6.3 6.1a1.75 1.75 0 1 1 2.6 1.5c-.6.35-.9.7-.9 1.4" />
        <path d="M8 11.2v.2" />
    </>),
    出错: (<>
        <path d="M6.9 3.1a1.27 1.27 0 0 1 2.2 0l5 9a1.25 1.25 0 0 1-1.1 1.9H3a1.25 1.25 0 0 1-1.1-1.9z" />
        <path d="M8 6.4v3.1" />
        <path d="M8 11.4v.2" />
    </>),
    进展: (<>
        <circle cx="3.6" cy="8" r="1.05" fill="currentColor" stroke="none" />
        <circle cx="8" cy="8" r="1.05" fill="currentColor" stroke="none" />
        <circle cx="12.4" cy="8" r="1.05" fill="currentColor" stroke="none" />
    </>),
    消息: <path d="M3 4.7A1.7 1.7 0 0 1 4.7 3h6.6A1.7 1.7 0 0 1 13 4.7v4.1a1.7 1.7 0 0 1-1.7 1.7H8.6L5.5 12.9v-2.4h-.8A1.7 1.7 0 0 1 3 8.8z" />,
};

function FeedIcon({ kind }: { kind: BotFeedKind }) {
    return (
        <svg className="desktop-bot-feed__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">{KIND_GLYPH[kind]}</svg>
    );
}

// 组头徽标：两支对向箭头，读作 bot↔bot 的往来。
function FeedExchangeBadge() {
    return (
        <span className="desktop-bot-feed__badge" aria-hidden="true">
            <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
                <path d="M2.5 5.2h9.2M9.2 2.5l2.7 2.7-2.7 2.7" />
                <path d="M13.5 10.8H4.3M6.8 8.1l-2.7 2.7 2.7 2.7" />
            </svg>
        </span>
    );
}

function FeedChevron() {
    return (
        <svg className="desktop-bot-feed__chevron" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
            <path d="M6 3.5 11 8l-5 4.5" />
        </svg>
    );
}

function FeedPaperclip() {
    return (
        <svg className="desktop-bot-feed__file-icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round">
            <path d="M14.3 7.4l-6.1 6.1a4 4 0 0 1-5.7-5.7l6.1-6.1a2.7 2.7 0 0 1 3.8 3.8l-6.1 6.1a1.3 1.3 0 0 1-1.9-1.9l5.7-5.6" />
        </svg>
    );
}

const RUN_ID = /[（(]\s*run_[^）)]*[）)]/g;

function cjk(text: string): boolean {
    return /[\u3400-\u9fff]/.test(text);
}

// One short line: first non-empty line, run ids out, at most ~60 chars.
// A long prompt with no Chinese in it is a raw order: it stays behind the click.
// Peer-review / accept_result briefs never leak assignment ids or bilingual
 // machine instructions into the summary the person sees.
export function botFeedSummary(text: string): string {
    const clean = (text || '').replace(RUN_ID, '').trim();
    if (!clean) return '';
    if (REVIEW_OK.test(clean)) return '审核通过';
    if (REVIEW_BACK.test(clean)) return '退回修改';
    if (REVIEW_ASK.test(clean)) return '请审核';
    if (INTERNAL_BRIEF.test(clean)) return '内部协作说明';
    const first = (clean.split(/\r?\n/).find(line => line.trim() !== '') || '').replace(/\s+/g, ' ').trim();
    if (!first) return '';
    // Drop trailing machine crumbs that still ride on an otherwise human line.
    const human = first
        .replace(/\s*assignment\s*=\S+/ig, '')
        .replace(/\s*action\s*=\S+/ig, '')
        .replace(/\s*reply_to\s*=\S+/ig, '')
        .replace(/\s*[（(]\s*\d{1,2}:\d{2}\s*UTC(?:\s*\/\s*\d{1,2}:\d{2}\s*CST)?[^）)]*[）)]/ig, '')
        .replace(/\s*\/?\s*please\s*review\b/ig, '')
        .replace(/\s+/g, ' ')
        .trim();
    // The summary is one plain line: Markdown marks are not shown raw.
    const line = (human || first)
        .replace(/^(?:#{1,6}\s+|[-*+]\s+|>\s*)/, '')
        .replace(/\*\*([^*]+)\*\*/g, '$1')
        .replace(/`([^`]+)`/g, '$1')
        .trim() || human || first;
    if (!cjk(line) && line.length > SUMMARY_MAX) return '一段英文指令（点开看原文）';
    const chars = [...line];
    return chars.length > SUMMARY_MAX ? chars.slice(0, SUMMARY_MAX - 1).join('') + '…' : line;
}

function splitFiles(body: string): { text: string; files: string[] } {
    const m = body.match(/\n附件：([^\n]*)/);
    if (!m) return { text: body, files: [] };
    return { text: body.replace(m[0], ''), files: m[1].split('、').map(s => s.trim()).filter(Boolean) };
}

const WOKEN_MARKER = '（MaClaw 没开时服务器已把这条交给我处理）';
const ROOM_HEAD_RE = /^\[群聊\s*\/\s*room\s+\S+(?:\s*「([^」]+)」)?\]\s*用户说(?:\s*\/\s*the\s+person\s+said)?[:：]\s*/i;
const ROOM_RECENT_RE = /^最近对话(?:\s*\/\s*recent)?[:：]\s*$/i;
const ROOM_HEARING_RE = /^同时听到的还有(?:\s*\/\s*also\s+hearing\s+this)?[:：]\s*(.*)$/i;
const ROOM_REPLY_RE = /^回复用\s+action\s*=\s*say\s+room=/i;
const ROOM_CROSS_RE = /^[（(]安全规则：这是跨用户协作群聊消息/;
// Match `speaker: text` (ASCII colon requires following whitespace so URLs like
// `https://...` and times like `12:30` are not mistaken for speaker names) or
// fullwidth `speaker：text`.
const ROOM_SPEAKER_RE = /^([^:：\n]{1,40})(?::\s+|：\s*)(.*)$/;

function displayEndpoint(name: string): string {
    const trimmed = (name || '').trim();
    if (/^human$/i.test(trimmed)) return '用户';
    return trimmed;
}

// Parse the bilingual group-room prompt Hub sends to bots into clean pieces
// for the person reading 协作动态. Returns null for ordinary messages.
export function parseBotFeedRoom(text: string, serverWokenHint = false): BotFeedRoomData | null {
    const raw = (text || '').replace(/\r\n/g, '\n').trim();
    const head = raw.match(ROOM_HEAD_RE);
    if (!head) return null;
    const roomName = (head[1] || '群聊').trim() || '群聊';
    const rest = raw.slice(head[0].length);
    const lines = rest.split('\n');

    const saidLines: string[] = [];
    const recent: BotFeedRoomEntry[] = [];
    let coListeners: string[] = [];
    let serverWoken = serverWokenHint || raw.includes(WOKEN_MARKER);
    let crossUser = false;
    let section: 'said' | 'recent' | 'footer' = 'said';

    for (const line of lines) {
        const trimmed = line.trim();
        if (!trimmed) {
            if (section === 'said' && saidLines.length > 0 && saidLines[saidLines.length - 1] !== '') {
                saidLines.push('');
            }
            continue;
        }
        if (trimmed === WOKEN_MARKER) {
            serverWoken = true;
            section = 'footer';
            continue;
        }
        if (ROOM_CROSS_RE.test(trimmed)) {
            crossUser = true;
            section = 'footer';
            continue;
        }
        if (ROOM_REPLY_RE.test(trimmed)) {
            section = 'footer';
            continue;
        }
        const hearing = trimmed.match(ROOM_HEARING_RE);
        if (hearing) {
            const listPart = hearing[1].split(/[。]/)[0].trim();
            coListeners = Array.from(new Set(listPart.split(/[,，、]/).map(s => s.trim()).filter(Boolean)));
            section = 'footer';
            continue;
        }
        if (ROOM_RECENT_RE.test(trimmed)) {
            section = 'recent';
            continue;
        }
        if (section === 'said') {
            saidLines.push(trimmed);
        } else if (section === 'recent') {
            const sp = trimmed.match(ROOM_SPEAKER_RE);
            if (sp) {
                recent.push({ speaker: displayEndpoint(sp[1]), text: sp[2].trim() });
            } else if (recent.length > 0) {
                recent[recent.length - 1].text += `\n${trimmed}`;
            } else {
                recent.push({ speaker: '', text: trimmed });
            }
        }
    }

    const said = saidLines.join('\n').trim();
    return { roomName, said, recent, coListeners, serverWoken, crossUser };
}

function stripWoken(body: string): string {
    return body.replace(new RegExp(`\\r?\\n?${WOKEN_MARKER.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`, 'g'), '');
}

// botFeedLineOf reads a stored chat message. It returns null for anything
// that is not bot-to-bot traffic, so normal chat keeps its bubble.
export function botFeedLineOf(content: string, self: string, opts: { feed?: BotFeedMeta; failed?: boolean; fileNames?: string[]; requestId?: string; detail?: string } = {}): BotFeedLineData | null {
    const raw = (content || '').trim();
    if (!raw) return null;
    const me = (self || '').trim() || '我';
    const extra = opts.fileNames || [];
    const done = (from: string, to: string, kind: BotFeedKind, body: string, files: string[] = [], serverWoken = false): BotFeedLineData => {
        let k: BotFeedKind = opts.failed ? '出错' : kind;
        const room = parseBotFeedRoom(body, serverWoken);
        const displayFrom = displayEndpoint(from);
        const displayTo = displayEndpoint(to);
        const summarySource = room
            ? `[${room.roomName}] ${room.said || '（无正文）'}`
            : body;
        const summary = botFeedSummary(summarySource) || k;
        if (!opts.failed && !room && summary === '请审核') k = '待审核';
        if (!opts.failed && !room && summary === '退回修改') k = '退回修改';
        if (!opts.failed && !room && summary === '审核通过') k = '完成';
        const all = [...files, ...extra];
        const noteId = all.length ? botFeedNoteId(opts.feed, opts.requestId) : undefined;
        const detail = (opts.detail || '').trim();
        const full = detail && !raw.includes(detail) ? `${raw}\n\n详细任务：\n${detail}` : raw;
        return {
            from: displayFrom,
            to: displayTo,
            kind: k,
            summary,
            full,
            files: all,
            alert: k === '求助' || k === '受阻' || k === '出错',
            noteId,
            stored: noteId ? opts.feed?.stored : undefined,
            ...(room ? { room } : {}),
        };
    };
    if (opts.feed?.from) {
        const word = opts.feed.word || '说';
        const head = `${opts.feed.from} ${word}：`;
        const body = raw.startsWith(head) ? raw.slice(head.length) : raw;
        const hasWoken = body.includes(WOKEN_MARKER);
        const parts = splitFiles(stripWoken(body));
        return done(opts.feed.from, opts.feed.to || me, WORD_KIND[word] || '消息', parts.text, parts.files, hasWoken);
    }
    // 主 Bot is the pre-MBot brand; old persisted notices still carry it.
    let m = raw.match(/^(主 MBot|主 Bot) (交代|说)：([\s\S]*)$/);
    if (m) return done(m[1], me, m[2] === '交代' ? '交代任务' : '消息', m[3]);
    // Legacy/feedless group-room note (only folded when it actually parses as a room prompt).
    m = raw.match(/^(human|用户)\s+说：([\s\S]*)$/);
    if (m) {
        const hasWoken = m[2].includes(WOKEN_MARKER);
        const parts = splitFiles(stripWoken(m[2]));
        if (parseBotFeedRoom(parts.text, hasWoken)) {
            return done(m[1], me, '消息', parts.text, parts.files, hasWoken);
        }
    }
    // A run Hub started on the server. The notice carries the delegated
    // task, so the row says WHAT is being worked on. An older notice (or
    // one written before the task travelled along) carries only the fixed
    // "关掉 MaClaw 也会继续" sentence: that sentence repeats on every row
    // and says nothing the person can act on, so the row keeps its kind
    // and drops the words.
    m = raw.match(/^已在服务器上开始做这件(?:（[^）)]*）)?[：:，,]?\s*([\s\S]*)$/);
    if (m) {
        const task = m[1]
            .replace(/关掉\s*MaClaw\s*也会继续/g, '')
            .replace(/做完结果会交回主\s*MBot/g, '')
            .replace(/[：:，,、。\s]+$/, '')
            .trim()
            .replace(/^[：:，,、。\s]+/, '')
            .trim();
        const line = done(me, '服务器', '开始执行', task);
        return task ? line : { ...line, summary: '' };
    }
    m = raw.match(/^发给 (.+?)（(.+?)）：([\s\S]*)$/);
    if (m) {
        const parts = splitFiles(m[3]);
        return done(me, m[1], WORD_KIND[m[2]] || '消息', parts.text, parts.files);
    }
    m = raw.match(/^服务器上(?:处理队友消息的这一轮|做的这件)[（(][^）)]*[）)](结果：|没做成：|已结束)([\s\S]*)$/);
    if (m) {
        if (m[1] === '没做成：') return { ...done('服务器', me, '出错', m[2]), kind: '出错', alert: true };
        return done('服务器', me, '完成', m[1] === '结果：' ? m[2] : '服务器上的这一轮已结束');
    }
    return null;
}

// botFeedLineInternal: a teammate's order or message to this bot is an
// internal brief (Daniel 10-31: 主bot让各bot跟用户说话，直接以它自己的口吻说).
// The person sees what this bot then says in its own voice, not the relay
// line "主 Bot → Bot 6 消息 对用户友好点。".
export function botFeedLineInternal(line: BotFeedLineData, self: string): boolean {
    const me = (self || '').trim() || '我';
    return line.to === me && line.from !== me && (line.kind === '消息' || line.kind === '交代任务') && !line.files.length;
}

// botFeedNoteId: the Hub note a feed line's files came with. A report is
// stored with request id "<note id>:from" / "<note id>:target".
export function botFeedNoteId(feed?: BotFeedMeta, requestId?: string): string | undefined {
    const direct = (feed?.noteId || '').trim();
    if (direct) return direct;
    const m = (requestId || '').trim().match(/^(note_[A-Za-z0-9]+):(?:from|target)$/);
    return m ? m[1] : undefined;
}

// botFeedFileOpenable: a chip opens only when Hub holds the bytes.
export function botFeedFileOpenable(line: BotFeedLineData, name: string): boolean {
    if (!line.noteId) return false;
    return !line.stored || line.stored.includes(name);
}

// botFeedLineIsInterBot separates bot↔bot notes from server status lines.
// In this per-bot transcript the endpoints named here are bots; the person’s
// own messages never parse as feed lines. Server-execution notices are not
// collaboration traffic and keep their individual row.
export function botFeedLineIsInterBot(line: BotFeedLineData): boolean {
    const endpoint = (v: string) => {
        const x = (v || '').trim().toLowerCase();
        return !!x && x !== '服务器' && x !== 'server';
    };
    return endpoint(line.from) && endpoint(line.to);
}

export interface BotFeedTranscriptMessage {
    id: string;
    role: 'user' | 'assistant';
    content: string;
    pending?: boolean;
    failed?: boolean;
    askUser?: unknown;
    phase?: string;
    localPaths?: readonly unknown[];
    files?: readonly unknown[];
    feed?: BotFeedMeta;
    requestId?: string;
    chat?: boolean;
    crossNoteId?: string;
    workOrder?: string;
    confirm?: string;
    crossDecision?: string;
}

export type BotTranscriptRenderItem<T extends BotFeedTranscriptMessage> =
    | { type: 'message'; message: T }
    | { type: 'feedGroup'; id: string; entries: Array<{ message: T; line: BotFeedLineData }> };

// groupBotFeedTranscript folds consecutive inter-bot notes into one segment
// row. A normal user/assistant bubble breaks the segment; this is display-only
// and never touches the stored transcript, wake, ack, or request ids.
export function groupBotFeedTranscript<T extends BotFeedTranscriptMessage>(messages: T[], self: string): Array<BotTranscriptRenderItem<T>> {
    const out: Array<BotTranscriptRenderItem<T>> = [];
    let group: Array<{ message: T; line: BotFeedLineData }> = [];
    const flush = () => {
        if (!group.length) return;
        out.push({ type: 'feedGroup', id: `feed-group:${group[0].message.id}`, entries: group });
        group = [];
    };
    for (const message of messages) {
        if (message.pending) continue;
        // A person-gated delegate is a question to the person, not feed
        // noise: folding it into the compact inter-bot stream hid the
        // 允许/拒绝 buttons entirely (the feed line has no actions), so the
        // gate asked for confirmation nothing could ever give. It renders
        // as a full bubble with the decision controls instead.
        const gated = message.crossNoteId && message.confirm === 'confirm';
        const line = !gated && message.role === 'assistant' && (message.chat || message.crossNoteId) && !message.askUser && !message.localPaths?.length && !message.files?.length
            ? botFeedLineOf(message.content || '', self, { feed: message.feed, failed: message.failed, requestId: message.requestId, detail: message.workOrder })
            : null;
        if (line && botFeedLineIsInterBot(line)) {
            group.push({ message, line });
            continue;
        }
        flush();
        out.push({ type: 'message', message });
    }
    flush();
    return out;
}

export const BOT_FEED_FILE_MISSING = '这个文件只在 MBot 的桌面上，没有传到 Hub，这里打不开';

function BotFeedFile({ line, name, onOpenFile }: { line: BotFeedLineData; name: string; onOpenFile?: (noteId: string, name: string) => Promise<void> }) {
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    if (!onOpenFile || !botFeedFileOpenable(line, name)) {
        return (
            <span className="desktop-bot-feed__file is-disabled" data-testid="desktop-bot-feed-file" aria-disabled="true" title={`${name}：${BOT_FEED_FILE_MISSING}`}><FeedPaperclip /> <span className="desktop-bot-feed__file-name">{name}</span></span>
        );
    }
    const open = async (event: { preventDefault: () => void; stopPropagation: () => void }) => {
        event.preventDefault();
        event.stopPropagation();
        if (busy) return;
        setBusy(true);
        setError('');
        try {
            await onOpenFile(line.noteId as string, name);
        } catch (err) {
            setError(`打不开：${String((err as Error)?.message || err || '下载失败')}`);
        } finally {
            setBusy(false);
        }
    };
    return (
        <button
            type="button"
            className={'desktop-bot-feed__file is-openable' + (error ? ' is-error' : '')}
            data-testid="desktop-bot-feed-file"
            title={error || `下载 ${name}`}
            disabled={busy}
            onClick={open}
        ><FeedPaperclip /> <span className="desktop-bot-feed__file-name">{name}</span>{error ? <span className="desktop-bot-feed__file-error" role="alert">{error}</span> : null}</button>
    );
}

function BotFeedRoomBody({ room }: { room: BotFeedRoomData }) {
    const metaParts: string[] = [];
    if (room.coListeners.length) metaParts.push(`同时收到：${room.coListeners.join('、')}`);
    if (room.crossUser) metaParts.push('跨用户协作');
    if (room.serverWoken) metaParts.push('离线时由服务器代为转交');
    return (
        <div className="desktop-bot-feed__room" data-testid="desktop-bot-feed-room">
            {room.said ? (
                <div className="desktop-bot-feed__room-said">
                    {botMessageIsStructured(room.said) ? <BotMessageBody text={room.said} /> : room.said}
                </div>
            ) : null}
            {room.recent.length > 0 ? (
                <div className="desktop-bot-feed__room-section">
                    <div className="desktop-bot-feed__room-label">最近对话</div>
                    <div className="desktop-bot-feed__room-list">
                        {room.recent.map((entry, idx) => (
                            <div key={idx} className={'desktop-bot-feed__room-row' + (entry.speaker ? '' : ' is-no-speaker')}>
                                {entry.speaker ? <span className="desktop-bot-feed__room-speaker">{entry.speaker}</span> : null}
                                <span className="desktop-bot-feed__room-text">{entry.text}</span>
                            </div>
                        ))}
                    </div>
                </div>
            ) : null}
            {metaParts.length > 0 ? (
                <div className="desktop-bot-feed__room-meta">{metaParts.join(' · ')}</div>
            ) : null}
        </div>
    );
}

function BotFeedFullBody({ line }: { line: BotFeedLineData }) {
    return (
        <div className="desktop-bot-feed__full" data-testid="desktop-bot-feed-full">
            {line.room
                ? <BotFeedRoomBody room={line.room} />
                : (botMessageIsStructured(line.full) ? <BotMessageBody text={line.full} /> : line.full)}
        </div>
    );
}

export function BotFeedLine({ line, onOpenFile }: { line: BotFeedLineData; onOpenFile?: (noteId: string, name: string) => Promise<void> }) {
    return (
        <details className={'desktop-bot-feed' + (line.alert ? ' is-alert' : '')} data-testid="desktop-bot-feed" data-kind={line.kind}>
            <summary className="desktop-bot-feed__row" onClick={event => event.stopPropagation()}>
                <FeedIcon kind={line.kind} />
                <span className="desktop-bot-feed__dir">{line.from} <span className="desktop-bot-feed__dir-arrow" aria-hidden="true">→</span> {line.to}</span>
                <span className="desktop-bot-feed__kind">{line.kind}</span>
                <span className="desktop-bot-feed__summary" data-testid="desktop-bot-feed-summary">{line.summary}</span>
                {line.files.map(name => <BotFeedFile key={name} line={line} name={name} onOpenFile={onOpenFile} />)}
            </summary>
            <BotFeedFullBody line={line} />
        </details>
    );
}

// BotFeedGroup is the single collapsed card for one conversation segment of
// bot-to-bot traffic. The header carries the badge row (icon, label, state
// pill, file count, disclosure chevron); the newest brief sits on its own
// line under it. Opening the card reveals the individual briefs and their
// file download chips as plain rows (no nested cards). A one-report segment
// does not repeat the row: the header already says direction, state and the
// summary, so expanding only adds the file chips and the raw full text.
// Collapse consecutive file-less rows that say the exact same thing
// (same direction, kind, and summary), keeping the newest full text.
function compactFeedLines(lines: BotFeedLineData[]): BotFeedLineData[] {
    const out: BotFeedLineData[] = [];
    for (const line of lines) {
        const prev = out[out.length - 1];
        if (
            prev &&
            !prev.files.length &&
            !line.files.length &&
            prev.from === line.from &&
            prev.to === line.to &&
            prev.kind === line.kind &&
            prev.summary === line.summary
        ) {
            out[out.length - 1] = line;
            continue;
        }
        out.push(line);
    }
    return out;
}

export function BotFeedGroup({ lines, onOpenFile }: { lines: BotFeedLineData[]; onOpenFile?: (noteId: string, name: string) => Promise<void> }) {
    if (!lines.length) return null;
    const newest = lines[lines.length - 1];
    // 只有最近一次「完成」之后仍未解决的受阻/求助/出错才继续告警；
    // 已经「完成」的协作组不再把整张卡钉在琥珀色「求助」上。
    let lastDoneIndex = -1;
    for (let i = lines.length - 1; i >= 0; i--) {
        if (lines[i].kind === '完成') {
            lastDoneIndex = i;
            break;
        }
    }
    const trailing = lastDoneIndex >= 0 ? lines.slice(lastDoneIndex + 1) : lines;
    const latestAlert = [...trailing].reverse().find(line => line.alert);
    const alert = !!latestAlert;
    const pillKind = latestAlert?.kind ?? newest.kind;
    const files = lines.reduce((n, line) => n + line.files.length, 0);
    // The sender-side persisted line starts with "发给 X（…）："; the group
    // row already shows from → to, so the visible newest state is the brief.
    const brief = newest.summary.replace(/^发给\s+.+?（.+?）：/, '');
    const visibleLines = compactFeedLines(lines);
    const single = visibleLines.length === 1 ? visibleLines[0] : null;
    return (
        <details className={'desktop-bot-feed desktop-bot-feed-group' + (alert ? ' is-alert' : '')} data-testid="desktop-bot-feed-group" data-kind={newest.kind} data-alert={latestAlert?.kind}>
            <summary className="desktop-bot-feed__row desktop-bot-feed-group__row">
                <span className="desktop-bot-feed-group__meta">
                    <FeedExchangeBadge />
                    <span className="desktop-bot-feed-group__label" data-testid="desktop-bot-feed-group-label">协作动态（{lines.length} 条）</span>
                    <span className="desktop-bot-feed__kind">{pillKind}</span>
                    <span className="desktop-bot-feed-group__spring" aria-hidden="true" />
                    {files ? <span className="desktop-bot-feed-group__files" data-testid="desktop-bot-feed-group-files"><FeedPaperclip />{files}</span> : null}
                    <FeedChevron />
                </span>
                <span className="desktop-bot-feed__summary desktop-bot-feed-group__summary" data-testid="desktop-bot-feed-group-summary">{newest.from} <span className="desktop-bot-feed__dir-arrow" aria-hidden="true">→</span> {newest.to} · {brief}</span>
            </summary>
            {single ? (
                <div className="desktop-bot-feed-group__items desktop-bot-feed-group__single" data-testid="desktop-bot-feed-group-items">
                    {single.files.length ? (
                        <div className="desktop-bot-feed-group__single-files">
                            {single.files.map(name => <BotFeedFile key={name} line={single} name={name} onOpenFile={onOpenFile} />)}
                        </div>
                    ) : null}
                    <BotFeedFullBody line={single} />
                </div>
            ) : (
                <div className="desktop-bot-feed-group__items" data-testid="desktop-bot-feed-group-items">
                    {visibleLines.map((line, index) => <BotFeedLine key={`${line.from}-${line.to}-${index}`} line={line} onOpenFile={onOpenFile} />)}
                </div>
            )}
        </details>
    );
}

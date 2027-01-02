import type {
    DeleteBotRoom, GetBotCollabFeatures, ListBotAssignments, ListBotRooms, ListBotSaid, PostBotRoomMessage, SaveBotRoom,
} from '../../../../wailsjs/go/main/App';
import { isChineseLang } from '../../../i18n/langSelect';
import { tailText } from '../../../i18n/mnTail';

export type CollabFeatures = Awaited<ReturnType<typeof GetBotCollabFeatures>>;
export type SaidItem = Awaited<ReturnType<typeof ListBotSaid>>[number];
export type Assignment = Awaited<ReturnType<typeof ListBotAssignments>>[number];
export type Room = Awaited<ReturnType<typeof ListBotRooms>>[number];
export type Attention = 'all' | 'mentions' | 'off';

export type CollabApi = {
    features: typeof GetBotCollabFeatures;
    said: typeof ListBotSaid;
    assignments: typeof ListBotAssignments;
    rooms: typeof ListBotRooms;
    saveRoom: typeof SaveBotRoom;
    deleteRoom: typeof DeleteBotRoom;
    postRoom: typeof PostBotRoomMessage;
};

// Loaded on use, so screens and tests that never open these need no binding.
const bindings = () => import('../../../../wailsjs/go/main/App');
export const defaultCollabApi: CollabApi = {
    features: async () => (await bindings()).GetBotCollabFeatures(),
    said: async room => (await bindings()).ListBotSaid(room),
    assignments: async () => (await bindings()).ListBotAssignments(),
    rooms: async () => (await bindings()).ListBotRooms(),
    saveRoom: async (id, name, members, attention) => (await bindings()).SaveBotRoom(id, name, members, attention),
    deleteRoom: async id => (await bindings()).DeleteBotRoom(id),
    postRoom: async (id, text) => (await bindings()).PostBotRoomMessage(id, text),
};

export const FEATURES_OFF: CollabFeatures = { assignments: false, peer_review: false, say: false, rooms: false };

export type BotRef = { id: string; title: string; primary?: boolean; guest?: boolean; color?: string; shape?: string };

export function botName(bots: BotRef[], id: string, lang = 'zh-Hans'): string {
    if (id === 'human') return tailText(lang, 'Me', '我');
    return bots.find(b => b.id === id)?.title || id;
}

export const STATE_LABEL: Record<string, string> = {
    queued: '排队中',
    running: '进行中',
    progress: '进行中',
    held: '等你确认',
    waiting_human: '等你回答',
    needs_login: '需要你登录',
    blocked: '卡住了',
    failed: '失败',
    completed: '已完成',
    awaiting_review: '等待审核',
    accepted: '已验收',
    returned: '已退回重做',
};

const STATE_EN: Record<string, string> = {
    queued: 'Queued',
    running: 'Running',
    progress: 'Running',
    held: 'Waiting for your confirmation',
    waiting_human: 'Waiting for your answer',
    needs_login: 'Needs you to sign in',
    blocked: 'Stuck',
    failed: 'Failed',
    completed: 'Completed',
    awaiting_review: 'Waiting for review',
    accepted: 'Accepted',
    returned: 'Returned for rework',
};

export function stateLabel(state: string, lang = 'zh-Hans'): string {
    const zh = STATE_LABEL[state];
    const en = STATE_EN[state];
    if (!zh || !en) return state;
    return tailText(lang, en, zh);
}

/** States where the person has to do something. */
export function needsHuman(a: Assignment): boolean {
    return a.state === 'waiting_human' || a.state === 'needs_login' || a.state === 'held';
}

const ACTIVE = new Set(['queued', 'running', 'progress']);

/**
 * The one-line status: who is working and on what stage, at most three
 * bots, then "等 N 个". Empty when nobody is busy.
 */
// BotBusy is a bot's own run (a job the person gave it directly), which is
// not an assignment. The row has to count it too, or it says no bot is busy
// while that bot shows 工作中 (2026-11-03 21:08).
export interface BotBusy { bot: string; phase: 'execute' | 'plan'; task?: string }

export function statusRowText(assignments: Assignment[], bots: BotRef[], max = 3, lang = 'zh-Hans', busy: BotBusy[] = []): string {
    const seen = new Set<string>();
    const parts: string[] = [];
    const zh = isChineseLang(lang);
    for (const a of assignments) {
        if (!ACTIVE.has(a.state) || seen.has(a.target_bot)) continue;
        // A deleted bot's id is not a name. Skip it once the live list is known.
        if (bots.length > 0 && !bots.some(bot => bot.id === a.target_bot)) continue;
        seen.add(a.target_bot);
        if (parts.length >= max) continue;
        const name = botName(bots, a.target_bot, lang);
        const stage = shorten(a.last_report || a.task, 18);
        const verbZh = a.state === 'queued' ? '排队中' : a.last_report ? '正在做' : '在想';
        const verbEn = a.state === 'queued' ? 'is queued' : a.last_report ? 'is working' : 'is thinking';
        parts.push(tailText(lang, `${name} ${verbEn}: ${stage}`, `${name} ${verbZh}：${stage}`));
    }
    for (const b of busy) {
        if (!b || !b.bot || seen.has(b.bot)) continue;
        seen.add(b.bot);
        if (parts.length >= max) continue;
        const name = botName(bots, b.bot, lang);
        const stage = shorten(b.task || '', 18);
        const verbZh = b.phase === 'plan' ? '在安排' : '正在做';
        const verbEn = b.phase === 'plan' ? 'is planning' : 'is working';
        // A live step (正在登录 CSDN) is the row itself: 「Bot 1 正在登录 CSDN」.
        if (zh && /^正在/.test(stage)) { parts.push(`${name} ${stage}`); continue; }
        parts.push(stage ? tailText(lang, `${name} ${verbEn}: ${stage}`, `${name} ${verbZh}：${stage}`) : tailText(lang, `${name} ${verbEn}`, `${name} ${verbZh}`));
    }
    if (!parts.length) return '';
    const more = seen.size - parts.length;
    const sep = zh ? '；' : '; ';
    const joined = parts.join(sep);
    if (more <= 0) return joined;
    return `${joined}${sep}${tailText(lang, `${more} more MBots are busy`, `还有 ${more} 个 MBot 在忙`)}`;
}

export function shorten(text: string, n: number): string {
    const chars = Array.from((text || '').replace(/\s+/g, ' ').trim());
    return chars.length > n ? chars.slice(0, n).join('') + '…' : chars.join('');
}

/** What the person must do for an assignment that waits on them. */
export function humanPrompt(a: Assignment, bots: BotRef[], lang = 'zh-Hans'): { title: string; body: string } | null {
    const who = botName(bots, a.target_bot, lang);
    const brief = a.last_report ? shorten(a.last_report, 96) : '';
    switch (a.state) {
        case 'waiting_human': {
            const en = (brief ? `Question: ${brief} ` : '') + `Reply to ${who} in the chat to continue.`;
            const zh = (brief ? `${brief} ` : '') + `直接在和 ${who} 的对话里回复即可。`;
            return { title: tailText(lang, `${who} is waiting for your answer`, `${who} 在等你回答`), body: tailText(lang, en, zh) };
        }
        case 'needs_login': {
            const detailEn = brief ? ` (${brief})` : '';
            const detailZh = brief ? `（${brief}）` : '';
            return {
                title: tailText(lang, `${who} needs you to sign in`, `${who} 需要你登录`),
                body: tailText(
                    lang,
                    `The site asks you to sign in${detailEn}. Open ${who}'s desktop, sign in yourself, then say you are signed in. The MBot will not type your password.`,
                    `网站要求登录${detailZh}。请打开 ${who} 的桌面，自己完成登录，然后在对话里告诉它“登好了”。MBot 不会替你输入密码。`,
                ),
            };
        }
        case 'held':
            return {
                title: tailText(lang, `${who} is waiting for you to confirm`, `${who} 的任务等你确认`),
                body: tailText(lang, 'Confirm this in the chat before it starts. It may install, delete, or pay.', '这件事涉及安装、删除或付款，需要你在对话里确认后才会开始。'),
            };
    }
    return null;
}

/**
 * Messages to show in one bot's chat, matched by bot id. "Bot 1" / "Bot 2"
 * are display names only. The main bot's chat also shows what a still-live
 * bot without a chat of its own said; a bot that has its own chat (ownChats)
 * is heard only there (11-11 20:36). A deleted id is not that case, even
 * when a new bot reused the same display name (2026-11-14).
 */
export function saidForChat(items: SaidItem[], botId: string, isPrimary: boolean, sinceMs = 0, ownChats?: string[], liveBots?: string[]): SaidItem[] {
    // The inline block renders below the transcript, so only what was said
    // after the chat's latest message belongs there. 10-31: a 10-28 15:26
    // 「今天适合喝乌龙茶…」 say stayed pinned under every newer reply.
    // liveBots is the ids that still exist. Omitted keeps the older rule.
    const own = new Set(ownChats || []);
    const live = liveBots ? new Set(liveBots) : null;
    return items.filter(i => i.kind === 'say' && i.target === 'human' && hearsSay(i.from, botId, isPrimary, own, live)
        && (!sinceMs || Date.parse(String(i.created_at || '')) > sinceMs));
}

function hearsSay(from: string, botId: string, isPrimary: boolean, own: Set<string>, live: Set<string> | null): boolean {
    if (from === botId) return true;
    if (!isPrimary) return false;
    if (live && !live.has(from)) return false;
    return !own.has(from);
}

// normalizeSaidDupe collapses whitespace and drops the quote brackets a
// delivery bubble wraps the original request in, so the same sentence
// compares equal however it was framed.
function normalizeSaidDupe(text: string): string {
    return text.replace(/[「」\s]+/g, '');
}

function saidBaseName(path: string): string {
    const clean = String(path || '').trim().split('\\').join('/');
    return clean.slice(clean.lastIndexOf('/') + 1).trim();
}

// saidTextIsFileLabelOnly reports whether the text is nothing but the
// 「文件：name（size）」 label lines for these files — the line the artifact
// card already says with an open button.
export function saidTextIsFileLabelOnly(text: string, names: string[]): boolean {
    const t = text.trim();
    if (!t) return true;
    return names.some(name => {
        const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        return new RegExp(`^(?:附上)?(?:文件|截图)[:：]\\s*${escaped}(?:（[^）]*）|\\([^)]*\\))?$`).test(t);
    });
}

/** Time a GUI message id (m-<base36 ms>-…) was made, or 0. */
export function messageIdTime(id: string | undefined): number {
    const m = /^m-([0-9a-z]+)-/.exec(String(id || ''));
    const t = m ? parseInt(m[1], 36) : 0;
    return Number.isFinite(t) && t > 1e12 && t < 1e13 ? t : 0;
}

/** Lower bound for inline says: the latest message, and never older than 12 h. */
export function saidSince(messageIds: string[], now = Date.now()): number {
    return Math.max(now - 12 * 3600 * 1000, ...messageIds.map(messageIdTime));
}

export type PlacedSays = { after: Map<string, SaidItem[]>; trailing: SaidItem[] };

// routineReask is a timer asking the person to decide something again
// ("说一声我就固定下来"). The chat already has their answer.
function routineReask(text: string): boolean {
    return /说一声|你要[\s\S]{0,24}的话/.test(String(text || ''));
}

/**
 * placeChatSays keeps a say where it was said. Ones older than the latest
 * bubble sit after the bubble that was already on screen; only a newer say
 * stays under the transcript. A newer say that asks the person to choose
 * again is left out — they already answered in the chat.
 * A run-result say whose run already has a transcript row is left out too:
 * it is the same result the bubble shows, repeated (papers 2026-12-03).
 */
export function placeChatSays(items: SaidItem[], botId: string, isPrimary: boolean, messages: Array<{ id: string; role: string; content?: string; runId?: string; files?: Array<{ name?: string }>; localPaths?: string[] }>, ownChats?: string[], liveBots?: string[]): PlacedSays {
    const after = new Map<string, SaidItem[]>();
    const trailing: SaidItem[] = [];
    const shownRuns = new Set(messages.map(message => (message.runId || '').trim()).filter(Boolean));
    // Normalized bodies of what the transcript already shows. A say whose
    // whole text is already inside a bubble is the same news twice — the
    // delivery bubble quotes the task above the identical answer, so key or
    // no key, run id or no run id, it would read as a repeat (2026-12-05:
    // the failure line 「这一步没能做成…」 showed as the bubble and again as
    // the headered say).
    // Containment is judged only against assistant bubbles close in time.
    // The duplicate this catches is one event arriving over two channels —
    // the delivery and the safeguard say land minutes apart. The same words
    // said again hours later are a fresh update ("still running, 60%"), and
    // swallowing them would silence every repeated status line after its
    // first appearance. A user message never makes a say redundant either.
    const shownText = messages
        .filter(message => message.role === 'assistant')
        .map(message => ({ text: normalizeSaidDupe(String(message.content || '')), at: messageIdTime(message.id) }))
        .filter(message => message.text);
    // File names the transcript already carries (delivery artifacts, sent
    // materials). A say that only labels a file the person can already see
    // is noise.
    const shownFiles = new Set(
        messages.flatMap(message => [
            ...(message.files || []).map(file => String(file?.name || '').trim()),
            ...(message.localPaths || []).map(path => saidBaseName(path)),
        ]).filter(Boolean),
    );
    const mine = saidForChat(items, botId, isPrimary, 0, ownChats, liveBots)
        .filter(say => {
            const key = String((say as { key?: string }).key || '');
            if (key.startsWith('run-result:') && shownRuns.has(key.slice('run-result:'.length).trim())) return false;
            const text = normalizeSaidDupe(String(say.text || ''));
            if (text.length >= 12) {
                const sayAt = Date.parse(String(say.created_at || '')) || 0;
                const duped = shownText.some(shown => {
                    if (!shown.text.includes(text)) return false;
                    // Without a clock on either side, keep the say: a missed
                    // dedup shows one repeat, a wrong dedup hides information.
                    // Timed rows must be within fifteen minutes of the say.
                    if (!shown.at || !sayAt) return false;
                    return Math.abs(shown.at - sayAt) <= 15 * 60 * 1000;
                });
                if (duped) return false;
            }
            const names = (say.files || []).map(file => String(file?.name || '').trim()).filter(Boolean);
            if (names.length && names.every(name => shownFiles.has(name)) && saidTextIsFileLabelOnly(String(say.text || ''), names)) return false;
            return true;
        })
        .slice()
        .sort((a, b) => Date.parse(String(a.created_at || '')) - Date.parse(String(b.created_at || '')));
    const anchors = messages
        .map(message => ({ id: message.id, t: messageIdTime(message.id) }))
        .filter(message => message.t > 0);
    const latest = anchors.reduce((max, message) => Math.max(max, message.t), 0);
    const answered = messages.some(message => message.role === 'user' && String(message.content || '').trim() !== '');
    for (const say of mine) {
        const at = Date.parse(String(say.created_at || ''));
        if (!at || at > latest) {
            if (answered && say.message_kind !== 'needs_user' && say.message_kind !== 'outcome' && routineReask(say.text)) continue;
            trailing.push(say);
            continue;
        }
        let anchor = anchors[0]?.id || '';
        for (const message of anchors) {
            if (message.t <= at) anchor = message.id;
        }
        if (!anchor) {
            trailing.push(say);
            continue;
        }
        const list = after.get(anchor) || [];
        list.push(say);
        after.set(anchor, list);
    }
    return { after, trailing };
}

/** Bots that spoke in a room after the person's last message. */
export function answeredSinceLast(items: SaidItem[]): string[] {
    const out: string[] = [];
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (it.kind === 'room') break;
        if (it.kind === 'say' && !out.includes(it.from)) out.unshift(it.from);
    }
    return out;
}

/** The @word being typed at the caret, or null. */
export function mentionQuery(text: string, caret: number): { start: number; query: string } | null {
    const before = text.slice(0, caret);
    const m = /[@＠]([^\s@＠]*)$/.exec(before);
    if (!m) return null;
    return { start: before.length - m[0].length, query: m[1] };
}

export const MENTION_ALL_ID = 'all';
export const MENTION_ALL_REF: BotRef = { id: MENTION_ALL_ID, title: 'all' };

export function mentionCandidates(members: BotRef[], query: string): BotRef[] {
    const q = query.toLowerCase();
    const showAll = members.length > 1 && 'all'.startsWith(q);
    const list = members
        .filter(b => !(showAll && b.id === MENTION_ALL_ID))
        .filter(b => b.title.toLowerCase().includes(q) || b.id.toLowerCase().startsWith(q))
        .slice(0, 6);
    return showAll ? [MENTION_ALL_REF, ...list] : list;
}

export function applyMention(text: string, start: number, caret: number, bot: BotRef): { text: string; caret: number } {
    const insert = '@' + bot.title + ' ';
    return { text: text.slice(0, start) + insert + text.slice(caret), caret: start + insert.length };
}

export function attentionOf(room: Room, bot: BotRef): Attention {
    const a = room.attention?.[bot.id];
    if (a === 'all' || a === 'mentions' || a === 'off') return a;
    return bot.primary ? 'all' : 'mentions';
}

export const ATTENTION_LABEL: Record<Attention, string> = { all: '每条都听', mentions: '被@才听', off: '不听' };

export type RunScopedLine = { text: string; runId: string; closed?: Record<string, true> };

function rememberClosed(closed: Record<string, true> | undefined, runId: string): Record<string, true> {
    const next: Record<string, true> = { ...(closed || {}) };
    if (runId) next[runId] = true;
    const keys = Object.keys(next);
    while (keys.length > 8) {
        const oldest = keys.shift();
        if (oldest) delete next[oldest];
    }
    return next;
}

/**
 * applyRunScopedText keeps one visible line per bot and remembers runs that
 * already closed. A late or out-of-order line from a closed run cannot take
 * the slot back, and a second live run cannot replace the run that holds it.
 */
export function applyRunScopedText<T extends RunScopedLine>(
    prev: Record<string, T>,
    botId: string,
    runId: string,
    line: string,
    build: (text: string, runId: string, closed: Record<string, true> | undefined, current: T | undefined) => T,
): Record<string, T> {
    if (!botId) return prev;
    const current = prev[botId];
    const closed = current?.closed;
    if (!line) {
        if (!current) return prev;
        if (runId && current.runId && current.runId !== runId) {
            if (closed?.[runId]) return prev;
            return { ...prev, [botId]: { ...current, closed: rememberClosed(closed, runId) } };
        }
        if (!current.text && !current.runId) return prev;
        return { ...prev, [botId]: build('', '', rememberClosed(closed, current.runId || runId), current) };
    }
    if (runId && closed?.[runId]) return prev;
    if (current?.text && current.runId && runId && current.runId !== runId) return prev;
    if (current?.text === line && current.runId === runId) return prev;
    return { ...prev, [botId]: build(line, runId, closed, current) };
}

/**
 * applyBotStatusLine keeps one live status line per bot. An empty line from
 * a run clears only that run's line, so a finished run cannot wipe a newer
 * run's status. A line that arrives after that clear, or from a different
 * live run, does not take the slot.
 */
export function applyBotStatusLine(prev: Record<string, RunScopedLine>, botId: string, runId: string, line: string): Record<string, RunScopedLine> {
    return applyRunScopedText(prev, botId, runId, line, (text, id, closed) => ({ text, runId: id, closed }));
}

/**
 * applyBotProcessLines keeps one note list per run. Hub's poll returns a
 * run's whole list every second, and two live runs on one bot publish in
 * interleaved polls — a single per-bot slot flipped the chip between the
 * two runs' logs. Each event now replaces only its own run's bucket; the
 * row shows the union, and the idle drop clears the bot's whole entry.
 */
export interface BotProcessBucket { lines: string[]; at: number }

/** A run's bucket stops refreshing when Hub's ~1s poll loop for it ends, so
    a bucket quiet this long is a finished run's leftovers — hidden from the
    union even while the bot stays busy with its next queued run (the idle
    drop only fires once every turn of the bot has settled). */
export const DESKTOP_PROCESS_FRESH_MS = 60000;

export function applyBotProcessLines(
    prev: Record<string, Record<string, BotProcessBucket>>,
    botId: string,
    runId: string,
    lines: string[],
    now = Date.now(),
): Record<string, Record<string, BotProcessBucket>> {
    if (!botId || !lines.length) return prev;
    const next = lines.slice(-40);
    const current = prev[botId];
    const existing = current?.[runId];
    if (existing && existing.lines.length === next.length && existing.lines.every((line, i) => line === next[i])) {
        if (existing.at === now) return prev;
        return { ...prev, [botId]: { ...current, [runId]: { lines: existing.lines, at: now } } };
    }
    const pruned: Record<string, BotProcessBucket> = {};
    if (current) {
        for (const [k, bucket] of Object.entries(current)) {
            if (k === runId || now - bucket.at <= DESKTOP_PROCESS_FRESH_MS) {
                pruned[k] = bucket;
            }
        }
    }
    pruned[runId] = { lines: next, at: now };
    return { ...prev, [botId]: pruned };
}

/** The union of a bot's fresh per-run note lists, in first-seen run order. */
export function desktopBotProcessLinesOf(perRun: Record<string, BotProcessBucket> | undefined, now = Date.now(), freshMs = DESKTOP_PROCESS_FRESH_MS): string[] {
    if (!perRun) return [];
    const out: string[] = [];
    for (const bucket of Object.values(perRun)) {
        if (now - bucket.at > freshMs) continue;
        out.push(...bucket.lines);
    }
    return out;
}

/** A wake label older than this is stale: the row falls back. */
export const DESKTOP_WAKE_LABEL_MAX_MS = 120000;

/**
 * shownDesktopBotActivity is the step label to show. 「正在唤醒电脑」 that
 * has not changed for DESKTOP_WAKE_LABEL_MAX_MS is dropped (11-11 21:56: the
 * header kept it while the bot's live screen was already streaming).
 */
export function shownDesktopBotActivity(a: { text: string; at?: number } | undefined, now = Date.now()): string {
    if (!a || !a.text) return '';
    if (a.text.startsWith('正在唤醒') && a.at && now - a.at > DESKTOP_WAKE_LABEL_MAX_MS) return '';
    return a.text;
}

import { botName, type BotRef, type SaidItem } from './botCollab';
import { tailText } from '../../../i18n/mnTail';

/**
 * The "said" channel is a bot's own words to the person. In the workspace
 * every bot has a chat of its own, so a say is only ever rendered in that
 * bot's chat: a reminder from Bot 1 stays invisible until Bot 1's chat is
 * opened, and the inline block drops it as soon as it is older than the
 * latest message. These helpers keep the "not looked at yet" state so the
 * bot row can carry a badge and the app can raise one toast.
 */

/** Where the per-bot "seen up to" marks live (localStorage). */
export const SAID_UNREAD_STORAGE_KEY = 'maclaw:said-unread-v1';

/** A say older than this is not news any more. The Hub prunes those too. */
export const SAID_UNREAD_MAX_AGE_MS = 7 * 24 * 60 * 60 * 1000;

/** The speech kind of a process note: a collapsed row, not a message. */
export const SAID_PROCESS_KIND = 'process';

/** botId -> the newest say of that bot the person has already seen (ms). */
export type SaidSeen = Record<string, number>;

export function saidTime(item: SaidItem): number {
    const at = Date.parse(String(item.created_at || ''));
    return Number.isFinite(at) ? at : 0;
}

/** Is this a say addressed to the person by a bot that still exists? */
export function isPersonSay(item: SaidItem, liveBots: string[]): boolean {
    if (item.kind !== 'say') return false;
    if (item.target !== 'human') return false;
    const from = String(item.from || '');
    if (!from || from === 'human') return false;
    return liveBots.indexOf(from) >= 0;
}

/**
 * Is this narration rather than something to read? A process note is the
 * collapsed 「过程」 row the chat already shows; a bot working emits one
 * every few seconds, so counting them as unread would turn the badge and
 * the toast into a wall of progress lines (2026-12-11).
 */
export function isProcessSay(item: SaidItem): boolean {
    return String(item.message_kind || '') === SAID_PROCESS_KIND;
}

/**
 * saidUnread: the says the person has not looked at yet, oldest first.
 * A say is out of sight when it is not in the chat on screen, it is not
 * narration, it is newer than the mark of its own bot, and it is not older
 * than a week.
 */
export function saidUnread(items: SaidItem[], seen: SaidSeen, liveBots: string[], visibleIds: Set<string>, now = Date.now()): SaidItem[] {
    return items
        .filter(item => {
            if (!isPersonSay(item, liveBots)) return false;
            if (isProcessSay(item)) return false;
            if (visibleIds.has(item.id)) return false;
            const at = saidTime(item);
            if (!at) return false;
            if (now - at > SAID_UNREAD_MAX_AGE_MS) return false;
            return at > (seen[item.from] || 0);
        })
        .sort((a, b) => saidTime(a) - saidTime(b));
}

/** saidUnreadCounts: how many unseen says each bot has. */
export function saidUnreadCounts(unread: SaidItem[]): Record<string, number> {
    const counts: Record<string, number> = {};
    for (const item of unread) counts[item.from] = (counts[item.from] || 0) + 1;
    return counts;
}

/**
 * saidSeenAdvance moves the marks forward with the says that are on
 * screen now. A mark only moves forward: a say that arrives out of order
 * cannot pull a bot's mark back and re-open what was already read.
 */
export function saidSeenAdvance(seen: SaidSeen, items: SaidItem[]): SaidSeen {
    const next: SaidSeen = { ...seen };
    for (const item of items) {
        const at = saidTime(item);
        if (!at) continue;
        if (at > (next[item.from] || 0)) next[item.from] = at;
    }
    return next;
}

/** saidSeenEqual: did the marks actually move? */
export function saidSeenEqual(a: SaidSeen, b: SaidSeen): boolean {
    const keys = Object.keys(a);
    if (keys.length !== Object.keys(b).length) return false;
    return keys.every(key => a[key] === b[key]);
}

/** saidUnreadNotice: the one line the toast carries. */
export function saidUnreadNotice(unread: SaidItem[], bots: BotRef[], lang = 'zh-Hans'): string {
    if (!unread.length) return '';
    const names = Array.from(new Set(unread.map(item => botName(bots, item.from, lang))));
    const count = unread.length;
    const joiner = lang && lang.indexOf('zh') === 0 ? '、' : ', ';
    const list = names.slice(0, 2).join(joiner);
    const rest = names.length > 2
        ? tailText(lang, ` and ${names.length - 2} more`, ` 等 ${names.length - 2} 个`, ` 等 ${names.length - 2} 個`)
        : '';
    const body = tailText(
        lang,
        `${list}${rest} sent ${count} new message${count === 1 ? '' : 's'}`,
        `${list}${rest} 有 ${count} 条新消息`,
        `${list}${rest} 有 ${count} 條新訊息`,
    );
    const needsYou = unread.some(item => String(item.message_kind || '') === 'needs_user');
    if (!needsYou) return body;
    return tailText(
        lang,
        `${body} — one of them needs your answer`,
        `${body}，其中一条等你回复`,
        `${body}，其中一條等你回覆`,
    );
}

function saidUnreadStorageKey(scope: string): string {
    return `${SAID_UNREAD_STORAGE_KEY}:${scope || 'default'}`;
}

function saidUnreadStore(store?: Storage): Storage | undefined {
    if (store) return store;
    if (typeof window === 'undefined') return undefined;
    try {
        return window.localStorage;
    } catch {
        return undefined;
    }
}

/**
 * loadSaidSeen reads the marks of one scope (the account). `stored` says
 * whether the scope had marks at all: a profile that never had any cannot
 * tell history from news, so the first batch is a baseline, not a backlog.
 */
export function loadSaidSeen(scope: string, store?: Storage): { seen: SaidSeen; stored: boolean } {
    const target = saidUnreadStore(store);
    if (!target) return { seen: {}, stored: false };
    try {
        const raw = target.getItem(saidUnreadStorageKey(scope));
        if (!raw) return { seen: {}, stored: false };
        const parsed = JSON.parse(raw);
        if (!parsed || typeof parsed !== 'object') return { seen: {}, stored: false };
        const seen: SaidSeen = {};
        for (const [bot, at] of Object.entries(parsed as Record<string, unknown>)) {
            const t = Number(at);
            if (Number.isFinite(t) && t > 0) seen[bot] = t;
        }
        return { seen, stored: true };
    } catch {
        return { seen: {}, stored: false };
    }
}

/** saveSaidSeen persists the marks. A blocked or full storage is not fatal. */
export function saveSaidSeen(scope: string, seen: SaidSeen, store?: Storage): void {
    const target = saidUnreadStore(store);
    if (!target) return;
    try {
        target.setItem(saidUnreadStorageKey(scope), JSON.stringify(seen));
    } catch {
        // The chat must not break because a mark could not be written.
    }
}

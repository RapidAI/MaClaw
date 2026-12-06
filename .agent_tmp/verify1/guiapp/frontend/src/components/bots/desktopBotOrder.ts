// The order of the MBot list.
//
// Before the person drags a row, the list is sorted by name. After that the
// order they arranged is kept on this computer (see desktop_bot_order.db in
// the GUI data directory) and read back when the list is opened again.
//
// The module holds only the pure parts: the name order, the way a stored
// order is applied to a list that changed, and the arithmetic of a drag.
// The list itself stays in hub order, so a hub list, a create or a delete
// can never quietly undo the order the person arranged.

export interface OrderedBot {
    id: string;
    title: string;
}

// One collator per locale. Building one is not cheap (it makes sort
// tables), and the list rebuilds its order on every pointer move of a drag.
const collatorCache = new Map<string, Intl.Collator>();

// The collator the app's languages need: Bot 2 before Bot 10, and Chinese
// names in pinyin rather than by code point.
//
// The pinyin collation is pinned with the -u-co-pinyin extension on both
// Chinese locales. CLDR gives zh-Hant the *stroke* collation by default, so
// a traditional Chinese interface would sort 阿凡提 after 小模型训练 unless
// the extension says pinyin.
export function botNameCollator(lang?: string): Intl.Collator {
    const raw = String(lang || '').trim().toLowerCase();
    let locale = 'en';
    if (raw.startsWith('zh')) {
        locale = /hant|tw|hk|mo/.test(raw) ? 'zh-Hant-TW-u-co-pinyin' : 'zh-Hans-CN-u-co-pinyin';
    } else if (raw.startsWith('mn')) {
        locale = 'mn';
    }
    const cached = collatorCache.get(locale);
    if (cached) return cached;
    let collator: Intl.Collator;
    try {
        collator = new Intl.Collator(locale, { numeric: true, sensitivity: 'base' });
    } catch {
        try {
            collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
        } catch {
            collator = {
                compare: (a: string, b: string) => (a === b ? 0 : a < b ? -1 : 1),
            } as Intl.Collator;
        }
    }
    collatorCache.set(locale, collator);
    return collator;
}

// The name order. A bot without a name sorts last, and the id breaks a tie
// so the order never wobbles between two loads.
export function sortBotsByName<T extends OrderedBot>(bots: T[], lang?: string): T[] {
    const collator = botNameCollator(lang);
    return [...bots].sort((left, right) => {
        const a = String(left.title || '').trim();
        const b = String(right.title || '').trim();
        if (!a && b) return 1;
        if (a && !b) return -1;
        const byName = collator.compare(a, b);
        if (byName !== 0) return byName;
        return left.id < right.id ? -1 : left.id > right.id ? 1 : 0;
    });
}

// The stored order applied to the list as it is now. The rows the person
// arranged come first in that order; a row that was created later has no
// place in it yet and joins at the end, in name order.
export function applyBotOrder<T extends OrderedBot>(bots: T[], order: string[], lang?: string): T[] {
    const stored = Array.isArray(order) ? order.map(id => String(id || '').trim()).filter(Boolean) : [];
    if (stored.length === 0) return sortBotsByName(bots, lang);
    const byId = new Map(bots.map(bot => [bot.id, bot]));
    const placed = new Set<string>();
    const out: T[] = [];
    for (const id of stored) {
        const bot = byId.get(id);
        if (!bot || placed.has(id)) continue;
        placed.add(id);
        out.push(bot);
    }
    const rest = bots.filter(bot => !placed.has(bot.id));
    return [...out, ...sortBotsByName(rest, lang)];
}

// The ids of a list in the order they are shown.
export function botOrderIds<T extends OrderedBot>(bots: T[]): string[] {
    return bots.map(bot => bot.id);
}

// Two orders are the same when they hold the same ids in the same places.
// An order that is not known is never the same as another one.
export function sameBotOrder(left: string[], right: string[] | null | undefined): boolean {
    if (!right || left.length !== right.length) return false;
    for (let index = 0; index < left.length; index += 1) {
        if (left[index] !== right[index]) return false;
    }
    return true;
}

// A row moved to another place. The list keeps every id it had.
export function moveBotToIndex(ids: string[], botId: string, index: number): string[] {
    const from = ids.indexOf(botId);
    if (from < 0) return [...ids];
    const rest = ids.filter(id => id !== botId);
    const target = Math.max(0, Math.min(rest.length, index));
    return [...rest.slice(0, target), botId, ...rest.slice(target)];
}

// Where a dragged row lands. The rows are the ones on screen, top to bottom;
// the pointer belongs before the first row whose middle it has not passed.
export function dropIndexForPointer(midpoints: number[], pointerY: number): number {
    for (let i = 0; i < midpoints.length; i += 1) {
        if (pointerY < midpoints[i]) return i;
    }
    return midpoints.length;
}

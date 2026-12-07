// The relative-time wording for a task, shared by the task list and the 布宝
// board so one task reads the same in both places.
//
// The rule is calendar-day based once a task is more than a day old: "昨天"
// means the previous day, not "24 hours ago". A task from two days ago at
// 23:00 is "2 天前" this morning, even though only 26 hours have passed.

import { localizeText } from "../../i18n";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** Relative time for a timestamp in epoch ms. `nowMs` is injectable for
 * tests. The caller owns the "no timestamp at all" case (an empty string, a
 * zero recency): this returns "" only for a value that is not a timestamp. */
export function relativeTimeLabel(timestampMs: number, lang: string | undefined, nowMs: number = Date.now()): string {
    if (!Number.isFinite(timestampMs)) return "";
    const now = new Date(nowMs);
    const date = new Date(timestampMs);
    const delta = Math.max(0, nowMs - timestampMs);
    if (delta < MINUTE) return localizeText(lang, "Just now", "刚刚", "剛剛");
    if (delta < HOUR) {
        const n = Math.max(1, Math.floor(delta / MINUTE));
        return n === 1
            ? localizeText(lang, "1 minute ago", "1 分钟前", "1 分鐘前")
            : localizeText(lang, `${n} minutes ago`, `${n} 分钟前`, `${n} 分鐘前`);
    }
    if (delta < DAY) {
        const n = Math.max(1, Math.floor(delta / HOUR));
        return n === 1
            ? localizeText(lang, "1 hour ago", "1 小时前", "1 小時前")
            : localizeText(lang, `${n} hours ago`, `${n} 小时前`, `${n} 小時前`);
    }
    const startOf = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    const dayDiff = Math.round((startOf(now) - startOf(date)) / DAY);
    if (dayDiff <= 1) return localizeText(lang, "Yesterday", "昨天", "昨天");
    return localizeText(lang, `${dayDiff} days ago`, `${dayDiff} 天前`, `${dayDiff} 天前`);
}

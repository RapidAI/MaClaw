import type { DesktopBotMessage } from './desktopBots';

const MIN_VALID_TS_MS = Date.UTC(2020, 0, 1);
const MAX_VALID_TS_MS = Date.UTC(2100, 0, 1);
const BASE36_ID_TS = /^(?:m|u|a|msg)-([0-9a-z]{7,10})-/i;
const ENGLISH_MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

export const DEFAULT_CHAT_TIME_GAP_MS = 5 * 60 * 1000;

function normalizeEpochMs(raw: number | undefined): number {
    if (typeof raw !== 'number' || !Number.isFinite(raw) || raw <= 0) return 0;
    const ms = raw < 1e12 ? Math.round(raw * 1000) : Math.round(raw);
    return ms >= MIN_VALID_TS_MS && ms <= MAX_VALID_TS_MS ? ms : 0;
}

/**
 * Extracts a best-effort epoch millisecond timestamp from a DesktopBotMessage.
 * Prefers serverAt, then createdAt, then conversationAt, then the base-36
 * timestamp embedded in local messageID() values (m-<base36ms>-<rand>).
 */
export function desktopBotMessageTimestampMs(
    message: Pick<DesktopBotMessage, 'id' | 'serverAt' | 'createdAt' | 'conversationAt'> | undefined,
): number {
    if (!message) return 0;
    const direct = normalizeEpochMs(message.serverAt)
        || normalizeEpochMs(message.createdAt)
        || normalizeEpochMs(message.conversationAt);
    if (direct > 0) return direct;
    const id = (message.id || '').trim();
    const match = BASE36_ID_TS.exec(id);
    if (match) {
        const parsed = parseInt(match[1], 36);
        if (parsed >= MIN_VALID_TS_MS && parsed <= MAX_VALID_TS_MS) {
            return parsed;
        }
    }
    return 0;
}

function localDayStart(tsMs: number): number {
    const d = new Date(tsMs);
    return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
}

export function shouldShowChatTimeDivider(
    prevMs: number,
    currMs: number,
    gapMs: number = DEFAULT_CHAT_TIME_GAP_MS,
): boolean {
    if (currMs <= 0) return false;
    if (prevMs <= 0) return true;
    if (localDayStart(prevMs) !== localDayStart(currMs)) return true;
    return Math.abs(currMs - prevMs) >= gapMs;
}

function pad2(n: number): string {
    return n < 10 ? `0${n}` : `${n}`;
}

export function formatChatTimeDivider(tsMs: number, lang: string, nowMs: number = Date.now()): string {
    if (tsMs <= 0) return '';
    const d = new Date(tsMs);
    const now = new Date(nowMs);
    const hhmm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
    const isEn = (lang || '').toLowerCase().startsWith('en');

    const dayDiff = Math.round((localDayStart(nowMs) - localDayStart(tsMs)) / (24 * 60 * 60 * 1000));
    if (dayDiff === 0) {
        return hhmm;
    }
    if (dayDiff === 1) {
        return isEn ? `Yesterday ${hhmm}` : `昨天 ${hhmm}`;
    }
    const sameYear = d.getFullYear() === now.getFullYear();
    if (isEn) {
        const mon = ENGLISH_MONTHS[d.getMonth()];
        return sameYear
            ? `${mon} ${d.getDate()}, ${hhmm}`
            : `${mon} ${d.getDate()}, ${d.getFullYear()}, ${hhmm}`;
    }
    const md = `${d.getMonth() + 1}月${d.getDate()}日`;
    return sameYear ? `${md} ${hhmm}` : `${d.getFullYear()}年${md} ${hhmm}`;
}

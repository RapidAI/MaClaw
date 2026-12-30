import { describe, expect, it } from 'vitest';
import {
    desktopBotMessageTimestampMs,
    formatChatTimeDivider,
    shouldShowChatTimeDivider,
} from './chatTimeDivider';

describe('chatTimeDivider', () => {
    it('extracts timestamps from serverAt, createdAt, conversationAt, or base36 message id', () => {
        const ts = new Date(2026, 11, 29, 22, 49, 0).getTime();
        expect(desktopBotMessageTimestampMs({ id: 'x', serverAt: ts })).toBe(ts);
        expect(desktopBotMessageTimestampMs({ id: 'x', serverAt: Math.floor(ts / 1000) })).toBe(ts);
        expect(desktopBotMessageTimestampMs({ id: 'x', createdAt: ts })).toBe(ts);
        expect(desktopBotMessageTimestampMs({ id: 'x', conversationAt: ts })).toBe(ts);
        expect(desktopBotMessageTimestampMs({ id: `m-${ts.toString(36)}-abc123` })).toBe(ts);
        expect(desktopBotMessageTimestampMs({ id: 'u1' })).toBe(0);
    });

    it('shows divider on first timestamped message, on day change, or after 5-minute gap', () => {
        const t0 = new Date(2026, 11, 29, 22, 49, 0).getTime();
        expect(shouldShowChatTimeDivider(0, t0)).toBe(true);
        expect(shouldShowChatTimeDivider(t0, t0 + 2 * 60 * 1000)).toBe(false);
        expect(shouldShowChatTimeDivider(t0, t0 + 5 * 60 * 1000)).toBe(true);
        const nextDay = new Date(2026, 11, 30, 0, 1, 0).getTime();
        expect(shouldShowChatTimeDivider(new Date(2026, 11, 29, 23, 59, 0).getTime(), nextDay)).toBe(true);
        expect(shouldShowChatTimeDivider(t0, 0)).toBe(false);
    });

    it('formats today, yesterday, same-year, and prior-year labels in zh and en', () => {
        const now = new Date(2026, 11, 30, 14, 0, 0).getTime();
        const today = new Date(2026, 11, 30, 9, 5, 0).getTime();
        const yesterday = new Date(2026, 11, 29, 22, 49, 0).getTime();
        const earlierThisYear = new Date(2026, 11, 25, 18, 30, 0).getTime();
        const lastYear = new Date(2025, 4, 8, 7, 15, 0).getTime();

        expect(formatChatTimeDivider(today, 'zh-Hans', now)).toBe('09:05');
        expect(formatChatTimeDivider(yesterday, 'zh-Hans', now)).toBe('昨天 22:49');
        expect(formatChatTimeDivider(earlierThisYear, 'zh-Hans', now)).toBe('12月25日 18:30');
        expect(formatChatTimeDivider(lastYear, 'zh-Hans', now)).toBe('2025年5月8日 07:15');

        expect(formatChatTimeDivider(today, 'en', now)).toBe('09:05');
        expect(formatChatTimeDivider(yesterday, 'en', now)).toBe('Yesterday 22:49');
        expect(formatChatTimeDivider(earlierThisYear, 'en', now)).toBe('Dec 25, 18:30');
        expect(formatChatTimeDivider(lastYear, 'en', now)).toBe('May 8, 2025, 07:15');
    });
});

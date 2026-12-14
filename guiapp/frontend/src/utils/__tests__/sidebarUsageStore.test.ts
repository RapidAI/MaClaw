import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    EMPTY_SIDEBAR_USAGE,
    getSidebarUsage,
    patchSidebarUsage,
    resetSidebarUsageForTests,
    setSidebarCredits,
    setSidebarProviders,
    setSidebarUsage,
    subscribeSidebarUsage,
} from '../sidebarUsageStore';

afterEach(() => {
    resetSidebarUsageForTests();
});

describe('sidebarUsageStore', () => {
    it('keeps the same snapshot when a poll returns the same numbers', () => {
        const listener = vi.fn();
        const stop = subscribeSidebarUsage(listener);
        setSidebarUsage({ ...EMPTY_SIDEBAR_USAGE, provider: 'hub', total: 12 });
        const first = getSidebarUsage().usage;
        setSidebarUsage({ ...EMPTY_SIDEBAR_USAGE, provider: 'hub', total: 12 });
        expect(getSidebarUsage().usage).toBe(first);
        expect(listener).toHaveBeenCalledTimes(1);
        stop();
    });

    it('notifies when the numbers change and leaves the other fields alone', () => {
        setSidebarProviders([{ name: 'hub', url: '', isHubService: true, configured: true }]);
        setSidebarUsage({ ...EMPTY_SIDEBAR_USAGE, provider: 'hub', total: 4 });
        const providers = getSidebarUsage().providers;
        setSidebarCredits({
            authorized: true,
            total: 100,
            used: 0,
            remaining: 100,
            available: 100,
            showPeriodAvailable: false,
            tokensPerCredit: 1,
            expiresAt: '',
            unlimited: false,
            status: 'ok',
            retryAfterSeconds: 0,
            retryAfterAt: '',
        });
        expect(getSidebarUsage().usage.total).toBe(4);
        expect(getSidebarUsage().providers).toBe(providers);
        expect(getSidebarUsage().credits?.remaining).toBe(100);
    });

    it('patches the provider name without dropping the token counts', () => {
        setSidebarUsage({ ...EMPTY_SIDEBAR_USAGE, provider: 'hub', total: 9, input: 3 });
        patchSidebarUsage({ provider: 'other' });
        expect(getSidebarUsage().usage.provider).toBe('other');
        expect(getSidebarUsage().usage.total).toBe(9);
        expect(getSidebarUsage().usage.input).toBe(3);
    });
});

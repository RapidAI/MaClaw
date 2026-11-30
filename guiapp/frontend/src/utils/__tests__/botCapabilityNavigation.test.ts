import { describe, expect, it, vi } from 'vitest';
import { consumeBotCapabilityReturn, openBotCapabilityManager } from '../botCapabilityNavigation';

describe('botCapabilityNavigation', () => {
    it('opens the matching management page and marks exactly one return', () => {
        const handler = vi.fn();
        window.addEventListener('maclaw:open-gui-nav', handler);
        try {
            consumeBotCapabilityReturn();

            openBotCapabilityManager('mcp');
            expect(handler).toHaveBeenCalledTimes(1);
            expect((handler.mock.calls[0][0] as CustomEvent).detail).toEqual({ id: 'mcp' });
            expect(consumeBotCapabilityReturn()).toBe(true);
            expect(consumeBotCapabilityReturn()).toBe(false);

            openBotCapabilityManager('skills');
            expect((handler.mock.calls[1][0] as CustomEvent).detail).toEqual({ id: 'skills' });
            expect(consumeBotCapabilityReturn()).toBe(true);
        } finally {
            window.removeEventListener('maclaw:open-gui-nav', handler);
        }
    });
});

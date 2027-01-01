import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { getHubToolPoliciesMock, eventsOnMock } = vi.hoisted(() => ({
    getHubToolPoliciesMock: vi.fn(),
    eventsOnMock: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetHubToolPolicies: getHubToolPoliciesMock,
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: eventsOnMock,
}));

import {
    ALWAYS_ENABLED_TOOL_KEYS,
    isToolDisabledByPolicy,
    sanitizeDisabledToolKeys,
    TOOL_POLICIES_UPDATED_EVENT,
    useHubToolPolicies,
} from '../hubToolPolicies';

describe('hubToolPolicies', () => {
    beforeEach(() => {
        getHubToolPoliciesMock.mockReset();
        eventsOnMock.mockReset();
    });

    it('never disables exempt tools even if returned by Hub', () => {
        const exempt = [
            'virtual-repository',
            'github-repo-maint',
            'survey',
            'meeting',
            'browser-extension',
            'vscode',
            'vscode-ext',
        ];
        const disabled = sanitizeDisabledToolKeys([...exempt, 'mcp-server', 'bot-node']);
        for (const key of exempt) {
            expect(ALWAYS_ENABLED_TOOL_KEYS.has(key)).toBe(true);
            expect(disabled.has(key)).toBe(false);
            expect(isToolDisabledByPolicy(key, new Set(exempt))).toBe(false);
        }
        expect(disabled.has('mcp-server')).toBe(true);
        expect(disabled.has('bot-node')).toBe(true);
        expect(isToolDisabledByPolicy('mcp-server', disabled)).toBe(true);
        expect(isToolDisabledByPolicy('remote-control', disabled)).toBe(false);
    });

    it('handles empty and nullish inputs safely', () => {
        expect(sanitizeDisabledToolKeys(null).size).toBe(0);
        expect(sanitizeDisabledToolKeys(undefined).size).toBe(0);
        expect(sanitizeDisabledToolKeys(['', '  ']).size).toBe(0);
    });

    it('fetches disabled tools on mount and refreshes immediately on Hub push or window focus', async () => {
        const listeners = new Map<string, () => void>();
        eventsOnMock.mockImplementation((topic: string, cb: () => void) => {
            listeners.set(topic, cb);
            return () => listeners.delete(topic);
        });
        getHubToolPoliciesMock
            .mockResolvedValueOnce({ disabled_tools: ['mcp-server', 'vscode', 'vscode-ext'] })
            .mockResolvedValueOnce({ disabled_tools: ['mcp-server', 'bot-node'] })
            .mockResolvedValueOnce({ disabled_tools: [] });

        const { result } = renderHook(() => useHubToolPolicies(true));

        await waitFor(() => {
            expect(result.current.has('mcp-server')).toBe(true);
        });
        expect(result.current.has('vscode')).toBe(false);
        expect(result.current.has('vscode-ext')).toBe(false);
        expect(listeners.has(TOOL_POLICIES_UPDATED_EVENT)).toBe(true);

        // Push event triggers immediate refresh.
        act(() => {
            listeners.get(TOOL_POLICIES_UPDATED_EVENT)?.();
        });
        await waitFor(() => {
            expect(result.current.has('bot-node')).toBe(true);
        });

        // Returning focus to the desktop window refreshes once past the short cooldown.
        const nowSpy = vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 2_000);
        try {
            act(() => {
                window.dispatchEvent(new Event('focus'));
            });
            await waitFor(() => {
                expect(result.current.size).toBe(0);
            });
        } finally {
            nowSpy.mockRestore();
        }
    });
});

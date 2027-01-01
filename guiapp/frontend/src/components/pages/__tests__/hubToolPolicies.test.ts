import { describe, expect, it } from 'vitest';
import {
    ALWAYS_ENABLED_TOOL_KEYS,
    isToolDisabledByPolicy,
    sanitizeDisabledToolKeys,
} from '../hubToolPolicies';

describe('hubToolPolicies', () => {
    it('never disables exempt tools even if returned by Hub', () => {
        const exempt = [
            'virtual-repository',
            'github-repo-maint',
            'survey',
            'meeting',
            'browser-extension',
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
        expect(isToolDisabledByPolicy('vscode', disabled)).toBe(false);
    });

    it('handles empty and nullish inputs safely', () => {
        expect(sanitizeDisabledToolKeys(null).size).toBe(0);
        expect(sanitizeDisabledToolKeys(undefined).size).toBe(0);
        expect(sanitizeDisabledToolKeys(['', '  ']).size).toBe(0);
    });
});

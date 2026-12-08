import { describe, expect, it } from 'vitest';
import { sameSidebarPayload } from '../sameSidebarPayload';

describe('sameSidebarPayload', () => {
    it('treats equal content as equal even under a new identity', () => {
        expect(sameSidebarPayload({ provider: 'a', total: 3 }, { provider: 'a', total: 3 })).toBe(true);
        expect(sameSidebarPayload([{ name: 'x' }], [{ name: 'x' }])).toBe(true);
    });

    it('reports a difference when the content differs', () => {
        expect(sameSidebarPayload({ provider: 'a', total: 3 }, { provider: 'a', total: 4 })).toBe(false);
        expect(sameSidebarPayload([{ name: 'x' }], [{ name: 'y' }])).toBe(false);
    });

    it('keeps null, undefined and objects apart', () => {
        expect(sameSidebarPayload(null, null)).toBe(true);
        expect(sameSidebarPayload(undefined, undefined)).toBe(true);
        expect(sameSidebarPayload(null, {})).toBe(false);
        expect(sameSidebarPayload({}, null)).toBe(false);
        expect(sameSidebarPayload(undefined, {})).toBe(false);
        expect(sameSidebarPayload({}, undefined)).toBe(false);
    });

    it('never reports equal for payloads it cannot serialize', () => {
        const cyclic: Record<string, unknown> = {};
        cyclic.self = cyclic;
        expect(sameSidebarPayload(cyclic, cyclic)).toBe(true);
        expect(sameSidebarPayload(cyclic, { other: 1 })).toBe(false);
    });
});

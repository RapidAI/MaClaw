import { describe, expect, it } from 'vitest';
import { reduceSkydiveStatus, SKYDIVE_INITIAL_STATE } from '../skydiveStatus';

describe('reduceSkydiveStatus', () => {
    it('accepts only a strictly newer seq', () => {
        let state = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 0, armed: false, phase: 'off', reason: '', pending_wake: false, session_key: '',
        });
        expect(state.seq).toBe(0);
        expect(state.phase).toBe('off');

        state = reduceSkydiveStatus(state, {
            seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess',
        });
        expect(state.seq).toBe(2);
        expect(state.phase).toBe('acting');
        expect(state.sessionKey).toBe('sess');

        const stale = reduceSkydiveStatus(state, {
            seq: 1, armed: true, phase: 'on', reason: 'stale', pending_wake: false, session_key: 'old',
        });
        expect(stale).toBe(state);
        const duplicate = reduceSkydiveStatus(state, {
            seq: 2, armed: false, phase: 'off', reason: 'dup', pending_wake: false, session_key: 'other',
        });
        expect(duplicate).toBe(state);

        const next = reduceSkydiveStatus(state, {
            seq: 3, armed: true, phase: 'on', reason: 'chat_busy', pending_wake: true, session_key: 'sess',
        });
        expect(next.seq).toBe(3);
        expect(next.phase).toBe('on');
        expect(next.pendingWake).toBe(true);
        expect(next.reason).toBe('chat_busy');
    });

    it('tolerates the optional paused_until field on status payloads', () => {
        const start = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 5, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess', paused_until: 0,
        });
        const paused = reduceSkydiveStatus(start, {
            seq: 6, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess', paused_until: 1797669000,
        });
        expect(paused.seq).toBe(6);
        expect(paused.phase).toBe('on');
        expect(paused.armed).toBe(true);
        expect(paused.sessionKey).toBe('sess');
        expect(Object.keys(paused).sort()).toEqual(['armed', 'pendingWake', 'phase', 'reason', 'seq', 'sessionKey']);
    });

    it('applies payloads without seq for older bindings and mocks', () => {
        const start = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 4, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
        });
        const next = reduceSkydiveStatus(start, { armed: false, phase: 'off' });
        expect(next.armed).toBe(false);
        expect(next.phase).toBe('off');
        expect(next.seq).toBe(4);
        expect(reduceSkydiveStatus(next, null)).toBe(next);
    });
});

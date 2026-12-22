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
        expect(Object.keys(paused).sort()).toEqual(['armed', 'micError', 'micOwner', 'painting', 'pendingConfirm', 'pendingWake', 'phase', 'reason', 'seq', 'sessionKey', 'stopShortcutAvailable', 'stopShortcutChord', 'workCardCompact', 'workCardShown']);
        expect(paused.pendingConfirm).toBeNull();
    });

    it('carries pending_confirm through the reducer and clears it when absent', () => {
        const parked = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 1, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
            pending_confirm: { tool: 'computer_key', summary: '按 enter 键', expires_at: 1797669000 },
        });
        expect(parked.pendingConfirm).toEqual({ tool: 'computer_key', summary: '按 enter 键', expires_at: 1797669000 });
        const cleared = reduceSkydiveStatus(parked, {
            seq: 2, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
        });
        expect(cleared.pendingConfirm).toBeNull();
        const nullPending = reduceSkydiveStatus(cleared, {
            seq: 3, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
            pending_confirm: null,
        });
        expect(nullPending.pendingConfirm).toBeNull();
    });

    it('carries stop_shortcut_available and defaults absent to previous value', () => {
        expect(SKYDIVE_INITIAL_STATE.stopShortcutAvailable).toBe(true);
        const unavailable = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 1, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
            stop_shortcut_available: false,
        });
        expect(unavailable.stopShortcutAvailable).toBe(false);
        // Older payloads omit the flag: keep the last known value.
        const kept = reduceSkydiveStatus(unavailable, {
            seq: 2, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
        });
        expect(kept.stopShortcutAvailable).toBe(false);
        const available = reduceSkydiveStatus(kept, {
            seq: 3, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
            stop_shortcut_available: true,
        });
        expect(available.stopShortcutAvailable).toBe(true);
    });

    it('carries painting through the reducer and defaults absent to previous value', () => {
        expect(SKYDIVE_INITIAL_STATE.painting).toBe(false);
        const painting = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 1, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess', painting: true,
        });
        expect(painting.painting).toBe(true);
        const kept = reduceSkydiveStatus(painting, {
            seq: 2, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess',
        });
        expect(kept.painting).toBe(true);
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

    it('tracks mic ownership, native card visibility and mic error fields', () => {
        const claimed = reduceSkydiveStatus(SKYDIVE_INITIAL_STATE, {
            seq: 1, armed: true, phase: 'on', mic_owner: 'work_card', work_card_shown: true,
        });
        expect(claimed.micOwner).toBe('work_card');
        expect(claimed.workCardShown).toBe(true);
        const kept = reduceSkydiveStatus(claimed, { seq: 2, armed: true, phase: 'acting' });
        expect(kept.micOwner).toBe('work_card');
        expect(kept.workCardShown).toBe(true);
        const failed = reduceSkydiveStatus(kept, {
            seq: 3, armed: false, phase: 'off', mic_owner: 'rail', mic_error: '麦克风已断开',
        });
        expect(failed.micOwner).toBe('rail');
        expect(failed.micError).toBe('麦克风已断开');
        const nextArm = reduceSkydiveStatus(failed, {
            seq: 4, armed: true, phase: 'on', mic_owner: 'rail', mic_error: '',
        });
        expect(nextArm.micError).toBe('');
    });
});

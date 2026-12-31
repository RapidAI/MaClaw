import { describe, expect, it } from 'vitest';
import { BOT_PENDING_REPLY_WAIT_MS } from './desktopBots';
import { activeRunsOccupy, botBusyPhase, reattachStalePending, turnRetiredByHub, TURN_GONE_GRACE_MS } from './desktopBotBusy';

const running = { run_id: 'run_6468df58', status: 'running', phase: 'execute' };

function staleId(now: number): string {
    return `m-${(now - BOT_PENDING_REPLY_WAIT_MS - 1000).toString(36)}-old`;
}

describe('bot busy from Hub active runs', () => {
    it('stays busy while Hub lists a running run, even when the bubble is past the clock', () => {
        const now = Date.now();
        const phase = botBusyPhase({
            hubReachable: true,
            runs: [running],
            turnLive: false,
            pending: [{ pending: true, phase: 'execute', stale: true }],
        });
        expect(phase).toBe('execute');
        expect(activeRunsOccupy([running])).toBe(true);
        expect(now).toBeGreaterThan(0);
    });

    it('is free when Hub answers and lists no run', () => {
        expect(botBusyPhase({
            hubReachable: true,
            runs: [],
            turnLive: false,
            pending: [{ pending: true, stale: true }],
        })).toBe('');
    });

    it('uses the clock only when Hub cannot be read', () => {
        expect(botBusyPhase({
            hubReachable: false,
            runs: [],
            turnLive: false,
            pending: [{ pending: true, phase: 'execute', stale: false }],
        })).toBe('execute');
        expect(botBusyPhase({
            hubReachable: false,
            runs: [running],
            turnLive: false,
            pending: [{ pending: true, stale: true }],
        })).toBe('');
    });

    it('keeps a turn this page just admitted before Hub lists it', () => {
        expect(botBusyPhase({
            hubReachable: true,
            runs: [],
            turnLive: true,
            pending: [{ pending: true, phase: 'execute', stale: false }],
        })).toBe('execute');
    });

    it('marks bot busy when a server-side commitment projection is in_progress or verifying', () => {
        expect(botBusyPhase({
            hubReachable: true,
            runs: [{ run_id: 'run_eafa2269', status: 'in_progress', commitment_status: 'in_progress' }],
            turnLive: false,
            pending: [],
        })).toBe('execute');
        expect(botBusyPhase({
            hubReachable: true,
            runs: [{ run_id: 'run_verify', status: 'verifying', commitment_status: 'verifying' }],
            turnLive: false,
            pending: [],
        })).toBe('execute');
        expect(botBusyPhase({
            hubReachable: true,
            runs: [{ status: 'waiting', commitment_status: 'waiting' }],
            turnLive: false,
            pending: [],
        })).toBe('');
        expect(botBusyPhase({
            hubReachable: true,
            runs: [{ run_id: 'run_ask', status: 'in_progress', commitment_status: 'in_progress', waiting_for_user: true }],
            turnLive: false,
            pending: [],
        })).toBe('');
    });
});

describe('a turn Hub no longer lists is over', () => {
    const old = { hubSeen: true, misses: 2, ageMs: TURN_GONE_GRACE_MS + 1000 };

    it('retires a turn Hub listed before and dropped after', () => {
        expect(turnRetiredByHub(old)).toBe(true);
    });

    it('keeps a turn Hub never listed', () => {
        expect(turnRetiredByHub({ ...old, hubSeen: false })).toBe(false);
    });

    it('does not retire on the first empty read', () => {
        expect(turnRetiredByHub({ ...old, misses: 1 })).toBe(false);
    });

    it('does not retire a turn that is too young to have been listed', () => {
        expect(turnRetiredByHub({ ...old, ageMs: 1000 })).toBe(false);
    });
});

describe('reattach only a bubble that already carries the run', () => {
    it('keeps that bubble pending and takes the run phase', () => {
        const now = Date.now();
        const bubble = { role: 'assistant' as const, pending: true, id: staleId(now), runId: 'run_6468df58', phase: 'plan' as const };
        const next = reattachStalePending([bubble], [running]);
        expect(next[0].pending).toBe(true);
        expect(next[0].runId).toBe('run_6468df58');
        expect(next[0].phase).toBe('execute');
    });

    it('does not attach a bubble that carries no run id', () => {
        const now = Date.now();
        const messages: Array<{ role: 'assistant'; pending: boolean; id: string; runId?: string }> = [
            { role: 'assistant', pending: true, id: staleId(now) },
        ];
        const next = reattachStalePending(messages, [running]);
        expect(next).toBe(messages);
        expect(next[0].runId).toBeUndefined();
    });

    it('does not move a bubble onto a different run', () => {
        const bubble = { role: 'assistant' as const, pending: true, id: 'm-1', runId: 'run_other' };
        const next = reattachStalePending([bubble], [running]);
        expect(next[0].runId).toBe('run_other');
        expect(next).toEqual([bubble]);
    });
});

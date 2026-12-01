// @vitest-environment jsdom
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import {
    CloudAgentListRow,
    TaskPlaceIcon,
    asCloudAgentListItem,
    cloudAgentRecency,
    cloudListTurnRunning,
    cloudTurnOutcomeKind,
    cloudTurnRunning,
    mixRecentEntries,
    noteCloudTurn,
    reloadCloudTurnOutcomesForTests,
    resetCloudTurnNotes,
    taskPlaceStamp,
} from '../taskPlace';

afterEach(() => {
    cleanup();
    resetCloudTurnNotes();
});

/** The run state rides the row's time line (刚刚 · 进行中); idle leaves the
 *  bare time (or nothing when the row has no time at all). */
function cloudRowTimeLine(): string {
    return screen.getByTestId('cloud-agent-task-row').querySelector('time')?.textContent ?? '';
}

function cloudRowHasTimeLine(): boolean {
    return screen.getByTestId('cloud-agent-task-row').querySelector('time') !== null;
}

describe('task place', () => {
    it('drops a missing or zero time and keeps a real stamp', () => {
        expect(taskPlaceStamp(0)).toBe(0);
        expect(taskPlaceStamp('')).toBe(0);
        expect(taskPlaceStamp('0001-01-01T00:00:00Z')).toBe(0);
        expect(taskPlaceStamp('2026-11-23T00:00:00Z')).toBe(Date.parse('2026-11-23T00:00:00Z'));
    });

    it('mixes local and cloud by time and the cap counts both', () => {
        const mixed = mixRecentEntries(
            [{ key: 'local-a', at: 3_000 }, { key: 'local-b', at: 1_000 }],
            [{ id: 'cag_1', at: 2_000 }],
            5,
        );
        expect(mixed.order['local-a']).toBe(0);
        expect(mixed.order['cloud:cag_1']).toBe(1);
        expect(mixed.order['local-b']).toBe(2);

        const capped = mixRecentEntries(
            [{ key: 'local-a', at: 3_000 }],
            [{ id: 'cag_1', at: 2_000 }],
            1,
        );
        expect(capped.order).toEqual({ 'local-a': 0 });
    });

    it('skips a deleted row and reads either json casing', () => {
        expect(asCloudAgentListItem({ id: 'cag_gone', status: 'deleted' })).toBeNull();
        expect(asCloudAgentListItem({ ID: 'cag_x', Name: '演示', Kind: 'coding', UpdatedAt: '2026-11-23T00:00:00Z' })).toEqual({
            id: 'cag_x',
            name: '演示',
            kind: 'coding',
            status: '',
            updatedAt: '2026-11-23T00:00:00Z',
        });
        const finished = asCloudAgentListItem({ id: 'cag_d', status: 'idle', last_turn_status: 'finished' });
        expect(finished).toMatchObject({
            id: 'cag_d',
            status: 'idle',
            lastTurnStatus: 'finished',
        });
        expect(finished).not.toHaveProperty('lastTurnRequestId');
        expect(asCloudAgentListItem({
            id: 'cag_d',
            status: 'idle',
            last_turn_status: 'finished',
            last_turn_request_id: 'req-2',
        })).toMatchObject({ lastTurnStatus: 'finished', lastTurnRequestId: 'req-2' });
    });

    it('scores recency from the server stamp alone', () => {
        const item = asCloudAgentListItem({ id: 'cag_old', kind: 'session', updated_at: '0001-01-01T00:00:00Z' });
        expect(item).not.toBeNull();
        expect(cloudAgentRecency(item!)).toBe(0);
        const ran = asCloudAgentListItem({ id: 'cag_new', kind: 'session', updated_at: '2026-11-23T12:00:00Z' });
        expect(cloudAgentRecency(ran!)).toBe(Date.parse('2026-11-23T12:00:00Z'));
    });

    it('draws a laptop for a local task and a cloud outline for a cloud task', () => {
        render(<><TaskPlaceIcon place="local" lang="zh" /><TaskPlaceIcon place="cloud" lang="zh" /></>);
        expect(screen.getByTestId('task-place-icon-local').getAttribute('aria-label')).toBe('本地任务');
        expect(screen.getByTestId('task-place-icon-cloud').getAttribute('aria-label')).toBe('云端任务');
        expect(screen.getByTestId('task-place-icon-cloud').innerHTML).not.toContain('M12 13v5');
    });

    it('maps the instance status onto the mark and the time line', () => {
        const row = { id: 'cag_s', name: '', kind: 'session', status: 'stopped', updatedAt: '' };
        const { rerender } = render(<CloudAgentListRow item={row} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('paused');
        expect(cloudRowTimeLine()).toBe('已暂停');
        expect(screen.getByTestId('task-status-mark').getAttribute('aria-label')).toBe('已暂停');

        rerender(<CloudAgentListRow item={{ ...row, status: 'provision_failed' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('failed');
        expect(cloudRowTimeLine()).toBe('需要处理');

        rerender(<CloudAgentListRow item={{ ...row, status: 'idle' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('idle');
        expect(screen.getByTestId('task-status-mark').getAttribute('aria-label')).toBe('未开始');
        // An idle row adds no word and, with no time at all, no line either —
        // the kind word (会话/编程) lives in the folder grouping, not the row.
        expect(cloudRowHasTimeLine()).toBe(false);
        expect(screen.getByTestId('cloud-agent-task-row').textContent).not.toContain('会话');

        // A finished turn uses the same completed mark as a local task that has output.
        rerender(<CloudAgentListRow item={{ ...row, status: 'idle', lastTurnStatus: 'finished' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('completed');
        expect(screen.getByTestId('task-status-mark').getAttribute('aria-label')).toBe('已完成');
        expect(cloudRowTimeLine()).toBe('已完成');

        rerender(<CloudAgentListRow item={{ ...row, status: 'idle', lastTurnStatus: 'cancelled' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('cancelled');

        rerender(<CloudAgentListRow item={{ ...row, status: 'idle', lastTurnStatus: 'interrupted' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('pending');

        // The instance row can still say idle while the newest turn is running.
        rerender(<CloudAgentListRow item={{ ...row, status: 'idle', lastTurnStatus: 'running' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('running');
        expect(screen.getByTestId('task-status-mark').getAttribute('aria-label')).toBe('进行中');
        expect(screen.getByRole('button', { name: /进行中/ }).getAttribute('title')).toContain('进行中');

        // Stopping the instance stays the paused mark even after a finished turn,
        // and even when the cancel has not landed on the turn row yet.
        rerender(<CloudAgentListRow item={{ ...row, status: 'stopped', lastTurnStatus: 'finished' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('paused');
        rerender(<CloudAgentListRow item={{ ...row, status: 'stopped', lastTurnStatus: 'running' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('paused');
        expect(cloudTurnRunning('cag_s', 'stopped', 'running')).toBe(false);
        expect(cloudListTurnRunning('provision_failed', 'running')).toBe(false);

        // The instance row can still say running after the newest turn finished.
        rerender(<CloudAgentListRow item={{ ...row, status: 'running', lastTurnStatus: 'finished' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('completed');
        expect(cloudListTurnRunning('running', 'finished')).toBe(false);

        // A live turn overrides the snapshot for both mark and words.
        act(() => { noteCloudTurn('cag_s', true); });
        rerender(<CloudAgentListRow item={{ ...row, status: 'stopped' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('running');
        expect(cloudRowTimeLine()).toContain('进行中');
    });

    it('shows 进行中 from the live turn, not a frozen list status', () => {
        const row = { id: 'cag_1', name: '演示', kind: 'session', status: 'running', updatedAt: '' };
        const { rerender } = render(<CloudAgentListRow item={row} lang="zh" active={false} onOpen={() => {}} />);
        expect(cloudRowTimeLine()).toContain('进行中');
        act(() => { noteCloudTurn('cag_1', false); });
        rerender(<CloudAgentListRow item={row} lang="zh" active={false} onOpen={() => {}} />);
        expect(cloudRowHasTimeLine()).toBe(false);
        expect(cloudTurnRunning('cag_1', 'running')).toBe(false);
        // A local note that the turn ended beats a hub snapshot that still says running.
        rerender(<CloudAgentListRow item={{ ...row, status: 'idle', lastTurnStatus: 'running' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('idle');
        expect(cloudTurnRunning('cag_1', 'idle', 'running')).toBe(false);
        // The not-running note covers only the snapshot that still says running.
        // A settled turn drops it, so the next running list row is a new turn.
        expect(cloudTurnRunning('cag_1', 'idle', 'finished')).toBe(false);
        expect(cloudTurnRunning('cag_1', 'running', 'running')).toBe(true);
        act(() => { noteCloudTurn('cag_1', true); });
        rerender(<CloudAgentListRow item={{ ...row, status: 'idle' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(cloudRowTimeLine()).toContain('进行中');
    });

    it('keeps the witnessed outcome on the mark across restarts, until the hub names the turn', () => {
        // A turn this desktop watched settle keeps the finished glyph the way
        // a local task does — even when the hub row cannot name the turn.
        act(() => { noteCloudTurn('cag_w', true, 'req-9'); });
        act(() => { noteCloudTurn('cag_w', false, 'req-9', 'completed'); });
        render(<CloudAgentListRow item={{ id: 'cag_w', name: '', kind: 'session', status: 'idle', updatedAt: '' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('completed');
        expect(cloudRowTimeLine()).toBe('已完成');
        const stored = JSON.parse(localStorage.getItem('maclaw.cloud-turn-outcomes.v1') || '{}') as Record<string, { kind?: string }>;
        expect(stored.cag_w?.kind).toBe('completed');
        cleanup();

        // A stop witnesses 已取消 instead.
        act(() => { noteCloudTurn('cag_x', true, 'req-1'); });
        act(() => { noteCloudTurn('cag_x', false, 'req-1', 'cancelled'); });
        render(<CloudAgentListRow item={{ id: 'cag_x', name: '', kind: 'session', status: 'idle', updatedAt: '' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('cancelled');
        expect(cloudRowTimeLine()).toBe('已取消');

        // The witness survives an app restart.
        reloadCloudTurnOutcomesForTests();
        expect(cloudTurnOutcomeKind('cag_w', '')).toBe('completed');
        expect(cloudTurnOutcomeKind('cag_x', '')).toBe('cancelled');

        // The hub's own settled word outranks the witness.
        cleanup();
        render(<CloudAgentListRow item={{ id: 'cag_x', name: '', kind: 'session', status: 'idle', updatedAt: '', lastTurnStatus: 'finished' }} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('completed');

        // A hub row that moved to a newer turn governs again (the witness is
        // stale); the same turn the list already names stays witnessed.
        expect(cloudTurnOutcomeKind('cag_x', 'req-2')).toBe('');
        expect(cloudTurnOutcomeKind('cag_x', 'req-1')).toBe('cancelled');
    });

    it('follows the hub once the same turn has an outcome, and keeps a different turn in progress', () => {
        const row = {
            id: 'cag_n',
            name: '',
            kind: 'session',
            status: 'idle',
            updatedAt: '',
            lastTurnStatus: 'finished',
            lastTurnRequestId: 'req-1',
        };
        act(() => { noteCloudTurn('cag_n', true, 'req-1'); });
        const { rerender, unmount } = render(<CloudAgentListRow item={row} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('completed');
        expect(cloudTurnRunning('cag_n', 'idle', 'finished', 'req-1')).toBe(false);

        // The next send is ahead of a list that still shows the previous turn.
        act(() => { noteCloudTurn('cag_n', true, 'req-2'); });
        rerender(<CloudAgentListRow item={row} lang="zh" active={false} onOpen={() => {}} />);
        expect(screen.getByTestId('task-status-mark').getAttribute('data-status')).toBe('running');
        expect(cloudTurnRunning('cag_n', 'idle', 'finished', 'req-1')).toBe(true);
        unmount();

        // Closing req-1 does not hide req-2, and it still hides req-1 while that row says running.
        act(() => { noteCloudTurn('cag_close', true, 'req-1'); });
        act(() => { noteCloudTurn('cag_close', false); });
        expect(cloudTurnRunning('cag_close', 'idle', 'running', 'req-1')).toBe(false);
        expect(cloudTurnRunning('cag_close', 'idle', 'running', 'req-2')).toBe(true);

        // A new send has no request id yet. It must not keep the previous turn's id,
        // or that finished row would clear the spinner.
        act(() => { noteCloudTurn('cag_n', true, 'req-1'); });
        act(() => { noteCloudTurn('cag_n', true, ''); });
        expect(cloudTurnRunning('cag_n', 'idle', 'finished', 'req-1')).toBe(true);
    });

    it('drops a running note once the list has moved past that turn', () => {
        // The row already showed req-1. A send of req-2 stays in progress while the list still says req-1.
        expect(cloudTurnRunning('cag_ahead', 'idle', 'finished', 'req-1')).toBe(false);
        act(() => { noteCloudTurn('cag_ahead', true, 'req-2'); });
        expect(cloudTurnRunning('cag_ahead', 'idle', 'finished', 'req-1')).toBe(true);
        expect(cloudTurnRunning('cag_ahead', 'idle', 'finished', 'req-2')).toBe(false);

        // The desktop noted req-1 and missed its end. A later settled turn is the outcome.
        expect(cloudTurnRunning('cag_past', 'idle', 'running', 'req-1')).toBe(true);
        act(() => { noteCloudTurn('cag_past', true, 'req-1'); });
        expect(cloudTurnRunning('cag_past', 'idle', 'finished', 'req-2')).toBe(false);
        // A late token for the turn the list already left does not start it again.
        act(() => { noteCloudTurn('cag_past', true, 'req-1'); });
        expect(cloudTurnRunning('cag_past', 'idle', 'finished', 'req-2')).toBe(false);

        // No list row had been read yet, so a different settled id is not "moved past".
        act(() => { noteCloudTurn('cag_unk', true, 'req-2'); });
        expect(cloudTurnRunning('cag_unk', 'idle', 'finished', 'req-1')).toBe(true);

        // A list row with no request id is not a turn the next id has left.
        expect(cloudTurnRunning('cag_blank', 'idle', 'finished')).toBe(false);
        act(() => { noteCloudTurn('cag_blank', true, 'req-2'); });
        expect(cloudTurnRunning('cag_blank', 'idle', 'finished', 'req-1')).toBe(true);

        // Naming the send refreshes the remembered list id. An older id must not clear it.
        expect(cloudTurnRunning('cag_name', 'idle', 'finished', 'req-0')).toBe(false);
        act(() => { noteCloudTurn('cag_name', true, ''); });
        expect(cloudTurnRunning('cag_name', 'idle', 'finished', 'req-1')).toBe(true);
        act(() => { noteCloudTurn('cag_name', true, 'req-2'); });
        expect(cloudTurnRunning('cag_name', 'idle', 'finished', 'req-1')).toBe(true);

        // Repeating the same running id keeps the older memory, so a settled later turn still wins.
        expect(cloudTurnRunning('cag_hold', 'idle', 'running', 'req-0')).toBe(true);
        act(() => { noteCloudTurn('cag_hold', true, 'req-1'); });
        expect(cloudTurnRunning('cag_hold', 'idle', 'running', 'req-2')).toBe(true);
        act(() => { noteCloudTurn('cag_hold', true, 'req-1'); });
        expect(cloudTurnRunning('cag_hold', 'idle', 'finished', 'req-2')).toBe(false);
    });

    it('does not start a turn the list has already resolved', () => {
        act(() => { noteCloudTurn('cag_late', true, 'req-1'); });
        expect(cloudTurnRunning('cag_late', 'idle', 'finished', 'req-1')).toBe(false);
        expect(cloudTurnRunning('cag_late', 'idle', 'finished', 'req-2')).toBe(false);
        act(() => { noteCloudTurn('cag_late', true, 'req-1'); });
        expect(cloudTurnRunning('cag_late', 'idle', 'finished', 'req-2')).toBe(false);

        // No local note. The list still leaves the earlier turn behind.
        expect(cloudTurnRunning('cag_jump', 'idle', 'running', 'req-1')).toBe(true);
        expect(cloudTurnRunning('cag_jump', 'idle', 'finished', 'req-2')).toBe(false);
        act(() => { noteCloudTurn('cag_jump', true, 'req-1'); });
        expect(cloudTurnRunning('cag_jump', 'idle', 'finished', 'req-2')).toBe(false);

        // A send whose id the list has not shown stays in progress.
        expect(cloudTurnRunning('cag_fresh', 'idle', 'finished', 'req-2')).toBe(false);
        act(() => { noteCloudTurn('cag_fresh', true, 'req-3'); });
        expect(cloudTurnRunning('cag_fresh', 'idle', 'finished', 'req-2')).toBe(true);
    });
});

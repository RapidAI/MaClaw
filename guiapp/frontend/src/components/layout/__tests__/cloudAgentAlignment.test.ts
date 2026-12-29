import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const streamHandlers: Array<(payload: unknown) => void> = [];

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (_name: string, handler: (payload: unknown) => void) => {
        streamHandlers.push(handler);
        return () => {
            const at = streamHandlers.indexOf(handler);
            if (at >= 0) streamHandlers.splice(at, 1);
        };
    },
}));

import {
    flushCloudPublishForTests,
    openCloudAgent,
    resetCloudAssistantForTests,
} from '../cloudAgentAssistant';
import {
    applyCloudAgentStream,
    applyCloudAgentWatch,
    cloudAgentRound,
    cloudAgentSessionKey,
    cloudAgentStoreKey,
    cloudAgentTrail,
    resetCloudAgentRounds,
} from '../cloudAgentSession';
import { remoteAssistantSessionSnapshot } from '../remoteAssistantSession';

const item = { id: 'cag_smooth', name: '云端助手', kind: 'coding' as const, status: 'running' as const, updatedAt: '' };

function setBindings(app: Record<string, unknown>) {
    (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go = { main: { App: app } };
}

describe('cloud agent smooth streaming & alignment', () => {
    beforeEach(() => {
        streamHandlers.length = 0;
        resetCloudAssistantForTests();
        resetCloudAgentRounds();
    });

    afterEach(() => {
        vi.useRealTimers();
        resetCloudAssistantForTests();
        resetCloudAgentRounds();
    });

    it('keeps identical object references for settled historical messages across streaming frames (O(1) WeakMap cache)', async () => {
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                return JSON.stringify({
                    messages: ['user\n第一问', 'assistant\n第一答', 'user\n第二问'],
                    request_ids: ['req-0', 'req-0', 'req-1'],
                    files: [[], [], []],
                    events: [[], [], []],
                });
            }
            return JSON.stringify({ cursor: 0, parts: [] });
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');

        const session = cloudAgentSessionKey(item.id, 'task-1');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            display_text: '第二问',
            cursor: 1,
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'token',
            request_id: 'req-1',
            text: '第一段',
            cursor: 2,
        });
        const snap1 = remoteAssistantSessionSnapshot()!;
        const settled0 = snap1.messages[0];
        const settled1 = snap1.messages[1];
        expect(settled0.content).toBe('第一问');
        expect(settled1.content).toBe('第一答');

        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'token',
            request_id: 'req-1',
            text: '第二段',
            cursor: 3,
        });
        flushCloudPublishForTests();
        const snap2 = remoteAssistantSessionSnapshot()!;
        // Settled rows must retain exact object identity so WeakMap markdown caches hit 100%.
        expect(snap2.messages[0]).toBe(settled0);
        expect(snap2.messages[1]).toBe(settled1);
        expect(snap2.messages[snap2.messages.length - 1].content).toBe('第一段第二段');
    });

    it('replays delta_frames on gap recovery without wiping the live trail and surfaces inline thumbnail', async () => {
        const session = cloudAgentSessionKey(item.id, 'task-1');
        const key = cloudAgentStoreKey('grant-1', session);

        applyCloudAgentStream({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            display_text: '画图',
            cursor: 1,
        });
        applyCloudAgentStream({
            grant_id: 'grant-1',
            session_key: session,
            event: 'thinking',
            request_id: 'req-1',
            text: '准备绘制',
            state: 'delta',
            cursor: 2,
        });
        // Out-of-order frame cursor=4 creates a gap and must NOT feed the trail.
        applyCloudAgentStream({
            grant_id: 'grant-1',
            session_key: session,
            event: 'progress',
            request_id: 'req-1',
            text: 'Coding Agent Event: {"agent":"coding","phase":"running","event":"tool_started","detail":"render_visual"}',
            cursor: 4,
        });
        expect(cloudAgentRound(key).gap).toBe(true);
        expect(cloudAgentTrail(key)?.some(t => t.kind === 'progress')).toBe(false);

        // Server answers cloud_watch_task(since_cursor=2) with contiguous delta_frames 3..5.
        applyCloudAgentWatch('grant-1', session, {
            session_key: session,
            request_id: 'req-1',
            cursor: 5,
            responded: true,
            delta_frames: [
                {
                    event: 'progress',
                    request_id: 'req-1',
                    text: 'Coding Agent Event: {"agent":"coding","phase":"running","event":"tool_started","detail":"render_visual"}',
                    cursor: 3,
                    cursor_from: 3,
                },
                {
                    event: 'token',
                    request_id: 'req-1',
                    text: '图已画好',
                    cursor: 4,
                    cursor_from: 4,
                },
                {
                    event: 'response',
                    request_id: 'req-1',
                    text: '图已画好',
                    cursor: 5,
                    cursor_from: 5,
                    terminal: {
                        text: '图已画好',
                        local_file_paths: ['charts/kpi.png'],
                        thumbnail_base64: 'iVBORw0KGgo=',
                        thumbnail_mime_type: 'image/png',
                    },
                },
            ],
        }, 2);

        const round = cloudAgentRound(key);
        expect(round.gap).toBe(false);
        expect(round.last).toBe(5);
        expect(round.visible).toBe('图已画好');
        expect(round.thumbnailBase64).toBe('iVBORw0KGgo=');
        expect(round.artifacts).toEqual(['charts/kpi.png']);
        expect(cloudAgentTrail(key)?.some(t => t.kind === 'progress')).toBe(true);
    });

    it('advances cursor cleanly across context_usage and workflow_state frames without triggering gaps and exposes sessionKey', async () => {
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-cu' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [], request_ids: [], files: [], events: [] });
            return JSON.stringify({ cursor: 0, parts: [] });
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-cu'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');

        const session = cloudAgentSessionKey(item.id, 'task-cu');
        const key = cloudAgentStoreKey('grant-cu', session);
        expect(remoteAssistantSessionSnapshot()?.sessionKey).toBe(session);

        streamHandlers[0]?.({ grant_id: 'grant-cu', session_key: session, event: 'round_started', request_id: 'req-cu', display_text: '测试', cursor: 1, cursor_from: 1 });
        streamHandlers[0]?.({ grant_id: 'grant-cu', session_key: session, event: 'token', request_id: 'req-cu', text: '回答内容', cursor: 2, cursor_from: 2 });
        streamHandlers[0]?.({ grant_id: 'grant-cu', session_key: session, event: 'context_usage', request_id: 'req-cu', context_used_tokens: 1200, context_max_tokens: 128000, cursor: 3, cursor_from: 3 });
        streamHandlers[0]?.({ grant_id: 'grant-cu', session_key: session, event: 'workflow_state', request_id: '', workflow: { id: 'wf-1' }, cursor: 4, cursor_from: 4 });
        streamHandlers[0]?.({ grant_id: 'grant-cu', session_key: session, event: 'stream_done', request_id: 'req-cu', cursor: 5, cursor_from: 5 });
        streamHandlers[0]?.({ grant_id: 'grant-cu', session_key: session, event: 'response', request_id: 'req-cu', text: '回答内容', cursor: 6, cursor_from: 6, terminal: { text: '回答内容' } });

        const round = cloudAgentRound(key);
        expect(round.gap).toBe(false);
        expect(round.last).toBe(6);
        expect(round.responded).toBe(true);
        expect(round.visible).toBe('回答内容');
    });
});

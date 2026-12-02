// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { applyCloudAgentStream, applyCloudAgentWatch, cloudAgentRound, cloudAgentSessionKey, cloudAgentStoreKey, resetCloudAgentRounds, cloudAgentWorkflow as workflowForKey } from '../cloudAgentSession';
import { adoptOpenCloudAgentSnapshot, cloudAgentCatalog, cloudAgentSessionStatus, historyMessages, noteCloudGitConnected, openCloudAgent, refreshCloudGit, resetCloudAssistantForTests, startCloudAgentFromNewTask, submitCloudWorkflowForm } from '../cloudAgentAssistant';
import { remoteAssistantSend, remoteAssistantSessionSnapshot, remoteAssistantStop } from '../remoteAssistantSession';
import { cloudTurnRunning, noteCloudTurn, resetCloudTurnNotes, type CloudAgentListItem } from '../taskPlace';

const streamHandlers: Array<(payload: unknown) => void> = [];

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (_name: string, fn: (payload: unknown) => void) => {
        streamHandlers.push(fn);
        return () => {};
    },
}));

const item: CloudAgentListItem = {
    id: 'cag_1',
    name: '演示',
    kind: 'session',
    status: 'idle',
    updatedAt: '2026-11-23T00:00:00Z',
};

function setBindings(bindings: Record<string, (...args: never[]) => Promise<unknown>>) {
    (window as unknown as { go?: unknown }).go = { main: { App: bindings } };
}

afterEach(() => {
    resetCloudAssistantForTests();
    resetCloudAgentRounds();
    resetCloudTurnNotes();
    streamHandlers.length = 0;
    delete (window as unknown as { go?: unknown }).go;
});

describe('cloud agent assistant', () => {
    it('treats a missing Hub switch as closed, and an empty enabled list as open', () => {
        expect(cloudAgentCatalog([{ id: 'cag_1', name: '演示', kind: 'session', status: 'idle' }])).toEqual({
            instances: [{ id: 'cag_1', name: '演示', kind: 'session', status: 'idle' }],
            enabled: false,
        });
        expect(cloudAgentCatalog({ instances: [], enabled: false }).enabled).toBe(false);
        expect(cloudAgentCatalog({ instances: [], enabled: true })).toEqual({ instances: [], enabled: true });
        expect(cloudAgentCatalog(null)).toEqual({ instances: [], enabled: false });
    });

    it('returns the instance when control does not open, instead of looking uncreated', async () => {
        setBindings({
            CreateCloudAgent: vi.fn(async () => ({ id: 'cag_1', name: '演示', kind: 'session', status: 'idle' })),
        });
        const result = await startCloudAgentFromNewTask('演示', 'session', '你好', 'zh');
        expect(result.id).toBe('cag_1');
        expect(result.warning).toContain('云端控制不可用');
    });

    it('opens in the same panel as a remote task and does not mark the computer offline', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['user\n之前', 'assistant\nhello'] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const session = remoteAssistantSessionSnapshot();
        expect(session?.machineName).toBe('云端');
        expect(session?.taskName).toBe('演示');
        expect(session?.projectPath).toBe('cloud-agent:cag_1');
        expect(session?.cloud).toBe(true);
        expect(session?.cloudKind).toBe('session');
        expect(session?.offline).toBe(false);
        expect(session?.canSend).toBe(true);
        expect(session?.error).toBe('');
        expect(session?.messages.map(message => message.content)).toEqual(['之前', 'hello']);
    });

    it('creates a task on the first send and shows a streamed draft', async () => {
        const op = vi.fn(async (_grant: string, name: string, body?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [] });
            if (name === 'cloud_create_task') {
                expect(JSON.parse(String(body)).title).toBe('你好');
                return JSON.stringify({ accepted: true, task_id: 'task-9' });
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('你好')).toBe(true);
        const names = op.mock.calls.map(call => call[1]);
        const createdAt = names.indexOf('cloud_create_task');
        const sentAt = names.indexOf('cloud_send_message');
        expect(createdAt).toBeGreaterThanOrEqual(0);
        expect(sentAt).toBeGreaterThan(createdAt);
        const sent = op.mock.calls.find(call => call[1] === 'cloud_send_message');
        const payload = JSON.parse(String(sent?.[2]));
        expect(payload.task_id).toBe('task-9');
        expect(payload.text).toBe('你好');
        expect(payload.client_message_id).toMatch(/^cm_/);

        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-9',
            project_path: '',
            event: 'token',
            request_id: 'req_1',
            text: 'pong',
            proto: 2,
            cursor: 1,
        });
        const live = remoteAssistantSessionSnapshot();
        expect(live?.offline).toBe(false);
        expect(live?.messages.some(message => message.content === 'pong')).toBe(true);
        expect(live?.live?.parts.some(part => part.kind === 'text' && part.text === 'pong')).toBe(true);
        expect(live?.live?.responded).toBe(false);
        expect(live?.busy).toBe(true);
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
    });

    it('maps the cloud session run state onto the header pill', () => {
        // A task that has not run yet keeps the bare kind word (empty label).
        expect(cloudAgentSessionStatus({ cloud: true, canSend: true, offline: false, cloudStatusKind: 'idle' }, 'zh')).toEqual({ tone: 'running', label: '' });
        expect(cloudAgentSessionStatus({ cloud: true, canSend: true, offline: false, cloudStatusKind: 'running' }, 'zh')).toEqual({ tone: 'running', label: '进行中' });
        expect(cloudAgentSessionStatus({ cloud: true, canSend: true, offline: false, cloudStatusKind: 'completed' }, 'zh')).toEqual({ tone: 'completed', label: '已完成' });
        expect(cloudAgentSessionStatus({ cloud: true, canSend: true, offline: false, cloudStatusKind: 'cancelled' }, 'zh')).toEqual({ tone: 'cancelled', label: '已取消' });
        expect(cloudAgentSessionStatus({ cloud: true, canSend: true, offline: false, cloudStatusKind: 'failed' }, 'zh')).toEqual({ tone: 'failed', label: '需要处理' });
        expect(cloudAgentSessionStatus({ cloud: true, canSend: true, offline: false, cloudStatusKind: 'paused' }, 'zh')).toEqual({ tone: 'paused', label: '已暂停' });
        // The restriction pill the panel already localized keeps its shape.
        expect(cloudAgentSessionStatus({ cloud: true, canSend: false, offline: true }, 'zh')).toEqual({ tone: 'pending', label: '离线' });
        expect(cloudAgentSessionStatus({ cloud: true, canSend: false, offline: false }, 'zh')).toEqual({ tone: 'pending', label: '只读' });
    });

    it('publishes the turn run state for the header pill', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\n完成'] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, lastTurnStatus: 'finished' }, 'zh');
        const opened = remoteAssistantSessionSnapshot();
        expect(opened?.cloudStatusKind).toBe('completed');
        expect(opened?.busy).toBe(false);

        expect(await remoteAssistantSend('你好')).toBe(true);
        expect(remoteAssistantSessionSnapshot()?.cloudStatusKind).toBe('running');

        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'round_started',
            request_id: 'req_2',
            display_text: '你好',
            cursor: 1,
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'token',
            request_id: 'req_2',
            text: '好',
            cursor: 2,
        });
        expect(remoteAssistantSessionSnapshot()?.cloudStatusKind).toBe('running');

        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'response',
            request_id: 'req_2',
            cursor: 3,
            text: '好',
            terminal: { text: '好' },
        });
        const done = remoteAssistantSessionSnapshot();
        expect(done?.cloudStatusKind).toBe('completed');
        expect(done?.busy).toBe(false);
        // The witnessed outcome persists for the sidebar glyph.
        const outcomes = JSON.parse(localStorage.getItem('maclaw.cloud-turn-outcomes.v1') || '{}') as Record<string, { kind?: string }>;
        expect(outcomes.cag_1?.kind).toBe('completed');
    });

    it('a turn another device started reads 进行中 on open', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['user\n远端的提问'] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, status: 'running' }, 'zh');
        const view = remoteAssistantSessionSnapshot();
        // No local turn note exists; the list row itself says a turn is in
        // flight, and the header pill follows it.
        expect(view?.busy).toBe(true);
        expect(view?.cloudStatusKind).toBe('running');
    });

    it('the watched turn ending refreshes the cloud list once', async () => {
        const refreshes = vi.fn();
        window.addEventListener('maclaw:cloud-agents-refresh', refreshes);
        try {
            const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
                if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
                if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
                return '{}';
            });
            setBindings({
                OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
                RemoteControlOp: op,
            });
            await openCloudAgent(item, 'zh');
            expect(refreshes).not.toHaveBeenCalled();
            expect(await remoteAssistantSend('你好')).toBe(true);
            expect(refreshes).not.toHaveBeenCalled();
            streamHandlers[0]?.({
                grant_id: 'grant-1',
                session_key: 'cloud-agent:cag_1:task-1',
                project_path: '',
                event: 'token',
                request_id: 'req_1',
                text: 'pong',
                cursor: 1,
            });
            expect(refreshes).not.toHaveBeenCalled();
            streamHandlers[0]?.({
                grant_id: 'grant-1',
                session_key: 'cloud-agent:cag_1:task-1',
                project_path: '',
                event: 'response',
                request_id: 'req_1',
                cursor: 2,
                text: 'pong',
                terminal: { text: 'pong' },
            });
            // One edge, one refresh: the hub's last_turn_status lands on the
            // rows (and back on this header) without waiting for the poll.
            expect(refreshes).toHaveBeenCalledTimes(1);
            // The reload's own publish finds no watched episode any more.
            adoptOpenCloudAgentSnapshot([{ ...item, status: 'idle', lastTurnStatus: 'finished', lastTurnRequestId: 'req_1' }]);
            expect(refreshes).toHaveBeenCalledTimes(1);
        } finally {
            window.removeEventListener('maclaw:cloud-agents-refresh', refreshes);
        }
    });

    it('a finished watch is idle even when the list row still says running', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\ndone'] });
            if (name === 'cloud_watch_task') {
                return JSON.stringify({
                    request_id: 'req-1',
                    session_key: session,
                    cursor: 2,
                    responded: true,
                    parts: [{ kind: 'text', seq: 1, text: 'done' }],
                });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, status: 'running' }, 'zh');
        const sessionView = remoteAssistantSessionSnapshot();
        expect(sessionView?.busy).toBe(false);
        expect(sessionView?.messages.some(message => message.content === 'done')).toBe(true);
        expect(cloudTurnRunning('cag_1', 'running')).toBe(false);
    });

    it('a follow-up send stays busy and closes the previous ask', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\n请确认推送'] });
            if (name === 'cloud_watch_task') {
                return JSON.stringify({
                    request_id: 'req-1',
                    session_key: session,
                    cursor: 2,
                    responded: true,
                    parts: [{ kind: 'text', seq: 1, text: '请确认推送' }],
                    terminal: {
                        text: '请确认推送',
                        confirmation: { id: 'commit-approval;task-1' },
                        actions: [{ label: '仅这一次', command: '仅这一次' }],
                    },
                });
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const opened = remoteAssistantSessionSnapshot();
        expect(opened?.busy).toBe(false);
        expect(opened?.messages.some(message => message.actions?.some(action => action.command === '仅这一次'))).toBe(true);
        expect(await remoteAssistantSend('继续')).toBe(true);
        for (let tick = 0; tick < 4; tick += 1) await Promise.resolve();
        const waiting = remoteAssistantSessionSnapshot();
        expect(waiting?.busy).toBe(true);
        expect(waiting?.messages.some(message => message.actions?.some(action => action.command === '仅这一次'))).toBe(false);
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        // The follow-up has no id yet. Copying the previous turn's id would
        // let that finished row clear the spinner.
        expect(cloudTurnRunning('cag_1', 'idle', 'finished', 'req-1')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-2',
            display_text: '继续',
            cursor: 3,
        });
        expect(remoteAssistantSessionSnapshot()?.busy).toBe(true);
        adoptOpenCloudAgentSnapshot([{ ...item, status: 'idle', lastTurnStatus: 'finished', lastTurnRequestId: 'req-2' }]);
        expect(remoteAssistantSessionSnapshot()?.busy).toBe(false);
        expect(cloudTurnRunning('cag_1', 'idle', 'finished', 'req-2')).toBe(false);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'response',
            request_id: 'req-2',
            cursor: 4,
            text: '好',
            terminal: { text: '好' },
        });
        const done = remoteAssistantSessionSnapshot();
        expect(done?.busy).toBe(false);
        expect(done?.messages.some(message => message.content === '好')).toBe(true);
        expect(cloudTurnRunning('cag_1', 'running')).toBe(false);
        expect(cloudTurnRunning('cag_1', 'idle', 'running', 'req-3')).toBe(true);
    });

    it('refreshes the watch snapshot after a send so a decided plan gate closes', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let watchCalls = 0;
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\n计划待确认'] });
            if (name === 'cloud_watch_task') {
                watchCalls += 1;
                return JSON.stringify({
                    request_id: 'req-1',
                    session_key: session,
                    cursor: 2,
                    responded: true,
                    parts: [{ kind: 'text', seq: 1, text: '计划待确认' }],
                    workbench: {
                        requirement_restatement: '做贪吃蛇',
                        execution_plan: 'T1 实现游戏',
                        pending_approval: watchCalls === 1,
                        plan_dialogue: true,
                        step_statuses: [{ index: 1, title: '实现游戏', status: 'pending' }],
                    },
                });
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(remoteAssistantSessionSnapshot()?.workbench?.pending_approval).toBe(true);

        expect(await remoteAssistantSend('按计划开始')).toBe(true);
        await new Promise(resolve => setTimeout(resolve, 0));

        expect(watchCalls).toBeGreaterThanOrEqual(2);
        expect(remoteAssistantSessionSnapshot()?.workbench?.pending_approval).toBe(false);
        const names = op.mock.calls.map(call => call[1]);
        expect(names.lastIndexOf('cloud_watch_task')).toBeGreaterThan(names.indexOf('cloud_send_message'));
    });

    it('a new request closes an ask left by the previous round', () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const key = applyCloudAgentWatch('grant-1', session, {
            request_id: 'req-1',
            session_key: session,
            cursor: 2,
            responded: true,
            parts: [{ kind: 'text', seq: 1, text: '请确认推送' }],
            terminal: {
                text: '请确认推送',
                confirmation: { id: 'commit-approval;task-1' },
                actions: [{ label: '仅这一次', command: '仅这一次' }],
            },
        });
        expect(cloudAgentRound(key).cards.some(card => !card.expired && card.kind === 'confirmation')).toBe(true);
        applyCloudAgentStream({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-2',
            cursor: 3,
            display_text: '继续',
        });
        expect(cloudAgentRound(key).cards.every(card => card.expired)).toBe(true);
    });

    it('reopens from the watch snapshot when the stored round cursor is already higher', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const seeded = applyCloudAgentWatch('grant-1', session, {
            request_id: 'req-old',
            session_key: session,
            cursor: 9,
            responded: false,
            parts: [{ kind: 'text', seq: 1, text: 'stale' }],
        });
        expect(cloudAgentRound(seeded).body).toContain('stale');
        expect(cloudAgentRound(seeded).last).toBe(9);
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\nfresh'] });
            if (name === 'cloud_watch_task') {
                return JSON.stringify({
                    request_id: 'req-new',
                    session_key: session,
                    cursor: 3,
                    responded: true,
                    parts: [{ kind: 'text', seq: 1, text: 'fresh' }],
                });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, status: 'running' }, 'zh');
        const key = cloudAgentStoreKey('grant-1', session);
        expect(cloudAgentRound(key).body).toContain('fresh');
        expect(cloudAgentRound(key).body).not.toContain('stale');
        const view = remoteAssistantSessionSnapshot();
        expect(view?.busy).toBe(false);
        expect(view?.messages.some(message => message.content.includes('stale'))).toBe(false);
        expect(view?.messages.some(message => message.content.includes('fresh'))).toBe(true);
        expect(cloudTurnRunning('cag_1', 'running')).toBe(false);
    });

    it('an empty watch drops a stale in-flight mark and the old draft', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        applyCloudAgentWatch('grant-1', session, {
            request_id: 'req-old',
            session_key: session,
            cursor: 9,
            parts: [{ kind: 'text', seq: 1, text: 'stale' }],
        });
        noteCloudTurn('cag_1', true);
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\nhistory'] });
            if (name === 'cloud_watch_task') return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, status: 'running' }, 'zh');
        const view = remoteAssistantSessionSnapshot();
        expect(view?.busy).toBe(false);
        expect(view?.messages.some(message => message.content.includes('stale'))).toBe(false);
        expect(view?.messages.some(message => message.content.includes('history'))).toBe(true);
        expect(cloudTurnRunning('cag_1', 'running')).toBe(false);
    });

    it('restores a durable plan gate even when a post-restart watch has no cursor', () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const key = applyCloudAgentWatch('grant-1', session, {
            session_key: session,
            cursor: 0,
            parts: [],
            terminal: {
                text: '我先把这次任务拆成了执行计划，确认后开始实施。',
                confirmation: { id: 'plan-approval;task-1' },
                actions: [
                    { label: '开始执行', command: '按计划开始' },
                    { label: '跳过计划', command: '不用计划，直接做' },
                    { label: '取消', command: '取消这个计划' },
                ],
            },
        });
        const round = cloudAgentRound(key);
        const cards = round.cards.filter(card => !card.expired && card.kind === 'confirmation');
        expect(cards).toHaveLength(1);
        expect(cards[0].actions?.map(action => action.command)).toEqual(['按计划开始', '不用计划，直接做', '取消这个计划']);
        expect(round.body).toContain('确认后开始实施');
    });

    it('a rejected send does not leave the task in progress', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') throw new Error('发送失败');
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('你好')).toBe(false);
        expect(remoteAssistantSessionSnapshot()?.busy).toBe(false);
        expect(remoteAssistantSessionSnapshot()?.error).toContain('发送失败');
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(false);
    });

    it('stop closes the turn because cancel does not stream a response', async () => {
        let releaseStop: (value: string) => void = () => {};
        const stopGate = new Promise<string>((resolve) => { releaseStop = resolve; });
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_stop_task') return stopGate;
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('你好')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'token',
            request_id: 'req_1',
            text: 'pong',
            cursor: 1,
        });
        expect(remoteAssistantSessionSnapshot()?.busy).toBe(true);
        const stopping = remoteAssistantStop();
        for (let tick = 0; tick < 8 && !remoteAssistantSessionSnapshot()?.activity?.stopping; tick += 1) {
            await Promise.resolve();
        }
        expect(remoteAssistantSessionSnapshot()?.activity?.stopping).toBe(true);
        expect(remoteAssistantSessionSnapshot()?.busy).toBe(true);
        releaseStop(JSON.stringify({ ok: true, cancelled: ['req_1'] }));
        expect(await stopping).toBe(true);
        const after = remoteAssistantSessionSnapshot();
        expect(after?.busy).toBe(false);
        expect(after?.activity?.stopping).toBeFalsy();
        expect(after?.live?.responded).toBe(true);
        // The stop's synthetic response must not read 已完成 before the hub
        // names the turn — the header says 已取消 right away.
        expect(after?.cloudStatusKind).toBe('cancelled');
        expect(after?.messages.some(message => message.content === 'pong')).toBe(true);
        expect(cloudTurnRunning('cag_1', 'running')).toBe(false);
        // The witnessed outcome persists for the sidebar glyph.
        const stoppedOutcomes = JSON.parse(localStorage.getItem('maclaw.cloud-turn-outcomes.v1') || '{}') as Record<string, { kind?: string }>;
        expect(stoppedOutcomes.cag_1?.kind).toBe('cancelled');
    });

    it('a history reload in flight does not drop a newer send', async () => {
        let historyCalls = 0;
        let releaseHistory: (value: string) => void = () => {};
        const historyGate = new Promise<string>((resolve) => { releaseHistory = resolve; });
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                historyCalls += 1;
                if (historyCalls === 1) return JSON.stringify({ messages: ['user\n之前'] });
                return historyGate;
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'response',
            request_id: 'req-1',
            cursor: 1,
            text: '好',
        });
        expect(historyCalls).toBe(2);
        expect(await remoteAssistantSend('下一句')).toBe(true);
        releaseHistory(JSON.stringify({ messages: ['user\n之前', 'assistant\n好'] }));
        for (let tick = 0; tick < 8; tick += 1) await Promise.resolve();
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.some(content => content.includes('下一句'))).toBe(true);
    });

    it('the opening history fetch does not drop a send that started during it', async () => {
        let releaseHistory: (value: string) => void = () => {};
        const historyGate = new Promise<string>((resolve) => { releaseHistory = resolve; });
        let sawHistory = false;
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                sawHistory = true;
                return historyGate;
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        const opening = openCloudAgent(item, 'zh');
        for (let tick = 0; tick < 20 && !sawHistory; tick += 1) await Promise.resolve();
        expect(sawHistory).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '部分',
            cursor: 1,
        });
        expect(await remoteAssistantSend('下一句')).toBe(true);
        releaseHistory(JSON.stringify({ messages: ['user\n之前'] }));
        await opening;
        for (let tick = 0; tick < 8; tick += 1) await Promise.resolve();
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.some(content => content.includes('下一句'))).toBe(true);
        expect(contents.some(content => content.includes('之前'))).toBe(false);
    });

    it('a slower history fetch does not replace a newer one', async () => {
        let releaseOpen: (value: string) => void = () => {};
        let releaseReload: (value: string) => void = () => {};
        const openGate = new Promise<string>((resolve) => { releaseOpen = resolve; });
        const reloadGate = new Promise<string>((resolve) => { releaseReload = resolve; });
        let historyCalls = 0;
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                historyCalls += 1;
                return historyCalls === 1 ? openGate : reloadGate;
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        const opening = openCloudAgent(item, 'zh');
        for (let tick = 0; tick < 20 && historyCalls < 1; tick += 1) await Promise.resolve();
        expect(historyCalls).toBe(1);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: 'cloud-agent:cag_1:task-1',
            project_path: '',
            event: 'response',
            request_id: 'req-1',
            cursor: 1,
            text: '新',
        });
        for (let tick = 0; tick < 20 && historyCalls < 2; tick += 1) await Promise.resolve();
        expect(historyCalls).toBe(2);
        releaseReload(JSON.stringify({ messages: ['assistant\n新'] }));
        for (let tick = 0; tick < 8; tick += 1) await Promise.resolve();
        expect(remoteAssistantSessionSnapshot()?.messages.some(message => message.content.includes('新'))).toBe(true);
        releaseOpen(JSON.stringify({ messages: ['assistant\n旧'] }));
        await opening;
        for (let tick = 0; tick < 8; tick += 1) await Promise.resolve();
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.some(content => content.includes('新'))).toBe(true);
        expect(contents.some(content => content.includes('旧'))).toBe(false);
    });

    it('a rejected send after opening another task clears the old in-progress mark', async () => {
        let rejectSend: (err: Error) => void = () => {};
        const sendGate = new Promise<string>((_resolve, reject) => { rejectSend = reject; });
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') return sendGate;
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async (id: string) => (id === 'cag_2' ? 'grant-2' : 'grant-1')),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const sending = remoteAssistantSend('你好');
        for (let tick = 0; tick < 8 && !cloudTurnRunning('cag_1', 'idle'); tick += 1) await Promise.resolve();
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        await openCloudAgent({ ...item, id: 'cag_2', name: '另一个' }, 'zh');
        rejectSend(new Error('发送失败'));
        expect(await sending).toBe(false);
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(false);
        const view = remoteAssistantSessionSnapshot();
        expect(view?.projectPath).toBe('cloud-agent:cag_2');
        expect(view?.error).toBe('');
    });

    it('a send accepted after opening another task stays on the task that sent it', async () => {
        let releaseSend: (value: string) => void = () => {};
        const sendGate = new Promise<string>((resolve) => { releaseSend = resolve; });
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') return sendGate;
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async (id: string) => (id === 'cag_2' ? 'grant-2' : 'grant-1')),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const sending = remoteAssistantSend('你好');
        for (let tick = 0; tick < 8 && !cloudTurnRunning('cag_1', 'idle'); tick += 1) await Promise.resolve();
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        await openCloudAgent({ ...item, id: 'cag_2', name: '另一个' }, 'zh');
        releaseSend('{}');
        expect(await sending).toBe(true);
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        const view = remoteAssistantSessionSnapshot();
        expect(view?.projectPath).toBe('cloud-agent:cag_2');
        expect(view?.taskName).toBe('另一个');
        expect(view?.messages.some(message => message.content.includes('你好'))).toBe(false);
    });

    it('keeps a token that arrived while the opening watch was in flight', async () => {
        let releaseWatch: (value: string) => void = () => {};
        const watchGate = new Promise<string>((resolve) => { releaseWatch = resolve; });
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') return watchGate;
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        const opening = openCloudAgent(item, 'zh');
        for (let tick = 0; tick < 20 && !op.mock.calls.some(call => call[1] === 'cloud_watch_task'); tick += 1) {
            await Promise.resolve();
        }
        expect(op.mock.calls.some(call => call[1] === 'cloud_watch_task')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '刚到',
            cursor: 1,
        });
        releaseWatch(JSON.stringify({ session_key: session, cursor: 0, parts: [] }));
        await opening;
        const key = cloudAgentStoreKey('grant-1', session);
        expect(cloudAgentRound(key).body).toContain('刚到');
        expect(remoteAssistantSessionSnapshot()?.messages.some(message => message.content.includes('刚到'))).toBe(true);
    });

    it('a newer watch snapshot still replaces the token that arrived during it', async () => {
        let releaseWatch: (value: string) => void = () => {};
        const watchGate = new Promise<string>((resolve) => { releaseWatch = resolve; });
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['assistant\n快照'] });
            if (name === 'cloud_watch_task') return watchGate;
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        const opening = openCloudAgent(item, 'zh');
        for (let tick = 0; tick < 20 && !op.mock.calls.some(call => call[1] === 'cloud_watch_task'); tick += 1) {
            await Promise.resolve();
        }
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '刚到',
            cursor: 1,
        });
        releaseWatch(JSON.stringify({
            request_id: 'req-1',
            session_key: session,
            cursor: 2,
            responded: true,
            parts: [{ kind: 'text', seq: 1, text: '快照' }],
        }));
        await opening;
        const key = cloudAgentStoreKey('grant-1', session);
        expect(cloudAgentRound(key).body).toContain('快照');
        expect(cloudAgentRound(key).body).not.toContain('刚到');
    });

    it('a previous round closing does not clear a follow-up that was sent from another task', async () => {
        let releaseSend: (value: string) => void = () => {};
        const sendGate = new Promise<string>((resolve) => { releaseSend = resolve; });
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') return sendGate;
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async (id: string) => (id === 'cag_2' ? 'grant-2' : 'grant-1')),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '部分',
            cursor: 1,
        });
        const sending = remoteAssistantSend('下一句');
        for (let tick = 0; tick < 8 && !cloudTurnRunning('cag_1', 'idle'); tick += 1) await Promise.resolve();
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        await openCloudAgent({ ...item, id: 'cag_2', name: '另一个' }, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'response',
            request_id: 'req-1',
            cursor: 2,
            text: '好',
            terminal: { text: '好' },
        });
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-2',
            cursor: 3,
            display_text: '下一句',
        });
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'response',
            request_id: 'req-2',
            cursor: 4,
            text: '好',
            terminal: { text: '好' },
        });
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(false);
        releaseSend('{}');
        await sending;
    });

    it('a history reload keeps a send the server has not stored yet', async () => {
        let historyCalls = 0;
        let releaseReload: (value: string) => void = () => {};
        const reloadGate = new Promise<string>((resolve) => { releaseReload = resolve; });
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                historyCalls += 1;
                if (historyCalls === 1) return JSON.stringify({ messages: ['user\n之前'] });
                return reloadGate;
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('下一句')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'response',
            request_id: 'req-1',
            cursor: 1,
            text: '好',
            terminal: { text: '好' },
        });
        for (let tick = 0; tick < 8 && historyCalls < 2; tick += 1) await Promise.resolve();
        expect(historyCalls).toBe(2);
        releaseReload(JSON.stringify({
            messages: ['user\n之前', 'assistant\n好'],
            request_ids: ['req-1', 'req-1'],
        }));
        for (let tick = 0; tick < 8; tick += 1) await Promise.resolve();
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.filter(content => content.includes('下一句'))).toEqual(['下一句']);
        expect(contents.filter(content => content.includes('好'))).toEqual(['好']);
        const sentAt = contents.findIndex(content => content.includes('下一句'));
        const replyAt = contents.findIndex(content => content.includes('好'));
        expect(replyAt).toBeGreaterThanOrEqual(0);
        expect(sentAt).toBeGreaterThan(replyAt);
    });

    it('places the previous reply above the follow-up line once', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({
                messages: ['assistant\n旧回复'],
                request_ids: ['req-1'],
            });
            if (name === 'cloud_watch_task') {
                return JSON.stringify({
                    request_id: 'req-1',
                    session_key: session,
                    cursor: 2,
                    responded: true,
                    parts: [{ kind: 'text', seq: 1, text: '旧回复' }],
                });
            }
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('下一句')).toBe(true);
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.filter(content => content.includes('旧回复'))).toEqual(['旧回复']);
        const replyAt = contents.findIndex(content => content.includes('旧回复'));
        const sentAt = contents.findIndex(content => content.includes('下一句'));
        expect(sentAt).toBeGreaterThan(replyAt);
    });

    it('reopening a task whose lane is gone clears a follow-up mark', async () => {
        let watches = 0;
        let releaseSend: (value: string) => void = () => {};
        const sendGate = new Promise<string>((resolve) => { releaseSend = resolve; });
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') {
                watches += 1;
                if (watches >= 3) return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
                return '{}';
            }
            if (name === 'cloud_send_message') return sendGate;
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async (id: string) => (id === 'cag_2' ? 'grant-2' : 'grant-1')),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '部分',
            cursor: 1,
        });
        const sending = remoteAssistantSend('下一句');
        for (let tick = 0; tick < 8 && !cloudTurnRunning('cag_1', 'idle'); tick += 1) await Promise.resolve();
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        await openCloudAgent({ ...item, id: 'cag_2', name: '另一个' }, 'zh');
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(true);
        await openCloudAgent(item, 'zh');
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(false);
        releaseSend('{}');
        await sending;
        expect(cloudTurnRunning('cag_1', 'idle')).toBe(false);
    });

    it('a parked send shows the queued badge until its round starts', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                return JSON.stringify({ accepted: true, queued: true, queue_id: 'que_1', task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('排队的话')).toBe(true);
        const parked = remoteAssistantSessionSnapshot()?.messages.find(message => message.role === 'user' && message.content === '排队的话');
        expect(parked?.queued).toBe(true);

        // The srv started the parked turn — the badge goes away with it.
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '排队的话',
        });
        const started = remoteAssistantSessionSnapshot()?.messages.find(message => message.role === 'user' && message.content === '排队的话');
        expect(started?.queued).toBeFalsy();
    });

    it('keeps an identical parked send queued when a later one starts', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const clientIDs: string[] = [];
        const op = vi.fn(async (_grant: string, name: string, payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                clientIDs.push(String(JSON.parse(String(payload || '{}')).client_message_id || ''));
                return JSON.stringify({ accepted: true, queued: true, queue_id: 'que_1', task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('你好')).toBe(true);
        expect(await remoteAssistantSend('你好')).toBe(true);
        expect(clientIDs).toHaveLength(2);
        const rows = () => (remoteAssistantSessionSnapshot()?.messages || []).filter(message => message.role === 'user' && message.content === '你好');
        expect(rows().map(message => !!message.queued)).toEqual([true, true]);

        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-2',
            cursor: 1,
            display_text: '你好',
            client_message_id: clientIDs[1],
        });
        const after = rows();
        expect(after).toHaveLength(2);
        expect(!!after[0].queued).toBe(true);
        expect(after[1].queued).toBeFalsy();
    });

    it('keeps the open answer above every parked send', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let sent = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                sent += 1;
                if (sent === 1) return JSON.stringify({ accepted: true, request_id: 'req-1', task_id: 'task-1' });
                return JSON.stringify({ accepted: true, queued: true, queue_id: `que_${sent}`, task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('先问')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '先问',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '正在答',
            cursor: 2,
        });
        expect(await remoteAssistantSend('甲')).toBe(true);
        expect(await remoteAssistantSend('乙')).toBe(true);
        const messages = remoteAssistantSessionSnapshot()?.messages || [];
        expect(messages.map(message => message.content)).toEqual(['先问', '正在答', '甲', '乙']);
        expect(messages.filter(message => message.queued).map(message => message.content)).toEqual(['甲', '乙']);
    });

    it('keeps the open round card and notice above parked sends', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let sent = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                sent += 1;
                if (sent === 1) return JSON.stringify({ accepted: true, request_id: 'req-1', task_id: 'task-1' });
                return JSON.stringify({ accepted: true, queued: true, queue_id: `que_${sent}`, task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('先问')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '先问',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '正在答',
            cursor: 2,
        });
        expect(await remoteAssistantSend('甲')).toBe(true);
        expect(await remoteAssistantSend('乙')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'card',
            request_id: 'req-1',
            cursor: 3,
            kind: 'confirmation',
            text: '请确认',
            confirmation: { id: 'gate-1' },
            actions: [{ label: '好', command: '好' }],
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'card',
            request_id: 'req-1',
            cursor: 4,
            kind: 'notice',
            text: '注意一下',
        });
        const messages = remoteAssistantSessionSnapshot()?.messages || [];
        expect(messages.map(message => message.content)).toEqual(['先问', '正在答', '注意一下', '甲', '乙']);
        const answer = messages.find(message => message.content === '正在答');
        expect(answer?.actions?.map(action => action.command)).toEqual(['好']);
        expect(answer?.confirmation?.id).toBe('gate-1');
        expect(messages.filter(message => message.queued).map(message => message.content)).toEqual(['甲', '乙']);
    });

    it('keeps a card that arrives before the answer above parked sends', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let sent = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                sent += 1;
                if (sent === 1) return JSON.stringify({ accepted: true, request_id: 'req-1', task_id: 'task-1' });
                return JSON.stringify({ accepted: true, queued: true, queue_id: `que_${sent}`, task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('先问')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '先问',
        });
        expect(await remoteAssistantSend('甲')).toBe(true);
        expect(await remoteAssistantSend('乙')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'card',
            request_id: 'req-1',
            cursor: 2,
            kind: 'confirmation',
            text: '请确认',
            confirmation: { id: 'gate-1' },
            actions: [{ label: '好', command: '好' }],
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'card',
            request_id: 'req-1',
            cursor: 3,
            kind: 'notice',
            text: '注意一下',
        });
        const messages = remoteAssistantSessionSnapshot()?.messages || [];
        expect(messages.map(message => message.content)).toEqual(['先问', '请确认', '注意一下', '甲', '乙']);
        const ask = messages.find(message => message.content === '请确认');
        expect(ask?.actions?.map(action => action.command)).toEqual(['好']);
        expect(ask?.confirmation?.id).toBe('gate-1');
        expect(messages.filter(message => message.queued).map(message => message.content)).toEqual(['甲', '乙']);
    });

    it('keeps the admitted round above sends that are still parked', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const clientIDs: string[] = [];
        let sent = 0;
        const op = vi.fn(async (_grant: string, name: string, payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                sent += 1;
                clientIDs.push(String(JSON.parse(String(payload || '{}')).client_message_id || ''));
                if (sent === 1) return JSON.stringify({ accepted: true, request_id: 'req-1', task_id: 'task-1' });
                return JSON.stringify({ accepted: true, queued: true, queue_id: `que_${sent}`, task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('先问')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '先问',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-1',
            text: '正在答',
            cursor: 2,
        });
        expect(await remoteAssistantSend('甲')).toBe(true);
        expect(await remoteAssistantSend('乙')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-2',
            cursor: 3,
            display_text: '甲',
            client_message_id: clientIDs[1],
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'token',
            request_id: 'req-2',
            text: '答甲',
            cursor: 4,
        });
        const messages = remoteAssistantSessionSnapshot()?.messages || [];
        expect(messages.map(message => message.content)).toEqual(['先问', '甲', '答甲', '乙']);
        expect(messages.filter(message => message.queued).map(message => message.content)).toEqual(['乙']);
    });

    it('binds a parked send when its round starts before the ack', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let clientID = '';
        let releaseSend: (value: string) => void = () => {};
        const sendGate = new Promise<string>((resolve) => { releaseSend = resolve; });
        const op = vi.fn(async (_grant: string, name: string, payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_send_message') {
                clientID = String(JSON.parse(String(payload || '{}')).client_message_id || '');
                streamHandlers[0]?.({
                    grant_id: 'grant-1',
                    session_key: session,
                    project_path: '',
                    event: 'round_started',
                    request_id: 'req-9',
                    cursor: 1,
                    display_text: '排队的话',
                    client_message_id: clientID,
                });
                return sendGate;
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const sending = remoteAssistantSend('排队的话');
        for (let tick = 0; tick < 8 && !clientID; tick += 1) await Promise.resolve();
        expect(clientID).not.toBe('');
        releaseSend(JSON.stringify({ accepted: true, queued: true, queue_id: 'que_1', task_id: 'task-1' }));
        expect(await sending).toBe(true);
        const rows = remoteAssistantSessionSnapshot()?.messages.filter(message => message.content === '排队的话') || [];
        expect(rows).toHaveLength(1);
        expect(rows[0].queued).toBeFalsy();
    });

    it('does not append a parked send the book already admitted', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let clientID = '';
        const op = vi.fn(async (_grant: string, name: string, payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                if (!clientID) return JSON.stringify({ messages: [] });
                return JSON.stringify({
                    messages: ['user\n排队的话', 'assistant\n好'],
                    request_ids: ['req-9', 'req-9'],
                    client_message_ids: [clientID, ''],
                });
            }
            if (name === 'cloud_send_message') {
                clientID = String(JSON.parse(String(payload || '{}')).client_message_id || '');
                streamHandlers[0]?.({
                    grant_id: 'grant-1',
                    session_key: session,
                    project_path: '',
                    event: 'round_started',
                    request_id: 'req-9',
                    cursor: 1,
                    display_text: '排队的话',
                    client_message_id: clientID,
                });
                streamHandlers[0]?.({
                    grant_id: 'grant-1',
                    session_key: session,
                    project_path: '',
                    event: 'response',
                    request_id: 'req-9',
                    cursor: 2,
                    terminal: { text: '好' },
                });
                await Promise.resolve();
                return JSON.stringify({ accepted: true, queued: true, queue_id: 'que_1', task_id: 'task-1' });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('排队的话')).toBe(true);
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.filter(content => content === '排队的话')).toEqual(['排队的话']);
        expect(contents.filter(content => content === '好')).toEqual(['好']);
        const user = remoteAssistantSessionSnapshot()?.messages.find(message => message.content === '排队的话');
        expect(user?.queued).toBeFalsy();
    });

    it('folds styled tool progress into the live row tool calls', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '干活',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'progress',
            request_id: 'req-1',
            cursor: 2,
            text: '工具 · 执行命令 (bash)\ngit status',
        });
        const row = remoteAssistantSessionSnapshot()?.messages.find(message => message.remoteLive);
        expect(row?.toolCalls?.length).toBe(1);
        expect(row?.toolCalls?.[0].name).toBe('bash');
        expect(row?.toolCalls?.[0].action).toBe('执行命令');
        expect(row?.toolCalls?.[0].detail).toBe('git status');
        expect(row?.content).toContain('<!--maclaw-tool:');
    });

    it('carries produced files from history onto transcript rows', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({
                messages: ['user\n做个表', 'assistant\n报表已生成'],
                files: [null, ['out/report.csv']],
            });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const rows = remoteAssistantSessionSnapshot()?.messages || [];
        expect(rows[0].localFilePaths).toBeUndefined();
        expect(rows[1].localFilePaths).toEqual(['out/report.csv']);
    });

    it('attaches a response terminal local_file_paths to the live row', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            // The book snapshot still has only the prompt. The answer must
            // stay after that prompt anyway.
            if (name === 'cloud_get_task') return JSON.stringify({ messages: ['user\n出图'], files: [[]] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '出图',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'response',
            request_id: 'req-1',
            cursor: 2,
            text: '图好了',
            terminal: { text: '图好了', local_file_paths: ['pics/a.png'] },
        });
        const row = remoteAssistantSessionSnapshot()?.messages.find(message => message.localFilePaths);
        expect(row?.localFilePaths).toEqual(['pics/a.png']);

        // A new turn owns a new artifact list. The previous terminal stays
        // retired until the book reports that request id. A stale snapshot
        // must not drop it.
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-2',
            cursor: 3,
            display_text: '再来一张',
        });
        const key = cloudAgentStoreKey('grant-1', session);
        expect(cloudAgentRound(key).artifacts).toEqual([]);
        const texts = () => (remoteAssistantSessionSnapshot()?.messages || []).map(message => message.content);
        expect(texts()).toEqual(['出图', '图好了', '再来一张']);
        const kept = (remoteAssistantSessionSnapshot()?.messages || []).filter(message => message.localFilePaths?.includes('pics/a.png'));
        expect(kept.map(message => message.content)).toEqual(['图好了']);
        expect(kept.every(message => message.role === 'assistant' && !message.remoteLive)).toBe(true);
        await vi.waitFor(() => {
            expect(texts()).toEqual(['出图', '图好了', '再来一张']);
        });
    });

    it('does not fold a later turn into an earlier row with the same text', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({
                messages: ['user\n甲', 'assistant\n好'],
                request_ids: ['req-1', 'req-1'],
            });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'response',
            request_id: 'req-2',
            cursor: 1,
            text: '好',
            terminal: { text: '好' },
        });
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.filter(content => content === '好')).toEqual(['好', '好']);
    });

    it('keeps every closed round until the book names its request id', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({
                messages: ['user\n问'],
                request_ids: ['req-0'],
            });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const frame = (event: string, requestId: string, cursor: number, text: string) => {
            streamHandlers[0]?.({
                grant_id: 'grant-1',
                session_key: session,
                event,
                request_id: requestId,
                cursor,
                text,
                display_text: event === 'round_started' ? text : undefined,
                terminal: event === 'response' ? { text } : undefined,
            });
        };
        frame('response', 'req-1', 1, '第一句');
        frame('round_started', 'req-2', 2, '二');
        frame('response', 'req-2', 3, '第二句');
        frame('round_started', 'req-3', 4, '三');
        const messages = remoteAssistantSessionSnapshot()?.messages || [];
        expect(messages.filter(message => message.content === '第一句').map(message => message.remoteLive)).toEqual([undefined]);
        expect(messages.filter(message => message.content === '第二句').map(message => message.remoteLive)).toEqual([undefined]);
    });

    it('shows a produced file when the assistant row has no text', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({
                messages: ['user\n出图', 'assistant\n'],
                files: [[], ['pics/a.png']],
                request_ids: ['req-1', 'req-1'],
            });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'response',
            request_id: 'req-1',
            cursor: 1,
            terminal: { text: '', local_file_paths: ['pics/a.png'] },
        });
        const kept = (remoteAssistantSessionSnapshot()?.messages || []).filter(message => message.localFilePaths?.includes('pics/a.png'));
        expect(kept).toHaveLength(1);
        expect(kept[0].remoteLive).toBeUndefined();
    });

    it('binds the send ack request id so a different display text is not a second prompt', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({
                messages: ['user\n之前'],
                request_ids: ['req-1'],
            });
            if (name === 'cloud_send_message') return JSON.stringify({ request_id: 'req-2' });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('下一句')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-2',
            cursor: 1,
            display_text: '另一句',
        });
        const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
        expect(contents.filter(content => content === '下一句')).toEqual(['下一句']);
        expect(contents.filter(content => content === '另一句')).toEqual([]);
    });

    it('reloads the interrupt note after stop and does not keep the partial beside it', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        let reads = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                reads += 1;
                if (reads === 1) return JSON.stringify({ messages: [] });
                return JSON.stringify({
                    messages: ['user\n你好', 'assistant\n已停止'],
                    request_ids: ['req_1', 'req_1'],
                });
            }
            if (name === 'cloud_send_message') return JSON.stringify({ request_id: 'req_1' });
            if (name === 'cloud_stop_task') return JSON.stringify({ ok: true, cancelled: ['req_1'] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await remoteAssistantSend('你好')).toBe(true);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'token',
            request_id: 'req_1',
            text: 'pong',
            cursor: 1,
        });
        expect(await remoteAssistantStop()).toBe(true);
        await vi.waitFor(() => {
            const contents = remoteAssistantSessionSnapshot()?.messages.map(message => message.content) || [];
            expect(contents.filter(content => content === '已停止')).toEqual(['已停止']);
            expect(contents.filter(content => content === 'pong')).toEqual([]);
        });
    });

    it('reloads produced paths after the repository binding moves them', async () => {
        let reads = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                reads += 1;
                const path = reads === 1 ? 'old.pdf' : 'new.pdf';
                return JSON.stringify({
                    messages: ['assistant\n好'],
                    files: [[path]],
                    request_ids: ['req-1'],
                });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudAgentGit: vi.fn(async () => ({ connected: true, repo: 'ada/fresh' })),
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        expect(remoteAssistantSessionSnapshot()?.messages.find(message => message.localFilePaths)?.localFilePaths).toEqual(['old.pdf']);
        await refreshCloudGit('cag_1');
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.messages.find(message => message.localFilePaths)?.localFilePaths).toEqual(['new.pdf']);
        });
    });

    it('flips the header repo chip the moment the connect call resolves, before the re-read', async () => {
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudAgentGit: vi.fn(async () => ({ connected: false })),
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        // Let the open-time refresh settle first (undefined → {connected:false}),
        // so it cannot clobber the optimistic flip below.
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.cloudGit).toEqual({ connected: false });
        });
        // The dialog calls this synchronously with the ConnectCloudAgentGit
        // response; the header repo chip must flip without waiting for the
        // slower GetCloudAgentGit round-trip.
        noteCloudGitConnected('cag_1', { repo: 'znsoft2/test-snake', service: 'gitlab', origin: 'https://gitlab.com' });
        expect(remoteAssistantSessionSnapshot()?.cloudGit).toEqual({
            connected: true,
            repo: 'znsoft2/test-snake',
            service: 'gitlab',
            origin: 'https://gitlab.com',
        });
        // Another instance's connect must not flip the open task.
        noteCloudGitConnected('cag_other', { repo: 'else/where' });
        expect(remoteAssistantSessionSnapshot()?.cloudGit?.repo).toBe('znsoft2/test-snake');
    });

    it('keeps service and origin from the git re-read so the header chip can link out', async () => {
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudAgentGit: vi.fn(async () => ({ connected: true, repo: 'ada/fresh', service: 'gitlab', origin: 'https://gitlab.example.com' })),
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        // The open-time refresh fires un-awaited inside openCloudAgent.
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.cloudGit).toEqual({
                connected: true,
                repo: 'ada/fresh',
                service: 'gitlab',
                origin: 'https://gitlab.example.com',
            });
        });
    });
});

describe('cloud stream resync', () => {
    it('re-watches the task when a stream frame gaps', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const key = cloudAgentStoreKey('grant-1', session);
        let watchCalls = 0;
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') {
                watchCalls += 1;
                if (watchCalls === 1) return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
                return JSON.stringify({
                    session_key: session,
                    request_id: 'req-1',
                    cursor: 5,
                    parts: [{ kind: 'text', seq: 1, text: 'recovered body' }],
                });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const before = watchCalls;
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: 'hi',
        });
        // Cursors 2-4 never arrived: the reducer marks the gap.
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'token',
            request_id: 'req-1',
            cursor: 5,
            cursor_from: 5,
            text: 'tail',
        });
        expect(cloudAgentRound(key).gap).toBe(true);
        await vi.waitFor(() => expect(watchCalls).toBeGreaterThan(before));
        await vi.waitFor(() => {
            expect(cloudAgentRound(key).gap).toBe(false);
            expect(cloudAgentRound(key).body).toContain('recovered body');
        });
    });

    it('publishes the page shot a resync watch recovered', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const shot = (id: string) => `Coding Agent Event: ${JSON.stringify({
            agent: 'coding',
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            visual_preview: { id, page: 'web/index.html' },
        })}`;
        let watchCalls = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') {
                watchCalls += 1;
                if (watchCalls === 1) return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
                return JSON.stringify({
                    session_key: session,
                    request_id: 'req-1',
                    cursor: 5,
                    parts: [{ kind: 'progress', seq: 2, text: shot('fedcba9876543210') }],
                    visual_previews: [{ id: 'fedcba9876543210', page: 'web/index.html' }],
                });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: 'hi',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'progress',
            request_id: 'req-1',
            cursor: 2,
            cursor_from: 2,
            text: shot('0123456789abcdef'),
        });
        expect(remoteAssistantSessionSnapshot()?.live?.visualPreviews).toEqual([
            { id: '0123456789abcdef', page: 'web/index.html' },
        ]);
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'token',
            request_id: 'req-1',
            cursor: 5,
            cursor_from: 5,
            text: 'tail',
        });
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.live?.visualPreviews).toEqual([
                { id: 'fedcba9876543210', page: 'web/index.html' },
            ]);
        });
    });

    it('rewrites the open trail when history still names that picture', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const shot = (id: string) => `Coding Agent Event: ${JSON.stringify({
            agent: 'coding',
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            added: 2,
            removed: 1,
            visual_preview: { id, page: 'web/index.html' },
        })}`;
        let reads = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                reads += 1;
                if (reads === 1) return JSON.stringify({ messages: [] });
                return JSON.stringify({
                    messages: ['user\n改页面', 'assistant\n改好了'],
                    request_ids: ['req-1', 'req-1'],
                    events: [[], [{ kind: 'progress', text: shot('0123456789abcdef'), seq: 2 }]],
                    visual_previews: [[], [{ id: 'fedcba9876543210', page: 'web/index.html' }]],
                });
            }
            if (name === 'cloud_watch_task') return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudAgentGit: vi.fn(async () => ({ connected: true, repo: 'ada/page' })),
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '改页面',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'progress',
            request_id: 'req-1',
            cursor: 2,
            cursor_from: 2,
            text: shot('0123456789abcdef'),
        });
        await refreshCloudGit('cag_1');
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.live?.visualPreviews).toEqual([
                { id: 'fedcba9876543210', page: 'web/index.html' },
            ]);
            const message = remoteAssistantSessionSnapshot()?.messages.find(row =>
                (row.codingTimeline || []).some(entry => (entry.content || '').includes('web/index.html')));
            const text = (message?.codingTimeline || []).map(entry => entry.content || '').join('\n');
            expect(text).toContain('fedcba9876543210');
            expect(text).not.toContain('0123456789abcdef');
            expect(text).toContain('"added":2');
        });
    });

    it('rewrites a settled page shot when history still names that picture', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const shot = (id: string) => `Coding Agent Event: ${JSON.stringify({
            agent: 'coding',
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            added: 2,
            removed: 1,
            visual_preview: { id, page: 'web/index.html' },
        })}`;
        let reads = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                reads += 1;
                if (reads === 1) return JSON.stringify({ messages: [] });
                return JSON.stringify({
                    messages: ['user\n改页面', 'assistant\n改好了'],
                    request_ids: ['req-1', 'req-1'],
                    events: [[], [{ kind: 'progress', text: shot('0123456789abcdef'), seq: 2 }]],
                    visual_previews: [[], [{ id: 'fedcba9876543210', page: 'web/index.html' }]],
                });
            }
            if (name === 'cloud_watch_task') return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudAgentGit: vi.fn(async () => ({ connected: true, repo: 'ada/page' })),
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '改页面',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'progress',
            request_id: 'req-1',
            cursor: 2,
            cursor_from: 2,
            text: shot('0123456789abcdef'),
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-2',
            cursor: 3,
            cursor_from: 3,
            display_text: '下一轮',
        });
        await refreshCloudGit('cag_1');
        await vi.waitFor(() => {
            const message = remoteAssistantSessionSnapshot()?.messages.find(row =>
                (row.codingTimeline || []).some(entry => (entry.content || '').includes('web/index.html')));
            const text = (message?.codingTimeline || []).map(entry => entry.content || '').join('\n');
            expect(text).toContain('fedcba9876543210');
            expect(text).not.toContain('0123456789abcdef');
            expect(text).toContain('"added":2');
            expect(message?.visualPreviews).toEqual([{ id: 'fedcba9876543210', page: 'web/index.html' }]);
        });
    });

    it('keeps a settled picture history has not seen yet', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const shot = (id: string) => `Coding Agent Event: ${JSON.stringify({
            agent: 'coding',
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            visual_preview: { id, page: 'web/index.html' },
        })}`;
        let reads = 0;
        const op = vi.fn(async (_grant: string, name: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') {
                reads += 1;
                if (reads === 1) return JSON.stringify({ messages: [] });
                return JSON.stringify({
                    messages: ['user\n改页面', 'assistant\n改好了'],
                    request_ids: ['req-1', 'req-1'],
                    events: [[], [{ kind: 'progress', text: shot('0123456789abcdef'), seq: 2 }]],
                    visual_previews: [[], [{ id: '0123456789abcdef', page: 'web/index.html' }]],
                });
            }
            if (name === 'cloud_watch_task') return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudAgentGit: vi.fn(async () => ({ connected: true, repo: 'ada/page' })),
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-1',
            cursor: 1,
            display_text: '改页面',
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'progress',
            request_id: 'req-1',
            cursor: 2,
            cursor_from: 2,
            text: shot('fedcba9876543210'),
        });
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            event: 'round_started',
            request_id: 'req-2',
            cursor: 3,
            cursor_from: 3,
            display_text: '下一轮',
        });
        await refreshCloudGit('cag_1');
        await vi.waitFor(() => {
            const message = remoteAssistantSessionSnapshot()?.messages.find(row =>
                (row.codingTimeline || []).some(entry => (entry.content || '').includes('fedcba9876543210')));
            const text = (message?.codingTimeline || []).map(entry => entry.content || '').join('\n');
            expect(text).toContain('fedcba9876543210');
            expect(text).not.toContain('0123456789abcdef');
        });
    });

    it('labels the official cloud service when the instance has no private srv', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        const session = remoteAssistantSessionSnapshot();
        expect(session?.machineName).toBe('云端');
        expect(session?.serverLabel).toBe('官方云端服务');
        expect(session?.cloudKind).toBe('session');
    });

    it('publishes a coding instance as a coding task', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent({ ...item, kind: 'coding' }, 'zh');
        expect(remoteAssistantSessionSnapshot()?.cloudKind).toBe('coding');
    });

    it('labels the private maclawsrv node name and address of the instance', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudSrvChoice: vi.fn(async () => ({
                node_id: 'node-7',
                nodes: [{ node_id: 'node-7', name: '我家服务器', address: 'http://10.0.0.7:8080', online: true }],
            })),
        });
        await openCloudAgent({ ...item, srvNodeId: 'node-7' }, 'zh');
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.serverLabel).toBe('私有 maclawsrv · 我家服务器 · http://10.0.0.7:8080');
        });
    });

    it('falls back to the node id when the srv choice cannot resolve it, and to the pin while unprovisioned', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            GetCloudSrvChoice: vi.fn(async () => ({ node_id: '', nodes: [] })),
        });
        await openCloudAgent({ ...item, srvNodeId: 'node-9' }, 'zh');
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.serverLabel).toBe('私有 maclawsrv · node-9');
        });

        await openCloudAgent({ ...item, id: 'cag_2', status: 'provision_failed' }, 'zh');
        expect(remoteAssistantSessionSnapshot()?.serverLabel).toBe('官方云端服务');
        resetCloudAssistantForTests();

        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-2'),
            RemoteControlOp: op,
            GetCloudSrvChoice: vi.fn(async () => ({
                node_id: 'node-7',
                nodes: [{ node_id: 'node-7', name: '我家服务器', address: 'http://10.0.0.7:8080', online: true }],
            })),
        });
        await openCloudAgent({ ...item, id: 'cag_3', status: 'provision_failed' }, 'zh');
        await vi.waitFor(() => {
            expect(remoteAssistantSessionSnapshot()?.serverLabel).toBe('私有 maclawsrv · 我家服务器 · http://10.0.0.7:8080');
        });
    });
});
describe('cloud workflow state', () => {
    it('stores a workflow_state frame beside the round and publishes it on the session', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const key = cloudAgentStoreKey('grant-1', session);
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') return JSON.stringify({ session_key: session, cursor: 0, parts: [] });
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(workflowForKey(key)).toBeNull();

        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'workflow_state',
            workflow: {
                id: 'wf-1',
                status: 'active',
                type: 'coding',
                current_phase: 'requirements',
                phases: [{ id: 'requirements', name: '需求文档', status: 'running' }],
                awaiting_form: true,
                form_schema: { title: '项目基本信息', fields: [{ name: 'project_name', label: '项目名称', type: 'text', required: true }] },
            },
        });
        const stored = workflowForKey(key);
        expect(stored?.awaiting_form).toBe(true);
        expect(stored?.form_schema?.fields?.[0]?.name).toBe('project_name');
        expect(remoteAssistantSessionSnapshot()?.cloudWorkflow?.current_phase).toBe('requirements');

        // A snapshot without the field clears the workflow — the task's
        // machine has no active flow any more.
        streamHandlers[0]?.({
            grant_id: 'grant-1',
            session_key: session,
            project_path: '',
            event: 'workflow_state',
            workflow: null,
        });
        expect(workflowForKey(key)).toBeNull();
    });

    it('rides the watch snapshot workflow field into the store', async () => {
        const session = cloudAgentSessionKey('cag_1', 'task-1');
        const key = cloudAgentStoreKey('grant-1', session);
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') {
                return JSON.stringify({
                    session_key: session,
                    cursor: 0,
                    parts: [],
                    workflow: { id: 'wf-9', status: 'active', type: 'coding', pending_review: true, phases: [] },
                });
            }
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(workflowForKey(key)?.pending_review).toBe(true);
    });

    it('creates the task with the wizard workflow and resolved expert persona', async () => {
        const op = vi.fn(async (_grant: string, name: string, body?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [] });
            if (name === 'cloud_create_task') return JSON.stringify({ accepted: true, task_id: 'task-9' });
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            CreateCloudAgent: vi.fn(async () => ({ id: 'cag_1', name: '演示', kind: 'session', status: 'idle' })),
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            CloudAgentExpertProfile: vi.fn(async () => JSON.stringify({ id: 'expert-1', name: '论文评审', system_prompt: '你专门评审论文' })),
        });
        await startCloudAgentFromNewTask('演示', 'session', '评审这篇', 'zh', {
            workflowTemplateId: 'coding',
            workflowParams: { project_name: 'demo' },
            expertId: 'expert-1',
        });
        await vi.waitFor(() => {
            const created = op.mock.calls.find(call => call[1] === 'cloud_create_task');
            expect(created).toBeTruthy();
            const payload = JSON.parse(String(created?.[2]));
            expect(payload.workflow_template_id).toBe('coding');
            expect(payload.workflow_params).toEqual({ project_name: 'demo' });
            expect(payload.expert_name).toBe('论文评审');
            expect(payload.expert_prompt).toBe('你专门评审论文');
        });
    });

    it('keeps the wizard setup on the first task only — later sends reuse it', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [] });
            if (name === 'cloud_create_task') return JSON.stringify({ accepted: true, task_id: 'task-9' });
            if (name === 'cloud_send_message') return '{}';
            return '{}';
        });
        setBindings({
            CreateCloudAgent: vi.fn(async () => ({ id: 'cag_1', name: '演示', kind: 'session', status: 'idle' })),
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
            CloudAgentExpertProfile: vi.fn(async () => JSON.stringify({ id: 'expert-1', name: '评审', system_prompt: 'prompt' })),
        });
        await startCloudAgentFromNewTask('演示', 'session', '第一条', 'zh', { workflowTemplateId: 'coding', expertId: 'expert-1' });
        await vi.waitFor(() => expect(op.mock.calls.some(call => call[1] === 'cloud_send_message')).toBe(true));
        await remoteAssistantSend('第二条');
        // The instance keeps one open task: a second send must not mint a new
        // task (and so must not re-ship the wizard's workflow/expert).
        const creates = op.mock.calls.filter(call => call[1] === 'cloud_create_task');
        expect(creates).toHaveLength(1);
        const sends = op.mock.calls.filter(call => call[1] === 'cloud_send_message');
        expect(sends).toHaveLength(2);
        for (const send of sends) {
            expect(JSON.parse(String(send[2])).task_id).toBe('task-9');
        }
    });

    it('submitCloudWorkflowForm posts values through the submit op', async () => {
        const op = vi.fn(async (_grant: string, name: string, _payload?: string) => {
            if (name === 'cloud_list_tasks') return JSON.stringify({ tasks: [{ id: 'task-1' }] });
            if (name === 'cloud_get_task') return JSON.stringify({ messages: [] });
            if (name === 'cloud_watch_task') return JSON.stringify({ session_key: cloudAgentSessionKey('cag_1', 'task-1'), cursor: 0, parts: [] });
            if (name === 'cloud_submit_workflow_form') return '{}';
            return '{}';
        });
        setBindings({
            OpenCloudAgentGrant: vi.fn(async () => 'grant-1'),
            RemoteControlOp: op,
        });
        await openCloudAgent(item, 'zh');
        expect(await submitCloudWorkflowForm({ project_name: 'demo', _agent_view_variant: 'local' })).toBe(true);
        const call = op.mock.calls.find(entry => entry[1] === 'cloud_submit_workflow_form');
        const payload = JSON.parse(String(call?.[2]));
        expect(payload.task_id).toBe('task-1');
        expect(payload.values).toEqual({ project_name: 'demo', _agent_view_variant: 'local' });
        expect(payload.client_message_id).toMatch(/^cm_/);
    });
});

describe('cloud history timelines', () => {
    it('keeps events that were stored on a blank assistant row', () => {
        const progress = `Coding Agent Event: ${JSON.stringify({
            version: 1, agent: 'coding', event: 'tool_finished', detail: 'write_file', outcome: 'success',
            files: ['src/snake.cpp'], file_changes: [{ path: 'src/snake.cpp', added: 1, removed: 0 }],
        })}`;
        const messages = historyMessages(
            ['user\n改蛇', 'assistant\n'],
            [[], []],
            [[], [{ kind: 'progress', text: progress, seq: 1 }]],
            ['r1', 'r1'],
            {},
            '',
            new Set(),
        );
        expect(messages.map(message => message.role)).toEqual(['user', 'assistant']);
        expect(messages[0].codingTimeline).toBeUndefined();
        expect(messages[1].codingTimeline?.some(item => item.kind === 'progress')).toBe(true);
    });

    it('keeps a watched trail when it already covers the booked tools', () => {
        const progress = `Coding Agent Event: ${JSON.stringify({
            version: 1, agent: 'coding', event: 'tool_finished', detail: 'bash', command: 'ls', outcome: 'success',
        })}`;
        const watched = [
            { id: 't1', sequence: 1, kind: 'thinking' as const, content: '先看目录。', timestamp: 1 },
            { id: 'p1', sequence: 2, kind: 'progress' as const, content: progress, timestamp: 2 },
            { id: 't2', sequence: 3, kind: 'thinking' as const, content: '再编译。', timestamp: 3 },
        ];
        const messages = historyMessages(
            ['user\n做游戏', 'assistant\n完成。'],
            [[], []],
            [[], [
                { kind: 'progress', text: progress, seq: 1 },
                { kind: 'thinking', text: '先看目录。\n再编译。', seq: 2 },
            ]],
            ['r1', 'r1'],
            { r1: watched },
            '',
            new Set(),
        );
        expect(messages[1].codingTimeline).toBe(watched);
    });

    it('keeps the booked thought when the watched trail only has the tools', () => {
        const progress = `Coding Agent Event: ${JSON.stringify({
            version: 1, agent: 'coding', event: 'tool_finished', detail: 'bash', command: 'ls', outcome: 'success',
        })}`;
        const toolsOnly = [
            { id: 'p1', sequence: 1, kind: 'progress' as const, content: progress, timestamp: 1 },
        ];
        const messages = historyMessages(
            ['user\n做游戏', 'assistant\n完成。'],
            [[], []],
            [[], [
                { kind: 'progress', text: progress, seq: 1 },
                { kind: 'thinking', text: '先看目录。', seq: 2 },
            ]],
            ['r1', 'r1'],
            { r1: toolsOnly },
            '',
            new Set(),
        );
        expect(messages[1].codingTimeline?.map(item => item.kind)).toEqual(['thinking', 'progress']);
        expect(messages[1].codingTimeline?.[0].content).toBe('先看目录。');
    });

    it('uses the book when a mid-turn join watched fewer tools', () => {
        const first = `Coding Agent Event: ${JSON.stringify({
            version: 1, agent: 'coding', event: 'tool_finished', detail: 'bash', command: 'ls', outcome: 'success',
        })}`;
        const second = `Coding Agent Event: ${JSON.stringify({
            version: 1, agent: 'coding', event: 'tool_finished', detail: 'bash', command: 'g++', outcome: 'success',
        })}`;
        const partial = [
            { id: 't2', sequence: 3, kind: 'thinking' as const, content: '再编译。', timestamp: 3 },
            { id: 'p2', sequence: 4, kind: 'progress' as const, content: second, timestamp: 4 },
        ];
        const messages = historyMessages(
            ['user\n做游戏', 'assistant\n完成。'],
            [[], []],
            [[], [
                { kind: 'progress', text: first, seq: 1 },
                { kind: 'progress', text: second, seq: 2 },
                { kind: 'thinking', text: '先看目录。\n再编译。', seq: 3 },
            ]],
            ['r1', 'r1'],
            { r1: partial },
            '',
            new Set(),
        );
        expect(messages[1].codingTimeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'progress']);
        expect(messages[1].codingTimeline?.[0].content).toBe('先看目录。\n再编译。');
    });

    it('still hides a blank assistant row that has no event text', () => {
        const messages = historyMessages(
            ['user\n改蛇', 'assistant\n'],
            [[], []],
            [[], [{ kind: 'progress', text: '   ' }]],
            ['r1', 'r1'],
            {},
            '',
            new Set(),
        );
        expect(messages.map(message => message.role)).toEqual(['user']);
    });
});

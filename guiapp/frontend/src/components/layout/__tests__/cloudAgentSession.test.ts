import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
    applyCloudAgentStream,
    applyCloudAgentWatch,
    cloudAgentPageShots,
    cloudAgentRound,
    cloudAgentTrail,
    cloudAgentTrailRequestId,
    cloudAgentWorkbench,
    cloudAgentWorkflow,
    retargetCloudAgentLiveTrail,
    codingTimelineFromTurnEvents,
    resetCloudAgentRounds,
} from '../cloudAgentSession';

const GRANT = 'grant-1';
const INSTANCE = 'inst-1';
const SESSION = `cloud-agent:${INSTANCE}:task-1`;

function frame(event: string, extra: Record<string, unknown> = {}, requestId = 'r1') {
    return {
        grant_id: GRANT,
        session_key: SESSION,
        project_path: '',
        request_id: requestId,
        event,
        proto: 2,
        cursor: 0,
        seq: 0,
        ...extra,
    };
}

let cursor = 0;
function nextFrame(event: string, extra: Record<string, unknown> = {}, requestId = 'r1') {
    cursor += 1;
    return frame(event, { cursor, cursor_from: cursor, ...extra }, requestId);
}

const pageShot = (id: string) => `Coding Agent Event: ${JSON.stringify({
    agent: 'coding',
    event: 'tool_finished',
    detail: 'write_file',
    outcome: 'success',
    visual_preview: { id, page: 'web/index.html' },
})}`;
const startedJson = (command: string) => JSON.stringify({
    version: 1, agent: 'coding', event: 'tool_started', phase: 'running', title: '', detail: 'bash', command,
});
const finishedJson = (command: string, outcome = 'success') => JSON.stringify({
    version: 1, agent: 'coding', event: 'tool_finished', phase: 'running', title: '', detail: 'bash', command, outcome,
});

describe('codingTimelineFromTurnEvents', () => {
    it('folds a trailing sealed thought ahead of the tools and skips empty text', () => {
        const items = codingTimelineFromTurnEvents([
            { kind: 'progress', text: `Coding Agent Event: ${startedJson('ls')}`, seq: 1 },
            { kind: 'thinking', text: '先看目录。', seq: 2 },
            { kind: 'progress', text: '', seq: 3 },
        ]);
        expect(items?.map(item => item.kind)).toEqual(['thinking', 'progress']);
        expect(items?.[0].content).toBe('先看目录。');
        expect(codingTimelineFromTurnEvents([])).toBeUndefined();
        expect(codingTimelineFromTurnEvents(null)).toBeUndefined();
    });

    it('keeps a thought that was stored between tools', () => {
        const items = codingTimelineFromTurnEvents([
            { kind: 'thinking', text: '先看目录。', seq: 1 },
            { kind: 'progress', text: `Coding Agent Event: ${startedJson('ls')}`, seq: 2 },
            { kind: 'thinking', text: '再编译。', seq: 3 },
        ]);
        expect(items?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking']);
        expect(items?.filter(item => item.kind === 'thinking').map(item => item.content))
            .toEqual(['先看目录。', '再编译。']);
    });
});

describe('cloudAgentSession trail journal', () => {
    beforeEach(() => {
        resetCloudAgentRounds();
        cursor = 0;
        vi.restoreAllMocks();
    });

    it('builds one interleaved trail with tool_started merged into its tool_finished', () => {
        applyCloudAgentStream(nextFrame('round_started', { display_text: '〔云端〕做个贪吃蛇' }));
        applyCloudAgentStream(nextFrame('thinking', { state: 'delta', text: '先看目录。' }));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${startedJson('ls -la')}` }));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${finishedJson('ls -la')}` }));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${startedJson('g++ main.cpp')}` }));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${finishedJson('g++ main.cpp')}` }));
        applyCloudAgentStream(nextFrame('token', { text: '完成。' }));

        const trail = cloudAgentTrail(`${GRANT}\n${SESSION}`);
        expect(trail).not.toBeNull();
        expect(trail!.map(item => item.kind)).toEqual(['thinking', 'progress', 'progress']);
        expect(trail![0].content).toBe('先看目录。');
        // Each call is one row; the finished content replaced the running row.
        expect(trail![1].content).toContain('"event":"tool_finished"');
        expect(trail![1].content).toContain('ls -la');
        expect(trail![2].content).toContain('g++ main.cpp');
        expect(cloudAgentTrailRequestId(`${GRANT}\n${SESSION}`)).toBe('r1');
    });

    it('ignores frames of other sessions and non-trail events', () => {
        applyCloudAgentStream(nextFrame('round_started'));
        const key = `${GRANT}\n${SESSION}`;
        const before = cloudAgentTrail(key);
        applyCloudAgentStream(nextFrame('heartbeat'));
        applyCloudAgentStream(nextFrame('workbench_steps', { workbench: { step_statuses: [] } }));
        expect(cloudAgentTrail(key)).toBe(before);
    });

    it('a new request resets the trail', () => {
        applyCloudAgentStream(nextFrame('round_started', {}, 'r1'));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${startedJson('ls -la')}` }, 'r1'));
        expect(cloudAgentTrail(`${GRANT}\n${SESSION}`)).toHaveLength(1);
        applyCloudAgentStream(nextFrame('round_started', { display_text: '〔云端〕再来一轮' }, 'r2'));
        expect(cloudAgentTrail(`${GRANT}\n${SESSION}`)).toBeNull();
        expect(cloudAgentTrailRequestId(`${GRANT}\n${SESSION}`)).toBe('r2');
    });

    it('keeps the frame-built trail when a snapshot of the same settled round arrives', () => {
        applyCloudAgentStream(nextFrame('round_started'));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${startedJson('ls -la')}` }));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${finishedJson('ls -la')}` }));
        const key = `${GRANT}\n${SESSION}`;
        const built = cloudAgentTrail(key);
        expect(built).toHaveLength(1);

        // The snapshot only carries the last 40 progress rows and splits
        // thinking from progress — it must not shrink the finished trail.
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: 100,
            responded: true,
            display_text: '〔云端〕做个贪吃蛇',
            parts: [{ kind: 'progress', seq: 1, text: `Coding Agent Event: ${finishedJson('ls -la')}` }],
        });
        expect(cloudAgentTrail(key)).toBe(built);
    });

    it('seeds the trail from a watch snapshot when this controller joined mid-turn', () => {
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: 42,
            responded: false,
            display_text: '〔云端〕做个贪吃蛇',
            parts: [
                { kind: 'thinking', seq: 1, text: '先想一下。', done: true },
                { kind: 'progress', seq: 2, text: `Coding Agent Event: ${startedJson('ls -la')}` },
            ],
        });
        const trail = cloudAgentTrail(`${GRANT}\n${SESSION}`);
        expect(trail!.map(item => item.kind)).toEqual(['thinking', 'progress']);
        expect(trail![0].content).toBe('先想一下。');
    });

    it('keeps every tool row of a watch snapshot', () => {
        // The srv numbers the snapshot parts on its own: the thought carries
        // seq 1 and the progress rows carry 1..N. That numbering is not the
        // frame cursor the live frames use, so folding it as a sequence made
        // the first progress row look like a replay of the thought and drop
        // it.
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: 42,
            responded: false,
            display_text: '〔云端〕做个贪吃蛇',
            parts: [
                { kind: 'thinking', seq: 1, text: '先想一下。', done: true },
                { kind: 'progress', seq: 1, text: '工具 · 执行命令 (bash)\nls -la' },
                { kind: 'progress', seq: 2, text: '工具 · 读取文件 (read_file)\nsrc/main.go' },
            ],
        });
        const trail = cloudAgentTrail(`${GRANT}\n${SESSION}`);
        expect(trail!.map(item => item.kind)).toEqual(['thinking', 'progress', 'progress']);
        expect(trail![1].content).toContain('ls -la');
        expect(trail![2].content).toContain('src/main.go');
    });

    it('keeps a page shot that the snapshot progress tail no longer carries', () => {
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: 80,
            responded: false,
            parts: [{ kind: 'progress', seq: 40, text: '步骤39' }],
            visual_previews: [{ id: '0123456789abcdef', page: 'web/index.html' }],
        });
        expect(cloudAgentPageShots(`${GRANT}\n${SESSION}`)).toEqual([
            { id: '0123456789abcdef', page: 'web/index.html' },
        ]);
        applyCloudAgentStream(nextFrame('progress', {
            text: `Coding Agent Event: ${JSON.stringify({
                agent: 'coding',
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                visual_preview: { id: 'fedcba9876543210', page: 'web/index.html' },
            })}`,
        }));
        expect(cloudAgentPageShots(`${GRANT}\n${SESSION}`)).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
    });

    it('replaces a page shot when a caught-up snapshot names a newer picture', () => {
        applyCloudAgentStream(nextFrame('round_started'));
        applyCloudAgentStream(nextFrame('progress', { text: pageShot('0123456789abcdef') }));
        const key = `${GRANT}\n${SESSION}`;
        const last = cloudAgentRound(key).last;
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: last + 2,
            parts: [{ kind: 'progress', seq: 2, text: pageShot('fedcba9876543210') }],
            visual_previews: [{ id: 'fedcba9876543210', page: 'web/index.html' }],
        }, last);
        expect(cloudAgentPageShots(key)).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
        const texts = (cloudAgentTrail(key) || []).map(item => item.content || '');
        expect(texts.some(text => text.includes('fedcba9876543210'))).toBe(true);
        expect(texts.some(text => text.includes('0123456789abcdef'))).toBe(false);
    });

    it('rewrites only the page the caught-up snapshot replaced', () => {
        applyCloudAgentStream(nextFrame('round_started'));
        applyCloudAgentStream(nextFrame('progress', { text: pageShot('0123456789abcdef') }));
        applyCloudAgentStream(nextFrame('progress', { text: `Coding Agent Event: ${JSON.stringify({
            agent: 'coding',
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/about.html'],
            visual_preview: { id: 'aaaaaaaaaaaaaaaa', page: 'web/about.html' },
        })}` }));
        const key = `${GRANT}\n${SESSION}`;
        const last = cloudAgentRound(key).last;
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: last + 2,
            parts: [],
            visual_previews: [{ id: 'fedcba9876543210', page: 'web/index.html' }],
        }, last);
        const texts = (cloudAgentTrail(key) || []).map(item => item.content || '');
        expect(texts.some(text => text.includes('fedcba9876543210') && text.includes('web/index.html'))).toBe(true);
        expect(texts.some(text => text.includes('0123456789abcdef'))).toBe(false);
        expect(texts.some(text => text.includes('aaaaaaaaaaaaaaaa') && text.includes('web/about.html'))).toBe(true);
    });

    it('keeps a frame shot when the snapshot is from before those frames', () => {
        applyCloudAgentStream(nextFrame('round_started'));
        applyCloudAgentStream(nextFrame('progress', { text: pageShot('fedcba9876543210') }));
        const key = `${GRANT}\n${SESSION}`;
        const last = cloudAgentRound(key).last;
        applyCloudAgentWatch(GRANT, SESSION, {
            session_key: SESSION,
            request_id: 'r1',
            cursor: last - 1,
            parts: [],
            visual_previews: [{ id: '0123456789abcdef', page: 'web/index.html' }],
        }, last);
        expect(cloudAgentPageShots(key)).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
        const texts = (cloudAgentTrail(key) || []).map(item => item.content || '');
        expect(texts.some(text => text.includes('fedcba9876543210'))).toBe(true);
        expect(texts.some(text => text.includes('0123456789abcdef'))).toBe(false);
    });

    it('rewrites the live trail only when history already names that picture', () => {
        const written = (id: string) => `Coding Agent Event: ${JSON.stringify({
            agent: 'coding',
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            added: 2,
            removed: 1,
            visual_preview: { id, page: 'web/index.html' },
        })}`;
        applyCloudAgentStream(nextFrame('round_started'));
        applyCloudAgentStream(nextFrame('progress', { text: written('0123456789abcdef') }));
        const key = `${GRANT}\n${SESSION}`;
        retargetCloudAgentLiveTrail(key, 'r1', [{ text: written('0123456789abcdef') }], [
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
        const texts = (cloudAgentTrail(key) || []).map(item => item.content || '');
        expect(texts.some(text => text.includes('fedcba9876543210') && text.includes('"added":2'))).toBe(true);
        expect(texts.some(text => text.includes('0123456789abcdef'))).toBe(false);
        expect(cloudAgentPageShots(key)).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
        retargetCloudAgentLiveTrail(key, 'r1', [{ text: written('0123456789abcdef') }], [
            { id: '0123456789abcdef', page: 'web/index.html' },
        ]);
        expect(cloudAgentPageShots(key)).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
        retargetCloudAgentLiveTrail(key, 'r2', [{ text: written('fedcba9876543210') }], [
            { id: 'aaaaaaaaaaaaaaaa', page: 'web/index.html' },
        ]);
        expect(cloudAgentPageShots(key)).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ]);
    });

    it('seals the open thought when the terminal response lands', () => {
        applyCloudAgentStream(nextFrame('round_started'));
        applyCloudAgentStream(nextFrame('thinking', { state: 'delta', text: '思考中' }));
        applyCloudAgentStream(nextFrame('response', { terminal: { text: '答案' } }));
        const trail = cloudAgentTrail(`${GRANT}\n${SESSION}`);
        expect(trail).not.toBeNull();
        expect(trail![0].kind).toBe('thinking');
    });
});

describe('cloudAgentSession task state cap', () => {
    beforeEach(() => {
        resetCloudAgentRounds();
        cursor = 0;
    });

    it('evicts the oldest rounds, workbenches, and workflows past 32 tasks', () => {
        const keyFor = (i: number) => `${GRANT}\ncloud-agent:${INSTANCE}:task-${i}`;
        for (let i = 0; i < 40; i += 1) {
            const sessionKey = `cloud-agent:${INSTANCE}:task-${i}`;
            applyCloudAgentStream(frame('round_started', {
                session_key: sessionKey,
                display_text: `〔云端〕任务 ${i}`,
                workbench: { step_statuses: [{ id: `step-${i}` }] },
                workflow: { id: `wf-${i}` },
            }, `r-${i}`));
            applyCloudAgentStream(frame('workbench_steps', {
                session_key: sessionKey,
                workbench: { step_statuses: [{ id: `step-${i}` }] },
            }, `r-${i}`));
            applyCloudAgentStream(frame('workflow_state', {
                session_key: sessionKey,
                workflow: { id: `wf-${i}` },
            }, `r-${i}`));
        }
        expect(cloudAgentRound(keyFor(0)).requestId).toBe('');
        expect(cloudAgentWorkbench(keyFor(0))).toBeNull();
        expect(cloudAgentWorkflow(keyFor(0))).toBeNull();
        expect(cloudAgentRound(keyFor(39)).requestId).toBe('r-39');
        expect(cloudAgentWorkbench(keyFor(39))).not.toBeNull();
        expect(cloudAgentWorkflow(keyFor(39))).not.toBeNull();
        expect(cloudAgentWorkbench(keyFor(39 - 31))).not.toBeNull();
        expect(cloudAgentWorkflow(keyFor(39 - 31))).not.toBeNull();
        expect(cloudAgentWorkbench(keyFor(39 - 32))).toBeNull();
        expect(cloudAgentWorkflow(keyFor(39 - 32))).toBeNull();
        expect(cloudAgentRound(keyFor(8)).requestId).toBe('r-8');
    });
});

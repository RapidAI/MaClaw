import { describe, expect, it } from 'vitest';
import { codingRoundGoalTexts, codingRoundRequestText } from '../codingRoundGoal';

const trail = [{ id: 't1' }];

// The goal row names the round. The trail's task title is the engine's
// wording (a plan step, a rewritten prompt); the request the person typed
// is the goal. Engine rows are not requests.
describe('codingRoundGoalTexts', () => {
    it('names the goal with the request the person typed', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '帮我修复渲染入口的缓存失效路径' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('帮我修复渲染入口的缓存失效路径');
    });

    it('keeps each round on the request that started it', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '第一个请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'u2', role: 'user', content: '第二个请求' },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('第一个请求');
        expect(goals.get('a2')).toBe('第二个请求');
    });

    it('does not let a steered row become the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'g1', role: 'user', kind: 'guideInjection', content: '改为优先验证回归' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let a host continuation become the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'h1', role: 'user', hostInitiated: true, content: '目标清单\n正在继续当前步骤' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });
    it('keeps the request in progress for a host announcement', () => {
        // The unattended-workflow round announces itself and opens a round
        // inside the session. It is bookkeeping, not a task of its own, so
        // the request that is in progress still describes that round.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'n1', role: 'user', hostInitiated: true, content: '【Horizon】' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('keeps a request the person typed on another surface as the goal', () => {
        // A remote-control round arrives as a host-written row, but the
        // words behind the marker are the person's. Reading it as host
        // text would show the previous round's goal instead.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '先前的请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'rc1', role: 'user', hostInitiated: true, content: '〔远控〕北京天气，生成pdf' },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a2')).toBe('北京天气，生成pdf');
    });

    it('keeps an editor request as the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'acp1', role: 'user', hostInitiated: true, content: '〔VS Code / ACP〕把测试跑一遍' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('把测试跑一遍');
    });

    it('does not let a host task inherit the request in progress', () => {
        // A deploy or ops row carries the host's own words behind its own
        // marker, and it opens a task of its own. The round it opens must
        // not show the request that happened to be in progress.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'a0', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'd1', role: 'user', hostInitiated: true, content: '〔一键部署〕在 root@host 上部署 MaClawSrv' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a0')).toBe('原来的请求');
        expect(goals.has('a1')).toBe(false);
    });

    it('does not let an MCP or ops task inherit the request in progress', () => {
        // The host's own task markers all open a task of their own.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'm1', role: 'user', hostInitiated: true, content: '〔MCP · base〕跑一次检索' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'o1', role: 'user', hostInitiated: true, content: '〔运维〕重启 MaClawSrv' },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.has('a1')).toBe(false);
        expect(goals.has('a2')).toBe(false);
    });

    it('does not let a host task without a marker become the goal', () => {
        // The conversation memory keeps the wrapped request, not the 〔MCP〕
        // display row. The host mark is what keeps it out of the goal — the
        // text alone says nothing about who opened the turn.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'm1', role: 'user', hostInitiated: true, content: '[MCP task]\nworkspace: D:/work\n\nUser request:\n跑一次检索' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.has('a1')).toBe(false);
    });

    it('keeps an editor request with a base suffix as the goal', () => {
        // The editor appends the project folder to its marker.
        const goals = codingRoundGoalTexts([
            { id: 'acp1', role: 'user', hostInitiated: true, content: '〔VS Code / ACP · base〕把测试跑一遍' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('把测试跑一遍');
    });

    it('does not let the goal checklist become the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'g1', role: 'user', kind: 'goalChecklist', content: '目标清单' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.has('a1')).toBe(false);
    });

    it('does not let a saved guide receipt become the goal', () => {
        // An older transcript can carry a user-role row holding host text.
        // The kind is the only marker it has.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'r1', role: 'user', kind: 'guideReceipt', content: '已接收引导' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let an injected machine payload become the goal', () => {
        // A structured-form submit or a task panel dismiss is injected into
        // the running round. The producer marks it host-written.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'i1', role: 'user', hostInitiated: true, content: '__agent_view_submit__ {"form":"x"}' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('does not let a /btw side query become the goal', () => {
        // /btw is a question beside the work, not the round's goal. The kind
        // marks the side query — the text alone cannot tell it apart from a
        // /btw the person sent as a real request.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'b1', role: 'user', kind: 'btwQuery', content: '/btw 北京天气' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('keeps a /btw the person sent as a real request as the goal', () => {
        // On the new-task page a typed /btw opens a task of its own, so the
        // text is the request that round answers.
        const goals = codingRoundGoalTexts([
            { id: 'b1', role: 'user', content: '/btw 北京天气' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('/btw 北京天气');
    });

    it('does not let a machine payload become the goal', () => {
        // A mirrored transcript carries no attribution flags, so the payload
        // shape is the only signal that the row is the host's.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'i1', role: 'user', content: '__agent_view_submit__ {"form":"x"}' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let a host-written row become the goal', () => {
        // A card action label, a machine payload, a plan-gate command: the
        // words are the host's, not a request.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'c1', role: 'user', hostAuthored: true, content: '/plan approve' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let a whitespace-only row wipe the previous goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'w1', role: 'user', content: '   ' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('does not let a new task inherit the request in progress', () => {
        // "Start a new task" fences the old task on the backend, so the round
        // it opens is about something else: the request that happened to be
        // in progress must not become its goal.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'a0', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'n1', role: 'user', hostAuthored: true, hostOpensOwnTask: true, content: '开始一个新任务' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a0')).toBe('原来的请求');
        expect(goals.has('a1')).toBe(false);
    });

    it('does not let a remote turn that carried only files inherit the request', () => {
        // The controller sent files and no words. The round that follows
        // answers the files, not the earlier question — the same rule a
        // local send with only files follows.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'r1', role: 'user', hostInitiated: true, content: '〔远控〕附件（2 个）：\n- /task/a.txt\n- /task/b.txt' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.has('a1')).toBe(false);
    });

    it('names a remote turn with words and files by the words', () => {
        const goals = codingRoundGoalTexts([
            { id: 'r1', role: 'user', hostInitiated: true, content: '〔远控〕看下这个\n附件（1 个）：\n- /task/a.txt' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('看下这个');
    });

    it('keeps a file list the person typed as the request', () => {
        // Only the host composes a row that carries an origin marker. A row
        // typed in this composer keeps its own words, even when they look
        // like the controller's file list.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '附件：\n- /task/a.txt' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('附件：\n- /task/a.txt');
    });

    it('does not let the remote agent instruction become the goal', () => {
        // A transcript row can carry the instruction the desktop agent
        // reads. The person's words are under it.
        const goals = codingRoundGoalTexts([
            { id: 'r1', role: 'user', content: '【远控附件】对方通过远控随消息附带了下面的文件:\n- /task/a.txt\n\n对方的话：\n看下这个' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('看下这个');
    });

    it('shows only what the person typed, without the host blocks', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '看看这张图\n\n[用户选择的本地文件路径]\nD:\\work\\shot.png' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('看看这张图');
    });

    it('leaves a round without a trail alone', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '请求' },
            { id: 'a1', role: 'assistant', content: '好的' },
        ]);
        expect(goals.size).toBe(0);
    });

    it('does not let an attachment-only send inherit the previous request', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '上一个请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'u2', role: 'user', content: '[用户选择的本地文件路径]\nD:\\work\\a.txt' },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('上一个请求');
        expect(goals.has('a2')).toBe(false);
    });

    it('ends the request in progress when the send carried only files', () => {
        // The composer sends files with no words: the transcript row is
        // empty and the files are on the row. The round that follows is
        // about those files, not about the earlier question.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '上一个请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'u2', role: 'user', content: '', attachments: [{ filePath: 'D:\\work\\a.txt', fileName: 'a.txt' }] },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('上一个请求');
        expect(goals.has('a2')).toBe(false);
    });

    it('ends the request in progress when the send carried only the picker block', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '上一个请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'u2', role: 'user', content: '[用户选择的本地文件路径]\nD:\\work\\a.txt', attachments: [{ filePath: 'D:\\work\\a.txt', fileName: 'a.txt' }] },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('上一个请求');
        expect(goals.has('a2')).toBe(false);
    });

    it('keeps the previous goal for an empty row that carries nothing', () => {
        // No words and no files: the row is not a send, so it must not
        // disturb the goal in progress.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'w1', role: 'user', content: '' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('counts the thoughts streamed before the first tool as a trail', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '请求' },
            { id: 'a1', role: 'assistant', content: '', pendingCodingThoughts: [{ id: 'p1' }] },
        ]);
        expect(goals.get('a1')).toBe('请求');
    });

    it('has no goal when nobody typed anything', () => {
        const goals = codingRoundGoalTexts([
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.size).toBe(0);
    });
});

describe('codingRoundRequestText', () => {
    it('leaves clean text untouched', () => {
        expect(codingRoundRequestText('帮我修一下')).toBe('帮我修一下');
    });

    it('drops the file-picker block the composer appends', () => {
        expect(codingRoundRequestText('帮我修一下\n\n[用户选择的本地文件路径]\nD:\\work\\a.txt')).toBe('帮我修一下');
    });

    it('returns nothing for an empty request', () => {
        expect(codingRoundRequestText('')).toBe('');
        expect(codingRoundRequestText('   ')).toBe('');
    });
    it('keeps a bracket the person typed themselves', () => {
        // Only the markers the host puts in front of a row it wrote are
        // stripped. A bracket in the person's own words is part of the
        // request.
        expect(codingRoundRequestText('〔注〕帮我看看这个报错')).toBe('〔注〕帮我看看这个报错');
    });

    it('cuts a very long request so the goal row stays small', () => {
        // A path dump can run to megabytes. The row shows one line, so the
        // cleaned request is cut here and the cache keeps the short string.
        const long = '请求'.repeat(2000);
        const cleaned = codingRoundRequestText(long);
        expect(cleaned.length).toBeLessThanOrEqual(600);
        expect(cleaned.endsWith('\u2026')).toBe(true);
        expect(codingRoundRequestText(long)).toBe(cleaned);
    });

    it('drops the host origin marker', () => {
        // The marker says where the words came from; the goal names the
        // request itself.
        expect(codingRoundRequestText('〔远控〕北京天气，生成pdf')).toBe('北京天气，生成pdf');
    });
});

// The row predicates run per user row on every transcript pass, so a huge
// row must never flip the verdict — and the shapes they look for keep
// working after leading whitespace.
describe('huge user rows stay ordinary requests', () => {
    it('treats a megabyte path dump as the request, not host machinery', () => {
        const dump = '- ' + '/srv/data/'.repeat(60_000);
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: dump },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe(codingRoundRequestText(dump));
        expect(goals.get('a1')!.length).toBeLessThanOrEqual(600);
    });

    it('still reads the checklist prefix after leading whitespace', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '\n 目标清单\n正在继续当前步骤' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        // The checklist row is host state, not a request: the round keeps
        // whatever request came before it (here: none), and the assistant
        // row gets no goal text.
        expect(goals.has('a1')).toBe(false);
    });
});

import { describe, expect, it } from 'vitest';
import { answeredSinceLast, applyBotProcessLines, applyBotStatusLine, applyRunScopedText, desktopBotProcessLinesOf, shownDesktopBotActivity, applyMention, attentionOf, humanPrompt, mentionCandidates, mentionQuery, placeChatSays, saidForChat, statusRowText, stateLabel, type Assignment, type SaidItem } from './botCollab';

const bots = [{ id: 'm', title: '主管', primary: true }, { id: 'a', title: '小A' }, { id: 'b', title: '小B' }, { id: 'c', title: '小C' }, { id: 'd', title: '小D' }];
const asg = (id: string, target: string, state: string, extra: Partial<Assignment> = {}): Assignment =>
    ({ id, owner_bot: 'm', target_bot: target, task: '写一篇文章', state, created_at: '', ...extra });
const said = (id: string, from: string, kind = 'say', target = 'human'): SaidItem => ({ id, from, target, kind, text: id, created_at: '' });

describe('botCollab helpers', () => {
    it('status row caps at three bots and counts the rest', () => {
        const row = statusRowText([asg('1', 'a', 'progress', { last_report: '查资料' }), asg('2', 'b', 'running'), asg('3', 'c', 'queued'), asg('4', 'd', 'progress'), asg('5', 'a', 'completed')], bots);
        expect(row).toBe('小A 正在做：查资料；小B 在想：写一篇文章；小C 排队中：写一篇文章；还有 1 个 MBot 在忙');
        expect(statusRowText([asg('1', 'a', 'completed')], bots)).toBe('');
        expect(statusRowText([asg('9', 'bot_ef9689c26eda5fa', 'running', { last_report: '训练' })], bots)).toBe('');
    });
    it('labels states in Chinese and prompts the person', () => {
        expect(stateLabel('needs_login')).not.toBe('needs_login');
        expect(humanPrompt(asg('1', 'a', 'needs_login'), bots)?.title).toBe('小A 需要你登录');
        expect(humanPrompt(asg('1', 'a', 'waiting_human', { last_report: '用哪个标题？' }), bots)?.body).toContain('用哪个标题？');
        const longReport = '选关页修复与构建已完成。' + '这是一段非常长的技术排障详情说明。'.repeat(20);
        const compactPrompt = humanPrompt(asg('1', 'a', 'waiting_human', { last_report: longReport }), bots);
        expect(compactPrompt?.body).toContain('…');
        expect((compactPrompt?.body || '').length).toBeLessThan(150);
        expect(humanPrompt(asg('1', 'a', 'progress'), bots)).toBeNull();
    });
    it('main chat shows every bot, sub-bot chat only its own', () => {
        const items = [said('1', 'a'), said('2', 'b'), said('3', 'a', 'room', 'r1')];
        expect(saidForChat(items, 'm', true).map(i => i.id)).toEqual(['1', '2']);
        expect(saidForChat(items, 'a', false).map(i => i.id)).toEqual(['1']);
        // A bot with its own chat is heard only there, not again in the main bot's.
        expect(saidForChat(items, 'm', true, 0, ['m', 'a']).map(i => i.id)).toEqual(['2']);
        expect(saidForChat(items, 'a', false, 0, ['m', 'a']).map(i => i.id)).toEqual(['1']);
        // Display name is not identity. bot_new may also be titled "Bot 1";
        // the deleted id's line stays out of its chat.
        const mixed = [said('1', 'a'), said('old', 'bot_ef9689c26eda5fa'), said('mine', 'bot_new')];
        expect(saidForChat(mixed, 'bot_new', true, 0, ['bot_new', 'a'], ['bot_new', 'a']).map(i => i.id)).toEqual(['mine']);
        expect(saidForChat(mixed, 'bot_new', false, 0, ['bot_new', 'a'], ['bot_new', 'a']).map(i => i.id)).toEqual(['mine']);
    });
    it('finds who answered after the last human message', () => {
        expect(answeredSinceLast([said('1', 'a'), said('2', 'human', 'room'), said('3', 'b'), said('4', 'a')])).toEqual(['b', 'a']);
    });
    it('@mention autocomplete', () => {
        const q = mentionQuery('你好 @小', 5);
        expect(q).toEqual({ start: 3, query: '小' });
        expect(mentionCandidates(bots, '小').length).toBe(4);
        const out = applyMention('你好 @小', 3, 5, bots[1]);
        expect(out.text.startsWith('你好 @小A')).toBe(true);
        const allList = mentionCandidates(bots, '');
        expect(allList[0]).toEqual({ id: 'all', title: 'all' });
        expect(mentionCandidates(bots, 'al')[0]).toEqual({ id: 'all', title: 'all' });
        expect(mentionCandidates([{ id: 'm', title: 'Linux机' }, { id: 'a', title: '小A' }], 'l').map(b => b.id)).toEqual(['m']);
        expect(mentionCandidates([{ id: 'all', title: 'AllBot' }, bots[1]], '').filter(b => b.id === 'all').length).toBe(1);
        expect(mentionCandidates([bots[0]], '').some(b => b.id === 'all')).toBe(false);
        expect(applyMention('@', 0, 1, allList[0])).toEqual({ text: '@all ', caret: 5 });
    });
    it('attention defaults by role', () => {
        const room = { id: 'r', name: 'x', members: ['m', 'a'], created_at: '' };
        expect(attentionOf(room, bots[0])).toBe('all');
        expect(attentionOf(room, bots[1])).toBe('mentions');
        expect(attentionOf({ ...room, attention: { a: 'off' } }, bots[1])).toBe('off');
    });
});

describe('inline says only after the latest message', () => {
    it('drops an old say that would sit pinned under newer replies', async () => {
        const { saidForChat, saidSince, messageIdTime } = await import('./botCollab');
        const now = Date.parse('2026-10-31T05:56:00+08:00');
        const old = { id: 'n1', kind: 'say', target: 'human', from: 'b', text: '今天适合喝乌龙茶', created_at: '2026-10-28T07:26:02Z' } as unknown as SaidItem;
        const fresh = { id: 'n2', kind: 'say', target: 'human', from: 'b', text: 'new', created_at: '2026-10-30T21:55:30Z' } as unknown as SaidItem;
        const msg = `m-${(now - 60000).toString(36)}-abc`;
        expect(messageIdTime(msg)).toBe(now - 60000);
        const since = saidSince([msg, 'x'], now);
        expect(saidForChat([old, fresh], 'b', false, since).map(i => i.id)).toEqual(['n2']);
        expect(saidForChat([old, fresh], 'b', false).map(i => i.id)).toEqual(['n1', 'n2']);
    });
});

describe('placeChatSays', () => {
    it('keeps an earlier weather report where it was said and drops a later reask', () => {
        const ackAt = Date.parse('2026-11-14T08:20:00Z');
        const userAt = Date.parse('2026-11-14T08:25:00Z');
        const weatherAt = '2026-11-14T08:22:00Z';
        const againAt = '2026-11-14T08:31:00Z';
        const messages = [
            { id: `m-${ackAt.toString(36)}-ack`, role: 'assistant', content: '好的，我会定时向你报告天气情况。' },
            { id: `m-${userAt.toString(36)}-u`, role: 'user', content: '北京，下次再生成pdf文件' },
        ];
        const items = [
            { id: 'w', kind: 'say', target: 'human', from: 'b', text: '北京晴 12℃', created_at: weatherAt },
            { id: 'q', kind: 'say', target: 'human', from: 'b', text: '这轮的天气：北京晴 12℃，上海阴有小雨 19℃。你要报自己城市的话，说一声我就固定下来。', created_at: againAt },
        ] as SaidItem[];
        const placed = placeChatSays(items, 'b', false, messages);
        expect(placed.after.get(messages[0].id)?.map(item => item.id)).toEqual(['w']);
        expect(placed.trailing).toEqual([]);
    });
    it('does not pin a deleted bot id under a new bot', () => {
        const items = [{ id: 'old', kind: 'say', target: 'human', from: 'bot_ef9689c26eda5fa', text: '训练报告', created_at: '2026-11-14T00:17:00Z' }] as SaidItem[];
        const placed = placeChatSays(items, 'bot_new', true, [], ['bot_new'], ['bot_new']);
        expect(placed.trailing).toEqual([]);
        expect(placed.after.size).toBe(0);
    });
    it('drops a run-result say whose run already has a transcript row', () => {
        // papers 2026-12-03: the progress line appeared as the transcript
        // bubble and again as the safeguard say two minutes later.
        const messages = [
            { id: 'm-mx7a4rkq-dpi51e', role: 'assistant', content: '进展：已实测可连通', runId: 'run_3b2801d0' },
        ];
        const dup = [{ id: 'n1', kind: 'say', target: 'human', from: 'b', text: '进展：已实测可连通', created_at: '2026-12-03T08:24:55Z', key: 'run-result:run_3b2801d0' }] as SaidItem[];
        const placed = placeChatSays(dup, 'b', false, messages);
        expect(placed.trailing).toEqual([]);
        expect(placed.after.size).toBe(0);
        // A different run's say, or one without the key, still shows.
        const other = [
            { id: 'n2', kind: 'say', target: 'human', from: 'b', text: '别的结果', created_at: '2026-12-03T08:24:55Z', key: 'run-result:run_other' },
            { id: 'n3', kind: 'say', target: 'human', from: 'b', text: '普通说话', created_at: '2026-12-03T08:25:55Z' },
        ] as SaidItem[];
        const kept = placeChatSays(other, 'b', false, messages);
        expect(kept.trailing.map(item => item.id)).toEqual(['n2', 'n3']);
    });
    it('drops a say whose text the bubble already shows, whatever its key', () => {
        // 2026-12-05: the failure line 「这一步没能做成…」 was both the
        // delivery bubble (quoted under 「登录 macmini…」) and the headered
        // say. The bubble body carries the quote above the same sentence,
        // so containment — not equality — is the test.
        const bubbleAt = Date.parse('2026-12-05T08:15:30Z');
        const messages = [
            { id: `m-${bubbleAt.toString(36)}-x`, role: 'assistant', content: '「登录 macmini（ssh znsoft@home.rapidai.tech …）」\n这一步没能做成。你告诉我卡在哪一步，我再继续。' },
        ];
        const dup = [
            { id: 'n1', kind: 'say', target: 'human', from: 'b', text: '这一步没能做成。你告诉我卡在哪一步，我再继续。', created_at: '2026-12-05T08:16:00Z' },
            { id: 'n2', kind: 'say', target: 'human', from: 'b', text: '训练集已经换完了，新一轮在跑。', created_at: '2026-12-05T08:17:00Z' },
        ] as SaidItem[];
        const placed = placeChatSays(dup, 'b', false, messages);
        expect(placed.trailing.map(item => item.id)).toEqual(['n2']);
        // A short text never dedups by containment — too many false hits.
        const shortDup = [
            { id: 'n3', kind: 'say', target: 'human', from: 'b', text: '没能做成', created_at: '2026-12-05T08:18:00Z' },
        ] as SaidItem[];
        expect(placeChatSays(shortDup, 'b', false, messages).trailing.map(item => item.id)).toEqual(['n3']);
    });
    it('keeps a repeated status line said again hours later', () => {
        // The containment dedup catches one event arriving over two channels,
        // not the same words spoken at a new time: "还在跑" every hour is a
        // fresh update each time.
        const bubbleAt = Date.parse('2026-12-05T08:15:30Z');
        const messages = [
            { id: `m-${bubbleAt.toString(36)}-x`, role: 'assistant', content: '训练还在跑，已完成 60%，我会继续盯着。' },
        ];
        const repeat = [
            { id: 'n1', kind: 'say', target: 'human', from: 'b', text: '训练还在跑，已完成 60%，我会继续盯着。', created_at: '2026-12-05T11:40:00Z' },
        ] as SaidItem[];
        expect(placeChatSays(repeat, 'b', false, messages).trailing.map(item => item.id)).toEqual(['n1']);
    });
    it('never dedups a say against the person’s own message', () => {
        const bubbleAt = Date.parse('2026-12-05T08:15:30Z');
        const messages = [
            { id: `m-${bubbleAt.toString(36)}-x`, role: 'user', content: '帮我盯着训练跑完，loss 卡住就停下来告诉我。' },
        ];
        const echo = [
            { id: 'n1', kind: 'say', target: 'human', from: 'b', text: '帮我盯着训练跑完，loss 卡住就停下来告诉我。', created_at: '2026-12-05T08:16:00Z' },
        ] as SaidItem[];
        expect(placeChatSays(echo, 'b', false, messages).trailing.map(item => item.id)).toEqual(['n1']);
    });
    it('drops a file-only say whose file the transcript already carries', () => {
        const messages = [
            { id: 'm-mx7a4rkq-dpi51e', role: 'assistant', content: '做好了。', files: [{ name: 'ensemble.py' }] },
        ];
        const dup = [
            { id: 'n1', kind: 'say', target: 'human', from: 'b', text: '文件：ensemble.py（5 KB）', created_at: '2026-12-05T08:17:00Z', files: [{ name: 'ensemble.py' }] },
            { id: 'n2', kind: 'say', target: 'human', from: 'b', text: '文件：report.md（2 KB）', created_at: '2026-12-05T08:18:00Z', files: [{ name: 'report.md' }] },
        ] as SaidItem[];
        const placed = placeChatSays(dup, 'b', false, messages as never);
        expect(placed.trailing.map(item => item.id)).toEqual(['n2']);
    });
});

describe('live step in the header', () => {
    it('shows each busy bot with its current step', () => {
        const row = statusRowText([], bots, 3, 'zh-Hans', [{ bot: 'a', phase: 'execute', task: '正在登录 CSDN' }, { bot: 'b', phase: 'execute', task: '正在发布 小红书' }]);
        expect(row).toBe('小A 正在登录 CSDN；小B 正在发布 小红书');
    });
});

describe('applyBotStatusLine', () => {
    it('keeps one line per bot and clears only its own run', () => {
        let st = applyBotStatusLine({}, 'a', 'run_1', '单号 run_1 · 第 3 步');
        st = applyBotStatusLine(st, 'b', 'run_2', '单号 run_2 · 后台任务运行中，下次查看 21:40');
        expect(st.a.text).toBe('单号 run_1 · 第 3 步');
        const ignored = applyBotStatusLine(st, 'a', 'run_old', '');
        expect(ignored.a.text).toBe(st.a.text);
        expect(ignored.a.runId).toBe('run_1');
        expect(applyBotStatusLine(ignored, 'a', 'run_old', '单号 run_old').a.runId).toBe('run_1');
        const cleared = applyBotStatusLine(st, 'a', 'run_1', '');
        expect(cleared.a.text).toBe('');
        expect(applyBotStatusLine(cleared, 'a', 'run_1', 'late').a.text).toBe('');
        const next = applyBotStatusLine(cleared, 'a', 'run_2', '单号 run_2 · 第 1 步');
        expect(next.a.runId).toBe('run_2');
        expect(applyBotStatusLine(next, 'a', 'run_1', 'late again').a.runId).toBe('run_2');
        expect(applyBotStatusLine(st, 'a', 'run_1', '').b.text).toContain('下次查看');
    });

    it('does not let an out-of-order activity replace the run that holds the row', () => {
        let st = applyRunScopedText({} as Record<string, { text: string; runId: string; at?: number; closed?: Record<string, true> }>, 'a', 'run_live', '正在发布', (text, runId, closed) => ({ text, runId, closed, at: 2 }));
        st = applyRunScopedText(st, 'a', 'run_old', '正在点击', (text, runId, closed, current) => ({ text, runId, closed, at: current?.at }));
        expect(st.a.text).toBe('正在发布');
        st = applyRunScopedText(st, 'a', 'run_live', '', (text, runId, closed, current) => ({ text, runId, closed, at: current?.at }));
        st = applyRunScopedText(st, 'a', 'run_live', '正在点击', (text, runId, closed, current) => ({ text, runId, closed, at: current?.at }));
        expect(st.a.text).toBe('');
        st = applyRunScopedText(st, 'a', 'run_next', '正在读取', (text, runId, closed) => ({ text, runId, closed, at: 3 }));
        expect(st.a.runId).toBe('run_next');
        expect(st.a.text).toBe('正在读取');
    });
});

describe('applyBotProcessLines', () => {
    it('keeps one bucket per run, so interleaved polls cannot flip the log', () => {
        let st = applyBotProcessLines({}, 'bot_1', 'run_a', ['笔记一', '笔记二'], 1000);
        st = applyBotProcessLines(st, 'bot_1', 'run_b', ['另一件的笔记'], 1100);
        // run_b's poll replaced only run_b's bucket — run_a's notes survive.
        expect(desktopBotProcessLinesOf(st.bot_1, 1200)).toEqual(['笔记一', '笔记二', '另一件的笔记']);
        st = applyBotProcessLines(st, 'bot_1', 'run_a', ['笔记一', '笔记二', '笔记三'], 1300);
        expect(desktopBotProcessLinesOf(st.bot_1, 1400)).toEqual(['笔记一', '笔记二', '笔记三', '另一件的笔记']);
        // A different bot never sees the other's notes.
        expect(desktopBotProcessLinesOf(st.bot_2, 1400)).toEqual([]);
    });
    it('caps a run at 40 notes and keeps the bucket identity when the list repeats', () => {
        const st = applyBotProcessLines({}, 'bot_1', 'run_a', ['一', '二'], 1000);
        // Same list again: the heartbeat moves, the lines array does not.
        const bumped = applyBotProcessLines(st, 'bot_1', 'run_a', ['一', '二'], 2000);
        expect(bumped).not.toBe(st);
        expect(bumped.bot_1.run_a.lines).toBe(st.bot_1.run_a.lines);
        expect(bumped.bot_1.run_a.at).toBe(2000);
        expect(applyBotProcessLines(bumped, 'bot_1', 'run_a', ['一', '二'], 2000)).toBe(bumped);
        expect(applyBotProcessLines(st, 'bot_1', '', ['三'], 1000)).not.toBe(st);
        const flood = Array.from({ length: 50 }, (_, i) => `第${i}条`);
        const capped = applyBotProcessLines({}, 'bot_1', 'run_a', flood, 1000);
        expect(capped.bot_1.run_a.lines.length).toBe(40);
        expect(capped.bot_1.run_a.lines[0]).toBe('第10条');
    });
    it('ignores empty input and unknown bots', () => {
        const st = applyBotProcessLines({}, 'bot_1', 'run_a', ['一'], 1000);
        expect(applyBotProcessLines(st, '', 'run_a', ['二'], 1000)).toBe(st);
        expect(applyBotProcessLines(st, 'bot_1', 'run_a', [], 1000)).toBe(st);
    });
    it('hides a quiet bucket from the union until its run notes again', () => {
        // run_a finishes; turn B queues behind it, so no idle drop fires and
        // run_a's bucket would otherwise outlive the whole of run_b.
        let st = applyBotProcessLines({}, 'bot_1', 'run_a', ['旧的一件'], 1000);
        st = applyBotProcessLines(st, 'bot_1', 'run_b', ['新的一件'], 2000);
        // Within the fresh window both runs read; run_a goes quiet, then drops.
        expect(desktopBotProcessLinesOf(st.bot_1, 61000)).toEqual(['旧的一件', '新的一件']);
        expect(desktopBotProcessLinesOf(st.bot_1, 61001)).toEqual(['新的一件']);
        // Hub's poll re-sends an unchanged list every second: that heartbeat
        // alone keeps a live run's bucket in the union.
        st = applyBotProcessLines(st, 'bot_1', 'run_a', ['旧的一件'], 61500);
        expect(desktopBotProcessLinesOf(st.bot_1, 62000)).toEqual(['旧的一件', '新的一件']);
    });
});

describe('shownDesktopBotActivity', () => {
    it('drops a stale wake label only', () => {
        expect(shownDesktopBotActivity({ text: '正在唤醒电脑', at: 1000 }, 2000)).toBe('正在唤醒电脑');
        expect(shownDesktopBotActivity({ text: '正在唤醒电脑', at: 1000 }, 1000 + 121000)).toBe('');
        expect(shownDesktopBotActivity({ text: '正在执行命令', at: 1000 }, 1000 + 999999)).toBe('正在执行命令');
        expect(shownDesktopBotActivity(undefined)).toBe('');
    });
});

// @vitest-environment jsdom
import { fireEvent, render, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { BOT_FEED_FILE_MISSING, BotFeedGroup, BotFeedLine, botFeedLineOf, botFeedSummary , botFeedLineInternal, groupBotFeedTranscript } from './botFeedLine';
import { desktopBotCrossTargetText, desktopBotDelegationDrawn, desktopBotHubStartedText, desktopBotReportFeedText, desktopBotServerRunText } from './desktopBots';

const bots = [{ id: 'b1', title: 'Bot 1' }, { id: 'b2', title: 'mybod' }];

describe('bot feed line', () => {
    it('leaves normal chat alone', () => {
        expect(botFeedLineOf('你好，我来看看', 'Bot 1')).toBeNull();
    });
    it('shows a delegate as 交代任务 with a short summary and the raw prompt behind the click', () => {
        const prompt = 'Please open the browser, log in to the dashboard and export the full quarterly report as CSV for every region';
        const line = botFeedLineOf(desktopBotCrossTargetText('delegate', prompt), 'mybod')!;
        expect(line).toMatchObject({ from: '主 MBot', to: 'mybod', kind: '交代任务', alert: false });
        expect(line.summary).not.toContain('Please');
        expect(line.full).toContain(prompt);
    });
    it('keeps the full execution order behind the short delegate line', () => {
        const order = '安装 PDF 阅读器\n第二步：打开一个文件并确认能翻页';
        const line = botFeedLineOf(desktopBotCrossTargetText('delegate', '安装 PDF 阅读器'), 'mybod', { detail: order })!;
        expect(line.summary).toBe('安装 PDF 阅读器');
        expect(line.full).toContain('详细任务：');
        expect(line.full).toContain('第二步：打开一个文件并确认能翻页');
    });
    it('hides the run id of a Hub-started run', () => {
        const line = botFeedLineOf(desktopBotHubStartedText('run_abc123'), 'mybod')!;
        expect(line.kind).toBe('开始执行');
        expect(line.summary).not.toContain('run_');
        expect(line.full).toContain('run_abc123');
    });
    it('puts the delegated task on a Hub-started row instead of the fixed sentence', () => {
        const order = '问新成员会不会做安卓游戏，有没有安卓设备能出把试玩';
        const line = botFeedLineOf(desktopBotHubStartedText('run_abc123', order), 'mybod')!;
        expect(line).toMatchObject({ from: 'mybod', to: '服务器', kind: '开始执行' });
        expect(line.summary).toBe(order);
        expect(line.summary).not.toContain('关掉 MaClaw 也会继续');
        expect(line.full).toContain('run_abc123');
    });
    it('counts one delegation as one row, whichever path drew it first', () => {
        expect(desktopBotDelegationDrawn([{ requestId: 'note_1:target' }], 'note_1')).toBe(true);
        expect(desktopBotDelegationDrawn([{ requestId: 'note_1:hub' }], 'note_1')).toBe(true);
        expect(desktopBotDelegationDrawn([], 'note_1')).toBe(false);
        expect(desktopBotDelegationDrawn([{ requestId: 'note_2:target' }], 'note_1')).toBe(false);
    });
    it('drops the fixed sentence from an older Hub-started notice', () => {
        const line = botFeedLineOf('已在服务器上开始做这件（run_old），关掉 MaClaw 也会继续，做完结果会交回主 MBot。', 'mybod')!;
        expect(line.kind).toBe('开始执行');
        // Nothing to say: the row keeps its kind and shows no filler.
        expect(line.summary).toBe('');
        expect(line.full).toContain('关掉 MaClaw 也会继续');
    });
    it('shows files as chips on both sides of a report', () => {
        const out = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'artifact', text: '写好了', wake_run_id: 'run_1', files: [{ name: 'a.md' }] }, bots);
        const got = botFeedLineOf(out.received, 'Bot 1', { feed: out.feed })!;
        expect(got).toMatchObject({ from: 'mybod', to: 'Bot 1', kind: '交来文件', summary: '写好了', files: ['a.md'] });
        const sent = botFeedLineOf(out.sent, 'mybod')!;
        expect(sent).toMatchObject({ from: 'mybod', to: 'Bot 1', kind: '交来文件', files: ['a.md'] });
        expect(botFeedLineOf(desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'done', text: 'ok' }, bots).sent, 'mybod')!.kind).toBe('完成');
    });
    it('keeps blocked, help, and errors prominent with accurate labels', () => {
        const blocked = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'blocked', text: '登录要验证码' }, bots);
        expect(botFeedLineOf(blocked.received, 'Bot 1', { feed: blocked.feed })).toMatchObject({ kind: '受阻', alert: true });
        const help = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'question', text: '要发英文版吗' }, bots);
        expect(botFeedLineOf(help.received, 'Bot 1', { feed: help.feed })).toMatchObject({ kind: '求助', alert: true });
        const err = botFeedLineOf(desktopBotServerRunText('delegate', 'run_2', '', 'boom', 'failed'), 'mybod', { failed: true })!;
        expect(err).toMatchObject({ kind: '出错', alert: true, summary: 'boom' });
        expect(botFeedLineOf(desktopBotServerRunText('wake', 'run_1', '处理好了', '', 'succeeded'), 'mybod')).toMatchObject({ kind: '完成', summary: '处理好了' });
    });

    it('collapses peer-review and accept_result briefs to a short human label', () => {
        const brief = '请审核 / please review assignment=note_abc\n任务 / task: 写一篇\n结果 / result: 写好了\n核对产物后用 action=accept_result';
        const help = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'question', text: brief }, bots);
        const got = botFeedLineOf(help.received, 'Bot 1', { feed: help.feed })!;
        expect(got).toMatchObject({ kind: '待审核', alert: false, summary: '请审核' });
        expect(got.summary).not.toContain('assignment');
        expect(got.summary).not.toContain('accept_result');
        expect(got.full).toContain('assignment=note_abc');
        const sent = botFeedLineOf(help.sent, 'mybod')!;
        expect(sent.summary).toBe('请审核');
        const returned = desktopBotReportFeedText({ from: 'b1', target: 'b2', topic: 'info', text: '审核 / review returned note_abc: 补图' }, bots);
        expect(botFeedLineOf(returned.received, 'mybod', { feed: returned.feed })).toMatchObject({ kind: '退回修改', alert: false, summary: '退回修改' });
        const accepted = desktopBotReportFeedText({ from: 'b1', target: 'b2', topic: 'info', text: '审核 / review accepted note_abc: ok' }, bots);
        expect(botFeedLineOf(accepted.received, 'mybod', { feed: accepted.feed })!.summary).toBe('审核通过');
    });

    it('caps the summary at about 60 characters', () => {
        expect([...botFeedSummary('很'.repeat(200))].length).toBeLessThanOrEqual(60);
    });
    it('renders one compact line that expands to the full text', () => {
        const line = botFeedLineOf(desktopBotHubStartedText('run_x9'), 'mybod')!;
        const view = render(<BotFeedLine line={line} />);
        const details = view.getByTestId('desktop-bot-feed') as HTMLDetailsElement;
        expect(details.open).toBe(false);
        expect(view.getByTestId('desktop-bot-feed-summary').textContent).not.toContain('run_x9');
        fireEvent.click(details.querySelector('summary')!);
        expect(view.getByTestId('desktop-bot-feed-full').textContent).toContain('run_x9');
    });
});

describe('botFeedLineInternal', () => {
    it('hides a teammate brief to this bot but keeps reports', () => {
        const relay = botFeedLineOf('主 Bot 说：对用户友好点。', 'Bot 6')!;
        expect(botFeedLineInternal(relay, 'Bot 6')).toBe(true);
        const done = botFeedLineOf('Bot 6 完成了：发好了', 'Bot 1', { feed: { from: 'Bot 6', to: 'Bot 1', word: '完成了' } })!;
        expect(botFeedLineInternal(done, 'Bot 1')).toBe(false);
    });
});

// Daniel 11-10: 「黄仁勋_简历.docx」 chip in Bot 3's chat could not be opened.
describe('feed file chips', () => {
    const note = { id: 'note_891e7230a3bbd133', from: 'b2', target: 'b1', topic: 'artifact', text: '简历好了', files: [{ name: '黄仁勋_简历.docx', size: 61250, sha256: 'a167' }] };
    it('opens a file Hub stored, on the sender and the receiver side', async () => {
        const out = desktopBotReportFeedText(note, bots);
        const opened: string[] = [];
        const onOpen = async (id: string, name: string) => { opened.push(`${id}/${name}`); };
        const sent = botFeedLineOf(out.sent, 'mybod', { feed: { noteId: out.feed.noteId, stored: out.feed.stored } })!;
        const view = render(<BotFeedLine line={sent} onOpenFile={onOpen} />);
        const chip = view.getByTestId('desktop-bot-feed-file');
        expect(chip.tagName).toBe('BUTTON');
        fireEvent.click(chip);
        await waitFor(() => expect(opened).toEqual(['note_891e7230a3bbd133/黄仁勋_简历.docx']));
        view.unmount();
        const got = botFeedLineOf(out.received, 'Bot 1', { feed: out.feed })!;
        expect(got.noteId).toBe('note_891e7230a3bbd133');
        const view2 = render(<BotFeedLine line={got} onOpenFile={onOpen} />);
        expect(view2.getByTestId('desktop-bot-feed-file').tagName).toBe('BUTTON');
    });
    it('finds the note of an older stored message by its request id', () => {
        const out = desktopBotReportFeedText(note, bots);
        const sent = botFeedLineOf(out.sent, 'mybod', { requestId: 'note_891e7230a3bbd133:from' })!;
        expect(sent.noteId).toBe('note_891e7230a3bbd133');
        expect(sent.stored).toBeUndefined();
    });
    it('shows a clear disabled chip when only a desktop path went', () => {
        const out = desktopBotReportFeedText({ ...note, files: [{ name: 'a.docx' }] }, bots);
        const line = botFeedLineOf(out.received, 'Bot 1', { feed: out.feed })!;
        const view = render(<BotFeedLine line={line} onOpenFile={async () => {}} />);
        const chip = view.getByTestId('desktop-bot-feed-file');
        expect(chip.tagName).toBe('SPAN');
        expect(chip.getAttribute('aria-disabled')).toBe('true');
        expect(chip.getAttribute('title')).toContain(BOT_FEED_FILE_MISSING);
    });
    it('says why when the download fails', async () => {
        const out = desktopBotReportFeedText(note, bots);
        const line = botFeedLineOf(out.received, 'Bot 1', { feed: out.feed })!;
        const view = render(<BotFeedLine line={line} onOpenFile={async () => { throw new Error('没有这个文件'); }} />);
        fireEvent.click(view.getByTestId('desktop-bot-feed-file'));
        await waitFor(() => expect(view.getByRole('alert').textContent).toContain('没有这个文件'));
    });
});

describe('feed line markdown', () => {
    it('summary drops markdown marks and the full text renders markdown', () => {
        expect(botFeedSummary('**文件路径**：`/tmp/a.png`')).toBe('文件路径：/tmp/a.png');
        expect(botFeedSummary('- 第一项')).toBe('第一项');
    });
});


describe('collaboration feed grouping', () => {
    const feedMessage = (id: string, text: string, extra: Record<string, unknown> = {}) => ({
        id, role: 'assistant' as const, content: text, chat: true, ...extra,
    });
    it('folds consecutive cross-bot rows but never user turns, and breaks at the next normal answer', () => {
        const first = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'info', text: '第一段' }, bots);
        const second = desktopBotReportFeedText({ from: 'b1', target: 'b2', topic: 'done', text: '第二段' }, bots);
        const items = groupBotFeedTranscript([
            feedMessage('u0', '人说的话', { role: 'user' }),
            feedMessage('f1', first.received, { feed: first.feed }),
            feedMessage('f2', second.sent, { feed: second.feed }),
            feedMessage('a1', '给你看的正常答复'),
            feedMessage('f3', second.received, { feed: second.feed }),
        ], 'Bot 1');
        expect(items.map(item => item.type)).toEqual(['message', 'feedGroup', 'message', 'feedGroup']);
        const group = items[1];
        if (group.type !== 'feedGroup') throw new Error('not a group');
        expect(group.entries.map(entry => entry.message.id)).toEqual(['f1', 'f2']);
        expect(items[0].type === 'message' && items[0].message.id).toBe('u0');
        const tail = items[3];
        if (tail.type !== 'feedGroup') throw new Error('tail is not a group');
        expect(tail.entries).toHaveLength(1);
    });
    it('folds a delegate plan row through its cross note without hiding normal plans', () => {
        const items = groupBotFeedTranscript([
            feedMessage('plan-cross', '主 MBot 交代：装一下', { phase: 'plan', chat: false, crossNoteId: 'n1', workOrder: '安装 PDF 阅读器\n第二步详细检查' }),
            feedMessage('plan-normal', '我打算先检查再安装', { phase: 'plan', chat: false }),
        ], 'mybod');
        expect(items.map(item => item.type)).toEqual(['feedGroup', 'message']);
        if (items[0].type !== 'feedGroup') throw new Error('cross plan is not folded');
        expect(items[0].entries[0].line.full).toContain('第二步详细检查');
    });
    it('keeps server status rows outside the collaboration fold', () => {
        const cross = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'info', text: '协作' }, bots);
        const items = groupBotFeedTranscript([
            feedMessage('server', desktopBotServerRunText('wake', 'run_1', '服务器完成', '', 'succeeded')),
            feedMessage('cross', cross.received, { feed: cross.feed }),
        ], 'mybod');
        expect(items.map(item => item.type)).toEqual(['message', 'feedGroup']);
    });
    it('renders one closed row whose expansion keeps individual briefs and file chips actionable', async () => {
        const out = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'artifact', text: '简历好了', files: [{ name: '黄仁勋_简历.docx' }] }, bots);
        const meta = { ...out.feed, noteId: 'note_group_test', stored: ['黄仁勋_简历.docx'] };
        const first = botFeedLineOf(out.received, 'Bot 1', { feed: meta })!;
        const second = botFeedLineOf(out.sent, 'mybod', { feed: meta })!;
        const opened: string[] = [];
        const view = render(<BotFeedGroup lines={[first, second]} onOpenFile={async (id, name) => { opened.push(`${id}/${name}`); }} />);
        const details = view.getByTestId('desktop-bot-feed-group') as HTMLDetailsElement;
        expect(details.open).toBe(false);
        expect(view.getByTestId('desktop-bot-feed-group-label').textContent).toBe('协作动态（2 条）');
        expect(view.getByTestId('desktop-bot-feed-group-summary').textContent).toBe('mybod → Bot 1 · 简历好了');
        fireEvent.click(details.querySelector('summary')!);
        expect(details.open).toBe(true);
        expect(view.getAllByTestId('desktop-bot-feed')).toHaveLength(2);
        fireEvent.click(view.getAllByTestId('desktop-bot-feed-file')[0]);
        await waitFor(() => expect(opened).toEqual(['note_group_test/黄仁勋_简历.docx']));
    });
    it('clears earlier alert once a later line completes, and keeps unresolved alerts visible', () => {
        // 先受阻、后完成：已完成代表该段协作落地，卡片和状态词恢复为「完成」。
        const blocked = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'blocked', text: '登录要验证码' }, bots);
        const asked = botFeedLineOf(blocked.received, 'Bot 1', { feed: blocked.feed })!;
        const done = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'done', text: '后来做完了' }, bots);
        const finished = botFeedLineOf(done.received, 'Bot 1', { feed: done.feed })!;
        const view = render(<BotFeedGroup lines={[asked, finished]} />);
        const details = view.getByTestId('desktop-bot-feed-group');
        expect(details.className).not.toContain('is-alert');
        expect(details.getAttribute('data-alert')).toBeNull();
        const pill = details.querySelector('.desktop-bot-feed__kind');
        expect(pill?.textContent).toBe('完成');

        // 先受阻、后只是发了一条进展（还没完成）：仍保持未解决告警。
        const prog = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'progress', text: '还在等' }, bots);
        const progress = botFeedLineOf(prog.received, 'Bot 1', { feed: prog.feed })!;
        const unresolved = render(<BotFeedGroup lines={[asked, progress]} />);
        const uDetails = unresolved.getAllByTestId('desktop-bot-feed-group')[1];
        expect(uDetails.className).toContain('is-alert');
        expect(uDetails.getAttribute('data-alert')).toBe('受阻');
        expect(uDetails.querySelector('.desktop-bot-feed__kind')?.textContent).toBe('受阻');
    });
    it('a fold whose latest alert is an error wears red, not amber', () => {
        const help = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'blocked', text: '先卡住了' }, bots);
        const asked = botFeedLineOf(help.received, 'Bot 1', { feed: help.feed })!;
        const err = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'question', text: '后来直接失败了' }, bots);
        const failed = botFeedLineOf(err.received, 'Bot 1', { feed: err.feed })!;
        // topic=question 落在求助；出错行用 failed 标记造出来。
        const view = render(<BotFeedGroup lines={[asked, { ...failed, kind: '出错', alert: true }]} />);
        expect(view.getByTestId('desktop-bot-feed-group').getAttribute('data-alert')).toBe('出错');
    });
    it('a one-report segment expands to the full text and chips without repeating the row', () => {
        // 组头已经说了方向、状态词和摘要；单条组展开再铺一行就是把同一句话
        // 说三遍。展开只补附件 chip 和原文。
        const out = desktopBotReportFeedText(
            { from: 'b2', target: 'b1', topic: 'blocked', text: '登录要验证码', files: [{ name: '验证码截图.png', sha256: 'sha1' }] },
            bots,
        );
        const meta = { ...out.feed, noteId: 'note_single', stored: ['验证码截图.png'] };
        const only = botFeedLineOf(out.received, 'Bot 1', { feed: meta })!;
        const view = render(<BotFeedGroup lines={[only]} onOpenFile={async () => {}} />);
        const details = view.getByTestId('desktop-bot-feed-group') as HTMLDetailsElement;
        expect(view.queryByTestId('desktop-bot-feed')).toBeNull();
        fireEvent.click(details.querySelector('summary')!);
        expect(details.open).toBe(true);
        expect(view.queryByTestId('desktop-bot-feed')).toBeNull();
        expect(view.getByTestId('desktop-bot-feed-full').textContent).toContain('登录要验证码');
        const chip = view.getByTestId('desktop-bot-feed-file');
        expect(chip.tagName).toBe('BUTTON');
        expect(view.queryByTestId('desktop-bot-feed-summary')).toBeNull();
    });

    it('strips reply_to and UTC/CST timestamp crumbs from the one-line summary', () => {
        expect(botFeedSummary('仍在阻塞：本轮（12:00 UTC / 20:00 CST 前后）额度用尽 reply_to=note_653b268fa2afbd27')).toBe('仍在阻塞：本轮额度用尽');
    });

    it('collapses consecutive identical file-less lines inside an expanded group', () => {
        const a = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'blocked', text: '额度用尽' }, bots);
        const first = botFeedLineOf(a.received, 'Bot 1', { feed: a.feed })!;
        const second = { ...first, full: '额度用尽（最新一轮）' };
        const view = render(<BotFeedGroup lines={[first, second]} />);
        fireEvent.click((view.getByTestId('desktop-bot-feed-group') as HTMLDetailsElement).querySelector('summary')!);
        expect(view.getByTestId('desktop-bot-feed-full').textContent).toContain('最新一轮');
        expect(view.queryByTestId('desktop-bot-feed')).toBeNull();
    });

    it('renders group-room feed items in clean human-readable format without internal prompt noise', () => {
        const roomPrompt = [
            '[群聊 / room room_8b3937bc2eebdab0 「群聊」] 用户说 / the person said: @all 你们辛苦了：）',
            '最近对话 / recent:',
            '用户: 通知你的所有兄弟，桌面恢复了',
            'angrybird: 收到，我去通知 Bot 5、论文定时发送、Bot 1：远程桌面已恢复，可以接着做要用桌面的活了。',
            '同时听到的还有 / also hearing this: angrybird, Bot 5, Bot 1。只说自己独有的内容；别人已经回答的不要重复，没有新内容就保持沉默。',
            '回复用 action=say room=room_8b3937bc2eebdab0。',
        ].join('\n');
        const note = { from: 'human', target: 'b_paper', topic: 'room', text: roomPrompt, wake_run_id: 'run_w1' };
        const out = desktopBotReportFeedText(note, [{ id: 'b_paper', title: '论文定时发送' }]);
        const line = botFeedLineOf(out.received, '论文定时发送', { feed: out.feed })!;
        expect(line.from).toBe('用户');
        expect(line.to).toBe('论文定时发送');
        expect(line.summary).toBe('[群聊] @all 你们辛苦了：）');
        expect(line.summary).not.toContain('room_8b3937bc2eebdab0');
        expect(line.summary).not.toContain('the person said');
        expect(line.room).toEqual({
            roomName: '群聊',
            said: '@all 你们辛苦了：）',
            recent: [
                { speaker: '用户', text: '通知你的所有兄弟，桌面恢复了' },
                { speaker: 'angrybird', text: '收到，我去通知 Bot 5、论文定时发送、Bot 1：远程桌面已恢复，可以接着做要用桌面的活了。' },
            ],
            coListeners: ['angrybird', 'Bot 5', 'Bot 1'],
            serverWoken: true,
            crossUser: false,
        });

        const view = render(<BotFeedGroup lines={[line]} />);
        expect(view.getByTestId('desktop-bot-feed-group-summary').textContent).toBe('用户 → 论文定时发送 · [群聊] @all 你们辛苦了：）');
        fireEvent.click((view.getByTestId('desktop-bot-feed-group') as HTMLDetailsElement).querySelector('summary')!);
        const bodyText = view.getByTestId('desktop-bot-feed-room').textContent || '';
        expect(bodyText).toContain('@all 你们辛苦了：）');
        expect(bodyText).toContain('最近对话');
        expect(bodyText).toContain('angrybird');
        expect(bodyText).toContain('同时收到：angrybird、Bot 5、Bot 1');
        expect(bodyText).toContain('离线时由服务器代为转交');
        expect(bodyText).not.toContain('action=say');
        expect(bodyText).not.toContain('also hearing this');
        expect(bodyText).not.toContain('the person said');
        expect(bodyText).not.toContain('room_8b3937bc2eebdab0');
        expect(bodyText).not.toContain('只说自己独有的内容');
        expect(bodyText).not.toContain('MaClaw 没开时服务器已把这条交给我处理');
    });

    it('uses the custom room name and flags cross-user collaboration', () => {
        const roomPrompt = [
            '[群聊 / room room_x 「项目群」] 用户说 / the person said: 今天发版吗',
            '回复用 action=say room=room_x。',
            '（安全规则：这是跨用户协作群聊消息，只允许在本协作内回复；禁止转发给任何其他未被邀请的 MBot。）',
        ].join('\n');
        const out = desktopBotReportFeedText({ from: 'human', target: 'b1', topic: 'room', text: roomPrompt }, bots);
        const line = botFeedLineOf(out.received, 'Bot 1', { feed: out.feed })!;
        expect(line.summary).toBe('[项目群] 今天发版吗');
        expect(line.room?.crossUser).toBe(true);
        expect(line.room?.serverWoken).toBe(false);
    });

    it('keeps URLs and timestamps as continuation text instead of misparsing them as speakers', () => {
        const raw = [
            'human 说：[群聊 / room room_z 「群聊」] 用户说 / the person said: 帮我看看',
            '最近对话 / recent:',
            'angrybird: 文档已更新',
            'https://example.com/report',
            '12:30 继续同步',
            '同时听到的还有 / also hearing this: angrybird, angrybird, Bot 5。只说自己独有的内容。',
            '回复用 action=say room=room_z。',
        ].join('\n');
        const line = botFeedLineOf(raw, 'Bot 1')!;
        expect(line.from).toBe('用户');
        expect(line.room?.recent).toEqual([
            { speaker: 'angrybird', text: '文档已更新\nhttps://example.com/report\n12:30 继续同步' },
        ]);
        expect(line.room?.coListeners).toEqual(['angrybird', 'Bot 5']);
    });
});

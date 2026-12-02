// @vitest-environment jsdom
import { fireEvent, render, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { BOT_FEED_FILE_MISSING, BotFeedLine, botFeedLineOf, botFeedSummary , botFeedLineInternal } from './botFeedLine';
import { desktopBotCrossTargetText, desktopBotHubStartedText, desktopBotReportFeedText, desktopBotServerRunText } from './desktopBots';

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
    it('hides the run id of a Hub-started run', () => {
        const line = botFeedLineOf(desktopBotHubStartedText('run_abc123'), 'mybod')!;
        expect(line.kind).toBe('开始执行');
        expect(line.summary).not.toContain('run_');
        expect(line.full).toContain('run_abc123');
    });
    it('shows files as chips on both sides of a report', () => {
        const out = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'artifact', text: '写好了', wake_run_id: 'run_1', files: [{ name: 'a.md' }] }, bots);
        const got = botFeedLineOf(out.received, 'Bot 1', { feed: out.feed })!;
        expect(got).toMatchObject({ from: 'mybod', to: 'Bot 1', kind: '交来文件', summary: '写好了', files: ['a.md'] });
        const sent = botFeedLineOf(out.sent, 'mybod')!;
        expect(sent).toMatchObject({ from: 'mybod', to: 'Bot 1', kind: '交来文件', files: ['a.md'] });
        expect(botFeedLineOf(desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'done', text: 'ok' }, bots).sent, 'mybod')!.kind).toBe('完成');
    });
    it('keeps help and errors prominent', () => {
        const help = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'blocked', text: '登录要验证码' }, bots);
        expect(botFeedLineOf(help.received, 'Bot 1', { feed: help.feed })).toMatchObject({ kind: '求助', alert: true });
        const err = botFeedLineOf(desktopBotServerRunText('delegate', 'run_2', '', 'boom', 'failed'), 'mybod', { failed: true })!;
        expect(err).toMatchObject({ kind: '出错', alert: true, summary: 'boom' });
        expect(botFeedLineOf(desktopBotServerRunText('wake', 'run_1', '处理好了', '', 'succeeded'), 'mybod')).toMatchObject({ kind: '完成', summary: '处理好了' });
    });

    it('collapses peer-review and accept_result briefs to a short human label', () => {
        const brief = '请审核 / please review assignment=note_abc\n任务 / task: 写一篇\n结果 / result: 写好了\n核对产物后用 action=accept_result';
        const help = desktopBotReportFeedText({ from: 'b2', target: 'b1', topic: 'question', text: brief }, bots);
        const got = botFeedLineOf(help.received, 'Bot 1', { feed: help.feed })!;
        expect(got).toMatchObject({ kind: '求助', alert: true, summary: '请审核' });
        expect(got.summary).not.toContain('assignment');
        expect(got.summary).not.toContain('accept_result');
        expect(got.full).toContain('assignment=note_abc');
        const sent = botFeedLineOf(help.sent, 'mybod')!;
        expect(sent.summary).toBe('请审核');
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

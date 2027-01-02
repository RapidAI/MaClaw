import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { BotCollabStatus } from './BotCollabStatus';
import { BotSaidInline, DesktopBotProcessChip, DesktopBotProcessNote, saidFileIsImage, saidPictureSource } from './BotSaidInline';

const bots = [{ id: 'm', title: '主管', primary: true }, { id: 'a', title: '小A' }];

describe('BotCollabStatus', () => {
    it('shows the status row, prompts and review results', () => {
        render(<BotCollabStatus bots={bots} assignments={[
            { id: '1', owner_bot: 'm', target_bot: 'a', task: '发帖', state: 'progress', last_report: '写草稿', created_at: '' },
            { id: '2', owner_bot: 'm', target_bot: 'a', task: '登录', state: 'needs_login', created_at: '' },
            { id: '3', owner_bot: 'm', target_bot: 'a', task: '改稿', state: 'completed', review: 'returned', review_note: '标题太长', reviewer: 'm', created_at: '' },
        ]} />);
        expect(screen.getByTestId('bot-collab-row').textContent).toContain('小A 正在做：写草稿');
        expect(screen.queryByTestId('bot-collab-prompt-needs_login')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-collab-row'));
        expect(screen.getByTestId('bot-collab-review-3').textContent).toBe('已退回：标题太长');
    });
    it('counts a bot busy on its own run, not only assignments', () => {
        render(<BotCollabStatus bots={bots} assignments={[
            { id: '3', owner_bot: 'm', target_bot: 'a', task: '改稿', state: 'completed', created_at: '' },
        ]} busy={[{ bot: 'm', phase: 'execute' }]} />);
        expect(screen.getByTestId('bot-collab-row').textContent).toContain('主管 正在做');
        expect(screen.getByTestId('bot-collab-row').textContent).not.toContain('没有机器人在忙');
    });
    it('renders nothing with no assignments', () => {
        const { container } = render(<BotCollabStatus bots={bots} assignments={[]} />);
        expect(container.innerHTML).toBe('');
    });
});

describe('BotSaidInline', () => {
    it('shows speaker name with each message', () => {
        render(<BotSaidInline bots={bots} lookOf={() => ({ color: '#888', shape: 'circle' } as never)} items={[{ id: 's1', from: 'a', target: 'human', kind: 'say', text: '做完了', created_at: '' }]} />);
        const el = screen.getByTestId('bot-said-s1');
        expect(el.textContent).toContain('小A');
        expect(el.textContent).toContain('做完了');
    });

    it('renders GitHub device authorization card for out-of-band said messages', () => {
        render(<BotSaidInline
            bots={bots}
            lookOf={() => ({ color: '#888', shape: 'circle' } as never)}
            items={[{ id: 'auth1', from: 'a', target: 'human', kind: 'say', message_kind: 'needs_user', text: 'GitHub 那边还差你点一下：打开 github.com/login/device，输入 A32E-19D0 确认授权。', created_at: '' }]}
        />);
        const card = screen.getByTestId('desktop-bot-auth-card');
        expect(card.textContent).toContain('需要 GitHub 授权');
        expect(card.textContent).toContain('A32E-19D0');
        expect(card.textContent).toContain('前往 GitHub 授权 →');
    });
});

describe('DesktopBotProcessNote', () => {
    it('keeps a process message collapsed and out of a bubble', () => {
        const log = '后台任务结束了，下面是最后的输出\nNotOpenSSLWarning\nSome weights newly initialized\ntrain=1 dev=2 device=mps';
        render(<BotSaidInline
            bots={bots}
            lookOf={() => ({ color: '#888', shape: 'circle' } as never)}
            items={[{ id: 'job1', from: 'a', target: 'human', kind: 'say', message_kind: 'process', text: log, created_at: '' }]}
        />);
        const row = screen.getByTestId('desktop-bot-process-job1');
        expect(row.tagName).toBe('DETAILS');
        expect(row.hasAttribute('open')).toBe(false);
        expect(row.querySelector('summary')?.textContent).toBe('后台任务结束了，下面是最后的输出');
        expect(row.textContent).toContain('device=mps');
        expect(screen.getByTestId('bot-said-job1').querySelector('.desktop-bot-chat__bubble')).toBeNull();
        render(<DesktopBotProcessNote id="alone" text={log} />);
        expect(screen.getByTestId('desktop-bot-process-alone').querySelector('.desktop-bot-chat__bubble')).toBeNull();
    });
});

describe('DesktopBotProcessChip', () => {
    const log = '素材重画了\n车辙和弹坑加上了\n实机尺寸看过';
    it('summarizes as a count, never the note text, and stays collapsed', () => {
        render(<DesktopBotProcessChip id="status-b2" text={log} count={3} />);
        const chip = screen.getByTestId('desktop-bot-process-status-b2');
        expect(chip.tagName).toBe('DETAILS');
        expect(chip.hasAttribute('open')).toBe(false);
        expect(chip.querySelector('summary')?.textContent).toBe('过程 (3)');
        // The note text stays behind the click — the summary must not leak it.
        expect(chip.querySelector('summary')?.textContent).not.toContain('素材');
        expect(screen.getByTestId('desktop-bot-process-status-b2').querySelector('.desktop-bot-chat__bubble')).toBeNull();
    });
    it('expands to the full log on click', () => {
        render(<DesktopBotProcessChip id="status-b3" text={log} count={3} />);
        fireEvent.click(screen.getByText('过程 (3)'));
        expect(screen.getByTestId('desktop-bot-process-status-b3').hasAttribute('open')).toBe(true);
        expect(screen.getByTestId('desktop-bot-process-status-b3').textContent).toContain('车辙和弹坑加上了');
    });
    it('names the chip in English for en runs', () => {
        render(<DesktopBotProcessChip id="status-b4" text={log} count={2} lang="en" />);
        expect(screen.getByText('Process (2)')).toBeTruthy();
    });
});

describe('BotSaidInline files', () => {
    it('shows a said note\'s files as chips that open from Hub', async () => {
        const { render, screen, fireEvent } = await import('@testing-library/react');
        const { BotSaidInline } = await import('./BotSaidInline');
        const opened: string[] = [];
        render(<BotSaidInline
            items={[{ id: 'n1', from: 'b1', target: 'human', kind: 'say', text: '训练结束，**报告**见附件', created_at: '', files: [{ name: 'REPORT.md', size: 3, sha256: 'abc' }] }]}
            bots={[{ id: 'b1', title: 'Bot 1' } as any]}
            lookOf={() => ({} as any)}
            onOpenFile={async (note, name) => { opened.push(note + '/' + name); }}
        />);
        expect(screen.getByText('产出物')).toBeTruthy();
        expect(screen.getByText('预览')).toBeTruthy();
        expect(screen.getByText('查看文档')).toBeTruthy();
        fireEvent.click(screen.getByTestId('bot-said-file-n1-REPORT.md'));
        expect(opened).toEqual(['n1/REPORT.md']);
        expect(screen.queryByText(/\*\*报告\*\*/)).toBeNull();
    });
    it('preview asks for the note and the file, not the bot id in their place', async () => {
        const asked: string[] = [];
        render(<BotSaidInline
            items={[{ id: 'n1', from: 'bot_4', target: 'human', kind: 'say', text: '文件：北京天气.pdf（44 KB）', created_at: '', files: [{ name: '北京天气.pdf', size: 44, sha256: 'abc' }] }]}
            bots={[{ id: 'bot_4', title: 'Bot 4' } as any]}
            lookOf={() => ({} as any)}
            ensureFile={async (botId, noteId, name) => {
                asked.push(`${botId}|${noteId}|${name}`);
                return 'D:/weather.pdf';
            }}
        />);
        fireEvent.click(screen.getByTestId('bot-artifact-preview'));
        await waitFor(() => expect(asked).toEqual(['bot_4|n1|北京天气.pdf']));
    });
    it('shows a png as a picture, not a file chip', async () => {
        const { render, screen, fireEvent } = await import('@testing-library/react');
        const { BotSaidInline } = await import('./BotSaidInline');
        const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
        const opened: string[] = [];
        render(<BotSaidInline
            items={[{ id: 'n2', from: 'b4', target: 'human', kind: 'say', text: '文件：snake-desktop.png（181 KB）', created_at: '', files: [{ name: 'snake-desktop.png', mime: 'image/png', size: 185000, sha256: 'abc' }] }]}
            bots={[{ id: 'b4', title: 'Bot 4' } as any]}
            lookOf={() => ({} as any)}
            loadFile={async () => ({ mime: 'image/png', data: png })}
            onOpenShot={src => { opened.push(src); }}
        />);
        expect(screen.getByText(/文件：snake-desktop.png/)).toBeTruthy();
        const img = await screen.findByTestId('desktop-bot-screenshot');
        expect(screen.queryByText(/文件：/)).toBeNull();
        expect(img.getAttribute('src')).toBe(`data:image/png;base64,${png}`);
        expect(screen.queryByTestId('bot-said-file-n2-snake-desktop.png')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-said-image-n2-snake-desktop.png'));
        expect(opened[0]).toContain('data:image/png;base64,');
    });
    it('keeps the file chip when the picture cannot be loaded', async () => {
        const { render, screen } = await import('@testing-library/react');
        const { BotSaidInline } = await import('./BotSaidInline');
        render(<BotSaidInline
            items={[{ id: 'n3', from: 'b4', target: 'human', kind: 'say', text: '文件：snake-desktop.png（181 KB）', created_at: '', files: [{ name: 'snake-desktop.png', size: 185000, sha256: 'abc' }] }]}
            bots={[{ id: 'b4', title: 'Bot 4' } as any]}
            lookOf={() => ({} as any)}
            loadFile={async () => { throw new Error('no'); }}
        />);
        expect(await screen.findByTestId('bot-said-file-n3-snake-desktop.png')).toBeTruthy();
        // The fallback chip already names the file, so the 「文件：…」 label
        // bubble is redundant even when the picture never loads (2026-12-05).
        expect(screen.queryByText(/文件：snake-desktop.png/)).toBeNull();
    });
    it('keeps a non-image payload named like a picture as a file chip', () => {
        expect(saidFileIsImage({ name: 'report.png', mime: 'application/pdf' })).toBe(false);
        expect(saidFileIsImage({ name: 'snake-desktop.png' })).toBe(true);
        expect(saidFileIsImage({ name: 'a.jpg', mime: 'image/jpg' })).toBe(true);
        expect(saidFileIsImage({ name: 'notes.md', mime: 'text/plain' })).toBe(false);
        const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
        expect(saidPictureSource('shot.png', { data: png })).toBe(`data:image/png;base64,${png}`);
        expect(saidPictureSource('shot.png', { mime: 'image/jpg', data: png })).toBe(`data:image/jpeg;base64,${png}`);
        expect(saidPictureSource('shot.png', { mime: 'image/png', data: '!!!!' })).toBe('');
    });
});

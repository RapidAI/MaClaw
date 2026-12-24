// @vitest-environment jsdom
import { StrictMode, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { DesktopBotComposer } from './DesktopBotComposer';
import { DESKTOP_BOT_INPUT_HISTORY_KEY, rememberBotInput } from './desktopBotInputHistory';

vi.mock('../../../wailsjs/go/main/App', () => ({
    LoadConfig: () => Promise.resolve({}),
    IsASRReady: () => Promise.resolve(false),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
    EventsOff: () => {},
}));

const ASSISTANT_PROMPT_HISTORY_KEY = 'ai-assistant-prompt-history';

function Harness({ userId = 'alice', botId = 'bot_1', disabled = false }: { userId?: string; botId?: string; disabled?: boolean }) {
    const [value, setValue] = useState('');
    const [sent, setSent] = useState<string[]>([]);
    return (
        <>
            <DesktopBotComposer
                userId={userId}
                botId={botId}
                lang="zh-Hans"
                value={value}
                onChange={setValue}
                onSubmit={() => {
                    setSent(prev => [...prev, value.trim()]);
                    setValue('');
                }}
                disabled={disabled}
                placeholder="给 值班 发消息"
                ariaLabel="给 值班 发消息"
                sendLabel="发送"
            />
            <div data-testid="sent">{sent.join('|')}</div>
        </>
    );
}

function input(): HTMLTextAreaElement {
    return screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement;
}

function SplitHarness() {
    const [botId, setBotId] = useState('bot_1');
    const [drafts, setDrafts] = useState<Record<string, string>>({});
    return (
        <>
            <button type="button" data-testid="switch-bot" onClick={() => setBotId(current => current === 'bot_1' ? 'bot_2' : 'bot_1')}>{botId}</button>
            <DesktopBotComposer
                userId="alice"
                botId={botId}
                lang="zh-Hans"
                value={drafts[botId] || ''}
                onChange={next => setDrafts(current => ({ ...current, [botId]: next }))}
                onLeaveBotDraft={(id, draft) => setDrafts(current => ({ ...current, [id]: draft }))}
                onSubmit={() => undefined}
                placeholder="给 值班 发消息"
                ariaLabel="给 值班 发消息"
                sendLabel="发送"
            />
        </>
    );
}

function typeAndSend(text: string) {
    fireEvent.change(input(), { target: { value: text } });
    fireEvent.click(screen.getByTestId('desktop-bot-send'));
}

beforeEach(() => {
    localStorage.clear();
});

describe('DesktopBotComposer', () => {
    it('walks sent commands with the arrow keys and restores the draft on Escape', async () => {
        render(<Harness />);
        typeAndSend('打开示例网站');
        typeAndSend('再截一张桌面');
        expect(screen.getByTestId('sent').textContent).toBe('打开示例网站|再截一张桌面');
        expect(input().value).toBe('');

        fireEvent.change(input(), { target: { value: '草稿' } });
        input().setSelectionRange(2, 2);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('再截一张桌面'));
        input().setSelectionRange(input().value.length, input().value.length);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('打开示例网站'));
        input().setSelectionRange(input().value.length, input().value.length);
        fireEvent.keyDown(input(), { key: 'ArrowDown' });
        await waitFor(() => expect(input().value).toBe('再截一张桌面'));
        fireEvent.keyDown(input(), { key: 'Escape' });
        await waitFor(() => expect(input().value).toBe('草稿'));
    });

    it('completes a prefix without sending, then sends the completed line', async () => {
        render(<Harness />);
        typeAndSend('打开示例网站');
        fireEvent.change(input(), { target: { value: '打开示' } });
        const list = await screen.findByTestId('desktop-bot-input-history');
        expect(list.textContent).toContain('打开示例网站');
        fireEvent.keyDown(input(), { key: 'Enter' });
        await waitFor(() => expect(input().value).toBe('打开示例网站'));
        expect(screen.getByTestId('sent').textContent).toBe('打开示例网站');
        expect(screen.queryByTestId('desktop-bot-input-history')).toBeNull();
        fireEvent.keyDown(input(), { key: 'Enter' });
        await waitFor(() => expect(screen.getByTestId('sent').textContent).toBe('打开示例网站|打开示例网站'));
    });

    it('does not recall history from the middle of a multiline draft', async () => {
        rememberBotInput('alice', '历史命令');
        render(<Harness />);
        fireEvent.change(input(), { target: { value: '第一行\n第二行' } });
        input().setSelectionRange(input().value.length, input().value.length);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        expect(input().value).toBe('第一行\n第二行');
        input().setSelectionRange(0, 0);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('历史命令'));
    });

    it('keeps Shift+Enter and an IME Enter from sending, and still sends on Ctrl+Enter', () => {
        render(<Harness />);
        fireEvent.change(input(), { target: { value: '打开示例网站' } });
        fireEvent.keyDown(input(), { key: 'Enter', shiftKey: true });
        expect(screen.getByTestId('sent').textContent).toBe('');
        fireEvent.keyDown(input(), { key: 'Enter', ctrlKey: true });
        expect(screen.getByTestId('sent').textContent).toBe('打开示例网站');

        fireEvent.change(input(), { target: { value: '下一句' } });
        fireEvent.compositionStart(input());
        fireEvent.keyDown(input(), { key: 'Enter' });
        fireEvent.compositionEnd(input());
        fireEvent.keyDown(input(), { key: 'Enter' });
        expect(screen.getByTestId('sent').textContent).toBe('打开示例网站');
        expect(input().value).toBe('下一句');
    });

    it('does not store a command while sending is blocked', () => {
        localStorage.setItem(ASSISTANT_PROMPT_HISTORY_KEY, JSON.stringify(['助手里的一句']));
        render(<Harness disabled />);
        fireEvent.change(input(), { target: { value: '密码不要进历史' } });
        fireEvent.keyDown(input(), { key: 'Enter' });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(screen.getByTestId('sent').textContent).toBe('');
        expect(input().value).toBe('密码不要进历史');
        expect(localStorage.getItem(DESKTOP_BOT_INPUT_HISTORY_KEY)).toBeNull();
        expect(JSON.parse(localStorage.getItem(ASSISTANT_PROMPT_HISTORY_KEY) || '[]')).toEqual(['助手里的一句']);
    });

    it('uses this account\'s cache and ignores the assistant prompt history', async () => {
        localStorage.setItem(ASSISTANT_PROMPT_HISTORY_KEY, JSON.stringify(['助手里的一句']));
        rememberBotInput('alice', '打开示例网站');
        rememberBotInput('bob', '鲍勃的任务');
        const view = render(<Harness userId="bob" />);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('鲍勃的任务'));
        fireEvent.change(input(), { target: { value: '打开' } });
        expect(screen.queryByTestId('desktop-bot-input-history')).toBeNull();

        view.rerender(<Harness userId="alice" />);
        fireEvent.change(input(), { target: { value: '' } });
        input().setSelectionRange(0, 0);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('打开示例网站'));
        expect(JSON.parse(localStorage.getItem(ASSISTANT_PROMPT_HISTORY_KEY) || '[]')).toEqual(['助手里的一句']);
    });

    it('puts the pre-history draft back when the bot changes', async () => {
        const view = render(<Harness botId="bot_1" />);
        typeAndSend('打开示例网站');
        fireEvent.change(input(), { target: { value: '草稿' } });
        input().setSelectionRange(2, 2);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('打开示例网站'));
        view.rerender(<Harness botId="bot_2" />);
        await waitFor(() => expect(input().value).toBe('草稿'));
    });

    it('keeps an unsent draft on the bot that typed it', async () => {
        render(<SplitHarness />);
        fireEvent.change(input(), { target: { value: '只给第一个' } });
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe(''));
        fireEvent.change(input(), { target: { value: '第二个自己的' } });
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('只给第一个'));
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('第二个自己的'));
    });

    it('puts a history walk back on the bot that started it', async () => {
        render(<SplitHarness />);
        fireEvent.change(input(), { target: { value: '先记一条' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        fireEvent.change(input(), { target: { value: '没发出的草稿' } });
        input().setSelectionRange(6, 6);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('先记一条'));
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe(''));
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('没发出的草稿'));
    });

    it('keeps an uncommitted composition on the bot that was composing', async () => {
        render(<SplitHarness />);
        fireEvent.compositionStart(input());
        fireEvent.change(input(), { target: { value: '还没上屏' } });
        expect(input().value).toBe('还没上屏');
        fireEvent.click(screen.getByTestId('switch-bot'));
        // A handoff switches bots without a blur, so the native session can
        // still end after the field already belongs to the next bot.
        input().value = '还没上屏';
        fireEvent.compositionEnd(input());
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('还没上屏'));
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe(''));
    });

    it('keeps that composition when StrictMode runs the switch effect twice', async () => {
        render(<StrictMode><SplitHarness /></StrictMode>);
        fireEvent.compositionStart(input());
        fireEvent.change(input(), { target: { value: '还没上屏' } });
        fireEvent.click(screen.getByTestId('switch-bot'));
        input().value = '还没上屏';
        fireEvent.compositionEnd(input());
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('还没上屏'));
    });

    it('keeps the pre-walk draft when an IME session has not changed the recalled line', async () => {
        render(<SplitHarness />);
        fireEvent.change(input(), { target: { value: '先记一条' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        fireEvent.change(input(), { target: { value: '没发出的草稿' } });
        input().setSelectionRange(6, 6);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('先记一条'));
        fireEvent.compositionStart(input());
        fireEvent.click(screen.getByTestId('switch-bot'));
        input().value = '先记一条';
        fireEvent.compositionEnd(input());
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('没发出的草稿'));
    });

    it('keeps an IME edit of a recalled line on the bot that made it', async () => {
        render(<SplitHarness />);
        fireEvent.change(input(), { target: { value: '先记一条' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        fireEvent.change(input(), { target: { value: '没发出的草稿' } });
        input().setSelectionRange(6, 6);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('先记一条'));
        fireEvent.compositionStart(input());
        fireEvent.change(input(), { target: { value: '先记一条你' } });
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe(''));
        input().value = '先记一条你';
        fireEvent.compositionEnd(input());
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('先记一条你'));
    });

    it('keeps an edit of a recalled line on the bot that made it', async () => {
        render(<SplitHarness />);
        fireEvent.change(input(), { target: { value: '先记一条' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        fireEvent.change(input(), { target: { value: '没发出的草稿' } });
        input().setSelectionRange(6, 6);
        fireEvent.keyDown(input(), { key: 'ArrowUp' });
        await waitFor(() => expect(input().value).toBe('先记一条'));
        fireEvent.change(input(), { target: { value: '先记一条，改过' } });
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe(''));
        fireEvent.click(screen.getByTestId('switch-bot'));
        await waitFor(() => expect(input().value).toBe('先记一条，改过'));
    });

    it('accepts a pasted file that only the clipboard item list carries', () => {
        const got: File[] = [];
        render(
            <DesktopBotComposer
                userId="alice"
                botId="bot_1"
                lang="zh-Hans"
                value=""
                onChange={() => undefined}
                onSubmit={() => undefined}
                placeholder="给 值班 发消息"
                ariaLabel="给 值班 发消息"
                sendLabel="发送"
                onFiles={files => got.push(...files)}
            />,
        );
        const file = new File(['png'], 'shot.png', { type: 'image/png' });
        const form = input().closest('form');
        if (!form) throw new Error('form missing');
        const pasted = fireEvent.paste(form, {
            clipboardData: {
                files: { length: 0 },
                items: [{ kind: 'file', getAsFile: () => file }],
            },
        });
        expect(pasted).toBe(false);
        expect(got).toEqual([file]);
    });

    it('hides the mic button unless voice dispatch is wired', () => {
        render(<Harness />);
        expect(screen.queryByTestId('desktop-bot-voice-input')).toBeNull();
    });

    it('shows a disabled mic while ASR is unavailable and still sends typed text', async () => {
        const spoken: string[] = [];
        render(
            <DesktopBotComposer
                userId="alice"
                botId="bot_1"
                lang="zh-Hans"
                value=""
                onChange={() => undefined}
                onSubmit={() => undefined}
                placeholder="给 值班 发消息"
                ariaLabel="给 值班 发消息"
                sendLabel="发送"
                onVoiceText={text => spoken.push(text)}
            />,
        );
        const mic = await screen.findByTestId('desktop-bot-voice-input');
        expect(mic).toBeTruthy();
        await waitFor(() => expect((mic as HTMLButtonElement).disabled).toBe(true));
        expect(spoken).toEqual([]);
    });

    it('exposes disabled tooltip reasons and triggers onDisabledSendClick when locked by a secret card', () => {
        const onDisabledClick = vi.fn();
        const reason = '上方有待处理的密钥卡片，请先填写「保存」或点击「取消」后再发送。';
        const { rerender } = render(
            <DesktopBotComposer
                userId="alice"
                botId="bot_1"
                lang="zh-Hans"
                value="给 znsoft@163.com 发邮件"
                onChange={() => undefined}
                onSubmit={() => undefined}
                disabled
                disabledReason={reason}
                onDisabledSendClick={onDisabledClick}
                placeholder="给 Bot 6 发消息"
                ariaLabel="给 Bot 6 发消息"
                sendLabel="发送"
            />,
        );
        const wrap = screen.getByTestId('desktop-bot-send-wrap');
        const btn = screen.getByTestId('desktop-bot-send') as HTMLButtonElement;
        expect(btn.disabled).toBe(true);
        expect(wrap.getAttribute('data-tooltip')).toBe(reason);
        expect(btn.getAttribute('aria-description')).toBe(reason);
        fireEvent.click(wrap);
        expect(onDisabledClick).toHaveBeenCalledTimes(1);

        // When unlocked with text, tooltip clears and button becomes enabled.
        rerender(
            <DesktopBotComposer
                userId="alice"
                botId="bot_1"
                lang="zh-Hans"
                value="给 znsoft@163.com 发邮件"
                onChange={() => undefined}
                onSubmit={() => undefined}
                disabled={false}
                placeholder="给 Bot 6 发消息"
                ariaLabel="给 Bot 6 发消息"
                sendLabel="发送"
            />,
        );
        expect((screen.getByTestId('desktop-bot-send') as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId('desktop-bot-send-wrap').getAttribute('data-tooltip')).toBeNull();
    });
});

import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { BotCollabChatDialog, BotCollabThreadChat } from './BotCollabChatDialog';
import {
    BOT_COLLAB_GROUP_PREVIEW_LIMIT,
    collabDisplayTitle,
    groupBotCollabThreads,
    type BotCollabChatApi,
    type BotCollabMessage,
    type BotCollabThread,
} from './botCollabChat';

const outgoing: BotCollabThread = {
    id: 'collab:inv1:bot_b',
    inviteId: 'inv1',
    botId: 'bot_b',
    direction: 'outgoing',
    contact: 'bob@example.com',
    title: '检索助手#bob@example.com',
    lastMessage: '',
    lastActivityAt: '',
};

const incoming: BotCollabThread = {
    id: 'collab-in:inv2:bot_a',
    inviteId: 'inv2',
    botId: 'bot_a',
    direction: 'incoming',
    contact: 'alice@example.com',
    title: '我的助手 · 与 alice@example.com 协作',
    lastMessage: '',
    lastActivityAt: '',
};

function fakeApi(): BotCollabChatApi {
    const threads = [outgoing, incoming];
    const store: Record<string, BotCollabMessage[]> = {
        inv1: [{ id: 'c1', seq: 1, role: 'assistant', content: '旧消息', at: '' }],
        inv2: [{ id: 'c2', seq: 1, role: 'assistant', content: '来自对方的协作消息', at: '' }],
    };
    return {
        threads: vi.fn(async () => threads),
        messages: vi.fn(async (inviteId, _botId, after) => {
            const all = store[inviteId] || [];
            return { entries: all.filter((m) => m.seq > after), next: all.reduce((max, m) => Math.max(max, m.seq), 0) };
        }),
        send: vi.fn(async (inviteId, _botId, _direction, text, clientMessageId) => {
            const all = store[inviteId] || [];
            all.push({ id: clientMessageId, seq: all.length + 1, role: 'user', content: text, at: '' });
            store[inviteId] = all;
        }),
    };
}

describe('BotCollabChatDialog', () => {
    it('lists threads, opens a thread, shows messages and sends as the inviter', async () => {
        const api = fakeApi();
        render(<BotCollabChatDialog api={api} pollMs={60000} onClose={() => {}} lang="zh" />);
        fireEvent.click(await screen.findByTestId('bot-collab-thread-collab:inv1:bot_b'));
        await waitFor(() => expect(screen.getByTestId('bot-collab-chat')).toBeTruthy());
        expect(screen.getByText('旧消息')).toBeTruthy();
        expect(screen.getAllByText('检索助手#bob@example.com').length).toBeGreaterThan(0);
        const input = screen.getByTestId('bot-collab-chat-input') as HTMLTextAreaElement;
        fireEvent.change(input, { target: { value: '新消息' } });
        fireEvent.click(screen.getByTestId('bot-collab-chat-send'));
        await waitFor(() => expect(api.send).toHaveBeenCalledWith('inv1', 'bot_b', 'outgoing', '新消息', expect.any(String)));
        await waitFor(() => expect(screen.getByText('新消息')).toBeTruthy());
        expect(input.value).toBe('');
    });

    it('keeps text typed while a send is still in flight', async () => {
        let finishSend: (() => void) | undefined;
        const sent: BotCollabMessage[] = [];
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [outgoing]),
            messages: vi.fn(async (_inviteId, _botId, after) => {
                const entries = sent.filter((m) => m.seq > after);
                return { entries, next: sent.reduce((max, m) => Math.max(max, m.seq), 0) };
            }),
            send: vi.fn((_inviteId, _botId, _direction, text, clientMessageId) => new Promise<void>((resolve) => {
                finishSend = () => {
                    sent.push({ id: clientMessageId, seq: 1, role: 'user', content: text, at: '' });
                    resolve();
                };
            })),
        };
        render(<BotCollabChatDialog api={api} initialTarget={{ pseudoId: outgoing.id }} pollMs={60000} onClose={() => {}} lang="zh" />);
        const input = await screen.findByTestId('bot-collab-chat-input') as HTMLTextAreaElement;
        fireEvent.change(input, { target: { value: '第一条' } });
        fireEvent.click(screen.getByTestId('bot-collab-chat-send'));
        await waitFor(() => expect(api.send).toHaveBeenCalled());
        fireEvent.change(input, { target: { value: '第二条' } });
        finishSend?.();
        await waitFor(() => expect(screen.getByText('第一条')).toBeTruthy());
        expect(input.value).toBe('第二条');
    });

    it('opens the target incoming thread in read-only audit mode without a composer', async () => {
        const api = fakeApi();
        render(<BotCollabChatDialog api={api} initialTarget={{ pseudoId: incoming.id }} pollMs={60000} onClose={() => {}} lang="zh" />);
        await waitFor(() => expect(screen.getByTestId('bot-collab-chat')).toBeTruthy());
        await waitFor(() => expect(screen.getByText('来自对方的协作消息')).toBeTruthy());
        expect(screen.getByTestId('bot-collab-chat-readonly')).toBeTruthy();
        expect(screen.queryByTestId('bot-collab-chat-input')).toBeNull();
        expect(screen.queryByTestId('bot-collab-chat-send')).toBeNull();
        expect(api.send).not.toHaveBeenCalled();
    });

    it('shows a load error instead of an empty thread when messages fail', async () => {
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [outgoing]),
            messages: vi.fn(async () => { throw new Error('网络错误'); }),
            send: vi.fn(async () => undefined),
        };
        render(<BotCollabChatDialog api={api} initialTarget={{ pseudoId: outgoing.id }} pollMs={60000} onClose={() => {}} lang="zh" />);
        expect(await screen.findByTestId('bot-collab-chat-load-error')).toBeTruthy();
        expect(screen.getByText('网络错误')).toBeTruthy();
        expect(screen.queryByText('还没有消息，发一条消息开始协作。')).toBeNull();
    });

    it('reports the newest loaded message as read for the opened thread', async () => {
        const markRead = vi.fn(async () => undefined);
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [outgoing]),
            messages: vi.fn(async () => ({
                entries: [
                    { id: 'c1', seq: 1, role: 'assistant', content: '旧', at: '2026-12-23T10:00:00Z' },
                    { id: 'c2', seq: 2, role: 'assistant', content: '新', at: '2026-12-23T10:05:00Z' },
                ],
                next: 2,
            })),
            send: vi.fn(async () => undefined),
            markRead,
        };
        render(<BotCollabChatDialog api={api} initialTarget={{ pseudoId: outgoing.id }} pollMs={60000} onClose={() => {}} lang="zh" />);
        await waitFor(() => expect(markRead).toHaveBeenCalledWith('inv1', 'bot_b', '2026-12-23T10:05:00Z'));
        expect(markRead).toHaveBeenCalledTimes(1);
    });

    it('shows an empty state when no collaboration is accepted yet', async () => {
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => []),
            messages: vi.fn(async () => ({ entries: [], next: 0 })),
            send: vi.fn(async () => undefined),
        };
        render(<BotCollabChatDialog api={api} onClose={() => {}} lang="zh" />);
        expect(await screen.findByTestId('bot-collab-chat-empty')).toBeTruthy();
        expect(screen.getByText('还没有协作会话')).toBeTruthy();
    });
    it("clears the initial load error after a later poll succeeds with an empty thread", async () => {
        const messages = vi.fn()
            .mockRejectedValueOnce(new Error("网络错误"))
            .mockResolvedValue({ entries: [], next: 0 });
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [outgoing]),
            messages,
            send: vi.fn(async () => undefined),
        };
        render(<BotCollabChatDialog api={api} initialTarget={{ pseudoId: outgoing.id }} pollMs={20} onClose={() => {}} lang="zh" />);
        expect(await screen.findByTestId("bot-collab-chat-load-error")).toBeTruthy();
        await waitFor(() => expect(screen.queryByTestId("bot-collab-chat-load-error")).toBeNull());
        expect(await screen.findByText("还没有消息，发一条消息开始协作。")).toBeTruthy();
        expect(messages.mock.calls.length).toBeGreaterThanOrEqual(2);
    });

    it('renders owner BotAvatar, live working status, and downloadable file chips', async () => {
        const downloadFile = vi.fn(async () => 'C:/Downloads/MaClawCollab/report.pdf');
        const styled: BotCollabThread = { ...outgoing, color: '#7c3aed', shape: 'cloud' };
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [styled]),
            messages: vi.fn(async () => ({
                entries: [
                    {
                        id: 'c1',
                        noteId: 'note_1',
                        seq: 1,
                        role: 'assistant',
                        content: '报告已生成',
                        at: '2026-12-28T10:00:00Z',
                        files: [{ name: 'report.pdf', size: 2048 }],
                    },
                ],
                next: 1,
                status: { state: 'running' as const, activeRunId: 'run-1' },
            })),
            send: vi.fn(async () => undefined),
            downloadFile,
        };
        const { container } = render(<BotCollabChatDialog api={api} initialTarget={{ pseudoId: styled.id }} pollMs={60000} onClose={() => {}} lang="zh" />);
        expect(await screen.findByText('报告已生成')).toBeTruthy();
        const avatar = container.querySelector('.bot-avatar[data-shape="cloud"][data-color="#7c3aed"]');
        expect(avatar).toBeTruthy();
        expect(screen.getByTestId('bot-collab-chat-working')).toBeTruthy();
        const fileBtn = screen.getByText('report.pdf').closest('button');
        expect(fileBtn).toBeTruthy();
        fireEvent.click(fileBtn!);
        await waitFor(() => expect(downloadFile).toHaveBeenCalledWith('inv1', 'bot_b', 'note_1', 'report.pdf'));
    });

    it('matches local bot chat layout in workspace variant for outgoing threads', async () => {
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [outgoing]),
            messages: vi.fn(async () => ({
                entries: [
                    { id: 'c1', seq: 1, role: 'assistant', content: '协作回复', at: '2026-12-31T10:00:00Z' },
                    { id: 'c2', seq: 2, role: 'user', content: '我的提问', at: '2026-12-31T10:01:00Z' },
                ],
                next: 2,
            })),
            send: vi.fn(async () => undefined),
        };
        const { container } = render(<BotCollabThreadChat thread={outgoing} api={api} pollMs={60000} lang="zh" variant="workspace" />);
        expect(await screen.findByText('协作回复')).toBeTruthy();
        expect(screen.getByText('我的提问')).toBeTruthy();
        // Local-bot bubbles and time divider
        expect(container.querySelector('.desktop-bot-chat__bubble--assistant')).toBeTruthy();
        expect(container.querySelector('.desktop-bot-chat__bubble--user')).toBeTruthy();
        expect(container.querySelector('[data-testid="bot-collab-time-divider"]')).toBeTruthy();
        // No per-message avatars or sender meta rows in outgoing workspace chat
        expect(container.querySelector('.bot-rooms__avatar')).toBeNull();
        expect(container.querySelector('.bot-room-chat__meta')).toBeNull();
        // Local-bot composer & send button
        expect(container.querySelector('.desktop-bot-chat__form')).toBeTruthy();
        expect(container.querySelector('.desktop-bot-chat__send')).toBeTruthy();
        expect((screen.getByTestId('bot-collab-chat-input') as HTMLTextAreaElement).placeholder).toBe('给 检索助手 发消息…');
    });

    it('keeps sender label in workspace audit view for incoming threads while using local bot bubbles', async () => {
        const api: BotCollabChatApi = {
            threads: vi.fn(async () => [incoming]),
            messages: vi.fn(async () => ({
                entries: [{ id: 'c1', seq: 1, role: 'assistant', content: '审计消息', at: '2026-12-31T10:00:00Z' }],
                next: 1,
            })),
            send: vi.fn(async () => undefined),
        };
        const { container } = render(<BotCollabThreadChat thread={incoming} api={api} pollMs={60000} lang="zh" variant="workspace" />);
        expect(await screen.findByText('审计消息')).toBeTruthy();
        expect(container.querySelector('.desktop-bot-chat__bubble--assistant')).toBeTruthy();
        expect(container.querySelector('.desktop-bot-collab-audit-sender')).toBeTruthy();
    });
});

describe('groupBotCollabThreads', () => {
    it('groups collaboration threads by contact case-insensitively and preserves order', () => {
        const make = (id: string, contact: string): BotCollabThread => ({
            id,
            inviteId: `inv-${id}`,
            botId: `bot-${id}`,
            direction: 'outgoing',
            contact,
            title: `Bot ${id}`,
            lastMessage: '',
            lastActivityAt: '',
        });
        const groups = groupBotCollabThreads([
            make('1', 'Alice@example.com'),
            make('2', 'bob@example.com'),
            make('3', 'alice@example.com'),
        ]);
        expect(BOT_COLLAB_GROUP_PREVIEW_LIMIT).toBe(5);
        expect(groups).toHaveLength(2);
        expect(groups[0].contact).toBe('Alice@example.com');
        expect(groups[0].threads.map((t) => t.id)).toEqual(['1', '3']);
        expect(groups[1].contact).toBe('bob@example.com');
        expect(groups[1].threads.map((t) => t.id)).toEqual(['2']);
    });

    it('strips redundant trailing #contact suffix from display title only when matched', () => {
        expect(collabDisplayTitle({ title: '检索助手#Bob@example.com', contact: 'bob@example.com' })).toBe('检索助手');
        expect(collabDisplayTitle({ title: '我的助手 · 与 alice@example.com 协作', contact: 'alice@example.com' })).toBe('我的助手 · 与 alice@example.com 协作');
        expect(collabDisplayTitle({ title: '#bob@example.com', contact: 'bob@example.com' })).toBe('#bob@example.com');
    });
});

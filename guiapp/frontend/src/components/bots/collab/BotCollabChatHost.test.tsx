import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { BotCollabChatHost } from './BotCollabChatHost';
import { openBotCollabChat } from './botCollabChat';

const thread = {
    id: 'collab:inv1:bot_b',
    invite_id: 'inv1',
    bot_id: 'bot_b',
    direction: 'outgoing',
    contact: 'bob@example.com',
    title: '检索助手#bob@example.com',
};

describe('BotCollabChatHost', () => {
    afterEach(() => {
        delete (window as unknown as { go?: unknown }).go;
    });

    it('opens the dialog on the open event and closes it again', async () => {
        const app = {
            ListBotCollabThreads: vi.fn(async () => [thread]),
            ListBotCollabMessages: vi.fn(async () => ({ entries: [], next: 0 })),
            SendBotCollabMessage: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: app } };
        render(<BotCollabChatHost lang="zh" />);
        act(() => { openBotCollabChat({ pseudoId: thread.id }); });
        expect(await screen.findByTestId('bot-collab-chat-dialog')).toBeTruthy();
        await waitFor(() => expect(screen.getByTestId('bot-collab-chat')).toBeTruthy());
        fireEvent.click(screen.getByLabelText('关闭'));
        await waitFor(() => expect(screen.queryByTestId('bot-collab-chat-dialog')).toBeNull());
    });
});

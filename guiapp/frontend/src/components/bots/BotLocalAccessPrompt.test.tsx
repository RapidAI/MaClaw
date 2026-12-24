import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotLocalAccessPrompt } from './BotLocalAccessPrompt';

const { getPending, getAccess, saveAccess, answer } = vi.hoisted(() => ({
    getPending: vi.fn(),
    getAccess: vi.fn(),
    saveAccess: vi.fn(),
    answer: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetPendingBotLocalAccessPrompts: () => getPending(),
    GetBotLocalAccess: () => getAccess(),
    SaveBotLocalAccess: (settings: unknown) => saveAccess(settings),
    AnswerBotLocalAccessPrompt: (id: string, choice: string) => answer(id, choice),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
}));

const prompt = {
    id: 'p1',
    bot_name: 'Bot 4',
    kind: 'write',
    target: 'C:\\Users\\ma139\\MaClaw\\Bot 4\\weather.pdf',
    seconds: 120,
};

describe('access prompt full permission', () => {
    beforeEach(() => {
        getPending.mockReset();
        getAccess.mockReset();
        saveAccess.mockReset();
        answer.mockReset();
        getPending.mockResolvedValue([prompt]);
        getAccess.mockResolvedValue({
            settings: {
                files_enabled: true,
                roots: [{ path: 'C:\\Users\\ma139\\MaClaw', write: true }],
                permission: 'ask',
                net_allow: [],
                approved: [],
            },
            connected: true,
            home: 'C:\\Users\\ma139',
        });
        saveAccess.mockResolvedValue({ settings: { permission: 'full' }, connected: true, home: '' });
    });

    it('describes a local ACP request as using the programming tool', async () => {
        getPending.mockResolvedValue([{ ...prompt, kind: 'acp', target: '本地 ACP（编程工具）' }]);
        render(<BotLocalAccessPrompt lang="zh" />);
        expect(await screen.findByText(/想使用这台电脑上的本地 ACP（编程工具）/)).toBeTruthy();
    });

    it('describes an MCP request as using the local MCP server', async () => {
        getPending.mockResolvedValue([{ ...prompt, kind: 'mcp', target: 'files · list' }]);
        render(<BotLocalAccessPrompt lang="zh" />);
        expect(await screen.findByText(/想使用这台电脑上的本地 MCP 服务 files · list/)).toBeTruthy();
    });

    it('switches to full access from the question and keeps the other settings', async () => {
        render(<BotLocalAccessPrompt lang="zh" />);
        fireEvent.click(await screen.findByTestId('bot-local-full'));
        await waitFor(() => expect(saveAccess).toHaveBeenCalled());
        expect(saveAccess.mock.calls[0][0]).toMatchObject({
            permission: 'full',
            files_enabled: true,
            roots: [{ path: 'C:\\Users\\ma139\\MaClaw', write: true }],
        });
        expect(answer).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.queryByTestId('bot-local-prompt')).toBeNull());
    });

    it('hides the MBot full-control shortcut when a cloud-agent asks', async () => {
        getPending.mockResolvedValue([{ ...prompt, caller: 'cloud-agent', bot_name: 'Cloud' }]);
        render(<BotLocalAccessPrompt lang="zh" />);
        expect(await screen.findByTestId('bot-local-prompt')).toBeTruthy();
        expect(screen.queryByTestId('bot-local-full')).toBeNull();
    });
});

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocalACPPermissionPrompt } from './LocalACPPermissionPrompt';

const answer = vi.fn(async (_id: string, _optionId: string, _cancelled: boolean) => undefined);
const allowSessionFull = vi.fn(async (_id: string) => undefined);
const getPending = vi.fn(async () => [{
    id: 'perm-1',
    target_id: 'antigravity',
    target_name: 'Antigravity',
    tool_name: 'Terminal',
    summary: 'Terminal [execute] echo hi',
    options: [
        { option_id: 'allow_once', name: 'Allow once', kind: 'allow_once' },
        { option_id: 'reject_once', name: 'Reject once', kind: 'reject_once' },
    ],
    bot_name: 'MBot',
    seconds: 120,
}]);

vi.mock('../../../wailsjs/go/main/App', () => ({
    AnswerLocalACPPermission: (id: string, optionId: string, cancelled: boolean) => answer(id, optionId, cancelled),
    AllowLocalACPSessionFullControl: (id: string) => allowSessionFull(id),
    GetPendingLocalACPPermissions: () => getPending(),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
}));

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

describe('LocalACPPermissionPrompt', () => {
    it('shows the target, tool and options without duplicating reject, and answers with the chosen option', async () => {
        render(<LocalACPPermissionPrompt lang="zh-Hans" />);
        expect(await screen.findByTestId('local-acp-permission')).toBeTruthy();
        expect(screen.getByText(/允许「Antigravity」在这台电脑上执行此操作吗/)).toBeTruthy();
        expect(screen.getByText(/echo hi/)).toBeTruthy();
        // When the agent already supplies a reject option, no duplicate "拒绝" button is shown.
        expect(screen.queryByTestId('local-acp-deny')).toBeNull();

        fireEvent.click(screen.getByTestId('local-acp-option-allow_once'));
        await waitFor(() => expect(answer).toHaveBeenCalledWith('perm-1', 'allow_once', false));
    });

    it('refuses with the agent reject option when provided', async () => {
        render(<LocalACPPermissionPrompt lang="zh-Hans" />);
        await screen.findByTestId('local-acp-permission');
        fireEvent.click(screen.getByTestId('local-acp-option-reject_once'));
        await waitFor(() => expect(answer).toHaveBeenCalledWith('perm-1', 'reject_once', false));
    });

    it('shows a fallback refuse button with cancelled=true when no reject option is provided', async () => {
        getPending.mockResolvedValueOnce([{
            id: 'perm-2',
            target_id: 'antigravity',
            target_name: 'Antigravity',
            tool_name: 'Terminal',
            summary: 'Terminal [execute] echo hi',
            options: [
                { option_id: 'allow_once', name: 'Allow once', kind: 'allow_once' },
            ],
            bot_name: 'MBot',
            seconds: 120,
        }]);
        render(<LocalACPPermissionPrompt lang="zh-Hans" />);
        await screen.findByTestId('local-acp-permission');
        fireEvent.click(screen.getByTestId('local-acp-deny'));
        await waitFor(() => expect(answer).toHaveBeenCalledWith('perm-2', '', true));
    });

    it('switches the current session to full control and dismisses the prompt', async () => {
        render(<LocalACPPermissionPrompt lang="zh-Hans" />);
        await screen.findByTestId('local-acp-permission');
        fireEvent.click(screen.getByTestId('local-acp-session-full'));
        await waitFor(() => expect(allowSessionFull).toHaveBeenCalledWith('perm-1'));
        expect(answer).not.toHaveBeenCalled();
        await waitFor(() => expect(screen.queryByTestId('local-acp-permission')).toBeNull());
    });
});

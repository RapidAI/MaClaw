// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocalACPPermissionPrompt } from './LocalACPPermissionPrompt';

const answer = vi.fn(async (_id: string, _optionId: string, _cancelled: boolean) => undefined);

vi.mock('../../../wailsjs/go/main/App', () => ({
    AnswerLocalACPPermission: (id: string, optionId: string, cancelled: boolean) => answer(id, optionId, cancelled),
    GetPendingLocalACPPermissions: vi.fn(async () => [{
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
    }]),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
}));

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

describe('LocalACPPermissionPrompt', () => {
    it('shows the target, tool and options, and answers with the chosen option', async () => {
        render(<LocalACPPermissionPrompt lang="zh-Hans" />);
        expect(await screen.findByTestId('local-acp-permission')).toBeTruthy();
        expect(screen.getByText(/允许「Antigravity」在这台电脑上执行此操作吗/)).toBeTruthy();
        expect(screen.getByText(/echo hi/)).toBeTruthy();

        fireEvent.click(screen.getByTestId('local-acp-option-allow_once'));
        await waitFor(() => expect(answer).toHaveBeenCalledWith('perm-1', 'allow_once', false));
    });

    it('refuses with cancelled=true', async () => {
        render(<LocalACPPermissionPrompt lang="zh-Hans" />);
        await screen.findByTestId('local-acp-permission');
        fireEvent.click(screen.getByTestId('local-acp-deny'));
        await waitFor(() => expect(answer).toHaveBeenCalledWith('perm-1', '', true));
    });
});

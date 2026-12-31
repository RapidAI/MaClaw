// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
    get: vi.fn(),
    save: vi.fn(),
    pick: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetCloudAgentLocalAccess: (...args: unknown[]) => mocks.get(...args),
    SaveCloudAgentLocalAccess: (...args: unknown[]) => mocks.save(...args),
    PickBotLocalAccessFolder: (...args: unknown[]) => mocks.pick(...args),
}));

import { CloudAgentLocalAccessCard } from '../CloudAgentLocalAccessCard';

const renderCard = () => render(<CloudAgentLocalAccessCard lang="zh-Hans" showToastMessage={vi.fn()} />);

beforeEach(() => {
    vi.clearAllMocks();
    mocks.get.mockResolvedValue({ files: 'ask', network: 'ask', roots: [], net_allow: [], online: false });
    mocks.save.mockResolvedValue({ files: 'ask', network: 'ask', roots: [], net_allow: [] });
});

describe('CloudAgentLocalAccessCard', () => {
    it('asks by default and says the whitelist is shared', async () => {
        renderCard();
        await waitFor(() => expect(mocks.get).toHaveBeenCalled());
        expect(screen.getByText('本地与内网访问')).toBeTruthy();
        // It only takes effect on this computer.
        expect(screen.getByText(/仅对本机生效/)).toBeTruthy();
        // Both permissions offer the three states and start at 询问.
        const groups = screen.getAllByRole('radiogroup');
        expect(groups.length).toBe(2);
        expect(screen.getAllByText('询问').length).toBe(2);
        expect(screen.getAllByText('完全控制').length).toBe(2);
        expect(screen.getAllByText('禁止').length).toBe(2);
        groups.forEach((group) => {
            const asked = group.querySelector('input[type="radio"]') as HTMLInputElement;
            expect(asked.checked).toBe(true);
        });
        // The whitelist is shared with the bot on this computer.
        expect(screen.getByText(/这份目录列表是这台电脑上共享的/)).toBeTruthy();
        expect(screen.getByText(/这份列表同样是与 MBot 共享的/)).toBeTruthy();
    });

    it('saves the chosen mode and the shared whitelist', async () => {
        mocks.get.mockResolvedValue({ files: 'ask', network: 'ask', roots: [{ path: 'D:\\work' }], net_allow: ['10.0.0.5:22'], online: true });
        renderCard();
        await waitFor(() => expect(mocks.get).toHaveBeenCalled());
        expect(screen.getByText('本地桥已连接')).toBeTruthy();
        // Deny the local files for the cloud agent.
        const fileGroup = screen.getByRole('radiogroup', { name: 'cloud-agent-file-access' });
        const radios = fileGroup.querySelectorAll('input[type="radio"]');
        fireEvent.click(radios[2]);
        fireEvent.click(screen.getByRole('button', { name: '保存访问设置' }));
        await waitFor(() => expect(mocks.save).toHaveBeenCalled());
        const sent = mocks.save.mock.calls[0][0];
        expect(sent.files).toBe('denied');
        expect(sent.network).toBe('ask');
        expect(sent.roots).toEqual([expect.objectContaining({ path: 'D:\\work' })]);
        expect(sent.net_allow).toEqual(['10.0.0.5:22']);
    });

    it('tracks unsaved changes, folder additions/duplicates, and rule counts', async () => {
        const showToast = vi.fn();
        mocks.get.mockResolvedValue({ files: 'ask', network: 'ask', roots: [{ path: 'D:\\work' }], net_allow: ['10.0.0.5:22'], online: true });
        mocks.pick.mockResolvedValueOnce('d:\\work\\').mockResolvedValueOnce('D:\\projects');
        mocks.save.mockResolvedValue({
            files: 'ask',
            network: 'ask',
            roots: [{ path: 'D:\\work' }, { path: 'D:\\projects', write: false }],
            net_allow: ['10.0.0.5:22', '*.lan'],
        });

        render(<CloudAgentLocalAccessCard lang="zh-Hans" showToastMessage={showToast} />);
        await waitFor(() => expect(mocks.get).toHaveBeenCalled());
        expect(screen.getByText('1 个目录')).toBeTruthy();
        expect(screen.getByText('1 条规则')).toBeTruthy();
        expect(screen.queryByText('有未保存更改')).toBeNull();

        // Duplicate folder selection (case/trailing-slash normalized) shows a toast and does not duplicate the row.
        fireEvent.click(screen.getByRole('button', { name: '添加目录' }));
        await waitFor(() => expect(showToast).toHaveBeenCalledWith('该目录已在允许列表中。'));
        expect(screen.getByText('1 个目录')).toBeTruthy();

        // Adding a new folder marks the card dirty and updates the count.
        fireEvent.click(screen.getByRole('button', { name: '添加目录' }));
        await waitFor(() => expect(screen.getByText('2 个目录')).toBeTruthy());
        expect(screen.getByText('有未保存更改')).toBeTruthy();

        // Adding a host rule updates the rule count.
        const textarea = screen.getByRole('textbox', { name: '允许的主机' }) as HTMLTextAreaElement;
        fireEvent.change(textarea, { target: { value: '10.0.0.5:22\n*.lan\n' } });
        expect(screen.getByText('2 条规则')).toBeTruthy();

        // Saving clears the unsaved indicator and preserves relay online status when omitted by save response.
        fireEvent.click(screen.getByRole('button', { name: '保存访问设置' }));
        await waitFor(() => expect(mocks.save).toHaveBeenCalled());
        await waitFor(() => expect(screen.queryByText('有未保存更改')).toBeNull());
        expect(screen.getByText('本地桥已连接')).toBeTruthy();
    });
});

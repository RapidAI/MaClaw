import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { BotFriendsSettingsDialog, type BotCollabFriendEntry, type BotFriendsSettingsApi } from './BotFriendsSettingsDialog';
import { BotSettingsTabs } from './BotNetworkSettingsDialog';

function makeApi(overrides: Partial<BotFriendsSettingsApi> = {}): BotFriendsSettingsApi {
    return {
        listFriends: vi.fn(async () => []),
        inviteFriend: vi.fn(async () => undefined),
        removeFriend: vi.fn(async () => undefined),
        respondInvite: vi.fn(async () => undefined),
        listBots: vi.fn(async () => [
            { id: 'bot-1', name: '主力助手' },
            { id: 'bot-2', name: '研发助手' },
        ]),
        ...overrides,
    };
}

describe('BotFriendsSettingsDialog', () => {
    it('renders the friends tab in BotSettingsTabs and shows empty state', async () => {
        const api = makeApi();
        const onSelect = vi.fn();
        render(
            <BotFriendsSettingsDialog
                heading="MBot 设置"
                lang="zh-CN"
                api={api}
                tabs={
                    <BotSettingsTabs
                        active="friends"
                        labels={{ model: '模型', network: '网络', computer: '电脑', friends: '友好用户' }}
                        onSelect={onSelect}
                    />
                }
                onClose={() => {}}
            />,
        );

        expect(screen.getByTestId('bot-settings-tab-friends').getAttribute('aria-selected')).toBe('true');
        expect((await screen.findByTestId('bot-friends-empty')).textContent ?? '').toContain('还没有友好用户');
    });

    it('validates empty contact and sends invitation then refreshes list', async () => {
        const entries: BotCollabFriendEntry[] = [];
        const inviteFriend = vi.fn(async (contact: string) => {
            entries.push({
                invite_id: 'inv-new-1',
                contact,
                direction: 'outgoing',
                status: 'pending',
                bots: [],
            });
        });
        const api = makeApi({
            listFriends: vi.fn(async () => [...entries]),
            inviteFriend,
        });

        render(
            <BotFriendsSettingsDialog
                heading="MBot 设置"
                lang="zh-CN"
                api={api}
                onClose={() => {}}
            />,
        );

        await screen.findByTestId('bot-friends-empty');

        fireEvent.click(screen.getByTestId('bot-friends-invite-submit'));
        expect(screen.getByTestId('bot-friends-invite-notice').textContent ?? '').toContain('先输入对方的邮箱或手机号');
        expect(inviteFriend).not.toHaveBeenCalled();

        fireEvent.change(screen.getByTestId('bot-friends-contact-input'), { target: { value: 'bob@example.com' } });
        fireEvent.click(screen.getByTestId('bot-friends-invite-submit'));

        await waitFor(() => expect(inviteFriend).toHaveBeenCalledWith('bob@example.com'));
        expect((await screen.findByTestId('bot-friends-entry-inv-new-1')).textContent ?? '').toContain('bob@example.com');
        expect(screen.getByTestId('bot-friends-entry-inv-new-1').textContent ?? '').toContain('等待对方处理');
        expect(screen.getByTestId('bot-friends-invite-notice').textContent ?? '').toContain('邀请已发送');
    });

    it('lets user accept a pending incoming invite with selected MBots and remove an outgoing entry', async () => {
        const respondInvite = vi.fn(async () => undefined);
        const removeFriend = vi.fn(async () => undefined);
        const api = makeApi({
            listFriends: vi.fn(async () => [
                {
                    invite_id: 'inv-in-1',
                    contact: 'alice@example.com',
                    direction: 'incoming',
                    status: 'pending',
                    bots: [],
                },
                {
                    invite_id: 'inv-out-1',
                    contact: 'carol@example.com',
                    direction: 'outgoing',
                    status: 'accepted',
                    bots: [{ bot_id: 'bot-c', name: 'C', alias: 'C#carol@example.com' }],
                },
            ] as BotCollabFriendEntry[]),
            respondInvite,
            removeFriend,
        });

        render(
            <BotFriendsSettingsDialog
                heading="MBot 设置"
                lang="zh-CN"
                api={api}
                onClose={() => {}}
            />,
        );

        await screen.findByTestId('bot-friends-entry-inv-in-1');
        expect(screen.getByTestId('bot-friends-entry-inv-out-1').textContent ?? '').toContain('协作机器人：C#carol@example.com');

        fireEvent.click(screen.getByTestId('bot-friends-accept-inv-in-1'));
        await screen.findByTestId('bot-friends-picker-inv-in-1');
        fireEvent.click(screen.getByTestId('bot-friends-pick-bot-2'));
        fireEvent.click(screen.getByTestId('bot-friends-picker-confirm-inv-in-1'));

        await waitFor(() => expect(respondInvite).toHaveBeenCalledWith('inv-in-1', 'accept', ['bot-2']));

        fireEvent.click(screen.getByTestId('bot-friends-remove-inv-out-1'));
        expect(removeFriend).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('bot-friends-remove-confirm-inv-out-1'));
        await waitFor(() => expect(removeFriend).toHaveBeenCalledWith('inv-out-1'));
    });

    it('supports rejecting a pending incoming invite and adjusting shared MBots on accepted incoming entry', async () => {
        const respondInvite = vi.fn(async () => undefined);
        const api = makeApi({
            listFriends: vi.fn(async () => [
                {
                    invite_id: 'inv-pending-2',
                    contact: 'dave@example.com',
                    direction: 'incoming',
                    status: 'pending',
                    bots: [],
                },
                {
                    invite_id: 'inv-acc-2',
                    contact: 'erin@example.com',
                    direction: 'incoming',
                    status: 'accepted',
                    bots: [{ bot_id: 'bot-1', name: '主力助手' }],
                    shared_bot_ids: ['bot-1'],
                },
            ] as BotCollabFriendEntry[]),
            respondInvite,
        });

        render(
            <BotFriendsSettingsDialog
                heading="MBot 设置"
                lang="zh-CN"
                api={api}
                onClose={() => {}}
            />,
        );

        await screen.findByTestId('bot-friends-entry-inv-pending-2');
        fireEvent.click(screen.getByTestId('bot-friends-reject-inv-pending-2'));
        await waitFor(() => expect(respondInvite).toHaveBeenCalledWith('inv-pending-2', 'reject', []));

        fireEvent.click(screen.getByTestId('bot-friends-adjust-inv-acc-2'));
        await screen.findByTestId('bot-friends-picker-inv-acc-2');
        expect((screen.getByTestId('bot-friends-pick-bot-1') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-friends-pick-bot-2'));
        fireEvent.click(screen.getByTestId('bot-friends-picker-confirm-inv-acc-2'));

        await waitFor(() => expect(respondInvite).toHaveBeenCalledWith('inv-acc-2', 'accept', ['bot-1', 'bot-2']));
    });
});

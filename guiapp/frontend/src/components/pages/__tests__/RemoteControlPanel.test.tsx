// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { RemoteControlPanel, type RemoteControlState } from '../RemoteControlPanel';

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: () => () => undefined,
}));

describe('RemoteControlPanel', () => {
    const invite = vi.fn().mockResolvedValue({});
    const revoke = vi.fn().mockResolvedValue(undefined);
    const accept = vi.fn().mockResolvedValue(undefined);
    const reject = vi.fn().mockResolvedValue(undefined);
    const ignore = vi.fn().mockResolvedValue(undefined);
    const listState = vi.fn<[], Promise<RemoteControlState>>();

    beforeEach(() => {
        vi.clearAllMocks();
        listState.mockResolvedValue({
            machine_id: 'm-self',
            grants: [{ id: 'g-out', account: 'target@example.com', permission: 'operate', status: 'active', online: true }],
            pending: [{ id: 'g-pend', account: '13800138000', permission: 'operate', status: 'pending' }],
            invites: [{ id: 'g-inv', account: 'caller@example.com', permission: 'operate', status: 'pending' }],
            controlled: [{ id: 'g-in', account: 'controller@example.com', machine_name: 'Office-PC', permission: 'operate', status: 'active' }],
        });
        (window as unknown as { go: unknown }).go = {
            main: {
                App: {
                    ListRemoteControlState: listState,
                    InviteRemoteControl: invite,
                    RevokeRemoteControl: revoke,
                    AcceptRemoteControlInvite: accept,
                    RejectRemoteControlInvite: reject,
                    IgnoreRemoteControlInvite: ignore,
                },
            },
        };
    });

    it('sends an invite with peer username (email/phone) and lists/revokes incoming controllers', async () => {
        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-controlled-row-g-in')).toBeTruthy();
        });
        expect(screen.getByText('controller@example.com')).toBeTruthy();

        // Invite peer by phone/email
        fireEvent.change(screen.getByTestId('remote-control-account-input'), { target: { value: 'peer@example.com' } });
        fireEvent.click(screen.getByTestId('remote-control-invite-submit'));
        await waitFor(() => {
            expect(invite).toHaveBeenCalledWith('peer@example.com', 'operate');
        });

        // Remove incoming controller permission
        fireEvent.click(screen.getByTestId('remote-revoke-controller-g-in'));
        await waitFor(() => {
            expect(revoke).toHaveBeenCalledWith('g-in');
        });

        // Approve / reject / ignore incoming invite
        fireEvent.click(screen.getByTestId('remote-invite-accept-g-inv'));
        await waitFor(() => {
            expect(accept).toHaveBeenCalledWith('g-inv');
        });
        fireEvent.click(screen.getByTestId('remote-invite-reject-g-inv'));
        await waitFor(() => {
            expect(reject).toHaveBeenCalledWith('g-inv');
        });
        fireEvent.click(screen.getByTestId('remote-invite-ignore-g-inv'));
        await waitFor(() => {
            expect(ignore).toHaveBeenCalledWith('g-inv');
        });
    });
});

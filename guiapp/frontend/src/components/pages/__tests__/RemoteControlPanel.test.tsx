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
    const acceptWithPerm = vi.fn().mockResolvedValue(undefined);
    const reject = vi.fn().mockResolvedValue(undefined);
    const ignore = vi.fn().mockResolvedValue(undefined);
    const listState = vi.fn<() => Promise<RemoteControlState>>();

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
                    AcceptRemoteControlInviteWithPermission: acceptWithPerm,
                    RejectRemoteControlInvite: reject,
                    IgnoreRemoteControlInvite: ignore,
                },
            },
        };
    });

    it('supports view/control accept modes, revoking controllers, and windowed/fullscreen remote viewport', async () => {
        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-controlled-row-g-in')).toBeTruthy();
        });
        expect(screen.getByText('controller@example.com')).toBeTruthy();

        // Invite peer by email/phone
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

        // Approve as view-only vs full control, reject, ignore
        fireEvent.click(screen.getByTestId('remote-invite-accept-view-g-inv'));
        await waitFor(() => {
            expect(acceptWithPerm).toHaveBeenCalledWith('g-inv', 'view');
        });
        fireEvent.click(screen.getByTestId('remote-invite-accept-g-inv'));
        await waitFor(() => {
            expect(acceptWithPerm).toHaveBeenCalledWith('g-inv', 'operate');
        });
        fireEvent.click(screen.getByTestId('remote-invite-reject-g-inv'));
        await waitFor(() => {
            expect(reject).toHaveBeenCalledWith('g-inv');
        });
        fireEvent.click(screen.getByTestId('remote-invite-ignore-g-inv'));
        await waitFor(() => {
            expect(ignore).toHaveBeenCalledWith('g-inv');
        });

        // Open remote desktop in windowed mode -> toggle fullscreen -> Escape restores window -> close
        fireEvent.click(screen.getByTestId('remote-open-peer-g-out'));
        const viewport = screen.getByTestId('remote-desktop-viewport');
        expect(viewport.getAttribute('data-fullscreen')).toBe('false');
        expect(viewport.getAttribute('data-mode')).toBe('operate');

        fireEvent.click(screen.getByTestId('remote-desktop-fullscreen-toggle'));
        expect(viewport.getAttribute('data-fullscreen')).toBe('true');

        fireEvent.keyDown(window, { key: 'Escape' });
        expect(viewport.getAttribute('data-fullscreen')).toBe('false');

        fireEvent.click(screen.getByTestId('remote-desktop-fullscreen-toggle'));
        expect(viewport.getAttribute('data-fullscreen')).toBe('true');
        fireEvent.click(screen.getByTestId('remote-desktop-fullscreen-toggle'));
        expect(viewport.getAttribute('data-fullscreen')).toBe('false');

        fireEvent.click(screen.getByTestId('remote-desktop-close'));
        expect(screen.queryByTestId('remote-desktop-viewport')).toBeNull();
    });
});

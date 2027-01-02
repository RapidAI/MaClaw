// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { RemoteControlPanel, type RemoteControlState } from '../RemoteControlPanel';

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: () => () => undefined,
    WindowFullscreen: () => undefined,
    WindowUnfullscreen: () => undefined,
    WindowIsFullscreen: () => Promise.resolve(false),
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
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('false');
        expect(document.activeElement).toBe(screen.getByTestId('remote-desktop-fs-reveal'));
        expect(screen.getByTestId('remote-desktop-fs-reveal')).toBeTruthy();

        fireEvent.click(screen.getByTestId('remote-desktop-fs-reveal'));
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('true');
        expect(screen.queryByTestId('remote-desktop-fs-reveal')).toBeNull();
        expect(screen.getByTestId('remote-desktop-fs-hide')).toBeTruthy();

        fireEvent.click(screen.getByTestId('remote-desktop-fs-hide'));
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('false');
        expect(screen.getByTestId('remote-desktop-fs-reveal')).toBeTruthy();

        fireEvent.keyDown(window, { key: 'Escape' });
        expect(viewport.getAttribute('data-fullscreen')).toBe('false');
        expect(screen.queryByTestId('remote-desktop-fs-reveal')).toBeNull();
        expect(document.activeElement).toBe(screen.getByTestId('remote-desktop-fullscreen-toggle'));

        fireEvent.click(screen.getByTestId('remote-desktop-fullscreen-toggle'));
        expect(viewport.getAttribute('data-fullscreen')).toBe('true');
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('false');
        fireEvent.click(screen.getByTestId('remote-desktop-fs-reveal'));
        fireEvent.click(screen.getByTestId('remote-desktop-fullscreen-toggle'));
        expect(viewport.getAttribute('data-fullscreen')).toBe('false');

        fireEvent.click(screen.getByTestId('remote-desktop-close'));
        expect(screen.queryByTestId('remote-desktop-viewport')).toBeNull();
    });

    it('reveals fullscreen toolbar on top-edge hover and auto-hides after mouse leaves', async () => {
        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-open-peer-g-out')).toBeTruthy();
        });
        fireEvent.click(screen.getByTestId('remote-open-peer-g-out'));

        const viewport = screen.getByTestId('remote-desktop-viewport');
        fireEvent.click(screen.getByTestId('remote-desktop-fullscreen-toggle'));
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('false');

        // Top-edge hover reveals the toolbar (reveal handle stays available before hover)
        expect(screen.getByTestId('remote-desktop-fs-reveal')).toBeTruthy();
        fireEvent.mouseEnter(screen.getByTestId('remote-desktop-fs-hotzone'));
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('true');

        const bar = viewport.querySelector('.rc-viewport__bar') as HTMLElement;
        expect(bar).toBeTruthy();
        fireEvent.mouseEnter(bar);
        fireEvent.mouseLeave(bar);

        await waitFor(() => {
            expect(viewport.getAttribute('data-fs-bar-open')).toBe('false');
        }, { timeout: 1200 });
        expect(screen.getByTestId('remote-desktop-fs-reveal')).toBeTruthy();

        // Mouse click on reveal handle must not pin focus inside the bar and block auto-hide
        fireEvent.click(screen.getByTestId('remote-desktop-fs-reveal'), { detail: 1 });
        expect(viewport.getAttribute('data-fs-bar-open')).toBe('true');
        fireEvent.mouseLeave(bar);
        await waitFor(() => {
            expect(viewport.getAttribute('data-fs-bar-open')).toBe('false');
        }, { timeout: 1200 });
    });

    it('validates empty invite input, clears error on typing, and supports manual refresh', async () => {
        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(listState).toHaveBeenCalledTimes(1);
        });

        // Empty submission shows validation error banner
        fireEvent.click(screen.getByTestId('remote-control-invite-submit'));
        expect(screen.getByTestId('remote-control-error')).toBeTruthy();
        expect(invite).not.toHaveBeenCalled();

        // Typing clears the validation error
        fireEvent.change(screen.getByTestId('remote-control-account-input'), { target: { value: 'a' } });
        expect(screen.queryByTestId('remote-control-error')).toBeNull();

        // Manual refresh reloads state
        fireEvent.click(screen.getByTestId('remote-control-refresh'));
        await waitFor(() => {
            expect(listState).toHaveBeenCalledTimes(2);
        });
    });

    it('closes active remote viewport automatically when its grant is revoked on refresh', async () => {
        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-open-peer-g-out')).toBeTruthy();
        });

        fireEvent.click(screen.getByTestId('remote-open-peer-g-out'));
        expect(screen.getByTestId('remote-desktop-viewport')).toBeTruthy();

        // Next refresh returns no grants (revoked remotely)
        listState.mockResolvedValueOnce({
            machine_id: 'm-self',
            grants: [],
            pending: [],
            invites: [],
            controlled: [],
        });
        fireEvent.click(screen.getByTestId('remote-control-refresh'));

        await waitFor(() => {
            expect(screen.queryByTestId('remote-desktop-viewport')).toBeNull();
        });
        expect(screen.getByTestId('remote-control-notice')).toBeTruthy();
    });

    it('appends view_only parameter to relative stream URLs and focuses viewport controls on open', async () => {
        const getStreamURL = vi.fn().mockResolvedValue('/remote/stream?token=abc');
        (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go.main.App.GetRemoteControlStreamURL = getStreamURL;
        listState.mockResolvedValueOnce({
            machine_id: 'm-self',
            grants: [{ id: 'g-view', account: 'viewer@example.com', permission: 'view', status: 'active', online: true }],
            pending: [],
            invites: [],
            controlled: [],
        });

        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-open-peer-g-view')).toBeTruthy();
        });

        fireEvent.click(screen.getByTestId('remote-open-peer-g-view'));
        expect(document.activeElement).toBe(screen.getByTestId('remote-desktop-fullscreen-toggle'));

        await waitFor(() => {
            const iframe = document.querySelector('iframe.rc-viewport__frame') as HTMLIFrameElement | null;
            expect(iframe).toBeTruthy();
            expect(iframe?.getAttribute('src')).toBe('/remote/stream?token=abc&view_only=1');
        });
    });

    it('shows from_machine instead of the target machine name/id on controlled and invite rows', async () => {
        listState.mockResolvedValueOnce({
            machine_id: 'm_54a1d16cb8a65504',
            grants: [],
            pending: [],
            invites: [{ id: 'rc_inv_1', permission: 'operate', status: 'pending', from_machine: 'znsoftpc-inv' }],
            controlled: [{
                id: 'rc_ctrl_1',
                machine_id: 'm_54a1d16cb8a65504',
                machine_name: 'DESKTOP-IOJ9BTN',
                from_machine: 'znsoftpc',
                permission: 'operate',
                status: 'active',
            }],
        });

        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-controlled-row-rc_ctrl_1')).toBeTruthy();
        });
        const ctrlRow = screen.getByTestId('remote-controlled-row-rc_ctrl_1');
        expect(ctrlRow.textContent).toContain('znsoftpc');
        expect(ctrlRow.textContent).not.toContain('DESKTOP-IOJ9BTN');
        expect(ctrlRow.textContent).not.toContain('m_54a1d16cb8a65504');

        const invRow = screen.getByTestId('remote-invite-row-rc_inv_1');
        expect(invRow.textContent).toContain('znsoftpc-inv');
        expect(invRow.textContent).not.toContain('rc_inv_1');
    });

    it('renders live desktop_frame images via RemoteControlOp and surfaces errors clearly', async () => {
        const remoteOp = vi.fn().mockResolvedValue(JSON.stringify({ jpeg_b64: 'aGVsbG8=', mime: 'image/jpeg', width: 1280, height: 720 }));
        const getStreamURL = vi.fn().mockResolvedValue('https://hub.mypapers.top/api/v1/desktop-handoff/tok/h264.html?proto=mrdp2&view_only=0');
        const app = (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go.main.App;
        app.RemoteControlOp = remoteOp;
        app.GetRemoteControlStreamURL = getStreamURL;

        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);
        await waitFor(() => {
            expect(screen.getByTestId('remote-open-peer-g-out')).toBeTruthy();
        });
        fireEvent.click(screen.getByTestId('remote-open-peer-g-out'));

        await waitFor(() => {
            const img = screen.getByTestId('remote-desktop-frame') as HTMLImageElement;
            expect(img.getAttribute('src')).toBe('data:image/jpeg;base64,aGVsbG8=');
        });
        expect(remoteOp).toHaveBeenCalledWith('g-out', 'desktop_frame', JSON.stringify({ max_width: 1920, quality: 82, mode: 'tiles', since_seq: 0, show_cursor: false }));
    });

    it('lists same-account other machines and allows direct selection alongside multiple cross-account machines', async () => {
        const listMachines = vi.fn().mockResolvedValue([
            { id: 'm-home', name: 'Home-PC', online: true },
            { id: 'm-lab', name: 'Lab-PC', online: false },
        ]);
        const grantSame = vi.fn().mockResolvedValue({
            id: 'g-home',
            machine_id: 'm-home',
            machine_name: 'Home-PC',
            permission: 'operate',
            status: 'active',
            same_account: true,
            online: true,
        });
        const app = (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go.main.App;
        app.ListRemoteControlMachines = listMachines;
        app.GrantRemoteControlSameAccount = grantSame;
        listState.mockResolvedValue({
            machine_id: 'm-self',
            grants: [
                { id: 'g-a', account: 'mayong@rapidai.tech', machine_id: 'm-a', machine_name: 'DESKTOP-A', permission: 'operate', status: 'active', online: true },
                { id: 'g-b', account: 'mayong@rapidai.tech', machine_id: 'm-b', machine_name: 'DESKTOP-B', permission: 'view', status: 'active', online: true },
            ],
            pending: [],
            invites: [],
            controlled: [],
        });

        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-control-own-machines-section')).toBeTruthy();
        });
        expect(screen.getByTestId('remote-own-machine-row-m-home').textContent).toContain('Home-PC');
        expect(screen.queryByTestId('remote-own-machine-row-m-lab')).toBeNull();
        expect(screen.getByTestId('remote-grant-row-g-a').textContent).toContain('DESKTOP-A');
        expect(screen.getByTestId('remote-grant-row-g-b').textContent).toContain('DESKTOP-B');

        // Checking "显示离线机器" reveals Lab-PC
        fireEvent.click(screen.getByTestId('remote-control-show-offline'));
        expect(screen.getByTestId('remote-own-machine-row-m-lab').textContent).toContain('Lab-PC');

        fireEvent.click(screen.getByTestId('remote-control-own-machine-m-home'));
        await waitFor(() => {
            expect(grantSame).toHaveBeenCalledWith('m-home', 'operate');
        });
        await waitFor(() => {
            expect(screen.getByTestId('remote-desktop-viewport')).toBeTruthy();
        });
    });

    it('paginates own devices at 18 per page and puts online devices first', async () => {
        const machines = Array.from({ length: 20 }, (_, i) => ({
            id: `m-${String(i + 1).padStart(2, '0')}`,
            name: `PC-${String(i + 1).padStart(2, '0')}`,
            online: i === 19, // last device is online -> should sort first on page 1
        }));
        const app = (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go.main.App;
        app.ListRemoteControlMachines = vi.fn().mockResolvedValue(machines);
        listState.mockResolvedValue({ machine_id: 'm-self', grants: [], pending: [], invites: [], controlled: [] });

        render(<RemoteControlPanel lang="zh-Hans" onBack={() => undefined} />);

        await waitFor(() => {
            expect(screen.getByTestId('remote-control-own-machines-section')).toBeTruthy();
        });
        // Default: only online PC-20 is shown
        expect(screen.getByTestId('remote-control-own-machines-grid').children.length).toBe(1);
        expect(screen.getByTestId('remote-control-own-machines-grid').children[0].textContent).toContain('PC-20');

        // Toggle "显示离线机器" -> shows all 20 across 2 pages (18 + 2)
        fireEvent.click(screen.getByTestId('remote-control-show-offline'));
        await waitFor(() => {
            expect(screen.getByTestId('remote-control-own-machines-pagination')).toBeTruthy();
        });
        const grid1 = screen.getByTestId('remote-control-own-machines-grid');
        expect(grid1.children.length).toBe(18);
        expect(grid1.children[0].textContent).toContain('PC-20');
        expect(screen.getByTestId('remote-control-own-machines-page-info').textContent).toContain('第 1 / 2 页 · 共 20 台');

        fireEvent.click(screen.getByTestId('remote-control-own-machines-next'));
        const grid2 = screen.getByTestId('remote-control-own-machines-grid');
        expect(grid2.children.length).toBe(2);
        expect(screen.getByTestId('remote-control-own-machines-page-info').textContent).toContain('第 2 / 2 页 · 共 20 台');
    });
});

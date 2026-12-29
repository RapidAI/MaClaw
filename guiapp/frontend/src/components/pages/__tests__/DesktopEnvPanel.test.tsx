// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DesktopEnvPanel } from '../DesktopEnvPanel';

type AppMock = {
    GetDesktopEnvStatus: ReturnType<typeof vi.fn>;
    SetDesktopEnvEnabled: ReturnType<typeof vi.fn>;
    RegisterDesktopEnv: ReturnType<typeof vi.fn>;
    VerifyDesktopEnvRegistration: ReturnType<typeof vi.fn>;
    AddDesktopEnvHub: ReturnType<typeof vi.fn>;
    RemoveDesktopEnvHub: ReturnType<typeof vi.fn>;
    ForceReleaseDesktopEnv: ReturnType<typeof vi.fn>;
};

function appMock(): AppMock {
    return (window as unknown as { go: { main: { App: AppMock } } }).go.main.App;
}

describe('desktop environment panel', () => {
    beforeEach(() => {
        (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go = {
            main: {
                App: {
                    GetDesktopEnvStatus: vi.fn().mockResolvedValue({
                        enabled: false,
                        status: 'offline',
                        hub_url: 'https://connected.example',
                        default_hub: 'https://connected.example',
                        account: 'alice@example.com',
                        mode: 'queue',
                    }),
                    SetDesktopEnvEnabled: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        hub_url: 'https://other.example',
                    }),
                    RegisterDesktopEnv: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        account: 'alice',
                    }),
                    VerifyDesktopEnvRegistration: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                    }),
                    AddDesktopEnvHub: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        default_hub: 'https://connected.example',
                        devices: [
                            { device: 'macos', hub_url: 'https://connected.example', account: 'alice@example.com', node_id: 'node-1', name: 'MyPC', online: true },
                            { device: 'macos', hub_url: 'https://hub-b.example', account: 'bob@hub-b.example', node_id: 'node-2', name: 'MyPC', online: true },
                        ],
                    }),
                    RemoveDesktopEnvHub: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        default_hub: 'https://connected.example',
                        devices: [
                            { device: 'macos', hub_url: 'https://connected.example', account: 'alice@example.com', node_id: 'node-1', name: 'MyPC', online: true },
                        ],
                    }),
                    ForceReleaseDesktopEnv: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        default_hub: 'https://connected.example',
                        occupied: false,
                        holder: '',
                        holder_hub: '',
                        devices: [
                            { device: 'macos', hub_url: 'https://connected.example', account: 'alice@example.com', node_id: 'node-1', name: 'MyPC', online: true },
                        ],
                    }),
                },
            },
        };
    });

    it('registers the account with the hub like a private bot', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const hub = await screen.findByTestId('desktop-env-hub');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        const account = screen.getByTestId('desktop-env-account');
        await waitFor(() => expect((account as HTMLInputElement).value).toBe('alice@example.com'));
        expect(account.closest('label')?.textContent || '').toContain('邮箱或手机号');
        /* The enrollment code is not needed for the hub this GUI is
         * registered with. A computer that is not registered yet has
         * nothing to cancel. */
        expect(screen.queryByTestId('desktop-env-code')).toBeNull();
        expect(screen.queryByTestId('desktop-env-unregister')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith('https://connected.example', 'alice@example.com', ['macos']));
        await waitFor(() => expect(screen.queryByTestId('desktop-env-register')).toBeNull());
        expect(screen.getByTestId('desktop-env-unregister')).toBeTruthy();
    });

    it('keeps a cleared account and hub when the status poll returns', async () => {
        vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
        try {
            render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
            const account = await screen.findByTestId('desktop-env-account');
            const hub = screen.getByTestId('desktop-env-hub');
            await waitFor(() => expect((account as HTMLInputElement).value).toBe('alice@example.com'));
            await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
            fireEvent.change(account, { target: { value: '' } });
            fireEvent.change(hub, { target: { value: '' } });
            await act(async () => {
                await vi.advanceTimersByTimeAsync(3000);
            });
            expect((account as HTMLInputElement).value).toBe('');
            expect((hub as HTMLInputElement).value).toBe('');
        } finally {
            vi.useRealTimers();
        }
    });

    it('fills the account once the signed-in address arrives', async () => {
        vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
        try {
            appMock().GetDesktopEnvStatus.mockResolvedValueOnce({
                enabled: false,
                status: 'offline',
                hub_url: 'https://connected.example',
                default_hub: 'https://connected.example',
                mode: 'queue',
            });
            render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
            const account = await screen.findByTestId('desktop-env-account');
            await waitFor(() => expect((account as HTMLInputElement).value).toBe(''));
            await act(async () => {
                await vi.advanceTimersByTimeAsync(3000);
            });
            await waitFor(() => expect((account as HTMLInputElement).value).toBe('alice@example.com'));
        } finally {
            vi.useRealTimers();
        }
    });

    it('drops a slow status that returns after a newer one', async () => {
        let resolveOld: (value: unknown) => void = () => undefined;
        const old = new Promise((resolve) => { resolveOld = resolve; });
        appMock().GetDesktopEnvStatus.mockReturnValueOnce(old).mockResolvedValue({
            enabled: false,
            status: 'offline',
            hub_url: 'https://connected.example',
            default_hub: 'https://connected.example',
            account: 'alice@example.com',
            verify_required: true,
            verify_sent_to: 'a***@example.com',
            mode: 'queue',
        });
        vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
        try {
            render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
            expect((await screen.findByTestId('desktop-env-verify-sent-to')).textContent).toContain('a***@example.com');
            await act(async () => {
                resolveOld({
                    enabled: false,
                    status: 'offline',
                    hub_url: 'https://old.example',
                    default_hub: 'https://old.example',
                    account: 'old@example.com',
                    mode: 'queue',
                });
                await Promise.resolve();
            });
            expect(screen.getByTestId('desktop-env-verify-sent-to').textContent).toContain('a***@example.com');
            expect((screen.getByTestId('desktop-env-hub') as HTMLInputElement).value).toBe('https://connected.example');
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not ask for an enrollment code before the hub is known', () => {
        appMock().GetDesktopEnvStatus.mockReturnValue(new Promise(() => undefined));
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect(screen.queryByTestId('desktop-env-code')).toBeNull();
    });

    it('treats a cleared hub as this GUI hub', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const hub = await screen.findByTestId('desktop-env-hub');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(hub, { target: { value: '' } });
        expect(screen.queryByTestId('desktop-env-code')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith('', 'alice@example.com', ['macos']));
    });

    it('treats the default port as this GUI hub', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const hub = await screen.findByTestId('desktop-env-hub');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(hub, { target: { value: 'https://connected.example:8443' } });
        expect(await screen.findByTestId('desktop-env-code')).toBeTruthy();
        fireEvent.change(hub, { target: { value: 'https://Connected.example:443/' } });
        expect(screen.queryByTestId('desktop-env-code')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith(
            'https://Connected.example:443/',
            'alice@example.com',
            ['macos'],
        ));
    });

    it('asks for an enrollment code only on another hub', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const hub = await screen.findByTestId('desktop-env-hub');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(hub, { target: { value: 'https://other.example' } });
        const code = await screen.findByTestId('desktop-env-code');
        fireEvent.change(code, { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().AddDesktopEnvHub).toHaveBeenCalledWith(
            'https://other.example',
            'alice@example.com',
            'aabbccddeeff0011',
            'macos',
        ));
    });

    it('finishes a registration the hub asked a verification code for', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: false,
            status: 'offline',
            hub_url: 'https://connected.example',
            default_hub: 'https://connected.example',
            account: 'alice@example.com',
            verify_required: true,
            verify_sent_to: 'a***@example.com',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-verify-sent-to')).textContent).toContain('a***@example.com');
        fireEvent.change(screen.getByTestId('desktop-env-verify-code'), { target: { value: '123456' } });
        fireEvent.click(screen.getByTestId('desktop-env-verify-submit'));
        await waitFor(() => expect(appMock().VerifyDesktopEnvRegistration).toHaveBeenCalledWith('123456'));
    });

    it('says the previous registration is still on the hub', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            hub_url: 'https://connected.example',
            default_hub: 'https://connected.example',
            account: 'alice@example.com',
            error: 'the previous registration of this computer is still on the hub',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-error')).textContent).toContain('这台电脑上一次的注册还留在 Hub 上。');
        expect(screen.getByTestId('desktop-env-unregister')).toBeTruthy();
        expect(screen.queryByTestId('desktop-env-register')).toBeNull();
    });

    it('translates a queued session and keeps the reason on the note', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            mode: 'queue',
            attach_mode: 'queued',
            session_user: 'console',
            session_id: '1',
            queue_reason: 'interactive session is already held; this edition will not launch another',
            gap: 'interactive session is already held; this edition will not launch another',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const session = await screen.findByTestId('desktop-env-session');
        expect(session.textContent).toContain('排队中');
        expect(session.textContent).not.toContain('interactive session');
        expect(screen.getByTestId('desktop-env-gap').textContent).toContain('不会再开一个');
    });

    it('keeps the verification code when registration fails', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: false,
            status: 'offline',
            hub_url: 'https://connected.example',
            default_hub: 'https://connected.example',
            account: 'alice@example.com',
            verify_required: true,
            verify_sent_to: 'a***@example.com',
            mode: 'queue',
        });
        appMock().VerifyDesktopEnvRegistration.mockRejectedValueOnce(new Error('the hub refused this registration'));
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const input = await screen.findByTestId('desktop-env-verify-code');
        fireEvent.change(input, { target: { value: '123456' } });
        fireEvent.click(screen.getByTestId('desktop-env-verify-submit'));
        await waitFor(() => expect(screen.getByTestId('desktop-env-error')).toBeTruthy());
        expect((screen.getByTestId('desktop-env-verify-code') as HTMLInputElement).value).toBe('123456');
    });

    it('offers the iOS Simulator only on a Mac with a booted simulator', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: false,
            status: 'offline',
            os: 'darwin',
            default_hub: 'https://connected.example',
            simulator_ok: false,
            simulator_reason: 'no booted iOS Simulator; start one in Simulator.app',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const picker = await screen.findByTestId('desktop-env-device-ios');
        expect((picker as HTMLInputElement).disabled).toBe(true);
    });

    it('does not list an iOS Simulator fault on a computer that is not a Mac', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            os: 'windows',
            mode: 'queue',
            simulator_ok: false,
            simulator_reason: 'iOS Simulator is only available on macOS',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect(await screen.findByTestId('desktop-env-connection')).toBeTruthy();
        expect(screen.queryByTestId('desktop-env-simulator')).toBeNull();
    });

    it('shows the missing tools hint without calling simctl', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: false,
            status: 'offline',
            os: 'darwin',
            simulator_ok: false,
            simulator_reason: 'Xcode command line tools are missing (xcrun simctl)',
        });
        render(<DesktopEnvPanel lang="en" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-simulator')).textContent).toContain('xcrun simctl');
    });

    it('translates a missing booted simulator for Chinese', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            simulator_ok: false,
            simulator_reason: 'no booted iOS Simulator; start one in Simulator.app',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-simulator')).textContent).toContain('没有已启动的 iOS 模拟器');
    });

    it('lists the registered computers and unregisters them', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            default_hub: 'https://connected.example',
            account: 'alice',
            devices: [
                { device: 'macos', node_id: 'node-1', name: 'MyMac', online: true },
                { device: 'ios_simulator', node_id: 'node-2', name: 'MyMac · iOS 模拟器', online: false },
            ],
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const list = await screen.findByTestId('desktop-env-devices');
        expect(list.textContent || '').toContain('MyMac');
        expect(list.textContent || '').toContain('iOS 模拟器');
        expect(screen.getByTestId('desktop-env-connection').textContent).toContain('在线');
        expect(screen.getByTestId('desktop-env-device-macos').textContent).toContain('在线');
        expect(screen.getByTestId('desktop-env-device-ios_simulator').textContent).toContain('离线');
        fireEvent.click(screen.getByTestId('desktop-env-unregister'));
        await waitFor(() => expect(appMock().SetDesktopEnvEnabled).toHaveBeenCalledWith(false, 'https://connected.example', ''));
    });

    it('adds a second Hub, removes a single Hub, and force-releases an active holder', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'occupied',
            hub_url: 'https://connected.example',
            default_hub: 'https://connected.example',
            account: 'alice@example.com',
            occupied: true,
            holder: 'bot-alpha',
            holder_hub: 'https://connected.example',
            devices: [
                { device: 'macos', hub_url: 'https://connected.example', account: 'alice@example.com', node_id: 'node-1', name: 'MyPC', online: true },
            ],
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);

        // Holder row shows both bot and hub, plus force-release button.
        const holderRow = await screen.findByTestId('desktop-env-holder-row');
        expect(holderRow.textContent || '').toContain('bot-alpha');
        expect(holderRow.textContent || '').toContain('https://connected.example');
        fireEvent.click(screen.getByTestId('desktop-env-force-release'));
        await waitFor(() => expect(appMock().ForceReleaseDesktopEnv).toHaveBeenCalledTimes(1));

        // Typing another Hub URL reveals enroll code + Add this Hub button.
        const hubInput = screen.getByTestId('desktop-env-hub');
        const acctInput = screen.getByTestId('desktop-env-account');
        fireEvent.change(hubInput, { target: { value: 'https://hub-b.example' } });
        fireEvent.change(acctInput, { target: { value: 'bob@hub-b.example' } });
        const codeInput = await screen.findByTestId('desktop-env-code');
        fireEvent.change(codeInput, { target: { value: 'CODE-HUB-B' } });
        fireEvent.click(screen.getByTestId('desktop-env-add-hub'));
        await waitFor(() => expect(appMock().AddDesktopEnvHub).toHaveBeenCalledWith(
            'https://hub-b.example',
            'bob@hub-b.example',
            'CODE-HUB-B',
            'macos',
        ));

        // Both Hubs appear in the device list with per-Hub Remove buttons.
        const removeButtons = await screen.findAllByTestId('desktop-env-remove-hub');
        expect(removeButtons.length).toBe(2);
        fireEvent.click(removeButtons[1]);
        await waitFor(() => expect(appMock().RemoveDesktopEnvHub).toHaveBeenCalledWith('https://hub-b.example', 'macos'));
    });

});

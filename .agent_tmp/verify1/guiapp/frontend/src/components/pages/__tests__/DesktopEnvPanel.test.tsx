// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DesktopEnvPanel } from '../DesktopEnvPanel';

type AppMock = {
    GetDesktopEnvStatus: ReturnType<typeof vi.fn>;
    SetDesktopEnvEnabled: ReturnType<typeof vi.fn>;
    RegisterDesktopEnv: ReturnType<typeof vi.fn>;
    VerifyDesktopEnvRegistration: ReturnType<typeof vi.fn>;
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
        /* The enrollment code is not needed for the hub this GUI is
         * registered with. */
        expect(screen.queryByTestId('desktop-env-code')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith('https://connected.example', 'alice@example.com', ['macos']));
    });

    it('asks for an enrollment code only on another hub', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const hub = await screen.findByTestId('desktop-env-hub');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(hub, { target: { value: 'https://other.example' } });
        const code = await screen.findByTestId('desktop-env-code');
        fireEvent.change(code, { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().SetDesktopEnvEnabled).toHaveBeenCalledWith(true, 'https://other.example', 'aabbccddeeff0011'));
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

    it('shows why the iOS Simulator target is unavailable', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            mode: 'queue',
            simulator_ok: false,
            simulator_reason: 'iOS Simulator is only available on macOS',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-simulator')).textContent || '').toContain('iOS 模拟器只在 macOS 上可用');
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
                { device: 'ios_simulator', node_id: 'node-2', name: 'MyMac · iOS 模拟器', online: true },
            ],
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const list = await screen.findByTestId('desktop-env-devices');
        expect(list.textContent || '').toContain('MyMac');
        expect(list.textContent || '').toContain('iOS 模拟器');
        fireEvent.click(screen.getByTestId('desktop-env-unregister'));
        await waitFor(() => expect(appMock().SetDesktopEnvEnabled).toHaveBeenCalledWith(false, 'https://connected.example', ''));
    });

});

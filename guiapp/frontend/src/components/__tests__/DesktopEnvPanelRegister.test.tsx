// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DesktopEnvPanel } from '../pages/DesktopEnvPanel';

type AppMock = {
    GetDesktopEnvStatus: ReturnType<typeof vi.fn>;
    SetDesktopEnvEnabled: ReturnType<typeof vi.fn>;
    RegisterDesktopEnv: ReturnType<typeof vi.fn>;
    VerifyDesktopEnvRegistration: ReturnType<typeof vi.fn>;
};

function appMock(): AppMock {
    return (window as unknown as { go: { main: { App: AppMock } } }).go.main.App;
}

describe('desktop environment registration', () => {
    beforeEach(() => {
        (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go = {
            main: {
                App: {
                    GetDesktopEnvStatus: vi.fn().mockResolvedValue({
                        enabled: false,
                        status: 'offline',
                        os: 'darwin',
                        default_hub: 'https://connected.example',
                        account: 'alice@example.com',
                        simulator_ok: true,
                        simulator_name: 'iPhone 15',
                        mode: 'queue',
                    }),
                    SetDesktopEnvEnabled: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                    RegisterDesktopEnv: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                    VerifyDesktopEnvRegistration: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                },
            },
        };
    });

    it('registers the macOS console and the iOS Simulator as two computers', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const simulator = await screen.findByTestId('desktop-env-device-ios');
        expect((simulator as HTMLInputElement).disabled).toBe(false);
        const picker = await screen.findByTestId('desktop-env-devices-picker');
        expect(picker.textContent || '').toContain('macOS 本机');
        fireEvent.click(simulator);
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith('https://connected.example', 'alice@example.com', ['macos', 'ios_simulator']));
    });

    /* Only a Mac has two computers to pick from. Every other platform has
     * this machine's own screen and nothing else. */
    it('offers only this computer on a platform that is not a Mac', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: false,
            status: 'offline',
            os: 'windows',
            default_hub: 'https://connected.example',
            account: 'alice@example.com',
            simulator_ok: false,
            simulator_reason: 'iOS Simulator is only available on macOS',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const picker = await screen.findByTestId('desktop-env-devices-picker');
        expect(picker.textContent || '').toContain('这台电脑');
        expect(picker.textContent || '').not.toContain('macOS');
        expect(picker.textContent || '').not.toContain('iOS 模拟器');
        expect(screen.queryByTestId('desktop-env-device-ios')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith('https://connected.example', 'alice@example.com', ['macos']));
    });

    it('registers the account the user typed', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const account = await screen.findByTestId('desktop-env-account');
        fireEvent.change(account, { target: { value: 'bob@example.com' } });
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        await waitFor(() => expect(appMock().RegisterDesktopEnv).toHaveBeenCalledWith('https://connected.example', 'bob@example.com', ['macos']));
    });

    it('explains a refused account', async () => {
        appMock().RegisterDesktopEnv.mockRejectedValue(new Error('this account is not on this hub'));
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        await screen.findByTestId('desktop-env-register');
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        const alert = await screen.findByTestId('desktop-env-error');
        expect(alert.textContent || '').toContain('该账号不在此 Hub 上');
    });

    it('explains a registration code that belongs to another computer', async () => {
        appMock().RegisterDesktopEnv.mockRejectedValue(new Error('this registration code is for another computer'));
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        await screen.findByTestId('desktop-env-register');
        fireEvent.click(screen.getByTestId('desktop-env-register'));
        const alert = await screen.findByTestId('desktop-env-error');
        expect(alert.textContent || '').toContain('这个注册码属于另一台电脑');
    });

});

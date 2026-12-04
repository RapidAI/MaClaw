// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DesktopEnvPanel } from '../DesktopEnvPanel';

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
                        mode: 'queue',
                    }),
                    SetDesktopEnvEnabled: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        hub_url: 'https://other.example',
                    }),
                },
            },
        };
    });

    it('prefills the registered hub and sends a one-time code', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const hub = await screen.findByTestId('desktop-env-hub');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(hub, { target: { value: 'https://other.example' } });
        fireEvent.change(screen.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByTestId('desktop-env-enabled'));
        await waitFor(() => expect((window as unknown as { go: { main: { App: { SetDesktopEnvEnabled: ReturnType<typeof vi.fn> } } } }).go.main.App.SetDesktopEnvEnabled).toHaveBeenCalledWith(true, 'https://other.example', 'aabbccddeeff0011'));
    });

    it('shows why the iOS Simulator target is unavailable', async () => {
        const app = (window as unknown as { go: { main: { App: { GetDesktopEnvStatus: ReturnType<typeof vi.fn> } } } }).go.main.App;
        app.GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            mode: 'queue',
            simulator_ok: false,
            simulator_reason: 'iOS Simulator is only available on macOS',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-simulator')).textContent).toContain('iOS Simulator is only available on macOS');
    });

    it('shows the missing tools hint without calling simctl', async () => {
        const app = (window as unknown as { go: { main: { App: { GetDesktopEnvStatus: ReturnType<typeof vi.fn> } } } }).go.main.App;
        app.GetDesktopEnvStatus.mockResolvedValue({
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
        const app = (window as unknown as { go: { main: { App: { GetDesktopEnvStatus: ReturnType<typeof vi.fn> } } } }).go.main.App;
        app.GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            simulator_ok: false,
            simulator_reason: 'no booted iOS Simulator; start one in Simulator.app',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        expect((await screen.findByTestId('desktop-env-simulator')).textContent).toContain('没有已启动的 iOS 模拟器');
    });
});

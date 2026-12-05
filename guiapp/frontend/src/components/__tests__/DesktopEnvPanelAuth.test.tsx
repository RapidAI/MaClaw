// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DesktopEnvPanel } from '../pages/DesktopEnvPanel';

type AppMock = {
    GetDesktopEnvStatus: ReturnType<typeof vi.fn>;
    SetDesktopEnvEnabled: ReturnType<typeof vi.fn>;
    RegisterDesktopEnv: ReturnType<typeof vi.fn>;
    VerifyDesktopEnvRegistration: ReturnType<typeof vi.fn>;
    ResolveDesktopEnvAuth: ReturnType<typeof vi.fn>;
};

function appMock(): AppMock {
    return (window as unknown as { go: { main: { App: AppMock } } }).go.main.App;
}

describe('desktop environment authorization request', () => {
    beforeEach(() => {
        (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go = {
            main: {
                App: {
                    GetDesktopEnvStatus: vi.fn().mockResolvedValue({
                        enabled: true,
                        status: 'online',
                        default_hub: 'https://connected.example',
                        account: 'alice@example.com',
                        mode: 'queue',
                    }),
                    SetDesktopEnvEnabled: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                    RegisterDesktopEnv: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                    VerifyDesktopEnvRegistration: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                    ResolveDesktopEnvAuth: vi.fn().mockResolvedValue({ enabled: true, status: 'online' }),
                },
            },
        };
    });

    it('shows what the bot asks the person to authorize', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            auth_required: true,
            auth_request_id: 'req-1',
            auth_title: 'Install the driver',
            auth_reason: 'the installer needs an administrator password',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        const block = await screen.findByTestId('desktop-env-auth');
        expect(block.textContent || '').toContain('需要人工授权');
        expect(screen.getByTestId('desktop-env-auth-reason').textContent || '').toContain('administrator password');
        expect(screen.getByTestId('desktop-env-auth-title').textContent || '').toContain('Install the driver');
    });

    it('carries the answer of the person back to the bot', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            auth_required: true,
            auth_request_id: 'req-1',
            auth_reason: 'needs a password',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        fireEvent.click(await screen.findByTestId('desktop-env-auth-grant'));
        await waitFor(() => expect(appMock().ResolveDesktopEnvAuth).toHaveBeenCalledWith('req-1', true));
    });

    it('can decline the request', async () => {
        appMock().GetDesktopEnvStatus.mockResolvedValue({
            enabled: true,
            status: 'online',
            auth_required: true,
            auth_request_id: 'req-1',
            auth_reason: 'needs a password',
            mode: 'queue',
        });
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        fireEvent.click(await screen.findByTestId('desktop-env-auth-deny'));
        await waitFor(() => expect(appMock().ResolveDesktopEnvAuth).toHaveBeenCalledWith('req-1', false));
    });

    it('shows nothing when no bot asks', async () => {
        render(<DesktopEnvPanel lang="zh" onBack={() => undefined} />);
        await screen.findByTestId('desktop-env-register');
        expect(screen.queryByTestId('desktop-env-auth')).toBeNull();
    });
});

// @vitest-environment jsdom
import { fireEvent, render as rtlRender, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DialogProvider } from '../../CustomDialog';
import { UtilitiesPage } from '../UtilitiesPage';

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => vi.fn()),
    BrowserOpenURL: vi.fn(),
    ClipboardSetText: vi.fn(),
}));

const render = (ui: React.ReactElement) => rtlRender(<DialogProvider>{ui}</DialogProvider>);

describe('bot and MaClawSrv install', () => {
    beforeEach(() => {
        (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go = {
            main: {
                App: {
                    LoadConfig: vi.fn().mockResolvedValue({ remote_hub_url: 'https://connected.example' }),
                    ListBotNodes: vi.fn().mockResolvedValue([]),
                    DeployBotNode: vi.fn().mockResolvedValue({ id: 'bn_1', status: 'deploying' }),
                },
            },
        };
    });

    it('asks for the Hub and can register a public node', async () => {
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        expect(screen.getByRole('heading', { name: 'MBot及MaClawSrv安装' })).toBeTruthy();
        const hub = await screen.findByPlaceholderText('https://hub.example.com');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(hub, { target: { value: 'https://new-hub.example' } });
        fireEvent.click(screen.getByRole('radio', { name: '公网' }));
        fireEvent.change(screen.getByPlaceholderText('https://desktop.example.com'), { target: { value: 'https://desktop.example' } });
        fireEvent.change(screen.getByPlaceholderText('例如 192.168.1.20'), { target: { value: '203.0.113.20' } });
        const user = screen.getByRole('textbox', { name: 'SSH 用户' });
        fireEvent.change(user, { target: { value: 'root' } });
        fireEvent.change(screen.getByLabelText('SSH 密码'), { target: { value: 'secret' } });
        fireEvent.change(screen.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByRole('button', { name: '确认安装并注册' }));
        await waitFor(() => expect((window as unknown as { go: { main: { App: { DeployBotNode: ReturnType<typeof vi.fn> } } } }).go.main.App.DeployBotNode).toHaveBeenCalledWith(expect.objectContaining({
            host: '203.0.113.20',
            hub_url: 'https://new-hub.example',
            access: 'public',
            public_url: 'https://desktop.example',
            enroll_code: 'aabbccddeeff0011',
        })));
    });

    it('can switch a failed private node to public on retry', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ListBotNodes.mockResolvedValue([{
            id: 'bn_failed',
            name: 'lab',
            host: '203.0.113.20',
            port: 22,
            user: 'root',
            hub_url: 'https://old-hub.example',
            status: 'failed',
            public: false,
        }]);
        app.RegisterBotNode = vi.fn().mockResolvedValue({ id: 'bn_failed', status: 'registering' });
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        const retry = await screen.findByRole('button', { name: '用新码注册' });
        const form = retry.closest('form');
        if (!form) throw new Error('retry form missing');
        const view = within(form);
        fireEvent.change(view.getByLabelText('Hub 地址'), { target: { value: 'https://new-hub.example' } });
        fireEvent.click(view.getByRole('radio', { name: '公网' }));
        fireEvent.change(view.getByLabelText('对外地址'), { target: { value: 'https://desktop.example/desk' } });
        fireEvent.change(view.getByLabelText('SSH 密码'), { target: { value: 'secret' } });
        fireEvent.change(view.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(retry);
        await waitFor(() => expect(app.RegisterBotNode).toHaveBeenCalledWith(expect.objectContaining({
            id: 'bn_failed',
            hub_url: 'https://new-hub.example',
            access: 'public',
            public_url: 'https://desktop.example/desk',
            enroll_code: 'aabbccddeeff0011',
            password: 'secret',
        })));
    });
});

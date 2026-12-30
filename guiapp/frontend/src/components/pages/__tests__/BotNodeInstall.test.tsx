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
                    ProbeBotNodeSrv: vi.fn().mockResolvedValue({ installed: false, active: false, version: '', has_secret: false, has_token_secret: false, data_root: '', node_id: '', desktopd: false }),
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
        expect((screen.getByLabelText('管理员用户名') as HTMLInputElement).value).toBe('admin');
        fireEvent.change(screen.getByLabelText('管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(screen.getByLabelText('再输入一次管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(screen.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByRole('button', { name: '确认安装并注册' }));
        await waitFor(() => expect((window as unknown as { go: { main: { App: { DeployBotNode: ReturnType<typeof vi.fn> } } } }).go.main.App.DeployBotNode).toHaveBeenCalledWith(expect.objectContaining({
            host: '203.0.113.20',
            hub_url: 'https://new-hub.example',
            access: 'public',
            public_url: 'https://desktop.example',
            enroll_code: 'aabbccddeeff0011',
            admin_user: 'admin',
            admin_password: 'admin-pass-1',
            admin_password_confirm: 'admin-pass-1',
        })));
    });

    it('reuses the MaClawSrv already installed on the machine', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ProbeBotNodeSrv.mockResolvedValue({
            installed: true,
            active: true,
            version: '12898',
            has_secret: true,
            has_token_secret: true,
            data_root: '/var/lib/maclaw/srv',
            node_id: '',
            desktopd: true,
        });
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        await screen.findByPlaceholderText('https://hub.example.com');
        fireEvent.change(screen.getByPlaceholderText('例如 192.168.1.20'), { target: { value: '203.0.113.20' } });
        fireEvent.change(screen.getByRole('textbox', { name: 'SSH 用户' }), { target: { value: 'root' } });
        fireEvent.change(screen.getByLabelText('SSH 密码'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: '检测这台机器' }));
        expect(await screen.findByText(/这台机器已经跑着 MaClawSrv/)).toBeTruthy();
        fireEvent.click(screen.getByRole('radio', { name: '用本机已装的 MaClawSrv' }));
        fireEvent.change(screen.getByLabelText('管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(screen.getByLabelText('再输入一次管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(screen.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByRole('button', { name: '确认安装并注册' }));
        await waitFor(() => expect(app.DeployBotNode).toHaveBeenCalledWith(expect.objectContaining({
            srv_source: 'existing',
            with_srv: true,
        })));
        expect(app.ProbeBotNodeSrv).toHaveBeenCalledWith('203.0.113.20', 22, 'root', 'secret');
    });

    it('asks for the admin password twice before installing', async () => {
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        const hub = await screen.findByPlaceholderText('https://hub.example.com');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(screen.getByPlaceholderText('例如 192.168.1.20'), { target: { value: '203.0.113.20' } });
        fireEvent.change(screen.getByRole('textbox', { name: 'SSH 用户' }), { target: { value: 'root' } });
        fireEvent.change(screen.getByLabelText('SSH 密码'), { target: { value: 'secret' } });
        fireEvent.change(screen.getByLabelText('管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(screen.getByLabelText('再输入一次管理员密码'), { target: { value: 'admin-pass-2' } });
        fireEvent.change(screen.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByRole('button', { name: '确认安装并注册' }));
        expect(await screen.findByRole('alert')).toHaveProperty('textContent', '两次输入的管理员密码不一致');
        expect((window as unknown as { go: { main: { App: { DeployBotNode: ReturnType<typeof vi.fn> } } } }).go.main.App.DeployBotNode).not.toHaveBeenCalled();
    });

    it('rejects an admin password bcrypt cannot store', async () => {
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        const hub = await screen.findByPlaceholderText('https://hub.example.com');
        await waitFor(() => expect((hub as HTMLInputElement).value).toBe('https://connected.example'));
        fireEvent.change(screen.getByPlaceholderText('例如 192.168.1.20'), { target: { value: '203.0.113.20' } });
        fireEvent.change(screen.getByRole('textbox', { name: 'SSH 用户' }), { target: { value: 'root' } });
        fireEvent.change(screen.getByLabelText('SSH 密码'), { target: { value: 'secret' } });
        const long = '密'.repeat(25);
        fireEvent.change(screen.getByLabelText('管理员密码'), { target: { value: long } });
        fireEvent.change(screen.getByLabelText('再输入一次管理员密码'), { target: { value: long } });
        fireEvent.change(screen.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(screen.getByRole('button', { name: '确认安装并注册' }));
        expect(await screen.findByRole('alert')).toHaveProperty('textContent', '管理员密码不能超过 72 个字节');
        expect((window as unknown as { go: { main: { App: { DeployBotNode: ReturnType<typeof vi.fn> } } } }).go.main.App.DeployBotNode).not.toHaveBeenCalled();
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
        fireEvent.change(view.getByLabelText('管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(view.getByLabelText('再输入一次管理员密码'), { target: { value: 'admin-pass-1' } });
        fireEvent.change(view.getByLabelText('注册码'), { target: { value: 'aabbccddeeff0011' } });
        fireEvent.click(retry);
        await waitFor(() => expect(app.RegisterBotNode).toHaveBeenCalledWith(expect.objectContaining({
            id: 'bn_failed',
            hub_url: 'https://new-hub.example',
            access: 'public',
            public_url: 'https://desktop.example/desk',
            enroll_code: 'aabbccddeeff0011',
            password: 'secret',
            admin_user: 'admin',
            admin_password: 'admin-pass-1',
            admin_password_confirm: 'admin-pass-1',
        })));
    });

    it('retries admin setup after the node is registered', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ListBotNodes.mockResolvedValue([{
            id: 'bn_init',
            host: '203.0.113.20',
            port: 22,
            user: 'root',
            status: 'failed',
            node_id: 'node-1',
            with_srv: true,
            admin_user: 'ops',
            message: '已注册到 Hub。MaClawSrv还没有起来，管理员账号没有初始化',
        }]);
        app.InitBotNodeAdmin = vi.fn().mockResolvedValue({ id: 'bn_init', status: 'registering' });
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        const button = await screen.findByRole('button', { name: '初始化管理员' });
        const form = button.closest('form');
        if (!form) throw new Error('init form missing');
        const view = within(form);
        expect((view.getByLabelText('管理员用户名') as HTMLInputElement).value).toBe('ops');
        fireEvent.change(view.getByLabelText('SSH 密码'), { target: { value: 'secret' } });
        fireEvent.change(view.getByLabelText('管理员密码'), { target: { value: 'admin-pass-10' } });
        fireEvent.change(view.getByLabelText('再输入一次管理员密码'), { target: { value: 'admin-pass-10' } });
        fireEvent.click(button);
        await waitFor(() => expect(app.InitBotNodeAdmin).toHaveBeenCalledWith(expect.objectContaining({
            id: 'bn_init',
            password: 'secret',
            admin_user: 'ops',
            admin_password: 'admin-pass-10',
            admin_password_confirm: 'admin-pass-10',
        })));
    });

    it('shows admin initialization as its own step', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ListBotNodes.mockResolvedValue([{
            id: 'bn_busy',
            host: '203.0.113.20',
            port: 22,
            user: 'root',
            status: 'initializing',
            node_id: 'node-1',
            admin_user: 'admin',
        }]);
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        expect(await screen.findByText('正在初始化管理员')).toBeTruthy();
        expect(screen.queryByRole('button', { name: '初始化管理员' })).toBeNull();
        expect(screen.queryByRole('button', { name: '更新' })).toBeNull();
        expect(screen.queryByRole('button', { name: '删除' })).toBeNull();
    });

    it('lets an installed private bot node trigger an agent update', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ListBotNodes.mockResolvedValue([{
            id: 'bn_ready',
            name: '奇安信内网',
            host: '10.58.34.75',
            port: 22,
            user: 'mayong',
            hub_url: 'https://hub.maclaw.top',
            node_id: '091b87794ad36187a8f1fe5cf35b1a13',
            with_srv: true,
            admin_user: 'admin',
            admin_ready: true,
            status: 'ready',
            public: false,
            message: '已安装并注册到 Hub，管理员账号已初始化',
        }]);
        app.UpgradeBotNode = vi.fn().mockResolvedValue({ id: 'bn_ready', status: 'upgrading' });
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        const updateBtn = await screen.findByRole('button', { name: '更新' });
        fireEvent.click(updateBtn);
        const confirmBtn = await screen.findByRole('button', { name: '确认更新' });
        const form = confirmBtn.closest('form');
        if (!form) throw new Error('upgrade form missing');
        const view = within(form);
        fireEvent.change(view.getByLabelText('SSH 密码'), { target: { value: 'ssh-pass' } });
        fireEvent.click(confirmBtn);
        await waitFor(() => expect(app.UpgradeBotNode).toHaveBeenCalledWith({
            id: 'bn_ready',
            password: 'ssh-pass',
        }));
    });

    it('shows upgrading status and hides footer actions while updating', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ListBotNodes.mockResolvedValue([{
            id: 'bn_upg',
            name: '奇安信内网',
            host: '10.58.34.75',
            port: 22,
            user: 'mayong',
            node_id: '091b87794ad36187a8f1fe5cf35b1a13',
            status: 'upgrading',
            message: 'agent 正在更新节点软件',
        }]);
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        expect(await screen.findByText('正在更新')).toBeTruthy();
        expect(screen.queryByRole('button', { name: '更新' })).toBeNull();
        expect(screen.queryByRole('button', { name: '删除' })).toBeNull();
    });

    it('shows upgrade error inline inside the record upgrade form', async () => {
        const app = (window as unknown as { go: { main: { App: Record<string, ReturnType<typeof vi.fn>> } } }).go.main.App;
        app.ListBotNodes.mockResolvedValue([{
            id: 'bn_err',
            name: '奇安信内网',
            host: '10.58.34.75',
            port: 22,
            user: 'mayong',
            node_id: '091b87794ad36187a8f1fe5cf35b1a13',
            status: 'ready',
        }]);
        app.UpgradeBotNode = vi.fn().mockRejectedValue(new Error('SSH 连接失败: auth failed'));
        render(<UtilitiesPage lang="zh" mode="tools" active />);
        fireEvent.click(screen.getByTestId('utilities-bot-node-card'));
        fireEvent.click(await screen.findByRole('button', { name: '更新' }));
        const confirmBtn = await screen.findByRole('button', { name: '确认更新' });
        const form = confirmBtn.closest('form');
        if (!form) throw new Error('upgrade form missing');
        const view = within(form);
        fireEvent.change(view.getByLabelText('SSH 密码'), { target: { value: 'wrong-pass' } });
        fireEvent.click(confirmBtn);
        expect(await view.findByRole('alert')).toHaveProperty('textContent', 'SSH 连接失败: auth failed');
    });
});

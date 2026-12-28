// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const listPlugins = vi.hoisted(() => vi.fn());
const listCatalog = vi.hoisted(() => vi.fn());
const installPlugin = vi.hoisted(() => vi.fn());
const confirmTrust = vi.hoisted(() => vi.fn());
const purchaseCatalog = vi.hoisted(() => vi.fn());
const installCatalog = vi.hoisted(() => vi.fn());
const confirmCatalog = vi.hoisted(() => vi.fn());
const showConfirm = vi.hoisted(() => vi.fn());
const enablePlugin = vi.hoisted(() => vi.fn());
const getSettings = vi.hoisted(() => vi.fn());
const saveSettings = vi.hoisted(() => vi.fn());
const testPluginDir = vi.hoisted(() => vi.fn());

vi.mock('../../../wailsjs/go/main/App', () => ({
    ListGoPlugins: (...args: unknown[]) => listPlugins(...args),
    ListGoPluginCatalog: (...args: unknown[]) => listCatalog(...args),
    InstallGoPlugin: (...args: unknown[]) => installPlugin(...args),
    ConfirmGoPluginTrust: (...args: unknown[]) => confirmTrust(...args),
    PurchaseGoPlugin: (...args: unknown[]) => purchaseCatalog(...args),
    InstallGoPluginFromCatalog: (...args: unknown[]) => installCatalog(...args),
    ConfirmGoPluginCatalog: (...args: unknown[]) => confirmCatalog(...args),
    EnableGoPlugin: (...args: unknown[]) => enablePlugin(...args),
    DisableGoPlugin: vi.fn().mockResolvedValue({}),
    RebuildGoPlugin: vi.fn().mockResolvedValue({}),
    RemoveGoPlugin: vi.fn().mockResolvedValue({}),
    TailGoPluginLog: vi.fn().mockResolvedValue(''),
    OpenGoPluginDir: vi.fn().mockResolvedValue(undefined),
    OpenGoPluginUserDir: vi.fn().mockResolvedValue(undefined),
    SelectGoPluginZip: vi.fn().mockResolvedValue(''),
    SelectProjectDir: vi.fn().mockResolvedValue(''),
    GetGoPluginSettings: (...args: unknown[]) => getSettings(...args),
    SaveGoPluginSettings: (...args: unknown[]) => saveSettings(...args),
    TestGoPluginDir: (...args: unknown[]) => testPluginDir(...args),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => () => {}),
}));

vi.mock('../CustomDialog', () => ({
    useDialog: () => ({ showConfirm, showAlert: vi.fn(), showPrompt: vi.fn() }),
}));

import { PluginManagementPanel } from './PluginManagementPanel';
import { PluginsPage } from '../pages/PluginsPage';

beforeEach(() => {
    listPlugins.mockReset();
    listPlugins.mockResolvedValue([]);
    listCatalog.mockReset();
    listCatalog.mockResolvedValue([]);
    installPlugin.mockReset();
    confirmTrust.mockReset();
    confirmTrust.mockResolvedValue({});
    purchaseCatalog.mockReset();
    purchaseCatalog.mockResolvedValue({});
    installCatalog.mockReset();
    installCatalog.mockResolvedValue({});
    confirmCatalog.mockReset();
    confirmCatalog.mockResolvedValue({});
    showConfirm.mockReset();
    showConfirm.mockResolvedValue(false);
    enablePlugin.mockReset();
    enablePlugin.mockResolvedValue({});
    getSettings.mockReset();
    saveSettings.mockReset();
    testPluginDir.mockReset();
});

describe('PluginManagementPanel', () => {
    it('shows the empty plugins page and an install action', async () => {
        render(<PluginsPage />);
        expect(document.querySelector('.plugins-page')).toBeTruthy();
        expect(await screen.findByTestId('plugins-empty')).toBeTruthy();
        expect(screen.getByText('还没有插件。')).toBeTruthy();
        expect(screen.getAllByRole('button', { name: '安装' }).length).toBeGreaterThan(0);
        expect(screen.queryByText('还没有技能')).toBeNull();
    });

    it('新建插件 hands off to the host callback that seeds the plugin-author task', async () => {
        const onNewPluginTask = vi.fn();
        render(<PluginsPage onNewPluginTask={onNewPluginTask} />);
        fireEvent.click(screen.getByTestId('plugins-new-task'));
        expect(onNewPluginTask).toHaveBeenCalledTimes(1);
        // The panel's async list load resolves after the click; flush it inside act.
        await act(async () => {});
    });

    it('opens 安装 as a modal dialog and closes it on cancel', async () => {
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-install'));
        const dialog = screen.getByTestId('plugins-install-dialog');
        expect(dialog.getAttribute('role')).toBe('dialog');
        expect(dialog.getAttribute('aria-modal')).toBe('true');
        expect(dialog.closest('.plg-installer-backdrop')).toBeTruthy();
        expect(screen.queryByTestId('plugins-empty')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: '取消' }));
        await waitFor(() => expect(screen.queryByTestId('plugins-install-dialog')).toBeNull());
    });

    it('closes the install dialog when the press starts and ends on the backdrop', async () => {
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-install'));
        const backdrop = screen.getByTestId('plugins-install-dialog').closest('.plg-installer-backdrop') as HTMLElement;
        fireEvent.mouseDown(backdrop);
        fireEvent.click(backdrop);
        await waitFor(() => expect(screen.queryByTestId('plugins-install-dialog')).toBeNull());
    });

    it('reports an install failure inside the dialog and keeps it open', async () => {
        installPlugin.mockResolvedValue({ error: '编译失败：找不到 go.mod' });
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-install'));
        fireEvent.change(screen.getByTestId('plugins-source-path'), { target: { value: 'D:\\plugins\\hello' } });
        fireEvent.click(screen.getByTestId('plugins-install-submit'));
        await waitFor(() => expect(installPlugin).toHaveBeenCalledTimes(1));
        expect(screen.getByTestId('plugins-install-dialog')).toBeTruthy();
        expect(screen.getByText('编译失败：找不到 go.mod')).toBeTruthy();
    });

    it('asks the person to accept the source risk before trusting a local install', async () => {
        installPlugin.mockResolvedValue({
            name: 'hello',
            scope: 'user',
            source_sha256: 'abc123hash',
            trust_required: true,
            permissions: ['tool.deny'],
            status: 'untrusted',
        });
        showConfirm.mockResolvedValue(true);
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-install'));
        fireEvent.change(screen.getByTestId('plugins-source-path'), { target: { value: 'D:\\plugins\\hello' } });
        fireEvent.click(screen.getByTestId('plugins-install-submit'));

        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        const message = String(showConfirm.mock.calls[0][0]);
        expect(message).toContain('将编译并运行这份源码');
        expect(message).toContain('这台电脑上的人接受风险');
        expect(message).toContain('abc123hash');
        expect(message).toContain('tool.deny');
        expect(message).toContain('注册工具');
        await waitFor(() => expect(confirmTrust).toHaveBeenCalledTimes(1));
        expect(confirmTrust).toHaveBeenCalledWith('hello', 'user', 'abc123hash', '');
    });

    it('does not record trust when the person declines', async () => {
        listPlugins.mockResolvedValue([{
            name: 'hello',
            scope: 'user',
            status: 'untrusted',
            source_sha256: 'deadbeef',
            permissions: ['prompt.append'],
        }]);
        showConfirm.mockResolvedValue(false);
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-trust-hello'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(String(showConfirm.mock.calls[0][0])).toContain('prompt.append');
        expect(confirmTrust).not.toHaveBeenCalled();
    });

    it('shows buy only for an unowned paid row, and install for free, owned, or enterprise rows', async () => {
        render(<PluginManagementPanel catalogRows={[
            { id: 'paid', name: 'Paid', pricing: 'paid', owned: false },
            { id: 'free', name: 'Free', pricing: 'free', owned: false },
            { id: 'owned', name: 'Owned', pricing: 'paid', owned: true },
            { id: 'ent', name: 'Ent', pricing: 'freemium', owned: false, enterpriseAuthorized: true },
        ]} />);
        expect(await screen.findByTestId('plugins-catalog-buy-paid')).toBeTruthy();
        expect(screen.queryByTestId('plugins-catalog-install-paid')).toBeNull();
        expect(screen.getByTestId('plugins-catalog-install-free')).toBeTruthy();
        expect(screen.queryByTestId('plugins-catalog-buy-free')).toBeNull();
        expect(screen.getByTestId('plugins-catalog-install-owned')).toBeTruthy();
        expect(screen.queryByTestId('plugins-catalog-buy-owned')).toBeNull();
        expect(screen.getByTestId('plugins-catalog-install-ent')).toBeTruthy();
        expect(screen.queryByTestId('plugins-catalog-buy-ent')).toBeNull();
        expect(listCatalog).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('plugins-catalog-buy-paid'));
        await waitFor(() => expect(purchaseCatalog).toHaveBeenCalledWith('paid'));
        expect(installCatalog).not.toHaveBeenCalled();
    });

    it('confirms a catalog install with the hash and does not ask for local risk', async () => {
        installCatalog.mockResolvedValue({
            name: 'hello',
            scope: 'user',
            source_sha256: 'cataloghash',
            trust_required: true,
            channel: 'catalog',
            permissions: ['tool.deny'],
        });
        showConfirm.mockResolvedValue(true);
        render(<PluginManagementPanel catalogRows={[{ id: 'free', name: 'Free', pricing: 'free', owned: false }]} />);
        fireEvent.click(await screen.findByTestId('plugins-catalog-install-free'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        const message = String(showConfirm.mock.calls[0][0]);
        expect(message).toContain('cataloghash');
        expect(message).not.toContain('将编译并运行这份源码');
        expect(message).not.toContain('这台电脑上的人接受风险');
        await waitFor(() => expect(confirmCatalog).toHaveBeenCalledWith('hello', 'user', 'cataloghash', ''));
        expect(confirmTrust).not.toHaveBeenCalled();
    });

    it('does not confirm a catalog install when the person declines the hash', async () => {
        listPlugins.mockResolvedValue([{
            name: 'hello',
            scope: 'user',
            status: 'untrusted',
            channel: 'catalog',
            source_sha256: 'cataloghash',
            permissions: ['tool.deny'],
        }]);
        showConfirm.mockResolvedValue(false);
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-trust-hello'));
        await waitFor(() => expect(showConfirm).toHaveBeenCalledTimes(1));
        expect(String(showConfirm.mock.calls[0][0])).not.toContain('这台电脑上的人接受风险');
        expect(confirmCatalog).not.toHaveBeenCalled();
        expect(confirmTrust).not.toHaveBeenCalled();
    });

    it('opens the preview only for a running plugin that declared a UI', async () => {
        const onOpenPluginUI = vi.fn();
        listPlugins.mockResolvedValue([
            { name: 'hello', scope: 'user', status: 'running', ui_enabled: true, ui_title: 'Hello' },
            { name: 'plain', scope: 'user', status: 'running', ui_enabled: false },
            { name: 'off', scope: 'user', status: 'disabled', ui_enabled: true },
        ]);
        render(<PluginManagementPanel onOpenPluginUI={onOpenPluginUI} />);
        expect(await screen.findByTestId('plugins-open-ui-hello')).toBeTruthy();
        expect(screen.queryByTestId('plugins-open-ui-plain')).toBeNull();
        expect(screen.queryByTestId('plugins-open-ui-off')).toBeNull();
        fireEvent.click(screen.getByTestId('plugins-open-ui-hello'));
        expect(onOpenPluginUI).toHaveBeenCalledWith('hello');
    });

    it('does not let a reload from the previous project replace the current list', async () => {
        const lists: Array<{ dir: string; resolve: (rows: unknown[]) => void }> = [];
        listPlugins.mockImplementation((dir: string) => new Promise(resolve => {
            lists.push({ dir, resolve });
        }));
        let releaseEnable: (value: unknown) => void = () => {};
        enablePlugin.mockImplementation(() => new Promise(resolve => {
            releaseEnable = resolve;
        }));

        const { rerender } = render(<PluginManagementPanel projectDir="/proj-a" />);
        await act(async () => {
            lists[0].resolve([{ name: 'from-a', scope: 'user', status: 'running' }]);
        });
        expect(await screen.findByTestId('plugins-row-from-a')).toBeTruthy();

        fireEvent.click(screen.getByTestId('plugins-enable-from-a'));
        rerender(<PluginManagementPanel projectDir="/proj-b" />);
        const projectB = lists.find(item => item.dir === '/proj-b');
        expect(projectB).toBeTruthy();
        await act(async () => {
            projectB?.resolve([{ name: 'from-b', scope: 'project', status: 'running' }]);
        });
        expect(await screen.findByTestId('plugins-row-from-b')).toBeTruthy();

        const reads = lists.length;
        await act(async () => {
            releaseEnable({});
        });
        expect(lists.filter(item => item.dir === '/proj-a')).toHaveLength(1);
        expect(lists).toHaveLength(reads);
        expect(screen.getByTestId('plugins-row-from-b')).toBeTruthy();
        expect(screen.queryByTestId('plugins-row-from-a')).toBeNull();
    });

    it('opens schema-driven settings modal, preserves existing secret, and hot-saves', async () => {
        listPlugins.mockResolvedValue([
            {
                name: 'hello',
                scope: 'user',
                status: 'running',
                tool_count: 1,
                has_settings: true,
                commands: [{ name: 'hello', description: 'Greet' }],
            },
        ]);
        getSettings.mockResolvedValue({
            plugin_name: 'hello',
            scope: 'user',
            revision: 3,
            fields: [
                { key: 'greeting', type: 'string', title: 'Greeting', value: 'hi', has_value: true, secret: false, required: false, overridden: false },
                { key: 'api_key', type: 'string', title: 'API Key', value: '', has_value: true, secret: true, required: false, overridden: true },
            ],
        });
        saveSettings.mockResolvedValue({ plugin_name: 'hello', scope: 'user', revision: 4, fields: [] });

        render(<PluginManagementPanel />);
        expect(await screen.findByText('命令 1')).toBeTruthy();
        fireEvent.click(screen.getByTestId('plugins-settings-hello'));
        expect(await screen.findByTestId('plugins-settings-dialog')).toBeTruthy();

        fireEvent.change(screen.getByTestId('plugins-setting-greeting'), { target: { value: 'hola' } });
        fireEvent.click(screen.getByTestId('plugins-settings-save'));

        await waitFor(() => expect(saveSettings).toHaveBeenCalledWith(
            'hello',
            'user',
            '',
            {
                greeting: { value: 'hola' },
                api_key: { value: '', preserve: true },
            },
            3,
        ));
    });

    it('runs sandbox verification inside the install dialog before installing', async () => {
        testPluginDir.mockResolvedValue({ ok: true, transcript: 'list_tools ok echo\ncall_tool ok ping\n' });
        render(<PluginManagementPanel />);
        fireEvent.click(await screen.findByTestId('plugins-install'));
        fireEvent.change(screen.getByTestId('plugins-source-path'), { target: { value: '/tmp/my-plugin' } });
        fireEvent.click(screen.getByTestId('plugins-sandbox-test'));
        await waitFor(() => expect(testPluginDir).toHaveBeenCalledWith('/tmp/my-plugin'));
        expect(await screen.findByTestId('plugins-sandbox-result')).toBeTruthy();
    });
});

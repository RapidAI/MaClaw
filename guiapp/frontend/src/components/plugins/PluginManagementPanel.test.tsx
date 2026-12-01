// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const listPlugins = vi.hoisted(() => vi.fn());
const listCatalog = vi.hoisted(() => vi.fn());
const installPlugin = vi.hoisted(() => vi.fn());
const confirmTrust = vi.hoisted(() => vi.fn());
const showConfirm = vi.hoisted(() => vi.fn());

vi.mock('../../../wailsjs/go/main/App', () => ({
    ListGoPlugins: (...args: unknown[]) => listPlugins(...args),
    ListGoPluginCatalog: (...args: unknown[]) => listCatalog(...args),
    InstallGoPlugin: (...args: unknown[]) => installPlugin(...args),
    ConfirmGoPluginTrust: (...args: unknown[]) => confirmTrust(...args),
    EnableGoPlugin: vi.fn().mockResolvedValue({}),
    DisableGoPlugin: vi.fn().mockResolvedValue({}),
    RebuildGoPlugin: vi.fn().mockResolvedValue({}),
    RemoveGoPlugin: vi.fn().mockResolvedValue({}),
    TailGoPluginLog: vi.fn().mockResolvedValue(''),
    OpenGoPluginDir: vi.fn().mockResolvedValue(undefined),
    OpenGoPluginUserDir: vi.fn().mockResolvedValue(undefined),
    SelectGoPluginZip: vi.fn().mockResolvedValue(''),
    SelectProjectDir: vi.fn().mockResolvedValue(''),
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
    showConfirm.mockReset();
    showConfirm.mockResolvedValue(false);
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
});

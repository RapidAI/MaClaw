import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotLocalAccessSettingsDialog } from './BotLocalAccessSettingsDialog';

const { getAccess, saveAccess, saveCredential, deleteCredential } = vi.hoisted(() => ({
    getAccess: vi.fn(),
    saveAccess: vi.fn(),
    saveCredential: vi.fn(),
    deleteCredential: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetBotLocalAccess: () => getAccess(),
    SaveBotLocalAccess: (settings: unknown) => saveAccess(settings),
    SaveBotLocalAccessCredential: (name: string, user: string, password: string, privateKey: string, passphrase: string) =>
        saveCredential(name, user, password, privateKey, passphrase),
    DeleteBotLocalAccessCredential: (name: string) => deleteCredential(name),
    PickBotLocalAccessFolder: () => Promise.resolve(''),
}));

const settings = {
    files_enabled: true,
    roots: [{ path: 'C:\\Users\\ma139\\MaClaw', write: true }],
    max_transfer_mb: 200,
    network_enabled: true,
    net_allow: [],
    tunnel_idle_minutes: 30,
    confirm_seconds: 120,
    approved: [],
};

describe('Bot local access permission', () => {
    beforeEach(() => {
        getAccess.mockReset();
        saveAccess.mockReset();
        saveCredential.mockReset();
        deleteCredential.mockReset();
        saveAccess.mockImplementation(async (next: unknown) => ({ settings: next, connected: true, home: 'C:\\Users\\ma139' }));
        saveCredential.mockImplementation(async () => ({ settings, connected: true, home: 'C:\\Users\\ma139', credentials: [{ name: 'lan-login', user: 'tester', has_password: true }] }));
        deleteCredential.mockImplementation(async () => ({ settings, connected: true, home: 'C:\\Users\\ma139', credentials: [] }));
    });

    it('defaults to ask for files and network when an older policy has no permission', async () => {
        getAccess.mockResolvedValue({ settings, connected: true, home: 'C:\\Users\\ma139' });
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const filesAsk = await screen.findByTestId('bot-local-files-mode-ask') as HTMLInputElement;
        const networkAsk = screen.findByTestId('bot-local-network-mode-ask') as unknown as HTMLInputElement;
        expect(filesAsk.checked).toBe(true);
        expect((screen.getByTestId('bot-local-files-mode-full') as HTMLInputElement).checked).toBe(false);
        expect((await networkAsk).checked).toBe(true);
        expect((screen.getByTestId('bot-local-confirm') as HTMLInputElement).disabled).toBe(false);
        expect((screen.getByTestId('bot-local-auth-mode-ask') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByTestId('bot-local-auth-mode-full') as HTMLInputElement).checked).toBe(false);
        expect(screen.getByTestId('bot-local-files-mode').getAttribute('role')).toBe('radiogroup');
        expect(screen.getAllByText('完全控制').length).toBeGreaterThan(0);
    });

    it('switches both files and network to full control via the top-level authorization mode', async () => {
        getAccess.mockResolvedValue({ settings: { ...settings, permission: 'ask' }, connected: true, home: '' });
        const onClose = vi.fn();
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={onClose} />);
        fireEvent.click(await screen.findByTestId('bot-local-auth-mode-full'));
        expect((screen.getByTestId('bot-local-auth-mode-full') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByTestId('bot-local-files-mode-full') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByTestId('bot-local-network-mode-full') as HTMLInputElement).checked).toBe(true);
        expect(screen.queryByTestId('bot-local-confirm')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-local-save'));
        await waitFor(() => expect(saveAccess).toHaveBeenCalled());
        expect(saveAccess.mock.calls[0][0]).toMatchObject({
            permission: 'full',
            callers: { mbot: { files: 'full', network: 'full' } },
        });
        await waitFor(() => expect(onClose).toHaveBeenCalled());
    });

    it('saves full access for both kinds and no longer waits for an answer', async () => {
        getAccess.mockResolvedValue({ settings: { ...settings, permission: 'ask' }, connected: false, home: '' });
        const onClose = vi.fn();
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={onClose} />);
        fireEvent.click(await screen.findByTestId('bot-local-files-mode-full'));
        fireEvent.click(screen.getByTestId('bot-local-network-mode-full'));
        expect((screen.getByTestId('bot-local-files-mode-full') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByTestId('bot-local-network-mode-full') as HTMLInputElement).checked).toBe(true);
        expect(screen.queryByTestId('bot-local-confirm')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-local-save'));
        await waitFor(() => expect(saveAccess).toHaveBeenCalled());
        expect(saveAccess.mock.calls[0][0]).toMatchObject({
            permission: 'full',
            files_enabled: true,
            network_enabled: true,
            callers: { mbot: { files: 'full', network: 'full' } },
        });
        await waitFor(() => expect(onClose).toHaveBeenCalled());
    });

    it('saves a denied MBot bucket without touching other callers and removes one MCP server', async () => {
        const savedState = {
            ...settings,
            permission: 'ask',
            approved: ['mbot|b1|path:root'],
            mcp_allow: ['files', 'git'],
            callers: {
                mbot: { files: 'ask', network: 'ask' },
                'cloud-agent': { files: 'full', network: 'denied' },
            },
        };
        getAccess.mockResolvedValue({ settings: savedState, connected: true, home: 'C:\\Users\\ma139' });
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-local-files-mode-denied'));
        fireEvent.click(screen.getByTestId('bot-local-mcp-remove-files'));
        expect(screen.queryByTestId('bot-local-mcp-remove-files')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-local-save'));
        await waitFor(() => expect(saveAccess).toHaveBeenCalled());
        const payload = saveAccess.mock.calls[0][0];
        expect(payload.permission).toBe('ask');
        expect(payload.callers.mbot).toEqual({ files: 'denied', network: 'ask' });
        expect(payload.callers['cloud-agent']).toEqual({ files: 'full', network: 'denied' });
        expect(payload.mcp_allow).toEqual(['git']);
    });

    it('clears both remembered answers and allowed MCP servers', async () => {
        getAccess.mockResolvedValue({
            settings: { ...settings, approved: ['mbot|b1|path:root'], mcp_allow: ['files'] },
            connected: true,
            home: '',
        });
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-local-clear'));
        fireEvent.click(screen.getByTestId('bot-local-save'));
        await waitFor(() => expect(saveAccess).toHaveBeenCalled());
        expect(saveAccess.mock.calls[0][0]).toMatchObject({ approved: [], mcp_allow: [] });
    });

    it('clears allowed MCP servers even when no remembered answers remain', async () => {
        getAccess.mockResolvedValue({
            settings: { ...settings, approved: [], mcp_allow: ['files'] },
            connected: true,
            home: '',
        });
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-local-clear'));
        fireEvent.click(screen.getByTestId('bot-local-save'));
        await waitFor(() => expect(saveAccess).toHaveBeenCalled());
        expect(saveAccess.mock.calls[0][0]).toMatchObject({ approved: [], mcp_allow: [] });
    });

    it('adds and deletes saved SSH logins', async () => {
        getAccess.mockResolvedValue({ settings, connected: true, home: '', credentials: [] });
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.change(await screen.findByTestId('bot-local-credential-name'), { target: { value: 'lan-login' } });
        fireEvent.change(screen.getByTestId('bot-local-credential-user'), { target: { value: 'tester' } });
        fireEvent.change(screen.getByTestId('bot-local-credential-password'), { target: { value: 'secret-password' } });
        fireEvent.click(screen.getByTestId('bot-local-credential-add'));
        await waitFor(() => expect(saveCredential).toHaveBeenCalledWith('lan-login', 'tester', 'secret-password', '', ''));
        const remove = await screen.findByTestId('bot-local-credential-delete-lan-login');
        fireEvent.click(remove);
        await waitFor(() => expect(deleteCredential).toHaveBeenCalledWith('lan-login'));
    });

    it('shows recent audit entries from the state', async () => {
        getAccess.mockResolvedValue({
            settings,
            connected: true,
            home: '',
            audit: [{ at: '2026-12-16T02:00:00Z', op: 'read_text', result: 'ok', path: 'C:\\Docs\\a.txt' }],
        });
        render(<BotLocalAccessSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        expect(await screen.findByTestId('bot-local-audit')).toBeTruthy();
        expect(screen.getByText(/read_text/)).toBeTruthy();
    });
});

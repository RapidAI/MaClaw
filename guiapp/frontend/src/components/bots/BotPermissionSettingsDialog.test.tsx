import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotPermissionSettingsDialog } from './BotPermissionSettingsDialog';

const { getMode, setMode, getLimit, setLimit, listMailbox, setMailbox, listForge, setForge } = vi.hoisted(() => ({
    getMode: vi.fn(),
    setMode: vi.fn(),
    getLimit: vi.fn(),
    setLimit: vi.fn(),
    listMailbox: vi.fn(),
    setMailbox: vi.fn(),
    listForge: vi.fn(),
    setForge: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetBotControlMode: () => getMode(),
    SetBotControlMode: (mode: string) => setMode(mode),
    GetBotUploadLimit: () => getLimit(),
    SetBotUploadLimit: (mb: number) => setLimit(mb),
    // The mailbox section reads its state through the Hub. Without this the
    // dialog cannot render it.
    BotMailboxPermissionList: () => listMailbox(),
    SetBotMailboxPermission: (id: string, granted: boolean) => setMailbox(id, granted),
    // The code forge section reads its state through the Hub too.
    BotForgePermissionList: () => listForge(),
    SetBotForgePermission: (service: string, granted: boolean, repos: string) => setForge(service, granted, repos),
}));

beforeEach(() => {
    getMode.mockReset();
    setMode.mockReset();
    getLimit.mockReset();
    setLimit.mockReset();
    listMailbox.mockReset();
    setMailbox.mockReset();
    listForge.mockReset();
    setForge.mockReset();
    getMode.mockResolvedValue('ask');
    setMode.mockImplementation(async (mode: string) => mode);
    getLimit.mockResolvedValue(1024);
    setLimit.mockImplementation(async (mb: number) => mb);
    listMailbox.mockResolvedValue([]);
    setMailbox.mockResolvedValue(undefined);
    listForge.mockResolvedValue([]);
    setForge.mockResolvedValue([]);
});

describe('BotPermissionSettingsDialog', () => {
    it('shows and saves the team upload limit', async () => {
        const saved = vi.fn();
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} onUploadLimitSaved={saved} />);
        const input = await screen.findByTestId('bot-upload-limit-input') as HTMLInputElement;
        expect(input.value).toBe('1024');
        fireEvent.change(input, { target: { value: '512' } });
        fireEvent.click(screen.getByTestId('bot-upload-limit-save'));
        await waitFor(() => expect(setLimit).toHaveBeenCalledWith(512));
        expect(saved).toHaveBeenCalledWith(512);
        expect((await screen.findByTestId('bot-upload-limit-notice')).textContent).toContain('已保存');
    });

    it('refuses an out-of-range value before calling the Hub', async () => {
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const input = await screen.findByTestId('bot-upload-limit-input');
        fireEvent.change(input, { target: { value: '5000' } });
        fireEvent.click(screen.getByTestId('bot-upload-limit-save'));
        expect(setLimit).not.toHaveBeenCalled();
        expect((await screen.findByTestId('bot-upload-limit-notice')).textContent).toContain('200');
    });

    it('says so when the Hub has no upload limit route', async () => {
        getLimit.mockRejectedValue(new Error('not found'));
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        expect(await screen.findByTestId('bot-upload-limit-unavailable')).toBeTruthy();
        expect(screen.queryByTestId('bot-upload-limit-input')).toBeNull();
    });

    it('no longer hosts the IM binding section (it moved to its own IM tab)', async () => {
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-upload-limit-input');
        expect(screen.queryByTestId('bot-im-settings')).toBeNull();
    });

    it('grants the connected GitHub account to the whole MBot team', async () => {
        listForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: false },
            { service: 'gitlab', name: 'GitLab', host: 'https://gitlab.com', login: '', connected: false, granted: false },
        ]);
        setForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: true },
            { service: 'gitlab', name: 'GitLab', host: 'https://gitlab.com', login: '', connected: false, granted: false },
        ]);
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const toggle = await screen.findByTestId('bot-forge-grant-github') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
        expect((screen.getByTestId('bot-forge-github') as HTMLElement).textContent).toContain('znsoftm');
        fireEvent.click(toggle);
        await waitFor(() => expect(setForge).toHaveBeenCalledWith('github', true, '*'));
        await waitFor(() => expect((screen.getByTestId('bot-forge-notice') as HTMLElement).textContent).toContain('GitHub'));
        await waitFor(() => expect((screen.getByTestId('bot-forge-grant-github') as HTMLInputElement).checked).toBe(true));
    });

    it('keeps a service that is not connected on this computer switched off', async () => {
        listForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: false },
            { service: 'gitlab', name: 'GitLab', host: 'https://gitlab.com', login: '', connected: false, granted: false },
        ]);
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const gitlab = await screen.findByTestId('bot-forge-grant-gitlab') as HTMLInputElement;
        expect(gitlab.disabled).toBe(true);
        expect((screen.getByTestId('bot-forge-gitlab') as HTMLElement).textContent).toContain('本机还没有连接');
    });


    it('shows the approved repository scope and saves a narrower one', async () => {
        listForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: true, repos: 'RapidAI/MaClaw' },
        ]);
        setForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: true, repos: 'RapidAI/MaClaw' },
        ]);
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const scope = await screen.findByTestId('bot-forge-scope-github') as HTMLInputElement;
        expect(scope.value).toBe('RapidAI/MaClaw');
        fireEvent.change(scope, { target: { value: 'RapidAI/MaClaw, RapidAI/RapidOCR' } });
        fireEvent.click(screen.getByTestId('bot-forge-scope-save-github'));
        await waitFor(() => expect(setForge).toHaveBeenCalledWith('github', true, 'RapidAI/MaClaw, RapidAI/RapidOCR'));
        expect((await screen.findByTestId('bot-forge-notice')).textContent).toContain('GitHub');
    });

    it('grants the whole login when the scope says every repository', async () => {
        listForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: true, repos: '*' },
        ]);
        setForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: true, repos: '*' },
        ]);
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const scope = await screen.findByTestId('bot-forge-scope-github') as HTMLInputElement;
        expect(scope.value).toBe('*');
    });

    it('refreshes the switch when the hub stored the grant but the runtime did not take it', async () => {
        listForge.mockResolvedValueOnce([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: false },
        ]);
        listForge.mockResolvedValue([
            { service: 'github', name: 'GitHub', host: 'github.com', login: 'znsoftm', connected: true, granted: true },
        ]);
        setForge.mockRejectedValue(new Error('运行时尚未同步该凭据'));
        render(<BotPermissionSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const toggle = await screen.findByTestId('bot-forge-grant-github') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
        fireEvent.click(toggle);
        await waitFor(() => expect((screen.getByTestId('bot-forge-notice') as HTMLElement).textContent).toContain('运行时尚未同步该凭据'));
        await waitFor(() => expect((screen.getByTestId('bot-forge-grant-github') as HTMLInputElement).checked).toBe(true));
    });
});

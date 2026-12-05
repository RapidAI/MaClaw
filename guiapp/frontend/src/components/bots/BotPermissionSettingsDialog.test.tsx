import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotPermissionSettingsDialog } from './BotPermissionSettingsDialog';

const { getMode, setMode, getLimit, setLimit, listMailbox, setMailbox, getIM, setIM } = vi.hoisted(() => ({
    getMode: vi.fn(),
    setMode: vi.fn(),
    getLimit: vi.fn(),
    setLimit: vi.fn(),
    listMailbox: vi.fn(),
    setMailbox: vi.fn(),
    getIM: vi.fn(),
    setIM: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetBotControlMode: () => getMode(),
    SetBotControlMode: (mode: string) => setMode(mode),
    GetBotUploadLimit: () => getLimit(),
    SetBotUploadLimit: (mb: number) => setLimit(mb),
    // The mailbox and cloud IM sections read their state through the Hub.
    // Without these the dialog cannot render them.
    BotMailboxPermissionList: () => listMailbox(),
    SetBotMailboxPermission: (id: string, granted: boolean) => setMailbox(id, granted),
    BotIMSettings: () => getIM(),
    SetBotIMSettings: (patch: Record<string, unknown>) => setIM(patch),
    StartBotIMWeixinQRLogin: vi.fn(async () => ({})),
    PollBotIMWeixinQRLogin: vi.fn(async () => ({})),
    StartBotIMQQBotQRLogin: vi.fn(async () => ({})),
    PollBotIMQQBotQRLogin: vi.fn(async () => ({})),
}));

beforeEach(() => {
    getMode.mockReset();
    setMode.mockReset();
    getLimit.mockReset();
    setLimit.mockReset();
    listMailbox.mockReset();
    setMailbox.mockReset();
    getIM.mockReset();
    setIM.mockReset();
    getMode.mockResolvedValue('ask');
    setMode.mockImplementation(async (mode: string) => mode);
    getLimit.mockResolvedValue(1024);
    setLimit.mockImplementation(async (mb: number) => mb);
    listMailbox.mockResolvedValue([]);
    setMailbox.mockResolvedValue(undefined);
    getIM.mockResolvedValue({ config: {}, configured: {}, status: {} });
    setIM.mockResolvedValue({ config: {}, configured: {}, status: {} });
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
});

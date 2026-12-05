import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotIMSettingsDialog } from './BotIMSettingsDialog';

const { getIM, setIM, startWeixinQR, pollWeixinQR } = vi.hoisted(() => ({
    getIM: vi.fn(),
    setIM: vi.fn(),
    startWeixinQR: vi.fn(),
    pollWeixinQR: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    BotIMSettings: () => getIM(),
    SetBotIMSettings: (patch: Record<string, unknown>) => setIM(patch),
    StartBotIMWeixinQRLogin: () => startWeixinQR(),
    PollBotIMWeixinQRLogin: (token: string) => pollWeixinQR(token),
    StartBotIMQQBotQRLogin: vi.fn(async () => ({})),
    PollBotIMQQBotQRLogin: vi.fn(async () => ({})),
}));

beforeEach(() => {
    getIM.mockReset();
    setIM.mockReset();
    startWeixinQR.mockReset();
    pollWeixinQR.mockReset();
    getIM.mockResolvedValue({ config: {}, configured: {}, status: {} });
    setIM.mockResolvedValue({ config: {}, configured: {}, status: {} });
    startWeixinQR.mockResolvedValue({});
    pollWeixinQR.mockResolvedValue({});
});

function renderDialog() {
    return render(<BotIMSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
}

describe('BotIMSettingsDialog', () => {
    it('offers the four cloud IM channels and saves the Telegram binding', async () => {
        getIM.mockResolvedValue({ config: {}, configured: {}, status: {} });
        renderDialog();
        const strip = await screen.findByTestId('bot-im-settings');
        expect(strip).toBeTruthy();
        for (const name of ['Telegram', 'QQ Bot', 'Lansenger', '微信']) {
            expect(screen.getByRole('tab', { name })).toBeTruthy();
        }
        fireEvent.change(screen.getByLabelText('Bot Token'), { target: { value: '123456:newtok' } });
        fireEvent.click(screen.getByTestId('bot-im-save'));
        // The patch sends the raw draft: keys the user never touched stay
        // undefined (dropped by JSON.stringify on the wire).
        await waitFor(() => expect(setIM).toHaveBeenCalledWith({
            telegram_bot_enabled: undefined,
            telegram_bot_token: '123456:newtok',
            telegram_owner_chat_id: undefined,
        }));
        expect((await screen.findByTestId('bot-im-notice')).textContent).toContain('已保存');
    });

    it('unbind is two-step: arm, then confirm clears the channel credentials', async () => {
        getIM.mockResolvedValue({ config: {}, configured: { telegram: true }, status: { telegram: 'connected' } });
        renderDialog();
        fireEvent.click(await screen.findByTestId('bot-im-unbind'));
        // Arming only swaps the row for the confirm pair; nothing is sent.
        await screen.findByTestId('bot-im-unbind-confirm');
        fireEvent.click(screen.getByTestId('bot-im-unbind-cancel'));
        expect(screen.queryByTestId('bot-im-unbind-confirm')).toBeNull();
        expect(setIM).not.toHaveBeenCalled();
        fireEvent.click(await screen.findByTestId('bot-im-unbind'));
        fireEvent.click(screen.getByTestId('bot-im-unbind-confirm'));
        await waitFor(() => expect(setIM).toHaveBeenCalledWith({
            telegram_bot_enabled: false,
            telegram_bot_token: null,
            telegram_owner_chat_id: null,
        }));
        expect((await screen.findByTestId('bot-im-notice')).textContent).toContain('已解绑');
    });

    it('moves between channels with the arrow keys like the other tab strips', async () => {
        renderDialog();
        await screen.findByTestId('bot-im-settings');
        const strip = screen.getByRole('tablist', { name: 'IM 通道' });
        fireEvent.keyDown(strip, { key: 'ArrowRight' });
        expect(screen.getByRole('tab', { name: 'QQ Bot' }).getAttribute('aria-selected')).toBe('true');
        fireEvent.keyDown(strip, { key: 'ArrowLeft' });
        expect(screen.getByRole('tab', { name: 'Telegram' }).getAttribute('aria-selected')).toBe('true');
    });

    it('starts the WeChat QR bind flow and shows the code', async () => {
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        expect(await screen.findByTestId('bot-im-weixin-qr')).toBeTruthy();
        expect(startWeixinQR).toHaveBeenCalled();
        // The QR poll must not clear the code while the phone has not scanned.
        expect(pollWeixinQR).toHaveBeenCalledWith('tok1');
    });
});

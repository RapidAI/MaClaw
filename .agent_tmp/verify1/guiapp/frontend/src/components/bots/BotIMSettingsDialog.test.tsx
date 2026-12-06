import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotIMSettingsDialog } from './BotIMSettingsDialog';
import { setBotIMQRWatchCeilingForTest } from './BotIMSettingsSection';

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
    setBotIMQRWatchCeilingForTest(10 * 60 * 1000);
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

    it('keeps watching the WeChat QR code when the cloud service is unreachable', async () => {
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        pollWeixinQR.mockResolvedValue({ status: 'unreachable', retryable: true });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        expect(await screen.findByTestId('bot-im-weixin-qr')).toBeTruthy();
        // The code stays on screen and the poll keeps running: the phone may
        // have scanned it already.
        await waitFor(() => expect(pollWeixinQR.mock.calls.length).toBeGreaterThan(1), { timeout: 4000 });
        expect(screen.queryByTestId('bot-im-weixin-qr')).toBeTruthy();
    });

    it('keeps watching when the cloud answers with a status nobody knows', async () => {
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        pollWeixinQR.mockResolvedValue({ status: 'brand-new-status' });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        expect(await screen.findByTestId('bot-im-weixin-qr')).toBeTruthy();
        // An unknown status is not a decision about the code: the panel keeps
        // watching instead of going quiet with the code still on screen.
        await waitFor(() => expect(pollWeixinQR.mock.calls.length).toBeGreaterThan(1), { timeout: 4000 });
        expect(screen.queryByTestId('bot-im-weixin-qr')).toBeTruthy();
    });

    it('shows why the cloud service could not be reached', async () => {
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        pollWeixinQR.mockResolvedValue({ status: 'unreachable', retryable: true, message: 'bot 服务还没有对接 MaClawSrv' });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        const detail = await screen.findByTestId('bot-im-weixin-qr-detail');
        expect(detail.textContent).toContain('MaClawSrv');
    });

    it('stops watching a code that can no longer bind', async () => {
        // A short watch window instead of ten minutes.
        setBotIMQRWatchCeilingForTest(1500);
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        pollWeixinQR.mockResolvedValue({ status: 'unreachable', retryable: true });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        expect(await screen.findByTestId('bot-im-weixin-qr')).toBeTruthy();
        // The cloud code expires after a few minutes. Watched for longer than
        // that, it can never bind, so the panel lets it go.
        await waitFor(() => expect(screen.queryByTestId('bot-im-weixin-qr')).toBeNull(), { timeout: 4000 });
        expect(screen.getByRole('button', { name: '扫码绑定' }).hasAttribute('disabled')).toBe(false);
    });

    it('offers a new QR code while one is on screen', async () => {
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        expect(await screen.findByTestId('bot-im-weixin-new-qr')).toBeTruthy();
        // The person must be able to start over without closing the panel.
        fireEvent.click(screen.getByTestId('bot-im-weixin-new-qr'));
        await waitFor(() => expect(startWeixinQR.mock.calls.length).toBe(2));
    });

    it('shows the WeChat runtime state the cloud reports', async () => {
        getIM.mockResolvedValue({
            config: {},
            configured: { weixin: true },
            status: { weixin: { enabled: true, bound: true, account_id: 'd7ac74bb0ad7@im.bot', runtime: 'connected' } },
        });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: /微信/ }));
        // MaClawSrv reports the WeChat runtime under "runtime". Reading only
        // "status" made a bound and running channel read as "Not connected".
        expect(await screen.findByText('已连接')).toBeTruthy();
        expect(screen.queryByText('未连接')).toBeNull();
    });

    it('does not call a bound channel disconnected when the cloud sends no state', async () => {
        getIM.mockResolvedValue({ config: {}, configured: { weixin: true }, status: {} });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: /微信/ }));
        // No state at all means the cloud did not answer. Calling that
        // "not connected" sends the user after a fault that is not there.
        expect(await screen.findByText('状态未知')).toBeTruthy();
        expect(screen.queryByText('未连接')).toBeNull();
    });

    it('shows why the WeChat runtime is not up', async () => {
        getIM.mockResolvedValue({
            config: {},
            configured: { weixin: true },
            status: { weixin: { enabled: true, bound: true, runtime: 'error', last_error: 'gateway refused the token' } },
        });
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: /微信/ }));
        expect(await screen.findByText('异常')).toBeTruthy();
        expect((await screen.findByTestId('bot-im-status-detail')).textContent).toContain('gateway refused the token');
    });

    it('releases the QR code when the poll fails outright so the user can start over', async () => {
        startWeixinQR.mockResolvedValue({ qrcode_token: 'tok1', qrcode_url: 'https://qr.example/x' });
        pollWeixinQR.mockRejectedValue(new Error('MaClawSrv 不可达'));
        renderDialog();
        fireEvent.click(await screen.findByRole('tab', { name: '微信' }));
        fireEvent.click(screen.getByRole('button', { name: '扫码绑定' }));
        expect(await screen.findByTestId('bot-im-weixin-qr')).toBeTruthy();
        // The stale code must go away, otherwise the button stays greyed out
        // and the person has no way to bind again.
        await waitFor(() => expect(screen.queryByTestId('bot-im-weixin-qr')).toBeNull());
        expect(screen.getByRole('button', { name: '扫码绑定' }).hasAttribute('disabled')).toBe(false);
    });
});

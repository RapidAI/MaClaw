// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { BotNotificationSettingsDialog } from './BotNotificationSettingsDialog';

const calls = vi.hoisted(() => ({
    patch: vi.fn(async (..._args: unknown[]) => ({})),
    preview: vi.fn(async (..._args: unknown[]) => undefined),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    LoadConfig: () => Promise.resolve({ bot_notify_sound_preset: 'bell' }),
    PatchConfigFields: (...args: unknown[]) => calls.patch(...args),
    PreviewBotNotifySound: (...args: unknown[]) => calls.preview(...args),
}));

describe('Bot notification settings dialog', () => {
    it('keeps the alert on when the config says nothing', async () => {
        render(<BotNotificationSettingsDialog heading="设置" lang="zh-Hans" onClose={() => undefined} />);
        const toggle = await screen.findByTestId('bot-notify-enabled') as HTMLInputElement;
        await waitFor(() => expect(toggle.checked).toBe(true));
    });

    it('shows every preset tone and marks the stored one', async () => {
        render(<BotNotificationSettingsDialog heading="设置" lang="zh-Hans" onClose={() => undefined} />);
        await screen.findByTestId('bot-notify-enabled');
        for (const preset of ['chime', 'ding', 'bell', 'alarm', 'soft']) {
            expect(screen.getByTestId(`bot-notify-sound-${preset}`)).toBeTruthy();
        }
        const bell = screen.getByTestId('bot-notify-sound-bell');
        await waitFor(() => expect(bell.getAttribute('aria-checked')).toBe('true'));
    });

    it('saves and previews the tone the user picked', async () => {
        render(<BotNotificationSettingsDialog heading="设置" lang="zh-Hans" onClose={() => undefined} />);
        const alarm = await screen.findByTestId('bot-notify-sound-alarm');
        fireEvent.click(alarm);
        await waitFor(() => expect(calls.patch).toHaveBeenCalledWith({ bot_notify_sound_preset: 'alarm' }));
        await waitFor(() => expect(calls.preview).toHaveBeenCalledWith('alarm'));
    });

    it('turns the alert off', async () => {
        render(<BotNotificationSettingsDialog heading="设置" lang="zh-Hans" onClose={() => undefined} />);
        const toggle = await screen.findByTestId('bot-notify-enabled') as HTMLInputElement;
        await waitFor(() => expect(toggle.checked).toBe(true));
        fireEvent.click(toggle);
        await waitFor(() => expect(calls.patch).toHaveBeenCalledWith({ bot_notify_sound_enabled: false }));
    });
});

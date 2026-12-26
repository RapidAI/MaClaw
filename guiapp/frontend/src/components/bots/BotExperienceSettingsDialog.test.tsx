import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotExperienceSettingsDialog } from './BotExperienceSettingsDialog';
import { BotSettingsTabs } from './BotNetworkSettingsDialog';

const {
    loadConfig,
    patchConfigFields,
    getTTSEnabled,
    setTTSEnabled,
    getTTSVoiceID,
    setTTSVoiceID,
    previewNotifySound,
} = vi.hoisted(() => ({
    loadConfig: vi.fn(async () => ({
        bot_voice_readback_enabled: false,
        bot_notify_sound_enabled: true,
        bot_notify_sound_preset: 'chime',
        bot_busy_motion_always: false,
    })),
    patchConfigFields: vi.fn(async (_patch: Record<string, unknown>) => undefined),
    getTTSEnabled: vi.fn(async () => true),
    setTTSEnabled: vi.fn(async (_on: boolean) => undefined),
    getTTSVoiceID: vi.fn(async () => 'zf_xiaobei'),
    setTTSVoiceID: vi.fn(async (_id: string) => undefined),
    previewNotifySound: vi.fn(async (_preset: string) => undefined),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    LoadConfig: () => loadConfig(),
    PatchConfigFields: (patch: Record<string, unknown>) => patchConfigFields(patch),
    GetTTSEnabled: () => getTTSEnabled(),
    SetTTSEnabled: (on: boolean) => setTTSEnabled(on),
    GetTTSVoiceID: () => getTTSVoiceID(),
    SetTTSVoiceID: (id: string) => setTTSVoiceID(id),
    SynthesizeTTSPreview: () => Promise.resolve('data:audio/wav;base64,'),
    PreviewBotNotifySound: (preset: string) => previewNotifySound(preset),
}));

describe('BotExperienceSettingsDialog', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        delete document.documentElement.dataset.botBusyMotion;
    });

    it('renders voice, notification, and motion sections in one tab', async () => {
        render(
            <BotExperienceSettingsDialog
                heading="设置"
                lang="zh-Hans"
                tabs={
                    <BotSettingsTabs
                        active="experience"
                        labels={{
                            model: '模型',
                            network: '网络',
                            computer: '电脑',
                            experience: '体验与提醒',
                        }}
                        onSelect={() => {}}
                    />
                }
                onClose={() => {}}
            />,
        );

        expect(screen.getByTestId('bot-settings-tab-experience').getAttribute('aria-selected')).toBe('true');
        expect(screen.queryByTestId('bot-settings-tab-voice')).toBeNull();
        expect(screen.queryByTestId('bot-settings-tab-motion')).toBeNull();
        expect(screen.queryByTestId('bot-settings-tab-notification')).toBeNull();

        expect(await screen.findByTestId('bot-voice-enabled')).toHaveProperty('checked', true);
        expect(screen.getByTestId('bot-notify-enabled')).toHaveProperty('checked', true);
        expect(screen.getByTestId('bot-motion-always')).toHaveProperty('checked', false);
    });

    it('saves toggles across all three merged sections', async () => {
        render(<BotExperienceSettingsDialog heading="设置" lang="zh-Hans" onClose={() => {}} />);
        await screen.findByTestId('bot-voice-enabled');

        fireEvent.click(screen.getByTestId('bot-voice-readback'));
        await waitFor(() => expect(patchConfigFields).toHaveBeenCalledWith({ bot_voice_readback_enabled: true }));

        fireEvent.click(screen.getByTestId('bot-notify-enabled'));
        await waitFor(() => expect(patchConfigFields).toHaveBeenCalledWith({ bot_notify_sound_enabled: false }));

        fireEvent.click(screen.getByTestId('bot-motion-always'));
        await waitFor(() => expect(patchConfigFields).toHaveBeenCalledWith({ bot_busy_motion_always: true }));
    });
});

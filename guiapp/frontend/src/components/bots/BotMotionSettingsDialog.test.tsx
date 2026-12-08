// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { BotMotionSettingsDialog } from './BotMotionSettingsDialog';

const calls = vi.hoisted(() => ({
    patch: vi.fn(async (..._args: unknown[]) => ({})),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    LoadConfig: () => Promise.resolve({ bot_busy_motion_always: true }),
    PatchConfigFields: (...args: unknown[]) => calls.patch(...args),
}));

describe('Bot motion settings dialog', () => {
    it('loads the switch, applies it to the root and patches on toggle', async () => {
        render(<BotMotionSettingsDialog heading="设置" lang="zh-Hans" onClose={() => undefined} />);
        const toggle = await screen.findByTestId('bot-motion-always') as HTMLInputElement;
        await waitFor(() => expect(toggle.checked).toBe(true));
        // The stylesheet reads the root attribute, not the checkbox.
        await waitFor(() => expect(document.documentElement.getAttribute('data-bot-busy-motion')).toBe('always'));
        fireEvent.click(toggle);
        await waitFor(() => expect(calls.patch).toHaveBeenCalledWith({ bot_busy_motion_always: false }));
        await waitFor(() => expect(document.documentElement.getAttribute('data-bot-busy-motion')).toBe(null));
    });
});

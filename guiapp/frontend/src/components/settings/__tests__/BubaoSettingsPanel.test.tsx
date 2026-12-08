// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { corelib } from '../../../../wailsjs/go/models';
import { BubaoSettingsPanel } from '../BubaoSettingsPanel';

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

function renderPanel(configPatch: Record<string, unknown> = {}) {
    const saveRemoteConfigField = vi.fn();
    render(
        <BubaoSettingsPanel
            config={new corelib.AppConfig(configPatch as any)}
            lang="en"
            saveRemoteConfigField={saveRemoteConfigField}
        />
    );
    return { saveRemoteConfigField };
}

const limitInput = () => screen.getByTestId('bubao-retry-limit') as HTMLInputElement;

describe('BubaoSettingsPanel', () => {
    it('falls back to two retries when the limit was never set', () => {
        renderPanel();
        expect(limitInput().value).toBe('2');
    });

    it('keeps an explicit zero: zero means "do not retry for me"', () => {
        renderPanel({ bubao_retry_limit: 0 });
        expect(limitInput().value).toBe('0');
    });

    it('saves the edited retry limit', () => {
        const { saveRemoteConfigField } = renderPanel({ bubao_retry_limit: 2 });
        const input = limitInput();
        fireEvent.change(input, { target: { value: '5' } });
        fireEvent.blur(input, { target: { value: '5' } });
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_retry_limit: 5 });
    });

    it('clamps the retry limit to 0-10', () => {
        const { saveRemoteConfigField } = renderPanel();
        const input = limitInput();
        fireEvent.change(input, { target: { value: '99' } });
        fireEvent.blur(input, { target: { value: '99' } });
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_retry_limit: 10 });
    });
});

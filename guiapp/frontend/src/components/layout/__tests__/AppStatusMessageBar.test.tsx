// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { AppStatusMessageBar, llmLimitReasonCodeOf } from '../AppStatusMessageBar';

const noop = vi.fn();

afterEach(() => {
    cleanup();
});

describe('AppStatusMessageBar', () => {
    it('renders nothing when idle so the main shell has no blank bottom strip', () => {
        const { container } = render(
            <AppStatusMessageBar
                status=""
                lang="zh-Hans"
                config={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                maclawLLMOnline
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="llm"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        expect(container.firstChild).toBeNull();
        expect(screen.queryByTestId('app-status-message-bar')).toBeNull();
    });

    it('does not pin coding-agent tool status on the bottom status bar', () => {
        render(
            <AppStatusMessageBar
                status="Ready"
                lang="en"
                config={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                maclawLLMOnline
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="llm"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );

        expect(screen.queryByTestId('app-status-coding-agent')).toBeNull();
        expect(screen.getByTestId('app-status-message-bar').textContent).toContain('Ready');
    });

    it('supports an inline variant for the AI quick-settings row', () => {
        render(
            <AppStatusMessageBar
                variant="inline"
                status="Saved"
                lang="zh-Hans"
                config={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                maclawLLMOnline
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="llm"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        const bar = screen.getByTestId('app-status-message-bar');
        expect(bar.getAttribute('data-variant')).toBe('inline');
        expect(bar.className).toContain('status-message--inline');
        expect(bar.textContent).toContain('Saved');
    });

    it('does not keep the bottom bar open for coding-agent progress alone', () => {
        const { container } = render(
            <AppStatusMessageBar
                status=""
                lang="zh-Hans"
                config={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                maclawLLMOnline
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="llm"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        expect(container.firstChild).toBeNull();
        expect(screen.queryByTestId('app-status-coding-agent')).toBeNull();
    });

    it('warns when Messenger is enabled but the webhook is not connected', () => {
        render(
            <AppStatusMessageBar
                status=""
                lang="en"
                config={{ messenger_enabled: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                messengerStatus="disconnected"
                maclawLLMOnline
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="general"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        expect(screen.getByTestId('app-status-message-bar').textContent).toContain('IM not connected');
    });

    it('stays quiet when the Messenger webhook is connected', () => {
        const { container } = render(
            <AppStatusMessageBar
                status=""
                lang="en"
                config={{ messenger_enabled: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                messengerStatus="connected"
                maclawLLMOnline
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="general"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        expect(container.firstChild).toBeNull();
    });

    it('names the limit instead of saying the model is unreachable', () => {
        render(
            <AppStatusMessageBar
                status=""
                lang="zh-Hans"
                config={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                maclawLLMOnline={false}
                maclawLLMConfigured
                maclawLLMReasonCode="quota_exhausted"
                remoteActivated
                navTab="ai"
                settingsTab="general"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        const bar = screen.getByTestId('app-status-message-bar');
        expect(bar.textContent).toContain('模型额度已用尽');
        expect(bar.textContent).not.toContain('大模型不可达');
    });

    it('keeps the unreachable wording when no limit was reported', () => {
        render(
            <AppStatusMessageBar
                status=""
                lang="zh-Hans"
                config={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                maclawLLMOnline={false}
                maclawLLMConfigured
                remoteActivated
                navTab="ai"
                settingsTab="general"
                backgroundInstallStatus=""
                lobsterOffline="/offline.png"
                lobsterHalf="/half.png"
                onOpenIMSettings={noop}
                onOpenLLMSettings={noop}
            />,
        );
        const bar = screen.getByTestId('app-status-message-bar');
        expect(bar.textContent).toContain('大模型不可达');
    });

    it('reads the limit reason out of the profile panel state', () => {
        expect(llmLimitReasonCodeOf({ limit_reason_code: 'rate_limited' })).toBe('rate_limited');
        expect(llmLimitReasonCodeOf({ assistant: { reason_code: 'quota_exhausted' } })).toBe('quota_exhausted');
        expect(llmLimitReasonCodeOf({ assistant: { reason_code: 'probe_retryable' } })).toBe('');
        expect(llmLimitReasonCodeOf({ limit_reason_code: 'nonsense' })).toBe('');
        expect(llmLimitReasonCodeOf(null)).toBe('');
    });
});

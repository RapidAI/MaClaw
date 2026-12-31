// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { type Dispatch, type SetStateAction, useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { DetectSystemProxy, SaveProxyConfig, TestProxyConfig } from '../../../../wailsjs/go/main/App';
import { corelib } from '../../../../wailsjs/go/models';
import { ProxySettingsPanel } from '../ProxySettingsPanel';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    DetectSystemProxy: vi.fn(async () => ({
        found: true,
        source: 'windows_registry',
        protocol: 'http',
        host: '127.0.0.1',
        port: '7890',
        bypass: 'localhost;127.*;::1',
    })),
    SaveProxyConfig: vi.fn(async () => undefined),
    TestProxyConfig: vi.fn(async () => ({
        ok: true,
        status: 200,
        latency_ms: 42,
        egress_ip: '203.0.113.9',
        hubcenter: {
            ok: true,
            status: 200,
            latency_ms: 28,
            endpoint: '/api/health',
        },
        internet: {
            ok: true,
            status: 200,
            latency_ms: 42,
            egress_ip: '203.0.113.9',
        },
    })),
}));

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

const t = (key: string) => key;

function renderHarness(
    initial: corelib.AppConfig,
    showToastMessage?: (message: string, duration?: number) => void,
) {
    let pushExternalConfig: Dispatch<SetStateAction<corelib.AppConfig | null>> = () => undefined;
    const Harness = () => {
        const [config, setConfig] = useState<corelib.AppConfig | null>(initial);
        pushExternalConfig = setConfig;
        return (
            <ProxySettingsPanel
                config={config}
                setConfig={setConfig}
                isWindows={true}
                lang="en"
                t={t}
                showToastMessage={showToastMessage}
            />
        );
    };
    render(<Harness />);
    return {
        pushExternalConfig: (next: corelib.AppConfig) => {
            act(() => {
                pushExternalConfig(next);
            });
        },
    };
}

describe('ProxySettingsPanel', () => {
    it('auto-saves proxy settings with all 3 default scopes when toggling on after filling host and port', async () => {
        const showToastMessage = vi.fn();
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
            showToastMessage,
        );

        expect(screen.queryByText('Save')).toBeNull();
        fireEvent.change(screen.getByPlaceholderText('proxyHostPlaceholder'), {
            target: { value: 'proxy.example.com' },
        });
        fireEvent.change(screen.getByPlaceholderText('proxyPortPlaceholder'), {
            target: { value: '1080' },
        });
        fireEvent.click(screen.getByLabelText('proxyEnabled'));

        await waitFor(() =>
            expect(SaveProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    enabled: true,
                    protocol: 'http',
                    host: 'proxy.example.com',
                    port: '1080',
                    scope_maclaw: true,
                    scope_agent: true,
                    scope_server: true,
                }),
            ),
        );
        expect((await screen.findByRole('status')).textContent).toContain('proxyTestOK');
        expect(TestProxyConfig).toHaveBeenCalledTimes(1);
    });

    it('blocks enabling and prompts user when host or port is missing', () => {
        const showToastMessage = vi.fn();
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
            showToastMessage,
        );

        const toggle = screen.getByLabelText('proxyEnabled') as HTMLInputElement;
        fireEvent.click(toggle);

        expect(toggle.checked).toBe(false);
        expect(SaveProxyConfig).not.toHaveBeenCalled();
        expect(screen.getByRole('status').textContent).toContain('proxyEnableNeedConfig');
        expect(showToastMessage).toHaveBeenCalledWith('proxyEnableNeedConfig', 4000);
    });

    it('shows a save failure banner when auto-saving returns a string error', async () => {
        const showToastMessage = vi.fn();
        vi.mocked(SaveProxyConfig).mockRejectedValueOnce('disk full');
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
            showToastMessage,
        );

        fireEvent.click(screen.getByLabelText('proxyEnabled'));

        expect((await screen.findByRole('status')).textContent).toContain('disk full');
        expect(showToastMessage).toHaveBeenCalledWith('proxySaveFailed: disk full', 5000);
    });

    it('tests the current proxy form and displays dual-target HubCenter and internet results', async () => {
        const showToastMessage = vi.fn();
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
            showToastMessage,
        );

        fireEvent.click(screen.getByText('proxyTest'));

        await waitFor(() =>
            expect(TestProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    enabled: true,
                    host: '127.0.0.1',
                    port: '7890',
                }),
            ),
        );
        const status = await screen.findByRole('status');
        expect(status.textContent).toContain('proxyTestOK');
        expect(status.textContent).toContain('proxyTestHubCenter');
        expect(status.textContent).toContain('proxyTestInternet');
        expect(status.textContent).toContain('203.0.113.9');
        expect(showToastMessage).not.toHaveBeenCalled();
    });

    it('shows partial reachability status when HubCenter succeeds but public internet fails', async () => {
        vi.mocked(TestProxyConfig).mockResolvedValueOnce({
            ok: true,
            partial: true,
            hubcenter: { ok: true, status: 200, latency_ms: 22 },
            internet: { ok: false, message: 'timeout' },
        });
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );

        fireEvent.click(screen.getByText('proxyTest'));
        const status = await screen.findByRole('status');
        expect(status.getAttribute('data-partial')).toBe('true');
        expect(status.textContent).toContain('proxyTestPartial');
        expect(status.textContent).toContain('proxyTestReachable');
        expect(status.textContent).toContain('proxyTestUnreachable');
    });

    it('checks all 3 scopes when enabling proxy with no scopes selected', async () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '1080',
            } as any),
        );

        fireEvent.click(screen.getByLabelText('proxyEnabled'));
        expect((screen.getByLabelText('proxyScopeMaclaw') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByLabelText('proxyScopeAgent') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByLabelText('proxyScopeServer') as HTMLInputElement).checked).toBe(true);
        expect(screen.queryByLabelText('proxyScopeCodingTools')).toBeNull();
        expect((await screen.findByRole('status')).textContent).toContain('proxyTestOK');
    });

    it('shows warning when proxy is enabled with 0 scopes selected via clear button', () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
                default_proxy_scope_maclaw: true,
            } as any),
        );

        fireEvent.click(screen.getByText('proxyScopeClearAll'));
        expect(screen.getByRole('alert').textContent).toContain('proxyScopeEmptyWarning');
    });

    it('parses a pasted full proxy URL into protocol, host, port, and credentials', () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );

        const hostInput = screen.getByPlaceholderText('proxyHostPlaceholder') as HTMLInputElement;
        fireEvent.change(hostInput, {
            target: { value: 'socks5:' + '//alice:s3cret@127.0.0.1:10808' },
        });

        expect(hostInput.value).toBe('127.0.0.1');
        expect((screen.getByPlaceholderText('proxyPortPlaceholder') as HTMLInputElement).value).toBe('10808');
        expect(screen.getByRole('radio', { name: 'SOCKS5' }).getAttribute('aria-checked')).toBe('true');
    });

    it('detects system proxy, populates fields, and auto-saves', async () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );

        fireEvent.click(screen.getByText('proxyDetectSystem'));

        await waitFor(() => expect(DetectSystemProxy).toHaveBeenCalled());
        expect((screen.getByPlaceholderText('proxyHostPlaceholder') as HTMLInputElement).value).toBe('127.0.0.1');
        expect((screen.getByPlaceholderText('proxyPortPlaceholder') as HTMLInputElement).value).toBe('7890');
        expect((screen.getByLabelText('proxyEnabled') as HTMLInputElement).checked).toBe(true);
        await waitFor(() =>
            expect(SaveProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    enabled: true,
                    host: '127.0.0.1',
                    port: '7890',
                }),
            ),
        );
    });

    it('disables test when the port is invalid', () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '99999',
            } as any),
        );

        expect((screen.getByText('proxyTest') as HTMLButtonElement).disabled).toBe(true);
    });

    it('disables the test button while a proxy test is in flight', async () => {
        let finish: (value: { ok: boolean; status: number; latency_ms: number }) => void = () => undefined;
        vi.mocked(TestProxyConfig).mockImplementationOnce(
            () =>
                new Promise((resolve) => {
                    finish = resolve;
                }),
        );
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );

        fireEvent.click(screen.getByText('proxyTest'));
        const testingBtn = await screen.findByText('proxyTesting');
        expect((testingBtn as HTMLButtonElement).disabled).toBe(true);
        finish({ ok: true, status: 200, latency_ms: 1 });
        await waitFor(() => expect((screen.getByText('proxyTest') as HTMLButtonElement).disabled).toBe(false));
    });

    it('brackets IPv6 hosts in status and auto-saves detected credentials', async () => {
        vi.mocked(DetectSystemProxy).mockResolvedValueOnce({
            found: true,
            source: 'env',
            protocol: 'socks5',
            host: '::1',
            port: '1080',
            username: 'alice',
            password: 'secret',
            bypass: 'localhost;::1',
        });
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );

        fireEvent.click(screen.getByText('proxyDetectSystem'));

        await waitFor(() => expect(DetectSystemProxy).toHaveBeenCalled());
        expect((await screen.findByRole('status')).textContent).toContain('socks5:' + '//[::1]:1080');
        expect((screen.getByLabelText('proxyUsername') as HTMLInputElement).value).toBe('alice');

        await waitFor(() =>
            expect(SaveProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    protocol: 'socks5',
                    host: '::1',
                    port: '1080',
                    username: 'alice',
                    password: 'secret',
                }),
            ),
        );
    });

    it('allows testing a filled proxy server even when the master switch is off', async () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );

        const testBtn = screen.getByText('proxyTest') as HTMLButtonElement;
        expect(testBtn.disabled).toBe(false);

        fireEvent.click(testBtn);
        await waitFor(() =>
            expect(TestProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    enabled: true,
                    host: '127.0.0.1',
                    port: '7890',
                }),
            ),
        );
    });

    it('does not re-run TestProxyConfig on enable if the same config was already tested', async () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );

        fireEvent.click(screen.getByText('proxyTest'));
        expect((await screen.findByRole('status')).textContent).toContain('proxyTestOK');
        expect(TestProxyConfig).toHaveBeenCalledTimes(1);

        fireEvent.click(screen.getByLabelText('proxyEnabled'));
        await waitFor(() => expect(SaveProxyConfig).toHaveBeenCalledTimes(1));
        expect(TestProxyConfig).toHaveBeenCalledTimes(1);
        expect(screen.getByRole('status').textContent).toContain('proxyTestHubCenter');
    });

    it('ignores stale test results when host changes while test is in flight', async () => {
        let finish: (value: { ok: boolean; status: number; latency_ms: number }) => void = () => undefined;
        vi.mocked(TestProxyConfig).mockImplementationOnce(
            () =>
                new Promise((resolve) => {
                    finish = resolve;
                }),
        );
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );

        fireEvent.click(screen.getByText('proxyTest'));
        await screen.findByText('proxyTesting');
        fireEvent.change(screen.getByPlaceholderText('proxyHostPlaceholder'), {
            target: { value: '127.0.0.2' },
        });
        finish({ ok: true, status: 200, latency_ms: 15 });
        await waitFor(() => expect((screen.getByText('proxyTest') as HTMLButtonElement).disabled).toBe(false));
        expect(screen.queryByRole('status')).toBeNull();
    });

    it('keeps the connectivity result visible when toggling a scope checkbox', async () => {
        renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
                default_proxy_scope_maclaw: true,
                default_proxy_scope_agent: true,
                default_proxy_scope_server: true,
            } as any),
        );

        fireEvent.click(screen.getByText('proxyTest'));
        expect((await screen.findByRole('status')).textContent).toContain('proxyTestHubCenter');

        fireEvent.click(screen.getByLabelText('proxyScopeServer'));
        expect(screen.getByRole('status').textContent).toContain('proxyTestHubCenter');
        expect(screen.getByRole('status').textContent).toContain('proxyTestInternet');
    });

    it('preserves unsaved host and port inputs when background config refreshes arrive', async () => {
        const { pushExternalConfig } = renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );

        const hostInput = screen.getByPlaceholderText('proxyHostPlaceholder') as HTMLInputElement;
        const portInput = screen.getByPlaceholderText('proxyPortPlaceholder') as HTMLInputElement;

        fireEvent.change(hostInput, { target: { value: '127.0.0.1' } });
        fireEvent.change(portInput, { target: { value: '7890' } });

        // Simulate repeated background config-changed / config-updated snapshots from backend
        // where proxy fields are still empty on disk.
        pushExternalConfig(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );
        pushExternalConfig(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );

        expect(hostInput.value).toBe('127.0.0.1');
        expect(portInput.value).toBe('7890');

        // Enabling the switch afterwards must persist the user's draft rather than the empty snapshot.
        fireEvent.click(screen.getByLabelText('proxyEnabled'));
        await waitFor(() =>
            expect(SaveProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    enabled: true,
                    host: '127.0.0.1',
                    port: '7890',
                }),
            ),
        );
    });

    it('keeps newer keystrokes when a background config echo arrives during an in-flight save', async () => {
        let resolveSave: () => void = () => undefined;
        vi.mocked(SaveProxyConfig).mockImplementationOnce(
            () =>
                new Promise<void>((resolve) => {
                    resolveSave = resolve;
                }),
        );

        const { pushExternalConfig } = renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );

        const hostInput = screen.getByPlaceholderText('proxyHostPlaceholder') as HTMLInputElement;
        fireEvent.change(hostInput, { target: { value: '10.0.0.1' } });

        // Wait for the 400ms debounced auto-save to start.
        await waitFor(() => expect(SaveProxyConfig).toHaveBeenCalledTimes(1));

        // User keeps typing while SaveProxyConfig('10.0.0.1') is still in flight.
        fireEvent.change(hostInput, { target: { value: '10.0.0.12' } });

        // Backend emits config-changed for the earlier '10.0.0.1' write.
        pushExternalConfig(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '10.0.0.1',
                default_proxy_port: '7890',
            } as any),
        );
        resolveSave();

        await waitFor(() => expect(SaveProxyConfig).toHaveBeenCalledTimes(2));
        expect(hostInput.value).toBe('10.0.0.12');
        expect(SaveProxyConfig).toHaveBeenLastCalledWith(
            expect.objectContaining({
                host: '10.0.0.12',
                port: '7890',
            }),
        );
    });

    it('still adopts external config updates for fields the user has not edited', () => {
        const { pushExternalConfig } = renderHarness(
            new corelib.AppConfig({
                default_proxy_enabled: false,
                default_proxy_protocol: 'http',
                default_proxy_host: '',
                default_proxy_port: '',
            } as any),
        );

        pushExternalConfig(
            new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'socks5',
                default_proxy_host: '10.1.2.3',
                default_proxy_port: '1080',
            } as any),
        );

        expect((screen.getByPlaceholderText('proxyHostPlaceholder') as HTMLInputElement).value).toBe('10.1.2.3');
        expect((screen.getByPlaceholderText('proxyPortPlaceholder') as HTMLInputElement).value).toBe('1080');
        expect((screen.getByLabelText('proxyEnabled') as HTMLInputElement).checked).toBe(true);
    });

    it('does not flush debounced auto-save early when parent re-renders with a new t callback', async () => {
        vi.useFakeTimers();
        try {
            const setConfig = vi.fn();
            const initial = new corelib.AppConfig({
                default_proxy_enabled: true,
                default_proxy_protocol: 'http',
                default_proxy_host: '127.0.0.1',
                default_proxy_port: '7890',
            } as any);

            const { rerender } = render(
                <ProxySettingsPanel
                    config={initial}
                    setConfig={setConfig}
                    isWindows={true}
                    lang="en"
                    t={(key) => key}
                />,
            );

            fireEvent.change(screen.getByPlaceholderText('proxyHostPlaceholder'), {
                target: { value: '10.0.0.1' },
            });

            // Typing must stay local to the panel instead of re-rendering the entire App tree.
            expect(setConfig).not.toHaveBeenCalled();

            // Parent re-renders with a brand-new `t` closure before the 400ms debounce expires.
            rerender(
                <ProxySettingsPanel
                    config={initial}
                    setConfig={setConfig}
                    isWindows={true}
                    lang="en"
                    t={(key) => `${key}`}
                />,
            );
            expect(SaveProxyConfig).not.toHaveBeenCalled();

            await act(async () => {
                vi.advanceTimersByTime(450);
                await Promise.resolve();
            });
            expect(SaveProxyConfig).toHaveBeenCalledTimes(1);
            expect(SaveProxyConfig).toHaveBeenCalledWith(
                expect.objectContaining({
                    host: '10.0.0.1',
                    port: '7890',
                }),
            );
        } finally {
            vi.useRealTimers();
        }
    });
});

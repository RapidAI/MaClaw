// @vitest-environment jsdom
import { StrictMode } from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup, act } from '@testing-library/react';

const GetMaclawLLMProvidersMock = vi.fn();
const SaveMaclawLLMProvidersMock = vi.fn();
const TestMaclawLLMMock = vi.fn();
const TestAndSaveMaclawLLMProvidersMock = vi.fn();
const GetMaclawAgentMaxIterationsMock = vi.fn();
const GetMaclawLLMThinkingModeMock = vi.fn();
const SetMaclawLLMThinkingModeMock = vi.fn();
const GetSubAgentConcurrencyMock = vi.fn();
const GetHubLLMServiceStatusMock = vi.fn();
const FetchProviderModelsMock = vi.fn();
const CreateMobileLLMDesktopQRSessionMock = vi.fn();
const LoadConfigMock = vi.fn();
const EventsOnMock = vi.fn();
const StartOpenAIOAuthMock = vi.fn();
const StartOpenCodeZenLoginMock = vi.fn();
const StartZhipuCodingOAuthMock = vi.fn();
const WaitZhipuCodingOAuthMock = vi.fn();
const StartXAIOAuthMock = vi.fn();
const StartWorkBuddyOAuthMock = vi.fn();
const StartKimiCodeOAuthMock = vi.fn();
const WaitKimiCodeOAuthMock = vi.fn();
const StartMiniMaxCodeOAuthMock = vi.fn();
const WaitMiniMaxCodeOAuthMock = vi.fn();
const StartCursorOAuthMock = vi.fn();
const WaitCursorOAuthMock = vi.fn();
const StartDevEcoOAuthMock = vi.fn();
const WaitDevEcoOAuthMock = vi.fn();
const CancelXAIOAuthMock = vi.fn();
const FetchCodeGenModelsMock = vi.fn();
const StartCodeGenProviderSSOEmbeddedMock = vi.fn();
const WaitCodeGenSSOResultMock = vi.fn();
const CancelCodeGenSSOPollingMock = vi.fn();
const ImportExternalAgentsMock = vi.fn();
const GetMoAConfigMock = vi.fn();
    const SaveMoAConfigMock = vi.fn();
const GetMaclawLLMProfilePanelStateMock = vi.fn();
const SaveMaclawLLMProfilesMock = vi.fn();

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetMaclawLLMProviders: (...args: unknown[]) => GetMaclawLLMProvidersMock(...args),
    SaveMaclawLLMProviders: (...args: unknown[]) => SaveMaclawLLMProvidersMock(...args),
    TestMaclawLLM: (...args: unknown[]) => TestMaclawLLMMock(...args),
    TestAndSaveMaclawLLMProviders: (...args: unknown[]) => TestAndSaveMaclawLLMProvidersMock(...args),
    GetMaclawAgentMaxIterations: (...args: unknown[]) => GetMaclawAgentMaxIterationsMock(...args),
    GetMaclawLLMThinkingMode: (...args: unknown[]) => GetMaclawLLMThinkingModeMock(...args),
    GetSubAgentConcurrency: (...args: unknown[]) => GetSubAgentConcurrencyMock(...args),
    GetHubLLMServiceStatus: (...args: unknown[]) => GetHubLLMServiceStatusMock(...args),
    LoadConfig: (...args: unknown[]) => LoadConfigMock(...args),
    SetMaclawAgentMaxIterations: vi.fn(),
    SetMaclawLLMThinkingMode: (...args: unknown[]) => SetMaclawLLMThinkingModeMock(...args),
    SetSubAgentConcurrency: vi.fn(),
    StartOpenAIOAuth: (...args: unknown[]) => StartOpenAIOAuthMock(...args),
    StartOpenCodeZenLogin: (...args: unknown[]) => StartOpenCodeZenLoginMock(...args),
    StartZhipuCodingOAuth: (...args: unknown[]) => StartZhipuCodingOAuthMock(...args),
    WaitZhipuCodingOAuth: (...args: unknown[]) => WaitZhipuCodingOAuthMock(...args),
    CancelZhipuCodingOAuth: vi.fn(),
    StartXAIOAuth: (...args: unknown[]) => StartXAIOAuthMock(...args),
    StartDevinLogin: vi.fn(),
    WaitDevinLogin: vi.fn(),
    CompleteDevinLoginWithToken: vi.fn(),
    CancelDevinLogin: vi.fn(),
    StartWorkBuddyOAuth: (...args: unknown[]) => StartWorkBuddyOAuthMock(...args),
    StartKimiCodeOAuth: (...args: unknown[]) => StartKimiCodeOAuthMock(...args),
    WaitKimiCodeOAuth: (...args: unknown[]) => WaitKimiCodeOAuthMock(...args),
    CancelKimiCodeOAuth: vi.fn(),
    StartMiniMaxCodeOAuth: (...args: unknown[]) => StartMiniMaxCodeOAuthMock(...args),
    WaitMiniMaxCodeOAuth: (...args: unknown[]) => WaitMiniMaxCodeOAuthMock(...args),
    CancelMiniMaxCodeOAuth: vi.fn(),
    StartCursorOAuth: (...args: unknown[]) => StartCursorOAuthMock(...args),
    WaitCursorOAuth: (...args: unknown[]) => WaitCursorOAuthMock(...args),
    CancelCursorOAuth: vi.fn(),
    StartDevEcoOAuth: (...args: unknown[]) => StartDevEcoOAuthMock(...args),
    WaitDevEcoOAuth: (...args: unknown[]) => WaitDevEcoOAuthMock(...args),
    CancelDevEcoOAuth: vi.fn(),
    CancelXAIOAuth: (...args: unknown[]) => CancelXAIOAuthMock(...args),
    CancelWorkBuddyOAuth: vi.fn(),
    CancelOpenAIOAuth: vi.fn(),
    ImportCodexAuth: vi.fn(),
    ImportExternalAgents: (...args: unknown[]) => ImportExternalAgentsMock(...args),
    FetchCodeGenModels: (...args: unknown[]) => FetchCodeGenModelsMock(...args),
    StartCodeGenProviderSSOEmbedded: (...args: unknown[]) => StartCodeGenProviderSSOEmbeddedMock(...args),
    WaitCodeGenSSOResult: (...args: unknown[]) => WaitCodeGenSSOResultMock(...args),
    CancelCodeGenSSOPolling: (...args: unknown[]) => CancelCodeGenSSOPollingMock(...args),
    FetchProviderModels: (...args: unknown[]) => FetchProviderModelsMock(...args),
    CreateMobileLLMDesktopQRSession: (...args: unknown[]) => CreateMobileLLMDesktopQRSessionMock(...args),
    SaveCodeGenModelChoice: vi.fn(),
    GetMoAConfig: (...args: unknown[]) => GetMoAConfigMock(...args),
    SaveMoAConfig: (...args: unknown[]) => SaveMoAConfigMock(...args),
    GetMaclawLLMProfilePanelState: (...args: unknown[]) => GetMaclawLLMProfilePanelStateMock(...args),
    SaveMaclawLLMProfiles: (...args: unknown[]) => SaveMaclawLLMProfilesMock(...args),
    GetMoASessionState: vi.fn().mockResolvedValue({ sticky: false }),
    SetMoASticky: vi.fn(),
    TokenBankListShareAudiences: vi.fn().mockResolvedValue({ hubs: [], tenants: [] }),
    TokenBankCreateShare: vi.fn(),
    TokenBankListShares: vi.fn().mockResolvedValue({ shares: [] }),
    TokenBankListShareModels: vi.fn().mockResolvedValue({ models: [] }),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (...args: unknown[]) => {
        EventsOnMock(...args);
        return vi.fn();
    },
    EventsOff: vi.fn(),
}));

vi.mock('../providerLogos', async () => {
    const actual = await vi.importActual<typeof import('../providerLogos')>('../providerLogos');
    return { ...actual, PROVIDER_LOGOS: {} };
});
vi.mock('../UsageDisplay', () => ({ UsageDisplay: () => <div>OpenAI Usage</div> }));
vi.mock('../TokenUsagePanel', () => ({ TokenUsagePanel: () => null }));
const { showConfirmMock } = vi.hoisted(() => ({
    showConfirmMock: vi.fn(async (..._args: any[]): Promise<boolean> => false),
}));
vi.mock('../LLMProfileAssignments', () => ({
    LLMProfileAssignments: ({ descriptionAction, agentProviderSwitch }: { descriptionAction?: unknown; agentProviderSwitch?: { providerName?: string; model?: string } | null }) => (
        <>
            {descriptionAction ?? null}
            {agentProviderSwitch?.providerName ? <div data-testid="agent-provider-switch">{agentProviderSwitch.providerName}{agentProviderSwitch.model ? `:${agentProviderSwitch.model}` : ""}</div> : null}
        </>
    ),
}));
vi.mock('../../CustomDialog', () => ({
    useDialog: () => ({
        showAlert: vi.fn(),
        showConfirm: showConfirmMock,
        showPrompt: vi.fn(),
    }),
}));

import { LLMConfigPanel } from '../LLMConfigPanel';
import { resetProviderDialogDeepLinkForTests } from '../useProviderDialogDeepLink';
import { canQueryOpenAIOrganizationCosts, formatProviderTestError, formatProviderTestErrorOrFallback, hubOfficialStatus, isProviderTestCancelMessage, KNOWN_OPENAI_ENDPOINTS } from '../LLMConfigPanelShared';

/**
 * Stable locators for the two comboboxes in the provider form. The model
 * field is the page's only role=combobox INPUT (ProviderModelCombobox); the
 * quick-fill select is identified by one of its known option values. Index
 * access ([0]/[1]) silently targets the wrong field when section order
 * changes, so every site goes through these.
 */
const modelComboboxInput = () => {
    const hit = screen.getAllByRole('combobox').find(el => el.tagName === 'INPUT');
    if (!hit) throw new Error('model combobox input not found');
    return hit;
};
const quickFillSelect = (optionValue: string) => {
    const hit = screen.getAllByRole('combobox').find(el =>
        Array.from(el.querySelectorAll('option')).some(option => option.value === optionValue));
    if (!hit) throw new Error(`quick-fill select with option ${optionValue} not found`);
    return hit;
};

describe('LLMConfigPanel test-and-save flow', () => {
    beforeEach(() => {
        resetProviderDialogDeepLinkForTests();
        vi.clearAllMocks();
        showConfirmMock.mockResolvedValue(false);
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
            ],
            current: 'Custom1',
        });
        SaveMaclawLLMProvidersMock.mockResolvedValue(undefined);
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'hello', supports_vision: false });
        GetMaclawAgentMaxIterationsMock.mockResolvedValue(12);
        GetMaclawLLMThinkingModeMock.mockResolvedValue('');
        SetMaclawLLMThinkingModeMock.mockResolvedValue(undefined);
        GetSubAgentConcurrencyMock.mockResolvedValue(2);
        GetHubLLMServiceStatusMock.mockResolvedValue({ active: false });
        GetMoAConfigMock.mockResolvedValue({ enabled: false, presets: {} });
        SaveMoAConfigMock.mockResolvedValue(undefined);
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [{ id: 'custom1', name: 'Custom1', model: '', models: [], supports_vision: false }],
            profiles: { version: 1, assistant: { provider_id: 'custom1', model: '' }, coding: { inherit_assistant: true } },
            assistant: { profile: 'assistant', provider_id: 'custom1', provider_name: 'Custom1', model: '', health: 'unverified' },
            coding: { profile: 'coding', provider_id: 'custom1', provider_name: 'Custom1', model: '', inherit_assistant: true, health: 'unverified' },
            revision: 'test-revision',
        });
        SaveMaclawLLMProfilesMock.mockResolvedValue(undefined);
        FetchProviderModelsMock.mockResolvedValue([{ id: 'gpt-test', name: 'GPT Test' }]);
        FetchCodeGenModelsMock.mockResolvedValue([]);
        StartCodeGenProviderSSOEmbeddedMock.mockResolvedValue({});
        WaitCodeGenSSOResultMock.mockResolvedValue({ message: 'SSO authenticated', model_id: 'auto' });
        ImportExternalAgentsMock.mockResolvedValue({ imported: [], skipped: [], current: 'Custom1' });
        CreateMobileLLMDesktopQRSessionMock.mockResolvedValue({
            status: 'created',
            session_id: 'mlqr_test',
            expires_at: '2026-07-02T12:00:00Z',
            qr_payload: '{"v":2,"type":"maclaw_mobile_llm_authorization","session_id":"mlqr_test","hub_url":"https://tenant-a.maclaw.top"}',
        });
        LoadConfigMock.mockResolvedValue({ remote_hub_url: 'https://hub.example.com/', remote_viewer_token: 'viewer token' });
    });

    afterEach(() => {
        vi.useRealTimers();
        cleanup();
    });

    it('tests first, then saves providers with final supports_vision', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({
            message: 'hello',
            supports_vision: true,
        });
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [{ id: 'custom1', name: 'Custom1', model: 'gpt-test', models: ['gpt-test'], supports_vision: true }],
            profiles: { version: 1, assistant: { provider_id: 'custom1', model: 'gpt-test' }, coding: { inherit_assistant: true } },
            assistant: { profile: 'assistant', provider_id: 'custom1', provider_name: 'Custom1', model: 'gpt-test', health: 'configured' },
            coding: { profile: 'coding', provider_id: 'custom1', provider_name: 'Custom1', model: 'gpt-test', inherit_assistant: true, health: 'configured' },
            revision: 'test-revision',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Fetch' }));

        await waitFor(() => {
            expect(FetchProviderModelsMock).toHaveBeenCalledWith('https://api.example.com/v1', 'secret', 'openai', 'openclaw');
        });

        fireEvent.change(modelComboboxInput(), { target: { value: 'gpt-test' } });

        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({
                    name: 'Custom1',
                    url: 'https://api.example.com/v1',
                    key: 'secret',
                    model: 'gpt-test',
                    models: expect.arrayContaining(['gpt-test']),
                })],
                'Custom1',
                'Custom1',
            );
        });

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledTimes(1);
        });

        expect(await screen.findByText(/Vision support: enabled/)).toBeTruthy();
        expect(showConfirmMock).not.toHaveBeenCalled();
    });

    it('offers to switch the agent after a different provider is tested and saved', async () => {
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [
                { id: 'custom1', name: 'Custom1', model: 'gpt-test' },
                { id: 'openai', name: 'OpenAI', model: 'gpt-4o' },
            ],
            profiles: { version: 1, assistant: { provider_id: 'openai', model: 'gpt-4o' }, coding: { inherit_assistant: true } },
            assistant: { provider_id: 'openai', provider_name: 'OpenAI', model: 'gpt-4o' },
            revision: 'test-revision',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.change(modelComboboxInput(), { target: { value: 'gpt-test' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => expect(showConfirmMock).toHaveBeenCalledTimes(1));
        const [message, title, options] = showConfirmMock.mock.calls[0];
        expect(title).toBe('Switch provider');
        expect(message).toContain('Switch the agent provider to "Custom1"?');
        expect(message).toContain('Choose a model and save the assignment for it to take effect.');
        expect(options).toEqual({ confirmText: 'Switch', cancelText: 'Not now' });
        expect(screen.getByRole('dialog')).toBeTruthy();
        expect(screen.queryByTestId('agent-provider-switch')).toBeNull();
    });

    it('closes provider management and hands the saved provider to model assignment when the user agrees', async () => {
        showConfirmMock.mockResolvedValue(true);
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [{ id: 'openai', name: 'OpenAI', model: 'gpt-4o' }],
            profiles: { version: 1, assistant: { provider_id: 'openai', model: 'gpt-4o' }, coding: { inherit_assistant: true } },
            assistant: { provider_id: 'openai', provider_name: 'OpenAI', model: 'gpt-4o' },
            revision: 'test-revision',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.change(modelComboboxInput(), { target: { value: 'gpt-test' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        expect(await screen.findByTestId('agent-provider-switch')).toHaveProperty('textContent', 'Custom1:gpt-test');
        expect(screen.queryByRole('dialog')).toBeNull();
    });

    it('focuses the model without asking when the assistant already uses that provider', async () => {
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [{ id: 'custom1', name: 'Custom1', model: 'old-model' }],
            profiles: { version: 1, assistant: { provider_id: 'custom1', model: 'old-model' }, coding: { inherit_assistant: true } },
            assistant: { provider_id: 'custom1', provider_name: 'Custom1', model: 'old-model' },
            revision: 'test-revision',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.change(modelComboboxInput(), { target: { value: 'gpt-test' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        expect(await screen.findByTestId('agent-provider-switch')).toHaveProperty('textContent', 'Custom1:gpt-test');
        expect(showConfirmMock).not.toHaveBeenCalled();
        expect(screen.queryByRole('dialog')).toBeNull();
    });

    it('offers both saved Xingchen models before fetching', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [{
                name: '星辰大模型',
                url: 'https://api-maas.teleai.com.cn/v1',
                key: 'ty-key',
                model: 'TeleChat3-438B-A24B',
                models: ['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B'],
                protocol: 'openai',
            }],
            current: '星辰大模型',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Show model list' }));

        expect(await screen.findByRole('option', { name: 'TeleChat3-438B-A24B' })).toBeTruthy();
        expect(screen.getByRole('option', { name: 'Xing4.0-29B-A4B' })).toBeTruthy();
        expect(FetchProviderModelsMock).not.toHaveBeenCalled();
    });

    it('replaces the open model list when quick-fill changes the catalog', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [{
                name: 'Custom1',
                url: 'https://old.example/v1',
                key: 'k',
                model: 'old-model',
                models: ['old-model'],
                protocol: 'openai',
                is_custom: true,
            }],
            current: 'Custom1',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        const quickFill = screen.getAllByRole('combobox').find(element =>
            Array.from(element.querySelectorAll('option')).some(option => option.value === '星辰大模型'),
        );
        expect(quickFill).toBeTruthy();
        fireEvent.change(quickFill!, { target: { value: '星辰大模型' } });
        fireEvent.click(screen.getByRole('button', { name: 'Show model list' }));

        expect(await screen.findByRole('option', { name: 'Xing4.0-29B-A4B' })).toBeTruthy();
        expect(screen.queryByRole('option', { name: 'old-model' })).toBeNull();
    });

    it('keeps configuration unavailable until a slow provider read has completed', async () => {
        let resolveProviders: ((value: unknown) => void) | undefined;
        GetMaclawLLMProvidersMock.mockImplementationOnce(() => new Promise(resolve => {
            resolveProviders = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        // The independent settings calls finish first, as they can on a slow
        // desktop. The action is disabled until the local config is known, so
        // a pending read cannot be mistaken for an empty provider list.
        const configureButton = await screen.findByRole('button', { name: 'Manage providers' });
        expect((configureButton as HTMLButtonElement).disabled).toBe(true);
        expect(screen.getByText('Reading saved providers…')).toBeTruthy();

        await act(async () => {
            resolveProviders?.({
                providers: [{ name: 'Slow provider', url: 'https://api.example.com/v1', key: 'secret', model: 'model-1' }],
                current: 'Slow provider',
            });
        });

        await waitFor(() => expect((configureButton as HTMLButtonElement).disabled).toBe(false));
        fireEvent.click(configureButton);
        expect(await screen.findByRole('button', { name: 'Slow provider' })).toBeTruthy();
        expect(screen.getByRole('button', { name: 'None' })).toBeTruthy();
    });

    it('keeps the settings surface available while the provider read is pending', async () => {
        GetMaclawLLMProvidersMock.mockImplementationOnce(() => new Promise(() => {}));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        expect(await screen.findByText('Agent Max Iterations')).toBeTruthy();
        expect(screen.getByText('Reading saved providers…')).toBeTruthy();
        expect((screen.getByRole('button', { name: 'Manage providers' }) as HTMLButtonElement).disabled).toBe(true);
        expect((screen.getByRole('button', { name: 'Mobile QR' }) as HTMLButtonElement).disabled).toBe(true);
    });

    it('keeps waiting after five seconds and explains that the provider read is slow', async () => {
        vi.useFakeTimers();
        let resolveProviders: ((value: unknown) => void) | undefined;
        GetMaclawLLMProvidersMock.mockImplementationOnce(() => new Promise(resolve => {
            resolveProviders = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(5000); });

        expect(screen.getByText('Still reading saved providers…')).toBeTruthy();
        expect((screen.getByRole('button', { name: 'Manage providers' }) as HTMLButtonElement).disabled).toBe(true);

        await act(async () => {
            resolveProviders?.({
                providers: [{ name: 'Slow provider', url: 'https://api.example.com/v1', key: 'secret', model: 'model-1' }],
                current: 'Slow provider',
            });
            await Promise.resolve();
        });
        expect((screen.getByRole('button', { name: 'Manage providers' }) as HTMLButtonElement).disabled).toBe(false);
    });

    it('offers retry when the provider bridge throws synchronously', async () => {
        GetMaclawLLMProvidersMock.mockImplementationOnce(() => {
            throw new Error('bridge unavailable');
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        expect(await screen.findByText("Couldn't read LLM providers. Click retry.")).toBeTruthy();
        const configureButton = screen.getByRole('button', { name: 'Manage providers' }) as HTMLButtonElement;
        expect(configureButton.disabled).toBe(true);
        fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
        await waitFor(() => expect(GetMaclawLLMProvidersMock).toHaveBeenCalledTimes(2));
        await waitFor(() => expect((screen.getByRole('button', { name: 'Manage providers' }) as HTMLButtonElement).disabled).toBe(false));
    });

    it('does not let an older Hub status response overwrite a newer one', async () => {
        let resolveFirstStatus: ((value: unknown) => void) | undefined;
        GetHubLLMServiceStatusMock
            .mockImplementationOnce(() => new Promise(resolve => { resolveFirstStatus = resolve; }))
            .mockResolvedValueOnce({ active: true });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        await waitFor(() => expect(GetHubLLMServiceStatusMock).toHaveBeenCalledTimes(2));
        await act(async () => {
            resolveFirstStatus?.({ active: false });
            await Promise.resolve();
        });

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        expect(await screen.findByRole('button', { name: 'MaClaw Official' })).toBeTruthy();
    });

    it('does not apply a provider result after the panel has unmounted', async () => {
        let resolveProviders: ((value: unknown) => void) | undefined;
        GetMaclawLLMProvidersMock.mockImplementationOnce(() => new Promise(resolve => {
            resolveProviders = resolve;
        }));

        const view = render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        view.unmount();
        await act(async () => {
            resolveProviders?.({
                providers: [{ name: 'Late provider', url: 'https://api.example.com/v1', key: 'secret', model: 'model-1' }],
                current: 'Late provider',
            });
            await Promise.resolve();
        });

        expect(screen.queryByText('Late provider')).toBeNull();
    });

    it('preserves confirmed vision support when the probe is inconclusive', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Custom1', url: 'https://api.example.com/v1', key: 'secret', model: 'gpt-test', protocol: 'openai', is_custom: true, supports_vision: true },
            ],
            current: 'Custom1',
        });
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [{ id: 'custom1', name: 'Custom1', model: 'gpt-test', models: ['gpt-test'], supports_vision: true }],
            profiles: { version: 1, assistant: { provider_id: 'custom1', model: 'gpt-test' }, coding: { inherit_assistant: true } },
            assistant: { profile: 'assistant', provider_id: 'custom1', provider_name: 'Custom1', model: 'gpt-test', health: 'configured' },
            coding: { profile: 'coding', provider_id: 'custom1', provider_name: 'Custom1', model: 'gpt-test', inherit_assistant: true, health: 'configured' },
            revision: 'test-revision',
        });
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({
            message: 'hello',
            supports_vision: false,
            vision_probe_status: 'inconclusive',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('sk-...'), { target: { value: 'updated-secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledTimes(1);
        });
        expect(await screen.findByText(/Vision support: not confirmed/)).toBeTruthy();
    });

    it('removes a text-only model from the confirmed vision-model list after a probe', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'Custom1', url: 'https://api.example.com/v1', key: 'secret', model: 'text-model', protocol: 'openai', is_custom: true,
                    supports_vision: true, vision_models: ['vision-model', 'text-model'],
                },
            ],
            current: 'Custom1',
        });
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'hello', supports_vision: false });
		FetchCodeGenModelsMock.mockResolvedValue([]);

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('sk-...'), { target: { value: 'updated-secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledTimes(1);
        });
    });

    it('persists the global thinking level via the thinking card', async () => {
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        const autoButton = await screen.findByTestId('thinking-mode-auto');
        expect(autoButton.getAttribute('aria-pressed')).toBe('true');

        fireEvent.click(screen.getByTestId('thinking-mode-none'));
        await waitFor(() => {
            expect(SetMaclawLLMThinkingModeMock).toHaveBeenCalledWith('none');
        });

        fireEvent.click(screen.getByTestId('thinking-mode-low'));
        await waitFor(() => {
            expect(SetMaclawLLMThinkingModeMock).toHaveBeenCalledWith('low');
        });

        fireEvent.click(screen.getByTestId('thinking-mode-max'));
        await waitFor(() => {
            expect(SetMaclawLLMThinkingModeMock).toHaveBeenCalledWith('max');
        });
    });

    it('reflects the loaded global thinking mode as active', async () => {
        GetMaclawLLMThinkingModeMock.mockResolvedValue('none');

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        const offButton = await screen.findByTestId('thinking-mode-none');
        await waitFor(() => {
            expect(offButton.getAttribute('aria-pressed')).toBe('true');
        });
        expect(offButton.className).toContain('is-active');
    });

    it('keeps the custom User-Agent input after the value is cleared', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'WorkBuddy 国内版', url: 'https://copilot.tencent.com/v2', key: 'token', model: 'glm-5.3',
                    protocol: 'openai', auth_type: 'oauth', agent_type: 'workbuddy', supports_vision: false,
                },
            ],
            current: 'WorkBuddy 国内版',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        // The User-Agent identity now lives in the collapsed 高级参数 row.
        fireEvent.click(await screen.findByTestId('llm-config-advanced-toggle'));

        const input = await screen.findByPlaceholderText('Custom User-Agent') as HTMLInputElement;
        expect(input.value).toBe('workbuddy');

        fireEvent.change(input, { target: { value: '' } });
        const cleared = screen.getByPlaceholderText('Custom User-Agent') as HTMLInputElement;
        expect(cleared.value).toBe('');

        fireEvent.change(cleared, { target: { value: 'w' } });
        fireEvent.change(screen.getByPlaceholderText('Custom User-Agent'), { target: { value: '' } });
        const emptied = screen.getByPlaceholderText('Custom User-Agent') as HTMLInputElement;
        expect(emptied.value).toBe('');
        fireEvent.blur(emptied);
        expect((screen.getByPlaceholderText('Custom User-Agent') as HTMLInputElement).value).toBe('workbuddy');

        fireEvent.change(screen.getByPlaceholderText('Custom User-Agent'), { target: { value: 'new-agent' } });
        expect((screen.getByPlaceholderText('Custom User-Agent') as HTMLInputElement).value).toBe('new-agent');

        fireEvent.change(screen.getByPlaceholderText('Custom User-Agent'), { target: { value: 'Cursor' } });
        expect((screen.getByPlaceholderText('Custom User-Agent') as HTMLInputElement).value).toBe('Cursor');
        fireEvent.change(screen.getByPlaceholderText('Custom User-Agent'), { target: { value: 'CursorX' } });
        expect((screen.getByPlaceholderText('Custom User-Agent') as HTMLInputElement).value).toBe('CursorX');
    });

    it('drops an in-progress User-Agent when quick-fill replaces the provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [{
                name: 'Custom1', url: '', key: 'secret', model: '', protocol: 'openai', is_custom: true, supports_vision: false,
            }],
            current: 'Custom1',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('llm-config-advanced-toggle'));
        fireEvent.click(screen.getByRole('button', { name: 'Custom' }));
        fireEvent.change(screen.getByPlaceholderText('Custom User-Agent'), { target: { value: 'temp-agent' } });

        const quickFill = screen.getAllByRole('combobox').find(element =>
            Array.from(element.querySelectorAll('option')).some(option => option.value === 'OpenAI Official'),
        );
        fireEvent.change(quickFill!, { target: { value: 'OpenAI Official' } });

        expect(screen.queryByDisplayValue('temp-agent')).toBeNull();
        expect(screen.getByRole('button', { name: 'openclaw' }).className).toContain('is-active');
        fireEvent.click(screen.getByRole('button', { name: 'Fetch' }));
        await waitFor(() => {
            expect(FetchProviderModelsMock).toHaveBeenCalledWith(
                'https://api.openai.com/v1', 'secret', 'openai', 'openclaw',
            );
        });
    });

    it('discards an uncommitted User-Agent when the dialog closes', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [{
                name: 'WorkBuddy 国内版', url: 'https://copilot.tencent.com/v2', key: 'token', model: 'glm-5.3',
                protocol: 'openai', auth_type: 'oauth', agent_type: 'workbuddy', supports_vision: false,
            }],
            current: 'WorkBuddy 国内版',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('llm-config-advanced-toggle'));
        fireEvent.change(await screen.findByPlaceholderText('Custom User-Agent'), { target: { value: 'temp-agent' } });
        fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('llm-config-advanced-toggle'));
        expect((await screen.findByPlaceholderText('Custom User-Agent') as HTMLInputElement).value).toBe('workbuddy');
    });

    it('saves a custom User-Agent value', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'hello', supports_vision: false });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('llm-config-advanced-toggle'));
        fireEvent.click(screen.getByRole('button', { name: 'Custom' }));
        fireEvent.change(screen.getByPlaceholderText('Custom User-Agent'), { target: { value: 'myagent' } });
        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Fetch' }));

        await waitFor(() => {
            expect(FetchProviderModelsMock).toHaveBeenCalledWith('https://api.example.com/v1', 'secret', 'openai', 'myagent');
        });
        fireEvent.change(modelComboboxInput(), { target: { value: 'gpt-test' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({ name: 'Custom1', agent_type: 'myagent' })], 'Custom1', 'Custom1',
            );
        });
    });

    it('requires a real Test & Save for an authenticated SSO provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'CodeGen', url: 'https://codegen.example/v1', key: 'sso-token', model: 'sso-model',
                    protocol: 'openai', auth_type: 'sso', supports_vision: false,
                },
            ],
            current: 'CodeGen',
        });
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'hello', supports_vision: false });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'CodeGen' }));
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({ name: 'CodeGen', auth_type: 'sso', key: 'sso-token' })],
                'CodeGen',
                'CodeGen',
            );
        });
    });

    it('logs into CodeGen from the provider dialog without an API key or onboarding flow', async () => {
        const before = [
            { name: 'OpenAI', url: 'https://example.com/v1', key: 'other', model: 'gpt-test', auth_type: 'oauth' },
            { name: 'CodeGen', url: 'https://codegen.qianxin-inc.cn/api/v1', key: '', model: 'qax-codegen/Auto', auth_type: 'sso' },
        ];
        GetMaclawLLMProvidersMock.mockResolvedValueOnce({ providers: before, current: 'OpenAI' });
        GetMaclawLLMProvidersMock.mockResolvedValue({ providers: [
            before[0], { ...before[1], key: 'fresh-sso-token' },
        ], current: 'OpenAI' });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'CodeGen' }));
        expect(screen.getByTestId('codegen-sso-login')).toBeTruthy();
        expect(screen.queryByPlaceholderText('sk-...')).toBeNull();
        expect((screen.getByRole('button', { name: 'Test & Save' }) as HTMLButtonElement).disabled).toBe(true);
        fireEvent.click(screen.getByTestId('codegen-sso-login'));
        await waitFor(() => expect(WaitCodeGenSSOResultMock).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(screen.getByText(/SSO authenticated, but the model connection is not verified/)).toBeTruthy());
        expect(StartCodeGenProviderSSOEmbeddedMock).toHaveBeenCalledTimes(1);
        expect(screen.getByText('Re-run Enterprise SSO Login')).toBeTruthy();
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('cancels a pending CodeGen SSO login without accepting a late result', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [{ name: 'CodeGen', url: 'https://codegen.qianxin-inc.cn/api/v1', key: '', model: 'qax-codegen/Auto', auth_type: 'sso' }],
            current: 'CodeGen',
        });
        let resolveLogin!: (value: { message: string }) => void;
        WaitCodeGenSSOResultMock.mockReturnValue(new Promise(resolve => { resolveLogin = resolve; }));

        render(<LLMConfigPanel lang="en" />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'CodeGen' }));
        fireEvent.click(screen.getByTestId('codegen-sso-login'));
        fireEvent.click(await screen.findByTestId('codegen-sso-cancel'));
        expect(CancelCodeGenSSOPollingMock).toHaveBeenCalledTimes(1);
        await act(async () => resolveLogin({ message: 'late success' }));
        expect(screen.queryByText('late success')).toBeNull();
    });

    it('shows the Volcengine Agent Plan provider chip without protocol variants', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai' },
                { name: '\u706b\u5c71\u5f15\u64ce Agent Plan', url: 'https://ark.cn-beijing.volces.com/api/plan/v3', key: '', model: 'glm-5.2', protocol: 'openai', wire_api: 'responses', supports_vision: false },
                { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
            ],
            current: 'Custom1',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        expect(await screen.findByRole('button', { name: 'Volcengine Agent Plan' })).toBeTruthy();
    });

    it('rolls back the reasoning selection and reports an error when saving fails', async () => {
        SetMaclawLLMThinkingModeMock.mockRejectedValueOnce(new Error('offline'));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        // Default is auto; switching off fails and must roll back to Auto.
        const offButton = await screen.findByTestId('thinking-mode-none');
        fireEvent.click(offButton);

        await waitFor(() => {
            expect(SetMaclawLLMThinkingModeMock).toHaveBeenCalledWith('none');
            expect(screen.getByRole('alert').textContent).toContain("Couldn't save the reasoning setting");
        });
        expect(screen.getByTestId('thinking-mode-auto').getAttribute('aria-pressed')).toBe('true');
    });

    it('prevents duplicate reasoning saves before React applies the disabled state', async () => {
        let resolveSave: (() => void) | undefined;
        SetMaclawLLMThinkingModeMock.mockImplementationOnce(() => new Promise<void>(resolve => { resolveSave = resolve; }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        const offButton = await screen.findByTestId('thinking-mode-none');
        fireEvent.click(offButton);
        fireEvent.click(offButton);
        expect(SetMaclawLLMThinkingModeMock).toHaveBeenCalledTimes(1);

        act(() => { resolveSave?.(); });
        await waitFor(() => expect((offButton as HTMLButtonElement).disabled).toBe(false));
    });

    it('disables model fetch for Volcengine Agent Plan (preset model, enter manually)', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: '\u706b\u5c71\u5f15\u64ce Agent Plan', url: 'https://ark.cn-beijing.volces.com/api/plan/v3', key: 'secret', model: 'glm-5.2', protocol: 'openai', wire_api: 'responses', supports_vision: false },
            ],
            current: '\u706b\u5c71\u5f15\u64ce Agent Plan',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        // Product intentionally disables Fetch for this preset provider.
        const fetchBtn = screen.queryByRole('button', { name: 'Fetch' });
        if (fetchBtn) {
            expect((fetchBtn as HTMLButtonElement).disabled).toBe(true);
            fireEvent.click(fetchBtn);
        }
        expect(FetchProviderModelsMock).not.toHaveBeenCalled();
        expect(screen.getByText(/preset model, enter manually/i)).toBeTruthy();
    });

    it('fetches OAuth provider models without requiring a visible API Key field', async () => {
        FetchProviderModelsMock.mockResolvedValue([{ id: 'claude-sonnet-4', name: 'Claude Sonnet 4' }]);
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'GitHub Copilot',
                    url: 'https://api.githubcopilot.com',
                    // Hydrated token from backend credential store — no API Key UI for OAuth.
                    key: 'managed-oauth-token',
                    model: 'claude-sonnet-4',
                    protocol: 'openai',
                    auth_type: 'oauth',
                },
            ],
            current: 'GitHub Copilot',
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: '服务商管理' }));
        // OAuth authenticated state should be shown, not an API Key input.
        expect(await screen.findByText(/OAuth 已认证|OAuth authenticated/)).toBeTruthy();
        expect(screen.queryByPlaceholderText('sk-...')).toBeNull();

        fireEvent.click(screen.getByRole('button', { name: '获取' }));

        await waitFor(() => {
            expect(FetchProviderModelsMock).toHaveBeenCalledWith(
                'https://api.githubcopilot.com',
                'managed-oauth-token',
                'openai',
                'openclaw',
            );
        });
        expect(screen.queryByText(/请先填写 API Key/)).toBeNull();
    });

    it('lets backend resolve OAuth models when frontend key is empty', async () => {
        FetchProviderModelsMock.mockResolvedValue([{ id: 'claude-sonnet-4', name: 'Claude Sonnet 4' }]);
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'GitHub Copilot',
                    url: 'https://api.githubcopilot.com',
                    key: '', // not hydrated yet; backend must resolve from credential store
                    model: 'claude-sonnet-4',
                    protocol: 'openai',
                    auth_type: 'oauth',
                },
            ],
            current: 'GitHub Copilot',
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: '服务商管理' }));
        fireEvent.click(screen.getByRole('button', { name: '获取' }));

        await waitFor(() => {
            // Empty key is OK for OAuth — backend resolves internally.
            expect(FetchProviderModelsMock).toHaveBeenCalledWith(
                'https://api.githubcopilot.com',
                '',
                'openai',
                'openclaw',
            );
        });
        expect(screen.queryByText(/请先填写 API Key/)).toBeNull();
    });

    it('auto-opens provider management when a deep-link seq arrives (agent model menu)', async () => {
        const { rerender } = render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} autoOpenProviderDialogSeq={0} />);

        // Ready, and no dialog until a seq is delivered.
        await screen.findByRole('button', { name: '服务商管理' });
        await waitFor(() => expect(screen.queryByPlaceholderText('sk-...')).toBeNull());

        rerender(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} autoOpenProviderDialogSeq={1} />);
        // The dialog opens with the current provider selected.
        expect(await screen.findByPlaceholderText('sk-...')).toBeTruthy();

        // A re-render with the same seq must not re-open over user state.
        fireEvent.click(screen.getByRole('button', { name: '取消' }));
        rerender(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} autoOpenProviderDialogSeq={1} />);
        await new Promise((r) => setTimeout(r, 0));
        expect(screen.queryByPlaceholderText('sk-...')).toBeNull();
    });

    it('opens provider management once per deep-link seq across StrictMode and a later visit', async () => {
        const { unmount } = render(
            <StrictMode>
                <LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} autoOpenProviderDialogSeq={1} />
            </StrictMode>,
        );
        expect(await screen.findByPlaceholderText('sk-...')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: '取消' }));
        unmount();

        const remounted = render(
            <StrictMode>
                <LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} autoOpenProviderDialogSeq={1} />
            </StrictMode>,
        );
        await screen.findByRole('button', { name: '服务商管理' });
        await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
        expect(screen.queryByPlaceholderText('sk-...')).toBeNull();

        remounted.rerender(
            <StrictMode>
                <LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} autoOpenProviderDialogSeq={2} />
            </StrictMode>,
        );
        expect(await screen.findByPlaceholderText('sk-...')).toBeTruthy();
    });

    it('quick-fills Volcengine Agent Plan endpoint with the tested model defaults', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'hello', supports_vision: false });
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'Custom1',
                    url: '',
                    key: '',
                    model: '',
                    protocol: 'anthropic',
                    agent_type: 'claude code 2.0',
                    wire_api: 'anthropic',
                    is_custom: true,
                    supports_vision: false,
                },
            ],
            current: 'Custom1',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(quickFillSelect('\u706b\u5c71\u5f15\u64ce Agent Plan'), { target: { value: '\u706b\u5c71\u5f15\u64ce Agent Plan' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({ name: '火山引擎 Agent Plan', model: 'glm-5.2', wire_api: 'responses' })],
                '火山引擎 Agent Plan',
                '火山引擎 Agent Plan',
            );
        });
    });

    it('quick-fills xAI-Grok Build as an OAuth provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValueOnce({
            providers: [
                { name: 'Custom1', url: '', key: 'previous-api-key', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
            ],
            current: 'Custom1',
        }).mockResolvedValueOnce({
            providers: [
                { name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: 'oauth-token', model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses', is_custom: true },
            ],
            current: 'xAI-Grok',
        });
        StartXAIOAuthMock.mockResolvedValue('xAI-Grok OAuth login successful');

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(quickFillSelect('xAI-Grok'), { target: { value: 'xAI-Grok' } });
        expect(screen.getByRole('button', { name: 'Sign in with xAI' })).toBeTruthy();
        expect(screen.queryByPlaceholderText('sk-...')).toBeNull();
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with xAI' }));

        await waitFor(() => {
            expect(StartXAIOAuthMock).toHaveBeenCalledTimes(1);
        });
        expect(TestMaclawLLMMock).not.toHaveBeenCalled();
    });

    it('signs in to WorkBuddy China through the WorkBuddy OAuth flow', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'WorkBuddy 国内版', url: 'https://copilot.tencent.com/v2', key: '', model: 'glm-5.3', protocol: 'openai', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'WorkBuddy 国内版',
        });
        StartWorkBuddyOAuthMock.mockResolvedValue('WorkBuddy 国内版 登录成功');

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with WorkBuddy' }));

        await waitFor(() => {
            expect(StartWorkBuddyOAuthMock).toHaveBeenCalledWith('WorkBuddy 国内版');
        });
        expect(StartOpenAIOAuthMock).not.toHaveBeenCalled();
        expect(StartXAIOAuthMock).not.toHaveBeenCalled();
    });

    it('signs in to Kimi Code through the device-code browser flow', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Kimi Code', url: 'https://api.kimi.com/coding/v1', key: '', model: 'kimi-for-coding', protocol: 'openai', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'Kimi Code',
        });
        StartKimiCodeOAuthMock.mockResolvedValue({
            user_code: 'ABCD-EFGH',
            verification_uri: 'https://www.kimi.com/code/authorize_device',
            verification_uri_complete: 'https://www.kimi.com/code/authorize_device?user_code=ABCD-EFGH',
            browser_opened: true,
        });
        let finishLogin: (message: string) => void = () => {};
        WaitKimiCodeOAuthMock.mockImplementation(() => new Promise<string>(resolve => {
            finishLogin = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with Kimi Code' }));

        expect(await screen.findByText(/ABCD-EFGH/)).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Waiting for browser authorization...' })).toBeTruthy();
        expect(screen.queryByText(/^RUN /)).toBeNull();
        expect(StartKimiCodeOAuthMock).toHaveBeenCalledTimes(1);
        expect(WaitKimiCodeOAuthMock).toHaveBeenCalledTimes(1);
        expect(StartOpenAIOAuthMock).not.toHaveBeenCalled();
        expect(StartWorkBuddyOAuthMock).not.toHaveBeenCalled();
        await act(async () => finishLogin('Kimi Code 登录成功'));
    });

    it('signs in to MiniMax Code through the device-code browser flow', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MiniMax Code', url: 'https://agent.minimax.cn/mavis/api/v1/llm', key: '', model: 'MiniMax-M2.7', protocol: 'anthropic', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'MiniMax Code',
        });
        StartMiniMaxCodeOAuthMock.mockResolvedValue({
            user_code: 'MM-CODE',
            verification_uri: 'https://account.minimax.cn/oauth2/device',
            verification_uri_complete: 'https://account.minimax.cn/oauth2/device?user_code=MM-CODE',
            browser_opened: true,
        });
        let finishLogin: (message: string) => void = () => {};
        WaitMiniMaxCodeOAuthMock.mockImplementation(() => new Promise<string>(resolve => {
            finishLogin = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with MiniMax Code' }));

        expect(await screen.findByText(/MM-CODE/)).toBeTruthy();
        expect(StartMiniMaxCodeOAuthMock).toHaveBeenCalledWith('MiniMax Code');
        expect(WaitMiniMaxCodeOAuthMock).toHaveBeenCalledTimes(1);
        expect(StartKimiCodeOAuthMock).not.toHaveBeenCalled();
        await act(async () => finishLogin('MiniMax Code 登录成功'));
    });

    it('signs in to Cursor through the browser deep link and shows its icon name', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Cursor', url: 'https://api2.cursor.sh', key: '', model: 'default', protocol: 'openai', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'Cursor',
        });
        StartCursorOAuthMock.mockResolvedValue({
            auth_url: 'https://cursor.com/loginDeepControl?challenge=abc&uuid=id&mode=login&redirectTarget=cli',
            browser_opened: true,
        });
        let finishLogin: (message: string) => void = () => {};
        WaitCursorOAuthMock.mockImplementation(() => new Promise<string>(resolve => {
            finishLogin = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with Cursor' }));

        expect(await screen.findByText(/loginDeepControl/)).toBeTruthy();
        expect(screen.queryByText(/验证码|Code:/)).toBeNull();
        expect(StartCursorOAuthMock).toHaveBeenCalledTimes(1);
        expect(WaitCursorOAuthMock).toHaveBeenCalledTimes(1);
        expect(StartMiniMaxCodeOAuthMock).not.toHaveBeenCalled();
        await act(async () => finishLogin('Cursor 登录成功'));
    });

    it('signs in to DevEco Code through the Huawei browser callback', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'DevEco Code', url: 'https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2', key: '', model: 'glm-5', models: ['glm-5'], protocol: 'openai', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'DevEco Code',
        });
        StartDevEcoOAuthMock.mockResolvedValue({
            auth_url: 'https://cn.devecostudio.huawei.com/console/DevEcoIDE/apply?port=10101&appid=1008&code=abc',
            browser_opened: true,
        });
        let finishLogin: (message: string) => void = () => {};
        WaitDevEcoOAuthMock.mockImplementation(() => new Promise<string>(resolve => {
            finishLogin = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with DevEco Code' }));

        expect(await screen.findByText(/DevEcoIDE\/apply/)).toBeTruthy();
        expect(screen.queryByText(/验证码|Code:/)).toBeNull();
        expect(StartDevEcoOAuthMock).toHaveBeenCalledTimes(1);
        expect(WaitDevEcoOAuthMock).toHaveBeenCalledTimes(1);
        expect(StartCursorOAuthMock).not.toHaveBeenCalled();
        await act(async () => finishLogin('DevEco Code 登录成功'));
    });

    it('passes the MiniMax Code provider name when fetching models', async () => {
        FetchProviderModelsMock.mockResolvedValue([{ id: 'MiniMax-M2.7', name: 'MiniMax-M2.7' }]);
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'MiniMax Code',
                    url: 'https://agent.minimax.cn/mavis/api/v1/llm',
                    key: 'mmoat_test',
                    model: 'MiniMax-M2.7',
                    protocol: 'anthropic',
                    auth_type: 'oauth',
                    supports_vision: false,
                },
            ],
            current: 'MiniMax Code',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Fetch' }));

        await waitFor(() => {
            expect(FetchProviderModelsMock).toHaveBeenCalledWith(
                'https://agent.minimax.cn/mavis/api/v1/llm',
                'mmoat_test',
                'anthropic',
                'openclaw',
                'MiniMax Code',
            );
        });
    });

    it('does not mark MiniMax unsaved when the fetched catalog matches the row', async () => {
        const models = ['MiniMax-M2.7', 'MiniMax-M2.7-highspeed', 'MiniMax-M3'];
        FetchProviderModelsMock.mockResolvedValue(models.map(id => ({ id, name: id })));
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'MiniMax Code',
                    url: 'https://agent.minimax.cn/mavis/api/v1/llm',
                    key: 'mmoat_test',
                    model: 'MiniMax-M2.7',
                    models,
                    protocol: 'anthropic',
                    auth_type: 'oauth',
                    supports_vision: false,
                },
            ],
            current: 'MiniMax Code',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Fetch' }));

        await waitFor(() => expect(document.getElementById('llm-provider-model-options-0')).toBeTruthy());
        expect(screen.queryByText('unsaved')).toBeNull();
        expect((screen.getByRole('button', { name: 'Test & Save' }) as HTMLButtonElement).disabled).toBe(true);
    });

    it('never shows a stale device code after the login is cancelled and restarted', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Kimi Code', url: 'https://api.kimi.com/coding/v1', key: '', model: 'kimi-for-coding', protocol: 'openai', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'Kimi Code',
        });
        // Attempt 1's Start stays pending until the test releases it — after
        // the user has already cancelled and restarted the login.
        let resolveStart1: (value: {
            user_code: string;
            verification_uri: string;
            verification_uri_complete?: string;
            browser_opened: boolean;
        }) => void = () => {};
        StartKimiCodeOAuthMock.mockImplementationOnce(() => new Promise(resolve => {
            resolveStart1 = resolve;
        }));
        StartKimiCodeOAuthMock.mockImplementationOnce(() => Promise.resolve({
            user_code: 'FFFF-2222',
            verification_uri: 'https://www.kimi.com/code/authorize_device',
            browser_opened: true,
        }));
        let finishLogin: (message: string) => void = () => {};
        WaitKimiCodeOAuthMock.mockImplementation(() => new Promise<string>(resolve => {
            finishLogin = resolve;
        }));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with Kimi Code' }));
        await waitFor(() => expect(StartKimiCodeOAuthMock).toHaveBeenCalledTimes(1));

        // Cancel attempt 1 while its Start call is still pending, then start
        // attempt 2 right away (the button unlocks as soon as busy clears).
        fireEvent.click(screen.getByRole('button', { name: 'Cancel OAuth login' }));
        fireEvent.click(screen.getByRole('button', { name: 'Sign in with Kimi Code' }));

        // Attempt 1's Start resolves late: its dead device code must never
        // reach the screen, even though the onHint callback fires.
        await act(async () => {
            resolveStart1({
                user_code: 'DEAD-BEEF',
                verification_uri: 'https://www.kimi.com/code/authorize_device',
                browser_opened: true,
            });
        });
        expect(screen.queryByText(/DEAD-BEEF/)).toBeNull();

        // The live attempt's code is the one displayed.
        expect(await screen.findByText(/FFFF-2222/)).toBeTruthy();
        await act(async () => finishLogin('Kimi Code 登录成功'));
    });

    it('keeps MaClaw Official visible when official grants are period-limited', async () => {
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [{
                service_group_id: 'coding-basic',
                active: false,
                status: 'period_limited',
                retry_after_seconds: 3600,
            }],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        const officialButton = await screen.findByRole('button', { name: /MaClaw Official/i });
        expect(officialButton).toBeTruthy();
        expect(screen.getAllByText('Period limited').length).toBeGreaterThan(0);

        fireEvent.click(officialButton);

        expect(await screen.findByText(/Current period quota is exhausted/i)).toBeTruthy();
    });

    it('keeps MaClaw Official visible when the latest official grant is expired', async () => {
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [{
                service_group_id: 'coding-basic',
                active: false,
                status: 'expired',
            }],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        const officialButton = await screen.findByRole('button', { name: /MaClaw Official/i });
        expect(officialButton).toBeTruthy();
        expect(screen.getAllByText('Grant expired').length).toBeGreaterThan(0);

        fireEvent.click(officialButton);

        expect(await screen.findByText(/Official authorization has expired/i)).toBeTruthy();
    });

    it('refreshes providers after saving the fallback MaClaw Official button', async () => {
        const onProviderChanged = vi.fn();
        GetMaclawLLMProvidersMock
            .mockResolvedValueOnce({
                providers: [
                    { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
                ],
                current: 'Custom1',
            })
            .mockResolvedValue({
                providers: [
                    { name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai' },
                    { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
                ],
                current: 'MaClaw\u5b98\u65b9',
            });
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [{ service_group_id: 'coding-basic', active: false, status: 'period_limited', retry_after_seconds: 3600 }],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} onProviderChanged={onProviderChanged} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: /MaClaw Official/i }));
        fireEvent.click(screen.getByRole('button', { name: 'Use This Service' }));

        await waitFor(() => {
            expect(SaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({ name: 'Custom1' })],
                'MaClaw\u5b98\u65b9',
            );
        });
        await waitFor(() => {
            expect(GetMaclawLLMProvidersMock).toHaveBeenCalledTimes(2);
        });
        expect(onProviderChanged).toHaveBeenCalledTimes(1);
    });

    it('keeps a Hub activate failure visible in the dialog', async () => {
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [{ service_group_id: 'coding-basic', active: false, status: 'period_limited', retry_after_seconds: 3600 }],
        });
        SaveMaclawLLMProvidersMock.mockRejectedValue(new Error('Error invoking \'SaveMaclawLLMProviders\': hub offline'));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: /MaClaw Official/i }));
        fireEvent.click(screen.getByRole('button', { name: 'Use This Service' }));

        expect((await screen.findByTestId('llm-config-save-error')).textContent).toMatch(/Connection failed, not saved/);
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/hub offline/);
    });

    it('allows repairing MaClaw Official when current is official but provider is missing', async () => {
        GetMaclawLLMProvidersMock
            .mockResolvedValueOnce({
                providers: [
                    { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
                ],
                current: 'MaClaw\u5b98\u65b9',
            })
            .mockResolvedValue({
                providers: [
                    { name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai' },
                    { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
                ],
                current: 'MaClaw\u5b98\u65b9',
            });
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [{ service_group_id: 'coding-basic', active: false, status: 'period_limited', retry_after_seconds: 3600 }],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        const repairButton = await screen.findByRole('button', { name: 'Use This Service' });
        expect((repairButton as HTMLButtonElement).disabled).toBe(false);
        fireEvent.click(repairButton);

        await waitFor(() => {
            expect(SaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({ name: 'Custom1' })],
                'MaClaw\u5b98\u65b9',
            );
        });
    });

    it('does not duplicate MaClaw Official when the synced provider already exists', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai' },
                { name: 'Custom1', url: '', key: '', model: '', protocol: 'openai', is_custom: true, supports_vision: false },
            ],
            current: 'Custom1',
        });
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [{ service_group_id: 'coding-basic', active: false, status: 'period_limited', retry_after_seconds: 3600 }],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        await screen.findByText('MaClaw Official');
        const maclawButtons = screen.getAllByRole('button').filter(button => button.textContent?.includes('MaClaw'));
        expect(maclawButtons).toHaveLength(1);
        expect(screen.getByText('Period limited')).toBeTruthy();
    });

    it('shows MaClaw Official as enabled when another official route is still active', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai' },
            ],
            current: 'MaClaw\u5b98\u65b9',
        });
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: true,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [
                { service_group_id: 'coding-basic', active: false, status: 'period_limited', retry_after_seconds: 3600 },
                { service_group_id: 'coding-plus', active: true, status: 'active' },
            ],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        await waitFor(() => {
            expect(screen.getAllByText('MaClaw Official').length).toBeGreaterThan(0);
        });
        expect(screen.queryByText('Period limited')).toBeNull();
    });

    it('saves a MaClaw Official capability band onto the profiles that use it', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { id: 'hub', name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai', is_hub_service: true },
            ],
            current: 'MaClaw\u5b98\u65b9',
        });
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: true,
            available_models: ['auto'],
            default_model: 'auto',
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
        });
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [{ id: 'hub', name: 'MaClaw\u5b98\u65b9', model: 'auto', is_hub_service: true }],
            profiles: {
                version: 1,
                assistant: { provider_id: 'hub', model: 'auto' },
                coding: { provider_id: 'hub', model: 'auto', inherit_assistant: true },
                caption: { provider_id: 'other', model: 'gpt-4o' },
            },
            revision: 'rev-1',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        expect(await screen.findByRole('radio', { name: 'auto ×1' })).toBeTruthy();
        expect(screen.getByRole('radio', { name: 'low ×0.5' })).toBeTruthy();
        expect(screen.getByRole('radio', { name: 'mid ×1' })).toBeTruthy();
        expect(screen.getByRole('radio', { name: 'high ×2' })).toBeTruthy();
        expect((screen.getByRole('button', { name: 'Currently Active' }) as HTMLButtonElement).disabled).toBe(true);

        fireEvent.click(screen.getByRole('radio', { name: 'low ×0.5' }));
        const save = screen.getByRole('button', { name: 'Save model' }) as HTMLButtonElement;
        expect(save.disabled).toBe(false);
        fireEvent.click(save);

        await waitFor(() => {
            expect(SaveMaclawLLMProfilesMock).toHaveBeenCalledWith(
                expect.objectContaining({
                    assistant: { provider_id: 'hub', model: 'official-low' },
                    coding: { provider_id: 'hub', model: 'auto', inherit_assistant: true },
                    caption: { provider_id: 'other', model: 'gpt-4o' },
                }),
                'rev-1',
            );
        });
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('prioritizes queued grant status over exhausted older grants', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MaClaw\u5b98\u65b9', url: 'https://hub.example.com/api/llm/v1', key: 'viewer-token', model: 'auto', protocol: 'openai' },
            ],
            current: 'MaClaw\u5b98\u65b9',
        });
        GetHubLLMServiceStatusMock.mockResolvedValue({
            active: false,
            hub_llm_base_url: 'https://hub.example.com/api/llm/v1',
            credit_grants: [
                { service_group_id: 'coding-old', active: false, status: 'exhausted' },
                { service_group_id: 'coding-next', active: false, status: 'queued', retry_after_seconds: 7200 },
            ],
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        expect((await screen.findAllByText('Not active yet')).length).toBeGreaterThan(0);
        expect(screen.queryByText('Credits exhausted')).toBeNull();
    });

    it('localizes inactive Hub service reasons in Chinese', () => {
        const t = (en: string, zhHans: string) => zhHans || en;
        const status = hubOfficialStatus({ active: false, inactive_reasons: ['grant credits are exhausted'] }, 'zh-Hans', t);

        expect(status.detail).toBe('授权额度已用尽。');
    });

    it('localizes a queued Hub grant recovery in Mongolian', () => {
        const t = (en: string) => en;
        const status = hubOfficialStatus({
            active: false,
            credit_grants: [{ status: 'queued', retry_after_seconds: 120, source: 'card' }],
        }, 'mn', t);
        expect(status.kind).toBe('queued');
        expect(status.detail).toBe('Зөвшөөрөл ойролцоогоор 2 минутын дараа хүчин төгөлдөр болно.');
    });

    it('does not save when detection fails', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockRejectedValue(new Error('boom'));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));

        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Fetch' }));

        await waitFor(() => {
            expect(FetchProviderModelsMock).toHaveBeenCalledWith('https://api.example.com/v1', 'secret', 'openai', 'openclaw');
        });

        fireEvent.change(modelComboboxInput(), { target: { value: 'gpt-test' } });

        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalled();
        });

        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
        expect((await screen.findByTestId('llm-config-save-error')).textContent).toMatch(/Connection failed, not saved/);
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/boom/);
    });

    it('keeps an OpenCode ended-promotion error visible in the dialog', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockRejectedValue(new Error(
            'POST "https://opencode.ai/zen/v1/chat/completions": 401 Unauthorized {"type":"ModelError","message":"Free promotion has ended for DeepSeek V4 Flash Free. You can continue using the model by subscribing to OpenCode Go - https://opencode.ai/go"}',
        ));
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'OpenCode',
                    url: 'https://opencode.ai/zen/v1',
                    key: 'sk-test',
                    model: 'deepseek-v4-flash-free',
                    protocol: 'openai',
                    agent_type: 'OpenCode',
                    supports_vision: false,
                },
            ],
            current: 'OpenCode',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'sk-test-2' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        expect(await screen.findByText(/This model is no longer free/i)).toBeTruthy();
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/Connection failed, not saved/);
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/no longer free/i);
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('treats a Wails-wrapped cancel as unsaved, not a connection failure', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockRejectedValue(new Error("Error invoking 'TestAndSaveMaclawLLMProviders': Cancelled"));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        expect((await screen.findByTestId('llm-config-save-error')).textContent).toMatch(/unsaved/i);
        expect(screen.getByTestId('llm-config-save-error').textContent).not.toMatch(/Connection failed, not saved/);
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/Cancelled/i);
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('keeps a generic reason when the probe error is empty after unwrap', async () => {
        TestAndSaveMaclawLLMProvidersMock.mockRejectedValue(new Error('Error:   '));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.change(await screen.findByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        expect((await screen.findByTestId('llm-config-save-error')).textContent).toMatch(/Connection failed, not saved/);
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/Check the API URL, key, and model/);
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('hides the toast without clearing OAuth repair actions', async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'OpenAI', url: 'https://api.openai.com/v1', key: '', model: 'gpt-4o', protocol: 'openai', auth_type: 'oauth' },
            ],
            current: 'OpenAI',
        });
        StartOpenAIOAuthMock.mockRejectedValue(new Error('oauth failed'));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Sign in with OpenAI' }));

        expect((await screen.findByTestId('llm-config-save-error')).textContent).toMatch(/Connection failed, not saved/);
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/oauth failed/);
        expect(await screen.findByRole('button', { name: /Import from Codex CLI/i })).toBeTruthy();

        await act(async () => {
            vi.advanceTimersByTime(10000);
        });
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/oauth failed/);
        expect(screen.getByRole('button', { name: /Import from Codex CLI/i })).toBeTruthy();
    });

    it('uses the dedicated xAI OAuth flow', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: '', model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses' },
            ],
            current: 'xAI-Grok',
        });
        StartXAIOAuthMock.mockResolvedValue('xAI-Grok OAuth login successful');

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Sign in with xAI' }));

        await waitFor(() => {
            expect(StartXAIOAuthMock).toHaveBeenCalledTimes(1);
        });
        expect(StartOpenAIOAuthMock).not.toHaveBeenCalled();
    });

    it('does not offer Codex CLI import after xAI OAuth fails', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: '', model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses' },
            ],
            current: 'xAI-Grok',
        });
        StartXAIOAuthMock.mockRejectedValue(new Error('xAI OAuth failed'));

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Sign in with xAI' }));

        expect(await screen.findByText(/Connection failed, not saved/)).toBeTruthy();
        expect(screen.getByTestId('llm-config-save-error').textContent).toMatch(/xAI OAuth failed/);
        expect(screen.queryByRole('button', { name: /Import from Codex CLI/i })).toBeNull();
    });

    it('ignores an xAI OAuth completion that resolves after the user cancels', async () => {
        let resolveOAuthCompletion: ((value: string) => void) | undefined;
        StartXAIOAuthMock.mockImplementation(() => new Promise<string>((resolve) => {
            resolveOAuthCompletion = resolve;
        }));
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: 'stale-token', model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses' },
            ],
            current: 'xAI-Grok',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);

        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Re-login' }));
        expect(await screen.findByRole('button', { name: 'Waiting for browser authorization...' })).toBeTruthy();
        expect(await screen.findByText(/Approve the login there and MaClaw finishes by itself/i)).toBeTruthy();
        fireEvent.click(await screen.findByRole('button', { name: 'Cancel OAuth login' }));
        await act(async () => resolveOAuthCompletion?.('xAI-Grok OAuth login successful'));

        expect(CancelXAIOAuthMock).toHaveBeenCalledTimes(1);
    });

    it('does not save an unsigned xAI OAuth provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: '', model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses' },
            ],
            current: 'xAI-Grok',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        expect((await screen.findByTestId('llm-config-save-error')).textContent).toMatch(/Please complete OAuth login before saving/);
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('runs the authoritative connection test for an authenticated OAuth provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    id: 'xai', name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: 'managed-oauth-token',
                    model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses',
                    connection_test_passed: false,
                },
            ],
            current: 'xAI-Grok',
        });
        StartXAIOAuthMock.mockResolvedValue('OAuth authenticated; model probe needs retry');
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'hello', supports_vision: false });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Re-login' }));
        expect(await screen.findByText(/model connection is not verified/i)).toBeTruthy();
        expect((await screen.findByRole('status')).textContent).toMatch(/model test required/i);
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => {
            expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalledWith(
                [expect.objectContaining({ id: 'xai', name: 'xAI-Grok', auth_type: 'oauth' })],
                'xAI-Grok',
                'xAI-Grok',
            );
        });
        expect(SaveMaclawLLMProvidersMock).not.toHaveBeenCalled();
    });

    it('refreshes provider state after a successful OAuth Test & Save', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    id: 'xai', name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: 'managed-oauth-token',
                    model: 'grok-4.5', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses',
                    connection_test_passed: false,
                },
            ],
            current: 'xAI-Grok',
        });
        StartXAIOAuthMock.mockResolvedValue('OAuth authenticated');

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(screen.getByRole('button', { name: 'Re-login' }));
        expect(await screen.findByText(/model connection is not verified/i)).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalled());
        await waitFor(() => expect(GetMaclawLLMProvidersMock.mock.calls.length).toBeGreaterThanOrEqual(2));
    });

    it('offers an import-other-agents action', async () => {
        ImportExternalAgentsMock.mockResolvedValue({
            imported: ['Codex'],
            skipped: [{ source: 'opencode', name: 'OpenCode', reason: '认证未通过' }],
            current: 'Custom1',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Import other agents' }));
        await waitFor(() => expect(ImportExternalAgentsMock).toHaveBeenCalledTimes(1));
    });

    it('hides locally imported agents from provider management', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'Codex',
                    url: 'https://open.bigmodel.cn/api/coding/paas/v4',
                    key: 'hidden',
                    model: 'glm-5.3',
                    import_source: 'codex',
                    models: ['glm-5.3', 'glm-4.7'],
                    supports_vision: false,
                },
            ],
            current: 'Codex',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        // The imported agent history is owned by the local CLI, so it never
        // becomes a selectable provider chip or an editable config form.
        expect(screen.queryByRole('button', { name: 'Codex' })).toBeNull();
        expect(screen.queryByTestId('imported-agent-model-select')).toBeNull();
        expect(screen.queryByPlaceholderText('sk-...')).toBeNull();
        // The interpreter is still configured with the import, so the None
        // chip must not light up as if the assistant were unconfigured.
        expect(screen.queryByRole('button', { name: /none/i })?.className || '').not.toContain('is-active');
        // The dialog explains the situation instead of claiming "unconfigured".
        expect(await screen.findByRole('status')).toBeTruthy();
        expect(screen.getByRole('status').textContent).toMatch(/locally imported/i);
    });

    it('keeps locally imported agents intact when Test & Save writes the list', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'Codex',
                    url: 'https://open.bigmodel.cn/api/coding/paas/v4',
                    key: 'hidden',
                    model: 'glm-5.3',
                    import_source: 'codex',
                    models: ['glm-5.3', 'glm-4.7'],
                    supports_vision: false,
                },
                {
                    name: 'Custom1',
                    url: '',
                    key: '',
                    model: '',
                    is_custom: true,
                    connection_test_passed: false,
                },
            ],
            current: 'Codex',
        });
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'ok', supports_vision: false });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        // Hiding the imported chip must not remove it from the persisted list,
        // and the selectable custom provider keeps its original list index.
        fireEvent.click(await screen.findByRole('button', { name: 'Custom1' }));
        fireEvent.change(screen.getByPlaceholderText('https://api.openai.com/v1'), { target: { value: 'https://api.example.com/v1' } });
        fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Test & Save' }));

        await waitFor(() => expect(TestAndSaveMaclawLLMProvidersMock).toHaveBeenCalled());
        const savedNames = TestAndSaveMaclawLLMProvidersMock.mock.calls[0][0].map((p: { name: string }) => p.name);
        expect(savedNames).toEqual(expect.arrayContaining(['Codex', 'Custom1']));
    });

    it('treats OpenCode as a regular API-key provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'OpenCode',
                    url: 'https://opencode.ai/zen/v1',
                    key: '',
                    model: 'big-pickle',
                    protocol: 'openai',
                    agent_type: 'OpenCode',
                    import_source: '',
                    is_custom: false,
                    supports_vision: false,
                },
            ],
            current: 'OpenCode',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        expect(await screen.findByPlaceholderText('sk-...')).toBeTruthy();
        expect(screen.queryByTestId('imported-agent-model-select')).toBeNull();
        expect(screen.getByText(/API Keys/i)).toBeTruthy();
        expect(screen.getByDisplayValue('https://opencode.ai/zen/v1')).toBeTruthy();
        expect(screen.getByTestId('opencode-zen-login')).toBeTruthy();
        expect(screen.getByText(/including paid models/i)).toBeTruthy();
        expect(screen.queryByText(/only free models are listed/i)).toBeNull();
    });

    it('opens OpenCode Zen login and fills a local key', async () => {
        StartOpenCodeZenLoginMock.mockResolvedValue({
            message: 'opened login',
            key: 'zen-from-cli',
        });
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'OpenCode',
                    url: 'https://opencode.ai/zen/v1',
                    key: '',
                    model: 'big-pickle',
                    protocol: 'openai',
                    agent_type: 'OpenCode',
                    import_source: '',
                    is_custom: false,
                    supports_vision: false,
                },
            ],
            current: 'OpenCode',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('opencode-zen-login'));
        await waitFor(() => expect(StartOpenCodeZenLoginMock).toHaveBeenCalledTimes(1));
        expect(await screen.findByDisplayValue('zen-from-cli')).toBeTruthy();
        expect(screen.getByText(/filled the local key/i)).toBeTruthy();
    });

    it('does not overwrite an existing OpenCode key on re-login', async () => {
        StartOpenCodeZenLoginMock.mockResolvedValue({
            message: 'opened login',
            key: 'zen-from-cli',
        });
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'OpenCode',
                    url: 'https://opencode.ai/zen/v1',
                    key: 'already-there',
                    model: 'big-pickle',
                    protocol: 'openai',
                    agent_type: 'OpenCode',
                    import_source: '',
                    is_custom: false,
                    supports_vision: false,
                },
            ],
            current: 'OpenCode',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('opencode-zen-login'));
        await waitFor(() => expect(StartOpenCodeZenLoginMock).toHaveBeenCalledTimes(1));
        expect(screen.getByDisplayValue('already-there')).toBeTruthy();
        expect(screen.queryByDisplayValue('zen-from-cli')).toBeNull();
        expect(screen.getByText(/Opened OpenCode. Copy the key from API Keys/i)).toBeTruthy();
    });

    it('localizes preset provider names when the UI language is Mongolian', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'MaClaw官方', url: 'https://hub.example/v1', key: '', model: 'auto', is_hub_service: true },
                { name: '智谱编程', url: 'https://open.bigmodel.cn/api/anthropic', key: 'sk', model: 'glm-5.3' },
                { name: '火山引擎 Agent Plan', url: 'https://ark.cn-beijing.volces.com/api/plan/v3', key: '', model: 'glm-5.2' },
                { name: '腾讯TokenPlan', url: 'https://tokenhub.tencentmaas.com/plan/v3', key: '', model: 'auto' },
                { name: '讯飞星辰', url: 'https://maas-coding-api.cn-huabei-1.xf-yun.com/v2', key: '', model: 'astron-code-latest' },
                { name: '星辰大模型', url: 'https://api-maas.teleai.com.cn/v1', key: '', model: 'TeleChat3-438B-A24B' },
                { name: 'WorkBuddy 国内版', url: 'https://copilot.tencent.com/v2', key: '', model: 'glm-5.3' },
                { name: 'WorkBuddy 国际版', url: 'https://www.workbuddy.ai/v2', key: '', model: 'glm-5.3' },
                { name: 'Qoder 国内版', url: 'https://qoder.example/cn', key: '', model: 'qoder' },
                { name: 'Qoder 国际版', url: 'https://qoder.example/global', key: '', model: 'qoder' },
                { name: 'Trae 国内版', url: 'https://trae.example/cn', key: '', model: 'trae' },
                { name: 'Trae 国际版', url: 'https://trae.example/global', key: '', model: 'trae' },
                { name: 'OpenAI', url: 'https://api.openai.com/v1', key: 'sk', model: 'gpt-5' },
            ],
            current: '智谱编程',
        });
        render(<LLMConfigPanel lang="mn" onStatusChange={vi.fn()} />);

        const status = await screen.findByTestId('llm-current-provider');
        expect(status.textContent).toContain('Zhipu');
        expect(status.textContent).not.toMatch(/[\u3400-\u9fff]/);

        fireEvent.click(screen.getByRole('button', { name: 'Үйлчилгээ үзүүлэгч удирдах' }));
        for (const label of [
            'MaClaw',
            'Zhipu',
            'Volc Agent',
            'TokenPlan',
            'iFlytek',
            'TeleAI',
            'WorkBuddy CN',
            'WorkBuddy Global',
            'Qoder CN',
            'Qoder Global',
            'Trae CN',
            'Trae Global',
            'OpenAI',
        ]) {
            expect(screen.getByRole('button', { name: label })).toBeTruthy();
        }
        const grid = screen.getByRole('dialog', { name: 'Модел үйлчилгээ үзүүлэгчийн удирдлага' }).querySelector('.llm-config-provider-grid');
        expect(grid?.textContent).not.toMatch(/[\u3400-\u9fff]/);
    });

    it('titles the provider management dialog 模型服务商管理', async () => {
        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);
        // Wait for the saved provider list to load; the manage button is gated on it.
        await screen.findByText('Custom1');
        fireEvent.click(screen.getByRole('button', { name: '服务商管理' }));

        const dialog = await screen.findByRole('dialog', { name: '模型服务商管理' });
        expect(dialog.querySelector('.llm-config-dialog__title')?.textContent).toBe('模型服务商管理');
    });

    it('shows the login action before the model row for an OAuth provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Kimi Code', url: 'https://api.kimi.com/coding/v1', key: '', model: 'kimi-for-coding', protocol: 'openai', auth_type: 'oauth', supports_vision: false },
            ],
            current: 'Kimi Code',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        await screen.findByText('Kimi Code');
        fireEvent.click(screen.getByRole('button', { name: 'Manage providers' }));

        const login = await screen.findByRole('button', { name: 'Sign in with Kimi Code' });
        const modelField = screen.getByRole('combobox');
        // Both live in one 认证与模型 column, auth on top.
        const section = login.closest('.llm-config-form-section');
        expect(section?.textContent).toContain('Authentication & Model');
        expect(section?.contains(modelField)).toBe(true);
        expect(login.compareDocumentPosition(modelField) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });

    it('keeps 高级参数 collapsed by default and names customized limits on the toggle', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'Custom1', url: 'https://api.example.com/v1', key: 'secret', model: 'gpt-test', protocol: 'openai', is_custom: true, context_length: 180000, supports_vision: false },
            ],
            current: 'Custom1',
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);
        await screen.findByText('Custom1');
        fireEvent.click(screen.getByRole('button', { name: '服务商管理' }));

        const toggle = await screen.findByTestId('llm-config-advanced-toggle');
        expect(toggle.getAttribute('aria-expanded')).toBe('false');
        // 已设置 1 项 — the collapsed row still tells the user a limit is customized.
        expect(toggle.textContent).toContain('已设置 1 项');
        expect(screen.queryByText(/上下文长度/)).toBeNull();

        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        expect(screen.getByDisplayValue('180000')).toBeTruthy();
    });

    it('expands 高级参数 on demand for a plain provider', async () => {
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        await screen.findByText('Custom1');
        fireEvent.click(screen.getByRole('button', { name: 'Manage providers' }));

        const toggle = await screen.findByTestId('llm-config-advanced-toggle');
        expect(toggle.getAttribute('aria-expanded')).toBe('false');
        expect(toggle.textContent).not.toContain('1 set');

        fireEvent.click(toggle);
        expect(screen.getByPlaceholderText('128000')).toBeTruthy();
        expect(screen.getByPlaceholderText('65536')).toBeTruthy();
    });

    it('keeps every supported preset provider selectable — none may disappear', async () => {
        // 服务商目录是承诺：布局怎么改，每个预设都必须仍以 chip 的形式出现在
        // 对话框里（丢一个就是用户配好的连接没了入口）。
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: KNOWN_OPENAI_ENDPOINTS.map(ep => ({
                name: ep.name, url: ep.url, key: '', model: '', protocol: 'openai',
            })),
            current: KNOWN_OPENAI_ENDPOINTS[0].name,
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);
        await screen.findByText(KNOWN_OPENAI_ENDPOINTS[0].name);
        fireEvent.click(screen.getByRole('button', { name: '服务商管理' }));

        await screen.findByRole('dialog', { name: '模型服务商管理' });
        for (const ep of KNOWN_OPENAI_ENDPOINTS) {
            expect(screen.getAllByRole('button', { name: ep.name }).length).toBeGreaterThan(0);
        }
        expect(screen.getByRole('button', { name: '暂不配置' })).toBeTruthy();
    });

    it('uses an icon instead of the AgentShare text prefix on chips while keeping status tags', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'AgentShare - alice@example.com',
                    url: 'https://hub.example.com/share',
                    key: '',
                    model: 'vendor/model-a',
                    protocol: 'openai',
                    connection_test_passed: true,
                    is_agent_share: true,
                    agent_share_peer_label: 'alice@example.com',
                    agent_share_status: 'active',
                },
                {
                    name: 'AgentShare - bob@example.com',
                    url: 'https://hub.example.com/share',
                    key: '',
                    model: 'vendor/model-b',
                    protocol: 'openai',
                    is_agent_share: true,
                    agent_share_peer_label: 'bob@example.com',
                    agent_share_status: 'paused',
                },
                {
                    name: 'AgentShare - carol@example.com',
                    url: 'https://hub.example.com/share',
                    key: '',
                    model: 'vendor/model-c',
                    protocol: 'openai',
                    is_agent_share: true,
                    agent_share_peer_label: 'carol@example.com',
                    agent_share_status: 'pending',
                },
                {
                    name: 'AgentShare - legacy@example.com',
                    url: 'https://hub.example.com/share',
                    key: '',
                    model: 'vendor/model-d',
                    protocol: 'openai',
                    connection_test_passed: true,
                    is_agent_share: true,
                    agent_share_status: 'active',
                },
            ],
            current: 'AgentShare - alice@example.com',
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);
        await screen.findByText('AgentShare - alice@example.com');
        fireEvent.click(screen.getByRole('button', { name: '服务商管理' }));

        await screen.findByRole('dialog', { name: '模型服务商管理' });
        const activeChip = screen.getByRole('button', { name: 'Agent Share alice@example.com' });
        expect(activeChip.textContent).toBe('alice@example.com');
        expect(activeChip.querySelector('svg')).toBeTruthy();
        expect(activeChip.querySelector('.llm-config-provider-chip__tag')).toBeNull();
        expect(activeChip.getAttribute('title')).toBe('Agent Share · alice@example.com');

        const pausedChip = screen.getByRole('button', { name: 'Agent Share bob@example.com 已暂停' });
        expect(pausedChip.querySelector('svg')).toBeTruthy();
        expect(pausedChip.querySelector('.llm-config-provider-chip__tag')?.textContent).toBe('已暂停');

        const pendingChip = screen.getByRole('button', { name: 'Agent Share carol@example.com 等待接受' });
        expect(pendingChip.querySelector('svg')).toBeTruthy();
        expect(pendingChip.querySelector('.llm-config-provider-chip__tag')?.textContent).toBe('等待接受');

        const legacyChip = screen.getByRole('button', { name: 'AgentShare - legacy@example.com' });
        expect(legacyChip.getAttribute('title')).toBe('AgentShare - legacy@example.com');
        expect(legacyChip.querySelector('svg')).toBeTruthy();
    });
});

describe('Zhipu (智谱编程) ZCode online login', () => {
    beforeEach(() => {
        localStorage.clear();
        GetMaclawLLMProvidersMock.mockResolvedValue({ providers: [], current: '' });
        TestAndSaveMaclawLLMProvidersMock.mockResolvedValue({ message: 'ok', supports_vision: false });
    });

    afterEach(() => {
        cleanup();
        vi.clearAllMocks();
    });

    const zhipuProvider = (overrides: Record<string, unknown> = {}) => ({
        name: '智谱编程',
        url: 'https://open.bigmodel.cn/api/anthropic',
        key: '',
        model: 'glm-5.3',
        protocol: 'anthropic',
        agent_type: 'claude code 2.0',
        context_length: 400000,
        import_source: '',
        is_custom: false,
        supports_vision: false,
        ...overrides,
    });

    it('offers the ZCode login entry next to the API key field', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [zhipuProvider()],
            current: '智谱编程',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        expect(await screen.findByTestId('zhipu-zcode-login')).toBeTruthy();
        expect(screen.getByText(/Zhipu online login \(ZCode\)/i)).toBeTruthy();
        // The API key stays manually editable alongside the online login.
        expect(screen.getByPlaceholderText('xxxxxxxx.yyyyyyyy')).toBeTruthy();
    });

    it('does not offer the ZCode login on other providers', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [zhipuProvider({ name: 'DeepSeek', url: 'https://api.deepseek.com/v1', model: 'deepseek-chat', protocol: 'openai', agent_type: '' })],
            current: 'DeepSeek',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        expect(await screen.findByPlaceholderText('sk-...')).toBeTruthy();
        expect(screen.queryByTestId('zhipu-zcode-login')).toBeNull();
    });

    it('runs the online login, refreshes the saved key, and reports success', async () => {
        StartZhipuCodingOAuthMock.mockResolvedValue({
            auth_url: 'https://bigmodel.cn/login?appId=zcode&redirect=x&state=y',
            browser_opened: true,
        });
        WaitZhipuCodingOAuthMock.mockResolvedValue('智谱编程 ZCode 登录成功；模型测试通过，图片理解：不支持');
        GetMaclawLLMProvidersMock
            .mockResolvedValueOnce({ providers: [zhipuProvider()], current: '智谱编程' })
            .mockResolvedValue({
                providers: [zhipuProvider({ key: 'key-secret', connection_test_passed: true })],
                current: '智谱编程',
            });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('zhipu-zcode-login'));
        await waitFor(() => expect(StartZhipuCodingOAuthMock).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(WaitZhipuCodingOAuthMock).toHaveBeenCalledTimes(1));
        // The backend saved the resolved key; the refreshed dialog shows it.
        expect(await screen.findByText(/ZCode 登录成功/)).toBeTruthy();
        expect(screen.getByDisplayValue('key-secret')).toBeTruthy();
    });

    it('surfaces a failed login without clearing the form', async () => {
        StartZhipuCodingOAuthMock.mockResolvedValue({
            auth_url: 'https://bigmodel.cn/login?appId=zcode&redirect=x&state=y',
            browser_opened: false,
        });
        WaitZhipuCodingOAuthMock.mockRejectedValue(new Error('智谱登录失败: 授权超时'));
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [zhipuProvider()],
            current: '智谱编程',
        });
        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: 'Manage providers' }));
        fireEvent.click(await screen.findByTestId('zhipu-zcode-login'));
        expect(await screen.findByText(/智谱登录失败/)).toBeTruthy();
        // The manual API key field stays untouched and editable.
        expect(screen.getByPlaceholderText('xxxxxxxx.yyyyyyyy')).toBeTruthy();
    });
});

describe('formatProviderTestError', () => {
    const t = (en: string) => en;

    it('unwraps Wails invoke errors so the real reason stays visible', () => {
        expect(formatProviderTestError("Error invoking 'TestAndSaveMaclawLLMProviders': boom", t)).toBe('boom');
        expect(formatProviderTestError("Error: Error invoking 'TestAndSaveMaclawLLMProviders': boom", t)).toBe('boom');
    });

    it('extracts a JSON object even when trailing text follows it', () => {
        const raw = 'HTTP 401 {"type":"ModelError","message":"model gone"} leftover';
        expect(formatProviderTestError(raw, t)).toContain('model gone');
    });

    it('redacts secret-like fields from raw probe text', () => {
        expect(formatProviderTestError('bad key api_key=sk-secret-123456', t)).not.toContain('sk-secret');
    });

    it('keeps braces inside a JSON message from truncating the payload', () => {
        const raw = 'HTTP 401 {"type":"ModelError","message":"model {gone} is unavailable"} leftover';
        expect(formatProviderTestError(raw, t)).toContain('model {gone} is unavailable');
    });

    it('returns empty after unwrapping a blank Wails error', () => {
        expect(formatProviderTestError("Error invoking 'TestAndSaveMaclawLLMProviders': Error:   ", t)).toBe('');
    });
});

describe('formatProviderTestErrorOrFallback', () => {
    const t = (en: string) => en;

    it('fills in a generic reason when unwrap leaves nothing', () => {
        expect(formatProviderTestErrorOrFallback('Error:   ', t)).toMatch(/Check the API URL, key, and model/);
    });
});

describe('canQueryOpenAIOrganizationCosts', () => {
    it('rejects ChatGPT/Codex OAuth and other OAuth providers', () => {
        expect(canQueryOpenAIOrganizationCosts({
            name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: 'xai-token', auth_type: 'oauth',
        })).toBe(false);
        expect(canQueryOpenAIOrganizationCosts({
            name: 'OpenAI', url: 'https://chatgpt.com/backend-api/codex', key: 'chatgpt-jwt', auth_type: 'oauth',
        })).toBe(false);
        expect(canQueryOpenAIOrganizationCosts({
            name: 'OpenAI Official', url: 'https://api.openai.com/v1', key: 'sk-proj-abc',
        })).toBe(false);
    });

    it('accepts an OpenAI Admin API key', () => {
        expect(canQueryOpenAIOrganizationCosts({
            name: 'OpenAI Official', url: 'https://api.openai.com/v1', key: 'sk-admin-real',
        })).toBe(true);
        expect(canQueryOpenAIOrganizationCosts({
            name: 'openai official', url: 'https://api.openai.com/v1', key: 'sk-admin-real',
        })).toBe(true);
        expect(canQueryOpenAIOrganizationCosts({
            name: 'Custom OpenAI', url: 'api.openai.com/v1', key: 'sk-admin-real',
        })).toBe(true);
    });
});

describe('Token Bank deposit badge', () => {
    beforeEach(() => {
        GetMaclawAgentMaxIterationsMock.mockResolvedValue(12);
        GetMaclawLLMThinkingModeMock.mockResolvedValue('');
        SetMaclawLLMThinkingModeMock.mockResolvedValue(undefined);
        GetSubAgentConcurrencyMock.mockResolvedValue(2);
        GetHubLLMServiceStatusMock.mockResolvedValue({ active: false });
        GetMaclawLLMProfilePanelStateMock.mockResolvedValue({
            providers: [],
            profiles: { version: 1, assistant: { provider_id: '', model: '' }, coding: { inherit_assistant: true } },
            revision: 'test-revision',
        });
    });

    it('shows the deposit icon beside a tested provider title and hides it after the connection changes', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                {
                    name: 'Kimi Code',
                    url: 'https://api.kimi.com/coding/v1',
                    key: 'oauth-token',
                    model: 'kimi-for-coding',
                    protocol: 'openai',
                    connection_test_passed: true,
                },
                {
                    name: 'OpenAI',
                    url: 'https://api.openai.com/v1',
                    key: 'sk-test',
                    model: 'gpt-5',
                    protocol: 'openai',
                    connection_test_passed: false,
                },
                {
                    name: 'Qoder 国内版',
                    url: 'https://qoder.example/v1',
                    key: 'device-token',
                    model: 'qoder',
                    protocol: 'openai',
                    connection_test_passed: true,
                },
                {
                    // A plain custom relay keeps the User-Agent selector.
                    name: 'Relay',
                    url: 'https://relay.example/v1',
                    key: 'sk-test',
                    model: 'relay-model',
                    protocol: 'openai',
                    connection_test_passed: true,
                    is_custom: true,
                },
            ],
            current: 'Kimi Code',
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);
        fireEvent.click(await screen.findByRole('button', { name: '服务商管理' }));
        // 展开高级参数：Kimi 断言在展开状态下进行（Kimi 被屏蔽 UA 选择器，展开也不出现）。
        fireEvent.click(await screen.findByTestId('llm-config-advanced-toggle'));

        const title = await screen.findByText('Kimi Code 配置');
        const badge = screen.getByRole('button', { name: '将此服务商存入 Token 银行' });
        expect(title.parentElement).toBe(badge.parentElement);
        expect(badge.querySelector('[data-icon="token-bank-deposit"]')).toBeTruthy();
        expect(badge.textContent).toContain('Token 银行');

        const corner = screen.getAllByRole('button', { name: '分享此服务商到 Token 银行' })
            .find(el => el.parentElement?.classList.contains('llm-config-provider-chip-slot'));
        if (!corner) throw new Error('missing provider chip share corner');
        expect(corner.classList.contains('llm-config-tokenbank-btn')).toBe(true);
        expect(corner.parentElement?.classList.contains('llm-config-provider-chip-slot')).toBe(true);
        expect(corner.parentElement?.querySelector('.llm-config-provider-chip')?.textContent).toContain('Kimi Code');
        expect(screen.getByRole('button', { name: 'OpenAI' }).parentElement?.querySelector('.llm-config-tokenbank-btn')).toBeNull();
        expect(screen.getByRole('button', { name: 'Qoder 国内版' }).parentElement?.querySelector('.llm-config-tokenbank-btn')).toBeNull();

        fireEvent.click(screen.getByRole('button', { name: 'OpenAI' }));
        expect(screen.queryByRole('button', { name: '将此服务商存入 Token 银行' })).toBeNull();
        expect(screen.getByText('OpenAI 配置')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Kimi Code' }));
        expect(screen.getByRole('button', { name: '将此服务商存入 Token 银行' })).toBeTruthy();
        // Kimi Code pins the approved Kimi CLI identity, so the panel offers
        // no User-Agent selector to change it.
        expect(screen.queryByRole('button', { name: 'Cline' })).toBeNull();

        fireEvent.click(screen.getByRole('button', { name: 'Relay' }));
        expect(screen.getByRole('button', { name: '将此服务商存入 Token 银行' })).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Cline' }));
        expect(screen.queryByRole('button', { name: '将此服务商存入 Token 银行' })).toBeNull();
    });
});

describe('OpenAI organization costs card', () => {
    it('does not show OpenAI usage for an xAI-Grok OAuth provider', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'xAI-Grok', url: 'https://api.x.ai/v1', key: 'oauth-token', model: 'grok-4.6', protocol: 'openai', auth_type: 'oauth', wire_api: 'responses' },
            ],
            current: 'xAI-Grok',
        });

        render(<LLMConfigPanel lang="zh-Hans" onStatusChange={vi.fn()} />);
        expect(await screen.findByText('xAI-Grok')).toBeTruthy();
        expect(screen.queryByText('OpenAI Usage')).toBeNull();
    });

    it('shows OpenAI usage only when the current provider has an Admin API key', async () => {
        GetMaclawLLMProvidersMock.mockResolvedValue({
            providers: [
                { name: 'OpenAI Official', url: 'https://api.openai.com/v1', key: 'sk-admin-real', model: 'gpt-5.4', protocol: 'openai' },
            ],
            current: 'OpenAI Official',
        });

        render(<LLMConfigPanel lang="en" onStatusChange={vi.fn()} />);
        expect(await screen.findByText('OpenAI Official')).toBeTruthy();
        expect(screen.getByText('OpenAI Usage')).toBeTruthy();
    });
});

describe('isProviderTestCancelMessage', () => {
    it('recognizes local cancel copy', () => {
        expect(isProviderTestCancelMessage('Cancelled')).toBe(true);
        expect(isProviderTestCancelMessage('已取消')).toBe(true);
        expect(isProviderTestCancelMessage('boom')).toBe(false);
    });

    it('unwraps Wails invoke errors before classifying cancel', () => {
        expect(isProviderTestCancelMessage("Error invoking 'TestAndSaveMaclawLLMProviders': Cancelled")).toBe(true);
        expect(isProviderTestCancelMessage("Error: Error invoking 'TestAndSaveMaclawLLMProviders': Cancelled")).toBe(true);
        expect(isProviderTestCancelMessage("Error invoking 'TestAndSaveMaclawLLMProviders': boom")).toBe(false);
    });
});

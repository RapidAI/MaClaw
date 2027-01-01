import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { AgentShareSettingsPanel } from '../AgentShareSettingsPanel';

const mockShowConfirm = vi.fn().mockResolvedValue(true);

vi.mock('../../CustomDialog', () => ({
    useDialog: () => ({
        showConfirm: mockShowConfirm,
        showAlert: vi.fn(),
        showPrompt: vi.fn(),
    }),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => () => {}),
    EventsOff: vi.fn(),
}));

const mockGetMaclawLLMProviders = vi.fn();
const mockFetchProviderModels = vi.fn();
const mockFetchCodeGenModels = vi.fn();

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetMaclawLLMProviders: (...args: unknown[]) => mockGetMaclawLLMProviders(...args),
    FetchProviderModels: (...args: unknown[]) => mockFetchProviderModels(...args),
    FetchCodeGenModels: (...args: unknown[]) => mockFetchCodeGenModels(...args),
}));

const mockListItems = vi.fn();
const mockRespond = vi.fn();
const mockSaveModels = vi.fn();
const mockRequestShare = vi.fn();
const mockPause = vi.fn();
const mockResume = vi.fn();
const mockDelete = vi.fn();
const mockGetUsage = vi.fn();
const mockGetHistoryPage = vi.fn();
const mockGetUsageByPeriod = vi.fn();

function installWindowBindings() {
    (window as any).go = {
        main: {
            App: {
                ListAgentShareProviderItems: (...args: unknown[]) => mockListItems(...args),
                RespondAgentShareRequest: (...args: unknown[]) => mockRespond(...args),
                SaveAgentShareGrantModels: (...args: unknown[]) => mockSaveModels(...args),
                RequestAgentShare: (...args: unknown[]) => mockRequestShare(...args),
                PauseAgentShareGrant: (...args: unknown[]) => mockPause(...args),
                ResumeAgentShareGrant: (...args: unknown[]) => mockResume(...args),
                DeleteAgentShareGrant: (...args: unknown[]) => mockDelete(...args),
                GetAgentShareModelUsage: (...args: unknown[]) => mockGetUsage(...args),
                GetAgentShareUsageHistoryPage: (...args: unknown[]) => mockGetHistoryPage(...args),
                GetAgentShareUsageByPeriod: (...args: unknown[]) => mockGetUsageByPeriod(...args),
                ClearAgentShareUsageHistory: vi.fn().mockResolvedValue(0),
                ExportAgentShareUsageHistoryCSV: vi.fn().mockResolvedValue(''),
            },
        },
    };
}

const sampleItems = [
    {
        relation: {
            id: 'as_active_1',
            consumer_user_id: 'u_bob',
            consumer_contact: 'bob@example.com',
            consumer_name: 'Bob',
            provider_user_id: 'u_me',
            provider_contact: 'me@example.com',
            provider_name: 'Me',
            note: 'For daily coding',
            status: 'active',
            created_at: 1700000000000,
            updated_at: 1700000100000,
        },
        rules: [
            {
                id: 'r1',
                share_id: 'as_active_1',
                local_provider_id: 'prov_openai',
                local_model: 'gpt-4o',
                exposed_model_id: 'gpt-4o',
                is_default: true,
                limit_5h_tokens: 0,
                limit_daily_tokens: 500000,
                limit_monthly_tokens: 0,
                enabled: true,
                sort_order: 0,
            },
        ],
        usage: [
            {
                model_rule_id: 'r1',
                exposed_model_id: 'gpt-4o',
                used_5h_tokens: 12000,
                used_daily_tokens: 45000,
                used_monthly_tokens: 120000,
                limit_5h_tokens: 0,
                limit_daily_tokens: 500000,
                limit_monthly_tokens: 0,
                quota_exhausted: false,
            },
        ],
    },
    {
        relation: {
            id: 'as_pending_1',
            consumer_user_id: 'u_alice',
            consumer_contact: 'alice@example.com',
            consumer_name: 'Alice',
            provider_user_id: 'u_me',
            provider_contact: 'me@example.com',
            provider_name: 'Me',
            note: 'Need Claude access',
            status: 'pending',
            created_at: 1700000200000,
            updated_at: 1700000200000,
        },
        rules: [],
        usage: [],
    },
];

describe('AgentShareSettingsPanel', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        installWindowBindings();
        mockGetMaclawLLMProviders.mockResolvedValue({
            providers: [
                {
                    id: 'prov_openai',
                    name: 'OpenAI',
                    model: 'gpt-4o',
                    models: ['gpt-4o', 'gpt-4o-mini'],
                    url: 'https://api.openai.com/v1',
                    key: 'sk-test',
                    protocol: 'openai',
                    is_agent_share: false,
                },
            ],
        });
        mockFetchProviderModels.mockResolvedValue([{ id: 'gpt-4o' }, { id: 'gpt-4o-mini' }]);
        mockListItems.mockResolvedValue(sampleItems);
        mockRespond.mockResolvedValue(undefined);
        mockSaveModels.mockResolvedValue(undefined);
        mockRequestShare.mockResolvedValue({ id: 'as_new' });
        mockGetUsage.mockResolvedValue(sampleItems[0].usage);
        mockGetHistoryPage.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 50 });
        mockGetUsageByPeriod.mockResolvedValue([]);
    });

    it('renders Master-Detail workspace with pending peer prioritized and allows switching peers', async () => {
        render(<AgentShareSettingsPanel lang="en" />);

        // Pending peer (Alice) is automatically prioritized & selected first.
        await waitFor(() => {
            expect(screen.getByRole('button', { name: /Accept & Configure Models/i })).toBeTruthy();
        });
        expect(screen.getAllByText('Need Claude access').length).toBeGreaterThanOrEqual(2);

        // Switch to Bob via keyboard ArrowDown on Alice, then back via ArrowUp.
        const aliceOpt = screen.getByRole('option', { name: /Alice/i });
        fireEvent.keyDown(aliceOpt, { key: 'ArrowDown' });
        await waitFor(() => {
            expect(screen.getByText(/Model Routing & Quotas \(1\)/i)).toBeTruthy();
        });
        const bobOpt = screen.getByRole('option', { name: /Bob/i });
        fireEvent.keyDown(bobOpt, { key: 'ArrowUp' });
        await waitFor(() => {
            expect(screen.getByRole('button', { name: /Accept & Configure Models/i })).toBeTruthy();
        });

        // Switch to Bob by clicking in the left peer rail.
        fireEvent.click(bobOpt);
        await waitFor(() => {
            expect(screen.getByText(/Model Routing & Quotas \(1\)/i)).toBeTruthy();
        });
    });

    it('applies quick quota preset on focus, toggles switch, and saves models', async () => {
        const toast = vi.fn();
        render(<AgentShareSettingsPanel lang="en" showToastMessage={toast} />);

        await waitFor(() => {
            expect(screen.getByRole('option', { name: /Bob/i })).toBeTruthy();
        });
        fireEvent.click(screen.getByRole('option', { name: /Bob/i }));

        // Focus 5h Limit input and click 1M quick preset.
        const limit5hInput = await screen.findByLabelText('5h Limit token limit');
        fireEvent.focus(limit5hInput);
        const preset1M = await screen.findByRole('button', { name: '1M' });
        fireEvent.click(preset1M);
        expect((limit5hInput as HTMLInputElement).value).toBe('1000000');

        // Toggle native switch control.
        const toggle = screen.getByRole('switch', { name: /Enable rule #1/i });
        expect(toggle.getAttribute('aria-checked')).toBe('true');
        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-checked')).toBe('false');
        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-checked')).toBe('true');

        // Save and verify backend payload.
        fireEvent.click(screen.getByRole('button', { name: /Save & Sync/i }));
        await waitFor(() => {
            expect(mockSaveModels).toHaveBeenCalledTimes(1);
        });
        const [shareId, savedRules] = mockSaveModels.mock.calls[0];
        expect(shareId).toBe('as_active_1');
        expect(savedRules[0].limit_5h_tokens).toBe(1000000);
    });

    it('submits an outgoing Agent Share request with optional note from the panel modal', async () => {
        const toast = vi.fn();
        render(<AgentShareSettingsPanel lang="en" showToastMessage={toast} />);

        await waitFor(() => {
            expect(screen.getByRole('button', { name: /Request Share/i })).toBeTruthy();
        });
        fireEvent.click(screen.getByRole('button', { name: /Request Share/i }));

        const contactInput = screen.getByLabelText(/Peer Email or Phone/i);
        const noteInput = screen.getByLabelText(/Note \(Optional\)/i);
        fireEvent.change(contactInput, { target: { value: 'teammate@example.com' } });
        fireEvent.change(noteInput, { target: { value: 'Sharing for PR review' } });
        fireEvent.click(screen.getByRole('button', { name: /Send Request/i }));

        await waitFor(() => {
            expect(mockRequestShare).toHaveBeenCalledWith('teammate@example.com', 'Sharing for PR review');
        });
    });

    it('keeps default/enabled rule invariant, renders unlimited quota cleanly, and toggles overview chip filter', async () => {
        render(<AgentShareSettingsPanel lang="en" />);

        // Toggle overview chip for Active -> filters to accepted; click again -> resets to all.
        const activeChip = await screen.findByRole('button', { name: /Active\s*1/i });
        expect(activeChip.getAttribute('aria-pressed')).toBe('false');
        fireEvent.click(activeChip);
        expect(activeChip.getAttribute('aria-pressed')).toBe('true');
        expect(screen.queryByRole('option', { name: /Alice/i })).toBeNull();
        fireEvent.click(activeChip);
        expect(activeChip.getAttribute('aria-pressed')).toBe('false');
        expect(screen.getByRole('option', { name: /Alice/i })).toBeTruthy();

        // Switch to Bob, verify unlimited 5h quota renders empty string (no leading-zero fighting).
        fireEvent.click(screen.getByRole('option', { name: /Bob/i }));
        const limit5hInput = (await screen.findByLabelText('5h Limit token limit')) as HTMLInputElement;
        expect(limit5hInput.value).toBe('');

        // Add a second model rule, disable rule #1 (current default) -> rule #2 automatically becomes default.
        fireEvent.click(screen.getByRole('button', { name: /Add Model/i }));
        const toggle1 = screen.getByRole('switch', { name: /Enable rule #1/i });
        fireEvent.click(toggle1);
        expect(toggle1.getAttribute('aria-checked')).toBe('false');
        const defaultBtns = screen.getAllByRole('button', { name: /^(Default|Set Default)$/i });
        expect(defaultBtns[0].textContent).toMatch(/Set Default/i);
        expect(defaultBtns[1].textContent).toMatch(/^Default$/i);

        // Clicking Set Default on disabled rule #1 re-enables it automatically.
        fireEvent.click(defaultBtns[0]);
        expect(toggle1.getAttribute('aria-checked')).toBe('true');
    });

    it('creates a self Agent Share directly without peer email input', async () => {
        const mockCreateSelf = vi.fn().mockResolvedValue({
            id: 'as_self',
            consumer_user_id: 'u-alice',
            consumer_contact: 'alice@example.com',
            consumer_name: 'Alice',
            consumer_machine_id: 'm-office',
            provider_user_id: 'u-alice',
            provider_contact: 'alice@example.com',
            provider_name: 'Alice',
            provider_machine_id: 'm-office',
            status: 'active',
        });
        (window as any).go.main.App.CreateSelfAgentShare = mockCreateSelf;

        render(<AgentShareSettingsPanel lang="en" />);
        await waitFor(() => {
            expect(screen.getByRole('button', { name: /Request Share/i })).toBeTruthy();
        });
        fireEvent.click(screen.getByRole('button', { name: /Request Share/i }));

        fireEvent.click(screen.getByRole('radio', { name: /This Machine \(Self\)/i }));
        expect(screen.queryByLabelText(/Peer Email or Phone/i)).toBeNull();
        fireEvent.change(screen.getByLabelText(/Note \(Optional\)/i), {
            target: { value: 'Bridge intranet API for Cloud Agent' },
        });
        fireEvent.click(screen.getByRole('button', { name: /Create Self Share/i }));

        await waitFor(() => {
            expect(mockCreateSelf).toHaveBeenCalledWith('Bridge intranet API for Cloud Agent');
        });
    });
});

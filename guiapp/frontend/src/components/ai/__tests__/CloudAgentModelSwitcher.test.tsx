// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    ClearCloudAgentCodingModel,
    FetchMaclawLLMProfileModels,
    GetCloudAgentModelChoice,
    GetMaclawLLMProfilePanelState,
    ResetCloudAgentModelChoice,
    SwitchCloudAgentModel,
} from '../../../../wailsjs/go/main/App';
import { EventsOn } from '../../../../wailsjs/runtime';
import { CloudAgentModelSwitcher, cloudAgentInstanceIdFromPath } from '../CloudAgentModelSwitcher';
import { overlayTheme } from '../aiAssistantPanelTheme';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetCloudAgentModelChoice: vi.fn(),
    SwitchCloudAgentModel: vi.fn(),
    ResetCloudAgentModelChoice: vi.fn(),
    ClearCloudAgentCodingModel: vi.fn(),
    GetMaclawLLMProfilePanelState: vi.fn(),
    FetchMaclawLLMProfileModels: vi.fn(),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => () => {}),
}));

const panelState = {
    providers: [
        { id: 'prov-ds', name: 'DeepSeek', model: 'deepseek-v3', models: ['deepseek-chat', 'deepseek-v3'] },
        { id: 'prov-qw', name: 'Qwen', model: 'qwen-coder', models: ['qwen-coder', 'qwen-coder-max'] },
        { id: 'hub', name: 'Hub 内置服务', model: 'auto', is_hub_service: true },
    ],
    profiles: {},
};

function sessionChoice(overrides: Record<string, unknown> = {}) {
    return {
        kind: 'session',
        official: false,
        pinned: true,
        providerId: 'prov-ds',
        providerName: 'DeepSeek',
        model: 'deepseek-v3',
        ...overrides,
    };
}

function codingChoice(overrides: Record<string, unknown> = {}) {
    return {
        kind: 'coding',
        official: false,
        pinned: true,
        providerId: 'prov-ds',
        providerName: 'DeepSeek',
        model: 'deepseek-v3',
        codingProviderId: 'prov-qw',
        codingProviderName: 'Qwen',
        codingModel: 'qwen-coder',
        ...overrides,
    };
}

describe('CloudAgentModelSwitcher', () => {
    afterEach(() => {
        cleanup();
        vi.clearAllMocks();
    });

    // The chip renders as soon as the choice lands; the provider catalog
    // (GetMaclawLLMProfilePanelState) settles a tick later and its model lists
    // fill the coding level. Flush microtasks/timers before opening the menu.
    async function flushCatalog() {
        await act(async () => {
            await new Promise((resolve) => setTimeout(resolve, 0));
        });
    }

    it('parses the cloud chat projectPath into the instance id', () => {
        expect(cloudAgentInstanceIdFromPath('cloud-agent:cag_123')).toBe('cag_123');
        expect(cloudAgentInstanceIdFromPath('cloud-agent:cag_123:extra')).toBe('cag_123');
        expect(cloudAgentInstanceIdFromPath('D:/tasks/one')).toBe('');
    });

    it('shows the current model and switches a session instance between providers', async () => {
        let choice = sessionChoice();
        vi.mocked(GetCloudAgentModelChoice).mockImplementation(async () => choice);
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue(panelState as any);
        vi.mocked(FetchMaclawLLMProfileModels).mockResolvedValue([{ id: 'qwen-coder', name: 'qwen-coder' }] as any);
        vi.mocked(SwitchCloudAgentModel).mockImplementation(async (_id, _slot, providerId, model) => {
            choice = sessionChoice({ providerId, providerName: providerId === 'prov-qw' ? 'Qwen' : 'DeepSeek', model });
            return choice as any;
        });
        vi.mocked(ResetCloudAgentModelChoice).mockImplementation(async () => {
            choice = sessionChoice({ official: true, providerId: '', providerName: '', model: '' });
            return choice as any;
        });
        const showToast = vi.fn();

        render(
            <CloudAgentModelSwitcher
                instanceId="cloud-agent:cag1"
                cloudKind="session"
                lang="zh"
                theme={overlayTheme}
                showToast={showToast}
            />,
        );
        await waitFor(() => {
            expect(screen.getByTestId('cloud-agent-model-chip').textContent).toContain('deepseek-v3');
        });
        expect(GetCloudAgentModelChoice).toHaveBeenCalledWith('cag1');
        await flushCatalog();

        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        const menu = await screen.findByTestId('qs-model-menu');
        // The follow row is the official-model reset, not 使用模型分配.
        const follow = screen.getByTestId('qs-model-menu-follow');
        expect(follow.textContent).toContain('官方模型');
        // Hub-service rows are filtered out of the provider options.
        expect(menu.textContent).not.toContain('Hub 内置服务');
        expect(menu.textContent).toContain('Qwen');

        // Switching provider stages its configured default model and pushes it;
        // the menu stays open (staged provider click), so the official reset
        // row is right there.
        const qwenRow = Array.from(menu.querySelectorAll('[role="option"]')).find((row) => row.textContent?.includes('Qwen'));
        expect(qwenRow).toBeTruthy();
        fireEvent.click(qwenRow!);
        await waitFor(() => {
            expect(SwitchCloudAgentModel).toHaveBeenCalledWith('cag1', '', 'prov-qw', 'qwen-coder');
        });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-agent-model-chip').textContent).toContain('Qwen');
        });
        expect(showToast).toHaveBeenCalledWith(expect.stringContaining('下一轮对话生效'), 'success');

        // The official reset is pinned and reported.
        fireEvent.click(await screen.findByTestId('qs-model-menu-follow'));
        await waitFor(() => {
            expect(ResetCloudAgentModelChoice).toHaveBeenCalledWith('cag1');
        });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-agent-model-chip').textContent).toContain('官方模型');
        });

        // Back on the official model there is no custom provider to mark
        // current: the synthetic official row keeps every real provider a
        // switch target instead of freezing the first one as "current".
        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        const officialMenu = await screen.findByTestId('qs-model-menu');
        const qwenAgain = Array.from(officialMenu.querySelectorAll('[role="option"]'))
            .find((row) => row.textContent?.includes('Qwen'));
        expect(qwenAgain).toBeTruthy();
        fireEvent.click(qwenAgain!);
        await waitFor(() => {
            expect(SwitchCloudAgentModel).toHaveBeenLastCalledWith('cag1', '', 'prov-qw', 'qwen-coder');
        });
    });

    it('remounts per instance: a session switch closes an open menu and reads the new instance', async () => {
        // The panel keeps one mounted chip while the operator activates other
        // cloud task tabs; the chip must follow the new instance (keyed
        // remount), not keep showing the old session's open menu.
        vi.mocked(GetCloudAgentModelChoice).mockImplementation(async (id: string) => (
            id === 'cag2'
                ? sessionChoice({ providerId: 'prov-qw', providerName: 'Qwen', model: 'qwen-coder' })
                : sessionChoice()
        ));
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue(panelState as any);
        const { rerender } = render(
            <CloudAgentModelSwitcher instanceId="cloud-agent:cag1" cloudKind="session" lang="zh" theme={overlayTheme} />,
        );
        await waitFor(() => {
            expect(screen.getByTestId('cloud-agent-model-chip').textContent).toContain('deepseek-v3');
        });
        await flushCatalog();
        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        await screen.findByTestId('qs-model-menu');

        const chipBefore = screen.getByTestId('cloud-agent-model-chip');
        rerender(<CloudAgentModelSwitcher instanceId="cloud-agent:cag2" cloudKind="session" lang="zh" theme={overlayTheme} />);
        await waitFor(() => {
            expect(screen.getByTestId('cloud-agent-model-chip').textContent).toContain('qwen-coder');
        });
        // A keyed remount gives the chip a fresh DOM node and drops the open
        // menu; reusing the node would mean the old session's popover survived.
        expect(screen.getByTestId('cloud-agent-model-chip')).not.toBe(chipBefore);
        expect(screen.queryByTestId('qs-model-menu')).toBeNull();
    });

    it('opens a two-level menu on a coding instance and switches 编码/审查 independently', async () => {
        let choice = codingChoice();
        vi.mocked(GetCloudAgentModelChoice).mockImplementation(async () => choice);
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue(panelState as any);
        vi.mocked(FetchMaclawLLMProfileModels).mockImplementation(async (providerId: string) => {
            const provider = panelState.providers.find((item) => item.id === providerId);
            return (provider?.models || []).map((m) => ({ id: m, name: m })) as any;
        });
        vi.mocked(SwitchCloudAgentModel).mockImplementation(async (_id, slot, providerId, model) => {
            if (slot === 'implement') {
                choice = codingChoice({ codingProviderId: providerId, codingProviderName: 'Qwen', codingModel: model });
            } else {
                choice = codingChoice({ providerId, providerName: 'DeepSeek', model });
            }
            return choice as any;
        });
        vi.mocked(ClearCloudAgentCodingModel).mockImplementation(async () => {
            choice = codingChoice({ codingProviderId: '', codingProviderName: '', codingModel: '' });
            return choice as any;
        });

        render(
            <CloudAgentModelSwitcher
                instanceId="cloud-agent:cag2"
                cloudKind="coding"
                lang="zh"
                theme={overlayTheme}
                showToast={vi.fn()}
            />,
        );
        await waitFor(() => {
            const chip = screen.getByTestId('cloud-agent-model-chip').textContent || '';
            // Coding leads when it differs from review (same convention as the local task chip).
            expect(chip).toContain('qwen-coder');
            expect(chip).toContain('deepseek-v3');
        });
        await flushCatalog();

        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        await screen.findByTestId('qs-model-menu');
        // Root level: the two role rows only.
        expect(screen.getByTestId('qs-model-menu-role-coding').textContent).toContain('编码模型');
        expect(screen.getByTestId('qs-model-menu-role-review').textContent).toContain('审查模型');

        // Coding level: 与审查相同 follow row + the implement model list.
        fireEvent.click(screen.getByTestId('qs-model-menu-role-coding'));
        const codingFollow = await screen.findByTestId('qs-model-menu-coding-follow');
        expect(codingFollow.textContent).toContain('与审查相同');
        fireEvent.click(screen.getByTestId('qs-model-menu-coding-model-qwen-coder-max'));
        await waitFor(() => {
            expect(SwitchCloudAgentModel).toHaveBeenCalledWith('cag2', 'implement', 'prov-qw', 'qwen-coder-max');
        });

        // Reopen → coding level again → follow row clears the implement slot.
        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        fireEvent.click(await screen.findByTestId('qs-model-menu-role-coding'));
        fireEvent.click(await screen.findByTestId('qs-model-menu-coding-follow'));
        await waitFor(() => {
            expect(ClearCloudAgentCodingModel).toHaveBeenCalledWith('cag2');
        });

        // Review level: the follow row is the official model, and a model click
        // pushes the review slot.
        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        fireEvent.click(await screen.findByTestId('qs-model-menu-role-review'));
        const reviewFollow = await screen.findByTestId('qs-model-menu-follow');
        expect(reviewFollow.textContent).toContain('官方模型');
        const modelRow = Array.from(screen.getByTestId('qs-model-menu').querySelectorAll('[role="option"]'))
            .find((row) => row.textContent?.trim() === 'deepseek-chat');
        expect(modelRow).toBeTruthy();
        fireEvent.click(modelRow!);
        await waitFor(() => {
            expect(SwitchCloudAgentModel).toHaveBeenCalledWith('cag2', 'review', 'prov-ds', 'deepseek-chat');
        });
    });

    it('lists the review provider models in the coding level while coding follows review', async () => {
        // No coding pair on the pin: coding follows 审查. The coding level
        // must still offer the effective (review) provider's models so picking
        // one pins the coding slot explicitly.
        let choice = codingChoice({ codingProviderId: '', codingProviderName: '', codingModel: '' });
        vi.mocked(GetCloudAgentModelChoice).mockImplementation(async () => choice);
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue(panelState as any);
        vi.mocked(FetchMaclawLLMProfileModels).mockImplementation(async (providerId: string) => {
            const provider = panelState.providers.find((item) => item.id === providerId);
            return (provider?.models || []).map((m) => ({ id: m, name: m })) as any;
        });
        vi.mocked(SwitchCloudAgentModel).mockImplementation(async (_id, slot, providerId, model) => {
            choice = codingChoice({ codingProviderId: providerId, codingProviderName: 'DeepSeek', codingModel: model });
            return choice as any;
        });

        render(
            <CloudAgentModelSwitcher
                instanceId="cloud-agent:cag4"
                cloudKind="coding"
                lang="zh"
                theme={overlayTheme}
                showToast={vi.fn()}
            />,
        );
        await waitFor(() => {
            expect(screen.getByTestId('cloud-agent-model-chip').textContent).toContain('deepseek-v3');
        });
        await flushCatalog();

        fireEvent.click(screen.getByTestId('cloud-agent-model-chip'));
        await screen.findByTestId('qs-model-menu');
        fireEvent.click(screen.getByTestId('qs-model-menu-role-coding'));
        await screen.findByTestId('qs-model-menu-coding-follow');
        // The review provider's model rows show under the coding level.
        fireEvent.click(screen.getByTestId('qs-model-menu-coding-model-deepseek-chat'));
        await waitFor(() => {
            expect(SwitchCloudAgentModel).toHaveBeenCalledWith('cag4', 'implement', 'prov-ds', 'deepseek-chat');
        });
    });

    it('renders nothing until a choice or provider catalog is available', async () => {
        vi.mocked(GetCloudAgentModelChoice).mockResolvedValue(sessionChoice({ official: true, providerId: '', providerName: '', model: '' }) as any);
        vi.mocked(GetMaclawLLMProfilePanelState).mockResolvedValue({ providers: [], profiles: {} } as any);
        const { container } = render(
            <CloudAgentModelSwitcher instanceId="cloud-agent:cag3" cloudKind="session" lang="zh" theme={overlayTheme} />,
        );
        await waitFor(() => {
            expect(GetCloudAgentModelChoice).toHaveBeenCalledWith('cag3');
        });
        expect(container.querySelector('[data-testid="cloud-agent-model-chip"]')).toBeNull();
    });
});

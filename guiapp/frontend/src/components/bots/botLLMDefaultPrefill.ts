import type { BotLLMProviderOption, BotLLMRoleSetting, BotLLMRolesSetting } from './BotLLMSettingsDialog';

export type MBotProfileDefaultSummary = {
    provider_id?: string;
    provider_name?: string;
    model?: string;
    configured?: boolean;
};

export type MBotPanelProviderSummary = {
    id?: string;
    name?: string;
    is_hub_service?: boolean;
};

function resolveDefaultProvider(
    summary: MBotProfileDefaultSummary | null | undefined,
    providers: BotLLMProviderOption[],
    panelProviders?: MBotPanelProviderSummary[],
): BotLLMProviderOption | undefined {
    const providerId = String(summary?.provider_id ?? '').trim().toLowerCase();
    if (providerId && Array.isArray(panelProviders)) {
        const panelMatch = panelProviders.find(item => String(item.id ?? '').trim().toLowerCase() === providerId);
        if (panelMatch?.is_hub_service) {
            const hub = providers.find(item => item.isHubService);
            if (hub) return hub;
        }
        const panelName = String(panelMatch?.name ?? '').trim().toLowerCase();
        if (panelName) {
            const byPanelName = providers.find(item => item.name.trim().toLowerCase() === panelName);
            if (byPanelName) return byPanelName;
        }
    }
    const providerName = String(summary?.provider_name ?? '').trim().toLowerCase();
    if (!providerName) return undefined;
    return providers.find(item => item.name.trim().toLowerCase() === providerName);
}

/**
 * Prefills MBot settings roles from the 模型分配 → MBot model summary when
 * MBot has no separate custom override (mode === 'default').
 *
 * Separate settings saved inside MBot (mode === 'custom') are returned
 * untouched so they always take priority.
 */
export function applyMBotDefaultPrefill(params: {
    mode: 'default' | 'custom';
    name: string;
    model: string;
    roles: BotLLMRolesSetting | null | undefined;
    providers: BotLLMProviderOption[];
    mbotSummary: MBotProfileDefaultSummary | null | undefined;
    panelProviders?: MBotPanelProviderSummary[];
}): {
    name: string;
    model: string;
    roles: BotLLMRolesSetting | null | undefined;
} {
    const { mode, name, model, roles, providers, mbotSummary, panelProviders } = params;
    if (mode !== 'default') {
        return { name, model, roles };
    }
    const defaultModel = String(mbotSummary?.model ?? '').trim();
    const provider = resolveDefaultProvider(mbotSummary, providers, panelProviders);
    if (!defaultModel || !provider) {
        return { name, model, roles };
    }
    const role: BotLLMRoleSetting = provider.isHubService
        ? { official: true, model: defaultModel }
        : {
            name: provider.name,
            url: provider.url,
            model: defaultModel,
            protocol: provider.protocol || undefined,
            wireAPI: provider.wireAPI || undefined,
        };
    return {
        name: provider.name,
        model: defaultModel,
        roles: {
            foreground: { ...role },
            background: { ...role },
            computer_use: { ...role },
            decision: roles?.decision ?? { inherit: true },
            grounder: roles?.grounder ?? { unused: true },
        },
    };
}

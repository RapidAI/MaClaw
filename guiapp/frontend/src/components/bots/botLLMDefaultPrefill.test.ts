import { describe, expect, it } from 'vitest';
import { applyMBotDefaultPrefill } from './botLLMDefaultPrefill';
import type { BotLLMProviderOption } from './BotLLMSettingsDialog';

const providers: BotLLMProviderOption[] = [
    {
        name: 'DeepSeek',
        url: 'https://api.deepseek.com/v1',
        key: 'sk-test',
        model: 'deepseek-chat',
        protocol: 'openai',
        wireAPI: 'chat',
        models: ['deepseek-chat', 'deepseek-reasoner'],
        agentType: '',
        isHubService: false,
    },
    {
        name: 'MaClaw Official',
        url: '',
        key: '',
        model: 'auto',
        protocol: '',
        wireAPI: '',
        models: ['auto'],
        agentType: '',
        isHubService: true,
    },
];

describe('applyMBotDefaultPrefill', () => {
    it('prefills roles from mbot profile summary when mode is default', () => {
        const result = applyMBotDefaultPrefill({
            mode: 'default',
            name: '',
            model: '',
            roles: null,
            providers,
            mbotSummary: { provider_name: 'DeepSeek', model: 'deepseek-reasoner', configured: true },
        });
        expect(result.name).toBe('DeepSeek');
        expect(result.model).toBe('deepseek-reasoner');
        expect(result.roles?.foreground).toMatchObject({ name: 'DeepSeek', model: 'deepseek-reasoner' });
        expect(result.roles?.background).toMatchObject({ name: 'DeepSeek', model: 'deepseek-reasoner' });
        expect(result.roles?.computer_use).toMatchObject({ name: 'DeepSeek', model: 'deepseek-reasoner' });
        expect(result.roles?.decision).toEqual({ inherit: true });
        expect(result.roles?.grounder).toEqual({ unused: true });
    });

    it('matches the hub service provider via panelProviders provider_id even when display names differ', () => {
        const result = applyMBotDefaultPrefill({
            mode: 'default',
            name: '',
            model: '',
            roles: null,
            providers,
            mbotSummary: { provider_id: 'hub-id', provider_name: 'MaClaw 官方', model: 'high', configured: true },
            panelProviders: [{ id: 'hub-id', name: 'MaClaw 官方', is_hub_service: true }],
        });
        expect(result.roles?.foreground).toEqual({ official: true, model: 'high' });
    });

    it('does not override an explicit custom setting saved inside MBot', () => {
        const existingRoles = {
            foreground: { name: 'DeepSeek', model: 'deepseek-chat' },
            background: { name: 'DeepSeek', model: 'deepseek-chat' },
            computer_use: { name: 'DeepSeek', model: 'deepseek-chat' },
            decision: { name: 'DeepSeek', model: 'deepseek-chat' },
            grounder: { unused: true },
        };
        const result = applyMBotDefaultPrefill({
            mode: 'custom',
            name: 'DeepSeek',
            model: 'deepseek-chat',
            roles: existingRoles,
            providers,
            mbotSummary: { provider_name: 'MaClaw Official', model: 'high', configured: true },
        });
        expect(result).toEqual({ name: 'DeepSeek', model: 'deepseek-chat', roles: existingRoles });
    });

    it('leaves default values unchanged when summary provider is missing', () => {
        const result = applyMBotDefaultPrefill({
            mode: 'default',
            name: 'existing',
            model: 'm1',
            roles: null,
            providers,
            mbotSummary: { provider_name: 'Removed Provider', model: 'x1' },
        });
        expect(result).toEqual({ name: 'existing', model: 'm1', roles: null });
    });
});

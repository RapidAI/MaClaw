import { describe, expect, it, vi } from 'vitest';

const { probeMock } = vi.hoisted(() => ({ probeMock: vi.fn() }));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    FetchProviderModels: vi.fn(),
    ProbeMaclawLLMProviderModel: (...args: unknown[]) => probeMock(...args),
    TestAndSaveMaclawLLMProviders: vi.fn(),
}));

import { KNOWN_OPENAI_ENDPOINTS, mergeFetchedProviderModels, nextProviderModelChoices, probeProviderModelForShare, providerModelChoices, quickFillModelCatalog } from '../LLMConfigPanelShared';
import { PROVIDER_LOGOS } from '../providerLogos';

describe('Maclaw provider quick-fill catalog', () => {
    it('lists Google AI Studio on the OpenAI-compatible API key base', () => {
        const google = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === 'Google AI Studio');

        expect(google).toMatchObject({
            url: 'https://generativelanguage.googleapis.com/v1beta/openai',
            model: 'gemini-3.8-flash',
            protocol: 'openai',
            context_length: 1000000,
            models: ['gemini-3.8-flash', 'gemini-4-argon'],
        });
        expect(google?.auth_type ?? '').toBe('');
        expect(google?.wire_api ?? '').toBe('');
        expect(PROVIDER_LOGOS['Google AI Studio']).toBeTruthy();
    });

    it('lists Google Gemini on the native generateContent base', () => {
        const gemini = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === 'Google Gemini');

        expect(gemini).toMatchObject({
            url: 'https://generativelanguage.googleapis.com/v1beta',
            model: 'gemini-3.8-flash',
            protocol: 'google',
            context_length: 1000000,
            models: ['gemini-3.8-flash', 'gemini-4-argon'],
        });
        expect(gemini?.auth_type ?? '').toBe('');
        expect(gemini?.wire_api ?? '').toBe('');
        expect(PROVIDER_LOGOS['Google Gemini']).toBeTruthy();
    });

    it('keeps Qwen defaults aligned with the built-in GUI provider', () => {
        const qwen = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === 'Qwen');

        expect(qwen).toMatchObject({
            url: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
            model: 'qwen3.8-flash',
            context_length: 400000,
        });
    });

    it('lists Tencent Token Plan on the mainland OpenAI chat base', () => {
        const tencent = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === '腾讯TokenPlan');

        expect(tencent).toMatchObject({
            url: 'https://tokenhub.tencentmaas.com/plan/v3',
            model: 'auto',
            protocol: 'openai',
            context_length: 128000,
        });
        expect(tencent?.wire_api ?? '').toBe('');
        expect(PROVIDER_LOGOS['腾讯TokenPlan']).toBeTruthy();
        expect(PROVIDER_LOGOS['腾讯云']).toBeTruthy();
    });

    it('lists xAI-Grok on Grok 4.7 with a chat catalog before a manual fetch', () => {
        const xai = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === 'xAI-Grok');

        expect(xai).toMatchObject({
            url: 'https://api.x.ai/v1',
            model: 'grok-4.7',
            context_length: 400000,
            auth_type: 'oauth',
            wire_api: 'responses',
            models: [
                'grok-4.7',
                'grok-4.6',
                'grok-4.5',
                'grok-4.3',
                'grok-4.20-0309-reasoning',
                'grok-4.20-0309-non-reasoning',
                'grok-4.20-multi-agent-0309',
                'grok-4.1-fast',
                'grok-build-0.1',
            ],
        });
        expect(quickFillModelCatalog(
            { name: 'DeepSeek' },
            xai!,
        )).toEqual(xai!.models);
        expect(providerModelChoices({
            model: 'grok-4.7',
            models: xai!.models,
        }).map(model => model.id)).toContain('grok-4.1-fast');
    });

    it('lists China Telecom Xingchen on the MaaS OpenAI chat base', () => {
        const xingchen = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === '星辰大模型');

        expect(xingchen).toMatchObject({
            url: 'https://api-maas.teleai.com.cn/v1',
            model: 'TeleChat3-438B-A24B',
            protocol: 'openai',
            context_length: 256000,
            models: ['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B'],
        });
        expect(PROVIDER_LOGOS['星辰大模型']).toBeTruthy();
        expect(providerModelChoices({
            model: 'Xing4.0-29B-A4B',
            models: ['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B'],
        }).map(model => model.id)).toEqual(['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B']);
    });

    it('lists Mistral AI on the La Plateforme OpenAI base with the brand mark', () => {
        const mistral = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === 'Mistral AI');

        expect(mistral).toMatchObject({
            url: 'https://api.mistral.ai/v1',
            model: 'mistral-large-latest',
            context_length: 262144,
            models: ['mistral-large-latest', 'mistral-medium-latest', 'mistral-small-latest', 'codestral-latest'],
        });
        expect(mistral?.protocol ?? '').toBe('');
        expect(mistral?.auth_type ?? '').toBe('');
        expect(PROVIDER_LOGOS['Mistral AI']).toBeTruthy();
    });

    it('gives Cursor an icon on the provider chip', () => {
        expect(PROVIDER_LOGOS['Cursor']).toBeTruthy();
    });

    it('replaces a stale model catalog when quick-fill changes provider', () => {
        const xingchen = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === '星辰大模型');
        const deepseek = KNOWN_OPENAI_ENDPOINTS.find(provider => provider.name === 'DeepSeek');
        expect(xingchen && deepseek).toBeTruthy();
        expect(quickFillModelCatalog(
            { name: 'DeepSeek', models: ['deepseek-chat', 'deepseek-reasoner'] },
            xingchen!,
        )).toEqual(['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B']);
        expect(quickFillModelCatalog(
            { name: '星辰大模型', models: ['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B'] },
            deepseek!,
        )).toEqual(['deepseek-chat']);
        expect(quickFillModelCatalog(
            { name: 'DeepSeek', models: ['deepseek-chat', 'deepseek-reasoner'] },
            deepseek!,
        )).toEqual(['deepseek-chat', 'deepseek-reasoner']);
        expect(nextProviderModelChoices(
            [{ id: 'old-model', name: 'Old' }],
            { model: 'TeleChat3-438B-A24B', models: ['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B'] },
        ).map(model => model.id)).toEqual(['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B']);
        const namedCatalog = [{ id: 'TeleChat3-438B-A24B', name: '旗舰' }, { id: 'Xing4.0-29B-A4B', name: '轻量' }];
        expect(nextProviderModelChoices(
            namedCatalog,
            { model: 'TeleChat3-438B-A24B', models: ['TeleChat3-438B-A24B', 'Xing4.0-29B-A4B'] },
        )).toBe(namedCatalog);
    });
});

describe('mergeFetchedProviderModels', () => {
    const preset = ['MiniMax-M2.7', 'MiniMax-M2.7-highspeed', 'MiniMax-M3'];

    it('keeps an identical catalog from marking the row changed', () => {
        const merged = mergeFetchedProviderModels(
            { name: 'MiniMax Code', model: 'MiniMax-M2.7', models: preset },
            preset,
        );
        expect(merged.changed).toBe(false);
        expect(merged.models).toEqual(preset);
    });

    it('puts a live roster id in front of the saved preset', () => {
        const merged = mergeFetchedProviderModels(
            { name: 'MiniMax Code', model: 'MiniMax-M2.7', models: preset },
            ['MiniMax-M3.1-Flash', 'MiniMax-M2.7'],
        );
        expect(merged.changed).toBe(true);
        expect(merged.models.slice(0, 3)).toEqual(['MiniMax-M3.1-Flash', 'MiniMax-M2.7', 'MiniMax-M2.7-highspeed']);
    });

    it('replaces a Qoder list and ignores the saved model', () => {
        const same = mergeFetchedProviderModels(
            { name: 'Qoder 国内版', model: 'kept-out', models: ['Qwen3.8-Max'] },
            ['Qwen3.8-Max'],
        );
        expect(same.changed).toBe(false);
        expect(same.models).toEqual(['Qwen3.8-Max']);
        const replaced = mergeFetchedProviderModels(
            { name: 'Qoder 国内版', model: 'kept-out', models: ['Qwen3.8-Max'] },
            ['Qwen3.6-Plus'],
        );
        expect(replaced.changed).toBe(true);
        expect(replaced.models).toEqual(['Qwen3.6-Plus']);
    });
});

describe('share model probe', () => {
    it('probes the catalog model by provider name and does not save the provider list', async () => {
        probeMock.mockReset();
        probeMock.mockRejectedValue(new Error('model "default-model" not found'));

        const outcome = await probeProviderModelForShare(
            {
                name: 'WorkBuddy 国际版',
                url: 'https://www.workbuddy.ai/v2',
                key: '',
                model: 'deepseek-v4.1-flash',
            },
            'default-model',
            (en) => en,
        );

        expect(probeMock).toHaveBeenCalledTimes(1);
        expect(probeMock).toHaveBeenCalledWith('WorkBuddy 国际版', 'default-model');
        expect(outcome.ok).toBe(false);
        expect(outcome.error).toContain('default-model');
        expect(outcome.error).not.toContain('deepseek-v4.1-flash');
    });
});

import { readFileSync } from 'node:fs';
import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotLLMSettingsDialog, type BotLLMProviderOption } from './BotLLMSettingsDialog';
import {
    BotNetworkSettingsDialog,
    BotSettingsTabs,
    BotSubTabs,
    normalizeDesktopProxyMode,
    type BotNetworkSettingsLabels,
    type BotNetworkState,
    type DesktopProxyModeState,
} from './BotNetworkSettingsDialog';

const { saveProfiles, probeProviderModel } = vi.hoisted(() => ({
    saveProfiles: vi.fn(async (..._args: unknown[]) => undefined),
    probeProviderModel: vi.fn(async (..._args: unknown[]) => ({ message: 'pong' })),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    // Never settles: the cached provider list is what these tests read, and a
    // late answer would land after the test has already asserted.
    FetchProviderModels: () => new Promise(() => { /* pending */ }),
    ProbeMaclawLLMProviderModel: (...args: unknown[]) => probeProviderModel(...args),
    GetMaclawLLMProfilePanelState: () => Promise.resolve({
        providers: [{ id: 'hub', name: 'MaClaw Official', model: 'auto', models: ['auto'], is_hub_service: true, connection_test_passed: true }],
        profiles: {
            version: 1,
            assistant: { provider_id: 'hub', model: 'auto' },
            coding: { inherit_assistant: true },
            foreground: { inherit_hub: true },
            background: { inherit_hub: true },
            computer_use: { inherit_hub: true },
            grounder: { inherit_hub: true },
        },
        hub_role_models: { foreground: 'auto', background: 'worker', computer_use: 'auto' },
        assistant: { provider_id: 'hub', provider_name: 'MaClaw Official', model: 'auto', health: 'configured' },
        coding: { inherit_assistant: true, provider_id: 'hub', model: 'auto', health: 'configured' },
        foreground: { model: 'auto', inherit_hub: true, provider_name: 'Hub', configured: true },
        background: { model: 'worker', inherit_hub: true, provider_name: 'Hub', configured: true },
        computer_use: { model: 'auto', inherit_hub: true, provider_name: 'Hub', configured: true },
        grounder: { inherit_hub: true },
        revision: 'rev-1',
    }),
    SaveMaclawLLMProfiles: (...args: unknown[]) => saveProfiles(...args),
    TestMaclawLLMProfile: () => Promise.resolve({}),
    FetchMaclawLLMProfileModels: () => Promise.resolve([]),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: () => {},
    EventsOff: () => {},
}));

const llmLabels = {
    title: 'Bot 用的模型',
    sharedHint: '这个账号下的所有 Bot 共用这里的模型，改了一起生效。',
    useDefault: '默认',
    defaultHint: '交回服务自己决定：前台、后台、电脑操作和定位都跟着 Hub 或管理员的默认。',
    useCustom: '自定义',
    customHint: '在这台电脑上为每个角色指定服务商和模型。',
    providerLabel: '服务商',
    modelLabel: '模型',
    modelLoading: '正在获取模型列表…',
    modelEmpty: '这个服务商暂时没有可选模型。',
    noProviders: '这台电脑上没有可用的服务商。',
    roleSaveHint: '有些角色还只在这台电脑上。保存一次后才会交给 Bot。',
    test: '测试',
    testing: '测试中…',
    testOk: '可用，模型已回复。',
    save: '保存',
    cancel: '取消',
    close: '关闭',
};

const providers: BotLLMProviderOption[] = [{
    name: 'DeepSeek',
    url: 'https://api.deepseek.com/v1',
    key: 'sk-ds',
    model: 'deepseek-chat',
    protocol: 'openai',
    wireAPI: '',
    models: ['deepseek-chat', 'deepseek-flash'],
    agentType: '',
    isHubService: false,
}];

const networkLabels: BotNetworkSettingsLabels = {
    heading: '设置',
    title: '云桌面网络',
    hint: '云桌面访问网站的方式。',
    current: (mode: string) => `当前：${mode}`,
    modes: {
        proxy: { name: '海外代理', hint: '全部走代理。' },
        direct: { name: '直连', hint: '全部直连。' },
        smart: { name: '智能', hint: '按站点自动决定。' },
        custom: { name: '自定义代理', hint: '全部走你填写的代理服务器。' },
        relay: { name: '经当前桌面出网', hint: '流量从你正在用的这台电脑出去。' },
    },
    followDefault: { name: '走全局设置', hint: '没有单独设置时，跟着全局设置的出网方式。' },
    locked: '管理员锁定了这一项。',
    save: '保存',
    cancel: '取消',
    close: '关闭',
    botTitle: '本 MBot',
    botTitleFor: (name: string) => `MBot「${name}」`,
    botHint: '只作用于这个 MBot 的出网方式。',
    botCurrent: (mode: string) => `当前生效：${mode}`,
    botAccountRoute: (mode: string) => `走全局设置，全局当前是${mode}。`,
    botNotApplied: '这个 MBot 的流量跟账号一起出去，单独路由暂时不会生效。',
    proxyUrlLabel: '代理服务器',
    proxyUrlPlaceholder: 'http://127.0.0.1:7890',
    proxyUrlRequired: '请填写代理服务器地址。',
    proxyUrlInvalid: '这不是有效的代理地址，请填写 http://主机:端口。',
    proxyUrlPort: '代理地址需要带端口，例如 http://127.0.0.1:7890。',
    intranetHint: '这是你在「桌面」里安装的内网桌面，流量从那台机器出去。',
    defaultMark: '默认方式',
};

const unlockedState: DesktopProxyModeState = { mode: 'smart', locked: false };

function readWorkspaceCss(): string {
    const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
    const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
    return readFileSync(cssPath, 'utf8');
}

describe('Bot settings tabs', () => {
    it('renders the tabs and marks only the active one', () => {
        render(<BotSettingsTabs active="model" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={() => {}} />);
        const tabs = screen.getAllByRole('tab');
        expect(tabs.map(tab => tab.textContent)).toEqual(['模型', '网络', '电脑']);
        expect(screen.getByTestId('bot-settings-tab-model').getAttribute('aria-selected')).toBe('true');
        expect(screen.getByTestId('bot-settings-tab-network').getAttribute('aria-selected')).toBe('false');
    });

    it('only reports a tab that is not already active', () => {
        const onSelect = vi.fn();
        render(<BotSettingsTabs active="model" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={onSelect} />);
        fireEvent.click(screen.getByTestId('bot-settings-tab-model'));
        expect(onSelect).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('bot-settings-tab-network'));
        expect(onSelect).toHaveBeenCalledWith('network');
    });

    // The ARIA tabs pattern: the strip is one tab stop, and arrows move between
    // its tabs. Without roving tabindex Tab would stop twice and arrows would
    // scroll the page instead.
    it('is a single tab stop and moves with the arrow keys', () => {
        const onSelect = vi.fn();
        render(<BotSettingsTabs active="model" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={onSelect} />);
        expect(screen.getByTestId('bot-settings-tab-model').getAttribute('tabindex')).toBe('0');
        expect(screen.getByTestId('bot-settings-tab-network').getAttribute('tabindex')).toBe('-1');

        const list = screen.getByTestId('bot-settings-tabs');
        fireEvent.keyDown(list, { key: 'ArrowRight' });
        expect(onSelect).toHaveBeenLastCalledWith('network');
        fireEvent.keyDown(list, { key: 'ArrowLeft' });
        expect(onSelect).toHaveBeenLastCalledWith('computer');
    });

    it('wraps the arrow keys around the ends', () => {
        const onSelect = vi.fn();
        render(<BotSettingsTabs active="model" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={onSelect} />);
        fireEvent.keyDown(screen.getByTestId('bot-settings-tabs'), { key: 'ArrowLeft' });
        expect(onSelect).toHaveBeenCalledWith('computer');
    });

    it('ignores arrows while the strip is disabled', () => {
        const onSelect = vi.fn();
        render(<BotSettingsTabs active="model" disabled labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={onSelect} />);
        fireEvent.keyDown(screen.getByTestId('bot-settings-tabs'), { key: 'ArrowRight' });
        expect(onSelect).not.toHaveBeenCalled();
    });

    it('shows the voice tab only when a label is supplied', () => {
        const onSelect = vi.fn();
        const view = render(<BotSettingsTabs active="model" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={onSelect} />);
        expect(screen.queryByTestId('bot-settings-tab-voice')).toBeNull();
        view.rerender(<BotSettingsTabs active="voice" labels={{ model: '模型', network: '网络', computer: '电脑', voice: '语音' }} onSelect={onSelect} />);
        expect(screen.getByTestId('bot-settings-tab-voice').getAttribute('aria-selected')).toBe('true');
        fireEvent.click(screen.getByTestId('bot-settings-tab-model'));
        expect(onSelect).toHaveBeenCalledWith('model');
    });

    it('renders the 9-tab merged workspace layout and highlights paired parents', () => {
        const onSelect = vi.fn();
        render(
            <BotSettingsTabs
                active="desktop"
                labels={{
                    model: '模型',
                    tools: 'MCP 与技能',
                    search: '搜索引擎',
                    knowledge: '知识库',
                    network: '网络',
                    computer: '电脑与节点',
                    desktop: '内网节点',
                    permission: '权限与本机',
                    local: '本机访问',
                    im: '连接与协作',
                    friends: '好友协作',
                    experience: '体验与提醒',
                }}
                onSelect={onSelect}
            />,
        );
        const tabs = screen.getAllByRole('tab');
        expect(tabs.map(t => t.textContent)).toEqual([
            '模型',
            'MCP 与技能',
            '搜索引擎',
            '知识库',
            '网络',
            '电脑与节点',
            '权限与本机',
            '连接与协作',
            '体验与提醒',
        ]);
        expect(screen.getByTestId('bot-settings-tab-computer').getAttribute('aria-selected')).toBe('true');
        expect(screen.queryByTestId('bot-settings-tab-desktop')).toBeNull();
        expect(screen.queryByTestId('bot-settings-tab-local')).toBeNull();
        expect(screen.queryByTestId('bot-settings-tab-friends')).toBeNull();

        fireEvent.keyDown(screen.getByTestId('bot-settings-tabs'), { key: 'ArrowRight' });
        expect(onSelect).toHaveBeenCalledWith('permission');
    });

    it('renders BotSubTabs and switches between paired sub-tabs', () => {
        const onSelect = vi.fn();
        render(
            <BotSubTabs
                active="computer"
                items={[
                    { id: 'computer', label: '运行与维护' },
                    { id: 'desktop', label: '内网节点' },
                ]}
                onSelect={onSelect}
            />,
        );
        expect(screen.getByTestId('bot-settings-subtab-computer').getAttribute('aria-selected')).toBe('true');
        expect(screen.getByTestId('bot-settings-subtab-computer').getAttribute('tabindex')).toBe('0');
        expect(screen.getByTestId('bot-settings-subtab-desktop').getAttribute('tabindex')).toBe('-1');
        fireEvent.click(screen.getByTestId('bot-settings-subtab-computer'));
        expect(onSelect).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('bot-settings-subtab-desktop'));
        expect(onSelect).toHaveBeenCalledWith('desktop');
        fireEvent.keyDown(screen.getByTestId('bot-settings-subtabs'), { key: 'ArrowRight' });
        expect(onSelect).toHaveBeenLastCalledWith('desktop');
    });
});

describe('Bot model settings dialog', () => {
    beforeEach(() => {
        saveProfiles.mockClear();
        probeProviderModel.mockClear();
        probeProviderModel.mockResolvedValue({ message: 'pong' });
    });

    function renderDialog(overrides: Partial<Parameters<typeof BotLLMSettingsDialog>[0]> = {}) {
        const onSubmit = vi.fn();
        const utils = render(
            <BotLLMSettingsDialog
                labels={llmLabels}
                providers={providers}
                initialMode="default"
                initialName=""
                initialModel=""
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                heading="设置"
                lang="zh-Hans"
                tabs={<BotSettingsTabs active="model" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={() => {}} />}
                {...overrides}
            />,
        );
        return { onSubmit, ...utils };
    }

    function chooseCustom() {
        const card = screen.getByTestId('bot-llm-mode-custom').closest('.bot-llm-dialog__option') as HTMLElement;
        fireEvent.click(within(card).getByText(llmLabels.useCustom));
        return card;
    }

    // The card is the control: clicking the description selects it, not just
    // the 16px radio. The selected card also has to look selected.
    it('saves MaClaw official for each local stage without changing the cloud default', () => {
        const { onSubmit } = renderDialog({ localDesktop: true });
        expect(screen.getByTestId('bot-llm-local')).toBeTruthy();
        expect(screen.getByTestId('bot-local-role-foreground-provider')).toHaveProperty('value', 'MaClaw 官方');
        expect(screen.getByTestId('bot-llm-mode-default')).toHaveProperty('checked', true);
        fireEvent.click(screen.getByTestId('bot-llm-save'));
        expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
            mode: 'default',
            localRoles: expect.objectContaining({
                foreground: { official: true, model: 'auto' },
                background: { official: true, model: 'auto' },
                computer_use: { official: true, model: 'auto' },
                grounder: { official: true, model: 'auto' },
            }),
        }));
    });

    it('keeps a cloud-only provider out of the local stage list', () => {
        renderDialog({
            localDesktop: true,
            initialMode: 'custom',
            initialRoles: {
                foreground: { name: 'CloudOnly', model: 'cloud-model', url: 'https://cloud.example/v1' },
                background: { name: 'CloudOnly', model: 'cloud-model', url: 'https://cloud.example/v1' },
                computer_use: { name: 'CloudOnly', model: 'cloud-model', url: 'https://cloud.example/v1' },
                grounder: { unused: true },
            },
        });
        const local = screen.getByTestId('bot-local-role-foreground-provider') as HTMLSelectElement;
        expect([...local.options].map(option => option.value)).toEqual(['MaClaw 官方', 'DeepSeek']);
        const cloud = screen.getByTestId('bot-role-foreground-provider') as HTMLSelectElement;
        expect([...cloud.options].map(option => option.value)).toContain('CloudOnly');
    });

    it('selects the custom card from anywhere on the card and shows the state', () => {
        renderDialog();
        const defaultCard = screen.getByTestId('bot-llm-mode-default').closest('.bot-llm-dialog__option') as HTMLElement;
        const customCard = screen.getByTestId('bot-llm-mode-custom').closest('.bot-llm-dialog__option') as HTMLElement;
        expect(defaultCard.className).toContain('is-selected');
        expect(customCard.className).not.toContain('is-selected');
        expect(screen.queryByTestId('bot-llm-roles')).toBeNull();
        fireEvent.click(within(customCard).getByText(llmLabels.useCustom));
        expect(screen.getByTestId('bot-llm-mode-custom')).toHaveProperty('checked', true);
        expect(customCard.className).toContain('is-selected');
        expect(defaultCard.className).not.toContain('is-selected');
        expect(customCard.contains(screen.getByTestId('bot-llm-roles'))).toBe(true);
    });

    it('keeps the mode while the owner works inside a role row', () => {
        const { onSubmit } = renderDialog({ initialMode: 'custom', initialName: 'DeepSeek', initialModel: 'deepseek-flash' });
        fireEvent.change(screen.getByTestId('bot-role-foreground-model'), { target: { value: 'deepseek-chat' } });
        expect(screen.getByTestId('bot-llm-mode-custom')).toHaveProperty('checked', true);
        expect(screen.getByTestId('bot-role-background-model')).toHaveProperty('value', 'deepseek-flash');
        fireEvent.click(screen.getByTestId('bot-llm-save'));
        expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
            mode: 'custom',
            model: 'deepseek-chat',
            roles: expect.objectContaining({
                foreground: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat' }),
                background: expect.objectContaining({ model: 'deepseek-flash' }),
                grounder: { unused: true },
            }),
        }));
        expect(saveProfiles).not.toHaveBeenCalled();
    });

    // The decision row follows the foreground model until the owner picks one.
    // Picking a model has to end that inheritance, or the choice was thrown
    // away on save and the row still claimed to be pinned (review 2026-12-13).
    it('keeps a model the owner picked for the decision row', () => {
        const { onSubmit } = renderDialog({
            initialMode: 'custom',
            initialName: 'DeepSeek',
            initialModel: 'deepseek-flash',
            initialRoles: {
                foreground: { name: 'DeepSeek', model: 'deepseek-flash' },
                background: { name: 'DeepSeek', model: 'deepseek-flash' },
                computer_use: { name: 'DeepSeek', model: 'deepseek-flash' },
                grounder: { unused: true },
            },
        });
        // The row says what it runs while it still follows the foreground.
        expect(screen.getByTestId('bot-role-decision-inherit')).toBeTruthy();
        fireEvent.change(screen.getByTestId('bot-role-decision-model'), { target: { value: 'deepseek-chat' } });
        expect(screen.queryByTestId('bot-role-decision-inherit')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-llm-save'));
        expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
            mode: 'custom',
            roles: expect.objectContaining({
                decision: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat' }),
            }),
        }));
    });

    it('groups the role rows under the custom card', () => {
        renderDialog({ initialMode: 'custom', initialName: 'DeepSeek', initialModel: 'deepseek-chat' });
        const customCard = screen.getByTestId('bot-llm-mode-custom').closest('.bot-llm-dialog__option') as HTMLElement;
        expect(customCard.contains(screen.getByTestId('bot-role-foreground-provider'))).toBe(true);
        expect(customCard.contains(screen.getByTestId('bot-role-foreground-model'))).toBe(true);
        expect(screen.queryByRole('checkbox', { name: '前台跟随 Hub' })).toBeNull();
    });

    it('marks the card unavailable when there is no provider to pick', () => {
        renderDialog({ providers: [] });
        const card = screen.getByTestId('bot-llm-mode-custom').closest('.bot-llm-dialog__option') as HTMLElement;
        expect(card.className).toContain('is-disabled');
        fireEvent.click(within(card).getByText(llmLabels.useCustom));
        expect(screen.getByTestId('bot-llm-mode-custom')).toHaveProperty('checked', false);
    });

    it('expands the four role rows under 自定义 and leaves the grounder unused', () => {
        renderDialog();
        chooseCustom();
        expect(screen.getByTestId('bot-role-foreground')).toBeTruthy();
        expect(screen.getByTestId('bot-role-background')).toBeTruthy();
        expect(screen.getByTestId('bot-role-computer_use')).toBeTruthy();
        expect(screen.getByTestId('bot-role-grounder')).toBeTruthy();
        expect(screen.queryByRole('checkbox', { name: '前台跟随 Hub' })).toBeNull();
        expect(screen.queryByRole('checkbox', { name: '后台跟随 Hub' })).toBeNull();
        expect(screen.queryByRole('checkbox', { name: '电脑操作跟随 Hub' })).toBeNull();
        expect(screen.getByRole('checkbox', { name: '不使用定位模型' })).toHaveProperty('checked', true);
        const label = screen.getByTestId('bot-role-foreground').querySelector('.bot-role-assignments__label') as HTMLElement;
        expect(label.querySelector('p')).toBeNull();
        expect(within(label).getByText('前台交互')).toBeTruthy();
        expect(within(label).getByText('规划与对话')).toBeTruthy();
    });

    it('saves the four roles from the dialog footer and does not write local assistant profiles', () => {
        const { onSubmit } = renderDialog();
        chooseCustom();
        fireEvent.click(screen.getByTestId('bot-role-grounder-unused'));
        fireEvent.click(screen.getByTestId('bot-llm-save'));
        expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
            mode: 'custom',
            name: 'DeepSeek',
            model: 'deepseek-chat',
            roles: expect.objectContaining({
                foreground: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat', key: 'sk-ds' }),
                background: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat' }),
                computer_use: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat' }),
                grounder: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat' }),
            }),
        }));
        expect(saveProfiles).not.toHaveBeenCalled();
    });

    it('does not submit when Enter is pressed in a local stage row', () => {
        const { onSubmit } = renderDialog({ localDesktop: true });
        fireEvent.keyDown(screen.getByTestId('bot-local-role-foreground-provider'), { key: 'Enter' });
        expect(onSubmit).not.toHaveBeenCalled();
    });

    it('does not submit when Enter is pressed in a role row', () => {
        const { onSubmit } = renderDialog({ initialMode: 'custom', initialName: 'DeepSeek', initialModel: 'deepseek-chat' });
        fireEvent.keyDown(screen.getByTestId('bot-role-foreground-provider'), { key: 'Enter' });
        expect(onSubmit).not.toHaveBeenCalled();
    });

    it('reports the add-provider button on the section title row', () => {
        const onAddProvider = vi.fn();
        renderDialog({ onAddProvider });
        const button = screen.getByTestId('bot-llm-add-provider');
        expect(button.closest('.bot-llm-dialog__section')?.textContent).toContain(llmLabels.title);
        fireEvent.click(button);
        expect(onAddProvider).toHaveBeenCalledTimes(1);
    });

    // The test button probes the selected provider+model through the backend
    // (which refreshes a managed OAuth login first) without saving anything.
    it('tests the selected role model and reports success', async () => {
        renderDialog({ initialMode: 'custom', initialName: 'DeepSeek', initialModel: 'deepseek-chat' });
        const button = screen.getByTestId('bot-role-foreground-test') as HTMLButtonElement;
        fireEvent.click(button);
        expect(button.textContent).toBe(llmLabels.testing);
        expect(await screen.findByTestId('bot-role-foreground-test-result')).toHaveProperty('textContent', llmLabels.testOk);
        expect(probeProviderModel).toHaveBeenCalledWith('DeepSeek', 'deepseek-chat');
    });

    it('reports a failed probe with the backend reason', async () => {
        probeProviderModel.mockRejectedValueOnce(new Error('401 invalid key'));
        renderDialog({ initialMode: 'custom', initialName: 'DeepSeek', initialModel: 'deepseek-chat' });
        fireEvent.click(screen.getByTestId('bot-role-foreground-test'));
        const result = await screen.findByTestId('bot-role-foreground-test-result');
        expect(result.getAttribute('data-state')).toBe('error');
        expect(result.textContent).toContain('401');
    });

    it('offers no test on official rows', () => {
        renderDialog({ localDesktop: true });
        expect(screen.queryByTestId('bot-local-role-foreground-test')).toBeNull();
        expect(screen.queryByTestId('bot-local-role-foreground-test-result')).toBeNull();
    });
});

describe('Bot network settings dialog', () => {
    function renderDialog(state: DesktopProxyModeState, overrides: Partial<Parameters<typeof BotNetworkSettingsDialog>[0]> = {}) {
        const onSubmit = vi.fn();
        render(
            <BotNetworkSettingsDialog
                labels={networkLabels}
                state={state}
                notice=""
                saving={false}
                tabs={<BotSettingsTabs active="network" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={() => {}} />}
                onClose={() => {}}
                onSubmit={onSubmit}
                {...overrides}
            />,
        );
        return onSubmit;
    }

    it('normalizes what the hub stores into the three known modes', () => {
        expect(normalizeDesktopProxyMode('always')).toBe('proxy');
        expect(normalizeDesktopProxyMode('direct')).toBe('direct');
        expect(normalizeDesktopProxyMode('smart')).toBe('smart');
        expect(normalizeDesktopProxyMode('')).toBe('smart');
        expect(normalizeDesktopProxyMode(null)).toBe('smart');
    });

    it('selects a mode by clicking its card and saves it', () => {
        const onSubmit = renderDialog(unlockedState);
        const direct = screen.getByTestId('bot-network-mode-direct').closest('.bot-llm-dialog__option') as HTMLElement;
        expect(direct.className).not.toContain('is-selected');
        fireEvent.click(within(direct).getByText('直连'));
        expect(direct.className).toContain('is-selected');
        fireEvent.click(screen.getByTestId('bot-network-save'));
        expect(onSubmit).toHaveBeenCalledWith('direct', '');
    });

    it('leaves the cards alone when a tenant lock is in force', () => {
        const onSubmit = renderDialog({ mode: 'direct', locked: true });
        const proxy = screen.getByTestId('bot-network-mode-proxy').closest('.bot-llm-dialog__option') as HTMLElement;
        expect(proxy.className).toContain('is-disabled');
        fireEvent.click(within(proxy).getByText('海外代理'));
        expect(screen.getByTestId('bot-network-mode-proxy')).toHaveProperty('checked', false);
        expect(screen.getByTestId('bot-network-save')).toHaveProperty('disabled', true);
        expect(onSubmit).not.toHaveBeenCalled();
    });

    // An intranet desktop is a desktopd the person installed: its traffic
    // leaves from that machine, so the route is still theirs to pick.
    it('keeps the choices on an intranet desktop and says where the traffic leaves', () => {
        renderDialog({ mode: 'direct', intranet: true, locked: false });
        expect(screen.getByTestId('bot-network-mode-proxy')).toBeTruthy();
        expect(screen.getByTestId('bot-network-mode-smart')).toBeTruthy();
        expect(screen.getByTestId('bot-network-intranet').textContent).toBe(networkLabels.intranetHint);
        expect(screen.queryByTestId('bot-network-locked')).toBeNull();
    });

    // A lock is a fact about the account, not a failure: it reads as a note.
    it('states the lock as a note instead of an error', () => {
        renderDialog({ mode: 'direct', locked: true });
        const locked = screen.getByTestId('bot-network-locked');
        expect(locked.className).toContain('bot-llm-dialog__note');
        expect(locked.className).not.toContain('bot-llm-dialog__notice');
    });

    it('picks the relay route and carries no proxy address with it', () => {
        const onSubmit = renderDialog(unlockedState);
        const relay = screen.getByTestId('bot-network-mode-relay').closest('.bot-llm-dialog__option') as HTMLElement;
        fireEvent.click(within(relay).getByText('经当前桌面出网'));
        expect(relay.className).toContain('is-selected');
        fireEvent.click(screen.getByTestId('bot-network-save'));
        expect(onSubmit).toHaveBeenCalledWith('relay', '');
    });

    // The custom route needs a proxy server, and the address is checked
    // before anything is saved.
    it('asks for the proxy server of the custom route and checks it before saving', () => {
        const onSubmit = renderDialog(unlockedState);
        expect(screen.queryByTestId('bot-network-proxy-url')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-network-mode-custom'));
        expect(screen.getByTestId('bot-network-proxy-url')).toBeTruthy();
        fireEvent.change(screen.getByTestId('bot-network-proxy-url'), { target: { value: 'http://proxy.local' } });
        expect(screen.getByTestId('bot-network-proxy-error').textContent).toBe(networkLabels.proxyUrlPort);
        fireEvent.click(screen.getByTestId('bot-network-save'));
        expect(onSubmit).not.toHaveBeenCalled();
        fireEvent.change(screen.getByTestId('bot-network-proxy-url'), { target: { value: 'http://user:pass@proxy.local:8080' } });
        expect(screen.queryByTestId('bot-network-proxy-error')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-network-save'));
        expect(onSubmit).toHaveBeenCalledWith('custom', 'http://user:pass@proxy.local:8080');
    });

    // The per-MBot section: this bot's own route, in its own dialog (variant
    // "bot"), opened from the bot's row menu — never inside the shared
    // account settings.
    function renderBotDialog(bot: BotNetworkState, overrides: { botName?: string } = {}) {
        const onSubmit = vi.fn();
        const onSubmitBot = vi.fn();
        render(
            <BotNetworkSettingsDialog
                labels={networkLabels}
                state={unlockedState}
                notice=""
                saving={false}
                variant="bot"
                botName={overrides.botName}
                botState={bot}
                onClose={() => {}}
                onSubmit={onSubmit}
                onSubmitBot={onSubmitBot}
            />,
        );
        return { onSubmit, onSubmitBot };
    }

    // The shared settings surface is account-wide only: even if bot props
    // are handed to it, no per-MBot section may appear there. The account
    // route list carries the 默认方式 chip — it is what MBots follow.
    it('keeps the per-MBot section out of the account settings', () => {
        render(
            <BotNetworkSettingsDialog
                labels={networkLabels}
                state={unlockedState}
                notice=""
                saving={false}
                botName="小圆"
                botState={{ route: 'direct', account_route: 'smart', effective_route: 'smart', locked: false }}
                tabs={<BotSettingsTabs active="network" labels={{ model: '模型', network: '网络', computer: '电脑' }} onSelect={() => {}} />}
                onClose={() => {}}
                onSubmit={() => {}}
            />,
        );
        expect(screen.getByTestId('bot-network-current')).toBeTruthy();
        expect(screen.getByText('默认方式')).toBeTruthy();
        expect(screen.queryByTestId('bot-network-bot-current')).toBeNull();
        expect(screen.queryByTestId('bot-network-bot-mode-direct')).toBeNull();
        expect(screen.queryByText('MBot「小圆」')).toBeNull();
    });

    // 「本 MBot」 cannot say WHICH bot is being configured: the section
    // title carries the bot's name when the workspace knows it, and falls
    // back to the generic title when it does not.
    it('names the bot in the per-MBot section title', () => {
        renderBotDialog({ route: 'default', account_route: 'smart', effective_route: 'smart', locked: false }, { botName: '小圆' });
        expect(screen.getByText('MBot「小圆」')).toBeTruthy();
        expect(screen.queryByText('本 MBot')).toBeNull();
    });

    it('keeps the generic per-MBot title when no name is known', () => {
        renderBotDialog({ route: 'default', account_route: 'smart', effective_route: 'smart', locked: false });
        expect(screen.getByText('本 MBot')).toBeTruthy();
    });

    it('shows the account route an MBot follows the account default to', () => {
        renderBotDialog({ route: 'default', account_route: 'smart', effective_route: 'smart', locked: false });
        expect(screen.getByTestId('bot-network-bot-mode-default')).toHaveProperty('checked', true);
        expect(screen.getByTestId('bot-network-bot-current').textContent).toBe('当前生效：智能');
        expect(screen.getByTestId('bot-network-bot-account').textContent).toBe('走全局设置，全局当前是智能。');
    });

    it('saves the route picked for this MBot', () => {
        const { onSubmitBot } = renderBotDialog({ route: 'default', account_route: 'smart', effective_route: 'smart', locked: false });
        const direct = screen.getByTestId('bot-network-bot-mode-direct').closest('.bot-llm-dialog__option') as HTMLElement;
        fireEvent.click(within(direct).getByText('直连'));
        expect(direct.className).toContain('is-selected');
        fireEvent.click(screen.getByTestId('bot-network-bot-save'));
        expect(onSubmitBot).toHaveBeenCalledWith('direct', '');
    });

    it('keeps the account route out of the per-MBot save', () => {
        const { onSubmit, onSubmitBot } = renderBotDialog({ route: 'default', account_route: 'smart', effective_route: 'smart', locked: false });
        const direct = screen.getByTestId('bot-network-bot-mode-direct').closest('.bot-llm-dialog__option') as HTMLElement;
        fireEvent.click(within(direct).getByText('直连'));
        fireEvent.click(screen.getByTestId('bot-network-bot-save'));
        expect(onSubmitBot).toHaveBeenCalledWith('direct', '');
        expect(onSubmit).not.toHaveBeenCalled();
    });

    it('shows the route in effect while the account chose another one', () => {
        // The account chose the relay route, but the person's machine is not
        // running: the route in effect is the fallback below it.
        renderDialog({ mode: 'smart', route: 'relay', user_route: 'relay', locked: false });
        expect(screen.getByTestId('bot-network-current').textContent).toBe('当前：智能');
    });

    it('shows a bot that follows the account default as such', () => {
        // The hub sends an empty route for a bot that follows the account.
        renderBotDialog({ route: '', account_route: 'smart', effective_route: 'smart', locked: false });
        expect(screen.getByTestId('bot-network-bot-mode-default')).toHaveProperty('checked', true);
    });

    it('says that a route of its own is not applied when the host could not give one', () => {
        // The bot leaves the machine with the account: the desktop host
        // could not give it a way out of its own.
        renderBotDialog({ route: 'direct', account_route: 'smart', effective_route: 'smart', locked: false, applied: false, reason: 'shared_container' });
        expect(screen.getByTestId('bot-network-bot-not-applied').textContent).toBe(networkLabels.botNotApplied);
    });

    it('does not warn about a bot that follows the account', () => {
        renderBotDialog({ route: 'default', account_route: 'smart', effective_route: 'smart', locked: false, applied: true });
        expect(screen.queryByTestId('bot-network-bot-not-applied')).toBeNull();
    });

    it('does not offer a route to a bot that drives the account desktop', () => {
        renderBotDialog({ route: '', account_route: 'smart', effective_route: 'smart', locked: false, shared_desktop: true });
        expect(screen.getByTestId('bot-network-bot-shared')).toBeTruthy();
        expect(screen.queryByTestId('bot-network-bot-save')).toBeNull();
    });

    it('keeps the proxy server the account typed while another route is in effect', () => {
        renderDialog({ mode: 'smart', route: 'custom', user_route: 'custom', proxy_url: 'http://p.example:8080', locked: false });
        expect((screen.getByTestId('bot-network-proxy-url') as HTMLInputElement).value).toBe('http://p.example:8080');
    });
});

// Both halves of the dialog are modals, so keyboard focus has to stay inside
// one and come back to the page when it closes. Neither dialog had this before.
describe('bot settings dialog focus', () => {
    function renderNetwork(onClose = vi.fn()) {
        render(
            <BotNetworkSettingsDialog
                labels={networkLabels}
                state={unlockedState}
                notice=""
                saving={false}
                onClose={onClose}
                onSubmit={() => {}}
            />,
        );
        return { dialog: screen.getByTestId('bot-network-dialog'), onClose };
    }

    it('moves focus into the dialog when it opens and restores it on unmount', () => {
        const opener = document.createElement('button');
        document.body.appendChild(opener);
        opener.focus();

        const { unmount } = render(
            <BotNetworkSettingsDialog
                labels={networkLabels}
                state={unlockedState}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={() => {}}
            />,
        );
        expect(document.activeElement).toBe(screen.getByTestId('bot-network-dialog'));

        unmount();
        expect(document.activeElement).toBe(opener);
        opener.remove();
    });

    it('wraps Tab and Shift+Tab inside the dialog', () => {
        const { dialog } = renderNetwork();
        const items = Array.from(dialog.querySelectorAll<HTMLElement>('button:not([disabled]), input:not([disabled]), select:not([disabled])'));
        const first = items[0];
        const last = items[items.length - 1];

        last.focus();
        fireEvent.keyDown(last, { key: 'Tab' });
        expect(document.activeElement).toBe(first);

        first.focus();
        fireEvent.keyDown(first, { key: 'Tab', shiftKey: true });
        expect(document.activeElement).toBe(last);
    });

    it('pulls focus back when something outside the dialog takes it', () => {
        const outside = document.createElement('button');
        document.body.appendChild(outside);
        const { dialog } = renderNetwork();
        outside.focus();
        expect(document.activeElement).toBe(dialog);
        outside.remove();
    });

    it('closes on Escape', () => {
        const { dialog, onClose } = renderNetwork();
        fireEvent.keyDown(dialog, { key: 'Escape' });
        expect(onClose).toHaveBeenCalled();
    });

    it('does not close on Escape while saving', () => {
        const onClose = vi.fn();
        render(
            <BotNetworkSettingsDialog
                labels={networkLabels}
                state={unlockedState}
                notice=""
                saving
                onClose={onClose}
                onSubmit={() => {}}
            />,
        );
        fireEvent.keyDown(screen.getByTestId('bot-network-dialog'), { key: 'Escape' });
        expect(onClose).not.toHaveBeenCalled();
    });
});

// The dialog used to render without most of its own styles: one rule was left
// unclosed, so the parser swallowed everything after it. Keep the braces honest
// and the pieces the screenshot showed missing in place.
describe('bot settings dialog stylesheet', () => {
    const css = readWorkspaceCss();
    // Rule bodies are matched by regex, so strip comments first: several of the
    // rules carry Chinese comments that mention the very properties under test.
    const stripped = css.replace(/\/\*[\s\S]*?\*\//g, '');
    const bodyOf = (selector: string) =>
        stripped.match(new RegExp(`${selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*\\{([^}]*)\\}`))?.[1] ?? '';

    it('has balanced braces', () => {
        const open = (css.match(/\{/g) || []).length;
        const close = (css.match(/\}/g) || []).length;
        expect(open).toBe(close);
    });

    it('styles the tab strip and the selected tab', () => {
        expect(css).toMatch(/\.bot-settings-tabs\s*\{[^}]*display:\s*flex/);
        expect(css).toMatch(/\.bot-settings-tabs__tab\.is-active\s*\{[^}]*background:/);
    });

    // 七个页签在 560px 弹窗里放不下时必须整枚折到第二行，而不是落进藏了
    // 滚动条的横向滚动——之前末尾的「语音」就是这样被无声裁掉的，要点开
    // 720px 的「MCP 与技能」弹窗才看得见。折行的永远是整枚页签；页签文字
    // 本身保持单行，槽内断行只能发生在页签之间。
    it('wraps overflowing tabs to a second row instead of clipping them', () => {
        expect(bodyOf('.bot-settings-tabs')).toMatch(/flex-wrap:\s*wrap/);
        expect(bodyOf('.bot-settings-tabs__tab')).toMatch(/white-space:\s*nowrap/);
    });

    it('styles the option cards, their selected state and the field group', () => {
        expect(css).toMatch(/\.bot-llm-dialog__option\.is-selected\s*\{[^}]*border-color:/);
        expect(css).toMatch(/\.bot-llm-dialog__option\s*\{[^}]*cursor:\s*pointer/);
        expect(css).toMatch(/\.bot-llm-dialog__fields\s*\{/);
        expect(css).toMatch(/\.form-input\.bot-llm-dialog__select\s*\{/);
    });

    it('keeps the header and the tab strip on one bordered block', () => {
        expect(css).toMatch(/\.bot-llm-dialog__head\s*\{[^}]*border-bottom:/);
        expect(css).toMatch(/\.bot-llm-dialog \.custom-dialog__header\s*\{[^}]*border-bottom:\s*none/);
    });

    // App.css pins .form-input's border and background with !important as the
    // global form baseline. Declaring either here would be dead code that reads
    // like it works — it silently lost to that rule before.
    it('does not declare form properties the global baseline pins', () => {
        const body = bodyOf('.form-input.bot-llm-dialog__select');
        expect(body).not.toMatch(/^\s*border\s*:/m);
        expect(body).not.toMatch(/^\s*border-color\s*:/m);
        expect(body).not.toMatch(/^\s*background(-color)?\s*:/m);
    });

    // The dialog container takes focus on open, so the global :focus-visible
    // ring drew a blue border around the whole window. Keyboard focus belongs
    // on the controls inside, not on the frame.
    it('does not paint a focus ring around the dialog frame', () => {
        expect(bodyOf('.modal-content.custom-dialog.bot-llm-dialog')).toMatch(/^\s*outline:\s*none\s*;/m);
    });

    it('keeps role labels on one line and ellipsizes a long hint', () => {
        expect(bodyOf('.bot-role-assignments__label')).toMatch(/white-space:\s*nowrap/);
        expect(bodyOf('.bot-role-assignments__hint')).toMatch(/text-overflow:\s*ellipsis/);
    });

    it('pins the tabbed settings dialog to a fixed width and height so tab switches do not jump', () => {
        const fixed = bodyOf('.modal-content.custom-dialog.bot-llm-dialog:has(.bot-settings-tabs)');
        expect(fixed).toMatch(/width:\s*min\(1140px/);
        expect(fixed).toMatch(/height:\s*min\(740px/);
        expect(bodyOf('.bot-llm-dialog .custom-dialog__body')).toMatch(/overflow-y:\s*auto/);
        expect(bodyOf('.bot-llm-dialog .custom-dialog__body')).toMatch(/min-height:\s*0/);
    });
});

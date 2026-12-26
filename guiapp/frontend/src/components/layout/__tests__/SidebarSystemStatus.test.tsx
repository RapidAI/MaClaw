// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { isLansengerChannelEnabled, SidebarSystemStatus } from '../SidebarSystemStatus';
import { publishSharedUnreadCount } from '../../ai/useNotifications';
import { CreateMobileAuthDesktopQRSession, LoadConfigForUI, PatchConfigFields } from '../../../../wailsjs/go/main/App';
import type { SidebarHubCredits } from '../../../types/appShell';
import { EMPTY_SIDEBAR_USAGE, resetSidebarUsageForTests, setSidebarCredits, setSidebarUsage } from '../../../utils/sidebarUsageStore';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    CreateMobileAuthDesktopQRSession: vi.fn().mockResolvedValue({ status: 'ok', session_id: 'qr-1', expires_at: '2030-01-01T00:00:00Z', qr_payload: 'maclaw://mobile-auth/test' }),
    LoadConfigForUI: vi.fn().mockResolvedValue({}),
    PatchConfigFields: vi.fn().mockResolvedValue({}),
}));

const baseCredits: SidebarHubCredits = {
    authorized: true,
    total: 100,
    used: 10,
    remaining: 90,
    available: 90,
    showPeriodAvailable: false,
    tokensPerCredit: 0,
    expiresAt: '2026-05-06T00:00:00Z',
    unlimited: false,
    status: '',
    retryAfterSeconds: 0,
    retryAfterAt: '',
};

function renderStatus(credits: SidebarHubCredits, options: {
    showHubCreditAction?: boolean;
    isHubService?: boolean;
    onOpenBackgroundTasks?: () => void;
    workbenchTaskCounts?: { background: number; scheduled: number; passthrough: number };
    botTaskCount?: number;
    qqBotStatus?: string;
    telegramStatus?: string;
    weixinStatus?: string;
    lansengerStatus?: string;
    messengerStatus?: string;
    qqBotEnabled?: boolean;
    telegramEnabled?: boolean;
    weixinEnabled?: boolean;
    lansengerEnabled?: boolean;
    messengerEnabled?: boolean;
    showLansenger?: boolean;
    openIMSettingsPage?: () => void;
    showPinnedBanner?: boolean;
} = {}) {
    const openServiceRedeemPage = vi.fn();
    const openHubCreditsPage = vi.fn();
    const openLLMSettingsPage = vi.fn();
    const openHubCardStorePage = vi.fn();
    const openIMSettingsPage = options.openIMSettingsPage ?? vi.fn();
    const rendered = render(
        <SidebarSystemStatus
            lang="zh-Hans"
            maclawLLMOnline={false}
            showLansenger={options.showLansenger}
            remoteActivationStatus={{ activated: false }}
            qqBotStatus={options.qqBotStatus ?? ''}
            telegramStatus={options.telegramStatus ?? ''}
            weixinStatus={options.weixinStatus ?? ''}
            lansengerStatus={options.lansengerStatus ?? ''}
            messengerStatus={options.messengerStatus ?? ''}
            qqBotEnabled={options.qqBotEnabled}
            telegramEnabled={options.telegramEnabled}
            weixinEnabled={options.weixinEnabled}
            lansengerEnabled={options.lansengerEnabled}
            messengerEnabled={options.messengerEnabled}
            backgroundTaskCount={3}
            workbenchTaskCounts={options.workbenchTaskCounts ?? { background: 3, scheduled: 1, passthrough: 4 }}
            botTaskCount={options.botTaskCount}
            onOpenBackgroundTasks={options.onOpenBackgroundTasks}
            sidebarCurrentProviderTokenUsage={{ provider: options.isHubService === false ? '\u79c1\u6709\u670d\u52a1\u5546' : 'MaClaw\u5b98\u65b9', isHubService: options.isHubService ?? true, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
            sidebarHubCredits={credits}
            formatSidebarTokens={(value) => String(value)}
            formatSidebarHubExpiry={() => '05/06/26'}
            formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
            formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
            formatSidebarCredit={(value) => String(value)}
            unlimitedHubCreditText="\u65e0\u9650"
            noHubAuthorizationText="\u65e0"
            showHubCreditAction={options.showHubCreditAction ?? false}
            openHubCreditsPage={openHubCreditsPage}
            openServiceRedeemPage={openServiceRedeemPage}
            openLLMSettingsPage={openLLMSettingsPage}
            openIMSettingsPage={openIMSettingsPage}
            openHubCardStorePage={openHubCardStorePage}
            showPinnedBanner={options.showPinnedBanner}
        />,
    );
    return { ...rendered, openServiceRedeemPage, openHubCreditsPage, openLLMSettingsPage, openHubCardStorePage, openIMSettingsPage };
}

describe('SidebarSystemStatus Hub credits', () => {
    it('shows the image-input SVG before a provider whose active model supports vision', () => {
        render(
            <SidebarSystemStatus
                lang="en" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Vision Provider', isHubService: false, supportsVision: true, input: 0, output: 0, total: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="Unlimited" noHubAuthorizationText="None" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
            />,
        );

        const provider = screen.getByRole('button', { name: 'Vision Provider' });
        expect(provider.querySelector('.sidebar-system-status__provider-vision-icon')).toBeTruthy();
        expect(provider.textContent).toBe('Vision Provider');
        expect(provider.title).toContain('Supports image input');
    });

    it('omits the image-input SVG for a text-only provider', () => {
        renderStatus(baseCredits, { isHubService: false });

        expect(document.querySelector('.sidebar-system-status__provider-vision-icon')).toBeNull();
    });

    it('hides card balance and plan limits for a non-official provider', () => {
        renderStatus({
            ...baseCredits,
            newUserLimitCards: [{ serviceGroupID: 'g1', fiveHourLimit: 1000, fiveHourUsed: 100, fiveHourRolling: false, fiveHourResetAt: '', dailyLimit: 2500, dailyUsed: 3, dailyResetAt: '', permanent: false, expiresAt: '', status: '', retryAfterSeconds: 0, retryAfterAt: '' }],
        }, { isHubService: false });

        expect(screen.queryByText('点卡余额')).toBeNull();
        expect(screen.queryByText('套餐额度')).toBeNull();
    });

    it('shows card balance and plan limits for the official provider', () => {
        renderStatus({
            ...baseCredits,
            newUserLimitCards: [{ serviceGroupID: 'g1', fiveHourLimit: 1000, fiveHourUsed: 100, fiveHourRolling: false, fiveHourResetAt: '', dailyLimit: 2500, dailyUsed: 3, dailyResetAt: '', permanent: false, expiresAt: '', status: '', retryAfterSeconds: 0, retryAfterAt: '' }],
        });

        expect(screen.queryByText('点卡余额')).not.toBeNull();
        expect(screen.queryByText('套餐额度')).not.toBeNull();
    });

    it('subtracts in-flight held credits from the visible plan limit remaining', () => {
        renderStatus({
            ...baseCredits,
            newUserLimitCards: [{ serviceGroupID: 'g1', fiveHourLimit: 1000, fiveHourUsed: 0, heldCredits: 990, fiveHourRolling: false, fiveHourResetAt: '', dailyLimit: 2000, dailyUsed: 3, dailyResetAt: '', permanent: false, expiresAt: '', status: '', retryAfterSeconds: 0, retryAfterAt: '' }],
        });

        const limits = screen.getByText('套餐额度').parentElement;
        expect(limits?.textContent).toContain('5小时限额 10/1000');
        expect(limits?.textContent).not.toContain('冻结');
        expect(limits?.textContent).toContain('今日限额 1007/2000');
    });

    it('stacks short Mongolian labels beside the numbers in the status card', () => {
        const openServiceRedeemPage = vi.fn();
        render(
            <SidebarSystemStatus
                lang="mn"
                maclawLLMOnline={false}
                remoteActivationStatus={{ activated: false }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                backgroundTaskCount={0}
                workbenchTaskCounts={{ background: 0, scheduled: 0, passthrough: 0 }}
                botTaskCount={2}
                onOpenBackgroundTasks={vi.fn()}
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw\u5b98\u65b9', isHubService: true, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={{
                    ...baseCredits,
                    newUserLimitCards: [{ serviceGroupID: 'g1', fiveHourLimit: 500, fiveHourUsed: 6, fiveHourRolling: true, fiveHourResetAt: '', dailyLimit: 1000, dailyUsed: 6, dailyResetAt: '', permanent: false, expiresAt: '', status: '', retryAfterSeconds: 0, retryAfterAt: '' }],
                }}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => ''}
                formatSidebarHubTotalCredits={() => ''}
                formatSidebarHubUsedCredits={() => ''}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText=""
                noHubAuthorizationText=""
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                openServiceRedeemPage={openServiceRedeemPage}
            />,
        );

        const limits = screen.getByRole('button', { name: /Багцын хязгаар/ });
        expect(limits.textContent).toContain('5ц');
        expect(limits.textContent).toContain('494/500');
        expect(limits.textContent).toContain('Өдөр');
        expect(limits.textContent).toContain('994/1000');
        expect(limits.textContent).not.toContain('5 цагийн хязгаар');
        expect(limits.textContent).not.toContain('Daily limit');
        expect(limits.getAttribute('title')).toContain('Сүүлийн 5 цаг 494/500');
        expect(limits.getAttribute('title')).toContain('Өдрийн хязгаар 994/1000');
        expect(limits.getAttribute('title')).toContain('Үйлчилгээ нээх');
        expect(limits.getAttribute('title')).not.toContain('Click to open');
        expect(limits.querySelectorAll('.mc-workbench-status-card__mn-line')).toHaveLength(2);
        fireEvent.click(limits);
        expect(openServiceRedeemPage).toHaveBeenCalledTimes(1);

        const jobs = screen.getByTestId('workbench-task-counts');
        const jobCounts = Array.from(jobs.querySelectorAll('.mc-workbench-status-card__mn-jobs > span')).map((node) => node.textContent);
        expect(jobCounts).toEqual(['Арын 0', 'Хуваарь 0', 'Дамжуулалт 0', 'Bot 2']);
        expect(jobs.textContent).toContain('Даалгавар');
        expect(jobs.textContent).not.toContain('Background');
        expect(jobs.textContent).not.toContain('Арын даалгавар');
        expect(jobs.querySelector('.mc-workbench-status-card__mn-jobs')).toBeTruthy();
        expect(jobs.getAttribute('title')).toBe('Арын даалгавар: Арын 0, Хуваарьт 0, Дамжуулалт 0, Bot 2');
        expect(jobs.getAttribute('aria-label')).toBe('Арын даалгавар: Арын 0, Хуваарьт 0, Дамжуулалт 0, Bot 2. Даалгаврын хяналт нээх');

        const tokens = screen.getByTestId('workbench-token-period');
        expect(tokens.textContent).toContain('Нийт token');
        fireEvent.click(tokens);
        expect(tokens.textContent).toContain('Өнөөдөр');
        expect(tokens.textContent).not.toContain("Today's tokens");
        fireEvent.click(tokens);
        expect(tokens.textContent).toContain('Долоо хоног');
        expect(tokens.textContent).not.toContain("This week's tokens");
        fireEvent.click(tokens);
        expect(tokens.textContent).toContain('Энэ сар');
        expect(tokens.textContent).not.toContain("This month's tokens");
    });

    it('keeps the Mongolian quota name ahead of a service group id', () => {
        render(
            <SidebarSystemStatus
                lang="mn"
                maclawLLMOnline={false}
                remoteActivationStatus={{ activated: false }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw\u5b98\u65b9', isHubService: true, input: 0, output: 0, total: 0 }}
                sidebarHubCredits={{
                    ...baseCredits,
                    newUserLimitCards: [
                        { serviceGroupID: 'alpha', fiveHourLimit: 10, fiveHourUsed: 0, fiveHourRolling: false, fiveHourResetAt: '', dailyLimit: 0, dailyUsed: 0, dailyResetAt: '', permanent: true, expiresAt: '', status: 'active', retryAfterSeconds: 0, retryAfterAt: '' },
                        { serviceGroupID: 'beta', fiveHourLimit: 20, fiveHourUsed: 0, fiveHourRolling: false, fiveHourResetAt: '', dailyLimit: 0, dailyUsed: 0, dailyResetAt: '', permanent: true, expiresAt: '', status: 'active', retryAfterSeconds: 0, retryAfterAt: '' },
                    ],
                }}
                formatSidebarTokens={String}
                formatSidebarHubExpiry={() => ''}
                formatSidebarHubTotalCredits={() => ''}
                formatSidebarHubUsedCredits={() => ''}
                formatSidebarCredit={String}
                unlimitedHubCreditText=""
                noHubAuthorizationText=""
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        const labels = Array.from(document.querySelectorAll('.mc-workbench-status-card__mn-line > span')).map((node) => node.textContent);
        expect(labels).toEqual(['5ц alpha', '5ц beta']);
    });

    it('opens the service redeem page when the plan limits row is clicked', () => {
        const { openServiceRedeemPage } = renderStatus({
            ...baseCredits,
            newUserLimitCards: [{ serviceGroupID: 'g1', fiveHourLimit: 1000, fiveHourUsed: 100, fiveHourRolling: false, fiveHourResetAt: '', dailyLimit: 2500, dailyUsed: 3, dailyResetAt: '', permanent: false, expiresAt: '', status: '', retryAfterSeconds: 0, retryAfterAt: '' }],
        });

        fireEvent.click(screen.getByText('套餐额度'));
        expect(openServiceRedeemPage).toHaveBeenCalledTimes(1);
    });

    it('does not infer image input from an unknown capability value', () => {
        render(
            <SidebarSystemStatus
                lang="en" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Unverified Provider', isHubService: false, input: 0, output: 0, total: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="Unlimited" noHubAuthorizationText="None" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
            />,
        );

        expect(document.querySelector('.sidebar-system-status__provider-vision-icon')).toBeNull();
    });

    it('always shows assistant and coding effective-profile summaries together', () => {
        render(
            <SidebarSystemStatus
                lang="en" maclawLLMOnline={true} remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Assistant Provider', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="Unlimited" noHubAuthorizationText="None" showHubCreditAction={false} openHubCreditsPage={vi.fn()}
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Assistant Provider', model: 'assistant-model', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'Assistant Provider', model: 'assistant-model', inherit_assistant: true, health: 'configured' },
                }}
                activeProfile="coding"
            />,
        );
        const block = screen.getByTestId('sidebar-llm-profile-statuses');
        expect(block.textContent).toContain('Assistant Provider · assistant-model');
        expect(block.textContent).toContain('Follows chat');
        expect(screen.getByText('Follows chat').textContent).toBe('Follows chat');
        expect(screen.queryByTestId('sidebar-llm-active-profile')).toBeNull();
        const codingProfile = screen.getByRole('button', { name: /Coding: Follows chat.*Assistant Provider.*assistant-model.*current/ });
        expect(codingProfile.getAttribute('title')).toContain('Follows chat · Assistant Provider · assistant-model');
    });

    it('shows a capability fee on the hub profile only', () => {
        render(
            <SidebarSystemStatus
                lang="en" maclawLLMOnline={true} remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Hub', isHubService: true, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="Unlimited" noHubAuthorizationText="None" showHubCreditAction={false} openHubCreditsPage={vi.fn()}
                availableProviders={[
                    { id: 'hub', name: 'Hub', url: 'https://hub.example', isHubService: true, model: 'official-high' },
                    { id: 'local', name: 'Local', url: 'https://local.example', isHubService: false, model: 'auto' },
                ]}
                modelMultipliers={{ 'official-high': 3 }}
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Hub', model: 'official-high', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'Local', model: 'auto', health: 'configured' },
                }}
            />,
        );
        const block = screen.getByTestId('sidebar-llm-profile-statuses');
        expect(block.textContent).toContain('Hub · high ×3');
        expect(block.textContent).toContain('Local · auto');
        expect(block.textContent).not.toContain('auto ×');
    });

    it('shows the assistant route on a profile-less task instead of a leftover provider name', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Legacy Provider', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
                activeProfile="none"
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Custom1', model: 'deepseek-v4.1-flash', health: 'configured' },
                    coding: { profile: 'coding', provider_name: '智谱编程', model: 'glm-5.3-flash', health: 'configured' },
                }}
            />,
        );
        const modelButton = screen.getByRole('button', { name: '打开大模型设置' });
        expect(modelButton.textContent).toContain('Custom1：deepseek-v4.1-flash');
        expect(modelButton.querySelector('.mc-workbench-status-card__model-provider')?.textContent).toContain('Custom1');
        expect(modelButton.querySelector('.mc-workbench-status-card__model-id')?.textContent).toBe('deepseek-v4.1-flash');
        expect(modelButton.getAttribute('title')).toContain('Custom1：deepseek-v4.1-flash');
    });

    it('names the foreground hub role on the status card instead of the assistant picker', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'WorkBuddy 国际版', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
                activeProfile="none"
                currentModel="deepseek-v4.1-flash"
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'WorkBuddy 国际版', model: 'deepseek-v4.1-flash', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'WorkBuddy 国际版', model: 'deepseek-v4.1-flash', health: 'configured' },
                    foreground: { provider_name: 'MaClaw官方', model: 'auto' },
                }}
            />,
        );
        const modelButton = screen.getByRole('button', { name: '打开大模型设置' });
        expect(modelButton.textContent).toContain('MaClaw官方');
        expect(modelButton.textContent).toContain('auto');
        expect(modelButton.textContent).not.toContain('WorkBuddy');
        expect(modelButton.textContent).not.toContain('deepseek-v4.1-flash');
    });

    it('keeps the quick-picker model when the foreground role matches the assistant assignment', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Custom1', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
                activeProfile="none"
                currentModel="deepseek-v4.1-flash"
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Custom1', model: 'old-model', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'Custom1', model: 'old-model', health: 'configured' },
                    foreground: { provider_name: 'Custom1', model: 'old-model' },
                }}
            />,
        );
        const modelButton = screen.getByRole('button', { name: '打开大模型设置' });
        expect(modelButton.textContent).toContain('Custom1：deepseek-v4.1-flash');
        expect(modelButton.textContent).not.toContain('old-model');
    });

    it('counts the foreground role on the card and keeps the switcher on the assistant provider', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{
                    provider: 'WorkBuddy 国际版', isHubService: false, input: 0, output: 0, total: 52000000, today: 1, week: 2, month: 3,
                    contacted: { provider: 'MaClaw官方', isHubService: true, input: 10, output: 5, total: 1280, today: 30, week: 40, month: 50 },
                }}
                sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
                activeProfile="none"
                currentModel="deepseek-v4.1-flash"
                availableProviders={[
                    { id: 'wb', name: 'WorkBuddy 国际版', url: 'https://www.workbuddy.ai/v2', isHubService: false },
                    { id: 'hub', name: 'MaClaw官方', url: 'https://hub.example/api/llm/v1', isHubService: true },
                ]}
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'WorkBuddy 国际版', model: 'deepseek-v4.1-flash', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'WorkBuddy 国际版', model: 'deepseek-v4.1-flash', health: 'configured' },
                    foreground: { provider_name: 'MaClaw官方', model: 'auto' },
                }}
            />,
        );
        const modelButton = screen.getByRole('button', { name: '打开大模型设置' });
        expect(modelButton.textContent).toContain('MaClaw官方');
        expect(modelButton.textContent).toContain('auto ×1');
        expect(modelButton.textContent).not.toContain('WorkBuddy');
        const tokenRow = screen.getByTestId('workbench-token-period');
        expect(tokenRow.textContent).toContain('1280');
        expect(tokenRow.textContent).not.toContain('52000000');
        expect(document.querySelector('.sidebar-system-status__provider')?.textContent).toContain('WorkBuddy 国际版');
        expect(document.querySelector('.sidebar-system-status__tokens strong')?.getAttribute('aria-label')).toBe('52000000');
    });

    it('counts foreground rows when that role uses the assistant provider', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{
                    provider: 'Custom1', isHubService: false, input: 0, output: 0, total: 9,
                    contacted: { provider: 'Custom1', isHubService: false, input: 4, output: 6, total: 70, today: 1, week: 2, month: 3 },
                }}
                sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
                activeProfile="assistant"
                currentModel="deepseek-v4.1-flash"
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Custom1', model: 'old-model', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'Custom1', model: 'old-model', health: 'configured' },
                    foreground: { provider_name: 'Custom1', model: 'old-model' },
                }}
            />,
        );
        const modelButton = screen.getByRole('button', { name: '打开大模型设置' });
        expect(modelButton.textContent).toContain('Custom1：deepseek-v4.1-flash');
        const tokenRow = screen.getByTestId('workbench-token-period');
        expect(tokenRow.textContent).toContain('70');
        expect(tokenRow.textContent).not.toContain('9');
    });

    it('derives the LLM headline from the active profile instead of assistant-only online state', () => {
        render(
            <SidebarSystemStatus
                lang="en" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Coding Provider', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="Unlimited" noHubAuthorizationText="None" showHubCreditAction={false} openHubCreditsPage={vi.fn()} openLLMSettingsPage={vi.fn()}
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Assistant Provider', model: 'assistant-model', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'Coding Provider', model: 'coding-model', health: 'unavailable' },
                }}
                activeProfile="coding"
            />,
        );
        expect(screen.getByText('LLM · Coding')).toBeTruthy();
        expect(screen.getByLabelText('LLM: Coding · Unavailable')).toBeTruthy();
        expect(screen.getByTestId('sidebar-llm-profile-statuses').textContent).toContain('Coding Provider · coding-model · Unavailable');
    });

    it('uses the connectivity result when the active task has no execution profile', () => {
        render(
            <SidebarSystemStatus
                lang="en" maclawLLMOnline remoteActivationStatus={{}} qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'Assistant Provider', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }} sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="Unlimited" noHubAuthorizationText="None" showHubCreditAction={false} openHubCreditsPage={vi.fn()}
                profileSummaries={{
                    assistant: { profile: 'assistant', provider_name: 'Assistant Provider', model: 'assistant-model', health: 'configured' },
                    coding: { profile: 'coding', provider_name: 'Coding Provider', model: 'coding-model', health: 'unverified' },
                }}
                activeProfile="none"
            />,
        );

        expect(screen.getByLabelText('LLM: Online').getAttribute('data-online')).toBe('true');
    });

    it('keeps service health and background tasks in one fixed row', () => {
        renderStatus(baseCredits);

        const signals = screen.getByLabelText('System status');
        const llm = signals.querySelector('.sidebar-system-status__signal--llm');
        const hub = signals.querySelector('.sidebar-system-status__signal--hub');
        const im = signals.querySelector('.sidebar-system-status__signal--im');
        const backgroundTasks = signals.querySelector('.sidebar-system-status__background-tasks');
        expect(llm).toBeTruthy();
        expect(hub).toBeTruthy();
        expect(im).toBeTruthy();
        expect(backgroundTasks).toBeTruthy();
        expect(signals.querySelectorAll('.sidebar-system-status__signal:not(.sidebar-system-status__background-tasks)')).toHaveLength(3);
        expect(backgroundTasks?.classList.contains('sidebar-system-status__background-tasks')).toBe(true);
    });

    it('opens the background task monitor from the background-task status', () => {
        const onOpenBackgroundTasks = vi.fn();
        const { unmount } = renderStatus(baseCredits, { onOpenBackgroundTasks });

        fireEvent.click(screen.getByRole('button', { name: '打开后台任务： 3' }));

        expect(onOpenBackgroundTasks).toHaveBeenCalledTimes(1);
        unmount();
    });

    it('shows background, scheduled, and passthrough counts on one workbench status row', () => {
        renderStatus(baseCredits, { workbenchTaskCounts: { background: 3, scheduled: 1, passthrough: 4 } });

        const row = screen.getByTestId('workbench-task-counts');
        expect(row.className).toContain('mc-workbench-status-card__row');
        expect(row.textContent).toContain('后台任务');
        expect(row.textContent).not.toContain('远程');
        expect(row.textContent).toContain('后台 3');
        expect(row.textContent).toContain('计划 1');
        expect(row.textContent).toContain('直通 4');
        expect(row.querySelector('.mc-workbench-status-card__jobs')?.textContent).toBe('后台 3 · 计划 1 · 直通 4');
        expect(row.textContent).not.toContain('Bot');
        expect(screen.getByTestId('workbench-status-card').contains(row)).toBe(true);
    });

    it('adds the in-progress bot task count when this client has a Bot grant', () => {
        renderStatus(baseCredits, { workbenchTaskCounts: { background: 1, scheduled: 0, passthrough: 0 }, botTaskCount: 1 });

        const jobs = screen.getByTestId('workbench-task-counts').querySelector('.mc-workbench-status-card__jobs');
        expect(jobs?.textContent).toBe('后台 1 · 计划 0 · 直通 0 · Bot 1');
        expect(jobs?.querySelector('.mc-workbench-status-card__jobs-bot')?.textContent).toBe(' · Bot 1');
    });

    it('keeps a zero bot task count visible while the grant is on', () => {
        renderStatus(baseCredits, { workbenchTaskCounts: { background: 1, scheduled: 0, passthrough: 0 }, botTaskCount: 0 });

        expect(screen.getByTestId('workbench-task-counts').querySelector('.mc-workbench-status-card__jobs')?.textContent).toBe('后台 1 · 计划 0 · 直通 0 · Bot 0');
    });

    it('opens the task monitor from the workbench background-task row', () => {
        const onOpenBackgroundTasks = vi.fn();
        renderStatus(baseCredits, { onOpenBackgroundTasks, workbenchTaskCounts: { background: 3, scheduled: 1, passthrough: 4 } });

        fireEvent.click(screen.getByRole('button', { name: /打开任务监控/ }));

        expect(onOpenBackgroundTasks).toHaveBeenCalledTimes(1);
    });

    it('does not expose a dead background-task control when no navigation handler is available', () => {
        const { unmount } = renderStatus(baseCredits);

        expect(screen.getByRole('button', { name: '打开后台任务： 3' }).hasAttribute('disabled')).toBe(true);
        unmount();
    });

    it('opens service redeem from official provider name and card store from cart', () => {
        const { openServiceRedeemPage, openHubCardStorePage, openLLMSettingsPage } = renderStatus(baseCredits);

        fireEvent.click(screen.getByRole('button', { name: /MaClaw\u5b98\u65b9/ }));
        fireEvent.click(screen.getByRole('button', { name: /\u6253\u5f00 MaClaw \u670d\u52a1\u5361\u5546\u5e97/ }));

        expect(screen.getByRole('button', { name: /MaClaw\u5b98\u65b9/ }).getAttribute('title')).toContain('MaClaw\u5b98\u65b9');
        expect(screen.getByRole('button', { name: /MaClaw\u5b98\u65b9/ }).getAttribute('title')).toContain('\u67e5\u770b\u6216\u5151\u6362');
        expect(openServiceRedeemPage).toHaveBeenCalledTimes(1);
        expect(openHubCardStorePage).toHaveBeenCalledTimes(1);
        expect(openLLMSettingsPage).not.toHaveBeenCalled();
    });

    it('opens LLM settings from non-official provider name without showing cart', () => {
        const { openServiceRedeemPage, openHubCardStorePage, openLLMSettingsPage } = renderStatus(baseCredits, { isHubService: false });

        fireEvent.click(screen.getByRole('button', { name: /\u79c1\u6709\u670d\u52a1\u5546/ }));

        expect(screen.queryByRole('button', { name: /MaClaw \u670d\u52a1\u5361\u5546\u5e97/ })).toBeNull();
        expect(openLLMSettingsPage).toHaveBeenCalledTimes(1);
        expect(openServiceRedeemPage).not.toHaveBeenCalled();
        expect(openHubCardStorePage).not.toHaveBeenCalled();
    });

    it('shows account remaining plus period available and recovery state', () => {
        renderStatus({
            ...baseCredits,
            remaining: 90,
            available: 0,
            showPeriodAvailable: true,
            status: 'period_limited',
            retryAfterSeconds: 3600,
        });

        // Lifetime account remaining stays visible for Total/Used/Left accounting.
        expect(screen.getByText('90')).toBeTruthy();
        expect(screen.getByText(/\u53ef\u7528/)).toBeTruthy();
        expect(screen.getByText(/\u5468\u671f\u9650\u989d/)).toBeTruthy();
        expect(screen.getByText(/\u7ea6 1 \u5c0f\u65f6\u540e\u6062\u590d/)).toBeTruthy();
    });

    it('shows the active new-user benefit credit limits in system status', () => {
        renderStatus({
            ...baseCredits,
            unlimited: true,
            newUserLimitCards: [{
                serviceGroupID: 'welcome', fiveHourLimit: 10, fiveHourUsed: 3, fiveHourRolling: true, fiveHourResetAt: '2026-05-06T10:00:00Z',
                dailyLimit: 25, dailyUsed: 7, dailyResetAt: '2026-05-07T00:00:00Z',
                permanent: true, expiresAt: '', status: 'active', retryAfterSeconds: 0, retryAfterAt: '',
            }],
        });

        const benefit = screen.getByText('新用户福利').closest('.sidebar-system-status__credits');
        expect(benefit?.textContent).toContain('近5小时 7/10 · 今日 18/25');
        expect(benefit?.textContent).not.toContain('不是总点数');
        expect(benefit?.textContent).not.toContain('长期有效');
        expect(benefit?.getAttribute('title')).toBeNull();
    });

    it('labels independent new-user allowances by service group instead of adding them together', () => {
        renderStatus({
            ...baseCredits,
            unlimited: true,
            newUserLimitCards: [
                { serviceGroupID: 'welcome-a', fiveHourLimit: 10, fiveHourUsed: 3, fiveHourRolling: true, fiveHourResetAt: '', dailyLimit: 0, dailyUsed: 0, dailyResetAt: '', permanent: true, expiresAt: '', status: 'active', retryAfterSeconds: 0, retryAfterAt: '' },
                { serviceGroupID: 'welcome-b', fiveHourLimit: 20, fiveHourUsed: 5, fiveHourRolling: true, fiveHourResetAt: '', dailyLimit: 0, dailyUsed: 0, dailyResetAt: '', permanent: true, expiresAt: '', status: 'active', retryAfterSeconds: 0, retryAfterAt: '' },
            ],
        });

        const benefit = screen.getByText('新用户福利').closest('.sidebar-system-status__credits');
        expect(benefit?.textContent).toContain('welcome-a · 近5小时 7/10');
        expect(benefit?.textContent).toContain('welcome-b · 近5小时 15/20');
        expect(benefit?.textContent).not.toContain('22/30');
    });

    it('shows a stopped quota badge that opens service redeem for period-limited official service', () => {
        const { openServiceRedeemPage } = renderStatus({ ...baseCredits, serviceActive: false, status: 'period_limited', retryAfterSeconds: 3600 });

        const badge = screen.getByRole('button', { name: /\u5df2\u505c\u6b62/ });
        expect(badge.textContent).toContain('\u5df2\u505c\u6b62');
        expect(badge.getAttribute('data-state')).toBe('stopped');
        expect(badge.getAttribute('title')).toContain('MaClaw \u5b98\u65b9\u670d\u52a1\u5df2\u505c\u6b62');
        expect(badge.getAttribute('title')).toContain('\u672c\u5468\u671f\u989d\u5ea6\u5df2\u7528\u5c3d');
        expect(badge.getAttribute('title')).toContain('\u7ea6 1 \u5c0f\u65f6\u540e\u6062\u590d');
        expect(badge.getAttribute('title')).not.toContain('\u9884\u8ba1 \u7ea6');
        expect(badge.getAttribute('title')).toContain('\u670d\u52a1\u5151\u6362');

        fireEvent.click(badge);
        expect(openServiceRedeemPage).toHaveBeenCalledTimes(1);
    });

    it('still shows official period limit badge when the current provider is not the Hub route', () => {
        const { openServiceRedeemPage } = renderStatus(
            { ...baseCredits, serviceActive: false, status: 'period_limited', retryAfterSeconds: 3600 },
            { isHubService: false },
        );

        const badge = screen.getByRole('button', { name: /\u5df2\u505c\u6b62/ });
        expect(screen.queryByText('05/06/26')).toBeNull();

        fireEvent.click(badge);
        expect(openServiceRedeemPage).toHaveBeenCalledTimes(1);
    });

    it('shows remaining credits when another official route keeps service active', () => {
        renderStatus({ ...baseCredits, serviceActive: true, status: 'active', retryAfterSeconds: 0 });

        expect(screen.queryByRole('button', { name: /\u9650\u989d/ })).toBeNull();
        expect(screen.getByText('90')).toBeTruthy();
    });

    it('routes the sidebar buy action to card store while service remains active', () => {
        const lowCredits = { ...baseCredits, serviceActive: true, status: 'active', remaining: 10 };
        const { openServiceRedeemPage, openHubCreditsPage, openHubCardStorePage } = renderStatus(
            lowCredits,
            { showHubCreditAction: true },
        );

        const buy = screen.getByRole('button', { name: '\u8d2d\u4e70' });

        fireEvent.click(buy);

        expect(openHubCardStorePage).toHaveBeenCalledTimes(1);
        expect(openServiceRedeemPage).not.toHaveBeenCalled();
        expect(openHubCreditsPage).not.toHaveBeenCalled();
    });

    it('routes the sidebar buy action to card store even while official service is period-limited', () => {
        const { openServiceRedeemPage, openHubCreditsPage, openHubCardStorePage } = renderStatus(
            { ...baseCredits, serviceActive: false, status: 'period_limited', retryAfterSeconds: 3600 },
            { showHubCreditAction: true },
        );

        const buy = screen.getByRole('button', { name: '\u8d2d\u4e70' });
        expect(buy.getAttribute('title')).toContain('MaClaw \u670d\u52a1\u5361\u5546\u5e97');

        fireEvent.click(buy);

        expect(openHubCardStorePage).toHaveBeenCalledTimes(1);
        expect(openServiceRedeemPage).not.toHaveBeenCalled();
        expect(openHubCreditsPage).not.toHaveBeenCalled();
    });

    it('shows queued state with activation time alongside account remaining', () => {
        renderStatus({ ...baseCredits, status: 'queued', retryAfterSeconds: 7200 });

        expect(screen.getByText('90')).toBeTruthy();
        expect(screen.getByText(/\u5f85\u751f\u6548/)).toBeTruthy();
        expect(screen.getByText(/\u7ea6 2 \u5c0f\u65f6\u540e\u751f\u6548/)).toBeTruthy();
    });

    it('shows expired state alongside account remaining', () => {
        renderStatus({ ...baseCredits, status: 'expired' });

        expect(screen.getByText('90')).toBeTruthy();
        expect(screen.getByText(/\u6388\u6743\u5df2\u8fc7\u671f/)).toBeTruthy();
    });

    it('shows prompt cache hit rate beside token usage', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 100, output: 20, total: 120, cachedInput: 40, cacheWrite: 30, requests: 5, cachedRequests: 2 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => `${value}`}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        expect(screen.getByText(/cache 40%/)).toBeTruthy();
        const cacheTitles = screen.getAllByTitle(/Cache hit: 40%/);
        expect(cacheTitles[0].getAttribute('title')).toContain('Read 40');
        expect(cacheTitles[0].getAttribute('title')).toContain('Write 30');
    });

    it('hides cache rate for MaClaw official service', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw\u5b98\u65b9', isHubService: true, input: 100, output: 20, total: 120, cachedInput: 100, cacheWrite: 0, requests: 3, cachedRequests: 3 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => `${value}`}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="\u65e0\u9650"
                noHubAuthorizationText="\u65e0"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        expect(screen.queryByText(/\u7f13\u5b58/)).toBeNull();
        expect(screen.getByText('120')).toBeTruthy();
    });

    it('shows zero cache hit rate when local cache is enabled before first hit', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                localLLMCacheEnabled
                sidebarCurrentProviderTokenUsage={{ provider: 'Local', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => `${value}`}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        expect(screen.getByText(/cache 0%/)).toBeTruthy();
    });

    it('uses local cache counters for non-hub providers when local cache is enabled', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                localLLMCacheEnabled
                sidebarCurrentProviderTokenUsage={{ provider: 'Local', isHubService: false, input: 100, output: 20, total: 120, cachedInput: 0, cacheWrite: 0, requests: 10, cachedRequests: 9, localCacheRequests: 4, localCacheHits: 1 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => `${value}`}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        expect(screen.getByText(/cache 25%/)).toBeTruthy();
        const cacheTitles = screen.getAllByTitle(/Local cache hit: 25%/);
        expect(cacheTitles[0].getAttribute('title')).toContain('Hits 1/4');
    });

    it('shows background task count immediately after IM status', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                backgroundTaskCount={3}
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 12, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="\u65e0\u9650"
                noHubAuthorizationText="\u65e0"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        const signals = screen.getByLabelText('System status');
        expect(signals.textContent).toContain('\u540e\u53f0\u4efb\u52a1\uff1a 3');
        expect(signals.textContent?.indexOf('IM')).toBeLessThan(signals.textContent?.indexOf('\u540e\u53f0\u4efb\u52a1\uff1a 3') ?? -1);
        expect(signals.textContent?.indexOf('HUB')).toBeLessThan(signals.textContent?.indexOf('IM') ?? -1);
    });

    it('shows the active coding agent task status in the sidebar monitor', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 12, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'running', taskID: 'T2', title: 'Fix stale edit guard' }}
            />,
        );

        const status = screen.getByTestId('sidebar-coding-agent-status');
        expect(status.textContent).toContain('Coding');
        expect(status.textContent).not.toContain('Task status');
        expect(status.textContent).toContain('Running');
        expect(status.textContent).toContain('T2');
        expect(status.textContent).toContain('Fix stale edit guard');
        expect(status.getAttribute('role')).toBe('status');
        expect(status.getAttribute('aria-live')).toBe('polite');
        expect(status.getAttribute('aria-label')).toContain('Fix stale edit guard');
        expect(status.getAttribute('aria-label')).toMatch(/Coding\s*\u00b7\s*Running/);
        // No snapshot: compact header alone, no empty detail body.
        const card = screen.getByTestId('sidebar-coding-agent-card');
        expect(card.querySelector('[data-testid="sidebar-coding-agent-tool-trace"]')).toBeNull();
        // Group still has an accessible name from the compact header line.
        expect(card.getAttribute('aria-label')).toMatch(/Coding\s*\u00b7\s*Running/);
        expect(card.getAttribute('aria-label')).toContain('Fix stale edit guard');
    });

    it('uses soft amber (not red) for failed coding-agent sidebar status; dark brightens', () => {
        const { rerender } = render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'failed', taskID: 'T1', title: 'Compile check' }}
            />,
        );
        let status = screen.getByTestId('sidebar-coding-agent-status');
        expect(status.getAttribute('data-tone-accent')).toBe('#a16207');
        expect(status.getAttribute('data-tone-accent')).not.toMatch(/#c43d34/i);

        rerender(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 0, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'failed', taskID: 'T1', title: 'Compile check' }}
                isDark
            />,
        );
        status = screen.getByTestId('sidebar-coding-agent-status');
        expect(status.getAttribute('data-tone-accent')).toBe('#e0b253');
    });

    it('shows coding agent turn details in the sidebar monitor card', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 12, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'result', taskID: 'T2', title: 'Fix stale edit guard', event: 'diff_summary', detail: '2 files', count: 2, files: ['a.go', 'b.go'] }}
                codingAgentTurnSnapshot={{
                    latest: { phase: 'result', taskID: 'T2', title: 'Fix stale edit guard', event: 'diff_summary', detail: '2 files', count: 2, files: ['a.go', 'b.go'] },
                    turnID: 'turn-2',
                    taskID: 'T2',
                    title: 'Fix stale edit guard',
                    phase: 'result',
                    tool: 'git_diff',
                    toolOutcome: 'success',
                    toolDurationMs: 1250,
                    tools: [
                        { name: 'read_file', outcome: 'success', durationMs: 80 },
                        { name: 'git_diff', outcome: 'success', durationMs: 1250 },
                    ],
                    guardrailStatus: 'blocked',
                    guardrailSummary: 'blocked | bash | category:git',
                    guardrailCount: 1,
                    commandStatus: 'failed',
                    commandSummary: '2 bash commands run, 1 failed: npm test',
                    commandCount: 2,
                    fileActivityStatus: 'changed',
                    fileActivitySummary: 'read 2 / modified 1 / created 1; changed: a.go, b.go',
                    fileActivityCount: 4,
                    fileActivityDetail: 'read 2 / modified 1 / created 1',
                    qualityStatus: 'warning',
                    qualitySummary: 'verification not run',
                    qualityCount: 1,
                    explorationStatus: 'explored',
                    explorationSummary: 'searched before editing',
                    explorationCount: 2,
                    verificationStatus: 'passed',
                    verificationSummary: 'go test ./gui passed',
                    verificationCount: 1,
                    diffCheckStatus: 'checked',
                    diffCheckSummary: 'diff --git a/a.go b/a.go',
                    changeCount: 2,
                    files: ['a.go', 'b.go'],
                    diffSummary: '2 files',
                }}
            />,
        );

        const card = screen.getByTestId('sidebar-coding-agent-card');
        expect(card.getAttribute('role')).toBe('group');
        expect(card.getAttribute('aria-label')).toContain('Tool: git_diff');
        expect(card.getAttribute('aria-label')).toContain('Files: a.go, b.go');
        expect(card.getAttribute('title')).toContain('Diff: 2 files');
        expect(card.getAttribute('data-turn-id')).toBe('turn-2');
        expect(card.getAttribute('data-tool')).toBe('git_diff');
        expect(card.getAttribute('data-tool-outcome')).toBe('success');
        expect(card.getAttribute('data-tool-outcome-state')).toBe('success');
        expect(card.getAttribute('data-tool-duration-ms')).toBe('1250');
        expect(card.getAttribute('data-tool-count')).toBe('2');
        expect(card.getAttribute('data-guardrail-status')).toBe('blocked');
        expect(card.getAttribute('data-guardrail-state')).toBe('blocked');
        expect(card.getAttribute('data-guardrail-count')).toBe('1');
        expect(card.getAttribute('data-command-status')).toBe('failed');
        expect(card.getAttribute('data-command-state')).toBe('failed');
        expect(card.getAttribute('data-command-count')).toBe('2');
        expect(card.getAttribute('data-file-activity-status')).toBe('changed');
        expect(card.getAttribute('data-file-activity-state')).toBe('changed');
        expect(card.getAttribute('data-file-activity-count')).toBe('4');
        expect(card.getAttribute('data-quality-status')).toBe('warning');
        expect(card.getAttribute('data-quality-state')).toBe('warning');
        expect(card.getAttribute('data-quality-count')).toBe('1');
        expect(card.getAttribute('data-exploration-status')).toBe('explored');
        expect(card.getAttribute('data-exploration-state')).toBe('explored');
        expect(card.getAttribute('data-exploration-count')).toBe('2');
        expect(card.getAttribute('data-verification-status')).toBe('passed');
        expect(card.getAttribute('data-verification-state')).toBe('passed');
        expect(card.getAttribute('data-verification-count')).toBe('1');
        expect(card.getAttribute('data-diff-check-status')).toBe('checked');
        expect(card.getAttribute('data-diff-check-state')).toBe('checked');
        expect(card.getAttribute('data-change-count')).toBe('2');
        expect(card.getAttribute('data-file-count')).toBe('2');
        // Dense layout: files + tool trail chips + metric chips (no stacked Tool/Result/Duration rows).
        expect(card.textContent).toContain('Files');
        expect(card.textContent).toContain('a.go, b.go');
        expect(card.textContent).toContain('git_diff');
        expect(card.textContent).toContain('Success');
        expect(card.textContent).toContain('1.3s');
        const trace = screen.getByTestId('sidebar-coding-agent-tool-trace');
        expect(trace.getAttribute('aria-label')).toBe('read_file Success 80ms -> git_diff Success 1.3s');
        expect(trace.querySelector('[data-tool-trace-name="read_file"]')?.getAttribute('data-tool-trace-outcome-state')).toBe('success');
        expect(trace.querySelector('[data-tool-trace-name="git_diff"]')?.getAttribute('data-tool-trace-outcome-state')).toBe('success');
        expect(card.textContent).toContain('Guard');
        expect(card.textContent).toContain('Blocked (1)');
        expect(screen.getByTestId('sidebar-coding-agent-guardrail').getAttribute('data-guardrail-summary')).toBe('blocked | bash | category:git');
        expect(card.textContent).toMatch(/Cmds|Commands/);
        expect(card.textContent).toContain('Failed (2)');
        expect(screen.getByTestId('sidebar-coding-agent-commands').getAttribute('data-command-summary')).toBe('2 bash commands run, 1 failed: npm test');
        expect(card.textContent).toContain('Activity');
        expect(card.textContent).toContain('Changed (read 2 / modified 1 / created 1)');
        expect(screen.getByTestId('sidebar-coding-agent-file-activity').getAttribute('data-file-activity-summary')).toBe('read 2 / modified 1 / created 1; changed: a.go, b.go');
        expect(screen.getByTestId('sidebar-coding-agent-file-activity').getAttribute('data-file-activity-detail')).toBe('read 2 / modified 1 / created 1');
        expect(card.textContent).toContain('Quality');
        expect(card.textContent).toContain('Warning (1)');
        expect(screen.getByTestId('sidebar-coding-agent-quality').getAttribute('data-quality-summary')).toBe('verification not run');
        expect(card.textContent).toContain('Explore');
        expect(card.textContent).toContain('Explored (2)');
        expect(screen.getByTestId('sidebar-coding-agent-exploration').getAttribute('data-exploration-summary')).toBe('searched before editing');
        expect(card.textContent).toContain('Verify');
        expect(card.textContent).toContain('Passed (1)');
        expect(screen.getByTestId('sidebar-coding-agent-verification').getAttribute('data-verification-summary')).toBe('go test ./gui passed');
        expect(card.textContent).toContain('Diff check');
        expect(card.textContent).toContain('Checked');
        expect(screen.getByTestId('sidebar-coding-agent-diff-check').getAttribute('data-diff-check-summary')).toBe('diff --git a/a.go b/a.go');
        expect(card.textContent).toContain('Diff');
        expect(card.textContent).toContain('2 files');
        expect(card.className).toContain('coding-agent-turn-card--success');
    });

    it('shows blocked tool outcome as a semantic sidebar badge', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 12, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'running', taskID: 'T3', title: 'Guard command', event: 'tool_finished', detail: 'bash', outcome: 'blocked' }}
                codingAgentTurnSnapshot={{
                    latest: { phase: 'running', taskID: 'T3', title: 'Guard command', event: 'tool_finished', detail: 'bash', outcome: 'blocked' },
                    turnID: 'turn-3',
                    taskID: 'T3',
                    title: 'Guard command',
                    phase: 'running',
                    tool: 'bash',
                    toolOutcome: 'blocked',
                    tools: [{ name: 'bash', outcome: 'blocked', summary: 'command refused' }],
                    commandStatus: 'none',
                    commandCount: 0,
                    qualityStatus: 'passed',
                    qualityCount: 0,
                }}
            />,
        );

        const card = screen.getByTestId('sidebar-coding-agent-card');
        expect(card.getAttribute('data-tool-outcome-state')).toBe('blocked');
        expect(card.getAttribute('data-command-count')).toBe('0');
        expect(card.getAttribute('data-quality-count')).toBe('0');
        expect(card.className).toContain('coding-agent-turn-card--blocked');
        expect(card.textContent).toContain('Blocked');
        expect(card.textContent).toContain('None (0)');
        expect(card.textContent).toContain('Passed (0)');
        const blockedTool = screen.getByTestId('sidebar-coding-agent-tool-trace').querySelector('[data-tool-trace-name="bash"]');
        expect(blockedTool?.getAttribute('data-tool-trace-outcome-state')).toBe('blocked');
        expect(blockedTool?.getAttribute('data-tool-trace-summary')).toBe('command refused');
        expect(blockedTool?.getAttribute('title')).toContain('command refused');
    });

    it('shows exploratory bash failures as neutral command checks in the sidebar details', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 12, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'result', taskID: 'T5', title: 'Run expected red tests', event: 'command_summary', outcome: 'failed', summary: 'All tests should FAIL (red light) until implementation is complete.', count: 1 }}
                codingAgentTurnSnapshot={{
                    latest: { phase: 'result', taskID: 'T5', title: 'Run expected red tests', event: 'command_summary', outcome: 'failed', summary: 'All tests should FAIL (red light) until implementation is complete.', count: 1 },
                    turnID: 'turn-5',
                    taskID: 'T5',
                    title: 'Run expected red tests',
                    phase: 'result',
                    commandStatus: 'failed',
                    commandCount: 1,
                    commandSummary: 'All tests should FAIL (red light) until implementation is complete.',
                }}
            />,
        );

        const commands = screen.getByTestId('sidebar-coding-agent-commands');
        expect(commands.textContent).toContain('\u68c0\u67e5');
        expect(commands.style.color).toBe('rgb(100, 116, 139)');
        expect(commands.style.border).toBe('1px solid rgba(100, 116, 139, 0.2)');
    });

    it('keeps zero-length coding agent sidebar counts visible in data attributes', () => {
        render(
            <SidebarSystemStatus
                lang="en"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 0, output: 0, total: 12, cachedInput: 0, cacheWrite: 0, requests: 0, cachedRequests: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="unlimited"
                noHubAuthorizationText="none"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
                codingAgentProgress={{ phase: 'result', taskID: 'T4', title: 'No-op coding task', event: 'diff_summary', count: 0, files: [] }}
                codingAgentTurnSnapshot={{
                    latest: { phase: 'result', taskID: 'T4', title: 'No-op coding task', event: 'diff_summary', count: 0, files: [] },
                    turnID: 'turn-4',
                    taskID: 'T4',
                    title: 'No-op coding task',
                    phase: 'result',
                    toolDurationMs: 0,
                    tools: [],
                    changeCount: 0,
                    files: [],
                }}
            />,
        );

        const card = screen.getByTestId('sidebar-coding-agent-card');
        expect(card.getAttribute('data-tool-duration-ms')).toBe('0');
        expect(card.getAttribute('data-tool-count')).toBe('0');
        expect(card.getAttribute('data-change-count')).toBe('0');
        expect(card.getAttribute('data-file-count')).toBe('0');
    });

    it('cycles the workbench token row through today, week, month, and back to cumulative', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 80, output: 40, total: 120, today: 0, week: 20, month: 40 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="无限"
                noHubAuthorizationText="无"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        const row = screen.getByTestId('workbench-token-period');
        expect(row.getAttribute('data-token-period')).toBe('total');
        expect(row.textContent).toContain('累计 Token');
        expect(row.textContent).toContain('120');
        expect(row.getAttribute('title')).toContain('点击切换');

        fireEvent.click(row);
        expect(row.getAttribute('data-token-period')).toBe('today');
        expect(row.textContent).toContain('本日 Token');
        expect(row.textContent).toContain('0');
        expect(row.getAttribute('title')).toContain('点击切换');
        expect(row.getAttribute('title')).not.toContain('按日统计从本次更新后开始');

        fireEvent.click(row);
        expect(row.getAttribute('data-token-period')).toBe('week');
        expect(row.textContent).toContain('本周 Token');
        expect(row.textContent).toContain('20');

        fireEvent.click(row);
        expect(row.getAttribute('data-token-period')).toBe('month');
        expect(row.textContent).toContain('本月 Token');
        expect(row.textContent).toContain('40');

        fireEvent.click(row);
        expect(row.getAttribute('data-token-period')).toBe('total');
        expect(row.textContent).toContain('累计 Token');
        expect(row.textContent).toContain('120');
    });

    it('explains a zero day window only before any per-day usage exists', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline
                remoteActivationStatus={{ activated: true }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw', isHubService: false, input: 80, output: 40, total: 120, today: 0, week: 0, month: 0 }}
                sidebarHubCredits={baseCredits}
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="无限"
                noHubAuthorizationText="无"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        const row = screen.getByTestId('workbench-token-period');
        expect(row.getAttribute('title')).not.toContain('按日统计从本次更新后开始');
        fireEvent.click(row);
        expect(row.getAttribute('title')).toContain('按日统计从本次更新后开始');
        expect(row.getAttribute('title')).toContain('点击切换');
    });
});

describe('SidebarSystemStatus IM status', () => {
    it('shows IM status on the system status heading when no messaging channel is connected', () => {
        renderStatus(baseCredits);

        const heading = screen.getByTestId('workbench-status-card').querySelector('.mc-workbench-status-card__heading');
        const signals = heading?.querySelector('.mc-workbench-status-card__heading-signals');
        const im = screen.getByTestId('workbench-im-status');
        expect(heading?.contains(im)).toBe(true);
        expect(signals?.querySelector('.mc-workbench-status-card__system')?.textContent).toContain('离线');
        expect(signals?.contains(im)).toBe(true);
        expect(heading?.textContent).toContain('状态');
        expect(im.textContent).toContain('IM 离线');
        expect(im.textContent).not.toContain('IM状态');
        expect(im.getAttribute('data-im-kind')).toBe('offline');
        expect(im.getAttribute('title')).toContain('微信');
        expect(im.getAttribute('title')).not.toContain('蓝信');
        expect(screen.queryByText('IM状态')).toBeNull();
    });

    it('lists connected IM channels and opens IM settings on click', () => {
        const openIMSettingsPage = vi.fn();
        const { openLLMSettingsPage } = renderStatus(baseCredits, {
            weixinStatus: 'connected',
            qqBotStatus: 'connected',
            telegramStatus: 'error',
            openIMSettingsPage,
        });

        const heading = screen.getByTestId('workbench-status-card').querySelector('.mc-workbench-status-card__heading');
        const row = screen.getByTestId('workbench-im-status');
        expect(heading?.contains(row)).toBe(true);
        expect(row.getAttribute('data-im-kind')).toBe('online');
        expect(row.textContent).toContain('微信');
        expect(row.textContent).toContain('QQ');
        expect(row.textContent).not.toContain('Telegram');
        expect(row.getAttribute('title')).toContain('已连接');
        expect(row.getAttribute('title')).toContain('错误');
        expect(row.getAttribute('title')).not.toContain('\n');

        fireEvent.click(row);
        expect(openIMSettingsPage).toHaveBeenCalledTimes(1);
        expect(openLLMSettingsPage).not.toHaveBeenCalled();
    });

    it('drops QQ from the online list as soon as the QQ switch is off', () => {
        renderStatus(baseCredits, {
            weixinStatus: 'connected',
            qqBotStatus: 'connected',
            qqBotEnabled: false,
            weixinEnabled: true,
        });

        const row = screen.getByTestId('workbench-im-status');
        expect(row.textContent).toContain('微信');
        expect(row.textContent).not.toContain('QQ');
        expect(row.getAttribute('title')).toContain('QQ: 未连接');
        expect(row.getAttribute('title')).not.toContain('QQ: 已连接');
        expect(row.getAttribute('title')).toContain('微信: 已连接');
    });

    it('lists Messenger while it is connected and drops it when the switch is off', () => {
        const { unmount } = renderStatus(baseCredits, {
            weixinStatus: 'connected',
            weixinEnabled: true,
            messengerStatus: 'connected',
            messengerEnabled: true,
        });
        const online = screen.getByTestId('workbench-im-status');
        expect(online.textContent).toContain('微信');
        expect(online.textContent).toContain('Messenger');
        expect(online.getAttribute('title')).toContain('Messenger: 已连接');
        unmount();

        renderStatus(baseCredits, {
            weixinStatus: 'connected',
            weixinEnabled: true,
            messengerStatus: 'connected',
            messengerEnabled: false,
        });
        const row = screen.getByTestId('workbench-im-status');
        expect(row.textContent).toContain('微信');
        expect(row.textContent).not.toContain('Messenger');
        expect(row.getAttribute('title')).toContain('Messenger: 未连接');
        expect(row.getAttribute('title')).toContain('微信: 已连接');
    });

    it('hides Lansenger only when the legacy switch and every bot profile are off', () => {
        expect(isLansengerChannelEnabled({ lansenger_enabled: false, lansenger_bots: [{ enabled: true }] })).toBe(true);
        expect(isLansengerChannelEnabled({ lansenger_enabled: false, lansenger_bots: [{ enabled: false }] })).toBe(false);
        expect(isLansengerChannelEnabled({ lansenger_enabled: true })).toBe(true);

        renderStatus(baseCredits, {
            showLansenger: true,
            lansengerStatus: 'connected',
            lansengerEnabled: false,
            weixinEnabled: false,
        });
        const row = screen.getByTestId('workbench-im-status');
        expect(row.textContent).not.toContain('蓝信');
        expect(row.getAttribute('title')).toContain('蓝信: 未连接');
    });

    it('shows connecting, paused, expired, and error states when no channel is online', () => {
        const { unmount: unmountConnecting } = renderStatus(baseCredits, { weixinStatus: 'connecting' });
        expect(screen.getByTestId('workbench-im-status').textContent).toContain('连接中');
        expect(screen.getByTestId('workbench-im-status').getAttribute('data-im-kind')).toBe('pending');
        unmountConnecting();

        const { unmount: unmountPaused } = renderStatus(baseCredits, { qqBotStatus: 'paused' });
        expect(screen.getByTestId('workbench-im-status').textContent).toContain('已暂停');
        expect(screen.getByTestId('workbench-im-status').getAttribute('data-im-kind')).toBe('pending');
        unmountPaused();

        const { unmount: unmountPausedWithConnecting } = renderStatus(baseCredits, { qqBotStatus: 'paused', weixinStatus: 'reconnecting' });
        expect(screen.getByTestId('workbench-im-status').textContent).toContain('连接中');
        expect(screen.getByTestId('workbench-im-status').getAttribute('data-im-kind')).toBe('pending');
        unmountPausedWithConnecting();

        const { unmount: unmountExpired } = renderStatus(baseCredits, { weixinStatus: 'session_expired' });
        const expired = screen.getByTestId('workbench-im-status');
        expect(expired.getAttribute('data-im-kind')).toBe('error');
        expect(expired.getAttribute('title')).toContain('会话已过期');
        unmountExpired();

        renderStatus(baseCredits, { telegramStatus: 'error' });
        expect(screen.getByTestId('workbench-im-status').textContent).toContain('错误');
        expect(screen.getByTestId('workbench-im-status').getAttribute('data-im-kind')).toBe('error');
    });

    it('includes Lansenger only when that channel is visible', () => {
        renderStatus(baseCredits, { showLansenger: true, lansengerStatus: 'connected' });

        const row = screen.getByTestId('workbench-im-status');
        expect(row.textContent).toContain('蓝信');
        expect(row.getAttribute('title')).toContain('蓝信');
    });

    it('does not expose a dead IM-settings control when no navigation handler is available', () => {
        render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline={false}
                remoteActivationStatus={{}}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw官方', isHubService: true, input: 0, output: 0, total: 0 }}
                sidebarHubCredits={null}
                formatSidebarTokens={String}
                formatSidebarHubExpiry={() => ''}
                formatSidebarHubTotalCredits={() => ''}
                formatSidebarHubUsedCredits={() => ''}
                formatSidebarCredit={String}
                unlimitedHubCreditText="无限"
                noHubAuthorizationText="无"
                showHubCreditAction={false}
                openHubCreditsPage={vi.fn()}
            />,
        );

        const row = screen.getByTestId('workbench-im-status');
        expect(row.tagName).toBe('SPAN');
        expect(row.hasAttribute('disabled')).toBe(false);
    });
});

describe('SidebarSystemStatus collapsed account line', () => {
    it('shows the email with an online state on one line', () => {
        const { unmount } = render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{ activated: true, email: ' znsoft@163.com ', phone_number: '13800001111' }}
                qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw官方', isHubService: true, input: 0, output: 0, total: 0 }}
                sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()}
            />,
        );

        const row = screen.getByTestId('workbench-status-row');
        const line = screen.getByTestId('workbench-status-line');
        expect(line.dataset.online).toBe('true');
        expect(line.textContent).toContain('znsoft@163.com');
        // The status pill sits at the row level, after the bell.
        expect(row.textContent).toContain('在线');
        // Email leads when both identity kinds exist.
        expect(row.textContent).not.toContain('13800001111');
        unmount();
    });

    it('falls back to the phone number when no email exists', () => {
        const { unmount } = render(
            <SidebarSystemStatus
                lang="zh-Hans" maclawLLMOnline remoteActivationStatus={{ activated: true, phone_number: '13800001111' }}
                qqBotStatus="" telegramStatus="" weixinStatus="" lansengerStatus=""
                sidebarCurrentProviderTokenUsage={{ provider: 'MaClaw官方', isHubService: true, input: 0, output: 0, total: 0 }}
                sidebarHubCredits={null}
                formatSidebarTokens={String} formatSidebarHubExpiry={() => ''} formatSidebarHubTotalCredits={() => ''} formatSidebarHubUsedCredits={() => ''} formatSidebarCredit={String}
                unlimitedHubCreditText="无限" noHubAuthorizationText="无" showHubCreditAction={false} openHubCreditsPage={vi.fn()}
            />,
        );

        const row = screen.getByTestId('workbench-status-row');
        const line = screen.getByTestId('workbench-status-line');
        expect(line.dataset.online).toBe('true');
        expect(line.textContent).toContain('13800001111');
        expect(row.textContent).toContain('在线');
        unmount();
    });

    it('marks the line offline and not signed in without an account identity', () => {
        const { unmount } = renderStatus(baseCredits);

        const row = screen.getByTestId('workbench-status-row');
        const line = screen.getByTestId('workbench-status-line');
        expect(line.dataset.online).toBe('false');
        expect(line.textContent).toContain('未登录');
        expect(row.textContent).not.toContain('在线');
        unmount();
    });

    it('portals the status popover out of the sidebar and mirrors its open state', () => {
        const { container, unmount } = renderStatus(baseCredits);
        const host = document.getElementById('App') || document.body;

        const popover = screen.getByTestId('workbench-status-popover');
        // .sidebar is a flex item with z-index:100, so it is its own
        // stacking context: a card left inside it is painted below the
        // workbench cover (z-index 9999, 12001 when the panel is
        // maximized). The card is portaled into the app overlay host.
        expect(popover.parentElement).toBe(host);
        expect(container.contains(popover)).toBe(false);

        // The banner/panel rules can no longer reach the popover through
        // the DOM, so the row mirrors the open state for them.
        const status = document.querySelector('.sidebar-system-status');
        expect(status?.getAttribute('data-status-popover-open')).toBe('false');
        fireEvent.click(screen.getByTestId('workbench-status-line'));
        expect(status?.getAttribute('data-status-popover-open')).toBe('true');
        unmount();
    });

    it('opens the full status popover on hover and closes it after the pointer leaves', () => {
        vi.useFakeTimers();
        try {
            const { unmount } = renderStatus(baseCredits, { onOpenBackgroundTasks: vi.fn() });
            const row = screen.getByTestId('workbench-status-row');
            const popover = screen.getByTestId('workbench-status-popover');
            expect(popover.dataset.open).toBe('false');

            fireEvent.mouseEnter(row);
            expect(popover.dataset.open).toBe('true');
            // The full card lives inside the popover and keeps its controls.
            expect(popover.contains(screen.getByTestId('workbench-status-card'))).toBe(true);
            expect(popover.contains(screen.getByTestId('workbench-task-counts'))).toBe(true);

            fireEvent.mouseLeave(row);
            // Close is delayed so the pointer can travel into the popover.
            expect(popover.dataset.open).toBe('true');
            act(() => { vi.advanceTimersByTime(250); });
            expect(popover.dataset.open).toBe('false');
            unmount();
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps the popover open while the pointer is over it and on click pin', () => {
        vi.useFakeTimers();
        try {
            const { unmount } = renderStatus(baseCredits);
            const row = screen.getByTestId('workbench-status-row');
            const popover = screen.getByTestId('workbench-status-popover');
            const line = screen.getByTestId('workbench-status-line');

            fireEvent.mouseEnter(row);
            fireEvent.mouseLeave(row);
            // Entering the popover cancels the pending close (hover bridge).
            fireEvent.mouseEnter(popover);
            act(() => { vi.advanceTimersByTime(400); });
            expect(popover.dataset.open).toBe('true');

            // Click pins the popover; leaving it no longer schedules a close.
            fireEvent.click(line);
            fireEvent.mouseLeave(popover);
            act(() => { vi.advanceTimersByTime(400); });
            expect(popover.dataset.open).toBe('true');
            unmount();
        } finally {
            vi.useRealTimers();
        }
    });

    it('closes the pinned popover on outside pointer down and Escape', () => {
        const { unmount } = renderStatus(baseCredits);
        const line = screen.getByTestId('workbench-status-line');
        const popover = screen.getByTestId('workbench-status-popover');

        fireEvent.click(line);
        expect(popover.dataset.open).toBe('true');

        fireEvent.mouseDown(document.body);
        expect(popover.dataset.open).toBe('false');

        fireEvent.click(line);
        expect(popover.dataset.open).toBe('true');
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(popover.dataset.open).toBe('false');
        unmount();
    });

    it('keeps a pinned popover open when the pointer leaves the row without entering it', () => {
        vi.useFakeTimers();
        try {
            const { unmount } = renderStatus(baseCredits);
            const row = screen.getByTestId('workbench-status-row');
            const line = screen.getByTestId('workbench-status-line');
            const popover = screen.getByTestId('workbench-status-popover');

            fireEvent.mouseEnter(row);
            // Pin by click, then move the pointer away — never into the popover.
            fireEvent.click(line);
            fireEvent.mouseLeave(row);
            act(() => { vi.advanceTimersByTime(400); });
            expect(popover.dataset.open).toBe('true');

            // Second click still dismisses the pinned popover.
            fireEvent.click(line);
            expect(popover.dataset.open).toBe('false');
            unmount();
        } finally {
            vi.useRealTimers();
        }
    });

    it('routes the status-row bell to the shared system notification center and dismisses open popovers', () => {
        const dispatchSpy = vi.spyOn(window, 'dispatchEvent');
        try {
            const { unmount } = renderStatus(baseCredits);
            fireEvent.click(screen.getByTestId('workbench-status-line'));
            expect(screen.getByTestId('workbench-status-popover').dataset.open).toBe('true');

            const bell = screen.getByTestId('workbench-status-notifications');
            expect(bell.getAttribute('data-notification-anchor')).toBe('true');
            fireEvent.click(bell);

            expect(screen.getByTestId('workbench-status-popover').dataset.open).toBe('false');
            expect(dispatchSpy).toHaveBeenCalledWith(expect.objectContaining({
                type: 'maclaw:open-system-notifications',
                detail: { toggle: true },
            }));
            unmount();
        } finally {
            dispatchSpy.mockRestore();
        }
    });

    it('badges the status-row bell with the unread count and caps at 9+', () => {
        try {
            publishSharedUnreadCount(3);
            const first = renderStatus(baseCredits);
            let badge = first.container.querySelector('.mc-workbench-status-bell__badge');
            expect(badge?.textContent).toBe('3');
            first.unmount();

            publishSharedUnreadCount(12);
            const second = renderStatus(baseCredits);
            badge = second.container.querySelector('.mc-workbench-status-bell__badge');
            expect(badge?.textContent).toBe('9+');
            second.unmount();

            publishSharedUnreadCount(0);
            const third = renderStatus(baseCredits);
            expect(third.container.querySelector('.mc-workbench-status-bell__badge')).toBeNull();
            third.unmount();
        } finally {
            publishSharedUnreadCount(0);
        }
    });

    it('updates the bell badge live through the shared mirror', () => {
        try {
            publishSharedUnreadCount(0);
            const { container, unmount } = renderStatus(baseCredits);
            expect(container.querySelector('.mc-workbench-status-bell__badge')).toBeNull();

            // A publish while mounted must re-render the badge (subscription path).
            act(() => { publishSharedUnreadCount(2); });
            expect(container.querySelector('.mc-workbench-status-bell__badge')?.textContent).toBe('2');

            act(() => { publishSharedUnreadCount(0); });
            expect(container.querySelector('.mc-workbench-status-bell__badge')).toBeNull();
            unmount();
        } finally {
            publishSharedUnreadCount(0);
        }
    });

    it('keeps the popover open when focus moves from the line into the popover content', () => {
        vi.useFakeTimers();
        try {
            const { unmount } = renderStatus(baseCredits);
            const row = screen.getByTestId('workbench-status-row');
            const line = screen.getByTestId('workbench-status-line');
            const popover = screen.getByTestId('workbench-status-popover');
            const taskRow = screen.getByTestId('workbench-task-counts');

            fireEvent.mouseEnter(row);
            fireEvent.focus(line);
            fireEvent.blur(line, { relatedTarget: taskRow });
            // Focus lands inside the popover: the pending close must be cancelled.
            fireEvent.focus(taskRow);
            act(() => { vi.advanceTimersByTime(400); });
            expect(popover.dataset.open).toBe('true');
            unmount();
        } finally {
            vi.useRealTimers();
        }
    });
});

describe('SidebarSystemStatus devices popover', () => {
    it('portals the QR card out of the sidebar so the workbench cover cannot clip it', async () => {
        const { container } = renderStatus(baseCredits);
        const host = document.getElementById('App') || document.body;

        fireEvent.mouseEnter(screen.getByTestId('workbench-status-devices'));
        await waitFor(() => {
            expect(document.querySelector('[data-testid="workbench-status-devices-popover"]')?.getAttribute('data-open')).toBe('true');
        });

        const popover = document.querySelector('[data-testid="workbench-status-devices-popover"]');
        expect(popover?.parentElement).toBe(host);
        expect(container.contains(popover)).toBe(false);
    });

    it('renders the devices entry after the notification bell', () => {
        renderStatus(baseCredits);
        expect(screen.getByTestId('workbench-status-devices')).toBeTruthy();
    });

    it('opens the mobile QR + remote-connect popover on hover and hides the status card', async () => {
        renderStatus(baseCredits);
        fireEvent.mouseEnter(screen.getByTestId('workbench-status-devices'));

        await waitFor(() => {
            expect(document.querySelector('[data-testid="workbench-status-devices-popover"]')?.getAttribute('data-open')).toBe('true');
        });
        expect(screen.getByTestId('workbench-status-remote-connect-switch')).toBeTruthy();
        // The two popovers never stack.
        expect(document.querySelector('[data-testid="workbench-status-popover"]')?.getAttribute('data-open')).toBe('false');
        await waitFor(() => {
            expect(vi.mocked(CreateMobileAuthDesktopQRSession)).toHaveBeenCalled();
        });
    });

    it('persists the remote-connect switch through PatchConfigFields', async () => {
        renderStatus(baseCredits);
        fireEvent.mouseEnter(screen.getByTestId('workbench-status-devices'));
        await waitFor(() => {
            expect(document.querySelector('[data-testid="workbench-status-devices-popover"]')?.getAttribute('data-open')).toBe('true');
        });

        const toggle = screen.getByTestId('workbench-status-remote-connect-switch') as HTMLInputElement;
        expect(toggle.checked).toBe(true);
        fireEvent.click(toggle);

        await waitFor(() => {
            expect(vi.mocked(PatchConfigFields)).toHaveBeenCalledWith({ remote_device_connect_enabled: false });
        });
    });

    it('flags a disabled remote connect on the icon once config reports it', async () => {
        vi.mocked(LoadConfigForUI).mockResolvedValueOnce({ remote_device_connect_enabled: false } as any);
        renderStatus(baseCredits);

        await waitFor(() => {
            expect(screen.getByTestId('workbench-status-devices').getAttribute('data-remote-connect')).toBe('blocked');
        });
    });

    it('refreshes the mobile QR when the refresh button is clicked', async () => {
        vi.mocked(CreateMobileAuthDesktopQRSession).mockClear();
        renderStatus(baseCredits);
        fireEvent.mouseEnter(screen.getByTestId('workbench-status-devices'));
        await waitFor(() => {
            expect(document.querySelector('[data-testid="workbench-status-devices-popover"]')?.getAttribute('data-open')).toBe('true');
        });
        await waitFor(() => {
            expect(vi.mocked(CreateMobileAuthDesktopQRSession)).toHaveBeenCalledTimes(1);
        });

        fireEvent.click(screen.getByTestId('workbench-status-qr-refresh'));

        await waitFor(() => {
            expect(vi.mocked(CreateMobileAuthDesktopQRSession)).toHaveBeenCalledTimes(2);
        });
    });

    it('dismisses the devices popover with Escape and refocuses the icon', async () => {
        renderStatus(baseCredits);
        const icon = screen.getByTestId('workbench-status-devices');
        fireEvent.mouseEnter(icon);
        await waitFor(() => {
            expect(document.querySelector('[data-testid="workbench-status-devices-popover"]')?.getAttribute('data-open')).toBe('true');
        });

        fireEvent.keyDown(document, { key: 'Escape' });

        await waitFor(() => {
            expect(document.querySelector('[data-testid="workbench-status-devices-popover"]')?.getAttribute('data-open')).toBe('false');
        });
        expect(document.activeElement).toBe(icon);
    });

    it('shows the store numbers when the props are omitted, and keeps an explicit prop', () => {
        resetSidebarUsageForTests();
        setSidebarUsage({ ...EMPTY_SIDEBAR_USAGE, provider: 'Store Provider', total: 42 });
        setSidebarCredits({ ...baseCredits, remaining: 120, available: 120 });
        const { unmount } = render(
            <SidebarSystemStatus
                lang="zh-Hans"
                maclawLLMOnline={false}
                remoteActivationStatus={{ activated: false }}
                qqBotStatus=""
                telegramStatus=""
                weixinStatus=""
                lansengerStatus=""
                formatSidebarTokens={(value) => String(value)}
                formatSidebarHubExpiry={() => '05/06/26'}
                formatSidebarHubTotalCredits={(value) => String(value?.total ?? 0)}
                formatSidebarHubUsedCredits={(value) => String(value?.used ?? 0)}
                formatSidebarCredit={(value) => String(value)}
                unlimitedHubCreditText="无限"
                noHubAuthorizationText="无"
                openHubCreditsPage={vi.fn()}
                openServiceRedeemPage={vi.fn()}
                openLLMSettingsPage={vi.fn()}
                openIMSettingsPage={vi.fn()}
                openHubCardStorePage={vi.fn()}
            />,
        );
        expect(screen.getByText('Store Provider')).toBeTruthy();
        unmount();
        renderStatus(baseCredits);
        expect(screen.getByText('MaClaw官方')).toBeTruthy();
        expect(screen.queryByText('Store Provider')).toBeNull();
        resetSidebarUsageForTests();
    });

    it('skips mounting the pinned-message banner host when showPinnedBanner is false', () => {
        const eventsOn = vi.fn(() => () => {});
        const prevRuntime = (window as any).runtime;
        (window as any).runtime = { ...(prevRuntime || {}), EventsOn: eventsOn };
        try {
            const { unmount } = renderStatus(baseCredits, { showPinnedBanner: false });
            expect(screen.getByTestId('workbench-status-row')).toBeTruthy();
            expect(document.querySelector('.mc-pinned-banner')).toBeNull();
            expect(eventsOn).not.toHaveBeenCalledWith('notification:pinned', expect.any(Function));
            unmount();
        } finally {
            (window as any).runtime = prevRuntime;
        }
    });
});

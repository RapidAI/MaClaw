import { Suspense, type ChangeEvent, type Dispatch, type ReactNode, type SetStateAction, useEffect, useRef, useState } from 'react';
import type { ChatFontSizeDraftRef } from './useChatFontSizeCommit';
import { GetSettingsTabConfig } from '../../../wailsjs/go/main/App';
import { corelib, main } from '../../../wailsjs/go/models';
import {
    appConfigFromMergedPlain,
    configChangeEventHasPayload,
    configKeysUnchanged,
    mergeSettingsTabConfigSafe,
    settingsTabNeedsConfig,
    snapshotConfigFields,
} from '../../config/settingsTabConfig';
import { EVENT_MACLAW_CONFIG_CHANGED } from '../../constants/events';
import { resolveSettingsTabId, type SettingsTabId } from '../../config/settingsTabs';
import {
    AssetManagementPanel,
    ASRConfigPanel,
	DiarizationConfigPanel,
    EmbeddingConfigPanel,
    HubServiceRedeemPanel,
    KnowledgeSettingsPanel,
    LLMCacheSettingsPanel,
    LLMConfigPanel,
    MemoryManagementPanel,
    BotCatalogPanel,
    AgentGroupPanel,
    SharedPagesPanel,
    MigrationSettingsPanel,
    MISDataSettingsPanel,
    OCRConfigPanel,
    ProxySettingsPanel,
    ProgrammingToolsSettingsPanel,
    LatexSettingsPanel,
    SecurityPolicyPanel,
    SystemSettingsPanel,
    BubaoSettingsPanel,
    TTSConfigPanel,
    UISettingsPanel,
    UserDataSettingsPanel,
    VirtualEmployeeSettingsPanel,
    WebSearchConfigPanel,
    TokenBankPanel,
    PetSettingsPanel,
    FavoriteEmployeeSettingsPanel,
    PPTStylesSettingsPanel,
    PDFStylesSettingsPanel,
    IMSettingsPanel,
    EmailSettingsPanel,
    GitHubSettingsPanel,
    CloudAgentSettingsPanel,
    ThirdPartyAccessSettings,
    BuddySettingsSection,
} from '../../appLazyComponents';
import type { AssistantDarkSchemeId } from '../ai/assistantDarkSchemes';
import type { AssistantLightSchemeId } from '../ai/assistantLightSchemes';
import type { VirtualEmployeeEntry } from '../ai/VirtualEmployeeTab';
import { GeneralSettingsPanel } from './GeneralSettingsPanel';
import type { IMSubTab } from './IMSubTabs';
import { SettingsPanelErrorBoundary } from './SettingsPanelErrorBoundary';
import { SettingsPanelFallback } from './SettingsPanelFallback';

type AudioDeviceOption = {
    deviceId: string;
    label: string;
};

type AudioDevicesState = {
    inputs: AudioDeviceOption[];
    outputs: AudioDeviceOption[];
    labelsAvailable: boolean;
    requestLabels: () => void;
};

export type SettingsActiveContentProps = {
    settingsTab: SettingsTabId;
    lang: string;
    t: (key: string) => string;
    localizeText: (en: string, zhHans: string, zhHant: string) => string;
    config: corelib.AppConfig | null;
    setConfig: Dispatch<SetStateAction<corelib.AppConfig | null>>;
    onLanguageChange: (event: ChangeEvent<HTMLSelectElement>) => void;
    isWindows: boolean;
    patchConfigFields: (patch: Record<string, any>) => Promise<any>;
    onLLMStatusChange: (online: boolean, configured: boolean) => void;
    onProviderChanged?: () => void;
    onRequestIdentityVerification?: () => void;
    showToastMessage: (message: string, duration?: number) => void;
    /** Gift-claim code from a maclaw://credit/ link. Token Bank reads it when that tab opens. */
    tokenBankClaimCode?: string;
    /** Increments on every open so the same code is delivered again. */
    tokenBankClaimSeq?: number;
    /** Increments when the agent model menu asks for provider management; the LLM panel auto-opens that dialog. */
    llmProviderDialogAutoOpenSeq?: number;
    /** Increments when a feature link asks for the Pet Store; the pet panel auto-opens that dialog. */
    petStoreAutoOpenSeq?: number;
    memoryTraceFocus: { value: string; seq: number };
    imSubTab: IMSubTab;
    setImSubTab: Dispatch<SetStateAction<IMSubTab>>;
    imAuditPlatform: string | null;
    setIMAuditPlatform: Dispatch<SetStateAction<string | null>>;
    saveRemoteConfigField: (patch: Record<string, any>) => any;
    qqBotStatus: string;
    setQQBotStatus: Dispatch<SetStateAction<string>>;
    qqBotLocalMode: boolean;
    setQQBotLocalModeState: Dispatch<SetStateAction<boolean>>;
    telegramStatus: string;
    setTelegramStatus: Dispatch<SetStateAction<string>>;
    telegramLocalMode: boolean;
    setTelegramLocalModeState: Dispatch<SetStateAction<boolean>>;
    weixinStatus: string;
    setWeixinStatus: Dispatch<SetStateAction<string>>;
    weixinLocalMode: boolean;
    setWeixinLocalModeState: Dispatch<SetStateAction<boolean>>;
    thirdPartyGatewayStatus: string;
    setThirdPartyGatewayStatus: Dispatch<SetStateAction<string>>;
    thirdPartyGatewayLocalMode: boolean;
    setThirdPartyGatewayLocalModeState: Dispatch<SetStateAction<boolean>>;
    showLansenger: boolean;
    lansengerStatus: string;
    setLansengerStatus: Dispatch<SetStateAction<string>>;
    lansengerLocalMode: boolean;
    setLansengerLocalModeState: Dispatch<SetStateAction<boolean>>;
    weixinQRCode: string;
    setWeixinQRCode: Dispatch<SetStateAction<string>>;
    weixinQRLoading: boolean;
    setWeixinQRLoading: Dispatch<SetStateAction<boolean>>;
    weixinQRWaiting: boolean;
    setWeixinQRWaiting: Dispatch<SetStateAction<boolean>>;
    weixinQRError: string;
    setWeixinQRError: Dispatch<SetStateAction<string>>;
    qqBotQRCode: string;
    setQQBotQRCode: Dispatch<SetStateAction<string>>;
    qqBotQRLoading: boolean;
    setQQBotQRLoading: Dispatch<SetStateAction<boolean>>;
    qqBotQRWaiting: boolean;
    setQQBotQRWaiting: Dispatch<SetStateAction<boolean>>;
    qqBotQRError: string;
    setQQBotQRError: Dispatch<SetStateAction<string>>;
    veNavigationAvailable: boolean;
    desktopBotTabsAvailable: boolean;
    /** Hub 云端 Agent 开关；关着时 cloudAgent 页签重定向到 general。 */
    cloudAgentAvailable: boolean;
    veSettingsAuthorized: boolean;
    virtualEmployeeLayoutClassName: string;
    userFavoriteEmployeeIds: string[];
    veList: VirtualEmployeeEntry[];
    onAddFavoriteEmployee: (veId: string) => void;
    onRemoveFavoriteEmployee: (veId: string) => void;
    onReorderFavorites: (ids: string[]) => void;
    audioDevices: AudioDevicesState;
    uiZoom: number;
    setUiZoom: Dispatch<SetStateAction<number>>;
    uiZoomAuto: boolean;
    setUiZoomAuto: Dispatch<SetStateAction<boolean>>;
    disableAutoUIScaleTransform?: boolean;
    chatFontSize: number;
    setChatFontSize: Dispatch<SetStateAction<number>>;
    chatFontSizeDraftRef?: ChatFontSizeDraftRef;
    chatFontFamilyDraftRef?: { current: string | null };
    codingFontFamilyDraftRef?: { current: string | null };
    chatFontFamily?: string;
    setChatFontFamily?: (fontId: string) => void;
    codingFontFamily?: string;
    setCodingFontFamily?: (fontId: string) => void;
    darkSchemeId: AssistantDarkSchemeId;
    setDarkSchemeId: (id: AssistantDarkSchemeId) => void;
    lightSchemeId: AssistantLightSchemeId;
    setLightSchemeId: (id: AssistantLightSchemeId) => void;
    chatBubblesEnabled?: boolean;
    setChatBubblesEnabled?: (enabled: boolean) => void;
    chatBubblesDraftRef?: { current: boolean | null };
    /** 任务写文件后预览窗格自动弹出。关闭后文件仍进标签，但不再自动打开面板。 */
    previewAutoOpenEnabled?: boolean;
    setPreviewAutoOpenEnabled?: (enabled: boolean) => void;
    previewAutoOpenDraftRef?: { current: boolean | null };
    /** 开机品牌视频带声音播放。Omitted stays on. */
    bootIntroSoundEnabled?: boolean;
    setBootIntroSoundEnabled?: (enabled: boolean) => void;
    bootIntroSoundDraftRef?: { current: boolean | null };
};

function wrapPanel(className: string, children: ReactNode) {
    return <div className={className}>{children}</div>;
}

function appConfigFromMerged(merged: Record<string, any>): corelib.AppConfig {
    return appConfigFromMergedPlain(merged, (src) => new corelib.AppConfig(src)) as corelib.AppConfig;
}

/**
 * Renders only the active settings tab body.
 *
 * - Default "general" panels are eager (no Suspense) so opening Settings is never a
 *   blank lazy-chunk race — the common OEM intermittent blank.
 * - Other panels stay React.lazy; Suspense only wraps those so the rail stays visible.
 * - Active tab is resolved at render time so hidden tabs (e.g. virtualEmployee)
 *   never produce an empty body for a frame.
 */
export function SettingsActiveContent(props: SettingsActiveContentProps) {
    const {
        settingsTab,
        lang,
        t,
        localizeText,
        config,
        setConfig,
        onLanguageChange,
        isWindows,
        patchConfigFields,
        onLLMStatusChange,
        onProviderChanged,
        onRequestIdentityVerification,
        showToastMessage,
        tokenBankClaimCode,
        tokenBankClaimSeq,
        llmProviderDialogAutoOpenSeq,
        petStoreAutoOpenSeq,
        memoryTraceFocus,
        imSubTab,
        setImSubTab,
        imAuditPlatform,
        setIMAuditPlatform,
        saveRemoteConfigField,
        qqBotStatus,
        setQQBotStatus,
        qqBotLocalMode,
        setQQBotLocalModeState,
        telegramStatus,
        setTelegramStatus,
        telegramLocalMode,
        setTelegramLocalModeState,
        weixinStatus,
        setWeixinStatus,
        weixinLocalMode,
        setWeixinLocalModeState,
        thirdPartyGatewayStatus,
        setThirdPartyGatewayStatus,
        thirdPartyGatewayLocalMode,
        setThirdPartyGatewayLocalModeState,
        showLansenger,
        lansengerStatus,
        setLansengerStatus,
        lansengerLocalMode,
        setLansengerLocalModeState,
        weixinQRCode,
        setWeixinQRCode,
        weixinQRLoading,
        setWeixinQRLoading,
        weixinQRWaiting,
        setWeixinQRWaiting,
        weixinQRError,
        setWeixinQRError,
        qqBotQRCode,
        setQQBotQRCode,
        qqBotQRLoading,
        setQQBotQRLoading,
        qqBotQRWaiting,
        setQQBotQRWaiting,
        qqBotQRError,
        setQQBotQRError,
        veNavigationAvailable,
        desktopBotTabsAvailable,
        cloudAgentAvailable,
        veSettingsAuthorized,
        virtualEmployeeLayoutClassName,
        userFavoriteEmployeeIds,
        veList,
        onAddFavoriteEmployee,
        onRemoveFavoriteEmployee,
        onReorderFavorites,
        audioDevices,
        uiZoom,
        setUiZoom,
        uiZoomAuto,
        setUiZoomAuto,
        disableAutoUIScaleTransform,
        chatFontSize,
        setChatFontSize,
        chatFontSizeDraftRef,
        chatFontFamilyDraftRef,
        codingFontFamilyDraftRef,
        chatFontFamily,
        setChatFontFamily,
        codingFontFamily,
        setCodingFontFamily,
        darkSchemeId,
        setDarkSchemeId,
        lightSchemeId,
        setLightSchemeId,
        chatBubblesEnabled,
        setChatBubblesEnabled,
        chatBubblesDraftRef,
        previewAutoOpenEnabled,
        setPreviewAutoOpenEnabled,
        previewAutoOpenDraftRef,
        bootIntroSoundEnabled,
        setBootIntroSoundEnabled,
        bootIntroSoundDraftRef,
    } = props;

    // Resolve before switch so invalid / currently-hidden tabs never paint an empty body.
    const activeTab = resolveSettingsTabId(settingsTab, {
        hideVirtualEmployee: !veNavigationAvailable,
        hideDesktopBotTabs: !desktopBotTabsAvailable,
        hideCloudAgent: !cloudAgentAvailable,
    });

    // Per-tab fine-grained DTO: merge only the keys this panel needs (backend
    // GetSettingsTabConfig). Avoids re-shipping full AppConfig on every tab switch.
    // If global config is already warm, keep painting panels; only block when null.
    // Per-mount cache: revisit of the same tab skips a redundant bridge call.
    // On EVENT_MACLAW_CONFIG_CHANGED:
    //   - with payload: saver already setConfig(full); clear other tabs, keep active warm
    //   - signal-only (empty detail): force active tab re-fetch
    const tabNeedsConfig = settingsTabNeedsConfig(activeTab);
    const tabFetchGen = useRef(0);
    const loadedTabsRef = useRef<Set<string>>(new Set());
    const configRef = useRef(config);
    configRef.current = config;
    const activeTabRef = useRef(activeTab);
    activeTabRef.current = activeTab;
    const [tabCacheEpoch, setTabCacheEpoch] = useState(0);

    useEffect(() => {
        const invalidate = (ev: Event) => {
            const detail = (ev as CustomEvent).detail;
            // Savers dispatch full config as detail after setConfig. Clear other tabs
            // so they re-fetch on visit, but keep active warm and avoid epoch bump
            // (epoch bump would re-run the fetch effect and re-render for nothing).
            if (configChangeEventHasPayload(detail) && configRef.current) {
                const tab = activeTabRef.current;
                loadedTabsRef.current.clear();
                if (settingsTabNeedsConfig(tab)) {
                    loadedTabsRef.current.add(tab);
                }
                return;
            }
            // Signal-only invalidation: force active tab re-fetch.
            loadedTabsRef.current.clear();
            setTabCacheEpoch((n) => n + 1);
        };
        window.addEventListener(EVENT_MACLAW_CONFIG_CHANGED, invalidate);
        return () => window.removeEventListener(EVENT_MACLAW_CONFIG_CHANGED, invalidate);
    }, []);

    useEffect(() => {
        if (!settingsTabNeedsConfig(activeTab)) {
            return;
        }
        // Same tab already merged this mount — skip (user edits stay local until save).
        if (loadedTabsRef.current.has(activeTab) && configRef.current) {
            return;
        }
        let cancelled = false;
        const gen = ++tabFetchGen.current;
        const snapshot = snapshotConfigFields(configRef.current as unknown as Record<string, any>);
        void GetSettingsTabConfig(activeTab)
            .then((partial) => {
                if (cancelled || gen !== tabFetchGen.current) return;
                loadedTabsRef.current.add(activeTab);
                if (!partial || typeof partial !== 'object' || Object.keys(partial).length === 0) {
                    // Cold start with empty DTO: still unblock the panel shell.
                    if (!configRef.current) {
                        setConfig((prev) => prev ?? new corelib.AppConfig({ projects: [] }));
                    }
                    return;
                }
                // Safe merge: do not overwrite keys the user edited after fetch started.
                // Skip setConfig entirely when DTO agrees with current state (no re-render).
                setConfig((prev) => {
                    const merged = mergeSettingsTabConfigSafe(prev as any, partial, snapshot);
                    if (configKeysUnchanged(prev as any, merged, Object.keys(partial))) {
                        return prev as corelib.AppConfig;
                    }
                    return appConfigFromMerged(merged);
                });
            })
            .catch((err) => {
                if (cancelled || gen !== tabFetchGen.current) return;
                console.error(`GetSettingsTabConfig(${activeTab}) failed:`, err);
                // Avoid permanent "Loading settings…" when global config never arrived.
                if (!configRef.current) {
                    setConfig((prev) => prev ?? new corelib.AppConfig({ projects: [] }));
                }
            });
        return () => {
            cancelled = true;
        };
    }, [activeTab, setConfig, tabCacheEpoch]); // eslint-disable-line react-hooks/exhaustive-deps -- tab change or cache invalidate

    const renderGeneral = () => wrapPanel('settings-content settings-content--stacked', (
        <GeneralSettingsPanel
            config={config}
            setConfig={setConfig}
            lang={lang}
            t={t}
            onLanguageChange={onLanguageChange}
        />
    ));

    // Never mount config-backed panels without a config object (pet uses config!).
    // Keep the shell after a failed cold-start fetch instead of crashing.
    if (!config && tabNeedsConfig) {
        return (
            <SettingsPanelFallback
                message={localizeText('Loading settings…', '\u6b63\u5728\u52a0\u8f7d\u8bbe\u7f6e\u2026', '\u6b63\u5728\u8f09\u5165\u8a2d\u5b9a\u2026')}
            />
        );
    }

    // Eager path: opening Settings lands here most of the time — no lazy suspend.
    if (activeTab === 'general') {
        return (
            <SettingsPanelErrorBoundary lang={lang} resetKey="general">
                {renderGeneral()}
            </SettingsPanelErrorBoundary>
        );
    }

    let body: ReactNode = null;
    switch (activeTab) {
        case 'searchEngine':
            body = wrapPanel('settings-content settings-panel', <WebSearchConfigPanel lang={lang} />);
            break;
        case 'pet':
            body = wrapPanel('settings-content settings-panel', (
                <PetSettingsPanel
                    config={config!}
                    lang={lang}
                    setConfig={setConfig}
                    patchConfig={patchConfigFields}
                    autoOpenPetStoreSeq={petStoreAutoOpenSeq}
                />
            ));
            break;
        case 'proxy':
            body = wrapPanel('settings-content', (
                <ProxySettingsPanel
                    config={config}
                    setConfig={setConfig}
                    isWindows={isWindows}
                    lang={lang}
                    t={t}
                    showToastMessage={showToastMessage}
                />
            ));
            break;
        case 'programmingTools':
            body = <ProgrammingToolsSettingsPanel config={config} setConfig={setConfig} lang={lang} />;
            break;
        case 'latex':
            body = <LatexSettingsPanel lang={lang} />;
            break;
        case 'llm':
            body = wrapPanel('settings-content settings-panel', (
                <LLMConfigPanel
                    lang={lang}
                    codexModels={config?.codex?.models}
                    onStatusChange={onLLMStatusChange}
                    onProviderChanged={onProviderChanged}
                    onRequestIdentityVerification={onRequestIdentityVerification}
                    autoOpenProviderDialogSeq={llmProviderDialogAutoOpenSeq}
                    cloudAgentAvailable={cloudAgentAvailable}
                />
            ));
            break;
        case 'llmCache':
            body = wrapPanel('settings-content settings-panel', (
                <LLMCacheSettingsPanel config={config} setConfig={setConfig} lang={lang} showToastMessage={showToastMessage} />
            ));
            break;
        case 'pptStyles':
            body = wrapPanel('settings-content settings-panel', <PPTStylesSettingsPanel lang={lang} />);
            break;
        case 'pdfStyles':
            body = wrapPanel('settings-content settings-panel', <PDFStylesSettingsPanel lang={lang} />);
            break;
        case 'redeem':
            body = wrapPanel('settings-content settings-panel', <HubServiceRedeemPanel lang={lang} />);
            break;
        case 'memory':
            body = wrapPanel('settings-content settings-panel', (
                <MemoryManagementPanel lang={lang} traceFocus={memoryTraceFocus} />
            ));
            break;
        case 'userData':
            body = wrapPanel('settings-content settings-panel', (
                <UserDataSettingsPanel
                    lang={lang}
                    config={config}
                    setConfig={setConfig}
                    showToastMessage={showToastMessage}
                />
            ));
            break;
        case 'botCatalog':
            body = wrapPanel('settings-content settings-panel', (
                <BotCatalogPanel lang={lang} />
            ));
            break;
        case 'agentGroup':
            body = wrapPanel('settings-content settings-panel', (
                <AgentGroupPanel lang={lang} />
            ));
            break;
        case 'sharedPages':
            body = wrapPanel('settings-content settings-panel', (
                <SharedPagesPanel lang={lang} />
            ));
            break;
        case 'knowledge':
            body = wrapPanel('settings-content settings-panel', (
                <KnowledgeSettingsPanel lang={lang} showToastMessage={showToastMessage} />
            ));
            break;
        case 'misData':
            body = wrapPanel('settings-content settings-panel', <MISDataSettingsPanel lang={lang} />);
            break;
        case 'embedding':
            body = wrapPanel('settings-content settings-content--stacked', (
                <>
                    <EmbeddingConfigPanel lang={lang} />
                    <ASRConfigPanel lang={lang} />
					<DiarizationConfigPanel lang={lang} />
                    <OCRConfigPanel lang={lang} />
                    <TTSConfigPanel lang={lang} />
                </>
            ));
            break;
        case 'im':
            body = (
                <IMSettingsPanel
                    config={config}
                    setConfig={setConfig}
                    lang={lang}
                    imSubTab={imSubTab}
                    setImSubTab={setImSubTab}
                    imAuditPlatform={imAuditPlatform}
                    setIMAuditPlatform={setIMAuditPlatform}
                    saveRemoteConfigField={saveRemoteConfigField}
                    showToastMessage={showToastMessage}
                    qqBotStatus={qqBotStatus}
                    setQQBotStatus={setQQBotStatus}
                    qqBotLocalMode={qqBotLocalMode}
                    setQQBotLocalModeState={setQQBotLocalModeState}
                    telegramStatus={telegramStatus}
                    setTelegramStatus={setTelegramStatus}
                    telegramLocalMode={telegramLocalMode}
                    setTelegramLocalModeState={setTelegramLocalModeState}
                    weixinStatus={weixinStatus}
                    setWeixinStatus={setWeixinStatus}
                    weixinLocalMode={weixinLocalMode}
                    setWeixinLocalModeState={setWeixinLocalModeState}
                    thirdPartyGatewayStatus={thirdPartyGatewayStatus}
                    setThirdPartyGatewayStatus={setThirdPartyGatewayStatus}
                    thirdPartyGatewayLocalMode={thirdPartyGatewayLocalMode}
                    setThirdPartyGatewayLocalModeState={setThirdPartyGatewayLocalModeState}
                    showLansenger={showLansenger}
                    lansengerStatus={lansengerStatus}
                    setLansengerStatus={setLansengerStatus}
                    lansengerLocalMode={lansengerLocalMode}
                    setLansengerLocalModeState={setLansengerLocalModeState}
                    weixinQRCode={weixinQRCode}
                    setWeixinQRCode={setWeixinQRCode}
                    weixinQRLoading={weixinQRLoading}
                    setWeixinQRLoading={setWeixinQRLoading}
                    weixinQRWaiting={weixinQRWaiting}
                    setWeixinQRWaiting={setWeixinQRWaiting}
                    weixinQRError={weixinQRError}
                    setWeixinQRError={setWeixinQRError}
                    qqBotQRCode={qqBotQRCode}
                    setQQBotQRCode={setQQBotQRCode}
                    qqBotQRLoading={qqBotQRLoading}
                    setQQBotQRLoading={setQQBotQRLoading}
                    qqBotQRWaiting={qqBotQRWaiting}
                    setQQBotQRWaiting={setQQBotQRWaiting}
                    qqBotQRError={qqBotQRError}
                    setQQBotQRError={setQQBotQRError}
                />
            );
            break;
        case 'email':
            body = <EmailSettingsPanel lang={lang} />;
            break;
        case 'github':
            body = wrapPanel('settings-content settings-panel', (
                <GitHubSettingsPanel
                    config={config}
                    lang={lang}
                    saveRemoteConfigField={saveRemoteConfigField}
                    showToastMessage={showToastMessage}
                />
            ));
            break;
        case 'cloudAgent':
            body = wrapPanel('settings-content settings-panel', (
                <CloudAgentSettingsPanel lang={lang} showToastMessage={showToastMessage} />
            ));
            break;
        case 'tokenBank':
            body = (
                <TokenBankPanel
                    lang={lang}
                    showToastMessage={showToastMessage}
                    initialClaimCode={tokenBankClaimCode}
                    initialClaimSeq={tokenBankClaimSeq}
                    onRequestVerification={onRequestIdentityVerification}
                />
            );
            break;
        case 'security':
            body = wrapPanel('settings-content settings-panel', (
                <SecurityPolicyPanel config={config} saveRemoteConfigField={saveRemoteConfigField} lang={lang} />
            ));
            break;
        case 'migration':
            body = wrapPanel('settings-content', (
                <MigrationSettingsPanel lang={lang} showToastMessage={showToastMessage} />
            ));
            break;
        case 'virtualEmployee':
            body = wrapPanel('settings-content settings-panel settings-content--virtual-employee', (
                <div className={virtualEmployeeLayoutClassName}>
                    {veSettingsAuthorized && (
                        <div className="settings-ve-section settings-ve-section--primary">
                            <VirtualEmployeeSettingsPanel remoteMachineId={config?.remote_machine_id || ''} lang={lang} />
                        </div>
                    )}
                    <div className="settings-ve-section settings-ve-section--side">
                        <FavoriteEmployeeSettingsPanel
                            favoriteEmployeeIds={userFavoriteEmployeeIds}
                            veList={veList}
                            onAdd={onAddFavoriteEmployee}
                            onRemove={onRemoveFavoriteEmployee}
                            onReorder={onReorderFavorites}
                            lang={lang}
                        />
                    </div>
                </div>
            ));
            break;
        case 'system':
            body = wrapPanel('settings-content', (
                <SystemSettingsPanel
                    config={config}
                    setConfig={setConfig}
                    lang={lang}
                    audioDevices={audioDevices}
                    saveRemoteConfigField={saveRemoteConfigField}
                    showToastMessage={showToastMessage}
                />
            ));
            break;
        case 'bubao':
            body = wrapPanel('settings-content', (
                <BubaoSettingsPanel
                    config={config}
                    lang={lang}
                    saveRemoteConfigField={saveRemoteConfigField}
                />
            ));
            break;
        case 'hardware':
            body = wrapPanel('settings-content settings-panel', (
                <div className="settings-hardware-stack">
                    <ThirdPartyAccessSettings
                        config={config}
                        setConfig={setConfig}
                        lang={lang}
                        saveRemoteConfigField={saveRemoteConfigField}
                        showToastMessage={showToastMessage}
                        setIMAuditPlatform={setIMAuditPlatform}
                        thirdPartyGatewayStatus={thirdPartyGatewayStatus}
                        setThirdPartyGatewayStatus={setThirdPartyGatewayStatus}
                        thirdPartyGatewayLocalMode={thirdPartyGatewayLocalMode}
                        setThirdPartyGatewayLocalModeState={setThirdPartyGatewayLocalModeState}
                        mode="hardware"
                    />
                    <BuddySettingsSection lang={lang} />
                </div>
            ));
            break;
        case 'assetManagement':
            body = wrapPanel('settings-content settings-panel', <AssetManagementPanel lang={lang} />);
            break;
        case 'ui':
            body = wrapPanel('settings-content', (
                <UISettingsPanel
                    config={config}
                    lang={lang}
                    t={t}
                    uiZoom={uiZoom}
                    setUiZoom={setUiZoom}
                    uiZoomAuto={uiZoomAuto}
                    setUiZoomAuto={setUiZoomAuto}
                    disableAutoUIScaleTransform={disableAutoUIScaleTransform}
                    chatFontSize={chatFontSize}
                    setChatFontSize={setChatFontSize}
                    chatFontSizeDraftRef={chatFontSizeDraftRef}
                    chatFontFamilyDraftRef={chatFontFamilyDraftRef}
                    codingFontFamilyDraftRef={codingFontFamilyDraftRef}
                    chatFontFamily={chatFontFamily}
                    setChatFontFamily={setChatFontFamily}
                    codingFontFamily={codingFontFamily}
                    setCodingFontFamily={setCodingFontFamily}
                    darkSchemeId={darkSchemeId}
                    setDarkSchemeId={setDarkSchemeId}
                    lightSchemeId={lightSchemeId}
                    setLightSchemeId={setLightSchemeId}
                    chatBubblesEnabled={chatBubblesEnabled}
                    setChatBubblesEnabled={setChatBubblesEnabled}
                    chatBubblesDraftRef={chatBubblesDraftRef}
                    previewAutoOpenEnabled={previewAutoOpenEnabled}
                    setPreviewAutoOpenEnabled={setPreviewAutoOpenEnabled}
                    previewAutoOpenDraftRef={previewAutoOpenDraftRef}
                    bootIntroSoundEnabled={bootIntroSoundEnabled}
                    setBootIntroSoundEnabled={setBootIntroSoundEnabled}
                    bootIntroSoundDraftRef={bootIntroSoundDraftRef}
                />
            ));
            break;
        default:
            // Never paint an empty settings body — fall back to the eager general panel.
            body = renderGeneral();
            break;
    }

    // Defensive: if a branch forgot to assign body, still show general (never blank).
    if (!body) body = renderGeneral();

    return (
        <SettingsPanelErrorBoundary lang={lang} resetKey={activeTab}>
            <Suspense
                fallback={
                    <SettingsPanelFallback
                        message={localizeText('Loading settings…', '\u6b63\u5728\u52a0\u8f7d\u8bbe\u7f6e\u2026', '\u6b63\u5728\u8f09\u5165\u8a2d\u5b9a\u2026')}
                    />
                }
            >
                {body}
            </Suspense>
        </SettingsPanelErrorBoundary>
    );
}

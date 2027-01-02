import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { localizeText } from '../../i18n';
import { FetchCodeGenModels, FetchProviderModels, GetHubLLMServiceStatus, GetMaclawAgentMaxIterations, GetMaclawLLMProfilePanelState, GetMaclawLLMProviders, GetMaclawLLMThinkingMode, GetSubAgentConcurrency, ImportExternalAgents, SaveMaclawLLMProfiles, SaveMaclawLLMProviders, SetMaclawAgentMaxIterations, SetMaclawLLMThinkingMode, SetSubAgentConcurrency, StartOpenCodeZenLogin, TestAndSaveMaclawLLMProviders } from '../../../wailsjs/go/main/App';
import { corelib } from '../../../wailsjs/go/models';
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import { colors } from "./styles";
import { HUB_SERVICE_PROVIDER_NAME, KNOWN_OPENAI_ENDPOINTS, LLM_CONFIG_LOAD_TIMEOUT_MS, NONE_PROVIDER, canQueryOpenAIOrganizationCosts, formatProviderTestError, formatProviderTestErrorOrFallback, hubCreditGrants, hubOfficialStatus, inputStyle, isACPProvider, isOpenCodeProvider, isLocalImportProvider, isProviderTestCancelMessage, labelStyle, listProviderModelsForShare, mergeFetchedProviderModels, nextProviderModelChoices, probeProviderModelForShare, providerModelChoices, quickFillModelCatalog, readonlyStyle, withTimeout, type HubLLMServiceStatus, type LLMProvider } from "./LLMConfigPanelShared";
import { UsageDisplay } from "./UsageDisplay";
import { TokenUsagePanel } from "./TokenUsagePanel";
import { cancelNamedProviderOAuth, completeDevinPastedToken, promptKimiCodeDeviceLogin, runCodeGenSSOLogin, runProviderOAuthLogin } from "./providerOAuth";
import { AgentShareLogo, isCursorProvider, isDevEcoProvider, isGeminiUltraProvider, isKimiCodeProvider, isLobsterAIProvider, isMiniMaxCodeProvider, isQoderProvider, isTraeProvider, isWorkBuddyProvider, PROVIDER_LOGOS, providerNameForModelFetch } from "./providerLogos";
import { presetProviderDisplayName } from "./presetProviderLabel";
import { localizeModelNote } from "../../config/providerCatalog";
import { useDialog } from "../CustomDialog";
import { KNOWN_USER_AGENTS, withLiveAgentType } from "./userAgent";
import { useCustomUserAgentField } from "./useCustomUserAgentField";
import { useProviderDialogDeepLink } from "./useProviderDialogDeepLink";
import { ProviderModelCombobox } from "./ProviderModelCombobox";
import { useSafeBackdropDismiss } from "../../hooks/useSafeBackdropDismiss";
import { MobileQRCodeDialog } from "./MobileQRCodeDialog";
import { MoAConfigSection } from "./MoAConfigSection";
import { LLMConfigToast, type LLMConfigToastData } from "./LLMConfigToast";
import { LLMProfileAssignments } from "./LLMProfileAssignments";
import { LLMConfigProviderLimitsFields } from "./LLMConfigProviderLimitsFields";
import { LLMConfigDialogFooter } from "./LLMConfigDialogFooter";
import { LLMMaxIterationsCard, LLMSubAgentConcurrencyCard, LLMThinkingModeCard, type ThinkingLevel } from "./LLMPanelTuningCards";
import { LLMConfigApiKeyFields } from "./LLMConfigApiKeyFields";
import { LLMConfigCodeGenSSOFields } from "./LLMConfigCodeGenSSOFields";
import { LLMConfigOAuthFields } from "./LLMConfigOAuthFields";
import { LLMConfigHubOfficialCard } from "./LLMConfigHubOfficialCard";
import { ACPProviderDiscoveryPicker, LLMConfigACPFields } from "./LLMConfigACPFields";
import { hubCapabilityModelOptions } from "../../utils/capabilityModelLabel";
import { isProviderShareExcluded, LLMConfigProviderShareHeading, TokenBankShareChipButton } from "./TokenBankShareChipButton";
import { agentProviderSwitchConfirmCopy, agentProviderSwitchPlan, type AgentProviderSwitchPlan, type AgentProviderSwitchTarget } from "./agentProviderSwitchOffer";
import { cancelOrRemoveAgentShareConsumer, requestAgentShare, syncAgentShareConsumers } from "../../utils/agentShareApi";
import { AgentShareRefreshButton, mergeAgentShareProviders } from "./AgentShareRefreshButton";
import { currentBotAccessEnabled, subscribeBotGrant } from "../bots/botOpenGate";

interface Props {
    lang?: string;
    codexModels?: unknown[];
    onStatusChange?: (online: boolean, configured: boolean) => void;
    onProviderChanged?: () => void;
    onRequestIdentityVerification?: () => void;
    /** Increments when a deep link (agent model menu) requests provider management. */
    autoOpenProviderDialogSeq?: number;
    /** Hub 云端 Agent tenant switch; off (default) hides the 云端 Agent model row. */
    cloudAgentAvailable?: boolean;
}

export function LLMConfigPanel({ lang, onStatusChange, onProviderChanged, onRequestIdentityVerification, autoOpenProviderDialogSeq = 0, cloudAgentAvailable = false }: Props) {
    const { showAlert, showConfirm, showPrompt } = useDialog();
    const [mbotEnabled, setMbotEnabled] = useState<boolean>(() => currentBotAccessEnabled());
    useEffect(() => {
        setMbotEnabled(currentBotAccessEnabled());
        return subscribeBotGrant(enabled => setMbotEnabled(enabled));
    }, []);
    const [providers, setProviders] = useState<LLMProvider[]>([]);
    const [currentName, setCurrentName] = useState(NONE_PROVIDER);
    // Keep the assignment-specific provider directory synchronized with a
    // successful Provider management Test & Save. Wails events remain useful
    // for other surfaces, but must not be the only refresh mechanism here.
    const [providerListRevision, setProviderListRevision] = useState(0);
    // Set only after the user agrees to move the just-saved provider onto the
    // agent assignment. The assignment panel applies it as a draft and asks
    // for a model plus an explicit save.
    const [agentProviderSwitch, setAgentProviderSwitch] = useState<AgentProviderSwitchTarget | null>(null);
    const agentProviderSwitchTokenRef = useRef(0);
    // An empty list is valid data. Track readiness separately so a slow local
    // config read is never rendered as if the user selected "None".
    const [providerListReady, setProviderListReady] = useState(false);
    const [providerListLoading, setProviderListLoading] = useState(true);
    const [providerListError, setProviderListError] = useState<string | null>(null);
    const [providerLoadSlow, setProviderLoadSlow] = useState(false);
    const [maxIter, setMaxIter] = useState(0);
    const [subAgentConc, setSubAgentConc] = useState(2);
    const [thinkingMode, setThinkingMode] = useState<ThinkingLevel>("auto");
    const [thinkingModeSaving, setThinkingModeSaving] = useState(false);
    const thinkingModeSavingRef = useRef(false);
    const [thinkingModeError, setThinkingModeError] = useState<string | null>(null);
    const [hubServiceStatus, setHubServiceStatus] = useState<HubLLMServiceStatus | null>(null);

    const [dlgOpen, setDlgOpen] = useState(false);
    // Bumped when quick-fill replaces the selected provider, so an uncommitted
    // User-Agent draft cannot be saved over the filled identity.
    const [uaEditEpoch, setUaEditEpoch] = useState(0);
    const [dlgProviders, setDlgProviders] = useState<LLMProvider[]>([]);
    const [dlgSelectedIdx, setDlgSelectedIdx] = useState<number | null>(null);
    const [dlgHubSelected, setDlgHubSelected] = useState(false);
    // A locally imported current provider also produces a "nothing selected"
    // dialog state, but that must not light up the None chip before the user
    // picked it: the assistant is still configured with the import.
    const [dlgNonePicked, setDlgNonePicked] = useState(false);
    const [dlgHubModel, setDlgHubModel] = useState("");
    const [dlgSaving, setDlgSaving] = useState(false);
    const [dlgTestResult, setDlgTestResult] = useState<{ ok: boolean; msg: string; retryable?: boolean } | null>(null);
    // 高级参数默认收起，把登录/认证区留在首屏；只手动展开。
    const [dlgAdvancedOpen, setDlgAdvancedOpen] = useState(false);
    const [dlgToast, setDlgToast] = useState<LLMConfigToastData | null>(null);
    const [dlgDirty, setDlgDirty] = useState(false);
    const [agentShareSyncing, setAgentShareSyncing] = useState(false);
    const agentShareSyncingRef = useRef(false);
    const dlgDirtyRef = useRef(false);
    dlgDirtyRef.current = dlgDirty;
    const [dlgTested, setDlgTested] = useState(false);
    const [oauthBusy, setOauthBusy] = useState(false);
    const [oauthHint, setOauthHint] = useState("");
    const oauthHintAttemptRef = useRef(0);
    const oauthAttemptRef = useRef(0);
    const [codegenModels, setCodegenModels] = useState<{id: string; name: string}[]>([]);
    const [codegenModelsFetching, setCodegenModelsFetching] = useState(false);
    const [providerModels, setProviderModels] = useState<{id: string; name: string}[]>([]);
    const [providerModelsFetching, setProviderModelsFetching] = useState(false);
    const [providerModelsError, setProviderModelsError] = useState<string | null>(null);
    const [providerModelListOpen, setProviderModelListOpen] = useState(false);
    const [qrDialogOpen, setQrDialogOpen] = useState(false);
    const [importingAgents, setImportingAgents] = useState(false);
    const importingAgentsRef = useRef(false);
    const [openCodeLoginBusy, setOpenCodeLoginBusy] = useState(false);
    const openCodeLoginBusyRef = useRef(false);
    const [openCodeKeyFocusNonce, setOpenCodeKeyFocusNonce] = useState(0);
    const dlgOpenRef = useRef(dlgOpen);
    dlgOpenRef.current = dlgOpen;
    const dlgProvidersRef = useRef(dlgProviders);
    dlgProvidersRef.current = dlgProviders;
    const loadSeqRef = useRef(0);
    const hubStatusSeqRef = useRef(0);
    const fetchModelsSeqRef = useRef(0);

    const t = useCallback((en: string, zhHans: string, zhHant: string = zhHans) =>
        localizeText(lang, en, zhHans, zhHant), [lang]);

    const refreshProviderList = useCallback(async (): Promise<LLMProvider[] | null> => {
        const data = await GetMaclawLLMProviders();
        if (!Array.isArray(data?.providers)) return null;
        const fresh = data.providers.map((provider: LLMProvider) => ({ ...provider }));
        setDlgProviders(fresh);
        setProviders(fresh.map((provider: LLMProvider) => ({ ...provider })));
        setCurrentName(data.current || NONE_PROVIDER);
        return fresh;
    }, []);

    const cancelActiveOAuth = useCallback((providerName?: string) => {
        oauthAttemptRef.current += 1;
        cancelNamedProviderOAuth(providerName);
        setOauthBusy(false);
    }, []);

    const loadHubServiceStatus = useCallback(async () => {
        const statusSeq = ++hubStatusSeqRef.current;
        try {
            const status = await GetHubLLMServiceStatus() as HubLLMServiceStatus;
            if (statusSeq !== hubStatusSeqRef.current) return;
            setHubServiceStatus(status || null);
        } catch {
            if (statusSeq !== hubStatusSeqRef.current) return;
            setHubServiceStatus(null);
        }
    }, []);

    const applyProviderList = useCallback((data: unknown) => {
        const result = data as { providers?: LLMProvider[]; current?: string } | null | undefined;
        if (!Array.isArray(result?.providers)) {
            throw new Error("provider list is unavailable");
        }
        setProviders(result.providers.map(provider => ({ ...provider })));
        setCurrentName(result.current || NONE_PROVIDER);
        setProviderListReady(true);
        setProviderListLoading(false);
        setProviderListError(null);
        setProviderLoadSlow(false);
        void loadHubServiceStatus();
    }, [loadHubServiceStatus]);

    const saveThinkingMode = useCallback(async (mode: ThinkingLevel) => {
        if (thinkingModeSavingRef.current || mode === thinkingMode) return;
        const previous = thinkingMode;
        thinkingModeSavingRef.current = true;
        setThinkingMode(mode);
        setThinkingModeSaving(true);
        setThinkingModeError(null);
        try {
            await SetMaclawLLMThinkingMode(mode);
        } catch {
            setThinkingMode(previous);
            setThinkingModeError(t(
                "Couldn't save the reasoning setting. Check the connection and try again.",
                "推理设置未能保存。请检查连接后重试。",
            ));
        } finally {
            thinkingModeSavingRef.current = false;
            setThinkingModeSaving(false);
        }
    }, [t, thinkingMode]);

    const handleOAuthLogin = useCallback(async () => {
        const oauthAttempt = ++oauthAttemptRef.current;
        const currentProvider = dlgSelectedIdx !== null ? dlgProviders[dlgSelectedIdx] : undefined;
        const providerName = currentProvider?.name || "OpenAI";
        setOauthBusy(true);
        setDlgTestResult(null);
        try {
            const loginMessage = await runProviderOAuthLogin({
                providerName,
                oauthClientId: currentProvider?.oauth_client_id || "",
                oauthClientSecret: currentProvider?.oauth_client_secret || "",
                t,
                showPrompt,
                onDeviceHint: hint => {
                    // The device code must be on screen while the wait runs,
                    // or the user cannot finish the browser login at all. A
                    // cancelled or superseded attempt must never paint its
                    // dead code over the live attempt's hint.
                    if (oauthAttempt !== oauthAttemptRef.current) return;
                    oauthHintAttemptRef.current = oauthAttempt;
                    setOauthHint(hint);
                },
                setTestResult: setDlgTestResult,
            });
            // `null` = the user cancelled mid-flow; a superseded attempt must
            // never touch the live attempt's state either.
            if (loginMessage === null || oauthAttempt !== oauthAttemptRef.current) return;

            const fresh = await refreshProviderList();
            if (fresh) {
                // Authentication and model connectivity are separate states.
                // The backend keeps OAuth providers out of profile assignments
                // until a real model probe has persisted this flag.
                const authenticatedProvider = fresh.find((p: LLMProvider) => p.name === providerName);
                const connectionVerified = !!authenticatedProvider?.connection_test_passed;
                loadHubServiceStatus().catch(() => {});
                const oaIdx = fresh.findIndex((p: LLMProvider) => p.name === providerName);
                if (oaIdx >= 0) setDlgSelectedIdx(oaIdx);
                setDlgDirty(!connectionVerified);
                setDlgTested(connectionVerified);
                onStatusChange?.(true, true);
                onProviderChanged?.();
                if (!connectionVerified) {
                    if (providerName === "Devin") {
                        setDlgTestResult({
                            ok: true,
                            msg: loginMessage || t(
                                "Devin login successful. Fetch and choose a model before chatting.",
                                "Devin 登录成功。对话前请先获取并选择模型。",
                            ),
                        });
                        return;
                    }
                    setDlgTestResult({
                        // Credentials are saved, but the provider is not yet
                        // assignable. This is an actionable warning, not a
                        // failed OAuth login.
                        ok: true,
                        retryable: true,
                        msg: t(
                            "OAuth authenticated, but the model connection is not verified. Click Test & Save to retry.",
                            "OAuth 已认证，但模型连接尚未验证。请点击“检测并保存”重试。",
                        ),
                    });
                    return;
                }
                setProviderListRevision(revision => revision + 1);
                setDlgTestResult({
                    ok: true,
                    msg: loginMessage || t("OAuth login successful", "OAuth 登录成功"),
                });
                setTimeout(() => setDlgOpen(false), 1200);
            }
        } catch (e) {
            if (oauthAttempt !== oauthAttemptRef.current) return;
            setDlgTestResult({ ok: false, msg: String(e) });
        } finally {
            if (oauthAttempt === oauthAttemptRef.current) {
                setOauthBusy(false);
            }
            if (oauthHintAttemptRef.current === oauthAttempt) {
                setOauthHint("");
            }
        }
    }, [t, dlgProviders, dlgSelectedIdx, onStatusChange, onProviderChanged, loadHubServiceStatus, refreshProviderList, showPrompt]);

    // CodeGen enterprise SSO uses the cancellable local callback flow.
    const handleCodeGenSSOLogin = useCallback(async () => {
        const ssoAttempt = ++oauthAttemptRef.current;
        setOauthBusy(true);
        setDlgTestResult(null);
        try {
            const info = await runCodeGenSSOLogin();
            if (ssoAttempt !== oauthAttemptRef.current) return;
            const fresh = await refreshProviderList();
            if (ssoAttempt !== oauthAttemptRef.current) return;
            const cgIdx = fresh ? fresh.findIndex((p: LLMProvider) => p.name === "CodeGen") : -1;
            const cgProvider = cgIdx >= 0 ? fresh?.[cgIdx] : undefined;
            const verified = !!cgProvider?.connection_test_passed;
            if (cgIdx >= 0) setDlgSelectedIdx(cgIdx);
            setDlgDirty(!verified);
            setDlgTested(verified);
            onStatusChange?.(true, true);
            onProviderChanged?.();
            const savedModels = (cgProvider?.models || []).map(id => ({ id, name: id }));
            setCodegenModels(savedModels);
            setDlgTestResult(verified
                ? { ok: true, msg: info?.message || t("SSO login successful", "SSO 认证成功") }
                : { ok: true, retryable: true, msg: t("SSO authenticated, but the model connection is not verified. Click Test & Save to retry.", "SSO 已认证，但模型连接尚未验证。请点击“检测并保存”重试。") });
        } catch (e) {
            if (ssoAttempt !== oauthAttemptRef.current) return;
            setDlgTestResult({ ok: false, msg: String(e) });
        } finally {
            if (ssoAttempt === oauthAttemptRef.current) setOauthBusy(false);
        }
    }, [t, onStatusChange, onProviderChanged, refreshProviderList]);

    const loadProviders = useCallback(async () => {
        const loadSeq = ++loadSeqRef.current;
        setProviderListLoading(true);
        setProviderListError(null);
        setProviderLoadSlow(false);
        console.info("[LLMConfigPanel] load start");
        try {
            // Provider configuration is local, authoritative state. Do not
            // impose a UI deadline on it: on slower computers it can arrive
            // after the other settings calls and must still populate the UI.
            // Normalize a bridge-side synchronous throw into the same error
            // path as an asynchronous rejection. Without this, a failed Wails
            // bridge initialization could leave the provider-management action disabled
            // forever on the first render.
            const providerRequest = Promise.resolve().then(() => GetMaclawLLMProviders());
            void providerRequest.then(data => {
                if (loadSeq !== loadSeqRef.current) return;
                try {
                    applyProviderList(data);
                    console.info("[LLMConfigPanel] providers loaded");
                } catch (error) {
                    setProviderListLoading(false);
                    setProviderListError(t("Couldn't read LLM providers. Click retry.", "无法读取大模型服务商，可点击重试。"));
                    setProviderLoadSlow(false);
                    console.warn("[LLMConfigPanel] provider response invalid", error);
                }
            }).catch(error => {
                if (loadSeq !== loadSeqRef.current) return;
                setProviderListLoading(false);
                setProviderListError(t("Couldn't read LLM providers. Click retry.", "无法读取大模型服务商，可点击重试。"));
                setProviderLoadSlow(false);
                console.warn("[LLMConfigPanel] providers load failed", error);
            });

            const [iterResult, concResult, thinkingResult] = await Promise.allSettled([
                withTimeout(GetMaclawAgentMaxIterations(), LLM_CONFIG_LOAD_TIMEOUT_MS, "GetMaclawAgentMaxIterations"),
                withTimeout(GetSubAgentConcurrency(), LLM_CONFIG_LOAD_TIMEOUT_MS, "GetSubAgentConcurrency"),
                withTimeout(GetMaclawLLMThinkingMode(), LLM_CONFIG_LOAD_TIMEOUT_MS, "GetMaclawLLMThinkingMode"),
            ]);
            if (loadSeq !== loadSeqRef.current) return;

            let failed = false;

            if (iterResult.status === "fulfilled") {
                const iter = iterResult.value;
                setMaxIter(typeof iter === "number" ? iter : 0);
                console.info("[LLMConfigPanel] max iterations loaded");
            } else {
                failed = true;
                setMaxIter(0);
                console.warn("[LLMConfigPanel] max iterations load failed", iterResult.reason);
            }

            if (concResult.status === "fulfilled") {
                const conc = concResult.value;
                setSubAgentConc(typeof conc === "number" && conc >= 1 ? conc : 2);
                console.info("[LLMConfigPanel] subagent concurrency loaded");
            } else {
                setSubAgentConc(2);
                console.warn("[LLMConfigPanel] subagent concurrency load failed", concResult.reason);
            }

            if (thinkingResult.status === "fulfilled") {
                const mode = thinkingResult.value;
                const levels: ThinkingLevel[] = ["auto", "low", "high", "max", "none"];
                setThinkingMode(levels.includes(mode as ThinkingLevel) ? mode as ThinkingLevel : "auto");
                console.info("[LLMConfigPanel] thinking mode loaded");
            } else {
                setThinkingMode("auto");
                console.warn("[LLMConfigPanel] thinking mode load failed", thinkingResult.reason);
            }

            if (failed) {
                console.warn("[LLMConfigPanel] one or more supporting settings failed to load");
            }
        } finally {
            if (loadSeq === loadSeqRef.current) {
                console.info("[LLMConfigPanel] supporting settings load finished");
            }
        }
    }, [applyProviderList, t]);

    useEffect(() => { loadProviders(); }, [loadProviders]);
    useEffect(() => { loadHubServiceStatus(); }, [loadHubServiceStatus]);

    // Wails calls cannot be cancelled, so invalidate in-flight responses when
    // this panel unmounts. This prevents a late local-file read from updating
    // a remounted or already-disposed settings view.
    useEffect(() => () => {
        loadSeqRef.current += 1;
        hubStatusSeqRef.current += 1;
        fetchModelsSeqRef.current += 1;
    }, []);

    // Five seconds is only a feedback threshold. The provider read itself is
    // intentionally not cancelled: older machines may still complete it.
    useEffect(() => {
        if (!providerListLoading) return;
        const timer = window.setTimeout(() => setProviderLoadSlow(true), LLM_CONFIG_LOAD_TIMEOUT_MS);
        return () => window.clearTimeout(timer);
    }, [providerListLoading]);

    // Reload providers and hub service status when the Hub LLM service changes
    // (e.g. after a successful redemption in the HubServiceRedeemPanel tab).
    useEffect(() => {
        const handler = () => {
            console.info("[LLMConfigPanel] hub-llm-service-changed event received, reloading");
            loadProviders();
        };
        const cleanup = EventsOn("hub-llm-service-changed", handler);
        return () => { if (typeof cleanup === 'function') cleanup(); else EventsOff("hub-llm-service-changed"); };
    }, [loadProviders]);

    const mergeAgentShareIntoDialog = useCallback((nextProvs: LLMProvider[]) => {
        setDlgProviders((prev) => mergeAgentShareProviders(prev, nextProvs, dlgDirtyRef.current));
    }, []);

    const syncAgentShareInDialog = useCallback(async (manual: boolean) => {
        if (agentShareSyncingRef.current) return;
        agentShareSyncingRef.current = true;
        if (manual) setAgentShareSyncing(true);
        try {
            await syncAgentShareConsumers();
            const refreshed = await GetMaclawLLMProviders();
            if (refreshed?.providers) {
                const nextProvs = refreshed.providers as unknown as LLMProvider[];
                setProviders(nextProvs);
                if (dlgOpenRef.current) mergeAgentShareIntoDialog(nextProvs);
            }
            if (manual) setDlgToast({ ok: true, title: "Agent Share", detail: t("Providers and Agent Share status synced.", "已刷新服务商列表与 Agent Share 状态", "已重新整理服務商列表與 Agent Share 狀態") });
        } catch (err: any) {
            if (manual) setDlgToast({ ok: false, title: "Agent Share", detail: err?.message || String(err) });
        } finally {
            agentShareSyncingRef.current = false;
            if (manual) setAgentShareSyncing(false);
        }
    }, [mergeAgentShareIntoDialog, t]);

    useEffect(() => {
        let timer: number | null = null;
        const handler = () => {
            if (timer !== null) window.clearTimeout(timer);
            timer = window.setTimeout(() => {
                timer = null;
                void loadProviders();
                if (!dlgOpenRef.current) return;
                void GetMaclawLLMProviders().then((refreshed) => {
                    if (refreshed?.providers) mergeAgentShareIntoDialog(refreshed.providers as unknown as LLMProvider[]);
                }).catch(() => {});
            }, 80);
        };
        const clean1 = EventsOn("llm-profiles-changed", handler);
        const clean2 = EventsOn("agentshare:updated", handler);
        return () => {
            if (timer !== null) window.clearTimeout(timer);
            if (typeof clean1 === 'function') clean1(); else EventsOff("llm-profiles-changed");
            if (typeof clean2 === 'function') clean2(); else EventsOff("agentshare:updated");
        };
    }, [loadProviders, mergeAgentShareIntoDialog]);

    const isNone = providerListReady && currentName === NONE_PROVIDER;
    const canConfigureProviders = providerListReady;
    const hasHubEntitlement = !!hubServiceStatus?.active || hubCreditGrants(hubServiceStatus).length > 0;
    const hubOfficial = hubOfficialStatus(hubServiceStatus, lang, t);
    const hasHubProviderInDialog = dlgProviders.some(p => p.name === HUB_SERVICE_PROVIDER_NAME);
    const hubSelectionAlreadySynced = currentName === HUB_SERVICE_PROVIDER_NAME && hasHubProviderInDialog;
    const hubAvailableModels = (hubServiceStatus?.available_models || []).filter(Boolean);
    const hubProviderInDialog = dlgProviders.find(p => p.name === HUB_SERVICE_PROVIDER_NAME);
    const savedHubModel = String(hubProviderInDialog?.model || hubServiceStatus?.default_model || "auto").trim() || "auto";
    const selectedHubModel = dlgHubModel || savedHubModel;
    const hubModelOptions = (() => {
        const options = hubCapabilityModelOptions(hubAvailableModels);
        return options.some(id => id.toLowerCase() === selectedHubModel.toLowerCase())
            ? options
            : [selectedHubModel, ...options];
    })();
    const hubModelDirty = dlgHubModel !== "" && dlgHubModel.toLowerCase() !== savedHubModel.toLowerCase();

    /* ── Dialog helpers ── */

    const openDialog = useCallback(() => {
        const snapshot = providers.map(p => ({ ...p }));
        setDlgProviders(snapshot);
        // When the current provider is the Hub service, pre-select the dedicated Hub button
        if (currentName === HUB_SERVICE_PROVIDER_NAME && hasHubEntitlement) {
            setDlgSelectedIdx(null);
            setDlgHubSelected(true);
        } else {
            const idx = currentName === NONE_PROVIDER ? null : snapshot.findIndex(p => p.name === currentName);
            // Locally imported agents are never listed or selected inside
            // provider management; if one is current, the dialog opens with
            // no selection and an info strip explains the situation.
            const matchedImport = idx !== null && idx >= 0 && isLocalImportProvider(snapshot[idx]);
            if (matchedImport) {
                setDlgSelectedIdx(null);
                setDlgHubSelected(false);
            } else {
                const matched = idx !== null && idx >= 0;
                const shouldSelectHub = !matched && hasHubEntitlement;
                setDlgSelectedIdx(shouldSelectHub ? null : (matched ? idx : null));
                setDlgHubSelected(shouldSelectHub);
            }
        }
        setDlgSaving(false);
        setDlgTestResult(null);
        setDlgDirty(false);
        setDlgTested(false);
        setDlgNonePicked(false);
        setDlgHubModel("");
        setDlgAdvancedOpen(false);
        setDlgOpen(true);
        void syncAgentShareInDialog(false);
    }, [providers, currentName, hasHubEntitlement, providerListReady, syncAgentShareInDialog]);

    const handleProfilesSaved = useCallback(() => {
        void loadProviders();
        onProviderChanged?.();
    }, [loadProviders, onProviderChanged]);

    useProviderDialogDeepLink(autoOpenProviderDialogSeq, providerListReady, openDialog);

    const handleImportExternalAgents = useCallback(async () => {
        if (importingAgentsRef.current) return;
        importingAgentsRef.current = true;
        setImportingAgents(true);
        const selectedName = dlgSelectedIdx !== null ? dlgProviders[dlgSelectedIdx]?.name : undefined;
        const keepHub = dlgHubSelected;
        try {
            const result = await ImportExternalAgents() as { imported?: string[]; skipped?: { source?: string; name?: string; reason?: string }[]; current?: string };
            const fresh = await refreshProviderList();
            if (!fresh) {
                await loadProviders();
            } else if (dlgOpen) {
                if (keepHub) {
                    setDlgHubSelected(true);
                    setDlgSelectedIdx(null);
                } else if (selectedName) {
                    const idx = fresh.findIndex(provider => provider.name === selectedName);
                    setDlgSelectedIdx(idx >= 0 ? idx : null);
                    setDlgHubSelected(false);
                }
            }
            setProviderListRevision(revision => revision + 1);
            onProviderChanged?.();
            const imported = result?.imported || [];
            const skipped = result?.skipped || [];
            const importedText = imported.length
                ? t(`Imported: ${imported.join(", ")}`, `已导入：${imported.join("、")}`)
                : t("No new providers imported.", "没有新的服务商导入。");
            const skippedText = skipped
                .filter(item => item.reason)
                .map(item => `${item.name || item.source || t("Agent", "Agent")}: ${item.reason}`)
                .join("\n");
            await showAlert(skippedText ? `${importedText}\n${skippedText}` : importedText);
        } catch (e) {
            await showAlert(String(e));
        } finally {
            importingAgentsRef.current = false;
            setImportingAgents(false);
        }
    }, [dlgHubSelected, dlgOpen, dlgProviders, dlgSelectedIdx, loadProviders, onProviderChanged, refreshProviderList, showAlert, t]);

    const handleOpenCodeLogin = useCallback(async () => {
        if (openCodeLoginBusyRef.current) return;
        openCodeLoginBusyRef.current = true;
        setOpenCodeLoginBusy(true);
        setDlgTestResult(null);
        const selectedIdx = dlgSelectedIdx;
        try {
            const result = await StartOpenCodeZenLogin() as { message?: string; key?: string };
            const localKey = (result?.key || "").trim();
            const current = selectedIdx !== null ? dlgProvidersRef.current[selectedIdx] : undefined;
            const filledLocalKey = !!(localKey && current && !(current.key || "").trim() && isOpenCodeProvider(current));
            if (filledLocalKey && selectedIdx !== null) {
                setDlgProviders(prev => prev.map((p, i) =>
                    i === selectedIdx && !(p.key || "").trim() && isOpenCodeProvider(p)
                        ? { ...p, key: localKey, connection_test_passed: false }
                        : p
                ));
                setDlgDirty(true);
                setDlgTested(false);
            }
            if (dlgOpenRef.current) setOpenCodeKeyFocusNonce(n => n + 1);
            setDlgTestResult({
                ok: true,
                msg: filledLocalKey
                    ? t(
                        "Opened OpenCode and filled the local key. Test & Save to finish.",
                        "已打开 OpenCode，并填入本机 Key。请检测并保存。",
                      )
                    : t(
                        "Opened OpenCode. Copy the key from API Keys and paste it below, then Test & Save.",
                        "已打开 OpenCode。请到 API Keys 复制密钥，粘贴到下方后检测并保存。",
                      ),
            });
        } catch (e) {
            setDlgTestResult({ ok: false, msg: String(e) });
        } finally {
            openCodeLoginBusyRef.current = false;
            setOpenCodeLoginBusy(false);
        }
    }, [dlgSelectedIdx, t]);

    const closeDialog = useCallback(async () => {
        if (oauthBusy) return;
        if (dlgSaving) return;
        setDlgOpen(false);
    }, [dlgSaving, oauthBusy]);
    useEffect(() => {
        if (!dlgOpen) setOpenCodeKeyFocusNonce(0);
    }, [dlgOpen]);
    const { backdropProps: configDialogBackdropProps, dialogProps: configDialogProps } = useSafeBackdropDismiss(closeDialog);

    // Escape key to close dialog
    useEffect(() => {
        if (!dlgOpen) return;
        const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") closeDialog(); };
        window.addEventListener("keydown", onKey);
        return () => window.removeEventListener("keydown", onKey);
    }, [dlgOpen, closeDialog]);

    useEffect(() => {
        if (!dlgTestResult) {
            setDlgToast(null);
            return;
        }
        const raw = String(dlgTestResult.msg || "").trim();
        const saved = t("Saved", "\u5df2\u4fdd\u5b58");
        const isSavedOnly = raw === saved || raw === "Saved" || raw === "\u5df2\u4fdd\u5b58";
        // Failures stay in the dialog footer, including Hub activate errors.
        // A second toast would hide the reason after 10s and announce twice.
        if (!dlgTestResult.ok) {
            setDlgToast(null);
            return;
        }
        const title = dlgHubSelected
            ? raw
            : dlgTestResult.retryable
                ? t("Model test required", "需要检测模型连接")
            : (isSavedOnly ? saved : t("Connection OK, saved", "\u8fde\u63a5\u6210\u529f\uff0c\u5df2\u4fdd\u5b58"));
        const detail = dlgHubSelected || isSavedOnly ? "" : formatProviderTestError(raw, t);
        setDlgToast({ ok: true, title, detail });
        const timeout = window.setTimeout(() => setDlgToast(null), 7000);
        return () => window.clearTimeout(timeout);
    }, [dlgHubSelected, dlgTestResult, t]);

    const dlgFailureReason = useMemo(() => (
        dlgTestResult && !dlgTestResult.ok ? formatProviderTestErrorOrFallback(dlgTestResult.msg, t) : undefined
    ), [dlgTestResult, t]);
    const dlgFailureTitle = dlgTestResult && !dlgTestResult.ok && isProviderTestCancelMessage(dlgTestResult.msg)
        ? t("unsaved", "\u672a\u4fdd\u5b58")
        : undefined;

    const dlgAuthType = dlgSelectedIdx !== null ? dlgProviders[dlgSelectedIdx]?.auth_type : undefined;

    useEffect(() => {
        if (!dlgOpen || dlgAuthType !== "sso") {
            setCodegenModels([]);
            setCodegenModelsFetching(false);
            return;
        }
        let cancelled = false;
        setCodegenModelsFetching(true);
        FetchCodeGenModels().then(models => {
            if (cancelled) return;
            setCodegenModels(models || []);
        }).catch(() => {
            if (!cancelled) setCodegenModels([]);
        }).finally(() => {
            if (!cancelled) setCodegenModelsFetching(false);
        });
        return () => { cancelled = true; };
    }, [dlgOpen, dlgAuthType]);

    useEffect(() => {
        setProviderModels([]);
        setProviderModelsError(null);
        setProviderModelListOpen(false);
    }, [dlgSelectedIdx, dlgOpen]);

    const dlgIsNone = dlgSelectedIdx === null && !dlgHubSelected;
    const dlgProvider = dlgSelectedIdx !== null ? dlgProviders[dlgSelectedIdx] ?? null : null;
    // The verified-dot legend only means something when at least one visible
    // (non-import) provider carries the dot; over an all-untested wall it
    // points at nothing.
    const dlgHasVerifiedProvider = dlgProviders.some(p => !isLocalImportProvider(p) && p.connection_test_passed === true);
    // 收起的「高级参数」仍有自定义值时，在折叠条上给出提示（1 上下文 / 2 输出）。
    const advancedCustomCount = (dlgProvider && !dlgProvider.import_source)
        ? ((dlgProvider.context_length ? 1 : 0) + (dlgProvider.max_output_tokens ? 1 : 0))
        : 0;
    const dlgModelCatalogKey = dlgProvider
        ? `${dlgProvider.import_source || ""}|${dlgProvider.model || ""}|${(dlgProvider.models || []).join("\n")}`
        : "";

    useEffect(() => {
        if (!dlgOpen || dlgSelectedIdx === null || !dlgProvider?.import_source) return;
        setProviderModels(providerModelChoices(dlgProvider));
        setProviderModelsError(null);
    }, [dlgOpen, dlgSelectedIdx, dlgModelCatalogKey]);

    useEffect(() => {
        if (!dlgOpen || dlgSelectedIdx === null || !dlgProvider || dlgProvider.import_source) return;
        // Replace the dropdown when the saved ids change. An unchanged catalog
        // keeps the list already on screen, including names from Fetch.
        // dlgModelCatalogKey ignores agent_type, so typing a User-Agent does not rebuild it.
        setProviderModels(prev => nextProviderModelChoices(prev, dlgProvider));
    }, [dlgOpen, dlgSelectedIdx, dlgModelCatalogKey]);

    const customUserAgent = useCustomUserAgentField(
        dlgProvider,
        dlgOpen ? `${dlgSelectedIdx ?? ""}:${uaEditEpoch}` : null,
    );
    // True when the assistant's current provider is a locally imported agent:
    // the dialog explains where that credential is managed instead of
    // pretending the assistant is unconfigured.
    const currentIsLocalImport = !!providers.find(p => p.name === currentName && isLocalImportProvider(p));
    const dlgNeedsOAuthLogin = !!dlgProvider &&
        dlgProvider.auth_type === "oauth" && !dlgProvider.key;

    // --- Token Bank share helpers (§7.1) ---------------------------------
    // Implementations live in LLMConfigPanelShared so this file stays under its
    // 1600-line guard; they reuse the same model discovery and provider test the
    // normal dialog uses, so there is one source of truth about whether a
    // provider works.
    const shareModelAccess = useMemo(
        () => ({
            listModels: (provider: LLMProvider) => listProviderModelsForShare(provider),
            probeModel: (provider: LLMProvider, model: string) => probeProviderModelForShare(provider, model, t),
        }),
        [t],
    );

    const handleFetchProviderModels = useCallback(async () => {
        if (!dlgProvider || !dlgProvider.url) return;
        const isManagedAuth = dlgProvider.auth_type === "oauth" || dlgProvider.auth_type === "sso";
        if (!isManagedAuth && !dlgProvider.key) {
            setProviderModelsError(t("Please fill in API Key first", "请先填写 API Key"));
            return;
        }
        const fetchSeq = ++fetchModelsSeqRef.current;
        const fetchUrl = dlgProvider.url;
        const fetchKey = dlgProvider.key || "";
        const fetchProtocol = dlgProvider.protocol || "openai";
        const fetchAgent = customUserAgent.agentForRequest;
        setProviderModelsFetching(true);
        setProviderModelsError(null);
        setProviderModels([]);
        setProviderModelListOpen(false);
        try {
            const fetchArgs: [string, string, string, string, string?] = [
                fetchUrl,
                fetchKey,
                fetchProtocol,
                fetchAgent,
            ];
            const fetchProviderName = providerNameForModelFetch(dlgProvider.name);
            if (fetchProviderName) fetchArgs.push(fetchProviderName);
            const models = await FetchProviderModels(...fetchArgs);
            if (fetchSeq !== fetchModelsSeqRef.current) return;
            setProviderModels(models || []);
            const ids = (models || []).map(item => String(item?.id || "").trim()).filter(Boolean);
            if (ids.length > 0 && dlgSelectedIdx !== null) {
                let catalogChanged = false;
                setDlgProviders(prev => {
                    const current = prev[dlgSelectedIdx];
                    if (!current) return prev;
                    const merged = mergeFetchedProviderModels(current, ids);
                    if (merged.changed) catalogChanged = true;
                    if (!merged.changed) return prev;
                    const copy = [...prev];
                    copy[dlgSelectedIdx] = { ...current, models: merged.models };
                    return copy;
                });
                if (catalogChanged) setDlgDirty(true);
            }
            if (!models || models.length === 0) {
                setProviderModelsError(t("No models returned", "服务商返回了空的模型列表"));
                setProviderModelListOpen(false);
            } else {
                setProviderModelListOpen(true);
            }
        } catch (e) {
            if (fetchSeq !== fetchModelsSeqRef.current) return;
            const msg = String(e);
            if (isManagedAuth && /API Key 为空|API Key is empty|OAuth\/SSO/i.test(msg)) {
                setProviderModelsError(t(
                    "Please complete OAuth login first (token is managed internally)",
                    "请先完成 OAuth 登录（凭证由内部管理，无需填写 API Key）",
                ));
            } else {
                setProviderModelsError(msg);
            }
            setProviderModels([]);
            setProviderModelListOpen(false);
        } finally {
            if (fetchSeq === fetchModelsSeqRef.current) {
                setProviderModelsFetching(false);
            }
        }
    }, [customUserAgent.agentForRequest, dlgProvider, dlgSelectedIdx, t]);

    const dlgUpdateField = useCallback((field: keyof LLMProvider, value: string) => {
        if (dlgSelectedIdx === null) return;
        setDlgProviders(prev => {
            const copy = [...prev];
            const parsed: string | number = (field === "context_length" || field === "max_output_tokens") ? (parseInt(value, 10) || 0) : value;
            const previous = copy[dlgSelectedIdx];
            // Vision is a model capability, never a provider-wide promise.
            // Keep the old model's confirmed result in the backend history and
            // require a probe/manual confirmation for the newly selected one.
            const modelChanged = field === "model" && String(previous.model || '').trim() !== String(parsed || '').trim();
            copy[dlgSelectedIdx] = {
                ...previous,
                [field]: parsed,
                ...(modelChanged ? { supports_vision: false } : {}),
				// A connection test proves one exact endpoint, credential,
				// model and protocol combination. Any edit to those fields
				// requires a fresh successful test before it is assignable.
				...(["url", "key", "model", "protocol", "agent_type", "wire_api"].includes(field)
					? { connection_test_passed: false }
					: {}),
            };
            return copy;
        });
        setDlgDirty(true);
        setDlgTestResult(null);
        // Reset tested flag when core connection fields change so re-test is required
        if (["url", "key", "model", "protocol", "agent_type", "wire_api"].includes(field)) {
            setDlgTested(false);
        }
    }, [dlgSelectedIdx]);

    const withVisionResultForCurrentModel = useCallback((provider: LLMProvider, supportsVision: boolean): LLMProvider => {
        const model = String(provider.model || '').trim();
        if (!model) return { ...provider, supports_vision: supportsVision };
        const seen = new Set<string>();
        const otherVisionModels = (provider.vision_models || []).flatMap((entry) => {
            const value = String(entry || '').trim();
            const key = value.toLowerCase();
            if (!value || key === model.toLowerCase() || seen.has(key)) return [];
            seen.add(key);
            return [value];
        });
        return {
            ...provider,
            supports_vision: supportsVision,
            vision_models: supportsVision ? [...otherVisionModels, model] : otherVisionModels,
        };
    }, []);

    const dlgSelectProvider = useCallback((idx: number | null) => {
        setDlgSelectedIdx(idx);
        setDlgHubSelected(false);
        setDlgNonePicked(idx === null);
        setDlgDirty(true);
        setDlgTestResult(null);
        setDlgTested(false);
    }, []);

    const dlgSelectHubService = useCallback(() => {
        setDlgSelectedIdx(null);
        setDlgHubSelected(true);
        setDlgNonePicked(false);
        setDlgDirty(false);
        setDlgTestResult(null);
        setDlgTested(false);
    }, []);

    /** Write the chosen official band onto every profile that uses MaClaw Official. */
    const saveHubCapabilityModel = useCallback(async (model: string) => {
        const state = await GetMaclawLLMProfilePanelState() as {
            providers?: Array<{ id?: string; name?: string; is_hub_service?: boolean }>;
            profiles?: {
                assistant?: { provider_id?: string; model?: string };
                coding?: { provider_id?: string; model?: string; inherit_assistant?: boolean };
                coding_implement?: { provider_id?: string; model?: string; inherit_assistant?: boolean };
                caption?: { provider_id?: string; model?: string };
                horizon?: { manager?: { provider_id?: string; model?: string }; auditor?: { provider_id?: string; model?: string }; executor?: { provider_id?: string; model?: string } };
            };
            revision?: string;
        };
        const hub = (state.providers || []).find(provider => provider.is_hub_service || provider.name === HUB_SERVICE_PROVIDER_NAME);
        const hubID = String(hub?.id || "").trim();
        if (!hubID || !state.profiles || !state.revision) {
            throw new Error(t("Could not save the MaClaw Official model.", "无法保存 MaClaw 官方模型。"));
        }
        const next = JSON.parse(JSON.stringify(state.profiles)) as NonNullable<typeof state.profiles>;
        const assign = (row?: { provider_id?: string; model?: string; inherit_assistant?: boolean }, independent = false) => {
            if (!row || (independent && row.inherit_assistant)) return;
            if (String(row.provider_id || "").trim() === hubID) row.model = model;
        };
        assign(next.assistant);
        assign(next.coding, true);
        assign(next.coding_implement, true);
        assign(next.caption);
        assign(next.horizon?.manager);
        assign(next.horizon?.auditor);
        assign(next.horizon?.executor);
        await SaveMaclawLLMProfiles(next as never, state.revision);
    }, [t]);

    /** Save Hub service as the current LLM provider (no test needed — Hub-managed). */
    const dlgHandleSaveHubService = useCallback(async () => {
        if (hubSelectionAlreadySynced && !hubModelDirty) return;
        setDlgSaving(true);
        setDlgTestResult(null);
        try {
            if (hubSelectionAlreadySynced) {
                await saveHubCapabilityModel(selectedHubModel);
            } else {
                await SaveMaclawLLMProviders(dlgProviders as corelib.MaclawLLMProvider[], HUB_SERVICE_PROVIDER_NAME);
            }
            try {
                const freshData = await GetMaclawLLMProviders();
                const fresh = (freshData?.providers || dlgProviders).map((p: LLMProvider) => ({ ...p }));
                setDlgProviders(fresh);
                setProviders(fresh.map((p: LLMProvider) => ({ ...p })));
                setCurrentName(freshData?.current || HUB_SERVICE_PROVIDER_NAME);
            } catch {
                setProviders(dlgProviders.map(p => ({ ...p })));
                setCurrentName(HUB_SERVICE_PROVIDER_NAME);
            }
            onStatusChange?.(true, true);
            onProviderChanged?.();
            setProviderListRevision(revision => revision + 1);
            setDlgHubModel("");
            setDlgTestResult({ ok: true, msg: t("Saved", "已保存") });
            setTimeout(() => setDlgOpen(false), 800);
        } catch (e) {
            setDlgTestResult({ ok: false, msg: String(e) });
            setDlgSaving(false);
        }
    }, [dlgProviders, hubModelDirty, hubSelectionAlreadySynced, onProviderChanged, onStatusChange, saveHubCapabilityModel, selectedHubModel, t]);

    const dlgQuickFill = useCallback((epName: string) => {
        const ep = KNOWN_OPENAI_ENDPOINTS.find(x => x.name === epName);
        if (!ep || dlgSelectedIdx === null) return;
        setDlgProviders(prev => {
            const copy = [...prev];
            const previous = copy[dlgSelectedIdx];
            if (!previous) return prev;
            const switchesManagedAuth = previous.auth_type === "oauth" || ep.auth_type === "oauth";
            copy[dlgSelectedIdx] = {
                ...previous,
                name: ep.name,
                url: ep.url,
                model: ep.model || "",
                models: quickFillModelCatalog(previous, ep),
                protocol: ep.protocol || "openai",
                auth_type: ep.auth_type || "",
                // A provider switch must never reuse a token from a different
                // authentication scheme or show it as a completed OAuth login.
                key: switchesManagedAuth ? "" : previous.key,
                refresh_token: switchesManagedAuth ? "" : previous.refresh_token,
                oauth_access_token: switchesManagedAuth ? "" : previous.oauth_access_token,
                token_expires_at: switchesManagedAuth ? 0 : previous.token_expires_at,
                wire_api: ep.wire_api || "",
                agent_type: ep.agent_type || "",
                context_length: ep.context_length || 128000,
				connection_test_passed: false,
            };
            return copy;
        });
        setDlgDirty(true);
        setDlgTestResult(null);
        setUaEditEpoch(epoch => epoch + 1);
    }, [dlgSelectedIdx]);

    const finishTestedProviderSave = async (providerName: string, testedModel: string) => {
        let plan: AgentProviderSwitchPlan = "confirm";
        try {
            plan = agentProviderSwitchPlan(await GetMaclawLLMProfilePanelState(), providerName, testedModel);
        } catch {
            // A failed assignment read must not hide the switch offer.
        }
        if (plan === "confirm") {
            const copy = agentProviderSwitchConfirmCopy(t, presetProviderDisplayName(lang, providerName));
            const accepted = await showConfirm(copy.message, copy.title, {
                confirmText: t("Switch", "切换", "切換"),
                cancelText: t("Not now", "暂不", "暫不"),
            });
            if (!accepted) plan = "none";
        }
        if (plan === "none") {
            setTimeout(() => setDlgOpen(false), 800);
            return;
        }
        agentProviderSwitchTokenRef.current += 1;
        setAgentProviderSwitch({ providerName, model: testedModel, token: agentProviderSwitchTokenRef.current });
        setDlgSaving(false);
        setDlgOpen(false);
    };

    const dlgHandleSave = async () => {
        if (dlgIsNone) {
            setDlgSaving(true);
            try {
                await SaveMaclawLLMProviders(dlgProviders as corelib.MaclawLLMProvider[], NONE_PROVIDER);
                setDlgDirty(false);
                setProviders(dlgProviders.map(p => ({ ...p })));
                setCurrentName(NONE_PROVIDER);
                onStatusChange?.(false, false);
                onProviderChanged?.();
                setDlgOpen(false);
            } catch (e) { showAlert(String(e)); }
            setDlgSaving(false);
            return;
        }
        const savingProviders = withLiveAgentType(dlgProviders, dlgSelectedIdx, customUserAgent.agentForRequest);
        const sp = savingProviders[dlgSelectedIdx!];
        if (!sp) return;
        setDlgSaving(true);
        setDlgTestResult(null);

        // OAuth login performs an initial best-effort probe, but it can fail
        // after credentials have already been saved. A later Test & Save must
        // therefore execute the same authoritative probe as every provider.
        if (sp.auth_type === "oauth") {
            if (!sp.key) {
                setDlgSaving(false);
                setDlgTestResult({
                    ok: false,
                    msg: t("Please complete OAuth login before saving", "请先完成 OAuth 登录再保存"),
                });
                return;
            }
            try {
                const saveName = sp.name;
                const testResult = await TestAndSaveMaclawLLMProviders(
                    savingProviders as corelib.MaclawLLMProvider[], saveName, saveName,
                );
                const visionProbeInconclusive = testResult.vision_probe_status === "inconclusive";
                let savedModel = String(sp.model || "");
                try {
                    const fresh = await refreshProviderList();
                    const saved = fresh?.find(provider => provider.name === saveName);
                    if (saved?.model) savedModel = String(saved.model);
                } catch {
                    // Test & Save already persisted the authoritative result.
                }
                setDlgDirty(false);
                setCurrentName(saveName);
                setProviderListRevision(revision => revision + 1);
                setDlgTested(true);
                onStatusChange?.(!!sp.key, !!sp.key);
                onProviderChanged?.();
                setDlgTestResult({
                    ok: true,
                    msg: `${testResult.message}\n${visionProbeInconclusive
                        ? t("Vision support: not confirmed; please retry", "图片理解：未确认，请重试")
                        : testResult.supports_vision
                            ? t("Vision support: enabled", "图片理解：支持")
                            : t("Vision support: disabled", "图片理解：不支持")}`,
                });
                await finishTestedProviderSave(saveName, savedModel);
                return;
            } catch (e) {
                setDlgTestResult({ ok: false, msg: String(e) });
            }
            setDlgSaving(false);
            return;
        }

        try {
            // If already tested successfully, just save without re-testing.
            // This allows the user to toggle supports_vision after a test
            // without the probe overwriting their manual choice.
            if (dlgTested && !customUserAgent.pending) {
                const saveName = sp.name;
                await SaveMaclawLLMProviders(savingProviders as corelib.MaclawLLMProvider[], saveName);
                setDlgDirty(false);
                try {
                    if (!await refreshProviderList()) {
                        setProviders(savingProviders.map(p => ({ ...p })));
                    }
                } catch {
                    // The save is durable even if this read fails; retain the
                    // current editable snapshot until the next refresh.
                    setProviders(savingProviders.map(p => ({ ...p })));
                }
                setCurrentName(saveName);
                setProviderListRevision(revision => revision + 1);
                onStatusChange?.(true, true);
                onProviderChanged?.();
                setDlgTestResult({ ok: true, msg: t("Saved", "已保存") });
                setTimeout(() => setDlgOpen(false), 800);
                return;
            }

            // The backend owns the successful-test proof and rejects a raced
            // save, so a browser caller cannot forge assignability.
            const saveName = sp.name;
			const testResult = await TestAndSaveMaclawLLMProviders(
				savingProviders as corelib.MaclawLLMProvider[],
				saveName,
				saveName,
			);
			const visionProbeInconclusive = testResult.vision_probe_status === "inconclusive";
            // Refresh the provider snapshot from the backend so all persisted
            // fields (including connection_test_passed and capability data)
            // are reflected before model assignments refresh.
            let savedModel = String(sp.model || "");
            try {
                const fresh = await refreshProviderList();
                const saved = fresh?.find(provider => provider.name === saveName);
                if (saved?.model) savedModel = String(saved.model);
                if (!fresh) {
                    setDlgProviders(savingProviders);
                    setProviders(savingProviders.map((p: LLMProvider) => ({ ...p })));
                }
            } catch {
                // The backend completed the save before returning success; a
                // failed refresh leaves the editable snapshot intact.
                setDlgProviders(savingProviders);
                setProviders(savingProviders.map((p: LLMProvider) => ({ ...p })));
            }
            setDlgDirty(false);
            setCurrentName(saveName);
            setProviderListRevision(revision => revision + 1);

            setDlgTested(true);
            setDlgTestResult({
                ok: true,
                msg: isACPProvider(sp)
                    ? testResult.message
                    : `${testResult.message}\n${visionProbeInconclusive
                        ? t("Vision support: not confirmed; please retry", "图片理解：未确认，请重试")
                        : testResult.supports_vision
                        ? t("Vision support: enabled", "图片理解：支持")
                        : t("Vision support: disabled", "图片理解：不支持")}`,
            });
            onStatusChange?.(true, true);
            onProviderChanged?.();
            // The connection is saved. Offer to point the agent at this provider;
            // declining keeps the previous auto-close. Agreeing closes at once so
            // model assignment can take focus.
            await finishTestedProviderSave(saveName, savedModel);
            return;
        } catch (e) {
            setDlgTestResult({ ok: false, msg: String(e) });
        }
        setDlgSaving(false);
    };

    const summaryState = !providerListReady
        ? (providerListLoading ? "busy" : "unavailable")
        : isNone
            ? (hasHubEntitlement ? "hub" : "missing")
            : "configured";
    const summaryText = !providerListReady
        ? (providerListLoading
            ? (providerLoadSlow
                ? t("Still reading saved providers…", "仍在读取已保存的服务商…")
                : t("Reading saved providers…", "正在读取已保存的服务商…"))
            : t("Provider list unavailable", "服务商列表不可用"))
        : isNone
        ? (hasHubEntitlement ? t("MaClaw Official", "MaClaw 官方") : t("None", "未配置"))
        : presetProviderDisplayName(lang, currentName);

    return (
        <div className="llm-config-panel">
            <LLMConfigToast toast={dlgToast} />
            <header className="llm-config-header">
                <p className="llm-config-header__desc">
                    {t(
                        "Select LLM provider (OpenAI / Anthropic supported)",
                        "选择大模型服务商（支持 OpenAI / Anthropic 协议）"
                    )}
                </p>
                {/* One alignment line: the current-provider pill and the
                    panel actions share a row, so the header reads as two
                    clean lines instead of a title/button/pill zigzag. */}
                <div className="llm-config-header__meta">
                    <p
                        className={"llm-config-header__status" + (
                            summaryState === "busy" ? " is-busy"
                                : summaryState === "hub" ? " is-hub"
                                : summaryState === "missing" || summaryState === "unavailable" ? " is-missing"
                                : ""
                        )}
                        aria-busy={providerListLoading || undefined}
                        data-testid="llm-current-provider"
                    >
                        <span className="llm-config-header__status-label">
                            {t("Chat provider", "会话服务商")}
                        </span>
                        <span
                            className="llm-config-header__status-value"
                            title={summaryText}
                        >
                            {summaryText}
                        </span>
                    </p>
                    <div className="llm-config-header__actions">
                        <button className="llm-config-qr-action" onClick={() => setQrDialogOpen(true)} disabled={!canConfigureProviders}>
                            {t("Mobile QR", "移动端二维码")}
                        </button>
                        <button className="llm-config-primary-action" onClick={openDialog} disabled={!canConfigureProviders}>
                            {t("Manage providers", "服务商管理")}
                        </button>
                    </div>
                </div>
            </header>

            <LLMProfileAssignments
                lang={lang}
                section="profiles"
                onSaved={handleProfilesSaved}
                providerListRevision={providerListRevision}
                agentProviderSwitch={agentProviderSwitch}
                showCloudAgent={cloudAgentAvailable}
                showMBot={mbotEnabled}
                descriptionAction={
                    <button
                        type="button"
                        className="llm-config-import-action"
                        onClick={() => { void handleImportExternalAgents(); }}
                        disabled={!canConfigureProviders || importingAgents}
                        aria-busy={importingAgents || undefined}
                    >
                        {importingAgents
                            ? t("Scanning agents...", "正在扫描...")
                            : t("Import other agents", "导入其它 Agent")}
                    </button>
                }
            />

            {providerListError && (
                <div role="alert" className="llm-config-alert llm-config-alert--danger llm-config-retry-row">
                    <span>{providerListError}</span>
                    <button type="button" className="llm-config-retry-row__btn" onClick={() => { void loadProviders(); }}>
                        {t("Retry", "重试")}
                    </button>
                </div>
            )}

            {canQueryOpenAIOrganizationCosts(providers.find(p => p.name === currentName)) && (
                <UsageDisplay lang={lang || ""} />
            )}

            {/* Token usage statistics */}
            {!isNone && (
                <TokenUsagePanel lang={lang || ""} />
            )}

            {/* Runtime & reasoning tuning: three rows, one card for rhythm. */}
            <section className="llm-config-card llm-tuning-stack">
                <h3 className="llm-tuning-stack__title">{t("Agent runtime tuning", "Agent 运行调优")}</h3>
                {/* Max iterations — inline editable */}
                <LLMMaxIterationsCard maxIter={maxIter} setMaxIter={v => { setMaxIter(v); SetMaclawAgentMaxIterations(v).catch(() => {}); }} t={t} />

                {/* SubAgent concurrency — controls parallel coding tasks */}
                <LLMSubAgentConcurrencyCard subAgentConc={subAgentConc} setSubAgentConc={v => { setSubAgentConc(v); SetSubAgentConcurrency(v).catch(() => {}); }} t={t} />

                {/* Thinking (reasoning) mode — global, provider-native request controls */}
                <LLMThinkingModeCard thinkingMode={thinkingMode} thinkingModeSaving={thinkingModeSaving} thinkingModeError={thinkingModeError} saveThinkingMode={saveThinkingMode} t={t} />
            </section>

            {/* Multi-model council (MoA) presets — aggregator + reference models */}
            <MoAConfigSection lang={lang} providers={providers} />

            {isNone && !hasHubEntitlement && (
                <div className="llm-config-alert llm-config-alert--danger">
                    {t("Without a provider, MaClaw remote will be disabled.", "未配置服务商时，MaClaw 远程能力将不可用。")}
                </div>
            )}

            {/* ── Config Dialog ── */}
            {dlgOpen && (
                <div className="llm-config-dialog-overlay" {...configDialogBackdropProps}>
                    <div className="llm-config-dialog" role="dialog" aria-modal="true"
                        aria-label={t("Model Provider Management", "模型服务商管理", "模型服務商管理")}
                        {...configDialogProps}>

                        {/* Header */}
                        <div className="llm-config-dialog__header">
                            <div className="llm-config-dialog__heading">
                                <span className="llm-config-dialog__title">
                                    {t("Model Provider Management", "模型服务商管理", "模型服務商管理")}
                                </span>
                                <span className="llm-config-dialog__subtitle">
                                    {t("Pick a provider, fill in the credentials, then click Test & Save to verify the connection.", "选择服务商，填写凭据后点「检测并保存」验证连接。", "選擇服務商，填寫憑據後點「檢測並保存」驗證連接。")}
                                </span>
                            </div>
                            <button className="llm-config-dialog__close" onClick={closeDialog} aria-label={t("Close", "关闭")}>
                                <svg viewBox="0 0 20 20" width="16" height="16" aria-hidden="true">
                                    <path d="M5 5l10 10M15 5L5 15" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" fill="none" />
                                </svg>
                            </button>
                        </div>

                        {/* Scrollable body: selection, alerts, and config fields. */}
                        <div className="llm-config-dialog__body">

                        {/* Provider selection */}
                        <div className="llm-config-provider-section">
                            <div className="llm-config-provider-section__head">
                                <label style={labelStyle}>{t("Select Provider", "选择服务商")}</label>
                                <div style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
                                    {dlgHasVerifiedProvider && (
                                        <span className="llm-config-provider-legend">
                                            <span className="llm-config-provider-chip__dot" aria-hidden="true" />
                                            {t("Connection verified", "已验证连接", "已驗證連接")}
                                        </span>
                                    )}
                                    <AgentShareRefreshButton lang={lang} syncing={agentShareSyncing} onClick={() => void syncAgentShareInDialog(true)} />
                                </div>
                            </div>
                            <div className="llm-config-provider-grid">
                                {hasHubEntitlement && !hasHubProviderInDialog && (
                                    <button
                                        className={"llm-config-provider-chip is-hub" + (dlgHubSelected ? " is-active" : "")}
                                        onClick={dlgSelectHubService}
                                    >
                                        {t("MaClaw Official", "MaClaw 官方")}
                                        {hubOfficial.kind !== "active" && (
                                            <span className="llm-config-provider-chip__tag">{hubOfficial.label}</span>
                                        )}
                                    </button>
                                )}
                                {/* Locally imported agents belong to their own tools and are
                                    never listed, testable, or editable in provider management. */}
                                {dlgProviders.map((p, i) => {
                                    if (isLocalImportProvider(p)) return null;
                                    const isHubProvider = hasHubEntitlement && p.name === HUB_SERVICE_PROVIDER_NAME;
                                    const isAgentShare = Boolean(p.is_agent_share);
                                    const active = isHubProvider ? dlgHubSelected : dlgSelectedIdx === i;
                                    const agentShareTag = isAgentShare
                                        ? (p.agent_share_status === "paused"
                                            ? t("Paused", "已暂停", "已暫停")
                                            : p.agent_share_status === "pending"
                                                ? t("Pending", "等待接受", "等待接受")
                                                : undefined)
                                        : undefined;
                                    const tag = isHubProvider && hubOfficial.kind !== "active" ? hubOfficial.label : agentShareTag;
                                    const peerLabel = isAgentShare ? p.agent_share_peer_label?.trim() || "" : "";
                                    const providerLabel = peerLabel || presetProviderDisplayName(lang, p.name);
                                    const chipAriaLabel = peerLabel
                                        ? (tag ? `Agent Share ${peerLabel} ${tag}` : `Agent Share ${peerLabel}`)
                                        : (tag ? `${providerLabel} ${tag}` : providerLabel);
                                    const chipTitle = isAgentShare
                                        ? (peerLabel ? `Agent Share · ${peerLabel}` : providerLabel)
                                        : undefined;
                                    return (
                                        <span key={i} className="llm-config-provider-chip-slot">
                                        <button
                                            className={"llm-config-provider-chip" + (active ? " is-active" : "") + (isHubProvider ? " is-hub" : "")}
                                            aria-label={chipAriaLabel}
                                            title={chipTitle}
                                            onClick={() => isHubProvider ? dlgSelectHubService() : dlgSelectProvider(i)}
                                        >
                                            {p.connection_test_passed === true && (!isAgentShare || p.agent_share_status === "active") && <span className="llm-config-provider-chip__dot" aria-hidden="true" />}
                                            {isAgentShare ? <AgentShareLogo /> : (PROVIDER_LOGOS[p.name] ?? null)}{providerLabel}
                                            {tag && <span className="llm-config-provider-chip__tag">{tag}</span>}
                                        </button>
                                        {/* §7.1: only a provider that passed its own connection test and is not
                                            the platform's own service can be shared. Sharing an untested provider
                                            would publish a credential nobody has proven works. Machine-bound
                                            credentials (Qoder device tokens) are excluded from both share
                                            surfaces via isProviderShareExcluded. */}
                                        {p.connection_test_passed === true && !isHubProvider && !isAgentShare && !isProviderShareExcluded(p) && (
                                            <TokenBankShareChipButton
                                                lang={lang ?? "zh-Hans"}
                                                providerName={p.name}
                                                apiURL={p.url}
                                                apiKey={p.key}
                                                protocol={p.protocol ?? ""}
                                                listModels={() => shareModelAccess.listModels(p)}
                                                probeModel={(model) => shareModelAccess.probeModel(p, model)}
                                                onRequestVerification={onRequestIdentityVerification}
                                            />
                                        )}
                                        </span>
                                    );
                                })}
                                {/* Never offer a destructive-looking empty state while the saved list is unresolved. */}
                                {providerListReady && (
                                    <ACPProviderDiscoveryPicker
                                        existingProviders={dlgProviders}
                                        t={t}
                                        onAdd={(newProvider) => {
                                            setDlgProviders(prev => {
                                                const next = [...prev, newProvider];
                                                setDlgSelectedIdx(next.length - 1);
                                                return next;
                                            });
                                            setDlgHubSelected(false);
                                            setDlgNonePicked(false);
                                            setDlgDirty(true);
                                            setDlgTested(false);
                                            setDlgTestResult(null);
                                        }}
                                    />
                                )}
                                {providerListReady && (
                                    <button
                                        type="button"
                                        className="llm-config-provider-chip"
                                        onClick={async () => {
                                            const contact = await showPrompt(
                                                t("Enter the peer's email or phone number to request Agent Share:", "输入对方的邮箱或手机号发起 Agent Share 申请：", "輸入對方的電子郵件或手機號碼發起 Agent Share 申請："),
                                                t("Add Agent Share", "添加 Agent Share", "新增 Agent Share"),
                                                { placeholder: t("email@example.com or phone", "邮箱或手机号", "電子郵件或手機號碼") },
                                            );
                                            if (!contact || !contact.trim()) return;
                                            try {
                                                await requestAgentShare(contact.trim(), "");
                                                setDlgToast({ ok: true, title: t("Agent Share", "Agent Share", "Agent Share"), detail: t("Agent Share request sent. Waiting for peer approval.", "已发送 Agent Share 申请，等待对方接受", "已發送 Agent Share 申請，等待對方接受") });
                                                const refreshed = await GetMaclawLLMProviders();
                                                if (refreshed?.providers) {
                                                    const nextProvs = refreshed.providers as unknown as LLMProvider[];
                                                    setProviders(nextProvs);
                                                    setDlgProviders(nextProvs);
                                                }
                                            } catch (err: any) {
                                                setDlgToast({ ok: false, title: t("Agent Share", "Agent Share", "Agent Share"), detail: err?.message || String(err) });
                                            }
                                        }}
                                    >
                                        + Agent Share
                                    </button>
                                )}
                                {providerListReady && (
                                    <button
                                        className={"llm-config-provider-chip llm-config-provider-chip--none" + (dlgIsNone && (!currentIsLocalImport || dlgNonePicked) ? " is-active" : "")}
                                        onClick={() => dlgSelectProvider(null)}
                                    >
                                        {t("None", "暂不配置")}
                                    </button>
                                )}
                            </div>
                        </div>

                        {/* Current-selection context. A locally imported agent stays the assistant
                            provider even though it is not selectable here. */}
                        {dlgIsNone && (currentIsLocalImport ? (
                            <div className="llm-config-alert llm-config-alert--info" role="status">
                                {t(`The chat agent currently uses the locally imported ${presetProviderDisplayName(lang, currentName)}. Local imports are not managed here; pick another provider to switch.`, `会话 Agent 当前使用本地导入的 ${currentName}。本地导入不在服务商管理范围内，选择其它服务商即可切换。`, `會話 Agent 當前使用本地匯入的 ${currentName}。本地匯入不在服務商管理範圍內，選擇其它服務商即可切換。`)}
                            </div>
                        ) : (
                            <div className="llm-config-alert llm-config-alert--danger">
                                {t("Without a provider, MaClaw remote will be disabled.", "不配置服务商，MaClaw 远程将失效。")}
                            </div>
                        ))}

                        {/* Hub-managed MaClaw Official details */}
                        {dlgHubSelected && hasHubEntitlement && (
                            <LLMConfigHubOfficialCard
                                t={t}
                                hubOfficial={hubOfficial}
                                hubModelOptions={hubModelOptions}
                                selectedHubModel={selectedHubModel}
                                onSelectModel={setDlgHubModel}
                            />
                        )}

                        {/* Provider config fields */}
                        {!dlgIsNone && dlgProvider && (
                            <div className="llm-config-form-card">
                                <LLMConfigProviderShareHeading
                                    lang={lang ?? "zh-Hans"}
                                    provider={dlgProvider}
                                    listModels={() => shareModelAccess.listModels(dlgProvider)}
                                    probeModel={(model) => shareModelAccess.probeModel(dlgProvider, model)}
                                    onRequestVerification={onRequestIdentityVerification}
                                />
                                {dlgProvider.is_agent_share && (
                                    <div
                                        className={"llm-config-alert " + (dlgProvider.agent_share_status === "paused" ? "llm-config-alert--danger" : "llm-config-alert--info")}
                                        style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10, marginBottom: 12 }}
                                    >
                                        <span>
                                            {dlgProvider.agent_share_status === "paused"
                                                ? t("This Agent Share has been paused by the peer.", "对方已暂停该 Agent Share 分享，当前不可调用。", "對方已暫停該 Agent Share 分享，目前不可呼叫。")
                                                : dlgProvider.agent_share_status === "pending"
                                                    ? t("Waiting for the peer to accept your Agent Share request.", "等待对方在通知中接受你的 Agent Share 申请。", "等待對方在通知中接受你的 Agent Share 申請。")
                                                    : t("Connected via Agent Share (standard OpenAI protocol).", "已通过 Agent Share 连接（标准 OpenAI 协议转发）。", "已透過 Agent Share 連線（標準 OpenAI 協議轉發）。")}
                                        </span>
                                        <div style={{ display: "flex", alignItems: "center", gap: 6 }}>
                                            <button
                                                type="button"
                                                className="btn-secondary"
                                                style={{ fontSize: 12, whiteSpace: "nowrap" }}
                                                onClick={async () => {
                                                    try {
                                                        await syncAgentShareConsumers();
                                                        const refreshed = await GetMaclawLLMProviders();
                                                        const nextProvs = (refreshed?.providers || []) as unknown as LLMProvider[];
                                                        setProviders(nextProvs);
                                                        setDlgProviders(nextProvs);
                                                        setDlgToast({ ok: true, title: t("Agent Share", "Agent Share", "Agent Share"), detail: t("Models and status synced.", "已刷新 Agent Share 状态与可用模型", "已重新整理 Agent Share 狀態與可用模型") });
                                                    } catch (err: any) {
                                                        setDlgToast({ ok: false, title: t("Agent Share", "Agent Share", "Agent Share"), detail: err?.message || String(err) });
                                                    }
                                                }}
                                            >
                                                {t("Refresh", "刷新模型", "重新整理模型")}
                                            </button>
                                            <button
                                                type="button"
                                                className="btn-secondary"
                                                style={{ fontSize: 12, color: "#dc2626", whiteSpace: "nowrap" }}
                                                onClick={async () => {
                                                    const sid = dlgProvider.agent_share_id || "";
                                                    if (!sid) return;
                                                    const isPending = dlgProvider.agent_share_status === "pending";
                                                    const ok = await showConfirm(
                                                        isPending
                                                            ? t(
                                                                "Cancel this Agent Share request? The pending request will also be cleared on the peer's side.",
                                                                "确定撤回该 Agent Share 申请吗？撤回后分享方的待处理请求也会同步清除。",
                                                                "確定撤回該 Agent Share 申請嗎？撤回後分享方的待處理請求也會同步清除。",
                                                            )
                                                            : t(
                                                                "Unbind and delete this Agent Share provider? The corresponding share instance will also be removed on the provider's side.",
                                                                "确定解除绑定并删除该 Agent Share 服务商吗？删除后分享方对应的分享实例也会同步清除。",
                                                                "確定解除綁定並刪除該 Agent Share 服務商嗎？刪除後分享方對應的分享實例也會同步清除。",
                                                            ),
                                                        isPending
                                                            ? t("Cancel Agent Share Request", "撤回 Agent Share 申请", "撤回 Agent Share 申請")
                                                            : t("Remove Agent Share", "删除 Agent Share", "刪除 Agent Share"),
                                                    );
                                                    if (!ok) return;
                                                    try {
                                                        await cancelOrRemoveAgentShareConsumer(sid);
                                                        const refreshed = await GetMaclawLLMProviders();
                                                        const nextProvs = (refreshed?.providers || []) as unknown as LLMProvider[];
                                                        setProviders(nextProvs);
                                                        setDlgProviders(nextProvs);
                                                        setDlgSelectedIdx(null);
                                                        setDlgToast({ ok: true, title: t("Agent Share", "Agent Share", "Agent Share"), detail: t("Agent Share removed.", "已移除该 Agent Share 服务商", "已移除該 Agent Share 服務商") });
                                                    } catch (err: any) {
                                                        setDlgToast({ ok: false, title: t("Agent Share", "Agent Share", "Agent Share"), detail: err?.message || String(err) });
                                                    }
                                                }}
                                            >
                                                {dlgProvider.agent_share_status === "pending"
                                                    ? t("Cancel Request", "撤回申请", "撤回申請")
                                                    : t("Unbind", "解除绑定", "解除綁定")}
                                            </button>
                                        </div>
                                    </div>
                                )}
                                {dlgProvider.import_source && (
                                    <p style={{ fontSize: "0.68rem", color: colors.textMuted, margin: "0 0 12px 0", lineHeight: 1.4 }}>
                                        {t(
                                            "Imported from a local agent. Connection details stay locked; choose a model and save.",
                                            "来自本机其它 Agent 的导入。连接信息已锁定，只需选择模型并保存。",
                                        )}
                                    </p>
                                )}

                                {/* Compact two-column form: 连接配置 | 认证与模型. One column
                                    stays when only the model section renders (imported agent). */}
                                {dlgProvider.is_agent_share ? (
                                    <div style={{ display: "flex", flexDirection: "column", gap: 14, fontSize: "0.8rem" }}>
                                        <div
                                            style={{
                                                display: "grid",
                                                gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))",
                                                gap: "10px 16px",
                                                padding: "12px 14px",
                                                borderRadius: 8,
                                                background: "var(--theme-surface-muted)",
                                                border: "1px solid var(--theme-border-subtle)",
                                            }}
                                        >
                                            <div style={{ display: "flex", flexDirection: "column", gap: 3 }}>
                                                <span style={{ fontSize: "0.7rem", color: colors.textMuted }}>{t("Peer", "分享方", "分享方")}</span>
                                                <strong style={{ fontSize: "0.84rem", wordBreak: "break-word" }}>{dlgProvider.agent_share_peer_label || dlgProvider.name}</strong>
                                            </div>
                                            <div style={{ display: "flex", flexDirection: "column", gap: 3 }}>
                                                <span style={{ fontSize: "0.7rem", color: colors.textMuted }}>{t("Protocol", "协议", "協議")}</span>
                                                <span>OpenAI Compatible ({t("read-only relay", "只读中继", "唯讀中繼")})</span>
                                            </div>
                                            <div style={{ display: "flex", flexDirection: "column", gap: 3 }}>
                                                <span style={{ fontSize: "0.7rem", color: colors.textMuted }}>{t("Default Model", "默认模型", "預設模型")}</span>
                                                <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace", fontSize: "0.78rem", fontWeight: 600 }}>
                                                    {dlgProvider.model || t("Not configured by peer yet", "对方尚未配置可用模型", "對方尚未配置可用模型")}
                                                </span>
                                            </div>
                                            <div style={{ display: "flex", flexDirection: "column", gap: 3 }}>
                                                <span style={{ fontSize: "0.7rem", color: colors.textMuted }}>{t("Context / Max Output", "上下文 / 最大输出", "上下文 / 最大輸出")}</span>
                                                <span style={{ fontVariantNumeric: "tabular-nums" }}>
                                                    {dlgProvider.context_length && dlgProvider.context_length > 0 ? dlgProvider.context_length.toLocaleString() : t("Default", "系统默认", "系統預設")}
                                                    {" / "}
                                                    {dlgProvider.max_output_tokens && dlgProvider.max_output_tokens > 0 ? dlgProvider.max_output_tokens.toLocaleString() : t("Default", "系统默认", "系統預設")}
                                                </span>
                                            </div>
                                        </div>

                                        {(() => {
                                            const uniqueModels = Array.from(new Set((dlgProvider.models || []).filter(Boolean)));
                                            return (
                                                <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
                                                    <span style={{ fontSize: "0.72rem", fontWeight: 600, color: colors.textMuted }}>
                                                        {t("Available Models", "可用模型列表", "可用模型列表")} ({uniqueModels.length})
                                                    </span>
                                                    {uniqueModels.length > 0 ? (
                                                        <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                                                            {uniqueModels.map((m) => {
                                                                const isDef = m === dlgProvider.model;
                                                                const lim = (dlgProvider.model_limits || []).find((x) => x.model?.toLowerCase() === m.toLowerCase());
                                                                const parts: string[] = [];
                                                                if (lim?.context_length && lim.context_length > 0) parts.push(`ctx ${lim.context_length >= 1000 ? `${Math.round(lim.context_length / 1000)}K` : lim.context_length}`);
                                                                if (lim?.max_output_tokens && lim.max_output_tokens > 0) parts.push(`out ${lim.max_output_tokens >= 1000 ? `${Math.round(lim.max_output_tokens / 1000)}K` : lim.max_output_tokens}`);
                                                                return (
                                                                    <span
                                                                        key={m}
                                                                        style={{
                                                                            display: "inline-flex",
                                                                            alignItems: "center",
                                                                            gap: 6,
                                                                            padding: "4px 9px",
                                                                            borderRadius: 6,
                                                                            fontSize: "0.74rem",
                                                                            fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
                                                                            background: isDef ? "var(--mc-btn-primary-bg, var(--theme-primary-soft))" : "var(--theme-surface-muted)",
                                                                            border: isDef ? "1px solid var(--mc-btn-primary-border, var(--theme-border))" : "1px solid var(--theme-border)",
                                                                            color: "var(--theme-text-primary)",
                                                                        }}
                                                                    >
                                                                        <span style={{ fontWeight: isDef ? 600 : 500 }}>{m}</span>
                                                                        {isDef && (
                                                                            <span style={{ fontSize: "0.66rem", fontFamily: "inherit", fontWeight: 600, color: "var(--mc-btn-primary-ink, var(--theme-text-primary))" }}>
                                                                                {t("Default", "默认", "預設")}
                                                                            </span>
                                                                        )}
                                                                        {parts.length > 0 && (
                                                                            <span style={{ fontSize: "0.66rem", fontFamily: "inherit", color: colors.textMuted }}>
                                                                                {parts.join(" · ")}
                                                                            </span>
                                                                        )}
                                                                    </span>
                                                                );
                                                            })}
                                                        </div>
                                                    ) : (
                                                        <span style={{ fontSize: "0.76rem", color: colors.textMuted }}>
                                                            {t("Waiting for the peer to assign models.", "等待对方配置可用模型。", "等待對方配置可用模型。")}
                                                        </span>
                                                    )}
                                                </div>
                                            );
                                        })()}
                                    </div>
                                ) : isACPProvider(dlgProvider) ? (
                                    <LLMConfigACPFields
                                        provider={dlgProvider}
                                        t={t}
                                        onChange={(patch) => {
                                            if (dlgSelectedIdx === null) return;
                                            setDlgProviders(prev => prev.map((p, i) => i === dlgSelectedIdx ? { ...p, ...patch, connection_test_passed: false } : p));
                                            setDlgDirty(true);
                                            setDlgTested(false);
                                            setDlgTestResult(null);
                                        }}
                                        onRemove={() => {
                                            if (dlgSelectedIdx === null) return;
                                            const removedIdx = dlgSelectedIdx;
                                            setDlgProviders(prev => {
                                                const next = prev.filter((_, i) => i !== removedIdx);
                                                const curIdx = next.findIndex(p => p.name === currentName && !isLocalImportProvider(p));
                                                if (curIdx >= 0) {
                                                    setDlgSelectedIdx(curIdx);
                                                    setDlgHubSelected(hasHubEntitlement && next[curIdx].name === HUB_SERVICE_PROVIDER_NAME);
                                                    setDlgNonePicked(false);
                                                    setDlgTested(next[curIdx].connection_test_passed === true);
                                                } else {
                                                    if (hasHubEntitlement) {
                                                        setDlgSelectedIdx(null);
                                                        setDlgHubSelected(true);
                                                        setDlgNonePicked(false);
                                                        setDlgTested(true);
                                                    } else {
                                                        const fallbackIdx = next.findIndex(p => p.connection_test_passed === true && !isLocalImportProvider(p));
                                                        setDlgSelectedIdx(fallbackIdx >= 0 ? fallbackIdx : null);
                                                        setDlgHubSelected(false);
                                                        setDlgNonePicked(fallbackIdx < 0);
                                                        setDlgTested(fallbackIdx >= 0);
                                                    }
                                                }
                                                return next;
                                            });
                                            setDlgDirty(true);
                                            setDlgTestResult(null);
                                        }}
                                    />
                                ) : (
                                <>
                                <div className="llm-config-form-columns">
                                {!dlgProvider.import_source && (
                                <div className="llm-config-form-section">
                                {/* Custom: the quick-fill select lives on the section head row
                                    so a known provider fills 连接配置 without a full label row. */}
                                {dlgProvider.is_custom ? (
                                    <div className="llm-config-form-section__head">
                                        <div className="llm-config-form-section__title">{t("Connection", "连接配置", "連接配置")}</div>
                                        <select
                                            className="llm-config-quickfill"
                                            aria-label={t("Quick-fill from known provider", "从已知服务商快速填充")}
                                            value=""
                                            onChange={e => dlgQuickFill(e.target.value)}
                                        >
                                            <option value="">{t("Auto-fill on select", "选择后自动填充")}</option>
                                            {KNOWN_OPENAI_ENDPOINTS.map(ep => (
                                                <option key={ep.name} value={ep.name}>{presetProviderDisplayName(lang, ep.name)} — {ep.model}</option>
                                            ))}
                                        </select>
                                    </div>
                                ) : (
                                    <div className="llm-config-form-section__title">{t("Connection", "连接配置", "連接配置")}</div>
                                )}

                                {/* Protocol selection — only for custom providers */}
                                {dlgProvider.is_custom && (
                                    <div style={{ marginBottom: 10 }}>
                                        <label style={labelStyle}>{t("API Protocol", "API 协议")}</label>
                                        <div style={{ display: "flex", gap: 6 }}>
                                            {(["openai", "anthropic"] as const).map(proto => {
                                                const active = (dlgProvider.protocol || "openai") === proto;
                                                return (
                                                    <button key={proto} onClick={() => dlgUpdateField("protocol", proto)}
                                                        className={"llm-config-option-btn" + (active ? " is-active" : "")}>
                                                        {proto === "openai" ? "OpenAI" : "Anthropic"}
                                                    </button>
                                                );
                                            })}
                                        </div>
                                        <p style={{ fontSize: "0.68rem", color: colors.textMuted, margin: "4px 0 0 0", lineHeight: 1.4 }}>
                                            {(dlgProvider.protocol || "openai") === "anthropic"
                                                ? t("Uses Anthropic Messages API (x-api-key auth)", "使用 Anthropic Messages API（x-api-key 鉴权）")
                                                : t("Uses OpenAI-compatible API (Bearer token auth)", "使用 OpenAI 兼容 API（Bearer Token 鉴权）")}
                                        </p>
                                    </div>
                                )}

                                {!dlgProvider.import_source && dlgProvider.is_custom && (
                                    <div className="llm-config-form-row">
                                        <div style={{ marginBottom: 10 }}>
                                            <label style={labelStyle}>{t("Provider Name", "服务商名称")}</label>
                                            <input style={inputStyle} value={dlgProvider.name}
                                                onChange={e => dlgUpdateField("name", e.target.value)}
                                                placeholder={t("Custom name", "自定义名称")}
                                                autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off" />
                                        </div>
                                        <div style={{ marginBottom: 10 }}>
                                            <label style={labelStyle}>{t("API URL", "API 地址 (URL)")}</label>
                                            <input style={inputStyle} value={dlgProvider.url}
                                                onChange={e => dlgUpdateField("url", e.target.value)}
                                                placeholder="https://api.openai.com/v1"
                                                autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off" />
                                        </div>
                                    </div>
                                )}

                                {!dlgProvider.import_source && !dlgProvider.is_custom && <div style={{ marginBottom: 10 }}>
                                    <label style={labelStyle}>
                                        {t("API URL", "API 地址 (URL)")}
                                        <span style={{ fontSize: "0.68rem", color: colors.textMuted, marginLeft: 6 }}>
                                            {t("(preset)", "（预设，无需修改）")}
                                        </span>
                                    </label>
                                    <input style={readonlyStyle} value={dlgProvider.url} readOnly tabIndex={-1} />
                                </div>}
                                </div>
                                )}

                                <div className="llm-config-form-section">
                                    <div className="llm-config-form-section__title">{dlgProvider.import_source
                                        ? t("Model", "模型", "模型")
                                        : t("Authentication & Model", "认证与模型", "認證與模型")}</div>

                                {/* Auth leads its column so the login action is visible without
                                    scrolling past the connection fields. */}
                                {!dlgProvider.import_source && (dlgProvider.auth_type === "oauth" ? (
                                    <LLMConfigOAuthFields
                                        provider={dlgProvider}
                                        oauthBusy={oauthBusy}
                                        testFailed={!!dlgTestResult && !dlgTestResult.ok}
                                        hint={oauthHint}
                                        t={t}
                                        onLogin={handleOAuthLogin}
                                        onCancel={() => {
                                            const name = dlgSelectedIdx !== null ? dlgProviders[dlgSelectedIdx]?.name : undefined;
                                            cancelActiveOAuth(name);
                                        }}
                                        onImported={async (msg) => {
                                            await refreshProviderList();
                                            setDlgDirty(false);
                                            onStatusChange?.(true, true);
                                            onProviderChanged?.();
                                            setDlgTestResult({ ok: true, msg });
                                        }}
                                        onImportError={(e) => setDlgTestResult({ ok: false, msg: String(e) })}
                                        onDevinToken={async (token) => {
                                            const msg = await completeDevinPastedToken(token);
                                            await refreshProviderList();
                                            setDlgDirty(false);
                                            onStatusChange?.(true, true);
                                            onProviderChanged?.();
                                            setDlgTestResult({ ok: true, msg: msg || t("Devin login successful", "Devin 登录成功") });
                                        }}
                                        onOAuthClientChange={(patch) => {
                                            if (dlgSelectedIdx === null) return;
                                            setDlgProviders(prev => prev.map((p, i) => i === dlgSelectedIdx ? { ...p, ...patch } : p));
                                            setDlgDirty(true);
                                        }}
                                    />
                                ) : dlgProvider.auth_type === "sso" ? (
                                    <LLMConfigCodeGenSSOFields
                                        provider={dlgProvider}
                                        busy={oauthBusy}
                                        t={t}
                                        onLogin={() => { void handleCodeGenSSOLogin(); }}
                                        onCancel={() => cancelActiveOAuth(dlgProvider.name)}
                                    />
                                ) : (
                                    <LLMConfigApiKeyFields
                                        provider={dlgProvider}
                                        loginBusy={openCodeLoginBusy}
                                        t={t}
                                        focusNonce={openCodeKeyFocusNonce}
                                        onUpdateKey={(key) => dlgUpdateField("key", key)}
                                        onOpenCodeLogin={() => { void handleOpenCodeLogin(); }}
                                        onZhipuLogin={handleOAuthLogin}
                                        onZhipuCancel={() => cancelActiveOAuth(dlgProvider.name)}
                                        zhipuLoginBusy={oauthBusy}
                                    />
                                ))}

                                <div style={{ marginBottom: 12 }}>
                                    <label style={labelStyle}>
                                        {t("Model Name", "模型名称")}
                                        {dlgProvider.import_source ? (
                                            <span style={{ fontSize: "0.68rem", color: colors.textMuted, marginLeft: 6 }}>
                                                {t("(select model)", "（选择模型）")}
                                            </span>
                                        ) : dlgProvider.auth_type === "sso" ? (
                                            <span style={{ fontSize: "0.68rem", color: colors.textMuted, marginLeft: 6 }}>
                                                {codegenModelsFetching ? t("(loading models...)", "（加载模型中...）") : t("(select model)", "（选择模型）")}
                                            </span>
                                        ) : dlgProvider.auth_type === "oauth" ? (
                                            <span style={{ fontSize: "0.68rem", color: colors.textMuted, marginLeft: 6 }}>
                                                {providerModels.length > 0
                                                    ? t("(select model)", "（选择模型）")
                                                    : t("(click Fetch to browse)", "（可点「获取」浏览）", "（可點「獲取」瀏覽）")}
                                            </span>
                                        ) : dlgProvider.is_custom ? (
                                            <span style={{ fontSize: "0.68rem", color: colors.textMuted, marginLeft: 6 }}>
                                                {providerModels.length > 0
                                                    ? t("(select model)", "（选择模型）")
                                                    : t("(click Fetch to browse)", "（可点「获取」浏览）", "（可點「獲取」瀏覽）")}
                                            </span>
                                        ) : (
                                            <span style={{ fontSize: "0.68rem", color: colors.textMuted, marginLeft: 6 }}>
                                                {providerModels.length > 0
                                                    ? t("(select model)", "（选择模型）")
                                                    : dlgProvider.name === "\u706b\u5c71\u5f15\u64ce Agent Plan"
                                                        ? t("(preset model, enter manually)", "（预设模型，请手动填写）", "（預設模型，請手動填寫）")
                                                        : t("(preset, click Fetch to browse)", "（预设，可点「获取」浏览）", "（預設，可點「獲取」瀏覽）")}
                                            </span>
                                        )}
                                    </label>
                                    {dlgProvider.import_source ? (
                                        <select
                                            data-testid="imported-agent-model-select"
                                            style={inputStyle}
                                            value={dlgProvider.model || ""}
                                            onChange={e => dlgUpdateField("model", e.target.value)}
                                        >
                                            {!providerModels.some(m => m.id === dlgProvider.model) && dlgProvider.model && (
                                                <option value={dlgProvider.model}>{dlgProvider.model}</option>
                                            )}
                                            {providerModels.map(m => (
                                                <option key={m.id} value={m.id}>{m.name && m.name !== m.id ? `${localizeModelNote(lang || "", m.name)} (${m.id})` : m.id}</option>
                                            ))}
                                        </select>
                                    ) : dlgProvider.auth_type === "sso" ? (
                                        /* SSO (CodeGen): auto-fetch model list */
                                        codegenModels.length > 0 ? (
                                            <select style={inputStyle} value={dlgProvider.model}
                                                onChange={e => dlgUpdateField("model", e.target.value)}>
                                                {!codegenModels.some(m => m.id === dlgProvider.model) && dlgProvider.model && (
                                                    <option value={dlgProvider.model}>{dlgProvider.model}</option>
                                                )}
                                                {codegenModels.map(m => (
                                                    <option key={m.id} value={m.id}>{m.name && m.name !== m.id ? `${localizeModelNote(lang || "", m.name)} (${m.id})` : m.id}</option>
                                                ))}
                                            </select>
                                        ) : (
                                            <input style={inputStyle} value={dlgProvider.model}
                                                onChange={e => dlgUpdateField("model", e.target.value)}
                                                placeholder={codegenModelsFetching ? t("Loading...", "加载中...") : t("Enter model name", "输入模型名称")}
                                                autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off" />
                                        )
                                    ) : (
                                        <ProviderModelCombobox
                                            selectedIdx={dlgSelectedIdx}
                                            value={dlgProvider.model || ""}
                                            models={providerModels}
                                            fetching={providerModelsFetching}
                                            error={providerModelsError}
                                            open={providerModelListOpen}
                                            canFetch={!!dlgProvider.url && dlgProvider.name !== "\u706b\u5c71\u5f15\u64ce Agent Plan"}
                                            onOpenChange={setProviderModelListOpen}
                                            onChange={value => dlgUpdateField("model", value)}
                                            onFetch={handleFetchProviderModels}
                                            lang={lang || ""}
                                            t={t}
                                        />
                                    )}
                                </div>
                                </div>
                                </div>

                                {!dlgProvider.import_source && (
                                <div className="llm-config-form-section llm-config-form-section--advanced">
                                    <button
                                        type="button"
                                        className="llm-config-form-section__toggle"
                                        aria-expanded={dlgAdvancedOpen}
                                        data-testid="llm-config-advanced-toggle"
                                        onClick={() => setDlgAdvancedOpen(v => !v)}
                                    >
                                        <span className="llm-config-form-section__title">
                                            {t("Advanced", "高级参数", "高級參數")}
                                            {advancedCustomCount > 0 && !dlgAdvancedOpen && (
                                                <span className="llm-config-form-section__toggle__badge">
                                                    {t(`${advancedCustomCount} set`, `已设置 ${advancedCustomCount} 项`, `已設定 ${advancedCustomCount} 項`)}
                                                </span>
                                            )}
                                        </span>
                                        <svg className="llm-config-form-section__toggle__chevron" viewBox="0 0 12 12" width="12" height="12" aria-hidden="true">
                                            <path d="M4.5 2.5l4 3.5-4 3.5" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
                                        </svg>
                                    </button>
                                    {dlgAdvancedOpen && <>
                                    <LLMConfigProviderLimitsFields
                                        provider={dlgProvider}
                                        t={t}
                                        onUpdateField={dlgUpdateField}
                                        onVisionChange={(supportsVision) => {
                                            if (dlgSelectedIdx === null) return;
                                            setDlgProviders(prev => prev.map((p, i) => i === dlgSelectedIdx ? withVisionResultForCurrentModel(p, supportsVision) : p));
                                            setDlgDirty(true);
                                            setDlgTestResult(null);
                                        }}
                                    />
                                    {/* User-Agent identity: an advanced, rarely-touched setting.
                                        Qoder's chat API carries the device token and
                                        normalizeQoderProvider always resets agent_type, so a
                                        selector here would only pick a value that silently never
                                        persists. Kimi Code's gateway only admits approved
                                        coding-agent identities and the backend pins the official
                                        Kimi CLI identity. MiniMax Code clears agent_type the same way. */}
                                    {!isQoderProvider(dlgProvider.name) && !isTraeProvider(dlgProvider.name) && !isLobsterAIProvider(dlgProvider.name) && !isKimiCodeProvider(dlgProvider.name) && !isMiniMaxCodeProvider(dlgProvider.name) && !isCursorProvider(dlgProvider.name) && !isDevEcoProvider(dlgProvider.name) && !isGeminiUltraProvider(dlgProvider.name) && <div style={{ marginBottom: 12 }}>
                                        <label style={labelStyle}>User-Agent</label>
                                        <div style={{ display: "flex", gap: 6, flexWrap: "wrap", alignItems: "center" }}>
                                            {KNOWN_USER_AGENTS.map(ua => (
                                                <button key={ua} onClick={() => customUserAgent.selectPreset(ua, value => dlgUpdateField("agent_type", value))}
                                                    className={"llm-config-option-btn" + (customUserAgent.presetActive(ua) ? " is-active" : "")}>
                                                    {ua}
                                                </button>
                                            ))}
                                            <button
                                                onClick={() => customUserAgent.selectCustom(value => dlgUpdateField("agent_type", value))}
                                                className={"llm-config-option-btn" + (customUserAgent.isCustom ? " is-active" : "")}>
                                                {t("Custom", "\u81ea\u5b9a\u4e49", "\u81ea\u8a02")}
                                            </button>
                                            {customUserAgent.isCustom && (
                                                <input style={{ ...inputStyle, flex: 1, minWidth: 120, margin: 0 }}
                                                    value={customUserAgent.inputValue}
                                                    onChange={e => customUserAgent.onInputChange(e.target.value, value => dlgUpdateField("agent_type", value))}
                                                    onBlur={e => customUserAgent.onInputBlur(e.target.value, value => dlgUpdateField("agent_type", value))}
                                                    placeholder={t("Custom User-Agent", "\u81ea\u5b9a\u4e49 User-Agent", "\u81ea\u8a02 User-Agent")}
                                                    autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off" />
                                            )}
                                        </div>
                                        <p style={{ fontSize: "0.68rem", color: colors.textMuted, margin: "4px 0 0 0", lineHeight: 1.4 }}>
                                            {!customUserAgent.editing && customUserAgent.currentAgent === "claude code 2.0"
                                                ? t("For providers requiring Claude Coding Plan identity (e.g. Kimi, Zhipu Coding)", "\u9002\u7528\u4e8e\u9700\u8981 Claude Coding Plan \u8eab\u4efd\u7684\u670d\u52a1\u5546\uff08\u5982 Kimi\u3001\u667a\u8c31\u7f16\u7a0b\uff09")
                                                : !customUserAgent.editing && customUserAgent.currentAgent === "Kilo Code"
                                                    ? t("For providers requiring Kilo Code client identity.", "\u9002\u7528\u4e8e\u9700\u8981 Kilo Code \u5ba2\u6237\u7aef\u8eab\u4efd\u7684\u670d\u52a1\u5546\u3002", "\u9069\u7528\u65bc\u9700\u8981 Kilo Code \u5ba2\u6237\u7aef\u8eab\u4efd\u7684\u670d\u52d9\u5546\u3002")
                                                : customUserAgent.isCustom
                                                    ? t("Uses the custom client identity you enter.", "\u4f7f\u7528\u4f60\u8f93\u5165\u7684\u81ea\u5b9a\u4e49\u5ba2\u6237\u7aef\u8eab\u4efd\u3002", "\u4f7f\u7528\u4f60\u8f38\u5165\u7684\u81ea\u5b9a\u4e49\u5ba2\u6237\u7aef\u8eab\u4efd\u3002")
                                                    : t("Most providers use OpenClaw identity (e.g. Zhipu Lobster)", "\u5927\u591a\u6570\u670d\u52a1\u5546\u4f7f\u7528 OpenClaw \u8eab\u4efd\uff08\u5982\u667a\u8c31\u9f99\u867e\uff09")}
                                        </p>
                                    </div>}
                                    </>}
                                </div>
                                )}
                                </>
                                )}
                            </div>
                        )}
                        </div>

                        {/* Pinned action bar */}
                        <div className="llm-config-dialog__footer">
                            <LLMConfigDialogFooter
                                dirty={dlgDirty || customUserAgent.pending}
                                error={dlgFailureReason}
                                errorTitle={dlgFailureTitle}
                                hubSelected={dlgHubSelected}
                                hubAlreadySynced={hubSelectionAlreadySynced}
                                hubModelDirty={hubModelDirty}
                                needsOAuthLogin={dlgNeedsOAuthLogin}
                                needsSSOLogin={dlgProvider?.auth_type === "sso" && !dlgProvider.key}
                                oauthBusy={oauthBusy}
                                saving={dlgSaving}
                                t={t}
                                tested={dlgTested && !customUserAgent.pending}
                                onCancel={closeDialog}
                                onSave={dlgHandleSave}
                                onSaveHub={dlgHandleSaveHubService}
                            />
                        </div>
                    </div>
                </div>
            )}

            <MobileQRCodeDialog open={qrDialogOpen} onClose={() => setQrDialogOpen(false)} providers={providers} currentName={currentName} lang={lang} />
        </div>
    );
}

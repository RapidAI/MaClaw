import { EventsOff, EventsOn } from '../../../wailsjs/runtime';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { startVisibleInterval } from '../../utils/visibleInterval';
import { ActivateRemote, CheckToolsStatus, ClearRemoteActivation, GetLastRemoteSmokeReport, GetRemoteActivationStatus, GetRemoteConnectionStatus, GetRemotePTYProbe, GetRemoteToolLaunchProbe, GetRemoteToolReadiness, InstallToolOnDemand, InterruptRemoteSession as InterruptRemoteSessionAPI, KillRemoteSession as KillRemoteSessionAPI, ListRemoteSessionSummaries, ListRemoteToolMetadata, ListValidProviders, LoadConfigForUI, PatchConfigFields, ProbeRemoteHub, ReconnectRemoteHub, RunRemoteToolSmoke, SendRemoteSessionInput, StartBrowserSession, VerifyRemoteActivation } from '../../../wailsjs/go/main/App';
import { corelib, main } from '../../../wailsjs/go/models';
import {
    buildRemoteToolMetaByName,
    buildVisibleRemoteTools,
    getRemoteLaunchDetail as buildRemoteLaunchDetail,
    getRemoteReadinessDetail as buildRemoteReadinessDetail,
    getRemoteSmokeDetail as buildRemoteSmokeDetail,
    getRemoteSuggestedAction as buildRemoteSuggestedAction,
    getRemoteToolConfigHint as buildRemoteToolConfigHint,
    getRemoteToolLabel as buildRemoteToolLabel,
    getRemoteToolSmokeHint as buildRemoteToolSmokeHint,
    getSelectedRemoteToolBadges,
    localizeExternalToolsDisabledText,
} from "./helpers";
import {
    TERMINAL_SESSION_STATUSES,
    type RemoteActivationStatus,
    type RemoteConnectionStatus,
    type RemoteSessionView,
    type RemoteSmokeReportView,
    type RemoteSuggestedAction,
    type RemoteToolLaunchProbeView,
    type RemoteToolMetadataView,
    type RemoteToolName,
    type RemoteToolReadinessView,
} from "./types";

type Translate = (key: string) => string;
type FormatText = (key: string, values?: Record<string, string>) => string;
type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;
type ShowToast = (message: string, duration?: number) => void;


const remoteExpiryDateFormatter = new Intl.DateTimeFormat(undefined, {
    year: "numeric",
    month: "numeric",
    day: "numeric",
});

const removedRemoteToolNames = new Set(["cursor", "gemini"]);

const atomicPatchFields = new Set([
    'remote_enabled',
    'remote_hub_url',
    'remote_hubcenter_url',
    'remote_email',
    'remote_mobile',
    'onboarding_done',
    'default_launch_mode',
    'remote_heartbeat_sec',
    'screen_dim_timeout_min',
    'bubao_retry_limit',
    'bubao_title_pet_animated',
    'bubao_max_concurrent_tasks',
    'bubao_patrol_config',
    'bubao_queue_restore_on_restart',
    'agent_response_timeout_sec',
    'skill_runner_timeout_sec',
    'maclaw_llm_timeout_sec',
    'audio_input_device_id',
    'audio_output_device_id',
    'workstation_mode',
    'security_policy_mode',
    'sandbox_mode',
    'network_level',
    'network_allowlist',
    'yolo_mode_allowed',
    'smart_route_enabled',
    'semantic_tool_scope_routing',
    'gossip_enabled',
    'file_outbound_enabled',
    'image_outbound_enabled',
    'skill_sources_allowed',
    'github_client_id',
    'maclaw_role_name',
    'maclaw_role_description',
    'im_progress_nudge_enabled',
    'silent_update_enabled',
    'qqbot_enabled',
    'qqbot_app_id',
    'qqbot_app_secret',
    'qqbot_owner_openid',
    'telegram_bot_enabled',
    'telegram_bot_token',
    'telegram_owner_chat_id',
    'messenger_enabled',
    'messenger_page_id',
    'messenger_page_access_token',
    'messenger_app_secret',
    'messenger_verify_token',
    'messenger_graph_api_version',
    'messenger_webhook_path',
    'messenger_listen_host',
    'messenger_listen_port',
    'messenger_allow_from',
    'messenger_dm_policy',
    'messenger_default_psid',
    'messenger_public_base_url',
    'lansenger_enabled',
    'lansenger_app_id',
    'lansenger_app_secret',
    'lansenger_gateway_url',
    'lansenger_wss_url',
    // Group-chat policy (OpenClaw / 蓝信 doc): must match PatchConfigFields whitelist.
    'lansenger_group_policy',
    'lansenger_require_mention',
    'lansenger_respond_to_at_all',
    'lansenger_auto_mention_reply',
    'lansenger_auto_quote_reply',
    'lansenger_group_knowledge_source_ids',
    'lansenger_group_allow_web_search',
    'lansenger_group_allow_all_directories',
    'lansenger_group_allowed_directories',
    'lansenger_allowed_group_ids',
    'lansenger_ignored_group_ids',
    'thirdparty_gateway_enabled',
    'thirdparty_gateway_token',
    'thirdparty_gateway_host',
    'thirdparty_gateway_port',
    'hardware_welcome_enabled',
    'hardware_welcome_text',
    'hardware_welcome_voice_id',
    'hardware_welcome_audio_path',
    'hardware_volume',
    'hardware_brightness',
    'pet_ambient_city',
    'embed_hw_accel',
]);

export const supportsAtomicRemoteConfigPatch = (patch: Record<string, unknown>): boolean => {
    const keys = Object.keys(patch);
    return keys.length > 0 && keys.every((key) => atomicPatchFields.has(key));
};

const isRemovedRemoteToolName = (tool?: string | null): boolean => (
    removedRemoteToolNames.has((tool || "").trim().toLowerCase())
);


const normalizeRemoteToolName = (tool?: string | null): RemoteToolName => {
    const normalized = (tool || "").trim().toLowerCase();
    if (!normalized || isRemovedRemoteToolName(normalized)) return "claude";
    return normalized as RemoteToolName;
};

type UseRemotePanelParams = {
    config: corelib.AppConfig | null;
    setConfig: (config: corelib.AppConfig) => void;
    getPendingDefaultLaunchMode?: () => 'local' | 'remote' | null;
    setToolStatuses: (statuses: any[]) => void;
    getSelectedProjectForRemote: () => string;
    selectedProjectForLaunch: string;
    navTab: string;
    translate: Translate;
    formatText: FormatText;
    localizeText: LocalizeText;
    showToastMessage: ShowToast;
    onDemandInstallingTool: string;
    setOnDemandInstallingTool: (tool: string) => void;
};

export function useRemotePanel(params: UseRemotePanelParams) {
    const {
        config,
        setConfig,
        getPendingDefaultLaunchMode,
        setToolStatuses,
        getSelectedProjectForRemote,
        selectedProjectForLaunch,
        navTab,
        translate,
        formatText,
        localizeText,
        showToastMessage,
        onDemandInstallingTool,
        setOnDemandInstallingTool,
    } = params;

    const configRef = useRef<corelib.AppConfig | null>(config);
    configRef.current = config;

    const [remoteActivationStatus, setRemoteActivationStatus] = useState<RemoteActivationStatus | null>(null);
    const [remoteConnectionStatus, setRemoteConnectionStatus] = useState<RemoteConnectionStatus | null>(null);
    const [remoteToolReadiness, setRemoteToolReadiness] = useState<RemoteToolReadinessView | null>(null);
    const [remotePTYProbe, setRemotePTYProbe] = useState<{ supported?: boolean; message?: string } | null>(null);
    const [remoteToolLaunchProbe, setRemoteToolLaunchProbe] = useState<RemoteToolLaunchProbeView | null>(null);
    const [remoteSmokeReport, setRemoteSmokeReport] = useState<RemoteSmokeReportView | null>(null);
    const [remoteSessions, setRemoteSessions] = useState<RemoteSessionView[]>([]);
    const [remoteToolMetadata, setRemoteToolMetadata] = useState<RemoteToolMetadataView[]>([]);
    const [remoteInputDrafts, setRemoteInputDrafts] = useState<Record<string, string>>({});
    const [remoteBusy, setRemoteBusy] = useState<string>("");
    const [selectedRemoteTool, setSelectedRemoteTool] = useState<RemoteToolName>("claude");
    const [invitationCodeRequired, setInvitationCodeRequired] = useState(false);
    const [invitationCode, setInvitationCodeRaw] = useState("");
    const [invitationCodeError, setInvitationCodeError] = useState("");
    const [providers, setProviders] = useState<Array<{name: string; model_id: string; is_default: boolean}>>([]);
    const [selectedProviderState, setSelectedProviderState] = useState<string>("");

    // Track session IDs that have been killed locally but may not yet be
    // reflected by the backend.  refreshRemotePanel will filter these out
    // so the optimistic removal isn't overwritten by a stale server response.
    const killedSessionIdsRef = useRef<Set<string>>(new Set());

    // Exponential backoff for server-side activation verification.
    // Starts at 30s, doubles on each consecutive failure (network error),
    // resets to 30s on success, caps at 5 minutes.
    const verifyNextAtRef = useRef<number>(0);
    const verifyIntervalRef = useRef<number>(30_000);

    const setInvitationCode = (code: string) => {
        setInvitationCodeRaw(code);
        if (invitationCodeError) setInvitationCodeError("");
    };

    const remoteToolMetaByName = useMemo(() => buildRemoteToolMetaByName(remoteToolMetadata), [remoteToolMetadata]);
    const visibleRemoteTools = useMemo(() => buildVisibleRemoteTools(remoteToolMetadata), [remoteToolMetadata]);
    const selectedRemoteToolInfo = remoteToolMetaByName[selectedRemoteTool];
    const selectedRemoteToolCanStart = selectedRemoteToolInfo?.can_start === true;
    const selectedRemoteToolUnavailableReason = localizeExternalToolsDisabledText(
        selectedRemoteToolInfo?.unavailable_reason || localizeText("cannot start", "无法启动", "無法啟動"),
        localizeText,
    );

    const getRemoteToolLabel = (tool: string): string => buildRemoteToolLabel(tool, remoteToolMetaByName);
    const getRemoteToolConfigHint = (tool: string): string => buildRemoteToolConfigHint(tool, remoteToolMetaByName, localizeText);
    const getRemoteToolSmokeHint = (tool: string): string => buildRemoteToolSmokeHint(tool, remoteToolMetaByName, localizeText);
    const getRemoteReadinessDetail = (): string => buildRemoteReadinessDetail({
        selectedRemoteTool,
        remoteToolReadiness,
        remoteToolMetaByName,
        getSelectedProjectForRemote,
        translate,
    });
    const getRemoteLaunchDetail = (): string => buildRemoteLaunchDetail({
        selectedRemoteTool,
        remoteToolLaunchProbe,
        remoteToolMetaByName,
        formatText,
    });
    const getRemoteSmokeDetail = (): string => buildRemoteSmokeDetail({
        remoteSmokeReport,
        translate,
    });
    const selectedRemoteToolBadges = getSelectedRemoteToolBadges(selectedRemoteToolInfo, translate, localizeText);
    const remoteSuggestedAction: RemoteSuggestedAction | null = buildRemoteSuggestedAction({
        selectedRemoteTool,
        selectedRemoteToolInfo,
        selectedRemoteToolCanStart,
        remoteActivationStatus,
        remoteConnectionStatus,
        remoteToolReadiness,
        remoteToolMetaByName,
        formatText,
        translate,
        config,
    });

    const getUseProxy = (): boolean => !!config?.projects?.find((p: any) => p.id === selectedProjectForLaunch)?.use_proxy;
    const toolConfig = useMemo(() => {
        if (!config) return null;
        return (config as any)[selectedRemoteTool] as corelib.ToolConfig | undefined;
    }, [config, selectedRemoteTool]);
    const currentProvider = (toolConfig?.current_model || "").trim();
    const getProviderForTool = useCallback((tool: RemoteToolName) => {
        if (!config) return "";
        return (((config as any)[tool] as corelib.ToolConfig | undefined)?.current_model || "").trim();
    }, [config]);
    const selectedProvider = selectedProviderState;
    const setSelectedProvider = useCallback((provider: string) => {
        const normalizedProvider = provider.trim();
        setSelectedProviderState(normalizedProvider);
        if (!config || !selectedRemoteTool) return;
        const currentToolConfig = (config as any)[selectedRemoteTool] as corelib.ToolConfig | undefined;
        if (!currentToolConfig || currentToolConfig.current_model === normalizedProvider) return;
        const pendingLaunchMode = getPendingDefaultLaunchMode?.() || null;
        const newConfig = new corelib.AppConfig({
            ...config,
            ...(pendingLaunchMode
                ? {
                    default_launch_mode: pendingLaunchMode,
                }
                : {}),
            [selectedRemoteTool]: {
                ...currentToolConfig,
                current_model: normalizedProvider,
            },
        });
        setConfig(newConfig);
        const patch: Record<string, any> = {
            tool_current_model: { tool: selectedRemoteTool, model: normalizedProvider },
        };
        if (pendingLaunchMode) {
            patch.default_launch_mode = pendingLaunchMode;
        }
        void PatchConfigFields(patch).then((saved) => {
            const confirmed = new corelib.AppConfig(saved);
            setConfig(confirmed);
            window.dispatchEvent(new CustomEvent("maclaw-config-changed", { detail: confirmed }));
        }).catch((err) => {
            console.error("Failed to sync remote provider selection:", err);
            showToastMessage(formatText("remoteSaveFailed", { error: String(err) }), 4000);
        });
    }, [config, formatText, getPendingDefaultLaunchMode, selectedRemoteTool, setConfig, showToastMessage]);

    // Lightweight refresh: only fetches session list (used for high-frequency events)
    const refreshSessionsOnly = useCallback(async () => {
        try {
            const sessions = await ListRemoteSessionSummaries();
            const sessionList = Array.isArray(sessions) ? sessions : [];
            for (const id of killedSessionIdsRef.current) {
                const s = sessionList.find((sess: RemoteSessionView) => sess.id === id);
                if (!s || TERMINAL_SESSION_STATUSES.has(String(s.status || s.summary?.status || "").toLowerCase())) {
                    killedSessionIdsRef.current.delete(id);
                }
            }
            const filtered = sessionList.filter((sess: RemoteSessionView) => {
                // Only filter out sessions that were killed locally (optimistic removal)
                if (killedSessionIdsRef.current.has(sess.id)) return false;
                return true;
            });
            setRemoteSessions((prev) => {
                if (prev.length === filtered.length && prev.every((item, idx) => {
                    const next = filtered[idx];
                    return item.id === next.id
                        && item.status === next.status
                        && item.updated_at === next.updated_at
                        && item.summary?.status === next.summary?.status
                        && item.summary?.progress_summary === next.summary?.progress_summary
                        && item.summary?.last_result === next.summary?.last_result
                        && item.summary?.current_task === next.summary?.current_task;
                })) {
                    return prev;
                }
                return filtered;
            });
        } catch (err) {
            console.error("Failed to refresh sessions:", err);
        }
    }, []);

    const refreshRemotePanel = async () => {
        try {
            // Always reload config from backend to pick up changes made by
            // backend operations (enrollment persists RemoteViewerToken,
            // hub connection refreshes it via auth.ok, etc.). Without this,
            // the frontend config state becomes stale and any subsequent
            // SaveConfig({ ...config, field: value }) call overwrites
            // backend-persisted fields (like RemoteViewerToken) with empty
            // values — the same race pattern as #11 SSO config overwrite.
            try {
                const freshConfig = await LoadConfigForUI();
                const pendingLaunchMode = getPendingDefaultLaunchMode?.() || null;
                const nextConfig = pendingLaunchMode
                    ? new corelib.AppConfig({ ...freshConfig, default_launch_mode: pendingLaunchMode })
                    : new corelib.AppConfig(freshConfig);
                const nextConfigJson = JSON.stringify(nextConfig);
                const currentConfig = configRef.current;
                if (!currentConfig || JSON.stringify(currentConfig) !== nextConfigJson) {
                    setConfig(nextConfig);
                }
            } catch {
                // Config reload failure is non-critical; continue with
                // stale state rather than blocking the entire panel refresh.
            }

            const [activation, connection, sessions, smokeSnapshot] = await Promise.all([
                GetRemoteActivationStatus(),
                GetRemoteConnectionStatus(),
                ListRemoteSessionSummaries(),
                GetLastRemoteSmokeReport(),
            ]);
            const nextActivationJson = JSON.stringify(activation);
            setRemoteActivationStatus((prev) => (prev && JSON.stringify(prev) === nextActivationJson ? prev : activation));
            const nextConnectionJson = JSON.stringify(connection);
            setRemoteConnectionStatus((prev) => (prev && JSON.stringify(prev) === nextConnectionJson ? prev : connection));
            const sessionList = Array.isArray(sessions) ? sessions : [];
            // Remove killed IDs from the tracking set once the backend confirms
            // they are truly inactive (or gone), so the set doesn't grow forever.
            for (const id of killedSessionIdsRef.current) {
                const s = sessionList.find((sess: RemoteSessionView) => sess.id === id);
                if (!s || TERMINAL_SESSION_STATUSES.has(String(s.status || s.summary?.status || "").toLowerCase())) {
                    killedSessionIdsRef.current.delete(id);
                }
            }
            // Filter out sessions that were killed locally but the backend
            // still reports as active (race condition). Skip state update if
            // the list is identical (especially when empty) to avoid 10s App re-renders.
            const filteredSessions = sessionList.filter((sess: RemoteSessionView) => {
                if (killedSessionIdsRef.current.has(sess.id)) return false;
                return true;
            });
            setRemoteSessions((prev) => {
                if (prev.length === 0 && filteredSessions.length === 0) return prev;
                if (prev.length === filteredSessions.length && JSON.stringify(prev) === JSON.stringify(filteredSessions)) {
                    return prev;
                }
                return filteredSessions;
            });
            if (smokeSnapshot?.exists && smokeSnapshot?.report) {
                const nextReport = smokeSnapshot.report;
                const nextReportJson = JSON.stringify(nextReport);
                setRemoteSmokeReport((prev) => (prev && JSON.stringify(prev) === nextReportJson ? prev : nextReport));
            }

            // Probe hub for invitation code requirement
            const latestConfig = configRef.current;
            const hubURL = latestConfig?.remote_hub_url?.trim();
            const email = latestConfig?.remote_email?.trim();
            if (hubURL && email && !activation?.activated) {
                try {
                    const probeResult = await ProbeRemoteHub(hubURL, email);
                    setInvitationCodeRequired(!!probeResult?.invitation_code_required);
                } catch {
                    // Probe failure is non-critical; don't block the panel
                }
            }

            // Verify activation with server: if the user was unbound or blocked
            // on the server side, clear local state so the UI reflects reality.
            // Uses exponential backoff: 30s → 60s → 120s → ... → 5min cap on
            // consecutive failures; resets to 30s on success.
            if (activation?.activated && Date.now() >= verifyNextAtRef.current) {
                try {
                    const stillValid = await VerifyRemoteActivation();
                    if (!stillValid) {
                        // Local state was cleared by the backend; re-fetch activation status
                        const freshActivation = await GetRemoteActivationStatus();
                        setRemoteActivationStatus(freshActivation);
                    }
                    // Success — reset interval to base
                    verifyIntervalRef.current = 30_000;
                } catch {
                    // Network/timeout — back off
                    verifyIntervalRef.current = Math.min(verifyIntervalRef.current * 2, 300_000);
                }
                verifyNextAtRef.current = Date.now() + verifyIntervalRef.current;
            }
        } catch (err) {
            console.error("Failed to refresh remote panel:", err);
        }
    };

    const refreshRemoteReadiness = async () => {
        const projectDir = getSelectedProjectForRemote();
        setRemoteBusy("readiness");
        try {
            const result = await GetRemoteToolReadiness(selectedRemoteTool, projectDir, getUseProxy());
            if (Array.isArray(result?.issues)) {
                result.issues = result.issues.map((item: string) => localizeExternalToolsDisabledText(String(item), localizeText));
            }
            setRemoteToolReadiness(result);
        } catch (err) {
            console.error(`Failed to get remote ${selectedRemoteTool} readiness:`, err);
            showToastMessage(formatText("remoteReadinessFailed", { error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    const refreshRemotePTYProbe = async () => {
        setRemoteBusy("pty");
        try {
            const result = await GetRemotePTYProbe();
            setRemotePTYProbe(result);
        } catch (err) {
            console.error("Failed to run ConPTY probe:", err);
            showToastMessage(formatText("remoteConptyFailed", { error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    const refreshRemoteLaunchProbe = async () => {
        const projectDir = getSelectedProjectForRemote();
        setRemoteBusy("launch");
        try {
            const result = await GetRemoteToolLaunchProbe(selectedRemoteTool, projectDir, getUseProxy());
            if (result?.message) {
                result.message = localizeExternalToolsDisabledText(String(result.message), localizeText);
            }
            setRemoteToolLaunchProbe(result);
        } catch (err) {
            console.error(`Failed to run ${selectedRemoteTool} launch probe:`, err);
            showToastMessage(formatText("remoteLaunchProbeFailedToast", { tool: getRemoteToolLabel(selectedRemoteTool), error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    const startBrowserAgent = async () => {
        setRemoteBusy("start-session");
        try {
            await StartBrowserSession({ reuse_existing: true });
            await refreshRemotePanel();
            showToastMessage(translate("remoteStartBrowser"), 3000);
        } catch (err) {
            console.error("Failed to start browser agent:", err);
            showToastMessage(formatText("remoteStartFailed", { error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    const runRemoteSmoke = async () => {
        if (selectedRemoteToolInfo?.can_start === false) {
            showToastMessage(externalToolsDisabledMessage(), 4000);
            return;
        }
        const projectDir = getSelectedProjectForRemote();
        setRemoteBusy("smoke");
        try {
            const result = await RunRemoteToolSmoke(selectedRemoteTool, projectDir, getUseProxy());
            setRemoteSmokeReport(result);
            await refreshRemotePanel();
            showToastMessage(formatText("remoteSmokeCompleted", { tool: getRemoteToolLabel(selectedRemoteTool) }), 3000);
        } catch (err) {
            console.error(`Failed to run remote ${selectedRemoteTool} smoke:`, err);
            showToastMessage(formatText("remoteSmokeFailed", { tool: getRemoteToolLabel(selectedRemoteTool), error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    const activateRemoteWithEmail = async () => {
        const remoteAccount = config?.remote_email?.trim() || "";
        if (!remoteAccount) {
            showToastMessage(translate("remoteEmailRequired"), 3000);
            return false;
        }
        if (remoteAccount.toLowerCase().startsWith("phone:")) {
            showToastMessage(localizeText("Please re-register with phone verification.", "请使用手机号验证码重新注册绑定。", "請使用手機號驗證碼重新註冊綁定。"), 4000);
            return false;
        }
        setRemoteBusy("activate");
        setInvitationCodeError("");
        try {
            await ActivateRemote(remoteAccount, invitationCode.trim(), (config as any).remote_mobile?.trim() || "");
            await refreshRemotePanel();
            showToastMessage(translate("remoteActivationCompleted"), 3000);
            return true;
        } catch (err) {
            const errMsg = String(err);
            if (errMsg.includes("INVITATION_CODE_REQUIRED")) {
                setInvitationCodeRequired(true);
                showToastMessage("请输入邀请码后重试", 3000);
            } else if (errMsg.includes("INVALID_INVITATION_CODE")) {
                setInvitationCodeRequired(true);
                setInvitationCodeError("邀请码无效或已被使用");
            } else if (errMsg.includes("INVITATION_EXPIRED")) {
                setInvitationCodeRequired(true);
                let expiredMsg = "用户已失效，请使用新的邀请码重新绑定";
                const expiresAtMatch = errMsg.match(/expires_at[:\s]*(\d{4}-\d{2}-\d{2}[T\s]\d{2}:\d{2}:\d{2}[^\s"]*)/i);
                if (expiresAtMatch) {
                    const expiresDate = new Date(expiresAtMatch[1]);
                    if (!isNaN(expiresDate.getTime())) {
                        expiredMsg += `（过期时间：${remoteExpiryDateFormatter.format(expiresDate)}）`;
                    }
                }
                setInvitationCodeError(expiredMsg);
                showToastMessage(expiredMsg, 4000);
            } else {
                console.error("Failed to activate remote:", err);
                showToastMessage(formatText("remoteActivationFailed", { error: errMsg }), 4000);
            }
            return false;
        } finally {
            setRemoteBusy("");
        }
    };

    const reconnectRemote = async () => {
        setRemoteBusy("reconnect");
        try {
            await ReconnectRemoteHub();
            await refreshRemotePanel();
            showToastMessage(translate("remoteReconnectHub"), 3000);
        } catch (err) {
            console.error("Failed to reconnect remote hub:", err);
            showToastMessage(formatText("remoteReconnectFailed", { error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    const externalToolsDisabledMessage = () => localizeText(
        "External programming tools are disabled. Use the built-in AI assistant.",
        "外部编程工具已停用，请使用内置 AI 助手。",
        "外部程式工具已停用，請使用內建 AI 助手。",
    );

    const startRemoteSession = async () => {
        if (selectedRemoteTool === "browser" && selectedRemoteToolCanStart) {
            await startBrowserAgent();
            return;
        }
        showToastMessage(externalToolsDisabledMessage(), 4000);
    };

    const quickStartRemoteSession = async (tool: RemoteToolName, _launchSource: "desktop" | "handoff" = "desktop") => {
        const info = remoteToolMetaByName[tool];
        if (tool === "browser" && info?.can_start !== false) {
            await startBrowserAgent();
            return;
        }
        showToastMessage(externalToolsDisabledMessage(), 4000);
    };

    const installSelectedRemoteTool = async () => {
        if (selectedRemoteToolInfo?.can_start === false) {
            showToastMessage(externalToolsDisabledMessage(), 4000);
            return;
        }
        if (selectedRemoteToolInfo?.installed) {
            showToastMessage(localizeText(
                `${getRemoteToolLabel(selectedRemoteTool)} is already installed`,
                `${getRemoteToolLabel(selectedRemoteTool)} 已安装，无需重复安装`,
                `${getRemoteToolLabel(selectedRemoteTool)} 已安裝，無需重複安裝`,
            ), 2500);
            return;
        }
        setOnDemandInstallingTool(selectedRemoteTool);
        setRemoteBusy("install-remote-tool");
        try {
            await InstallToolOnDemand(selectedRemoteTool);
            const [updatedStatuses, metadata] = await Promise.all([
                CheckToolsStatus(),
                ListRemoteToolMetadata(),
            ]);
            setToolStatuses(updatedStatuses);
            setRemoteToolMetadata(metadata || []);
            await refreshRemoteReadiness();
            showToastMessage(localizeText(
                `${getRemoteToolLabel(selectedRemoteTool)} installed`,
                `${getRemoteToolLabel(selectedRemoteTool)} 已安装`,
                `${getRemoteToolLabel(selectedRemoteTool)} 已安裝`,
            ), 3000);
        } catch (err) {
            console.error(`Failed to install remote tool ${selectedRemoteTool}:`, err);
            showToastMessage(formatText("remoteInstallFailed", { error: String(err) }), 4000);
        } finally {
            setOnDemandInstallingTool("");
            setRemoteBusy("");
        }
    };

const saveRemoteConfigField = async (patch: Partial<corelib.AppConfig>) => {
        const patchKeys = Object.keys(patch as Record<string, unknown>);
        if (supportsAtomicRemoteConfigPatch(patch as Record<string, unknown>)) {
            const pendingLaunchMode = getPendingDefaultLaunchMode?.() || null;
            const patchWithLaunchMode = pendingLaunchMode && !patchKeys.includes('default_launch_mode')
                ? { ...patch, default_launch_mode: pendingLaunchMode }
                : patch;
            const next = new corelib.AppConfig({ ...(config || {}), ...patchWithLaunchMode });
            setConfig(next);
            try {
                const saved = await PatchConfigFields(patchWithLaunchMode as Record<string, any>);
                const confirmed = new corelib.AppConfig(saved);
                setConfig(confirmed);
                window.dispatchEvent(new CustomEvent("maclaw-config-changed", { detail: confirmed }));
            } catch (err) {
                console.error("Failed to patch remote config:", err);
                if (config) setConfig(config);
                showToastMessage(formatText("remoteSaveFailed", { error: String(err) }), 4000);
                throw err;
            }
            return;
        }

        console.error("Unsupported remote config patch fields:", patchKeys);
        showToastMessage(formatText("remoteSaveFailed", { error: `unsupported fields: ${patchKeys.join(', ')}` }), 4000);
    };

    const sendRemoteInput = async (sessionID: string): Promise<boolean> => {
        const text = (remoteInputDrafts[sessionID] || "").trim();
        if (!text) return false;
        try {
            console.log(`[remote] sending input to ${sessionID}: ${JSON.stringify(text)}`);
            await SendRemoteSessionInput(sessionID, text + "\n");
            console.log(`[remote] input sent successfully to ${sessionID}`);
            setRemoteInputDrafts((prev) => ({ ...prev, [sessionID]: "" }));
            // Staggered refreshes so the user sees the tool's response sooner.
            for (const d of [300, 1000, 2500]) setTimeout(() => refreshSessionsOnly(), d);
            return true;
        } catch (err) {
            console.error("Failed to send remote input:", err);
            showToastMessage(formatText("remoteSendFailed", { error: String(err) }), 4000);
            return false;
        }
    };

    const interruptRemoteSession = async (sessionID: string) => {
        await InterruptRemoteSessionAPI(sessionID);
        setRemoteSessions((prev) => prev.map((session) => (
            session.id === sessionID
                ? {
                    ...session,
                    status: "waiting_input",
                    summary: { ...session.summary, status: "waiting_input" },
                }
                : session
        )));
        // Lightweight refresh to pick up the actual state after interrupt
        setTimeout(() => refreshSessionsOnly(), 800);
    };

    const killRemoteSession = async (sessionID: string) => {
        try {
            await KillRemoteSessionAPI(sessionID);
        } catch (err) {
            console.warn("KillRemoteSession error (may already be stopped):", err);
        }
        killedSessionIdsRef.current.add(sessionID);
        setRemoteSessions((prev) => prev.filter((session) => session.id !== sessionID));
        setRemoteInputDrafts((prev) => {
            const next = { ...prev };
            delete next[sessionID];
            return next;
        });
        // Lightweight refresh — the "closed" event from backend will also
        // trigger a full refresh, but this ensures immediate UI cleanup.
        setTimeout(() => refreshSessionsOnly(), 500);
    };

    const clearRemoteActivationState = async () => {
        setRemoteBusy("clear");
        try {
            await ClearRemoteActivation();
            await refreshRemotePanel();
            setRemoteToolReadiness(null);
            setRemoteToolLaunchProbe(null);
            setRemoteSmokeReport(null);
            showToastMessage(translate("remoteActivationCleared"), 3000);
        } catch (err) {
            console.error("Failed to clear remote activation:", err);
            showToastMessage(formatText("remoteClearFailed", { error: String(err) }), 4000);
        } finally {
            setRemoteBusy("");
        }
    };

    // Load remote tool metadata for any tool tab so the local/remote toggle renders correctly
    useEffect(() => {
        if (remoteToolMetadata.length > 0) return; // already loaded
        ListRemoteToolMetadata()
            .then((list) => {
                const tools = list || [];
                setRemoteToolMetadata(tools);
                const nextVisibleTools = tools.filter((tool) => tool.visible !== false && !isRemovedRemoteToolName(tool.name));
                if (nextVisibleTools.length > 0 && !nextVisibleTools.some((tool) => normalizeRemoteToolName(tool.name) === selectedRemoteTool)) {
                    setSelectedRemoteTool(normalizeRemoteToolName(nextVisibleTools[0].name));
                }
            })
            .catch((err) => console.error("Failed to load remote tool metadata:", err));
    }, []);

    useEffect(() => {
        if (navTab !== "settings" && navTab !== "remote") return;
        ListRemoteToolMetadata()
            .then((list) => {
                const tools = list || [];
                setRemoteToolMetadata(tools);
                const nextVisibleTools = tools.filter((tool) => tool.visible !== false && !isRemovedRemoteToolName(tool.name));
                if (nextVisibleTools.length > 0 && !nextVisibleTools.some((tool) => normalizeRemoteToolName(tool.name) === selectedRemoteTool)) {
                    setSelectedRemoteTool(normalizeRemoteToolName(nextVisibleTools[0].name));
                }
            })
            .catch((err) => console.error("Failed to load remote tool metadata:", err));
        refreshRemotePanel();
        // NOTE: refreshRemoteReadiness and refreshRemotePTYProbe are intentionally
        // NOT called here. They spawn child processes (e.g. "claude --version") which
        // flash a console window on Windows. Tool readiness detection should only run
        // in the coding tool launch/diagnostics UI — not on every tab switch.
    }, [navTab]);

    // Auto-poll remote panel status every 10 seconds as a fallback
    // (real-time updates are driven by the event listener below)
    useEffect(() => {
        if (navTab !== "settings" && navTab !== "remote") return;
        return startVisibleInterval(() => {
            refreshRemotePanel();
        }, 10000);
    }, [navTab]);

    // Listen for real-time session change events from the Go backend.
    // The backend emits: ("remote-session-changed", eventType, sessionID)
    // where eventType is one of: "created", "summary", "preview_delta",
    // "important_event", "input", "interrupt", "kill", "closed".
    //
    // Strategy:
    //  - "input" / "interrupt" / "kill": already handled optimistically, skip
    //  - "preview_delta" / "summary" / "important_event": lightweight session
    //    refresh with debounce (high frequency, only need session data)
    //  - "created" / "closed": full panel refresh (affects counts, connection)
    const sessionRefreshTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    useEffect(() => {
        if (!config?.remote_enabled) return;
        const cleanup = EventsOn("remote-session-changed", (...args: any[]) => {
            const eventType = typeof args[0] === "string" ? args[0] : "";

            // Skip events that are already handled optimistically by the UI
            if (eventType === "input" || eventType === "interrupt" || eventType === "kill") {
                return;
            }

            // Structural changes: full refresh
            if (eventType === "created" || eventType === "closed") {
                refreshRemotePanel();
                return;
            }

            // High-frequency data events: debounced lightweight refresh
            // (preview_delta, summary, important_event)
            if (sessionRefreshTimerRef.current) {
                clearTimeout(sessionRefreshTimerRef.current);
            }
            sessionRefreshTimerRef.current = setTimeout(() => {
                sessionRefreshTimerRef.current = null;
                refreshSessionsOnly();
            }, 300);
        });
        return () => {
            if (sessionRefreshTimerRef.current) {
                clearTimeout(sessionRefreshTimerRef.current);
                sessionRefreshTimerRef.current = null;
            }
            if (typeof cleanup === "function") cleanup();
            else EventsOff("remote-session-changed");
        };
    }, [config?.remote_enabled, refreshSessionsOnly]);

    // Listen for local PTY output changes.  The Go backend emits
    // "remote-state-changed" whenever a local session's output, summary,
    // or events change.  This fires *before* the hub relay, so it is the
    // fastest path for updating the UI when the desktop app owns the
    // session.  We debounce at 200ms to avoid excessive re-renders.
    const localStateTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    useEffect(() => {
        if (!config?.remote_enabled) return;
        const cleanup = EventsOn("remote-state-changed", () => {
            if (localStateTimerRef.current) {
                clearTimeout(localStateTimerRef.current);
            }
            localStateTimerRef.current = setTimeout(() => {
                localStateTimerRef.current = null;
                refreshSessionsOnly();
            }, 200);
        });
        return () => {
            if (localStateTimerRef.current) {
                clearTimeout(localStateTimerRef.current);
                localStateTimerRef.current = null;
            }
            if (typeof cleanup === "function") cleanup();
            else EventsOff("remote-state-changed");
        };
    }, [config?.remote_enabled, refreshSessionsOnly]);

    useEffect(() => {
        if (!selectedRemoteTool) return;
        const nextProvider = getProviderForTool(selectedRemoteTool);
        setSelectedProviderState(nextProvider);
    }, [getProviderForTool, selectedRemoteTool]);

    // Auto-restore activation status on startup once config is loaded.
    // Previously gated on config?.remote_enabled, but the sidebar lobster
    // indicator needs activation status regardless of remote_enabled so that
    // the "mobile registered" arc lights up without visiting settings first.
    useEffect(() => {
        if (config) {
            GetRemoteActivationStatus()
                .then((activation) => setRemoteActivationStatus(activation))
                .catch((err) => console.error("Failed to check remote activation on startup:", err));
        }
    }, [!!config]);

    useEffect(() => {
        if (!config) return;
        const normalizedTool = normalizeRemoteToolName(config.active_tool || selectedRemoteTool);
        if (normalizedTool === selectedRemoteTool) return;
        setSelectedRemoteTool(normalizedTool);
    }, [config?.active_tool, selectedRemoteTool]);

    useEffect(() => {
        setRemoteToolReadiness(null);
        setRemoteToolLaunchProbe(null);
        setRemoteSmokeReport(null);
    }, [selectedRemoteTool]);

    useEffect(() => {
        // Clear stale provider state immediately so a mid-flight "Start"
        // won't send a provider name that belongs to the previous tool.
        setProviders([]);
        setSelectedProviderState(currentProvider);
        ListValidProviders(selectedRemoteTool)
            .then((list) => {
                const providerList = Array.isArray(list) ? list : [];
                setProviders(providerList);
                const defaultProvider = providerList.find((p: any) => p.is_default);
                setSelectedProviderState(currentProvider || defaultProvider?.name || (providerList.length > 0 ? providerList[0].name : ""));
            })
            .catch((err) => console.error("Failed to load providers:", err));
    }, [currentProvider, selectedRemoteTool]);

    return {
        remoteActivationStatus,
        remoteConnectionStatus,
        remoteToolReadiness,
        remotePTYProbe,
        remoteToolLaunchProbe,
        remoteSmokeReport,
        remoteSessions,
        remoteInputDrafts,
        setRemoteInputDrafts,
        remoteBusy,
        selectedRemoteTool,
        setSelectedRemoteTool,
        remoteToolMetadata,
        visibleRemoteTools,
        selectedRemoteToolInfo,
        selectedRemoteToolCanStart,
        selectedRemoteToolUnavailableReason,
        selectedRemoteToolBadges,
        remoteSuggestedAction,
        getRemoteToolLabel,
        getRemoteToolConfigHint,
        getRemoteToolSmokeHint,
        getRemoteReadinessDetail,
        getRemoteLaunchDetail,
        getRemoteSmokeDetail,
        refreshRemotePanel,
        refreshSessionsOnly,
        refreshRemoteReadiness,
        refreshRemotePTYProbe,
        refreshRemoteLaunchProbe,
        runRemoteSmoke,
        activateRemoteWithEmail,
        reconnectRemote,
        startRemoteSession,
        quickStartRemoteSession,
        installSelectedRemoteTool,
        saveRemoteConfigField,
        sendRemoteInput,
        interruptRemoteSession,
        killRemoteSession,
        clearRemoteActivationState,
        onDemandInstallingTool,
        invitationCodeRequired,
        invitationCode,
        setInvitationCode,
        invitationCodeError,
        providers,
        selectedProvider,
        setSelectedProvider,
    };
}

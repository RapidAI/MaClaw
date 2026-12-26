import { useState, useRef, useEffect, useLayoutEffect, useCallback, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { QRCodeSVG } from 'qrcode.react';
import { CreateMobileAuthDesktopQRSession, LoadConfigForUI, PatchConfigFields } from '../../../wailsjs/go/main/App';
import type { SidebarCreditDisplayFormatters, SidebarCurrentProviderTokenUsage, SidebarHubCredits, SidebarLLMProviderSummary, SidebarTokenMeter } from '../../types/appShell';
import type { CodingAgentProgress, CodingAgentTurnSnapshot } from '../ai/CodingAgentProgressStatus';
import { isChineseLang, localizeText, normalizeLang } from '../../i18n';
import {
    aggregateIMConnectionKind,
    connectionStatusGlyphKind,
    connectionStatusLabel,
    imPendingIsConnecting,
    type IMConnectionKind,
} from '../settings/imSettingsShared';
import { CodingAgentSidebarStatus } from './CodingAgentSidebarStatus';
import { IconAlert } from '../ai/WorkbenchIcons';
import { usePinnedNotifications } from '../ai/usePinnedNotifications';
import { PinnedMessageBanner } from './PinnedMessageBanner';
import {
    centeredDropdownLeft,
    computeProviderDropdownPos,
    providerDropdownPosEqual,
    statusPopoverWidth,
    type ProviderDropdownPos,
} from './sidebarProviderDropdownPos';
import { formatWorkbenchTaskCountLine, type WorkbenchTaskCounts } from './backgroundTaskCount';
import { showHubCreditActionFor, useSidebarUsage } from '../../utils/sidebarUsageStore';
import { useSharedUnreadCount } from '../ai/useNotifications';
import { contactedProfileForExecution, contactedProfileModel, contactedProfileProviderName, foregroundRoleSeparatesTurn, type ContactedProfileSummary } from '../../utils/contactedModelRoute';
import { capabilityBandName, capabilityModelMenuLabel, capabilityMultiplierFor, orderCapabilityModels } from '../../utils/capabilityModelLabel';
import { presetProviderDisplayName } from '../remote/presetProviderLabel';

const sidebarQRExpiryFormatter = new Intl.DateTimeFormat(undefined, {
    year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit',
});

export type LLMProfileStatusSummary = {
    profile: 'assistant' | 'coding';
    provider_name?: string;
    model?: string;
    inherit_assistant?: boolean;
    configured?: boolean;
    health?: string;
    checked_at?: string;
    reason_code?: string;
};

type SidebarSystemStatusProps = SidebarCreditDisplayFormatters & {
    lang: string;
    maclawLLMOnline: boolean;
    showLansenger?: boolean;
    remoteActivationStatus: any;
    qqBotStatus: string;
    telegramStatus: string;
    weixinStatus: string;
    lansengerStatus: string;
    messengerStatus?: string;
    /**
     * Channel switch from settings. `false` means the user already turned it
     * off, so the chip must drop "已连接" immediately. The gateway event can
     * lag until the socket read and any in-flight handler finish.
     * Omit the prop to keep the live gateway status.
     */
    qqBotEnabled?: boolean;
    telegramEnabled?: boolean;
    weixinEnabled?: boolean;
    lansengerEnabled?: boolean;
    messengerEnabled?: boolean;
    backgroundTaskCount?: number;
    /** Live counts for the task-monitor tabs shown on the workbench status card. */
    workbenchTaskCounts?: WorkbenchTaskCounts;
    /**
     * In-progress bot tasks for this account. Pass a number only when the
     * current client has a Bot grant; omit it to leave Bot off the status row.
     */
    botTaskCount?: number;
    /** Opens System > Monitor with the background-task view selected. */
    onOpenBackgroundTasks?: () => void;
    localLLMCacheEnabled?: boolean;
    sidebarCurrentProviderTokenUsage?: SidebarCurrentProviderTokenUsage;
    sidebarHubCredits?: SidebarHubCredits | null;
    unlimitedHubCreditText: string;
    noHubAuthorizationText: string;
    showHubCreditAction?: boolean;
    openHubCreditsPage: () => void;
    openServiceRedeemPage?: () => void;
    openLLMSettingsPage?: () => void;
    openIMSettingsPage?: () => void;
    openHubCardStorePage?: () => void;
    codingAgentProgress?: CodingAgentProgress | null;
    codingAgentTurnSnapshot?: CodingAgentTurnSnapshot | null;
    /** Prefer explicit theme so coding-agent chrome remaps failure amber on dark. */
    isDark?: boolean;
    /** List of providers that are confirmed available (configured + tested online, or official with valid credits). */
    availableProviders?: SidebarLLMProviderSummary[];
    /** Called with a stable provider id when user selects a different provider. */
    onSwitchProvider?: (providerID: string) => void;
    /** Current model id for the active provider (from LLM settings). */
    currentModel?: string;
    /** Model options for the active provider (fetched catalog + configured fallback). */
    modelOptions?: string[];
    modelMultipliers?: Record<string, number>;
    modelsLoading?: boolean;
    /** Called when user selects a model under the current provider. */
    onSwitchModel?: (modelId: string) => void;
    /** Called when the dropdown opens so the parent can refresh model options. */
    onOpenModelMenu?: () => void;
    /** Discards an uncommitted provider choice when the menu closes. */
    onDismissModelMenu?: () => void;
    /** Multi-model council (MoA) session sticky state for the quick menu. */
    moaSticky?: {
        available: boolean;
        active: boolean;
        label?: string;
        preset?: string;
        presets?: Array<{ id: string; display_name?: string; ref_count?: number; enabled?: boolean }>;
    };
    /** Toggle sticky multi-model council for this session (optional preset id). */
    onToggleMoASticky?: (on: boolean, presetId?: string) => void;
    /** Both profiles remain visible even while quick controls focus one scope. */
    profileSummaries?: { assistant?: LLMProfileStatusSummary; coding?: LLMProfileStatusSummary; foreground?: ContactedProfileSummary | null } | null;
    activeProfile?: 'assistant' | 'coding' | 'none';
    codingInheritsAssistant?: boolean;
    providerSelectionPending?: boolean;
    profileSavePending?: boolean;
    /** Show the floating pinned-message promo banner above the status row (default true). */
    showPinnedBanner?: boolean;
};

type WorkbenchTokenPeriod = 'total' | 'today' | 'week' | 'month';

const workbenchTokenPeriodOrder: WorkbenchTokenPeriod[] = ['total', 'today', 'week', 'month'];

function nextWorkbenchTokenPeriod(current: WorkbenchTokenPeriod): WorkbenchTokenPeriod {
    const index = workbenchTokenPeriodOrder.indexOf(current);
    return workbenchTokenPeriodOrder[(index + 1) % workbenchTokenPeriodOrder.length];
}

function workbenchTokenPeriodText(period: WorkbenchTokenPeriod, lang: string): string {
    switch (period) {
        case 'today':
            return localizeText(lang, "Today's tokens", '本日 Token', '本日 Token');
        case 'week':
            return localizeText(lang, "This week's tokens", '本周 Token', '本週 Token');
        case 'month':
            return localizeText(lang, "This month's tokens", '本月 Token', '本月 Token');
        default:
            return localizeText(lang, 'Cumulative tokens', '累计 Token', '累計 Token');
    }
}

function workbenchTokenAmount(period: WorkbenchTokenPeriod, usage: SidebarTokenMeter): number {
    switch (period) {
        case 'today':
            return Number(usage.today || 0);
        case 'week':
            return Number(usage.week || 0);
        case 'month':
            return Number(usage.month || 0);
        default:
            return Number(usage.total || 0);
    }
}

const STATUS_DOT = String.fromCharCode(0x25cf);
const CREDIT_SEPARATOR = ` ${String.fromCharCode(0x00b7)} `;
/** Check mark (✓) for selected provider / council rows — not the literal "OK". */
const DROPDOWN_CHECK = '\u2713';

/* Collapsed status line + popover knobs (module scope: used inside stable callbacks). */
const STATUS_LINE_MIN_WIDTH = 280;
/** Horizontal gap the popover keeps to the sidebar edges (mirrors the row inset). */
const STATUS_LINE_EDGE_GAP = 8;
const STATUS_LINE_MIN_ABOVE = 200;
const STATUS_LINE_CLOSE_DELAY = 200;
/** Width of the mobile-QR / remote-connect popover anchored to the devices icon. */
const DEVICES_POP_WIDTH = 236;

const textForLang = localizeText;

function mongolianStatus(lang: string): boolean {
    return normalizeLang(lang) === 'mn';
}

/** Short labels for the narrow status card. Hover text keeps the full phrase. */
const MN_STATUS = {
    fiveHour: '5ц',
    fiveHourDetail: '5 цаг',
    fiveHourRollingDetail: 'Сүүлийн 5 цаг',
    daily: 'Өдөр',
    dailyDetail: 'Өдрийн хязгаар',
    openService: 'Үйлчилгээ нээх',
    background: 'Арын',
    scheduled: 'Хуваарь',
    scheduledDetail: 'Хуваарьт',
    passthrough: 'Дамжуулалт',
    openTasks: 'Даалгаврын хяналт нээх',
    tasks: 'Даалгавар',
} as const;

type WorkbenchLimitLine = { label: string; value: string; text: string; detail?: string };

type IMChannelSnapshot = { label: string; status: string };

function displayedIMChannelStatus(enabled: boolean | undefined, status: string): string {
    if (enabled === false) return 'disconnected';
    return status;
}

/** True when the legacy switch or any multi-bot profile is turned on. */
export function isLansengerChannelEnabled(config: { lansenger_enabled?: boolean; lansenger_bots?: Array<{ enabled?: boolean }> } | null | undefined): boolean {
    if (config?.lansenger_enabled === true) return true;
    const bots = config?.lansenger_bots;
    return Array.isArray(bots) && bots.some((bot) => bot?.enabled === true);
}

function imWorkbenchStatusText(
    kind: IMConnectionKind,
    channels: IMChannelSnapshot[],
    lang: string,
    onlineText: string,
    offlineText: string,
): string {
    if (kind === 'online') {
        const connected = channels
            .filter((channel) => connectionStatusGlyphKind(channel.status) === 'ok')
            .map((channel) => channel.label);
        if (connected.length > 0) return connected.join(CREDIT_SEPARATOR);
        return `IM ${onlineText}`;
    }
    if (kind === 'pending') {
        return imPendingIsConnecting(channels.map((channel) => channel.status))
            ? textForLang(lang, 'IM connecting', 'IM 连接中', 'IM 連線中')
            : textForLang(lang, 'IM paused', 'IM 已暂停', 'IM 已暫停');
    }
    if (kind === 'error') return textForLang(lang, 'IM error', 'IM 错误', 'IM 錯誤');
    return `IM ${offlineText}`;
}

function VisionProviderIcon() {
    return (
        <svg className="sidebar-system-status__provider-vision-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
            <rect x="1.5" y="3" width="9.5" height="8" rx="1.4" />
            <circle cx="4.25" cy="5.7" r="1" />
            <path d="m2.8 9 2.5-2.35 1.75 1.55 1.25-1.05L10.1 9" />
            <path d="M12.4 2v2.2M11.3 3.1h2.2M12.4 11.8V14M11.3 12.9h2.2" />
        </svg>
    );
}

const formatRetryAfter = (seconds: number, retryAfterAt: string, lang: string) => {
    let totalSeconds = Number(seconds || 0);
    if (totalSeconds <= 0 && retryAfterAt) {
        const retryAt = new Date(retryAfterAt).getTime();
        if (!Number.isNaN(retryAt)) totalSeconds = Math.max(0, Math.ceil((retryAt - Date.now()) / 1000));
    }
    if (totalSeconds <= 0) return '';
    const minute = 60;
    const hour = 60 * minute;
    const day = 24 * hour;
    if (totalSeconds >= day) return textForLang(lang, `about ${Math.ceil(totalSeconds / day)}d`, `\u7ea6 ${Math.ceil(totalSeconds / day)} \u5929`, `\u7d04 ${Math.ceil(totalSeconds / day)} \u5929`);
    if (totalSeconds >= hour) return textForLang(lang, `about ${Math.ceil(totalSeconds / hour)}h`, `\u7ea6 ${Math.ceil(totalSeconds / hour)} \u5c0f\u65f6`, `\u7d04 ${Math.ceil(totalSeconds / hour)} \u5c0f\u6642`);
    return textForLang(lang, `about ${Math.max(1, Math.ceil(totalSeconds / minute))}m`, `\u7ea6 ${Math.max(1, Math.ceil(totalSeconds / minute))} \u5206\u949f`, `\u7d04 ${Math.max(1, Math.ceil(totalSeconds / minute))} \u5206\u9418`);
};

const formatHubCreditStateText = (status: string, retryText: string, lang: string) => {
    const withRetry = (enPrefix: string, zhPrefix: string, zhHantPrefix: string, enSuffix: string, zhSuffix: string, zhHantSuffix: string) => {
        if (!retryText) return textForLang(lang, enPrefix, zhPrefix, zhHantPrefix);
        const separator = CREDIT_SEPARATOR.trim();
        return textForLang(lang, `${enPrefix} ${separator} ${retryText} ${enSuffix}`, `${zhPrefix} ${separator} ${retryText}${zhSuffix}`, `${zhHantPrefix} ${separator} ${retryText}${zhHantSuffix}`);
    };
    if (status === 'period_limited') {
        return withRetry('Period limit', '\u5468\u671f\u9650\u989d', '\u9031\u671f\u9650\u984d', 'to recover', '\u540e\u6062\u590d', '\u5f8c\u6062\u5fa9');
    }
    if (status === 'queued') {
        return withRetry('Starts later', '\u5f85\u751f\u6548', '\u5f85\u751f\u6548', 'to start', '\u540e\u751f\u6548', '\u5f8c\u751f\u6548');
    }
    if (status === 'exhausted') {
        return textForLang(lang, 'Exhausted', '\u989d\u5ea6\u5df2\u7528\u5c3d', '\u984d\u5ea6\u5df2\u7528\u76e1');
    }
    if (status === 'expired') {
        return textForLang(lang, 'Expired', '\u6388\u6743\u5df2\u8fc7\u671f', '\u6388\u6b0a\u5df2\u904e\u671f');
    }
    return '';
};

function SidebarPinnedBannerHost({ lang, anchorRef }: { lang: string; anchorRef: RefObject<HTMLDivElement | null> }) {
    const { visibleMessages, dismissAll, acknowledge } = usePinnedNotifications();
    if (visibleMessages.length === 0) return null;
    return (
        <PinnedMessageBanner
            messages={visibleMessages}
            lang={lang}
            anchorRef={anchorRef}
            onDismiss={dismissAll}
            onAcknowledge={acknowledge}
        />
    );
}

export const SidebarSystemStatus = ({
    lang,
    maclawLLMOnline,
    showLansenger = false,
    remoteActivationStatus,
    qqBotStatus,
    telegramStatus,
    weixinStatus,
    lansengerStatus,
    messengerStatus = '',
    qqBotEnabled,
    telegramEnabled,
    weixinEnabled,
    lansengerEnabled,
    messengerEnabled,
    backgroundTaskCount = 0,
    workbenchTaskCounts,
    botTaskCount,
    onOpenBackgroundTasks,
    localLLMCacheEnabled = false,
    sidebarCurrentProviderTokenUsage: sidebarUsageProp,
    sidebarHubCredits: sidebarCreditsProp,
    formatSidebarTokens,
    formatSidebarHubExpiry,
    formatSidebarHubTotalCredits,
    formatSidebarHubUsedCredits,
    formatSidebarCredit,
    unlimitedHubCreditText,
    noHubAuthorizationText,
    showHubCreditAction: showHubCreditActionProp,
    openHubCreditsPage,
    openServiceRedeemPage,
    openLLMSettingsPage,
    openIMSettingsPage,
    openHubCardStorePage,
    codingAgentProgress = null,
    codingAgentTurnSnapshot = null,
    isDark,
    availableProviders = [],
    onSwitchProvider,
    currentModel = '',
    modelOptions = [],
    modelMultipliers,
    modelsLoading = false,
    onSwitchModel,
    onOpenModelMenu,
    onDismissModelMenu,
    moaSticky,
    onToggleMoASticky,
    profileSummaries,
    activeProfile = 'none',
    codingInheritsAssistant = false,
    providerSelectionPending = false,
    profileSavePending = false,
    showPinnedBanner = true,
}: SidebarSystemStatusProps) => {
    const liveSidebarUsage = useSidebarUsage();
    const sidebarCurrentProviderTokenUsage = sidebarUsageProp ?? liveSidebarUsage.usage;
    const sidebarHubCredits = sidebarCreditsProp === undefined ? liveSidebarUsage.credits : sidebarCreditsProp;
    const showHubCreditAction = showHubCreditActionProp ?? showHubCreditActionFor(sidebarHubCredits);
    const menuShowsCapabilityFee = availableProviders[0]?.isHubService === true;
    const modelFeeLabel = (modelId: string, showDefault = menuShowsCapabilityFee) => capabilityModelMenuLabel(modelId, capabilityMultiplierFor(modelId, modelMultipliers), showDefault);
    const baseProviderCanonical = String(sidebarCurrentProviderTokenUsage.provider || '').trim();
    const baseProviderLabel = presetProviderDisplayName(lang, baseProviderCanonical)
        || textForLang(lang, 'Not configured', '\u672a\u914d\u7f6e', '\u672a\u8a2d\u5b9a');
    const moaBadge = moaSticky?.active
        ? textForLang(lang, 'council', '\u4f1a\u8bca', '\u6703\u8a3a')
        : '';
    const providerLabel = moaBadge ? `${baseProviderLabel} · ${moaBadge}` : baseProviderLabel;
    const isOfficialProvider = !!sidebarCurrentProviderTokenUsage.isHubService;
    // The quick switcher edits the assistant or coding assignment. The card
    // meter follows the role that assignment does not name.
    const workbenchUsage = sidebarCurrentProviderTokenUsage.contacted ?? sidebarCurrentProviderTokenUsage;
    const workbenchIsOfficial = !!workbenchUsage.isHubService;
    // The icon is a positive capability signal. Never infer it from a model
    // name or an unknown probe result: false/undefined must stay text-only.
    const supportsVision = sidebarCurrentProviderTokenUsage.supportsVision === true;
    const visionCapabilityText = supportsVision
        ? textForLang(lang, 'Supports image input', '\u652f\u6301\u56fe\u7247\u8f93\u5165', '\u652f\u63f4\u5716\u7247\u8f38\u5165')
        : '';
    const providerDisplayTitle = visionCapabilityText
        ? `${providerLabel}${CREDIT_SEPARATOR}${visionCapabilityText}`
        : providerLabel;
    const profileShowsCapabilityFee = (providerName: string) => {
        const name = providerName.trim();
        if (!name) return false;
        return availableProviders.some((provider) => provider.isHubService === true && String(provider.name || '').trim() === name);
    };
    const profileStatusLabel = (summary: LLMProfileStatusSummary | undefined, fallback: string) => {
        const provider = String(summary?.provider_name || '').trim();
        const model = String(summary?.model || '').trim();
        const modelLabel = model ? modelFeeLabel(model, profileShowsCapabilityFee(provider)) : '';
        const providerLabelText = presetProviderDisplayName(lang, provider);
        return provider && modelLabel ? `${providerLabelText}${CREDIT_SEPARATOR}${modelLabel}` : fallback;
    };
    const assistantSummary = profileSummaries?.assistant;
    const codingSummary = profileSummaries?.coding;
    const onlineText = textForLang(lang, 'Online', '\u5728\u7ebf', '\u5728\u7dda');
    const offlineText = textForLang(lang, 'Offline', '\u79bb\u7ebf', '\u96e2\u7dda');
    // Collapsed account line: prefer the email, fall back to the phone number.
    // "Online" here is account-level (machine bound to the hub), not the LLM probe.
    const accountEmail = String(remoteActivationStatus?.email || '').trim();
    const accountPhone = String(remoteActivationStatus?.phone_number || '').trim();
    const accountIdentity = accountEmail || accountPhone;
    const accountOnline = !!remoteActivationStatus?.activated;
    const accountInitial = accountIdentity ? accountIdentity.charAt(0).toUpperCase() : '';
    const notSignedInText = textForLang(lang, 'Not signed in', '未登录', '未登入');
    const accountStateText = accountIdentity ? (accountOnline ? onlineText : offlineText) : notSignedInText;
    const accountLineAria = accountIdentity
        ? textForLang(
            lang,
            `${accountIdentity}, ${accountOnline ? 'online' : 'offline'}. Hover for system status`,
            `${accountIdentity}${accountOnline ? '在线' : '离线'}，悬停查看系统状态`,
            `${accountIdentity}${accountOnline ? '在線' : '離線'}，懸停查看系統狀態`,
        )
        : textForLang(
            lang,
            'Not signed in. Hover for system status',
            '未登录，悬停查看系统状态',
            '未登入，懸停查看系統狀態',
        );
    const profileHealthText = (health?: string) => {
        switch (health) {
            case 'configured': return textForLang(lang, 'Available', '可用', '可用');
            case 'unavailable': return textForLang(lang, 'Unavailable', '不可用', '不可用');
            case 'invalid': return textForLang(lang, 'Invalid', '配置无效', '設定無效');
            default: return textForLang(lang, 'Unverified', '未验证', '未驗證');
        }
    };
    const profileHealthColor = (health?: string) => health === 'configured'
        ? 'var(--theme-success, #11813a)'
        : health === 'unavailable' || health === 'invalid'
            ? 'var(--theme-danger, #b74a4a)'
            : 'var(--theme-text-secondary)';
    const assistantProfileLabel = profileStatusLabel(assistantSummary, textForLang(lang, 'Not configured', '未配置', '未設定'));
    // Inherit is a relationship, not a second assignment. Showing the same
    // provider/model again makes the compact sidebar look like there are two
    // independently configured values, so keep the visual label concise.
    // The button's accessible name and title still include the effective
    // provider/model below for screen readers and hover inspection.
    const codingProfileLabel = codingSummary?.inherit_assistant
        ? textForLang(lang, 'Follows chat', '跟随会话', '跟隨會話')
        : profileStatusLabel(codingSummary, textForLang(lang, 'Not configured', '未配置', '未設定'));
    // Older callers do not provide profile summaries. Preserve their existing
    // quick-switch menu rather than treating the default `none` profile as
    // a read-only profile state.
    const profileQuickReadOnly = !!profileSummaries && (
        activeProfile === 'none' || (activeProfile === 'coding' && codingInheritsAssistant)
    );
    const activeProfileSummary = activeProfile === 'assistant' ? assistantSummary : activeProfile === 'coding' ? codingSummary : undefined;
    const activeProfileHealth = activeProfileSummary?.health;
    // Some restored or externally-created tasks deliberately have no execution
    // profile. They still use the configured assistant route, so a profile-less
    // task must retain the legacy connectivity result instead of presenting a
    // false offline LLM signal.
    const activeProfileOnline = activeProfile === 'none'
        ? maclawLLMOnline
        : activeProfileHealth === 'configured';
    const activeProfileName = activeProfile === 'coding'
        ? textForLang(lang, 'Coding', '编程', '編程')
        : textForLang(lang, 'Chat', '会话', '會話');
    const llmSignalLabel = activeProfile === 'none' ? 'LLM' : `LLM · ${activeProfileName}`;
    const llmSignalAriaLabel = activeProfile === 'none'
        ? `${llmSignalLabel}: ${maclawLLMOnline ? onlineText : offlineText}`
        : textForLang(
            lang,
            `LLM: ${activeProfileName} · ${profileHealthText(activeProfileHealth)}`,
            `LLM：${activeProfileName}，${profileHealthText(activeProfileHealth)}`,
            `LLM：${activeProfileName}，${profileHealthText(activeProfileHealth)}`,
        );

    // Red unread dot on the status-row bell. The count is the shared mirror
    // published by the single notification host (assistant panel) — no second
    // hook instance here, so no duplicate Wails subscriptions or loads.
    const bellUnreadCount = useSharedUnreadCount();
    const bellLabel = bellUnreadCount > 0
        ? textForLang(lang, `Notifications, ${bellUnreadCount} unread`, `通知，${bellUnreadCount} 条未读`, `通知，${bellUnreadCount} 條未讀`)
        : textForLang(lang, 'Notifications', '通知', '通知');

    // ── Provider switch dropdown state ──
    const [dropdownOpen, setDropdownOpen] = useState(false);
    const [tokenPeriod, setTokenPeriod] = useState<WorkbenchTokenPeriod>('total');
    // Imperative mirror for unmount cleanup. The staged provider belongs to
    // App, so it must not outlive the sidebar that exposed the picker.
    const dropdownOpenRef = useRef(false);
    const dismissModelMenuRef = useRef(onDismissModelMenu);
    const dropdownRef = useRef<HTMLDivElement>(null);
    const chevronBtnRef = useRef<HTMLButtonElement>(null);
    const usageRowRef = useRef<HTMLDivElement>(null);
    // Fixed position for the dropdown (calculated from usage-row / chevron anchor).
    const [dropdownPos, setDropdownPos] = useState<ProviderDropdownPos | null>(null);
    const repositionRafRef = useRef<number | null>(null);

    // ── Collapsed status line + hover popover state ──
    // The workbench card collapsed to a single account line; the full card
    // renders in a fixed-position popover above the line. Fixed positioning is
    // required because the sidebar scroll wrapper clips absolute overlays —
    // same reason the provider menu is fixed. The popover stays mounted and
    // hidden (CSS visibility) so tests can still query the card structure.
    const [statusPopOpen, setStatusPopOpen] = useState(false);
    const statusPopOpenRef = useRef(false);
    const statusPopPinnedRef = useRef(false);
    const statusPopTimerRef = useRef<number | null>(null);
    // Escape refocuses the line; without this guard the line's onFocus would
    // immediately reopen the popover it just dismissed.
    const statusLineSuppressOpenRef = useRef(false);
    const statusRowRef = useRef<HTMLDivElement>(null);
    const statusLineRef = useRef<HTMLButtonElement>(null);
    const statusPopRef = useRef<HTMLDivElement>(null);
    const [statusPopPos, setStatusPopPos] = useState<ProviderDropdownPos | null>(null);
    // Popover width tracks the row width so both edges stay aligned with it.
    const [statusPopWidth, setStatusPopWidth] = useState<number | null>(null);
    const statusPopRafRef = useRef<number | null>(null);
    // Declared up here: openStatusPop consults it so the status card never
    // stacks on top of the devices popover while that one owns the hover.
    const qrPopOpenRef = useRef(false);

    const cancelStatusPopClose = useCallback(() => {
        if (statusPopTimerRef.current != null) {
            window.clearTimeout(statusPopTimerRef.current);
            statusPopTimerRef.current = null;
        }
    }, []);

    const closeStatusPop = useCallback(() => {
        cancelStatusPopClose();
        statusPopOpenRef.current = false;
        statusPopPinnedRef.current = false;
        setStatusPopOpen(false);
        setStatusPopPos(null);
        setStatusPopWidth(null);
    }, [cancelStatusPopClose]);

    const openStatusPop = useCallback(() => {
        if (statusLineSuppressOpenRef.current) return;
        // The devices icon owns its own popover; never stack the status card.
        if (qrPopOpenRef.current) return;
        cancelStatusPopClose();
        if (!statusPopOpenRef.current) {
            statusPopOpenRef.current = true;
            setStatusPopOpen(true);
        }
    }, [cancelStatusPopClose]);

    const scheduleStatusPopClose = useCallback(() => {
        cancelStatusPopClose();
        statusPopTimerRef.current = window.setTimeout(() => {
            statusPopTimerRef.current = null;
            closeStatusPop();
        }, STATUS_LINE_CLOSE_DELAY);
    }, [cancelStatusPopClose, closeStatusPop]);

    const handleStatusLineClick = useCallback(() => {
        // Click pins the popover so it survives the pointer leaving; second
        // click dismisses (also works for touch / keyboard Enter).
        if (statusPopPinnedRef.current) {
            closeStatusPop();
            return;
        }
        statusPopPinnedRef.current = true;
        openStatusPop();
    }, [closeStatusPop, openStatusPop]);


    const updateStatusPopPosition = useCallback(() => {
        const anchorEl = statusRowRef.current;
        if (!anchorEl) return;
        const anchorRect = anchorEl.getBoundingClientRect();
        // Track the row width so the popover's edges align with it; the
        // sidebar container caps it so the popover keeps a gap to the edges
        // (closest() so an intermediate wrapper cannot break the lookup).
        const containerEl = anchorEl.closest('.sidebar-system-status');
        const width = statusPopoverWidth(
            anchorRect.width,
            containerEl ? containerEl.getBoundingClientRect().width : null,
            STATUS_LINE_MIN_WIDTH,
            STATUS_LINE_EDGE_GAP,
        );
        const next = computeProviderDropdownPos(anchorRect, {
            viewportWidth: window.innerWidth,
            viewportHeight: window.innerHeight,
            menuWidth: width,
            minAbove: STATUS_LINE_MIN_ABOVE,
        });
        // Center the popover on the row (viewport-clamped), so a wider floor
        // width spreads evenly instead of overflowing the right edge.
        const centered = { ...next, left: centeredDropdownLeft(anchorRect, width, window.innerWidth) };
        setStatusPopWidth(width);
        setStatusPopPos(prev => (providerDropdownPosEqual(prev, centered) ? prev : centered));
    }, []);

    useEffect(() => () => {
        // Unmount: drop the pending close timer (it would setState on a dead tree).
        cancelStatusPopClose();
    }, [cancelStatusPopClose]);

    // While open: outside click / Escape dismiss (Escape refocuses the line);
    // resize / scroll reposition through a rAF-throttled pass.
    useEffect(() => {
        if (!statusPopOpen) return;
        const handlePointerDownOutside = (e: MouseEvent) => {
            const target = e.target as Node;
            if (statusPopRef.current?.contains(target)) return;
            if (statusLineRef.current?.contains(target)) return;
            closeStatusPop();
        };
        const handleKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape') {
                e.stopPropagation();
                closeStatusPop();
                // Refocus the line, but suppress the focus-triggered reopen
                // (focus fires synchronously inside focus()).
                statusLineSuppressOpenRef.current = true;
                statusLineRef.current?.focus();
                window.setTimeout(() => { statusLineSuppressOpenRef.current = false; }, 0);
            }
        };
        const scheduleReposition = () => {
            if (statusPopRafRef.current != null) return;
            statusPopRafRef.current = requestAnimationFrame(() => {
                statusPopRafRef.current = null;
                updateStatusPopPosition();
            });
        };
        document.addEventListener('mousedown', handlePointerDownOutside);
        document.addEventListener('keydown', handleKeyDown);
        window.addEventListener('resize', scheduleReposition);
        window.addEventListener('scroll', scheduleReposition, true);
        return () => {
            document.removeEventListener('mousedown', handlePointerDownOutside);
            document.removeEventListener('keydown', handleKeyDown);
            window.removeEventListener('resize', scheduleReposition);
            window.removeEventListener('scroll', scheduleReposition, true);
            if (statusPopRafRef.current != null) {
                cancelAnimationFrame(statusPopRafRef.current);
                statusPopRafRef.current = null;
            }
        };
    }, [statusPopOpen, updateStatusPopPosition, closeStatusPop]);

    // ── Overlay host for the floating cards ──
    // .sidebar is a flex item with z-index:100, so it forms its own
    // stacking context: a fixed child can never paint above the workbench
    // cover (z-index 9999, and 12001 when the AI panel is maximized) from
    // inside it — the QR card was clipped in half by the 布宝工作台 cover.
    // Portaling the cards into #App keeps every app-wide theme and skin
    // selector (#App ...) matching while they escape the sidebar context.
    const [overlayHost, setOverlayHost] = useState<HTMLElement | null>(null);
    useLayoutEffect(() => {
        if (typeof document === 'undefined') return;
        setOverlayHost(document.getElementById('App') || document.body);
    }, []);

    // ── Devices icon: mobile-auth QR + remote-device-connect switch ──
    // Hover/focus opens a small fixed card showing the mobile-auth QR (the
    // same session AboutPanel creates) plus the switch that gates inbound
    // remote/mobile control on this machine. Positioning is fixed for the
    // same reason as the status popover: sidebar wrappers clip overlays.
    const [qrPopOpen, setQrPopOpen] = useState(false);
    const qrPopPinnedRef = useRef(false);
    const qrPopTimerRef = useRef<number | null>(null);
    // Escape refocuses the icon; without this guard the icon's onFocus would
    // immediately reopen the popover it just dismissed.
    const qrSuppressOpenRef = useRef(false);
    const qrButtonRef = useRef<HTMLButtonElement>(null);
    const qrPopRef = useRef<HTMLDivElement>(null);
    const [qrPopPos, setQrPopPos] = useState<{ left: number; bottom: number } | null>(null);
    const [mobileQRValue, setMobileQRValue] = useState('');
    const [mobileQRExpiresAt, setMobileQRExpiresAt] = useState('');
    const [mobileQRError, setMobileQRError] = useState('');
    const [mobileQRLoading, setMobileQRLoading] = useState(false);
    const mobileQRRequestRef = useRef(0);
    // Auto-fetch runs at most once per open: a persistently-expired payload
    // must not turn the open effect into a fetch loop.
    const mobileQRTriedRef = useRef(false);
    // The switch defaults ON: the persisted nil means enabled.
    const [remoteDeviceConnect, setRemoteDeviceConnect] = useState(true);
    const [remoteDeviceConnectLoaded, setRemoteDeviceConnectLoaded] = useState(false);
    const [remoteDeviceConnectSaving, setRemoteDeviceConnectSaving] = useState(false);
    // Saving ref: a config refresh resolving mid-save must not overwrite the
    // optimistic toggle with the pre-patch value.
    const remoteDeviceConnectSavingRef = useRef(false);

    const cancelQrPopClose = useCallback(() => {
        if (qrPopTimerRef.current != null) {
            window.clearTimeout(qrPopTimerRef.current);
            qrPopTimerRef.current = null;
        }
    }, []);

    const closeQrPop = useCallback(() => {
        cancelQrPopClose();
        qrPopOpenRef.current = false;
        qrPopPinnedRef.current = false;
        setQrPopOpen(false);
        setQrPopPos(null);
    }, [cancelQrPopClose]);

    const scheduleQrPopClose = useCallback(() => {
        cancelQrPopClose();
        qrPopTimerRef.current = window.setTimeout(() => {
            qrPopTimerRef.current = null;
            if (qrPopPinnedRef.current) return;
            closeQrPop();
        }, STATUS_LINE_CLOSE_DELAY);
    }, [cancelQrPopClose, closeQrPop]);

    const openQrPop = useCallback(() => {
        if (qrSuppressOpenRef.current) return;
        cancelQrPopClose();
        // The devices entry replaces the status card while it owns the hover.
        closeStatusPop();
        if (!qrPopOpenRef.current) {
            qrPopOpenRef.current = true;
            setQrPopOpen(true);
        }
    }, [cancelQrPopClose, closeStatusPop]);

    const handleQrButtonClick = useCallback(() => {
        // Click pins the popover (same contract as the status line).
        if (qrPopPinnedRef.current) {
            closeQrPop();
            return;
        }
        qrPopPinnedRef.current = true;
        openQrPop();
    }, [closeQrPop, openQrPop]);

    // Notification bell moved here from the main top header. The shared
    // notification center listens on the window event; dismiss any open
    // status/devices popover so it does not linger beside the panel.
    const handleStatusBellClick = useCallback(() => {
        closeStatusPop();
        closeQrPop();
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications', { detail: { toggle: true } }));
    }, [closeStatusPop, closeQrPop]);

    const refreshRemoteDeviceConnect = useCallback(() => {
        // Promise.resolve().then(...) converts a synchronous throw (missing
        // wails stub in a non-desktop host) into a handled rejection.
        Promise.resolve()
            .then(() => LoadConfigForUI())
            .then((cfg) => {
                if (remoteDeviceConnectSavingRef.current) return;
                setRemoteDeviceConnect(cfg?.remote_device_connect_enabled !== false);
                setRemoteDeviceConnectLoaded(true);
            })
            .catch(() => { /* keep the default/last-known switch state */ });
    }, []);

    const handleRemoteDeviceConnectToggle = useCallback((checked: boolean) => {
        const prev = remoteDeviceConnect;
        setRemoteDeviceConnect(checked);
        remoteDeviceConnectSavingRef.current = true;
        setRemoteDeviceConnectSaving(true);
        Promise.resolve()
            .then(() => PatchConfigFields({ remote_device_connect_enabled: checked }))
            .then((cfg) => {
                // Trust the committed config over the optimistic value.
                const flag = cfg?.remote_device_connect_enabled;
                if (typeof flag === 'boolean') setRemoteDeviceConnect(flag);
            })
            .catch((err: unknown) => {
                console.error('remote_device_connect_enabled patch failed:', err);
                setRemoteDeviceConnect(prev);
            })
            .finally(() => {
                remoteDeviceConnectSavingRef.current = false;
                setRemoteDeviceConnectSaving(false);
            });
    }, [remoteDeviceConnect]);

    const loadMobileAuthQR = useCallback(() => {
        const requestID = ++mobileQRRequestRef.current;
        setMobileQRLoading(true);
        setMobileQRError('');
        // Promise.resolve().then(...) converts a synchronous throw (missing
        // wails stub in a non-desktop host) into a handled rejection.
        Promise.resolve()
            .then(() => CreateMobileAuthDesktopQRSession())
            .then((session) => {
                if (mobileQRRequestRef.current !== requestID) return;
                const payload = String(session?.qr_payload || '');
                setMobileQRValue(payload);
                setMobileQRExpiresAt(String(session?.expires_at || ''));
                if (!payload) {
                    setMobileQRError(textForLang(lang, 'Hub did not return a QR payload.', 'Hub 未返回二维码内容。', 'Hub 未返回二維碼內容。'));
                }
            })
            .catch((err: unknown) => {
                if (mobileQRRequestRef.current !== requestID) return;
                setMobileQRValue('');
                setMobileQRExpiresAt('');
                setMobileQRError(String((err as { message?: string })?.message || err || textForLang(lang, 'Failed to create the QR code.', '二维码生成失败。', '二維碼生成失敗。')));
            })
            .finally(() => {
                if (mobileQRRequestRef.current === requestID) setMobileQRLoading(false);
            });
    }, [lang]);

    // Config read on mount so the icon can flag a disabled switch at rest.
    useEffect(() => {
        refreshRemoteDeviceConnect();
    }, [refreshRemoteDeviceConnect]);

    // On open: refresh the persisted switch and create/refresh the QR when
    // there is none or it already expired.
    useEffect(() => {
        if (!qrPopOpen) {
            mobileQRTriedRef.current = false;
            return;
        }
        refreshRemoteDeviceConnect();
        if (mobileQRTriedRef.current) return;
        const expiry = Date.parse(mobileQRExpiresAt);
        const expired = mobileQRExpiresAt ? !Number.isNaN(expiry) && expiry <= Date.now() : false;
        if (!mobileQRValue || expired) {
            mobileQRTriedRef.current = true;
            loadMobileAuthQR();
        }
    }, [qrPopOpen, mobileQRValue, mobileQRExpiresAt, refreshRemoteDeviceConnect, loadMobileAuthQR]);

    const updateQrPopPosition = useCallback(() => {
        const anchor = qrButtonRef.current;
        if (!anchor) return;
        const rect = anchor.getBoundingClientRect();
        const left = Math.min(
            Math.max(rect.left + rect.width / 2 - DEVICES_POP_WIDTH / 2, 8),
            Math.max(8, window.innerWidth - DEVICES_POP_WIDTH - 8),
        );
        setQrPopPos({ left, bottom: window.innerHeight - rect.top + 8 });
    }, []);

    useLayoutEffect(() => {
        if (!qrPopOpen) return;
        updateQrPopPosition();
    }, [qrPopOpen, updateQrPopPosition]);

    // While open: outside click / Escape dismiss; resize / scroll reposition.
    useEffect(() => {
        if (!qrPopOpen) return;
        const handlePointerDownOutside = (e: MouseEvent) => {
            const target = e.target as Node;
            if (qrPopRef.current?.contains(target)) return;
            if (qrButtonRef.current?.contains(target)) return;
            closeQrPop();
        };
        const handleKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape') {
                e.stopPropagation();
                closeQrPop();
                // Refocus the icon, but suppress the focus-triggered reopen
                // (focus fires synchronously inside focus()).
                qrSuppressOpenRef.current = true;
                qrButtonRef.current?.focus();
                window.setTimeout(() => { qrSuppressOpenRef.current = false; }, 0);
            }
        };
        const scheduleReposition = () => updateQrPopPosition();
        document.addEventListener('mousedown', handlePointerDownOutside);
        document.addEventListener('keydown', handleKeyDown);
        window.addEventListener('resize', scheduleReposition);
        window.addEventListener('scroll', scheduleReposition, true);
        return () => {
            document.removeEventListener('mousedown', handlePointerDownOutside);
            document.removeEventListener('keydown', handleKeyDown);
            window.removeEventListener('resize', scheduleReposition);
            window.removeEventListener('scroll', scheduleReposition, true);
        };
    }, [qrPopOpen, closeQrPop, updateQrPopPosition]);

    useEffect(() => () => cancelQrPopClose(), [cancelQrPopClose]);

    const qrExpiryText = (() => {
        const parsed = Date.parse(mobileQRExpiresAt);
        if (Number.isNaN(parsed)) return mobileQRExpiresAt;
        try {
            return sidebarQRExpiryFormatter.format(new Date(parsed));
        } catch {
            return mobileQRExpiresAt;
        }
    })();
    const devicesLabel = textForLang(lang, 'Mobile QR & remote connection', '移动二维码与远程连接', '移動二維碼與遠端連線');
    const devicesAriaLabel = textForLang(lang,
        'Mobile QR code and remote connection switch',
        '移动二维码与远程连接开关',
        '移動二維碼與遠端連線開關',
    );

    const closeDropdown = useCallback(() => {
        dropdownOpenRef.current = false;
        setDropdownOpen(false);
        setDropdownPos(null);
        if (!profileSavePending) onDismissModelMenu?.();
    }, [onDismissModelMenu, profileSavePending]);

    const updateDropdownPosition = useCallback(() => {
        const anchorEl = usageRowRef.current || chevronBtnRef.current;
        if (!anchorEl) return;
        // Prefer measured menu width once mounted; fall back to estimate for the first (hidden) frame.
        const menuWidth = dropdownRef.current?.offsetWidth;
        const next = computeProviderDropdownPos(anchorEl.getBoundingClientRect(), {
            viewportWidth: window.innerWidth,
            viewportHeight: window.innerHeight,
            menuWidth: menuWidth && menuWidth > 0 ? menuWidth : undefined,
        });
        setDropdownPos(prev => (providerDropdownPosEqual(prev, next) ? prev : next));
    }, []);

    useEffect(() => {
        dismissModelMenuRef.current = onDismissModelMenu;
    }, [onDismissModelMenu]);

    // Cleanup timers / rAF on unmount. Treat a disappearing sidebar like an
    // explicit dismissal, without re-firing after an ordinary close.
    useEffect(() => () => {
        if (repositionRafRef.current != null) cancelAnimationFrame(repositionRafRef.current);
        if (dropdownOpenRef.current) dismissModelMenuRef.current?.();
    }, []);

    // The parent moves a newly staged provider to the front before the model is
    // chosen. Keep this list live while the menu is open so that choice becomes
    // the visible context immediately; freezing the open-time snapshot leaves
    // the old provider marked current and invites an accidental cross-provider
    // model choice.
    // Profile-scoped callers deliberately place the current provider first;
    // this also preserves the legacy directory ordering.
    const menuCurrentProvider = availableProviders[0];
    const menuCurrentProviderID = String(menuCurrentProvider?.id || menuCurrentProvider?.name || '').trim();
    const menuCurrentProviderCanonical = String(menuCurrentProvider?.name || '').trim();
    const menuCurrentProviderName = menuCurrentProviderCanonical
        ? presetProviderDisplayName(lang, menuCurrentProviderCanonical)
        : baseProviderLabel;
    const switchableProviders = dropdownOpen
        ? availableProviders.filter(p => String(p.id || p.name || '').trim() !== menuCurrentProviderID)
        : [];

    // Precompute MoA rows so empty/disabled preset lists don't leave orphan separators.
    const moaMenuRows = (() => {
        if (!moaSticky?.available || !onToggleMoASticky) return [] as Array<{ id: string; display_name?: string }>;
        if (moaSticky.presets && moaSticky.presets.length > 1) {
            return moaSticky.presets.filter(
                (p): p is { id: string; display_name?: string; ref_count?: number; enabled?: boolean } =>
                    !!p && p.enabled !== false && ((p.ref_count || 0) > 0 || !('ref_count' in p)),
            );
        }
        return [{ id: moaSticky.preset || '_default_', display_name: moaSticky.label }];
    })();

    // Close on outside click / Escape; reposition on resize/scroll (rAF-throttled).
    useEffect(() => {
        if (!dropdownOpen) return;
        const handleClickOutside = (e: MouseEvent) => {
            const target = e.target as Node;
            if (dropdownRef.current?.contains(target)) return;
            if (chevronBtnRef.current?.contains(target)) return;
            closeDropdown();
        };
        const handleKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape') {
                e.stopPropagation();
                closeDropdown();
                chevronBtnRef.current?.focus();
            }
        };
        const scheduleReposition = () => {
            if (repositionRafRef.current != null) return;
            repositionRafRef.current = requestAnimationFrame(() => {
                repositionRafRef.current = null;
                updateDropdownPosition();
            });
        };
        document.addEventListener('mousedown', handleClickOutside);
        document.addEventListener('keydown', handleKeyDown);
        window.addEventListener('resize', scheduleReposition);
        window.addEventListener('scroll', scheduleReposition, true);
        return () => {
            document.removeEventListener('mousedown', handleClickOutside);
            document.removeEventListener('keydown', handleKeyDown);
            window.removeEventListener('resize', scheduleReposition);
            window.removeEventListener('scroll', scheduleReposition, true);
            if (repositionRafRef.current != null) {
                cancelAnimationFrame(repositionRafRef.current);
                repositionRafRef.current = null;
            }
        };
    }, [dropdownOpen, updateDropdownPosition, closeDropdown]);

    // Measure after mount (and when menu content size drivers change). Runs before paint.
    useLayoutEffect(() => {
        if (!dropdownOpen) return;
        updateDropdownPosition();
    }, [dropdownOpen, updateDropdownPosition, switchableProviders.length, moaMenuRows.length, modelOptions.length, modelsLoading, moaSticky?.active, moaSticky?.preset]);

    const handleSelectProvider = useCallback((providerID: string) => {
        if (profileSavePending) return;
        // A provider choice is only a staging step in the profile-scoped
        // quick picker. Leave the menu open so the user can immediately pick
        // a model; the model click is the atomic persisted assignment.
        onSwitchProvider?.(providerID);
    }, [onSwitchProvider, profileSavePending]);

    const handleSelectModel = useCallback((modelId: string) => {
        if (profileSavePending) return;
        const next = String(modelId || '').trim();
        if (!next || next === currentModel) {
            closeDropdown();
            return;
        }
        closeDropdown();
        onSwitchModel?.(next);
    }, [onSwitchModel, profileSavePending, closeDropdown, currentModel]);

    const chevronTitle = providerSelectionPending
        ? textForLang(lang, 'Choose a model to apply the provider', '选择模型以应用服务商', '選擇模型以套用服務商')
        : availableProviders.length > 1
        ? textForLang(lang, 'Switch LLM provider / model', '\u5207\u6362\u670d\u52a1\u5546/\u6a21\u578b', '\u5207\u63db\u670d\u52d9\u5546/\u6a21\u578b')
        : (onSwitchModel || currentModel)
            ? textForLang(lang, 'Switch LLM model', '\u5207\u6362\u6a21\u578b', '\u5207\u63db\u6a21\u578b')
            : textForLang(lang, 'LLM settings', '\u5927\u6a21\u578b\u8bbe\u7f6e', '\u5927\u6a21\u578b\u8a2d\u5b9a');
    const providerTitle = isOfficialProvider
        ? textForLang(lang, 'View or redeem MaClaw Official service', '\u67e5\u770b\u6216\u5151\u6362 MaClaw \u5b98\u65b9\u670d\u52a1', '\u67e5\u770b\u6216\u514c\u63db MaClaw \u5b98\u65b9\u670d\u52d9')
        : textForLang(lang, 'Configure LLM provider', '\u914d\u7f6e LLM \u670d\u52a1\u5546', '\u914d\u7f6e LLM \u670d\u52d9\u5546');
    const providerActionTitle = `${providerDisplayTitle}${CREDIT_SEPARATOR}${providerTitle}`;
    const openProviderTarget = isOfficialProvider ? openServiceRedeemPage : openLLMSettingsPage;

    const handleToggleDropdown = useCallback(() => {
        if (profileSavePending) return;
        if (dropdownOpen) {
            closeDropdown();
            return;
        }
        const hasAlternatives = !profileQuickReadOnly
            && availableProviders.some(p => String(p.id || p.name || '').trim() !== menuCurrentProviderID);
        const hasMoA = moaMenuRows.length > 0;
        const hasModels = !profileQuickReadOnly && !!(onSwitchModel && (modelOptions.length > 0 || currentModel || onOpenModelMenu));
        const hasSettingsAction = !!(openLLMSettingsPage || openProviderTarget);
        if (!hasAlternatives && !hasMoA && !hasModels && !hasSettingsAction) return;
        // Position is applied in useLayoutEffect after the menu mounts (avoids open/clear races).
        dropdownOpenRef.current = true;
        setDropdownOpen(true);
        // Refresh model catalog (fetch when possible; parent falls back to settings model name).
        onOpenModelMenu?.();
    }, [
        dropdownOpen,
        closeDropdown,
        availableProviders,
        menuCurrentProviderID,
        moaMenuRows.length,
        openLLMSettingsPage,
        openProviderTarget,
        onSwitchModel,
        modelOptions.length,
        currentModel,
        onOpenModelMenu,
        profileQuickReadOnly,
        profileSavePending,
    ]);
    const cardStoreTitle = textForLang(lang, 'Open MaClaw card store', '\u6253\u5f00 MaClaw \u670d\u52a1\u5361\u5546\u5e97', '\u6253\u958b MaClaw \u670d\u52d9\u5361\u5546\u5e97');
    const spendableCredits = sidebarHubCredits?.showPeriodAvailable
        ? sidebarHubCredits.available
        : (sidebarHubCredits?.remaining ?? 0);
    const lowCreditWarning = workbenchIsOfficial && !!sidebarHubCredits && sidebarHubCredits.authorized && !sidebarHubCredits.unlimited && spendableCredits < 1000;
    const isPeriodLimited = !!sidebarHubCredits && String(sidebarHubCredits.status || '').toLowerCase() === 'period_limited';
    const isPeriodLimitedStopped = isPeriodLimited && sidebarHubCredits!.serviceActive === false;
    const lowCreditTitle = isPeriodLimitedStopped
        ? textForLang(lang, 'Period quota used up, service stopped. Buy a top-up credits card to continue.', '\u5468\u671f\u9650\u989d\u5df2\u7528\u5c3d\uff0c\u670d\u52a1\u5df2\u505c\u6b62\u3002\u53ef\u8d2d\u4e70\u7eaf\u70b9\u5361\u8865\u5145\u7ee7\u7eed\u4f7f\u7528', '\u9031\u671f\u9650\u984d\u5df2\u7528\u76e1\uff0c\u670d\u52d9\u5df2\u505c\u6b62\u3002\u53ef\u8cfc\u8cb7\u7d14\u9ede\u5361\u88dc\u5145\u7e7c\u7e8c\u4f7f\u7528')
        : lowCreditWarning
            ? textForLang(lang, 'Credits below 1000, click to recharge', '\u4f59\u989d\u4e0d\u8db31000\uff0c\u70b9\u51fb\u5145\u503c', '\u9918\u984d\u4e0d\u8db31000\uff0c\u9ede\u64ca\u5145\u503c')
            : cardStoreTitle;
    const localCacheRequests = sidebarCurrentProviderTokenUsage.localCacheRequests ?? 0;
    const localCacheHits = sidebarCurrentProviderTokenUsage.localCacheHits ?? 0;
    const shouldDisplayCacheRate = !isOfficialProvider;
    const cacheRequests = localLLMCacheEnabled && !isOfficialProvider
        ? localCacheRequests
        : sidebarCurrentProviderTokenUsage.requests ?? 0;
    const cachedRequests = localLLMCacheEnabled && !isOfficialProvider
        ? localCacheHits
        : sidebarCurrentProviderTokenUsage.cachedRequests ?? 0;
    const cachedInput = sidebarCurrentProviderTokenUsage.cachedInput ?? 0;
    const cacheWrite = sidebarCurrentProviderTokenUsage.cacheWrite ?? 0;
    const isLocalCacheRate = localLLMCacheEnabled && !isOfficialProvider;
    const shouldShowCacheRate = shouldDisplayCacheRate && (cacheRequests > 0 || (localLLMCacheEnabled && !isOfficialProvider));
    const cacheHitRate = shouldShowCacheRate
        ? (cacheRequests > 0 ? Math.round((cachedRequests / cacheRequests) * 100) : 0)
        : null;
    const cacheTitle = cacheHitRate === null
        ? ''
        : isLocalCacheRate
            ? `${textForLang(lang, 'Local cache hit', '\u672c\u5730\u7f13\u5b58\u547d\u4e2d', '\u672c\u5730\u5feb\u53d6\u547d\u4e2d')}: ${cacheHitRate}%${CREDIT_SEPARATOR}${textForLang(lang, 'Hits', '\u547d\u4e2d', '\u547d\u4e2d')} ${cachedRequests}/${cacheRequests}`
            : `${textForLang(lang, 'Cache hit', '\u7f13\u5b58\u547d\u4e2d', '\u5feb\u53d6\u547d\u4e2d')}: ${cacheHitRate}%${CREDIT_SEPARATOR}${textForLang(lang, 'Read', '\u8bfb\u53d6', '\u8b80\u53d6')} ${formatSidebarTokens(cachedInput)}${CREDIT_SEPARATOR}${textForLang(lang, 'Write', '\u5199\u5165', '\u5beb\u5165')} ${formatSidebarTokens(cacheWrite)}`;
    const imChannels: IMChannelSnapshot[] = [
        { label: textForLang(lang, 'WeChat', '微信', '微信'), status: displayedIMChannelStatus(weixinEnabled, weixinStatus) },
        { label: textForLang(lang, 'QQ', 'QQ', 'QQ'), status: displayedIMChannelStatus(qqBotEnabled, qqBotStatus) },
        { label: 'Telegram', status: displayedIMChannelStatus(telegramEnabled, telegramStatus) },
        { label: 'Messenger', status: displayedIMChannelStatus(messengerEnabled, messengerStatus) },
        ...(showLansenger ? [{ label: textForLang(lang, 'Lansenger', '蓝信', '藍信'), status: displayedIMChannelStatus(lansengerEnabled, lansengerStatus) }] : []),
    ];
    const imKind = aggregateIMConnectionKind(imChannels.map((channel) => channel.status));
    const imOnline = imKind === 'online';
    const imStatusText = imWorkbenchStatusText(imKind, imChannels, lang, onlineText, offlineText);
    const imOnlineClass = ` is-${imKind}`;
    const imTooltip = imChannels
        .map((channel) => `${channel.label}: ${connectionStatusLabel(channel.status, lang)}`)
        .join(CREDIT_SEPARATOR);
    const imStatusAriaLabel = openIMSettingsPage
        ? textForLang(lang, `IM status: ${imStatusText}. Open IM settings`, `IM状态：${imStatusText}，打开 IM 设置`, `IM狀態：${imStatusText}，開啟 IM 設定`)
        : textForLang(lang, `IM status: ${imStatusText}`, `IM状态：${imStatusText}`, `IM狀態：${imStatusText}`);
    const imStatusChipProps = {
        'data-testid': 'workbench-im-status',
        'data-im-kind': imKind,
        'aria-label': imStatusAriaLabel,
        title: imTooltip,
        className: `mc-workbench-status-card__online mc-workbench-status-card__im${imOnlineClass}`,
    };
    const imStatusChipBody = (
        <>
            <i aria-hidden="true" />
            <span>{imStatusText}</span>
        </>
    );
    const backgroundTaskLabel = textForLang(lang, 'Background tasks', '\u540e\u53f0\u4efb\u52a1', '\u5f8c\u53f0\u4efb\u52d9');
    const backgroundTaskText = `${backgroundTaskLabel}${isChineseLang(lang) ? '\uff1a ' : ': '}${backgroundTaskCount}`;
    const resolvedWorkbenchTaskCounts: WorkbenchTaskCounts = {
        background: workbenchTaskCounts?.background ?? backgroundTaskCount,
        scheduled: workbenchTaskCounts?.scheduled ?? 0,
        passthrough: workbenchTaskCounts?.passthrough ?? 0,
        ...(typeof botTaskCount === 'number' ? { bot: botTaskCount } : {}),
    };
    const workbenchTaskCountLabels = {
        // "Active", not "Background": the row label already says "Background
        // tasks", and repeating it squeezed English into "Background 0 · Sched…".
        background: textForLang(lang, 'Active', '后台', '後台'),
        scheduled: textForLang(lang, 'Scheduled', '计划', '計劃'),
        passthrough: textForLang(lang, 'Passthrough', '直通', '直通'),
        bot: 'Bot',
    };
    const mnStatus = mongolianStatus(lang);
    const mnJobEntries = mnStatus ? [
        { visible: MN_STATUS.background, detail: MN_STATUS.background, value: resolvedWorkbenchTaskCounts.background },
        { visible: MN_STATUS.scheduled, detail: MN_STATUS.scheduledDetail, value: resolvedWorkbenchTaskCounts.scheduled },
        { visible: MN_STATUS.passthrough, detail: MN_STATUS.passthrough, value: resolvedWorkbenchTaskCounts.passthrough },
        ...(typeof resolvedWorkbenchTaskCounts.bot === 'number'
            ? [{ visible: 'Bot', detail: 'Bot', value: resolvedWorkbenchTaskCounts.bot }]
            : []),
    ] : [];
    const mnJobCount = (label: string, value: number) => `${label} ${Number(value) || 0}`;
    const mnJobsTitle = mnStatus
        ? `${backgroundTaskLabel}: ${mnJobEntries.map((entry) => mnJobCount(entry.detail, entry.value)).join(', ')}`
        : '';
    const mnJobsAria = mnStatus && onOpenBackgroundTasks
        ? `${mnJobsTitle}. ${MN_STATUS.openTasks}`
        : mnJobsTitle;
    const jobsMainText = formatWorkbenchTaskCountLine(
        {
            background: resolvedWorkbenchTaskCounts.background,
            scheduled: resolvedWorkbenchTaskCounts.scheduled,
            passthrough: resolvedWorkbenchTaskCounts.passthrough,
        },
        workbenchTaskCountLabels,
        CREDIT_SEPARATOR,
    );
    const botCountSegment = typeof resolvedWorkbenchTaskCounts.bot === 'number'
        ? `${CREDIT_SEPARATOR}${workbenchTaskCountLabels.bot} ${Number(resolvedWorkbenchTaskCounts.bot) || 0}`
        : '';
    const workbenchTaskCountText = `${jobsMainText}${botCountSegment}`;
    const workbenchTaskRowAria = onOpenBackgroundTasks
        ? textForLang(lang, `${backgroundTaskLabel}: ${workbenchTaskCountText}. Open task monitor`, `${backgroundTaskLabel}：${workbenchTaskCountText}，打开任务监控`, `${backgroundTaskLabel}：${workbenchTaskCountText}，開啟任務監控`)
        : `${backgroundTaskLabel}${isChineseLang(lang) ? '\uff1a' : ': '}${workbenchTaskCountText}`;
    const renderStatusSignal = (label: string, on: boolean, extraTitle?: string, ariaLabel?: string, kind?: 'llm' | 'hub' | 'im') => (
        <span
            className={`sidebar-system-status__signal${kind ? ` sidebar-system-status__signal--${kind}` : ''}`}
            data-online={on ? 'true' : 'false'}
            aria-label={ariaLabel || `${label}: ${on ? onlineText : offlineText}`}
            title={extraTitle || `${STATUS_DOT} ${label} ${on ? onlineText : offlineText}`}
        >
            <span className="sidebar-system-status__dot" aria-hidden="true" />
            <span className="sidebar-system-status__signal-label">{label}</span>
        </span>
    );
    const hubOn = !!remoteActivationStatus?.activated;
    const hubTooltipLines: string[] = [`${STATUS_DOT} HUB ${hubOn ? onlineText : offlineText}`];
    if (hubOn) {
        const hubEmail = remoteActivationStatus?.email;
        const hubURL = remoteActivationStatus?.hub_url;
        const hubTenant = remoteActivationStatus?.tenant_name;
        if (hubEmail) hubTooltipLines.push(`${textForLang(lang, 'Account', '\u8d26\u6237', '\u5e33\u6236')}: ${hubEmail}`);
        if (hubURL) hubTooltipLines.push(`${textForLang(lang, 'Server', '\u670d\u52a1\u5668', '\u4f3a\u670d\u5668')}: ${hubURL}`);
        if (hubTenant) hubTooltipLines.push(`${textForLang(lang, 'Tenant', '\u79df\u6237', '\u79df\u6236')}: ${hubTenant}`);
    }
    const hubTooltip = hubTooltipLines.join('\n');
    const hubCreditStatus = String(sidebarHubCredits?.status || '').toLowerCase();
    const hubServicePeriodLimited = !!sidebarHubCredits && hubCreditStatus === 'period_limited';
    const hubServiceStoppedByPeriodLimit = hubServicePeriodLimited && sidebarHubCredits?.serviceActive === false;
    const openHubCreditAction = hubServicePeriodLimited
        ? (openServiceRedeemPage || openHubCreditsPage)
        : openHubCreditsPage;
    const hubCreditRetryText = sidebarHubCredits ? formatRetryAfter(sidebarHubCredits.retryAfterSeconds, sidebarHubCredits.retryAfterAt, lang) : '';
    const hubCreditStateText = formatHubCreditStateText(hubCreditStatus, hubCreditRetryText, lang);
    const periodLimitStopTitle = textForLang(
        lang,
        `MaClaw official service stopped: current period quota is exhausted.${hubCreditRetryText ? ` Recovers in ${hubCreditRetryText}.` : ''} Click to open Service Redeem.`,
        `MaClaw \u5b98\u65b9\u670d\u52a1\u5df2\u505c\u6b62\uff1a\u672c\u5468\u671f\u989d\u5ea6\u5df2\u7528\u5c3d\u3002${hubCreditRetryText ? `${hubCreditRetryText}\u540e\u6062\u590d\u3002` : ''}\u70b9\u51fb\u524d\u5f80\u670d\u52a1\u5151\u6362\u3002`,
        `MaClaw \u5b98\u65b9\u670d\u52d9\u5df2\u505c\u6b62\uff1a\u672c\u9031\u671f\u984d\u5ea6\u5df2\u7528\u76e1\u3002${hubCreditRetryText ? `${hubCreditRetryText}\u5f8c\u6062\u5fa9\u3002` : ''}\u9ede\u64ca\u524d\u5f80\u670d\u52d9\u5151\u63db\u3002`,
    );
    const periodLimitNoticeTitle = hubServiceStoppedByPeriodLimit
        ? periodLimitStopTitle
        : textForLang(
            lang,
            `Current MaClaw official route reached its period quota.${hubCreditRetryText ? ` Recovers in ${hubCreditRetryText}.` : ''} Click to open Service Redeem.`,
            `\u5f53\u524d MaClaw \u5b98\u65b9\u901a\u9053\u5df2\u8fbe\u5230\u672c\u5468\u671f\u9650\u989d\u3002${hubCreditRetryText ? `${hubCreditRetryText}\u540e\u6062\u590d\u3002` : ''}\u70b9\u51fb\u524d\u5f80\u670d\u52a1\u5151\u6362\u3002`,
            `\u76ee\u524d MaClaw \u5b98\u65b9\u901a\u9053\u5df2\u9054\u5230\u672c\u9031\u671f\u9650\u984d\u3002${hubCreditRetryText ? `${hubCreditRetryText}\u5f8c\u6062\u5fa9\u3002` : ''}\u9ede\u64ca\u524d\u5f80\u670d\u52d9\u5151\u63db\u3002`,
        );
    const accountRemainingText = sidebarHubCredits?.authorized
        ? (sidebarHubCredits.unlimited ? unlimitedHubCreditText : formatSidebarCredit(sidebarHubCredits.remaining))
        : (noHubAuthorizationText || textForLang(lang, 'Unavailable', '\u4e0d\u53ef\u7528', '\u4e0d\u53ef\u7528'));
    const periodAvailableText = sidebarHubCredits?.authorized && !sidebarHubCredits.unlimited
        ? formatSidebarCredit(sidebarHubCredits.available)
        : '';
    const showPeriodAvailable = !!sidebarHubCredits?.authorized
        && !sidebarHubCredits.unlimited
        && !!sidebarHubCredits.showPeriodAvailable;
    const newUserLimitCards = sidebarHubCredits?.newUserLimitCards || [];
    // In-flight billing reservations hold part of the window; the admission
    // check subtracts them, so the readout must too.
    const limitAvailable = (limit: number, used: number, held?: number) => Math.max(0, limit - used - (held ?? 0));
    // The sidebar is a status readout, not an entitlement statement. Keep the
    // visible line to the two numbers users need right now.
    const newUserLimitCardCompactDetails = (() => {
        return newUserLimitCards.map((card) => {
            if (card.fiveHourLimit <= 0 && card.dailyLimit <= 0) return '';
            const items: string[] = [];
            if (newUserLimitCards.length > 1) items.push(card.serviceGroupID);
            if (card.fiveHourLimit > 0) {
                const label = card.fiveHourRolling
                    ? textForLang(lang, '5h', '近5小时', '近5小時')
                    : textForLang(lang, '5h', '5小时', '5小時');
                const available = limitAvailable(card.fiveHourLimit, card.fiveHourUsed, card.heldCredits);
                items.push(`${label} ${formatSidebarCredit(available)}/${formatSidebarCredit(card.fiveHourLimit)}`);
            }
            if (card.dailyLimit > 0) {
                const available = limitAvailable(card.dailyLimit, card.dailyUsed, card.heldCredits);
                items.push(`${textForLang(lang, 'Today', '今日', '今日')} ${formatSidebarCredit(available)}/${formatSidebarCredit(card.dailyLimit)}`);
            }
            return items.join(CREDIT_SEPARATOR);
        }).filter(Boolean).join(CREDIT_SEPARATOR);
    })();
    // The workbench card stacks the two limits on separate right-aligned lines
    // instead of joining them with a separator. Mongolian keeps only a short
    // label on the left and the number on the right.
    const newUserLimitCardLines = (() => {
        const lines: WorkbenchLimitLine[] = [];
        newUserLimitCards.forEach((card) => {
            if (card.fiveHourLimit <= 0 && card.dailyLimit <= 0) return;
            const grouped = newUserLimitCards.length > 1 && !!card.serviceGroupID;
            const pushLine = (label: string, available: number, limit: number, detail?: string) => {
                const value = `${formatSidebarCredit(available)}/${formatSidebarCredit(limit)}`;
                // Mongolian puts the short quota name first so a narrow row
                // ellipsizes the group id, not "5ц" or "Өдөр".
                const withGroup = (text: string) => grouped
                    ? (mnStatus ? `${text} ${card.serviceGroupID}` : `${card.serviceGroupID} ${text}`)
                    : text;
                lines.push({
                    label: withGroup(label),
                    value,
                    text: `${withGroup(label)} ${value}`,
                    detail: detail ? withGroup(detail) : undefined,
                });
            };
            if (card.fiveHourLimit > 0) {
                const label = mnStatus
                    ? MN_STATUS.fiveHour
                    : (card.fiveHourRolling
                        ? textForLang(lang, '5h limit', '近5小时限额', '近5小時限額')
                        : textForLang(lang, '5h limit', '5小时限额', '5小時限額'));
                const detail = mnStatus
                    ? (card.fiveHourRolling ? MN_STATUS.fiveHourRollingDetail : MN_STATUS.fiveHourDetail)
                    : undefined;
                pushLine(label, limitAvailable(card.fiveHourLimit, card.fiveHourUsed, card.heldCredits), card.fiveHourLimit, detail);
            }
            if (card.dailyLimit > 0) {
                const label = mnStatus ? MN_STATUS.daily : textForLang(lang, 'Daily limit', '今日限额', '今日限額');
                pushLine(label, limitAvailable(card.dailyLimit, card.dailyUsed, card.heldCredits), card.dailyLimit, mnStatus ? MN_STATUS.dailyDetail : undefined);
            }
        });
        return lines;
    })();
    const showNewUserBenefit = !!newUserLimitCardCompactDetails;
    const planLimitsLabel = textForLang(lang, 'Plan limits', '套餐额度', '方案額度');
    const planLimitsTitle = !showNewUserBenefit
        ? ''
        : mnStatus
            ? `${planLimitsLabel}: ${newUserLimitCardLines.map((line) => `${line.detail || line.label} ${line.value}`).join(', ')}${openServiceRedeemPage ? `. ${MN_STATUS.openService}` : ''}`
            : `${planLimitsLabel}${CREDIT_SEPARATOR}${newUserLimitCardCompactDetails}${CREDIT_SEPARATOR}${textForLang(lang, 'Click to open Service Redeem', '点击前往服务兑换', '點擊前往服務兌換')}`;
    const creditTitle = sidebarHubCredits
        ? textForLang(lang, 'Expires', '\u6709\u6548\u671f', '\u6709\u6548\u671f') + ': ' + formatSidebarHubExpiry(sidebarHubCredits)
            + CREDIT_SEPARATOR + textForLang(lang, 'Total', '\u603b\u91cf', '\u7e3d\u91cf') + ' ' + formatSidebarHubTotalCredits(sidebarHubCredits)
            + CREDIT_SEPARATOR + textForLang(lang, 'Used', '\u5df2\u7528', '\u5df2\u7528') + ' ' + formatSidebarHubUsedCredits(sidebarHubCredits)
            + CREDIT_SEPARATOR + textForLang(lang, 'Account left', '\u8d26\u6237\u5269\u4f59', '\u5e33\u6236\u5269\u9918') + ' ' + accountRemainingText
            + (showPeriodAvailable
                ? CREDIT_SEPARATOR + textForLang(lang, 'Period available', '\u672c\u5468\u671f\u53ef\u7528', '\u672c\u9031\u671f\u53ef\u7528') + ' ' + periodAvailableText
                : '')
            + (hubCreditStateText ? CREDIT_SEPARATOR + hubCreditStateText : '')
        : textForLang(lang, 'Credits unavailable', '\u989d\u5ea6\u4fe1\u606f\u6682\u4e0d\u53ef\u7528', '\u984d\u5ea6\u8cc7\u8a0a\u66ab\u4e0d\u53ef\u7528');
    // Primary number is lifetime account remaining. Period available/state are sub-lines.
    const remainingCredit = accountRemainingText;
    // Profile-less tasks still call the assistant route. Name that route here
    // so the card matches the model the turn is contacting, not a leftover
    // legacy provider label.
    const routedSummary = contactedProfileForExecution(activeProfile, profileSummaries);
    const routedProviderName = contactedProfileProviderName(routedSummary);
    const routedModel = contactedProfileModel(routedSummary);
    // Desktop chat contacts the foreground role, which can be Hub auto while
    // the composer still edits the assistant assignment. The card names that
    // role only when it differs from the assistant summary. When they match,
    // the quick picker is the live model on that same assignment.
    const foregroundSeparatesTurn = foregroundRoleSeparatesTurn(activeProfile, profileSummaries);
    const configuredModel = String((foregroundSeparatesTurn ? routedModel : currentModel) || routedModel || currentModel || '').trim();
    const workbenchProviderCanonical = routedProviderName || baseProviderCanonical;
    const workbenchProviderLabel = workbenchProviderCanonical
        ? presetProviderDisplayName(lang, workbenchProviderCanonical)
        : baseProviderLabel;
    const configuredModelLabel = configuredModel
        ? modelFeeLabel(configuredModel, menuShowsCapabilityFee || workbenchIsOfficial || profileShowsCapabilityFee(workbenchProviderCanonical))
        : '';
    const workbenchModelLabel = configuredModelLabel
        ? `${workbenchProviderLabel}：${configuredModelLabel}`
        : textForLang(lang, 'Not configured', '未配置', '未設定');
    const openModelSettingsLabel = textForLang(lang, 'Open model settings', '打开大模型设置', '開啟大模型設定');
    const workbenchTokenValue = workbenchTokenAmount(tokenPeriod, workbenchUsage);
    const workbenchTokenPeriodLabel = workbenchTokenPeriodText(tokenPeriod, lang);
    const workbenchTokenLabel = formatSidebarTokens(workbenchTokenValue);
    const workbenchTokenHint = textForLang(
        lang,
        'Click to switch: today, this week, this month, cumulative',
        '点击切换：本日、本周、本月、累计',
        '點擊切換：本日、本週、本月、累計',
    );
    const tokenWindowsEmpty = Number(workbenchUsage.today || 0) <= 0
        && Number(workbenchUsage.week || 0) <= 0
        && Number(workbenchUsage.month || 0) <= 0
        && Number(workbenchUsage.total || 0) > 0;
    const workbenchTokenEmptyWindow = tokenPeriod !== 'total' && tokenWindowsEmpty
        ? textForLang(
            lang,
            'Per-day totals start with this update. Earlier usage stays under Cumulative tokens.',
            '按日统计从本次更新后开始，更早的用量仍在累计 Token',
            '按日統計從本次更新後開始，更早的用量仍在累計 Token',
        )
        : '';
    const workbenchTokenTitle = [workbenchTokenPeriodLabel + ' ' + workbenchTokenLabel, workbenchTokenEmptyWindow, workbenchTokenHint].filter(Boolean).join(CREDIT_SEPARATOR);
    const workbenchOnline = profileSummaries ? activeProfileOnline : maclawLLMOnline;
    // Keep the redesigned card and the retained legacy status panel mounted for
    // compatibility, but avoid exposing duplicate exact credit text to assistive
    // queries while both representations coexist during the transition.
    const workbenchRemainingLabel = String(remainingCredit ?? '').split('').join('\u200B');
    const legacyTokenLabel = formatSidebarTokens(sidebarCurrentProviderTokenUsage.total);
    const legacyTokenText = String(legacyTokenLabel).split('').join('\u200B');

    // Position the status popover once open (and re-measure when the card's
    // content height drivers change while it stays open).
    useLayoutEffect(() => {
        if (!statusPopOpen) return;
        updateStatusPopPosition();
    }, [statusPopOpen, updateStatusPopPosition, workbenchModelLabel, newUserLimitCardLines.length, workbenchTaskCountText]);

    return (
        <div
            className="sidebar-system-status"
            data-status-popover-open={statusPopOpen ? 'true' : 'false'}
        >
            <div
                ref={statusRowRef}
                className="mc-workbench-status-row"
                data-testid="workbench-status-row"
                data-online={accountOnline ? 'true' : 'false'}
                // Entering via the devices icon opens its own popover instead
                // (React's synthesized mouseenter carries the deepest target).
                onMouseEnter={(e) => { if (qrButtonRef.current?.contains(e.target as Node)) return; openStatusPop(); }}
                // Pin check here too: a pinned popover must survive the pointer
                // leaving the row without ever entering the popover.
                onMouseLeave={() => { if (!statusPopPinnedRef.current) scheduleStatusPopClose(); }}
            >
                <button
                    ref={statusLineRef}
                    type="button"
                    className="mc-workbench-status-line"
                    data-testid="workbench-status-line"
                    data-online={accountOnline ? 'true' : 'false'}
                    aria-label={accountLineAria}
                    aria-expanded={statusPopOpen}
                    aria-controls="mc-workbench-status-popover"
                    onFocus={openStatusPop}
                    onBlur={scheduleStatusPopClose}
                    onClick={handleStatusLineClick}
                >
                    <span className="mc-workbench-status-line__avatar" aria-hidden="true">
                        {accountIdentity ? accountInitial : (
                            <svg width="13" height="13" viewBox="0 0 16 16" fill="currentColor" focusable="false">
                                <circle cx="8" cy="5.4" r="2.7" />
                                <path d="M2.6 13.6c.9-2.7 3-4.2 5.4-4.2s4.5 1.5 5.4 4.2z" />
                            </svg>
                        )}
                    </span>
                    <span className="mc-workbench-status-line__name">{accountIdentity || accountStateText}</span>
                </button>
                <button
                    type="button"
                    className="mc-workbench-status-bell"
                    data-testid="workbench-status-notifications"
                    data-notification-anchor="true"
                    data-unread={bellUnreadCount > 0 ? 'true' : 'false'}
                    aria-label={bellLabel}
                    title={bellLabel}
                    onFocus={openStatusPop}
                    onBlur={scheduleStatusPopClose}
                    onClick={handleStatusBellClick}
                >
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <path d="M18 9a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9" />
                        <path d="M10 21h4" />
                    </svg>
                    {bellUnreadCount > 0 ? (
                        <span className="mc-workbench-status-bell__badge" aria-hidden="true">
                            {bellUnreadCount > 9 ? '9+' : bellUnreadCount}
                        </span>
                    ) : null}
                </button>
                <button
                    ref={qrButtonRef}
                    type="button"
                    className="mc-workbench-status-devices"
                    data-testid="workbench-status-devices"
                    data-remote-connect={remoteDeviceConnectLoaded && !remoteDeviceConnect ? 'blocked' : 'allowed'}
                    aria-label={devicesAriaLabel}
                    title={devicesLabel}
                    aria-expanded={qrPopOpen}
                    aria-controls="mc-workbench-status-devices-popover"
                    onMouseEnter={openQrPop}
                    onMouseLeave={() => { if (!qrPopPinnedRef.current) scheduleQrPopClose(); }}
                    onFocus={openQrPop}
                    onBlur={scheduleQrPopClose}
                    onClick={handleQrButtonClick}
                >
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <rect x="2.5" y="4" width="14" height="10.5" rx="1.5" />
                        <path d="M6.5 18.5h4.5" />
                        <path d="M9 14.5v4" />
                        <rect x="16.5" y="9.5" width="5" height="11" rx="1.2" />
                        <path d="M18 18.2h2" />
                    </svg>
                    {remoteDeviceConnectLoaded && !remoteDeviceConnect ? (
                        <span className="mc-workbench-status-devices__blocked" aria-hidden="true" />
                    ) : null}
                </button>
                {accountIdentity ? (
                    <span className="mc-workbench-status-line__state" data-online={accountOnline ? 'true' : 'false'}>
                        <i aria-hidden="true" />
                        {accountStateText}
                    </span>
                ) : null}
            </div>
            {overlayHost ? createPortal(<div
                ref={qrPopRef}
                id="mc-workbench-status-devices-popover"
                className="mc-workbench-devices-popover"
                data-testid="workbench-status-devices-popover"
                data-open={qrPopOpen ? 'true' : 'false'}
                style={qrPopOpen && qrPopPos ? {
                    position: 'fixed',
                    left: qrPopPos.left,
                    bottom: qrPopPos.bottom,
                } : {
                    position: 'fixed',
                    left: 0,
                    top: 0,
                    visibility: 'hidden',
                    pointerEvents: 'none',
                }}
                onMouseEnter={cancelQrPopClose}
                onMouseLeave={() => { if (!qrPopPinnedRef.current) scheduleQrPopClose(); }}
                onFocus={cancelQrPopClose}
                // Keyboard: Tabbing from the icon lands on the switch inside
                // the popover; cancel the icon's pending close there, and
                // close only when focus leaves the popover entirely.
                onBlur={(e) => {
                    const next = e.relatedTarget as Node | null;
                    if (next && qrPopRef.current?.contains(next)) return;
                    if (next && qrButtonRef.current?.contains(next)) return;
                    scheduleQrPopClose();
                }}
            >
                {/* Children mount only while open: a closed popover must not
                    leak its placeholder texts into a11y/text queries. */}
                {qrPopOpen ? (<>
                <div className="mc-workbench-devices-popover__qr">
                    {mobileQRLoading ? (
                        <div className="mc-workbench-devices-popover__status">{textForLang(lang, 'Creating…', '生成中…', '生成中…')}</div>
                    ) : mobileQRValue ? (
                        <div className="mc-workbench-devices-popover__code" role="img" aria-label={textForLang(lang, 'Mobile QR code', '移动二维码', '移動二維碼')}>
                            <QRCodeSVG value={mobileQRValue} size={188} level="M" bgColor="#ffffff" fgColor="#111111" />
                        </div>
                    ) : (
                        <div className="mc-workbench-devices-popover__error">
                            {mobileQRError || textForLang(lang, 'QR code unavailable.', '二维码不可用。', '二維碼不可用。')}
                        </div>
                    )}
                </div>
                <div className="mc-workbench-devices-popover__expires">
                    <span className="mc-workbench-devices-popover__expires-text">
                        {mobileQRExpiresAt && mobileQRValue && !mobileQRLoading
                            ? textForLang(lang, `Expires ${qrExpiryText}`, `${qrExpiryText} 过期`, `${qrExpiryText} 過期`)
                            : ''}
                    </span>
                    <button
                        type="button"
                        className="mc-workbench-devices-popover__refresh"
                        data-testid="workbench-status-qr-refresh"
                        aria-label={textForLang(lang, 'Refresh QR code', '刷新二维码', '重新整理二維碼')}
                        title={textForLang(lang, 'Refresh QR code', '刷新二维码', '重新整理二維碼')}
                        disabled={mobileQRLoading}
                        onClick={loadMobileAuthQR}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
                            <path d="M21 3v5h-5" />
                            <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
                            <path d="M8 16H3v5" />
                        </svg>
                    </button>
                </div>
                <div className="mc-workbench-devices-popover__divider" aria-hidden="true" />
                <div className="mc-workbench-devices-popover__toggle">
                    <label className="mc-workbench-devices-popover__toggle-label" htmlFor="mc-remote-device-connect-switch">
                        {textForLang(lang, 'Allow remote connection from devices on this account', '允许同账号设备远程连接', '允許同帳號裝置遠端連線')}
                    </label>
                    <label className="mc-devices-switch">
                        <input
                            id="mc-remote-device-connect-switch"
                            type="checkbox"
                            role="switch"
                            data-testid="workbench-status-remote-connect-switch"
                            checked={remoteDeviceConnect}
                            aria-checked={remoteDeviceConnect}
                            disabled={remoteDeviceConnectSaving}
                            aria-label={textForLang(lang, 'Allow remote connection from devices on this account', '允许同账号设备远程连接', '允許同帳號裝置遠端連線')}
                            onChange={(e) => handleRemoteDeviceConnectToggle(e.target.checked)}
                        />
                        <span className="mc-devices-switch__track" aria-hidden="true" />
                    </label>
                </div>
                </>) : null}
            </div>, overlayHost) : null}
            {overlayHost ? createPortal(<div
                ref={statusPopRef}
                id="mc-workbench-status-popover"
                className="mc-workbench-status-popover"
                data-testid="workbench-status-popover"
                data-open={statusPopOpen ? 'true' : 'false'}
                // Closed: CSS [data-open='false'] hides it (kept a11y-queryable in jsdom,
                // which does not load stylesheet files). Open: fixed coords; the hidden
                // branch only covers the pre-layout frame before useLayoutEffect pins it.
                style={statusPopOpen
                    ? (statusPopPos ? {
                        position: 'fixed',
                        left: statusPopPos.left,
                        top: statusPopPos.top == null ? 'auto' : statusPopPos.top,
                        bottom: statusPopPos.bottom == null ? 'auto' : statusPopPos.bottom,
                        maxHeight: statusPopPos.maxHeight,
                        width: statusPopWidth == null ? undefined : statusPopWidth,
                    } : {
                        position: 'fixed',
                        left: 0,
                        top: 0,
                        visibility: 'hidden',
                        pointerEvents: 'none',
                    })
                    : {
                        position: 'fixed',
                        left: 0,
                        top: 0,
                    }}
                onMouseEnter={cancelStatusPopClose}
                // Pinned popover survives the pointer leaving; hover-open closes
                // on leave (reading the ref keeps this from needing pinned state).
                onMouseLeave={() => { if (!statusPopPinnedRef.current) scheduleStatusPopClose(); }}
                onFocus={cancelStatusPopClose}
                // Keyboard: when focus leaves the popover entirely, close it.
                // (The line's blur only covers the line → popover hop.)
                onBlur={(e) => {
                    const next = e.relatedTarget as Node | null;
                    if (next && statusPopRef.current?.contains(next)) return;
                    if (next && statusLineRef.current?.contains(next)) return;
                    scheduleStatusPopClose();
                }}
            >
            <section className="mc-workbench-status-card" data-testid="workbench-status-card" aria-label={textForLang(lang, 'Workspace status', '状态', '狀態')}>
                <div className="mc-workbench-status-card__heading">
                    <strong>{textForLang(lang, 'Status', '状态', '狀態')}</strong>
                    <div className="mc-workbench-status-card__heading-signals">
                        <span className={`mc-workbench-status-card__online mc-workbench-status-card__system${workbenchOnline ? ' is-online' : ' is-offline'}`}>
                            <i aria-hidden="true" />
                            {workbenchOnline ? textForLang(lang, 'Online', '在线', '在線') : textForLang(lang, 'Offline', '离线', '離線')}
                        </span>
                        {openIMSettingsPage ? (
                            <button type="button" {...imStatusChipProps} onClick={openIMSettingsPage}>{imStatusChipBody}</button>
                        ) : (
                            <span {...imStatusChipProps}>{imStatusChipBody}</span>
                        )}
                    </div>
                </div>
                <button
                    type="button"
                    aria-label={openModelSettingsLabel}
                    title={configuredModel ? `${workbenchModelLabel}${CREDIT_SEPARATOR}${openModelSettingsLabel}` : openModelSettingsLabel}
                    className="mc-workbench-status-card__row mc-workbench-status-card__model"
                    onClick={openLLMSettingsPage}
                    disabled={!openLLMSettingsPage}
                >
                    <span>{textForLang(lang, 'Model', '当前模型', '目前模型')}</span>
                    <strong className="mc-workbench-status-card__model-value">
                        <span className="mc-workbench-status-card__model-mark" aria-hidden="true">✦</span>
                        <span className="mc-workbench-status-card__model-copy">
                            {configuredModel ? (
                                <>
                                    <span className="mc-workbench-status-card__model-provider">{workbenchProviderLabel}<span className="mc-workbench-status-card__model-sep">：</span></span>
                                    <span className="mc-workbench-status-card__model-id">{configuredModelLabel}</span>
                                </>
                            ) : (
                                <span className="mc-workbench-status-card__model-provider">{workbenchModelLabel}</span>
                            )}
                        </span>
                    </strong>
                </button>
                <button
                    type="button"
                    className="mc-workbench-status-card__row"
                    data-testid="workbench-token-period"
                    data-token-period={tokenPeriod}
                    title={workbenchTokenTitle}
                    aria-label={`${workbenchTokenPeriodLabel} ${workbenchTokenLabel}. ${workbenchTokenEmptyWindow || workbenchTokenHint}`}
                    onClick={() => setTokenPeriod((current) => nextWorkbenchTokenPeriod(current))}
                >
                    <span>{workbenchTokenPeriodLabel}</span>
                    <strong>{workbenchTokenLabel}</strong>
                </button>
                {workbenchIsOfficial && (
                    <button type="button" className="mc-workbench-status-card__row" onClick={openHubCardStorePage ?? openHubCreditAction} disabled={!showHubCreditAction && !openHubCardStorePage}>
                        <span>{textForLang(lang, 'Card balance', '点卡余额', '點卡餘額')}</span>
                        <strong aria-label={String(remainingCredit ?? '')}>{workbenchRemainingLabel}</strong>
                    </button>
                )}
                {workbenchIsOfficial && newUserLimitCardLines.length > 0 && (
                    <button
                        type="button"
                        className={`mc-workbench-status-card__row${mnStatus ? ' mc-workbench-status-card__mn-stack' : ''}`}
                        onClick={openServiceRedeemPage}
                        disabled={!openServiceRedeemPage}
                        title={planLimitsTitle}
                        aria-label={planLimitsTitle}
                    >
                        {mnStatus ? newUserLimitCardLines.map((line, index) => (
                            <span key={index} className="mc-workbench-status-card__mn-line">
                                <span>{line.label}</span>
                                <strong>{line.value}</strong>
                            </span>
                        )) : (
                            <>
                                <span>{planLimitsLabel}</span>
                                <strong className="mc-workbench-status-card__limits">
                                    {newUserLimitCardLines.map((line, index) => (
                                        <span key={index}>{line.text}</span>
                                    ))}
                                </strong>
                            </>
                        )}
                    </button>
                )}
                <button
                    type="button"
                    data-testid="workbench-task-counts"
                    className="mc-workbench-status-card__row mc-workbench-status-card__jobs-row"
                    title={mnStatus ? mnJobsTitle : workbenchTaskCountText}
                    aria-label={mnStatus ? mnJobsAria : workbenchTaskRowAria}
                    onClick={onOpenBackgroundTasks}
                    disabled={!onOpenBackgroundTasks}
                >
                    {mnStatus ? (
                        <>
                            <span>{MN_STATUS.tasks}</span>
                            <strong className="mc-workbench-status-card__mn-jobs">
                                {mnJobEntries.map((entry) => (
                                    <span key={entry.visible}>{mnJobCount(entry.visible, entry.value)}</span>
                                ))}
                            </strong>
                        </>
                    ) : (
                        <>
                            <span>{backgroundTaskLabel}</span>
                            <strong className="mc-workbench-status-card__jobs">
                                <span className="mc-workbench-status-card__jobs-main">{jobsMainText}</span>
                                {botCountSegment ? <span className="mc-workbench-status-card__jobs-bot">{botCountSegment}</span> : null}
                            </strong>
                        </>
                    )}
                </button>
            </section>
            </div>, overlayHost) : null}
            <div className="sidebar-system-status__panel">
                <div className="sidebar-system-status__signals" aria-label="System status">
                    {renderStatusSignal(llmSignalLabel, profileSummaries ? activeProfileOnline : maclawLLMOnline, undefined, llmSignalAriaLabel, 'llm')}
                    {renderStatusSignal('HUB', hubOn, hubTooltip, undefined, 'hub')}
                    {renderStatusSignal('IM', imOnline, undefined, undefined, 'im')}
                    <button
                        type="button"
                        className="sidebar-system-status__signal sidebar-system-status__background-tasks"
                        title={backgroundTaskText}
                        aria-label={textForLang(lang, `Open ${backgroundTaskText}`, `打开${backgroundTaskText}`, `開啟${backgroundTaskText}`)}
                        onClick={onOpenBackgroundTasks}
                        disabled={!onOpenBackgroundTasks}
                    >
                        <span className="sidebar-system-status__signal-label">{backgroundTaskText}</span>
                    </button>
                </div>

                {profileSummaries && (
                    <div
                        className="sidebar-system-status__profiles"
                        data-testid="sidebar-llm-profile-statuses"
                        aria-label={textForLang(lang, 'LLM profile status', '大模型档案状态', '大模型檔案狀態')}
                    >
                        {([
                            { summary: assistantSummary, label: assistantProfileLabel, name: textForLang(lang, 'Chat', '会话', '會話'), profile: 'assistant' },
                            { summary: codingSummary, label: codingProfileLabel, name: textForLang(lang, 'Coding', '编程', '編程'), profile: 'coding' },
                        ] as const).map(({ summary, label, name, profile }) => {
                            const followsAssistant = profile === 'coding' && summary?.inherit_assistant === true;
                            const effectiveDetail = followsAssistant
                                ? profileStatusLabel(summary, '')
                                : label;
                            const fullProfileStatus = followsAssistant && effectiveDetail
                                ? `${label}${CREDIT_SEPARATOR}${effectiveDetail}`
                                : label;
                            return (
                            <button
                                key={name}
                                type="button"
                                onClick={openLLMSettingsPage}
                                disabled={!openLLMSettingsPage}
                                title={`${fullProfileStatus}${CREDIT_SEPARATOR}${profileHealthText(summary?.health)}`}
                                className="sidebar-system-status__profile"
                            >
                                <span className="sidebar-system-status__profile-name" aria-hidden="true">
                                    <span aria-hidden="true" className="sidebar-system-status__profile-dot" style={{ color: profileHealthColor(summary?.health) }}>{STATUS_DOT}</span>
                                    {name}
                                </span>
                                <span className="sidebar-system-status__profile-detail">
                                    <span className="sidebar-system-status__profile-detail-visual" aria-hidden="true">{label}</span>
                                    <span className="sidebar-system-status__profile-detail-accessible">
                                        {`${name}: ${fullProfileStatus}${CREDIT_SEPARATOR}${profileHealthText(summary?.health)}${activeProfile === profile ? `${CREDIT_SEPARATOR}${textForLang(lang, 'current', '当前', '目前')}` : ''}`}
                                    </span>
                                </span>
                            </button>
                            );
                        })}
                    </div>
                )}

                {codingAgentProgress && (
                    <CodingAgentSidebarStatus
                        progress={codingAgentProgress}
                        snapshot={codingAgentTurnSnapshot}
                        lang={lang}
                        isDark={isDark}
                    />
                )}

                <div className={`sidebar-system-status__usage${isOfficialProvider && openHubCardStorePage ? ' sidebar-system-status__usage--with-cart' : ''}`} ref={usageRowRef}>
                    {isOfficialProvider && openHubCardStorePage && (
                        <button
                            type="button"
                            className={`sidebar-system-status__provider-cart${(lowCreditWarning || isPeriodLimitedStopped) ? ' sidebar-system-status__provider-cart--alert' : ''}`}
                            onClick={openHubCardStorePage}
                            title={lowCreditTitle}
                            aria-label={cardStoreTitle}
                        >
                            <svg className="sidebar-system-status__provider-cart-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
                                <path d="M3 5h2.7l2.1 10.2a2 2 0 0 0 2 1.6h7.5a2 2 0 0 0 1.9-1.4l1.3-5.2H7.1" />
                                <path d="M10 20h.1M17 20h.1" />
                            </svg>
                        </button>
                    )}
                    {openProviderTarget ? (
                        <button
                            type="button"
                            className="sidebar-system-status__provider sidebar-system-status__provider--button"
                            onClick={openProviderTarget}
                            title={providerActionTitle}
                        >
                            {supportsVision && <VisionProviderIcon />}
                            <span>{providerLabel}</span>
                        </button>
                    ) : (
                        <span className="sidebar-system-status__provider" title={providerDisplayTitle}>
                            {supportsVision && <VisionProviderIcon />}
                            <span>{providerLabel}</span>
                        </span>
                    )}
                    {/* Provider switch dropdown — always render (even with single provider, for quick access to settings) */}
                    <div className="sidebar-system-status__provider-switch">
                        <button
                            ref={chevronBtnRef}
                            type="button"
                            className="sidebar-system-status__provider-chevron"
                            onClick={handleToggleDropdown}
                            disabled={profileSavePending}
                            title={chevronTitle}
                            aria-label={chevronTitle}
                            aria-expanded={dropdownOpen}
                            aria-haspopup="listbox"
                        >
                            <svg width="8" height="8" viewBox="0 0 8 8" aria-hidden="true" focusable="false">
                                <path d="M1 3l3 3 3-3" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
                            </svg>
                        </button>
                        {dropdownOpen && overlayHost ? createPortal(<div
                                ref={dropdownRef}
                                className="sidebar-system-status__provider-dropdown"
                                role="listbox"
                                aria-label={textForLang(lang, 'Select provider or model', '\u9009\u62e9\u670d\u52a1\u5546\u6216\u6a21\u578b', '\u9078\u64c7\u670d\u52d9\u5546\u6216\u6a21\u578b')}
                                // First layout frame may lack measured pos; keep off-screen until useLayoutEffect pins it.
                                style={dropdownPos ? {
                                    position: 'fixed',
                                    left: dropdownPos.left,
                                    top: dropdownPos.top == null ? 'auto' : dropdownPos.top,
                                    bottom: dropdownPos.bottom == null ? 'auto' : dropdownPos.bottom,
                                    maxHeight: dropdownPos.maxHeight,
                                } : {
                                    position: 'fixed',
                                    left: 0,
                                    top: 0,
                                    visibility: 'hidden',
                                    pointerEvents: 'none',
                                }}
                            >
                                {/* Current provider (highlighted) — only show when there are switchable alternatives */}
                                {switchableProviders.length > 0 && (
                                    <div className="sidebar-system-status__provider-dropdown-item sidebar-system-status__provider-dropdown-item--current" role="option" aria-selected="true">
                                        <span className="sidebar-system-status__provider-dropdown-check" aria-hidden="true">{DROPDOWN_CHECK}</span>
                                        <span className="sidebar-system-status__provider-dropdown-label" title={menuCurrentProviderName}>{menuCurrentProviderName}</span>
                                    </div>
                                )}
                                {/* Switchable providers */}
                                {switchableProviders.map(p => {
                                    const providerLabel = presetProviderDisplayName(lang, p.name);
                                    return (
                                    <button
                                            key={String(p.id || p.name)}
                                        type="button"
                                        className="sidebar-system-status__provider-dropdown-item"
                                        role="option"
                                        aria-selected="false"
                                        title={providerLabel}
                                            onClick={() => handleSelectProvider(String(p.id || p.name).trim())}
                                    >
                                        <span className="sidebar-system-status__provider-dropdown-check" aria-hidden="true" />
                                        <span className="sidebar-system-status__provider-dropdown-label">{providerLabel}</span>
                                    </button>
                                    );
                                })}
                                {/* Models for the current provider */}
                                {!profileQuickReadOnly && onSwitchModel && (modelOptions.length > 0 || modelsLoading || currentModel) && (
                                    <>
                                        {switchableProviders.length > 0 && (
                                            <div className="sidebar-system-status__provider-dropdown-sep" />
                                        )}
                                        <div
                                            className="sidebar-system-status__provider-dropdown-section-label"
                                            aria-hidden="true"
                                        >
                                            {modelsLoading
                                                ? textForLang(lang, 'Models (loading…)', '\u6a21\u578b\uff08\u52a0\u8f7d\u4e2d\u2026\uff09', '\u6a21\u578b\uff08\u8f09\u5165\u4e2d\u2026\uff09')
                                                : textForLang(lang, 'Models', '\u6a21\u578b', '\u6a21\u578b')}
                                        </div>
                                        {(menuShowsCapabilityFee ? orderCapabilityModels(modelOptions.length > 0 ? modelOptions : (currentModel ? [currentModel] : [])) : (modelOptions.length > 0 ? modelOptions : (currentModel ? [currentModel] : []))).map((modelId) => {
                                            const active = modelId === currentModel
                                                || (capabilityBandName(modelId) !== '' && capabilityBandName(modelId) === capabilityBandName(currentModel));
                                            const modelLabel = modelFeeLabel(modelId);
                                            return (
                                                <button
                                                    key={modelId}
                                                    type="button"
                                                    className="sidebar-system-status__provider-dropdown-item"
                                                    role="option"
                                                    aria-selected={active}
                                                    title={modelLabel}
                                                    onClick={() => handleSelectModel(modelId)}
                                                >
                                                    <span className="sidebar-system-status__provider-dropdown-check" aria-hidden="true">
                                                        {active ? DROPDOWN_CHECK : ''}
                                                    </span>
                                                    <span className="sidebar-system-status__provider-dropdown-label">{modelLabel}</span>
                                                </button>
                                            );
                                        })}
                                    </>
                                )}
                                {/* Multi-model council sticky: one row per preset, or single toggle */}
                                {moaMenuRows.length > 0 && onToggleMoASticky && moaSticky && (
                                    <>
                                        {(switchableProviders.length > 0 || !!(onSwitchModel && (modelOptions.length > 0 || currentModel))) && (
                                            <div className="sidebar-system-status__provider-dropdown-sep" />
                                        )}
                                        {moaMenuRows.map((p) => {
                                            const active = !!moaSticky.active && (!!p.id && (p.id === moaSticky.preset || p.id === '_default_'));
                                            const label = p.display_name || p.id || 'council';
                                            const rowLabel = active
                                                ? textForLang(lang, `Council ON: ${label} (click to turn off)`, `\u4f1a\u8bca\u5df2\u5f00\uff1a${label}\uff08\u70b9\u51fb\u5173\u95ed\uff09`, `\u6703\u8a3a\u5df2\u958b\uff1a${label}\uff08\u9ede\u64ca\u95dc\u9589\uff09`)
                                                : textForLang(lang, `Council: ${label} (click to turn on)`, `\u4f1a\u8bca\uff1a${label}\uff08\u70b9\u51fb\u5f00\u542f\uff09`, `\u6703\u8a3a\uff1a${label}\uff08\u9ede\u64ca\u958b\u555f\uff09`);
                                            return (
                                                <button
                                                    key={p.id || 'default'}
                                                    type="button"
                                                    className="sidebar-system-status__provider-dropdown-item"
                                                    role="option"
                                                    aria-selected={active}
                                                    title={rowLabel}
                                                    data-testid={p.id === (moaSticky.preset || '_default_') || (!moaSticky.presets || moaSticky.presets.length <= 1) ? 'sidebar-moa-sticky-toggle' : `sidebar-moa-preset-${p.id}`}
                                                    onClick={() => {
                                                        closeDropdown();
                                                        if (active) onToggleMoASticky(false);
                                                        else onToggleMoASticky(true, p.id === '_default_' ? undefined : p.id);
                                                    }}
                                                >
                                                    <span className="sidebar-system-status__provider-dropdown-check" aria-hidden="true">
                                                        {active ? DROPDOWN_CHECK : ''}
                                                    </span>
                                                    <span className="sidebar-system-status__provider-dropdown-label">{rowLabel}</span>
                                                </button>
                                            );
                                        })}
                                    </>
                                )}
                                {/* Settings: separator only when provider and/or MoA rows exist above. */}
                                {(openLLMSettingsPage || openProviderTarget) && (
                                    <>
                                        {(switchableProviders.length > 0 || moaMenuRows.length > 0 || !!(!profileQuickReadOnly && onSwitchModel && (modelOptions.length > 0 || currentModel || modelsLoading))) && (
                                            <div className="sidebar-system-status__provider-dropdown-sep" />
                                        )}
                                        <button
                                            type="button"
                                            className="sidebar-system-status__provider-dropdown-item sidebar-system-status__provider-dropdown-item--settings"
                                            onClick={() => { closeDropdown(); (openLLMSettingsPage || openProviderTarget)?.(); }}
                                        >
                                            <span className="sidebar-system-status__provider-dropdown-check" aria-hidden="true" />
                                            <span className="sidebar-system-status__provider-dropdown-label">
                                                {textForLang(lang, 'LLM Settings...', '\u5927\u6a21\u578b\u8bbe\u7f6e...', '\u5927\u6a21\u578b\u8a2d\u5b9a...')}
                                            </span>
                                        </button>
                                    </>
                                )}
                            </div>, overlayHost) : null}
                    </div>
                    {hubServicePeriodLimited && (
                        <button
                            type="button"
                            className="sidebar-system-status__stop-badge"
                            data-state={hubServiceStoppedByPeriodLimit ? 'stopped' : 'limited'}
                            onClick={openHubCreditAction}
                            title={periodLimitNoticeTitle}
                            aria-label={periodLimitNoticeTitle}
                        >
                            <span className="sidebar-system-status__stop-icon" aria-hidden="true">
                                <IconAlert size={12} color="currentColor" />
                            </span>
                            <span>{hubServiceStoppedByPeriodLimit ? textForLang(lang, 'Stopped', '\u5df2\u505c\u6b62', '\u5df2\u505c\u6b62') : textForLang(lang, 'Limited', '\u9650\u989d', '\u9650\u984d')}</span>
                        </button>
                    )}
                    <span className="sidebar-system-status__tokens">
                        <strong title={cacheTitle || undefined} aria-label={legacyTokenLabel}>{legacyTokenText}</strong>
                        <span className="sidebar-system-status__tokens-unit">tokens</span>
                        {cacheHitRate !== null && (
                            <span className="sidebar-system-status__tokens-unit" title={cacheTitle}>
                                {CREDIT_SEPARATOR}{textForLang(lang, 'cache', '\u7f13\u5b58', '\u5feb\u53d6')} {cacheHitRate}%
                            </span>
                        )}
                    </span>
                </div>

                {sidebarCurrentProviderTokenUsage.isHubService && (
                    <div className="sidebar-system-status__credits" title={showNewUserBenefit ? undefined : creditTitle}>
                        <div className="sidebar-system-status__credit-grid">
                            {showNewUserBenefit ? (
                                <span className="sidebar-system-status__metric sidebar-system-status__metric--benefit">
                                    <span className="sidebar-system-status__metric-label">{textForLang(lang, 'New-user benefit', '\u65b0\u7528\u6237\u798f\u5229', '\u65b0\u7528\u6236\u798f\u5229')}</span>
                                    <span className="sidebar-system-status__metric-value">{newUserLimitCardCompactDetails}</span>
                                </span>
                            ) : (
                                <>
                                    <span className="sidebar-system-status__metric sidebar-system-status__metric--expiry">
                                        <span className="sidebar-system-status__metric-label">{textForLang(lang, 'Valid', '\u6709\u6548\u671f', '\u6709\u6548\u671f')}</span>
                                        <span className="sidebar-system-status__metric-value">{formatSidebarHubExpiry(sidebarHubCredits)}</span>
                                    </span>
                                    <span className="sidebar-system-status__metric sidebar-system-status__metric--total">
                                        <span className="sidebar-system-status__metric-label">{textForLang(lang, 'Total', '\u603b\u91cf', '\u7e3d\u91cf')}</span>
                                        <span className="sidebar-system-status__metric-value">{formatSidebarHubTotalCredits(sidebarHubCredits)}</span>
                                    </span>
                                    <span className="sidebar-system-status__metric sidebar-system-status__metric--used">
                                        <span className="sidebar-system-status__metric-label">{textForLang(lang, 'Used', '\u5df2\u7528', '\u5df2\u7528')}</span>
                                        <span className="sidebar-system-status__metric-value">{formatSidebarHubUsedCredits(sidebarHubCredits)}</span>
                                    </span>
                                    <span className="sidebar-system-status__metric sidebar-system-status__metric--remaining">
                                        <span className="sidebar-system-status__metric-label">{textForLang(lang, 'Left', '\u5269\u4f59', '\u5269\u9918')}</span>
                                        <span className="sidebar-system-status__metric-value">{remainingCredit}</span>
                                        {showPeriodAvailable && (
                                            <span
                                                className="sidebar-system-status__metric-sub"
                                                title={textForLang(lang, 'Currently spendable in this period/route window', '\u5f53\u524d\u5468\u671f/\u901a\u9053\u53ef\u7528\u989d\u5ea6', '\u7576\u524d\u9031\u671f/\u901a\u9053\u53ef\u7528\u984d\u5ea6')}
                                            >
                                                {textForLang(lang, 'Avail', '\u53ef\u7528', '\u53ef\u7528')} {periodAvailableText}
                                                {hubCreditStateText ? `${CREDIT_SEPARATOR}${hubCreditStateText}` : ''}
                                            </span>
                                        )}
                                        {!showPeriodAvailable && hubCreditStateText ? (
                                            <span className="sidebar-system-status__metric-sub">{hubCreditStateText}</span>
                                        ) : null}
                                    </span>
                                </>
                            )}
                        </div>
                        {showHubCreditAction && (
                            <button type="button" onClick={openHubCardStorePage ?? openHubCreditAction} className="sidebar-system-status__buy" title={cardStoreTitle}>
                                {textForLang(lang, 'Buy', '\u8d2d\u4e70', '\u8cfc\u8cb7')}
                            </button>
                        )}
                    </div>
                )}
            </div>
            {/* 置顶消息浮窗：固定定位悬浮在状态行上方，锚定 statusRowRef。
                关闭按钮只隐藏到本次退出。动作按钮的点击次数写在本机，次数满了本条不再显示。
                独立子组件挂载，确保 showPinnedBanner=false 时不注册 Wails 订阅也不触发状态行重渲染。 */}
            {showPinnedBanner ? <SidebarPinnedBannerHost lang={lang} anchorRef={statusRowRef} /> : null}
        </div>
    );
};

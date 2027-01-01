import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import './UtilitiesPage.css';
import { EventsOn, BrowserOpenURL, ClipboardSetText } from '../../../wailsjs/runtime';
import { ClearBotNodeResult, ClearHubDeployResult, DeployBotNode, DeployHub, InitBotNodeAdmin, ListBotNodes, ListHubDeploys, LoadConfig, ProbeBotNodeSrv, RegisterBotNode, UpgradeBotNode } from '../../../wailsjs/go/main/App';
import { EVENT_EXPERTS_CHANGED, EVENT_SURVEY_UPDATED } from '../../constants/events';
import { ConfirmDialog } from '../modals/ConfirmDialog';
import { useDialog } from '../CustomDialog';
import {
    buildGroupBreakdown,
    buildPublishChecklist,
    buildSurveyOperatorHelp,
    buildSurveyShareSummary,
    buildUpdateSurveyPayload,
    completionPercent,
    createEmptyQuestion,
    deadlineListBadge,
    deadlineLocalToRFC3339,
    deadlineRFC3339ToLocal,
    detailToEditorQuestions,
    expandResponseAnswers,
    extractTextAnswers,
    filterResponsesByGroup,
    filterResponsesByOption,
    filterResponsesByQuery,
    filterSurveysByQuery,
    filterTextAnswers,
    formatCompletionBadge,
    formatShortCodeForCopy,
    formatSurveyIMCommand,
    isDeadlineExpired,
    moveOptionAt,
    moveQuestionAt,
    newOptionId,
    publishChecklistReady,
    selectArchivableIds,
    selectDeletableIds,
    shouldWarnExportPII,
    sortSurveys,
    surveyStatusBadgeClass,
    surveyStatusLabel,
    type EditorQuestion,
    type SurveyListSort,
    type SurveyOperatorHelpGroup,
} from './utilitiesSurveyEditor';
import { mapLansengerGroupsForSurveyBind, parseWailsJSON } from './utilitiesParse';
import { startVisibleInterval } from '../../utils/visibleInterval';
import { meetingRecordBaseTitle, meetingRecordCardDesc } from './utilitiesMeetingRecord';
import { ExpertEditorDialog } from './ExpertEditorDialog';
import { ExpertMarketDialog } from '../ExpertMarketDialog';
import { ExpertShareDialog } from '../ExpertShareDialog';
import type { ExpertDefinition } from '../ai/expertTypes';
import type { CodingTaskLaunch } from '../ai/codingTaskLaunch';
import { DEFAULT_EXPERT_ICON, expertDefinitionFromInstallResult, expertPageForIndex, overlayInstalledItems, parseExpertListJSON, withInstalledExpert } from '../ai/expertTypes';
import { VirtualRepositoryWorkspace } from './VirtualRepositoryWorkspace';
import { MCPServerPanel } from './MCPServerPanel';
import { DesktopEnvPanel } from './DesktopEnvPanel';
import { RemoteControlPanel } from './RemoteControlPanel';
import { GitHubRepoMaintWorkspace } from './GitHubRepoMaintWorkspace';
import { tailText } from '../../i18n/mnTail'
import { isToolDisabledByPolicy, useHubToolPolicies } from './hubToolPolicies';

export { parseWailsJSON, mapLansengerGroupsForSurveyBind } from './utilitiesParse';

const utilitiesDateTimeFormatter = new Intl.DateTimeFormat(undefined, {
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
    second: '2-digit',
});

function formatUtilitiesDateTime(raw: string): string {
    const d = new Date(raw);
    return Number.isNaN(d.getTime()) ? String(d) : utilitiesDateTimeFormatter.format(d);
}

type View = 'home' | 'survey-list' | 'survey-edit' | 'survey-results' | 'virtual-repository' | 'browser-extension' | 'hub-deploy' | 'bot-node' | 'mcp-server' | 'desktop-env' | 'remote-control' | 'github-repo-maint';

type HubDeployRow = {
    id: string;
    host: string;
    port?: number;
    user?: string;
    email?: string;
    public_url?: string;
    admin_user?: string;
    admin_password?: string;
    hub_id?: string;
    pending?: boolean;
    status: string;
    message?: string;
};

function hubDeployStatusText(row: HubDeployRow): string {
    if (row.status === 'ready' && row.pending) return '等待确认';
    switch (row.status) {
        case 'deploying': return '正在安装';
        case 'registering': return '正在注册';
        case 'ready': return '已完成';
        case 'failed': return '失败';
        default: return row.status;
    }
}

/** Badge color bucket for a Hub deploy row; waiting-for-confirm is its own state. */
function hubDeployStatusKind(row: HubDeployRow): string {
    return row.status === 'ready' && row.pending ? 'pending' : row.status;
}

type BotNodeRow = {
    id: string;
    name?: string;
    host: string;
    port?: number;
    user?: string;
    can_sudo?: boolean;
    with_srv?: boolean;
    srv_source?: string;
    srv_version?: string;
    hub_url?: string;
    public?: boolean;
    public_url?: string;
    node_id?: string;
    admin_user?: string;
    admin_ready?: boolean;
    status: string;
    message?: string;
};

function botNodeAdminClientError(password: string, confirm: string, withSrv: boolean, text: { required: string; again: string; mismatch: string; short: string; long: string }): string {
    if (!password) return text.required;
    if (!confirm) return text.again;
    if (password !== confirm) return text.mismatch;
    const min = withSrv ? 10 : 8;
    if (password.length < min) return text.short.replace('{n}', String(min));
    if (new TextEncoder().encode(password).length > 72) return text.long;
    return '';
}

function botNodeStatusText(row: BotNodeRow, lang?: string): string {
    switch (row.status) {
        case 'deploying': return tailText(lang ?? '', 'Installing', '正在安装');
        case 'registering': return tailText(lang ?? '', 'Registering', '正在向 Hub 注册');
        case 'initializing': return tailText(lang ?? '', 'Initializing admin', '正在初始化管理员');
        case 'upgrading': return tailText(lang ?? '', 'Updating', '正在更新');
        case 'ready': return tailText(lang ?? '', 'Registered', '已注册');
        case 'failed': return tailText(lang ?? '', 'Failed', '失败');
        default: return row.status;
    }
}

type BrowserExtensionRow = {
    browser: string;
    state: string;
    detail?: string;
};

const BROWSER_EXT_DETAIL: Record<string, readonly [string, string, string]> = {
    'not-installed': ['Not installed', '未安装', '未安裝'],
    'installed': ['Installed', '已安装', '已安裝'],
    'needs-restart': ['The browser was still running when this was registered. Quit it completely, then open it again.', '写入登记时浏览器还在运行，请先完全退出再打开', '寫入登記時瀏覽器還在運行，請先完全退出再打開'],
    'version-mismatch': ['The extension version does not match this app.', '扩展版本与本机程序不一致', '擴充版本與本機程式不一致'],
    'edge-silent': ['It installs when the browser starts. You do not need to click Enable.', '启动浏览器后会自动装上，无需再点启用', '啟動瀏覽器後會自動裝上，無需再點啟用'],
    'safari-checkbox': ['Turn this on in Safari settings.', '请在 Safari 设置里勾选这一项', '請在 Safari 設定裡勾選這一項'],
    'store-enable': ['Confirm the browser\'s enable prompt.', '请在浏览器的启用提示里确认', '請在瀏覽器的啟用提示裡確認'],
    'no-store-url': ['Choose Install to prepare the extension folder, then load it in the browser.', '点「安装」准备扩展目录，再按提示在浏览器里加载', '點「安裝」準備擴充目錄，再按提示在瀏覽器裡載入'],
    'local-enable': ['The extension is registered on this computer. Confirm the browser enable prompt.', '已从本机登记扩展，请在浏览器的启用提示里确认', '已從本機登記擴充功能，請在瀏覽器的啟用提示裡確認'],
    'load-unpacked': ['The extension is not loaded, so the page has no Add to Companion menu. On the extensions page, turn on Developer mode and leave it on, choose Load unpacked, and select this folder.', '扩展还没装进浏览器，所以页面上没有「添加到伴读」。在扩展页打开开发者模式并保持开启（Edge 为开发人员模式），点 Load unpacked（中文 Chrome 为“加载已解压的扩展程序”，Edge 为“加载解压缩”），并选中此文件夹。', '擴充功能尚未載入瀏覽器，所以頁面上沒有「添加到伴讀」。在擴充功能頁打開開發人員模式並保持開啟，點 Load unpacked（「載入未封裝項目」），並選取此資料夾。'],
    'linux-chrome': ['Chrome on Linux cannot be installed silently. Choose Install to prepare the folder, then load it unpacked.', 'Linux Chrome 无法静默安装。点「安装」准备扩展目录，再按提示加载已解压的扩展程序', 'Linux Chrome 無法靜默安裝。點「安裝」準備擴充目錄，再按提示載入未封裝項目'],
    'no-crx': ['This build has no CRX signing key, so Edge cannot install the extension.', '当前构建没有 CRX 签名密钥，Edge 无法安装扩展', '目前組建沒有 CRX 簽章金鑰，Edge 無法安裝擴充功能'],
    'safari-unsigned': ['The Safari extension is not signed into this build yet.', 'Safari 扩展尚未签进这个版本', 'Safari 擴充尚未簽進這個版本'],
    'login-item': ['Allow the companion helper in Login Items.', '请在系统设置的登录项里允许伴读助手', '請在系統設定的登入項目裡允許伴讀助手'],
    'register-failed': ['The browser registration could not be written.', '浏览器登记没有写成', '瀏覽器登記沒有寫成'],
};

function browserExtensionDetail(lang: string | undefined, code: string | undefined): string {
    const row = BROWSER_EXT_DETAIL[code || ''];
    if (!row) return '';
    return tailText(lang, row[0], row[1], row[2]);
}

function browserExtensionName(browser: string): string {
    if (browser === 'edge') return 'Edge';
    if (browser === 'safari') return 'Safari';
    return 'Chrome';
}

function browserExtensionMark(browser: string): string {
    if (browser === 'edge') return 'E';
    if (browser === 'safari') return 'S';
    return 'C';
}

function browserExtensionBadge(lang: string | undefined, state: string, detail?: string): string {
    if (detail === 'load-unpacked') return tailText(lang, 'Not loaded', '未加载', '未載入');
    switch (state) {
        case 'installed':
            return tailText(lang, 'Installed', '已安装', '已安裝');
        case 'needs-restart':
            return tailText(lang, 'Restart browser', '需重启浏览器', '需重啟瀏覽器');
        case 'needs-enable':
            return tailText(lang, 'Confirm in browser', '待确认', '待確認');
        case 'failed':
            return tailText(lang, 'Not installed yet', '尚未安装', '尚未安裝');
        default:
            return tailText(lang, 'Not installed', '未安装', '未安裝');
    }
}

function browserExtensionOfferInstall(row: BrowserExtensionRow): '' | 'install' | 'again' | 'load' {
    if (row.detail === 'safari-checkbox' || row.detail === 'safari-unsigned' || row.detail === 'login-item' || row.detail === 'no-crx') {
        return '';
    }
    if (row.detail === 'load-unpacked') return 'load';
    if (row.state === 'failed' && (row.detail === 'no-store-url' || row.detail === 'register-failed' || row.detail === 'linux-chrome')) return 'install';
    if (row.state === 'needs-enable' || row.state === 'needs-restart') return 'again';
    return '';
}

type SurveySummary = {
    id: string;
    short_code: string;
    title: string;
    status: string;
    description?: string;
    updated_at?: string;
    created_at?: string;
    binding_count?: number;
    question_count?: number;
    response_count?: number;
    settings?: {
        deadline?: string;
        target_count?: number;
        anonymous?: boolean;
    };
};

type SurveyDetail = SurveySummary & {
    questions?: Array<{
        id: string;
        type: string;
        title: string;
        required?: boolean;
        options?: Array<{ id: string; label: string }>;
        min?: number;
        max?: number;
        max_length?: number;
    }>;
    bindings?: Array<{ platform: string; group_id: string; group_name?: string }>;
    settings?: {
        anonymous?: boolean;
        allow_update?: boolean;
        allow_p2p?: boolean;
        target_count?: number;
        deadline?: string;
    };
    /** Present when publish requested announce and some groups failed. */
    announce_failures?: string[];
};

/** Deduplicate the generated Wails binding import; retry after a transient load failure. */
let appModulePromise: Promise<any | null> | null = null;

function getApp(): Promise<any | null> {
    if (!appModulePromise) {
        appModulePromise = import('../../../wailsjs/go/main/App').catch(() => {
            appModulePromise = null;
            return null;
        });
    }
    return appModulePromise;
}

/** Stroke icons for home tool cards — same conventions as the AppsPage icon set. */
const ToolCardIcon = ({ kind }: { kind: 'survey' | 'meeting' | 'vscode' | 'repository' | 'extension' | 'hub' | 'node' | 'mcp' | 'desktop' }) => {
    const common = {
        viewBox: '0 0 24 24',
        fill: 'none',
        stroke: 'currentColor',
        strokeWidth: 1.8,
        strokeLinecap: 'round' as const,
        strokeLinejoin: 'round' as const,
        'aria-hidden': true,
    };
    switch (kind) {
        case 'survey':
            return (
                <svg {...common}>
                    <rect x="8" y="2" width="8" height="4" rx="1" />
                    <path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2" />
                    <path d="M9 11h6M9 15h4" />
                </svg>
            );
        case 'meeting':
            return (
                <svg {...common}>
                    <rect x="9" y="2" width="6" height="12" rx="3" />
                    <path d="M5 10v1a7 7 0 0 0 14 0v-1M12 18v4M8 22h8" />
                </svg>
            );
        case 'vscode':
            return (
                <svg {...common}>
                    <path d="m8 7-5 5 5 5M16 7l5 5-5 5" />
                </svg>
            );
        case 'repository':
            return (
                <svg {...common}>
                    <path d="M3 6.5h7l2 2h9v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
                    <path d="M8 13h8M12 10v6" />
                </svg>
            );
        case 'extension':
            return (
                <svg {...common}>
                    <path d="M8 4h8a2 2 0 0 1 2 2v3" />
                    <rect x="3" y="8" width="12" height="10" rx="2" />
                    <path d="M7 13h4" />
                </svg>
            );
        case 'hub':
            return (
                <svg {...common}>
                    <rect x="3" y="4" width="18" height="6" rx="1.5" />
                    <rect x="3" y="14" width="18" height="6" rx="1.5" />
                    <path d="M7 7h.01M7 17h.01" />
                </svg>
            );
        case 'node':
            return (
                <svg {...common}>
                    <circle cx="6" cy="12" r="2.2" />
                    <circle cx="18" cy="7" r="2.2" />
                    <circle cx="18" cy="17" r="2.2" />
                    <path d="M8.2 11.2 15.8 8M8.2 12.8 15.8 16" />
                </svg>
            );
        case 'mcp':
            return (
                <svg {...common}>
                    <rect x="3" y="4" width="18" height="6" rx="1.5" />
                    <path d="M7 7h.01M12 7h5" />
                    <path d="M8 14h8M10 14v4M14 14v4" />
                </svg>
            );
        case 'desktop':
            return (
                <svg {...common}>
                    <rect x="3" y="4" width="18" height="12" rx="1.5" />
                    <path d="M8 20h8M12 16v4" />
                </svg>
            );
    }
};

/** Small trailing arrow shown after each tool card CTA label. */
const ToolCardCtaArrow = () => (
    <svg
        className="utilities-tool-card__cta-arrow"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={2.2}
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
    >
        <path d="M4 12h14M13 7l5 5-5 5" />
    </svg>
);

/** Marketplace is an adjacent destination of the AI expert library. */
const ExpertMarketIcon = () => (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.9} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M4 10.5V20h16v-9.5" />
        <path d="M3 10.5 5.2 4h13.6l2.2 6.5" />
        <path d="M3 10.5c.7 1.2 2 1.8 3.3 1.8s2.6-.6 3.3-1.8c.7 1.2 2 1.8 3.4 1.8 1.3 0 2.6-.6 3.3-1.8.7 1.2 2 1.8 3.4 1.8s2.6-.6 3.3-1.8" />
        <path d="M9 20v-4h6v4" />
    </svg>
);

/** Leading magnifier for the expert library search field. */
const ExpertSearchIcon = () => (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.6} strokeLinecap="round" aria-hidden="true">
        <circle cx="7" cy="7" r="4.4" />
        <line x1="10.4" y1="10.4" x2="13.6" y2="13.6" />
    </svg>
);

/** Capability chips shown on a marketplace-style expert card (capped to keep card heights even). */
const EXPERT_CARD_TAG_LIMIT = 3;

/** Chip key of the catch-all 其它 bucket in the category filter row. */
const EXPERT_CATEGORY_OTHER = 'other';
/** Display label of the catch-all chip. A taxonomy entry with this name is
 * folded into the catch-all chip so the row never renders two 其它 chips. */
const EXPERT_CATEGORY_OTHER_LABEL = '其它';

/**
 * Chip key a card belongs to: its own market category when that name is still
 * part of the current HubCenter taxonomy, otherwise the 其它 catch-all (empty
 * tag, unshared local experts, builtins, a name the administrator removed, or
 * an explicit 其它 tag — one chip always holds the untagged remainder).
 */
const expertCategoryFor = (expert: ExpertDefinition, names: string[]): string => {
    const tag = String(expert?.category || '').trim();
    if (tag && tag !== EXPERT_CATEGORY_OTHER_LABEL && names.includes(tag)) return tag;
    return EXPERT_CATEGORY_OTHER;
};

const expertCardTagChips = (expert: ExpertDefinition): { visible: string[]; overflow: number } => {
    const labels = expert.managed_industry
        ? (expert.industry_names || [])
        : [...(expert.skills || []), ...(expert.tools || [])];
    // Dedupe after the display mapping: "fs_read" and "fs read" would
    // otherwise both survive a raw-string Set and collide as React keys.
    const clean = Array.from(new Set(
        labels.map(label => String(label).trim().replace(/_/g, ' ')).filter(Boolean),
    ));
    return {
        visible: clean.slice(0, EXPERT_CARD_TAG_LIMIT),
        overflow: Math.max(0, clean.length - EXPERT_CARD_TAG_LIMIT),
    };
};

/**
 * Marketplace-style card summary: circular avatar, name with a small source
 * badge (or "optimized from" lineage), two-line description and capability
 * chips. Shared by builtin, user-created and managed industry cards.
 */
const ExpertCardSummary = ({ expert, badge, lineage }: {
    expert: ExpertDefinition;
    badge: string;
    lineage?: { testId: string; text: string };
}) => {
    const tags = expertCardTagChips(expert);
    return <>
        <div className="utilities-expert-card__head">
            <div className="utilities-expert-card__icon" aria-hidden>{expert.icon || DEFAULT_EXPERT_ICON}</div>
            <div className="utilities-expert-card__heading">
                <div className="utilities-expert-card__title">{expert.name}</div>
                <div className="utilities-expert-card__meta">
                    {lineage ? (
                        <span className="utilities-expert-card__lineage" data-testid={lineage.testId}>{lineage.text}</span>
                    ) : (
                        <span className="utilities-expert-card__badge">{badge}</span>
                    )}
                    {expert.category ? <span className="utilities-expert-card__badge utilities-expert-card__badge--category" data-testid={`utilities-expert-category-badge-${expert.id}`}>{expert.category}</span> : null}
                </div>
            </div>
        </div>
        {expert.description ? <div className="utilities-expert-card__desc">{expert.description}</div> : null}
        {tags.visible.length ? (
            <div className="utilities-expert-card__tags">
                {tags.visible.map(tag => <span key={tag} className="utilities-expert-card__tag">{tag}</span>)}
                {tags.overflow > 0 ? <span className="utilities-expert-card__tag utilities-expert-card__tag--more">+{tags.overflow}</span> : null}
            </div>
        ) : null}
    </>;
};

/** Structured result of a tool launch attempt (VS Code configure & launch). */
type LaunchFeedback = {
    kind: 'success' | 'error';
    message: string;
    steps: string[];
    warnings: string[];
};

/** Leading icon for the launch-feedback panel. */
const LaunchFeedbackIcon = ({ kind }: { kind: LaunchFeedback['kind'] }) => (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        {kind === 'success' ? (
            <>
                <circle cx="12" cy="12" r="9" />
                <path d="m8.5 12.3 2.4 2.4 4.6-5.2" />
            </>
        ) : (
            <>
                <circle cx="12" cy="12" r="9" />
                <path d="M12 7.5v5.5M12 16.5h.01" />
            </>
        )}
    </svg>
);

/** Per-step check mark inside the launch-feedback step list. */
const LaunchFeedbackStepIcon = () => (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2.4} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="m5 12.5 4.5 4.5L19 7.5" />
    </svg>
);

/** Per-warning triangle inside the launch-feedback warning list. */
const LaunchFeedbackWarningIcon = () => (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.9} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M12 4 21 20H3z" />
        <path d="M12 10v4M12 17h.01" />
    </svg>
);

/** Structured launch result panel: title, step checklist, warnings, dismiss. */
const LaunchFeedbackPanel = ({
    feedback,
    dismissLabel,
    onDismiss,
}: {
    feedback: LaunchFeedback;
    dismissLabel: string;
    onDismiss: () => void;
}) => (
    <div
        className={`utilities-launch-feedback utilities-launch-feedback--${feedback.kind}`}
        role={feedback.kind === 'error' ? 'alert' : 'status'}
        data-testid="utilities-vscode-hint"
    >
        <span className="utilities-launch-feedback__icon" aria-hidden>
            <LaunchFeedbackIcon kind={feedback.kind} />
        </span>
        <div className="utilities-launch-feedback__body">
            <div className="utilities-launch-feedback__title">{feedback.message}</div>
            {feedback.steps.length > 0 ? (
                <ul className="utilities-launch-feedback__steps">
                    {feedback.steps.map((step) => (
                        <li key={step}><LaunchFeedbackStepIcon />{step}</li>
                    ))}
                </ul>
            ) : null}
            {feedback.warnings.length > 0 ? (
                <ul className="utilities-launch-feedback__warnings">
                    {feedback.warnings.map((warning) => (
                        <li key={warning}><LaunchFeedbackWarningIcon />{warning}</li>
                    ))}
                </ul>
            ) : null}
        </div>
        <button
            type="button"
            className="utilities-launch-feedback__dismiss"
            aria-label={dismissLabel}
            onClick={onDismiss}
        >
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18" /></svg>
        </button>
    </div>
);

/** Operator help panel: grouped IM command usage, shared by list and editor views. */
const SurveyHelpPanel = ({ title, groups }: { title: string; groups: SurveyOperatorHelpGroup[] }) => (
    <div id="survey-help-panel" className="utilities-help" data-testid="survey-help-panel">
        <h3>{title}</h3>
        <div className="utilities-help__groups">
            {groups.map((group) => (
                <section key={group.heading} className="utilities-help__group">
                    <h4>{group.heading}</h4>
                    <ul>
                        {group.lines.map((line) => (
                            <li key={line} className={line.startsWith('/') ? 'utilities-help__cmd' : undefined}>{line}</li>
                        ))}
                    </ul>
                </section>
            ))}
        </div>
    </div>
);

export type UtilitiesPageMode = 'combined' | 'tools' | 'experts';

export const UtilitiesPage = ({
    lang,
    active = true,
    mode = 'combined',
    onStartMeetingRecord,
    onOpenExpert,
    onOpenVirtualRepositoryTask,
}: {
    lang?: string;
    /** Controls which home surface is shown in the split left-rail entries. */
    mode?: UtilitiesPageMode;
    /** The workspace stays mounted for virtual-repository operations; pause unrelated refreshes while hidden. */
    active?: boolean;
    /** Open a new agent tab and send the meeting-recording command. */
    onStartMeetingRecord?: () => void | Promise<void>;
    /** Open an expert conversation tab in the AI assistant panel. */
    onOpenExpert?: (expert: ExpertDefinition) => void;
    onOpenVirtualRepositoryTask?: (launch: { project_path: CodingTaskLaunch['projectPath']; task_title: CodingTaskLaunch['taskTitle']; agent_mode: NonNullable<CodingTaskLaunch['agentMode']>; remote_host?: CodingTaskLaunch['remoteHost'] }) => void;
}) => {
    const isZh = !!lang?.startsWith('zh');
    const showToolSurface = mode !== 'experts';
    const showExpertSurface = mode !== 'tools';
    const disabledToolKeys = useHubToolPolicies(active && showToolSurface);
    const { showConfirm } = useDialog();
    const [view, setView] = useState<View>('home');
    useEffect(() => {
        if (view !== 'home' && isToolDisabledByPolicy(view, disabledToolKeys)) {
            setView('home');
        }
    }, [view, disabledToolKeys]);
    const [hubHost, setHubHost] = useState('');
    const [hubPort, setHubPort] = useState('22');
    const [hubUser, setHubUser] = useState('');
    const [hubPassword, setHubPassword] = useState('');
    const [hubEmail, setHubEmail] = useState('');
    const [hubBusy, setHubBusy] = useState(false);
    const [hubError, setHubError] = useState('');
    const [hubRows, setHubRows] = useState<HubDeployRow[]>([]);
    const [botName, setBotName] = useState('');
    const [botHost, setBotHost] = useState('');
    const [botPort, setBotPort] = useState('22');
    const [botUser, setBotUser] = useState('');
    const [botPassword, setBotPassword] = useState('');
    const [botAdminUser, setBotAdminUser] = useState('admin');
    const [botAdminPassword, setBotAdminPassword] = useState('');
    const [botAdminPasswordConfirm, setBotAdminPasswordConfirm] = useState('');
    const [botSudo, setBotSudo] = useState(false);
    // Which MaClawSrv this node serves. "auto" resolves on the machine: an
    // installed MaClawSrv is reused instead of putting a second one there.
    const [botSrvSource, setBotSrvSource] = useState<'auto' | 'existing' | 'install' | 'none'>('auto');
    const [botSrvProbe, setBotSrvProbe] = useState<{ installed: boolean; active: boolean; version: string; has_secret: boolean; node_id: string } | null>(null);
    const [botSrvProbeBusy, setBotSrvProbeBusy] = useState(false);
    const [botSrvProbeError, setBotSrvProbeError] = useState('');
    const [botHub, setBotHub] = useState('');
    const [botHubTouched, setBotHubTouched] = useState(false);
    const [botAccess, setBotAccess] = useState<'private' | 'public'>('private');
    const [botPublicURL, setBotPublicURL] = useState('');
    const [botCode, setBotCode] = useState('');
    const [botBusy, setBotBusy] = useState(false);
    const [botError, setBotError] = useState('');
    const [botRows, setBotRows] = useState<BotNodeRow[]>([]);
    // The node serves a srv unless the user says otherwise. "auto" resolves
    // on the machine: an installed MaClawSrv is reused.
    const botSrvEffective: 'existing' | 'install' | 'none' = botSrvSource === 'auto'
        ? (botSrvProbe && botSrvProbe.installed && botSrvProbe.has_secret ? 'existing' : 'none')
        : botSrvSource;
    const botWithSrv = botSrvEffective !== 'none';
    // "auto" may still end up on the installed srv, so the admin password
    // has to be strong enough for that case too.
    const botNeedsSrvAdmin = botSrvSource !== 'none';
    const [botRetry, setBotRetry] = useState<Record<string, { password: string; code: string; hub?: string; access?: 'private' | 'public'; publicUrl?: string; adminUser?: string; adminPassword?: string; adminPasswordConfirm?: string }>>({});
    const [botUpgradeOpenId, setBotUpgradeOpenId] = useState('');
    const [botUpgradePassword, setBotUpgradePassword] = useState('');
    const [botUpgradeError, setBotUpgradeError] = useState('');
    // Clear sensitive inline upgrade state whenever the user leaves the bot-node view.
    useEffect(() => {
        if (view !== 'bot-node') {
            setBotUpgradeOpenId('');
            setBotUpgradePassword('');
            setBotUpgradeError('');
        }
    }, [view]);
    // The tools and AI expert entries share the same lazy page instance. A
    // sub-page (for example, the survey editor) must never leak into the
    // other entry when the user switches the left rail button.
    useEffect(() => {
        setView('home');
        // The split entries intentionally share one mounted page instance.
        // Clear transient UI from the surface we are leaving so an ACP
        // status, VS Code prompt, or expert dialog cannot appear on the
        // other entry after a quick rail switch.
        setAcpStatusLine('');
        setAcpState(null);
        setVscodeFeedback(null);
        setVscodeInstallPrompt(null);
        setExpertDeleteTarget(null);
        setExpertResetTarget(null);
        setExpertEditor(null);
        setExpertMarketOpen(false);
        setExpertShareTarget(null);
        setExpertAboutTarget(null);
        setExpertSearch('');
        setExpertFilter('all');
        setError('');
        setBrowserExtGuide('');
        setBotUpgradeOpenId('');
        setBotUpgradePassword('');
        setBotUpgradeError('');
        expertsRequestRef.current += 1;
        expertMarketUploadsRequestRef.current += 1;
    }, [mode]);
    const [meetingStarting, setMeetingStarting] = useState(false);
    const [vscodeStarting, setVscodeStarting] = useState(false);
    const [vscodeExtStarting, setVscodeExtStarting] = useState(false);
    const [browserExtBusy, setBrowserExtBusy] = useState(false);
    const [browserExtRows, setBrowserExtRows] = useState<BrowserExtensionRow[]>([]);
    const [browserExtUnpacked, setBrowserExtUnpacked] = useState('');
    const [browserExtPathCopied, setBrowserExtPathCopied] = useState(false);
    const [browserExtGuide, setBrowserExtGuide] = useState('');
    const [browserExtError, setBrowserExtError] = useState('');
    const browserExtCopiedTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
    const browserExtCopyEpoch = useRef(0);
    const browserExtStateEpoch = useRef(0);
    const browserExtBusyRef = useRef(false);
    const [vscodeFeedback, setVscodeFeedback] = useState<LaunchFeedback | null>(null);
    const [vscodeInstallPrompt, setVscodeInstallPrompt] = useState<string | null>(null);
    const [acpStatusLine, setAcpStatusLine] = useState('');
    const [acpState, setAcpState] = useState<'running' | 'stopped' | 'disabled' | null>(null);
    const [surveys, setSurveys] = useState<SurveySummary[]>([]);
    const [error, setError] = useState('');
    const [hubOk, setHubOk] = useState<boolean | null>(null);
    const [selected, setSelected] = useState<SurveyDetail | null>(null);
    const [draftTitle, setDraftTitle] = useState('');
    const [draftDesc, setDraftDesc] = useState('');
    const [draftAnonymous, setDraftAnonymous] = useState(false);
    const [draftAllowUpdate, setDraftAllowUpdate] = useState(false);
    const [draftAllowP2P, setDraftAllowP2P] = useState(false);
    const [draftDeadlineLocal, setDraftDeadlineLocal] = useState('');
    const [draftTargetCount, setDraftTargetCount] = useState('');
    const [editQuestions, setEditQuestions] = useState<EditorQuestion[]>([
        createEmptyQuestion('single_choice', [], { title: tailText(lang ?? "", 'Satisfied?', '满意吗'), optA: tailText(lang ?? "", 'Yes', '是'), optB: tailText(lang ?? "", 'No', '否') }),
    ]);
    const [groups, setGroups] = useState<Array<{ group_id: string; name: string }>>([]);
    const [groupsLoading, setGroupsLoading] = useState(false);
    const [groupsError, setGroupsError] = useState('');
    const [groupQuery, setGroupQuery] = useState('');
    const [stats, setStats] = useState<any>(null);
    const [responses, setResponses] = useState<any[]>([]);
    const [busy, setBusy] = useState(false);
    const [statusFilter, setStatusFilter] = useState<'all' | 'draft' | 'published' | 'closed' | 'archived'>('all');
    const [listQuery, setListQuery] = useState('');
    const [listSort, setListSort] = useState<SurveyListSort>('updated_desc');
    const [exportHint, setExportHint] = useState('');
    const [copyHint, setCopyHint] = useState('');
    const [selectedIds, setSelectedIds] = useState<string[]>([]);
    const [optionFilter, setOptionFilter] = useState<{ qid: string; oid: string }>({ qid: '', oid: '' });
    const [groupFilter, setGroupFilter] = useState('');
    const [responseQuery, setResponseQuery] = useState('');
    const [textAnswerQuery, setTextAnswerQuery] = useState('');
    const [showHelp, setShowHelp] = useState(false);
    const [experts, setExperts] = useState<ExpertDefinition[]>([]);
	const [managedIndustryExperts, setManagedIndustryExperts] = useState<ExpertDefinition[]>([]);
    const [expertEditor, setExpertEditor] = useState<{ mode: 'new' } | { mode: 'edit'; expert: ExpertDefinition } | null>(null);
    const [expertDeleteTarget, setExpertDeleteTarget] = useState<ExpertDefinition | null>(null);
    const [expertResetTarget, setExpertResetTarget] = useState<ExpertDefinition | null>(null);
    const [expertActionBusy, setExpertActionBusy] = useState(false);
    const [expertPackageBusy, setExpertPackageBusy] = useState(false);
    const [expertMarketOpen, setExpertMarketOpen] = useState(false);
    const [expertMarketIntent, setExpertMarketIntent] = useState<'market' | 'library'>('market');
    const [expertShareTarget, setExpertShareTarget] = useState<ExpertDefinition | null>(null);
    const [expertAboutTarget, setExpertAboutTarget] = useState<ExpertDefinition | null>(null);
    // Library toolbar: local search + marketplace-style source filter chips.
    const [expertSearch, setExpertSearch] = useState('');
    const [expertFilter, setExpertFilter] = useState<'all' | 'system' | 'custom'>('all');
    // HubCenter's administrator-curated category taxonomy drives the topmost
    // chip row ('all' / each name / 'other' catch-all). An empty list keeps the
    // row hidden so the library looks unchanged before the admin configures
    // categories or while HubCenter is unreachable.
    const [expertCategoryNames, setExpertCategoryNames] = useState<string[]>([]);
    const [expertCategoryFilter, setExpertCategoryFilter] = useState('all');
    const [expertPage, setExpertPage] = useState(1);
    const [expertColumns, setExpertColumns] = useState(4);
    const expertGridRef = useRef<HTMLDivElement | null>(null);
    const [expertMarketUploads, setExpertMarketUploads] = useState<Record<string, { id: string; status: string; visibility: string }>>({});
    const meetingStartingRef = useRef(false);
    const vscodeStartingRef = useRef(false);
    const vscodeExtStartingRef = useRef(false);
    const expertPackageBusyRef = useRef(false);
    const mountedRef = useRef(true);
    const activeRef = useRef(active);
    const expertsRequestRef = useRef(0);
    // Protects only the list read already running when the install returned.
    // A later read is the installed set, including after uninstall.
    const pendingInstalledExpertRef = useRef<{ item: ExpertDefinition; stamp: number } | null>(null);
    const [revealInstalledExpertId, setRevealInstalledExpertId] = useState('');
    const expertMarketUploadsRequestRef = useRef(0);
    // A mutation response is newer than an account read that was already in
    // flight. Keep its state until the account endpoint confirms that same
    // state, so an old response can never revive Share or Unlist.
    const expertMarketUploadOverridesRef = useRef<Record<string, { id: string; status: string; visibility: string }>>({});
    // Private-share deletion removes the listing entirely rather than assigning
    // it a new status. Keep its local expert ID until a fresh account response
    // confirms the record is absent, so an older response cannot revive it.
    const deletedExpertMarketUploadsRef = useRef<Set<string>>(new Set());
    const surveyListRequestRef = useRef(0);
    const bindableGroupsRequestRef = useRef(0);
    const selectedIdRef = useRef<string | null>(null);
    const viewRef = useRef<View>(view);
    const busyRef = useRef(busy);
    const selectedStatusRef = useRef<string | undefined>(selected?.status);
    selectedIdRef.current = selected?.id || null;
    viewRef.current = view;
    busyRef.current = busy;
    selectedStatusRef.current = selected?.status;
    activeRef.current = active;

    useEffect(() => {
        if (active) return;
        // Invalidate in-flight background reads immediately. A request may finish
        // between the render that hides this page and its caller observing active.
        expertsRequestRef.current += 1;
        expertMarketUploadsRequestRef.current += 1;
        surveyListRequestRef.current += 1;
        bindableGroupsRequestRef.current += 1;
    }, [active]);

    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            browserExtCopyEpoch.current += 1;
            if (browserExtCopiedTimer.current) clearTimeout(browserExtCopiedTimer.current);
        };
    }, []);

    // Mode B / VS Code ACP readiness line on home.
    useEffect(() => {
        if (!active || view !== 'home' || !showToolSurface) return;
        let cancelled = false;
        (async () => {
            try {
                const mod = await getApp();
                const st = mod?.GetACPHostStatus ? await mod.GetACPHostStatus() : null;
                if (cancelled || !mountedRef.current || !st) return;
                const running = !!st.running;
                const enabled = st.enabled !== false;
                const addr = st.address || (st.host && st.port ? `${st.host}:${st.port}` : '');
                if (!enabled) {
                    setAcpState('disabled');
                    setAcpStatusLine(tailText(lang ?? "", 'ACP Mode B: disabled', 'ACP Mode B：已关闭'));
                } else if (running) {
                    setAcpState('running');
                    setAcpStatusLine(tailText(lang ?? "", `ACP Mode B: running ${addr} (GUI AI assistant = programming agent)`, `ACP Mode B：运行中 ${addr}（GUI AI 助手 = 编程 agent）`));
                } else {
                    setAcpState('stopped');
                    setAcpStatusLine(tailText(lang ?? "", 'ACP Mode B: not running (starts with GUI, or use Launch VS Code)', 'ACP Mode B：未运行（打开 GUI 后自动启动，或点「启动 VS Code」）'));
                }
            } catch {
                // ignore
            }
        })();
        return () => { cancelled = true; };
    }, [active, lang, view, showToolSurface]);

    // AI experts: load the card list whenever the home view is shown.
    const loadExperts = useCallback(async () => {
        const requestID = ++expertsRequestRef.current;
        try {
            const mod = await getApp();
            if (!mod?.ListExperts) return;
            const raw = await mod.ListExperts();
            if (!mountedRef.current || !activeRef.current || requestID !== expertsRequestRef.current) return;
            const parsed = parseExpertListJSON(raw);
            const overlaid = overlayInstalledItems(parsed, pendingInstalledExpertRef.current ? [pendingInstalledExpertRef.current] : [], requestID);
            pendingInstalledExpertRef.current = overlaid.pending[0] ?? null;
			setExperts(overlaid.list);
			// Best-effort taxonomy fetch alongside the card list. A failure
			// keeps the last-good chips on screen: a transient HubCenter error
			// must not make the category row flicker away mid-session.
			if (mod?.ListExpertMarketCategories) {
				try {
					const names = await mod.ListExpertMarketCategories();
					// Same staleness guard as the card list: a superseded request
					// must not overwrite a newer load's taxonomy.
					if (!mountedRef.current || !activeRef.current || requestID !== expertsRequestRef.current) return;
					const list = Array.isArray(names) ? names.map(String).map(name => name.trim()).filter(Boolean) : [];
					setExpertCategoryNames(current => current.join('\u0000') === list.join('\u0000') ? current : list);
				} catch {
					// Keep the last-good taxonomy.
				}
			}
			if (mod?.ListManagedIndustryExperts) {
				const managedRaw = await mod.ListManagedIndustryExperts();
				if (!mountedRef.current || !activeRef.current || requestID !== expertsRequestRef.current) return;
				const parsed = JSON.parse(managedRaw || '[]');
				const items: ExpertDefinition[] = Array.isArray(parsed) ? parsed.map((item: any) => ({
					id: String(item?.installed && item?.local_expert_id || `industry-${String(item?.asset_id || '')}`),
					name: String(item?.name || ''), description: String(item?.description || ''), icon: String(item?.icon || ''),
					system_prompt: '', tools: [], skills: [], builtin: false, created_at: '', updated_at: '',
					managed_industry: true, industry_asset_id: String(item?.asset_id || ''), industry_listing_id: String(item?.listing_id || ''),
					industry_version: String(item?.version || ''), industry_names: Array.isArray(item?.industry_names) ? item.industry_names.map(String) : [],
					industry_price: Number(item?.price || 0), industry_installed: !!item?.installed,
					industry_auto_installing: !!item?.auto_installing, industry_auto_install_failed: !!item?.auto_install_failed,
					industry_purchase_required: !!item?.purchase_required,
				})).filter(item => !!item.industry_asset_id && !!item.name) : [];
				setManagedIndustryExperts(items);
			}
        } catch {
            // Keep the experts already on screen, including a card just inserted
            // from an install result. A failed reload must not clear that list.
        }
    }, []);

    const adoptInstalledExpert = useCallback((raw: unknown) => {
        const expert = expertDefinitionFromInstallResult(raw);
        if (!expert) return;
        pendingInstalledExpertRef.current = { item: expert, stamp: expertsRequestRef.current };
        const query = expertSearch.trim().toLowerCase();
        const matchesQuery = !query
            || expert.name.toLowerCase().includes(query)
            || expert.description.toLowerCase().includes(query)
            || expert.skills.some(label => label.toLowerCase().includes(query))
            || expert.tools.some(label => label.toLowerCase().includes(query));
        // Only drop a search or source filter that would hide this card.
        if (!matchesQuery) setExpertSearch('');
        if (expertFilter === 'system') setExpertFilter('all');
        // A categorized install must not stay hidden behind its own category
        // chip, and an uncategorized one must not hide behind 其它.
        if (expertCategoryFilter !== 'all' && expertCategoryFor(expert, expertCategoryNames) !== expertCategoryFilter) {
            setExpertCategoryFilter('all');
        }
        setExperts(current => withInstalledExpert(current, expert));
        setRevealInstalledExpertId(expert.id);
    }, [expertFilter, expertSearch, expertCategoryFilter, expertCategoryNames]);

	const handlePurchaseAndInstallManagedIndustryExpert = useCallback(async (expert: ExpertDefinition) => {
		if (!expert.industry_asset_id || !expert.industry_listing_id || expertActionBusy) return;
		setExpertActionBusy(true);
		try {
			const mod = await getApp();
			if (!mod?.PurchaseAndInstallManagedIndustryExpert) throw new Error(tailText(lang ?? "", 'This build cannot purchase industry experts', '当前版本不支持购买行业专家'));
			await mod.PurchaseAndInstallManagedIndustryExpert(expert.industry_asset_id, expert.industry_listing_id);
			await loadExperts();
		} catch (e: any) { if (mountedRef.current) setError(String(e?.message || e)); }
		finally { if (mountedRef.current) setExpertActionBusy(false); }
	}, [expertActionBusy, lang, loadExperts]);

    useEffect(() => {
        if (!active || view !== 'home' || !showExpertSurface) return;
        void loadExperts();
    }, [active, view, loadExperts, showExpertSurface]);

    // Market install/uninstall and local save/delete emit this after the store
    // write. Reload while this page is showing so the card list does not stay
    // on the snapshot from when the page was opened.
    useEffect(() => {
        if (!active || view !== 'home' || !showExpertSurface) return;
        const off = EventsOn(EVENT_EXPERTS_CHANGED, () => { void loadExperts(); });
        return () => { if (typeof off === 'function') off(); };
    }, [active, view, loadExperts, showExpertSurface]);

	// Installation is started by the backend so the initial directory load is
	// non-blocking. Poll briefly while an automatic install is in progress and
	// replace the placeholder with its usable read-only card as soon as it lands.
	useEffect(() => {
		if (!active || view !== 'home' || !showExpertSurface || !managedIndustryExperts.some(expert => expert.industry_auto_installing)) return;
		const timer = window.setTimeout(() => { void loadExperts(); }, 1200);
		return () => window.clearTimeout(timer);
	}, [active, view, managedIndustryExperts, loadExperts, showExpertSurface]);

    /** id → name lookup for the "优化自" lineage line on expert cards. */
    const expertNameById = useMemo(() => {
        const map = new Map<string, string>();
        for (const expert of experts) map.set(expert.id, expert.name);
        return map;
    }, [experts]);

    // Library toolbar filtering: search across name/description/industry names,
    // split by source (system defaults vs user-created) and narrow by the
    // HubCenter category chips. Managed industry entries count as system,
    // matching the read-only badge on their cards.
    const visibleExperts = useMemo(() => {
        const query = expertSearch.trim().toLowerCase();
        const matchesQuery = (expert: ExpertDefinition) => !query
            || expert.name.toLowerCase().includes(query)
            || expert.description.toLowerCase().includes(query)
            || (expert.industry_names || []).some(name => String(name).toLowerCase().includes(query))
            || (expert.skills || []).some(label => String(label).toLowerCase().includes(query))
            || (expert.tools || []).some(label => String(label).toLowerCase().includes(query));
        const matchesFilter = (expert: ExpertDefinition) => expertFilter === 'all'
            || (expertFilter === 'system'
                ? !!expert.builtin || !!expert.managed_industry
                : !expert.builtin && !expert.managed_industry);
        const matchesCategory = (expert: ExpertDefinition) => expertCategoryFilter === 'all'
            || expertCategoryFor(expert, expertCategoryNames) === expertCategoryFilter;
        const keep = (expert: ExpertDefinition) => matchesQuery(expert) && matchesFilter(expert) && matchesCategory(expert);
        return {
            industry: managedIndustryExperts.filter(keep),
            // Everything not managed by HubCenter industry: builtin + user-created.
            local: experts.filter(keep),
        };
    }, [experts, managedIndustryExperts, expertSearch, expertFilter, expertCategoryFilter, expertCategoryNames]);
    // Empty-state hint only when a filter/search actively hid everything;
    // a genuinely empty library still shows the new/import entry cards.
    const expertLibraryEmpty = visibleExperts.industry.length === 0
        && visibleExperts.local.length === 0
        && (expertSearch.trim() !== '' || expertFilter !== 'all' || expertCategoryFilter !== 'all');
    // An administrator removing the selected category must not strand the
    // library on a chip that no longer exists.
    useEffect(() => {
        if (expertCategoryFilter !== 'all' && expertCategoryFilter !== EXPERT_CATEGORY_OTHER && !expertCategoryNames.includes(expertCategoryFilter)) {
            setExpertCategoryFilter('all');
        }
    }, [expertCategoryNames, expertCategoryFilter]);
    // Four rows per page. Column count follows the same auto-fill grid, so a
    // narrower window pages fewer cards instead of showing more than four rows.
    const expertPageSize = Math.max(1, expertColumns) * 4;
    const expertLibraryCount = visibleExperts.industry.length + visibleExperts.local.length;
    const expertPageCount = Math.max(1, Math.ceil(expertLibraryCount / expertPageSize));
    const revealIndex = revealInstalledExpertId
        ? [...visibleExperts.industry, ...visibleExperts.local].findIndex(expert => expert.id === revealInstalledExpertId)
        : -1;
    const revealPage = revealIndex >= 0 ? Math.min(expertPageCount, expertPageForIndex(revealIndex, expertPageSize)) : 0;
    const expertPageIndex = revealPage || Math.min(expertPage, expertPageCount);
    const expertPageStart = (expertPageIndex - 1) * expertPageSize;
    // Column count follows the window. Keep the expert at the top of the
    // current page in view, instead of staying on the same page number and
    // jumping to a different slice.
    const expertPageAnchorRef = useRef(0);
    const [trackedExpertPageSize, setTrackedExpertPageSize] = useState(expertPageSize);
    const [trackedExpertQuery, setTrackedExpertQuery] = useState({ search: expertSearch, filter: expertFilter, category: expertCategoryFilter });
    const expertQueryChanged = trackedExpertQuery.search !== expertSearch || trackedExpertQuery.filter !== expertFilter || trackedExpertQuery.category !== expertCategoryFilter;
    if (trackedExpertPageSize !== expertPageSize || expertQueryChanged) {
        if (trackedExpertPageSize !== expertPageSize) {
            setTrackedExpertPageSize(expertPageSize);
            if (!expertQueryChanged) {
                const nextPage = Math.min(expertPageCount, Math.max(1, Math.floor(expertPageAnchorRef.current / Math.max(1, expertPageSize)) + 1));
                const start = (nextPage - 1) * expertPageSize;
                const stored = expertPageAnchorRef.current;
                expertPageAnchorRef.current = stored >= start && stored < start + expertPageSize ? stored : start;
                setExpertPage(nextPage);
            }
        }
        if (expertQueryChanged) {
            setTrackedExpertQuery({ search: expertSearch, filter: expertFilter, category: expertCategoryFilter });
            // A just-installed card chooses its own page below. Resetting to
            // page 1 here would hide it again.
            if (!revealPage) {
                expertPageAnchorRef.current = 0;
                setExpertPage(1);
            }
        }
    } else {
        const stored = expertPageAnchorRef.current;
        expertPageAnchorRef.current = stored >= expertPageStart && stored < expertPageStart + expertPageSize ? stored : expertPageStart;
    }
    if (revealPage) {
        expertPageAnchorRef.current = revealIndex;
        if (expertPage !== revealPage) setExpertPage(revealPage);
        setRevealInstalledExpertId('');
    }
    const pageIndustry = visibleExperts.industry.slice(expertPageStart, expertPageStart + expertPageSize);
    const pageLocalSkip = Math.max(0, expertPageStart - visibleExperts.industry.length);
    const pageLocal = visibleExperts.local.slice(pageLocalSkip, pageLocalSkip + expertPageSize - pageIndustry.length);
    const expertEntriesInGrid = expertPageSize - pageIndustry.length - pageLocal.length >= 2;

    const loadExpertMarketUploads = useCallback(async () => {
        const requestID = ++expertMarketUploadsRequestRef.current;
        try {
            const mod = await getApp();
            if (!mod?.GetExpertMarketAccount) return;
            const account = await mod.GetExpertMarketAccount();
            const next: Record<string, { id: string; status: string; visibility: string }> = {};
            for (const upload of Array.isArray(account?.uploads) ? account.uploads : []) {
                const localID = String(upload?.local_expert_id || '').trim();
                const listingID = String(upload?.id || '').trim();
                const status = String(upload?.status || '').trim();
                const visibility = String(upload?.visibility || (status === 'private' ? 'private' : status === 'shared' ? 'users' : 'public')).trim();
                // Keep unlisted submissions in the card state. Otherwise the
                // card would offer Share again and allow a duplicate listing.
                if (localID && listingID) next[localID] = { id: listingID, status, visibility };
            }
            if (mountedRef.current && activeRef.current && requestID === expertMarketUploadsRequestRef.current) {
                const overrides = expertMarketUploadOverridesRef.current;
                for (const [localID, override] of Object.entries(overrides)) {
                    // Once the authoritative account response catches up, it
                    // owns subsequent changes (for example, review approval).
                    if (next[localID]?.id === override.id && next[localID]?.status === override.status && next[localID]?.visibility === override.visibility) {
                        delete overrides[localID];
                    } else {
                        next[localID] = override;
                    }
                }
                for (const localID of deletedExpertMarketUploadsRef.current) {
                    if (next[localID]) {
                        delete next[localID];
                    } else {
                        deletedExpertMarketUploadsRef.current.delete(localID);
                    }
                }
                setExpertMarketUploads(next);
            }
        } catch {
            // Market availability must not block the local expert library.
        }
    }, []);

    useEffect(() => {
        if (!active || view !== 'home' || !showExpertSurface) return;
        void loadExpertMarketUploads();
    }, [active, view, loadExpertMarketUploads, showExpertSurface]);

    useEffect(() => { setExpertPage(page => Math.min(page, expertPageCount)); }, [expertPageCount]);
    useEffect(() => {
        const node = expertGridRef.current;
        if (!node) return;
        let narrow: MediaQueryList | null = null;
        const measure = () => {
            let columns = 4;
            try {
                if (narrow?.matches) {
                    columns = 1;
                } else {
                    const width = node.clientWidth;
                    if (width < 32) return;
                    const minTrack = Math.min(236, width);
                    columns = Math.max(1, Math.floor((width + 14) / (minTrack + 14)));
                }
            } catch {
                columns = 4;
            }
            setExpertColumns(current => current === columns ? current : columns);
        };
        try {
            if (typeof window.matchMedia === 'function') narrow = window.matchMedia('(max-width: 560px)');
        } catch {
            narrow = null;
        }
        measure();
        narrow?.addEventListener?.('change', measure);
        if (typeof ResizeObserver === 'undefined') {
            return () => narrow?.removeEventListener?.('change', measure);
        }
        const observer = new ResizeObserver(measure);
        observer.observe(node);
        return () => {
            narrow?.removeEventListener?.('change', measure);
            observer.disconnect();
        };
    }, [active, showExpertSurface, view]);

    const revealExpertGrid = () => {
        const grid = expertGridRef.current;
        const page = grid?.closest('.utilities-page');
        if (!grid || !(page instanceof HTMLElement) || typeof page.scrollTo !== 'function') return;
        const top = grid.getBoundingClientRect().top - page.getBoundingClientRect().top + page.scrollTop;
        page.scrollTo({ top: Math.max(0, top - 8) });
    };

    const handleWithdrawExpertMarketListing = useCallback(async (expert: ExpertDefinition) => {
        const listing = expertMarketUploads[expert.id];
        if (!listing || expertPackageBusyRef.current) return;
        const confirmed = await showConfirm(
            tailText(lang ?? "", 'New users will no longer be able to get this expert. Existing buyers retain downloads.', '下架后不再接受新用户获取，已购用户仍可下载。'),
            tailText(lang ?? "", 'Unlist expert', '下架专家'),
            { confirmText: tailText(lang ?? "", 'Unlist', '下架'), cancelText: tailText(lang ?? "", 'Cancel', '取消') },
        );
        if (!confirmed) return;
        expertPackageBusyRef.current = true;
        setExpertPackageBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.WithdrawExpertMarketListing) throw new Error(tailText(lang ?? "", 'Unlisting experts is not supported by this build', '当前版本不支持下架专家'));
            await mod.WithdrawExpertMarketListing(listing.id);
            // The mutation succeeded, so do not leave a second actionable
            // Unlist button behind while the best-effort account reload is
            // offline or still reading an older response.
            const unlisted = { id: listing.id, status: 'unlisted', visibility: 'public' };
            expertMarketUploadOverridesRef.current[expert.id] = unlisted;
            setExpertMarketUploads(current => ({ ...current, [expert.id]: unlisted }));
            await loadExpertMarketUploads();
        } catch (e: any) {
            if (mountedRef.current) setError(String(e?.message || e));
        } finally {
            expertPackageBusyRef.current = false;
            if (mountedRef.current) setExpertPackageBusy(false);
        }
    }, [expertMarketUploads, lang, loadExpertMarketUploads, showConfirm]);

    const handleDeletePrivateExpertMarketListing = useCallback(async (expert: ExpertDefinition) => {
        const listing = expertMarketUploads[expert.id];
        const sharedWithUsers = listing?.status === 'shared' || listing?.visibility === 'users';
        if (!listing || expertPackageBusyRef.current || (!sharedWithUsers && listing.status !== 'private')) return;
        const confirmed = await showConfirm(
            sharedWithUsers
                ? tailText(lang ?? "", 'This cannot be undone. The selected users will no longer be able to install this expert.', '删除后无法恢复。指定用户将不能再安装这个专家。')
                : tailText(lang ?? "", 'This cannot be undone. The private share will be permanently removed from your market submissions.', '删除后无法恢复。该私有分享会从你的市场提交中永久移除。'),
            sharedWithUsers
                ? tailText(lang ?? "", 'Delete share', '删除指定分享')
                : tailText(lang ?? "", 'Delete private share', '删除私有分享'),
            { confirmText: tailText(lang ?? "", 'Delete permanently', '永久删除'), cancelText: tailText(lang ?? "", 'Cancel', '取消'), confirmVariant: 'danger' },
        );
        if (!confirmed) return;
        expertPackageBusyRef.current = true;
        setExpertPackageBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.DeletePrivateExpertMarketListing) throw new Error(sharedWithUsers
                ? tailText(lang ?? "", 'Deleting selected-user shares is not supported by this build', '当前版本不支持删除指定分享')
                : tailText(lang ?? "", 'Deleting private shares is not supported by this build', '当前版本不支持删除私有分享'));
            await mod.DeletePrivateExpertMarketListing(listing.id);
            // Remove both the local state and any mutation override. The next
            // account refresh may be stale, so keep a deletion sentinel until
            // it no longer contains this listing.
            deletedExpertMarketUploadsRef.current.add(expert.id);
            setExpertMarketUploads(current => {
                const { [expert.id]: _removed, ...remaining } = current;
                return remaining;
            });
            await loadExpertMarketUploads();
        } catch (e: any) {
            if (mountedRef.current) setError(String(e?.message || e));
        } finally {
            expertPackageBusyRef.current = false;
            if (mountedRef.current) setExpertPackageBusy(false);
        }
    }, [expertMarketUploads, lang, loadExpertMarketUploads, showConfirm]);

    const handleDeleteExpert = useCallback(async () => {
        const target = expertDeleteTarget;
        if (!target || expertActionBusy) return;
        setExpertActionBusy(true);
        try {
            const mod = await getApp();
            if (!mod?.DeleteExpert) throw new Error(tailText(lang ?? "", 'Deleting experts is not supported by this build', '当前版本不支持删除专家'));
            await mod.DeleteExpert(target.id);
            delete expertMarketUploadOverridesRef.current[target.id];
            deletedExpertMarketUploadsRef.current.delete(target.id);
            setExpertMarketUploads(current => {
                const { [target.id]: _removed, ...remaining } = current;
                return remaining;
            });
            setExpertDeleteTarget(null);
            window.dispatchEvent(new CustomEvent('maclaw:expert-deleted', { detail: { expertId: target.id } }));
            await loadExperts();
        } catch (e: any) {
            if (mountedRef.current) setError(String(e?.message || e));
        } finally {
            if (mountedRef.current) setExpertActionBusy(false);
        }
    }, [expertDeleteTarget, expertActionBusy, loadExperts, lang]);

    const handleResetBuiltinExpert = useCallback(async () => {
        const target = expertResetTarget;
        if (!target || expertActionBusy) return;
        setExpertActionBusy(true);
        try {
            const mod = await getApp();
            if (!mod?.ResetBuiltinExpert) throw new Error(tailText(lang ?? "", 'Resetting builtin experts is not supported by this build', '当前版本不支持恢复默认专家'));
            await mod.ResetBuiltinExpert(target.id);
            setExpertResetTarget(null);
            // The override is gone — close any open tab so it reopens with defaults.
            window.dispatchEvent(new CustomEvent('maclaw:expert-deleted', { detail: { expertId: target.id } }));
            await loadExperts();
        } catch (e: any) {
            if (mountedRef.current) setError(String(e?.message || e));
        } finally {
            if (mountedRef.current) setExpertActionBusy(false);
        }
    }, [expertResetTarget, expertActionBusy, loadExperts, lang]);

    const handleExportExpertPackage = useCallback(async (expert: ExpertDefinition) => {
        if (expertPackageBusyRef.current || expert.builtin) return;
        expertPackageBusyRef.current = true;
        setExpertPackageBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.ExportExpertPackage) throw new Error(tailText(lang ?? "", 'Exporting experts is not supported by this build', '当前版本不支持导出专家'));
            const savedPath = await mod.ExportExpertPackage(expert.id);
            if (savedPath && mountedRef.current) {
                setCopyHint(tailText(lang ?? "", `Exported “${expert.name}”`, `已导出「${expert.name}」`));
                setTimeout(() => setCopyHint(''), 2500);
            }
        } catch (e: any) {
            if (mountedRef.current) setError(String(e?.message || e));
        } finally {
            expertPackageBusyRef.current = false;
            if (mountedRef.current) setExpertPackageBusy(false);
        }
    }, [lang]);

    const handleImportExpertPackage = useCallback(async () => {
        if (expertPackageBusyRef.current) return;
        expertPackageBusyRef.current = true;
        setExpertPackageBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.ImportExpertPackage) throw new Error(tailText(lang ?? "", 'Importing experts is not supported by this build', '当前版本不支持导入专家'));
            const result = await mod.ImportExpertPackage();
            if (!result || !mountedRef.current) return;
            await loadExperts();
            const installed = Array.isArray(result.installed_skills) ? result.installed_skills.length : 0;
            const skipped = Array.isArray(result.skipped_skills) ? result.skipped_skills.length : 0;
            const expertName = String(result.expert?.name || '');
            if (result.already_imported) {
                setCopyHint(tailText(lang ?? "", `“${expertName}” is already imported`, `“${expertName}” 已导入，无需重复创建`));
                setTimeout(() => setCopyHint(''), 3500);
                return;
            }
            const skillNote = installed || skipped
                ? (tailText(lang ?? "", ` (${installed} skill(s) imported, ${skipped} already installed)`, `（已导入 ${installed} 个技能，跳过 ${skipped} 个已有技能）`))
                : '';
            setCopyHint(tailText(lang ?? "", `Imported “${expertName}”${skillNote}`, `已导入「${expertName}」${skillNote}`));
            setTimeout(() => setCopyHint(''), 3500);
        } catch (e: any) {
            if (mountedRef.current) setError(String(e?.message || e));
        } finally {
            expertPackageBusyRef.current = false;
            if (mountedRef.current) {
                setExpertPackageBusy(false);
            }
        }
    }, [lang, loadExperts]);

    const copyText = async (text: string, okMsg: string) => {
        const value = (text || '').trim();
        if (!value) return;
        try {
            if (navigator.clipboard?.writeText) {
                await navigator.clipboard.writeText(value);
            } else {
                const ta = document.createElement('textarea');
                ta.value = value;
                document.body.appendChild(ta);
                ta.select();
                document.execCommand('copy');
                document.body.removeChild(ta);
            }
            setCopyHint(okMsg);
            setTimeout(() => setCopyHint(''), 2000);
        } catch {
            setCopyHint(tailText(lang ?? "", 'Copy failed', '复制失败'));
        }
    };

    const filteredSurveys = useMemo(
        () => sortSurveys(filterSurveysByQuery(surveys, listQuery), listSort),
        [surveys, listQuery, listSort],
    );

    const archivableSelected = useMemo(
        () => selectArchivableIds(filteredSurveys, selectedIds),
        [filteredSurveys, selectedIds],
    );

    const deletableSelected = useMemo(
        () => selectDeletableIds(filteredSurveys, selectedIds),
        [filteredSurveys, selectedIds],
    );

    const choiceFilterOptions = useMemo(() => {
        const qs = selected?.questions || [];
        const out: Array<{ qid: string; qtitle: string; oid: string; olabel: string }> = [];
        for (const q of qs) {
            if (q.type !== 'single_choice' && q.type !== 'multi_choice') continue;
            for (const o of q.options || []) {
                out.push({ qid: q.id, qtitle: q.title, oid: o.id, olabel: o.label });
            }
        }
        return out;
    }, [selected]);

    const qMetaForFilter = useMemo(
        () =>
            (selected?.questions || []).map((q) => ({
                id: q.id,
                type: q.type,
                title: q.title,
                options: q.options,
            })),
        [selected],
    );

    const filteredResponses = useMemo(() => {
        let list = filterResponsesByGroup(responses, groupFilter);
        list = filterResponsesByOption(list, optionFilter.qid, optionFilter.oid);
        list = filterResponsesByQuery(list, qMetaForFilter, responseQuery);
        return list;
    }, [responses, groupFilter, optionFilter, responseQuery, qMetaForFilter]);

    const groupScopedResponses = useMemo(
        () => filterResponsesByGroup(responses, groupFilter),
        [responses, groupFilter],
    );

    const publishChecks = useMemo(() => {
        if (!selected || selected.status !== 'draft') return [];
        // Prefer live editor questions when drafting; bindings from selected
        const qs = editQuestions.map((q) => ({
            title: q.title,
            type: q.type,
            options: (q.options || []).map((o) => ({ label: o.label })),
        }));
        let deadlineISO: string | undefined;
        try {
            deadlineISO = draftDeadlineLocal
                ? deadlineLocalToRFC3339(draftDeadlineLocal)
                : selected.settings?.deadline;
        } catch {
            deadlineISO = selected.settings?.deadline;
        }
        return buildPublishChecklist(
            {
                status: selected.status,
                questions: qs,
                bindings: selected.bindings || [],
                deadline: deadlineISO,
            },
            {
                draft: tailText(lang ?? "", 'Status is draft', '状态为草稿'),
                hasQuestions: tailText(lang ?? "", 'At least one valid question', '至少一道有效题目'),
                choiceOptions: tailText(lang ?? "", 'Choice questions have ≥2 options', '选择题 ≥2 个选项'),
                hasBindings: tailText(lang ?? "", 'At least one Lansenger group bound', '至少绑定 1 个蓝信群'),
                deadlineOk: tailText(lang ?? "", 'Deadline not already past', '截止时间未过期'),
            },
        );
    }, [selected, editQuestions, draftDeadlineLocal, lang]);

    const canPublishNow = publishChecklistReady(publishChecks);

    const boundGroupIDs = useMemo(
        () => new Set((selected?.bindings || []).map((binding) => binding.group_id)),
        [selected],
    );

    const availableGroups = useMemo(() => {
        const query = groupQuery.trim().toLocaleLowerCase();
        return groups.filter((group) => {
            if (boundGroupIDs.has(group.group_id)) return false;
            return !query || `${group.name} ${group.group_id}`.toLocaleLowerCase().includes(query);
        });
    }, [groups, boundGroupIDs, groupQuery]);

    const toggleSelect = (id: string) => {
        setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
    };

    const toggleSelectAllVisible = () => {
        const ids = filteredSurveys.map((s) => s.id);
        const allOn = ids.length > 0 && ids.every((id) => selectedIds.includes(id));
        setSelectedIds(allOn ? selectedIds.filter((id) => !ids.includes(id)) : Array.from(new Set([...selectedIds, ...ids])));
    };

    const batchArchive = async () => {
        const ids = archivableSelected;
        if (ids.length === 0) {
            setError(tailText(lang ?? "", 'Select draft or closed surveys', '请勾选草稿或已关闭的问卷'));
            return;
        }
        if (!await showConfirm(tailText(lang ?? "", `Archive ${ids.length} survey(s)?`, `确认归档 ${ids.length} 个问卷？`), tailText(lang ?? "", 'Archive surveys', '归档问卷'), { confirmText: tailText(lang ?? "", 'Archive', '归档'), cancelText: tailText(lang ?? "", 'Cancel', '取消') })) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.ArchiveSurvey) throw new Error(t.hubOffline);
            const results = await Promise.allSettled(ids.map((id: string) => mod.ArchiveSurvey(id)));
            const failures = results
                .map((r, i) => (r.status === 'rejected' ? `${ids[i]}: ${String((r as PromiseRejectedResult).reason?.message || (r as PromiseRejectedResult).reason)}` : ''))
                .filter(Boolean);
            setSelectedIds([]);
            await loadList();
            if (failures.length) {
                setError((tailText(lang ?? "", 'Some failed: ', '部分归档失败：')) + failures.join('; '));
            } else {
                setCopyHint(tailText(lang ?? "", `Archived ${ids.length}`, `已归档 ${ids.length} 个`));
                setTimeout(() => setCopyHint(''), 2500);
            }
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const batchDelete = async () => {
        const ids = deletableSelected;
        if (ids.length === 0) {
            setError(tailText(lang ?? "", 'Select draft or archived surveys', '请勾选草稿或已归档的问卷'));
            return;
        }
        if (!await showConfirm(tailText(lang ?? "", `Permanently delete ${ids.length} survey(s)?`, `确认永久删除 ${ids.length} 个问卷？不可恢复。`), tailText(lang ?? "", 'Permanently delete surveys', '永久删除问卷'), { confirmText: tailText(lang ?? "", 'Delete', '永久删除'), cancelText: tailText(lang ?? "", 'Cancel', '取消'), confirmVariant: 'danger' })) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.DeleteSurvey) throw new Error(t.hubOffline);
            const results = await Promise.allSettled(ids.map((id: string) => mod.DeleteSurvey(id)));
            const failures = results
                .map((r, i) => (r.status === 'rejected' ? `${ids[i]}: ${String((r as PromiseRejectedResult).reason?.message || (r as PromiseRejectedResult).reason)}` : ''))
                .filter(Boolean);
            setSelectedIds([]);
            if (selected?.id && ids.includes(selected.id)) {
                setSelected(null);
            }
            await loadList();
            if (failures.length) {
                setError((tailText(lang ?? "", 'Some failed: ', '部分删除失败：')) + failures.join('; '));
            } else {
                setCopyHint(tailText(lang ?? "", `Deleted ${ids.length}`, `已删除 ${ids.length} 个`));
                setTimeout(() => setCopyHint(''), 2500);
            }
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const t = useMemo(() => ({
        // No `title` entry: the top header owns the page name on every mode of
        // this landing surface (MaClaw 工具 / AI 专家 / 专业功能).
        subtitle: mode === 'tools'
            ? (tailText(lang ?? "", 'Lightweight tools for IM groups and daily work (surveys, meeting notes, VS Code, …)', '面向群场景与日常办公的轻量工具（问卷、会议记录、VS Code 等）'))
            : mode === 'experts'
                ? (lang === 'zh-Hant' ? '點擊卡片與專家對話；也可以建立自己的專家' : tailText(lang ?? "", 'Click a card to chat with an expert, or create your own', '点击卡片与专家对话；也可以创建自己的专家'))
                : (tailText(lang ?? "", 'Lightweight tools for IM groups and daily work (surveys, meeting notes, VS Code, …)', '面向群场景与日常办公的轻量工具（问卷、会议记录、VS Code 等）')),
        surveyCard: tailText(lang ?? "", 'Surveys', '调查问卷'),
        surveyDesc: tailText(lang ?? "", 'Create surveys, bind Lansenger groups, view results, export Excel', '创建问卷、绑定蓝信群、查看结果并导出 Excel'),
        meetingCard: meetingRecordBaseTitle(lang),
        meetingDesc: meetingRecordCardDesc(lang),
        vscodeCard: tailText(lang ?? "", 'Launch VS Code', '启动 VS Code'),
        vscodeDesc: tailText(lang ?? "", 'Enable Gateway, configure ACP Bridge, use MaClaw GUI from VS Code', '自动开启 Gateway、配置 ACP Bridge，在 VS Code 中调用 MaClaw GUI 能力'),
        vscodeExtCard: tailText(lang ?? "", 'Launch VS Code (Extension)', '启动 VS Code（扩展）'),
        vscodeExtDesc: tailText(lang ?? "", 'Install the first-party MaClaw extension — chat stays in the bottom panel, never hides the Explorer', '安装 MaClaw 一方扩展，聊天固定在 VS Code 底部面板，不遮挡文件管理器'),
        virtualRepositoryCard: tailText(lang ?? "", 'Virtual Repository', '虚拟仓库'),
        githubRepoMaintCard: tailText(lang ?? "", 'GitHub repository maintenance', 'GitHub 仓库自动维护', 'GitHub 倉庫自動維護'),
        githubRepoMaintDesc: tailText(lang ?? "", 'Start a coding task in a local checkout when GitHub reports an issue, pull request, push, or failed check', '仓库出现议题、拉取请求、推送或检查失败时，在本地检出里自动开工', '倉庫出現議題、拉取請求、推送或檢查失敗時，在本機檢出裡自動開工'),
        githubRepoMaintOpen: tailText(lang ?? "", 'Open', '进入', '進入'),
        hubDeployCard: tailText(lang ?? "", 'Deploy Hub', 'HUB部署工具'),
        hubDeployDesc: tailText(lang ?? "", 'Install a Hub from source over SSH and register it with Hub Center', '填写 IP、SSH 账号后，从源码安装 Hub 并向 Hub Center 注册'),
        hubDeployEmail: tailText(lang ?? "", 'Owner email', '注册邮箱'),
        hubDeployEmailHint: tailText(lang ?? "", 'Hub Center uses this address as the owner of the new Hub', 'Hub Center 用这个邮箱作为新 Hub 的主人'),
        hubDeployConfirm: tailText(lang ?? "", 'Install', '确认安装'),
        hubDeployWorking: tailText(lang ?? "", 'Installing…', '正在安装…'),
        hubDeployEmpty: tailText(lang ?? "", 'No Hub installs yet', '还没有部署记录'),
        mcpServerCard: tailText(lang ?? "", 'MCP server', 'MCP服务器'),
        desktopEnvCard: tailText(lang ?? "", 'Desktop environment', '桌面环境服务'),
        desktopEnvDesc: tailText(lang ?? "", 'Register this computer with Hub so a bot can watch the screen and take the pointer', '把这台电脑注册到 Hub，让 Bot 在电脑区看到画面并接管键鼠'),
        remoteControlCard: tailText(lang ?? "", 'Remote control', '远程控制'),
        remoteControlDesc: tailText(lang ?? "", 'Invite a peer by email or phone number to remotely control desktops after confirmation, and manage or revoke incoming controllers', '添加对端 username（邮箱或手机号），对方通过通知确认后可远程控制，并可查看或删除控制本机的对端权限'),
        mcpServerDesc: tailText(lang ?? "", 'Let Cursor, Claude, and Codex create tasks on this computer and read the results', '让 Cursor、Claude、Codex 在这台电脑上创建任务并取回结果'),
        botNodeCard: tailText(lang ?? "", 'MBot and MaClawSrv install', 'MBot及MaClawSrv安装'),
        botNodeDesc: tailText(lang ?? "", 'Install desktopd and an MBot node, optionally MaClawSrv, and register them into a tenant on the Hub you name', '安装 desktopd 与 MBot 节点，可选 MaClawSrv，用注册码注册到指定 Hub 的租户'),
        botNodeName: tailText(lang ?? "", 'Name (optional)', '名称（可选）'),
        botNodeSudo: tailText(lang ?? "", 'This account can sudo', '这个账号可以 sudo'),
        botNodeWithSrv: tailText(lang ?? "", 'Also install MaClawSrv', '同时安装 MaClawSrv'),
        botNodeSrvSource: tailText(lang ?? "", 'MaClawSrv on this node', '这台节点的 MaClawSrv'),
        botNodeSrvAuto: tailText(lang ?? "", 'Default: reuse the MaClawSrv already installed there', '默认：探测到本机已装的 MaClawSrv 就用它'),
        botNodeSrvExisting: tailText(lang ?? "", 'Use the MaClawSrv already installed there', '用本机已装的 MaClawSrv'),
        botNodeSrvInstall: tailText(lang ?? "", 'Install a new MaClawSrv', '装一台新的 MaClawSrv'),
        botNodeSrvNone: tailText(lang ?? "", 'This node runs no MaClawSrv', '这台节点不跑 MaClawSrv'),
        botNodeSrvProbe: tailText(lang ?? "", 'Check that machine', '检测这台机器'),
        botNodeSrvProbing: tailText(lang ?? "", 'Checking…', '检测中…'),
        botNodeSrvFound: tailText(lang ?? "", 'This machine already runs a MaClawSrv', '这台机器已经跑着 MaClawSrv'),
        botNodeSrvMissing: tailText(lang ?? "", 'No MaClawSrv on that machine yet', '那台机器上还没有 MaClawSrv'),
        botNodeSrvNeedTarget: tailText(lang ?? "", 'Fill in the IP, SSH user and password first', '先填 IP、SSH 用户和密码'),
        botNodeSrvReused: tailText(lang ?? '', 'reused', '复用本机'),
        botNodeSrvInstalled: tailText(lang ?? '', 'installed new', '新装'),
        botNodeCode: tailText(lang ?? "", 'Enroll code', '注册码'),
        botNodeAccess: tailText(lang ?? "", 'Access', '接入'),
        botNodePrivate: tailText(lang ?? "", 'Private', '私有'),
        botNodePublic: tailText(lang ?? "", 'Public', '公网'),
        botNodePublicURL: tailText(lang ?? "", 'Public address', '对外地址'),
        botNodeCodeHint: tailText(lang ?? "", 'The code belongs to one tenant on the Hub address above. Ask that Hub\'s admin: MBot management, MBot nodes, Generate intranet enroll code. 16 hex digits, valid for 3 hours, one use. Private keeps the outbound tunnel. Public also needs the https address browsers open; port 18081 stays on the machine.', '注册码只属于上面这台 Hub 上的一个租户。向这台 Hub 的管理员要：MBot管理 → MBot 节点 → 生成内网注册码。私有和公网用同一张码。16 位，3 小时内有效，只能用一次。私有节点只出站连 Hub。公网节点还要填浏览器能打开的地址，18081 仍只监听本机。'),
        botNodeConfirm: tailText(lang ?? "", 'Install and register', '确认安装并注册'),
        botNodeWorking: tailText(lang ?? "", 'Installing…', '正在安装…'),
        botNodeEmpty: tailText(lang ?? "", 'No installs yet', '还没有安装记录'),
        botNodeUpgrade: tailText(lang ?? "", 'Update', '更新'),
        botNodeUpgradeConfirm: tailText(lang ?? "", 'Confirm update', '确认更新'),
        botNodeUpgradeHint: tailText(lang ?? "", 'Ask the agent to update desktopd, botnode (and MaClawSrv if installed) on this machine while keeping its config and Hub registration.', '调用 agent 登录这台机器，更新 desktopd、botnode（及已安装的 MaClawSrv），保留现有配置与注册信息。'),
        botNodeRegister: tailText(lang ?? "", 'Register with a new code', '用新码注册'),
        botNodeRegisterHint: tailText(lang ?? "", 'The previous code was not reused. Ask the admin for a new one after desktopd is healthy.', '不会重试旧码。desktopd 已经健康时，向管理员要一张新码再注册。'),
        botNodeAdminUser: tailText(lang ?? "", 'Admin username', '管理员用户名'),
        botNodeAdminPassword: tailText(lang ?? "", 'Admin password', '管理员密码'),
        botNodeAdminAgain: tailText(lang ?? "", 'Admin password again', '再输入一次管理员密码'),
        botNodeAdminRequired: tailText(lang ?? "", 'Enter the admin password, then enter it again', '请填写管理员密码，并再输入一次'),
        botNodeAdminOnceMore: tailText(lang ?? "", 'Enter the admin password again', '请再输入一次管理员密码'),
        botNodeAdminMismatch: tailText(lang ?? "", 'The two admin passwords do not match', '两次输入的管理员密码不一致'),
        botNodeAdminShort: tailText(lang ?? "", 'Admin password needs at least {n} characters', '管理员密码至少 {n} 位'),
        botNodeAdminLong: tailText(lang ?? "", 'Admin password cannot be longer than 72 bytes', '管理员密码不能超过 72 个字节'),
        botNodeAdminHint: tailText(lang ?? "", 'After installation this account is created on the desktopd admin panel. At least 8 characters, at most 72 bytes.', '安装完成后用这个账号初始化 desktopd 管理面板。密码至少 8 位，最多 72 个字节。'),
        botNodeAdminHintSrv: tailText(lang ?? "", 'After installation this same account is created on desktopd and MaClawSrv. At least 10 characters, at most 72 bytes.', '安装完成后，desktopd 和 MaClawSrv 都用这个账号初始化。密码至少 10 位，最多 72 个字节。'),
        botNodeAdminReady: tailText(lang ?? "", 'Initialized', '已初始化'),
        botNodeAdminInit: tailText(lang ?? "", 'Initialize admin account', '初始化管理员'),
        botNodeAdminInitHint: tailText(lang ?? "", 'This node is already registered. Create the admin account with this username and password.', '节点已经注册。再用这个账号初始化管理面板。'),
        botNodeGroupTarget: tailText(lang ?? "", 'Target machine', '目标机器'),
        botNodeGroupAdmin: tailText(lang ?? "", 'Admin account', '管理员账号'),
        botNodeGroupRegister: tailText(lang ?? "", 'Register to Hub', '注册到 Hub'),
        botNodePrivateDesc: tailText(lang ?? "", 'The node only dials out to the Hub. No inbound port is opened.', '节点只出站连接 Hub，不开放入站端口。'),
        botNodePublicDesc: tailText(lang ?? "", 'Besides the outbound tunnel, publish an address browsers can open.', '在出站连接之外，再提供浏览器能打开的对外地址。'),
        botNodeAdminMinHint: tailText(lang ?? "", 'At least {n} characters', '至少 {n} 位'),
        deploySectionHub: tailText(lang ?? "", 'Deploy a new Hub', '部署新 Hub'),
        deploySectionBot: tailText(lang ?? "", 'Deploy a new node', '部署新节点'),
        deployRecords: tailText(lang ?? "", 'Deployment records', '部署记录'),
        deployAccessUrl: tailText(lang ?? "", 'Access URL', '访问地址'),
        deployAdminAccount: tailText(lang ?? "", 'Admin account', '管理员账号'),
        deployAdminPassword: tailText(lang ?? "", 'Admin password', '管理员密码'),
        deployHubId: 'Hub ID',
        deployBotHubUrl: tailText(lang ?? "", 'Hub address', 'Hub 地址'),
        deployBotNodeId: tailText(lang ?? "", 'Node ID', '节点 ID'),
        browserExtensionCard: tailText(lang ?? "", 'Browser extension', '浏览器插件', '瀏覽器外掛'),
        browserExtensionDesc: tailText(lang ?? "", 'Download a paper from Chrome, Edge, or Safari into Companion.', '从 Chrome、Edge 或 Safari 把论文下载到伴读。', '從 Chrome、Edge 或 Safari 把論文下載到伴讀。'),
        browserExtensionRemove: tailText(lang ?? "", 'Remove registration', '移除登记', '移除登記'),
        browserExtensionInstall: tailText(lang ?? "", 'Install', '安装', '安裝'),
        browserExtensionInstallAgain: tailText(lang ?? "", 'Install again', '重新安装', '重新安裝'),
        browserExtensionShowFolder: tailText(lang ?? "", 'Show folder', '打开文件夹', '打開資料夾'),
        browserExtensionCopy: tailText(lang ?? "", 'Copy', '复制', '複製'),
        browserExtensionCopied: tailText(lang ?? "", 'Copied', '已复制', '已複製'),
        browserExtensionCopyPathTitle: tailText(lang ?? "", 'Copy the plugin folder', '复制插件目录', '複製外掛目錄'),
        browserExtensionCopyFailed: tailText(lang ?? "", 'Could not copy the plugin folder', '无法复制插件目录', '無法複製外掛目錄'),
        browserExtensionOpenPage: tailText(lang ?? "", 'Open extensions page', '打开扩展页', '打開擴充功能頁'),
        browserExtensionWorking: tailText(lang ?? "", 'Preparing the extension…', '正在准备插件…', '正在準備外掛…'),
        browserExtensionGuide: tailText(lang ?? "",
            'Opened the extensions page. Turn on Developer mode and keep it on, choose Load unpacked, and select the folder below. Choose Copy first if the dialog needs a pasted path; this panel switches to Installed once the browser reports in.',
            '已打开扩展页。打开开发者模式并保持开启，点「加载已解压的扩展程序」，选中下方插件目录；文件对话框需要粘贴时先点「复制」。加载后本页会自动显示「已安装」。',
            '已打開擴充功能頁。打開開發人員模式並保持開啟，點「載入未封裝項目」，選取下方外掛目錄；檔案對話框需要貼上時先點「複製」。載入後本頁會自動顯示「已安裝」。'),
        browserExtensionLead: tailText(lang ?? "", 'Right-click Add to Companion in Chrome, Edge, or Safari. The paper is saved in Companion and opened in a tab.', '在 Chrome、Edge 或 Safari 里右键「添加到伴读」，论文会保存到伴读并在标签页打开。', '在 Chrome、Edge 或 Safari 裡右鍵「添加到伴讀」，論文會儲存到伴讀並在分頁開啟。'),
        virtualRepositoryDesc: tailText(lang ?? "", 'Organize Git, SVN, and local build-output directories in a portable virtual tree', '将 Git、SVN 与编译输出等本地目录组织成一棵可移植的虚拟目录树'),
        vscodeMissingTitle: tailText(lang ?? "", 'VS Code not found', '未检测到 VS Code'),
        vscodeMissingMsg: tailText(lang ?? "", 'Visual Studio Code is required before launching. Open the official download page?', '启动前需要先安装 Visual Studio Code。是否打开官方下载页面？'),
        openDownload: tailText(lang ?? "", 'Open download', '打开下载页'),
        cancel: tailText(lang ?? "", 'Cancel', '取消'),
        open: tailText(lang ?? "", 'Open', '进入'),
        start: lang === 'zh-Hant' ? '開始' : tailText(lang ?? "", 'Start', '开始'),
        starting: lang === 'zh-Hant' ? '啟動中…' : tailText(lang ?? "", 'Starting…', '启动中…'),
        configureLaunch: tailText(lang ?? "", 'Configure & launch', '配置并启动'),
        back: tailText(lang ?? "", 'Back', '返回'),
        hubOffline: tailText(lang ?? "", 'Hub is offline. Survey data lives on Hub — connect first.', '未连接 Hub。问卷数据保存在 Hub，请先注册/连接 Hub。'),
        create: tailText(lang ?? "", 'New survey', '新建问卷'),
        save: tailText(lang ?? "", 'Save draft', '保存草稿'),
        publish: tailText(lang ?? "", 'Publish', '发布'),
        bind: tailText(lang ?? "", 'Bind selected group', '绑定选中群'),
        unbind: tailText(lang ?? "", 'Unbind', '解绑'),
        results: tailText(lang ?? "", 'Results', '结果'),
        export: tailText(lang ?? "", 'Export Excel', '导出 Excel'),
        empty: tailText(lang ?? "", 'No surveys yet', '暂无问卷'),
        refresh: tailText(lang ?? "", 'Refresh', '刷新'),
        close: tailText(lang ?? "", 'Close', '关闭'),
        reopen: tailText(lang ?? "", 'Reopen', '重新打开'),
        archive: tailText(lang ?? "", 'Archive', '归档'),
        duplicate: tailText(lang ?? "", 'Duplicate', '复制'),
        delete: tailText(lang ?? "", 'Delete', '删除'),
        announce: tailText(lang ?? "", 'Announce', '群内公告'),
        responses: tailText(lang ?? "", 'Responses', '答卷明细'),
        count: tailText(lang ?? "", 'Responses', '回收份数'),
        addQ: tailText(lang ?? "", 'Add question', '添加题目'),
        addOpt: tailText(lang ?? "", 'Add option', '加选项'),
        remove: tailText(lang ?? "", 'Remove', '删除'),
        deadline: tailText(lang ?? "", 'Deadline', '截止时间'),
        target: tailText(lang ?? "", 'Target responses', '目标回收数'),
        completion: tailText(lang ?? "", 'Completion', '完成率'),
        search: tailText(lang ?? "", 'Search title or code…', '搜索标题或短码…'),
        noMatch: tailText(lang ?? "", 'No matching surveys', '没有匹配的问卷'),
        sort: tailText(lang ?? "", 'Sort', '排序'),
        exporting: tailText(lang ?? "", 'Exporting…', '正在导出…'),
        copyCode: tailText(lang ?? "", 'Copy code', '复制短码'),
        copyCmd: tailText(lang ?? "", 'Copy /survey', '复制命令'),
        copied: tailText(lang ?? "", 'Copied', '已复制'),
        groups: tailText(lang ?? "", 'groups', '群'),
        questions: tailText(lang ?? "", 'qs', '题'),
        batchArchive: tailText(lang ?? "", 'Archive selected', '批量归档'),
        batchDelete: tailText(lang ?? "", 'Delete selected', '批量删除'),
        selectAll: tailText(lang ?? "", 'Select visible', '全选可见'),
        filterOption: tailText(lang ?? "", 'Filter by option', '按选项筛选答卷'),
        allOptions: tailText(lang ?? "", 'All responses', '全部答卷'),
        showing: tailText(lang ?? "", 'Showing', '显示'),
        exportFiltered: tailText(lang ?? "", 'Export filtered', '导出当前筛选'),
        expired: tailText(lang ?? "", 'Expired', '已截止'),
        notExpired: tailText(lang ?? "", 'Open', '未截止'),
        responsesShort: tailText(lang ?? "", 'resp', '答'),
        publishReady: tailText(lang ?? "", 'Ready to publish', '可发布'),
        publishBlocked: tailText(lang ?? "", 'Complete before publish', '发布前请完成以下项'),
        allowP2P: tailText(lang ?? "", 'Allow P2P fill by short code (default off)', '允许私聊填写（凭短码；默认关闭）'),
        searchResponses: tailText(lang ?? "", 'Search responses…', '搜索答卷…'),
        searchTextAnswers: tailText(lang ?? "", 'Search text answers…', '搜索文本答案…'),
        textAnswers: tailText(lang ?? "", 'Text answers', '文本答案'),
        bindings: tailText(lang ?? "", 'Bound groups', '绑定群'),
        liveHint: tailText(lang ?? "", 'New response — refreshed', '有新答卷，已自动刷新'),
        status: tailText(lang ?? "", 'Status', '状态'),
        moveUp: tailText(lang ?? "", 'Up', '上移'),
        moveDown: tailText(lang ?? "", 'Down', '下移'),
        byGroup: tailText(lang ?? "", 'By group', '按群回收'),
        p2pUnknown: tailText(lang ?? "", 'P2P / unknown', '私聊/未知群'),
        exportPiiWarn: tailText(lang ?? "", 'The export file will be saved locally and may include respondent names (PII). Continue?', '导出文件将保存在本机，并可能包含答卷人姓名等个人信息。确认继续导出？'),
        exportPiiNote: tailText(lang ?? "", 'Note: non-anonymous exports include names (PII). Keep local files secure.', '提示：非匿名问卷导出会含姓名等 PII，请妥善保管本地文件。'),
        exportAnonNote: tailText(lang ?? "", 'Anonymous export: respondent columns are redacted (anonymous).', '匿名导出：respondent 列为 anonymous，不含真实姓名。'),
        filterByGroup: tailText(lang ?? "", 'Click group to filter; click again to clear', '点击群筛选答卷；再点取消'),
        allGroups: tailText(lang ?? "", 'All groups', '全部群'),
        copySummary: tailText(lang ?? "", 'Copy summary', '复制摘要'),
        summaryCopied: tailText(lang ?? "", 'Summary copied', '摘要已复制'),
        print: tailText(lang ?? "", 'Print', '打印'),
        emptyHint: tailText(lang ?? "", 'Create a survey, bind Lansenger groups, then collect responses.', '创建第一份问卷，绑定蓝信群后即可开始收集。'),
        shortcutSave: tailText(lang ?? "", 'Ctrl+S save draft', 'Ctrl+S 保存草稿'),
        help: tailText(lang ?? "", 'How to use', '使用说明'),
        hideHelp: tailText(lang ?? "", 'Hide help', '收起说明'),
        dismiss: tailText(lang ?? "", 'Dismiss', '关闭提示'),
        expertsTitle: lang === 'zh-Hant' ? 'AI 專家' : tailText(lang ?? "", 'AI Experts', 'AI 专家'),
        expertsSubtitle: lang === 'zh-Hant'
            ? '點擊卡片與專家對話；也可以建立自己的專家'
            : tailText(lang ?? "", 'Click a card to chat with an expert, or create your own', '点击卡片与专家对话；也可以创建自己的专家'),
        expertNew: lang === 'zh-Hant' ? '新建專家' : tailText(lang ?? "", 'New expert', '新建专家'),
        expertImport: lang === 'zh-Hant' ? '匯入專家' : tailText(lang ?? "", 'Import expert', '导入专家'),
        expertMarket: lang === 'zh-Hant' ? '專家市場' : tailText(lang ?? "", 'Expert Market', '专家市场'),
        expertExport: lang === 'zh-Hant' ? '匯出' : tailText(lang ?? "", 'Export', '导出'),
        expertExchangeHint: lang === 'zh-Hant'
            ? '匯出自訂專家時，會一併打包其所依賴的技能'
            : tailText(lang ?? "", 'Exporting a custom expert also packages its dependent skills', '导出自定义专家时，会一并打包其依赖的技能'),
        expertEdit: lang === 'zh-Hant' ? '編輯' : tailText(lang ?? "", 'Edit', '编辑'),
        expertResetDefault: lang === 'zh-Hant' ? '恢復預設' : tailText(lang ?? "", 'Reset default', '恢复默认'),
        expertDeleteTitle: lang === 'zh-Hant' ? '刪除專家' : tailText(lang ?? "", 'Delete expert', '删除专家'),
        expertResetTitle: lang === 'zh-Hant' ? '恢復預設專家' : tailText(lang ?? "", 'Reset builtin expert', '恢复默认专家'),
        expertOpen: lang === 'zh-Hant' ? '開始對話' : tailText(lang ?? "", 'Start chat', '开始对话'),
        expertOpenHint: lang === 'zh-Hant' ? '點擊打開' : tailText(lang ?? "", 'Click to open', '点击打开'),
        expertAbout: lang === 'zh-Hant' ? '關於' : tailText(lang ?? "", 'About', '关于'),
        expertAboutClose: lang === 'zh-Hant' ? '關閉' : tailText(lang ?? "", 'Close', '关闭'),
        expertOptimizedFrom: (sourceName: string) => lang === 'zh-Hant'
            ? `優化自：${sourceName}`
            : tailText(lang ?? "", `Optimized from: ${sourceName}`, `优化自：${sourceName}`),
        expertOptimizedFromDeleted: lang === 'zh-Hant' ? '優化自：已刪除專家' : tailText(lang ?? "", 'Optimized from: deleted expert', '优化自：已删除专家'),
        expertSearchPlaceholder: lang === 'zh-Hant' ? '搜尋專家' : tailText(lang ?? "", 'Search experts', '搜索专家'),
        expertFilterLabel: lang === 'zh-Hant' ? '篩選專家' : tailText(lang ?? "", 'Filter experts', '筛选专家'),
        expertCategoryLabel: lang === 'zh-Hant' ? '篩選分類' : tailText(lang ?? "", 'Filter categories', '筛选分类'),
        expertCategoryOther: lang === 'zh-Hant' ? '其它' : tailText(lang ?? "", 'Other', '其它'),
        expertFilterAll: lang === 'zh-Hant' ? '全部' : tailText(lang ?? "", 'All', '全部'),
        expertFilterSystem: lang === 'zh-Hant' ? '系統預設' : tailText(lang ?? "", 'System', '系统默认'),
        expertFilterCustom: lang === 'zh-Hant' ? '我的專家' : tailText(lang ?? "", 'My experts', '我的专家'),
        expertBadgeSystem: lang === 'zh-Hant' ? '系統預設' : tailText(lang ?? "", 'Built-in', '系统默认'),
        expertBadgeIndustry: lang === 'zh-Hant' ? '行業專家' : tailText(lang ?? "", 'Industry', '行业专家'),
        expertBadgeCustom: lang === 'zh-Hant' ? '自訂' : tailText(lang ?? "", 'Custom', '自定义'),
        expertFilterEmpty: lang === 'zh-Hant'
            ? '沒有符合條件的專家，試試其他篩選或關鍵詞'
            : tailText(lang ?? "", 'No experts match this filter or search', '没有符合条件的专家，试试其他筛选或关键词'),
        expertPageLabel: lang === 'zh-Hant' ? '專家列表分頁' : tailText(lang ?? "", 'Expert list pages', '专家列表分页'),
        expertPagePrev: lang === 'zh-Hant' ? '上一頁' : tailText(lang ?? "", 'Previous', '上一页'),
        expertPageNext: lang === 'zh-Hant' ? '下一頁' : tailText(lang ?? "", 'Next', '下一页'),
        expertPageStatus: (page: number, total: number) => lang === 'zh-Hant'
            ? `第 ${page} / ${total} 頁`
            : tailText(lang ?? "", `Page ${page} of ${total}`, `第 ${page} / ${total} 页`),
    }), [isZh, lang, mode]);

    const handleMeetingRecord = useCallback(async () => {
        if (!onStartMeetingRecord || meetingStartingRef.current) return;
        meetingStartingRef.current = true;
        setMeetingStarting(true);
        try {
            await onStartMeetingRecord();
        } catch {
            // Parent surfaces errors (toast). Card re-enables in finally when still mounted.
        } finally {
            meetingStartingRef.current = false;
            // Success navigates away (unmounts this page); skip setState after unmount.
            if (mountedRef.current) setMeetingStarting(false);
        }
    }, [onStartMeetingRecord]);

    const launchVSCodeVia = useCallback(async (
        method: 'LaunchVSCodeWithACP' | 'LaunchVSCodeWithACPExtension',
        startingRef: React.MutableRefObject<boolean>,
        setStarting: (v: boolean) => void,
    ) => {
        // Serialize both launch paths: they share the ACP host, gateway,
        // bridge install and VS Code CLI — concurrent runs can race.
        if (vscodeStartingRef.current || vscodeExtStartingRef.current) return;
        startingRef.current = true;
        setStarting(true);
        setVscodeFeedback(null);
        setError('');
        try {
            const mod = await getApp();
            // Prefer JS binding; also verify the live Wails runtime has the Go method
            // (stale MaClaw.exe can leave JS wrappers present after wailsjs was updated).
            const nativeFn = (typeof window !== 'undefined'
                ? (window as any)?.go?.main?.App?.[method]
                : undefined);
            const jsFn = mod?.[method];
            if (typeof jsFn !== 'function' && typeof nativeFn !== 'function') {
                throw new Error(tailText(lang ?? "", `${method} is not available — rebuild and restart the GUI (not only the bridge)`, `当前构建未包含 ${method}，请重新编译并重启 GUI（不仅 bridge）`));
            }
            if (typeof nativeFn !== 'function' && typeof jsFn === 'function') {
                // JS stub exists but Go binary is old — fail early with clear message.
                throw new Error(tailText(lang ?? "", 'Frontend bindings exist but the running MaClaw.exe is outdated. Restart with a freshly built GUI.', '前端已有绑定，但正在运行的 MaClaw.exe 过旧。请用新编译的 GUI 重启应用。'));
            }
            const raw = typeof jsFn === 'function'
                ? await jsFn()
                : await nativeFn();
            const res = (raw && typeof raw === 'object') ? raw as {
                ok?: boolean;
                message?: string;
                steps?: string[];
                warnings?: string[];
                needVSCodeInstall?: boolean;
                vscodeDownloadURL?: string;
            } : {};
            // VS Code not installed: prompt the user; on confirm open the
            // official download page. Applies to both launch paths.
            if (res.needVSCodeInstall) {
                if (mountedRef.current) {
                    setVscodeInstallPrompt(
                        typeof res.vscodeDownloadURL === 'string' && res.vscodeDownloadURL !== ''
                            ? res.vscodeDownloadURL
                            : 'https://code.visualstudio.com/Download');
                }
                return;
            }
            const steps = Array.isArray(res.steps) ? res.steps.filter(Boolean) : [];
            const warnings = Array.isArray(res.warnings) ? res.warnings.filter(Boolean) : [];
            if (!res.ok) {
                if (mountedRef.current) {
                    setVscodeFeedback({
                        kind: 'error',
                        message: res.message || (tailText(lang ?? "", 'Launch failed', '启动失败')),
                        steps: [],
                        warnings,
                    });
                }
                return;
            }
            if (mountedRef.current) {
                const feedback: LaunchFeedback = {
                    kind: 'success',
                    message: res.message || (tailText(lang ?? "", 'VS Code launched', '已启动 VS Code')),
                    steps,
                    warnings,
                };
                setVscodeFeedback(feedback);
                // Success auto-dismisses; errors stay until dismissed or the next attempt.
                setTimeout(() => {
                    if (mountedRef.current) {
                        setVscodeFeedback((cur) => (cur === feedback ? null : cur));
                    }
                }, 12000);
                // Refresh Mode B status line after configure/launch.
                try {
                    const st = mod?.GetACPHostStatus ? await mod.GetACPHostStatus() : null;
                    if (st && mountedRef.current) {
                        const running = !!st.running;
                        const addr = st.address || (st.host && st.port ? `${st.host}:${st.port}` : '');
                        if (running) {
                            setAcpState('running');
                            setAcpStatusLine(tailText(lang ?? "", `ACP Mode B: running ${addr} (GUI AI assistant = programming agent)`, `ACP Mode B：运行中 ${addr}（GUI AI 助手 = 编程 agent）`));
                        }
                    }
                } catch { /* ignore */ }
            }
        } catch (e: any) {
            if (mountedRef.current) {
                setVscodeFeedback({
                    kind: 'error',
                    message: String(e?.message || e),
                    steps: [],
                    warnings: [],
                });
            }
        } finally {
            startingRef.current = false;
            if (mountedRef.current) setStarting(false);
        }
    }, [lang]);

    const handleLaunchVSCode = useCallback(
        () => launchVSCodeVia('LaunchVSCodeWithACP', vscodeStartingRef, setVscodeStarting),
        [launchVSCodeVia],
    );

    const handleLaunchVSCodeExt = useCallback(
        () => launchVSCodeVia('LaunchVSCodeWithACPExtension', vscodeExtStartingRef, setVscodeExtStarting),
        [launchVSCodeVia],
    );

    const operatorHelp = useMemo(() => buildSurveyOperatorHelp(lang || (isZh ? "zh-Hans" : "en")), [lang]);

    const loadEditorFromDetail = (detail: SurveyDetail) => {
        setDraftTitle(detail.title || '');
        setDraftDesc(detail.description || '');
        setDraftAnonymous(!!detail.settings?.anonymous);
        setDraftAllowUpdate(!!detail.settings?.allow_update);
        setDraftAllowP2P(!!detail.settings?.allow_p2p);
        setDraftDeadlineLocal(deadlineRFC3339ToLocal(detail.settings?.deadline));
        setDraftTargetCount(
            detail.settings?.target_count && detail.settings.target_count > 0
                ? String(detail.settings.target_count)
                : '',
        );
        setEditQuestions(detailToEditorQuestions(detail));
    };

    const loadList = useCallback(async () => {
        const requestID = ++surveyListRequestRef.current;
        setError('');
        const mod = await getApp();
        if (!mountedRef.current || !activeRef.current || requestID !== surveyListRequestRef.current) return;
        if (!mod?.ListSurveys) {
            setHubOk(false);
            setSurveys([]);
            return;
        }
        try {
            const raw = await mod.ListSurveys(JSON.stringify({ status: statusFilter }));
            if (!mountedRef.current || !activeRef.current || requestID !== surveyListRequestRef.current) return;
            const res = parseWailsJSON<{ surveys?: SurveySummary[] }>(raw) || {};
            const list = res.surveys || [];
            setSurveys(Array.isArray(list) ? list : []);
            setHubOk(true);
        } catch (e: any) {
            if (!mountedRef.current || !activeRef.current || requestID !== surveyListRequestRef.current) return;
            setHubOk(false);
            setSurveys([]);
            setError(String(e?.message || e || 'Hub unavailable'));
        }
    }, [statusFilter]);

    useEffect(() => {
        if (active && (view === 'survey-list' || view === 'survey-edit')) {
            void loadList();
        }
    }, [active, view, loadList]);

    /** Fetch Lansenger groups the bot has joined (for survey bind UI). */
    const loadBindableGroups = useCallback(async (opts?: { silent?: boolean }) => {
        const requestID = ++bindableGroupsRequestRef.current;
        if (!mountedRef.current || !activeRef.current) return;
        setGroupsLoading(true);
        if (!opts?.silent) {
            setGroupsError('');
        }
        try {
            const mod = await getApp();
            if (!mountedRef.current || !activeRef.current || requestID !== bindableGroupsRequestRef.current) return;
            if (!mod?.ListLansengerGroups) {
                setGroups([]);
                setGroupsError(tailText(lang ?? "", 'Group list API unavailable in this build', '当前版本不支持拉取群列表'));
                return;
            }
            const res = await mod.ListLansengerGroups();
            if (!mountedRef.current || !activeRef.current || requestID !== bindableGroupsRequestRef.current) return;
            // Wails may return a struct object or a JSON string.
            const mapped = mapLansengerGroupsForSurveyBind(res);
            setGroups(mapped);
            setGroupsError('');
        } catch (e: any) {
            if (!mountedRef.current || !activeRef.current || requestID !== bindableGroupsRequestRef.current) return;
            setGroups([]);
            setGroupsError(String(e?.message || e || (tailText(lang ?? "", 'Failed to load groups', '拉取群列表失败'))));
        } finally {
            if (mountedRef.current && activeRef.current && requestID === bindableGroupsRequestRef.current) setGroupsLoading(false);
        }
    }, [lang]);

    // After create/open, always (re)load joinable groups so "可绑定群" is not stuck empty.
    useEffect(() => {
        if (active && view === 'survey-edit' && selected?.id) {
            void loadBindableGroups({ silent: true });
        }
    }, [active, view, selected?.id, loadBindableGroups]);

    const mapCreateError = (code: string) => {
        if (code === 'choice_needs_two_options') return tailText(lang ?? "", 'Choice needs 2 options', '选择题至少需要 2 个选项');
        if (code === 'question_title_required') return tailText(lang ?? "", 'Question title required', '题目不能为空');
        if (code === 'at_least_one_question') return tailText(lang ?? "", 'Need at least one question', '至少一道题');
        if (code === 'invalid_deadline') return tailText(lang ?? "", 'Invalid deadline', '截止时间无效');
        if (code === 'invalid_target_count') return tailText(lang ?? "", 'Invalid target count', '目标回收数无效');
        if (code === 'rating_min_max') return tailText(lang ?? "", 'Rating min cannot exceed max', '评分题 min 不能大于 max');
        if (code === 'invalid_max_length') return tailText(lang ?? "", 'Invalid max length', '文本最大字数无效');
        if (code.includes('截止时间已过') || /deadline already passed|deadline.*past/i.test(code)) {
            return tailText(lang ?? "", 'Deadline already past; update deadline before publish', '截止时间已过，请先修改截止时间再发布');
        }
        return code;
    };

    const settingsForPayload = () => ({
        anonymous: draftAnonymous,
        allow_update: draftAllowUpdate,
        allow_p2p: draftAllowP2P,
        target_count: draftTargetCount,
        deadline_local: draftDeadlineLocal,
    });

    const createSurvey = async () => {
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.CreateSurvey) throw new Error(t.hubOffline);
            let input;
            try {
                input = buildUpdateSurveyPayload({
                    title: draftTitle.trim() || (tailText(lang ?? "", 'Untitled survey', '未命名问卷')),
                    description: draftDesc,
                    questions: editQuestions,
                    settings: settingsForPayload(),
                });
            } catch (e: any) {
                throw new Error(mapCreateError(String(e?.message || e)));
            }
            const raw = await mod.CreateSurvey(JSON.stringify(input));
            const created = parseWailsJSON<SurveyDetail>(raw);
            if (!created?.id) throw new Error(tailText(lang ?? "", 'Create failed: invalid response', '创建失败：无效响应'));
            setSelected(created);
            loadEditorFromDetail(created);
            setView('survey-edit');
            await loadList();
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    /** Returns false when save fails (so publish can abort). */
    const saveDraft = async (): Promise<boolean> => {
        if (!selected?.id || selected.status !== 'draft') return false;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            if (!mod?.UpdateSurvey) throw new Error(t.hubOffline);
            let payload;
            try {
                payload = buildUpdateSurveyPayload({
                    title: draftTitle,
                    description: draftDesc,
                    questions: editQuestions,
                    settings: settingsForPayload(),
                });
            } catch (e: any) {
                throw new Error(mapCreateError(String(e?.message || e)));
            }
            const raw = await mod.UpdateSurvey(selected.id, JSON.stringify(payload));
            const detail = parseWailsJSON<SurveyDetail>(raw);
            setSelected(detail);
            loadEditorFromDetail(detail);
            await loadList();
            setError('');
            setCopyHint(tailText(lang ?? "", 'Saved', '已保存'));
            setTimeout(() => setCopyHint(''), 2000);
            return true;
        } catch (e: any) {
            setError(String(e?.message || e));
            return false;
        } finally {
            setBusy(false);
        }
    };

    const openSurvey = async (id: string) => {
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.GetSurvey(id);
            const detail = parseWailsJSON<SurveyDetail>(raw);
            if (!detail?.id) throw new Error(tailText(lang ?? "", 'Load failed', '加载失败'));
            setSelected(detail);
            loadEditorFromDetail(detail);
            setView('survey-edit');
            // Groups load via useEffect(view + selected.id) → loadBindableGroups.
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const startNewDraft = () => {
        setSelected(null);
        setDraftTitle('');
        setDraftDesc('');
        setDraftAnonymous(false);
        setDraftAllowUpdate(false);
        setDraftAllowP2P(false);
        setDraftDeadlineLocal('');
        setDraftTargetCount('');
        setGroupQuery('');
        setEditQuestions([
            createEmptyQuestion('single_choice', [], {
                title: tailText(lang ?? "", 'Satisfied?', '满意吗'),
                optA: tailText(lang ?? "", 'Yes', '是'),
                optB: tailText(lang ?? "", 'No', '否'),
            }),
        ]);
        setView('survey-edit');
        setError('');
    };

    const updateQuestion = (idx: number, patch: Partial<EditorQuestion>) => {
        setEditQuestions((prev) => prev.map((q, i) => (i === idx ? { ...q, ...patch } : q)));
    };

    const updateOption = (qIdx: number, oIdx: number, label: string) => {
        setEditQuestions((prev) =>
            prev.map((q, i) => {
                if (i !== qIdx) return q;
                const options = [...(q.options || [])];
                options[oIdx] = { ...options[oIdx], label };
                return { ...q, options };
            }),
        );
    };

    const reloadSelected = async (id: string) => {
        const mod = await getApp();
        const raw = await mod.GetSurvey(id);
        const detail = parseWailsJSON<SurveyDetail>(raw);
        setSelected(detail);
        if (detail) loadEditorFromDetail(detail);
        return detail;
    };

    const bindGroup = async (groupId: string, name: string) => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            await mod.BindSurveyGroups(selected.id, JSON.stringify({
                bindings: [{ platform: 'lansenger', group_id: groupId, group_name: name }],
            }));
            await reloadSelected(selected.id);
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const unbindGroup = async (platform: string, groupId: string) => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            await mod.UnbindSurveyGroup(selected.id, platform || 'lansenger', groupId);
            await reloadSelected(selected.id);
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const publish = async () => {
        if (!selected?.id) return;
        if (!canPublishNow) {
            setError(tailText(lang ?? "", 'Complete publish checklist first', '发布前请完成检查清单'));
            return;
        }
        // Save draft first so editor questions/settings hit Hub before publish.
        // saveDraft swallows errors into UI state — must check boolean result.
        if (selected.status === 'draft') {
            const saved = await saveDraft();
            if (!saved) return;
        }
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.PublishSurvey(selected.id, JSON.stringify({ announce: true }));
            const published = parseWailsJSON<SurveyDetail>(raw);
            setSelected(published);
            await loadList();
            if (published?.announce_failures && published.announce_failures.length > 0) {
                setError(
                    (tailText(lang ?? "", 'Published, but some announces failed: ', '已发布，但部分群公告失败：')) +
                        published.announce_failures.join('; '),
                );
            } else {
                setCopyHint(tailText(lang ?? "", 'Published', '已发布'));
                setTimeout(() => setCopyHint(''), 2000);
            }
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const closeSurvey = async () => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.CloseSurvey(selected.id);
            setSelected(parseWailsJSON<SurveyDetail>(raw));
            await loadList();
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const reopenSurvey = async () => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.ReopenSurvey(selected.id);
            setSelected(parseWailsJSON<SurveyDetail>(raw));
            await loadList();
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const archiveSurvey = async () => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.ArchiveSurvey(selected.id);
            setSelected(parseWailsJSON<SurveyDetail>(raw));
            await loadList();
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const duplicateSurvey = async () => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.DuplicateSurvey(selected.id);
            const detail = parseWailsJSON<SurveyDetail>(raw);
            setSelected(detail);
            if (detail) loadEditorFromDetail(detail);
            await loadList();
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const deleteSurvey = async () => {
        if (!selected?.id) return;
        if (!await showConfirm(tailText(lang ?? "", 'Delete this survey? This cannot be undone.', '确认删除该问卷？不可恢复。'), tailText(lang ?? "", 'Delete survey', '删除问卷'), { confirmText: tailText(lang ?? "", 'Delete', '删除'), cancelText: tailText(lang ?? "", 'Cancel', '取消'), confirmVariant: 'danger' })) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            await mod.DeleteSurvey(selected.id);
            setSelected(null);
            setView('survey-list');
            await loadList();
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const announce = async () => {
        if (!selected?.id) return;
        setBusy(true);
        setError('');
        try {
            const mod = await getApp();
            const raw = await mod.AnnounceSurveyToBoundGroups(selected.id);
            const res = parseWailsJSON<{ failures?: string[] }>(raw) || {};
            if (res.failures && res.failures.length > 0) {
                setError((tailText(lang ?? "", 'Some announces failed: ', '部分群公告失败：')) + res.failures.join('; '));
            } else {
                setCopyHint(tailText(lang ?? "", 'Announced to bound groups', '已向绑定群发送公告'));
                setTimeout(() => setCopyHint(''), 2500);
            }
        } catch (e: any) {
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const openResults = async (opts?: { soft?: boolean }) => {
        const id = selectedIdRef.current || selected?.id;
        if (!id) return;
        if (!opts?.soft) {
            setBusy(true);
            setError('');
        }
        try {
            const mod = await getApp();
            const statsRaw = await mod.GetSurveyStats(id);
            setStats(parseWailsJSON(statsRaw));
            if (mod.ListSurveyResponses) {
                const respRaw = await mod.ListSurveyResponses(id);
                const wrap = parseWailsJSON<{ responses?: any[] }>(respRaw) || {};
                setResponses(Array.isArray(wrap.responses) ? wrap.responses : []);
            } else {
                setResponses([]);
            }
            if (!opts?.soft) {
                setOptionFilter({ qid: '', oid: '' });
                setGroupFilter('');
                setResponseQuery('');
                setTextAnswerQuery('');
            }
            setView('survey-results');
        } catch (e: any) {
            if (!opts?.soft) setError(String(e?.message || e));
        } finally {
            if (!opts?.soft) setBusy(false);
        }
    };

    // Live refresh when IM gateway emits survey-updated after a submission.
    // Debounce burst submits (rate-limit window / multi-user) into one refresh.
    useEffect(() => {
        if (!active) return;
        let off: (() => void) | undefined;
        let timer: ReturnType<typeof setTimeout> | undefined;
        let pendingSid: string | undefined;
        const flush = () => {
            timer = undefined;
            const sid = pendingSid;
            pendingSid = undefined;
            void loadList();
            if (viewRef.current === 'survey-results' && sid && sid === selectedIdRef.current) {
                void openResults({ soft: true });
                setCopyHint(tailText(lang ?? "", 'New response — refreshed', '有新答卷，已自动刷新'));
                setTimeout(() => setCopyHint(''), 2500);
            }
        };
        try {
            off = EventsOn(EVENT_SURVEY_UPDATED, (payload?: { survey_id?: string }) => {
                if (payload?.survey_id) pendingSid = payload.survey_id;
                if (timer) clearTimeout(timer);
                timer = setTimeout(flush, 400);
            });
        } catch {
            // Browser dev without Wails runtime
        }
        return () => {
            if (timer) clearTimeout(timer);
            if (typeof off === 'function') off();
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps -- openResults uses refs for soft refresh
    }, [active, loadList, lang]);

    const saveDraftRef = useRef(saveDraft);
    const createSurveyRef = useRef(createSurvey);
    saveDraftRef.current = saveDraft;
    createSurveyRef.current = createSurvey;

    // Keyboard: Ctrl/Cmd+S save or create draft; Esc navigate back.
    useEffect(() => {
        if (!active) return;
        const onKey = (e: KeyboardEvent) => {
            if (busyRef.current) return;
            const key = e.key;
            if ((e.ctrlKey || e.metaKey) && (key === 's' || key === 'S')) {
                if (viewRef.current !== 'survey-edit') return;
                e.preventDefault();
                if (selectedIdRef.current && selectedStatusRef.current === 'draft') {
                    void saveDraftRef.current();
                } else if (!selectedIdRef.current) {
                    void createSurveyRef.current();
                }
                return;
            }
            if (key === 'Escape') {
                if (viewRef.current === 'survey-results') {
                    e.preventDefault();
                    setView('survey-edit');
                    return;
                }
                if (viewRef.current === 'survey-edit') {
                    e.preventDefault();
                    setSelected(null);
                    setView('survey-list');
                    return;
                }
                if (viewRef.current === 'survey-list') {
                    e.preventDefault();
                    setView('home');
                }
            }
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [active]);

    const exportXlsx = async (filteredOnly: boolean) => {
        if (!selected?.id) return;
        if (shouldWarnExportPII(selected.settings?.anonymous)) {
            if (!await showConfirm(t.exportPiiWarn, tailText(lang ?? "", 'Export reminder', '导出提醒'), { confirmText: tailText(lang ?? "", 'Continue', '继续导出'), cancelText: tailText(lang ?? "", 'Cancel', '取消') })) return;
        }
        setBusy(true);
        setExportHint(t.exporting);
        setError('');
        try {
            const mod = await getApp();
            let path: string;
            if (filteredOnly && mod.ExportSurveyXLSXFiltered) {
                const body = JSON.stringify({ responses: filteredResponses });
                path = await mod.ExportSurveyXLSXFiltered(selected.id, body);
            } else {
                path = await mod.ExportSurveyXLSX(selected.id);
            }
            const piiTail = shouldWarnExportPII(selected.settings?.anonymous)
                ? (tailText(lang ?? "", ' (contains PII — keep secure)', '（含 PII，请妥善保管）'))
                : '';
            const msg = path
                ? (tailText(lang ?? "", `Exported: ${path}${piiTail}`, `已导出：${path}${piiTail}`))
                : '';
            // Success path uses exportHint only — do not paint success as utilities-error.
            setExportHint(msg);
            setError('');
        } catch (e: any) {
            setExportHint('');
            setError(String(e?.message || e));
        } finally {
            setBusy(false);
        }
    };

    const clearBrowserExtensionCopied = () => {
        browserExtCopyEpoch.current += 1;
        if (browserExtCopiedTimer.current) {
            clearTimeout(browserExtCopiedTimer.current);
            browserExtCopiedTimer.current = null;
        }
        setBrowserExtPathCopied(false);
    };
    const applyBrowserExtensionRows = (result: { browsers?: BrowserExtensionRow[]; unpackedPath?: string } | null | undefined) => {
        const rows = Array.isArray(result?.browsers) ? result.browsers : [];
        setBrowserExtRows(rows.filter((row) => row && row.state !== 'absent' && row.browser));
        setBrowserExtUnpacked(typeof result?.unpackedPath === 'string' ? result.unpackedPath : '');
        clearBrowserExtensionCopied();
    };
    const browserExtensionBridge = useCallback(async () => {
        const bridge = (window as any)?.go?.main?.App;
        if (bridge?.InstallBrowserExtensions || bridge?.UninstallBrowserExtensions) return bridge;
        return getApp();
    }, []);
    // Opening the card only reads status. A no-store build that was never
    // prepared shows the Install action; the install itself stays on the row
    // button so navigating here cannot launch a browser.
    const openBrowserExtensionView = async () => {
        if (browserExtBusyRef.current) return;
        browserExtStateEpoch.current += 1;
        browserExtBusyRef.current = true;
        setBrowserExtBusy(true);
        setBrowserExtError('');
        setBrowserExtGuide('');
        setView('browser-extension');
        try {
            const mod = await browserExtensionBridge();
            if (mod?.GetBrowserExtensionStatus) {
                applyBrowserExtensionRows(await mod.GetBrowserExtensionStatus());
            } else if (mod?.InstallBrowserExtensions) {
                applyBrowserExtensionRows(await mod.InstallBrowserExtensions());
            } else {
                throw new Error(tailText(lang ?? "", 'This build cannot register browser extensions', '当前版本不能登记浏览器插件'));
            }
        } catch (e: any) {
            setBrowserExtError(String(e?.message || e));
        } finally {
            browserExtBusyRef.current = false;
            setBrowserExtBusy(false);
        }
    };
    // A no-store build cannot install silently. Install prepares the folder,
    // then opens this browser's extensions page, so the remaining steps are
    // Developer mode, Load unpacked and selecting the folder shown below.
    const installBrowserExtensions = async (browser: string) => {
        if (browserExtBusyRef.current) return;
        browserExtStateEpoch.current += 1;
        browserExtBusyRef.current = true;
        setBrowserExtBusy(true);
        setBrowserExtError('');
        setBrowserExtGuide('');
        try {
            const mod = await browserExtensionBridge();
            if (!mod?.InstallBrowserExtensions) throw new Error(tailText(lang ?? "", 'This build cannot register browser extensions', '当前版本不能登记浏览器插件'));
            const result = await mod.InstallBrowserExtensions();
            applyBrowserExtensionRows(result);
            const rows = Array.isArray(result?.browsers) ? result.browsers : [];
            const row = rows.find((item: BrowserExtensionRow) => item?.browser === browser);
            const folder = String(result?.unpackedPath || '').trim();
            if (row?.detail !== 'load-unpacked' || !folder) return;
            if (!mod?.ShowBrowserExtensionLoad) {
                throw new Error(tailText(lang ?? "", 'This build cannot open the browser extensions page', '当前版本不能打开浏览器扩展页'));
            }
            await mod.ShowBrowserExtensionLoad(browser);
            if (mountedRef.current) setBrowserExtGuide(t.browserExtensionGuide);
        } catch (e: any) {
            if (mountedRef.current) setBrowserExtError(String(e?.message || e));
        } finally {
            browserExtBusyRef.current = false;
            if (mountedRef.current) setBrowserExtBusy(false);
        }
    };
    // Once the user loads the folder, the extension sends hello through the
    // native host. Poll while a row still waits so the card flips to Installed
    // without reopening the page. An empty reply keeps the rows on screen.
    const refreshBrowserExtensionStatus = useCallback(async () => {
        if (browserExtBusyRef.current) return;
        const epoch = browserExtStateEpoch.current;
        try {
            const mod = await browserExtensionBridge();
            if (!mod?.GetBrowserExtensionStatus) return;
            const result = await mod.GetBrowserExtensionStatus();
            if (!mountedRef.current || epoch !== browserExtStateEpoch.current) return;
            const rows = Array.isArray(result?.browsers) ? result.browsers : [];
            if (!rows.length) return;
            const nextRows = rows.filter((row: BrowserExtensionRow) => row && row.state !== 'absent' && row.browser);
            setBrowserExtRows(nextRows);
            if (!nextRows.some((row: BrowserExtensionRow) => row.detail === 'load-unpacked' || row.state === 'needs-enable' || row.state === 'needs-restart')) {
                setBrowserExtGuide('');
            }
        } catch {
            // A status poll is best-effort; the card keeps what it has.
        }
    }, [browserExtensionBridge]);
    const removeBrowserExtensions = async () => {
        if (browserExtBusyRef.current) return;
        browserExtStateEpoch.current += 1;
        browserExtBusyRef.current = true;
        setBrowserExtBusy(true);
        setBrowserExtError('');
        setBrowserExtGuide('');
        try {
            const mod = await browserExtensionBridge();
            if (!mod?.UninstallBrowserExtensions) throw new Error(tailText(lang ?? "", 'This build cannot register browser extensions', '当前版本不能登记浏览器插件'));
            applyBrowserExtensionRows(await mod.UninstallBrowserExtensions());
        } catch (e: any) {
            setBrowserExtError(String(e?.message || e));
        } finally {
            browserExtBusyRef.current = false;
            setBrowserExtBusy(false);
        }
    };
    const showBrowserExtensionLoad = async (browser: string) => {
        if (browserExtBusyRef.current) return;
        browserExtBusyRef.current = true;
        setBrowserExtBusy(true);
        setBrowserExtError('');
        try {
            const mod = await browserExtensionBridge();
            if (!mod?.ShowBrowserExtensionLoad) throw new Error(tailText(lang ?? "", 'This build cannot register browser extensions', '当前版本不能登记浏览器插件'));
            await mod.ShowBrowserExtensionLoad(browser);
        } catch (e: any) {
            setBrowserExtError(String(e?.message || e));
        } finally {
            browserExtBusyRef.current = false;
            setBrowserExtBusy(false);
        }
    };
    const revealBrowserExtensionFolder = async () => {
        setBrowserExtError('');
        try {
            const mod = await browserExtensionBridge();
            if (!mod?.RevealBrowserExtensionFolder) throw new Error(tailText(lang ?? "", 'This build cannot register browser extensions', '当前版本不能登记浏览器插件'));
            await mod.RevealBrowserExtensionFolder();
        } catch (e: any) {
            setBrowserExtError(String(e?.message || e));
        }
    };
    // The card shows the unpacked plugin directory (…/companion-paper). Show
    // folder highlights that folder inside its parent, so Explorer's address
    // bar is the parent. Copy keeps the last segment and only drops a trailing
    // separator.
    const browserExtPluginDirectory = browserExtUnpacked.trim().replace(/[\\/]+$/, '');
    const copyPluginFolder = async (pluginDirectory: string): Promise<boolean> => {
        if (!pluginDirectory) return false;
        // A newer copy replaces an older one. An older attempt must not paint
        // 已复制 or the failure after that copy has already finished.
        browserExtCopyEpoch.current += 1;
        const epoch = browserExtCopyEpoch.current;
        if (browserExtCopiedTimer.current) {
            clearTimeout(browserExtCopiedTimer.current);
            browserExtCopiedTimer.current = null;
        }
        setBrowserExtError('');
        let copied = false;
        try {
            copied = await ClipboardSetText(pluginDirectory) !== false;
        } catch {
            copied = false;
        }
        if (!mountedRef.current || epoch !== browserExtCopyEpoch.current) return false;
        if (!copied) {
            try {
                if (navigator.clipboard?.writeText) {
                    await navigator.clipboard.writeText(pluginDirectory);
                    copied = true;
                }
            } catch {
                copied = false;
            }
        }
        if (!mountedRef.current || epoch !== browserExtCopyEpoch.current) return false;
        if (!copied) {
            setBrowserExtPathCopied(false);
            setBrowserExtError(t.browserExtensionCopyFailed);
            return false;
        }
        setBrowserExtPathCopied(true);
        if (browserExtCopiedTimer.current) clearTimeout(browserExtCopiedTimer.current);
        browserExtCopiedTimer.current = setTimeout(() => {
            if (mountedRef.current && epoch === browserExtCopyEpoch.current) setBrowserExtPathCopied(false);
        }, 2000);
        return true;
    };
    const copyBrowserExtensionFolder = async () => {
        await copyPluginFolder(browserExtPluginDirectory);
    };
    const showUnpackedFolder = browserExtPluginDirectory !== '' && browserExtRows.some((row) => row.detail === 'load-unpacked');
    const browserExtWaitsForLoad = browserExtRows.some((row) => row.detail === 'load-unpacked' || row.state === 'needs-enable' || row.state === 'needs-restart');
    useEffect(() => {
        if (!active || view !== 'browser-extension' || !browserExtWaitsForLoad) return;
        return startVisibleInterval(() => {
            void refreshBrowserExtensionStatus();
        }, 2500);
    }, [active, view, browserExtWaitsForLoad, refreshBrowserExtensionStatus]);

    const refreshHubDeploys = useCallback(async () => {
        try {
            const rows = await ListHubDeploys();
            if (!mountedRef.current) return;
            setHubRows(Array.isArray(rows) ? rows as HubDeployRow[] : []);
        } catch (err) {
            if (!mountedRef.current) return;
            setHubError(err instanceof Error ? err.message : String(err));
        }
    }, []);
    useEffect(() => {
        if (!active || view !== 'hub-deploy') return;
        void refreshHubDeploys();
        const off = EventsOn('hub-deploys-changed', () => { void refreshHubDeploys(); });
        return () => { if (typeof off === 'function') off(); };
    }, [active, view, refreshHubDeploys]);
    const submitHubDeploy = async () => {
        setHubError('');
        setHubBusy(true);
        try {
            await DeployHub({
                host: hubHost.trim(),
                port: Number(hubPort) || 22,
                user: hubUser.trim(),
                password: hubPassword,
                email: hubEmail.trim(),
            });
            setHubPassword('');
            await refreshHubDeploys();
        } catch (err) {
            if (mountedRef.current) setHubError(err instanceof Error ? err.message : String(err));
        } finally {
            if (mountedRef.current) setHubBusy(false);
        }
    };
    const refreshBotNodes = useCallback(async () => {
        try {
            const rows = await ListBotNodes();
            if (!mountedRef.current) return;
            setBotRows(Array.isArray(rows) ? rows as BotNodeRow[] : []);
        } catch (err) {
            if (!mountedRef.current) return;
            setBotError(err instanceof Error ? err.message : String(err));
        }
    }, []);
    useEffect(() => {
        if (!active || view !== 'bot-node') return;
        void refreshBotNodes();
        const off = EventsOn('bot-nodes-changed', () => { void refreshBotNodes(); });
        return () => { if (typeof off === 'function') off(); };
    }, [active, view, refreshBotNodes]);
    useEffect(() => {
        if (view !== 'bot-node' || botHubTouched) return;
        let cancelled = false;
        void LoadConfig().then((cfg) => {
            const url = String((cfg as { remote_hub_url?: string } | null)?.remote_hub_url || '').trim().replace(/\/+$/, '');
            if (!cancelled && url) setBotHub((prev) => prev || url);
        }).catch(() => { /* a new Hub is typed by hand */ });
        return () => { cancelled = true; };
    }, [view, botHubTouched]);
    const adminText = {
        required: t.botNodeAdminRequired,
        again: t.botNodeAdminOnceMore,
        mismatch: t.botNodeAdminMismatch,
        short: t.botNodeAdminShort,
        long: t.botNodeAdminLong,
    };
    const probeBotNodeSrv = async () => {
        if (!botHost.trim() || !botUser.trim() || !botPassword) {
            setBotSrvProbeError(t.botNodeSrvNeedTarget);
            return;
        }
        setBotSrvProbeBusy(true);
        setBotSrvProbeError('');
        try {
            const probe = await ProbeBotNodeSrv(botHost.trim(), Number(botPort) || 22, botUser.trim(), botPassword);
            if (mountedRef.current) setBotSrvProbe(probe);
        } catch (err) {
            if (mountedRef.current) setBotSrvProbeError(err instanceof Error ? err.message : String(err));
        } finally {
            if (mountedRef.current) setBotSrvProbeBusy(false);
        }
    };
    const submitBotNode = async () => {
        const adminError = botNodeAdminClientError(botAdminPassword, botAdminPasswordConfirm, botNeedsSrvAdmin, adminText);
        if (adminError) {
            setBotError(adminError);
            return;
        }
        setBotError('');
        setBotBusy(true);
        try {
            await DeployBotNode({
                name: botName.trim(),
                host: botHost.trim(),
                port: Number(botPort) || 22,
                user: botUser.trim(),
                password: botPassword,
                can_sudo: botSudo,
                with_srv: botWithSrv,
                srv_source: botSrvSource,
                hub_url: botHub.trim(),
                access: botAccess,
                public_url: botAccess === 'public' ? botPublicURL.trim() : '',
                enroll_code: botCode.trim(),
                admin_user: botAdminUser.trim() || 'admin',
                admin_password: botAdminPassword,
                admin_password_confirm: botAdminPasswordConfirm,
            });
            setBotPassword('');
            setBotAdminPassword('');
            setBotAdminPasswordConfirm('');
            setBotCode('');
            await refreshBotNodes();
        } catch (err) {
            if (mountedRef.current) setBotError(err instanceof Error ? err.message : String(err));
        } finally {
            if (mountedRef.current) setBotBusy(false);
        }
    };
    const patchBotRetry = (id: string, patch: Partial<{ password: string; code: string; hub?: string; access?: 'private' | 'public'; publicUrl?: string; adminUser?: string; adminPassword?: string; adminPasswordConfirm?: string }>) => {
        setBotRetry((prev) => ({
            ...prev,
            [id]: { ...({ password: '', code: '' }), ...prev[id], ...patch },
        }));
    };
    const submitBotNodeEnroll = async (id: string, row: BotNodeRow) => {
        const draft = botRetry[id] ?? { password: '', code: '' };
        const adminError = botNodeAdminClientError(draft.adminPassword ?? '', draft.adminPasswordConfirm ?? '', !!row.with_srv, adminText);
        if (adminError) {
            setBotError(adminError);
            return;
        }
        const access = draft.access ?? (row.public ? 'public' : 'private');
        setBotError('');
        setBotBusy(true);
        try {
            await RegisterBotNode({
                id,
                password: draft.password,
                enroll_code: draft.code.trim(),
                hub_url: (draft.hub ?? row.hub_url ?? '').trim(),
                access,
                public_url: access === 'public' ? (draft.publicUrl ?? row.public_url ?? '').trim() : '',
                admin_user: (draft.adminUser ?? row.admin_user ?? 'admin').trim() || 'admin',
                admin_password: draft.adminPassword ?? '',
                admin_password_confirm: draft.adminPasswordConfirm ?? '',
            });
            setBotRetry((prev) => ({ ...prev, [id]: { password: '', code: '' } }));
            await refreshBotNodes();
        } catch (err) {
            if (mountedRef.current) setBotError(err instanceof Error ? err.message : String(err));
        } finally {
            if (mountedRef.current) setBotBusy(false);
        }
    };
    const submitBotNodeAdmin = async (id: string, row: BotNodeRow) => {
        const draft = botRetry[id] ?? { password: '', code: '' };
        const adminError = botNodeAdminClientError(draft.adminPassword ?? '', draft.adminPasswordConfirm ?? '', !!row.with_srv, adminText);
        if (adminError) {
            setBotError(adminError);
            return;
        }
        setBotError('');
        setBotBusy(true);
        try {
            await InitBotNodeAdmin({
                id,
                password: draft.password,
                admin_user: (draft.adminUser ?? row.admin_user ?? 'admin').trim() || 'admin',
                admin_password: draft.adminPassword ?? '',
                admin_password_confirm: draft.adminPasswordConfirm ?? '',
            });
            setBotRetry((prev) => ({ ...prev, [id]: { password: '', code: '' } }));
            await refreshBotNodes();
        } catch (err) {
            if (mountedRef.current) setBotError(err instanceof Error ? err.message : String(err));
        } finally {
            if (mountedRef.current) setBotBusy(false);
        }
    };
    const submitBotNodeUpgrade = async (id: string) => {
        if (!botUpgradePassword) {
            setBotUpgradeError(tailText(lang ?? '', 'Enter the SSH password first', '请填写 SSH 密码'));
            return;
        }
        setBotError('');
        setBotUpgradeError('');
        setBotBusy(true);
        try {
            await UpgradeBotNode({
                id,
                password: botUpgradePassword,
            });
            if (mountedRef.current) {
                setBotUpgradeOpenId('');
                setBotUpgradePassword('');
                setBotUpgradeError('');
            }
            await refreshBotNodes();
        } catch (err) {
            if (mountedRef.current) setBotUpgradeError(err instanceof Error ? err.message : String(err));
        } finally {
            if (mountedRef.current) setBotBusy(false);
        }
    };
    /** Key of the deploy-record value currently showing the copied feedback. */
    const [deployCopiedKey, setDeployCopiedKey] = useState('');
    const deployCopyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
    useEffect(() => () => {
        if (deployCopyTimer.current) clearTimeout(deployCopyTimer.current);
    }, []);
    const copyDeployText = async (key: string, text: string) => {
        let copied = false;
        try {
            copied = await ClipboardSetText(text) !== false;
        } catch {
            copied = false;
        }
        if (!copied || !mountedRef.current) return;
        setDeployCopiedKey(key);
        if (deployCopyTimer.current) clearTimeout(deployCopyTimer.current);
        deployCopyTimer.current = setTimeout(() => {
            if (mountedRef.current) setDeployCopiedKey('');
        }, 2000);
    };
    /** Trailing copy affordance for a deploy-record value (URL / ID / credentials). */
    const deployCopyButton = (key: string, text: string) => (
        <button
            type="button"
            className="utilities-deploy-copy"
            data-copied={deployCopiedKey === key ? 'true' : undefined}
            onClick={() => { void copyDeployText(key, text); }}
        >
            {deployCopiedKey === key ? t.browserExtensionCopied : t.browserExtensionCopy}
        </button>
    );
    if (view === 'bot-node') {
        return (
            <div className="utilities-page utilities-deploy" data-testid="bot-node-panel" data-mode={mode}>
                <div className="utilities-page__header utilities-deploy__header">
                    <button type="button" className="utilities-deploy__back" onClick={() => setView('home')} disabled={botBusy}>
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M14 6l-6 6 6 6" /></svg>
                        {t.back}
                    </button>
                    <div className="utilities-deploy__hero">
                        <span className="utilities-deploy__hero-icon" aria-hidden="true"><ToolCardIcon kind="node" /></span>
                        <div className="utilities-deploy__hero-text">
                            <h2 className="utilities-page__title">{t.botNodeCard}</h2>
                            <p className="utilities-page__subtitle">{t.botNodeDesc}</p>
                        </div>
                    </div>
                </div>
                {botError ? <p className="utilities-error" role="alert">{botError}</p> : null}
                <form className="utilities-deploy-card" onSubmit={(event) => { event.preventDefault(); void submitBotNode(); }}>
                    <div className="utilities-deploy-card__head">
                        <span className="utilities-deploy-card__head-icon" aria-hidden="true"><ToolCardIcon kind="node" /></span>
                        <h3 className="utilities-deploy-card__title">{t.deploySectionBot}</h3>
                    </div>
                    <section className="utilities-deploy-group">
                        <div className="utilities-deploy-group__head">
                            <span className="utilities-deploy-group__num" aria-hidden="true">1</span>
                            <h4 className="utilities-deploy-group__title">{t.botNodeGroupTarget}</h4>
                        </div>
                        <div className="utilities-deploy-group__grid utilities-deploy-group__grid--target">
                            <label className="utilities-deploy-field utilities-deploy-field--mono">
                                <span>IP</span>
                                <input className="utilities-input" value={botHost} onChange={(event) => setBotHost(event.target.value)} autoComplete="off" required placeholder={tailText(lang ?? '', 'e.g. 192.168.1.20', '例如 192.168.1.20')} />
                            </label>
                            <label className="utilities-deploy-field utilities-deploy-field--mono">
                                <span>{tailText(lang ?? '', 'SSH port', 'SSH 端口')}</span>
                                <input className="utilities-input" value={botPort} onChange={(event) => setBotPort(event.target.value)} inputMode="numeric" placeholder="22" />
                            </label>
                            <label className="utilities-deploy-field">
                                <span>{tailText(lang ?? '', 'SSH user', 'SSH 用户')}</span>
                                <input className="utilities-input" value={botUser} onChange={(event) => setBotUser(event.target.value)} autoComplete="off" required />
                            </label>
                            <label className="utilities-deploy-field utilities-deploy-field--full">
                                <span>{tailText(lang ?? '', 'SSH password', 'SSH 密码')}</span>
                                <input className="utilities-input" type="password" value={botPassword} onChange={(event) => setBotPassword(event.target.value)} autoComplete="off" required />
                            </label>
                            <div className="utilities-deploy-switches utilities-deploy-field--full">
                                <label className="utilities-deploy-switch">
                                    <input type="checkbox" checked={botSudo} onChange={(event) => setBotSudo(event.target.checked)} />
                                    <span className="utilities-deploy-switch__label">{t.botNodeSudo}</span>
                                </label>
                            </div>
                            <div className="utilities-deploy-field utilities-deploy-field--full">
                                <span>{t.botNodeSrvSource}</span>
                                <div className="utilities-deploy-switches">
                                    <label className="utilities-deploy-switch">
                                        <input type="radio" name="bot-srv-source" checked={botSrvSource === 'auto'} onChange={() => setBotSrvSource('auto')} />
                                        <span className="utilities-deploy-switch__label">{t.botNodeSrvAuto}</span>
                                    </label>
                                    <label className="utilities-deploy-switch">
                                        <input type="radio" name="bot-srv-source" checked={botSrvSource === 'existing'} onChange={() => setBotSrvSource('existing')} disabled={!!botSrvProbe && !botSrvProbe.installed} />
                                        <span className="utilities-deploy-switch__label">{t.botNodeSrvExisting}</span>
                                    </label>
                                    <label className="utilities-deploy-switch">
                                        <input type="radio" name="bot-srv-source" checked={botSrvSource === 'install'} onChange={() => setBotSrvSource('install')} />
                                        <span className="utilities-deploy-switch__label">{t.botNodeSrvInstall}</span>
                                    </label>
                                    <label className="utilities-deploy-switch">
                                        <input type="radio" name="bot-srv-source" checked={botSrvSource === 'none'} onChange={() => setBotSrvSource('none')} />
                                        <span className="utilities-deploy-switch__label">{t.botNodeSrvNone}</span>
                                    </label>
                                </div>
                                <p className="utilities-deploy-note">
                                    <button type="button" className="utilities-btn utilities-btn--ghost" onClick={() => { void probeBotNodeSrv(); }} disabled={botSrvProbeBusy}>
                                        {botSrvProbeBusy ? t.botNodeSrvProbing : t.botNodeSrvProbe}
                                    </button>
                                    {botSrvProbe ? <span>{botSrvProbe.installed ? `${t.botNodeSrvFound}${botSrvProbe.version ? ' · ' + botSrvProbe.version : ''}` : t.botNodeSrvMissing}</span> : null}
                                    {botSrvProbeError ? <span role="alert">{botSrvProbeError}</span> : null}
                                </p>
                            </div>
                        </div>
                    </section>
                    <section className="utilities-deploy-group">
                        <div className="utilities-deploy-group__head">
                            <span className="utilities-deploy-group__num" aria-hidden="true">2</span>
                            <h4 className="utilities-deploy-group__title">{t.botNodeGroupAdmin}</h4>
                        </div>
                        <div className="utilities-deploy-group__grid">
                            <label className="utilities-deploy-field">
                                <span>{t.botNodeAdminUser}</span>
                                <input className="utilities-input" value={botAdminUser} onChange={(event) => setBotAdminUser(event.target.value)} autoComplete="off" spellCheck={false} />
                            </label>
                            <label className="utilities-deploy-field">
                                <span>{t.botNodeAdminPassword}</span>
                                <input className="utilities-input" type="password" value={botAdminPassword} onChange={(event) => setBotAdminPassword(event.target.value)} autoComplete="new-password" required placeholder={t.botNodeAdminMinHint.replace('{n}', String(botNeedsSrvAdmin ? 10 : 8))} />
                            </label>
                            <label className="utilities-deploy-field utilities-deploy-field--full">
                                <span>{t.botNodeAdminAgain}</span>
                                <input className="utilities-input" type="password" value={botAdminPasswordConfirm} onChange={(event) => setBotAdminPasswordConfirm(event.target.value)} autoComplete="new-password" required />
                            </label>
                            <p className="utilities-deploy-note utilities-deploy-field--full">{botNeedsSrvAdmin ? t.botNodeAdminHintSrv : t.botNodeAdminHint}</p>
                        </div>
                    </section>
                    <section className="utilities-deploy-group">
                        <div className="utilities-deploy-group__head">
                            <span className="utilities-deploy-group__num" aria-hidden="true">3</span>
                            <h4 className="utilities-deploy-group__title">{t.botNodeGroupRegister}</h4>
                        </div>
                        <div className="utilities-deploy-group__grid">
                            <label className="utilities-deploy-field">
                                <span>{t.botNodeName}</span>
                                <input className="utilities-input" value={botName} onChange={(event) => setBotName(event.target.value)} autoComplete="off" />
                            </label>
                            <label className="utilities-deploy-field utilities-deploy-field--mono">
                                <span>{t.botNodeCode}</span>
                                <input className="utilities-input" value={botCode} onChange={(event) => setBotCode(event.target.value)} autoComplete="off" spellCheck={false} required />
                            </label>
                            <label className="utilities-deploy-field utilities-deploy-field--full">
                                <span>{t.deployBotHubUrl}</span>
                                <input className="utilities-input" value={botHub} onChange={(event) => { setBotHubTouched(true); setBotHub(event.target.value); }} autoComplete="off" spellCheck={false} required placeholder="https://hub.example.com" />
                            </label>
                            <div className="utilities-deploy-access utilities-deploy-field--full" role="radiogroup" aria-label={t.botNodeAccess}>
                                <label className="utilities-deploy-access__card">
                                    <input type="radio" name="bot-node-access" aria-label={t.botNodePrivate} checked={botAccess === 'private'} onChange={() => setBotAccess('private')} />
                                    <span className="utilities-deploy-access__body">
                                        <span className="utilities-deploy-access__title">{t.botNodePrivate}</span>
                                        <span className="utilities-deploy-access__desc">{t.botNodePrivateDesc}</span>
                                    </span>
                                </label>
                                <label className="utilities-deploy-access__card">
                                    <input type="radio" name="bot-node-access" aria-label={t.botNodePublic} checked={botAccess === 'public'} onChange={() => setBotAccess('public')} />
                                    <span className="utilities-deploy-access__body">
                                        <span className="utilities-deploy-access__title">{t.botNodePublic}</span>
                                        <span className="utilities-deploy-access__desc">{t.botNodePublicDesc}</span>
                                    </span>
                                </label>
                            </div>
                            {botAccess === 'public' ? (
                                <label className="utilities-deploy-field utilities-deploy-field--full">
                                    <span>{t.botNodePublicURL}</span>
                                    <input className="utilities-input" value={botPublicURL} onChange={(event) => setBotPublicURL(event.target.value)} autoComplete="off" spellCheck={false} required placeholder="https://desktop.example.com" />
                                </label>
                            ) : null}
                            <p className="utilities-deploy-note utilities-deploy-field--full">{t.botNodeCodeHint}</p>
                        </div>
                    </section>
                    <div className="utilities-deploy-card__actions">
                        <button type="submit" aria-busy={botBusy || undefined} className="utilities-btn utilities-btn--primary utilities-deploy-card__submit" disabled={botBusy}>{botBusy ? t.botNodeWorking : t.botNodeConfirm}</button>
                    </div>
                </form>
                <section className="utilities-deploy-records">
                    <div className="utilities-deploy-records__head">
                        <h3 className="utilities-deploy-records__title">{t.deployRecords}</h3>
                        {botRows.length ? <span className="utilities-deploy-records__count">{botRows.length}</span> : null}
                    </div>
                    {botRows.length === 0 ? (
                        <div className="utilities-deploy-empty">
                            <span className="utilities-deploy-empty__icon" aria-hidden="true"><ToolCardIcon kind="node" /></span>
                            <p>{t.botNodeEmpty}</p>
                        </div>
                    ) : (
                        <ul className="utilities-deploy-records__list" data-testid="bot-node-list">
                            {botRows.map((row) => {
                                const retry = botRetry[row.id] ?? { password: '', code: '' };
                                const canRetry = row.status === 'failed' && !row.node_id;
                                const canInitAdmin = row.status === 'failed' && !!row.node_id && !row.admin_ready;
                                const busyRow = row.status === 'deploying' || row.status === 'registering' || row.status === 'initializing' || row.status === 'upgrading';
                                const canUpgrade = !busyRow && !!row.node_id;
                                const upgradeOpen = canUpgrade && botUpgradeOpenId === row.id;
                                return (
                                    <li key={row.id} className="utilities-deploy-record" data-status={row.status}>
                                        <div className="utilities-deploy-record__head">
                                            <div className="utilities-deploy-record__target">
                                                {row.name ? (
                                                    <>
                                                        <span className="utilities-deploy-record__name">{row.name}</span>
                                                        <span className="utilities-deploy-record__addr">{row.user}@{row.host}:{row.port || 22}</span>
                                                    </>
                                                ) : (
                                                    <span className="utilities-deploy-record__name utilities-deploy-record__name--mono">{row.user}@{row.host}:{row.port || 22}</span>
                                                )}
                                                {row.public ? <span className="utilities-deploy-record__chip">{t.botNodePublic}</span> : <span className="utilities-deploy-record__chip">{t.botNodePrivate}</span>}
                                                {row.with_srv ? <span className="utilities-deploy-record__chip">MaClawSrv</span> : null}
                                                {row.with_srv && row.srv_source ? <span className="utilities-deploy-record__chip">{row.srv_source === 'existing' ? t.botNodeSrvReused : t.botNodeSrvInstalled}{row.srv_version ? ' · ' + row.srv_version : ''}</span> : null}
                                            </div>
                                            <span className="utilities-deploy-record__badge" data-status={row.status}>
                                                <span className="utilities-deploy-record__badge-dot" aria-hidden="true" />
                                                {botNodeStatusText(row, lang)}
                                            </span>
                                        </div>
                                        {row.hub_url || row.node_id || row.admin_user ? (
                                            <dl className="utilities-deploy-record__fields">
                                                {row.hub_url ? (
                                                    <div className="utilities-deploy-record__field">
                                                        <dt>{t.deployBotHubUrl}</dt>
                                                        <dd><code>{row.hub_url}</code>{deployCopyButton(`bot-hub-${row.id}`, row.hub_url)}</dd>
                                                    </div>
                                                ) : null}
                                                {row.public_url ? (
                                                    <div className="utilities-deploy-record__field">
                                                        <dt>{t.botNodePublicURL}</dt>
                                                        <dd><code>{row.public_url}</code>{deployCopyButton(`bot-public-${row.id}`, row.public_url)}</dd>
                                                    </div>
                                                ) : null}
                                                {row.node_id ? (
                                                    <div className="utilities-deploy-record__field">
                                                        <dt>{t.deployBotNodeId}</dt>
                                                        <dd><code>{row.node_id}</code>{deployCopyButton(`bot-id-${row.id}`, row.node_id)}</dd>
                                                    </div>
                                                ) : null}
                                                {row.admin_user ? (
                                                    <div className="utilities-deploy-record__field">
                                                        <dt>{t.deployAdminAccount}</dt>
                                                        <dd><code>{row.admin_user}</code>{row.admin_ready ? <span className="utilities-deploy-record__chip">{t.botNodeAdminReady}</span> : null}</dd>
                                                    </div>
                                                ) : null}
                                            </dl>
                                        ) : null}
                                        {row.message ? <p className="utilities-deploy-record__message">{row.message}</p> : null}
                                        {canRetry ? (
                                            <form className="utilities-deploy-record__retry" onSubmit={(event) => { event.preventDefault(); void submitBotNodeEnroll(row.id, row); }}>
                                                <p className="utilities-deploy-record__retry-note">{t.botNodeRegisterHint}</p>
                                                <div className="utilities-deploy-record__retry-grid">
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.deployBotHubUrl}</span>
                                                        <input className="utilities-input" value={retry.hub ?? row.hub_url ?? ''} autoComplete="off" spellCheck={false} onChange={(event) => patchBotRetry(row.id, { hub: event.target.value })} required />
                                                    </label>
                                                    <div className="utilities-deploy-access utilities-deploy-field--full" role="radiogroup" aria-label={t.botNodeAccess}>
                                                        <label className="utilities-deploy-access__card">
                                                            <input type="radio" name={`bot-retry-access-${row.id}`} aria-label={t.botNodePrivate} checked={(retry.access ?? (row.public ? 'public' : 'private')) === 'private'} onChange={() => patchBotRetry(row.id, { access: 'private' })} />
                                                            <span className="utilities-deploy-access__body">
                                                                <span className="utilities-deploy-access__title">{t.botNodePrivate}</span>
                                                                <span className="utilities-deploy-access__desc">{t.botNodePrivateDesc}</span>
                                                            </span>
                                                        </label>
                                                        <label className="utilities-deploy-access__card">
                                                            <input type="radio" name={`bot-retry-access-${row.id}`} aria-label={t.botNodePublic} checked={(retry.access ?? (row.public ? 'public' : 'private')) === 'public'} onChange={() => patchBotRetry(row.id, { access: 'public' })} />
                                                            <span className="utilities-deploy-access__body">
                                                                <span className="utilities-deploy-access__title">{t.botNodePublic}</span>
                                                                <span className="utilities-deploy-access__desc">{t.botNodePublicDesc}</span>
                                                            </span>
                                                        </label>
                                                    </div>
                                                    <label className="utilities-deploy-field">
                                                        <span>{tailText(lang ?? '', 'SSH password', 'SSH 密码')}</span>
                                                        <input className="utilities-input" type="password" value={retry.password} autoComplete="off" onChange={(event) => patchBotRetry(row.id, { password: event.target.value })} required />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeAdminUser}</span>
                                                        <input className="utilities-input" value={retry.adminUser ?? row.admin_user ?? 'admin'} autoComplete="off" spellCheck={false} onChange={(event) => patchBotRetry(row.id, { adminUser: event.target.value })} />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeAdminPassword}</span>
                                                        <input className="utilities-input" type="password" value={retry.adminPassword ?? ''} autoComplete="new-password" onChange={(event) => patchBotRetry(row.id, { adminPassword: event.target.value })} required />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeAdminAgain}</span>
                                                        <input className="utilities-input" type="password" value={retry.adminPasswordConfirm ?? ''} autoComplete="new-password" onChange={(event) => patchBotRetry(row.id, { adminPasswordConfirm: event.target.value })} required />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeCode}</span>
                                                        <input className="utilities-input" value={retry.code} autoComplete="off" spellCheck={false} onChange={(event) => patchBotRetry(row.id, { code: event.target.value })} required />
                                                    </label>
                                                    {(retry.access ?? (row.public ? 'public' : 'private')) === 'public' ? (
                                                        <label className="utilities-deploy-field">
                                                            <span>{t.botNodePublicURL}</span>
                                                            <input className="utilities-input" value={retry.publicUrl ?? row.public_url ?? ''} autoComplete="off" spellCheck={false} placeholder="https://desktop.example.com" onChange={(event) => patchBotRetry(row.id, { publicUrl: event.target.value })} required />
                                                        </label>
                                                    ) : null}
                                                </div>
                                                <div className="utilities-deploy-record__retry-actions">
                                                    <button type="submit" aria-busy={botBusy || undefined} className="utilities-btn utilities-btn--primary utilities-deploy-card__submit" disabled={botBusy}>{t.botNodeRegister}</button>
                                                </div>
                                            </form>
                                        ) : null}
                                        {canInitAdmin && !upgradeOpen ? (
                                            <form className="utilities-deploy-record__retry" onSubmit={(event) => { event.preventDefault(); void submitBotNodeAdmin(row.id, row); }}>
                                                <p className="utilities-deploy-record__retry-note">{t.botNodeAdminInitHint}</p>
                                                <div className="utilities-deploy-record__retry-grid">
                                                    <label className="utilities-deploy-field">
                                                        <span>{tailText(lang ?? '', 'SSH password', 'SSH 密码')}</span>
                                                        <input className="utilities-input" type="password" value={retry.password} autoComplete="off" onChange={(event) => patchBotRetry(row.id, { password: event.target.value })} required />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeAdminUser}</span>
                                                        <input className="utilities-input" value={retry.adminUser ?? row.admin_user ?? 'admin'} autoComplete="off" spellCheck={false} onChange={(event) => patchBotRetry(row.id, { adminUser: event.target.value })} />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeAdminPassword}</span>
                                                        <input className="utilities-input" type="password" value={retry.adminPassword ?? ''} autoComplete="new-password" onChange={(event) => patchBotRetry(row.id, { adminPassword: event.target.value })} required />
                                                    </label>
                                                    <label className="utilities-deploy-field">
                                                        <span>{t.botNodeAdminAgain}</span>
                                                        <input className="utilities-input" type="password" value={retry.adminPasswordConfirm ?? ''} autoComplete="new-password" onChange={(event) => patchBotRetry(row.id, { adminPasswordConfirm: event.target.value })} required />
                                                    </label>
                                                </div>
                                                <div className="utilities-deploy-record__retry-actions">
                                                    <button type="submit" aria-busy={botBusy || undefined} className="utilities-btn utilities-btn--primary utilities-deploy-card__submit" disabled={botBusy}>{t.botNodeAdminInit}</button>
                                                </div>
                                            </form>
                                        ) : null}
                                        {upgradeOpen ? (
                                            <form className="utilities-deploy-record__retry" onSubmit={(event) => { event.preventDefault(); void submitBotNodeUpgrade(row.id); }}>
                                                <p className="utilities-deploy-record__retry-note">{t.botNodeUpgradeHint}</p>
                                                {botUpgradeError ? <p className="utilities-error" role="alert">{botUpgradeError}</p> : null}
                                                <div className="utilities-deploy-record__retry-grid">
                                                    <label className="utilities-deploy-field utilities-deploy-field--full">
                                                        <span>{tailText(lang ?? '', 'SSH password', 'SSH 密码')}</span>
                                                        <input className="utilities-input" type="password" value={botUpgradePassword} autoComplete="off" autoFocus onChange={(event) => { setBotUpgradePassword(event.target.value); if (botUpgradeError) setBotUpgradeError(''); }} onKeyDown={(event) => { if (event.key === 'Escape' && !botBusy) { setBotUpgradeOpenId(''); setBotUpgradePassword(''); setBotUpgradeError(''); } }} required />
                                                    </label>
                                                </div>
                                                <div className="utilities-deploy-record__retry-actions">
                                                    <button type="button" className="utilities-btn utilities-btn--ghost" disabled={botBusy} onClick={() => { setBotUpgradeOpenId(''); setBotUpgradePassword(''); setBotUpgradeError(''); }}>{t.cancel}</button>
                                                    <button type="submit" aria-busy={botBusy || undefined} className="utilities-btn utilities-btn--primary utilities-deploy-card__submit" disabled={botBusy}>{t.botNodeUpgradeConfirm}</button>
                                                </div>
                                            </form>
                                        ) : null}
                                        {!busyRow ? (
                                            <div className="utilities-deploy-record__footer">
                                                {canUpgrade ? (
                                                    <button
                                                        type="button"
                                                        className="utilities-btn utilities-btn--ghost utilities-deploy-record__remove"
                                                        aria-expanded={upgradeOpen}
                                                        disabled={botBusy}
                                                        onClick={() => {
                                                            setBotError('');
                                                            setBotUpgradeError('');
                                                            if (botUpgradeOpenId === row.id) {
                                                                setBotUpgradeOpenId('');
                                                                setBotUpgradePassword('');
                                                            } else {
                                                                setBotUpgradeOpenId(row.id);
                                                                setBotUpgradePassword('');
                                                            }
                                                        }}
                                                    >
                                                        {t.botNodeUpgrade}
                                                    </button>
                                                ) : null}
                                                <button
                                                    type="button"
                                                    className="utilities-btn utilities-btn--quiet-danger utilities-deploy-record__remove"
                                                    disabled={botBusy}
                                                    onClick={() => {
                                                        if (botUpgradeOpenId === row.id) {
                                                            setBotUpgradeOpenId('');
                                                            setBotUpgradePassword('');
                                                            setBotUpgradeError('');
                                                        }
                                                        void ClearBotNodeResult(row.id).then(() => refreshBotNodes());
                                                    }}
                                                >
                                                    {t.delete}
                                                </button>
                                            </div>
                                        ) : null}
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                </section>
            </div>
        );
    }
    if (view === 'hub-deploy') {
        return (
            <div className="utilities-page utilities-deploy" data-testid="hub-deploy-panel" data-mode={mode}>
                <div className="utilities-page__header utilities-deploy__header">
                    <button type="button" className="utilities-deploy__back" onClick={() => setView('home')} disabled={hubBusy}>
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M14 6l-6 6 6 6" /></svg>
                        {t.back}
                    </button>
                    <div className="utilities-deploy__hero">
                        <span className="utilities-deploy__hero-icon" aria-hidden="true"><ToolCardIcon kind="hub" /></span>
                        <div className="utilities-deploy__hero-text">
                            <h2 className="utilities-page__title">{t.hubDeployCard}</h2>
                            <p className="utilities-page__subtitle">{t.hubDeployDesc}</p>
                        </div>
                    </div>
                </div>
                {hubError ? <p className="utilities-error" role="alert">{hubError}</p> : null}
                <form className="utilities-deploy-card" onSubmit={(event) => { event.preventDefault(); void submitHubDeploy(); }}>
                    <div className="utilities-deploy-card__head">
                        <span className="utilities-deploy-card__head-icon" aria-hidden="true"><ToolCardIcon kind="hub" /></span>
                        <h3 className="utilities-deploy-card__title">{t.deploySectionHub}</h3>
                    </div>
                    <div className="utilities-deploy-card__grid">
                        <label className="utilities-deploy-field">
                            <span>IP</span>
                            <input className="utilities-input" value={hubHost} onChange={(event) => setHubHost(event.target.value)} autoComplete="off" required placeholder={tailText(lang ?? '', 'e.g. 192.168.1.20', '例如 192.168.1.20')} />
                        </label>
                        <label className="utilities-deploy-field">
                            <span>{tailText(lang ?? '', 'SSH port', 'SSH 端口')}</span>
                            <input className="utilities-input" value={hubPort} onChange={(event) => setHubPort(event.target.value)} inputMode="numeric" placeholder="22" />
                        </label>
                        <label className="utilities-deploy-field">
                            <span>{tailText(lang ?? '', 'SSH user', 'SSH 用户')}</span>
                            <input className="utilities-input" value={hubUser} onChange={(event) => setHubUser(event.target.value)} autoComplete="off" required />
                        </label>
                        <label className="utilities-deploy-field">
                            <span>{tailText(lang ?? '', 'SSH password', 'SSH 密码')}</span>
                            <input className="utilities-input" type="password" value={hubPassword} onChange={(event) => setHubPassword(event.target.value)} autoComplete="off" required />
                        </label>
                        <label className="utilities-deploy-field utilities-deploy-field--full">
                            <span>{t.hubDeployEmail}</span>
                            <input className="utilities-input" type="email" value={hubEmail} onChange={(event) => setHubEmail(event.target.value)} autoComplete="off" required />
                        </label>
                    </div>
                    <p className="utilities-deploy-note">{t.hubDeployEmailHint}</p>
                    <div className="utilities-deploy-card__actions">
                        <button type="submit" aria-busy={hubBusy || undefined} className="utilities-btn utilities-btn--primary utilities-deploy-card__submit" disabled={hubBusy}>{hubBusy ? t.hubDeployWorking : t.hubDeployConfirm}</button>
                    </div>
                </form>
                <section className="utilities-deploy-records">
                    <div className="utilities-deploy-records__head">
                        <h3 className="utilities-deploy-records__title">{t.deployRecords}</h3>
                        {hubRows.length ? <span className="utilities-deploy-records__count">{hubRows.length}</span> : null}
                    </div>
                    {hubRows.length === 0 ? (
                        <div className="utilities-deploy-empty">
                            <span className="utilities-deploy-empty__icon" aria-hidden="true"><ToolCardIcon kind="hub" /></span>
                            <p>{t.hubDeployEmpty}</p>
                        </div>
                    ) : (
                        <ul className="utilities-deploy-records__list" data-testid="hub-deploy-list">
                            {hubRows.map((row) => {
                                const busyRow = row.status === 'deploying' || row.status === 'registering';
                                const kind = hubDeployStatusKind(row);
                                return (
                                    <li key={row.id} className="utilities-deploy-record" data-status={kind}>
                                        <div className="utilities-deploy-record__head">
                                            <div className="utilities-deploy-record__target">
                                                <span className="utilities-deploy-record__name utilities-deploy-record__name--mono">{row.user}@{row.host}:{row.port || 22}</span>
                                            </div>
                                            <span className="utilities-deploy-record__badge" data-status={kind}>
                                                <span className="utilities-deploy-record__badge-dot" aria-hidden="true" />
                                                {hubDeployStatusText(row)}
                                            </span>
                                        </div>
                                        {row.public_url || row.hub_id || (row.admin_user && row.admin_password) ? (
                                            <dl className="utilities-deploy-record__fields">
                                                {row.public_url ? (
                                                    <div className="utilities-deploy-record__field">
                                                        <dt>{t.deployAccessUrl}</dt>
                                                        <dd><code>{row.public_url}</code>{deployCopyButton(`hub-url-${row.id}`, row.public_url)}</dd>
                                                    </div>
                                                ) : null}
                                                {row.hub_id ? (
                                                    <div className="utilities-deploy-record__field">
                                                        <dt>{t.deployHubId}</dt>
                                                        <dd><code>{row.hub_id}</code>{deployCopyButton(`hub-id-${row.id}`, row.hub_id)}</dd>
                                                    </div>
                                                ) : null}
                                                {row.admin_user && row.admin_password ? (
                                                    <>
                                                        <div className="utilities-deploy-record__field">
                                                            <dt>{t.deployAdminAccount}</dt>
                                                            <dd><code>{row.admin_user}</code>{deployCopyButton(`hub-admin-${row.id}`, row.admin_user)}</dd>
                                                        </div>
                                                        <div className="utilities-deploy-record__field">
                                                            <dt>{t.deployAdminPassword}</dt>
                                                            <dd><code>{row.admin_password}</code>{deployCopyButton(`hub-admin-pass-${row.id}`, row.admin_password)}</dd>
                                                        </div>
                                                    </>
                                                ) : null}
                                            </dl>
                                        ) : null}
                                        {row.message ? <p className="utilities-deploy-record__message">{row.message}</p> : null}
                                        {!busyRow ? (
                                            <div className="utilities-deploy-record__footer">
                                                <button type="button" className="utilities-btn utilities-btn--quiet-danger utilities-deploy-record__remove" onClick={() => { void ClearHubDeployResult(row.id).then(() => refreshHubDeploys()); }}>{t.delete}</button>
                                            </div>
                                        ) : null}
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                </section>
            </div>
        );
    }
    if (view === 'browser-extension') {
        return (
            <div className="utilities-page browser-ext" data-testid="browser-extension-panel" data-mode={mode}>
                <div className="utilities-page__header">
                    <button type="button" className="utilities-link" onClick={() => setView('home')} disabled={browserExtBusy}>{t.back}</button>
                    <h2 className="utilities-page__title">{t.browserExtensionCard}</h2>
                    <p className="utilities-page__subtitle browser-ext__lead">{t.browserExtensionLead}</p>
                </div>
                {browserExtError ? <p className="utilities-error" role="alert">{browserExtError}</p> : null}
                {browserExtGuide ? <p className="browser-ext__guide" data-testid="browser-extension-guide">{browserExtGuide}</p> : null}
                {browserExtBusy ? <p className="browser-ext__working" data-testid="browser-extension-busy">{t.browserExtensionWorking}</p> : null}
                <ul className="browser-ext__list" data-testid="browser-extension-rows">
                    {browserExtRows.map((row) => {
                        const offer = browserExtensionOfferInstall(row);
                        return (
                            <li key={row.browser} className="browser-ext__card" data-testid={`browser-extension-row-${row.browser}`} data-state={row.state}>
                                <span className="browser-ext__mark" data-browser={row.browser} aria-hidden="true">{browserExtensionMark(row.browser)}</span>
                                <div className="browser-ext__body">
                                    <div className="browser-ext__title">
                                        <strong>{browserExtensionName(row.browser)}</strong>
                                        <span className="browser-ext__badge" data-state={row.state}>{browserExtensionBadge(lang, row.state, row.detail)}</span>
                                    </div>
                                    <p className="browser-ext__status">{browserExtensionDetail(lang, row.detail)}</p>
                                </div>
                                <div className="browser-ext__actions">
                                    {offer ? (
                                        <button
                                            type="button"
                                            className="utilities-btn utilities-btn--primary"
                                            data-testid={`browser-extension-install-${row.browser}`}
                                            disabled={browserExtBusy}
                                            onClick={() => { void (offer === 'load' ? showBrowserExtensionLoad(row.browser) : installBrowserExtensions(row.browser)); }}
                                        >
                                            {offer === 'load' ? t.browserExtensionOpenPage : offer === 'again' ? t.browserExtensionInstallAgain : t.browserExtensionInstall}
                                        </button>
                                    ) : null}
                                    {row.state !== 'not-installed' ? (
                                        <button
                                            type="button"
                                            className="utilities-btn utilities-btn--ghost"
                                            data-testid={`browser-extension-remove-${row.browser}`}
                                            disabled={browserExtBusy}
                                            onClick={() => { void removeBrowserExtensions(); }}
                                        >
                                            {t.browserExtensionRemove}
                                        </button>
                                    ) : null}
                                </div>
                            </li>
                        );
                    })}
                </ul>
                {showUnpackedFolder ? (
                    <div className="browser-ext__folder" data-testid="browser-extension-unpacked">
                        <div className="browser-ext__path-line">
                            <code className="browser-ext__path">{browserExtPluginDirectory}</code>
                            <button
                                type="button"
                                className="utilities-btn utilities-btn--ghost browser-ext__copy"
                                data-testid="browser-extension-copy-path"
                                title={t.browserExtensionCopyPathTitle}
                                aria-label={browserExtPathCopied ? t.browserExtensionCopied : t.browserExtensionCopyPathTitle}
                                onClick={() => { void copyBrowserExtensionFolder(); }}
                            >
                                {browserExtPathCopied ? t.browserExtensionCopied : t.browserExtensionCopy}
                            </button>
                        </div>
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--ghost"
                            data-testid="browser-extension-show-folder"
                            onClick={() => { void revealBrowserExtensionFolder(); }}
                        >
                            {t.browserExtensionShowFolder}
                        </button>
                    </div>
                ) : null}
            </div>
        );
    }

    if (view === 'virtual-repository') {
        return <VirtualRepositoryWorkspace isZh={lang || (isZh ? "zh-Hans" : "en")} onBack={() => setView('home')} onOpenCodingTask={onOpenVirtualRepositoryTask} />;
    }

    if (view === 'github-repo-maint') {
        return <GitHubRepoMaintWorkspace lang={lang ?? ''} onBack={() => setView('home')} />;
    }

    if (view === 'mcp-server') {
        return <MCPServerPanel lang={lang ?? ''} onBack={() => setView('home')} />;
    }

    if (view === 'desktop-env') {
        return <DesktopEnvPanel lang={lang ?? ''} onBack={() => setView('home')} />;
    }

    if (view === 'remote-control') {
        return <RemoteControlPanel lang={lang ?? ''} onBack={() => setView('home')} />;
    }

    if (view === 'home') {
        const toolCards: Array<{
            key: string;
            icon: 'survey' | 'meeting' | 'vscode' | 'repository' | 'extension' | 'hub' | 'node' | 'mcp' | 'desktop';
            title: string;
            desc: string;
            cta: string;
            starting?: boolean;
            disabled?: boolean;
            onClick: () => void;
        }> = [
            {
                key: 'mcp-server',
                icon: 'mcp',
                title: t.mcpServerCard,
                desc: t.mcpServerDesc,
                cta: t.open,
                onClick: () => setView('mcp-server'),
            },
            {
                key: 'desktop-env',
                icon: 'desktop',
                title: t.desktopEnvCard,
                desc: t.desktopEnvDesc,
                cta: t.open,
                onClick: () => setView('desktop-env'),
            },
            {
                key: 'remote-control',
                icon: 'desktop',
                title: t.remoteControlCard,
                desc: t.remoteControlDesc,
                cta: t.open,
                onClick: () => setView('remote-control'),
            },
            {
                key: 'hub-deploy',
                icon: 'hub',
                title: t.hubDeployCard,
                desc: t.hubDeployDesc,
                cta: t.open,
                onClick: () => setView('hub-deploy'),
            },
            {
                key: 'virtual-repository',
                icon: 'repository',
                title: t.virtualRepositoryCard,
                desc: t.virtualRepositoryDesc,
                cta: t.open,
                onClick: () => setView('virtual-repository'),
            },
            {
                key: 'github-repo-maint',
                icon: 'repository',
                title: t.githubRepoMaintCard,
                desc: t.githubRepoMaintDesc,
                cta: t.githubRepoMaintOpen,
                onClick: () => setView('github-repo-maint'),
            },
            {
                key: 'survey',
                icon: 'survey',
                title: t.surveyCard,
                desc: t.surveyDesc,
                cta: t.open,
                onClick: () => setView('survey-list'),
            },
            {
                key: 'meeting',
                icon: 'meeting',
                title: t.meetingCard,
                desc: t.meetingDesc,
                cta: meetingStarting ? t.starting : t.start,
                starting: meetingStarting,
                disabled: meetingStarting || !onStartMeetingRecord,
                onClick: () => { void handleMeetingRecord(); },
            },
            {
                key: 'vscode',
                icon: 'vscode',
                title: t.vscodeCard,
                desc: t.vscodeDesc,
                cta: vscodeStarting ? t.starting : t.configureLaunch,
                starting: vscodeStarting,
                disabled: vscodeStarting || vscodeExtStarting,
                onClick: () => { void handleLaunchVSCode(); },
            },
            {
                key: 'browser-extension',
                icon: 'extension',
                title: t.browserExtensionCard,
                desc: t.browserExtensionDesc,
                cta: t.open,
                disabled: browserExtBusy,
                onClick: () => { void openBrowserExtensionView(); },
            },
            {
                key: 'vscode-ext',
                icon: 'vscode',
                title: t.vscodeExtCard,
                desc: t.vscodeExtDesc,
                cta: vscodeExtStarting ? t.starting : t.configureLaunch,
                starting: vscodeExtStarting,
                disabled: vscodeStarting || vscodeExtStarting,
                onClick: () => { void handleLaunchVSCodeExt(); },
            },
            {
                key: 'bot-node',
                icon: 'node',
                title: t.botNodeCard,
                desc: t.botNodeDesc,
                cta: t.open,
                onClick: () => setView('bot-node'),
            },
        ];
        // Shared search + market toolbar for both expert surfaces: the
        // dedicated page title row and the combined view's section heading.
        const expertToolbar = (
            <div className="utilities-experts__toolbar">
                <div className="utilities-experts__search">
                    <ExpertSearchIcon />
                    <input
                        type="search"
                        value={expertSearch}
                        onChange={(event) => setExpertSearch(event.target.value)}
                        placeholder={t.expertSearchPlaceholder}
                        aria-label={t.expertSearchPlaceholder}
                        data-testid="utilities-expert-search"
                    />
                </div>
                <button type="button" className="utilities-btn utilities-experts__market-button" data-testid="utilities-expert-market" onClick={() => { setExpertMarketIntent('market'); setExpertMarketOpen(true); }}>
                    <ExpertMarketIcon />
                    <span>{t.expertMarket}</span>
                </button>
            </div>
        );
        const expertEntryCards = <>
            <button
                type="button"
                className="utilities-expert-card utilities-expert-card--new"
                data-testid="utilities-expert-new-card"
                onClick={() => setExpertEditor({ mode: 'new' })}
            >
                <span className="utilities-expert-card__new-icon" aria-hidden>
                    <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
                        <path d="M8 3.2v9.6M3.2 8h9.6" />
                    </svg>
                </span>
                <span>{t.expertNew}</span>
            </button>
            <button
                type="button"
                className="utilities-expert-card utilities-expert-card--import"
                data-testid="utilities-expert-import"
                onClick={() => { void handleImportExpertPackage(); }}
                disabled={expertPackageBusy}
                aria-busy={expertPackageBusy || undefined}
            >
                <span className="utilities-expert-card__new-icon" aria-hidden>
                    <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M8 2.5v7.5M4.8 7.2 8 10.4l3.2-3.2M3 13h10" />
                    </svg>
                </span>
                <span>{t.expertImport}</span>
            </button>
        </>;
        return (
            <div className="utilities-page" data-testid="utilities-page" data-mode={mode}>
                <div className="utilities-page__header">
                    {/* No in-page H1: the top header already names this page
                        (MaClaw 工具 / MaClaw AI 专家) — a second title read as
                        duplication. Sub-pages keep their own specific titles. */}
                    {mode === 'experts' ? <div className="utilities-page__title-row">{expertToolbar}</div> : null}
                    <p className="utilities-page__subtitle">{t.subtitle}</p>
                    {mode === 'experts' ? <p className="utilities-experts__exchange-hint utilities-page__header-exchange-hint">{t.expertExchangeHint}</p> : null}
                    {showToolSurface && acpStatusLine ? (
                        <p className="utilities-status-chip" data-state={acpState || undefined} data-testid="utilities-acp-status">
                            <span className="utilities-status-chip__dot" aria-hidden />
                            {acpStatusLine}
                        </p>
                    ) : null}
                    {error ? <p className="utilities-error" role="alert">{error}</p> : null}
                    {showToolSurface && vscodeFeedback ? (
                        <LaunchFeedbackPanel
                            feedback={vscodeFeedback}
                            dismissLabel={t.dismiss}
                            onDismiss={() => setVscodeFeedback(null)}
                        />
                    ) : null}
                    {showToolSurface && vscodeInstallPrompt ? (
                        <ConfirmDialog
                            title={t.vscodeMissingTitle}
                            message={t.vscodeMissingMsg}
                            t={(key: string) => (key === 'confirm' ? t.openDownload : t.cancel)}
                            onCancel={() => setVscodeInstallPrompt(null)}
                            onConfirm={() => {
                                const url = vscodeInstallPrompt;
                                setVscodeInstallPrompt(null);
                                try {
                                    BrowserOpenURL(url);
                                } catch {
                                    window.open(url, '_blank', 'noopener');
                                }
                            }}
                        />
                    ) : null}
                </div>
                {showToolSurface ? <div className="utilities-page__grid" data-surface="tools">
                    {toolCards.filter((card) => !isToolDisabledByPolicy(card.key, disabledToolKeys)).map((card) => (
                        <button
                            key={card.key}
                            type="button"
                            className={`utilities-tool-card${card.starting ? ' is-starting' : ''}`}
                            data-testid={`utilities-${card.key}-card`}
                            disabled={card.disabled || undefined}
                            aria-busy={card.starting || undefined}
                            aria-label={`${card.title}：${card.desc}。${card.cta}`}
                            title={card.desc}
                            onClick={card.onClick}
                        >
                            <div className="utilities-tool-card__icon" aria-hidden><ToolCardIcon kind={card.icon} /></div>
                            <div className="utilities-tool-card__body">
                                <div className="utilities-tool-card__title">{card.title}</div>
                                <div className="utilities-tool-card__desc">{card.desc}</div>
                            </div>
                            <span className="utilities-tool-card__cta">{card.cta}<ToolCardCtaArrow /></span>
                        </button>
                    ))}
                </div> : null}
                {showExpertSurface ? <div className="utilities-experts" data-testid="utilities-experts-section" data-surface="experts">
                    {mode !== 'experts' ? <div className="utilities-experts__heading">
                        <div className="utilities-experts__title-row">
                            <h2 className="utilities-experts__title">{t.expertsTitle}</h2>
                            {expertToolbar}
                        </div>
                        <p className="utilities-experts__subtitle">{t.expertsSubtitle}</p>
                        <p className="utilities-experts__exchange-hint">{t.expertExchangeHint}</p>
                    </div> : null}
                    {/* Topmost row: the HubCenter-administered category chips
                        (全部 / taxonomy names / 其它). Hidden entirely until the
                        taxonomy loads so an unconfigured deployment keeps today's
                        single source-filter row. */}
                    {expertCategoryNames.length > 0 ? <div className="utilities-experts__filters utilities-experts__filters--category" role="group" aria-label={t.expertCategoryLabel}>
                        <button
                            type="button"
                            className={`utilities-experts__filter${expertCategoryFilter === 'all' ? ' is-active' : ''}`}
                            data-testid="utilities-expert-category-all"
                            aria-pressed={expertCategoryFilter === 'all'}
                            onClick={() => setExpertCategoryFilter('all')}
                        >{t.expertFilterAll}</button>
                        {expertCategoryNames.filter(name => name !== EXPERT_CATEGORY_OTHER_LABEL).map(name => (
                            <button
                                key={name}
                                type="button"
                                className={`utilities-experts__filter${expertCategoryFilter === name ? ' is-active' : ''}`}
                                data-testid={`utilities-expert-category-${name}`}
                                aria-pressed={expertCategoryFilter === name}
                                onClick={() => setExpertCategoryFilter(name)}
                            >{name}</button>
                        ))}
                        <button
                            type="button"
                            className={`utilities-experts__filter${expertCategoryFilter === EXPERT_CATEGORY_OTHER ? ' is-active' : ''}`}
                            data-testid="utilities-expert-category-other"
                            aria-pressed={expertCategoryFilter === EXPERT_CATEGORY_OTHER}
                            onClick={() => setExpertCategoryFilter(EXPERT_CATEGORY_OTHER)}
                        >{t.expertCategoryOther}</button>
                    </div> : null}
                    <div className="utilities-experts__filters" role="group" aria-label={t.expertFilterLabel}>
                        {([
                            ['all', t.expertFilterAll],
                            ['system', t.expertFilterSystem],
                            ['custom', t.expertFilterCustom],
                        ] as const).map(([key, label]) => (
                            <button
                                key={key}
                                type="button"
                                className={`utilities-experts__filter${expertFilter === key ? ' is-active' : ''}`}
                                data-testid={`utilities-expert-filter-${key}`}
                                aria-pressed={expertFilter === key}
                                onClick={() => setExpertFilter(key)}
                            >{label}</button>
                        ))}
                    </div>
                    <div className="utilities-experts__grid" ref={expertGridRef}>
						{pageIndustry.map((expert) => {
							const installed = !!expert.industry_installed;
							const autoInstalling = !!expert.industry_auto_installing;
							const autoInstallFailed = !!expert.industry_auto_install_failed;
							const purchaseRequired = !!expert.industry_purchase_required;
							return (
								<div key={`managed-${expert.industry_asset_id}`} className={`utilities-expert-card utilities-expert-card--industry${installed ? '' : ' utilities-expert-card--industry-placeholder'}`} data-testid={`utilities-industry-expert-card-${expert.industry_asset_id}`}>
									{installed ? <button type="button" className="utilities-expert-card__main" aria-label={expert.name} title={t.expertOpenHint} onClick={() => onOpenExpert?.(expert)}>
										<ExpertCardSummary expert={expert} badge={t.expertBadgeIndustry} />
										<span className="utilities-expert-card__cta">{t.expertOpen}<ToolCardCtaArrow /></span>
									</button> : <div className="utilities-expert-card__main utilities-expert-card__main--disabled">
										<ExpertCardSummary expert={expert} badge={t.expertBadgeIndustry} />
									</div>}
									{installed ? null : autoInstalling ? <div className="utilities-expert-card__industry-install utilities-expert-card__industry-install--pending" role="status">{tailText(lang ?? "", 'Installing automatically…', '正在自动安装…')}</div> : autoInstallFailed ? <button type="button" className="utilities-expert-card__industry-install" disabled={expertActionBusy} onClick={() => { void handlePurchaseAndInstallManagedIndustryExpert(expert); }}>{expertActionBusy ? (tailText(lang ?? "", 'Working…', '处理中…')) : (tailText(lang ?? "", 'Retry install', '重新安装'))}</button> : purchaseRequired ? <button type="button" className="utilities-expert-card__industry-install" disabled={expertActionBusy} onClick={() => { void handlePurchaseAndInstallManagedIndustryExpert(expert); }}>{expertActionBusy ? (tailText(lang ?? "", 'Working…', '处理中…')) : (tailText(lang ?? "", `Buy & install (${Number(expert.industry_price || 0)} Credits)`, `购买并安装 (${Number(expert.industry_price || 0)} Credits)`))}</button> : null}
								</div>
							);
						})}
                        {pageLocal.map((expert) => (
                            <div key={expert.id} className="utilities-expert-card" data-testid={`utilities-expert-card-${expert.id}`}>
                                <button
                                    type="button"
                                    className="utilities-expert-card__main"
                                    aria-label={expert.name}
                                    title={t.expertOpenHint}
                                    onClick={() => onOpenExpert?.(expert)}
                                >
                                    <ExpertCardSummary
                                        expert={expert}
                                        badge={expert.builtin ? t.expertBadgeSystem : t.expertBadgeCustom}
                                        lineage={expert.optimized_from_id ? {
                                            testId: `utilities-expert-lineage-${expert.id}`,
                                            text: expertNameById.get(expert.optimized_from_id)
                                                ? t.expertOptimizedFrom(expertNameById.get(expert.optimized_from_id) as string)
                                                : t.expertOptimizedFromDeleted,
                                        } : undefined}
                                    />
                                    <span className="utilities-expert-card__cta">{t.expertOpen}<ToolCardCtaArrow /></span>
                                </button>
                                <div className="utilities-expert-card__actions">
                                    <button
                                        type="button"
                                        data-testid={`utilities-expert-edit-${expert.id}`}
                                        className="utilities-expert-card__action"
                                        onClick={() => setExpertEditor({ mode: 'edit', expert })}
                                    >{t.expertEdit}</button>
                                    {expert.about ? (
                                        <button
                                            type="button"
                                            data-testid={`utilities-expert-about-${expert.id}`}
                                            className="utilities-expert-card__action"
                                            onClick={() => setExpertAboutTarget(expert)}
                                        >{t.expertAbout}</button>
                                    ) : null}
                                    {expert.builtin ? (
                                        <button
                                            type="button"
                                            data-testid={`utilities-expert-reset-${expert.id}`}
                                            className="utilities-expert-card__action"
                                            disabled={expertActionBusy}
                                            onClick={() => setExpertResetTarget(expert)}
                                        >{t.expertResetDefault}</button>
                                    ) : (
                                        <>
                                            <button
                                                type="button"
                                                data-testid={`utilities-expert-export-${expert.id}`}
                                                className="utilities-expert-card__action"
                                                disabled={expertPackageBusy}
                                                onClick={() => { void handleExportExpertPackage(expert); }}
                                            >{t.expertExport}</button>
                                            {expertMarketUploads[expert.id] ? expertMarketUploads[expert.id].status === 'unlisted' ? (
                                                <span className="utilities-expert-card__state" data-testid={`utilities-expert-unlisted-${expert.id}`}>
                                                    {tailText(lang ?? "", 'Unlisted', '已下架')}
                                                </span>
                                            ) : ['pending_review', 'approved', 'listed', 'rejected'].includes(expertMarketUploads[expert.id].status) ? (
                                                <button
                                                    type="button"
                                                    data-testid={`utilities-expert-unlist-${expert.id}`}
                                                    className="utilities-expert-card__action"
                                                    disabled={expertPackageBusy}
                                                    onClick={() => { void handleWithdrawExpertMarketListing(expert); }}
                                                >{tailText(lang ?? "", 'Unlist', '下架')}</button>
                                            ) : expertMarketUploads[expert.id].status === 'shared' || expertMarketUploads[expert.id].visibility === 'users' ? (
                                                <button
                                                    type="button"
                                                    data-testid={`utilities-expert-delete-share-${expert.id}`}
                                                    className="utilities-expert-card__action utilities-expert-card__action--danger"
                                                    disabled={expertPackageBusy}
                                                    onClick={() => { void handleDeletePrivateExpertMarketListing(expert); }}
                                                >{tailText(lang ?? "", 'Delete share', '删除指定分享')}</button>
                                            ) : (
                                                <button
                                                    type="button"
                                                    data-testid={`utilities-expert-delete-private-share-${expert.id}`}
                                                    className="utilities-expert-card__action utilities-expert-card__action--danger"
                                                    disabled={expertPackageBusy}
                                                    onClick={() => { void handleDeletePrivateExpertMarketListing(expert); }}
                                                >{tailText(lang ?? "", 'Delete private share', '删除私有分享')}</button>
                                            ) : (
                                                <button
                                                    type="button"
                                                    data-testid={`utilities-expert-share-${expert.id}`}
                                                    className="utilities-expert-card__action"
                                                    disabled={expertPackageBusy}
                                                    onClick={() => setExpertShareTarget(expert)}
                                                >{tailText(lang ?? "", 'Share', '分享')}</button>
                                            )}
                                            <button
                                                type="button"
                                                data-testid={`utilities-expert-delete-${expert.id}`}
                                                className="utilities-expert-card__action utilities-expert-card__action--danger"
                                                disabled={expertActionBusy}
                                                onClick={() => setExpertDeleteTarget(expert)}
                                            >{t.delete}</button>
                                        </>
                                    )}
                                </div>
                            </div>
                        ))}
                        {expertLibraryEmpty ? <div className="utilities-experts__empty" data-testid="utilities-experts-empty">{t.expertFilterEmpty}</div> : null}
                        {expertEntriesInGrid ? expertEntryCards : null}
                    </div>
                    {expertEntriesInGrid ? null : <div className="utilities-experts__grid utilities-experts__entries">{expertEntryCards}</div>}
                    {expertPageCount > 1 ? <nav className="utilities-experts__pager" aria-label={t.expertPageLabel}>
                        <button type="button" disabled={expertPageIndex <= 1} onClick={() => { setExpertPage(Math.max(1, expertPageIndex - 1)); revealExpertGrid(); }}>{t.expertPagePrev}</button>
                        <span aria-live="polite">{t.expertPageStatus(expertPageIndex, expertPageCount)}</span>
                        <button type="button" disabled={expertPageIndex >= expertPageCount} onClick={() => { setExpertPage(Math.min(expertPageCount, expertPageIndex + 1)); revealExpertGrid(); }}>{t.expertPageNext}</button>
                    </nav> : null}
                </div> : null}
                {expertDeleteTarget ? (
                    <ConfirmDialog
                        title={t.expertDeleteTitle}
                        message={lang === 'zh-Hant'
                            ? `確定刪除專家「${expertDeleteTarget.name}」嗎？此操作無法復原。`
                            : tailText(lang ?? "", `Delete expert "${expertDeleteTarget.name}"? This cannot be undone.`, `确定删除专家「${expertDeleteTarget.name}」吗？此操作无法撤销。`)}
                        t={(key: string) => (key === 'confirm' ? t.delete : t.cancel)}
                        onCancel={() => setExpertDeleteTarget(null)}
                        onConfirm={() => { void handleDeleteExpert(); }}
                    />
                ) : null}
                {expertResetTarget ? (
                    <ConfirmDialog
                        title={t.expertResetTitle}
                        message={lang === 'zh-Hant'
                            ? `恢復「${expertResetTarget.name}」為預設定義？你的自訂修改將被覆蓋。`
                            : tailText(lang ?? "", `Reset "${expertResetTarget.name}" to its default definition? Your customizations will be overwritten.`, `恢复「${expertResetTarget.name}」为默认定义？你的自定义修改将被覆盖。`)}
                        t={(key: string) => (key === 'confirm' ? t.expertResetDefault : t.cancel)}
                        onCancel={() => setExpertResetTarget(null)}
                        onConfirm={() => { void handleResetBuiltinExpert(); }}
                    />
                ) : null}
                {expertEditor ? (
                    <ExpertEditorDialog
                        lang={lang}
                        expert={expertEditor.mode === 'edit' ? expertEditor.expert : null}
                        onClose={() => setExpertEditor(null)}
                        onSaved={(saved) => {
                            setExpertEditor(null);
                            window.dispatchEvent(new CustomEvent('maclaw:expert-updated', { detail: { expert: saved } }));
                            void loadExperts();
                        }}
                    />
                ) : null}
                {expertMarketOpen ? <ExpertMarketDialog lang={lang || 'zh-Hans'} initialTab={expertMarketIntent} onClose={() => { setExpertMarketOpen(false); void loadExpertMarketUploads(); }} onInstalled={(expert) => { adoptInstalledExpert(expert); }} onUninstalled={(expertID) => {
                    // Invalidate a prior ListExperts request before applying the
                    // optimistic removal; otherwise a slow pre-uninstall read
                    // can put the just-removed card back on this screen.
                    expertsRequestRef.current += 1;
                    if (pendingInstalledExpertRef.current?.item.id === expertID) pendingInstalledExpertRef.current = null;
                    setRevealInstalledExpertId(current => current === expertID ? '' : current);
                    setExperts(current => current.filter(expert => expert.id !== expertID));
                    window.dispatchEvent(new CustomEvent('maclaw:expert-deleted', { detail: { expertId: expertID } }));
                }} onMarketChanged={() => { void loadExpertMarketUploads(); }} /> : null}
                {expertAboutTarget ? (
                    <div className="expert-share-overlay" role="presentation" onClick={(event) => { if (event.target === event.currentTarget) setExpertAboutTarget(null); }}>
                        <section className="expert-share-shell utilities-expert-about" role="dialog" aria-modal="true" aria-label={t.expertAbout}>
                            <header className="expert-share-header">
                                <div><h2>{expertAboutTarget.icon || DEFAULT_EXPERT_ICON} {expertAboutTarget.name}</h2><p>{t.expertAbout}</p></div>
                                <button className="expert-share-close" type="button" aria-label={t.expertAboutClose} onClick={() => setExpertAboutTarget(null)}>×</button>
                            </header>
                            <main className="expert-share-body">
                                <p className="utilities-expert-about__text" data-testid={`utilities-expert-about-text-${expertAboutTarget.id}`}>{expertAboutTarget.about}</p>
                            </main>
                        </section>
                    </div>
                ) : null}
                {expertShareTarget ? <ExpertShareDialog lang={lang || 'zh-Hans'} expert={expertShareTarget} onClose={() => setExpertShareTarget(null)} onSubmitted={(listing) => {
                    const localID = expertShareTarget.id;
                    const listingID = String(listing.id || '').trim();
                    // A just-created listing must suppress Share immediately.
                    // Account refresh remains a reconciliation step only.
                    if (listingID) {
                        // A newly created listing supersedes any earlier
                        // private-share deletion for this local expert. Without
                        // clearing this sentinel, an in-flight account response
                        // could hide the new submission as if it were the old
                        // deleted one.
                        deletedExpertMarketUploadsRef.current.delete(localID);
                        const status = String(listing.status || 'pending_review');
                        const submitted = { id: listingID, status, visibility: String(listing.visibility || (status === 'private' ? 'private' : status === 'shared' ? 'users' : 'public')) };
                        expertMarketUploadOverridesRef.current[localID] = submitted;
                        setExpertMarketUploads(current => ({
                            ...current,
                            [localID]: submitted,
                        }));
                    }
                    void loadExpertMarketUploads();
                }} /> : null}
            </div>
        );
    }

    if (view === 'survey-list') {
        return (
            <div className="utilities-page" data-testid="survey-list-page">
                <div className="utilities-page__header utilities-page__header--row">
                    <div>
                        <button type="button" className="utilities-link" onClick={() => setView('home')}>{t.back}</button>
                        <h1 className="utilities-page__title">{t.surveyCard}</h1>
                    </div>
                    <div className="utilities-actions">
                        <select
                            className="utilities-select"
                            value={statusFilter}
                            onChange={(e) => setStatusFilter(e.target.value as typeof statusFilter)}
                            aria-label={tailText(lang ?? "", 'Status filter', '状态筛选')}
                            data-testid="survey-status-filter"
                        >
                            <option value="all">{tailText(lang ?? "", 'All', '全部状态')}</option>
                            <option value="draft">{tailText(lang ?? "", 'Draft', '草稿')}</option>
                            <option value="published">{tailText(lang ?? "", 'Published', '收集中')}</option>
                            <option value="closed">{tailText(lang ?? "", 'Closed', '已关闭')}</option>
                            <option value="archived">{tailText(lang ?? "", 'Archived', '已归档')}</option>
                        </select>
                        <select
                            className="utilities-select"
                            value={listSort}
                            onChange={(e) => setListSort(e.target.value as SurveyListSort)}
                            aria-label={t.sort}
                            data-testid="survey-list-sort"
                        >
                            <option value="updated_desc">{tailText(lang ?? "", 'Updated ↓', '最近更新')}</option>
                            <option value="updated_asc">{tailText(lang ?? "", 'Updated ↑', '最早更新')}</option>
                            <option value="title_asc">{tailText(lang ?? "", 'Title A→Z', '标题 A→Z')}</option>
                            <option value="title_desc">{tailText(lang ?? "", 'Title Z→A', '标题 Z→A')}</option>
                            <option value="code_asc">{tailText(lang ?? "", 'Code', '短码')}</option>
                        </select>
                        <button type="button" className="utilities-btn" onClick={() => void loadList()} disabled={busy}>{t.refresh}</button>
                        <button
                            type="button"
                            className="utilities-btn"
                            data-testid="survey-help-toggle"
                            aria-expanded={showHelp}
                            aria-controls="survey-help-panel"
                            aria-label={showHelp ? t.hideHelp : t.help}
                            onClick={() => setShowHelp((v) => !v)}
                        >{showHelp ? t.hideHelp : t.help}</button>
                        <button type="button" className="utilities-btn" onClick={toggleSelectAllVisible} disabled={busy || filteredSurveys.length === 0}>{t.selectAll}</button>
                        <button
                            type="button"
                            className="utilities-btn"
                            data-testid="survey-batch-archive"
                            disabled={busy || archivableSelected.length === 0}
                            onClick={() => void batchArchive()}
                        >{t.batchArchive}{archivableSelected.length ? ` (${archivableSelected.length})` : ''}</button>
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--danger"
                            data-testid="survey-batch-delete"
                            disabled={busy || deletableSelected.length === 0}
                            onClick={() => void batchDelete()}
                        >{t.batchDelete}{deletableSelected.length ? ` (${deletableSelected.length})` : ''}</button>
                        <button type="button" className="utilities-btn utilities-btn--primary" onClick={startNewDraft} disabled={busy}>{t.create}</button>
                    </div>
                </div>
                <div className="utilities-search-row">
                    <input
                        className="utilities-search"
                        data-testid="survey-list-search"
                        aria-label={t.search}
                        value={listQuery}
                        onChange={(e) => setListQuery(e.target.value)}
                        placeholder={t.search}
                        spellCheck={false}
                    />
                    {listQuery && (
                        <button type="button" className="utilities-btn" onClick={() => setListQuery('')}>
                            {tailText(lang ?? "", 'Clear', '清除')}
                        </button>
                    )}
                </div>
                {showHelp && <SurveyHelpPanel title={t.help} groups={operatorHelp} />}
                {hubOk === false && <div className="utilities-banner" role="status">{t.hubOffline}</div>}
                {error && <div className="utilities-error" role="alert">{error}</div>}
                {surveys.length === 0 && hubOk !== false && (
                    <div className="utilities-empty utilities-empty--cta" data-testid="survey-list-empty">
                        <p className="utilities-empty__title">{t.empty}</p>
                        <p className="utilities-meta">{t.emptyHint}</p>
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--primary"
                            disabled={busy || !hubOk}
                            onClick={startNewDraft}
                        >{t.create}</button>
                    </div>
                )}
                {surveys.length > 0 && filteredSurveys.length === 0 && (
                    <div className="utilities-empty">{t.noMatch}</div>
                )}
                {copyHint && <p className="utilities-hint" role="status" data-testid="survey-copy-hint">{copyHint}</p>}
                <ul className="utilities-list">
                    {filteredSurveys.map((s) => (
                        <li key={s.id} className="utilities-list-row">
                            <label className="utilities-list-check" onClick={(e) => e.stopPropagation()}>
                                <input
                                    type="checkbox"
                                    checked={selectedIds.includes(s.id)}
                                    onChange={() => toggleSelect(s.id)}
                                    aria-label={`select ${s.title}`}
                                />
                            </label>
                            <button type="button" className="utilities-list-item" onClick={() => void openSurvey(s.id)}>
                                <strong>
                                    {s.title}
                                    <span className={surveyStatusBadgeClass(s.status)} data-testid="survey-status-badge">
                                        {surveyStatusLabel(s.status, (lang || (isZh ? "zh-Hans" : "en")))}
                                    </span>
                                    {deadlineListBadge(s.settings?.deadline, { expired: t.expired, open: t.notExpired }) && (
                                        <span className={`utilities-badge ${isDeadlineExpired(s.settings?.deadline) ? 'utilities-badge--danger' : 'utilities-badge--ok'}`}>
                                            {deadlineListBadge(s.settings?.deadline, { expired: t.expired, open: t.notExpired })}
                                        </span>
                                    )}
                                </strong>
                                <span>
                                    {s.short_code}
                                    {typeof s.question_count === 'number' ? ` · ${s.question_count}${t.questions}` : ''}
                                    {typeof s.binding_count === 'number' ? ` · ${s.binding_count}${t.groups}` : ''}
                                    {typeof s.response_count === 'number' ? ` · ${s.response_count}${t.responsesShort}` : ''}
                                    {(() => {
                                        const badge = formatCompletionBadge(Number(s.response_count) || 0, Number(s.settings?.target_count) || 0);
                                        return badge ? (
                                            <span className="utilities-badge utilities-badge--ok" data-testid="survey-list-completion">
                                                {badge}
                                            </span>
                                        ) : null;
                                    })()}
                                    {s.updated_at ? ` · ${formatUtilitiesDateTime(s.updated_at)}` : ''}
                                </span>
                            </button>
                            <div className="utilities-list-row__actions">
                                <button
                                    type="button"
                                    className="utilities-btn"
                                    title={t.copyCode}
                                    onClick={(e) => {
                                        e.stopPropagation();
                                        void copyText(formatShortCodeForCopy(s.short_code), `${t.copied}: ${formatShortCodeForCopy(s.short_code)}`);
                                    }}
                                >{t.copyCode}</button>
                                <button
                                    type="button"
                                    className="utilities-btn"
                                    title={t.copyCmd}
                                    onClick={(e) => {
                                        e.stopPropagation();
                                        void copyText(formatSurveyIMCommand(s.short_code), `${t.copied}: ${formatSurveyIMCommand(s.short_code)}`);
                                    }}
                                >{t.copyCmd}</button>
                            </div>
                        </li>
                    ))}
                </ul>
            </div>
        );
    }

    if (view === 'survey-results') {
        const count = stats?.response_count ?? responses.length;
        const target = stats?.target_count ?? selected?.settings?.target_count ?? 0;
        const pct = completionPercent(Number(count) || 0, Number(target) || 0);
        const deadline = selected?.settings?.deadline;
        const byQ: any[] = Array.isArray(stats?.by_question) ? stats.by_question : [];
        const bindings = selected?.bindings || [];
        const textQuestions = (selected?.questions || []).filter((q) => q.type === 'text');
        const groupRows = buildGroupBreakdown(responses, bindings, t.p2pUnknown);
        const statusLabel = surveyStatusLabel(selected?.status || '', (lang || (isZh ? "zh-Hans" : "en")));
        return (
            <div className="utilities-page utilities-page--print" data-testid="survey-results-page">
                <header className="utilities-results-header">
                    <div>
                        <button type="button" className="utilities-link utilities-no-print" onClick={() => setView('survey-edit')}>{t.back}</button>
                        <h1 className="utilities-page__title">{selected?.title || t.results}</h1>
                        <div className="utilities-results-header__meta">
                            <span className={surveyStatusBadgeClass(selected?.status || '')}>{statusLabel}</span>
                            <span>{selected?.short_code || '—'}</span>
                            {deadline ? <span>{t.deadline}: {formatUtilitiesDateTime(deadline)}</span> : null}
                        </div>
                    </div>
                    <div className="utilities-results-header__actions utilities-no-print">
                        <button type="button" className="utilities-btn" disabled={busy} onClick={() => void openResults()}>{t.refresh}</button>
                        <button type="button" className="utilities-btn utilities-btn--primary" disabled={busy} aria-busy={busy && exportHint === t.exporting} onClick={() => void exportXlsx(false)}>
                            {busy && exportHint === t.exporting ? t.exporting : t.export}
                        </button>
                    </div>
                </header>
                {error && <div className="utilities-error" role="alert">{error}</div>}
                {copyHint && <p className="utilities-hint" role="status" data-testid="survey-live-hint">{copyHint}</p>}
                <div className="utilities-results-layout">
                <main className="utilities-results-main">
                <section className="utilities-stat-tiles" aria-label={tailText(lang ?? "", 'Collection overview', '回收概览')}>
                    <div className="utilities-stat-tile">
                        <span>{t.count}</span>
                        <strong>{count}</strong>
                    </div>
                    {target > 0 && (
                        <div className="utilities-stat-tile">
                            <span>{t.target}</span>
                            <strong>{target}</strong>
                        </div>
                    )}
                    {pct != null && (
                        <div className="utilities-stat-tile" data-testid="survey-completion-rate">
                            <span>{t.completion}</span>
                            <strong>{pct}%</strong>
                            <div className="utilities-option-bars__track" style={{ marginTop: 6 }}>
                                <div className="utilities-option-bars__fill" style={{ width: `${pct}%` }} />
                            </div>
                        </div>
                    )}
                </section>
                {groupRows.length > 0 && (
                    <div className="utilities-result-block" data-testid="survey-group-breakdown">
                        <h3>{t.byGroup}</h3>
                        <p className="utilities-meta">{t.filterByGroup}</p>
                        <ul className="utilities-option-bars">
                            {groupRows.map((row) => {
                                const active = groupFilter === row.groupId;
                                return (
                                    <li key={row.groupId}>
                                        <button
                                            type="button"
                                            className={`utilities-group-filter-btn${active ? ' is-active' : ''}`}
                                            data-testid={`survey-group-filter-${row.groupId}`}
                                            aria-pressed={active}
                                            onClick={() =>
                                                setGroupFilter((prev) => (prev === row.groupId ? '' : row.groupId))
                                            }
                                        >
                                            <div className="utilities-option-bars__label">
                                                <span>{row.groupName}{active ? ' ✓' : ''}</span>
                                                <span>
                                                    {row.count}
                                                    {responses.length > 0 ? ` (${row.percent.toFixed(0)}%)` : ''}
                                                </span>
                                            </div>
                                            <div className="utilities-option-bars__track">
                                                <div
                                                    className="utilities-option-bars__fill"
                                                    style={{ width: `${Math.min(100, row.percent || 0)}%` }}
                                                />
                                            </div>
                                        </button>
                                    </li>
                                );
                            })}
                        </ul>
                        {groupFilter && (
                            <button
                                type="button"
                                className="utilities-btn"
                                data-testid="survey-group-filter-clear"
                                onClick={() => setGroupFilter('')}
                            >
                                {t.allGroups}
                            </button>
                        )}
                    </div>
                )}
                {byQ.map((q) => {
                    const qid = q.question_id || q.QuestionID;
                    const isText = q.type === 'text';
                    const textRows = isText
                        ? filterTextAnswers(extractTextAnswers(qid, groupScopedResponses), textAnswerQuery)
                        : [];
                    return (
                        <div key={qid} className="utilities-result-block">
                            <h3>{q.title || q.Title || qid}</h3>
                            {(q.options || []).length > 0 && (
                                <ul className="utilities-option-bars">
                                    {(q.options || []).map((o: any) => (
                                        <li key={o.option_id || o.OptionID}>
                                            <div className="utilities-option-bars__label">
                                                <span>{o.label || o.Label}</span>
                                                <span>{o.count ?? 0}{typeof o.percent === 'number' ? ` (${o.percent.toFixed(0)}%)` : ''}</span>
                                            </div>
                                            <div className="utilities-option-bars__track">
                                                <div className="utilities-option-bars__fill" style={{ width: `${Math.min(100, o.percent || 0)}%` }} />
                                            </div>
                                        </li>
                                    ))}
                                </ul>
                            )}
                            {q.type === 'rating' && (
                                <p className="utilities-meta">{tailText(lang ?? "", 'Avg', '平均分')}: {(q.rating_avg ?? 0).toFixed?.(2) ?? q.rating_avg} (n={q.rating_n ?? 0})</p>
                            )}
                            {isText && (
                                <>
                                    <p className="utilities-meta">{t.textAnswers}: {q.text_count ?? textRows.length}</p>
                                    {(q.text_count > 0 || textRows.length > 0 || textAnswerQuery) && (
                                        <div className="utilities-text-answers" data-testid={`survey-text-answers-${qid}`}>
                                            {textQuestions.length > 0 && textQuestions[0]?.id === qid && (
                                                <div className="utilities-search-row">
                                                    <input
                                                        className="utilities-search"
                                                        data-testid="survey-text-answer-search"
                                                        aria-label={t.searchTextAnswers}
                                                        value={textAnswerQuery}
                                                        onChange={(e) => setTextAnswerQuery(e.target.value)}
                                                        placeholder={t.searchTextAnswers}
                                                        spellCheck={false}
                                                    />
                                                </div>
                                            )}
                                            {textRows.length === 0 ? (
                                                <p className="utilities-empty">{tailText(lang ?? "", 'No matching text', '无匹配文本')}</p>
                                            ) : (
                                                <ul className="utilities-text-answer-list">
                                                    {textRows.map((row) => (
                                                        <li key={row.responseId}>
                                                            <span className="utilities-text-answer-list__who">{row.respondent}</span>
                                                            <span className="utilities-text-answer-list__body">{row.text}</span>
                                                            {row.submittedAt && (
                                                                <span className="utilities-meta">{formatUtilitiesDateTime(row.submittedAt)}</span>
                                                            )}
                                                        </li>
                                                    ))}
                                                </ul>
                                            )}
                                        </div>
                                    )}
                                </>
                            )}
                        </div>
                    );
                })}
                </main>
                <aside className="utilities-results-aside">
                    <section className="utilities-results-aside__section">
                        <h2>{tailText(lang ?? "", 'Collection', '收集设置')}</h2>
                        <dl>
                            <div><dt>{t.status}</dt><dd>{statusLabel}</dd></div>
                            <div><dt>{tailText(lang ?? "", 'Anonymous', '匿名')}</dt><dd>{selected?.settings?.anonymous ? (tailText(lang ?? "", 'Yes', '是')) : (tailText(lang ?? "", 'No', '否'))}</dd></div>
                            <div><dt>{tailText(lang ?? "", 'P2P fill', '私聊填写')}</dt><dd>{selected?.settings?.allow_p2p ? (tailText(lang ?? "", 'Allowed', '允许')) : (tailText(lang ?? "", 'Off', '关闭'))}</dd></div>
                        </dl>
                    </section>
                    <section className="utilities-results-aside__section">
                        <h2>{t.bindings} <span>{bindings.length}</span></h2>
                        {bindings.length > 0 ? (
                            <ul className="utilities-results-aside__groups">
                                {bindings.map((binding) => <li key={`${binding.platform}-${binding.group_id}`}>{binding.group_name || binding.group_id}</li>)}
                            </ul>
                        ) : <p className="utilities-meta">{tailText(lang ?? "", 'No groups bound', '尚未绑定群')}</p>}
                    </section>
                    <p className="utilities-meta utilities-export-pii-note" data-testid="survey-export-pii-note">
                        {shouldWarnExportPII(selected?.settings?.anonymous) ? t.exportPiiNote : t.exportAnonNote}
                    </p>
                </aside>
                </div>
                <section className="utilities-responses-section" aria-labelledby="survey-responses-heading">
                <div className="utilities-responses-section__header">
                    <div>
                        <h2 id="survey-responses-heading">{t.responses}</h2>
                        {(optionFilter.qid || optionFilter.oid || responseQuery || groupFilter) && (
                            <p className="utilities-meta">{t.showing} {filteredResponses.length}/{responses.length}</p>
                        )}
                    </div>
                </div>
                <div className="utilities-search-row utilities-no-print">
                    <input
                        className="utilities-search"
                        data-testid="survey-response-search"
                        aria-label={t.searchResponses}
                        value={responseQuery}
                        onChange={(e) => setResponseQuery(e.target.value)}
                        placeholder={t.searchResponses}
                        spellCheck={false}
                    />
                    {choiceFilterOptions.length > 0 && (
                        <select
                            className="utilities-select"
                            data-testid="survey-option-filter"
                            aria-label={t.filterOption}
                            value={optionFilter.qid && optionFilter.oid ? `${optionFilter.qid}::${optionFilter.oid}` : ''}
                            onChange={(e) => {
                                const v = e.target.value;
                                if (!v) {
                                    setOptionFilter({ qid: '', oid: '' });
                                    return;
                                }
                                const [qid, oid] = v.split('::');
                                setOptionFilter({ qid, oid });
                            }}
                        >
                            <option value="">{t.allOptions}</option>
                            {choiceFilterOptions.map((o) => (
                                <option key={`${o.qid}::${o.oid}`} value={`${o.qid}::${o.oid}`}>
                                    {o.qtitle}: {o.olabel}
                                </option>
                            ))}
                        </select>
                    )}
                </div>
                {responses.length === 0 ? (
                    <p className="utilities-empty">{tailText(lang ?? "", 'No responses yet', '暂无答卷')}</p>
                ) : filteredResponses.length === 0 ? (
                    <p className="utilities-empty">{tailText(lang ?? "", 'No responses for this filter', '当前筛选下无答卷')}</p>
                ) : (
                    <div className="utilities-response-cards">
                        {filteredResponses.map((r, i) => {
                            const lines = expandResponseAnswers(qMetaForFilter, r.answers);
                            const displayName = selected?.settings?.anonymous
                                ? (tailText(lang ?? "", 'Anonymous', '匿名'))
                                : (r.respondent_name || r.respondent_key || '—');
                            return (
                                <div key={r.id || i} className="utilities-response-card">
                                    <div className="utilities-response-card__meta">
                                        <strong>{displayName}</strong>
                                        <span>{r.submitted_at ? formatUtilitiesDateTime(r.submitted_at) : '—'}</span>
                                        {r.group_id ? <span>{r.group_id}</span> : null}
                                    </div>
                                    <ul className="utilities-response-card__answers">
                                        {lines.map((line) => (
                                            <li key={line.questionId}>
                                                <span className="utilities-response-card__q">{line.title}</span>
                                                <span className="utilities-response-card__a">{line.display}</span>
                                            </li>
                                        ))}
                                    </ul>
                                </div>
                            );
                        })}
                    </div>
                )}
                </section>
                {exportHint && <p className="utilities-hint utilities-no-print" role="status" data-testid="survey-export-hint">{exportHint}</p>}
                <div className="utilities-actions utilities-results-secondary-actions utilities-no-print">
                    <button
                        type="button"
                        className="utilities-btn"
                        data-testid="survey-copy-summary"
                        disabled={busy}
                        onClick={() => {
                            const summary = buildSurveyShareSummary(
                                {
                                    title: selected?.title,
                                    shortCode: selected?.short_code,
                                    status: selected?.status,
                                    responseCount: Number(count) || 0,
                                    targetCount: Number(target) || 0,
                                    deadline: deadline,
                                    anonymous: selected?.settings?.anonymous,
                                    groups: groupRows.map((g) => ({
                                        groupName: g.groupName,
                                        count: g.count,
                                        percent: g.percent,
                                    })),
                                    questions: byQ.map((q: any) => ({
                                        title: q.title || q.Title || '',
                                        type: q.type,
                                        options: (q.options || []).map((o: any) => ({
                                            label: o.label || o.Label || '',
                                            count: o.count ?? 0,
                                            percent: o.percent,
                                        })),
                                        ratingAvg: q.rating_avg,
                                        ratingN: q.rating_n,
                                        textCount: q.text_count,
                                    })),
                                },
                                (lang || (isZh ? "zh-Hans" : "en")),
                            );
                            void copyText(summary, t.summaryCopied);
                        }}
                    >{t.copySummary}</button>
                    <button
                        type="button"
                        className="utilities-btn"
                        data-testid="survey-print"
                        onClick={() => window.print()}
                    >{t.print}</button>
                    {(optionFilter.qid && optionFilter.oid) || responseQuery || groupFilter ? (
                        <button
                            type="button"
                            className="utilities-btn"
                            data-testid="survey-export-filtered"
                            disabled={busy || filteredResponses.length === 0}
                            onClick={() => void exportXlsx(true)}
                        >
                            {t.exportFiltered} ({filteredResponses.length})
                        </button>
                    ) : null}
                </div>
            </div>
        );
    }

    return (
        <div className={`utilities-page${selected && selected.status !== 'draft' ? ' utilities-page--published' : ''}`} data-testid="survey-edit-page">
            <header className="utilities-survey-editor__header">
                <div>
                    <button type="button" className="utilities-link" onClick={() => { setSelected(null); setView('survey-list'); }}>{t.back}</button>
                    <h1 className="utilities-page__title">{selected?.title || t.create}</h1>
                    {(!selected || selected.status === 'draft') && (
                        <p className="utilities-meta utilities-shortcut-hint" data-testid="survey-shortcut-hint">{t.shortcutSave}</p>
                    )}
                </div>
                <button
                            type="button"
                            className="utilities-btn utilities-btn--ghost"
                            data-testid="survey-help-toggle-edit"
                            aria-expanded={showHelp}
                            aria-controls="survey-help-panel"
                            aria-label={showHelp ? t.hideHelp : t.help}
                    onClick={() => setShowHelp((v) => !v)}
                >{showHelp ? t.hideHelp : t.help}</button>
            </header>
            <div className="utilities-survey-editor__feedback">
                {copyHint && <p className="utilities-hint" role="status">{copyHint}</p>}
                {error && <div className="utilities-error" role="alert">{error}</div>}
            </div>
            {showHelp && <SurveyHelpPanel title={t.help} groups={operatorHelp} />}
            {selected && (
                <p className="utilities-meta utilities-survey-editor__meta">
                    {selected.short_code} · <span className={surveyStatusBadgeClass(selected.status)}>{surveyStatusLabel(selected.status, (lang || (isZh ? "zh-Hans" : "en")))}</span>
                    {selected.settings?.anonymous ? (tailText(lang ?? "", ' · anonymous', ' · 匿名')) : ''}
                    {selected.settings?.deadline
                        ? ` · ${t.deadline} ${formatUtilitiesDateTime(selected.settings.deadline)}`
                        : ''}
                    {selected.settings?.target_count
                        ? ` · ${t.target} ${selected.settings.target_count}`
                        : ''}
                    {' · '}
                    <button
                        type="button"
                        className="utilities-link"
                        onClick={() => void copyText(formatShortCodeForCopy(selected.short_code), `${t.copied}: ${formatShortCodeForCopy(selected.short_code)}`)}
                    >{t.copyCode}</button>
                    {' · '}
                    <button
                        type="button"
                        className="utilities-link"
                        onClick={() => void copyText(formatSurveyIMCommand(selected.short_code), `${t.copied}: ${formatSurveyIMCommand(selected.short_code)}`)}
                    >{t.copyCmd}</button>
                </p>
            )}
            {selected && (
                <div className="utilities-actions utilities-survey-editor__actions" aria-label={tailText(lang ?? "", 'Survey actions', '问卷操作')}>
                    {selected.status === 'draft' && (
                        <button type="button" className="utilities-btn" disabled={busy} aria-busy={busy} onClick={() => void saveDraft()}>{busy ? (tailText(lang ?? "", 'Saving…', '保存中…')) : t.save}</button>
                    )}
                    {selected.status === 'draft' && (
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--primary"
                            data-testid="survey-publish"
                            disabled={busy || !canPublishNow}
                            aria-busy={busy}
                            onClick={() => void publish()}
                        >{busy ? (tailText(lang ?? "", 'Working…', '处理中…')) : t.publish}</button>
                    )}
                    <div className="utilities-survey-editor__secondary-actions">
                        {selected.status === 'published' && <button type="button" className="utilities-btn" disabled={busy} onClick={() => void closeSurvey()}>{t.close}</button>}
                        {selected.status === 'closed' && <button type="button" className="utilities-btn" disabled={busy} onClick={() => void reopenSurvey()}>{t.reopen}</button>}
                        {(selected.status === 'draft' || selected.status === 'closed') && <button type="button" className="utilities-btn" disabled={busy} onClick={() => void archiveSurvey()}>{t.archive}</button>}
                        <button type="button" className="utilities-btn" disabled={busy} onClick={() => void duplicateSurvey()}>{t.duplicate}</button>
                        {(selected.status === 'draft' || selected.status === 'archived') && <button type="button" className="utilities-btn utilities-btn--danger" disabled={busy} onClick={() => void deleteSurvey()}>{t.delete}</button>}
                        {selected.status === 'published' && <button type="button" className="utilities-btn" disabled={busy} onClick={() => void announce()}>{t.announce}</button>}
                        <button type="button" className="utilities-btn" disabled={busy} onClick={() => void openResults()}>{t.results}</button>
                        <button type="button" className="utilities-btn" disabled={busy} onClick={() => void exportXlsx(false)}>{t.export}</button>
                    </div>
                </div>
            )}

            {selected?.status === 'draft' && publishChecks.length > 0 && !canPublishNow && (
                <div className="utilities-checklist utilities-survey-editor__checklist" data-testid="survey-publish-checklist" aria-labelledby="survey-publish-checklist-heading">
                    <h3 id="survey-publish-checklist-heading">{t.publishBlocked}</h3>
                    <ul>
                        {publishChecks.filter((c) => !c.ok).map((c) => (
                            <li key={c.id} className={c.ok ? 'ok' : 'bad'}>
                                <span aria-hidden>!</span> {c.label}
                            </li>
                        ))}
                    </ul>
                </div>
            )}

            {/* Draft / new survey form */}
            {(!selected || selected.status === 'draft') && (
                <div className="utilities-create-panel utilities-create-panel--wide">
                    <section className="utilities-survey-section utilities-survey-section--details">
                        <div className="utilities-survey-section__heading">
                            <h2>{tailText(lang ?? "", 'Details', '基本信息')}</h2>
                        </div>
                        <div className="utilities-survey-fields">
                            <label>{tailText(lang ?? "", 'Title', '标题')}<input value={draftTitle} onChange={(e) => setDraftTitle(e.target.value)} /></label>
                            <label>{tailText(lang ?? "", 'Description', '说明')}<input value={draftDesc} onChange={(e) => setDraftDesc(e.target.value)} /></label>
                        </div>
                    </section>
                    <section className="utilities-survey-section">
                        <div className="utilities-survey-section__heading">
                            <h2>{tailText(lang ?? "", 'Collection settings', '收集设置')}</h2>
                        </div>
                        <div className="utilities-survey-settings">
                            <label className="utilities-check">
                                <input type="checkbox" checked={draftAnonymous} onChange={(e) => setDraftAnonymous(e.target.checked)} disabled={!!selected && selected.status !== 'draft'} />
                                {tailText(lang ?? "", 'Anonymous (locked after publish)', '匿名收集（发布后不可改）')}
                            </label>
                            <label className="utilities-check">
                                <input type="checkbox" checked={draftAllowUpdate} onChange={(e) => setDraftAllowUpdate(e.target.checked)} />
                                {tailText(lang ?? "", 'Allow update after submit', '允许修改已提交答卷')}
                            </label>
                            <label className="utilities-check">
                                <input type="checkbox" data-testid="survey-allow-p2p" checked={draftAllowP2P} onChange={(e) => setDraftAllowP2P(e.target.checked)} />
                                {t.allowP2P}
                            </label>
                        </div>
                        <div className="utilities-survey-fields utilities-survey-fields--schedule">
                            <div className="utilities-schedule-field utilities-schedule-field--deadline">
                                <label htmlFor="survey-deadline">{t.deadline}</label>
                                <span className="utilities-deadline-control">
                                    <input
                                        id="survey-deadline"
                                        type="datetime-local"
                                        value={draftDeadlineLocal}
                                        onChange={(e) => setDraftDeadlineLocal(e.target.value)}
                                    />
                                    {draftDeadlineLocal && (
                                        <button type="button" className="utilities-btn utilities-btn--ghost utilities-deadline-clear" onClick={() => setDraftDeadlineLocal('')}>
                                            {tailText(lang ?? "", 'Clear', '清除')}
                                        </button>
                                    )}
                                </span>
                                <span className="utilities-meta">{tailText(lang ?? "", 'Empty = no deadline; checked on submit only', '留空表示不截止；仅在提交时校验')}</span>
                            </div>
                            <label>{t.target}
                                <input
                                    type="number"
                                    min={0}
                                    placeholder={tailText(lang ?? "", '0 = hide completion %', '0 表示不展示完成率')}
                                    value={draftTargetCount}
                                    onChange={(e) => setDraftTargetCount(e.target.value)}
                                />
                            </label>
                        </div>
                    </section>

                    <section className="utilities-survey-section utilities-survey-section--questions">
                    <div className="utilities-survey-section__heading">
                        <h2>{tailText(lang ?? "", 'Questions', '题目')} <span>{editQuestions.length}</span></h2>
                        <div className="utilities-actions utilities-question-add-actions">
                            <button type="button" className="utilities-btn" aria-label={tailText(lang ?? "", 'Add single-choice question', '添加单选题')} onClick={() => setEditQuestions((prev) => [...prev, createEmptyQuestion('single_choice', prev)])}>+ {tailText(lang ?? "", 'Choice', '单选')}</button>
                            <button type="button" className="utilities-btn" aria-label={tailText(lang ?? "", 'Add text question', '添加文本题')} onClick={() => setEditQuestions((prev) => [...prev, createEmptyQuestion('text', prev)])}>+ {tailText(lang ?? "", 'Text', '文本')}</button>
                            <button type="button" className="utilities-btn" aria-label={tailText(lang ?? "", 'Add rating question', '添加评分题')} onClick={() => setEditQuestions((prev) => [...prev, createEmptyQuestion('rating', prev)])}>+ {tailText(lang ?? "", 'Rating', '评分')}</button>
                            <button type="button" className="utilities-btn" aria-label={tailText(lang ?? "", 'Add multiple-choice question', '添加多选题')} onClick={() => setEditQuestions((prev) => [...prev, createEmptyQuestion('multi_choice', prev)])}>+ {tailText(lang ?? "", 'Multiple', '多选')}</button>
                        </div>
                    </div>
                    <div className="utilities-question-list">
                    {editQuestions.map((q, qi) => (
                        <div key={q.id} className="utilities-q-card" data-testid={`survey-q-${qi}`}>
                            <div className="utilities-q-card__row">
                                <div className="utilities-q-card__identity">
                                    <strong>Q{qi + 1}</strong>
                                    <label className="utilities-inline-field">{tailText(lang ?? "", 'Type', '题型')}
                                        <select
                                            value={q.type}
                                            aria-label={tailText(lang ?? "", `Question ${qi + 1} type`, `第 ${qi + 1} 题类型`)}
                                            onChange={(e) => {
                                                const type = e.target.value as EditorQuestion['type'];
                                                const next = createEmptyQuestion(type, editQuestions.filter((_, i) => i !== qi), { title: q.title });
                                                next.id = q.id;
                                                updateQuestion(qi, next);
                                            }}
                                        >
                                            <option value="single_choice">{tailText(lang ?? "", 'Single choice', '单选')}</option>
                                            <option value="multi_choice">{tailText(lang ?? "", 'Multi choice', '多选')}</option>
                                            <option value="text">{tailText(lang ?? "", 'Text', '文本')}</option>
                                            <option value="rating">{tailText(lang ?? "", 'Rating', '评分')}</option>
                                        </select>
                                    </label>
                                    <label className="utilities-check">
                                        <input type="checkbox" checked={q.required} onChange={(e) => updateQuestion(qi, { required: e.target.checked })} />
                                        {tailText(lang ?? "", 'Required', '必填')}
                                    </label>
                                </div>
                                <div className="utilities-q-card__actions">
                                    <button
                                        type="button"
                                        className="utilities-btn"
                                        data-testid={`survey-q-up-${qi}`}
                                        disabled={qi === 0}
                                        title={t.moveUp}
                                        aria-label={`${t.moveUp} Q${qi + 1}`}
                                        onClick={() => setEditQuestions((prev) => moveQuestionAt(prev, qi, -1))}
                                    >↑</button>
                                    <button
                                        type="button"
                                        className="utilities-btn"
                                        data-testid={`survey-q-down-${qi}`}
                                        disabled={qi >= editQuestions.length - 1}
                                        title={t.moveDown}
                                        aria-label={`${t.moveDown} Q${qi + 1}`}
                                        onClick={() => setEditQuestions((prev) => moveQuestionAt(prev, qi, 1))}
                                    >↓</button>
                                    <button
                                        type="button"
                                        className="utilities-btn utilities-btn--quiet-danger"
                                        disabled={editQuestions.length <= 1}
                                        aria-label={`${t.remove} Q${qi + 1}`}
                                        onClick={() => setEditQuestions((prev) => prev.filter((_, i) => i !== qi))}
                                    >{t.remove}</button>
                                </div>
                            </div>
                            <label className="utilities-field-label">{tailText(lang ?? "", 'Title', '题干')}
                                <input required value={q.title} onChange={(e) => updateQuestion(qi, { title: e.target.value })} />
                            </label>
                            {(q.type === 'single_choice' || q.type === 'multi_choice') && (
                                <div className="utilities-opts">
                                    {(q.options || []).map((o, oi) => (
                                        <div key={o.id} className="utilities-opts__row">
                                            <label className="utilities-option-label" htmlFor={`survey-option-${q.id}-${o.id}`}>{tailText(lang ?? "", `Option ${oi + 1}`, `选项 ${oi + 1}`)}</label>
                                            <input id={`survey-option-${q.id}-${o.id}`} required value={o.label} onChange={(e) => updateOption(qi, oi, e.target.value)} />
                                            <div className="utilities-option-actions">
                                                <button
                                                    type="button"
                                                    className="utilities-btn"
                                                    data-testid={`survey-opt-up-${qi}-${oi}`}
                                                    disabled={oi === 0}
                                                    title={t.moveUp}
                                                    aria-label={`${t.moveUp} ${tailText(lang ?? "", 'option', '选项')} ${oi + 1}`}
                                                    onClick={() =>
                                                        updateQuestion(qi, {
                                                            options: moveOptionAt(q.options || [], oi, -1),
                                                        })
                                                    }
                                                >↑</button>
                                                <button
                                                    type="button"
                                                    className="utilities-btn"
                                                    data-testid={`survey-opt-down-${qi}-${oi}`}
                                                    disabled={oi >= (q.options || []).length - 1}
                                                    title={t.moveDown}
                                                    aria-label={`${t.moveDown} ${tailText(lang ?? "", 'option', '选项')} ${oi + 1}`}
                                                    onClick={() =>
                                                        updateQuestion(qi, {
                                                            options: moveOptionAt(q.options || [], oi, 1),
                                                        })
                                                    }
                                                >↓</button>
                                                <button
                                                    type="button"
                                                    className="utilities-btn utilities-btn--quiet-danger"
                                                    disabled={(q.options || []).length <= 2}
                                                    aria-label={`${t.remove} ${tailText(lang ?? "", 'option', '选项')} ${oi + 1}`}
                                                    onClick={() =>
                                                        updateQuestion(qi, {
                                                            options: (q.options || []).filter((_, j) => j !== oi),
                                                        })
                                                    }
                                                >{t.remove}</button>
                                            </div>
                                        </div>
                                    ))}
                                    <button
                                        type="button"
                                        className="utilities-btn utilities-add-option"
                                        aria-label={tailText(lang ?? "", `Add option to question ${qi + 1}`, `为第 ${qi + 1} 题添加选项`)}
                                        onClick={() => {
                                            const options = [...(q.options || [])];
                                            options.push({ id: newOptionId(options), label: '' });
                                            updateQuestion(qi, { options });
                                        }}
                                    >+ {t.addOpt}</button>
                                </div>
                            )}
                            {q.type === 'rating' && (
                                <div className="utilities-rating-fields">
                                    <label className="utilities-inline-number-field">{tailText(lang ?? "", 'Minimum', '最低分')}<input type="number" min={0} step={1} aria-label={tailText(lang ?? "", `Question ${qi + 1} minimum rating`, `第 ${qi + 1} 题最低分`)} value={q.min ?? 1} onChange={(e) => {
                                        const min = Math.max(0, Number(e.target.value) || 0);
                                        updateQuestion(qi, { min, ...(min > (q.max ?? 5) ? { max: min } : {}) });
                                    }} /></label>
                                    <label className="utilities-inline-number-field">{tailText(lang ?? "", 'Maximum', '最高分')}<input type="number" min={q.min ?? 1} step={1} aria-label={tailText(lang ?? "", `Question ${qi + 1} maximum rating`, `第 ${qi + 1} 题最高分`)} value={q.max ?? 5} onChange={(e) => {
                                        const max = Math.max(0, Number(e.target.value) || 0);
                                        updateQuestion(qi, { max, ...(max < (q.min ?? 1) ? { min: max } : {}) });
                                    }} /></label>
                                </div>
                            )}
                            {q.type === 'text' && (
                                <label className="utilities-compact-field">{tailText(lang ?? "", 'Max length', '最大字数')}
                                    <input type="number" min={0} max={10000} step={1} aria-label={tailText(lang ?? "", `Question ${qi + 1} maximum length`, `第 ${qi + 1} 题最大字数`)} value={q.max_length ?? 500} onChange={(e) => updateQuestion(qi, { max_length: Math.min(10000, Math.max(0, Number(e.target.value) || 0)) })} />
                                </label>
                            )}
                        </div>
                    ))}
                    </div>
                    </section>
                    {!selected && (
                        <button type="button" className="utilities-btn utilities-btn--primary" disabled={busy} aria-busy={busy} onClick={() => void createSurvey()}>{busy ? (tailText(lang ?? "", 'Creating…', '创建中…')) : t.create}</button>
                    )}
                </div>
            )}

            {/* Read-only questions when published/closed/archived */}
            {selected && selected.status !== 'draft' && (
                <section className="utilities-survey-readonly" aria-labelledby="survey-questions-heading">
                    <div className="utilities-survey-readonly__header">
                        <div>
                            <h2 id="survey-questions-heading">{tailText(lang ?? "", 'Questions', '题目')}</h2>
                            <p className="utilities-meta">{tailText(lang ?? "", 'This survey is published; questions are locked.', '问卷已发布，题目内容不可修改。')}</p>
                        </div>
                        <span>{selected.questions?.length || 0}</span>
                    </div>
                    <ul className="utilities-list">
                        {(selected.questions || []).map((q, i) => (
                            <li key={q.id} className="utilities-list-item static">
                                <strong>{i + 1}. {q.title}</strong>
                                <span>{q.type}{q.required ? ' *' : ''}</span>
                                {q.options && q.options.length > 0 && (
                                    <div className="utilities-meta" style={{ width: '100%' }}>
                                        {q.options.map((o, j) => `${j + 1}. ${o.label}`).join(' · ')}
                                    </div>
                                )}
                            </li>
                        ))}
                    </ul>
                </section>
            )}

            {selected && (
                <section className="utilities-bindings" aria-labelledby="survey-bindings-heading">
                    <div className="utilities-bindings__header">
                        <div>
                            <h3 id="survey-bindings-heading">{tailText(lang ?? "", 'Group bindings (Lansenger)', '群绑定（蓝信）')}</h3>
                            <p className="utilities-meta">
                                {tailText(lang ?? "", `${selected.bindings?.length || 0} bound; bind at least one group before publishing. Refresh after the bot joins a group.`, `已绑定 ${selected.bindings?.length || 0} 个群；发布前至少需要绑定 1 个群。机器人入群后可点「刷新」更新列表。`)}
                            </p>
                        </div>
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--ghost"
                            disabled={busy || groupsLoading}
                            aria-busy={groupsLoading}
                            data-testid="survey-refresh-groups"
                            onClick={() => void loadBindableGroups()}
                            title={tailText(lang ?? "", 'Reload groups the bot has joined from Lansenger', '从蓝信重新拉取机器人已加入的群')}
                        >
                            {groupsLoading
                                ? (tailText(lang ?? "", 'Refreshing…', '刷新中…'))
                                : (tailText(lang ?? "", 'Refresh groups', '刷新群列表'))}
                        </button>
                    </div>
                    <div className="utilities-bindings__grid">
                        <div className="utilities-bindings__panel">
                            <h4>{tailText(lang ?? "", 'Bound groups', '已绑定群')}</h4>
                            {(selected.bindings || []).length === 0 ? (
                                <p className="utilities-meta utilities-bindings__empty">{tailText(lang ?? "", 'No groups bound yet', '尚未绑定群')}</p>
                            ) : (
                                <ul className="utilities-bindings__list">
                                    {(selected.bindings || []).map((b) => (
                                        <li key={b.platform + b.group_id}>
                                            <span title={b.group_name || b.group_id}>{b.group_name || b.group_id}</span>
                                            {(selected.status === 'draft' || selected.status === 'published') && (
                                                <button type="button" className="utilities-btn utilities-btn--ghost" disabled={busy} onClick={() => void unbindGroup(b.platform, b.group_id)}>{t.unbind}</button>
                                            )}
                                        </li>
                                    ))}
                                </ul>
                            )}
                        </div>
                        <div className="utilities-bindings__panel">
                            <div className="utilities-bindings__available-head">
                                <h4>{tailText(lang ?? "", 'Available groups', '可绑定群')}</h4>
                                <div className="utilities-bindings__available-actions">
                                    <span aria-label={tailText(lang ?? "", 'Available group count', '可绑定群数量')}>{availableGroups.length}</span>
                                    <button
                                        type="button"
                                        className="utilities-btn utilities-btn--ghost utilities-bindings__refresh"
                                        disabled={busy || groupsLoading}
                                        aria-busy={groupsLoading}
                                        data-testid="survey-refresh-groups-inline"
                                        onClick={() => void loadBindableGroups()}
                                        title={tailText(lang ?? "", 'Refresh available groups', '刷新可用群列表')}
                                    >
                                        {groupsLoading ? (tailText(lang ?? "", '…', '…')) : (tailText(lang ?? "", 'Refresh', '刷新'))}
                                    </button>
                                </div>
                            </div>
                            {groupsError ? (
                                <p className="utilities-meta utilities-bindings__empty utilities-bindings__error" role="alert">
                                    {groupsError}
                                    <button
                                        type="button"
                                        className="utilities-link"
                                        disabled={groupsLoading}
                                        onClick={() => void loadBindableGroups()}
                                    >
                                        {tailText(lang ?? "", 'Retry', '重试')}
                                    </button>
                                </p>
                            ) : groupsLoading && groups.length === 0 ? (
                                <p className="utilities-meta utilities-bindings__empty">
                                    {tailText(lang ?? "", 'Loading groups the bot has joined…', '正在拉取机器人已加入的群…')}
                                </p>
                            ) : groups.length === 0 ? (
                                <p className="utilities-meta utilities-bindings__empty">
                                    {tailText(lang ?? "", 'No groups yet. Confirm Lansenger config, bot membership, and group-list API access, then refresh.', '暂无群列表。请确认蓝信已配置、机器人已入群，并开通群列表查询权限，然后点「刷新群列表」。')}
                                </p>
                            ) : (
                                <>
                                    <input
                                        className="utilities-search utilities-bindings__search"
                                        value={groupQuery}
                                        onChange={(e) => setGroupQuery(e.target.value)}
                                        placeholder={tailText(lang ?? "", 'Search groups…', '搜索群名称…')}
                                        aria-label={tailText(lang ?? "", 'Search available groups', '搜索可绑定群')}
                                    />
                                    {availableGroups.length === 0 ? (
                                        <p className="utilities-meta utilities-bindings__empty">{tailText(lang ?? "", 'No matching groups (all bound, or search empty)', '没有匹配的可绑定群（可能已全部绑定，或搜索无结果）')}</p>
                                    ) : (
                                        <ul className="utilities-bindings__list utilities-bindings__list--available">
                                            {availableGroups.map((g) => (
                                                <li key={g.group_id}>
                                                    <span title={`${g.name} (${g.group_id})`}>{g.name || g.group_id}</span>
                                                    <button type="button" className="utilities-btn utilities-btn--primary" disabled={busy || selected.status === 'closed' || selected.status === 'archived'} onClick={() => void bindGroup(g.group_id, g.name)}>{t.bind}</button>
                                                </li>
                                            ))}
                                        </ul>
                                    )}
                                </>
                            )}
                        </div>
                    </div>
                </section>
            )}
        </div>
    );
};

export default UtilitiesPage;

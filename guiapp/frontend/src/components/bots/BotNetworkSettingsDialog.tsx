import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';

/** Desktop egress routes, as Hub stores them (desktop_proxy_mode). */
export type DesktopProxyModeValue = 'proxy' | 'direct' | 'smart' | 'custom' | 'relay';

export const DESKTOP_PROXY_MODES: DesktopProxyModeValue[] = ['proxy', 'direct', 'smart', 'custom', 'relay'];

/** "default" follows the account route, and the account route follows the
 * tenant default. */
export type BotNetworkRouteValue = 'default' | DesktopProxyModeValue;

export const BOT_NETWORK_ROUTES: BotNetworkRouteValue[] = ['default', ...DESKTOP_PROXY_MODES];

export type DesktopProxyModeState = {
    /** The legacy mode string Hub still reports. */
    mode: string;
    /** The route the account chose (or the tenant default it follows). */
    route?: string;
    /** The route in effect right now: a fallback while the person's
     * machine is not running. */
    effective_route?: string;
    /** The account's own choice; "" or "default" follows the tenant default. */
    user_route?: string;
    /** The legacy spelling of user_route, still read from older Hubs. */
    user_mode?: string;
    tenant_default?: string;
    /** The proxy server of the custom route. */
    proxy_url?: string;
    locked: boolean;
    applied?: boolean;
    warning?: string;
    /** True when this desktop is a desktopd the user installed. */
    intranet?: boolean;
};

/** One MBot's own network route and the route in effect for it. */
export type BotNetworkState = {
    bot_id?: string;
    /** This bot's own choice; "" or "default" follows the account. */
    route?: string;
    /** The proxy server of the custom route. */
    proxy_url?: string;
    /** The route in effect for this bot right now. */
    effective_route?: string;
    /** True when this bot drives the account's one desktop. Such a bot
     * follows the account route and cannot have one of its own. */
    shared_desktop?: boolean;
    /** Why this bot's own route is not in effect, when it is not. */
    reason?: string;
    effective_proxy_url?: string;
    /** The route the account uses. */
    account_route?: string;
    tenant_default?: string;
    locked: boolean;
    applied?: boolean;
    warning?: string;
    /** True when the bot runs on a desktopd the user installed. */
    intranet?: boolean;
};

export function normalizeDesktopProxyMode(raw: string | undefined | null): DesktopProxyModeValue {
    const value = String(raw ?? '').trim().toLowerCase();
    if (value === 'proxy' || value === 'always') return 'proxy';
    if (value === 'direct') return 'direct';
    if (value === 'custom') return 'custom';
    if (value === 'relay') return 'relay';
    return 'smart';
}

/** Normalizes a stored route onto the route vocabulary. An empty value and
 * "default" both mean "follow the account (or tenant) default". */
export function normalizeNetworkRoute(raw: string | undefined | null): BotNetworkRouteValue {
    const value = String(raw ?? '').trim().toLowerCase();
    if (value === 'default' || value === 'inherit') return 'default';
    if (value === 'proxy' || value === 'always') return 'proxy';
    if (value === 'direct') return 'direct';
    if (value === 'custom') return 'custom';
    if (value === 'relay') return 'relay';
    return 'smart';
}

/** The route a bot picked itself. An empty value means it follows the
 * account default, which is not the same thing as the smart route. */
export function normalizeBotRoute(raw: string | undefined | null): BotNetworkRouteValue {
    const value = String(raw ?? '').trim().toLowerCase();
    if (value === '' || value === 'default' || value === 'inherit') return 'default';
    return normalizeNetworkRoute(value);
}

/** The route in effect for the account right now. Hub reports it as `mode`:
 * it may be a fallback (the configuration below the relay route) while the
 * person's machine is not running, and it must not be shown as the route the
 * account chose. */
function accountEffectiveRoute(state: DesktopProxyModeState): DesktopProxyModeValue {
    const effective = String(state.effective_route ?? state.mode ?? '').trim().toLowerCase();
    if (effective && effective !== 'default' && effective !== 'inherit') return normalizeDesktopProxyMode(effective);
    const route = String(state.route ?? '').trim().toLowerCase();
    if (route && route !== 'default' && route !== 'inherit') return normalizeDesktopProxyMode(route);
    return 'smart';
}

/** The route the account picked itself, or the one in effect while it
 * follows the tenant default. */
function accountPickedRoute(state: DesktopProxyModeState): DesktopProxyModeValue {
    const tenant = String(state.tenant_default ?? '').trim().toLowerCase();
    const tenantRoute = tenant && tenant !== 'default' && tenant !== 'inherit' ? normalizeDesktopProxyMode(tenant) : 'smart';
    const raw = String(state.user_route ?? state.user_mode ?? '').trim().toLowerCase();
    if (!raw || raw === 'default' || raw === 'inherit') return tenantRoute;
    return normalizeDesktopProxyMode(raw);
}

/** The route the account uses, as the bot section reports it. */
function accountRouteOf(bot: BotNetworkState | null | undefined, state: DesktopProxyModeState): DesktopProxyModeValue {
    const route = String(bot?.account_route ?? '').trim().toLowerCase();
    if (route && route !== 'default' && route !== 'inherit') return normalizeDesktopProxyMode(route);
    return accountEffectiveRoute(state);
}

/** The route in effect for one bot: its own choice, or the account's while it
 * follows the account. */
function botEffectiveRoute(bot: BotNetworkState | null | undefined, state: DesktopProxyModeState): DesktopProxyModeValue {
    const effective = String(bot?.effective_route ?? '').trim().toLowerCase();
    if (effective && effective !== 'default' && effective !== 'inherit') return normalizeDesktopProxyMode(effective);
    return accountRouteOf(bot, state);
}

/** The proxy server URL of the custom route: http or https, a host and a
 * port. Userinfo (http://user:pass@host:port) is allowed. */
export type ProxyUrlError = '' | 'required' | 'invalid' | 'port';

export function validateProxyUrl(raw: string): ProxyUrlError {
    const value = String(raw ?? '').trim();
    if (!value) return 'required';
    let parsed: URL;
    try {
        parsed = new URL(value);
    } catch {
        return 'invalid';
    }
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return 'invalid';
    // The URL parser drops the default port, so read the port off the raw
    // authority: http://proxy:80 carries a port like any other.
    const authority = value.slice(value.indexOf('//') + 2).split(/[/?#]/)[0];
    const hostPort = authority.slice(authority.lastIndexOf('@') + 1);
    const port = hostPort.match(/:(\d+)$/)?.[1];
    if (!port) return 'port';
    const number = Number(port);
    if (!Number.isInteger(number) || number < 1 || number > 65535) return 'port';
    return '';
}

export type BotSettingsTab = 'model' | 'network' | 'computer' | 'desktop' | 'local' | 'tools' | 'voice' | 'motion' | 'notification' | 'experience' | 'permission' | 'im' | 'friends' | 'search' | 'knowledge';

export type BotSettingsTabsLabels = { model: string; network: string; computer: string; desktop?: string; local?: string; tools?: string; voice?: string; motion?: string; notification?: string; experience?: string; permission?: string; im?: string; friends?: string; search?: string; knowledge?: string };

function ModelTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M8 1.8 13.4 4.6v6.8L8 14.2 2.6 11.4V4.6z" />
            <path d="M2.6 4.6 8 7.4l5.4-2.8M8 7.4v6.8" />
        </svg>
    );
}

function NetworkTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M1.8 6.1a9 9 0 0 1 12.4 0" />
            <path d="M4.2 8.7a5.6 5.6 0 0 1 7.6 0" />
            <path d="M6.5 11.3a2.3 2.3 0 0 1 3 0" />
            <circle cx="8" cy="13.6" r="0.7" fill="currentColor" stroke="none" />
        </svg>
    );
}

function ComputerTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <rect x="1.8" y="2.4" width="12.4" height="8.4" rx="1.2" />
            <path d="M5.6 13.6h4.8M8 10.8v2.8" />
        </svg>
    );
}

function DesktopTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <rect x="1.8" y="2.2" width="12.4" height="8.2" rx="1.2" />
            <path d="M5.4 13.6h5.2M8 10.4v3.2" />
            <path d="M5.2 6.4h5.6M8 4.8v3.2" />
        </svg>
    );
}

function LocalTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M2 4.2h4l1.3 1.5H14v6.6a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1z" />
            <path d="M8 7.6v3.6M6.4 9.6 8 11.2l1.6-1.6" />
        </svg>
    );
}

function ToolsTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M6 2.2v2.6M10 2.2v2.6" />
            <rect x="3.2" y="4.6" width="9.6" height="8.6" rx="1.2" />
            <path d="M6.1 8.4h3.8M8 6.6v3.6" />
        </svg>
    );
}

function VoiceTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <rect x="6" y="1.6" width="4" height="7" rx="2" />
            <path d="M3.4 7.6a4.6 4.6 0 0 0 9.2 0" />
            <path d="M8 12.2v2.2" />
        </svg>
    );
}

function NotificationTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M8 1.9a3.9 3.9 0 0 0-3.9 3.9v2.6L2.9 10.6h10.2l-1.2-2.2V5.8A3.9 3.9 0 0 0 8 1.9z" />
            <path d="M6.5 12.4a1.6 1.6 0 0 0 3 0" />
        </svg>
    );
}

function PermissionTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M8 1.8 13 3.6v4c0 3.2-2.1 5.3-5 6.6-2.9-1.3-5-3.4-5-6.6v-4z" />
            <path d="M5.8 8l1.5 1.5L10.5 6" />
        </svg>
    );
}

function IMTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M13.8 7.2c0 3-2.6 5.4-5.8 5.4-.8 0-1.6-.1-2.3-.4L2.2 13.4l1.2-2.7A5.2 5.2 0 0 1 2.2 7.2c0-3 2.6-5.4 5.8-5.4s5.8 2.4 5.8 5.4z" />
            <path d="M5.4 7.2h.1M8 7.2h.1M10.6 7.2h.1" />
        </svg>
    );
}

function MotionTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="8" cy="8" r="2.1" />
            <path d="M1.8 8c1.7-2.6 3.9-3.9 6.2-3.9S12.5 5.4 14.2 8" />
            <path d="M1.8 8c1.7 2.6 3.9 3.9 6.2 3.9s4.5-1.3 6.2-3.9" />
        </svg>
    );
}

function SearchTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="7" cy="7" r="4.6" />
            <path d="M10.4 10.4 14 14" />
        </svg>
    );
}

function KnowledgeTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M3.2 2.4h6.2a2.4 2.4 0 0 1 2.4 2.4v8.8H5.2a2 2 0 0 1-2-2z" />
            <path d="M3.2 2.4v9.2a2 2 0 0 1 2-2h6.6" />
        </svg>
    );
}

function FriendsTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="6" cy="5.2" r="2.3" />
            <path d="M1.8 13.2c.5-2.2 2.1-3.4 4.2-3.4s3.7 1.2 4.2 3.4" />
            <circle cx="11.4" cy="5.8" r="1.7" />
            <path d="M11.6 9.8c1.3.2 2.3 1.1 2.7 2.8" />
        </svg>
    );
}

function ExperienceTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M2 5h12M2 11h12" />
            <circle cx="5.5" cy="5" r="1.7" fill="var(--theme-surface, #fff)" />
            <circle cx="10.5" cy="11" r="1.7" fill="var(--theme-surface, #fff)" />
        </svg>
    );
}

/** Compact secondary pill switcher rendered beneath BotSettingsTabs for merged tab pairs. */
export function BotSubTabs({ active, items, disabled, onSelect }: {
    active: BotSettingsTab;
    items: { id: BotSettingsTab; label: string }[];
    disabled?: boolean;
    onSelect: (tab: BotSettingsTab) => void;
}) {
    const move = (step: number) => {
        const index = items.findIndex(item => item.id === active);
        const next = items[(index + step + items.length) % items.length];
        if (next && next.id !== active) onSelect(next.id);
    };
    return (
        <div
            className="bot-settings-subtabs"
            role="tablist"
            data-testid="bot-settings-subtabs"
            onKeyDown={event => {
                if (disabled) return;
                if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
                event.preventDefault();
                event.stopPropagation();
                move(event.key === 'ArrowRight' ? 1 : -1);
            }}
        >
            {items.map(item => (
                <button
                    key={item.id}
                    type="button"
                    role="tab"
                    aria-selected={active === item.id}
                    tabIndex={active === item.id ? 0 : -1}
                    className={`bot-settings-subtabs__tab${active === item.id ? ' is-active' : ''}`}
                    data-testid={`bot-settings-subtab-${item.id}`}
                    disabled={disabled}
                    onClick={() => { if (active !== item.id) onSelect(item.id); }}
                >
                    {item.label}
                </button>
            ))}
        </div>
    );
}

/** The tab strip shared by the tabs of the Settings dialog. Each tab saves on its own. */
export function BotSettingsTabs({ active, labels, disabled, onSelect }: {
    active: BotSettingsTab;
    labels: BotSettingsTabsLabels;
    disabled?: boolean;
    onSelect: (tab: BotSettingsTab) => void;
}) {
    // Full workspace mode (when merged `experience` is supplied) uses the 9-tab layout:
    //   AI & capabilities: model · tools · search · knowledge
    //   Network & devices: network · computer (computer + desktop)
    //   Security & connect: permission (permission + local) · im (im + friends)
    //   Experience: experience (voice + notification + motion)
    const merged9 = !!labels.experience;
    const isTabSelected = (id: BotSettingsTab): boolean => {
        if (active === id) return true;
        if (!merged9) return false;
        if (id === 'computer' && active === 'desktop') return true;
        if (id === 'permission' && active === 'local') return true;
        if (id === 'im' && active === 'friends') return true;
        return false;
    };
    const groups: { id: BotSettingsTab; icon: ReactNode }[][] = (
        [
            [
                { id: 'model' as BotSettingsTab, icon: <ModelTabIcon /> },
                ...(labels.tools ? [{ id: 'tools' as BotSettingsTab, icon: <ToolsTabIcon /> }] : []),
                ...(labels.search ? [{ id: 'search' as BotSettingsTab, icon: <SearchTabIcon /> }] : []),
                ...(labels.knowledge ? [{ id: 'knowledge' as BotSettingsTab, icon: <KnowledgeTabIcon /> }] : []),
            ],
            [
                { id: 'network' as BotSettingsTab, icon: <NetworkTabIcon /> },
                { id: 'computer' as BotSettingsTab, icon: <ComputerTabIcon /> },
                ...(!merged9 && labels.desktop ? [{ id: 'desktop' as BotSettingsTab, icon: <DesktopTabIcon /> }] : []),
            ],
            [
                ...(labels.permission ? [{ id: 'permission' as BotSettingsTab, icon: <PermissionTabIcon /> }] : []),
                ...(!merged9 && labels.local ? [{ id: 'local' as BotSettingsTab, icon: <LocalTabIcon /> }] : []),
            ],
            [
                ...(labels.im ? [{ id: 'im' as BotSettingsTab, icon: <IMTabIcon /> }] : []),
                ...(!merged9 && labels.friends ? [{ id: 'friends' as BotSettingsTab, icon: <FriendsTabIcon /> }] : []),
                ...(merged9
                    ? [{ id: 'experience' as BotSettingsTab, icon: <ExperienceTabIcon /> }]
                    : [
                        ...(labels.voice ? [{ id: 'voice' as BotSettingsTab, icon: <VoiceTabIcon /> }] : []),
                        ...(labels.motion ? [{ id: 'motion' as BotSettingsTab, icon: <MotionTabIcon /> }] : []),
                        ...(labels.notification ? [{ id: 'notification' as BotSettingsTab, icon: <NotificationTabIcon /> }] : []),
                    ]),
            ],
        ] as { id: BotSettingsTab; icon: ReactNode }[][]
    ).filter(group => group.length > 0);
    const tabs = groups.flat();

    // A tablist is one stop in the tab order; arrow keys move between its tabs.
    // Without this, Tab would stop on both tabs and Left/Right would do nothing,
    // which is what the ARIA tabs pattern promises they won't.
    const activeTabId = tabs.find(tab => isTabSelected(tab.id))?.id ?? active;
    const move = (from: BotSettingsTab, step: number) => {
        const index = tabs.findIndex(tab => tab.id === from);
        const next = tabs[(index + step + tabs.length) % tabs.length];
        if (next && next.id !== activeTabId) onSelect(next.id);
    };

    // 页签切换后把新选中的页签滚回可视区。jsdom 没有实现 scrollIntoView，探测存在再调。
    const tabRefs = useRef(new Map<BotSettingsTab, HTMLButtonElement>());
    useEffect(() => {
        const el = tabRefs.current.get(activeTabId);
        if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }, [activeTabId]);

    return (
        <div
            className="bot-settings-tabs"
            role="tablist"
            data-testid="bot-settings-tabs"
            onKeyDown={event => {
                if (disabled) return;
                if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
                event.preventDefault();
                event.stopPropagation();
                move(activeTabId, event.key === 'ArrowRight' ? 1 : -1);
            }}
        >
            {groups.map((group, groupIndex) => (
                <div key={group[0].id} className="bot-settings-tabs__group" role="presentation">
                    {groupIndex > 0 ? <span className="bot-settings-tabs__sep" aria-hidden="true" /> : null}
                    {group.map(({ id, icon }) => {
                        const selected = isTabSelected(id);
                        return (
                            <button
                                key={id}
                                type="button"
                                role="tab"
                                ref={el => { if (el) tabRefs.current.set(id, el); else tabRefs.current.delete(id); }}
                                aria-selected={selected}
                                // Only the active tab is tabbable, so the strip is a single stop.
                                tabIndex={selected ? 0 : -1}
                                className={`bot-settings-tabs__tab${selected ? ' is-active' : ''}`}
                                data-testid={`bot-settings-tab-${id}`}
                                disabled={disabled}
                                onClick={() => { if (!selected) onSelect(id); }}
                            >
                                {icon}
                                {labels[id]}
                            </button>
                        );
                    })}
                </div>
            ))}
        </div>
    );
}

export type BotNetworkSettingsLabels = {
    heading: string;
    title: string;
    hint: string;
    current: (mode: string) => string;
    modes: Record<DesktopProxyModeValue, { name: string; hint: string }>;
    /** The per-MBot entry that follows the account route. */
    followDefault: { name: string; hint: string };
    locked: string;
    save: string;
    cancel: string;
    close: string;
    /** The per-MBot section. */
    botTitle: string;
    /** Names the bot in the section title: 「本 MBot」 alone cannot say
     * WHICH bot is being configured. Optional — without it (or without a
     * botName) the section falls back to botTitle. */
    botTitleFor?: (name: string) => string;
    botHint: string;
    botCurrent: (mode: string) => string;
    /** Shown instead of the per-MBot choices when the bot drives the
     * account's one desktop and cannot have a route of its own. */
    botShared?: string;
    /** Shown when the desktop host cannot give this MBot a route of its
     * own, so its traffic leaves with the account's. */
    botNotApplied?: string;
    botAccountRoute: (mode: string) => string;
    /** The proxy server of the custom route. */
    proxyUrlLabel: string;
    proxyUrlPlaceholder: string;
    proxyUrlRequired: string;
    proxyUrlInvalid: string;
    proxyUrlPort: string;
    /** Shown when the desktop is one the user installed. */
    intranetHint: string;
    /** Marks the account route list as the DEFAULT the MBots follow.
     * Rendered as a small chip beside the section title in the account
     * variant only; without it no chip renders. */
    defaultMark?: string;
};

type Props = {
    labels: BotNetworkSettingsLabels;
    state: DesktopProxyModeState;
    notice: string;
    saving: boolean;
    noticeTone?: 'success' | 'error';
    tabs?: ReactNode;
    /** 'account' (default) configures the account desktop and renders no
     * per-MBot section — the shared settings surface is account-wide only.
     * 'bot' configures ONE MBot's own route (opened from the bot's row
     * menu) and renders no account section. */
    variant?: 'account' | 'bot';
    /** The bot's display name, shown in the section title. The dialog is
     * opened for the bot the reader has on screen, so the title names it. */
    botName?: string;
    /** This bot's own network view. */
    botState?: BotNetworkState | null;
    botSaving?: boolean;
    botNotice?: string;
    botNoticeTone?: 'success' | 'error';
    onClose: () => void;
    /** The account submit, used by the 'account' variant. */
    onSubmit: (route: DesktopProxyModeValue, proxyUrl: string) => void;
    /** The per-MBot submit, used by the 'bot' variant. */
    onSubmitBot?: (route: BotNetworkRouteValue, proxyUrl: string) => void;
};

/** One radio list of routes, drawn as one inset group: the rows share a
 * single border and are separated by hairlines, and each row carries its
 * description on the same line. The whole row is the control: clicking the
 * description selects it, not just the radio. The group carries the section
 * title as its accessible name — the visible heading above is not
 * programmatically linked to the radios without it. */
function RouteOptionList<T extends string>({ options, selected, disabled, group, testId, groupLabel, onSelect, extra }: {
    options: { value: T; name: string; hint: string }[];
    selected: T;
    disabled: boolean;
    group: string;
    testId: string;
    groupLabel: string;
    onSelect: (value: T) => void;
    extra?: (value: T) => ReactNode;
}) {
    return (
        <div className="bot-net-group" role="radiogroup" aria-label={groupLabel}>
            {options.map(option => (
                <div
                    className={`bot-llm-dialog__option${selected === option.value ? ' is-selected' : ''}${disabled ? ' is-disabled' : ''}`}
                    key={option.value}
                    onClick={() => { if (!disabled) onSelect(option.value); }}
                >
                    <label className="bot-llm-dialog__radio">
                        <input
                            type="radio"
                            name={group}
                            value={option.value}
                            checked={selected === option.value}
                            disabled={disabled}
                            onChange={() => onSelect(option.value)}
                            data-testid={`${testId}-${option.value}`}
                        />
                        <span>{option.name}</span>
                    </label>
                    <p className="bot-llm-dialog__subhint">{option.hint}</p>
                    {extra?.(option.value)}
                </div>
            ))}
        </div>
    );
}

/**
 * The network settings surface, in two variants. 'account' (the settings
 * dialog's network tab) configures how the account's desktop reaches the
 * internet and renders NO per-MBot section — MBot-specific routes live in
 * their own dialog ('bot' variant), opened from the bot's row menu. The
 * switch applies to the running desktop (no restart). A tenant lock shows
 * the forced route with the reason and disables the choice.
 */
export function BotNetworkSettingsDialog({ labels, state, notice, saving, noticeTone = 'error', tabs, variant = 'account', botName, botState, botSaving, botNotice, botNoticeTone = 'error', onClose, onSubmit, onSubmitBot }: Props) {
    const isBot = variant === 'bot';
    const titleId = useId();
    const accountCurrent = accountEffectiveRoute(state);
    const accountPicked = accountPickedRoute(state);
    const [route, setRoute] = useState<DesktopProxyModeValue>(accountPicked);
    const [proxyUrl, setProxyUrl] = useState(String(state.proxy_url ?? ''));
    const [proxyTouched, setProxyTouched] = useState(false);
    const intranet = !!state.intranet;
    const locked = !!state.locked;
    const proxyError = route === 'custom' ? validateProxyUrl(proxyUrl) : '';
    const proxyErrorText = proxyError === 'required' ? labels.proxyUrlRequired : proxyError === 'port' ? labels.proxyUrlPort : labels.proxyUrlInvalid;
    const accountChanged = route !== accountPicked || (route === 'custom' && proxyUrl.trim() !== String(state.proxy_url ?? '').trim());
    const canSave = !saving && !locked && accountChanged;
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !saving && !botSaving });
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!saving && !botSaving) onClose(); } });

    // This MBot's own route. It follows the account until it picks one.
    const botPicked = normalizeBotRoute(botState?.route);
    const [botRoute, setBotRoute] = useState<BotNetworkRouteValue>(botPicked);
    const [botProxyUrl, setBotProxyUrl] = useState(String(botState?.proxy_url ?? ''));
    const [botProxyTouched, setBotProxyTouched] = useState(false);
    const botLocked = !!botState?.locked;
    // A bot that drives the account's one desktop has no route of its own:
    // its traffic leaves with that desktop's.
    const botShared = !!botState?.shared_desktop;
    const botProxyError = botRoute === 'custom' ? validateProxyUrl(botProxyUrl) : '';
    const botProxyErrorText = botProxyError === 'required' ? labels.proxyUrlRequired : botProxyError === 'port' ? labels.proxyUrlPort : labels.proxyUrlInvalid;
    const botChanged = botRoute !== botPicked || (botRoute === 'custom' && botProxyUrl.trim() !== String(botState?.proxy_url ?? '').trim());
    // A route of its own is only in effect when the desktop host could give
    // this bot its own way out. A bot that leaves the machine with the
    // account has none, and the GUI says so instead of claiming otherwise.
    const botRouteNotApplied = botRoute !== 'default' && botState?.applied === false;
    const canSaveBot = !saving && !botSaving && !botLocked && botChanged && !!onSubmitBot;

    // After a save the workspace hands the new values back as props. The
    // local selection follows them, so the box never shows a proxy server
    // the account does not use any more.
    useEffect(() => {
        setRoute(accountPicked);
        setProxyUrl(String(state.proxy_url ?? ''));
        setProxyTouched(false);
    }, [accountPicked, state.proxy_url]);
    useEffect(() => {
        setBotRoute(botPicked);
        setBotProxyUrl(String(botState?.proxy_url ?? ''));
        setBotProxyTouched(false);
    }, [botPicked, botState?.proxy_url]);

    const accountOptions = DESKTOP_PROXY_MODES.map(value => ({ value, name: labels.modes[value].name, hint: labels.modes[value].hint }));
    const botOptions = BOT_NETWORK_ROUTES.map(value => value === 'default'
        ? { value, name: labels.followDefault.name, hint: labels.followDefault.hint }
        : { value, name: labels.modes[value].name, hint: labels.modes[value].hint });

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div
                className="modal-content custom-dialog bot-llm-dialog"
                ref={dialogRef}
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="bot-network-dialog"
                tabIndex={-1}
                {...dialogProps}
            >
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{labels.heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={labels.close} disabled={saving} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
                                <path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                            </svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    {isBot ? (
                        <>
                            <h4 className="bot-llm-dialog__section">
                                <span>{botName && labels.botTitleFor ? labels.botTitleFor(botName) : labels.botTitle}</span>
                                <span className="bot-llm-dialog__status" data-testid="bot-network-bot-current">{labels.botCurrent(labels.modes[botEffectiveRoute(botState, state)].name)}</span>
                            </h4>
                            <p className="bot-llm-dialog__hint">{labels.botHint}</p>
                            {botRouteNotApplied ? <p className="bot-llm-dialog__note" role="status" data-testid="bot-network-bot-not-applied">{labels.botNotApplied ?? labels.botHint}</p> : null}
                            {botShared ? (
                                <p className="bot-llm-dialog__note" role="status" data-testid="bot-network-bot-shared">{labels.botShared ?? labels.botHint}</p>
                            ) : (
                            <RouteOptionList
                                options={botOptions}
                                selected={botRoute}
                                disabled={saving || botSaving || botLocked}
                                group="bot-network-bot-mode"
                                testId="bot-network-bot-mode"
                                groupLabel={botName && labels.botTitleFor ? labels.botTitleFor(botName) : labels.botTitle}
                                onSelect={value => setBotRoute(value)}
                                extra={value => {
                                    // The consequence of following the account
                                    // reads where it belongs: under the
                                    // "follow" row itself, not as another
                                    // line of chrome above the list.
                                    if (value === 'default' && botRoute === 'default') {
                                        return <p className="bot-net-note" data-testid="bot-network-bot-account">{labels.botAccountRoute(labels.modes[accountRouteOf(botState, state)].name)}</p>;
                                    }
                                    if (value === 'custom' && botRoute === 'custom') {
                                        return (
                                            <div className="bot-llm-dialog__fields">
                                                <label className="bot-llm-dialog__label" htmlFor={`${titleId}-bot-proxy`}>{labels.proxyUrlLabel}</label>
                                                <input
                                                    id={`${titleId}-bot-proxy`}
                                                    className="form-input bot-llm-dialog__select"
                                                    type="text"
                                                    value={botProxyUrl}
                                                    placeholder={labels.proxyUrlPlaceholder}
                                                    disabled={saving || botSaving || botLocked}
                                                    onChange={event => { setBotProxyUrl(event.target.value); setBotProxyTouched(true); }}
                                                    onClick={event => event.stopPropagation()}
                                                    data-testid="bot-network-bot-proxy-url"
                                                />
                                                {botProxyTouched && botProxyError ? <p className="bot-llm-dialog__notice" role="alert" data-testid="bot-network-bot-proxy-error">{botProxyErrorText}</p> : null}
                                            </div>
                                        );
                                    }
                                    return null;
                                }}
                            />
                            )}
                            {botLocked ? <p className="bot-llm-dialog__note" role="status" data-testid="bot-network-bot-locked">{labels.locked}</p> : null}
                            {botNotice ? <p className={botNoticeTone === 'success' ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'} role={botNoticeTone === 'success' ? 'status' : 'alert'} data-testid="bot-network-bot-notice">{botNotice}</p> : null}
                        </>
                    ) : (
                        <>
                            <h4 className="bot-llm-dialog__section">
                                <span>{labels.title}{labels.defaultMark ? <span className="bot-net-default-mark">{labels.defaultMark}</span> : null}</span>
                                <span className="bot-llm-dialog__status" data-testid="bot-network-current">{labels.current(labels.modes[accountCurrent].name)}</span>
                            </h4>
                            <p className="bot-llm-dialog__hint">{labels.hint}</p>
                            {intranet ? <p className="bot-llm-dialog__note" data-testid="bot-network-intranet">{labels.intranetHint}</p> : null}
                            <RouteOptionList
                                options={accountOptions}
                                selected={route}
                                disabled={saving || locked}
                                group="bot-network-mode"
                                testId="bot-network-mode"
                                groupLabel={labels.title}
                                onSelect={value => setRoute(value)}
                                extra={value => value === 'custom' && route === 'custom' ? (
                                    <div className="bot-llm-dialog__fields">
                                        <label className="bot-llm-dialog__label" htmlFor={`${titleId}-account-proxy`}>{labels.proxyUrlLabel}</label>
                                        <input
                                            id={`${titleId}-account-proxy`}
                                            className="form-input bot-llm-dialog__select"
                                            type="text"
                                            value={proxyUrl}
                                            placeholder={labels.proxyUrlPlaceholder}
                                            disabled={saving || locked}
                                            onChange={event => { setProxyUrl(event.target.value); setProxyTouched(true); }}
                                            onClick={event => event.stopPropagation()}
                                            data-testid="bot-network-proxy-url"
                                        />
                                        {proxyTouched && proxyError ? <p className="bot-llm-dialog__notice" role="alert" data-testid="bot-network-proxy-error">{proxyErrorText}</p> : null}
                                    </div>
                                ) : null}
                            />
                            {locked ? <p className="bot-llm-dialog__note" role="status" data-testid="bot-network-locked">{labels.locked}</p> : null}
                            {notice ? <p className={noticeTone === 'success' ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'} role={noticeTone === 'success' ? 'status' : 'alert'}>{notice}</p> : null}
                        </>
                    )}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving || botSaving}>{labels.cancel}</button>
                    {isBot ? (
                        // Locked or shared: no route of its own to save. A
                        // permanently dead button next to the lock note is
                        // one more thing to read past.
                        botShared || botLocked ? null : (
                            <button
                                type="button"
                                className="btn-primary"
                                data-testid="bot-network-bot-save"
                                onClick={() => {
                                    if (!canSaveBot) return;
                                    if (botProxyError) { setBotProxyTouched(true); return; }
                                    onSubmitBot?.(botRoute, botRoute === 'custom' ? botProxyUrl.trim() : '');
                                }}
                                disabled={!canSaveBot}
                            >
                                {labels.save}
                            </button>
                        )
                    ) : (
                        <button
                            type="button"
                            className="btn-primary"
                            data-testid="bot-network-save"
                            onClick={() => {
                                if (!canSave) return;
                                if (proxyError) { setProxyTouched(true); return; }
                                onSubmit(route, route === 'custom' ? proxyUrl.trim() : '');
                            }}
                            disabled={!canSave}
                        >
                            {labels.save}
                        </button>
                    )}
                </div>
            </div>
        </div>
    );
}

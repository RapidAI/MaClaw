import { useCallback, useState, useEffect, useRef } from 'react';
import { SIDEBAR_NAV_RAIL_WIDTH } from './sidebarLayout';
import { SystemPopupMenu, type SystemMenuItem } from './SystemPopupMenu';
import type { FavoriteEmployeeSlot } from './FavoriteEmployeeButtons';
import { BotHeadMark, ConnectMenuGitHubIcon, ConnectMenuHardwareIcon, ConnectMenuIMIcon, ConnectMenuMailIcon, SystemIcon, AboutIcon, SkillsIcon, MCPIcon, PluginRailIcon, GossipIcon, RankingIcon, MobileDocsIcon, KnowledgeIcon, LatexTemplateIcon, ExpertRailIcon, WorkflowIcon, ToolsRailIcon, InviteGiftIcon, SettingsIcon } from './SidebarNavIcons';
import { SkydiveRailButton } from './SkydiveRailButton';
import { SidebarBrandHeader, SidebarPrimaryNav, useNavMenuToggles, visibleProFeatureTabs, ExtensionsRailIcon, ConnectRailIcon, type ProFeatureTab } from './SidebarNavRailPieces';
import { openSettingsTab } from '../../utils/settingsNavigation';
import { connectSoloActive } from '../../utils/settingsSolo';
import { BrowserOpenURL } from '../../../wailsjs/runtime';
import { buildUserRankingURL, systemRankingLabel, useSidebarHubRanking } from './sidebarHubRanking';
import { useSidebarHubAccess } from './useSidebarHubAccess';
import { useInProgressBotTaskCount } from './useInProgressBotTaskCount';
import { desktopBotAccountId } from '../bots/desktopBots';
import { miniAppShortLabel } from '../../i18n/maclawMiniAppLabels';
import { expertsNavLabel, expertsPageTitle, toolsNavLabel, utilitiesNavLabel, utilitiesPageTitle } from '../../i18n/utilitiesLabels';
import { HubInvitationDialog } from '../HubInvitationDialog';
import { LATEX_TEMPLATES_NAV_TAB } from '../../utils/latexTemplates';
import { localizeText } from '../../i18n';


type SidebarNavRailProps = {
    navTab: string;
    brandInfo: { id: string } | null;
    currentIcon: string;
    brandSidebarName: string;
    switchTool: (tool: string) => void;
    lang: string;
    maclawLLMOnline?: boolean;
    remoteActivationStatus?: any;
    t: (key: string) => string;
    gossipAllowed: boolean;
    config: any;
    favoriteEmployees?: FavoriteEmployeeSlot[];
    veAuthorized?: boolean;
    onStartVEConversation?: (veId: string) => void;
    onReorderFavorites?: (newOrder: string[]) => void;
    onRemoveFavorite?: (veId: string) => void;
    onRenameFavorite?: (veId: string, name: string) => void | Promise<void>;
    showAppEntry?: boolean;
    showUtilitiesEntry?: boolean;
    showToolsEntry?: boolean;
    utilitiesLabel?: string;
    /** Current settings tab, used to highlight the library entry for the Knowledge page. */
    settingsTab?: string;
    /** Tab that asked to hide the settings category rail. Solo IM, email or hardware highlights 连接. */
    settingsNavSoloTab?: string;
    /** Live background-task count. The rail adds in-progress bot tasks itself. */
    runningTaskCount?: number;
    /** Opens System > Monitor with the background-task view selected. */
    onOpenBackgroundTasks?: () => void;
    /** Explicit "open the task pane" intent (工作台 click) — restores a collapsed task list. */
    onRequestTaskPaneOpen?: () => void;
};

const zhHans = {
    aiAssistant: 'AI \u52a9\u624b',
    system: '\u7cfb\u7edf',
};

const zhHant = {
    aiAssistant: 'AI \u52a9\u624b',
    system: '\u7cfb\u7d71',
};

// Guard anchor: left-nav-item--ai lives in SidebarPrimaryNav.
export const SidebarNavRail = ({
    navTab,
    brandInfo,
    currentIcon,
    brandSidebarName,
    switchTool,
    lang,
    remoteActivationStatus,
    t,
    gossipAllowed,
    config,
    showAppEntry = false,
    showUtilitiesEntry = true,
    showToolsEntry = false,
    utilitiesLabel,
    settingsTab,
    settingsNavSoloTab,
    runningTaskCount = 0,
    onOpenBackgroundTasks,
    onRequestTaskPaneOpen,
}: SidebarNavRailProps) => {
    const [systemMenuOpen, setSystemMenuOpen] = useState(false);
    const systemMenuOpenerRef = useRef<HTMLElement | null>(null);
    const [extensionsMenuOpen, setExtensionsMenuOpen] = useState(false);
    const extensionsMenuOpenerRef = useRef<HTMLElement | null>(null);
    const [libraryMenuOpen, setLibraryMenuOpen] = useState(false);
    const [libraryMenuTop, setLibraryMenuTop] = useState(0);
    const libraryMenuOpenerRef = useRef<HTMLElement | null>(null);
    const [proMenuOpen, setProMenuOpen] = useState(false);
    const [proMenuTop, setProMenuTop] = useState(0);
    const proMenuOpenerRef = useRef<HTMLElement | null>(null);
    const [connectMenuOpen, setConnectMenuOpen] = useState(false);
    const connectMenuOpenerRef = useRef<HTMLElement | null>(null);
    const rankingURL = buildUserRankingURL(config?.remote_hub_url || '', config?.remote_tenant_id);
    const showRanking = config?.show_hub_ranking !== false && !!rankingURL;
    const ranking = useSidebarHubRanking(showRanking, !!remoteActivationStatus?.activated);
    const rankingLabel = systemRankingLabel(lang, ranking, t('ranking'));
    const { invitationEnabled, invitationDialogOpen, setInvitationDialogOpen, openBots, botAllowed } = useSidebarHubAccess({
        activated: !!remoteActivationStatus?.activated,
        navTab,
        switchTool,
        remoteHubUrl: config?.remote_hub_url,
        remoteViewerToken: config?.remote_viewer_token,
        remoteTenantId: config?.remote_tenant_id,
    });
    const text = (en: string, zhHansText: string, zhHantText: string = zhHansText) => localizeText(lang, en, zhHansText, zhHantText);
    const aiAssistantLabel = text('AI Asst', zhHans.aiAssistant, zhHant.aiAssistant);
    const appsLabel = miniAppShortLabel(lang);
    const workflowLabel = text('Workflows', '工作流', '工作流');
    const showWorkflowEntry = config?.show_workflow_entry !== false;
    const pluginsEnabled = config?.plugins_enabled === true;
    const proFeaturesLabel = text('Features', '专业功能', '專業功能');
    const expertsMenuLabel = expertsNavLabel(lang);
    const resolvedUtilitiesLabel = utilitiesLabel || (showToolsEntry ? expertsNavLabel(lang) : utilitiesNavLabel(lang));
    const resolvedUtilitiesTitle = showToolsEntry ? expertsPageTitle(lang) : utilitiesPageTitle(lang);
    const resolvedToolsLabel = toolsNavLabel(lang);
    const systemLabel = text('System', zhHans.system, zhHant.system);
    const settingsLabel = text('Settings', '设置', '設定');
    // Background runs plus bot tasks still in progress. Scheduled tasks and
    // passthrough commands stay off this badge; they are not running.
    const botTaskCount = useInProgressBotTaskCount(desktopBotAccountId(config), botAllowed);
    const runningTaskTotal = Math.max(0, Math.trunc(Number(runningTaskCount) || 0)) + botTaskCount;
    const extensionsLabel = text('Extensions', '扩展', '擴展');
    const inviteLabel = text('Referral', '推荐', '推薦');
    const inviteTitle = text('Refer friends', '推荐好友注册', '推薦好友註冊');
    const botTitle = text('An MBot is a digital assistant stationed on the remote computer around the clock.', 'MBot为24小时驻守远程电脑上的数字助理。', 'MBot為24小時駐守遠端電腦上的數位助理。');
    const connectorsLabel = text('Connectors', '连接器', '連接器');
    const pluginsLabel = text('Plugins', '插件', '插件');
    const connectLabel = text('Connect', '连接', '連接');
    const connectTitle = text('Connect chat, email, GitHub and hardware', '连接即时通讯、邮箱、GitHub 和硬件', '連接即時通訊、郵箱、GitHub 和硬體');
    const connectEmailLabel = text('Email', '邮箱', '郵箱');
    const connectHardwareLabel = text('Hardware', '硬件', '硬體');
    const connectSolo = connectSoloActive(navTab, settingsNavSoloTab || '');
    const libraryLabel = text('Library', '资料库', '資料庫');
    const mobileDocsLabel = text('Cloud drive', '云盘', '雲端硬碟');
    const knowledgeLabel = text('Knowledge base', '知识库', '知識庫');
    const latexTemplatesLabel = text('LaTeX templates', 'Latex模板', 'Latex 模板');
    const knowledgeActive = navTab === 'settings' && settingsTab === 'knowledge';
    // The LaTeX template library is one of the library entries, so the rail item
    // stays highlighted while the page is open.
    const latexTemplatesActive = navTab === LATEX_TEMPLATES_NAV_TAB;
    const extensionsActiveId = navTab === 'skills' || navTab === 'mcp' || navTab === 'plugins' ? navTab : undefined;
    const systemPageActive = navTab === 'about' || (navTab === 'gossip' && gossipAllowed);
    const settingsPageActive = navTab === 'settings' && !knowledgeActive && !connectSolo;
    // The bottom-left trigger owns every destination that used to sit on its
    // own rail slot: the two submenus, settings and the system pages.
    const bottomMenuPageActive = systemPageActive || !!extensionsActiveId || connectSolo || settingsPageActive;
    // The gear also owns the two submenu popups, so its expanded state covers
    // all three; only the system popup uses the aria-controls id.
    const bottomMenuExpanded = systemMenuOpen || extensionsMenuOpen || connectMenuOpen;
    const systemActiveId = systemPageActive ? navTab : extensionsActiveId ? 'extensions' : connectSolo ? 'connect' : settingsPageActive ? 'settings' : undefined;
    const libraryActiveId = navTab === 'files' ? 'documents' : knowledgeActive ? 'knowledge' : latexTemplatesActive ? LATEX_TEMPLATES_NAV_TAB : undefined;
    const systemMenuItems: SystemMenuItem[] = [
        { id: 'extensions', icon: <ExtensionsRailIcon />, label: extensionsLabel, visible: true },
        { id: 'connect', icon: <ConnectRailIcon />, label: connectLabel, visible: true },
        { id: 'settings', icon: <SettingsIcon />, label: settingsLabel, visible: true },
        { id: 'about', icon: <AboutIcon />, label: t('about'), visible: true },
        { id: 'gossip', icon: <GossipIcon />, label: t('gossip'), visible: gossipAllowed },
        { id: 'ranking', icon: <RankingIcon />, label: rankingLabel, visible: showRanking },
    ];
    const selectSystemMenuItem = (id: string) => {
        if (id === 'ranking') {
            if (rankingURL) BrowserOpenURL(rankingURL);
            return;
        }
        // Extensions and connect stay flyout menus; they open from the
        // bottom-left trigger instead of their own rail slot.
        if (id === 'extensions' || id === 'connect') {
            const opener = systemMenuOpenerRef.current;
            if (id === 'extensions') {
                extensionsMenuOpenerRef.current = opener;
                setExtensionsMenuOpen(true);
            } else {
                connectMenuOpenerRef.current = opener;
                setConnectMenuOpen(true);
            }
            return;
        }
        switchTool(id);
    };
    const extensionsMenuItems: SystemMenuItem[] = [
        { id: 'skills', icon: <SkillsIcon />, label: t('skills'), visible: true },
        { id: 'mcp', icon: <MCPIcon />, label: connectorsLabel, visible: true },
        { id: 'plugins', icon: <PluginRailIcon />, label: pluginsLabel, visible: pluginsEnabled },
    ];
    const libraryMenuItems: SystemMenuItem[] = [
        { id: 'documents', icon: <MobileDocsIcon />, label: mobileDocsLabel, visible: true },
        { id: 'knowledge', icon: <KnowledgeIcon />, label: knowledgeLabel, visible: true },
        { id: LATEX_TEMPLATES_NAV_TAB, icon: <LatexTemplateIcon />, label: latexTemplatesLabel, visible: true },
    ];
    const proTabs = visibleProFeatureTabs({ showUtilitiesEntry, showWorkflowEntry, showToolsEntry });
    const proMenuByTab: Record<ProFeatureTab, SystemMenuItem> = {
        utilities: { id: 'utilities', icon: <ExpertRailIcon marked={false} />, label: expertsMenuLabel, visible: true },
        workflows: { id: 'workflows', icon: <WorkflowIcon />, label: workflowLabel, visible: true },
        tools: { id: 'tools', icon: <ToolsRailIcon />, label: resolvedToolsLabel, visible: true },
    };
    const proMenuItems = proTabs.map(id => proMenuByTab[id]);
    const { closeSiblingMenus, toggleSystemMenu, toggleLibraryMenu, toggleProMenu } = useNavMenuToggles({
        systemMenuOpen, extensionsMenuOpen, libraryMenuOpen, proMenuOpen, connectMenuOpen,
        systemMenuOpenerRef, libraryMenuOpenerRef, proMenuOpenerRef,
        setSystemMenuOpen, setExtensionsMenuOpen, setLibraryMenuOpen, setProMenuOpen, setConnectMenuOpen,
        setLibraryMenuTop, setProMenuTop,
    });
    useEffect(() => {
        // Split mode is what turns this rail entry into a menu. One remaining
        // destination opens directly, so a one-item popup must not stay up.
        if ((!showToolsEntry || proTabs.length < 2) && proMenuOpen) setProMenuOpen(false);
    }, [showToolsEntry, proTabs.length, proMenuOpen]);
    // The popups are position fixed and stay at their open-time viewport spot;
    // scrolling the nav content under an open menu would leave it detached
    // from its trigger, so any scroll dismisses the menus.
    const handleRailScroll = useCallback(() => {
        closeSiblingMenus();
    }, [closeSiblingMenus]);
    const selectLibraryMenuItem = (id: string) => {
        if (id === 'knowledge') {
            openSettingsTab('knowledge');
            return;
        }
        if (id === LATEX_TEMPLATES_NAV_TAB) {
            switchTool(LATEX_TEMPLATES_NAV_TAB);
            return;
        }
        switchTool('files');
    };
    const connectMenuItems: SystemMenuItem[] = [
        { id: 'im', icon: <ConnectMenuIMIcon />, label: 'IM', visible: true },
        { id: 'email', icon: <ConnectMenuMailIcon />, label: connectEmailLabel, visible: true },
        { id: 'github', icon: <ConnectMenuGitHubIcon />, label: 'GitHub', visible: true },
        { id: 'hardware', icon: <ConnectMenuHardwareIcon />, label: connectHardwareLabel, visible: true },
    ];
    const selectConnectMenuItem = (id: string) => {
        openSettingsTab(id === 'email' ? 'email' : id === 'github' ? 'github' : id === 'hardware' ? 'hardware' : 'im', { hideSettingsNav: true });
    };
    const connectActiveId = navTab === 'settings' && (settingsTab === 'im' || settingsTab === 'email' || settingsTab === 'github' || settingsTab === 'hardware') ? settingsTab : undefined;
    return (
        <div className="mc-nav-rail" style={{
            width: `${SIDEBAR_NAV_RAIL_WIDTH}px`,
            borderRight: '1px solid var(--theme-border)',
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            padding: '6px 0',
            background: 'var(--theme-page-bg)',
            flexShrink: 0,
            position: 'relative',
        }}>
            <SidebarBrandHeader brandId={brandInfo?.id} currentIcon={currentIcon} brandSidebarName={brandSidebarName} />
            {/* Scrollable middle: when the window is too short for the full
                stack, this wrapper scrolls instead of letting flex crush the
                items (which clipped the labels in half). The brand above and
                the system trigger + popup menus below stay outside so they are
                never clipped by the scroll container. */}
            <div className="mc-nav-rail__scroll" onScroll={handleRailScroll}>
                <SidebarPrimaryNav lang={lang} navTab={navTab} aiAssistantLabel={aiAssistantLabel} appsLabel={appsLabel} showAppEntry={showAppEntry} showUtilitiesEntry={showUtilitiesEntry} showToolsEntry={showToolsEntry} switchTool={switchTool} libraryMenuOpen={libraryMenuOpen} onToggleLibraryMenu={toggleLibraryMenu} knowledgeActive={knowledgeActive} latexTemplatesActive={latexTemplatesActive} workflowLabel={workflowLabel} utilitiesLabel={resolvedUtilitiesLabel} utilitiesTitle={resolvedUtilitiesTitle} runningTaskCount={runningTaskTotal} onOpenBackgroundTasks={onOpenBackgroundTasks} onRequestTaskPaneOpen={onRequestTaskPaneOpen} proMenuOpen={proMenuOpen} onToggleProMenu={toggleProMenu} proFeaturesLabel={proFeaturesLabel} showWorkflowEntry={showWorkflowEntry} />
                {/* MBot is a primary destination now; only the referral pill
                    stays pinned at the bottom above the system trigger. */}
                {botAllowed && (
                    <button
                        type="button"
                        className={'sidebar-item left-nav-item left-nav-item--bot' + (navTab === 'bots' ? ' active' : '')}
                        data-testid="sidebar-bot-nav"
                        aria-label="MBot"
                        aria-current={navTab === 'bots' ? 'page' : undefined}
                        title={botTitle}
                        onClick={openBots}
                    >
                        <span className="sidebar-icon"><span className="bot-nav-icon-badge"><BotHeadMark /></span></span>
                        <span className="bot-nav-label">MBot</span>
                    </button>
                )}
                <SkydiveRailButton />
                <div className="snr-spacer" />
                {invitationEnabled && (
                    <button
                        type="button"
                        className="sidebar-item left-nav-item left-nav-item--invite"
                        data-testid="sidebar-invite-nav"
                        aria-label={inviteTitle}
                        title={inviteTitle}
                        onClick={() => setInvitationDialogOpen(true)}
                    >
                        <span className="sidebar-icon"><span className="invite-nav-icon-badge"><InviteGiftIcon /></span></span>
                        <span className="bot-nav-label">{inviteLabel}</span>
                    </button>
                )}
                {/* The daily check-in has no rail entry: when the tenant feature
                    is on, check-in happens through a notification's URL
                    (maclaw://nav/checkin pinned banner) instead. */}
            </div>
            <div className="mc-legacy-rail-footer">
                <div
                    className={'sidebar-item left-nav-item ' + (systemMenuOpen || bottomMenuPageActive ? 'active' : '')}
                    role="button" tabIndex={0} aria-haspopup="menu" aria-expanded={bottomMenuExpanded} aria-controls="system-popup-menu"
                    aria-current={bottomMenuPageActive ? 'page' : undefined}
                    onClick={event => toggleSystemMenu(event.currentTarget)}
                    onKeyDown={event => { if (event.key !== 'Enter' && event.key !== ' ') return; event.preventDefault(); toggleSystemMenu(event.currentTarget); }}
                    style={{ flexDirection: 'column', padding: '5px 0', width: '100%', gap: '4px', borderLeft: 'none', borderRight: '1px solid transparent', boxShadow: systemMenuOpen || bottomMenuPageActive ? 'inset -1px 0 0 var(--theme-text-muted)' : 'none', justifyContent: 'center' }}
                    title={systemLabel}
                >
                    <span className="sidebar-icon" style={{ margin: 0, display: 'inline-flex', color: systemMenuOpen || bottomMenuPageActive ? 'var(--theme-primary)' : 'var(--theme-text-primary)' }}><SystemIcon /></span>
                    <span className="snr-system-label">{systemLabel}</span>
                </div>
            </div>
            <button type="button" role="button" className="mc-profile-rail" data-testid="system-menu-trigger" aria-label={text('System menu', '系统菜单', '系統選單')} title={text('System menu', '系统菜单', '系統選單')} aria-haspopup="menu" aria-expanded={bottomMenuExpanded} aria-controls="system-popup-menu" aria-current={bottomMenuPageActive ? 'page' : undefined} onClick={event => toggleSystemMenu(event.currentTarget)} onKeyDown={event => { if (event.key !== 'Enter' && event.key !== ' ') return; event.preventDefault(); toggleSystemMenu(event.currentTarget); }}>
                <span className="mc-profile-rail__avatar mc-profile-rail__avatar--system" aria-hidden="true"><SystemIcon /></span>
            </button>
            {systemMenuOpen && (
                <SystemPopupMenu
                    items={systemMenuItems}
                    onSelect={selectSystemMenuItem}
                    onClose={() => setSystemMenuOpen(false)}
                    returnFocus={() => systemMenuOpenerRef.current}
                    ariaLabel={systemLabel}
                    activeId={systemActiveId}
                />
            )}
            {extensionsMenuOpen && (
                <SystemPopupMenu
                    items={extensionsMenuItems}
                    onSelect={switchTool}
                    onClose={() => setExtensionsMenuOpen(false)}
                    returnFocus={() => extensionsMenuOpenerRef.current}
                    ariaLabel={extensionsLabel}
                    menuId="extensions-popup-menu"
                    testIdPrefix="extensions-menu"
                    activeId={extensionsActiveId}
                />
            )}
            {libraryMenuOpen && (
                <SystemPopupMenu
                    items={libraryMenuItems}
                    onSelect={selectLibraryMenuItem}
                    onClose={() => setLibraryMenuOpen(false)}
                    returnFocus={() => libraryMenuOpenerRef.current}
                    ariaLabel={libraryLabel}
                    anchorTop={libraryMenuTop}
                    excludeTriggerSelector='[data-testid="sidebar-files-nav"]'
                    menuId="library-popup-menu"
                    testIdPrefix="library-menu"
                    activeId={libraryActiveId}
                />
            )}
            {connectMenuOpen && (
                <SystemPopupMenu
                    items={connectMenuItems}
                    onSelect={selectConnectMenuItem}
                    onClose={() => setConnectMenuOpen(false)}
                    returnFocus={() => connectMenuOpenerRef.current}
                    ariaLabel={connectTitle}
                    menuId="connect-popup-menu"
                    testIdPrefix="connect-menu"
                    activeId={connectActiveId}
                />
            )}
            {proMenuOpen && (
                <SystemPopupMenu
                    items={proMenuItems}
                    onSelect={(id) => switchTool(id)}
                    onClose={() => setProMenuOpen(false)}
                    returnFocus={() => proMenuOpenerRef.current}
                    ariaLabel={proFeaturesLabel}
                    activeId={(proTabs as readonly string[]).includes(navTab) ? navTab : undefined}
                    anchorTop={proMenuTop}
                    excludeTriggerSelector='[data-testid="sidebar-utilities-nav"]'
                    menuId="pro-features-popup-menu"
                    testIdPrefix="pro-features-menu"
                />
            )}
            <HubInvitationDialog open={invitationDialogOpen} onClose={() => setInvitationDialogOpen(false)} lang={lang} />
        </div>
    );
};

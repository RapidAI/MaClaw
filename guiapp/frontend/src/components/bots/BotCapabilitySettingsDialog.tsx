import { useEffect, useId, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import { GetDesktopBotCapabilityPage, GetMCPHostStatus, ImportDesktopBotMCP, InstallDesktopBotMCPServers, ListLocalMCPServers, ListMCPServers, UpdateDesktopBotCapabilities } from '../../../wailsjs/go/main/App';
import { openBotCapabilityManager } from '../../utils/botCapabilityNavigation';

export type DesktopBotMCPRow = {
    id: string;
    name: string;
    transport: string;
    url?: string;
    command?: string;
    args?: string[];
    disabled?: boolean;
    secret_set?: boolean;
    builtin?: boolean;
};

export type DesktopBotSkillRow = {
    name: string;
    description?: string;
    enabled?: boolean;
    local?: boolean;
    on_server?: boolean;
};

export type DesktopBotCapabilityPage = {
    mcp?: DesktopBotMCPRow[];
    skills?: DesktopBotSkillRow[];
    warning?: string;
};

type LocalMCPServerView = {
    id: string;
    name: string;
    command?: string;
    args?: string[];
    disabled?: boolean;
};

type RemoteMCPServerView = {
    id: string;
    name: string;
    endpoint_url?: string;
};

/** One selectable row: the account set plus this MaClaw's installed servers. */
type MCPCatalogRow = {
    id: string;
    name: string;
    transport: 'stdio' | 'http' | 'builtin';
    detail: string;
    installed: boolean;
    disabled?: boolean;
    secretSet?: boolean;
    localDisabled?: boolean;
    /** The person's MaClaw host. It can be turned off and has no delete button. */
    builtin?: boolean;
};

/** The two sections of this dialog, picked on the left rail. Both panels stay
 * mounted (inactive one is `hidden`), so a form the operator is typing in
 * survives tab switches just like it survives a checkbox toggle. */
type CapabilityTab = 'mcp' | 'skills';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        title: L('MCP and skills', 'MCP 与技能', 'MCP 與技能'),
        hint: L(
            'Saved on the server for every MBot of this account. HTTP servers are called from the cloud. A command-based server runs in the account cloud desktop, with its command and env saved there, so this computer can be off. Skill text is uploaded too.',
            '保存在服务器上，这个账号创建的每个 MBot 都用同一份。HTTP 由云端调用。本机命令和它的环境变量会存到服务器，在这个账号的云端桌面里运行，这台电脑关机也不影响。技能正文也会上传。',
            '儲存在伺服器上，這個帳號建立的每個 MBot 都用同一份。HTTP 由雲端呼叫。本機命令和它的環境變數會存到伺服器，在這個帳號的雲端桌面裡執行，這台電腦關機也不影響。技能正文也會上傳。',
        ),
        mcp: L('MCP', 'MCP', 'MCP'),
        mcpPickHint: L(
            'Checking one gives it to every MBot of this account. Unchecking turns it off: the row stays, unchecked, and MBots do not see it. Delete clears the saved configuration.',
            '勾选后这个账号的每个 MBot 都能用。取消勾选是停用：这一行还在，只是不选中，MBot 看不到。删除才会清除配置。',
            '勾選後這個帳號的每個 MBot 都能用。取消勾選是停用：這一列還在，只是不選取，MBot 看不到。刪除才會清除設定。',
        ),
        add: L('Add JSON', '添加 JSON', '新增 JSON'),
        addHint: L('Paste an mcpServers JSON block.', '粘贴 mcpServers JSON。', '貼上 mcpServers JSON。'),
        saveJSON: L('Add', '添加', '新增'),
        off: L('Off', '停用', '停用'),
        on: L('On', '启用', '啟用'),
        secret: L('key stored', '已保存密钥', '已儲存金鑰'),
        stdio: L('cloud desktop', '云端桌面', '雲端桌面'),
        installed: L('Added for MBots', '已给 MBot 安装', '已給 MBot 安裝'),
        builtin: L('Built in', '内置', '內建'),
        builtinDetail: L(
            'Built into this MaClaw. When checked, MBots call it with local_task. It can be turned off and cannot be deleted. This row is hidden while the Tools page MCP server is off.',
            '本机内置。勾选后 MBot 通过 local_task 调用。可以停用，不能删除。工具页的 MCP 服务关掉时，这一行不显示。',
            '本機內建。勾選後 MBot 透過 local_task 呼叫。可以停用，不能刪除。工具頁的 MCP 服務關掉時，這一列不顯示。',
        ),
        remove: L('Delete', '删除', '刪除'),
        paused: L('Off for MBots', '已停用', '已停用'),
        localDisabled: L('Off in this MaClaw', '本机已停用', '本機已停用'),
        installMCP: L('Install MCP', '安装 MCP', '安裝 MCP'),
        installSkill: L('Install skill', '安装技能', '安裝技能'),
        emptyMCP: L('No MCP installed here yet.', '本机还没有已安装的 MCP。', '本機還沒有已安裝的 MCP。'),
        emptyMCPServiceOff: L(
            'The Tools page MCP server is off, so the built-in MaClaw host is hidden.',
            '工具页的 MCP 服务关着，内置的 MaClaw 不显示。',
            '工具頁的 MCP 服務關著，內建的 MaClaw 不顯示。',
        ),
        skills: L('Skills', '技能', '技能'),
        skillPickHint: L(
            'Pick from the skills installed in this MaClaw. Checking one uploads its text for every MBot of this account.',
            '从本机已安装的技能中勾选，勾选后技能正文会上传，这个账号的每个 MBot 都能用。',
            '從本機已安裝的技能中勾選，勾選後技能正文會上傳，這個帳號的每個 MBot 都能用。',
        ),
        emptySkills: L('No skills installed here yet.', '本机还没有已安装的技能。', '本機還沒有已安裝的技能。'),
        use: L('MBots can use this', 'MBot 可以使用', 'MBot 可以使用'),
        serverOnly: L('On the account, not installed here', '已在账号上，这台电脑没有安装', '已在帳號上，這台電腦沒有安裝'),
        newSkill: L('New skill', '新安装技能', '新安裝技能'),
        skillName: L('Name', '名称', '名稱'),
        skillDesc: L('What it is for', '用途', '用途'),
        skillBody: L('Instructions', '说明', '說明'),
        installBody: L('Install for MBots', '安装并给 MBot 用', '安裝並給 MBot 用'),
        close: L('Close', '关闭', '關閉'),
        loading: L('Loading…', '加载中…', '載入中…'),
        saved: L('Saved. Every MBot on this account can use it.', '已保存。这个账号的每个 MBot 都可以用。', '已儲存。這個帳號的每個 MBot 都可以用。'),
    };
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    botId?: string;
    instanceId?: string;
    onClose: () => void;
};

/** Reserved id of the person's own MaClaw MCP host. */
const BUILTIN_MCP_ID = 'maclaw';

/** Command line of a stdio server, for telling same-kind servers apart. */
function stdioDetail(command?: string, args?: string[]): string {
    return [command, ...(args || [])].filter(part => !!part && String(part).trim() !== '').join(' ');
}

/** Build the selectable MCP list: account rows first, then this computer's
 * installed servers that are not on the account yet. A registry entry whose
 * id OR name matches an account row is already represented by that row — the
 * account may have normalized a raw registry id, so the name match keeps the
 * list free of duplicates and removal goes through the account id. */
function buildMCPCatalog(
    mcp: DesktopBotMCPRow[],
    localServers: LocalMCPServerView[],
    remoteServers: RemoteMCPServerView[],
    hostOn: boolean,
): MCPCatalogRow[] {
    const catalog: MCPCatalogRow[] = [];
    const seenIds = new Set<string>();
    const seenNames = new Set<string>();
    for (const row of mcp) {
        const transport = row.transport === 'stdio' ? 'stdio' : row.transport === 'builtin' ? 'builtin' : 'http';
        seenIds.add(row.id);
        const name = row.name.trim().toLowerCase();
        if (name) seenNames.add(name);
        catalog.push({
            id: row.id,
            name: row.name,
            transport,
            detail: transport === 'stdio' ? stdioDetail(row.command, row.args) : (row.url || ''),
            installed: true,
            disabled: row.disabled,
            secretSet: row.secret_set,
            builtin: row.builtin || row.id.trim().toLowerCase() === BUILTIN_MCP_ID,
        });
    }
    const known = (id?: string, name?: string) => {
        if (id && seenIds.has(id)) return true;
        const key = (name || '').trim().toLowerCase();
        return !!key && seenNames.has(key);
    };
    for (const s of localServers) {
        if (!s?.id || known(s.id, s.name)) continue;
        seenIds.add(s.id);
        catalog.push({
            id: s.id,
            name: s.name || s.id,
            transport: 'stdio',
            detail: stdioDetail(s.command, s.args),
            installed: false,
            localDisabled: s.disabled,
        });
    }
    for (const s of remoteServers) {
        if (!s?.id || known(s.id, s.name)) continue;
        seenIds.add(s.id);
        catalog.push({
            id: s.id,
            name: s.name || s.id,
            transport: 'http',
            detail: s.endpoint_url || '',
            installed: false,
        });
    }
    return pinBuiltinMCP(catalog, hostOn);
}

/** The built-in host stays first while the Tools-page MCP service is on.
 * The service being off hides the row. Turning the row off keeps it, unchecked. */
function pinBuiltinMCP(rows: MCPCatalogRow[], hostOn: boolean): MCPCatalogRow[] {
    const rest = rows.filter(row => !row.builtin && row.id.trim().toLowerCase() !== BUILTIN_MCP_ID);
    if (!hostOn) return rest;
    const current = rows.find(row => row.builtin || row.id.trim().toLowerCase() === BUILTIN_MCP_ID);
    const builtin: MCPCatalogRow = {
        id: BUILTIN_MCP_ID,
        name: current?.name || 'MaClaw',
        transport: 'builtin',
        detail: current?.detail || '',
        installed: true,
        disabled: !!current?.disabled,
        builtin: true,
    };
    return [builtin, ...rest];
}

/** Vertical-rail icons, the same 16px stroke language as BotSettingsTabs. */
function MCPTabIcon() {
    return (
        <svg className="bot-cap__tab-icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M6 1.8v2.4M10 1.8v2.4" />
            <path d="M4 4.2h8v2.6a4 4 0 0 1-8 0z" />
            <path d="M8 10.8v3.4" />
        </svg>
    );
}

function SkillTabIcon() {
    return (
        <svg className="bot-cap__tab-icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M8 1.8 9.5 6.1 13.8 7.6 9.5 9.1 8 13.4 6.5 9.1 2.2 7.6 6.5 6.1z" />
        </svg>
    );
}

/** MCP and skills for every desktop bot of this account, picked from what
 * this MaClaw has installed. The 安装 buttons open the matching management
 * page; coming back to the Bot tab reopens this dialog. */
export function BotCapabilitySettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const [page, setPage] = useState<DesktopBotCapabilityPage | null>(null);
    const [localServers, setLocalServers] = useState<LocalMCPServerView[]>([]);
    const [remoteServers, setRemoteServers] = useState<RemoteMCPServerView[]>([]);
    const [busy, setBusy] = useState(false);
    const [notice, setNotice] = useState('');
    const [jsonOpen, setJsonOpen] = useState(false);
    const [jsonText, setJsonText] = useState('');
    const [skillOpen, setSkillOpen] = useState(false);
    const [skillName, setSkillName] = useState('');
    const [skillDesc, setSkillDesc] = useState('');
    const [skillBody, setSkillBody] = useState('');
    const [activeTab, setActiveTab] = useState<CapabilityTab>('mcp');
    const [hostOn, setHostOn] = useState(true);
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const railRef = useRef<HTMLDivElement | null>(null);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy) onClose(); } });

    useEffect(() => {
        let live = true;
        GetDesktopBotCapabilityPage().then((next: DesktopBotCapabilityPage) => {
            if (!live) return;
            setPage(next || { mcp: [], skills: [] });
            if (next?.warning) setNotice(next.warning);
            const drafted: Record<string, string> = {};
            for (const row of next?.mcp || []) drafted[row.id] = (row.read_tools || []).join(', ');
            setReads(drafted);
        }).catch((error: unknown) => {
            if (live) setNotice(error instanceof Error ? error.message : String(error));
        });
        // The selectable catalog is this MaClaw's own MCP config. A failed
        // read keeps the account rows; the management page is where the
        // operator fixes a broken config.
        ListLocalMCPServers().then((rows: unknown) => {
            if (live) setLocalServers(Array.isArray(rows) ? rows as LocalMCPServerView[] : []);
        }).catch(() => { if (live) setLocalServers([]); });
        ListMCPServers().then((rows: unknown) => {
            if (live) setRemoteServers(Array.isArray(rows) ? rows as RemoteMCPServerView[] : []);
        }).catch(() => { if (live) setRemoteServers([]); });
        // The Tools-page listener. Off hides the built-in row. A failed read
        // keeps the row: the call path still refuses a host that is off.
        Promise.resolve()
            .then(() => GetMCPHostStatus())
            .then((status: { enabled?: boolean } | null) => {
                if (live) setHostOn(status?.enabled === true);
            })
            .catch(() => { if (live) setHostOn(true); });
        return () => { live = false; };
    }, []);

    /** Apply one change and refresh the page. `reset` clears only the form
     * the action came from — a checkbox toggle must not wipe a JSON or skill
     * form the operator is still typing in. */
    const run = async (work: () => Promise<DesktopBotCapabilityPage>, reset?: 'json' | 'skill') => {
        if (busy) return;
        setBusy(true);
        setNotice('');
        try {
            const next = await work();
            setPage(next || { mcp: [], skills: [] });
            setNotice(next?.warning || w.saved);
            if (reset === 'json') {
                setJsonOpen(false);
                setJsonText('');
            }
            if (reset === 'skill') {
                setSkillOpen(false);
                setSkillName('');
                setSkillDesc('');
                setSkillBody('');
            }
        } catch (error) {
            setNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setBusy(false);
        }
    };

    const mcp = page?.mcp || [];
    const skills = page?.skills || [];
    const catalog = buildMCPCatalog(mcp, localServers, remoteServers, hostOn);

    const toggleCatalogRow = (row: MCPCatalogRow) => {
        if (row.builtin || row.installed) {
            void run(() => UpdateDesktopBotCapabilities({ set_disabled: { [row.id]: !row.disabled } }));
            return;
        }
        void run(() => InstallDesktopBotMCPServers([row.id]));
    };

    /** 安装 button: leave for the management page; the workspace reopens this
     * dialog when the operator comes back to the Bot tab. */
    const openManager = (target: 'skills' | 'mcp') => {
        if (busy) return;
        onClose();
        openBotCapabilityManager(target);
    };

    /** ARIA tabs pattern for the two-button rail: arrows flip the tab and the
     * focus follows, so Tab keeps a single stop for the whole tablist. */
    const onRailKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
        if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp' && event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
        event.preventDefault();
        const next: CapabilityTab = activeTab === 'mcp' ? 'skills' : 'mcp';
        setActiveTab(next);
        const index = next === 'mcp' ? 0 : 1;
        railRef.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[index]?.focus();
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog bot-llm-dialog--cap" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-capability-dialog" tabIndex={-1} {...dialogProps}>
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={busy} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body bot-llm-dialog__body">
                    <p className="bot-llm-dialog__hint">{w.hint}</p>
                    {notice ? <p className="bot-llm-dialog__notice" data-testid="bot-capability-notice" role="status">{notice}</p> : null}
                    {!page ? <p className="bot-llm-dialog__hint">{w.loading}</p> : null}
                    <div className="bot-cap__layout">
                        <div className="bot-cap__rail" ref={railRef} role="tablist" aria-orientation="vertical" aria-label={w.title} onKeyDown={onRailKeyDown}>
                            <button
                                type="button"
                                role="tab"
                                id="bot-cap-tab-mcp"
                                data-testid="bot-capability-tab-mcp"
                                className="bot-cap__tab"
                                aria-selected={activeTab === 'mcp'}
                                aria-controls="bot-cap-panel-mcp"
                                data-active={activeTab === 'mcp' || undefined}
                                onClick={() => setActiveTab('mcp')}
                            >
                                <MCPTabIcon />
                                <span className="bot-cap__tab-label">{w.mcp}</span>
                                {page ? <span className="bot-cap__tab-count">{catalog.length}</span> : null}
                            </button>
                            <button
                                type="button"
                                role="tab"
                                id="bot-cap-tab-skills"
                                data-testid="bot-capability-tab-skills"
                                className="bot-cap__tab"
                                aria-selected={activeTab === 'skills'}
                                aria-controls="bot-cap-panel-skills"
                                data-active={activeTab === 'skills' || undefined}
                                onClick={() => setActiveTab('skills')}
                            >
                                <SkillTabIcon />
                                <span className="bot-cap__tab-label">{w.skills}</span>
                                {page ? <span className="bot-cap__tab-count">{skills.length}</span> : null}
                            </button>
                        </div>
                        <div className="bot-cap__panels">
                            <section
                                id="bot-cap-panel-mcp"
                                role="tabpanel"
                                aria-labelledby="bot-cap-tab-mcp"
                                className="bot-cap__section"
                                data-testid="bot-capability-panel-mcp"
                                hidden={activeTab !== 'mcp'}
                            >
                                <div className="bot-cap__panel-head">
                                    <div className="bot-cap__panel-intro">
                                        <h4 className="bot-cap__title">{w.mcp}</h4>
                                        <p className="bot-cap__subhint">{w.mcpPickHint}</p>
                                    </div>
                                    <div className="bot-cap__actions">
                                        <button type="button" data-testid="bot-capability-install-mcp" disabled={busy} onClick={() => openManager('mcp')}>{w.installMCP}</button>
                                        <button type="button" data-testid="bot-capability-add-json" disabled={busy} onClick={() => setJsonOpen(v => !v)}>{w.add}</button>
                                    </div>
                                </div>
                                {jsonOpen ? (
                                    <div className="bot-cap__form">
                                        <p className="bot-llm-dialog__hint">{w.addHint}</p>
                                        <textarea data-testid="bot-capability-json" value={jsonText} onChange={e => setJsonText(e.target.value)} rows={6} spellCheck={false} />
                                        <button type="button" data-testid="bot-capability-json-save" disabled={busy || !jsonText.trim()} onClick={() => { void run(() => ImportDesktopBotMCP(jsonText), 'json'); }}>{w.saveJSON}</button>
                                    </div>
                                ) : null}
                                {page && catalog.length === 0 ? <p className="bot-cap__empty" data-testid="bot-capability-empty-mcp">{hostOn ? w.emptyMCP : w.emptyMCPServiceOff}</p> : null}
                                <ul className="bot-cap__list">
                                    {catalog.map(row => (
                                        <li key={row.id} data-testid={`bot-capability-mcp-${row.id}`} data-installed={row.installed ? '1' : undefined} data-builtin={row.builtin ? '1' : undefined}>
                                            <label>
                                                <input
                                                    type="checkbox"
                                                    data-testid={`bot-capability-mcp-toggle-${row.id}`}
                                                    checked={row.installed && !row.disabled}
                                                    disabled={busy}
                                                    onChange={() => toggleCatalogRow(row)}
                                                />
                                                <span>
                                                    <strong>{row.name}</strong>
                                                    <span className="bot-cap__meta">{row.builtin ? w.builtinDetail : (row.detail || (row.transport === 'stdio' ? w.stdio : row.transport))}{row.secretSet ? ` · ${w.secret}` : ''}{row.localDisabled ? ` · ${w.localDisabled}` : ''}</span>
                                                </span>
                                            </label>
                                            <div className="bot-cap__actions">
                                                {row.builtin ? <span className="bot-cap__meta">{w.builtin}</span> : null}
                                                {row.installed && row.disabled ? <span className="bot-cap__meta">{w.paused}</span> : null}
                                                {row.installed && !row.disabled && !row.builtin ? <span className="bot-cap__meta">{w.installed}</span> : null}
                                                {row.installed ? (
                                                    <button type="button" data-testid={`bot-capability-mcp-disable-${row.id}`} disabled={busy} onClick={() => { void run(() => UpdateDesktopBotCapabilities({ set_disabled: { [row.id]: !row.disabled } })); }}>{row.disabled ? w.on : w.off}</button>
                                                ) : null}
                                                {row.installed && !row.builtin ? (
                                                    <button type="button" className="bot-cap__delete" data-testid={`bot-capability-mcp-delete-${row.id}`} disabled={busy} onClick={() => { void run(() => UpdateDesktopBotCapabilities({ remove_mcp: [row.id] })); }}>{w.remove}</button>
                                                ) : null}
                                            </div>
                                        </li>
                                    ))}
                                </ul>
                            </section>
                            <section
                                id="bot-cap-panel-skills"
                                role="tabpanel"
                                aria-labelledby="bot-cap-tab-skills"
                                className="bot-cap__section"
                                data-testid="bot-capability-panel-skills"
                                hidden={activeTab !== 'skills'}
                            >
                                <div className="bot-cap__panel-head">
                                    <div className="bot-cap__panel-intro">
                                        <h4 className="bot-cap__title">{w.skills}</h4>
                                        <p className="bot-cap__subhint">{w.skillPickHint}</p>
                                    </div>
                                    <div className="bot-cap__actions">
                                        <button type="button" data-testid="bot-capability-install-skill" disabled={busy} onClick={() => openManager('skills')}>{w.installSkill}</button>
                                        <button type="button" data-testid="bot-capability-new-skill" disabled={busy} onClick={() => setSkillOpen(v => !v)}>{w.newSkill}</button>
                                    </div>
                                </div>
                                {skillOpen ? (
                                    <div className="bot-cap__form">
                                        <label>{w.skillName}<input data-testid="bot-capability-skill-name" value={skillName} onChange={e => setSkillName(e.target.value)} /></label>
                                        <label>{w.skillDesc}<input data-testid="bot-capability-skill-desc" value={skillDesc} onChange={e => setSkillDesc(e.target.value)} /></label>
                                        <label>{w.skillBody}<textarea data-testid="bot-capability-skill-body" value={skillBody} onChange={e => setSkillBody(e.target.value)} rows={6} /></label>
                                        <button type="button" data-testid="bot-capability-skill-save" disabled={busy || !skillName.trim() || !skillBody.trim()} onClick={() => { void run(() => UpdateDesktopBotCapabilities({ add_skills: [{ name: skillName.trim(), description: skillDesc.trim(), body: skillBody }] }), 'skill'); }}>{w.installBody}</button>
                                    </div>
                                ) : null}
                                {page && skills.length === 0 ? <p className="bot-cap__empty" data-testid="bot-capability-empty-skills">{w.emptySkills}</p> : null}
                                <ul className="bot-cap__list">
                                    {skills.map(row => (
                                        <li key={row.name} data-testid={`bot-capability-skill-${row.name}`}>
                                            <label>
                                                <input
                                                    type="checkbox"
                                                    data-testid={`bot-capability-skill-toggle-${row.name}`}
                                                    checked={!!row.enabled}
                                                    disabled={busy || (!row.local && !row.enabled)}
                                                    onChange={() => {
                                                        void run(() => UpdateDesktopBotCapabilities(row.enabled
                                                            ? { remove_skills: [row.name] }
                                                            : { enable_skills: [row.name] }));
                                                    }}
                                                />
                                                <span>
                                                    <strong>{row.name}</strong>
                                                    {row.description ? <span className="bot-cap__meta">{row.description}</span> : null}
                                                    {!row.local && row.on_server ? <span className="bot-cap__meta">{w.serverOnly}</span> : null}
                                                </span>
                                            </label>
                                            {row.enabled ? <span className="bot-cap__meta">{w.use}</span> : null}
                                        </li>
                                    ))}
                                </ul>
                            </section>
                        </div>
                    </div>
                </div>
            </div>
        </div>
    );
}

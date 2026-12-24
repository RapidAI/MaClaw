import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import {
    DeleteBotLocalAccessCredential,
    GetBotLocalAccess,
    PickBotLocalAccessFolder,
    SaveBotLocalAccess,
    SaveBotLocalAccessCredential,
} from '../../../wailsjs/go/main/App';
import {
    localAccessMode,
    localPermission,
    type BotLocalAccessMode,
    type BotLocalAccessSettings,
    type BotLocalAccessState,
} from './botLocalAccess';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        title: L('Access to this computer', '本地访问'),
        hint: L(
            'MBots run in the cloud. Through this app they can read and save files on this computer and reach hosts on its network (for example an intranet GPU server). Permission below chooses whether that asks you first. Existing files are never overwritten.',
            'MBot 在云端运行。经由本机 MaClaw 中转，它们可以读写这台电脑上的文件，也可以访问这台电脑所在网络里的机器（例如内网 GPU 服务器）。下面的权限决定要不要先询问。已有文件不会被覆盖。',
            'MBot 在雲端執行。經由本機 MaClaw 中轉，它們可以讀寫這台電腦上的檔案，也可以存取這台電腦所在網路裡的機器（例如內網 GPU 伺服器）。下面的權限決定要不要先詢問。已有檔案不會被覆蓋。'),
        permission: L('Permission', '权限', '權限'),
        authMode: L('Authorization mode', '授权方式', '授權方式'),
        authModeAskHint: L(
            'Ask before an MBot accesses new local folders, intranet hosts, MCP servers, or runs actions in a local ACP session. This is the default.',
            '默认。MBot 调用本机新文件夹、内网主机、MCP 服务或本地 ACP 工具前先询问确认。',
            '預設。MBot 呼叫本機新資料夾、內網主機、MCP 服務或本機 ACP 工具前先詢問確認。',
        ),
        authModeFullHint: L(
            'Like Full Control in the assistant composer: MBots can use local files, network, MCP servers, and local ACP tools directly without asking each time. The file size limit still applies, and existing files are still never overwritten.',
            '类似助手输入区的完全控制：MBot 可直接调用本机文件、网络、MCP 与本地 ACP 工具（含会话内操作），不再逐次弹窗询问。单个文件上限仍然有效，已有文件仍不会被覆盖。',
            '類似助手輸入區的完全控制：MBot 可直接呼叫本機檔案、網路、MCP 與本機 ACP 工具（含工作階段內操作），不再逐次彈窗詢問。單一檔案上限仍然有效，已有檔案仍不會被覆蓋。',
        ),
        filesMode: L('MBot file access', 'MBot 文件访问', 'MBot 檔案存取'),
        networkMode: L('MBot network access', 'MBot 网络访问', 'MBot 網路存取'),
        ask: L('Ask', '询问', '詢問'),
        askHint: L(
            'Ask before an MBot writes a file here or reaches a new folder or host. This is the default.',
            '写入本地文件，或访问新的文件夹和主机之前先询问。这是默认。',
            '寫入本機檔案，或存取新的資料夾和主機之前先詢問。這是預設。',
        ),
        full: L('Full control', '完全控制', '完全控制'),
        fullHint: L(
            'Do not ask. MBots can write files on this computer and reach its files, network, MCP, and local ACP tools directly. The size limit still applies, and existing files are still never overwritten.',
            '不再询问。MBot 可以直接写入本地文件，并直接调用这台电脑上的文件、网络、MCP 和本地 ACP 工具。单个文件上限仍然有效，已有文件仍不会被覆盖。',
            '不再詢問。MBot 可以直接寫入本機檔案，並直接呼叫這台電腦上的檔案、網路、MCP 和本機 ACP 工具。單一檔案上限仍然有效，已有檔案仍不會被覆蓋。',
        ),
        denied: L('Denied', '禁止', '禁止'),
        deniedHint: L(
            'Refuse every MBot request of this kind on this computer. Turning it back on here is the only way to reopen it.',
            '直接拒绝 MBot 在这台电脑上的此类请求；只有在这里重新打开才会恢复。',
            '直接拒絕 MBot 在這台電腦上的此類請求；只有在這裡重新開啟才會恢復。',
        ),
        linkOn: L('Connected: MBots can reach this computer now.', '已连接：MBot 现在可以经由本机中转。', '已連線：MBot 現在可以經由本機中轉。'),
        linkOff: L('Not connected to the server yet.', '尚未连上服务器。', '尚未連上伺服器。'),
        files: L('Allow MBots to use files on this computer', '允许 MBot 使用本机文件', '允許 MBot 使用本機檔案'),
        folders: L('Allowed folders', '允许的文件夹', '允許的資料夾'),
        foldersHint: L('Unchecked folders are not the default place to write. MBots save into MaClaw/<bot name>. Ask confirms every other place; Full control writes there without asking.', '未勾选「可写」的不是默认写入位置。MBot 默认保存到 MaClaw/<MBot 名称>。询问时，其他位置会先问你；完全控制则直接写入。', '未勾選「可寫」的不是預設寫入位置。MBot 預設儲存到 MaClaw/<MBot 名稱>。詢問時，其他位置會先問你；完全控制則直接寫入。'),
        write: L('write', '可写', '可寫'),
        remove: L('Remove', '移除', '移除'),
        add: L('Add folder…', '添加文件夹…', '新增資料夾…'),
        maxSize: L('Max file size (MB)', '单个文件上限（MB）', '單一檔案上限（MB）'),
        network: L('Allow MBots to reach this computer’s network', '允许 MBot 经本机访问内网', '允許 MBot 經本機存取內網'),
        netAllow: L('Pre-approved hosts (one per line)', '预先允许的主机（每行一个）', '預先允許的主機（每行一個）'),
        netHint: L('e.g. 192.168.1.0/24, 10.0.0.5:22, gpu.lab:22,8888. Ask confirms a host that is not listed. Full control connects without asking.', '例如 192.168.1.0/24、10.0.0.5:22、gpu.lab:22,8888。询问时，未列出的主机会先问你；完全控制则直接连接。', '例如 192.168.1.0/24、10.0.0.5:22、gpu.lab:22,8888。詢問時，未列出的主機會先問你；完全控制則直接連線。'),
        idle: L('Close idle tunnels after (minutes)', '隧道空闲多久后关闭（分钟）', '通道閒置多久後關閉（分鐘）'),
        confirm: L('Wait for my answer (seconds)', '询问等待时间（秒）', '詢問等待時間（秒）'),
        mcpAllow: L('Allowed MCP servers', '已允许的 MCP 服务', '已允許的 MCP 服務'),
        mcpAllowHint: L('Third-party MCP servers allowed for every caller on this computer.', '已记住「始终允许」的第三方 MCP 服务，所有调用方共享。', '已記住「始終允許」的第三方 MCP 服務，所有呼叫方共用。'),
        credentials: L('Saved SSH logins', '已保存的 SSH 登录', '已儲存的 SSH 登入'),
        credentialsHint: L('lan_copy can reference these names so passwords and private keys never cross Hub. Secrets stay on this computer.', 'lan_copy 可以按名称引用这里的登录，密码和私钥就不会经过 Hub；密钥只保存在本机。', 'lan_copy 可以按名稱參照這裡的登入，密碼和私鑰就不會經過 Hub；金鑰只儲存在本機。'),
        credName: L('Name', '名称', '名稱'),
        credUser: L('SSH user', 'SSH 用户', 'SSH 使用者'),
        credPassword: L('SSH password', 'SSH 密码', 'SSH 密碼'),
        credPrivateKey: L('SSH private key (optional)', 'SSH 私钥（可选）', 'SSH 私鑰（可選）'),
        credPassphrase: L('Key passphrase (optional)', '私钥口令（可选）', '私鑰口令（可選）'),
        credSave: L('Save login', '保存登录', '儲存登入'),
        audit: L('Recent local access activity', '最近本地访问记录', '最近本機存取記錄'),
        approved: (n: number) => L(n + ' remembered “always allow” answers', '已记住 ' + n + ' 条「始终允许」', '已記住 ' + n + ' 條「始終允許」'),
        clear: L('Forget them', '全部清除', '全部清除'),
        save: L('Save', '保存', '儲存'),
        cancel: L('Cancel', '取消', '取消'),
        close: L('Close', '关闭', '關閉'),
        loading: L('Loading…', '加载中…', '載入中…'),
    };
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    onClose: () => void;
};

/** The 本地访问 tab of the MBot管理 Settings dialog. The policy lives on this computer. */
export function BotLocalAccessSettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const [state, setState] = useState<BotLocalAccessState | null>(null);
    const [draft, setDraft] = useState<BotLocalAccessSettings | null>(null);
    const [netText, setNetText] = useState('');
    const [credName, setCredName] = useState('');
    const [credUser, setCredUser] = useState('');
    const [credPassword, setCredPassword] = useState('');
    const [credPrivateKey, setCredPrivateKey] = useState('');
    const [credPassphrase, setCredPassphrase] = useState('');
    const [saving, setSaving] = useState(false);
    const [notice, setNotice] = useState('');
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !saving });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!saving) onClose(); } });

    useEffect(() => {
        let live = true;
        GetBotLocalAccess().then((s: BotLocalAccessState) => {
            if (!live || !s) return;
            setState(s);
            setDraft({ ...s.settings, permission: localPermission(s.settings?.permission) });
            setNetText((s.settings.net_allow || []).join('\n'));
        }).catch((error: unknown) => setNotice(error instanceof Error ? error.message : String(error)));
        return () => { live = false; };
    }, []);

    const patch = (p: Partial<BotLocalAccessSettings>) => setDraft(d => (d ? { ...d, ...p } : d));
    const roots = draft?.roots || [];
    const legacyMode = localPermission(draft?.permission);
    const mbotAccess = (draft?.callers || {}).mbot || {};
    const filesMode = localAccessMode(mbotAccess.files, legacyMode);
    const networkMode = localAccessMode(mbotAccess.network, legacyMode);
    const authMode: 'ask' | 'full' = filesMode === 'full' && networkMode === 'full' ? 'full' : 'ask';
    const credentials = state?.credentials || [];
    const audit = state?.audit || [];
    const mcpAllow = draft?.mcp_allow || [];

    const updateAuthMode = (value: 'ask' | 'full') => {
        setDraft(d => {
            if (!d) return d;
            const legacy = localPermission(d.permission);
            const current = (d.callers && d.callers.mbot) || {};
            const curFiles = localAccessMode(current.files, legacy);
            const curNetwork = localAccessMode(current.network, legacy);
            const nextMbot = value === 'full'
                ? { files: 'full' as const, network: 'full' as const }
                : {
                    files: curFiles === 'denied' ? ('denied' as const) : ('ask' as const),
                    network: curNetwork === 'denied' ? ('denied' as const) : ('ask' as const),
                };
            return {
                ...d,
                permission: value,
                callers: { ...(d.callers || {}), mbot: nextMbot },
            };
        });
    };

    const updateMode = (kind: 'files' | 'network', value: BotLocalAccessMode) => {
        setDraft(d => {
            if (!d) return d;
            const legacy = localPermission(d.permission);
            const current = (d.callers && d.callers.mbot) || {};
            const nextMbot = {
                files: localAccessMode(current.files, legacy),
                network: localAccessMode(current.network, legacy),
            };
            if (kind === 'files') nextMbot.files = value;
            else nextMbot.network = value;
            return { ...d, callers: { ...(d.callers || {}), mbot: nextMbot } };
        });
    };

    const addFolder = async () => {
        try {
            const picked = await PickBotLocalAccessFolder();
            if (picked && !roots.some(r => r.path === picked)) patch({ roots: [...roots, { path: picked, write: false }] });
        } catch (error) {
            setNotice(error instanceof Error ? error.message : String(error));
        }
    };

    const save = async () => {
        if (!draft || saving) return;
        setSaving(true);
        setNotice('');
        try {
            const legacy = localPermission(draft.permission);
            const current = (draft.callers || {}).mbot || {};
            const files = localAccessMode(current.files, legacy);
            const network = localAccessMode(current.network, legacy);
            const next: BotLocalAccessSettings = {
                ...draft,
                callers: { ...(draft.callers || {}), mbot: { files, network } },
                permission: files === 'full' ? 'full' : 'ask',
                net_allow: netText.split('\n').map(s => s.trim()).filter(Boolean),
            };
            if (draft.mcp_allow !== undefined && draft.mcp_allow !== null) next.mcp_allow = draft.mcp_allow;
            const saved: BotLocalAccessState = await SaveBotLocalAccess(next);
            setState(saved);
            onClose();
        } catch (error) {
            setNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setSaving(false);
        }
    };

    const addCredential = async () => {
        if (saving) return;
        setSaving(true);
        setNotice('');
        try {
            const saved: BotLocalAccessState = await SaveBotLocalAccessCredential(
                credName.trim(), credUser.trim(), credPassword, credPrivateKey, credPassphrase,
            );
            setState(saved);
            setCredName('');
            setCredUser('');
            setCredPassword('');
            setCredPrivateKey('');
            setCredPassphrase('');
        } catch (error) {
            setNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setSaving(false);
        }
    };

    const removeCredential = async (name: string) => {
        if (saving) return;
        setSaving(true);
        setNotice('');
        try {
            const saved: BotLocalAccessState = await DeleteBotLocalAccessCredential(name);
            setState(saved);
        } catch (error) {
            setNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setSaving(false);
        }
    };

    const renderModes = (kind: 'files' | 'network', label: string, value: BotLocalAccessMode) => (
        <div className="bot-local-dialog__permission" role="radiogroup" aria-label={label} data-testid={'bot-local-' + kind + '-mode'}>
            <p className="bot-llm-dialog__label">{label}</p>
            {(['ask', 'full', 'denied'] as const).map(mode => (
                <div
                    className={'bot-llm-dialog__option' + (value === mode ? ' is-selected' : '') + (saving ? ' is-disabled' : '')}
                    key={mode}
                    onClick={() => { if (!saving) updateMode(kind, mode); }}
                >
                    <label className="bot-llm-dialog__radio">
                        <input
                            type="radio"
                            name={'bot-local-' + kind + '-mode'}
                            value={mode}
                            checked={value === mode}
                            disabled={saving}
                            data-testid={'bot-local-' + kind + '-mode-' + mode}
                            onChange={() => updateMode(kind, mode)}
                        />
                        <span>{mode === 'ask' ? w.ask : mode === 'full' ? w.full : w.denied}</span>
                    </label>
                    <p className="bot-llm-dialog__subhint">{mode === 'ask' ? w.askHint : mode === 'full' ? w.fullHint : w.deniedHint}</p>
                </div>
            ))}
        </div>
    );

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-local-dialog" tabIndex={-1} {...dialogProps}>
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={saving} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    <h4 className="bot-llm-dialog__section">{w.title}</h4>
                    <p className="bot-llm-dialog__hint">{w.hint}</p>
                    {state ? <p className="bot-llm-dialog__status" data-testid="bot-local-link">{state.connected ? w.linkOn : (w.linkOff + (state.link_error ? ' (' + state.link_error + ')' : ''))}</p> : null}
                    {!draft ? <p className="bot-llm-dialog__subhint">{w.loading}</p> : (
                        <>
                            <div className="bot-local-dialog__permission" role="radiogroup" aria-label={w.authMode} data-testid="bot-local-auth-mode">
                                <p className="bot-llm-dialog__label">{w.authMode}</p>
                                {(['ask', 'full'] as const).map(mode => (
                                    <div
                                        className={'bot-llm-dialog__option' + (authMode === mode ? ' is-selected' : '') + (saving ? ' is-disabled' : '')}
                                        key={mode}
                                        onClick={() => { if (!saving) updateAuthMode(mode); }}
                                    >
                                        <label className="bot-llm-dialog__radio">
                                            <input
                                                type="radio"
                                                name="bot-local-auth-mode"
                                                value={mode}
                                                checked={authMode === mode}
                                                disabled={saving}
                                                data-testid={'bot-local-auth-mode-' + mode}
                                                onChange={() => updateAuthMode(mode)}
                                            />
                                            <span>{mode === 'ask' ? w.ask : w.full}</span>
                                        </label>
                                        <p className="bot-llm-dialog__subhint">{mode === 'ask' ? w.authModeAskHint : w.authModeFullHint}</p>
                                    </div>
                                ))}
                            </div>
                            {renderModes('files', w.filesMode, filesMode)}
                            <div className="bot-setting-row">
                                <div className="bot-setting-row__text">
                                    <span className="bot-setting-row__title">{w.files}</span>
                                </div>
                                <label className="bot-switch">
                                    <input type="checkbox" checked={draft.files_enabled} disabled={saving} data-testid="bot-local-files" onChange={e => patch({ files_enabled: e.target.checked })} />
                                    <span className="bot-switch__track" aria-hidden="true" />
                                </label>
                            </div>
                            <div className={'bot-local-dialog__group' + (draft.files_enabled ? '' : ' is-disabled')}>
                                <p className="bot-llm-dialog__label">{w.folders}</p>
                                <p className="bot-llm-dialog__subhint">{w.foldersHint}</p>
                                <ul className="bot-local-dialog__roots" data-testid="bot-local-roots">
                                    {roots.map((r, i) => (
                                        <li key={r.path} className="bot-local-dialog__root">
                                            <span className="bot-local-dialog__path" title={r.path}>{r.path}</span>
                                            <label className="bot-local-dialog__write">
                                                <input type="checkbox" checked={r.write} disabled={saving || !draft.files_enabled} onChange={e => patch({ roots: roots.map((x, j) => (j === i ? { ...x, write: e.target.checked } : x)) })} />
                                                {w.write}
                                            </label>
                                            <button type="button" className="btn-secondary bot-local-dialog__remove" disabled={saving || !draft.files_enabled} onClick={() => patch({ roots: roots.filter((_, j) => j !== i) })}>{w.remove}</button>
                                        </li>
                                    ))}
                                </ul>
                                <button type="button" className="btn-secondary" disabled={saving || !draft.files_enabled} data-testid="bot-local-add" onClick={() => { void addFolder(); }}>{w.add}</button>
                                <label className="bot-local-dialog__field">
                                    <span>{w.maxSize}</span>
                                    <input type="number" className="form-input" min={1} max={4096} value={draft.max_transfer_mb} disabled={saving || !draft.files_enabled} onChange={e => patch({ max_transfer_mb: Number(e.target.value) || 0 })} />
                                </label>
                            </div>
                            {renderModes('network', w.networkMode, networkMode)}
                            <div className="bot-setting-row">
                                <div className="bot-setting-row__text">
                                    <span className="bot-setting-row__title">{w.network}</span>
                                </div>
                                <label className="bot-switch">
                                    <input type="checkbox" checked={draft.network_enabled} disabled={saving} data-testid="bot-local-network" onChange={e => patch({ network_enabled: e.target.checked })} />
                                    <span className="bot-switch__track" aria-hidden="true" />
                                </label>
                            </div>
                            <div className={'bot-local-dialog__group' + (draft.network_enabled ? '' : ' is-disabled')}>
                                <label className="bot-local-dialog__field bot-local-dialog__field--block">
                                    <span>{w.netAllow}</span>
                                    <textarea className="form-input" rows={3} value={netText} disabled={saving || !draft.network_enabled} data-testid="bot-local-net-allow" onChange={e => setNetText(e.target.value)} />
                                </label>
                                <p className="bot-llm-dialog__subhint">{w.netHint}</p>
                                <label className="bot-local-dialog__field">
                                    <span>{w.idle}</span>
                                    <input type="number" className="form-input" min={1} value={draft.tunnel_idle_minutes} disabled={saving || !draft.network_enabled} onChange={e => patch({ tunnel_idle_minutes: Number(e.target.value) || 0 })} />
                                </label>
                            </div>
                            {filesMode === 'ask' || networkMode === 'ask' ? (
                                <label className="bot-local-dialog__field">
                                    <span>{w.confirm}</span>
                                    <input type="number" className="form-input" min={10} max={600} value={draft.confirm_seconds} disabled={saving} data-testid="bot-local-confirm" onChange={e => patch({ confirm_seconds: Number(e.target.value) || 0 })} />
                                </label>
                            ) : null}
                            {mcpAllow.length > 0 ? (
                                <div className="bot-local-dialog__group" data-testid="bot-local-mcp-allow">
                                    <p className="bot-llm-dialog__label">{w.mcpAllow}</p>
                                    <p className="bot-llm-dialog__subhint">{w.mcpAllowHint}</p>
                                    <ul className="bot-local-dialog__roots">
                                        {mcpAllow.map(name => (
                                            <li key={name} className="bot-local-dialog__root">
                                                <span className="bot-local-dialog__path">{name}</span>
                                                <button
                                                    type="button"
                                                    className="btn-secondary bot-local-dialog__remove"
                                                    disabled={saving}
                                                    data-testid={'bot-local-mcp-remove-' + name}
                                                    onClick={() => patch({ mcp_allow: mcpAllow.filter(x => x !== name) })}
                                                >{w.remove}</button>
                                            </li>
                                        ))}
                                    </ul>
                                </div>
                            ) : null}
                            {((draft.approved || []).length > 0 || mcpAllow.length > 0) ? (
                                <p className="bot-llm-dialog__subhint">
                                    {(draft.approved || []).length > 0 ? w.approved((draft.approved || []).length) + ' ' : ''}
                                    <button type="button" className="btn-link" data-testid="bot-local-clear" disabled={saving} onClick={() => patch({ approved: [], mcp_allow: [] })}>{w.clear}</button>
                                </p>
                            ) : null}
                            <div className="bot-local-dialog__group" data-testid="bot-local-credentials">
                                <p className="bot-llm-dialog__label">{w.credentials}</p>
                                <p className="bot-llm-dialog__subhint">{w.credentialsHint}</p>
                                <ul className="bot-local-dialog__roots">
                                    {credentials.map(c => (
                                        <li key={c.name} className="bot-local-dialog__root">
                                            <span className="bot-local-dialog__path">{c.name} ({c.user})</span>
                                            <button
                                                type="button"
                                                className="btn-secondary bot-local-dialog__remove"
                                                disabled={saving}
                                                data-testid={'bot-local-credential-delete-' + c.name}
                                                onClick={() => { void removeCredential(c.name); }}
                                            >{w.remove}</button>
                                        </li>
                                    ))}
                                </ul>
                                <div className="bot-local-dialog__credential-form">
                                    <input className="form-input" placeholder={w.credName} value={credName} disabled={saving} data-testid="bot-local-credential-name" onChange={e => setCredName(e.target.value)} />
                                    <input className="form-input" placeholder={w.credUser} value={credUser} disabled={saving} data-testid="bot-local-credential-user" onChange={e => setCredUser(e.target.value)} />
                                    <input className="form-input" type="password" placeholder={w.credPassword} value={credPassword} disabled={saving} data-testid="bot-local-credential-password" onChange={e => setCredPassword(e.target.value)} />
                                    <textarea className="form-input" rows={2} placeholder={w.credPrivateKey} value={credPrivateKey} disabled={saving} data-testid="bot-local-credential-private-key" onChange={e => setCredPrivateKey(e.target.value)} />
                                    <input className="form-input" type="password" placeholder={w.credPassphrase} value={credPassphrase} disabled={saving} data-testid="bot-local-credential-passphrase" onChange={e => setCredPassphrase(e.target.value)} />
                                    <button
                                        type="button"
                                        className="btn-secondary"
                                        disabled={saving || !credName.trim() || !credUser.trim() || (!credPassword && !credPrivateKey.trim())}
                                        data-testid="bot-local-credential-add"
                                        onClick={() => { void addCredential(); }}
                                    >{w.credSave}</button>
                                </div>
                            </div>
                            {audit.length > 0 ? (
                                <div className="bot-local-dialog__group" data-testid="bot-local-audit">
                                    <p className="bot-llm-dialog__label">{w.audit}</p>
                                    <ul className="bot-local-dialog__roots">
                                        {audit.slice(0, 8).map((entry, i) => (
                                            <li key={entry.at + ':' + entry.op + ':' + i} className="bot-local-dialog__root">
                                                <span className="bot-local-dialog__path">
                                                    {entry.at} · {entry.op} · {entry.result}{entry.path ? ' · ' + entry.path : ''}{entry.host ? ' · ' + entry.host + (entry.port ? ':' + entry.port : '') : ''}
                                                </span>
                                            </li>
                                        ))}
                                    </ul>
                                </div>
                            ) : null}
                        </>
                    )}
                    {notice ? <p className="bot-llm-dialog__notice" role="status">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving}>{w.cancel}</button>
                    <button type="button" className="btn-primary" data-testid="bot-local-save" onClick={() => { void save(); }} disabled={saving || !draft}>{w.save}</button>
                </div>
            </div>
        </div>
    );
}

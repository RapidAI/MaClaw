import { useCallback, useEffect, useId, useRef, useState } from 'react';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { ConfirmGoPluginCatalog, ConfirmGoPluginTrust, DisableGoPlugin, EnableGoPlugin, GetGoPluginSettings, InstallGoPlugin, InstallGoPluginFromCatalog, ListGoPluginCatalog, ListGoPlugins, OpenGoPluginDir, OpenGoPluginUserDir, PurchaseGoPlugin, RebuildGoPlugin, RemoveGoPlugin, SaveGoPluginSettings, SelectGoPluginZip, SelectProjectDir, TailGoPluginLog, TestGoPluginDir } from '../../../wailsjs/go/main/App';
import { EventsOn } from '../../../wailsjs/runtime';
import { useDialog } from '../CustomDialog';
import { pluginCatalogControls, pluginCatalogHashMessage, pluginTrustMessage, type PluginCatalogRow } from './pluginCatalog';
import './PluginManagementPanel.css';

export interface GoPluginToolInfo {
    name: string;
    description?: string;
}

export interface GoPluginCommandInfo {
    name: string;
    description?: string;
    input_hint?: string;
}

export interface GoPluginRow {
    name: string;
    version?: string;
    description?: string;
    scope: string;
    status: string;
    last_error?: string;
    tool_count?: number;
    tools?: GoPluginToolInfo[];
    commands?: GoPluginCommandInfo[];
    has_settings?: boolean;
    module?: string;
    entry?: string;
    sdk_api?: string;
    source_sha256?: string;
    pid?: number;
    compile_ms?: number;
    hooks?: string[];
    advanced_grants?: string[];
    permissions?: string[];
    channel?: string;
    ui_enabled?: boolean;
    ui_title?: string;
    shadowed?: boolean;
}

export interface PluginSettingFieldView {
    key: string;
    type: string;
    title: string;
    description?: string;
    default?: string;
    options?: string[];
    secret: boolean;
    required: boolean;
    value: string;
    has_value: boolean;
    overridden: boolean;
}

export interface PluginSettingsDescriptor {
    plugin_name: string;
    scope: string;
    revision: number;
    fields: PluginSettingFieldView[];
}

const STATUS_LABEL: Record<string, string> = {
    empty: '空',
    untrusted: '未信任',
    compiling: '编译中',
    build_failed: '编译失败',
    toolchain_missing: '未找到 Go 工具链',
    unsupported_platform: '平台不支持',
    host_too_old: '宿主版本过旧',
    running: '运行中',
    unhealthy: '不健康',
    disabled: '已停用',
};

const STATUS_TONE: Record<string, 'neutral' | 'info' | 'success' | 'warning' | 'danger'> = {
    empty: 'neutral',
    untrusted: 'warning',
    compiling: 'info',
    build_failed: 'danger',
    toolchain_missing: 'warning',
    unsupported_platform: 'warning',
    host_too_old: 'warning',
    running: 'success',
    unhealthy: 'danger',
    disabled: 'neutral',
};

function statusLabel(status: string): string {
    return STATUS_LABEL[status] || status || '空';
}

function statusTone(status: string): string {
    return STATUS_TONE[status] || 'neutral';
}

function pricingLabel(pricing: string): string {
    if (pricing === 'free') return '免费';
    if (pricing === 'paid') return '付费';
    if (pricing === 'freemium') return '增值';
    return pricing;
}

const SOURCE_PLACEHOLDER: Record<'dir' | 'git' | 'zip', string> = {
    dir: '例如 D:\\plugins\\hello',
    git: '例如 https://github.com/user/hello-plugin.git',
    zip: '例如 D:\\downloads\\hello-plugin.zip',
};

const SOURCE_HINT: Record<'dir' | 'git' | 'zip', string> = {
    dir: '指向本机上包含插件源码的目录，安装时会自动编译。',
    git: '填写公开的 git 仓库地址，克隆后自动编译。',
    zip: '选择已下载的插件 zip 压缩包。',
};

export function PluginManagementPanel({
    projectDir = '',
    catalogRows,
    onOpenPluginUI,
    onNewPluginTask,
}: {
    projectDir?: string;
    catalogRows?: PluginCatalogRow[];
    onOpenPluginUI?: (name: string) => void;
    onNewPluginTask?: () => void;
}) {
    const { showConfirm } = useDialog();
    const [rows, setRows] = useState<GoPluginRow[]>([]);
    const [catalog, setCatalog] = useState<PluginCatalogRow[]>(catalogRows || []);
    const [error, setError] = useState('');
    const [installOpen, setInstallOpen] = useState(false);
    const [installError, setInstallError] = useState('');
    const [detail, setDetail] = useState('');
    const [logText, setLogText] = useState('');
    const [settingsTarget, setSettingsTarget] = useState<{ name: string; scope: string } | null>(null);
    const [settingsDescriptor, setSettingsDescriptor] = useState<PluginSettingsDescriptor | null>(null);
    const [settingsError, setSettingsError] = useState('');
    const [settingsSaving, setSettingsSaving] = useState(false);

    const viewRef = useRef({ projectDir, catalogRows });
    viewRef.current = { projectDir, catalogRows };
    const reloadGen = useRef(0);
    const reload = useCallback(async () => {
        if (projectDir !== viewRef.current.projectDir || catalogRows !== viewRef.current.catalogRows) {
            return;
        }
        const gen = ++reloadGen.current;
        try {
            const list = await ListGoPlugins(projectDir);
            if (gen !== reloadGen.current) return;
            setRows((list || []) as GoPluginRow[]);
            if (catalogRows) {
                setCatalog(catalogRows);
                return;
            }
            const remote = await ListGoPluginCatalog();
            if (gen !== reloadGen.current) return;
            setCatalog((remote || []).map(row => ({
                id: row.id,
                name: row.name,
                pricing: row.pricing,
                owned: row.owned,
                enterpriseAuthorized: row.enterprise_authorized,
            })));
        } catch (err) {
            if (gen !== reloadGen.current) return;
            throw err;
        }
    }, [catalogRows, projectDir]);

    useEffect(() => {
        let gone = false;
        void reload().catch((err: unknown) => {
            if (!gone) setError(String((err as Error)?.message || err || ''));
        });
        const off = EventsOn('go-plugin-state', () => { void reload(); });
        return () => {
            gone = true;
            reloadGen.current += 1;
            if (typeof off === 'function') off();
        };
    }, [reload]);

    const openSettings = async (name: string, scope: string) => {
        setSettingsError('');
        try {
            const desc = (await GetGoPluginSettings(name, scope, projectDir)) as PluginSettingsDescriptor;
            setSettingsTarget({ name, scope });
            setSettingsDescriptor(desc);
        } catch (err) {
            setError(String((err as Error)?.message || err || '无法加载插件配置'));
        }
    };

    const submitSettings = async (updates: Record<string, { value: string; delete?: boolean; preserve?: boolean }>, revision: number) => {
        if (!settingsTarget || settingsSaving) return;
        setSettingsError('');
        setSettingsSaving(true);
        try {
            const updated = (await SaveGoPluginSettings(settingsTarget.name, settingsTarget.scope, projectDir, updates, revision)) as PluginSettingsDescriptor;
            setSettingsDescriptor(updated);
            setSettingsTarget(null);
            await reload();
        } catch (err) {
            setSettingsError(String((err as Error)?.message || err || '保存配置失败'));
        } finally {
            setSettingsSaving(false);
        }
    };

    const acceptTrust = async (name: string, pluginScope: string, hash: string, permissions: string[]) => {
        const ok = await showConfirm(pluginTrustMessage(hash, permissions), '信任插件');
        if (!ok) return;
        const result = await ConfirmGoPluginTrust(name, pluginScope, hash, projectDir);
        if (result?.error) setError(result.error);
        await reload();
    };

    const acceptCatalog = async (name: string, pluginScope: string, hash: string) => {
        const ok = await showConfirm(pluginCatalogHashMessage(hash), '确认目录安装');
        if (!ok) return;
        const result = await ConfirmGoPluginCatalog(name, pluginScope, hash, projectDir);
        if (result?.error) setError(result.error);
        await reload();
    };

    const purchaseCatalog = async (id: string) => {
        setError('');
        const result = await PurchaseGoPlugin(id);
        if (result?.error) setError(result.error);
        await reload();
    };

    const installCatalog = async (id: string) => {
        setError('');
        const result = await InstallGoPluginFromCatalog({ id, scope: 'user', project_dir: projectDir });
        if (result?.error) {
            setError(result.error);
            return;
        }
        if (result?.trust_required) {
            await acceptCatalog(result.name, result.scope || 'user', result.source_sha256);
            return;
        }
        await reload();
    };

    const openInstall = () => {
        setInstallError('');
        setInstallOpen(true);
    };

    const submitInstall = async (req: { kind: 'dir' | 'git' | 'zip'; source: string; scope: 'user' | 'project' }) => {
        setError('');
        const result = await InstallGoPlugin({ kind: req.kind, source: req.source, scope: req.scope, project_dir: req.scope === 'project' ? projectDir : '' });
        if (result?.error) {
            setInstallError(result.error);
            return;
        }
        setInstallOpen(false);
        if (result?.trust_required) {
            await acceptTrust(result.name, result.scope, result.source_sha256, result.permissions || []);
            return;
        }
        await reload();
    };

    const busyName = rows.some(row => row.status === 'compiling');

    return (
        <div data-testid="plugins-page" className="plg-panel">
            <header className="plg-header">
                <div className="plg-header__text">
                    <h1 className="plg-header__title">插件</h1>
                    <p className="plg-header__desc">安装本地 Go 插件，管理信任、运行时配置、斜杠命令与注册的工具。</p>
                </div>
                {onNewPluginTask ? (
                    <button type="button" className="btn-secondary" data-testid="plugins-new-task" onClick={onNewPluginTask}>新建插件</button>
                ) : null}
                <div className="plg-header__actions">
                    <button type="button" className="btn-secondary" data-testid="plugins-open-user-dir" onClick={() => { void OpenGoPluginUserDir(); }}>打开用户插件目录</button>
                    <button type="button" className="btn-primary" data-testid="plugins-install" onClick={openInstall}>安装</button>
                </div>
            </header>
            {error ? (
                <div className="plg-alert" role="alert">
                    <span className="plg-alert__title">出错了</span>
                    <span className="plg-alert__text">{error}</span>
                </div>
            ) : null}
            {rows.length === 0 ? (
                <div data-testid="plugins-empty" className="plg-empty">
                    <div className="plg-empty__icon" aria-hidden="true">
                        <svg viewBox="0 0 24 24" width="26" height="26" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
                            <path d="M12 3v3M12 18v3M3 12h3M18 12h3" />
                            <rect x="7" y="7" width="10" height="10" rx="2.4" />
                            <circle cx="12" cy="12" r="1.6" />
                        </svg>
                    </div>
                    <p className="plg-empty__title">还没有插件。</p>
                    <p className="plg-empty__hint">从本地目录、git 仓库或 zip 包安装插件，编译成功后会注册为助手可用的工具与斜杠命令。</p>
                    <button type="button" className="btn-primary" onClick={openInstall}>安装</button>
                </div>
            ) : (
                <ul className="plg-list">
                    {rows.map(row => (
                        <li key={`${row.scope}:${row.name}`} data-testid={`plugins-row-${row.name}`} className="plg-card">
                            <div className="plg-card__head">
                                <span className="plg-card__name">{row.name}</span>
                                {row.version ? <span className="plg-tag">v{row.version}</span> : null}
                                <span className="plg-tag">{row.scope === 'project' ? '项目' : '用户'}</span>
                                <span className="plg-tag">工具 {row.tool_count || 0}</span>
                                {(row.commands?.length || 0) > 0 ? <span className="plg-tag">命令 {row.commands?.length}</span> : null}
                                <span className="plg-status" data-tone={statusTone(row.status)} data-testid={`plugins-status-${row.name}`}>
                                    <span className="plg-status__dot" aria-hidden="true" />
                                    {statusLabel(row.status)}
                                </span>
                            </div>
                            {row.shadowed ? <p className="plg-note plg-note--warning">已被项目同名插件覆盖，未加载</p> : null}
                            {row.last_error ? <p className="plg-note plg-note--danger">{row.last_error}</p> : null}
                            <div className="plg-card__actions">
                                {row.status === 'untrusted' ? (
                                    <button type="button" className="btn-primary btn--xs" data-testid={`plugins-trust-${row.name}`} onClick={() => {
                                        if (row.channel === 'catalog') void acceptCatalog(row.name, row.scope, row.source_sha256 || '');
                                        else void acceptTrust(row.name, row.scope, row.source_sha256 || '', row.permissions || []);
                                    }}>查看并信任</button>
                                ) : null}
                                {row.ui_enabled && row.status === 'running' ? (
                                    <button type="button" className="btn-primary btn--xs" data-testid={`plugins-open-ui-${row.name}`} onClick={() => onOpenPluginUI?.(row.name)}>打开界面</button>
                                ) : null}
                                {row.has_settings ? (
                                    <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-settings-${row.name}`} onClick={() => { void openSettings(row.name, row.scope); }}>配置</button>
                                ) : null}
                                <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-enable-${row.name}`} disabled={row.status === 'compiling'} onClick={() => { void EnableGoPlugin(row.name, row.scope, projectDir).then(reload); }}>启用</button>
                                <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-disable-${row.name}`} onClick={() => { void DisableGoPlugin(row.name, row.scope, projectDir).then(reload); }}>停用</button>
                                <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-rebuild-${row.name}`} disabled={row.status === 'compiling'} onClick={() => { void RebuildGoPlugin(row.name, row.scope, projectDir).then(reload); }}>重建</button>
                                <button type="button" className="btn-secondary btn--xs btn-danger" data-testid={`plugins-remove-${row.name}`} onClick={() => { void RemoveGoPlugin(row.name, row.scope, projectDir).then(reload); }}>删除</button>
                                <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-open-dir-${row.name}`} onClick={() => { void OpenGoPluginDir(row.name, row.scope, projectDir); }}>打开源码目录</button>
                                <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-log-${row.name}`} onClick={() => { void TailGoPluginLog(row.name, row.scope, projectDir).then(text => { setDetail(`${row.scope}:${row.name}`); setLogText(text || ''); }); }}>查看日志</button>
                                <button type="button" className="btn-secondary btn--xs" data-active={detail === `${row.scope}:${row.name}`} aria-expanded={detail === `${row.scope}:${row.name}`} onClick={() => setDetail(detail === `${row.scope}:${row.name}` ? '' : `${row.scope}:${row.name}`)}>详情</button>
                            </div>
                            {detail === `${row.scope}:${row.name}` ? (
                                <div data-testid={`plugins-detail-${row.name}`} className="plg-detail">
                                    {row.description ? <p className="plg-detail__desc">{row.description}</p> : null}
                                    <dl className="plg-detail__meta">
                                        <div><dt>module</dt><dd>{row.module}</dd></div>
                                        <div><dt>entry</dt><dd>{row.entry}</dd></div>
                                        <div><dt>sdk</dt><dd>{row.sdk_api}</dd></div>
                                        <div><dt>哈希</dt><dd>{(row.source_sha256 || '').slice(0, 12)}</dd></div>
                                        <div><dt>pid</dt><dd>{row.pid || 0}</dd></div>
                                        <div><dt>编译</dt><dd>{row.compile_ms || 0}ms</dd></div>
                                        <div><dt>hook</dt><dd>{(row.hooks || []).join(', ') || '无'}</dd></div>
                                        <div><dt>授权</dt><dd>{(row.advanced_grants || []).join(', ') || '无'}</dd></div>
                                        <div><dt>来源</dt><dd>{row.channel === 'catalog' ? '目录' : '本地'}</dd></div>
                                        {(row.tools?.length || 0) > 0 ? (
                                            <div><dt>工具</dt><dd>{row.tools?.map(t => t.name).join(', ')}</dd></div>
                                        ) : null}
                                        {(row.commands?.length || 0) > 0 ? (
                                            <div>
                                                <dt>斜杠命令</dt>
                                                <dd>
                                                    {row.commands?.map(c => [
                                                        `/${c.name}`,
                                                        c.input_hint || '',
                                                        c.description ? `— ${c.description}` : '',
                                                    ].filter(Boolean).join(' ')).join('；')}
                                                </dd>
                                            </div>
                                        ) : null}
                                    </dl>
                                    {logText ? <pre className="plg-detail__log">{logText}</pre> : null}
                                </div>
                            ) : null}
                        </li>
                    ))}
                </ul>
            )}
            {catalog.length > 0 ? (
                <section data-testid="plugins-catalog" className="plg-section">
                    <h2 className="plg-section__title">目录</h2>
                    <ul className="plg-catalog">
                        {catalog.map(row => {
                            const controls = pluginCatalogControls(row);
                            return (
                                <li key={row.id} data-testid={`plugins-catalog-${row.id}`} className="plg-catalog__row">
                                    <span className="plg-catalog__name">{row.name}</span>
                                    <span className="plg-tag">{pricingLabel(row.pricing)}</span>
                                    <div className="plg-catalog__actions">
                                        {controls.buy ? <button type="button" className="btn-primary btn--xs" data-testid={`plugins-catalog-buy-${row.id}`} onClick={() => { void purchaseCatalog(row.id); }}>购买</button> : null}
                                        {controls.install ? <button type="button" className="btn-secondary btn--xs" data-testid={`plugins-catalog-install-${row.id}`} onClick={() => { void installCatalog(row.id); }}>从目录安装</button> : null}
                                    </div>
                                </li>
                            );
                        })}
                    </ul>
                </section>
            ) : null}
            {installOpen ? (
                <PluginInstallDialog
                    projectDir={projectDir}
                    busyName={busyName}
                    error={installError}
                    onClose={() => setInstallOpen(false)}
                    onSubmit={submitInstall}
                />
            ) : null}
            {settingsTarget && settingsDescriptor ? (
                <PluginSettingsDialog
                    descriptor={settingsDescriptor}
                    error={settingsError}
                    saving={settingsSaving}
                    onClose={() => { if (!settingsSaving) setSettingsTarget(null); }}
                    onSubmit={submitSettings}
                />
            ) : null}
        </div>
    );
}

type PluginInstallRequest = { kind: 'dir' | 'git' | 'zip'; source: string; scope: 'user' | 'project' };

function PluginSettingsDialog({
    descriptor,
    error,
    saving,
    onClose,
    onSubmit,
}: {
    descriptor: PluginSettingsDescriptor;
    error: string;
    saving: boolean;
    onClose: () => void;
    onSubmit: (updates: Record<string, { value: string; delete?: boolean; preserve?: boolean }>, revision: number) => void | Promise<void>;
}) {
    const dialogRef = useRef<HTMLFormElement | null>(null);
    const titleId = useId();
    const safeClose = () => { if (!saving) onClose(); };
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(safeClose);
    const formDialogProps = dialogProps as unknown as React.HTMLAttributes<HTMLFormElement>;
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: safeClose });
    const [draft, setDraft] = useState<Record<string, string>>(() => {
        const init: Record<string, string> = {};
        for (const f of descriptor.fields || []) {
            init[f.key] = f.secret ? '' : (f.value ?? '');
        }
        return init;
    });
    const [clearedSecrets, setClearedSecrets] = useState<Record<string, boolean>>({});
    const fields = descriptor.fields || [];

    const handleSubmit = (event: React.FormEvent) => {
        event.preventDefault();
        if (saving || fields.length === 0) return;
        const updates: Record<string, { value: string; delete?: boolean; preserve?: boolean }> = {};
        for (const f of fields) {
            const val = draft[f.key] ?? '';
            if (f.secret) {
                if (clearedSecrets[f.key]) {
                    updates[f.key] = { value: '', delete: true };
                } else if (val === '' && f.has_value) {
                    updates[f.key] = { value: '', preserve: true };
                } else {
                    updates[f.key] = { value: val };
                }
            } else {
                updates[f.key] = { value: val };
            }
        }
        void onSubmit(updates, descriptor.revision || 0);
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop plg-installer-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <form
                ref={dialogRef}
                className="plg-installer"
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="plugins-settings-dialog"
                tabIndex={-1}
                {...formDialogProps}
                onSubmit={handleSubmit}
            >
                <div className="plg-installer__head">
                    <div className="plg-installer__headrow">
                        <h2 id={titleId} className="plg-installer__title">插件配置：{descriptor.plugin_name}</h2>
                        <button type="button" className="modal-close" aria-label="关闭" disabled={saving} onClick={onClose}>×</button>
                    </div>
                    <p className="plg-installer__desc">配置保存在本机 SQLite 中，保存后即时热推送到运行中的插件，无需重新编译。</p>
                </div>
                <div className="plg-installer__body">
                    {error ? (
                        <div className="plg-alert" role="alert">
                            <span className="plg-alert__title">出错了</span>
                            <span className="plg-alert__text">{error}</span>
                        </div>
                    ) : null}
                    {fields.length === 0 ? (
                        <p className="plg-field__hint">该插件未声明可配置项。</p>
                    ) : fields.map(field => (
                        <div key={field.key} className="plg-field">
                            <label className="plg-field__label" htmlFor={`plg-setting-${field.key}`}>
                                {field.title || field.key}
                                {field.required ? ' *' : ''}
                            </label>
                            {field.type === 'boolean' ? (
                                <select
                                    id={`plg-setting-${field.key}`}
                                    className="plg-source-row__input"
                                    data-testid={`plugins-setting-${field.key}`}
                                    value={draft[field.key] === 'true' ? 'true' : 'false'}
                                    onChange={e => setDraft(prev => ({ ...prev, [field.key]: e.target.value }))}
                                >
                                    <option value="false">false</option>
                                    <option value="true">true</option>
                                </select>
                            ) : field.type === 'select' && (field.options?.length || 0) > 0 ? (
                                <select
                                    id={`plg-setting-${field.key}`}
                                    className="plg-source-row__input"
                                    data-testid={`plugins-setting-${field.key}`}
                                    value={draft[field.key] ?? ''}
                                    onChange={e => setDraft(prev => ({ ...prev, [field.key]: e.target.value }))}
                                >
                                    {(field.options || []).map(opt => (
                                        <option key={opt} value={opt}>{opt}</option>
                                    ))}
                                </select>
                            ) : (
                                <div className="plg-source-row">
                                    <input
                                        id={`plg-setting-${field.key}`}
                                        type={field.secret ? 'password' : field.type === 'number' ? 'number' : 'text'}
                                        className="plg-source-row__input"
                                        data-testid={`plugins-setting-${field.key}`}
                                        value={draft[field.key] ?? ''}
                                        placeholder={field.secret && field.has_value ? '已设置（留空保留原值）' : (field.default || '')}
                                        autoComplete="off"
                                        onChange={e => {
                                            setClearedSecrets(prev => ({ ...prev, [field.key]: false }));
                                            setDraft(prev => ({ ...prev, [field.key]: e.target.value }));
                                        }}
                                    />
                                    {field.secret && field.has_value ? (
                                        <button
                                            type="button"
                                            className="btn-secondary btn--sm"
                                            disabled={saving}
                                            onClick={() => {
                                                setClearedSecrets(prev => ({ ...prev, [field.key]: true }));
                                                setDraft(prev => ({ ...prev, [field.key]: '' }));
                                            }}
                                        >
                                            {clearedSecrets[field.key] ? '将清空' : '清空'}
                                        </button>
                                    ) : null}
                                </div>
                            )}
                            {field.description ? <p className="plg-field__hint">{field.description}</p> : null}
                        </div>
                    ))}
                </div>
                <footer className="plg-installer__foot">
                    <div className="plg-installer__actions">
                        <button type="button" className="btn-secondary" disabled={saving} onClick={onClose}>取消</button>
                        <button type="submit" className="btn-primary" data-testid="plugins-settings-save" disabled={saving || fields.length === 0}>
                            {saving ? '保存中…' : '保存并热生效'}
                        </button>
                    </div>
                </footer>
            </form>
        </div>
    );
}

/** Modal 安装插件 dialog. It mounts only while open, so the focus trap and the
 * fresh form share one lifetime: closing cancels the half-typed draft and an
 * install failure is reported inside the dialog instead of the page alert it
 * covers. */
function PluginInstallDialog({
    projectDir,
    busyName,
    error,
    onClose,
    onSubmit,
}: {
    projectDir: string;
    busyName: boolean;
    error: string;
    onClose: () => void;
    onSubmit: (req: PluginInstallRequest) => void | Promise<void>;
}) {
    const dialogRef = useRef<HTMLFormElement | null>(null);
    const sourceRef = useRef<HTMLInputElement | null>(null);
    const [kind, setKind] = useState<'dir' | 'git' | 'zip'>('dir');
    const [source, setSource] = useState('');
    const [scope, setScope] = useState<'user' | 'project'>('user');
    const [testing, setTesting] = useState(false);
    const [testOutput, setTestOutput] = useState<{ ok: boolean; text: string } | null>(null);
    const titleId = useId();
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);
    const formDialogProps = dialogProps as unknown as React.HTMLAttributes<HTMLFormElement>;
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: onClose, initialFocusRef: sourceRef });

    const runSandboxTest = async () => {
        if (!source.trim() || testing) return;
        setTesting(true);
        setTestOutput(null);
        try {
            const res = await TestGoPluginDir(source.trim());
            const ok = Boolean(res?.ok);
            const text = String(res?.transcript || res?.error || (ok ? '沙箱验证通过' : '沙箱验证失败'));
            setTestOutput({ ok, text });
        } catch (err) {
            setTestOutput({ ok: false, text: String((err as Error)?.message || err || '沙箱验证失败') });
        } finally {
            setTesting(false);
        }
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop plg-installer-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <form
                ref={dialogRef}
                className="plg-installer"
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="plugins-install-dialog"
                tabIndex={-1}
                {...formDialogProps}
                onSubmit={event => { event.preventDefault(); void onSubmit({ kind, source, scope }); }}
            >
                <div className="plg-installer__head">
                    <div className="plg-installer__headrow">
                        <h2 id={titleId} className="plg-installer__title">安装插件</h2>
                        <button type="button" className="modal-close" aria-label="关闭" onClick={onClose}>×</button>
                    </div>
                    <p className="plg-installer__desc">选择来源并指定安装范围，插件在编译成功后注册为可用工具与命令。</p>
                </div>
                <div className="plg-installer__body">
                    {error ? (
                        <div className="plg-alert" role="alert">
                            <span className="plg-alert__title">出错了</span>
                            <span className="plg-alert__text">{error}</span>
                        </div>
                    ) : null}
                    <div className="plg-field">
                        <span className="plg-field__label">来源</span>
                        <div className="plg-seg" role="radiogroup" aria-label="来源">
                            <label className="plg-seg__item" data-active={kind === 'dir'}>
                                <input type="radio" name="plugin-kind" className="plg-seg__input" data-testid="plugins-source-dir" checked={kind === 'dir'} onChange={() => setKind('dir')} />
                                本地目录
                            </label>
                            <label className="plg-seg__item" data-active={kind === 'git'}>
                                <input type="radio" name="plugin-kind" className="plg-seg__input" data-testid="plugins-source-git" checked={kind === 'git'} onChange={() => setKind('git')} />
                                git URL
                            </label>
                            <label className="plg-seg__item" data-active={kind === 'zip'}>
                                <input type="radio" name="plugin-kind" className="plg-seg__input" data-testid="plugins-source-zip" checked={kind === 'zip'} onChange={() => setKind('zip')} />
                                zip 文件
                            </label>
                        </div>
                    </div>
                    <div className="plg-field">
                        <label className="plg-field__label" htmlFor="plg-installer-source">路径 / 地址</label>
                        <div className="plg-source-row">
                            <input
                                id="plg-installer-source"
                                ref={sourceRef}
                                className="plg-source-row__input"
                                data-testid="plugins-source-path"
                                value={source}
                                placeholder={SOURCE_PLACEHOLDER[kind]}
                                spellCheck={false}
                                autoComplete="off"
                                onChange={event => setSource(event.target.value)}
                            />
                            {kind === 'dir' ? (
                                <button type="button" className="btn-secondary btn--sm" onClick={() => { void Promise.resolve(SelectProjectDir()).then(path => { if (path) setSource(path); }); }}>浏览</button>
                            ) : null}
                            {kind === 'zip' ? (
                                <button type="button" className="btn-secondary btn--sm" onClick={() => { void Promise.resolve(SelectGoPluginZip()).then(path => { if (path) setSource(path); }); }}>浏览</button>
                            ) : null}
                        </div>
                        <p className="plg-field__hint">{SOURCE_HINT[kind]}</p>
                    </div>
                    {testOutput ? (
                        <div className={`plg-note ${testOutput.ok ? '' : 'plg-note--danger'}`} data-testid="plugins-sandbox-result">
                            <pre className="plg-detail__log">{testOutput.text}</pre>
                        </div>
                    ) : null}
                    <div className="plg-field">
                        <span className="plg-field__label">范围</span>
                        <div className="plg-seg" role="radiogroup" aria-label="范围">
                            <label className="plg-seg__item" data-active={scope === 'user'}>
                                <input type="radio" name="plugin-scope" className="plg-seg__input" data-testid="plugins-scope-user" checked={scope === 'user'} onChange={() => setScope('user')} />
                                用户
                            </label>
                            <label className="plg-seg__item" data-active={scope === 'project'} data-disabled={!projectDir || busyName}>
                                <input type="radio" name="plugin-scope" className="plg-seg__input" data-testid="plugins-scope-project" checked={scope === 'project'} disabled={!projectDir || busyName} onChange={() => setScope('project')} />
                                当前项目
                            </label>
                        </div>
                        <p className="plg-field__hint">
                            {scope === 'project' && projectDir
                                ? `安装到当前项目：${projectDir}`
                                : projectDir
                                    ? '所有项目都可以使用用户范围的插件。'
                                    : '「当前项目」需要先打开一个项目；用户范围始终可用。'}
                        </p>
                    </div>
                </div>
                <footer className="plg-installer__foot">
                    {busyName ? <span className="plg-installer__note">有插件正在编译，等待编译完成后再安装。</span> : null}
                    <div className="plg-installer__actions">
                        {kind === 'dir' ? (
                            <button type="button" className="btn-secondary" data-testid="plugins-sandbox-test" disabled={testing || !source.trim()} onClick={() => { void runSandboxTest(); }}>
                                {testing ? '验证中…' : '沙箱测试'}
                            </button>
                        ) : null}
                        <button type="button" className="btn-secondary" onClick={onClose}>取消</button>
                        <button type="submit" className="btn-primary" data-testid="plugins-install-submit" disabled={busyName}>安装</button>
                    </div>
                </footer>
            </form>
        </div>
    );
}

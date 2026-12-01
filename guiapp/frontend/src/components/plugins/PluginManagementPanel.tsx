import { useCallback, useEffect, useRef, useState } from 'react';
import { ConfirmGoPluginCatalog, ConfirmGoPluginTrust, DisableGoPlugin, EnableGoPlugin, InstallGoPlugin, InstallGoPluginFromCatalog, ListGoPluginCatalog, ListGoPlugins, OpenGoPluginDir, OpenGoPluginUserDir, PurchaseGoPlugin, RebuildGoPlugin, RemoveGoPlugin, SelectGoPluginZip, SelectProjectDir, TailGoPluginLog } from '../../../wailsjs/go/main/App';
import { EventsOn } from '../../../wailsjs/runtime';
import { useDialog } from '../CustomDialog';
import { pluginCatalogControls, pluginCatalogHashMessage, pluginTrustMessage, type PluginCatalogRow } from './pluginCatalog';

export interface GoPluginRow {
    name: string;
    version?: string;
    description?: string;
    scope: string;
    status: string;
    last_error?: string;
    tool_count?: number;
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

function statusLabel(status: string): string {
    return STATUS_LABEL[status] || status || '空';
}

export function PluginManagementPanel({
    projectDir = '',
    catalogRows,
    onOpenPluginUI,
}: {
    projectDir?: string;
    catalogRows?: PluginCatalogRow[];
    onOpenPluginUI?: (name: string) => void;
}) {
    const { showConfirm } = useDialog();
    const [rows, setRows] = useState<GoPluginRow[]>([]);
    const [catalog, setCatalog] = useState<PluginCatalogRow[]>(catalogRows || []);
    const [error, setError] = useState('');
    const [installOpen, setInstallOpen] = useState(false);
    const [kind, setKind] = useState<'dir' | 'git' | 'zip'>('dir');
    const [source, setSource] = useState('');
    const [scope, setScope] = useState<'user' | 'project'>('user');
    const [detail, setDetail] = useState('');
    const [logText, setLogText] = useState('');

    const viewRef = useRef({ projectDir, catalogRows });
    viewRef.current = { projectDir, catalogRows };
    const reloadGen = useRef(0);
    const reload = useCallback(async () => {
        // Enable and rebuild keep this callback until the call returns.
        // After a project switch, advancing the generation from that old
        // callback cancels the list already started for the project on
        // screen, or paints the previous project over it.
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

    const submitInstall = async () => {
        setError('');
        const result = await InstallGoPlugin({ kind, source, scope, project_dir: scope === 'project' ? projectDir : '' });
        if (result?.error) {
            setError(result.error);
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
        <div data-testid="plugins-page">
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 12 }}>
                <h1 style={{ margin: 0, fontSize: 18 }}>插件</h1>
                <button type="button" data-testid="plugins-install" onClick={() => setInstallOpen(true)}>安装</button>
                <button type="button" className="btn-secondary" data-testid="plugins-open-user-dir" onClick={() => { void OpenGoPluginUserDir(); }}>打开用户插件目录</button>
            </div>
            {error ? <p role="alert">{error}</p> : null}
            {rows.length === 0 ? (
                <div data-testid="plugins-empty">
                    <p>还没有插件。</p>
                    <button type="button" onClick={() => setInstallOpen(true)}>安装</button>
                </div>
            ) : null}
            <ul style={{ listStyle: 'none', padding: 0 }}>
                {rows.map(row => (
                    <li key={`${row.scope}:${row.name}`} data-testid={`plugins-row-${row.name}`} style={{ borderTop: '1px solid var(--theme-border)', padding: '8px 0' }}>
                        <div>
                            <strong>{row.name}</strong>
                            <span> {row.version || ''}</span>
                            <span> {row.scope === 'project' ? '项目' : '用户'}</span>
                            <span data-testid={`plugins-status-${row.name}`}> {statusLabel(row.status)}</span>
                            <span> 工具 {row.tool_count || 0}</span>
                        </div>
                        {row.shadowed ? <div>已被项目同名插件覆盖，未加载</div> : null}
                        {row.last_error ? <div>{row.last_error}</div> : null}
                        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginTop: 6 }}>
                            {row.status === 'untrusted' ? (
                                <button type="button" data-testid={`plugins-trust-${row.name}`} onClick={() => {
                                    if (row.channel === 'catalog') void acceptCatalog(row.name, row.scope, row.source_sha256 || '');
                                    else void acceptTrust(row.name, row.scope, row.source_sha256 || '', row.permissions || []);
                                }}>查看并信任</button>
                            ) : null}
                            <button type="button" data-testid={`plugins-enable-${row.name}`} disabled={row.status === 'compiling'} onClick={() => { void EnableGoPlugin(row.name, row.scope, projectDir).then(reload); }}>启用</button>
                            <button type="button" data-testid={`plugins-disable-${row.name}`} onClick={() => { void DisableGoPlugin(row.name, row.scope, projectDir).then(reload); }}>停用</button>
                            <button type="button" data-testid={`plugins-rebuild-${row.name}`} disabled={row.status === 'compiling'} onClick={() => { void RebuildGoPlugin(row.name, row.scope, projectDir).then(reload); }}>重建</button>
                            <button type="button" data-testid={`plugins-remove-${row.name}`} onClick={() => { void RemoveGoPlugin(row.name, row.scope, projectDir).then(reload); }}>删除</button>
                            <button type="button" data-testid={`plugins-open-dir-${row.name}`} onClick={() => { void OpenGoPluginDir(row.name, row.scope, projectDir); }}>打开源码目录</button>
                            <button type="button" data-testid={`plugins-log-${row.name}`} onClick={() => { void TailGoPluginLog(row.name, row.scope, projectDir).then(text => { setDetail(row.name); setLogText(text || ''); }); }}>查看日志</button>
                            {row.ui_enabled && row.status === 'running' ? (
                                <button type="button" data-testid={`plugins-open-ui-${row.name}`} onClick={() => onOpenPluginUI?.(row.name)}>打开界面</button>
                            ) : null}
                            <button type="button" onClick={() => setDetail(detail === row.name ? '' : row.name)}>详情</button>
                        </div>
                        {detail === row.name ? (
                            <div data-testid={`plugins-detail-${row.name}`}>
                                <p>{row.description}</p>
                                <p>module {row.module} entry {row.entry} sdk {row.sdk_api}</p>
                                <p>哈希 {(row.source_sha256 || '').slice(0, 12)} pid {row.pid || 0} 编译 {row.compile_ms || 0}ms</p>
                                <p>hook {(row.hooks || []).join(', ') || '无'}</p>
                                <p>授权 {(row.advanced_grants || []).join(', ') || '无'} 来源 {row.channel === 'catalog' ? '目录' : '本地'}</p>
                                {logText ? <pre>{logText}</pre> : null}
                            </div>
                        ) : null}
                    </li>
                ))}
            </ul>
            {catalog.length > 0 ? (
                <section data-testid="plugins-catalog">
                    <h2 style={{ fontSize: 16 }}>目录</h2>
                    <ul style={{ listStyle: 'none', padding: 0 }}>
                        {catalog.map(row => {
                            const controls = pluginCatalogControls(row);
                            return (
                                <li key={row.id} data-testid={`plugins-catalog-${row.id}`}>
                                    <span>{row.name}</span>
                                    {controls.buy ? <button type="button" data-testid={`plugins-catalog-buy-${row.id}`} onClick={() => { void purchaseCatalog(row.id); }}>购买</button> : null}
                                    {controls.install ? <button type="button" data-testid={`plugins-catalog-install-${row.id}`} onClick={() => { void installCatalog(row.id); }}>从目录安装</button> : null}
                                </li>
                            );
                        })}
                    </ul>
                </section>
            ) : null}
            {installOpen ? (
                <form data-testid="plugins-install-dialog" onSubmit={event => { event.preventDefault(); void submitInstall(); }}>
                    <fieldset>
                        <legend>来源</legend>
                        <label><input type="radio" name="plugin-kind" data-testid="plugins-source-dir" checked={kind === 'dir'} onChange={() => setKind('dir')} /> 本地目录</label>
                        <label><input type="radio" name="plugin-kind" data-testid="plugins-source-git" checked={kind === 'git'} onChange={() => setKind('git')} /> git URL</label>
                        <label><input type="radio" name="plugin-kind" data-testid="plugins-source-zip" checked={kind === 'zip'} onChange={() => setKind('zip')} /> zip 文件</label>
                    </fieldset>
                    <input data-testid="plugins-source-path" value={source} onChange={event => setSource(event.target.value)} />
                    {kind === 'dir' ? <button type="button" onClick={() => { void Promise.resolve(SelectProjectDir()).then(path => { if (path) setSource(path); }); }}>浏览</button> : null}
                    {kind === 'zip' ? <button type="button" onClick={() => { void Promise.resolve(SelectGoPluginZip()).then(path => { if (path) setSource(path); }); }}>浏览</button> : null}
                    <fieldset>
                        <legend>范围</legend>
                        <label><input type="radio" name="plugin-scope" data-testid="plugins-scope-user" checked={scope === 'user'} onChange={() => setScope('user')} /> 用户</label>
                        <label><input type="radio" name="plugin-scope" data-testid="plugins-scope-project" checked={scope === 'project'} disabled={!projectDir || busyName} onChange={() => setScope('project')} /> 当前项目</label>
                    </fieldset>
                    <button type="submit" data-testid="plugins-install-submit" disabled={busyName}>安装</button>
                    <button type="button" onClick={() => setInstallOpen(false)}>取消</button>
                </form>
            ) : null}
        </div>
    );
}

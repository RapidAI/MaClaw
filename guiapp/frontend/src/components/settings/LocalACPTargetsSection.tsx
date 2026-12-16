import { useEffect, useState } from 'react';
import { DiscoverLocalACPTargets, GetLocalACPTargets, ProbeLocalACPTarget, SaveLocalACPTargets } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';

type Props = { lang: string };

export type LocalACPTarget = {
    id: string;
    name?: string;
    kind: string;
    builtin?: boolean;
    enabled: boolean;
    command?: string;
    args?: string[];
    cwd?: string;
    env?: Record<string, string>;
    allow_cloud_bots: boolean;
    auto_approve: boolean;
    allowed_roots?: string[];
};

type LocalACPTargetView = LocalACPTarget & { available?: boolean; detail?: string };

type Candidate = {
    id: string;
    name: string;
    kind: string;
    command: string;
    args?: string[];
    exists: boolean;
    detail?: string;
    verified?: boolean;
};

type Draft = {
    id: string;
    name: string;
    kind: string;
    builtin: boolean;
    enabled: boolean;
    command: string;
    argsText: string;
    cwd: string;
    envText: string;
    allow_cloud_bots: boolean;
    auto_approve: boolean;
    rootsText: string;
    detail?: string;
};

function parseEnv(text: string): Record<string, string> {
    const out: Record<string, string> = {};
    for (const raw of (text || '').split(/\r?\n/)) {
        const line = raw.trim();
        if (!line || line.startsWith('#')) continue;
        const idx = line.indexOf('=');
        if (idx <= 0) continue;
        const key = line.slice(0, idx).trim();
        if (!key) continue;
        out[key] = line.slice(idx + 1);
    }
    return out;
}

function formatEnv(env?: Record<string, string>): string {
    if (!env) return '';
    return Object.keys(env).map((k) => k + '=' + (env[k] ?? '')).join('\n');
}

function parseLines(text: string): string[] {
    return (text || '').split(/\r?\n/).map((s) => s.trim()).filter((s) => s.length > 0);
}

function toDraft(t: LocalACPTargetView): Draft {
    return {
        id: t.id || '',
        name: t.name || '',
        kind: t.kind || 'stdio',
        builtin: !!t.builtin,
        enabled: !!t.enabled,
        command: t.command || '',
        argsText: (t.args || []).join('\n'),
        cwd: t.cwd || '',
        envText: formatEnv(t.env),
        allow_cloud_bots: !!t.allow_cloud_bots,
        auto_approve: !!t.auto_approve,
        rootsText: (t.allowed_roots || []).join('\n'),
        detail: t.detail || '',
    };
}

function fromDraft(d: Draft): LocalACPTarget {
    const target: LocalACPTarget = {
        id: d.id.trim(),
        name: d.name.trim(),
        kind: d.kind || 'stdio',
        builtin: d.builtin,
        enabled: d.enabled,
        command: d.command.trim(),
        args: parseLines(d.argsText),
        cwd: d.cwd.trim(),
        env: parseEnv(d.envText),
        allow_cloud_bots: d.allow_cloud_bots,
        auto_approve: d.auto_approve,
        allowed_roots: parseLines(d.rootsText),
    };
    if (d.builtin) {
        return { id: target.id, name: target.name, kind: 'host', builtin: true, enabled: d.enabled, allow_cloud_bots: true, auto_approve: false };
    }
    return target;
}

/** Local-only registry of ACP targets that cloud bots may drive through the
 * local relay. Stored in <data>/local_acp_targets.json, never synced. */
export function LocalACPTargetsSection({ lang }: Props) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant ?? zh);
    const [targets, setTargets] = useState<Draft[]>([]);
    const [path, setPath] = useState('');
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [busy, setBusy] = useState(false);
    const [candidates, setCandidates] = useState<Candidate[] | null>(null);
    const [probe, setProbe] = useState<Record<string, string>>({});

    const applyResult = (res: any) => {
        if (!res || res.ok === false) {
            setError(String(res?.error || L('Failed to read local ACP targets.', '读取本地 ACP 目标失败。')));
            return;
        }
        setError('');
        if (typeof res.path === 'string') setPath(res.path);
        setTargets((Array.isArray(res.targets) ? res.targets : []).map(toDraft));
    };

    const load = () => {
        setBusy(true);
        GetLocalACPTargets()
            .then((res: any) => applyResult(res))
            .catch((err: any) => setError(String(err?.message || err || '')))
            .finally(() => setBusy(false));
    };
    useEffect(() => { load(); }, []);

    const update = (index: number, patch: Partial<Draft>) => {
        setTargets((list) => list.map((item, i) => (i === index ? { ...item, ...patch } : item)));
    };
    const remove = (index: number) => setTargets((list) => list.filter((_, i) => i !== index));
    const addTarget = () => setTargets((list) => {
        let n = list.length + 1;
        let id = 'target-' + n;
        while (list.some((x) => x.id === id)) { n += 1; id = 'target-' + n; }
        return [...list, {
            id, name: '', kind: 'stdio', builtin: false, enabled: false, command: '',
            argsText: '', cwd: '', envText: '', allow_cloud_bots: false, auto_approve: false, rootsText: '',
        }];
    });

    const save = async () => {
        setBusy(true);
        setNotice('');
        try {
            const res: any = await SaveLocalACPTargets(targets.map(fromDraft));
            if (!res || res.ok === false) {
                setError(String(res?.error || L('Save failed.', '保存失败。')));
                return;
            }
            applyResult(res);
            setNotice(L('Saved.', '已保存。'));
        } catch (err: any) {
            setError(String(err?.message || err || ''));
        } finally {
            setBusy(false);
        }
    };

    const discover = async () => {
        setBusy(true);
        try {
            const res: any = await DiscoverLocalACPTargets();
            if (!res || res.ok === false) {
                setError(String(res?.error || L('Discovery failed.', '发现失败。')));
                return;
            }
            setError('');
            setCandidates(Array.isArray(res.candidates) ? res.candidates : []);
        } catch (err: any) {
            setError(String(err?.message || err || ''));
        } finally {
            setBusy(false);
        }
    };

    const addCandidate = (c: Candidate) => setTargets((list) => {
        let base = (c.id || 'acp-target').toLowerCase().replace(/[^a-z0-9._-]/g, '-').slice(0, 28) || 'acp-target';
        let id = base;
        if (list.some((x) => x.id === id)) {
            let n = 2;
            while (list.some((x) => x.id === base + '-' + n)) n += 1;
            id = base + '-' + n;
        }
        return [...list, {
            id, name: c.name || id, kind: 'stdio', builtin: false, enabled: true,
            command: c.command || '', argsText: (c.args || []).join('\n'), cwd: '', envText: '',
            allow_cloud_bots: false, auto_approve: false, rootsText: '',
        }];
    });

    const testTarget = async (d: Draft, key: string) => {
        setProbe((prev) => ({ ...prev, [key]: L('Testing...', '测试中…', '測試中…') }));
        try {
            const res: any = await ProbeLocalACPTarget(d.command.trim(), parseLines(d.argsText), d.cwd.trim(), parseEnv(d.envText));
            if (res && res.ok) {
                const ver = res.protocol_version !== undefined && res.protocol_version !== null
                    ? 'protocolVersion=' + String(res.protocol_version) : 'ok';
                setProbe((prev) => ({ ...prev, [key]: L('Handshake OK (' + ver + '). Probe only: save to keep changes.', '握手成功（' + ver + '）。测试结果仅供参考，保存后才会生效。', '握手成功（' + ver + '）。測試結果僅供參考，儲存後才會生效。') }));
            } else {
                const reason = String(res?.error || 'unknown error');
                setProbe((prev) => ({ ...prev, [key]: L('Handshake failed: ' + reason, '握手失败：' + reason, '握手失敗：' + reason) }));
            }
        } catch (err: any) {
            setProbe((prev) => ({ ...prev, [key]: String(err?.message || err || '') }));
        }
    };

    return (
        <section className="prog-tools__card" data-testid="local-acp-targets">
            <div className="prog-tools__section-title">{L('Local ACP targets', '本地 ACP 目标', '本機 ACP 目標')}</div>
            <div className="settings-help-text">
                {L('Stored only on this computer (never synced to the cloud): ', '只保存在本机文件里（不会同步到云端）：', '只儲存在本機檔案裡（不會同步到雲端）：')}
                <code>{path || 'local_acp_targets.json'}</code>
            </div>
            <div className="settings-help-text">
                {L(
                    'Cloud bots can only use targets that are enabled and have "Allow cloud bots" checked. Built-in maclaw is the local AI assistant (Mode B). External targets are local stdio processes (for example Antigravity: agy.exe acp). Permission requests inside an external target session are always decided by a popup on this computer; auto-approve only applies when enabled here and the caller has full file access.',
                    '云 Bot 只能使用已启用并勾选「允许云 Bot」的目标。内置 maclaw 是本机 AI 助手（Mode B）；外部目标是本机 stdio 进程（例如 Antigravity：agy.exe acp）。外部目标会话内的权限请求始终由本机弹窗决定；只有本机显式开启自动批准且调用方 files=full 时才会本机代答。',
                    '雲端 Bot 只能使用已啟用並勾選「允許雲端 Bot」的目標。內建 maclaw 是本機 AI 助手（Mode B）；外部目標是本機 stdio 程序（例如 Antigravity：agy.exe acp）。外部目標會話內的權限請求始終由本機彈窗決定；只有本機明確開啟自動批准且呼叫方 files=full 時才會本機代答。',
                )}
            </div>
            {error ? <div className="settings-error" role="alert">{error}</div> : null}
            {notice ? <div className="settings-help-text" role="status">{notice}</div> : null}
            {targets.map((d, index) => {
                const key = (d.id || ('row-' + index)) + '-' + index;
                return (
                    <div className="prog-tools__card" key={key} data-testid={'local-acp-target-' + (d.id || index)}>
                        <div className="prog-tools__field">
                            <div>
                                <strong>{d.name || d.id || L('New target', '新目标', '新目標')}</strong>
                                <span className="settings-help-text">{' (' + (d.builtin ? L('built-in host', '内置 host', '內建 host') : d.kind) + ')'}</span>
                                {d.detail ? <div className="settings-help-text">{d.detail}</div> : null}
                            </div>
                            <label className="settings-help-text">
                                <input type="checkbox" checked={d.enabled} onChange={(e) => update(index, { enabled: e.target.checked })} />{' '}
                                {L('Enabled', '启用', '啟用')}
                            </label>
                        </div>
                        {d.builtin ? (
                            <div className="settings-help-text">
                                {L('The built-in maclaw target is always allowed for cloud bots; only the switch above controls it.', '内置 maclaw 目标默认允许云 Bot 使用，只受上面的启用开关控制。', '內建 maclaw 目標預設允許雲端 Bot 使用，只受上面的啟用開關控制。')}
                            </div>
                        ) : (
                            <>
                                <div className="prog-tools__field">
                                    <label className="prog-tools__field-label">
                                        {L('Target ID', '目标 ID', '目標 ID')}
                                        <input className="form-input" value={d.id} onChange={(e) => update(index, { id: e.target.value })} />
                                    </label>
                                    <label className="prog-tools__field-label">
                                        {L('Display name', '显示名称', '顯示名稱')}
                                        <input className="form-input" value={d.name} onChange={(e) => update(index, { name: e.target.value })} />
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <label className="prog-tools__field-label" htmlFor={'local-acp-command-' + index}>
                                        {L('Command (absolute path)', '启动命令（绝对路径）', '啟動命令（絕對路徑）')}
                                        <input id={'local-acp-command-' + index} className="form-input" placeholder="C:\\Users\\...\\agy.exe" value={d.command} onChange={(e) => update(index, { command: e.target.value })} />
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <label className="prog-tools__field-label" htmlFor={'local-acp-args-' + index}>
                                        {L('Arguments (one per line)', '参数（每行一个）', '參數（每行一個）')}
                                        <textarea id={'local-acp-args-' + index} className="form-input" rows={2} placeholder="acp" value={d.argsText} onChange={(e) => update(index, { argsText: e.target.value })} />
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <label className="prog-tools__field-label" htmlFor={'local-acp-cwd-' + index}>
                                        {L('Working directory (optional)', '工作目录（可选）', '工作目錄（可選）')}
                                        <input id={'local-acp-cwd-' + index} className="form-input" value={d.cwd} onChange={(e) => update(index, { cwd: e.target.value })} />
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <label className="prog-tools__field-label" htmlFor={'local-acp-env-' + index}>
                                        {L('Environment (KEY=VALUE per line, optional)', '环境变量（每行 KEY=VALUE，可选）', '環境變數（每行 KEY=VALUE，可選）')}
                                        <textarea id={'local-acp-env-' + index} className="form-input" rows={2} value={d.envText} onChange={(e) => update(index, { envText: e.target.value })} />
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <label className="prog-tools__field-label" htmlFor={'local-acp-roots-' + index}>
                                        {L('Allowed roots (one absolute path per line, optional)', '允许的根目录（每行一个绝对路径，可选）', '允許的根目錄（每行一個絕對路徑，可選）')}
                                        <textarea id={'local-acp-roots-' + index} className="form-input" rows={2} value={d.rootsText} onChange={(e) => update(index, { rootsText: e.target.value })} />
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <label className="settings-help-text">
                                        <input type="checkbox" checked={d.allow_cloud_bots} onChange={(e) => update(index, { allow_cloud_bots: e.target.checked })} />{' '}
                                        {L('Allow cloud bots', '允许云 Bot', '允許雲端 Bot')}
                                    </label>
                                    <label className="settings-help-text">
                                        <input type="checkbox" checked={d.auto_approve} onChange={(e) => update(index, { auto_approve: e.target.checked })} />{' '}
                                        {L('Auto-approve permissions (needs full file access)', '自动批准权限（需完全文件权限）', '自動批准權限（需完全檔案權限）')}
                                    </label>
                                </div>
                                <div className="prog-tools__field">
                                    <div>
                                        <button type="button" className="btn-secondary" disabled={!d.command.trim()} onClick={() => { void testTarget(d, key); }}>
                                            {L('Test handshake', '测试握手', '測試握手')}
                                        </button>{' '}
                                        <button type="button" className="btn-secondary" onClick={() => remove(index)}>
                                            {L('Remove target', '删除目标', '刪除目標')}
                                        </button>
                                        {probe[key] ? <div className="settings-help-text" role="status">{probe[key]}</div> : null}
                                    </div>
                                </div>
                            </>
                        )}
                    </div>
                );
            })}
            <div className="prog-tools__field">
                <div>
                    <button type="button" className="btn-secondary" disabled={busy} onClick={addTarget}>
                        {L('Add target', '添加目标', '新增目標')}
                    </button>{' '}
                    <button type="button" className="btn-secondary" disabled={busy} onClick={() => { void discover(); }}>
                        {L('Discover local ACP programs', '发现本机 ACP 程序', '發現本機 ACP 程式')}
                    </button>{' '}
                    <button type="button" className="btn-primary" disabled={busy} onClick={() => { void save(); }}>
                        {L('Save targets', '保存目标', '儲存目標')}
                    </button>
                </div>
            </div>
            {candidates && candidates.length > 0 ? (
                <div className="prog-tools__card" data-testid="local-acp-candidates">
                    <strong>{L('Discovered candidates (existence check only, nothing was run)', '发现的候选（仅检查文件是否存在，未执行）', '發現的候選（僅檢查檔案是否存在，未執行）')}</strong>
                    {candidates.map((c) => (
                        <div className="prog-tools__field" key={c.id + '-' + c.command}>
                            <div>
                                <strong>{c.name || c.id}</strong>
                                <div className="settings-help-text">
                                    {(c.command || '') + ((c.args && c.args.length) ? ' ' + c.args.join(' ') : '') + ' · ' + (c.detail || (c.exists ? L('file exists', '文件存在') : L('not found', '未找到')))}
                                </div>
                            </div>
                            <button type="button" className="btn-secondary" disabled={!c.exists} onClick={() => addCandidate(c)}>
                                {L('Add and enable', '添加并启用', '新增並啟用')}
                            </button>
                        </div>
                    ))}
                </div>
            ) : null}
        </section>
    );
}

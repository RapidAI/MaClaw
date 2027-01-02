import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { tailText } from '../../i18n/mnTail';

type RDPRelayView = {
    id: string;
    scope: string;
    name: string;
    endpoint_url: string;
    health_status: string;
    last_rtt_ms: number;
    active_rooms: number;
    max_rooms: number;
    password_masked: string;
    binding_count: number;
    my_role?: string;
    is_primary?: boolean;
};

type RDPRelayMineResponse = {
    relays: RDPRelayView[];
    public_mode: string;
    public_label: string;
};

type RDPRelayInstallResult = {
    status: string;
    relay_url?: string;
    register_password?: string;
    relay?: RDPRelayView;
    error?: string;
};

type RelayAppAPI = {
    ListMyRDPRelays?: () => Promise<RDPRelayMineResponse>;
    RegisterRDPRelay?: (endpointURL: string, name: string, registerPassword: string) => Promise<RDPRelayView>;
    UnbindRDPRelay?: (relayID: string, deleteIfOwner: boolean) => Promise<void>;
    SetPrimaryRDPRelay?: (relayID: string) => Promise<void>;
    RevealRDPRelayPassword?: (relayID: string) => Promise<string>;
    RotateRDPRelayPassword?: (relayID: string, newPassword: string, revokeOtherMembers: boolean) => Promise<number>;
    ResyncRDPRelay?: (relayID: string, registerPassword: string) => Promise<RDPRelayView>;
    ProbeRDPRelay?: (relayID: string) => Promise<RDPRelayView>;
    StartRDPRelaySSHInstall?: (req: {
        host: string;
        port: number;
        user: string;
        password: string;
        name?: string;
        relay_port?: number;
        max_rooms?: number;
        tls_mode?: string;
    }) => Promise<RDPRelayInstallResult>;
};

function relayAPI(): RelayAppAPI | null {
    const app = (window as unknown as { go?: { main?: { App?: RelayAppAPI } } }).go?.main?.App;
    return app ?? null;
}

export function RDPRelaySettingsCard({ lang }: { lang: string }) {
    const [data, setData] = useState<RDPRelayMineResponse>({
        relays: [],
        public_mode: 'hub_builtin',
        public_label: 'Hub',
    });
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [revealed, setRevealed] = useState<Record<string, { value: string; remaining: number }>>({});
    const [copiedID, setCopiedID] = useState<string>('');
    const timersRef = useRef<Record<string, number>>({});
    const copyTimerRef = useRef<number | null>(null);

    // Modals
    const [showRegister, setShowRegister] = useState(false);
    const [regURL, setRegURL] = useState('');
    const [regName, setRegName] = useState('');
    const [regPwd, setRegPwd] = useState('');
    const [regBusy, setRegBusy] = useState(false);

    const [showInstall, setShowInstall] = useState(false);
    const [instHost, setInstHost] = useState('');
    const [instPort, setInstPort] = useState('22');
    const [instUser, setInstUser] = useState('root');
    const [instPwd, setInstPwd] = useState('');
    const [instRelayPort, setInstRelayPort] = useState('19200');
    const [instName, setInstName] = useState('');
    const [instBusy, setInstBusy] = useState(false);
    const [instLogs, setInstLogs] = useState<string[]>([]);
    const [instResult, setInstResult] = useState<RDPRelayInstallResult | null>(null);

    const [rotateTarget, setRotateTarget] = useState<RDPRelayView | null>(null);
    const [rotatePwd, setRotatePwd] = useState('');
    const [rotateRevoke, setRotateRevoke] = useState(false);
    const [rotateBusy, setRotateBusy] = useState(false);

    const [resyncTarget, setResyncTarget] = useState<RDPRelayView | null>(null);
    const [resyncPwd, setResyncPwd] = useState('');
    const [resyncBusy, setResyncBusy] = useState(false);

    const load = useCallback(async () => {
        const fn = relayAPI()?.ListMyRDPRelays;
        if (!fn) return;
        try {
            const res = await fn();
            setData({
                relays: Array.isArray(res?.relays) ? res.relays : [],
                public_mode: res?.public_mode || 'hub_builtin',
                public_label: res?.public_label || 'Hub',
            });
        } catch {
            // Keep silent if Hub is not logged in yet.
        }
    }, []);

    useEffect(() => {
        void load();
        let off: (() => void) | undefined;
        try {
            off = EventsOn('rdprelay:install:progress', (ev: { message?: string }) => {
                if (ev?.message) {
                    setInstLogs((prev) => [...prev.slice(-30), ev.message!]);
                }
            });
        } catch {
            off = undefined;
        }
        return () => {
            off?.();
            Object.values(timersRef.current).forEach((t) => window.clearInterval(t));
            timersRef.current = {};
            if (copyTimerRef.current !== null) {
                window.clearTimeout(copyTimerRef.current);
            }
        };
    }, [load]);

    const clearRevealTimer = useCallback((id: string) => {
        const existing = timersRef.current[id];
        if (existing) {
            window.clearInterval(existing);
            delete timersRef.current[id];
        }
    }, []);

    const hidePassword = useCallback((id: string) => {
        clearRevealTimer(id);
        setRevealed((prev) => {
            if (!prev[id]) return prev;
            const next = { ...prev };
            delete next[id];
            return next;
        });
    }, [clearRevealTimer]);

    const handleRegister = async () => {
        const fn = relayAPI()?.RegisterRDPRelay;
        if (!fn) return;
        setError('');
        setNotice('');
        setRegBusy(true);
        try {
            await fn(regURL.trim(), regName.trim(), regPwd.trim());
            setShowRegister(false);
            setRegURL('');
            setRegName('');
            setRegPwd('');
            setNotice(tailText(lang, 'Private relay registered and set as primary.', '私有 Relay 已注册并设为默认通道。'));
            await load();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setRegBusy(false);
        }
    };

    const handleInstall = async () => {
        const fn = relayAPI()?.StartRDPRelaySSHInstall;
        if (!fn) return;
        setError('');
        setNotice('');
        setInstLogs([]);
        setInstResult(null);
        setInstBusy(true);
        try {
            const res = await fn({
                host: instHost.trim(),
                port: Number(instPort) || 22,
                user: instUser.trim(),
                password: instPwd,
                name: instName.trim(),
                relay_port: Number(instRelayPort) || 19200,
                max_rooms: 32,
                tls_mode: 'selfsigned',
            });
            setInstPwd(''); // clear transient SSH password from UI state immediately
            setInstResult(res);
            if (res.status === 'succeeded') {
                setNotice(tailText(lang, 'Relay installed and automatically registered!', 'Relay 已安装并自动注册为您的私有通道！'));
                await load();
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setInstBusy(false);
        }
    };

    const handleReveal = async (id: string) => {
        if (revealed[id]) {
            hidePassword(id);
            return;
        }
        const fn = relayAPI()?.RevealRDPRelayPassword;
        if (!fn) return;
        try {
            const pwd = await fn(id);
            clearRevealTimer(id);
            setRevealed((prev) => ({ ...prev, [id]: { value: pwd, remaining: 10 } }));
            const timer = window.setInterval(() => {
                setRevealed((prev) => {
                    const cur = prev[id];
                    if (!cur) {
                        clearRevealTimer(id);
                        return prev;
                    }
                    if (cur.remaining <= 1) {
                        clearRevealTimer(id);
                        const next = { ...prev };
                        delete next[id];
                        return next;
                    }
                    return { ...prev, [id]: { value: cur.value, remaining: cur.remaining - 1 } };
                });
            }, 1000);
            timersRef.current[id] = timer;
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleCopyPassword = async (id: string, value?: string) => {
        let pwd = value;
        if (!pwd) {
            const fn = relayAPI()?.RevealRDPRelayPassword;
            if (!fn) return;
            try {
                pwd = await fn(id);
            } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
                return;
            }
        }
        try {
            await navigator.clipboard?.writeText(pwd);
            setCopiedID(id);
            setNotice(tailText(lang, 'Copied relay register password to clipboard.', '已复制 Relay 注册密码，可发给其他用户注册共享。'));
            if (copyTimerRef.current !== null) {
                window.clearTimeout(copyTimerRef.current);
            }
            copyTimerRef.current = window.setTimeout(() => setCopiedID(''), 2500);
        } catch {
            setError(tailText(lang, 'Failed to copy password', '复制密码失败'));
        }
    };

    const handleRotate = async () => {
        if (!rotateTarget) return;
        const fn = relayAPI()?.RotateRDPRelayPassword;
        if (!fn) return;
        setRotateBusy(true);
        setError('');
        try {
            await fn(rotateTarget.id, rotatePwd.trim(), rotateRevoke);
            hidePassword(rotateTarget.id);
            setRotateTarget(null);
            setRotatePwd('');
            setRotateRevoke(false);
            setNotice(tailText(lang, 'Relay register password updated.', 'Relay 注册密码已更新。'));
            await load();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setRotateBusy(false);
        }
    };

    const handleResync = async () => {
        if (!resyncTarget) return;
        const fn = relayAPI()?.ResyncRDPRelay;
        if (!fn) return;
        setResyncBusy(true);
        setError('');
        try {
            await fn(resyncTarget.id, resyncPwd.trim());
            setResyncTarget(null);
            setResyncPwd('');
            setNotice(tailText(lang, 'Relay credentials re-synced.', '已重新同步 Relay 凭据与证书指纹。'));
            await load();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setResyncBusy(false);
        }
    };

    const handleSetPrimary = async (id: string) => {
        const fn = relayAPI()?.SetPrimaryRDPRelay;
        if (!fn) return;
        try {
            await fn(id);
            await load();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleProbe = async (id: string) => {
        const fn = relayAPI()?.ProbeRDPRelay;
        if (!fn) return;
        try {
            await fn(id);
            await load();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleUnbind = async (r: RDPRelayView) => {
        const fn = relayAPI()?.UnbindRDPRelay;
        if (!fn) return;
        try {
            await fn(r.id, false);
            await load();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const primary = data.relays.find((r) => r.is_primary) || data.relays[0] || null;

    return (
        <div
            data-testid="rdp-relay-card"
            style={{
                border: '1px solid var(--border, #e2e8f0)',
                borderRadius: 12,
                padding: '12px 16px',
                marginBottom: 14,
                background: 'var(--bg-card, #ffffff)',
            }}
        >
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
                <div>
                    <div style={{ fontWeight: 600, fontSize: 14 }}>
                        {tailText(lang, 'Private RDP Relay (MRDP/3 + In-band NAT Traversal)', '私有 RDP 中继（MRDP/3 + 带内 NAT 打洞）')}
                    </div>
                    <div style={{ fontSize: 12, opacity: 0.72, marginTop: 2 }}>
                        {primary
                            ? `${primary.name} · ${primary.endpoint_url} · ${primary.health_status}${primary.last_rtt_ms ? ` (${primary.last_rtt_ms}ms)` : ''} · ${primary.my_role === 'owner' ? tailText(lang, 'Owner', '创建者') : tailText(lang, 'Shared Member', '共享成员')}`
                            : tailText(lang, `Default channel: ${data.public_label}. Register your own relay for dedicated speed; falls back to Hub automatically.`, `当前通道：${data.public_label}。注册私有中继后账号相关远控优先走此中继，不通时自动降级到默认通道。`)}
                    </div>
                </div>
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                    <button type="button" onClick={() => setShowRegister(true)}>
                        {tailText(lang, 'Register Relay', '注册已有 Relay')}
                    </button>
                    <button type="button" onClick={() => setShowInstall(true)}>
                        {tailText(lang, 'One-click Install', '一键安装 Relay')}
                    </button>
                </div>
            </div>

            {error && <div style={{ color: '#b91c1c', fontSize: 12, marginTop: 8 }}>{error}</div>}
            {notice && <div style={{ color: '#15803d', fontSize: 12, marginTop: 8 }}>{notice}</div>}

            {data.relays.length > 0 && (
                <div style={{ marginTop: 10, display: 'grid', gap: 8 }}>
                    {data.relays.map((r) => {
                        const rev = revealed[r.id];
                        const isCopied = copiedID === r.id;
                        return (
                            <div
                                key={r.id}
                                data-testid={`rdp-relay-row-${r.id}`}
                                style={{
                                    display: 'flex',
                                    justifyContent: 'space-between',
                                    alignItems: 'center',
                                    gap: 10,
                                    flexWrap: 'wrap',
                                    padding: '8px 10px',
                                    borderRadius: 8,
                                    border: r.is_primary ? '1px solid var(--accent, #2563eb)' : '1px solid var(--border, #e2e8f0)',
                                    background: 'rgba(148,163,184,0.06)',
                                    fontSize: 12,
                                }}
                            >
                                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                                    <strong>{r.name}</strong>
                                    <span style={{ opacity: 0.7 }}>{r.endpoint_url}</span>
                                    <span style={{ opacity: 0.75 }}>{r.health_status}{r.last_rtt_ms ? ` · ${r.last_rtt_ms}ms` : ''}</span>
                                    {r.is_primary && (
                                        <span style={{ padding: '1px 6px', borderRadius: 4, background: 'rgba(37,99,235,0.12)', color: '#1d4ed8', fontSize: 11 }}>
                                            {tailText(lang, 'Primary', '默认')}
                                        </span>
                                    )}
                                    <span style={{ opacity: 0.7 }}>
                                        {r.my_role === 'owner' ? tailText(lang, 'Owner', '创建者') : tailText(lang, 'Shared', '共享成员')}
                                    </span>
                                </div>
                                <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                                    <span>{tailText(lang, 'Password:', '注册密码：')}</span>
                                    <button
                                        type="button"
                                        data-testid={`rdp-relay-pwd-toggle-${r.id}`}
                                        title={rev ? tailText(lang, 'Click to hide', '点击立即隐藏') : tailText(lang, 'Click to reveal for 10s', '点击显示 10 秒')}
                                        onClick={() => void handleReveal(r.id)}
                                        style={{
                                            fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                                            padding: '2px 8px',
                                            borderRadius: 4,
                                            border: '1px solid var(--border, #cbd5e1)',
                                            background: 'var(--bg-card, #ffffff)',
                                            cursor: 'pointer',
                                            letterSpacing: rev ? 'normal' : '1px',
                                        }}
                                    >
                                        {rev ? rev.value : '************'}
                                    </button>
                                    {rev && (
                                        <span data-testid={`rdp-relay-pwd-timer-${r.id}`} style={{ fontSize: 11, opacity: 0.65, minWidth: 26 }}>
                                            {rev.remaining}s
                                        </span>
                                    )}
                                    <button type="button" onClick={() => void handleReveal(r.id)}>
                                        {rev ? tailText(lang, 'Hide', '隐藏') : tailText(lang, 'Show (10s)', '显示')}
                                    </button>
                                    <button type="button" onClick={() => void handleCopyPassword(r.id, rev?.value)}>
                                        {isCopied ? tailText(lang, 'Copied', '已复制') : tailText(lang, 'Copy', '复制')}
                                    </button>
                                    {!r.is_primary && (
                                        <button type="button" onClick={() => void handleSetPrimary(r.id)}>
                                            {tailText(lang, 'Set Primary', '设为默认')}
                                        </button>
                                    )}
                                    {r.my_role === 'owner' && (
                                        <>
                                            <button type="button" onClick={() => { setRotateTarget(r); setRotatePwd(''); setRotateRevoke(false); }}>
                                                {tailText(lang, 'Change Password', '修改密码')}
                                            </button>
                                            <button type="button" onClick={() => { setResyncTarget(r); setResyncPwd(''); }}>
                                                {tailText(lang, 'Resync', '重新同步')}
                                            </button>
                                        </>
                                    )}
                                    <button type="button" onClick={() => void handleProbe(r.id)}>
                                        {tailText(lang, 'Test', '测试连通')}
                                    </button>
                                    <button type="button" onClick={() => void handleUnbind(r)}>
                                        {tailText(lang, 'Unbind', '解绑')}
                                    </button>
                                </div>
                            </div>
                        );
                    })}
                </div>
            )}

            {showRegister && (
                <div style={{ marginTop: 12, paddingTop: 12, borderTop: '1px solid var(--border, #e2e8f0)', display: 'grid', gap: 8, maxWidth: 460 }}>
                    <div style={{ fontWeight: 600, fontSize: 13 }}>{tailText(lang, 'Register or Join Shared Relay', '注册或凭密码共享私有 Relay')}</div>
                    <input placeholder="https://1.2.3.4:19200" value={regURL} onChange={(e) => setRegURL(e.target.value)} />
                    <input placeholder={tailText(lang, 'Display name (optional)', '显示名称（可选）')} value={regName} onChange={(e) => setRegName(e.target.value)} />
                    <input type="password" placeholder={tailText(lang, 'Register password (min 12 chars)', '注册密码（至少 12 位）')} value={regPwd} onChange={(e) => setRegPwd(e.target.value)} />
                    <div style={{ display: 'flex', gap: 8 }}>
                        <button type="button" disabled={regBusy} onClick={() => void handleRegister()}>
                            {regBusy ? tailText(lang, 'Verifying...', '校验中…') : tailText(lang, 'Register', '提交注册')}
                        </button>
                        <button type="button" onClick={() => setShowRegister(false)}>{tailText(lang, 'Cancel', '取消')}</button>
                    </div>
                </div>
            )}

            {showInstall && (
                <div style={{ marginTop: 12, paddingTop: 12, borderTop: '1px solid var(--border, #e2e8f0)', display: 'grid', gap: 8, maxWidth: 520 }}>
                    <div style={{ fontWeight: 600, fontSize: 13 }}>{tailText(lang, 'Auto-install Relay on Linux via SSH (/docs/rdprelay)', '通过 SSH 一键安装 Relay（自动调用 Agent 并注册）')}</div>
                    <div style={{ display: 'grid', gridTemplateColumns: '2fr 1fr', gap: 8 }}>
                        <input placeholder={tailText(lang, 'Linux Server IP / Host', 'Linux 服务器 IP / 域名')} value={instHost} onChange={(e) => setInstHost(e.target.value)} />
                        <input placeholder="SSH Port" value={instPort} onChange={(e) => setInstPort(e.target.value)} />
                    </div>
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
                        <input placeholder={tailText(lang, 'SSH User', 'SSH 用户名')} value={instUser} onChange={(e) => setInstUser(e.target.value)} />
                        <input type="password" placeholder={tailText(lang, 'SSH Password (not saved)', 'SSH 密码（仅本次使用，不落盘）')} value={instPwd} onChange={(e) => setInstPwd(e.target.value)} />
                    </div>
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
                        <input placeholder={tailText(lang, 'Relay Name (optional)', 'Relay 名称（可选）')} value={instName} onChange={(e) => setInstName(e.target.value)} />
                        <input placeholder="Relay Port (19200)" value={instRelayPort} onChange={(e) => setInstRelayPort(e.target.value)} />
                    </div>
                    <div style={{ display: 'flex', gap: 8 }}>
                        <button type="button" disabled={instBusy} onClick={() => void handleInstall()}>
                            {instBusy ? tailText(lang, 'Installing...', '安装中…') : tailText(lang, 'Start Install', '开始安装并自动注册')}
                        </button>
                        <button type="button" onClick={() => setShowInstall(false)}>{tailText(lang, 'Close', '关闭')}</button>
                    </div>
                    {instLogs.length > 0 && (
                        <pre style={{ fontSize: 11, maxHeight: 140, overflow: 'auto', padding: 8, background: 'rgba(15,23,42,0.06)', borderRadius: 6, margin: 0 }}>
                            {instLogs.join('\n')}
                        </pre>
                    )}
                    {instResult && (
                        <div style={{ fontSize: 12, padding: 8, borderRadius: 6, background: instResult.status === 'succeeded' ? 'rgba(34,197,94,0.1)' : 'rgba(239,68,68,0.1)' }}>
                            {instResult.relay_url && <div>URL: <code>{instResult.relay_url}</code></div>}
                            {instResult.register_password && <div>{tailText(lang, 'Register Password:', '注册密码：')} <code>{instResult.register_password}</code></div>}
                            {instResult.error && <div style={{ color: '#b91c1c' }}>{instResult.error}</div>}
                        </div>
                    )}
                </div>
            )}

            {resyncTarget && (
                <div style={{ marginTop: 12, paddingTop: 12, borderTop: '1px solid var(--border, #e2e8f0)', display: 'grid', gap: 8, maxWidth: 460 }}>
                    <div style={{ fontWeight: 600, fontSize: 13 }}>{tailText(lang, `Resync Credentials: ${resyncTarget.name}`, `重新同步凭据：${resyncTarget.name}`)}</div>
                    <input type="password" placeholder={tailText(lang, 'Current register password on node', '节点当前注册密码')} value={resyncPwd} onChange={(e) => setResyncPwd(e.target.value)} />
                    <div style={{ display: 'flex', gap: 8 }}>
                        <button type="button" disabled={resyncBusy} onClick={() => void handleResync()}>
                            {resyncBusy ? tailText(lang, 'Syncing...', '同步中…') : tailText(lang, 'Resync', '确认同步')}
                        </button>
                        <button type="button" onClick={() => setResyncTarget(null)}>{tailText(lang, 'Cancel', '取消')}</button>
                    </div>
                </div>
            )}

            {rotateTarget && (
                <div style={{ marginTop: 12, paddingTop: 12, borderTop: '1px solid var(--border, #e2e8f0)', display: 'grid', gap: 8, maxWidth: 460 }}>
                    <div style={{ fontWeight: 600, fontSize: 13 }}>{tailText(lang, `Change Password: ${rotateTarget.name}`, `修改注册密码：${rotateTarget.name}`)}</div>
                    <input type="password" placeholder={tailText(lang, 'New register password (min 12 chars)', '新注册密码（至少 12 位）')} value={rotatePwd} onChange={(e) => setRotatePwd(e.target.value)} />
                    <label style={{ fontSize: 12, display: 'flex', alignItems: 'center', gap: 6 }}>
                        <input type="checkbox" checked={rotateRevoke} onChange={(e) => setRotateRevoke(e.target.checked)} />
                        {tailText(lang, 'Also unbind other shared members and disconnect active sessions', '同时解绑其他共享成员并断开活跃会话')}
                    </label>
                    <div style={{ display: 'flex', gap: 8 }}>
                        <button type="button" disabled={rotateBusy} onClick={() => void handleRotate()}>
                            {rotateBusy ? tailText(lang, 'Updating...', '更新中…') : tailText(lang, 'Save Password', '确认修改')}
                        </button>
                        <button type="button" onClick={() => setRotateTarget(null)}>{tailText(lang, 'Cancel', '取消')}</button>
                    </div>
                </div>
            )}
        </div>
    );
}

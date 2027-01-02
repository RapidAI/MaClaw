import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { tailText } from '../../i18n/mnTail';
import { RemoteDesktopViewport } from './RemoteDesktopViewport';
import { RDPRelaySettingsCard } from '../remote/RDPRelaySettingsCard';

type RemotePermission = 'view' | 'operate';

export type RemoteControlGrant = {
    id: string;
    machine_id?: string;
    machine_name?: string;
    account?: string;
    permission: string;
    status: string;
    same_account?: boolean;
    online?: boolean;
    from_machine?: string;
};

export type RemoteControlState = {
    machine_id: string;
    grants: RemoteControlGrant[];
    pending: RemoteControlGrant[];
    invites: RemoteControlGrant[];
    controlled: RemoteControlGrant[];
};

export type RemoteControlMachine = {
    id: string;
    name: string;
    online: boolean;
};

type RemoteControlApp = {
    ListRemoteControlState?: () => Promise<RemoteControlState>;
    ListRemoteControlMachines?: () => Promise<RemoteControlMachine[]>;
    GrantRemoteControlSameAccount?: (machineID: string, permission: string) => Promise<RemoteControlGrant>;
    InviteRemoteControl?: (account: string, permission: string) => Promise<RemoteControlGrant>;
    AcceptRemoteControlInvite?: (grantID: string) => Promise<void>;
    AcceptRemoteControlInviteWithPermission?: (grantID: string, permission: string) => Promise<void>;
    RejectRemoteControlInvite?: (grantID: string) => Promise<void>;
    IgnoreRemoteControlInvite?: (grantID: string) => Promise<void>;
    RevokeRemoteControl?: (grantID: string) => Promise<void>;
    GetRemoteControlStreamURL?: (grantID: string) => Promise<string>;
    RemoteControlOp?: (grantID: string, op: string, body: string) => Promise<string>;
};

const OWN_MACHINES_PAGE_SIZE = 18;

const EMPTY_STATE: RemoteControlState = {
    machine_id: '',
    grants: [],
    pending: [],
    invites: [],
    controlled: [],
};

function remoteApp(): RemoteControlApp | null {
    const app = (window as unknown as { go?: { main?: { App?: RemoteControlApp } } }).go?.main?.App;
    return app ?? null;
}

function normalizeState(raw?: Partial<RemoteControlState> | null): RemoteControlState {
    return {
        machine_id: raw?.machine_id || '',
        grants: Array.isArray(raw?.grants) ? raw!.grants : [],
        pending: Array.isArray(raw?.pending) ? raw!.pending : [],
        invites: Array.isArray(raw?.invites) ? raw!.invites : [],
        controlled: Array.isArray(raw?.controlled) ? raw!.controlled : [],
    };
}

function errMessage(err: unknown, fallback: string): string {
    const raw = err instanceof Error ? err.message : typeof err === 'string' ? err : '';
    return raw.trim() || fallback;
}

function permText(lang: string, perm: string): string {
    return perm === 'operate'
        ? tailText(lang, 'Can operate', '可操作')
        : tailText(lang, 'View only', '仅查看');
}

function peerLabel(grant: RemoteControlGrant): string {
    return (grant.account || grant.machine_name || grant.machine_id || grant.id).trim();
}

function peerSubLabel(grant: RemoteControlGrant): string {
    if (grant.account && grant.machine_name && grant.machine_name !== grant.account) {
        return grant.machine_name;
    }
    if (grant.account && grant.machine_id && grant.machine_id !== grant.account) {
        return grant.machine_id;
    }
    if (!grant.account && grant.machine_name && grant.machine_id && grant.machine_id !== grant.machine_name) {
        return grant.machine_id;
    }
    return '';
}

function controllerLabel(grant: RemoteControlGrant): string {
    const from = (grant.from_machine || '').trim();
    if (from) return from;
    return peerLabel(grant);
}

function controllerSubLabel(grant: RemoteControlGrant): string {
    const from = (grant.from_machine || '').trim();
    if (from) {
        return grant.account && grant.account !== from ? grant.account : '';
    }
    return peerSubLabel(grant);
}

function authorizedPeerLabel(grant: RemoteControlGrant): string {
    const name = (grant.machine_name || '').trim();
    if (name) return name;
    return peerLabel(grant);
}

function authorizedPeerSubLabel(lang: string, grant: RemoteControlGrant): string {
    const name = (grant.machine_name || '').trim();
    const parts: string[] = [];
    if (name) {
        if (grant.same_account) {
            parts.push(tailText(lang, 'My device', '我的设备'));
        } else if (grant.account && grant.account !== name) {
            parts.push(grant.account);
        }
        if (grant.machine_id && grant.machine_id !== name && grant.machine_id !== grant.account) parts.push(grant.machine_id);
        return parts.join(' · ');
    }
    return peerSubLabel(grant);
}

function peerInitial(label: string): string {
    const trimmed = label.trim();
    if (!trimmed) return '?';
    const first = Array.from(trimmed)[0] || '?';
    return first.toUpperCase();
}

export function RemoteControlPanel({ lang, onBack }: { lang: string; onBack: () => void }) {
    const [state, setState] = useState<RemoteControlState>(EMPTY_STATE);
    const [ownMachines, setOwnMachines] = useState<RemoteControlMachine[]>([]);
    const [showOfflineOwn, setShowOfflineOwn] = useState(false);
    const [ownMachinesPage, setOwnMachinesPage] = useState(1);
    const [account, setAccount] = useState('');
    const [permission, setPermission] = useState<RemotePermission>('operate');
    const [busy, setBusy] = useState(false);
    const [submittingInvite, setSubmittingInvite] = useState(false);
    const [refreshing, setRefreshing] = useState(false);
    const [copiedId, setCopiedId] = useState(false);
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [activeRemote, setActiveRemote] = useState<RemoteControlGrant | null>(null);
    const [activeStreamURL, setActiveStreamURL] = useState('');
    const activeRemoteRef = useRef<RemoteControlGrant | null>(null);
    const openSeqRef = useRef(0);
    const copyTimerRef = useRef<number | null>(null);
    const inputRef = useRef<HTMLInputElement | null>(null);
    const mountedRef = useRef(true);

    const setActiveRemoteTracked = useCallback((next: RemoteControlGrant | null) => {
        activeRemoteRef.current = next;
        setActiveRemote(next);
    }, []);

    const openRemoteGrant = async (grant: RemoteControlGrant) => {
        const seq = ++openSeqRef.current;
        setActiveStreamURL('');
        setActiveRemoteTracked(grant);
        const getURL = remoteApp()?.GetRemoteControlStreamURL;
        if (!getURL) return;
        try {
            const url = await getURL(grant.id);
            if (!mountedRef.current || seq !== openSeqRef.current || !url) return;
            // Hub currently signs MRDP/2 handoff tickets that desktop-handoff does
            // not verify for peer Windows desktops; fall through to live desktop_frame
            // relay over RemoteControlOp unless a real direct stream URL is returned.
            const hasOp = typeof remoteApp()?.RemoteControlOp === 'function';
            if (hasOp && url.includes('/api/v1/desktop-handoff/') && url.includes('proto=mrdp2')) {
                return;
            }
            setActiveStreamURL(url);
        } catch {
            // Fall through to RemoteControlOp live frame streaming inside RemoteDesktopViewport.
        }
    };

    const refresh = useCallback(async (manual = false) => {
        const list = remoteApp()?.ListRemoteControlState;
        if (!list) return;
        if (manual) {
            setRefreshing(true);
            setError('');
        }
        try {
            const listMachines = remoteApp()?.ListRemoteControlMachines;
            const [rawState, rawMachines] = await Promise.all([
                list(),
                listMachines ? listMachines().catch(() => []) : Promise.resolve([]),
            ]);
            const next = normalizeState(rawState);
            if (!mountedRef.current) return;
            setState(next);
            setOwnMachines(Array.isArray(rawMachines) ? rawMachines : []);
            const current = activeRemoteRef.current;
            if (current) {
                const updated = next.grants.find((g) => g.id === current.id);
                if (!updated) {
                    openSeqRef.current += 1;
                    setActiveRemoteTracked(null);
                    setActiveStreamURL('');
                    setNotice(tailText(lang, 'Remote control session ended because permission was revoked.', '远程控制权限已失效，远控窗口已自动关闭。'));
                } else {
                    setActiveRemoteTracked(updated);
                }
            }
        } catch (err) {
            if (mountedRef.current) {
                setError(errMessage(err, tailText(lang, 'Failed to load remote control status', '无法读取远程控制状态')));
            }
        } finally {
            if (manual && mountedRef.current) setRefreshing(false);
        }
    }, [lang, setActiveRemoteTracked]);

    useEffect(() => {
        mountedRef.current = true;
        void refresh(false);
        let off: (() => void) | undefined;
        try {
            off = EventsOn('notification:revoke', () => { void refresh(false); });
        } catch {
            off = undefined;
        }
        return () => {
            mountedRef.current = false;
            off?.();
            if (copyTimerRef.current !== null) {
                window.clearTimeout(copyTimerRef.current);
            }
        };
    }, [refresh]);

    useEffect(() => {
        if (state.pending.length === 0) return;
        const timer = window.setInterval(() => {
            void refresh(false);
        }, 3000);
        return () => window.clearInterval(timer);
    }, [state.pending.length, refresh]);

    const handleControlOwnMachine = async (machine: RemoteControlMachine) => {
        const grantFn = remoteApp()?.GrantRemoteControlSameAccount;
        if (!grantFn) return;
        setBusy(true);
        setError('');
        setNotice('');
        try {
            const created = await grantFn(machine.id, permission);
            await refresh(false);
            if (created && created.id) {
                await openRemoteGrant({
                    ...created,
                    machine_id: created.machine_id || machine.id,
                    machine_name: created.machine_name || machine.name,
                    online: created.online ?? machine.online,
                    permission: created.permission || permission,
                });
            }
        } catch (err) {
            setError(errMessage(err, tailText(lang, 'Failed to connect to this device', '无法连接到该设备')));
        } finally {
            setBusy(false);
        }
    };

    const handleCopyMachineId = async () => {
        if (!state.machine_id) return;
        let copied = false;
        try {
            if (navigator.clipboard?.writeText) {
                await navigator.clipboard.writeText(state.machine_id);
                copied = true;
            } else if (typeof document !== 'undefined') {
                const el = document.createElement('textarea');
                el.value = state.machine_id;
                el.setAttribute('readonly', '');
                el.style.position = 'fixed';
                el.style.opacity = '0';
                document.body.appendChild(el);
                el.select();
                copied = document.execCommand('copy');
                document.body.removeChild(el);
            }
        } catch {
            copied = false;
        }
        if (!copied || !mountedRef.current) return;
        setCopiedId(true);
        if (copyTimerRef.current !== null) {
            window.clearTimeout(copyTimerRef.current);
        }
        copyTimerRef.current = window.setTimeout(() => {
            if (mountedRef.current) setCopiedId(false);
            copyTimerRef.current = null;
        }, 1800);
    };

    const runAction = async (work: () => Promise<void>, okText: string) => {
        setBusy(true);
        setError('');
        setNotice('');
        try {
            await work();
            if (mountedRef.current && okText) setNotice(okText);
            await refresh(false);
        } catch (err) {
            if (mountedRef.current) {
                setError(errMessage(err, tailText(lang, 'Operation failed', '操作失败')));
            }
        } finally {
            if (mountedRef.current) setBusy(false);
        }
    };

    const handleInvite = async (e: React.FormEvent) => {
        e.preventDefault();
        if (busy) return;
        const target = account.trim();
        if (!target) {
            setError(tailText(lang, 'Please enter a peer email or phone number', '请输入对方邮箱或手机号'));
            return;
        }
        const invite = remoteApp()?.InviteRemoteControl;
        if (!invite) {
            setError(tailText(lang, 'Remote control is not available in this version', '当前版本暂不支持远程控制'));
            return;
        }
        setSubmittingInvite(true);
        try {
            await runAction(async () => {
                await invite(target, permission);
                if (mountedRef.current) setAccount('');
            }, tailText(lang, 'Invitation sent. Waiting for confirmation via notification.', '邀请已发送，等待对方通过通知确认（通过 / 拒绝 / 忽略）。'));
        } finally {
            if (mountedRef.current) setSubmittingInvite(false);
        }
    };

    const handleRevoke = async (grantID: string) => {
        if (busy) return;
        const revoke = remoteApp()?.RevokeRemoteControl;
        if (!revoke) return;
        await runAction(() => revoke(grantID), tailText(lang, 'Control permission removed', '已移除控制权限'));
    };

    const handleDecision = async (grantID: string, decision: 'accept' | 'reject' | 'ignore', acceptMode?: RemotePermission) => {
        if (busy) return;
        const app = remoteApp();
        if (decision === 'accept') {
            const withPerm = app?.AcceptRemoteControlInviteWithPermission;
            const plain = app?.AcceptRemoteControlInvite;
            if (!withPerm && !plain) return;
            const modeLabel = acceptMode === 'view'
                ? tailText(lang, 'view only', '仅查看')
                : tailText(lang, 'full control', '全功能控制');
            await runAction(
                () => (withPerm ? withPerm(grantID, acceptMode || 'operate') : plain!(grantID)),
                tailText(lang, `Approved (${modeLabel})`, `已通过（${modeLabel}）`),
            );
            return;
        }
        const fn = decision === 'reject' ? app?.RejectRemoteControlInvite : app?.IgnoreRemoteControlInvite;
        if (!fn) return;
        const okMsg = decision === 'reject'
            ? tailText(lang, 'Rejected remote control request', '已拒绝远程控制请求')
            : tailText(lang, 'Ignored remote control request', '已忽略远程控制请求');
        await runAction(() => fn(grantID), okMsg);
    };

    const onlineGrantCount = state.grants.filter((g) => g.online).length;
    const onlineOwnCount = ownMachines.filter((m) => m.online).length;
    const filteredOwnMachines = showOfflineOwn ? ownMachines : ownMachines.filter((m) => m.online);
    const sortedOwnMachines = [...filteredOwnMachines].sort((a, b) => {
        if (a.online !== b.online) return a.online ? -1 : 1;
        return (a.name || a.id).localeCompare(b.name || b.id);
    });
    const ownMachinesTotalPages = Math.max(1, Math.ceil(sortedOwnMachines.length / OWN_MACHINES_PAGE_SIZE));
    const currentOwnMachinesPage = Math.min(Math.max(1, ownMachinesPage), ownMachinesTotalPages);
    const visibleOwnMachines = sortedOwnMachines.slice(
        (currentOwnMachinesPage - 1) * OWN_MACHINES_PAGE_SIZE,
        currentOwnMachinesPage * OWN_MACHINES_PAGE_SIZE,
    );

    return (
        <div className="utilities-page utilities-deploy rc-page" data-testid="remote-control-panel" data-mode="tools">
            <div className="rc-shell">
                {/* Top navigation & utility actions */}
                <div className="rc-topbar">
                    <button type="button" className="utilities-deploy__back rc-topbar__back" onClick={onBack}>
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M14 6l-6 6 6 6" />
                        </svg>
                        {tailText(lang, 'Back', '返回')}
                    </button>
                    <div className="rc-topbar__actions">
                        {state.machine_id ? (
                            <button
                                type="button"
                                className="rc-machine-pill"
                                data-copied={copiedId ? 'true' : 'false'}
                                onClick={() => void handleCopyMachineId()}
                                title={tailText(lang, 'Click to copy local machine ID', '点击复制本机设备 ID')}
                            >
                                <span className="rc-machine-pill__label">{tailText(lang, 'Device ID', '本机 ID')}</span>
                                <code className="rc-machine-pill__value">{state.machine_id}</code>
                                <span className="rc-machine-pill__copy">
                                    {copiedId ? tailText(lang, 'Copied', '已复制') : tailText(lang, 'Copy', '复制')}
                                </span>
                            </button>
                        ) : null}
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--ghost rc-refresh-btn"
                            data-testid="remote-control-refresh"
                            data-loading={refreshing ? 'true' : 'false'}
                            disabled={busy || refreshing}
                            onClick={() => void refresh(true)}
                        >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="M21 12a9 9 0 1 1-2.64-6.36" />
                                <path d="M21 3v6h-6" />
                            </svg>
                            {tailText(lang, 'Refresh', '刷新状态')}
                        </button>
                    </div>
                </div>

                {/* Hero header + summary metrics */}
                <header className="rc-hero">
                    <div className="rc-hero__main">
                        <div className="utilities-deploy__hero-icon rc-hero__icon" aria-hidden="true">
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round">
                                <rect x="2.5" y="4" width="19" height="12.5" rx="2.2" />
                                <path d="M8 20.5h8M12 16.5v4" />
                                <path d="M9.5 10.5l2 2 3.5-4" />
                            </svg>
                        </div>
                        <div className="rc-hero__text">
                            <h2 className="utilities-page__title">{tailText(lang, 'Remote Control', '远程控制')}</h2>
                            <p className="utilities-page__subtitle">
                                {tailText(
                                    lang,
                                    'Invite a peer by email or phone number to request remote desktop access. Active controllers of this computer appear below and can be revoked anytime.',
                                    '输入对方邮箱或手机号发起远控邀请，对方确认后即可远程连接桌面；当前控制本机的设备会实时列在下方，可随时收回权限。',
                                )}
                            </p>
                        </div>
                    </div>

                    <div className="rc-stats" aria-label={tailText(lang, 'Remote control summary', '远程控制概览')}>
                        <div className="rc-stat" data-tone={state.controlled.length > 0 ? 'active' : 'neutral'}>
                            <span className="rc-stat__dot" aria-hidden="true" />
                            <span className="rc-stat__label">{tailText(lang, 'Controlling this PC', '控制本机')}</span>
                            <strong className="rc-stat__value">{state.controlled.length}</strong>
                        </div>
                        <div className="rc-stat" data-tone={state.grants.length > 0 ? 'primary' : 'neutral'}>
                            <span className="rc-stat__dot" aria-hidden="true" />
                            <span className="rc-stat__label">{tailText(lang, 'Authorized peers', '已授权设备')}</span>
                            <strong className="rc-stat__value">
                                {state.grants.length}
                                {state.grants.length > 0 ? (
                                    <span className="rc-stat__sub">
                                        {' '}({onlineGrantCount} {tailText(lang, 'online', '在线')})
                                    </span>
                                ) : null}
                            </strong>
                        </div>
                        {state.invites.length > 0 ? (
                            <div className="rc-stat" data-tone="warning">
                                <span className="rc-stat__dot" aria-hidden="true" />
                                <span className="rc-stat__label">{tailText(lang, 'Incoming requests', '待处理请求')}</span>
                                <strong className="rc-stat__value">{state.invites.length}</strong>
                            </div>
                        ) : null}
                        {state.pending.length > 0 ? (
                            <div className="rc-stat" data-tone="warning">
                                <span className="rc-stat__dot" aria-hidden="true" />
                                <span className="rc-stat__label">{tailText(lang, 'Awaiting approval', '待对方确认')}</span>
                                <strong className="rc-stat__value">{state.pending.length}</strong>
                            </div>
                        ) : null}
                    </div>
                </header>

                <RDPRelaySettingsCard lang={lang} />

                {/* Feedback banners */}
                {error ? (
                    <div className="rc-banner rc-banner--error" role="alert" data-testid="remote-control-error">
                        <svg className="rc-banner__icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <circle cx="12" cy="12" r="9" />
                            <path d="M12 8v4M12 16h.01" />
                        </svg>
                        <p className="rc-banner__text">{error}</p>
                        <button
                            type="button"
                            className="rc-banner__close"
                            onClick={() => setError('')}
                            aria-label={tailText(lang, 'Dismiss error', '关闭错误提示')}
                        >
                            ×
                        </button>
                    </div>
                ) : null}
                {notice ? (
                    <div className="rc-banner rc-banner--success" role="status" data-testid="remote-control-notice">
                        <svg className="rc-banner__icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <circle cx="12" cy="12" r="9" />
                            <path d="M8.5 12.5l2.3 2.3 4.7-5" />
                        </svg>
                        <p className="rc-banner__text">{notice}</p>
                        <button
                            type="button"
                            className="rc-banner__close"
                            onClick={() => setNotice('')}
                            aria-label={tailText(lang, 'Dismiss notice', '关闭提示')}
                        >
                            ×
                        </button>
                    </div>
                ) : null}

                {/* Incoming invitations waiting for local confirmation (high priority) */}
                {state.invites.length > 0 ? (
                    <section className="utilities-deploy-card rc-card rc-card--attention" data-testid="remote-control-invites-section">
                        <div className="rc-card__head">
                            <span className="rc-card__icon rc-card__icon--warning" aria-hidden="true">
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                    <path d="M18 8a6 6 0 1 0-12 0c0 7-3 9-3 9h18s-3-2-3-9" />
                                    <path d="M13.73 21a2 2 0 0 1-3.46 0" />
                                </svg>
                            </span>
                            <div className="rc-card__head-text">
                                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Incoming requests', '收到的控制请求')}</h3>
                                <p className="rc-card__desc">{tailText(lang, 'Review each request and choose whether to allow view-only or full control.', '请确认以下远控请求，可按需授予“仅查看”或“全功能控制”权限。')}</p>
                            </div>
                            <span className="rc-count-pill rc-count-pill--warning">{state.invites.length}</span>
                        </div>
                        <ul className="rc-list">
                            {state.invites.map((g) => {
                                const label = controllerLabel(g);
                                const sub = controllerSubLabel(g);
                                return (
                                    <li key={g.id} className="rc-row rc-row--invite" data-testid={`remote-invite-row-${g.id}`}>
                                        <div className="rc-row__identity">
                                            <span className="rc-avatar rc-avatar--warning" aria-hidden="true">{peerInitial(label)}</span>
                                            <div className="rc-row__meta">
                                                <div className="rc-row__title-line">
                                                    <strong className="rc-row__name">{label}</strong>
                                                    <span className="rc-pill" data-tone={g.permission === 'operate' ? 'primary' : 'neutral'}>
                                                        {tailText(lang, 'Requested: ', '申请：')}{permText(lang, g.permission)}
                                                    </span>
                                                </div>
                                                {sub ? <span className="rc-row__sub">{sub}</span> : null}
                                            </div>
                                        </div>
                                        <div className="rc-row__actions">
                                            <button
                                                type="button"
                                                className="utilities-btn rc-btn--compact rc-btn--primary"
                                                data-testid={`remote-invite-accept-view-${g.id}`}
                                                disabled={busy}
                                                onClick={() => void handleDecision(g.id, 'accept', 'view')}
                                            >
                                                {tailText(lang, 'Approve (View)', '通过（仅查看）')}
                                            </button>
                                            <button
                                                type="button"
                                                className="utilities-btn rc-btn--compact rc-btn--success"
                                                data-testid={`remote-invite-accept-${g.id}`}
                                                disabled={busy}
                                                onClick={() => void handleDecision(g.id, 'accept', 'operate')}
                                            >
                                                {tailText(lang, 'Approve (Control)', '通过（全功能控制）')}
                                            </button>
                                            <button
                                                type="button"
                                                className="utilities-btn utilities-btn--quiet-danger rc-btn--compact"
                                                data-testid={`remote-invite-reject-${g.id}`}
                                                disabled={busy}
                                                onClick={() => void handleDecision(g.id, 'reject')}
                                            >
                                                {tailText(lang, 'Reject', '拒绝')}
                                            </button>
                                            <button
                                                type="button"
                                                className="utilities-btn utilities-btn--ghost rc-btn--compact"
                                                data-testid={`remote-invite-ignore-${g.id}`}
                                                disabled={busy}
                                                onClick={() => void handleDecision(g.id, 'ignore')}
                                            >
                                                {tailText(lang, 'Ignore', '忽略')}
                                            </button>
                                        </div>
                                    </li>
                                );
                            })}
                        </ul>
                    </section>
                ) : null}

                {/* Invite peer by email or phone */}
                <section className="utilities-deploy-card rc-card rc-card--invite">
                    <div className="rc-card__head">
                        <span className="rc-card__icon" aria-hidden="true">
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                <path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" />
                                <circle cx="9" cy="7" r="4" />
                                <path d="M19 8v6M16 11h6" />
                            </svg>
                        </span>
                        <div className="rc-card__head-text">
                            <h3 className="utilities-deploy-card__title">{tailText(lang, 'Add peer to control', '添加远控对端')}</h3>
                            <p className="rc-card__desc">{tailText(lang, 'Send an invitation to another account; the peer will confirm via desktop notification.', '向对方账号发送远控邀请，对方通过通知同意后即可开始连接。')}</p>
                        </div>
                    </div>

                    <form className="rc-invite-form" onSubmit={(e) => void handleInvite(e)}>
                        <div className="rc-input-wrap">
                            <svg className="rc-input-wrap__icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.9} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
                                <circle cx="12" cy="7" r="4" />
                            </svg>
                            <input
                                ref={inputRef}
                                type="text"
                                className="utilities-input rc-invite-input"
                                data-testid="remote-control-account-input"
                                placeholder={tailText(lang, 'Enter peer email or phone number', '请输入对方邮箱或手机号')}
                                value={account}
                                onChange={(e) => {
                                    setAccount(e.target.value);
                                    if (error) setError('');
                                }}
                                disabled={busy}
                                autoComplete="off"
                            />
                            {account ? (
                                <button
                                    type="button"
                                    className="rc-input-wrap__clear"
                                    onClick={() => {
                                        setAccount('');
                                        inputRef.current?.focus();
                                    }}
                                    disabled={busy}
                                    aria-label={tailText(lang, 'Clear input', '清空输入')}
                                >
                                    ×
                                </button>
                            ) : null}
                        </div>

                        <div className="rc-select-wrap">
                            <select
                                className="utilities-input rc-permission-select"
                                data-testid="remote-control-permission-select"
                                value={permission}
                                onChange={(e) => setPermission(e.target.value === 'view' ? 'view' : 'operate')}
                                disabled={busy}
                                aria-label={tailText(lang, 'Permission', '权限')}
                            >
                                <option value="operate">{tailText(lang, 'Can operate', '可操作')}</option>
                                <option value="view">{tailText(lang, 'View only', '仅查看')}</option>
                            </select>
                            <svg className="rc-select-wrap__chevron" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="M6 9l6 6 6-6" />
                            </svg>
                        </div>

                        <button
                            type="submit"
                            data-testid="remote-control-invite-submit"
                            className="utilities-btn utilities-btn--primary rc-invite-submit"
                            disabled={busy}
                            aria-busy={submittingInvite}
                        >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="M22 2 11 13" />
                                <path d="M22 2 15 22l-4-9-9-4Z" />
                            </svg>
                            {submittingInvite ? tailText(lang, 'Sending…', '发送中…') : tailText(lang, 'Send invite', '发送邀请')}
                        </button>
                    </form>

                    <p className="rc-invite-hint">
                        {permission === 'operate'
                            ? tailText(lang, 'Full control: view the remote screen and control mouse & keyboard after approval.', '可操作模式：对方同意后可查看屏幕画面，并进行鼠标与键盘远程控制。')
                            : tailText(lang, 'View only: observe the remote screen without sending mouse or keyboard input.', '仅查看模式：对方同意后仅可观看屏幕画面，不发送键鼠操作。')}
                    </p>
                </section>

                {/* Same-account other devices */}
                {ownMachines.length > 0 ? (
                    <section className="utilities-deploy-card rc-card" data-testid="remote-control-own-machines-section">
                        <div className="rc-card__head">
                            <span className="rc-card__icon" aria-hidden="true">
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                    <rect x="2" y="3" width="20" height="14" rx="2" />
                                    <path d="M8 21h8M12 17v4" />
                                </svg>
                            </span>
                            <div className="rc-card__head-text">
                                <h3 className="utilities-deploy-card__title">{tailText(lang, 'My other devices', '我的其他设备')}</h3>
                                <p className="rc-card__desc">{tailText(lang, 'Other computers signed in with the same account. Click to connect directly.', '同一账号下登录的其他电脑，点击即可直接远控。')}</p>
                            </div>
                            <label className="rc-offline-toggle" data-testid="remote-control-show-offline-label">
                                <input
                                    type="checkbox"
                                    data-testid="remote-control-show-offline"
                                    checked={showOfflineOwn}
                                    onChange={(e) => {
                                        setShowOfflineOwn(e.target.checked);
                                        setOwnMachinesPage(1);
                                    }}
                                />
                                <span>{tailText(lang, 'Show offline devices', '显示离线机器')}</span>
                            </label>
                            <span className="rc-count-pill" data-active={onlineOwnCount > 0 ? 'true' : 'false'}>
                                {showOfflineOwn ? ownMachines.length : onlineOwnCount}
                            </span>
                        </div>
                        {visibleOwnMachines.length === 0 ? (
                            <div className="rc-empty" data-testid="remote-control-own-machines-empty">
                                <div className="rc-empty__body">
                                    <p className="rc-empty__title">{tailText(lang, 'No online devices', '当前没有在线的其他设备')}</p>
                                    <p className="rc-empty__desc">
                                        {tailText(
                                            lang,
                                            `Check "Show offline devices" to view all ${ownMachines.length} devices.`,
                                            `勾选「显示离线机器」可查看全部 ${ownMachines.length} 台设备。`,
                                        )}
                                    </p>
                                </div>
                            </div>
                        ) : (
                        <ul className="rc-device-grid" data-testid="remote-control-own-machines-grid">
                            {visibleOwnMachines.map((m) => {
                                const label = (m.name || m.id).trim();
                                const existing = state.grants.find((g) => g.same_account && g.machine_id === m.id);
                                return (
                                    <li key={m.id} className="rc-device-card" data-testid={`remote-own-machine-row-${m.id}`}>
                                        <div className="rc-device-card__head">
                                            <span className="rc-avatar rc-device-card__avatar" data-online={m.online ? 'true' : 'false'} aria-hidden="true">
                                                {peerInitial(label)}
                                                <span className="rc-avatar__presence" />
                                            </span>
                                            <div className="rc-device-card__meta">
                                                <div className="rc-device-card__title-line">
                                                    <strong className="rc-device-card__name" title={label}>{label}</strong>
                                                    <span className="rc-pill" data-tone={m.online ? 'success' : 'muted'}>
                                                        <span className="rc-pill__dot" aria-hidden="true" />
                                                        {m.online ? tailText(lang, 'Online', '在线') : tailText(lang, 'Offline', '离线')}
                                                    </span>
                                                </div>
                                                {m.name && m.id && m.name !== m.id ? (
                                                    <span className="rc-device-card__sub" title={m.id}>{m.id}</span>
                                                ) : null}
                                            </div>
                                        </div>
                                        <div className="rc-device-card__foot">
                                            {existing ? (
                                                <span className="rc-pill" data-tone="neutral">
                                                    {permText(lang, existing.permission)}
                                                </span>
                                            ) : <span />}
                                            <button
                                                type="button"
                                                className="utilities-btn utilities-btn--primary rc-btn--compact"
                                                data-testid={`remote-control-own-machine-${m.id}`}
                                                disabled={busy}
                                                onClick={() => void handleControlOwnMachine(m)}
                                            >
                                                {tailText(lang, 'Open remote desktop', '打开远控')}
                                            </button>
                                        </div>
                                    </li>
                                );
                            })}
                        </ul>
                        )}
                        {ownMachinesTotalPages > 1 ? (
                            <nav className="rc-pagination" data-testid="remote-control-own-machines-pagination" aria-label={tailText(lang, 'Device pages', '设备分页')}>
                                <button
                                    type="button"
                                    className="utilities-btn utilities-btn--ghost rc-btn--compact"
                                    data-testid="remote-control-own-machines-prev"
                                    disabled={currentOwnMachinesPage <= 1}
                                    onClick={() => setOwnMachinesPage((p) => Math.max(1, p - 1))}
                                >
                                    {tailText(lang, 'Prev', '上一页')}
                                </button>
                                <span className="rc-pagination__info" data-testid="remote-control-own-machines-page-info">
                                    {tailText(
                                        lang,
                                        `Page ${currentOwnMachinesPage} / ${ownMachinesTotalPages} · ${sortedOwnMachines.length} devices`,
                                        `第 ${currentOwnMachinesPage} / ${ownMachinesTotalPages} 页 · 共 ${sortedOwnMachines.length} 台`,
                                    )}
                                </span>
                                <button
                                    type="button"
                                    className="utilities-btn utilities-btn--ghost rc-btn--compact"
                                    data-testid="remote-control-own-machines-next"
                                    disabled={currentOwnMachinesPage >= ownMachinesTotalPages}
                                    onClick={() => setOwnMachinesPage((p) => Math.min(ownMachinesTotalPages, p + 1))}
                                >
                                    {tailText(lang, 'Next', '下一页')}
                                </button>
                            </nav>
                        ) : null}
                    </section>
                ) : null}

                {/* Primary two-column peer lists */}
                <div className="rc-grid">
                    {/* Incoming controllers authorized to control THIS computer */}
                    <section className="utilities-deploy-card rc-card" data-testid="remote-control-controlled-section">
                        <div className="rc-card__head">
                            <span className="rc-card__icon rc-card__icon--shield" aria-hidden="true">
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                    <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z" />
                                    <path d="M9 12l2 2 4-4" />
                                </svg>
                            </span>
                            <div className="rc-card__head-text">
                                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Controllers of this computer', '正在控制本机的控制端')}</h3>
                                <p className="rc-card__desc">{tailText(lang, 'Peers authorized to view or operate this computer.', '已获授权可访问或操作本机的对端设备。')}</p>
                            </div>
                            <span className="rc-count-pill" data-active={state.controlled.length > 0 ? 'true' : 'false'}>
                                {state.controlled.length}
                            </span>
                        </div>

                        {state.controlled.length === 0 ? (
                            <div className="rc-empty">
                                <span className="rc-empty__icon" aria-hidden="true">
                                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round">
                                        <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z" />
                                        <path d="M9.5 12.2 11.3 14l3.7-4" />
                                    </svg>
                                </span>
                                <div className="rc-empty__body">
                                    <p className="rc-empty__title">{tailText(lang, 'This computer is not being controlled', '当前无外部控制端')}</p>
                                    <p className="rc-empty__desc">{tailText(lang, 'No peer currently has control permission for this computer.', '暂无对端拥有本机控制权限，本机处于安全独立状态。')}</p>
                                </div>
                            </div>
                        ) : (
                            <ul className="rc-list">
                                {state.controlled.map((g) => {
                                    const label = controllerLabel(g);
                                    const sub = controllerSubLabel(g);
                                    return (
                                        <li key={g.id} className="rc-row" data-testid={`remote-controlled-row-${g.id}`}>
                                            <div className="rc-row__identity">
                                                <span className="rc-avatar rc-avatar--active" aria-hidden="true">{peerInitial(label)}</span>
                                                <div className="rc-row__meta">
                                                    <div className="rc-row__title-line">
                                                        <strong className="rc-row__name">{label}</strong>
                                                        <span className="rc-pill" data-tone={g.permission === 'operate' ? 'success' : 'neutral'}>
                                                            {permText(lang, g.permission)}
                                                        </span>
                                                    </div>
                                                    {sub ? <span className="rc-row__sub">{sub}</span> : null}
                                                </div>
                                            </div>
                                            <div className="rc-row__actions">
                                                <button
                                                    type="button"
                                                    className="utilities-btn utilities-btn--quiet-danger rc-btn--compact"
                                                    data-testid={`remote-revoke-controller-${g.id}`}
                                                    disabled={busy}
                                                    onClick={() => void handleRevoke(g.id)}
                                                >
                                                    {tailText(lang, 'Remove permission', '删除权限')}
                                                </button>
                                            </div>
                                        </li>
                                    );
                                })}
                            </ul>
                        )}
                    </section>

                    {/* Outgoing granted peers */}
                    <section className="utilities-deploy-card rc-card" data-testid="remote-control-grants-section">
                        <div className="rc-card__head">
                            <span className="rc-card__icon" aria-hidden="true">
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                    <rect x="2" y="4" width="20" height="13" rx="2" />
                                    <path d="M8 21h8M12 17v4" />
                                </svg>
                            </span>
                            <div className="rc-card__head-text">
                                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Authorized peers', '已授权可控制的对端')}</h3>
                                <p className="rc-card__desc">{tailText(lang, 'Remote computers you can open and control directly.', '已同意您连接的远端设备，点击即可打开远控窗口。')}</p>
                            </div>
                            <span className="rc-count-pill" data-active={state.grants.length > 0 ? 'true' : 'false'}>
                                {state.grants.length}
                            </span>
                        </div>

                        {state.grants.length === 0 ? (
                            <div className="rc-empty">
                                <span className="rc-empty__icon" aria-hidden="true">
                                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round">
                                        <rect x="2" y="4" width="20" height="13" rx="2" />
                                        <path d="M8 21h8M12 17v4" />
                                    </svg>
                                </span>
                                <div className="rc-empty__body">
                                    <p className="rc-empty__title">{tailText(lang, 'No authorized peers yet', '暂无已授权的对端')}</p>
                                    <p className="rc-empty__desc">{tailText(lang, 'Send an invite above to add a remote desktop.', '在上方输入对方账号发送邀请，对方同意后会显示在此处。')}</p>
                                </div>
                            </div>
                        ) : (
                            <ul className="rc-list">
                                {state.grants.map((g) => {
                                    const label = authorizedPeerLabel(g);
                                    const sub = authorizedPeerSubLabel(lang, g);
                                    return (
                                        <li key={g.id} className="rc-row" data-testid={`remote-grant-row-${g.id}`}>
                                            <div className="rc-row__identity">
                                                <span className="rc-avatar" data-online={g.online ? 'true' : 'false'} aria-hidden="true">
                                                    {peerInitial(label)}
                                                    <span className="rc-avatar__presence" />
                                                </span>
                                                <div className="rc-row__meta">
                                                    <div className="rc-row__title-line">
                                                        <strong className="rc-row__name">{label}</strong>
                                                        <span className="rc-pill" data-tone={g.online ? 'success' : 'muted'}>
                                                            <span className="rc-pill__dot" aria-hidden="true" />
                                                            {g.online ? tailText(lang, 'Online', '在线') : tailText(lang, 'Offline', '离线')}
                                                        </span>
                                                        <span className="rc-pill" data-tone="neutral">
                                                            {permText(lang, g.permission)}
                                                        </span>
                                                    </div>
                                                    {sub ? <span className="rc-row__sub">{sub}</span> : null}
                                                </div>
                                            </div>
                                            <div className="rc-row__actions">
                                                <button
                                                    type="button"
                                                    className="utilities-btn utilities-btn--primary rc-btn--compact"
                                                    data-testid={`remote-open-peer-${g.id}`}
                                                    disabled={busy}
                                                    onClick={() => void openRemoteGrant(g)}
                                                >
                                                    {tailText(lang, 'Open remote desktop', '打开远控')}
                                                </button>
                                                <button
                                                    type="button"
                                                    className="utilities-btn utilities-btn--quiet-danger rc-btn--compact"
                                                    disabled={busy}
                                                    onClick={() => void handleRevoke(g.id)}
                                                >
                                                    {tailText(lang, 'Remove', '移除')}
                                                </button>
                                            </div>
                                        </li>
                                    );
                                })}
                            </ul>
                        )}
                    </section>
                </div>

                {/* Outgoing pending invites */}
                {state.pending.length > 0 ? (
                    <section className="utilities-deploy-card rc-card" data-testid="remote-control-pending-section">
                        <div className="rc-card__head">
                            <span className="rc-card__icon rc-card__icon--warning" aria-hidden="true">
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                    <circle cx="12" cy="12" r="9" />
                                    <path d="M12 7v5l3 2" />
                                </svg>
                            </span>
                            <div className="rc-card__head-text">
                                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Pending peer confirmation', '等待对方确认')}</h3>
                                <p className="rc-card__desc">{tailText(lang, 'Invitations you sent that have not been responded to yet.', '已发出的邀请，等待对方在桌面通知中确认。')}</p>
                            </div>
                            <span className="rc-count-pill rc-count-pill--warning">{state.pending.length}</span>
                        </div>
                        <ul className="rc-list">
                            {state.pending.map((g) => {
                                const label = peerLabel(g);
                                const sub = peerSubLabel(g);
                                return (
                                    <li key={g.id} className="rc-row">
                                        <div className="rc-row__identity">
                                            <span className="rc-avatar rc-avatar--warning" aria-hidden="true">{peerInitial(label)}</span>
                                            <div className="rc-row__meta">
                                                <div className="rc-row__title-line">
                                                    <strong className="rc-row__name">{label}</strong>
                                                    <span className="rc-pill" data-tone="warning">
                                                        <span className="rc-pill__dot rc-pill__dot--pulse" aria-hidden="true" />
                                                        {tailText(lang, 'Pending', '待确认')}
                                                    </span>
                                                    <span className="rc-pill" data-tone="neutral">
                                                        {permText(lang, g.permission)}
                                                    </span>
                                                </div>
                                                {sub ? <span className="rc-row__sub">{sub}</span> : null}
                                            </div>
                                        </div>
                                        <div className="rc-row__actions">
                                            <button
                                                type="button"
                                                className="utilities-btn utilities-btn--ghost rc-btn--compact"
                                                disabled={busy}
                                                onClick={() => void handleRevoke(g.id)}
                                            >
                                                {tailText(lang, 'Cancel', '取消')}
                                            </button>
                                        </div>
                                    </li>
                                );
                            })}
                        </ul>
                    </section>
                ) : null}
            </div>

            {activeRemote ? (
                <RemoteDesktopViewport
                    lang={lang}
                    grant={activeRemote}
                    streamURL={activeStreamURL}
                    onClose={() => { openSeqRef.current += 1; setActiveRemoteTracked(null); setActiveStreamURL(''); }}
                />
            ) : null}
        </div>
    );
}

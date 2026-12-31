import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { tailText } from '../../i18n/mnTail';
import { RemoteDesktopViewport } from './RemoteDesktopViewport';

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

type RemoteControlApp = {
    ListRemoteControlState?: () => Promise<RemoteControlState>;
    InviteRemoteControl?: (account: string, permission: string) => Promise<RemoteControlGrant>;
    AcceptRemoteControlInvite?: (grantID: string) => Promise<void>;
    AcceptRemoteControlInviteWithPermission?: (grantID: string, permission: string) => Promise<void>;
    RejectRemoteControlInvite?: (grantID: string) => Promise<void>;
    IgnoreRemoteControlInvite?: (grantID: string) => Promise<void>;
    RevokeRemoteControl?: (grantID: string) => Promise<void>;
    GetRemoteControlStreamURL?: (grantID: string) => Promise<string>;
};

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

export function RemoteControlPanel({ lang, onBack }: { lang: string; onBack: () => void }) {
    const [state, setState] = useState<RemoteControlState>(EMPTY_STATE);
    const [account, setAccount] = useState('');
    const [permission, setPermission] = useState<RemotePermission>('operate');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [activeRemote, setActiveRemote] = useState<RemoteControlGrant | null>(null);
    const [activeStreamURL, setActiveStreamURL] = useState('');
    const openSeqRef = useRef(0);

    const openRemoteGrant = async (grant: RemoteControlGrant) => {
        const seq = ++openSeqRef.current;
        setActiveStreamURL('');
        setActiveRemote(grant);
        const getURL = remoteApp()?.GetRemoteControlStreamURL;
        if (!getURL) return;
        try {
            const url = await getURL(grant.id);
            if (seq === openSeqRef.current && url) setActiveStreamURL(url);
        } catch {
            // Keep viewport open with waiting state when direct stream URL is unavailable.
        }
    };

    const refresh = useCallback(async () => {
        const list = remoteApp()?.ListRemoteControlState;
        if (!list) return;
        try {
            const next = await list();
            setState(normalizeState(next));
        } catch (err) {
            setError(errMessage(err, tailText(lang, 'Failed to load remote control status', '无法读取远程控制状态')));
        }
    }, [lang]);

    useEffect(() => {
        void refresh();
        let off: (() => void) | undefined;
        try {
            off = EventsOn('notification:revoke', () => { void refresh(); });
        } catch {
            off = undefined;
        }
        return () => { off?.(); };
    }, [refresh]);

    const runAction = async (work: () => Promise<void>, okText: string) => {
        setBusy(true);
        setError('');
        setNotice('');
        try {
            await work();
            if (okText) setNotice(okText);
            await refresh();
        } catch (err) {
            setError(errMessage(err, tailText(lang, 'Operation failed', '操作失败')));
        } finally {
            setBusy(false);
        }
    };

    const handleInvite = async (e: React.FormEvent) => {
        e.preventDefault();
        const target = account.trim();
        if (!target) {
            setError(tailText(lang, 'Please enter a peer username (email or phone number)', '请输入对端 username（邮箱或手机号）'));
            return;
        }
        const invite = remoteApp()?.InviteRemoteControl;
        if (!invite) {
            setError(tailText(lang, 'Remote control is not available in this version', '当前版本暂不支持远程控制'));
            return;
        }
        await runAction(async () => {
            await invite(target, permission);
            setAccount('');
        }, tailText(lang, 'Invitation sent. Waiting for confirmation via notification.', '邀请已发送，等待对方通过通知确认（通过 / 拒绝 / 忽略）。'));
    };

    const handleRevoke = async (grantID: string) => {
        const revoke = remoteApp()?.RevokeRemoteControl;
        if (!revoke) return;
        await runAction(() => revoke(grantID), tailText(lang, 'Control permission removed', '已删除控制权限'));
    };

    const handleDecision = async (grantID: string, decision: 'accept' | 'reject' | 'ignore', acceptMode?: RemotePermission) => {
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

    return (
        <div className="utilities-page utilities-deploy" data-testid="remote-control-panel" data-mode="tools">
            <div className="utilities-page__header utilities-deploy__header">
                <button type="button" className="utilities-deploy__back" onClick={onBack}>
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M14 6l-6 6 6 6" /></svg>
                    {tailText(lang, 'Back', '返回')}
                </button>
                <div className="utilities-deploy__hero">
                    <div className="utilities-deploy__hero-icon" aria-hidden="true">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round">
                            <rect x="2.5" y="4" width="19" height="12.5" rx="2" />
                            <path d="M8 20.5h8M12 16.5v4" />
                            <path d="M9.5 10.5l2 2 3.5-4" />
                        </svg>
                    </div>
                    <div className="utilities-deploy__hero-text">
                        <h2>{tailText(lang, 'Remote Control', '远程控制')}</h2>
                        <p>{tailText(lang, 'Invite a peer by email or phone number. After they approve via notification, you can remotely control their desktop. Peers controlling this computer are listed below and can be revoked anytime.', '输入对端 username（邮箱或手机号）发起邀请，对方通过通知确认（通过 / 拒绝 / 忽略）后即可远程控制。控制本机的对端会列在下方，可随时删除其控制权限。')}</p>
                    </div>
                </div>
            </div>

            {error ? (
                <div className="utilities-deploy-card" role="alert" data-testid="remote-control-error">
                    <p style={{ color: 'var(--color-danger, #d93025)', margin: 0 }}>{error}</p>
                </div>
            ) : null}
            {notice ? (
                <div className="utilities-deploy-card" role="status" data-testid="remote-control-notice">
                    <p style={{ margin: 0 }}>{notice}</p>
                </div>
            ) : null}

            {/* Invite peer by email or phone */}
            <section className="utilities-deploy-card">
                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Add peer to control', '添加对端')}</h3>
                <form onSubmit={(e) => void handleInvite(e)} style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'center' }}>
                    <input
                        type="text"
                        data-testid="remote-control-account-input"
                        placeholder={tailText(lang, 'Peer email or phone number', '请输入对端邮箱或手机号')}
                        value={account}
                        onChange={(e) => setAccount(e.target.value)}
                        disabled={busy}
                        style={{ flex: '1 1 240px', minWidth: 200 }}
                    />
                    <select
                        data-testid="remote-control-permission-select"
                        value={permission}
                        onChange={(e) => setPermission(e.target.value === 'view' ? 'view' : 'operate')}
                        disabled={busy}
                        aria-label={tailText(lang, 'Permission', '权限')}
                    >
                        <option value="operate">{tailText(lang, 'Can operate', '可操作')}</option>
                        <option value="view">{tailText(lang, 'View only', '仅查看')}</option>
                    </select>
                    <button
                        type="submit"
                        data-testid="remote-control-invite-submit"
                        className="btn btn-primary"
                        disabled={busy}
                    >
                        {tailText(lang, 'Send invite', '发送邀请')}
                    </button>
                </form>
            </section>

            {/* Incoming controllers authorized to control THIS computer */}
            <section className="utilities-deploy-card" data-testid="remote-control-controlled-section">
                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Controllers of this computer', '正在控制本机的控制端')}</h3>
                {state.controlled.length === 0 ? (
                    <p style={{ opacity: 0.7, margin: 0 }}>{tailText(lang, 'No peer currently has control permission for this computer.', '暂无对端拥有本机控制权限。')}</p>
                ) : (
                    <ul style={{ listStyle: 'none', padding: 0, margin: 0, display: 'grid', gap: 8 }}>
                        {state.controlled.map((g) => (
                            <li key={g.id} data-testid={`remote-controlled-row-${g.id}`} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                                <div>
                                    <strong>{peerLabel(g)}</strong>
                                    {g.machine_name && g.account ? <span style={{ opacity: 0.7, marginLeft: 8 }}>{g.machine_name}</span> : null}
                                    <span style={{ opacity: 0.7, marginLeft: 8 }}>· {permText(lang, g.permission)}</span>
                                </div>
                                <button
                                    type="button"
                                    data-testid={`remote-revoke-controller-${g.id}`}
                                    disabled={busy}
                                    onClick={() => void handleRevoke(g.id)}
                                >
                                    {tailText(lang, 'Remove permission', '删除权限')}
                                </button>
                            </li>
                        ))}
                    </ul>
                )}
            </section>

            {/* Incoming invitations waiting for local confirmation */}
            {state.invites.length > 0 ? (
                <section className="utilities-deploy-card" data-testid="remote-control-invites-section">
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Incoming requests', '收到的控制请求')}</h3>
                    <ul style={{ listStyle: 'none', padding: 0, margin: 0, display: 'grid', gap: 8 }}>
                        {state.invites.map((g) => (
                            <li key={g.id} data-testid={`remote-invite-row-${g.id}`} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                                <div>
                                    <strong>{peerLabel(g)}</strong>
                                    <span style={{ opacity: 0.7, marginLeft: 8 }}>· {permText(lang, g.permission)}</span>
                                </div>
                                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                                    <button type="button" data-testid={`remote-invite-accept-view-${g.id}`} disabled={busy} onClick={() => void handleDecision(g.id, 'accept', 'view')}>
                                        {tailText(lang, 'Approve (View)', '通过（仅查看）')}
                                    </button>
                                    <button type="button" data-testid={`remote-invite-accept-${g.id}`} disabled={busy} onClick={() => void handleDecision(g.id, 'accept', 'operate')}>
                                        {tailText(lang, 'Approve (Control)', '通过（全功能控制）')}
                                    </button>
                                    <button type="button" data-testid={`remote-invite-reject-${g.id}`} disabled={busy} onClick={() => void handleDecision(g.id, 'reject')}>
                                        {tailText(lang, 'Reject', '拒绝')}
                                    </button>
                                    <button type="button" data-testid={`remote-invite-ignore-${g.id}`} disabled={busy} onClick={() => void handleDecision(g.id, 'ignore')}>
                                        {tailText(lang, 'Ignore', '忽略')}
                                    </button>
                                </div>
                            </li>
                        ))}
                    </ul>
                </section>
            ) : null}

            {/* Outgoing granted peers */}
            <section className="utilities-deploy-card" data-testid="remote-control-grants-section">
                <h3 className="utilities-deploy-card__title">{tailText(lang, 'Authorized peers', '已授权可控制的对端')}</h3>
                {state.grants.length === 0 ? (
                    <p style={{ opacity: 0.7, margin: 0 }}>{tailText(lang, 'No authorized peers yet.', '暂无已授权的对端。')}</p>
                ) : (
                    <ul style={{ listStyle: 'none', padding: 0, margin: 0, display: 'grid', gap: 8 }}>
                        {state.grants.map((g) => (
                            <li key={g.id} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                                <div>
                                    <strong>{peerLabel(g)}</strong>
                                    <span style={{ opacity: 0.7, marginLeft: 8 }}>· {permText(lang, g.permission)}</span>
                                    <span style={{ opacity: 0.7, marginLeft: 8 }}>· {g.online ? tailText(lang, 'Online', '在线') : tailText(lang, 'Offline', '离线')}</span>
                                </div>
                                <div style={{ display: 'flex', gap: 8 }}>
                                    <button type="button" data-testid={`remote-open-peer-${g.id}`} disabled={busy} onClick={() => void openRemoteGrant(g)}>
                                        {tailText(lang, 'Open remote desktop', '打开远控')}
                                    </button>
                                    <button type="button" disabled={busy} onClick={() => void handleRevoke(g.id)}>
                                        {tailText(lang, 'Remove', '移除')}
                                    </button>
                                </div>
                            </li>
                        ))}
                    </ul>
                )}
            </section>

            {/* Outgoing pending invites */}
            {state.pending.length > 0 ? (
                <section className="utilities-deploy-card" data-testid="remote-control-pending-section">
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Pending peer confirmation', '等待对方确认')}</h3>
                    <ul style={{ listStyle: 'none', padding: 0, margin: 0, display: 'grid', gap: 8 }}>
                        {state.pending.map((g) => (
                            <li key={g.id} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                                <div>
                                    <strong>{peerLabel(g)}</strong>
                                    <span style={{ opacity: 0.7, marginLeft: 8 }}>· {permText(lang, g.permission)}</span>
                                </div>
                                <button type="button" disabled={busy} onClick={() => void handleRevoke(g.id)}>
                                    {tailText(lang, 'Cancel', '取消')}
                                </button>
                            </li>
                        ))}
                    </ul>
                </section>
            ) : null}

            {activeRemote ? (
                <RemoteDesktopViewport
                    lang={lang}
                    grant={activeRemote}
                    streamURL={activeStreamURL}
                    onClose={() => { openSeqRef.current += 1; setActiveRemote(null); setActiveStreamURL(''); }}
                />
            ) : null}
        </div>
    );
}

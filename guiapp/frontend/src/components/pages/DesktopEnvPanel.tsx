import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { tailText } from '../../i18n/mnTail';
import { startVisibleInterval } from '../../utils/visibleInterval';

type DesktopEnvDevice = {
    device?: string;
    hub_url?: string;
    account?: string;
    node_id?: string;
    name?: string;
    online?: boolean;
    active?: boolean;
    simulator?: string;
};

type DesktopEnvStatus = {
    enabled?: boolean;
    status?: string;
    hub_url?: string;
    default_hub?: string;
    account?: string;
    node_id?: string;
    online?: boolean;
    occupied?: boolean;
    holder?: string;
    holder_hub?: string;
    queue?: number;
    mode?: string;
    os?: string;
    edition?: string;
    sessions?: number;
    error?: string;
    gap?: string;
    simulator?: string;
    sim_udid?: string;
    sim_ready?: boolean;
    sim_reason?: string;
    session_user?: string;
    session_id?: string;
    attach_mode?: string;
    queue_reason?: string;
    simulator_ok?: boolean;
    simulator_name?: string;
    simulator_runtime?: string;
    simulator_reason?: string;
    simulator_gesture?: boolean;
    simulator_devices?: Array<{ udid?: string; name?: string; runtime?: string }>;
    simulator_shutdown?: string[];
    claim_account?: string;
    verify_required?: boolean;
    verify_sent_to?: string;
    machine_name?: string;
    devices?: DesktopEnvDevice[];
    auth_required?: boolean;
    auth_request_id?: string;
    auth_title?: string;
    auth_reason?: string;
    auth_device?: string;
    auth_requested_at?: string;
};

/* The desktop environment registers itself as a private computer of one
 * account, the way a private bot registers: the hub issues the enrollment
 * code. The code is only needed for a hub this GUI cannot claim on. */
const DESKTOP_ENV_MACOS = 'macos';
const DESKTOP_ENV_IOS_SIMULATOR = 'ios_simulator';

function deviceKindLabel(lang: string, kind: string, os?: string): string {
    switch (kind) {
        case DESKTOP_ENV_IOS_SIMULATOR:
            return tailText(lang, 'iOS Simulator', 'iOS 模拟器');
        case DESKTOP_ENV_MACOS:
        case '':
            /* Only a Mac names its own screen "macOS"; everywhere else the
             * hub knows this computer without a device kind. */
            return os === 'darwin'
                ? tailText(lang, 'macOS computer', 'macOS 电脑')
                : tailText(lang, 'This computer', '本机屏幕');
        default:
            return kind || '—';
    }
}

/* "Only on macOS" is a fact about this machine, not a fault. Showing it
 * under an online Windows or Linux computer reads as something broken. */
function simulatorStatusVisible(status: DesktopEnvStatus): boolean {
    if (status.simulator_ok) return true;
    const reason = (status.simulator_reason || status.sim_reason || '').trim();
    if (reason === 'iOS Simulator is only available on macOS') return false;
    return status.os === 'darwin' || reason !== '';
}

function simulatorLine(lang: string, status: DesktopEnvStatus): string {
    const devices = status.simulator_devices || [];
    if (devices.length > 1 && !status.sim_udid) {
        const names = devices.map(item => [item.name, item.runtime].filter(Boolean).join(' ')).filter(Boolean).join(', ');
        return `${tailText(lang, 'choose a booted iOS Simulator', '请选择一台已启动的 iOS 模拟器')}: ${names}`;
    }
    if (status.simulator_ok) {
        const name = [status.simulator_name, status.simulator_runtime].filter(Boolean).join(' ');
        const gesture = status.simulator_gesture
            ? ''
            : ` ${tailText(lang, 'Screenshot only; this simctl cannot inject gestures.', '只能截屏；当前 simctl 不能注入手势。')}`;
        return `${tailText(lang, 'iOS Simulator', 'iOS 模拟器')} ${name}${gesture}`.trim();
    }
    return simulatorReasonText(lang, status.simulator_reason || '');
}

function simulatorReasonText(lang: string, reason: string): string {
    switch ((reason || '').trim()) {
        case '':
            return tailText(lang, 'iOS Simulator status is unavailable', '还没有 iOS 模拟器状态');
        case 'iOS Simulator is only available on macOS':
            return tailText(lang, reason, 'iOS 模拟器只在 macOS 上可用');
        case 'Xcode command line tools are missing (xcrun simctl)':
            return tailText(lang, reason, '缺少 Xcode 命令行工具（xcrun simctl）');
        case 'cannot list booted iOS Simulators':
            return tailText(lang, reason, '无法列出已启动的 iOS 模拟器');
        case 'no booted iOS Simulator; start one in Simulator.app':
            return tailText(lang, reason, '没有已启动的 iOS 模拟器；请先在 Simulator.app 中启动');
        case 'choose a booted iOS Simulator':
            return tailText(lang, reason, '请选择一台已启动的 iOS 模拟器');
        case 'Screenshot only; this simctl cannot inject gestures.':
            return tailText(lang, reason, '只能截屏；当前 simctl 不能注入手势。');
        default:
            if ((reason || '').startsWith('no booted iOS Simulator; start one in Simulator.app:')) {
                const names = reason.slice('no booted iOS Simulator; start one in Simulator.app:'.length).trim();
                return `${tailText(lang, 'no booted iOS Simulator; start one in Simulator.app', '没有已启动的 iOS 模拟器；请先在 Simulator.app 中启动')}: ${names}`;
            }
            return reason || '';
    }
}

/* desktopEnvGap (desktop_env_release.go) explains in one line why the
 * environment is not fully available. Translate the fixed sentences. */
function desktopEnvGapText(lang: string, raw: string): string {
    switch ((raw || '').trim()) {
        case '':
            return '';
        case 'this system keeps one interactive session, so bots take turns':
            return tailText(lang, raw, '这台系统只保留一个交互会话，Bot 依次轮流使用。');
        case 'waiting for an interactive session':
            return tailText(lang, raw, '正在等待交互会话。');
        case 'the interactive session is still starting':
            return tailText(lang, raw, '交互会话仍在启动中。');
        case 'no interactive session is attached':
            return tailText(lang, raw, '尚未附加交互会话。');
        case 'interactive session is already held':
            return tailText(lang, raw, '交互会话已被占用。');
        case 'interactive session is already held; this edition will not launch another':
            return tailText(lang, raw, '交互会话已被占用，这一版系统不会再开一个。');
        case 'this edition only queues; a second interactive session is not launched':
            return tailText(lang, raw, '这一版系统只排队，不会再开一个交互会话。');
        default:
            return raw;
    }
}

function desktopEnvAttachText(lang: string, mode: string): string {
    switch ((mode || '').trim()) {
        case '':
            return '';
        case 'attached':
            return tailText(lang, 'Attached', '已接上');
        case 'queued':
            return tailText(lang, 'Queued', '排队中');
        case 'launched':
            return tailText(lang, 'Starting', '正在启动');
        default:
            return mode;
    }
}

/* The backend reports enroll/service failures as fixed English sentences
 * (corelib/desktopenv/enroll.go, desktop_env_runtime.go,
 * desktop_env_claim.go). Translate the known ones for the panel; unknown
 * text passes through untouched. */
function desktopEnvErrorText(lang: string, raw: string, os?: string): string {
    switch ((raw || '').trim()) {
        case '':
            return '';
        case 'desktop environment is unavailable':
            return tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。');
        case 'enrollment code is required':
            return tailText(lang, 'The enrollment code is required.', '请输入注册码。');
        case 'enrollment code is invalid':
        case 'registration code is not valid':
            return tailText(lang, 'The enrollment code is invalid.', '注册码无效。');
        case 'enrollment code has expired':
            return tailText(lang, 'The enrollment code has expired.', '注册码已过期。');
        case 'enrollment code has already been used':
            return tailText(lang, 'The enrollment code has already been used.', '注册码已被使用。');
        case 'enrollment code is bound to another account':
            return tailText(lang, 'The enrollment code is bound to another account.', '注册码绑定在其他帐号上。');
        case 'this account is not on this hub':
            return tailText(lang, 'This account is not on this hub.', '该账号不在此 Hub 上。');
        case 'this hub cannot send a verification code':
            return tailText(lang, 'This hub cannot send a verification code.', '此 Hub 没有配置邮件/短信验证。');
        case 'too many registration attempts; try again later':
            return tailText(lang, 'Too many registration attempts; try again later.', '注册请求过于频繁，请稍后再试。');
        case 'the hub refused this registration':
            return tailText(lang, 'The hub refused this registration.', 'Hub 拒绝了这次注册。');
        case 'desktop registration is disabled on this hub':
            return tailText(lang, 'Desktop registration is disabled on this hub.', '此 Hub 已关闭桌面注册。');
        case 'this hub cannot issue a registration code; paste an enrollment code instead':
            return tailText(lang, 'This hub cannot issue a registration code; paste an enrollment code instead.', '此 Hub 无法自动换取注册码，请粘贴注册码。');
        case 'the verification code is required':
            return tailText(lang, 'The verification code is required.', '请输入验证码。');
        case 'there is no registration waiting for a verification code':
            return tailText(lang, 'There is no registration waiting for a verification code.', '没有等待验证码的注册。');
        case 'this machine has no booted iOS Simulator':
            return tailText(lang, 'This machine has no booted iOS Simulator.', '这台机器没有已启动的 iOS 模拟器。');
        case 'this registration code is for another computer':
            return tailText(lang, 'This registration code is for another computer.', '这个注册码属于另一台电脑。');
        case 'the previous registration of this computer is still on the hub':
            return tailText(lang, 'The previous registration of this computer is still on the hub.', '这台电脑上一次的注册还留在 Hub 上。');
        default:
            return desktopEnvTargetErrorText(lang, raw, os);
    }
}

/* A computer serves one device. The refusal names both sides so the
 * operator knows which computer was asked. */
function desktopEnvTargetErrorText(lang: string, raw: string, os?: string): string {
    const trimmed = (raw || '').trim();
    if (!trimmed.startsWith('this computer serves ')) {
        return raw;
    }
    const rest = trimmed.slice('this computer serves '.length);
    const [serves, notServes] = rest.split(', not ');
    if (!notServes) {
        return raw;
    }
    const servesLabel = deviceKindLabel(lang, serves === 'host' ? DESKTOP_ENV_MACOS : serves, os);
    const notLabel = deviceKindLabel(lang, notServes, os);
    return tailText(lang, `This computer serves ${servesLabel}, not ${notLabel}.`, `这台电脑只提供 ${servesLabel}，不提供 ${notLabel}。`);
}

type DesktopEnvApp = {
    GetDesktopEnvStatus?: () => Promise<DesktopEnvStatus>;
    SetDesktopEnvEnabled?: (enabled: boolean, hubURL: string, code: string) => Promise<DesktopEnvStatus>;
    RegisterDesktopEnv?: (hubURL: string, account: string, devices: string[]) => Promise<DesktopEnvStatus>;
    VerifyDesktopEnvRegistration?: (code: string) => Promise<DesktopEnvStatus>;
    ResolveDesktopEnvAuth?: (requestID: string, granted: boolean) => Promise<DesktopEnvStatus>;
    AddDesktopEnvHub?: (hubURL: string, account: string, code: string, deviceKind: string) => Promise<DesktopEnvStatus>;
    RemoveDesktopEnvHub?: (hubURL: string, deviceKind: string) => Promise<DesktopEnvStatus>;
    ForceReleaseDesktopEnv?: () => Promise<DesktopEnvStatus>;
};

function desktopEnvApp(): DesktopEnvApp | null {
    const app = (window as unknown as { go?: { main?: { App?: DesktopEnvApp } } }).go?.main?.App;
    return app ?? null;
}

function statusLabel(lang: string, status: DesktopEnvStatus): string {
    switch (status.status) {
        case 'registering':
            return tailText(lang, 'Registering', '注册中');
        case 'online':
            return tailText(lang, 'Online', '在线');
        case 'occupied':
            return tailText(lang, 'Occupied', '已占用');
        default:
            if (status.online) {
                return tailText(lang, 'Online', '在线');
            }
            return tailText(lang, 'Offline', '离线');
    }
}

function deviceOnlineLabel(lang: string, online: boolean): string {
    return online
        ? tailText(lang, 'Online', '在线')
        : tailText(lang, 'Offline', '离线');
}

function hubURLPort(url: URL): string {
    if (url.port) return url.port;
    if (url.protocol === 'https:') return '443';
    if (url.protocol === 'http:') return '80';
    return '';
}

/* The default port may be written on only one side. A different port, scheme,
 * or path is a different hub. A query is not part of the address. */
function sameHubAddress(left: string, right: string): boolean {
    const a = (left || '').trim();
    const b = (right || '').trim();
    if (!a || !b) return false;
    let leftURL: URL;
    let rightURL: URL;
    try {
        leftURL = new URL(a);
        rightURL = new URL(b);
    } catch {
        return a.replace(/\/+$/, '').toLowerCase() === b.replace(/\/+$/, '').toLowerCase();
    }
    if (!leftURL.host || !rightURL.host) {
        return a.replace(/\/+$/, '').toLowerCase() === b.replace(/\/+$/, '').toLowerCase();
    }
    return leftURL.protocol.toLowerCase() === rightURL.protocol.toLowerCase()
        && leftURL.hostname.toLowerCase() === rightURL.hostname.toLowerCase()
        && hubURLPort(leftURL) === hubURLPort(rightURL)
        && leftURL.pathname.replace(/\/+$/, '') === rightURL.pathname.replace(/\/+$/, '');
}

export function DesktopEnvPanel({ lang, onBack }: { lang: string; onBack: () => void }) {
    const [status, setStatus] = useState<DesktopEnvStatus>({ status: 'offline', mode: 'queue' });
    const [hub, setHub] = useState('');
    const [account, setAccount] = useState('');
    /* The status poll must not put a cleared field back. The person clears
     * the address to name somebody else, and the hub address to type another hub. */
    const accountEdited = useRef(false);
    const hubEdited = useRef(false);
    /* A slower status reply must not cover a newer one. Registration does
     * the same: an in-flight poll is dropped once the result is known. */
    const refreshGen = useRef(0);
    const [code, setCode] = useState('');
    const [verifyCode, setVerifyCode] = useState('');
    const [wantMacOS, setWantMacOS] = useState(true);
    const [wantSimulator, setWantSimulator] = useState(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');

    const refresh = useCallback(async () => {
        const app = desktopEnvApp();
        if (!app?.GetDesktopEnvStatus) return;
        const gen = ++refreshGen.current;
        const next = await app.GetDesktopEnvStatus();
        if (gen !== refreshGen.current) return;
        const resolved = next || { status: 'offline' };
        setStatus((prev) => {
            try {
                if (JSON.stringify(prev) === JSON.stringify(resolved)) return prev;
            } catch { /* fall through */ }
            return resolved;
        });
        setHub((current) => (hubEdited.current ? current : current || next?.hub_url || next?.default_hub || ''));
        setAccount((current) => (accountEdited.current ? current : current || next?.account || ''));
    }, []);

    useEffect(() => {
        void refresh().catch((err) => setError(err instanceof Error ? err.message : String(err)));
    }, [refresh]);

    /* A bot asks for an authorization while the person works. The panel
     * polls so the request shows up without a manual refresh. */
    useEffect(() => startVisibleInterval(() => {
        void refresh().catch(() => undefined);
    }, 3000), [refresh]);

    /* The simulator is a computer of its own. It can only be picked on a
     * Mac with a booted simulator, and only a Mac has two computers to
     * pick from at all. */
    const isMac = status.os === 'darwin';
    const simulatorReady = isMac && Boolean(status.simulator_ok);
    const selectedDevices = useMemo(() => {
        const out: string[] = [];
        if (wantMacOS) out.push(DESKTOP_ENV_MACOS);
        if (wantSimulator && simulatorReady) out.push(DESKTOP_ENV_IOS_SIMULATOR);
        return out;
    }, [wantMacOS, wantSimulator, simulatorReady]);

    /* Only a hub that is known to be a different one needs a pasted
     * enrollment code. An empty field is this GUI's own hub: the service
     * fills the default. Before that default is known, this is not some
     * other hub either. */
    const typedHub = hub.trim();
    const knownHub = (status.default_hub || '').trim();
    const crossHub = typedHub !== '' && knownHub !== '' && !sameHubAddress(typedHub, knownHub);

    const run = async (action: () => Promise<DesktopEnvStatus | undefined>, fallback: DesktopEnvStatus) => {
        setBusy(true);
        setError('');
        try {
            const next = await action();
            refreshGen.current += 1;
            setStatus(next || fallback);
            return true;
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
            await refresh().catch(() => undefined);
            return false;
        } finally {
            setBusy(false);
        }
    };

    const register = async () => {
        const app = desktopEnvApp();
        if (crossHub) {
            if (app?.AddDesktopEnvHub) {
                const kind = selectedDevices[0] || DESKTOP_ENV_MACOS;
                const ok = await run(() => app.AddDesktopEnvHub!(hub.trim(), account.trim(), code.trim(), kind), { status: 'online' });
                if (ok) setCode('');
                return;
            }
            const setEnabled = app?.SetDesktopEnvEnabled;
            if (!setEnabled) {
                setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
                return;
            }
            await run(() => setEnabled(true, hub.trim(), code.trim()), { status: 'online' });
            return;
        }
        const registerDevices = app?.RegisterDesktopEnv;
        if (!registerDevices) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        await run(() => registerDevices(hub.trim(), account.trim(), selectedDevices), { status: 'online' });
    };

    const unregister = async () => {
        const setEnabled = desktopEnvApp()?.SetDesktopEnvEnabled;
        if (!setEnabled) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        await run(() => setEnabled(false, hub.trim(), ''), { status: 'offline' });
        setCode('');
        setVerifyCode('');
    };

    const verify = async () => {
        const verifyRegistration = desktopEnvApp()?.VerifyDesktopEnvRegistration;
        if (!verifyRegistration) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        const ok = await run(() => verifyRegistration(verifyCode.trim()), { status: 'online' });
        if (ok) setVerifyCode('');
    };

    const addHub = async () => {
        const addFn = desktopEnvApp()?.AddDesktopEnvHub;
        if (!addFn) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        const kind = selectedDevices[0] || DESKTOP_ENV_MACOS;
        const ok = await run(() => addFn(hub.trim(), account.trim(), code.trim(), kind), { status: 'online' });
        if (ok) setCode('');
    };

    const removeHub = async (hubURL: string, deviceKind: string) => {
        const removeFn = desktopEnvApp()?.RemoveDesktopEnvHub;
        if (!removeFn) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        await run(() => removeFn(hubURL, deviceKind), { status: 'offline' });
    };

    const forceRelease = async () => {
        const releaseFn = desktopEnvApp()?.ForceReleaseDesktopEnv;
        if (!releaseFn) return;
        await run(() => releaseFn(), { status: 'online', occupied: false, holder: '' });
    };

    /* The person does the privileged action themselves; the GUI only
     * carries the answer back to the bot. */
    const resolveAuth = async (requestID: string, granted: boolean) => {
        const resolve = desktopEnvApp()?.ResolveDesktopEnvAuth;
        if (!resolve) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        await run(() => resolve(requestID, granted), { status: 'online' });
    };

    const enabled = Boolean(status.enabled);
    const hasAddHubBinding = Boolean(desktopEnvApp()?.AddDesktopEnvHub);
    const hasRemoveHubBinding = Boolean(desktopEnvApp()?.RemoveDesktopEnvHub);
    const hasForceReleaseBinding = Boolean(desktopEnvApp()?.ForceReleaseDesktopEnv);
    const hubAlreadyRegistered = Boolean(
        typedHub && (
            (status.devices || []).some((d) => {
                const devHub = (d.hub_url || status.hub_url || '').trim();
                return devHub !== '' && sameHubAddress(devHub, typedHub);
            })
            || (status.hub_url && sameHubAddress(status.hub_url, typedHub))
        ),
    );
    const canAddAnotherHub = enabled && hasAddHubBinding && typedHub !== '' && !hubAlreadyRegistered;
    const modeText = status.mode === 'parallel'
        ? tailText(lang, 'Same account can run in parallel on different system users. One interactive session is never shared.', '同帐号可在不同系统用户上并行。同一交互会话不会被两个 Bot 同时占用。')
        : tailText(lang, 'Same account queues on this machine. Windows Home and a single foreground session only queue.', '同帐号在这台机器上排队。Windows 家庭版和只有一个前台会话时只排队。');

    /* One failed toggle produces BOTH the thrown error (local state) and the
     * refreshed status.error with the same sentence — de-duplicate into a
     * single alert banner instead of stacking two identical bars. */
    const alerts = Array.from(new Set(
        [error, status.error || '']
            .map((raw) => desktopEnvErrorText(lang, raw, status.os).trim())
            .filter(Boolean),
    ));

    const hasSession = Boolean(status.occupied || status.queue || status.attach_mode);
    const sessionText = [
        status.session_user ? `${tailText(lang, 'System user', '系统用户')} ${status.session_user}` : '',
        status.session_id ? `${tailText(lang, 'Session', '会话')} ${status.session_id}` : '',
        desktopEnvAttachText(lang, status.attach_mode || ''),
    ].filter(Boolean).join(' · ');

    return (
        <div className="utilities-page utilities-deploy" data-testid="desktop-env-panel" data-mode="tools">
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
                        </svg>
                    </div>
                    <div className="utilities-deploy__hero-text">
                        <h2 className="utilities-page__title">{tailText(lang, 'Desktop environment', '桌面环境服务')}</h2>
                        <p className="utilities-page__subtitle">
                            {tailText(
                                lang,
                                'This computer registers with Hub and shows its screen in the bot computer area. Computer Use and Browser Use share that picture. Off by default.',
                                '这台电脑向 Hub 注册，画面显示在 Bot 的电脑区。Computer Use 与 Browser Use 走同一路画面。默认关闭。',
                            )}
                        </p>
                    </div>
                </div>
            </div>
            {alerts.length ? (
                <div className="utilities-devenv-alert" role="alert" data-testid="desktop-env-error">
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <path d="M12 9v4M12 17h.01" />
                        <path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z" />
                    </svg>
                    <div className="utilities-devenv-alert__body">
                        {alerts.map((text) => <p key={text}>{text}</p>)}
                    </div>
                </div>
            ) : null}
            {status.auth_required && status.auth_request_id ? (
                <section className="utilities-deploy-card utilities-devenv-card" data-testid="desktop-env-auth">
                    <div className="utilities-devenv-card__head">
                        <div className="utilities-devenv-card__head-icon" aria-hidden="true">
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                                <rect x="4" y="10.5" width="16" height="10" rx="2" />
                                <path d="M8 10.5V7a4 4 0 0 1 8 0v3.5" />
                            </svg>
                        </div>
                        <h3 className="utilities-deploy-card__title">{tailText(lang, 'Authorization requested', '需要人工授权')}</h3>
                    </div>
                    <p className="utilities-page__subtitle" data-testid="desktop-env-auth-title">
                        {status.auth_title || tailText(lang, 'The bot asks for your authorization.', '机器人请求你的授权。')}
                    </p>
                    {status.auth_reason ? (
                        <p className="utilities-page__subtitle" data-testid="desktop-env-auth-reason">{status.auth_reason}</p>
                    ) : null}
                    <p className="utilities-page__subtitle">
                        {tailText(
                            lang,
                            'Do the privileged action yourself (answer the administrator or UAC prompt), then confirm. The bot never sees your password.',
                            '请你自己完成提权操作（管理员或 UAC 弹窗），然后点确认。密码不会经过机器人。',
                        )}
                    </p>
                    <div className="utilities-actions">
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--primary"
                            data-testid="desktop-env-auth-grant"
                            disabled={busy}
                            onClick={() => { void resolveAuth(status.auth_request_id || '', true); }}
                        >
                            {tailText(lang, 'I have authorized it', '我已完成授权')}
                        </button>
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--ghost"
                            data-testid="desktop-env-auth-deny"
                            disabled={busy}
                            onClick={() => { void resolveAuth(status.auth_request_id || '', false); }}
                        >
                            {tailText(lang, 'Decline', '拒绝')}
                        </button>
                    </div>
                </section>
            ) : null}
            <section className="utilities-deploy-card utilities-devenv-card">
                <div className="utilities-devenv-card__head">
                    <div className="utilities-devenv-card__head-icon" aria-hidden="true">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                            <path d="M18.4 2.6a2.1 2.1 0 0 1 3 3L8 19l-4 1 1-4Z" />
                        </svg>
                    </div>
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Register with Hub', '注册到 Hub')}</h3>
                </div>
                <p className="utilities-page__subtitle">
                    {tailText(
                        lang,
                        'This computer registers as a private computer of one account, the way a private bot registers: your own email or phone registers right away, and someone else\'s gets a verification code. Unregistering removes every computer and releases the session.',
                        '这台电脑像私有 Bot 一样注册成某个帐号的私有电脑：填自己的邮箱或手机号直接注册，填别人的邮箱或手机号 Hub 会给那个帐号发验证码。取消注册会移除所有电脑并释放会话。',
                        '這台電腦像私有 Bot 一樣註冊成某個帳號的私有電腦：填自己的電子郵件或手機號直接註冊，填別人的電子郵件或手機號 Hub 會給那個帳號發驗證碼。取消註冊會移除所有電腦並釋放工作階段。',
                    )}
                </p>
                <div className="utilities-devenv-grid">
                    <label className="utilities-field utilities-devenv-field">
                        <span>{tailText(lang, 'Hub address', 'Hub 地址')}</span>
                        <input
                            className="utilities-input"
                            data-testid="desktop-env-hub"
                            value={hub}
                            placeholder={status.default_hub || 'https://hub.example.com'}
                            onChange={(event) => {
                                hubEdited.current = true;
                                setHub(event.target.value);
                            }}
                        />
                    </label>
                    <label className="utilities-field utilities-devenv-field">
                        <span>{tailText(lang, 'Email or phone', '邮箱或手机号', '電子郵件或手機號')}</span>
                        <input
                            className="utilities-input"
                            data-testid="desktop-env-account"
                            value={account}
                            autoComplete="off"
                            placeholder={status.account || 'name@example.com'}
                            onChange={(event) => {
                                accountEdited.current = true;
                                setAccount(event.target.value);
                            }}
                        />
                    </label>
                </div>
                <div className="utilities-devenv-rows">
                    <div className="utilities-devenv-row" data-testid="desktop-env-devices-picker">
                        <span className="utilities-devenv-row__label">{tailText(lang, 'Computers', '电脑')}</span>
                        <span className="utilities-devenv-row__value">
                            {isMac ? (
                                <>
                                    <label>
                                        <input
                                            type="checkbox"
                                            data-testid="desktop-env-device-macos"
                                            checked={wantMacOS}
                                            disabled={busy}
                                            onChange={(event) => setWantMacOS(event.target.checked)}
                                        />
                                        {tailText(lang, 'This Mac', 'macOS 本机')}
                                    </label>
                                    <label>
                                        <input
                                            type="checkbox"
                                            data-testid="desktop-env-device-ios"
                                            checked={wantSimulator && simulatorReady}
                                            disabled={busy || !simulatorReady}
                                            onChange={(event) => setWantSimulator(event.target.checked)}
                                        />
                                        {tailText(lang, 'iOS Simulator', 'iOS 模拟器')}
                                    </label>
                                </>
                            ) : (
                                /* Every platform but a Mac has this machine's own
                                 * screen and nothing else, so the computer is a
                                 * fact here, not a choice. */
                                <span data-testid="desktop-env-device-own">
                                    {tailText(lang, 'This computer', '这台电脑')}
                                </span>
                            )}
                        </span>
                    </div>
                </div>
                {crossHub ? (
                    <>
                        <div className="utilities-devenv-grid">
                            <label className="utilities-field utilities-devenv-field">
                                <span>{tailText(lang, 'Enroll code', '注册码')}</span>
                                <input
                                    className="utilities-input utilities-devenv-code"
                                    data-testid="desktop-env-code"
                                    value={code}
                                    autoComplete="off"
                                    spellCheck={false}
                                    placeholder="AABBCCDDEEFF0011"
                                    onChange={(event) => setCode(event.target.value)}
                                />
                            </label>
                        </div>
                        <div className="utilities-devenv-note" data-testid="desktop-env-code-hint">
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <circle cx="12" cy="12" r="10" />
                                <path d="M12 16v-4M12 8h.01" />
                            </svg>
                            <p>
                                {tailText(
                                    lang,
                                    'This hub is not the one this GUI is registered with, so the code cannot be fetched for you. Paste the one-time code of that hub; it is bound to the account, valid for 3 hours, spent on the first attempt.',
                                    '这个 Hub 不是本 GUI 注册的 Hub，无法自动换取注册码。请粘贴它的一次性注册码：绑定帐号、3 小时有效、第一次使用即作废。',
                                )}
                            </p>
                        </div>
                    </>
                ) : null}
                {status.verify_required ? (
                    <div className="utilities-devenv-grid" data-testid="desktop-env-verify">
                        <label className="utilities-field utilities-devenv-field">
                            <span>{tailText(lang, 'Verification code', '验证码')}</span>
                            <input
                                className="utilities-input utilities-devenv-code"
                                data-testid="desktop-env-verify-code"
                                value={verifyCode}
                                autoComplete="off"
                                inputMode="numeric"
                                placeholder="123456"
                                onChange={(event) => setVerifyCode(event.target.value)}
                            />
                        </label>
                        <div className="utilities-field utilities-devenv-field">
                            <span>{tailText(lang, 'Sent to', '发送到')}</span>
                            <p className="utilities-page__subtitle" data-testid="desktop-env-verify-sent-to">{status.verify_sent_to || '—'}</p>
                        </div>
                    </div>
                ) : null}
                <div className="utilities-actions">
                    {enabled ? null : (
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--primary"
                            data-testid="desktop-env-register"
                            disabled={busy}
                            onClick={() => { void register(); }}
                        >
                            {tailText(lang, 'Register with Hub', '注册到 Hub')}
                        </button>
                    )}
                    {canAddAnotherHub ? (
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--primary"
                            data-testid="desktop-env-add-hub"
                            disabled={busy}
                            onClick={() => { void addHub(); }}
                        >
                            {tailText(lang, 'Add this Hub', '添加到此 Hub')}
                        </button>
                    ) : null}
                    {enabled ? (
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--ghost"
                            data-testid="desktop-env-unregister"
                            disabled={busy}
                            onClick={() => { void unregister(); }}
                        >
                            {tailText(lang, 'Unregister', '取消注册')}
                        </button>
                    ) : null}
                    {status.verify_required ? (
                        <button
                            type="button"
                            className="utilities-btn utilities-btn--primary"
                            data-testid="desktop-env-verify-submit"
                            disabled={busy}
                            onClick={() => { void verify(); }}
                        >
                            {tailText(lang, 'Finish registration', '完成注册')}
                        </button>
                    ) : null}
                </div>
            </section>
            <section className="utilities-deploy-card utilities-devenv-card" data-testid="desktop-env-status">
                <div className="utilities-devenv-card__head">
                    <div className="utilities-devenv-card__head-icon" aria-hidden="true">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                            <path d="M22 12h-4l-3 9L9 3l-3 9H2" />
                        </svg>
                    </div>
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Connection', '连接状态')}</h3>
                    <span className="utilities-status-chip utilities-devenv-chip" data-testid="desktop-env-connection" data-state={status.status || (status.online ? 'online' : 'offline')}>
                        <span className="utilities-status-chip__dot" aria-hidden />
                        {statusLabel(lang, status)}
                    </span>
                </div>
                <p className="utilities-page__subtitle" data-testid="desktop-env-occupancy">{modeText}</p>
                {hasSession ? (
                    <div className="utilities-devenv-rows">
                        {status.occupied ? (
                            <div className="utilities-devenv-row" data-testid="desktop-env-holder-row">
                                <span className="utilities-devenv-row__label">{tailText(lang, 'Held by', '占用者')}</span>
                                <span className="utilities-devenv-row__value utilities-devenv-row__value--status">
                                    <span>
                                        {status.holder || '—'}
                                        {status.holder_hub ? ` (${status.holder_hub})` : ''}
                                    </span>
                                    {hasForceReleaseBinding ? (
                                        <button
                                            type="button"
                                            className="utilities-btn utilities-btn--ghost"
                                            data-testid="desktop-env-force-release"
                                            disabled={busy}
                                            onClick={() => { void forceRelease(); }}
                                        >
                                            {tailText(lang, 'Force release', '强制释放')}
                                        </button>
                                    ) : null}
                                </span>
                            </div>
                        ) : null}
                        {status.queue ? (
                            <div className="utilities-devenv-row">
                                <span className="utilities-devenv-row__label">{tailText(lang, 'Waiting', '排队')}</span>
                                <span className="utilities-devenv-row__value">{status.queue}</span>
                            </div>
                        ) : null}
                        <div className="utilities-devenv-row" data-testid="desktop-env-session">
                            <span className="utilities-devenv-row__label">{tailText(lang, 'Session', '会话')}</span>
                            <span className="utilities-devenv-row__value">{sessionText}</span>
                        </div>
                    </div>
                ) : null}
                {status.gap ? (
                    <div className="utilities-devenv-rows">
                        <div className="utilities-devenv-row" data-testid="desktop-env-gap">
                            <span className="utilities-devenv-row__label">{tailText(lang, 'Note', '说明')}</span>
                            <span className="utilities-devenv-row__value">{desktopEnvGapText(lang, status.gap)}</span>
                        </div>
                    </div>
                ) : null}
                {status.devices && status.devices.length ? (
                    <div className="utilities-devenv-rows" data-testid="desktop-env-devices">
                        {status.devices.map((dev) => {
                            const rowKey = `${dev.hub_url || ''}|${dev.device || ''}|${dev.node_id || ''}`;
                            const meta = [dev.hub_url, dev.account].filter(Boolean).join(' · ');
                            return (
                                <div className="utilities-devenv-row" key={rowKey}>
                                    <span className="utilities-devenv-row__label">{deviceKindLabel(lang, dev.device || '', status.os)}</span>
                                    <span className="utilities-devenv-row__value utilities-devenv-row__value--status" data-testid={`desktop-env-device-${dev.device || 'device'}`}>
                                        <span>
                                            {dev.name || dev.node_id || '—'}
                                            {meta ? ` (${meta})` : ''}
                                        </span>
                                        <span className="utilities-devenv-online" data-online={dev.online ? '1' : '0'}>
                                            {deviceOnlineLabel(lang, Boolean(dev.online))}
                                        </span>
                                        {hasRemoveHubBinding && dev.hub_url ? (
                                            <button
                                                type="button"
                                                className="utilities-btn utilities-btn--ghost"
                                                data-testid="desktop-env-remove-hub"
                                                disabled={busy}
                                                onClick={() => { void removeHub(dev.hub_url || '', dev.device || DESKTOP_ENV_MACOS); }}
                                            >
                                                {tailText(lang, 'Remove', '移除')}
                                            </button>
                                        ) : null}
                                    </span>
                                </div>
                            );
                        })}
                    </div>
                ) : null}
                {simulatorStatusVisible(status) ? (
                    <div className="utilities-devenv-rows">
                        <div className="utilities-devenv-row" data-testid="desktop-env-simulator">
                            <span className="utilities-devenv-row__label">{tailText(lang, 'iOS Simulator', 'iOS 模拟器')}</span>
                            <span className="utilities-devenv-row__value">{simulatorLine(lang, status)}</span>
                        </div>
                    </div>
                ) : null}
            </section>
        </div>
    );
}

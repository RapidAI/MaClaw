import { useCallback, useEffect, useState } from 'react';
import { tailText } from '../../i18n/mnTail';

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
};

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
        default:
            return raw;
    }
}

/* The backend reports enroll/service failures as fixed English sentences
 * (corelib/desktopenv/enroll.go, desktop_env_runtime.go). Translate the known
 * ones for the panel; unknown text passes through untouched. */
function desktopEnvErrorText(lang: string, raw: string): string {
    switch ((raw || '').trim()) {
        case '':
            return '';
        case 'desktop environment is unavailable':
            return tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。');
        case 'enrollment code is required':
            return tailText(lang, 'The enrollment code is required.', '请输入注册码。');
        case 'enrollment code is invalid':
            return tailText(lang, 'The enrollment code is invalid.', '注册码无效。');
        case 'enrollment code has expired':
            return tailText(lang, 'The enrollment code has expired.', '注册码已过期。');
        case 'enrollment code has already been used':
            return tailText(lang, 'The enrollment code has already been used.', '注册码已被使用。');
        case 'enrollment code is bound to another account':
            return tailText(lang, 'The enrollment code is bound to another account.', '注册码绑定在其他帐号上。');
        default:
            return raw;
    }
}

type DesktopEnvApp = {
    GetDesktopEnvStatus?: () => Promise<DesktopEnvStatus>;
    SetDesktopEnvEnabled?: (enabled: boolean, hubURL: string, code: string) => Promise<DesktopEnvStatus>;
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
            return tailText(lang, 'Offline', '离线');
    }
}

export function DesktopEnvPanel({ lang, onBack }: { lang: string; onBack: () => void }) {
    const [status, setStatus] = useState<DesktopEnvStatus>({ status: 'offline', mode: 'queue' });
    const [hub, setHub] = useState('');
    const [code, setCode] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');

    const refresh = useCallback(async () => {
        const app = desktopEnvApp();
        if (!app?.GetDesktopEnvStatus) return;
        const next = await app.GetDesktopEnvStatus();
        setStatus(next || { status: 'offline' });
        setHub((current) => current || next?.hub_url || next?.default_hub || '');
    }, []);

    useEffect(() => {
        void refresh().catch((err) => setError(err instanceof Error ? err.message : String(err)));
    }, [refresh]);

    const toggle = async (enabled: boolean) => {
        const app = desktopEnvApp();
        if (!app?.SetDesktopEnvEnabled) {
            setError(tailText(lang, 'The desktop environment service is unavailable.', '桌面环境服务还不可用。'));
            return;
        }
        setBusy(true);
        setError('');
        try {
            const next = await app.SetDesktopEnvEnabled(enabled, hub.trim(), enabled ? code.trim() : '');
            setStatus(next || { status: enabled ? 'online' : 'offline' });
            if (!enabled) setCode('');
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
            await refresh().catch(() => undefined);
        } finally {
            setBusy(false);
        }
    };

    const enabled = Boolean(status.enabled);
    const modeText = status.mode === 'parallel'
        ? tailText(lang, 'Same account can run in parallel on different system users. One interactive session is never shared.', '同帐号可在不同系统用户上并行。同一交互会话不会被两个 Bot 同时占用。')
        : tailText(lang, 'Same account queues on this machine. Windows Home and a single foreground session only queue.', '同帐号在这台机器上排队。Windows 家庭版和只有一个前台会话时只排队。');

    /* One failed toggle produces BOTH the thrown error (local state) and the
     * refreshed status.error with the same sentence — de-duplicate into a
     * single alert banner instead of stacking two identical bars. */
    const alerts = Array.from(new Set(
        [error, status.error || '']
            .map((raw) => desktopEnvErrorText(lang, raw).trim())
            .filter(Boolean),
    ));

    const hasSession = Boolean(status.occupied || status.queue || status.attach_mode);
    const sessionText = [
        status.session_user ? `${tailText(lang, 'System user', '系统用户')} ${status.session_user}` : '',
        status.session_id ? `${tailText(lang, 'Session', '会话')} ${status.session_id}` : '',
        status.attach_mode || '',
        status.queue_reason || '',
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
            <section className="utilities-deploy-card utilities-devenv-card">
                <div className="utilities-devenv-card__head">
                    <div className="utilities-deploy-card__head-icon" aria-hidden="true">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                            <path d="M18.4 2.6a2.1 2.1 0 0 1 3 3L8 19l-4 1 1-4Z" />
                        </svg>
                    </div>
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Enable desktop environment', '启用桌面环境服务')}</h3>
                    <button
                        type="button"
                        role="switch"
                        className={`utilities-devenv-switch${enabled ? ' is-on' : ''}`}
                        aria-checked={enabled}
                        data-testid="desktop-env-enabled"
                        disabled={busy}
                        onClick={() => { void toggle(!enabled); }}
                    >
                        <span className="utilities-devenv-switch__track" aria-hidden="true">
                            <span className="utilities-devenv-switch__knob" />
                        </span>
                        <span className="utilities-devenv-switch__label">{enabled ? tailText(lang, 'On', '已开启') : tailText(lang, 'Off', '已关闭')}</span>
                    </button>
                </div>
                <p className="utilities-page__subtitle">{tailText(lang, 'Turning it off unregisters this computer and releases the session.', '关闭后取消注册并释放占用。')}</p>
                <div className="utilities-devenv-grid">
                    <label className="utilities-field utilities-devenv-field">
                        <span>{tailText(lang, 'Hub address', 'Hub 地址')}</span>
                        <input
                            className="utilities-input"
                            data-testid="desktop-env-hub"
                            value={hub}
                            placeholder={status.default_hub || 'https://hub.example.com'}
                            onChange={(event) => setHub(event.target.value)}
                        />
                    </label>
                    {!enabled ? (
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
                                onKeyDown={(event) => {
                                    if (event.key === 'Enter' && !busy) {
                                        event.preventDefault();
                                        void toggle(true);
                                    }
                                }}
                            />
                        </label>
                    ) : null}
                </div>
                {!enabled ? (
                    <div className="utilities-devenv-note" data-testid="desktop-env-code-hint">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <circle cx="12" cy="12" r="10" />
                            <path d="M12 16v-4M12 8h.01" />
                        </svg>
                        <p>
                            {tailText(
                                lang,
                                'Same one-time code as a private bot install: bound to this account, valid for 3 hours, spent on the first attempt.',
                                '与私有 Bot 安装相同：绑定本帐号、3 小时有效、第一次使用即作废。',
                            )}
                        </p>
                    </div>
                ) : null}
            </section>
            <section className="utilities-deploy-card utilities-devenv-card" data-testid="desktop-env-status">
                <div className="utilities-devenv-card__head">
                    <div className="utilities-deploy-card__head-icon" aria-hidden="true">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round">
                            <path d="M22 12h-4l-3 9L9 3l-3 9H2" />
                        </svg>
                    </div>
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Connection', '连接状态')}</h3>
                    <span className="utilities-status-chip utilities-devenv-chip" data-state={status.status || 'offline'}>
                        <span className="utilities-status-chip__dot" aria-hidden />
                        {statusLabel(lang, status)}
                    </span>
                </div>
                <p className="utilities-page__subtitle" data-testid="desktop-env-occupancy">{modeText}</p>
                {hasSession ? (
                    <div className="utilities-devenv-rows">
                        {status.occupied ? (
                            <div className="utilities-devenv-row">
                                <span className="utilities-devenv-row__label">{tailText(lang, 'Held by', '占用者')}</span>
                                <span className="utilities-devenv-row__value">{status.holder || '—'}</span>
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
                <div className="utilities-devenv-rows">
                    <div className="utilities-devenv-row" data-testid="desktop-env-simulator">
                        <span className="utilities-devenv-row__label">{tailText(lang, 'iOS Simulator', 'iOS 模拟器')}</span>
                        <span className="utilities-devenv-row__value">{simulatorLine(lang, status)}</span>
                    </div>
                </div>
            </section>
        </div>
    );
}

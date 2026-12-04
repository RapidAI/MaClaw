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
    return simulatorReasonText(lang, status.simulator_reason);
}

function simulatorReasonText(lang: string, reason: string | undefined): string {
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
            setError(tailText(lang, 'Desktop environment is unavailable', '桌面环境服务还不可用'));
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

    return (
        <div className="utilities-page utilities-deploy" data-testid="desktop-env-panel" data-mode="tools">
            <div className="utilities-page__header utilities-deploy__header">
                <button type="button" className="utilities-deploy__back" onClick={onBack}>
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M14 6l-6 6 6 6" /></svg>
                    {tailText(lang, 'Back', '返回')}
                </button>
                <div className="utilities-deploy__hero">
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
            {error ? <p className="utilities-error" role="alert">{error}</p> : null}
            {status.error ? <p className="utilities-error" role="alert">{status.error}</p> : null}
            <section className="utilities-deploy-card">
                <div className="utilities-deploy-card__head">
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Enable desktop environment', '启用桌面环境服务')}</h3>
                    <button
                        type="button"
                        role="switch"
                        className="utilities-btn"
                        aria-checked={enabled}
                        data-testid="desktop-env-enabled"
                        disabled={busy}
                        onClick={() => { void toggle(!enabled); }}
                    >
                        {enabled ? tailText(lang, 'On', '已开启') : tailText(lang, 'Off', '已关闭')}
                    </button>
                </div>
                <p className="utilities-page__subtitle">
                    {tailText(lang, 'Turning it off unregisters this computer and releases the session.', '关闭后取消注册并释放占用。')}
                </p>
                <label className="utilities-field">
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
                    <label className="utilities-field">
                        <span>{tailText(lang, 'Enroll code', '注册码')}</span>
                        <input
                            className="utilities-input"
                            data-testid="desktop-env-code"
                            aria-label={tailText(lang, 'Enroll code', '注册码')}
                            value={code}
                            autoComplete="off"
                            spellCheck={false}
                            placeholder="AABBCCDDEEFF0011"
                            onChange={(event) => setCode(event.target.value)}
                        />
                    </label>
                ) : null}
                <p className="utilities-page__subtitle" data-testid="desktop-env-code-hint">
                    {tailText(
                        lang,
                        'Same one-time code as a private bot install: bound to this account, valid for 3 hours, spent on the first attempt.',
                        '与私有 Bot 安装相同：绑定本帐号、3 小时有效、第一次使用即作废。',
                    )}
                </p>
            </section>
            <section className="utilities-deploy-card" data-testid="desktop-env-status">
                <div className="utilities-deploy-card__head">
                    <h3 className="utilities-deploy-card__title">{tailText(lang, 'Connection', '连接状态')}</h3>
                    <span className="utilities-status-chip" data-state={status.status || 'offline'}>
                        <span className="utilities-status-chip__dot" aria-hidden />
                        {statusLabel(lang, status)}
                    </span>
                </div>
                <p className="utilities-page__subtitle" data-testid="desktop-env-occupancy">
                    {modeText}
                    {status.occupied ? ` ${tailText(lang, 'Held by', '占用者')} ${status.holder || '—'}` : ''}
                    {status.queue ? ` ${tailText(lang, 'Waiting', '排队')} ${status.queue}` : ''}
                </p>
                {status.occupied || status.queue || status.attach_mode ? (
                    <p className="utilities-page__subtitle" data-testid="desktop-env-session">
                        {status.session_user ? `${tailText(lang, 'System user', '系统用户')} ${status.session_user}` : ''}
                        {status.session_id ? ` ${tailText(lang, 'Session', '会话')} ${status.session_id}` : ''}
                        {status.attach_mode ? ` ${status.attach_mode}` : ''}
                        {status.queue_reason ? ` ${status.queue_reason}` : ''}
                    </p>
                ) : null}
                {status.gap ? <p className="utilities-page__subtitle" data-testid="desktop-env-gap">{status.gap}</p> : null}
                <p className="utilities-page__subtitle" data-testid="desktop-env-simulator">
{simulatorLine(lang, status)}
                </p>
            </section>
        </div>
    );
}

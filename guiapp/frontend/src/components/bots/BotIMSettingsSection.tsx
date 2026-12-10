import { useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { QRCodeSVG } from 'qrcode.react';
import { localizeText } from '../../i18n';
import { BotIMSettings, DisconnectSlack, LoadConfig, PollBotIMQQBotQRLogin, PollBotIMWeixinQRLogin, SetBotIMSettings, StartBotIMQQBotQRLogin, StartBotIMWeixinQRLogin, StartSlackLogin } from '../../../wailsjs/go/main/App';

type View = {
    config?: Record<string, any>;
    configured?: Record<string, boolean>;
    status?: Record<string, any>;
    warning?: string;
};

type Platform = 'telegram' | 'qq' | 'lansenger' | 'weixin' | 'slack';

const platformOrder: Platform[] = ['telegram', 'qq', 'lansenger', 'weixin', 'slack'];

const platformKeys: Record<Platform, string[]> = {
    telegram: ['telegram_bot_enabled', 'telegram_bot_token', 'telegram_owner_chat_id'],
    qq: ['qqbot_enabled', 'qqbot_app_id', 'qqbot_app_secret', 'qqbot_owner_openid'],
    lansenger: ['lansenger_enabled', 'lansenger_app_id', 'lansenger_app_secret', 'lansenger_gateway_url', 'lansenger_wss_url'],
    weixin: ['weixin_enabled', 'weixin_token', 'weixin_account_id', 'weixin_base_url', 'weixin_cdn_url'],
    slack: ['slack_enabled', 'slack_bot_token', 'slack_team_id', 'slack_team_name', 'slack_bot_user_id'],
};

const platformClearKeys: Record<Platform, string[]> = {
    telegram: ['telegram_bot_token', 'telegram_owner_chat_id'],
    qq: ['qqbot_app_id', 'qqbot_app_secret', 'qqbot_owner_openid'],
    lansenger: ['lansenger_app_id', 'lansenger_app_secret'],
    weixin: ['weixin_token', 'weixin_account_id'],
    slack: ['slack_bot_token', 'slack_team_id', 'slack_team_name', 'slack_bot_user_id'],
};

const platformEnabledKey: Record<Platform, string> = {
    telegram: 'telegram_bot_enabled',
    qq: 'qqbot_enabled',
    lansenger: 'lansenger_enabled',
    weixin: 'weixin_enabled',
    slack: 'slack_enabled',
};

function text(lang: string, en: string, zh: string, hant?: string) {
    return localizeText(lang, en, zh, hant);
}

function boolValue(value: any) {
    return value === true || value === 'true';
}

// statusText reads one channel's runtime state out of the cloud view.
//
// MaClawSrv reports the WeChat runtime under "runtime" and every other
// channel under "status". Looking at "status" only made a bound and
// running WeChat channel read as "Not connected": the credential was
// saved and the gateway was up, but the key the panel asked for was
// not the key the cloud sends.
function statusText(raw: any, configured = false): string {
    if (!raw) {
        // A saved credential with no runtime state at all means the cloud
        // did not answer for this channel. That is not "not connected" —
        // it sends the user hunting for a fault in a working channel.
        return configured ? 'unknown' : 'disconnected';
    }
    if (typeof raw === 'string') return raw;
    if (typeof raw.status === 'string' && raw.status) return raw.status;
    if (typeof raw.state === 'string' && raw.state) return raw.state;
    if (typeof raw.runtime === 'string' && raw.runtime) return raw.runtime;
    if (raw.connected === true) return 'connected';
    if (raw.enabled === false) return 'disabled';
    return 'disconnected';
}

function statusLabel(lang: string, status: string) {
    const s = status.toLowerCase();
    if (s === 'connected' || s === 'running' || s === 'online') return text(lang, 'Connected', '已连接', '已連接');
    if (s.includes('starting') || s.includes('connecting')) return text(lang, 'Connecting', '连接中', '連接中');
    // A WeChat session that expired is a fault to fix, not a channel that
    // simply never came up.
    if (s.includes('error') || s.includes('fail') || s.includes('expired')) return text(lang, 'Error', '异常', '異常');
    if (s.includes('disable')) return text(lang, 'Disabled', '未启用', '未啟用');
    if (s === 'unknown') return text(lang, 'Status unknown', '状态未知', '狀態未知');
    return text(lang, 'Not connected', '未连接', '未連接');
}

function errorText(error: unknown) {
    return error instanceof Error ? error.message : String(error);
}

// qrWatchCeilingMs bounds how long one QR code is watched. The cloud code
// itself expires after a few minutes, so a code watched for longer than that
// can never bind: the panel would keep asking for a result that cannot come.
let qrWatchCeilingMs = 10 * 60 * 1000;

// setBotIMQRWatchCeilingForTest shortens the watch window so a test does not
// have to wait ten minutes for it.
export function setBotIMQRWatchCeilingForTest(ms: number) {
    qrWatchCeilingMs = ms > 0 ? ms : 10 * 60 * 1000;
}

export function BotIMSettingsSection({ lang, active }: { lang: string; active: boolean }) {
    const L = (en: string, zh: string, hant?: string) => text(lang, en, zh, hant);
    const [platform, setPlatform] = useState<Platform>('telegram');
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [notice, setNotice] = useState('');
    const [noticeTone, setNoticeTone] = useState<'error' | 'ok'>('error');
    const [unbindArmed, setUnbindArmed] = useState(false);
    const [view, setView] = useState<View | null>(null);
    const [draft, setDraft] = useState<Record<string, any>>({});
    const [qrToken, setQrToken] = useState('');
    const [qrPlatform, setQrPlatform] = useState<'qq' | 'weixin' | ''>('');
    const [qrValue, setQrValue] = useState('');
    const [qrMessage, setQrMessage] = useState('');
    const [qrDetail, setQrDetail] = useState('');
    const [qrStarting, setQrStarting] = useState(false);
    const qrRun = useRef(0);
    const qrStartedAt = useRef(0);
    const pillsRef = useRef<HTMLDivElement | null>(null);

    const applyView = (next: View | null) => {
        setView(next);
        const cfg = { ...(next?.config || {}) };
        // Secret values are never returned by Hub. Empty password boxes mean
        // “keep the credential already saved in the cloud”.
        cfg.telegram_bot_token = '';
        cfg.qqbot_app_secret = '';
        cfg.lansenger_app_secret = '';
        cfg.weixin_token = '';
        cfg.slack_bot_token = '';
        setDraft(cfg);
    };

    const load = async () => {
        setNotice('');
        try {
            const next = await BotIMSettings() as View;
            applyView(next);
        } catch (error) {
            setNoticeTone('error');
            setNotice(errorText(error));
        } finally {
            setLoading(false);
        }
    };

    useEffect(() => {
        if (!active) return;
        setLoading(true);
        void load();
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [active]);

    useEffect(() => {
        if (!qrToken) return;
        const run = ++qrRun.current;
        let stopped = false;
        const poll = async () => {
            while (!stopped && qrRun.current === run) {
                // The cloud code expires after a few minutes. A code watched
                // for longer than that can never bind, so the panel lets it go
                // instead of asking for a result that cannot come.
                if (qrStartedAt.current > 0 && Date.now() - qrStartedAt.current > qrWatchCeilingMs) {
                    setQrToken('');
                    setQrValue('');
                    setQrDetail('');
                    setQrMessage(L('The QR code expired before it could be bound. Start again.', '二维码已过期，请重新生成。', '二維碼已過期，請重新產生。'));
                    return;
                }
                try {
                    const res = await (qrPlatform === 'qq' ? PollBotIMQQBotQRLogin(qrToken) : PollBotIMWeixinQRLogin(qrToken)) as Record<string, any>;
                    if (stopped || qrRun.current !== run) return;
                    const status = String(res?.status || '');
                    const message = String(res?.message || res?.error || '');
                    // The cloud service could not be reached. The QR code is
                    // still good and the phone is still holding it, so keep
                    // watching instead of dropping the scan.
                    if (status === 'unreachable') {
                        setQrMessage(L('Cloud service unreachable, still waiting for the scan…', '云端暂时连不上，仍在等待扫码…', '雲端暫時連不上，仍在等待掃碼…'));
                        // Hub's own words say why it could not answer.
                        setQrDetail(message);
                        await new Promise(resolve => setTimeout(resolve, 2000));
                        continue;
                    }
                    setQrDetail('');
                    // An empty answer must not wipe the hint on screen: the
                    // cloud service says nothing while it waits for the phone.
                    if (message) setQrMessage(message);
                    if (status === 'wait' || status === 'scanned' || status === 'scaned' || status === 'pending') {
                        // The srv endpoint long-polls once, but retryable network
                        // errors return immediately; never turn that into a hot loop.
                        await new Promise(resolve => setTimeout(resolve, 1500));
                        continue;
                    }
                    if (status === 'confirmed' || status === 'success' || res?.account_id) {
                        setQrToken('');
                        setQrValue('');
                        setQrMessage(qrPlatform === 'qq' ? L('QQ Bot bound.', 'QQ 机器人已绑定。', 'QQ 機器人已綁定。') : L('WeChat bound.', '微信已绑定。', '微信已綁定。'));
                        void load();
                        return;
                    }
                    if (status === 'expired') {
                        setQrToken('');
                        setQrValue('');
                        setQrMessage(L('QR code expired. Start again.', '二维码已过期，请重新生成。', '二維碼已過期，請重新產生。'));
                        return;
                    }
                    if (status === 'error') {
                        // The cloud service gave up on this code for good.
                        setQrToken('');
                        setQrValue('');
                        setQrMessage(message || L('The cloud service rejected this QR code.', '云服务拒绝了这个二维码。', '雲服務拒絕了這個二維碼。'));
                        return;
                    }
                    // A status nobody knows yet is not a decision about the
                    // code. Stopping here is what a lost scan looks like from
                    // the user's side, so the panel keeps watching instead of
                    // going quiet.
                    setQrMessage(message || L('Still waiting for the scan…', '仍在等待扫码…', '仍在等待掃碼…'));
                    await new Promise(resolve => setTimeout(resolve, 1500));
                    continue;
                } catch (error) {
                    if (stopped) return;
                    // The poll itself failed. The code on screen may already
                    // have been scanned, so report the failure and release the
                    // button rather than stranding a code nobody is watching.
                    setQrMessage(errorText(error));
                    setQrDetail('');
                    setQrToken('');
                    setQrValue('');
                    return;
                }
            }
        };
        void poll();
        return () => {
            stopped = true;
            qrRun.current += 1;
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [qrToken, qrPlatform]);

    const configured = view?.configured || {};
    const status = view?.status || {};
    const platformNames: Record<Platform, string> = {
        telegram: 'Telegram',
        qq: 'QQ Bot',
        lansenger: 'Lansenger',
        weixin: L('WeChat', '微信', '微信'),
        slack: 'Slack',
    };

    // Switching platform disarms a pending unbind — the confirm row belongs to
    // the channel it was armed on.
    const pickPlatform = (next: Platform) => {
        setPlatform(next);
        setUnbindArmed(false);
    };

    // ARIA tabs pattern for the platform pills: one Tab stop, arrows flip the
    // channel and move focus (same contract as the capability dialog's rail).
    const onPillsKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
        if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight' && event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
        event.preventDefault();
        const index = platformOrder.indexOf(platform);
        const step = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : -1;
        const next = platformOrder[(index + step + platformOrder.length) % platformOrder.length];
        if (next === platform) return;
        pickPlatform(next);
        pillsRef.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[platformOrder.indexOf(next)]?.focus();
    };
    const statusEntry = status[platform];
    const rawStatus = statusText(statusEntry, Boolean(configured[platform]));
    // The cloud sends the reason a runtime is not up. Putting it on screen
    // turns a bare badge into something the user can act on.
    const statusDetail = statusEntry && typeof statusEntry === 'object'
        ? String(statusEntry.last_error || '').trim()
        : '';
    const field = (key: string) => draft[key] ?? '';
    const setField = (key: string, value: any) => {
        setDraft(prev => ({ ...prev, [key]: value }));
        setNotice('');
    };

    const save = async () => {
        setSaving(true);
        setNotice('');
        setUnbindArmed(false);
        try {
            const patch: Record<string, any> = {};
            for (const key of platformKeys[platform]) {
                // WeChat token is written only by the QR flow. The Slack bot
                // token is written only by the browser login below: the draft
                // always blanks it, and a blank secret would keep the old one
                // without being the place a new token is introduced.
                if (key === 'weixin_token' || key === 'slack_bot_token') continue;
                patch[key] = draft[key];
            }
            const next = await SetBotIMSettings(patch) as View;
            applyView(next);
            setNoticeTone('ok');
            setNotice(L('IM binding saved.', 'IM 绑定已保存。', 'IM 綁定已儲存。'));
        } catch (error) {
            setNoticeTone('error');
            setNotice(errorText(error));
        } finally {
            setSaving(false);
        }
    };

    const clearBinding = async () => {
        if (!configured[platform]) return;
        setSaving(true);
        setNotice('');
        try {
            const patch: Record<string, any> = { [enabledKey]: false };
            for (const key of platformClearKeys[platform]) patch[key] = null;
            const next = await SetBotIMSettings(patch) as View;
            applyView(next);
            setNoticeTone('ok');
            setNotice(L('IM channel unbound.', 'IM 通道已解绑。', 'IM 通道已解綁。'));
        } catch (error) {
            setNoticeTone('error');
            setNotice(errorText(error));
        } finally {
            setUnbindArmed(false);
            setSaving(false);
        }
    };

    // Browser login runs on this computer. The cloud account cannot receive
    // the loopback OAuth callback, so the panel copies the session after
    // login and then drops the local gateway. Two sockets on one bot token
    // fight. A failed login writes nothing to the cloud. A failed cloud save
    // leaves this computer connected so the person can try again.
    const connectSlack = async () => {
        setSaving(true);
        setNotice('');
        setUnbindArmed(false);
        try {
            await StartSlackLogin();
            const local = await LoadConfig() as Record<string, any>;
            const token = String(local?.slack_bot_token || '').trim();
            if (!token) {
                throw new Error(L(
                    'Slack finished signing in, and this computer did not keep a bot token, so the cloud account was left unchanged.',
                    'Slack 登录完成，但这台电脑没有记下机器人令牌，云端账号没有写入。',
                    'Slack 登入完成，但這台電腦沒有記下機器人權杖，雲端帳號沒有寫入。',
                ));
            }
            const next = await SetBotIMSettings({
                slack_enabled: true,
                slack_bot_token: token,
                slack_team_id: String(local?.slack_team_id || ''),
                slack_team_name: String(local?.slack_team_name || ''),
                slack_bot_user_id: String(local?.slack_bot_user_id || ''),
            }) as View;
            applyView(next);
            try {
                await DisconnectSlack();
            } catch (error) {
                setNoticeTone('error');
                setNotice(L(
                    'Slack is saved on the cloud MBot account. This computer is still connected to the same token; disconnect it in the local IM settings.',
                    'Slack 已写入云端 MBot 账号。本机还连着同一个令牌，请在本机 IM 设置里断开。',
                    'Slack 已寫入雲端 MBot 帳號。本機還連著同一個權杖，請在本機 IM 設定裡中斷。',
                ) + ' ' + errorText(error));
                return;
            }
            setNoticeTone('ok');
            setNotice(L(
                'Slack workspace bound to the cloud MBot account.',
                'Slack 工作区已绑定到云端 MBot 账号。',
                'Slack 工作區已綁定到雲端 MBot 帳號。',
            ));
        } catch (error) {
            setNoticeTone('error');
            setNotice(errorText(error));
        } finally {
            setSaving(false);
        }
    };

    const startWeixinQR = async () => {
        setQrStarting(true);
        setQrMessage('');
        setQrDetail('');
        setQrToken('');
        setQrValue('');
        try {
            const res = await StartBotIMWeixinQRLogin() as Record<string, any>;
            const token = String(res?.qrcode_token || '');
            const value = String(res?.qrcode_url || '');
            if (!token || !value) throw new Error(L('The cloud service did not return a QR code.', '云服务没有返回二维码。', '雲服務沒有返回二維碼。'));
            setQrToken(token);
            qrStartedAt.current = Date.now();
            setQrPlatform('weixin');
            setQrValue(value);
            setQrMessage(L('Scan with WeChat on your phone.', '请用手机微信扫码。', '請用手機微信掃碼。'));
        } catch (error) {
            setQrMessage(errorText(error));
        } finally {
            setQrStarting(false);
        }
    };

    const startQQBotQR = async () => {
        setQrStarting(true);
        setQrMessage('');
        setQrDetail('');
        setQrToken('');
        setQrPlatform('');
        setQrValue('');
        try {
            const res = await StartBotIMQQBotQRLogin() as Record<string, any>;
            const token = String(res?.qrcode_token || '');
            const value = String(res?.qrcode_url || '');
            if (!token || !value) throw new Error(L('The cloud service did not return a QR code.', '云服务没有返回二维码。', '雲服務沒有返回二維碼。'));
            setQrToken(token);
            qrStartedAt.current = Date.now();
            setQrPlatform('qq');
            setQrValue(value);
            setQrMessage(L('Scan with QQ on your phone.', '请用手机 QQ 扫码。', '請用手機 QQ 掃碼。'));
        } catch (error) {
            setQrMessage(errorText(error));
        } finally {
            setQrStarting(false);
        }
    };

    const input = (key: string, label: string, opts: { password?: boolean; placeholder?: string; numeric?: boolean; readonly?: boolean } = {}) => (
        <label className="bot-im-field" key={key}>
            <span>{label}</span>
            <input
                type={opts.password ? 'password' : 'text'}
                inputMode={opts.numeric ? 'numeric' : undefined}
                value={String(field(key))}
                readOnly={opts.readonly}
                disabled={saving || loading || opts.readonly}
                placeholder={opts.placeholder}
                autoComplete="off"
                onChange={e => setField(key, e.target.value)}
            />
        </label>
    );

    const secretPlaceholder = configured[platform]
        ? L('Saved in the cloud; leave blank to keep it', '云端已保存；留空则保持不变', '雲端已儲存；留空則保持不變')
        : undefined;
    const enabledKey = platformEnabledKey[platform];
    const normalizedStatus = rawStatus.toLowerCase();
    const connected = normalizedStatus === 'connected' || normalizedStatus === 'running' || normalizedStatus === 'online';
    const statusNode = useMemo(() => (
        <span className={`bot-im-status bot-im-status--${connected ? 'ok' : 'idle'}`}>{statusLabel(lang, rawStatus)}</span>
    ), [connected, lang, rawStatus]);

    return (
        <section className="bot-im-settings" data-testid="bot-im-settings">
            <h4 className="bot-llm-dialog__section">{L('IM binding', 'IM 绑定', 'IM 綁定')}</h4>
            <p className="bot-llm-dialog__hint">
                {L(
                    'Bind a notification channel owned by the cloud MBot team. Once connected, bots can use im_message/send_file to notify you even when this GUI is closed.',
                    '为云端 MBot 团队绑定通知通道。连接后，即使本机 GUI 关闭，Bot 也可以通过 im_message/send_file 向你通知进展或发送文件。',
                    '為雲端 MBot 團隊綁定通知通道。連接後，即使本機 GUI 關閉，Bot 也可以透過 im_message/send_file 向你通知進展或發送檔案。')}
            </p>
            {loading ? <p className="bot-llm-dialog__subhint">{L('Loading…', '加载中…', '載入中…')}</p> : (
                <>
                    <div className="bot-im-tabs" role="tablist" aria-label={L('IM channels', 'IM 通道', 'IM 通道')} ref={pillsRef} onKeyDown={onPillsKeyDown}>
                        {platformOrder.map(item => (
                            <button key={item} type="button" role="tab" aria-selected={platform === item} tabIndex={platform === item ? 0 : -1} data-active={platform === item} className="bot-im-tab" onClick={() => pickPlatform(item)}>
                                {platformNames[item]}
                                {configured[item] ? <span className="bot-im-tab__dot" aria-label={L('credential saved', '凭据已保存', '憑據已儲存')} /> : null}
                            </button>
                        ))}
                    </div>

                    <div className="bot-setting-row bot-im-heading">
                        <div className="bot-setting-row__text">
                            <span className="bot-setting-row__title">{platformNames[platform]}</span>
                            <p className="bot-setting-row__hint">
                                {platform === 'weixin'
                                    ? L('Scan the QR code to bind the cloud bot’s WeChat channel.', '扫码绑定云端 Bot 的微信通道。', '掃碼綁定雲端 Bot 的微信通道。')
                                    : platform === 'slack'
                                        ? L('Sign in with Slack in the browser. The workspace is stored on the cloud MBot account, and this computer disconnects afterwards so the cloud bot answers with that token.', '在浏览器里登录 Slack。工作区记在云端 MBot 账号上，登录完成后本机会断开，云端 Bot 用这个令牌回话。', '在瀏覽器裡登入 Slack。工作區記在雲端 MBot 帳號上，登入完成後本機會中斷，雲端 Bot 用這個權杖回話。')
                                        : L('These credentials are saved in the cloud MBot account, separate from this computer’s local IM settings.', '这些凭据保存在云端 MBot 账号中，和本机 IM 设置相互独立。', '這些憑據儲存在雲端 MBot 帳號中，和本機 IM 設定相互獨立。')}
                            </p>
                            {statusDetail ? <p className="bot-llm-dialog__subhint" data-testid="bot-im-status-detail">{statusDetail}</p> : null}
                        </div>
                        {statusNode}
                    </div>

                    <div className="bot-im-form">
                        <label className="im-settings-toggle bot-im-enable">
                            <input type="checkbox" checked={boolValue(field(enabledKey))} disabled={saving} onChange={e => setField(enabledKey, e.target.checked)} />
                            <span>{L('Enable this channel', '启用此通道', '啟用此通道')}</span>
                        </label>

                        {platform === 'telegram' ? (
                            <>
                                {input('telegram_bot_token', 'Bot Token', { password: true, placeholder: secretPlaceholder || '123456:ABC-DEF…' })}
                                {input('telegram_owner_chat_id', L('Owner Chat ID', '机主 Chat ID', '機主 Chat ID'), { numeric: true, placeholder: L('Your Telegram chat id', '你的 Telegram Chat ID', '你的 Telegram Chat ID') })}
                            </>
                        ) : null}

                        {platform === 'qq' ? (
                            <>
                                <div className="bot-im-weixin-actions">
                                    <button type="button" className="btn-secondary" disabled={saving || qrStarting || qrToken !== ''} onClick={() => { void startQQBotQR(); }}>
                                        {qrStarting ? L('Generating…', '生成中…', '產生中…') : L('Bind by QR code', '扫码绑定', '掃碼綁定')}
                                    </button>
                                    {qrPlatform === 'qq' && qrToken !== '' ? (
                                        <button type="button" className="btn-secondary" disabled={saving || qrStarting} data-testid="bot-im-qq-new-qr" onClick={() => { void startQQBotQR(); }}>
                                            {L('New QR code', '重新生成二维码', '重新產生二維碼')}
                                        </button>
                                    ) : null}
                                    {configured.qq ? <span className="bot-llm-dialog__subhint">{L('QQ Bot credential saved in the cloud.', '云端已保存 QQ 机器人凭据。', '雲端已儲存 QQ 機器人憑據。')}</span> : null}
                                </div>
                                {qrPlatform === 'qq' && qrValue ? <div className="bot-im-qr" data-testid="bot-im-qq-qr"><QRCodeSVG value={qrValue} size={168} includeMargin /></div> : null}
                                {input('qqbot_app_id', 'AppID', { placeholder: L('QQ bot AppID', 'QQ 机器人 AppID', 'QQ 機器人 AppID') })}
                                {input('qqbot_app_secret', 'AppSecret', { password: true, placeholder: secretPlaceholder })}
                                {input('qqbot_owner_openid', L('Owner OpenID', '机主 OpenID', '機主 OpenID'), { placeholder: L('OpenID used for proactive notifications', '用于主动通知的 OpenID', '用於主動通知的 OpenID') })}
                            </>
                        ) : null}

                        {platform === 'lansenger' ? (
                            <>
                                {input('lansenger_app_id', 'AppID')}
                                {input('lansenger_app_secret', 'AppSecret', { password: true, placeholder: secretPlaceholder })}
                                {input('lansenger_gateway_url', L('API gateway URL', 'API 网关地址', 'API 閘道地址'), { placeholder: 'https://…' })}
                                {input('lansenger_wss_url', L('WebSocket gateway URL', 'WebSocket 网关地址', 'WebSocket 閘道地址'), { placeholder: 'wss://…' })}
                            </>
                        ) : null}

                        {platform === 'weixin' ? (
                            <>
                                {input('weixin_account_id', L('Bound account', '已绑定账号', '已綁定帳號'), { readonly: true, placeholder: L('Not bound yet', '尚未绑定', '尚未綁定') })}
                                <div className="bot-im-weixin-actions">
                                    <button type="button" className="btn-secondary" disabled={saving || qrStarting || qrToken !== ''} onClick={() => { void startWeixinQR(); }}>
                                        {qrStarting ? L('Generating…', '生成中…', '產生中…') : L('Bind by QR code', '扫码绑定', '掃碼綁定')}
                                    </button>
                                    {qrPlatform === 'weixin' && qrToken !== '' ? (
                                        // The code on screen may never bind: the
                                        // service behind it can be gone for good.
                                        // The person must be able to start over
                                        // without closing the panel.
                                        <button type="button" className="btn-secondary" disabled={saving || qrStarting} data-testid="bot-im-weixin-new-qr" onClick={() => { void startWeixinQR(); }}>
                                            {L('New QR code', '重新生成二维码', '重新產生二維碼')}
                                        </button>
                                    ) : null}
                                    {configured.weixin ? <span className="bot-llm-dialog__subhint">{L('WeChat credential saved in the cloud.', '云端已保存微信凭据。', '雲端已儲存微信憑據。')}</span> : null}
                                </div>
                                {qrPlatform === 'weixin' && qrValue ? <div className="bot-im-qr" data-testid="bot-im-weixin-qr"><QRCodeSVG value={qrValue} size={168} includeMargin /></div> : null}
                                {qrPlatform !== 'qq' && qrMessage ? <p className="bot-llm-dialog__subhint">{qrMessage}</p> : null}
                                {qrPlatform !== 'qq' && qrDetail ? <p className="bot-llm-dialog__subhint" data-testid="bot-im-weixin-qr-detail">{qrDetail}</p> : null}
                            </>
                        ) : null}

                        {platform === 'slack' ? (
                            <>
                                <div className="bot-im-weixin-actions">
                                    <button type="button" className="btn-secondary" disabled={saving || loading} data-testid="bot-im-slack-login" onClick={() => { void connectSlack(); }}>
                                        {saving ? L('Waiting for Slack…', '正在等待 Slack…', '正在等待 Slack…') : L('Sign in and connect', '登录并连接', '登入並連線')}
                                    </button>
                                </div>
                                {String(field('slack_team_name') || '') ? (
                                    <p className="bot-llm-dialog__subhint" data-testid="bot-im-slack-workspace">
                                        {L('Workspace', '工作区', '工作區')}: {String(field('slack_team_name'))}
                                    </p>
                                ) : configured.slack ? (
                                    <span className="bot-llm-dialog__subhint">{L('Slack credential saved in the cloud.', '云端已保存 Slack 凭据。', '雲端已儲存 Slack 憑據。')}</span>
                                ) : null}
                            </>
                        ) : null}
                        {qrPlatform === 'qq' && qrMessage ? <p className="bot-llm-dialog__subhint bot-im-qr-message">{qrMessage}</p> : null}
                        {qrPlatform === 'qq' && qrDetail ? <p className="bot-llm-dialog__subhint bot-im-qr-message" data-testid="bot-im-qq-qr-detail">{qrDetail}</p> : null}
                    </div>

                    <div className="bot-im-actions">
                        <button type="button" className="btn-primary" disabled={saving} data-testid="bot-im-save" onClick={() => { void save(); }}>
                            {saving ? L('Saving…', '保存中…', '儲存中…') : L('Save IM binding', '保存 IM 绑定', '儲存 IM 綁定')}
                        </button>
                        {configured[platform] && !unbindArmed ? (
                            // Two-step unbind: the first click only arms the row, so a
                            // stray click cannot wipe the cloud credential.
                            <button type="button" className="btn-secondary" disabled={saving || qrStarting} data-testid="bot-im-unbind" onClick={() => setUnbindArmed(true)}>
                                {L('Unbind', '解绑', '解綁')}
                            </button>
                        ) : null}
                        {configured[platform] && unbindArmed ? (
                            <>
                                <button type="button" className="btn-danger" disabled={saving} data-testid="bot-im-unbind-confirm" onClick={() => { void clearBinding(); }}>
                                    {L('Confirm unbind', '确认解绑', '確認解綁')}
                                </button>
                                <button type="button" className="btn-secondary" disabled={saving} data-testid="bot-im-unbind-cancel" onClick={() => setUnbindArmed(false)}>
                                    {L('Cancel', '取消', '取消')}
                                </button>
                            </>
                        ) : null}
                        <button type="button" className="btn-secondary" disabled={saving} onClick={() => { setLoading(true); void load(); }}>
                            {L('Refresh status', '刷新状态', '重新整理狀態')}
                        </button>
                    </div>
                    {view?.warning ? <p className="bot-llm-dialog__subhint">{view.warning}</p> : null}
                    {notice ? <p className={noticeTone === 'ok' ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'} data-testid="bot-im-notice" role="status">{notice}</p> : null}
                </>
            )}
        </section>
    );
}

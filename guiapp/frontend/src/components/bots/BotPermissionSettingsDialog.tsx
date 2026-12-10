import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import { BotForgePermissionList, BotMailboxPermissionList, GetBotControlMode, GetBotUploadLimit, SetBotControlMode, SetBotForgePermission, SetBotMailboxPermission, SetBotUploadLimit } from '../../../wailsjs/go/main/App';
import { MATERIAL_SETTING_MAX_MB, MATERIAL_MIN_MB } from './desktopBotMaterials';
import { openSettingsTab } from '../../utils/settingsNavigation';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        title: L('Permissions', '权限', '權限'),
        hint: L(
            'One switch for the whole MBot team. It decides whether work one bot hands another still waits for your explicit approval.',
            '这是整个 MBot 团队共用的一个开关，决定 bot 之间派活时要不要等你明确同意。',
            '這是整個 MBot 團隊共用的一個開關，決定 bot 之間派活時要不要等你明確同意。'),
        full: L('Full control', '完全控制', '完全控制'),
        fullHint: L(
            'Delegated work runs right away inside the bots’ own cloud desktops, payment-class orders included. Nothing asks first.',
            '委派直接在 bot 自己的云端电脑/手机里执行，付款类也不再拦，什么都不用你点。',
            '委派直接在 bot 自己的雲端電腦/手機裡執行，付款類也不再攔，什麼都不用你點。'),
        ask: L('Ask first', '询问', '詢問'),
        askHint: L(
            'Payment or data-deletion delegates wait in the conversation; you tap 允许 or 拒绝 before they run. Installing apps inside a bot’s own desktop never asks.',
            '付款、删除数据类委派会先停在对话里，你点「允许」或「拒绝」后才执行。在 bot 自己电脑/手机里装软件本来就不会问。',
            '付款、刪除資料類委派會先停在對話裡，你點「允許」或「拒絕」後才執行。在 bot 自己電腦/手機裡裝軟體本來就不會問。'),
        uploadTitle: L('File upload', '文件上传', '檔案上傳'),
        uploadHint: L(
            'Files you attach to a bot message are copied to that bot’s desktop. Raise this for large videos; a larger file is refused before the upload starts.',
            '你发给 Bot 的素材会被复制到它的电脑里。大视频可以调高这个上限；超过上限的文件会在上传前被拒绝。',
            '你發給 Bot 的素材會被複製到它的電腦裡。大影片可以調高這個上限；超過上限的檔案會在上傳前被拒絕。'),
        uploadLabel: L('Max size per file', '单个文件上限', '單一檔案上限'),
        uploadRange: L(
            '200 to 1024 MB. Applies to every bot in this team.',
            '200–1024 MB，对本团队所有 Bot 生效。',
            '200–1024 MB，對本團隊所有 Bot 生效。'),
        uploadSave: L('Save', '保存', '儲存'),
        uploadSaving: L('Saving…', '保存中…', '儲存中…'),
        uploadSaved: L('Saved', '已保存', '已儲存'),
        uploadInvalid: L(
            'Enter a number between 200 and 1024.',
            '请输入 200 到 1024 之间的数字。',
            '請輸入 200 到 1024 之間的數字。'),
        uploadUnavailable: L(
            'This Hub version does not support the upload limit setting.',
            '当前 Hub 版本不支持上传上限设置。',
            '目前 Hub 版本不支援上傳上限設定。'),
        mailboxTitle: L('Mailbox permission', '邮箱许可', '郵箱許可'),
        mailboxHint: L(
            'Choose which authenticated MaClaw mailboxes the whole MBot team may use for registration, receiving, searching, and sending mail. Sending or deleting mail still asks for confirmation when the action requires it.',
            '选择允许整个 MBot 团队使用哪些已在 MaClaw 认证过的邮箱，用于注册、接收/搜索和发送邮件。需要确认的发信、删信仍会单独确认。',
            '選擇允許整個 MBot 團隊使用哪些已在 MaClaw 認證過的郵箱，用於註冊、接收/搜尋和發送郵件。需要確認的發信、刪信仍會單獨確認。'),
        mailboxAdd: L('Add mailbox', '添加邮箱', '添加郵箱'),
        mailboxEmpty: L('No authenticated mailbox yet.', '还没有已认证的邮箱。', '還沒有已認證的郵箱。'),
        mailboxDisabled: L('Paused', '已停用', '已停用'),
        mailboxMissingSecret: L('Missing password/auth', '缺少密码或授权', '缺少密碼或授權'),
        mailboxLocalDeleted: L('Deleted locally; revoke to clean the cloud copy', '本地已删除；请取消许可清理云端副本', '本地已刪除；請取消許可清理雲端副本'),
        mailboxReceive: L('Receive', '可收信', '可收信'),
        mailboxSend: L('Send', '可发信', '可發信'),
        mailboxOAuthHint: L(
            'OAuth mailboxes are copied with their current login token. If the provider rotates that token, grant the permission here again or sign in again.',
            '网页登录邮箱会复制当前登录令牌。服务商轮换令牌导致失效时，请在这里重新授权或重新登录。',
            '網頁登入郵箱會複製目前登入令牌。服務商輪換令牌導致失效時，請在這裡重新授權或重新登入。'),
        forgeTitle: L('Code forge permission', '代码托管授权', '程式碼託管授權'),
        forgeHint: L(
            'Choose which connected GitHub or GitLab account the whole MBot team may use. The bots clone and push with that credential, so nobody has to log in again with a device code.',
            '选择允许整个 MBot 团队使用哪个已连接的 GitHub / GitLab 账号。Bot 用这个凭据拉取和推送代码，团队成员不用再各自登录一次。',
            '選擇允許整個 MBot 團隊使用哪個已連線的 GitHub / GitLab 帳號。Bot 用這個憑證拉取和推送程式碼，團隊成員不用再各自登入一次。'),
        forgeNotConnected: L('Not connected on this computer', '本机还没有连接', '本機還沒有連線'),
        forgeConnectHint: L(
            'Connect the account first in 「接入 → GitHub & GitLab」.',
            '请先在「接入 → GitHub & GitLab」里登录这个账号。',
            '請先在「接入 → GitHub & GitLab」裡登入這個帳號。'),
        forgeGranted: L(
            '{name} is now shared with the whole MBot team.',
            '{name} 现在整个 MBot 团队都能用了。',
            '{name} 現在整個 MBot 團隊都能用了。'),
        forgeRevoked: L(
            '{name} is no longer shared with the MBot team.',
            '已取消共享 {name}，MBot 团队不能再使用。',
            '已取消共享 {name}，MBot 團隊不能再使用。'),
        forgeScopeLabel: L('Team repository scope', '团队可用仓库', '團隊可用倉庫'),
        forgeScopeHint: L(
            'Which repositories the whole team may work in. "*" allows every repository this login can see; name them as owner/name to allow only those. A bot can narrow inside this range, never widen it.',
            '整个团队可以动哪些仓库。填 * 表示这个登录能看到的全部仓库；填 owner/name 表示只有这些仓库。Bot 只能在这个范围里收窄，不能自己放宽。',
            '整個團隊可以動哪些倉庫。填 * 表示這個登入能看到的全部倉庫；填 owner/name 表示只有這些倉庫。Bot 只能在這個範圍裡收窄，不能自己放寬。'),
        forgeScopeSave: L('Save scope', '保存范围', '儲存範圍'),
        forgeScopeSaved: L(
            '{name} scope saved.',
            '{name} 的可用范围已保存。',
            '{name} 的可用範圍已儲存。'),
        loading: L('Loading…', '加载中…', '載入中…'),
        close: L('Close', '关闭', '關閉'),
    };
}

type MailboxPermissionRow = {
    id: string;
    name: string;
    address: string;
    enabled: boolean;
    can_receive: boolean;
    can_send: boolean;
    has_inbound_secret: boolean;
    has_outbound_secret: boolean;
    local: boolean;
    granted: boolean;
    updated_at?: string;
};

type ForgePermissionRow = {
    service: string;
    name: string;
    host: string;
    login: string;
    connected: boolean;
    granted: boolean;
    // repos is the repository range the person approved for the team.
    repos?: string;
    updated_at?: string;
};

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    onClose: () => void;
    // Called after a successful save so the chat composer enforces the new
    // limit immediately, without reopening the settings.
    onUploadLimitSaved?: (mb: number) => void;
};

/**
 * The 权限 tab of the MBot管理 Settings dialog. The control mode is one
 * team-wide switch on the Hub — not per bot — so every bot's settings show
 * the same state, and a held backlog releases itself once it is flipped on.
 */
export function BotPermissionSettingsDialog({ heading, tabs, lang, onClose, onUploadLimitSaved }: Props) {
    const w = words(lang);
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [loading, setLoading] = useState(true);
    const [notice, setNotice] = useState('');
    const [mode, setMode] = useState<'ask' | 'full'>('ask');
    const [busy, setBusy] = useState(false);
    // The upload limit is the second team-wide setting on this tab. null means
    // this Hub did not answer (it predates the setting, or the read failed), so
    // the input stays hidden and the read error is shown.
    const [uploadLoading, setUploadLoading] = useState(true);
    const [uploadMB, setUploadMB] = useState<number | null>(null);
    const [uploadDraft, setUploadDraft] = useState('');
    const [uploadBusy, setUploadBusy] = useState(false);
    const [uploadNotice, setUploadNotice] = useState('');
    const [uploadNoticeTone, setUploadNoticeTone] = useState<'error' | 'ok'>('error');
    const [mailboxLoading, setMailboxLoading] = useState(true);
    const [mailboxRows, setMailboxRows] = useState<MailboxPermissionRow[]>([]);
    const [mailboxNotice, setMailboxNotice] = useState('');
    const [mailboxBusyID, setMailboxBusyID] = useState('');
    const mailboxBusy = mailboxBusyID !== '';
    // The code forge section is the mailbox permission's twin: one switch
    // per service grants the desktop's own connected credential to the
    // whole MBot team.
    const [forgeLoading, setForgeLoading] = useState(true);
    const [forgeRows, setForgeRows] = useState<ForgePermissionRow[]>([]);
    const [forgeNotice, setForgeNotice] = useState('');
    const [forgeNoticeTone, setForgeNoticeTone] = useState<'error' | 'ok'>('error');
    const [forgeBusyService, setForgeBusyService] = useState('');
    const forgeBusy = forgeBusyService !== '';
    // The approved repository scope is typed per service and sent with the
    // grant, so the person decides the range instead of the bot.
    const [forgeScopes, setForgeScopes] = useState<Record<string, string>>({});
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy && !uploadBusy && !mailboxBusy && !forgeBusy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy && !uploadBusy && !mailboxBusy && !forgeBusy) onClose(); } });

    useEffect(() => {
        let live = true;
        GetBotControlMode()
            .then(saved => { if (live) setMode(saved === 'full' ? 'full' : 'ask'); })
            .catch((error: unknown) => {
                if (live) setNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setLoading(false); });
        return () => { live = false; };
    }, []);

    useEffect(() => {
        let live = true;
        GetBotUploadLimit()
            .then(saved => {
                if (!live) return;
                const value = Math.round(saved);
                setUploadMB(value);
                setUploadDraft(String(value));
            })
            .catch((error: unknown) => {
                if (live) setUploadNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setUploadLoading(false); });
        return () => { live = false; };
    }, []);

    useEffect(() => {
        let live = true;
        BotMailboxPermissionList()
            .then(rows => { if (live) setMailboxRows((rows || []) as MailboxPermissionRow[]); })
            .catch((error: unknown) => {
                if (live) setMailboxNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setMailboxLoading(false); });
        return () => { live = false; };
    }, []);

    useEffect(() => {
        let live = true;
        BotForgePermissionList()
            .then(rows => {
                if (!live) return;
                const list = (rows || []) as ForgePermissionRow[];
                setForgeRows(list);
                setForgeScopes(Object.fromEntries(list.map(row => [row.service, row.repos ?? '*'])));
            })
            .catch((error: unknown) => {
                if (live) setForgeNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setForgeLoading(false); });
        return () => { live = false; };
    }, []);

    const flip = async (full: boolean) => {
        const prev = mode;
        const next = full ? 'full' : 'ask';
        setMode(next);
        setNotice('');
        setBusy(true);
        try {
            await SetBotControlMode(next);
        } catch (error) {
            setMode(prev);
            setNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setBusy(false);
        }
    };

    const flipMailbox = async (row: MailboxPermissionRow, granted: boolean) => {
        setMailboxNotice('');
        setMailboxBusyID(row.id);
        try {
            const rows = await SetBotMailboxPermission(row.id, granted);
            setMailboxRows((rows || []) as MailboxPermissionRow[]);
        } catch (error) {
            setMailboxNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setMailboxBusyID('');
        }
    };

    const flipForge = async (row: ForgePermissionRow, granted: boolean) => {
        setForgeNotice('');
        setForgeNoticeTone('error');
        setForgeBusyService(row.service);
        try {
            const rows = await SetBotForgePermission(row.service, granted, forgeScopes[row.service] ?? '*');
            setForgeRows((rows || []) as ForgePermissionRow[]);
            setForgeNoticeTone('ok');
            setForgeNotice((granted ? w.forgeGranted : w.forgeRevoked).replace('{name}', row.name));
        } catch (error) {
            setForgeNoticeTone('error');
            setForgeNotice(error instanceof Error ? error.message : String(error));
            // The hub can have stored the grant before the runtime could be
            // reached, so the switch has to show the state the hub really
            // has instead of the state from before the toggle.
            try {
                const rows = (await BotForgePermissionList() || []) as ForgePermissionRow[];
                setForgeRows(rows);
                const saved = rows.find(item => item.service === row.service);
                if (saved) {
                    setForgeScopes(prev => ({ ...prev, [row.service]: saved.repos ?? '*' }));
                }
            } catch {
                // The original failure is the one the person has to read.
            }
        } finally {
            setForgeBusyService('');
        }
    };

    const saveForgeScope = async (row: ForgePermissionRow) => {
        setForgeNotice('');
        setForgeNoticeTone('error');
        setForgeBusyService(row.service);
        try {
            const rows = await SetBotForgePermission(row.service, true, forgeScopes[row.service] ?? '*');
            setForgeRows((rows || []) as ForgePermissionRow[]);
            setForgeNoticeTone('ok');
            setForgeNotice(w.forgeScopeSaved.replace('{name}', row.name));
        } catch (error) {
            setForgeNoticeTone('error');
            setForgeNotice(error instanceof Error ? error.message : String(error));
            // The hub can have stored the scope before the runtime could be
            // reached, so the page has to show the state the hub really has.
            try {
                const rows = (await BotForgePermissionList() || []) as ForgePermissionRow[];
                setForgeRows(rows);
                // The typed scope did not reach the hub, so the field goes
                // back to what the hub really holds.
                const saved = rows.find(item => item.service === row.service);
                if (saved) {
                    setForgeScopes(prev => ({ ...prev, [row.service]: saved.repos ?? '*' }));
                }
            } catch {
                // The original failure is the one the person has to read.
            }
        } finally {
            setForgeBusyService('');
        }
    };

    const openEmailSettings = () => {
        openSettingsTab('email');
        onClose();
    };

    const saveUpload = async () => {
        const value = Number(uploadDraft.trim());
        if (!Number.isInteger(value) || value < MATERIAL_MIN_MB || value > MATERIAL_SETTING_MAX_MB) {
            setUploadNoticeTone('error');
            setUploadNotice(w.uploadInvalid);
            return;
        }
        setUploadNotice('');
        setUploadBusy(true);
        try {
            const saved = Math.round(await SetBotUploadLimit(value));
            setUploadMB(saved);
            setUploadDraft(String(saved));
            setUploadNoticeTone('ok');
            setUploadNotice(w.uploadSaved);
            onUploadLimitSaved?.(saved);
        } catch (error) {
            setUploadNoticeTone('error');
            setUploadNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setUploadBusy(false);
        }
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-permission-dialog" tabIndex={-1} {...dialogProps}>
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={busy} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    <h4 className="bot-llm-dialog__section">{w.title}</h4>
                    <p className="bot-llm-dialog__hint">{w.hint}</p>
                    {loading ? <p className="bot-llm-dialog__subhint" data-testid="bot-permission-loading">{w.loading}</p> : (
                        <>
                            <div className="bot-setting-row">
                                <div className="bot-setting-row__text">
                                    <span className="bot-setting-row__title">{w.full}</span>
                                    <p className="bot-setting-row__hint">{w.fullHint}</p>
                                </div>
                                <label className="bot-switch">
                                    <input type="checkbox" checked={mode === 'full'} disabled={busy} data-testid="bot-permission-full" onChange={e => { void flip(e.target.checked); }} />
                                    <span className="bot-switch__track" aria-hidden="true" />
                                </label>
                            </div>
                            {mode !== 'full' ? (
                                <div className="bot-setting-row">
                                    <div className="bot-setting-row__text">
                                        <span className="bot-setting-row__title">{w.ask}</span>
                                        <p className="bot-setting-row__hint">{w.askHint}</p>
                                    </div>
                                </div>
                            ) : null}
                            {notice ? <p className="bot-llm-dialog__notice" data-testid="bot-permission-notice" role="status">{notice}</p> : null}
                        </>
                    )}
                    <h4 className="bot-llm-dialog__section">{w.mailboxTitle}</h4>
                    <p className="bot-llm-dialog__hint">{w.mailboxHint}</p>
                    {mailboxLoading ? <p className="bot-llm-dialog__subhint" data-testid="bot-mailbox-loading">{w.loading}</p> : (
                        <>
                            {mailboxRows.length === 0 ? <p className="bot-llm-dialog__subhint" data-testid="bot-mailbox-empty">{w.mailboxEmpty}</p> : mailboxRows.map(row => {
                                const needsInbound = row.can_receive && !row.has_inbound_secret;
                                const needsOutbound = row.can_send && !row.has_outbound_secret;
                                const missingSecret = row.local && (needsInbound || needsOutbound);
                                const canGrant = row.local && !missingSecret;
                                const busyRow = mailboxBusyID === row.id;
                                return (
                                    <div className="bot-setting-row bot-mailbox-row" key={row.id} data-testid={`bot-mailbox-${row.id}`}>
                                        <div className="bot-setting-row__text">
                                            <span className="bot-setting-row__title">{row.name || row.address}</span>
                                            <p className="bot-setting-row__hint">
                                                {row.address}
                                                {row.can_receive ? ` · ${w.mailboxReceive}` : ''}
                                                {row.can_send ? ` · ${w.mailboxSend}` : ''}
                                                {!row.enabled ? ` · ${w.mailboxDisabled}` : ''}
                                                {!row.local ? ` · ${w.mailboxLocalDeleted}` : ''}
                                                {missingSecret ? ` · ${w.mailboxMissingSecret}` : ''}
                                            </p>
                                        </div>
                                        <label className="bot-switch">
                                            <input
                                                type="checkbox"
                                                checked={row.granted}
                                                disabled={mailboxBusy || (!row.granted && !canGrant)}
                                                aria-label={`${w.mailboxTitle}: ${row.name || row.address}`}
                                                data-testid={`bot-mailbox-grant-${row.id}`}
                                                onChange={e => { void flipMailbox(row, e.target.checked); }}
                                            />
                                            <span className="bot-switch__track" aria-hidden="true" />
                                        </label>
                                        {busyRow ? <span className="bot-mailbox-row__busy">{w.loading}</span> : null}
                                    </div>
                                );
                            })}
                            <div className="bot-mailbox-actions">
                                <button type="button" className="btn-secondary" data-testid="bot-mailbox-add" disabled={mailboxBusy} onClick={openEmailSettings}>{w.mailboxAdd}</button>
                            </div>
                            <p className="bot-llm-dialog__subhint">{w.mailboxOAuthHint}</p>
                            {mailboxNotice ? <p className="bot-llm-dialog__notice" data-testid="bot-mailbox-notice" role="status">{mailboxNotice}</p> : null}
                        </>
                    )}
                    <h4 className="bot-llm-dialog__section">{w.forgeTitle}</h4>
                    <p className="bot-llm-dialog__hint">{w.forgeHint}</p>
                    {forgeLoading ? <p className="bot-llm-dialog__subhint" data-testid="bot-forge-loading">{w.loading}</p> : (
                        <>
                            {forgeRows.map(row => {
                                const busyRow = forgeBusyService === row.service;
                                const canGrant = row.connected;
                                const scope = forgeScopes[row.service] ?? row.repos ?? '*';
                                return (
                                    <div className="bot-forge-scope" key={row.service}>
                                        <div className="bot-setting-row" data-testid={`bot-forge-${row.service}`}>
                                            <div className="bot-setting-row__text">
                                                <span className="bot-setting-row__title">{row.name}</span>
                                                <p className="bot-setting-row__hint">
                                                    {row.connected
                                                        ? `${row.login || row.name}${row.host ? ` · ${row.host}` : ''}`
                                                        : `${w.forgeNotConnected} · ${w.forgeConnectHint}`}
                                                    {busyRow ? ` · ${w.loading}` : ''}
                                                </p>
                                            </div>
                                            <label className="bot-switch">
                                                <input
                                                    type="checkbox"
                                                    checked={row.granted}
                                                    disabled={forgeBusy || (!row.granted && !canGrant)}
                                                    aria-label={`${w.forgeTitle}: ${row.name}`}
                                                    data-testid={`bot-forge-grant-${row.service}`}
                                                    onChange={e => { void flipForge(row, e.target.checked); }}
                                                />
                                                <span className="bot-switch__track" aria-hidden="true" />
                                            </label>
                                        </div>
                                        <div className="bot-setting-row bot-forge-scope__row">
                                            <div className="bot-setting-row__text">
                                                <span className="bot-setting-row__title">{w.forgeScopeLabel}</span>
                                                <p className="bot-setting-row__hint">{w.forgeScopeHint}</p>
                                            </div>
                                            <div className="bot-forge-scope__control">
                                                <input
                                                    className="bot-forge-scope__input"
                                                    type="text"
                                                    value={scope}
                                                    disabled={forgeBusy || !row.connected}
                                                    aria-label={`${w.forgeScopeLabel}: ${row.name}`}
                                                    data-testid={`bot-forge-scope-${row.service}`}
                                                    onChange={e => { setForgeScopes(prev => ({ ...prev, [row.service]: e.target.value })); }}
                                                />
                                                <button
                                                    type="button"
                                                    className="btn-primary"
                                                    data-testid={`bot-forge-scope-save-${row.service}`}
                                                    disabled={forgeBusy || !row.connected || !row.granted}
                                                    onClick={() => { void saveForgeScope(row); }}
                                                >
                                                    {w.forgeScopeSave}
                                                </button>
                                            </div>
                                        </div>
                                    </div>
                                );
                            })}
                            {forgeNotice ? <p className={forgeNoticeTone === 'ok' ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'} data-testid="bot-forge-notice" role="status">{forgeNotice}</p> : null}
                        </>
                    )}
                    <h4 className="bot-llm-dialog__section">{w.uploadTitle}</h4>
                    <p className="bot-llm-dialog__hint">{w.uploadHint}</p>
                    {uploadLoading ? <p className="bot-llm-dialog__subhint" data-testid="bot-upload-limit-loading">{w.loading}</p> : uploadMB === null ? (
                        <>
                            <p className="bot-llm-dialog__subhint" data-testid="bot-upload-limit-unavailable">{w.uploadUnavailable}</p>
                            {uploadNotice ? <p className={uploadNoticeTone === 'ok' ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'} data-testid="bot-upload-limit-notice" role="status">{uploadNotice}</p> : null}
                        </>
                    ) : (
                        <>
                            <div className="bot-setting-row">
                                <div className="bot-setting-row__text">
                                    <span className="bot-setting-row__title">{w.uploadLabel}</span>
                                    <p className="bot-setting-row__hint">{w.uploadRange}</p>
                                </div>
                                <div className="bot-upload-limit__control">
                                    <input
                                        className="bot-upload-limit__input"
                                        type="number"
                                        min={MATERIAL_MIN_MB}
                                        max={MATERIAL_SETTING_MAX_MB}
                                        step={1}
                                        value={uploadDraft}
                                        disabled={uploadBusy}
                                        aria-label={w.uploadLabel}
                                        data-testid="bot-upload-limit-input"
                                        onChange={e => { setUploadDraft(e.target.value); setUploadNotice(''); }}
                                    />
                                    <span className="bot-upload-limit__unit">MB</span>
                                    <button
                                        type="button"
                                        className="btn-primary"
                                        data-testid="bot-upload-limit-save"
                                        disabled={uploadBusy || Number(uploadDraft.trim()) === uploadMB}
                                        onClick={() => { void saveUpload(); }}
                                    >
                                        {uploadBusy ? w.uploadSaving : w.uploadSave}
                                    </button>
                                </div>
                            </div>
                            {uploadNotice ? <p className={uploadNoticeTone === 'ok' ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'} data-testid="bot-upload-limit-notice" role="status">{uploadNotice}</p> : null}
                        </>
                    )}
                </div>
            </div>
        </div>
    );
}

import { useCallback, useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';

export type BotCollabFriendBot = {
    bot_id: string;
    name: string;
    alias?: string;
    pseudo_id?: string;
};

export type BotCollabFriendEntry = {
    invite_id: string;
    user_id?: string;
    contact: string;
    direction: 'outgoing' | 'incoming';
    status: string;
    created_at?: string;
    updated_at?: string;
    bots: BotCollabFriendBot[];
    shared_bot_ids?: string[];
};

export type BotCollabFriendBotOption = {
    id: string;
    name: string;
};

export type BotFriendsSettingsApi = {
    listFriends: () => Promise<BotCollabFriendEntry[]>;
    inviteFriend: (contact: string) => Promise<void>;
    removeFriend: (inviteId: string) => Promise<void>;
    respondInvite: (inviteId: string, action: 'accept' | 'reject' | 'ignore', botIds: string[]) => Promise<void>;
    listBots: () => Promise<BotCollabFriendBotOption[]>;
};

function appBinding(name: string): ((...args: unknown[]) => Promise<unknown>) | null {
    const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const binding = app?.[name];
    return typeof binding === 'function' ? binding as (...args: unknown[]) => Promise<unknown> : null;
}

function textOf(value: unknown): string {
    return typeof value === 'string' ? value.trim() : '';
}

function normalizeFriendEntries(raw: unknown): BotCollabFriendEntry[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: BotCollabFriendEntry[] = [];
    const seen = new Set<string>();
    for (const item of list) {
        if (!item || typeof item !== 'object') continue;
        const row = item as Record<string, unknown>;
        const inviteId = textOf(row.invite_id ?? row.InviteID ?? row.inviteId);
        if (!inviteId || seen.has(inviteId)) continue;
        seen.add(inviteId);
        const direction = textOf(row.direction ?? row.Direction).toLowerCase() === 'incoming' ? 'incoming' : 'outgoing';
        const rawBots = Array.isArray(row.bots ?? row.Bots) ? (row.bots ?? row.Bots) as unknown[] : [];
        const bots: BotCollabFriendBot[] = [];
        for (const b of rawBots) {
            if (!b || typeof b !== 'object') continue;
            const br = b as Record<string, unknown>;
            const botId = textOf(br.bot_id ?? br.BotID ?? br.botId);
            if (!botId) continue;
            bots.push({
                bot_id: botId,
                name: textOf(br.name ?? br.Name) || botId,
                alias: textOf(br.alias ?? br.Alias) || undefined,
                pseudo_id: textOf(br.pseudo_id ?? br.PseudoID ?? br.pseudoId) || undefined,
            });
        }
        const rawShared = Array.isArray(row.shared_bot_ids ?? row.SharedBotIDs)
            ? (row.shared_bot_ids ?? row.SharedBotIDs) as unknown[]
            : [];
        const sharedBotIds = rawShared.map(textOf).filter(Boolean);
        out.push({
            invite_id: inviteId,
            user_id: textOf(row.user_id ?? row.UserID) || undefined,
            contact: textOf(row.contact ?? row.Contact) || textOf(row.user_id ?? row.UserID),
            direction,
            status: textOf(row.status ?? row.Status).toLowerCase(),
            created_at: textOf(row.created_at ?? row.CreatedAt) || undefined,
            updated_at: textOf(row.updated_at ?? row.UpdatedAt) || undefined,
            bots,
            shared_bot_ids: sharedBotIds.length ? sharedBotIds : bots.map(b => b.bot_id),
        });
    }
    return out;
}

function normalizeBotOptions(raw: unknown): BotCollabFriendBotOption[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: BotCollabFriendBotOption[] = [];
    for (const item of list) {
        if (!item || typeof item !== 'object') continue;
        const row = item as Record<string, unknown>;
        const id = textOf(row.id ?? row.ID);
        if (!id) continue;
        out.push({ id, name: textOf(row.name ?? row.Name) || id });
    }
    return out;
}

export const defaultBotFriendsSettingsApi: BotFriendsSettingsApi = {
    listFriends: async () => {
        const fn = appBinding('ListBotCollabFriends');
        if (!fn) return [];
        return normalizeFriendEntries(await fn());
    },
    inviteFriend: async (contact: string) => {
        const fn = appBinding('InviteBotCollabFriend');
        if (!fn) throw new Error('当前版本暂不支持邀请友好用户');
        await fn(contact);
    },
    removeFriend: async (inviteId: string) => {
        const fn = appBinding('RemoveBotCollabFriend');
        if (!fn) throw new Error('当前版本暂不支持移除友好用户');
        await fn(inviteId);
    },
    respondInvite: async (inviteId: string, action: 'accept' | 'reject' | 'ignore', botIds: string[]) => {
        const fn = appBinding('RespondBotCollabInvite');
        if (!fn) throw new Error('当前版本暂不支持处理协作邀请');
        await fn(inviteId, action, botIds);
    },
    listBots: async () => {
        const fn = appBinding('ListBotCollabBots');
        if (!fn) return [];
        return normalizeBotOptions(await fn());
    },
};

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        title: L('Add friendly user', '添加友好用户', '新增友好用戶'),
        hint: L(
            'Enter the other person\'s email or phone number to send a collaboration invitation. They will see it in the notification bell and can choose which MBots participate.',
            '输入对方的邮箱或手机号发送协作邀请。对方在 MaClaw 桌面端消息铃铛或 MBot 消息铃铛中会收到通知，可选择接受、拒绝或忽略；接受时对方会选择哪些 MBot 参与协作。',
            '輸入對方的信箱或手機號碼發送協作邀請。對方在 MaClaw 桌面端訊息鈴鐺或 MBot 訊息鈴鐺中會收到通知，可選擇接受、拒絕或忽略；接受時對方會選擇哪些 MBot 參與協作。',
        ),
        contactLabel: L('Friendly user ID', '友好用户 ID', '友好用戶 ID'),
        contactPlaceholder: L('Email or phone number', '对方的邮箱或手机号', '對方的信箱或手機號碼'),
        sendInvite: L('Send invite', '发送邀请', '發送邀請'),
        sending: L('Sending…', '发送中…', '發送中…'),
        contactEmpty: L('Enter an email or phone number first.', '先输入对方的邮箱或手机号。', '請先輸入對方的信箱或手機號碼。'),
        contactInvalid: L('Enter a valid email or phone number.', '请输入有效的邮箱或手机号。', '請輸入有效的信箱或手機號碼。'),
        inviteSent: L('Invitation sent. They will receive a notification in the bell.', '邀请已发送，对方会在消息铃铛收到通知。', '邀請已發送，對方會在訊息鈴鐺收到通知。'),
        listTitle: L('Friendly users', '友好用户列表', '友好用戶列表'),
        empty: L('No friendly users yet.', '还没有友好用户。', '還沒有友好用戶。'),
        loadFailed: L('Unable to load friendly users.', '读不到友好用户列表', '讀不到友好用戶列表'),
        retry: L('Retry', '重试', '重試'),
        statusOutPending: L('Waiting for response', '等待对方处理', '等待對方處理'),
        statusInPending: L('Invited you to collaborate', '邀请你协作', '邀請你協作'),
        statusAccepted: L('Collaborating', '已接受协作', '已接受協作'),
        statusRejected: L('Declined', '已拒绝', '已拒絕'),
        statusIgnored: L('Ignored', '已忽略', '已忽略'),
        botSep: L(', ', '、', '、'),
        outgoingBots: (names: string) => L(`Shared MBots: ${names}`, `协作机器人：${names}`, `協作機器人：${names}`),
        outgoingBotsEmpty: L('They have not chosen any MBots for this collaboration yet.', '对方还没有选择参与协作的 MBot。', '對方還沒有選擇參與協作的 MBot。'),
        incomingBots: (names: string) => L(`My shared MBots: ${names}`, `我开放的协作机器人：${names}`, `我開放的協作機器人：${names}`),
        incomingBotsEmpty: L('No MBots selected yet.', '尚未选择参与协作的 MBot。', '尚未選擇參與協作的 MBot。'),
        accept: L('Accept', '接受', '接受'),
        reject: L('Decline', '拒绝', '拒絕'),
        ignore: L('Ignore', '忽略', '忽略'),
        adjustBots: L('Adjust MBots', '调整机器人', '調整機器人'),
        cancelInvite: L('Cancel invite', '撤销邀请', '撤銷邀請'),
        remove: L('Remove', '移除', '移除'),
        confirmRemove: L('Confirm remove', '确认移除', '確認移除'),
        pickerTitle: L('Select MBots to collaborate', '选择参与协作的 MBot', '選擇參與協作的 MBot'),
        pickerHint: L(
            'Selected MBots can collaborate with this user\'s MBots and cannot forward collaboration messages to uninvited MBots.',
            '选中的机器人可以与对方的机器人协作；它们只能在本协作内通信，不能把协作内容转发给未被邀请的机器人。',
            '選中的機器人可以與對方的機器人協作；它們只能在本協作內通訊，不能把協作內容轉發給未被邀請的機器人。',
        ),
        pickerNoBots: L('You do not have any MBots yet.', '你还没有 MBot，请先创建一个 MBot 再接受协作。', '你還沒有 MBot，請先建立一個 MBot 再接受協作。'),
        pickerPickOne: L('Select at least one MBot.', '请至少选择一个参与协作的 MBot。', '請至少選擇一個參與協作的 MBot。'),
        confirmCollab: L('Confirm', '确认协作', '確認協作'),
        cancel: L('Cancel', '取消', '取消'),
        close: L('Close', '关闭', '關閉'),
    };
}

function errorMessage(error: unknown, fallback: string): string {
    if (error instanceof Error && error.message.trim()) return error.message.trim();
    if (typeof error === 'string' && error.trim()) return error.trim();
    return fallback;
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    api?: BotFriendsSettingsApi;
    onClose: () => void;
};

/**
 * The 友好用户 tab of the MBot管理 Settings dialog.
 *
 * Mirrors Web MBot's 友好用户 settings page: invite another user by email or
 * phone, inspect outgoing/incoming collaborations, accept/reject/ignore pending
 * invitations with MBot selection, adjust shared MBots, and cancel or remove
 * collaborations.
 */
export function BotFriendsSettingsDialog({
    heading,
    tabs,
    lang,
    api = defaultBotFriendsSettingsApi,
    onClose,
}: Props) {
    const w = words(lang);
    const titleId = useId();
    const contactInputId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const mountedRef = useRef(true);
    const loadGenRef = useRef(0);
    const pickerGenRef = useRef(0);

    const [entries, setEntries] = useState<BotCollabFriendEntry[]>([]);
    const [loading, setLoading] = useState(true);
    const [loadError, setLoadError] = useState('');

    const [contact, setContact] = useState('');
    const [sending, setSending] = useState(false);
    const [inviteNotice, setInviteNotice] = useState('');
    const [inviteNoticeOk, setInviteNoticeOk] = useState(false);

    const [busyInviteIds, setBusyInviteIds] = useState<Record<string, boolean>>({});
    const [confirmRemoveId, setConfirmRemoveId] = useState('');
    const [rowErrors, setRowErrors] = useState<Record<string, string>>({});

    // Inline MBot picker for accepting a pending incoming invite or adjusting
    // shared bots on an accepted incoming collaboration.
    const [pickerInviteId, setPickerInviteId] = useState('');
    const [pickerBots, setPickerBots] = useState<BotCollabFriendBotOption[]>([]);
    const [pickerLoading, setPickerLoading] = useState(false);
    const [pickerSelected, setPickerSelected] = useState<string[]>([]);
    const [pickerError, setPickerError] = useState('');

    const setRowBusy = (inviteId: string, active: boolean) => {
        setBusyInviteIds(prev => {
            if (active) return prev[inviteId] ? prev : { ...prev, [inviteId]: true };
            if (!(inviteId in prev)) return prev;
            const next = { ...prev };
            delete next[inviteId];
            return next;
        });
    };

    const busy = sending || Object.keys(busyInviteIds).length > 0;
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy) onClose(); } });

    useEffect(() => {
        mountedRef.current = true;
        return () => { mountedRef.current = false; };
    }, []);

    const refresh = useCallback(async (showSpinner = false) => {
        const gen = ++loadGenRef.current;
        if (showSpinner) setLoading(true);
        setLoadError('');
        try {
            const list = await api.listFriends();
            if (!mountedRef.current || gen !== loadGenRef.current) return;
            setEntries(list);
        } catch (error) {
            if (!mountedRef.current || gen !== loadGenRef.current) return;
            setLoadError(errorMessage(error, w.loadFailed));
        } finally {
            if (mountedRef.current && gen === loadGenRef.current) setLoading(false);
        }
    }, [api, w.loadFailed]);

    useEffect(() => {
        void refresh(true);
    }, [refresh]);

    const handleInvite = async (event: FormEvent) => {
        event.preventDefault();
        const trimmed = contact.trim();
        if (!trimmed) {
            setInviteNotice(w.contactEmpty);
            setInviteNoticeOk(false);
            return;
        }
        if (trimmed.length > 200 || /[\x00-\x1f\x7f]/.test(trimmed)) {
            setInviteNotice(w.contactInvalid);
            setInviteNoticeOk(false);
            return;
        }
        setSending(true);
        setInviteNotice('');
        setInviteNoticeOk(false);
        try {
            await api.inviteFriend(trimmed);
            if (!mountedRef.current) return;
            setContact('');
            setInviteNotice(w.inviteSent);
            setInviteNoticeOk(true);
            await refresh();
        } catch (error) {
            if (!mountedRef.current) return;
            setInviteNotice(errorMessage(error, w.loadFailed));
            setInviteNoticeOk(false);
        } finally {
            if (mountedRef.current) setSending(false);
        }
    };

    const setRowError = (inviteId: string, message: string) => {
        setRowErrors(prev => {
            if (!message) {
                if (!(inviteId in prev)) return prev;
                const next = { ...prev };
                delete next[inviteId];
                return next;
            }
            return { ...prev, [inviteId]: message };
        });
    };

    const handleRemove = async (inviteId: string) => {
        if (busyInviteIds[inviteId]) return;
        setConfirmRemoveId('');
        setRowBusy(inviteId, true);
        setRowError(inviteId, '');
        try {
            await api.removeFriend(inviteId);
            if (!mountedRef.current) return;
            setPickerInviteId(prev => (prev === inviteId ? '' : prev));
            await refresh();
        } catch (error) {
            if (!mountedRef.current) return;
            setRowError(inviteId, errorMessage(error, w.loadFailed));
        } finally {
            if (mountedRef.current) setRowBusy(inviteId, false);
        }
    };

    const handleQuickRespond = async (inviteId: string, action: 'reject' | 'ignore') => {
        if (busyInviteIds[inviteId]) return;
        setRowBusy(inviteId, true);
        setRowError(inviteId, '');
        try {
            await api.respondInvite(inviteId, action, []);
            if (!mountedRef.current) return;
            setPickerInviteId(prev => (prev === inviteId ? '' : prev));
            await refresh();
        } catch (error) {
            if (!mountedRef.current) return;
            setRowError(inviteId, errorMessage(error, w.loadFailed));
        } finally {
            if (mountedRef.current) setRowBusy(inviteId, false);
        }
    };

    const openPicker = async (entry: BotCollabFriendEntry) => {
        const gen = ++pickerGenRef.current;
        setConfirmRemoveId('');
        setPickerInviteId(entry.invite_id);
        setPickerError('');
        setPickerLoading(true);
        setRowError(entry.invite_id, '');
        const initialSelected = entry.shared_bot_ids?.length
            ? entry.shared_bot_ids
            : entry.bots.map(b => b.bot_id);
        try {
            const bots = await api.listBots();
            if (!mountedRef.current || gen !== pickerGenRef.current) return;
            setPickerBots(bots);
            if (initialSelected.length > 0) {
                const validIds = new Set(bots.map(b => b.id));
                const kept = initialSelected.filter(id => validIds.has(id));
                setPickerSelected(kept.length > 0 ? kept : (bots.length === 1 ? [bots[0].id] : []));
            } else {
                setPickerSelected(bots.length === 1 ? [bots[0].id] : []);
            }
        } catch (error) {
            if (!mountedRef.current || gen !== pickerGenRef.current) return;
            setPickerBots([]);
            setPickerSelected([]);
            setPickerError(errorMessage(error, w.loadFailed));
        } finally {
            if (mountedRef.current && gen === pickerGenRef.current) setPickerLoading(false);
        }
    };

    const togglePickerBot = (botId: string) => {
        setPickerError('');
        setPickerSelected(prev => (
            prev.includes(botId) ? prev.filter(id => id !== botId) : [...prev, botId]
        ));
    };

    const confirmPicker = async () => {
        const targetId = pickerInviteId;
        if (!targetId || busyInviteIds[targetId]) return;
        if (pickerSelected.length === 0) {
            setPickerError(w.pickerPickOne);
            return;
        }
        setRowBusy(targetId, true);
        setPickerError('');
        try {
            await api.respondInvite(targetId, 'accept', pickerSelected);
            if (!mountedRef.current) return;
            setPickerInviteId(prev => (prev === targetId ? '' : prev));
            await refresh();
        } catch (error) {
            if (!mountedRef.current) return;
            setPickerError(errorMessage(error, w.loadFailed));
        } finally {
            if (mountedRef.current) setRowBusy(targetId, false);
        }
    };

    const statusLabel = (entry: BotCollabFriendEntry): string => {
        if (entry.direction === 'outgoing') {
            if (entry.status === 'pending') return w.statusOutPending;
            if (entry.status === 'accepted') return w.statusAccepted;
            if (entry.status === 'rejected') return w.statusRejected;
            if (entry.status === 'ignored') return w.statusIgnored;
        } else {
            if (entry.status === 'pending') return w.statusInPending;
            if (entry.status === 'accepted') return w.statusAccepted;
            if (entry.status === 'rejected') return w.statusRejected;
            if (entry.status === 'ignored') return w.statusIgnored;
        }
        return entry.status;
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div
                className="modal-content custom-dialog bot-llm-dialog"
                ref={dialogRef}
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="bot-friends-dialog"
                tabIndex={-1}
                {...dialogProps}
            >
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={busy} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
                                <path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                            </svg>
                        </button>
                    </div>
                    {tabs}
                </div>

                <div className="modal-body custom-dialog__body">
                    <h4 className="bot-llm-dialog__section">{w.title}</h4>
                    <p className="bot-llm-dialog__hint">{w.hint}</p>

                    <form className="bot-friends__invite-form" onSubmit={event => { void handleInvite(event); }}>
                        <label className="bot-llm-dialog__label" htmlFor={contactInputId}>{w.contactLabel}</label>
                        <div className="bot-friends__invite-row">
                            <input
                                id={contactInputId}
                                type="text"
                                className="form-input"
                                value={contact}
                                placeholder={w.contactPlaceholder}
                                autoComplete="off"
                                disabled={sending}
                                data-testid="bot-friends-contact-input"
                                onChange={e => {
                                    setContact(e.target.value);
                                    if (inviteNotice) setInviteNotice('');
                                }}
                            />
                            <button
                                type="submit"
                                className="btn-primary"
                                disabled={sending}
                                data-testid="bot-friends-invite-submit"
                            >
                                {sending ? w.sending : w.sendInvite}
                            </button>
                        </div>
                    </form>

                    {inviteNotice ? (
                        <p
                            className={inviteNoticeOk ? 'bot-llm-dialog__notice--ok' : 'bot-llm-dialog__notice'}
                            role="status"
                            data-testid="bot-friends-invite-notice"
                        >
                            {inviteNotice}
                        </p>
                    ) : null}

                    <h4 className="bot-llm-dialog__section">{w.listTitle}</h4>

                    {loading ? (
                        <p className="bot-llm-dialog__subhint" data-testid="bot-friends-loading">…</p>
                    ) : loadError ? (
                        <div className="bot-friends__error-box">
                            <p className="bot-llm-dialog__notice" role="alert" data-testid="bot-friends-load-error">{loadError}</p>
                            <button type="button" className="btn-secondary" onClick={() => { void refresh(true); }}>
                                {w.retry}
                            </button>
                        </div>
                    ) : entries.length === 0 ? (
                        <p className="bot-llm-dialog__subhint" data-testid="bot-friends-empty">{w.empty}</p>
                    ) : (
                        <div className="bot-friends__list" data-testid="bot-friends-list">
                            {entries.map(entry => {
                                const rowBusy = !!busyInviteIds[entry.invite_id];
                                const isPickerOpen = pickerInviteId === entry.invite_id;
                                const botsSummary = entry.direction === 'outgoing' && entry.status === 'accepted'
                                    ? (entry.bots.length
                                        ? w.outgoingBots(entry.bots.map(b => b.alias || b.name).join(w.botSep))
                                        : w.outgoingBotsEmpty)
                                    : (entry.direction === 'incoming' && entry.status === 'accepted'
                                        ? (entry.bots.length
                                            ? w.incomingBots(entry.bots.map(b => b.name || b.alias || b.bot_id).join(w.botSep))
                                            : w.incomingBotsEmpty)
                                        : '');

                                return (
                                    <div
                                        key={entry.invite_id}
                                        className="bot-friends__entry"
                                        data-testid={`bot-friends-entry-${entry.invite_id}`}
                                    >
                                        <div className="bot-friends__entry-head">
                                            <strong className="bot-friends__contact">{entry.contact || entry.user_id}</strong>
                                            <span className={`bot-friends__status bot-friends__status--${entry.status}`}>
                                                {statusLabel(entry)}
                                            </span>
                                        </div>

                                        {botsSummary ? (
                                            <p className="bot-friends__bots">{botsSummary}</p>
                                        ) : null}

                                        <div className="bot-friends__actions">
                                            {entry.direction === 'incoming' && entry.status === 'pending' ? (
                                                <>
                                                    <button
                                                        type="button"
                                                        className="btn-primary"
                                                        disabled={rowBusy}
                                                        data-testid={`bot-friends-accept-${entry.invite_id}`}
                                                        onClick={() => { void openPicker(entry); }}
                                                    >
                                                        {w.accept}
                                                    </button>
                                                    <button
                                                        type="button"
                                                        className="btn-secondary"
                                                        disabled={rowBusy}
                                                        data-testid={`bot-friends-reject-${entry.invite_id}`}
                                                        onClick={() => { void handleQuickRespond(entry.invite_id, 'reject'); }}
                                                    >
                                                        {w.reject}
                                                    </button>
                                                    <button
                                                        type="button"
                                                        className="btn-secondary"
                                                        disabled={rowBusy}
                                                        data-testid={`bot-friends-ignore-${entry.invite_id}`}
                                                        onClick={() => { void handleQuickRespond(entry.invite_id, 'ignore'); }}
                                                    >
                                                        {w.ignore}
                                                    </button>
                                                </>
                                            ) : (
                                                <>
                                                    {entry.direction === 'incoming' && entry.status === 'accepted' ? (
                                                        <button
                                                            type="button"
                                                            className="btn-secondary"
                                                            disabled={rowBusy}
                                                            data-testid={`bot-friends-adjust-${entry.invite_id}`}
                                                            onClick={() => { void openPicker(entry); }}
                                                        >
                                                            {w.adjustBots}
                                                        </button>
                                                    ) : null}
                                                    {confirmRemoveId === entry.invite_id ? (
                                                        <>
                                                            <button
                                                                type="button"
                                                                className="btn-secondary btn-danger"
                                                                disabled={rowBusy}
                                                                data-testid={`bot-friends-remove-confirm-${entry.invite_id}`}
                                                                onClick={() => { void handleRemove(entry.invite_id); }}
                                                            >
                                                                {w.confirmRemove}
                                                            </button>
                                                            <button
                                                                type="button"
                                                                className="btn-secondary"
                                                                disabled={rowBusy}
                                                                data-testid={`bot-friends-remove-cancel-${entry.invite_id}`}
                                                                onClick={() => { setConfirmRemoveId(''); }}
                                                            >
                                                                {w.cancel}
                                                            </button>
                                                        </>
                                                    ) : (
                                                        <button
                                                            type="button"
                                                            className="btn-secondary btn-danger"
                                                            disabled={rowBusy}
                                                            data-testid={`bot-friends-remove-${entry.invite_id}`}
                                                            onClick={() => {
                                                                if (entry.status === 'accepted') {
                                                                    setConfirmRemoveId(entry.invite_id);
                                                                    return;
                                                                }
                                                                void handleRemove(entry.invite_id);
                                                            }}
                                                        >
                                                            {entry.direction === 'outgoing' && entry.status === 'pending'
                                                                ? w.cancelInvite
                                                                : w.remove}
                                                        </button>
                                                    )}
                                                </>
                                            )}
                                        </div>

                                        {rowErrors[entry.invite_id] ? (
                                            <p className="bot-llm-dialog__notice" role="alert" data-testid={`bot-friends-error-${entry.invite_id}`}>
                                                {rowErrors[entry.invite_id]}
                                            </p>
                                        ) : null}

                                        {isPickerOpen ? (
                                            <div className="bot-friends__picker" data-testid={`bot-friends-picker-${entry.invite_id}`}>
                                                <div className="bot-friends__picker-title">{w.pickerTitle}</div>
                                                <p className="bot-llm-dialog__subhint">{w.pickerHint}</p>
                                                {pickerLoading ? (
                                                    <p className="bot-llm-dialog__subhint">…</p>
                                                ) : pickerBots.length === 0 ? (
                                                    <p className="bot-llm-dialog__notice">{pickerError || w.pickerNoBots}</p>
                                                ) : (
                                                    <div className="bot-friends__picker-list">
                                                        {pickerBots.map(bot => (
                                                            <label key={bot.id} className="bot-friends__picker-item">
                                                                <input
                                                                    type="checkbox"
                                                                    checked={pickerSelected.includes(bot.id)}
                                                                    disabled={rowBusy}
                                                                    data-testid={`bot-friends-pick-${bot.id}`}
                                                                    onChange={() => togglePickerBot(bot.id)}
                                                                />
                                                                <span>{bot.name}</span>
                                                            </label>
                                                        ))}
                                                    </div>
                                                )}
                                                {pickerError && pickerBots.length > 0 ? (
                                                    <p className="bot-llm-dialog__notice" role="alert">{pickerError}</p>
                                                ) : null}
                                                <div className="bot-friends__actions">
                                                    <button
                                                        type="button"
                                                        className="btn-primary"
                                                        disabled={rowBusy || pickerLoading || pickerBots.length === 0}
                                                        data-testid={`bot-friends-picker-confirm-${entry.invite_id}`}
                                                        onClick={() => { void confirmPicker(); }}
                                                    >
                                                        {w.confirmCollab}
                                                    </button>
                                                    <button
                                                        type="button"
                                                        className="btn-secondary"
                                                        disabled={rowBusy}
                                                        onClick={() => { setPickerInviteId(''); setPickerError(''); }}
                                                    >
                                                        {w.cancel}
                                                    </button>
                                                </div>
                                            </div>
                                        ) : null}
                                    </div>
                                );
                            })}
                        </div>
                    )}
                </div>

                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" disabled={busy} onClick={onClose}>
                        {w.close}
                    </button>
                </div>
            </div>
        </div>
    );
}

import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { IconBell } from "./WorkbenchIcons";
import { companionHostTransferToken, companionShareToken, isCompanionGroupDigestNotice } from "./AssistantTitleBarNotifications.companionShare";
import { NotificationDetail } from "./NotificationDetail";
import { NotificationActionBar } from "./NotificationActionBar";
import {
    isActionableNotification,
    isSpecializedActionSource,
    type NotificationActionSpec,
} from "./notificationActions";
import { BOT_COLLAB_MESSAGE_SOURCE, BOT_COLLAB_RESULT_SOURCE, openBotCollabChat } from "../bots/collab/botCollabChat";
import type { AdminNotification as SharedNotification } from "./useNotifications";
import { localizeText } from "../../i18n";
import { pickNotificationText } from "../../i18n/notificationLocale";
import { tailText } from "../../i18n/mnTail";

export type NotificationCategory =
    | "system_announcement"
    | "feature_update"
    | "security_alert"
    | "maintenance"
    | "custom";

export type NotificationPriority = "normal" | "important" | "urgent";

export type AdminNotification = SharedNotification;

export interface NotificationPanelProps {
    notifications: AdminNotification[];
    categoryFilter: NotificationCategory | null;
    onCategoryChange: (category: NotificationCategory | null) => void;
    onMarkRead?: (notificationId: string) => void;
    onMarkAllRead: () => void;
    onSelectNotification: (notification: AdminNotification) => void;
    onClose: () => void;
    selectedNotification?: AdminNotification | null;
    onBackFromDetail?: () => void;
    /** Unified cross-client action executor for declarative Hub actions. */
    onNotificationAction?: (notificationId: string, action: NotificationActionSpec, params?: Record<string, unknown>) => Promise<unknown> | void;
    onGroupInviteAction?: (groupId: string, action: "accept" | "decline" | "ignore") => void;
    groupInviteBusy?: boolean;
    groupInviteHold?: string;
    groupInviteActionError?: string;
    groupInviteListError?: string;
    groupInviteError?: string;
    onShareOpen?: (token: string) => void;
    /** Opens the companion's 文档管理 for a group join digest's 确认. */
    onDigestOpen?: () => void;
    shareOpenBusy?: boolean;
    shareOpenError?: string;
    onHostTransfer?: (token: string, decision: "accept" | "decline") => void;
    hostTransferBusy?: boolean;
    hostTransferError?: string;
    onRemoteControl?: (grantId: string, action: "accept" | "decline" | "ignore" | "end", permission?: "view" | "operate") => void;
    remoteControlBusy?: boolean;
    remoteControlError?: string;
    /** Grant id -> invite action that already succeeded this session. */
    remoteControlDecided?: Record<string, string>;
    /** Marks the transient panel inaccessible while its host page is hidden. */
    ariaHidden?: boolean;
    lang?: string;
}

interface CategoryMeta {
    labelEn: string;
    labelZh: string;
}

interface NotificationItemProps {
    notification: AdminNotification;
    lang?: string;
    onSelect: (notification: AdminNotification) => void;
    onMarkRead?: (notificationId: string) => void;
    onNotificationAction?: (notificationId: string, action: NotificationActionSpec, params?: Record<string, unknown>) => Promise<unknown> | void;
    onGroupInviteAction?: (groupId: string, action: "accept" | "decline" | "ignore") => void;
    groupInviteBusy?: boolean;
    onShareOpen?: (token: string) => void;
    onDigestOpen?: () => void;
    shareOpenBusy?: boolean;
    onHostTransfer?: (token: string, decision: "accept" | "decline") => void;
    hostTransferBusy?: boolean;
    onRemoteControl?: (grantId: string, action: "accept" | "decline" | "ignore" | "end", permission?: "view" | "operate") => void;
    remoteControlBusy?: boolean;
    remoteControlDecided?: string;
}

const CATEGORY_META: Record<NotificationCategory, CategoryMeta> = {
    system_announcement: { labelEn: "System", labelZh: "系统公告" },
    feature_update: { labelEn: "Feature", labelZh: "功能更新" },
    security_alert: { labelEn: "Security", labelZh: "安全警报" },
    maintenance: { labelEn: "Ops", labelZh: "运维通知" },
    custom: { labelEn: "Custom", labelZh: "自定义" },
};

const ALL_CATEGORIES: (NotificationCategory | null)[] = [
    null,
    "system_announcement",
    "feature_update",
    "security_alert",
    "maintenance",
    "custom",
];

function CategoryGlyph({ category }: { category: NotificationCategory }) {
    switch (category) {
        case "system_announcement":
            return (
                <svg className="np-cat-glyph" viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M12.5 3.5v9L6 9.5H3.5a1 1 0 0 1-1-1v-1a1 1 0 0 1 1-1H6l6.5-3Z" />
                </svg>
            );
        case "feature_update":
            return (
                <svg className="np-cat-glyph" viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M8 2.5v11M4 6.5 8 2.5l4 4" />
                </svg>
            );
        case "security_alert":
            return (
                <svg className="np-cat-glyph" viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M8 2.2 13 4v3.8c0 3-2.1 5.1-5 6-2.9-.9-5-3-5-6V4l5-1.8Z" />
                </svg>
            );
        case "maintenance":
            return (
                <svg className="np-cat-glyph" viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M10.8 3.2a2.8 2.8 0 0 0-3.5 3.5L3.2 10.8a1.2 1.2 0 1 0 1.7 1.7L9 8.4a2.8 2.8 0 0 0 3.5-3.5l-1.5 1.5-1.7-1.7 1.5-1.5Z" />
                </svg>
            );
        default:
            return (
                <svg className="np-cat-glyph" viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <circle cx="8" cy="8" r="5" />
                    <path d="M8 5.5v3M8 10.8h.01" />
                </svg>
            );
    }
}

export function stripMarkdownPreview(markdown: string | null | undefined): string {
    return String(markdown ?? "")
        .replace(/!\[[^\]]*]\([^)]*\)/g, "")
        .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
        .replace(/[`*_~>#]/g, "")
        .replace(/\s+/g, " ")
        .trim();
}

const CATEGORY_VALUES: NotificationCategory[] = [
    "system_announcement",
    "feature_update",
    "security_alert",
    "maintenance",
    "custom",
];

export function asNotificationCategory(value: string | null | undefined): NotificationCategory | null {
    return value && CATEGORY_VALUES.includes(value as NotificationCategory)
        ? (value as NotificationCategory)
        : null;
}

export interface NotificationPanelSizeInput {
    /** Panel top in rendered pixels (post transform). */
    renderedTop: number;
    /** Panel right edge in rendered pixels; it stays put while width changes. */
    renderedRight: number;
    /** Left edge of the host canvas in rendered pixels. */
    clipLeft: number;
    /** Bottom edge of the host canvas in rendered pixels. */
    clipBottom: number;
    /** The --ui-scale applied to .app-scale-layer. */
    uiScale: number;
    /** Height the detail view prefers when there is room. */
    preferredHeight: number;
}

/**
 * Size the dropdown from its fixed right edge back into the host canvas.
 * A percentage width would resolve against the tiny bell anchor and collapse,
 * and rects are transform-scaled, so rendered pixels must be divided by the
 * UI scale before they become CSS width/height.
 */
export function measureNotificationPanel(input: NotificationPanelSizeInput): { width: number; maxHeight: number } {
    const scale = Number.isFinite(input.uiScale) && input.uiScale > 0 ? input.uiScale : 1;
    const layoutPx = (rendered: number) => rendered / scale;
    const available = Math.floor(layoutPx(input.clipBottom - input.renderedTop) - 8);
    const widthBudget = Math.floor(layoutPx(input.renderedRight - input.clipLeft) - 16);
    return {
        width: widthBudget > 0 ? Math.min(400, widthBudget) : 400,
        maxHeight: available > 0 ? Math.min(input.preferredHeight, available) : input.preferredHeight,
    };
}

function formatRelativeTime(isoString: string, lang?: string): string {
    const now = Date.now();
    const then = new Date(isoString).getTime();
    if (isNaN(then)) return isoString;

    const diffMs = now - then;
    const diffMin = Math.floor(diffMs / 60000);
    const diffHour = Math.floor(diffMs / 3600000);
    const diffDay = Math.floor(diffMs / 86400000);

    if (diffMin < 1) return tailText(lang ?? "", "just now", "刚刚");
    if (diffMin < 60) return tailText(lang ?? "", `${diffMin}m ago`, `${diffMin}分钟前`);
    if (diffHour < 24) return tailText(lang ?? "", `${diffHour}h ago`, `${diffHour}小时前`);
    if (diffDay < 7) return tailText(lang ?? "", `${diffDay}d ago`, `${diffDay}天前`);

    const d = new Date(isoString);
    return `${d.getMonth() + 1}/${d.getDate()}`;
}

const NotificationItem: React.FC<NotificationItemProps> = React.memo(({
    notification,
    lang,
    onSelect,
    onMarkRead,
    onNotificationAction,
    onGroupInviteAction,
    groupInviteBusy = false,
    onShareOpen,
    onDigestOpen,
    shareOpenBusy = false,
    onHostTransfer,
    hostTransferBusy = false,
    onRemoteControl,
    remoteControlBusy = false,
    remoteControlDecided = "",
}) => {
    const meta = CATEGORY_META[notification.category] ?? CATEGORY_META.custom;
    const categoryLabel = tailText(lang ?? "", meta.labelEn, meta.labelZh);
    const priorityText =
        notification.priority === "urgent"
            ? localizeText(lang, "Urgent", "紧急", "緊急")
            : notification.priority === "important"
              ? localizeText(lang, "Important", "重要", "重要")
              : "";
    const text = pickNotificationText(lang, notification);
    const titleText = (text.title || "").trim();
    const contentPreview = notification.groupInviteId || notification.botCollabInviteId
        ? String(text.content || "").replace(/\s+/g, " ").trim()
        : stripMarkdownPreview(text.content || "");
    const hasDistinctPreview = Boolean(contentPreview) && contentPreview !== titleText;
    const hasMoreToRead = titleText.length > 28 || hasDistinctPreview;
    const shareToken = companionShareToken(notification);
    const hostTransferToken = companionHostTransferToken(notification);
    const isGroupDigest = isCompanionGroupDigestNotice(notification);
    const botCollabAcceptedResult = notification.source === BOT_COLLAB_RESULT_SOURCE
        && /已接受|accepted/i.test(`${notification.title} ${notification.content}`);
    const botCollabChatOpenable = notification.source === BOT_COLLAB_MESSAGE_SOURCE || botCollabAcceptedResult;
    const hasDeclarative = !isSpecializedActionSource(notification)
        && ((notification.actions?.length ?? 0) > 0 || notification.action_state?.status === "completed");
    const needsDecision = isActionableNotification(notification) && !remoteControlDecided;
    const canQuickMarkRead = Boolean(onMarkRead && !notification.is_read && !notification.groupInviteId && !notification.botCollabInviteId);

    const stopAndRun = (fn: () => void) => (e: React.MouseEvent) => {
        e.stopPropagation();
        fn();
    };

    const renderInlineQuickActions = () => {
        if (hasDeclarative && onNotificationAction) {
            return (
                <NotificationActionBar
                    notificationId={notification.id}
                    actions={notification.actions ?? []}
                    actionState={notification.action_state}
                    compact
                    lang={lang}
                    onExecute={async (action) => {
                        await onNotificationAction(notification.id, action);
                    }}
                />
            );
        }
        if (notification.groupInviteId && onGroupInviteAction) {
            const gid = notification.groupInviteId;
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--primary nact-btn--compact"
                        data-testid={`notification-quick-group-accept-${gid}`}
                        disabled={groupInviteBusy}
                        onClick={stopAndRun(() => onGroupInviteAction(gid, "accept"))}
                    >
                        {localizeText(lang, "Accept", "接受", "接受")}
                    </button>
                    <button
                        type="button"
                        className="nact-btn nact-btn--secondary nact-btn--compact"
                        data-testid={`notification-quick-group-decline-${gid}`}
                        disabled={groupInviteBusy}
                        onClick={stopAndRun(() => onGroupInviteAction(gid, "decline"))}
                    >
                        {localizeText(lang, "Decline", "拒绝", "拒絕")}
                    </button>
                </div>
            );
        }
        if (hostTransferToken && onHostTransfer) {
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--primary nact-btn--compact"
                        data-testid={`notification-quick-host-accept-${notification.id}`}
                        disabled={hostTransferBusy}
                        onClick={stopAndRun(() => onHostTransfer(hostTransferToken, "accept"))}
                    >
                        {localizeText(lang, "Accept", "接受", "接受")}
                    </button>
                    <button
                        type="button"
                        className="nact-btn nact-btn--secondary nact-btn--compact"
                        data-testid={`notification-quick-host-decline-${notification.id}`}
                        disabled={hostTransferBusy}
                        onClick={stopAndRun(() => onHostTransfer(hostTransferToken, "decline"))}
                    >
                        {localizeText(lang, "Decline", "拒绝", "拒絕")}
                    </button>
                </div>
            );
        }
        const effectiveRemoteDecided = remoteControlDecided
            || (notification.action_state?.status === "completed" ? notification.action_state.action_id : "");
        if (notification.source === "remote_control_invite" && notification.source_id && onRemoteControl) {
            if (effectiveRemoteDecided) {
                return (
                    <div className="nact-settled nact-settled--compact" onClick={(e) => e.stopPropagation()}>
                        {effectiveRemoteDecided === "accept"
                            ? localizeText(lang, "Accepted", "已接受", "已接受")
                            : effectiveRemoteDecided === "decline" || effectiveRemoteDecided === "reject"
                                ? localizeText(lang, "Declined", "已拒绝", "已拒絕")
                                : localizeText(lang, "Ignored", "已忽略", "已忽略")}
                    </div>
                );
            }
            const grantId = notification.source_id;
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--secondary nact-btn--compact"
                        data-testid={`notification-quick-remote-accept-view-${grantId}`}
                        disabled={remoteControlBusy}
                        onClick={stopAndRun(() => onRemoteControl(grantId, "accept", "view"))}
                    >
                        {localizeText(lang, "View only", "仅查看", "僅查看")}
                    </button>
                    <button
                        type="button"
                        className="nact-btn nact-btn--primary nact-btn--compact"
                        data-testid={`notification-quick-remote-accept-${grantId}`}
                        disabled={remoteControlBusy}
                        onClick={stopAndRun(() => onRemoteControl(grantId, "accept", "operate"))}
                    >
                        {localizeText(lang, "Full control", "全功能控制", "全功能控制")}
                    </button>
                    <button
                        type="button"
                        className="nact-btn nact-btn--secondary nact-btn--compact"
                        data-testid={`notification-quick-remote-decline-${grantId}`}
                        disabled={remoteControlBusy}
                        onClick={stopAndRun(() => onRemoteControl(grantId, "decline"))}
                    >
                        {localizeText(lang, "Decline", "拒绝", "拒絕")}
                    </button>
                </div>
            );
        }
        if (notification.source === "remote_control_notice" && notification.source_id && onRemoteControl) {
            if (effectiveRemoteDecided) {
                return (
                    <div className="nact-settled nact-settled--compact" onClick={(e) => e.stopPropagation()}>
                        {localizeText(lang, "Remote control ended", "已结束远控", "已結束遠控")}
                    </div>
                );
            }
            const grantId = notification.source_id;
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--danger nact-btn--compact"
                        data-testid={`notification-quick-remote-end-${grantId}`}
                        disabled={remoteControlBusy}
                        onClick={stopAndRun(() => onRemoteControl(grantId, "end"))}
                    >
                        {localizeText(lang, "End remote control", "结束远控", "結束遠控")}
                    </button>
                </div>
            );
        }
        if (shareToken && onShareOpen) {
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--primary nact-btn--compact"
                        data-testid={`notification-quick-share-open-${notification.id}`}
                        disabled={shareOpenBusy}
                        onClick={stopAndRun(() => onShareOpen(shareToken))}
                    >
                        {localizeText(lang, "Open", "打开", "開啟")}
                    </button>
                </div>
            );
        }
        if (isGroupDigest && onDigestOpen) {
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--primary nact-btn--compact"
                        data-testid={`notification-quick-digest-open-${notification.id}`}
                        disabled={shareOpenBusy}
                        onClick={stopAndRun(() => onDigestOpen())}
                    >
                        {localizeText(lang, "Confirm", "确认", "確認")}
                    </button>
                </div>
            );
        }
        if (botCollabChatOpenable) {
            return (
                <div className="np-quick-actions" onClick={(e) => e.stopPropagation()}>
                    <button
                        type="button"
                        className="nact-btn nact-btn--secondary nact-btn--compact"
                        data-testid={`notification-quick-collab-chat-${notification.id}`}
                        onClick={stopAndRun(() => openBotCollabChat())}
                    >
                        {localizeText(lang, "Open chat", "打开协作会话", "開啟協作會話")}
                    </button>
                </div>
            );
        }
        return null;
    };

    const quickActionsNode = renderInlineQuickActions();

    return (
        <div
            className={`notification-item-row${notification.is_read ? "" : " notification-item-row--unread"}${needsDecision ? " notification-item-row--actionable" : ""}`}
            data-testid={`notification-item-${notification.id}`}
            role="button"
            tabIndex={0}
            onClick={() => onSelect(notification)}
            onKeyDown={(e) => {
                if (e.target !== e.currentTarget) return;
                if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    onSelect(notification);
                }
            }}
        >
            <div className="np-head-row">
                <span className={`notification-cat-badge notification-cat--${notification.category}`}>
                    <CategoryGlyph category={notification.category} />
                    <span>{categoryLabel}</span>
                </span>

                {priorityText && (
                    <span className={`notification-priority notification-priority--${notification.priority}`}>
                        {priorityText}
                    </span>
                )}

                <span className="notification-item-time">
                    {formatRelativeTime(notification.created_at, lang)}
                </span>

                {canQuickMarkRead && (
                    <button
                        type="button"
                        className="np-item-markread"
                        data-testid={`notification-item-mark-read-${notification.id}`}
                        title={localizeText(lang, "Mark as read", "标为已读", "標為已讀")}
                        aria-label={localizeText(lang, "Mark as read", "标为已读", "標為已讀")}
                        onClick={stopAndRun(() => onMarkRead?.(notification.id))}
                    >
                        <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
                        </svg>
                    </button>
                )}

                {!notification.is_read && <span className="notification-unread-dot" aria-hidden="true" />}
            </div>

            <span className="notification-item-title">
                {titleText}
            </span>

            {hasDistinctPreview && (
                <span
                    data-testid={`notification-item-preview-${notification.id}`}
                    className="notification-item-preview"
                >
                    {contentPreview}
                </span>
            )}

            {quickActionsNode}

            {(needsDecision || hasMoreToRead) && (
                <span className="notification-item-more">
                    {needsDecision
                        ? localizeText(lang, "Open to respond", "打开处理", "打開處理")
                        : localizeText(lang, "View full notice", "查看全文", "查看全文")}
                </span>
            )}
        </div>
    );
});
NotificationItem.displayName = "NotificationItem";

const EMPTY_REMOTE_CONTROL_DECIDED: Record<string, string> = {};

export const NotificationPanel: React.FC<NotificationPanelProps> = React.memo(({
    notifications,
    categoryFilter,
    onCategoryChange,
    onMarkRead,
    onMarkAllRead,
    onSelectNotification,
    onClose,
    selectedNotification,
    onBackFromDetail,
    onNotificationAction,
    onGroupInviteAction,
    groupInviteBusy = false,
    groupInviteHold = "",
    groupInviteActionError = "",
    groupInviteListError = "",
    groupInviteError = "",
    onShareOpen,
    onDigestOpen,
    shareOpenBusy = false,
    shareOpenError = "",
    onHostTransfer,
    hostTransferBusy = false,
    hostTransferError = "",
    onRemoteControl,
    remoteControlBusy = false,
    remoteControlError = "",
    remoteControlDecided = EMPTY_REMOTE_CONTROL_DECIDED,
    ariaHidden = false,
    lang,
}) => {
    const panelRef = useRef<HTMLDivElement>(null);
    const listRef = useRef<HTMLDivElement>(null);
    const onCloseRef = useRef(onClose);
    const onBackRef = useRef(onBackFromDetail);
    const selectedRef = useRef(selectedNotification);
    const lastSelectedIdRef = useRef<string | null>(null);
    onCloseRef.current = onClose;
    onBackRef.current = onBackFromDetail;
    selectedRef.current = selectedNotification;
    if (selectedNotification?.id) {
        lastSelectedIdRef.current = selectedNotification.id;
    }

    const [unreadOnly, setUnreadOnly] = useState(false);
    const [actionableOnly, setActionableOnly] = useState(false);

    // Sync: selecting an explicit category exits actionable-only view.
    useEffect(() => {
        if (categoryFilter) setActionableOnly(false);
    }, [categoryFilter]);

    const {
        filteredNotifications,
        hasUnread,
        totalUnreadCount,
        actionableCount,
        categoryCounts,
    } = useMemo(() => {
        const invites: AdminNotification[] = [];
        const hub: AdminNotification[] = [];
        const counts: Record<NotificationCategory, number> = {
            system_announcement: 0,
            feature_update: 0,
            security_alert: 0,
            maintenance: 0,
            custom: 0,
        };
        let unreadHub = false;
        let unreadTotal = 0;
        let pendingActions = 0;

        for (const n of notifications) {
            if (!n.is_read) unreadTotal += 1;
            const decidedRemote = Boolean(n.source_id && remoteControlDecided[n.source_id]);
            const actionable = isActionableNotification(n) && !decidedRemote;
            if (actionable) pendingActions += 1;
            if (!n.groupInviteId && counts[n.category] !== undefined) {
                counts[n.category] += 1;
            }
            if (n.groupInviteId) {
                if (actionableOnly && !actionable) continue;
                invites.push(n);
            } else {
                if (!n.is_read) unreadHub = true;
                if (unreadOnly && n.is_read) continue;
                if (actionableOnly && !actionable) continue;
                if (!categoryFilter || n.category === categoryFilter) {
                    hub.push(n);
                }
            }
        }
        const filtered = invites.length === 0 ? hub : invites.concat(hub);
        return {
            filteredNotifications: filtered,
            hasUnread: unreadHub,
            totalUnreadCount: unreadTotal,
            actionableCount: pendingActions,
            categoryCounts: counts,
        };
    }, [notifications, categoryFilter, unreadOnly, actionableOnly, remoteControlDecided]);

    const inviteListError = groupInviteListError.trim();
    // A category with no matching rows still says that category is empty.
    // The invite-load error stays a banner, so it is not read as a category failure.
    const categoryMiss = Boolean(categoryFilter || unreadOnly || actionableOnly) && filteredNotifications.length === 0;
    const showInviteListErrorBanner = Boolean(inviteListError) && (filteredNotifications.length > 0 || categoryMiss);
    const emptyIsInviteError = Boolean(inviteListError) && !categoryFilter && !unreadOnly && !actionableOnly;
    const viewingDetail = Boolean(selectedNotification);
    const preferredHeight = viewingDetail ? 520 : 460;
    const [maxPanelHeight, setMaxPanelHeight] = useState(preferredHeight);
    // A percentage width would resolve against the bell anchor (a few dozen
    // pixels), not the title bar, and collapse the panel. Measure the host
    // canvas instead so the panel fits scaled windows.
    const [panelWidth, setPanelWidth] = useState(400);

    useEffect(() => {
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== "Escape") return;
            const active = document.activeElement;
            const focusInsidePanel = !active
                || active === document.body
                || Boolean(panelRef.current?.contains(active));
            if (focusInsidePanel) {
                event.preventDefault();
            }
            if (selectedRef.current) {
                (onBackRef.current ?? onCloseRef.current)();
                return;
            }
            onCloseRef.current();
        };
        const onPointerDown = (event: globalThis.MouseEvent) => {
            const target = event.target as Element | null;
            if (!target) return;
            if (panelRef.current?.contains(target)) return;
            if (target.closest?.("[data-notification-anchor='true']")) return;
            if (target.closest?.("[data-notification-toast='true']")) return;
            onCloseRef.current();
        };
        document.addEventListener("keydown", onKeyDown);
        document.addEventListener("mousedown", onPointerDown);
        return () => {
            document.removeEventListener("keydown", onKeyDown);
            document.removeEventListener("mousedown", onPointerDown);
        };
    }, []);

    useLayoutEffect(() => {
        const root = panelRef.current;
        if (!root) return;

        const measure = () => {
            // Do not fall back to offsetParent: the title bar is position:relative
            // and only 38px tall, which makes available space look empty.
            // Prefer the nearest ancestor that actually clips (the panel body has
            // overflow:hidden); the panel root is only the outer bound.
            const rootRect = root.getBoundingClientRect();
            const clip = root.closest("[data-testid='ai-panel-body']")
                ?? root.closest("[data-testid='ai-panel-root']");
            const clipRect = clip instanceof HTMLElement ? clip.getBoundingClientRect() : null;
            const { width, maxHeight } = measureNotificationPanel({
                renderedTop: rootRect.top,
                renderedRight: rootRect.right,
                clipLeft: clipRect ? clipRect.left : 0,
                clipBottom: clipRect ? clipRect.bottom : window.innerHeight,
                uiScale: Number.parseFloat(getComputedStyle(root).getPropertyValue("--ui-scale")),
                preferredHeight,
            });
            setPanelWidth(width);
            setMaxPanelHeight(maxHeight);
        };

        measure();
        const clip = root.closest("[data-testid='ai-panel-body']")
            ?? root.closest("[data-testid='ai-panel-root']");
        const observer = typeof ResizeObserver === "function" && clip instanceof HTMLElement
            ? new ResizeObserver(measure)
            : null;
        if (clip instanceof HTMLElement) observer?.observe(clip);
        window.addEventListener("resize", measure);
        return () => {
            observer?.disconnect();
            window.removeEventListener("resize", measure);
        };
    }, [preferredHeight, viewingDetail]);

    useEffect(() => {
        const root = panelRef.current;
        if (!root) return;
        if (ariaHidden) return;
        if (viewingDetail) {
            root.querySelector<HTMLElement>("[data-testid='notification-detail-back']")
                ?.focus({ preventScroll: true });
            return;
        }
        const lastId = lastSelectedIdRef.current;
        const escapedId = lastId && typeof CSS !== "undefined" && typeof CSS.escape === "function"
            ? CSS.escape(lastId)
            : lastId;
        const lastItem = escapedId
            ? root.querySelector<HTMLElement>(`[data-testid='notification-item-${escapedId}']`)
            : null;
        (lastItem ?? root).focus({ preventScroll: true });
    }, [ariaHidden, viewingDetail]);

    const handleListKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
        if (viewingDetail) return;
        if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
        const listEl = listRef.current;
        if (!listEl) return;
        const rows = Array.from(listEl.querySelectorAll<HTMLElement>(".notification-item-row"));
        if (rows.length === 0) return;
        const currentIdx = rows.findIndex((row) => row === document.activeElement || row.contains(document.activeElement));
        event.preventDefault();
        const nextIdx = event.key === "ArrowDown"
            ? (currentIdx + 1) % rows.length
            : (currentIdx <= 0 ? rows.length - 1 : currentIdx - 1);
        rows[nextIdx]?.focus();
    };

    const showUnreadToggle = notifications.length > 0 && (unreadOnly || (totalUnreadCount > 0 && totalUnreadCount < notifications.length));

    return (
        <div
            ref={panelRef}
            data-testid="notification-panel"
            role="dialog"
            aria-modal="false"
            aria-hidden={ariaHidden ? "true" : undefined}
            tabIndex={-1}
            aria-label={localizeText(lang, "Notifications", "通知", "通知")}
            className="notification-panel"
            style={{
                width: panelWidth,
                maxHeight: maxPanelHeight,
                height: viewingDetail ? maxPanelHeight : undefined,
            }}
            onKeyDown={handleListKeyDown}
            onClick={(e) => e.stopPropagation()}
        >
            {viewingDetail && selectedNotification ? (
                <NotificationDetail
                    notification={selectedNotification}
                    onBack={onBackFromDetail ?? onClose}
                    onClose={onClose}
                    lang={lang}
                    onNotificationAction={onNotificationAction}
                    onGroupInviteAction={selectedNotification.groupInviteId ? onGroupInviteAction : undefined}
                    groupInviteBusy={Boolean(selectedNotification.groupInviteId) && groupInviteBusy}
                    groupInviteHold={selectedNotification.groupInviteId ? groupInviteHold : ""}
                    groupInviteActionError={selectedNotification.groupInviteId ? groupInviteActionError : ""}
                    groupInviteError={selectedNotification.groupInviteId ? groupInviteError : ""}
                    onShareOpen={onShareOpen}
                    onDigestOpen={onDigestOpen}
                    shareOpenBusy={shareOpenBusy}
                    shareOpenError={shareOpenError}
                    onHostTransfer={onHostTransfer}
                    hostTransferBusy={hostTransferBusy}
                    hostTransferError={hostTransferError}
                    onRemoteControl={onRemoteControl}
                    remoteControlBusy={remoteControlBusy}
                    remoteControlError={remoteControlError}
                    remoteControlDecided={remoteControlDecided[selectedNotification.source_id || ""]}
                />
            ) : (
            <>
            <div className="notification-panel__head">
                <div className="notification-panel__title-group">
                    <span className="notification-panel__title">
                        {localizeText(lang, "Notifications", "通知", "通知")}
                    </span>
                    {totalUnreadCount > 0 && (
                        <span className="notification-panel__unread-pill" data-testid="notification-unread-badge">
                            {localizeText(lang, `${totalUnreadCount} unread`, `${totalUnreadCount} 未读`, `${totalUnreadCount} 未讀`)}
                        </span>
                    )}
                </div>
                <div className="notification-panel__head-actions">
                    {showUnreadToggle && (
                        <button
                            type="button"
                            data-testid="notification-unread-toggle"
                            aria-pressed={unreadOnly}
                            className="notification-panel__unread-toggle"
                            onClick={() => setUnreadOnly((prev) => !prev)}
                        >
                            {localizeText(lang, "Unread", "仅未读", "僅未讀")}
                        </button>
                    )}
                    <button
                        type="button"
                        data-testid="notification-panel-close"
                        onClick={onClose}
                        className="notification-panel__close"
                        aria-label={localizeText(lang, "Close", "关闭", "關閉")}
                    >
                        <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
                            <path d="M4 4l8 8M12 4l-8 8" />
                        </svg>
                    </button>
                </div>
            </div>

            <div
                data-testid="notification-category-filter"
                className="notification-panel__filters"
            >
                {ALL_CATEGORIES.map((cat) => {
                    const isActive = !actionableOnly && categoryFilter === cat;
                    const label =
                        cat === null
                            ? localizeText(lang, "All", "全部", "全部")
                            : tailText(lang ?? "", CATEGORY_META[cat].labelEn, CATEGORY_META[cat].labelZh);
                    const count = cat === null ? notifications.length : categoryCounts[cat];
                    return (
                        <button
                            key={cat ?? "all"}
                            type="button"
                            data-testid={`notification-filter-${cat ?? "all"}`}
                            data-category={cat ?? "all"}
                            aria-pressed={isActive}
                            onClick={() => {
                                setActionableOnly(false);
                                onCategoryChange(cat);
                            }}
                            className="notification-filter"
                        >
                            <span>{label}</span>
                            {count > 0 && <span className="notification-filter__count">{count}</span>}
                        </button>
                    );
                })}
                {actionableCount > 0 && (
                    <button
                        type="button"
                        data-testid="notification-filter-actionable"
                        data-category="actionable"
                        aria-pressed={actionableOnly}
                        onClick={() => {
                            const next = !actionableOnly;
                            setActionableOnly(next);
                            if (next && categoryFilter) onCategoryChange(null);
                        }}
                        className="notification-filter notification-filter--actionable"
                    >
                        <span className="notification-filter__dot" aria-hidden="true" />
                        <span>{localizeText(lang, "Action needed", "待处理", "待處理")}</span>
                        <span className="notification-filter__count">{actionableCount}</span>
                    </button>
                )}
            </div>

            <div
                ref={listRef}
                data-testid="notification-list"
                className="np-list"
            >
                {showInviteListErrorBanner ? (
                    <p className="np-invite-list-error" data-testid="notification-group-invite-list-error" role="status">{inviteListError}</p>
                ) : null}
                {groupInviteActionError.trim() ? (
                    <p className="np-invite-list-error" data-testid="notification-group-invite-action-error" role="status">{groupInviteActionError.trim()}</p>
                ) : null}
                {filteredNotifications.length === 0 ? (
                    <div
                        data-testid="notification-empty-state"
                        className="np-empty"
                    >
                        <span className="np-empty-icon"><IconBell size={22} /></span>
                        <span className={emptyIsInviteError ? "np-invite-list-error" : "np-empty-text"} data-testid={emptyIsInviteError ? "notification-group-invite-list-error" : undefined} role={emptyIsInviteError ? "status" : undefined}>
                            {emptyIsInviteError
                                ? inviteListError
                                : actionableOnly
                                    ? localizeText(lang, "All pending actions are handled", "暂无待处理通知", "暫無待處理通知")
                                    : unreadOnly
                                        ? localizeText(lang, "All caught up — no unread notifications", "没有未读通知", "沒有未讀通知")
                                        : categoryFilter
                                            ? localizeText(lang, "No notifications in this category", "该分类没有通知", "該分類沒有通知")
                                            : localizeText(lang, "No notifications", "没有通知", "沒有通知")}
                        </span>
                        {(categoryFilter || unreadOnly || actionableOnly) && !emptyIsInviteError ? (
                            <button
                                type="button"
                                className="np-empty-reset"
                                onClick={() => {
                                    setUnreadOnly(false);
                                    setActionableOnly(false);
                                    onCategoryChange(null);
                                }}
                            >
                                {localizeText(lang, "Show all notifications", "查看全部通知", "查看全部通知")}
                            </button>
                        ) : null}
                    </div>
                ) : (
                    filteredNotifications.map((notification) => (
                        <NotificationItem
                            key={notification.id}
                            notification={notification}
                            lang={lang}
                            onSelect={onSelectNotification}
                            onMarkRead={onMarkRead}
                            onNotificationAction={onNotificationAction}
                            onGroupInviteAction={onGroupInviteAction}
                            groupInviteBusy={groupInviteBusy}
                            onShareOpen={onShareOpen}
                            onDigestOpen={onDigestOpen}
                            shareOpenBusy={shareOpenBusy}
                            onHostTransfer={onHostTransfer}
                            hostTransferBusy={hostTransferBusy}
                            onRemoteControl={onRemoteControl}
                            remoteControlBusy={remoteControlBusy}
                            remoteControlDecided={remoteControlDecided[notification.source_id || ""]}
                        />
                    ))
                )}
            </div>

            <div className="notification-panel__footer">
                <span className="notification-panel__summary">
                    {actionableCount > 0
                        ? localizeText(lang, `${actionableCount} pending`, `${actionableCount} 条待处理`, `${actionableCount} 條待處理`)
                        : localizeText(lang, `${notifications.length} total`, `共 ${notifications.length} 条`, `共 ${notifications.length} 條`)}
                </span>
                <button
                    type="button"
                    data-testid="notification-mark-all-read"
                    onClick={onMarkAllRead}
                    disabled={!hasUnread}
                    className="notification-panel__markall"
                >
                    {localizeText(lang, "Mark all as read", "全部标为已读", "全部標為已讀")}
                </button>
            </div>
            </>
            )}
        </div>
    );
});
NotificationPanel.displayName = "NotificationPanel";

export default NotificationPanel;

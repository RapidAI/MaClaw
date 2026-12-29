import { memo } from "react";
import { IconRecord } from "./WorkbenchIcons";
import { localizeText } from "./aiAssistantI18n";
import { pickNotificationText } from "../../i18n/notificationLocale";
import { stripMarkdownPreview } from "./NotificationPanel";
import { NotificationActionBar } from "./NotificationActionBar";
import { isSpecializedActionSource, type NotificationActionSpec } from "./notificationActions";
import type { AdminNotification } from "./useNotifications";

/**
 * The urgent notice that shows while the bell is closed. Supports both quick
 * inline actions (for declarative actionable notices) and opening full detail.
 */
export const NotificationUrgentToast = memo(function NotificationUrgentToast({
    notification,
    lang,
    onDismiss,
    onOpen,
    onNotificationAction,
}: {
    notification: AdminNotification;
    lang: string;
    onDismiss: () => void;
    onOpen: () => void;
    onNotificationAction?: (notificationId: string, action: NotificationActionSpec) => Promise<unknown> | void;
}) {
    const text = pickNotificationText(lang, notification);
    const showQuickActions = Boolean(
        onNotificationAction
        && !isSpecializedActionSource(notification)
        && ((notification.actions?.length ?? 0) > 0 || notification.action_state?.status === "completed"),
    );

    return (
        <div
            data-testid="notification-urgent-toast"
            data-notification-toast="true"
            role="status"
            aria-live="assertive"
            className="notification-toast"
        >
            <div className="notification-toast__head">
                <span className="notification-toast__label">
                    <IconRecord size={12} className="notification-toast__glyph" />
                    {localizeText(lang, "Urgent Notification", "紧急通知", "緊急通知")}
                </span>
                <button
                    type="button"
                    onClick={onDismiss}
                    className="notification-toast__close"
                    aria-label={localizeText(lang, "Dismiss", "关闭", "關閉")}
                >
                    <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
                        <path d="M4 4l8 8M12 4l-8 8" />
                    </svg>
                </button>
            </div>
            <button
                type="button"
                data-testid="notification-urgent-toast-open"
                onClick={onOpen}
                className="notification-toast__open"
            >
                <span className="notification-toast__title">{text.title}</span>
                <span className="notification-toast__preview">
                    {stripMarkdownPreview(text.content)}
                </span>
                <span className="notification-toast__cta">
                    {localizeText(lang, "View full notice", "查看全文", "查看全文")}
                    <span className="notification-toast__cta-arrow" aria-hidden="true">→</span>
                </span>
            </button>
            {showQuickActions && onNotificationAction ? (
                <div className="notification-toast__actions">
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
                </div>
            ) : null}
        </div>
    );
});

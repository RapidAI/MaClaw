import React, { useEffect, useState } from "react";
import { localizeText } from "../../i18n";
import {
    actionStyleClass,
    formatActionStateLabel,
    type NotificationActionSpec,
    type NotificationActionState,
} from "./notificationActions";

export interface NotificationActionBarProps {
    notificationId: string;
    actions: NotificationActionSpec[];
    actionState?: NotificationActionState;
    onExecute: (action: NotificationActionSpec) => Promise<void> | void;
    compact?: boolean;
    disabled?: boolean;
    lang?: string;
}

/**
 * NotificationActionBar — unified cross-client action renderer.
 *
 * Renders server-declared NotificationActionSpec buttons with:
 * - Semantic button hierarchy (primary / secondary / danger / ghost)
 * - Optional inline two-step confirmation (when confirm_text is set)
 * - Per-action busy state & accessible error feedback
 * - Cross-client settled status pill (when actionState.status === "completed")
 */
export const NotificationActionBar: React.FC<NotificationActionBarProps> = React.memo(({
    notificationId,
    actions,
    actionState,
    onExecute,
    compact = false,
    disabled = false,
    lang,
}) => {
    const [busyActionId, setBusyActionId] = useState<string>("");
    const [confirmingAction, setConfirmingAction] = useState<NotificationActionSpec | null>(null);
    const [errorText, setErrorText] = useState<string>("");

    useEffect(() => {
        setBusyActionId("");
        setConfirmingAction(null);
        setErrorText("");
    }, [notificationId]);

    if (actionState && actionState.status === "completed") {
        return (
            <div
                className={`nact-settled${compact ? " nact-settled--compact" : ""}`}
                data-testid={`notification-action-settled-${notificationId}`}
                role="status"
                onClick={(e) => e.stopPropagation()}
            >
                <svg className="nact-settled-icon" viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
                </svg>
                <span>{formatActionStateLabel(actionState, lang)}</span>
            </div>
        );
    }

    if (!actions || actions.length === 0) {
        return null;
    }

    const isBusy = Boolean(busyActionId) || disabled;

    const runAction = async (action: NotificationActionSpec) => {
        if (isBusy) return;
        setBusyActionId(action.id);
        setErrorText("");
        try {
            await onExecute(action);
            setConfirmingAction(null);
        } catch (err) {
            const raw = err instanceof Error
                ? err.message
                : typeof err === "string"
                    ? err
                    : "";
            setErrorText(raw.trim() || localizeText(lang, "Action failed. Please try again.", "操作失败，请稍后重试", "操作失敗，請稍後重試"));
        } finally {
            setBusyActionId("");
        }
    };

    const handleButtonClick = (e: React.MouseEvent, action: NotificationActionSpec) => {
        e.stopPropagation();
        if (isBusy) return;
        if (action.confirm_text && confirmingAction?.id !== action.id) {
            setConfirmingAction(action);
            setErrorText("");
            return;
        }
        void runAction(action);
    };

    return (
        <div
            className={`nact-bar${compact ? " nact-bar--compact" : ""}`}
            data-testid={`notification-actions-${notificationId}`}
            onClick={(e) => e.stopPropagation()}
        >
            {confirmingAction ? (
                <div className="nact-confirm" data-testid={`notification-action-confirm-${notificationId}`}>
                    <span className="nact-confirm__text">{confirmingAction.confirm_text}</span>
                    <div className="nact-confirm__btns">
                        <button
                            type="button"
                            className={`nact-btn ${actionStyleClass(confirmingAction.style)}`}
                            data-testid={`notification-action-confirm-yes-${confirmingAction.id}`}
                            disabled={isBusy}
                            aria-busy={busyActionId === confirmingAction.id}
                            onClick={(e) => {
                                e.stopPropagation();
                                void runAction(confirmingAction);
                            }}
                        >
                            {busyActionId === confirmingAction.id
                                ? localizeText(lang, "Working…", "处理中…", "處理中…")
                                : localizeText(lang, "Confirm", "确认", "確認")}
                        </button>
                        <button
                            type="button"
                            className="nact-btn nact-btn--ghost"
                            data-testid={`notification-action-confirm-cancel-${confirmingAction.id}`}
                            disabled={isBusy}
                            onClick={(e) => {
                                e.stopPropagation();
                                setConfirmingAction(null);
                            }}
                        >
                            {localizeText(lang, "Cancel", "取消", "取消")}
                        </button>
                    </div>
                </div>
            ) : (
                <div className="nact-row">
                    {actions.map((action) => (
                        <button
                            key={action.id}
                            type="button"
                            className={`nact-btn ${actionStyleClass(action.style)}${compact ? " nact-btn--compact" : ""}`}
                            data-testid={`notification-action-${notificationId}-${action.id}`}
                            disabled={isBusy}
                            aria-busy={busyActionId === action.id}
                            onClick={(e) => handleButtonClick(e, action)}
                        >
                            {busyActionId === action.id
                                ? localizeText(lang, "Working…", "处理中…", "處理中…")
                                : action.label}
                        </button>
                    ))}
                </div>
            )}
            {errorText ? (
                <p className="nact-error" data-testid={`notification-action-error-${notificationId}`} role="alert">
                    {errorText}
                </p>
            ) : null}
        </div>
    );
});
NotificationActionBar.displayName = "NotificationActionBar";

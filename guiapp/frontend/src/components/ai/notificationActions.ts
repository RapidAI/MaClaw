import { BrowserOpenURL } from "../../../wailsjs/runtime";
import { localizeText } from "../../i18n";
import { companionHostTransferToken, companionShareToken, isCompanionGroupDigestNotice } from "./AssistantTitleBarNotifications.companionShare";
import { BOT_COLLAB_MESSAGE_SOURCE, BOT_COLLAB_RESULT_SOURCE } from "../bots/collab/botCollabChat";

// ---------------------------------------------------------------------------
// Unified cross-client notification action protocol types
// ---------------------------------------------------------------------------

export type NotificationActionStyle = "primary" | "secondary" | "danger" | "ghost";
export type NotificationActionKind = "callback" | "open_url" | "nav" | "client_event";

export interface NotificationActionSpec {
    id: string;
    label: string;
    style?: NotificationActionStyle;
    kind?: NotificationActionKind;
    target?: string;
    confirm_text?: string;
    sort_order?: number;
}

export interface NotificationActionState {
    action_id: string;
    status: "completed" | "failed" | string;
    result_message?: string;
    acted_by?: string;
    acted_at?: string;
}

export interface NotificationActionResult {
    ok: boolean;
    notification_id: string;
    action_state?: NotificationActionState;
    revoked?: boolean;
    followup_target?: string;
}

export interface ActionableNotificationLike {
    id: string;
    title?: string;
    content?: string;
    source?: string;
    source_id?: string;
    groupInviteId?: string;
    botCollabInviteId?: string;
    actions?: NotificationActionSpec[];
    action_state?: NotificationActionState;
}

// ---------------------------------------------------------------------------
// Normalizers (accept both snake_case Hub JSON and PascalCase Wails bindings)
// ---------------------------------------------------------------------------

function asStr(v: unknown): string {
    return typeof v === "string" ? v : "";
}

export function normalizeNotificationActions(raw: unknown): NotificationActionSpec[] | undefined {
    if (!Array.isArray(raw) || raw.length === 0) return undefined;
    const out: NotificationActionSpec[] = [];
    for (const item of raw) {
        if (!item || typeof item !== "object") continue;
        const rec = item as Record<string, unknown>;
        const id = (asStr(rec.id) || asStr(rec.ID)).trim();
        const label = (asStr(rec.label) || asStr(rec.Label)).trim();
        if (!id || !label) continue;
        const styleRaw = (asStr(rec.style) || asStr(rec.Style)).trim() as NotificationActionStyle;
        const kindRaw = (asStr(rec.kind) || asStr(rec.Kind)).trim() as NotificationActionKind;
        const target = (asStr(rec.target) || asStr(rec.Target)).trim() || undefined;
        const confirmText = (asStr(rec.confirm_text) || asStr(rec.ConfirmText)).trim() || undefined;
        const sortRaw = rec.sort_order ?? rec.SortOrder;
        const sortOrder = typeof sortRaw === "number" && Number.isFinite(sortRaw) ? sortRaw : undefined;
        out.push({
            id,
            label,
            style: styleRaw || "secondary",
            kind: kindRaw || "callback",
            target,
            confirm_text: confirmText,
            sort_order: sortOrder,
        });
    }
    if (out.length === 0) return undefined;
    out.sort((a, b) => (a.sort_order ?? 0) - (b.sort_order ?? 0));
    return out;
}

export function normalizeNotificationActionState(raw: unknown): NotificationActionState | undefined {
    if (!raw || typeof raw !== "object") return undefined;
    const rec = raw as Record<string, unknown>;
    const actionId = (asStr(rec.action_id) || asStr(rec.ActionID)).trim();
    if (!actionId) return undefined;
    return {
        action_id: actionId,
        status: (asStr(rec.status) || asStr(rec.Status)).trim() || "completed",
        result_message: (asStr(rec.result_message) || asStr(rec.ResultMessage)).trim() || undefined,
        acted_by: (asStr(rec.acted_by) || asStr(rec.ActedBy)).trim() || undefined,
        acted_at: (asStr(rec.acted_at) || asStr(rec.ActedAt)).trim() || undefined,
    };
}

export function notificationActionsEqual(
    a?: readonly NotificationActionSpec[],
    b?: readonly NotificationActionSpec[],
): boolean {
    if (a === b) return true;
    const lenA = a?.length ?? 0;
    const lenB = b?.length ?? 0;
    if (lenA !== lenB) return false;
    if (!a || !b) return true;
    for (let i = 0; i < lenA; i += 1) {
        if (
            a[i].id !== b[i].id
            || a[i].label !== b[i].label
            || a[i].style !== b[i].style
            || a[i].kind !== b[i].kind
            || a[i].target !== b[i].target
            || a[i].confirm_text !== b[i].confirm_text
        ) {
            return false;
        }
    }
    return true;
}

export function notificationActionStateEqual(
    a?: NotificationActionState,
    b?: NotificationActionState,
): boolean {
    if (a === b) return true;
    if (!a || !b) return false;
    return (
        a.action_id === b.action_id
        && a.status === b.status
        && a.result_message === b.result_message
        && a.acted_by === b.acted_by
        && a.acted_at === b.acted_at
    );
}

// ---------------------------------------------------------------------------
// Classification & capabilities
// ---------------------------------------------------------------------------

/** Returns true if this notification uses a specialized legacy/subsystem handler. */
export function isSpecializedActionSource(notification: ActionableNotificationLike): boolean {
    if (notification.groupInviteId || notification.botCollabInviteId) return true;
    if (companionShareToken(notification as never)) return true;
    if (companionHostTransferToken(notification as never)) return true;
    if (isCompanionGroupDigestNotice(notification as never)) return true;
    const src = String(notification.source || "").trim();
    if (
        src === "remote_control_invite"
        || src === "remote_control_notice"
        || src === "agent_share_request"
        || src === BOT_COLLAB_MESSAGE_SOURCE
    ) {
        return true;
    }
    if (
        src === BOT_COLLAB_RESULT_SOURCE
        && /已接受|accepted/i.test(`${notification.title ?? ""} ${notification.content ?? ""}`)
    ) {
        return true;
    }
    return false;
}

/**
 * Returns true when a notification requires user confirmation/decision or exposes
 * interactive actions that have not yet been settled.
 */
export function isActionableNotification(notification: ActionableNotificationLike): boolean {
    if (notification.action_state?.status === "completed") return false;
    if (notification.groupInviteId || notification.botCollabInviteId) return true;
    if (companionHostTransferToken(notification as never)) return true;
    if (isCompanionGroupDigestNotice(notification as never)) return true;
    const src = String(notification.source || "").trim();
    if (
        src === "remote_control_invite"
        || src === "remote_control_notice"
        || src === "agent_share_request"
    ) {
        return true;
    }
    if (!isSpecializedActionSource(notification) && (notification.actions?.length ?? 0) > 0) {
        return true;
    }
    return false;
}

/**
 * Returns true if the notification has any interactive button (including quick-open
 * notices like companion_share or bot_collab_message, plus all decision notices).
 */
export function hasAnyNotificationAction(notification: ActionableNotificationLike): boolean {
    if (isActionableNotification(notification)) return true;
    if (companionShareToken(notification as never)) return true;
    const src = String(notification.source || "").trim();
    if (src === BOT_COLLAB_MESSAGE_SOURCE) return true;
    if (
        src === BOT_COLLAB_RESULT_SOURCE
        && /已接受|accepted/i.test(`${notification.title ?? ""} ${notification.content ?? ""}`)
    ) {
        return true;
    }
    return (notification.actions?.length ?? 0) > 0;
}

/** Maps an action style to the unified notification button CSS modifier class. */
export function actionStyleClass(style?: NotificationActionStyle): string {
    switch (style) {
        case "primary":
            return "nact-btn--primary";
        case "danger":
            return "nact-btn--danger";
        case "ghost":
            return "nact-btn--ghost";
        default:
            return "nact-btn--secondary";
    }
}

/** Human-readable label for a settled NotificationActionState. */
export function formatActionStateLabel(state: NotificationActionState, lang?: string): string {
    if (state.result_message) return state.result_message;
    switch (state.action_id) {
        case "accept":
        case "approve":
        case "confirm":
            return localizeText(lang, "Confirmed", "已确认", "已確認");
        case "decline":
        case "reject":
            return localizeText(lang, "Declined", "已拒绝", "已拒絕");
        case "ignore":
        case "dismiss":
            return localizeText(lang, "Ignored", "已忽略", "已忽略");
        case "end":
        case "revoke":
            return localizeText(lang, "Ended", "已结束", "已結束");
        default:
            return localizeText(lang, "Completed", "已处理", "已處理");
    }
}

// ---------------------------------------------------------------------------
// Unified Go binding executor
// ---------------------------------------------------------------------------

function getExecuteActionBinding(): ((id: string, actionId: string, params: Record<string, unknown>) => Promise<NotificationActionResult>) | null {
    const app = (window as unknown as {
        go?: { main?: { App?: Record<string, unknown> } };
    }).go?.main?.App;
    const fn = app?.ExecuteNotificationAction;
    return typeof fn === "function"
        ? (fn as (id: string, actionId: string, params: Record<string, unknown>) => Promise<NotificationActionResult>)
        : null;
}

/**
 * Executes a declarative notification action across clients:
 * - `open_url`: safely opens an http(s) URL in the system browser
 * - `nav`: dispatches a canonical `maclaw:nav` navigation event
 * - `client_event`: dispatches a named `maclaw:notification-action` CustomEvent
 * - `callback` (default): invokes `App.ExecuteNotificationAction` -> Hub API
 */
export async function dispatchDeclarativeNotificationAction(
    notificationId: string,
    action: NotificationActionSpec,
    params: Record<string, unknown> = {},
    lang?: string,
): Promise<NotificationActionResult | null> {
    const kind = action.kind || "callback";
    if (kind === "open_url") {
        const target = (action.target || "").trim();
        if (/^https?:\/\//i.test(target)) {
            BrowserOpenURL(target);
        }
        return null;
    }
    if (kind === "nav") {
        const target = (action.target || "").trim();
        if (target) {
            window.dispatchEvent(new CustomEvent("maclaw:notification-nav", {
                detail: { notificationId, actionId: action.id, target },
            }));
        }
        return null;
    }
    if (kind === "client_event") {
        window.dispatchEvent(new CustomEvent("maclaw:notification-action", {
            detail: { notificationId, actionId: action.id, target: action.target || "", params },
        }));
        return null;
    }

    const binding = getExecuteActionBinding();
    if (!binding) {
        throw new Error(localizeText(lang, "Action service is not ready", "通知操作服务尚未就绪", "通知操作服務尚未就緒"));
    }
    const res = await binding(notificationId, action.id, params);
    const followup = (res?.followup_target || "").trim();
    if (followup) {
        if (/^https?:\/\//i.test(followup)) {
            BrowserOpenURL(followup);
        } else if (/^maclaw:\/\/nav/i.test(followup)) {
            window.dispatchEvent(new CustomEvent("maclaw:notification-nav", {
                detail: { notificationId, actionId: action.id, target: followup },
            }));
        }
    }
    return res ?? null;
}

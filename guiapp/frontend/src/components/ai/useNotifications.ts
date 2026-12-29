import { useState, useEffect, useCallback, useRef } from "react";
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import { normalizeNotificationLocales, type NotificationLocaleCopy } from "../../i18n/notificationLocale";
import {
  dispatchDeclarativeNotificationAction,
  normalizeNotificationActions,
  normalizeNotificationActionState,
  notificationActionsEqual,
  notificationActionStateEqual,
  type NotificationActionResult,
  type NotificationActionSpec,
  type NotificationActionState,
} from "./notificationActions";

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

/**
 * AdminNotification mirrors the ClientNotification struct from the Go backend.
 */
export interface AdminNotification {
  id: string;
  title: string;
  content: string; // Markdown
  category:
    | "system_announcement"
    | "feature_update"
    | "security_alert"
    | "maintenance"
    | "custom";
  priority: "normal" | "important" | "urgent";
  is_read: boolean;
  created_at: string; // ISO8601
  /** Set for a reading-group invite merged into the bell. Not a Hub notice id. */
  groupInviteId?: string;
  /** Set for a 友好用户 collaboration invite merged into the bell. */
  botCollabInviteId?: string;
  /** Hub subsystem that raised this notice, e.g. "companion_group_invite". */
  source?: string;
  /** Identifier of the raising record within that subsystem. */
  source_id?: string;
  /** Language the admin wrote. Display picks locales for the current UI language. */
  source_lang?: string;
  locales?: Record<string, NotificationLocaleCopy | undefined>;
  /** Unified declarative actions declared by Hub for cross-client interaction. */
  actions?: NotificationActionSpec[];
  /** Settled action outcome synced across all connected clients. */
  action_state?: NotificationActionState;
}

interface NotificationState {
  notifications: AdminNotification[];
  unreadCount: number;
  panelOpen: boolean;
  categoryFilter: string | null;
}

export interface UseNotificationsReturn extends NotificationState {
  /** Badge display count: min(unreadCount, 10) */
  displayCount: number;
  /** Whether the bell icon should animate (unreadCount > 0) */
  shouldAnimate: boolean;
  /** Toggle the notification panel open/closed */
  togglePanel: () => void;
  /** Set category filter (null = show all) */
  setCategoryFilter: (category: string | null) => void;
  /** Mark a single notification as read */
  markRead: (notificationId: string) => void;
  /** Mark all notifications as read */
  markAllRead: () => void;
  /** Execute a declarative notification action via the unified Hub endpoint */
  executeAction: (
    notificationId: string,
    action: NotificationActionSpec,
    params?: Record<string, unknown>,
    lang?: string,
  ) => Promise<NotificationActionResult | null>;
  /** The latest urgent notification for toast display (consumed once read) */
  urgentToast: AdminNotification | null;
  /** Dismiss the urgent toast */
  dismissUrgentToast: () => void;
}

// ---------------------------------------------------------------------------
// Go Binding Wrappers
// ---------------------------------------------------------------------------

/**
 * Calls the Go binding `App.GetUnreadNotifications()`.
 * Returns the cached unread notification list from the backend.
 */
function getAppBinding(name: string): ((...args: any[]) => Promise<any>) | null {
  const appBindings = (window as any)?.go?.main?.App as
    | Record<string, ((...args: any[]) => Promise<any>) | undefined>
    | undefined;
  const binding = appBindings?.[name];
  return typeof binding === "function" ? binding : null;
}

function callGetUnreadNotifications(): Promise<AdminNotification[]> {
  const binding = getAppBinding("GetUnreadNotifications");
  return binding ? binding() : Promise.resolve([]);
}

/**
 * Calls the Go binding `App.GetUnreadCount()`.
 */
function callGetUnreadCount(): Promise<number> {
  const binding = getAppBinding("GetUnreadCount");
  return binding ? binding() : Promise.resolve(0);
}

/**
 * Calls the Go binding `App.MarkNotificationRead(notificationID)`.
 */
function callMarkNotificationRead(notificationID: string): Promise<void> {
  const binding = getAppBinding("MarkNotificationRead");
  return binding ? binding(notificationID) : Promise.resolve();
}

/**
 * Calls the Go binding `App.MarkAllNotificationsRead()`.
 */
function callMarkAllNotificationsRead(): Promise<void> {
  const binding = getAppBinding("MarkAllNotificationsRead");
  return binding ? binding() : Promise.resolve();
}

function asString(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function asNotificationId(value: unknown): string {
  if (typeof value === "string") return value;
  if (value && typeof value === "object") {
    const raw = value as { id?: unknown; ID?: unknown };
    return asString(raw.id) || asString(raw.ID);
  }
  return "";
}

function normalizeNotification(raw: unknown): AdminNotification | null {
  if (!raw || typeof raw !== "object") return null;
  const record = raw as Record<string, unknown>;
  const id = asString(record.id) || asString(record.ID);
  if (!id) return null;
  const category = asString(record.category) || asString(record.Category) || "custom";
  const priority = asString(record.priority) || asString(record.Priority) || "normal";
  return {
    id,
    title: asString(record.title) || asString(record.Title),
    content: asString(record.content) || asString(record.Content),
    category: category as AdminNotification["category"],
    priority: priority as AdminNotification["priority"],
    is_read: Boolean(record.is_read ?? record.IsRead),
    created_at: asString(record.created_at) || asString(record.CreatedAt),
    source: asString(record.source) || asString(record.Source) || undefined,
    source_id: asString(record.source_id) || asString(record.SourceID) || undefined,
    source_lang: asString(record.source_lang) || asString(record.SourceLang) || undefined,
    locales: normalizeNotificationLocales(record.locales ?? record.Locales),
    actions: normalizeNotificationActions(record.actions ?? record.Actions),
    action_state: normalizeNotificationActionState(record.action_state ?? record.ActionState),
  };
}

const EMPTY_NOTIFICATIONS: AdminNotification[] = [];

function notificationsEqual(a: readonly AdminNotification[], b: readonly AdminNotification[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const left = a[i];
    const right = b[i];
    if (left === right) continue;
    if (
      left.id !== right.id
      || left.is_read !== right.is_read
      || left.title !== right.title
      || left.content !== right.content
      || left.category !== right.category
      || left.priority !== right.priority
      || left.created_at !== right.created_at
      || left.source !== right.source
      || left.source_id !== right.source_id
      || left.source_lang !== right.source_lang
      || !notificationActionsEqual(left.actions, right.actions)
      || !notificationActionStateEqual(left.action_state, right.action_state)
    ) {
      return false;
    }
  }
  return true;
}

function normalizeNotificationList(raw: unknown): AdminNotification[] {
  if (!Array.isArray(raw) || raw.length === 0) return EMPTY_NOTIFICATIONS;
  const list: AdminNotification[] = [];
  for (const item of raw) {
    const notice = normalizeNotification(item);
    if (notice) list.push(notice);
  }
  return list.length === 0 ? EMPTY_NOTIFICATIONS : list;
}

// syncGeneration reads the cache generation attached to notification:sync.
// A missing value still applies: tests and older events send the list alone.
function syncGeneration(value: unknown): number | null {
  if (typeof value !== "number" || !Number.isFinite(value)) return null;
  return value;
}

// ---------------------------------------------------------------------------
// Shared unread-count mirror
// ---------------------------------------------------------------------------

// The notification state is per-hook-instance (the single hidden host in the
// assistant panel). UI outside that host — the sidebar status bell — badges
// off this module-level mirror instead of mounting a second hook instance,
// which would double the Wails event subscriptions and the initial load.
let sharedUnreadCount = 0;
const sharedUnreadSubscribers = new Set<(count: number) => void>();

/** Subscribe to the mirrored unread count. Fires immediately with the current value. */
export function subscribeSharedUnreadCount(listener: (count: number) => void): () => void {
  listener(sharedUnreadCount);
  sharedUnreadSubscribers.add(listener);
  return () => { sharedUnreadSubscribers.delete(listener); };
}

/** Publish an unread count to the mirror (no-op when unchanged). */
export function publishSharedUnreadCount(count: number): void {
  const next = Math.max(0, Math.round(Number(count) || 0));
  if (next === sharedUnreadCount) return;
  sharedUnreadCount = next;
  sharedUnreadSubscribers.forEach((listener) => listener(next));
}

/** The sidebar status bell's badge: the mirrored unread count. */
export function useSharedUnreadCount(): number {
  const [count, setCount] = useState(sharedUnreadCount);
  useEffect(() => subscribeSharedUnreadCount(setCount), []);
  return count;
}

// ---------------------------------------------------------------------------
// Hook
// ---------------------------------------------------------------------------

/**
 * useNotifications — state management hook for the notification system.
 *
 * Listens to backend events:
 * - `notification:new` — a new notification was pushed
 * - `notification:revoke` — a notification was revoked (removed)
 * - `notification:sync` — bulk sync after reconnect (replaces list)
 * - `notification:urgent-toast` — an urgent notification requiring toast display
 *
 * On mount, loads unread notifications from the Go backend cache.
 *
 * Validates: Requirements FR-4
 */
export function useNotifications(): UseNotificationsReturn {
  const [state, setState] = useState<NotificationState>({
    notifications: EMPTY_NOTIFICATIONS,
    unreadCount: 0,
    panelOpen: false,
    categoryFilter: null,
  });

  const [urgentToast, setUrgentToast] = useState<AdminNotification | null>(
    null
  );

  // Ref to track whether initial load has been performed.
  const initialLoadDone = useRef(false);
  // Avoid clobbering the shared unread-count mirror with the initial 0 before
  // the first backend read or live sync/event settles (e.g. mounting MBot's host).
  const hasSyncedRef = useRef(false);
  // Ref to track mount state — prevents setState on unmounted component.
  const mountedRef = useRef(true);
  // The first GetUnreadNotifications is in flight at mount. A sync that lands
  // first is the cache; applying the older read afterwards would put rows back.
  const syncToken = useRef(0);
  // Each sync carries the cache generation from the moment that list was
  // copied. An older copy must not cover a click that published a newer one.
  const syncGen = useRef(0);
  // new and revoke during that read are newer than the snapshot. Their ids are
  // merged back, and a revoked id is not taken from the snapshot.
  const loadToken = useRef(0);
  const revokedIds = useRef(new Set<string>());

  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  // -------------------------------------------------------------------------
  // Initial load
  // -------------------------------------------------------------------------

  const loadUnread = useCallback(async () => {
    const syncAtStart = syncToken.current;
    const loadAtStart = loadToken.current;
    try {
      const notifications = await callGetUnreadNotifications();
      if (!mountedRef.current) return;
      // A full sync replaced the list while this read was in flight. The sync
      // list wins. Unioning this snapshot back in would restore revoked rows.
      if (syncToken.current !== syncAtStart) return;
      hasSyncedRef.current = true;
      const list = normalizeNotificationList(notifications);
      setState((prev) => {
        if (syncToken.current !== syncAtStart) return prev;
        const revoked = revokedIds.current;
        let next = list.filter((item) => !revoked.has(item.id));
        if (loadToken.current !== loadAtStart) {
          const liveById = new Map(prev.notifications.map((item) => [item.id, item]));
          next = next.map((item) => liveById.get(item.id) ?? item);
          const seen = new Set(next.map((item) => item.id));
          const extras = prev.notifications.filter(
            (item) => !seen.has(item.id) && !revoked.has(item.id),
          );
          next = [...extras, ...next].slice(0, 10);
        }
        // The cache is empty on a fresh window. Replacing the initial empty
        // state with another empty list only re-renders the bell.
        if (next.length === 0 && prev.notifications.length === 0 && prev.unreadCount === 0) {
          publishSharedUnreadCount(0);
          return prev;
        }
        const unreadCount = next.filter((item) => !item.is_read).length;
        return { ...prev, notifications: next, unreadCount };
      });
    } catch (err) {
      // Silently fail — backend may not be ready yet. Will sync on next event.
      console.warn("[useNotifications] loadUnread failed:", err);
    }
  }, []);

  // -------------------------------------------------------------------------
  // Event handlers
  // -------------------------------------------------------------------------

  const handleNew = useCallback((notification: AdminNotification) => {
    const notice = normalizeNotification(notification);
    if (!notice) return;
    hasSyncedRef.current = true;
    loadToken.current += 1;
    revokedIds.current.delete(notice.id);
    setState((prev) => {
      // Deduplicate
      const filtered = prev.notifications.filter(
        (n) => n.id !== notice.id
      );
      // Prepend (newest first), cap at 10
      const updated = [notice, ...filtered].slice(0, 10);
      const unreadCount = updated.filter((n) => !n.is_read).length;
      return { ...prev, notifications: updated, unreadCount };
    });
  }, []);

  const handleRevoke = useCallback((notificationId: unknown) => {
    const id = asNotificationId(notificationId);
    if (!id) return;
    hasSyncedRef.current = true;
    loadToken.current += 1;
    revokedIds.current.add(id);
    setState((prev) => {
      const updated = prev.notifications.filter((n) => n.id !== id);
      if (updated.length === prev.notifications.length) return prev;
      const nextList = updated.length === 0 ? EMPTY_NOTIFICATIONS : updated;
      const unreadCount = nextList.filter((n) => !n.is_read).length;
      return { ...prev, notifications: nextList, unreadCount };
    });
    setUrgentToast((prev) => (prev?.id === id ? null : prev));
  }, []);

  const handleSync = useCallback((notifications: AdminNotification[], generation?: unknown) => {
    const gen = syncGeneration(generation);
    if (gen != null && gen < syncGen.current) return;
    if (gen != null) syncGen.current = gen;
    hasSyncedRef.current = true;
    syncToken.current += 1;
    const list = normalizeNotificationList(notifications);
    const capped = list.length === 0 ? EMPTY_NOTIFICATIONS : (list.length > 10 ? list.slice(0, 10) : list);
    const unreadCount = capped.filter((n) => !n.is_read).length;
    setState((prev) => {
      if (prev.unreadCount === unreadCount && notificationsEqual(prev.notifications, capped)) {
        return prev;
      }
      return {
        ...prev,
        notifications: capped,
        unreadCount,
      };
    });
    setUrgentToast((prev) =>
      prev && !capped.some((item) => item.id === prev.id) ? null : prev
    );
  }, []);

  const handleUpdate = useCallback((notification: AdminNotification) => {
    const notice = normalizeNotification(notification);
    if (!notice) return;
    hasSyncedRef.current = true;
    loadToken.current += 1;
    setState((prev) => {
      let matched = false;
      const updated = prev.notifications.map((n) => {
        if (n.id !== notice.id) return n;
        matched = true;
        return {
          ...n,
          ...notice,
          actions: notice.actions ?? n.actions,
          action_state: notice.action_state ?? n.action_state,
        };
      });
      if (!matched) return prev;
      const unreadCount = updated.filter((n) => !n.is_read).length;
      return { ...prev, notifications: updated, unreadCount };
    });
    setUrgentToast((prev) => {
      if (!prev || prev.id !== notice.id) return prev;
      if (notice.action_state?.status === "completed" || notice.is_read) return null;
      return { ...prev, ...notice };
    });
  }, []);

  const handleUrgentToast = useCallback((notification: AdminNotification) => {
    const notice = normalizeNotification(notification);
    if (!notice) return;
    setUrgentToast(notice);
  }, []);

  // -------------------------------------------------------------------------
  // Event subscriptions
  // -------------------------------------------------------------------------

  useEffect(() => {
    const unsub1 = EventsOn("notification:new", handleNew);
    const unsub2 = EventsOn("notification:revoke", handleRevoke);
    const unsub3 = EventsOn("notification:sync", handleSync);
    const unsub4 = EventsOn("notification:urgent-toast", handleUrgentToast);
    const unsub5 = EventsOn("notification:update", handleUpdate);

    return () => {
      if (typeof unsub1 === "function") unsub1();
      else EventsOff("notification:new");

      if (typeof unsub2 === "function") unsub2();
      else EventsOff("notification:revoke");

      if (typeof unsub3 === "function") unsub3();
      else EventsOff("notification:sync");

      if (typeof unsub4 === "function") unsub4();
      else EventsOff("notification:urgent-toast");

      if (typeof unsub5 === "function") unsub5();
      else EventsOff("notification:update");
    };
  }, [handleNew, handleRevoke, handleSync, handleUrgentToast, handleUpdate]);

  // Subscribe first, then read the cache. A sync that arrives while that read
  // is in flight is then visible to this hook and wins over the older snapshot.
  useEffect(() => {
    if (initialLoadDone.current) return;
    initialLoadDone.current = true;

    loadUnread();
  }, [loadUnread]);

  // -------------------------------------------------------------------------
  // Actions
  // -------------------------------------------------------------------------

  const togglePanel = useCallback(() => {
    setState((prev) => ({ ...prev, panelOpen: !prev.panelOpen }));
  }, []);

  const setCategoryFilter = useCallback((category: string | null) => {
    setState((prev) => (prev.categoryFilter === category ? prev : { ...prev, categoryFilter: category }));
  }, []);

  const markRead = useCallback((notificationId: string) => {
    if (!notificationId) return;

    // Optimistic local update
    setState((prev) => {
      let changed = false;
      const updated = prev.notifications.map((n) => {
        if (n.id === notificationId && !n.is_read) {
          changed = true;
          return { ...n, is_read: true };
        }
        return n;
      });
      if (!changed) return prev;
      const unreadCount = updated.filter((n) => !n.is_read).length;
      return { ...prev, notifications: updated, unreadCount };
    });

    // Call backend (fire-and-forget with error logging)
    callMarkNotificationRead(notificationId).catch((err) => {
      console.warn("[useNotifications] markRead failed:", err);
    });
    setUrgentToast((prev) => (prev?.id === notificationId ? null : prev));
  }, []);

  const markAllRead = useCallback(() => {
    // Optimistic local update
    setState((prev) => {
      if (prev.unreadCount === 0 && prev.notifications.every((n) => n.is_read)) return prev;
      const updated = prev.notifications.map((n) => (
        n.is_read ? n : { ...n, is_read: true }
      ));
      return { ...prev, notifications: updated, unreadCount: 0 };
    });

    // Call backend
    callMarkAllNotificationsRead().catch((err) => {
      console.warn("[useNotifications] markAllRead failed:", err);
    });
    setUrgentToast(null);
  }, []);

  const executeAction = useCallback(async (
    notificationId: string,
    action: NotificationActionSpec,
    params: Record<string, unknown> = {},
    lang?: string,
  ): Promise<NotificationActionResult | null> => {
    const res = await dispatchDeclarativeNotificationAction(notificationId, action, params, lang);
    if (!res) {
      // Local open_url / nav / client_event still marks the notice read.
      markRead(notificationId);
      return null;
    }
    if (res.revoked) {
      handleRevoke(notificationId);
      return res;
    }
    const nextState = normalizeNotificationActionState(res.action_state);
    if (nextState) {
      setState((prev) => {
        let changed = false;
        const updated = prev.notifications.map((n) => {
          if (n.id !== notificationId) return n;
          changed = true;
          return { ...n, is_read: true, action_state: nextState };
        });
        if (!changed) return prev;
        const unreadCount = updated.filter((n) => !n.is_read).length;
        return { ...prev, notifications: updated, unreadCount };
      });
    }
    setUrgentToast((prev) => (prev?.id === notificationId ? null : prev));
    return res;
  }, [handleRevoke, markRead]);

  const dismissUrgentToast = useCallback(() => {
    setUrgentToast(null);
  }, []);

  // -------------------------------------------------------------------------
  // Derived values
  // -------------------------------------------------------------------------

  // Mirror the unread count to the shared store so UI outside this host
  // (the sidebar status bell) badges without a second hook instance.
  useEffect(() => {
    if (!hasSyncedRef.current) return;
    publishSharedUnreadCount(state.unreadCount);
  }, [state.unreadCount]);

  const displayCount = Math.min(state.unreadCount, 10);
  const shouldAnimate = state.unreadCount > 0;

  return {
    ...state,
    displayCount,
    shouldAnimate,
    togglePanel,
    setCategoryFilter,
    markRead,
    markAllRead,
    executeAction,
    urgentToast,
    dismissUrgentToast,
  };
}

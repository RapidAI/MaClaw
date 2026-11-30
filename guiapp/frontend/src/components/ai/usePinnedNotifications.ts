import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { normalizeNotificationLocales, type NotificationLocaleCopy } from "../../i18n/notificationLocale";
import {
  bannerRetired,
  bannerWakeDelay,
  nextBannerWakeAt,
  normalizeBannerCycle,
  normalizeBannerRepeat,
  type BannerCycle,
  type BannerRepeat,
} from "./pinnedBannerSchedule";

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

/**
 * PinnedMessage mirrors the Go backend PinnedNotification struct. The Hub
 * orders the list permanent-pin first, then the latest three regular pins.
 */
export interface PinnedMessage {
  id: string;
  title: string;
  content: string;
  link_url: string;
  button_text: string;
  pinned_forever: boolean;
  /** once retires the banner after the button. many leaves it up. Missing means many. */
  display_repeat: BannerRepeat;
  /** Empty retires a once-banner forever. A period brings it back at the next local boundary. */
  display_cycle: BannerCycle;
  created_at: string;
  source_lang?: string;
  locales?: Record<string, NotificationLocaleCopy | undefined>;
}

function asString(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function normalizePinnedMessage(raw: unknown): PinnedMessage | null {
  if (!raw || typeof raw !== "object") return null;
  const record = raw as Record<string, unknown>;
  const id = asString(record.id) || asString(record.ID);
  if (!id) return null;
  return {
    id,
    title: asString(record.title) || asString(record.Title),
    content: asString(record.content) || asString(record.Content),
    link_url: asString(record.link_url) || asString(record.LinkURL),
    button_text: asString(record.button_text) || asString(record.ButtonText),
    pinned_forever: Boolean(record.pinned_forever ?? record.PinnedForever),
    display_repeat: normalizeBannerRepeat(record.display_repeat ?? record.DisplayRepeat),
    display_cycle: normalizeBannerCycle(record.display_cycle ?? record.DisplayCycle),
    created_at: asString(record.created_at) || asString(record.CreatedAt),
    source_lang: asString(record.source_lang) || asString(record.SourceLang) || undefined,
    locales: normalizeNotificationLocales(record.locales ?? record.Locales),
  };
}

function normalizePinnedList(raw: unknown): PinnedMessage[] {
  if (!Array.isArray(raw)) return [];
  const list: PinnedMessage[] = [];
  for (const item of raw) {
    const message = normalizePinnedMessage(item);
    if (message) list.push(message);
  }
  return list;
}

function getAppBinding(name: string): ((...args: any[]) => Promise<any>) | null {
  const appBindings = (window as any)?.go?.main?.App as
    | Record<string, ((...args: any[]) => Promise<any>) | undefined>
    | undefined;
  const binding = appBindings?.[name];
  return typeof binding === "function" ? binding : null;
}

// ---------------------------------------------------------------------------
// Session dismissal — in-memory only by design: closing the banner hides it
// until the app restarts, while a pinned message published later in the same
// session (a new id) still pops up.
// ---------------------------------------------------------------------------

const sessionDismissedIds = new Set<string>();

function dismissAllForSession(ids: string[]): void {
  for (const id of ids) sessionDismissedIds.add(id);
}

function normalizeAcks(raw: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (!Array.isArray(raw)) return out;
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const record = item as Record<string, unknown>;
    const id = asString(record.notification_id) || asString(record.NotificationID);
    const clickedAt = asString(record.clicked_at) || asString(record.ClickedAt);
    if (id && clickedAt) out[id] = clickedAt;
  }
  return out;
}

function filterVisible(
  messages: PinnedMessage[],
  acks: Record<string, string>,
  now: Date,
  acksReady: boolean,
): PinnedMessage[] {
  return messages.filter((message) => {
    if (sessionDismissedIds.has(message.id)) return false;
    // A once-banner stays hidden until the local press record has loaded,
    // so a retired card does not flash on startup.
    if (!acksReady && message.display_repeat === "once") return false;
    return !bannerRetired(message, acks[message.id], now);
  });
}

// ---------------------------------------------------------------------------
// Hook
// ---------------------------------------------------------------------------

/**
 * usePinnedNotifications — state for the sidebar floating banner.
 *
 * Loads the cached list from the Go backend on mount, then follows the
 * `notification:pinned` event that PullPinnedNotifications publishes after
 * every reconnect / pinned push / revoke.
 */
export function usePinnedNotifications(): {
  messages: PinnedMessage[];
  /** Messages still visible for this session (dismissed ones removed). */
  visibleMessages: PinnedMessage[];
  /** Dismiss every currently visible message until the app restarts. */
  dismissAll: () => void;
  /**
   * Records the action-button press of a once-banner. Resolves after the
   * press is stored. A many-banner is a no-op. A failed store rejects and
   * leaves the banner up.
   */
  acknowledge: (id: string) => Promise<void>;
} {
  const [messages, setMessages] = useState<PinnedMessage[]>([]);
  const [acks, setAcks] = useState<Record<string, string>>({});
  const [acksReady, setAcksReady] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [dismissalEpoch, setDismissalEpoch] = useState(0);
  const mountedRef = useRef(true);
  const messagesRef = useRef(messages);
  messagesRef.current = messages;
  // The `notification:pinned` event is always newer than the mount-time
  // binding read (the cache it reads may predate a revoke that just landed).
  // Once an event arrives, the stale binding resolution must not overwrite it.
  const eventSeenRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  useEffect(() => {
    const unsubscribe = EventsOn("notification:pinned", (payload: unknown) => {
      if (!mountedRef.current) return;
      eventSeenRef.current = true;
      setMessages(normalizePinnedList(payload));
    });
    return () => {
      if (typeof unsubscribe === "function") unsubscribe();
    };
  }, []);

  useEffect(() => {
    const binding = getAppBinding("GetPinnedNotifications");
    if (!binding) return;
    binding()
      .then((raw: unknown) => {
        if (!mountedRef.current || eventSeenRef.current) return;
        const list = normalizePinnedList(raw);
        if (list.length > 0) setMessages(list);
      })
      .catch(() => { /* backend not ready yet; the event will refresh it */ });
  }, []);

  useEffect(() => {
    const binding = getAppBinding("GetPinnedBannerAcks");
    if (!binding) {
      setAcksReady(true);
      return;
    }
    binding()
      .then((raw: unknown) => {
        if (!mountedRef.current) return;
        setAcks(normalizeAcks(raw));
        setAcksReady(true);
      })
      .catch(() => {
        // A failed read must not hide banners the person has not dismissed.
        if (!mountedRef.current) return;
        setAcksReady(true);
      });
  }, []);

  useEffect(() => {
    if (!acksReady) return;
    const now = new Date(nowMs);
    const delay = bannerWakeDelay(nextBannerWakeAt(messages, acks, now), now);
    if (delay == null) return;
    const timer = window.setTimeout(() => setNowMs(Date.now()), delay);
    return () => window.clearTimeout(timer);
  }, [acks, acksReady, messages, nowMs]);

  const dismissAll = useCallback(() => {
    dismissAllForSession(messages.map((message) => message.id));
    setDismissalEpoch((epoch) => epoch + 1);
  }, [messages]);

  const acknowledge = useCallback(async (id: string) => {
    const message = messagesRef.current.find((item) => item.id === id);
    if (!message || message.display_repeat !== "once") return;
    const binding = getAppBinding("AckPinnedBanner");
    if (!binding) throw new Error("pinned banner ack is unavailable");
    await binding(id);
    if (!mountedRef.current) return;
    setAcks((prev) => ({ ...prev, [id]: new Date().toISOString() }));
  }, []);

  const visibleMessages = useMemo(
    // dismissalEpoch invalidates the memo after every dismissal. The
    // dismissed ids live in a module set, not in React state.
    () => filterVisible(messages, acks, new Date(nowMs), acksReady),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [messages, acks, acksReady, nowMs, dismissalEpoch],
  );

  return { messages, visibleMessages, dismissAll, acknowledge };
}

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { normalizeNotificationLocales, type NotificationLocaleCopy } from "../../i18n/notificationLocale";
import {
  bannerClickLimit,
  bannerRetired,
  bannerWakeDelay,
  nextBannerWakeAt,
  normalizeBannerCycle,
  normalizeBannerRepeat,
  periodKey,
  type BannerAck,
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
  /** once retires the banner after one press. many retires it after display_limit presses. Missing means many. */
  display_repeat: BannerRepeat;
  /** Empty retires a finished count forever. A period starts the count over at the next local boundary. */
  display_cycle: BannerCycle;
  /** Presses that retire a many-banner. Once is 1. Zero is a legacy many that stays up. */
  display_limit: number;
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
  const display_repeat = normalizeBannerRepeat(record.display_repeat ?? record.DisplayRepeat);
  const display_cycle = normalizeBannerCycle(record.display_cycle ?? record.DisplayCycle);
  return {
    id,
    title: asString(record.title) || asString(record.Title),
    content: asString(record.content) || asString(record.Content),
    link_url: asString(record.link_url) || asString(record.LinkURL),
    button_text: asString(record.button_text) || asString(record.ButtonText),
    pinned_forever: Boolean(record.pinned_forever ?? record.PinnedForever),
    display_repeat,
    display_cycle,
    display_limit: bannerClickLimit({
      display_repeat,
      display_limit: Number(record.display_limit ?? record.DisplayLimit),
    }),
    created_at: asString(record.created_at) || asString(record.CreatedAt),
    source_lang: asString(record.source_lang) || asString(record.SourceLang) || undefined,
    locales: normalizeNotificationLocales(record.locales ?? record.Locales),
  };
}

const EMPTY_PINNED_MESSAGES: PinnedMessage[] = [];
const EMPTY_ACKS: Record<string, BannerAck> = {};

function localesEqual(
  a?: Record<string, NotificationLocaleCopy | undefined>,
  b?: Record<string, NotificationLocaleCopy | undefined>,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  for (const key of keysA) {
    const va = a[key];
    const vb = b[key];
    if (va === vb) continue;
    if (!va || !vb) return false;
    if (va.title !== vb.title || va.content !== vb.content || va.button_text !== vb.button_text) {
      return false;
    }
  }
  return true;
}

function pinnedMessagesEqual(a: PinnedMessage[], b: PinnedMessage[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const ma = a[i];
    const mb = b[i];
    if (ma === mb) continue;
    if (
      ma.id !== mb.id
      || ma.title !== mb.title
      || ma.content !== mb.content
      || ma.link_url !== mb.link_url
      || ma.button_text !== mb.button_text
      || ma.pinned_forever !== mb.pinned_forever
      || ma.display_repeat !== mb.display_repeat
      || ma.display_cycle !== mb.display_cycle
      || ma.display_limit !== mb.display_limit
      || ma.created_at !== mb.created_at
      || ma.source_lang !== mb.source_lang
      || !localesEqual(ma.locales, mb.locales)
    ) {
      return false;
    }
  }
  return true;
}

function normalizePinnedList(raw: unknown): PinnedMessage[] {
  if (!Array.isArray(raw) || raw.length === 0) return EMPTY_PINNED_MESSAGES;
  const list: PinnedMessage[] = [];
  for (const item of raw) {
    const message = normalizePinnedMessage(item);
    if (message) list.push(message);
  }
  return list.length === 0 ? EMPTY_PINNED_MESSAGES : list;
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

const SESSION_DISMISSED_LIMIT = 512;
const sessionDismissedIds = new Set<string>();

function rememberSessionDismissedId(id: string): void {
  if (!id) return;
  sessionDismissedIds.delete(id);
  sessionDismissedIds.add(id);
  // Session-only dismissals still live for the app lifetime; bound the set so
  // repeated dismissals across pinned pushes cannot grow without limit.
  while (sessionDismissedIds.size > SESSION_DISMISSED_LIMIT) {
    const oldest = sessionDismissedIds.values().next().value;
    if (oldest === undefined) break;
    sessionDismissedIds.delete(oldest);
  }
}

function dismissAllForSession(ids: string[]): void {
  for (const id of ids) rememberSessionDismissedId(id);
}

function normalizeAcks(raw: unknown): Record<string, BannerAck> {
  const out: Record<string, BannerAck> = {};
  if (!Array.isArray(raw)) return out;
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const record = item as Record<string, unknown>;
    const id = asString(record.notification_id) || asString(record.NotificationID);
    const clickedAt = asString(record.clicked_at) || asString(record.ClickedAt);
    const countRaw = record.click_count ?? record.ClickCount;
    let count = typeof countRaw === "number" ? countRaw : Number(countRaw);
    if (!Number.isFinite(count) || count < 1) count = clickedAt ? 1 : 0;
    if (!id || count < 1) continue;
    out[id] = {
      count: Math.floor(count),
      periodKey: asString(record.period_key) || asString(record.PeriodKey),
      clickedAt,
    };
  }
  return out;
}

function filterVisible(
  messages: PinnedMessage[],
  acks: Record<string, BannerAck>,
  now: Date,
  acksReady: boolean,
): PinnedMessage[] {
  return messages.filter((message) => {
    if (sessionDismissedIds.has(message.id)) return false;
    // A banner that can retire stays hidden until the local press record
    // has loaded, so a finished count does not flash on startup.
    if (!acksReady && bannerClickLimit(message) > 0) return false;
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
   * Records one action-button press. Resolves after the press is stored.
   * A legacy many-banner with no count is a no-op. A failed store rejects
   * and leaves the banner up.
   */
  acknowledge: (id: string) => Promise<void>;
} {
  const [messages, setMessages] = useState<PinnedMessage[]>(EMPTY_PINNED_MESSAGES);
  const [acks, setAcks] = useState<Record<string, BannerAck>>(EMPTY_ACKS);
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
      const next = normalizePinnedList(payload);
      setMessages((prev) => (pinnedMessagesEqual(prev, next) ? prev : next));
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
        if (list.length > 0) {
          setMessages((prev) => (pinnedMessagesEqual(prev, list) ? prev : list));
        }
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
        const next = normalizeAcks(raw);
        if (Object.keys(next).length > 0) setAcks(next);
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
    // The wake is measured from the actual clock. nowMs is only the last
    // render tick; using it here misses a banner retired after that tick
    // has fallen into the previous period, and then nothing reschedules.
    const now = new Date();
    const delay = bannerWakeDelay(nextBannerWakeAt(messages, acks, now), now);
    if (delay == null) return;
    const timer = window.setTimeout(() => setNowMs(Date.now()), delay);
    return () => window.clearTimeout(timer);
  }, [acks, acksReady, messages, nowMs]);

  const dismissAll = useCallback(() => {
    const current = messagesRef.current;
    if (current.length === 0) return;
    dismissAllForSession(current.map((message) => message.id));
    setDismissalEpoch((epoch) => epoch + 1);
  }, []);

  const acknowledge = useCallback(async (id: string) => {
    const message = messagesRef.current.find((item) => item.id === id);
    if (!message || bannerClickLimit(message) <= 0) return;
    const binding = getAppBinding("AckPinnedBanner");
    if (!binding) throw new Error("pinned banner ack is unavailable");
    const period = periodKey(message.display_cycle, new Date());
    const stored = await binding(id, period);
    if (!mountedRef.current) return;
    setAcks((prev) => {
      const parsed = normalizeAcks([stored])[id];
      if (parsed) return { ...prev, [id]: parsed };
      const previous = prev[id];
      const same = !!previous && previous.periodKey === period;
      return {
        ...prev,
        [id]: {
          count: same ? previous.count + 1 : 1,
          periodKey: period,
          clickedAt: new Date().toISOString(),
        },
      };
    });
  }, []);

  const visibleMessages = useMemo(
    // dismissalEpoch invalidates the memo after every dismissal. The
    // dismissed ids live in a module set, not in React state. nowMs is the
    // boundary tick: retirement itself uses the actual clock, so a click
    // after midnight still hides when the tick is in the previous period.
    () => filterVisible(messages, acks, new Date(), acksReady),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [messages, acks, acksReady, nowMs, dismissalEpoch],
  );

  return useMemo(
    () => ({ messages, visibleMessages, dismissAll, acknowledge }),
    [messages, visibleMessages, dismissAll, acknowledge],
  );
}

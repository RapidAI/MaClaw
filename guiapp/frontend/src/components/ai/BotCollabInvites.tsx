import { useEffect, useMemo, useSyncExternalStore } from "react";
import { startVisibleInterval } from "../../utils/visibleInterval";
import { localizeText } from "./aiAssistantI18n";
import type { AdminNotification } from "./useNotifications";

export const BOT_COLLAB_INVITE_SOURCE = "bot_collab_invite";

export type BotCollabInvite = {
    id: string;
    fromContact: string;
    toContact: string;
    createdAt: string;
};

export type BotCollabBotOption = {
    id: string;
    name: string;
};

type Store = { invites: BotCollabInvite[] };

let store: Store = { invites: [] };
const listeners = new Set<() => void>();
let pollers = 0;
let stopPollTimer: (() => void) | null = null;
let focusBound = false;
let epoch = 0;
let flight = 0;
let lastFocusRefreshAt = 0;
let langRef = { current: "zh" };

function sameBotCollabInvites(a: BotCollabInvite[], b: BotCollabInvite[]): boolean {
    if (a === b) return true;
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i += 1) {
        if (
            a[i].id !== b[i].id
            || a[i].fromContact !== b[i].fromContact
            || a[i].toContact !== b[i].toContact
            || a[i].createdAt !== b[i].createdAt
        ) {
            return false;
        }
    }
    return true;
}

function emit() {
    listeners.forEach((listener) => listener());
}

function publish(next: Store) {
    if (sameBotCollabInvites(next.invites, store.invites)) return;
    store = next;
    emit();
}

function subscribe(listener: () => void) {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
        if (listeners.size === 0 && pollers === 0) {
            epoch += 1;
            flight += 1;
            lastFocusRefreshAt = 0;
            store = { invites: [] };
        }
    };
}

function getSnapshot(): Store {
    return store;
}

function appBinding(name: string): ((...args: unknown[]) => Promise<unknown>) | null {
    const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const binding = app?.[name];
    return typeof binding === "function" ? binding as (...args: unknown[]) => Promise<unknown> : null;
}

function readInvites(raw: unknown): BotCollabInvite[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: BotCollabInvite[] = [];
    const seen = new Set<string>();
    for (const item of list) {
        if (!item || typeof item !== "object") continue;
        const row = item as Record<string, unknown>;
        const id = String(row.id ?? row.ID ?? "").trim();
        if (!id || seen.has(id)) continue;
        seen.add(id);
        out.push({
            id,
            fromContact: String(row.from_contact ?? row.FromContact ?? "").trim(),
            toContact: String(row.to_contact ?? row.ToContact ?? "").trim(),
            createdAt: String(row.created_at ?? row.CreatedAt ?? "").trim(),
        });
    }
    out.sort((a, b) => (a.createdAt === b.createdAt ? a.id.localeCompare(b.id) : a.createdAt < b.createdAt ? 1 : -1));
    return out;
}

export async function refreshBotCollabInvites(): Promise<void> {
    const seen = epoch;
    const ticket = ++flight;
    const list = appBinding("ListBotCollabInvites");
    if (!list) return;
    try {
        const next = readInvites(await list());
        if (seen !== epoch || ticket !== flight) return;
        publish({ invites: next });
    } catch {
        // Keep the invitations already shown; a failed poll is not an empty inbox.
    }
}

function requestFocusRefresh() {
    const now = Date.now();
    if (now - lastFocusRefreshAt < 750) return;
    lastFocusRefreshAt = now;
    void refreshBotCollabInvites();
}

function onWindowFocus() {
    requestFocusRefresh();
}

function startPolling() {
    if (!stopPollTimer) {
        stopPollTimer = startVisibleInterval(requestFocusRefresh, 60_000);
    }
    if (!focusBound) {
        window.addEventListener("focus", onWindowFocus);
        focusBound = true;
    }
}

function stopPolling() {
    if (stopPollTimer) {
        stopPollTimer();
        stopPollTimer = null;
    }
    if (focusBound) {
        window.removeEventListener("focus", onWindowFocus);
        focusBound = false;
    }
}

export async function listBotCollabBots(): Promise<BotCollabBotOption[]> {
    const fn = appBinding("ListBotCollabBots");
    if (!fn) return [];
    const raw = await fn();
    const list = Array.isArray(raw) ? raw : [];
    const out: BotCollabBotOption[] = [];
    for (const item of list) {
        if (!item || typeof item !== "object") continue;
        const row = item as Record<string, unknown>;
        const id = String(row.id ?? row.ID ?? "").trim();
        if (!id) continue;
        out.push({ id, name: String(row.name ?? row.Name ?? "").trim() || id });
    }
    return out;
}

export async function respondBotCollabInvite(
    inviteId: string,
    action: "accept" | "reject" | "ignore",
    botIds: string[] = [],
    permissions: string[] = ["send", "delegate"],
): Promise<void> {
    const withPerms = appBinding("RespondBotCollabInviteWithPermissions");
    if (withPerms) {
        const normalized = permissions.includes("send") ? permissions : ["send", ...permissions];
        await withPerms(inviteId, action, botIds, normalized);
        await refreshBotCollabInvites();
        return;
    }
    const fn = appBinding("RespondBotCollabInvite");
    if (!fn) throw new Error(localizeText(langRef.current, "Collaboration is not ready", "协作功能尚未就绪", "協作功能尚未就緒"));
    await fn(inviteId, action, botIds);
    await refreshBotCollabInvites();
}

function describeInvite(invite: BotCollabInvite, lang: string): AdminNotification {
    const from = invite.fromContact || localizeText(lang, "A user", "一位用户", "一位使用者");
    const createdAt = Date.parse(invite.createdAt);
    return {
        id: `bot-collab:${invite.id}`,
        botCollabInviteId: invite.id,
        title: localizeText(lang, "Collaboration invitation", "协作邀请", "協作邀請"),
        content: localizeText(
            lang,
            `${from} invited you as a friendly user. Accept and choose which MBots can collaborate.`,
            `${from} 邀请你成为友好用户。接受后可选择哪几个 MBot 参与协作；参与协作的 MBot 只能在本次协作内通信，不能转发给未被邀请的 MBot。`,
            `${from} 邀請你成為友好使用者。接受後可選擇哪幾個 MBot 參與協作；參與協作的 MBot 只能在本次協作內通訊，不能轉發給未被邀請的 MBot。`,
        ),
        category: "custom",
        priority: "important",
        is_read: false,
        created_at: Number.isNaN(createdAt) || !invite.createdAt ? new Date().toISOString() : new Date(createdAt).toISOString(),
    };
}

export function botCollabNoticeInviteID(notice: AdminNotification): string {
    if (notice.source !== BOT_COLLAB_INVITE_SOURCE) return "";
    return String(notice.source_id || "").split(":")[0].trim();
}

export function useBotCollabInvites(active: boolean, lang: string) {
    langRef.current = lang || "zh";
    const snapshot = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
    const currentLang = langRef.current;
    useEffect(() => {
        if (!active) return;
        pollers += 1;
        startPolling();
        void refreshBotCollabInvites();
        return () => {
            pollers = Math.max(0, pollers - 1);
            if (pollers === 0) stopPolling();
        };
    }, [active]);
    const notices = useMemo(
        () => snapshot.invites.map((invite) => describeInvite(invite, currentLang)),
        [snapshot.invites, currentLang],
    );
    return { invites: snapshot.invites, notices };
}

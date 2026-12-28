// 友好用户协作会话：GUI 桌面端读取/发送 /api/v1/bot-collab 的线程消息。
// 绑定走 Wails 动态注入的 window.go.main.App（与 BotCollabInvites 同一模式），
// 所以不需要生成 App.js 包装即可调用，但后端方法必须存在于 *App 上。

export type BotCollabThread = {
    id: string;
    inviteId: string;
    botId: string;
    direction: "outgoing" | "incoming";
    contact: string;
    title: string;
    lastMessage: string;
    lastActivityAt: string;
};

export type BotCollabMessage = {
    id: string;
    seq: number;
    role: string;
    content: string;
    at: string;
};

export type BotCollabThreadPage = {
    entries: BotCollabMessage[];
    next: number;
};

export type BotCollabChatApi = {
    threads: () => Promise<BotCollabThread[]>;
    messages: (inviteId: string, botId: string, after: number) => Promise<BotCollabThreadPage>;
    send: (inviteId: string, botId: string, direction: "outgoing" | "incoming", text: string, clientMessageId: string) => Promise<void>;
    /** Tells the Hub the viewer has read one thread up to seenAt. */
    markRead?: (inviteId: string, botId: string, seenAt: string) => Promise<void>;
};

export const BOT_COLLAB_CHAT_OPEN_EVENT = "maclaw:open-bot-collab-chat";
export const BOT_COLLAB_MESSAGE_SOURCE = "bot_collab_message";
export const BOT_COLLAB_RESULT_SOURCE = "bot_collab_result";

export type BotCollabChatOpenDetail = {
    inviteId?: string;
    botId?: string;
    pseudoId?: string;
};

function appBinding(name: string): ((...args: unknown[]) => Promise<unknown>) | null {
    const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const binding = app?.[name];
    return typeof binding === "function" ? binding as (...args: unknown[]) => Promise<unknown> : null;
}

function textOf(value: unknown): string {
    return typeof value === "string" ? value.trim() : "";
}

function readThread(raw: unknown): BotCollabThread | null {
    if (!raw || typeof raw !== "object") return null;
    const row = raw as Record<string, unknown>;
    const id = textOf(row.id ?? row.ID);
    const inviteId = textOf(row.invite_id ?? row.InviteId ?? row.InviteID);
    const botId = textOf(row.bot_id ?? row.BotId ?? row.BotID);
    if (!id || !inviteId || !botId) return null;
    const direction = textOf(row.direction ?? row.Direction).toLowerCase() === "incoming" ? "incoming" : "outgoing";
    return {
        id,
        inviteId,
        botId,
        direction,
        contact: textOf(row.contact ?? row.Contact),
        title: textOf(row.title ?? row.Title) || botId,
        lastMessage: textOf(row.last_message ?? row.LastMessage),
        lastActivityAt: textOf(row.last_activity_at ?? row.LastActivityAt),
    };
}

export function readBotCollabThreads(raw: unknown): BotCollabThread[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: BotCollabThread[] = [];
    const seen = new Set<string>();
    for (const item of list) {
        const thread = readThread(item);
        if (!thread || seen.has(thread.id)) continue;
        seen.add(thread.id);
        out.push(thread);
    }
    return out;
}

function readMessage(raw: unknown, fallbackSeq: number): BotCollabMessage | null {
    if (!raw || typeof raw !== "object") return null;
    const row = raw as Record<string, unknown>;
    const seq = Number(row.seq ?? row.Seq ?? 0) || fallbackSeq;
    const id = textOf(row.id ?? row.ID) || `collab-msg-${seq}`;
    return {
        id,
        seq,
        role: textOf(row.role ?? row.Role) === "user" ? "user" : "assistant",
        content: typeof (row.content ?? row.Content) === "string" ? String(row.content ?? row.Content) : "",
        at: textOf(row.at ?? row.At),
    };
}

export function readBotCollabPage(raw: unknown, after: number): BotCollabThreadPage {
    const record = raw && typeof raw === "object" ? raw as Record<string, unknown> : {};
    const list = Array.isArray(record.entries ?? record.Entries) ? (record.entries ?? record.Entries) as unknown[] : [];
    const entries: BotCollabMessage[] = [];
    let next = Number(record.next ?? record.Next ?? 0) || after;
    list.forEach((item, index) => {
        const message = readMessage(item, next + index + 1);
        if (!message) return;
        entries.push(message);
        if (message.seq > next) next = message.seq;
    });
    return { entries, next };
}

export const defaultBotCollabChatApi: BotCollabChatApi = {
    threads: async () => {
        const fn = appBinding("ListBotCollabThreads");
        if (!fn) return [];
        return readBotCollabThreads(await fn());
    },
    messages: async (inviteId, botId, after) => {
        const fn = appBinding("ListBotCollabMessages");
        if (!fn) return { entries: [], next: after };
        return readBotCollabPage(await fn(inviteId, botId, after), after);
    },
    send: async (inviteId, botId, direction, text, clientMessageId) => {
        const fn = appBinding("SendBotCollabMessage");
        if (!fn) throw new Error("协作会话尚未就绪");
        await fn(inviteId, botId, direction, text, clientMessageId);
    },
    markRead: async (inviteId, botId, seenAt) => {
        const fn = appBinding("MarkBotCollabThreadRead");
        if (!fn) return;
        await fn(inviteId, botId, seenAt);
    },
};

export function newBotCollabClientMessageId(): string {
    return `gui-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

export function openBotCollabChat(detail: BotCollabChatOpenDetail = {}): void {
    if (typeof window === "undefined") return;
    window.dispatchEvent(new CustomEvent<BotCollabChatOpenDetail>(BOT_COLLAB_CHAT_OPEN_EVENT, { detail }));
}

export const BOT_COLLAB_GROUP_PREVIEW_LIMIT = 5;

export type BotCollabThreadGroup = {
    key: string;
    contact: string;
    threads: BotCollabThread[];
};

/** Strips a redundant trailing "#<contact>" suffix when already grouped under that contact. */
export function collabDisplayTitle(thread: Pick<BotCollabThread, "title" | "contact">): string {
    const title = thread.title.trim();
    const contact = thread.contact.trim();
    if (!title || !contact) return title;
    const suffix = `#${contact}`;
    if (title.length > suffix.length && title.toLowerCase().endsWith(suffix.toLowerCase())) {
        return title.slice(0, -suffix.length).trim() || title;
    }
    return title;
}

/** Groups collaboration threads by peer username while preserving order. */
export function groupBotCollabThreads(threads: BotCollabThread[]): BotCollabThreadGroup[] {
    const groups: BotCollabThreadGroup[] = [];
    const byKey = new Map<string, BotCollabThreadGroup>();
    for (const thread of threads) {
        const contact = thread.contact.trim();
        const key = contact.toLowerCase();
        let group = byKey.get(key);
        if (!group) {
            group = { key, contact, threads: [] };
            byKey.set(key, group);
            groups.push(group);
        }
        group.threads.push(thread);
    }
    return groups;
}

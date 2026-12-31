// 协作 Bot 桌面查看与接管前端 API 封装（走 window.go.main.App Wails 绑定）。

export type CollabDesktopAccessLevel = "none" | "view" | "takeover";
export type CollabDesktopKind = "linux_isolated" | "android" | "host_gui";
export type CollabDesktopViewStatus = "ready" | "sleeping" | "offline" | "busy" | "unsupported";

export type CollabDesktopViewResult = {
    status: CollabDesktopViewStatus;
    desktop_kind: CollabDesktopKind;
    access_level: CollabDesktopAccessLevel;
    novnc_url?: string;
    can_takeover: boolean;
    takeover_holder?: string;
    takeover_holder_me?: boolean;
    reason?: string;
};

export type CollabDesktopTakeoverResult = {
    ok: boolean;
    action: "begin" | "heartbeat" | "end";
    desktop_kind: CollabDesktopKind;
    novnc_url?: string;
    lease_expires_at?: string;
    lease_max_until?: string;
    active: boolean;
};

export type CollabDesktopAuditEntry = {
    id: number;
    collab_id: string;
    guest_bot_id: string;
    owner_user_id: string;
    viewer_user_id: string;
    action: string;
    desktop_kind: string;
    result: string;
    reason?: string;
    created_at: number;
};

export type ActiveCollabDesktopViewer = {
    viewer_contact: string;
    viewer_user_id: string;
    mode: "takeover" | "view";
    collab_id: string;
    since: string;
};

function appBinding(name: string): ((...args: unknown[]) => Promise<unknown>) | null {
    const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const fn = app?.[name];
    return typeof fn === "function" ? (fn as (...args: unknown[]) => Promise<unknown>) : null;
}

export async function setBotCollabDesktopGrant(
    inviteId: string,
    botId: string,
    accessLevel: CollabDesktopAccessLevel,
    confirmHostRisk = false,
): Promise<void> {
    const fn = appBinding("SetBotCollabDesktopGrant");
    if (!fn) throw new Error("当前客户端暂不支持协作桌面授权设置");
    await fn(inviteId, botId, accessLevel, confirmHostRisk);
}

export async function getBotCollabDesktopView(inviteId: string, botId: string): Promise<CollabDesktopViewResult> {
    const fn = appBinding("GetBotCollabDesktopView");
    if (!fn) throw new Error("当前客户端暂不支持协作桌面查看");
    return (await fn(inviteId, botId)) as CollabDesktopViewResult;
}

export async function botCollabDesktopTakeover(
    inviteId: string,
    botId: string,
    action: "begin" | "heartbeat" | "end",
): Promise<CollabDesktopTakeoverResult> {
    const fn = appBinding("BotCollabDesktopTakeover");
    if (!fn) throw new Error("当前客户端暂不支持协作桌面接管");
    return (await fn(inviteId, botId, action)) as CollabDesktopTakeoverResult;
}

export async function disconnectBotCollabDesktop(inviteId: string, botId: string): Promise<void> {
    const fn = appBinding("DisconnectBotCollabDesktop");
    if (!fn) throw new Error("当前客户端暂不支持断开协作桌面");
    await fn(inviteId, botId);
}

export async function ownerDisconnectBotCollabDesktops(botId: string, collabId = ""): Promise<void> {
    const fn = appBinding("OwnerDisconnectBotCollabDesktops");
    if (!fn) throw new Error("当前客户端暂不支持一键断开协作桌面");
    await fn(botId, collabId);
}

export async function getBotCollabDesktopAudit(inviteId: string, botId: string, limit = 50): Promise<CollabDesktopAuditEntry[]> {
    const fn = appBinding("GetBotCollabDesktopAudit");
    if (!fn) return [];
    const rows = await fn(inviteId, botId, limit);
    return Array.isArray(rows) ? (rows as CollabDesktopAuditEntry[]) : [];
}

export async function botCollabDesktopFrame(inviteId: string, botId: string, frameToken = ""): Promise<Record<string, unknown>> {
    const fn = appBinding("BotCollabDesktopFrame");
    if (!fn) throw new Error("当前客户端暂不支持协作 Android 画面");
    return (await fn(inviteId, botId, frameToken)) as Record<string, unknown>;
}

export async function botCollabDesktopInput(inviteId: string, botId: string, input: Record<string, unknown>): Promise<Record<string, unknown>> {
    const fn = appBinding("BotCollabDesktopInput");
    if (!fn) throw new Error("当前客户端暂不支持协作 Android 输入");
    return (await fn(inviteId, botId, input)) as Record<string, unknown>;
}

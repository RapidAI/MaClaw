import type { SettingsTabId } from "../config/settingsTabs";

/**
 * In-app pages a pinned banner can open. Ids match corelib/guinav.
 * maclaw://nav/<id> is stored in the notification link field. http(s) stays
 * an external browser link.
 */
export const GUI_NAV_IDS = [
    "workbench",
    "tasks",
    "apps",
    "experts",
    "workflows",
    "tools",
    "employees",
    "skills",
    "mcp",
    "files",
    "knowledge",
    "latex-templates",
    "im",
    "email",
    "github",
    "hardware",
    "settings",
    "bots",
    "about",
] as const;

export type GuiNavId = (typeof GUI_NAV_IDS)[number];

const guiNavIdSet = new Set<string>(GUI_NAV_IDS);

export const OPEN_GUI_NAV_EVENT = "maclaw:open-gui-nav";

export type GuiNavAction =
    | { kind: "assistant"; focus: "tasks" | "employees" }
    | { kind: "tasks" }
    | { kind: "tool"; tool: string }
    | { kind: "settings"; tab: SettingsTabId; solo: boolean };

const guiNavActions: Record<GuiNavId, GuiNavAction> = {
    workbench: { kind: "assistant", focus: "tasks" },
    employees: { kind: "assistant", focus: "employees" },
    tasks: { kind: "tasks" },
    apps: { kind: "tool", tool: "apps" },
    experts: { kind: "tool", tool: "utilities" },
    workflows: { kind: "tool", tool: "workflows" },
    tools: { kind: "tool", tool: "tools" },
    skills: { kind: "tool", tool: "skills" },
    mcp: { kind: "tool", tool: "mcp" },
    files: { kind: "tool", tool: "files" },
    "latex-templates": { kind: "tool", tool: "latex-templates" },
    settings: { kind: "tool", tool: "settings" },
    bots: { kind: "tool", tool: "bots" },
    about: { kind: "tool", tool: "about" },
    knowledge: { kind: "settings", tab: "knowledge", solo: false },
    im: { kind: "settings", tab: "im", solo: true },
    email: { kind: "settings", tab: "email", solo: true },
    github: { kind: "settings", tab: "github", solo: true },
    hardware: { kind: "settings", tab: "hardware", solo: true },
};

export function guiNavAction(id: string): GuiNavAction | null {
    if (!guiNavIdSet.has(id)) return null;
    return guiNavActions[id as GuiNavId];
}

/** Feature id of a maclaw://nav/<id> link, or null. */
export function parseGuiNavLink(raw: string): GuiNavId | null {
    const text = String(raw || "").trim();
    if (!text) return null;
    let parsed: URL;
    try {
        parsed = new URL(text);
    } catch {
        return null;
    }
    if (parsed.protocol !== "maclaw:" || parsed.hostname.toLowerCase() !== "nav" || parsed.port) return null;
    if (parsed.username || parsed.password || parsed.search || parsed.hash) return null;
    // Read the path from the original string. The URL parser collapses "..",
    // and maclaw://nav/../bots must not open bots.
    const schemeSlashes = text.indexOf("//");
    if (schemeSlashes < 0) return null;
    const afterScheme = text.slice(schemeSlashes + 2);
    const slash = afterScheme.indexOf("/");
    if (slash < 0) return null;
    const rawPath = afterScheme.slice(slash + 1).split(/[?#]/)[0].replace(/\/+$/, "");
    let segment = rawPath;
    try {
        segment = decodeURIComponent(rawPath);
    } catch {
        return null;
    }
    if (!segment || /[\\/]/.test(segment) || segment.includes("..")) return null;
    const id = segment.toLowerCase();
    return guiNavIdSet.has(id) ? (id as GuiNavId) : null;
}

/** http(s) URL with a host. The banner opens only these outside the app. */
export function isExternalBannerLink(raw: string): boolean {
    const text = String(raw || "").trim();
    if (!/^https?:\/\//i.test(text) || /[\s\\\u0000-\u001f]/.test(text)) return false;
    try {
        const parsed = new URL(text);
        return (parsed.protocol === "http:" || parsed.protocol === "https:") && !!parsed.hostname;
    } catch {
        return false;
    }
}

export function openGuiNav(id: GuiNavId): void {
    window.dispatchEvent(new CustomEvent(OPEN_GUI_NAV_EVENT, { detail: { id } }));
}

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
    "plugins",
    "files",
    "knowledge",
    "companion",
    "latex-templates",
    "im",
    "email",
    "github",
    "hardware",
    "settings",
    "settings-general",
    "settings-proxy",
    "settings-ui",
    "settings-pet",
    "settings-pet-store",
    "settings-programming",
    "settings-latex",
    "settings-ppt-styles",
    "settings-pdf-styles",
    "settings-search",
    "settings-llm",
    "settings-llm-providers",
    "settings-llm-cache",
    "settings-embedding",
    "settings-memory",
    "settings-bot-catalog",
    "settings-agent-group",
    "settings-shared-pages",
    "settings-knowledge",
    "settings-mis",
    "settings-migration",
    "settings-employees",
    "settings-im",
    "settings-email",
    "settings-github",
    "settings-cloud-agent",
    "settings-hardware",
    "settings-redeem",
    "settings-token-bank",
    "settings-security",
    "settings-system",
    "settings-bubao",
    "settings-assets",
    "checkin",
    "bots",
    "about",
    "online-update",
] as const;

/** Banner action, not a rail page. The stored link always carries a query. */
export const GUI_NAV_CREATE_TASK_ID = "create-task";

export type GuiNavId = (typeof GUI_NAV_IDS)[number];

const guiNavIdSet = new Set<string>(GUI_NAV_IDS);

export const OPEN_GUI_NAV_EVENT = "maclaw:open-gui-nav";

export type GuiNavAction =
    | { kind: "assistant"; focus: "tasks" | "employees" }
    | { kind: "tasks" }
    | { kind: "tool"; tool: string }
    | { kind: "settings"; tab: SettingsTabId; solo: boolean; providers?: boolean; petStore?: boolean }
    | { kind: "checkin" }
    | { kind: "companion" }
    | { kind: "update" };

/** Settings-tab links keep the category rail. providers opens the LLM provider dialog. petStore opens the Pet Store. */
function settingsPage(tab: SettingsTabId, providers = false): GuiNavAction {
    if (providers) return { kind: "settings", tab, solo: false, providers: true };
    return { kind: "settings", tab, solo: false };
}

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
    plugins: { kind: "tool", tool: "plugins" },
    files: { kind: "tool", tool: "files" },
    "latex-templates": { kind: "tool", tool: "latex-templates" },
    settings: { kind: "tool", tool: "settings" },
    "settings-general": settingsPage("general"),
    "settings-proxy": settingsPage("proxy"),
    "settings-ui": settingsPage("ui"),
    "settings-pet": settingsPage("pet"),
    "settings-pet-store": { kind: "settings", tab: "pet", solo: false, petStore: true },
    "settings-programming": settingsPage("programmingTools"),
    "settings-latex": settingsPage("latex"),
    "settings-ppt-styles": settingsPage("pptStyles"),
    "settings-pdf-styles": settingsPage("pdfStyles"),
    "settings-search": settingsPage("searchEngine"),
    "settings-llm": settingsPage("llm"),
    "settings-llm-providers": settingsPage("llm", true),
    "settings-llm-cache": settingsPage("llmCache"),
    "settings-embedding": settingsPage("embedding"),
    "settings-memory": settingsPage("memory"),
    "settings-bot-catalog": settingsPage("botCatalog"),
    "settings-agent-group": settingsPage("agentGroup"),
    "settings-shared-pages": settingsPage("sharedPages"),
    "settings-knowledge": settingsPage("knowledge"),
    "settings-mis": settingsPage("misData"),
    "settings-migration": settingsPage("migration"),
    "settings-employees": settingsPage("virtualEmployee"),
    "settings-im": settingsPage("im"),
    "settings-email": settingsPage("email"),
    "settings-github": settingsPage("github"),
    "settings-cloud-agent": settingsPage("cloudAgent"),
    "settings-hardware": settingsPage("hardware"),
    "settings-redeem": settingsPage("redeem"),
    "settings-token-bank": settingsPage("tokenBank"),
    "settings-security": settingsPage("security"),
    "settings-system": settingsPage("system"),
    "settings-bubao": settingsPage("bubao"),
    "settings-assets": settingsPage("assetManagement"),
    checkin: { kind: "checkin" },
    companion: { kind: "companion" },
    "online-update": { kind: "update" },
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

export type GuiNavOpenDetail = {
    id: GuiNavId;
    // A listener may set this during dispatch when the action finishes later.
    // Check-in does. Other features leave it unset, and the open itself is done.
    settled?: Promise<boolean>;
};

export function openGuiNav(id: GuiNavId): Promise<boolean> {
    const detail: GuiNavOpenDetail = { id };
    window.dispatchEvent(new CustomEvent(OPEN_GUI_NAV_EVENT, { detail }));
    const settled = detail.settled;
    if (settled && typeof settled.then === "function") {
        return Promise.resolve(settled).then((ok) => ok !== false, () => false);
    }
    return Promise.resolve(true);
}

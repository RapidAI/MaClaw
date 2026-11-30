/**
 * Banner link that starts a task. The shape matches corelib/guinav.ParseCreateTask.
 * A bare maclaw://nav/create-task is not a link. The password stays in the
 * query because the click has to open the remote session.
 */
export interface CreateTaskLink {
    place: "local" | "cloud" | "remote";
    type: "chat" | "coding";
    command: string;
    host: string;
    port: number;
    user: string;
    password: string;
    workDir: string;
}

function queryUnescape(value: string): string | null {
    try {
        return decodeURIComponent(value.replace(/\+/g, "%20"));
    } catch {
        return null;
    }
}

function hasControl(value: string): boolean {
    for (let i = 0; i < value.length; i += 1) {
        const code = value.charCodeAt(i);
        if (code < 32 || code === 127) return true;
    }
    return false;
}

function hostOK(host: string): boolean {
    if (!host || hasControl(host) || /\s/.test(host) || host.includes("://")) return false;
    return !/[/@?#\\]/.test(host);
}

function taskPort(raw: string): number {
    if (!/^[0-9]+$/.test(raw)) return 0;
    const port = Number.parseInt(raw, 10);
    if (!Number.isFinite(port) || port < 1 || port > 65535) return 0;
    return port;
}

/** Parsed create-task link, or null when the URL is not one. */
export function parseCreateTaskLink(raw: string): CreateTaskLink | null {
    const text = String(raw || "").trim();
    if (!text || text.includes(";")) return null;
    const match = text.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/([^/?#]*)([^?#]*)(\?[^#]*)?(#.*)?$/);
    if (!match) return null;
    if (match[1].toLowerCase() !== "maclaw") return null;
    const authority = match[2] || "";
    if (!authority || authority.includes("@") || authority.toLowerCase() !== "nav") return null;
    const path = (match[3] || "").replace(/^\/+|\/+$/g, "").toLowerCase();
    if (path !== "create-task") return null;
    if (match[5]) return null;
    const query = match[4] ? match[4].slice(1) : "";
    if (!query) return null;
    const fields: Record<string, string> = {};
    for (const part of query.split("&")) {
        const eq = part.indexOf("=");
        if (!part || eq <= 0) return null;
        const keyRaw = queryUnescape(part.slice(0, eq));
        const value = queryUnescape(part.slice(eq + 1));
        if (keyRaw == null || value == null || value === "") return null;
        const key = keyRaw.trim().toLowerCase();
        if (!key || Object.prototype.hasOwnProperty.call(fields, key)) return null;
        fields[key] = value;
    }
    const place = String(fields.place || "").trim().toLowerCase();
    const type = String(fields.type || "").trim().toLowerCase();
    const command = String(fields.cmd || "").trim();
    if (place !== "local" && place !== "cloud" && place !== "remote") return null;
    if (type !== "chat" && type !== "coding") return null;
    if (!command || hasControl(command)) return null;
    const allowed = new Set(["place", "type", "cmd"]);
    const link: CreateTaskLink = {
        place,
        type,
        command,
        host: "",
        port: 0,
        user: "",
        password: "",
        workDir: "",
    };
    if (place === "remote") {
        if (type !== "coding") return null;
        for (const key of ["host", "port", "user", "pass", "dir"]) allowed.add(key);
        link.host = String(fields.host || "").trim();
        link.user = String(fields.user || "").trim();
        link.password = String(fields.pass || "").trim();
        link.workDir = String(fields.dir || "").trim();
        link.port = taskPort(String(fields.port || "").trim());
        if (!link.port || !link.host || !link.user || !link.password || !link.workDir) return null;
        if (!hostOK(link.host) || hasControl(link.user) || hasControl(link.password) || hasControl(link.workDir)) return null;
    }
    for (const key of Object.keys(fields)) {
        if (!allowed.has(key)) return null;
    }
    return link;
}

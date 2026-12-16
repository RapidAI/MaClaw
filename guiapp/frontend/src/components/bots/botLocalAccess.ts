// Types and helpers for the local relay (bot access to this computer).
import { localizeText } from '../../i18n';

export type BotLocalAccessRoot = { path: string; write: boolean };

export type BotLocalPermission = 'ask' | 'full';

export type BotLocalAccessSettings = {
    files_enabled: boolean;
    roots: BotLocalAccessRoot[] | null;
    max_transfer_mb: number;
    network_enabled: boolean;
    net_allow: string[] | null;
    tunnel_idle_minutes: number;
    confirm_seconds: number;
    /** ask confirms each new folder or host; full writes and reaches local resources without asking. */
    permission?: BotLocalPermission | string;
    approved: string[] | null;
};

export function localPermission(value: string | undefined | null): BotLocalPermission {
    return value?.trim().toLowerCase() === 'full' ? 'full' : 'ask';
}

/**
 * The name the question shows. The cloud agent is a different party from
 * the MBot, and the person decides for both, so the question has to say
 * who is asking.
 */
export function promptCallerName(prompt: { bot_name?: string; caller?: string } | null | undefined, lang: string): string {
    const name = prompt?.bot_name?.trim() || '';
    if (prompt?.caller === 'cloud-agent') {
        return localizeText(
            lang,
            `cloud agent "${name || 'cloud agent'}"`,
            `云端 Agent「${name || '云端 Agent'}」`,
            `雲端 Agent「${name || '雲端 Agent'}」`,
        );
    }
    return name || 'MBot';
}

export type BotLocalAccessState = {
    settings: BotLocalAccessSettings;
    connected: boolean;
    home: string;
    link_error?: string;
};

export type BotLocalAccessPrompt = {
    id: string;
    bot_id: string;
    bot_name: string;
    /** Who is asking: "mbot" or "cloud-agent". The person sees who it is. */
    caller?: string;
    kind: 'read' | 'write' | 'list' | 'network' | 'mcp' | string;
    target: string;
    remote?: string;
    outside?: boolean;
    private?: boolean;
    local?: boolean;
    size?: number;
    seconds: number;
};

export type BotLocalTransfer = {
    id: string;
    bot_id: string;
    bot_name?: string;
    run_id?: string;
    direction: 'to_cloud' | 'to_local' | 'tunnel' | 'download' | string;
    name?: string;
    local_path?: string;
    remote?: string;
    target?: string;
    size?: number;
    done: number;
    state: 'running' | 'done' | 'failed' | 'closed' | string;
    error?: string;
};

export function formatBytes(n: number | undefined): string {
    const v = Number(n || 0);
    if (v >= 1 << 30) return `${(v / (1 << 30)).toFixed(2)} GB`;
    if (v >= 1 << 20) return `${(v / (1 << 20)).toFixed(1)} MB`;
    if (v >= 1 << 10) return `${(v / (1 << 10)).toFixed(1)} KB`;
    return `${v} B`;
}

/** Keeps the newest event per transfer id and at most `limit` entries per bot. */
export function mergeTransfer(list: BotLocalTransfer[], ev: BotLocalTransfer, limit = 6): BotLocalTransfer[] {
    const rest = list.filter(item => item.id !== ev.id);
    const next = [...rest, ev];
    const mine = next.filter(item => item.bot_id === ev.bot_id);
    if (mine.length <= limit) return next;
    const drop = new Set(mine.slice(0, mine.length - limit).map(item => item.id));
    return next.filter(item => !drop.has(item.id));
}

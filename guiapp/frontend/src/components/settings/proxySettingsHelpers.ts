import { corelib } from '../../../wailsjs/go/models';

export const DEFAULT_BYPASS_PRESET = 'localhost;127.*;::1;10.*;172.16.*;192.168.*;*.local';

export const PROXY_FIELD_KEYS = [
    'default_proxy_enabled',
    'default_proxy_protocol',
    'default_proxy_host',
    'default_proxy_port',
    'default_proxy_username',
    'default_proxy_password',
    'default_proxy_bypass',
    'default_proxy_scope_maclaw',
    'default_proxy_scope_agent',
    'default_proxy_scope_server',
] as const;

export type ProxyFieldKey = (typeof PROXY_FIELD_KEYS)[number];

export const PROXY_FIELD_KEY_SET: ReadonlySet<string> = new Set(PROXY_FIELD_KEYS);

export type ProxyDraft = {
    default_proxy_enabled: boolean;
    default_proxy_protocol: string;
    default_proxy_host: string;
    default_proxy_port: string;
    default_proxy_username: string;
    default_proxy_password: string;
    default_proxy_bypass: string;
    default_proxy_scope_maclaw: boolean;
    default_proxy_scope_agent: boolean;
    default_proxy_scope_server: boolean;
};

export const extractProxyDraft = (config: corelib.AppConfig | null): ProxyDraft => ({
    default_proxy_enabled: Boolean(config?.default_proxy_enabled),
    default_proxy_protocol: config?.default_proxy_protocol || 'http',
    default_proxy_host: config?.default_proxy_host || '',
    default_proxy_port: config?.default_proxy_port || '',
    default_proxy_username: config?.default_proxy_username || '',
    default_proxy_password: config?.default_proxy_password || '',
    default_proxy_bypass: config?.default_proxy_bypass || '',
    default_proxy_scope_maclaw: Boolean(config?.default_proxy_scope_maclaw),
    default_proxy_scope_agent: Boolean(config?.default_proxy_scope_agent),
    default_proxy_scope_server: Boolean(config?.default_proxy_scope_server),
});

export const LOCAL_PROXY_PRESETS = [
    { id: 'clash', label: 'Clash (7890)', protocol: 'http', host: '127.0.0.1', port: '7890' },
    { id: 'v2rayn', label: 'v2rayN (10809)', protocol: 'http', host: '127.0.0.1', port: '10809' },
    { id: 'socks5', label: 'SOCKS5 (1080)', protocol: 'socks5', host: '127.0.0.1', port: '1080' },
] as const;

export const buildConfig = (config: corelib.AppConfig | null, patch: Record<string, any>) =>
    new corelib.AppConfig({ ...(config || {}), ...patch });

export const proxyFormPayload = (config: corelib.AppConfig) => ({
    enabled: config.default_proxy_enabled || false,
    protocol: config.default_proxy_protocol || 'http',
    host: config.default_proxy_host || '',
    port: config.default_proxy_port || '',
    username: config.default_proxy_username || '',
    password: config.default_proxy_password || '',
    bypass: config.default_proxy_bypass || '',
    scope_maclaw: config.default_proxy_scope_maclaw || false,
    scope_agent: config.default_proxy_scope_agent || false,
    scope_server: config.default_proxy_scope_server || false,
});

export const isValidProxyPort = (portStr?: string): boolean => {
    const trimmed = (portStr || '').trim();
    if (!trimmed || !/^\d+$/.test(trimmed)) return false;
    const n = Number(trimmed);
    return Number.isInteger(n) && n >= 1 && n <= 65535;
};

export const formatProxyAddress = (protocol?: string, host?: string, port?: string): string => {
    const cleanHost = (host || '').trim();
    if (!cleanHost) return '';
    const proto = (protocol || 'http').trim().toLowerCase() || 'http';
    const cleanPort = (port || '').trim();
    const formattedHost =
        cleanHost.includes(':') && !cleanHost.startsWith('[') ? `[${cleanHost}]` : cleanHost;
    return `${proto}://${formattedHost}${cleanPort ? `:${cleanPort}` : ''}`;
};

export const countActiveScopes = (config: corelib.AppConfig | null): number => {
    if (!config) return 0;
    return [
        config.default_proxy_scope_maclaw,
        config.default_proxy_scope_agent,
        config.default_proxy_scope_server,
    ].filter(Boolean).length;
};

/**
 * Parses a pasted proxy string such as:
 * - "http://127.0.0.1:7890"
 * - "socks5h://user:pass@proxy.corp.com:1080"
 * - "127.0.0.1:7890"
 * - "[::1]:7890"
 * Returns a config patch object, or null if input does not contain a scheme or port.
 */
export const parseProxyURLInput = (raw: string): Record<string, any> | null => {
    const trimmed = raw.trim();
    if (!trimmed) return null;

    const hasScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed);
    const hasHostPort = /^(\[[^\]]+\]|[^:/\s]+):(\d{1,5})$/.test(trimmed);
    if (!hasScheme && !hasHostPort) {
        return null;
    }

    try {
        const normalizedInput = hasScheme ? trimmed : `http://${trimmed}`;
        const parsed = new URL(normalizedInput);
        if (!parsed.hostname) return null;

        const patch: Record<string, any> = {};
        if (hasScheme) {
            const proto = parsed.protocol.replace(/:$/, '').toLowerCase();
            if (proto === 'http' || proto === 'https') {
                patch.default_proxy_protocol = proto;
            } else if (proto === 'socks5' || proto === 'socks5h' || proto === 'socks') {
                patch.default_proxy_protocol = 'socks5';
            }
        }

        // URL.hostname keeps brackets around IPv6 in some engines; strip them for the host field.
        patch.default_proxy_host = parsed.hostname.replace(/^\[|\]$/g, '');
        if (parsed.port) {
            patch.default_proxy_port = parsed.port;
        }
        if (parsed.username) {
            patch.default_proxy_username = decodeURIComponent(parsed.username);
        }
        if (parsed.password) {
            patch.default_proxy_password = decodeURIComponent(parsed.password);
        }
        return patch;
    } catch {
        return null;
    }
};

export const errorText = (err: unknown) => {
    if (typeof err === 'string') return err;
    if (err && typeof err === 'object' && 'message' in err && typeof (err as { message: unknown }).message === 'string') {
        return (err as { message: string }).message;
    }
    return String(err || '');
};

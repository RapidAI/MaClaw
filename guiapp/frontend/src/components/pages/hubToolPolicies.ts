import { useEffect, useState } from 'react';
import { GetHubToolPolicies } from '../../../wailsjs/go/main/App';
import { EventsOn } from '../../../wailsjs/runtime';
import { startVisibleInterval } from '../../utils/visibleInterval';

const HUB_TOOL_POLICIES_REFRESH_MS = 30_000;
const HUB_TOOL_POLICIES_FOCUS_COOLDOWN_MS = 1_500;

/**
 * Tools that are always displayed in MaClaw GUI regardless of Hub policy.
 * These tools also have no toggle switch in the Hub admin Tools tab.
 */
export const ALWAYS_ENABLED_TOOL_KEYS = new Set<string>([
    'virtual-repository',
    'github-repo-maint',
    'survey',
    'meeting',
    'browser-extension',
    'vscode',
    'vscode-ext',
]);

export function sanitizeDisabledToolKeys(rawKeys: readonly string[] | null | undefined): Set<string> {
    const out = new Set<string>();
    if (!Array.isArray(rawKeys)) return out;
    for (const raw of rawKeys) {
        const key = String(raw || '').trim();
        if (!key || ALWAYS_ENABLED_TOOL_KEYS.has(key)) continue;
        out.add(key);
    }
    return out;
}

export function isToolDisabledByPolicy(key: string, disabledKeys: ReadonlySet<string>): boolean {
    if (ALWAYS_ENABLED_TOOL_KEYS.has(key)) return false;
    return disabledKeys.has(key);
}

export const TOOL_POLICIES_UPDATED_EVENT = 'hub:event:tool_policies.updated';

function invokeGetHubToolPolicies(): Promise<{ disabled_tools?: string[]; error?: string } | undefined> {
    try {
        return Promise.resolve(GetHubToolPolicies());
    } catch {
        return Promise.resolve(undefined);
    }
}

/**
 * Fetches tenant tool visibility policy from Hub while active and visible.
 * Subscribes to Hub WebSocket push events for near-instant (<1s) refresh and
 * keeps a 30s foreground poll as fallback. Fails open when unbound or on older Hubs.
 */
export function useHubToolPolicies(active: boolean): ReadonlySet<string> {
    const [disabledKeys, setDisabledKeys] = useState<ReadonlySet<string>>(() => new Set<string>());

    useEffect(() => {
        if (!active) return;
        let cancelled = false;
        let reqSeq = 0;
        let lastRefreshAt = 0;
        const refresh = (force = false, bypassCooldown = false) => {
            if (!force && typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
            const now = Date.now();
            if (!bypassCooldown && lastRefreshAt > 0 && now - lastRefreshAt < HUB_TOOL_POLICIES_FOCUS_COOLDOWN_MS) {
                return;
            }
            lastRefreshAt = now;
            const seq = ++reqSeq;
            void invokeGetHubToolPolicies().then((res) => {
                if (cancelled || seq !== reqSeq || !res || res.error) return;
                const next = sanitizeDisabledToolKeys(res.disabled_tools);
                setDisabledKeys((prev) => {
                    if (prev.size === next.size) {
                        let same = true;
                        for (const k of prev) {
                            if (!next.has(k)) { same = false; break; }
                        }
                        if (same) return prev;
                    }
                    return next;
                });
            }).catch(() => {
                // Keep the previous policy on transient network failures.
            });
        };
        refresh(true, true);
        const off = typeof EventsOn === 'function'
            ? EventsOn(TOOL_POLICIES_UPDATED_EVENT, () => {
                if (!cancelled) refresh(true, true);
            })
            : undefined;
        const onVisible = () => {
            if (!cancelled && document.visibilityState === 'visible') {
                refresh(true, false);
            }
        };
        const onFocus = () => {
            if (!cancelled) refresh(true, false);
        };
        if (typeof document !== 'undefined') {
            document.addEventListener('visibilitychange', onVisible);
        }
        if (typeof window !== 'undefined') {
            window.addEventListener('focus', onFocus);
        }
        const stop = startVisibleInterval(() => refresh(false), HUB_TOOL_POLICIES_REFRESH_MS);
        return () => {
            cancelled = true;
            if (typeof off === 'function') off();
            if (typeof document !== 'undefined') {
                document.removeEventListener('visibilitychange', onVisible);
            }
            if (typeof window !== 'undefined') {
                window.removeEventListener('focus', onFocus);
            }
            stop();
        };
    }, [active]);

    return disabledKeys;
}

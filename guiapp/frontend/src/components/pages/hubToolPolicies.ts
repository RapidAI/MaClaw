import { useEffect, useState } from 'react';
import { startVisibleInterval } from '../../utils/visibleInterval';

const HUB_TOOL_POLICIES_REFRESH_MS = 30_000;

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

let appBindingsPromise: Promise<any | null> | null = null;
function loadAppBindings(): Promise<any | null> {
    if (!appBindingsPromise) {
        appBindingsPromise = import('../../../wailsjs/go/main/App').catch(() => {
            appBindingsPromise = null;
            return null;
        });
    }
    return appBindingsPromise;
}

export const TOOL_POLICIES_UPDATED_EVENT = 'hub:event:tool_policies.updated';

let runtimeBindingsPromise: Promise<any | null> | null = null;
function loadRuntimeBindings(): Promise<any | null> {
    if (!runtimeBindingsPromise) {
        runtimeBindingsPromise = import('../../../wailsjs/runtime').catch(() => {
            runtimeBindingsPromise = null;
            return null;
        });
    }
    return runtimeBindingsPromise;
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
        let unlisten: (() => void) | undefined;
        const refresh = () => {
            if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
            void loadAppBindings().then((app) => {
                const fn = app?.GetHubToolPolicies;
                if (typeof fn !== 'function') return;
                return fn();
            }).then((res: { disabled_tools?: string[]; error?: string } | undefined) => {
                if (cancelled || !res || res.error) return;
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
        refresh();
        void loadRuntimeBindings().then((rt) => {
            if (cancelled || typeof rt?.EventsOn !== 'function') return;
            const off = rt.EventsOn(TOOL_POLICIES_UPDATED_EVENT, () => {
                if (!cancelled) refresh();
            });
            if (typeof off === 'function') unlisten = off;
        });
        const stop = startVisibleInterval(refresh, HUB_TOOL_POLICIES_REFRESH_MS);
        return () => {
            cancelled = true;
            if (unlisten) unlisten();
            stop();
        };
    }, [active]);

    return disabledKeys;
}

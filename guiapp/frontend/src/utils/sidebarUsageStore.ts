import { useSyncExternalStore } from 'react';
import type { SidebarCurrentProviderTokenUsage, SidebarHubCredits, SidebarLLMProviderSummary } from '../types/appShell';
import { sameSidebarPayload } from './sameSidebarPayload';

/**
 * Sidebar token usage, Hub balance and the provider list.
 *
 * These used to be React state on the App root. A poll that changed the
 * numbers re-rendered every panel under App even though only the sidebar
 * reads them. The store notifies its subscribers, and App does not subscribe.
 */

export const EMPTY_SIDEBAR_USAGE: SidebarCurrentProviderTokenUsage = {
    provider: '',
    isHubService: false,
    input: 0,
    output: 0,
    total: 0,
    cachedInput: 0,
    cacheWrite: 0,
    requests: 0,
    cachedRequests: 0,
    localCacheRequests: 0,
    localCacheHits: 0,
};

export type SidebarUsageSnapshot = {
    usage: SidebarCurrentProviderTokenUsage;
    credits: SidebarHubCredits | null;
    providers: SidebarLLMProviderSummary[];
};

let snapshot: SidebarUsageSnapshot = {
    usage: EMPTY_SIDEBAR_USAGE,
    credits: null,
    providers: [],
};

const listeners = new Set<() => void>();

export function getSidebarUsage(): SidebarUsageSnapshot {
    return snapshot;
}

export function subscribeSidebarUsage(listener: () => void): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

function publish(next: SidebarUsageSnapshot) {
    if (
        next.usage === snapshot.usage
        && next.credits === snapshot.credits
        && next.providers === snapshot.providers
    ) {
        return;
    }
    snapshot = next;
    listeners.forEach((listener) => listener());
}

export function setSidebarUsage(usage: SidebarCurrentProviderTokenUsage) {
    const next = sameSidebarPayload(snapshot.usage, usage) ? snapshot.usage : usage;
    publish({ ...snapshot, usage: next });
}

export function patchSidebarUsage(patch: Partial<SidebarCurrentProviderTokenUsage>) {
    setSidebarUsage({ ...snapshot.usage, ...patch });
}

export function setSidebarCredits(credits: SidebarHubCredits | null) {
    const next = sameSidebarPayload(snapshot.credits, credits) ? snapshot.credits : credits;
    publish({ ...snapshot, credits: next });
}

export function updateSidebarCredits(updater: (credits: SidebarHubCredits | null) => SidebarHubCredits | null) {
    setSidebarCredits(updater(snapshot.credits));
}

export function setSidebarProviders(providers: SidebarLLMProviderSummary[]) {
    const next = sameSidebarPayload(snapshot.providers, providers) ? snapshot.providers : providers;
    publish({ ...snapshot, providers: next });
}

export function useSidebarUsage(): SidebarUsageSnapshot {
    return useSyncExternalStore(subscribeSidebarUsage, getSidebarUsage, getSidebarUsage);
}

/** Hub credit chip. Same rule the App root used to compute for the sidebar. */
export function showHubCreditActionFor(credits: SidebarHubCredits | null): boolean {
    return !!credits && (
        credits.status === 'period_limited'
        || (credits.authorized && !credits.unlimited && credits.remaining < 500)
    );
}

/**
 * Providers the quick switch may offer. Official Hub rows stay hidden unless
 * the service is online and the credit grant is still usable.
 */
export function providersAvailableForSwitch(
    online: boolean,
    snap: SidebarUsageSnapshot = snapshot,
): SidebarLLMProviderSummary[] {
    if (!online) return [];
    const currentName = snap.usage.provider;
    const result: SidebarLLMProviderSummary[] = [];
    if (currentName) {
        const currentSummary = snap.providers.find((provider) => provider.name === currentName);
        result.push({
            name: currentName,
            url: currentSummary?.url || '',
            isHubService: snap.usage.isHubService,
            model: currentSummary?.model,
            models: currentSummary?.models,
            protocol: currentSummary?.protocol,
            agentType: currentSummary?.agentType,
            authType: currentSummary?.authType,
            configured: true,
        });
    }
    for (const provider of snap.providers) {
        if (!provider.name || provider.name === currentName) continue;
        if (!provider.configured) continue;
        if (provider.isHubService) {
            if (!snap.credits?.authorized) continue;
            const hubStatus = String(snap.credits.status || '').toLowerCase();
            if (hubStatus === 'expired' || hubStatus === 'exhausted') continue;
            if (hubStatus === 'period_limited' && snap.credits.serviceActive === false) continue;
        }
        result.push(provider);
    }
    return result;
}

export function resetSidebarUsage() {
    snapshot = { usage: EMPTY_SIDEBAR_USAGE, credits: null, providers: [] };
    listeners.forEach((listener) => listener());
}

export const resetSidebarUsageForTests = resetSidebarUsage;

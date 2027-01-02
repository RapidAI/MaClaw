import type { RemoteMonitorInfo } from '../bots/DesktopBotH264Player';

export type HostScreenRect = {
    availLeft: number;
    availTop: number;
    availWidth: number;
    availHeight: number;
    isCurrent?: boolean;
};

export type MultiScreenFullscreenPlan = {
    mainMonitor: RemoteMonitorInfo;
    popouts: Array<{
        monitor: RemoteMonitorInfo;
        hostScreen?: HostScreenRect;
    }>;
};

export function isPortraitRect(w: number, h: number): boolean {
    return h > w && w > 0;
}

/**
 * Pairs remote monitors 1:1 to host physical screens by matching orientation
 * first (portrait remote -> portrait host, landscape remote -> landscape host),
 * falling back to cross-orientation only when no same-orientation screen exists.
 */
export function planMultiScreenFullscreen(
    remoteMonitors: RemoteMonitorInfo[],
    hostScreens: HostScreenRect[],
    preferredDisplayId?: string,
): MultiScreenFullscreenPlan | null {
    if (remoteMonitors.length === 0) return null;

    const currentHost = hostScreens.find((s) => s.isCurrent) ?? hostScreens[0];
    const currentIsPortrait = currentHost
        ? isPortraitRect(currentHost.availWidth, currentHost.availHeight)
        : false;

    // 1. Pick the remote monitor for the main window: match currentHost orientation
    // first, and within same-orientation monitors ALWAYS prefer the remote primary
    // screen so the host primary screen shows the remote primary screen.
    const sameOrientForMain = currentHost
        ? remoteMonitors.filter((m) => isPortraitRect(m.width, m.height) === currentIsPortrait)
        : remoteMonitors;

    const pickPrimaryFirst = (pool: RemoteMonitorInfo[]): RemoteMonitorInfo => {
        const primary = pool.find((m) => m.primary);
        if (primary) return primary;
        if (preferredDisplayId) {
            const pref = pool.find((m) => m.id === preferredDisplayId);
            if (pref) return pref;
        }
        return pool[0];
    };

    const mainMonitor = sameOrientForMain.length > 0
        ? pickPrimaryFirst(sameOrientForMain)
        : pickPrimaryFirst(remoteMonitors);

    const remainingRemotes = remoteMonitors.filter((m) => m.id !== mainMonitor.id);
    const remainingHosts = currentHost
        ? hostScreens.filter((s) => s !== currentHost)
        : [...hostScreens];

    const usedHostIdx = new Set<number>();
    const popouts: Array<{ monitor: RemoteMonitorInfo; hostScreen?: HostScreenRect }> = [];
    const unmatchedRemotes: RemoteMonitorInfo[] = [];

    // Pass A: exact orientation match (landscape->landscape, portrait->portrait).
    for (const mon of remainingRemotes) {
        const monPortrait = isPortraitRect(mon.width, mon.height);
        const matchIdx = remainingHosts.findIndex(
            (s, i) => !usedHostIdx.has(i) && isPortraitRect(s.availWidth, s.availHeight) === monPortrait,
        );
        if (matchIdx >= 0) {
            usedHostIdx.add(matchIdx);
            popouts.push({ monitor: mon, hostScreen: remainingHosts[matchIdx] });
        } else {
            unmatchedRemotes.push(mon);
        }
    }

    // Pass B: cross-orientation fallback only when no same-orientation host screen remains.
    for (const mon of unmatchedRemotes) {
        const fallbackIdx = remainingHosts.findIndex((_, i) => !usedHostIdx.has(i));
        if (fallbackIdx >= 0) {
            usedHostIdx.add(fallbackIdx);
            popouts.push({ monitor: mon, hostScreen: remainingHosts[fallbackIdx] });
        } else {
            popouts.push({ monitor: mon });
        }
    }

    return { mainMonitor, popouts };
}

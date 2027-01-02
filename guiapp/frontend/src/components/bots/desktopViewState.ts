// Typed desktop picture. The viewer shows a frame only for state running
// with a page. It does not invent that state from a leftover noVNC URL.
// asleep: the container is stopped. display_stopped: the supervisor
// idle-stopped the display. unavailable: the state read failed (inspect
// or transport); that is not a stopped desktop.

export type DesktopRunState = 'running' | 'asleep' | 'display_stopped' | 'unavailable' | 'adb_not_ready' | 'windows_installing';

export const DESKTOP_ASLEEP = 'DESKTOP_ASLEEP';

export type DesktopWatchView = {
    desktop_state?: string;
    desktop_type?: string;
    novnc_url?: string;
    code?: string;
};

// isAndroidDesktopType reports whether this bot's screen is a redroid
// container. A phone or tablet watch answers running with no page at all;
// its viewer polls frames instead of the noVNC/h264 stage.
export function isAndroidDesktopType(desktopType?: string | null): boolean {
    const kind = String(desktopType || '').trim().toLowerCase();
    return kind === 'android_tablet' || kind === 'android_phone';
}

// desktopDeviceTabOf is the 电脑-tab word for the bot's bound device class:
// Linux desktop stays 电脑, a phone reads 手机 and a tablet 平板.
export type DesktopDeviceTab = 'computer' | 'phone' | 'tablet';

export function desktopDeviceTabOf(desktopType?: string | null): DesktopDeviceTab {
    const kind = String(desktopType || '').trim().toLowerCase();
    if (kind === 'android_phone') return 'phone';
    if (kind === 'android_tablet') return 'tablet';
    return 'computer';
}

function desktopStateField(view?: DesktopWatchView | null): string | undefined {
    if (!view || !Object.prototype.hasOwnProperty.call(view, 'desktop_state')) return undefined;
    return String(view.desktop_state ?? '').trim();
}

export function pictureFromWatch(view?: DesktopWatchView | null): { state: DesktopRunState | ''; url: string; android?: boolean } {
    // The code is a field on the watch result. The message text is not a signal.
    if (String(view?.code || '').trim() === DESKTOP_ASLEEP) return { state: 'asleep', url: '' };
    const url = String(view?.novnc_url || '').trim();
    const raw = desktopStateField(view);
    const android = isAndroidDesktopType(view?.desktop_type);
    // An old Hub omits desktop_state. Its page is the picture: a URL is
    // running, and no URL is asleep. A present field is never inferred
    // from that URL.
    if (raw === undefined) return url ? { state: 'running', url } : { state: 'asleep', url: '' };
    switch (raw) {
        case 'running':
            // A phone or tablet screen is up with no page by contract; the
            // android mark keeps the consumer from reading that as blanked.
            // It is only ever true — absent stays the Linux picture.
            return android ? { state: 'running', url, android: true } : { state: 'running', url };
        case 'asleep':
            return { state: 'asleep', url: '' };
        case 'display_stopped':
            return { state: 'display_stopped', url: '' };
        case 'unavailable':
            return { state: 'unavailable', url: '' };
        case 'adb_not_ready':
            // The container is up and adb is not. It is not asleep and not a
            // picture to skip: Hub retries OpenSession, and the GUI must keep
            // polling instead of painting a failed wake.
            return { state: 'adb_not_ready', url: '' };
        case 'windows_installing':
            // First-boot setup.sh is downloading/verifying/unpacking Windows.
            return { state: 'windows_installing', url: '' };
        default:
            return { state: '', url: '' };
    }
}

export function showsLiveFrame(state: DesktopRunState | '', url: string): boolean {
    return state === 'running' && url !== '';
}

// A poll carries the picture generation it started with. A wake bumps the
// generation, so a poll that started earlier must not unmount the frame the
// wake just mounted. display_stopped on the wake's own generation is the
// display still starting, not a stopped screen.
export function applyWatchResult(pollSeq: number, currentSeq: number, state: DesktopRunState | '', wakeArm: number | undefined): 'ignore' | 'starting' | 'apply' {
    if (pollSeq !== currentSeq) return 'ignore';
    if (state === 'display_stopped' && wakeArm !== undefined && wakeArm === currentSeq) return 'starting';
    // adb_not_ready is a live container whose connect has not finished. It
    // stays starting even after the wake generation moves on, so a later
    // poll cannot paint the phone asleep while OpenSession is retrying.
    if (state === 'adb_not_ready' || state === 'windows_installing') return 'starting';
    return 'apply';
}

// Only the H.264 player posts this, and only from its own iframe. noVNC does not.
export function isH264Disconnect(data: unknown): boolean {
    if (!data || typeof data !== 'object') return false;
    const event = data as { source?: unknown; event?: unknown };
    return event.source === 'maclaw-desktop' && event.event === 'disconnect';
}

// The bot id of the frame, when this message came from that frame. Anything
// else is ignored so a foreign postMessage cannot kick the watch.
export function disconnectBot(frame: Window | null, source: MessageEventSource | null, data: unknown, frameBotId: string): string {
    if (!frame || source !== frame || !frameBotId) return '';
    if (!isH264Disconnect(data)) return '';
    return frameBotId;
}

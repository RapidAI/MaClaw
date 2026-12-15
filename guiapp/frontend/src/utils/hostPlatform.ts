// Host platform detection shared by early boot code.
//
// The main window and the file companion are separate React roots in the same
// bundle, and both mount the native macOS window chrome, so the decision is
// made once before the first React paint and published on <html> for CSS.

export function isMacHost(): boolean {
    if (typeof navigator === 'undefined') return false;
    const platform = navigator.platform || '';
    if (/mac/i.test(platform)) return true;
    // WKWebView reports "MacIntel"; the UA fallback covers hosts that blank
    // navigator.platform.
    const userAgent = navigator.userAgent || '';
    return /macintosh|mac os x/i.test(userAgent) && !/iphone|ipad|ipod/i.test(userAgent);
}

/** Stamp data-host-mac on the root element; returns whether the host is macOS. */
export function applyHostPlatformAttributes(
    root: HTMLElement | null = typeof document !== 'undefined' ? document.documentElement : null,
): boolean {
    if (!root) return false;
    if (isMacHost()) {
        root.setAttribute('data-host-mac', 'true');
        return true;
    }
    root.removeAttribute('data-host-mac');
    return false;
}

/**
 * Compares two sidebar payloads by content.
 *
 * The sidebar numbers live in the App root, so a poll that returns the same
 * content under a fresh object identity re-renders every panel, list and
 * sidebar underneath it. Comparing the content lets the setter keep the
 * previous reference and skip that render.
 *
 * The comparison is deliberately conservative. When it cannot prove the two
 * payloads are equal it reports a difference, which costs one extra render —
 * exactly what the code did before — so it never hides an update.
 */
export function sameSidebarPayload(previous: unknown, next: unknown): boolean {
    if (previous === next) return true;
    if (previous === null || next === null) return false;
    if (previous === undefined || next === undefined) return false;
    try {
        return JSON.stringify(previous) === JSON.stringify(next);
    } catch {
        return false;
    }
}

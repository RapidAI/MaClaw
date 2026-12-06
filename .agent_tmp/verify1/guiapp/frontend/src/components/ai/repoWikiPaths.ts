export const REPO_WIKI_INDEX_PATH = ".repowiki/index.md";

export type RepoWikiLink = {
    path: string;
    anchor: string;
};

export function repoWikiHeadingAnchor(value: string): string {
    return value
        .toLowerCase()
        .trim()
        .replace(/[^\p{L}\p{N}\s_-]/gu, "")
        .replace(/\s+/g, "-");
}

/**
 * Heading ids keep Unicode letters. An attribute selector would need
 * CSS.escape, and that global is absent in some documents, so compare
 * the id property inside this scroller instead.
 */
export function elementWithId(root: ParentNode, id: string): HTMLElement | null {
    if (!id) return null;
    for (const node of root.querySelectorAll("[id]")) {
        if (node instanceof HTMLElement && node.id === id) return node;
    }
    return null;
}

/** Move only the preview scroller. scrollIntoView also scrolls outer panes. */
export function scrollRepoWikiTarget(scroller: HTMLElement, target: HTMLElement): void {
    const targetRect = target.getBoundingClientRect();
    const scrollerRect = scroller.getBoundingClientRect();
    if (targetRect.height >= 1 || targetRect.width >= 1) {
        scroller.scrollTop += targetRect.top - scrollerRect.top;
        return;
    }
    let top = 0;
    let node: HTMLElement | null = target;
    while (node && node !== scroller) {
        top += node.offsetTop;
        const parent: Element | null = node.offsetParent;
        if (!(parent instanceof HTMLElement) || parent === node) break;
        node = parent;
    }
    scroller.scrollTop = Math.max(0, top);
}

/** Scroll a wiki heading that is already inside the preview scroller. */
export function scrollRepoWikiHeading(scroller: HTMLElement, anchor: string): void {
    const target = elementWithId(scroller, anchor);
    if (target) scrollRepoWikiTarget(scroller, target);
}

export function repoWikiResolveLink(currentPath: string, href: string): RepoWikiLink | null {
    const value = String(href || "").trim();
    if (!value || /^[a-z][a-z0-9+.-]*:/i.test(value) || value.startsWith("//")) return null;
    const hash = value.indexOf("#");
    const pathPart = hash >= 0 ? value.slice(0, hash) : value;
    let anchor = "";
    if (hash >= 0) {
        try {
            anchor = decodeURIComponent(value.slice(hash + 1));
        } catch {
            return null;
        }
    }
    if (!pathPart) return { path: currentPath, anchor };
    if (pathPart.startsWith("/") || pathPart.includes("\\") || pathPart.includes(":")) return null;
    const normalizedPath = pathPart.replace(/^\.\//, "");
    // The backend exposes only top-level .repowiki pages. Collapsing a nested
    // path to its basename would open an unrelated page with the same name.
    if (normalizedPath.includes("/")) return null;
    if (!/^[\w.-]+\.md$/i.test(normalizedPath)) return null;
    return { path: `.repowiki/${normalizedPath}`, anchor };
}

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
    const segments = pathPart.split("/");
    if (segments.some((segment) => segment === "..")) return null;
    const base = segments[segments.length - 1];
    if (!/^[\w.-]+\.md$/i.test(base)) return null;
    return { path: `.repowiki/${base}`, anchor };
}

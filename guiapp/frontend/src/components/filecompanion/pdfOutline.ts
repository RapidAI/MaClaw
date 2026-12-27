// Extracts and navigates the embedded bookmark / outline tree (table of
// contents) carried by a PDF document via pdf.js.

export type PdfRawOutlineNode = {
    title?: unknown;
    dest?: unknown;
    url?: unknown;
    items?: unknown;
};

export type PdfOutlineDocument = {
    numPages: number;
    getOutline?: () => Promise<PdfRawOutlineNode[] | null>;
    getDestination?: (dest: string) => Promise<unknown[] | null>;
    getPageIndex?: (ref: unknown) => Promise<number>;
};

export type PdfOutlineItem = {
    id: string;
    title: string;
    /** 1-based target page number, or null when the destination cannot be resolved. */
    page: number | null;
    /** External URL when the node points outside the document. */
    url?: string;
    items: PdfOutlineItem[];
};

export type PdfOutlineRow = {
    item: PdfOutlineItem;
    depth: number;
    hasChildren: boolean;
    expanded: boolean;
};

const MAX_OUTLINE_DEPTH = 12;
const MAX_OUTLINE_NODES = 2000;
const AUTO_EXPAND_ALL_LIMIT = 40;

function cleanTitle(raw: unknown): string {
    const text = String(raw ?? "").replace(/\s+/g, " ").trim();
    return text || "—";
}

function safeExternalUrl(raw: unknown): string | undefined {
    const url = String(raw ?? "").trim();
    if (!url) return undefined;
    if (/^https?:\/\//i.test(url)) return url;
    return undefined;
}

function pageRefCacheKey(ref: unknown): string | null {
    if (!ref || typeof ref !== "object") return null;
    const candidate = ref as { num?: unknown; gen?: unknown };
    if (typeof candidate.num === "number" && Number.isInteger(candidate.num)) {
        const gen = typeof candidate.gen === "number" && Number.isInteger(candidate.gen) ? candidate.gen : 0;
        return `${candidate.num}:${gen}`;
    }
    return null;
}

async function resolveDestPage(
    doc: PdfOutlineDocument,
    rawDest: unknown,
    destCache: Map<string, number | null>,
    refCache: Map<string, number | null>,
): Promise<number | null> {
    if (typeof rawDest === "string") {
        if (destCache.has(rawDest)) return destCache.get(rawDest) ?? null;
        if (typeof doc.getDestination !== "function") {
            destCache.set(rawDest, null);
            return null;
        }
        try {
            const resolved = await doc.getDestination(rawDest);
            const page = await resolveDestArray(doc, resolved, refCache);
            destCache.set(rawDest, page);
            return page;
        } catch {
            destCache.set(rawDest, null);
            return null;
        }
    }
    return resolveDestArray(doc, rawDest, refCache);
}

async function resolveDestArray(
    doc: PdfOutlineDocument,
    dest: unknown,
    refCache: Map<string, number | null>,
): Promise<number | null> {
    if (!Array.isArray(dest) || dest.length === 0) return null;
    const ref = dest[0];
    if (typeof ref === "number" && Number.isInteger(ref) && ref >= 0) {
        const page = ref + 1;
        return page <= doc.numPages ? page : null;
    }
    if (!ref || typeof ref !== "object" || typeof doc.getPageIndex !== "function") {
        return null;
    }
    const cacheKey = pageRefCacheKey(ref);
    if (cacheKey !== null && refCache.has(cacheKey)) {
        return refCache.get(cacheKey) ?? null;
    }
    try {
        const index = await doc.getPageIndex(ref);
        const page = Number.isInteger(index) && index >= 0 && index + 1 <= doc.numPages ? index + 1 : null;
        if (cacheKey !== null) refCache.set(cacheKey, page);
        return page;
    } catch {
        if (cacheKey !== null) refCache.set(cacheKey, null);
        return null;
    }
}

/**
 * Extracts a normalized outline tree from an opened pdf.js document.
 * Returns [] when the document has no outline or does not expose getOutline.
 */
export async function extractPdfOutline(doc: PdfOutlineDocument | null | undefined): Promise<PdfOutlineItem[]> {
    if (!doc || typeof doc.getOutline !== "function") return [];
    let raw: PdfRawOutlineNode[] | null = null;
    try {
        raw = await doc.getOutline();
    } catch {
        return [];
    }
    if (!Array.isArray(raw) || raw.length === 0) return [];

    const destCache = new Map<string, number | null>();
    const refCache = new Map<string, number | null>();
    let count = 0;

    const walk = async (nodes: unknown[], prefix: string, depth: number): Promise<PdfOutlineItem[]> => {
        if (depth > MAX_OUTLINE_DEPTH || count >= MAX_OUTLINE_NODES) return [];
        const out: PdfOutlineItem[] = [];
        for (let i = 0; i < nodes.length; i += 1) {
            if (count >= MAX_OUTLINE_NODES) break;
            const node = nodes[i] as PdfRawOutlineNode | null | undefined;
            if (!node || typeof node !== "object") continue;
            count += 1;
            const id = prefix ? `${prefix}_${i}` : `o_${i}`;
            const page = await resolveDestPage(doc, node.dest, destCache, refCache);
            const url = page === null ? safeExternalUrl(node.url) : undefined;
            const children = Array.isArray(node.items) && node.items.length > 0
                ? await walk(node.items, id, depth + 1)
                : [];
            out.push({
                id,
                title: cleanTitle(node.title),
                page,
                ...(url ? { url } : {}),
                items: children,
            });
        }
        return out;
    };

    return walk(raw, "", 0);
}

/** Total number of nodes across the outline tree. */
export function countPdfOutlineItems(items: PdfOutlineItem[]): number {
    let total = 0;
    for (const item of items) {
        total += 1;
        if (item.items.length > 0) total += countPdfOutlineItems(item.items);
    }
    return total;
}

/** Default expanded node ids: expand everything for compact outlines, top level otherwise. */
export function defaultExpandedOutlineIds(items: PdfOutlineItem[]): Set<string> {
    const total = countPdfOutlineItems(items);
    const expanded = new Set<string>();
    const walk = (nodes: PdfOutlineItem[], depth: number) => {
        for (const node of nodes) {
            if (node.items.length === 0) continue;
            if (total <= AUTO_EXPAND_ALL_LIMIT || depth === 0) {
                expanded.add(node.id);
                if (total <= AUTO_EXPAND_ALL_LIMIT) {
                    walk(node.items, depth + 1);
                }
            }
        }
    };
    walk(items, 0);
    return expanded;
}

/** Flattens the visible outline rows according to the current expanded set. */
export function flattenPdfOutline(items: PdfOutlineItem[], expandedIds: ReadonlySet<string>): PdfOutlineRow[] {
    const rows: PdfOutlineRow[] = [];
    const walk = (nodes: PdfOutlineItem[], depth: number) => {
        for (const item of nodes) {
            const hasChildren = item.items.length > 0;
            const expanded = hasChildren && expandedIds.has(item.id);
            rows.push({ item, depth, hasChildren, expanded });
            if (expanded) walk(item.items, depth + 1);
        }
    };
    walk(items, 0);
    return rows;
}

/**
 * Finds the outline item id most closely preceding or matching readingPage.
 * Prefers a deeper child on the same page over its parent, and keeps the first
 * sibling when multiple siblings share the exact same page.
 */
export function findActiveOutlineId(items: PdfOutlineItem[], readingPage: number): string {
    if (!Number.isFinite(readingPage) || readingPage < 1) return "";
    let bestId = "";
    let bestPage = -1;
    let bestDepth = -1;
    const walk = (nodes: PdfOutlineItem[], depth: number) => {
        for (const item of nodes) {
            if (
                item.page !== null
                && item.page <= readingPage
                && (item.page > bestPage || (item.page === bestPage && depth > bestDepth))
            ) {
                bestPage = item.page;
                bestDepth = depth;
                bestId = item.id;
            }
            if (item.items.length > 0) walk(item.items, depth + 1);
        }
    };
    walk(items, 0);
    return bestId;
}

/**
 * Maps an active outline id to the deepest visible row id so a collapsed
 * chapter still highlights where the reader currently is.
 */
export function resolveVisibleOutlineId(
    items: PdfOutlineItem[],
    activeId: string,
    visibleRows: readonly PdfOutlineRow[],
): string {
    if (!activeId) return "";
    if (visibleRows.some((row) => row.item.id === activeId)) return activeId;
    const visible = new Set(visibleRows.map((row) => row.item.id));
    const ancestors = findOutlineAncestorIds(items, activeId);
    for (let i = ancestors.length - 1; i >= 0; i -= 1) {
        if (visible.has(ancestors[i])) return ancestors[i];
    }
    return "";
}

/** Returns all ancestor ids leading to targetId so the active row can be revealed. */
export function findOutlineAncestorIds(items: PdfOutlineItem[], targetId: string): string[] {
    if (!targetId) return [];
    const path: string[] = [];
    const walk = (nodes: PdfOutlineItem[]): boolean => {
        for (const item of nodes) {
            if (item.id === targetId) return true;
            if (item.items.length > 0) {
                path.push(item.id);
                if (walk(item.items)) return true;
                path.pop();
            }
        }
        return false;
    };
    return walk(items) ? path : [];
}

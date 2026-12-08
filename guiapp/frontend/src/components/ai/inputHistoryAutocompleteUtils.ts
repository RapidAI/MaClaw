/** Max suggestions shown in the history autocomplete list. */
export const INPUT_HISTORY_AUTOCOMPLETE_MAX = 8;

/**
 * Retrieval index over the submitted-prompt history.
 *
 * The composer asks for prefix suggestions on every keystroke, so the lookup
 * must not walk the whole history:
 *
 *  - `buckets` groups the history by its first character, so a prefix query
 *    only visits the rows that can match at all;
 *  - `newestIndexByText` answers "newest row holding this exact text" in
 *    O(1) instead of scanning backwards through every row.
 */
export interface InputHistoryIndex {
    /** History texts, oldest first. */
    readonly texts: readonly string[];
    /** First character -> ascending history indexes whose text starts with it. */
    readonly buckets: Map<string, number[]>;
    /** Exact text -> newest history index holding that text. */
    readonly newestIndexByText: Map<string, number>;
}

/** Build the retrieval index for one version of the history. */
export function buildInputHistoryIndex(texts: readonly string[]): InputHistoryIndex {
    const buckets = new Map<string, number[]>();
    const newestIndexByText = new Map<string, number>();
    for (let index = 0; index < texts.length; index += 1) {
        const text = texts[index];
        if (typeof text !== "string" || !text) continue;
        const head = text[0];
        const bucket = buckets.get(head);
        if (bucket) bucket.push(index);
        else buckets.set(head, [index]);
        // Ascending walk: the last write is the newest row with that text.
        newestIndexByText.set(text, index);
    }
    return { texts, buckets, newestIndexByText };
}

/** Newest-first, de-duplicated prefix hits inside one bucket of history rows. */
function collectPrefixMatches(
    input: string,
    indexes: readonly number[],
    texts: readonly string[],
    max: number,
): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    for (let i = indexes.length - 1; i >= 0; i -= 1) {
        const item = texts[indexes[i]];
        if (typeof item !== "string" || item.length <= input.length) continue;
        if (!item.startsWith(input)) continue;
        if (seen.has(item)) continue;
        seen.add(item);
        out.push(item);
        if (out.length >= max) break;
    }
    return out;
}

/**
 * Find historical inputs that the current draft is a strict prefix of.
 *
 * - empty draft -> no matches
 * - exact full match of a history item -> excluded (nothing left to complete)
 * - newest history first, de-duplicated
 * - scans only the bucket of rows that share the draft's first character
 *
 * `matchHistoryPrefix` is the one-shot form; the composer uses the indexed
 * form so the index is built once per history version instead of per keystroke.
 */
export function matchHistoryPrefix(
    input: string,
    history: readonly string[],
    max = INPUT_HISTORY_AUTOCOMPLETE_MAX,
): string[] {
    if (typeof input !== "string" || !input || max <= 0 || history.length === 0) {
        return [];
    }
    return matchHistoryPrefixInIndex(input, buildInputHistoryIndex(history), max);
}

/** Indexed form of `matchHistoryPrefix`. */
export function matchHistoryPrefixInIndex(
    input: string,
    index: InputHistoryIndex,
    max = INPUT_HISTORY_AUTOCOMPLETE_MAX,
): string[] {
    if (typeof input !== "string" || !input || max <= 0) {
        return [];
    }
    const bucket = index.buckets.get(input[0]);
    if (!bucket || bucket.length === 0) return [];
    return collectPrefixMatches(input, bucket, index.texts, max);
}

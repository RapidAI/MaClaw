/**
 * Flowchart edge labels are lexed in Mermaid's `edgeText` state. That state's
 * text rule is `[^-]|-(?!-)`, so a second `--` is not label text. The closer
 * is `--` plus exactly one of `-`, `>`, `o`, or `x` (`-->`, `---`, `--o`,
 * `--x`). A run is not a closer: `--xx` parses, but the closer keeps one `x`
 * and the next `x` becomes a node. `--output` and `--xray` do the same with
 * the rest of the word (`utput`, `ray`). Anything else (`--detach`) fails to lex.
 *
 * The same lexer already has a way to hold that text. A `"` in `edgeText`
 * pushes the `string` state, whose body is `[^"]+` and therefore may contain
 * `--`. Labels that the text rule cannot consume are emitted as that string.
 * A backtick is not that state (the markdown fence is quote-then-backtick),
 * so a label the model wrapped in backticks is quoted the same way and the
 * wrapping pair is dropped.
 *
 * Pipe labels (`-->|…|`) are the `text` state, which already accepts `--`.
 * They are copied through. Node text, comments, and diagrams that are not
 * flowcharts (sequence, ER `||--o{`, git) are left as written.
 */

const FLOWCHART_HEADER = /^(?:flowchart-elk|flowchart|graph)\b/i;
const FULL_LINK = /^[xo<]?--+[-xo>]+/;
const OPEN_LINK = /^[xo<]?--\s*/;
/** One ending character, matching the flowchart lexer. A `+` here swallows `--xx`. */
const CLOSER = /^\s*[xo<]?--+[-xo>]/;

/** True for a diagram whose labels Mermaid lexes as flowchart text. */
export function isFlowchart(source: string): boolean {
    let frontmatter = false;
    for (const raw of source.split("\n")) {
        const line = raw.trim();
        if (!line || line.startsWith("%%")) continue;
        if (line === "---") {
            frontmatter = !frontmatter;
            continue;
        }
        if (frontmatter) continue;
        return FLOWCHART_HEADER.test(line);
    }
    return false;
}

/** Index just past a `"..."` span. An unclosed quote runs to the end of the line. */
function endOfQuotes(line: string, from: number): number {
    if (line[from] !== '"') return from;
    const end = line.indexOf('"', from + 1);
    return end < 0 ? line.length : end + 1;
}

/**
 * True when some `--` sits outside a double-quoted span the lexer already
 * accepts. Backticks are not that span: `` `加 --detach` `` still fails to lex.
 */
function unquotedHasDoubleDash(label: string): boolean {
    let i = 0;
    while (i < label.length) {
        if (label[i] === '"') {
            i = endOfQuotes(label, i);
            continue;
        }
        if (label.startsWith("--", i)) return true;
        i += 1;
    }
    return false;
}

function endOfShape(line: string, openAt: number): number {
    const closeOf: Record<string, string> = { "[": "]", "(": ")", "{": "}" };
    const stack = [closeOf[line[openAt]]];
    let j = openAt + 1;
    while (j < line.length && stack.length > 0) {
        const c = line[j];
        if (c === '"') {
            j += 1;
            while (j < line.length && line[j] !== '"') j += 1;
            j = Math.min(j + 1, line.length);
            continue;
        }
        if (c === "[" || c === "(" || c === "{") {
            stack.push(closeOf[c]);
            j += 1;
            continue;
        }
        if (c === stack[stack.length - 1]) stack.pop();
        j += 1;
    }
    return j;
}

/**
 * Where a real link closer starts, including the whitespace that belongs to
 * it. `--detach` is not a closer: the character after `--` has to be
 * `-`, `>`, `o`, or `x`, and only one of them. `o` and `x` still are not a
 * closer when the next character continues the word (`--output`, `--xx`):
 * the lexer would keep only that one letter and invent a node from the rest.
 * A closer inside
 * `"..."` or a backtick span is text the model already tried to escape
 * (`"use --> sparingly"`, `` `use --> x` ``).
 */
function closerEndsALink(token: string, following: string | undefined): boolean {
    const last = token[token.length - 1];
    if ((last === "o" || last === "x") && following !== undefined && /[A-Za-z0-9_]/.test(following)) return false;
    return true;
}

function findCloser(line: string, from: number): number {
    let j = from;
    while (j < line.length) {
        const quote = line.indexOf('"', j);
        const tick = line.indexOf("`", j);
        const dash = line.indexOf("--", j);
        let next = dash;
        if (quote >= 0 && (next < 0 || quote < next)) next = quote;
        if (tick >= 0 && (next < 0 || tick < next)) next = tick;
        if (next < 0) return -1;
        if (line[next] === '"') {
            j = endOfQuotes(line, next);
            continue;
        }
        if (line[next] === "`") {
            const end = line.indexOf("`", next + 1);
            j = end < 0 ? next + 1 : end + 1;
            continue;
        }
        const matched = CLOSER.exec(line.slice(next));
        if (matched && closerEndsALink(matched[0], line[next + matched[0].length])) {
            let start = next;
            while (start > from && /\s/.test(line[start - 1])) start -= 1;
            const fromStart = CLOSER.exec(line.slice(start));
            if (fromStart && line.indexOf("--", start) === next && closerEndsALink(fromStart[0], line[start + fromStart[0].length])) {
                return start;
            }
            return next;
        }
        j = next + 2;
    }
    return -1;
}

/** Index just past a `|...|` pipe label, or -1 when the pipe never closes. */
function endOfPipe(line: string, from: number): number {
    if (line[from] !== "|") return -1;
    let j = from + 1;
    while (j < line.length) {
        if (line[j] === '"') {
            j = endOfQuotes(line, j);
            continue;
        }
        if (line[j] === "|") return j + 1;
        j += 1;
    }
    return -1;
}

function quoteLabel(label: string): string {
    let text = label.trim();
    // `` `加 --detach` `` is the model reaching for a fence. The fence the
    // lexer actually has is `"\`...\`"`, so a bare pair is not syntax: drop
    // it and let the drawn label be the words.
    if (text.length >= 2 && text.startsWith("`") && text.endsWith("`") && !text.slice(1, -1).includes("`")) {
        text = text.slice(1, -1).trim();
    }
    // The string body cannot contain a raw quote (`[^"]+`). `&quot;` is not a
    // quote character, so the lexer keeps the label; htmlLabels then shows `"`.
    return `"${text.replace(/"/g, "&quot;")}"`;
}

function quoteFlowchartEdgeLabelsOnLine(line: string): string {
    let out = "";
    let i = 0;
    while (i < line.length) {
        if (line.startsWith("%%", i) && (i === 0 || /\s/.test(line[i - 1]))) {
            out += line.slice(i);
            break;
        }
        const c = line[i];
        if (c === '"') {
            const end = line.indexOf('"', i + 1);
            const next = end < 0 ? line.length : end + 1;
            out += line.slice(i, next);
            i = next;
            continue;
        }
        if (c === "[" || c === "(" || c === "{") {
            const next = endOfShape(line, i);
            out += line.slice(i, next);
            i = next;
            continue;
        }
        // `A>text]` is a one-sided shape. An arrowhead (`-->`, `-.->`, `==>`)
        // is not: treating it as a shape would copy through the next `]` and
        // leave a later `--` label unquoted.
        if (c === ">" && i > 0 && !/[\s\-.|=<]/.test(line[i - 1])) {
            const end = line.indexOf("]", i + 1);
            if (end >= 0) {
                out += line.slice(i, end + 1);
                i = end + 1;
                continue;
            }
        }
        // Pipe text is a different lexer state and may contain `--`.
        if (c === "|") {
            const end = endOfPipe(line, i);
            if (end > i) {
                out += line.slice(i, end);
                i = end;
                continue;
            }
        }
        if (c === "-" || c === "x" || c === "o" || c === "<") {
            const rest = line.slice(i);
            const full = FULL_LINK.exec(rest);
            if (full && full.index === 0) {
                out += full[0];
                i += full[0].length;
                continue;
            }
            const open = OPEN_LINK.exec(rest);
            if (open && open.index === 0 && open[0].includes("--")) {
                const labelStart = i + open[0].length;
                const closerAt = findCloser(line, labelStart);
                const closer = closerAt >= 0 ? CLOSER.exec(line.slice(closerAt)) : null;
                if (closer && closerAt >= 0) {
                    const label = line.slice(labelStart, closerAt);
                    out += open[0];
                    out += unquotedHasDoubleDash(label) ? quoteLabel(label) : label;
                    out += closer[0];
                    i = closerAt + closer[0].length;
                    continue;
                }
            }
        }
        out += c;
        i += 1;
    }
    return out;
}

/**
 * The spans an edge-text label occupies on one line: the text between a `--`
 * opener and the link that closes it.
 *
 * Those spans are the `edgeText` lexer state, which already takes the
 * characters the `text` state cannot, so a repair that rewrites a label has
 * to leave them alone. A `--` that is part of a longer link (`-->`, `---`)
 * opens no label.
 */
export function flowchartEdgeTextSpans(line: string): [number, number][] {
    const spans: [number, number][] = [];
    let i = 0;
    while (i < line.length) {
        const c = line[i];
        if (c === '"') {
            i = endOfQuotes(line, i);
            continue;
        }
        if (c === "-" || c === "x" || c === "o" || c === "<") {
            const rest = line.slice(i);
            const full = FULL_LINK.exec(rest);
            if (full && full.index === 0) {
                i += full[0].length;
                continue;
            }
            const open = OPEN_LINK.exec(rest);
            if (open && open.index === 0 && open[0].includes("--")) {
                const labelStart = i + open[0].length;
                const closerAt = findCloser(line, labelStart);
                if (closerAt >= 0) {
                    spans.push([labelStart, closerAt]);
                    i = closerAt;
                    continue;
                }
            }
        }
        i += 1;
    }
    return spans;
}

/** Quote flowchart edge labels the `edgeText` lexer cannot consume. */
export function quoteFlowchartEdgeLabels(source: string): string {
    if (!source || !isFlowchart(source)) return source;
    return source.split("\n").map(quoteFlowchartEdgeLabelsOnLine).join("\n");
}

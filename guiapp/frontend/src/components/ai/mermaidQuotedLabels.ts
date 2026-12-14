/**
 * A flowchart label — a node's text or a `-->|…|` pipe label — is lexed in
 * Mermaid's `text` state. That state's catch-all rule is
 * `[^\[\]\(\)\{\}\|"]+`, so `[`, `]`, `(`, `)`, `{`, `}` and `|`
 * are each their own token and `"` opens the `string` state. The flowchart
 * grammar has nowhere to put those tokens inside a label, so a label holding
 * one of them fails to parse:
 *
 *     A[mcpServers=[] fs=false]
 *     A -->|session/new<br/>mcpServers=[] fs=false| B
 *
 * The brackets end the label early and the rest of the line is left as
 * garbage, which Mermaid reports as `Parse error on line 3 … got 'SQS'`.
 * The reader sees the source and an error instead of the picture.
 *
 * The `string` state (`"…"`) takes every one of those characters, so the
 * repair is the one the `--` repair already uses: quote the label. The
 * quotes are syntax — the drawing shows the words without them.
 *
 * A label is found the way a reader finds it, not the way the lexer stops.
 * Mermaid ends a shape's text at the first closing bracket, which is why
 * `A[mcpServers=[] fs=false]` never reaches the reader as a picture. The
 * brackets in such a label are balanced, so the label runs to the bracket
 * that closes the shape: `mcpServers=[] fs=false`. A two-character opener
 * (`A[[…]]`, `A([…])`, `A((…))`, `A{{…}}`, `A[/…/]`) carries its own
 * closer, and a quoted span is opaque — the quotes inside it protect their
 * brackets.
 */

import { flowchartEdgeTextSpans, isFlowchart } from "./mermaidFlowEdgeLabels";

/** Openers Mermaid's flowchart lexer knows, and the closer each one carries. */
const SHAPE_OPENERS: { open: string; close: string[] }[] = [
    { open: "[[", close: ["]]"] },
    { open: "((", close: ["))"] },
    { open: "([", close: ["])"] },
    { open: "[(", close: ["])"] },
    { open: "{{", close: ["}}"] },
    // The parallelogram closes with `/]`, the trapezoid that opens the same
    // way closes with `\]`.
    { open: "[/", close: ["/]", "\\]"] },
    { open: "[\\", close: ["\\]"] },
    { open: "[", close: ["]"] },
    { open: "(", close: [")"] },
    { open: "{", close: ["}"] },
];

/** The characters the `text` state cannot swallow as one run of label text. */
const LABEL_BREAKERS = /[[\](){}|"]/;

const CLOSER_OF: Record<string, string> = { "[": "]", "(": ")", "{": "}" };

/**
 * True when the `text` state would chop this label apart.
 *
 * `@` is the odd one out: `@{` opens a shape, so that pair is syntax and
 * must stay. A `@` that hangs off a word is a different token (`user@host`
 * is not label text), while a `@` that stands alone after a space is.
 */
function labelNeedsQuoting(label: string): boolean {
    if (LABEL_BREAKERS.test(label)) return true;
    for (let i = 0; i < label.length; i += 1) {
        if (label[i] !== "@") continue;
        if (i > 0 && !/\s/.test(label[i - 1]) && label[i + 1] !== "{") return true;
    }
    return false;
}

/**
 * True when the label starts inside the `string` state.
 *
 * A quote hands the rest of the label to Mermaid's `string` state, which
 * takes every character the `text` state cannot — the brackets inside it
 * are words again. Such a label is already lexable and must be left as it
 * is: `A["a" and b]` parses today and draws `a and b`, and rewriting it
 * would change the words on the picture.
 */
function startsInStringState(label: string): boolean {
    return label.startsWith('"');
}

/**
 * The label text as syntax: a quote protects the brackets inside it, and a
 * `"` is not a quote character in the label body, so it becomes `&quot;`
 * (htmlLabels decodes it back when the picture is drawn).
 */
function quoteLabelText(label: string): string {
    return `"${label.replace(/"/g, "&quot;")}"`;
}

/** Index just past a `"…"` span. An unclosed quote runs to the end of the line. */
function endOfQuotes(line: string, from: number): number {
    const end = line.indexOf('"', from + 1);
    return end < 0 ? line.length : end + 1;
}

/**
 * Index of the closer that ends a label that starts at `from`, or -1 when
 * the label never closes. A quoted span inside the label is opaque.
 */
function findLabelEnd(line: string, from: number, closes: string[]): number {
    let j = from;
    while (j < line.length) {
        const c = line[j];
        if (c === '"') {
            j = endOfQuotes(line, j);
            continue;
        }
        for (const close of closes) {
            if (line.startsWith(close, j)) return j;
        }
        j += 1;
    }
    return -1;
}

/**
 * Index just past the bracket that closes the shape opening at `at`, or -1
 * when the shape never closes. The brackets inside the label are balanced, so
 * each one closes its own opener and the shape's own closer is the one that
 * ends the label.
 */
function findShapeEnd(line: string, at: number, close: string): number {
    const stack = [close];
    let j = at + 1;
    while (j < line.length) {
        const c = line[j];
        if (c === '"') {
            j = endOfQuotes(line, j);
            continue;
        }
        if (c === "[" || c === "(" || c === "{") {
            stack.push(CLOSER_OF[c]);
            j += 1;
            continue;
        }
        if (c === stack[stack.length - 1]) {
            stack.pop();
            if (!stack.length) return j + 1;
        }
        j += 1;
    }
    return -1;
}

/** Index of the `|` that ends a pipe label that starts at `from`, or -1. */
function findPipeLabelEnd(line: string, from: number): number {
    let j = from + 1;
    while (j < line.length) {
        const c = line[j];
        if (c === '"') {
            j = endOfQuotes(line, j);
            continue;
        }
        if (c === "|") return j;
        j += 1;
    }
    return -1;
}

/** Where the label of the shape opening at `at` starts and ends. */
type LabelSpan = { labelStart: number; labelEnd: number; shapeEnd: number };

function matchShape(line: string, at: number): LabelSpan | null {
    for (const { open, close } of SHAPE_OPENERS) {
        if (!line.startsWith(open, at)) continue;
        if (open.length > 1) {
            // A two-character opener carries its own two-character closer.
            const labelStart = at + open.length;
            const closeAt = findLabelEnd(line, labelStart, close);
            if (closeAt < 0) return null;
            return { labelStart, labelEnd: closeAt, shapeEnd: closeAt + close[0].length };
        }
        const shapeEnd = findShapeEnd(line, at, close[0]);
        if (shapeEnd < 0) return null;
        return { labelStart: at + 1, labelEnd: shapeEnd - 1, shapeEnd };
    }
    // `A>text]` is the one-sided shape: it has an opener but only a closer.
    if (line[at] === ">" && at > 0 && !/[\s\-.|=<]/.test(line[at - 1])) {
        const shapeEnd = findShapeEnd(line, at, "]");
        if (shapeEnd < 0) return null;
        return { labelStart: at + 1, labelEnd: shapeEnd - 1, shapeEnd };
    }
    return null;
}

function quoteTextLabelsOnLine(line: string): string {
    let out = "";
    let i = 0;
    // An edge-text label is the `edgeText` state, which already takes the
    // characters the `text` state cannot. A bracket inside one is part of
    // the words, not the start of a shape.
    const edgeTexts = flowchartEdgeTextSpans(line);
    const inEdgeText = (at: number): boolean => edgeTexts.some(([start, end]) => at >= start && at < end);
    while (i < line.length) {
        // `%%` starts a comment that runs to the end of the line.
        if (line.startsWith("%%", i) && (i === 0 || /\s/.test(line[i - 1]))) {
            out += line.slice(i);
            break;
        }
        const c = line[i];
        // A quoted span in the source: the brackets inside it are text.
        if (c === '"') {
            const next = endOfQuotes(line, i);
            out += line.slice(i, next);
            i = next;
            continue;
        }
        // `@{ shape: … }` is the shape syntax, not a label.
        if (c === "@" && line[i + 1] === "{") {
            const end = findShapeEnd(line, i + 1, "}");
            const next = end < 0 ? line.length : end;
            out += line.slice(i, next);
            i = next;
            continue;
        }
        // A pipe label is the `text` state too: `-->|…|`.
        if (c === "|" && !inEdgeText(i)) {
            const end = findPipeLabelEnd(line, i);
            if (end > i) {
                const label = line.slice(i + 1, end);
                out += labelNeedsQuoting(label) && !startsInStringState(label)
                    ? `|${quoteLabelText(label)}|`
                    : line.slice(i, end + 1);
                i = end + 1;
                continue;
            }
        }
        const shape = inEdgeText(i) ? null : matchShape(line, i);
        if (shape) {
            const label = line.slice(shape.labelStart, shape.labelEnd);
            out += labelNeedsQuoting(label) && !startsInStringState(label)
                ? `${line.slice(i, shape.labelStart)}${quoteLabelText(label)}${line.slice(shape.labelEnd, shape.shapeEnd)}`
                : line.slice(i, shape.shapeEnd);
            i = shape.shapeEnd;
            continue;
        }
        out += c;
        i += 1;
    }
    return out;
}

/**
 * Quote the flowchart labels the `text` lexer state cannot consume.
 *
 * A diagram that already parses is left exactly as it was: only a label that
 * holds a character the lexer would chop is rewritten, and the rewrite is
 * the quoted form Mermaid's own `string` state accepts.
 */
export function quoteMermaidTextLabels(source: string): string {
    // Only the flowchart lexer has these shapes and pipe labels. Another
    // diagram type lexes its own text, and rewriting it would change a
    // diagram that already parses.
    if (!source || !isFlowchart(source)) return source;
    return source.split("\n").map(quoteTextLabelsOnLine).join("\n");
}

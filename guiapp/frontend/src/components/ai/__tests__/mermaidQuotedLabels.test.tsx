/**
 * A flowchart label — a node's text or a `-->|…|` pipe label — is lexed in
 * Mermaid's `text` state, whose catch-all rule leaves `[ ] ( ) { } | "` out
 * of the label text. A label holding one of them fails to parse, and the
 * reader gets the source and a parse error instead of the picture.
 *
 * These cases call the real parser: a rewrite that still fails to lex is not
 * a fix.
 */
import React from "react";
import { render, screen, waitFor } from "@testing-library/react";
import mermaid from "mermaid";
import { beforeAll, describe, expect, it } from "vitest";
import { AssistantMermaidDiagram, sanitizeMermaidCode } from "../AssistantMermaidDiagram";
import { lightTheme } from "../aiAssistantPanelTheme";

/** The diagram from the report: an ACP session, labelled with a JSON payload. */
const ACP = [
    "flowchart LR",
    "  Y[你的 Agent<br/>ACP Client] -->|initialize| S[对方 ACP Agent<br/>stdio 子进程]",
    "  Y -->|session/new<br/>mcpServers=[] fs=false| S",
    "  Y -->|session/prompt| S",
    "  S -->|agent_message_chunk| Y",
    "  S -->|request_permission| Y",
    "  Y -->|全部 reject| S",
].join("\n");

beforeAll(() => {
    mermaid.initialize({ startOnLoad: false, securityLevel: "strict", suppressErrorRendering: true });
});

async function parses(source: string): Promise<boolean> {
    try {
        await mermaid.parse(source);
        return true;
    } catch {
        return false;
    }
}

/** jsdom has no SVG layout engine; Mermaid measures the text it draws. */
function stubSvgLayout(): void {
    const box = () => ({ x: 0, y: 0, width: 120, height: 24, top: 0, left: 0, right: 120, bottom: 24 });
    const svgProto = SVGElement.prototype as unknown as Record<string, unknown>;
    svgProto.getBBox = box;
    svgProto.getComputedTextLength = () => 40;
    Element.prototype.getBoundingClientRect = box as unknown as () => DOMRect;
}

/** The labels the drawing actually shows. */
async function drawnLabels(source: string): Promise<string[]> {
    stubSvgLayout();
    const { svg } = await mermaid.render(`label-${Math.random().toString(36).slice(2)}`, source);
    const labels: string[] = [];
    const pattern = /<span class="(?:nodeLabel|edgeLabel)[^"]*"[^>]*>([\s\S]*?)<\/span>/g;
    let found: RegExpExecArray | null;
    while ((found = pattern.exec(svg))) {
        labels.push(found[1].replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim());
    }
    return labels;
}

describe("flowchart labels the text lexer cannot consume", () => {
    it("quotes a pipe label that holds brackets", async () => {
        expect(await parses(ACP)).toBe(false);
        const next = sanitizeMermaidCode(ACP);
        expect(next).toContain('Y -->|"session/new<br/>mcpServers=[] fs=false"| S');
        expect(await parses(next)).toBe(true);
        expect(await drawnLabels(next)).toContain("session/new mcpServers=[] fs=false");
    });

    it("draws the reported diagram instead of the parse error", async () => {
        stubSvgLayout();
        render(<AssistantMermaidDiagram code={ACP} theme={lightTheme} />);
        await waitFor(() => {
            expect(screen.queryByTestId("assistant-mermaid-diagram")).toBeTruthy();
        });
        expect(screen.queryByTestId("assistant-mermaid-fallback")).toBeNull();
    });

    it("quotes a node label that holds brackets", async () => {
        const source = "flowchart LR\n  A[mcpServers=[] fs=false]";
        expect(await parses(source)).toBe(false);
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A["mcpServers=[] fs=false"]');
        expect(await parses(next)).toBe(true);
        expect(await drawnLabels(next)).toEqual(["mcpServers=[] fs=false"]);
    });

    it("quotes a label that holds a quote, and draws the quote", async () => {
        const source = 'flowchart LR\n  A[say "hi"]';
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A["say &quot;hi&quot;"]');
        expect(await parses(next)).toBe(true);
        expect(await drawnLabels(next)).toEqual(['say "hi"']);
    });

    it("quotes a label that holds an address", async () => {
        const source = "flowchart LR\n  A[user@example.com]";
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A["user@example.com"]');
        expect(await parses(next)).toBe(true);
        expect(await drawnLabels(next)).toEqual(["user@example.com"]);
    });

    it("leaves a shape that parses alone, and keeps its label", async () => {
        const shapes = [
            "A[text]",
            "A(text)",
            "A([text])",
            "A[[text]]",
            "A[(text)]",
            "A((text))",
            "A{text}",
            "A{{text}}",
            "A[/text/]",
            "A[\\text\\]",
            "A>text]",
        ];
        for (const shape of shapes) {
            const source = `flowchart LR\n  ${shape}`;
            expect(await parses(source)).toBe(true);
            expect(sanitizeMermaidCode(source)).toBe(source);
            expect(await drawnLabels(source)).toEqual(["text"]);
        }
    });

    it("repairs the same shape when its label holds brackets, and draws the words", async () => {
        const shapes = [
            "A[a[]b]",
            "A(a[]b)",
            "A([a[]b])",
            "A[[a[]b]]",
            "A[(a[]b)]",
            "A((a[]b))",
            "A{a[]b}",
            "A{{a[]b}}",
            "A[/a[]b/]",
            "A[\\a[]b\\]",
            "A>a[]b]",
        ];
        for (const shape of shapes) {
            const source = `flowchart LR\n  ${shape}`;
            expect(await parses(source)).toBe(false);
            const next = sanitizeMermaidCode(source);
            expect(await parses(next)).toBe(true);
            expect(await drawnLabels(next)).toEqual(["a[]b"]);
        }
    });

    it("leaves a label that is already a string alone", () => {
        const node = 'flowchart LR\n  A["a[]b"]';
        expect(sanitizeMermaidCode(node)).toBe(node);
        const pipe = 'flowchart LR\n  A -->|"a[]b"| B';
        expect(sanitizeMermaidCode(pipe)).toBe(pipe);
    });

    it("leaves a label that starts inside the string state alone", async () => {
        // The quote hands the rest of the label to Mermaid's string state,
        // which already takes the brackets. Rewriting it would change the
        // words on a picture that draws today.
        const source = 'flowchart LR\n  A["a" and b]';
        expect(await parses(source)).toBe(true);
        expect(sanitizeMermaidCode(source)).toBe(source);
        expect(await drawnLabels(source)).toEqual(["a and b"]);
    });

    it("still repairs a label whose quote comes after a word", async () => {
        // Here the label starts as text and the quote opens the string state
        // in the middle: Mermaid cannot lex that, so the label is quoted.
        const source = 'flowchart LR\n  A[say "hi"]';
        expect(await parses(source)).toBe(false);
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A["say &quot;hi&quot;"]');
        expect(await parses(next)).toBe(true);
        expect(await drawnLabels(next)).toEqual(['say "hi"']);
    });

    it("leaves a comment, a link and another diagram type alone", () => {
        const comment = "flowchart LR\n  %% A[x] B\n  A --> B";
        expect(sanitizeMermaidCode(comment)).toBe(comment);
        const link = 'flowchart LR\n  A --> B\n  click A "https://host/a?b=1" "tip"';
        expect(sanitizeMermaidCode(link)).toBe(link);
        const sequence = "sequenceDiagram\n  U->>N: use --detach";
        expect(sanitizeMermaidCode(sequence)).toBe(sequence);
        const er = "erDiagram\n  USER ||--o{ ORDER : places";
        expect(sanitizeMermaidCode(er)).toBe(er);
    });

    it("leaves an edge label alone: the edgeText state already takes brackets", async () => {
        const source = "flowchart LR\n  A -- a[]b --> B";
        expect(await parses(source)).toBe(true);
        expect(sanitizeMermaidCode(source)).toBe(source);
        expect(await drawnLabels(source)).toEqual(["a[]b", "A", "B"]);
    });

    it("leaves a bracketed group inside an edge label alone", async () => {
        const source = "flowchart LR\n  A -- x[a[]b]y --> B";
        expect(await parses(source)).toBe(true);
        expect(sanitizeMermaidCode(source)).toBe(source);
        expect(await drawnLabels(source)).toEqual(["x[a[]b]y", "A", "B"]);
    });

    it("still repairs a node on a line that also carries an edge label", async () => {
        // The `--` inside the edge label is the older repair's business; the
        // node at the end of the line is this one's.
        const source = "flowchart LR\n  A -- 加 --detach --> B[a[]b]";
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A -- "加 --detach" --> B["a[]b"]');
        expect(await parses(next)).toBe(true);
    });
});

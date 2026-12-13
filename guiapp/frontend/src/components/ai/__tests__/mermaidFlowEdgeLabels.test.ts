/**
 * Flowchart edge labels go through Mermaid's edgeText lexer, which rejects a
 * second `--`. The sanitizer quotes that label so the string state accepts it.
 * These cases call the real parser: a rewrite that still fails to lex is not a fix.
 */
import mermaid from "mermaid";
import { beforeAll, describe, expect, it } from "vitest";
import { sanitizeMermaidCode } from "../AssistantMermaidDiagram";
import { typesetMermaidLabelMath } from "../mermaidLabelMath";

const WORKTREE = `graph LR
A[git worktree add] --> B{给了分支名?}
B -- 没给 --> C[用路径末段新建分支]
B -- 给了已存在分支 --> D[检出该分支,不新建]
B -- 加 -b --> E[新建指定分支]
B -- 加 --detach --> F[游离 HEAD,无分支]`;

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

type FlowFacts = {
    vertices: string[];
    edges: { start: string; end: string; text: string; type: string }[];
};

async function flowFacts(source: string): Promise<FlowFacts> {
    const api = (mermaid as unknown as {
        mermaidAPI: {
            getDiagramFromText: (text: string) => Promise<{
                db: {
                    getVertices: () => Map<string, { text?: string }>;
                    getEdges: () => Array<{ start: string; end: string; text: string; type: string }>;
                };
            }>;
        };
    }).mermaidAPI;
    const diagram = await api.getDiagramFromText(source);
    return {
        vertices: [...diagram.db.getVertices().keys()],
        edges: diagram.db.getEdges().map((edge) => ({
            start: edge.start,
            end: edge.end,
            text: edge.text,
            type: edge.type,
        })),
    };
}

describe("flowchart edge labels that contain a link token", () => {
    it("quotes only the label the edgeText rule cannot consume", () => {
        const next = sanitizeMermaidCode(WORKTREE);
        expect(next).toContain('B -- "加 --detach" --> F[游离 HEAD,无分支]');
        expect(next).toContain("B -- 没给 --> C[用路径末段新建分支]");
        expect(next).toContain("B -- 给了已存在分支 --> D[检出该分支,不新建]");
        expect(next).toContain("B -- 加 -b --> E[新建指定分支]");
        expect(next).toContain("A[git worktree add] --> B{给了分支名?}");
        expect(next).not.toContain("加 --detach -->");
    });

    it("is rejected by mermaid until the label is a string, then it parses", async () => {
        expect(await parses(WORKTREE)).toBe(false);
        expect(await parses(sanitizeMermaidCode(WORKTREE))).toBe(true);
    });

    it("draws the label text, including the link token", async () => {
        const box = () => ({ x: 0, y: 0, width: 120, height: 24, top: 0, left: 0, right: 120, bottom: 24 });
        const svgProto = SVGElement.prototype as unknown as Record<string, unknown>;
        svgProto.getBBox = box;
        svgProto.getComputedTextLength = () => 40;
        Element.prototype.getBoundingClientRect = box as unknown as () => DOMRect;
        const prepared = typesetMermaidLabelMath(sanitizeMermaidCode(WORKTREE));
        const { svg } = await mermaid.render("edge-label-detach", prepared);
        expect(svg).toContain("--detach");
        expect(svg).toContain("没给");
        expect(svg).not.toContain("Lexical error");
    });

    it("leaves a label that is already a string, and a -- inside a node", () => {
        const quoted = 'flowchart LR\n  B -- "加 --detach" --> F';
        expect(sanitizeMermaidCode(quoted)).toBe(quoted);
        const node = "flowchart LR\n  A[git --detach] --> B";
        expect(sanitizeMermaidCode(node)).toBe(node);
    });

    it("keeps an arrow that is already inside a quoted edge label", () => {
        const source = 'flowchart LR\n  A -- "use --> sparingly" --> B';
        expect(sanitizeMermaidCode(source)).toBe(source);
    });

    it("quotes a label that mixes prose quotes with a link token", async () => {
        const source = 'flowchart LR\n  B -- say "hi" --flag --> C';
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  B -- "say &quot;hi&quot; --flag" --> C');
        expect(await parses(next)).toBe(true);
        // The diagram stores the entity. htmlLabels decodes it, so the drawing shows a quote.
        expect((await flowFacts(next)).edges[0]?.text).toBe("say &quot;hi&quot; --flag");
        const box = () => ({ x: 0, y: 0, width: 120, height: 24, top: 0, left: 0, right: 120, bottom: 24 });
        const svgProto = SVGElement.prototype as unknown as Record<string, unknown>;
        svgProto.getBBox = box;
        svgProto.getComputedTextLength = () => 40;
        Element.prototype.getBoundingClientRect = box as unknown as () => DOMRect;
        const { svg } = await mermaid.render("edge-label-quote", typesetMermaidLabelMath(next));
        expect(svg).toContain("hi");
        expect(svg).toContain("--flag");
        expect(svg).not.toContain("&quot;");
        expect(svg).not.toContain("&amp;quot;");
    });

    it("quotes one label on a line that also has a plain edge, including inside a subgraph", () => {
        const source = "flowchart LR\n  A -- ok --> B -- bad --flag --> C\n  subgraph g\n    B -- 加 --detach --> F\n  end";
        const next = sanitizeMermaidCode(source);
        expect(next).toContain('A -- ok --> B -- "bad --flag" --> C');
        expect(next).toContain('B -- "加 --detach" --> F');
        expect(sanitizeMermaidCode("flowchart LR\n  A -- text --- B")).toBe("flowchart LR\n  A -- text --- B");
    });

    it("does not rewrite diagrams whose -- is syntax", () => {
        const sequence = "sequenceDiagram\n  U->>N: use --detach";
        expect(sanitizeMermaidCode(sequence)).toBe(sequence);
        const er = "erDiagram\n  USER ||--o{ ORDER : places";
        expect(sanitizeMermaidCode(er)).toBe(er);
        const state = "stateDiagram-v2\n  [*] --> Idle";
        expect(sanitizeMermaidCode(state)).toBe(state);
    });

    it("still canonicalises a flowchart keyword and quotes in the same pass", () => {
        const source = "Graph LR\n  B -- 加 --force --> F";
        expect(sanitizeMermaidCode(source)).toBe('graph LR\n  B -- "加 --force" --> F');
    });

    it("leaves a pipe label alone, including one that shares the line with a later edge", async () => {
        const pipe = 'flowchart LR\n  A -->|"加 --detach"| B';
        expect(sanitizeMermaidCode(pipe)).toBe(pipe);
        expect(await parses(pipe)).toBe(true);
        const chained = "flowchart LR\n  A -->|加 --detach| B -- 加 --force --> C[end]";
        expect(sanitizeMermaidCode(chained)).toBe('flowchart LR\n  A -->|加 --detach| B -- "加 --force" --> C[end]');
        expect(await parses(sanitizeMermaidCode(chained))).toBe(true);
    });

    it("quotes a text edge that follows a dotted arrow into a bracket node", async () => {
        const source = "flowchart LR\n  A(start) -.-> B -- 加 --detach --> C[end]";
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A(start) -.-> B -- "加 --detach" --> C[end]');
        expect(await parses(next)).toBe(true);
    });

    it("quotes each text edge of a chain, and keeps one that is already a string", () => {
        const source = 'flowchart LR\n  A -- "a --b" --> B -- c --d --> C';
        expect(sanitizeMermaidCode(source)).toBe('flowchart LR\n  A -- "a --b" --> B -- "c --d" --> C');
        const one = "flowchart LR\n  A --> B -- 加 --detach --> C";
        expect(sanitizeMermaidCode(one)).toContain('B -- "加 --detach" --> C');
    });

    it("turns a backtick-wrapped label into the string state and drops the fence", async () => {
        const source = "flowchart LR\n  A -- `加 --detach` --> F";
        const next = sanitizeMermaidCode(source);
        expect(next).toBe('flowchart LR\n  A -- "加 --detach" --> F');
        expect(await parses(next)).toBe(true);
        const fence = 'flowchart LR\n  A -- "`加 --detach`" --> F';
        expect(sanitizeMermaidCode(fence)).toBe(fence);
        expect(await parses(fence)).toBe(true);
    });

    it("quotes a flag the closer would split into a circle or cross and a node", async () => {
        const output = "flowchart LR\n  A -- hello --output --> B";
        expect((await flowFacts(output)).vertices).toContain("utput");
        const quoted = sanitizeMermaidCode(output);
        expect(quoted).toBe('flowchart LR\n  A -- "hello --output" --> B');
        const fixed = await flowFacts(quoted);
        expect(fixed.vertices).toEqual(["A", "B"]);
        expect(fixed.edges).toEqual([{ start: "A", end: "B", text: "hello --output", type: "arrow_point" }]);

        const ray = "flowchart LR\n  A -- hello --xray --> B";
        expect(sanitizeMermaidCode(ray)).toBe('flowchart LR\n  A -- "hello --xray" --> B');
        expect((await flowFacts(sanitizeMermaidCode(ray))).vertices).toEqual(["A", "B"]);

        const both = "flowchart LR\n  A -- say --detach and --output --> B";
        expect(await parses(both)).toBe(false);
        const bothQuoted = sanitizeMermaidCode(both);
        expect(bothQuoted).toBe('flowchart LR\n  A -- "say --detach and --output" --> B');
        const bothFacts = await flowFacts(bothQuoted);
        expect(bothFacts.vertices).toEqual(["A", "B"]);
        expect(bothFacts.edges[0]?.text).toBe("say --detach and --output");

        // The ending class is one character. A second `x` is the rest of the word.
        const doubled = "flowchart LR\n  A -- hello --xx --> B";
        expect((await flowFacts(doubled)).vertices).toEqual(["A", "x", "B"]);
        expect(sanitizeMermaidCode(doubled)).toBe('flowchart LR\n  A -- "hello --xx" --> B');
        expect(await flowFacts(sanitizeMermaidCode(doubled))).toMatchObject({
            vertices: ["A", "B"],
            edges: [{ start: "A", end: "B", text: "hello --xx", type: "arrow_point" }],
        });

        const gluedFlag = "flowchart LR\n  A -- hello --ox--> B";
        expect(await parses(gluedFlag)).toBe(false);
        expect(sanitizeMermaidCode(gluedFlag)).toBe('flowchart LR\n  A -- "hello --ox"--> B');
        expect((await flowFacts(sanitizeMermaidCode(gluedFlag))).vertices).toEqual(["A", "B"]);
    });

    it("keeps a real circle or cross link, including one glued to its node", async () => {
        const circle = "flowchart LR\n  A -- hello --o B";
        const cross = "flowchart LR\n  A -- hello --x B";
        const glued = "flowchart LR\n  A -- hello --oB";
        expect(sanitizeMermaidCode(circle)).toBe(circle);
        expect(sanitizeMermaidCode(cross)).toBe(cross);
        expect(sanitizeMermaidCode(glued)).toBe(glued);
        expect(await flowFacts(circle)).toMatchObject({
            vertices: ["A", "B"],
            edges: [{ start: "A", end: "B", text: "hello", type: "arrow_circle" }],
        });
        expect(await flowFacts(glued)).toMatchObject({
            vertices: ["A", "B"],
            edges: [{ start: "A", end: "B", text: "hello", type: "arrow_circle" }],
        });
        const afterPipe = "flowchart LR\n  A -->|open| B -- 加 --output --> C";
        expect(sanitizeMermaidCode(afterPipe)).toBe('flowchart LR\n  A -->|open| B -- "加 --output" --> C');
        expect((await flowFacts(sanitizeMermaidCode(afterPipe))).vertices).toEqual(["A", "B", "C"]);

        // Doubled endings are written `o--o` / `x--x`, not `--oo` / `--xx`.
        // `--o-->` is a broken arrow and stays one: `>` does not continue a word.
        for (const link of ["flowchart LR\n  A o--o B", "flowchart LR\n  A x--x B", "flowchart LR\n  A <--> B", "flowchart LR\n  A -- hello --o--> B"]) {
            expect(sanitizeMermaidCode(link)).toBe(link);
        }
        expect(await flowFacts("flowchart LR\n  A o--o B")).toMatchObject({
            edges: [{ start: "A", end: "B", text: "", type: "double_arrow_circle" }],
        });
    });

    it("quotes a label with no space after the opener, a parenthetical flag, and an arrow inside backticks", async () => {
        const tight = "flowchart LR\n  B --加 --detach --> F";
        expect(sanitizeMermaidCode(tight)).toBe('flowchart LR\n  B --"加 --detach" --> F');
        expect(await flowFacts(sanitizeMermaidCode(tight))).toMatchObject({
            vertices: ["B", "F"],
            edges: [{ start: "B", end: "F", text: "加 --detach", type: "arrow_point" }],
        });
        const paren = "flowchart LR\n  A -- (note --flag) --> B";
        expect(sanitizeMermaidCode(paren)).toBe('flowchart LR\n  A -- "(note --flag)" --> B');
        expect((await flowFacts(sanitizeMermaidCode(paren))).edges[0]?.text).toBe("(note --flag)");
        const node = "flowchart LR\n  A(git --detach) --> B";
        expect(sanitizeMermaidCode(node)).toBe(node);
        expect((await flowFacts(node)).vertices).toContain("A");
        const ticks = "flowchart LR\n  A -- `use --> sparingly` --> B";
        expect(sanitizeMermaidCode(ticks)).toBe('flowchart LR\n  A -- "use --> sparingly" --> B');
        expect(await flowFacts(sanitizeMermaidCode(ticks))).toMatchObject({
            vertices: ["A", "B"],
            edges: [{ start: "A", end: "B", text: "use --> sparingly", type: "arrow_point" }],
        });
    });

    it("does not rewrite thick or dotted labels, whose text rules already accept --", async () => {
        const thick = "flowchart LR\n  A == 加 --detach ==> B";
        expect(sanitizeMermaidCode(thick)).toBe(thick);
        expect(await parses(thick)).toBe(true);
        const dotted = "flowchart LR\n  A -. 加 --detach .-> B";
        expect(sanitizeMermaidCode(dotted)).toBe(dotted);
        expect(await parses(dotted)).toBe(true);
    });
});

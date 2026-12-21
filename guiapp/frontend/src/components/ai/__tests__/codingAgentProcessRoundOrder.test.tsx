// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CodingAgentProcessTimeline } from "../CodingAgentProcessTimeline";

const event = (fields: Record<string, unknown>) => `Coding Agent Event: ${JSON.stringify({
    version: 1,
    agent: "coding",
    phase: "running",
    task_id: "T1",
    turn_id: "turn-1",
    round: 1,
    ...fields,
})}`;

const row = (id: string, content: string) => ({
    id,
    sequence: 1,
    kind: "progress" as const,
    content,
    timestamp: 1_000,
});

/**
 * One model round reads the way the session agent's turn reads: the goal
 * the model stated, the thinking behind it, the calls it made, and the
 * line that closes the round with what it did.
 */
describe("coding round order", () => {
    it("reads goal, thinking, calls, then what the round did", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("goal", event({ event: "assistant_note", detail: "先修好 DNS 解析" })),
                    {
                        id: "think-1",
                        sequence: 2,
                        kind: "thinking",
                        content: "先看解析在哪一步丢了。",
                        timestamp: 1_000,
                    },
                    row("run", event({
                        event: "tool_finished",
                        detail: "bash",
                        outcome: "success",
                        command: "go test ./...",
                    })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                goalText="修好 DNS 解析"
                lastThinkingIndex={-1}
                live
            />,
        );

        const goal = screen.getByTestId("coding-agent-process-narration");
        const thought = screen.getByTestId("coding-agent-thought");
        const detail = screen.getByTestId("coding-agent-process-detail");
        const summary = screen.getByTestId("coding-agent-round-summary");

        expect(goal.textContent || "").toContain("先修好 DNS 解析");
        expect(goal.compareDocumentPosition(thought) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(thought.compareDocumentPosition(detail) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        // The round closes with what it did.
        expect(detail.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(summary.textContent || "").toContain("执行 1 条命令");
    });

    it("gives each counted operation of the closing line its own mark", () => {
        // The closing line is read fragment by fragment: the mark in front of
        // each fragment names the operation that fragment counts, instead of
        // every line wearing the same brain glyph.
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("read", event({ event: "tool_finished", detail: "Read", outcome: "success", files: ["src/a.ts"] })),
                    row("search", event({ event: "tool_finished", detail: "Search", outcome: "success", target: "parseDNS" })),
                    row("tool", event({ event: "tool_finished", detail: "weather_probe", outcome: "success" })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
            />,
        );

        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.textContent || "").toContain("查看 1 个文件");
        expect(summary.textContent || "").toContain("搜索 1 次");
        expect(summary.textContent || "").toContain("使用 1 个工具");
        expect(summary.querySelector('[data-process-icon="read"]')).toBeTruthy();
        expect(summary.querySelector('[data-process-icon="search"]')).toBeTruthy();
        expect(summary.querySelector('[data-process-icon="other"]')).toBeTruthy();
        // No thinking happened in this round, so no brain mark either.
        expect(summary.querySelector('[data-process-icon="brain"]')).toBeNull();
    });

    it("wears the running activity's own mark on the live prefix", () => {
        // The panel resolves the in-flight activity (正在访问模型 …); the
        // prefix fragment carries that operation's mark, not the tool wrench.
        render(
            <CodingAgentProcessTimeline
                items={[row("search", event({ event: "tool_started", detail: "Search", target: "parseDNS" }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
                liveStatusPrefix="正在访问模型 xAI-Grok grok-4.7 模型"
                liveStatusPrefixKind="model"
            />,
        );

        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.textContent || "").toContain("正在访问模型 xAI-Grok grok-4.7 模型");
        expect(summary.querySelector('[data-process-icon="model"]')).toBeTruthy();
        expect(summary.querySelector('[data-process-icon="search"]')).toBeTruthy();
    });

    it("leaves the closing line to its counts when the panel's own live bar shows the status", () => {
        // The workbench paints the status on its trailing live bar under the
        // transcript (正在访问模型 …). Repeating the same words in front of the
        // counts put them on two consecutive lines (2026-12-18 operator report).
        const view = render(
            <CodingAgentProcessTimeline
                items={[row("search", event({ event: "tool_finished", detail: "Search", outcome: "success", target: "parseDNS" }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
                liveStatusPrefix="正在访问模型 xAI-Grok grok-4.7 模型"
                liveStatusPrefixKind="model"
                liveStatusShownElsewhere
            />,
        );

        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.textContent || "").toContain("搜索 1 次");
        expect(summary.textContent || "").not.toContain("正在访问模型");
        expect(summary.querySelector('[data-process-icon="model"]')).toBeNull();
        view.unmount();

        // The round's own running-tool prefix yields the same way.
        render(
            <CodingAgentProcessTimeline
                items={[row("edit", event({ event: "tool_started", detail: "edit_file", target: "src/a.ts" }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
                liveStatusShownElsewhere
            />,
        );
        const running = screen.getByTestId("coding-agent-round-summary");
        expect(running.textContent || "").toContain("修改 1 个文件");
        expect(running.textContent || "").not.toContain("正在编辑");
    });

    it("keeps the live status off a history round the reader opened", () => {
        // The live status describes the in-flight round — the last one,
        // which auto-open opens. A round the reader opened while the turn
        // runs must not claim it: its closing line would read 正在思考 over
        // finished work.
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("r1", event({ round: 1, event: "tool_finished", detail: "bash", outcome: "success", command: "go test ./..." })),
                    { id: "think-blank", sequence: 2, kind: "thinking", content: "", timestamp: 2_000 },
                    row("r2", event({ round: 2, event: "tool_started", detail: "bash", command: "go vet ./..." })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={1}
                liveLabel="正在思考"
                live
            />,
        );

        // The in-flight round is auto-opened and carries the live status:
        // its thought has not written anything yet (no header paints), so
        // the closing line is the trail's only live mark.
        const summaries = screen.getAllByTestId("coding-agent-round-summary");
        expect(summaries).toHaveLength(2);
        expect(summaries[1].textContent || "").toContain("正在思考");

        // The reader opens the finished round: its closing line keeps the
        // counts only.
        fireEvent.click(summaries[0]);
        const reopened = screen.getAllByTestId("coding-agent-round-summary");
        expect(reopened[0].textContent || "").toContain("执行 1 条命令");
        expect(reopened[0].textContent || "").not.toContain("正在思考");
        expect(reopened[1].textContent || "").toContain("正在思考");
    });

    it("keeps the switch's chevron on a folded round", () => {
        const { container } = render(
            <CodingAgentProcessTimeline
                items={[row("run", event({
                    event: "tool_finished",
                    detail: "bash",
                    outcome: "success",
                    command: "go test ./...",
                }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
            />,
        );

        // The closing line is the switch that opens the rows, so a folded
        // round keeps the chevron that says so.
        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.getAttribute("aria-expanded")).toBe("false");
        expect(container.querySelector(".caps-process-summary-chevron")).toBeTruthy();
    });

    it("counts each painted thought block when a call splits them", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    {
                        id: "think-1",
                        sequence: 1,
                        kind: "thinking",
                        content: "先看入口。",
                        timestamp: 1_000,
                    },
                    row("run-1", event({
                        event: "tool_finished",
                        detail: "bash",
                        outcome: "success",
                        command: "ls",
                    })),
                    {
                        id: "think-2",
                        sequence: 3,
                        kind: "thinking",
                        content: "再读实现。",
                        timestamp: 2_000,
                    },
                    row("run-2", event({
                        event: "tool_finished",
                        detail: "bash",
                        outcome: "success",
                        command: "cat a.go",
                    })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                goalText="检查入口与实现"
                lastThinkingIndex={-1}
            />,
        );

        // The call between the two thoughts is a real boundary: two blocks,
        // and the closing line names both of them.
        expect(screen.getAllByTestId("coding-agent-thought")).toHaveLength(2);
        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.textContent || "").toContain("思考 2 次");
        expect(summary.textContent || "").toContain("执行 2 条命令");
    });

    it("gives the static status line the same box width as the switch", () => {
        // The status line is a div, and a div is content-box without a reset:
        // width: 100% plus the side padding would stick out past the block.
        // The button it replaces is border-box by default.
        const css = readFileSync(
            join(process.cwd(), "src/styles/partials/90-im-channels-markdown.css"),
            "utf8",
        );
        const rule = css.split("\n").find((line) => line.startsWith(".caps-process-round-summary {")) || "";
        expect(rule).toContain("box-sizing: border-box");
    });

    it("leaves a round with no rows to fold as a plain status line", () => {
        const { container } = render(
            <CodingAgentProcessTimeline
                items={[
                    row("goal", event({ event: "assistant_note", detail: "先修好 DNS 解析" })),
                    {
                        id: "think-1",
                        sequence: 2,
                        kind: "thinking",
                        content: "先看解析在哪一步丢了。",
                        timestamp: 1_000,
                    },
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                goalText="修好 DNS 解析"
                lastThinkingIndex={-1}
            />,
        );

        // No tool rows behind the line: a button and a chevron would promise
        // an open that has nothing to show.
        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.tagName).toBe("DIV");
        expect(summary.getAttribute("aria-expanded")).toBeNull();
        expect(summary.textContent || "").toContain("思考 1 次");
        expect(container.querySelector(".caps-process-summary-chevron")).toBeNull();
    });

    it("renders inline code in the narration line", () => {
        // The narration is the model's own sentence. Its code spans have to
        // read as code, with the delimiters gone.
        const detail = `而 \`DEBUG_POSTFIX "d"\` 让 Debug 产物改名。`;
        render(
            <CodingAgentProcessTimeline
                items={[row("goal", event({ event: "assistant_note", detail }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
            />,
        );

        const narration = screen.getByTestId("coding-agent-process-narration");
        const code = narration.querySelector("code") as HTMLElement;
        expect(code.textContent).toBe('DEBUG_POSTFIX "d"');
        expect(narration.textContent).not.toContain("`");
    });

    it("renders an escaped code span in the narration line", () => {
                const detail = "\\`Say\\` 是 printf 风格，需要改成 \\`.c_str()\\`：";
        render(
            <CodingAgentProcessTimeline
                items={[row("goal", event({ event: "assistant_note", detail }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
            />,
        );

        const narration = screen.getByTestId("coding-agent-process-narration");
        const codes = Array.from(narration.querySelectorAll("code")).map((node) => node.textContent);
        expect(codes).toEqual(["Say", ".c_str()"]);
        expect(narration.textContent).not.toContain("\\");
    });
    it("keeps a code span from crossing a line break in the narration", () => {
        const detail = "第一行 `code\n第二行 `tail";
        render(
            <CodingAgentProcessTimeline
                items={[row("goal", event({ event: "assistant_note", detail }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
            />,
        );

        const narration = screen.getByTestId("coding-agent-process-narration");
        expect(narration.querySelectorAll("code").length).toBe(0);
    });
    it("keeps two code chips on two narration lines apart", () => {
        const detail = "第一行 `a`\n第二行 `b`";
        render(
            <CodingAgentProcessTimeline
                items={[row("goal", event({ event: "assistant_note", detail }))]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
            />,
        );

        const narration = screen.getByTestId("coding-agent-process-narration");
        const codes = Array.from(narration.querySelectorAll("code")).map((node) => node.textContent);
        expect(codes).toEqual(["a", "b"]);
    });

    it("merges consecutive thoughts into one block instead of a wall of rows", () => {
        const items = [
            row("goal", event({ event: "assistant_note", detail: "先读这篇文档" })),
            { id: "t1", sequence: 2, kind: "thinking" as const, content: "正文没抓全。", timestamp: 1_000, startedAt: 1_000 },
            { id: "t2", sequence: 3, kind: "thinking" as const, content: "换个镜像源。", timestamp: 2_000, startedAt: 2_000 },
            { id: "t3", sequence: 4, kind: "thinking" as const, content: "试打印页。", timestamp: 3_000, startedAt: 3_000 },
            {
                ...row("run", event({ event: "tool_finished", detail: "web_fetch", outcome: "success" })),
                timestamp: 6_000,
                startedAt: 6_000,
            },
        ];
        const theme = { text: "#111827", fieldLabel: "#6b7280" } as never;
        const { rerender } = render(
            <CodingAgentProcessTimeline
                items={items}
                theme={theme}
                lang="zh-Hans"
                goalText="先读这篇文档"
                lastThinkingIndex={3}
                liveLabel="正在思考"
                live
            />,
        );

        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(1);
        expect(thoughts[0].textContent).toContain("正文没抓全。");
        expect(thoughts[0].textContent).toContain("换个镜像源。");
        expect(thoughts[0].textContent).toContain("试打印页。");
        expect(thoughts[0].getAttribute("data-live")).toBe("true");
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("正在思考");
        expect(screen.getByTestId("coding-agent-round-summary").textContent).toContain("思考 1 次");

        // Once the turn settles the block folds, and its clock spans the whole
        // merged thought: first row to the tool call that ended the thinking.
        rerender(
            <CodingAgentProcessTimeline
                items={items}
                theme={theme}
                lang="zh-Hans"
                goalText="先读这篇文档"
                lastThinkingIndex={-1}
                live={false}
            />,
        );
        const settled = screen.getByTestId("coding-agent-thought");
        expect(screen.getAllByTestId("coding-agent-thought")).toHaveLength(1);
        expect(settled.getAttribute("data-live")).toBe("false");
        expect(settled.textContent).toContain("· 5.0s");
    });

    it("promotes the first thought's purpose sentence to the goal row", () => {
        // The turn stated its purpose in its first thinking paragraph and
        // no request or task title names the goal: the sentence becomes the
        // goal row instead of staying buried in a thinking body.
        render(
            <CodingAgentProcessTimeline
                items={[
                    {
                        id: "think-1",
                        sequence: 1,
                        kind: "thinking",
                        content: "我先查看当前工作区与远端状态，再决定本轮审查范围。",
                        timestamp: 1_000,
                    },
                    row("run", event({
                        event: "tool_finished",
                        detail: "bash",
                        outcome: "success",
                        command: "go test ./...",
                    })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );

        const goal = screen.getByTestId("coding-agent-process-goal");
        expect(goal.textContent || "").not.toContain("目标");
        expect(goal.textContent || "").toContain("我先查看当前工作区与远端状态");
        // The thought it came from is not painted twice: the row was all
        // goal, so it drops out of the blocks and the count follows.
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();
        expect(screen.getByTestId("coding-agent-round-summary").textContent).not.toContain("思考");
    });

    it("keeps the thinking row when the request already names the goal", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    {
                        id: "think-1",
                        sequence: 1,
                        kind: "thinking",
                        content: "我先查看当前工作区与远端状态，再决定本轮审查范围。",
                        timestamp: 1_000,
                    },
                    row("run", event({
                        event: "tool_finished",
                        detail: "bash",
                        outcome: "success",
                        command: "go test ./...",
                    })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                goalText="审查未提交的改动"
                live
            />,
        );

        // The request wins the goal row, so the thought keeps its text.
        const goal = screen.getByTestId("coding-agent-process-goal");
        expect(goal.textContent || "").toContain("审查未提交的改动");
        expect(screen.getByTestId("coding-agent-thought").textContent || "").toContain("我先查看当前工作区与远端状态");
    });

    it("keeps the thinking title static while a call runs, with the status on the summary", () => {
        // The live status used to ride the thought's own title: a thinking
        // body headed 正在调用工具 read as the thought calling the tool
        // (2026-12-16). Now the title stays 思考过程, the block stays open so
        // the reader keeps what they were reading, and the running status —
        // with the specific tool name — paints on the round's aggregate line.
        render(
            <CodingAgentProcessTimeline
                items={[
                    {
                        id: "think-1",
                        sequence: 1,
                        kind: "thinking",
                        content: "先看解析在哪一步丢了。",
                        timestamp: 1_000,
                    },
                    row("run", event({ event: "tool_started", detail: "bash", command: "go test ./..." })),
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={0}
                goalText="修 DNS 解析"
                liveLabel="正在调用工具"
                liveStatusPrefix="正在调用工具 go test ./..."
                live
            />,
        );

        const thought = screen.getByTestId("coding-agent-thought");
        expect(thought.getAttribute("data-live")).toBe("false");
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("思考过程");
        // No live dot inside the thought: the pulse belongs to the running
        // tool row below, which is genuinely live.
        expect(thought.querySelector('[data-testid="coding-agent-process-live-dot"]')).toBeNull();
        // Still open: the reader keeps the thinking that led to the call.
        expect(thought).toHaveProperty("open", true);
        expect(screen.getByTestId("coding-agent-round-summary").textContent).toContain("正在调用工具 go test ./...");
    });

    it("never paints a settled blank thought as a bare header", () => {
        // A thought row whose text is only chrome (a rule, a step banner) is
        // blank: a bare 思考过程 header with no body under it is stranded
        // noise (the operator struck it through in the annotated trail).
        render(
            <CodingAgentProcessTimeline
                items={[
                    {
                        id: "blank-thought",
                        sequence: 1,
                        kind: "thinking",
                        content: "---",
                        timestamp: 1_000,
                    },
                    {
                        id: "think-2",
                        sequence: 2,
                        kind: "thinking",
                        content: "压缩后重新开始思考。",
                        timestamp: 3_000,
                    },
                ]}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                goalText="修 DNS 解析"
                live
            />,
        );

        // Only the real thought paints; the blank row reserves no slot and
        // does not split the two phases apart.
        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(1);
        expect(thoughts[0].textContent || "").toContain("压缩后重新开始思考");
    });

    it("paints a bounded window of rounds and expands the rest on demand", () => {
        // A long turn makes one round per model call; painting all of them
        // put ~70k DOM nodes under one bubble and starved the main thread
        // (the 2026-12-21 report). The window paints the newest rounds and
        // one elision row names the folded rest.
        const items = Array.from({ length: 30 }, (_, i) => (
            row(`run-${i + 1}`, event({
                event: "tool_finished",
                detail: "bash",
                outcome: "success",
                command: `cmd ${i + 1}`,
                round: i + 1,
            }))
        ));
        render(
            <CodingAgentProcessTimeline
                items={items}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                goalText="封装 SDK"
                lastThinkingIndex={-1}
                live
            />,
        );

        expect(screen.getAllByTestId("coding-agent-process-round")).toHaveLength(24);
        const expand = screen.getByTestId("coding-agent-trail-expand");
        expect(expand.textContent || "").toContain("6");

        // The newest round is in the window: the live round never folds.
        const rounds = screen.getAllByTestId("coding-agent-process-round");
        expect(rounds[rounds.length - 1].textContent || "").toContain("cmd 30");

        fireEvent.click(expand);
        expect(screen.getAllByTestId("coding-agent-process-round")).toHaveLength(30);
        expect(screen.queryByTestId("coding-agent-trail-expand")).toBeNull();
    });

    it("paints every round when the trail fits the window", () => {
        const items = Array.from({ length: 10 }, (_, i) => (
            row(`run-${i + 1}`, event({
                event: "tool_finished",
                detail: "bash",
                outcome: "success",
                command: `cmd ${i + 1}`,
                round: i + 1,
            }))
        ));
        render(
            <CodingAgentProcessTimeline
                items={items}
                theme={{ text: "#111827", fieldLabel: "#6b7280" } as never}
                lang="zh-Hans"
                goalText="封装 SDK"
                lastThinkingIndex={-1}
                live
            />,
        );

        expect(screen.getAllByTestId("coding-agent-process-round")).toHaveLength(10);
        expect(screen.queryByTestId("coding-agent-trail-expand")).toBeNull();
    });
});

// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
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
});

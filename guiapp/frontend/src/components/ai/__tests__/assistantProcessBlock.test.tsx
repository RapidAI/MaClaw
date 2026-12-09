// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderMessage } from "../aiAssistantMarkdown";
import { lightTheme } from "../aiAssistantPanelTheme";
import {
    sessionProcessCounts,
    sessionProcessSummaryText,
    sessionProcessText,
    sessionProcessTextParts,
} from "../assistantProcessBlock";
import { bindStreamingMarkdown, createIncrementalRenderState } from "../IncrementalMarkdownRenderer";
import type { AssistantToolCall } from "../assistantToolCall";
import type { ChatMessage } from "../useAIAssistant";

const call = (id: string, name: string, action: string, detail: string): AssistantToolCall =>
    ({ id, name, action, detail });

const marker = (id: string) => `<!--maclaw-tool:${id}-->`;

describe("session process block", () => {
    it("keeps the model's own words as the text of the block", () => {
        const calls = [call("bash-1", "bash", "执行命令", "netns dns show encryption")];
        // The tool call came first in the transcript; the words that follow
        // it are what the model said.
        expect(sessionProcessText(`${marker("bash-1")}\n\n先做一次连通性实测。`, calls))
            .toBe("先做一次连通性实测。");
        expect(sessionProcessText("只有工具，没有话。", calls)).toBe("只有工具，没有话。");
        expect(sessionProcessText(`${marker("bash-1")}`, calls)).toBe("");
        // Every paragraph the model wrote is kept, in order: the goal and
        // the progress it reports while it works.
        expect(sessionProcessText(`先做一次实测。\n\n${marker("bash-1")}\n\n再解释原因。`, calls))
            .toBe("先做一次实测。\n\n再解释原因。");
    });

    it("splits the words into the goal line and the progress after it", () => {
        expect(sessionProcessTextParts("先做一次实测。\n\n再解释原因。"))
            .toEqual({ goal: "先做一次实测。", rest: "再解释原因。" });
        expect(sessionProcessTextParts("只有一段。"))
            .toEqual({ goal: "只有一段。", rest: "" });
        expect(sessionProcessTextParts(""))
            .toEqual({ goal: "", rest: "" });
        // A blank line inside a code fence is source, not a paragraph break:
        // the cut waits for the fence to close.
        expect(sessionProcessTextParts("```bash\n\necho hi\n```"))
            .toEqual({ goal: "```bash\n\necho hi\n```", rest: "" });
        expect(sessionProcessTextParts("```bash\n\necho hi\n```\n\n收尾。"))
            .toEqual({ goal: "```bash\n\necho hi\n```", rest: "收尾。" });
    });

    it("counts what the turn did, with files counted once", () => {
        const counts = sessionProcessCounts([
            call("read-1", "read_file", "读取文件", "src/a.ts"),
            call("read-2", "read_file", "读取文件", "src/a.ts"),
            call("read-3", "read_file", "读取文件", "src/b.ts"),
            call("bash-1", "bash", "执行命令", "go test ./..."),
            call("grep-1", "ripgrep", "检索内容", "性能"),
            call("edit-1", "edit_file", "编辑文件", "src/a.ts"),
            call("todo-1", "todo_write", "待办", ""),
        ]);
        expect(counts).toEqual({ calls: 7, viewed: 2, modified: 1, commands: 1, searches: 1, tools: 1 });
    });

    it("names the turn in one line", () => {
        expect(sessionProcessSummaryText(
            { calls: 6, viewed: 2, modified: 1, commands: 3, searches: 0, tools: 0 },
            "zh-Hans",
        )).toBe("工具调用 6 次, 查看 2 个文件, 修改 1 个文件, 执行 3 条命令");
        expect(sessionProcessSummaryText(
            { calls: 1, viewed: 0, modified: 0, commands: 0, searches: 0, tools: 1 },
            "en",
        )).toBe("made 1 tool call, used 1 other tool");
        expect(sessionProcessSummaryText(
            { calls: 0, viewed: 0, modified: 0, commands: 0, searches: 0, tools: 0 },
            "zh-Hans",
        )).toBe("");
    });

    it("leads the block with the model's words and closes it with what the turn did", () => {
        const msg: ChatMessage = {
            id: "session-1",
            role: "assistant",
            content: `${marker("bash-1")}\n\n先在本机做一次连通性和 DNS 实测，再解释原因。`,
            reasoning: "DNS 可能是元凶，先看解析。",
            toolCalls: [call("bash-1", "bash", "执行命令", "netns dns show encryption")],
            timestamp: Date.now(),
        };
        const { container } = render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "Saved file",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            undefined,
            undefined,
            true,
        )}</div>);

        const text = screen.getByTestId("assistant-process-text");
        const reasoning = screen.getByTestId("assistant-reasoning-panel");
        // While the turn runs, the call that runs now is the live strip.
        const tool = screen.getByTestId("assistant-tool-flip");
        const summary = screen.getByTestId("assistant-process-summary");

        expect(text.textContent || "").toContain("先在本机做一次连通性和 DNS 实测");
        // While the turn runs the first paragraph is the goal line: the
        // purpose the model states, carried like the coding trail's.
        const goal = screen.getByTestId("assistant-process-goal");
        expect(goal.textContent || "").toContain("先在本机做一次连通性和 DNS 实测");
        // One paragraph is all goal, so there is no progress block under it.
        expect(screen.queryByTestId("assistant-process-body")).toBeNull();
        // The model's words lead, the thinking and the tool call follow them,
        // and the turn closes with what it did.
        expect(text.compareDocumentPosition(reasoning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(reasoning.compareDocumentPosition(tool) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(tool.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(summary.textContent || "").toContain("执行 1 条命令");

        // The words are shown once: the block's text owns that sentence.
        const all = container.textContent || "";
        expect(all.split("先在本机做一次连通性和 DNS 实测").length - 1).toBe(1);
    });

    it("leads with the goal line and keeps the progress below it", () => {
        const msg: ChatMessage = {
            id: "session-live-2",
            role: "assistant",
            content: `${marker("bash-1")}\n\n先做一次连通性实测。\n\n实测结果指向 DNS 污染。`,
            reasoning: "先看解析。",
            toolCalls: [call("bash-1", "bash", "执行命令", "netns dns show encryption")],
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "Saved file",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            undefined,
            undefined,
            true,
        )}</div>);

        // The first paragraph is the goal, the rest is the progress it
        // reports while it works.
        const goal = screen.getByTestId("assistant-process-goal");
        const body = screen.getByTestId("assistant-process-body");
        expect(goal.textContent || "").toContain("先做一次连通性实测");
        expect(goal.textContent || "").not.toContain("DNS 污染");
        expect(body.textContent || "").toContain("实测结果指向 DNS 污染");
        expect(goal.compareDocumentPosition(body) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });

    it("puts the settled answer on top and closes the turn with the summary", () => {
        const msg: ChatMessage = {
            id: "session-2",
            role: "assistant",
            content: `${marker("bash-1")}\n\n排查完成：路由器 DNS 污染了 chatgpt.com。`,
            reasoning: "DNS 可能是元凶，先看解析。",
            toolCalls: [
                call("bash-1", "bash", "执行命令", "netns dns show encryption"),
                call("read-1", "read_file", "读取文件", "src/net/resolver.ts"),
            ],
            resultText: "排查完成：路由器 DNS 污染了 chatgpt.com。",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "Saved file",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            undefined,
            undefined,
            false,
        )}</div>);

        // The settled answer leads the block, the same place the goal led it
        // while the turn ran, so the block does not jump when the turn ends.
        const text = screen.getByTestId("assistant-process-text");
        const reasoning = screen.getByTestId("assistant-reasoning-panel");
        const summary = screen.getByTestId("assistant-process-summary");
        expect(text.textContent || "").toContain("排查完成");
        // A settled turn is an answer, not a goal: the whole text is body
        // text and no goal line is drawn.
        expect(screen.queryByTestId("assistant-process-goal")).toBeNull();
        expect(screen.getByTestId("assistant-process-body").textContent || "").toContain("排查完成");
        expect(text.compareDocumentPosition(reasoning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(reasoning.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        // The closing line says how many calls the turn made.
        expect(summary.textContent || "").toContain("工具调用 2 次");
        expect(summary.textContent || "").toContain("查看 1 个文件");
        // A finished turn shows the result summary, not the call rows.
        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
    });

    it("leaves a /btw side query out of the process block", () => {
        const msg: ChatMessage = {
            id: "session-btw",
            role: "assistant",
            requestId: "btw-1",
            content: "**/btw 查询结果**\n\n旁路查询正文。",
            toolCalls: [call("bash-1", "bash", "执行命令", "nslookup example.com")],
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "Saved file",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            undefined,
            undefined,
            true,
        )}</div>);

        // A side query is a result, not a process: no goal block, no closing
        // line, and the body keeps its own place.
        expect(screen.queryByTestId("assistant-process-text")).toBeNull();
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
        expect(screen.getAllByText("旁路查询正文。").length).toBeGreaterThan(0);
    });

    it("keeps the growing text fresh while the turn runs", () => {
        const state = { messageId: "", state: createIncrementalRenderState() };
        const progress = Array.from(
            { length: 30 },
            (_, index) => `进展段落 ${index}：把这一轮的结论写清楚。`,
        ).join("\n\n");
        const frame = (content: string) => {
            const msg: ChatMessage = {
                id: "session-live",
                role: "assistant",
                content,
                reasoning: "先确认目标。",
                toolCalls: [call("bash-1", "bash", "执行命令", "netns dns show encryption")],
                timestamp: Date.now(),
            };
            return render(<div>{renderMessage(
                msg,
                vi.fn(),
                lightTheme,
                true,
                "Saved file",
                "zh-Hans",
                true,
                bindStreamingMarkdown(state, msg.id, lightTheme),
                undefined,
                false,
                undefined,
                undefined,
                undefined,
                true,
            )}</div>);
        };

        const first = frame(`先做一次实测。\n\n${progress}`);
        expect(first.container.textContent || "").toContain("进展段落 0");
        expect(first.container.textContent || "").toContain("进展段落 29");
        first.unmount();

        // The next frame grows the body. The tail that just arrived has to
        // show up, and the paragraphs the renderer froze must stay.
        const second = frame(`先做一次实测。\n\n${progress}\n\n新增的一段进展。`);
        const body = second.container.textContent || "";
        expect(body).toContain("新增的一段进展。");
        expect(body).toContain("进展段落 0");
        expect(body).toContain("进展段落 29");
        // The goal is drawn once, on its own line.
        expect(second.container.querySelectorAll("[data-testid='assistant-process-goal']").length).toBe(1);
        expect(second.container.querySelectorAll("[data-testid='assistant-process-body']").length).toBe(1);
    });

    it("keeps a long goal line fresh while it streams", () => {
        const state = { messageId: "", state: createIncrementalRenderState() };
        // One long paragraph: the whole text is the goal line, so it is
        // parsed on its own while it grows.
        const goal = Array.from(
            { length: 40 },
            (_, index) => `目标说明第 ${index} 段：这一段把要做的写清楚。`,
        ).join("，");
        const frame = (content: string) => {
            const msg: ChatMessage = {
                id: "session-long-goal",
                role: "assistant",
                content,
                reasoning: "先确认目标。",
                toolCalls: [call("bash-1", "bash", "执行命令", "netns dns show encryption")],
                timestamp: Date.now(),
            };
            return render(<div>{renderMessage(
                msg,
                vi.fn(),
                lightTheme,
                true,
                "Saved file",
                "zh-Hans",
                true,
                bindStreamingMarkdown(state, msg.id, lightTheme),
                undefined,
                false,
                undefined,
                undefined,
                undefined,
                true,
            )}</div>);
        };

        const first = frame(goal);
        expect(first.container.textContent || "").toContain("目标说明第 39 段");
        first.unmount();

        const second = frame(`${goal}，再补一句收尾。`);
        const text = second.container.textContent || "";
        expect(text).toContain("再补一句收尾。");
        expect(text).toContain("目标说明第 0 段");
        // The goal is drawn once, and nothing is left in a body block.
        expect(second.container.querySelectorAll("[data-testid='assistant-process-goal']").length).toBe(1);
        expect(second.container.querySelectorAll("[data-testid='assistant-process-body']").length).toBe(0);
    });

    it("shows the four elements of a live turn: goal, thinking, the call, the counts", () => {
        const msg: ChatMessage = {
            id: "session-shape",
            role: "assistant",
            content: `${marker("bash-1")}\n\n先做一次连通性实测。\n\n${marker("read-1")}\n\n再看一下解析代码。`,
            reasoning: "先确认目标。",
            toolCalls: [
                call("bash-1", "bash", "执行命令", "netns dns show encryption"),
                call("read-1", "read_file", "读取文件", "src/net/resolver.ts"),
            ],
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "Saved file",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            undefined,
            undefined,
            true,
        )}</div>);

        const goal = screen.getByTestId("assistant-process-goal");
        const body = screen.getByTestId("assistant-process-body");
        const reasoning = screen.getByTestId("assistant-reasoning-panel");
        const strip = screen.getByTestId("assistant-tool-flip");
        const summary = screen.getByTestId("assistant-process-summary");

        // The goal line is what the model said before it acted; the progress
        // it reported afterwards follows it.
        expect(goal.textContent || "").toContain("先做一次连通性实测");
        expect(goal.textContent || "").not.toContain("再看一下解析代码");
        expect(body.textContent || "").toContain("再看一下解析代码");
        // Goal → thinking → the call that runs now → what the turn did.
        expect(goal.compareDocumentPosition(reasoning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(reasoning.compareDocumentPosition(strip) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(strip.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(summary.textContent || "").toContain("工具调用 2 次");
        // While the turn runs the newest call owns the strip. The older ones
        // are not rows: that rule predates the block (the strip replaced the
        // rows long before).
        expect(screen.queryAllByTestId("assistant-tool-call")).toHaveLength(0);
    });

    it("leaves an ordinary chat reply alone", () => {
        const msg: ChatMessage = {
            id: "session-3",
            role: "assistant",
            content: "已经改好了，入口的缓存失效路径现在会带上版本号。",
            reasoning: "先确认需求。",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "Saved file",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            undefined,
            undefined,
            true,
        )}</div>);

        expect(screen.queryByTestId("assistant-process-text")).toBeNull();
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
    });
});

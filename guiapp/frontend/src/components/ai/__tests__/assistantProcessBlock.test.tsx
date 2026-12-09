// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderMessage } from "../aiAssistantMarkdown";
import { lightTheme } from "../aiAssistantPanelTheme";
import {
    sessionProcessCounts,
    sessionProcessSummaryText,
    sessionProcessText,
} from "../assistantProcessBlock";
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

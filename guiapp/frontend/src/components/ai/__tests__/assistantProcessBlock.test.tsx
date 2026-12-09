// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderMessage } from "../aiAssistantMarkdown";
import { lightTheme } from "../aiAssistantPanelTheme";
import {
    sessionProcessCounts,
    sessionProcessPurpose,
    sessionProcessSummaryText,
} from "../assistantProcessBlock";
import type { AssistantToolCall } from "../assistantToolCall";
import type { ChatMessage } from "../useAIAssistant";

const call = (id: string, name: string, action: string, detail: string): AssistantToolCall =>
    ({ id, name, action, detail });

const marker = (id: string) => `<!--maclaw-tool:${id}-->`;

describe("session process block", () => {
    it("takes the purpose from the first thing the model said", () => {
        const calls = [call("bash-1", "bash", "执行命令", "netns dns show encryption")];
        // The tool call came first in the transcript; the purpose is the
        // sentence that follows it.
        expect(sessionProcessPurpose(`${marker("bash-1")}\n\n先做一次连通性实测。`, calls))
            .toBe("先做一次连通性实测。");
        expect(sessionProcessPurpose("只有工具，没有话。", calls)).toBe("只有工具，没有话。");
        expect(sessionProcessPurpose(`${marker("bash-1")}`, calls)).toBe("");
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

    it("leads the block with the purpose and closes it with what the turn did", () => {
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

        const purpose = screen.getByTestId("assistant-process-purpose");
        const reasoning = screen.getByTestId("assistant-reasoning-panel");
        // While the turn runs, the call that runs now is the live strip.
        const tool = screen.getByTestId("assistant-tool-flip");
        const summary = screen.getByTestId("assistant-process-summary");

        expect(purpose.textContent || "").toContain("先在本机做一次连通性和 DNS 实测");
        // The purpose leads, the thinking and the tool call follow it, and
        // the turn closes with what it did.
        expect(purpose.compareDocumentPosition(reasoning) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(reasoning.compareDocumentPosition(tool) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(tool.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(summary.textContent || "").toContain("执行 1 条命令");

        // The purpose is shown once: the goal line owns that sentence.
        const text = container.textContent || "";
        expect(text.split("先在本机做一次连通性和 DNS 实测").length - 1).toBe(1);
    });

    it("keeps a settled answer under the thinking and still closes the turn", () => {
        const msg: ChatMessage = {
            id: "session-2",
            role: "assistant",
            content: `${marker("bash-1")}\n\n排查完成：路由器 DNS 污染了 chatgpt.com。`,
            reasoning: "DNS 可能是元凶，先看解析。",
            toolCalls: [call("bash-1", "bash", "执行命令", "netns dns show encryption")],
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

        // A settled reply is an answer, not a purpose: it keeps its place
        // under the thinking.
        expect(screen.queryByTestId("assistant-process-purpose")).toBeNull();
        expect(screen.getByTestId("assistant-reasoning-panel")).toBeTruthy();
        expect(screen.getByTestId("assistant-process-summary").textContent || "").toContain("执行 1 条命令");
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

        expect(screen.queryByTestId("assistant-process-purpose")).toBeNull();
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
    });
});

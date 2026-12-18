// @vitest-environment jsdom
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderMessage } from "../aiAssistantMarkdown";
import { lightTheme } from "../aiAssistantPanelTheme";
import {
    sessionProcessAnswerText,
    sessionProcessCallRows,
    sessionProcessCounts,
    sessionProcessGoalText,
    sessionProcessText,
    sessionProcessTextParts,
    sessionProcessThinkingItems,
    sessionProcessThinkingPlan,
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

    it("takes the block markers off the goal line", () => {
        // The goal row is one line, so a heading, a quote or a list marker
        // would show its raw characters there.
        expect(sessionProcessGoalText("## 检查依赖")).toBe("检查依赖");
        expect(sessionProcessGoalText("### 检查依赖")).toBe("检查依赖");
        expect(sessionProcessGoalText("> 检查依赖")).toBe("检查依赖");
        // The space behind the quote marker is optional.
        expect(sessionProcessGoalText(">检查依赖")).toBe("检查依赖");
        expect(sessionProcessGoalText("- 检查依赖")).toBe("检查依赖");
        expect(sessionProcessGoalText("1. 检查依赖")).toBe("检查依赖");
        // Plain prose is untouched.
        expect(sessionProcessGoalText("先做一次连通性实测。")).toBe("先做一次连通性实测。");
        // A number that is not an item marker stays.
        expect(sessionProcessGoalText("2026 年的计划")).toBe("2026 年的计划");
        // A marker with nothing behind it leaves no goal at all: the raw
        // marker must not stand on the goal row either.
        expect(sessionProcessGoalText("##")).toBe("");
        expect(sessionProcessGoalText("1.")).toBe("");
        expect(sessionProcessGoalText(">")).toBe("");
    });

    it("splits the thinking into paragraphs for goal extraction", () => {
        // The split finds the goal and drops blank thoughts; the block
        // paints the remaining paragraphs as one thought block.
        expect(sessionProcessThinkingItems("先想第一件事。\n\n再想第二件事。"))
            .toEqual(["先想第一件事。", "再想第二件事。"]);
        expect(sessionProcessThinkingItems("只有一个念头。")).toEqual(["只有一个念头。"]);
        expect(sessionProcessThinkingItems("")).toEqual([]);
        // A rule is not a thought: the count on the closing line has to match
        // the rows above it.
        expect(sessionProcessThinkingItems("---")).toEqual([]);
        expect(sessionProcessThinkingItems("先想第一件事。\n\n---\n\n再想第二件事。"))
            .toEqual(["先想第一件事。", "再想第二件事。"]);
    });

    it("reads the answer from the text after the last call", () => {
        // The transcript holds what the model said while it worked and, after
        // the last call, what it answered.
        expect(sessionProcessAnswerText(`先做一次实测。\n\n${marker("bash-1")}\n\n排查完成。`))
            .toBe("排查完成。");
        expect(sessionProcessAnswerText(`先做一次实测。\n\n${marker("bash-1")}\n\n${marker("read-1")}\n\n排查完成。`))
            .toBe("排查完成。");
        // A transcript that ends on a call has no answer of its own.
        expect(sessionProcessAnswerText(`先做一次实测。\n\n${marker("bash-1")}`)).toBe("");
        // A transcript without a call marker cannot say where the work ends.
        expect(sessionProcessAnswerText("排查完成。")).toBe("");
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
        ], 2);
        expect(counts).toEqual({ thoughts: 2, viewed: 2, modified: 1, commands: 1, searches: 1, tools: 1 });
    });

    it("paints the calls as the rows the coding trail paints", () => {
        const rows = sessionProcessCallRows([
            call("read-1", "read_file", "读取文件", "src/a.ts"),
            call("bash-1", "bash", "执行命令", "go test ./..."),
            call("web-1", "web_fetch", "访问网页", "https://example.com"),
        ], "zh-Hans");
        // The coding trail's own wording: 已读取文件, 已执行.
        expect(rows.map((row) => row.label)).toEqual(["已读取文件", "已执行", "已调用工具"]);
        expect(rows[0].object).toBe("src/a.ts");
        expect(rows[0].isFile).toBe(true);
        expect(rows[1].object).toBe("go test ./...");
        // A web fetch wears the globe mark, so the row does not name the tool.
        expect(rows[2].kind).toBe("web");
        expect(rows[2].subject).toBeUndefined();
        expect(rows[2].object).toBe("https://example.com");
        // An unknown tool has no mark of its own, so the row names it.
        const unnamed = sessionProcessCallRows([call("custom-1", "weather_probe", "获取天气", "station=beijing")], "zh-Hans");
        expect(unnamed[0].kind).toBeNull();
        expect(unnamed[0].subject).toBe("weather_probe");
        // An operand that repeats the tool's own name says nothing: the row
        // already names the tool.
        const named = sessionProcessCallRows([call("search-1", "tools_search", "检索工具", "tools_search")], "zh-Hans");
        expect(named[0].subject).toBe("tools_search");
        expect(named[0].object).toBeUndefined();
        // The call that runs now belongs to the live strip, so it is never
        // a row as well.
        expect(sessionProcessCallRows([call("bash-1", "bash", "执行命令", "ls")], "zh-Hans", "bash-1"))
            .toEqual([]);
    });

    it("leads with the goal, paints the thinking as one block, and closes with the counts", () => {
        const msg: ChatMessage = {
            id: "session-1",
            role: "assistant",
            content: `${marker("bash-1")}\n\n先在本机做一次连通性和 DNS 实测，再解释原因。`,
            reasoning: "DNS 可能是元凶，先看解析。\n\n再看解析代码。",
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

        const goal = screen.getByTestId("assistant-process-goal");
        const thought = screen.getByTestId("coding-agent-thought");
        // While the turn runs, the call that runs now is the live strip.
        const strip = screen.getByTestId("assistant-tool-flip");
        const summary = screen.getByTestId("assistant-process-summary");

        // The goal line is the coding trail's own row, without a label in
        // front of the sentence.
        expect(goal.textContent || "").not.toContain("目标");
        expect(goal.textContent || "").toContain("先在本机做一次连通性和 DNS 实测");
        // One paragraph is all goal, so there is no progress block under it.
        expect(screen.queryByTestId("assistant-process-body")).toBeNull();
        // The paragraphs are one thought block, not a stack of rows.
        expect(screen.getAllByTestId("coding-agent-thought")).toHaveLength(1);
        expect(thought.textContent || "").toContain("DNS 可能是元凶");
        expect(thought.textContent || "").toContain("再看解析代码");
        // Goal → thought → the call that runs now → the closing line.
        expect(goal.compareDocumentPosition(thought) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(thought.compareDocumentPosition(strip) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(strip.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        // The closing line says what the turn did, in the coding trail's words.
        expect(summary.textContent || "").toContain("思考 1 次");
        expect(summary.textContent || "").toContain("执行 1 条命令");
        // The running call owns the strip, so it is not a row as well.
        expect(screen.queryAllByTestId("assistant-process-call")).toHaveLength(0);
        // No finished rows to fold: the closing line is a status, not a
        // switch that promises an open doing nothing.
        expect(summary.tagName).toBe("DIV");
        expect(summary.getAttribute("aria-expanded")).toBeNull();
        expect(summary.querySelector(".caps-process-summary-chevron")).toBeNull();
    });

    it("yields the closing line's live label to the painted thought row", () => {
        // The cloud mirror names the thinking with its own label, and the
        // host says thinking separately (liveIsThinking). The painted
        // thought row wears that label verbatim, so the closing line keeps
        // just the counts — the same words twice read as one run-on line
        // (2026-12-18 operator report).
        const msg: ChatMessage = {
            id: "session-mirrored-live",
            role: "assistant",
            content: `${marker("bash-1")}\n\n先在本机做一次连通性实测，再解释原因。`,
            reasoning: "DNS 可能是元凶，先看解析。",
            toolCalls: [call("bash-1", "bash", "执行命令", "netns dns show encryption")],
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(
            msg,
            vi.fn(),
            lightTheme,
            true,
            "",
            "zh-Hans",
            false,
            undefined,
            undefined,
            false,
            undefined,
            "正在云端思考",
            undefined,
            true,
            false,
            true,
        )}</div>);
        expect(screen.getByTestId("assistant-reasoning-label").textContent || "").toContain("正在云端思考");
        const summary = screen.getByTestId("assistant-process-summary");
        expect(summary.textContent || "").toContain("思考 1 次");
        expect(summary.textContent || "").not.toContain("正在云端思考");
    });

    it("keeps the progress below the goal line", () => {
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

    it("keeps only the answer once the turn settles", () => {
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

        // The turn is over: the answer stays and the process goes away. The
        // goal, the thoughts, the calls and the counts described work that
        // is done, so the bubble keeps only what the reader needs.
        const body = screen.getByTestId("assistant-process-body");
        expect(body.textContent || "").toContain("排查完成");
        expect(screen.queryByTestId("assistant-process-goal")).toBeNull();
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
        expect(screen.queryByTestId("assistant-process-calls")).toBeNull();
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();
    });

    it("keeps the answer the model wrote after its last call", () => {
        const msg: ChatMessage = {
            id: "session-answer-after-call",
            role: "assistant",
            // The transcript ends on prose: that prose is the answer, the
            // words before the call are what the model said while it worked.
            content: `先做一次实测。\n\n${marker("bash-1")}\n\n排查完成：DNS 污染。`,
            reasoning: "DNS 可能是元凶。",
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
            false,
        )}</div>);

        // The answer survives the process: the narration before the call
        // does not.
        const body = screen.getByTestId("assistant-process-body");
        expect(body.textContent || "").toContain("排查完成");
        expect(body.textContent || "").not.toContain("先做一次实测");
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
    });

    it("draws nothing for a settled turn that ended on a call", () => {
        const msg: ChatMessage = {
            id: "session-ended-on-call",
            role: "assistant",
            // The model narrated, called its last tool and stopped there.
            content: `先做一次实测。\n\n${marker("bash-1")}`,
            reasoning: "DNS 可能是元凶。",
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
            false,
        )}</div>);

        // Nothing was said after the last call, so there is no answer to keep
        // and the trail is gone: the task status and the artifacts are left.
        expect(screen.queryByTestId("assistant-process")).toBeNull();
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();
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
        expect(screen.queryByTestId("assistant-process")).toBeNull();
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
        const thought = screen.getByTestId("coding-agent-thought");
        const strip = screen.getByTestId("assistant-tool-flip");
        const row = screen.getByTestId("assistant-process-call");
        const summary = screen.getByTestId("assistant-process-summary");

        // The goal line is what the model said before it acted; the progress
        // it reported afterwards follows it.
        expect(goal.textContent || "").toContain("先做一次连通性实测");
        expect(goal.textContent || "").not.toContain("再看一下解析代码");
        expect(body.textContent || "").toContain("再看一下解析代码");
        // Goal → thinking → the calls that finished → the call that runs
        // now (the newest, in time order above the closing line) → what
        // the turn did.
        expect(goal.compareDocumentPosition(thought) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(thought.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(row.compareDocumentPosition(strip) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(strip.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(summary.textContent || "").toContain("思考 1 次");
        expect(summary.textContent || "").toContain("查看 1 个文件");
        // Each fragment of the closing line wears its own operation's mark:
        // the thought the brain, the command the terminal, the read the file.
        expect(summary.querySelector('[data-process-icon="brain"]')).toBeTruthy();
        expect(summary.querySelector('[data-process-icon="run"]')).toBeTruthy();
        expect(summary.querySelector('[data-process-icon="read"]')).toBeTruthy();
        // The newest call owns the strip; the one before it is a row.
        expect(strip.getAttribute("aria-label")).toBe("read_file (src/net/resolver.ts)");
        expect(row.textContent || "").toContain("netns dns show encryption");
        // The closing line folds the finished rows, and opens them again; the
        // live strip is the "now" answer and stays either way.
        expect(summary.tagName).toBe("BUTTON");
        expect(summary.getAttribute("aria-expanded")).toBe("true");
        fireEvent.click(summary);
        expect(screen.queryByTestId("assistant-process-calls")).toBeNull();
        expect(summary.getAttribute("aria-expanded")).toBe("false");
        expect(screen.getByTestId("assistant-tool-flip")).toBeTruthy();
        fireEvent.click(summary);
        expect(screen.getByTestId("assistant-process-calls")).toBeTruthy();
        expect(summary.getAttribute("aria-expanded")).toBe("true");
    });

    it("shows the goal without the raw heading markers", () => {
        const msg: ChatMessage = {
            id: "session-heading-goal",
            role: "assistant",
            content: `${marker("bash-1")}\n\n## 检查依赖\n\n先做一次连通性实测。`,
            reasoning: "先确认目标。",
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

        // The goal row is prose: the heading marker is dropped, the words
        // behind it stay.
        const goal = screen.getByTestId("assistant-process-goal");
        expect(goal.textContent || "").toContain("检查依赖");
        expect(goal.textContent || "").not.toContain("##");
        // The paragraph after it stays the progress below the goal line.
        const body = screen.getByTestId("assistant-process-body");
        expect(body.textContent || "").toContain("先做一次连通性实测");
    });

    it("keeps a leading code block in the body, not on the goal row", () => {
        const msg: ChatMessage = {
            id: "session-code-goal",
            role: "assistant",
            content: marker("bash-1") + "\n\n```bash\nnetns dns show encryption\n```\n\n结论在下面。",
            reasoning: "先确认目标。",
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

        // A code block is not a goal: it is painted as a code block in the
        // body, where it belongs. The goal comes from the model's thinking,
        // which is where it states what it is about to do.
        const goal = screen.getByTestId("assistant-process-goal");
        expect(goal.textContent || "").toContain("先确认目标");
        expect(goal.textContent || "").not.toContain("netns");
        const body = screen.getByTestId("assistant-process-body");
        expect(body.textContent || "").toContain("netns dns show encryption");
        expect(body.textContent || "").toContain("结论在下面");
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

        expect(screen.queryByTestId("assistant-process")).toBeNull();
        expect(screen.queryByTestId("assistant-process-summary")).toBeNull();
    });

    it("takes the goal from the model's words, and from its first thought when it wrote none", () => {
        // The model wrote before it acted: its first paragraph is the goal,
        // and the thinking phases are untouched.
        const withWords = sessionProcessThinkingPlan("先做一次实测。\n\n再解释原因。", "先看解析。\n\n再实测。");
        expect(withWords.goal).toBe("先做一次实测。");
        expect(withWords.rest).toBe("再解释原因。");
        expect(withWords.phases).toHaveLength(1);
        expect(withWords.phases[0].paragraphs).toEqual(["先看解析。", "再实测。"]);
        expect(withWords.liveRowOnGoal).toBe(false);

        // A turn that opens with a tool call writes no words at all — the
        // stored sessions show an empty body in every one of them. The
        // model's own sentence is its first thought then, and that thought
        // is the goal, not a row: the phase keeps only what follows it.
        const withoutWords = sessionProcessThinkingPlan("", "让我先查实际状态，别猜。\n\n再看解析代码。");
        expect(withoutWords.goal).toBe("让我先查实际状态，别猜。");
        expect(withoutWords.rest).toBe("");
        expect(withoutWords.liveRowOnGoal).toBe(false);
        expect(withoutWords.phases).toHaveLength(1);
        expect(withoutWords.phases[0].paragraphs).toEqual(["再看解析代码。"]);

        // A thought that opens with a code fence cannot carry the goal:
        // the fence would show its raw characters on the goal row, so the
        // goal falls through to the later thought — which was the turn's
        // last paragraph, so the growing text lives on the goal line.
        const fencedThought = sessionProcessThinkingPlan("", "```bash\nnslookup example.com\n```\n\n先看解析。");
        expect(fencedThought.goal).toBe("先看解析。");
        expect(fencedThought.liveRowOnGoal).toBe(true);
        expect(fencedThought.phases).toHaveLength(1);
        expect(fencedThought.phases[0].paragraphs).toEqual(["```bash\nnslookup example.com\n```"]);
        // Every thought is a code block: there is no goal, and the phase
        // stays as it is.
        const allFenced = sessionProcessThinkingPlan("", "```bash\nnslookup example.com\n```");
        expect(allFenced.goal).toBe("");
        expect(allFenced.liveRowOnGoal).toBe(false);
        expect(allFenced.phases).toHaveLength(1);
        expect(allFenced.phases[0].paragraphs).toEqual(["```bash\nnslookup example.com\n```"]);

        // Nothing said at all: no goal, no phases.
        const silent = sessionProcessThinkingPlan("", "");
        expect(silent.goal).toBe("");
        expect(silent.phases).toEqual([]);

        // A code block is not a goal: it stays in the body, and the goal
        // comes from the thinking.
        const withCode = sessionProcessThinkingPlan("```bash\nnetns dns show encryption\n```", "先查解析。");
        expect(withCode.goal).toBe("先查解析。");
        expect(withCode.rest).toContain("netns dns show encryption");
        // The goal took the thought's only paragraph, so no block remains.
        expect(withCode.phases).toEqual([]);
    });

    it("keeps code off the goal row and loses no thought", () => {
        // The words open with prose and carry a block of code: the prose
        // is the goal, the code goes to the body, where it is painted as
        // code instead of showing its raw fence markers on the goal row.
        const written = sessionProcessThinkingPlan("先做一次实测。\n```bash\nnetns dns show encryption\n```", "");
        expect(written.goal).toBe("先做一次实测。");
        expect(written.goal).not.toContain("```");
        expect(written.rest).toContain("```bash");
        expect(written.rest).toContain("netns dns show encryption");

        // A thought that carries code gives the goal row the prose in
        // front of its first fence — the same rule the words get. The
        // fence with everything behind it stays on the thinking row, so
        // no raw fence reaches the goal line and the block still reads
        // forward: a goal that fell through to a LATER thought put the
        // newest sentence above older rows (2026-12-11 review).
        const fenced = sessionProcessThinkingPlan("", "让我先查状态。\n```bash\nnslookup example.com\n```\n\n再看解析。");
        expect(fenced.goal).toBe("让我先查状态。");
        expect(fenced.goal).not.toContain("```");
        expect(fenced.phases).toHaveLength(1);
        expect(fenced.phases[0].paragraphs).toEqual([
            "```bash\nnslookup example.com\n```",
            "再看解析。",
        ]);

        // A thought that leaves nothing to read is not a goal: the scan
        // moves on. Promoting it would swallow the thought and paint no
        // goal in its place.
        const empty = sessionProcessThinkingPlan("", "1. \n\n先看解析。");
        expect(empty.goal).toBe("先看解析。");
        expect(empty.liveRowOnGoal).toBe(true);
        // The marker-only paragraph is not the goal and is not blank: it
        // stays a row, the same way the blob split kept it.
        expect(empty.phases).toHaveLength(1);
        expect(empty.phases[0].paragraphs).toEqual(["1."]);
    });

    it("leads with the goal the model stated in its thinking when it wrote no words", () => {
        const msg: ChatMessage = {
            id: "session-goal-from-thought",
            role: "assistant",
            // A turn that starts with a tool call carries no words: the
            // model's own sentence lives in its thinking.
            content: marker("bash-1"),
            reasoning: "让我先查实际状态，别猜。\n\n再看解析代码。",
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

        const goal = screen.getByTestId("assistant-process-goal");
        // The goal leads, and it says what the model was about to do.
        expect(goal.textContent || "").not.toContain("目标");
        expect(goal.textContent || "").toContain("让我先查实际状态");
        // The thought that became the goal is not a row as well.
        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(1);
        expect(thoughts[0].textContent || "").toContain("再看解析代码");
        expect(thoughts[0].textContent || "").not.toContain("让我先查实际状态");
        // The count on the closing line matches the rows above it.
        const summary = screen.getByTestId("assistant-process-summary");
        expect(summary.textContent || "").toContain("思考 1 次");
    });

    it("keeps a code block in the thinking off the goal row", () => {
        const msg: ChatMessage = {
            id: "session-code-thought",
            role: "assistant",
            // The model thinks in code before it says anything.
            content: marker("bash-1"),
            reasoning: "让我先查实际状态。\n```bash\nnetns dns show encryption\n```\n\n再看解析代码。",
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

        // The goal row is prose: it carries the sentence in front of the
        // first fence, and the fence and the code stay out of it.
        const goal = screen.getByTestId("assistant-process-goal");
        expect(goal.textContent || "").not.toContain("目标");
        expect(goal.textContent || "").toContain("让我先查实际状态");
        expect(goal.textContent || "").not.toContain("```");
        expect(goal.textContent || "").not.toContain("netns");
        // The fence with the code behind it and the later thought are one
        // thinking phase: one block keeps both, in order, so nothing of the
        // turn is lost and the count still names the block above it.
        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(1);
        expect(thoughts[0].textContent || "").toContain("netns dns show encryption");
        expect(thoughts[0].textContent || "").toContain("再看解析代码");
        const summary = screen.getByTestId("assistant-process-summary");
        expect(summary.textContent || "").toContain("思考 1 次");
    });

    it("does not mark an earlier thought live when the last thought became the goal", () => {
        const msg: ChatMessage = {
            id: "session-goal-thought-live",
            role: "assistant",
            // Same turn shape as above, but the model is still thinking: the
            // remote mirror reports that through the sixteenth argument. The
            // first thought is nothing but code, so the last one carries the
            // goal and the earlier row must not wear the live mark.
            content: marker("bash-1"),
            reasoning: "```bash\nnetns dns show encryption\n```\n\n再看解析代码。",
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
            false,
            true,
        )}</div>);

        // The last thought became the goal, so the only row left is an
        // earlier, settled thought. It must not wear the live mark: the
        // live thought grows on the goal line, and no row grows then.
        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(1);
        expect(thoughts[0].getAttribute("data-live")).toBe("false");
        expect(thoughts[0].textContent || "").not.toContain("正在");
        expect(screen.queryByTestId("coding-agent-process-live-dot")).toBeNull();
        // The turn still reads as running, on the closing line.
        const summary = screen.getByTestId("assistant-process-summary");
        expect(summary.textContent || "").toContain("正在");
        expect(summary.textContent || "").toContain("思考 1 次");
    });

    it("paints one block per streamed thinking phase, split where the calls sat", () => {
        // The turn streamed its thinking in two phases with a tool call
        // between them. The phases are separate 思考过程 blocks — a call
        // separates the thoughts, so they never merge into one. The goal
        // comes from the model's words, so no phase is consumed by it.
        const msg: ChatMessage = {
            id: "session-phases",
            role: "assistant",
            content: `先做一次连通性实测。\n\n${marker("bash-1")}\n\n${marker("read-1")}`,
            reasoning: "先查实际状态。\n\n再看解析差在哪。",
            pendingCodingThoughts: [
                { id: "phase-1", sequence: 1, kind: "thinking", content: "先查实际状态。", timestamp: 1, startedAt: 1 },
                { id: "phase-2", sequence: 3, kind: "thinking", content: "再看解析差在哪。", timestamp: 3, startedAt: 3 },
            ],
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

        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(2);
        expect(thoughts[0].textContent || "").toContain("先查实际状态");
        expect(thoughts[1].textContent || "").toContain("再看解析差在哪");
        // The count names the blocks above the closing line.
        const summary = screen.getByTestId("assistant-process-summary");
        expect(summary.textContent || "").toContain("思考 2 次");
    });

    it("merges the paragraphs of one streamed phase into one block", () => {
        // One phase is the paragraphs that streamed with no call between
        // them: pure consecutive thoughts share a block.
        const msg: ChatMessage = {
            id: "session-phase-merged",
            role: "assistant",
            content: `先做一次连通性实测。\n\n${marker("bash-1")}`,
            reasoning: "先查实际状态。\n\n再看解析差在哪。",
            pendingCodingThoughts: [
                {
                    id: "phase-1",
                    sequence: 1,
                    kind: "thinking",
                    content: "先查实际状态。\n\n再看解析差在哪。",
                    timestamp: 1,
                    startedAt: 1,
                },
            ],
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

        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(1);
        expect(thoughts[0].textContent || "").toContain("先查实际状态");
        expect(thoughts[0].textContent || "").toContain("再看解析差在哪");
        const summary = screen.getByTestId("assistant-process-summary");
        expect(summary.textContent || "").toContain("思考 1 次");
    });

    it("keeps the last phase open while a call runs, without the live mark", () => {
        // The call runs now, so the model is not thinking: the phase loses
        // its live title, but the turn is still working and the thinking
        // that led to the call stays on screen. The goal comes from the
        // words, so both phases paint.
        const msg: ChatMessage = {
            id: "session-phase-stay-open",
            role: "assistant",
            content: `先做一次连通性实测。\n\n${marker("bash-1")}\n\n${marker("bash-2")}`,
            reasoning: "先查实际状态。\n\n再看解析差在哪。",
            pendingCodingThoughts: [
                { id: "phase-1", sequence: 1, kind: "thinking", content: "先查实际状态。", timestamp: 1, startedAt: 1 },
                { id: "phase-2", sequence: 3, kind: "thinking", content: "再看解析差在哪。", timestamp: 3, startedAt: 3 },
            ],
            toolCalls: [
                call("bash-1", "bash", "执行命令", "netns dns show encryption"),
                call("bash-2", "bash", "执行命令", "go test ./..."),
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
            "正在调用工具",
            undefined,
            true,
        )}</div>);

        const thoughts = screen.getAllByTestId("coding-agent-thought");
        expect(thoughts).toHaveLength(2);
        // No live mark anywhere: the running call owns the strip.
        expect(screen.queryByTestId("coding-agent-process-live-dot")).toBeNull();
        // The earlier phase folds; the last one stays open while the turn
        // works — the reader keeps the thinking that led to the call.
        expect(thoughts[0].getAttribute("data-open")).toBe("false");
        expect(thoughts[1].getAttribute("data-open")).toBe("true");
        expect(thoughts[1].getAttribute("data-live")).toBe("false");
        expect(thoughts[1].textContent || "").toContain("再看解析差在哪");
    });

    it("does not paint an empty thinking row when the only thought became the goal", () => {
        const msg: ChatMessage = {
            id: "session-single-goal-thought",
            role: "assistant",
            content: marker("bash-1"),
            reasoning: "先确认工作区改动范围。",
            toolCalls: [call("bash-1", "bash", "执行命令", "git status --short")],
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
            false,
            true,
        )}</div>);

        const goal = screen.getByTestId("assistant-process-goal");
        expect(goal.textContent || "").toContain("先确认工作区改动范围");
        // The goal line carries the live thought, so no empty row appears under it.
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();
    });
});

import { describe, expect, it } from "vitest";
import { chatSessionLocatorLabel, chatSessionLocatorTurnDetails, chatSessionLocatorTurns, locatorChipMaxWidth, locatorInlineSegments, locatorTurnTimeText, locatorWheelTargetsTranscript, retainLocatorUserMessages, userTurnScrollTop, type ChatSessionLocatorMessage } from "./chatSessionLocatorModel";
import type { ChatMessage } from "./useAIAssistant";

describe("chatSessionLocatorTurns", () => {
    it("keeps typed user commands, including short ones, and drops engine rows", () => {
        const turns = chatSessionLocatorTurns([
            { id: "goal", role: "user", content: "目标清单\n正在继续当前步骤" },
            { id: "host", role: "user", content: "〔远控〕继续", hostInitiated: true },
            { id: "ai", role: "assistant", content: "写好了" },
            { id: "ask", role: "user", content: "根据以下宠物规范，开发一个老虎\n再写实一点" },
            { id: "cont", role: "user", content: "继续" },
            { id: "letter", role: "user", content: "A" },
            { id: "blank", role: "user", content: "   " },
            { id: "again", role: "user", content: "重复 id 只留第一条" },
            { id: "again", role: "user", content: "这条丢掉" },
        ]);
        expect(turns.map((turn) => turn.label)).toEqual([
            "根据以下宠物规范，开发一个老虎 再写实一点",
            "继续",
            "A",
            "重复 id 只留第一条",
        ]);
        expect(turns.map((turn) => turn.id)).toEqual(["ask", "cont", "letter", "again"]);
    });

    it("drops a host-written row the reader did not type", () => {
        // A card action label ("确认并开始") and a plan-gate command are the
        // host's words, not a turn the person asked for.
        const turns = chatSessionLocatorTurns([
            { id: "ask", role: "user", content: "帮我改一下" },
            { id: "card", role: "user", content: "确认并开始", hostAuthored: true },
            { id: "cont", role: "user", content: "继续" },
        ]);
        expect(turns.map((turn) => turn.id)).toEqual(["ask", "cont"]);
    });

    it("uses the file name when the turn has no typed text", () => {
        const turns = chatSessionLocatorTurns([
            {
                id: "file",
                role: "user",
                content: "",
                attachments: [{ filePath: "D:/pets/tiger.png", fileName: "tiger.png", isImage: true }],
            },
        ]);
        expect(turns).toEqual([{ id: "file", label: "tiger.png" }]);
    });

    it("collapses a command onto one line", () => {
        expect(chatSessionLocatorLabel("  第一行\n\n第二行  ")).toBe("第一行 第二行");
    });
});

describe("chatSessionLocatorTurnDetails", () => {
    const codingEvent = (patch: Record<string, unknown>) => `Coding Agent Event: ${JSON.stringify({ agent: "coding", ...patch })}`;
    const row = (fields: Record<string, unknown>) => fields as unknown as ChatMessage;

    it("pairs the turn with its assistant rows and cuts at the next user row", () => {
        const source = [
            row({ id: "a1", role: "assistant", content: "之前的回复" }),
            row({ id: "ask", role: "user", content: "继续呀", timestamp: 1700000000000 }),
            row({ id: "a2", role: "assistant", content: "中间过程", toolCalls: [{ name: "x" }] }),
            row({ id: "a3", role: "assistant", content: "", resultText: "本轮全部落地并验证完毕。\n核实结论（不变）。", resultStatus: "completed" }),
            row({ id: "host", role: "user", content: "〔引擎〕继续", hostInitiated: true }),
            row({ id: "a4", role: "assistant", content: "引擎轮的输出" }),
        ];
        const details = chatSessionLocatorTurnDetails("ask", source);
        expect(details?.excerpt).toBe("本轮全部落地并验证完毕。 核实结论（不变）。");
        expect(details?.excerpt).not.toContain("引擎轮");
    });

    it("clamps a long excerpt at 160 runes with an ellipsis", () => {
        const source = [
            row({ id: "ask", role: "user", content: "继续" }),
            row({ id: "a2", role: "assistant", content: "字".repeat(200) }),
        ];
        const details = chatSessionLocatorTurnDetails("ask", source);
        expect(details?.excerpt).toBe(`${"字".repeat(160)}…`);
    });

    it("picks the produced document and counts edited files from the coding timeline", () => {
        const source = [
            row({ id: "ask", role: "user", content: "写设计文档" }),
            row({
                id: "a2",
                role: "assistant",
                content: "已写入",
                localFilePaths: ["D:/repo/build/log.bin", "D:/repo/设计文档.md"],
                codingTimeline: [
                    { id: "t1", kind: "progress", content: codingEvent({ event: "tool_finished", detail: "write_file", outcome: "success", files: ["设计文档.md"], file_changes: [{ path: "设计文档.md", added: 120, removed: 0, created: true }] }), timestamp: 1 },
                    { id: "t2", kind: "progress", content: codingEvent({ event: "tool_finished", detail: "edit_file", outcome: "success", files: ["a.md"], file_changes: [{ path: "a.md", added: 3, removed: 1 }] }), timestamp: 2 },
                    { id: "t3", kind: "thinking", content: "想法不计入" },
                ],
            }),
        ];
        const details = chatSessionLocatorTurnDetails("ask", source);
        expect(details?.doc).toEqual({ path: "D:/repo/设计文档.md", name: "设计文档.md" });
        expect(details?.editedFiles).toBe(2);
    });

    it("returns no details for an unknown turn", () => {
        expect(chatSessionLocatorTurnDetails("missing", [row({ id: "ask", role: "user", content: "继续" })])).toBeUndefined();
    });
});

describe("locatorTurnTimeText", () => {
    it("shows the clock on the same day and adds the date otherwise", () => {
        const now = new Date();
        expect(locatorTurnTimeText(now.getTime(), "zh-Hans")).toMatch(/^\d{2}:\d{2}$/);
        const old = new Date(now.getTime() - 3 * 24 * 3600 * 1000);
        expect(locatorTurnTimeText(old.getTime(), "zh-Hans")).toMatch(/^\d{2}\/\d{2} \d{2}:\d{2}$/);
        expect(locatorTurnTimeText(1700000000, "zh-Hans")).toMatch(/^\d{2}\/\d{2} \d{2}:\d{2}$/);
        expect(locatorTurnTimeText(undefined, "zh-Hans")).toBe("");
        expect(locatorTurnTimeText(0, "zh-Hans")).toBe("");
    });
});

describe("locatorInlineSegments", () => {
    it("splits the excerpt into bold, code, and text runs", () => {
        expect(locatorInlineSegments("已定位到具体代码行。**根因**: `tools/infer_e2e.py:289` 直接使用")).toEqual([
            { kind: "text", text: "已定位到具体代码行。" },
            { kind: "emphasis", variant: "bold", children: [{ kind: "text", text: "根因" }] },
            { kind: "text", text: ": " },
            { kind: "code", text: "tools/infer_e2e.py:289" },
            { kind: "text", text: " 直接使用" },
        ]);
    });

    it("keeps bold-wrapped code a code chip inside the emphasis", () => {
        expect(locatorInlineSegments("**`x = 1`** 是结论")).toEqual([
            {
                kind: "emphasis",
                variant: "bold",
                children: [{ kind: "code", text: "x = 1" }],
            },
            { kind: "text", text: " 是结论" },
        ]);
    });

    it("keeps a link as its visible label only", () => {
        expect(locatorInlineSegments("报告见 [性能对比](http://x/report.md) 一文")).toEqual([
            { kind: "text", text: "报告见 " },
            { kind: "link", text: "性能对比", url: "http://x/report.md" },
            { kind: "text", text: " 一文" },
        ]);
    });

    it("leaves spaced and unclosed delimiters literal", () => {
        expect(locatorInlineSegments("乘号 * 与 5 * 6 保持原样")).toEqual([
            { kind: "text", text: "乘号 * 与 5 * 6 保持原样" },
        ]);
        expect(locatorInlineSegments("开头** 没有闭合的记号")).toEqual([
            { kind: "text", text: "开头** 没有闭合的记号" },
        ]);
    });

    it("merges adjacent plain text and stops nesting after depth 2", () => {
        expect(locatorInlineSegments("a**b**c")).toEqual([
            { kind: "text", text: "a" },
            { kind: "emphasis", variant: "bold", children: [{ kind: "text", text: "b" }] },
            { kind: "text", text: "c" },
        ]);
        const shallow = locatorInlineSegments("**a `b`**");
        expect(shallow).toEqual([
            {
                kind: "emphasis",
                variant: "bold",
                children: [{ kind: "text", text: "a " }, { kind: "code", text: "b" }],
            },
        ]);
        // Past the depth cap the emphasis children stay literal instead of
        // recursing. The scan reads "*a *" as italic from index 1 — char 0
        // opens nothing (bold needs two stars, the italic run is `*a *`) —
        // so it stays a plain leading run.
        const capped = locatorInlineSegments("**a *b**", 2);
        expect(capped).toEqual([
            { kind: "text", text: "*" },
            { kind: "emphasis", variant: "italic", children: [{ kind: "text", text: "a " }] },
            { kind: "text", text: "b**" },
        ]);
    });

    it("returns nothing for empty text", () => {
        expect(locatorInlineSegments("")).toEqual([]);
    });
});

describe("retainLocatorUserMessages", () => {
    const ask: ChatSessionLocatorMessage = { id: "ask", role: "user", content: "继续" };

    it("keeps the same array while assistant text changes", () => {
        const cached = retainLocatorUserMessages([], [[ask, { id: "ai", role: "assistant", content: "a" }]]);
        const again = retainLocatorUserMessages(cached, [[
            ask,
            { id: "ai", role: "assistant", content: "ab" },
            { id: "ask", role: "user", content: "重复丢掉" },
        ]]);
        expect(again).toBe(cached);
        expect(again.map((message) => message.id)).toEqual(["ask"]);
    });

    it("replaces the array when a user command is edited, added, or removed", () => {
        const cached = retainLocatorUserMessages([], [[ask]]);
        const edited = retainLocatorUserMessages(cached, [[{ id: "ask", role: "user", content: "继续改" }]]);
        expect(edited).not.toBe(cached);
        expect(edited[0].content).toBe("继续改");
        const added = retainLocatorUserMessages(edited, [[edited[0], { id: "next", role: "user", content: "A" }]]);
        expect(added.map((message) => message.id)).toEqual(["ask", "next"]);
        const cleared = retainLocatorUserMessages(added, [[]]);
        expect(cleared).toEqual([]);
    });

    it("treats a replaced attachment as a new command line", () => {
        const cached = retainLocatorUserMessages([], [[ask]]);
        const withFile = retainLocatorUserMessages(cached, [[{
            ...ask,
            attachments: [{ filePath: "D:/pets/tiger.png", fileName: "tiger.png" }],
        }]]);
        expect(withFile).not.toBe(cached);
        expect(withFile[0].attachments?.[0].fileName).toBe("tiger.png");
    });
});

describe("locatorChipMaxWidth", () => {
    it("keeps the 240px cap on a wide or hidden column and stops at a narrow one", () => {
        expect(locatorChipMaxWidth(0, 8, 26)).toBe(240);
        expect(locatorChipMaxWidth(900, 8, 26)).toBe(240);
        expect(locatorChipMaxWidth(260, 8, 26)).toBe(214);
        expect(locatorChipMaxWidth(70, 8, 26)).toBe(32);
    });

    it("widens to the hover card's cap when one is passed", () => {
        expect(locatorChipMaxWidth(0, 8, 26, 320)).toBe(320);
        expect(locatorChipMaxWidth(900, 8, 26, 320)).toBe(320);
        expect(locatorChipMaxWidth(260, 8, 26, 320)).toBe(214);
    });
});

describe("locatorWheelTargetsTranscript", () => {
    it("gives the closed ticks and a wheel past either end to the transcript", () => {
        expect(locatorWheelTargetsTranscript(false, 800, 200, 0, -40)).toBe(true);
        expect(locatorWheelTargetsTranscript(true, 400, 80, 0, -40)).toBe(true);
        expect(locatorWheelTargetsTranscript(true, 400, 80, 320, 40)).toBe(true);
        expect(locatorWheelTargetsTranscript(true, 400, 80, 100, -40)).toBe(false);
        expect(locatorWheelTargetsTranscript(true, 400, 80, 100, 40)).toBe(false);
        expect(locatorWheelTargetsTranscript(true, 80, 80, 0, 40)).toBe(true);
        expect(locatorWheelTargetsTranscript(true, 400, 80, 0, 0)).toBe(false);
    });
});

describe("userTurnScrollTop", () => {
    it("places the row just under the transcript top", () => {
        expect(userTurnScrollTop(480, 80, 200)).toBe(588);
    });

    it("does not scroll above the transcript", () => {
        expect(userTurnScrollTop(10, 40, 0)).toBe(0);
    });
});

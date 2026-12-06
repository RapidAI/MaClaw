import { describe, expect, it } from "vitest";
import { chatExportTurns } from "../chatExport";
import type { ChatMessage } from "../useAIAssistant";

function message(partial: Partial<ChatMessage> & Pick<ChatMessage, "role" | "content">): ChatMessage {
    return { id: `m-${Math.random().toString(36).slice(2)}`, timestamp: Date.now(), ...partial };
}

describe("chatExportTurns", () => {
    it("keeps user and assistant turns in transcript order", () => {
        const turns = chatExportTurns([
            message({ role: "user", content: "这段讲了什么？" }),
            message({ role: "assistant", content: "## 要点\n\n第一点最重要。\n\n- 甲\n- 乙" }),
            message({ role: "user", content: "第二点呢？" }),
            message({ role: "assistant", content: "第二点讲的是适用边界。" }),
        ]);
        expect(turns).toEqual([
            { role: "user", content: "这段讲了什么？" },
            { role: "assistant", content: "## 要点\n\n第一点最重要。\n\n- 甲\n- 乙" },
            { role: "user", content: "第二点呢？" },
            { role: "assistant", content: "第二点讲的是适用边界。" },
        ]);
    });

    it("drops host bookkeeping rows and empty turns", () => {
        const turns = chatExportTurns([
            message({ role: "user", content: "正文" }),
            message({ role: "progress", content: "正在执行命令" }),
            message({ role: "system", content: "系统提示" }),
            message({ role: "assistant", content: "" }),
            message({ role: "user", content: "   " }),
            message({ role: "assistant", content: "背景任务完成", kind: "chatTask" }),
            message({ role: "user", content: "已接收引导", kind: "guideReceipt" }),
            message({ role: "assistant", content: "回答" }),
        ]);
        expect(turns).toEqual([
            { role: "user", content: "正文" },
            { role: "assistant", content: "回答" },
        ]);
    });

    it("exports the settled answer of a tool-using turn, not the live tool transcript", () => {
        const turns = chatExportTurns([
            message({
                role: "assistant",
                content: "先看一下文件。\n\n<!--maclaw-tool:call-1-->\n\n这是最终答复。",
                resultText: "这是最终答复。",
            }),
        ]);
        expect(turns).toEqual([{ role: "assistant", content: "这是最终答复。" }]);
    });

    it("peels composer prompt blocks and names attached files", () => {
        const turns = chatExportTurns([
            message({
                role: "user",
                content: "看看这张图\n\n[用户选择的本地文件路径]\nD:\\work\\shot.png",
                attachments: [{ filePath: "D:\\work\\shot.png", fileName: "shot.png", extension: "png", isImage: true }],
            }),
        ]);
        expect(turns).toHaveLength(1);
        expect(turns[0].content).toContain("看看这张图");
        expect(turns[0].content).toContain("附件：shot.png");
        expect(turns[0].content).not.toContain("用户选择的本地文件路径");
        expect(turns[0].content).not.toContain("D:\\work\\shot.png");
    });

    it("keeps an attachment-only send as a file line", () => {
        const turns = chatExportTurns([
            message({
                role: "user",
                content: "\n\n[用户选择的本地文件路径]\nD:\\work\\shot.png\n",
                attachments: [{ filePath: "D:\\work\\shot.png", fileName: "shot.png", extension: "png", isImage: true }],
            }),
        ]);
        expect(turns).toEqual([{ role: "user", content: "附件：shot.png" }]);
    });
});

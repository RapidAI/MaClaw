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

    it("leaves out the rows the host wrote", () => {
        // A card action label, a plan-gate command and a machine payload are
        // the host's words. The reader did not type them, so they are not
        // part of the conversation they share.
        const turns = chatExportTurns([
            message({ role: "user", content: "正文" }),
            message({ role: "user", content: "确认并开始", hostAuthored: true }),
            message({ role: "user", content: "/plan approve", hostAuthored: true }),
            message({ role: "user", content: '__agent_view_submit__ {"form":"x"}', hostAuthored: true }),
            message({ role: "assistant", content: "回答" }),
        ]);
        expect(turns).toEqual([
            { role: "user", content: "正文" },
            { role: "assistant", content: "回答" },
        ]);
    });

    it("leaves out a guide injection", () => {
        // A guide injection steers the running turn. The person did not
        // type it, so it is not part of the conversation they share.
        const turns = chatExportTurns([
            message({ role: "user", content: "先修好缓存" }),
            message({ role: "user", content: "改为优先验证回归", kind: "guideInjection" }),
            message({ role: "assistant", content: "回答" }),
        ]);
        expect(turns).toEqual([
            { role: "user", content: "先修好缓存" },
            { role: "assistant", content: "回答" },
        ]);
    });

    it("leaves out a task the machine opened on its own", () => {
        // A deploy row carries the host's own words. The words the person
        // typed on another surface are theirs, so that row stays.
        const turns = chatExportTurns([
            message({ role: "user", content: "正文" }),
            message({ role: "user", content: "〔一键部署〕在 root@host 上部署 MaClawSrv", hostInitiated: true }),
            message({ role: "user", content: "〔远控〕北京天气，生成pdf", hostInitiated: true }),
            message({ role: "assistant", content: "回答" }),
        ]);
        expect(turns).toEqual([
            { role: "user", content: "正文" },
            { role: "user", content: "〔远控〕北京天气，生成pdf" },
            { role: "assistant", content: "回答" },
        ]);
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

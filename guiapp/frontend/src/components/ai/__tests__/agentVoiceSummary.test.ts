import { describe, expect, it } from "vitest";
import { agentVoiceSummaryText } from "../agentVoiceSummary";

describe("agentVoiceSummaryText", () => {
    it("stays silent while the switch is off", () => {
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "完成了" }, false)).toBe("");
    });

    it("speaks a settled desktop agent reply", () => {
        expect(agentVoiceSummaryText({ session_key: "desktop-user:E:/snake", text: " 贪吃蛇可以运行了 " }, true)).toBe("贪吃蛇可以运行了");
        expect(agentVoiceSummaryText({ session_key: "", text: "本地回复" }, true)).toBe("本地回复");
    });

    it("reads the JSON string the desktop event actually emits", () => {
        const payload = JSON.stringify({
            session_key: "desktop-user:E:/snake",
            text: "贪吃蛇可以运行了",
            request_id: "r1",
        });
        expect(agentVoiceSummaryText(payload, true)).toBe("贪吃蛇可以运行了");
    });

    it("skips bot, companion, and non-answer events", () => {
        expect(agentVoiceSummaryText({ session_key: "alice:bot_1", text: "bot", send_to_user: "bot" }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "file-companion:note", text: "笔记" }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "shown", send_to_user: "spoken elsewhere" }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "接着做。", response_source: "session_round_continuation" }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "Continuing." }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "还没结束", deferred: true }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", request_id: "teammate-wake-1", text: "Bot 1 还在重试" }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "\u0001先想一下" }, true)).toBe("");
        expect(agentVoiceSummaryText({ session_key: "desktop-user", text: "", error: "no_progress" }, true)).toBe("");
        expect(agentVoiceSummaryText("not-json", true)).toBe("");
    });

    it("speaks the visible failure sentence when the reply text is empty", () => {
        expect(agentVoiceSummaryText({
            session_key: "desktop-user:E:/snake",
            text: "",
            error: "AI assistant request ended without a final response.",
        }, true)).toBe("AI assistant request ended without a final response.");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user",
            text: "\u0001先想一下",
            error: "编译失败",
        }, true)).toBe("编译失败");
    });

    it("speaks the failure sentence that replaced the answer", () => {
        expect(agentVoiceSummaryText({
            session_key: "desktop-user:E:/snake",
            text: "上一轮已经写好了 main.cpp",
            error: "LLM call failed: connection reset",
        }, true)).toBe("LLM call failed. connection reset");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user:E:/snake",
            text: "上一轮已经写好了 main.cpp",
            error: "LLM call failed: connection reset",
        }, true, "zh-Hans")).toBe("LLM 调用失败。connection reset");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user:E:/snake",
            text: "已经写了一半",
            error: "LLM call failed: insufficient credits for this request: need 14.039 credits, available 9.360",
        }, true, "zh-Hans")).toBe("额度不足。本次请求需要 14.039 Credits，当前可用 9.360 Credits。请兑换额度或切换模型提供方后重试。");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user",
            text: "已经改完了",
            error: "cancelled during LLM retry",
        }, true)).toBe("cancelled during LLM retry");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user:E:/snake",
            text: "贪吃蛇可以运行了",
            error: "LLM call failed: 官方模型响应超时，请稍后重试",
        }, true)).toBe("贪吃蛇可以运行了");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user:E:/snake",
            text: "文件已生成",
            error: "LLM call failed: connection reset",
            local_file_path: "E:/snake/main.cpp",
        }, true)).toBe("文件已生成");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user",
            text: "已完成",
            error: "no_progress",
        }, true)).toBe("已完成");
        expect(agentVoiceSummaryText({
            session_key: "desktop-user",
            text: "这次发送需要你确认",
            error: "host rejected the send",
            response_source: "semantic_host_reject",
        }, true)).toBe("这次发送需要你确认");
    });
});

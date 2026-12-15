import { describe, expect, it } from "vitest";
import { assistantCancelReasonText } from "./assistantCancelReason";

describe("assistantCancelReasonText", () => {
    it("maps known cancellation sources to localized reasons", () => {
        expect(assistantCancelReasonText("mcp_host.request_context_done", "zh")).toContain("MCP 宿主请求已结束");
        expect(assistantCancelReasonText("wails.CancelAIAssistantSessionForSession", "zh")).toBe("已由你手动停止");
        expect(assistantCancelReasonText("remote_control.stop_task", "zh")).toContain("远程控制");
        expect(assistantCancelReasonText("remote_control.stop_task", "en")).toBe("Stopped from remote control");
        expect(assistantCancelReasonText("app_shutdown", "zh")).toContain("应用正在关闭");
        expect(assistantCancelReasonText("", "zh")).toBe("");
    });

    it("matches known sources case-insensitively and strips the slash-twin suffix", () => {
        expect(assistantCancelReasonText("CancelCurrentSession", "zh")).toBe("已由你手动停止");
        expect(assistantCancelReasonText("wails.CancelAIAssistantSessionForSession/slash-twin", "en")).toBe("Stopped by you");
        expect(assistantCancelReasonText("horizon.abandon", "zh")).toContain("长程任务已被放弃");
    });

    it("keeps an unknown source visible with its original casing", () => {
        expect(assistantCancelReasonText("custom.stop", "zh")).toContain("custom.stop");
        expect(assistantCancelReasonText("Host.StopTask", "zh")).toContain("Host.StopTask");
    });
});

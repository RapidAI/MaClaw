import { describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { createElement } from "react";
import {
    CHAT_TASK_STALE_AFTER_SECONDS,
    chatTaskElapsedLabel,
    chatTaskIsStale,
    chatTaskStaleLabel,
    chatTaskUpdatedAgeLabel,
    formatChatTaskClockTime,
    meaningfulChatTaskOpenProblems,
    parseTaskProgress,
    useChatTaskClock,
} from "../chatTaskStatus";

const NOW = Date.UTC(2026, 11, 15, 11, 25, 0);
const nowUnix = Math.floor(NOW / 1000);

describe("chatTaskStatus", () => {
    it("counts liveness from updated_at_unix and turns stale after two missed heartbeats", () => {
        expect(chatTaskIsStale(nowUnix - 10, NOW)).toBe(false);
        expect(chatTaskIsStale(nowUnix - (CHAT_TASK_STALE_AFTER_SECONDS - 1), NOW)).toBe(false);
        expect(chatTaskIsStale(nowUnix - CHAT_TASK_STALE_AFTER_SECONDS, NOW)).toBe(true);
        expect(chatTaskIsStale(undefined, NOW)).toBe(false);
    });

    it("formats update age, elapsed time and stale note in the reader's language", () => {
        expect(chatTaskUpdatedAgeLabel(nowUnix - 2, NOW, "zh")).toBe("刚刚更新");
        expect(chatTaskUpdatedAgeLabel(nowUnix - 12, NOW, "zh")).toBe("12 秒前更新");
        expect(chatTaskUpdatedAgeLabel(nowUnix - 125, NOW, "zh")).toBe("2 分钟前更新");
        expect(chatTaskUpdatedAgeLabel(nowUnix - 3720, NOW, "zh")).toBe("1 小时 2 分钟前更新");
        expect(chatTaskUpdatedAgeLabel(nowUnix - 12, NOW, "en")).toBe("Updated 12s ago");
        expect(chatTaskStaleLabel(nowUnix - 20, NOW, "zh")).toBe("");
        expect(chatTaskStaleLabel(nowUnix - 305, NOW, "zh")).toBe("已 5 分钟没有新动态");
        expect(chatTaskElapsedLabel(nowUnix - 125, NOW, "zh")).toBe("已运行 2 分钟");
        expect(chatTaskElapsedLabel(nowUnix - 3720, NOW, "en")).toBe("Running for 1h 2m");
        expect(chatTaskElapsedLabel(undefined, NOW, "zh")).toBe("");
    });

    it("formats clock times and hides the default open-problems filler", () => {
        expect(formatChatTaskClockTime(nowUnix - 60, NOW)).toMatch(/^\d{2}:\d{2}:\d{2}$/);
        expect(formatChatTaskClockTime(undefined, NOW)).toBe("");
        expect(meaningfulChatTaskOpenProblems("无")).toBe("");
        expect(meaningfulChatTaskOpenProblems("none")).toBe("");
        expect(meaningfulChatTaskOpenProblems("容器启动失败")).toBe("容器启动失败");
    });

    it("parses a tool progress line into an action label, tool name and details", () => {
        expect(parseTaskProgress("工具 · 远程操作 (ssh)", "zh")).toEqual({ label: "正在远程操作", tool: "ssh", detail: "" });
        expect(parseTaskProgress("__heartbeat__", "zh").label).toBe("");
    });

    it("ticks every enabled consumer from one shared clock", () => {
        vi.useFakeTimers();
        try {
            vi.setSystemTime(new Date(NOW));
            function ClockProbe({ label }: { label: string }) {
                const now = useChatTaskClock(true);
                return createElement("span", { "data-testid": "task-clock-" + label }, String(now));
            }
            const view = render(createElement("div", null, createElement(ClockProbe, { label: "a" }), createElement(ClockProbe, { label: "b" })));
            expect(screen.getByTestId("task-clock-a").textContent).toBe(String(NOW));
            expect(screen.getByTestId("task-clock-b").textContent).toBe(String(NOW));
            act(() => { vi.advanceTimersByTime(2000); });
            expect(screen.getByTestId("task-clock-a").textContent).toBe(String(NOW + 2000));
            expect(screen.getByTestId("task-clock-b").textContent).toBe(String(NOW + 2000));
            // The clock hands out one shared tick per second, not one per consumer.
            expect(vi.getTimerCount()).toBe(1);
            view.unmount();
            // The last consumer gone, the shared clock stops: no interval is
            // left running for a card that no longer exists.
            expect(vi.getTimerCount()).toBe(0);
        } finally {
            vi.useRealTimers();
        }
    });
});

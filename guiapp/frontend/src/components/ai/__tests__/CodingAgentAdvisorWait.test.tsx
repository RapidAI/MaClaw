// @vitest-environment jsdom
import React from "react";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
    CodingAgentAdvisorWait,
    codingAdvisorWaitElapsedLabel,
    codingAdvisorWaitElapsedMs,
    CODING_ADVISOR_WAIT_FALLBACK_MS,
} from "../CodingAgentAdvisorWait";
import { CodingAgentProcessTimeline } from "../CodingAgentProcessTimeline";

const BASE_MS = Date.parse("2026-12-19T00:00:00Z");

const event = (fields: Record<string, unknown>) => `Coding Agent Event: ${JSON.stringify({
    version: 1,
    agent: "coding",
    phase: "running",
    task_id: "T1",
    turn_id: "turn-1",
    round: 1,
    ...fields,
})}`;

const row = (id: string, sequence: number, content: string) => ({
    id,
    sequence,
    kind: "progress" as const,
    content,
    timestamp: BASE_MS + sequence * 1_000,
    startedAt: BASE_MS + sequence * 1_000,
});

const theme = { text: "#111827", fieldLabel: "#6b7280" } as never;

beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(BASE_MS);
    Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
});

afterEach(() => {
    cleanup();
    vi.useRealTimers();
});

describe("coding advisor wait timer", () => {
    it("formats elapsed time in all three languages", () => {
        expect(codingAdvisorWaitElapsedLabel(5_000, "zh-Hans")).toBe("已等 5 秒");
        expect(codingAdvisorWaitElapsedLabel(65_000, "zh-Hans")).toBe("已等 1 分 5 秒");
        expect(codingAdvisorWaitElapsedLabel(65_000, "zh-Hant")).toBe("已等 1 分 5 秒");
        expect(codingAdvisorWaitElapsedLabel(5_000, "en")).toBe("Waiting 5s");
        expect(codingAdvisorWaitElapsedLabel(65_000, "en")).toBe("Waiting 1m 5s");
    });

    it("clamps a future event timestamp to zero", () => {
        const wait = { model: "MiniMax-M4", timestamp: new Date(BASE_MS + 600_000).toISOString(), index: 1 };
        expect(codingAdvisorWaitElapsedMs(wait, BASE_MS, BASE_MS)).toBe(0);
        render(<CodingAgentAdvisorWait wait={wait} lang="zh-Hans" />);
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("已等 0 秒");
        act(() => { vi.advanceTimersByTime(2_000); });
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("已等 0 秒");
    });

    it("ticks once per second and adds the slower hint after one minute", () => {
        render(
            <CodingAgentAdvisorWait
                wait={{ model: "MiniMax-M4", timestamp: new Date(BASE_MS).toISOString(), index: 1 }}
                lang="zh-Hans"
            />,
        );
        const rowNode = screen.getByTestId("coding-agent-advisor-wait");
        expect(rowNode.textContent || "").toContain("正在咨询顾问 · MiniMax-M4");
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("已等 0 秒");
        expect(screen.queryByTestId("coding-agent-advisor-slow-hint")).toBeNull();

        act(() => { vi.advanceTimersByTime(61_000); });
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("已等 1 分 1 秒");
        expect(screen.getByTestId("coding-agent-advisor-slow-hint").textContent).toBe("顾问需要更长时间");
        expect(rowNode.querySelector('[data-process-icon="advisor"]')).toBeTruthy();
    });

    it("localizes the wait row and hint in English and Traditional Chinese", () => {
        const wait = { model: "MiniMax-M4", timestamp: new Date(BASE_MS - 61_000).toISOString(), index: 1 };
        const en = render(<CodingAgentAdvisorWait wait={wait} lang="en" />);
        expect(screen.getByTestId("coding-agent-advisor-wait").textContent || "").toContain("Consulting advisor · MiniMax-M4");
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("Waiting 1m 1s");
        expect(screen.getByTestId("coding-agent-advisor-slow-hint").textContent).toBe("The advisor is taking longer");
        en.unmount();

        render(<CodingAgentAdvisorWait wait={wait} lang="zh-Hant" />);
        expect(screen.getByTestId("coding-agent-advisor-wait").textContent || "").toContain("正在諮詢顧問 · MiniMax-M4");
        expect(screen.getByTestId("coding-agent-advisor-slow-hint").textContent).toBe("顧問需要更長時間");
    });

    it("keeps the event timestamp as the clock across a replayed render", () => {
        const ts = new Date(BASE_MS).toISOString();
        const view = render(
            <CodingAgentAdvisorWait wait={{ model: "MiniMax-M4", timestamp: ts, index: 1 }} lang="zh-Hans" />,
        );
        act(() => { vi.advanceTimersByTime(30_000); });
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("已等 30 秒");
        view.rerender(
            <CodingAgentAdvisorWait wait={{ model: "MiniMax-M4", timestamp: ts, index: 9 }} lang="zh-Hans" />,
        );
        expect(screen.getByTestId("coding-agent-advisor-elapsed").textContent).toBe("已等 30 秒");
    });

    it("clears the interval on unmount", () => {
        const view = render(
            <CodingAgentAdvisorWait
                wait={{ model: "MiniMax-M4", timestamp: new Date(BASE_MS).toISOString(), index: 1 }}
                lang="zh-Hans"
            />,
        );
        expect(vi.getTimerCount()).toBeGreaterThan(0);
        view.unmount();
        expect(vi.getTimerCount()).toBe(0);
    });

    it("stops painting and stops its timer past the provider ceiling", () => {
        const wait = {
            model: "MiniMax-M4",
            timestamp: new Date(BASE_MS - CODING_ADVISOR_WAIT_FALLBACK_MS - 1_000).toISOString(),
            index: 1,
        };
        const view = render(<CodingAgentAdvisorWait wait={wait} lang="zh-Hans" />);
        expect(view.queryByTestId("coding-agent-advisor-wait")).toBeNull();
        expect(vi.getTimerCount()).toBe(0);
    });
});

describe("coding timeline advisor waiting state", () => {
    it("shows the waiting row with the model and keeps the advisor out of the tool count", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("start", 1, event({
                        event: "tool_started",
                        detail: "consult_advisor",
                        model: "MiniMax-M4",
                        ts: new Date(BASE_MS).toISOString(),
                    })),
                ]}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );

        expect(screen.getByTestId("coding-agent-advisor-wait").textContent || "").toContain("正在咨询顾问 · MiniMax-M4");
        expect(screen.queryByTestId("coding-agent-advisor-marker")).toBeNull();
        const summary = screen.getByTestId("coding-agent-round-summary");
        expect(summary.textContent || "").toContain("正在咨询顾问");
        expect(summary.textContent || "").not.toContain("使用 1 个工具");
    });

    it("folds into the consulted marker once the consultation finishes with a model", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("start", 1, event({
                        event: "tool_started",
                        detail: "consult_advisor",
                        model: "MiniMax-M4",
                        ts: new Date(BASE_MS).toISOString(),
                    })),
                    row("end", 2, event({
                        event: "tool_finished",
                        detail: "consult_advisor",
                        outcome: "success",
                        model: "MiniMax-M4",
                    })),
                ]}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );

        expect(screen.queryByTestId("coding-agent-advisor-wait")).toBeNull();
        expect(screen.getByTestId("coding-agent-advisor-marker").textContent || "").toContain("已咨询顾问 · MiniMax-M4");
    });

    it("drops the waiting row on a failed terminal event and keeps the failed tool row", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("start", 1, event({
                        event: "tool_started",
                        detail: "consult_advisor",
                        model: "MiniMax-M4",
                        ts: new Date(BASE_MS).toISOString(),
                    })),
                    row("end", 2, event({
                        event: "tool_finished",
                        detail: "consult_advisor",
                        outcome: "failed",
                        summary: "顾问未复核：等待超过总时限",
                    })),
                ]}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );

        expect(screen.queryByTestId("coding-agent-advisor-wait")).toBeNull();
        expect(screen.queryByTestId("coding-agent-advisor-marker")).toBeNull();
        const failedRow = screen.getAllByTestId("coding-agent-process-detail").find((node) => node.getAttribute("data-failed") === "true");
        expect(failedRow?.textContent || "").toContain("已调用工具");
    });

    it("shows no waiting state for the same-model self-check that starts without a model", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("start", 1, event({ event: "tool_started", detail: "consult_advisor" })),
                    row("end", 2, event({
                        event: "tool_finished",
                        detail: "consult_advisor",
                        outcome: "failed",
                        summary: "顾问未复核：审查模型与本回合主模型是同一个模型",
                    })),
                ]}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );

        expect(screen.queryByTestId("coding-agent-advisor-wait")).toBeNull();
        expect(screen.queryByTestId("coding-agent-advisor-marker")).toBeNull();
        expect(screen.getByTestId("coding-agent-round-summary").textContent || "").not.toContain("使用 1 个工具");
    });

    it("only paints the waiting row while the turn is live", () => {
        const items = [
            row("start", 1, event({
                event: "tool_started",
                detail: "consult_advisor",
                model: "MiniMax-M4",
                ts: new Date(BASE_MS).toISOString(),
            })),
        ];
        const view = render(
            <CodingAgentProcessTimeline
                items={items}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );
        expect(screen.getByTestId("coding-agent-advisor-wait")).toBeTruthy();
        view.unmount();

        // A lost terminal event settles with the turn: the row must not stay.
        render(
            <CodingAgentProcessTimeline
                items={items}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live={false}
            />,
        );
        expect(screen.queryByTestId("coding-agent-advisor-wait")).toBeNull();
    });

    it("closes the waiting row when a later round opens", () => {
        render(
            <CodingAgentProcessTimeline
                items={[
                    row("start", 1, event({
                        event: "tool_started",
                        detail: "consult_advisor",
                        model: "MiniMax-M4",
                        ts: new Date(BASE_MS).toISOString(),
                    })),
                    row("next", 2, event({
                        event: "tool_started",
                        round: 2,
                        detail: "bash",
                        command: "go test ./...",
                    })),
                ]}
                theme={theme}
                lang="zh-Hans"
                lastThinkingIndex={-1}
                live
            />,
        );
        expect(screen.queryByTestId("coding-agent-advisor-wait")).toBeNull();
    });
});

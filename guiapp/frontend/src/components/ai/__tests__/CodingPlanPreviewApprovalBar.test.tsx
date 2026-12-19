// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CodingPlanPreviewApprovalBar } from "../CodingPlanPreviewApprovalBar";
import { lightTheme } from "../aiAssistantPanelTheme";
import type { CodePreviewTheme } from "../FileTabBar";

const codeTheme: CodePreviewTheme = {
    bg: "#ffffff",
    text: "#111827",
    textMuted: "#6b7280",
    border: "#e5e7eb",
    lineNumBg: "#f1f5f9",
    lineNumText: "#6b7280",
    tabBg: "#f8fafc",
    tabActiveBg: "#eef2ff",
    tabActiveText: "#4338ca",
    tabHoverBg: "#f1f5f9",
    diffAddBg: "#eef",
    diffAddText: "#080",
    diffDeleteBg: "#fee",
    diffDeleteText: "#c00",
    syntaxKeyword: "#00c",
    syntaxString: "#080",
    syntaxComment: "#888",
    syntaxNumber: "#a50",
    syntaxFunction: "#00c",
    syntaxType: "#00c",
    syntaxOperator: "#333",
};

function renderBar(overrides: Partial<React.ComponentProps<typeof CodingPlanPreviewApprovalBar>> = {}) {
    const onApprove = vi.fn();
    const onCancel = vi.fn();
    render(
        <CodingPlanPreviewApprovalBar
            lang="zh-Hans"
            theme={lightTheme}
            codeTheme={codeTheme}
            ready
            countdownSecs={42}
            onApprove={onApprove}
            onCancel={onCancel}
            {...overrides}
        />,
    );
    return { onApprove, onCancel };
}

describe("CodingPlanPreviewApprovalBar", () => {
    afterEach(() => cleanup());

    it("renders approve/cancel controls and the countdown for a pending plan", () => {
        const { onApprove, onCancel } = renderBar();

        expect(screen.getByTestId("coding-plan-preview-bar-title").textContent).toBe("计划待批准");
        expect(screen.getByTestId("coding-plan-preview-countdown").textContent).toBe("42s 后自动开始");
        expect(screen.getByTestId("coding-plan-preview-approve").textContent).toBe("批准计划");
        expect(screen.getByTestId("coding-plan-preview-cancel").textContent).toBe("取消计划");
        expect((screen.getByTestId("coding-plan-preview-approve") as HTMLButtonElement).disabled).toBe(false);

        fireEvent.click(screen.getByTestId("coding-plan-preview-approve"));
        fireEvent.click(screen.getByTestId("coding-plan-preview-cancel"));
        expect(onApprove).toHaveBeenCalledTimes(1);
        expect(onCancel).toHaveBeenCalledTimes(1);
    });

    it("disables both buttons and hides the countdown until the workbench can dispatch", () => {
        renderBar({ ready: false, countdownSecs: 12 });

        expect((screen.getByTestId("coding-plan-preview-approve") as HTMLButtonElement).disabled).toBe(true);
        expect((screen.getByTestId("coding-plan-preview-cancel") as HTMLButtonElement).disabled).toBe(true);
        expect(screen.queryByTestId("coding-plan-preview-countdown")).toBeNull();
    });

    it("localizes labels for English", () => {
        renderBar({ lang: "en", countdownSecs: null });
        expect(screen.getByTestId("coding-plan-preview-approve").textContent).toBe("Approve plan");
        expect(screen.getByTestId("coding-plan-preview-cancel").textContent).toBe("Cancel plan");
        expect(screen.queryByTestId("coding-plan-preview-countdown")).toBeNull();
    });
});

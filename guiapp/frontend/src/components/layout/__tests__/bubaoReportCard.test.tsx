import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { BubaoReportCard } from "../BubaoReportCard";
import type { Theme } from "../../ai/aiAssistantPanelTheme";

vi.mock("../../../../wailsjs/go/main/App", () => ({
    OpenFileOrShowInFolder: vi.fn(() => Promise.resolve()),
    ShowItemInFolder: vi.fn(() => Promise.resolve()),
}));

const theme = {} as Theme;

describe("BubaoReportCard", () => {
    it("hides duplicate conclusion when an improving report already shows gap or nextStep", () => {
        render(
            <BubaoReportCard
                report={{
                    projectPath: "D:/tasks/weather",
                    name: "查个北京天气，生成pdf",
                    reason: "improving",
                    gap: "缺少实时气象数据",
                    nextStep: "改用 wttr.in API 重新查询",
                    conclusion: "这一版缺少实时气象数据，接下来改用 wttr.in API 重新查询。",
                    body: "已为您生成并投递报告。",
                }}
                lang="zh"
                theme={theme}
                onOpenTask={() => {}}
            />,
        );
        expect(screen.getByTestId("bubao-report-status").textContent).toContain("缺少实时气象数据");
        expect(screen.getByTestId("bubao-report-status").textContent).toContain("改用 wttr.in API 重新查询");
        expect(screen.queryByTestId("bubao-report-conclusion")).toBeNull();
        expect(screen.getByTestId("bubao-report-body").textContent).toContain("已为您生成并投递报告");
    });

    it("keeps conclusion when an improving report has neither gap nor nextStep", () => {
        render(
            <BubaoReportCard
                report={{
                    projectPath: "D:/tasks/weather",
                    name: "查个北京天气，生成pdf",
                    reason: "improving",
                    conclusion: "这一版还需要补充实时数据。",
                    body: "已生成初稿。",
                }}
                lang="zh"
                theme={theme}
                onOpenTask={() => {}}
            />,
        );
        expect(screen.getByTestId("bubao-report-conclusion").textContent).toContain("补充实时数据");
    });

    it("does not double trailing sentence punctuation in improving gap text", () => {
        render(
            <BubaoReportCard
                report={{
                    projectPath: "D:/tasks/weather",
                    name: "查个北京天气，生成pdf",
                    reason: "improving",
                    gap: "没有完成任务的主要部分。",
                    nextStep: "改用 wttr.in API 重新查询",
                }}
                lang="zh"
                theme={theme}
                onOpenTask={() => {}}
            />,
        );
        const status = screen.getByTestId("bubao-report-status").textContent || "";
        expect(status).toContain("没有完成任务的主要部分。");
        expect(status).not.toContain("。。");
    });
});

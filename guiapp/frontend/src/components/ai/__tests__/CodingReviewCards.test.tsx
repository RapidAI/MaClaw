import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import CodingReviewCards, { codingReviewSnapshotFrom, codingRoleUsageRows } from "../CodingReviewCards";

describe("CodingReviewCards", () => {
    it("marks unresolved issues and shows disposition for answered ones", () => {
        render(
            <CodingReviewCards
                lang="zh"
                cards={[{
                    trigger: "final_review",
                    task_id: "T1",
                    reviewer_role: "review",
                    reviewer_model: "review-model",
                    same_model: true,
                    duration_ms: 1200,
                    verdict: "issues",
                    unresolved_count: 1,
                    input_tokens: 1000,
                    output_tokens: 200,
                    cost_rmb: 0.0123,
                    issues: [
                        { id: "T1-r1", target: "a.go", change: "补测试", unresolved: true },
                        { id: "T1-r2", target: "b.go", unresolved: false, disposition: "adopt" },
                    ],
                }]}
                summary={{ unresolved_issues: 1, by_role: { review: { input_tokens: 1000, output_tokens: 200, cost_rmb: 0.0123 } } }}
            />,
        );
        expect(screen.getByTestId("coding-review-cards")).toBeTruthy();
        expect(screen.getByTestId("coding-review-same-model").textContent).toContain("同款自审");
        expect(screen.getByTestId("coding-review-verdict").textContent).toContain("发现问题");
        const unresolved = screen.getAllByTestId("coding-review-issue-unresolved");
        expect(unresolved).toHaveLength(1);
        expect(unresolved[0].textContent).toContain("未处理");
        const dispositions = screen.getAllByTestId("coding-review-issue-disposition");
        expect(dispositions).toHaveLength(1);
        expect(dispositions[0].textContent).toContain("已采纳");
        expect(screen.getByTestId("coding-role-cost-review").textContent).toContain("in=1000");
        expect(screen.getByTestId("coding-review-unresolved-total").textContent).toContain("未处理问题");
    });

    it("localizes the budget-exhausted verdict", () => {
        render(<CodingReviewCards lang="zh" cards={[{ trigger: "final_review", verdict: "budget_exhausted" }]} />);
        expect(screen.getByTestId("coding-review-verdict").textContent).toContain("预算用尽");
    });

    it("renders the unresolved total even when role usage rows are empty", () => {
        render(
            <CodingReviewCards
                lang="zh"
                cards={[{
                    trigger: "plan_self_review",
                    verdict: "issues",
                    issues: [{ id: "coding-plan-r1", change: "补测试", unresolved: true }],
                }]}
                summary={{ unresolved_issues: 2, by_role: { review: {} } }}
            />,
        );
        expect(screen.queryByTestId("coding-role-cost-review")).toBeNull();
        expect(screen.getByTestId("coding-review-unresolved-total").textContent).toContain("未处理问题");
        expect(screen.getByTestId("coding-review-unresolved-total").textContent).toContain("2");
    });

    it("normalizes backend snapshot fields", () => {
        const snap = codingReviewSnapshotFrom({
            review_entries: [{ trigger: "advisor", verdict: "advised" }],
            review_summary: { unresolved_issues: 0, by_role: {} },
        });
        expect(snap.cards).toHaveLength(1);
        expect(snap.cards[0].trigger).toBe("advisor");
        expect(snap.summary?.unresolved_issues).toBe(0);
        const camel = codingReviewSnapshotFrom({ reviewEntries: [{ trigger: "advisor", verdict: "advised" }], reviewSummary: { unresolved_issues: 2 } });
        expect(camel.cards).toHaveLength(1);
        expect(camel.summary?.unresolved_issues).toBe(2);
        const empty = codingReviewSnapshotFrom({});
        expect(empty.cards).toHaveLength(0);
        expect(empty.summary).toBe(null);
    });

    it("orders role usage rows coding first", () => {
        const rows = codingRoleUsageRows({
            by_role: {
                review: { input_tokens: 10, output_tokens: 1, cost_rmb: 0.001 },
                coding: { input_tokens: 20, output_tokens: 2, cost_rmb: 0.002 },
            },
        });
        expect(rows.map((r) => r.role)).toEqual(["coding", "review"]);
        const filtered = codingRoleUsageRows({ by_role: { review: {} } });
        expect(filtered).toHaveLength(0);
    });
});

import { localizeText } from "./aiAssistantI18n";

export type CodingReviewIssueView = {
    id: string;
    op?: string;
    target?: string;
    change?: string;
    evidence?: string;
    unresolved?: boolean;
    disposition?: string;
    disposition_reason?: string;
    by_turn?: number;
};

export type CodingReviewCard = {
    task_id?: string;
    trigger: string;
    reviewer_role?: string;
    reviewer_model?: string;
    same_model?: boolean;
    duration_ms?: number;
    verdict: string;
    unresolved_count?: number;
    issues?: CodingReviewIssueView[];
    input_tokens?: number;
    output_tokens?: number;
    cost_rmb?: number;
    at_unix?: number;
};

export type CodingRoleUsage = {
    entries?: number;
    input_tokens?: number;
    output_tokens?: number;
    cost_rmb?: number;
};

export type CodingReviewSummaryView = {
    unresolved_issues?: number;
    same_model_rate?: number;
    by_role?: Record<string, CodingRoleUsage>;
};

export function codingReviewTriggerLabel(lang: string | null | undefined, trigger: string): string {
    switch (String(trigger || "").trim()) {
        case "plan_self_review":
            return localizeText(lang, "Plan self-review", "计划自审", "計畫自審");
        case "requirement_coverage":
            return localizeText(lang, "Requirement coverage", "需求覆盖核对", "需求覆蓋核對");
        case "final_review":
            return localizeText(lang, "Final review", "产出复核", "產出複核");
        case "advisor":
            return localizeText(lang, "Advisor", "顾问", "顧問");
        default:
            return String(trigger || "").trim() || "-";
    }
}

export function codingReviewVerdictLabel(lang: string | null | undefined, verdict: string): string {
    switch (String(verdict || "").trim()) {
        case "pass":
            return localizeText(lang, "passed", "通过", "通過");
        case "self_check":
            return localizeText(lang, "self-check", "同款自审", "同款自審");
        case "issues":
            return localizeText(lang, "issues found", "发现问题", "發現問題");
        case "not_passed":
            return localizeText(lang, "not passed", "未通过", "未通過");
        case "unreviewed":
            return localizeText(lang, "unreviewed", "未复核", "未複核");
        case "advised":
            return localizeText(lang, "advised", "已建议", "已建議");
        case "skipped":
            return localizeText(lang, "skipped", "跳过", "跳過");
        case "budget_exhausted":
            return localizeText(lang, "budget exhausted", "预算用尽", "預算用盡");
        default:
            return String(verdict || "").trim() || "-";
    }
}

export function codingReviewDispositionLabel(lang: string | null | undefined, action: string): string {
    switch (String(action || "").trim()) {
        case "adopt":
            return localizeText(lang, "adopted", "已采纳", "已採納");
        case "fix":
            return localizeText(lang, "fixed", "已修复", "已修復");
        case "reject":
            return localizeText(lang, "rejected", "已拒绝", "已拒絕");
        case "defer":
            return localizeText(lang, "deferred", "稍后处理", "稍後處理");
        default:
            return String(action || "").trim();
    }
}

export function codingRoleUsageRows(summary?: CodingReviewSummaryView | null): Array<{ role: string; usage: CodingRoleUsage }> {
    const byRole = summary && summary.by_role && typeof summary.by_role === "object" ? summary.by_role : {};
    const order = ["coding", "review"];
    const roles = Object.keys(byRole).sort((a, b) => {
        const ia = order.indexOf(a);
        const ib = order.indexOf(b);
        if (ia !== -1 || ib !== -1) return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib);
        return a.localeCompare(b);
    });
    return roles.map((role) => ({ role, usage: byRole[role] || {} })).filter((row) => {
        const u = row.usage;
        return Number(u.input_tokens) > 0 || Number(u.output_tokens) > 0 || Number(u.cost_rmb) > 0;
    });
}

export function codingReviewSnapshotFrom(source: any): { cards: CodingReviewCard[]; summary: CodingReviewSummaryView | null } {
    const rawCards = Array.isArray(source?.review_entries)
        ? source.review_entries
        : (Array.isArray(source?.reviewEntries) ? source.reviewEntries : []);
    const cards = rawCards.filter((c: any) => c && typeof c === "object") as CodingReviewCard[];
    const rawSummary = source?.review_summary ?? source?.reviewSummary ?? null;
    const summary = rawSummary && typeof rawSummary === "object" ? (rawSummary as CodingReviewSummaryView) : null;
    return { cards, summary };
}

export default function CodingReviewCards(props: {
    lang: string | null | undefined;
    cards: CodingReviewCard[];
    summary?: CodingReviewSummaryView | null;
    muted?: string;
}) {
    const { lang, cards, summary, muted } = props;
    const list = Array.isArray(cards) ? cards.slice(0, 5) : [];
    const roleRows = codingRoleUsageRows(summary);
    const unresolvedTotal = Number(summary?.unresolved_issues) || 0;
    if (list.length === 0 && roleRows.length === 0 && unresolvedTotal <= 0) return null;
    return (
        <div data-testid="coding-review-cards" style={{ marginTop: 6, display: "flex", flexDirection: "column", gap: 6, fontSize: 11, color: muted || undefined }}>
            {list.map((card, idx) => {
                const model = String(card.reviewer_model || "").trim();
                const role = String(card.reviewer_role || "").trim();
                const duration = Number(card.duration_ms) || 0;
                const inTok = Number(card.input_tokens) || 0;
                const outTok = Number(card.output_tokens) || 0;
                const cost = Number(card.cost_rmb) || 0;
                const issues = Array.isArray(card.issues) ? card.issues : [];
                return (
                    <div key={(card.trigger || "review") + "-" + (card.at_unix || 0) + "-" + idx} data-testid="coding-review-card" style={{ border: "1px solid color-mix(in srgb, currentColor 22%, transparent)", borderRadius: 6, padding: "4px 8px" }}>
                        <div style={{ display: "flex", flexWrap: "wrap", gap: 6, alignItems: "center" }}>
                            <strong>{codingReviewTriggerLabel(lang, card.trigger)}</strong>
                            {model ? <span data-testid="coding-review-model">{role ? role + ": " : ""}{model}</span> : null}
                            {card.same_model ? (
                                <span data-testid="coding-review-same-model" style={{ border: "1px solid currentColor", borderRadius: 999, padding: "0 5px" }}>
                                    {localizeText(lang, "Same-model self-check", "同款自审", "同款自審")}
                                </span>
                            ) : null}
                            <span data-testid="coding-review-verdict">{codingReviewVerdictLabel(lang, card.verdict)}</span>
                            {duration > 0 ? <span data-testid="coding-review-duration">{Math.round(duration)} ms</span> : null}
                            {inTok > 0 || outTok > 0 || cost > 0 ? (
                                <span data-testid="coding-review-usage">
                                    {localizeText(lang, "tokens", "用量", "用量")}: in={inTok} out={outTok}
                                    {cost > 0 ? " · ¥" + cost.toFixed(4) : ""}
                                </span>
                            ) : null}
                        </div>
                        {issues.length > 0 ? (
                            <ul style={{ margin: "3px 0 0", paddingLeft: 16 }}>
                                {issues.map((issue) => (
                                    <li key={issue.id || "issue"} data-testid="coding-review-issue">
                                        <span>{issue.id}</span>
                                        {issue.unresolved ? (
                                            <span data-testid="coding-review-issue-unresolved" style={{ marginLeft: 4, fontWeight: 600 }}>
                                                {localizeText(lang, "Unhandled", "未处理", "未處理")}
                                            </span>
                                        ) : (
                                            <span data-testid="coding-review-issue-disposition" style={{ marginLeft: 4 }}>
                                                {codingReviewDispositionLabel(lang, String(issue.disposition || ""))}
                                                {issue.disposition_reason ? " (" + issue.disposition_reason + ")" : ""}
                                            </span>
                                        )}
                                        {issue.op || issue.target || issue.change ? (
                                            <span style={{ marginLeft: 4 }}>
                                                {[issue.op, issue.target, issue.change].filter(Boolean).join(" · ")}
                                            </span>
                                        ) : null}
                                        {issue.evidence ? <span style={{ marginLeft: 4 }}>— {issue.evidence}</span> : null}
                                    </li>
                                ))}
                            </ul>
                        ) : null}
                    </div>
                );
            })}
            {roleRows.length > 0 || unresolvedTotal > 0 ? (
                <div data-testid="coding-role-cost" style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
                    {roleRows.length > 0 ? <span>{localizeText(lang, "By role", "按角色", "按角色")}:</span> : null}
                    {roleRows.map((row) => (
                        <span key={row.role} data-testid={"coding-role-cost-" + row.role}>
                            {row.role}: in={Number(row.usage.input_tokens) || 0} out={Number(row.usage.output_tokens) || 0}
                            {(Number(row.usage.cost_rmb) || 0) > 0 ? " · ¥" + (Number(row.usage.cost_rmb) || 0).toFixed(4) : ""}
                        </span>
                    ))}
                    {unresolvedTotal > 0 ? (
                        <span data-testid="coding-review-unresolved-total">
                            {localizeText(lang, "Unhandled issues", "未处理问题", "未處理問題")}: {unresolvedTotal}
                        </span>
                    ) : null}
                </div>
            ) : null}
        </div>
    );
}

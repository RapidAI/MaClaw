import { memo, useState } from "react";
import { BubaoPatrolConfirm } from "../../../wailsjs/go/main/App";
import { localizeText } from "../../i18n";
import type { StewardPatrolSuggestion } from "./bubaoSteward";

interface PatrolConfirmOutcome {
    status: string;
    reply: string;
}

/** 巡场建议卡（P1-4）。
 *
 * 巡场只提议；每条建议都摆出一扇确认门。用户不点确认，这里不会建任务、
 * 不会给旧任务发命令，也不会替用户结案异常。确认时把工作台当前授权档位
 * 带给宿主（P0-3 快照规则：确认后才派活，取当前档位）。 */
export const BubaoPatrolCard = memo(function BubaoPatrolCard({
    suggestions,
    lang,
    permissionMode,
}: {
    suggestions: StewardPatrolSuggestion[];
    lang?: string;
    permissionMode?: string;
}) {
    const [busyId, setBusyId] = useState("");
    const [outcomes, setOutcomes] = useState<Record<string, PatrolConfirmOutcome>>({});
    if (!suggestions || suggestions.length === 0) return null;
    const confirm = async (id: string) => {
        if (!id || busyId) return;
        setBusyId(id);
        try {
            const result = await BubaoPatrolConfirm({
                suggestion_id: id,
                permission_mode: permissionMode || "",
            });
            const ok = result?.ok === true;
            const status = String(result?.status || (ok ? "confirmed" : "failed"));
            const reply = String(result?.reply || "");
            setOutcomes((prev) => ({ ...prev, [id]: { status, reply } }));
        } catch {
            setOutcomes((prev) => ({
                ...prev,
                [id]: {
                    status: "failed",
                    reply: localizeText(lang, "Could not confirm right now. Please try again later.", "现在没法确认，请稍后再试。", "現在沒法確認，請稍後再試。"),
                },
            }));
        } finally {
            setBusyId("");
        }
    };
    return (
        <div
            data-testid="bubao-patrol-card"
            style={{
                display: "flex",
                flexDirection: "column",
                gap: 8,
                borderTop: "1px solid var(--theme-border, #e6edf5)",
                paddingTop: 8,
            }}
        >
            <div data-testid="bubao-patrol-card-title" style={{ fontSize: 12, fontWeight: 600, color: "var(--theme-text-secondary, #5b6b80)" }}>
                {localizeText(lang, "Suggestions — nothing is dispatched until you confirm", "建议（你点头才会派活）", "建議（你點頭才會派活）")}
            </div>
            {suggestions.map((suggestion) => {
                const outcome = outcomes[suggestion.id];
                const rawStatus = (outcome?.status || suggestion.status || "").trim();
                const status = rawStatus === "" ? "pending" : rawStatus;
                const reply = (outcome?.reply || suggestion.result || "").trim();
                const kindLabel = suggestion.kind === "adjust_task"
                    ? localizeText(lang, "Adjust task", "调整旧任务", "調整舊任務")
                    : localizeText(lang, "New task", "新开任务", "新開任務");
                const target = suggestion.kind === "adjust_task"
                    ? (suggestion.taskName || suggestion.name || "")
                    : (suggestion.projectName || suggestion.name || "");
                const detail = suggestion.kind === "adjust_task"
                    ? (suggestion.command || suggestion.goal || "")
                    : (suggestion.goal || "");
                const targetLine = suggestion.kind === "adjust_task"
                    ? localizeText(lang, "Task: " + target, "任务：" + target, "任務：" + target)
                    : localizeText(lang, "Project: " + target, "项目：" + target, "專案：" + target);
                return (
                    <div
                        key={suggestion.id}
                        data-testid="bubao-patrol-suggestion"
                        data-kind={suggestion.kind}
                        data-status={status}
                        style={{
                            display: "flex",
                            flexDirection: "column",
                            gap: 6,
                            border: "1px solid var(--theme-border, #e6edf5)",
                            borderRadius: 8,
                            padding: "8px 10px",
                            fontSize: 12,
                            lineHeight: 1.6,
                        }}
                    >
                        <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                            <span
                                data-testid="bubao-patrol-suggestion-kind"
                                style={{
                                    fontSize: 11,
                                    padding: "1px 6px",
                                    borderRadius: 999,
                                    background: "var(--theme-surface-muted, #eef2f7)",
                                    color: "var(--theme-text-secondary, #5b6b80)",
                                }}
                            >
                                {kindLabel}
                            </span>
                            <strong data-testid="bubao-patrol-suggestion-name">{suggestion.name}</strong>
                        </div>
                        {detail ? <div data-testid="bubao-patrol-suggestion-detail" style={{ color: "var(--theme-text-primary, #1a1a1a)", overflowWrap: "anywhere" }}>{detail}</div> : null}
                        {target ? <div data-testid="bubao-patrol-suggestion-target" style={{ color: "var(--theme-text-muted, #94a3b8)" }}>{targetLine}</div> : null}
                        <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                            {status === "pending" ? (
                                <button
                                    type="button"
                                    className="mc-artifact-btn--fill"
                                    data-testid="bubao-patrol-confirm"
                                    disabled={busyId === suggestion.id}
                                    onClick={() => { void confirm(suggestion.id); }}
                                >
                                    {localizeText(lang, "Confirm", "确认", "確認")}
                                </button>
                            ) : (
                                <span
                                    data-testid="bubao-patrol-status"
                                    style={{ color: status === "confirmed" ? "var(--theme-success, #11813a)" : "var(--theme-warning, #b26a00)" }}
                                >
                                    {status === "confirmed"
                                        ? localizeText(lang, "Confirmed", "已确认", "已確認")
                                        : localizeText(lang, "Not done", "没办成", "沒辦成")}
                                </span>
                            )}
                        </div>
                        {reply ? <div data-testid="bubao-patrol-reply" style={{ color: "var(--theme-text-secondary, #5b6b80)" }}>{reply}</div> : null}
                    </div>
                );
            })}
        </div>
    );
});

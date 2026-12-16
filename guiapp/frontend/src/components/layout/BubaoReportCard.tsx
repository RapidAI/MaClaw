import { memo } from "react";
import { OpenFileOrShowInFolder, ShowItemInFolder } from "../../../wailsjs/go/main/App";
import { localizeText } from "../../i18n";
import { MessageContentRenderer } from "../ai/MessageContentRenderer";
import type { Theme } from "../ai/aiAssistantPanelTheme";
import { stewardReportStatusSentence, stewardReportTone } from "./bubaoSteward";
import { BubaoPatrolCard } from "./BubaoPatrolCard";
import type { BubaoChatReport } from "./bubaoChat";

/** 布宝汇报一张卡片。
 *
 * 任务跑完，用户要的是结果，不是「任务完成了」这一句话。这张卡片一次
 * 给全：状态、布宝的结论、任务自己的完整回答、这一轮交付的文件，还有
 * 一扇直接跳进那个任务去接着操作的门。
 *
 * 结论与完整回答都走 Markdown 管线：任务自己的回答就是模型写的正文
 * （标题、列表、加粗、表格），原样摊开会把 ** 和 - 显示出来。 */
export const BubaoReportCard = memo(function BubaoReportCard({
    report,
    lang,
    theme,
    onOpenTask,
    permissionMode,
}: {
    report: BubaoChatReport;
    lang?: string;
    theme: Theme;
    onOpenTask: (projectPath: string) => void;
    /** 工作台当前授权档位：巡场建议确认后新建的任务取这一档（P0-3 快照规则）。 */
    permissionMode?: string;
}) {
    const status = stewardReportStatusSentence(report, lang);
    const conclusion = (report.conclusion || "").trim();
    const body = (report.body || report.text || "").trim();
    const attachments = report.attachments || [];
    // 文件可能有没列全的：说清楚一共几个、还剩几个没列，用户才知道该找谁。
    const attachmentsTotal = report.attachmentsTotal ?? attachments.length;
    const attachmentsTruncated = report.attachmentsTruncated === true && attachmentsTotal > attachments.length;
    const localTask = !report.location || report.location === "local";
    const tone = stewardReportTone(report.reason);
    return (
        <div
            className="bubao-bubble"
            data-role="assistant"
            data-testid="bubao-report"
            data-reason={report.reason}
            data-tone={tone}
            data-host-authored="false"
            style={{
                whiteSpace: "normal",
                display: "flex",
                flexDirection: "column",
                gap: 10,
                maxWidth: "min(100%, 46rem)",
                padding: "12px 14px",
            }}
        >
            <div style={{ display: "flex", alignItems: "center", gap: 8, fontWeight: 600, fontSize: 13 }}>
                <span
                    aria-hidden="true"
                    style={{
                        display: "inline-grid",
                        placeItems: "center",
                        width: 20,
                        height: 20,
                        flex: "none",
                        borderRadius: 999,
                        fontSize: 12,
                        fontWeight: 700,
                        color: tone === "done" ? "var(--theme-success, #11813a)" : tone === "attention" ? "var(--theme-warning, #b26a00)" : "var(--theme-text-muted, #94a3b8)",
                        background: tone === "done" ? "color-mix(in srgb, var(--theme-success, #11813a) 14%, transparent)" : tone === "attention" ? "color-mix(in srgb, var(--theme-warning, #b26a00) 14%, transparent)" : "var(--theme-surface-muted, #eef2f7)",
                    }}
                >
                    {tone === "done" ? "✓" : tone === "attention" ? "!" : tone === "cancelled" ? "×" : "…"}
                </span>
                <span data-testid="bubao-report-status">{status}</span>
            </div>
            {report.reason === "takeover" ? (
                <div
                    data-testid="bubao-report-takeover"
                    style={{
                        fontSize: 12,
                        lineHeight: 1.7,
                        color: "var(--theme-warning, #b26a00)",
                        background: "color-mix(in srgb, var(--theme-warning, #b26a00) 10%, transparent)",
                        border: "1px solid color-mix(in srgb, var(--theme-warning, #b26a00) 32%, transparent)",
                        borderRadius: 8,
                        padding: "8px 10px",
                    }}
                >
                    {localizeText(
                        lang,
                        "Bubao retried this task and it still did not succeed. Please take over the task yourself.",
                        "布宝已经重试过这项任务，仍然没有成功。请你亲自接管这个任务。",
                        "布寶已經重試過這項任務，仍然沒有成功。請你親自接管這個任務。",
                    )}
                </div>
            ) : null}
            {conclusion ? (
                <div
                    data-testid="bubao-report-conclusion"
                    style={{ fontSize: 13, lineHeight: 1.7, color: "var(--theme-text-primary, #1a1a1a)" }}
                >
                    <MessageContentRenderer content={conclusion} theme={theme} />
                </div>
            ) : null}
            {body ? (
                <div
                    data-testid="bubao-report-body"
                    style={{
                        fontSize: 12,
                        lineHeight: 1.7,
                        color: "var(--theme-text-secondary, #5b6b80)",
                        overflowWrap: "anywhere",
                        borderTop: "1px solid var(--theme-border, #e6edf5)",
                        paddingTop: 8,
                    }}
                >
                    <MessageContentRenderer content={body} theme={theme} />
                </div>
            ) : null}
            {report.reason === "patrol" && (report.patrolSuggestions?.length || 0) > 0 ? (
                <BubaoPatrolCard
                    suggestions={report.patrolSuggestions || []}
                    lang={lang}
                    permissionMode={permissionMode}
                />
            ) : null}
            {attachments.length > 0 ? (
                <div className="mc-task-artifacts bubao-report-artifacts" data-testid="bubao-report-artifacts">
                    <div className="mc-task-artifacts__head">
                        <span className="mc-task-artifacts__glyph" aria-hidden="true">◈</span>
                        <span className="mc-task-artifacts__label">{localizeText(lang, "Artifacts", "产出物", "產出物")}</span>
                        <span className="mc-task-artifacts__count">{attachmentsTotal}</span>
                    </div>
                    <div className="mc-task-artifacts__row">
                        {attachments.map((file) => (
                            <div className="mc-task-artifact-item" key={file.path} data-testid="bubao-report-artifact">
                                <div className="mc-task-artifact-item__head">
                                    <a
                                        className="mc-task-artifact"
                                        href="#"
                                        title={file.path}
                                        onClick={(event) => {
                                            event.preventDefault();
                                            openArtifact(file.path);
                                        }}
                                    >
                                        <span className="mc-task-artifact__icon mc-task-artifact__icon--glyph" aria-hidden="true">▤</span>
                                        <span className="mc-task-artifact__name">{file.name}</span>
                                        <span className="mc-task-artifact__open" aria-hidden="true">↗</span>
                                    </a>
                                </div>
                                {file.remote ? (
                                    <div style={{ fontSize: 11, color: "var(--theme-text-muted, #94a3b8)", marginTop: 4 }}>
                                        {localizeText(lang, "On another machine", "在另一台机器上", "在另一台機器上")}
                                    </div>
                                ) : (
                                    <div className="mc-task-result-card__actions mc-task-artifact-item__actions">
                                        <button
                                            type="button"
                                            className="mc-artifact-btn--fill"
                                            data-testid="bubao-report-artifact-open"
                                            onClick={(event) => {
                                                event.stopPropagation();
                                                openArtifact(file.path);
                                            }}
                                        >
                                            {localizeText(lang, "Open", "打开", "打開")}
                                        </button>
                                        <button
                                            type="button"
                                            data-testid="bubao-report-artifact-reveal"
                                            onClick={(event) => {
                                                event.stopPropagation();
                                                void ShowItemInFolder(file.path).catch(() => {});
                                            }}
                                        >
                                            {localizeText(lang, "Reveal", "定位", "定位")}
                                        </button>
                                    </div>
                                )}
                            </div>
                        ))}
                    </div>
                    {attachmentsTruncated ? (
                        <div
                            data-testid="bubao-report-artifacts-more"
                            style={{ fontSize: 11, color: "var(--theme-text-muted, #94a3b8)", marginTop: 6 }}
                        >
                            {localizeText(
                                lang,
                                (attachmentsTotal - attachments.length) + " more files are not listed",
                                "还有 " + (attachmentsTotal - attachments.length) + " 个文件没有列出来",
                                "還有 " + (attachmentsTotal - attachments.length) + " 個檔案沒有列出來",
                            )}
                        </div>
                    ) : null}
                </div>
            ) : null}
            {report.projectPath && localTask && report.reason !== "patrol" ? (
                <div className="mc-task-result-card__actions">
                    <button
                        type="button"
                        className="mc-artifact-btn--fill"
                        data-testid="bubao-report-open-task"
                        onClick={() => onOpenTask(report.projectPath)}
                    >
                        {localizeText(lang, "Take over the task", "亲自操作任务", "親自操作任務")}
                    </button>
                </div>
            ) : null}
        </div>
    );
});

/** openArtifact hands a delivered file to the shell.
 *
 * A missing binding throws synchronously: the file must not read as a
 * broken one just because the opener is not here. */
function openArtifact(path: string) {
    if (!path) return;
    try {
        void OpenFileOrShowInFolder(path).catch(() => {});
    } catch {
        // no-op: the shell opener is unavailable on this machine
    }
}

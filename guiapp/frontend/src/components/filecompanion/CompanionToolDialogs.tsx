import { useEffect, useState } from "react";
import { FileCompanionExportPaper, FileCompanionExportSnippet, ShowItemInFolder } from "../../../wailsjs/go/main/App";
import { copyTextToClipboard } from "../ai/AssistantReplyCopyButton";
import { companionFill, cs, getCompanionUiLang } from "../../i18n/mnCompanion";
import { useToast } from "../Toast";
import { companionSnippetText, type CompanionSnippetFormat } from "./companionSnippet";

function toolDialogError(err: unknown): string {
    if (err instanceof Error && err.message.trim()) return cs(err.message.trim());
    const raw = String(err ?? "").trim();
    return raw ? cs(raw) : cs("操作失败");
}

function DialogCloseButton({ onClose, disabled }: { onClose: () => void; disabled?: boolean }) {
    return (
        <button
            type="button"
            className="file-companion-dialog-x"
            data-testid="file-companion-tool-dialog-close"
            aria-label={cs("关闭")}
            disabled={disabled}
            onClick={() => { if (!disabled) onClose(); }}
        >
            <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
                <path d="M3 3l10 10M13 3L3 13" />
            </svg>
        </button>
    );
}

function useToolDialogEscape(onClose: () => void, disabled: boolean) {
    useEffect(() => {
        const onKey = (event: KeyboardEvent) => {
            if (event.key !== "Escape") return;
            event.preventDefault();
            event.stopPropagation();
            if (!disabled) onClose();
        };
        window.addEventListener("keydown", onKey, true);
        return () => window.removeEventListener("keydown", onKey, true);
    }, [disabled, onClose]);
}

export function CompanionSnippetDialog({ path, text, page, onClose }: { path: string; text: string; page?: number; onClose: () => void }) {
    const [format, setFormat] = useState<CompanionSnippetFormat>("markdown");
    const [busy, setBusy] = useState<"" | "copy" | "save">("");
    const { showToast } = useToast();
    const formatted = companionSnippetText(text, format);
    const disabled = busy !== "";
    useToolDialogEscape(onClose, disabled);
    const copy = async () => {
        if (disabled) return;
        setBusy("copy");
        try {
            const ok = await copyTextToClipboard(formatted);
            showToast(ok ? cs("已复制片段") : cs("复制失败"), ok ? "success" : "error", 4000);
        } catch (err) {
            showToast(toolDialogError(err), "error", 5000);
        } finally {
            setBusy("");
        }
    };
    const save = async () => {
        if (disabled) return;
        setBusy("save");
        try {
            const dest = await FileCompanionExportSnippet(path, formatted, format === "markdown" ? "md" : "tex");
            if (dest) {
                showToast(cs("已导出片段"), "success", 4000);
                void ShowItemInFolder(dest).catch(() => undefined);
            }
        } catch (err) {
            showToast(toolDialogError(err), "error", 6000);
        } finally {
            setBusy("");
        }
    };
    const lang = getCompanionUiLang();
    const meta = [
        typeof page === "number" && page > 0 ? companionFill(lang, "第 ${page} 页", { page }) : "",
        companionFill(lang, "已选 ${n} 字", { n: text.length }),
    ].filter(Boolean).join(" · ");
    return (
        <div className="file-companion-dialog file-companion-tool-dialog" data-testid="file-companion-snippet-dialog" role="dialog" aria-modal="true" aria-labelledby="file-companion-snippet-title">
            <div className="file-companion-dialog-scrim" data-testid="file-companion-snippet-scrim" onMouseDown={() => { if (!disabled) onClose(); }} />
            <div className="file-companion-dialog-card">
                <header className="file-companion-dialog-head">
                    <div className="file-companion-dialog-heading">
                        <h2 id="file-companion-snippet-title">{cs("导出选中片段")}</h2>
                        <p className="file-companion-dialog-sub">{meta}</p>
                    </div>
                    <DialogCloseButton onClose={onClose} disabled={disabled} />
                </header>
                <div className="file-companion-tool-dialog-body">
                    <div className="file-companion-tool-dialog-segment" role="group" aria-label={cs("片段格式")}>
                        <button type="button" data-testid="snippet-format-markdown" aria-pressed={format === "markdown"} className={format === "markdown" ? "is-active" : ""} onClick={() => setFormat("markdown")}>Markdown</button>
                        <button type="button" data-testid="snippet-format-latex" aria-pressed={format === "latex"} className={format === "latex" ? "is-active" : ""} onClick={() => setFormat("latex")}>LaTeX</button>
                    </div>
                    <pre className="file-companion-snippet-preview" data-testid="snippet-preview">{formatted}</pre>
                </div>
                <footer className="file-companion-tool-dialog-foot">
                    <button type="button" className="file-companion-dialog-secondary" data-testid="snippet-copy" disabled={disabled} onClick={() => { void copy(); }}>{busy === "copy" ? cs("正在复制…") : cs("复制")}</button>
                    <button type="button" className="file-companion-dialog-primary" data-testid="snippet-save" disabled={disabled} onClick={() => { void save(); }}>{busy === "save" ? cs("正在保存…") : cs("保存为文件")}</button>
                </footer>
            </div>
        </div>
    );
}

export function CompanionPaperExportDialog({ path, onClose }: { path: string; onClose: () => void }) {
    const [format, setFormat] = useState<"pdf" | "markdown" | "latex">("pdf");
    const [busy, setBusy] = useState(false);
    const { showToast } = useToast();
    useToolDialogEscape(onClose, busy);
    const save = async () => {
        if (busy) return;
        setBusy(true);
        try {
            const dest = await FileCompanionExportPaper(path, format);
            if (dest) {
                showToast(cs("已导出解读"), "success", 4000);
                void ShowItemInFolder(dest).catch(() => undefined);
            }
        } catch (err) {
            showToast(toolDialogError(err), "error", 6000);
        } finally {
            setBusy(false);
        }
    };
    const options: Array<{ id: "pdf" | "markdown" | "latex"; label: string; hint: string }> = [
        { id: "pdf", label: "PDF", hint: cs("保持解读报告原有版式") },
        { id: "markdown", label: "Markdown", hint: cs("保留标题、公式与列表") },
        { id: "latex", label: "LaTeX", hint: cs("生成可用 XeLaTeX 编译的文档") },
    ];
    return (
        <div className="file-companion-dialog file-companion-tool-dialog" data-testid="file-companion-paper-export-dialog" role="dialog" aria-modal="true" aria-labelledby="file-companion-paper-export-title">
            <div className="file-companion-dialog-scrim" data-testid="file-companion-paper-export-scrim" onMouseDown={() => { if (!busy) onClose(); }} />
            <div className="file-companion-dialog-card">
                <header className="file-companion-dialog-head">
                    <div className="file-companion-dialog-heading">
                        <h2 id="file-companion-paper-export-title">{cs("导出解读")}</h2>
                        <p className="file-companion-dialog-sub">{cs("把已经生成的论文解读另存一份")}</p>
                    </div>
                    <DialogCloseButton onClose={onClose} disabled={busy} />
                </header>
                <div className="file-companion-tool-dialog-body">
                    <div className="file-companion-tool-dialog-options" role="radiogroup" aria-label={cs("导出格式")}>
                        {options.map((option) => (
                            <button key={option.id} type="button" role="radio" aria-checked={format === option.id} data-testid={`paper-export-${option.id}`} className={format === option.id ? "file-companion-tool-dialog-option is-active" : "file-companion-tool-dialog-option"} onClick={() => setFormat(option.id)}>
                                <span className="file-companion-tool-dialog-option-label">{option.label}</span>
                                <span className="file-companion-tool-dialog-option-hint">{option.hint}</span>
                            </button>
                        ))}
                    </div>
                </div>
                <footer className="file-companion-tool-dialog-foot">
                    <button type="button" className="file-companion-dialog-secondary" data-testid="paper-export-cancel" disabled={busy} onClick={onClose}>{cs("取消")}</button>
                    <button type="button" className="file-companion-dialog-primary" data-testid="paper-export-save" disabled={busy} onClick={() => { void save(); }}>{busy ? cs("正在导出…") : cs("导出")}</button>
                </footer>
            </div>
        </div>
    );
}

export type CompanionTeachingKind = "handout" | "quiz-section" | "quiz-midterm" | "quiz-final";

export function CompanionTeachingDialog({ kind, hasSelection, selectionText, onClose, onSend }: { kind: CompanionTeachingKind; hasSelection: boolean; selectionText?: string; onClose: () => void; onSend: (text: string) => void }) {
    const [scope, setScope] = useState<"full" | "selection">("full");
    const [detail, setDetail] = useState<"brief" | "standard" | "detailed">("standard");
    const [chapter, setChapter] = useState(kind === "quiz-midterm" ? "前半本（约前 50%）" : "全文");
    const [count, setCount] = useState(kind === "quiz-final" ? "20" : "10");
    const [difficulty, setDifficulty] = useState("标准");
    useToolDialogEscape(onClose, false);
    const title = kind === "handout" ? cs("生成讲义（自学版）") : kind === "quiz-section" ? cs("生成章节测试题") : kind === "quiz-midterm" ? cs("生成期中测试题") : cs("生成期末 / 全文测试题");
    let text = "";
    if (kind === "handout") {
        const scopeLabel = scope === "selection" ? cs("选中片段") : cs("全文");
        const detailLabel = detail === "brief" ? cs("精简") : detail === "detailed" ? cs("详细") : cs("标准");
        // The selection travels with the question: the backend teaching turn
        // drops req.Selection, so the text itself must carry the excerpt.
        const excerpt = scope === "selection" && selectionText && selectionText.trim() ? `\n\n选中的原文：\n${selectionText.trim()}` : "";
        text = `生成讲义\n范围：${scopeLabel}；详细程度：${detailLabel}${excerpt}`;
    } else if (kind === "quiz-section") {
        text = `生成章节测试题\n章节：${chapter.trim() || "全文"}；题量：${count || "10"} 题；难度：${difficulty}`;
    } else if (kind === "quiz-midterm") {
        text = `生成期中测试题\n范围：${chapter.trim() || "前半本（约前 50%）"}；题量：${count || "10"} 题；难度：${difficulty}`;
    } else {
        text = `生成期末测试题\n范围：全文；题量：${count || "20"} 题；难度：${difficulty}`;
    }
    const submit = () => {
        onSend(text);
        onClose();
    };
    return (
        <div className="file-companion-dialog file-companion-tool-dialog" data-testid="file-companion-teaching-dialog" data-kind={kind} role="dialog" aria-modal="true" aria-labelledby="file-companion-teaching-title">
            <div className="file-companion-dialog-scrim" data-testid="file-companion-teaching-scrim" onMouseDown={onClose} />
            <div className="file-companion-dialog-card">
                <header className="file-companion-dialog-head">
                    <div className="file-companion-dialog-heading">
                        <h2 id="file-companion-teaching-title">{title}</h2>
                        <p className="file-companion-dialog-sub">{kind === "handout" ? cs("逐节精讲、概念解释与自测") : kind === "quiz-section" ? cs("按章节出题，默认同时生成学生卷与完整版") : kind === "quiz-midterm" ? cs("覆盖前半本内容，默认同时生成学生卷与完整版") : cs("覆盖全文，默认同时生成学生卷与完整版")}</p>
                    </div>
                    <DialogCloseButton onClose={onClose} />
                </header>
                <div className="file-companion-tool-dialog-body">
                    {kind === "handout" ? (
                        <>
                            <div className="file-companion-tool-dialog-field">
                                <span className="file-companion-tool-dialog-label">{cs("范围")}</span>
                                <div className="file-companion-tool-dialog-segment" role="group" aria-label={cs("范围")}>
                                    <button type="button" data-testid="teaching-scope-full" aria-pressed={scope === "full"} className={scope === "full" ? "is-active" : ""} onClick={() => setScope("full")}>{cs("全文")}</button>
                                    <button type="button" data-testid="teaching-scope-selection" aria-pressed={scope === "selection"} className={scope === "selection" ? "is-active" : ""} disabled={!hasSelection} onClick={() => setScope("selection")}>{cs("选中片段")}</button>
                                </div>
                            </div>
                            <div className="file-companion-tool-dialog-field">
                                <span className="file-companion-tool-dialog-label">{cs("详细程度")}</span>
                                <div className="file-companion-tool-dialog-segment" role="group" aria-label={cs("详细程度")}>
                                    {(["brief", "standard", "detailed"] as const).map((item) => (
                                        <button key={item} type="button" data-testid={`teaching-detail-${item}`} aria-pressed={detail === item} className={detail === item ? "is-active" : ""} onClick={() => setDetail(item)}>{item === "brief" ? cs("精简") : item === "detailed" ? cs("详细") : cs("标准")}</button>
                                    ))}
                                </div>
                            </div>
                        </>
                    ) : (
                        <>
                            {kind === "quiz-section" || kind === "quiz-midterm" ? (
                                <label className="file-companion-tool-dialog-field">
                                    <span className="file-companion-tool-dialog-label">{kind === "quiz-midterm" ? cs("范围") : cs("章节范围")}</span>
                                    <input className="file-companion-dialog-input" data-testid="teaching-chapter" value={chapter} onChange={(event) => setChapter(event.target.value)} placeholder={kind === "quiz-midterm" ? cs("默认：前半本（约前 50%）") : cs("例如：第 3 章，或第 1–2 章")} />
                                </label>
                            ) : null}
                            <label className="file-companion-tool-dialog-field">
                                <span className="file-companion-tool-dialog-label">{cs("题量")}</span>
                                <input className="file-companion-dialog-input" data-testid="teaching-count" type="number" min={1} max={50} value={count} onChange={(event) => setCount(event.target.value)} />
                            </label>
                            <label className="file-companion-tool-dialog-field">
                                <span className="file-companion-tool-dialog-label">{cs("难度")}</span>
                                <select className="file-companion-dialog-input" data-testid="teaching-difficulty" value={difficulty} onChange={(event) => setDifficulty(event.target.value)}>
                                    <option value="基础">{cs("基础")}</option>
                                    <option value="标准">{cs("标准")}</option>
                                    <option value="挑战">{cs("挑战")}</option>
                                </select>
                            </label>
                        </>
                    )}
                    <p className="file-companion-tool-dialog-note">{kind === "handout" ? cs("讲义会包含导读、逐节精讲、难点放大与公式速查，生成后导出为 PDF。") : cs("试卷部分不出现答案；参考答案与评分标准只放在文末，并默认另存一份不含答案的学生卷，均导出为 PDF。")}</p>
                </div>
                <footer className="file-companion-tool-dialog-foot">
                    <button type="button" className="file-companion-dialog-secondary" data-testid="teaching-cancel" onClick={onClose}>{cs("取消")}</button>
                    <button type="button" className="file-companion-dialog-primary" data-testid="teaching-submit" onClick={submit}>{cs("生成")}</button>
                </footer>
            </div>
        </div>
    );
}

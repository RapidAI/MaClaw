/**
 * Virtual markdown document for a coding plan that is waiting for approval.
 *
 * The plan content already lives in memory (`codingExecutionPlan`); the
 * preview pane renders it through the shared MarkdownPreview as a read-only
 * tab instead of touching a workspace file. The approval bar reads
 * `planDocument` off the active CodeFile to decide where the confirm/cancel
 * controls go.
 */
import { localizeText } from "./aiAssistantI18n";
import type { CodeFile } from "./useCodePreviewState";

/** Stable virtual path: one plan tab per task, refreshed in place on revisions. */
export const CODING_PLAN_DOCUMENT_PATH = "coding-plans/plan.md";

/** Build the preview tab for the pending plan markdown. */
export function codingPlanDocumentFile(input: {
    markdown: string;
    projectPath?: string;
    lang?: string;
    updatedAt?: number;
}): CodeFile {
    const body = String(input.markdown || "").trim();
    const heading = localizeText(input.lang, "Execution plan", "执行计划", "執行計畫");
    const content = /^#\s/.test(body) ? body : `# ${heading}\n\n${body}`;
    return {
        filePath: CODING_PLAN_DOCUMENT_PATH,
        fileName: "plan.md",
        content,
        opType: "read",
        language: "markdown",
        updatedAt: input.updatedAt ?? Date.now(),
        projectPath: input.projectPath || undefined,
        planDocument: true,
    };
}

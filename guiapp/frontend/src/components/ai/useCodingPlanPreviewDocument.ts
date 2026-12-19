import { useCallback, useEffect, useRef } from "react";
import type { CodeFile } from "./useCodePreviewState";
import { CODING_PLAN_DOCUMENT_PATH, codingPlanDocumentFile } from "./codingPlanDocument";

export type CodingPlanPreviewDocumentOptions = {
    /** Pure-coding workbench only: the preview pane is the local/SSH one. */
    enabled: boolean;
    /** True while the plan gate is open (pending approval and no step started). */
    gateOpen: boolean;
    /** The pending plan markdown (codingExecutionPlan while awaiting approval). */
    markdown: string;
    projectPath?: string;
    /** Tab identity: a tab switch must not close another tab's restored plan tab. */
    scopeKey?: string;
    lang?: string;
    hasPlanDocumentTab: boolean;
    adoptPreviewFile: (file: CodeFile) => void;
    closeCodeFile: (filePath: string) => void;
    focusFileBody: () => void;
};

/**
 * Opens/updates the pending plan as a markdown document in the preview pane
 * whenever the coding agent enters the approval gate. The document stays open
 * after approval; it is removed once the plan is cleared/rejected.
 *
 * Returns `openPlanDocument` so the plan gate row can bring a closed tab back
 * without waiting for a revision.
 */
export function useCodingPlanPreviewDocument(options: CodingPlanPreviewDocumentOptions): { openPlanDocument: () => void } {
    const markdown = String(options.markdown || "").trim();
    const projectPath = String(options.projectPath || "").trim();
    const lang = options.lang;
    const scopeKey = `${options.scopeKey || ""}\0${projectPath}`;
    const openedKey = `${lang || ""}\0${markdown}`;
    const lastOpenedRef = useRef("");
    const planActiveRef = useRef(false);
    const gatePrevRef = useRef(false);
    const scopeRef = useRef(scopeKey);
    const adoptRef = useRef(options.adoptPreviewFile);
    adoptRef.current = options.adoptPreviewFile;
    const closeRef = useRef(options.closeCodeFile);
    closeRef.current = options.closeCodeFile;
    const focusRef = useRef(options.focusFileBody);
    focusRef.current = options.focusFileBody;
    const showDocument = useCallback((body: string) => {
        if (!body) return;
        adoptRef.current(codingPlanDocumentFile({ markdown: body, projectPath: projectPath || undefined, lang }));
        focusRef.current();
    }, [lang, projectPath]);
    useEffect(() => {
        if (scopeRef.current !== scopeKey) {
            // A tab switch drops the previous tab's gate state before this
            // tab's status hydrates; reset without closing a restored plan
            // tab, then evaluate this tab's current state below.
            scopeRef.current = scopeKey;
            lastOpenedRef.current = "";
            planActiveRef.current = false;
            gatePrevRef.current = false;
        }
        if (!options.enabled) {
            lastOpenedRef.current = "";
            gatePrevRef.current = false;
            planActiveRef.current = false;
            return;
        }
        const gateOpened = options.gateOpen && !gatePrevRef.current;
        gatePrevRef.current = options.gateOpen;
        if (options.gateOpen) {
            if (markdown && (lastOpenedRef.current !== openedKey || (gateOpened && !options.hasPlanDocumentTab))) {
                lastOpenedRef.current = openedKey;
                showDocument(markdown);
            }
            if (markdown) planActiveRef.current = true;
            return;
        }
        if (markdown) {
            // Approved / running plan: keep its document; it is closed only
            // once the plan itself is cleared.
            planActiveRef.current = true;
            return;
        }
        lastOpenedRef.current = "";
        if (planActiveRef.current && options.hasPlanDocumentTab) {
            closeRef.current(CODING_PLAN_DOCUMENT_PATH);
        }
        planActiveRef.current = false;
    }, [options.enabled, options.gateOpen, markdown, openedKey, options.hasPlanDocumentTab, scopeKey, showDocument]);
    const openPlanDocument = useCallback(() => {
        if (!markdown) return;
        lastOpenedRef.current = openedKey;
        showDocument(markdown);
    }, [markdown, openedKey, showDocument]);
    return { openPlanDocument };
}

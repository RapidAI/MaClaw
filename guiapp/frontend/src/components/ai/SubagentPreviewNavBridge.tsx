/**
 * Listens for subagent-preview nav intents (chip rows / catalog view) and
 * opens the matching VIRTUAL document in this panel's code-preview state.
 * Renders nothing; enabled while a pure-coding project tab is active and the
 * preview is allowed — the chip never gets the open props otherwise.
 */
import { useEffect, useRef } from "react";
import type { CodeFile } from "./useCodePreviewState";
import { localizeText } from "./aiAssistantI18n";
import { onOpenSubagentPreview, type OpenSubagentPreviewDetail } from "./subagentPreviewNav";
import { normalizeProjectSessionPath } from "./assistantSessionPath";

const CATALOG_PATH = "coding-subagents/catalog.md";

export function subagentTabPath(childTaskID?: string): string {
    const child = String(childTaskID || "").trim();
    return child ? `coding-subagents/child-${child}.md` : CATALOG_PATH;
}

export function SubagentPreviewNavBridge({ enabled, lang, projectPath, adoptPreviewFile, focusFile, previewAllowed }: {
    enabled: boolean;
    lang?: string;
    projectPath: string;
    adoptPreviewFile: (file: CodeFile) => void;
    focusFile: (filePath: string) => void;
    previewAllowed: boolean;
}) {
    // Latest refs: the listener stays subscribed across tab switches while the
    // handler always resolves the CURRENT session path and callbacks.
    const langRef = useRef(lang);
    langRef.current = lang;
    const projectRef = useRef(projectPath);
    projectRef.current = projectPath;
    const adoptRef = useRef(adoptPreviewFile);
    adoptRef.current = adoptPreviewFile;
    const focusRef = useRef(focusFile);
    focusRef.current = focusFile;

    useEffect(() => {
        if (!enabled || !previewAllowed) return;
        const open = (detail: OpenSubagentPreviewDetail) => {
            const path = normalizeProjectSessionPath(projectRef.current || detail.projectPath);
            if (!path) return;
            const child = String(detail.childTaskID || "").trim();
            const customTitle = String(detail.title || "").trim();
            const filePath = subagentTabPath(child);
            const file: CodeFile = {
                filePath,
                fileName: child
                    ? (customTitle || localizeText(langRef.current, "Subagent", "子代理工作过程", "子代理工作過程"))
                    : localizeText(langRef.current, "Subagents", "子代理列表", "子代理列表"),
                content: "",
                opType: "read",
                language: "markdown",
                updatedAt: Date.now(),
                projectPath: path,
                ...(child ? { subagentOutput: child } : { subagentCatalog: true }),
            };
            adoptRef.current(file);
            focusRef.current(filePath);
        };
        return onOpenSubagentPreview(open);
    }, [enabled, previewAllowed]);

    return null;
}

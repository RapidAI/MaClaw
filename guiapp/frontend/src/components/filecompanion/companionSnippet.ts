export type CompanionSnippetFormat = "markdown" | "latex";

function hasDelimitedMath(text: string): boolean {
    return /\$[^$\n]+\$|\$\$[\s\S]+?\$\$|\\\([\s\S]+?\\\)|\\\[[\s\S]+?\\\]/.test(text);
}

function looksLikeFormula(text: string): boolean {
    const trimmed = text.trim();
    if (!trimmed) return false;
    if (/[\u3400-\u9fff]/.test(trimmed)) return false;
    if (/\\[A-Za-z]+/.test(trimmed)) return true;
    if (/[=<>^_]/.test(trimmed) && /[A-Za-z0-9]/.test(trimmed)) return true;
    return false;
}

function escapeLatex(text: string): string {
    return text.replace(/[\\{}$&#^_%~]/g, (ch) => {
        switch (ch) {
            case "\\": return "\\textbackslash{}";
            case "{": return "\\{";
            case "}": return "\\}";
            case "$": return "\\$";
            case "&": return "\\&";
            case "#": return "\\#";
            case "^": return "\\textasciicircum{}";
            case "_": return "\\_";
            case "%": return "\\%";
            case "~": return "\\textasciitilde{}";
            default: return ch;
        }
    });
}

/**
 * Turn a reader's selection into the text that is copied or saved.
 * Markdown keeps existing TeX delimiters and wraps a bare formula in $...$/$$...$$.
 * LaTeX keeps delimited math untouched, wraps a bare formula in \[...\], and
 * escapes ordinary prose so a snippet can be pasted into a .tex file safely.
 */
export function companionSnippetText(text: string, format: CompanionSnippetFormat): string {
    const body = text.replace(/\r\n?/g, "\n").trim();
    if (!body) return "";
    const delimited = hasDelimitedMath(body);
    const formula = !delimited && looksLikeFormula(body);
    if (format === "markdown") {
        if (!formula) return body;
        return body.includes("\n") ? `$$\n${body}\n$$` : `$${body}$`;
    }
    if (delimited) return body;
    if (formula) return `\\[\n${body}\n\\]`;
    return escapeLatex(body);
}

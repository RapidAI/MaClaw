import { localizeText } from "./aiAssistantI18n";

const projectSearchDateFormatter = new Intl.DateTimeFormat(undefined, {
    year: "numeric",
    month: "numeric",
    day: "numeric",
});

export function formatProjectSearchTime(lang: string, iso?: string): string {
    if (!iso) return "";
    try {
        const d = new Date(iso);
        const diffH = Math.floor((Date.now() - d.getTime()) / 3600000);
        if (diffH < 1) return localizeText(lang, "just now", "\u521a\u521a");
        if (diffH < 24) return `${diffH}${localizeText(lang, "h ago", "\u5c0f\u65f6\u524d")}`;
        const diffD = Math.floor(diffH / 24);
        return diffD < 7 ? `${diffD}${localizeText(lang, "d ago", "\u5929\u524d")}` : projectSearchDateFormatter.format(d);
    } catch { return ""; }
}

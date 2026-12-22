import { intlLocale } from "../../i18n";

const MEMORY_DATE_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

export function formatMemoryDate(value: string, lang: string): string {
    if (!value) return "-";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return value;
    try {
        const locale = intlLocale(lang);
        let formatter = MEMORY_DATE_FORMATTERS.get(locale);
        if (!formatter) {
            formatter = new Intl.DateTimeFormat(locale, {
                year: "numeric",
                month: "numeric",
                day: "numeric",
                hour: "numeric",
                minute: "2-digit",
                second: "2-digit",
            });
            MEMORY_DATE_FORMATTERS.set(locale, formatter);
        }
        return formatter.format(date);
    } catch {
        return value;
    }
}

/**
 * Zero-dependency language tag normalization helpers.
 * Kept separate from langSelect.ts so entry bundles (main.tsx, auxiliary
 * windows, contexts) do not statically pull ~514 KB of Mongolian inline packs.
 */

function isCyrillicMongolian(raw: string): boolean {
    if (raw === 'mn' || raw === 'mn-mn' || raw === 'mn-cyrl' || raw === 'mn-cyrl-mn') return true;
    if (raw.startsWith('mn-mong')) return false;
    return raw.startsWith('mn-cyrl-') || raw.startsWith('mn-mn-');
}

/**
 * Normalize a language tag to one of: 'en' | 'zh-Hans' | 'zh-Hant' | 'mn'.
 * Anything that is not Simplified Chinese, Traditional Chinese, or Cyrillic
 * Mongolian — including empty and unknown tags — is English.
 */
export function normalizeLang(lang: string | undefined | null): string {
    const raw = (lang || '').trim().toLowerCase().replace(/_/g, '-');
    if (raw === 'zh-hant' || raw === 'zh-tw' || raw === 'zh-hk' || raw === 'zh-mo' || raw.startsWith('zh-hant-') || raw.startsWith('zh-tw-') || raw.startsWith('zh-hk-') || raw.startsWith('zh-mo-')) {
        return 'zh-Hant';
    }
    if (raw === 'zh' || raw === 'zh-cn' || raw === 'zh-hans' || raw === 'zh-sg' || raw.startsWith('zh-hans-') || raw.startsWith('zh-cn-') || raw.startsWith('zh-sg-') || raw === 'chinese' || raw === 'cn') {
        return 'zh-Hans';
    }
    if (isCyrillicMongolian(raw)) return 'mn';
    return 'en';
}

/** True when the tag resolves to Simplified or Traditional Chinese. */
export function isChineseLang(lang: string | undefined | null): boolean {
    const normalized = normalizeLang(lang);
    return normalized === 'zh-Hans' || normalized === 'zh-Hant';
}

/** True when the tag resolves to Traditional Chinese. */
export function isTraditionalLang(lang: string | undefined | null): boolean {
    return normalizeLang(lang) === 'zh-Hant';
}

/** BCP-47 tag for documentElement.lang. */
export function htmlLang(lang: string | undefined | null): string {
    switch (normalizeLang(lang)) {
        case 'zh-Hans': return 'zh-CN';
        case 'zh-Hant': return 'zh-TW';
        case 'mn': return 'mn';
        default: return 'en';
    }
}

/** Locale for Intl date and number formatting. */
export function intlLocale(lang: string | undefined | null): string {
    switch (normalizeLang(lang)) {
        case 'zh-Hans': return 'zh-CN';
        case 'zh-Hant': return 'zh-TW';
        case 'mn': return 'mn-MN';
        default: return 'en-US';
    }
}

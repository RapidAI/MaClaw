import { normalizeLang } from "../../i18n/langSelect";

/**
 * Display labels for built-in LLM provider names.
 * The stored name stays the canonical identifier (OAuth, logos, saves).
 * Mongolian UI must not show the Chinese portion of those presets, and the
 * English UI must not show untranslated Chinese names ("MaClaw官方") — a
 * mixed-script label is the surest sign of translated software.
 */
const EN_PRESET_PROVIDER_NAMES: Record<string, string> = {
    "MaClaw官方": "MaClaw Official",
    "MaClaw 官方": "MaClaw Official",
    "MaClaw模型服务": "MaClaw LLM",
    "智谱编程": "Zhipu Coding",
    "智谱 GLM (Coding)": "Zhipu GLM Coding",
    "智谱龙虾": "Zhipu Lobster",
    "火山引擎 Agent Plan": "Volcengine Agent Plan",
    "火山引擎TokenPlan": "Volcengine TokenPlan",
    "火山引擎TokenPlan (Anthropic)": "Volcengine TokenPlan (Anthropic)",
    "火山引擎TokenPlan Anthropic": "Volcengine TokenPlan (Anthropic)",
    "腾讯TokenPlan": "Tencent TokenPlan",
    "腾讯云": "Tencent Cloud",
    "讯飞星辰": "iFlytek Xingchen",
    "星辰大模型": "TeleAI",
    "Kimi (月之暗面)": "Kimi (Moonshot)",
    "Doubao (豆包)": "Doubao",
    "阿里云 (百炼)": "Alibaba Cloud (Bailian)",
    "阿里云": "Alibaba Cloud",
    "百度千帆": "Baidu Qianfan",
    "智谱": "Zhipu",
    "GLM(智谱)": "GLM (Zhipu)",
    "GLM (智谱)": "GLM (Zhipu)",
    "WorkBuddy 国内版": "WorkBuddy CN",
    "WorkBuddy 国际版": "WorkBuddy Global",
    "Qoder 国内版": "Qoder CN",
    "Qoder 国际版": "Qoder Global",
    "Trae 国内版": "Trae CN",
    "Trae 国际版": "Trae Global",
    "MiniMax Code 国际版": "MiniMax Code Global",
};

const MN_PRESET_PROVIDER_NAMES: Record<string, string> = {
    "MaClaw官方": "MaClaw",
    "MaClaw 官方": "MaClaw",
    "MaClaw模型服务": "MaClaw LLM",
    "智谱编程": "Zhipu",
    "智谱 GLM (Coding)": "Zhipu",
    "Zhipu GLM Coding": "Zhipu",
    // Distinct from the LobsterAI preset.
    "智谱龙虾": "Zhipu Lobster",
    "火山引擎 Agent Plan": "Volc Agent",
    "火山引擎TokenPlan": "Volc TokenPlan",
    "火山引擎TokenPlan (Anthropic)": "Volc TokenPlan Ant",
    "火山引擎TokenPlan Anthropic": "Volc TokenPlan Ant",
    "腾讯TokenPlan": "TokenPlan",
    "腾讯云": "Tencent",
    "讯飞星辰": "iFlytek",
    // China Telecom TeleAI. Distinct from iFlytek (讯飞星辰).
    "星辰大模型": "TeleAI",
    // Distinct from the Kimi and Kimi Code presets.
    "Kimi (月之暗面)": "Moonshot",
    "Doubao (豆包)": "Doubao",
    "阿里云 (百炼)": "Bailian",
    "阿里云": "Aliyun",
    "百度千帆": "Qianfan",
    "智谱": "Zhipu",
    "GLM(智谱)": "Zhipu",
    "GLM (智谱)": "Zhipu",
    "WorkBuddy 国内版": "WorkBuddy CN",
    "WorkBuddy 国际版": "WorkBuddy Global",
    "Qoder 国内版": "Qoder CN",
    "Qoder 国际版": "Qoder Global",
    "Trae 国内版": "Trae CN",
    "Trae 国际版": "Trae Global",
    "MiniMax Code 国际版": "MiniMax Global",
};

export function presetProviderDisplayName(lang: string | undefined | null, name: string | undefined | null): string {
    const raw = String(name || "").trim();
    if (!raw) return "";
    switch (normalizeLang(lang)) {
        case "mn": return MN_PRESET_PROVIDER_NAMES[raw] ?? raw;
        // zh-Hans / zh-Hant keep the stored name verbatim.
        case "en": return EN_PRESET_PROVIDER_NAMES[raw] ?? raw;
        default: return raw;
    }
}

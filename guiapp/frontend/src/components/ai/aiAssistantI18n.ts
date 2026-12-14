// Re-export from unified i18n module for backward compatibility.
// New code should import from '../../i18n' directly.
export { localizeText } from '../../i18n';
import { localizeText, normalizeLang } from '../../i18n';
import { mnApproxAfter, mnDurationUnit } from '../../utils/hubServiceI18n';
// The denial sentences live in their own module: this file has a hard line
// budget and the wording is data, not logic.
import { HUB_SERVICE_DENIAL_MESSAGES } from './hubServiceDenialMessages';

/** English label for the new-task page. It is not a task. */
export const LOCAL_ASSISTANT_TITLE_EN = "New task";
/** Chinese (Hans/Hant) label for the new-task page. It is not a task. */
export const LOCAL_ASSISTANT_TITLE_ZH = "新建任务";

/**
 * Localized title for the main AI assistant surface (local tab + panel chrome).
 * Uses normalizeLang so en-US / zh-CN / zh-TW resolve correctly.
 */
export function localAssistantTabTitle(lang?: string | null): string {
    return localizeText(lang, LOCAL_ASSISTANT_TITLE_EN, LOCAL_ASSISTANT_TITLE_ZH, LOCAL_ASSISTANT_TITLE_ZH);
}

/** Name above an assistant reply. The new-task page title is a different surface. */
export function assistantSpeakerLabel(lang?: string | null): string {
    return localizeText(lang, "AI assistant", "AI 助手", "AI 助手");
}

/**
 * Localize backend errors shown in the assistant conversation.
 *
 * The Hub/LLM service returns these messages in English, even when the UI is
 * configured for Chinese. Keep the numeric values from the response while
 * translating the surrounding text so an error bubble follows the rest of
 * the assistant UI language.
 */
export function localizeAIAssistantError(error: unknown, lang?: string | null): string {
    const raw = error instanceof Error
        ? error.message.trim()
        : typeof error === "string"
            ? error.trim()
            : error && typeof error === "object" && typeof (error as { message?: unknown }).message === "string"
                ? String((error as { message: string }).message).trim()
                : String(error ?? "").trim();
    if (!raw) return "";

    // Hub currently emits a few user-facing service denials in Simplified
    // Chinese. They can reach an English UI directly (or wrapped by the LLM
    // failure prefix), so translate the complete actionable message here.
    const hubPeriodLimited = raw.match(/(?:MaClaw\s*官方|Hub\s*服务)周期限流：当前周期额度已用尽，约\s*(.+?)\s*后恢复(?:；请刷新 Hub 服务状态)?。?/);
    if (hubPeriodLimited) {
        if (normalizeLang(lang) === "mn") {
            const duration = mnRetryDuration(hubPeriodLimited[1]);
            return `Hub үйлчилгээний мөчлөг хязгаарлагдсан: одоогийн кредит дууссан, ${mnApproxAfter(duration)} сэргэнэ.`;
        }
        const retry = localizeHubRetry(hubPeriodLimited[1], lang);
        return localizeText(
            lang,
            `Hub service quota is period-limited: current-period credits are exhausted; service resumes in about ${retry}.`,
            `Hub 服务周期限流：当前周期额度已用尽，约 ${hubPeriodLimited[1]} 后恢复。`,
            `Hub 服務週期限流：目前週期額度已用盡，約 ${localizeHubRetry(hubPeriodLimited[1], "zh-Hant")} 後恢復。`,
        );
    }
    for (const [needle, en, zhHans, zhHant] of HUB_SERVICE_DENIAL_MESSAGES) {
        if (raw.includes(needle)) return localizeText(lang, en, zhHans, zhHant);
    }

    // Normalize both backend wording variants so switching the UI language
    // also works for errors that were already localized by the service.
    const chineseInsufficientCredits = raw.match(
        /(?:额度不足|額度不足)[：:，,]?\s*(?:需要|需)\s*([\d.,]+)\s*(?:credits?|额度|額度)?[，,]\s*(?:当前可用|目前可用)\s*([\d.,]+)\s*(?:credits?|额度|額度)?(?:\s*[，,]\s*其中\s*([\d.,]+)\s*(?:credits?\s*)?(?:被在途请求冻结|被在途請求凍結))?/i,
    );
    if (chineseInsufficientCredits) {
        const need = chineseInsufficientCredits[1];
        const available = chineseInsufficientCredits[2];
        const held = chineseInsufficientCredits[3] ?? '';
        const heldEn = held ? ` (${held} held by in-flight requests)` : '';
        const heldZh = held ? `，其中 ${held} Credits 被在途请求冻结` : '';
        const heldZhHant = held ? `，其中 ${held} Credits 被在途請求凍結` : '';
        if (normalizeLang(lang) === "mn") return mnCreditFailure(need, available, held);
        return localizeText(
            lang,
            `LLM call failed: insufficient credits for this request: need ${need} credits, available ${available}${heldEn}`,
            `LLM 调用失败：本次请求额度不足，需要 ${need} Credits，当前可用 ${available} Credits${heldZh}。`,
            `LLM 調用失敗：本次請求額度不足，需要 ${need} Credits，目前可用 ${available} Credits${heldZhHant}。`,
        );
    }

    const insufficientCredits = raw.match(
        /^(?:Error:\s*)?(?:LLM\s+(?:call\s+failed|调用失败|調用失敗))\s*[:：]\s*insufficient\s+credits?(?:\s+for\s+this\s+request)?\s*:\s*need\s+([\d.,]+)\s+credits?\s*,\s*available\s+([\d.,]+)(?:\s+credits?)?(?:\s*\(\s*([\d.,]+)\s+held\s+by\s+in-flight\s+requests\s*\))?\s*[.!]?$/i,
    );
    if (insufficientCredits) {
        const [, need, available, held] = insufficientCredits;
        const heldEn = held ? ` (${held} held by in-flight requests)` : '';
        const heldZh = held ? `，其中 ${held} Credits 被在途请求冻结` : '';
        const heldZhHant = held ? `，其中 ${held} Credits 被在途請求凍結` : '';
        if (normalizeLang(lang) === "mn") return mnCreditFailure(need, available, held);
        return localizeText(
            lang,
            `LLM call failed: insufficient credits for this request: need ${need} credits, available ${available}${heldEn}`,
            `LLM 调用失败：本次请求额度不足，需要 ${need} Credits，当前可用 ${available} Credits${heldZh}。`,
            `LLM 調用失敗：本次請求額度不足，需要 ${need} Credits，目前可用 ${available} Credits${heldZhHant}。`,
        );
    }

    const exhausted = raw.match(
        /^(?:Error:\s*)?(?:LLM\s+(?:call\s+failed|调用失败|調用失敗))\s*[:：]\s*(current\s+period\s+credit\s+limit\s+is\s+exhausted|(?:selected\s+model\s+)?grant\s+credits?\s+are\s+exhausted)\s*$/i,
    );
    if (exhausted) {
        const isPeriodLimit = exhausted[1].toLowerCase().startsWith("current period");
        if (normalizeLang(lang) === "mn") {
            return isPeriodLimit
                ? "LLM дуудлага амжилтгүй: одоогийн мөчлөгийн кредит дууссан."
                : "LLM дуудлага амжилтгүй: олголтын кредит дууссан.";
        }
        return localizeText(
            lang,
            raw.replace(/^Error:\s*/i, ""),
            isPeriodLimit
                ? "LLM 调用失败：当前周期额度已用尽。"
                : "LLM 调用失败：当前授权额度已用尽。",
            isPeriodLimit
                ? "LLM 調用失敗：目前週期額度已用盡。"
                : "LLM 調用失敗：目前授權額度已用盡。",
        );
    }

    // The service may omit the detailed need/available amounts for some
    // providers. Localize that shorter form as well.
    const insufficient = raw.match(
        /^(?:Error:\s*)?(?:LLM\s+(?:call\s+failed|调用失败|調用失敗))\s*[:：]\s*insufficient\s+credits?\s*$/i,
    );
    if (insufficient) {
        if (normalizeLang(lang) === "mn") return "LLM дуудлага амжилтгүй: кредит хүрэлцэхгүй.";
        return localizeText(
            lang,
            raw.replace(/^Error:\s*/i, ""),
            "LLM 调用失败：额度不足。",
            "LLM 調用失敗：額度不足。",
        );
    }

    // Keep the leading failure label in the selected language for other LLM
    // failures too (timeouts, HTTP failures, provider errors, and so on).
    // Details are retained verbatim unless they have a stable translation.
    const generic = raw.match(/^(?:Error:\s*)?LLM\s+(?:call\s+failed|调用失败|調用失敗)\s*[:：]\s*(.+)$/i);
    if (generic) {
        const detail = generic[1].trim();
        const normalizedDetail = detail.toLowerCase();
        let enDetail = detail;
        let zhHansDetail = detail;
        let zhHantDetail = detail;
        if (normalizedDetail.includes("timeout") || normalizedDetail.includes("timed out") || normalizedDetail.includes("deadline exceeded")) {
            zhHansDetail = "请求超时";
            zhHantDetail = "請求逾時";
        } else if (normalizedDetail.includes("service unavailable")) {
            zhHansDetail = detail.replace(/service unavailable/gi, "服务暂不可用");
            zhHantDetail = detail.replace(/service unavailable/gi, "服務暫不可用");
        } else if (normalizedDetail.includes("rate exceeded") || normalizedDetail.includes("rate limit")) {
            zhHansDetail = detail.replace(/(?:user request )?rate (?:exceeded|limit)/gi, "请求频率超限，请稍后重试");
            zhHantDetail = detail.replace(/(?:user request )?rate (?:exceeded|limit)/gi, "請求頻率超限，請稍後重試");
        } else if (normalizedDetail.includes("no active model service entitlement")) {
            zhHansDetail = detail.replace(/no active model service entitlement/gi, "当前没有可用的模型服务授权");
            zhHantDetail = detail.replace(/no active model service entitlement/gi, "目前沒有可用的模型服務授權");
        } else if (normalizedDetail.includes("current period credit limit is exhausted")) {
            zhHansDetail = detail.replace(/current period credit limit is exhausted/gi, "当前周期额度已用尽");
            zhHantDetail = detail.replace(/current period credit limit is exhausted/gi, "目前週期額度已用盡");
        } else if (normalizedDetail.includes("selected model grant credits are exhausted")) {
            zhHansDetail = detail.replace(/selected model grant credits are exhausted/gi, "当前授权额度已用尽");
            zhHantDetail = detail.replace(/selected model grant credits are exhausted/gi, "目前授權額度已用盡");
        } else if (detail.includes("当前周期额度已用尽") || detail.includes("目前週期額度已用盡")) {
            enDetail = "the current period credit limit is exhausted";
            zhHansDetail = "当前周期额度已用尽";
            zhHantDetail = "目前週期額度已用盡";
        } else if (detail.includes("额度已用尽") || detail.includes("額度已用盡")) {
            enDetail = "credits are exhausted";
            zhHansDetail = "额度已用尽";
            zhHantDetail = "額度已用盡";
        } else if (detail.includes("额度不足") || detail.includes("額度不足")) {
            enDetail = "insufficient credits";
            zhHansDetail = "额度不足";
            zhHantDetail = "額度不足";
        }
        if (normalizeLang(lang) === "mn") return `LLM дуудлага амжилтгүй: ${mnGenericDetail(enDetail)}`;
        return localizeText(lang, `LLM call failed: ${enDetail}`, `LLM 调用失败：${zhHansDetail}`, `LLM 調用失敗：${zhHantDetail}`);
    }

    return raw;
}

// Implementation moved to ./aiAssistantErrorDescription to keep this module
// under its file-size budget; re-exported so existing imports keep working.
export { describeAIAssistantError, type AIAssistantErrorDescription } from "./aiAssistantErrorDescription";

function mnCreditFailure(need: string, available: string, held?: string): string {
    const heldMn = held ? ` (${held} кредит замд байгаа хүсэлтэд түгжигдсэн)` : "";
    return `LLM дуудлага амжилтгүй: ${need} кредит хэрэгтэй, боломжтой ${available}${heldMn}.`;
}

function mnGenericDetail(detail: string): string {
    const normalized = detail.toLowerCase();
    if (normalized.includes("timeout") || normalized.includes("timed out") || normalized.includes("deadline exceeded")) return "хүсэлтийн хугацаа дууссан";
    if (normalized.includes("service unavailable")) return detail.replace(/service unavailable/gi, "үйлчилгээ түр боломжгүй");
    if (normalized.includes("rate exceeded") || normalized.includes("rate limit")) return "хүсэлтийн давтамж хэтэрсэн, дараа дахин оролдоно уу";
    if (normalized.includes("no active model service entitlement")) return "одоо ашиглах боломжтой загварын зөвшөөрөл алга";
    if (normalized.includes("current period credit limit is exhausted") || normalized.includes("the current period credit limit is exhausted")) return "одоогийн мөчлөгийн кредит дууссан";
    if (normalized.includes("grant credits are exhausted") || normalized === "credits are exhausted") return "олголтын кредит дууссан";
    if (normalized.includes("insufficient credits")) return "кредит хүрэлцэхгүй";
    return detail;
}

function mnRetryDuration(raw: string): string {
    const parts: string[] = [];
    const hours = raw.match(/(\d+(?:\.\d+)?)\s*(?:小时|小時|hours?)/i);
    const minutes = raw.match(/(\d+(?:\.\d+)?)\s*(?:分钟|分鐘|minutes?)/i);
    const seconds = raw.match(/(\d+(?:\.\d+)?)\s*(?:秒|seconds?)/i);
    if (hours) parts.push(mnDurationUnit(Number(hours[1]), "hour"));
    if (minutes) parts.push(mnDurationUnit(Number(minutes[1]), "minute"));
    if (seconds) parts.push(mnDurationUnit(Number(seconds[1]), "second"));
    return parts.length > 0 ? parts.join(" ") : raw;
}

function localizeHubRetry(value: string, lang?: string | null): string {
    const raw = String(value || "").trim();
    const english = raw
        .replace(/(\d+(?:\.\d+)?)\s*小时/g, (_, count: string) => `${count} ${count === "1" ? "hour" : "hours"}`)
        .replace(/(\d+(?:\.\d+)?)\s*分钟/g, (_, count: string) => `${count} ${count === "1" ? "minute" : "minutes"}`)
        .replace(/(\d+(?:\.\d+)?)\s*秒/g, (_, count: string) => `${count} ${count === "1" ? "second" : "seconds"}`);
    const zhHant = raw.replace(/小时/g, "小時").replace(/分钟/g, "分鐘").replace(/约/g, "約");
    return localizeText(lang, english, raw, zhHant);
}

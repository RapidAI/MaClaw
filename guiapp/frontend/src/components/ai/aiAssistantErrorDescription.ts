import { localizeText, normalizeLang } from "../../i18n";

/** Structured breakdown of a localized assistant error for alert-style rendering. */
export interface AIAssistantErrorDescription {
    /** Short headline shown in bold (e.g. "额度不足"). */
    title: string;
    /** Supporting detail (numbers, HTTP status, provider message). */
    detail?: string;
    /** Optional actionable hint (e.g. "请稍后重试"). */
    hint?: string;
}

/**
 * Break a localized assistant error (see localizeAIAssistantError) into a
 * title/detail/hint triple so the UI can render a compact alert instead of a
 * long raw sentence. Unknown errors keep their full text as the title.
 */
export function describeAIAssistantError(localized: string, lang?: string | null): AIAssistantErrorDescription {
    const raw = String(localized || "").trim();
    if (!raw) return { title: "" };

    const creditHint = () => localizeText(
        lang,
        "Redeem more credits or switch providers, then try again.",
        "请兑换额度或切换模型提供方后重试。",
        "請兌換額度或切換模型提供方後重試。",
    );
    const retryHint = () => localizeText(lang, "Please try again later.", "请稍后重试。", "請稍後重試。");

    const creditNumbers = raw.match(
        /^(?:LLM call failed|LLM 调用失败|LLM 調用失敗)[:：]\s*(?:insufficient credits for this request:\s*need\s*([\d.,]+)\s*credits?\s*,\s*available\s*([\d.,]+)(?:\s*credits?)?(?:\s*\(\s*([\d.,]+)\s+held\s+by\s+in-flight\s+requests\s*\))?|(?:本次请求额度不足，需要|本次請求額度不足，需要)\s*([\d.,]+)\s*Credits?[，,]\s*(?:当前可用|目前可用)\s*([\d.,]+)\s*Credits?(?:\s*[，,]\s*其中\s*([\d.,]+)\s*Credits?\s*(?:被在途请求冻结|被在途請求凍結))?)[.。]?$/i,
    );
    // Khalkha amounts end on the number, so "." is the sentence stop and must
    // not be swallowed by the digit class.
    const creditNumbersMn = creditNumbers ? null : raw.match(
        /^LLM дуудлага амжилтгүй[:：]\s*(\d+(?:[.,]\d+)*)\s*кредит хэрэгтэй,\s*боломжтой\s*(\d+(?:[.,]\d+)*)(?:\s*\(\s*(\d+(?:[.,]\d+)*)\s*кредит замд байгаа хүсэлтэд түгжигдсэн\s*\))?\s*[.。]?$/i,
    );
    if (creditNumbers || creditNumbersMn) {
        const need = creditNumbers?.[1] ?? creditNumbers?.[4] ?? creditNumbersMn?.[1];
        const available = creditNumbers?.[2] ?? creditNumbers?.[5] ?? creditNumbersMn?.[2];
        const held = creditNumbers?.[3] ?? creditNumbers?.[6] ?? creditNumbersMn?.[3] ?? '';
        const heldEn = held ? ` (${held} held by in-flight requests)` : '';
        const heldZh = held ? `，其中 ${held} 被在途请求冻结` : '';
        const availableNow = Number(String(available).replace(/,/g, ""));
        const heldNow = Number(String(held).replace(/,/g, ""));
        // Nothing is free because in-flight requests froze the card. Ask for a
        // retry. Telling the user to redeem would spend a new card on a hold
        // that is about to release.
        const waitingOnHold = held !== "" && Number.isFinite(availableNow) && availableNow <= 0 && Number.isFinite(heldNow) && heldNow > 0;
        const needNow = Number(String(need).replace(/,/g, ""));
        // Eligibility reports the hold itself as the request cost, because no
        // quote exists yet. When that number matches the frozen balance, say
        // the card is occupied instead of inventing a price.
        const holdIsTheQuotedNeed = waitingOnHold && Number.isFinite(needNow) && Math.abs(needNow - heldNow) < 0.0005;
        // Interpolated English is not a catalog key. Mongolian has to be built
        // here; localizeText would otherwise return that English sentence.
        const detail = normalizeLang(lang) === "mn"
            ? (holdIsTheQuotedNeed
                ? `${held} кредит замд байгаа хүсэлтэд түгжигдсэн, одоо чөлөөтэй кредит алга.`
                : `Энэ хүсэлтэд ${need} кредит хэрэгтэй, боломжтой ${available} кредит${held ? ` (${held} кредит замд байгаа хүсэлтэд түгжигдсэн)` : ""}.`)
            : holdIsTheQuotedNeed
            ? localizeText(
                lang,
                `${held} credits are held by in-flight requests; none are free right now.`,
                `其中 ${held} Credits 被在途请求冻结，当前没有可用额度。`,
                `其中 ${held} Credits 被在途請求凍結，目前沒有可用額度。`,
            )
            : localizeText(
                lang,
                `This request needs ${need} credits, but only ${available} are available${heldEn}.`,
                `本次请求需要 ${need} Credits，当前可用 ${available} Credits${heldZh}。`,
                `本次請求需要 ${need} Credits，目前可用 ${available} Credits${held ? `，其中 ${held} 被在途請求凍結` : ''}。`,
            );
        return {
            title: localizeText(lang, "Insufficient credits", "额度不足", "額度不足"),
            detail,
            hint: waitingOnHold ? retryHint() : creditHint(),
        };
    }

    // A Hub service denial can carry a subject ("Hub 服务周期限流：…"), so the
    // short exhausted phrase may arrive behind one.
    const exhausted = raw.match(
        /^(?:LLM call failed|LLM 调用失败|LLM 調用失敗|LLM дуудлага амжилтгүй)[:：]\s*(?:(?:Hub\s*(?:服务|service)|MaClaw)[^：:]*[:：]\s*)?(current period credit limit is exhausted|selected model grant credits are exhausted|insufficient credits|当前周期额度已用尽。?|当前授权额度已用尽。?|目前週期額度已用盡。?|目前授權額度已用盡。?|额度不足。?|額度不足。?|одоогийн мөчлөгийн кредит дууссан[.。]?|олголтын кредит дууссан[.。]?|кредит хүрэлцэхгүй[.。]?)$/i,
    );
    if (exhausted) {
        const phrase = exhausted[1].replace(/[.。]$/, "");
        const period = /period|周期|週期|мөчлөг/i.test(phrase);
        const grant = /grant|授权|授權|олголт/i.test(phrase);
        return {
            title: localizeText(
                lang,
                period ? "Current-period credits are exhausted" : grant ? "Grant credits are exhausted" : "Insufficient credits",
                period ? "当前周期额度已用尽" : grant ? "当前授权额度已用尽" : "额度不足",
                period ? "目前週期額度已用盡" : grant ? "目前授權額度已用盡" : "額度不足",
            ),
            hint: creditHint(),
        };
    }

    // Hub service denials already read as "headline：actionable advice".
    // Split them so the advice doesn't render as one heavy bold sentence.
    // The subject is the Hub service itself; a legacy brand-named subject is
    // still accepted so an older server's text keeps the same shape.
    const hubServiceSplit = raw.match(/^(Hub\s*(?:服务|service|үйлчилгээ)[^\s:：]*(?:\s+[^\s:：]+){0,5}|MaClaw[^\s:：]*(?:\s+[^\s:：]+){0,5})\s*[:：]\s*(.+)$/);
    if (hubServiceSplit) {
        return { title: hubServiceSplit[1].trim(), detail: hubServiceSplit[2].trim() };
    }

    const llmSplit = raw.match(/^(LLM call failed|LLM 调用失败|LLM 調用失敗|LLM дуудлага амжилтгүй)[:：]\s*(.+)$/i);
    if (llmSplit) {
        const detail = llmSplit[2].trim();
        const bareTimeout = /^(timeout|timed out|请求超时|請求逾時|хүсэлтийн хугацаа дууссан)[.。]?$/i.test(detail);
        const isTimeout = bareTimeout || /timeout|timed out|deadline exceeded|请求超时|請求逾時|хүсэлтийн хугацаа дууссан/i.test(detail);
        return {
            title: isTimeout
                ? localizeText(lang, "Request timed out", "请求超时", "請求逾時")
                : llmSplit[1],
            detail: isTimeout && bareTimeout ? undefined : detail,
            hint: isTimeout ? retryHint() : undefined,
        };
    }

    return { title: raw };
}

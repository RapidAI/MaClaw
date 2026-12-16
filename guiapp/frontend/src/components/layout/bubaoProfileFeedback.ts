// 回流：用户接下 / 跳过了哪一类建议（§10.4）。
//
// 画像那边只写证据不写结论：一条跳过只是置信度 +0.1，不进雷区（D15）。
// 这里只负责把「哪一类建议」报上去 —— 落成一句什么话由后端说了算，
// 前端不自己编画像词汇：两边各写一份，迟早对不上。

import { RecordProfileFeedback } from "../../../wailsjs/go/main/App";
import type { BubaoProfileBriefing, BubaoProfileSuggestion } from "./bubaoProfile";

/** 建议的类别键：后端那五类。 */
export const PROFILE_SUGGESTION_CLASSES: readonly string[] = [
    "schedule",
    "finish",
    "closeout",
    "visible-result",
    "recent-visible",
    "content-piece",
    "news-brief",
];

/** 回流的两种信号：接下了 / 跳过了。 */
export type ProfileSuggestionSignal = "suggestion_accepted" | "suggestion_skipped";

/** 一条建议属于哪一类。认不出来就是空 —— 空类不值得回报。 */
export function profileSuggestionClass(suggestion?: BubaoProfileSuggestion | null): string {
    const value = (suggestion?.class || "").trim();
    return PROFILE_SUGGESTION_CLASSES.includes(value) ? value : "";
}

/**
 * 整张卡上那一类。
 *
 * 卡上只出赢的那一类（守门只留一类），所以取第一条认得出的建议。
 */
export function profileBriefingClass(briefing?: BubaoProfileBriefing | null): string {
    for (const suggestion of briefing?.suggestions || []) {
        const value = profileSuggestionClass(suggestion);
        if (value) return value;
    }
    return "";
}

/**
 * 报一条回流。
 *
 * 回流失败不许挡住用户：他要接建议、要跳过，都跟画像没关系。
 * 报成了没报成都不影响这一轮 —— 下一轮再报。
 */
export async function reportProfileSuggestionFeedback(
    signal: ProfileSuggestionSignal,
    suggestionClass: string,
): Promise<boolean> {
    const value = (suggestionClass || "").trim();
    if (!value) return false;
    try {
        await RecordProfileFeedback({ signal, class: value });
        return true;
    } catch {
        return false;
    }
}

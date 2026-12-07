// 布宝派给 MBot 的轮次结果。
//
// MBot 的轮次不由本机 agent loop 跑，所以 bubao_watch 的 MCP 视图盯不到它。
// 这里接住两条结果通道：
//   - ai-assistant-response：本进程正在等的那一轮；
//   - desktop-bot-report：进程重启/窗口不在时由 Hub 补发的交付。
//
// 去重键是 bot + run + reason：同一条结果走两条通道也只算一次。模块级状态
// 与 bubaoSteward 的任务板同一个模式，工作台盖子关掉也不丢。

import { localizeText } from "../../i18n";

export type BubaoMbotReportReason = "completed" | "failed" | "attention" | "cancelled";

export interface BubaoMbotReport {
    requestId: string;
    botId: string;
    runId: string;
    reason: BubaoMbotReportReason;
    text: string;
    at: number;
}

const reports: BubaoMbotReport[] = [];
const seen: string[] = [];
const seenSet = new Set<string>();
const SEEN_CAP = 200;

function pickString(source: Record<string, unknown>, ...keys: string[]): string {
    for (const key of keys) {
        const value = source[key];
        if (typeof value === "string" && value.trim()) return value.trim();
    }
    return "";
}

function reportReason(error: string, attention: string, outcome: string): BubaoMbotReportReason {
    const normalized = outcome.trim().toLowerCase();
    if (normalized === "cancelled" || normalized === "canceled") return "cancelled";
    if (normalized === "failed") return "failed";
    if (error) return "failed";
    if (attention) return "attention";
    return "completed";
}

function decodePayload(payload: unknown): Record<string, unknown> | null {
    if (typeof payload === "string") {
        try {
            const parsed = JSON.parse(payload);
            return parsed && typeof parsed === "object" ? parsed as Record<string, unknown> : null;
        } catch {
            return null;
        }
    }
    if (payload && typeof payload === "object") return payload as Record<string, unknown>;
    return null;
}

/** ai-assistant-response: the run this process is waiting on. */
export function parseBubaoMbotResponse(payload: unknown): BubaoMbotReport | null {
    const source = decodePayload(payload);
    if (!source) return null;
    if (source.deferred === true || source.Deferred === true) return null;
    const requestId = pickString(source, "request_id", "RequestID");
    if (!requestId) return null;
    const botId = pickString(source, "bot_id", "BotID");
    const runId = pickString(source, "run_id", "RunID");
    const error = pickString(source, "error", "Error");
    const attention = pickString(source, "attention_reason", "desktop_attention_reason", "ask_user_question");
    // send_to_user is the only sentence the desktop page shows. Text is
    // assistant prose kept for the run; surfacing it here would leak tool
    // chatter into the steward's report.
    const text = pickString(source, "send_to_user");
    const reason = reportReason(error, attention, pickString(source, "task_outcome"));
    // A terminal run may carry no prose at all (the bot just acted). The
    // matching request id is enough: the board row must settle.
    const detail = reason === "failed" && error ? error : reason === "attention" ? (attention || text) : (text || error || attention);
    return {
        requestId,
        botId,
        runId,
        reason,
        text: detail,
        at: Date.now(),
    };
}

/** desktop-bot-report: an out-of-band delivery for a run this window missed. */
export function parseBubaoMbotDelivery(payload: unknown): BubaoMbotReport | null {
    const source = decodePayload(payload);
    if (!source) return null;
    const requestId = pickString(source, "client_message_id");
    if (!requestId) return null;
    const botId = pickString(source, "bot_id");
    const runId = pickString(source, "run_id");
    const error = pickString(source, "error");
    const attention = pickString(source, "attention_reason", "ask_user_question");
    const text = pickString(source, "send_to_user", "text");
    const reason = reportReason(error, attention, pickString(source, "task_outcome", "status"));
    // A terminal run may carry no prose at all (the bot just acted). The
    // matching request id is enough: the board row must settle.
    const detail = reason === "failed" && error ? error : reason === "attention" ? (attention || text) : (text || error || attention);
    return {
        requestId,
        botId,
        runId,
        reason,
        text: detail,
        at: Date.now(),
    };
}

function reportKey(report: BubaoMbotReport): string {
    // The request id is the stable turn key on both channels. A run id is
    // only known after admission and may be missing on one of them, so using
    // it first would let the same result count twice.
    return [
        report.botId || "",
        report.requestId || report.runId,
        report.reason,
    ].join("|");
}

/** Records one report and answers whether it is new. A repeated delivery of
 * the same run/reason is not news. */
export function acceptBubaoMbotReport(report: BubaoMbotReport): boolean {
    const key = reportKey(report);
    if (seenSet.has(key)) return false;
    seenSet.add(key);
    seen.push(key);
    if (seen.length > SEEN_CAP) {
        const dropped = seen.shift();
        if (dropped) seenSet.delete(dropped);
    }
    reports.push(report);
    if (reports.length > SEEN_CAP) reports.shift();
    return true;
}

export function bubaoMbotReportStatus(report: BubaoMbotReport): string {
    if (report.reason === "completed") return "已完成";
    if (report.reason === "cancelled") return "已取消";
    return "需要处理";
}

export function bubaoMbotReportNeedsToast(report: BubaoMbotReport): boolean {
    return report.reason === "failed" || report.reason === "attention";
}

function clipText(text: string, max: number): string {
    const runes = Array.from((text || "").trim());
    if (runes.length <= max) return runes.join("");
    return `${runes.slice(0, max).join("")}…`;
}

export function bubaoMbotReportSentence(
    report: BubaoMbotReport,
    botName: string,
    lang?: string,
): string {
    const name = (botName || "").trim() || "MBot";
    const detail = clipText(report.text || "", 600);
    if (report.reason === "completed") {
        if (detail) {
            return localizeText(
                lang,
                `MBot "${name}" finished: ${detail}`,
                `MBot「${name}」这一轮做完了：${detail}`,
                `MBot「${name}」這一輪做完了：${detail}`,
            );
        }
        return localizeText(
            lang,
            `MBot "${name}" finished this round.`,
            `MBot「${name}」这一轮做完了。`,
            `MBot「${name}」這一輪做完了。`,
        );
    }
    if (report.reason === "cancelled") {
        return localizeText(
            lang,
            `MBot "${name}" stopped this round.`,
            `MBot「${name}」这一轮停下了。`,
            `MBot「${name}」這一輪停下了。`,
        );
    }
    if (report.reason === "attention") {
        if (detail) {
            return localizeText(
                lang,
                `MBot "${name}" needs you on its desktop: ${detail}`,
                `MBot「${name}」需要你在它的桌面上接手：${detail}`,
                `MBot「${name}」需要你在它的桌面上接手：${detail}`,
            );
        }
        return localizeText(
            lang,
            `MBot "${name}" needs you on its desktop.`,
            `MBot「${name}」需要你在它的桌面上接手。`,
            `MBot「${name}」需要你在它的桌面上接手。`,
        );
    }
    if (detail) {
        return localizeText(
            lang,
            `MBot "${name}" could not finish this round: ${detail}`,
            `MBot「${name}」这一轮没做成：${detail}`,
            `MBot「${name}」這一輪沒做成：${detail}`,
        );
    }
    return localizeText(
        lang,
        `MBot "${name}" could not finish this round.`,
        `MBot「${name}」这一轮没做成。`,
        `MBot「${name}」這一輪沒做成。`,
    );
}

export function resetBubaoMbotReportsForTests(): void {
    reports.length = 0;
    seen.length = 0;
    seenSet.clear();
}

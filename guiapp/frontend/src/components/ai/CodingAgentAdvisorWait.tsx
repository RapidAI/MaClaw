import React from "react";
import { localizeText } from "../../i18n";
import { startVisibleInterval } from "../../utils/visibleInterval";
import { CodingAgentProcessIcon } from "./CodingAgentProcessIcon";
import type { CodingProcessRoundAdvisorWait } from "./codingProcessRounds";

/**
 * The longest the review slot may hold one consultation: the provider's
 * total-time ceiling (900s). A wait row older than that lost its terminal
 * event (a dropped tool_finished); it stops painting itself instead of
 * leaving a running timer on screen forever (§17 S4).
 */
export const CODING_ADVISOR_WAIT_FALLBACK_MS = 900 * 1000;

/** From this mark on the wait row says the advisor needs longer (§15.2). */
export const CODING_ADVISOR_SLOW_MS = 60 * 1000;

/**
 * The instant the wait started: the event timestamp first (replayed events
 * keep their own clock), then the local receive time carried by the row.
 * A future timestamp is not "fixed" here — the elapsed reading clamps it
 * to zero so a skewed local clock never shows a negative wait.
 */
export function codingAdvisorWaitStartMs(
    wait: CodingProcessRoundAdvisorWait,
    fallbackMs: number,
): number {
    const rawTs = (wait.timestamp || "").trim();
    if (rawTs) {
        const parsed = Date.parse(rawTs);
        if (Number.isFinite(parsed)) return parsed;
    }
    if (typeof wait.startedAtMs === "number" && Number.isFinite(wait.startedAtMs) && wait.startedAtMs > 0) {
        return wait.startedAtMs;
    }
    return fallbackMs;
}

/** Elapsed wait in ms; never negative, so a future event ts reads as 0. */
export function codingAdvisorWaitElapsedMs(
    wait: CodingProcessRoundAdvisorWait,
    nowMs: number,
    fallbackMs: number,
): number {
    const start = codingAdvisorWaitStartMs(wait, fallbackMs);
    return Math.max(0, nowMs - start);
}

/** "已等 N 分 M 秒" in the three catalogs; under a minute reads the seconds only. */
export function codingAdvisorWaitElapsedLabel(elapsedMs: number, lang: string): string {
    const totalSeconds = Math.max(0, Math.floor(elapsedMs / 1000));
    const minutes = Math.floor(totalSeconds / 60);
    const seconds = totalSeconds % 60;
    if (minutes <= 0) {
        return localizeText(lang, `Waiting ${seconds}s`, `已等 ${seconds} 秒`, `已等 ${seconds} 秒`);
    }
    return localizeText(
        lang,
        `Waiting ${minutes}m ${seconds}s`,
        `已等 ${minutes} 分 ${seconds} 秒`,
        `已等 ${minutes} 分 ${seconds} 秒`,
    );
}

/**
 * The in-flight advisor consultation: the model being asked, the elapsed
 * wait and — from one minute on — the slower-than-usual hint.
 *
 * Only this leaf owns the 1s tick and its state, so the timer re-renders the
 * row alone and never the panel or the trail that holds it (the timestamp
 * contract: the parent passes a stable wait record). The interval is cleaned
 * up on unmount; the parent drops the row on tool_finished / cancel / next
 * round, and the 900s ceiling covers a terminal event that never arrives.
 */
export const CodingAgentAdvisorWait = React.memo(function CodingAgentAdvisorWait({
    wait,
    lang,
}: {
    wait: CodingProcessRoundAdvisorWait;
    lang: string;
}): React.ReactElement | null {
    const receivedAtRef = React.useRef<number>(Date.now());
    const [nowMs, setNowMs] = React.useState<number>(() => Date.now());
    const start = codingAdvisorWaitStartMs(wait, receivedAtRef.current);
    const startKey = `${start}|${wait.model}`;
    const elapsedMs = Math.max(0, nowMs - start);
    const expired = elapsedMs >= CODING_ADVISOR_WAIT_FALLBACK_MS;
    React.useEffect(() => {
        if (expired) return;
        setNowMs(Date.now());
        return startVisibleInterval(() => setNowMs(Date.now()), 1000);
    }, [startKey, expired]);
    if (expired) return null;
    const model = (wait.model || "").trim();
    const title = localizeText(lang, "Consulting advisor", "正在咨询顾问", "正在諮詢顧問");
    const label = model ? `${title} · ${model}` : title;
    const slow = elapsedMs >= CODING_ADVISOR_SLOW_MS;
    return (
        <div className="caps-process-detail" data-testid="coding-agent-advisor-wait">
            <span className="caps-process-icon" aria-hidden="true">
                <CodingAgentProcessIcon kind="advisor" />
            </span>
            <span className="caps-process-detail-label">{label}</span>
            <span className="caps-process-detail-object" data-testid="coding-agent-advisor-elapsed">
                {codingAdvisorWaitElapsedLabel(elapsedMs, lang)}
            </span>
            {slow ? (
                <span className="caps-process-detail-label" data-testid="coding-agent-advisor-slow-hint">
                    {localizeText(lang, "The advisor is taking longer", "顾问需要更长时间", "顧問需要更長時間")}
                </span>
            ) : null}
            <span className="caps-process-trail">
                <span className="caps-process-live-dot" data-testid="coding-agent-process-live-dot" />
            </span>
        </div>
    );
});

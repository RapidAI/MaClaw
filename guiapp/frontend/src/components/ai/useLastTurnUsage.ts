import { useCallback, useEffect, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { normalizeAssistantSessionKey } from "./aiAssistantPanelSessionUtils";
import { parseWailsEventObject } from "./codingTaskMode";

/**
 * Token and wall-clock figures of a session's latest completed turn.
 *
 * Fed by the terminal `ai-assistant-response` payload: duration is the
 * backend-measured wall clock of the turn (`elapsed_ms`, from accepting the
 * request to settling it) and the token fields are the whole-turn sums the
 * provider reported. Nothing is invented when the host omits a figure.
 */
export type LastTurnUsage = {
    /** Wall-clock duration of the turn in milliseconds; 0 = host reported none. */
    durationMs: number;
    inputTokens: number;
    outputTokens: number;
    totalTokens: number;
    /** Renderer clock (ms) when the completion arrived. */
    completedAt: number;
};

const EMPTY_USAGE_BY_SESSION: Record<string, LastTurnUsage> = {};

/** Clear one session's last-turn figures (history cleared / task reset). */
export function removeLastTurnUsageForSession(
    usageBySession: Record<string, LastTurnUsage>,
    sessionKey: string,
): Record<string, LastTurnUsage> {
    const key = normalizeAssistantSessionKey(sessionKey);
    if (!key || !(key in usageBySession)) return usageBySession;
    const next = { ...usageBySession };
    delete next[key];
    return Object.keys(next).length === 0 ? EMPTY_USAGE_BY_SESSION : next;
}

function positiveNumber(...values: unknown[]): number {
    for (const value of values) {
        const n = Number(value);
        if (Number.isFinite(n) && n > 0) return n;
    }
    return 0;
}

/**
 * Turns a terminal `ai-assistant-response` payload into the readout's figures.
 * Returns null when the response is not a completed token-bearing turn: an
 * error/cancel reply must not overwrite the last completed command, and a
 * reply without provider usage has nothing to show.
 */
function nonEmptyString(...values: unknown[]): string {
    for (const value of values) {
        if (typeof value === "string" && value.trim() !== "") return value.trim();
    }
    return "";
}

export function parseLastTurnUsage(event: Record<string, unknown>, completedAt: number): LastTurnUsage | null {
    // An empty lower-case key must not shadow a non-empty camelCase one.
    if (nonEmptyString(event.error, event.Error)) return null;
    // A cancelled turn keeps Error empty (the UI shows it as "Task cancelled")
    // and names what stopped it in cancel_source: it did not complete.
    if (nonEmptyString(event.cancel_source, event.CancelSource)) return null;
    const inputTokens = positiveNumber(event.input_tokens, event.InputTokens);
    const outputTokens = positiveNumber(event.output_tokens, event.OutputTokens);
    const reportedTotal = positiveNumber(event.total_tokens, event.TotalTokens);
    // Some providers report only a total; keep the turn when it has any
    // usage, and never print a total smaller than its own input + output.
    const totalTokens = Math.max(reportedTotal, inputTokens + outputTokens);
    if (totalTokens <= 0) return null;
    const durationMs = positiveNumber(event.elapsed_ms, event.ElapsedMs);
    return {
        durationMs: Math.round(durationMs),
        inputTokens: Math.round(inputTokens),
        outputTokens: Math.round(outputTokens),
        totalTokens: Math.round(totalTokens),
        completedAt,
    };
}

export function useLastTurnUsage(): {
    usageBySession: Record<string, LastTurnUsage>;
    resetSession: (sessionKey: string) => void;
} {
    const [usageBySession, setUsageBySession] = useState<Record<string, LastTurnUsage>>(EMPTY_USAGE_BY_SESSION);
    useEffect(() => {
        const off = EventsOn("ai-assistant-response", (payload: unknown) => {
            const event = parseWailsEventObject(payload);
            const sessionKey = normalizeAssistantSessionKey(String(event.session_key || event.SessionKey || ""));
            if (!sessionKey) return;
            const next = parseLastTurnUsage(event, Date.now());
            if (!next) return;
            setUsageBySession(prev => ({ ...prev, [sessionKey]: next }));
        });
        return () => { if (typeof off === "function") off(); };
    }, []);
    const resetSession = useCallback((sessionKey: string) => {
        setUsageBySession(prev => removeLastTurnUsageForSession(prev, sessionKey));
    }, []);
    return { usageBySession, resetSession };
}

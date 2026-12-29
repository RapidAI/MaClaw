import { useCallback, useEffect, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { normalizeAssistantSessionKey } from "./aiAssistantPanelSessionUtils";
import { parseWailsEventObject } from "./codingTaskMode";

/** Estimated split of one outbound model request by content class. */
export type ContextWindowBreakdown = {
    systemPrompt: number;
    messages: number;
    toolsBuiltin: number;
    toolsMCP: number;
    toolsSkill: number;
};

export type ContextWindowUsage = {
    used: number;
    max: number;
    estimated?: boolean;
    breakdown?: ContextWindowBreakdown;
    cacheHitRate?: number;
};

const EMPTY_USAGE_BY_SESSION: Record<string, ContextWindowUsage> = {};

function breakdownEqual(a?: ContextWindowBreakdown, b?: ContextWindowBreakdown): boolean {
    if (a === b) return true;
    if (!a || !b) return false;
    return a.systemPrompt === b.systemPrompt
        && a.messages === b.messages
        && a.toolsBuiltin === b.toolsBuiltin
        && a.toolsMCP === b.toolsMCP
        && a.toolsSkill === b.toolsSkill;
}

function contextWindowUsageEqual(a: ContextWindowUsage | undefined, b: ContextWindowUsage): boolean {
    if (!a) return false;
    return a.used === b.used
        && a.max === b.max
        && a.estimated === b.estimated
        && a.cacheHitRate === b.cacheHitRate
        && breakdownEqual(a.breakdown, b.breakdown);
}

/** Clear one session's live sample. Status fallback can then show the reset state. */
export function removeContextWindowUsageForSession(
    usageBySession: Record<string, ContextWindowUsage>,
    sessionKey: string,
): Record<string, ContextWindowUsage> {
    const key = normalizeAssistantSessionKey(sessionKey);
    if (!key || !(key in usageBySession)) return usageBySession;
    const next = { ...usageBySession };
    delete next[key];
    return Object.keys(next).length === 0 ? EMPTY_USAGE_BY_SESSION : next;
}

function parseBreakdown(raw: unknown): ContextWindowBreakdown | undefined {
    if (!raw || typeof raw !== "object") return undefined;
    const rec = raw as Record<string, unknown>;
    const num = (key: string): number => {
        const value = Number(rec[key]);
        return Number.isFinite(value) && value > 0 ? value : 0;
    };
    const breakdown: ContextWindowBreakdown = {
        systemPrompt: num("system_prompt_tokens"),
        messages: num("messages_tokens"),
        toolsBuiltin: num("builtin_tool_tokens"),
        toolsMCP: num("mcp_tool_tokens"),
        toolsSkill: num("skill_tool_tokens"),
    };
    // An all-zero split means the host had no observation yet — treat as absent
    // so the card does not paint six 0% rows.
    if (
        breakdown.systemPrompt + breakdown.messages + breakdown.toolsBuiltin +
        breakdown.toolsMCP + breakdown.toolsSkill <= 0
    ) return undefined;
    return breakdown;
}

export function useContextWindowUsage(): {
    usageBySession: Record<string, ContextWindowUsage>;
    resetSession: (sessionKey: string) => void;
    setScopedSessionKey: (sessionKey: string | null) => void;
} {
    const [usageBySession, setUsageBySession] = useState<Record<string, ContextWindowUsage>>(EMPTY_USAGE_BY_SESSION);
    const allUsageRef = useRef<Map<string, ContextWindowUsage>>(new Map());
    const scopedKeyRef = useRef<string | null>(null);

    useEffect(() => {
        const applyEvent = (event: Record<string, unknown>, rawKey: string) => {
            const sessionKey = rawKey.startsWith("cloud-agent:") ? rawKey.trim() : normalizeAssistantSessionKey(rawKey);
            const max = Number(event.context_max_tokens) || 0;
            if (!sessionKey || max <= 0) return;
            const used = Math.max(0, Number(event.context_used_tokens) || 0);
            const estimated = event.context_usage_estimated === true;
            const rate = Number(event.context_cache_hit_rate);
            const next: ContextWindowUsage = { used, max, estimated };
            const breakdown = parseBreakdown(event.context_breakdown);
            if (breakdown) next.breakdown = breakdown;
            if (Number.isFinite(rate) && rate > 0) next.cacheHitRate = Math.min(1, rate);
            const prevStored = allUsageRef.current.get(sessionKey);
            if (contextWindowUsageEqual(prevStored, next)) return;
            allUsageRef.current.set(sessionKey, next);
            const activeOnly = scopedKeyRef.current;
            if (activeOnly !== null && sessionKey !== activeOnly) return;
            setUsageBySession(prev => {
                if (activeOnly !== null) {
                    return contextWindowUsageEqual(prev[sessionKey], next) ? prev : { [sessionKey]: next };
                }
                return contextWindowUsageEqual(prev[sessionKey], next) ? prev : { ...prev, [sessionKey]: next };
            });
        };
        const off = EventsOn("ai-assistant-context-usage", (payload: unknown) => {
            const event = parseWailsEventObject(payload);
            applyEvent(event, String(event.session_key || ""));
        });
        const offRemote = EventsOn("remote-control:stream", (payload: unknown) => {
            const event = parseWailsEventObject(payload);
            if (String(event.event || "") !== "context_usage") return;
            applyEvent(event, String(event.session_key || ""));
        });
        return () => {
            if (typeof off === "function") off();
            if (typeof offRemote === "function") offRemote();
        };
    }, []);

    const resetSession = useCallback((sessionKey: string) => {
        const key = normalizeAssistantSessionKey(sessionKey);
        if (key) allUsageRef.current.delete(key);
        setUsageBySession(prev => removeContextWindowUsageForSession(prev, sessionKey));
    }, []);

    const setScopedSessionKey = useCallback((sessionKey: string | null) => {
        const normalized = sessionKey !== null ? normalizeAssistantSessionKey(sessionKey) : null;
        if (scopedKeyRef.current === normalized) return;
        scopedKeyRef.current = normalized;
        if (normalized === null) {
            if (allUsageRef.current.size === 0) {
                setUsageBySession(prev => (Object.keys(prev).length === 0 ? prev : EMPTY_USAGE_BY_SESSION));
                return;
            }
            const all: Record<string, ContextWindowUsage> = {};
            for (const [k, v] of allUsageRef.current) all[k] = v;
            setUsageBySession(all);
            return;
        }
        const entry = allUsageRef.current.get(normalized);
        setUsageBySession(prev => {
            const prevKeys = Object.keys(prev);
            if (!entry) return prevKeys.length === 0 ? prev : EMPTY_USAGE_BY_SESSION;
            if (prevKeys.length === 1 && prevKeys[0] === normalized && contextWindowUsageEqual(prev[normalized], entry)) {
                return prev;
            }
            return { [normalized]: entry };
        });
    }, []);

    return { usageBySession, resetSession, setScopedSessionKey };
}

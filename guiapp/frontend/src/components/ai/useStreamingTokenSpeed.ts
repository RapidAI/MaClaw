import { useEffect, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { normalizeAssistantSessionKey } from "./aiAssistantPanelSessionUtils";
import { parseWailsEventObject } from "./codingTaskMode";

/**
 * Live model-output speed, estimated from the streamed token deltas.
 *
 * The provider only reports real token counts when a request settles, which is
 * too late for a live readout, so the speed is estimated with the same
 * character heuristic the backend uses (corelib.EstimateTextTokens: ~4 chars
 * per ASCII token, ~1.5 chars per CJK token). It is a reference figure, not a
 * billing number, and it counts both thinking and answer tokens — both are
 * real generation.
 */

/** Sliding window the rate is measured over. Long enough to smooth bursty deltas. */
const SPEED_WINDOW_MS = 8000;
/** Hide the readout once no token arrived for this long (stream settled / tool running). */
const SPEED_FRESH_MS = 5000;
/** Minimum sample span before a rate is trusted; a sub-second burst is not a speed. */
const SPEED_MIN_SPAN_MS = 1000;
/** Sessions with no token activity for this long drop out of the tracker. */
const SPEED_TRACKER_TTL_MS = 120_000;
/** Publish cadence: the panel already re-renders per token flush, so 2Hz is plenty. */
const SPEED_PUBLISH_INTERVAL_MS = 500;

type SpeedSample = { at: number; tokens: number };

type SpeedTracker = {
    /** Cumulative estimated tokens, ordered by `at`. */
    samples: SpeedSample[];
    /** Last accepted sequence per request id; the counter restarts each round. */
    lastSeqByRequest: Map<string, number>;
    lastTokenAt: number;
    published: number;
};

const EMPTY_SPEEDS: Record<string, number> = {};

/**
 * CJK-aware token estimate, mirroring corelib.EstimateTextTokens exactly so
 * the frontend figure agrees with the backend's own estimate.
 */
export function estimateStreamedTokens(text: string): number {
    let ascii = 0;
    let cjk = 0;
    // \x01 marks a reasoning-lane delta; the marker itself is not generated text.
    const body = text.charCodeAt(0) === 1 ? text.slice(1) : text;
    for (const ch of body) {
        const code = ch.codePointAt(0) || 0;
        if (isCJKCodePoint(code)) cjk += 1;
        else ascii += 1;
    }
    return Math.ceil(ascii / 4) + Math.ceil((cjk * 2) / 3);
}

function isCJKCodePoint(code: number): boolean {
    return (code >= 0x4e00 && code <= 0x9fff)
        || (code >= 0x3400 && code <= 0x4dbf)
        || (code >= 0xf900 && code <= 0xfaff)
        || (code >= 0x2e80 && code <= 0x2eff)
        || (code >= 0x3000 && code <= 0x303f)
        || (code >= 0x3040 && code <= 0x309f)
        || (code >= 0x30a0 && code <= 0x30ff)
        || (code >= 0xac00 && code <= 0xd7af);
}

function trackerSpeed(tracker: SpeedTracker, now: number): number {
    if (now - tracker.lastTokenAt > SPEED_FRESH_MS) return 0;
    const samples = tracker.samples;
    // Drop samples that slid out of the window; the oldest remaining one is
    // the span start, so a rate is only computed over tokens still in it.
    let start = 0;
    while (start < samples.length && now - samples[start].at > SPEED_WINDOW_MS) start++;
    if (start > 0) samples.splice(0, start);
    if (samples.length < 2) return 0;
    const first = samples[0];
    const last = samples[samples.length - 1];
    const spanMs = last.at - first.at;
    if (spanMs < SPEED_MIN_SPAN_MS) return 0;
    const tokens = last.tokens - first.tokens;
    if (tokens <= 0) return 0;
    return (tokens / spanMs) * 1000;
}

function recordTokenDelta(trackers: Map<string, SpeedTracker>, sessionKey: string, delta: string, requestId: string, sequence: number, now: number): void {
    // estimateStreamedTokens skips the reasoning-lane \x01 marker itself.
    const tokens = estimateStreamedTokens(delta);
    if (tokens <= 0 && delta.length === 0) return;
    let tracker = trackers.get(sessionKey);
    if (!tracker) {
        tracker = { samples: [], lastSeqByRequest: new Map(), lastTokenAt: 0, published: 0 };
        trackers.set(sessionKey, tracker);
    }
    // The sequence counter restarts per round; replayed (lower) sequences on
    // the same request are re-sent snapshots and must not count twice.
    if (requestId) {
        const lastSeq = tracker.lastSeqByRequest.get(requestId);
        if (sequence > 0 && lastSeq !== undefined && sequence <= lastSeq) return;
        tracker.lastSeqByRequest.set(requestId, sequence);
        if (tracker.lastSeqByRequest.size > 8) {
            // Keep the map bounded: rounds older than the newest few cannot replay.
            for (const key of tracker.lastSeqByRequest.keys()) {
                if (tracker.lastSeqByRequest.size <= 4) break;
                tracker.lastSeqByRequest.delete(key);
            }
        }
    }
    const last = tracker.samples[tracker.samples.length - 1];
    const cumulative = (last ? last.tokens : 0) + tokens;
    tracker.samples.push({ at: now, tokens: cumulative });
    // Cap the retained window even when publishing stalls.
    if (tracker.samples.length > 256) tracker.samples.splice(0, tracker.samples.length - 128);
    tracker.lastTokenAt = now;
}

export function useStreamingTokenSpeed(): { speedBySession: Record<string, number> } {
    const [speedBySession, setSpeedBySession] = useState<Record<string, number>>(EMPTY_SPEEDS);
    const trackersRef = useRef<Map<string, SpeedTracker> | null>(null);
    if (!trackersRef.current) trackersRef.current = new Map();

    useEffect(() => {
        const trackers = trackersRef.current;
        if (!trackers) return;
        const off = EventsOn("ai-assistant-token", (payload: unknown) => {
            const event = parseWailsEventObject(payload);
            const deltas = Array.isArray(event.deltas) ? event.deltas.filter((d): d is string => typeof d === "string") : [];
            const text = deltas.length > 0 ? deltas.join("") : typeof event.text === "string" ? event.text : "";
            if (!text) return;
            const sessionKey = normalizeAssistantSessionKey(typeof event.session_key === "string" ? event.session_key : "") || "desktop-user";
            const requestId = typeof event.request_id === "string" ? event.request_id : "";
            const sequence = typeof event.sequence === "number" && Number.isFinite(event.sequence) ? event.sequence : 0;
            recordTokenDelta(trackers, sessionKey, text, requestId, sequence, Date.now());
        });
        const timer = window.setInterval(() => {
            if (trackers.size === 0) return;
            const now = Date.now();
            let changed = false;
            const next: Record<string, number> = {};
            for (const [sessionKey, tracker] of trackers) {
                if (now - tracker.lastTokenAt > SPEED_TRACKER_TTL_MS) {
                    trackers.delete(sessionKey);
                    changed = true;
                    continue;
                }
                const speed = trackerSpeed(tracker, now);
                next[sessionKey] = speed;
                if (speed !== tracker.published) {
                    tracker.published = speed;
                    changed = true;
                }
            }
            if (!changed) return;
            setSpeedBySession(next);
        }, SPEED_PUBLISH_INTERVAL_MS);
        return () => {
            if (typeof off === "function") off();
            window.clearInterval(timer);
        };
    }, []);

    return { speedBySession };
}

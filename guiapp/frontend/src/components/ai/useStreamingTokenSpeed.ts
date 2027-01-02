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
 *
 * Show policy: while tokens flow (≤ SPEED_FRESH_MS since the last delta) the
 * windowed rate is live. When the model pauses — inside a tool call, between
 * rounds — the LAST measured rate is held dimmed (live: false) for
 * SPEED_HOLD_MS, then dropped. Coding turns spend most of their wall time in
 * tool calls; hiding outright there made the readout effectively invisible.
 */

/** Sliding window the rate is measured over. Long enough to smooth bursty deltas. */
const SPEED_WINDOW_MS = 8000;
/** A rate computed over a shorter span than this is not trusted yet. */
const SPEED_MIN_SPAN_MS = 600;
/** Tokens newer than this make the readout live. */
const SPEED_FRESH_MS = 5000;
/** The last measured rate is held dimmed for this long after tokens stop. */
const SPEED_HOLD_MS = 90_000;
/** Sessions with no token activity for this long drop out of the tracker. */
const SPEED_TRACKER_TTL_MS = 120_000;
/** Publish cadence: the panel already re-renders per token flush, so 2Hz is plenty. */
const SPEED_PUBLISH_INTERVAL_MS = 500;

export type StreamingTokenSpeed = {
    /** Estimated tokens per second; 0 means nothing measurable yet. */
    tps: number;
    /** True while tokens are actually flowing; false while the rate is held. */
    live: boolean;
};

type SpeedSample = { at: number; tokens: number };

type SpeedTracker = {
    /** Cumulative estimated tokens, ordered by `at`. */
    samples: SpeedSample[];
    /** Last accepted sequence per request id; the counter restarts each round. */
    lastSeqByRequest: Map<string, number>;
    lastTokenAt: number;
    /** Last rate that was actually measured, for the dimmed hold. */
    lastMeasured: number;
    published: StreamingTokenSpeed | null;
};

const EMPTY_SPEEDS: Record<string, StreamingTokenSpeed> = {};

/**
 * CJK-aware token estimate, mirroring corelib.EstimateTextTokens exactly so
 * the frontend figure agrees with the backend's own estimate.
 */
export function estimateStreamedTokens(text: string): number {
    let ascii = 0;
    let cjk = 0;
    // \x01 marks a reasoning-lane delta; the marker itself is not generated text.
    const start = text.charCodeAt(0) === 1 ? 1 : 0;
    for (let i = start; i < text.length; i++) {
        const code = text.charCodeAt(i);
        if (code >= 0xd800 && code <= 0xdbff && i + 1 < text.length) {
            const next = text.charCodeAt(i + 1);
            if (next >= 0xdc00 && next <= 0xdfff) i++;
            ascii += 1;
            continue;
        }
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

function trackerReading(tracker: SpeedTracker, now: number): StreamingTokenSpeed | null {
    const age = now - tracker.lastTokenAt;
    if (age > SPEED_HOLD_MS) return null;
    if (age <= SPEED_FRESH_MS) {
        const speed = trackerSpeed(tracker, now);
        if (speed > 0) return { tps: speed, live: true };
        // A fresh burst the window cannot measure yet (sub-span) keeps the
        // last measured rate on screen rather than flickering off.
        if (tracker.lastMeasured > 0) return { tps: tracker.lastMeasured, live: true };
        return null;
    }
    // Held: the model paused (tool call, between rounds). The figure is the
    // last measured rate, not a current fact — the meter dims it.
    if (tracker.lastMeasured > 0) return { tps: tracker.lastMeasured, live: false };
    return null;
}

function recordTokenDelta(trackers: Map<string, SpeedTracker>, sessionKey: string, delta: string, requestId: string, sequence: number, now: number): void {
    // estimateStreamedTokens skips the reasoning-lane \x01 marker itself.
    const tokens = estimateStreamedTokens(delta);
    if (tokens <= 0 && delta.length === 0) return;
    let tracker = trackers.get(sessionKey);
    if (!tracker) {
        tracker = { samples: [], lastSeqByRequest: new Map(), lastTokenAt: 0, lastMeasured: 0, published: null };
        trackers.set(sessionKey, tracker);
    }
    // The sequence counter restarts per round; replayed (lower) sequences on
    // the same request are re-sent snapshots and must not count twice.
    if (requestId) {
        const lastSeq = tracker.lastSeqByRequest.get(requestId);
        if (sequence > 0 && lastSeq !== undefined && sequence <= lastSeq) return;
        if (sequence > 0) tracker.lastSeqByRequest.set(requestId, sequence);
        if (tracker.lastSeqByRequest.size > 8) {
            // Keep the map bounded: rounds older than the newest few cannot replay.
            for (const key of tracker.lastSeqByRequest.keys()) {
                if (tracker.lastSeqByRequest.size <= 4) break;
                tracker.lastSeqByRequest.delete(key);
            }
        }
    }
    const last = tracker.samples[tracker.samples.length - 1];
    // A burst that starts after a pause is a fresh measurement: samples from
    // before the pause would dilute the window rate (a 2s burst over an 8s
    // window that spans the pause reads ~4x slow).
    if (last && now - last.at > SPEED_FRESH_MS) tracker.samples.length = 0;
    const cumulative = (tracker.samples.length ? tracker.samples[tracker.samples.length - 1].tokens : 0) + tokens;
    tracker.samples.push({ at: now, tokens: cumulative });
    // Cap the retained window even when publishing stalls.
    if (tracker.samples.length > 256) tracker.samples.splice(0, tracker.samples.length - 128);
    tracker.lastTokenAt = now;
}

function displayedTpsBucket(tps: number): number {
    const n = Math.max(0, Number.isFinite(tps) ? tps : 0);
    return n >= 10 ? Math.round(n) : Math.round(n * 10) / 10;
}

function sameReading(a: StreamingTokenSpeed | null, b: StreamingTokenSpeed | null): boolean {
    if (a === b) return true;
    if (!a || !b) return false;
    return a.live === b.live && displayedTpsBucket(a.tps) === displayedTpsBucket(b.tps);
}

export function useStreamingTokenSpeed(activeSessionKey?: string): { speedBySession: Record<string, StreamingTokenSpeed> } {
    const [speedBySession, setSpeedBySession] = useState<Record<string, StreamingTokenSpeed>>(EMPTY_SPEEDS);
    const trackersRef = useRef<Map<string, SpeedTracker> | null>(null);
    if (!trackersRef.current) trackersRef.current = new Map();
    const scopedActiveKey = activeSessionKey !== undefined
        ? (normalizeAssistantSessionKey(activeSessionKey) || "desktop-user")
        : null;
    const scopedActiveKeyRef = useRef<string | null>(scopedActiveKey);

    useEffect(() => {
        const trackers = trackersRef.current;
        if (!trackers) return;
        let timer: number | null = null;
        const stopTimer = () => {
            if (timer !== null) {
                window.clearInterval(timer);
                timer = null;
            }
        };
        const publishTick = () => {
            if (trackers.size === 0) {
                stopTimer();
                return;
            }
            const now = Date.now();
            const activeOnly = scopedActiveKeyRef.current;
            let changed = false;
            let hasEntries = false;
            const next: Record<string, StreamingTokenSpeed> = {};
            for (const [sessionKey, tracker] of trackers) {
                if (now - tracker.lastTokenAt > SPEED_TRACKER_TTL_MS) {
                    trackers.delete(sessionKey);
                    if (tracker.published !== null && (activeOnly === null || sessionKey === activeOnly)) {
                        changed = true;
                    }
                    continue;
                }
                const reading = trackerReading(tracker, now);
                if (reading && reading.live && reading.tps > 0) tracker.lastMeasured = reading.tps;
                if (activeOnly !== null && sessionKey !== activeOnly) {
                    continue;
                }
                if (reading) {
                    next[sessionKey] = reading;
                    hasEntries = true;
                }
                if (!sameReading(reading, tracker.published)) {
                    tracker.published = reading;
                    changed = true;
                }
            }
            if (trackers.size === 0) stopTimer();
            if (!changed) return;
            setSpeedBySession(hasEntries ? next : EMPTY_SPEEDS);
        };
        const ensureTimer = () => {
            if (timer === null) {
                timer = window.setInterval(publishTick, SPEED_PUBLISH_INTERVAL_MS);
            }
        };
        const off = EventsOn("ai-assistant-token", (payload: unknown) => {
            const event = parseWailsEventObject(payload);
            const deltas = Array.isArray(event.deltas) ? event.deltas.filter((d): d is string => typeof d === "string") : [];
            const text = deltas.length > 0 ? deltas.join("") : typeof event.text === "string" ? event.text : "";
            if (!text) return;
            const requestId = typeof event.request_id === "string" ? event.request_id : "";
            // Skydive action captions ride ai-assistant-token for the work card;
            // they are not LLM streaming output for the chat session.
            if (requestId.startsWith("skydive-")) return;
            const sessionKey = normalizeAssistantSessionKey(typeof event.session_key === "string" ? event.session_key : "") || "desktop-user";
            const sequence = typeof event.sequence === "number" && Number.isFinite(event.sequence) ? event.sequence : 0;
            recordTokenDelta(trackers, sessionKey, text, requestId, sequence, Date.now());
            if (trackers.size > 0) ensureTimer();
        });
        const offRemote = EventsOn("remote-control:stream", (payload: unknown) => {
            const event = parseWailsEventObject(payload);
            const kind = typeof event.event === "string" ? event.event : "";
            if (kind !== "token" && !(kind === "thinking" && event.state !== "done")) return;
            const pieces = Array.isArray(event.pieces) ? event.pieces.filter((d): d is string => typeof d === "string") : [];
            const text = pieces.length > 0 ? pieces.join("") : typeof event.text === "string" ? event.text : "";
            if (!text) return;
            const sessionKey = normalizeAssistantSessionKey(typeof event.session_key === "string" ? event.session_key : "");
            if (!sessionKey) return;
            const requestId = typeof event.request_id === "string" ? event.request_id : "";
            const seq = typeof event.cursor === "number" && Number.isFinite(event.cursor) ? event.cursor : 0;
            recordTokenDelta(trackers, sessionKey, text, requestId, seq, Date.now());
            if (trackers.size > 0) ensureTimer();
        });
        return () => {
            if (typeof off === "function") off();
            if (typeof offRemote === "function") offRemote();
            stopTimer();
        };
    }, []);

    // Keep ref synced on commit and immediately publish the newly active
    // session's current reading (or all sessions if switching back to unscoped)
    // so tab switches do not wait 500ms or leak stale tracker.published state.
    useEffect(() => {
        scopedActiveKeyRef.current = scopedActiveKey;
        const trackers = trackersRef.current;
        if (!trackers) return;
        const now = Date.now();
        if (scopedActiveKey === null) {
            const next: Record<string, StreamingTokenSpeed> = {};
            let hasEntries = false;
            for (const [sessionKey, tracker] of trackers) {
                const reading = trackerReading(tracker, now);
                if (reading && reading.live && reading.tps > 0) tracker.lastMeasured = reading.tps;
                tracker.published = reading;
                if (reading) {
                    next[sessionKey] = reading;
                    hasEntries = true;
                }
            }
            setSpeedBySession((prev) => (!hasEntries && Object.keys(prev).length === 0 ? prev : (hasEntries ? next : EMPTY_SPEEDS)));
            return;
        }
        let activeReading: StreamingTokenSpeed | null = null;
        for (const [sessionKey, tracker] of trackers) {
            if (sessionKey === scopedActiveKey) {
                activeReading = trackerReading(tracker, now);
                if (activeReading && activeReading.live && activeReading.tps > 0) {
                    tracker.lastMeasured = activeReading.tps;
                }
                tracker.published = activeReading;
            } else {
                tracker.published = null;
            }
        }
        setSpeedBySession((prev) => {
            const prevReading = prev[scopedActiveKey] ?? null;
            const prevKeys = Object.keys(prev);
            if (!activeReading) {
                return prevKeys.length === 0 ? prev : EMPTY_SPEEDS;
            }
            if (prevKeys.length === 1 && prevKeys[0] === scopedActiveKey && sameReading(prevReading, activeReading)) {
                return prev;
            }
            return { [scopedActiveKey]: activeReading };
        });
    }, [scopedActiveKey]);

    return { speedBySession };
}

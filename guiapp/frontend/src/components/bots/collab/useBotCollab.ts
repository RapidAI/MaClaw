import { useEffect, useRef, useState } from 'react';
import { defaultCollabApi, FEATURES_OFF, type Assignment, type CollabApi, type CollabFeatures, type SaidItem } from './botCollab';

export const COLLAB_POLL_MS = 5000;

// Poll payloads are small; comparing them structurally keeps unchanged polls
// from allocating new arrays/objects and re-rendering every consumer (the
// workspace tree is ~12k lines).
function sameCollabValue(a: unknown, b: unknown): boolean {
    if (Object.is(a, b)) return true;
    try {
        return JSON.stringify(a) === JSON.stringify(b);
    } catch {
        return false;
    }
}

/**
 * Polls the Hub for the collaboration parts that are on: what bots said to
 * the person and the assignment board. Features are read first; a part
 * that is off is never polled and its screens stay hidden.
 */
export function useBotCollab(active: boolean, api: CollabApi = defaultCollabApi, pollMs = COLLAB_POLL_MS) {
    const [features, setFeatures] = useState<CollabFeatures>(FEATURES_OFF);
    const [said, setSaid] = useState<SaidItem[]>([]);
    const [assignments, setAssignments] = useState<Assignment[]>([]);
    const featuresRef = useRef(features);
    featuresRef.current = features;

    useEffect(() => {
        if (!active) return;
        let live = true;
        let ticks = 0;
        let inFlight = false;
        const tick = async () => {
            // Hidden windows keep their last snapshot; the next visible tick
            // refreshes it instead of burning renders in the background.
            if (typeof document !== 'undefined' && document.hidden) return;
            if (inFlight) return;
            inFlight = true;
            try {
                if (ticks++ % 12 === 0) {
                    const f = await api.features();
                    if (!live) return;
                    featuresRef.current = f;
                    setFeatures(prev => (sameCollabValue(prev, f) ? prev : f));
                }
                const f = featuresRef.current;
                const [s, a] = await Promise.all([
                    f.say ? api.said('') : Promise.resolve([] as SaidItem[]),
                    f.assignments ? api.assignments() : Promise.resolve([] as Assignment[]),
                ]);
                if (!live) return;
                const nextSaid = s || [];
                const nextAssignments = a || [];
                setSaid(prev => (sameCollabValue(prev, nextSaid) ? prev : nextSaid));
                setAssignments(prev => (sameCollabValue(prev, nextAssignments) ? prev : nextAssignments));
            } catch {
                // An older Hub has no such routes: keep everything hidden.
            } finally {
                inFlight = false;
            }
        };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, pollMs);
        return () => { live = false; window.clearInterval(timer); };
    }, [active, api, pollMs]);

    return { features, said, assignments };
}

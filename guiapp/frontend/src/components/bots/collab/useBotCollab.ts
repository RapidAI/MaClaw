import { useEffect, useRef, useState } from 'react';
import { defaultCollabApi, FEATURES_OFF, type Assignment, type CollabApi, type CollabFeatures, type SaidItem } from './botCollab';

export const COLLAB_POLL_MS = 5000;

const EMPTY_SAID: SaidItem[] = [];
const EMPTY_ASSIGNMENTS: Assignment[] = [];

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
    const [said, setSaid] = useState<SaidItem[]>(EMPTY_SAID);
    const [assignments, setAssignments] = useState<Assignment[]>(EMPTY_ASSIGNMENTS);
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
                if (!f.say && !f.assignments) {
                    setSaid(prev => (prev.length === 0 ? prev : EMPTY_SAID));
                    setAssignments(prev => (prev.length === 0 ? prev : EMPTY_ASSIGNMENTS));
                    return;
                }
                const [s, a] = await Promise.all([
                    f.say ? api.said('') : Promise.resolve(EMPTY_SAID),
                    f.assignments ? api.assignments() : Promise.resolve(EMPTY_ASSIGNMENTS),
                ]);
                if (!live) return;
                const nextSaid = s && s.length > 0 ? s : EMPTY_SAID;
                const nextAssignments = a && a.length > 0 ? a : EMPTY_ASSIGNMENTS;
                setSaid(prev => (prev.length === 0 && nextSaid.length === 0 ? prev : sameCollabValue(prev, nextSaid) ? prev : nextSaid));
                setAssignments(prev => (prev.length === 0 && nextAssignments.length === 0 ? prev : sameCollabValue(prev, nextAssignments) ? prev : nextAssignments));
            } catch {
                // An older Hub has no such routes: keep everything hidden.
            } finally {
                inFlight = false;
            }
        };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, pollMs);
        const onVisibilityChange = () => {
            if (typeof document !== 'undefined' && !document.hidden) void tick();
        };
        if (typeof document !== 'undefined') {
            document.addEventListener('visibilitychange', onVisibilityChange);
        }
        return () => {
            live = false;
            window.clearInterval(timer);
            if (typeof document !== 'undefined') {
                document.removeEventListener('visibilitychange', onVisibilityChange);
            }
        };
    }, [active, api, pollMs]);

    return { features, said, assignments };
}

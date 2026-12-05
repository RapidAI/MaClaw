/**
 * In-process nudge bus for `coding-workbench-steps` snapshots. The panel is
 * the single EventsOn subscriber for that event name; the subagent chip and
 * the preview views subscribe HERE to learn "a steps snapshot arrived, refresh
 * your poll". Tests that grab the panel's handler off the runtime-events mock
 * must not have to disambiguate it from every consumer's own registration —
 * consumers never touch the raw event name.
 */
type NudgeListener = () => void;

const listeners = new Set<NudgeListener>();

export function onCodingWorkbenchStepsNudge(listener: NudgeListener): () => void {
    listeners.add(listener);
    return () => { listeners.delete(listener); };
}

/** Fired by the panel's steps handler for every received snapshot. */
export function notifyCodingWorkbenchSteps(): void {
    for (const listener of Array.from(listeners)) {
        try { listener(); } catch { /* a broken consumer must not break the rest */ }
    }
}

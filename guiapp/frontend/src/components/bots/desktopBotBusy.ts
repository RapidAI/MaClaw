// One run Hub still lists for a bot. stale means Hub thinks the process is gone.
export type ActiveRunRef = {
    run_id?: string;
    status?: string;
    commitment_status?: string;
    waiting_for_user?: boolean;
    paused?: boolean;
    stale?: boolean;
    phase?: string;
};

function activeRunIsLive(row: ActiveRunRef | null | undefined): boolean {
    if (!row || row.stale || row.paused || row.waiting_for_user) return false;
    const status = String(row.status || '').trim();
    const commitmentStatus = String(row.commitment_status || '').trim();
    if (status === 'running' || status === 'queued' || status === 'in_progress' || status === 'verifying') {
        return true;
    }
    if (commitmentStatus === 'in_progress' || commitmentStatus === 'verifying') {
        return status !== 'paused' && status !== 'waiting' && status !== 'completed' && status !== 'closed' && status !== 'failed' && status !== 'cancelled';
    }
    return status === '' && commitmentStatus === '';
}

// A run Hub still has open. A stale row does not keep the bot busy.
export function activeRunsOccupy(runs: readonly ActiveRunRef[] | null | undefined): boolean {
    return (runs || []).some(row => activeRunIsLive(row));
}

export type BusyPending = { pending?: boolean; phase?: string; stale: boolean };

// How long a turn has to have been missing from Hub's active runs before it
// is retired, and how many reads in a row have to miss it. One empty read
// is not proof: Hub may be restarting.
export const TURN_GONE_MISSES = 2;
export const TURN_GONE_GRACE_MS = 60 * 1000;

// One admitted turn, as this window knows it.
export type HubTurnCandidate = {
    // hubSeen marks a turn Hub has listed at least once. A turn Hub never
    // listed is still being admitted here, so a list that cannot know about
    // it must not retire it.
    hubSeen: boolean;
    // misses counts the reads in which Hub did not list this turn.
    misses: number;
    // ageMs is how long the turn has been running.
    ageMs: number;
};

// turnRetiredByHub reports that a turn is over because Hub does not list it
// any more. Hub is the authority on what is still running, and a turn it
// drops is a turn whose reply is not coming: the result event was lost or
// the window was reloaded. The busy row used to stay on screen forever in
// that case (「正在一点点推进」 with nothing running).
export function turnRetiredByHub(candidate: HubTurnCandidate): boolean {
    if (!candidate || !candidate.hubSeen) return false;
    if (candidate.misses < TURN_GONE_MISSES) return false;
    if (candidate.ageMs < TURN_GONE_GRACE_MS) return false;
    return true;
}

// Hub's active runs are the busy signal. The 31-minute clock is used only
// when that read failed. A turn this page just admitted still counts, because
// Hub may not have listed it yet.
export function botBusyPhase(input: {
    hubReachable: boolean;
    runs: readonly ActiveRunRef[] | null | undefined;
    turnLive: boolean;
    pending: readonly BusyPending[];
}): '' | 'plan' | 'execute' {
    if (input.hubReachable) {
        const runs = input.runs || [];
        if (activeRunsOccupy(runs)) {
            if (runs.some(row => activeRunIsLive(row) && (
                row.phase === 'execute' ||
                row.status === 'running' ||
                row.status === 'in_progress' ||
                row.status === 'verifying' ||
                row.commitment_status === 'in_progress' ||
                row.commitment_status === 'verifying'
            ))) return 'execute';
            return 'plan';
        }
        if (input.turnLive) {
            if (input.pending.some(item => item.pending && item.phase === 'execute')) return 'execute';
            return 'plan';
        }
        return '';
    }
    const fresh = (item: BusyPending) => !!item.pending && (input.turnLive || !item.stale);
    if (input.pending.some(item => fresh(item) && item.phase === 'execute')) return 'execute';
    if (input.pending.some(fresh) || input.turnLive) return 'plan';
    return '';
}

type PendingBubble = {
    role: string;
    pending?: boolean;
    id: string;
    runId?: string;
    phase?: string;
};

// A pending bubble that already carries a run id stays pending while Hub
// still lists that same run. A bubble with no run id is not attached to
// whichever run happens to be open.
export function reattachStalePending<T extends PendingBubble>(messages: T[], runs: readonly ActiveRunRef[] | null | undefined): T[] {
    const open = (runs || []).filter(row => row.run_id && activeRunIsLive(row));
    if (!open.length) return messages;
    let changed = false;
    const next = messages.map(item => {
        if (item.role !== 'assistant' || !item.pending || !item.runId) return item;
        const run = open.find(row => row.run_id === item.runId);
        if (!run) return item;
        const phase = run.phase === 'execute' || run.phase === 'plan' ? run.phase : item.phase;
        if (phase === item.phase) return item;
        changed = true;
        return { ...item, pending: true, phase };
    });
    return changed ? next : messages;
}

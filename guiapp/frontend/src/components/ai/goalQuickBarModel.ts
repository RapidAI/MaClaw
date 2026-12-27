export type GoalBarSnapshot = {
    visible?: boolean;
    user_id?: string;
    goal_id?: string;
    objective?: string;
    status?: string;
    phase?: string;
    turns_used?: number;
    max_turns?: number;
    summary?: string;
    awaiting_user?: boolean;
    created_at?: number;
    // Unix seconds when a paused, failed, or budget-limited goal stopped. Zero while the clock runs.
    stopped_at?: number;
    // Seconds the clock was already held. Subtracted so continue does not jump the clock.
    clock_hold_seconds?: number;
};

export type GoalBarLabel =
    | "planning"
    | "executing"
    | "verifying"
    | "waiting"
    | "paused"
    | "paused-notool"
    | "paused-remote"
    | "budget"
    | "failed";

export type GoalBarView = {
    visible: boolean;
    running: boolean;
    label: GoalBarLabel;
    reason: string;
    objective: string;
    turns: string;
};

function goalText(value: unknown): string {
    return String(value ?? "").trim();
}

function goalCount(value: unknown): number {
    const parsed = typeof value === "number" ? value : Number(goalText(value));
    if (!Number.isFinite(parsed) || parsed < 0) return 0;
    return Math.trunc(parsed);
}

/** Pause, failure, and a filled budget keep the elapsed time from when the clock stopped. */
export function goalElapsedFrozen(input: GoalBarSnapshot | null | undefined): boolean {
    const status = goalText(input?.status).toLowerCase();
    return status === "paused" || status === "failed" || status === "budget_limited" || status === "complete";
}

/**
 * End of the elapsed interval. A running goal uses now.
 * A paused or finished goal uses stopped_at so the bar does not keep counting.
 */
export function goalElapsedEndMs(input: GoalBarSnapshot | null | undefined, nowMs: number): number {
    if (!goalElapsedFrozen(input)) return nowMs;
    const stopped = Number(input?.stopped_at);
    if (Number.isFinite(stopped) && stopped > 0) return stopped * 1000;
    const created = Number(input?.created_at);
    if (Number.isFinite(created) && created > 0) return created * 1000;
    return nowMs;
}

function goalClockHoldSeconds(input: GoalBarSnapshot | null | undefined): number {
    const hold = Number(input?.clock_hold_seconds);
    if (!Number.isFinite(hold) || hold <= 0) return 0;
    return Math.floor(hold);
}

/** Elapsed label for the composer bar. Held gaps in clock_hold_seconds stay out of the reading. */
export function goalElapsedText(input: GoalBarSnapshot | null | undefined, nowMs: number): string {
    const created = Number(input?.created_at);
    if (!Number.isFinite(created) || created <= 0) return "";
    return formatGoalElapsed(created + goalClockHoldSeconds(input), goalElapsedEndMs(input, nowMs));
}

/** Wall clock since the goal was created, in the Codex `3h 33m 35s` form. Pass the end instant from goalElapsedEndMs. */
export function formatGoalElapsed(createdAtUnix: number, nowMs: number): string {
    if (!Number.isFinite(createdAtUnix) || createdAtUnix <= 0 || !Number.isFinite(nowMs)) return "";
    const seconds = Math.max(0, Math.floor(nowMs / 1000 - createdAtUnix));
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    const rest = seconds % 60;
    if (hours > 0) return `${hours}h ${minutes}m ${rest}s`;
    if (minutes > 0) return `${minutes}m ${rest}s`;
    return `${rest}s`;
}

function firstLine(text: string): string {
    return text.split(/\r?\n/).map(part => part.trim()).find(Boolean) || "";
}

function pausedLabel(summary: string): GoalBarLabel {
    const text = summary.toLowerCase();
    if (text.includes("no tool") || text.includes("auto-paused") || summary.includes("没有工具") || summary.includes("无工具")) {
        return "paused-notool";
    }
    if (text.includes("ssh") || summary.includes("远程")) {
        return "paused-remote";
    }
    return "paused";
}

/**
 * Whether a running goal should drive the composer into its busy state.
 * A waiting goal keeps the composer idle so the user can answer the question;
 * paused, failed, budget-limited, and finished goals release the composer.
 * This also covers the gaps between continuation turns, where no round is
 * streaming but the goal is still running.
 */
export function goalDrivesComposerBusy(input: GoalBarSnapshot | null | undefined): boolean {
    if (!input || input.awaiting_user === true) return false;
    const view = goalBarView(input);
    return view.visible && view.running;
}

/**
 * Whether the session currently owns a non-terminal goal (`active` or `paused`).
 * The backend refuses `/goal <new objective>` while a non-terminal goal exists,
 * so a queued `/goal` create command must wait until the current goal reaches a
 * terminal state (`complete`, `failed`, `budget_limited`) or is cleared.
 */
export function goalBlocksNewGoalCreate(input: GoalBarSnapshot | null | undefined): boolean {
    if (!input || input.visible === false) return false;
    const status = goalText(input.status).toLowerCase();
    if (status !== "active" && status !== "paused") return false;
    return !!(goalText(input.objective) || goalText(input.goal_id));
}

/** What the composer goal bar shows. The transcript checklist is a separate card. */
export function goalBarView(input: GoalBarSnapshot | null | undefined): GoalBarView {
    const empty: GoalBarView = { visible: false, running: false, label: "paused", reason: "", objective: "", turns: "" };
    if (!input || input.visible === false) return empty;
    const status = goalText(input.status).toLowerCase();
    if (!status || status === "cleared" || status === "complete") return empty;
    const objective = goalText(input.objective);
    const goalID = goalText(input.goal_id);
    if (!objective && !goalID) return empty;
    const summary = goalText(input.summary);
    // Only an active goal can be waiting for a reply. A paused goal whose
    // previous turn left an awaiting_user flag must still read as paused.
    const awaiting = status === "active" && input.awaiting_user === true;
    // Waiting for a reply is still an active goal. Pause must stay available.
    // Continue is only for a goal that has already stopped.
    const running = status === "active";
    let label: GoalBarLabel = "paused";
    let reason = "";
    if (awaiting) {
        label = "waiting";
    } else if (status === "active") {
        const phase = goalText(input.phase).toLowerCase();
        // The verifying phase is not the plan phase: the host is measuring
        // the acceptance criteria, not splitting the task.
        label = phase === "execute" ? "executing" : phase === "verify" ? "verifying" : "planning";
    } else if (status === "budget_limited") {
        label = "budget";
        reason = firstLine(summary);
    } else if (status === "failed") {
        label = "failed";
        reason = firstLine(summary);
    } else {
        label = pausedLabel(summary);
        reason = firstLine(summary);
    }
    const maxTurns = goalCount(input.max_turns);
    const turns = maxTurns > 0 ? `${goalCount(input.turns_used)}/${maxTurns}` : "";
    return { visible: true, running, label, reason, objective, turns };
}

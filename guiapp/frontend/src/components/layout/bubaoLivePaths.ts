import { expertTaskIsLiveInMap, liveExpertTaskPaths } from '../../utils/latexTemplates';
import {
    isLiveRunningTaskRow,
    liveRunningRowContext,
    type LiveRunningRowSignals,
    type TaskManagementItem,
} from './SidebarTaskManagement';

/** Project paths whose task row is executing right now.
 * A durable "running" word and leftover has_output do not count: those are
 * what made a still-running steward task look finished. Hidden rows stay in
 * the list so a live run the sidebar has folded away is still protected. */
export function bubaoLiveProjectPaths(
    tasks: readonly TaskManagementItem[] | null | undefined,
    signals?: LiveRunningRowSignals | null,
): string[] {
    const rows = tasks || [];
    const liveExpert = liveExpertTaskPaths(rows as TaskManagementItem[]);
    const ctx = {
        ...liveRunningRowContext(signals),
        isLiveExpertTask: (task: TaskManagementItem) => expertTaskIsLiveInMap(task, liveExpert),
    };
    const out: string[] = [];
    for (const task of rows) {
        if (!task?.project_path) continue;
        if (!isLiveRunningTaskRow(task, ctx)) continue;
        out.push(task.project_path);
    }
    return out;
}

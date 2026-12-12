import { ListPassthroughCommands, ListScheduledTasks } from '../../wailsjs/go/main/App';
import { countPassthroughCommands, countVisibleScheduledTasks } from '../components/layout/backgroundTaskCount';

type BoundCount = () => Promise<unknown>;

function boundCount(name: string): BoundCount | null {
    const app = (window as Window & {
        go?: { main?: { App?: Record<string, unknown> } };
    }).go?.main?.App;
    const fn = app?.[name];
    return typeof fn === 'function' ? (fn as BoundCount) : null;
}

function asCount(value: unknown): number {
    const n = typeof value === 'number' ? value : Number(value);
    if (!Number.isFinite(n) || n < 0) return 0;
    return Math.floor(n);
}

// The sidebar badge only needs a number. The bound methods walk the in-memory
// rows and the command cache. An older binary has no such method, so the
// badge falls back to the full lists and counts them the same way.
export async function fetchVisibleScheduledTaskCount(): Promise<number> {
    const direct = boundCount('CountVisibleScheduledTasks');
    if (direct) return asCount(await direct());
    return countVisibleScheduledTasks(await ListScheduledTasks());
}

export async function fetchPassthroughCommandCount(): Promise<number> {
    const direct = boundCount('CountPassthroughCommands');
    if (direct) return asCount(await direct());
    return countPassthroughCommands(await ListPassthroughCommands());
}

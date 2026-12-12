import { afterEach, describe, expect, it, vi } from 'vitest';
import { ListPassthroughCommands, ListScheduledTasks } from '../../../wailsjs/go/main/App';
import { fetchPassthroughCommandCount, fetchVisibleScheduledTaskCount } from '../sidebarWorkCounts';

vi.mock('../../../wailsjs/go/main/App', () => ({
    ListScheduledTasks: vi.fn(),
    ListPassthroughCommands: vi.fn(),
}));

function bindCount(name: string, fn: (() => Promise<unknown>) | undefined) {
    const host = window as Window & { go?: { main?: { App?: Record<string, unknown> } } };
    host.go = host.go || {};
    host.go.main = host.go.main || {};
    host.go.main.App = host.go.main.App || {};
    if (fn) host.go.main.App[name] = fn;
    else delete host.go.main.App[name];
}

afterEach(() => {
    bindCount('CountVisibleScheduledTasks', undefined);
    bindCount('CountPassthroughCommands', undefined);
    vi.mocked(ListScheduledTasks).mockReset();
    vi.mocked(ListPassthroughCommands).mockReset();
});

describe('sidebar work counts', () => {
    it('asks the bound scheduled-task count and does not pull the task bodies', async () => {
        bindCount('CountVisibleScheduledTasks', async () => 3);
        await expect(fetchVisibleScheduledTaskCount()).resolves.toBe(3);
        expect(ListScheduledTasks).not.toHaveBeenCalled();
    });

    it('counts the full scheduled-task list when the binary has no count method', async () => {
        vi.mocked(ListScheduledTasks).mockResolvedValue([
            { status: 'active' },
            { status: 'paused' },
            { status: 'Expired' },
        ] as never);
        await expect(fetchVisibleScheduledTaskCount()).resolves.toBe(2);
    });

    it('asks the bound passthrough count and does not pull command bodies', async () => {
        bindCount('CountPassthroughCommands', async () => 4);
        await expect(fetchPassthroughCommandCount()).resolves.toBe(4);
        expect(ListPassthroughCommands).not.toHaveBeenCalled();
    });

    it('counts every passthrough command when the binary has no count method', async () => {
        vi.mocked(ListPassthroughCommands).mockResolvedValue([{ name: 'a' }, { name: 'b' }] as never);
        await expect(fetchPassthroughCommandCount()).resolves.toBe(2);
    });

    it('treats a non-numeric bound result as zero', async () => {
        bindCount('CountVisibleScheduledTasks', async () => 'nope');
        await expect(fetchVisibleScheduledTaskCount()).resolves.toBe(0);
    });
});

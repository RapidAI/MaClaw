// @vitest-environment jsdom
// 板面右侧的定时任务段：ListScheduledTasks 快照渲染、暂停/恢复/删除
// 三个动作走各自的绑定，删除要先过确认框，搜索框也能筛定时任务。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { DialogProvider } from '../../CustomDialog';
import { BubaoBoardPanel } from '../BubaoBoardPanel';
import { resetBubaoSchedulesForTests } from '../bubaoSchedules';

const { listScheduledTasksMock, pauseScheduledTaskMock, resumeScheduledTaskMock, deleteScheduledTaskMock, eventsOnMock } = vi.hoisted(() => ({
    listScheduledTasksMock: vi.fn(),
    pauseScheduledTaskMock: vi.fn(),
    resumeScheduledTaskMock: vi.fn(),
    deleteScheduledTaskMock: vi.fn(),
    eventsOnMock: vi.fn((..._args: unknown[]) => vi.fn()),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    ListScheduledTasks: (...args: unknown[]) => listScheduledTasksMock(...args),
    PauseScheduledTask: (...args: unknown[]) => pauseScheduledTaskMock(...args),
    ResumeScheduledTask: (...args: unknown[]) => resumeScheduledTaskMock(...args),
    DeleteScheduledTask: (...args: unknown[]) => deleteScheduledTaskMock(...args),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (...args: unknown[]) => eventsOnMock(...args),
    EventsOff: vi.fn(),
}));

interface WireRow {
    id: string;
    name: string;
    action?: string;
    hour: number;
    minute: number;
    day_of_week?: number;
    day_of_month?: number;
    interval_minutes?: number;
    start_date?: string;
    end_date?: string;
    task_type?: string;
    status: string;
    next_run_at?: string | null;
    run_count?: number;
}

function wireRow(over: Partial<WireRow> & Pick<WireRow, 'id' | 'name' | 'hour' | 'minute' | 'status'>): WireRow {
    return {
        action: over.name,
        day_of_week: -1,
        day_of_month: -1,
        interval_minutes: 0,
        task_type: 'process',
        next_run_at: null,
        run_count: 0,
        ...over,
    };
}

function renderBoard(rows: Parameters<typeof BubaoBoardPanel>[0]['rows'] = []) {
    return render(
        <DialogProvider>
            <BubaoBoardPanel lang="zh" rows={rows} onActivate={() => {}} onRemove={() => {}} />
        </DialogProvider>,
    );
}

describe('布宝工作台 定时任务段', () => {
    beforeEach(() => {
        resetBubaoSchedulesForTests();
        eventsOnMock.mockClear();
        listScheduledTasksMock.mockReset();
        pauseScheduledTaskMock.mockReset();
        resumeScheduledTaskMock.mockReset();
        deleteScheduledTaskMock.mockReset();
    });

    afterEach(() => {
        cleanup();
        vi.useRealTimers();
    });

    it('lists the scheduler rows with their cadence, next run, and status', async () => {
        listScheduledTasksMock.mockResolvedValue([
            wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'active', next_run_at: '2026-12-07T19:40:00+08:00' }),
            wireRow({ id: 's2', name: '整理周报', hour: 8, minute: 30, status: 'paused' }),
        ]);
        renderBoard();
        await waitFor(() => expect(screen.getAllByTestId('bubao-schedule').length).toBe(2));
        const section = screen.getByTestId('bubao-schedule-section');
        expect(section.textContent).toContain('定时任务');
        const rows = screen.getAllByTestId('bubao-schedule');
        expect(rows.length).toBe(2);
        expect(rows[0].getAttribute('data-when')).toBe('每10分钟');
        expect(rows[0].getAttribute('data-next')).toContain('下次');
        expect(rows[0].textContent).toContain('待处理');
        // 钟点式行读出 每天 08:30，暂停行读出 已暂停。
        expect(rows[1].getAttribute('data-when')).toBe('每天 08:30');
        expect(rows[1].textContent).toContain('已暂停');
    });

    it('puts the whole schedule on the row tooltip: name, action, cadence, next run', async () => {
        listScheduledTasksMock.mockResolvedValue([
            wireRow({
                id: 's9',
                name: '每10分盯一次进度',
                action: '查询北京天气并汇报',
                hour: 5,
                minute: 44,
                interval_minutes: 10,
                status: 'active',
                next_run_at: '2026-12-08T05:44:00+08:00',
            }),
        ]);
        renderBoard();
        await waitFor(() => expect(screen.getAllByTestId('bubao-schedule').length).toBe(1));
        const row = screen.getByTestId('bubao-schedule');
        const tip = row.getAttribute('title') || '';
        // 截掉的名字给全：这是这条 tooltip 存在的理由。
        expect(tip).toContain('每10分盯一次进度');
        // 平时不显示的动作也在。
        expect(tip).toContain('查询北京天气并汇报');
        // 行上显示的频率和下次执行原样出现在 tooltip 里 —— 对着行自己的
        // data-* 断言，不把断言钉死在测试机的时区上。
        expect(tip).toContain(row.getAttribute('data-when') || 'data-when missing');
        expect(tip).toContain(row.getAttribute('data-next') || 'data-next missing');
        expect(row.getAttribute('data-when')).toContain('每10分钟');
        // 三个 span 不再各带局部 title，免得盖住行级 tooltip。
        expect(row.querySelector('.bubao-sched__name')?.getAttribute('title')).toBeNull();
        expect(row.querySelector('.bubao-sched__when')?.getAttribute('title')).toBeNull();
    });

    it('stays hidden while the scheduler has no local rows', () => {
        listScheduledTasksMock.mockResolvedValue([]);
        renderBoard();
        expect(screen.queryByTestId('bubao-schedule-section')).toBeNull();
    });

    it('pauses an active row through the scheduler and refreshes', async () => {
        listScheduledTasksMock
            .mockResolvedValueOnce([
                wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'active' }),
            ])
            .mockResolvedValue([
                wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'paused' }),
            ]);
        renderBoard();
        await waitFor(() => expect(screen.getAllByTestId('bubao-schedule').length).toBe(1));
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-schedule-pause'));
        });
        expect(pauseScheduledTaskMock).toHaveBeenCalledWith('s1');
        // refresh 的快照回来说了 已暂停，行就跟着改成 已暂停。
        await waitFor(() => expect(screen.getByTestId('bubao-schedule').getAttribute('data-status')).toBe('已暂停'));
    });

    it('resumes a paused row through the scheduler', async () => {
        listScheduledTasksMock
            .mockResolvedValueOnce([
                wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'paused' }),
            ])
            .mockResolvedValue([
                wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'active' }),
            ]);
        renderBoard();
        await waitFor(() => expect(screen.getAllByTestId('bubao-schedule').length).toBe(1));
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-schedule-pause'));
        });
        expect(resumeScheduledTaskMock).toHaveBeenCalledWith('s1');
        expect(pauseScheduledTaskMock).not.toHaveBeenCalled();
    });

    it('deletes only after the confirm dialog says yes', async () => {
        listScheduledTasksMock
            .mockResolvedValueOnce([
                wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'active' }),
            ])
            .mockResolvedValue([]);
        renderBoard();
        await waitFor(() => expect(screen.getAllByTestId('bubao-schedule').length).toBe(1));
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-schedule-delete'));
        });
        // 确认框先问；取消时调度器不能收到删除。
        expect(deleteScheduledTaskMock).not.toHaveBeenCalled();
        const dialog = screen.getByRole('dialog');
        expect(dialog.textContent).toContain('删除定时任务');
        // DialogProvider 在测试里默认英文文案：按 footer 的类名找按钮。
        const footer = dialog.querySelector('.custom-dialog__footer');
        if (!footer) throw new Error('schedule delete dialog footer missing');
        const [cancelBtn] = Array.from(footer.querySelectorAll('button'));
        expect(cancelBtn.textContent).toBe('Cancel');
        // 对话框的 resolve 是微任务：点击要进 act 冲刷，后面的 await 才走得完。
        await act(async () => {
            fireEvent.click(cancelBtn);
        });
        expect(deleteScheduledTaskMock).not.toHaveBeenCalled();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-schedule-delete'));
        });
        const reopened = screen.getByRole('dialog');
        const dangerBtn = reopened.querySelector('.custom-dialog__footer button.btn-danger');
        if (!dangerBtn) throw new Error('schedule delete dialog danger button missing');
        await act(async () => {
            fireEvent.click(dangerBtn);
        });
        expect(deleteScheduledTaskMock).toHaveBeenCalledWith('s1');
    });

    it('narrow both board rows and schedules by the search field', async () => {
        listScheduledTasksMock.mockResolvedValue([
            wireRow({ id: 's1', name: '列下进行中的任务状态', hour: 0, minute: 0, interval_minutes: 10, status: 'active' }),
            wireRow({ id: 's2', name: '整理周报', hour: 8, minute: 30, status: 'active' }),
        ]);
        renderBoard([
            {
                id: 'a', name: '知识库同步', goal: '同步知识库', status: '进行中', recency: Date.now(),
                hostAuthored: false, referenceFiles: [], projectPath: 'D:/work/tasks/kb',
            },
        ]);
        await waitFor(() => expect(screen.getAllByTestId('bubao-schedule').length).toBe(2));
        fireEvent.click(screen.getByTestId('bubao-board-search'));
        fireEvent.change(screen.getByTestId('bubao-board-search-input'), { target: { value: '周报' } });
        await waitFor(() => {
            const rows = screen.getAllByTestId('bubao-schedule');
            expect(rows.length).toBe(1);
            expect(rows[0].getAttribute('data-id')).toBe('s2');
        });
        expect(screen.queryAllByTestId('bubao-card').length).toBe(0);
    });
});

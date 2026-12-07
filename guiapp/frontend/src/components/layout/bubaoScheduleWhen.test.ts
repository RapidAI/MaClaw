// bubaoScheduleWhen 的形状契约：板面「定时任务」段与 Go 调度器的
// FormatSchedule 用同一套口径 —— 间隔 cadence 的星期/几号附在后面（不再
// 加「每」），时钟 cadence 的星期挂在前面（加「每」），落点在间隔网格上
// 的锚点不显示。改这里先对 corelib/scheduler/task.go 的 FormatSchedule。

import { describe, expect, it } from 'vitest';
import { bubaoScheduleWhen, type BubaoScheduleRow } from './bubaoSchedules';

const ZH = 'zh-Hans';

function row(overrides: Partial<BubaoScheduleRow>): BubaoScheduleRow {
    return {
        id: 's1',
        name: '每日提醒',
        action: 'remind',
        hour: 8,
        minute: 30,
        dayOfWeek: -1,
        dayOfMonth: 0,
        intervalMinutes: 0,
        startDate: '',
        endDate: '',
        taskType: '',
        status: 'active',
        nextRunAt: null,
        lastRunAt: null,
        runCount: 0,
        ...overrides,
    // Partial 覆盖在 TS 里把必填的 null 字段拉宽成可选；底座本身就是完整的
    // BubaoScheduleRow，这里收窄回来。
    } as BubaoScheduleRow;
}

describe('bubaoScheduleWhen', () => {
    it('间隔行的星期/几号附在 cadence 后面，不再加「每」', () => {
        expect(bubaoScheduleWhen(row({ intervalMinutes: 10, dayOfMonth: 5 }), ZH)).toBe('每10分钟 每月5号');
        expect(bubaoScheduleWhen(row({ intervalMinutes: 10, dayOfWeek: 1 }), ZH)).toBe('每10分钟 周一');
        // Go FormatSchedule 的 day 段：几号和星期都在时按顺序拼接。
        expect(bubaoScheduleWhen(row({ intervalMinutes: 10, dayOfMonth: 5, dayOfWeek: 1 }), ZH)).toBe('每10分钟 每月5号 周一');
    });

    it('落点不在间隔网格上的锚点要写出来，day 仍附在后面', () => {
        // 08:30 不在每 7 分钟的网格上。
        expect(bubaoScheduleWhen(row({ intervalMinutes: 7, dayOfMonth: 5 }), ZH)).toBe('每7分钟（从 08:30 起） 每月5号');
    });

    it('整天的间隔是网格本身，锚点不显示', () => {
        // 与 Go FormatInterval 同口径：天数保留数字（每1天）。
        expect(bubaoScheduleWhen(row({ intervalMinutes: 1440 }), ZH)).toBe('每1天');
    });

    it('时钟行的星期挂在前面，带「每」', () => {
        expect(bubaoScheduleWhen(row({ dayOfWeek: 1 }), ZH)).toBe('每周一 08:30');
        expect(bubaoScheduleWhen(row({ dayOfWeek: 1 }), 'zh-Hant')).toBe('每週一 08:30');
        expect(bubaoScheduleWhen(row({ dayOfMonth: 5 }), ZH)).toBe('每月5号 08:30');
    });

    it('一次性排期写明仅一次', () => {
        expect(bubaoScheduleWhen(row({ startDate: '2026-12-07', endDate: '2026-12-07', hour: 9, minute: 0 }), ZH))
            .toBe('2026-12-07 09:00（仅一次）');
    });

    it('没有星期没有几号，就是每天', () => {
        expect(bubaoScheduleWhen(row({}), ZH)).toBe('每天 08:30');
    });
});

// 布宝的排期意图：间隔式定时（每10分钟）必须落在 schedule 里，而不是
// 被当成一次性任务建出去 —— 2026-12-07 的真实事故：每10分钟列下进行中
// 任务状态 → 起了一个立刻跑完的普通任务。钟点式（每天 8:30）行为不变。

import { describe, expect, it } from 'vitest';
import {
    commitStewardPlan,
    parseIntervalMinutes,
    planStewardTurn,
    resetStewardForTests,
    scheduleCadenceText,
    stewardIntervalText,
} from '../bubaoSteward';

describe('布宝排期：间隔式定时', () => {
    it('reads 每10分钟 as a schedule with a 10-minute gap', () => {
        expect(parseIntervalMinutes('每10分钟列了下进行中的任务状态')).toBe(10);
        expect(parseIntervalMinutes('每隔30分钟提醒一次')).toBe(30);
        expect(parseIntervalMinutes('每小时列下任务状态')).toBe(60);
        expect(parseIntervalMinutes('每2小时同步一次')).toBe(120);
        expect(parseIntervalMinutes('每半小时看一眼')).toBe(30);
        expect(parseIntervalMinutes('每3天清理一次缓存')).toBe(4320);
        expect(parseIntervalMinutes('every 15 minutes check the queue')).toBe(15);
        expect(parseIntervalMinutes('every 2 hours')).toBe(120);
        expect(parseIntervalMinutes('every hour')).toBe(60);
        // 不足一分钟的间隔落在分钟网格上；超出一周的数字是散文，不是排期。
        expect(parseIntervalMinutes('每30秒')).toBe(1);
        expect(parseIntervalMinutes('每100天')).toBeUndefined();
        expect(parseIntervalMinutes('整理周报')).toBeUndefined();
    });

    it('plans 每10分钟列了下进行中的任务状态 as a schedule, not a task', () => {
        const plan = planStewardTurn('每10分钟列了下进行中的任务状态', [], [], 'zh');
        expect(plan.kind).toBe('schedule');
        expect(plan.intervalMinutes).toBe(10);
        expect(plan.hour).toBeUndefined();
        expect(plan.minute).toBeUndefined();
        // 回复说出间隔，也说这是排好了的定时，不是立刻跑的任务。
        expect(plan.reply).toContain('每10分钟');
        expect(plan.reply).toContain('排好了');
        expect(plan.reply).not.toContain('事项');
        // 间隔进事实清单：改写模型必须原样带上它。
        expect(plan.facts?.schedule).toBe('每10分钟');
        expect(plan.facts?.required).toContain('每10分钟');
    });

    it('keeps the clock schedule unchanged', () => {
        const plan = planStewardTurn('每天 8:30 整理周报');
        expect(plan.kind).toBe('schedule');
        expect(plan.hour).toBe(8);
        expect(plan.minute).toBe(30);
        expect(plan.intervalMinutes).toBeUndefined();
        expect(plan.reply).toContain('8:30');
    });

    it('combines a clock anchor with an interval cadence', () => {
        const plan = planStewardTurn('每天8:30每30分钟检查一次');
        expect(plan.hour).toBe(8);
        expect(plan.minute).toBe(30);
        expect(plan.intervalMinutes).toBe(30);
        // 8:30 lands on the 30-minute grid, so the anchor adds nothing.
        expect(scheduleCadenceText(plan.hour, plan.minute, plan.intervalMinutes, 'zh')).toBe('每30分钟');
        // An off-grid anchor is the one case that names its starting clock.
        expect(scheduleCadenceText(8, 31, 30, 'zh')).toBe('每30分钟（从 8:31 起）');
    });

    it('commits an interval schedule onto the board', () => {
        resetStewardForTests();
        const plan = planStewardTurn('每10分钟列了下进行中的任务状态');
        const result = commitStewardPlan(plan, { confirmed: true });
        expect(result.effects).toEqual(['schedule']);
        expect(result.task?.status).toBe('待处理');
    });

    it('still asks for a time when neither a clock nor an interval is named', () => {
        const plan = planStewardTurn('每天整理周报', [], [], 'zh');
        expect(plan.kind).toBe('schedule');
        expect(plan.intervalMinutes).toBeUndefined();
        expect(plan.reply).toContain('具体时间');
    });

    it('does not mistake other 每 sentences for schedules', () => {
        expect(planStewardTurn('第10次尝试还是失败').kind).toBe('create_task');
        expect(planStewardTurn('优化代码').kind).toBe('create_task');
    });

    it('names the interval the way the schedule panel does', () => {
        expect(stewardIntervalText(10, 'zh')).toBe('每10分钟');
        expect(stewardIntervalText(60, 'zh')).toBe('每小时');
        expect(stewardIntervalText(90, 'zh')).toBe('每90分钟');
        expect(stewardIntervalText(1440, 'zh')).toBe('每1天');
        expect(stewardIntervalText(2880, 'zh')).toBe('每2天');
        expect(stewardIntervalText(10, 'en')).toBe('every 10 min');
    });
});

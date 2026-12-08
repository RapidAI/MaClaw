// 布宝的话不能是模板。
//
// 2026-12-08 的截图：模型还没回话时落屏的那句是「这件事我交给一个任务去做，
// 做完会回到这块面板上」；模型回话之后，同一件事说了两遍，句句一样（「任务
// 已经在您本机建好……我这边盯着它跑完。」）。
//
// 宿主那句是模型的话来之前用户唯一看到的东西，也是模型失败时留下的那一句：
// 它必须点名用户交待的那件事。两件事不同，说的话就该不同。

import { describe, expect, it } from 'vitest';
import { planStewardTurn, resetStewardForTests } from '../bubaoSteward';

describe('布宝的回话：不是模板', () => {
    it('names the work instead of saying 「这件事」', () => {
        resetStewardForTests();
        const plan = planStewardTurn('北京天气，生成pdf', [], [], 'zh');
        expect(plan.kind).toBe('create_task');
        expect(plan.reply).toContain('北京天气，生成pdf');
        expect(plan.reply).not.toContain('这件事');
        expect(plan.reply).not.toContain('回到这块面板');
        expect(plan.reply).not.toContain('事项');
        // 管家跟主人说话，不写公文。
        expect(plan.reply).not.toContain('您');
        expect(plan.reply).toContain('任务');
    });

    it('says something different for different work', () => {
        resetStewardForTests();
        const weather = planStewardTurn('北京天气，生成pdf', [], [], 'zh').reply;
        const game = planStewardTurn('开发一个贪吃蛇游戏', [], [], 'zh').reply;
        expect(weather).not.toBe(game);
        expect(game).toContain('开发一个贪吃蛇游戏');
    });

    it('names the work in a schedule reply and keeps the cadence', () => {
        resetStewardForTests();
        const plan = planStewardTurn('每10分钟汇报一下任务状态。', [], [], 'zh');
        expect(plan.kind).toBe('schedule');
        expect(plan.reply).toContain('每10分钟');
        expect(plan.reply).toContain('排好了');
        expect(plan.reply).not.toContain('这项任务');
        expect(plan.reply).not.toContain('这件事');
        expect(plan.reply).not.toContain('事项');
    });

    it('keeps a clock schedule on its own clock', () => {
        resetStewardForTests();
        const plan = planStewardTurn('每天 8:30 整理周报', [], [], 'zh');
        expect(plan.kind).toBe('schedule');
        expect(plan.reply).toContain('8:30');
        expect(plan.reply).toContain('整理周报');
        expect(plan.reply).not.toContain('这项任务');
    });

    it('speaks the traditional locale in the traditional voice', () => {
        resetStewardForTests();
        const plan = planStewardTurn('北京天气，生成pdf', [], [], 'zh-Hant');
        expect(plan.reply).toContain('北京天气，生成pdf');
        expect(plan.reply).not.toContain('這件事');
        expect(plan.reply).toContain('任務');
    });

    it('speaks English in English', () => {
        resetStewardForTests();
        const plan = planStewardTurn('build a snake game', [], [], 'en');
        expect(plan.reply).toContain('build a snake game');
        expect(plan.reply).not.toContain('这件事');
    });
});

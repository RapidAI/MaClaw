import { beforeEach, describe, expect, it } from 'vitest';
import {
    applyStewardTaskStatus,
    commitStewardPlan,
    getStewardTasks,
    noteStewardCatalog,
    planStewardTurn,
    resetStewardForTests,
    stewardReplyIsComposable,
} from '../bubaoSteward';

// 布宝的状态问句。
//
// 「刚才的北京天气任务怎样了？」是在问已经在跑的事，不是又一件新活。
// 钉住三件事：这类问句不再落进 create_task 的模板套话（好，这件事我交给
// 一个任务去做……），更不能另开一个「调查任务」跑半天再答错；应答来自
// 布宝已经知道的状态 —— 板面是进程内的，重启后回落到持久任务列表；不追加
// 任何板面行，也不交给改写模型。

describe('布宝的状态问句', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('状态问句是 status_query，不是新活', () => {
        expect(planStewardTurn('刚才的北京天气任务怎么样了').kind).toBe('status_query');
        // 截图原句：怎样了 + 全角问号。
        expect(planStewardTurn('刚才的北京天气任务怎样了？').kind).toBe('status_query');
        expect(planStewardTurn('任务进展如何').kind).toBe('status_query');
        expect(planStewardTurn('北京天气任务做完了吗').kind).toBe('status_query');
        expect(planStewardTurn('how is the weather task going').kind).toBe('status_query');
    });

    it('真正的新活不被状态词吃掉', () => {
        expect(planStewardTurn('帮我做个任务查上海天气').kind).toBe('create_task');
        expect(planStewardTurn('查一下北京天气').kind).toBe('create_task');
        expect(planStewardTurn('暂停这个任务').kind).toBe('pause');
    });

    it('应答来自板面：说出任务名和真实状态', () => {
        const created = commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        expect(created.task).toBeTruthy();
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('北京天气');
        expect(turn.reply).toContain('还在做');
    });

    it('已完成的任务说已完成', () => {
        const created = commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        applyStewardTaskStatus(created.task!.id, '已完成');
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('已经完成');
    });

    it('重启后板面为空：回落到持久任务列表', () => {
        noteStewardCatalog([
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('北京天气');
        expect(turn.reply).toContain('已经完成');
    });

    it('任务列表里还在跑的任务说还在做', () => {
        noteStewardCatalog([
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'running' },
        ], ['D:/tasks/weather']);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('还在做');
    });

    it('任务列表里的取消行说已取消', () => {
        noteStewardCatalog([
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'cancelled' },
        ]);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('已经取消');
    });

    it('没有点名时回落到最近活动的任务', () => {
        noteStewardCatalog([
            { name: '查上海天气', project_path: 'D:/tasks/sh', status: 'completed', last_activity: '2026-12-08T03:00:00+08:00' },
            { name: '写周报', project_path: 'D:/tasks/report', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才的任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('写周报');
    });

    it('状态问句不追加板面行、不建任务', () => {
        commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        const before = getStewardTasks().length;
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        const committed = commitStewardPlan(turn, { confirmed: true });
        expect(committed.effects).toEqual([]);
        expect(committed.task).toBeNull();
        expect(getStewardTasks().length).toBe(before);
    });

    it('板面和任务列表里都没有时，实话实说', () => {
        const turn = planStewardTurn('刚才的PPT任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('PPT');
        expect(turn.reply).toContain('我这边没有');
    });

    it('状态应答保持宿主原句，不交给改写模型', () => {
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(stewardReplyIsComposable(turn)).toBe(false);
    });

    it('反查取名字最贴近问话的任务：调查任务抢不走', () => {
        // 旧路径会把问题本身开成一个任务（名字就是整句问话）。它也包含
        // 「北京天气」，但最贴近「北京天气」的是真正的天气任务。
        noteStewardCatalog([
            { name: '刚才的北京天气任务怎样了？', project_path: 'D:/tasks/investigate', status: 'completed', last_activity: '2026-12-08T05:00:00+08:00' },
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('查北京天气');
        expect(turn.reply).not.toContain('任务怎样了？」');
    });

    it('英文问句剥不出垃圾名：回落到最近的任务', () => {
        noteStewardCatalog([
            { name: 'weather check', project_path: 'D:/tasks/weather', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn("what's the status of the weather task", [], [], 'en');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).not.toContain('what');
        expect(turn.reply).toContain('weather check');
    });

    it('剥名残余的句子语法不当名字：回落到最近的任务', () => {
        noteStewardCatalog([
            { name: '查上海天气', project_path: 'D:/tasks/sh', status: 'completed', last_activity: '2026-12-08T03:00:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才交代的任务怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        // 「交代的」是语法残余，不能写进答复。
        expect(turn.reply).not.toContain('交代的');
        expect(turn.reply).toContain('查上海天气');
    });

    it('英文问句剥不出垃圾名：回落到最近的任务', () => {
        commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        const turn = planStewardTurn('北京天气任务怎么样了，顺便把上海也查了');
        expect(turn.kind).toBe('create_task');
    });
});

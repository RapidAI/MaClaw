// 板面问句的三个家族：事族问句、并列话题、删除目标。
//
// 用户在这几轮里报的三件事：
//   - 「还有跟天气有关的事吗」「有哪些天气相关的事」被当成新活，板面上多出
//     一条名字就是问句本身的垃圾任务；
//   - 「把几个任务删掉」被当成件数问句（删除意图不认「删掉」）；
//   - 「北京和上海的天气任务有几个」只数到北京那一半。
// 加上用户自己挑的口径：「跟我说要安排的事」= 念板面上已有的待办/排期那几件。
//
// 钉住：问句不建任务；并列的话题每一半都算数；答复、确认框和真删的是同一件；
// 「要安排的事」按板面自己的清单回答。

import { beforeEach, describe, expect, it } from 'vitest';
import {
    commitStewardPlan,
    getStewardTasks,
    noteResumedTasks,
    planStewardTurn,
    resetStewardForTests,
    statusListTopic,
    stewardCensusRowHit,
    stewardListAsk,
    stewardListHit,
    stewardPendingListReply,
} from '../bubaoSteward';

describe('板面问句：事族、并列与删除', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('「还有…的事」是清单问句，不是新活', () => {
        expect(planStewardTurn('还有跟天气有关的事吗').kind).toBe('status_list');
        expect(planStewardTurn('还有跟天气有关的事').kind).toBe('status_list');
        expect(planStewardTurn('有哪些天气相关的事').kind).toBe('status_list');
        expect(planStewardTurn('还有别的任务吗').kind).toBe('status_list');
    });

    it('事族问句剥出的是那一类事', () => {
        expect(statusListTopic('还有跟天气有关的事吗')).toBe('天气');
        expect(statusListTopic('有哪些天气相关的事')).toBe('天气');
        expect(statusListTopic('有哪些跟天气有关的事')).toBe('天气');
    });

    it('问句不建任务：不留名字就是问句的垃圾行', () => {
        for (const text of ['还有跟天气有关的事吗', '有哪些天气相关的事', '跟我说要安排的事']) {
            const plan = planStewardTurn(text);
            const committed = commitStewardPlan(plan, { confirmed: true });
            expect(committed.effects).toEqual([]);
            expect(committed.task).toBeNull();
        }
        expect(getStewardTasks()).toEqual([]);
    });

    it('状态问句不被清单问句抢走', () => {
        expect(planStewardTurn('北京天气任务怎么样了？').kind).toBe('status_query');
        expect(planStewardTurn('刚才的北京天气任务怎么样了').kind).toBe('status_query');
        expect(planStewardTurn('天气任务的结果呢？').kind).toBe('status_query');
    });

    it('真的在交待活儿的话仍然是新活', () => {
        expect(planStewardTurn('把待办的事安排一下').kind).toBe('create_task');
        expect(planStewardTurn('帮我做个任务查上海天气').kind).toBe('create_task');
        expect(planStewardTurn('任务清单给我整理一下').kind).toBe('create_task');
    });

    it('并列的话题每一半都算数', () => {
        expect(stewardCensusRowHit('北京和上海的天气', '北京天气查询')).toBe(true);
        expect(stewardCensusRowHit('北京和上海的天气', '上海天气查询')).toBe(true);
        // 问的是北京和上海，不是所有天气。
        expect(stewardCensusRowHit('北京和上海的天气', '广州天气查询')).toBe(false);
        // 并列不是拆词：「跟踪」「和谐」拆开就认不出了。
        expect(stewardListHit('跟踪进度', '跟踪进度整理')).toBe(true);
        expect(stewardListHit('和谐', '和谐项目')).toBe(true);
        // 头一个词的口径没变：「龙芯开发」不认只沾了「开发」的。
        expect(stewardListHit('龙芯开发', '后端开发')).toBe(false);
    });

    it('删除认「删掉」，删的是答复点名的那一件', () => {
        noteResumedTasks([{ name: '北京天气', projectPath: 'D:/tasks/beijing', status: '进行中' }]);
        const plan = planStewardTurn('把几个任务删掉', [], [], 'zh');
        expect(plan.kind).toBe('delete');
        expect(plan.needsConfirm).toBe(true);
        const committed = commitStewardPlan(plan, { confirmed: true });
        expect(committed.effects).toContain('delete');
        const victim = committed.task;
        expect(victim).not.toBeNull();
        // 答复、确认框和真删的是同一件。
        expect(plan.reply).toContain(victim!.name);
        expect(plan.confirmQuestion).toContain(victim!.name);
    });

    it('删除目标在计划里就定下来：用户点头之前板面变了也不改主意', () => {
        noteResumedTasks([{ name: '北京天气', projectPath: 'D:/tasks/beijing', status: '进行中' }]);
        const plan = planStewardTurn('把几个任务删掉', [], [], 'zh');
        // 用户点头之前，板面上多了一件更新的活。
        noteResumedTasks([{ name: '广州天气', projectPath: 'D:/tasks/guangzhou', status: '进行中' }]);
        const committed = commitStewardPlan(plan, { confirmed: true });
        expect(committed.task?.name).toBe('北京天气');
    });

    it('「跟我说要安排的事」按板面自己的待办/排期回答', () => {
        expect(stewardListAsk('跟我说要安排的事').pending).toBe(true);
        expect(stewardListAsk('还有什么要做的事吗').pending).toBe(true);
        expect(stewardListAsk('龙芯开发相关的任务有哪些？').pending).toBe(false);
        expect(planStewardTurn('跟我说要安排的事').kind).toBe('status_list');
        const reply = stewardPendingListReply([
            { name: '写周报', status: '待处理' },
            { name: '每天 08:30 汇总', status: '排期', when: '每天 08:30' },
        ], 'zh');
        expect(reply).toContain('写周报');
        expect(reply).toContain('每天 08:30 汇总');
    });

    it('板面上没有要安排的事就说实话', () => {
        const reply = stewardPendingListReply([], 'zh');
        expect(reply).toContain('没有要安排的事');
    });
});

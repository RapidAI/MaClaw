import { beforeEach, describe, expect, it } from 'vitest';
import {
    attachStewardProjectPath,
    commitStewardPlan,
    getStewardTasks,
    parseStewardReport,
    planStewardTurn,
    resetStewardForTests,
    stewardReportBoardStatus,
    stewardReportNeedsToast,
    stewardReportStatusSentence,
    stewardReportToastText,
    stewardReportTone,
} from '../bubaoSteward';

// 布宝的自我改进。
//
// 两件事要钉住：用户说「改进这个任务」时，布宝要认得出这是改进而不是又一件
// 新活；任务改进过之后，汇报要说清楚改了什么、效果好了，或者试完了改不动、
// 差在哪。

describe('布宝的自我改进', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('「改进这个任务」是改进，不是新活', () => {
        expect(planStewardTurn('改进这个任务').kind).toBe('improve');
        expect(planStewardTurn('再试一次').kind).toBe('improve');
        expect(planStewardTurn('improve this task').kind).toBe('improve');
        // 「优化代码」是一件新活，不能被改进的意思吃掉。
        expect(planStewardTurn('优化代码').kind).toBe('create_task');
        // 暂停还是暂停，改进不抢它的活。
        expect(planStewardTurn('暂停这个任务').kind).toBe('pause');
    });

    it('改进不新造板面行，只认已经存在的那个任务', () => {
        const created = commitStewardPlan(planStewardTurn('安排周报'), { confirmed: false });
        expect(created.task).toBeTruthy();
        attachStewardProjectPath(created.task!.id, 'D:/work/tasks/made');
        const improved = commitStewardPlan(planStewardTurn('改进这个任务'), { confirmed: false });
        expect(improved.effects).toEqual(['improve']);
        // 改进是改进已经在那里的任务：不追加一行。
        expect(improved.task).toBeNull();
        expect(getStewardTasks().length).toBe(1);
    });

    it('改进过之后达标了：汇报说清楚改了什么、效果好了', () => {
        const sentence = stewardReportStatusSentence(
            { name: '性能任务', reason: 'improved', summary: '我把并发调大了' },
            'zh',
        );
        expect(sentence).toContain('效果好了');
        expect(sentence).toContain('我把并发调大了');
        expect(stewardReportBoardStatus('improved')).toBe('已完成');
        expect(stewardReportTone('improved')).toBe('done');
    });

    it('试完了还是不行：诚实说出试了几次、差在哪', () => {
        const sentence = stewardReportStatusSentence(
            { name: '性能任务', reason: 'unimprovable', attempts: 2, gap: '吞吐只到 85%' },
            'zh',
        );
        expect(sentence).toContain('试了 2 次');
        expect(sentence).toContain('吞吐只到 85%');
        expect(stewardReportBoardStatus('unimprovable')).toBe('需要处理');
        expect(stewardReportTone('unimprovable')).toBe('attention');
        // 这种汇报不能悄悄咽下去：用户得知道要去看看。
        expect(stewardReportNeedsToast('unimprovable')).toBe(true);
        const toast = stewardReportToastText({
            projectPath: 'D:/work/tasks/made',
            name: '性能任务',
            reason: 'unimprovable',
            mcpStatus: 'failed',
            text: '吞吐只到 85%',
            runId: 'run-2',
            at: Date.now(),
            key: '',
        }, 'zh');
        expect(toast).toContain('性能任务');
    });

    it('改进中也要说话：这一版没达标、布宝在让它重跑', () => {
        const sentence = stewardReportStatusSentence(
            { name: '性能任务', reason: 'improving', attempts: 1, gap: '吞吐只到 85%', nextStep: '把并发调到 16 再跑一遍' },
            'zh',
        );
        expect(sentence).toContain('还没达标');
        expect(sentence).toContain('吞吐只到 85%');
        expect(sentence).toContain('再改一遍');
        // 接下来做什么说的是布宝下的那条命令，不是裁判写给改完之后的那句。
        expect(sentence).toContain('把并发调到 16 再跑一遍');
        expect(sentence).not.toContain('我把并发调大了');
        // 任务真的在重跑：板面回到「进行中」，语气是过程不是结局。
        expect(stewardReportBoardStatus('improving')).toBe('进行中');
        expect(stewardReportTone('improving')).toBe('running');
        // 不是要人管的事：不用弹提示，终局汇报自己会来。
        expect(stewardReportNeedsToast('improving')).toBe(false);
    });

    it('后端载荷里的「接下来做什么」读得出来', () => {
        const parsed = parseStewardReport({
            project_path: 'D:/work/tasks/made',
            name: '性能任务',
            reason: 'improving',
            mcp_status: 'completed',
            text: '吞吐 85%',
            run_id: 'run-1',
            attempts: 1,
            gap: '吞吐只到 85%',
            next_step: '把并发调到 16 再跑一遍',
        });
        expect(parsed?.nextStep).toBe('把并发调到 16 再跑一遍');
        expect(parsed?.gap).toBe('吞吐只到 85%');
    });

    it('后端载荷里的改进信息读得出来', () => {
        const parsed = parseStewardReport({
            project_path: 'D:/work/tasks/made',
            name: '性能任务',
            reason: 'improved',
            mcp_status: 'completed',
            text: '吞吐 93%',
            run_id: 'run-2',
            attempts: 1,
            summary: '我把并发调大了',
            history: ['我把并发调大了'],
        });
        expect(parsed?.attempts).toBe(1);
        expect(parsed?.summary).toBe('我把并发调大了');
        expect(parsed?.history).toEqual(['我把并发调大了']);
    });
});

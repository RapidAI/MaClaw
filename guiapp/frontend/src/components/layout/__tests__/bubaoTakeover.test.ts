import { describe, expect, it } from 'vitest';
import {
    parseStewardReport,
    stewardReportBoardStatus,
    stewardReportNeedsToast,
    stewardReportStatusSentence,
    stewardReportToastText,
    stewardReportToastType,
    stewardReportTone,
} from '../bubaoSteward';

// 布宝的重试与接管。
//
// 任务失败或停滞，布宝自己重试；次数用完仍然不成，才向用户报告并请用户
// 亲自接管。这一档汇报必须说清楚「试了几次」和「请你接管」——它是用户在
// 这件事上唯一能接手的入口。

describe('布宝的重试与接管', () => {
    it('重试用完了：要人管，板面和语气都得改', () => {
        expect(stewardReportBoardStatus('takeover')).toBe('需要处理');
        expect(stewardReportTone('takeover')).toBe('attention');
        // 接管请求不能悄悄咽下去：用户得知道要去接手。
        expect(stewardReportNeedsToast('takeover')).toBe(true);
        expect(stewardReportToastType('takeover')).toBe('error');
    });

    it('状态句说清楚重试了几次、该谁来接管', () => {
        const sentence = stewardReportStatusSentence(
            { name: '周报任务', reason: 'takeover', attempts: 3 },
            'zh',
        );
        expect(sentence).toContain('周报任务');
        expect(sentence).toContain('3 次');
        expect(sentence).toContain('接管');
    });

    it('提示语把用户叫到任务跟前去', () => {
        const toast = stewardReportToastText({
            projectPath: 'D:/work/tasks/made',
            name: '周报任务',
            reason: 'takeover',
            mcpStatus: 'failed',
            text: '编译失败',
            runId: 'run-3',
            attempts: 3,
            at: Date.now(),
            key: '',
        }, 'zh');
        expect(toast).toContain('周报任务');
        expect(toast).toContain('3 次');
        expect(toast).toContain('接管');
    });

    it('后端载荷里的接管信息读得出来', () => {
        const parsed = parseStewardReport({
            project_path: 'D:/work/tasks/made',
            name: '周报任务',
            reason: 'takeover',
            mcp_status: 'failed',
            text: '编译失败',
            run_id: 'run-3',
            attempts: 3,
            history: ['第一轮', '第二轮'],
        });
        expect(parsed?.reason).toBe('takeover');
        expect(parsed?.attempts).toBe(3);
        expect(parsed?.history).toEqual(['第一轮', '第二轮']);
    });
});

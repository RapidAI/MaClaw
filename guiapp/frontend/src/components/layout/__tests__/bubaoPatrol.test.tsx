// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { BubaoReportCard } from '../BubaoReportCard';
import { BubaoPatrolCard } from '../BubaoPatrolCard';
import {
    acceptStewardReport,
    parseStewardReport,
    resetStewardForTests,
    stewardReportBoardStatus,
    stewardReportNeedsToast,
    stewardReportSentence,
    stewardReportStatusSentence,
    stewardReportTone,
    takeStewardReports,
} from '../bubaoSteward';
import { resetBubaoChatForTests } from '../bubaoChat';

const { patrolConfirmMock } = vi.hoisted(() => ({ patrolConfirmMock: vi.fn() }));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    OpenFileOrShowInFolder: vi.fn(),
    ShowItemInFolder: vi.fn(),
    BubaoPatrolConfirm: (...args: unknown[]) => patrolConfirmMock(...args),
}));

const theme: any = { isDark: false };

function patrolPayload(over: Record<string, unknown> = {}) {
    return {
        project_path: 'bubao://patrol',
        name: '布宝巡场',
        reason: 'patrol',
        mcp_status: 'patrol',
        text: '巡场报告（范围内 1 件任务）',
        run_id: 'patrol:task-patrol-1:2026-12-15',
        finished_at: '2026-12-15T09:00:00+08:00',
        conclusion: '- 甲任务正在编译模块 X，异常已出现 3 次',
        enriched: true,
        patrol_mode: 'confirm_dispatch',
        patrol_suggestions: [
            { id: 'patrol-1', kind: 'new_task', name: '给模块 X 补测试', goal: '给模块 X 补单元测试', project_name: '甲项目', project_path: 'D:/t/alpha', status: 'pending', created_at: '2026-12-15T09:00:00+08:00' },
            { id: 'patrol-2', kind: 'adjust_task', name: '甲任务', goal: '先修编译错误', task_id: 'task-42', task_path: 'D:/t/alpha', task_name: '甲任务', command: '先修编译错误', status: 'pending' },
        ],
        ...over,
    };
}

beforeEach(() => {
    patrolConfirmMock.mockReset();
    patrolConfirmMock.mockResolvedValue({ ok: true, status: 'confirmed', reply: '照你点头的办了。' });
    resetStewardForTests();
    resetBubaoChatForTests();
});

afterEach(() => {
    cleanup();
});

describe('布宝巡场报告', () => {
    it('parses patrol payload with mode and suggestions, dropping incomplete ones', () => {
        const payload = patrolPayload({
            patrol_suggestions: [
                ...(patrolPayload().patrol_suggestions as unknown[]),
                { kind: 'new_task', name: '缺 id 的不要' },
                'not-an-object',
            ],
        });
        const report = parseStewardReport(payload);
        expect(report).not.toBeNull();
        expect(report!.reason).toBe('patrol');
        expect(report!.patrolMode).toBe('confirm_dispatch');
        expect(report!.patrolSuggestions?.map((item) => item.id)).toEqual(['patrol-1', 'patrol-2']);
        expect(report!.patrolSuggestions?.[0].projectPath).toBe('D:/t/alpha');
        expect(report!.patrolSuggestions?.[1].taskName).toBe('甲任务');
        // 巡场不改板面状态、不弹 toast；对话里既有状态句也点出结论。
        expect(stewardReportBoardStatus('patrol')).toBe('');
        expect(stewardReportNeedsToast('patrol')).toBe(false);
        expect(stewardReportTone('patrol')).toBe('done');
        expect(stewardReportStatusSentence(report!, 'zh')).toContain('我把任务巡了一遍');
        const sentence = stewardReportSentence(report!, 'zh');
        expect(sentence).toContain('甲任务正在编译模块 X');
    });

    it('accepts a patrol report once and queues it as one bubble', () => {
        const first = parseStewardReport(patrolPayload())!;
        expect(acceptStewardReport(first)).toBe(true);
        expect(acceptStewardReport(parseStewardReport(patrolPayload())!)).toBe(false);
        const pending = takeStewardReports();
        expect(pending).toHaveLength(1);
        expect(pending[0].reason).toBe('patrol');
        expect(pending[0].patrolSuggestions).toHaveLength(2);
    });

    it('report card shows a confirm gate per suggestion and sends the current tier', async () => {
        const report = parseStewardReport(patrolPayload())!;
        render(<BubaoReportCard report={report} lang="zh" theme={theme} permissionMode="workspace" onOpenTask={vi.fn()} />);
        expect(screen.getByTestId('bubao-report')).toBeTruthy();
        expect(screen.getByTestId('bubao-patrol-card')).toBeTruthy();
        expect(screen.getAllByTestId('bubao-patrol-suggestion')).toHaveLength(2);
        // 巡场报告不提供「亲自操作任务」：它没有对应的任务目录。
        expect(screen.queryByTestId('bubao-report-open-task')).toBeNull();
        expect(patrolConfirmMock).not.toHaveBeenCalled();
        const buttons = screen.getAllByTestId('bubao-patrol-confirm');
        fireEvent.click(buttons[0]);
        await waitFor(() => expect(patrolConfirmMock).toHaveBeenCalledTimes(1));
        expect(patrolConfirmMock).toHaveBeenCalledWith({ suggestion_id: 'patrol-1', permission_mode: 'workspace' });
        await waitFor(() => expect(screen.getAllByTestId('bubao-patrol-status')[0].textContent).toContain('已确认'));
        expect(screen.getAllByTestId('bubao-patrol-confirm')).toHaveLength(1);
        expect(screen.getByTestId('bubao-patrol-reply').textContent).toContain('照你点头的办了');
    });

    it('marks a rejected confirmation as not done and shows the reason', async () => {
        patrolConfirmMock.mockResolvedValueOnce({ ok: false, status: 'failed', reply: '没能建任务：磁盘满了' });
        const report = parseStewardReport(patrolPayload())!;
        render(<BubaoPatrolCard suggestions={report.patrolSuggestions || []} lang="zh" permissionMode="request" />);
        fireEvent.click(screen.getAllByTestId('bubao-patrol-confirm')[0]);
        await waitFor(() => expect(screen.getByTestId('bubao-patrol-status').textContent).toContain('没办成'));
        expect(screen.getByTestId('bubao-patrol-reply').textContent).toContain('磁盘满了');
        expect(screen.getAllByTestId('bubao-patrol-confirm')).toHaveLength(1);
    });

    it('hides the suggestion card when the report carries no confirmable suggestions', () => {
        const report = parseStewardReport(patrolPayload({ patrol_mode: 'suggest', patrol_suggestions: [] }))!;
        render(<BubaoReportCard report={report} lang="zh" theme={theme} onOpenTask={vi.fn()} />);
        expect(screen.getByTestId('bubao-report').getAttribute('data-reason')).toBe('patrol');
        expect(screen.queryByTestId('bubao-patrol-card')).toBeNull();
    });
});

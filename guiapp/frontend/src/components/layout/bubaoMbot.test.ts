import { describe, expect, it, beforeEach } from 'vitest';
import {
    acceptBubaoMbotReport,
    bubaoMbotReportSentence,
    bubaoMbotReportStatus,
    parseBubaoMbotDelivery,
    parseBubaoMbotResponse,
    resetBubaoMbotReportsForTests,
} from './bubaoMbot';

describe('bubaoMbot reports', () => {
    beforeEach(() => {
        resetBubaoMbotReportsForTests();
    });

    it('reads an ai-assistant-response and keeps send_to_user', () => {
        const report = parseBubaoMbotResponse({
            request_id: 'desktop-bot-bubao-1',
            bot_id: 'b1',
            run_id: 'run-1',
            send_to_user: '周报整理好了',
        });
        expect(report).toMatchObject({
            requestId: 'desktop-bot-bubao-1',
            botId: 'b1',
            runId: 'run-1',
            reason: 'completed',
            text: '周报整理好了',
        });
        expect(report && bubaoMbotReportStatus(report)).toBe('已完成');
        expect(report && bubaoMbotReportSentence(report, '小助', 'zh-Hans')).toContain('MBot「小助」');
    });

    it('reads a delivery JSON string by client_message_id', () => {
        const report = parseBubaoMbotDelivery(JSON.stringify({
            client_message_id: 'desktop-bot-bubao-2',
            bot_id: 'b1',
            run_id: 'run-2',
            error: '桌面连接断了',
        }));
        expect(report).toMatchObject({
            requestId: 'desktop-bot-bubao-2',
            reason: 'failed',
            text: '桌面连接断了',
        });
        expect(report && bubaoMbotReportStatus(report)).toBe('需要处理');
    });

    it('treats an attention result as needing a person', () => {
        const report = parseBubaoMbotResponse({
            request_id: 'desktop-bot-bubao-3',
            bot_id: 'b1',
            attention_reason: '需要输入验证码',
        });
        expect(report?.reason).toBe('attention');
        expect(report && bubaoMbotReportStatus(report)).toBe('需要处理');
    });

    it('accepts the same run and reason only once', () => {
        const report = parseBubaoMbotResponse({
            request_id: 'desktop-bot-bubao-4',
            bot_id: 'b1',
            run_id: 'run-4',
            send_to_user: '做完了',
        });
        expect(report).toBeTruthy();
        if (!report) return;
        expect(acceptBubaoMbotReport(report)).toBe(true);
        expect(acceptBubaoMbotReport(report)).toBe(false);
    });
});

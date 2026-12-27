import { describe, expect, it } from 'vitest';
import { compactSettledTurnHistory } from '../assistantHistoryCompaction';
import type { ChatMessage } from '../useAIAssistant';

function assistantRow(overrides: Partial<ChatMessage> & { id: string }): ChatMessage {
    return {
        role: 'assistant',
        content: '',
        timestamp: 1,
        ...overrides,
    };
}

const TOOL_TURN = {
    id: 'old-tool-turn',
    requestId: 'req-old',
    resultStatus: 'completed' as const,
    content: '开始分析。\n\n<!--maclaw-tool:run_command-->\n\n命令完成。\n\n<!--maclaw-tool:read_file-->\n\n',
    reasoning: '很长的思考过程'.repeat(400),
    codingTimeline: [
        { id: 't1', sequence: 1, kind: 'thinking' as const, content: '思考一行', timestamp: 1 },
        { id: 't2', sequence: 2, kind: 'progress' as const, content: '执行命令', timestamp: 2 },
    ],
    toolCalls: [
        { id: 'c1', name: 'run_command', action: '执行命令', detail: 'x'.repeat(600) },
        { id: 'c2', name: 'read_file', action: '读取文件', detail: 'short' },
    ],
    thumbnailBase64: 'AAAA',
};

/** Filler recent rounds push the row under test beyond the newest-four window. */
function fillerRounds(count: number, startIndex: number): ChatMessage[] {
    return Array.from({ length: count }, (_, i) => assistantRow({
        id: `filler-${startIndex}-${i}`,
        requestId: `req-filler-${startIndex}-${i}`,
        resultStatus: 'completed' as const,
        content: `填充轮次 ${i}`,
    }));
}

describe('compactSettledTurnHistory', () => {
    it('keeps the newest assistant rounds fully detailed', () => {
        const rounds = Array.from({ length: 6 }, (_, i) => assistantRow({
            id: `m-${i}`,
            requestId: `req-${i}`,
            resultStatus: 'completed' as const,
            content: `轮次 ${i}\n\n<!--maclaw-tool:run_command-->\n\n完成。`,
            reasoning: '思考',
            codingTimeline: [{ id: `t-${i}`, sequence: 1, kind: 'thinking' as const, content: '思考', timestamp: 1 }],
            toolCalls: [{ id: `c-${i}`, name: 'run_command', action: '执行命令', detail: '参数' }],
        }));
        const compacted = compactSettledTurnHistory(rounds);
        // Newest four rounds keep everything.
        for (const i of [2, 3, 4, 5]) {
            expect(compacted[i].content).toBe(rounds[i].content);
            expect(compacted[i].reasoning).toBe('思考');
            expect(compacted[i].codingTimeline).toHaveLength(1);
            expect(compacted[i].toolCalls![0].detail).toBe('参数');
        }
    });

    it('retires transcript, thinking, timeline and tool arguments from older rounds', () => {
        const old = assistantRow({ ...TOOL_TURN });
        const compacted = compactSettledTurnHistory([old, ...fillerRounds(4, 0)]);
        expect(compacted[0]).not.toBe(old);
        // Terminal answer materialized from the transcript prose.
        expect(compacted[0].content).toBe('');
        expect(compacted[0].resultText).toBe('开始分析。\n\n命令完成。');
        expect(compacted[0].compactedToolTurn).toBe(true);
        expect(compacted[0].reasoning).toBeUndefined();
        expect(compacted[0].codingTimeline).toBeUndefined();
        expect(compacted[0].thumbnailBase64).toBeUndefined();
        // Calls stay identifiable, bulk arguments truncate.
        expect(compacted[0].toolCalls).toHaveLength(2);
        expect(compacted[0].toolCalls![0].detail.length).toBeLessThanOrEqual(201);
        expect(compacted[0].toolCalls![0].detail.endsWith('…')).toBe(true);
        expect(compacted[0].toolCalls![1].detail).toBe('short');
    });

    it('keeps an explicit resultText over a materialized one', () => {
        const old = assistantRow({
            id: 'old-answer',
            requestId: 'req-a',
            resultStatus: 'completed',
            content: '过程文本\n\n<!--maclaw-tool:run_command-->\n\n完成。',
            resultText: '官方终稿答案。',
            reasoning: '思考',
        });
        const compacted = compactSettledTurnHistory([old, ...fillerRounds(4, 1)]);
        expect(compacted[0].resultText).toBe('官方终稿答案。');
        expect(compacted[0].content).toBe('');
        expect(compacted[0].reasoning).toBeUndefined();
    });

    it('leaves ordinary prose replies, live rows, cards and user rows untouched', () => {
        const prose = assistantRow({ id: 'p', requestId: 'req-p', resultStatus: 'completed', content: '一段普通回答。' });
        const live = assistantRow({ id: 'live', requestId: 'req-live', reasoning: '还在流', reasoningLive: true, content: '' });
        const news = assistantRow({ id: 'n', kind: 'news', requestId: 'req-n', content: '新闻卡片' });
        const user = { id: 'u', role: 'user' as const, content: '问题', timestamp: 1 };
        const compacted = compactSettledTurnHistory([prose, live, news, user]);
        expect(compacted[0]).toBe(prose);
        expect(compacted[1]).toBe(live);
        expect(compacted[2]).toBe(news);
        expect(compacted[3]).toBe(user);
    });

    it('keeps a row whose transcript has no liftable prose (blank-bubble guard)', () => {
        const markerOnly = assistantRow({
            id: 'marker-only',
            requestId: 'req-m',
            resultStatus: 'completed',
            content: '<!--maclaw-tool:run_command-->\n\n',
            reasoning: '思考',
        });
        const compacted = compactSettledTurnHistory([markerOnly, ...fillerRounds(4, 2)]);
        expect(compacted[0]).toBe(markerOnly);
    });

    it('never compacts a row with an open card, but compacts resolved ones', () => {
        const pendingGate = assistantRow({
            id: 'pending-gate',
            requestId: 'req-gate',
            resultStatus: 'completed' as const,
            content: '计划正文\n\n<!--maclaw-tool:run_command-->\n\n完成。',
            reasoning: '思考',
            confirmation: { id: 'c1', summary: '计划', status: 'pending' },
        });
        const runningCard = assistantRow({
            id: 'running-card',
            requestId: 'req-run',
            resultStatus: 'completed' as const,
            content: '凭证执行中\n\n<!--maclaw-tool:run_command-->\n\n完成。',
            reasoning: '思考',
            confirmation: { id: 'c2', summary: '凭证', status: 'running' },
        });
        const openSlot = assistantRow({
            id: 'open-slot',
            requestId: 'req-slot',
            content: '未完成任务\n\n<!--maclaw-tool:run_command-->\n\n完成。',
            reasoning: '思考',
            unfinishedSlot: { status: 'pending' },
        });
        const approved = assistantRow({
            id: 'approved-gate',
            requestId: 'req-approved',
            resultStatus: 'completed' as const,
            content: '已批准轮次\n\n<!--maclaw-tool:run_command-->\n\n完成。',
            reasoning: '思考',
            confirmation: { id: 'c3', summary: '计划', status: 'approved' },
        });
        const compacted = compactSettledTurnHistory([pendingGate, runningCard, openSlot, approved, ...fillerRounds(4, 3)]);
        expect(compacted[0]).toBe(pendingGate);
        expect(compacted[1]).toBe(runningCard);
        expect(compacted[2]).toBe(openSlot);
        // The approved gate card is inert: the row compacts, the card stays.
        expect(compacted[3].content).toBe('');
        expect(compacted[3].confirmation).toEqual({ id: 'c3', summary: '计划', status: 'approved' });
    });

    it('returns the same array reference when nothing needs compacting', () => {
        const messages = [assistantRow({ id: 'a', requestId: 'r1', resultStatus: 'completed', content: '回答' })];
        expect(compactSettledTurnHistory(messages)).toBe(messages);
        const empty: ChatMessage[] = [];
        expect(compactSettledTurnHistory(empty)).toBe(empty);
        // Re-running compaction on an already-compacted tool turn must keep
        // reference equality so settled render caches stay warm.
        const compacted = compactSettledTurnHistory([assistantRow({ ...TOOL_TURN }), ...fillerRounds(4, 4)]);
        expect(compacted[0].compactedToolTurn).toBe(true);
        expect(compactSettledTurnHistory(compacted)).toBe(compacted);
    });

    it('protects every row of the newest round when a round spans multiple rows', () => {
        const steer = { id: 's', role: 'user' as const, content: '插话', requestId: 'req-r', timestamp: 1 };
        const hostRow = assistantRow({ id: 'h', requestId: 'req-r', resultStatus: 'completed', content: '第一段\n\n<!--maclaw-tool:run_command-->\n\n完成。', reasoning: '思考' });
        const reply = assistantRow({ id: 'r', requestId: 'req-r', resultStatus: 'completed', content: '最终回答。', reasoning: '思考' });
        const compacted = compactSettledTurnHistory([hostRow, steer, reply]);
        expect(compacted[0]).toBe(hostRow);
        expect(compacted[2]).toBe(reply);
    });

    it('counts the recent-round window per session so other sessions do not evict a tab turn', () => {
        const projectTurn = assistantRow({
            ...TOOL_TURN,
            id: 'proj-latest',
            requestId: 'req-proj-1',
            sessionKey: 'desktop-user:C:/Users/me/.maclaw/data/tasks/t1',
        });
        const desktopNoise = Array.from({ length: 6 }, (_, i) => assistantRow({
            id: `skydive-${i}`,
            requestId: `skydive-req-${i}`,
            sessionKey: 'desktop-user',
            resultStatus: 'completed' as const,
            content: `桌面消息 ${i}`,
        }));
        const compacted = compactSettledTurnHistory([projectTurn, ...desktopNoise]);
        expect(compacted[0]).toBe(projectTurn);
        expect(compacted[0].compactedToolTurn).toBeUndefined();
    });

    it('does not let card rows consume recent-round protection slots', () => {
        const old = assistantRow({ ...TOOL_TURN, id: 'real-turn' });
        const cards = Array.from({ length: 5 }, (_, i) => assistantRow({
            id: `card-${i}`,
            kind: 'chatTask',
            content: `卡片 ${i}`,
        }));
        const compacted = compactSettledTurnHistory([old, ...cards]);
        expect(compacted[0]).toBe(old);
        expect(compacted[0].compactedToolTurn).toBeUndefined();
    });
});

import { describe, expect, it } from 'vitest';
import {
    buildCodingProcessRounds,
    codingAgentRoundCounts,
    codingAgentRoundDetailRows,
    codingAgentRoundSummaryParts,
    codingAgentRoundSummaryText,
    codingProcessThoughtBlocks,
} from '../codingProcessRounds';
import type { CodingAgentTimelineItem } from '../useAIAssistant';

const event = (payload: Record<string, unknown>) =>
    `Coding Agent Event: ${JSON.stringify({ agent: 'coding', ...payload })}`;

const row = (
    id: string,
    sequence: number,
    content: string,
    kind: 'progress' | 'thinking' = 'progress',
): CodingAgentTimelineItem => ({
    id,
    sequence,
    kind,
    content,
    timestamp: sequence * 1_000,
    startedAt: sequence * 1_000,
});

const noVisibility = { hidden: new Set<number>(), notes: new Map<number, string>() };

describe('coding process rounds', () => {
    it('keeps the thinking of the round that consulted the advisor', () => {
        // The advisor call is a tool of its round. The thought that came
        // before it belongs to that round too: without the take, the round
        // that follows would inherit it and count it as its own.
        const rounds = buildCodingProcessRounds(
            [
                row('n1', 1, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: '先摸清仓库结构。',
                })),
                row('t1', 2, '想一下先看哪里。', 'thinking'),
                row('a1', 3, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    outcome: 'success',
                    model: 'MiniMax-M4',
                })),
                row('n2', 4, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 2,
                    task_id: 'T1',
                    detail: '按 advisor 的建议推进。',
                })),
                row('c1', 5, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 2,
                    task_id: 'T1',
                    detail: 'bash',
                    outcome: 'success',
                    command: 'go test ./...',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds).toHaveLength(2);
        expect(rounds[0].advisor).toBe('MiniMax-M4');
        expect(rounds[0].thinking).toHaveLength(1);
        expect(rounds[1].thinking).toHaveLength(0);
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('思考 1 次');
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[1]), 'zh-Hans')).toBe('执行 1 条命令');
    });

    it('counts one file once per round', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('r1', 1, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'read_file',
                    outcome: 'success',
                    files: ['src/a.ts'],
                })),
                row('r2', 2, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'read_file',
                    outcome: 'success',
                    files: ['src/a.ts'],
                })),
                row('r3', 3, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'read_file',
                    outcome: 'success',
                    files: ['src/b.ts'],
                })),
                row('r4', 4, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'edit_file',
                    outcome: 'success',
                    files: ['src/c.ts'],
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe(
            '查看 2 个文件, 修改 1 个文件',
        );
    });

    it('does not count a diff inspection as a modified file', () => {
        // git_diff looks at the changes; it did not make them. The old flat
        // list kept the pencil but not the file count, and the aggregate
        // must not claim the turn modified a file it only looked at.
        const rounds = buildCodingProcessRounds(
            [
                row('d1', 1, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'git_diff',
                    outcome: 'success',
                    files: ['src/a.ts'],
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('');
        const details = codingAgentRoundDetailRows(rounds[0], 'zh-Hans');
        expect(details[0].label).toBe('已查看差异');
    });

    it('names the file a search happened in and the window a read looked at', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('s1', 1, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'grep_search',
                    outcome: 'success',
                    files: ['AGENTS.md'],
                    target: '^#+ .*性能',
                })),
                row('f1', 2, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'glob',
                    outcome: 'success',
                    target: 'src/utils/visibleInterval.ts',
                })),
                row('d1', 3, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'read_file',
                    outcome: 'success',
                    files: ['node.go'],
                    start_line: 100,
                    end_line: 219,
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        const details = codingAgentRoundDetailRows(rounds[0], 'zh-Hans');
        expect(details[0].label).toBe('已在');
        expect(details[0].subject).toBe('AGENTS.md');
        expect(details[0].suffix).toBe('中搜索');
        expect(details[0].object).toBe('"^#+ .*性能"');
        expect(details[1].label).toBe('已查找文件');
        expect(details[1].object).toBe('"src/utils/visibleInterval.ts"');
        expect(details[2].label).toBe('已读取文件');
        expect(details[2].object).toBe('node.go');
        expect(details[2].range).toBe('100~219');
    });


    it('keeps one round when an event does not repeat the task id', () => {
        // The model round is the boundary. An event that does not name the
        // task still belongs to the round it stamped.
        const rounds = buildCodingProcessRounds(
            [
                row('n1', 1, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: '先摸清仓库结构。',
                })),
                row('d1', 2, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    detail: 'read_file',
                    outcome: 'success',
                    files: ['src/a.ts'],
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds).toHaveLength(1);
        expect(rounds[0].tools).toHaveLength(1);
        expect(rounds[0].roundNumber).toBe(1);
    });

    it('does not turn a phase note into the round\'s purpose line', () => {
        // The host emits phase notes (a writer wait, an acceptance check)
        // the same way as the model's purpose line. They must not open a
        // round, must not split the model round in two, and must not wear
        // the purpose line's style.
        const rounds = buildCodingProcessRounds(
            [
                row('n1', 1, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: '我先摸清仓库结构。',
                })),
                row('t1', 2, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: 'bash',
                    outcome: 'success',
                    command: 'go test',
                })),
                row('p1', 3, event({
                    event: 'assistant_note',
                    phase: 'waiting_writer',
                    task_id: 'T1',
                    detail: '同一目录上另一个任务还在写入，本任务等它结束后再开始',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds).toHaveLength(1);
        expect(rounds[0].narration).toBe('我先摸清仓库结构。');
        expect(rounds[0].notes).toHaveLength(1);
        expect(rounds[0].notes[0].kind).toBe('phase');
        expect(rounds[0].notes[0].text).toContain('另一个任务还在写入');
    });

    it('keeps a failed consultation as an ordinary tool row', () => {
        // The TOOL decides that a row is the advisor marker. Without a model
        // there is no marker to draw, and the row still says what happened:
        // a consultation that answered nothing is a failed call, not a
        // consultation, so it must not read "已咨询顾问".
        const rounds = buildCodingProcessRounds(
            [
                row('n1', 1, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: '我先问顾问。',
                })),
                row('a1', 2, event({
                    event: 'tool_finished',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    outcome: 'failed',
                    summary: '顾问未复核：连接超时',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds[0].advisor).toBeUndefined();
        expect(rounds[0].tools).toHaveLength(1);
        const details = codingAgentRoundDetailRows(rounds[0], 'zh-Hans');
        expect(details[0].label).toBe('已调用工具');
        expect(details[0].failed).toBe(true);
    });

    it('keeps two rounds that say the same sentence apart', () => {
        // The round number is the boundary. The same sentence in two rounds
        // is two rounds.
        const rounds = buildCodingProcessRounds(
            [
                row('n1', 1, event({ event: 'assistant_note', phase: 'running', round: 1, task_id: 'T1', detail: '继续。' })),
                row('t1', 2, event({ event: 'tool_finished', phase: 'running', round: 1, task_id: 'T1', detail: 'bash', outcome: 'success', command: 'go test' })),
                row('n2', 3, event({ event: 'assistant_note', phase: 'running', round: 2, task_id: 'T1', detail: '继续。' })),
                row('t2', 4, event({ event: 'tool_finished', phase: 'running', round: 2, task_id: 'T1', detail: 'bash', outcome: 'success', command: 'go build' })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds).toHaveLength(2);
        expect(rounds[0].narration).toBe('继续。');
        expect(rounds[1].narration).toBe('继续。');
    });

    it('opens a round of its own for every narration', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('n1', 1, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 1,
                    task_id: 'T1',
                    detail: '先摸清仓库结构。',
                })),
                row('n2', 2, event({
                    event: 'assistant_note',
                    phase: 'running',
                    round: 2,
                    task_id: 'T1',
                    detail: '再看性能基建。',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds).toHaveLength(2);
        expect(rounds[0].narration).toBe('先摸清仓库结构。');
        expect(rounds[1].narration).toBe('再看性能基建。');
    });

    it('merges consecutive thinking rows of a round into one thought block', () => {
        // One model round delivers its reasoning as several timeline rows
        // when the stream splits around status events. They are one thought:
        // one block, and the closing count names that block.
        const items = [
            row('n1', 1, event({ event: 'assistant_note', phase: 'running', round: 1, task_id: 'T1', detail: '先摸清仓库。' })),
            row('t1', 2, '先看入口文件。', 'thinking'),
            row('t2', 3, '再看测试。', 'thinking'),
            row('t3', 4, '最后确认边界。', 'thinking'),
            row('c1', 5, event({ event: 'tool_finished', phase: 'running', round: 1, task_id: 'T1', detail: 'bash', outcome: 'success', command: 'go test ./...' })),
        ];
        const rounds = buildCodingProcessRounds(items, noVisibility.hidden, noVisibility.notes);
        const blocks = codingProcessThoughtBlocks(items, noVisibility.hidden, rounds[0]);
        expect(blocks).toHaveLength(1);
        expect(blocks[0].id).toBe('t1');
        expect(blocks[0].item.content).toBe('先看入口文件。\n再看测试。\n最后确认边界。');
        expect(blocks[0].firstIndex).toBe(1);
        expect(blocks[0].lastIndex).toBe(3);
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('思考 1 次, 执行 1 条命令');
    });

    it('keeps a thought apart when a tool row sits between two thinking rows', () => {
        // An unstamped trail joins one round, but the tool call between the
        // two thoughts is a real boundary: they must not merge into one block.
        const items = [
            row('t1', 1, '先看入口。', 'thinking'),
            row('c1', 2, event({ event: 'tool_finished', phase: 'running', detail: 'bash', outcome: 'success', command: 'ls' })),
            row('t2', 3, '再读实现。', 'thinking'),
            row('c2', 4, event({ event: 'tool_finished', phase: 'running', detail: 'bash', outcome: 'success', command: 'cat a.go' })),
        ];
        const rounds = buildCodingProcessRounds(items, noVisibility.hidden, noVisibility.notes);
        expect(rounds).toHaveLength(1);
        const blocks = codingProcessThoughtBlocks(items, noVisibility.hidden, rounds[0]);
        expect(blocks).toHaveLength(2);
        expect(blocks[0].item.content).toBe('先看入口。');
        expect(blocks[1].item.content).toBe('再读实现。');
        expect(blocks[1].firstIndex).toBe(2);
        // The closing line counts the blocks actually painted: two rows, two
        // thoughts, not the one-phase default.
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0], blocks.length), 'zh-Hans'))
            .toBe('思考 2 次, 执行 2 条命令');
    });

    it('skips blank thinking rows and treats a hidden row as no boundary', () => {
        const items = [
            row('t1', 1, '第一段。', 'thinking'),
            row('b1', 2, '---', 'thinking'),
            row('p1', 3, event({ event: 'tool_finished', phase: 'running', round: 1, detail: 'bash', outcome: 'success', command: 'true' })),
            row('t2', 4, '第二段。', 'thinking'),
        ];
        const rounds = buildCodingProcessRounds(items, noVisibility.hidden, noVisibility.notes);
        // The hidden progress row leaves nothing visible between the two
        // thoughts, so they still merge. The blank row carries no text.
        const blocks = codingProcessThoughtBlocks(items, new Set([2]), rounds[0]);
        expect(blocks).toHaveLength(1);
        expect(blocks[0].item.content).toBe('第一段。\n第二段。');
        expect(blocks[0].lastIndex).toBe(3);
    });
});

describe('codingAgentRoundSummaryParts', () => {
    it('names each counted operation with its own icon kind', () => {
        // The closing line is read fragment by fragment: the icon in front
        // of each fragment must be the operation that fragment counts.
        const counts = { thoughts: 2, viewed: 3, modified: 1, commands: 2, searches: 4, tools: 1 };
        const parts = codingAgentRoundSummaryParts(counts, 'zh-Hans');
        expect(parts.map((part) => part.kind)).toEqual(['brain', 'read', 'edit', 'run', 'search', 'other']);
        expect(parts.map((part) => part.text)).toEqual([
            '思考 2 次',
            '查看 3 个文件',
            '修改 1 个文件',
            '执行 2 条命令',
            '搜索 4 次',
            '使用 1 个工具',
        ]);
    });

    it('skips the buckets the round did not touch', () => {
        const counts = { thoughts: 0, viewed: 1, modified: 0, commands: 0, searches: 2, tools: 0 };
        const parts = codingAgentRoundSummaryParts(counts, 'zh-Hans');
        expect(parts).toHaveLength(2);
        expect(parts[0]).toEqual({ kind: 'read', text: '查看 1 个文件' });
        expect(parts[1]).toEqual({ kind: 'search', text: '搜索 2 次' });
    });

    it('carries the live prefix with its own kind in front', () => {
        const counts = { thoughts: 0, viewed: 0, modified: 0, commands: 0, searches: 1, tools: 0 };
        const parts = codingAgentRoundSummaryParts(counts, 'zh-Hans', {
            livePrefix: '正在访问模型 xAI-Grok grok-4.7 模型',
            livePrefixKind: 'model',
        });
        expect(parts).toHaveLength(2);
        expect(parts[0]).toEqual({ kind: 'model', text: '正在访问模型 xAI-Grok grok-4.7 模型' });
        expect(parts[1]).toEqual({ kind: 'search', text: '搜索 1 次' });
        // A prefix with no resolved kind still paints, as the generic tool mark.
        const unnamed = codingAgentRoundSummaryParts(counts, 'zh-Hans', { livePrefix: '正在处理' });
        expect(unnamed[0].kind).toBe('other');
        expect(unnamed[0].text).toBe('正在处理');
    });

    it('joins into exactly the text the aggregate line always showed', () => {
        // The fragments replace the single brain mark, not the wording: the
        // joined texts are byte-identical to the one-line summary.
        const counts = { thoughts: 1, viewed: 2, modified: 0, commands: 1, searches: 0, tools: 3 };
        const options = { livePrefix: '正在调用工具 unknown_mcp', livePrefixKind: 'other' as const };
        expect(codingAgentRoundSummaryParts(counts, 'zh-Hans', options).map((part) => part.text).join(', '))
            .toBe(codingAgentRoundSummaryText(counts, 'zh-Hans', options));
        expect(codingAgentRoundSummaryText(counts, 'zh-Hans', options))
            .toBe('正在调用工具 unknown_mcp, 思考 1 次, 查看 2 个文件, 执行 1 条命令, 使用 3 个工具');
    });
});

describe('coding advisor consultation rows', () => {
    const ts = '2026-12-19T00:00:00.000Z';

    it('keeps a started consultation with a model as a waiting state, not a tool row', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('a1', 1, event({
                    event: 'tool_started',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    model: 'MiniMax-M4',
                    ts,
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds).toHaveLength(1);
        expect(rounds[0].advisor).toBeUndefined();
        expect(rounds[0].tools).toHaveLength(0);
        expect(rounds[0].advisorWait).toMatchObject({ model: 'MiniMax-M4', timestamp: ts });
        // The consultation is not a workspace tool: it never counts as one.
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('');
        expect(codingAgentRoundDetailRows(rounds[0], 'zh-Hans')).toHaveLength(0);
    });

    it('has no waiting state without a distinct model (same-model self-check)', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('a1', 1, event({
                    event: 'tool_started',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds[0].advisorWait).toBeUndefined();
        expect(rounds[0].advisor).toBeUndefined();
        // A started row without a model stays a tool row so the failed call
        // still explains itself, but it never inflates the tool count.
        expect(rounds[0].tools).toHaveLength(1);
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('');
    });

    it('folds a finished consultation with a model into the consulted marker', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('a1', 1, event({
                    event: 'tool_started',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    model: 'MiniMax-M4',
                    ts,
                })),
                row('a2', 2, event({
                    event: 'tool_finished',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    outcome: 'success',
                    model: 'MiniMax-M4',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds[0].advisor).toBe('MiniMax-M4');
        expect(rounds[0].advisorWait).toBeUndefined();
        expect(rounds[0].tools).toHaveLength(0);
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('');
    });

    it('clears the waiting state on a failed terminal event and keeps the diagnostic row', () => {
        const rounds = buildCodingProcessRounds(
            [
                row('a1', 1, event({
                    event: 'tool_started',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    model: 'MiniMax-M4',
                    ts,
                })),
                row('a2', 2, event({
                    event: 'tool_finished',
                    round: 1,
                    task_id: 'T1',
                    detail: 'consult_advisor',
                    outcome: 'failed',
                    summary: '顾问未复核：等待超过总时限',
                })),
            ],
            noVisibility.hidden,
            noVisibility.notes,
        );
        expect(rounds[0].advisor).toBeUndefined();
        expect(rounds[0].advisorWait).toBeUndefined();
        expect(rounds[0].tools).toHaveLength(1);
        const details = codingAgentRoundDetailRows(rounds[0], 'zh-Hans');
        expect(details[0].failed).toBe(true);
        expect(details[0].label).toBe('已调用工具');
        expect(codingAgentRoundSummaryText(codingAgentRoundCounts(rounds[0]), 'zh-Hans')).toBe('');
    });
});

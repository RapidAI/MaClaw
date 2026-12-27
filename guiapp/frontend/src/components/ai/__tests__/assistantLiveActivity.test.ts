import { describe, expect, it } from 'vitest';
import {
    assistantLiveActivityFromToolName,
    assistantLiveActivityIconKind,
    assistantLiveActivityKindForLabel,
    assistantLiveActivityLabel,
    assistantLiveActivityObject,
    assistantLiveReasoningSource,
    assistantMessageIsLiveRound,
    assistantMessageOwnsLiveActivity,
    assistantMessageOwnsLiveActivityAt,
    codingBubbleHostsLiveTitle,
    codingLiveAnswerStarted,
    codingLiveReasoningCue,
    codingShownLiveLabel,
    codingThoughtDeltaIsChrome,
    codingThoughtHasOpenFence,
    codingThoughtTextIsBlank,
    stripCodingThoughtChrome,
    codingTimelineLastThoughtIndex,
    codingTimelineLiveThoughtIndex,
    extractInFlightToolName,
    isGenericCodingLiveKind,
    parseLiveActivityFromProgressText,
    reasoningHasModelThought,
    resolveAssistantLiveActivity,
    latchLiveModel,
    resolveLiveModelTarget,
    resolveStandaloneLiveActivityLabel,
    resolveTaskLiveModelPin,
} from '../assistantLiveActivity';

describe('assistantLiveActivity', () => {
    it('maps tool names to action kinds', () => {
        expect(assistantLiveActivityFromToolName('write_file')).toBe('writing_file');
        expect(assistantLiveActivityFromToolName('ssh_write_file')).toBe('writing_file');
        expect(assistantLiveActivityFromToolName('web_fetch')).toBe('fetching_page');
        expect(assistantLiveActivityFromToolName('http_get')).toBe('fetching_page');
        expect(assistantLiveActivityFromToolName('bash')).toBe('running_command');
        expect(assistantLiveActivityFromToolName('edit_file')).toBe('editing_file');
        expect(assistantLiveActivityFromToolName('Edit')).toBe('editing_file');
        expect(assistantLiveActivityFromToolName('Glob')).toBe('searching_files');
        expect(assistantLiveActivityFromToolName('unknown_mcp')).toBe('calling_tool');
    });

    it('parses IM tool-status cards and coding events', () => {
        expect(parseLiveActivityFromProgressText('工具 · 写入文件\nsrc/a.ts')).toBe('writing_file');
        expect(parseLiveActivityFromProgressText('Tool · Open page\nhttps://example.com')).toBe('fetching_page');
        expect(parseLiveActivityFromProgressText('正在执行工具: read_file')).toBe('reading_file');
        expect(parseLiveActivityFromProgressText('正在执行工具')).toBe('calling_tool');
        expect(parseLiveActivityFromProgressText('正在执行工具，请稍候...')).toBe('calling_tool');
        expect(parseLiveActivityFromProgressText('\u{1f680} 正在执行 Skill「Weather Query」...')).toBe('running_skill');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"web_fetch"}')).toBe('fetching_page');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"codegraph explore buildTask","target":"buildTask"}')).toBe('exploring_source');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"go test ./..."}')).toBe('running_command');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"Select-String -Path snake.cpp -Pattern playTone","target":"snake.cpp · playTone"}')).toBe('searching_content');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"Select-String -Path snake.cpp -Pattern playTone"}')).toBe('searching_content');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"codegraph explore \\"handler | grep\\"","target":"handler | grep"}')).toBe('exploring_source');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"echo codegraph explore buildTask"}')).toBe('running_command');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_finished","detail":"web_fetch"}')).toBe('thinking');
        expect(parseLiveActivityFromProgressText('preflight checks done')).toBeNull();
        expect(parseLiveActivityFromProgressText('Working on screenshot')).toBeNull();
        expect(parseLiveActivityFromProgressText('工具 · CustomMCP')).toBe('calling_tool');
        expect(parseLiveActivityFromProgressText('工具 · 查找')).toBe('searching_files');
        expect(parseLiveActivityFromProgressText('工具 · 查找文件 src')).toBe('searching_files');
        expect(parseLiveActivityFromProgressText('工具 · 探索源码并查找调用')).toBe('exploring_source');
        expect(parseLiveActivityFromProgressText('工具 · 调用工具 (todo_write)')).toBe('updating_todo');
        expect(parseLiveActivityFromProgressText('工具 · 调用工具 (git_diff)')).toBe('checking_diff');
        expect(parseLiveActivityFromProgressText('工具 · 搜索文件 (search_files)')).toBe('searching_files');
        expect(parseLiveActivityFromProgressText('Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"git_diff"}')).toBe('checking_diff');
    });

    it('prefers the current tool over generic thinking while busy', () => {
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            progressMessages: [{ content: '工具 · 访问网页\nhttps://weather' }],
        })).toBe('fetching_page');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: {
                event: 'assistant_note',
                phase: 'waiting_writer',
                detail: '同一目录上另一个任务还在写入，本任务等它结束后再开始',
            },
        })).toBe('waiting_for_writer');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: {
                event: 'assistant_note',
                phase: 'verifying_ui',
                detail: '正在验证界面：tetris.exe',
            },
        })).toBe('verifying_ui');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: { event: 'tool_started', phase: 'verifying_ui', detail: 'read_file' },
        })).toBe('reading_file');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: { event: 'assistant_note', phase: 'running', detail: 'looking at the parser' },
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: { event: 'tool_started', phase: 'waiting_writer', detail: 'read_file' },
        })).toBe('reading_file');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            hasReasoning: true,
        })).toBe('calling_tool');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            progressMessages: [{ content: '正在执行工具' }],
        })).toBe('calling_tool');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: false,
        })).toBeNull();
    });

    it('does not keep a stale tool card after thinking tokens resume', () => {
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            progressMessages: [{ content: '正在执行工具' }],
        })).toBe('calling_tool');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            progressMessages: [{ content: '正在执行工具: read_file' }],
        })).toBe('reading_file');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            progressMessages: [{ content: '工具 · 写入文件\nsrc/a.ts' }],
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            codingProgress: { event: 'tool_started', detail: 'write_file' },
        })).toBe('writing_file');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: { event: 'tool_started', detail: 'write_file' },
            progressMessages: [{ content: '工具 · 写入文件\nsrc/a.ts' }],
        })).toBe('writing_file');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            progressMessages: [
                { content: '工具 · 写入文件\nsrc/a.ts' },
                { content: 'preflight checks done' },
            ],
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            progressMessages: [{ content: '〔进度〕仍在执行中，正在处理中（已耗时 2 分 10 秒）' }],
            latestToolCall: { name: 'bash', action: '执行命令' },
        })).toBe('running_command');
        expect(extractInFlightToolName({
            progressMessages: [{ content: '〔进度〕仍在执行中，正在处理中（已耗时 2 分 10 秒）' }],
            latestToolCall: { name: 'bash', action: '执行命令' },
        })).toBe('bash');
    });

    it('promotes chat [Status] milestones onto the live header', () => {
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            reasoningText: '• 执行环境已就绪\n• 正在同步会话上下文\n• 正在分析任务并开始处理',
        })).toBe('analyzing');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            reasoningText: '• 正在同步会话上下文',
        })).toBe('syncing_context');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            reasoningText: '[Status] 模型请求已发送，正在等待响应',
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            reasoningText: '• 正在分析任务并开始处理\n先查天气源。',
        })).toBe('thinking');
        expect(reasoningHasModelThought('• 正在分析任务并开始处理')).toBe(false);
        expect(reasoningHasModelThought('• 正在分析任务并开始处理\n先查天气源。')).toBe(true);
        expect(assistantLiveReasoningSource({
            role: 'assistant',
            content: '',
            reasoning: '• 正在同步会话上下文',
            codingTimeline: [{ kind: 'thinking', content: 'Let me explore.' }],
        })).toBe('• 正在同步会话上下文\nLet me explore.');
        expect(assistantLiveReasoningSource({ role: 'assistant', content: 'Done.', reasoning: 'Checked.' })).toBe('');
        expect(codingLiveReasoningCue({
            role: 'assistant',
            content: '',
            reasoning: '• 正在同步会话上下文',
            codingTimeline: [{ kind: 'thinking', content: 'Let me explore the repository.' }],
        })).toEqual({ reasoningText: '• 正在同步会话上下文', hasReasoning: true, answerProse: false });
        expect(codingLiveReasoningCue({
            role: 'assistant',
            content: '',
            reasoning: '• 正在同步会话上下文\n先看实现。\n' + 'x'.repeat(4000),
        })).toEqual({ reasoningText: '• 正在同步会话上下文', hasReasoning: true, answerProse: false });
        expect(codingLiveReasoningCue({ role: 'assistant', content: 'Done.', reasoning: 'Checked.' })).toEqual({ reasoningText: '', hasReasoning: false, answerProse: true });
        expect(codingLiveReasoningCue({
            role: 'assistant',
            content: '',
            codingTimeline: [
                { kind: 'thinking', content: '• 正在分析任务并开始处理' },
                { kind: 'progress', content: 'tool' },
                { kind: 'thinking', content: '先看实现。\n继续看调用处。' },
            ],
        })).toEqual({ reasoningText: '', hasReasoning: true, answerProse: false });
        expect(reasoningHasModelThought('先看实现。\n' + 'x'.repeat(4000))).toBe(true);
        expect(reasoningHasModelThought('• 只是状态\n[Status] 还是状态')).toBe(false);
        expect(assistantLiveReasoningSource({
            role: 'assistant',
            content: '\n\n<!--maclaw-tool:call-1-->\n\n',
            reasoning: '先查天气源。',
        })).toBe('先查天气源。');
    });

    it('only lets an in-flight assistant own the live header', () => {
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: '' }, false)).toBe(true);
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: '\n\n<!--maclaw-tool:call-1-->\n\n' }, false)).toBe(true);
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: '先看天气。\n\n<!--maclaw-tool:call-1-->' }, false)).toBe(false);
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: 'It is sunny.' }, false)).toBe(false);
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: 'It is sunny.' }, false, true, true)).toBe(true);
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: 'It is sunny.' }, true)).toBe(true);
        expect(assistantMessageOwnsLiveActivity({ role: 'assistant', content: '' }, true, false)).toBe(false);
        expect(assistantMessageOwnsLiveActivity({ role: 'user', content: '' }, true)).toBe(false);
        expect(assistantMessageOwnsLiveActivity(undefined, true)).toBe(false);
    });

    it('keeps one live host for the round identified by requestId', () => {
        const roundId = 'desktop-ai-round';
        const steered = [
            { role: 'user', content: '查资料' },
            { role: 'assistant', content: '', requestId: roundId },
            { role: 'system', content: 'note' },
            { role: 'user', kind: 'guideInjection', content: '测试mcp工具', requestId: roundId },
        ];
        expect(assistantMessageIsLiveRound(steered, 1)).toBe(true);
        expect(assistantMessageOwnsLiveActivityAt(steered, 1, true)).toBe(true);
        expect(assistantMessageOwnsLiveActivityAt(steered, 3, true)).toBe(false);
        const sameRoundWithoutBadge = [
            { role: 'assistant', content: '', requestId: roundId },
            { role: 'user', content: '补充一句', requestId: roundId },
        ];
        expect(assistantMessageIsLiveRound(sameRoundWithoutBadge, 0)).toBe(true);
        const unboundSteer = [
            { role: 'assistant', content: '', requestId: roundId },
            { role: 'user', kind: 'guideInjection', content: '测试mcp工具' },
        ];
        expect(assistantMessageIsLiveRound(unboundSteer, 0)).toBe(false);
        expect(assistantMessageOwnsLiveActivityAt(unboundSteer, 0, true)).toBe(false);
        const followUp = [
            { role: 'assistant', content: 'Done.', requestId: roundId },
            { role: 'user', content: 'And now?' },
        ];
        expect(assistantMessageIsLiveRound(followUp, 0)).toBe(false);
        expect(assistantMessageOwnsLiveActivityAt(followUp, 0, false)).toBe(false);
        expect(assistantMessageIsLiveRound(undefined, 0)).toBe(false);
        expect(assistantMessageOwnsLiveActivityAt(undefined, 0, true)).toBe(false);
    });

    it('uses progressive status copy in zh and en', () => {
        expect(assistantLiveActivityLabel('thinking', 'zh-Hans')).toBe('正在思考');
        expect(assistantLiveActivityLabel('calling_tool', 'zh-Hans')).toBe('正在调用工具');
        expect(assistantLiveActivityLabel('calling_tool', 'zh-Hans', 'todo_write')).toBe('正在调用工具 todo_write');
        expect(assistantLiveActivityLabel('calling_tool', 'en', 'todo_write')).toBe('Calling todo_write');
        expect(assistantLiveActivityLabel('calling_tool', 'zh-Hant', 'todo_write')).toBe('正在呼叫工具 todo_write');
        expect(assistantLiveActivityFromToolName('todo_write')).toBe('updating_todo');
        expect(assistantLiveActivityFromToolName('code_search')).toBe('searching_content');
        expect(assistantLiveActivityFromToolName('spawn_coding_agent')).toBe('delegating');
        expect(assistantLiveActivityLabel('delegating', 'zh-Hans')).toBe('正在委派任务');
        expect(assistantLiveActivityObject('searching_content', 'zh-Hans', { toolName: 'code_search', target: 'persist the widget' })).toBe('persist the widget');
        expect(assistantLiveActivityObject('delegating', 'zh-Hans', { toolName: 'spawn_coding_agent' })).toBe('');
        expect(assistantLiveActivityLabel('updating_todo', 'zh-Hans')).toBe('正在更新待办');
        expect(assistantLiveActivityLabel('checking_diff', 'zh-Hans')).toBe('正在查看差异');
        expect(assistantLiveActivityObject('checking_diff', 'zh-Hans', { toolName: 'git_diff' })).toBe('');
        expect(assistantLiveActivityLabel('searching_files', 'zh-Hans')).toBe('正在查找');
        expect(assistantLiveActivityLabel('listing_dir', 'zh-Hans')).toBe('正在查找');
        expect(assistantLiveActivityObject('updating_todo', 'zh-Hans', { toolName: 'todo_write' })).toBe('');
        expect(assistantLiveActivityLabel('editing_file', 'zh-Hans', 'edit_file')).toBe('正在编辑文件');
        expect(assistantLiveActivityLabel('accessing_model', 'zh-Hans')).toBe('正在访问模型');
        expect(assistantLiveActivityLabel('waiting_for_writer', 'zh-Hans')).toBe('正在等待目录写入');
        expect(assistantLiveActivityLabel('waiting_for_writer', 'zh-Hant')).toBe('正在等待目錄寫入');
        expect(assistantLiveActivityLabel('waiting_for_writer', 'en')).toBe('Waiting for the directory');
        expect(assistantLiveActivityObject('waiting_for_writer', 'zh-Hans', { providerName: 'CodeGen', modelId: 'vendor/deepseek-v4-flash' })).toBe('');
        expect(assistantLiveActivityLabel('verifying_ui', 'zh-Hans')).toBe('正在验证界面');
        expect(assistantLiveActivityLabel('verifying_ui', 'zh-Hant')).toBe('正在驗證界面');
        expect(assistantLiveActivityLabel('verifying_ui', 'en')).toBe('Verifying the interface');
        expect(assistantLiveActivityObject('verifying_ui', 'zh-Hans')).toBe('');
        expect(assistantLiveActivityLabel('analyzing', 'zh-Hans')).toBe('正在分析任务');
        expect(assistantLiveActivityLabel('syncing_context', 'zh-Hans')).toBe('正在同步上下文');
        expect(assistantLiveActivityLabel('searching_web', 'zh-Hans')).toBe('正在搜索网络');
        expect(assistantLiveActivityLabel('fetching_page', 'zh-Hans')).toBe('正在提取网页');
        expect(assistantLiveActivityLabel('writing_file', 'zh-Hans')).toBe('正在写入文件');
        expect(assistantLiveActivityLabel('editing_file', 'zh-Hans')).toBe('正在编辑文件');
        expect(assistantLiveActivityLabel('thinking', 'en')).toBe('Thinking');
        expect(assistantLiveActivityLabel('writing_file', 'zh-Hant')).toBe('正在寫入檔案');
    });

    it('puts coding live sheen on the last thought only when it is the current last item', () => {
        const timeline = [
            { kind: 'thinking' },
            { kind: 'progress' },
            { kind: 'thinking' },
        ];
        expect(codingTimelineLiveThoughtIndex(timeline, true)).toBe(2);
        expect(codingTimelineLiveThoughtIndex(timeline, false)).toBe(-1);
        expect(codingTimelineLiveThoughtIndex([{ kind: 'thinking' }, { kind: 'progress' }], true)).toBe(-1);
        expect(codingTimelineLiveThoughtIndex([
            { kind: 'thinking', content: 'Earlier.' },
            { kind: 'progress' },
        ], true, 'calling_tool')).toBe(0);
        expect(codingTimelineLiveThoughtIndex([
            { kind: 'thinking', content: 'Earlier.' },
            { kind: 'progress' },
        ], true, 'editing_file')).toBe(-1);
        expect(codingTimelineLiveThoughtIndex([{ kind: 'progress' }], true, 'calling_tool')).toBe(-1);
        expect(codingTimelineLiveThoughtIndex([], true)).toBe(-1);
        expect(codingTimelineLiveThoughtIndex(undefined, true)).toBe(-1);
        expect(codingTimelineLastThoughtIndex(timeline)).toBe(2);
        expect(codingTimelineLastThoughtIndex([{ kind: 'thinking' }, { kind: 'progress' }])).toBe(0);
        expect(codingTimelineLastThoughtIndex([
            { kind: 'thinking', content: 'Earlier.' },
            { kind: 'thinking', content: '   ' },
        ])).toBe(0);
        expect(codingTimelineLastThoughtIndex([{ kind: 'progress' }])).toBe(-1);
        expect(codingTimelineLastThoughtIndex(undefined)).toBe(-1);
        expect(codingTimelineLastThoughtIndex([
            { kind: 'thinking', content: 'Earlier.' },
            { kind: 'thinking', content: '-' },
        ])).toBe(0);
        expect(codingTimelineLastThoughtIndex([
            { kind: 'thinking', content: 'Earlier.' },
            { kind: 'thinking', content: '\n\n---\n### T3: title\n' },
        ])).toBe(0);
        expect(codingThoughtTextIsBlank(undefined)).toBe(false);
        expect(codingThoughtTextIsBlank('- Let me look at the kernel.')).toBe(false);
        expect(codingThoughtTextIsBlank('---')).toBe(true);
        expect(codingThoughtTextIsBlank('\n\n')).toBe(true);
        expect(codingThoughtDeltaIsChrome('\n\n')).toBe(false);
        expect(codingThoughtDeltaIsChrome('\n\n---\n### T3: title\n')).toBe(true);
        expect(codingThoughtDeltaIsChrome('-')).toBe(false);
        expect(codingThoughtDeltaIsChrome('---')).toBe(false);
        expect(codingThoughtDeltaIsChrome('-\n')).toBe(true);
        expect(codingThoughtDeltaIsChrome('### T3: title')).toBe(false);
        expect(codingThoughtDeltaIsChrome('### T3. The kernel is slow.\n')).toBe(false);
        expect(codingThoughtDeltaIsChrome('### T3：标题\n')).toBe(true);
        expect(codingThoughtDeltaIsChrome('- Let me look at the kernel.')).toBe(false);
        expect(codingThoughtTextIsBlank('### T3. The kernel is slow.')).toBe(false);
        expect(stripCodingThoughtChrome('### T3. The kernel is slow.')).toBe('### T3. The kernel is slow.');
        expect(stripCodingThoughtChrome('\n\n---\n### T3: title\n\nLook at the kernel.\n')).toBe('Look at the kernel.');
        expect(stripCodingThoughtChrome('```\n---\n### T3: title\n```\nAfter.')).toBe('```\n---\n### T3: title\n```\nAfter.');
        expect(stripCodingThoughtChrome('Intro\n---\n```\n---\n```\nAfter.')).toBe('Intro\n```\n---\n```\nAfter.');
        expect(codingThoughtTextIsBlank(`${'Later prose. '.repeat(40)}\n---`)).toBe(false);
        expect(codingThoughtDeltaIsChrome('```\n---\n```')).toBe(false);
        expect(codingThoughtHasOpenFence('```\ncode')).toBe(true);
        expect(codingThoughtHasOpenFence('```\ncode\n```')).toBe(false);
        expect(codingThoughtHasOpenFence('```')).toBe(true);
        expect(codingTimelineLiveThoughtIndex([
            { kind: 'thinking', content: 'Earlier.' },
            { kind: 'thinking', content: '-' },
        ], true)).toBe(-1);
    });

    it('keeps a trailing live header for coding tools and ordinary follow-ups', () => {
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在思考',
            liveKind: 'thinking',
            coding: true,
            lastAssistantOwnsLive: true,
            timelineOwnsLiveThought: true,
        })).toBeUndefined();
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在思考',
            liveKind: 'thinking',
            coding: true,
            lastAssistantOwnsLive: false,
            lastMessageRole: 'user',
            timelineOwnsLiveThought: false,
        })).toBeUndefined();
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在访问模型',
            liveKind: 'accessing_model',
            coding: true,
            lastAssistantOwnsLive: false,
            lastMessageRole: 'user',
        })).toBe('正在访问模型');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            answerStarted: true,
            codingProgress: { event: 'tool_finished', detail: 'read_file' },
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            answerStarted: true,
            reasoningText: '• 正在分析任务并开始处理',
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            codingProgress: { event: 'tool_finished', detail: 'read_file' },
        })).toBe('thinking');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            thoughtIsCurrent: true,
            codingProgress: { event: 'tool_finished', detail: 'read_file' },
        })).toBe('thinking');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            hasReasoning: true,
            thoughtIsCurrent: false,
            codingProgress: { event: 'tool_finished', detail: 'read_file' },
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            hasReasoning: true,
            thoughtIsCurrent: false,
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            thoughtIsCurrent: false,
            reasoningText: '• 正在分析任务并开始处理\n先看实现。',
        })).toBe('accessing_model');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            thoughtIsCurrent: false,
            progressMessages: [{ content: 'Coding Agent Event: {"agent":"coding","event":"tool_finished","detail":"read_file"}' }],
        })).toBe('accessing_model');
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在编辑文件',
            liveKind: 'editing_file',
            coding: true,
            lastAssistantOwnsLive: true,
            timelineOwnsLiveThought: false,
        })).toBe('正在编辑文件');
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在调用工具',
            liveKind: 'calling_tool',
            coding: true,
            lastAssistantOwnsLive: true,
            timelineOwnsLiveThought: true,
        })).toBeUndefined();
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在调用工具 todo_write',
            liveKind: 'calling_tool',
            coding: true,
            lastAssistantOwnsLive: true,
            timelineOwnsLiveThought: false,
            bubbleHostsLiveTitle: true,
        })).toBeUndefined();
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在调用工具 todo_write',
            liveKind: 'calling_tool',
            coding: true,
            lastAssistantOwnsLive: true,
            timelineOwnsLiveThought: false,
        })).toBe('正在调用工具 todo_write');
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在编辑文件',
            liveKind: 'editing_file',
            coding: true,
            lastAssistantOwnsLive: true,
            timelineOwnsLiveThought: false,
            bubbleHostsLiveTitle: true,
        })).toBeUndefined();
        expect(codingBubbleHostsLiveTitle(undefined, true)).toBe(false);
        expect(codingBubbleHostsLiveTitle({ reasoningLive: true, content: '' }, false)).toBe(false);
        expect(codingBubbleHostsLiveTitle({ reasoningLive: true, content: '已开始作答' }, true)).toBe(true);
        expect(codingBubbleHostsLiveTitle({ reasoningLive: true, content: '已开始作答' }, true, false)).toBe(false);
        expect(codingBubbleHostsLiveTitle({ content: '已开始作答' }, true)).toBe(false);
        expect(codingBubbleHostsLiveTitle({ content: '已开始作答' }, true, true, 'calling_tool')).toBe(true);
        expect(codingBubbleHostsLiveTitle({ content: '已开始作答' }, true, true, 'thinking')).toBe(false);
        expect(codingBubbleHostsLiveTitle({ content: '已开始作答' }, true, true, 'editing_file')).toBe(false);
        expect(codingShownLiveLabel(true, '正在调用工具 todo_write', 'calling_tool', { content: '已开始作答' })).toBe('正在调用工具 todo_write');
        expect(codingShownLiveLabel(true, '正在思考', 'thinking', { content: '已开始作答' })).toBeUndefined();
        expect(codingShownLiveLabel(true, '正在编辑文件', 'editing_file', { content: '已开始作答' })).toBeUndefined();
        expect(codingShownLiveLabel(true, '正在编辑文件', 'editing_file', { reasoningLive: true, content: '' })).toBe('正在编辑文件');
        expect(codingLiveAnswerStarted({ content: '\n\n<!--maclaw-tool:call-1-->\n\n' })).toBe(false);
        expect(codingLiveReasoningCue({ role: 'assistant', content: '\n\n<!--maclaw-tool:call-1-->\n\n', reasoning: '• 正在分析任务并开始处理' }).answerProse).toBe(false);
        expect(codingLiveAnswerStarted({ content: '已写了一部分。\n\n<!--maclaw-tool:call-1-->' })).toBe(true);
        expect(codingLiveAnswerStarted({ reasoningLive: true, content: '已写了一部分。' })).toBe(false);
        expect(codingLiveAnswerStarted({ reasoningLive: false, content: '' })).toBe(true);
        expect(codingBubbleHostsLiveTitle({ reasoningLive: false, content: '' }, true)).toBe(false);
        expect(codingBubbleHostsLiveTitle({ reasoningLive: true, content: '', codingTimeline: [{}] }, true)).toBe(false);
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在思考',
            coding: true,
            lastAssistantOwnsLive: false,
            lastMessageRole: 'user',
        })).toBeUndefined();
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在思考',
            liveKind: 'thinking',
            coding: false,
            lastAssistantOwnsLive: true,
            lastMessageRole: 'assistant',
        })).toBeUndefined();
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在思考',
            liveKind: 'thinking',
            coding: false,
            lastAssistantOwnsLive: false,
            lastMessageRole: 'user',
        })).toBe('正在思考');
        expect(isGenericCodingLiveKind('thinking')).toBe(true);
        expect(isGenericCodingLiveKind('preparing')).toBe(false);
        expect(isGenericCodingLiveKind('syncing_context')).toBe(false);
        expect(isGenericCodingLiveKind('analyzing')).toBe(false);
        expect(isGenericCodingLiveKind('accessing_model')).toBe(false);
        expect(isGenericCodingLiveKind('editing_file')).toBe(false);
        expect(resolveStandaloneLiveActivityLabel({
            liveLabel: '正在分析任务',
            liveKind: 'analyzing',
            coding: true,
            lastAssistantOwnsLive: false,
            lastMessageRole: 'user',
        })).toBe('正在分析任务');
    });

    it('formats the live object after the action without changing the action copy', () => {
        expect(assistantLiveActivityLabel('accessing_model', 'zh-Hans')).toBe('正在访问模型');
        expect(assistantLiveActivityObject('accessing_model', 'zh-Hans', {
            providerName: 'hub-official',
            modelId: 'auto',
            isHubService: true,
        })).toBe('MaClaw官方 auto 模型');
        expect(assistantLiveActivityObject('accessing_model', 'en', {
            providerName: 'hub-official',
            modelId: 'auto',
            isHubService: true,
        })).toBe('MaClaw Official auto');
        expect(assistantLiveActivityObject('accessing_model', 'mn', {
            providerName: '智谱编程',
            modelId: 'glm-5.3',
        })).toBe('Zhipu glm-5.3 загвар');
        expect(assistantLiveActivityObject('accessing_model', 'mn', {
            providerName: 'hub-official',
            modelId: 'auto',
            isHubService: true,
        })).toBe('MaClaw auto загвар');
        expect(assistantLiveActivityObject('calling_tool', 'zh-Hans', { toolName: 'ssh' })).toBe('');
        expect(assistantLiveActivityObject('calling_tool', 'zh-Hans', { toolName: 'nsfc-figure' })).toBe('');
        expect(assistantLiveActivityObject('remote_exec', 'zh-Hans', { toolName: 'ssh' })).toBe('ssh 工具');
        expect(assistantLiveActivityObject('fetching_page', 'zh-Hans', { toolName: 'web_fetch' })).toBe('');
        expect(assistantLiveActivityObject('listing_dir', 'zh-Hans', { toolName: 'list_dir' })).toBe('');
        expect(assistantLiveActivityObject('searching_files', 'zh-Hans', { toolName: 'glob', target: '**/*.go' })).toBe('**/*.go');
        expect(assistantLiveActivityObject('reading_file', 'zh-Hans', { toolName: 'read_file', target: 'snake.cpp' })).toBe('snake.cpp');
        expect(assistantLiveActivityObject('editing_file', 'zh-Hans', { toolName: 'edit_file', target: 'snake.cpp' })).toBe('snake.cpp');
        expect(assistantLiveActivityObject('running_command', 'zh-Hans', { toolName: 'bash', target: 'git status' })).toBe('git status');
        expect(assistantLiveActivityObject('reading_file', 'zh-Hans', { toolName: 'read_file' })).toBe('');
        expect(assistantLiveActivityObject('exploring_source', 'zh-Hans', { toolName: 'code_navigation', target: 'main.go' })).toBe('main.go');
        expect(assistantLiveActivityLabel('exploring_source', 'zh-Hans')).toBe('正在探索源码');
        expect(assistantLiveActivityFromToolName('code_navigation')).toBe('exploring_source');
        expect(resolveAssistantLiveActivity({
            streaming: true,
            busy: true,
            codingProgress: { event: 'tool_started', detail: 'bash', command: 'codegraph node src/main.go', target: 'src/main.go' },
        })).toBe('exploring_source');
        expect(assistantLiveActivityObject('fetching_page', 'zh-Hans', { toolName: 'download_file' })).toBe('download_file 工具');
        expect(assistantLiveActivityObject('thinking', 'zh-Hans', { modelId: 'auto', toolName: 'ssh' })).toBe('');
    });

    it('names the contacted profile instead of the first provider default', () => {
        const providers = [
            { name: '智谱编程', model: 'glm-5.3-flash', isHubService: false },
            { name: 'Custom1', model: 'deepseek-v4.1-flash', isHubService: false },
        ];
        expect(resolveLiveModelTarget({
            contactProviderName: 'Custom1',
            contactModelId: 'deepseek-v4.1-flash',
            providers,
        })).toEqual({ providerName: 'Custom1', modelId: 'deepseek-v4.1-flash', isHubService: false });
        expect(resolveLiveModelTarget({ currentModel: '', providers })).toEqual({
            providerName: '',
            modelId: '',
            isHubService: false,
        });
        expect(resolveLiveModelTarget({
            currentModel: 'auto',
            providers: [{ name: 'hub-official', model: 'auto', isHubService: true }],
        })).toEqual({ providerName: 'hub-official', modelId: 'auto', isHubService: true });
        expect(resolveLiveModelTarget({
            currentModel: 'deepseek-v4.1-flash',
            providers: [
                { name: '智谱编程', model: 'glm-5.3-flash' },
                { name: 'Custom1', model: 'deepseek-v4.1-flash' },
            ],
        }).providerName).toBe('Custom1');
        expect(resolveLiveModelTarget({
            contactProviderName: 'OpenCode',
            contactModelId: 'hy4-flash-free',
            taskProviderName: 'WorkBuddy 国内版',
            taskModelId: 'hy4flash-free',
        })).toEqual({ providerName: 'WorkBuddy 国内版', modelId: 'hy4flash-free', isHubService: false });
    });

    it('prefers the coding model over the review model for coding-task live activity', () => {
        // Coding task with distinct coding & review models: live status must name the coding model.
        const codingPin = resolveTaskLiveModelPin({
            known: true,
            taskFollows: false,
            taskProviderName: 'Gemini Ultra',
            taskModelId: 'gemini-4-neon',
            taskIsHubService: false,
            taskCoding: {
                providerName: 'MiniMax Code',
                model: 'DeepSeek-Flash',
                isHubService: false,
            },
        });
        expect(resolveLiveModelTarget({
            contactProviderName: 'Gemini Ultra',
            contactModelId: 'gemini-helium',
            ...codingPin,
        })).toEqual({ providerName: 'MiniMax Code', modelId: 'DeepSeek-Flash', isHubService: false });

        // Coding task where review is pinned and coding has hub official service: keeps isHubService.
        expect(resolveTaskLiveModelPin({
            known: true,
            taskFollows: false,
            taskProviderName: 'Gemini Ultra',
            taskModelId: 'gemini-4-neon',
            taskCoding: {
                providerName: 'MaClaw官方',
                model: 'auto',
                isHubService: true,
            },
        })).toEqual({ taskProviderName: 'MaClaw官方', taskModelId: 'auto', taskIsHubService: true });

        // Coding task with empty coding pair must not leak the review pin.
        expect(resolveTaskLiveModelPin({
            known: true,
            taskFollows: false,
            taskProviderName: 'Gemini Ultra',
            taskModelId: 'gemini-4-neon',
            taskCoding: { providerName: '', model: '' },
        })).toEqual({});

        // Unsettled task choice returns empty pin.
        expect(resolveTaskLiveModelPin({
            known: false,
            taskFollows: false,
            taskProviderName: 'Gemini Ultra',
            taskModelId: 'gemini-4-neon',
            taskCoding: { providerName: 'MiniMax Code', model: 'DeepSeek-Flash' },
        })).toEqual({});

        // Non-coding (chat) task still uses the task pin when not following assignment.
        expect(resolveTaskLiveModelPin({
            known: true,
            taskFollows: false,
            taskProviderName: 'WorkBuddy 国内版',
            taskModelId: 'hy4flash-free',
            taskIsHubService: false,
        })).toEqual({ taskProviderName: 'WorkBuddy 国内版', taskModelId: 'hy4flash-free', taskIsHubService: false });

        expect(resolveTaskLiveModelPin({
            known: true,
            taskFollows: true,
            taskProviderName: 'WorkBuddy 国内版',
            taskModelId: 'hy4flash-free',
        })).toEqual({});
    });

    it('holds the model for a running turn and waits until the task choice is ready', () => {
        const assigned = { providerName: 'OpenCode', modelId: 'hy4-flash-free', isHubService: false };
        const pinned = { providerName: 'WorkBuddy 国内版', modelId: 'hy4flash-free', isHubService: false };
        const edited = { providerName: 'WorkBuddy 国内版', modelId: 'glm-5.3', isHubService: false };
        expect(latchLiveModel(null, true, false, assigned)).toEqual({ held: null, value: assigned });
        const started = latchLiveModel(null, true, true, pinned);
        expect(started).toEqual({ held: pinned, value: pinned });
        expect(latchLiveModel(started.held, true, true, edited)).toEqual({ held: pinned, value: pinned });
        expect(latchLiveModel(started.held, true, false, edited)).toEqual({ held: pinned, value: pinned });
        expect(latchLiveModel(started.held, false, true, edited)).toEqual({ held: null, value: edited });
        const empty = { providerName: '', modelId: '', isHubService: false };
        const skipped = latchLiveModel(null, true, true, empty);
        expect(skipped).toEqual({ held: null, value: empty });
        expect(latchLiveModel(skipped.held, true, true, pinned)).toEqual({ held: pinned, value: pinned });
        const unnamed = { providerName: '', modelId: 'hy4flash-free', isHubService: false };
        const named = { providerName: 'WorkBuddy 国内版', modelId: 'hy4flash-free', isHubService: true };
        const partial = latchLiveModel(null, true, true, unnamed);
        expect(latchLiveModel(partial.held, true, true, named)).toEqual({ held: named, value: named });
        const otherProvider = { providerName: 'Other', modelId: 'hy4flash-free', isHubService: true };
        expect(latchLiveModel(named, true, true, otherProvider)).toEqual({ held: named, value: named });
    });

    it('reads the in-flight tool name from coding events and progress lines', () => {
        expect(extractInFlightToolName({
            codingProgress: { event: 'tool_started', detail: 'ssh' },
        })).toBe('ssh');
        expect(extractInFlightToolName({
            progressMessages: [{ content: '正在执行工具: web_fetch' }],
        })).toBe('web_fetch');
        expect(extractInFlightToolName({
            progressMessages: [{ content: '工具 · bash' }],
        })).toBe('bash');
        expect(extractInFlightToolName({
            progressMessages: [{ content: '工具 · 执行命令 (bash)\nls -la' }],
        })).toBe('bash');
        expect(extractInFlightToolName({
            progressMessages: [{ content: '工具 · 写入文件' }],
        })).toBe('');
        expect(extractInFlightToolName({
            reasoningText: '[Status] 正在执行工具: ssh',
        })).toBe('ssh');
        expect(extractInFlightToolName({
            progressMessages: [
                { content: '正在执行工具: web_fetch' },
                { content: '正在执行工具，请稍候...' },
            ],
        })).toBe('');
        expect(extractInFlightToolName({
            reasoningText: '[Status] 正在执行工具: web_fetch\nNeed to inspect the host.',
        })).toBe('');
    });

    it('maps live activity kinds to the process icon each operation wears', () => {
        expect(assistantLiveActivityIconKind('accessing_model')).toBe('model');
        expect(assistantLiveActivityIconKind('thinking')).toBe('brain');
        expect(assistantLiveActivityIconKind('analyzing')).toBe('brain');
        expect(assistantLiveActivityIconKind('running_command')).toBe('run');
        expect(assistantLiveActivityIconKind('remote_exec')).toBe('run');
        expect(assistantLiveActivityIconKind('reading_file')).toBe('read');
        expect(assistantLiveActivityIconKind('writing_file')).toBe('write');
        expect(assistantLiveActivityIconKind('generating_pdf')).toBe('write');
        expect(assistantLiveActivityIconKind('editing_file')).toBe('edit');
        expect(assistantLiveActivityIconKind('checking_diff')).toBe('edit');
        expect(assistantLiveActivityIconKind('listing_dir')).toBe('find');
        expect(assistantLiveActivityIconKind('searching_files')).toBe('find');
        expect(assistantLiveActivityIconKind('searching_content')).toBe('search');
        expect(assistantLiveActivityIconKind('searching_web')).toBe('search');
        expect(assistantLiveActivityIconKind('updating_todo')).toBe('todo');
        expect(assistantLiveActivityIconKind('exploring_source')).toBe('explore');
        expect(assistantLiveActivityIconKind('fetching_page')).toBe('web');
        expect(assistantLiveActivityIconKind('using_browser')).toBe('web');
        expect(assistantLiveActivityIconKind('delegating')).toBe('agent');
        // Kinds the process set does not draw keep the generic tool wrench.
        expect(assistantLiveActivityIconKind('calling_tool')).toBe('other');
        expect(assistantLiveActivityIconKind('preparing')).toBe('other');
        expect(assistantLiveActivityIconKind('screenshot')).toBe('other');
    });

    it('resolves a host-authored label back to its activity kind', () => {
        // Host labels and streamed events must resolve to the same kind, so
        // the live prefix fragment wears the same mark either way.
        expect(assistantLiveActivityKindForLabel('正在提取网页')).toBe('fetching_page');
        expect(assistantLiveActivityKindForLabel('正在访问模型')).toBe('accessing_model');
        expect(assistantLiveActivityKindForLabel('正在执行命令')).toBe('running_command');
        expect(assistantLiveActivityKindForLabel('正在搜索网络')).toBe('searching_web');
        expect(assistantLiveActivityKindForLabel('正在查找')).toBe('searching_files');
        expect(assistantLiveActivityKindForLabel('run command')).toBe('running_command');
        expect(assistantLiveActivityKindForLabel('正在做一件说不清的事')).toBeNull();
        expect(assistantLiveActivityKindForLabel('')).toBeNull();
    });

    it('names the review-slot advisor wait and watches its model only when one is pending', () => {
        expect(assistantLiveActivityFromToolName('consult_advisor')).toBe('consulting_advisor');
        expect(assistantLiveActivityLabel('consulting_advisor', 'zh-Hans')).toBe('正在咨询顾问');
        expect(assistantLiveActivityLabel('consulting_advisor', 'zh-Hant')).toBe('正在諮詢顧問');
        expect(assistantLiveActivityLabel('consulting_advisor', 'en')).toBe('Consulting advisor');
        expect(assistantLiveActivityIconKind('consulting_advisor')).toBe('advisor');
        expect(assistantLiveActivityObject('consulting_advisor', 'zh-Hans', { target: 'MiniMax-M4' })).toBe('MiniMax-M4');
        expect(parseLiveActivityFromProgressText(
            'Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"consult_advisor","model":"MiniMax-M4"}',
        )).toBe('consulting_advisor');
        expect(parseLiveActivityFromProgressText(
            'Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"consult_advisor"}',
        )).toBe('calling_tool');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: { event: 'tool_started', detail: 'consult_advisor', model: 'MiniMax-M4' },
        })).toBe('consulting_advisor');
        expect(resolveAssistantLiveActivity({
            streaming: false,
            busy: true,
            codingProgress: { event: 'tool_started', detail: 'consult_advisor' },
        })).toBe('calling_tool');
        // After the answer starts, the advisor wait stays at the same level
        // as a generic tool call instead of vanishing.
        expect(codingShownLiveLabel(true, '正在咨询顾问', 'consulting_advisor', { content: '已开始作答' }))
            .toBe('正在咨询顾问');
        expect(codingBubbleHostsLiveTitle({ content: '已开始作答' }, true, true, 'consulting_advisor')).toBe(true);
        expect(codingTimelineLiveThoughtIndex(
            [{ kind: 'thinking', content: '先问顾问。' }, { kind: 'progress', content: 'x' }],
            true,
            'consulting_advisor',
        )).toBe(0);
    });
});

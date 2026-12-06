import { describe, expect, it } from 'vitest';
import { parkReplacedStreamInReasoning } from '../assistantReasoningBody';
import { resolveFinalRoundContent, responseIsQuietContinuation, terminalAssistantResult, terminalAssistantResultStatus, type ChatMessage } from '../useAIAssistant';

/**
 * Reasoning-trail collapse: when a turn carries a reasoning trail (the
 * collapsible 思考过程 panel), the completed bubble must shrink to the clean
 * final answer instead of preserving the full multi-round streamed
 * accumulation (Layer 3 endsWith). The intermediate round chatter piled up
 * as widely-spaced stale paragraphs in the completed message.
 */
describe('resolveFinalRoundContent — reasoning-trail collapse', () => {
    const makeMessage = (content: string, reasoning?: string): ChatMessage => ({
        id: 'msg-reasoning-collapse',
        role: 'assistant',
        content,
        reasoning,
        timestamp: Date.now(),
    });

    it('shows the host handoff note instead of the longer streamed reply', () => {
        const note = '剩余工作已继续处理，完成后会发到这个对话。';
        const streamed = '后台执行通道没有启动成功。配图还没准备好，你再说一句继续做配图版我就去抓九张有授权的照片。\n\n<!--maclaw-tool:call-1-->\n\n这一步先停在这里。';
        const message = {
            ...makeMessage(streamed, 'dispatch was not in the tool list'),
            toolCalls: [{ id: 'call-1', name: 'bash', action: '执行命令', detail: 'curl' }],
        };
        expect(resolveFinalRoundContent(message, { text: note, response_source: 'chat_task_handoff' })).toBe(note);
    });

    it('does not close an automatic continuation with a failure sentence', () => {
        const message = {
            ...makeMessage(''),
            codingTimeline: [{
                id: 'row-1',
                sequence: 1,
                kind: 'progress' as const,
                content: 'edit source/qmsrcdet_msa.cpp',
                timestamp: Date.now(),
            }],
            toolCalls: [{ id: 'call-1', name: 'edit_file', action: '修改文件', detail: 'qmsrcdet_msa.cpp' }],
        };
        const response = {
            text: '',
            error: '',
            response_source: 'session_round_continuation',
            trace_status: 'failed',
        };
        expect(resolveFinalRoundContent(message, response)).toBe('');
        expect(terminalAssistantResult(message, {
            ...response,
            text: '任务运行错误 T1，300 轮迭代，322 次工具调用\n\nmax iterations reached',
            error: 'max iterations reached',
        })).toBeUndefined();
        expect(terminalAssistantResultStatus(message, response)).toBeUndefined();
        expect(terminalAssistantResultStatus(message, { ...response, text: 'Task cancelled: 部署 qwen' })).toBeUndefined();
        expect(responseIsQuietContinuation(response)).toBe(true);
        expect(responseIsQuietContinuation({ ...response, text: '接着做。' })).toBe(true);
        expect(responseIsQuietContinuation({ ...response, text: '编译失败' })).toBe(false);
    });

    it('keeps the host handoff note when the same turn also delivers a file', () => {
        const note = '剩余工作已继续处理，完成后会发到这个对话。';
        const streamed = '后台执行通道没有启动成功。\n\n<!--maclaw-tool:call-1-->\n\n配图还没准备好。';
        const message = {
            ...makeMessage(streamed),
            toolCalls: [{ id: 'call-1', name: 'bash', action: '执行命令', detail: 'curl' }],
        };
        expect(resolveFinalRoundContent(message, {
            text: note,
            response_source: 'chat_task_handoff',
            local_file_path: 'C:\\artifacts\\deck.pptx',
            local_file_paths: ['C:\\artifacts\\deck.pptx'],
        })).toBe(note);
    });

    it('keeps tool-call markers when the official answer replaces the running transcript', () => {
        const finalText = '接口需要登录，这一步已经改走浏览器。后面补上完整说明，避免被当成短片段而整段保留中间过程。';
        const streamed = '先用命令试一次。\n\n<!--maclaw-tool:call-1-->\n\n命令被拦住了。';
        const result = resolveFinalRoundContent(
            makeMessage(streamed, 'The user wants a video download. Let me try bash first.'),
            { text: finalText, response_source: 'agent_loop' },
        );
        expect(result).toContain('<!--maclaw-tool:call-1-->');
        expect(result).toContain('先用命令试一次。');
        expect(result).toContain(finalText);
        expect(terminalAssistantResult({
            ...makeMessage(streamed, 'The user wants a video download. Let me try bash first.'),
            toolCalls: [{ id: 'call-1', name: 'bash', action: '执行命令', detail: 'curl' }],
        }, { text: finalText, response_source: 'agent_loop' })).toBe(finalText);
        const withCall = {
            ...makeMessage(streamed),
            toolCalls: [{ id: 'call-1', name: 'bash', action: '执行命令', detail: 'curl' }],
        };
        expect(terminalAssistantResultStatus(withCall, { text: finalText, trace_status: 'failed' })).toBe('incomplete');
        expect(terminalAssistantResultStatus(withCall, { text: finalText, trace_status: 'ok' })).toBe('completed');
        expect(terminalAssistantResultStatus(withCall, { text: 'Task cancelled: 在 192.168.1.202 znsoft sunion12', trace_status: 'running' })).toBe('incomplete');
        expect(terminalAssistantResultStatus(makeMessage('Task cancelled: 部署 qwen'), { text: 'Task cancelled: 部署 qwen' })).toBe('incomplete');
        expect(terminalAssistantResultStatus(makeMessage('Task cancelled: 在 192.168.1.202 znsoft sunion12'), { text: 'Task cancelled: 在 192.168.1.202 znsoft sunion12', trace_status: 'completed' })).toBe('completed');
        expect(terminalAssistantResultStatus(withCall, { text: 'Task cancelled: 在 192.168.1.202 znsoft sunion12', trace_status: 'ok' })).toBe('completed');
        expect(terminalAssistantResultStatus(withCall, { text: 'Task cancelled: 部署 qwen', trace_status: 'succeeded' })).toBe('completed');
        expect(terminalAssistantResultStatus(makeMessage('部署还在进行。'), { text: '部署还在进行。', trace_status: 'success' })).toBeUndefined();
        expect(terminalAssistantResultStatus(withCall, { text: 'Task cancelled: 部署 qwen', trace_status: 'exited' })).toBe('incomplete');
        expect(terminalAssistantResultStatus(makeMessage('部署还在进行。'), { text: '部署还在进行。', trace_status: 'cancelled' })).toBe('incomplete');
        expect(terminalAssistantResultStatus(makeMessage('部署还在进行。'), { text: '部署还在进行。', trace_status: 'running' })).toBeUndefined();
        expect(terminalAssistantResult(withCall, { text: '', error: '写入日志失败' })).toBe('写入日志失败');
        expect(terminalAssistantResultStatus(withCall, { text: '日志已保存一半。', error: '写入日志失败' })).toBe('incomplete');
        expect(terminalAssistantResult(withCall, { text: '日志已保存一半。', error: '写入日志失败' })).toBe('日志已保存一半。\n\n写入日志失败');
        expect(terminalAssistantResult(withCall, { text: '先从 GitHub 上取一份目录清单。', error: 'no_progress' })).toBe('先从 GitHub 上取一份目录清单。');
        expect(terminalAssistantResultStatus(withCall, { text: '先从 GitHub 上取一份目录清单。', error: 'no_progress' })).toBe('incomplete');
    });

    it('does not repeat the official answer when it is already in the tool transcript', () => {
        const finalText = '接口需要登录，这一步已经改走浏览器。';
        const streamed = `先用命令试一次。\n\n<!--maclaw-tool:call-1-->\n\n${finalText}`;
        const result = resolveFinalRoundContent(
            makeMessage(streamed, 'The user wants a video download.'),
            { text: finalText, response_source: 'agent_loop' },
        );
        expect(result).toBe(streamed);
    });

    it('collapses to finalText when the turn streamed a reasoning trail', () => {
        const finalText = '看来生成PPT的工具当前不可用。让我为你整理一份完整的布偶宝宝5岁生日PPT内容，你可以直接复制到PowerPoint或Canva中制作：……（完整长答复）';
        const streamed = '找到了布偶猫图片资源。\n\noffice工具被拒绝了。\n\n' + finalText;
        const message = makeMessage(streamed, '先搜索图片资源。再尝试生成 PPT。');
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'agent_loop' });
        expect(result).toBe(finalText);
    });

    it('collapses when only the terminal response carries reasoning', () => {
        const finalText = '这是最终答复，包含完整的交付内容与后续建议，足够长以避免触发片段保护。';
        const streamed = '中间过程叙述\n\n' + finalText;
        const message = makeMessage(streamed);
        const result = resolveFinalRoundContent(message, { text: finalText, reasoning: '最终一轮的思考' });
        expect(result).toBe(finalText);
    });

    it('still preserves accumulated streamed content when no reasoning trail exists', () => {
        const finalText = '这是最终答复，包含完整的交付内容与后续建议，足够长以避免触发片段保护。';
        const streamed = '中间过程\n\n' + finalText;
        const message = makeMessage(streamed);
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'agent_loop' });
        expect(result).toBe(streamed);
    });

    it('does not treat host status bullets as a reasoning trail for Layer 3 collapse', () => {
        const finalText = '这是最终答复，包含完整的交付内容与后续建议，足够长以避免触发片段保护。';
        const streamed = '中间过程\n\n' + finalText;
        const message = makeMessage(streamed, '• 已接收任务\n• 正在准备执行路径');
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'agent_loop' });
        expect(result).toBe(streamed);
    });

    it('keeps the official coding-stage report when the stream is much longer', () => {
        const report = '第 3 步（S2）已完成并归档。本步的核心产出如下。';
        const streamed = `<!--maclaw-tool:call-1-->\n\n${'工作过程'.repeat(40)}`;
        expect(streamed.length).toBeGreaterThanOrEqual(report.length * 2);
        const message: ChatMessage = {
            ...makeMessage(streamed),
            codingTimeline: [{ id: 't1', sequence: 1, kind: 'thinking', content: '先核对指标。', timestamp: 1 }],
            fields: [{ label: 'Turn', value: 'reasoning · primary' }],
        };
        const result = resolveFinalRoundContent(message, { text: report, response_source: 'agent_loop' });
        expect(result).toBe(report);
        expect(result).not.toContain('maclaw-tool');
    });

    it('does not lift reasoning into the body on a coding-agent turn', () => {
        const finalText = '评审意见上一条已给出。是否需要英文版？';
        const reasoning = 'Major comment: missing scratch-prompt baseline. '.repeat(20);
        const message: ChatMessage = {
            ...makeMessage(finalText, reasoning),
            pendingCodingThoughts: [{
                id: 't1',
                sequence: 1,
                kind: 'thinking',
                content: reasoning,
                timestamp: Date.now(),
            }],
        };
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'agent_loop' });
        expect(result).toBe(finalText);
        expect(result).not.toContain('missing scratch-prompt baseline');
    });

    it('keeps the streamed answer when pending thoughts exist and the last round is a one-line offer', () => {
        const offer = '需要的话，我可以再展开两点：stash 冲突怎么解、以及「用 stash 还是临时分支」怎么选。';
        const answer = '**git stash = 把当前还没提交的改动临时保存起来，让工作区变干净；需要时再把这些改动取回来。**\n\n常用命令：\n\n- git stash pop：取出最近一条并删除该记录';
        const streamed = `${answer}\n\n${offer}`;
        const scratch = "The user asked a simple question and I already answered.\n\nI'll finalize.";
        expect(streamed.length).toBeGreaterThanOrEqual(offer.length * 2);
        const message: ChatMessage = {
            ...makeMessage(streamed, scratch),
            pendingCodingThoughts: [{
                id: 't1',
                sequence: 1,
                kind: 'thinking',
                content: scratch,
                timestamp: Date.now(),
            }],
        };
        const result = resolveFinalRoundContent(message, { text: offer, response_source: 'shared_agent_loop' });
        expect(result).toContain('git stash');
        expect(result).toContain(offer);
        expect(result).not.toContain("I'll finalize");
        const parked = parkReplacedStreamInReasoning(streamed, result, scratch);
        expect(parked).toBe(scratch);
        expect(parked).not.toContain('git stash');
    });

    it('still collapses a short lead-in when pending thoughts exist and the final answer is the long part', () => {
        const finalText = '看来生成PPT的工具当前不可用。让我为你整理一份完整的布偶宝宝5岁生日PPT内容，你可以直接复制到PowerPoint或Canva中制作：……（完整长答复）';
        const streamed = '找到了布偶猫图片资源。\n\noffice工具被拒绝了。\n\n' + finalText;
        const scratch = '先搜索图片资源。再尝试生成 PPT。';
        expect(streamed.length).toBeLessThan(finalText.length * 2);
        const message: ChatMessage = {
            ...makeMessage(streamed, scratch),
            pendingCodingThoughts: [{
                id: 't1',
                sequence: 1,
                kind: 'thinking',
                content: scratch,
                timestamp: 1,
            }],
        };
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'shared_agent_loop' });
        expect(result).toBe(finalText);
    });

    it('keeps a long streamed deliverable when shared_agent_loop final text is a short later fragment', () => {
        const finalText = '已收到该查询优先级指令。';
        const streamed = '## 译文\n' + '检索增强生成通过引入外部知识来提升模型。'.repeat(20) + '\n\n' + finalText;
        expect(streamed.length).toBeGreaterThanOrEqual(finalText.length * 2);
        const result = resolveFinalRoundContent(
            makeMessage(streamed, 'The user wants an English abstract translated into Chinese.'),
            { text: finalText, response_source: 'shared_agent_loop' },
        );
        expect(result).toBe(streamed);
        expect(result).toContain('## 译文');
    });

    it('keeps a restored deliverable when the next round appended a lookup receipt', () => {
        const finalText = '## 译文\n检索增强生成。';
        const streamed = `${finalText}\n\n${'已收到该查询优先级指令。'.repeat(8)}`;
        expect(streamed.length).toBeGreaterThanOrEqual(finalText.length * 2);
        const result = resolveFinalRoundContent(
            makeMessage(streamed, 'The user wants an English abstract translated into Chinese.'),
            { text: finalText, response_source: 'shared_agent_loop' },
        );
        expect(result).toBe(finalText);
    });

    it('keeps a longer continuation that does not acknowledge the lookup nudge', () => {
        const finalText = '## 译文\n检索增强生成。';
        const streamed = `${finalText}\n\n${'补充了一段不涉及检索指令的说明。'.repeat(8)}`;
        expect(streamed.length).toBeGreaterThanOrEqual(finalText.length * 2);
        const result = resolveFinalRoundContent(
            makeMessage(streamed, 'The user wants an English abstract translated into Chinese.'),
            { text: finalText, response_source: 'shared_agent_loop' },
        );
        expect(result).toBe(streamed);
    });

    it('keeps the Layer 2 fragment guard ahead of the reasoning collapse', () => {
        // streamed >= 2x final → final text is a tail fragment, keep the
        // accumulated body even when a reasoning trail exists.
        const finalText = '尾部片段';
        const streamed = '很长的中间过程内容'.repeat(10) + finalText;
        const message = makeMessage(streamed, '思考过程');
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'agent_loop' });
        expect(result).toBe(streamed);
    });

    it('keeps a continuation that mentions the lookup phrase after its opening', () => {
        const finalText = '## 译文\n检索增强生成。';
        const opening = '这里补上实验设置和指标的中文说明。'.repeat(5);
        const streamed = `${finalText}\n\n${opening}查询优先级按原文保留。`;
        expect(opening.length).toBeGreaterThanOrEqual(80);
        expect(streamed.length).toBeGreaterThanOrEqual(finalText.length * 2);
        const result = resolveFinalRoundContent(
            makeMessage(streamed, 'The user wants an English abstract translated into Chinese.'),
            { text: finalText, response_source: 'shared_agent_loop' },
        );
        expect(result).toBe(streamed);
    });

    it('leaves a reasoning-only deliverable in reasoning; the render path owns display lift', () => {
        const finalText = '评审意见上一条已给出。是否需要英文版？';
        const reasoning = 'Major comment: missing scratch-prompt baseline. '.repeat(20);
        const message = makeMessage(finalText, reasoning);
        const result = resolveFinalRoundContent(message, { text: finalText, response_source: 'agent_loop' });
        expect(result).toBe(finalText);
        expect(result).not.toContain('missing scratch-prompt baseline');
    });

    it('does not prepend a long trail onto Layer 2 streamed content at persist time', () => {
        const finalText = '请确认以上方案。';
        const streamed = '这是一份已经足够长的正式答复正文，不应当被思考过程覆盖。'.repeat(30) + '\n\n' + finalText;
        const reasoning = 'Major comment: missing scratch-prompt baseline. '.repeat(20);
        expect(streamed.length).toBeGreaterThanOrEqual(finalText.length * 2);
        const result = resolveFinalRoundContent(makeMessage(streamed, reasoning), {
            text: finalText,
            response_source: 'agent_loop',
        });
        expect(result).toBe(streamed);
        expect(result.startsWith('Major comment:')).toBe(false);
    });
});

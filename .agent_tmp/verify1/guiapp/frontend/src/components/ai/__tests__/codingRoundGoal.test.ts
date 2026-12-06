import { describe, expect, it } from 'vitest';
import { codingRoundGoalTexts, codingRoundRequestText } from '../codingRoundGoal';

const trail = [{ id: 't1' }];

// The goal row names the round. The trail's task title is the engine's
// wording (a plan step, a rewritten prompt); the request the person typed
// is the goal. Engine rows are not requests.
describe('codingRoundGoalTexts', () => {
    it('names the goal with the request the person typed', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '帮我修复渲染入口的缓存失效路径' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('帮我修复渲染入口的缓存失效路径');
    });

    it('keeps each round on the request that started it', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '第一个请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'u2', role: 'user', content: '第二个请求' },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('第一个请求');
        expect(goals.get('a2')).toBe('第二个请求');
    });

    it('does not let a steered row become the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'g1', role: 'user', kind: 'guideInjection', content: '改为优先验证回归' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let a host continuation become the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'h1', role: 'user', hostInitiated: true, content: '目标清单\n正在继续当前步骤' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let the goal checklist become the goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'g1', role: 'user', kind: 'goalChecklist', content: '目标清单' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.has('a1')).toBe(false);
    });

    it('does not let a saved guide receipt become the goal', () => {
        // An older transcript can carry a user-role row holding host text.
        // The kind is the only marker it has.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '原来的请求' },
            { id: 'r1', role: 'user', kind: 'guideReceipt', content: '已接收引导' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('原来的请求');
    });

    it('does not let an injected machine payload become the goal', () => {
        // A structured-form submit or a task panel dismiss is injected into
        // the running round. The producer marks it host-written.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'i1', role: 'user', hostInitiated: true, content: '__agent_view_submit__ {"form":"x"}' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('does not let a /btw side query become the goal', () => {
        // /btw is a question beside the work, not the round's goal.
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'b1', role: 'user', content: '/btw 北京天气' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('does not let a whitespace-only row wipe the previous goal', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '修复缓存失效' },
            { id: 'w1', role: 'user', content: '   ' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('修复缓存失效');
    });

    it('shows only what the person typed, without the host blocks', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '看看这张图\n\n[用户选择的本地文件路径]\nD:\\work\\shot.png' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('看看这张图');
    });

    it('leaves a round without a trail alone', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '请求' },
            { id: 'a1', role: 'assistant', content: '好的' },
        ]);
        expect(goals.size).toBe(0);
    });

    it('does not let an attachment-only send inherit the previous request', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '上一个请求' },
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
            { id: 'u2', role: 'user', content: '[用户选择的本地文件路径]\nD:\\work\\a.txt' },
            { id: 'a2', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.get('a1')).toBe('上一个请求');
        expect(goals.has('a2')).toBe(false);
    });

    it('counts the thoughts streamed before the first tool as a trail', () => {
        const goals = codingRoundGoalTexts([
            { id: 'u1', role: 'user', content: '请求' },
            { id: 'a1', role: 'assistant', content: '', pendingCodingThoughts: [{ id: 'p1' }] },
        ]);
        expect(goals.get('a1')).toBe('请求');
    });

    it('has no goal when nobody typed anything', () => {
        const goals = codingRoundGoalTexts([
            { id: 'a1', role: 'assistant', content: '', codingTimeline: trail },
        ]);
        expect(goals.size).toBe(0);
    });
});

describe('codingRoundRequestText', () => {
    it('leaves clean text untouched', () => {
        expect(codingRoundRequestText('帮我修一下')).toBe('帮我修一下');
    });

    it('drops the file-picker block the composer appends', () => {
        expect(codingRoundRequestText('帮我修一下\n\n[用户选择的本地文件路径]\nD:\\work\\a.txt')).toBe('帮我修一下');
    });

    it('returns nothing for an empty request', () => {
        expect(codingRoundRequestText('')).toBe('');
        expect(codingRoundRequestText('   ')).toBe('');
    });
});

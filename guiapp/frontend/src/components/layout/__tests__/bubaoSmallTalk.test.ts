import fs from 'fs';
import path from 'path';
import { describe, expect, it, beforeEach } from 'vitest';
import {
    commitStewardPlan,
    getStewardTasks,
    isStewardSmallTalkUtterance,
    planStewardTurn,
    resetStewardForTests,
    stewardReplyIsComposable,
    stewardRouteIsEligible,
    stewardSmallTalkCandidate,
    stewardSmallTalkFallbackReply,
} from '../bubaoSteward';

describe('Bubao casual chat (small_talk)', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('classifies greetings, social replies, and meta-chat as small_talk without creating tasks', () => {
        const casualInputs = [
            '你好呀',
            '你好！',
            '布宝，早上好',
            '在吗？',
            'hi',
            'Hello there',
            '谢谢啦',
            '辛苦了',
            '晚安',
            '你是谁',
            '你能做什么？',
            '陪我聊聊天',
            '你好唠点',
            '你好，聊聊',
            '今天怎样?',
            '最近怎么样？',
            'how are you?',
            '唠两句',
            '唠嗑',
            '陪我唠唠',
            'hi let\'s chat',
            '讲个笑话',
            '布宝',
        ];
        for (const text of casualInputs) {
            expect(isStewardSmallTalkUtterance(text), `expected small_talk for "${text}"`).toBe(true);
            const plan = planStewardTurn(text, [], [], 'zh-Hans');
            expect(plan.kind, `plan.kind for "${text}"`).toBe('small_talk');
            expect(plan.needsConfirm).toBe(false);
            expect(stewardRouteIsEligible(plan)).toBe(false);
            expect(stewardReplyIsComposable(plan)).toBe(false);
            const committed = commitStewardPlan(plan, { confirmed: true });
            expect(committed.effects).toEqual([]);
            expect(committed.task).toBeNull();
        }
        expect(getStewardTasks()).toEqual([]);
    });

    it('keeps actionable requests with greetings as create_task', () => {
        const taskInputs = [
            '你好，帮我写一份本周周报',
            '嗨，查一下北京明天天气',
            '帮我写一个贪吃蛇游戏',
            '整理一下这些文档',
            '帮我建个任务：你好呀',
        ];
        for (const text of taskInputs) {
            expect(isStewardSmallTalkUtterance(text), `expected non-small_talk for "${text}"`).toBe(false);
            const plan = planStewardTurn(text, [], [], 'zh-Hans');
            expect(plan.kind, `plan.kind for "${text}"`).toBe('create_task');
        }
    });

    it('uses language-independent structural checks instead of keyword lists so multilingual turns reach the model', () => {
        expect(stewardSmallTalkCandidate('今天好累啊')).toBe(true);
        expect(stewardSmallTalkCandidate('中午吃什么好呢')).toBe(true);
        expect(stewardSmallTalkCandidate('你喜欢猫还是狗')).toBe(true);
        expect(stewardSmallTalkCandidate('こんにちは、調子どう？')).toBe(true);
        expect(stewardSmallTalkCandidate('안녕하세요, 오늘 어때요?')).toBe(true);
        expect(stewardSmallTalkCandidate('Bonjour, comment ça va ?')).toBe(true);
        expect(stewardSmallTalkCandidate('Hola, ¿cómo estás?')).toBe(true);
        expect(stewardSmallTalkCandidate('你觉得 python 和 golang 哪个更好？')).toBe(true);
        expect(stewardSmallTalkCandidate('最近在学 rust，感觉有点难')).toBe(true);
        expect(stewardSmallTalkCandidate('写一段致辞')).toBe(true);
        expect(stewardSmallTalkCandidate('解决下c++中void的用法')).toBe(true);
        expect(stewardSmallTalkCandidate('建个任务盯着这个')).toBe(true);

        expect(stewardSmallTalkCandidate('')).toBe(false);
        expect(stewardSmallTalkCandidate('看看 https://example.com 说了啥')).toBe(false);
        expect(stewardSmallTalkCandidate('```ts\nconst x = 1;\n```')).toBe(false);
        expect(stewardSmallTalkCandidate('帮我看下 D:\\work\\app.log')).toBe(false);
        expect(stewardSmallTalkCandidate('a'.repeat(301))).toBe(false);
    });

    it('keeps greetings with attached files as create_task so files are never dropped', () => {
        const plan = planStewardTurn(
            '你好呀',
            [{ name: 'report.pdf', path: 'D:/report.pdf', kind: 'document' }],
            [],
            'zh-Hans',
        );
        expect(plan.kind).toBe('create_task');
    });

    it('provides warm localized fallback replies when no model is available', () => {
        expect(stewardSmallTalkFallbackReply('你好呀', 'zh-Hans')).toContain('你好呀');
        expect(stewardSmallTalkFallbackReply('今天怎样?', 'zh-Hans')).toContain('挺好的');
        expect(stewardSmallTalkFallbackReply('早安', 'zh-Hans')).toContain('早安');
        expect(stewardSmallTalkFallbackReply('在吗', 'zh-Hans')).toContain('我在呢');
        expect(stewardSmallTalkFallbackReply('收到', 'zh-Hans')).toContain('好嘞');
        expect(stewardSmallTalkFallbackReply('谢谢', 'zh-Hans')).toContain('不客气');
        expect(stewardSmallTalkFallbackReply('你是谁', 'zh-Hans')).toContain('布宝');
        expect(stewardSmallTalkFallbackReply('hello', 'en')).toContain('Hi there');
    });
});

describe('Bubao right task board CSS flex layout', () => {
    it('prevents non-record sections from shrinking behind task records', () => {
        const cssPath = path.resolve(__dirname, '../../../styles/partials/110-mc-app-shell.css');
        const css = fs.readFileSync(cssPath, 'utf8');
        const match = css.match(/\.bubao-board__section\s*\{([^}]*)\}/);
        expect(match).not.toBeNull();
        expect(match![1]).toMatch(/flex\s*:\s*0\s+0\s+auto\s*;/);
    });
});

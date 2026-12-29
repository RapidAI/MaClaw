import { describe, expect, it, vi, beforeEach } from 'vitest';
import {
    dismissNoticeKeys,
    pickPendingAskNotice,
    playDesktopBotAttentionChime,
    pruneResolvedNoticeKeys,
    resetAttentionChimeCooldownForTest,
} from './desktopBotAttentionNotice';

describe('desktopBotAttentionNotice', () => {
    beforeEach(() => {
        resetAttentionChimeCooldownForTest();
    });

    it('surfaces a pending commitment confirmation/choice and skips handoffs', () => {
        const notice = pickPendingAskNotice({
            bots: [
                { id: 'bot_1', title: 'Bot 1' },
                { id: 'bot_2', title: 'Bot 2' },
            ],
            selectedBotId: 'bot_2',
            activeRunsByBot: {
                bot_1: [
                    {
                        run_id: 'run_1',
                        commitment_id: 'c_1',
                        waiting_for_user: true,
                        commitment_pending_ask: {
                            question: '现在要把分支推到 GitHub 并开 PR，可以吗？',
                            input_type: 'confirm',
                            options: ['确认', '取消'],
                            asked_at: '2026-12-29T15:25:45Z',
                        },
                    },
                ],
                bot_2: [
                    {
                        run_id: 'run_2',
                        commitment_id: 'c_2',
                        waiting_for_user: true,
                        commitment_pending_ask: {
                            question: '请在桌面浏览器里完成登录',
                            handoff_answers: true,
                        },
                    },
                ],
            },
            messagesByBot: {},
            dismissedKeys: new Set(),
        });

        expect(notice).not.toBeNull();
        expect(notice?.botId).toBe('bot_1');
        expect(notice?.botTitle).toBe('Bot 1');
        expect(notice?.kind).toBe('confirm');
        expect(notice?.optionCount).toBe(2);
    });

    it('prioritizes background bots over the currently selected bot and respects dismissed keys', () => {
        const first = pickPendingAskNotice({
            bots: [
                { id: 'bot_1', title: 'Bot 1' },
                { id: 'bot_2', title: 'Bot 2' },
            ],
            selectedBotId: 'bot_1',
            activeRunsByBot: {},
            messagesByBot: {
                bot_1: [
                    {
                        id: 'm1',
                        role: 'assistant',
                        askUser: { question: '选择方案', inputType: 'choice', options: ['A', 'B'] },
                    },
                ],
                bot_2: [
                    {
                        id: 'm2',
                        role: 'assistant',
                        askUser: { question: '是否开启自动支付？', inputType: 'choice', options: ['开启', '手动'] },
                    },
                ],
            },
            dismissedKeys: new Set(),
        });
        expect(first?.botId).toBe('bot_2');

        const second = pickPendingAskNotice({
            bots: [
                { id: 'bot_1', title: 'Bot 1' },
                { id: 'bot_2', title: 'Bot 2' },
            ],
            selectedBotId: 'bot_1',
            activeRunsByBot: {},
            messagesByBot: {
                bot_1: [
                    {
                        id: 'm1',
                        role: 'assistant',
                        askUser: { question: '选择方案', inputType: 'choice', options: ['A', 'B'] },
                    },
                ],
                bot_2: [
                    {
                        id: 'm2',
                        role: 'assistant',
                        askUser: { question: '是否开启自动支付？', inputType: 'choice', options: ['开启', '手动'] },
                    },
                ],
            },
            dismissedKeys: new Set([first!.key]),
        });
        expect(second?.botId).toBe('bot_1');
    });

    it('deduplicates the same question across messagesByBot and activeRunsByBot after dismissal', () => {
        const dismissed = new Set<string>();
        const fromMsg = pickPendingAskNotice({
            bots: [{ id: 'bot_1', title: 'Bot 1' }],
            selectedBotId: 'bot_1',
            activeRunsByBot: {},
            messagesByBot: {
                bot_1: [
                    {
                        id: 'm_dup',
                        role: 'assistant',
                        askUser: { question: '是否推送分支到 GitHub？', inputType: 'confirm', options: ['确认', '取消'] },
                    },
                ],
            },
            dismissedKeys: dismissed,
        });
        expect(fromMsg).not.toBeNull();
        dismissNoticeKeys(dismissed, fromMsg!);

        const fromRun = pickPendingAskNotice({
            bots: [{ id: 'bot_1', title: 'Bot 1' }],
            selectedBotId: 'bot_1',
            activeRunsByBot: {
                bot_1: [
                    {
                        run_id: 'run_dup',
                        commitment_id: 'c_dup',
                        waiting_for_user: true,
                        commitment_pending_ask: {
                            question: '是否推送分支到 GitHub？',
                            input_type: 'confirm',
                            options: ['确认', '取消'],
                        },
                    },
                ],
            },
            messagesByBot: {},
            dismissedKeys: dismissed,
        });
        expect(fromRun).toBeNull();

        // Once the first ask is resolved, pruning clears the q:... key so a
        // later task asking the same question surfaces normally again.
        const chimeKeys = new Set<string>([fromMsg!.questionKey]);
        pruneResolvedNoticeKeys({
            bots: [{ id: 'bot_1', title: 'Bot 1' }],
            activeRunsByBot: { bot_1: [] },
            messagesByBot: { bot_1: [] },
            dismissedKeys: dismissed,
            chimeKeys,
        });
        expect(chimeKeys.size).toBe(0);
        const laterAsk = pickPendingAskNotice({
            bots: [{ id: 'bot_1', title: 'Bot 1' }],
            selectedBotId: 'bot_1',
            activeRunsByBot: {},
            messagesByBot: {
                bot_1: [
                    {
                        id: 'm_later',
                        role: 'assistant',
                        askUser: { question: '是否推送分支到 GitHub？', inputType: 'confirm', options: ['确认', '取消'] },
                    },
                ],
            },
            dismissedKeys: dismissed,
        });
        expect(laterAsk).not.toBeNull();
        expect(laterAsk?.key).toBe('msg-ask:bot_1:m_later');
    });

    it('surfaces collab waiting_human/held assignments in the unified dark banner with a compact summary', () => {
        const notice = pickPendingAskNotice({
            bots: [{ id: 'bot_1', title: 'Bot 1' }],
            selectedBotId: 'bot_2',
            activeRunsByBot: {},
            messagesByBot: {},
            collabAssignments: [
                {
                    id: 'asg_1',
                    target_bot: 'bot_1',
                    state: 'waiting_human',
                    last_report: '选关页修复与 v1.0.1 构建都已完成，现在卡在最后一步：合并到 main 与发布 GitHub Release 需要主人当面确认。' + '超长技术排障说明。'.repeat(15),
                },
            ],
            dismissedKeys: new Set(),
        });
        expect(notice).not.toBeNull();
        expect(notice?.botId).toBe('bot_1');
        expect(notice?.question.length).toBeLessThanOrEqual(72);
        expect(notice?.question.endsWith('…')).toBe(true);
    });

    it('debounces Web Audio chime playback and degrades safely without AudioContext', () => {
        const orig = (window as unknown as { AudioContext?: unknown }).AudioContext;
        try {
            delete (window as unknown as { AudioContext?: unknown }).AudioContext;
            expect(playDesktopBotAttentionChime(10_000)).toBe(false);

            const start = vi.fn();
            const stop = vi.fn();
            const connect = vi.fn();
            const close = vi.fn().mockResolvedValue(undefined);
            const MockCtx = vi.fn().mockImplementation(function () {
                return {
                    state: 'running',
                    currentTime: 0,
                    destination: {},
                    createOscillator: () => ({
                        type: 'sine',
                        frequency: { setValueAtTime: vi.fn() },
                        connect,
                        start,
                        stop,
                    }),
                    createGain: () => ({
                        gain: {
                            setValueAtTime: vi.fn(),
                            exponentialRampToValueAtTime: vi.fn(),
                        },
                        connect,
                    }),
                    close,
                };
            });
            (window as unknown as { AudioContext?: unknown }).AudioContext = MockCtx;

            expect(playDesktopBotAttentionChime(10_000)).toBe(true);
            expect(start).toHaveBeenCalledTimes(2);
            // Within 2.5s cooldown: debounced
            expect(playDesktopBotAttentionChime(11_000)).toBe(false);
            // After cooldown: plays again
            expect(playDesktopBotAttentionChime(13_000)).toBe(true);
        } finally {
            if (orig !== undefined) {
                (window as unknown as { AudioContext?: unknown }).AudioContext = orig;
            } else {
                delete (window as unknown as { AudioContext?: unknown }).AudioContext;
            }
        }
    });

    it('resumes a suspended AudioContext before scheduling chime notes', async () => {
        const orig = (window as unknown as { AudioContext?: unknown }).AudioContext;
        try {
            const start = vi.fn();
            const stop = vi.fn();
            const connect = vi.fn();
            const resume = vi.fn().mockResolvedValue(undefined);
            const close = vi.fn().mockResolvedValue(undefined);
            const MockCtx = vi.fn().mockImplementation(function () {
                return {
                    state: 'suspended',
                    currentTime: 0,
                    destination: {},
                    resume,
                    createOscillator: () => ({
                        type: 'sine',
                        frequency: { setValueAtTime: vi.fn() },
                        connect,
                        start,
                        stop,
                    }),
                    createGain: () => ({
                        gain: {
                            setValueAtTime: vi.fn(),
                            exponentialRampToValueAtTime: vi.fn(),
                        },
                        connect,
                    }),
                    close,
                };
            });
            (window as unknown as { AudioContext?: unknown }).AudioContext = MockCtx;

            expect(playDesktopBotAttentionChime(20_000)).toBe(true);
            expect(resume).toHaveBeenCalledTimes(1);
            expect(start).not.toHaveBeenCalled();
            await Promise.resolve();
            expect(start).toHaveBeenCalledTimes(2);
        } finally {
            if (orig !== undefined) {
                (window as unknown as { AudioContext?: unknown }).AudioContext = orig;
            } else {
                delete (window as unknown as { AudioContext?: unknown }).AudioContext;
            }
        }
    });
});

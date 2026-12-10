// @vitest-environment jsdom
import { describe, expect, it, beforeEach } from 'vitest';
import {
    appendBubaoBriefingMessage,
    getBubaoChatMessages,
    hydrateBubaoChatFromBackend,
    markBubaoBriefingUsed,
    resetBubaoChatForTests,
    setBubaoChatPersistBridgeForTests,
} from '../bubaoChat';
import type { BubaoProfileBriefing } from '../bubaoProfile';

// 布宝开机时那张画像卡在聊天里的样子：
//   - 同一张卡只摆一个气泡（一天里重复推来的不是新闻）；
//   - 「已经接下 / 先不用了」是用户做过的决定，不能被后补的那次推送抹掉。

function briefing(patch?: Partial<BubaoProfileBriefing>): BubaoProfileBriefing {
    return {
        key: 'profile-2026-12-10-abcdef',
        greeting: '这台机器上有 3 个项目。',
        suggestions: [
            {
                title: '把「天气看板」跑通',
                why: '「天气看板」最近在动',
                prompt: '在「天气看板」里跑通一次。',
                project_path: 'D:/work/weather',
                project_name: '天气看板',
            },
        ],
        source: 'rules',
        generated_at: '2026-12-10T08:00:00Z',
        profile: { project_count: 3, projects: [] },
        ...(patch || {}),
    };
}

describe('布宝的画像卡在聊天里', () => {
    beforeEach(() => {
        resetBubaoChatForTests();
    });

    it('同一张卡只占一个气泡', () => {
        expect(appendBubaoBriefingMessage(briefing())).toBeGreaterThan(0);
        expect(appendBubaoBriefingMessage(briefing())).toBe(-1);
        expect(getBubaoChatMessages().length).toBe(1);
    });

    it('接下过的那张卡不会因为又来一次就变回能点', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, { picked: '把「天气看板」跑通' });
        // 后端补推同一张卡（重启之后那张）：用过的状态要留住。
        appendBubaoBriefingMessage(briefing());
        const row = getBubaoChatMessages()[0];
        expect(row.briefing?.picked).toBe('把「天气看板」跑通');
    });

    it('后端说这张卡用过了，界面就照它说的记着', () => {
        appendBubaoBriefingMessage(briefing());
        appendBubaoBriefingMessage(briefing({ picked: '把「天气看板」跑通' }));
        expect(getBubaoChatMessages()[0].briefing?.picked).toBe('把「天气看板」跑通');
    });

    it('跳过也是用过：那张卡不再能点', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, { skipped: true });
        appendBubaoBriefingMessage(briefing());
        expect(getBubaoChatMessages()[0].briefing?.skipped).toBe(true);
    });

    it('文案换了就原地换掉那张卡：还是同一张卡，只是话说得像人话了', () => {
        const id = appendBubaoBriefingMessage(briefing());
        // 后端换了说法，重做了一张卡（文案版本号跟着变）。
        const again = appendBubaoBriefingMessage(briefing({
            text_version: 'v2',
            greeting: '你手上有 3 个项目，清一色是手动发起的小活儿。',
        }));
        expect(again).toBe(id);
        expect(getBubaoChatMessages().length).toBe(1);
        expect(getBubaoChatMessages()[0].briefing?.greeting).toContain("清一色是手动发起");
        expect(getBubaoChatMessages()[0].briefing?.text_version).toBe('v2');
    });

    it('换文案不抹掉用户做过的决定：用过的状态留住', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, { picked: '把「天气看板」跑通' });
        appendBubaoBriefingMessage(briefing({ text_version: 'v2' }));
        expect(getBubaoChatMessages()[0].briefing?.picked).toBe('把「天气看板」跑通');
    });

    it('同一天又重做了一张卡：原地换掉早上那张，聊天里只留一张画像卡', () => {
        const id = appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-aaaaaa' }));
        const again = appendBubaoBriefingMessage(
            briefing({ key: 'profile-2026-12-10-bbbbbb', greeting: '你手上有 4 个项目。' }),
        );
        expect(again).toBe(id);
        expect(getBubaoChatMessages().length).toBe(1);
        expect(getBubaoChatMessages()[0].briefing?.key).toBe('profile-2026-12-10-bbbbbb');
        expect(getBubaoChatMessages()[0].text).toContain('4 个项目');
    });

    it('换卡不抹掉今天做过的决定', () => {
        const id = appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-aaaaaa' }));
        markBubaoBriefingUsed(id, { picked: '把「天气看板」跑通' });
        appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-bbbbbb' }));
        expect(getBubaoChatMessages()[0].briefing?.picked).toBe('把「天气看板」跑通');
    });

    it('跳过只留在被跳过的那张卡：同一天重做的那张仍能接', () => {
        const id = appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-aaaaaa' }));
        markBubaoBriefingUsed(id, { skipped: true });
        appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-bbbbbb' }));
        const card = getBubaoChatMessages()[0].briefing;
        expect(card?.key).toBe('profile-2026-12-10-bbbbbb');
        expect(card?.skipped).toBeFalsy();
    });

    it('换文案不抹掉跳过：还是同一张卡', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, { skipped: true });
        appendBubaoBriefingMessage(briefing({ text_version: 'v2' }));
        expect(getBubaoChatMessages()[0].briefing?.skipped).toBe(true);
        expect(getBubaoChatMessages()[0].briefing?.text_version).toBe('v2');
    });

    it('别的日子那张卡是另一张卡：各摆各的', () => {
        appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-aaaaaa' }));
        appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-11-bbbbbb' }));
        expect(getBubaoChatMessages().length).toBe(2);
    });

    it('存档里躺着同一天的两张卡：留最新的那张，聊天里只留一张', async () => {
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [
                    {
                        role: 'assistant',
                        text: '早上那张卡',
                        id: 1,
                        briefing: briefing({
                            key: 'profile-2026-12-10-aaaaaa',
                            text_version: 'v1',
                            greeting: '早上那张卡。',
                            generated_at: '2026-12-10T08:00:00Z',
                        }),
                    },
                    {
                        role: 'assistant',
                        text: '后来那张卡',
                        id: 2,
                        briefing: briefing({
                            key: 'profile-2026-12-10-bbbbbb',
                            text_version: 'v2',
                            greeting: '后来那张卡。',
                            generated_at: '2026-12-10T09:00:00Z',
                        }),
                    },
                ],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 2,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await new Promise((resolve) => setTimeout(resolve, 0));
        expect(getBubaoChatMessages().length).toBe(1);
        expect(getBubaoChatMessages()[0].briefing?.key).toBe('profile-2026-12-10-bbbbbb');
        expect(getBubaoChatMessages()[0].text).toContain('后来那张卡');
    });

    it('存档里早上那张跳过了：后来的那张不跟着跳过', async () => {
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [
                    {
                        role: 'assistant',
                        text: '早上那张卡',
                        id: 1,
                        briefing: briefing({
                            key: 'profile-2026-12-10-aaaaaa',
                            skipped: true,
                            generated_at: '2026-12-10T08:00:00Z',
                        }),
                    },
                    {
                        role: 'assistant',
                        text: '后来那张卡',
                        id: 2,
                        briefing: briefing({
                            key: 'profile-2026-12-10-bbbbbb',
                            greeting: '后来那张卡。',
                            generated_at: '2026-12-10T09:00:00Z',
                        }),
                    },
                ],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 2,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await new Promise((resolve) => setTimeout(resolve, 0));
        expect(getBubaoChatMessages().length).toBe(1);
        expect(getBubaoChatMessages()[0].briefing?.key).toBe('profile-2026-12-10-bbbbbb');
        expect(getBubaoChatMessages()[0].briefing?.skipped).toBeFalsy();
    });

    it('存档里是早上那张卡：后来的那张原地换掉它，存档里也不留两张', async () => {
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [
                    {
                        role: 'assistant',
                        text: '早上那张卡',
                        id: 1,
                        briefing: briefing({ key: 'profile-2026-12-10-aaaaaa' }),
                    },
                ],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 1,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await new Promise((resolve) => setTimeout(resolve, 0));
        appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-bbbbbb' }));
        expect(getBubaoChatMessages().length).toBe(1);
        expect(getBubaoChatMessages()[0].briefing?.key).toBe('profile-2026-12-10-bbbbbb');
    });

    it('只有标题、没有目录、也没标自写：目录名单仍是空的', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, { picked: '把「天气看板」跑通' });
        const card = getBubaoChatMessages()[0].briefing;
        expect(card?.picked).toBe('把「天气看板」跑通');
        expect(card?.picked_paths).toBeUndefined();
        expect(card?.free_text_used).toBeFalsy();
    });

    it('编号记下那个目录，再点另一个目录就并进去，自写还没用', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, {
            picked: '把「天气看板」跑通',
            picked_paths: ['D:/work/weather'],
        });
        markBubaoBriefingUsed(id, {
            picked: '给「报表工具」补一份 README',
            picked_paths: ['D:/work/report'],
        });
        const card = getBubaoChatMessages()[0].briefing;
        expect(card?.picked_paths).toEqual(['D:/work/weather', 'D:/work/report']);
        expect(card?.free_text_used).toBeFalsy();
    });

    it('自写记下自写用过，不抹掉已经记下的目录', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, {
            picked: '把「天气看板」跑通',
            picked_paths: ['D:/work/weather'],
        });
        markBubaoBriefingUsed(id, { free_text_used: true, picked: '自己写的一句' });
        const card = getBubaoChatMessages()[0].briefing;
        expect(card?.free_text_used).toBe(true);
        expect(card?.picked_paths).toEqual(['D:/work/weather']);
        expect(card?.picked).toBe('自己写的一句');
    });

    it('换文案还带着已经记下的目录和自写', () => {
        const id = appendBubaoBriefingMessage(briefing());
        markBubaoBriefingUsed(id, {
            picked: '把「天气看板」跑通',
            picked_paths: ['D:/work/weather'],
        });
        markBubaoBriefingUsed(id, { free_text_used: true, picked: '自己写的一句' });
        appendBubaoBriefingMessage(briefing({ text_version: 'v2' }));
        const card = getBubaoChatMessages()[0].briefing;
        expect(card?.text_version).toBe('v2');
        expect(card?.picked_paths).toEqual(['D:/work/weather']);
        expect(card?.free_text_used).toBe(true);
        expect(card?.picked).toBe('自己写的一句');
    });

    it('同一天换了卡：目录和自写跟着走，跳过不跟着另一张卡走', () => {
        const id = appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-aaaaaa' }));
        markBubaoBriefingUsed(id, {
            picked: '把「天气看板」跑通',
            picked_paths: ['D:/work/weather'],
        });
        markBubaoBriefingUsed(id, { free_text_used: true, picked: '自己写的一句' });
        markBubaoBriefingUsed(id, { skipped: true });
        appendBubaoBriefingMessage(briefing({ key: 'profile-2026-12-10-bbbbbb' }));
        const card = getBubaoChatMessages()[0].briefing;
        expect(card?.key).toBe('profile-2026-12-10-bbbbbb');
        expect(card?.skipped).toBeFalsy();
        expect(card?.picked_paths).toEqual(['D:/work/weather']);
        expect(card?.free_text_used).toBe(true);
        expect(card?.picked).toBe('自己写的一句');
    });
});

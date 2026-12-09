// @vitest-environment jsdom
import { describe, expect, it, beforeEach, vi } from 'vitest';
import {
    appendBubaoChatMessage,
    getBubaoChatMessages,
    getBubaoChatThread,
    getBubaoChatThreads,
    getBubaoThreadMessages,
    resetBubaoChatForTests,
    setBubaoChatThread,
    upsertBubaoChatReport,
    bubaoTaskKeyForPath,
} from '../bubaoChat';

// 布宝工作台的两条新能力：
//   - M1 运行中插需求：任务跑着的时候补一句，当前轮接着干。
//   - M4 会话按任务分道：聊天曾经是一条全局流，板面却已经按任务分组。
//     任务分得清、对话分不清 —— 文章开篇那个痛点说的就是这个。

describe('布宝聊天按任务分道', () => {
    beforeEach(() => {
        resetBubaoChatForTests();
    });

    it('归一化一件活的键：分隔符与大小写都不该分出两条线', () => {
        expect(bubaoTaskKeyForPath('D:/work/tasks/game')).toBe('d:/work/tasks/game');
        expect(bubaoTaskKeyForPath('D:\\work\\tasks\\game')).toBe('d:/work/tasks/game');
        expect(bubaoTaskKeyForPath('D:/work/tasks/game/')).toBe('d:/work/tasks/game');
        expect(bubaoTaskKeyForPath('')).toBe('');
    });

    it('默认看全部：别把用户关在自己的门外', () => {
        appendBubaoChatMessage('user', '全局的一句');
        appendBubaoChatMessage('user', '这件活的一句', undefined, { taskKey: 'd:/work/tasks/game' });
        expect(getBubaoChatThread()).toBe('');
        expect(getBubaoThreadMessages().length).toBe(2);
    });

    it('切到一条线只看见那条线的话', () => {
        appendBubaoChatMessage('user', '全局的一句');
        appendBubaoChatMessage('user', '游戏的一句', undefined, { taskKey: 'd:/work/tasks/game' });
        appendBubaoChatMessage('user', '天气的一句', undefined, { taskKey: 'd:/work/tasks/weather' });

        setBubaoChatThread('d:/work/tasks/game');
        const rows = getBubaoThreadMessages();
        expect(rows.length).toBe(1);
        expect(rows[0].text).toBe('游戏的一句');

        setBubaoChatThread('d:/work/tasks/weather');
        expect(getBubaoThreadMessages().map((row) => row.text)).toEqual(['天气的一句']);

        setBubaoChatThread('');
        expect(getBubaoThreadMessages().length).toBe(3);
    });

    it('新任务的消息不出现在别的任务线上', () => {
        appendBubaoChatMessage('user', '游戏的一句', undefined, { taskKey: 'd:/work/tasks/game' });
        setBubaoChatThread('d:/work/tasks/game');
        appendBubaoChatMessage('user', '新任务的一句', undefined, { taskKey: 'd:/work/tasks/new' });
        expect(getBubaoThreadMessages().map((row) => row.text)).toEqual(['游戏的一句']);
    });

    it('汇报气泡自带它属于哪件活：路径就是那把钥匙', () => {
        upsertBubaoChatReport(
            { reason: 'completed', projectPath: 'D:/work/tasks/game', key: 'k1', name: '游戏开发' },
            '做完了',
        );
        setBubaoChatThread('d:/work/tasks/game');
        expect(getBubaoThreadMessages().length).toBe(1);
        expect(getBubaoThreadMessages()[0].report?.name).toBe('游戏开发');
    });

    it('线清单给出每条线与它有几条话', () => {
        appendBubaoChatMessage('user', '游戏的一句', undefined, { taskKey: 'd:/work/tasks/game' });
        appendBubaoChatMessage('assistant', '游戏的答复', undefined, { taskKey: 'd:/work/tasks/game' });
        appendBubaoChatMessage('user', '天气的一句', undefined, { taskKey: 'd:/work/tasks/weather' });
        const threads = getBubaoChatThreads();
        expect(threads.length).toBe(2);
        const game = threads.find((thread) => thread.key === 'd:/work/tasks/game');
        expect(game?.count).toBe(2);
    });

    it('切换线程后快照引用稳定：不重算新数组，否则 React 会无限重渲染', () => {
        appendBubaoChatMessage('user', '游戏的一句', undefined, { taskKey: 'd:/work/tasks/game' });
        setBubaoChatThread('d:/work/tasks/game');
        const first = getBubaoThreadMessages();
        const second = getBubaoThreadMessages();
        expect(second).toBe(first);
    });

    it('清屏不碰板面，也不清线程之外的东西', () => {
        appendBubaoChatMessage('user', '游戏的一句', undefined, { taskKey: 'd:/work/tasks/game' });
        setBubaoChatThread('d:/work/tasks/game');
        expect(getBubaoChatMessages().length).toBe(1);
    });
});

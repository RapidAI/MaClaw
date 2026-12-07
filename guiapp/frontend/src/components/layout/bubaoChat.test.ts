import { beforeEach, describe, expect, it } from 'vitest';
import {
    appendBubaoChatMessage,
    bubaoChatHotCut,
    clearBubaoChat,
    getBubaoArchivedCount,
    getBubaoArchivedMessages,
    getBubaoChatCleared,
    getBubaoChatMessages,
    resetBubaoChatForTests,
    BUBAO_CHAT_ARCHIVED_CAP,
    BUBAO_CHAT_HOT_MESSAGES,
} from './bubaoChat';

describe('bubaoChat store', () => {
    beforeEach(() => {
        resetBubaoChatForTests();
    });

    it('超出活窗口的更早消息滚进归档，活窗口保住上限条数', () => {
        appendBubaoChatMessage('user', '问题');
        appendBubaoChatMessage('assistant', '回答');
        for (let i = 0; i < 60; i++) appendBubaoChatMessage('assistant', `填充 ${i}`);
        expect(getBubaoChatMessages().length).toBe(BUBAO_CHAT_HOT_MESSAGES);
        expect(getBubaoArchivedCount()).toBe(22);
        expect(getBubaoArchivedMessages()[0]?.text).toBe('问题');
    });

    it('滚动边界对齐到用户气泡，一对提问-回答不跨边界', () => {
        for (let i = 0; i < 25; i++) {
            appendBubaoChatMessage('user', `问题 ${i}`);
            appendBubaoChatMessage('assistant', `回答 ${i}`);
        }
        const live = getBubaoChatMessages();
        expect(live[0]?.role).toBe('user');
        expect(getBubaoArchivedCount()).toBe(10);
        expect(getBubaoArchivedMessages()[getBubaoArchivedCount() - 1]?.role).toBe('assistant');
    });

    it('归档封顶，更早的直接丢弃', () => {
        for (let i = 0; i < 300; i++) appendBubaoChatMessage('assistant', `填充 ${i}`);
        expect(getBubaoArchivedCount()).toBe(BUBAO_CHAT_ARCHIVED_CAP);
        const archived = getBubaoArchivedMessages();
        expect(archived[0]?.text).not.toBe('填充 0');
    });

    it('清屏清掉活窗口与归档，欢迎语置位，序号继续单调递增', () => {
        appendBubaoChatMessage('user', 'a');
        appendBubaoChatMessage('assistant', 'b');
        const idBefore = getBubaoChatMessages().slice(-1)[0]?.id ?? 0;
        clearBubaoChat();
        expect(getBubaoChatMessages()).toEqual([]);
        expect(getBubaoArchivedCount()).toBe(0);
        expect(getBubaoChatCleared()).toBe(true);
        appendBubaoChatMessage('user', '新的一句');
        const live = getBubaoChatMessages();
        expect(live.length).toBe(1);
        expect(live[0]?.id).toBeGreaterThan(idBefore);
        // 追加不复位欢迎语置位：清屏之后欢迎语不会自己回来。
        expect(getBubaoChatCleared()).toBe(true);
    });

    it('hot cut 往前对齐到用户气泡，对齐到 0 退回硬切', () => {
        const rows = Array.from({ length: 5 }, (_, i) => ({ role: 'assistant' as const, text: `a${i}`, id: i + 1 }));
        expect(bubaoChatHotCut(rows, 3)).toBe(2);
        const withUser = [...rows.slice(0, 2), { role: 'user' as const, text: 'u', id: 9 }, ...rows.slice(2)];
        expect(bubaoChatHotCut(withUser, 3)).toBe(2);
        expect(bubaoChatHotCut(rows, 100)).toBe(0);
        expect(bubaoChatHotCut(rows, 0)).toBe(0);
    });
});

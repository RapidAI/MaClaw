import { describe, expect, it } from 'vitest';
import { applyBotOrder, botOrderIds, dropIndexForPointer, moveBotToIndex, sameBotOrder, sortBotsByName } from './desktopBotOrder';

describe('desktopBotOrder', () => {
    it('sorts the list by name, numbers included', () => {
        const bots = [
            { id: 'b3', title: 'Bot 10' },
            { id: 'b1', title: 'Bot 2' },
            { id: 'b2', title: 'Bot 1' },
        ];
        expect(sortBotsByName(bots).map(bot => bot.id)).toEqual(['b2', 'b1', 'b3']);
    });

    it('sorts Chinese names by pinyin', () => {
        const bots = [
            { id: 'late', title: '小模型训练' },
            { id: 'early', title: '阿凡提' },
        ];
        expect(sortBotsByName(bots, 'zh-Hans').map(bot => bot.id)).toEqual(['early', 'late']);
    });

    it('sorts traditional Chinese names by pinyin too', () => {
        // CLDR sorts zh-Hant by stroke count unless the pinyin collation is
        // asked for: 阿凡提 (7 strokes) would land after 小模型訓練 (3 strokes).
        const bots = [
            { id: 'late', title: '小模型訓練' },
            { id: 'early', title: '阿凡提' },
        ];
        expect(sortBotsByName(bots, 'zh-Hant').map(bot => bot.id)).toEqual(['early', 'late']);
    });

    it('tells two orders apart only when they really differ', () => {
        expect(sameBotOrder(['a', 'b'], ['a', 'b'])).toBe(true);
        expect(sameBotOrder(['a', 'b'], ['b', 'a'])).toBe(false);
        expect(sameBotOrder(['a'], ['a', 'b'])).toBe(false);
        expect(sameBotOrder([], [])).toBe(true);
        expect(sameBotOrder(['a', 'b'], null)).toBe(false);
    });

    it('puts a bot without a name last', () => {
        const bots = [
            { id: 'blank', title: '' },
            { id: 'named', title: 'Alpha' },
        ];
        expect(sortBotsByName(bots).map(bot => bot.id)).toEqual(['named', 'blank']);
    });

    it('falls back to the name order when nothing was arranged', () => {
        const bots = [
            { id: 'b2', title: 'Beta' },
            { id: 'b1', title: 'Alpha' },
        ];
        expect(applyBotOrder(bots, []).map(bot => bot.id)).toEqual(['b1', 'b2']);
    });

    it('keeps the arranged order and leaves a new bot at the end', () => {
        const bots = [
            { id: 'b1', title: 'Alpha' },
            { id: 'b2', title: 'Beta' },
            { id: 'b3', title: 'Gamma' },
        ];
        expect(applyBotOrder(bots, ['b3', 'b1']).map(bot => bot.id)).toEqual(['b3', 'b1', 'b2']);
    });

    it('drops an id that is not in the list', () => {
        const bots = [{ id: 'b1', title: 'Alpha' }];
        expect(applyBotOrder(bots, ['gone', 'b1']).map(bot => bot.id)).toEqual(['b1']);
    });

    it('moves a row to another place', () => {
        expect(moveBotToIndex(['a', 'b', 'c'], 'c', 0)).toEqual(['c', 'a', 'b']);
        expect(moveBotToIndex(['a', 'b', 'c'], 'a', 2)).toEqual(['b', 'c', 'a']);
        expect(moveBotToIndex(['a', 'b'], 'missing', 0)).toEqual(['a', 'b']);
    });

    it('finds the place a dragged row lands', () => {
        expect(dropIndexForPointer([20, 60, 100], 10)).toBe(0);
        expect(dropIndexForPointer([20, 60, 100], 40)).toBe(1);
        expect(dropIndexForPointer([20, 60, 100], 120)).toBe(3);
    });

    it('reads the ids of a list in the order they are shown', () => {
        expect(botOrderIds([{ id: 'a', title: 'A' }, { id: 'b', title: 'B' }])).toEqual(['a', 'b']);
    });
});

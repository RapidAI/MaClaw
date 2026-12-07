import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
    getBubaoInputEntries,
    historyAttachmentsToStewardFiles,
    rememberBubaoInputEntry,
    resetBubaoInputHistoryForTests,
    subscribeBubaoInputHistory,
} from './bubaoInputHistory';
import { stewardFileKind, type StewardFile } from './bubaoSteward';

function file(name: string, path: string): StewardFile {
    return { name, kind: stewardFileKind(name), path };
}

describe('bubaoInputHistory（会话级附件召回历史）', () => {
    beforeEach(() => {
        resetBubaoInputHistoryForTests();
    });

    it('记录文本与附件，附件按路径去重并保留名字', () => {
        rememberBubaoInputEntry('按这个表整理', [
            file('周报.xlsx', 'D:/docs/周报.xlsx'),
            file('图.png', 'D:/docs/图.png'),
            file('重复.png', 'D:/docs/图.png'),
        ]);
        const entries = getBubaoInputEntries();
        expect(entries).toHaveLength(1);
        expect(entries[0]?.text).toBe('按这个表整理');
        expect(entries[0]?.attachments.map((item) => item.filePath)).toEqual(['D:/docs/周报.xlsx', 'D:/docs/图.png']);
        expect(entries[0]?.attachments[0]?.fileName).toBe('周报.xlsx');
    });

    it('没有路径的附件行记不进来，文本仍作附件查找的键', () => {
        rememberBubaoInputEntry('只有名字的行', [{ name: 'brief.pdf', kind: 'document' }]);
        const entries = getBubaoInputEntries();
        expect(entries).toHaveLength(1);
        expect(entries[0]?.attachments).toEqual([]);
    });

    it('空文本（纯附件发送）不记：行走按文字走，留着只是死条目', () => {
        rememberBubaoInputEntry('', [file('brief.pdf', 'D:/docs/brief.pdf')]);
        rememberBubaoInputEntry('   ', [file('brief.pdf', 'D:/docs/brief.pdf')]);
        expect(getBubaoInputEntries()).toHaveLength(0);
    });

    it('连续相同的文本+附件去重，换附件算新条目', () => {
        rememberBubaoInputEntry('继续', [file('a.pdf', 'D:/a.pdf')]);
        rememberBubaoInputEntry('继续', [file('a.pdf', 'D:/a.pdf')]);
        expect(getBubaoInputEntries()).toHaveLength(1);
        rememberBubaoInputEntry('继续', [file('b.pdf', 'D:/b.pdf')]);
        expect(getBubaoInputEntries()).toHaveLength(2);
    });

    it('封顶 100 条，最老的先滚出去', () => {
        for (let i = 0; i < 105; i++) {
            rememberBubaoInputEntry(`第 ${i} 句`, []);
        }
        const entries = getBubaoInputEntries();
        expect(entries).toHaveLength(100);
        expect(entries[0]?.text).toBe('第 5 句');
        expect(entries[entries.length - 1]?.text).toBe('第 104 句');
    });

    it('变更通知订阅者，没变化不通知；退订后不再收', () => {
        const listener = vi.fn();
        const unsubscribe = subscribeBubaoInputHistory(listener);
        rememberBubaoInputEntry('一次', []);
        expect(listener).toHaveBeenCalledTimes(1);
        rememberBubaoInputEntry('一次', []);
        expect(listener).toHaveBeenCalledTimes(1);
        unsubscribe();
        rememberBubaoInputEntry('两次', []);
        expect(listener).toHaveBeenCalledTimes(1);
    });

    it('historyAttachmentsToStewardFiles 转回 chips：kind 重判，空路径跳过', () => {
        const restored = historyAttachmentsToStewardFiles([
            { filePath: 'D:/docs/周报.xlsx', fileName: '周报.xlsx' },
            { filePath: 'D:/docs/图.png' },
            { filePath: '   ' },
            null,
        ]);
        expect(restored).toEqual([
            { name: '周报.xlsx', kind: 'document', path: 'D:/docs/周报.xlsx' },
            { name: '图.png', kind: 'image', path: 'D:/docs/图.png' },
        ]);
    });

    it('reset 清空（测试间共享的模块级状态）', () => {
        rememberBubaoInputEntry('一次', []);
        resetBubaoInputHistoryForTests();
        expect(getBubaoInputEntries()).toHaveLength(0);
    });
});

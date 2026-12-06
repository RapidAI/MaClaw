// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
    applyDesktopBotLocalStoreSnapshot,
    flushDesktopBotLocalStore,
    holdDesktopBotLocalStoreFlush,
    pushDesktopBotClearedToStore,
    pushDesktopBotSeenToStore,
    pushDesktopBotTranscriptToStore,
    resetDesktopBotLocalStoreForTest,
    seedDesktopBotLocalStore,
    setDesktopBotSeedHandlers,
    type DesktopBotClearedSeedRow,
    type DesktopBotSeenSeedRow,
} from './desktopBotLocalStore';
import { messagesForBot, saveBotMessages, setDesktopBotLocalStoreHook } from './desktopBots';
import { resetDesktopBotTranscriptMemoryForTest } from './desktopBots';
import { adoptExistingBotReplies, mergeBotSeenMarks, unreadBotReplyCount, watchBotReplies } from './botUnread';

const seenRows: DesktopBotSeenSeedRow[] = [];
const clearedRows: DesktopBotClearedSeedRow[] = [];
const adopted: Array<[string, string]> = [];

setDesktopBotSeedHandlers({
    mergeSeenMarks: rows => { seenRows.push(...rows); },
    adoptBotRepliesIfUnmarked: (userId, botId) => {
        adopted.push([userId, botId]);
        return true;
    },
    mergeClearedMarks: rows => { clearedRows.push(...rows); },
});

beforeEach(() => {
    localStorage.clear();
    resetDesktopBotTranscriptMemoryForTest();
    resetDesktopBotLocalStoreForTest();
    watchBotReplies('alice', null);
    // startDesktopBotSync wires this in the app; tests wire it directly
    setDesktopBotLocalStoreHook((userId, botId, messages) => pushDesktopBotTranscriptToStore(userId, botId, messages));
    seenRows.length = 0;
    clearedRows.length = 0;
    adopted.length = 0;
});

afterEach(() => {
    resetDesktopBotLocalStoreForTest();
});

describe('desktop bot local store seed', () => {
    it('overlays a fresher database transcript into an empty cache', () => {
        const snapshot = JSON.stringify({
            transcripts: [{ user_id: 'alice', bot_id: 'bot_1', messages: [{ id: 'm-old', role: 'assistant', content: '数据库里的旧回复' }] }],
            seen: [],
            cleared: [],
        });
        expect(applyDesktopBotLocalStoreSnapshot(snapshot)).toBe(true);
        expect(messagesForBot('alice', 'bot_1').map(m => m.id)).toEqual(['m-old']);
        // the cache was empty, so the seeded transcript must not read as unread
        expect(adopted).toContainEqual(['alice', 'bot_1']);
    });

    it('keeps the fresher cache row and lets an older database row through only when missing', () => {
        saveBotMessages('alice', 'bot_1', [
            { id: 'u', role: 'user', content: '问' },
            { id: 'm-new', role: 'assistant', content: '缓存里的新回复' },
        ]);
        const snapshot = JSON.stringify({
            transcripts: [
                { user_id: 'alice', bot_id: 'bot_1', messages: [{ id: 'm-old', role: 'assistant', content: '数据库的旧行' }] },
                { user_id: 'alice', bot_id: 'bot_2', messages: [{ id: 'm-2', role: 'assistant', content: '另一个机器人' }] },
            ],
        });
        expect(applyDesktopBotLocalStoreSnapshot(snapshot)).toBe(true);
        expect(messagesForBot('alice', 'bot_1').map(m => m.id)).toEqual(['u', 'm-new']);
        expect(messagesForBot('alice', 'bot_2').map(m => m.id)).toEqual(['m-2']);
    });

    it('rejects a broken snapshot', () => {
        expect(applyDesktopBotLocalStoreSnapshot('{not-json')).toBe(false);
        expect(applyDesktopBotLocalStoreSnapshot('')).toBe(false);
    });

    it('unions seen marks so a quota-frozen unread file regains what the database kept', () => {
        // the cache's unread file only knows one mark
        saveBotMessages('alice', 'bot_1', [
            { id: 'u', role: 'user', content: '问' },
            { id: 'r1', role: 'assistant', content: '答一' },
        ]);
        adoptExistingBotReplies();
        // the real merge (botUnread registers its own handler; this test's
        // stubs replace it, so the real function is called directly)
        mergeBotSeenMarks([{ user_id: 'alice', bot_id: 'bot_1', ids: ['r1', 'r2', 'r3'] }]);
        // replies r2/r3 are not in the transcript yet; their marks wait quietly.
        // A later journal replay adds them — and they must not count unread.
        saveBotMessages('alice', 'bot_1', [
            ...messagesForBot('alice', 'bot_1'),
            { id: 'r2', role: 'assistant', content: '答二' },
            { id: 'r3', role: 'assistant', content: '答三' },
        ]);
        expect(unreadBotReplyCount('alice')).toBe(0);
    });
});

describe('desktop bot local store pushes', () => {
    it('batches transcript, seen and cleared rows into one save', async () => {
        const saves: string[] = [];
        let failFirst = true;
        resetDesktopBotLocalStoreForTest(undefined, async payload => {
            if (failFirst) {
                failFirst = false;
                throw new Error('binding gone');
            }
            saves.push(payload);
        });
        pushDesktopBotTranscriptToStore('alice', 'bot_1', [{ id: 'm1', role: 'assistant', content: '答' }]);
        pushDesktopBotSeenToStore('alice', 'bot_1', ['m1']);
        pushDesktopBotClearedToStore('alice', 'bot_2', 42);
        await flushDesktopBotLocalStore();
        expect(saves).toEqual([]);
        // the failed batch went back on the queue and the retry carries it
        await vi.waitFor(async () => {
            await flushDesktopBotLocalStore();
            expect(saves.length).toBe(1);
        });
        const payload = JSON.parse(saves[0]);
        expect(payload.transcripts).toEqual([{ user_id: 'alice', bot_id: 'bot_1', messages: [{ id: 'm1', role: 'assistant', content: '答' }] }]);
        expect(payload.seen).toEqual([{ user_id: 'alice', bot_id: 'bot_1', ids: ['m1'] }]);
        expect(payload.cleared).toEqual([{ user_id: 'alice', bot_id: 'bot_2', before: 42 }]);
    });

    it('seeds through the injected loader with the legacy documents', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', '{"alice":{"bot_9":[{"id":"m9","role":"assistant","content":"缓存里还有的"}]}}');
        let receivedLegacy = '';
        resetDesktopBotLocalStoreForTest(async (legacyTranscripts) => {
            receivedLegacy = legacyTranscripts;
            return JSON.stringify({
                transcripts: [{ user_id: 'alice', bot_id: 'bot_1', messages: [{ id: 'm1', role: 'assistant', content: '答' }] }],
                seen: [{ user_id: 'alice', bot_id: 'bot_1', ids: ['m1'] }],
            });
        });
        expect(await seedDesktopBotLocalStore()).toBe(true);
        expect(receivedLegacy).toContain('bot_9');
        expect(messagesForBot('alice', 'bot_1').map(m => m.id)).toEqual(['m1']);
        expect(seenRows).toEqual([{ user_id: 'alice', bot_id: 'bot_1', ids: ['m1'] }]);
    });

    it('a failed loader leaves the cache alone', async () => {
        saveBotMessages('alice', 'bot_1', [{ id: 'm1', role: 'assistant', content: '答' }]);
        resetDesktopBotLocalStoreForTest(async () => { throw new Error('no runtime'); });
        expect(await seedDesktopBotLocalStore()).toBe(false);
        expect(messagesForBot('alice', 'bot_1').map(m => m.id)).toEqual(['m1']);
    });

    it('pushes queued while the seed holds are dropped; the next write pushes the merged state', async () => {
        const saves: string[] = [];
        resetDesktopBotLocalStoreForTest(
            async () => JSON.stringify({
                transcripts: [{ user_id: 'alice', bot_id: 'bot_1', messages: [{ id: 'm-old', role: 'assistant', content: '库里的旧回复' }] }],
            }),
            async payload => { saves.push(payload); },
        );
        holdDesktopBotLocalStoreFlush();
        // a result event lands before the seed finishes: its push is a
        // snapshot of the pre-seed cache
        pushDesktopBotTranscriptToStore('alice', 'bot_1', [{ id: 'm-new', role: 'assistant', content: '刚到的回复' }]);
        await flushDesktopBotLocalStore();
        expect(saves).toEqual([]); // held
        await seedDesktopBotLocalStore(); // the seed releases and drops the pre-seed row
        // the cache now holds the rehydrated history; a post-seed write reads
        // it and pushes the merged list
        saveBotMessages('alice', 'bot_1', [
            ...messagesForBot('alice', 'bot_1'),
            { id: 'm-new', role: 'assistant', content: '刚到的回复' },
        ]);
        await flushDesktopBotLocalStore();
        expect(saves.length).toBe(1);
        const payload = JSON.parse(saves[0]);
        expect(payload.transcripts[0].messages.map((m: { id: string }) => m.id)).toEqual(['m-old', 'm-new']);
    });

    it('a successful seed marks the store migrated; the next seed skips the legacy documents', async () => {
        const legacyArgs: Array<[string, string, string]> = [];
        resetDesktopBotLocalStoreForTest(async (a, b, c) => {
            legacyArgs.push([a, b, c]);
            return JSON.stringify({ seen: [{ user_id: 'alice', bot_id: 'bot_1', ids: ['m1'] }] });
        });
        localStorage.setItem('maclaw.desktopBotMessages.v1', '{"alice":{"bot_1":[{"id":"m1","role":"assistant","content":"答"}]}}');
        await seedDesktopBotLocalStore();
        expect(legacyArgs[0][0]).toContain('bot_1');
        expect(localStorage.getItem('maclaw.desktopBotLocalStoreMigrated.v1')).toBe('1');
        await seedDesktopBotLocalStore();
        // the second boot passes no legacy documents at all
        expect(legacyArgs[1]).toEqual(['', '', '']);
    });
});

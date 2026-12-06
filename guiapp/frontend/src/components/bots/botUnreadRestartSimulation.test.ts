// @vitest-environment jsdom
// Restart simulation: does the unread badge come back after a GUI restart
// with intact localStorage, once Hub replays the journal?
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { DesktopBotMessage } from './desktopBots';
import type { DesktopBotSyncEntry } from './desktopBotSync';

// A tiny Hub journal with the same rules as hub/internal/botmgmt.
class Journal {
    head = 0;
    entries: DesktopBotSyncEntry[] = [];
    write(origin: string, writes: Array<{ bot_id: string; id: string; patch?: boolean; data: Record<string, unknown> }>) {
        for (const w of writes) {
            const at = this.entries.findIndex(e => e.bot_id === w.bot_id && e.id === w.id);
            if (w.patch) continue;
            const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
            if (at >= 0 && same(this.entries[at].data, w.data)) continue;
            const prev = at >= 0 ? this.entries.splice(at, 1)[0] : undefined;
            const seq = ++this.head;
            this.entries.push({ bot_id: w.bot_id, id: w.id, seq, created_seq: prev?.created_seq || seq, origin: prev?.origin || origin, by: origin, data: w.data });
        }
    }
    page(botId: string): DesktopBotSyncEntry[] {
        return this.entries.filter(e => e.bot_id === botId).map(e => ({ ...e }));
    }
}

type Bots = typeof import('./desktopBots');
type Unread = typeof import('./botUnread');
type Sync = typeof import('./desktopBotSync');
type LocalStore = typeof import('./desktopBotLocalStore');

let bots: Bots;
let unread: Unread;
let sync: Sync;
let localStore: LocalStore;

// A restart is a new process; a test run is one jsdom window. Old "sessions"
// stay subscribed to the transcript event on this shared window and their
// watch would keep marking test 2's replies seen under the same storage keys,
// so retire every recorded listener before a session's modules load.
const transcriptEvent = 'maclaw-bot-transcript';
const transcriptListeners: Array<(event: Event) => void> = [];
const recordAddEventListener = window.addEventListener.bind(window) as (type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) => void;
window.addEventListener = function (type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) {
    if (type === transcriptEvent && typeof listener === 'function') transcriptListeners.push(listener as (event: Event) => void);
    return recordAddEventListener(type, listener, options);
} as typeof window.addEventListener;

function retireOldSessions() {
    for (const listener of transcriptListeners.splice(0)) {
        window.removeEventListener(transcriptEvent, listener);
    }
}

async function freshSession() {
    retireOldSessions();
    vi.resetModules();
    bots = await import('./desktopBots');
    unread = await import('./botUnread');
    sync = await import('./desktopBotSync');
    localStore = await import('./desktopBotLocalStore');
}

const seenOnDisk = (): { adopted?: boolean; seen?: Record<string, Record<string, string[]>> } =>
    JSON.parse(localStorage.getItem('maclaw.desktopBotUnread.v1') || '{}');

beforeEach(() => {
    localStorage.clear();
});

describe('unread badge across a GUI restart', () => {
    it('click clears, restart + journal replay must not bring the badge back', async () => {
        // ---- a previous session: fresh install, history grows, the person opens the bot ----
        await freshSession();
        const journal = new Journal();
        sync.resetDesktopBotSyncForTest(async (owner, writes) => { journal.write(owner, writes); });

        for (let i = 0; i < 40; i++) {
            bots.saveBotMessages('alice', 'bot_1', [
                ...bots.messagesForBot('alice', 'bot_1'),
                { id: `u${i}`, role: 'user', content: `问${i}` },
                { id: `r${i}`, role: 'assistant', content: `答${i}`, requestId: `desktop-bot-sched-${i}` },
            ]);
        }
        // a first install counts everything until each bot is opened once
        unread.watchBotReplies('alice', 'bot_1');
        expect(unread.unreadBotReplyCount('alice')).toBe(0);

        // the person leaves the page, then one reply arrives while away
        unread.watchBotReplies('alice', null);
        bots.appendDesktopBotReport('alice', 'bot_1', { content: '新回复一', failed: false, requestId: 'desktop-bot-sched-n1' });
        expect(unread.unreadBotReplyCount('alice')).toBe(1);

        // the person clicks the row: the badge clears
        unread.watchBotReplies('alice', 'bot_1');
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
        const seenBefore = seenOnDisk().seen?.alice?.bot_1 || [];
        expect(seenBefore.length).toBeGreaterThan(0);
        // the sync publisher flushes on a 250ms timer; wait for the journal
        await sync.flushDesktopBotSync();
        expect(journal.page('bot_1').length).toBeGreaterThan(0);

        // ---- restart: same localStorage, fresh modules, new client id ----
        await freshSession();
        // module init runs adoptExistingBotReplies(); adopted=true → no-op
        expect(unread.unreadBotReplyCount('alice')).toBe(0);

        // the Go syncer replays the WHOLE journal (cursor 0); every old line
        // now belongs to a foreign client (client id is new per start)
        sync.applyDesktopBotSync({ owner_id: 'alice', entries: journal.page('bot_1'), head: journal.head });
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
    });

    it('a quota-emptied cache is rehydrated from the sqlite store at boot', async () => {
        // ---- a previous session: the person opened the bot once, then replies arrived ----
        await freshSession();
        const journal = new Journal();
        sync.resetDesktopBotSyncForTest(async (owner, writes) => { journal.write(owner, writes); });
        // the durable local store: capture what the pushes send. The app
        // registers the transcript hook in startDesktopBotSync; the test
        // wires it directly.
        const stored: Array<Record<string, unknown>> = [];
        localStore.resetDesktopBotLocalStoreForTest(undefined, async payload => { stored.push(JSON.parse(payload)); });
        bots.setDesktopBotLocalStoreHook((userId, botId, messages) => localStore.pushDesktopBotTranscriptToStore(userId, botId, messages));

        for (let i = 0; i < 40; i++) {
            bots.saveBotMessages('alice', 'bot_1', [
                ...bots.messagesForBot('alice', 'bot_1'),
                { id: `u${i}`, role: 'user', content: `问${i}` },
                { id: `r${i}`, role: 'assistant', content: `答${i}`, requestId: `desktop-bot-sched-${i}` },
            ]);
        }
        unread.watchBotReplies('alice', 'bot_1'); // first open adopts the history
        unread.watchBotReplies('alice', null);
        bots.appendDesktopBotReport('alice', 'bot_1', { content: '后来的一句', failed: false, requestId: 'desktop-bot-sched-late' });
        expect(unread.unreadBotReplyCount('alice')).toBe(1);
        unread.watchBotReplies('alice', 'bot_1'); // the click marks it seen
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
        await localStore.flushDesktopBotLocalStore();
        expect(stored.length).toBeGreaterThan(0);
        // transcript pushes reached the store
        const pushedTranscript = stored.flatMap(p => (p.transcripts || []) as Array<{ bot_id?: string; messages?: unknown[] }>)
            .find(row => row.bot_id === 'bot_1');
        expect((pushedTranscript?.messages?.length) || 0).toBeGreaterThan(0);
        // seen pushes reached the store (41 replies marked over the session)
        const pushedSeen = stored.flatMap(p => (p.seen || []) as Array<{ ids?: string[] }>)
            .reduce((max, row) => Math.max(max, row.ids?.length || 0), 0);
        expect(pushedSeen).toBe(41);

        // ---- restart: the quota erased BOTH localStorage keys ----
        const dbSnapshot = JSON.stringify({
            transcripts: pushedTranscript?.messages ? [{ user_id: 'alice', bot_id: 'bot_1', messages: pushedTranscript.messages }] : [],
            seen: [{ user_id: 'alice', bot_id: 'bot_1', ids: seenOnDisk().seen?.alice?.bot_1 || [] }],
            cleared: [],
        });
        localStorage.clear();
        await freshSession();
        expect(unread.unreadBotReplyCount('alice')).toBe(0); // empty cache, nothing to count
        // boot: the seed rehydrates the cache before the journal replay
        localStore.resetDesktopBotLocalStoreForTest(async () => dbSnapshot);
        expect(await localStore.seedDesktopBotLocalStore()).toBe(true);
        expect(bots.messagesForBot('alice', 'bot_1').length).toBe(80); // the store kept the same 80-bubble window the cache keeps
        expect(unread.unreadBotReplyCount('alice')).toBe(0); // the seen marks came back with it
        // and the journal replay does not resurrect anything as unread
        sync.applyDesktopBotSync({ owner_id: 'alice', entries: journal.page('bot_1'), head: journal.head });
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
    });

    it('restart with journal entries beyond the 80-bubble local window', async () => {
        await freshSession();
        const journal = new Journal();
        sync.resetDesktopBotSyncForTest(async (owner, writes) => { journal.write(owner, writes); });

        // 120 rounds arrive while away: the local cache keeps only the last 80
        for (let i = 0; i < 120; i++) {
            bots.saveBotMessages('alice', 'bot_1', [
                ...bots.messagesForBot('alice', 'bot_1'),
                { id: `u${i}`, role: 'user', content: `问${i}` },
                { id: `r${i}`, role: 'assistant', content: `答${i}`, requestId: `desktop-bot-sched-${i}` },
            ]);
        }
        expect(bots.messagesForBot('alice', 'bot_1').length).toBe(80);
        expect(unread.unreadBotReplyCount('alice')).toBe(40);

        // the person opens the bot: everything currently shown is marked seen
        unread.watchBotReplies('alice', 'bot_1');
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
        await sync.flushDesktopBotSync();
        expect(journal.page('bot_1').length).toBeGreaterThan(0);

        // ---- restart ----
        await freshSession();
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
        sync.applyDesktopBotSync({ owner_id: 'alice', entries: journal.page('bot_1'), head: journal.head });
        expect(unread.unreadBotReplyCount('alice')).toBe(0);
    });
});

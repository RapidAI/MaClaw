import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
    appendBubaoChatMessage,
    bubaoChatHotCut,
    bubaoChatHydrationSettledForTests,
    bubaoChatSignature,
    clearBubaoChat,
    deleteBubaoChatSession,
    getBubaoArchivedCount,
    getBubaoArchivedMessages,
    getBubaoChatCleared,
    getBubaoChatMessages,
    getBubaoUserPromptRows,
    hydrateBubaoChatFromBackend,
    listBubaoChatSessions,
    loadBubaoChatSession,
    newBubaoChatSession,
    resetBubaoChatForTests,
    resumeBubaoChatSession,
    setBubaoChatPersistBridgeForTests,
    updateBubaoChatMessage,
    upsertBubaoChatReport,
    type BubaoChatPersistedState,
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

describe('bubaoChat 存档', () => {
    const blank: BubaoChatPersistedState = { messages: [], archived: [], spokenKeys: [], cleared: false, lastSeq: 0 };

    beforeEach(() => {
        resetBubaoChatForTests();
        setBubaoChatPersistBridgeForTests({ load: async () => blank, save: async () => {} });
    });

    it('taskKey 活过存档：分道靠它，存不住就等于每次重启都回到一条大杂烩', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => blank,
            save: async (state) => {
                saved.push(state);
            },
        });
        // 先水合：没水合过的 store 不落盘（那是「还没加载完」的实话）。
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(getBubaoChatMessages().length).toBe(0));

        appendBubaoChatMessage('user', '安排周报', undefined, { taskKey: 'd:/work/tasks/made' });
        appendBubaoChatMessage('user', '今天天气怎么样');
        await vi.waitFor(() => expect(saved.length).toBeGreaterThan(0));

        const snapshot = saved[saved.length - 1];
        expect(snapshot?.messages[0]?.taskKey).toBe('d:/work/tasks/made');
        // 全局的话没有键：空就是空，别给它编一个。
        expect(snapshot?.messages[1]?.taskKey).toBeUndefined();
    });

    it('等结果的那一条不落盘：存档里不留一条空气泡', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => blank,
            save: async (state) => {
                saved.push(state);
            },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(getBubaoChatMessages().length).toBe(0));

        // 屏幕上正转着的那一条（还没有话可说）。
        appendBubaoChatMessage('assistant', '', undefined, { thinking: true });
        appendBubaoChatMessage('user', '安排周报');
        await vi.waitFor(() => expect(saved.length).toBeGreaterThan(0));

        const snapshot = saved[saved.length - 1];
        // 它还没成话：存档里不留它 —— 重启后界面上不留一个空气泡。
        expect(snapshot?.messages.some((row) => !row.text)).toBe(false);
        expect(snapshot?.messages.map((row) => row.text)).toContain('安排周报');
        // 内存里它还在：屏幕上的指示还在转。
        expect(getBubaoChatMessages().some((row) => row.thinking)).toBe(true);
    });

    it('指示变成答复也算「下面有新东西」：内容指纹得变', () => {
        appendBubaoChatMessage('assistant', '', undefined, { thinking: true });
        const waiting = bubaoChatSignature(getBubaoChatMessages());
        const id = getBubaoChatMessages()[0]?.id ?? 0;
        // 答复到了，指示收掉 —— 哪怕答复也是空的，指针也得动。
        updateBubaoChatMessage(id, '', { thinking: false });
        expect(bubaoChatSignature(getBubaoChatMessages())).not.toBe(waiting);
    });

    it('启动清屏：存档不装回界面，序号接着走', async () => {
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [{ role: 'user', text: '上次的问题', id: 7 }],
                archived: [{ role: 'assistant', text: '更早的一句', id: 3 }],
                spokenKeys: ['run1|completed'],
                cleared: false,
                lastSeq: 7,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(getBubaoChatCleared()).toBe(true));
        // 上一次的对话不装回：工作台开场只等本轮的画像卡。
        expect(getBubaoChatMessages()).toEqual([]);
        expect(getBubaoArchivedCount()).toBe(0);
        // 去重键照旧从存档读回来：补发的富汇报不把说过的那件事复活。
        expect(upsertBubaoChatReport(
            { reason: 'completed', projectPath: 'C:/t/x', key: 'run1|completed' },
            '说过了。',
        )).toBe(-1);
        // 序号接着走：新消息的 id 不回头。
        expect(appendBubaoChatMessage('user', '新的')).toBe(8);
    });

    it('启动清屏不写库：旧存档要留着给后端读画像卡的用过状态', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [{ role: 'user', text: '上次的问题', id: 1 }],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 1,
            }),
            save: async (state) => { saved.push(state); },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(getBubaoChatCleared()).toBe(true));
        await new Promise((resolve) => setTimeout(resolve, 700));
        // 启动清屏本身不落盘：loadBubaoChatBriefingSpentState 还要从这份
        // 存档里读画像卡「已接下/跳过」，本轮的卡生成时读它。
        expect(saved).toEqual([]);
        // 本轮真有新内容了才整表写回：旧对话一起被换掉，是启动清屏的应有之义。
        appendBubaoChatMessage('user', '本轮的话');
        await vi.waitFor(() => expect(saved.length).toBe(1));
        expect(saved[0]?.messages.map((row) => row.text)).toEqual(['本轮的话']);
    });

    it('新装机（空存档）开场欢迎气泡照旧：读到的 cleared 不动', async () => {
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 0,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        // 没有历史就谈不上清历史：欢迎气泡是首次开场白，不是历史。
        expect(getBubaoChatCleared()).toBe(false);
    });

    it('水合期间落进来的消息不丢，id 也不变', async () => {
        let release: (state: BubaoChatPersistedState) => void = () => {};
        setBubaoChatPersistBridgeForTests({
            load: () => new Promise<BubaoChatPersistedState>((resolve) => { release = resolve; }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        const id = appendBubaoChatMessage('user', '水合期间说的话');
        release(blank);
        await vi.waitFor(() => expect(getBubaoChatMessages().some((row) => row.text === '水合期间说的话')).toBe(true));
        // id 没变：拿着它找这条气泡的改写还得找得到。
        expect(updateBubaoChatMessage(id, '改写后的')).toBe(true);
        expect(getBubaoChatMessages().find((row) => row.id === id)?.text).toBe('改写后的');
    });

    it('水合期间清了屏，旧状态不复活', async () => {
        let release: (state: BubaoChatPersistedState) => void = () => {};
        setBubaoChatPersistBridgeForTests({
            load: () => new Promise<BubaoChatPersistedState>((resolve) => { release = resolve; }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        clearBubaoChat();
        release({ ...blank, messages: [{ role: 'assistant', text: '旧状态', id: 1 }], lastSeq: 1 });
        await vi.waitFor(() => expect(getBubaoChatCleared()).toBe(true));
        expect(getBubaoChatMessages().length).toBe(0);
    });

    it('落盘的载荷是 camelCase 的形状', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [{ role: 'user', text: '旧的一句', id: 3 }],
                archived: [],
                spokenKeys: ['k1'],
                cleared: false,
                lastSeq: 3,
            }),
            save: async (state) => { saved.push(state); },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        // 启动清屏不写库。本轮真有内容才写：写回的是本轮的样子。
        appendBubaoChatMessage('user', '本轮的一句');
        await vi.waitFor(() => expect(saved.length).toBe(1));
        const payload = saved[0];
        expect(payload.messages.map((row) => row.text)).toEqual(['本轮的一句']);
        // 去重键和序号从存档接着走：说过的键还在名册上，新行不撞旧号。
        expect(payload.spokenKeys).toEqual(['k1']);
        expect(payload.lastSeq).toBe(4);
        // 后端按 camelCase 收这几个键：写成 snake_case 会被静默丢掉，
        // 说过的汇报键与序号一起丢。
        expect(Object.keys(payload)).toContain('spokenKeys');
        expect(Object.keys(payload)).toContain('lastSeq');
    });

    it('启动清屏后没有「水合回来的历史」：每一行都是本轮的', async () => {
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [
                    { role: 'user', text: '上次的问题', id: 1 },
                    { role: 'assistant', text: '上次的回答', id: 2 },
                ],
                archived: [{ role: 'assistant', text: '更早的一句', id: 3 }],
                spokenKeys: [],
                cleared: false,
                lastSeq: 2,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        // 存档不装回：活窗口与归档都是空的，开场只等本轮的画像卡。
        expect(getBubaoChatMessages()).toEqual([]);
        expect(getBubaoArchivedMessages()).toEqual([]);
        // 本轮新到的是新到的，不是「历史回放」—— 语音照常播。
        appendBubaoChatMessage('assistant', '本轮新到的回答');
        expect(getBubaoChatMessages()).toHaveLength(1);
    });

    it('内容没变就不重复写盘', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => blank,
            save: async (state) => { saved.push(state); },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        // 启动清屏不写库，第一条真内容才有第一笔落盘。
        const id = appendBubaoChatMessage('user', '同一句');
        await vi.waitFor(() => expect(saved.length).toBe(1));
        // 空文案的改写不改状态：不该为同一份内容再写一次。
        updateBubaoChatMessage(id, '');
        await new Promise((resolve) => setTimeout(resolve, 700));
        expect(saved.length).toBe(1);
    });

    it('绑定缺失时不炸：读不到存档就按空白开始', () => {
        setBubaoChatPersistBridgeForTests(null);
        expect(() => hydrateBubaoChatFromBackend()).not.toThrow();
        appendBubaoChatMessage('user', '还在');
        expect(getBubaoChatMessages().length).toBe(1);
    });

    it('存档里的汇报气泡也进名册：清屏加重复投递不复活', async () => {
        // 启动清屏不装回存档行，但存档行上的汇报键要进名册：
        // 否则清屏之后同键的补发会把同一件事复活。
        setBubaoChatPersistBridgeForTests({
            load: async () => ({
                messages: [{
                    role: 'assistant',
                    text: '「贪吃蛇」完成了。',
                    id: 1,
                    report: { reason: 'completed', projectPath: 'C:/t/snake', key: 'run1|completed', name: '贪吃蛇' },
                }],
                archived: [],
                spokenKeys: [],
                cleared: false,
                lastSeq: 1,
            }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        expect(getBubaoChatMessages()).toEqual([]);
        clearBubaoChat();
        expect(upsertBubaoChatReport(
            { reason: 'completed', projectPath: 'C:/t/snake', key: 'run1|completed', name: '贪吃蛇' },
            '「贪吃蛇」完成了。',
        )).toBe(-1);
        expect(getBubaoChatMessages().length).toBe(0);
    });
});

describe('bubaoChat 用户原话行（输入区召回源）', () => {
    beforeEach(() => {
        resetBubaoChatForTests();
    });

    it('只取用户行，按旧→新排序，跳过空文本（纯附件发送）', () => {
        appendBubaoChatMessage('user', '第一句');
        appendBubaoChatMessage('assistant', '回答');
        appendBubaoChatMessage('user', '   ');
        appendBubaoChatMessage('user', '第二句');
        const rows = getBubaoUserPromptRows();
        expect(rows.map((row) => row.text)).toEqual(['第一句', '第二句']);
        expect(rows[0]?.id).toBeLessThan(rows[1]?.id ?? 0);
    });

    it('连续相同的文本只留一行，隔行的相同文本保留', () => {
        appendBubaoChatMessage('user', '继续');
        appendBubaoChatMessage('assistant', '…');
        appendBubaoChatMessage('user', '继续');
        appendBubaoChatMessage('user', '再改一次');
        appendBubaoChatMessage('user', ' 继续 ');
        const rows = getBubaoUserPromptRows();
        expect(rows.map((row) => row.text)).toEqual(['继续', '再改一次', ' 继续 ']);
    });

    it('封顶取最新 100 条，归档里的旧行也是源', () => {
        for (let i = 0; i < 120; i++) {
            appendBubaoChatMessage('user', `第 ${i} 句`);
            appendBubaoChatMessage('assistant', `回 ${i}`);
        }
        const rows = getBubaoUserPromptRows();
        expect(rows.length).toBe(100);
        expect(rows[0]?.text).toBe('第 20 句');
        expect(rows[rows.length - 1]?.text).toBe('第 119 句');
    });

    it('引用稳定：两次通知之间返回同一份缓存，变更后换新', () => {
        appendBubaoChatMessage('user', 'a');
        const first = getBubaoUserPromptRows();
        expect(getBubaoUserPromptRows()).toBe(first);
        appendBubaoChatMessage('user', 'b');
        const second = getBubaoUserPromptRows();
        expect(second).not.toBe(first);
        expect(second.map((row) => row.text)).toEqual(['a', 'b']);
        clearBubaoChat();
        expect(getBubaoUserPromptRows()).toEqual([]);
    });
});


describe('bubaoChat 历史场次（P0-2）', () => {
    const blank: BubaoChatPersistedState = { messages: [], archived: [], spokenKeys: [], cleared: false, lastSeq: 0 };

    beforeEach(() => {
        resetBubaoChatForTests();
    });

    it('启动水合前先把上一场快照进历史表', async () => {
        const rotate = vi.fn(async () => ({ session_id: 'chat-old', archived: true }));
        setBubaoChatPersistBridgeForTests({ load: async () => blank, save: async () => {}, rotate });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(rotate).toHaveBeenCalledWith('startup'));
    });

    it('新开一场：当前场先留档，再清屏落新存档；任务板不在这个 store 里', async () => {
        const calls: string[] = [];
        const saved: BubaoChatPersistedState[] = [];
        const rotate = vi.fn(async (reason: string) => {
            calls.push(`rotate:${reason}`);
            return { session_id: 'chat-current', archived: true };
        });
        setBubaoChatPersistBridgeForTests({
            load: async () => blank,
            save: async (state) => { calls.push('save'); saved.push(state); },
            rotate,
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        appendBubaoChatMessage('user', '正在聊的这一场');
        const pending = newBubaoChatSession();
        // 界面清空是同步的。
        expect(getBubaoChatMessages()).toEqual([]);
        await pending;
        await vi.waitFor(() => expect(rotate).toHaveBeenCalledWith('new'));
        expect(calls.indexOf('rotate:new')).toBeGreaterThanOrEqual(0);
        await vi.waitFor(() => expect(saved.length).toBeGreaterThan(0));
        const last = saved[saved.length - 1];
        expect(last?.messages).toEqual([]);
        expect(last?.cleared).toBe(true);
    });

    it('接着这场聊：复制为新场次（新 id 续增）、跳过画像卡、导入去重键', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => blank,
            save: async (state) => { saved.push(state); },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(bubaoChatHydrationSettledForTests()).toBe(true));
        appendBubaoChatMessage('user', '上一场的问题');
        const lastId = getBubaoChatMessages().slice(-1)[0]!.id;

        const resumed = resumeBubaoChatSession({
            session_id: 'chat-old',
            messages: [
                { id: 1, role: 'user', text: '上一场的问题' },
                { id: 2, role: 'assistant', text: '上一场的回答', report: { reason: 'completed', key: 'run-old|completed', projectPath: 'D:/tasks/x', name: '旧任务' } },
                { id: 3, role: 'assistant', text: '早上好', briefing: { key: 'brief', greeting: '早上好', suggestions: [] } as never },
            ],
            spoken_keys: ['run-old|completed', 'run-other|failed'],
        });
        expect(resumed).toBe(true);
        const live = getBubaoChatMessages();
        expect(live.length).toBe(2);
        expect(live[0]?.text).toBe('上一场的问题');
        expect(live[0]?.id).toBeGreaterThan(lastId);
        expect(live[1]?.id).toBe(live[0]!.id + 1);
        expect(live.some((row) => row.briefing)).toBe(false);
        // 已说过的汇报补发不复活：去重键已经进了名册。
        expect(upsertBubaoChatReport({ reason: 'completed', key: 'run-other|failed', projectPath: 'D:/tasks/y', name: '别的' }, '旧汇报')).toBe(-1);
        await vi.waitFor(() => expect(saved.length).toBeGreaterThan(0));
    });

    it('历史列表/全文/删除走桥接；空列表不报错', async () => {
        const listSessions = vi.fn(async () => [{ session_id: 'chat-1', message_count: 2, ended_at: '2026-12-15T10:00:00Z' }]);
        const loadSession = vi.fn(async (id: string) => ({ session_id: id, messages: [{ id: 1, role: 'user' as const, text: 'hi' }] }));
        const deleteSession = vi.fn(async () => {});
        setBubaoChatPersistBridgeForTests({ load: async () => blank, save: async () => {}, listSessions, loadSession, deleteSession });
        expect(await listBubaoChatSessions()).toHaveLength(1);
        expect((await loadBubaoChatSession('chat-1'))?.messages[0]?.text).toBe('hi');
        expect(await deleteBubaoChatSession('chat-1')).toBe(true);
        expect(deleteSession).toHaveBeenCalledWith('chat-1');
        expect(await loadBubaoChatSession('')).toBeNull();
    });
});

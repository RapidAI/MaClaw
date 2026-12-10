import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
    appendBubaoChatMessage,
    bubaoChatHotCut,
    bubaoChatSignature,
    clearBubaoChat,
    getBubaoArchivedCount,
    getBubaoArchivedMessages,
    getBubaoChatCleared,
    getBubaoChatMessages,
    getBubaoUserPromptRows,
    hydrateBubaoChatFromBackend,
    resetBubaoChatForTests,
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

    it('水合把上一次的对话装回来，序号接着走', async () => {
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
        await vi.waitFor(() => expect(getBubaoChatMessages().length).toBe(1));
        expect(getBubaoChatMessages()[0]?.text).toBe('上次的问题');
        expect(getBubaoChatMessages()[0]?.id).toBe(7);
        expect(getBubaoArchivedMessages()[0]?.text).toBe('更早的一句');
        // 序号接着走：新消息的 id 不能与旧气泡撞号。
        expect(appendBubaoChatMessage('user', '新的')).toBe(8);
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

    it('水合期消息与存档撞号时，存档行让路重编号', async () => {
        let release: (state: BubaoChatPersistedState) => void = () => {};
        setBubaoChatPersistBridgeForTests({
            load: () => new Promise<BubaoChatPersistedState>((resolve) => { release = resolve; }),
            save: async () => {},
        });
        hydrateBubaoChatFromBackend();
        const id = appendBubaoChatMessage('user', '本轮新消息');
        release({
            messages: [
                { role: 'user', text: '存档第一句', id },
                { role: 'assistant', text: '存档第二句', id: 2 },
            ],
            archived: [{ role: 'user', text: '存档更早', id: 2 }],
            spokenKeys: [],
            cleared: false,
            lastSeq: 2,
        });
        await vi.waitFor(() => expect(getBubaoChatMessages().some((row) => row.text === '本轮新消息')).toBe(true));
        // 撞号的存档行换了号，水合期那条保住原 id：拿着旧 id 找气泡找的
        // 是本轮这条，不是存档里同号的旧气泡。
        expect(updateBubaoChatMessage(id, '本轮的改写')).toBe(true);
        expect(getBubaoChatMessages().find((row) => row.id === id)?.text).toBe('本轮的改写');
        const ids = [...getBubaoChatMessages(), ...getBubaoArchivedMessages()].map((row) => row.id);
        expect(new Set(ids).size).toBe(ids.length);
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
        await vi.waitFor(() => expect(saved.length).toBe(1));
        const payload = saved[0];
        expect(payload.messages[0]?.text).toBe('旧的一句');
        expect(payload.spokenKeys).toEqual(['k1']);
        expect(payload.lastSeq).toBe(3);
        // 后端按 camelCase 收这几个键：写成 snake_case 会被静默丢掉，
        // 说过的汇报键与序号一起丢。
        expect(Object.keys(payload)).toContain('spokenKeys');
        expect(Object.keys(payload)).toContain('lastSeq');
    });

    it('水合回来的行带 fromArchive，本轮新追加的不带，落盘时剥掉', async () => {
        const saved: BubaoChatPersistedState[] = [];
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
            save: async (state) => { saved.push(state); },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(getBubaoChatMessages().length).toBe(2));
        // 水合回来的都是历史：本轮不朗读（工作台的播报按这个标记跳过）。
        expect(getBubaoChatMessages().every((row) => row.fromArchive)).toBe(true);
        expect(getBubaoArchivedMessages().every((row) => row.fromArchive)).toBe(true);
        // 本轮新到的不是历史，照常播报。
        appendBubaoChatMessage('assistant', '本轮新到的回答');
        expect(getBubaoChatMessages().at(-1)?.fromArchive).toBeUndefined();
        // 落盘剥掉标记：存档里不带它，下次装载重新打。
        await vi.waitFor(() => expect(saved.length).toBeGreaterThan(0));
        expect(JSON.stringify(saved.at(-1))).not.toContain('fromArchive');
    });

    it('内容没变就不重复写盘', async () => {
        const saved: BubaoChatPersistedState[] = [];
        setBubaoChatPersistBridgeForTests({
            load: async () => blank,
            save: async (state) => { saved.push(state); },
        });
        hydrateBubaoChatFromBackend();
        await vi.waitFor(() => expect(saved.length).toBe(1));
        const id = appendBubaoChatMessage('user', '同一句');
        await vi.waitFor(() => expect(saved.length).toBe(2));
        // 空文案的改写不改状态：不该为同一份内容再写一次。
        updateBubaoChatMessage(id, '');
        await new Promise((resolve) => setTimeout(resolve, 700));
        expect(saved.length).toBe(2);
    });

    it('绑定缺失时不炸：读不到存档就按空白开始', () => {
        setBubaoChatPersistBridgeForTests(null);
        expect(() => hydrateBubaoChatFromBackend()).not.toThrow();
        appendBubaoChatMessage('user', '还在');
        expect(getBubaoChatMessages().length).toBe(1);
    });

    it('存档里的汇报气泡也进名册：清屏加重复投递不复活', async () => {
        // 键名册滚空了，但存档里还有带键的气泡：名册要靠气泡补齐，
        // 否则清屏之后同键的重复投递会把同一件事复活。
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
        await vi.waitFor(() => expect(getBubaoChatMessages().length).toBe(1));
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

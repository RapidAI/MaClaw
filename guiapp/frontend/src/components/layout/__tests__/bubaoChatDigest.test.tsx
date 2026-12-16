// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import {
    appendBubaoChatMessage,
    newBubaoChatSession,
    resetBubaoChatForTests,
    resumeBubaoChatSession,
    setBubaoChatPersistBridgeForTests,
    type BubaoChatPersistBridge,
} from "../bubaoChat";
import {
    bubaoChatDigestForPrompt,
    flushBubaoChatDigestNow,
    getBubaoChatDigest,
    resetBubaoChatDigestForTests,
    type BubaoChatDigest,
} from "../bubaoChatDigest";
import { BubaoHistoryDialog } from "../BubaoHistoryDialog";

function digest(rev: number, toId: number, decisions: string[], sessionId = "current"): BubaoChatDigest {
    return {
        session_id: sessionId,
        from_id: toId > 0 ? 1 : 0,
        to_id: toId,
        rev,
        sections: {
            decisions,
            preferences: [],
            open_questions: [],
            files: [],
            task_names: [],
        },
        prompt_version: "bubao-chat-digest-v1",
    };
}

function bridgeFor(over: Partial<BubaoChatPersistBridge> = {}): BubaoChatPersistBridge {
    return {
        load: async () => ({ messages: [], archived: [], spokenKeys: [], cleared: true, lastSeq: 0 }),
        save: async () => {},
        rotate: async () => ({ session_id: "", archived: false }),
        getDigest: async () => null,
        updateDigest: async () => null,
        resumeDigest: async () => null,
        ...over,
    };
}

function deferred<T>() {
    let resolve!: (value: T) => void;
    let reject!: (reason?: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
        resolve = res;
        reject = rej;
    });
    return { promise, resolve, reject };
}

describe("布宝对话摘要前端通道（P1-3）", () => {
    beforeEach(() => {
        resetBubaoChatForTests();
    });
    afterEach(() => {
        cleanup();
    });

    it("逐轮增量提交：只送上一版 to_id 之后的新增片段，并带上 expectedRev", async () => {
        const getDigest = vi.fn().mockResolvedValue(null);
        const updateDigest = vi.fn()
            .mockResolvedValueOnce(digest(1, 2, ["把周报改成每周五"]))
            .mockResolvedValueOnce(digest(2, 4, ["把周报改成每周五", "保留每月汇总"]));
        setBubaoChatPersistBridgeForTests(bridgeFor({ getDigest, updateDigest }));
        appendBubaoChatMessage("user", "把周报改成每周五");
        appendBubaoChatMessage("assistant", "好的，已改成每周五");
        await flushBubaoChatDigestNow();

        expect(updateDigest).toHaveBeenCalledTimes(1);
        const first = updateDigest.mock.calls[0][0] as { sessionId: string; expectedRev: number; messages: Array<{ id: number }> };
        expect(first.sessionId).toBe("current");
        expect(first.expectedRev).toBe(0);
        expect(first.messages.map((m) => m.id)).toEqual([1, 2]);
        expect(getBubaoChatDigest()?.rev).toBe(1);
        expect(getBubaoChatDigest()?.to_id).toBe(2);

        appendBubaoChatMessage("user", "每月汇总也留着");
        appendBubaoChatMessage("assistant", "好，每月汇总不动");
        await flushBubaoChatDigestNow();

        expect(updateDigest).toHaveBeenCalledTimes(2);
        const second = updateDigest.mock.calls[1][0] as { sessionId: string; expectedRev: number; messages: Array<{ id: number }> };
        expect(second.expectedRev).toBe(1);
        expect(second.messages.map((m) => m.id)).toEqual([3, 4]);
        expect(getBubaoChatDigest()?.rev).toBe(2);
        expect(getBubaoChatDigest()?.sections.decisions).toEqual(["把周报改成每周五", "保留每月汇总"]);
    });

    it("thinking 气泡、空文本与未收口的一问一答不触发摘要", async () => {
        const getDigest = vi.fn().mockResolvedValue(null);
        const updateDigest = vi.fn().mockResolvedValue(digest(1, 4, ["记下了"]));
        setBubaoChatPersistBridgeForTests(bridgeFor({ getDigest, updateDigest }));
        appendBubaoChatMessage("assistant", "", undefined, { thinking: true });
        appendBubaoChatMessage("user", "明天提醒我交周报");
        await flushBubaoChatDigestNow();
        expect(updateDigest).not.toHaveBeenCalled();

        appendBubaoChatMessage("assistant", "", undefined, { thinking: true });
        await flushBubaoChatDigestNow();
        expect(updateDigest).not.toHaveBeenCalled();

        appendBubaoChatMessage("assistant", "好，明天提醒你");
        await flushBubaoChatDigestNow();
        expect(updateDigest).toHaveBeenCalledTimes(1);
        const req = updateDigest.mock.calls[0][0] as { messages: Array<{ id: number; text: string }> };
        // 空气泡被过滤，只送定稿的两条。
        expect(req.messages.map((m) => m.id)).toEqual([2, 4]);
        expect(req.messages.map((m) => m.text)).toEqual(["明天提醒我交周报", "好，明天提醒你"]);
    });

    it("单飞：在飞期间又完成一轮，等本次返回后按最新 rev 重跑", async () => {
        const first = deferred<BubaoChatDigest>();
        const calls: Array<{ expectedRev: number; messages: Array<{ id: number }> }> = [];
        const updateDigest = vi.fn((req: { expectedRev: number; messages: Array<{ id: number }> }) => {
            calls.push(req);
            if (calls.length === 1) return first.promise;
            return Promise.resolve(digest(2, 4, ["第一条决定", "第二条决定"]));
        });
        setBubaoChatPersistBridgeForTests(bridgeFor({
            getDigest: vi.fn().mockResolvedValue(null),
            updateDigest: updateDigest as unknown as BubaoChatPersistBridge["updateDigest"],
        }));
        appendBubaoChatMessage("user", "第一句");
        appendBubaoChatMessage("assistant", "第一答");
        const flushing = flushBubaoChatDigestNow();
        await waitFor(() => expect(updateDigest).toHaveBeenCalledTimes(1));

        appendBubaoChatMessage("user", "第二句");
        appendBubaoChatMessage("assistant", "第二答");
        first.resolve(digest(1, 2, ["第一条决定"]));
        await flushing;

        expect(updateDigest).toHaveBeenCalledTimes(2);
        expect(calls[1].expectedRev).toBe(1);
        expect(calls[1].messages.map((m) => m.id)).toEqual([3, 4]);
        expect(getBubaoChatDigest()?.rev).toBe(2);
        expect(getBubaoChatDigest()?.to_id).toBe(4);
    });

    it("丢弃过期 rev 与倒退 to_id 的返回，不覆盖已采用的摘要", async () => {
        const getDigest = vi.fn().mockResolvedValue(digest(3, 0, ["旧版决定"]));
        const updateDigest = vi.fn().mockResolvedValue(digest(2, 2, ["过期决定"]));
        setBubaoChatPersistBridgeForTests(bridgeFor({ getDigest, updateDigest }));
        appendBubaoChatMessage("user", "新一句");
        appendBubaoChatMessage("assistant", "新一答");
        await flushBubaoChatDigestNow();

        expect(updateDigest).toHaveBeenCalledTimes(1);
        expect(getBubaoChatDigest()?.rev).toBe(3);
        expect(getBubaoChatDigest()?.sections.decisions).toEqual(["旧版决定"]);
    });

    it("rev 更大但 to_id 落后也丢弃", async () => {
        const getDigest = vi.fn().mockResolvedValue(digest(3, 4, ["旧范围决定"]));
        const updateDigest = vi.fn().mockResolvedValue(digest(4, 0, ["覆盖范围变小"]));
        setBubaoChatPersistBridgeForTests(bridgeFor({ getDigest, updateDigest }));
        // 当前摘要已整理到 to_id=4：新消息从 5 开始。
        appendBubaoChatMessage("user", "一");
        appendBubaoChatMessage("assistant", "二");
        appendBubaoChatMessage("user", "三");
        appendBubaoChatMessage("assistant", "四");
        appendBubaoChatMessage("user", "五");
        appendBubaoChatMessage("assistant", "六");
        await flushBubaoChatDigestNow();

        expect(updateDigest).toHaveBeenCalledTimes(1);
        const req = updateDigest.mock.calls[0][0] as { messages: Array<{ id: number }> };
        expect(req.messages.map((m) => m.id)).toEqual([5, 6]);
        expect(getBubaoChatDigest()?.rev).toBe(3);
        expect(getBubaoChatDigest()?.to_id).toBe(4);
        expect(getBubaoChatDigest()?.sections.decisions).toEqual(["旧范围决定"]);
    });

    it("失败保留上一版，下一次触发从上一版 to_id 重试", async () => {
        const updateDigest = vi.fn()
            .mockResolvedValueOnce(digest(1, 2, ["已记下"]))
            .mockRejectedValueOnce(new Error("timeout"))
            .mockResolvedValueOnce(digest(2, 4, ["已记下", "第二轮"]));
        setBubaoChatPersistBridgeForTests(bridgeFor({
            getDigest: vi.fn().mockResolvedValue(null),
            updateDigest,
        }));
        appendBubaoChatMessage("user", "第一句");
        appendBubaoChatMessage("assistant", "第一答");
        await flushBubaoChatDigestNow();
        expect(getBubaoChatDigest()?.rev).toBe(1);

        appendBubaoChatMessage("user", "第二句");
        appendBubaoChatMessage("assistant", "第二答");
        await flushBubaoChatDigestNow();
        expect(updateDigest).toHaveBeenCalledTimes(2);
        // 失败后上一版摘要原样保留。
        expect(getBubaoChatDigest()?.rev).toBe(1);
        expect(getBubaoChatDigest()?.to_id).toBe(2);
        expect(getBubaoChatDigest()?.sections.decisions).toEqual(["已记下"]);

        await flushBubaoChatDigestNow();
        expect(updateDigest).toHaveBeenCalledTimes(3);
        const retry = updateDigest.mock.calls[2][0] as { expectedRev: number; messages: Array<{ id: number }> };
        expect(retry.expectedRev).toBe(1);
        expect(retry.messages.map((m) => m.id)).toEqual([3, 4]);
        expect(getBubaoChatDigest()?.rev).toBe(2);
        expect(getBubaoChatDigest()?.sections.decisions).toEqual(["已记下", "第二轮"]);
    });

    it("接着聊沿用旧场摘要，新开一场清空摘要", async () => {
        const resumeDigest = vi.fn().mockResolvedValue(digest(2, 6, ["旧场决定"], "sess-old"));
        setBubaoChatPersistBridgeForTests(bridgeFor({
            getDigest: vi.fn().mockResolvedValue(null),
            resumeDigest,
        }));
        const ok = resumeBubaoChatSession({
            session_id: "sess-old",
            messages: [
                { id: 1, role: "user", text: "旧问题" },
                { id: 2, role: "assistant", text: "旧回答" },
            ],
        });
        expect(ok).toBe(true);
        await waitFor(() => expect(getBubaoChatDigest()?.rev).toBe(2));
        expect(resumeDigest).toHaveBeenCalledWith("sess-old");
        expect(getBubaoChatDigest()?.sections.decisions).toEqual(["旧场决定"]);
        expect(bubaoChatDigestForPrompt()?.rev).toBe(2);

        await newBubaoChatSession();
        expect(getBubaoChatDigest()).toBeNull();
        expect(bubaoChatDigestForPrompt()).toBeUndefined();
    });

    it("没有内容时不向协调者提示词注入摘要", async () => {
        setBubaoChatPersistBridgeForTests(bridgeFor({
            getDigest: vi.fn().mockResolvedValue(null),
            updateDigest: vi.fn().mockResolvedValue(digest(0, 0, [])),
        }));
        expect(bubaoChatDigestForPrompt()).toBeUndefined();
        appendBubaoChatMessage("user", "问一句");
        appendBubaoChatMessage("assistant", "答一句");
        await flushBubaoChatDigestNow();
        expect(bubaoChatDigestForPrompt()).toBeUndefined();
    });

    it("查看历史消息顶部只读展示当前摘要", async () => {
        setBubaoChatPersistBridgeForTests(bridgeFor({
            getDigest: vi.fn().mockResolvedValue(null),
            updateDigest: vi.fn().mockResolvedValue({
                ...digest(1, 2, ["周报定在周五"]),
                sections: {
                    decisions: ["周报定在周五"],
                    preferences: ["不要用英文标题"],
                    open_questions: ["要不要抄送同事"],
                    files: ["周报模板.md"],
                    task_names: ["每周汇总"],
                },
            }),
        }));
        appendBubaoChatMessage("user", "以后周报放周五，标题用中文");
        appendBubaoChatMessage("assistant", "好，记下了");
        await flushBubaoChatDigestNow();

        render(<BubaoHistoryDialog lang="zh-Hans" onClose={() => {}} />);
        const panel = screen.getByTestId("bubao-history-digest");
        expect(within(panel).getByText("较早对话摘要（只读）")).toBeTruthy();
        const decisions = within(panel).getAllByTestId("bubao-chat-digest-row").find((row) => row.getAttribute("data-section") === "decisions");
        expect(decisions).toBeTruthy();
        expect(within(decisions as HTMLElement).getByText("周报定在周五")).toBeTruthy();
        // 只读：摘要区里没有按钮/可编辑控件。
        expect(within(panel).queryAllByRole("button")).toHaveLength(0);
        expect(within(panel).queryAllByRole("textbox")).toHaveLength(0);
    });

    it("reset 后摘要通道停用，普通假桥接不会触发摘要调用", async () => {
        const updateDigest = vi.fn().mockResolvedValue(digest(1, 2, ["不该被调用"]));
        setBubaoChatPersistBridgeForTests(bridgeFor({
            getDigest: vi.fn().mockResolvedValue(null),
            updateDigest,
        }));
        resetBubaoChatDigestForTests();
        // 注入了缺少摘要三方法的旧假桥接：摘要停用。
        setBubaoChatPersistBridgeForTests({
            load: async () => ({ messages: [], archived: [], spokenKeys: [], cleared: true, lastSeq: 0 }),
            save: async () => {},
        });
        appendBubaoChatMessage("user", "你好");
        appendBubaoChatMessage("assistant", "你好呀");
        await act(async () => {
            await flushBubaoChatDigestNow();
        });
        expect(updateDigest).not.toHaveBeenCalled();
        expect(getBubaoChatDigest()).toBeNull();
    });
});

// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
    FileCompanionTalkPane,
    mergeTalkTail,
    dropTalkForTokens,
    forgetTalkPath,
    noteTalkBroadcast,
    noteTalkGroups,
    noteTalkRevision,
    pickTalkRoom,
    resetTalkStore,
    rememberTalkScroll,
    revealTalkQuote,
    ensureTalkLoaded,
    setTalkMode,
    selectedTalkRoom,
    sendTalkLine,
    talkArrivalCount,
    talkBodyProblem,
    talkMode,
    talkOriginUnsupported,
    talkRooms,
    talkTail,
    talkRoomLabel,
    talkUnread,
    type TalkLine,
} from "./FileCompanionTalk";
import { FetchFileCompanionShareTalk, ListFileCompanionGroups, PostFileCompanionShareTalk } from "../../../wailsjs/go/main/App";

vi.mock("../../../wailsjs/go/main/App", () => ({
    ListFileCompanionGroups: vi.fn(async () => []),
    FetchFileCompanionShareTalk: vi.fn(async () => ({
        talk_revision: 1,
        oldest_seq: 1,
        reset: false,
        messages: [{ id: "ct_0123456789abcdef", seq: 1, author: "甲", text: "你好", at: "2026-12-12T00:00:00Z" }],
    })),
    PostFileCompanionShareTalk: vi.fn(),
}));

const fetchTalk = vi.mocked(FetchFileCompanionShareTalk);
const postTalk = vi.mocked(PostFileCompanionShareTalk);
const listGroups = vi.mocked(ListFileCompanionGroups);

beforeEach(() => {
    resetTalkStore();
    fetchTalk.mockClear();
    postTalk.mockClear();
});

describe("file companion talk", () => {
    it("seeds the first revision and dots only a later one", () => {
        expect(noteTalkRevision("cd_0123456789abcdef0123456789abcdef", 3)).toBe("seed");
        noteTalkBroadcast([{ token: "cd_0123456789abcdef0123456789abcdef", revision: 3 }]);
        expect(talkUnread("cd_0123456789abcdef0123456789abcdef")).toBe(false);
        noteTalkBroadcast([{ token: "cd_0123456789abcdef0123456789abcdef", revision: 4 }]);
        expect(talkUnread("cd_0123456789abcdef0123456789abcdef")).toBe(true);
        noteTalkBroadcast([{ token: "cd_0123456789abcdef0123456789abcdef", revision: 2 }]);
        expect(talkUnread("cd_0123456789abcdef0123456789abcdef")).toBe(true);
        expect(fetchTalk).not.toHaveBeenCalled();
    });

    it("drops a room that left and still notices a later line", async () => {
        const path = "C:/a.pdf";
        const mine = { token: "cd_0123456789abcdef0123456789abcdef", mine: true };
        const received = { token: "cd_fedcba9876543210fedcba9876543210", mine: false };
        fetchTalk.mockResolvedValueOnce({
            talk_revision: 2,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_0123456789abcdef", seq: 2, author: "甲", text: "在", at: "" }],
        });
        selectedTalkRoom(path, [mine, received]);
        ensureTalkLoaded(received.token);
        await waitFor(() => expect(talkTail(received.token)?.messages[0]?.text).toBe("在"));
        noteTalkBroadcast([{ token: received.token, revision: 3 }]);
        expect(talkUnread(received.token)).toBe(true);
        expect(selectedTalkRoom(path, [mine])).toBe(mine.token);
        expect(talkTail(received.token)).toBeUndefined();
        expect(talkUnread(received.token)).toBe(false);
        noteTalkBroadcast([{ token: received.token, revision: 3 }]);
        expect(talkUnread(received.token)).toBe(false);
        noteTalkBroadcast([{ token: received.token, revision: 4 }]);
        expect(talkUnread(received.token)).toBe(true);
    });

    it("dots a line that arrives after the file tab closes", () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        noteTalkRevision(token, 1);
        dropTalkForTokens([token]);
        expect(talkTail(token)).toBeUndefined();
        noteTalkBroadcast([{ token, revision: 2 }]);
        expect(talkUnread(token)).toBe(true);
    });

    it("shows the first line that arrives while the room is open", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        fetchTalk.mockResolvedValueOnce({ talk_revision: 0, oldest_seq: 1, reset: false, messages: [] });
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        await waitFor(() => expect(fetchTalk).toHaveBeenCalledTimes(1));
        fetchTalk.mockResolvedValueOnce({
            talk_revision: 1,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_0123456789abcdef", seq: 1, author: "甲", text: "刚到", at: "2026-12-12T00:00:00Z" }],
        });
        noteTalkBroadcast([{ token, revision: 1 }]);
        expect(await screen.findByText("刚到")).toBeTruthy();
        expect(talkUnread(token)).toBe(false);
        expect(fetchTalk).toHaveBeenCalledTimes(2);
    });

    it("sends to the selected room, not the first share of the path", () => {
        const mine = { token: "cd_0123456789abcdef0123456789abcdef", mine: true };
        const received = { token: "cd_fedcba9876543210fedcba9876543210", mine: false };
        expect(pickTalkRoom([mine, received], received.token)).toBe(received.token);
        expect(pickTalkRoom([received], "")).toBe(received.token);
        expect(pickTalkRoom([mine, received], "")).toBe(received.token);
        const another = { token: "cd_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mine: false };
        expect(pickTalkRoom([mine, received, another], "")).toBe(mine.token);
        expect(talkRoomLabel({ token: mine.token, mine: true, visibility: "group", groupId: "龙芯组" })).toBe("龙芯组");
        const group = "cg_" + "ab".repeat(16);
        expect(talkRoomLabel({ token: mine.token, mine: true, visibility: "group", groupId: group })).toBe("群组");
        noteTalkGroups([{ id: group, name: "论文组" }]);
        expect(talkRoomLabel({ token: mine.token, mine: true, visibility: "group", groupId: group })).toBe("论文组");
        expect(talkRoomLabel({ token: mine.token, mine: true, visibility: "person", target: "甲" })).toBe("甲");
        expect(talkRoomLabel({ token: mine.token, mine: true })).toBe("我的分享");
        expect(talkRoomLabel(received)).toBe("分享");
    });

    it("keeps the tail when older lines have fallen off", () => {
        const local: TalkLine[] = [
            { id: "ct_aaaaaaaaaaaaaaaa", seq: 1, author: "甲", text: "旧", at: "" },
            { id: "ct_bbbbbbbbbbbbbbbb", seq: 2, author: "甲", text: "留", at: "" },
        ];
        const merged = mergeTalkTail(local, 2, [{ id: "ct_cccccccccccccccc", seq: 3, author: "乙", text: "新", at: "" }], false);
        expect(merged.gap).toBe(true);
        expect(merged.messages.map((line) => line.text)).toEqual(["留", "新"]);
        expect(talkArrivalCount(local, merged.messages)).toBe(1);
        const reset = mergeTalkTail(local, 1, [{ id: "ct_dddddddddddddddd", seq: 1, author: "甲", text: "整段", at: "" }], true);
        expect(reset.gap).toBe(false);
        expect(reset.messages.map((line) => line.text)).toEqual(["整段"]);
        const withFailed = mergeTalkTail(
            [...local, { id: "ct_ffffffffffffffff", seq: 0, author: "", text: "没发出", at: "", failed: true }],
            1,
            [{ id: "ct_dddddddddddddddd", seq: 1, author: "甲", text: "整段", at: "" }],
            true,
        );
        expect(withFailed.messages.map((line) => line.text)).toEqual(["整段", "没发出"]);
        const landed = mergeTalkTail(
            [...local, { id: "ct_cccccccccccccccc", seq: 0, author: "", text: "没发出", at: "", failed: true }],
            1,
            [{ id: "ct_cccccccccccccccc", seq: 3, author: "甲", text: "没发出", at: "" }],
            false,
        );
        expect(landed.messages.map((line) => line.text)).toEqual(["旧", "留", "没发出"]);
        expect(landed.messages.some((line) => line.failed)).toBe(false);
        const rolled = mergeTalkTail(local, 50, [{ id: "ct_eeeeeeeeeeeeeeee", seq: 50, author: "甲", text: "后半", at: "" }], true);
        expect(rolled.gap).toBe(true);
        expect(rolled.messages.map((line) => line.text)).toEqual(["后半"]);
    });

    it("does not fetch the same revision again after collapse or a room switch", async () => {
        const parts = [
            { token: "cd_0123456789abcdef0123456789abcdef", mine: true },
            { token: "cd_fedcba9876543210fedcba9876543210", mine: false },
        ];
        const view = render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        await screen.findByText("你好");
        expect(fetchTalk).toHaveBeenCalledTimes(1);
        view.unmount();
        const again = render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        await screen.findByText("你好");
        expect(fetchTalk).toHaveBeenCalledTimes(1);
        again.unmount();
        const other = render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[1].token} parts={parts} />);
        await waitFor(() => expect(fetchTalk).toHaveBeenCalledTimes(2));
        other.unmount();
        render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        expect(fetchTalk).toHaveBeenCalledTimes(2);
        expect(talkTail(parts[0].token)?.messages[0].text).toBe("你好");
        dropTalkForTokens([parts[0].token]);
        expect(talkTail(parts[0].token)).toBeUndefined();
    });

    it("names the current room on the send button and keeps a failed line under it", async () => {
        postTalk.mockRejectedValueOnce(new Error("down"));
        const parts = [
            { token: "cd_0123456789abcdef0123456789abcdef", mine: true },
            { token: "cd_fedcba9876543210fedcba9876543210", mine: false },
        ];
        const view = render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[1].token} parts={parts} />);
        expect(screen.getByTestId("file-companion-talk-send").textContent).toBe("发送到分享");
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "没发出去" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect((await screen.findByTestId("file-companion-talk-failed")).textContent).toContain("发送失败");
        expect(screen.getByTestId("file-companion-talk-log").textContent).not.toContain("没发出去");
        await waitFor(() => expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(""));
        const firstID = postTalk.mock.calls[0]?.[1];
        postTalk.mockResolvedValueOnce({
            talk_revision: 2,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: firstID, seq: 2, author: "甲", text: "没发出去", at: "2026-12-12T00:00:00Z" }],
        });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(postTalk).toHaveBeenCalledTimes(2));
        expect(postTalk.mock.calls[1]?.[1]).toBe(firstID);
        view.rerender(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "留给这一间" } });
        view.rerender(<FileCompanionTalkPane path="C:/a.pdf" token={parts[1].token} parts={parts} />);
        expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe("");
        view.rerender(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe("留给这一间");
    });

    it("hides talk on an old hub without hiding another origin", async () => {
        fetchTalk.mockResolvedValueOnce({ unsupported: true, talk_revision: 0, oldest_seq: 0, reset: false, messages: [] } as never);
        const parts = [{ token: "cd_0123456789abcdef0123456789abcdef", mine: false, hubOrigin: "https://old.example" }];
        render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        await waitFor(() => expect(talkOriginUnsupported("https://old.example")).toBe(true));
        expect(talkOriginUnsupported("https://home.example")).toBe(false);
        const home = { token: "cd_fedcba9876543210fedcba9876543210", mine: true, hubOrigin: "https://home.example" };
        expect(talkRooms([parts[0], home]).map((part) => part.token)).toEqual([home.token]);
    });

    it("does not hide home rooms when a share with no hub origin has no talk route", async () => {
        fetchTalk.mockResolvedValueOnce({ unsupported: true, talk_revision: 0, oldest_seq: 0, reset: false, messages: [] } as never);
        const home = { token: "cd_0123456789abcdef0123456789abcdef", mine: true };
        const other = { token: "cd_fedcba9876543210fedcba9876543210", mine: true };
        render(<FileCompanionTalkPane path="C:/a.pdf" token={home.token} parts={[home]} />);
        await waitFor(() => expect(fetchTalk).toHaveBeenCalled());
        await act(async () => { await Promise.resolve(); });
        expect(talkOriginUnsupported("")).toBe(false);
        expect(talkRooms([home, other]).map((part) => part.token)).toEqual([home.token, other.token]);
    });
    it("puts the unread mark on the room that moved", () => {
        const mine = "cd_0123456789abcdef0123456789abcdef";
        const received = "cd_fedcba9876543210fedcba9876543210";
        noteTalkRevision(received, 1);
        noteTalkBroadcast([{ token: received, revision: 2 }]);
        const parts = [
            { token: mine, mine: true },
            { token: received, mine: false },
        ];
        render(<FileCompanionTalkPane path="C:/a.pdf" token={mine} parts={parts} />);
        expect(screen.getByTestId(`file-companion-talk-room-${received}`).querySelector(".file-companion-talk-unread")).not.toBeNull();
        expect(screen.getByTestId(`file-companion-talk-room-${mine}`).querySelector(".file-companion-talk-unread")).toBeNull();
    });

    it("keeps a published line when the same id is retried", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        const id = "ct_0123456789abcdef";
        postTalk.mockResolvedValueOnce({
            talk_revision: 1,
            oldest_seq: 1,
            reset: false,
            messages: [{ id, seq: 1, author: "甲", text: "已经在", at: "" }],
        });
        await sendTalkLine(token, "已经在", undefined, id);
        postTalk.mockRejectedValueOnce(new Error("down"));
        await sendTalkLine(token, "已经在", undefined, id);
        expect(talkTail(token)?.messages.filter((line) => !line.failed).map((line) => line.text)).toEqual(["已经在"]);
        expect(talkTail(token)?.messages.some((line) => line.failed)).toBe(false);
        postTalk.mockResolvedValueOnce({ talk_revision: 1, oldest_seq: 1, reset: false, messages: [] });
        await sendTalkLine(token, "已经在", undefined, id);
        expect(talkTail(token)?.messages.map((line) => line.text)).toEqual(["已经在"]);
    });

    it("keeps a different failed line when another send lands", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockRejectedValueOnce(new Error("down"));
        await sendTalkLine(token, "没发出", undefined, "ct_aaaaaaaaaaaaaaaa");
        postTalk.mockResolvedValueOnce({
            talk_revision: 1,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_bbbbbbbbbbbbbbbb", seq: 1, author: "甲", text: "发出了", at: "" }],
        });
        await sendTalkLine(token, "发出了", undefined, "ct_bbbbbbbbbbbbbbbb");
        const messages = talkTail(token)?.messages ?? [];
        expect(messages.filter((line) => !line.failed).map((line) => line.text)).toEqual(["发出了"]);
        expect(messages.filter((line) => line.failed).map((line) => line.text)).toEqual(["没发出"]);
    });

    it("keeps an earlier failed line when a later send also fails", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockRejectedValueOnce(new Error("down"));
        await sendTalkLine(token, "没发出", undefined, "ct_aaaaaaaaaaaaaaaa");
        postTalk.mockRejectedValueOnce(new Error("down"));
        await sendTalkLine(token, "也没发出", undefined, "ct_bbbbbbbbbbbbbbbb");
        expect(talkTail(token)?.messages.filter((line) => line.failed).map((line) => line.text)).toEqual(["没发出", "也没发出"]);
    });

    it("retries the failed line that is still on screen", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockRejectedValueOnce(new Error("down"));
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "没发出" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect((await screen.findByTestId("file-companion-talk-failed")).textContent).toContain("没发出");
        const firstID = postTalk.mock.calls[0]?.[1];
        postTalk.mockResolvedValueOnce({
            talk_revision: 1,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_bbbbbbbbbbbbbbbb", seq: 1, author: "甲", text: "发出了", at: "" }],
        });
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "发出了" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(screen.getByTestId("file-companion-talk-log").textContent).toContain("发出了"));
        expect(screen.getByTestId("file-companion-talk-failed").textContent).toContain("没发出");
        await waitFor(() => expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(""));
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(postTalk).toHaveBeenCalledTimes(3));
        expect(postTalk.mock.calls[2]?.[1]).toBe(firstID);
    });

    it("retries an earlier failed line when that text is sent again", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockRejectedValue(new Error("down"));
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "头一句" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect((await screen.findByTestId("file-companion-talk-failed")).textContent).toContain("头一句");
        const firstID = postTalk.mock.calls[0]?.[1];
        await waitFor(() => expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(""));
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "后一句" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(screen.getByTestId("file-companion-talk-failed").textContent).toContain("后一句"));
        await waitFor(() => expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(""));
        postTalk.mockResolvedValueOnce({
            talk_revision: 1,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: firstID, seq: 1, author: "甲", text: "头一句", at: "" }],
        });
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "头一句" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(postTalk).toHaveBeenCalledTimes(3));
        expect(postTalk.mock.calls[2]?.[1]).toBe(firstID);
    });

    it("keeps a failed line when the success page starts after it", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        const id = "ct_aaaaaaaaaaaaaaaa";
        postTalk.mockRejectedValueOnce(new Error("down"));
        expect(await sendTalkLine(token, "没发出", undefined, id)).toBe(false);
        postTalk.mockResolvedValueOnce({
            talk_revision: 4,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_bbbbbbbbbbbbbbbb", seq: 4, author: "甲", text: "后来的", at: "" }],
        });
        expect(await sendTalkLine(token, "没发出", undefined, id)).toBe(false);
        const lines = talkTail(token)?.messages ?? [];
        expect(lines.some((line) => line.failed && line.id === id && line.text === "没发出")).toBe(true);
        expect(lines.some((line) => line.text === "后来的")).toBe(true);
    });

    it("keeps the line when this hub has no talk route", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockResolvedValueOnce({ unsupported: true, talk_revision: 0, oldest_seq: 0, reset: false, messages: [] } as never);
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        await screen.findByText("你好");
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "没送出" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect((await screen.findByTestId("file-companion-talk-failed")).textContent).toContain("没送出");
        expect(talkOriginUnsupported("")).toBe(false);
    });

    it("clears a sent draft that only differed by bidi marks", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockResolvedValueOnce({
            talk_revision: 2,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_bbbbbbbbbbbbbbbb", seq: 2, author: "甲", text: "在", at: "" }],
        });
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        await screen.findByText("你好");
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "在\u202A" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(postTalk).toHaveBeenCalled());
        expect(postTalk.mock.calls[0]?.[2]).toBe("在");
        await waitFor(() => expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(""));
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect(postTalk).toHaveBeenCalledTimes(1);
    });

    it("does not send a draft that cleans down to nothing", () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        const marks = "\u202A\u202E";
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: marks } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect(postTalk).not.toHaveBeenCalled();
        expect(screen.getByTestId("file-companion-talk-notice").textContent).toContain("请填写内容");
        expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(marks);
    });

    it("keeps an overlong draft in the box and does not post it", () => {
        const parts = [{ token: "cd_0123456789abcdef0123456789abcdef", mine: true }];
        render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        const tooLong = "字".repeat(401);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: tooLong } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect(postTalk).not.toHaveBeenCalled();
        expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(tooLong);
        expect(screen.getByTestId("file-companion-talk-notice").textContent).toContain("内容过长");
        expect(talkBodyProblem("a\nb\nc\nd\ne\nf")).toBe("内容过长");
        expect(talkBodyProblem("a".repeat(2049))).toBe("内容过长");
        expect(talkBodyProblem("四个换行\n\n\n\n可以")).toBe("");
    });

    it("shows every failed line, not only the latest", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        postTalk.mockRejectedValueOnce(new Error("down"));
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "头一句" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect((await screen.findByTestId("file-companion-talk-failed")).textContent).toContain("头一句");
        await waitFor(() => expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe(""));
        postTalk.mockRejectedValueOnce(new Error("分享链接已过期"));
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "后一句" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        await waitFor(() => expect(screen.getByTestId("file-companion-talk-failed").textContent).toContain("后一句"));
        const failed = screen.getByTestId("file-companion-talk-failed").textContent ?? "";
        expect(failed).toContain("头一句");
        expect(failed).toContain("分享链接已过期");
    });

    it("shows the hub limit when a send is refused", async () => {
        postTalk.mockRejectedValueOnce(new Error("说得太快了"));
        const parts = [{ token: "cd_0123456789abcdef0123456789abcdef", mine: true }];
        render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "太快" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        expect((await screen.findByTestId("file-companion-talk-failed")).textContent).toContain("说得太快了");
    });

    it("keeps a foreign room's origin when a later notice omits it", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        const origin = "https://other.example";
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: false, hubOrigin: origin }]} />);
        await screen.findByText("你好");
        expect(talkTail(token)?.origin).toBe(origin);
        fetchTalk.mockResolvedValueOnce({
            talk_revision: 2,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_fedcba9876543210", seq: 2, author: "乙", text: "又来", at: "2026-12-12T00:00:01Z" }],
        });
        noteTalkBroadcast([{ token, revision: 2 }]);
        expect(await screen.findByText("又来")).toBeTruthy();
        expect(talkTail(token)?.origin).toBe(origin);
    });

    it("does not treat a programmatic scroll as the reader leaving the bottom", async () => {
        const frames: Array<(time: number) => void> = [];
        vi.stubGlobal("requestAnimationFrame", (cb: (time: number) => void) => {
            frames.push(cb);
            return frames.length;
        });
        const scrollHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollHeight");
        const clientHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientHeight");
        Object.defineProperty(HTMLElement.prototype, "scrollHeight", { configurable: true, get() { return 500; } });
        Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, get() { return 120; } });
        try {
            const token = "cd_0123456789abcdef0123456789abcdef";
            render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
            await screen.findByText("你好");
            const log = screen.getByTestId("file-companion-talk-log");
            log.scrollTop = 0;
            fireEvent.scroll(log);
            expect(talkTail(token)?.pinned).toBe(true);
            while (frames.length > 0) {
                const batch = frames.splice(0, frames.length);
                for (const frame of batch) frame(0);
            }
            log.scrollTop = 0;
            fireEvent.scroll(log);
            expect(talkTail(token)?.pinned).toBe(false);
        } finally {
            vi.unstubAllGlobals();
            if (scrollHeight) Object.defineProperty(HTMLElement.prototype, "scrollHeight", scrollHeight);
            else Reflect.deleteProperty(HTMLElement.prototype, "scrollHeight");
            if (clientHeight) Object.defineProperty(HTMLElement.prototype, "clientHeight", clientHeight);
            else Reflect.deleteProperty(HTMLElement.prototype, "clientHeight");
        }
    });

    it("shows the group name on the room and the send button", async () => {
        const group = "cg_" + "cd".repeat(16);
        const token = "cd_0123456789abcdef0123456789abcdef";
        const other = "cd_fedcba9876543210fedcba9876543210";
        listGroups.mockResolvedValueOnce([{ id: group, name: "论文组" }]);
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[
            { token, mine: true, visibility: "group", groupId: group },
            { token: other, mine: false },
        ]} />);
        await waitFor(() => expect(screen.getByTestId(`file-companion-talk-room-${token}`).textContent).toContain("论文组"));
        expect(screen.getByTestId(`file-companion-talk-room-${token}`).textContent).not.toContain(group);
        expect(screen.getByTestId("file-companion-talk-send").textContent).toBe("发送到论文组");
    });

    it("scrolls the document passage and not the quote chip", () => {
        const scroller = document.createElement("div");
        let top = 0;
        Object.defineProperty(scroller, "scrollHeight", { value: 800 });
        Object.defineProperty(scroller, "clientHeight", { value: 100 });
        Object.defineProperty(scroller, "scrollTop", { configurable: true, get: () => top, set: (value: number) => { top = value; } });
        scroller.getBoundingClientRect = () => ({ top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON() { return {}; } });
        const talk = document.createElement("div");
        talk.className = "file-companion-talk";
        talk.textContent = "引用这句话";
        Object.defineProperty(talk, "scrollHeight", { value: 0 });
        Object.defineProperty(talk, "clientHeight", { value: 0 });
        talk.getBoundingClientRect = () => ({ top: 10, left: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 10, toJSON() { return {}; } });
        const page = document.createElement("p");
        page.textContent = "正文里的引用这句话在这里";
        Object.defineProperty(page, "scrollHeight", { value: 0 });
        Object.defineProperty(page, "clientHeight", { value: 0 });
        page.getBoundingClientRect = () => ({ top: 400, left: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 400, toJSON() { return {}; } });
        scroller.append(talk, page);
        document.body.append(scroller);
        expect(revealTalkQuote(scroller, "引用这句话")).toBe(true);
        expect(top).toBe(376);
        scroller.remove();
        const editor = document.createElement("textarea");
        editor.value = "前面\n引用这句话\n后面";
        document.body.append(editor);
        expect(revealTalkQuote(editor, "引用这句话")).toBe(true);
        expect(editor.selectionStart).toBe(editor.value.indexOf("引用这句话"));
        editor.remove();
    });

    it("opens the PDF page and then scrolls to the quote once its text is drawn", () => {
        const frames: Array<(time: number) => void> = [];
        vi.stubGlobal("requestAnimationFrame", (cb: (time: number) => void) => {
            frames.push(cb);
            return frames.length;
        });
        const box = (y: number) => ({ top: y, left: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y, toJSON() { return {}; } });
        const scroller = document.createElement("div");
        let top = 0;
        Object.defineProperty(scroller, "scrollHeight", { value: 2000 });
        Object.defineProperty(scroller, "clientHeight", { value: 100 });
        Object.defineProperty(scroller, "scrollTop", { configurable: true, get: () => top, set: (value: number) => { top = value; } });
        scroller.getBoundingClientRect = () => box(0);
        const shell = document.createElement("div");
        shell.setAttribute("data-pdf-page", "3");
        Object.defineProperty(shell, "scrollHeight", { value: 0 });
        Object.defineProperty(shell, "clientHeight", { value: 0 });
        shell.getBoundingClientRect = () => box(200);
        scroller.append(shell);
        document.body.append(scroller);
        try {
            expect(revealTalkQuote(scroller, "引用这句话", 3)).toBe(true);
            expect(top).toBe(176);
            const passage = document.createElement("span");
            passage.textContent = "引用这句话";
            Object.defineProperty(passage, "scrollHeight", { value: 0 });
            Object.defineProperty(passage, "clientHeight", { value: 0 });
            passage.getBoundingClientRect = () => box(500);
            shell.append(passage);
            frames.shift()?.(0);
            expect(top).toBe(500 + 176 - 24);
        } finally {
            vi.unstubAllGlobals();
            scroller.remove();
        }
    });

    it("does not let a late page scroll steal a newer quote", () => {
        const frames: Array<(time: number) => void> = [];
        vi.stubGlobal("requestAnimationFrame", (cb: (time: number) => void) => {
            frames.push(cb);
            return frames.length;
        });
        const box = (y: number) => ({ top: y, left: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y, toJSON() { return {}; } });
        const scroller = document.createElement("div");
        let top = 0;
        Object.defineProperty(scroller, "scrollHeight", { value: 2000 });
        Object.defineProperty(scroller, "clientHeight", { value: 100 });
        Object.defineProperty(scroller, "scrollTop", { configurable: true, get: () => top, set: (value: number) => { top = value; } });
        scroller.getBoundingClientRect = () => box(0);
        const shell = document.createElement("div");
        shell.setAttribute("data-pdf-page", "3");
        Object.defineProperty(shell, "scrollHeight", { value: 0 });
        Object.defineProperty(shell, "clientHeight", { value: 0 });
        shell.getBoundingClientRect = () => box(200);
        const other = document.createElement("p");
        other.textContent = "第二句";
        Object.defineProperty(other, "scrollHeight", { value: 0 });
        Object.defineProperty(other, "clientHeight", { value: 0 });
        other.getBoundingClientRect = () => box(80);
        scroller.append(shell, other);
        document.body.append(scroller);
        try {
            expect(revealTalkQuote(scroller, "第一句", 3)).toBe(true);
            const waiting = frames.shift();
            expect(revealTalkQuote(scroller, "第二句")).toBe(true);
            const stayed = top;
            const late = document.createElement("span");
            late.textContent = "第一句";
            Object.defineProperty(late, "scrollHeight", { value: 0 });
            Object.defineProperty(late, "clientHeight", { value: 0 });
            late.getBoundingClientRect = () => box(900);
            shell.append(late);
            waiting?.(0);
            expect(top).toBe(stayed);
        } finally {
            vi.unstubAllGlobals();
            scroller.remove();
        }
    });

    it("dots a room that gained a line after the reader left it", async () => {
        const mine = "cd_0123456789abcdef0123456789abcdef";
        const other = "cd_fedcba9876543210fedcba9876543210";
        let resolveFetch: (value: any) => void = () => undefined;
        const parts = [{ token: mine, mine: true }, { token: other, mine: false }];
        const view = render(<FileCompanionTalkPane path="C:/a.pdf" token={mine} parts={parts} />);
        await screen.findByText("你好");
        fetchTalk.mockImplementationOnce(() => new Promise((resolve) => { resolveFetch = resolve; }));
        noteTalkBroadcast([{ token: mine, revision: 2 }]);
        await waitFor(() => expect(fetchTalk).toHaveBeenCalledTimes(2));
        view.rerender(<FileCompanionTalkPane path="C:/a.pdf" token={other} parts={parts} />);
        await act(async () => {
            resolveFetch({
                talk_revision: 2,
                oldest_seq: 1,
                reset: false,
                messages: [
                    { id: "ct_0123456789abcdef", seq: 1, author: "甲", text: "你好", at: "" },
                    { id: "ct_bbbbbbbbbbbbbbbb", seq: 2, author: "乙", text: "晚到", at: "" },
                ],
            });
        });
        expect(talkUnread(mine)).toBe(true);
        expect(talkTail(mine)?.messages.some((line) => line.text === "晚到")).toBe(true);
    });

    it("does not clear an unread dot when a send finishes after the room is closed", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        noteTalkRevision(token, 1);
        noteTalkBroadcast([{ token, revision: 2 }]);
        expect(talkUnread(token)).toBe(true);
        postTalk.mockResolvedValueOnce({
            talk_revision: 2,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_aaaaaaaaaaaaaaaa", seq: 2, author: "甲", text: "我写的", at: "" }],
        });
        await sendTalkLine(token, "我写的", undefined, "ct_aaaaaaaaaaaaaaaa");
        expect(talkUnread(token)).toBe(true);
    });

    it("hides the new-line chip once the reader reaches the bottom", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        await screen.findByText("你好");
        const tail = talkTail(token);
        if (!tail) throw new Error("missing tail");
        tail.pending = 2;
        tail.pinned = false;
        setTalkMode("C:/a.pdf", "talk");
        expect(await screen.findByText("2 条新交流")).toBeTruthy();
        rememberTalkScroll(token, tail.scroll, true);
        await waitFor(() => expect(screen.queryByText("2 条新交流")).toBeNull());
    });

    it("does not restore a tail after the tab closes", async () => {
        let resolveFetch: (value: any) => void = () => undefined;
        fetchTalk.mockImplementationOnce(() => new Promise((resolve) => {
            resolveFetch = resolve;
        }));
        const token = "cd_0123456789abcdef0123456789abcdef";
        render(<FileCompanionTalkPane path="C:/a.pdf" token={token} parts={[{ token, mine: true }]} />);
        await waitFor(() => expect(fetchTalk).toHaveBeenCalled());
        dropTalkForTokens([token]);
        await act(async () => {
            resolveFetch({
                talk_revision: 1,
                oldest_seq: 1,
                reset: false,
                messages: [{ id: "ct_bbbbbbbbbbbbbbbb", seq: 1, author: "甲", text: "晚到", at: "" }],
            });
        });
        expect(talkTail(token)).toBeUndefined();
        expect(screen.queryByText("晚到")).toBeNull();
    });

    it("forgets path-scoped talk state when the file tab closes", () => {
        const path = "C:/closed.pdf";
        const token = "cd_0123456789abcdef0123456789abcdef";
        setTalkMode(path, "talk");
        selectedTalkRoom(path, [{ token, mine: true }]);
        forgetTalkPath(path);
        expect(talkMode(path)).toBe("discussion");
        expect(selectedTalkRoom(path, [{ token, mine: true }])).toBe(token);
    });

    it("keeps a line typed while the previous send is still in flight", async () => {
        let resolvePost: (value: any) => void = () => undefined;
        postTalk.mockImplementationOnce(() => new Promise((resolve) => {
            resolvePost = resolve;
        }));
        const parts = [{ token: "cd_0123456789abcdef0123456789abcdef", mine: true }];
        render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        const input = screen.getByTestId("file-companion-talk-input");
        fireEvent.change(input, { target: { value: "第一句" } });
        fireEvent.click(screen.getByTestId("file-companion-talk-send"));
        fireEvent.change(input, { target: { value: "第二句" } });
        resolvePost({
            talk_revision: 2,
            oldest_seq: 1,
            reset: false,
            messages: [{ id: "ct_aaaaaaaaaaaaaaaa", seq: 2, author: "甲", text: "第一句", at: "" }],
        });
        expect(await screen.findByText("第一句")).toBeTruthy();
        expect((screen.getByTestId("file-companion-talk-input") as HTMLTextAreaElement).value).toBe("第二句");
    });

    it("does not send while an IME composition is still open", () => {
        const parts = [{ token: "cd_0123456789abcdef0123456789abcdef", mine: true }];
        render(<FileCompanionTalkPane path="C:/a.pdf" token={parts[0].token} parts={parts} />);
        fireEvent.change(screen.getByTestId("file-companion-talk-input"), { target: { value: "组字" } });
        fireEvent.keyDown(screen.getByTestId("file-companion-talk-input"), { key: "Enter", isComposing: true });
        expect(postTalk).not.toHaveBeenCalled();
    });
});

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NotificationDetail } from "../NotificationDetail";
import type { AdminNotification } from "../useNotifications";
import { BOT_COLLAB_CHAT_OPEN_EVENT, BOT_COLLAB_MESSAGE_SOURCE, BOT_COLLAB_RESULT_SOURCE } from "../../bots/collab/botCollabChat";

vi.mock("../../../../wailsjs/runtime", () => ({
    BrowserOpenURL: vi.fn(),
    EventsOn: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
}));

const invite: AdminNotification = {
    id: "bot-collab:inv-1",
    botCollabInviteId: "inv-1",
    title: "协作邀请",
    content: "alice@example.com 邀请你成为友好用户。",
    category: "custom",
    priority: "important",
    is_read: false,
    created_at: "2026-12-23T00:00:00Z",
};

function installBindings(overrides: Record<string, unknown> = {}) {
    const app = {
        ListBotCollabInvites: vi.fn(async () => []),
        ListBotCollabBots: vi.fn(async () => [
            { id: "bot-1", name: "我的助手" },
            { id: "bot-2", name: "写作机" },
        ]),
        RespondBotCollabInvite: vi.fn(async () => undefined),
        ...overrides,
    };
    (window as unknown as { go?: unknown }).go = { main: { App: app } };
    return app;
}

describe("NotificationDetail bot collaboration invite", () => {
    beforeEach(() => {
        installBindings();
    });
    afterEach(() => {
        delete (window as unknown as { go?: unknown }).go;
    });

    it("accepts with the selected MBots", async () => {
        const app = installBindings();
        render(<NotificationDetail notification={invite} onBack={vi.fn()} lang="zh" />);
        expect(screen.getByTestId("notification-bot-collab-actions")).toBeTruthy();
        fireEvent.click(screen.getByTestId("notification-bot-collab-accept"));
        await screen.findByTestId("notification-bot-collab-picker");
        expect(screen.getByText("我的助手")).toBeTruthy();
        const boxes = screen.getAllByRole("checkbox") as HTMLInputElement[];
        fireEvent.click(boxes[0]);
        fireEvent.click(screen.getByTestId("notification-bot-collab-confirm"));
        await waitFor(() => expect(app.RespondBotCollabInvite).toHaveBeenCalledWith("inv-1", "accept", ["bot-1"]));
        await waitFor(() => expect(screen.getByTestId("notification-bot-collab-decided").textContent).toContain("已接受协作"));
    });

    it("rejects without opening the bot picker", async () => {
        const app = installBindings();
        render(<NotificationDetail notification={invite} onBack={vi.fn()} lang="zh" />);
        fireEvent.click(screen.getByTestId("notification-bot-collab-reject"));
        await waitFor(() => expect(app.RespondBotCollabInvite).toHaveBeenCalledWith("inv-1", "reject", []));
        expect(screen.queryByTestId("notification-bot-collab-picker")).toBeNull();
        expect(app.ListBotCollabBots).not.toHaveBeenCalled();
    });

    it("opens the collaboration chat from a collaboration message notice", () => {
        const opened: Event[] = [];
        const listener = (event: Event) => opened.push(event);
        window.addEventListener(BOT_COLLAB_CHAT_OPEN_EVENT, listener);
        try {
            const notice: AdminNotification = {
                id: "notice-1",
                title: "协作消息",
                content: "alice@example.com 在协作中发来消息：你好",
                category: "custom",
                priority: "normal",
                is_read: false,
                created_at: "2026-12-23T00:00:00Z",
                source: BOT_COLLAB_MESSAGE_SOURCE,
                source_id: "note-1:bob",
            };
            render(<NotificationDetail notification={notice} onBack={vi.fn()} lang="zh" />);
            fireEvent.click(screen.getByTestId("notification-bot-collab-open-chat"));
            expect(opened.length).toBe(1);
        } finally {
            window.removeEventListener(BOT_COLLAB_CHAT_OPEN_EVENT, listener);
        }
    });

    it("offers opening the chat for an accepted result only", () => {
        const base: AdminNotification = {
            id: "notice-2",
            title: "协作邀请已接受",
            content: "bob@example.com 已接受你的协作邀请，并开放了 bot_b 参与协作。",
            category: "custom",
            priority: "normal",
            is_read: false,
            created_at: "2026-12-23T00:00:00Z",
            source: BOT_COLLAB_RESULT_SOURCE,
            source_id: "inv-1:alice:accepted",
        };
        const { rerender } = render(<NotificationDetail notification={base} onBack={vi.fn()} lang="zh" />);
        expect(screen.getByTestId("notification-bot-collab-open-chat")).toBeTruthy();
        rerender(<NotificationDetail
            notification={{ ...base, title: "协作邀请已拒绝", content: "bob@example.com 已拒绝你的协作邀请。" }}
            onBack={vi.fn()}
            lang="zh"
        />);
        expect(screen.queryByTestId("notification-bot-collab-open-chat")).toBeNull();
    });

    it("tells the person when they have no MBot to share", async () => {
        const app = installBindings({ ListBotCollabBots: vi.fn(async () => []) });
        render(<NotificationDetail notification={invite} onBack={vi.fn()} lang="zh" />);
        fireEvent.click(screen.getByTestId("notification-bot-collab-accept"));
        await waitFor(() => expect(screen.getByTestId("notification-bot-collab-error").textContent).toContain("你还没有 MBot"));
        expect(screen.queryByTestId("notification-bot-collab-picker")).toBeNull();
        expect(app.RespondBotCollabInvite).not.toHaveBeenCalled();
    });

    it("requires send permission and allows toggling delegate with select-all", async () => {
        const RespondBotCollabInviteWithPermissions = vi.fn(async () => undefined);
        installBindings({ RespondBotCollabInviteWithPermissions });
        render(<NotificationDetail notification={invite} onBack={vi.fn()} lang="zh" />);
        fireEvent.click(screen.getByTestId("notification-bot-collab-accept"));
        await screen.findByTestId("notification-bot-collab-perms");

        const sendBox = screen.getByTestId("notification-bot-collab-perm-send") as HTMLInputElement;
        const delegateBox = screen.getByTestId("notification-bot-collab-perm-delegate") as HTMLInputElement;
        const allBox = screen.getByTestId("notification-bot-collab-perm-all") as HTMLInputElement;

        // Default: both send (locked) and delegate checked, select-all checked.
        expect(sendBox.checked).toBe(true);
        expect(sendBox.disabled).toBe(true);
        expect(delegateBox.checked).toBe(true);
        expect(allBox.checked).toBe(true);

        // Pick a bot, uncheck delegate, confirm -> ["send"].
        const boxes = screen.getAllByRole("checkbox") as HTMLInputElement[];
        fireEvent.click(boxes[0]);
        fireEvent.click(delegateBox);
        expect(delegateBox.checked).toBe(false);
        expect(allBox.checked).toBe(false);
        expect(sendBox.checked).toBe(true);
        fireEvent.click(screen.getByTestId("notification-bot-collab-confirm"));
        await waitFor(() => expect(RespondBotCollabInviteWithPermissions).toHaveBeenCalledWith("inv-1", "accept", ["bot-1"], ["send"]));
    });
});

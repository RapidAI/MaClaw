import React from "react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { BotCollabDesktopPanel } from "./BotCollabDesktopPanel";
import type { BotCollabThread } from "./botCollabChat";

describe("BotCollabDesktopPanel", () => {
    const setGrant = vi.fn();
    const getView = vi.fn();
    const takeover = vi.fn();
    const disconnect = vi.fn();
    const getAudit = vi.fn();

    beforeEach(() => {
        vi.clearAllMocks();
        setGrant.mockResolvedValue(undefined);
        getView.mockResolvedValue({
            status: "ready",
            desktop_kind: "linux_isolated",
            access_level: "takeover",
            novnc_url: "https://hub.example/api/v1/desktop-handoff/tok/h264.html?view_only=1",
            can_takeover: true,
        });
        takeover.mockResolvedValue({
            ok: true,
            action: "begin",
            desktop_kind: "linux_isolated",
            novnc_url: "https://hub.example/api/v1/desktop-handoff/ctrl/vnc.html",
            active: true,
        });
        disconnect.mockResolvedValue(undefined);
        getAudit.mockResolvedValue([]);
        (window as unknown as { go?: unknown }).go = {
            main: {
                App: {
                    SetBotCollabDesktopGrant: setGrant,
                    GetBotCollabDesktopView: getView,
                    BotCollabDesktopTakeover: takeover,
                    DisconnectBotCollabDesktop: disconnect,
                    GetBotCollabDesktopAudit: getAudit,
                },
            },
        };
    });

    it("disables grant dropdown for non-isolated (shared/empty) bots on owner side", async () => {
        const sharedThread: BotCollabThread = {
            id: "collab-in:c1:b1",
            inviteId: "c1",
            botId: "b1",
            direction: "incoming",
            contact: "alice@example.com",
            title: "Bot 1",
            desktopMode: "",
            lastMessage: "",
            lastActivityAt: "",
        };
        render(<BotCollabDesktopPanel thread={sharedThread} />);
        await waitFor(() => expect(getAudit).toHaveBeenCalled());
        const select = screen.getByTestId("collab-desktop-grant-select") as HTMLSelectElement;
        expect(select.disabled).toBe(true);
    });

    it("requires host confirmation dialog before enabling takeover on host_gui bot", async () => {
        const hostThread: BotCollabThread = {
            id: "collab-in:c1:b2",
            inviteId: "c1",
            botId: "b2",
            direction: "incoming",
            contact: "alice@example.com",
            title: "Host Bot",
            desktopMode: "isolated",
            desktopKind: "host_gui",
            desktopAccessLevel: "none",
            lastMessage: "",
            lastActivityAt: "",
        };
        render(<BotCollabDesktopPanel thread={hostThread} />);
        fireEvent.change(screen.getByTestId("collab-desktop-grant-select"), { target: { value: "takeover" } });
        expect(setGrant).not.toHaveBeenCalled();
        expect(screen.getByTestId("collab-desktop-host-confirm")).toBeTruthy();

        fireEvent.click(screen.getByText("确认开启宿主机接管"));
        await waitFor(() => {
            expect(setGrant).toHaveBeenCalledWith("c1", "b2", "takeover", true);
        });
    });

    it("renders read-only view, supports takeover begin, and hands back on unmount", async () => {
        const guestThread: BotCollabThread = {
            id: "collab:c1:b1",
            inviteId: "c1",
            botId: "b1",
            direction: "outgoing",
            contact: "bob@example.com",
            title: "Bot 1",
            desktopAccessLevel: "takeover",
            lastMessage: "",
            lastActivityAt: "",
        };
        const { unmount } = render(<BotCollabDesktopPanel thread={guestThread} />);
        await waitFor(() => expect(getView).toHaveBeenCalledWith("c1", "b1"));

        fireEvent.click(screen.getByTestId("collab-desktop-begin-takeover"));
        await waitFor(() => expect(takeover).toHaveBeenCalledWith("c1", "b1", "begin"));

        unmount();
        expect(takeover).toHaveBeenCalledWith("c1", "b1", "end");
    });
});

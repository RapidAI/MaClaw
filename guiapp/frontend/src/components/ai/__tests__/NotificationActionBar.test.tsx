import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { NotificationActionBar } from "../NotificationActionBar";
import { NotificationPanel, type AdminNotification } from "../NotificationPanel";
import { NotificationUrgentToast } from "../NotificationUrgentToast";

vi.mock("../../../../wailsjs/runtime", () => ({
    BrowserOpenURL: vi.fn(),
    EventsOn: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
}));

describe("NotificationActionBar", () => {
    it("executes direct actions and handles two-step confirm_text prompts", async () => {
        const onExecute = vi.fn().mockResolvedValue(undefined);
        render(
            <NotificationActionBar
                notificationId="n-100"
                lang="zh"
                actions={[
                    { id: "approve", label: "批准", style: "primary", kind: "callback" },
                    { id: "reject", label: "拒绝", style: "danger", kind: "callback", confirm_text: "确定要拒绝该请求吗？" },
                ]}
                onExecute={onExecute}
            />,
        );

        // Clicking an action with confirm_text opens inline confirmation instead of firing immediately.
        fireEvent.click(screen.getByTestId("notification-action-n-100-reject"));
        expect(onExecute).not.toHaveBeenCalled();
        expect(screen.getByTestId("notification-action-confirm-n-100").textContent).toContain("确定要拒绝该请求吗？");

        // Cancel returns to the action row.
        fireEvent.click(screen.getByTestId("notification-action-confirm-cancel-reject"));
        expect(screen.queryByTestId("notification-action-confirm-n-100")).toBeNull();

        // Confirm invokes onExecute with the action spec.
        fireEvent.click(screen.getByTestId("notification-action-n-100-reject"));
        fireEvent.click(screen.getByTestId("notification-action-confirm-yes-reject"));
        await waitFor(() => {
            expect(onExecute).toHaveBeenCalledTimes(1);
        });
        expect(onExecute.mock.calls[0][0].id).toBe("reject");
    });

    it("renders a settled status pill when action_state is completed", () => {
        render(
            <NotificationActionBar
                notificationId="n-101"
                lang="zh"
                actions={[{ id: "approve", label: "批准", style: "primary", kind: "callback" }]}
                actionState={{ action_id: "approve", status: "completed", result_message: "已批准部署" }}
                onExecute={vi.fn()}
            />,
        );

        expect(screen.getByTestId("notification-action-settled-n-101").textContent).toContain("已批准部署");
        expect(screen.queryByTestId("notification-action-n-101-approve")).toBeNull();
    });

    it("shows error feedback when onExecute rejects", async () => {
        const onExecute = vi.fn().mockRejectedValue(new Error("权限不足"));
        render(
            <NotificationActionBar
                notificationId="n-102"
                lang="zh"
                actions={[{ id: "approve", label: "批准", style: "primary", kind: "callback" }]}
                onExecute={onExecute}
            />,
        );

        fireEvent.click(screen.getByTestId("notification-action-n-102-approve"));
        await waitFor(() => {
            expect(screen.getByTestId("notification-action-error-n-102").textContent).toContain("权限不足");
        });
    });
});

describe("NotificationPanel enhanced UX and inline actionability", () => {
    const actionableNotice: AdminNotification = {
        id: "n-act-1",
        title: "生产部署审批",
        content: "请确认是否批准发布 2.0 版本。",
        category: "custom",
        priority: "important",
        is_read: false,
        created_at: new Date().toISOString(),
        source: "deploy_approval",
        source_id: "dep-1",
        actions: [
            { id: "approve", label: "批准", style: "primary", kind: "callback" },
            { id: "reject", label: "拒绝", style: "secondary", kind: "callback" },
        ],
    };
    const readInfoNotice: AdminNotification = {
        id: "n-info-2",
        title: "版本更新说明",
        content: "新增通知交互抽象与性能优化。",
        category: "feature_update",
        priority: "normal",
        is_read: true,
        created_at: new Date().toISOString(),
    };

    it("filters by actionable and unread-only, and runs inline actions without opening detail", async () => {
        const onSelect = vi.fn();
        const onMarkRead = vi.fn();
        const onNotificationAction = vi.fn().mockResolvedValue(undefined);

        render(
            <NotificationPanel
                notifications={[actionableNotice, readInfoNotice]}
                categoryFilter={null}
                onCategoryChange={vi.fn()}
                onMarkRead={onMarkRead}
                onMarkAllRead={vi.fn()}
                onSelectNotification={onSelect}
                onNotificationAction={onNotificationAction}
                onClose={vi.fn()}
                lang="zh"
            />,
        );

        // Unread pill shows count.
        expect(screen.getByTestId("notification-unread-badge").textContent).toContain("1 未读");

        // Filter to actionable only -> hides plain info notice.
        fireEvent.click(screen.getByTestId("notification-filter-actionable"));
        expect(screen.getByTestId("notification-item-n-act-1")).toBeTruthy();
        expect(screen.queryByTestId("notification-item-n-info-2")).toBeNull();

        // Inline declarative action fires without triggering row selection.
        fireEvent.click(screen.getByTestId("notification-action-n-act-1-approve"));
        await waitFor(() => {
            expect(onNotificationAction).toHaveBeenCalledWith("n-act-1", expect.objectContaining({ id: "approve" }));
        });
        expect(onSelect).not.toHaveBeenCalled();

        // Single-row mark-read button fires without opening detail.
        fireEvent.click(screen.getByTestId("notification-item-mark-read-n-act-1"));
        expect(onMarkRead).toHaveBeenCalledWith("n-act-1");
        expect(onSelect).not.toHaveBeenCalled();

        // Toggle back to all, then toggle unread-only.
        fireEvent.click(screen.getByTestId("notification-filter-all"));
        expect(screen.getByTestId("notification-item-n-info-2")).toBeTruthy();

        fireEvent.click(screen.getByTestId("notification-unread-toggle"));
        expect(screen.getByTestId("notification-item-n-act-1")).toBeTruthy();
        expect(screen.queryByTestId("notification-item-n-info-2")).toBeNull();
    });

    it("supports ArrowDown and ArrowUp keyboard navigation across list items", () => {
        render(
            <NotificationPanel
                notifications={[actionableNotice, readInfoNotice]}
                categoryFilter={null}
                onCategoryChange={vi.fn()}
                onMarkAllRead={vi.fn()}
                onSelectNotification={vi.fn()}
                onClose={vi.fn()}
                lang="zh"
            />,
        );

        const panel = screen.getByTestId("notification-panel");
        const firstRow = screen.getByTestId("notification-item-n-act-1");
        const secondRow = screen.getByTestId("notification-item-n-info-2");
        panel.focus();
        fireEvent.keyDown(panel, { key: "ArrowDown" });
        expect(document.activeElement).toBe(firstRow);

        fireEvent.keyDown(firstRow, { key: "ArrowDown" });
        expect(document.activeElement).toBe(secondRow);

        fireEvent.keyDown(secondRow, { key: "ArrowUp" });
        expect(document.activeElement).toBe(firstRow);

        // Pressing Enter on an inner quick-action button must not trigger row selection.
        const onSelect = vi.fn();
        render(
            <NotificationPanel
                notifications={[actionableNotice]}
                categoryFilter={null}
                onCategoryChange={vi.fn()}
                onMarkAllRead={vi.fn()}
                onSelectNotification={onSelect}
                onNotificationAction={vi.fn().mockResolvedValue(undefined)}
                onClose={vi.fn()}
                lang="zh"
            />,
        );
        const quickBtns = screen.getAllByTestId("notification-action-n-act-1-approve");
        fireEvent.keyDown(quickBtns[quickBtns.length - 1], { key: "Enter" });
        expect(onSelect).not.toHaveBeenCalled();
    });

    it("renders inline quick actions directly inside NotificationUrgentToast", async () => {
        const onNotificationAction = vi.fn().mockResolvedValue(undefined);
        render(
            <NotificationUrgentToast
                notification={{ ...actionableNotice, priority: "urgent" }}
                lang="zh"
                onDismiss={vi.fn()}
                onOpen={vi.fn()}
                onNotificationAction={onNotificationAction}
            />,
        );

        fireEvent.click(screen.getByTestId("notification-action-n-act-1-approve"));
        await waitFor(() => {
            expect(onNotificationAction).toHaveBeenCalledWith("n-act-1", expect.objectContaining({ id: "approve" }));
        });
    });
});

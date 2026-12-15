import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { ChatTaskTray } from "../ChatTaskTray";
import type { ChatTaskView } from "../chatTaskModel";

const theme = {
    btnColor: "#2563eb", divider: "#eee", fieldBg: "#fff", inputBarBorder: "#ddd",
    text: "#111", textMuted: "#666", bg: "#fff",
} as any;

const running: ChatTaskView = {
    id: "ct-9", sessionKey: "desktop-user",
    title: "工作目录：C:\\a。1) 生成 PPT", status: "running",
};

describe("ChatTaskTray", () => {
    it("lists open tasks with a cleaned title and cancels via the chip button", () => {
        const onCancel = vi.fn();
        render(<ChatTaskTray tasks={[running]} canDispatch={false} lang="zh" theme={theme} onRunInBackground={() => {}} onCancel={onCancel} />);
        expect(screen.getByText("1 项还在做")).toBeTruthy();
        expect(screen.getByText("1) 生成 PPT")).toBeTruthy();
        fireEvent.click(screen.getByRole("button", { name: "取消" }));
        expect(onCancel).toHaveBeenCalledWith("ct-9");
    });

    it("shows the hint and an enabled run-in-background button with no open tasks", () => {
        render(<ChatTaskTray tasks={[]} canDispatch={true} lang="zh" theme={theme} onRunInBackground={() => {}} onCancel={vi.fn()} />);
        expect(screen.getByText("比较长的事先做着，这里可以继续聊")).toBeTruthy();
        expect((screen.getByTestId("run-in-background") as HTMLButtonElement).disabled).toBe(false);
    });

    it("disables run-in-background without input and renders nothing when idle", () => {
        const { container } = render(<ChatTaskTray tasks={[]} canDispatch={false} lang="zh" theme={theme} onRunInBackground={() => {}} onCancel={vi.fn()} />);
        expect(container.childElementCount).toBe(0);
        render(<ChatTaskTray tasks={[running]} canDispatch={false} lang="zh" theme={theme} onRunInBackground={() => {}} onCancel={vi.fn()} />);
        expect((screen.getByTestId("run-in-background") as HTMLButtonElement).disabled).toBe(true);
    });

    it("shows each running chip's last update age and flags stale tasks", () => {
        const nowSec = Math.floor(Date.now() / 1000);
        const fresh: ChatTaskView = { ...running, id: "ct-fresh", title: "新任务", updatedAtUnix: nowSec - 6 };
        const stale: ChatTaskView = { ...running, id: "ct-stale", title: "卡住的任务", updatedAtUnix: nowSec - 305 };
        render(<ChatTaskTray tasks={[fresh, stale]} canDispatch={false} lang="zh" theme={theme} onRunInBackground={() => {}} onCancel={vi.fn()} />);
        const freshChip = screen.getByTestId("chat-task-tray-ct-fresh");
        expect(freshChip.textContent).toContain("秒前更新");
        expect(freshChip.getAttribute("data-stale")).toBeNull();
        const staleChip = screen.getByTestId("chat-task-tray-ct-stale");
        expect(staleChip.getAttribute("data-stale")).toBe("true");
        expect(staleChip.textContent).toContain("已 5 分钟没有新动态");
        expect(screen.getByTestId("chat-task-tray").getAttribute("data-stale")).toBeNull();
    });

    it("stops the live pulse on the count dot when every running task is stale", () => {
        const nowSec = Math.floor(Date.now() / 1000);
        const stale: ChatTaskView = { ...running, id: "ct-stale-only", updatedAtUnix: nowSec - 305 };
        render(<ChatTaskTray tasks={[stale]} canDispatch={false} lang="zh" theme={theme} onRunInBackground={() => {}} onCancel={vi.fn()} />);
        const tray = screen.getByTestId("chat-task-tray");
        expect(tray.getAttribute("data-stale")).toBe("true");
        expect(tray.querySelector(".chat-task-dot-live")).toBeNull();
        expect(tray.textContent).toContain("已 5 分钟没有新动态");
    });
});

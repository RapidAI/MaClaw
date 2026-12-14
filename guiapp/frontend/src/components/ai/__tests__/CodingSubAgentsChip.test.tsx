// @vitest-environment jsdom
import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CodingSubAgentsChip } from "../CodingSubAgentsChip";
import { overlayTheme } from "../aiAssistantPanelTheme";

const getChildren = vi.fn();
const stopChild = vi.fn();
const eventsOn = vi.fn((_name: string, _handler: unknown) => () => {});

vi.mock("../../../../wailsjs/go/main/App", () => ({
    GetCodingSessionChildren: (projectPath: string) => getChildren(projectPath),
    StopCodingSessionChild: (projectPath: string, childTaskID: string) => stopChild(projectPath, childTaskID),
}));

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: (name: string, handler: unknown) => eventsOn(name, handler),
}));

const chrome = { border: "#d8dee8", surface: "#ffffff", accentStrong: "#2f5f98" };

function iso(msAgo: number): string {
    return new Date(Date.now() - msAgo).toISOString();
}

describe("CodingSubAgentsChip", () => {
    beforeEach(() => {
        getChildren.mockReset();
        stopChild.mockReset();
        stopChild.mockResolvedValue(undefined);
        eventsOn.mockClear();
    });
    afterEach(() => cleanup());

    it("renders nothing without children", async () => {
        getChildren.mockResolvedValue([]);
        const { container } = render(
            <CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />,
        );
        await waitFor(() => expect(getChildren).toHaveBeenCalledWith("D:/repo"));
        expect(container.querySelector("[data-testid='coding-subagents-chip']")).toBeNull();
    });

    it("renders nothing without a project path", () => {
        getChildren.mockResolvedValue([]);
        const { container } = render(
            <CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="" />,
        );
        expect(container.querySelector("[data-testid='coding-subagents-chip']")).toBeNull();
        expect(getChildren).not.toHaveBeenCalled();
    });

    it("shows the active chip, running elapsed, and stop on hover", async () => {
        getChildren.mockResolvedValue([
            {
                child_task_id: "child-1",
                work: "梳理认证流程",
                status: "running",
                started_at: iso(65_000),
                created_at: iso(70_000),
            },
            {
                child_task_id: "child-2",
                work: "审阅处理器",
                status: "completed",
                started_at: iso(120_000),
                finished_at: iso(60_000),
                summary: "审阅完成：3 处建议",
            },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        expect(chip.textContent).toContain("活跃中");
        expect(chip.textContent).toContain("1");

        expect(screen.getByTestId("coding-subagents-body").getAttribute("aria-hidden")).toBe("true");
        fireEvent.mouseEnter(chip);
        expect(screen.getByTestId("coding-subagents-body").getAttribute("aria-hidden")).toBe("false");

        const row = screen.getByTestId("coding-subagents-row-child-1");
        expect(row.textContent).toContain("梳理认证流程");
        expect(row.textContent).toContain("已运行");
        expect(row.getAttribute("data-status")).toBe("running");
        expect(row.textContent).toContain("1:0");

        const stop = screen.getByTestId("coding-subagents-stop-child-1");
        fireEvent.click(stop);
        expect(stopChild).toHaveBeenCalledWith("D:/repo", "child-1");
    });

    it("opens a child tab from the row title and the catalog tab from the labeled footer row", async () => {
        const onOpenChild = vi.fn();
        const onOpenCatalog = vi.fn();
        getChildren.mockResolvedValue([
            { child_task_id: "child-1", work: "梳理认证流程", status: "running", started_at: iso(5_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" onOpenChild={onOpenChild} onOpenCatalog={onOpenCatalog} />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);
        fireEvent.click(screen.getByTestId("coding-subagents-open-child-1"));
        expect(onOpenChild).toHaveBeenCalledWith("child-1");

        // The footer row carries the catalog name, so it opens the catalog
        // tab — the old separate chevron-only affordance is gone, and the
        // footer no longer flips the (usually invisible) expand toggle.
        const footer = screen.getByTestId("coding-subagents-catalog");
        expect(footer.getAttribute("aria-expanded")).toBeNull();
        fireEvent.click(footer);
        expect(onOpenCatalog).toHaveBeenCalledTimes(1);
    });

    it("opens the catalog from the hidden-rows overflow marker", async () => {
        const onOpenCatalog = vi.fn();
        getChildren.mockResolvedValue([
            { child_task_id: "done-1", work: "完成一", status: "completed", started_at: iso(90_000), finished_at: iso(30_000) },
            { child_task_id: "done-2", work: "完成二", status: "failed", started_at: iso(95_000), finished_at: iso(35_000) },
            { child_task_id: "done-3", work: "完成三", status: "cancelled", started_at: iso(99_000), finished_at: iso(39_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" onOpenCatalog={onOpenCatalog} />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);

        const body = screen.getByTestId("coding-subagents-body");
        expect(body.textContent).toContain("+1");
        // The overflow marker answers to a click: with the expand toggle
        // retired on this path, the catalog is where the hidden rows live.
        fireEvent.click(screen.getByTestId("coding-subagents-more"));
        expect(onOpenCatalog).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId("coding-subagents-catalog").getAttribute("aria-expanded")).toBeNull();
    });

    it("keeps the overflow marker inert without the open prop", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "done-1", work: "完成一", status: "completed", started_at: iso(90_000), finished_at: iso(30_000) },
            { child_task_id: "done-2", work: "完成二", status: "failed", started_at: iso(95_000), finished_at: iso(35_000) },
            { child_task_id: "done-3", work: "完成三", status: "cancelled", started_at: iso(99_000), finished_at: iso(39_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);

        // Fallback: no preview target, no catalog — the marker stays a plain
        // row and the footer keeps the expand toggle.
        expect(screen.queryByTestId("coding-subagents-more")).toBeNull();
        expect(screen.getByTestId("coding-subagents-body").textContent).toContain("+1");
    });

    it("keeps rows non-clickable and the footer as expand toggle without the open props", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "child-1", work: "梳理认证流程", status: "running", started_at: iso(5_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />);
        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);
        expect(screen.queryByTestId("coding-subagents-open-child-1")).toBeNull();
        // Without a preview target the footer falls back to the expand
        // toggle for the in-popover history.
        const footer = screen.getByTestId("coding-subagents-catalog");
        expect(footer.getAttribute("aria-expanded")).toBe("false");
        fireEvent.click(footer);
        expect(footer.getAttribute("aria-expanded")).toBe("true");
    });

    it("collapses finished history behind the catalog row", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "run-1", work: "运行一", status: "running", started_at: iso(5_000) },
            { child_task_id: "done-1", work: "完成一", status: "completed", started_at: iso(90_000), finished_at: iso(30_000) },
            { child_task_id: "done-2", work: "完成二", status: "failed", started_at: iso(95_000), finished_at: iso(35_000) },
            { child_task_id: "done-3", work: "完成三", status: "cancelled", started_at: iso(99_000), finished_at: iso(39_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);

        const body = screen.getByTestId("coding-subagents-body");
        expect(body.textContent).toContain("完成一");
        expect(body.textContent).toContain("完成二");
        expect(body.textContent).not.toContain("完成三");
        expect(body.textContent).toContain("+1");

        fireEvent.click(screen.getByTestId("coding-subagents-catalog"));
        expect(body.textContent).toContain("完成三");

        fireEvent.click(screen.getByTestId("coding-subagents-catalog"));
        expect(body.textContent).not.toContain("完成三");
    });

    it("expands a row into counts, steps, and clickable file chips", async () => {
        const onOpenFile = vi.fn();
        getChildren.mockResolvedValue([
            {
                child_task_id: "child-1",
                work: "Explore locator data flow",
                status: "running",
                started_at: iso(65_000),
                steps: [
                    { kind: "search", label: 'ripgrep "locator"', ok: true, seq: 1 },
                    { kind: "command", label: "go test ./...", ok: false, seq: 2 },
                ],
                files_read: ["guiapp/ai/ChatSessionLocator.tsx", "guiapp/ai/useAIAssistant.ts"],
                search_count: 2,
                command_count: 1,
                read_count: 2,
            },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" onOpenFile={onOpenFile} />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);

        // No detail region before the row is expanded.
        expect(screen.queryByTestId("coding-subagents-detail-child-1")).toBeNull();
        fireEvent.click(screen.getByTestId("coding-subagents-expand-child-1"));

        const detail = screen.getByTestId("coding-subagents-detail-child-1");
        expect(detail.textContent).toContain("已搜索 2");
        expect(detail.textContent).toContain("已读取 2 个文件");
        expect(detail.textContent).toContain("已运行 1 条命令");
        expect(detail.textContent).toContain('ripgrep "locator"');
        expect(detail.textContent).toContain("go test ./...");
        expect(screen.getAllByTestId("coding-subagents-step")).toHaveLength(2);

        const chips = screen.getAllByTestId("coding-subagents-file");
        expect(chips).toHaveLength(2);
        fireEvent.click(chips[0]);
        expect(onOpenFile).toHaveBeenCalledWith("guiapp/ai/ChatSessionLocator.tsx");

        fireEvent.click(screen.getByTestId("coding-subagents-expand-child-1"));
        expect(screen.queryByTestId("coding-subagents-detail-child-1")).toBeNull();
    });

    it("renders no expand button for rows without trail detail", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "child-1", work: "审阅处理器", status: "running", started_at: iso(65_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />);

        const chip = await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(chip);

        expect(screen.queryByTestId("coding-subagents-expand-child-1")).toBeNull();
    });

    it("does not tick the render clock while every row is terminal", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "done-1", work: "完成一", status: "completed", started_at: iso(90_000), finished_at: iso(30_000) },
        ]);
        render(<CodingSubAgentsChip lang="zh" theme={overlayTheme} chrome={chrome} projectPath="D:/repo" />);

        await screen.findByTestId("coding-subagents-chip");
        fireEvent.mouseEnter(screen.getByTestId("coding-subagents-chip"));
        await waitFor(() => expect(getChildren).toHaveBeenCalledTimes(1));
        // One refresh with no active rows: the tick stays at its initial 0
        // because nothing displays an elapsed timer for terminal rows.
        expect(screen.getByTestId("coding-subagents-body").querySelector("[data-subagents-tick]")?.getAttribute("data-subagents-tick")).toBe("0");
    });

    it("keeps the standalone popover wide and centered over the chip", () => {
        // The standalone wrapper is a flex item whose auto cross-axis margins
        // cancel the stretch, so it shrink-wraps to the chip (~110px). It is
        // the popover's positioned containing block, so the shared
        // `width: min(360px, 100%)` collapsed to that sliver (wrapped title,
        // clipped rows, horizontal scrollbar). The scoped override anchors to
        // the chip's center with a viewport-capped width; the checklist mount
        // keeps the shared rule against its wide .capc-checklist host.
        const partial = readFileSync(resolve(process.cwd(), "src/styles/partials/90-im-channels-markdown.css"), "utf8");
        const override = partial.indexOf(".capc-subs-standalone .capc-subs-popover");
        expect(override).toBeGreaterThan(-1);
        const overrideBlock = partial.slice(override, partial.indexOf("}", override));
        expect(overrideBlock).toContain("left: 50%");
        expect(overrideBlock).toContain("transform: translateX(-50%)");
        expect(overrideBlock).toContain("width: min(360px, calc(100vw - 24px))");
        // The checklist mount still gets its width from the wide host.
        const shared = partial.indexOf(".capc-subs-popover {");
        expect(shared).toBeGreaterThan(-1);
        expect(partial.slice(shared, partial.indexOf("}", shared))).toContain("width: min(360px, 100%)");
        // overflow-y auto computes overflow-x to auto, and the rotated chevron
        // glyph leaks its rotated bounding box past the 8px expand button —
        // that phantom range painted a permanent horizontal scrollbar.
        const rows = partial.indexOf(".capc-sub-rows {");
        expect(rows).toBeGreaterThan(-1);
        expect(partial.slice(rows, partial.indexOf("}", rows))).toContain("overflow-x: hidden");
        // Both assembled and partial stay in step.
        const assembledCss = readFileSync(resolve(process.cwd(), "src/App.css"), "utf8");
        expect(assembledCss).toContain(".capc-subs-standalone .capc-subs-popover");
        expect(assembledCss).toContain("overflow-y: auto; overflow-x: hidden;");
    });
});

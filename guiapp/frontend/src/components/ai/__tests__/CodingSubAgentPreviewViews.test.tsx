// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SubagentCatalogView, SubagentOutputView } from "../CodingSubAgentPreviewViews";
import { SubagentPreviewNavBridge, subagentTabPath } from "../SubagentPreviewNavBridge";
import { openSubagentPreviewTab } from "../subagentPreviewNav";
import type { CodePreviewTheme } from "../FileTabBar";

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

const theme: CodePreviewTheme = {
    bg: "#ffffff", text: "#1d2b3a", textMuted: "#5b6b80", border: "#d8dee8",
    lineNumBg: "#f2f5f9", lineNumText: "#8a94a6", tabBg: "#f2f5f9", tabActiveBg: "#ffffff",
    tabActiveText: "#1d2b3a", tabHoverBg: "#eef2f7", diffAddBg: "#e6f4ec", diffAddText: "#2f7a58",
    diffDeleteBg: "#fdeaea", diffDeleteText: "#c43838",
} as CodePreviewTheme;

function iso(msAgo: number): string {
    return new Date(Date.now() - msAgo).toISOString();
}

describe("SubagentCatalogView", () => {
    beforeEach(() => {
        getChildren.mockReset();
        eventsOn.mockClear();
    });
    afterEach(() => cleanup());

    it("lists rows with ended/running counts and opens a child on click", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "run-1", work: "梳理认证流程", status: "running", started_at: iso(5_000) },
            { child_task_id: "done-1", work: "审阅处理器", status: "completed", started_at: iso(90_000), finished_at: iso(60_000), summary: "审阅完成：3 处建议\n第二条" },
        ]);
        render(<SubagentCatalogView lang="zh" theme={theme} projectPath="D:/repo" />);

        const view = await screen.findByTestId("subagent-catalog-view");
        await waitFor(() => expect(view.textContent).toContain("已结束 1"));
        expect(view.textContent).toContain("运行中 1");
        const row = screen.getByTestId("subagent-catalog-row-done-1");
        expect(row.textContent).toContain("审阅处理器");
        expect(row.textContent).toContain("审阅完成：3 处建议");
        expect(row.textContent).not.toContain("第二条");
        expect(row.getAttribute("data-status")).toBe("completed");

        const opened: Array<{ projectPath: string; childTaskID?: string; title?: string }> = [];
        window.addEventListener("maclaw:open-subagent-preview", (event) => {
            opened.push((event as CustomEvent<{ projectPath: string; childTaskID?: string; title?: string }>).detail);
        });
        fireEvent.click(row);
        await waitFor(() => expect(opened).toEqual([{ projectPath: "D:/repo", childTaskID: "done-1", title: "审阅处理器" }]));
    });

    it("renders nothing without a project path", () => {
        getChildren.mockResolvedValue([]);
        const { container } = render(<SubagentCatalogView lang="zh" theme={theme} projectPath="" />);
        expect(container.querySelector("[data-testid='subagent-catalog-view']")).toBeNull();
        expect(getChildren).not.toHaveBeenCalled();
    });

    // The ledger summary is a fact-line list whose first line is the English
    // status fact ("read-only child status=failed") — that line as the row
    // description read as debug output. A dead child shows its error= reason;
    // an all-schema summary shows no description at all.
    it("shows the failure reason as the row description, not the ledger status line", async () => {
        getChildren.mockResolvedValue([
            {
                child_task_id: "dead-1",
                work: "探索 rune-justify",
                status: "failed",
                started_at: iso(5 * 60_000),
                finished_at: iso(60_000),
                summary: "read-only child status=failed\niterations=40 tool_calls=82\nerror=max iterations reached",
            },
            {
                child_task_id: "note-1",
                work: "远端审阅",
                status: "failed",
                started_at: iso(9 * 60_000),
                finished_at: iso(8 * 60_000),
                summary: "service read-only child failed",
            },
        ]);
        render(<SubagentCatalogView lang="zh" theme={theme} projectPath="D:/repo" />);

        const dead = await screen.findByTestId("subagent-catalog-row-dead-1");
        expect(dead.textContent).toContain("max iterations reached");
        expect(dead.textContent).not.toContain("read-only child status=failed");
        // A summary with no error= line falls back to its first non-schema
        // line — the service's own prose.
        const note = screen.getByTestId("subagent-catalog-row-note-1");
        expect(note.textContent).toContain("service read-only child failed");
    });
});

describe("SubagentOutputView", () => {
    beforeEach(() => {
        getChildren.mockReset();
        eventsOn.mockClear();
    });
    afterEach(() => cleanup());

    it("renders status, summary, steps and files for a listed child", async () => {
        getChildren.mockResolvedValue([
            {
                child_task_id: "child-1",
                work: "梳理认证流程",
                status: "completed",
                started_at: iso(120_000),
                finished_at: iso(60_000),
                summary: "**结论**：3 处建议",
                steps: [{ kind: "search", label: "auth handler", ok: true, seq: 1 }],
                files_modified: ["src/a.ts"],
                files_read: ["src/b.ts"],
                search_count: 4,
                command_count: 2,
            },
        ]);
        render(<SubagentOutputView lang="zh" theme={theme} projectPath="D:/repo" childTaskID="child-1" />);

        const view = await screen.findByTestId("subagent-output-view");
        expect(screen.getByTestId("subagent-output-title").textContent).toBe("梳理认证流程");
        expect(view.textContent).toContain("完成");
        expect(view.textContent).toContain("工作过程");
        expect(view.textContent).toContain("已搜索 4 次");
        expect(view.textContent).toContain("已运行 2 次");
        await waitFor(() => expect(view.textContent).toContain("结论"));
        expect(screen.getByTestId("subagent-output-steps").textContent).toContain("auth handler");
        expect(screen.getByTestId("subagent-output-files").textContent).toContain("src/a.ts");

        const backOpened: Array<{ projectPath: string; childTaskID?: string }> = [];
        const onBack = (event: Event) => {
            backOpened.push((event as CustomEvent<{ projectPath: string; childTaskID?: string }>).detail);
        };
        window.addEventListener("maclaw:open-subagent-preview", onBack);
        fireEvent.click(screen.getByTestId("subagent-output-back"));
        window.removeEventListener("maclaw:open-subagent-preview", onBack);
        expect(backOpened).toEqual([{ projectPath: "D:/repo" }]);
    });

    it("degrades to the restart hint when the child left the trail", async () => {
        getChildren.mockResolvedValue([
            { child_task_id: "child-2", work: "另一个", status: "completed", started_at: iso(90_000), finished_at: iso(60_000) },
        ]);
        render(<SubagentOutputView lang="zh" theme={theme} projectPath="D:/repo" childTaskID="child-1" />);

        const view = await screen.findByTestId("subagent-output-view");
        await waitFor(() => expect(view.textContent).toContain("持久结果"));
    });

    // Same contract as the chip rows: a failed child must not claim 完成.
    it("shows 失败 · elapsed for a failed child's head, not 完成", async () => {
        getChildren.mockResolvedValue([
            {
                child_task_id: "child-f",
                work: "探索 rune-justify",
                status: "failed",
                started_at: iso(5 * 60_000),
                finished_at: iso(60_000),
                summary: "read-only child status=failed\nerror=max iterations reached",
            },
        ]);
        render(<SubagentOutputView lang="zh" theme={theme} projectPath="D:/repo" childTaskID="child-f" />);

        const view = await screen.findByTestId("subagent-output-view");
        await waitFor(() => expect(view.textContent).toContain("失败 · 4:00"));
        expect(view.textContent).not.toContain("完成 4:00");
        expect(screen.getByTestId("subagent-output-error").textContent).toBe("max iterations reached");
    });
});

describe("SubagentPreviewNavBridge", () => {
    beforeEach(() => {
        getChildren.mockReset();
        eventsOn.mockClear();
    });
    afterEach(() => cleanup());

    it("adopts a virtual catalog document for a catalog intent and a child doc for a row intent", () => {
        const adopted: Array<Record<string, unknown>> = [];
        const focused: string[] = [];
        render(
            <SubagentPreviewNavBridge
                enabled
                projectPath="D:/repo"
                adoptPreviewFile={(file) => { adopted.push(file as unknown as Record<string, unknown>); }}
                focusFile={(filePath) => { focused.push(filePath); }}
                previewAllowed
            />,
        );

        openSubagentPreviewTab({ projectPath: "D:/repo" });
        openSubagentPreviewTab({ projectPath: "D:/repo", childTaskID: "child-9" });

        expect(adopted).toHaveLength(2);
        expect(adopted[0]).toMatchObject({
            filePath: "coding-subagents/catalog.md",
            subagentCatalog: true,
            projectPath: "D:/repo",
            opType: "read",
        });
        expect(adopted[1]).toMatchObject({
            filePath: "coding-subagents/child-child-9.md",
            subagentOutput: "child-9",
        });
        expect(focused).toEqual(["coding-subagents/catalog.md", "coding-subagents/child-child-9.md"]);
        expect(subagentTabPath("x")).toBe("coding-subagents/child-x.md");
        expect(subagentTabPath("")).toBe("coding-subagents/catalog.md");
    });

    it("ignores intents while disabled", () => {
        const adopted: unknown[] = [];
        render(
            <SubagentPreviewNavBridge
                enabled={false}
                projectPath="D:/repo"
                adoptPreviewFile={(file) => { adopted.push(file); }}
                focusFile={() => {}}
                previewAllowed
            />,
        );
        openSubagentPreviewTab({ projectPath: "D:/repo" });
        expect(adopted).toHaveLength(0);
    });
});

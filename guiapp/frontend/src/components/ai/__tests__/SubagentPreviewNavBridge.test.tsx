// @vitest-environment jsdom
import { cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SubagentPreviewNavBridge, subagentTabPath } from "../SubagentPreviewNavBridge";
import { openSubagentPreviewTab } from "../subagentPreviewNav";

describe("SubagentPreviewNavBridge", () => {
    afterEach(() => cleanup());

    it("opens the catalog virtual document from a bare nav intent", async () => {
        const adopt = vi.fn();
        const focus = vi.fn();
        render(<SubagentPreviewNavBridge enabled projectPath="D:/repo" adoptPreviewFile={adopt} focusFile={focus} previewAllowed={true} />);

        openSubagentPreviewTab({ projectPath: "D:/repo" });
        await waitFor(() => expect(adopt).toHaveBeenCalledTimes(1));
        const file = adopt.mock.calls[0][0];
        expect(file.filePath).toBe("coding-subagents/catalog.md");
        expect(file.subagentCatalog).toBe(true);
        expect(file.subagentOutput).toBeUndefined();
        expect(file.projectPath).toBe("D:/repo");
        expect(focus).toHaveBeenCalledWith("coding-subagents/catalog.md");
    });

    it("opens one child's output tab from a child nav intent", async () => {
        const adopt = vi.fn();
        const focus = vi.fn();
        render(<SubagentPreviewNavBridge enabled projectPath="D:/repo" adoptPreviewFile={adopt} focusFile={focus} previewAllowed={true} />);

        openSubagentPreviewTab({ projectPath: "D:/repo", childTaskID: "child-9", title: "梳理认证流程" });
        await waitFor(() => expect(adopt).toHaveBeenCalledTimes(1));
        const file = adopt.mock.calls[0][0];
        expect(file.filePath).toBe("coding-subagents/child-child-9.md");
        expect(file.fileName).toBe("梳理认证流程");
        expect(file.subagentOutput).toBe("child-9");
        expect(file.subagentCatalog).toBeUndefined();
        expect(focus).toHaveBeenCalledWith("coding-subagents/child-child-9.md");
    });

    it("falls back to the intent's project path when the tab has none", async () => {
        const adopt = vi.fn();
        render(<SubagentPreviewNavBridge enabled projectPath="" adoptPreviewFile={adopt} focusFile={vi.fn()} previewAllowed={true} />);

        openSubagentPreviewTab({ projectPath: "E:/other/repo" });
        await waitFor(() => expect(adopt).toHaveBeenCalledTimes(1));
        expect(adopt.mock.calls[0][0].projectPath).toBe("E:/other/repo");
    });

    it("stays silent when disabled or the preview is not allowed", () => {
        const adopt = vi.fn();
        const focus = vi.fn();
        const { rerender } = render(<SubagentPreviewNavBridge enabled={false} projectPath="D:/repo" adoptPreviewFile={adopt} focusFile={focus} previewAllowed={true} />);
        openSubagentPreviewTab({ projectPath: "D:/repo" });
        rerender(<SubagentPreviewNavBridge enabled projectPath="D:/repo" adoptPreviewFile={adopt} focusFile={focus} previewAllowed={false} />);
        openSubagentPreviewTab({ projectPath: "D:/repo" });
        expect(adopt).not.toHaveBeenCalled();
        expect(focus).not.toHaveBeenCalled();
    });

    it("maps the catalog path only for an empty child id", () => {
        expect(subagentTabPath()).toBe("coding-subagents/catalog.md");
        expect(subagentTabPath("  ")).toBe("coding-subagents/catalog.md");
        expect(subagentTabPath("child-1")).toBe("coding-subagents/child-child-1.md");
    });
});

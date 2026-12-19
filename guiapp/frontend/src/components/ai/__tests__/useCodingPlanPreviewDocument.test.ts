// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useCodingPlanPreviewDocument, type CodingPlanPreviewDocumentOptions } from "../useCodingPlanPreviewDocument";
import { CODING_PLAN_DOCUMENT_PATH } from "../codingPlanDocument";

function options(overrides: Partial<CodingPlanPreviewDocumentOptions> = {}): CodingPlanPreviewDocumentOptions {
    return {
        enabled: true,
        gateOpen: true,
        markdown: "**目标**: 实现登录页",
        projectPath: "D:/repo",
        scopeKey: "tab-a",
        lang: "zh-Hans",
        hasPlanDocumentTab: false,
        adoptPreviewFile: vi.fn(),
        closeCodeFile: vi.fn(),
        focusFileBody: vi.fn(),
        ...overrides,
    };
}

describe("useCodingPlanPreviewDocument", () => {
    it("opens the plan markdown tab when the gate opens and refreshes it on revision", () => {
        const o = options();
        const { rerender } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });

        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);
        const first = (o.adoptPreviewFile as ReturnType<typeof vi.fn>).mock.calls[0][0];
        expect(first.filePath).toBe(CODING_PLAN_DOCUMENT_PATH);
        expect(first.planDocument).toBe(true);
        expect(first.language).toBe("markdown");
        expect(first.projectPath).toBe("D:/repo");
        expect(first.content).toContain("实现登录页");
        expect(o.focusFileBody).toHaveBeenCalledTimes(1);

        // A poll of the same pending plan does not reopen/focus the tab.
        rerender({ ...o });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);
        expect(o.focusFileBody).toHaveBeenCalledTimes(1);

        // A revision updates the same virtual tab and focuses it again.
        rerender({ ...o, markdown: "**目标**: 实现登录页并加测试" });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(2);
        expect((o.adoptPreviewFile as ReturnType<typeof vi.fn>).mock.calls[1][0].content).toContain("加测试");
        expect(o.focusFileBody).toHaveBeenCalledTimes(2);
    });

    it("keeps the document after approval and removes it once the plan is cleared", () => {
        const o = options({
            markdown: "**目标**: 实现登录页",
            hasPlanDocumentTab: true,
        });
        const { rerender } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });

        // Approved: the gate closes, but execution still carries the plan.
        rerender({ ...o, gateOpen: false, hasPlanDocumentTab: true });
        expect(o.closeCodeFile).not.toHaveBeenCalled();

        // Rejected / new task: the plan is cleared, so the stale plan tab closes.
        rerender({ ...o, gateOpen: false, markdown: "", hasPlanDocumentTab: true });
        expect(o.closeCodeFile).toHaveBeenCalledWith(CODING_PLAN_DOCUMENT_PATH);
    });

    it("does not fight a user who closed the plan tab during the same gate", () => {
        const o = options({ hasPlanDocumentTab: true });
        const { rerender } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);

        rerender({ ...o, hasPlanDocumentTab: false });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);
        expect(o.focusFileBody).toHaveBeenCalledTimes(1);
    });

    it("does not re-adopt an already-open plan when a failed reject reopens the same gate", () => {
        const o = options({ hasPlanDocumentTab: true });
        const { rerender } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);

        rerender({ ...o, gateOpen: false });
        rerender({ ...o, gateOpen: true });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);
        expect(o.focusFileBody).toHaveBeenCalledTimes(1);
    });

    it("does not close a restored plan tab when switching to another tab before it hydrates", () => {
        const o = options({ scopeKey: "tab-a" });
        const { rerender } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);

        rerender({ ...o, scopeKey: "tab-b", gateOpen: false, markdown: "", hasPlanDocumentTab: true });
        expect(o.closeCodeFile).not.toHaveBeenCalled();

        // The next tab's own plan can still be opened once its status lands.
        rerender({ ...o, scopeKey: "tab-b", gateOpen: true, markdown: "**目标**: 另一个任务", hasPlanDocumentTab: true });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(2);
        expect((o.adoptPreviewFile as ReturnType<typeof vi.fn>).mock.calls[1][0].content).toContain("另一个任务");
    });

    it("exposes openPlanDocument so a closed tab can be brought back", () => {
        const o = options();
        const { result } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);

        act(() => {
            result.current.openPlanDocument();
        });
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(2);
        expect(o.focusFileBody).toHaveBeenCalledTimes(2);
    });

    it("stays dormant outside the local coding workbench", () => {
        const o = options({ enabled: false });
        const { result } = renderHook((props) => useCodingPlanPreviewDocument(props), { initialProps: o });

        expect(o.adoptPreviewFile).not.toHaveBeenCalled();
        act(() => {
            result.current.openPlanDocument();
        });
        // The explicit opener still works for an open gate, but no auto-open happens.
        expect(o.adoptPreviewFile).toHaveBeenCalledTimes(1);
    });
});

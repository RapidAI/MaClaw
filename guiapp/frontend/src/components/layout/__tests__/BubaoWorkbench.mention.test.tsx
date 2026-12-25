// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { DialogProvider } from "../../CustomDialog";
import { ToastProvider } from "../../Toast";
import { resetStewardForTests } from "../bubaoSteward";
import { resetBubaoChatForTests } from "../bubaoChat";
import { resetBubaoInputHistoryForTests } from "../bubaoInputHistory";
import { resetBubaoPermissionForTests } from "../bubaoPermission";
import { BubaoWorkbench, type BubaoCatalogTask } from "../BubaoWorkbench";

const {
    bubaoOpsTurnMock,
    bubaoTaskProgressMock,
    bubaoCreateTaskMock,
    bubaoSendCommandMock,
} = vi.hoisted(() => ({
    bubaoOpsTurnMock: vi.fn(),
    bubaoTaskProgressMock: vi.fn(),
    bubaoCreateTaskMock: vi.fn(),
    bubaoSendCommandMock: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/main/App", async (importOriginal) => {
    const actual = await importOriginal<Record<string, unknown>>();
    return {
        ...actual,
        BubaoAnalyzeBoardIntent: vi.fn().mockResolvedValue(null),
        BubaoAnalyzeIntent: vi.fn().mockResolvedValue(null),
        BubaoBreakdown: vi.fn().mockResolvedValue(null),
        BubaoComposeReply: vi.fn().mockResolvedValue({ reply: "" }),
        BubaoCreateRoutedTask: vi.fn().mockResolvedValue({}),
        BubaoCreateTask: (...args: unknown[]) => bubaoCreateTaskMock(...args),
        BubaoDispatchPlan: vi.fn().mockResolvedValue(null),
        BubaoDispatchTrigger: vi.fn().mockResolvedValue(null),
        BubaoImproveTask: vi.fn().mockResolvedValue({}),
        BubaoInspectFiles: vi.fn().mockResolvedValue([]),
        BubaoOpsTurn: (...args: unknown[]) => bubaoOpsTurnMock(...args),
        BubaoOpsConfirm: vi.fn().mockResolvedValue({ handled: true, status: "done", reply: "已确认" }),
        BubaoPendingActions: vi.fn().mockResolvedValue({ items: [] }),
        BubaoProfileSwitchClass: vi.fn().mockResolvedValue(null),
        BubaoRunMBotTask: vi.fn().mockResolvedValue({}),
        BubaoScopeMatch: vi.fn().mockResolvedValue(null),
        BubaoSendTaskCommand: (...args: unknown[]) => bubaoSendCommandMock(...args),
        BubaoSteerTask: vi.fn().mockResolvedValue({ accepted: true }),
        BubaoStopTask: vi.fn().mockResolvedValue({}),
        BubaoTaskProgress: (...args: unknown[]) => bubaoTaskProgressMock(...args),
        CancelAIAssistantSessionForSession: vi.fn().mockResolvedValue(undefined),
        CreateScheduledTask: vi.fn().mockResolvedValue(""),
        DeleteScheduledTask: vi.fn().mockResolvedValue(undefined),
        ListCloudAgents: vi.fn().mockResolvedValue([]),
        LoadConfig: vi.fn().mockResolvedValue({}),
        PauseScheduledTask: vi.fn().mockResolvedValue(undefined),
        ResumeScheduledTask: vi.fn().mockResolvedValue(undefined),
        SelectAIAssistantFiles: vi.fn().mockResolvedValue([]),
        SetBubaoPetWorking: vi.fn().mockResolvedValue(undefined),
        SpeakBubaoMessage: vi.fn().mockResolvedValue(undefined),
    };
});

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsEmit: vi.fn(),
    EventsOff: vi.fn(),
    EventsOn: vi.fn(() => () => {}),
}));

vi.mock("../../ai/useVoiceInput", () => ({
    useVoiceInput: () => ({
        asrReady: false,
        state: "idle",
        error: "",
        isSpeaking: false,
        onAudioLevelRef: { current: null },
        startListening: vi.fn(),
        stopListening: vi.fn(),
    }),
}));

const SAMPLE_TASKS: BubaoCatalogTask[] = [
    {
        name: "贪吃蛇游戏",
        project_path: "D:/tasks/snake",
        working_dir: "D:/work/snake",
        status: "进行中",
        last_activity: "2026-12-25T12:00:00Z",
    },
    {
        name: "Q4 规划方案",
        project_path: "D:/tasks/q4-plan",
        working_dir: "D:/work/plan",
        status: "已完成",
        last_activity: "2026-12-25T10:00:00Z",
    },
];

describe("BubaoWorkbench @ task mention", () => {
    beforeEach(() => {
        resetStewardForTests();
        resetBubaoChatForTests();
        resetBubaoInputHistoryForTests();
        resetBubaoPermissionForTests();
        bubaoOpsTurnMock.mockReset();
        bubaoTaskProgressMock.mockReset();
        bubaoCreateTaskMock.mockReset();
        bubaoSendCommandMock.mockReset();
    });

    afterEach(() => {
        cleanup();
    });

    function mountWorkbench(onClose = vi.fn()) {
        return render(
            <DialogProvider>
                <ToastProvider>
                    <BubaoWorkbench
                        lang="zh-Hans"
                        tasks={SAMPLE_TASKS}
                        onOpenTask={vi.fn()}
                        onClose={onClose}
                    />
                </ToastProvider>
            </DialogProvider>,
        );
    }

    it("opens mention menu on @, filters by typed text, inserts on Enter, and closes on Esc without closing workbench", () => {
        const onClose = vi.fn();
        mountWorkbench(onClose);
        const textarea = screen.getByTestId("bubao-draft") as HTMLTextAreaElement;

        // Type "@" -> lists all tasks
        fireEvent.change(textarea, { target: { value: "@", selectionStart: 1 } });
        expect(screen.getByTestId("bubao-mention-menu")).toBeTruthy();
        expect(screen.getAllByTestId("bubao-mention-option")).toHaveLength(2);

        // Type filter text "@规划" -> narrows to Q4 规划方案
        fireEvent.change(textarea, { target: { value: "@规划", selectionStart: 3 } });
        const filtered = screen.getAllByTestId("bubao-mention-option");
        expect(filtered).toHaveLength(1);
        expect(filtered[0].textContent).toContain("Q4 规划方案");

        // Esc closes menu without closing workbench
        fireEvent.keyDown(textarea, { key: "Escape" });
        expect(screen.queryByTestId("bubao-mention-menu")).toBeNull();
        expect(onClose).not.toHaveBeenCalled();

        // Type "@" again and press Enter to pick first option
        fireEvent.change(textarea, { target: { value: "@贪", selectionStart: 2 } });
        expect(screen.getByTestId("bubao-mention-menu")).toBeTruthy();
        fireEvent.keyDown(textarea, { key: "Enter" });
        expect(textarea.value).toBe("@贪吃蛇游戏 ");
        expect(screen.queryByTestId("bubao-mention-menu")).toBeNull();
    });

    it("checks status and reminds user to state action explicitly when sending @task alone", async () => {
        bubaoTaskProgressMock.mockResolvedValue({
            status: "running",
            text: "正在实现碰撞检测逻辑",
        });
        mountWorkbench();
        const textarea = screen.getByTestId("bubao-draft") as HTMLTextAreaElement;

        fireEvent.change(textarea, { target: { value: "@贪", selectionStart: 2 } });
        fireEvent.keyDown(textarea, { key: "Enter" });
        fireEvent.keyDown(textarea, { key: "Enter" });

        await waitFor(() => {
            expect(bubaoTaskProgressMock).toHaveBeenCalledWith({
                project_path: "D:/tasks/snake",
                detail: "summary",
            });
        });

        await waitFor(() => {
            expect(document.body.textContent).toContain("请明说具体操作");
        });
        expect(bubaoOpsTurnMock).not.toHaveBeenCalled();
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });

    it("passes mentioned_tasks to BubaoOpsTurn when user gives a command after @task", async () => {
        bubaoOpsTurnMock.mockResolvedValue({
            handled: true,
            status: "done",
            reply: "已经让「贪吃蛇游戏」继续执行了。",
        });
        mountWorkbench();
        const textarea = screen.getByTestId("bubao-draft") as HTMLTextAreaElement;

        fireEvent.change(textarea, { target: { value: "@贪", selectionStart: 2 } });
        fireEvent.keyDown(textarea, { key: "Enter" });
        fireEvent.change(textarea, { target: { value: "@贪吃蛇游戏 继续执行", selectionStart: 11 } });
        fireEvent.keyDown(textarea, { key: "Enter" });

        await waitFor(() => {
            expect(bubaoOpsTurnMock).toHaveBeenCalledWith({
                text: "@贪吃蛇游戏 继续执行",
                lang: "zh-Hans",
                mentioned_tasks: [
                    {
                        id: "D:/tasks/snake",
                        name: "贪吃蛇游戏",
                        project_path: "D:/tasks/snake",
                        status: "进行中",
                        working_dir: "D:/work/snake",
                    },
                ],
            });
        });
        await waitFor(() => {
            expect(document.body.textContent).toContain("已经让「贪吃蛇游戏」继续执行了。");
        });
        expect(bubaoCreateTaskMock).not.toHaveBeenCalled();
    });
});

import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import {
    codingDirectoryRequired,
    defaultTaskDraft,
    withGitWorkspace,
    withTaskPlace,
    withTaskType,
    workspaceSummaryLabel,
} from "../taskDraft";
import { runTaskConfigSend } from "../taskConfigSend";
import { WorkspacePickerPopover } from "../WorkspacePickerPopover";
import { TaskConfigBar } from "../TaskConfigBar";
import type { Theme } from "../../aiAssistantPanelTheme";

vi.mock("../../../layout/taskPlace", () => ({
    useCloudTaskPlace: () => ({ enabled: true }),
}));

const theme = {
    bg: "#fff",
    fieldBg: "#f5f5f5",
    fieldBorder: "#ddd",
    text: "#111",
    textMuted: "#666",
    btnColor: "#2563eb",
    errorText: "#dc2626",
    isDark: false,
} as Theme;

const gitSample = {
    service: "github" as const,
    origin: "https://github.com",
    repo: "acme/demo",
    ref: "main",
};

describe("git workspace draft helpers", () => {
    it("satisfies coding directory requirement and formats summary label", () => {
        const draft = withGitWorkspace(withTaskType(defaultTaskDraft(), "coding"), gitSample);
        expect(codingDirectoryRequired(draft)).toBe(false);
        expect(workspaceSummaryLabel(draft, "zh-Hans")).toBe("acme/demo@main");
    });

    it("resets git workspace back to local when switching to chat", () => {
        const coding = withGitWorkspace(withTaskType(defaultTaskDraft(), "coding"), gitSample);
        const chat = withTaskType(coding, "chat");
        expect(chat.workspace.kind).toBe("local");
    });
});

describe("WorkspacePickerPopover git options", () => {
    it("shows only 云端默认 and GitHub / GitLab for cloud coding", () => {
        const onOpenGit = vi.fn();
        const anchor = document.createElement("button");
        document.body.appendChild(anchor);
        render(
            <WorkspacePickerPopover
                anchor={anchor}
                theme={theme}
                lang="zh-Hans"
                workspace={{ kind: "local" }}
                taskType="coding"
                cloudCodingOnly
                onSelectLocal={vi.fn()}
                onSelectCloud={vi.fn()}
                onSelectRemote={vi.fn()}
                onOpenGit={onOpenGit}
                onClose={vi.fn()}
            />,
        );
        expect(screen.getByTestId("workspace-row-cloud-default")).toBeTruthy();
        expect(screen.getByTestId("workspace-row-git")).toBeTruthy();
        expect(screen.queryByTestId("workspace-row-local")).toBeNull();
        expect(screen.queryByTestId("workspace-row-remote")).toBeNull();
        expect(screen.queryByTestId("workspace-row-cloud")).toBeNull();

        fireEvent.click(screen.getByTestId("workspace-row-git"));
        expect(onOpenGit).toHaveBeenCalledTimes(1);
    });

    it("shows GitHub / GitLab alongside local options for local coding", () => {
        const anchor = document.createElement("button");
        document.body.appendChild(anchor);
        render(
            <WorkspacePickerPopover
                anchor={anchor}
                theme={theme}
                lang="zh-Hans"
                workspace={{ kind: "local" }}
                taskType="coding"
                onSelectLocal={vi.fn()}
                onSelectCloud={vi.fn()}
                onSelectRemote={vi.fn()}
                onOpenGit={vi.fn()}
                onClose={vi.fn()}
            />,
        );
        expect(screen.getByTestId("workspace-row-local")).toBeTruthy();
        expect(screen.getByTestId("workspace-row-git")).toBeTruthy();
    });
});

describe("TaskConfigBar cloud coding workspace chip", () => {
    it("allows opening workspace menu when place is cloud and type is coding", () => {
        const draft = withTaskPlace(withTaskType(defaultTaskDraft(), "coding"), "cloud");
        render(
            <TaskConfigBar
                draft={draft}
                onChange={vi.fn()}
                experts={[]}
                workflows={[]}
                theme={theme}
                lang="zh-Hans"
            />,
        );
        fireEvent.click(screen.getByTestId("task-config-chip-workspace"));
        expect(screen.getByTestId("workspace-row-cloud-default")).toBeTruthy();
        expect(screen.getByTestId("workspace-row-git")).toBeTruthy();
        expect(screen.queryByTestId("workspace-row-local")).toBeNull();
    });
});

describe("runTaskConfigSend git checkout wiring", () => {
    it("checks out locally, creates coding_dev task, and records git binding", async () => {
        const prepareGitWorkspace = vi.fn().mockResolvedValue({ workDir: "C:/data/github/.worktrees/demo/abcd1234" });
        const createTaskUnified = vi.fn().mockResolvedValue({ projectPath: "C:/tasks/t1" });
        const connectTaskGit = vi.fn().mockResolvedValue(undefined);
        const openTaskLaunch = vi.fn();

        const draft = withGitWorkspace(withTaskType(defaultTaskDraft(), "coding"), gitSample);
        const result = await runTaskConfigSend({
            text: "Add unit tests",
            draft,
            lang: "zh-Hans",
            bindings: {
                createTaskUnified,
                openTaskLaunch,
                openExpert: vi.fn(),
                prepareGitWorkspace,
                connectTaskGit,
            },
        });

        expect(result.ok).toBe(true);
        expect(prepareGitWorkspace).toHaveBeenCalledWith(gitSample);
        expect(createTaskUnified).toHaveBeenCalledWith(expect.objectContaining({
            mode: "coding_dev",
            workingDir: "C:/data/github/.worktrees/demo/abcd1234",
        }));
        expect(connectTaskGit).toHaveBeenCalledWith("C:/tasks/t1", gitSample);
        expect(openTaskLaunch).toHaveBeenCalled();
    });

    it("aborts local task creation when checkout fails", async () => {
        const createTaskUnified = vi.fn();
        const draft = withGitWorkspace(withTaskType(defaultTaskDraft(), "coding"), gitSample);
        const result = await runTaskConfigSend({
            text: "Add unit tests",
            draft,
            lang: "zh-Hans",
            bindings: {
                createTaskUnified,
                openTaskLaunch: vi.fn(),
                openExpert: vi.fn(),
                prepareGitWorkspace: vi.fn().mockRejectedValue(new Error("git clone failed")),
            },
        });

        expect(result).toEqual({ ok: false, error: "git clone failed" });
        expect(createTaskUnified).not.toHaveBeenCalled();
    });

    it("forwards gitWorkspace when creating a cloud coding task", async () => {
        const createCloudAgentTask = vi.fn().mockResolvedValue({ id: "cloud-1" });
        const draft = withGitWorkspace(
            withTaskPlace(withTaskType(defaultTaskDraft(), "coding"), "cloud"),
            gitSample,
        );
        const result = await runTaskConfigSend({
            text: "Fix bug",
            draft,
            lang: "zh-Hans",
            bindings: {
                createTaskUnified: vi.fn(),
                openTaskLaunch: vi.fn(),
                openExpert: vi.fn(),
                createCloudAgentTask,
            },
        });

        expect(result.ok).toBe(true);
        expect(createCloudAgentTask).toHaveBeenCalledWith(expect.objectContaining({
            kind: "coding",
            gitWorkspace: gitSample,
        }));
    });
});

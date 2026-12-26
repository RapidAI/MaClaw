import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { TaskGitStatusCapsule } from "../TaskGitStatusCapsule";

function installAppBindings(bindings: Record<string, unknown>) {
    (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go = {
        main: { App: bindings },
    };
}

describe("TaskGitStatusCapsule", () => {
    beforeEach(() => {
        delete (window as unknown as { go?: unknown }).go;
    });

    it("shows dirty count and calls CommitTaskGit with push=true or push=false", async () => {
        const getStatus = vi.fn().mockResolvedValue({
            connected: true,
            service: "github",
            repo: "acme/app",
            dir: "modules/foo",
            commit_policy: "manual",
            is_git_repo: true,
            branch: "task/abc",
            base_branch: "main",
            dirty_count: 2,
            dirty_in_dir_count: 1,
            dirty_outside_dir_count: 1,
            ahead_count: 0,
            behind_count: 0,
            has_upstream: false,
            on_base_branch: false,
        });
        const commit = vi.fn().mockResolvedValue({
            ok: true,
            message: "已提交 abc1234",
            status: {
                connected: true,
                service: "github",
                repo: "acme/app",
                commit_policy: "manual",
                is_git_repo: true,
                branch: "task/abc",
                base_branch: "main",
                dirty_count: 0,
                dirty_in_dir_count: 0,
                dirty_outside_dir_count: 0,
                ahead_count: 1,
                behind_count: 0,
                has_upstream: false,
                on_base_branch: false,
            },
        });
        installAppBindings({ GetTaskGitStatus: getStatus, CommitTaskGit: commit });

        render(<TaskGitStatusCapsule projectPath="/repo" lang="zh-Hans" />);
        const capsule = await screen.findByTestId("task-git-status-capsule");
        expect(capsule.textContent).toContain("2 文件改动");

        fireEvent.click(capsule);
        fireEvent.change(screen.getByTestId("task-git-commit-message"), { target: { value: "fix: demo" } });
        fireEvent.click(screen.getByTestId("task-git-commit-only-btn"));

        await waitFor(() => {
            expect(commit).toHaveBeenCalledWith({
                project_path: "/repo",
                message: "fix: demo",
                include_outside_dir: false,
                push: false,
                create_pr: false,
                draft: false,
                pr_title: "fix: demo",
            });
        });
        await waitFor(() => {
            expect(screen.getByTestId("task-git-status-capsule").textContent).toContain("↑1 待推送");
        });
    });

    it("hides rebase option for GitLab MRs and shows conflict notice", async () => {
        const getStatus = vi.fn().mockResolvedValue({
            connected: true,
            service: "gitlab",
            repo: "grp/app",
            commit_policy: "auto_draft_pr",
            is_git_repo: true,
            branch: "task/gl",
            base_branch: "main",
            dirty_count: 0,
            dirty_in_dir_count: 0,
            dirty_outside_dir_count: 0,
            ahead_count: 0,
            behind_count: 0,
            has_upstream: true,
            on_base_branch: false,
            pr: {
                number: 9,
                title: "feat: gl",
                url: "https://gitlab.example/grp/app/-/merge_requests/9",
                state: "open",
                draft: false,
                mergeable: "conflicting",
            },
        });
        installAppBindings({ GetTaskGitStatus: getStatus });

        render(<TaskGitStatusCapsule projectPath="/gl-repo" lang="zh-Hans" />);
        const capsule = await screen.findByTestId("task-git-status-capsule");
        expect(capsule.textContent).toContain("PR #9 · Open");

        fireEvent.click(capsule);
        const select = screen.getByLabelText("合并方式");
        expect(select.textContent).not.toContain("Rebase");
        expect(screen.getByText("检测到代码冲突，请先解决冲突后再合并。")).toBeTruthy();
        expect((screen.getByTestId("task-git-merge-pr-btn") as HTMLButtonElement).disabled).toBe(true);
    });
});

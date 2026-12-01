// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";

const cloudEntitlement = vi.hoisted(() => vi.fn(async () => ({ workspaces: [] as Array<{ id: string; name: string }> })));
vi.mock("../../../../wailsjs/go/main/App", () => ({
    CloudWorkspaceEntitlement: () => cloudEntitlement(),
}));
const browserOpenURL = vi.hoisted(() => vi.fn());
vi.mock("../../../../wailsjs/runtime", () => ({
    BrowserOpenURL: browserOpenURL,
}));
import type { AITab } from "../AITabTypes";
import { cloudGitWebURL, TaskExecutionHeading } from "../TaskExecutionHeading";
import { __resetCloudWorkspaceDisplayNamesForTests, rememberCloudWorkspaceDisplayName } from "../codingTaskMode";
import { listedTaskTitle } from "../describeTaskTitle";
import { assistantTaskTitle } from "../taskListTitle";

const listedName = "agnes 视频 生成模型信息保存到知识库：https://api.agnes.ai.cn/v1";

const tab: AITab = {
    id: "proj-agnes",
    type: "project",
    title: "v1",
    projectPath: "C:/Users/ma139/.maclaw/data/tasks/agnes-model",
    closable: true,
};

describe("assistant task title", () => {
    it("uses the sidebar task name instead of a tab title peeled from a URL", () => {
        const tasks = [{ name: listedName, project_path: tab.projectPath }];
        expect(listedTaskTitle(tasks[0])).toBe(listedName);
        expect(assistantTaskTitle(tab, "zh-CN", tasks)).toBe(listedName);
        expect(assistantTaskTitle(tab, "zh-CN", tasks)).not.toBe("v1");
    });

    it("matches a cloud task by workspace id when the cache path differs", () => {
        const cloudTab: AITab = {
            ...tab,
            title: "v1",
            projectPath: "E:/new-cache/cloud-workspaces/tenant/cws-42",
            cloudWorkspaceId: "cws-42",
        };
        const tasks = [{ name: "标书项目", project_path: "D:/old-cache/cloud-workspaces/tenant/cws-42", tags: ["cloud_workspace:cws-42"] }];
        expect(assistantTaskTitle(cloudTab, "zh-CN", tasks)).toBe("标书项目");
    });

    it("does not title the open cloud tab with a copied row", () => {
        const cloudTab: AITab = {
            ...tab,
            title: "v1",
            projectPath: "E:/new-cache/cloud-workspaces/tenant/cws-42",
            cloudWorkspaceId: "cws-42",
        };
        const tasks = [
            { name: "（副本）标书项目", project_path: "D:/tasks/cloud-copy", tags: ["cloud_workspace:cws-42", "task_copy"], working_dir: cloudTab.projectPath },
            { name: "标书项目", project_path: "D:/tasks/cloud-source", tags: ["cloud_workspace:cws-42"] },
        ];
        expect(assistantTaskTitle(cloudTab, "zh-CN", tasks)).toBe("标书项目");
    });

    it("uses the cached cloud workspace name when the task row has no name", () => {
        rememberCloudWorkspaceDisplayName("cws-empty", "标书项目");
        try {
            const cloudTab: AITab = {
                ...tab,
                title: "v1",
                projectPath: "E:/cache/cloud-workspaces/tenant/cws-empty",
                cloudWorkspaceId: "cws-empty",
            };
            const tasks = [{ name: "", project_path: cloudTab.projectPath, tags: ["cloud_workspace:cws-empty"], has_output: true }];
            expect(assistantTaskTitle(cloudTab, "zh-CN", tasks)).toBe("标书项目");
        } finally {
            __resetCloudWorkspaceDisplayNamesForTests();
        }
    });

    it("uses the named cloud row the sidebar keeps when the open path is an empty alias", () => {
        const cloudTab: AITab = {
            ...tab,
            title: "v1",
            projectPath: "E:/new-cache/cloud-workspaces/tenant/cws-42",
            cloudWorkspaceId: "cws-42",
        };
        const tasks = [
            { name: "", project_path: cloudTab.projectPath, tags: ["cloud_workspace:cws-42"], has_output: true },
            { name: "标书项目", project_path: "D:/old-cache/cloud-workspaces/tenant/cws-42", tags: ["cloud_workspace:cws-42"], has_output: true },
        ];
        expect(assistantTaskTitle(cloudTab, "zh-CN", tasks)).toBe("标书项目");
    });

    it("keeps the tab title when the task list has no matching row", () => {
        expect(assistantTaskTitle(tab, "zh-CN", [])).toBe("v1");
    });

    it("uses the list title when the open path is the task working directory", () => {
        const tasks = [{
            name: listedName,
            project_path: "C:/Users/me/.maclaw/data/tasks/agnes-model",
            working_dir: "C:/Users/me/.maclaw/data/tasks/agnes-model/workspace",
        }];
        const workTab: AITab = { ...tab, title: "v1", projectPath: tasks[0].working_dir };
        expect(assistantTaskTitle(workTab, "zh-CN", tasks)).toBe(listedName);
    });

    it("prefers the task whose project path matches over another task's working directory", () => {
        const tasks = [
            { name: "其他任务", project_path: "D:/elsewhere", working_dir: tab.projectPath },
            { name: listedName, project_path: tab.projectPath, working_dir: `${tab.projectPath}/workspace` },
        ];
        expect(assistantTaskTitle(tab, "zh-CN", tasks)).toBe(listedName);
    });

    it("matches a task path with different slashes and drive case", () => {
        const windowsTab: AITab = { ...tab, projectPath: "C:\\Users\\me\\tasks\\agnes" };
        const tasks = [{ name: listedName, project_path: "c:/users/me/tasks/agnes/" }];
        expect(assistantTaskTitle(windowsTab, "zh-CN", tasks)).toBe(listedName);
    });
});

describe("TaskExecutionHeading", () => {
    afterEach(() => { cleanup(); });

    it("shows the title the panel already resolved from the task list", () => {
        render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "running", label: "进行中" }}
                title={listedName}
            />,
        );
        const heading = screen.getByRole("heading", { level: 2 });
        expect(heading.textContent).toBe(listedName);
        expect(heading.querySelector("[data-testid='task-execution-kind']")).toBeNull();
        expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("local");
        expect(screen.getByTestId("task-execution-kind").querySelector("svg")?.getAttribute("data-icon")).toBe("folder");
    });

    it("shows a local path, a remote server, and a cloud workspace name", () => {
        const status = { tone: "done", label: "已完成" };
        const { rerender } = render(
            <TaskExecutionHeading
                activeTab={{ ...tab, type: "project" }}
                lang="zh-CN"
                status={status}
                taskCreatedLabel="10/03 05:15"
                workingDirPath="D:/work/app"
                title="北京天气"
            />,
        );
        const localMeta = screen.getByTestId("task-execution-meta");
        expect(localMeta.textContent).toContain("D:/work/app");
        expect(localMeta.textContent).not.toContain("本地");
        expect(localMeta.getAttribute("title")).toContain("D:/work/app");
        expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("local");
        expect(screen.getByTestId("task-execution-kind").getAttribute("title")).toBe("本地");
        expect(screen.getByRole("heading", { level: 2 }).textContent).toBe("北京天气");

        rerender(
            <TaskExecutionHeading
                activeTab={{ ...tab, type: "project" }}
                lang="zh-CN"
                status={status}
                taskCreatedLabel="10/03 05:15"
                workingDirPath="C:\\Users\\me\\.maclaw\\data\\tasks\\你好呀-1\\workspace"
                remoteWorkspace={{ host: "www.driverdevelopment.com", workDir: "/home/ubuntu/app", port: 2222 }}
                remoteWorkspaceLabel="www.driverdevelopment.com:2222/home/ubuntu/app"
                title="你好呀"
            />,
        );
        const remoteMeta = screen.getByTestId("task-execution-meta");
        expect(remoteMeta.textContent).toContain("www.driverdevelopment.com:2222/home/ubuntu/app");
        expect(remoteMeta.textContent).not.toContain("你好呀-1");
        expect(remoteMeta.getAttribute("title")).toBe("由你创建 · 10/03 05:15 · www.driverdevelopment.com:2222/home/ubuntu/app");
        expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("remote");
        expect(screen.getByTestId("task-execution-kind").querySelector("svg")?.getAttribute("data-icon")).toBe("server");

        rerender(
            <TaskExecutionHeading
                activeTab={{ ...tab, type: "project" }}
                lang="zh-CN"
                status={status}
                taskCreatedLabel="10/03 05:15"
                workingDirPath="C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant\\cws_abc"
                remoteWorkspace={{ host: "home.rapidai.tech", workDir: "/home/rapidrec", port: 55 }}
                remoteWorkspaceLabel="home.rapidai.tech:55/home/rapidrec"
                title="远程目录"
            />,
        );
        const remoteOverCloud = screen.getByTestId("task-execution-meta");
        expect(remoteOverCloud.textContent).toContain("home.rapidai.tech:55/home/rapidrec");
        expect(remoteOverCloud.textContent).not.toMatch(/cloud-workspaces|云端工作区/);
        expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("remote");

        rememberCloudWorkspaceDisplayName("cws_abc", "标书项目");
        try {
            rerender(
                <TaskExecutionHeading
                    activeTab={{ ...tab, type: "project" }}
                    lang="zh-CN"
                    status={status}
                    taskCreatedLabel="10/03 05:15"
                    workingDirPath="C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant\\cws_abc"
                    title="标书"
                />,
            );
            const cloudMeta = screen.getByTestId("task-execution-meta");
            expect(cloudMeta.textContent).toContain("标书项目");
            expect(cloudMeta.textContent).not.toMatch(/cloud-workspaces/);
            expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("cloud");
            expect(screen.getByTestId("task-execution-kind").querySelector("svg")?.getAttribute("data-icon")).toBe("cloud");
            expect(screen.getByTestId("task-execution-kind").getAttribute("title")).toBe("云端");
            act(() => { rememberCloudWorkspaceDisplayName("cws_abc", "新名称"); });
            expect(screen.getByTestId("task-execution-meta").textContent).toContain("新名称");
        } finally {
            act(() => { __resetCloudWorkspaceDisplayNamesForTests(); });
        }
    });

    it("shows a shared cloud workspace name when entitlement arrives", async () => {
        __resetCloudWorkspaceDisplayNamesForTests();
        let resolveEnt: (value: unknown) => void = () => {};
        cloudEntitlement.mockReturnValue(new Promise((resolve) => { resolveEnt = resolve as (value: unknown) => void; }));
        try {
            render(
                <TaskExecutionHeading
                    activeTab={{ ...tab, type: "project" }}
                    lang="zh-CN"
                    status={{ tone: "done", label: "已完成" }}
                    workingDirPath="C:/Users/me/.maclaw/data/cloud-workspaces/tenant/cws_shared"
                    title="分享任务"
                />,
            );
            expect(screen.getByTestId("task-execution-meta").textContent).toContain("云端工作区");
            await act(async () => {
                resolveEnt({ shared: [{ id: "cws_shared", name: "共享标书" }] });
            });
            expect(screen.getByTestId("task-execution-meta").textContent).toContain("共享标书");
            expect(screen.getByTestId("task-execution-meta").textContent).not.toMatch(/cloud-workspaces/);
        } finally {
            cloudEntitlement.mockReset();
            cloudEntitlement.mockResolvedValue({ workspaces: [] });
            act(() => { __resetCloudWorkspaceDisplayNamesForTests(); });
        }
    });

    it("shows the connected cloud git repository beside the server label", () => {
        const status = { tone: "running", label: "云端" };
        const { rerender } = render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={status}
                remoteWorkspaceLabel="官方云端服务"
                gitRepo="rapidai-research-group/rapidai-research-project"
                title="开发贪吃蛇"
            />,
        );
        const repo = screen.getByTestId("task-execution-cloud-git");
        expect(repo.textContent).toBe("rapidai-research-group/rapidai-research-project");
        expect(repo.getAttribute("title")).toBe("rapidai-research-group/rapidai-research-project");
        expect(repo.querySelector("svg")?.getAttribute("data-icon")).toBe("git");
        // The location meta keeps its own text; the repo is an extra segment.
        expect(screen.getByTestId("task-execution-meta").textContent).toContain("官方云端服务");
        expect(screen.getByTestId("task-execution-meta").textContent).not.toContain("rapidai-research-group");

        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={status}
                remoteWorkspaceLabel="官方云端服务"
                gitRepo=""
                title="开发贪吃蛇"
            />,
        );
        // Nothing connected → no repo segment at all.
        expect(screen.queryByTestId("task-execution-cloud-git")).toBeNull();
    });

    it("opens the provider page when the connected repo names its provider", () => {
        browserOpenURL.mockClear();
        const status = { tone: "running", label: "云端" };
        render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={status}
                remoteWorkspaceLabel="官方云端服务"
                gitRepo="znsoft2/test-snake"
                gitService="gitlab"
                gitOrigin="https://gitlab.com"
                title="开发c++版贪吃蛇游戏"
            />,
        );
        // The chip becomes a button whose title carries the target URL.
        const repo = screen.getByTestId("task-execution-cloud-git");
        expect(repo.tagName).toBe("BUTTON");
        expect(repo.getAttribute("title")).toBe("https://gitlab.com/znsoft2/test-snake");
        fireEvent.click(repo);
        expect(browserOpenURL).toHaveBeenCalledWith("https://gitlab.com/znsoft2/test-snake");
        cleanup();

        // A self-hosted gitlab origin wins over the hosted fallback; a self-hosted
        // github still rides github.com (service-authoritative).
        render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={status}
                remoteWorkspaceLabel="官方云端服务"
                gitRepo="znsoft2/test-snake"
                gitService="github"
                gitOrigin="https://git.example.corp"
                title="开发c++版贪吃蛇游戏"
            />,
        );
        fireEvent.click(screen.getByTestId("task-execution-cloud-git"));
        expect(browserOpenURL).toHaveBeenLastCalledWith("https://github.com/znsoft2/test-snake");
        cleanup();

        // No provider information at all → plain label, no click affordance.
        render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={status}
                remoteWorkspaceLabel="官方云端服务"
                gitRepo="znsoft2/test-snake"
                title="开发c++版贪吃蛇游戏"
            />,
        );
        expect(screen.getByTestId("task-execution-cloud-git").tagName).toBe("DIV");
        expect(browserOpenURL).toHaveBeenCalledTimes(2);
    });

    it("offers repository connect and manage actions without dragging the header", () => {
        const onManageRepository = vi.fn();
        const { rerender } = render(
            <TaskExecutionHeading
                activeTab={{ ...tab, type: "project" }}
                lang="zh-CN"
                status={{ tone: "running", label: "进行中" }}
                workingDirPath="D:/work/app"
                onManageRepository={onManageRepository}
                title="本地编程"
            />,
        );
        const connect = screen.getByTestId("task-execution-git-connect");
        expect(connect.textContent).toContain("关联代码库");
        const mouseDown = new MouseEvent("mousedown", { bubbles: true });
        const doubleClick = new MouseEvent("dblclick", { bubbles: true });
        fireEvent(connect, mouseDown);
        fireEvent(connect, doubleClick);
        expect(mouseDown.defaultPrevented).toBe(false);
        fireEvent.click(connect);
        expect(onManageRepository).toHaveBeenCalledTimes(1);

        rerender(
            <TaskExecutionHeading
                activeTab={{ ...tab, type: "project" }}
                lang="zh-CN"
                status={{ tone: "running", label: "进行中" }}
                workingDirPath="D:/work/app"
                gitRepo="group/app"
                gitService="github"
                onManageRepository={onManageRepository}
                title="本地编程"
            />,
        );
        expect(screen.queryByTestId("task-execution-git-connect")).toBeNull();
        expect(screen.getByTestId("task-execution-git-manage").textContent).toContain("管理");
        fireEvent.click(screen.getByTestId("task-execution-git-manage"));
        expect(onManageRepository).toHaveBeenCalledTimes(2);
    });

    it("derives the repository web URL from service and origin", () => {
        expect(cloudGitWebURL("github", "", "znsoft2/test-snake")).toBe("https://github.com/znsoft2/test-snake");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com/", "group/sub/project")).toBe("https://gitlab.com/group/sub/project");
        expect(cloudGitWebURL("gitlab", "", "znsoft2/test-snake")).toBe("https://gitlab.com/znsoft2/test-snake");
        // Only an HTTPS origin is a safe base; http or garbage stays unlinked.
        expect(cloudGitWebURL("", "http://intranet.example", "a/b")).toBe("");
        expect(cloudGitWebURL("", "not-a-url", "a/b")).toBe("");
        expect(cloudGitWebURL("", "", "a/b")).toBe("");
        expect(cloudGitWebURL("bitbucket", "https://bitbucket.org", "a/b")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com", "")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com", "group/my project")).toBe("https://gitlab.com/group/my%20project");
        expect(cloudGitWebURL("gitlab", "https://user:pass@gitlab.com", "a/b")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com?token=x", "a/b")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com/#repo", "a/b")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com/subpath", "a/b")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com", "group/../app")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://gitlab.com", "group\\app")).toBe("");
        expect(cloudGitWebURL("github", "https://github.com", "acme/app", "", "modules/foo")).toBe("https://github.com/acme/app/tree/HEAD/modules/foo");
        expect(cloudGitWebURL("gitlab", "https://git.example.corp", "group/app", "main", "modules/foo")).toBe("https://git.example.corp/group/app/-/tree/main/modules/foo");
        expect(cloudGitWebURL("gitlab", "https://github.com", "acme/app")).toBe("");
        expect(cloudGitWebURL("gitlab", "https://www.github.com", "acme/app", "main", "modules/foo")).toBe("");
        expect(cloudGitWebURL("github", "", "acme/app", "feature/copy", "modules/foo")).toBe("https://github.com/acme/app/tree/feature/copy/modules/foo");
    });

    it("links a repository subdirectory to the provider tree", () => {
        browserOpenURL.mockClear();
        render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "running", label: "进行中" }}
                gitRepo="group/app"
                gitService="gitlab"
                gitOrigin="https://git.example.corp"
                gitRef="main"
                gitDir="modules/foo"
                title="子模块"
            />,
        );
        const repo = screen.getByTestId("task-execution-cloud-git");
        expect(repo.textContent).toBe("group/app/modules/foo");
        expect(repo.getAttribute("title")).toBe("https://git.example.corp/group/app/-/tree/main/modules/foo");
        fireEvent.click(repo);
        expect(browserOpenURL).toHaveBeenCalledWith("https://git.example.corp/group/app/-/tree/main/modules/foo");
    });

    it("marks a cloud agent as a coding or session task and shows its run state", () => {
        // A task that has not run yet passes no status label: the pill is the bare kind.
        const { rerender } = render(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "running", label: "" }}
                remoteWorkspaceLabel="官方云端服务"
                cloudTaskKind="coding"
                title="开发偷金子游戏，C++"
            />,
        );
        const coding = screen.getByTestId("task-execution-task-kind");
        expect(coding.textContent).toBe("编程");
        expect(coding.getAttribute("data-task-kind")).toBe("coding");
        expect(coding.getAttribute("title")).toBeNull();
        // The place icon stays 云端 instead of reading the service name as 远程.
        expect(screen.getByRole("status")).toBe(coding);
        expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("cloud");
        expect(screen.getByTestId("task-execution-kind").getAttribute("title")).toBe("云端");
        expect(screen.getByTestId("task-execution-kind").querySelector("svg")?.getAttribute("data-icon")).toBe("cloud");
        expect(screen.getByTestId("task-execution-meta").textContent).toContain("官方云端服务");

        // The run state rides the same pill after the kind word.
        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "running", label: "进行中" }}
                remoteWorkspaceLabel="官方云端服务"
                cloudTaskKind="coding"
                title="开发偷金子游戏，C++"
            />,
        );
        expect(screen.getByRole("status").textContent).toBe("编程 · 进行中");

        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "completed", label: "已完成" }}
                remoteWorkspaceLabel="官方云端服务"
                cloudTaskKind="session"
                title="北京天气，生成pdf"
            />,
        );
        expect(screen.getByRole("status").textContent).toBe("会话 · 已完成");

        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "pending", label: "只读" }}
                remoteWorkspaceLabel="官方云端服务"
                cloudTaskKind="coding"
                title="开发偷金子游戏，C++"
            />,
        );
        expect(screen.getByRole("status").textContent).toBe("编程 · 只读");

        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-Hant"
                status={{ tone: "running", label: "" }}
                remoteWorkspaceLabel="官方雲端服務"
                cloudTaskKind="session"
                title="聊天"
            />,
        );
        const session = screen.getByTestId("task-execution-task-kind");
        expect(session.textContent).toBe("會話");
        expect(session.getAttribute("data-task-kind")).toBe("session");

        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="en"
                status={{ tone: "running", label: "" }}
                cloudTaskKind="coding"
                title="Snake"
            />,
        );
        expect(screen.getByTestId("task-execution-task-kind").textContent).toBe("Coding");

        rerender(
            <TaskExecutionHeading
                activeTab={tab}
                lang="zh-CN"
                status={{ tone: "running", label: "云端" }}
                remoteWorkspaceLabel="官方云端服务"
                cloudTaskKind="workspace"
                title="本地任务"
            />,
        );
        expect(screen.queryByTestId("task-execution-task-kind")).toBeNull();
        // An unrecognized kind must not steal the place icon either.
        expect(screen.getByTestId("task-execution-kind").getAttribute("data-kind")).toBe("remote");
    });
});

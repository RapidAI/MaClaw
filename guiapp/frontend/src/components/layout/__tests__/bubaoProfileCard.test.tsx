// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { BubaoProfileCard } from "../BubaoProfileCard";
import { normalizeBubaoProfileBriefing, type BubaoProfileBriefing } from "../bubaoProfile";

// 用户画像卡：形态照 MBot 那张 onboarding 卡，但内容是布宝从用户自己的
// 项目里读出来的东西 —— 每一件都写着依据。

function briefing(overrides: Partial<BubaoProfileBriefing> = {}): BubaoProfileBriefing {
    const base = normalizeBubaoProfileBriefing({
        key: "profile-2026-12-10-abcdef",
        greeting: "这台机器上有 2 个项目，最近在动「天气看板」。",
        profile: {
            project_count: 2,
            projects: [{ name: "天气看板", path: "D:/work/weather" }],
            focus: "coding_dev",
            threads: ["go"],
            habits: ["你反复在做同一类活：go（2 个项目都有）", "这几个项目里只有 1 个做出了东西（开了 2 个）"],
            tendency: "你眼下更缺的是把手上这些收尾，不是再开新的。",
        },
        suggestions: [
            { title: "把「天气看板」的部署说明补齐", why: "它最近在动，但产出还没写清", prompt: "在「天气看板」里补一份部署说明。", project_path: "D:/work/weather", project_name: "天气看板" },
            { title: "给「报表工具」补一份 README", why: "它有产出但没有说明", prompt: "在「报表工具」里整理一份 README。", project_path: "D:/work/report", project_name: "报表工具" },
        ],
    });
    return { ...base!, ...overrides };
}

describe("布宝的画像卡", () => {
    it("摆出画像和几件可做的事，每一件都带着依据", () => {
        render(<BubaoProfileCard briefing={briefing()} lang="zh" onPick={vi.fn()} onOther={vi.fn()} onSkip={vi.fn()} />);
        expect(screen.getByTestId("bubao-profile-greeting").textContent).toContain("天气看板");
        expect(screen.getByTestId("bubao-profile-summary").textContent).toContain("coding_dev");
        // 工作习惯要摆出来：用户得看见自己是怎么干活的。
        const habits = screen.getByTestId("bubao-profile-habits");
        expect(habits.textContent).toContain("反复在做同一类活");
        expect(habits.textContent).toContain("只有 1 个做出了东西");
        // 办事倾向：画像推出的方向。
        expect(screen.getByTestId("bubao-profile-tendency").textContent).toContain("收尾");
        const options = screen.getAllByTestId("bubao-profile-option");
        expect(options).toHaveLength(2);
        expect(options[0].textContent).toContain("把「天气看板」的部署说明补齐");
        // 依据不能少：那是这张卡和别的话术的区别。
        expect(options[0].textContent).toContain("产出还没写清");
        cleanup();
    });

    it("点一条就把那一条交出去", () => {
        const onPick = vi.fn();
        render(<BubaoProfileCard briefing={briefing()} lang="zh" onPick={onPick} onOther={vi.fn()} onSkip={vi.fn()} />);
        fireEvent.click(screen.getAllByTestId("bubao-profile-option")[1]);
        expect(onPick).toHaveBeenCalledTimes(1);
        expect(onPick.mock.calls[0][0].title).toBe("给「报表工具」补一份 README");
        expect(onPick.mock.calls[0][0].project_path).toBe("D:/work/report");
        cleanup();
    });

    it("自己写一句也接得住，跳过也是一种答法", () => {
        const onOther = vi.fn();
        const onSkip = vi.fn();
        render(<BubaoProfileCard briefing={briefing()} lang="zh" onPick={vi.fn()} onOther={onOther} onSkip={onSkip} />);
        fireEvent.change(screen.getByTestId("bubao-profile-other"), { target: { value: "把两个项目串起来做一件事" } });
        fireEvent.keyDown(screen.getByTestId("bubao-profile-other"), { key: "Enter" });
        expect(onOther).toHaveBeenCalledWith("把两个项目串起来做一件事");
        fireEvent.click(screen.getByTestId("bubao-profile-skip"));
        expect(onSkip).toHaveBeenCalledTimes(1);
        cleanup();
    });

    it("接下过的那张卡不再摆一次同样的选项", () => {
        const onPick = vi.fn();
        render(
            <BubaoProfileCard
                briefing={briefing({ picked: "把「天气看板」的部署说明补齐" })}
                lang="zh"
                onPick={onPick}
                onOther={vi.fn()}
                onSkip={vi.fn()}
            />,
        );
        expect(screen.getByTestId("bubao-profile-picked").textContent).toContain("把「天气看板」的部署说明补齐");
        const options = screen.getAllByTestId("bubao-profile-option") as HTMLButtonElement[];
        expect(options.every((item) => item.disabled)).toBe(true);
        fireEvent.click(options[0]);
        expect(onPick).not.toHaveBeenCalled();
        cleanup();
    });

    it("今天接下的是上一张卡的那件事：不指着这张卡上没有的标题", () => {
        render(
            <BubaoProfileCard
                briefing={briefing({ picked: "结掉冷了一个月的「中文打砖块 MCP 测试」" })}
                lang="zh"
                onPick={vi.fn()}
                onOther={vi.fn()}
                onSkip={vi.fn()}
            />,
        );
        const done = screen.getByTestId("bubao-profile-picked").textContent || "";
        expect(done).toContain("今天已经接下过一件事");
        expect(done).not.toContain("结掉冷了一个月");
        const options = screen.getAllByTestId("bubao-profile-option") as HTMLButtonElement[];
        expect(options.every((item) => item.disabled)).toBe(true);
        cleanup();
    });

    it("记下了一个目录：只锁那个目录，别的目录、自写和跳过都还在", () => {
        const onPick = vi.fn();
        const onOther = vi.fn();
        render(
            <BubaoProfileCard
                briefing={briefing({
                    picked: "把「天气看板」的部署说明补齐",
                    picked_paths: ["d:/work/weather"],
                })}
                lang="zh"
                onPick={onPick}
                onOther={onOther}
                onSkip={vi.fn()}
            />,
        );
        const options = screen.getAllByTestId("bubao-profile-option") as HTMLButtonElement[];
        expect(options[0].disabled).toBe(true);
        expect(options[1].disabled).toBe(false);
        fireEvent.click(options[0]);
        expect(onPick).not.toHaveBeenCalled();
        fireEvent.click(options[1]);
        expect(onPick).toHaveBeenCalledTimes(1);
        expect(onPick.mock.calls[0][0].project_path).toBe("D:/work/report");
        const input = screen.getByTestId("bubao-profile-other") as HTMLInputElement;
        expect(input.disabled).toBe(false);
        fireEvent.change(input, { target: { value: "把两个项目串起来" } });
        fireEvent.keyDown(input, { key: "Enter" });
        expect(onOther).toHaveBeenCalledWith("把两个项目串起来");
        expect((screen.getByTestId("bubao-profile-skip") as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId("bubao-profile-picked").textContent).toContain(
            "已经接下：把「天气看板」的部署说明补齐",
        );
        cleanup();
    });

    it("自写用过了：编号还在，输入框不再收，跳过还在", () => {
        const onPick = vi.fn();
        const onOther = vi.fn();
        render(
            <BubaoProfileCard
                briefing={briefing({
                    picked: "把两个项目串起来",
                    free_text_used: true,
                })}
                lang="zh"
                onPick={onPick}
                onOther={onOther}
                onSkip={vi.fn()}
            />,
        );
        const options = screen.getAllByTestId("bubao-profile-option") as HTMLButtonElement[];
        expect(options.every((item) => !item.disabled)).toBe(true);
        fireEvent.click(options[0]);
        expect(onPick).toHaveBeenCalledTimes(1);
        const input = screen.getByTestId("bubao-profile-other") as HTMLInputElement;
        expect(input.disabled).toBe(true);
        fireEvent.change(input, { target: { value: "再写一句" } });
        fireEvent.keyDown(input, { key: "Enter" });
        expect(onOther).not.toHaveBeenCalled();
        expect((screen.getByTestId("bubao-profile-skip") as HTMLButtonElement).disabled).toBe(false);
        const done = screen.getByTestId("bubao-profile-picked").textContent || "";
        expect(done).toContain("今天已经接下过一件事");
        expect(done).not.toContain("把两个项目串起来");
        cleanup();
    });

    it("换个方向：同一张卡里切换场景，当前场景高亮", () => {
        const onSwitchClass = vi.fn();
        render(
            <BubaoProfileCard
                briefing={briefing({
                    active_class: "schedule",
                    scenarios: ["schedule", "finish", "content-piece"],
                })}
                lang="zh"
                onPick={vi.fn()}
                onOther={vi.fn()}
                onSkip={vi.fn()}
                onSwitchClass={onSwitchClass}
            />,
        );
        expect(screen.getByTestId("bubao-profile-scenarios").textContent).toContain("换个方向");
        const active = screen.getByTestId("bubao-profile-scenario-schedule") as HTMLButtonElement;
        expect(active.disabled).toBe(true);
        expect(active.getAttribute("aria-pressed")).toBe("true");
        const finish = screen.getByTestId("bubao-profile-scenario-finish") as HTMLButtonElement;
        expect(finish.textContent).toContain("收尾");
        fireEvent.click(finish);
        expect(onSwitchClass).toHaveBeenCalledWith("finish");
        cleanup();
    });

    it("这一类没有合格项目：空场景给提示，不悄悄换回别的类", () => {
        render(
            <BubaoProfileCard
                briefing={briefing({
                    active_class: "schedule",
                    suggestions: [],
                    scenarios: ["schedule", "finish"],
                })}
                lang="zh"
                onPick={vi.fn()}
                onOther={vi.fn()}
                onSkip={vi.fn()}
                onSwitchClass={vi.fn()}
            />,
        );
        expect(screen.getByTestId("bubao-profile-empty-class").textContent).toContain("这一类眼下没有合格项目");
        expect(screen.queryAllByTestId("bubao-profile-option")).toHaveLength(0);
        cleanup();
    });

    it("兜底模板卡：不假装了解用户，点选仍交给父层（只填草稿）", () => {
        const onPick = vi.fn();
        const fallback = normalizeBubaoProfileBriefing({
            key: "profile-2026-12-10-fallback",
            fallback: true,
            source: "template",
            profile: { projects: [] },
            suggestions: [
                { title: "写一篇对外发布稿", why: "", prompt: "用我手头的素材写一篇对外发布稿。", class: "content-piece", origin: "fallback" },
                { title: "整理一份今日新闻简报", why: "", prompt: "把我关心的主题整理成今天的新闻简报。", class: "news-brief", origin: "fallback" },
            ],
        })!;
        render(<BubaoProfileCard briefing={fallback} lang="zh" onPick={onPick} onOther={vi.fn()} onSkip={vi.fn()} />);
        expect(screen.getByTestId("bubao-profile-card").textContent).toContain("还没读到你的项目");
        expect(screen.queryByTestId("bubao-profile-other")).toBeNull();
        expect(screen.queryByTestId("bubao-profile-scenarios")).toBeNull();
        const options = screen.getAllByTestId("bubao-profile-option");
        expect(options[0].textContent).not.toContain("依据：");
        fireEvent.click(options[0]);
        expect(onPick).toHaveBeenCalledTimes(1);
        cleanup();
    });
});

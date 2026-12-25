import { beforeEach, describe, expect, it } from "vitest";
import {
    applyModelDeleteTargetsToPlan,
    attachDeleteTargetsToPlan,
    commitStewardPlan,
    extractDeleteKeyword,
    getStewardTasks,
    matchCatalogDeleteTargets,
    planStewardTurn,
    resetStewardForTests,
    stewardReplyIsComposable,
} from "../bubaoSteward";

describe("bubao batch delete matching and commit", () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it("extracts keyword from Chinese and English batch delete utterances", () => {
        expect(extractDeleteKeyword("删除所有天气相关的任务")).toBe("天气");
        expect(extractDeleteKeyword("删除所有游戏相关任务")).toBe("游戏");
        expect(extractDeleteKeyword("把全部天气任务删掉")).toBe("天气");
        expect(extractDeleteKeyword("清空和贪吃蛇有关的任务")).toBe("贪吃蛇");
        expect(extractDeleteKeyword("把所有天气相关的任务都清除")).toBe("天气");
        expect(extractDeleteKeyword("把全部天气任务都删掉")).toBe("天气");
        expect(extractDeleteKeyword("delete all weather tasks")).toBe("weather");
        expect(extractDeleteKeyword("删除这个任务")).toBe("");
    });

    it("classifies clear/remove batch task utterances as delete instead of create_task", () => {
        const catalog = [
            { name: "上海天气", project_path: "C:/tasks/sh-weather" },
            { name: "优化大论文标题，体现研究点及整体关系。", project_path: "C:/tasks/thesis-1" },
        ];
        const plan = planStewardTurn("把所有天气相关的任务都清除", [], [], "zh");
        expect(plan.kind).toBe("delete");
        attachDeleteTargetsToPlan(plan, catalog, "zh");
        expect(plan.deleteKeyword).toBe("天气");
        expect(plan.deleteTargets?.map((item) => item.name)).toEqual(["上海天气"]);
    });

    it("does not hijack normal clear/remove tasks that are not about task records", () => {
        expect(planStewardTurn("帮我把图片里的水印去掉", [], [], "zh").kind).toBe("create_task");
        expect(planStewardTurn("清除浏览器缓存", [], [], "zh").kind).toBe("create_task");
        expect(planStewardTurn("clear form validation errors", [], [], "en").kind).toBe("create_task");
    });

    it("matches all matching catalog records and asks confirmation with count and preview", () => {
        const catalog = [
            { name: "上海天气", project_path: "C:/tasks/sh-weather" },
            { name: "北京天气，生成word", project_path: "C:/tasks/bj-word" },
            { name: "写一段致辞", project_path: "C:/tasks/speech" },
            { name: "北京天气，生成pdf", project_path: "C:/tasks/bj-pdf" },
        ];
        const { keyword, targets } = matchCatalogDeleteTargets("删除所有天气相关的任务", catalog);
        expect(keyword).toBe("天气");
        expect(targets).toHaveLength(3);

        const plan = planStewardTurn("删除所有天气相关的任务", [], [], "zh");
        attachDeleteTargetsToPlan(plan, catalog, "zh");
        expect(plan.needsConfirm).toBe(true);
        expect(plan.deleteTargets).toHaveLength(3);
        expect(plan.confirmQuestion).toContain("3 件");
        expect(plan.confirmQuestion).toContain("上海天气");

        // 确认提交后绝不能把「删除所有天气相关的任务」本身建成板面行。
        const res = commitStewardPlan(plan, { confirmed: true });
        expect(res.effects).toEqual(["delete"]);
        expect(res.task).toBeNull();
        expect(getStewardTasks()).toHaveLength(0);
    });

    it("reports no match without confirmation and creates no board row", () => {
        const catalog = [{ name: "写一段致辞", project_path: "C:/tasks/speech" }];
        const plan = planStewardTurn("删除所有火星相关的任务", [], [], "zh");
        attachDeleteTargetsToPlan(plan, catalog, "zh");
        expect(plan.needsConfirm).toBe(false);
        expect(plan.deleteTargets).toEqual([]);
        expect(plan.reply).toContain("没有找到");

        const res = commitStewardPlan(plan, { confirmed: true });
        expect(res.effects).toEqual([]);
        expect(res.task).toBeNull();
        expect(getStewardTasks()).toHaveLength(0);
    });

    it("does not match parent path segments like maclaw or tasks", () => {
        const catalog = [
            { name: "写一段致辞", project_path: "C:/Users/me/.maclaw/data/tasks/speech-1" },
            { name: "重构登录页", project_path: "C:/Users/me/.maclaw/data/tasks/login-2" },
        ];
        expect(matchCatalogDeleteTargets("删除所有 maclaw 相关的任务", catalog).targets).toHaveLength(0);
        expect(matchCatalogDeleteTargets("删除所有 data 相关的任务", catalog).targets).toHaveLength(0);
    });

    it("never lets composeReply rewrite task-management truth replies", () => {
        for (const kind of ["delete", "pause", "resume", "command", "improve"] as const) {
            const plan = planStewardTurn("测试管理指令", [], [], "zh", kind);
            expect(stewardReplyIsComposable(plan)).toBe(false);
        }
        const createPlan = planStewardTurn("写一份周报", [], [], "zh", "create_task");
        expect(stewardReplyIsComposable(createPlan)).toBe(true);
    });

    it("renders model note cleanly and never stuffs explanation sentences into quoted keyword", () => {
        const plan1 = planStewardTurn("帮我删除一些空任务（没有聊天记录的任务）", [], [], "zh");
        applyModelDeleteTargetsToPlan(plan1, [], "", "zh", "当前没有空的任务记录。");
        expect(plan1.needsConfirm).toBe(false);
        expect(plan1.reply).toBe("当前没有空的任务记录，什么也没删。");
        expect(plan1.reply).not.toContain("「");

        const plan2 = planStewardTurn("帮我删除一些空任务（没有聊天记录的任务）", [], [], "zh");
        applyModelDeleteTargetsToPlan(
            plan2,
            [],
            "无法从任务列表中识别'空任务'，因为列表中只提供了任务ID和名称，缺少聊天记录或状态数据。",
            "zh",
        );
        expect(plan2.needsConfirm).toBe(false);
        expect(plan2.reply).not.toContain("和「无法");
        expect(plan2.reply).toContain("什么也没删");
    });
});

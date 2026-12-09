import { describe, expect, it, beforeEach } from "vitest";
import {
    attachStewardTaskModel,
    bubaoTaskModelOptions,
    commitStewardPlan,
    getStewardTasks,
    resetStewardForTests,
    type StewardPlan,
} from "../bubaoSteward";

// 布宝按任务选模型：挑得到就照着挑，挑不到就回落并且说清楚。
//
// 这一层是纯函数：谁能被挑、挑到的是什么模型、回落时带不带标记 ——
// 都在这里说了算，不靠界面自己猜。

function createTaskPlan(): StewardPlan {
    return {
        kind: "create_task",
        needsConfirm: false,
        goal: "写海报",
        hostAuthored: false,
        reply: "",
        mode: "chat",
        location: "",
        place: "local",
        name: "写海报",
    };
}

describe("布宝按任务选模型", () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it("只摆出连通过的、加上当前在用的那个", () => {
        const options = bubaoTaskModelOptions([
            { name: "测过的", model: "m1", connection_test_passed: true },
            { name: "没测过的", model: "m2" },
            { name: "当前在用的", model: "m3" },
        ], "当前在用的");
        expect(options.map((option) => option.name)).toEqual(["测过的", "当前在用的"]);
    });

    it("官方服务永远摆出来，模型是那几档", () => {
        const options = bubaoTaskModelOptions([
            { name: "MaClaw官方", model: "auto", is_hub_service: true },
        ], "");
        expect(options).toHaveLength(1);
        expect(options[0].official).toBe(true);
        expect(options[0].models).toContain("auto");
        expect(options[0].models).toContain("high");
    });

    it("一个模型都没有的服务商不摆出来", () => {
        const options = bubaoTaskModelOptions([
            { name: "空的", connection_test_passed: true },
        ], "");
        expect(options).toEqual([]);
    });

    it("清单读不出来就是没有可选", () => {
        expect(bubaoTaskModelOptions(undefined, "")).toEqual([]);
        expect(bubaoTaskModelOptions(null, "")).toEqual([]);
    });

    it("回落要带上标记：板面得能说清没照办", () => {
        const { task } = commitStewardPlan(createTaskPlan(), { confirmed: true });
        expect(task).toBeTruthy();
        attachStewardTaskModel(
            task!.id,
            "MaClaw官方",
            "auto",
            "DeepSeek",
            "deepseek-reasoner",
            true,
            "没有找到可用的服务商",
        );
        const row = getStewardTasks().find((item) => item.id === task!.id);
        expect(row?.model).toBe("auto");
        expect(row?.provider).toBe("MaClaw官方");
        expect(row?.providerRequested).toBe("DeepSeek");
        expect(row?.modelFellBack).toBe(true);
        expect(row?.modelFellBackReason).toContain("服务商");
    });

    it("没挑过的活不留模型痕迹", () => {
        const { task } = commitStewardPlan(createTaskPlan(), { confirmed: true });
        attachStewardTaskModel(task!.id, "", "", "", "");
        const row = getStewardTasks().find((item) => item.id === task!.id);
        expect(row?.model).toBeUndefined();
        expect(row?.modelFellBack).toBeUndefined();
    });
});

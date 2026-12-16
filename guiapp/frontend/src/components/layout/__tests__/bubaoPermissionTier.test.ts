import { describe, expect, it, beforeEach } from "vitest";
import {
    attachStewardTaskPermission,
    commitStewardPlan,
    getStewardTasks,
    resetStewardForTests,
    stewardPermissionLabel,
    stewardProgressReplyFromView,
    type StewardPlan,
} from "../bubaoSteward";

// P0-3 3B：任务派发时的授权档位快照展示。
// 板面与进度视图都显示任务实际生效的档位；远端任务显示「由远端决定」，
// 绝不把本地「始终授权」当成远端免确认。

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

describe("布宝任务授权档位展示", () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it("把四种档位和远端边界说成人话", () => {
        expect(stewardPermissionLabel({ mode: "full", source: "workbench", enforced: true }, "zh")).toBe("始终授权");
        expect(stewardPermissionLabel({ mode: "workspace", source: "workbench", enforced: true }, "zh")).toBe("智能授权");
        expect(stewardPermissionLabel({ mode: "request", source: "workbench", enforced: true }, "zh")).toBe("主动询问");
        expect(stewardPermissionLabel({ source: "fallback", enforced: true }, "zh")).toBe("跟随全局");
        expect(stewardPermissionLabel({ source: "remote", enforced: false }, "zh")).toBe("由远端决定");
        expect(stewardPermissionLabel(undefined, "zh")).toBe("");
    });

    it("派发结果把档位快照挂到板面任务行上", () => {
        const { task } = commitStewardPlan(createTaskPlan(), { confirmed: true });
        expect(task).toBeTruthy();
        attachStewardTaskPermission(task!.id, { mode: "full", source: "workbench", enforced: true });
        const row = getStewardTasks().find((item) => item.id === task!.id);
        expect(row?.permission?.mode).toBe("full");
        // 缺字段 / 空对象不覆盖，也不制造痕迹。
        attachStewardTaskPermission(task!.id, null);
        attachStewardTaskPermission(task!.id, {});
        expect(getStewardTasks().find((item) => item.id === task!.id)?.permission?.mode).toBe("full");
    });

    it("进度答复带出任务实际生效的授权档位", () => {
        const text = stewardProgressReplyFromView({
            name: "写海报",
            status: "running",
            current: { kind: "step_running", text: "第 2/4 步：生成图表" },
            elapsed_seconds: 120,
            permission: { mode: "full", source: "workbench", enforced: true },
        }, "写海报", "zh", "进展如何");
        expect(text).toContain("授权：始终授权");
    });

    it("远端任务在进度答复里说「由远端决定」", () => {
        const text = stewardProgressReplyFromView({
            name: "云端海报",
            status: "completed",
            text: "做好了",
            location: "cloud",
            permission: { source: "remote", enforced: false },
        }, "云端海报", "zh", "进展如何");
        expect(text).toContain("授权：由远端决定");
        expect(text).not.toContain("始终授权");
    });
});

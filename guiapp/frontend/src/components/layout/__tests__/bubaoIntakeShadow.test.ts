import { beforeEach, describe, expect, it, vi } from "vitest";

const record = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
    BubaoRecordIntakeShadow: (...args: unknown[]) => record(...args),
}));

import {
    bubaoIntakeShadowBindingAvailable,
    bubaoIntakeShadowPrevText,
    bubaoIntakeShadowRunningTasks,
    recordBubaoIntakeShadow,
} from "../bubaoIntakeShadow";

describe("bubaoIntakeShadow", () => {
    beforeEach(() => {
        record.mockReset();
    });

    it("reports availability when the binding exists", () => {
        expect(bubaoIntakeShadowBindingAvailable()).toBe(true);
    });

    it("picks the previous user line and never the current one", () => {
        const messages = [
            { id: 1, role: "user", text: "第一句" },
            { id: 2, role: "assistant", text: "好" },
            { id: 3, role: "user", text: "第二句" },
        ] as never[];
        expect(bubaoIntakeShadowPrevText(messages, "第二句")).toBe("第一句");
        expect(bubaoIntakeShadowPrevText(messages, "第三句")).toBe("第二句");
        expect(bubaoIntakeShadowPrevText([], "第一句")).toBe("");
        const repeated = [
            { id: 1, role: "user", text: "继续" },
            { id: 2, role: "assistant", text: "好" },
            { id: 3, role: "user", text: "继续" },
        ] as never[];
        expect(bubaoIntakeShadowPrevText(repeated, "继续")).toBe("继续");
    });

    it("keeps only running board rows as head state", () => {
        const tasks = [
            { id: "st-1", name: "写报告", goal: "写一份周报", status: "进行中", projectPath: "D:/proj" },
            { id: "st-2", name: "已完成", goal: "做完了", status: "已完成", projectPath: "" },
            { id: "st-3", name: "暂停", goal: "暂停的活", status: "已暂停", projectPath: "" },
            { id: "st-4", name: "实时", goal: "清单里在跑", status: "待处理", projectPath: "D:/live" },
        ] as never[];
        expect(bubaoIntakeShadowRunningTasks(tasks, ["D:/live"])).toEqual([
            { id: "st-1", text: "写一份周报" },
            { id: "st-4", text: "清单里在跑" },
        ]);
    });

    it("forwards one shadow record with plan kind and target id", () => {
        record.mockResolvedValueOnce(undefined);
        recordBubaoIntakeShadow({
            text: " 顺便加一页 ",
            prev: "整理数据",
            plan: { kind: "improve", deleteTargetId: "st-9" },
            tasks: [{ id: "st-1", text: "整理" }],
        });
        expect(record).toHaveBeenCalledTimes(1);
        const req = record.mock.calls[0][0];
        expect(req.text).toBe("顺便加一页");
        expect(req.kind).toBe("improve");
        expect(req.target_id).toBe("st-9");
        expect(req.prev).toBe("整理数据");
        expect(req.tasks).toEqual([{ id: "st-1", text: "整理" }]);
        expect(String(req.request_id)).toMatch(/^bubao-/);
    });

    it("skips empty text and swallows binding failures", async () => {
        recordBubaoIntakeShadow({ text: "   ", plan: { kind: "status_query" } });
        expect(record).not.toHaveBeenCalled();
        record.mockRejectedValueOnce(new Error("boom"));
        expect(() => recordBubaoIntakeShadow({ text: "看下进度", kind: "status_query" })).not.toThrow();
        await Promise.resolve();
    });
});

import { describe, expect, it } from "vitest";
import {
    groupRowsIntoKanban,
    kanbanColumnForStatus,
    steerKindLabel,
    steerTicketStatusLabel,
} from "../bubaoOrchestration";

describe("bubaoOrchestration helpers", () => {
    it("maps status labels into five kanban columns", () => {
        expect(kanbanColumnForStatus("排队中")).toBe("queued");
        expect(kanbanColumnForStatus("进行中")).toBe("running");
        expect(kanbanColumnForStatus("需要处理")).toBe("waiting");
        expect(kanbanColumnForStatus("待验收")).toBe("review");
        expect(kanbanColumnForStatus("已完成")).toBe("settled");
        expect(kanbanColumnForStatus("已取消")).toBe("settled");
    });

    it("groups rows accurately into kanban columns", () => {
        const grouped = groupRowsIntoKanban([
            { id: "1", projectPath: "bubao-queue-1", name: "排队活", status: "排队中" },
            { id: "2", projectPath: "C:/tasks/a", name: "运行活", status: "进行中" },
            { id: "3", projectPath: "C:/tasks/b", name: "审批活", status: "需要处理" },
            { id: "4", projectPath: "C:/tasks/c", name: "完成活", status: "已完成" },
        ]);
        expect(grouped.queued).toHaveLength(1);
        expect(grouped.running).toHaveLength(1);
        expect(grouped.waiting).toHaveLength(1);
        expect(grouped.settled).toHaveLength(1);
        expect(grouped.review).toHaveLength(0);
    });

    it("formats steer kind and consumption receipts into human copy", () => {
        expect(steerKindLabel("append")).toBe("追加需求");
        expect(steerKindLabel("redirect")).toBe("方向纠偏");
        expect(steerKindLabel("preempt")).toBe("紧急抢占");
        expect(steerKindLabel("next_round")).toBe("下一轮排队");

        expect(steerTicketStatusLabel({ status: "consumed", iteration: 4 })).toBe("已在第 4 步消费");
        expect(steerTicketStatusLabel({ status: "unconsumed" })).toBe("本轮结束未消费");
        expect(steerTicketStatusLabel({ status: "sent_mbot" })).toBe("已投递 MBot（下一轮生效）");
        expect(steerTicketStatusLabel({ status: "queued" })).toBe("已排队等待消费");
    });
});

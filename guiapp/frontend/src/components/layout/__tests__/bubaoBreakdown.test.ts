import { describe, expect, it, beforeEach } from "vitest";
import {
    attachStewardTaskGroup,
    commitStewardPlan,
    getStewardTasks,
    resetStewardForTests,
    stewardBreakdownQuestion,
    stewardBreakdownReply,
    stewardPiecePrompt,
    type StewardPlan,
    type StewardSubtask,
} from "../bubaoSteward";

// 布宝拆解：一句交待拆成几件。宿主句要点名那件事，拆出来的每一件要说得
// 清自己是谁 —— 这一层是这些话的来源。

const pieces: StewardSubtask[] = [
    { name: "做 PPT", goal: "把材料扩写成 PPT", deliverable: "PPT", parallel: true },
    { name: "做海报", goal: "把材料扩写成海报", deliverable: "海报", parallel: true },
];

function plan(): StewardPlan {
    return {
        kind: "create_task",
        needsConfirm: false,
        goal: "把附件扩写并出 PPT、海报",
        hostAuthored: false,
        reply: "",
        mode: "chat",
        location: "",
        place: "local",
        name: "把附件扩写并出 PPT、海报",
    };
}

describe("布宝拆解", () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it("宿主句点名那件事，不说「这件事」", () => {
        const reply = stewardBreakdownReply("把附件扩写并出 PPT、海报", pieces, "zh");
        expect(reply).toContain("把附件扩写并出 PPT、海报");
        expect(reply).toContain("做 PPT");
        expect(reply).toContain("做海报");
        expect(reply).not.toContain("这件事");
    });

    it("确认门问的是一句人话，件件都在", () => {
        const question = stewardBreakdownQuestion("把附件扩写并出 PPT、海报", pieces, "zh");
        expect(question).toContain("把附件扩写并出 PPT、海报");
        expect(question).toContain("做 PPT");
        expect(question).toContain("做海报");
        expect(question).toContain("？");
    });

    it("每一件都带着共享的那份事实", () => {
        const prompt = stewardPiecePrompt(pieces[1], "把附件扩写并出 PPT、海报", "zh");
        expect(prompt).toContain("把附件扩写并出 PPT、海报");
        expect(prompt).toContain("把材料扩写成海报");
        expect(prompt).toContain("海报");
    });

    it("板面上这几件归到同一个交待下面", () => {
        const { task } = commitStewardPlan(plan(), { confirmed: true });
        attachStewardTaskGroup(task!.id, "把附件扩写并出 PPT、海报", "海报");
        const row = getStewardTasks().find((item) => item.id === task!.id);
        expect(row?.groupName).toBe("把附件扩写并出 PPT、海报");
        expect(row?.deliverable).toBe("海报");
    });
});

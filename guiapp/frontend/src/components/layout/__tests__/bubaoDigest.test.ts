import { beforeEach, describe, expect, it } from "vitest";
import {
    planStewardTurn,
    resetStewardForTests,
    stewardDigestAction,
    stewardDigestRequested,
} from "../bubaoSteward";

// 每天一次主动汇总：一句「每天给我汇总一次」就是一件完整的交待。
//
// 规矩有三条：认得出这是汇总（不是「每天整理周报」那种写稿活）、没给
// 点子就用默认时段（不多问一趟）、用户自己说了点子就不许被默认盖掉。

describe("每天一次汇总", () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it("「每天给我汇总一次」是汇总排期，「每天整理周报」不是", () => {
        expect(stewardDigestRequested("每天给我汇总一次")).toBe(true);
        expect(stewardDigestRequested("每天汇总一下我交待的活")).toBe(true);
        expect(stewardDigestRequested("每天整理周报")).toBe(false);
        expect(stewardDigestRequested("每周汇总一次")).toBe(false);
        expect(stewardDigestRequested("")).toBe(false);
    });

    it("没给点子就用默认时段，不多问一趟", () => {
        const plan = planStewardTurn("每天给我汇总一次");
        expect(plan.kind).toBe("schedule");
        expect(plan.hour).toBe(8);
        expect(plan.minute).toBe(30);
        expect(plan.scheduleAction || "").toContain("每天给我汇总一次");
    });

    it("用户说了点子就照用户的来", () => {
        const plan = planStewardTurn("每天 9:30 汇总一次");
        expect(plan.kind).toBe("schedule");
        expect(plan.hour).toBe(9);
        expect(plan.minute).toBe(30);
    });

    it("说了中文点子也不被默认时段悄悄盖掉", () => {
        // 九点读不出来：这句仍然要问时间，不能偷偷排到 8:30。
        const plan = planStewardTurn("每天早上九点给我汇总");
        expect(plan.hour).toBeUndefined();
        expect(plan.scheduleAction).toBeUndefined();
    });

    it("汇总的交待要说真实状态，不许套话", () => {
        const action = stewardDigestAction("每天给我汇总一次", "zh");
        expect(action).toContain("每天给我汇总一次");
        expect(action).toContain("真实状态");
    });
});

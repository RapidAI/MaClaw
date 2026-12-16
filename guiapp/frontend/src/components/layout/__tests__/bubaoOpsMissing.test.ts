import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("../../../../wailsjs/go/main/App", () => ({}));

import { bubaoOpsBindingAvailable, bubaoOpsConfirm, bubaoOpsTurn } from "../bubaoOps";

// 老版本宿主或测试替身没有导出运维绑定时：必须安全回退，不能抛错。
describe("bubaoOps missing bindings", () => {
    afterEach(() => {
        vi.restoreAllMocks();
    });

    it("reports unavailable and returns null without calling anything", async () => {
        expect(bubaoOpsBindingAvailable()).toBe(false);
        expect(await bubaoOpsTurn("改字体", "zh")).toBeNull();
        expect(await bubaoOpsConfirm("ops-token")).toBeNull();
    });
});

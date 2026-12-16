import { describe, expect, it, vi } from "vitest";

const opsTurn = vi.fn();
const opsConfirm = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
    BubaoOpsTurn: (...args: unknown[]) => opsTurn(...args),
    BubaoOpsConfirm: (...args: unknown[]) => opsConfirm(...args),
}));

import {
    bubaoOpsBindingAvailable,
    bubaoOpsConfirm,
    bubaoOpsDisplayReply,
    bubaoOpsTurn,
} from "../bubaoOps";

describe("bubaoOps bindings", () => {
    it("reports availability when both exports exist", () => {
        expect(bubaoOpsBindingAvailable()).toBe(true);
    });

    it("forwards the turn request with text and lang", async () => {
        opsTurn.mockResolvedValueOnce({ handled: true, status: "done", reply: "改好了。" });
        const result = await bubaoOpsTurn("把启动弹窗关掉", "zh");
        expect(opsTurn).toHaveBeenCalledWith({ text: "把启动弹窗关掉", lang: "zh" });
        expect(result?.reply).toBe("改好了。");
    });

    it("returns null instead of throwing when the binding fails", async () => {
        const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
        opsTurn.mockRejectedValueOnce(new Error("boom"));
        expect(await bubaoOpsTurn("改字体", "zh")).toBeNull();
        warn.mockRestore();
    });

    it("forwards the confirmation token", async () => {
        opsConfirm.mockResolvedValueOnce({ status: "done", reply: "照你点头的办了：配置改好了。" });
        const result = await bubaoOpsConfirm("ops-token-1");
        expect(opsConfirm).toHaveBeenCalledWith("ops-token-1");
        expect(result?.status).toBe("done");
    });

    it("prefers the ops reply and falls back to the host wording", () => {
        expect(bubaoOpsDisplayReply({ reply: "设置改好了" }, "配置交给任务去调")).toBe("设置改好了");
        expect(bubaoOpsDisplayReply({ reply: "  " }, "配置交给任务去调")).toBe("配置交给任务去调");
        expect(bubaoOpsDisplayReply(null, "配置交给任务去调")).toBe("配置交给任务去调");
    });
});

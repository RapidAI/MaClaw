import { describe, expect, it } from "vitest";
import { CODING_PLAN_DOCUMENT_PATH, codingPlanDocumentFile } from "../codingPlanDocument";

describe("codingPlanDocumentFile", () => {
    it("builds a virtual markdown document with a localized heading and plan body", () => {
        const file = codingPlanDocumentFile({
            markdown: "**目标**: 开发登录页\n\n### T1: 搭页面骨架",
            projectPath: "D:/repo",
            lang: "zh-Hans",
            updatedAt: 42,
        });

        expect(file.filePath).toBe(CODING_PLAN_DOCUMENT_PATH);
        expect(file.filePath).toBe("coding-plans/plan.md");
        expect(file.fileName).toBe("plan.md");
        expect(file.language).toBe("markdown");
        expect(file.opType).toBe("read");
        expect(file.planDocument).toBe(true);
        expect(file.absPath).toBeUndefined();
        expect(file.projectPath).toBe("D:/repo");
        expect(file.updatedAt).toBe(42);
        expect(file.content.startsWith("# 执行计划\n\n")).toBe(true);
        expect(file.content).toContain("### T1: 搭页面骨架");
    });

    it("does not add a heading when the plan markdown already opens with one", () => {
        const file = codingPlanDocumentFile({ markdown: "# 我的方案\n\n### T1: 开工", lang: "en" });
        expect(file.content).toBe("# 我的方案\n\n### T1: 开工");
    });

    it("localizes the heading for English and Traditional Chinese", () => {
        expect(codingPlanDocumentFile({ markdown: "T1", lang: "en" }).content.startsWith("# Execution plan\n\n")).toBe(true);
        expect(codingPlanDocumentFile({ markdown: "T1", lang: "zh-Hant" }).content.startsWith("# 執行計畫\n\n")).toBe(true);
    });
});

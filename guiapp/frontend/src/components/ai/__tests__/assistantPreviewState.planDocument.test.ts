// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { readStoredAssistantPreviewState } from "../assistantPreviewState";

const KEY = "ai_assistant_preview_state_v1";

const workflow = {
    active: false,
    splitMode: false,
    splitRatio: 0.6,
    workflowType: "",
    currentPhaseID: "",
    latestDocumentPhaseID: "",
    phaseDocuments: [],
    gateResults: [],
    phases: [],
    suggestMaximize: false,
    suggestMaximizeType: "",
    awaitingForm: false,
    transientText: "",
    workingDir: "",
    workflowID: "",
    docUpdatePhaseIDs: [],
};

function previewFile(filePath: string, extra: Record<string, unknown> = {}) {
    return {
        filePath,
        fileName: filePath.split("/").pop() || filePath,
        content: "# content",
        opType: "read",
        language: "markdown",
        updatedAt: 1,
        ...extra,
    };
}

describe("assistant preview state plan document restore", () => {
    afterEach(() => localStorage.clear());

    it("drops the virtual plan document and repairs the selection lists", () => {
        localStorage.setItem(KEY, JSON.stringify({
            ownerTabId: "proj-1",
            ownerProjectPath: "D:/repo",
            previewMode: "code",
            workflow,
            code: {
                active: true,
                files: [
                    ["coding-plans/plan.md", previewFile("coding-plans/plan.md", { projectPath: "D:/repo", planDocument: true })],
                    ["src/a.ts", previewFile("src/a.ts", { language: "typescript", projectPath: "D:/repo" })],
                ],
                activeFilePath: "coding-plans/plan.md",
                sessionID: "",
                sessionActive: false,
                userClosed: false,
                pinnedPaths: ["coding-plans/plan.md", "src/a.ts"],
                mruOrder: ["coding-plans/plan.md", "src/a.ts"],
            },
        }));

        const restored = readStoredAssistantPreviewState();
        expect(restored).toBeTruthy();
        expect(restored!.code.files.has("coding-plans/plan.md")).toBe(false);
        expect(restored!.code.files.has("src/a.ts")).toBe(true);
        expect(restored!.code.activeFilePath).toBe("src/a.ts");
        expect(restored!.code.pinnedPaths).toEqual(["src/a.ts"]);
        expect(restored!.code.mruOrder).toEqual(["src/a.ts"]);
    });

    it("clears the active file when the plan document was the only restored tab", () => {
        localStorage.setItem(KEY, JSON.stringify({
            ownerTabId: "proj-2",
            ownerProjectPath: "D:/repo",
            previewMode: "code",
            workflow,
            code: {
                active: true,
                files: [
                    ["coding-plans/plan.md", previewFile("coding-plans/plan.md", { projectPath: "D:/repo", planDocument: true })],
                ],
                activeFilePath: "coding-plans/plan.md",
                sessionID: "",
                sessionActive: false,
                userClosed: false,
                pinnedPaths: ["coding-plans/plan.md"],
                mruOrder: ["coding-plans/plan.md"],
            },
        }));

        const restored = readStoredAssistantPreviewState();
        expect(restored!.code.files.size).toBe(0);
        expect(restored!.code.activeFilePath).toBe("");
        expect(restored!.code.pinnedPaths).toEqual([]);
        expect(restored!.code.mruOrder).toEqual([]);
    });
});

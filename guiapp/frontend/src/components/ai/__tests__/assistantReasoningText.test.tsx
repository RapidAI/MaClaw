import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AssistantReasoningPanel } from "../AssistantReasoningPanel";
import { AssistantReasoningText } from "../AssistantReasoningText";
import { REASONING_DISPLAY_MAX_CHARS } from "../assistantReasoningBody";
import type { Theme } from "../aiAssistantPanelTheme";

const theme: Theme = {
    bg: "#fff",
    titleBarBg: "#f0f0f0",
    titleBarBorder: "#ddd",
    titleText: "#333",
    text: "#222",
    textMuted: "#888",
    inputBarBg: "#fff",
    inputBarBorder: "#6366f1",
    inputText: "#222",
    codeBg: "#f5f5f5",
    codeText: "#b5314a",
    codeBlockBg: "#f5f5f5",
    codeBlockBorder: "#ddd",
    codeBlockLang: "#888",
    borderLeft: "#6366f1",
    responseBorderLeft: "#22c55e",
    headingColor: "#111",
    linkColor: "#2563eb",
    pathColor: "#4ade80",
    promptColor: "#6366f1",
    userColor: "#2563eb",
    divider: "#e5e7eb",
    fieldBg: "#f9fafb",
    fieldBorder: "#d1d5db",
    fieldLabel: "#555",
    errorText: "#dc2626",
    errorBg: "#fef2f2",
    errorBorder: "#fecaca",
    emptyHint: "#888",
    boldColor: "#111",
    italicColor: "#555",
    bulletColor: "#6366f1",
    quoteBorder: "#d1d5db",
    quoteText: "#555",
    btnColor: "#6366f1",
    btnBorder: "#6366f1",
    actionBtnColor: "#6366f1",
    closeBtnColor: "#dc2626",
    sendBtnColor: "#6366f1",
    sendBtnBorder: "#6366f1",
    sendBtnBg: "#6366f1",
} as Theme;

function renderThought(text: string, id = "thought-1") {
    return render(
        <AssistantReasoningPanel label="思考过程" theme={theme}>
            <AssistantReasoningText id={id} text={text} theme={theme} />
        </AssistantReasoningPanel>,
    );
}

describe("AssistantReasoningText", () => {
    it("keeps the paragraphs of a thought apart", () => {
        renderThought("先确认入口文件的位置。\n\n再决定改动范围。");
        const body = screen.getByTestId("assistant-reasoning-body");
        // Each paragraph is its own line element. A raw string would collapse
        // the break and leave one leaf holding both sentences.
        const leaves = Array.from(body.querySelectorAll("div")).filter((node) => node.children.length === 0);
        expect(leaves.length).toBe(2);
        expect(leaves[0].textContent).toContain("先确认入口文件的位置。");
        expect(leaves[1].textContent).toContain("再决定改动范围。");
        expect(leaves[0].textContent).not.toContain("再决定改动范围。");
    });

    it("renders a fenced code block instead of its source", () => {
        renderThought("跑一下基线：\n\n\`\`\`bash\ngo test ./...\n\`\`\`");
        const body = screen.getByTestId("assistant-reasoning-body");
        expect(body.querySelectorAll("pre").length).toBe(1);
        expect(body.textContent).toContain("go test ./...");
        expect(body.textContent).not.toContain("\`\`\`bash");
    });

    it("keeps the head and the tail of an over-long thought and drops the middle", () => {
        const head = "【开头】先确认需求。";
        const tail = "【结尾】改完了。";
        const long = head + "中间的过程内容。".repeat(4000) + tail;
        expect(long.length).toBeGreaterThan(REASONING_DISPLAY_MAX_CHARS);
        renderThought(long, "thought-long");
        const body = screen.getByTestId("assistant-reasoning-body");
        expect(body.textContent).toContain("【开头】先确认需求。");
        expect(body.textContent).toContain("【结尾】改完了。");
        expect(body.textContent?.length).toBeLessThan(long.length / 2);
    });

    it("draws no body for a blank thought", () => {
        renderThought("   ", "thought-blank");
        expect(screen.queryByTestId("assistant-reasoning-body")).toBeNull();
    });
});

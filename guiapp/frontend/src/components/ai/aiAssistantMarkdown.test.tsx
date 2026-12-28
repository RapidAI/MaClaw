// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
    assistantMessageHasVisibleBody,
    buildAssistantReplyCopyText,
    codingTimelineThoughtStep,
    copyTextToClipboard,
    renderCodingAgentThinkingTimelineItem,
    reasoningTrailMarkdownOptions,
    renderContentWithCodeBlocks,
    renderInlineMarkdown,
    renderMessage,
} from "./aiAssistantMarkdown";
import { ChatBubblesProvider } from "./ChatBubbleFrame";
import type { ChatMessage } from "./useAIAssistant";
import { renderScreenshotPreview } from "./aiAssistantMarkdownMedia";
import { normalizeInlineListMarkers } from "./aiAssistantMarkdownNormalize";
import { MarkdownImagePreviewProvider } from "./markdownMedia";
import { BrowserOpenURL } from "../../../wailsjs/runtime";
import { darkTheme, lightTheme } from "./aiAssistantPanelTheme";

function cssRgb(hex: string): string {
    const h = hex.replace("#", "");
    return `rgb(${Number.parseInt(h.slice(0, 2), 16)}, ${Number.parseInt(h.slice(2, 4), 16)}, ${Number.parseInt(h.slice(4, 6), 16)})`;
}

// Minimal JPEG stream with a 1x1 SOF0 frame. The renderer only needs header
// validation before assigning a data URL to img.src; browser image loading is
// outside jsdom's scope.
const safeKBImageJPEG = "/9j/2wCEAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDIBCQkJDAsMGA0NGDIhHCEyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMv/AABEIAAEAAQMBIgACEQEDEQH/xAGiAAABBQEBAQEBAQAAAAAAAAAAAQIDBAUGBwgJCgsQAAIBAwMCBAMFBQQEAAABfQECAwAEEQUSITFBBhNRYQcicRQygZGhCCNCscEVUtHwJDNicoIJChYXGBkaJSYnKCkqNDU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6g4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2drh4uPk5ebn6Onq8fLz9PX29/j5+gEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoLEQACAQIEBAMEBwUEBAABAncAAQIDEQQFITEGEkFRB2FxEyIygQgUQpGhscEJIzNS8BVictEKFiQ04SXxFxgZGiYnKCkqNTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqCg4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2dri4+Tl5ufo6ery8/T19vf4+fr/2gAMAwEAAhEDEQA/AOLooor5k/cT/9k=";

const { openFileOrShowInFolderMock, showItemInFolderMock, knowledgeOpenImageAssetMock, attachmentPreviewDataURLMock, attachmentFullDataURLMock, attachmentOpeningPreviewMock, importMobileDocumentFromPathMock, exportTaskResultFileMock, exportLatexSourceBundleMock } = vi.hoisted(() => ({
    openFileOrShowInFolderMock: vi.fn(async () => undefined),
    showItemInFolderMock: vi.fn(async () => undefined),
    knowledgeOpenImageAssetMock: vi.fn(async () => undefined),
    attachmentPreviewDataURLMock: vi.fn(async () => "data:image/png;base64,HOSTTHUMB"),
    attachmentFullDataURLMock: vi.fn(async () => "data:image/png;base64,HOSTFULL"),
    attachmentOpeningPreviewMock: vi.fn(async () => ({
        kind: "pdf",
        preview_url: "/maclaw-preview/v1/file?t=0123456789abcdef0123456789abcdef",
        pages: [
            { index: 1, text: "封面", width: 595, height: 842 },
            { index: 2, text: "正文", width: 595, height: 842 },
        ],
    })),
    importMobileDocumentFromPathMock: vi.fn(async (_path: string): Promise<{ id: string; duplicate?: boolean }> => ({ id: "draft-1" })),
    exportTaskResultFileMock: vi.fn(async () => "D:\\export\\copy.docx"),
    exportLatexSourceBundleMock: vi.fn(async () => "D:\\export\\paper-source.zip"),
}));

vi.mock("../../../wailsjs/go/main/App", () => ({
    OpenFileOrShowInFolder: openFileOrShowInFolderMock,
    ShowItemInFolder: showItemInFolderMock,
    KnowledgeOpenImageAsset: knowledgeOpenImageAssetMock,
    AIAssistantAttachmentPreviewDataURL: attachmentPreviewDataURLMock,
    AIAssistantAttachmentFullDataURL: attachmentFullDataURLMock,
    AIAssistantAttachmentOpeningPreview: attachmentOpeningPreviewMock,
    ImportMobileDocumentFromPath: importMobileDocumentFromPathMock,
    ExportTaskResultFile: exportTaskResultFileMock,
    ExportLatexSourceBundle: exportLatexSourceBundleMock,
}));

vi.mock("../../../wailsjs/runtime", () => ({
    BrowserOpenURL: vi.fn(),
}));

vi.mock("./pdfShotRaster", () => ({
    rasterizePdfShot: vi.fn(async (_src: string, page: number) => `data:image/png;base64,SHOT${page}`),
}));

describe("renderContentWithCodeBlocks", () => {
    beforeEach(() => {
        openFileOrShowInFolderMock.mockClear();
        showItemInFolderMock.mockClear();
        knowledgeOpenImageAssetMock.mockClear();
        attachmentFullDataURLMock.mockClear();
        exportTaskResultFileMock.mockClear();
    });

    it("normalizes escaped newline sequences before rendering", () => {
        render(<div>{renderContentWithCodeBlocks("First line\\nSecond line\\nThird line", lightTheme)}</div>);

        expect(screen.getByText("First line")).toBeTruthy();
        expect(screen.getByText("Second line")).toBeTruthy();
        expect(screen.getByText("Third line")).toBeTruthy();
    });

    it("collapses runs of blank lines into a single spacer", () => {
        // Multi-round agent streams often carry trailing newlines per round;
        // each blank line renders a 1.4em spacer, so runs stacked into tall voids.
        const { container } = render(
            <div>{renderContentWithCodeBlocks("第一段\n\n\n\n\n第二段", lightTheme)}</div>,
        );

        const spacers = Array.from(container.querySelectorAll("div")).filter(d => d.textContent === "\u00A0");
        expect(spacers.length).toBe(1);
        expect(screen.getByText("第一段")).toBeTruthy();
        expect(screen.getByText("第二段")).toBeTruthy();
    });

    it("omits paragraph spacers when painting a thinking trail and keeps code blanks", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("第一段\n\n```\nline1\n\nline2\n```\n\n第二段", lightTheme, { omitBlankSpacers: true })}</div>,
        );

        const spacers = Array.from(container.querySelectorAll("div")).filter((node) => node.textContent === "\u00A0");
        expect(spacers.length).toBe(0);
        expect(container.querySelector("code")?.textContent).toBe("line1\n\nline2");
        expect(screen.getByText("第一段")).toBeTruthy();
        expect(screen.getByText("第二段")).toBeTruthy();
    });

    it("paints thinking-panel code in dark monospace on a solid well", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```python\ntry:\n    rows = cur.execute(\"SELECT 1\")\n```", lightTheme, reasoningTrailMarkdownOptions)}</div>,
        );

        const pre = container.querySelector("[data-reasoning-code]") as HTMLElement;
        const code = pre.querySelector("code") as HTMLElement;
        const borderHex = lightTheme.codeBlockBorder.replace("#", "");
        const borderRgb = `rgb(${Number.parseInt(borderHex.slice(0, 2), 16)}, ${Number.parseInt(borderHex.slice(2, 4), 16)}, ${Number.parseInt(borderHex.slice(4, 6), 16)})`;
        expect(pre.style.fontFamily).toContain("ui-monospace");
        expect(pre.style.color).toBe(cssRgb(lightTheme.text));
        // The well inherits the active light-scheme page background, so assert
        // the derived value instead of pinning a hex (which drifted when the
        // light schemes were re-tinted).
        expect(pre.style.backgroundColor).toBe(cssRgb(lightTheme.bg));
        expect(pre.style.borderTopColor).toBe(borderRgb);
        expect(pre.style.whiteSpace).toBe("pre");
        expect(pre.style.fontSize).toBe("12px");
        expect(code.style.background).toBe("transparent");
        expect(code.style.borderStyle).not.toBe("solid");
        expect(container.textContent).toContain("rows = cur.execute");
    });

    it("paints assistant result fences in body ink on a neutral well", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```bash\ncurl -s https://api.example/v1/models\n```", lightTheme)}</div>,
        );

        const well = container.querySelector("[data-assistant-code]") as HTMLElement;
        const pre = well.querySelector("pre") as HTMLElement;
        const code = pre.querySelector("code") as HTMLElement;
        const lang = well.querySelector(":scope > div") as HTMLElement;
        expect(pre.contains(lang)).toBe(false);
        expect(well.style.color).toBe(cssRgb(lightTheme.text));
        expect(well.style.color).not.toBe("rgb(46, 117, 203)");
        expect(well.style.background).toMatch(/color-mix/i);
        expect(well.style.background).toContain(cssRgb(lightTheme.text).slice(4, -1));
        expect(well.style.fontFamily).toContain("ui-monospace");
        expect(well.style.fontSize).toBe("13px");
        expect(well.style.overflow).toBe("hidden");
        expect(well.style.padding).toBe("");
        expect(pre.style.background).toBe("transparent");
        expect(pre.style.color).toBe("inherit");
        expect(pre.style.overflowX).toBe("auto");
        expect(pre.style.whiteSpace).toBe("pre");
        expect(pre.style.overflowWrap).toBe("normal");
        expect(pre.style.wordBreak).toBe("normal");
        expect(pre.style.padding).toBe("4px 12px 8px");
        expect(pre.style.width).toBe("100%");
        expect(code.style.background).toBe("transparent");
        expect(code.style.borderStyle).not.toBe("solid");
        expect(code.style.color).toBe("inherit");
        expect(code.style.display).toBe("block");
        expect(code.style.minWidth).toBe("max-content");
        expect(code.style.wordBreak).toBe("normal");
        expect(lang.style.position).not.toBe("sticky");
        expect(lang.style.color).toBe(cssRgb(lightTheme.text));
        expect(lang.style.wordBreak).toBe("normal");
        expect(lang.style.whiteSpace).toBe("nowrap");
        expect(lang.style.borderBottomStyle).not.toBe("solid");
        expect(container.textContent).toContain("bash");
        expect(container.textContent).toContain("curl -s");
    });

    it("paints dark-theme result fences in light ink on a lifted well", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```bash\necho ok\n```", darkTheme)}</div>,
        );

        const well = container.querySelector("[data-assistant-code]") as HTMLElement;
        const pre = well.querySelector("pre") as HTMLElement;
        expect(well.style.color).toBe(cssRgb(darkTheme.text));
        expect(well.style.background).toMatch(/color-mix/i);
        expect(well.style.background).toContain(cssRgb(darkTheme.text));
        expect(pre.style.background).toBe("transparent");
    });

    it("paints thinking-panel commands in a quiet ink wash", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("1. `apt update` - update package lists", lightTheme, reasoningTrailMarkdownOptions)}</div>,
        );
        const code = container.querySelector("code") as HTMLElement;
        expect(code.textContent).toBe("apt update");
        expect(code.style.color).toBe(cssRgb(lightTheme.text));
        expect(code.style.background).toContain("color-mix");
        expect(code.style.borderStyle).not.toBe("solid");
    });

    it("omits blank spacers inside an unfinished display formula on a thinking trail", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("先想一下\n\n$$\nx\n\ny", lightTheme, { omitBlankSpacers: true })}</div>,
        );

        const spacers = Array.from(container.querySelectorAll("div")).filter((node) => node.textContent === "\u00A0");
        expect(spacers.length).toBe(0);
        expect(screen.getByText("先想一下")).toBeTruthy();
        expect(container.textContent).toContain("x");
        expect(container.textContent).toContain("y");
    });

    it("keeps blank lines inside fenced code blocks verbatim", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```\nline1\n\n\n\nline2\n```", lightTheme)}</div>,
        );

        expect(container.querySelector("code")?.textContent).toBe("line1\n\n\n\nline2");
    });

    it("keeps escaped newline sequences inside fenced code blocks", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```json\\n{\\\"ok\\\": true}\\n```", lightTheme)}</div>
        );

        const code = container.querySelector("code");
        expect(code?.textContent).toBe('{\\"ok\\": true}');
    });

    it("renders markdown after a fence that was glued to the previous heading", () => {
        const markdown = [
            "### `maclaw-hub` CPU 占用偏高```",
            "PID 20787",
            "```",
            "- 持续占用 **半个核心**",
            "",
            "### 内存占用最重",
            "```",
            "PID 20740",
            "```",
            "- 单进程占用 **1.39G 内存**",
            "",
            "| 服务 | CPU |",
            "| --- | --- |",
            "| maclawsrv | 3.3% |",
        ].join("\n");
        const { container } = render(<div>{renderContentWithCodeBlocks(markdown, lightTheme)}</div>);

        const codes = Array.from(container.querySelectorAll("[data-assistant-code]")).map((node) => node.textContent || "");
        expect(codes.some((text) => text.includes("PID 20787"))).toBe(true);
        expect(codes.some((text) => text.includes("PID 20740"))).toBe(true);
        expect(codes.every((text) => !text.includes("半个核心") && !text.includes("###") && !text.includes("maclawsrv"))).toBe(true);
        expect(screen.getByText("半个核心").tagName).toBe("STRONG");
        expect(screen.getByText("1.39G 内存").tagName).toBe("STRONG");
        expect(screen.getByText("内存占用最重")).toBeTruthy();
        expect(container.querySelector("[data-testid='markdown-table']")).toBeTruthy();
        expect(container.textContent).not.toContain("```");
    });

    it("does not rewrite escaped newline string literals inside fenced code blocks", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```ts\\nconst value = \\\"a\\\\nb\\\";\\n```", lightTheme)}</div>
        );

        const code = container.querySelector("code");
        expect(code?.textContent).toBe('const value = \\"a\\\\nb\\";');
    });

    it("renders empty fenced code blocks instead of dropping them", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("```ts\n```", lightTheme)}</div>);

        const well = container.querySelector("[data-assistant-code]") as HTMLElement;
        const pre = well.querySelector("pre") as HTMLPreElement;
        const code = well.querySelector("code");
        expect(pre).toBeTruthy();
        expect(well.textContent).toContain("ts");
        expect(code?.textContent).toBe("\u00A0");
    });

    it("keeps an unfinished Mermaid fence as source until streaming closes it", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```mermaid\ngraph TD\nA --> B", lightTheme)}</div>,
        );

        expect(container.querySelector("pre")?.textContent).toContain("A --> B");
        expect(screen.queryByTestId("assistant-mermaid-loading")).toBeNull();
        expect(screen.queryByTestId("assistant-mermaid-diagram")).toBeNull();
    });

    it("recognizes a closed tilde-fenced Mermaid block", () => {
        render(
            <div>{renderContentWithCodeBlocks("~~~mermaid\ngraph TD\nA --> B\n~~~", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-mermaid-loading")).toBeTruthy();
    });

    it("does not pin a Mermaid reply with an inline width", () => {
        const { rerender } = render(<div>{renderMessage({
            id: "prose-bubble",
            role: "assistant",
            content: "Just a sentence.",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", false)}</div>);

        // Shrink-wrap for prose is the execution stylesheet (fit-content, and
        // only when the bubble has no diagram). An inline width would beat that.
        expect((screen.getByTestId("assistant-chat-ai-bubble-prose-bubble") as HTMLElement).style.width).toBe("");

        rerender(<div>{renderMessage({
            id: "diagram-bubble",
            role: "assistant",
            content: "Architecture:\n\n```mermaid\nflowchart TD\n  A --> B\n```\n",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", false)}</div>);

        const bubble = screen.getByTestId("assistant-chat-ai-bubble-diagram-bubble") as HTMLElement;
        // The column width is `.bubble:has(.amd-figure) { width: 100% }`.
        // Inline fit-content is an indefinite width, and the diagram viewport
        // is a percentage of the bubble, so that inline value would collapse it.
        expect(bubble.style.width).toBe("");
        expect(bubble.querySelector(".amd-figure")).toBeTruthy();
    });

    it("does not close a four-backtick Mermaid block at a triple backtick inside its source", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("````mermaid\ngraph TD\n```\nA --> B", lightTheme)}</div>,
        );

        expect(container.querySelector("pre")?.textContent).toContain("A --> B");
        expect(screen.queryByTestId("assistant-mermaid-loading")).toBeNull();
    });

    it("keeps long code blocks constrained to the message width with local horizontal scrolling", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```text\nThisIsAVeryLongUnbrokenCodeLineThatShouldScrollInsideTheCodeBlockInsteadOfStretchingTheAssistantPanel\n```", lightTheme)}</div>
        );

        const pre = container.querySelector("pre") as HTMLPreElement;
        expect(pre.style.width).toBe("100%");
        expect(pre.style.maxWidth).toBe("100%");
        expect(pre.style.minWidth).toBe("0px");
        expect(pre.style.boxSizing).toBe("border-box");
        expect(pre.style.overflowX).toBe("auto");
        expect(pre.style.overscrollBehaviorX).toBe("contain");
    });

    it("wraps long unbroken plain markdown lines within the message width", () => {
        const longText = "ThisIsAVeryLongUnbrokenPlainMarkdownLineThatShouldWrapInsteadOfStretchingTheAssistantPanel";
        render(<div>{renderContentWithCodeBlocks(longText, lightTheme)}</div>);

        const line = screen.getByText(longText) as HTMLElement;
        expect(line.style.minWidth).toBe("0px");
        expect(line.style.overflowWrap).toBe("break-word");
    });

    it("wraps long heading and numbered markdown content within the message width", () => {
        const headingText = "ThisIsAVeryLongUnbrokenHeadingThatShouldWrapInsideTheAssistantPanel";
        const numberedText = "ThisIsAVeryLongUnbrokenNumberedItemThatShouldWrapInsideTheAssistantPanel";
        render(<div>{renderContentWithCodeBlocks(`#### ${headingText}\n1. ${numberedText}`, lightTheme)}</div>);

        const heading = screen.getByText(headingText) as HTMLElement;
        const numbered = screen.getByText(numberedText) as HTMLElement;
        expect(heading.style.overflowWrap).toBe("break-word");
        expect(numbered.style.minWidth).toBe("0px");
        expect(numbered.style.overflowWrap).toBe("break-word");
    });

    it("keeps multi-digit ordered list markers intact and non-wrapping", () => {
        const { container } = render(
            <div>
                {renderContentWithCodeBlocks(
                    "9. 第九条\n10. 世界杯决赛对阵图来了\n11. 查尔斯国王\n100. 百项\n10) paren form\n完成。1. 第一步\n1. a 2. b 10. c\n  12. nested",
                    lightTheme,
                )}
            </div>
        );

        const markers10 = screen.getAllByText("10.") as HTMLElement[];
        const marker10 = markers10[0];
        const marker11 = screen.getByText("11.") as HTMLElement;
        const marker100 = screen.getByText("100.") as HTMLElement;
        const marker10Paren = screen.getByText("10)") as HTMLElement;
        expect(markers10.length).toBe(2); // line-start "10." + compact-line expanded "10."
        expect(marker10.style.whiteSpace).toBe("nowrap");
        expect(marker10.style.wordBreak).toBe("normal");
        expect(marker10.style.overflowWrap).toBe("normal");
        expect(marker10.style.fontVariantNumeric).toBe("tabular-nums");
        expect(marker10.style.width).toBe("");
        expect(marker11.style.whiteSpace).toBe("nowrap");
        expect(marker100.style.whiteSpace).toBe("nowrap");
        // ")" form must not be rewritten to "."
        expect(marker10Paren.textContent).toBe("10)");
        // Normalize must not peel the leading digit into its own line ("1" + "0.").
        expect(screen.queryByText(/^0\./)).toBeNull();
        expect(container.textContent).toContain("10.世界杯决赛对阵图来了");
        expect(container.textContent).toContain("100.百项");
        expect(container.textContent).toContain("10)paren form");
        // Mid-line single-digit glue still becomes a real list row.
        expect(screen.getAllByText("1.").length).toBeGreaterThanOrEqual(1);
        expect(container.textContent).toContain("第一步");
        // Compact multi-item line expands; two-digit item renders as its own marker.
        expect(container.textContent).toContain("10.c");
        expect(screen.getByText("2.")).toBeTruthy();
        // Nested indent is preserved as padding on the row.
        const marker12 = screen.getByText("12.") as HTMLElement;
        expect(marker12.parentElement?.style.paddingLeft).toBe("1em");
    });

    it("wraps long inline code and link text within the message width", () => {
        const codeText = "ThisIsAVeryLongInlineCodeTokenThatShouldWrapInsideTheAssistantPanel";
        const linkText = "ThisIsAVeryLongMarkdownLinkTextThatShouldWrapInsideTheAssistantPanel";
        const { container } = render(<div>{renderContentWithCodeBlocks(`Use \`${codeText}\` and [${linkText}](https://example.com)`, lightTheme)}</div>);

        const code = container.querySelector("code") as HTMLElement;
        const link = screen.getByText(linkText) as HTMLElement;
        expect(code.style.overflowWrap).toBe("break-word");
        expect(link.style.overflowWrap).toBe("break-word");
    });

    it("renders an inline code span with a quoted argument as one chip", () => {
        // The whole span is code, the quoted argument inside it included.
        const text = "而 `DEBUG_POSTFIX \"d\"` 让 Debug 产物改名。";
        const { container } = render(<div>{renderContentWithCodeBlocks(text, lightTheme)}</div>);

        const code = container.querySelector("code") as HTMLElement;
        expect(code.textContent).toBe('DEBUG_POSTFIX "d"');
        expect(container.textContent).not.toContain("\\");
    });

    it("renders every escaped backtick pair in the line as its own code span", () => {
        const text = "\\`Say\\` 是 printf 风格，需要改成 \\`.c_str()\\`：";
        const { container } = render(<div>{renderContentWithCodeBlocks(text, lightTheme)}</div>);

        const codes = Array.from(container.querySelectorAll("code")).map((node) => node.textContent);
        expect(codes).toEqual(["Say", ".c_str()"]);
        expect(container.textContent).not.toContain("\\");
    });

    it("shows a lone escaped backtick as the delimiter itself", () => {
        const text = "用 \\` 转义反引号";
        const { container } = render(<div>{renderContentWithCodeBlocks(text, lightTheme)}</div>);

        expect(container.textContent).toBe("用 ` 转义反引号");
    });

    it("keeps prose between two lone escaped backticks as prose", () => {
        // Two lone escapes are two delimiters, not a code span: the prose
        // between them must not turn into a chip.
        const text = "反引号 \\` 要成对出现，单独的 \\` 不会渲染";
        const { container } = render(<div>{renderContentWithCodeBlocks(text, lightTheme)}</div>);

        expect(container.querySelectorAll("code").length).toBe(0);
        expect(container.textContent).toContain("` 要成对出现，单独的 `");
    });

    it("keeps a lone escaped backtick next to a quoted path", () => {
        const text = "\\`C:\\Users\\test\"";
        const { container } = render(<div>{renderContentWithCodeBlocks(text, lightTheme)}</div>);

        expect(container.textContent).toContain("`");
    });

    it("keeps an escaped path clickable", () => {
        const text = "\\`C:\\Users\\test\\`";
        const { container } = render(<div>{renderContentWithCodeBlocks(text, lightTheme)}</div>);

        expect(container.querySelector("a")?.textContent || "").toContain("C:\\Users\\test");
    });

    it("renders inline LaTeX without interpreting formulas inside code spans", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("设 $x \\in X$，而 `const price = $5;` 保持为代码。", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("x");
        expect(container.querySelector("code")?.textContent).toBe("const price = $5;");
        expect(container.textContent).not.toContain("$x \\in X$");
    });

    it("keeps currency-like dollar pairs as text instead of interpreting them as math", () => {
        render(<div>{renderContentWithCodeBlocks("预算从 $5 到 $10，公式为 $x + 1$。", lightTheme)}</div>);

        expect(screen.getByText(/预算从 \$5 到 \$10，公式为/)).toBeTruthy();
        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(1);
        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("x");
    });

    it("renders digit-led formulas like $0.786\\pm0.004$ as math, not currency", () => {
        render(
            <div>{renderContentWithCodeBlocks(
                "硬分类 Macro-F1 约 $0.786\\pm0.004$（trunc@0.1）与 $0.788\\pm0.006$，完整训练达 $0.934$，幂为 $2^n$。",
                lightTheme,
            )}</div>,
        );

        const maths = screen.getAllByTestId("assistant-inline-math");
        expect(maths).toHaveLength(4);
        expect(maths[0].textContent).toContain("0.786");
        expect(maths[2].textContent).toContain("0.934");
    });

    it("keeps digit-led dollar pairs without TeX structure as currency text", () => {
        render(<div>{renderContentWithCodeBlocks("预算从 $5 到 $10 之间，公式为 $0.5\\pm0.1$。", lightTheme)}</div>);

        expect(screen.getByText(/预算从 \$5 到 \$10 之间/)).toBeTruthy();
        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(1);
        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("0.5");
    });

    it("renders several inline formulas in the same Chinese sentence", () => {
        render(<div>{renderContentWithCodeBlocks("设 $X$ 是集合，$d: X \\times X \\to \\mathbb{R}$ 满足条件。", lightTheme)}</div>);

        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(2);
        expect(screen.getByText(/设/).textContent).not.toContain("$X$");
        expect(screen.getByText(/满足条件/).textContent).not.toContain("$d:");
    });

    it("keeps two math segments and a code span in one line without a duplicate key", () => {
        // Each segment builds its own node list and those lists number their
        // keys from zero again. A nested array is its own key scope in React,
        // so the segments never collide with each other.
        const spy = vi.spyOn(console, "error").mockImplementation(() => {});
        const { container } = render(
            <div>{renderInlineMarkdown("设 $X$ 与 $Y$ 满足 `条件`，共 $z$ 个。", lightTheme)}</div>,
        );
        const warnings = spy.mock.calls.map((call) => String(call[0])).filter((msg) => msg.includes("same key"));
        spy.mockRestore();

        expect(warnings).toEqual([]);
        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(3);
        expect(container.querySelector("code")?.textContent).toBe("条件");
    });

    it("keeps an inline formula readable without a nested horizontal scrollbar", () => {
        render(<div>{renderContentWithCodeBlocks("定义为 $d: X \\times X \\to \\mathbb{R}$。", lightTheme)}</div>);

        const formula = screen.getByTestId("assistant-inline-math") as HTMLElement;
        expect(formula.style.display).toBe("");
        expect(formula.style.maxWidth).toBe("");
        expect(formula.style.overflowX).toBe("");
        expect(formula.style.overflowY).toBe("");
        expect(formula.style.minWidth).toBe("");
        // A parent `overflow-wrap: anywhere` must not shrink KaTeX's min-content
        // base, or the subscript falls onto the next line.
        expect(formula.style.overflowWrap).toBe("normal");
        expect(formula.style.whiteSpace).toBe("nowrap");
        expect(formula.style.wordBreak).toBe("normal");
    });

    it("keeps malformed inline formulas aligned without introducing a scroll container", () => {
        render(<div>{renderContentWithCodeBlocks("定义为 $\\notARealCommand$。", lightTheme)}</div>);

        const formula = screen.getByTestId("assistant-inline-math") as HTMLElement;
        expect(formula.style.verticalAlign).toBe("middle");
        expect(formula.style.display).toBe("");
        expect(formula.style.overflowX).toBe("");
        expect(formula.style.overflowY).toBe("");
    });

    it("renders a formula containing a pipe inside a single table cell", () => {
        render(
            <div>{renderContentWithCodeBlocks("| 公式 | 含义 |\n| --- | --- |\n| $P(A|B)$ | 条件概率 |", lightTheme)}</div>,
        );

        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("thead th")).toHaveLength(2);
        expect(table.querySelectorAll("tbody td")).toHaveLength(2);
        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("P");
        expect(table.textContent).toContain("条件概率");
    });

    it("renders a double-dollar formula containing a pipe inside a single table cell", () => {
        render(
            <div>{renderContentWithCodeBlocks("| 公式 | 含义 |\n| --- | --- |\n| $$A|B$$ | 行列式 |", lightTheme)}</div>,
        );

        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("thead th")).toHaveLength(2);
        expect(table.querySelectorAll("tbody td")).toHaveLength(2);
        expect(table.textContent).toContain("行列式");
    });

    it("keeps a bracket-delimited formula containing a pipe inside one table cell", () => {
        render(
            <div>{renderContentWithCodeBlocks("| 公式 | 含义 |\n| --- | --- |\n| \\[A|B\\] | 关系 |", lightTheme)}</div>,
        );

        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("thead th")).toHaveLength(2);
        expect(table.querySelectorAll("tbody td")).toHaveLength(2);
        expect(table.textContent).toContain("关系");
    });

    it("typesets command-led formulas glued to a Latin identifier inside a table cell", () => {
        // The reported bug: a gene/protein name glued to its Greek-letter
        // subscript, e.g. `SIRP$\alpha$`, `IL-36$\gamma$`. The `$` after `P`
        // looks like an identifier-internal dollar to the prose-boundary
        // heuristic, but the `\alpha` command it opens is structural proof of
        // math — the cell must typeset it, not echo a literal `SIRP$\alpha$`.
        render(
            <div>{renderContentWithCodeBlocks(
                "| 方向 | 候选 |\n| --- | --- |\n| 免疫学端到端应用 | 最终提出 SIRP$\\alpha$ 抑制联合 IL-36$\\gamma$ 轴调控 |",
                lightTheme,
            )}</div>,
        );

        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("tbody td")).toHaveLength(2);
        const maths = screen.getAllByTestId("assistant-inline-math");
        expect(maths).toHaveLength(2);
        expect(maths[0].textContent).toContain("α");
        expect(maths[1].textContent).toContain("γ");
        expect(table.textContent).not.toContain("SIRP$");
        expect(table.textContent).not.toContain("IL-36$");
    });

    it("still keeps a Latin-letter dollar with no TeX command as currency text", () => {
        // The guard above must not loosen identifier-internal dollars that are
        // not math: `price$USD` and a bare `$5` have no backslash command after
        // the `$`, so they stay literal.
        render(<div>{renderContentWithCodeBlocks("价格为 price$USD 且 $5 起。", lightTheme)}</div>);

        expect(screen.queryByTestId("assistant-inline-math")).toBeNull();
    });

    it("typesets a formula inside emphasis instead of leaving the stars", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("**损失 $L_ce$ 项** 与 *$F^l$*，以及 2*$x$。", lightTheme)}</div>,
        );

        const strong = container.querySelector("strong");
        const em = container.querySelector("em");
        expect(strong?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(strong?.textContent).toContain("损失");
        expect(em?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(container.textContent).not.toContain("**");
        const formulas = screen.getAllByTestId("assistant-inline-math");
        expect(formulas).toHaveLength(3);
        const multiplied = formulas.find((node) => node.textContent?.includes("x"));
        expect(multiplied?.closest("em")).toBeNull();
        expect(multiplied?.closest("strong")).toBeNull();
    });

    it("typesets a bracket-delimited formula inside emphasis", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("**损失 \\[L_{ce}\\] 项** 与 *\\[F^l\\]*。", lightTheme)}</div>,
        );

        const strong = container.querySelector("strong");
        const em = container.querySelector("em");
        expect(strong?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(strong?.textContent).toContain("损失");
        expect(em?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(container.textContent).not.toContain("**");
    });

    it("renders a standalone bracket-delimited inline formula", () => {
        render(<div>{renderContentWithCodeBlocks("令 \\[x+y\\] 为和。", lightTheme)}</div>);

        expect(screen.getByTestId("assistant-inline-math")).toBeTruthy();
    });

    it("does not typeset an empty \\(\\) or \\[\\] pair as a formula", () => {
        render(<div>{renderContentWithCodeBlocks("文本 \\(\\) 与 \\[\\] 保留原样。", lightTheme)}</div>);

        expect(screen.queryByTestId("assistant-inline-math")).toBeNull();
        expect(document.body.textContent).toContain("\\(\\)");
        expect(document.body.textContent).toContain("\\[\\]");
    });

    it("does not let a leftover bold star italicize a later formula", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("**plain** and *$x$*", lightTheme)}</div>,
        );

        expect(container.querySelector("strong")?.textContent).toContain("plain");
        expect(container.querySelector("strong")?.querySelector("[data-testid='assistant-inline-math']")).toBeNull();
        const em = container.querySelector("em");
        expect(em?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(em?.textContent).not.toContain("plain");
    });

    it("keeps a star inside the formula from ending the emphasis", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("比较 *$a*b$* 与 **$a*b$**。", lightTheme)}</div>,
        );

        const em = container.querySelector("em");
        const strong = container.querySelector("strong");
        expect(em?.querySelector("[data-testid='assistant-inline-math']")?.textContent).toContain("a*b");
        expect(strong?.querySelector("[data-testid='assistant-inline-math']")?.textContent).toContain("a*b");
        expect(em?.textContent).not.toContain("*$");
        expect(container.textContent).not.toContain("**");
    });

    it("typesets a formula inside spaced bold markers", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("损失 ** $L_ce$ ** 结束", lightTheme)}</div>,
        );

        const strong = container.querySelector("strong");
        expect(strong?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(strong?.textContent).toContain("L");
        expect(container.textContent).not.toContain("**");
        expect(container.textContent).toContain("损失");
        expect(container.textContent).toContain("结束");
    });

    it("keeps a star inside a url from ending the emphasis", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("*见 $x$ 于 https://example.com/a*b。*", lightTheme)}</div>,
        );

        const em = container.querySelector("em");
        const link = container.querySelector("[data-testid='markdown-external-link']");
        expect(em?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(link?.getAttribute("href")).toBe("https://example.com/a*b");
        expect(em?.contains(link)).toBe(true);
    });

    it("typesets a formula inside a link label", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("见 [方法 $F^l_0$](https://example.com/a_b) 后 $F^l_1$。", lightTheme)}</div>,
        );

        const link = container.querySelector("[data-testid='markdown-external-link']");
        expect(link?.getAttribute("href")).toBe("https://example.com/a_b");
        expect(link?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(link?.textContent).toContain("方法");
        const outside = [...container.querySelectorAll("[data-testid='assistant-inline-math']")].find((node) => !link?.contains(node));
        expect(outside?.textContent).toContain("F");
        expect(container.textContent).not.toContain("](https://example.com/a_b)");
    });

    it("keeps parentheses in the url when the label contains a formula", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("见 [方法 $F^l_0$](https://example.com/a_(b)/F^l_1) 后 $L_ce$。", lightTheme)}</div>,
        );

        const link = container.querySelector("[data-testid='markdown-external-link']");
        const maths = [...container.querySelectorAll("[data-testid='assistant-inline-math']")];
        expect(link?.getAttribute("href")).toContain("example.com");
        expect(link?.getAttribute("href")).toContain("F");
        expect(maths).toHaveLength(2);
        expect(maths.filter((node) => link?.contains(node))).toHaveLength(1);
        expect(link?.textContent).toContain("方法");
        expect(container.textContent).not.toContain("](https");
        expect([...container.querySelectorAll("span")].some((node) => node.textContent === "1)")).toBe(false);
    });

    it("does not turn a parenthesized url into an ordered list", () => {
        const source = "见 [方法 $F^l_0$](https://example.com/a_(b)/F^l_1) 后 $L_ce$。";
        expect(normalizeInlineListMarkers(source)).toBe(source);
        expect(normalizeInlineListMarkers("见 [说明](https://example.com/a_(b))。1. 第一步"))
            .toBe("见 [说明](https://example.com/a_(b))。\n1. 第一步");
        const nested = "见 [方法 $F^l_0$](https://example.com/a_(b_(c))/F^l_1) 后 $L_ce$。";
        expect(normalizeInlineListMarkers(nested)).toBe(nested);
        expect(normalizeInlineListMarkers("见 https://example.com/a_(b_(c))/F^l_1) 后。")).toBe(
            "见 https://example.com/a_(b_(c))/F^l_1) 后。",
        );
        expect(normalizeInlineListMarkers("`see [a](https://example.com/a_(b_(c))/F^l_1)`")).toBe(
            "`see [a](https://example.com/a_(b_(c))/F^l_1)`",
        );
        expect(normalizeInlineListMarkers("见 https://example.com/a　F^l_1) 下一步")).toBe(
            "见 https://example.com/a　F^l_\n1) 下一步",
        );
    });

    it("keeps a deeply parenthesized url together with its label formula", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("见 [方法 $F^l_0$](https://example.com/a_(b_(c))/F^l_1) 后 $L_ce$。", lightTheme)}</div>,
        );

        const link = container.querySelector("[data-testid='markdown-external-link']");
        expect(link?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(link?.getAttribute("href")).toContain("example.com");
        expect([...container.querySelectorAll("span")].some((node) => node.textContent === "1)")).toBe(false);
        expect(container.textContent).toContain("后");
    });

    it("typesets a formula in a bold link", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("**[$x$](https://example.com/item)**", lightTheme)}</div>,
        );

        const strong = container.querySelector("strong");
        const link = strong?.querySelector("[data-testid='markdown-external-link']");
        expect(link?.getAttribute("href")).toBe("https://example.com/item");
        expect(link?.querySelector("[data-testid='assistant-inline-math']")).not.toBeNull();
        expect(container.textContent).not.toContain("**");
    });

    it("recognizes formulas immediately adjacent to Chinese prose", () => {
        render(<div>{renderContentWithCodeBlocks("令$x$属于$X$，则$d(x,y)=0$。", lightTheme)}</div>);

        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(3);
        expect(document.body.textContent).not.toContain("$x$");
        expect(document.body.textContent).not.toContain("$d(x,y)=0$");
    });

    it("keeps formulas literal inside multi-backtick inline code", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("``const price = $5;`` 且 $x$ 是公式。", lightTheme)}</div>,
        );

        expect(container.querySelector("code")?.textContent).toBe("const price = $5;");
        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(1);
    });

    it("does not let escaped dollars or identifier-adjacent dollars swallow a later formula", () => {
        render(<div>{renderContentWithCodeBlocks("保留 \\$5、US$ price；公式为 $x_1 + y$。", lightTheme)}</div>);

        expect(document.body.textContent).toContain("保留 \\$5、US$ price；公式为");
        expect(screen.getAllByTestId("assistant-inline-math")).toHaveLength(1);
        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("x");
    });

    it("renders delimited display LaTeX blocks", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("距离公理\n$$\nd(x, y) \\geq 0, \\quad d(x, y) = 0 \\iff x = y\n$$\n成立。", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-display-math").textContent).toContain("d");
        expect(container.textContent).not.toContain("$$");
    });

    it("renders display formulas when the opening delimiter shares its first line with TeX", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("$$d(x, y) \\geq 0$$", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-display-math").textContent).toContain("d");
        expect(container.textContent).not.toContain("$$");
    });

    it("renders display formulas when the closing delimiter shares its final line with TeX", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("$$\n\\begin{aligned}\nf(x) &= x^2\\\\\n\\end{aligned}$$", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-display-math").textContent).toContain("f");
        expect(container.textContent).not.toContain("$$");
    });

    it("renders bracket-delimited display formulas when the closing delimiter shares its final line with TeX", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("\\[\n\\frac{a}{b}\\]", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-display-math").textContent).toContain("a");
        expect(container.textContent).not.toContain("\\]");
    });

    it("keeps an unfinished display formula legible until its closing delimiter arrives", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("$$d(x, y) \\geq 0", lightTheme)}</div>,
        );

        expect(screen.queryByTestId("assistant-display-math")).toBeNull();
        expect(container.textContent).toContain("$$");
        expect(container.textContent).toContain("d(x, y)");
    });

    it("does not turn TeX hashes in an unfinished display formula into a Markdown heading", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("$$\n###\nx + y", lightTheme)}</div>,
        );

        expect(container.textContent).toContain("###");
        expect(container.textContent).toContain("x + y");
        expect(container.querySelector('[style*="font-weight: 600"]')?.textContent).not.toBe("x + y");
    });

    it("still repairs a bare Markdown heading after a completed display formula", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("$$\n###\nx + y\n$$\n###\nActual title", lightTheme)}</div>,
        );

        expect(screen.getByText("Actual title")).toBeTruthy();
        expect(container.textContent).not.toMatch(/\$\$\n?###\n?x \+ y\n?\$\$\n?###/);
    });

    it("does not disable heading-marker repair for dollar text inside fenced code", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("```text\n$$\n```\n###\nActual title", lightTheme)}</div>,
        );

        expect(container.querySelector("code")?.textContent).toBe("$$");
        expect(container.textContent).not.toContain("###");
        expect(screen.getByText("Actual title")).toBeTruthy();
    });

    it("renders LaTeX parentheses and brackets delimiters", () => {
        render(
            <div>{renderContentWithCodeBlocks("内联 \\(x^2\\)\n\\[\n\\frac{a}{b}\n\\]", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("x");
        expect(screen.getByTestId("assistant-display-math").textContent).toContain("a");
    });

    it("preserves display-math TeX commands that begin with an escaped newline token", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("$$\n\\newcommand{\\foo}{x}\n\\foo + 1\n$$", lightTheme)}</div>,
        );

        expect(screen.getByTestId("assistant-display-math").textContent).toContain("x");
        expect(container.textContent).not.toContain("$$");
    });

    it("preserves inline-math TeX commands that begin with an escaped newline token", () => {
        render(<div>{renderContentWithCodeBlocks("Value $\\newcommand{\\foo}{x}\\foo$", lightTheme)}</div>);

        expect(screen.getByTestId("assistant-inline-math").textContent).toContain("x");
    });

    it("wraps long inline emphasis within the message width", () => {
        const boldText = "ThisIsAVeryLongBoldTokenThatShouldWrapInsideTheAssistantPanel";
        const italicText = "ThisIsAVeryLongItalicTokenThatShouldWrapInsideTheAssistantPanel";
        const { container } = render(<div>{renderContentWithCodeBlocks(`**${boldText}** and *${italicText}*`, lightTheme)}</div>);

        const strong = container.querySelector("strong") as HTMLElement;
        const em = container.querySelector("em") as HTMLElement;
        expect(strong.textContent).toBe(boldText);
        expect(strong.style.overflowWrap).toBe("break-word");
        expect(em.textContent).toBe(italicText);
        expect(em.style.overflowWrap).toBe("break-word");
    });

    it("wraps long path links within the message width", () => {
        render(<div>{renderContentWithCodeBlocks("Open C:\\Users\\demo\\verylongfoldernamewithoutbreaks\\verylongfilenamewithoutbreaks.pdf", lightTheme)}</div>);

        const link = screen.getByTitle("C:\\Users\\demo\\verylongfoldernamewithoutbreaks\\verylongfilenamewithoutbreaks.pdf") as HTMLElement;
        expect(link.style.overflowWrap).toBe("break-word");
    });

    it("keeps KB image thumbnails inside the message width", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-1|data:image/jpeg;base64,${safeKBImageJPEG}]`, lightTheme)}</div>
        );

        const wrapper = container.querySelector("img")?.parentElement as HTMLElement;
        const image = container.querySelector("img") as HTMLImageElement;
        expect(wrapper.className).toContain("aamd-kb-thumb-wrap");
        expect(image.style.width).toBe("120px");
        expect(image.style.maxWidth).toBe("100%");
        expect(image.style.boxSizing).toBe("border-box");
        expect(image.style.display).toBe("block");
    });

    it("renders path-free KB image markers", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-1|data:image/jpeg;base64,${safeKBImageJPEG}]`, lightTheme)}</div>
        );
        const image = container.querySelector("img") as HTMLImageElement;
        expect(image).toBeTruthy();
        expect(image.src).toContain(`data:image/jpeg;base64,${safeKBImageJPEG}`);
        expect(image.title).toBe("Click to open: asset-1");
    });

    it("opens a KB image only through its opaque asset ID", async () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-1|data:image/jpeg;base64,${safeKBImageJPEG}]`, lightTheme)}</div>
        );
        const image = container.querySelector("img") as HTMLImageElement;
        fireEvent.click(image);
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
        fireEvent.load(image);
        fireEvent.click(image);

        await waitFor(() => expect(knowledgeOpenImageAssetMock).toHaveBeenCalledWith("asset-1"));
        expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
    });

    it("does not render base64 that is not a managed JPEG thumbnail", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("[KB_IMAGE:asset-1|data:image/jpeg;base64,YWJj]", lightTheme)}</div>,
        );
        expect(container.querySelector("img")).toBeNull();
    });

    it("never opens an asset for a JPEG-shaped marker until browser decoding succeeds", () => {
        // A model can imitate JPEG headers. Header checks bound the candidate,
        // but only the image element's successful decoder event enables the
        // asset-ID action.
        const jpegShapedGarbage = btoa("\xff\xd8\xff\xc0\x00\x0b\x08\x00\x01\x00\x01\x03\x01\x11\x00\xff\xd9");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-1|data:image/jpeg;base64,${jpegShapedGarbage}]`, lightTheme)}</div>,
        );
        const image = container.querySelector("img") as HTMLImageElement;
        expect(image).toBeTruthy();
        fireEvent.click(image);
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
        fireEvent.error(image);
        expect(container.querySelector("img")).toBeNull();
    });

    it("rejects a JPEG marker whose first frame exceeds the managed thumbnail size", () => {
        // A later fake small SOF must not override the first real frame. JPEG
        // segment parsing intentionally stops at that first SOF, matching the
        // managed thumbnail producer's dimensional contract.
        const oversizedFirstFrame = btoa("\xff\xd8\xff\xc0\x00\x0b\x08\x00\x79\x00\x79\x03\x01\x11\x00\xff\xc0\x00\x0b\x08\x00\x01\x00\x01\x03\x01\x11\x00\xff\xd9");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-1|data:image/jpeg;base64,${oversizedFirstFrame}]`, lightTheme)}</div>,
        );

        expect(container.querySelector("img")).toBeNull();
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
    });

    it("does not load a model-authored remote URL from a KB image marker", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("[KB_IMAGE:asset-1|https://tracker.example/collect.png]", lightTheme)}</div>
        );

        expect(container.querySelector("img")).toBeNull();
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
    });

    it("does not load non-image data URLs from a KB image marker", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("[KB_IMAGE:asset-1|data:text/html;base64,PHNjcmlwdD4=]", lightTheme)}</div>
        );

        expect(container.querySelector("img")).toBeNull();
    });

    it("rejects legacy KB image markers carrying an agent-provided file path", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("[KB_IMAGE:asset-1|data:image/jpeg;base64,abc|C:\\private\\image.png]", lightTheme)}</div>
        );
        expect(container.querySelector("img")).toBeNull();
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
        expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
    });

    it("rejects a KB image marker whose asset ID could be a filesystem path", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("[KB_IMAGE:../../private|data:image/jpeg;base64,YWJj]", lightTheme)}</div>
        );

        expect(container.querySelector("img")).toBeNull();
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
    });

    it("rejects an oversized but syntactically valid KB image data URL", () => {
        const oversized = "A".repeat(Math.ceil((256 * 1024 + 1) / 3) * 4);
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-1|data:image/jpeg;base64,${oversized}]`, lightTheme)}</div>
        );

        expect(container.querySelector("img")).toBeNull();
        expect(knowledgeOpenImageAssetMock).not.toHaveBeenCalled();
    });

    it("renders a KB image marker embedded inside a list item or inline prose", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`- 架构图预览 [KB_IMAGE:asset-inline|data:image/jpeg;base64,${safeKBImageJPEG}]`, lightTheme)}</div>
        );

        const img = container.querySelector("img") as HTMLImageElement | null;
        expect(img).not.toBeNull();
        expect(img?.alt).toBe("asset-inline");
        expect(container.textContent).toContain("架构图预览");
        expect(container.textContent).not.toContain("[KB_IMAGE:");
    });

    it("skips JPEG APP1 payload bytes containing 0xFF 0xC0 before reading the real SOF frame", () => {
        // SOI + APP1(len=12, payload contains fake oversized SOF bytes FF C0 00 0B 08 10 00 10 00) + real SOF0(16x16) + EOI
        const bytes = new Uint8Array([
            0xff, 0xd8,
            0xff, 0xe1, 0x00, 0x0d, 0x45, 0x78, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x10, 0x00, 0x10, 0x00,
            0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00,
            0xff, 0xd9,
        ]);
        const b64 = Buffer.from(bytes).toString("base64");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(`[KB_IMAGE:asset-exif|data:image/jpeg;base64,${b64}]`, lightTheme)}</div>
        );

        const img = container.querySelector("img") as HTMLImageElement | null;
        expect(img).not.toBeNull();
        expect(img?.alt).toBe("asset-exif");
    });

    it("keeps screenshot previews inside the message width", () => {
        const { container } = render(<div>{renderScreenshotPreview("abc", "C:\\Users\\demo\\screen.png", lightTheme, "zh")}</div>);

        const wrapper = screen.getByTestId("screenshot-preview-block") as HTMLElement;
        const thumbnail = screen.getByTestId("attachment-image-thumbnail") as HTMLButtonElement;
        const image = container.querySelector("img") as HTMLImageElement;
        expect(wrapper.className).toContain("aamm-shot-wrap");
        expect(thumbnail.style.width).toBe("180px");
        expect(thumbnail.style.maxWidth).toBe("100%");
        expect(thumbnail.style.boxSizing).toBe("border-box");
        expect(image.style.maxHeight).toBe("120px");
        expect(image.style.objectFit).toBe("contain");
        expect(image.style.display).toBe("block");
    });

    it("zooms a tool screenshot in the shared preview overlay, reading the saved capture", async () => {
        const savedPath = "C:\\Users\\demo\\screen.png";
        render(<div>{renderScreenshotPreview("abc", savedPath, lightTheme, "zh")}</div>);

        const thumbnail = await screen.findByTestId("attachment-image-thumbnail");
        fireEvent.click(thumbnail);

        // The inline base64 is only the tool's downscaled copy, so the overlay
        // upgrades to the file on disk.
        await waitFor(() => {
            expect(screen.getByTestId("attachment-image-preview-image").getAttribute("src")).toBe("data:image/png;base64,HOSTFULL");
        });
        expect(attachmentFullDataURLMock).toHaveBeenCalledWith(savedPath);
        expect(screen.getByTestId("attachment-image-preview-status").textContent).toBe("screen.png");

        fireEvent.click(screen.getByTestId("attachment-image-preview-close"));
        // The panel slides back out before it unmounts.
        await waitFor(() => {
            expect(screen.queryByTestId("attachment-image-preview-dialog")).toBeNull();
        });
    });

    it("reveals a saved screenshot in its folder instead of opening the OS viewer", async () => {
        const savedPath = "C:\\Users\\demo\\screen.png";
        render(<div>{renderScreenshotPreview("abc", savedPath, lightTheme, "zh")}</div>);

        fireEvent.click(await screen.findByTestId("attachment-image-thumbnail"));
        fireEvent.click(screen.getByTestId("preview-file-action-reveal"));

        expect(showItemInFolderMock).toHaveBeenCalledWith(savedPath);
        expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
    });

    it("previews an unsaved screenshot from its inline bytes without a reveal action", async () => {
        render(<div>{renderScreenshotPreview("abc", undefined, lightTheme, "zh")}</div>);

        fireEvent.click(await screen.findByTestId("attachment-image-thumbnail"));

        expect(screen.getByTestId("attachment-image-preview-image").getAttribute("src")).toBe("data:image/png;base64,abc");
        expect(screen.queryByTestId("preview-file-action-reveal")).toBeNull();
        expect(attachmentFullDataURLMock).not.toHaveBeenCalled();
    });

    it("splits dense digital employee capability lists into plain dash lists without pictographs", () => {
        render(
            <div>
                {renderContentWithCodeBlocks(
                    "I can help: \u{1f4c1} read local files \u{1f310} search the web \u{1f4ac} answer questions and analyze",
                    lightTheme
                )}
            </div>
        );

        expect(screen.getByText("I can help:")).toBeTruthy();
        expect(screen.getByText("read local files")).toBeTruthy();
        expect(screen.getByText("search the web")).toBeTruthy();
        expect(screen.getByText("answer questions and analyze")).toBeTruthy();
        expect(screen.queryByText(/\u{1f4c1}/u)).toBeNull();
        expect(screen.queryByText(/\u{1f310}/u)).toBeNull();
        expect(screen.queryByText(/\u{1f4ac}/u)).toBeNull();
    });

    it("splits inline markdown headings emitted by digital employees", () => {
        render(
            <div>
                {renderContentWithCodeBlocks(
                    "Weather update: ### Today\nSunny and warm 0%###\u{1f4c5}Tomorrow\nCloudy",
                    lightTheme
                )}
            </div>
        );

        expect(screen.getByText("Weather update:")).toBeTruthy();
        expect(screen.getByText("Today")).toBeTruthy();
        expect(screen.getByText("Sunny and warm 0%")).toBeTruthy();
        // Decorative heading pictograph stripped after compact-heading normalize.
        expect(screen.getByText("Tomorrow")).toBeTruthy();
        expect(screen.queryByText(/\u{1f4c5}/u)).toBeNull();
        expect(screen.getByText("Cloudy")).toBeTruthy();
    });

    it("does not split status marks into list items; renders them as SVG glyphs", () => {
        render(<div>{renderContentWithCodeBlocks("Good job \u2705 keep going", lightTheme)}</div>);

        expect(screen.getByText(/Good job/)).toBeTruthy();
        expect(screen.getByText(/keep going/)).toBeTruthy();
        // Semantic check mark → StatusGlyph SVG, not emoji glyph.
        expect(screen.getByTestId("inline-status-glyph")).toBeTruthy();
        expect(screen.getByTestId("inline-status-glyph").getAttribute("data-status")).toBe("ok");
        expect(screen.queryByText(/\u2705/u)).toBeNull();
    });

    it("normalizes compact markdown headings at the start of a line", () => {
        render(<div>{renderContentWithCodeBlocks("###\u{1f4c5}Today\nClear", lightTheme)}</div>);

        expect(screen.getByText("Today")).toBeTruthy();
        expect(screen.queryByText(/\u{1f4c5}/u)).toBeNull();
        expect(screen.getByText("Clear")).toBeTruthy();
    });

    it.each([
        ["real newline", "####\n\u{1f4ca} Resource usage", "Resource usage", "####"],
        ["escaped newline", "####\\n\u{1f4ca} Resource usage", "Resource usage", "####"],
        ["escaped CRLF", "####\\r\\nSummary", "Summary", "####"],
        ["trailing spaces", "###   \nSummary", "Summary", "###"],
        ["CRLF line ending", "####\r\nSummary", "Summary", "####"],
    ])("attaches bare markdown heading markers with %s", (_label, input, renderedText, marker) => {
        const { container } = render(<div>{renderContentWithCodeBlocks(input, lightTheme)}</div>);

        expect(screen.getByText(renderedText)).toBeTruthy();
        expect(container.textContent).not.toContain(marker);
    });

    it("does not attach bare markdown heading markers inside fenced code blocks", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("```md\n####\nTitle\n```", lightTheme)}</div>);

        const code = container.querySelector("code");
        expect(code?.textContent).toBe("####\nTitle");
    });

    it.each([
        ["real newlines", "####\n####\nSlide 1: Cover\nBody"],
        ["escaped newlines", "####\\n####\\nSlide 1: Cover\\nBody"],
    ])("collapses repeated bare heading markers before the real title line with %s", (_label, input) => {
        const { container } = render(<div>{renderContentWithCodeBlocks(input, lightTheme)}</div>);

        expect(screen.getByText("Slide 1: Cover")).toBeTruthy();
        expect(screen.getByText("Body")).toBeTruthy();
        expect(container.textContent).not.toContain("####");
    });

    it("attaches bare heading markers when the title line is indented after a blank line", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\n\n   \u{1F4C4} 幻灯片1：封面\nBody", lightTheme)}</div>);

        expect(screen.getByText("幻灯片1：封面")).toBeTruthy();
        expect(screen.queryByText(/\u{1F4C4}/u)).toBeNull();
        expect(screen.getByText("Body")).toBeTruthy();
        expect(container.textContent).not.toContain("####");
    });

    it("keeps a trailing bare heading marker when there is no title line to attach", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("Before\n####", lightTheme)}</div>);

        expect(screen.getByText("Before")).toBeTruthy();
        expect(container.textContent).toContain("####");
    });

    it("keeps repeated trailing bare heading markers when there is no title line to attach", () => {
        render(<div>{renderContentWithCodeBlocks("Before\n####\n\n#####", lightTheme)}</div>);

        expect(screen.getByText("Before")).toBeTruthy();
        expect(screen.getByText("####")).toBeTruthy();
        expect(screen.getByText("#####")).toBeTruthy();
    });

    it("uses the nearest repeated bare heading marker level before the title line", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\n#####\nNested title", lightTheme)}</div>);

        const heading = screen.getByText("Nested title");
        expect(heading).toBeTruthy();
        expect((heading as HTMLElement).style.fontSize).toBe("0.9em");
        expect(container.textContent).not.toContain("####");
    });

    it("uses the nearest marker level when repeated bare heading markers share one line", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("#### #####\nNested title", lightTheme)}</div>);

        const heading = screen.getByText("Nested title");
        expect(heading).toBeTruthy();
        expect((heading as HTMLElement).style.fontSize).toBe("0.9em");
        expect(container.textContent).not.toContain("####");
    });

    it("does not attach a bare heading marker to a following fenced code block", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\n```ts\nconst ok = true;\n```", lightTheme)}</div>);

        expect(screen.getByText("####")).toBeTruthy();
        expect(container.querySelector("code")?.textContent).toBe("const ok = true;");
    });

    it("does not attach a bare heading marker to a following markdown table", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\n| Name | Status |\n| --- | --- |\n| Alpha | Ready |", lightTheme)}</div>);

        expect(screen.getByText("####")).toBeTruthy();
        expect(container.querySelector("table")).toBeTruthy();
        expect(screen.getByText("Alpha")).toBeTruthy();
    });

    it("does not attach a bare heading marker to a following markdown table without outer pipes", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\nName | Status\n--- | ---\nAlpha | Ready", lightTheme)}</div>);

        expect(screen.getByText("####")).toBeTruthy();
        expect(container.querySelector("table")).toBeTruthy();
        expect(screen.getByText("Name")).toBeTruthy();
        expect(screen.getByText("Alpha")).toBeTruthy();
    });

    it("can attach a bare heading marker to ordinary pipe text that is not a table", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\nInput | Output semantics", lightTheme)}</div>);

        expect(screen.getByText("Input | Output semantics")).toBeTruthy();
        expect(container.querySelector("table")).toBeNull();
        expect(container.textContent).not.toContain("####");
    });

    it("can attach a bare heading marker to escaped pipe text before a separator-looking line", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("####\nInput \\| Output semantics\n--- | ---", lightTheme)}</div>);

        expect(screen.getByText("Input \\| Output semantics")).toBeTruthy();
        expect(container.querySelector("table")).toBeNull();
        expect(container.textContent).not.toContain("####");
    });

    it("does not attach a bare heading marker to a following markdown heading", () => {
        render(<div>{renderContentWithCodeBlocks("####\n### Existing title", lightTheme)}</div>);

        expect(screen.getByText("####")).toBeTruthy();
        expect(screen.getByText("Existing title")).toBeTruthy();
    });

    it("attaches a bare heading marker to a following list-marked title", () => {
        // Digital employees commonly emit section titles as bare ### + "- title".
        const { container } = render(<div>{renderContentWithCodeBlocks("###\n- 北京·城区天气预报", lightTheme)}</div>);

        expect(screen.getByText("北京·城区天气预报")).toBeTruthy();
        expect(container.textContent).not.toContain("###");
        // List marker is consumed into the heading (not left as a bullet row).
        expect(container.textContent).not.toMatch(/^[•·]/m);
    });

    it("attaches a bare heading marker to a unicode-bullet title", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("###\n\u2022 \u4eca\u65e5\u751f\u6d3b\u6307\u6570", lightTheme)}</div>,
        );

        expect(screen.getByText("\u4eca\u65e5\u751f\u6d3b\u6307\u6570")).toBeTruthy();
        expect(container.textContent).not.toContain("###");
    });

    it("renders digital-employee weather tables without a GFM separator", () => {
        const content = [
            "好的，我来查一下北京天气。",
            "|---|---|---|",
            "|---|---|---|",
            "",
            "###",
            "- 北京·城区天气预报（7月24日更新）",
            "| 日期 | 天气 | 温度 | 风力 |",
            "今天 (24日) | 雷阵雨转多云",
            "→| 30°C / 23°C | <3级 |",
            "明天 (25日) | 雷阵雨转多云",
            "→| 30°C / 24°C | <3级 |",
            // No wrap glyph — continuation still starts with "|".
            "周一 (27日) | 多云",
            "| 33°C / 25°C | <3级 |",
            "",
            "###",
            "- 今日生活指数",
            "- 这几天都有雷阵雨，出门一定带伞！",
            "\u2022 \u4f53\u611f\u8f83\u70ed\uff0830\u00b0C\u5de6\u53f3\uff09",
        ].join("\n");

        const { container } = render(<div>{renderContentWithCodeBlocks(content, lightTheme)}</div>);

        // Bare ### should not leak; titles become real headings.
        expect(container.textContent).not.toContain("###");
        expect(screen.getByText("北京·城区天气预报（7月24日更新）")).toBeTruthy();
        expect(screen.getByText("今日生活指数")).toBeTruthy();
        // Orphan separator noise discarded.
        expect(container.textContent).not.toMatch(/\|-{3,}/);
        // Weather grid is a real table with merged split rows (glyph + no-glyph).
        const table = screen.getByTestId("markdown-table") as HTMLTableElement;
        expect(table.querySelectorAll("thead th")).toHaveLength(4);
        expect(table.querySelectorAll("tbody tr")).toHaveLength(3);
        expect(table.textContent).toContain("日期");
        expect(table.textContent).toContain("今天 (24日)");
        expect(table.textContent).toContain("30°C / 23°C");
        expect(table.textContent).toContain("明天 (25日)");
        expect(table.textContent).toContain("周一 (27日)");
        expect(table.textContent).toContain("33°C / 25°C");
        // Remaining list items still render as bullets (ASCII + unicode).
        expect(screen.getByText(/这几天都有雷阵雨/)).toBeTruthy();
        expect(screen.getByText(/\u4f53\u611f\u8f83\u70ed/)).toBeTruthy();
    });

    it("splits compact emoji headings even when the previous text has no punctuation", () => {
        render(<div>{renderContentWithCodeBlocks("晴天###\u{1f4c5}明天\n多云", lightTheme)}</div>);

        expect(screen.getByText("晴天")).toBeTruthy();
        expect(screen.getByText("明天")).toBeTruthy();
        expect(screen.queryByText(/\u{1f4c5}/u)).toBeNull();
        expect(screen.getByText("多云")).toBeTruthy();
    });

    it("splits compact markdown headings after sentence text", () => {
        render(<div>{renderContentWithCodeBlocks("previous text###Next heading", lightTheme)}</div>);

        expect(screen.getByText("previous text")).toBeTruthy();
        expect(screen.getByText("Next heading")).toBeTruthy();
    });

    it("supports compact markdown heading levels without keyword lists", () => {
        render(<div>{renderContentWithCodeBlocks("Intro##Second level\nBody#####Fifth level", lightTheme)}</div>);

        expect(screen.getByText("Intro")).toBeTruthy();
        expect(screen.getByText("Second level")).toBeTruthy();
        expect(screen.getByText("Body")).toBeTruthy();
        expect(screen.getByText("Fifth level")).toBeTruthy();
    });

    it("does not split compact heading markers before digits or punctuation", () => {
        render(<div>{renderContentWithCodeBlocks("issue ##42 and value###.1 remain inline", lightTheme)}</div>);

        expect(screen.getByText("issue ##42 and value###.1 remain inline")).toBeTruthy();
    });

    it("does not split compact heading markers inside inline code", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("Use `foo###bar` then continue", lightTheme)}</div>);

        expect(container.querySelector("code")?.textContent).toBe("foo###bar");
        expect(screen.getByText(/Use/).textContent).toContain("foo###bar");
    });

    it("does not split compact heading markers inside URLs", () => {
        render(<div>{renderContentWithCodeBlocks("See https://example.com/a###anchor now", lightTheme)}</div>);

        const link = screen.getByTestId("markdown-external-link");
        expect(link.textContent).toBe("https://example.com/a###anchor");
        expect(link.getAttribute("href")).toBe("https://example.com/a###anchor");
        expect(screen.getByText(/See/).textContent).toContain("now");
        expect(screen.queryByRole("heading")).toBeNull();
    });

    it("does not split compact heading markers inside markdown links", () => {
        render(<div>{renderContentWithCodeBlocks("Open [foo###bar](https://example.com/a###anchor) now", lightTheme)}</div>);

        expect(screen.getByText(/Open/).textContent).toContain("foo###bar");
        expect(screen.getByText("foo###bar")).toBeTruthy();
    });

    it("does not split compact heading markers inside markdown image syntax", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("Preview ![foo###bar](https://example.com/a###anchor.png) now", lightTheme)}</div>);

        const image = container.querySelector("img") as HTMLImageElement;
        expect(image).toBeTruthy();
        expect(image.alt).toBe("foo###bar");
        expect(image.getAttribute("src")).toContain("a###anchor.png");
        expect(screen.getByText(/Preview/).textContent).toContain("Preview");
        expect(screen.queryByRole("heading")).toBeNull();
    });

    it("opens a cited image in the assistant preview when a host handles it, otherwise zooms", () => {
        const src = "https://upload.wikimedia.org/wikipedia/commons/a/ab/Foo_(bar).png";
        const onPreviewImage = vi.fn(() => true);
        const hosted = render(
            <MarkdownImagePreviewProvider onPreviewImage={onPreviewImage}>
                <div>{renderContentWithCodeBlocks(`![roofline](${src})`, lightTheme)}</div>
            </MarkdownImagePreviewProvider>,
        );
        fireEvent.click(hosted.getByTestId("markdown-image-preview"));
        expect(onPreviewImage).toHaveBeenCalledWith(src, "roofline");
        expect(hosted.queryByTestId("markdown-image-zoom")).toBeNull();
        hosted.unmount();

        const zoomed = render(<div>{renderContentWithCodeBlocks(`![roofline](${src})`, lightTheme)}</div>);
        fireEvent.click(zoomed.getByTestId("markdown-image-preview"));
        expect(zoomed.getByTestId("markdown-image-zoom")).toBeTruthy();
        expect(zoomed.getByTestId("markdown-image-zoom-close")).toBeTruthy();
        const bubble = vi.fn();
        window.addEventListener("keydown", bubble);
        fireEvent.keyDown(window, { key: "Escape" });
        expect(bubble).not.toHaveBeenCalled();
        expect(zoomed.queryByTestId("markdown-image-zoom")).toBeNull();
        window.removeEventListener("keydown", bubble);
    });

    it("does not load a model-authored image from a script or file URL", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("![x](javascript:alert(1))\n![y](file:///tmp/Foo_(bar).png) next", lightTheme)}</div>,
        );
        expect(container.querySelector("img")).toBeNull();
        expect(container.textContent).not.toContain("javascript:");
        expect(container.textContent).not.toContain("file:///");
        expect(container.textContent).not.toContain(".png)");
        expect(container.textContent).toContain("next");
    });

    it("shows a markdown link and opens it in the external browser", () => {
        vi.mocked(BrowserOpenURL).mockClear();
        render(<div>{renderContentWithCodeBlocks("链接：[**](https://en.wikipedia.org/wiki/Roofline_model)", lightTheme)}</div>);
        const link = screen.getByTestId("markdown-external-link");
        expect(link.textContent).toBe("https://en.wikipedia.org/wiki/Roofline_model");
        fireEvent.click(link);
        fireEvent(link, new MouseEvent("auxclick", { bubbles: true, cancelable: true, button: 1 }));
        expect(BrowserOpenURL).toHaveBeenCalledTimes(2);
        expect(BrowserOpenURL).toHaveBeenCalledWith("https://en.wikipedia.org/wiki/Roofline_model");
    });

    it("keeps parentheses inside a file-path link", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("Open [notes](C:\\docs\\file (1).txt) next", lightTheme)}</div>);
        const link = container.querySelector("a");
        expect(link?.getAttribute("title")).toContain("file (1).txt");
        expect(container.textContent).not.toContain(".txt)");
    });

    it("renders emphasis inside a link label", () => {
        render(<div>{renderContentWithCodeBlocks("Read [see **this**](https://example.com) now", lightTheme)}</div>);
        expect(screen.getByText("this").tagName).toBe("STRONG");
    });

    it("does not swallow a fullwidth closing parenthesis after a URL", () => {
        render(<div>{renderContentWithCodeBlocks("见（https://example.com/foo）。", lightTheme)}</div>);
        const link = screen.getByTestId("markdown-external-link");
        expect(link.textContent).toBe("https://example.com/foo");
        expect(link.getAttribute("href")).toBe("https://example.com/foo");
    });

    it("shows a linked image on its own line as a block", () => {
        const src = "https://upload.wikimedia.org/wikipedia/commons/a/ab/Foo_(bar).png";
        const page = "https://en.wikipedia.org/wiki/Roofline_model";
        render(<div>{renderContentWithCodeBlocks(`[![roofline](${src})](${page})`, lightTheme)}</div>);
        expect(screen.getByTestId("markdown-image-caption").textContent).toBe("roofline");
        expect(screen.getByTestId("markdown-external-link").getAttribute("href")).toBe(page);
    });

    it("keeps a linked image as a picture and a separate page link", () => {
        const src = "https://upload.wikimedia.org/wikipedia/commons/a/ab/Foo_(bar).png";
        const page = "https://en.wikipedia.org/wiki/Roofline_model";
        const { container } = render(<div>{renderContentWithCodeBlocks(`[![roofline](${src})](${page})`, lightTheme)}</div>);
        const image = container.querySelector("img") as HTMLImageElement;
        const link = screen.getByTestId("markdown-external-link");
        expect(image.getAttribute("src")).toContain("Foo_(bar).png");
        expect(link.getAttribute("href")).toBe(page);
        expect(link.querySelector("img")).toBeNull();
        expect(container.textContent).not.toContain("](");
    });

    it("does not nest a second link inside a link label", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("[see https://example.com/inner](https://example.com/outer)", lightTheme)}</div>);
        expect(container.querySelectorAll("a")).toHaveLength(1);
        expect(container.querySelector("a")?.textContent).toContain("https://example.com/inner");
        expect(container.querySelector("a")?.getAttribute("href")).toBe("https://example.com/outer");
    });

    it("keeps parentheses inside a markdown link URL", () => {
        vi.mocked(BrowserOpenURL).mockClear();
        const href = "https://upload.wikimedia.org/wikipedia/commons/a/ab/Foo_(bar).png";
        render(<div>{renderContentWithCodeBlocks(`[figure](${href})`, lightTheme)}</div>);
        const link = screen.getByTestId("markdown-external-link");
        expect(link.getAttribute("href")).toContain("Foo_(bar).png");
        fireEvent.click(link);
        expect(vi.mocked(BrowserOpenURL).mock.calls[0][0]).toContain("Foo_(bar).png");
    });

    it("autolinks a bare or bold URL without splitting a hash inside it", () => {
        vi.mocked(BrowserOpenURL).mockClear();
        render(<div>{renderContentWithCodeBlocks("See https://example.com/a###anchor now\n**https://example.com/roofline**", lightTheme)}</div>);
        const links = screen.getAllByTestId("markdown-external-link");
        expect(links[0].textContent).toContain("https://example.com/a###anchor");
        expect(screen.queryByRole("heading")).toBeNull();
        fireEvent.click(links[1]);
        expect(BrowserOpenURL).toHaveBeenCalledWith("https://example.com/roofline");
    });

    it("does not split compact heading markers inside inline emphasis", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("Keep **foo###bar** and *baz###qux* inline", lightTheme)}</div>);

        expect(container.querySelector("strong")?.textContent).toBe("foo###bar");
        expect(container.querySelector("em")?.textContent).toBe("baz###qux");
    });

    it("does not corrupt text that resembles protected markdown placeholder tokens", () => {
        render(<div>{renderContentWithCodeBlocks("Keep __MACLAW_MD_PROTECTED__0__ and `foo###bar`", lightTheme)}</div>);

        expect(screen.getByText(/Keep/).textContent).toContain("__MACLAW_MD_PROTECTED__0__");
        expect(screen.getByText(/Keep/).textContent).toContain("foo###bar");
    });

    it("does not treat ordinary hashtags as compact markdown headings", () => {
        render(<div>{renderContentWithCodeBlocks("#topic remains inline", lightTheme)}</div>);

        expect(screen.getByText("#topic remains inline")).toBeTruthy();
    });

    it("does not treat C# text as a compact markdown heading", () => {
        render(<div>{renderContentWithCodeBlocks("熟悉 C# 开发和 .NET", lightTheme)}</div>);

        expect(screen.getByText("熟悉 C# 开发和 .NET")).toBeTruthy();
    });

    it("does not split a single capability icon used inline; decorative mark is stripped", () => {
        render(<div>{renderContentWithCodeBlocks("Open the \u{1f4c1} folder", lightTheme)}</div>);

        // Single mid-sentence pictograph is not rewritten into a list item.
        expect(screen.queryByText(/^- /)).toBeNull();
        // Decorative folder mark is stripped (product UI: no emoji chrome).
        expect(screen.getByText("Open the folder")).toBeTruthy();
        expect(screen.queryByText(/\u{1f4c1}/u)).toBeNull();
    });

    it("does not rewrite escaped separators inside Windows paths", () => {
        render(<div>{renderContentWithCodeBlocks("Open C:\\Users\\demo\\notes\\report.pdf then continue", lightTheme)}</div>);

        expect(screen.getByTitle("C:\\Users\\demo\\notes\\report.pdf")).toBeTruthy();
        expect(screen.queryByText("Users")).toBeNull();
    });

    it("renders single-quoted Windows folder paths in bold text as clickable links", () => {
        render(<div>{renderContentWithCodeBlocks("Saved to: **'C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\'**", lightTheme)}</div>);

        const link = screen.getByTitle("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
        expect(link.tagName).toBe("A");
        expect(link.textContent).toContain("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
        expect(link.textContent).not.toContain("'");
        fireEvent.click(link);
        expect(openFileOrShowInFolderMock).toHaveBeenCalledWith("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
    });

    it("renders single-quoted bare Windows folder paths as clickable links", () => {
        render(<div>{renderContentWithCodeBlocks("Saved to: 'C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\', open it.", lightTheme)}</div>);

        const link = screen.getByTitle("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
        expect(link.tagName).toBe("A");
        fireEvent.click(link);
        expect(openFileOrShowInFolderMock).toHaveBeenCalledWith("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
    });

    it("renders single-quoted Windows file paths as clickable links", () => {
        render(<div>{renderContentWithCodeBlocks("Saved file: 'C:\\Users\\ma139\\Desktop\\report.pdf', open it.", lightTheme)}</div>);

        const link = screen.getByTitle("C:\\Users\\ma139\\Desktop\\report.pdf");
        expect(link.tagName).toBe("A");
        expect(link.textContent).not.toContain("'");
        fireEvent.click(link);
        expect(openFileOrShowInFolderMock).toHaveBeenCalledWith("C:\\Users\\ma139\\Desktop\\report.pdf");
    });

    it("keeps sentence punctuation out of quoted Windows path links", () => {
        render(<div>{renderContentWithCodeBlocks("Saved file: **'C:\\Users\\ma139\\Desktop\\report.pdf'.**", lightTheme)}</div>);

        const link = screen.getByTitle("C:\\Users\\ma139\\Desktop\\report.pdf");
        expect(link.tagName).toBe("A");
        expect(link.textContent).toContain("C:\\Users\\ma139\\Desktop\\report.pdf");
        expect(link.textContent).not.toContain("'");
    });

    it("uses the cleaned path when falling back to ShowItemInFolder", async () => {
        openFileOrShowInFolderMock.mockRejectedValueOnce(new Error("open failed"));
        render(<div>{renderContentWithCodeBlocks("Saved to: 'C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\', open it.", lightTheme)}</div>);

        fireEvent.click(screen.getByTitle("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\"));

        await waitFor(() => {
            expect(showItemInFolderMock).toHaveBeenCalledWith("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
        });
    });

    it("renders portable home paths (~/) as clickable links", () => {
        render(<div>{renderContentWithCodeBlocks("工作目录：~/.maclaw/workspace/self_evolving_papers/", lightTheme)}</div>);

        const link = screen.getByTitle("~/.maclaw/workspace/self_evolving_papers/");
        expect(link.tagName).toBe("A");
        fireEvent.click(link);
        expect(openFileOrShowInFolderMock).toHaveBeenCalledWith("~/.maclaw/workspace/self_evolving_papers/");
    });

    it("renders Windows-style home paths (~\\) as clickable links", () => {
        render(<div>{renderContentWithCodeBlocks("Open ~\\.maclaw\\workspace\\notes", lightTheme)}</div>);

        const link = screen.getByTitle("~\\.maclaw\\workspace\\notes");
        expect(link.tagName).toBe("A");
        fireEvent.click(link);
        expect(openFileOrShowInFolderMock).toHaveBeenCalledWith("~\\.maclaw\\workspace\\notes");
    });

    it("opens a cloud workspace file from the local cache", async () => {
        const path = "C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant_default\\cws_abc\\docs\\a.md";
        const revealed: string[] = [];
        const onReveal = (event: Event) => {
            revealed.push(String((event as CustomEvent<{ projectPath?: string }>).detail?.projectPath || ""));
        };
        window.addEventListener("ai-reveal-cloud-workspace-files", onReveal);
        try {
            render(<div>{renderContentWithCodeBlocks(`Saved file: '${path}'`, lightTheme)}</div>);
            const link = screen.getByTitle("docs/a.md");
            expect(link.textContent).toBe("docs/a.md");
            fireEvent.click(link);
            await waitFor(() => {
                expect(openFileOrShowInFolderMock).toHaveBeenCalledWith(path);
            });
            expect(showItemInFolderMock).not.toHaveBeenCalled();
            expect(revealed).toEqual([]);
        } finally {
            window.removeEventListener("ai-reveal-cloud-workspace-files", onReveal);
        }
    });

    it("opens a cloud workspace root in the in-app file browser", () => {
        const path = "C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant_default\\cws_abc\\";
        const revealed: string[] = [];
        const onReveal = (event: Event) => {
            revealed.push(String((event as CustomEvent<{ projectPath?: string }>).detail?.projectPath || ""));
        };
        window.addEventListener("ai-reveal-cloud-workspace-files", onReveal);
        try {
            render(<div>{renderContentWithCodeBlocks(`Workspace: '${path}'`, lightTheme)}</div>);
            const link = screen.getByTitle("cloud");
            fireEvent.click(link);
            expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
            expect(revealed).toEqual(["C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc"]);
        } finally {
            window.removeEventListener("ai-reveal-cloud-workspace-files", onReveal);
        }
    });

    it("falls back to the in-app file browser when the cache file cannot be opened", async () => {
        openFileOrShowInFolderMock.mockRejectedValueOnce(new Error("missing"));
        const path = "C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant_default\\cws_abc\\book.pdf";
        const revealed: string[] = [];
        const onReveal = (event: Event) => {
            revealed.push(String((event as CustomEvent<{ projectPath?: string }>).detail?.projectPath || ""));
        };
        window.addEventListener("ai-reveal-cloud-workspace-files", onReveal);
        try {
            render(<div>{renderContentWithCodeBlocks(`Saved file: '${path}'`, lightTheme)}</div>);
            fireEvent.click(screen.getByTitle("book.pdf"));
            await waitFor(() => {
                expect(revealed).toEqual(["C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_abc"]);
            });
        } finally {
            window.removeEventListener("ai-reveal-cloud-workspace-files", onReveal);
        }
    });

    it("opens the saved-file chrome link from the cloud workspace cache", async () => {
        const path = "C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant_default\\cws_abc\\人工智能数学入门教程.pdf";
        render(<div>{renderMessage({
            id: "saved-cloud-pdf",
            role: "assistant",
            content: "PDF已成功发送",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        fireEvent.click(screen.getByTitle("人工智能数学入门教程.pdf"));
        await waitFor(() => {
            expect(openFileOrShowInFolderMock).toHaveBeenCalledWith(path);
        });
    });

    it("opens the saved document with the system handler from View document", async () => {
        const path = "C:\\Users\\me\\report.docx";
        render(<div>{renderMessage({
            id: "saved-local-view",
            role: "assistant",
            content: "文档已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        fireEvent.click(screen.getByTestId("task-result-view-btn"));
        await waitFor(() => {
            expect(openFileOrShowInFolderMock).toHaveBeenCalledWith(path);
        });
        expect(exportTaskResultFileMock).not.toHaveBeenCalled();
    });

    it("exports the saved document through a save dialog without opening it", async () => {
        const path = "C:\\Users\\me\\report.docx";
        render(<div>{renderMessage({
            id: "saved-local-export",
            role: "assistant",
            content: "文档已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        fireEvent.click(screen.getByTestId("task-result-export-btn"));
        await waitFor(() => {
            expect(exportTaskResultFileMock).toHaveBeenCalledWith(path);
        });
        expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
        await waitFor(() => {
            expect(screen.getByTestId("task-result-export-btn").textContent).toBe("已导出");
        });
    });

    it("reveals the file in Explorer instead of opening it", () => {
        const path = "C:\\Users\\me\\report.docx";
        render(<div>{renderMessage({
            id: "saved-local-reveal",
            role: "assistant",
            content: "文档已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        fireEvent.click(screen.getByTestId("task-result-reveal-btn"));
        expect(showItemInFolderMock).toHaveBeenCalledWith(path);
        expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
    });

    it("gives every artifact its own action row in multi-file results", () => {
        const first = "C:\\Users\\me\\deck.pptx";
        const second = "C:\\Users\\me\\speech.docx";
        render(<div>{renderMessage({
            id: "saved-local-multi",
            role: "assistant",
            content: "文档已生成",
            localFilePaths: [first, second],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        expect(screen.getByTestId("task-result-reveal-btn")).toBeTruthy();
        expect(screen.getByTestId("task-result-export-btn-1")).toBeTruthy();
        fireEvent.click(screen.getByTestId("task-result-reveal-btn-1"));
        expect(showItemInFolderMock).toHaveBeenCalledWith(second);
        expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
    });

    it("dispatches an in-app preview event from the task-result Preview button", () => {
        const path = "F:\\个人介绍\\布偶小猫5岁生日.pptx";
        const seen: string[] = [];
        const onPreview = (event: Event) => {
            seen.push(String((event as CustomEvent<{ path?: string }>).detail?.path || ""));
        };
        window.addEventListener("maclaw:preview-task-result", onPreview);
        try {
            render(<div>{renderMessage({
                id: "saved-local-pptx-preview",
                role: "assistant",
                content: "PPT已生成",
                localFilePath: path,
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

            const previewBtn = screen.getByTestId("task-result-preview-btn");
            expect(previewBtn.textContent).toBe("预览");
            fireEvent.click(previewBtn);
            expect(seen).toEqual([path]);
            expect(openFileOrShowInFolderMock).not.toHaveBeenCalled();
        } finally {
            window.removeEventListener("maclaw:preview-task-result", onPreview);
        }
    });

    it("previews the document when a log is listed ahead of it", () => {
        const logPath = "C:\\Users\\me\\ha-full-run19.log";
        const notesPath = "C:\\Users\\me\\notes.txt";
        const docPath = "C:\\Users\\me\\report.docx";
        const seen: string[] = [];
        const onPreview = (event: Event) => {
            seen.push(String((event as CustomEvent<{ path?: string }>).detail?.path || ""));
        };
        window.addEventListener("maclaw:preview-task-result", onPreview);
        try {
            render(<div>{renderMessage({
                id: "saved-log-then-doc",
                role: "assistant",
                content: "部署已完成。",
                localFilePaths: [logPath, notesPath, docPath],
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

            expect(screen.getByText("report.docx")).toBeTruthy();
            expect(screen.queryByText("notes.txt")).toBeNull();
            fireEvent.click(screen.getByTestId("task-result-preview-btn"));
            expect(seen).toEqual([docPath]);
            expect(screen.getByTestId("task-result-preview-btn-1")).toBeTruthy();
        } finally {
            window.removeEventListener("maclaw:preview-task-result", onPreview);
        }
    });

    it("uploads a saved task-result file to the mobile library from the action row", async () => {
        importMobileDocumentFromPathMock.mockClear();
        const path = "C:\\Users\\me\\report.pptx";
        render(<div>{renderMessage({
            id: "saved-local-pptx",
            role: "assistant",
            content: "PPT已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        const uploadBtn = screen.getByRole("button", { name: "上传云盘" });
        const revealBtn = screen.getByTestId("task-result-reveal-btn");
        expect(uploadBtn.textContent).toBe("上传云盘");
        expect(uploadBtn.parentElement).toBe(revealBtn.parentElement);
        expect(revealBtn.nextElementSibling).toBe(uploadBtn);
        expect(uploadBtn.closest(".mc-task-artifact-item__head")).toBeNull();
        fireEvent.click(uploadBtn);
        await waitFor(() => {
            expect(importMobileDocumentFromPathMock).toHaveBeenCalledWith(path);
        });
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("已上传");
        });
        expect(uploadBtn.getAttribute("aria-disabled")).toBe("true");
        fireEvent.click(uploadBtn);
        expect(importMobileDocumentFromPathMock).toHaveBeenCalledTimes(1);
    });

    it("shows an error state when the mobile library upload fails", async () => {
        importMobileDocumentFromPathMock.mockClear();
        importMobileDocumentFromPathMock.mockRejectedValueOnce(new Error("hub unreachable"));
        const path = "C:\\Users\\me\\report.docx";
        render(<div>{renderMessage({
            id: "saved-local-docx",
            role: "assistant",
            content: "文档已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        const uploadBtn = screen.getByRole("button", { name: "上传云盘" });
        fireEvent.click(uploadBtn);
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("上传失败");
        });
        expect(uploadBtn.title).toContain("hub unreachable");
    });

    it("says the file is already in the cloud drive when the upload is a duplicate", async () => {
        importMobileDocumentFromPathMock.mockClear();
        importMobileDocumentFromPathMock.mockResolvedValueOnce({ id: "draft-dup", duplicate: true });
        render(<div>{renderMessage({
            id: "saved-local-dup",
            role: "assistant",
            content: "文档已生成",
            localFilePath: "C:\\Users\\me\\same.docx",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        const uploadBtn = screen.getByRole("button", { name: "上传云盘" });
        fireEvent.click(uploadBtn);
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("已在云盘");
        });
        expect(uploadBtn.title).toContain("未再次上传");
    });

    it("explains a signed-out cloud upload in Chinese", async () => {
        importMobileDocumentFromPathMock.mockClear();
        importMobileDocumentFromPathMock.mockRejectedValueOnce(new Error("MaClaw Hub login is required to share documents to Mobile"));
        render(<div>{renderMessage({
            id: "saved-local-signed-out",
            role: "assistant",
            content: "文档已生成",
            localFilePath: "C:\\Users\\me\\need-login.docx",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        const uploadBtn = screen.getByRole("button", { name: "上传云盘" });
        fireEvent.click(uploadBtn);
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("上传失败");
        });
        expect(uploadBtn.title).toBe("需要先在主窗口登录，才能上传到云盘");
    });

    it("does not render the mobile library upload button for cloud workspace files", () => {
        const path = "C:\\Users\\me\\.maclaw\\data\\cloud-workspaces\\tenant_default\\cws_abc\\book.pdf";
        render(<div>{renderMessage({
            id: "saved-cloud-no-upload",
            role: "assistant",
            content: "PDF已成功发送",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        expect(screen.queryByRole("button", { name: "上传云盘" })).toBeNull();
    });

    it("retries the mobile library upload after a failure", async () => {
        importMobileDocumentFromPathMock.mockClear();
        importMobileDocumentFromPathMock.mockRejectedValueOnce(new Error("hub unreachable"));
        const path = "C:\\Users\\me\\retry.xlsx";
        render(<div>{renderMessage({
            id: "saved-local-retry",
            role: "assistant",
            content: "表格已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        const uploadBtn = screen.getByRole("button", { name: "上传云盘" });
        fireEvent.click(uploadBtn);
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("上传失败");
        });

        fireEvent.click(uploadBtn);
        await waitFor(() => {
            expect(importMobileDocumentFromPathMock).toHaveBeenCalledTimes(2);
        });
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("已上传");
        });
    });

    it("ignores extra clicks while a mobile library upload is in flight", async () => {
        importMobileDocumentFromPathMock.mockClear();
        let resolveUpload: ((value: { id: string }) => void) | undefined;
        importMobileDocumentFromPathMock.mockImplementationOnce(() => new Promise((resolve) => { resolveUpload = resolve; }));
        const path = "C:\\Users\\me\\slow.pptx";
        render(<div>{renderMessage({
            id: "saved-local-slow",
            role: "assistant",
            content: "PPT已生成",
            localFilePath: path,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "文件已保存", "zh", false)}</div>);

        const uploadBtn = screen.getByRole("button", { name: "上传云盘" }) as HTMLButtonElement;
        fireEvent.click(uploadBtn);
        fireEvent.click(uploadBtn);
        fireEvent.click(uploadBtn);
        expect(importMobileDocumentFromPathMock).toHaveBeenCalledTimes(1);
        expect(uploadBtn.disabled).toBe(true);

        resolveUpload?.({ id: "draft-2" });
        await waitFor(() => {
            expect(uploadBtn.textContent).toBe("已上传");
        });
    });

    it("renders bare home directories inside code blocks as clickable links", () => {
        render(<div>{renderContentWithCodeBlocks("```text\n~/.maclaw/workspace/self_evolving_papers/\n```", lightTheme)}</div>);

        const link = screen.getByTitle("~/.maclaw/workspace/self_evolving_papers/");
        expect(link.tagName).toBe("A");
        fireEvent.click(link);
        expect(openFileOrShowInFolderMock).toHaveBeenCalledWith("~/.maclaw/workspace/self_evolving_papers/");
    });

    it("renders single-quoted Windows paths inside code blocks without keeping quote wrappers", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("```text\n'C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\'\n```", lightTheme)}</div>);

        const link = screen.getByTitle("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
        expect(link.tagName).toBe("A");
        expect(container.querySelector("code")?.textContent).toBe("C:\\Users\\ma139\\Desktop\\2602.06052v3_pages\\");
    });

    it("renders GitHub-style pipe tables without leading outer pipes", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Name | Status\n--- | ---\nAlpha | Ready\nBeta | Waiting", lightTheme)}</div>
        );

        expect(container.querySelector("table")).toBeTruthy();
        expect(screen.getByText("Name")).toBeTruthy();
        expect(screen.getByText("Ready")).toBeTruthy();
        expect(screen.getByText("Waiting")).toBeTruthy();
    });

    it("keeps table header and body columns aligned when cells contain long text", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Title | Content\n--- | ---\nLong | ThisIsAVeryLongUnbrokenDigitalEmployeeTableCellThatShouldWrapInsideItsColumn", lightTheme)}</div>
        );

        const table = container.querySelector("table") as HTMLTableElement;
        const wrapper = screen.getByTestId("markdown-table-block") as HTMLElement;
        const th = container.querySelector("th") as HTMLTableCellElement;
        const td = container.querySelector("td") as HTMLTableCellElement;
        expect(wrapper.style.width).toBe("100%");
        expect(wrapper.style.minWidth).toBe("0px");
        expect(wrapper.style.boxSizing).toBe("border-box");
        expect(wrapper.style.overflowX).toBe("auto");
        expect(wrapper.style.overscrollBehaviorX).toBe("contain");
        expect(table.style.tableLayout).toBe("fixed");
        expect(table.style.minWidth).toBe("360px");
        expect(th.style.overflowWrap).toBe("break-word");
        expect(td.style.verticalAlign).toBe("top");
    });

    it("preserves extra body columns so cells do not shift under the wrong header", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Name | Status\n--- | ---\nAlpha | Ready | Notes", lightTheme)}</div>
        );

        expect(container.querySelectorAll("th")).toHaveLength(3);
        expect(container.querySelectorAll("td")).toHaveLength(3);
        expect(screen.getByText("Notes")).toBeTruthy();
    });

    it("repairs streamed table rows whose leading cell arrives on a separate line", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("日期 | 天气 | 气温 | 风力\n--- | --- | --- | ---\n|今天|\n|- 阴转雷阵雨 | 24~29°C | 东风 1-3级|\n|明天|\n|- 小雨转多云 | 24~32°C | 东北风 1-3级|", lightTheme)}</div>
        );

        const rows = Array.from(container.querySelectorAll("tbody tr"));
        expect(rows).toHaveLength(2);
        expect(Array.from(rows[0].querySelectorAll("td")).map(cell => cell.textContent)).toEqual(["今天", "- 阴转雷阵雨", "24~29°C", "东风 1-3级"]);
        expect(Array.from(rows[1].querySelectorAll("td")).map(cell => cell.textContent)).toEqual(["明天", "- 小雨转多云", "24~32°C", "东北风 1-3级"]);
    });

    it("repairs weather-style split rows with continuation markers (→ / -)", () => {
        // Digital employees often emit one forecast day as two partial rows:
        // date+condition, then "→" / "-" plus temperature and wind.
        const markdown = [
            "| 日期 | 天气 | 温度 | 风力 |",
            "| --- | --- | --- | --- |",
            "| 今天 (14日) | 多云转晴 |",
            "| → | 34°C / 22°C | <3级 |",
            "| 明天 (15日) | 晴 |",
            "| - | 35°C / 23°C | <3级 |",
            "| 后天 (16日) | 晴转多云 |",
            "| → | 34°C / 24°C | <3级 |",
        ].join("\n");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(markdown, lightTheme)}</div>
        );

        const rows = Array.from(container.querySelectorAll("tbody tr"));
        expect(rows).toHaveLength(3);
        expect(Array.from(rows[0].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "今天 (14日)", "多云转晴", "34°C / 22°C", "<3级",
        ]);
        expect(Array.from(rows[1].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "明天 (15日)", "晴", "35°C / 23°C", "<3级",
        ]);
        expect(Array.from(rows[2].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "后天 (16日)", "晴转多云", "34°C / 24°C", "<3级",
        ]);
        // Continuation markers must not appear as a date-column value.
        const cellTexts = Array.from(container.querySelectorAll("td")).map(cell => cell.textContent || "");
        expect(cellTexts.some(text => text === "→" || text === "-")).toBe(false);
    });

    it("without a wrap marker only merges the classic 1+(N-1) streamed form", () => {
        // Two independent short rows must stay separate (key|val style tables).
        const independent = [
            "| Key | Val | Key2 | Val2 |",
            "| --- | --- | --- | --- |",
            "| alpha | 1 |",
            "| beta | 2 |",
        ].join("\n");
        const { container: independentContainer } = render(
            <div>{renderContentWithCodeBlocks(independent, lightTheme)}</div>
        );
        expect(independentContainer.querySelectorAll("tbody tr")).toHaveLength(2);

        // Classic label-then-rest still merges without a marker.
        const classic = [
            "日期 | 天气 | 温度 | 风力",
            "--- | --- | --- | ---",
            "| 17日 (周五) |",
            "| 多云转雷阵雨 | 34°C / 22°C | <3级 |",
        ].join("\n");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(classic, lightTheme)}</div>
        );
        const rows = Array.from(container.querySelectorAll("tbody tr"));
        expect(rows).toHaveLength(1);
        expect(Array.from(rows[0].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "17日 (周五)", "多云转雷阵雨", "34°C / 22°C", "<3级",
        ]);
    });

    it("keeps list-prefixed pipe rows inside the table and repairs them", () => {
        // Day-20 style tails: model switches to "- cell | cell" mid-forecast.
        const markdown = [
            "| 日期 | 天气 | 温度 | 风力 |",
            "| --- | --- | --- | --- |",
            "| 19日 (周日) | 多云 |",
            "| - | 30°C / 21°C | <3级 |",
            "- 20日 (周一) | 雷阵雨转多云 |",
            "- → | 29°C / 22°C | <3级 |",
            "1. 21日 (周二) | 晴 |",
            "2. → | 28°C / 20°C | <3级 |",
        ].join("\n");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(markdown, lightTheme)}</div>
        );

        const rows = Array.from(container.querySelectorAll("tbody tr"));
        expect(rows).toHaveLength(3);
        expect(Array.from(rows[0].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "19日 (周日)", "多云", "30°C / 21°C", "<3级",
        ]);
        expect(Array.from(rows[1].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "20日 (周一)", "雷阵雨转多云", "29°C / 22°C", "<3级",
        ]);
        expect(Array.from(rows[2].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "21日 (周二)", "晴", "28°C / 20°C", "<3级",
        ]);
        expect(container.textContent || "").not.toMatch(/•\s*20日/);
    });

    it("does not treat leading empty cells alone as a wrap marker for multi-cell joins", () => {
        // Without a glyph marker, "| a | b |" + "|  | c | d |" must stay two rows.
        const markdown = [
            "| Key | Val | Key2 | Val2 |",
            "| --- | --- | --- | --- |",
            "| alpha | 1 |",
            "|  | beta | 2 |",
        ].join("\n");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(markdown, lightTheme)}</div>
        );
        expect(container.querySelectorAll("tbody tr")).toHaveLength(2);
    });

    it("repairs split rows that pad trailing empty cells on either half", () => {
        const markdown = [
            "| 日期 | 天气 | 温度 | 风力 |",
            "| --- | --- | --- | --- |",
            "| 今天 (14日) | 多云转晴 | |",
            "| → | 34°C / 22°C | <3级 | |",
        ].join("\n");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(markdown, lightTheme)}</div>
        );

        const rows = Array.from(container.querySelectorAll("tbody tr"));
        expect(rows).toHaveLength(1);
        expect(Array.from(rows[0].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "今天 (14日)", "多云转晴", "34°C / 22°C", "<3级",
        ]);
    });

    it("does not glue two complete body rows that already fill the columns", () => {
        const markdown = [
            "| 日期 | 天气 | 温度 | 风力 |",
            "| --- | --- | --- | --- |",
            "| 今天 | 晴 | 30°C | <3级 |",
            "| 明天 | 雨 | 28°C | 3-4级 |",
        ].join("\n");
        const { container } = render(
            <div>{renderContentWithCodeBlocks(markdown, lightTheme)}</div>
        );

        const rows = Array.from(container.querySelectorAll("tbody tr"));
        expect(rows).toHaveLength(2);
        expect(Array.from(rows[0].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "今天", "晴", "30°C", "<3级",
        ]);
        expect(Array.from(rows[1].querySelectorAll("td")).map(cell => cell.textContent)).toEqual([
            "明天", "雨", "28°C", "3-4级",
        ]);
    });

    it("does not treat weather text that starts with a dash as a wrap marker", () => {
        // "- 阴转雷阵雨" is real cell content, not a pure "-" continuation glyph.
        const { container } = render(
            <div>{renderContentWithCodeBlocks("日期 | 天气 | 气温 | 风力\n--- | --- | --- | ---\n|今天|\n|- 阴转雷阵雨 | 24~29°C | 东风 1-3级|", lightTheme)}</div>
        );

        const cells = Array.from(container.querySelectorAll("tbody td")).map(cell => cell.textContent);
        expect(cells).toEqual(["今天", "- 阴转雷阵雨", "24~29°C", "东风 1-3级"]);
    });

    it("preserves escaped pipes and backslashes while repairing streamed table rows", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("日期 | 天气 | 路径\n--- | --- | ---\n|今天|\n|雷雨\\|大风 | C:\\weather\\today|", lightTheme)}</div>
        );

        const cells = Array.from(container.querySelectorAll("tbody td")).map(cell => cell.textContent);
        expect(cells).toEqual(["今天", "雷雨|大风", "C:\\weather\\today"]);
    });

    it("keeps escaped pipes inside table cells", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Name | Note\n--- | ---\nAlpha | A \\| B", lightTheme)}</div>
        );

        expect(container.querySelectorAll("th")).toHaveLength(2);
        expect(container.querySelectorAll("td")).toHaveLength(2);
        expect(screen.getByText("A | B")).toBeTruthy();
    });

    it("keeps escaped trailing pipes inside table cells", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Name | Note\n--- | ---\nAlpha | Ends with \\|", lightTheme)}</div>
        );

        expect(container.querySelectorAll("td")).toHaveLength(2);
        expect(screen.getByText("Ends with |")).toBeTruthy();
    });

    it("uses markdown table alignment markers for headers and cells", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Name | Count | Score\n:--- | ---: | :---:\nAlpha | 12 | 98", lightTheme)}</div>
        );

        const headers = Array.from(container.querySelectorAll("th"));
        const cells = Array.from(container.querySelectorAll("td"));
        expect(headers.map(cell => (cell as HTMLElement).style.textAlign)).toEqual(["left", "right", "center"]);
        expect(cells.map(cell => (cell as HTMLElement).style.textAlign)).toEqual(["left", "right", "center"]);
    });

    it("renders escaped-newline GitHub-style pipe tables from digital employee text", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("Name | Status\\n--- | ---\\nAlpha | Ready", lightTheme)}</div>
        );

        expect(container.querySelector("table")).toBeTruthy();
        expect(screen.getByText("Alpha")).toBeTruthy();
    });

    it("keeps ordinary pipe text as a plain line when it is not a markdown table", () => {
        const { container } = render(<div>{renderContentWithCodeBlocks("Use A | B as a label", lightTheme)}</div>);

        expect(container.querySelector("table")).toBeNull();
        expect(screen.getByText("Use A | B as a label")).toBeTruthy();
    });

    it("renders compact digital-employee pipe tables that lost line breaks", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("北京天气|项目|详情|---|---|天气|小阵雨|温度|17C", lightTheme)}</div>
        );

        expect(container.querySelector("table")).toBeTruthy();
        expect(screen.getByText("项目")).toBeTruthy();
        expect(screen.getByText("小阵雨")).toBeTruthy();
    });

    it("renders compact tables with doubled pipe row boundaries", () => {
        const { container } = render(
            <div>{renderContentWithCodeBlocks("||项目详情|---|---||天气|小阵雨||湿度|100%", lightTheme)}</div>
        );

        expect(container.querySelector("table")).toBeTruthy();
        expect(screen.getByText("天气")).toBeTruthy();
        expect(screen.getByText("100%")).toBeTruthy();
    });

    it("repairs prose accidentally placed in the first table header by structure", () => {
        render(
            <div>{renderContentWithCodeBlocks("| This introductory sentence should be outside the grid | Column A | Column B |\n| --- | --- | --- |\n| Alpha | Beta | trailing note |", lightTheme)}</div>
        );

        const prefix = screen.getByTestId("markdown-table-prefix") as HTMLElement;
        const note = screen.getByTestId("markdown-table-note") as HTMLElement;
        expect(prefix.textContent).toContain("introductory sentence");
        expect(prefix.style.overflowWrap).toBe("break-word");
        expect(note.textContent).toContain("trailing note");
        expect(note.style.overflowWrap).toBe("break-word");
        expect(screen.getByText("Column A")).toBeTruthy();
        expect(screen.getByTestId("markdown-table").querySelector("thead")?.textContent).not.toContain("introductory sentence");
    });

    it("keeps long title-like table headers inside normal tables", () => {
        render(
            <div>{renderContentWithCodeBlocks("| Internationalization Compatibility Matrix | Column A | Column B |\n| --- | --- | --- |\n| Alpha | Beta | Gamma |", lightTheme)}</div>
        );

        expect(screen.queryByTestId("markdown-table-prefix")).toBeNull();
        expect(screen.getByText("Internationalization Compatibility Matrix")).toBeTruthy();
    });
});

describe("renderMessage user attachment chips", () => {
    const imageAttachment = {
        filePath: "D:\\tmp\\paste_1.png",
        fileName: "paste_1.png",
        extension: ".png",
        isImage: true,
        thumbnailDataUrl: "blob:maclaw/pasted-image",
    };

    beforeEach(() => {
        attachmentPreviewDataURLMock.mockClear();
        attachmentFullDataURLMock.mockClear();
    });

    it("opens a full-image preview from an attached image and closes it again", async () => {
        render(<div>{renderMessage({
            id: "with-image",
            role: "user",
            content: "看看这张图",
            attachments: [imageAttachment],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        fireEvent.click(await screen.findByTestId("attachment-image-thumbnail"));
        await waitFor(() => {
            expect(screen.getByTestId("attachment-image-preview-image").getAttribute("src")).toBe("data:image/png;base64,HOSTFULL");
        });
        expect(attachmentFullDataURLMock).toHaveBeenCalledWith(imageAttachment.filePath);

        fireEvent.click(screen.getByTestId("attachment-image-preview-close"));
        await waitFor(() => expect(screen.queryByTestId("attachment-image-preview-overlay")).toBeNull());
    });

    it("uses the saved attachment preview instead of a transient composer object URL", async () => {
        render(<div>{renderMessage({
            id: "revoked-image",
            role: "user",
            content: "",
            attachments: [imageAttachment],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const chipImage = (await screen.findByTestId("attachment-image-thumbnail")).querySelector("img") as HTMLImageElement;
        expect(chipImage.getAttribute("src")).toBe("data:image/png;base64,HOSTTHUMB");

        expect(attachmentPreviewDataURLMock).toHaveBeenCalledWith(imageAttachment.filePath);
    });

    it("does not briefly show a file-type badge while the saved image preview is loading", () => {
        let resolvePreview: (value: string) => void = () => undefined;
        attachmentPreviewDataURLMock.mockImplementationOnce(() => new Promise<string>((resolve) => { resolvePreview = resolve; }));
        render(<div>{renderMessage({
            id: "loading-image",
            role: "user",
            content: "",
            attachments: [imageAttachment],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        expect(screen.getByLabelText("paste_1.png").textContent).toBe("");
        resolvePreview("data:image/png;base64,HOSTTHUMB");
    });

    it("falls back to the type badge when the resolved thumbnail bytes cannot decode", async () => {
        attachmentPreviewDataURLMock.mockResolvedValueOnce("data:image/png;base64,NOTREALLYAPNG");
        render(<div>{renderMessage({
            id: "broken-image",
            role: "user",
            content: "看看这张图",
            attachments: [imageAttachment],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const thumbnail = await screen.findByTestId("attachment-image-thumbnail");
        fireEvent.error((thumbnail.querySelector("img") as HTMLImageElement));

        const badge = screen.getByLabelText("paste_1.png");
        expect(badge.textContent).toBe("PNG");
        expect(screen.queryByTestId("attachment-image-thumbnail")).toBeNull();
    });

    it("hides the file-picker prompt block and still previews the image it carried", async () => {
        const marker = "[用户选择的本地文件路径]";
        const instruction = "For image files, the host sends them directly to a vision-capable model when available. Analyze attached images first; do not re-capture them or use read_file on image bytes.";
        const outgoing = `看看这张图\n\n${marker}\nD:\\tmp\\paste_1.png\n${instruction}`;
        render(<div>{renderMessage({
            id: "injected-first-turn",
            role: "user",
            content: outgoing,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const bubble = screen.getByTestId("assistant-chat-user-bubble-injected-first-turn");
        expect(bubble.textContent).toContain("看看这张图");
        expect(bubble.textContent).not.toContain(marker);
        expect(bubble.textContent).not.toContain("Analyze attached images first");
        expect(bubble.textContent).not.toContain("D:\\tmp\\paste_1.png");

        const thumbnail = await screen.findByTestId("attachment-image-thumbnail");
        expect((thumbnail.querySelector("img") as HTMLImageElement).getAttribute("src")).toBe("data:image/png;base64,HOSTTHUMB");
        expect(attachmentPreviewDataURLMock).toHaveBeenCalledWith("D:\\tmp\\paste_1.png");

        fireEvent.click(thumbnail);
        await waitFor(() => {
            expect(screen.getByTestId("attachment-image-preview-image").getAttribute("src")).toBe("data:image/png;base64,HOSTFULL");
        });
    });

    it("shows an attached PDF as a static quarter-size shot", async () => {
        render(<div>{renderMessage({
            id: "with-pdf",
            role: "user",
            content: "看看规格书",
            attachments: [{
                filePath: "D:\\docs\\ZJ-3528.pdf",
                fileName: "ZJ-3528.pdf",
                extension: ".pdf",
                isImage: false,
            }],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const shot = await screen.findByTestId("attachment-document-shot");
        expect(shot.getAttribute("data-shot-width")).toBe("160");
        expect(shot.getAttribute("data-shot-height")).toBe("120");
        expect(shot.style.width).toBe("160px");
        expect(shot.style.height).toBe("120px");
        expect(shot.style.pointerEvents).toBe("none");
        expect(shot.style.overflow).toBe("hidden");
        expect(shot.style.minWidth).toBe("0px");
        expect(shot.style.minHeight).toBe("0px");
        expect(shot.getAttribute("inert")).toBe("");
        expect(shot.querySelector("[style*='scale']")).toBeNull();
        const preview = screen.getByTestId("attachment-document-preview");
        expect(preview.getAttribute("data-state")).toBe("ready");
        expect(preview.getAttribute("data-preview-kind")).toBe("pdf");
        expect(preview.getAttribute("data-page-count")).toBe("1");
        expect(preview.getAttribute("data-preview-max-width")).toBe("160");
        expect(preview.getAttribute("data-preview-max-height")).toBe("120");
        expect(preview.style.width).toBe("160px");
        expect(preview.style.height).toBe("120px");
        expect(preview.style.overflow).toBe("hidden");
        expect(preview.textContent || "").not.toContain("第 1");
        const image = await screen.findByTestId("attachment-document-pdf-shot");
        expect(image.getAttribute("src")).toBe("data:image/png;base64,SHOT1");
        expect(image.getAttribute("data-shot-page")).toBe("1");
        expect((image as HTMLImageElement).style.objectFit).toBe("contain");
        expect((image as HTMLImageElement).style.width).toBe("100%");
        expect((image as HTMLImageElement).style.height).toBe("100%");
        expect((image as HTMLImageElement).style.pointerEvents).toBe("none");
        expect(screen.queryByTestId("attachment-document-pdf")).toBeNull();
        const bubble = screen.getByTestId("assistant-chat-user-bubble-with-pdf");
        expect(bubble.style.maxWidth).toBe("76%");
        expect(bubble.contains(shot)).toBe(false);
        const stack = screen.getByTestId("assistant-chat-document-previews-with-pdf");
        expect(stack.style.display).toBe("flex");
        expect(stack.style.flexWrap).toBe("wrap");
        expect(stack.style.justifyContent).toBe("flex-end");
        expect(stack.style.width).toBe("");
        expect(stack.style.maxWidth).toBe("100%");
        expect(stack.style.overflow).toBe("hidden");
        expect(stack.style.minWidth).toBe("0px");
        expect(attachmentOpeningPreviewMock).toHaveBeenCalledWith("D:\\docs\\ZJ-3528.pdf");
    });

    it("lays out multiple attached document previews in a wrapping row instead of one per line", async () => {
        render(<div>{renderMessage({
            id: "with-multi-pdf",
            role: "user",
            content: "整理试卷",
            attachments: [
                { filePath: "D:\\docs\\exam-1.pdf", fileName: "exam-1.pdf", extension: ".pdf", isImage: false },
                { filePath: "D:\\docs\\exam-2.pdf", fileName: "exam-2.pdf", extension: ".pdf", isImage: false },
                { filePath: "D:\\docs\\exam-3.pdf", fileName: "exam-3.pdf", extension: ".pdf", isImage: false },
            ],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const shots = await screen.findAllByTestId("attachment-document-shot");
        expect(shots).toHaveLength(3);
        const grid = screen.getByTestId("assistant-chat-document-previews-with-multi-pdf");
        expect(grid.style.display).toBe("flex");
        expect(grid.style.flexDirection).not.toBe("column");
        expect(grid.style.flexWrap).toBe("wrap");
        expect(grid.style.justifyContent).toBe("flex-end");
        expect(grid.style.width).toBe("");
        expect(grid.style.maxWidth).toBe("100%");
    });
});

describe("renderMessage assistant display guard", () => {
    it("keeps coding timeline reasoning out of the assistant bubble", () => {
        const message = {
            id: "coding-timeline",
            role: "assistant" as const,
            content: "",
            reasoning: "Inspect the timeline renderer",
            codingTimeline: [{ id: "thought", sequence: 1, kind: "thinking" as const, content: "Inspect the timeline renderer", timestamp: 1 }],
            timestamp: 1,
        };
        expect(assistantMessageHasVisibleBody(message)).toBe(false);
        render(<div>{renderCodingAgentThinkingTimelineItem(message.codingTimeline[0], lightTheme, "en")}</div>);
        expect(screen.getByText("Thinking process")).toBeTruthy();
        expect(screen.getByText("Inspect the timeline renderer")).toBeTruthy();
    });

    it("does not paint a cloud think block as the assistant answer", () => {
        const scratchpad = [
            '<think>The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1.',
            "",
            "Let me check the workspace.</think>",
            "<think>Let me check the workspace contents first.</think>",
        ].join("\n");
        const toolsOnly = [{ id: "tool", sequence: 1, kind: "progress" as const, content: "ls -la", timestamp: 1 }];
        const { container, unmount } = render(<div>{renderMessage({
            id: "cloud-think-only",
            role: "assistant",
            content: scratchpad,
            codingTimeline: toolsOnly,
            timestamp: 1,
        }, vi.fn(), lightTheme, true, "", "zh", true, undefined, undefined, true)}</div>);
        const thought = container.textContent || "";
        expect(thought).not.toContain("<think>");
        expect(thought).toContain("偷金子游戏");
        expect(thought).toContain("Let me check the workspace contents first.");
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toContain("思考过程");
        expect(screen.getByTestId("assistant-reasoning-body").textContent).toContain("偷金子游戏");
        unmount();

        expect(assistantMessageHasVisibleBody({
            id: "cloud-think-owned",
            role: "assistant",
            content: "",
            reasoning: "The user wants a C++ game.",
            codingTimeline: [{ id: "thought", sequence: 1, kind: "thinking", content: "The user wants a C++ game.", timestamp: 1 }],
            timestamp: 1,
        })).toBe(false);
        expect(renderMessage({
            id: "cloud-think-owned-bubble",
            role: "assistant",
            content: scratchpad,
            codingTimeline: [{ id: "thought", sequence: 1, kind: "thinking", content: "The user wants a C++ game.", timestamp: 1 }],
            timestamp: 3,
        }, vi.fn(), lightTheme, false, "", "zh", false)).toBeNull();

        const answered = render(<div>{renderMessage({
            id: "cloud-think-then-answer",
            role: "assistant",
            content: "<think>The user wants a plan.</think>\n已完成。",
            codingTimeline: toolsOnly,
            timestamp: 2,
        }, vi.fn(), lightTheme, false, "", "zh", false)}</div>);
        expect(screen.getByText("已完成。")).toBeTruthy();
        expect(answered.container.textContent || "").not.toContain("<think>");
        expect(answered.container.textContent || "").toContain("The user wants a plan.");
        expect(screen.getByTestId("assistant-reasoning-body").textContent).toContain("The user wants a plan.");
    });

    it("strips leaked reasoning-lane sentinels from thinking timeline text", () => {
        const item = {
            id: "thought-tofu",
            sequence: 131,
            kind: "thinking" as const,
            content: "\x01The\x01 user\x01 wants me to continue",
            timestamp: 1,
        };
        render(<div>{renderCodingAgentThinkingTimelineItem(item, lightTheme, "en")}</div>);
        const panel = screen.getByTestId("coding-agent-thought");
        expect(panel.textContent || "").toContain("The user wants me to continue");
        expect(panel.textContent || "").not.toContain("\x01");
        expect(panel.textContent || "").not.toContain("\u25A1");
        expect(panel.textContent || "").not.toContain("#131");
    });

    it("numbers coding thoughts by ordinal instead of backend sequence", () => {
        const timeline = [
            { kind: "thinking" },
            { kind: "progress" },
            { kind: "thinking" },
        ];
        expect(codingTimelineThoughtStep(timeline, 0)).toBe(1);
        expect(codingTimelineThoughtStep(timeline, 1)).toBeUndefined();
        expect(codingTimelineThoughtStep(timeline, 2)).toBe(2);
        const withBlank = [
            { kind: "thinking", content: "First." },
            { kind: "thinking", content: "---" },
            { kind: "thinking", content: "\n\n---\n### T3: title\n" },
            { kind: "thinking", content: "Second." },
        ];
        expect(codingTimelineThoughtStep(withBlank, 0)).toBe(1);
        expect(codingTimelineThoughtStep(withBlank, 1)).toBeUndefined();
        expect(codingTimelineThoughtStep(withBlank, 2)).toBeUndefined();
        expect(codingTimelineThoughtStep(withBlank, 3)).toBe(2);
        render(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-ordinal",
            sequence: 131,
            kind: "thinking",
            content: "Inspect the current scanner CLI",
            timestamp: 1,
        }, lightTheme, "zh", 2)}</div>);
        expect(screen.queryByText("#2")).toBeNull();
        expect(screen.queryByText("#131")).toBeNull();
    });

    it("hides a coding thought that is only a rule or a step banner", () => {
        const { rerender } = render(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-rule",
            sequence: 43,
            kind: "thinking",
            content: "---",
            timestamp: 1,
        }, lightTheme, "zh", 43)}</div>);
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();
        expect(screen.queryByText("思考过程")).toBeNull();

        rerender(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-banner",
            sequence: 1,
            kind: "thinking",
            content: "\n\n---\n### T3: title\n",
            timestamp: 1,
        }, lightTheme, "zh", 1)}</div>);
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();

        rerender(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-dash",
            sequence: 158,
            kind: "thinking",
            content: "-",
            timestamp: 1,
        }, lightTheme, "zh", 158)}</div>);
        expect(screen.queryByTestId("coding-agent-thought")).toBeNull();

        rerender(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-prose",
            sequence: 44,
            kind: "thinking",
            content: "- Let me look at the kernel.",
            timestamp: 1,
        }, lightTheme, "zh", 44)}</div>);
        expect(screen.getByText("思考过程")).toBeTruthy();
        expect(screen.getByText(/Let me look at the kernel/)).toBeTruthy();

        rerender(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-banner-prose",
            sequence: 45,
            kind: "thinking",
            content: "\n\n---\n### T3: title\n\nLook at the kernel.",
            timestamp: 1,
        }, lightTheme, "zh", 45)}</div>);
        expect(screen.getByText("思考过程")).toBeTruthy();
        expect(screen.getByText(/Look at the kernel/)).toBeTruthy();
        expect(screen.queryByText("T3: title")).toBeNull();
    });

    it("keeps a coding thought open while it runs and folds it when it settles", () => {
        const item = {
            id: "thought-phase",
            sequence: 20,
            kind: "thinking" as const,
            content: "Inspect the scanner before editing the header width.",
            timestamp: 1,
        };
        const view = (liveLabel?: string) => (
            <div>{renderCodingAgentThinkingTimelineItem(item, lightTheme, "zh", 20, liveLabel)}</div>
        );
        const { rerender } = render(view());
        // A settled thought is history: it starts folded, and its title opens
        // it on demand.
        const settled = screen.getByText("思考过程").closest("details");
        expect(settled?.open).toBe(false);
        expect(settled?.getAttribute("data-open")).toBe("false");

        rerender(view("正在思考"));
        expect(screen.getByText("正在思考").closest("details")?.open).toBe(true);
        expect(screen.getByTestId("assistant-reasoning-body").textContent).toContain("Inspect the scanner");

        rerender(view("正在编辑文件"));
        const editing = screen.getByText("正在编辑文件").closest("details");
        expect(editing?.getAttribute("data-live")).toBe("true");
        expect(editing?.open).toBe(true);

        // The thought ends with the activity: it folds itself again, and the
        // words stay in the DOM for the title to open.
        rerender(view());
        const folded = screen.getByText("思考过程").closest("details");
        expect(folded?.open).toBe(false);
        expect(folded?.textContent).toContain("Inspect the scanner");
    });

    it("keeps the start and the new tail of a long live coding thought", () => {
        const head = "Inspect the scanner before editing. ";
        const item = {
            id: "thought-long",
            sequence: 20,
            kind: "thinking" as const,
            content: head.repeat(80),
            timestamp: 1,
        };
        const view = (content: string) => (
            <div>{renderCodingAgentThinkingTimelineItem({ ...item, content }, lightTheme, "zh", 20, "正在思考")}</div>
        );
        const { rerender } = render(view(item.content));
        expect(screen.getByTestId("assistant-reasoning-body").textContent).toContain("Inspect the scanner before editing.");
        rerender(view(item.content + "TAIL_MARKER stays visible."));
        const body = screen.getByTestId("assistant-reasoning-body").textContent || "";
        expect(body).toContain("Inspect the scanner before editing.");
        expect(body).toContain("TAIL_MARKER stays visible.");
    });

    it("keeps a folded coding thought out of the parse path and shows the current text when it opens", () => {
        const item = {
            id: "thought-fold",
            sequence: 1,
            kind: "thinking" as const,
            content: "First half of the thought.",
            timestamp: 1,
        };
        const view = (content: string) => (
            <div>{renderCodingAgentThinkingTimelineItem({ ...item, content }, lightTheme, "zh", 1, "正在思考")}</div>
        );
        const { rerender } = render(view(item.content));
        const details = screen.getByText("正在思考").closest("details") as HTMLDetailsElement;
        expect(details.open).toBe(true);
        expect(screen.getByTestId("assistant-reasoning-body").textContent).toContain("First half");

        // The title owns the open state, so the fold lands in the same tick
        // as the click instead of one queued `toggle` task later.
        fireEvent.click(screen.getByText("正在思考"));
        expect(details.open).toBe(false);
        expect(details.getAttribute("data-open")).toBe("false");

        // The thought keeps streaming while it is folded. The hidden body
        // keeps the tree it had when it was folded: no markdown parse per
        // token.
        rerender(view(item.content + " Second half."));
        expect(details.open).toBe(false);
        expect(screen.getByTestId("assistant-reasoning-body").textContent || "").not.toContain("Second half");

        // Opening it parses the current text once and shows it.
        fireEvent.click(screen.getByText("正在思考"));
        expect(details.open).toBe(true);
        const body = screen.getByTestId("assistant-reasoning-body").textContent || "";
        expect(body).toContain("Second half");
        expect(body).not.toContain("First half of the thought. First half");
    });

    it("caps a very long coding thought so the inline body stays bounded", () => {
        const long = "长".repeat(20_000);
        render(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-long-cap",
            sequence: 1,
            kind: "thinking",
            content: long,
            timestamp: 1,
        }, lightTheme, "zh")}</div>);
        const body = screen.getByTestId("assistant-reasoning-body").textContent || "";
        expect(body.length).toBeLessThan(17_000);
        expect(body).toContain(long.slice(-120));
    });

    it("marks a live coding thought with sheen and the current activity label", () => {
        render(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-live-edit",
            sequence: 3,
            kind: "thinking",
            content: "Need to patch the scanner CLI and then verify the full implementation path.",
            timestamp: 1,
        }, lightTheme, "zh", 2, "正在编辑文件")}</div>);
        const panel = screen.getByTestId("coding-agent-thought");
        expect(panel.getAttribute("data-live")).toBe("true");
        expect(panel.getAttribute("data-process-kind")).toBe("think");
        const label = screen.getByTestId("assistant-reasoning-label");
        expect(label.textContent).toBe("正在编辑文件");
        expect(label.className).toContain("assistant-reasoning-live-label");
        expect(screen.queryByText("#2")).toBeNull();
        expect(screen.queryByText("思考过程")).toBeNull();
        expect(panel.querySelector("[data-testid='coding-agent-process-live-dot']")).toBeTruthy();
        const summary = panel.querySelector(".caps-process-thought-head");
        expect(summary?.textContent || "").not.toContain("Need to patch the scanner CLI");
        expect(summary?.querySelector('[data-process-icon="brain"]')).toBeTruthy();
        expect(summary?.querySelector('[data-testid="coding-agent-process-chevron"]')).toBeNull();
        expect((panel as HTMLDetailsElement).open).toBe(true);
    });

    it("keeps a live coding thought header when the body sanitizes to empty", () => {
        render(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-live-empty",
            sequence: 1,
            kind: "thinking",
            content: "   ",
            timestamp: 1,
        }, lightTheme, "zh", 1, "正在思考")}</div>);
        expect(screen.getByTestId("coding-agent-thought").getAttribute("data-live")).toBe("true");
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("正在思考");
        expect(screen.getByTestId("assistant-reasoning-label").className).toContain("assistant-reasoning-live-label");
        expect(screen.queryByText("#1")).toBeNull();
        expect(screen.queryByTestId("assistant-reasoning-body")).toBeNull();
    });

    it("shows how long a settled coding thought lasted and hides that while it is live", () => {
        const item = {
            id: "thought-duration",
            sequence: 4,
            kind: "thinking" as const,
            content: "Compare the process row with the screenshot.",
            timestamp: 1_000,
        };
        const { rerender } = render(<div>{renderCodingAgentThinkingTimelineItem(item, lightTheme, "zh", undefined, undefined, undefined, 12_000)}</div>);
        expect(screen.getByTestId("coding-agent-thought").textContent).toContain("思考过程");
        expect(screen.getByTestId("coding-agent-thought").textContent).toContain("· 12s");
        rerender(<div>{renderCodingAgentThinkingTimelineItem(item, lightTheme, "zh", undefined, "正在思考", undefined, 12_000)}</div>);
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("正在思考");
        expect(screen.getByTestId("coding-agent-thought").textContent).not.toContain("12s");
    });

    it("renders legacy guide receipts as compact status instead of a system card", () => {
        render(<div>{renderMessage({
            id: "guide-receipt",
            role: "system",
            kind: "guideReceipt",
            content: "这条补充已接上当前任务：\n> 可以顺重搜索一下相关申报软件的资料。\n\n下一步会顺着这点继续。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const receipt = screen.getByTestId("assistant-chat-system-guide-receipt") as HTMLElement;
        expect(receipt.getAttribute("role")).toBe("status");
        expect(receipt.getAttribute("aria-live")).toBeNull();
        expect(receipt.textContent || "").toContain("这条补充已接上当前任务");
        expect(receipt.textContent || "").toContain("下一步会顺着这点继续");
        expect(receipt.textContent || "").toContain("可以顺重搜索一下相关申报软件的资料。");
        expect(receipt.style.border).toBe("");
        expect(receipt.style.background).toBe("");
        expect(receipt.style.padding).toBe("");
        const quote = screen.getByText("可以顺重搜索一下相关申报软件的资料。") as HTMLElement;
        expect(quote.style.fontStyle).toBe("italic");
        expect(quote.style.opacity).toBe("");
    });

    it("keeps guide receipt detail even when it repeats the title text", () => {
        render(<div>{renderMessage({
            id: "guide-receipt-repeated-detail",
            role: "system",
            kind: "guideReceipt",
            content: "这条补充已接上当前任务：\n> 补充内容\n\n这条补充已接上当前任务：",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const receiptText = screen.getByTestId("assistant-chat-system-guide-receipt-repeated-detail").textContent || '';
        expect(receiptText).toContain("这条补充已接上当前任务");
        expect(receiptText).toContain("这条补充已接上当前任务：");
    });

    it("keeps legacy guide receipt detail intact", () => {
        const longQuote = `请优先核对资料来源${"，并标注出处".repeat(20)}。TAIL_SHOULD_STAY_IN_TITLE_ONLY`;
        render(<div>{renderMessage({
            id: "guide-receipt-long",
            role: "system",
            kind: "guideReceipt",
            content: `这条补充已接上当前任务：\n> ${longQuote}\n\n下一步会顺着这点继续。`,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const receipt = screen.getByTestId("assistant-chat-system-guide-receipt-long") as HTMLElement;
        const quotePreview = receipt.querySelector("div > div:nth-child(2)") as HTMLElement;
        expect(quotePreview.textContent || "").toContain("请优先核对资料来源");
        expect(quotePreview.textContent || "").toContain("TAIL_SHOULD_STAY_IN_TITLE_ONLY");
        expect(quotePreview.getAttribute("title")).toBeNull();
        expect(quotePreview.getAttribute("aria-label")).toBeNull();
    });

    it("strips Browser role prefixes in the main assistant message path", () => {
        render(<div>{renderMessage({
            id: "assistant-browser-prefix",
            role: "assistant",
            content: "现在情况清楚了。\n\nBrowser: 重复回答。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("现在情况清楚了。")).toBeTruthy();
        expect(screen.queryByText(/Browser:/)).toBeNull();
    });

    it("strips leading decorative pictographs from assistant body display", () => {
        render(<div>{renderMessage({
            id: "assistant-leading-emoji",
            role: "assistant",
            content: "\u{1F680} 已完成部署。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("已完成部署。")).toBeTruthy();
        expect(screen.queryByText(/\u{1F680}/u)).toBeNull();
    });

    it("strips line-leading pictographs after markdown list/heading prefixes", () => {
        render(<div>{renderMessage({
            id: "assistant-line-leading-emoji",
            role: "assistant",
            content: "### \u{1F3AF} 目标\n\n- \u{1F4CC} 第一项\n- 第二项",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("目标")).toBeTruthy();
        expect(screen.getByText(/第一项/)).toBeTruthy();
        expect(screen.queryByText(/\u{1F3AF}/u)).toBeNull();
        expect(screen.queryByText(/\u{1F4CC}/u)).toBeNull();
    });

    it("strips mid-sentence decorative pictographs from assistant body display", () => {
        render(<div>{renderMessage({
            id: "assistant-mid-decorative",
            role: "assistant",
            content: "完全可以，搭配非常棒！\u{1F44D}\n赶紧安排\u{1F60A}",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText(/完全可以/)).toBeTruthy();
        expect(screen.getByText(/赶紧安排/)).toBeTruthy();
        expect(screen.queryByText(/\u{1F44D}/u)).toBeNull();
        expect(screen.queryByText(/\u{1F60A}/u)).toBeNull();
    });

    it("maps status and star marks to SVG glyphs in assistant body display", () => {
        // Keep below the dense-capability-list threshold (2+ pictographs used as list markers).
        render(<div>{renderMessage({
            id: "assistant-status-star",
            role: "assistant",
            content: "评分 \u2B50\u2B50 很高。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText(/评分/)).toBeTruthy();
        expect(screen.getByText(/很高/)).toBeTruthy();
        expect(screen.getAllByTestId("inline-star-glyph").length).toBe(2);
        expect(screen.queryByText(/\u2B50/u)).toBeNull();
    });

    it("maps check and warn marks to StatusGlyph SVG in table-like prose", () => {
        render(<div>{renderMessage({
            id: "assistant-status-marks",
            role: "assistant",
            content: "\u2705 醋可以放\n\u26A0 香油少放\n\u274C 白糖不放",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        const statusGlyphs = screen.getAllByTestId("inline-status-glyph");
        expect(statusGlyphs.length).toBe(3);
        expect(statusGlyphs.map((el) => el.getAttribute("data-status"))).toEqual(["ok", "warn", "error"]);
        expect(screen.queryByText(/\u2705/u)).toBeNull();
        expect(screen.queryByText(/\u26A0/u)).toBeNull();
        expect(screen.queryByText(/\u274C/u)).toBeNull();
        expect(screen.getByText(/醋可以放/)).toBeTruthy();
        expect(screen.getByText(/香油少放/)).toBeTruthy();
        expect(screen.getByText(/白糖不放/)).toBeTruthy();
    });

    it("keeps pictographs inside fenced code blocks", () => {
        render(<div>{renderMessage({
            id: "assistant-fence-emoji",
            role: "assistant",
            content: "Intro\n\n```\n\u{1F680} keep\n```",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText(/keep/)).toBeTruthy();
        // Code block text is rendered as a single pre/code node.
        expect(screen.getByText(/\u{1F680} keep/u)).toBeTruthy();
    });

    it("does not strip leading pictographs from user messages", () => {
        render(<div>{renderMessage({
            id: "user-leading-emoji",
            role: "user",
            content: "\u{1F680} 请部署",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        expect(screen.getByText(/\u{1F680} 请部署/u)).toBeTruthy();
    });

    it("renders the assistant and user in labelled, opposing chat bubbles", () => {
        const { rerender } = render(<div>{renderMessage({
            id: "user-bubble",
            role: "user",
            content: "Please review this",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        const userGroup = screen.getByTestId("assistant-chat-user-user-bubble");
        expect(userGroup.getAttribute("role")).toBe("group");
        expect(userGroup.getAttribute("aria-label")).toBe("Your message");
        expect(userGroup.className).toContain("aamd-msg-user");
        expect(screen.getByText("You")).toBeTruthy();
        const userBubble = screen.getByTestId("assistant-chat-user-bubble-user-bubble") as HTMLElement;
        expect(userBubble.style.background).toContain("color-mix(in srgb");
        const userTail = screen.getByTestId("assistant-chat-tail-user-user-bubble");
        expect(userTail.getAttribute("aria-hidden")).toBe("true");
        expect(userTail.style.right).toBe("2px");
        expect(userTail.style.top).toBe("-8px");
        expect(userTail.style.marginTop).toBe("");
        expect(userTail.style.transform).toBe("");
        expect(userTail.style.clipPath).toBe("polygon(0 100%, 50% 0, 100% 100%)");
        // Outlined corner tail: outer layer carries the border color, inner fill the bubble color.
        const strokeProbe = document.createElement("div");
        strokeProbe.style.color = lightTheme.sendBtnBorder;
        expect(userTail.style.background).toBe(strokeProbe.style.color);
        expect((screen.getByTestId("assistant-chat-tail-user-user-bubble-fill") as HTMLElement).style.background).toBe(userBubble.style.background);

        rerender(<div>{renderMessage({
            id: "ai-bubble",
            role: "assistant",
            content: "I have reviewed it.",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", false)}</div>);

        const assistantGroup = screen.getByTestId("assistant-chat-ai-ai-bubble");
        expect(assistantGroup.getAttribute("role")).toBe("group");
        expect(assistantGroup.getAttribute("aria-label")).toBe("AI assistant message");
        expect(assistantGroup.className).toContain("aamd-msg-ai");
        expect(screen.getByText("AI assistant")).toBeTruthy();
        expect(screen.queryByText("New task")).toBeNull();
        const assistantBubble = screen.getByTestId("assistant-chat-ai-bubble-ai-bubble") as HTMLElement;
        expect(assistantBubble.style.borderRadius).toBe("16px");
        const assistantTail = screen.getByTestId("assistant-chat-tail-ai-ai-bubble");
        expect(assistantTail.getAttribute("aria-hidden")).toBe("true");
        expect(assistantTail.style.left).toBe("2px");
        expect(assistantTail.style.top).toBe("-8px");
        expect(assistantTail.style.marginTop).toBe("");
        expect(assistantTail.style.transform).toBe("");
        expect(assistantTail.style.clipPath).toBe("polygon(0 100%, 50% 0, 100% 100%)");
        const aiStrokeProbe = document.createElement("div");
        aiStrokeProbe.style.color = lightTheme.fieldBorder;
        expect(assistantTail.style.background).toBe(aiStrokeProbe.style.color);
        expect((screen.getByTestId("assistant-chat-tail-ai-ai-bubble-fill") as HTMLElement).style.background).toBe(assistantBubble.style.background);

        rerender(<div>{renderMessage({
            id: "ai-bubble-zh",
            role: "assistant",
            content: "已看过。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);
        expect(screen.getByText("AI 助手")).toBeTruthy();
        expect(screen.queryByText("新建任务")).toBeNull();
    });

    it("marks a fired guide bubble as injected without turning it into a new turn", () => {
        render(<div>{renderMessage({
            id: "injected-guide-bubble",
            role: "user",
            kind: "guideInjection",
            content: "Keep the active task focused on the regression.",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        const group = screen.getByTestId("assistant-chat-user-injected-guide-bubble");
        expect(group.getAttribute("aria-label")).toBe("Your interjection");
        expect(screen.getByTestId("guide-injection-badge").textContent).toBe("Interjected");
        expect(screen.getByText("Keep the active task focused on the regression.")).toBeTruthy();
    });

    it("shows a copy control on assistant replies and copies the full content", async () => {
        const writeText = vi.fn().mockResolvedValue(undefined);
        Object.assign(navigator, { clipboard: { writeText } });

        render(<div>{renderMessage({
            id: "copy-ai-bubble",
            role: "assistant",
            content: "Full reply body to copy",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        const btn = screen.getByTestId("assistant-chat-copy-copy-ai-bubble");
        expect(btn.getAttribute("aria-label")).toMatch(/复制|Copy/i);
        expect(btn.style.width).toBe("18px");
        expect(btn.style.height).toBe("18px");
        expect(btn.style.borderStyle === "none" || btn.style.borderWidth === "0px" || btn.style.border === "none").toBe(true);
        expect(btn.style.background).toBe("transparent");
        const corner = screen.getByTestId("assistant-chat-ai-bubble-copy-ai-bubble-top-right") as HTMLElement;
        expect(corner).toBeTruthy();
        expect(corner.className).toContain("mc-chat-bubble-top-right");
        expect(corner.className).toContain("cbf-top-right");
        await fireEvent.click(btn);
        await waitFor(() => expect(writeText).toHaveBeenCalledWith("Full reply body to copy"));
        // Allow post-copy state tick (busy → ok) to settle without act warnings.
        await waitFor(() => expect(btn.getAttribute("aria-label")).toMatch(/已复制|Copied/i));
    });

    it("strips a Browser prefix when copying a streaming reply", async () => {
        const writeText = vi.fn().mockResolvedValue(undefined);
        Object.assign(navigator, { clipboard: { writeText } });

        render(<div>{renderMessage({
            id: "copy-streaming",
            role: "assistant",
            content: "Browser: deployment complete",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);

        await fireEvent.click(screen.getByTestId("assistant-chat-copy-copy-streaming"));
        await waitFor(() => expect(writeText).toHaveBeenCalledWith("deployment complete"));
    });

    it("hides the copy control when the assistant reply has no content yet", () => {
        render(<div>{renderMessage({
            id: "empty-ai-bubble",
            role: "assistant",
            content: "",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);

        expect(screen.queryByTestId("assistant-chat-copy-empty-ai-bubble")).toBeNull();
        expect(screen.queryByTestId("assistant-chat-ai-bubble-empty-ai-bubble-top-right")).toBeNull();
    });

    it("buildAssistantReplyCopyText strips Browser role prefixes for paste-ready text", () => {
        const text = buildAssistantReplyCopyText("Browser: deployment complete");
        expect(text).toContain("deployment complete");
        expect(text.toLowerCase().startsWith("browser:")).toBe(false);
    });

    it("copyTextToClipboard returns false for empty input", async () => {
        await expect(copyTextToClipboard("")).resolves.toBe(false);
        await expect(copyTextToClipboard("   ")).resolves.toBe(false);
    });

    it("outlines the user bubble corner tail with the theme border color", () => {
        render(<div>{renderMessage({
            id: "dark-user-bubble",
            role: "user",
            content: "Dark theme prompt",
            timestamp: Date.now(),
        }, vi.fn(), darkTheme, false, "Saved file", "en", false)}</div>);

        const bubble = screen.getByTestId("assistant-chat-user-bubble-dark-user-bubble") as HTMLElement;
        const tail = screen.getByTestId("assistant-chat-tail-user-dark-user-bubble");
        const probe = document.createElement("div");
        probe.style.color = darkTheme.sendBtnBorder;
        expect(tail.style.background).toBe(probe.style.color);
        expect(tail.style.transform).toBe("");
        expect(tail.style.pointerEvents).toBe("none");
        expect(tail.style.top).toBe("-8px");
        expect(tail.style.right).toBe("2px");
        expect((screen.getByTestId("assistant-chat-tail-user-dark-user-bubble-fill") as HTMLElement).style.background).toBe(bubble.style.background);
        expect(screen.queryByTestId("assistant-chat-tail-ai-dark-user-bubble")).toBeNull();
    });

    it("keeps failures compact and announced within the message flow", () => {
        render(<div>{renderMessage({
            id: "request-failed",
            role: "error",
            content: "Request failed",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        const row = screen.getByTestId("assistant-chat-error-request-failed");
        expect(row.className).toContain("aamd-msg-row");
        // The full-width row must not carry role="alert": App.css paints a
        // background+border on every [role='alert'], which would show as a
        // wide pink strip behind the compact bubble.
        expect(row.getAttribute("role")).toBeNull();
        expect(row.style.background).toBe("");
        const bubble = screen.getByTestId("assistant-error-bubble-request-failed");
        expect(bubble.getAttribute("role")).toBe("alert");
        expect(bubble.style.width).toBe("fit-content");
        expect(screen.getByText("Request failed")).toBeTruthy();
    });

    it("localizes LLM credit errors in the active conversation language", () => {
        render(<div>{renderMessage({
            id: "credit-limit-failed",
            role: "error",
            content: "LLM call failed: insufficient credits for this request: need 14.039 credits, available 9.360",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}</div>);

        expect(screen.getByTestId("assistant-error-title-credit-limit-failed").textContent).toBe("额度不足");
        expect(screen.getByTestId("assistant-error-detail-credit-limit-failed").textContent).toBe("本次请求需要 14.039 Credits，当前可用 9.360 Credits。");
        expect(screen.getByTestId("assistant-error-hint-credit-limit-failed").textContent).toContain("重试");
        expect(screen.queryByText(/insufficient credits for this request/)).toBeNull();
    });

    it("splits Hub service denials into headline and advice", () => {
        render(<div>{renderMessage({
            id: "official-denied",
            role: "error",
            content: "Hub 服务额度已用尽：请兑换额度或切换其他模型提供方。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}</div>);

        expect(screen.getByTestId("assistant-error-title-official-denied").textContent).toBe("Hub 服务额度已用尽");
        expect(screen.getByTestId("assistant-error-detail-official-denied").textContent).toBe("请兑换额度或切换其他模型提供方。");
        expect(screen.queryByTestId("assistant-error-hint-official-denied")).toBeNull();
    });

    it("keeps a legacy brand-named Hub denial on the brand-neutral wording", () => {
        render(<div>{renderMessage({
            id: "legacy-denied",
            role: "error",
            content: "MaClaw 官方额度已用尽：请兑换额度或切换其他模型提供方。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}</div>);

        expect(screen.getByTestId("assistant-error-title-legacy-denied").textContent).toBe("Hub 服务额度已用尽");
        expect(screen.getByTestId("assistant-error-detail-legacy-denied").textContent).toBe("请兑换额度或切换其他模型提供方。");
    });

    it("renders no alert bubble for empty error content", () => {
        render(<div>{renderMessage({
            id: "empty-failed",
            role: "error",
            content: "   ",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        expect(screen.queryByTestId("assistant-chat-error-empty-failed")).toBeNull();
    });

    it("keeps unknown errors as a single compact alert line", () => {
        render(<div>{renderMessage({
            id: "unknown-failed",
            role: "error",
            content: "Request failed",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        expect(screen.getByTestId("assistant-error-title-unknown-failed").textContent).toBe("Request failed");
        expect(screen.queryByTestId("assistant-error-detail-unknown-failed")).toBeNull();
        expect(screen.queryByTestId("assistant-error-hint-unknown-failed")).toBeNull();
    });

    it("surfaces a retry hint for LLM timeout errors", () => {
        render(<div>{renderMessage({
            id: "timeout-failed",
            role: "error",
            content: "LLM call failed: timeout",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}</div>);

        expect(screen.getByTestId("assistant-error-title-timeout-failed").textContent).toBe("请求超时");
        expect(screen.getByTestId("assistant-error-hint-timeout-failed").textContent).toContain("稍后重试");
    });

    it("renders ordinary progress as a compact status instead of a log line", () => {
        render(<div>{renderMessage({
            id: "plain-progress",
            role: "progress",
            content: "Fetching details",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        const progress = screen.getByTestId("assistant-chat-progress-plain-progress");
        expect(progress.getAttribute("role")).toBe("status");
        expect(progress.getAttribute("aria-live")).toBe("polite");
        expect(progress.className).toContain("aamd-progress-row");
        expect(progress.querySelector(".assistant-chat-progress-line")).toBeTruthy();
        expect(progress.querySelector(".assistant-chat-progress-line")?.getAttribute("data-llm-retry")).toBeNull();
        expect(screen.getByText("Fetching details")).toBeTruthy();
    });

    it("shows a status icon on a session tool progress row", () => {
        render(<div>{renderMessage({
            id: "tool-progress",
            role: "progress",
            content: "工具 · 执行命令 (bash)\nls corelib/knowledge",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}</div>);

        const row = screen.getByTestId("assistant-tool-call");
        expect(row.getAttribute("data-process-kind")).toBe("run");
        expect(row.querySelector('[data-process-icon="run"]')).toBeTruthy();
        expect(row.textContent).toContain("bash");
        expect(row.textContent).toContain("ls corelib/knowledge");
    });

    it("renders an LLM retry countdown as its own status line", () => {
        render(<div>
            {renderMessage({
                id: "retry-progress",
                role: "progress",
                content: "重试 1/5：API 暂时不可用，2 秒后重试",
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}
            {renderMessage({
                id: "retry-progress-tail",
                role: "progress",
                content: "仍在重试，第 6 次：服务暂时不可用，32 秒后继续",
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}
            {renderMessage({
                id: "retry-progress-inflight",
                role: "progress",
                content: "[LiveStatus:llm-retry] 正在重新请求模型（第 1 次）",
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}
            {renderMessage({
                id: "retry-progress-auth",
                role: "progress",
                content: "[LiveStatus:llm-retry] 已刷新模型登录状态，即将重试...",
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}
            {renderMessage({
                id: "retry-progress-inflight-plain",
                role: "progress",
                content: "正在重新请求模型（第 44 次）",
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}
            {renderMessage({
                id: "retry-progress-other",
                role: "progress",
                content: "本机重试 1/3：编译",
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh-Hans", false)}
        </div>);

        const line = screen.getByTestId("assistant-chat-progress-retry-progress").querySelector(".assistant-chat-progress-line");
        expect(line?.getAttribute("data-llm-retry")).toBe("true");
        expect(line?.textContent).toContain("重试 1/5");
        const tail = screen.getByTestId("assistant-chat-progress-retry-progress-tail").querySelector(".assistant-chat-progress-line");
        expect(tail?.getAttribute("data-llm-retry")).toBe("true");
        expect(tail?.textContent).toContain("仍在重试，第 6 次");
        const inflight = screen.getByTestId("assistant-chat-progress-retry-progress-inflight").querySelector(".assistant-chat-progress-line");
        expect(inflight?.getAttribute("data-llm-retry")).toBe("true");
        expect(inflight?.textContent).toContain("正在重新请求模型（第 1 次）");
        expect(inflight?.textContent).not.toContain("LiveStatus");
        const auth = screen.getByTestId("assistant-chat-progress-retry-progress-auth").querySelector(".assistant-chat-progress-line");
        expect(auth?.getAttribute("data-llm-retry")).toBe("true");
        expect(auth?.textContent).toContain("已刷新模型登录状态，即将重试");
        expect(auth?.textContent).not.toContain("LiveStatus");
        const inflightPlain = screen.getByTestId("assistant-chat-progress-retry-progress-inflight-plain").querySelector(".assistant-chat-progress-line");
        expect(inflightPlain?.getAttribute("data-llm-retry")).toBe("true");
        expect(inflightPlain?.textContent).toContain("正在重新请求模型（第 44 次）");
        const other = screen.getByTestId("assistant-chat-progress-retry-progress-other").querySelector(".assistant-chat-progress-line");
        expect(other?.getAttribute("data-llm-retry")).toBeNull();
    });

    it("does not paint the tool anchor when the live body is only that anchor", () => {
        const { container } = render(<div>{renderMessage({
            id: "assistant-marker-only",
            role: "assistant",
            content: "\n\n<!--maclaw-tool:msg-1792198671957-29-->\n\n",
            reasoning: "• 正在整理上下文并准备模型请求",
            toolCalls: [{ id: "msg-1792198671957-29", name: "web_search", action: "搜索网络", detail: "北京天气 今天 预报" }],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, false, undefined, "正在思考", undefined, true)}</div>);

        expect(screen.getByTestId("assistant-tool-flip").getAttribute("aria-label")).toBe("web_search (北京天气 今天 预报)");
        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
        expect(container.textContent).not.toContain("maclaw-tool");
        expect(container.textContent).not.toContain("<!--");
    });

    it("renders a tool call on its own line while the task is still running", () => {
        render(<div>{renderMessage({
            id: "assistant-tool",
            role: "assistant",
            content: "让我改用 browser。\n\n<!--maclaw-tool:call-1-->\n\n请求已发出。",
            toolCalls: [{ id: "call-1", name: "bash", action: "执行命令", detail: "curl -X POST https://api.example/v1" }],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, false, undefined, undefined, undefined, true)}</div>);

        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
        expect(screen.getByText("让我改用 browser。")).toBeTruthy();
        expect(screen.getByText("请求已发出。")).toBeTruthy();
        expect(screen.queryByText(/maclaw-tool/)).toBeNull();
        expect(screen.queryByTestId("assistant-task-summary-status")).toBeNull();
        const flip = screen.getByTestId("assistant-tool-flip");
        expect(flip.getAttribute("aria-label")).toBe("bash (curl -X POST https://api.example/v1)");
        expect(flip.textContent).toContain("bash");
        expect(buildAssistantReplyCopyText("让我改用 browser。\n\n<!--maclaw-tool:call-1-->\n\n请求已发出。", undefined, "zh")).not.toContain("maclaw-tool");
    });

    it("keeps only the latest call on the strip while the task is running", () => {
        render(<div>{renderMessage({
            id: "assistant-tools",
            role: "assistant",
            content: "先搜。\n\n<!--maclaw-tool:call-1-->\n\n再生成。\n\n<!--maclaw-tool:call-2-->\n\n",
            toolCalls: [
                { id: "call-1", name: "web_search", action: "搜索网页", detail: "北京天气" },
                { id: "call-2", name: "generate_pdf", action: "生成 PDF", detail: "北京天气.pdf" },
            ],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, false, undefined, undefined, undefined, true)}</div>);

        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
        expect(screen.getByTestId("assistant-tool-flip").getAttribute("aria-label")).toBe("generate_pdf (北京天气.pdf)");
        expect(screen.getByText("先搜。")).toBeTruthy();
        expect(screen.getByText("再生成。")).toBeTruthy();
    });

    it("does not repeat a tool call the process trail already lists", () => {
        const view = (id: string, codingTimeline?: ChatMessage["codingTimeline"]) => (
            <div>{renderMessage({
                id,
                role: "assistant",
                content: "先执行命令。\n\n<!--maclaw-tool:call-1-->\n\n完成。",
                toolCalls: [{ id: "call-1", name: "bash", action: "执行命令", detail: "go test ./..." }],
                codingTimeline,
                timestamp: Date.now(),
            }, vi.fn(), lightTheme, false, "Saved file", "zh", false, undefined, undefined, false, undefined, undefined, undefined, true)}</div>
        );
        // Without a trail the bubble keeps the live tool as its own line.
        const { unmount } = render(view("assistant-tool-alone"));
        expect(screen.getByTestId("assistant-tool-flip")).toBeTruthy();
        unmount();
        // The trail lists the same call: the bubble must not paint it twice.
        render(view("assistant-tool-in-trail", [{
            id: "tool-1",
            sequence: 1,
            kind: "progress",
            content: "工具 · 执行命令 (bash)\ngo test ./...",
            timestamp: 1_000,
        }]));
        expect(screen.queryByTestId("assistant-tool-flip")).toBeNull();
        expect(screen.getByText("完成。")).toBeTruthy();
    });

    it("keeps the live tool when the trail row is only a progress tick", () => {
        render(<div>{renderMessage({
            id: "assistant-tool-tick-trail",
            role: "assistant",
            content: "还在跑。",
            toolCalls: [{ id: "call-1", name: "bash", action: "执行命令", detail: "go test ./..." }],
            codingTimeline: [{
                id: "tick-1",
                sequence: 1,
                kind: "progress",
                content: "工具 · 命令进度 (bash)\ngo test ./...",
                timestamp: 1_000,
            }],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false, undefined, undefined, false, undefined, undefined, undefined, true)}</div>);
        expect(screen.getByTestId("assistant-tool-flip")).toBeTruthy();
    });

    it("replaces tool calls with the result summary and artifact chips after the task finishes", () => {
        const answer = "部署已完成。三台机器都已就绪，日志和校验文件在下面。";
        render(<div>{renderMessage({
            id: "assistant-done",
            role: "assistant",
            content: `先执行命令。\n\n<!--maclaw-tool:call-1-->\n\n再试一次。`,
            resultText: answer,
            toolCalls: [{ id: "call-1", name: "bash", action: "执行命令", detail: "curl -X POST https://api.example/v1" }],
            localFilePaths: [
                "C:\\Users\\me\\ha-full-run19.log",
                "C:\\Users\\me\\ha-full-run19-verification.txt",
                "C:\\Users\\me\\notes.md",
            ],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        expect(screen.getByTestId("assistant-task-summary-status").textContent).toBe("已完成");
        expect(screen.getByText(answer)).toBeTruthy();
        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
        expect(screen.queryByTestId("assistant-tool-flip")).toBeNull();
        expect(screen.queryByText(/curl -X POST/)).toBeNull();
        expect(screen.queryByText("先执行命令。")).toBeNull();
        expect(screen.queryByText("再试一次。")).toBeNull();
        expect(screen.queryByTestId("assistant-processing-label")).toBeNull();
        expect(screen.getByText("产出物")).toBeTruthy();
        expect(screen.getByText("ha-full-run19.log")).toBeTruthy();
        expect(screen.getByText("ha-full-run19-verification.txt")).toBeTruthy();
        expect(screen.queryByText("notes.md")).toBeNull();
        fireEvent.click(screen.getByTestId("task-artifacts-more"));
        expect(screen.getByText("notes.md")).toBeTruthy();
        expect(screen.getByTestId("task-artifacts-more").textContent).toContain("收起产出物");
    });

    it("exports a latex paper as one source zip and does not list each source file", async () => {
        exportLatexSourceBundleMock.mockClear();
        render(<div>{renderMessage({
            id: "assistant-paper",
            role: "assistant",
            content: "论文已写好。",
            localFilePaths: [
                "F:\\latex-test\\main.pdf",
                "F:\\latex-test\\main.tex",
                "F:\\latex-test\\refs.bib",
            ],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false, undefined, undefined, false, undefined, undefined, undefined, false, true)}</div>);

        expect(screen.getByText("main.pdf")).toBeTruthy();
        expect(screen.queryByText("main.tex")).toBeNull();
        expect(screen.queryByText("refs.bib")).toBeNull();
        fireEvent.click(screen.getByTestId("task-result-latex-bundle-btn"));
        await waitFor(() => expect(exportLatexSourceBundleMock).toHaveBeenCalledWith("F:\\latex-test\\main.pdf"));
        expect(await screen.findByText("源码包已导出")).toBeTruthy();
    });

    it("marks a failed tool turn as not completed", () => {
        render(<div>{renderMessage({
            id: "assistant-failed",
            role: "assistant",
            content: "先执行命令。\n\n<!--maclaw-tool:call-1-->\n\n",
            resultText: "日志还没写完。",
            resultStatus: "incomplete",
            toolCalls: [{ id: "call-1", name: "bash", action: "执行命令", detail: "curl" }],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        expect(screen.getByTestId("assistant-task-summary-status").textContent).toBe("未完成");
        expect(screen.getByText("日志还没写完。")).toBeTruthy();
        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
    });

    it("shows why an incomplete turn was stopped when cancel source is present", () => {
        render(<div>{renderMessage({
            id: "assistant-cancelled-with-reason",
            role: "assistant",
            content: "Task cancelled: 加载的以重也会切分吗?",
            resultStatus: "incomplete",
            cancelSource: "mcp_host.request_context_done",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        const status = screen.getByTestId("assistant-task-summary-status");
        expect(status.textContent).toContain("未完成");
        expect(status.textContent).toContain("MCP 宿主请求已结束");
        expect(status.getAttribute("data-cancel-source")).toBe("mcp_host.request_context_done");
    });

    it("shows 未完成 for a restored turn whose tool list was not stored", () => {
        render(<div>{renderMessage({
            id: "assistant-restored-incomplete",
            role: "assistant",
            content: "先从 GitHub 上取一份目录清单。",
            resultStatus: "incomplete",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}</div>);

        expect(screen.getByTestId("assistant-task-summary-status").textContent).toBe("未完成");
        expect(screen.getByText("先从 GitHub 上取一份目录清单。")).toBeTruthy();
        expect(screen.queryByTestId("assistant-tool-call")).toBeNull();
    });

    it("does not show a working label once the terminal answer is saved", () => {
        render(<div>{renderMessage({
            id: "assistant-result-only",
            role: "assistant",
            content: "",
            resultText: "部署已完成。",
            toolCalls: [{ id: "call-1", name: "bash", action: "执行命令", detail: "ls" }],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("部署已完成。")).toBeTruthy();
        expect(screen.queryByTestId("assistant-processing-label")).toBeNull();
    });

    it("renders compacted coding turns from resultText even without toolCalls or resultStatus", () => {
        const node = renderMessage({
            id: "assistant-compacted-coding",
            role: "assistant",
            content: "",
            resultText: "已完成全部 4 个步骤的 Vulkan 优化。",
            compactedToolTurn: true,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "zh", false, undefined, undefined, true);

        expect(node).not.toBeNull();
        render(<div>{node}</div>);
        expect(screen.getByText("已完成全部 4 个步骤的 Vulkan 优化。")).toBeTruthy();
    });

    it("keeps ordinary system notices contained in the chat flow", () => {
        render(<div>{renderMessage({
            id: "system-notice",
            role: "system",
            content: "Task moved to the background",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, false, "Saved file", "en", false)}</div>);

        const notice = screen.getByTestId("assistant-chat-system-system-notice");
        expect(notice.getAttribute("role")).toBe("status");
        expect(notice.className).toContain("aamd-msg-row");
        expect(screen.getByText("Task moved to the background")).toBeTruthy();
    });

    it("strips Browser role prefixes from /btw body without dropping the body", () => {
        render(<div>{renderMessage({
            id: "assistant-btw-browser-prefix",
            role: "assistant",
            requestId: "btw-test",
            content: "\u{1F50D} **/btw 查询结果**\n\nBrowser: 旁路查询正文。",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("/btw")).toBeTruthy();
        expect(screen.getAllByText("旁路查询正文。").length).toBeGreaterThan(0);
        expect(screen.queryByText(/Browser:/)).toBeNull();
    });

    it("strips leftover coding-audit headings from collapsed reasoning", () => {
        render(<div>{renderMessage({
            id: "assistant-reasoning-audit-heading",
            role: "assistant",
            content: "Created hello.cpp.",
            reasoning: "I'll write a small C++ file.\n\n## \u9a8c\u8bc1\u7ed3\u679c\ncl passed",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", false)}</div>);

        expect(screen.getByText("I'll write a small C++ file.")).toBeTruthy();
        expect(screen.queryByText(/cl passed/)).toBeNull();
        expect(screen.queryByText(/\u9a8c\u8bc1\u7ed3\u679c/)).toBeNull();
    });

    it("hides Browser role-prefixed reasoning tails", () => {
        render(<div>{renderMessage({
            id: "assistant-reasoning-browser-prefix",
            role: "assistant",
            content: "最终回答。",
            reasoning: "思考中\nBrowser: hidden tool echo",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("思考中")).toBeTruthy();
        expect(screen.queryByText(/hidden tool echo/)).toBeNull();
        expect(screen.queryByText(/Browser:/)).toBeNull();
    });

    it("keeps ordinary-chat reasoning open while it streams and folds it when the stream completes", () => {
        const message = {
            id: "assistant-streaming-reasoning",
            role: "assistant" as const,
            content: "Final answer.",
            reasoning: "Inspecting the request.",
            timestamp: Date.now(),
        };
        const { rerender, unmount } = render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);

        const streamingDetails = screen.getByText("Thinking").closest("details");
        expect(streamingDetails?.open).toBe(true);
        expect(streamingDetails?.getAttribute("data-live")).toBe("true");
        expect(screen.getByText("Inspecting the request.")).toBeTruthy();
        // The thought is inline now: no inner scroll box, so the outer
        // transcript owns the wheel instead of the pane.
        const reasoningBody = screen.getByTestId("assistant-reasoning-body");
        expect(reasoningBody.hasAttribute("data-nested-scroll")).toBe(false);
        expect(reasoningBody.style.maxHeight).toBe("");
        expect(reasoningBody.style.overflow).toBe("");

        rerender(<div>{renderMessage({ ...message, reasoning: "Inspecting the request.\nChecking Ningbo weather." }, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);
        expect(reasoningBody.textContent).toContain("Checking Ningbo weather.");

        rerender(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "en", false)}</div>);
        const completedDetails = screen.getByText("Thinking process").closest("details");
        expect(completedDetails?.open).toBe(false);
        unmount();
    });

    it("uses strict CJK line breaking in the thinking panel so bracketed text stays intact", () => {
        render(<div>{renderMessage({
            id: "assistant-reasoning-brackets",
            role: "assistant",
            content: "已完成。",
            reasoning: "整理歌曲列表：1. 妹妹（1996） 2. Bad Boy（1997）",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true)}</div>);

        const reasoningBody = screen.getByTestId("assistant-reasoning-body") as HTMLElement;
        expect(reasoningBody.style.lineBreak).toBe("strict");
        expect(reasoningBody.style.wordBreak).toBe("normal");
        expect(reasoningBody.style.overflowWrap).toBe("break-word");
    });

    it("repairs streamed newlines immediately inside reasoning brackets", () => {
        render(<div>{renderMessage({
            id: "assistant-reasoning-bracket-stream",
            role: "assistant",
            content: "已完成。",
            reasoning: "整理歌曲（\n1996\n）列表",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true)}</div>);

        const body = screen.getByTestId("assistant-reasoning-body");
        expect(body.textContent).toContain("歌曲（1996）列表");
    });

    it("does not turn reasoning paragraph breaks into tall blank spacers", () => {
        const { container } = render(<div>{renderMessage({
            id: "assistant-reasoning-compact-breaks",
            role: "assistant",
            content: "已完成。",
            reasoning: "Same flow: web_search first.\n\nLet me search Lanzhou weather.\n\n\nNote: order matters.",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true)}</div>);

        const body = screen.getByTestId("assistant-reasoning-body");
        const spacers = Array.from(body.querySelectorAll("div")).filter((node) => node.textContent === "\u00A0");
        expect(spacers.length).toBe(0);
        expect(body.textContent).toContain("Same flow: web_search first.");
        expect(body.textContent).toContain("Let me search Lanzhou weather.");
        expect(body.textContent).toContain("Note: order matters.");
        expect(container.querySelector("[data-testid='assistant-chat-ai-bubble-assistant-reasoning-compact-breaks']")?.textContent).toContain("已完成。");
    });

    it("repairs hyphenated line-range wraps inside thinking parentheses", () => {
        render(<div>{renderCodingAgentThinkingTimelineItem({
            id: "thought-line-range-wrap",
            sequence: 6,
            kind: "thinking",
            content: "Let me read the rest of\nsnake.cpp (lines 251-\n504) to confirm it's complete.",
            timestamp: 1,
        }, lightTheme, "zh", 6)}</div>);

        const body = screen.getByTestId("assistant-reasoning-body");
        expect(body.textContent).toContain("snake.cpp (lines 251-504)");
        expect(body.textContent).toContain("to confirm it's complete.");
        expect(screen.queryByText(/^504\)/)).toBeNull();
        expect(screen.queryByText(/\(lines 251-$/)).toBeNull();
    });

    it("folds ordinary-chat reasoning once the turn settles", () => {
        const message = {
            id: "assistant-tool-running-reasoning",
            role: "assistant" as const,
            content: "",
            reasoning: "Searching the forecast source.",
            timestamp: Date.now(),
        };
        const { rerender } = render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);

        expect(screen.getByText("Thinking").closest("details")?.open).toBe(true);

        rerender(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "en", false)}</div>);
        expect(screen.getByText("Thinking process").closest("details")?.open).toBe(false);
    });

    it("preserves a manual reasoning toggle until the streaming phase changes", () => {
        const message = {
            id: "assistant-manual-reasoning-toggle",
            role: "assistant" as const,
            content: "Draft answer.",
            reasoning: "Checking the request.",
            timestamp: Date.now(),
        };
        const renderChat = (next = message, streaming = true) =>
            <div>{renderMessage(next, vi.fn(), lightTheme, true, "Saved file", "en", streaming)}</div>;
        const { rerender } = render(renderChat());

        const summary = screen.getByText("Thinking");
        const details = summary.closest("details");
        expect(details?.open).toBe(true);

        fireEvent.click(summary);
        expect(details?.open).toBe(false);
        // The title owns the open state: the fold is not waiting for the
        // queued `toggle` event.
        expect(details?.getAttribute("data-open")).toBe("false");

        rerender(renderChat({ ...message, reasoning: "Checking the request.\nReviewing constraints." }));
        expect(screen.getByText("Thinking").closest("details")?.open).toBe(false);

        rerender(renderChat(message, false));
        const completedDetails = screen.getByText("Thinking process").closest("details");
        expect(completedDetails?.open).toBe(false);

        fireEvent.click(screen.getByText("Thinking process"));
        expect(completedDetails?.open).toBe(true);

        rerender(renderChat({ ...message, content: "Final answer." }, false));
        expect(screen.getByText("Thinking process").closest("details")?.open).toBe(true);
    });

    it("reopens reasoning when a paused stream resumes", () => {
        const message = {
            id: "assistant-resumed-reasoning",
            role: "assistant" as const,
            content: "Draft answer.",
            reasoning: "Checking the request.",
            timestamp: Date.now(),
        };
        const renderChat = (streaming: boolean) =>
            <div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "en", streaming)}</div>;
        const { rerender } = render(renderChat(true));

        expect(screen.getByText("Thinking").closest("details")?.open).toBe(true);

        rerender(renderChat(false));
        expect(screen.getByText("Thinking process").closest("details")?.open).toBe(false);

        rerender(renderChat(true));
        expect(screen.getByText("Thinking").closest("details")?.open).toBe(true);
    });

    it("opens coding-workbench reasoning while the thought streams and folds it when the answer starts", () => {
        const message = {
            id: "assistant-coding-reasoning",
            role: "assistant" as const,
            content: "",
            reasoning: "I'll write a small C++ file.",
            reasoningLive: true,
            timestamp: Date.now(),
        };
        const renderCoding = (next = message, streaming = true) =>
            renderMessage(next, vi.fn(), lightTheme, true, "Saved file", "en", streaming, undefined, undefined, true);
        const { rerender, unmount } = render(<div>{renderCoding()}</div>);

        expect(screen.getByText("Thinking").closest("details")?.open).toBe(true);
        rerender(<div>{renderCoding({ ...message, reasoning: "I'll write a small C++ file.\nChecking compile." })}</div>);
        expect(screen.getByText("Thinking").closest("details")?.open).toBe(true);
        rerender(<div>{renderCoding({ ...message, content: "Created hello.cpp.", reasoningLive: false })}</div>);
        expect(screen.getByText("Thinking process").closest("details")?.open).toBe(false);
        rerender(<div>{renderCoding({ ...message, content: "Created hello.cpp.", reasoningLive: false }, false)}</div>);
        expect(screen.getByText("Thinking process").closest("details")?.open).toBe(false);
        unmount();
    });

    it("does not hide a coding-workbench recovery card as an empty placeholder", () => {
        render(<div>{renderMessage({
            id: "assistant-coding-recover",
            role: "assistant",
            content: "",
            recoverableSession: { sessionID: "sess-1", title: "Resume coding" },
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "en", true, undefined, undefined, true)}</div>);

        expect(screen.getByTestId("assistant-chat-ai-assistant-coding-recover")).toBeTruthy();
    });

    it("does not paint a Browser echo chip or keep a bubble alive for that field alone", () => {
        expect(assistantMessageHasVisibleBody({
            id: "browser-only",
            role: "assistant",
            content: "",
            fields: [{ label: " Browser ", value: "**诊断结果：**" }],
            timestamp: Date.now(),
        })).toBe(false);

        render(<div>{renderMessage({
            id: "browser-echo",
            role: "assistant",
            content: "确认后我会用 browser 工具重试。",
            fields: [
                { label: "Browser", value: "**诊断结果：** | 问题 | 原因 |" },
                { label: "Turn", value: "fast · primary · auto" },
            ],
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByTestId("turn-meta-chip")).toBeTruthy();
        expect(screen.queryByText(/诊断结果/)).toBeNull();
        expect(screen.getByText(/browser 工具/)).toBeTruthy();
    });

    it("treats chat status-only reasoning as an empty coding placeholder", () => {
        expect(assistantMessageHasVisibleBody({
            id: "status-only",
            role: "assistant",
            content: "",
            reasoning: "\u6536\u5230\uff0c\u6b63\u5728\u5904\u7406\n\u2022 \u5df2\u63a5\u6536\u4efb\u52a1\uff0c\u6b63\u5728\u51c6\u5907\u6267\u884c\u8def\u5f84",
            timestamp: Date.now(),
        })).toBe(false);
        const { container } = render(<div>{renderMessage({
            id: "assistant-coding-status",
            role: "assistant",
            content: "",
            reasoning: "\u2022 \u6536\u5230\uff0c\u6b63\u5728\u5904\u7406",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, true)}</div>);
        expect(container.querySelector('[data-testid="assistant-chat-ai-assistant-coding-status"]')).toBeNull();
        expect(container.textContent || "").not.toMatch(/处理中|思考中|Working|收到/);
    });

    it("does not leak an unsaved tool capture into a textual reply", () => {
        const message = {
            id: "text-with-internal-capture",
            role: "assistant" as const,
            content: "北京天气：晴，21°C",
            thumbnailBase64: "INTERNAL_CAPTURE",
            timestamp: Date.now(),
        };
        expect(assistantMessageHasVisibleBody(message)).toBe(true);
        const { container } = render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, true)}</div>);
        expect(container.textContent).toContain("北京天气");
        expect(screen.queryByTestId("screenshot-preview-block")).toBeNull();
    });

    it("keeps a pure unsaved image reply visible", () => {
        const message = {
            id: "image-only-reply",
            role: "assistant" as const,
            content: "",
            thumbnailBase64: "USER_IMAGE",
            timestamp: Date.now(),
        };
        expect(assistantMessageHasVisibleBody(message)).toBe(true);
        render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);
        expect(screen.getByTestId("screenshot-preview-block")).toBeTruthy();
    });

    it("treats audit-only coding content as an empty placeholder", () => {
        expect(assistantMessageHasVisibleBody({
            id: "audit-only",
            role: "assistant",
            content: "## \u9a8c\u8bc1\u7ed3\u679c\ncl passed\n\n## \u6d89\u53ca\u6587\u4ef6\nhello.cpp",
            reasoning: "## \u8d28\u91cf\u5ba1\u8ba1\npassed",
            timestamp: Date.now(),
        })).toBe(false);
        const { container } = render(<div>{renderMessage({
            id: "assistant-coding-audit",
            role: "assistant",
            content: "## \u9a8c\u8bc1\u7ed3\u679c\ncl passed",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, true)}</div>);
        expect(container.querySelector('[data-testid="assistant-chat-ai-assistant-coding-audit"]')).toBeNull();
    });

    it("treats whitespace-only coding placeholders as empty", () => {
        expect(assistantMessageHasVisibleBody({
            id: "ws",
            role: "assistant",
            content: "  \n",
            reasoning: "   ",
            timestamp: Date.now(),
        })).toBe(false);
        const { container } = render(<div>{renderMessage({
            id: "assistant-coding-ws",
            role: "assistant",
            content: "   ",
            reasoning: "\n",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, true)}</div>);
        expect(container.querySelector('[data-testid="assistant-chat-ai-assistant-coding-ws"]')).toBeNull();
    });

    it("does not show a chat Working/思考中 bubble for an empty coding-workbench placeholder", () => {
        const { container } = render(<div>{renderMessage({
            id: "assistant-coding-empty",
            role: "assistant",
            content: "",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, true)}</div>);

        expect(container.querySelector('[data-testid="assistant-chat-ai-assistant-coding-empty"]')).toBeNull();
        expect(container.textContent || "").not.toMatch(/处理中|思考中|Working/);
    });

    it("keeps the ordinary-chat Working placeholder on an empty streaming bubble", () => {
        render(<div>{renderMessage({
            id: "assistant-chat-empty",
            role: "assistant",
            content: "",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", true)}</div>);

        expect(screen.getByText("\u5904\u7406\u4e2d\u2026")).toBeTruthy();
    });

    it("lays the thought out inline: no nested scroll box and no pinned pane", () => {
        const message = {
            id: "assistant-streaming-reasoning-inline",
            role: "assistant" as const,
            content: "",
            reasoning: "Inspecting the request.",
            timestamp: Date.now(),
        };
        const { rerender, unmount } = render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);
        const reasoningBody = screen.getByTestId("assistant-reasoning-body");
        // The thought is part of the transcript: it must not scroll inside a
        // capped box and it must not claim the wheel as its own.
        expect(reasoningBody.hasAttribute("data-nested-scroll")).toBe(false);
        expect(reasoningBody.style.maxHeight).toBe("");
        expect(reasoningBody.style.overflow).toBe("");

        rerender(<div>{renderMessage({ ...message, reasoning: "Inspecting the request.\nChecking Ningbo weather." }, vi.fn(), lightTheme, true, "Saved file", "en", true)}</div>);
        expect(reasoningBody.textContent).toContain("Inspecting the request.");
        expect(reasoningBody.textContent).toContain("Checking Ningbo weather.");
        unmount();
    });

    it("shows a live thinking header before reasoning tokens arrive", () => {
        const message = {
            id: "assistant-live-empty",
            role: "assistant" as const,
            content: "",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, false, undefined, "正在调用工具")}</div>);
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("正在调用工具");
        expect(screen.getByTestId("assistant-reasoning-label").className).toContain("assistant-reasoning-live-label");
        expect(screen.queryByText("处理中…")).toBeNull();
        expect(screen.queryByTestId("assistant-reasoning-body")).toBeNull();
    });

    it("keeps live sheen on the tool action and renders the tool object in plain text", () => {
        const message = {
            id: "assistant-live-ssh",
            role: "assistant" as const,
            content: "",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, false, undefined, "正在调用工具", "ssh 工具")}</div>);
        const label = screen.getByTestId("assistant-reasoning-label");
        const object = screen.getByTestId("assistant-reasoning-object");
        expect(label.textContent).toBe("正在调用工具");
        expect(label.className).toContain("assistant-reasoning-live-label");
        expect(object.textContent).toBe("ssh 工具");
        expect(object.className).not.toContain("assistant-reasoning-live-label");
    });

    it("shows a live action label with shimmer while a tool is running", () => {
        const message = {
            id: "assistant-live-write",
            role: "assistant" as const,
            content: "",
            reasoning: "Need to persist the report.",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, false, undefined, "正在写入文件")}</div>);
        const panel = screen.getByTestId("assistant-reasoning-panel");
        expect(panel.className).toContain("assistant-reasoning-panel");
        expect(panel.getAttribute("data-live")).toBe("true");
        expect(panel).toHaveProperty("open", true);
        const label = screen.getByTestId("assistant-reasoning-label");
        expect(label.textContent).toBe("正在写入文件");
        expect(label.className).toContain("assistant-reasoning-live-label");
        expect(screen.queryByText("思考过程")).toBeNull();
        expect(panel.querySelector('[data-process-icon="brain"]')).toBeTruthy();
    });

    it.each([
        "正在思考",
        "正在调用工具",
        "正在访问模型",
        "正在分析任务",
        "正在搜索网络",
        "正在提取网页",
        "正在编辑文件",
    ])("puts live sheen on activity title %s", (liveLabel) => {
        const message = {
            id: `assistant-live-${liveLabel}`,
            role: "assistant" as const,
            content: "",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, false, undefined, liveLabel)}</div>);
        const panel = screen.getByTestId("assistant-reasoning-panel");
        const label = screen.getByTestId("assistant-reasoning-label");
        expect(panel.getAttribute("data-live")).toBe("true");
        expect(label.textContent).toBe(liveLabel);
        expect(label.className).toContain("assistant-reasoning-live-label");
        expect(panel.querySelector('[data-process-icon="brain"]')).toBeTruthy();
    });

    it("puts live sheen on the processing placeholder before a thinking panel exists", () => {
        const message = {
            id: "assistant-processing-placeholder",
            role: "assistant" as const,
            content: "",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh")}</div>);
        const label = screen.getByTestId("assistant-processing-label");
        expect(label.textContent).toBe("处理中…");
        expect(label.className).toContain("assistant-reasoning-live-label");
    });

    it("keeps the live title class on dark live titles", () => {
        const message = {
            id: "assistant-live-dark",
            role: "assistant" as const,
            content: "",
            timestamp: Date.now(),
        };
        render(<div>{renderMessage(message, vi.fn(), { ...darkTheme, isDark: true }, true, "Saved file", "zh", false, undefined, undefined, false, undefined, "正在调用工具")}</div>);
        expect(screen.getByTestId("assistant-reasoning-label").className).toContain("assistant-reasoning-live-label");
    });

    it("restores the static thinking-process label after the round ends", () => {
        const message = {
            id: "assistant-live-done",
            role: "assistant" as const,
            content: "Done.",
            reasoning: "Need to persist the report.",
            timestamp: Date.now(),
        };
        const { rerender } = render(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", true, undefined, undefined, false, undefined, "正在思考")}</div>);
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("正在思考");
        rerender(<div>{renderMessage(message, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);
        expect(screen.getByTestId("assistant-reasoning-label").textContent).toBe("思考过程");
        expect(screen.getByTestId("assistant-reasoning-panel").getAttribute("data-live")).toBe("false");
        expect(screen.getByTestId("assistant-reasoning-label").className).not.toContain("assistant-reasoning-live-label");
        expect(screen.getByTestId("assistant-reasoning-panel").querySelector('[data-process-icon="brain"]')).toBeTruthy();
    });

    it("does not render an empty reasoning panel after stripping a Browser-only reasoning echo", () => {
        render(<div>{renderMessage({
            id: "assistant-browser-only-reasoning",
            role: "assistant",
            content: "最终回答。",
            reasoning: "Browser: hidden tool echo",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("最终回答。")).toBeTruthy();
        expect(screen.queryByText("思考过程")).toBeNull();
        expect(screen.queryByText(/hidden tool echo/)).toBeNull();
    });

    it("surfaces a long reasoning-only deliverable in the body instead of hiding it in thinking", () => {
        const reasoning = "Major comment: missing scratch-prompt baseline. ".repeat(20);
        const content = "评审意见上一条已给出。是否需要英文版 Reviewer Report？";
        render(<div>{renderMessage({
            id: "assistant-hidden-review",
            role: "assistant",
            content,
            reasoning,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText(/missing scratch-prompt baseline/)).toBeTruthy();
        expect(screen.getByText(/英文版 Reviewer Report/)).toBeTruthy();
        expect(screen.queryByTestId("assistant-reasoning-panel")).toBeNull();
    });

    it("keeps short thinking in the panel next to a real answer", () => {
        render(<div>{renderMessage({
            id: "assistant-short-thought",
            role: "assistant",
            content: "今天宁波晴。",
            reasoning: "Checking the forecast.",
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText("今天宁波晴。")).toBeTruthy();
        expect(screen.getByTestId("assistant-reasoning-panel")).toBeTruthy();
        expect(screen.getByText("Checking the forecast.")).toBeTruthy();
    });

    it("keeps long cuisine CoT in 思考过程 instead of mixing it into the official answer", () => {
        const reasoning = [
            "• 执行环境已就绪",
            "• 正在分析任务并开始处理",
            "The user is asking about the difference between Luzhou cuisine and Chengdu cuisine. This is a general knowledge question that I can answer without tools. The system prompt says to prefer answering without tools.",
            "Let me think about what I know: 泸州菜 and 成都菜 are both part of 川菜. Chengdu is 上河帮; Luzhou is 小河帮.",
            "I should answer concisely in Chinese. No tools needed - this is general knowledge. Keep it reasonably concise per the \"light\" profile.",
            "padding to make the trail long enough to previously trigger body promotion. ".repeat(8),
        ].join("\n");
        const content = [
            "泸州菜和成都菜同属川菜，但风格差异挺明显：",
            "",
            "流派归属",
            "• 成都菜属川菜“上河帮”，讲究精细、调味层次多，是川菜正统的代表。",
            "• 泸州菜偏“小河帮”风格，带浓厚的江湖气息，做法更豪放。",
        ].join("\n");
        render(<div>{renderMessage({
            id: "assistant-cuisine-mix",
            role: "assistant",
            content,
            reasoning,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}</div>);

        expect(screen.getByText(/泸州菜和成都菜同属川菜/)).toBeTruthy();
        expect(screen.getByTestId("assistant-reasoning-panel")).toBeTruthy();
        expect(screen.getByText(/The user is asking/)).toBeTruthy();
        expect(screen.queryByText("执行环境已就绪")).toBeNull();
        expect(screen.queryByText("正在分析任务并开始处理")).toBeNull();
    });

    it("does not lift a long trail into the body on the coding workbench", () => {
        const reasoning = "Major comment: missing scratch-prompt baseline. ".repeat(20);
        const content = "评审意见上一条已给出。是否需要英文版 Reviewer Report？";
        render(<div>{renderMessage({
            id: "assistant-coding-hidden-review",
            role: "assistant",
            content,
            reasoning,
            timestamp: Date.now(),
        }, vi.fn(), lightTheme, true, "Saved file", "zh", false, undefined, undefined, true)}</div>);

        expect(screen.getByTestId("assistant-reasoning-panel")).toBeTruthy();
        expect(screen.getByText(/英文版 Reviewer Report/)).toBeTruthy();
    });

    it("hides assistant conversation bubbles when the setting is off", () => {
        render(
            <ChatBubblesProvider enabled={false}>
                <div>
                    {renderMessage({
                        id: "plain-user",
                        role: "user",
                        content: "请看一下",
                        timestamp: 1,
                    }, vi.fn(), lightTheme, false, "Saved file", "zh", false)}
                    {renderMessage({
                        id: "plain-ai",
                        role: "assistant",
                        content: "看过了。",
                        timestamp: 2,
                    }, vi.fn(), lightTheme, true, "Saved file", "zh", false)}
                </div>
            </ChatBubblesProvider>,
        );

        expect(screen.getByText("请看一下")).toBeTruthy();
        expect(screen.getByText("看过了。")).toBeTruthy();
        const userBubble = screen.getByTestId("assistant-chat-user-bubble-plain-user") as HTMLElement;
        const aiBubble = screen.getByTestId("assistant-chat-ai-bubble-plain-ai") as HTMLElement;
        expect(userBubble.getAttribute("data-chat-bubble")).toBe("off");
        expect(aiBubble.getAttribute("data-chat-bubble")).toBe("off");
        expect(userBubble.style.background).toBe("transparent");
        expect(aiBubble.style.borderStyle).toBe("none");
        expect(aiBubble.style.borderWidth).toBe("0px");
        expect(screen.queryByTestId("assistant-chat-tail-user-plain-user")).toBeNull();
        expect(screen.queryByTestId("assistant-chat-tail-ai-plain-ai")).toBeNull();
    });
});

describe("renderMessage plan-gate headings", () => {
    // The plan-approval headings get the .aamd-plan-title accent treatment
    // (exact-match; see renderMarkdownLine). A backend rewording silently
    // reverts to plain headings — these tests pin the three live strings so
    // that drift is visible in review instead of silent.
    const planGateCases = ["需要确认执行计划", "本轮需求理解", "需求理解"];

    for (const heading of planGateCases) {
        it(`marks ## ${heading} as a plan-gate title`, () => {
            const { container, unmount } = render(<div>{renderMessage({
                id: `gate-${heading}`,
                role: "assistant",
                content: `## ${heading}\n\n确认后才会改文件。`,
                timestamp: 1,
            }, vi.fn(), lightTheme, false, "", "zh", false)}</div>);
            const node = container.querySelector(".aamd-plan-title");
            expect(node).not.toBeNull();
            expect(node?.textContent).toContain(heading);
            unmount();
        });
    }

    it("leaves other headings and deeper levels as plain markdown", () => {
        // Not plan-approval text, so the coding-audit stripper removes `### T…`
        // step sections from a bare assistant bubble; use a plain h3 to probe
        // the heading branch itself.
        const { container, unmount } = render(<div>{renderMessage({
            id: "plain-headings",
            role: "assistant",
            content: "## 普通章节\n\n### 普通小节\n\n正文。",
            timestamp: 1,
        }, vi.fn(), lightTheme, false, "", "zh", false)}</div>);
        expect(container.querySelector(".aamd-plan-title")).toBeNull();
        expect(container.textContent).toContain("普通章节");
        expect(container.textContent).toContain("普通小节");
        unmount();
    });

    it("keeps the plan-gate heading above the deeper step sections", () => {
        const { container, unmount } = render(<div>{renderMessage({
            id: "gate-with-steps",
            role: "assistant",
            content: "## 需要确认执行计划\n\n确认后才会改文件。共 **3** 步。\n\n### T1: 探索仓库\n\n### T2: 实现\n",
            timestamp: 1,
        }, vi.fn(), lightTheme, false, "", "zh", false)}</div>);
        expect(container.querySelector(".aamd-plan-title")?.textContent).toContain("需要确认执行计划");
        expect(container.textContent).toContain("T1: 探索仓库");
        unmount();
    });
});

describe("renderMessage user copy button", () => {
    it("renders a Copy button below the user message bubble and copies clean text", async () => {
        const originalClipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
        const writeText = vi.fn().mockResolvedValue(undefined);
        Object.defineProperty(navigator, "clipboard", {
            configurable: true,
            value: { writeText },
        });
        try {
            render(<div>{renderMessage({
                id: "u-copy-1",
                role: "user",
                content: "/goal 完整实现基于rust的推理引擎",
                timestamp: 1,
            }, vi.fn(), lightTheme, false, "", "zh", false)}</div>);

            const bubble = screen.getByTestId("assistant-chat-user-bubble-u-copy-1");
            const copyBtn = screen.getByTestId("assistant-chat-user-copy-u-copy-1");
            expect(bubble.contains(copyBtn)).toBe(false);
            expect(bubble.compareDocumentPosition(copyBtn) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
            expect(copyBtn.classList.contains("mc-chat-copy-btn")).toBe(false);
            expect(copyBtn.classList.contains("mc-chat-copy-btn--labeled")).toBe(true);
            expect(copyBtn.textContent).toContain("复制");

            fireEvent.click(copyBtn);
            await waitFor(() => {
                expect(writeText).toHaveBeenCalledWith("/goal 完整实现基于rust的推理引擎");
                expect(copyBtn.textContent).toContain("已复制");
            });
        } finally {
            if (originalClipboard) {
                Object.defineProperty(navigator, "clipboard", originalClipboard);
            } else {
                Reflect.deleteProperty(navigator, "clipboard");
            }
        }
    });

    it("omits the copy button when a user message has only attachments and no text", () => {
        render(<div>{renderMessage({
            id: "u-copy-empty",
            role: "user",
            content: "   ",
            attachments: [{
                filePath: "D:\\tmp\\img.png",
                fileName: "img.png",
                extension: ".png",
                isImage: true,
            }],
            timestamp: 1,
        }, vi.fn(), lightTheme, false, "", "zh", false)}</div>);

        expect(screen.queryByTestId("assistant-chat-user-copy-u-copy-empty")).toBeNull();
    });
});
